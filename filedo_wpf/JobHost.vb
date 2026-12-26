Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Text.Json
Imports System.Text.RegularExpressions
Imports Microsoft.Win32.SafeHandles

' The job host of the tray program (FILEDO-0416, phase P06 of FILEDO-0382). A job is one ordinary filedo.exe command
' handed over by `filedo job run` (APP-COMMANDS 0.10 item AG.1), by Commander or by the window itself, and it is placed:
'   now   - it starts at once, even when its disk is busy;
'   line  - it waits for the line of the disk it writes to: one writing job per physical disk, share or archive;
'   queue - it waits in a named queue ("NAS", "USB") that runs its jobs one by one and can be held.
' Reading jobs run beside every line; a new folder, an undo, a delete to the Recycle Bin and a move inside one volume
' never wait. Every job is a filedo.exe run with its events file, its stop file, its run id and who ran it
' (CLI-EVENT-STREAM rules 2, 14 and 18); the run writes its own run card, and the host writes the card of a job that
' waits, so `filedo job list` and `job stop --id` see it too. The queue is kept on disk after every change and read
' again at the next start (FILEDO-0422, JobHost.Saved.vb); the runs are not in the kill-on-close group, so a job
' outlives the window and, when the tray program exits, stops at its own safe point through its stop file. A run cut off
' by a disk or share that went away waits for it, or is marked interrupted (FILEDO-0423, JobHost.Disks.vb).
' Files held open by another program get a bounded wait (`--retry-locked`), and the holder the run names is kept on
' the job. A job that needs administrator rights asks Windows once when the owner starts it and never starts by itself.

Public Enum JobKind
    Writes
    Reads
    NeverWaits
End Enum

' Private external sibling-program job payload submitted only by FileDO's own Commander (FILEDO-0434).
Public NotInheritable Class ExternalProgramJob
    Public Property ProgramKey As String = ""
    Public Property ProgramName As String = ""
    Public Property Executable As String = ""
    Public Property Verb As String = ""
    Public Property Destination As String = ""
    Public Property Describe As String = ""
    Public Property PassJsonFlag As Boolean = True
    Public Property PassResultFlag As Boolean = True
    Public Property PassEventsFlag As Boolean = False
    Public Property Steps As New List(Of List(Of String))()
End Class

Public NotInheritable Class HostJob
    Public Property RunId As String = ""
    Public Property Args As New List(Of String)()
    Public Property Verb As String = ""
    Public Property External As ExternalProgramJob
    Public Property Place As String = JobHost.PlaceNow
    Public Property QueueName As String = ""
    Public Property WorkingDir As String = ""
    Public Property Origin As String = "script"
    Public Property Disk As String = ""
    Public Property Kind As JobKind = JobKind.Writes
    Public Property NeedsAdmin As Boolean
    Public Property LowPriority As Boolean
    Public Property Resumable As Boolean
    Public Property State As String = JobHost.StateQueued
    Public Property WaitsForOwner As Boolean
    Public Property Verdict As String = ""
    Public Property ExitCode As Integer
    Public Property Reason As String = ""
    Public Property Holder As String = ""
    Public Property EventsPath As String = ""
    Public Property StopPath As String = ""
    Public Property CardPath As String = ""
    Public Property ReportPath As String = ""
    Public Property AcceptedAt As DateTime = DateTime.Now
    Public Property StartedAt As DateTime?
    Public Property FinishedAt As DateTime?
    Public Property SecondsLeft As Double = -1
    Public Property Percent As Integer = -1
    Public Property StepName As String = ""
    Public Property StopAsked As Boolean
    ' Asked to stop because the tray program exits (FILEDO-0422): a Stopped end is saved to continue later.
    Public Property ExitStopped As Boolean
    ' Read back from the saved queue at this start (FILEDO-0422).
    Public Property Restored As Boolean
    ' Cut off and unable to continue (FILEDO-0423): "interrupted - run again"; it never starts by itself.
    Public Property Interrupted As Boolean
    ' The root of the disk or share that went away during the job's run; it waits until that is back (FILEDO-0423).
    Public Property WaitsForDisk As String = ""
    Public Property Numbers As New Dictionary(Of String, String)(StringComparer.Ordinal)
    Friend Proc As Process
    Friend ExternalTask As Threading.Tasks.Task
    Friend ExternalDone As Integer
    Friend ExternalVerdict As String = ""
    Friend ExternalExitCode As Integer
    Friend ExternalReason As String = ""
    Friend EventsOffset As Long
    Friend ResultVerdict As String = ""
    Friend ReadOnly Output As New StringBuilder()
    Friend Seq As Long

    ' The word of the end notice: done, done with problems, or stopped.
    Public ReadOnly Property ResultWord As String
        Get
            If Interrupted Then Return "interrupted"
            Select Case Verdict
                Case "Passed", "Done" : Return "done"
                Case "Stopped" : Return "stopped"
                Case Else : Return "problems"
            End Select
        End Get
    End Property
End Class

Public NotInheritable Class HostQueue
    Public Property Name As String = ""
    Public Property Held As Boolean
    ' keep, replace, newer, rename or fail; empty when the queue has no fixed rule.
    Public Property ClashRule As String = ""
End Class

