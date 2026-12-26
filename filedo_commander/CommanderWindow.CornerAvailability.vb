Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text.Json.Nodes

' The availability lamp of CyrFlip in a corner of the bottom bar (FILEDO-0977). Commander checks nothing
' itself: it asks "trafficlight status --summary" at most once a minute and only while it is in front.
' The answer holds counts and no names, and nothing of it is logged or stored.
Partial Public NotInheritable Class CommanderWindow

    Friend Enum LampState
        Unknown = 0
        Ok = 1
        Degraded = 2
        Down = 3
    End Enum

    Private Const LampVerb As String = "trafficlight status"
    Private Const LampCommandSet As String = "1.22"
    Private Shared ReadOnly LampInterval As TimeSpan = TimeSpan.FromSeconds(60)
    ' An answer this old says nothing about now (the window was in the background).
    Private Shared ReadOnly LampTooOld As TimeSpan = TimeSpan.FromSeconds(150)

    Private _lamp As (State As LampState, Count As Integer, Tip As String)
    Private _lampAnswered As DateTime
    Private _lampAsked As DateTime
    Private _lampAsking As Boolean
    ' Why the lamp is empty; decides what a click does. "" after a reading.
    Private _lampReason As String = ""

    ' Test seams.
    Friend CornerInFront As Func(Of Boolean)
    Friend LampClock As Func(Of DateTime) = Function() DateTime.UtcNow

    Private Function LampOwner() As FoundProgram
        Dim owner = FoundProgramByKey("cyrflip")
        If owner Is Nothing OrElse Not owner.Installed OrElse Not IsProgramShown("cyrflip") Then Return Nothing
        Return owner
    End Function

    Friend ReadOnly Property AvailabilityLampOffered As Boolean
        Get
            Return LampOwner() IsNot Nothing
        End Get
    End Property

    ' What the summary means: the worst state and how many places are in it. A stale look, an empty or
    ' switched-off list and a never-checked place are all "not known".
    Friend Shared Function ReadLamp(data As JsonObject) As (State As LampState, Count As Integer, Ok As Integer, Degraded As Integer, Down As Integer)
        Dim number = Function(name As String) As Integer
                         Dim value = 0
                         Dim node = TryCast(data?(name), JsonValue)
                         If node IsNot Nothing AndAlso node.TryGetValue(value) Then Return value
                         Return 0
                     End Function
        Dim word = ""
        Dim wordNode = TryCast(data?("state"), JsonValue)
        If wordNode IsNot Nothing Then wordNode.TryGetValue(word)
        Dim stale = False
        Dim staleNode = TryCast(data?("stale"), JsonValue)
        If staleNode IsNot Nothing Then staleNode.TryGetValue(stale)
        Dim ok = number("ok"), degraded = number("degraded"), down = number("down")
        Dim state = LampState.Unknown
        Dim count = 0
        If Not stale Then
            Select Case word
                Case "ok"
                    state = LampState.Ok
                Case "degraded"
                    state = LampState.Degraded
                    count = degraded
                Case "down"
                    state = LampState.Down
                    count = down
            End Select
        End If
        Return (state, count, ok, degraded, down)
    End Function

    ' The shape changes with the colour, so the four states differ without it.
    Friend Shared Function LampText(state As LampState, count As Integer) As String
        Select Case state
            Case LampState.Ok
                Return ChrW(&H25CF).ToString()
            Case LampState.Degraded
                Return ChrW(&H25B2) & " " & count.ToString(CultureInfo.InvariantCulture)
            Case LampState.Down
                Return ChrW(&H25A0) & " " & count.ToString(CultureInfo.InvariantCulture)
        End Select
        Return ChrW(&H25CB).ToString()
    End Function

    Private Function LampMarkText() As (Text As String, Tip As String)
        Dim owner = LampOwner()
        If owner Is Nothing Then Return Nothing
        AskLamp(owner)
        If _lampReason.Length = 0 AndAlso _lampAnswered <> Nothing AndAlso LampClock.Invoke() - _lampAnswered <= LampTooOld Then
            Return (LampText(_lamp.State, _lamp.Count), _lamp.Tip)
        End If
        Dim key = If(_lampReason.Length = 0, "corner.avail.unknown", "corner.avail." & _lampReason)
        Return (LampText(LampState.Unknown, 0), TT(key))
    End Function

    Private Sub PaintLamp(b As Button)
        If LampOwner() Is Nothing Then Return
        Dim fresh = _lampReason.Length = 0 AndAlso _lampAnswered <> Nothing AndAlso LampClock.Invoke() - _lampAnswered <= LampTooOld
        Select Case If(fresh, _lamp.State, LampState.Unknown)
            Case LampState.Ok
                b.Foreground = Role("Success")
            Case LampState.Degraded
                b.Foreground = Role("Warning")
            Case LampState.Down
                b.Foreground = Role("Danger")
        End Select
    End Sub

    Private Sub AskLamp(owner As FoundProgram)
        Dim now = LampClock.Invoke()
        If _lampAsking OrElse now - _lampAsked < LampInterval Then Return
        If Not If(CornerInFront Is Nothing, IsActive, CornerInFront.Invoke()) Then Return
        _lampAsked = now
        If Not owner.Probe.Verbs.Contains(LampVerb) OrElse
           ProgramFinder.CompareCommandSet(owner.Probe.CommandSet, LampCommandSet) < 0 Then
            _lampReason = "old"
            Return
        End If
        Dim exe = owner.ExeForVerb(LampVerb)
        If String.IsNullOrEmpty(exe) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains(LampVerb)
        Dim passResult = owner.Probe.ResultVerbs.Contains(LampVerb)
        _lampAsking = True
        RunProgramWork(
            Function() CallProgramVerb(owner, LampVerb, exe, New List(Of String) From {"trafficlight", "status", "--summary"},
                                       passJson, passResult, ""),
            Sub(reply)
                _lampAsking = False
                ApplyLampReply(reply)
                If Not ProgramsInline Then UpdateCornerMarks()
            End Sub)
    End Sub

    Private Sub ApplyLampReply(reply As ProgramCallReply)
        If Not reply.Ok Then
            _lampReason = If(reply.Refusal = ProgramRefusalKind.SwitchOff, "switch",
                             If(reply.Reason = "not-running", "stopped",
                                If(reply.Reason = "module-off", "module", "failed")))
            Return
        End If
        Dim read = ReadLamp(reply.Data)
        Dim tip = TF("corner.avail.tip", read.Ok, read.Degraded, read.Down)
        Dim checkedAt As DateTime
        Dim node = TryCast(reply.Data?("lastCheckedUtc"), JsonValue)
        Dim text As String = Nothing
        If node IsNot Nothing AndAlso node.TryGetValue(text) AndAlso
           DateTime.TryParse(text, CultureInfo.InvariantCulture, DateTimeStyles.RoundtripKind, checkedAt) Then
            tip &= " " & TF("corner.avail.checked", checkedAt.ToLocalTime().ToString("t", CultureFor(LanguageCode)))
        End If
        If read.State = LampState.Unknown Then tip = TT("corner.avail.unknown") & " " & tip
        _lamp = (read.State, read.Count, tip)
        _lampAnswered = LampClock.Invoke()
        _lampReason = ""
    End Sub

    ' The next beat asks again, after delaySeconds.
    Private Sub AskLampAgain(delaySeconds As Integer)
        _lampAsked = LampClock.Invoke() - LampInterval + TimeSpan.FromSeconds(delaySeconds)
    End Sub

    ' A click: a stopped CyrFlip is started, a switched-off light or a closed door opens its settings
    ' page, otherwise the board. Commander never turns a switch on itself.
    Private Sub OpenFromLamp()
        Dim owner = LampOwner()
        If owner Is Nothing Then Return
        ' Closed since the last reading: "trafficlight show" would do nothing.
        Dim running = Process.GetProcessesByName(Path.GetFileNameWithoutExtension(owner.InUse.Path))
        Dim reason = If(running.Length = 0, "stopped", _lampReason)
        For Each p In running
            p.Dispose()
        Next
        Select Case reason
            Case "stopped"
                StartCyrFlip(owner)
                AskLampAgain(5)
            Case "module"
                StartCyrFlip(owner, "show", "--page", "traffic-light")
                AskLampAgain(5)
            Case "switch"
                StartCyrFlip(owner, "show", "--page", "external-control")
                AskLampAgain(5)
            Case "old", "failed"
                StartCyrFlip(owner, "show")
            Case Else
                StartCyrFlip(owner, "trafficlight", "show")
        End Select
    End Sub

    Private Sub StartCyrFlip(owner As FoundProgram, ParamArray args As String())
        Dim exe = owner.InUse.Path
        Dim info As New ProcessStartInfo(exe) With {.UseShellExecute = False, .WorkingDirectory = If(Path.GetDirectoryName(exe), "")}
        For Each a In args
            info.ArgumentList.Add(a)
        Next
        Try
            HandOffStart.Invoke(info)
        Catch
            ShowNote(ActiveHost, String.Format(CommanderText.T("cmdline.failed", LanguageCode), owner.Program.Name))
        End Try
    End Sub

    Private Sub CheckFromLamp()
        Dim owner = LampOwner()
        If owner Is Nothing Then Return
        Dim exe = owner.ExeForVerb("trafficlight check")
        If String.IsNullOrEmpty(exe) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("trafficlight check")
        Dim passResult = owner.Probe.ResultVerbs.Contains("trafficlight check")
        RunProgramWork(
            Function() CallProgramVerb(owner, "trafficlight check", exe, New List(Of String) From {"trafficlight", "check", "--all"},
                                       passJson, passResult, ""),
            Sub(reply)
                ' CyrFlip refuses a check by command when a label is also an address; the board can still check.
                ' Its message is not shown: the lamp says nothing about single places.
                If reply.Reason = "label-unsafe" Then
                    ShowNote(ActiveHost, TT("corner.avail.checkOnBoard"))
                    StartCyrFlip(owner, "trafficlight", "show")
                ElseIf Not reply.Ok Then
                    ShowNote(ActiveHost, TT("corner.avail.checkFailed"))
                End If
                AskLampAgain(0)
                UpdateCornerMarks()
            End Sub)
    End Sub

End Class
