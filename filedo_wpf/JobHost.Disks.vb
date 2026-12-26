Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Threading.Tasks

' Disks that drop during a job (FILEDO-0423, FILEDO-0382 section 3 item 11): a run that fails while a disk or share
' it names is gone - a USB disk pulled, a network share dropped - is not reported as a plain failure. A job that can
' continue (the verbs with --resume) waits for that disk or share under a new run id and runs again from where it
' stopped when the tray sees it back; any other job is marked "interrupted - run again" and waits for the owner. A run
' that ends well, or that was asked to stop, is never judged here.
Partial Public NotInheritable Class JobHost

    Public Const ReasonInterrupted As String = "interrupted"
    Public Const ReasonDiskWait As String = "waiting-for-disk"

    ' Test seam: is the root of a disk or share there now. The default asks Windows with a bounded wait, so a share
    ' that does not answer counts as gone and never holds the tray up.
    Public Property RootExists As Func(Of String, Boolean) = AddressOf RootPresent
    Public Property DiskPollEvery As TimeSpan = TimeSpan.FromSeconds(3)

    Private _diskPoll As Task(Of List(Of String))
    Private _diskPolledAt As DateTime = DateTime.MinValue

    Public Shared Function RootPresent(root As String) As Boolean
        Try
            Dim t = Task.Run(Function() Directory.Exists(root))
            Return t.Wait(TimeSpan.FromSeconds(2)) AndAlso t.Result
        Catch
            Return False
        End Try
    End Function

    ' "E:\" or "\\server\share\"; "" when the path has no root.
    Public Shared Function RootOf(p As String) As String
        Try
            Dim r = Path.GetPathRoot(Path.GetFullPath(p))
            If String.IsNullOrEmpty(r) Then Return ""
            Return If(r.EndsWith("\", StringComparison.Ordinal), r, r & "\")
        Catch
            Return ""
        End Try
    End Function

    ' The root of a disk or share the job names that is not there now; "" when every one is. Each root is asked for once.
    Public Function GoneRoot(job As HostJob) As String
        Dim asked As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each p In NamedPaths(job.Args, job.WorkingDir)
            Dim root = RootOf(FullIn(job.WorkingDir, p))
            If root = "" OrElse Not asked.Add(root) Then Continue For
            If Not RootExists(root) Then Return root
        Next
        Return ""
    End Function

    ' Every path a command names: its arguments, the items of its --items-from list and the same of each step of a chain
    ' file. Commander hands a selection as a list and settled clashes as a chain, so the source disk stands only there.
    Private Shared Function NamedPaths(args As IList(Of String), workingDir As String) As List(Of String)
        Dim out = PathTokens(args)
        Try
            Dim list = FlagValue(args, "--items-from")
            If list <> "" Then
                out.AddRange(File.ReadLines(FullIn(workingDir, list)).Take(100000).
                             Select(Function(t) t.Trim().Trim(""""c).Trim()).Where(Function(t) t <> ""))
            End If
            Dim chain = If(VerbOf(args) = "chain", FlagValue(args, "--file"), "")
            If chain <> "" Then
                Dim steps = TryCast(JsonNode.Parse(File.ReadAllText(FullIn(workingDir, chain), Encoding.UTF8))("steps"), JsonArray)
                If steps IsNot Nothing Then
                    For Each s In steps.OfType(Of JsonObject)()
                        Dim stepArgs = TryCast(s("args"), JsonArray)
                        If stepArgs Is Nothing Then Continue For
                        Dim words = stepArgs.Where(Function(a) a IsNot Nothing).Select(Function(a) a.ToString()).ToList()
                        If VerbOf(words) <> "chain" Then out.AddRange(NamedPaths(words, workingDir))
                    Next
                End If
            End If
        Catch
            ' A list or chain file that cannot be read any more names nothing; the arguments still count.
        End Try
        Return out
    End Function

    ' The value of `--flag value` or `--flag=value`; "" when the command has none before "--".
    Private Shared Function FlagValue(args As IList(Of String), flag As String) As String
        For i = 0 To args.Count - 1
            Dim a = If(args(i), "")
            If a = "--" Then Return ""
            If a.StartsWith(flag & "=", StringComparison.OrdinalIgnoreCase) Then Return a.Substring(flag.Length + 1)
            If String.Equals(a, flag, StringComparison.OrdinalIgnoreCase) AndAlso i + 1 < args.Count Then Return If(args(i + 1), "")
        Next
        Return ""
    End Function

    Private Shared Function FullIn(workingDir As String, p As String) As String
        Return If(workingDir <> "" AndAlso Not Path.IsPathRooted(p), Path.Combine(workingDir, p), p)
    End Function

    ' The end of a run: a failure while one of its disks or shares is gone makes the job wait for it, or marks it
    ' interrupted when it cannot continue.
    Private Sub EndRun(job As HostJob, verdict As String, exitCode As Integer, reason As String)
        If verdict <> "Passed" AndAlso verdict <> "Done" AndAlso verdict <> "Stopped" AndAlso Not job.StopAsked Then
            Dim gone = GoneRoot(job)
            If gone <> "" Then
                If job.Resumable Then
                    WaitForDisk(job, gone)
                    Return
                End If
                job.Interrupted = True
                reason = ReasonInterrupted
                ShellLog.Info("job " & job.RunId & " (" & job.Verb & "): " & gone & " went away during the run; interrupted - run again")
            End If
        End If
        Finish(job, verdict, exitCode, reason)
    End Sub

    ' The test seam of a fake launcher that goes through the real end of a run (disks included).
    Public Sub EndForTest(runId As String, verdict As String, exitCode As Integer)
        Dim job = Find(runId)
        If job Is Nothing OrElse job.State <> StateRunning Then Return
        EndRun(job, verdict, exitCode, "")
        Pump()
    End Sub

    ' The job waits in its place for its disk or share, as a continuation (--resume) under a new run id; the run that
    ' failed keeps its own card and result. Nobody asked again, so it never carries the origin "owner" and a job that
    ' needs administrator rights waits for the owner as well.
    Private Sub WaitForDisk(job As HostJob, root As String)
        Dim oldId = job.RunId
        Dim oldCard = job.CardPath
        ' A card the run never took over (it did not start) would show a job that waits for nothing.
        If Launcher IsNot Nothing OrElse CardStateOf(oldCard) = StateQueued Then DeleteQuietly(oldCard)
        job.RunId = NewRunId()
        job.Args = ContinuationArgs(job.Args)
        job.State = StateQueued
        job.WaitsForDisk = root
        job.StartedAt = Nothing
        job.EventsOffset = 0
        job.ResultVerdict = ""
        job.Percent = -1
        job.SecondsLeft = -1
        job.StopAsked = False
        job.Numbers.Clear()
        SyncLock job.Output
            job.Output.Clear()
        End SyncLock
        If job.Origin = "owner" Then job.Origin = "script"
        If job.NeedsAdmin Then job.WaitsForOwner = True
        SetRunPaths(job)
        WriteCard(job)
        ShellLog.Info("job " & oldId & " (" & job.Verb & "): " & root & " went away during the run; it waits for it as " &
                      job.RunId & " and continues with --resume when it is back")
        SaveQueue()
    End Sub

    Private Shared Function CardStateOf(cardPath As String) As String
        Try
            If String.IsNullOrEmpty(cardPath) OrElse Not File.Exists(cardPath) Then Return ""
            Return StrOf(TryCast(JsonNode.Parse(File.ReadAllText(cardPath, Encoding.UTF8)), JsonObject), "state")
        Catch
            Return ""
        End Try
    End Function

    ' One beat: every few seconds the roots the waiting jobs need are asked for off the window thread; the answer is
    ' taken at a later beat.
    Private Sub FollowDisks()
        If _diskPoll IsNot Nothing Then
            If Not _diskPoll.IsCompleted Then Return
            Dim back = If(_diskPoll.Status = TaskStatus.RanToCompletion, _diskPoll.Result, Nothing)
            _diskPoll = Nothing
            If back IsNot Nothing AndAlso back.Count > 0 Then DisksBack(back)
        End If
        Dim roots = DiskWaitRoots()
        If roots.Count = 0 OrElse DateTime.Now - _diskPolledAt < DiskPollEvery Then Return
        _diskPolledAt = DateTime.Now
        Dim check = RootExists
        _diskPoll = Task.Run(Function() roots.Where(Function(r) check(r)).ToList())
    End Sub

    ' The same question at once, on this thread (self-test rows); the number of roots found back.
    Public Function PollDisksNow() As Integer
        Dim back = DiskWaitRoots().Where(Function(r) RootExists(r)).ToList()
        If back.Count > 0 Then DisksBack(back)
        Return back.Count
    End Function

    Private Function DiskWaitRoots() As List(Of String)
        Return _jobs.Where(Function(j) j.State = StateQueued AndAlso j.WaitsForDisk <> "").
                     Select(Function(j) j.WaitsForDisk).Distinct(StringComparer.OrdinalIgnoreCase).ToList()
    End Function

    Private Sub DisksBack(roots As ICollection(Of String))
        For Each job In _jobs.Where(Function(j) j.State = StateQueued AndAlso j.WaitsForDisk <> "" AndAlso
                                                roots.Contains(j.WaitsForDisk, StringComparer.OrdinalIgnoreCase)).ToList()
            ShellLog.Info("job " & job.RunId & " (" & job.Verb & "): " & job.WaitsForDisk & " is back" &
                          If(job.WaitsForOwner, "; it waits for the owner", "; it continues"))
            job.WaitsForDisk = ""
            WriteCard(job)
        Next
        Pump()
        SaveQueue()
    End Sub

End Class