Partial Public NotInheritable Class JobHost

    Public Const PlaceNow As String = "now"
    Public Const PlaceLine As String = "line"
    Public Const PlaceQueue As String = "queue"
    Public Const StateQueued As String = "queued"
    Public Const StateRunning As String = "running"
    Public Const StateDone As String = "done"
    Public Const LockWait As String = "30s"
    Private Const KeptDone As Integer = 50

    Public Shared Current As JobHost

    Public Event JobEnded(job As HostJob)

    ' Test seams: what starts a job (True when it started), whether fake script copies may stand in for external
    ' programs in self-tests, and how a path becomes a disk key.
    Public Property Launcher As Func(Of HostJob, Boolean)
    Public Property AllowExternalScriptsForTest As Boolean
    Public Property ExternalStepTimeoutMs As Integer = 300000
    Public Property ExternalStopGraceMs As Integer = 5000
    Public Property DiskOf As Func(Of String, String) = AddressOf DiskKey
    Public Property RunsDir As String = ""
    Public Property CardsDir As String = ""

    Private ReadOnly _jobs As New List(Of HostJob)()
    Private ReadOnly _queues As New Dictionary(Of String, HostQueue)(StringComparer.OrdinalIgnoreCase)
    Private _seq As Long

    Private Shared ReadOnly CopyFamily As String() = {"copy", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy"}
    Private Shared ReadOnly TwoPathVerbs As String() = CopyFamily.Concat({"move", "mirror", "backup", "archive", "offload", "restore", "compare"}).ToArray()
    Private Shared ReadOnly ResumableVerbs As String() = CopyFamily.Concat({"move", "check", "restore", "backup", "offload", "hash", "from"}).ToArray()
    ' Verbs that only read; compare, select and rehash can write (catalog: partly-reversible), so they take the line.
    Private Shared ReadOnly ReadingVerbs As String() = {"hash", "list", "sizes", "find-text", "text-info", "read-text", "query", "wait"}
    Private Shared ReadOnly ArchiveExtensions As String() = {".zip", ".7z", ".tar", ".tgz", ".gz", ".fdd"}
    Public Shared ReadOnly ClashRules As String() = {"keep", "replace", "newer", "rename", "fail"}
    Private Shared ReadOnly QueueNamePattern As New Regex("^[\p{L}\p{N}][\p{L}\p{N} _-]{0,31}$")
    Private Shared ReadOnly HolderPattern As New Regex("locked by ([^;)\r\n]+)", RegexOptions.IgnoreCase)

    Public Function Jobs() As List(Of HostJob)
        Return New List(Of HostJob)(_jobs)
    End Function

    Public Function Find(runId As String) As HostJob
        Return _jobs.FirstOrDefault(Function(j) String.Equals(j.RunId, runId, StringComparison.Ordinal))
    End Function

    Public Function Queue(name As String) As HostQueue
        Dim q As HostQueue = Nothing
        If String.IsNullOrEmpty(name) Then Return Nothing
        If Not _queues.TryGetValue(name, q) Then
            q = New HostQueue With {.Name = name}
            _queues(name) = q
        End If
        Return q
    End Function

    ' The named queues the host knows, a queue that holds no job too.
    Public Function Queues() As List(Of HostQueue)
        Return _queues.Values.OrderBy(Function(q) q.Name, StringComparer.OrdinalIgnoreCase).ToList()
    End Function

    Public ReadOnly Property RunningCount As Integer
        Get
            Return _jobs.Where(Function(j) j.State = StateRunning).Count()
        End Get
    End Property

    Public ReadOnly Property WaitingCount As Integer
        Get
            Return _jobs.Where(Function(j) j.State = StateQueued).Count()
        End Get
    End Property

    Public Shared Function ValidQueueName(name As String) As Boolean
        Return name IsNot Nothing AndAlso QueueNamePattern.IsMatch(name)
    End Function

    ' ---- FileDO's own Commander (FILEDO-0417) --------------------------------------------------------------------------

    Public Const CommanderImage As String = "filedo_commander.exe"
    Public Const InternalProgramJobCommand As String = "commander.program-job"

    Private Shared ReadOnly AllowedProgramKeys As String() = {"fms", "sharemanager", "cyrflip", "doc2html", "oneclickrunner", "streams"}
    Private Shared ReadOnly DiscoveredProgramKeyPattern As New Regex("^reg\.[a-z0-9][a-z0-9._-]{0,127}$", RegexOptions.IgnoreCase)
    Private Shared ReadOnly ForbiddenExternalExes As String() = {
        "cmd.exe", "powershell.exe", "pwsh.exe", "wscript.exe", "cscript.exe",
        "mshta.exe", "rundll32.exe", "reg.exe", "schtasks.exe", "msiexec.exe"}

    Private Shared Function IsAllowedProgramKey(key As String) As Boolean
        If String.IsNullOrWhiteSpace(key) Then Return False
        Dim clean = key.Trim()
        Return AllowedProgramKeys.Contains(clean, StringComparer.OrdinalIgnoreCase) OrElse
               DiscoveredProgramKeyPattern.IsMatch(clean)
    End Function

    ' The caller is FileDO's own Commander: its image is filedo_commander.exe beside this program, in the build's
    ' "commander" folder next to this program's folder (dist\bin and dist\commander), or in the folder the MSI
    ' recorded under HKLM\Software\FileDO\CommanderPath (FILEDO-0508, FILEDO-0773).
    Public Shared Function OwnCommander(callerImage As String, hostDir As String) As Boolean
        Return OwnCommander(callerImage, hostDir, CommanderLink.RecordedFolder())
    End Function

    Public Shared Function OwnCommander(callerImage As String, hostDir As String, recordedDir As String) As Boolean
        If String.IsNullOrEmpty(callerImage) OrElse String.IsNullOrEmpty(hostDir) Then Return False
        Try
            Dim full = Path.GetFullPath(callerImage)
            If Not String.Equals(Path.GetFileName(full), CommanderImage, StringComparison.OrdinalIgnoreCase) Then Return False
            Dim dir = Path.TrimEndingDirectorySeparator(Path.GetDirectoryName(full))
            Dim here = Path.TrimEndingDirectorySeparator(Path.GetFullPath(hostDir))
            Dim beside = Path.TrimEndingDirectorySeparator(Path.GetFullPath(Path.Combine(here, "..", "commander")))
            If String.Equals(dir, here, StringComparison.OrdinalIgnoreCase) OrElse
               String.Equals(dir, beside, StringComparison.OrdinalIgnoreCase) Then Return True
            If Not String.IsNullOrWhiteSpace(recordedDir) AndAlso Path.IsPathFullyQualified(recordedDir.Trim()) Then
                Dim recorded = Path.TrimEndingDirectorySeparator(Path.GetFullPath(recordedDir.Trim()))
                If String.Equals(dir, recorded, StringComparison.OrdinalIgnoreCase) Then Return True
            End If
            Return False
        Catch
            Return False
        End Try
    End Function

    ' The job verbs FileDO's own jobs strip sends (FILEDO-0486 adds the change-of-mind ones; FILEDO-0434 adds the
    ' private external-program submission verb).
    Private Shared ReadOnly CommanderVerbs As String() = {
        "job run", "job stop", "job start", "job continue", "job move", "job hold", InternalProgramJobCommand}

    ' Rule 13 and Commander: a `job run --origin owner` from FileDO's own Commander is the person's own key press in
    ' FileDO's own window, not another program asking, so the switch of rule 13 does not hold it (FILEDO-0417 Assumed);
    ' the same holds for the jobs strip's stop, start, continue, move, hold and Commander's own external-program jobs.
    ' Every other caller, and Commander with any other origin of `job run` or any other verb, meets the gate as before.
    Public Shared Function OwnCommanderJob(command As String, options As IDictionary(Of String, String), callerImage As String, hostDir As String) As Boolean
        Return OwnCommanderJob(command, options, callerImage, hostDir, CommanderLink.RecordedFolder())
    End Function

    Public Shared Function OwnCommanderJob(command As String, options As IDictionary(Of String, String), callerImage As String, hostDir As String, recordedDir As String) As Boolean
        If Not CommanderVerbs.Contains(command) Then Return False
        Dim origin As String = Nothing
        If (String.Equals(command, "job run", StringComparison.Ordinal) OrElse
            String.Equals(command, InternalProgramJobCommand, StringComparison.Ordinal)) AndAlso
           (options Is Nothing OrElse Not options.TryGetValue("origin", origin) OrElse origin <> "owner") Then Return False
        Return OwnCommander(callerImage, hostDir, recordedDir)
    End Function

    Private Const ProcessQueryLimitedInformation As UInteger = &H1000UI

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Shared Function OpenProcess(access As UInteger, inherit As Boolean, pid As UInteger) As IntPtr
    End Function

    <DllImport("kernel32.dll", EntryPoint:="QueryFullProcessImageNameW", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Shared Function QueryFullProcessImageNameW(process As IntPtr, flags As UInteger, name As StringBuilder, ByRef size As Integer) As Boolean
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Shared Function CloseHandle(handle As IntPtr) As Boolean
    End Function

    ' The image of a process, "" when it cannot be read. Uses PROCESS_QUERY_LIMITED_INFORMATION first so an
    ' unelevated tray host still resolves an elevated Commander caller (FILEDO-0773).
    Public Shared Function ImageOf(pid As Integer) As String
        If pid <= 0 Then Return ""
        Dim proc = OpenProcess(ProcessQueryLimitedInformation, False, CUInt(pid))
        If proc <> IntPtr.Zero Then
            Try
                Dim sb As New StringBuilder(1024)
                Dim size = sb.Capacity
                If QueryFullProcessImageNameW(proc, 0UI, sb, size) AndAlso size > 0 Then
                    Return sb.ToString(0, size)
                End If
            Catch
            Finally
                CloseHandle(proc)
            End Try
        End If
        Try
            Using p = Process.GetProcessById(pid)
                Return If(p.MainModule?.FileName, "")
            End Using
        Catch
            Return ""
        End Try
    End Function

    ' ---- Accepting a job ----------------------------------------------------------------------------------------------

    ' Takes one command line. Nothing is accepted when `refusal` comes back set (a reason token of APP-COMMANDS rule 12).
    Public Function Submit(args As IList(Of String), place As String, queueName As String, origin As String,
                           ByRef refusal As String, Optional workingDir As String = "",
                           Optional keepRunId As String = "", Optional waitForOwner As Boolean = False) As HostJob
        refusal = Nothing
        If args Is Nothing OrElse args.Count = 0 OrElse String.IsNullOrWhiteSpace(args(0)) Then
            refusal = "bad-argument"
            Return Nothing
        End If
        If String.IsNullOrEmpty(place) Then place = PlaceNow
        If place <> PlaceNow AndAlso place <> PlaceLine AndAlso place <> PlaceQueue Then
            refusal = "place-unsupported"
            Return Nothing
        End If
        If place = PlaceQueue AndAlso Not ValidQueueName(queueName) Then
            refusal = "bad-argument"
            Return Nothing
        End If
        Dim verb = VerbOf(args)
        If verb = "job" OrElse verb = "ui" OrElse verb = "dm" OrElse verb = "quit" OrElse verb = "show" OrElse verb = "tray" Then
            refusal = "not-queueable"
            Return Nothing
        End If
        _seq += 1
        Dim job As New HostJob With {
            .RunId = NewRunId(),
            .Args = New List(Of String)(args),
            .Verb = verb,
            .Place = place,
            .QueueName = If(place = PlaceQueue, queueName, ""),
            .Origin = If(String.IsNullOrEmpty(origin), "script", origin),
            .NeedsAdmin = NeedsAdminOf(args),
            .LowPriority = HasFlag(args, "--background", "--bg"),
            .Resumable = ResumableVerbs.Contains(verb),
            .Seq = _seq
        }
        If ValidRunId(keepRunId) AndAlso Find(keepRunId) Is Nothing Then job.RunId = keepRunId
        ' A job read back from the saved queue waits for the owner's start (FILEDO-0422 Assumed).
        If waitForOwner Then
            job.WaitsForOwner = True
            job.Restored = True
        End If
        ' A relative path means the caller's folder: the job runs there, and its disk is read from there.
        If Not String.IsNullOrEmpty(workingDir) AndAlso Directory.Exists(workingDir) Then job.WorkingDir = workingDir
        Dim written = WrittenPath(args)
        If written <> "" AndAlso job.WorkingDir <> "" AndAlso Not Path.IsPathRooted(written) Then written = Path.Combine(job.WorkingDir, written)
        job.Disk = If(String.IsNullOrEmpty(written), "", DiskOf(written))
        job.Kind = KindOf(args, DiskOf)
        If job.NeedsAdmin AndAlso Not (job.Origin = "owner" AndAlso job.Place = PlaceNow) Then job.WaitsForOwner = True
        If place = PlaceQueue Then Queue(queueName)
        SetRunPaths(job)
        _jobs.Add(job)
        WriteCard(job)
        Pump()
        SaveQueue()
        Return job
    End Function

    ' Validates an external sibling-program job payload; Nothing when accepted, else the refusal reason token.
    Public Function ValidateExternal(ext As ExternalProgramJob) As String
        If ext Is Nothing Then Return "bad-argument"
        If Not IsAllowedProgramKey(ext.ProgramKey) Then Return "bad-argument"
        If String.IsNullOrWhiteSpace(ext.Executable) Then Return "bad-argument"
        Dim fullExe As String
        Try
            If Not Path.IsPathFullyQualified(ext.Executable) Then Return "bad-argument"
            fullExe = Path.GetFullPath(ext.Executable)
        Catch
            Return "bad-argument"
        End Try
        If Not File.Exists(fullExe) Then Return "target-missing"
        Dim exeName = Path.GetFileName(fullExe)
        If ForbiddenExternalExes.Contains(exeName, StringComparer.OrdinalIgnoreCase) Then Return "not-queueable"
        Dim extLower = Path.GetExtension(exeName).ToLowerInvariant()
        If extLower <> ".exe" AndAlso Not (AllowExternalScriptsForTest AndAlso (extLower = ".cmd" OrElse extLower = ".bat")) Then
            Return "not-queueable"
        End If
        If String.IsNullOrWhiteSpace(ext.Verb) Then Return "bad-argument"
        Dim verbWords = ext.Verb.Trim().Split({" "c}, StringSplitOptions.RemoveEmptyEntries)
        If verbWords.Length = 0 OrElse ext.Steps Is Nothing OrElse ext.Steps.Count = 0 OrElse ext.Steps.Count > 10000 Then Return "bad-argument"
        For Each stepArgs In ext.Steps
            If stepArgs Is Nothing OrElse stepArgs.Count < verbWords.Length Then Return "bad-argument"
            For i = 0 To verbWords.Length - 1
                If Not String.Equals(stepArgs(i), verbWords(i), StringComparison.OrdinalIgnoreCase) Then Return "bad-argument"
            Next
        Next
        Return Nothing
    End Function

    ' Accepts one authenticated external sibling-program job from FileDO's own Commander (FILEDO-0434).
    ' Uses the same disk lines, named queues, holds and run cards as ordinary FileDO jobs, without ever passing
    ' the external verb to filedo.exe.
    Public Function SubmitExternal(ext As ExternalProgramJob, place As String, queueName As String, origin As String,
                                   ByRef refusal As String, Optional workingDir As String = "",
                                   Optional keepRunId As String = "", Optional waitForOwner As Boolean = False) As HostJob
        refusal = Nothing
        If Not waitForOwner AndAlso Not String.Equals(origin, "owner", StringComparison.Ordinal) Then
            refusal = "needs-person"
            Return Nothing
        End If
        If String.IsNullOrEmpty(place) Then place = PlaceNow
        If place <> PlaceNow AndAlso place <> PlaceLine AndAlso place <> PlaceQueue Then
            refusal = "place-unsupported"
            Return Nothing
        End If
        If place = PlaceQueue AndAlso Not ValidQueueName(queueName) Then
            refusal = "bad-argument"
            Return Nothing
        End If
        Dim problem = ValidateExternal(ext)
        If problem IsNot Nothing Then
            refusal = problem
            Return Nothing
        End If
        Dim fullExe = Path.GetFullPath(ext.Executable)
        Dim clonedSteps As New List(Of List(Of String))()
        For Each s In ext.Steps
            clonedSteps.Add(New List(Of String)(s))
        Next
        Dim storedExt As New ExternalProgramJob With {
            .ProgramKey = ext.ProgramKey.Trim().ToLowerInvariant(),
            .ProgramName = If(String.IsNullOrWhiteSpace(ext.ProgramName), Path.GetFileNameWithoutExtension(fullExe), ext.ProgramName.Trim()),
            .Executable = fullExe,
            .Verb = ext.Verb.Trim(),
            .Destination = If(ext.Destination, "").Trim(),
            .Describe = If(ext.Describe, "").Trim(),
            .PassJsonFlag = ext.PassJsonFlag,
            .PassResultFlag = ext.PassResultFlag,
            .PassEventsFlag = ext.PassEventsFlag,
            .Steps = clonedSteps
        }
        _seq += 1
        Dim summaryArgs As New List(Of String) From {Path.GetFileName(fullExe)}
        summaryArgs.AddRange(clonedSteps(0))
        If storedExt.Destination <> "" AndAlso Not summaryArgs.Any(Function(a) String.Equals(a, storedExt.Destination, StringComparison.OrdinalIgnoreCase)) Then
            summaryArgs.Add(storedExt.Destination)
        End If
        Dim job As New HostJob With {
            .RunId = NewRunId(),
            .Args = summaryArgs,
            .Verb = storedExt.Verb,
            .External = storedExt,
            .Place = place,
            .QueueName = If(place = PlaceQueue, queueName, ""),
            .Origin = If(waitForOwner, "script", "owner"),
            .NeedsAdmin = False,
            .LowPriority = False,
            .Resumable = False,
            .Seq = _seq
        }
        If ValidRunId(keepRunId) AndAlso Find(keepRunId) Is Nothing Then job.RunId = keepRunId
        If waitForOwner Then
            job.WaitsForOwner = True
            job.Restored = True
        End If
        If Not String.IsNullOrEmpty(workingDir) AndAlso Directory.Exists(workingDir) Then job.WorkingDir = workingDir
        Dim dest = storedExt.Destination
        If dest <> "" AndAlso job.WorkingDir <> "" AndAlso Not Path.IsPathRooted(dest) Then dest = Path.Combine(job.WorkingDir, dest)
        job.Disk = If(String.IsNullOrEmpty(dest), "", DiskOf(dest))
        job.Kind = JobKind.Writes
        If place = PlaceQueue Then Queue(queueName)
        SetRunPaths(job)
        _jobs.Add(job)
        WriteCard(job)
        Pump()
        SaveQueue()
        Return job
    End Function

    Private Shared Function NewRunId() As String
        Return "j" & DateTime.Now.ToString("yyyyMMddHHmmss", CultureInfo.InvariantCulture) & "-" & Guid.NewGuid().ToString("N").Substring(0, 8)
    End Function

    ' The events file, the stop file and the card of the job's run id.
    Private Sub SetRunPaths(job As HostJob)
        Dim runs = If(String.IsNullOrEmpty(RunsDir), CliRunner.GetRunsDir(), RunsDir)
        job.EventsPath = Path.Combine(runs, job.RunId & ".jsonl")
        job.StopPath = Path.Combine(runs, job.RunId & ".stop")
        job.CardPath = CardPathOf(job.RunId)
    End Sub

    ' ---- When a job may start -----------------------------------------------------------------------------------------

    Public Function CanStart(job As HostJob) As Boolean
        If job Is Nothing OrElse job.State <> StateQueued OrElse job.WaitsForOwner OrElse job.WaitsForDisk <> "" Then Return False
        If job.Place = PlaceNow OrElse job.Kind = JobKind.NeverWaits Then Return True
        Dim earlier = _jobs.Where(Function(j) j.State = StateQueued AndAlso j.Seq < job.Seq).ToList()
        If job.Place = PlaceQueue Then
            Dim q = Queue(job.QueueName)
            If q.Held Then Return False
            If _jobs.Any(Function(j) j.State = StateRunning AndAlso j.Place = PlaceQueue AndAlso
                                     String.Equals(j.QueueName, job.QueueName, StringComparison.OrdinalIgnoreCase)) Then Return False
            Return Not earlier.Any(Function(j) j.Place = PlaceQueue AndAlso j.Kind <> JobKind.NeverWaits AndAlso
                                               String.Equals(j.QueueName, job.QueueName, StringComparison.OrdinalIgnoreCase))
        End If
        ' The line of a disk: reading goes on in parallel; one writing job at a time, first come first served.
        If job.Kind = JobKind.Reads OrElse String.IsNullOrEmpty(job.Disk) Then Return True
        If _jobs.Any(Function(j) j.State = StateRunning AndAlso j.Kind = JobKind.Writes AndAlso
                                 String.Equals(j.Disk, job.Disk, StringComparison.OrdinalIgnoreCase)) Then Return False
        Return Not earlier.Any(Function(j) j.Place = PlaceLine AndAlso j.Kind = JobKind.Writes AndAlso Not j.WaitsForOwner AndAlso
                                           j.WaitsForDisk = "" AndAlso String.Equals(j.Disk, job.Disk, StringComparison.OrdinalIgnoreCase))
    End Function

    Public Sub Pump()
        ' While the saved queue is read back nothing starts: the reading decides first what may go on (FILEDO-0423).
        If _exitStopping OrElse _loadingQueue Then Return
        For Each job In _jobs.Where(Function(j) j.State = StateQueued).OrderBy(Function(j) j.Seq).ToList()
            If CanStart(job) Then Launch(job)
        Next
    End Sub

    ' ---- Change of mind ------------------------------------------------------------------------------------------------

    ' A waiting job starts now; the owner's start also releases a job that waits for the owner (one Windows prompt).
    Public Function StartNow(runId As String, byOwner As Boolean) As Boolean
        Dim job = Find(runId)
        If job Is Nothing OrElse job.State <> StateQueued Then Return False
        If job.WaitsForOwner Then
            If Not byOwner Then Return False
            job.WaitsForOwner = False
            job.Origin = "owner"
        End If
        ' The owner's start runs it again now, also before its disk is known to be back.
        job.Interrupted = False
        job.WaitsForDisk = ""
        job.Place = PlaceNow
        job.QueueName = ""
        Launch(job)
        SaveQueue()
        Return True
    End Function

    ' A running job is folded into the background (its disk's line) or brought back; it keeps running.
    Public Function SendToBackground(runId As String) As Boolean
        Dim job = Find(runId)
        If job Is Nothing OrElse job.State <> StateRunning OrElse job.Place <> PlaceNow Then Return False
        job.Place = PlaceLine
        SaveQueue()
        Return True
    End Function

    Public Function BringBack(runId As String) As Boolean
        Dim job = Find(runId)
        If job Is Nothing OrElse job.State <> StateRunning OrElse job.Place <> PlaceLine Then Return False
        job.Place = PlaceNow
        SaveQueue()
        Return True
    End Function

    Public Function MoveToQueue(runId As String, queueName As String) As Boolean
        Dim job = Find(runId)
        If job Is Nothing OrElse job.State <> StateQueued OrElse Not ValidQueueName(queueName) Then Return False
        job.Place = PlaceQueue
        job.QueueName = Queue(queueName).Name
        ' The card names the new queue while the job still waits.
        WriteCard(job)
        Pump()
        SaveQueue()
        Return True
    End Function

    Public Sub HoldQueue(name As String, held As Boolean)
        Dim q = Queue(name)
        If q Is Nothing Then Return
        q.Held = held
        If Not held Then Pump()
        SaveQueue()
    End Sub

    Public Function SetClashRule(name As String, rule As String) As Boolean
        Dim q = Queue(name)
        If q Is Nothing OrElse (rule <> "" AndAlso Not ClashRules.Contains(rule)) Then Return False
        q.ClashRule = rule
        SaveQueue()
        Return True
    End Function

    ' Stop now: a waiting job leaves its place as Stopped; a running one is asked through its stop file (graceful).
    Public Function StopJob(runId As String) As Boolean
        Dim job = Find(runId)
        If job Is Nothing OrElse job.State = StateDone Then Return False
        If job.State = StateQueued Then
            Finish(job, "Stopped", 16, "stopped-before-start")
            Return True
        End If
        job.StopAsked = True
        Try
            File.WriteAllText(job.StopPath, "stop")
        Catch ex As Exception
            ShellLog.Write("write a job's stop file", ex)
        End Try
        Return True
    End Function

    Public Function StopAll() As Integer
        Dim n = 0
        For Each job In _jobs.Where(Function(j) j.State <> StateDone).ToList()
            If StopJob(job.RunId) Then n += 1
        Next
        Return n
    End Function

    ' Continue later: the same command again, in the same folder and place, with --resume for the verbs that continue;
    ' the others start over. A continue the owner did not ask for never carries the origin "owner", so it cannot raise
    ' a Windows prompt by itself.
    Public Function ContinueJob(runId As String, byOwner As Boolean) As HostJob
        Dim job = Find(runId)
        If job Is Nothing OrElse job.State <> StateDone OrElse (job.Verdict <> "Stopped" AndAlso Not job.Interrupted) Then Return Nothing
        If job.External IsNot Nothing Then
            If Not byOwner Then Return Nothing
            Dim extRefusal As String = Nothing
            Return SubmitExternal(job.External, job.Place, job.QueueName, "owner", extRefusal, job.WorkingDir)
        End If
        Dim args As New List(Of String)(job.Args)
        If job.Resumable AndAlso Not HasFlag(args, "--resume") Then
            Dim dash = args.IndexOf("--")
            args.Insert(If(dash >= 0, dash, args.Count), "--resume")
        End If
        Dim origin = If(byOwner, "owner", If(job.Origin = "owner", "script", job.Origin))
        Dim refusal As String = Nothing
        Return Submit(args, job.Place, job.QueueName, origin, refusal, job.WorkingDir)
    End Function

    ' ---- Running -------------------------------------------------------------------------------------------------------

    ' The command line a FileDO CLI job runs with: the run's identity and channels first (CLI-EVENT-STREAM rules 2, 14, 18),
    ' then the handed command, a bounded wait for locked files and the queue's fixed clash rule when the job gave none.
    ' External sibling-program jobs never pass through CommandLine.
    Public Function CommandLine(job As HostJob) As List(Of String)
        If job IsNot Nothing AndAlso job.External IsNot Nothing Then
            Throw New InvalidOperationException("External program jobs never run as FileDO CLI verbs.")
        End If
        Dim extra As New List(Of String)()
        If Not HasFlag(job.Args, "--retry-locked") Then extra.AddRange({"--retry-locked", LockWait})
        If job.Place = PlaceQueue AndAlso (CopyFamily.Contains(job.Verb) OrElse job.Verb = "move") AndAlso Not HasFlag(job.Args, "--on-conflict") Then
            Dim q = Queue(job.QueueName)
            If q IsNot Nothing AndAlso q.ClashRule <> "" Then extra.AddRange({"--on-conflict", q.ClashRule})
        End If
        Dim handed As New List(Of String)(job.Args)
        Dim dash = handed.IndexOf("--")
        handed.InsertRange(If(dash >= 0, dash, handed.Count), extra)
        Dim full As New List(Of String) From {"--events", job.EventsPath, "--stop-file", job.StopPath, "--run-id", job.RunId, "--origin", job.Origin}
        full.AddRange(handed)
        Return full
    End Function

    Private Sub Launch(job As HostJob)
        job.State = StateRunning
        job.StartedAt = DateTime.Now
        Dim started As Boolean
        Try
            If Launcher IsNot Nothing Then
                started = Launcher(job)
            Else
                started = StartProcess(job)
            End If
        Catch ex As System.ComponentModel.Win32Exception When ex.NativeErrorCode = 1223
            Finish(job, "Stopped", 16, "elevation-refused")
            Return
        Catch ex As Exception
            ShellLog.Write("start a job", ex)
            started = False
        End Try
        If Not started Then Finish(job, "Not proven", 2, "start-failed")
        SaveQueue()
    End Sub

    Private Function StartProcess(job As HostJob) As Boolean
        DeleteQuietly(job.StopPath)
        If job.External IsNot Nothing Then Return StartExternalProcess(job)
        Dim psi = CliRunner.NewStartInfo(CliRunner.LocateCLI(), ArgQuoting.JoinArgs(CommandLine(job)),
                                          If(job.WorkingDir <> "", job.WorkingDir, CliRunner.GetAppDataDir()), job.NeedsAdmin)
        Dim p As New Process With {.StartInfo = psi, .EnableRaisingEvents = True}
        If Not psi.UseShellExecute Then
            AddHandler p.OutputDataReceived, Sub(s, e) AddOutput(job, e.Data)
            AddHandler p.ErrorDataReceived, Sub(s, e) AddOutput(job, e.Data)
        End If
        p.Start()
        job.Proc = p
        If Not psi.UseShellExecute Then
            ' Not in the kill-on-close group (FILEDO-0422): the run outlives the tray program; an exit asks it to
            ' stop at its safe point through its stop file instead (StopForExit).
            p.BeginOutputReadLine()
            p.BeginErrorReadLine()
            Try
                p.StandardInput.Close()
            Catch
            End Try
        End If
        Return True
    End Function

    Private Function StartExternalProcess(job As HostJob) As Boolean
        Threading.Interlocked.Exchange(job.ExternalDone, 0)
        job.ExternalVerdict = ""
        job.ExternalExitCode = 0
        job.ExternalReason = ""
        WriteCard(job)
        WriteExternalEvent(job.EventsPath, "run", New Dictionary(Of String, Object) From {
            {"verb", job.Verb}, {"runId", job.RunId}, {"origin", job.Origin},
            {"args", CliRunner.RedactCommandArgs(job.Args)}
        })
        job.ExternalTask = Threading.Tasks.Task.Run(Sub() RunExternalSteps(job))
        Return True
    End Function

    Private Sub RunExternalSteps(job As HostJob)
        Dim ext = job.External
        Dim runsFolder = Path.GetDirectoryName(job.EventsPath)
        If Not String.IsNullOrEmpty(runsFolder) Then Directory.CreateDirectory(runsFolder)
        Dim stepBound = If(ExternalStepTimeoutMs > 0, ExternalStepTimeoutMs, 300000)
        Dim graceBound = If(ExternalStopGraceMs > 0, ExternalStopGraceMs, 5000)
        Dim lastOutcome = ""
        Try
            For stepIndex = 0 To ext.Steps.Count - 1
                If job.StopAsked OrElse File.Exists(job.StopPath) Then
                    ConcludeExternal(job, "Stopped", 16, "stopped", "")
                    Return
                End If
                Dim stepArgs = ext.Steps(stepIndex)
                Dim stepBase = Path.Combine(If(runsFolder, Path.GetTempPath()),
                                            job.RunId & "-step" & stepIndex.ToString(CultureInfo.InvariantCulture))
                Dim resultFile = stepBase & ".result.json"
                Dim stepEventsFile = stepBase & ".events.jsonl"
                DeleteQuietly(resultFile)
                DeleteQuietly(stepEventsFile)
                Dim psi As New ProcessStartInfo(ext.Executable) With {
                    .UseShellExecute = False,
                    .CreateNoWindow = True,
                    .RedirectStandardOutput = True,
                    .RedirectStandardError = True,
                    .RedirectStandardInput = True,
                    .WindowStyle = ProcessWindowStyle.Hidden,
                    .WorkingDirectory = If(job.WorkingDir <> "", job.WorkingDir, If(Path.GetDirectoryName(ext.Executable), ""))
                }
                For Each a In stepArgs
                    psi.ArgumentList.Add(a)
                Next
                If ext.PassJsonFlag AndAlso Not stepArgs.Any(Function(a) String.Equals(a, "--json", StringComparison.OrdinalIgnoreCase)) Then
                    psi.ArgumentList.Add("--json")
                End If
                If ext.PassResultFlag AndAlso Not stepArgs.Any(Function(a) String.Equals(a, "--result", StringComparison.OrdinalIgnoreCase)) Then
                    psi.ArgumentList.Add("--result")
                    psi.ArgumentList.Add(resultFile)
                End If
                If ext.PassEventsFlag Then
                    If Not HasFlag(stepArgs, "--events") Then
                        psi.ArgumentList.Add("--events")
                        psi.ArgumentList.Add(stepEventsFile)
                    End If
                    If Not HasFlag(stepArgs, "--stop-file") Then
                        psi.ArgumentList.Add("--stop-file")
                        psi.ArgumentList.Add(job.StopPath)
                    End If
                End If
                Dim code = 2
                Dim stdOutText = ""
                Dim stdErrText = ""
                Dim resultText = ""
                Dim timedOut = False
                Dim forcedStopKill = False
                Dim stopObservedAt As Long = -1
                Dim stepEventsOffset As Long = 0
                Dim stepChildVerdict = ""
                Dim stepChildReason = ""
                Dim stepChildMessage = ""
                Dim stepSchemaBad = False
                Try
                    Using p = Process.Start(psi)
                        If p Is Nothing Then
                            ConcludeExternal(job, "Not proven", 2, "start-failed", "")
                            Return
                        End If
                        Try
                            p.StandardInput.Close()
                        Catch
                        End Try
                        Dim outTask = p.StandardOutput.ReadToEndAsync()
                        Dim errTask = p.StandardError.ReadToEndAsync()
                        If ext.PassEventsFlag Then
                            Dim stepClock = Stopwatch.StartNew()
                            While Not p.WaitForExit(100)
                                RelayStepEvents(job, stepEventsFile, stepEventsOffset, stepIndex, ext.Steps.Count,
                                                stepChildVerdict, stepChildReason, stepChildMessage, stepSchemaBad)
                                If job.StopAsked OrElse File.Exists(job.StopPath) Then
                                    If stopObservedAt < 0 Then
                                        stopObservedAt = stepClock.ElapsedMilliseconds
                                        If Not File.Exists(job.StopPath) Then
                                            Try
                                                File.WriteAllText(job.StopPath, "stop")
                                            Catch
                                            End Try
                                        End If
                                    ElseIf stepClock.ElapsedMilliseconds - stopObservedAt >= graceBound Then
                                        forcedStopKill = True
                                        Try
                                            p.Kill(entireProcessTree:=True)
                                        Catch
                                        End Try
                                        Exit While
                                    End If
                                End If
                                If stepClock.ElapsedMilliseconds >= stepBound Then
                                    timedOut = True
                                    Try
                                        p.Kill(entireProcessTree:=True)
                                    Catch
                                    End Try
                                    Exit While
                                End If
                            End While
                        Else
                            If Not p.WaitForExit(stepBound) Then
                                timedOut = True
                                Try
                                    p.Kill(entireProcessTree:=True)
                                Catch
                                End Try
                            End If
                        End If
                        Try
                            If outTask.Wait(1000) Then stdOutText = If(outTask.Result, "")
                            If errTask.Wait(1000) Then stdErrText = If(errTask.Result, "")
                        Catch
                        End Try
                        If Not timedOut AndAlso Not forcedStopKill Then code = p.ExitCode
                    End Using
                    If ext.PassEventsFlag Then
                        RelayStepEvents(job, stepEventsFile, stepEventsOffset, stepIndex, ext.Steps.Count,
                                        stepChildVerdict, stepChildReason, stepChildMessage, stepSchemaBad)
                    End If
                    If File.Exists(resultFile) Then
                        Try
                            resultText = File.ReadAllText(resultFile, Encoding.UTF8)
                        Catch
                        End Try
                    End If
                Finally
                    DeleteQuietly(resultFile)
                    DeleteQuietly(stepEventsFile)
                End Try
                For Each ln In (stdOutText & Environment.NewLine & stdErrText).Split({ChrW(10)}, StringSplitOptions.RemoveEmptyEntries)
                    AddOutput(job, ln.TrimEnd(ChrW(13)))
                Next
                If timedOut Then
                    ConcludeExternal(job, "Not proven", 2, "timeout", "")
                    Return
                End If
                If ext.PassEventsFlag AndAlso stepSchemaBad Then
                    ConcludeExternal(job, "Not proven", 2, "schema", "Unsupported CLI-EVENT-STREAM schemaVersion")
                    Return
                End If
                Dim parsedStatus = ""
                Dim parsedReason = ""
                Dim parsedMessage = ""
                Dim parsedOutcome = ""
                ParseExternalReply(stdOutText, stdErrText, resultText, parsedStatus, parsedReason, parsedMessage, parsedOutcome)
                If parsedOutcome <> "" Then lastOutcome = parsedOutcome
                Dim effReason = If(parsedReason <> "", parsedReason, stepChildReason)
                Dim effMessage = If(parsedMessage <> "", parsedMessage, stepChildMessage)
                If ext.PassEventsFlag AndAlso (stopObservedAt >= 0 OrElse job.StopAsked OrElse File.Exists(job.StopPath)) Then
                    ' CLI-EVENT-STREAM rule 15: a recorded defect outranks a stop.
                    If Not forcedStopKill AndAlso (String.Equals(stepChildVerdict, "Failed", StringComparison.Ordinal) OrElse
                                                   String.Equals(parsedStatus, "failed", StringComparison.OrdinalIgnoreCase) OrElse
                                                   code = 1 OrElse code = 20 OrElse code = 21) Then
                        Dim defectCode = If(code = 1 OrElse code = 20 OrElse code = 21, code, 1)
                        ConcludeExternal(job, "Failed", defectCode, If(effReason <> "", effReason, "failed"), effMessage)
                    Else
                        If forcedStopKill Then
                            WriteExternalEvent(job.EventsPath, "note", New Dictionary(Of String, Object) From {{"message", "Stopped after grace period"}})
                        End If
                        ConcludeExternal(job, "Stopped", 16, "stopped", "")
                    End If
                    Return
                End If
                Dim hasEventFailure = ext.PassEventsFlag AndAlso
                                      (String.Equals(stepChildVerdict, "Failed", StringComparison.Ordinal) OrElse
                                       String.Equals(stepChildVerdict, "Not proven", StringComparison.Ordinal) OrElse
                                       String.Equals(stepChildVerdict, "Stopped", StringComparison.Ordinal))
                If code <> 0 OrElse String.Equals(parsedStatus, "refused", StringComparison.OrdinalIgnoreCase) OrElse
                   String.Equals(parsedStatus, "failed", StringComparison.OrdinalIgnoreCase) OrElse hasEventFailure Then
                    Dim effCode = If(code <> 0, code,
                                     If(String.Equals(stepChildVerdict, "Stopped", StringComparison.Ordinal), 16,
                                        If(String.Equals(parsedStatus, "failed", StringComparison.OrdinalIgnoreCase) OrElse
                                           String.Equals(stepChildVerdict, "Failed", StringComparison.Ordinal), 1, 2)))
                    Dim verdict As String
                    If effCode = 16 OrElse (ext.PassEventsFlag AndAlso String.Equals(stepChildVerdict, "Stopped", StringComparison.Ordinal)) Then
                        effCode = 16
                        verdict = "Stopped"
                        If effReason = "" Then effReason = "stopped"
                    ElseIf effCode = 1 OrElse (ext.PassEventsFlag AndAlso (effCode = 20 OrElse effCode = 21 OrElse String.Equals(stepChildVerdict, "Failed", StringComparison.Ordinal))) Then
                        verdict = "Failed"
                        If effReason = "" Then effReason = "failed"
                    Else
                        verdict = "Not proven"
                    End If
                    ConcludeExternal(job, verdict, effCode, effReason, effMessage)
                    Return
                End If
                If ext.PassEventsFlag AndAlso ext.Steps.Count > 1 Then
                    job.Percent = CInt(Math.Floor(((stepIndex + 1) * 100.0) / ext.Steps.Count))
                End If
            Next
            If job.StopAsked OrElse File.Exists(job.StopPath) Then
                ConcludeExternal(job, "Stopped", 16, "stopped", "")
                Return
            End If
            If ext.PassEventsFlag Then
                job.Percent = 100
                job.SecondsLeft = 0
            End If
            ConcludeExternal(job, "Done", 0, lastOutcome, "")
        Catch ex As Exception
            ShellLog.Write("run external program job", ex)
            ConcludeExternal(job, "Not proven", 2, "error", "")
        End Try
    End Sub

    ' Tails one step's CLI-EVENT-STREAM file (rule 4: complete newline-terminated lines only) and relays
    ' non-run, non-result events unchanged into job.EventsPath (APP-COMMANDS item P.2).
    Private Shared Sub RelayStepEvents(job As HostJob, stepEventsPath As String, ByRef offset As Long,
                                       stepIndex As Integer, stepCount As Integer,
                                       ByRef childVerdict As String, ByRef childReason As String,
                                       ByRef childMessage As String, ByRef schemaBad As Boolean)
        If schemaBad OrElse String.IsNullOrEmpty(stepEventsPath) OrElse Not File.Exists(stepEventsPath) Then Return
        Try
            Using fs As New FileStream(stepEventsPath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                If fs.Length < offset Then offset = 0
                If fs.Length = offset Then Return
                fs.Seek(offset, SeekOrigin.Begin)
                Dim buf(CInt(Math.Min(fs.Length - offset, 4 * 1024 * 1024)) - 1) As Byte
                Dim got = fs.Read(buf, 0, buf.Length)
                If got <= 0 Then Return
                Dim lastNl = Array.LastIndexOf(buf, CByte(10), got - 1)
                If lastNl < 0 Then Return
                offset += lastNl + 1
                For Each rawLine In Encoding.UTF8.GetString(buf, 0, lastNl + 1).Split(ChrW(10))
                    Dim line = rawLine.TrimEnd(ChrW(13))
                    If String.IsNullOrWhiteSpace(line) Then Continue For
                    Dim kind = ""
                    Dim relay = True
                    Try
                        Using doc = JsonDocument.Parse(line)
                            Dim root = doc.RootElement
                            If root.ValueKind <> JsonValueKind.Object Then Continue For
                            Dim svEl As JsonElement
                            If root.TryGetProperty("schemaVersion", svEl) Then
                                Dim sv As Integer
                                If svEl.ValueKind <> JsonValueKind.Number OrElse Not svEl.TryGetInt32(sv) OrElse sv > 1 Then
                                    schemaBad = True
                                    Return
                                End If
                            End If
                            kind = AppCommands.GetStrProp(root, "kind")
                            Dim dataEl As JsonElement
                            Dim hasData = root.TryGetProperty("data", dataEl) AndAlso dataEl.ValueKind = JsonValueKind.Object
                            Select Case kind
                                Case "run"
                                    relay = False
                                Case "result"
                                    relay = False
                                    If hasData Then
                                        Dim v = AppCommands.GetStrProp(dataEl, "verdict")
                                        If v <> "" Then childVerdict = v
                                        Dim r = AppCommands.GetStrProp(dataEl, "reason")
                                        If r <> "" Then childReason = r
                                        Dim m = AppCommands.GetStrProp(dataEl, "message")
                                        If m <> "" Then childMessage = m
                                        Dim nums As JsonElement
                                        If dataEl.TryGetProperty("numbers", nums) AndAlso nums.ValueKind = JsonValueKind.Object Then
                                            For Each p In nums.EnumerateObject()
                                                job.Numbers(p.Name) = p.Value.ToString()
                                            Next
                                        End If
                                    End If
                                Case "step"
                                    If hasData Then
                                        Dim sName = AppCommands.GetStrProp(dataEl, "name")
                                        If sName = "" Then sName = AppCommands.GetStrProp(dataEl, "description")
                                        If sName <> "" Then job.StepName = sName
                                    End If
                                Case "progress"
                                    If hasData Then
                                        Dim v As JsonElement
                                        If dataEl.TryGetProperty("secondsLeft", v) AndAlso v.ValueKind = JsonValueKind.Number Then
                                            job.SecondsLeft = v.GetDouble()
                                        End If
                                        Dim stepPct = -1.0
                                        Dim doneB As JsonElement, totalB As JsonElement
                                        Dim doneI As JsonElement, totalI As JsonElement
                                        If dataEl.TryGetProperty("doneBytes", doneB) AndAlso dataEl.TryGetProperty("totalBytes", totalB) AndAlso
                                           doneB.ValueKind = JsonValueKind.Number AndAlso totalB.ValueKind = JsonValueKind.Number AndAlso totalB.GetDouble() > 0 Then
                                            stepPct = Math.Min(100.0, Math.Floor(doneB.GetDouble() * 100.0 / totalB.GetDouble()))
                                        ElseIf dataEl.TryGetProperty("doneItems", doneI) AndAlso dataEl.TryGetProperty("totalItems", totalI) AndAlso
                                               doneI.ValueKind = JsonValueKind.Number AndAlso totalI.ValueKind = JsonValueKind.Number AndAlso totalI.GetDouble() > 0 Then
                                            stepPct = Math.Min(100.0, Math.Floor(doneI.GetDouble() * 100.0 / totalI.GetDouble()))
                                        End If
                                        If stepPct >= 0 Then
                                            job.Percent = CInt(Math.Min(100, Math.Floor(((stepIndex * 100.0) + stepPct) / Math.Max(1, stepCount))))
                                        End If
                                    End If
                                Case "finding", "note"
                                    If hasData Then
                                        Dim msg = AppCommands.GetStrProp(dataEl, "message")
                                        If msg <> "" Then
                                            Dim m = HolderPattern.Match(msg)
                                            If m.Success AndAlso job.Holder = "" Then job.Holder = m.Groups(1).Value.Trim()
                                            If kind = "finding" AndAlso childMessage = "" Then childMessage = msg
                                        End If
                                        Dim detEl As JsonElement
                                        If kind = "finding" AndAlso childReason = "" AndAlso dataEl.TryGetProperty("details", detEl) AndAlso detEl.ValueKind = JsonValueKind.Object Then
                                            Dim detReason = AppCommands.GetStrProp(detEl, "reason")
                                            If detReason <> "" Then childReason = detReason
                                        End If
                                    End If
                            End Select
                        End Using
                    Catch
                        ' Unreadable line is skipped rather than aborting the run.
                        relay = False
                    End Try
                    If relay Then AppendRawExternalEventLine(job.EventsPath, line)
                Next
            End Using
        Catch ex As Exception
            ShellLog.Write("relay external step events", ex)
        End Try
    End Sub

    Private Shared Sub AppendRawExternalEventLine(eventsPath As String, line As String)
        If String.IsNullOrEmpty(eventsPath) OrElse String.IsNullOrEmpty(line) Then Return
        Try
            Directory.CreateDirectory(Path.GetDirectoryName(eventsPath))
            File.AppendAllText(eventsPath, line & vbLf, New UTF8Encoding(False))
        Catch ex As Exception
            ShellLog.Write("append relayed external event", ex)
        End Try
    End Sub

    Private Shared Sub ParseExternalReply(stdOutText As String, stdErrText As String, resultText As String,
                                          ByRef status As String, ByRef reason As String, ByRef message As String,
                                          ByRef outcome As String)
        status = ""
        reason = ""
        message = ""
        outcome = ""
        For Each raw In If(stdOutText, "").Split({ChrW(10)}, StringSplitOptions.RemoveEmptyEntries)
            Dim line = raw.Trim()
            Dim brace = line.IndexOf("{"c)
            If brace < 0 Then Continue For
            Try
                Using doc = JsonDocument.Parse(line.Substring(brace))
                    Dim root = doc.RootElement
                    If root.ValueKind <> JsonValueKind.Object Then Continue For
                    Dim s = AppCommands.GetStrProp(root, "status")
                    Dim r = AppCommands.GetStrProp(root, "reason")
                    Dim m = AppCommands.GetStrProp(root, "message")
                    Dim o = AppCommands.GetStrProp(root, "outcome")
                    Dim dataEl As JsonElement
                    If o = "" AndAlso root.TryGetProperty("data", dataEl) AndAlso dataEl.ValueKind = JsonValueKind.Object Then
                        o = AppCommands.GetStrProp(dataEl, "outcome")
                    End If
                    If s <> "" Then status = s
                    If r <> "" Then reason = r
                    If m <> "" Then message = m
                    If o <> "" Then outcome = o
                End Using
            Catch
            End Try
        Next
        If Not String.IsNullOrWhiteSpace(resultText) Then
            Try
                Using doc = JsonDocument.Parse(resultText)
                    Dim root = doc.RootElement
                    If root.ValueKind = JsonValueKind.Object Then
                        If status = "" Then status = AppCommands.GetStrProp(root, "status")
                        If reason = "" Then reason = AppCommands.GetStrProp(root, "reason")
                        If message = "" Then message = AppCommands.GetStrProp(root, "message")
                        If message = "" Then message = AppCommands.GetStrProp(root, "error")
                        If outcome = "" Then outcome = AppCommands.GetStrProp(root, "outcome")
                        Dim dataEl As JsonElement
                        If outcome = "" AndAlso root.TryGetProperty("data", dataEl) AndAlso dataEl.ValueKind = JsonValueKind.Object Then
                            outcome = AppCommands.GetStrProp(dataEl, "outcome")
                        End If
                    End If
                End Using
            Catch
            End Try
        End If
        If message = "" Then
            For Each raw In (If(stdErrText, "") & ChrW(10) & If(stdOutText, "")).Split({ChrW(10)}, StringSplitOptions.RemoveEmptyEntries)
                Dim clean = raw.Trim()
                If clean.Length > 0 AndAlso Not clean.StartsWith("{", StringComparison.Ordinal) Then
                    message = clean
                    Exit For
                End If
            Next
        End If
    End Sub

    Private Shared Sub ConcludeExternal(job As HostJob, verdict As String, exitCode As Integer, reason As String, message As String)
        If Not String.IsNullOrWhiteSpace(message) AndAlso verdict <> "Done" AndAlso verdict <> "Passed" AndAlso verdict <> "Stopped" Then
            Dim finding As New Dictionary(Of String, Object) From {{"severity", "error"}, {"message", message}}
            If Not String.IsNullOrEmpty(reason) Then finding("details") = New Dictionary(Of String, Object) From {{"reason", reason}}
            WriteExternalEvent(job.EventsPath, "finding", finding)
        End If
        Dim resultData As New Dictionary(Of String, Object) From {{"verdict", verdict}}
        If Not String.IsNullOrEmpty(reason) Then resultData("reason") = reason
        WriteExternalEvent(job.EventsPath, "result", resultData)
        job.ExternalVerdict = verdict
        job.ExternalExitCode = exitCode
        job.ExternalReason = If(reason, "")
        Threading.Interlocked.Exchange(job.ExternalDone, 1)
    End Sub

    Private Shared Sub WriteExternalEvent(eventsPath As String, kind As String, data As Dictionary(Of String, Object))
        If String.IsNullOrEmpty(eventsPath) Then Return
        Try
            Directory.CreateDirectory(Path.GetDirectoryName(eventsPath))
            Dim ev As New Dictionary(Of String, Object) From {
                {"schemaVersion", 1},
                {"ts", DateTimeOffset.Now.ToString("yyyy-MM-ddTHH:mm:ss.fffzzz", CultureInfo.InvariantCulture)},
                {"kind", kind},
                {"data", data}
            }
            File.AppendAllText(eventsPath, JsonSerializer.Serialize(ev, AppCommands.JsonOptions) & vbLf, New UTF8Encoding(False))
        Catch ex As Exception
            ShellLog.Write("write external job event", ex)
        End Try
    End Sub

    Private Shared Sub AddOutput(job As HostJob, line As String)
        If line Is Nothing Then Return
        SyncLock job.Output
            If job.Output.Length < 256 * 1024 Then job.Output.AppendLine(line)
        End SyncLock
    End Sub

    ' One beat of the host (the tray's timer): follow the running jobs, notice the ones that ended, take a waiting job
    ' out when its stop file appears (`job stop --id`), then start what may start.
    Public Sub Tick()
        For Each job In _jobs.ToList()
            If job.State = StateQueued AndAlso File.Exists(job.StopPath) Then
                Finish(job, "Stopped", 16, "stopped-before-start")
                DeleteQuietly(job.StopPath)
            ElseIf job.State = StateRunning AndAlso job.External IsNot Nothing Then
                ReadEvents(job)
                If Threading.Interlocked.CompareExchange(job.ExternalDone, 0, 0) <> 0 Then
                    EndRun(job, job.ExternalVerdict, job.ExternalExitCode, job.ExternalReason)
                End If
            ElseIf job.State = StateRunning AndAlso job.Proc IsNot Nothing Then
                ReadEvents(job)
                Dim exited As Boolean
                Try
                    exited = job.Proc.HasExited
                Catch
                    exited = True
                End Try
                If exited Then
                    Try
                        job.Proc.WaitForExit(1000)
                    Catch
                    End Try
                    ReadEvents(job)
                    Dim code = 2
                    Try
                        code = job.Proc.ExitCode
                    Catch
                    End Try
                    Dim reason = ""
                    Dim info As New CliResultInfo With {.Verdict = job.ResultVerdict}
                    Dim verdict = CliRunner.Judge(code, If(job.ResultVerdict = "", Nothing, info), job.StopAsked, 0, reason)
                    job.Proc.Dispose()
                    job.Proc = Nothing
                    EndRun(job, verdict, code, reason)
                End If
            End If
        Next
        FollowDisks()
        Pump()
    End Sub

    ' The test seam of a fake launcher: a job ends with the verdict given.
    Public Sub CompleteForTest(runId As String, verdict As String, exitCode As Integer, Optional holder As String = "")
        Dim job = Find(runId)
        If job Is Nothing OrElse job.State <> StateRunning Then Return
        job.Holder = holder
        Finish(job, verdict, exitCode, "")
        Pump()
    End Sub

    Private Sub Finish(job As HostJob, verdict As String, exitCode As Integer, reason As String)
        Dim wasWaiting = job.State = StateQueued
        job.State = StateDone
        job.Verdict = verdict
        job.ExitCode = exitCode
        job.Reason = reason
        job.FinishedAt = DateTime.Now
        If job.Holder = "" Then
            Dim m As Match
            SyncLock job.Output
                m = HolderPattern.Match(job.Output.ToString())
            End SyncLock
            If m.Success Then job.Holder = m.Groups(1).Value.Trim()
        End If
        ' The run marks its own card done; a job that never ran (or could not start) or an external program job is marked here.
        If wasWaiting OrElse reason = "start-failed" OrElse reason = "elevation-refused" OrElse
           Launcher IsNot Nothing OrElse job.External IsNot Nothing Then WriteCard(job)
        job.ReportPath = WriteReport(job)
        RaiseEvent JobEnded(job)
        Dim done = _jobs.Where(Function(j) j.State = StateDone).OrderBy(Function(j) j.Seq).ToList()
        For i = 0 To done.Count - KeptDone - 1
            _jobs.Remove(done(i))
        Next
        SaveQueue()
    End Sub

    Private Sub ReadEvents(job As HostJob)
        Try
            If Not File.Exists(job.EventsPath) Then Return
            Using fs As New FileStream(job.EventsPath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                If fs.Length <= job.EventsOffset Then Return
                fs.Seek(job.EventsOffset, SeekOrigin.Begin)
                Dim buf(CInt(Math.Min(fs.Length - job.EventsOffset, 4 * 1024 * 1024)) - 1) As Byte
                Dim n = fs.Read(buf, 0, buf.Length)
                If n <= 0 Then Return
                Dim lastNl = Array.LastIndexOf(buf, CByte(10), n - 1)
                If lastNl < 0 Then Return
                job.EventsOffset += lastNl + 1
                For Each line In Encoding.UTF8.GetString(buf, 0, lastNl + 1).Split(ChrW(10))
                    If line.Trim() <> "" Then ReadEvent(job, line)
                Next
            End Using
        Catch ex As Exception
            ShellLog.Write("read a job's events", ex)
        End Try
    End Sub

    Friend Shared Sub ReadEvent(job As HostJob, line As String)
        Try
            Using doc = JsonDocument.Parse(line)
                Dim root = doc.RootElement
                Dim kindEl As JsonElement, dataEl As JsonElement
                If Not root.TryGetProperty("kind", kindEl) OrElse Not root.TryGetProperty("data", dataEl) Then Return
                If dataEl.ValueKind <> JsonValueKind.Object Then Return
                Dim v As JsonElement
                Select Case kindEl.GetString()
                    Case "step"
                        Dim sName = ""
                        If dataEl.TryGetProperty("name", v) AndAlso v.ValueKind = JsonValueKind.String Then sName = If(v.GetString(), "")
                        If sName = "" AndAlso dataEl.TryGetProperty("description", v) AndAlso v.ValueKind = JsonValueKind.String Then sName = If(v.GetString(), "")
                        If sName <> "" Then job.StepName = sName
                    Case "progress"
                        ' RelayStepEvents sets an event-streaming program's progress itself. Reading the relayed line here
                        ' again would put a finished job back from 100 to its last reported percent.
                        Dim relayedExternal = job.External IsNot Nothing AndAlso job.External.PassEventsFlag
                        If Not relayedExternal Then
                            If dataEl.TryGetProperty("secondsLeft", v) AndAlso v.ValueKind = JsonValueKind.Number Then job.SecondsLeft = v.GetDouble()
                            Dim doneB As JsonElement, totalB As JsonElement
                            Dim doneI As JsonElement, totalI As JsonElement
                            If dataEl.TryGetProperty("doneBytes", doneB) AndAlso dataEl.TryGetProperty("totalBytes", totalB) AndAlso
                               doneB.ValueKind = JsonValueKind.Number AndAlso totalB.ValueKind = JsonValueKind.Number AndAlso totalB.GetDouble() > 0 Then
                                job.Percent = CInt(Math.Min(100, Math.Floor(doneB.GetDouble() * 100 / totalB.GetDouble())))
                            ElseIf dataEl.TryGetProperty("doneItems", doneI) AndAlso dataEl.TryGetProperty("totalItems", totalI) AndAlso
                                   doneI.ValueKind = JsonValueKind.Number AndAlso totalI.ValueKind = JsonValueKind.Number AndAlso totalI.GetDouble() > 0 Then
                                job.Percent = CInt(Math.Min(100, Math.Floor(doneI.GetDouble() * 100 / totalI.GetDouble())))
                            End If
                        End If
                    Case "finding", "note"
                        If dataEl.TryGetProperty("message", v) AndAlso v.ValueKind = JsonValueKind.String Then
                            Dim m = HolderPattern.Match(If(v.GetString(), ""))
                            If m.Success AndAlso job.Holder = "" Then job.Holder = m.Groups(1).Value.Trim()
                        End If
                    Case "result"
                        If dataEl.TryGetProperty("verdict", v) AndAlso v.ValueKind = JsonValueKind.String Then job.ResultVerdict = v.GetString()
                        Dim nums As JsonElement
                        If dataEl.TryGetProperty("numbers", nums) AndAlso nums.ValueKind = JsonValueKind.Object Then
                            For Each p In nums.EnumerateObject()
                                job.Numbers(p.Name) = p.Value.ToString()
                            Next
                        End If
                End Select
            End Using
        Catch
        End Try
    End Sub

    ' ---- Cards and the report ------------------------------------------------------------------------------------------

    Public Function CardPathOf(runId As String) As String
        Dim dir = CardsDir
        If String.IsNullOrEmpty(dir) Then dir = Path.Combine(StateDir(), "run-cards")
        Return Path.Combine(dir, runId & ".json")
    End Function

    ' The card of a job the host holds (FileDO's own state file, schema 1, the shape filedo.exe writes): queued while it
    ' waits, done when it leaves before it ran. The run takes a queued card over when it starts.
    Private Sub WriteCard(job As HostJob)
        Try
            Dim pid As Integer, pidStart As Long
            Using me0 = Process.GetCurrentProcess()
                pid = me0.Id
                pidStart = me0.StartTime.ToFileTimeUtc()
            End Using
            Dim card As New Dictionary(Of String, Object) From {
                {"schemaVersion", 1}, {"runId", job.RunId}, {"verb", job.Verb}, {"state", job.State},
                {"startedAt", If(job.StartedAt.HasValue, job.StartedAt.Value.ToString("yyyy-MM-ddTHH:mm:sszzz", CultureInfo.InvariantCulture), "")},
                {"pid", pid}, {"pidStart", pidStart}, {"eventsPath", job.EventsPath}, {"stopPath", job.StopPath},
                {"disk", job.Disk}, {"origin", job.Origin}, {"args", CliRunner.RedactCommandArgs(job.Args)},
                {"place", job.Place}, {"queue", job.QueueName}
            }
            If job.State = StateDone Then
                card("finishedAt") = DateTime.Now.ToString("yyyy-MM-ddTHH:mm:sszzz", CultureInfo.InvariantCulture)
                card("verdict") = job.Verdict
                card("exitCode") = job.ExitCode
                If job.Reason <> "" Then card("reason") = job.Reason
            ElseIf job.Interrupted Then
                card("reason") = ReasonInterrupted
            ElseIf job.WaitsForDisk <> "" Then
                card("reason") = ReasonDiskWait
            End If
            Directory.CreateDirectory(Path.GetDirectoryName(job.CardPath))
            Dim tmp = job.CardPath & ".tmp"
            File.WriteAllText(tmp, JsonSerializer.Serialize(card, AppCommands.JsonOptions), New UTF8Encoding(False))
            File.Move(tmp, job.CardPath, True)
        Catch ex As Exception
            ShellLog.Write("write a job's run card", ex)
        End Try
    End Sub

    ' The details the end notice opens: the command with every secret redacted, the result and what got in the way.
    Private Function WriteReport(job As HostJob) As String
        Try
            Dim dir = If(String.IsNullOrEmpty(RunsDir), ShellLog.GetReportsDir(), RunsDir)
            Directory.CreateDirectory(dir)
            Dim p = Path.Combine(dir, job.RunId & "-job.txt")
            Dim b As New StringBuilder()
            If job.External IsNot Nothing Then
                b.AppendLine(String.Join(" ", CliRunner.RedactCommandArgs(job.Args)))
            Else
                b.AppendLine("filedo " & String.Join(" ", CliRunner.RedactCommandArgs(job.Args)))
            End If
            b.AppendLine(Localization.T("jobhost_report_result") & ": " & Localization.T("jobhost_result_" & job.ResultWord) & " (" & job.Verdict & ", exit " & job.ExitCode.ToString(CultureInfo.InvariantCulture) & If(job.Reason = "", "", ", " & job.Reason) & ")")
            b.AppendLine(Localization.T("jobhost_report_place") & ": " & PlaceLabel(job))
            If job.LowPriority Then b.AppendLine(Localization.T("jobhost_low_priority"))
            If job.Holder <> "" Then b.AppendLine(Localization.Format(Localization.T("jobhost_report_holder"), job.Holder))
            If job.StartedAt.HasValue Then b.AppendLine(Localization.T("jobhost_report_started") & ": " & job.StartedAt.Value.ToString("g", CultureInfo.CurrentCulture))
            If job.FinishedAt.HasValue Then b.AppendLine(Localization.T("jobhost_report_ended") & ": " & job.FinishedAt.Value.ToString("g", CultureInfo.CurrentCulture))
            b.AppendLine("run " & job.RunId)
            b.AppendLine(job.EventsPath)
            File.WriteAllText(p, b.ToString(), New UTF8Encoding(False))
            Return p
        Catch ex As Exception
            ShellLog.Write("write a job's report", ex)
            Return ""
        End Try
    End Function

    Public Shared Function PlaceLabel(job As HostJob) As String
        Select Case job.Place
            Case PlaceLine : Return Localization.T("jobhost_place_line")
            Case PlaceQueue : Return Localization.Format(Localization.T("jobhost_place_queue"), job.QueueName)
            Case Else : Return Localization.T("jobhost_place_now")
        End Select
    End Function

    ' The text of the end notice: what ended and how.
    Public Shared Function NoticeText(job As HostJob) As String
        Dim text = Localization.Format(Localization.T("jobhost_notice"), job.Verb, Localization.T("jobhost_result_" & job.ResultWord))
        If job.Holder <> "" Then text &= " " & Localization.Format(Localization.T("jobhost_report_holder"), job.Holder)
        Return text
    End Function

    ' ---- Reading a command line ----------------------------------------------------------------------------------------

    Public Shared Function VerbOf(args As IList(Of String)) As String
        If args Is Nothing OrElse args.Count = 0 Then Return ""
        Dim first = If(args(0), "").Trim().ToLowerInvariant()
        ' Target-first lines (`filedo D: test`) name the verb second.
        If LooksLikePath(first) AndAlso args.Count > 1 Then Return If(args(1), "").Trim().ToLowerInvariant()
        Return first
    End Function

    Public Shared Function LooksLikePath(token As String) As Boolean
        If String.IsNullOrEmpty(token) OrElse token.StartsWith("-", StringComparison.Ordinal) Then Return False
        Return Regex.IsMatch(token, "^[A-Za-z]:") OrElse token.StartsWith("\\", StringComparison.Ordinal) OrElse
               token.Contains("\"c) OrElse token.Contains("/"c) OrElse token = "."
    End Function

    Private Shared Function PathTokens(args As IList(Of String)) As List(Of String)
        Dim out As New List(Of String)()
        For i = 0 To args.Count - 1
            Dim a = If(args(i), "")
            If a = "--" Then Exit For
            If LooksLikePath(a) AndAlso Not (i > 0 AndAlso If(args(i - 1), "").StartsWith("--", StringComparison.Ordinal) AndAlso Not If(args(i - 1), "").Contains("="c) AndAlso
                                              ValueFlags.Contains(args(i - 1).ToLowerInvariant())) Then out.Add(a)
        Next
        Return out
    End Function

    Private Shared ReadOnly ValueFlags As String() = {"--items-from", "--plan-out", "--report", "--events", "--stop-file", "--log", "--receipt"}

    ' The path a job writes to: the destination of a two-path verb, else its target.
    Public Shared Function WrittenPath(args As IList(Of String)) As String
        Dim paths = PathTokens(args)
        If paths.Count = 0 Then Return ""
        Return If(TwoPathVerbs.Contains(VerbOf(args)), paths(paths.Count - 1), paths(0))
    End Function

    Public Shared Function HasFlag(args As IEnumerable(Of String), ParamArray names As String()) As Boolean
        For Each a In args
            If a = "--" Then Return False
            Dim key = If(a, "").ToLowerInvariant()
            Dim eq = key.IndexOf("="c)
            If eq > 0 Then key = key.Substring(0, eq)
            If names.Contains(key) Then Return True
        Next
        Return False
    End Function

    Public Shared Function KindOf(args As IList(Of String), diskOf As Func(Of String, String)) As JobKind
        Dim verb = VerbOf(args)
        Select Case verb
            Case "mkdir", "undo"
                Return JobKind.NeverWaits
            Case "delete"
                Return If(HasFlag(args, "--permanent", "--wipe", "--secure"), JobKind.Writes, JobKind.NeverWaits)
            Case "move"
                Dim paths = PathTokens(args)
                If paths.Count >= 2 AndAlso Not HasFlag(args, "--permanent") Then
                    Dim a = SafeRoot(paths(0)), b = SafeRoot(paths(paths.Count - 1))
                    If a <> "" AndAlso String.Equals(a, b, StringComparison.OrdinalIgnoreCase) Then Return JobKind.NeverWaits
                End If
                ' FILEDO-0417: Commander's F6 hands the selection as --items-from; every listed item on the volume of
                ' the destination makes it a move inside one volume too.
                If paths.Count = 1 AndAlso Not HasFlag(args, "--permanent") AndAlso ListOnRoot(args, SafeRoot(paths(0))) Then Return JobKind.NeverWaits
                Return JobKind.Writes
        End Select
        If ReadingVerbs.Contains(verb) Then Return JobKind.Reads
        Dim cmd = CatalogFor(args)
        If cmd IsNot Nothing AndAlso cmd.Reversibility = "read-only" AndAlso verb <> "check-duplicates" Then Return JobKind.Reads
        Return JobKind.Writes
    End Function

    ' True when the job's --items-from list (at most 100,000 lines read) names only items under `root`.
    Private Shared Function ListOnRoot(args As IList(Of String), root As String) As Boolean
        If String.IsNullOrEmpty(root) Then Return False
        Dim at = -1
        For i = 0 To args.Count - 2
            If args(i) = "--" Then Exit For
            If String.Equals(args(i), "--items-from", StringComparison.OrdinalIgnoreCase) Then at = i + 1
        Next
        If at < 0 Then Return False
        Try
            Dim seen = 0
            For Each line In File.ReadLines(args(at))
                Dim t = line.Trim().Trim(""""c).Trim()
                If t.Length = 0 Then Continue For
                seen += 1
                If seen > 100000 OrElse Not String.Equals(SafeRoot(t), root, StringComparison.OrdinalIgnoreCase) Then Return False
            Next
            Return seen > 0
        Catch
            Return False
        End Try
    End Function

    Private Shared Function SafeRoot(p As String) As String
        Try
            Return If(Path.GetPathRoot(Path.GetFullPath(p)), "").TrimEnd("\"c)
        Catch
            Return ""
        End Try
    End Function

    Private Shared Function CatalogFor(args As IList(Of String)) As CatalogCommand
        Try
            Dim verb = VerbOf(args)
            Dim idx = If(LooksLikePath(If(args(0), "")), 2, 1)
            If args.Count > idx AndAlso Not If(args(idx), "").StartsWith("-", StringComparison.Ordinal) AndAlso Not LooksLikePath(args(idx)) Then
                Dim two = CommandCatalog.Resolve(verb & " " & args(idx).ToLowerInvariant())
                If two IsNot Nothing Then Return two
            End If
            Return CommandCatalog.Resolve(verb)
        Catch
            Return Nothing
        End Try
    End Function

    ' Rule 13's class of a handed command (APP-COMMANDS 0.10 item AG.1, Risk): safe only when the catalog calls the
    ' verb read-only; anything unknown or able to write needs the switch.
    Public Shared Function CatalogReadOnly(args As IList(Of String)) As Boolean
        If args Is Nothing OrElse args.Count = 0 Then Return False
        Dim cmd = CatalogFor(args)
        Return cmd IsNot Nothing AndAlso cmd.Reversibility = "read-only"
    End Function

    Public Shared Function NeedsAdminOf(args As IList(Of String)) As Boolean
        Dim cmd = CatalogFor(args)
        Return cmd IsNot Nothing AndAlso cmd.NeedsElevation
    End Function

    ' ---- The disk a path is on: one physical disk, one share, one archive --------------------------------------------

    Private Shared ReadOnly DiskCache As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)

    Public Shared Function DiskKey(p As String) As String
        If String.IsNullOrWhiteSpace(p) Then Return ""
        Dim full As String
        Try
            full = Path.GetFullPath(p)
        Catch
            full = p
        End Try
        If ArchiveExtensions.Any(Function(x) full.EndsWith(x, StringComparison.OrdinalIgnoreCase)) Then Return "archive:" & full.ToLowerInvariant()
        If full.StartsWith("\\", StringComparison.Ordinal) Then
            Dim parts = full.TrimStart("\"c).Split("\"c)
            If parts.Length >= 2 Then Return "share:\\" & parts(0).ToLowerInvariant() & "\" & parts(1).ToLowerInvariant()
            Return "share:" & full.ToLowerInvariant()
        End If
        If full.Length < 2 OrElse full(1) <> ":"c Then Return ""
        Dim vol = full.Substring(0, 2).ToUpperInvariant()
        SyncLock DiskCache
            Dim known As String = Nothing
            If DiskCache.TryGetValue(vol, known) Then Return known
        End SyncLock
        Dim key = "volume:" & vol
        Dim number = PhysicalDiskNumber(vol)
        If number >= 0 Then key = "disk:" & number.ToString(CultureInfo.InvariantCulture)
        SyncLock DiskCache
            DiskCache(vol) = key
        End SyncLock
        Return key
    End Function

    Private Const IoctlVolumeGetVolumeDiskExtents As UInteger = &H560000UI

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Shared Function CreateFile(name As String, access As UInteger, share As UInteger, security As IntPtr,
                                       disposition As UInteger, flags As UInteger, template As IntPtr) As SafeFileHandle
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Shared Function DeviceIoControl(h As SafeFileHandle, code As UInteger, inBuffer As IntPtr, inSize As Integer,
                                            outBuffer As Byte(), outSize As Integer, ByRef returned As Integer, overlapped As IntPtr) As Boolean
    End Function

    ' The first physical disk a volume lies on (a spanned volume counts as its first disk); -1 when Windows does not say.
    Private Shared Function PhysicalDiskNumber(vol As String) As Integer
        Try
            Using h = CreateFile("\\.\" & vol, 0UI, 3UI, IntPtr.Zero, 3UI, 0UI, IntPtr.Zero)
                If h.IsInvalid Then Return -1
                Dim buf(255) As Byte
                Dim got As Integer
                If Not DeviceIoControl(h, IoctlVolumeGetVolumeDiskExtents, IntPtr.Zero, 0, buf, buf.Length, got, IntPtr.Zero) OrElse got < 12 Then Return -1
                If BitConverter.ToInt32(buf, 0) < 1 Then Return -1
                Return BitConverter.ToInt32(buf, 8)
            End Using
        Catch
            Return -1
        End Try
    End Function

    Private Shared Sub DeleteQuietly(p As String)
        Try
            If Not String.IsNullOrEmpty(p) AndAlso File.Exists(p) Then File.Delete(p)
        Catch
        End Try
    End Sub

End Class
