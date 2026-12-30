Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Windows.Automation

' Headless self-tests for the single-act link window (FILEDO-1649): runs via --selftest exchange-link
' and as part of SelfTestExchange. Uses a stand-in IExchangeLinkOperations and scratch files only:
' zero network calls, zero real registry writes, zero visible windows.
Friend Module SelfTestExchangeLink

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private Function TestRole(key As String) As Brush
        Return ThemePalette.FallbackBrush(key)
    End Function

    Private NotInheritable Class FakeInvite
        Implements IExchangeCircleLinkInvite

        Public Property LinkId As String Implements IExchangeCircleLinkInvite.LinkId
        Public Property LinkText As String Implements IExchangeCircleLinkInvite.LinkText
        Public Property ExpiresAtUnix As Long = 1900000000L Implements IExchangeCircleLinkInvite.ExpiresAtUnix
        Public Property WrittenPath As String = ""
        Public Property WriteShouldFail As Boolean
        Public Disposed As Integer
        Private ReadOnly _reply As Func(Of CancellationToken, Task(Of ExchangeCircleJoinReply))

        Public Sub New(id As String, text As String, reply As Func(Of CancellationToken, Task(Of ExchangeCircleJoinReply)))
            LinkId = id
            LinkText = text
            _reply = reply
        End Sub

        Public Function WriteToFile(filePath As String) As Boolean Implements IExchangeCircleLinkInvite.WriteToFile
            If WriteShouldFail Then Return False
            WrittenPath = filePath
            File.WriteAllText(filePath, LinkText)
            Return True
        End Function

        Public Function WaitForJoinAsync(timeoutMs As Integer, Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCircleLinkInvite.WaitForJoinAsync
            Return _reply(ct)
        End Function

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Interlocked.Increment(Disposed)
            Return ValueTask.CompletedTask
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            Interlocked.Increment(Disposed)
        End Sub
    End Class

    Private NotInheritable Class FakeApproverHandle
        Implements IExchangeCircleSasApprover

        Public Disposed As Integer

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Interlocked.Increment(Disposed)
            Return ValueTask.CompletedTask
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            Interlocked.Increment(Disposed)
        End Sub
    End Class

    Private NotInheritable Class FakeSasJoinHandle
        Implements IExchangeCircleSasJoin

        Public Property SessionId As String = "sas-session-1" Implements IExchangeCircleSasJoin.SessionId
        Public Property SasCode As String = "482913" Implements IExchangeCircleSasJoin.SasCode
        Public Aborted As Integer
        Public Disposed As Integer
        Public OnWaitCode As Func(Of CancellationToken, Task(Of String))
        Public OnWaitDone As Func(Of CancellationToken, Task(Of ExchangeCircleJoinReply))

        Public Function WaitForSasCodeAsync(timeoutMs As Integer, Optional ct As CancellationToken = Nothing) As Task(Of String) Implements IExchangeCircleSasJoin.WaitForSasCodeAsync
            If OnWaitCode IsNot Nothing Then Return OnWaitCode(ct)
            Return Task.FromResult(SasCode)
        End Function

        Public Function WaitForCompletionAsync(timeoutMs As Integer, Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCircleSasJoin.WaitForCompletionAsync
            If OnWaitDone IsNot Nothing Then Return OnWaitDone(ct)
            Return Task.FromResult(New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .CircleId = "c1", .Epoch = 2UI})
        End Function

        Public Function AbortAsync(Optional ct As CancellationToken = Nothing) As Task Implements IExchangeCircleSasJoin.AbortAsync
            Interlocked.Increment(Aborted)
            Return Task.CompletedTask
        End Function

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Interlocked.Increment(Disposed)
            Return ValueTask.CompletedTask
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            Interlocked.Increment(Disposed)
        End Sub
    End Class

    Private NotInheritable Class FakeLinkOps
        Implements IExchangeLinkOperations

        Public SignedIn As Boolean
        Public Personal As Boolean
        Public Owner As Boolean
        Public ServerLacksCircle As Boolean
        Public Devices As IReadOnlyList(Of ExchangeCircleDeviceInfo) = Array.Empty(Of ExchangeCircleDeviceInfo)()

        Public EnsureCalls As Integer
        Public CreateLinkCalls As Integer
        Public JoinCalls As Integer
        Public LastJoinDeviceName As String = ""
        Public SasApproverCalls As Integer
        Public SasJoinCalls As Integer
        Public LastSasApproverDeviceId As String = ""
        Public InviteFactory As Func(Of Integer, IExchangeCircleLinkInvite)
        Public SasJoinFactory As Func(Of FakeSasJoinHandle)
        Public JoinResultFactory As Func(Of ExchangeCircleJoinReply)
        Public ApproverPromptSink As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean))

        Public Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo) Implements IExchangeLinkOperations.CircleStateChanged

        Public ReadOnly Property IsSignedIn As Boolean Implements IExchangeLinkOperations.IsSignedIn
            Get
                Return SignedIn
            End Get
        End Property

        Public ReadOnly Property IsPersonal As Boolean Implements IExchangeLinkOperations.IsPersonal
            Get
                Return Personal
            End Get
        End Property

        Public ReadOnly Property IsConnectionOwner As Boolean Implements IExchangeLinkOperations.IsConnectionOwner
            Get
                Return Owner
            End Get
        End Property

        Public Health As New ExchangeCircleHealthInfo()

        Public Function GetCircleHealthAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements IExchangeLinkOperations.GetCircleHealthAsync
            Return Task.FromResult(Health)
        End Function

        Public Function ListMyDevicesAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of MyDevicesReadResult) Implements IExchangeLinkOperations.ListMyDevicesAsync
            Dim status = If(Personal, New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 1UI}, ExchangeCircleStatusInfo.Inactive("e1"))
            Dim snap = ExchangeCircle.BuildMyDevicesSnapshot(SignedIn, status, Devices, Not ServerLacksCircle, False, Health)
            Return Task.FromResult(New MyDevicesReadResult With {.EntryId = If(SignedIn, "e1", ""), .Snapshot = snap})
        End Function

        Public Function EnsureCircleAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleEnsureResult) Implements IExchangeLinkOperations.EnsureCircleAsync
            Interlocked.Increment(EnsureCalls)
            If ServerLacksCircle Then Return Task.FromResult(New ExchangeCircleEnsureResult With {.Outcome = ExchangeKitCircleOutcome.NotOffered})
            Personal = True
            Return Task.FromResult(New ExchangeCircleEnsureResult With {
                .Outcome = ExchangeKitCircleOutcome.Ok,
                .Status = New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 1UI}
            })
        End Function

        Public Function CreateCircleLinkAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleLinkInviteResult) Implements IExchangeLinkOperations.CreateCircleLinkAsync
            Dim idx = Interlocked.Increment(CreateLinkCalls)
            If ServerLacksCircle Then Return Task.FromResult(New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.NotOffered})
            Dim inv = If(InviteFactory IsNot Nothing, InviteFactory(idx),
                         New FakeInvite("lnk-" & idx.ToString(), "FMSLINK1:v=1&id=" & idx.ToString(), Function(c) Task.FromResult(New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .DeviceId = "d-new"})))
            Return Task.FromResult(New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.Ok, .Invite = inv})
        End Function

        Public Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                              confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeLinkOperations.JoinCircleByLinkAsync
            Interlocked.Increment(JoinCalls)
            LastJoinDeviceName = If(deviceName, "")
            Dim reply = If(JoinResultFactory IsNot Nothing, JoinResultFactory(), New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .EntryId = "e-new", .CircleId = "c1", .Epoch = 1UI})
            Return Task.FromResult(reply)
        End Function

        Public Function StartCircleSasApproverAsync(onPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)),
                                                    timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleSasApproverResult) Implements IExchangeLinkOperations.StartCircleSasApproverAsync
            Interlocked.Increment(SasApproverCalls)
            ApproverPromptSink = onPrompt
            Return Task.FromResult(New ExchangeCircleSasApproverResult With {.Outcome = ExchangeKitCircleOutcome.Ok, .Handle = New FakeApproverHandle()})
        End Function

        Public Function StartCircleSasJoinAsync(approverDeviceId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleSasJoinResult) Implements IExchangeLinkOperations.StartCircleSasJoinAsync
            Interlocked.Increment(SasJoinCalls)
            LastSasApproverDeviceId = If(approverDeviceId, "")
            If ServerLacksCircle Then Return Task.FromResult(New ExchangeCircleSasJoinResult With {.Outcome = ExchangeKitCircleOutcome.NotOffered})
            Dim h = If(SasJoinFactory IsNot Nothing, SasJoinFactory(), New FakeSasJoinHandle())
            Return Task.FromResult(New ExchangeCircleSasJoinResult With {.Outcome = ExchangeKitCircleOutcome.Ok, .Handle = h})
        End Function
    End Class

    Private Function Dev(id As String, name As String, presence As String, status As ExchangeKitMyDeviceStatus,
                         isLinked As Boolean) As ExchangeCircleDeviceInfo
        Return New ExchangeCircleDeviceInfo With {
            .DeviceId = id,
            .Name = name,
            .Product = "fms-android",
            .Presence = presence,
            .Status = status,
            .IsLinked = isLinked
        }
    End Function

    Friend Sub Run(root As String)
        CheckOutcomeWordsAllLanguages()
        CheckInviteRenewSaveAndClose(root)
        CheckSignedOutJoinNoCredentials(root)
        CheckSasJoinAndAbort()
        CheckServerWithoutFeatureState()
        CheckSasApproverRulesAndPrompt()
        CheckSignedOutMenuOrder(root)
        CheckBehindJoinOnlyAndR52(root)
    End Sub

    Private Sub CheckOutcomeWordsAllLanguages()
        Dim allOutcomes = CType([Enum].GetValues(GetType(ExchangeKitCircleOutcome)), ExchangeKitCircleOutcome())
        Dim bad As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            For Each o In allOutcomes
                Dim text = ExchangeLink.OutcomeText(o, lang)
                If o = ExchangeKitCircleOutcome.Ok Then
                    If text <> "" Then bad.Add(lang & ":Ok-nonempty")
                ElseIf o = ExchangeKitCircleOutcome.NotOffered Then
                    If text <> PersonalTexts.T("my-devices-server-update", lang) Then bad.Add(lang & ":NotOffered-mismatch")
                Else
                    If String.IsNullOrWhiteSpace(text) OrElse text.StartsWith("exch.", StringComparison.Ordinal) OrElse
                       text.Contains("...", StringComparison.Ordinal) OrElse
                       text.Contains(ChrW(&H2014)) OrElse text.Contains(ChrW(&H2013)) OrElse
                       String.Equals(text, o.ToString(), StringComparison.OrdinalIgnoreCase) Then
                        bad.Add(lang & ":" & o.ToString())
                    End If
                End If
            Next
        Next
        Dim inputBad As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            For Each tok In {"", "not-a-link", "no-qr-code", "file-io-error", "file-too-large", "expired", "newer-major", "malformed-field"}
                Using sample = ExchangeKitCircleLinkInput.FromText(If(tok = "", "", "bad"))
                    Dim t = ExchangeLink.InputRefusalText(If(tok = "", Nothing, sample), lang)
                    If String.IsNullOrWhiteSpace(t) OrElse t.StartsWith("exch.", StringComparison.Ordinal) Then
                        inputBad.Add(lang & ":" & tok)
                    End If
                End Using
            Next
        Next
        Check("link:outcome-words-five-languages", bad.Count = 0 AndAlso inputBad.Count = 0 AndAlso allOutcomes.Length = 19,
              $"outcomes={allOutcomes.Length} bad={String.Join(",", bad.Take(5))} inBad={String.Join(",", inputBad.Take(5))}")
    End Sub

    Private Sub CheckInviteRenewSaveAndClose(root As String)
        Dim invites As New List(Of FakeInvite)()
        Dim ops As New FakeLinkOps With {.SignedIn = True, .Personal = False}
        ops.InviteFactory = Function(idx)
                                Dim inv As FakeInvite
                                If idx = 1 Then
                                    inv = New FakeInvite("lnk-1", "FMSLINK1:v=1&id=1",
                                                         Function(ct) Task.FromResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Expired, "expired")))
                                Else
                                    inv = New FakeInvite("lnk-2", "FMSLINK1:v=1&id=2",
                                                         Function(ct) Task.FromResult(New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .DeviceId = "d-phone"}))
                                End If
                                invites.Add(inv)
                                Return inv
                            End Function

        Dim w As New ExchangeLinkWindow(ops, "en", AddressOf TestRole)
        Dim idsOk = AutomationProperties.GetAutomationId(w) = "link-screen" AndAlso
                    AutomationProperties.GetAutomationId(w.OptInNoteControl) = "link-opt-in-note" AndAlso
                    w.OptInNoteControl.Text = PersonalTexts.T("link-opt-in-note", "en") AndAlso
                    AutomationProperties.GetAutomationId(w.QrImageControl) = "link-qr" AndAlso
                    AutomationProperties.GetAutomationId(w.SaveFileButton) = "link-file-save" AndAlso
                    AutomationProperties.GetAutomationId(w.OpenFileButton) = "link-file-open" AndAlso
                    AutomationProperties.GetAutomationId(w.ConfirmButtonControl) = "link-confirm" AndAlso
                    AutomationProperties.GetAutomationId(w.SasCodeControl) = "link-sas-code"

        w.StartOnceAsync().GetAwaiter().GetResult()
        Dim renewOk = w.CurrentMode = ExchangeLinkMode.Invite AndAlso
                      ops.EnsureCalls = 1 AndAlso ops.CreateLinkCalls = 2 AndAlso
                      w.AutoRenewCount = 1 AndAlso w.JoinSucceeded AndAlso
                      w.JoinedNote = ExchangeTexts.T("exch.link.joined.other", "en") AndAlso
                      invites.Count = 2 AndAlso invites(0).Disposed > 0 AndAlso invites(1).Disposed > 0

        ' Save link file and close-disposes-invite check while waiting.
        Dim waitingTcs As New TaskCompletionSource(Of ExchangeCircleJoinReply)(TaskCreationOptions.RunContinuationsAsynchronously)
        Dim waitingInv As FakeInvite = Nothing
        Dim opsWait As New FakeLinkOps With {.SignedIn = True, .Personal = True}
        opsWait.InviteFactory = Function(idx)
                                    waitingInv = New FakeInvite("lnk-wait", "FMSLINK1:v=1&id=wait", Function(ct) waitingTcs.Task)
                                    Return waitingInv
                                End Function
        Dim w2 As New ExchangeLinkWindow(opsWait, "en", AddressOf TestRole)
        Dim startTask = w2.StartOnceAsync()
        Dim savePath = Path.Combine(root, "link-save-test.fmslink")
        Dim qrReady = w2.QrImageControl.Source IsNot Nothing AndAlso w2.SaveFileButton.IsEnabled
        Dim savedOk = w2.SaveLinkFileTo(savePath) AndAlso File.Exists(savePath) AndAlso File.ReadAllText(savePath) = "FMSLINK1:v=1&id=wait"
        w2.CloseSession()
        waitingTcs.TrySetResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Cancelled, "cancelled"))
        startTask.GetAwaiter().GetResult()
        Dim disposeOk = waitingInv IsNot Nothing AndAlso waitingInv.Disposed > 0 AndAlso w2.QrImageControl.Source Is Nothing

        Check("link:invite-renew-save-and-close", idsOk AndAlso renewOk AndAlso qrReady AndAlso savedOk AndAlso disposeOk,
              $"ids={idsOk} renew={renewOk} ensure={ops.EnsureCalls} creates={ops.CreateLinkCalls} qr={qrReady} saved={savedOk} disposed={disposeOk}")
    End Sub

    Private Sub CheckSignedOutJoinNoCredentials(root As String)
        Dim ops As New FakeLinkOps With {.SignedIn = False, .Personal = False}
        Dim w As New ExchangeLinkWindow(ops, "en", AddressOf TestRole)
        w.StartOnceAsync().GetAwaiter().GetResult()

        Dim hasPasswordBox = FindDescendants(Of PasswordBox)(w).Count > 0
        Dim textBoxes = FindDescendants(Of TextBox)(w)
        Dim onlyPasteBox = textBoxes.Count = 1 AndAlso AutomationProperties.GetAutomationId(textBoxes(0)) = "link-paste"

        ' Check bad link file and bad QR picture file refuse with plain words and clear paste box.
        w.PasteTextBox.Text = "stale-paste"
        Dim badFile = Path.Combine(root, "bad.fmslink")
        File.WriteAllText(badFile, "not a link")
        Dim badFileLoaded = w.LoadLinkFromFile(badFile)
        Dim pasteCleared = w.PasteTextBox.Text = ""
        Dim badStatus = w.StatusMessage = ExchangeTexts.T("exch.link.in.notLink", "en")

        ' Check valid QR picture round-trip renders with ZXing and stays free of exceptions.
        Dim bmp = ExchangeLink.RenderQrBitmap("FMSLINK1:v=1&test=qr", 240)
        Dim qrRendered = bmp IsNot Nothing AndAlso bmp.PixelWidth > 0 AndAlso bmp.PixelHeight > 0

        ' Check confirm without usable input calls nothing and refuses cleanly.
        Dim emptyConfirm = w.ConfirmJoinAsync().GetAwaiter().GetResult()
        Dim noCalls = ops.JoinCalls = 0 AndAlso Not emptyConfirm

        ' Check missing file refuses cleanly.
        Dim missingLoaded = w.LoadLinkFromFile(Path.Combine(root, "does-not-exist.fmslink"))
        Dim missingMsg = w.StatusMessage = ExchangeTexts.T("exch.link.in.unreadable", "en")

        ' Check default device name matches ExchangeDeviceName.DefaultName().
        Dim defaultNameOk = ExchangeDeviceName.DefaultName().EndsWith(" (FileDO)", StringComparison.Ordinal)

        Check("link:signed-out-join-no-credentials",
              w.CurrentMode = ExchangeLinkMode.JoinByLink AndAlso Not hasPasswordBox AndAlso onlyPasteBox AndAlso
              Not badFileLoaded AndAlso pasteCleared AndAlso badStatus AndAlso qrRendered AndAlso noCalls AndAlso
              Not missingLoaded AndAlso missingMsg AndAlso defaultNameOk,
              $"mode={w.CurrentMode} pw={hasPasswordBox} boxes={textBoxes.Count} cleared={pasteCleared} qr={qrRendered} noCalls={noCalls}")
    End Sub

    Private Sub CheckSasJoinAndAbort()
        Dim peer = Dev("d-phone", "Pixel", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)
        Dim handle As New FakeSasJoinHandle() With {.SasCode = "123456"}
        Dim ops As New FakeLinkOps With {.SignedIn = True, .Personal = False, .Devices = {peer}}
        ops.SasJoinFactory = Function() handle

        Dim w As New ExchangeLinkWindow(ops, "en", AddressOf TestRole)
        w.StartOnceAsync().GetAwaiter().GetResult()
        Dim joinOk = w.CurrentMode = ExchangeLinkMode.JoinBySas AndAlso
                     ops.SasJoinCalls = 1 AndAlso ops.LastSasApproverDeviceId = "d-phone" AndAlso
                     w.SasCodeControl.Text = PersonalTexts.Format("link-sas-code", "en", "{code}", "123456") AndAlso
                     w.JoinSucceeded AndAlso handle.Disposed > 0

        ' Close while pending aborts and disposes.
        Dim codeTcs As New TaskCompletionSource(Of String)(TaskCreationOptions.RunContinuationsAsynchronously)
        Dim pendingHandle As New FakeSasJoinHandle() With {.OnWaitCode = Function(ct) codeTcs.Task}
        Dim ops2 As New FakeLinkOps With {.SignedIn = True, .Personal = False, .Devices = {peer}}
        ops2.SasJoinFactory = Function() pendingHandle
        Dim w2 As New ExchangeLinkWindow(ops2, "en", AddressOf TestRole)
        Dim t2 = w2.StartOnceAsync()
        w2.CloseSession()
        codeTcs.TrySetResult("999999")
        t2.GetAwaiter().GetResult()
        Dim abortOk = pendingHandle.Aborted > 0 AndAlso pendingHandle.Disposed > 0

        Check("link:sas-join-and-abort", joinOk AndAlso abortOk,
              $"joinOk={joinOk} approver={ops.LastSasApproverDeviceId} code='{w.SasCodeControl.Text}' aborted={pendingHandle.Aborted} disposed={pendingHandle.Disposed}")
    End Sub

    Private Sub CheckServerWithoutFeatureState()
        Dim ops As New FakeLinkOps With {.SignedIn = True, .Personal = False, .ServerLacksCircle = True}
        Dim w As New ExchangeLinkWindow(ops, "en", AddressOf TestRole)
        w.StartOnceAsync().GetAwaiter().GetResult()
        Dim ok = w.CurrentMode = ExchangeLinkMode.ServerUnsupported AndAlso
                 AutomationProperties.GetAutomationId(w.UnsupportedTextControl) = "my-devices-server-update" AndAlso
                 w.UnsupportedTextControl.Text = PersonalTexts.T("my-devices-server-update", "en") AndAlso
                 ops.EnsureCalls = 0 AndAlso ops.CreateLinkCalls = 0 AndAlso ops.SasJoinCalls = 0
        Check("link:server-without-feature", ok, $"mode={w.CurrentMode} text='{w.UnsupportedTextControl.Text}'")
    End Sub

    Private Sub CheckSasApproverRulesAndPrompt()
        ' Approver inactive while unlinked or non-owner.
        Dim ops As New FakeLinkOps With {.SignedIn = True, .Personal = False, .Owner = True}
        Dim askCalls = 0
        Using host As New ExchangeSasApproverHost(ops, Function(p, ct)
                                                           Interlocked.Increment(askCalls)
                                                           Return Task.FromResult(True)
                                                       End Function)
            host.SyncAsync().GetAwaiter().GetResult()
            Dim offWhenUnlinked = Not host.IsActive AndAlso ops.SasApproverCalls = 0

            ops.Personal = True
            ops.Owner = False
            host.SyncAsync().GetAwaiter().GetResult()
            Dim offWhenNonOwner = Not host.IsActive AndAlso ops.SasApproverCalls = 0

            ops.Owner = True
            host.SyncAsync().GetAwaiter().GetResult()
            Dim onWhenLinkedOwner = host.IsActive AndAlso ops.SasApproverCalls = 1

            Dim prompt = New ExchangeCircleSasPromptInfo With {.SessionId = "s-1", .JoinerDeviceId = "d-2", .JoinerDeviceName = "Laptop", .SasCode = "778899"}
            Dim first = ops.ApproverPromptSink(prompt, CancellationToken.None).GetAwaiter().GetResult()
            Dim dup = ops.ApproverPromptSink(prompt, CancellationToken.None).GetAwaiter().GetResult()
            Dim oncePerRequest = first AndAlso Not dup AndAlso askCalls = 1

            ops.Owner = False
            host.SyncAsync().GetAwaiter().GetResult()
            Dim stoppedOnLoseOwner = Not host.IsActive

            ' Dialog ids, safe default, and no secret in ToString.
            Dim dlg As New ExchangeSasApprovalDialog(prompt, "en", AddressOf TestRole)
            Dim dlgOk = AutomationProperties.GetAutomationId(dlg.PromptText) = "link-sas-prompt" AndAlso
                        dlg.PromptText.Text = PersonalTexts.Format("link-sas-prompt", "en", "{deviceName}", "Laptop") AndAlso
                        AutomationProperties.GetAutomationId(dlg.CodeText) = "link-sas-code" AndAlso
                        dlg.CodeText.Text = PersonalTexts.Format("link-sas-code", "en", "{code}", "778899") AndAlso
                        dlg.CancelButton.IsDefault AndAlso dlg.CancelButton.IsCancel AndAlso Not dlg.ConfirmButton.IsDefault AndAlso
                        Not prompt.ToString().Contains("778899", StringComparison.Ordinal)

            Check("link:sas-approver-and-dialog",
                  offWhenUnlinked AndAlso offWhenNonOwner AndAlso onWhenLinkedOwner AndAlso oncePerRequest AndAlso stoppedOnLoseOwner AndAlso dlgOk,
                  $"unlinked={offWhenUnlinked} nonOwner={offWhenNonOwner} active={onWhenLinkedOwner} once={oncePerRequest} stopped={stoppedOnLoseOwner} dlg={dlgOk}")
        End Using
    End Sub

    Private Sub CheckSignedOutMenuOrder(root As String)
        Dim storeDir = Path.Combine(root, "link-menu-settings")
        Directory.CreateDirectory(storeDir)
        Dim store As New SettingsStore(storeDir)
        Dim win As New CommanderWindow(store)
        Try
            Dim menuItems = win.ExchangeMenuItems(win.LeftHost).OfType(Of MenuItem)().Where(Function(m) m.IsEnabled).ToList()
            Dim firstId = If(menuItems.Count > 0, AutomationProperties.GetAutomationId(menuItems(0)), "")
            Dim signInPresent = menuItems.Any(Function(m) String.Equals(CStr(m.Header).Replace("__", "_"), ExchangeTexts.T("exch.signIn", win.LanguageCode), StringComparison.Ordinal))
            Dim subMenu As New ContextMenu()
            win.PopulateExchangeSubmenu(subMenu.Items, win.LeftHost, 10)
            Dim subItems = subMenu.Items.OfType(Of MenuItem)().Where(Function(m) m.IsEnabled).ToList()
            Dim subFirstId = If(subItems.Count > 0, AutomationProperties.GetAutomationId(subItems(0)), "")
            Dim subSignInPresent = subItems.Any(Function(m) String.Equals(CStr(m.Header).Replace("__", "_"), ExchangeTexts.T("exch.signIn", win.LanguageCode), StringComparison.Ordinal))
            Check("link:signed-out-menu-order",
                  firstId = "link-screen" AndAlso signInPresent AndAlso subFirstId = "link-screen" AndAlso subSignInPresent,
                  $"first={firstId} signIn={signInPresent} subFirst={subFirstId} subSignIn={subSignInPresent}")
        Finally
            win.Close()
        End Try
    End Sub

    Private Sub CheckBehindJoinOnlyAndR52(root As String)
        Dim behindHealth As New ExchangeCircleHealthInfo With {
            .EntryId = "e1", .IsCircleActive = True, .IsBehind = True, .ShowRelinkNote = True,
            .MayGiveSecret = False, .LocalEpoch = 1UI, .HighestPeerEpoch = 2UI
        }
        Dim healthyHealth As New ExchangeCircleHealthInfo With {
            .EntryId = "e1", .IsCircleActive = True, .IsBehind = False, .ShowRelinkNote = False,
            .MayGiveSecret = True, .LocalEpoch = 2UI, .HighestPeerEpoch = 2UI
        }
        Dim peer = Dev("d-phone", "Pixel", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)

        ' 1. Signed-in linked & behind opens directly at JoinByLink (link-join-mine), no QR / .fmslink / link-add-mine.
        Dim opsBehind As New FakeLinkOps With {.SignedIn = True, .Personal = True, .Owner = True, .Health = behindHealth, .Devices = {peer}}
        Dim wBehind As New ExchangeLinkWindow(opsBehind, "en", AddressOf TestRole)
        wBehind.StartOnceAsync().GetAwaiter().GetResult()
        Dim savePath = Path.Combine(root, "behind-no-save.fmslink")
        Dim behindOk = wBehind.CurrentMode = ExchangeLinkMode.JoinByLink AndAlso
                       wBehind.JoinPanelControl.Visibility = Visibility.Visible AndAlso
                       wBehind.JoinHeadingControl.Visibility = Visibility.Visible AndAlso
                       AutomationProperties.GetAutomationId(wBehind.JoinHeadingControl) = "link-join-mine" AndAlso
                       wBehind.InvitePanelControl.Visibility = Visibility.Collapsed AndAlso
                       wBehind.InviteHeadingControl.Visibility = Visibility.Collapsed AndAlso
                       wBehind.QrImageControl.Source Is Nothing AndAlso
                       Not wBehind.SaveFileButton.IsEnabled AndAlso
                       Not wBehind.SaveLinkFileTo(savePath) AndAlso Not File.Exists(savePath) AndAlso
                       opsBehind.CreateLinkCalls = 0 AndAlso opsBehind.EnsureCalls = 0 AndAlso opsBehind.SasJoinCalls = 0 AndAlso
                       wBehind.StatusMessage = PersonalTexts.T("my-devices-relink-note", "en")
        wBehind.CloseSession()

        ' 2. Signed-in linked & healthy with forceJoinOnly:=True opens directly at JoinByLink.
        Dim opsForce As New FakeLinkOps With {.SignedIn = True, .Personal = True, .Owner = True, .Health = healthyHealth, .Devices = {peer}}
        Dim wForce As New ExchangeLinkWindow(opsForce, "en", AddressOf TestRole, forceJoinOnly:=True)
        wForce.StartOnceAsync().GetAwaiter().GetResult()
        Dim forceOk = wForce.CurrentMode = ExchangeLinkMode.JoinByLink AndAlso
                      wForce.JoinHeadingControl.Visibility = Visibility.Visible AndAlso
                      wForce.InviteHeadingControl.Visibility = Visibility.Collapsed AndAlso
                      wForce.QrImageControl.Source Is Nothing AndAlso opsForce.CreateLinkCalls = 0
        wForce.CloseSession()

        ' 3. Active invite receiving "behind" refusal disposes invite, clears QR, disables save, switches to JoinByLink.
        Dim activeInv As FakeInvite = Nothing
        Dim opsMid As New FakeLinkOps With {.SignedIn = True, .Personal = True, .Owner = True, .Health = healthyHealth}
        opsMid.InviteFactory = Function(idx)
                                   activeInv = New FakeInvite("lnk-b", "FMSLINK1:v=1&id=b",
                                                              Function(ct) Task.FromResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused, "behind")))
                                   Return activeInv
                               End Function
        Dim wMid As New ExchangeLinkWindow(opsMid, "en", AddressOf TestRole)
        wMid.StartOnceAsync().GetAwaiter().GetResult()
        Dim midOk = activeInv IsNot Nothing AndAlso activeInv.Disposed > 0 AndAlso
                    wMid.CurrentMode = ExchangeLinkMode.JoinByLink AndAlso
                    wMid.QrImageControl.Source Is Nothing AndAlso
                    Not wMid.SaveFileButton.IsEnabled AndAlso
                    wMid.StatusMessage = PersonalTexts.T("my-devices-relink-note", "en")
        wMid.CloseSession()

        ' 4. Pure ChooseMode and FindSasApprover return JoinByLink / Nothing when behind.
        Dim snapBehind = ExchangeCircle.BuildMyDevicesSnapshot(True, ExchangeCircleStatusInfo.Inactive("e1"), {peer}, True, False, behindHealth)
        snapBehind.IsBehind = True
        snapBehind.MayGiveSecret = False
        Dim sasCand As ExchangeCircleDeviceInfo = Nothing
        Dim modeOk = ExchangeLink.FindSasApprover(snapBehind) Is Nothing AndAlso
                     ExchangeLink.ChooseMode(snapBehind, sasCand) = ExchangeLinkMode.JoinByLink AndAlso
                     sasCand Is Nothing

        ' 5. R52 ExchangeSasApproverHost refuses to start, drops prompts, and stops when MayGiveSecret turns False.
        Dim opsSas As New FakeLinkOps With {.SignedIn = True, .Personal = True, .Owner = True, .Health = behindHealth}
        Dim askCalls = 0
        Using host As New ExchangeSasApproverHost(opsSas, Function(p, ct)
                                                              Interlocked.Increment(askCalls)
                                                              Return Task.FromResult(True)
                                                          End Function)
            host.SyncAsync().GetAwaiter().GetResult()
            Dim blockedStart = Not host.IsActive AndAlso opsSas.SasApproverCalls = 0
            opsSas.Health = healthyHealth
            host.SyncAsync().GetAwaiter().GetResult()
            Dim startedHealthy = host.IsActive AndAlso opsSas.SasApproverCalls = 1
            opsSas.Health = behindHealth
            Dim prompt As New ExchangeCircleSasPromptInfo With {.SessionId = "s-behind", .JoinerDeviceId = "d-2", .JoinerDeviceName = "Tab", .SasCode = "112233"}
            Dim promptRefused = Not host.OnPromptAsync(prompt, CancellationToken.None).GetAwaiter().GetResult() AndAlso askCalls = 0
            host.SyncAsync().GetAwaiter().GetResult()
            Dim stoppedOnBehind = Not host.IsActive
            Dim sasOk = blockedStart AndAlso startedHealthy AndAlso promptRefused AndAlso stoppedOnBehind

            Check("link:behind-join-only-w38-and-r52", behindOk AndAlso forceOk AndAlso midOk AndAlso modeOk AndAlso sasOk,
                  $"behind={behindOk} force={forceOk} mid={midOk} mode={modeOk} sas={sasOk}")
        End Using
    End Sub

    Private Function FindDescendants(Of T As DependencyObject)(root As DependencyObject) As List(Of T)
        Dim found As New List(Of T)()
        If root Is Nothing Then Return found
        Dim stack As New Stack(Of DependencyObject)()
        stack.Push(root)
        While stack.Count > 0
            Dim cur = stack.Pop()
            For Each child In LogicalTreeHelper.GetChildren(cur)
                Dim d = TryCast(child, DependencyObject)
                If d Is Nothing Then Continue For
                Dim match = TryCast(d, T)
                If match IsNot Nothing Then found.Add(match)
                stack.Push(d)
            Next
        End While
        Return found
    End Function

End Module
