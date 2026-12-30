Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes

' The jobs strip's reading side (FILEDO-0418). Every FileDO run with an events file has a run card in FileDO's
' state folder (FILEDO-0415): the job host writes the card of a job that waits, the run takes it over when it
' starts and marks it done at its end. The strip reads those cards and each running job's events file
' (CLI-EVENT-STREAM 0.20, Commander is its second reader), so it shows jobs started by another Commander
' window or by a script handed to the host. The files are only read, with sharing, from a remembered offset.

' What the strip says a job is doing; the colour follows it.
Public Enum StripState
    Running
    Waiting
    Done
    Problems
    Stopped
End Enum

' One job as the strip knows it.
Public NotInheritable Class StripJob
    Public Property RunId As String = ""
    Public Property Verb As String = ""
    ' FILEDO-0433: "Step i of N: verb" of a chain's progress, "" for any other job.
    Public Property ChainStep As String = ""
    Public Property CardState As String = ""
    Public Property Origin As String = ""
    Public Property Place As String = ""
    Public Property QueueName As String = ""
    Public Property Args As New List(Of String)()
    Public Property StartedAt As DateTime?
    Public Property FinishedAt As DateTime?
    Public Property SeenFinished As DateTime?
    Public Property EventsPath As String = ""
    Public Property StopPath As String = ""
    Public Property Verdict As String = ""
    Public Property ExitCode As Integer?
    Public Property Reason As String = ""
    Public Property Pid As Integer
    Public Property PidStart As Long
    Public Property Percent As Integer = -1
    Public Property SecondsLeft As Double = -1
    Public Property SpeedBps As Double = -1
    Public Property DoneItems As Long
    Public Property TotalItems As Long
    Public Property DoneBytes As Long
    Public Property TotalBytes As Long
    ' "" (default), "receiving" or "sending" for two-leg and remote transfers.
    Public Property TransferPhase As String = ""
    Public Property Interrupted As Boolean
    ' FILEDO-0419: the clash and failed-item list files and the undo number the run's result named.
    Public Property ClashList As String = ""
    Public Property ClashCount As Integer
    Public Property FailedList As String = ""
    Public Property UndoRun As Long
    ' The findings and notes the run wrote (the details' problems), at most ProblemsKept.
    Public ReadOnly Property Problems As New List(Of String)()
    ' Commander's own words for its own job (Describe of the plan); empty for a job from elsewhere.
    Public Property Describe As String = ""
    ' FILEDO-1641: the files a copy or move names in its progress.
    Public ReadOnly Property Files As New JobFiles()
    Friend EventsOffset As Long
    Friend CardStamp As DateTime
    Friend CardLength As Long
    ' FILEDO-0445: a job this Commander runs itself (7-Zip) has no run card; Cancel stops it.
    Public Property Cancel As Threading.CancellationTokenSource

    Public Const ProblemsKept As Integer = 200

    Public ReadOnly Property State As StripState
        Get
            If Interrupted Then Return StripState.Problems
            Select Case CardState
                Case "queued"
                    Return StripState.Waiting
                Case "running"
                    Return StripState.Running
            End Select
            If String.Equals(Verdict, "Stopped", StringComparison.OrdinalIgnoreCase) Then Return StripState.Stopped
            If String.Equals(Verdict, "Passed", StringComparison.OrdinalIgnoreCase) OrElse
               String.Equals(Verdict, "Done", StringComparison.OrdinalIgnoreCase) Then
                ' The host's end notice says "done" for these words too (JobHost.ResultWord).
                Return If(ExitCode.GetValueOrDefault() = 0, StripState.Done, StripState.Problems)
            End If
            Return StripState.Problems
        End Get
    End Property

    Public ReadOnly Property Ended As Boolean
        Get
            Return Interrupted OrElse (CardState <> "queued" AndAlso CardState <> "running")
        End Get
    End Property

    ' The path the job takes its items from: the --items-from list, else the first path of the command.
    Public ReadOnly Property ItemsFrom As String
        Get
            Dim i = Args.FindIndex(Function(a) String.Equals(a, "--items-from", StringComparison.OrdinalIgnoreCase))
            If i >= 0 AndAlso i + 1 < Args.Count Then Return Args(i + 1)
            Return ""
        End Get
    End Property

    ' The paths of the command line, in order, without the list file.
    Public Function PathArgs() As List(Of String)
        Dim list = ItemsFrom
        Return Args.Where(Function(a) JobFeed.LooksLikePath(a) AndAlso Not String.Equals(a, list, StringComparison.OrdinalIgnoreCase)).ToList()
    End Function

    ' Where the job writes: the last path of a two-path verb, or the one path after "to", or the chain's destination.
    Public ReadOnly Property Destination As String
        Get
            If String.Equals(Verb, "chain", StringComparison.OrdinalIgnoreCase) Then
                Return ClashPlanner.DestinationOf(Args)
            End If
            Dim paths = PathArgs()
            If paths.Count = 0 Then Return ""
            If ItemsFrom <> "" OrElse paths.Count >= 2 Then
                Dim lower = Verb.ToLowerInvariant()
                If JobFeed.TwoPathVerbs.Contains(lower) OrElse lower = "picture resize" OrElse
                   lower = "picture sheet" OrElse lower = "picture shrink" OrElse lower = "convert" Then
                    Return paths(paths.Count - 1)
                End If
            End If
            Return ""
        End Get
    End Property
