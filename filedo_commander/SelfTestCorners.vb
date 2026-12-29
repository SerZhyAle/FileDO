Option Strict On
Option Explicit On
Option Infer On

Imports System.Runtime.InteropServices
Imports System.Threading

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
        CheckCornerClipboardBound()
    End Sub

    Private Sub CheckCornerClipboardBound()
        Dim cache As New ExchangeClipboard.BoundedClipCache(Of CommanderWindow.ClipFiles)()
        Dim callerId = Thread.CurrentThread.ManagedThreadId
        Dim readThreadId = callerId
        Dim readApartment = ApartmentState.Unknown
        Dim quickCalls = 0
        Dim quickDone As New ManualResetEventSlim(False)
        Dim quickStart = cache.Read(1UI,
                                    Function()
                                        Interlocked.Increment(quickCalls)
                                        readThreadId = Thread.CurrentThread.ManagedThreadId
                                        readApartment = Thread.CurrentThread.GetApartmentState()
                                        Return New CommanderWindow.ClipFiles() With {.Files = New List(Of String) From {"a.txt"}}
                                    End Function,
                                    TimeSpan.FromSeconds(3),
                                    Sub() quickDone.Set())
        Dim quickNotified = quickDone.Wait(TimeSpan.FromSeconds(3))
        Dim quickExitClock = Diagnostics.Stopwatch.StartNew()
        While cache.IsBusy AndAlso quickExitClock.ElapsedMilliseconds < 2000
            Thread.Sleep(10)
        End While
        Dim quickHit = cache.Read(1UI, Function()
                                           Interlocked.Increment(quickCalls)
                                           Return Nothing
                                       End Function, TimeSpan.FromSeconds(3), Nothing)
        Dim quickOk = quickStart Is Nothing AndAlso quickNotified AndAlso readThreadId <> callerId AndAlso
                      readApartment = ApartmentState.STA AndAlso quickHit IsNot Nothing AndAlso
                      quickHit.Files.Count = 1 AndAlso Volatile.Read(quickCalls) = 1

        Dim silentCalls = 0
        Dim silentEntered As New ManualResetEventSlim(False)
        Dim releaseSilent As New ManualResetEventSlim(False)
        Dim silentClock = Diagnostics.Stopwatch.StartNew()
        Dim silentFirst = cache.Read(2UI,
                                     Function()
                                         Interlocked.Increment(silentCalls)
                                         silentEntered.Set()
                                         releaseSilent.Wait(TimeSpan.FromSeconds(5))
                                         Return New CommanderWindow.ClipFiles() With {.Files = New List(Of String) From {"late.txt"}}
                                     End Function,
                                     TimeSpan.FromMilliseconds(150),
                                     Nothing)
        Dim nonBlocking = silentFirst Is Nothing AndAlso silentClock.ElapsedMilliseconds < 150
        Dim entered = silentEntered.Wait(TimeSpan.FromSeconds(2))
        Dim silentRepeat = cache.Read(2UI, Function()
                                               Interlocked.Increment(silentCalls)
                                               Return Nothing
                                           End Function, TimeSpan.FromMilliseconds(150), Nothing)
        Thread.Sleep(260)
        Dim busyPastBound = cache.IsBusy
        releaseSilent.Set()
        Dim exitClock = Diagnostics.Stopwatch.StartNew()
        While cache.IsBusy AndAlso exitClock.ElapsedMilliseconds < 2000
            Thread.Sleep(10)
        End While
        Dim suppressed = cache.Read(2UI, Function()
                                             Interlocked.Increment(silentCalls)
                                             Return New CommanderWindow.ClipFiles() With {.Files = New List(Of String) From {"retry.txt"}}
                                         End Function, TimeSpan.FromSeconds(3), Nothing)
        Dim silentOk = nonBlocking AndAlso entered AndAlso silentRepeat Is Nothing AndAlso busyPastBound AndAlso
                       Not cache.IsBusy AndAlso suppressed Is Nothing AndAlso Volatile.Read(silentCalls) = 1

        Dim releaseQueue As New ManualResetEventSlim(False)
        Dim queueEntered As New ManualResetEventSlim(False)
        Dim retrySignal As New ManualResetEventSlim(False)
        Dim afterCalls = 0
        cache.Read(3UI,
                   Function()
                       queueEntered.Set()
                       releaseQueue.Wait(TimeSpan.FromSeconds(5))
                       Return Nothing
                   End Function,
                   TimeSpan.FromMilliseconds(150),
                   Nothing)
        Dim queueEnteredOk = queueEntered.Wait(TimeSpan.FromSeconds(2))
        Thread.Sleep(260)
        cache.Read(4UI, Function()
                            Interlocked.Increment(afterCalls)
                            Return Nothing
                        End Function, TimeSpan.FromSeconds(3), Sub() retrySignal.Set())
        Dim heldBeforeExit = Volatile.Read(afterCalls) = 0
        releaseQueue.Set()
        Dim retryNotified = retrySignal.Wait(TimeSpan.FromSeconds(3))
        Dim queueOk = queueEnteredOk AndAlso heldBeforeExit AndAlso retryNotified

        Dim errNotified = False
        Dim errDone As New ManualResetEventSlim(False)
        cache.Read(5UI, Function() As CommanderWindow.ClipFiles
                            Throw New ExternalException("busy")
                        End Function, TimeSpan.FromSeconds(3), Sub() errNotified = True)
        Dim errExitClock = Diagnostics.Stopwatch.StartNew()
        While cache.IsBusy AndAlso errExitClock.ElapsedMilliseconds < 2000
            Thread.Sleep(10)
        End While
        Dim errRetried = False
        cache.Read(5UI, Function()
                            errRetried = True
                            Return New CommanderWindow.ClipFiles() With {.Files = New List(Of String) From {"ok.txt"}}
                        End Function, TimeSpan.FromSeconds(3), Sub() errDone.Set())
        Dim errOk = Not errNotified AndAlso errDone.Wait(TimeSpan.FromSeconds(3)) AndAlso errRetried

        Check("corners: corner clipboard read runs off thread with a bound",
              ExchangeClipboard.RenderBound = TimeSpan.FromSeconds(5) AndAlso quickOk AndAlso silentOk AndAlso queueOk AndAlso errOk,
              $"quick={quickOk} silent={silentOk} queue={queueOk} err={errOk}")
    End Sub

End Module
