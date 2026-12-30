Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading
Imports System.Windows.Controls.Primitives
Imports System.Windows.Automation

' The account's devices in the window (FILEDO-0451): a "Devices" button at the end of each drive bar and a
' section at the end of the drive menu (Alt+F1 / Alt+F2). Signed out, the section offers the sign-in; signed in,
' it lists the devices (online first, this PC marked), each with its own window and right-click entries, and the
' sign-out; when the sign-in no longer works it says why in plain words and offers to sign in again.
Partial Public NotInheritable Class CommanderWindow

    Private ReadOnly _deviceWindows As New Dictionary(Of String, ExchangeDeviceWindow)(StringComparer.Ordinal)
    Private _exchangeNote As String = ""
    Private _replacedShown As Boolean
    Private _receiveTimer As Threading.DispatcherTimer
    Private _exchangeClosed As Boolean
    Private _receiveInFlight As Boolean
    Private _receivePending As Boolean
    Private _sasApprover As ExchangeSasApproverHost
    Private _circleNoticeBar As Border
    Private _circleNoticeText As TextBlock
    Private _circleNoticeRemove As Button
    Private _circleNoticeDismiss As Button
    Private ReadOnly _joinNoticeMonitor As New CircleJoinNoticeMonitor()
    Private _shownNotice As CircleNoticeDecision
    Private _shownSamePcNotice As SamePcJoinNotice
    Private _noticeRemoveBusy As Boolean
    Private _deviceChangeSource As Interop.HwndSource
    Private _circleHealthEntryId As String = ""
    Private _circleIsBehind As Boolean
    Private _circleShowRelinkNote As Boolean

    Friend Property CircleHealthForTest As ExchangeCircleHealthInfo
    Friend Property ExchangeStateForTest As ExchangeState?

    Private Sub AttachExchange()
        ' FILEDO-0457: the button leaves the drive bar when the owner turned it off.
        LeftHost.ExtraDriveButton = Function() If(DriveBarShows(PanelOptions.DriveBarDevicesSetting), DevicesButton(LeftHost), Nothing)
        RightHost.ExtraDriveButton = Function() If(DriveBarShows(PanelOptions.DriveBarDevicesSetting), DevicesButton(RightHost), Nothing)
        AttachLinkedDevices()
        AddHandler CommanderExchange.Changed, AddressOf OnExchangeChanged
        AddHandler CommanderExchange.ConnectionOnline, AddressOf OnConnectionOnline
        AddHandler CommanderExchange.FilesArriving, AddressOf OnFilesArriving
        AddHandler ExchangeConnection.OwnershipChanged, AddressOf OnConnectionOwnershipChanged
        ExchangeConnection.RegisterRestartParticipant(
            Me,
            Async Function(ct As Threading.CancellationToken) As Task
                Try
                    If Not _exchangeClosed Then
                        Await Dispatcher.InvokeAsync(Function() StopTakingCommandsAsync()).Task.Unwrap().ConfigureAwait(False)
                    End If
                Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                End Try
                If _sasApprover IsNot Nothing Then Await _sasApprover.SuspendAsync(ct).ConfigureAwait(False)
                Await ExchangeOffered.SuspendForSessionRestartAsync(ct).ConfigureAwait(False)
                Await ExchangePublish.SuspendForSessionRestartAsync(ct).ConfigureAwait(False)
            End Function,
            Sub()
                If _exchangeClosed Then Return
                Dispatcher.BeginInvoke(Sub()
                                           If _exchangeClosed Then Return
                                           RestartTakingCommands()
                                           SyncSasApprover()
                                           If Not CommanderSettings.HeadlessForTest Then ExchangeOffered.SyncSoon()
                                           RestorePublishing()
                                       End Sub)
            End Sub)
        AddHandler ExchangeCircle.CircleStateChanged, AddressOf OnCircleStateChanged
        AddHandler ExchangeCircle.AccessModeChanged, AddressOf OnCircleAccessModeChanged
        AddHandler LinkedDevices.SnapshotRead, AddressOf OnLinkedDevicesSnapshotRead
        AddHandler ExchangeLocalHandover.SamePcNoticeChanged, AddressOf OnSamePcNoticeChanged
        AddHandler ExchangeLocalHandover.JoinedLocally, AddressOf OnJoinedLocally
        Attach("devices.send", Sub(c) SendSelectionToDevice(c))
        Attach("devices.publishFolder", Sub(c) PublishFolder(c))
        AttachDeviceFolders()
        ' FILEDO-1564: hold one live exchange connection while any Commander window is open and signed in.
        AddHandler Loaded, Sub()
                               ExchangeConnection.AttachWindowSoon(Me)
                               If ExchangeConnection.IsOwner Then CommanderExchange.RefreshSoon()
                               SyncSasApprover()
                               If Not CommanderSettings.HeadlessForTest Then ExchangeLocalHandover.AttachWindowSoon(Me)
                           End Sub
        AddHandler Activated, Sub()
                                  If Not _exchangeClosed AndAlso Not CommanderSettings.HeadlessForTest Then
                                      ExchangeLocalHandover.MarkWindowActive(Me)
                                  End If
                              End Sub
        ' FILEDO-0453: files sent to Commander are taken while its window is open.
        AddHandler Loaded, Sub() StartReceiving()
        ' FILEDO-0455: commands from the account's devices, only while the person turned it on.
        AddHandler Loaded, Sub()
                               SyncAccessModeWatcher()
                               RestartTakingCommands()
                           End Sub
        ' FILEDO-0571: this PC's record on Google Drive, rewritten every ttl/3 while the window is open.
        AddHandler Loaded, Sub() StartDriveRecords()
        AddHandler SourceInitialized, AddressOf AttachDeviceChangeHook
        AddHandler ExchangePublish.RolesChanged, AddressOf OnPublishRolesChanged
        AddHandler ExchangeOffered.RolesChanged, AddressOf OnPublishRolesChanged
        AddHandler Closed, Sub()
                               _exchangeClosed = True
                               DetachDeviceChangeHook()
                               _receiveTimer?.Stop()
                               _driveRecordsTimer?.Stop()
                               StopCommandRetryTimer()
                               StopAccessModeWatcher()
                               StopTakingCommands()
                               DisposeSasApprover()
                               RemoveHandler ExchangePublish.RolesChanged, AddressOf OnPublishRolesChanged
                               RemoveHandler ExchangeOffered.RolesChanged, AddressOf OnPublishRolesChanged
                               RemoveHandler CommanderExchange.Changed, AddressOf OnExchangeChanged
                               RemoveHandler CommanderExchange.ConnectionOnline, AddressOf OnConnectionOnline
                               RemoveHandler CommanderExchange.FilesArriving, AddressOf OnFilesArriving
                               RemoveHandler ExchangeConnection.OwnershipChanged, AddressOf OnConnectionOwnershipChanged
                               ExchangeConnection.UnregisterRestartParticipant(Me)
                               RemoveHandler ExchangeCircle.CircleStateChanged, AddressOf OnCircleStateChanged
                               RemoveHandler ExchangeCircle.AccessModeChanged, AddressOf OnCircleAccessModeChanged
                               RemoveHandler LinkedDevices.SnapshotRead, AddressOf OnLinkedDevicesSnapshotRead
                               RemoveHandler ExchangeLocalHandover.SamePcNoticeChanged, AddressOf OnSamePcNoticeChanged
                               RemoveHandler ExchangeLocalHandover.JoinedLocally, AddressOf OnJoinedLocally
                               If Not CommanderSettings.HeadlessForTest Then ExchangeLocalHandover.DetachWindowSoon(Me)
                               ExchangeConnection.DetachWindowSoon(Me)
                               If MyDevicesWindow.ActiveInstance IsNot Nothing AndAlso MyDevicesWindow.ActiveInstance.Owner Is Me Then
                                   MyDevicesWindow.ActiveInstance.Close()
                               End If
                               If OfferedFoldersWindow.ActiveInstance IsNot Nothing AndAlso OfferedFoldersWindow.ActiveInstance.Owner Is Me Then
                                   OfferedFoldersWindow.ActiveInstance.Close()
                               End If
                               ' a window made anew by a settings change keeps the folders served
                               If Application.Current Is Nothing OrElse Not Application.Current.Windows.OfType(Of CommanderWindow)().Any(Function(other) other IsNot Me) Then
                                   ExchangeOffered.StopForExit()
                                   ExchangePublish.StopForExit()
                               End If
                               For Each w In _deviceWindows.Values.ToList()
                                   w.Close()
                               Next
                           End Sub
    End Sub

    Private Const WmDeviceChange As Integer = &H219
    Private Const DbtDeviceArrival As Integer = &H8000
    Private Const DbtDeviceRemoveComplete As Integer = &H8004

    Private Sub AttachDeviceChangeHook(sender As Object, e As EventArgs)
        If _exchangeClosed OrElse CommanderSettings.HeadlessForTest Then Return
        Dim handle = New Interop.WindowInteropHelper(Me).Handle
        If handle = IntPtr.Zero Then Return
        Dim src = Interop.HwndSource.FromHwnd(handle)
        If src Is Nothing Then Return
        _deviceChangeSource = src
        src.AddHook(AddressOf DeviceChangeHook)
    End Sub

    Private Sub DetachDeviceChangeHook()
        Dim src = _deviceChangeSource
        _deviceChangeSource = Nothing
        If src IsNot Nothing Then src.RemoveHook(AddressOf DeviceChangeHook)
    End Sub

    Private Function DeviceChangeHook(hwnd As IntPtr, msg As Integer, wParam As IntPtr, lParam As IntPtr, ByRef handled As Boolean) As IntPtr
        If msg = WmDeviceChange AndAlso Not _exchangeClosed AndAlso Not CommanderSettings.HeadlessForTest Then
            Dim kind = wParam.ToInt32()
            If kind = DbtDeviceArrival OrElse kind = DbtDeviceRemoveComplete Then
                ExchangeOffered.RefreshDrivesSoon()
            End If
        End If
        Return IntPtr.Zero
    End Function

    Private Sub OnCircleStateChanged(sender As Object, status As ExchangeCircleStatusInfo)
        Dispatcher.BeginInvoke(Sub()
                                   If _exchangeClosed Then Return
                                   ApplyNoticeDecision(_joinNoticeMonitor.NotifyAccountChanged(CurrentExchangeEntryId(), status IsNot Nothing AndAlso status.IsActive))
                                   If status Is Nothing OrElse Not status.IsActive Then ClearCircleHealthCache()
                                   If status Is Nothing OrElse Not status.IsActive OrElse Not ExchangeCommands.IsPersonalNow() Then
                                       CloseOfferedFoldersIfOwned()
                                   End If
                                   SyncSasApprover()
                                   SyncAccessModeWatcher()
                                   FollowCommandListening()
                                   If Not CommanderSettings.HeadlessForTest Then ExchangeOffered.SyncSoon()
                                   UpdateCornerMarks()
                               End Sub)
    End Sub

    Private Sub OnCircleAccessModeChanged(sender As Object, mode As ExchangeKitAccessMode)
        Dispatcher.BeginInvoke(Sub()
                                   If _exchangeClosed Then Return
                                   ApplyAccessModeIfChanged(mode)
                                   If mode <> ExchangeKitAccessMode.Personal Then CloseOfferedFoldersIfOwned()
                                   If Not CommanderSettings.HeadlessForTest Then ExchangeOffered.SyncSoon()
                               End Sub)
    End Sub

    Private Sub OnLinkedDevicesSnapshotRead(sender As Object, read As MyDevicesReadResult)
        Dispatcher.BeginInvoke(Sub()
                                   If _exchangeClosed Then Return
                                   ObserveJoinNotice(read, CurrentExchangeEntryId())
                               End Sub)
    End Sub

    Private Sub OnSamePcNoticeChanged(sender As Object, e As SamePcNoticeChangeEventArgs)
        Dispatcher.BeginInvoke(Sub()
                                   If _exchangeClosed Then Return
                                   If e Is Nothing Then
                                       HandleSamePcNoticeChanged(Nothing, Nothing)
                                   Else
                                       HandleSamePcNoticeChanged(e.RecipientWindow, e.Notice)
                                   End If
                               End Sub)
    End Sub

    Private Sub OnJoinedLocally(sender As Object, notice As SamePcJoinNotice)
        Dispatcher.BeginInvoke(Sub()
                                   If _exchangeClosed Then Return
                                   LinkedDevices.RefreshSoon(True)
                                   SyncSasApprover()
                               End Sub)
    End Sub

    Private Sub SyncSasApprover()
        If _exchangeClosed OrElse CommanderSettings.HeadlessForTest Then Return
        If _sasApprover Is Nothing Then
            _sasApprover = New ExchangeSasApproverHost(
                New DefaultExchangeLinkOperations(),
                Function(prompt, ct)
                    Return Dispatcher.InvokeAsync(
                        Function() ExchangeSasApprovalDialog.Ask(Me, prompt, LanguageCode, AddressOf Role, ct)).Task
                End Function)
        End If
        Dim unused = _sasApprover.SyncAsync()
    End Sub

    Private Sub DisposeSasApprover()
        Dim host = _sasApprover
        _sasApprover = Nothing
        host?.Dispose()
    End Sub

    Private Sub RestorePublishing()
        Task.Run(Async Function()
                     Try
                         Await ExchangePublish.RestoreAsync()
                     Catch
                         ' the next pass tries again; the window goes on
                     End Try
                 End Function)
    End Sub

    ' A new role reaches the server with a new connection.
    Private Sub OnPublishRolesChanged(sender As Object, e As EventArgs)
        Dispatcher.BeginInvoke(Async Sub()
                                   If _exchangeClosed Then Return
                                   Await StopTakingCommandsAsync()
                                   Await Task.Run(Function() ExchangeConnection.RestartAsync())
                                   If Not _exchangeClosed Then RestartTakingCommands()
                               End Sub)
    End Sub

    Private Sub ClearReplacedNoteIfShown()
        Dim replacedText = ExchangeTexts.T("exch.session.replaced", LanguageCode)
        For Each host In {LeftHost, RightHost}
            If host IsNot Nothing AndAlso host.InfoStrip.Visibility = Visibility.Visible AndAlso
               String.Equals(host.InfoText.Text, replacedText, StringComparison.Ordinal) Then
                host.HideInfo()
            End If
        Next
    End Sub

    Private Sub RecoverAfterConnectionReady()
        If _exchangeClosed OrElse CommanderExchange.State() <> ExchangeState.SignedIn Then Return
        ClearReplacedNoteIfShown()
        CommanderExchange.RefreshSoon(force:=True)
        LinkedDevices.RefreshSoon(True)
        RefreshDeviceFoldersSoon(force:=True)
        For Each host In {LeftHost, RightHost}
            If host Is Nothing Then Continue For
            Dim target = If(String.IsNullOrEmpty(host.View.PendingPath), host.View.Folder, host.View.PendingPath)
            If (DevicePlace.IsDevicePath(target) OrElse DevicePlace.IsListPath(target)) AndAlso
               (host.View.MessageState = "unreadable" OrElse host.View.MessageState = "noanswer") Then
                Dim pending = host.View.ShowFolder(target, host.View.List.CursorItem?.Name, keepMarks:=True)
            End If
        Next
    End Sub

    Private Sub OnConnectionOnline(sender As Object, e As EventArgs)
        Dispatcher.BeginInvoke(Sub()
                                   If _exchangeClosed Then Return
                                   RecoverAfterConnectionReady()
                               End Sub)
    End Sub

    Private Sub OnConnectionOwnershipChanged(sender As Object, isOwner As Boolean)
        Dispatcher.BeginInvoke(Sub()
                                   If _exchangeClosed Then Return
                                   If isOwner Then
                                       RecoverAfterConnectionReady()
                                       ReceiveFromDevices()
                                       RestartTakingCommands()
                                   Else
                                       StopTakingCommands()
                                   End If
                                   If Not CommanderSettings.HeadlessForTest Then ExchangeOffered.SyncSoon()
                                   SyncSasApprover()
                               End Sub)
    End Sub

    Private Sub OnFilesArriving(sender As Object, e As ExchangeKitFilesArrivingEventArgs)
        If _exchangeClosed Then Return
        Dispatcher.BeginInvoke(Sub()
                                   If Not _exchangeClosed Then ReceiveFromDevices(True)
                               End Sub)
    End Sub

    ' A pass now and then one every half minute; a PC that is not signed in does nothing.
    Private Sub StartReceiving()
        If _receiveTimer IsNot Nothing Then Return
        _receiveTimer = New Threading.DispatcherTimer(Threading.DispatcherPriority.Background, Dispatcher) With {
            .Interval = TimeSpan.FromSeconds(ExchangeReceive.IntervalSeconds)}
        AddHandler _receiveTimer.Tick, Sub() ReceiveFromDevices()
        _receiveTimer.Start()
        ReceiveFromDevices()
    End Sub

    Private Async Sub ReceiveFromDevices(Optional serverOnly As Boolean = False)
        If _exchangeClosed Then Return
        If _receiveInFlight Then
            _receivePending = True
            Return
        End If
        _receiveInFlight = True
        Try
            Do
                _receivePending = False
                If Not serverOnly Then ReceiveFromDrive()
                ExchangeConnection.RefreshSoon()
                If ExchangeConnection.IsOwner Then
                    ' FILEDO-1433: published folders are announced again, at start and while the server has not been told.
                    If Not serverOnly Then RestorePublishing()
                    If Not serverOnly AndAlso Not CommanderSettings.HeadlessForTest Then ExchangeOffered.SyncSoon()
                    SyncAccessModeWatcher()
                    FollowCommandListening()
                    Dim report = Await Task.Run(Function() ExchangeReceive.RunOnceAsync())
                    If Not _exchangeClosed AndAlso report IsNot Nothing AndAlso report.Paths.Count > 0 Then
                        ShowNote(ActiveHost, ExchangeReceive.NoteText(report, LanguageCode))
                    End If
                End If
                serverOnly = True
            Loop While _receivePending AndAlso Not _exchangeClosed
        Finally
            _receiveInFlight = False
        End Try
    End Sub

    Private Sub OnExchangeChanged(sender As Object, e As EventArgs)
        Dispatcher.BeginInvoke(Sub()
                                   If _exchangeClosed Then Return
                                   Dim reason = CommanderExchange.AsksAgainReason
                                   Dim note = If(reason.HasValue, CommanderExchange.AsksAgainText(reason.Value, LanguageCode), "")
                                   ' the "asks again" words are shown once when they first appear
                                   If note <> "" AndAlso note <> _exchangeNote Then ShowNote(ActiveHost, note)
                                   _exchangeNote = note
                                   Dim replaced = CommanderExchange.SessionReplaced
                                   If replaced AndAlso Not _replacedShown Then
                                       ShowNote(ActiveHost, ExchangeTexts.T("exch.session.replaced", LanguageCode))
                                   ElseIf Not replaced AndAlso _replacedShown Then
                                       ClearReplacedNoteIfShown()
                                   End If
                                   _replacedShown = replaced
                                   If CommanderExchange.State() <> ExchangeState.SignedIn Then
                                       ClearReplacedNoteIfShown()
                                       ClearCircleHealthCache()
                                       LinkedDevices.Take("", Nothing)
                                       ApplyNoticeDecision(_joinNoticeMonitor.NotifyAccountChanged("", False))
                                       CloseOfferedFoldersIfOwned()
                                       StopAccessModeWatcher()
                                       StopTakingCommands()
                                       If Not CommanderSettings.HeadlessForTest Then ExchangeOffered.SyncSoon()
                                       ExchangeConnection.RefreshSoon()
                                   Else
                                       SyncAccessModeWatcher()
                                       ApplyNoticeDecision(_joinNoticeMonitor.NotifyAccountChanged(CurrentExchangeEntryId(), ExchangeCircle.IsPersonal))
                                   End If
                               End Sub)
    End Sub

    ' ---- linked devices as places (FILEDO-1652) ----------------------------------------------------

    Private Sub AttachLinkedDevices()
        _joinNoticeMonitor.UseMemory(New CircleKnownMembers(IO.Path.Combine(_store.Folder, "circle-known-" & _store.PcName & ".json")))
        LeftHost.LinkedDeviceButtons = Function() LinkedDeviceButtons(LeftHost)
        RightHost.LinkedDeviceButtons = Function() LinkedDeviceButtons(RightHost)
        ' A device that joins or leaves rebuilds the bars at once.
        Dim changed As EventHandler = Sub(s, e) Dispatcher.BeginInvoke(Sub()
                                                                          If _exchangeClosed Then Return
                                                                          LeftHost.SetDrives(LeftHost.Drives.ToList())
                                                                          RightHost.SetDrives(RightHost.Drives.ToList())
                                                                          LeftHost.RefreshPlaceNames()
                                                                          RightHost.RefreshPlaceNames()
                                                                          ShowCommandPrompt()
                                                                      End Sub)
        Dim circle As EventHandler(Of ExchangeCircleStatusInfo) = Sub(s, e) LinkedDevices.RefreshSoon(True)
        AddHandler LinkedDevices.Changed, changed
        AddHandler ExchangeCircle.CircleStateChanged, circle
        AddHandler Closed, Sub()
                               RemoveHandler LinkedDevices.Changed, changed
                               RemoveHandler ExchangeCircle.CircleStateChanged, circle
                           End Sub
    End Sub

    ' The setting that takes the devices off the drive bar (FILEDO-0457) takes these too.
    Private Function ShownLinkedDevices() As IReadOnlyList(Of ExchangeCircleDeviceInfo)
        If Not DriveBarShows(PanelOptions.DriveBarDevicesSetting) Then Return Array.Empty(Of ExchangeCircleDeviceInfo)()
        Return LinkedDevices.Places()
    End Function

    Private Function LinkedLine(d As ExchangeCircleDeviceInfo) As String
        Return If(LinkedDevices.CaptionOf(d.DeviceId), d.Name) & "  -  " & ExchangeTexts.T(If(d.IsOnline, "exch.online", "exch.offline"), LanguageCode)
    End Function

    Friend Shared Function LinkedButtonName(device As ExchangeCircleDeviceInfo, caption As String, lang As String) As String
        Dim product = If(device?.Product, "")
        Dim isMobileOrWatch = product.IndexOf("android", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
                              product.IndexOf("phone", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
                              product.IndexOf("mobile", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
                              product.IndexOf("wear", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
                              product.IndexOf("watch", StringComparison.OrdinalIgnoreCase) >= 0
        Return String.Format(ExchangeTexts.T(If(isMobileOrWatch, "exch.driveBar.device", "exch.driveBar.computer"), lang), caption)
    End Function

    Private Function LinkedDeviceButtons(host As PanelHost) As IEnumerable(Of Button)
        Dim shown = ShownLinkedDevices()
        Dim captions = LinkedDevices.Captions(shown)
        Return shown.Select(
            Function(d)
                ' A border, not a bare text, so the bar never takes a device's name for a drive letter.
                Dim text As New TextBlock() With {.Text = captions(d.DeviceId), .VerticalAlignment = VerticalAlignment.Center}
                If Not d.IsOnline Then text.Foreground = Role("TextMuted")
                Dim line = LinkedLine(d)
                Dim b As New PanelDriveButton(selectable:=True) With {
                    .LinkedDeviceId = d.DeviceId,
                    .Content = New Border() With {.Child = text}, .Tag = d.DeviceId, .Padding = New Thickness(4, 0, 4, 0), .Focusable = False,
                    .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border"), .ToolTip = line}
                AutomationProperties.SetName(b, LinkedButtonName(d, captions(d.DeviceId), LanguageCode))
                AutomationProperties.SetHelpText(b, line)
                AutomationProperties.SetItemStatus(b, ExchangeTexts.T(If(d.IsOnline, "exch.online", "exch.offline"), LanguageCode))
                AddHandler b.Click, Sub() OpenLinkedDevice(host, d.DeviceId)
                Return DirectCast(b, Button)
            End Function).ToList()
    End Function

    ' Alt+F1 / Alt+F2: one line per linked device, after the drives.
    Private Function LinkedDeviceMenuItems(host As PanelHost) As List(Of MenuItem)
        Return ShownLinkedDevices().Select(
            Function(d)
                Dim mi = MenuEntry(LinkedLine(d), Sub() OpenLinkedDevice(host, d.DeviceId), MenuGlyphs.ForDeviceProduct(d.Product))
                If Not d.IsOnline Then mi.Foreground = Role("TextMuted")
                Return mi
            End Function).ToList()
    End Function

    Friend Property ReadLinkedFoldersForTest As Func(Of String, CancellationToken, Task(Of List(Of DeviceFolder)))

    Friend Async Sub OpenLinkedDevice(host As PanelHost, deviceId As String)
        Await OpenLinkedDeviceAsync(host, deviceId)
    End Sub

    Friend Async Function OpenLinkedDeviceAsync(host As PanelHost, deviceId As String) As Task
        If host Is Nothing OrElse String.IsNullOrEmpty(deviceId) Then Return
        If host.View.IsConnectingDevice(deviceId) Then
            SetActive(host Is RightHost)
            FocusPanel(host)
            Return
        End If
        Dim d = LinkedDevices.Find(deviceId)
        If d Is Nothing Then Return
        If Not d.IsOnline Then
            host.View.CancelConnecting()
            ' the panel stays where it was
            ShowNote(host, New DeviceFailure(DeviceFailureKind.Offline) With {.Device = If(LinkedDevices.CaptionOf(deviceId), d.Name)}.Words(LanguageCode))
            FocusPanel(host)
            Return
        End If
        SetActive(host Is RightHost)
        host.HideInfo()
        Dim caption = If(LinkedDevices.CaptionOf(deviceId), d.Name)
        Dim token = host.View.BeginDeviceConnect(deviceId, caption)
        FocusPanel(host)
        Dim watch = Stopwatch.StartNew()
        Dim readErr As DeviceFailure = Nothing
        Try
            Dim testReader = ReadLinkedFoldersForTest
            If testReader IsNot Nothing Then
                Dim testFolders = Await testReader(deviceId, token)
                If testFolders IsNot Nothing Then DeviceSessions.SetFoldersForTest(testFolders)
            Else
                Await Task.Run(Function() DeviceSessions.ReadFoldersAsync(token), token)
            End If
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Return
        Catch ex As DeviceFailure
            readErr = ex
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            readErr = New DeviceFailure(DeviceFailureKind.Failed, ex.Message, ex)
        End Try
        If _exchangeClosed OrElse token.IsCancellationRequested OrElse Not host.View.IsConnectingToken(token) Then Return
        If readErr IsNot Nothing Then
            If readErr.Device.Length = 0 Then readErr.Device = caption
            host.View.FailDeviceConnect(DevicePlace.ListPath(deviceId), caption, readErr.Words(LanguageCode))
            FocusPanel(host)
            Return
        End If
        Dim offered = DeviceSessions.FoldersOf(deviceId)
        If offered.Count = 1 AndAlso offered(0).CanOpen Then
            Await host.NavigateToConnectingAsync(DevicePlace.PathOf(offered(0).ResourceId), deviceId, caption)
        Else
            Dim listTarget = DevicePlace.ListPath(deviceId)
            If host.View.IsDefaultReader Then
                host.NavigateToPreloaded(listTarget, DevicePlace.BuildListResult(listTarget, watch.Elapsed))
            Else
                Await host.NavigateToConnectingAsync(listTarget, deviceId, caption)
            End If
        End If
        FocusPanel(host)
    End Function

    ' The drive bar's "Devices" button: a click or a right-click opens the devices section.
    Private Function DevicesButton(host As PanelHost) As UIElement
        Dim b As New PanelDriveButton(selectable:=False) With {
            .Content = ExchangeTexts.T("exch.button", LanguageCode), .Padding = New Thickness(6, 0, 6, 0), .Margin = New Thickness(6, 0, 0, 0),
            .Focusable = False, .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border"),
            .ToolTip = ExchangeTexts.T("exch.devices", LanguageCode)}
        AutomationProperties.SetName(b, ExchangeTexts.T("exch.devices", LanguageCode))
        AddHandler b.Click, Sub()
                                b.ContextMenu = DevicesMenu(host)
                                ShowAt(b.ContextMenu, b, PlacementMode.Bottom)
                            End Sub
        ' the right-click menu is built as it opens, so it shows the list as it is now
        AddHandler b.ContextMenuOpening, Sub(s, e) b.ContextMenu = DevicesMenu(host)
        b.ContextMenu = New ContextMenu()
        Return b
    End Function

    Friend Function DevicesMenu(host As PanelHost) As ContextMenu
        Dim menu As New ContextMenu()
        AutomationProperties.SetName(menu, ExchangeTexts.T("exch.devices", LanguageCode))
        ' FILEDO-0582: the local network is where the owner looks for "devices" too
        Dim networkEntries = NetworkMenuItems(host)
        Dim exchangeEntries = ExchangeMenuItems(host)
        Dim sources = DeviceSourceItems(host)
        For Each source In sources
            menu.Items.Add(source)
        Next
        If sources.Count > 0 Then menu.Items.Add(New Separator())
        Dim budget = MenuItemBudget()
        If sources.Count + networkEntries.Count + MenuGrouping.CountSelectable(exchangeEntries) <= budget Then
            For Each networkEntry In networkEntries
                menu.Items.Add(networkEntry)
            Next
            menu.Items.Add(New Separator())
            For Each sectionEntry In exchangeEntries
                menu.Items.Add(sectionEntry)
            Next
            Return menu
        End If
        If networkEntries.Count > 0 Then
            Dim netTitle = CommanderText.T("menu.group.network", LanguageCode)
            Dim netIcon = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.network"))
            menu.Items.Add(MenuGrouping.MakeGroup(netTitle, MenuGrouping.PartitionItems(networkEntries, LanguageCode, netTitle, budget, netIcon).Cast(Of Control)(), iconFactory:=netIcon))
        End If
        PopulateExchangeSubmenu(menu.Items, host, Math.Max(1, budget - MenuGrouping.CountSelectable(menu.Items)))
        Return menu
    End Function

    ' Populates an exchange section in a grouped menu (DevicesMenu or BuildDriveMenu), keeping every level within the adaptive budget.
    Friend Sub PopulateExchangeSubmenu(target As ItemCollection, host As PanelHost, Optional maxItems As Integer? = Nothing)
        Dim submenuBudget = MenuItemBudget()
        Dim rootLimit = Math.Max(1, If(maxItems.HasValue, maxItems.Value, submenuBudget))
        Dim state = EffectiveExchangeState()
        Dim statusNotices As New List(Of Control)()
        Dim accountActions As New List(Of MenuItem)()
        If state = ExchangeState.SignedOut Then
            accountActions.Add(LinkDeviceMenuItem(False))
            accountActions.Add(MenuEntry(ExchangeTexts.T("exch.signIn", LanguageCode), Sub() SignInToDevices(""), MenuGlyphs.ForRole("exch.signIn")))
        ElseIf state = ExchangeState.AsksAgain Then
            Dim reason = CommanderExchange.AsksAgainText(If(CommanderExchange.AsksAgainReason, ExchangeKitSignInRequiredReason.TokenNotAccepted), LanguageCode)
            Dim again = MenuEntry(ExchangeTexts.T("exch.signInAgain", LanguageCode), Sub() SignInToDevices(reason), MenuGlyphs.ForRole("exch.signIn"))
            again.ToolTip = reason
            accountActions.Add(again)
        Else
            CommanderExchange.RefreshSoon()
            RefreshDeviceFoldersSoon()
            Dim rows = CommanderExchange.Devices()
            If CommanderExchange.SessionReplaced Then statusNotices.Add(ReplacedNotice())
            If Not CommanderExchange.SessionReplaced AndAlso CommanderExchange.LastUnreachable Then
                statusNotices.Add(New MenuItem() With {.Header = ExchangeTexts.T("exch.unreachable", LanguageCode), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
            ElseIf rows.Count = 0 AndAlso CommanderDriveExchange.Devices.Count = 0 Then
                statusNotices.Add(New MenuItem() With {.Header = ExchangeTexts.T("exch.loading", LanguageCode), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
            End If
            Dim behind = CurrentCircleBehind()
            Dim showRelink = CurrentCircleShowRelinkNote()
            If showRelink Then statusNotices.Add(RelinkNotice())
            If behind OrElse showRelink Then accountActions.Add(RelinkDeviceMenuItem())
            If Not behind Then accountActions.Add(LinkDeviceMenuItem(True))
        End If
        Dim deviceItems = AccountDevices(state).Select(Function(d) DeviceItem(d, host)).ToList()
        Dim shareItems = If(state = ExchangeState.SignedIn, ShareMenuItems().OfType(Of MenuItem)().ToList(), New List(Of MenuItem)())
        accountActions.Add(MyDevicesMenuItem())
        accountActions.Add(ExternalControlMenuItem())
        If state <> ExchangeState.SignedOut Then
            accountActions.Add(MenuEntry(ExchangeTexts.T("exch.signOut", LanguageCode), Sub() SignOutOfDevices(), MenuGlyphs.ForRole("exch.signOut")))
        End If
        Dim driveActions = DriveMenuItems().OfType(Of MenuItem)().ToList()

        For Each notice In statusNotices
            target.Add(notice)
        Next
        Dim total = deviceItems.Count + shareItems.Count + accountActions.Count + driveActions.Count
        If total <= rootLimit Then
            For Each mi In deviceItems
                target.Add(mi)
            Next
            For Each mi In shareItems
                target.Add(mi)
            Next
            For Each mi In accountActions
                target.Add(mi)
            Next
            If driveActions.Count > 0 Then
                target.Add(New Separator())
                For Each mi In driveActions
                    target.Add(mi)
                Next
            End If
            Return
        End If

        Dim grouped As New List(Of MenuItem)()
        Dim devIcon = MenuIconFactory(MenuGlyphs.ForRole("exch.devices"))
        If deviceItems.Count > 0 Then
            Dim devTitle = ExchangeTexts.T("exch.connectedDevices", LanguageCode)
            grouped.Add(MenuGrouping.MakeGroup(devTitle, MenuGrouping.PartitionItems(deviceItems, LanguageCode, devTitle, submenuBudget, devIcon).Cast(Of Control)(), iconFactory:=devIcon))
        End If
        If shareItems.Count > 0 Then
            Dim shareTitle = CommanderText.T("menu.group.deviceShare", LanguageCode)
            Dim shareIcon = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.deviceShare"))
            grouped.Add(MenuGrouping.MakeGroup(shareTitle, MenuGrouping.PartitionItems(shareItems, LanguageCode, shareTitle, submenuBudget, shareIcon).Cast(Of Control)(), iconFactory:=shareIcon))
        End If
        Dim tailActions = accountActions.Concat(driveActions).ToList()
        If tailActions.Count > 0 Then
            If grouped.Count + tailActions.Count <= rootLimit Then
                For Each g In grouped
                    target.Add(g)
                Next
                If target.Count > 0 Then target.Add(New Separator())
                For Each a In tailActions
                    target.Add(a)
                Next
                Return
            End If
            Dim manageTitle = CommanderText.T("menu.group.manage", LanguageCode)
            Dim manageIcon = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.manage"))
            grouped.Add(MenuGrouping.MakeGroup(manageTitle, MenuGrouping.PartitionItems(tailActions, LanguageCode, manageTitle, submenuBudget, manageIcon).Cast(Of Control)(), iconFactory:=manageIcon))
        End If
        If grouped.Count <= rootLimit Then
            For Each g In grouped
                target.Add(g)
            Next
        Else
            Dim devGroupTitle = ExchangeTexts.T("exch.button", LanguageCode)
            target.Add(MenuGrouping.MakeGroup(devGroupTitle, MenuGrouping.PartitionItems(grouped, LanguageCode, devGroupTitle, submenuBudget, devIcon).Cast(Of Control)(), iconFactory:=devIcon))
        End If
    End Sub

    ' The devices section of a menu, in order: the heading, then the sign-in or the devices and the sign-out, then the
    ' Google Drive sign-in or sign-out when this build carries a Drive client (FILEDO-0570).
    Friend Function ExchangeMenuItems(host As PanelHost) As List(Of Control)
        Dim items = DeviceMenuItems(host)
        items.AddRange(DriveMenuItems())
        Return items
    End Function

    Private Function DriveMenuItems() As List(Of Control)
        Dim items As New List(Of Control)()
        Dim keys = CommanderDrive.MenuKeys(CommanderDrive.IsConfigured, CommanderDrive.IsSignedIn())
        If keys.Length = 0 Then Return items
        items.Add(New Separator())
        For Each key In keys
            Dim k = key
            Dim entry = MenuEntry(ExchangeTexts.T(k, LanguageCode), Sub()
                                                                       If k = "drive.signOut" Then SignOutOfDrive() Else SignInToDrive()
                                                                   End Sub,
                                  MenuGlyphs.ForRole(If(k = "drive.signOut", "exch.signOut", "exch.signIn")))
            If k = "drive.signIn" AndAlso CommanderDrive.SigningIn Then entry.IsEnabled = False
            items.Add(entry)
        Next
        Return items
    End Function

    Private Async Sub SignInToDrive()
        ShowNote(ActiveHost, ExchangeTexts.T("drive.waiting", LanguageCode))
        Dim lang = LanguageCode
        Dim outcome = Await Task.Run(Function() CommanderDrive.SignInAsync(lang))
        If Not outcome.HasValue Then Return
        ShowNote(ActiveHost, CommanderDrive.OutcomeText(outcome.Value, LanguageCode))
        If outcome.Value = ExchangeKitDriveSignInOutcome.Signed Then
            CommanderDriveExchange.Reset()
            StartDriveChannel()
        End If
    End Sub

    Private Async Sub SignOutOfDrive()
        Await Task.Run(Function() CommanderDrive.SignOutAsync())
        CommanderDriveExchange.Reset()
        ShowNote(ActiveHost, ExchangeTexts.T("drive.signedOut", LanguageCode))
    End Sub

    ' The server's sign-in or sign-out, and between them one entry per device of either channel.
    Private Function DeviceMenuItems(host As PanelHost) As List(Of Control)
        Dim items As New List(Of Control)()
        Dim state = EffectiveExchangeState()
        If state = ExchangeState.SignedOut Then
            items.Add(LinkDeviceMenuItem(False))
            items.Add(MenuEntry(ExchangeTexts.T("exch.signIn", LanguageCode), Sub() SignInToDevices(""), MenuGlyphs.ForRole("exch.signIn")))
        ElseIf state = ExchangeState.AsksAgain Then
            Dim reason = CommanderExchange.AsksAgainText(If(CommanderExchange.AsksAgainReason, ExchangeKitSignInRequiredReason.TokenNotAccepted), LanguageCode)
            Dim again = MenuEntry(ExchangeTexts.T("exch.signInAgain", LanguageCode), Sub() SignInToDevices(reason), MenuGlyphs.ForRole("exch.signIn"))
            again.ToolTip = reason
            items.Add(again)
        Else
            CommanderExchange.RefreshSoon()
            RefreshDeviceFoldersSoon()
            Dim rows = CommanderExchange.Devices()
            If CommanderExchange.SessionReplaced Then items.Add(ReplacedNotice())
            If Not CommanderExchange.SessionReplaced AndAlso CommanderExchange.LastUnreachable Then
                items.Add(New MenuItem() With {.Header = ExchangeTexts.T("exch.unreachable", LanguageCode), .IsEnabled = False})
            ElseIf rows.Count = 0 AndAlso CommanderDriveExchange.Devices.Count = 0 Then
                items.Add(New MenuItem() With {.Header = ExchangeTexts.T("exch.loading", LanguageCode), .IsEnabled = False})
            End If
            If CurrentCircleShowRelinkNote() Then items.Add(RelinkNotice())
        End If
        ' FILEDO-0572: the server's devices and the Google Drive ones, joined by device id.
        For Each d In AccountDevices(state)
            items.Add(DeviceItem(d, host))
        Next
        If state = ExchangeState.SignedIn Then
            Dim behind = CurrentCircleBehind()
            Dim showRelink = CurrentCircleShowRelinkNote()
            If behind OrElse showRelink Then items.Add(RelinkDeviceMenuItem())
            If Not behind Then items.Add(LinkDeviceMenuItem(True))
        End If
        If state = ExchangeState.SignedIn Then items.AddRange(ShareMenuItems())
        items.Add(MyDevicesMenuItem())
        items.Add(ExternalControlMenuItem())
        If state <> ExchangeState.SignedOut Then items.Add(MenuEntry(ExchangeTexts.T("exch.signOut", LanguageCode), Sub() SignOutOfDevices(), MenuGlyphs.ForRole("exch.signOut")))
        Return items
    End Function

    Private Function ReplacedNotice() As MenuItem
        Dim text = ExchangeTexts.T("exch.session.replaced", LanguageCode)
        Dim notice As New MenuItem() With {
            .Header = New TextBlock() With {.Text = text, .TextWrapping = TextWrapping.Wrap, .MaxWidth = 360},
            .IsEnabled = False, .Tag = MenuGrouping.HeadingTag}
        AutomationProperties.SetName(notice, text)
        Return notice
    End Function

    ' The server's rows count only while the sign-in works.
    Private Shared Function AccountDevices(state As ExchangeState) As List(Of AccountDevice)
        Dim rows = If(state = ExchangeState.SignedIn, CommanderExchange.Devices(), New List(Of ExchangeDeviceRow)())
        Return DeviceMerge.Merge(rows, CommanderDriveExchange.Devices, Not CommanderExchange.LastUnreachable)
    End Function

    Friend Shared Function CurrentState() As ExchangeState
        Try
            Return CommanderExchange.State()
        Catch ex As Exception When TypeOf ex Is IO.IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is InvalidOperationException
            Return ExchangeState.SignedOut
        End Try
    End Function

    Private Function MenuEntry(header As String, act As Action, Optional glyphId As String = Nothing) As MenuItem
        Dim mi As New MenuItem() With {.Header = header.Replace("_", "__")}
        If Not String.IsNullOrWhiteSpace(glyphId) Then SetMenuIcon(mi, glyphId)
        AddHandler mi.Click, Sub() act()
        Return mi
    End Function

    ' One device: a click opens its window; its sub-menu holds what the channels that reach it offer. A device only
    ' Google Drive knows takes files and nothing else.
    Private Function DeviceItem(d As AccountDevice, host As PanelHost) As MenuItem
        Dim row = d.ServerRow
        Dim line = DeviceMerge.Line(d, LanguageCode)
        Dim tip = CommanderExchange.ProgramName(d.Product, LanguageCode)
        If d.ViaDriveOnly Then tip &= " - " & ExchangeTexts.T("gd.label.full", LanguageCode)
        Dim mi As New MenuItem() With {.Header = line.Replace("_", "__"), .ToolTip = tip}
        SetMenuIcon(mi, MenuGlyphs.ForDeviceProduct(d.Product))
        AutomationProperties.SetName(mi, line)
        If row IsNot Nothing Then
            mi.Items.Add(MenuEntry(ExchangeTexts.T("exch.open", LanguageCode), Sub() OpenDeviceWindow(row), MenuGlyphs.ForRole("exch.open")))
            ' FILEDO-0452: the folders the device publishes open in this panel.
            Dim budget = MenuItemBudget()
            Dim folderEntries = DeviceFolderEntries(row, host)
            Dim extrasCount = 1 + If(d.SendRoute <> DeviceSendRoute.None, 1, 0) + If(Not row.IsThisDevice, 1, 0)
            If folderEntries.Count + extrasCount <= budget Then
                For Each folderEntry In folderEntries
                    mi.Items.Add(folderEntry)
                Next
            Else
                Dim folderTitle = CommanderText.T("menu.group.sharedFolders", LanguageCode)
                Dim folderIcon = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.sharedFolders"))
                mi.Items.Add(MenuGrouping.MakeGroup(folderTitle, MenuGrouping.PartitionItems(folderEntries, LanguageCode, folderTitle, budget, folderIcon).Cast(Of Control)(), iconFactory:=folderIcon))
            End If
        End If
        If d.SendRoute <> DeviceSendRoute.None Then
            mi.Items.Add(MenuEntry(ExchangeTexts.T("exch.send.selection", LanguageCode), Sub() SendByRoute(d, CurrentContext()), MenuGlyphs.ForRole("exch.send")))
        End If
        If row IsNot Nothing AndAlso Not row.IsThisDevice Then mi.Items.Add(MenuEntry(ExchangeTexts.T("exch.cmd.open", LanguageCode), Sub() OpenDeviceCommands(row), MenuGlyphs.ForRole("exch.commands")))
        mi.IsEnabled = mi.Items.Count > 0
        Return mi
    End Function

    Private Sub SendByRoute(d As AccountDevice, c As ActionContext)
        If d.SendRoute = DeviceSendRoute.Drive Then
            SendThroughDrive(d.DriveDevice, c)
        ElseIf d.SendRoute = DeviceSendRoute.Server Then
            SendToDevice(d.ServerRow, c)
        End If
    End Sub

    Friend Sub OpenDeviceWindow(row As ExchangeDeviceRow)
        Dim open As ExchangeDeviceWindow = Nothing
        If _deviceWindows.TryGetValue(row.DeviceId, open) Then
            open.Activate()
            Return
        End If
        Dim send As Action = Nothing
        Dim merged = DeviceMerge.Merge({row}, CommanderDriveExchange.Devices, Not CommanderExchange.LastUnreachable).First(Function(d) d.ServerRow Is row)
        If merged.SendRoute <> DeviceSendRoute.None Then send = Sub() SendByRoute(merged, CurrentContext())
        Dim folders = DeviceSessions.FoldersOf(row.DeviceId).Select(
            Function(f) Tuple.Create(FolderLine(f), If(f.CanOpen, New Action(Sub() OpenDeviceFolder(ActiveHost, f)), Nothing))).ToList()
        Dim commands As Action = If(row.IsThisDevice, Nothing, New Action(Sub() OpenDeviceCommands(row)))
        Dim publishing = If(row.IsThisDevice, PublishViews.ThisPcSection(LanguageCode, AddressOf Role), Nothing)
        Dim w As New ExchangeDeviceWindow(row, LanguageCode, AddressOf Role, send, folders, commands, ClipboardActions(), publishing) With {.Owner = Me, .FontFamily = FontFamily}
        _deviceWindows(row.DeviceId) = w
        AddHandler w.Closed, Sub() _deviceWindows.Remove(row.DeviceId)
        w.Show()
    End Sub

    ' ---- publishing a folder (FILEDO-1434) --------------------------------------------------------

    ' The one selected folder, else the panel's own folder.
    Private Shared Function PublishTarget(c As ActionContext) As String
        If c Is Nothing Then Return ""
        If c.Items.Count = 1 AndAlso c.Items(0).IsFolder Then Return c.Paths(0)
        Return If(c.Folder, "")
    End Function

    ' The folder's right-click entry: only for a local folder of a signed-in PC.
    Friend Function PublishMenuExtra(c As ActionContext) As Tuple(Of String, Action)
        If c Is Nothing OrElse c.Items.Count <> 1 OrElse Not c.Items(0).IsFolder Then Return Nothing
        If CurrentState() <> ExchangeState.SignedIn Then Return Nothing
        If ExchangeCommands.IsPersonalNow() Then
            If Not OfferedFoldersModel.IsLocalFolderCandidate(c.Paths(0)) Then Return Nothing
        ElseIf Not ExchangePublish.IsPublishable(c.Paths(0), CommanderExchange.SecretsDirectory()) Then
            Return Nothing
        End If
        Return Tuple.Create(ActionTexts.ActionName("devices.publishFolder", LanguageCode), New Action(Sub() PublishFolder(c)))
    End Function

    ' Warning first while publishing is off, then the name and PIN; cancelling either leaves everything as it was.
    ' In Personal mode (FILEDO-1657), redirects to Share Manager when installed or adds straight to offered folders
    ' with no switch warning and no PIN prompt.
    Private Async Sub PublishFolder(c As ActionContext)
        Await PublishFolderAsync(c)
    End Sub

    Friend Async Function PublishFolderAsync(c As ActionContext) As Task
        Dim host = If(c?.Host, ActiveHost)
        Dim lang = LanguageCode
        Try
            Dim folder = PublishTarget(c)
            Dim overrideOps = OfferedOpsForTest
            Dim usePersonal = If(overrideOps IsNot Nothing,
                                 overrideOps.IsPersonalActive(),
                                 CurrentState() = ExchangeState.SignedIn AndAlso ExchangeCommands.IsPersonalNow())
            If usePersonal Then
                Dim sharePresent = If(overrideOps IsNot Nothing,
                                      overrideOps.Producer = OfferedProducer.ShareManager OrElse overrideOps.IsShareManagerInstalled(),
                                      IsShareManagerPresentForOffered())
                If sharePresent Then
                    If overrideOps IsNot Nothing Then
                        overrideOps.HandOverToShareManager()
                    Else
                        HandOverToShareManager()
                    End If
                    Return
                End If
                Dim addRes = If(overrideOps IsNot Nothing,
                                Await overrideOps.AddFolderAsync(folder, lang, Threading.CancellationToken.None),
                                Await ExchangeOffered.AddFolderAsync(folder, lang, Threading.CancellationToken.None))
                ShowNote(host, OfferedFoldersModel.PublishNoteText(folder, addRes, lang))
                Return
            End If
            Dim refusal As PublishOutcome? = Nothing
            If CurrentState() <> ExchangeState.SignedIn Then
                refusal = PublishOutcome.NotSignedIn
            ElseIf Not ExchangePublish.IsPublishable(folder, CommanderExchange.SecretsDirectory()) Then
                refusal = PublishOutcome.NotALocalFolder
            End If
            If refusal.HasValue Then
                ShowNote(host, PublishViews.OutcomeText(refusal.Value, "", lang))
                Return
            End If
            Dim wasOn = ExchangePublish.IsOn()
            If Not wasOn AndAlso Not PublishViews.AskTurnOn(Me, lang, AddressOf Role) Then Return
            Dim name = ""
            Dim pin = ""
            If Not PublishViews.AskFolder(Me, folder, lang, AddressOf Role, name, pin) Then Return
            Dim report = Await Task.Run(Async Function()
                                            If Not wasOn Then Await ExchangePublish.SetOnAsync(True)
                                            Return Await ExchangePublish.PublishAsync(folder, pin, displayName:=name)
                                        End Function)
            Dim shown = If(name <> "", name, IO.Path.GetFileName(IO.Path.TrimEndingDirectorySeparator(folder)))
            ShowNote(host, PublishViews.OutcomeText(report.Outcome, shown, lang))
        Catch
            ShowNote(host, ExchangeTexts.T("exch.pub.failed", lang))
        End Try
    End Function

    ' ---- sending the selection (FILEDO-0453) ------------------------------------------------------

    ' At most this many devices are named in the file's right-click menu; the command list shows them all.
    Private Const MenuTargets As Integer = 10

    ' Why this selection cannot be sent ("" when it can): files and folders of this PC or a share go as they are.
    Friend Shared Function SendRefusal(c As ActionContext) As String
        If c Is Nothing OrElse String.IsNullOrEmpty(c.Folder) OrElse c.Items.All(Function(i) i.IsParent) Then Return "exch.send.nothing"
        If DevicePlace.IsDevicePath(c.Folder) OrElse Places.IsInsideArchive(c.Folder) OrElse SecretPlace.IsInside(c.Folder) OrElse AddonPlace.IsAddonPath(c.Folder) OrElse
           NetworkDevices.IsDevicesPath(c.Folder) OrElse DevicePlace.IsListPath(c.Folder) Then Return "exch.send.copyFirst"
        Return ""
    End Function

    ' The devices the server carries files to; none while the sign-in does not work. One the server cannot reach
    ' and Google Drive can is offered through Drive instead (DriveSendEntries).
    Private Function SendTargets() As List(Of ExchangeDeviceRow)
        Dim state = CurrentState()
        If state = ExchangeState.SignedIn Then CommanderExchange.RefreshSoon()
        Return CommanderExchange.Ordered(AccountDevices(state).Where(Function(d) d.SendRoute = DeviceSendRoute.Server).Select(Function(d) d.ServerRow))
    End Function

    ' "Send to .." entries of the file's right-click menu.
    Friend Function SendMenuExtras(c As ActionContext) As List(Of Tuple(Of String, Action))
        Dim list As New List(Of Tuple(Of String, Action))()
        If SendRefusal(c) <> "" Then Return list
        For Each target In SendTargets().Take(MenuTargets)
            Dim row = target
            list.Add(Tuple.Create(String.Format(ExchangeTexts.T("exch.send.to", LanguageCode),
                                                CommanderExchange.NameWithProgram(row.Name, row.Product, LanguageCode)),
                                  New Action(Sub() SendToDevice(row, c))))
        Next
        list.AddRange(DriveSendEntries(c))
        Return list
    End Function

    ' The command: asks which device, then sends.
    Private Sub SendSelectionToDevice(c As ActionContext)
        Dim host = If(c.Host, ActiveHost)
        Dim refusal = SendRefusal(c)
        If refusal <> "" Then
            ShowNote(host, ExchangeTexts.T(refusal, LanguageCode))
            Return
        End If
        Dim targets = SendTargets()
        Dim drive = DriveSendEntries(c)
        If targets.Count = 0 AndAlso drive.Count = 0 Then
            ShowNote(host, ExchangeTexts.T("exch.send.noTarget", LanguageCode))
            Return
        End If
        Dim menu = BuildSendTargetMenu(targets, drive, c)
        ShowAt(menu, host.View.List, PlacementMode.Relative)
    End Sub

    Friend Function BuildSendTargetMenu(targets As IList(Of ExchangeDeviceRow),
                                        drive As IList(Of Tuple(Of String, Action)),
                                        c As ActionContext) As ContextMenu
        Dim menu As New ContextMenu()
        AutomationProperties.SetName(menu, ExchangeTexts.T("exch.send.choose", LanguageCode))
        menu.Items.Add(New MenuItem() With {.Header = ExchangeTexts.T("exch.send.choose", LanguageCode), .IsEnabled = False, .FontWeight = FontWeights.SemiBold, .Tag = MenuGrouping.HeadingTag})
        Dim deviceItems As New List(Of MenuItem)()
        For Each target In targets
            Dim row = target
            deviceItems.Add(MenuEntry(CommanderExchange.DeviceLine(row, LanguageCode), Sub() SendToDevice(row, c), MenuGlyphs.ForDeviceProduct(row.Product)))
        Next
        Dim driveItems As New List(Of MenuItem)()
        For Each d In drive
            driveItems.Add(MenuEntry(d.Item1, d.Item2, MenuGlyphs.ForRole("exch.drive")))
        Next
        Dim budget = MenuItemBudget()
        If deviceItems.Count + driveItems.Count <= budget Then
            For Each mi In deviceItems
                menu.Items.Add(mi)
            Next
            For Each mi In driveItems
                menu.Items.Add(mi)
            Next
            Return menu
        End If
        Dim devIcon = MenuIconFactory(MenuGlyphs.ForRole("exch.devices"))
        Dim driveIcon = MenuIconFactory(MenuGlyphs.ForRole("exch.drive"))
        If deviceItems.Count > 0 AndAlso driveItems.Count > 0 Then
            Dim devTitle = ExchangeTexts.T("exch.devices", LanguageCode)
            menu.Items.Add(MenuGrouping.MakeGroup(devTitle, MenuGrouping.PartitionItems(deviceItems, LanguageCode, devTitle, budget, devIcon).Cast(Of Control)(), iconFactory:=devIcon))
            Dim driveTitle = CommanderText.T("drive.bar", LanguageCode)
            menu.Items.Add(MenuGrouping.MakeGroup(driveTitle, MenuGrouping.PartitionItems(driveItems, LanguageCode, driveTitle, budget, driveIcon).Cast(Of Control)(), iconFactory:=driveIcon))
        Else
            Dim all = deviceItems.Concat(driveItems).ToList()
            Dim prefix = If(deviceItems.Count > 0, ExchangeTexts.T("exch.devices", LanguageCode), CommanderText.T("drive.bar", LanguageCode))
            MenuGrouping.AddPartitioned(menu.Items, all, LanguageCode, prefix, budget, If(deviceItems.Count > 0, devIcon, driveIcon))
        End If
        Return menu
    End Function

    ' One background job: folders are packed, then everything goes to the device.
    Friend Sub SendToDevice(row As ExchangeDeviceRow, c As ActionContext)
        Dim refusal = SendRefusal(c)
        If refusal <> "" Then
            ShowNote(If(c?.Host, ActiveHost), ExchangeTexts.T(refusal, LanguageCode))
            Return
        End If
        Dim paths = c.Paths
        Dim lang = LanguageCode
        Dim cli = Places.FindCli()
        Dim report As ExchangeSendReport = Nothing
        StartAddonJob(String.Format(ExchangeTexts.T("exch.send.run", lang), ItemsText(paths), row.Name), c.Folder,
            Function(job, token)
                report = ExchangeSend.SendAsync(row, paths, cli, lang, token).GetAwaiter().GetResult()
                Return If(report.Sent OrElse report.Stopped, Nothing, report.Text)
            End Function, Nothing, "exchange", Function() report.Text)
    End Sub

    ' The self-test answers the publishing warning in place of the window.
    Friend Property PublishWarningForTest As Func(Of Boolean)

    ' Settings' publishing switch (FILEDO-0457): turning it on warns first, turning it off stops every folder.
    Friend Sub SetPublishing(isOn As Boolean)
        If isOn = ExchangePublish.IsOn() Then Return
        If isOn Then
            Dim agreed = If(PublishWarningForTest IsNot Nothing, PublishWarningForTest.Invoke(),
                            PublishViews.AskTurnOn(Me, LanguageCode, AddressOf Role))
            If Not agreed Then Return
        End If
        ' the switch is written before the first wait, so the caller reads the new state at once
        ExchangePublish.SetOnAsync(isOn).ContinueWith(
            Sub(t)
                If t.IsFaulted Then Dispatcher.BeginInvoke(Sub() ShowNote(ActiveHost, ExchangeTexts.T("exch.pub.failed", LanguageCode)))
            End Sub)
    End Sub

    Private Function EffectiveExchangeState() As ExchangeState
        If ExchangeStateForTest.HasValue Then Return ExchangeStateForTest.Value
        Return CurrentState()
    End Function

    Private Function CurrentCircleBehind() As Boolean
        If CircleHealthForTest IsNot Nothing Then Return CircleHealthForTest.IsBehind
        If _circleHealthEntryId.Length > 0 AndAlso String.Equals(_circleHealthEntryId, CurrentExchangeEntryId(), StringComparison.Ordinal) Then
            Return _circleIsBehind
        End If
        Return LinkedDevices.IsBehind()
    End Function

    Private Function CurrentCircleShowRelinkNote() As Boolean
        If CircleHealthForTest IsNot Nothing Then Return CircleHealthForTest.ShowRelinkNote
        If _circleHealthEntryId.Length > 0 AndAlso String.Equals(_circleHealthEntryId, CurrentExchangeEntryId(), StringComparison.Ordinal) Then
            Return _circleShowRelinkNote
        End If
        Return LinkedDevices.ShowRelinkNote()
    End Function

    Private Sub ClearCircleHealthCache()
        _circleHealthEntryId = ""
        _circleIsBehind = False
        _circleShowRelinkNote = False
    End Sub

    Private Function RelinkNotice() As MenuItem
        Dim text = PersonalTexts.T("my-devices-relink-note", LanguageCode)
        Dim notice As New MenuItem() With {
            .Header = New TextBlock() With {.Text = text, .TextWrapping = TextWrapping.Wrap, .MaxWidth = 360},
            .IsEnabled = False, .Tag = MenuGrouping.HeadingTag}
        AutomationProperties.SetAutomationId(notice, "my-devices-relink-note")
        AutomationProperties.SetName(notice, text)
        Return notice
    End Function

    Private Function RelinkDeviceMenuItem() As MenuItem
        Dim caption = PersonalTexts.T("my-devices-relink", LanguageCode)
        Dim mi = MenuEntry(caption, Sub() OpenLinkScreen(forceJoinOnly:=True), MenuGlyphs.ForRole("exch.signIn"))
        AutomationProperties.SetAutomationId(mi, "my-devices-relink")
        AutomationProperties.SetName(mi, caption)
        Return mi
    End Function

    Private Function LinkDeviceMenuItem(signedIn As Boolean) As MenuItem
        Dim key = If(signedIn, "my-devices-add", "link-screen")
        Dim glyph = If(signedIn, "action.add", MenuGlyphs.ForRole("exch.signIn"))
        Dim mi = MenuEntry(PersonalTexts.T(key, LanguageCode), Sub() OpenLinkScreen(forceJoinOnly:=False), glyph)
        AutomationProperties.SetAutomationId(mi, key)
        Return mi
    End Function

    Friend Sub OpenLinkScreen(Optional forceJoinOnly As Boolean = False)
        LinkDevices(forceJoinOnly)
    End Sub

    Friend Async Sub LinkDevices(Optional forceJoinOnly As Boolean = False)
        Dim w = ExchangeLinkWindow.ShowLink(Me, LanguageCode, AddressOf Role, forceJoinOnly)
        If w Is Nothing OrElse Not w.JoinSucceeded Then Return
        ExchangeLocalHandover.NotifyExplicitLinkSucceeded()
        If w.DidEnrollNewAccount Then
            Await AfterSignedInAsync(w.JoinedNote)
            LinkedDevices.RefreshSoon(True)
        Else
            CommanderExchange.RefreshSoon()
            LinkedDevices.RefreshSoon(True)
            SyncSasApprover()
            If Not String.IsNullOrEmpty(w.JoinedNote) Then ShowNote(ActiveHost, w.JoinedNote)
        End If
    End Sub

    Friend Async Function AfterSignedInAsync(Optional joinedNote As String = Nothing) As Task
        Await StopTakingCommandsAsync()
        _exchangeNote = ""
        _foldersReadAt = DateTime.MinValue
        RefreshDeviceFoldersSoon()
        RenewDriveIdentity()
        ShowNote(ActiveHost, If(String.IsNullOrEmpty(joinedNote), ExchangeTexts.T("exch.signedIn", LanguageCode), joinedNote))
        Await Task.Run(Function() ExchangeConnection.RestartAsync())
        If Not _exchangeClosed Then
            RestartTakingCommands()
            SyncSasApprover()
        End If
        Dim list = Await CommanderExchange.ReadDevicesAsync()
        If list.Unreachable Then
            ShowNote(ActiveHost, ExchangeTexts.T("exch.unreachable", LanguageCode))
        Else
            ReceiveFromDevices()
        End If
    End Function

    Friend Async Sub SignInToDevices(reason As String)
        Dim result = ExchangeSignInWindow.Ask(Me, LanguageCode, AddressOf Role, reason)
        If result Is Nothing Then Return
        Await AfterSignedInAsync(ExchangeTexts.T("exch.signedIn", LanguageCode))
    End Sub

    Friend Async Sub SignOutOfDevices()
        If Not ConfirmPrompt.Ask(Me, ExchangeTexts.T("exch.signOut", LanguageCode), ExchangeTexts.T("exch.signOut.ask", LanguageCode),
                                 ExchangeTexts.T("exch.signOut.yes", LanguageCode), LanguageCode, AddressOf Role) Then Return
        For Each w In _deviceWindows.Values.ToList()
            w.Close()
        Next
        CloseOfferedFoldersIfOwned()
        Await StopTakingCommandsAsync()
        DisposeSasApprover()
        Dim result = Await CommanderExchange.SignOutAsync()
        ApplyNoticeDecision(_joinNoticeMonitor.NotifyAccountChanged("", False))
        Await Task.Run(Function() ExchangeConnection.RefreshAsync())
        _exchangeNote = ""
        If result Is Nothing Then Return
        ShowNote(ActiveHost, ExchangeTexts.T(If(result.ServerTold, "exch.signOut.done", "exch.signOut.notTold"), LanguageCode))
    End Sub

    ' ---- "My devices" window and quiet main-window join notice (FILEDO-1650) ----------------------

    Friend ReadOnly Property CircleNoticeBarControl As Border
        Get
            Return _circleNoticeBar
        End Get
    End Property

    Friend ReadOnly Property CircleNoticeTextControl As TextBlock
        Get
            Return _circleNoticeText
        End Get
    End Property

    Friend ReadOnly Property CircleNoticeRemoveButton As Button
        Get
            Return _circleNoticeRemove
        End Get
    End Property

    Private Shared Function CurrentExchangeEntryId() As String
        If CurrentState() <> ExchangeState.SignedIn Then Return ""
        Dim e = CommanderExchange.Entry()
        Return If(e Is Nothing OrElse String.IsNullOrEmpty(e.EntryId), "", e.EntryId.Trim())
    End Function

    Friend Function MyDevicesMenuItem() As MenuItem
        Dim caption = PersonalTexts.T("my-devices", LanguageCode)
        Dim mi = MenuEntry(caption, Sub() OpenMyDevices(), MenuGlyphs.ForRole("exch.devices"))
        AutomationProperties.SetAutomationId(mi, "my-devices")
        AutomationProperties.SetName(mi, caption)
        Return mi
    End Function

    Friend Function OpenMyDevices(Optional opsOverride As IMyDevicesOperations = Nothing) As MyDevicesWindow
        Dim ops = If(opsOverride, New DefaultMyDevicesOperations(Me, _store))
        Return MyDevicesWindow.Open(Me, _store, LanguageCode, AddressOf Role, ops)
    End Function

    ' ---- "What is open to my devices" window and Share Manager hand-over (FILEDO-1657) -------------

    Friend Property OfferedOpsForTest As IOfferedFoldersOperations
    Friend Property ShareManagerPageLauncherForTest As Func(Of String, IList(Of String), Integer?)

    Private Function FindInstalledShareManager() As FoundProgram
        Dim owner = FoundProgramByKey("sharemanager")
        If owner Is Nothing OrElse Not owner.Installed Then Return Nothing
        Return owner
    End Function

    Friend Function IsShareManagerPresentForOffered() As Boolean
        Return ExchangeOffered.Producer = OfferedProducer.ShareManager OrElse FindInstalledShareManager() IsNot Nothing
    End Function

    Friend Sub CloseOfferedFoldersIfOwned()
        Dim win = OfferedFoldersWindow.ActiveInstance
        If win IsNot Nothing AndAlso (win.Owner Is Me OrElse win.Owner Is Nothing) Then
            win.Close()
        End If
    End Sub

    Friend Function OpenOfferedFolders(Optional opsOverride As IOfferedFoldersOperations = Nothing) As OfferedFoldersWindow
        Dim ops = If(opsOverride, OfferedOpsForTest)
        If ops IsNot Nothing Then
            If ops.Producer = OfferedProducer.ShareManager OrElse ops.IsShareManagerInstalled() Then
                ops.HandOverToShareManager()
                If opsOverride IsNot Nothing Then ops.Dispose()
                Return Nothing
            End If
            If Not ops.IsPersonalActive() Then
                If opsOverride IsNot Nothing Then ops.Dispose()
                Return Nothing
            End If
            Return OfferedFoldersWindow.Open(Me, _store, LanguageCode, AddressOf Role, ops)
        End If
        If IsShareManagerPresentForOffered() Then
            HandOverToShareManager()
            Return Nothing
        End If
        If CurrentState() <> ExchangeState.SignedIn OrElse Not ExchangeCommands.IsPersonalNow() Then
            Return Nothing
        End If
        Return OfferedFoldersWindow.Open(Me, _store, LanguageCode, AddressOf Role, New DefaultOfferedFoldersOperations(Me))
    End Function

    ' Tries "show --page offered-folders"; a Share Manager build that exits non-zero falls back to main window.
    Friend Sub HandOverToShareManager()
        Dim owner = FindInstalledShareManager()
        Dim exe = owner?.InUse?.Path
        If String.IsNullOrWhiteSpace(exe) Then
            ShowNote(ActiveHost, ExchangeTexts.T("exch.offered.refused.shareManager", LanguageCode))
            Return
        End If
        Dim args = OfferedFoldersModel.BuildShareManagerShowArgs()
        Dim launcher = ShareManagerPageLauncherForTest
        If launcher IsNot Nothing Then
            Dim code = launcher.Invoke(exe, args)
            If OfferedFoldersModel.ShouldFallBackToMainWindow(code) Then
                LaunchShareManagerMain(owner, exe)
            End If
            Return
        End If
        Dim workDir = If(IO.Path.GetDirectoryName(exe), "")
        Task.Run(Sub()
                     Dim info As New Diagnostics.ProcessStartInfo(exe) With {
                         .UseShellExecute = False,
                         .WorkingDirectory = workDir
                     }
                     For Each a In args
                         info.ArgumentList.Add(a)
                     Next
                     Try
                         Using p = Diagnostics.Process.Start(info)
                             If p Is Nothing Then
                                 Dispatcher.BeginInvoke(Sub() LaunchShareManagerMain(owner, exe))
                                 Return
                             End If
                             If p.WaitForExit(1500) AndAlso OfferedFoldersModel.ShouldFallBackToMainWindow(p.ExitCode) Then
                                 Dispatcher.BeginInvoke(Sub() LaunchShareManagerMain(owner, exe))
                             End If
                         End Using
                     Catch
                         Dispatcher.BeginInvoke(Sub() LaunchShareManagerMain(owner, exe))
                     End Try
                 End Sub)
    End Sub

    Private Sub LaunchShareManagerMain(owner As FoundProgram, exe As String)
        Dim info As New Diagnostics.ProcessStartInfo(exe) With {
            .UseShellExecute = False,
            .WorkingDirectory = If(IO.Path.GetDirectoryName(exe), "")
        }
        Try
            HandOffStart.Invoke(info)
        Catch
            Dim label = If(owner?.Program?.Name, "Share Manager")
            ShowNote(ActiveHost, String.Format(CommanderText.T("cmdline.failed", LanguageCode), label))
        End Try
    End Sub

    Friend Sub OpenLinkedDeviceFiles(device As ExchangeCircleDeviceInfo, targetPath As String)
        If device Is Nothing OrElse String.IsNullOrEmpty(targetPath) Then Return
        If Not device.IsOnline Then
            ShowNote(ActiveHost, New DeviceFailure(DeviceFailureKind.Offline) With {.Device = If(LinkedDevices.CaptionOf(device.DeviceId), device.Name)}.Words(LanguageCode))
            Return
        End If
        ActiveHost.NavigateTo(targetPath)
        FocusPanel(ActiveHost)
        If Not CommanderSettings.HeadlessForTest Then Activate()
    End Sub

    Private Function BuildCircleNoticeBar() As Border
        Dim barDock As New DockPanel() With {.LastChildFill = True}
        _circleNoticeDismiss = New Button() With {
            .Content = "×",
            .Padding = New Thickness(6, 0, 6, 0),
            .Margin = New Thickness(4, 0, 0, 0),
            .Background = Role("Control"),
            .Foreground = Role("TextPrimary"),
            .BorderBrush = Role("Border"),
            .ToolTip = ExchangeTexts.T("exch.mydev.notice.dismiss", LanguageCode),
            .Focusable = False
        }
        AutomationProperties.SetName(_circleNoticeDismiss, ExchangeTexts.T("exch.mydev.notice.dismiss", LanguageCode))
        AddHandler _circleNoticeDismiss.Click, Sub() DismissCircleNotice()
        DockPanel.SetDock(_circleNoticeDismiss, Dock.Right)
        barDock.Children.Add(_circleNoticeDismiss)

        _circleNoticeRemove = New Button() With {
            .Content = PersonalTexts.T("notice-device-added-remove", LanguageCode),
            .Padding = New Thickness(8, 0, 8, 0),
            .Margin = New Thickness(8, 0, 0, 0),
            .Background = Role("Control"),
            .Foreground = Role("TextPrimary"),
            .BorderBrush = Role("Border"),
            .Focusable = False
        }
        AutomationProperties.SetAutomationId(_circleNoticeRemove, "notice-device-added-remove")
        AutomationProperties.SetName(_circleNoticeRemove, PersonalTexts.T("notice-device-added-remove", LanguageCode))
        AddHandler _circleNoticeRemove.Click, Async Sub()
                                                  If _shownSamePcNotice IsNot Nothing Then
                                                      Await InvokeSamePcNoticeUndoAsync()
                                                  Else
                                                      Await InvokeCircleNoticeRemoveAsync()
                                                  End If
                                              End Sub
        DockPanel.SetDock(_circleNoticeRemove, Dock.Right)
        barDock.Children.Add(_circleNoticeRemove)

        _circleNoticeText = New TextBlock() With {
            .Foreground = Role("TextPrimary"),
            .TextWrapping = TextWrapping.Wrap,
            .VerticalAlignment = VerticalAlignment.Center
        }
        AutomationProperties.SetLiveSetting(_circleNoticeText, AutomationLiveSetting.Polite)
        barDock.Children.Add(_circleNoticeText)

        _circleNoticeBar = New Border() With {
            .Child = barDock,
            .Background = Role("SurfaceSelected"),
            .BorderBrush = Role("Border"),
            .BorderThickness = New Thickness(0, 0, 0, 1),
            .Padding = New Thickness(10, 4, 10, 4),
            .Visibility = Visibility.Collapsed
        }
        Return _circleNoticeBar
    End Function

    Friend Sub ObserveJoinNotice(read As MyDevicesReadResult, currentEntryId As String)
        If read IsNot Nothing AndAlso Not read.StaleEntry AndAlso read.Snapshot IsNot Nothing AndAlso Not read.Snapshot.Unreachable Then
            Dim resEntry = If(read.EntryId, "").Trim()
            Dim curEntry = If(currentEntryId, "").Trim()
            If String.Equals(resEntry, curEntry, StringComparison.Ordinal) Then
                If read.Snapshot.IsPersonal AndAlso curEntry.Length > 0 Then
                    _circleHealthEntryId = curEntry
                    _circleIsBehind = read.Snapshot.IsBehind
                    _circleShowRelinkNote = read.Snapshot.ShowRelinkNote
                Else
                    ClearCircleHealthCache()
                End If
            End If
        End If
        ApplyNoticeDecision(_joinNoticeMonitor.Observe(read, currentEntryId, LanguageCode))
    End Sub

    Friend Sub ForgetRemovedDevice(entryId As String, circleId As String, deviceId As String)
        _joinNoticeMonitor.ForgetRemoved(entryId, circleId, deviceId)
    End Sub

    Friend Sub DismissCircleNotice()
        Dim samePc = _shownSamePcNotice
        If samePc IsNot Nothing Then
            _shownSamePcNotice = Nothing
            If Not CommanderSettings.HeadlessForTest Then ExchangeLocalHandover.DismissNotice(samePc.Generation)
        End If
        _joinNoticeMonitor.Dismiss()
        _shownNotice = Nothing
        If _circleNoticeBar IsNot Nothing Then _circleNoticeBar.Visibility = Visibility.Collapsed
    End Sub

    Private Sub ApplyNoticeDecision(decision As CircleNoticeDecision)
        If decision Is Nothing OrElse decision.Kind = CircleNoticeChangeKind.NoChange Then Return
        If decision.Kind = CircleNoticeChangeKind.DismissNotice Then
            _shownNotice = Nothing
            If _circleNoticeBar IsNot Nothing AndAlso _shownSamePcNotice Is Nothing Then
                _circleNoticeBar.Visibility = Visibility.Collapsed
            End If
            Return
        End If
        If decision.Notice Is Nothing Then Return
        _shownSamePcNotice = Nothing
        _shownNotice = decision
        _circleNoticeText.Text = decision.Notice.Message
        AutomationProperties.SetAutomationId(_circleNoticeText, decision.Notice.WordId)
        AutomationProperties.SetName(_circleNoticeText, decision.Notice.Message)
        _circleNoticeRemove.Content = decision.Notice.ActionText
        AutomationProperties.SetAutomationId(_circleNoticeRemove, decision.Notice.ActionWordId)
        AutomationProperties.SetName(_circleNoticeRemove, decision.Notice.ActionText)
        _circleNoticeBar.Visibility = Visibility.Visible
    End Sub

    Friend Sub ApplySamePcNotice(notice As SamePcJoinNotice)
        If notice Is Nothing Then
            _shownSamePcNotice = Nothing
            If _circleNoticeBar IsNot Nothing AndAlso _shownNotice Is Nothing Then
                _circleNoticeBar.Visibility = Visibility.Collapsed
            End If
            Return
        End If
        _shownNotice = Nothing
        _shownSamePcNotice = notice
        Dim msg = notice.Message(LanguageCode)
        Dim undoText = notice.UndoActionText(LanguageCode)
        _circleNoticeText.Text = msg
        AutomationProperties.SetAutomationId(_circleNoticeText, "notice-same-pc-joined")
        AutomationProperties.SetName(_circleNoticeText, msg)
        _circleNoticeRemove.Content = undoText
        AutomationProperties.SetAutomationId(_circleNoticeRemove, "notice-same-pc-undo")
        AutomationProperties.SetName(_circleNoticeRemove, undoText)
        _circleNoticeBar.Visibility = Visibility.Visible
    End Sub

    Friend Sub HandleSamePcNoticeChanged(recipient As Object, notice As SamePcJoinNotice)
        If notice Is Nothing Then
            ApplySamePcNotice(Nothing)
            Return
        End If
        If recipient Is Nothing OrElse Object.ReferenceEquals(recipient, Me) Then
            ApplySamePcNotice(notice)
        Else
            ApplySamePcNotice(Nothing)
        End If
    End Sub

    Friend Async Function InvokeSamePcNoticeUndoAsync(Optional coordinatorOverride As ExchangeLocalHandoverCoordinator = Nothing) As Task(Of Boolean)
        If _noticeRemoveBusy Then Return False
        Dim notice = _shownSamePcNotice
        If notice Is Nothing Then Return False
        _noticeRemoveBusy = True
        Try
            Dim reply = If(coordinatorOverride IsNot Nothing,
                           Await coordinatorOverride.UndoNoticeAsync(notice, Threading.CancellationToken.None),
                           Await ExchangeLocalHandover.UndoNoticeAsync(notice, Threading.CancellationToken.None))
            If reply IsNot Nothing AndAlso reply.Succeeded Then
                _shownSamePcNotice = Nothing
                If _circleNoticeBar IsNot Nothing Then _circleNoticeBar.Visibility = Visibility.Collapsed
                If coordinatorOverride Is Nothing Then LinkedDevices.RefreshSoon(True)
                Return True
            End If
            If reply IsNot Nothing AndAlso
               (String.Equals(reply.RefusalReason, "account-or-circle-changed", StringComparison.Ordinal) OrElse
                String.Equals(reply.RefusalReason, "entry-changed", StringComparison.Ordinal) OrElse
                String.Equals(reply.RefusalReason, "circle-changed", StringComparison.Ordinal)) Then
                _shownSamePcNotice = Nothing
                If _circleNoticeBar IsNot Nothing Then _circleNoticeBar.Visibility = Visibility.Collapsed
            End If
            ShowNote(ActiveHost, ExchangeLocalHandover.UndoFailureText(reply, LanguageCode))
            Return False
        Finally
            _noticeRemoveBusy = False
        End Try
    End Function

    Friend Async Function InvokeCircleNoticeRemoveAsync(Optional opsOverride As IMyDevicesOperations = Nothing) As Task(Of Boolean)
        If _noticeRemoveBusy Then Return False
        Dim d = _shownNotice
        If d Is Nothing OrElse d.Notice Is Nothing Then Return False
        _noticeRemoveBusy = True
        Dim ownsOps = opsOverride Is Nothing
        Dim ops = If(opsOverride, New DefaultMyDevicesOperations(Me, _store))
        Try
            If Not _joinNoticeMonitor.IsActionValid(d.Generation, d.EntryId, d.CircleId, ops.CurrentEntryId(), ops.GetCircleStatus()) Then
                DismissCircleNotice()
                Return False
            End If
            If d.Notice.IsCoalesced OrElse d.Notice.Devices Is Nothing OrElse d.Notice.Devices.Count <> 1 Then
                DismissCircleNotice()
                OpenMyDevices(If(opsOverride, Nothing))
                Return True
            End If
            Dim dev = d.Notice.Devices(0)
            If Not ops.ConfirmRemove(dev) Then Return False
            If Not _joinNoticeMonitor.IsActionValid(d.Generation, d.EntryId, d.CircleId, ops.CurrentEntryId(), ops.GetCircleStatus()) Then
                DismissCircleNotice()
                ShowNote(ActiveHost, String.Format(Globalization.CultureInfo.CurrentCulture,
                                                   ExchangeTexts.T("exch.mydev.remove.accountChanged", LanguageCode),
                                                   MyDevicesModel.DisplayName(dev)))
                Return False
            End If
            Dim reply = Await ops.RemoveCircleMemberAsync(d.EntryId, d.CircleId, dev.DeviceId, ExchangeCircleFacade.DefaultTimeoutMs, Threading.CancellationToken.None)
            If reply IsNot Nothing AndAlso reply.Succeeded Then
                DismissCircleNotice()
                ShowNote(ActiveHost, MyDevicesModel.RemovedDoneText(MyDevicesModel.DisplayName(dev), LanguageCode))
                If ownsOps Then LinkedDevices.RefreshSoon(True)
                Return True
            End If
            ShowNote(ActiveHost, MyDevicesModel.RemoveFailureText(MyDevicesModel.DisplayName(dev), reply, LanguageCode))
            Return False
        Finally
            _noticeRemoveBusy = False
            If ownsOps Then ops.Dispose()
        End Try
    End Function
End Class