End Class

' The run cards and events files, read each beat. Cards are parsed again only when they change; events files
' are read from where the last beat stopped, and a line without its end is left for the next beat.
Public NotInheritable Class JobFeed

    Public Shared ReadOnly TwoPathVerbs As String() = {"copy", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy",
                                                       "move", "mirror", "backup", "archive", "offload", "restore", "compare"}

    ' Ended lines that ended well leave after this long; the others stay until removed.
    Public Shared ReadOnly DoneLingers As TimeSpan = TimeSpan.FromSeconds(15)

    Public Property CardsDir As String
    ' Ended jobs that ended before this moment are not shown (the window opened after them).
    Public Property Since As DateTime = DateTime.Now
    ' The test seam: True when the process of a running card is alive.
    Public Property IsAlive As Func(Of Integer, Long, Boolean) = AddressOf ProcessAlive
    Public Property Clock As Func(Of DateTime) = Function() DateTime.Now

    Private ReadOnly _jobs As New Dictionary(Of String, StripJob)(StringComparer.OrdinalIgnoreCase)
    Private ReadOnly _removed As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)

    Public Sub New(Optional cardsDir As String = Nothing)
        Me.CardsDir = If(cardsDir, DefaultCardsDir())
    End Sub

    ' FileDO's state folder (FILEDO_STATE_DIR, else %LOCALAPPDATA%\FileDO\state) and its run-cards folder.
    Public Shared Function DefaultCardsDir() As String
        Dim root = Environment.GetEnvironmentVariable("FILEDO_STATE_DIR")
        If String.IsNullOrEmpty(root) Then root = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "FileDO", "state")
        Return Path.Combine(root, "run-cards")
    End Function

    Public Function Find(runId As String) As StripJob
        Dim job As StripJob = Nothing
        SyncLock _jobs
            If runId IsNot Nothing AndAlso _jobs.TryGetValue(runId, job) Then Return job
        End SyncLock
        Return Nothing
    End Function

    ' A job of Commander's own on the strip beside the cards' jobs.
    Public Sub AddLocal(job As StripJob)
        SyncLock _jobs
            _jobs(job.RunId) = job
        End SyncLock
    End Sub

    ' The line leaves the strip (an ended job; a running one comes back on the next beat).
    Public Sub Remove(runId As String)
        Dim job = Find(runId)
        If job Is Nothing OrElse Not job.Ended Then Return
        SyncLock _jobs
            _removed.Add(runId)
            _jobs.Remove(runId)
        End SyncLock
    End Sub

    ' Removes every ended job that finished cleanly (leaving running, waiting, stopped and problem rows).
    Public Sub ClearDone()
        SyncLock _jobs
            Dim doneIds = _jobs.Values.Where(Function(j) j.Ended AndAlso j.State = StripState.Done).Select(Function(j) j.RunId).ToList()
            For Each id In doneIds
                _removed.Add(id)
                _jobs.Remove(id)
            Next
        End SyncLock
    End Sub

    ' One beat: the cards read again where they changed, the running jobs' events read on, the list returned in the
    ' strip's order - running, waiting, ended (newest first in each).
    Public Function Read() As List(Of StripJob)
        ' The window's timer reads off the window's thread; a direct call (a menu, the self-test) waits its turn.
        SyncLock _jobs
            Return ReadNow()
        End SyncLock
    End Function

    ' FILEDO-0542: the undo list's own reading - every ended run whose card FileDO still keeps, also the ones the
    ' strip no longer shows (ended before this window opened, ended well a minute ago, removed by hand).
    Public Function ReadEnded() As List(Of StripJob)
        Dim whole As New JobFeed(CardsDir) With {.IsAlive = IsAlive, .Clock = Clock}
        whole.ReadNow()
        Dim ended = whole._jobs.Values.Where(Function(j) j.Ended).ToList()
        For Each job In ended
            ' ReadEvents takes at most 4 MiB a call; the result, which names the undo number, is the last line.
            Dim offset As Long
            Do
                offset = job.EventsOffset
                ReadEvents(job)
            Loop While job.EventsOffset > offset
        Next
        Return ended
    End Function

    Private Function ReadNow() As List(Of StripJob)
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Try
            If Directory.Exists(CardsDir) Then
                For Each file In Directory.EnumerateFiles(CardsDir, "*.json")
                    Dim id = Path.GetFileNameWithoutExtension(file)
                    If _removed.Contains(id) Then Continue For
                    seen.Add(id)
                    ReadCard(id, file)
                Next
            End If
        Catch
        End Try
        For Each id In _jobs.Keys.Where(Function(k) Not seen.Contains(k) AndAlso _jobs(k).Cancel Is Nothing).ToList()
            _jobs.Remove(id)
        Next
        Dim now = Clock.Invoke()
        For Each job In _jobs.Values
            If (job.CardState = "running" OrElse job.CardState = "queued") AndAlso Not job.Interrupted Then
                If job.CardState = "running" Then ReadEvents(job)
                If job.Pid > 0 AndAlso Not IsAlive(job.Pid, job.PidStart) Then
                    ' The run may have ended between the card's reading and this look at its process: its last word is
                    ' on the card by now.
                    ReadCard(job.RunId, Path.Combine(CardsDir, job.RunId & ".json"))
                    If job.CardState = "running" OrElse job.CardState = "queued" Then
                        ' The run (or the host that held the waiting job) ended without marking its card: interrupted
                        ' (CLI-EVENT-STREAM rule 10, no result). It counts from the card's last write, so the runs cut
                        ' off before this window opened stay out of the strip.
                        job.Interrupted = True
                        job.Verdict = If(job.Verdict = "", "Not proven", job.Verdict)
                        job.Reason = "no-result"
                        job.SeenFinished = job.CardStamp.ToLocalTime()
                    End If
                End If
            End If
            If job.Ended AndAlso Not job.SeenFinished.HasValue Then job.SeenFinished = If(job.FinishedAt, now)
        Next
        Return _jobs.Values.Where(Function(j) Shown(j, now)).
                            OrderBy(Function(j) Rank(j.State)).
                            ThenByDescending(Function(j) j.StartedAt.GetValueOrDefault(j.SeenFinished.GetValueOrDefault())).ToList()
    End Function

    Private Function Shown(job As StripJob, now As DateTime) As Boolean
        If Not job.Ended Then Return True
        Dim ended = job.SeenFinished.GetValueOrDefault(now)
        If ended < Since Then Return False
        If job.State = StripState.Done Then Return now - ended < DoneLingers
        Return True
    End Function

    Private Shared Function Rank(s As StripState) As Integer
        Select Case s
            Case StripState.Running : Return 0
            Case StripState.Waiting : Return 1
            Case Else : Return 2
        End Select
    End Function

    Private Sub ReadCard(id As String, file As String)
        Dim info As New FileInfo(file)
        Dim job = Find(id)
        If job IsNot Nothing AndAlso job.CardStamp = info.LastWriteTimeUtc AndAlso job.CardLength = info.Length Then Return
        Dim node As JsonNode
        Try
            Using stream As New FileStream(file, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Using reader As New StreamReader(stream, Encoding.UTF8)
                    node = JsonNode.Parse(reader.ReadToEnd())
                End Using
            End Using
        Catch
            Return
        End Try
        If node Is Nothing Then Return
        If job Is Nothing Then
            job = New StripJob() With {.RunId = id}
            _jobs(id) = job
        End If
        job.CardStamp = info.LastWriteTimeUtc
        job.CardLength = info.Length
        job.Verb = Str(node, "verb")
        ' The engine's card names a plain copy by its inner word (dispatch.go, copyFamilyVerbs).
        If String.Equals(job.Verb, "auto-copy", StringComparison.OrdinalIgnoreCase) Then job.Verb = "copy"
        job.CardState = Str(node, "state")
        If job.Interrupted AndAlso job.CardState <> "running" AndAlso job.CardState <> "queued" Then
            job.Interrupted = False
            job.SeenFinished = Nothing
        End If
        job.Origin = Str(node, "origin")
        If node("place") IsNot Nothing Then job.Place = Str(node, "place")
        If node("queue") IsNot Nothing Then job.QueueName = Str(node, "queue")
        job.StartedAt = TimeOf(Str(node, "startedAt"))
        job.FinishedAt = TimeOf(Str(node, "finishedAt"))
        job.StopPath = Str(node, "stopPath")
        job.Verdict = Str(node, "verdict")
        job.Reason = Str(node, "reason")
        job.ExitCode = If(node("exitCode") Is Nothing, CType(Nothing, Integer?), CType(CInt(NumberOf(node("exitCode"))), Integer?))
        ReadCardLists(node, job)
        job.Pid = CInt(NumberOf(node("pid")))
        job.PidStart = NumberOf(node("pidStart"))
        Dim events = Str(node, "eventsPath")
        If Not String.Equals(events, job.EventsPath, StringComparison.OrdinalIgnoreCase) Then
            job.EventsPath = events
            job.EventsOffset = 0
            job.Files.Clear()
        End If
        job.Args.Clear()
        Dim args = TryCast(node("args"), JsonArray)
        If args IsNot Nothing Then
            For Each a In args
                job.Args.Add(If(a?.ToString(), ""))
            Next
        End If
        If job.Ended Then ReadEvents(job)
    End Sub

    ' The clash list and the failed list a run left are named in its card (run_cards.go): the event stream has no
    ' member for them, and the run's own answer goes to the job host.
    Private Shared Sub ReadCardLists(node As JsonNode, job As StripJob)
        Dim clashes = Str(node, "clashList")
        If clashes <> "" Then
            job.ClashList = clashes
            job.ClashCount = ClashPlanner.ReadList(clashes).Count
        End If
        Dim failed = Str(node, "failedList")
        If failed <> "" Then job.FailedList = failed
    End Sub

    Friend Shared Sub ReadCardLists(cardFile As String, job As StripJob)
        Try
            If Not File.Exists(cardFile) Then Return
            Using stream As New FileStream(cardFile, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                ReadCardLists(JsonNode.Parse(stream), job)
            End Using
        Catch
        End Try
    End Sub

    ' Reads the events file on from the last offset (CLI-EVENT-STREAM rules 1-7, 19).
    Friend Shared Sub ReadEvents(job As StripJob)
        If String.IsNullOrEmpty(job.EventsPath) OrElse Not File.Exists(job.EventsPath) Then Return
        Try
            Using stream As New FileStream(job.EventsPath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                If stream.Length < job.EventsOffset Then
                    job.EventsOffset = 0
                    job.Files.Clear()
                End If
                stream.Seek(job.EventsOffset, SeekOrigin.Begin)
                Dim buffer(CInt(Math.Min(stream.Length - job.EventsOffset, 4 * 1024 * 1024)) - 1) As Byte
                Dim got = 0
                While got < buffer.Length
                    Dim n = stream.Read(buffer, got, buffer.Length - got)
                    If n <= 0 Then Exit While
                    got += n
                End While
                Dim start = 0
                For i = 0 To got - 1
                    If buffer(i) = 10 Then
                        ReadEvent(job, Encoding.UTF8.GetString(buffer, start, i - start))
                        start = i + 1
                    End If
                Next
                job.EventsOffset += start
            End Using
        Catch
        End Try
    End Sub

    Friend Shared Sub ReadEvent(job As StripJob, line As String)
        Dim node As JsonNode
        Try
            node = JsonNode.Parse(line.TrimEnd(ChrW(13)))
        Catch
            Return
        End Try
        Dim data = node?("data")
        If data Is Nothing Then Return
        Select Case Str(node, "kind")
            Case "progress"
                Dim message = Str(data, "message")
                If message.StartsWith("Step ", StringComparison.Ordinal) Then job.ChainStep = message.Split({" - "}, StringSplitOptions.None)(0)
                job.DoneItems = NumberOf(data("doneItems"))
                job.TotalItems = NumberOf(data("totalItems"))
                job.DoneBytes = NumberOf(data("doneBytes"))
                job.TotalBytes = NumberOf(data("totalBytes"))
                job.SpeedBps = If(data("speedBps") Is Nothing, -1, DoubleOf(data("speedBps")))
                ' Rule 19: only the producer estimates the time left; absent means unknown.
                job.SecondsLeft = If(data("secondsLeft") Is Nothing, -1, DoubleOf(data("secondsLeft")))
                If job.TotalBytes > 0 Then
                    job.Percent = CInt(Math.Min(100, Math.Floor(job.DoneBytes * 100.0 / job.TotalBytes)))
                ElseIf job.TotalItems > 0 Then
                    job.Percent = CInt(Math.Min(100, Math.Floor(job.DoneItems * 100.0 / job.TotalItems)))
                End If
                job.Files.Take(data)
            Case "finding"
                If job.Problems.Count < StripJob.ProblemsKept Then job.Problems.Add(Str(data, "message"))
            Case "result"
                Dim verdict = Str(data, "verdict")
                If verdict <> "" Then job.Verdict = verdict
                Dim reason = Str(data, "reason")
                If reason <> "" Then job.Reason = reason
                If data("clashList") IsNot Nothing Then job.ClashList = Str(data, "clashList")
                If data("failedList") IsNot Nothing Then job.FailedList = Str(data, "failedList")
                Dim undoRun = RunStore.RunIdIn(data("undo"))
                If undoRun = 0 Then undoRun = RunStore.RunIdIn(data("numbers"))
                If undoRun > 0 Then job.UndoRun = undoRun
                If String.Equals(verdict, "Passed", StringComparison.OrdinalIgnoreCase) OrElse
                   String.Equals(verdict, "Done", StringComparison.OrdinalIgnoreCase) Then
                    job.Percent = 100
                    job.SecondsLeft = 0
                End If
        End Select
    End Sub

    Public Shared Function LooksLikePath(token As String) As Boolean
        If String.IsNullOrEmpty(token) OrElse token.StartsWith("-", StringComparison.Ordinal) Then Return False
        Return token.StartsWith("\\", StringComparison.Ordinal) OrElse (token.Length >= 2 AndAlso token(1) = ":"c AndAlso Char.IsLetter(token(0)))
    End Function

    Private Shared Function Str(node As JsonNode, name As String) As String
        Try
            Dim v = node?(name)
            If v Is Nothing Then Return ""
            Return If(v.GetValue(Of String)(), "")
        Catch
            Return ""
        End Try
    End Function

    Private Shared Function NumberOf(node As JsonNode) As Long
        Try
            If node Is Nothing Then Return 0
            ' A process start time (FILETIME) is past 2^53: read it exactly, a Double would round it and the
            ' run would read as cut off (FILEDO-0545).
            Dim whole As Long
            Dim value = TryCast(node, JsonValue)
            If value IsNot Nothing AndAlso value.TryGetValue(Of Long)(whole) Then Return whole
            Return CLng(Math.Floor(node.GetValue(Of Double)()))
        Catch
            Return 0
        End Try
    End Function

    Private Shared Function DoubleOf(node As JsonNode) As Double
        Try
            Return node.GetValue(Of Double)()
        Catch
            Return -1
        End Try
    End Function

    Private Shared Function TimeOf(text As String) As DateTime?
        Dim t As DateTimeOffset
        If Not String.IsNullOrEmpty(text) AndAlso DateTimeOffset.TryParse(text, CultureInfo.InvariantCulture, DateTimeStyles.None, t) Then Return t.LocalDateTime
        Return Nothing
    End Function

    ' The process of a card is alive when its id runs with the same start time (an id Windows gave again is not it).
    Public Shared Function ProcessAlive(pid As Integer, pidStart As Long) As Boolean
        Try
            Using p = Process.GetProcessById(pid)
                If p.HasExited Then Return False
                If pidStart = 0 Then Return True
                Try
                    Return p.StartTime.ToFileTimeUtc() = pidStart
                Catch
                    Return True
                End Try
            End Using
        Catch
            Return False
        End Try
    End Function

    ' ---- the inks --------------------------------------------------------------------------------------------

    Private Shared ReadOnly DoneHue As Color = Color.FromRgb(&H2E, &H7D, &H32)
    Private Shared ReadOnly ProblemsHue As Color = Color.FromRgb(&HB2, &H6A, &H0)
    Private Shared ReadOnly StoppedHue As Color = Color.FromRgb(&HC6, &H28, &H28)

    ' The ink of a state on the strip's surface: running in the strip's text, waiting in the scheme's "hidden",
    ' the ended states in green, amber and red lifted to 4.5:1 on the strip; in high contrast every state keeps
    ' Windows' own text colour and the state word carries the meaning.
    Public Shared Function StateInk(scheme As PanelScheme, state As StripState) As Color
        Dim back = scheme.ColorOf("jobs.surface")
        Dim text = scheme.ColorOf("jobs.text")
        If String.Equals(scheme.Id, "high-contrast", StringComparison.Ordinal) Then Return text
        Dim ink As Color
        Select Case state
            Case StripState.Running : ink = text
            Case StripState.Waiting : ink = If(scheme.Has("hidden"), scheme.ColorOf("hidden"), text)
            Case StripState.Done : ink = DoneHue
            Case StripState.Problems : ink = ProblemsHue
            Case Else : ink = StoppedHue
        End Select
        If ThemePalette.ContrastRatio(ink, back) < PanelScheme.TextFloor Then ink = PanelScheme.LiftInk(ink, back, PanelScheme.TextFloor)
        Return ink
    End Function
End Class
