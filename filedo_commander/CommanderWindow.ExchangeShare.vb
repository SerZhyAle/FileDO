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
    Private _clipboardBusy As Boolean

    ' Raised whenever the rule-8 listening switch changes (Settings or T1), so both views stay in sync.
    Friend Event ExternalControlSwitchChanged As EventHandler(Of Boolean)

    ' The clipboard entries, placed before the sign-out of a signed-in devices section. The old
    ' checkable listening toggle is retired (WINDOW.md 0.25 section 2); External control lives in
    ' ExternalControlMenuItem() so it is reachable in every account state.
    Private Function ShareMenuItems() As List(Of Control)
        Dim items As New List(Of Control)()
        Dim send = MenuEntry(ExchangeTexts.T("exch.clip.send", LanguageCode), Sub() SendClipboard())
        send.ToolTip = ExchangeTexts.T("exch.clip.send.tip", LanguageCode)
        items.Add(send)
        items.Add(MenuEntry(ExchangeTexts.T("exch.clip.take", LanguageCode), Sub() TakeClipboard()))
        Return items
    End Function

    ' Always-enabled entry opening External control (WINDOW.md 0.25 sections 1 and 2 items 6-7).
    Friend Function ExternalControlMenuItem() As MenuItem
        Dim label = ExternalControlTexts.T("name", LanguageCode)
        Dim mi As New MenuItem() With {.Header = label.Replace("_", "__")}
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
        If _clipboardBusy Then Return
        _clipboardBusy = True
        Try
            ' read here, on the window's thread; the sending runs off it
            Dim value = ExchangeClipboard.ReadLocal()
            Dim lang = LanguageCode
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

    ' Stops the listener and starts it again when the switch is on and the PC is signed in.
    Private Async Sub RestartTakingCommands()
        StopTakingCommands()
        Dim version = If(GetType(CommanderWindow).Assembly.GetName().Version?.ToString(), "")
        Try
            Dim listener = Await ExchangeCommands.StartAsync(version, AddressOf OpenFolderForDevice, AddressOf ConfirmDeviceCommand)
            If listener Is Nothing Then Return
            If Not ExchangeCommands.TakesCommands() Then
                listener.Dispose()
                Return
            End If
            _commandListener = listener
            ExternalControlWindow.ActiveInstance?.TargetView.RefreshIfChanged()
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
        Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is Security.SecurityException
            ' the devices cannot be reached: the next start of the window tries again
        End Try
    End Sub

    Private Sub StopTakingCommands()
        Dim listener = _commandListener
        _commandListener = Nothing
        listener?.Dispose()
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
