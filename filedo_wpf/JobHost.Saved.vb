Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Nodes
Imports System.Text.RegularExpressions

' The queue kept on disk (FILEDO-0422, FILEDO-0382 section 3 item 10): after every change the host writes its named
' queues and its jobs that have not ended to one file in FileDO's state folder, with a schema version - the Store and
' the desktop build share that folder, so a newer file is never read nor overwritten by an older program. At the next
' start of the tray program the file is read back:
'   - a job that waited waits again, under its own run id;
'   - a job that ran and was stopped by the exit, or cut off without a result (logoff, a crash), comes back as a
'     continuation (--resume for the verbs that continue, the same command again for the others);
'   - a job whose run ended by itself is not brought back; one whose run still goes on is left to it.
' Every job read back waits for the owner's start: nothing starts unattended at the tray's start - unless the owner's
' setting "Continue waiting jobs after I log in" is on (FILEDO-0423, ContinueAtStart): then the jobs that waited start
' again and the cut-off ones that continue go on with --resume. A cut-off job of any other verb comes back as
' "interrupted - run again" and, like a job that needs administrator rights, waits for the owner. Every such decision
' is written to FileDO's log.
Partial Public NotInheritable Class JobHost

    ' The owner's "Continue waiting jobs after I log in", read by the tray program when it starts (FILEDO-0423).
    Public Property ContinueAtStart As Boolean

    Public Const QueueSchema As Integer = 1
    Public Const QueueFileName As String = "job-queue.json"
    Private Const SavedWaiting As String = "waiting"
    Private Const SavedRunning As String = "running"
    Private Const SavedStopped As String = "stopped"

    Private Shared ReadOnly RunIdPattern As New Regex("^j\d{14}-[0-9a-f]{8}$")

    ' Where the queue is kept; empty keeps nothing (tests, a second instance of the window program).
    Public Property QueueFile As String = ""

    ' True when the file on disk was written by a newer FileDO: it is left untouched.
    Public ReadOnly Property QueueFileIsNewer As Boolean
        Get
            Return _queueFileNewer
        End Get
    End Property

    Private _queueFileNewer As Boolean
    Private _loadingQueue As Boolean
    Private _exitStopping As Boolean

    Public ReadOnly Property ExitStopping As Boolean
        Get
            Return _exitStopping
        End Get
    End Property

    ' The exit did not happen after all (a window refused to close): waiting jobs may start again.
    Public Sub CancelExitStop()
        If Not _exitStopping Then Return
        _exitStopping = False
        Pump()
    End Sub

    ' FileDO's state folder, the one filedo.exe keeps its run cards, history and checkpoints in.
    Public Shared Function StateDir() As String
        Dim root = Environment.GetEnvironmentVariable("FILEDO_STATE_DIR")
        If String.IsNullOrEmpty(root) Then root = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "FileDO", "state")
        Return root
    End Function

    Public Shared Function DefaultQueueFile() As String
        Return Path.Combine(StateDir(), QueueFileName)
    End Function

    Public Shared Function ValidRunId(runId As String) As Boolean
        Return Not String.IsNullOrEmpty(runId) AndAlso RunIdPattern.IsMatch(runId)
    End Function

    ' ---- Exit at a safe point ------------------------------------------------------------------------------------------

    ' The tray program exits: every running job is asked to stop at its safe point through its stop file (it is not
    ' killed - it ends by itself, with its checkpoint, never mid-file); the waiting jobs stay in the saved queue.
    Public Function StopForExit() As Integer
        ' While the exit waits for the safe points, no waiting job starts in place of a stopped one.
        _exitStopping = True
        Dim n = 0
        For Each job In _jobs.Where(Function(j) j.State = StateRunning).ToList()
            job.ExitStopped = True
            job.StopAsked = True
            Try
                File.WriteAllText(job.StopPath, "stop")
            Catch ex As Exception
                ShellLog.Write("write a job's stop file at exit", ex)
            End Try
            n += 1
        Next
        SaveQueue()
        Return n
    End Function

    ' ---- Writing -------------------------------------------------------------------------------------------------------

    Private Shared Function SavedState(job As HostJob) As String
        If job.State = StateQueued Then Return SavedWaiting
        If job.State = StateRunning Then Return SavedRunning
        If job.ExitStopped AndAlso job.Verdict = "Stopped" Then Return SavedStopped
        Return ""
    End Function

    Public Sub SaveQueue()
        If String.IsNullOrEmpty(QueueFile) OrElse _queueFileNewer OrElse _loadingQueue Then Return
        Try
            Dim jobs As New List(Of Dictionary(Of String, Object))()
            For Each job In _jobs.OrderBy(Function(j) j.Seq)
                Dim state = SavedState(job)
                If state = "" Then Continue For
                Dim saved As New Dictionary(Of String, Object) From {
                    {"runId", job.RunId}, {"state", state}, {"args", job.Args}, {"place", job.Place}, {"queue", job.QueueName},
                    {"workingDir", job.WorkingDir}, {"origin", job.Origin}, {"eventsPath", job.EventsPath},
                    {"acceptedAt", job.AcceptedAt.ToString("yyyy-MM-ddTHH:mm:sszzz", CultureInfo.InvariantCulture)}
                }
                ' FILEDO-0423, added fields (schema 1 readers skip them): the mark and the disk a job waits for.
                If job.Interrupted Then saved("interrupted") = True
                If job.WaitsForDisk <> "" Then saved("waitDisk") = job.WaitsForDisk
                ' FILEDO-0434: external sibling-program job payload kept for waiting/cut-off jobs.
                If job.External IsNot Nothing Then
                    saved("external") = New Dictionary(Of String, Object) From {
                        {"programKey", job.External.ProgramKey},
                        {"programName", job.External.ProgramName},
                        {"executable", job.External.Executable},
                        {"verb", job.External.Verb},
                        {"destination", job.External.Destination},
                        {"describe", job.External.Describe},
                        {"passJson", job.External.PassJsonFlag},
                        {"passResult", job.External.PassResultFlag},
                        {"passEvents", job.External.PassEventsFlag},
                        {"steps", job.External.Steps}
                    }
                End If
                jobs.Add(saved)
            Next
            Dim queues = _queues.Values.OrderBy(Function(q) q.Name, StringComparer.OrdinalIgnoreCase).
                Select(Function(q) New Dictionary(Of String, Object) From {{"name", q.Name}, {"held", q.Held}, {"clashRule", q.ClashRule}}).ToList()
            Dim doc As New Dictionary(Of String, Object) From {
                {"schemaVersion", QueueSchema},
                {"savedAt", DateTime.Now.ToString("yyyy-MM-ddTHH:mm:sszzz", CultureInfo.InvariantCulture)},
                {"queues", queues}, {"jobs", jobs}
            }
            Directory.CreateDirectory(Path.GetDirectoryName(QueueFile))
            Dim tmp = QueueFile & ".tmp"
            File.WriteAllText(tmp, JsonSerializer.Serialize(doc, AppCommands.JsonOptions), New UTF8Encoding(False))
            File.Move(tmp, QueueFile, True)
        Catch ex As Exception
            ShellLog.Write("keep the job queue on disk", ex)
        End Try
    End Sub

    ' ---- Reading back --------------------------------------------------------------------------------------------------

    ' Reads the saved queue once, at the start of the tray program; the number of jobs brought back.
    Public Function LoadQueue() As Integer
        If String.IsNullOrEmpty(QueueFile) OrElse Not File.Exists(QueueFile) Then Return 0
        Dim root As JsonObject
        Try
            root = TryCast(JsonNode.Parse(File.ReadAllText(QueueFile, Encoding.UTF8)), JsonObject)
        Catch ex As Exception
            ShellLog.Write("read the saved job queue", ex)
            Return 0
        End Try
        If root Is Nothing Then Return 0
        Dim version = IntOf(root, "schemaVersion")
        If version > QueueSchema Then
            _queueFileNewer = True
            ShellLog.Info("the saved job queue has schema " & version.ToString(CultureInfo.InvariantCulture) & ", newer than " &
                          QueueSchema.ToString(CultureInfo.InvariantCulture) & "; left as it is")
            Return 0
        End If
        If version < 1 Then Return 0
        Dim n = 0
        _loadingQueue = True
        Try
            Dim queues = TryCast(root("queues"), JsonArray)
            If queues IsNot Nothing Then
                For Each node In queues.OfType(Of JsonObject)()
                    Dim name = StrOf(node, "name")
                    If Not ValidQueueName(name) Then Continue For
                    Dim q = Queue(name)
                    q.Held = BoolOf(node, "held")
                    Dim rule = StrOf(node, "clashRule")
                    q.ClashRule = If(ClashRules.Contains(rule), rule, "")
                Next
            End If
            Dim jobs = TryCast(root("jobs"), JsonArray)
            If jobs IsNot Nothing Then
                For Each node In jobs.OfType(Of JsonObject)()
                    If RestoreJob(node) IsNot Nothing Then n += 1
                Next
            End If
        Catch ex As Exception
            ShellLog.Write("bring the saved job queue back", ex)
        Finally
            _loadingQueue = False
        End Try
        SaveQueue()
        Pump()
        Return n
    End Function

    Private Function RestoreJob(node As JsonObject) As HostJob
        Dim extNode = TryCast(node("external"), JsonObject)
        If extNode IsNot Nothing Then Return RestoreExternalJob(node, extNode)
        Dim args As New List(Of String)()
        Dim arr = TryCast(node("args"), JsonArray)
        If arr Is Nothing Then Return Nothing
        For Each a In arr
            If a Is Nothing Then Return Nothing
            args.Add(a.ToString())
        Next
        Dim state = StrOf(node, "state")
        Dim runId = StrOf(node, "runId")
        Dim keepId = ""
        Dim cutOff = False
        Select Case state
            Case SavedWaiting
                keepId = runId
            Case SavedRunning, SavedStopped
                Dim outcome = EndOf(StrOf(node, "eventsPath"), runId)
                ' Ended by itself, or still going on without the host: nothing to bring back.
                If outcome = "ended" OrElse outcome = "alive" Then Return Nothing
                args = ContinuationArgs(args)
                cutOff = True
            Case Else
                Return Nothing
        End Select
        Dim origin = StrOf(node, "origin")
        ' Nobody asked again: the origin "owner" is given back only by the owner's start (StartNow).
        If origin = "owner" OrElse origin = "" Then origin = "script"
        Dim place = StrOf(node, "place")
        Dim refusal As String = Nothing
        Dim job = Submit(args, place, StrOf(node, "queue"), origin, refusal, StrOf(node, "workingDir"), keepId, waitForOwner:=True)
        If job Is Nothing Then
            ShellLog.Info("a saved job was not brought back: " & If(refusal, ""))
            Return Nothing
        End If
        ' FILEDO-0423: a cut-off job that cannot continue is "interrupted - run again", also while the setting is off.
        job.Interrupted = BoolOf(node, "interrupted") OrElse (cutOff AndAlso Not job.Resumable)
        job.WaitsForDisk = StrOf(node, "waitDisk")
        If ContinueAtStart Then
            Dim said As String
            If job.Interrupted Then
                said = "interrupted - run again; waits for the owner"
            ElseIf job.NeedsAdmin Then
                said = "needs administrator rights; waits for the owner"
            Else
                job.WaitsForOwner = False
                said = If(cutOff, "continues with --resume", "goes on in its place") &
                       If(job.WaitsForDisk <> "", " once " & job.WaitsForDisk & " is back", "")
            End If
            ShellLog.Info("continue after logon: job " & job.RunId & " (" & job.Verb & ") " & said)
        End If
        If job.Interrupted OrElse job.WaitsForDisk <> "" Then WriteCard(job)
        Return job
    End Function

    ' Brings back a saved external sibling-program job: waiting jobs stay waiting for the owner's start, and cut-off
    ' runs are marked interrupted (never retried automatically, because external writes are not resumable).
    Private Function RestoreExternalJob(node As JsonObject, extNode As JsonObject) As HostJob
        Dim stepsArr = TryCast(extNode("steps"), JsonArray)
        If stepsArr Is Nothing Then Return Nothing
        Dim steps As New List(Of List(Of String))()
        For Each sNode In stepsArr
            Dim sArr = TryCast(sNode, JsonArray)
            If sArr Is Nothing Then Return Nothing
            Dim one As New List(Of String)()
            For Each a In sArr
                If a Is Nothing Then Return Nothing
                one.Add(a.ToString())
            Next
            steps.Add(one)
        Next
        Dim state = StrOf(node, "state")
        Dim runId = StrOf(node, "runId")
        Dim keepId = ""
        Dim cutOff = False
        Select Case state
            Case SavedWaiting
                keepId = runId
            Case SavedRunning, SavedStopped
                Dim outcome = EndOf(StrOf(node, "eventsPath"), runId)
                If outcome = "ended" OrElse outcome = "alive" Then Return Nothing
                cutOff = True
            Case Else
                Return Nothing
        End Select
        Dim ext As New ExternalProgramJob With {
            .ProgramKey = StrOf(extNode, "programKey"),
            .ProgramName = StrOf(extNode, "programName"),
            .Executable = StrOf(extNode, "executable"),
            .Verb = StrOf(extNode, "verb"),
            .Destination = StrOf(extNode, "destination"),
            .Describe = StrOf(extNode, "describe"),
            .PassJsonFlag = If(extNode("passJson") Is Nothing, True, BoolOf(extNode, "passJson")),
            .PassResultFlag = If(extNode("passResult") Is Nothing, True, BoolOf(extNode, "passResult")),
            .PassEventsFlag = If(extNode("passEvents") Is Nothing, False, BoolOf(extNode, "passEvents")),
            .Steps = steps
        }
        Dim refusal As String = Nothing
        Dim job = SubmitExternal(ext, StrOf(node, "place"), StrOf(node, "queue"), "script", refusal,
                                 StrOf(node, "workingDir"), keepId, waitForOwner:=True)
        If job Is Nothing Then
            ShellLog.Info("a saved external job was not brought back: " & If(refusal, ""))
            Return Nothing
        End If
        job.Interrupted = BoolOf(node, "interrupted") OrElse cutOff
        job.WaitsForDisk = StrOf(node, "waitDisk")
        If ContinueAtStart Then
            ShellLog.Info("continue after logon: external job " & job.RunId & " (" & job.Verb & ") waits for the owner")
        End If
        If job.Interrupted OrElse job.WaitsForDisk <> "" Then WriteCard(job)
        Return job
    End Function

    ' The same command again, with --resume for the verbs that continue (as ContinueJob does).
    Public Shared Function ContinuationArgs(args As IList(Of String)) As List(Of String)
        Dim out As New List(Of String)(args)
        If ResumableVerbs.Contains(VerbOf(out)) AndAlso Not HasFlag(out, "--resume") Then
            Dim dash = out.IndexOf("--")
            out.Insert(If(dash >= 0, dash, out.Count), "--resume")
        End If
        Return out
    End Function

    ' How a run of the last start ended: "stopped" (its result says so), "ended" (any other result), "alive" (its own
    ' run card says it still runs) or "cut" (no result and no live run - logoff, a crash).
    Public Function EndOf(eventsPath As String, runId As String) As String
        If Not String.IsNullOrEmpty(eventsPath) AndAlso File.Exists(eventsPath) Then
            Dim probe As New HostJob()
            Try
                For Each line In File.ReadLines(eventsPath)
                    If line.Contains("""result""") Then ReadEvent(probe, line)
                Next
            Catch
            End Try
            If probe.ResultVerdict = "Stopped" Then Return "stopped"
            If probe.ResultVerdict <> "" Then Return "ended"
        End If
        If ValidRunId(runId) AndAlso CardRunsAlive(CardPathOf(runId)) Then Return "alive"
        Return "cut"
    End Function

    Private Shared Function CardRunsAlive(cardPath As String) As Boolean
        Try
            If Not File.Exists(cardPath) Then Return False
            Dim card = TryCast(JsonNode.Parse(File.ReadAllText(cardPath, Encoding.UTF8)), JsonObject)
            If card Is Nothing OrElse StrOf(card, "state") <> StateRunning Then Return False
            Dim pid = IntOf(card, "pid")
            Dim pidStart As Long = 0
            Dim node = card("pidStart")
            If node IsNot Nothing Then Long.TryParse(node.ToString(), NumberStyles.Integer, CultureInfo.InvariantCulture, pidStart)
            If pid <= 0 Then Return False
            Using p = Process.GetProcessById(pid)
                Return pidStart = 0 OrElse p.StartTime.ToFileTimeUtc() = pidStart
            End Using
        Catch
            Return False
        End Try
    End Function

    Private Shared Function StrOf(node As JsonObject, name As String) As String
        Dim v As JsonNode = Nothing
        If node Is Nothing OrElse Not node.TryGetPropertyValue(name, v) OrElse v Is Nothing Then Return ""
        Try
            Return v.GetValue(Of String)()
        Catch
            Return v.ToString()
        End Try
    End Function

    Private Shared Function IntOf(node As JsonObject, name As String) As Integer
        Dim n As Integer
        Return If(Integer.TryParse(StrOf(node, name), NumberStyles.Integer, CultureInfo.InvariantCulture, n), n, 0)
    End Function

    Private Shared Function BoolOf(node As JsonObject, name As String) As Boolean
        Return String.Equals(StrOf(node, name), "true", StringComparison.OrdinalIgnoreCase)
    End Function

End Class
