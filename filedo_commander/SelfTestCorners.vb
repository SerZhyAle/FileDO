Option Strict On
Option Explicit On
Option Infer On

' The self-test rows of FILEDO-0974 (run from SelfTest.Run): the corner list survives its JSON form,
' the mark moves between the corners, and the fit takes items from the end of the list.
Friend Module SelfTestCorners

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Public Sub Run()
        Dim corners As New CornerSet()
        corners.SetLanguage(True, True)
        corners.Right.Add(BarItem.Button(ButtonKind.Action, "view.hidden"))
        Dim back = CornerSet.Read(corners.ToNode())
        Check("corners: the list survives its file form",
              back.Left.Count = 1 AndAlso CornerSet.IsLanguage(back.Left(0)) AndAlso back.Right.Count = 1 AndAlso back.Right(0).Run.Target = "view.hidden")
        back.SetLanguage(True, False)
        Check("corners: the mark moves to the other corner", back.Left.Count = 0 AndAlso back.Right.Count = 2)
        back.SetLanguage(False, False)
        Check("corners: unticking removes the mark", back.Language() Is Nothing AndAlso back.Count = 1)
        Check("corners: no list reads as empty corners", CornerSet.Read(Nothing).Count = 0)

        Dim marks As New CornerSet()
        marks.OfferSafetyMarks()
        Check("corners: empty corners get no safety marks", marks.Count = 0 AndAlso Not marks.SafetyOffered)
        marks.SetMark(CornerSet.UndoMark, True)
        marks.OfferSafetyMarks()
        Check("corners: whoever uses the corners gets both safety marks",
              marks.Mark(CornerSet.DevicesMark) IsNot Nothing AndAlso marks.Mark(CornerSet.AdminMark) IsNot Nothing)
        marks.SetMark(CornerSet.AdminMark, False)
        Dim again = CornerSet.Read(marks.ToNode())
        again.OfferSafetyMarks()
        Check("corners: a hidden safety mark stays hidden", again.Mark(CornerSet.AdminMark) Is Nothing AndAlso again.Count = 2)
        Dim clip As New CornerSet()
        clip.SetMark(CornerSet.ClipMark, True)
        clip.SetMark(CornerSet.HistoryMark, True)
        Check("corners: the clipboard marks go to the right corner", clip.Right.Count = 2 AndAlso clip.Left.Count = 0)

        ' FILEDO-0976: the meters.
        Dim meters As New CornerSet() With {.ClockAlways = True}
        meters.SetMark(CornerSet.NetworkMark, True)
        Dim read = CornerSet.Read(meters.ToNode())
        Check("corners: the clock choice and a meter survive the file form",
              read.ClockAlways AndAlso read.Mark(CornerSet.NetworkMark) IsNot Nothing)
        Check("corners: a rate is measured only against a fresh baseline",
              CornerMeters.Rate(100, 1100, 1) = 1000 AndAlso CornerMeters.Rate(100, 1100, 10) < 0 AndAlso
              CornerMeters.Rate(100, 1100, -1) < 0 AndAlso CornerMeters.Rate(200, 100, 1) < 0)

        ' FILEDO-0977: the availability lamp.
        Dim lamp = Function(json As String) CommanderWindow.ReadLamp(TryCast(System.Text.Json.Nodes.JsonNode.Parse(json), System.Text.Json.Nodes.JsonObject))
        Dim down = lamp("{""state"":""down"",""ok"":5,""down"":1,""stale"":false}")
        Check("corners: a place that does not answer is a red square with its number",
              down.State = CommanderWindow.LampState.Down AndAlso down.Count = 1 AndAlso down.Ok = 5)
        Check("corners: stale, empty and switched-off readings are not known",
              lamp("{""state"":""ok"",""stale"":true}").State = CommanderWindow.LampState.Unknown AndAlso
              lamp("{""state"":""none""}").State = CommanderWindow.LampState.Unknown AndAlso
              lamp("{""state"":""off""}").State = CommanderWindow.LampState.Unknown)
        Check("corners: the four lamp states differ without colour",
              {CommanderWindow.LampState.Unknown, CommanderWindow.LampState.Ok, CommanderWindow.LampState.Degraded, CommanderWindow.LampState.Down}.
                  Select(Function(s) CommanderWindow.LampText(s, 1)(0)).Distinct().Count() = 4)

        Dim widths = New Double() {30, 30}
        Dim all = CornerSet.Fit(widths, widths, 120, 20)
        Dim some = CornerSet.Fit(widths, widths, 100, 20)
        Dim none = CornerSet.Fit(widths, widths, 10, 20)
        Check("corners: all fit without the more button", all.Left = 2 AndAlso all.Right = 2)
        Check("corners: the end of the list goes first", some.Left = 2 AndAlso some.Right = 0, some.ToString())
        Check("corners: no room leaves nothing", none.Left = 0 AndAlso none.Right = 0)
        Check("corners: every text has five languages", CornerTexts.Missing().Count = 0, String.Join("; ", CornerTexts.Missing()))
    End Sub

End Module
