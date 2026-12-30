Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.IO.Pipes
Imports System.Security.Principal
Imports System.Text
Imports System.Text.Json.Nodes

' Commander as a client of FileDO's job host (FILEDO-0417). The tray program holds the jobs (FILEDO-0416);
' Commander hands it one FileDO command per action through FileDO's command pipe ("job run", APP-COMMANDS
' item AG.1) with --origin owner, and follows the job through the events file the host names. Commander
' writes the pipe itself, so the host sees FileDO's own Commander as the caller (rule 13, FILEDO-0417
' Assumed). A selection travels as one --items-from list file: one job, one undo, one Recycle Bin batch.

' Where a job goes: Start runs it now, Background puts it on the line of its disk, Queue into a named queue.
Public Enum JobPlace
    Start
    Background
    Queue
End Enum

' FileDO's way of copying: smart (copy picks its strategy), safe for damaged media, verified write.
Public Enum CopyWay
    Smart
    Safe
    Verified
End Enum

' What the person chose: the place, the queue for Queue, the way of copying.
Public NotInheritable Class JobChoice
    Public Property Place As JobPlace = JobPlace.Start
    Public Property QueueName As String = ""
    Public Property Way As CopyWay = CopyWay.Smart
    ' FILEDO-0751: recreate each item's path relative to BaseRoot under the
    ' destination. Opt-in per run (the dialog checkbox), defaulting off; an
    ' empty BaseRoot lets the engine infer the common parent of the selection.
    Public Property KeepTree As Boolean
    Public Property BaseRoot As String = ""
    ' Optional explicit FileDO copy verb (e.g. fastcopy, synccopy, balanced, maxcopy, smartcopy) from the copy-ways toolbar.
    Public Property CopyVerb As String = ""

    Public Shared Function Now_() As JobChoice
        Return New JobChoice()
    End Function
End Class

' Private external sibling-program job payload sent by FileDO's own Commander to the tray host (FILEDO-0434).
Public NotInheritable Class ProgramJobPayload
    Public Property ProgramKey As String = ""
    Public Property ProgramName As String = ""
    Public Property Executable As String = ""
    Public Property Verb As String = ""
    Public Property Destination As String = ""
    Public Property Describe As String = ""
    Public Property PassJsonFlag As Boolean = True
    Public Property PassResultFlag As Boolean = True
    Public Property PassEventsFlag As Boolean = False
    Public ReadOnly Property Steps As New List(Of List(Of String))()
End Class

' One request to the host: the FileDO command (or own-Commander external program job) and where it goes.
Public NotInheritable Class JobRequest
    Public Const InternalProgramJobCommand As String = "commander.program-job"

    Public Property Place As JobPlace = JobPlace.Start
    Public Property QueueName As String = ""
    Public ReadOnly Property Handed As New List(Of String)()
    Public Property WorkingDir As String = ""
    Public Property External As ProgramJobPayload

    Public ReadOnly Property PlaceWord As String
        Get
            Select Case Place
                Case JobPlace.Background
                    Return "line"
                Case JobPlace.Queue
                    Return "queue"
                Case Else
                    Return "now"
            End Select
        End Get
    End Property

    ' The arguments of "job run": its own options, then "--" and the handed command.
    Public Function JobRunArgs() As List(Of String)
        Dim list As New List(Of String) From {"--place", PlaceWord}
        If Place = JobPlace.Queue Then list.AddRange({"--queue", QueueName})
        list.AddRange({"--origin", "owner", "--"})
        list.AddRange(Handed)
        Return list
    End Function

    ' A job with --background / --bg runs at low priority (FileDO's own meaning of the flag).
    Public ReadOnly Property LowPriority As Boolean
        Get
            Return Handed.Any(Function(a) String.Equals(a, "--background", StringComparison.OrdinalIgnoreCase) OrElse
                                          String.Equals(a, "--bg", StringComparison.OrdinalIgnoreCase))
        End Get
    End Property
End Class

' One named queue of the host (`data.queues` of `job list`, FILEDO-0486): its name and whether it is held.
Public NotInheritable Class HostQueue
    Public Property Name As String = ""
    Public Property Held As Boolean
End Class

' The host's answer: accepted with the run id and events file, or refused with its reason.
Public NotInheritable Class JobAnswer
    Public Property Accepted As Boolean
    Public Property RunId As String = ""
    Public Property EventsPath As String = ""
    Public Property State As String = ""
    Public Property ExitCode As Integer
    Public Property Reason As String = ""
    Public Property Message As String = ""
    ' True when no host answered at all (the tray program is not running and could not be started).
    Public Property NoHost As Boolean
    ' The named queues of `job list`; empty for every other verb.
    Public ReadOnly Property Queues As New List(Of HostQueue)()

    Public Shared Function Unreachable(message As String) As JobAnswer
        Return New JobAnswer() With {.NoHost = True, .ExitCode = 11, .Reason = "not-running", .Message = If(message, "")}
    End Function

    ' Reads one response line of APP-COMMANDS rule 7.
    Public Shared Function Parse(line As String) As JobAnswer
        Try
            Dim node = JsonNode.Parse(line)
            Dim status = CStr(node?("status"))
            Dim answer As New JobAnswer() With {
                .Accepted = String.Equals(status, "accepted", StringComparison.Ordinal) OrElse String.Equals(status, "done", StringComparison.Ordinal),
                .ExitCode = If(node?("exitCode") Is Nothing, 1, node("exitCode").GetValue(Of Integer)()),
                .Reason = If(CStr(node?("reason")), ""),
                .Message = If(CStr(node?("message")), "")
            }
            Dim data = node?("data")
            If data IsNot Nothing Then
                answer.RunId = If(CStr(data("runId")), "")
                answer.EventsPath = If(CStr(data("eventsPath")), "")
                answer.State = If(CStr(data("state")), "")
                Dim queues = TryCast(data("queues"), JsonArray)
                If queues IsNot Nothing Then
                    For Each q In queues
                        Dim name = If(CStr(q?("name")), "")
                        If name = "" Then Continue For
                        Dim held = q("held")
                        answer.Queues.Add(New HostQueue() With {.Name = name, .Held = held IsNot Nothing AndAlso held.GetValue(Of Boolean)()})
                    Next
                End If
            End If
            If answer.ExitCode <> 0 Then answer.Accepted = False
            Return answer
        Catch ex As Exception
            Return New JobAnswer() With {.ExitCode = 1, .Reason = "unreadable", .Message = ex.Message}
        End Try
    End Function
End Class

' Where Commander's jobs go: the pipe of the tray program, or a recording sink in the self-test.
Public Interface IJobSink
    Function Submit(request As JobRequest) As JobAnswer
    Function StopJob(runId As String) As JobAnswer
    ' FILEDO-0418, served by the host verbs of FILEDO-0486: start a waiting job now, continue a stopped one, move a
    ' waiting one to another queue, hold or release a queue.
    Function StartNow(runId As String) As JobAnswer
    Function ContinueJob(runId As String) As JobAnswer
    Function MoveJob(runId As String, queueName As String) As JobAnswer
    Function HoldQueue(queueName As String, held As Boolean) As JobAnswer
    ' The host's named queues with their hold; Nothing when no host answers (no tray program is started for it).
    Function Queues() As List(Of HostQueue)
End Interface

' The self-test's host: it records every request and accepts it with an events file in its folder.
Public NotInheritable Class RecordingSink
    Implements IJobSink

    Public ReadOnly Property Requests As New List(Of JobRequest)()
    Public ReadOnly Property Stops As New List(Of String)()
    Public Property Folder As String = ""

    Public Function Submit(request As JobRequest) As JobAnswer Implements IJobSink.Submit
        Requests.Add(request)
        Dim id = "t" & Requests.Count.ToString(CultureInfo.InvariantCulture)
        Return New JobAnswer() With {.Accepted = True, .RunId = id, .EventsPath = Path.Combine(If(Folder, ""), id & ".jsonl"),
                                     .State = If(request.Place = JobPlace.Start, "started", "queued")}
    End Function

    Public Function StopJob(runId As String) As JobAnswer Implements IJobSink.StopJob
        Stops.Add(runId)
        Return New JobAnswer() With {.Accepted = True, .RunId = runId}
    End Function

    ' Every change of mind as "verb id [argument]", in order.
    Public ReadOnly Property Changes As New List(Of String)()

    Public Function StartNow(runId As String) As JobAnswer Implements IJobSink.StartNow
        Changes.Add("start " & runId)
        Return New JobAnswer() With {.Accepted = True, .RunId = runId, .State = "started"}
    End Function

    Public Function ContinueJob(runId As String) As JobAnswer Implements IJobSink.ContinueJob
        Changes.Add("continue " & runId)
        Return New JobAnswer() With {.Accepted = True, .RunId = runId & "-c", .State = "started"}
    End Function

    Public Function MoveJob(runId As String, queueName As String) As JobAnswer Implements IJobSink.MoveJob
        Changes.Add("move " & runId & " " & queueName)
        Return New JobAnswer() With {.Accepted = True, .RunId = runId, .State = "queued"}
    End Function

    Public Function HoldQueue(queueName As String, held As Boolean) As JobAnswer Implements IJobSink.HoldQueue
        Changes.Add(If(held, "hold ", "release ") & queueName)
        Dim q = HostQueues.FirstOrDefault(Function(x) String.Equals(x.Name, queueName, StringComparison.OrdinalIgnoreCase))
        If q Is Nothing Then
            q = New HostQueue() With {.Name = queueName}
            HostQueues.Add(q)
        End If
        q.Held = held
        Return New JobAnswer() With {.Accepted = True}
    End Function

    ' The queues the recorded host holds; Hold and Start change them.
    Public ReadOnly Property HostQueues As New List(Of HostQueue)()

    Public Function Queues() As List(Of HostQueue) Implements IJobSink.Queues
        Return HostQueues.Select(Function(x) New HostQueue() With {.Name = x.Name, .Held = x.Held}).ToList()
    End Function
End Class

' FileDO's command pipe of this user and session (APP-ACTIVATION / APP-COMMANDS rule 7): one request line,
' one response line. When no one listens, the tray program is started and asked again for up to 20 s; every
' caller is off the window's thread.
Public NotInheritable Class PipeJobSink
    Implements IJobSink

    Public Const ConnectMs As Integer = 800
    Public Const ColdStartMs As Integer = 20000
    Private Const RestartMs As Integer = 3000
    Private Shared ReadOnly TurnGate As New Object()
    Private Shared _nextTurn As Long
    Private Shared _turn As Long

    Public Shared Function PipeName() As String
        Dim sid = "unknown"
        Try
            Using id = WindowsIdentity.GetCurrent()
                If id.User IsNot Nothing Then sid = id.User.Value
            End Using
        Catch
        End Try
        Dim session = 0
        Try
            Using p = Process.GetCurrentProcess()
                session = p.SessionId
            End Using
        Catch
        End Try
        Return "FileDO_Commands_" & sid & "_" & session.ToString(CultureInfo.InvariantCulture)
    End Function

    Public Shared Function RequestLine(command As String, args As IEnumerable(Of String), workingDir As String,
                                       Optional wait As String = "accepted") As String
        Dim list As New JsonArray()
        For Each a In args
            list.Add(JsonValue.Create(a))
        Next
        Dim root As New JsonObject() From {
            {"schemaVersion", JsonValue.Create(1)}, {"command", JsonValue.Create(command)}, {"args", list},
            {"origin", JsonValue.Create("owner")}, {"requestId", JsonValue.Create(Guid.NewGuid().ToString("N"))},
            {"wait", JsonValue.Create(If(String.IsNullOrEmpty(wait), "accepted", wait))}
        }
        If Not String.IsNullOrEmpty(workingDir) Then root("workingDir") = JsonValue.Create(workingDir)
        Return root.ToJsonString()
    End Function

    Public Shared Function ExternalRequestLine(request As JobRequest) As String
        Dim ext = request.External
        Dim stepsArr As New JsonArray()
        For Each s In ext.Steps
            Dim one As New JsonArray()
            For Each a In s
                one.Add(JsonValue.Create(a))
            Next
            stepsArr.Add(one)
        Next
        Dim payload As New JsonObject() From {
            {"programKey", JsonValue.Create(ext.ProgramKey)},
            {"programName", JsonValue.Create(ext.ProgramName)},
            {"executable", JsonValue.Create(ext.Executable)},
            {"verb", JsonValue.Create(ext.Verb)},
            {"destination", JsonValue.Create(ext.Destination)},
            {"describe", JsonValue.Create(ext.Describe)},
            {"passJson", JsonValue.Create(ext.PassJsonFlag)},
            {"passResult", JsonValue.Create(ext.PassResultFlag)},
            {"passEvents", JsonValue.Create(ext.PassEventsFlag)},
            {"place", JsonValue.Create(request.PlaceWord)},
            {"steps", stepsArr}
        }
        If request.Place = JobPlace.Queue Then payload("queue") = JsonValue.Create(request.QueueName)
        Dim root As New JsonObject() From {
            {"schemaVersion", JsonValue.Create(1)},
            {"command", JsonValue.Create(JobRequest.InternalProgramJobCommand)},
            {"programJob", payload},
            {"origin", JsonValue.Create("owner")},
            {"requestId", JsonValue.Create(Guid.NewGuid().ToString("N"))},
            {"wait", JsonValue.Create("accepted")}
        }
        If Not String.IsNullOrEmpty(request.WorkingDir) Then root("workingDir") = JsonValue.Create(request.WorkingDir)
        Return root.ToJsonString()
    End Function

    Public Function Submit(request As JobRequest) As JobAnswer Implements IJobSink.Submit
        If request.External IsNot Nothing Then
            Return SendLine(ExternalRequestLine(request), coldStart:=True)
        End If
        Return [Call]("job run", request.JobRunArgs(), request.WorkingDir, coldStart:=True)
    End Function

    Public Function StopJob(runId As String) As JobAnswer Implements IJobSink.StopJob
        Return [Call]("job stop", New List(Of String) From {"--id", runId}, "", coldStart:=False)
    End Function

    Public Function StartNow(runId As String) As JobAnswer Implements IJobSink.StartNow
        Return [Call]("job start", New List(Of String) From {"--id", runId}, "", coldStart:=False)
    End Function

    Public Function ContinueJob(runId As String) As JobAnswer Implements IJobSink.ContinueJob
        Return [Call]("job continue", New List(Of String) From {"--id", runId}, "", coldStart:=True)
    End Function

    Public Function MoveJob(runId As String, queueName As String) As JobAnswer Implements IJobSink.MoveJob
        Return [Call]("job move", New List(Of String) From {"--id", runId, "--queue", queueName}, "", coldStart:=False)
    End Function

    Public Function HoldQueue(queueName As String, held As Boolean) As JobAnswer Implements IJobSink.HoldQueue
        Dim args As New List(Of String) From {"--queue", queueName}
        If Not held Then args.Add("--off")
        ' A hold starts the tray so that it is in place before a job; a release has nothing to do without one.
        Return [Call]("job hold", args, "", coldStart:=held)
    End Function

    Public Function Queues() As List(Of HostQueue) Implements IJobSink.Queues
        Dim answer = [Call]("job list", New List(Of String)(), "", coldStart:=False)
        If answer Is Nothing OrElse Not answer.Accepted Then Return Nothing
        Return answer.Queues
    End Function

    ' Opens FileDO's Settings page via its safe `settings show` command (FILEDO-0773).
    Public Shared Function OpenSettings() As JobAnswer
        Return New PipeJobSink().SendLine(RequestLine("settings show", Array.Empty(Of String)(), "", "done"), coldStart:=True)
    End Function

    Private Function [Call](command As String, args As List(Of String), workingDir As String, coldStart As Boolean) As JobAnswer
        Return SendLine(RequestLine(command, args, workingDir), coldStart)
    End Function

    Private Function SendLine(line As String, coldStart As Boolean) As JobAnswer
        If Not coldStart Then Return If(Send(line, ConnectMs), JobAnswer.Unreachable(""))
        Return HandInTurn(Function(ms) Send(line, ms), AddressOf StartTray, ColdStartMs)
    End Function

    ' Jobs reach the tray program in the order they were handed over, and one start serves them all (FILEDO-0382):
    ' on a busy disk it needs several seconds, and a second F5 in that time must neither start another copy nor
    ' overtake the first. start answers a check of whether what it started still runs, or Nothing when there is
    ' nothing to start.
    Friend Shared Function HandInTurn(ask As Func(Of Integer, JobAnswer), start As Func(Of Func(Of Boolean)), limitMs As Integer) As JobAnswer
        SyncLock TurnGate
            Dim turn = _nextTurn
            _nextTurn += 1
            While _turn <> turn
                Threading.Monitor.Wait(TurnGate)
            End While
        End SyncLock
        Try
            Dim clock = Stopwatch.StartNew()
            Dim startedAt As Long = 0
            Dim alive As Func(Of Boolean) = Nothing
            Dim answer = ask(ConnectMs)
            While answer Is Nothing AndAlso clock.ElapsedMilliseconds < limitMs
                If alive Is Nothing OrElse (Not alive() AndAlso clock.ElapsedMilliseconds - startedAt >= RestartMs) Then
                    alive = start()
                    If alive Is Nothing Then Exit While
                    startedAt = clock.ElapsedMilliseconds
                End If
                Threading.Thread.Sleep(200)
                answer = ask(ConnectMs)
            End While
            Return If(answer, JobAnswer.Unreachable(""))
        Finally
            SyncLock TurnGate
                _turn += 1
                Threading.Monitor.PulseAll(TurnGate)
            End SyncLock
        End Try
    End Function

    ' FILEDO-1986: whether a pipe of this name exists, without taking a server instance. Connect waits its whole
    ' timeout for a pipe nobody made; this answers at once.
    <System.Runtime.InteropServices.DllImport("kernel32.dll", EntryPoint:="WaitNamedPipeW", CharSet:=System.Runtime.InteropServices.CharSet.Unicode, SetLastError:=True)>
    Private Shared Function WaitNamedPipe(name As String, timeoutMs As Integer) As Boolean
    End Function

    Friend Shared Function PipeListens(name As String) As Boolean
        Const fileNotFound As Integer = 2
        If WaitNamedPipe("\\.\pipe\" & name, 1) Then Return True
        Return System.Runtime.InteropServices.Marshal.GetLastWin32Error() <> fileNotFound
    End Function

    ' Nothing when no one listens on the pipe.
    Private Shared Function Send(line As String, connectMs As Integer) As JobAnswer
        Try
            Dim name = PipeName()
            ' The host may be between two instances of its pipe: one more look before saying nobody listens.
            If Not PipeListens(name) Then
                Threading.Thread.Sleep(30)
                If Not PipeListens(name) Then Return Nothing
            End If
            Using pipe As New NamedPipeClientStream(".", name, PipeDirection.InOut, PipeOptions.None)
                pipe.Connect(connectMs)
                Dim bytes = New UTF8Encoding(False).GetBytes(line & vbLf)
                pipe.Write(bytes, 0, bytes.Length)
                pipe.Flush()
                Using reader As New StreamReader(pipe, New UTF8Encoding(False), False, 4096, leaveOpen:=True)
                    Dim answer = reader.ReadLine()
                    If answer Is Nothing Then Return New JobAnswer() With {.ExitCode = 1, .Reason = "no-answer"}
                    Return JobAnswer.Parse(answer)
                End Using
            End Using
        Catch ex As TimeoutException
            Return Nothing
        Catch ex As IOException
            Return Nothing
        End Try
    End Function

    ' FileDO's window program in the tray, found beside filedo.exe.
    Private Shared Function StartTray() As Func(Of Boolean)
        Dim cli = CommandLineRun.FindFileDoCli()
        If cli Is Nothing Then Return Nothing
        Dim win = Path.Combine(Path.GetDirectoryName(cli), "filedo_win.exe")
        If Not File.Exists(win) Then Return Nothing
        Try
            Dim started = Process.Start(New ProcessStartInfo(win) With {.UseShellExecute = False, .Arguments = "--startup --tray",
                                                                        .WorkingDirectory = Path.GetDirectoryName(win)})
            If started Is Nothing Then Return Nothing
            Return Function() Not started.HasExited
        Catch
            Return Nothing
        End Try
    End Function
End Class

' The FileDO commands of Commander's jobs.
Public Module JobPlanner

    ' The handed command of a plan, its selection in one list file; Nothing when the plan is not a job here.
    Public Function Command(plan As RunPlan, listFile As String, way As CopyWay, Optional copyVerb As String = "") As List(Of String)
        Select Case plan.Kind
            Case RunKind.Copy
                Dim verb = If(Not String.IsNullOrWhiteSpace(copyVerb), copyVerb.Trim().ToLowerInvariant(), If(way = CopyWay.Safe, "safecopy", "copy"))
                Dim list As New List(Of String) From {verb, "--items-from", listFile, plan.Destination}
                If plan.KeepTree Then
                    list.Add("--keep-tree")
                    If Not String.IsNullOrEmpty(plan.BaseRoot) Then list.AddRange({"--base-root", plan.BaseRoot})
                End If
                If way = CopyWay.Verified Then list.Add("--verified")
                Return list
            Case RunKind.Move
                Return New List(Of String) From {"move", "--items-from", listFile, "to", plan.Destination, "--yes", "--on-conflict", "keep"}
            Case RunKind.Delete, RunKind.DeleteNow
                Dim list As New List(Of String) From {"delete", "--items-from", listFile, "--yes"}
                If plan.Kind = RunKind.DeleteNow Then list.Add("--permanent")
                Return list
            Case RunKind.Undo
                Return New List(Of String) From {"undo", plan.UndoRunId.ToString(CultureInfo.InvariantCulture)}
            Case RunKind.Extract, RunKind.AddToArchive, RunKind.Pack, RunKind.PackMove, RunKind.Unpack, RunKind.TestArchive
                ' FILEDO-0444: one step as itself, more as one chain file beside the list file - one job either way.
                If plan.Steps.Count = 0 Then Return Nothing
                If plan.Steps.Count = 1 Then Return plan.Steps(0).ToList()
                Dim chainFile = Path.ChangeExtension(listFile, ".chain.json")
                Directory.CreateDirectory(Path.GetDirectoryName(chainFile))
                File.WriteAllText(chainFile, plan.ChainJson(), New UTF8Encoding(False))
                Return New List(Of String) From {"chain", "--file", chainFile}
            Case Else
                Return Nothing
        End Select
    End Function

    Public Function UsesList(kind As RunKind) As Boolean
        Return kind = RunKind.Copy OrElse kind = RunKind.Move OrElse kind = RunKind.Delete OrElse kind = RunKind.DeleteNow
    End Function

    ' The list file of FILEDO-0413: UTF-8 without a BOM, one absolute path per line.
    Public Sub WriteList(listFile As String, items As IEnumerable(Of String))
        Directory.CreateDirectory(Path.GetDirectoryName(listFile))
        File.WriteAllLines(listFile, items, New UTF8Encoding(False))
    End Sub

    ' A typed "filedo <words>" line as FileDO's arguments (quotes group words, as cmd does for FileDO).
    Public Function SplitArgs(text As String) As List(Of String)
        Dim list As New List(Of String)()
        Dim current As New StringBuilder()
        Dim quoted = False
        Dim has = False
        For Each ch In If(text, "")
            If ch = """"c Then
                quoted = Not quoted
                has = True
            ElseIf Char.IsWhiteSpace(ch) AndAlso Not quoted Then
                If has Then list.Add(current.ToString())
                current.Clear()
                has = False
            Else
                current.Append(ch)
                has = True
            End If
        Next
        If has Then list.Add(current.ToString())
        Return list
    End Function

    ' A FileDO batch file (.lst): "filedo from <file>".
    Public Function IsBatchFile(p As String) As Boolean
        Return Not String.IsNullOrEmpty(p) AndAlso String.Equals(Path.GetExtension(p), ".lst", StringComparison.OrdinalIgnoreCase)
    End Function

    Public Function BatchCommand(listFile As String) As List(Of String)
        Return New List(Of String) From {"from", listFile}
    End Function

    ' Queue names offered by F2: the ones used before, newest first, then the starters.
    Public Const QueuesSetting As String = "jobs.queues"
    Public Const QueuesKept As Integer = 10
    Public ReadOnly Starters As String() = {"Queue 1", "NAS", "USB"}

    Public Function QueueNames(used As IEnumerable(Of String)) As List(Of String)
        Dim list As New List(Of String)()
        For Each n In If(used, Enumerable.Empty(Of String)()).Concat(Starters)
            If ValidQueueName(n) AndAlso Not list.Contains(n, StringComparer.OrdinalIgnoreCase) Then list.Add(n)
        Next
        Return list
    End Function

    Public Function Remember(used As IList(Of String), name As String) As List(Of String)
        Dim list As New List(Of String) From {name}
        list.AddRange(If(used, New List(Of String)()).Where(Function(n) Not String.Equals(n, name, StringComparison.OrdinalIgnoreCase)))
        Return list.Take(QueuesKept).ToList()
    End Function

    ' The host's rule for a queue name: a letter or digit first, then letters, digits, spaces, - and _, 32 at most.
    Public Function ValidQueueName(name As String) As Boolean
        If String.IsNullOrEmpty(name) OrElse name.Length > 32 OrElse Not Char.IsLetterOrDigit(name(0)) Then Return False
        Return name.All(Function(c) Char.IsLetterOrDigit(c) OrElse c = " "c OrElse c = "-"c OrElse c = "_"c)
    End Function

    Public Const WaySetting As String = "jobs.copyWay"

    Public Function WayWord(way As CopyWay) As String
        Select Case way
            Case CopyWay.Safe
                Return "safe"
            Case CopyWay.Verified
                Return "verified"
            Case Else
                Return "smart"
        End Select
    End Function

    Public Function WayOf(word As String) As CopyWay
        Select Case If(word, "").ToLowerInvariant()
            Case "safe"
                Return CopyWay.Safe
            Case "verified"
                Return CopyWay.Verified
            Case Else
                Return CopyWay.Smart
        End Select
    End Function
End Module
