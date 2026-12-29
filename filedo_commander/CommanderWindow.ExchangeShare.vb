Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation

' The shared clipboard and commands between Commander and the account's other devices (FILEDO-0455,
' FILEDO-0791). The devices section of the drive menu gets "Send the clipboard", "Take the clipboard"
' and the always-enabled "External control" entry (WINDOW.md 0.25 sections 1 and 2 item 7); each
' device's sub-menu and window route "Commands.." to ExternalControlWindow on view-control
' pre-selecting that device.
Partial Public NotInheritable Class CommanderWindow

    Private _commandListener As ExchangeKitCommandListener
    Private _commandListenerGen As Integer
    Private _commandStarting As Boolean
    Private _commandRetryTimer As Threading.DispatcherTimer
    Private _commandRetryDelaySeconds As Integer
    Private _clipboardBusy As Boolean
    Private _accessModeWatcher As IO.FileSystemWatcher
    Private _accessModeWatchedDir As String = ""
    Private _lastKnownAccessMode As ExchangeKitAccessMode?

    ' Raised whenever the rule-8 listening switch changes (Settings or T1), so both views stay in sync.
    Friend Event ExternalControlSwitchChanged As EventHandler(Of Boolean)
    ' Raised whenever the local Personal/Strict access mode changes (FILEDO-1655).
    Friend Event AccessModeChanged As EventHandler(Of ExchangeKitAccessMode)

    ' The clipboard entries, placed before the sign-out of a signed-in devices section. The old
    ' checkable listening toggle is retired (WINDOW.md 0.25 section 2); External control lives in
    ' ExternalControlMenuItem() so it is reachable in every account state.
    Private Function ShareMenuItems() As List(Of Control)
        Dim items As New List(Of Control)()
        Dim send = MenuEntry(ExchangeTexts.T("exch.clip.send", LanguageCode), Sub() SendClipboard(), MenuGlyphs.ForRole("exch.clipSend"))
        send.ToolTip = ExchangeTexts.T("exch.clip.send.tip", LanguageCode)
        items.Add(send)
        items.Add(MenuEntry(ExchangeTexts.T("exch.clip.take", LanguageCode), Sub() TakeClipboard(), MenuGlyphs.ForRole("exch.clipTake")))
        Return items
    End Function

    ' Always-enabled entry opening External control (WINDOW.md 0.25 sections 1 and 2 items 6-7).
    Friend Function ExternalControlMenuItem() As MenuItem
        Dim label = ExternalControlTexts.T("name", LanguageCode)
        Dim mi As New MenuItem() With {.Header = label.Replace("_", "__")}
        SetMenuIcon(mi, MenuGlyphs.ForRole("exch.externalControl"))
        AutomationProperties.SetAutomationId(mi, "open-external-control")
        AutomationProperties.SetName(mi, label)
        AddHandler mi.Click, Sub() OpenExternalControl()
        Return mi
    End Function

    Friend Function LiveCommandListener() As IExternalControlListener
        Dim listener = _commandListener
        If listener Is Nothing Then Return Nothing
        Return New ExchangeKitListenerAdapter(listener)
    End Function

    ' Opens the single-instance External control window (last view, or view-control pre-selecting a device).
    Friend Function OpenExternalControl(Optional initialView As String = Nothing,
                                        Optional preselectDeviceId As String = Nothing,
                                        Optional viewThisAtT3 As Boolean = False) As ExternalControlWindow
        Dim version = If(GetType(CommanderWindow).Assembly.GetName().Version?.ToString(), "")
        Return ExternalControlWindow.Open(
            Me, _store, LanguageCode, AddressOf Role, version,
            openExchange:=Sub() OpenSettings("drives-network"),
            signIn:=Sub() SignInToDevices(""),
            openLog:=Sub() ExternalControlWindow.OpenLogFile(),
            switchChanged:=Sub(isOn) OnExternalControlSwitchChanged(isOn),
            viewThisAtT3:=viewThisAtT3,
            initialView:=initialView,
            preselectDeviceId:=preselectDeviceId,
            listenerProvider:=AddressOf LiveCommandListener)
    End Function

    Private Function ClipboardActions() As List(Of Tuple(Of String, Action))
        Return New List(Of Tuple(Of String, Action)) From {
            Tuple.Create(ExchangeTexts.T("exch.clip.send", LanguageCode), New Action(Sub() SendClipboard())),
            Tuple.Create(ExchangeTexts.T("exch.clip.take", LanguageCode), New Action(Sub() TakeClipboard()))}
    End Function

    Private Async Sub SendClipboard()
        If _clipboardBusy Then
            ShowNote(ActiveHost, ExchangeTexts.T("exch.clip.underway", LanguageCode))
            Return
        End If
        _clipboardBusy = True
        Try
            Dim lang = LanguageCode
            ' read off the window's thread, bounded (CLIPBOARD-GUARD item N): a silent owner ends the send
            Dim value = Await Task.Run(Function() ExchangeClipboard.ReadLocalBounded())
            Dim report = Await Task.Run(Function() ExchangeClipboard.SendAsync(value, lang))
            ShowNote(ActiveHost, report.Text)
        Finally
            _clipboardBusy = False
        End Try
    End Sub

    Private Async Sub TakeClipboard()
        If _clipboardBusy Then Return
        _clipboardBusy = True
        Try
            Dim host = ActiveHost
            Dim folder = host.View.Folder
            ' a file value lands in the active panel's folder when it is a folder of this PC
            If String.IsNullOrEmpty(folder) OrElse Not IO.Directory.Exists(folder) Then folder = ReceivedPlace.FolderPath()
            Dim lang = LanguageCode
            Dim report = Await Task.Run(Function() ExchangeClipboard.TakeAsync(folder, lang))
            If report.Done AndAlso report.Received IsNot Nothing Then
                If report.Received.Kind = ExchangeKitClipboardKind.File Then
                    host.NavigateTo(folder, IO.Path.GetFileName(report.Received.FilePath))
                Else
                    Try
                        ExchangeClipboard.PutLocal(report.Received)
                    Catch ex As Exception When TypeOf ex Is Runtime.InteropServices.ExternalException OrElse TypeOf ex Is NotSupportedException OrElse
                                               TypeOf ex Is IO.IOException OrElse TypeOf ex Is InvalidOperationException
                        ShowNote(host, ExchangeTexts.T("exch.clip.busy", lang))
                        Return
                    End Try
                End If
            End If
            ShowNote(host, report.Text)
        Finally
            _clipboardBusy = False
        End Try
    End Sub

    ' "Commands.." of a device other than this PC: opens External control on view-control pre-selecting it.
    Friend Sub OpenDeviceCommands(row As ExchangeDeviceRow)
        OpenExternalControl(ExternalControlWindow.ViewControl, row?.DeviceId)
    End Sub

    Private Sub OnExternalControlSwitchChanged(isOn As Boolean)
        ShowNote(ActiveHost, ExchangeTexts.T(If(isOn, "exch.cmd.take.on", "exch.cmd.take.off"), LanguageCode))
        ExternalControlWindow.ActiveInstance?.TargetView.RefreshIfChanged()
        RaiseEvent ExternalControlSwitchChanged(Me, isOn)
        UpdateCornerMarks()
        RestartTakingCommands()
    End Sub

    Friend Sub SetTakingCommands(isOn As Boolean)
        ExchangeCommands.SetTakesCommands(isOn)
        ExternalControlStore.SyncFromSwitch()
        OnExternalControlSwitchChanged(isOn)
    End Sub

    Private Function AccessModeNoticeText(mode As ExchangeKitAccessMode) As String
        Dim valueKey = If(mode = ExchangeKitAccessMode.Personal, "access-mode.personal", "access-mode.strict")
        Return PersonalTexts.T("access-mode", LanguageCode) & ": " & PersonalTexts.T(valueKey, LanguageCode)
    End Function

    ' Sets the host-local Personal/Strict access mode and applies it immediately (FILEDO-1655).
    Friend Function SetAccessMode(mode As ExchangeKitAccessMode) As Boolean
        If Not ExchangeCircle.SetAccessMode(mode) Then Return False
        _lastKnownAccessMode = mode
        ApplyAccessModeNow(mode)
        Return True
    End Function

    Private Sub ApplyAccessModeIfChanged(mode As ExchangeKitAccessMode)
        If _lastKnownAccessMode.HasValue AndAlso _lastKnownAccessMode.Value = mode Then Return
        _lastKnownAccessMode = mode
        ApplyAccessModeNow(mode)
    End Sub

    Private Sub ApplyAccessModeNow(mode As ExchangeKitAccessMode)
        Dim version = If(GetType(CommanderWindow).Assembly.GetName().Version?.ToString(), "")
        If mode = ExchangeKitAccessMode.Strict AndAlso ExchangeCommands.TakesCommands() Then
            ExternalControlStore.EnsureLoaded(ExternalControlModel.DeclaredCatalogue(version))
        End If
        If Not ExchangeCommands.ListensNow() Then
            StopTakingCommands()
        Else
            RestartTakingCommands()
        End If
        ExternalControlWindow.ActiveInstance?.TargetView.RefreshLive()
        ExternalControlWindow.ActiveInstance?.UpdateT2()
        UpdateCornerMarks()
        RaiseEvent AccessModeChanged(Me, mode)
        ShowNote(ActiveHost, AccessModeNoticeText(mode))
    End Sub

    Private Sub SyncAccessModeWatcher()
        If _exchangeClosed OrElse CommanderSettings.HeadlessForTest Then Return
        If CommanderExchange.State() <> ExchangeState.SignedIn Then
            StopAccessModeWatcher()
            Return
        End If
        Dim entry = CommanderExchange.Entry()
        Dim entryId = If(entry?.EntryId, "")
        If entryId.Length = 0 Then
            StopAccessModeWatcher()
            Return
        End If
        If ExchangeCommands.IsLinkedNow() Then
            _lastKnownAccessMode = ExchangeCommands.CurrentAccessMode()
        Else
            _lastKnownAccessMode = Nothing
        End If
        Dim dir = ExternalControlStore.StoreDirectory(entryId)
        If String.Equals(_accessModeWatchedDir, dir, StringComparison.OrdinalIgnoreCase) AndAlso _accessModeWatcher IsNot Nothing Then Return
        StopAccessModeWatcher()
        If String.IsNullOrEmpty(dir) OrElse Not IO.Directory.Exists(dir) Then Return
        Try
            Dim watcher As New IO.FileSystemWatcher(dir, "access-mode") With {
                .NotifyFilter = IO.NotifyFilters.FileName Or IO.NotifyFilters.LastWrite Or IO.NotifyFilters.Size,
                .IncludeSubdirectories = False
            }
            Dim handler As IO.FileSystemEventHandler = Sub(s, e) OnAccessModeFileChanged()
            Dim renamed As IO.RenamedEventHandler = Sub(s, e) OnAccessModeFileChanged()
            AddHandler watcher.Created, handler
            AddHandler watcher.Changed, handler
            AddHandler watcher.Deleted, handler
            AddHandler watcher.Renamed, renamed
            watcher.EnableRaisingEvents = True
            _accessModeWatcher = watcher
            _accessModeWatchedDir = dir
        Catch ex As Exception When TypeOf ex Is IO.IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is Security.SecurityException
            StopAccessModeWatcher()
        End Try
    End Sub

    Private Sub OnAccessModeFileChanged()
        Dispatcher.BeginInvoke(Sub()
                                   If _exchangeClosed OrElse Not ExchangeCommands.IsLinkedNow() Then Return
                                   ApplyAccessModeIfChanged(ExchangeCommands.CurrentAccessMode())
                               End Sub)
    End Sub

    Private Sub StopAccessModeWatcher()
        Dim watcher = _accessModeWatcher
        _accessModeWatcher = Nothing
        _accessModeWatchedDir = ""
        If watcher IsNot Nothing Then
            Try
                watcher.EnableRaisingEvents = False
                watcher.Dispose()
            Catch
            End Try
        End If
    End Sub

    Friend Shared Function NextCommandRetrySeconds(currentSeconds As Integer) As Integer
        If currentSeconds <= 0 Then Return 5
        If currentSeconds < 15 Then Return 15
        Return 30
    End Function

    Private Sub StopCommandRetryTimer()
        Dim timer = _commandRetryTimer
        _commandRetryTimer = Nothing
        timer?.Stop()
    End Sub

    Private Sub ScheduleCommandRetry(gen As Integer)
        StopCommandRetryTimer()
        If _exchangeClosed OrElse gen <> _commandListenerGen Then Return
        _commandRetryDelaySeconds = NextCommandRetrySeconds(_commandRetryDelaySeconds)
        Dim timer As New Threading.DispatcherTimer(Threading.DispatcherPriority.Background, Dispatcher) With {
            .Interval = TimeSpan.FromSeconds(_commandRetryDelaySeconds)}
        _commandRetryTimer = timer
        AddHandler timer.Tick, Sub()
                                   timer.Stop()
                                   If _commandRetryTimer Is timer Then _commandRetryTimer = Nothing
                                   If Not _exchangeClosed AndAlso gen = _commandListenerGen Then RestartTakingCommands()
                               End Sub
        timer.Start()
    End Sub

    Private Shared Async Function StopListenerOffUiAsync(listener As ExchangeKitCommandListener) As Task
        Try
            Using cts As New Threading.CancellationTokenSource(3000)
                Await listener.StopAsync(cts.Token).ConfigureAwait(False)
            End Using
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            ' withdrawal best-effort when server is unreachable or times out
        Finally
            listener.Dispose()
        End Try
    End Function

    Private Async Function StopTakingCommandsAsync() As Task
        _commandListenerGen += 1
        _commandStarting = False
        StopCommandRetryTimer()
        _commandRetryDelaySeconds = 0
        Dim listener = _commandListener
        _commandListener = Nothing
        If listener Is Nothing Then Return
        Await Task.Run(Function() StopListenerOffUiAsync(listener))
    End Function

    ' Stops the listener and starts it again when this process owns the connection, the switch is on or the PC is
    ' linked, and the PC is signed in.
    Private Async Sub RestartTakingCommands()
        Await StopTakingCommandsAsync()
        Dim gen = _commandListenerGen
        If _exchangeClosed OrElse Not ExchangeConnection.IsOwner OrElse Not ExchangeCommands.ListensNow() OrElse
           CommanderExchange.State() <> ExchangeState.SignedIn Then Return
        Dim version = If(GetType(CommanderWindow).Assembly.GetName().Version?.ToString(), "")
        _commandStarting = True
        Try
            Dim listener = Await ExchangeCommands.StartAsync(version, AddressOf OpenFolderForDevice, AddressOf ConfirmDeviceCommand)
            If listener Is Nothing Then Return
            If gen <> _commandListenerGen OrElse _exchangeClosed OrElse Not ExchangeConnection.IsOwner OrElse Not ExchangeCommands.ListensNow() Then
                Dim stale = listener
                Dim unused = Task.Run(Function() StopListenerOffUiAsync(stale))
                Return
            End If
            _commandListener = listener
            _commandRetryDelaySeconds = 0
            ExternalControlWindow.ActiveInstance?.TargetView.RefreshIfChanged()
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
        Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is Security.SecurityException
            ' the devices cannot be reached right now: retry with backoff while still owner and enabled
            If gen = _commandListenerGen AndAlso Not _exchangeClosed AndAlso ExchangeConnection.IsOwner AndAlso
               ExchangeCommands.ListensNow() AndAlso CommanderExchange.State() = ExchangeState.SignedIn Then
                ScheduleCommandRetry(gen)
            End If
        Finally
            If gen = _commandListenerGen Then _commandStarting = False
        End Try
    End Sub

    Private Sub StopTakingCommands()
        _commandListenerGen += 1
        _commandStarting = False
        StopCommandRetryTimer()
        _commandRetryDelaySeconds = 0
        Dim listener = _commandListener
        _commandListener = Nothing
        If listener Is Nothing Then Return
        Dim unused = Task.Run(Function() StopListenerOffUiAsync(listener))
    End Sub

    ' A link or its end starts or stops the listener (FILEDO-1653); a listener already as wanted stays connected.
    Private Sub FollowCommandListening()
        If _exchangeClosed Then Return
        Dim wanted = ExchangeCommands.ListensNow()
        If Not wanted Then
            If _commandListener IsNot Nothing OrElse _commandStarting OrElse _commandRetryTimer IsNot Nothing Then StopTakingCommands()
        ElseIf _commandListener Is Nothing AndAlso Not _commandStarting AndAlso _commandRetryTimer Is Nothing AndAlso
               CommanderExchange.State() = ExchangeState.SignedIn Then
            RestartTakingCommands()
        End If
    End Sub

    ' open-folder: the folder opens in the active panel (called by the kit off the window's thread).
    Private Function OpenFolderForDevice(folder As String) As Boolean
        Return Dispatcher.Invoke(Function()
                                     ActiveHost.NavigateTo(folder)
                                     Return True
                                 End Function)
    End Function

    ' REMOTE-CONTROL rule 10 "ask": the topmost non-focus-stealing prompt and T2 share one queue.
    Private Function ConfirmDeviceCommand(consent As ExchangeKitCommandConsent, ct As Threading.CancellationToken) As Task(Of Boolean)
        Return Dispatcher.InvokeAsync(Function() ExternalControlConsent.AskAsync(consent, LanguageCode, AddressOf Role, Me, ct)).Task.Unwrap()
    End Function
End Class
