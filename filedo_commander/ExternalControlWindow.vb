Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Windows.Automation
Imports System.Windows.Interop
Imports System.Windows.Threading

' The single-instance, non-modal, resizable External control window (FILEDO-0790, WINDOW.md 0.25
' sections 1, 3, 4 and 7). Default size is 720x600 logical px, minimum 560x480; size, position and
' last view persist per PC in SettingsStore.PcPart under extctl.* (never exchanged, DEVICE-EXCHANGE
' item EQ). Dual-role layout: view-control (clean ContentControl slot populated by FILEDO-0791) and
' view-this (T1, T3-T5 via ExternalControlTargetView), with T2 pinned above both views while any
' rule-10 confirmation is open. Every change applies immediately: Escape and close close with no
' Save/Apply/OK button, there is no Refresh button, and ? / F1 open help.
Friend NotInheritable Class ExternalControlWindow
    Inherits Window

    Public Const DefaultWindowWidth As Double = 720
    Public Const DefaultWindowHeight As Double = 600
    Public Const MinWindowWidth As Double = 560
    Public Const MinWindowHeight As Double = 480

    Public Const ViewControl As String = "control"
    Public Const ViewThis As String = "this"

    Private Const KeyLeft As String = "extctl.win.left"
    Private Const KeyTop As String = "extctl.win.top"
    Private Const KeyWidth As String = "extctl.win.width"
    Private Const KeyHeight As String = "extctl.win.height"
    Private Const KeyMaximized As String = "extctl.win.max"
    Private Const KeyLastView As String = "extctl.view"

    Private Shared _instance As ExternalControlWindow

    Private ReadOnly _store As SettingsStore
    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _viewControlButton As Button
    Private ReadOnly _viewThisButton As Button
    Private ReadOnly _consentPanel As ExternalControlConsentPanel
    Private ReadOnly _controlSlot As ContentControl
    Private ReadOnly _viewState As TextBlock
    Private ReadOnly _controllerView As ExternalControlControllerView
    Private ReadOnly _targetView As ExternalControlTargetView
    Private ReadOnly _targetScroller As ScrollViewer
    Private ReadOnly _liveTimer As DispatcherTimer
    Private ReadOnly _exchangeChangedHandler As EventHandler
    Private _currentView As String = ViewControl
    Private _tickCount As Integer
    Private _refreshingDevices As Boolean
    Private _pendingFocusT3 As Boolean

    ' Single-instance entry point: brings an open window to the front instead of creating a second.
    Friend Shared Function Open(owner As Window, store As SettingsStore, lang As String,
                                role As Func(Of String, Brush), version As String,
                                openExchange As Action, signIn As Action, openLog As Action,
                                switchChanged As Action(Of Boolean),
                                Optional viewThisAtT3 As Boolean = False,
                                Optional initialView As String = Nothing,
                                Optional preselectDeviceId As String = Nothing,
                                Optional listenerProvider As Func(Of IExternalControlListener) = Nothing) As ExternalControlWindow
        Dim ownerHandle = If(owner Is Nothing, IntPtr.Zero, New System.Windows.Interop.WindowInteropHelper(owner).Handle)
        Dim headless = CommanderSettings.HeadlessForTest OrElse ownerHandle = IntPtr.Zero
        If _instance IsNot Nothing Then
            If Not headless AndAlso _instance.WindowState = WindowState.Minimized Then _instance.WindowState = WindowState.Normal
            If viewThisAtT3 Then
                _instance.ShowView(ViewThis, focusT3:=True)
            ElseIf Not String.IsNullOrEmpty(initialView) Then
                _instance.ShowView(initialView)
            End If
            If Not String.IsNullOrEmpty(preselectDeviceId) Then _instance.SelectControllerDevice(preselectDeviceId)
            If Not headless Then _instance.Activate()
            Return _instance
        End If
        Dim win As New ExternalControlWindow(store, lang, role, version, openExchange, signIn, openLog, switchChanged, viewThisAtT3, initialView, preselectDeviceId, listenerProvider)
        If owner IsNot Nothing Then
            If Not headless Then win.Owner = owner
            win.FontFamily = owner.FontFamily
        End If
        _instance = win
        AddHandler win.Closed, Sub()
                                   If ReferenceEquals(_instance, win) Then _instance = Nothing
                               End Sub
        If Not headless Then win.Show()
        Return win
    End Function

    Friend Shared ReadOnly Property ActiveInstance As ExternalControlWindow
        Get
            Return _instance
        End Get
    End Property

    ' Opens the rule-11 request log file with the system viewer when present.
    Friend Shared Sub OpenLogFile()
        Dim logPath = ExternalControlModel.RecentLogPath()
        If String.IsNullOrEmpty(logPath) OrElse Not File.Exists(logPath) Then Return
        Try
            Process.Start(New ProcessStartInfo(logPath) With {.UseShellExecute = True})
        Catch ex As Exception When TypeOf ex Is ComponentModel.Win32Exception OrElse TypeOf ex Is IOException
        End Try
    End Sub

    Public Sub New(store As SettingsStore, lang As String, role As Func(Of String, Brush), version As String,
                   openExchange As Action, signIn As Action, openLog As Action,
                   switchChanged As Action(Of Boolean), Optional viewThisAtT3 As Boolean = False,
                   Optional initialViewOverride As String = Nothing,
                   Optional preselectDeviceId As String = Nothing,
                   Optional listenerProvider As Func(Of IExternalControlListener) = Nothing)
        _store = store
        _lang = lang
        _role = role

        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        Title = ExternalControlTexts.T("name", lang)
        AutomationProperties.SetName(Me, Title)
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")
        ResizeMode = ResizeMode.CanResize
        MinWidth = MinWindowWidth
        MinHeight = MinWindowHeight
        Width = DefaultWindowWidth
        Height = DefaultWindowHeight
        ShowInTaskbar = True

        Dim root As New DockPanel() With {.Margin = New Thickness(12), .LastChildFill = True}

        ' Header: title, dual-role view switcher, and ? / F1 help hook (no Refresh button).
        Dim header As New DockPanel() With {.Margin = New Thickness(0, 0, 0, 8)}
        Dim helpButton = CommanderHelp.DialogHelp(Me, CommanderHelpContent.ExternalControl, lang, role)
        DockPanel.SetDock(helpButton, Dock.Right)
        header.Children.Add(helpButton)

        Dim leftHeader As New StackPanel() With {.Orientation = Orientation.Horizontal, .VerticalAlignment = VerticalAlignment.Center}
        Dim titleText As New TextBlock() With {.Text = Title, .FontWeight = FontWeights.SemiBold,
                                               .VerticalAlignment = VerticalAlignment.Center,
                                               .Foreground = role("TextPrimary"), .Margin = New Thickness(0, 0, 12, 0)}
        leftHeader.Children.Add(titleText)

        _viewControlButton = MakeViewButton("view-control", ViewControl)
        leftHeader.Children.Add(_viewControlButton)
        _viewThisButton = MakeViewButton("view-this", ViewThis)
        _viewThisButton.Margin = New Thickness(6, 0, 0, 0)
        leftHeader.Children.Add(_viewThisButton)
        header.Children.Add(leftHeader)
        DockPanel.SetDock(header, Dock.Top)
        root.Children.Add(header)

        ' WINDOW.md 0.27: view-control repeats the T1 state line directly under the view switch.
        _viewState = New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Foreground = role("TextPrimary"),
                                           .Margin = New Thickness(0, 0, 0, 8)}
        AutomationProperties.SetAutomationId(_viewState, "view-state")
        DockPanel.SetDock(_viewState, Dock.Top)
        root.Children.Add(_viewState)

        ' Footer: only close (Escape also closes via IsCancel); changes apply immediately.
        Dim footer As New DockPanel() With {.Margin = New Thickness(0, 8, 0, 0)}
        Dim closeButton As New Button() With {.Content = ExternalControlTexts.T("close", lang),
                                              .MinWidth = 84, .Padding = New Thickness(12, 3, 12, 3),
                                              .IsCancel = True, .HorizontalAlignment = HorizontalAlignment.Right,
                                              .Background = role("Control"), .Foreground = role("TextPrimary"),
                                              .BorderBrush = role("Border")}
        AutomationProperties.SetAutomationId(closeButton, "close")
        AutomationProperties.SetName(closeButton, ExternalControlTexts.T("close", lang))
        AddHandler closeButton.Click, Sub() Close()
        DockPanel.SetDock(closeButton, Dock.Right)
        footer.Children.Add(closeButton)
        DockPanel.SetDock(footer, Dock.Bottom)
        root.Children.Add(footer)

        ' T2 stands pinned above both views while any rule-10 confirmation is open.
        _consentPanel = New ExternalControlConsentPanel(lang, role)
        _consentPanel.Panel.Margin = New Thickness(0, 0, 0, 8)
        _consentPanel.Panel.Visibility = Visibility.Collapsed
        DockPanel.SetDock(_consentPanel.Panel, Dock.Top)
        root.Children.Add(_consentPanel.Panel)

        ' Dual-role body: scrollable C1-C3 controller view (FILEDO-0791) and T1/T3-T5 target view.
        Dim bodyHost As New Grid()
        _controllerView = New ExternalControlControllerView(lang, role, store, openExchange)
        If Not String.IsNullOrEmpty(preselectDeviceId) Then _controllerView.SelectDevice(preselectDeviceId)
        Dim controlScroller As New ScrollViewer() With {.VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
                                                        .HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
                                                        .Background = role("SurfaceWindow"),
                                                        .Content = _controllerView.Panel}
        _controlSlot = New ContentControl() With {.HorizontalContentAlignment = HorizontalAlignment.Stretch,
                                                  .VerticalContentAlignment = VerticalAlignment.Stretch,
                                                  .Content = controlScroller}
        bodyHost.Children.Add(_controlSlot)

        _targetView = New ExternalControlTargetView(lang, role, store, version, openExchange, signIn, openLog, switchChanged, listenerProvider)
        _targetView.ApplyDevices(CommanderExchange.Devices())
        _targetScroller = New ScrollViewer() With {.VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
                                                   .HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
                                                   .Background = role("SurfaceWindow"),
                                                   .Content = _targetView.Panel}
        bodyHost.Children.Add(_targetScroller)
        root.Children.Add(bodyHost)
        Content = root
        AddHandler _targetView.StateShown, Sub(s, e) ShowViewState()
        ShowViewState()

        ApplyPlacement()

        Dim initialView As String
        If viewThisAtT3 Then
            initialView = ViewThis
            _pendingFocusT3 = True
        ElseIf Not String.IsNullOrEmpty(initialViewOverride) Then
            initialView = If(String.Equals(initialViewOverride, ViewThis, StringComparison.Ordinal), ViewThis, ViewControl)
        Else
            Dim saved = _store.PcPart.GetString(KeyLastView, ViewControl)
            initialView = If(String.Equals(saved, ViewThis, StringComparison.Ordinal), ViewThis, ViewControl)
        End If
        ShowView(initialView, focusT3:=False, save:=viewThisAtT3 OrElse Not String.IsNullOrEmpty(initialViewOverride))
        UpdateT2()

        _liveTimer = New DispatcherTimer(DispatcherPriority.Background) With {.Interval = TimeSpan.FromSeconds(1)}
        AddHandler _liveTimer.Tick, Sub() OnLiveTick()
        _exchangeChangedHandler = Sub(s, e)
                                      Dispatcher.BeginInvoke(Sub()
                                                                 _targetView.ApplyDevices(CommanderExchange.Devices())
                                                                 _targetView.UpdateT1()
                                                                 _controllerView.AccountChanged()
                                                                 RefreshControllerSoon()
                                                             End Sub)
                                  End Sub

        AddHandler Loaded, Sub()
                               AddHandler CommanderExchange.Changed, _exchangeChangedHandler
                               _liveTimer.Start()
                               If _pendingFocusT3 Then
                                   _pendingFocusT3 = False
                                   BringT3IntoView()
                               End If
                               RefreshDevicesSoon()
                           End Sub
        AddHandler Closing, Sub() SavePlacement()
        AddHandler Closed, Sub()
                               _liveTimer.Stop()
                               RemoveHandler CommanderExchange.Changed, _exchangeChangedHandler
                           End Sub
    End Sub

    Friend ReadOnly Property ControlSlot As ContentControl
        Get
            Return _controlSlot
        End Get
    End Property

    Friend ReadOnly Property ControllerView As ExternalControlControllerView
        Get
            Return _controllerView
        End Get
    End Property

    Friend Sub SelectControllerDevice(deviceId As String)
        _controllerView.SelectDevice(deviceId)
    End Sub

    Friend ReadOnly Property TargetView As ExternalControlTargetView
        Get
            Return _targetView
        End Get
    End Property

    Friend ReadOnly Property ConsentPanel As ExternalControlConsentPanel
        Get
            Return _consentPanel
        End Get
    End Property

    Friend ReadOnly Property CurrentView As String
        Get
            Return _currentView
        End Get
    End Property

    Private Function MakeViewButton(key As String, view As String) As Button
        Dim caption = ExternalControlTexts.T(key, _lang)
        Dim button As New Button() With {.Content = caption, .Padding = New Thickness(10, 3, 10, 3),
                                         .Background = _role("Control"), .Foreground = _role("TextPrimary"),
                                         .BorderBrush = _role("Border")}
        AutomationProperties.SetAutomationId(button, key)
        AutomationProperties.SetName(button, caption)
        AddHandler button.Click, Sub() ShowView(view)
        Return button
    End Function

    ' Switches between view-control and view-this and persists the last view per PC.
    Friend Sub ShowView(view As String, Optional focusT3 As Boolean = False, Optional save As Boolean = True)
        Dim normalized = If(String.Equals(view, ViewThis, StringComparison.Ordinal), ViewThis, ViewControl)
        _currentView = normalized
        Dim showThis = String.Equals(normalized, ViewThis, StringComparison.Ordinal)
        _controlSlot.Visibility = If(showThis, Visibility.Collapsed, Visibility.Visible)
        _targetScroller.Visibility = If(showThis, Visibility.Visible, Visibility.Collapsed)
        StyleViewButton(_viewControlButton, Not showThis)
        StyleViewButton(_viewThisButton, showThis)
        _viewState.Visibility = If(showThis, Visibility.Collapsed, Visibility.Visible)
        If save Then
            _store.PcPart.SetString(KeyLastView, normalized)
            Try
                _store.PcPart.Save()
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            End Try
        End If
        If focusT3 AndAlso showThis Then
            If IsLoaded Then
                BringT3IntoView()
            Else
                _pendingFocusT3 = True
            End If
        End If
    End Sub

    Private Sub ShowViewState()
        _viewState.Text = _targetView.StateText
        AutomationProperties.SetName(_viewState, _viewState.Text)
    End Sub

    Private Sub StyleViewButton(button As Button, active As Boolean)
        button.Background = _role(If(active, "SurfaceSelected", "Control"))
        button.BorderBrush = _role(If(active, "Accent", "Border"))
        button.Foreground = _role("TextPrimary")
        button.FontWeight = If(active, FontWeights.SemiBold, FontWeights.Normal)
    End Sub

    Private Sub BringT3IntoView()
        Dim header = FindByAutomationId(_targetView.Panel, "t3")
        header?.BringIntoView()
    End Sub

    Private Shared Function FindByAutomationId(node As DependencyObject, id As String) As FrameworkElement
        If node Is Nothing Then Return Nothing
        Dim fe = TryCast(node, FrameworkElement)
        If fe IsNot Nothing AndAlso String.Equals(AutomationProperties.GetAutomationId(fe), id, StringComparison.Ordinal) Then
            Return fe
        End If
        For Each child In LogicalTreeHelper.GetChildren(node)
            Dim dep = TryCast(child, DependencyObject)
            If dep Is Nothing Then Continue For
            Dim found = FindByAutomationId(dep, id)
            If found IsNot Nothing Then Return found
        Next
        Return Nothing
    End Function

    ' Keeps T2 synced with the shared consent queue and visible only while a request is open.
    Friend Sub UpdateT2()
        Dim pending = ExternalControlConsent.Pending()
        _consentPanel.Update(pending, DateTimeOffset.Now)
        ' T2 is hidden in the personal mode; a question to a device outside the circle still has its prompt.
        _consentPanel.Panel.Visibility = If(pending.Count > 0 AndAlso Not ExchangeCommands.IsPersonalNow(), Visibility.Visible, Visibility.Collapsed)
    End Sub

    Private Sub OnLiveTick()
        UpdateT2()
        _targetView.RefreshIfChanged()
        _tickCount += 1
        If _tickCount >= 10 Then
            _tickCount = 0
            RefreshDevicesSoon()
        End If
    End Sub

    Private Async Sub RefreshDevicesSoon()
        If _refreshingDevices OrElse CommanderExchange.Entry() Is Nothing Then Return
        _refreshingDevices = True
        Try
            Dim list = Await CommanderExchange.ReadDevicesAsync()
            If Not list.Unreachable Then _targetView.ApplyDevices(list.Rows)
            _targetView.UpdateT1()
            RefreshControllerSoon()
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is InvalidOperationException OrElse
                                   TypeOf ex Is OperationCanceledException OrElse TypeOf ex Is TimeoutException
        Finally
            _refreshingDevices = False
        End Try
    End Sub

    Private Async Sub RefreshControllerSoon()
        If CommanderExchange.Entry() Is Nothing Then Return
        Await _controllerView.RefreshTargetsAsync()
    End Sub

    ' Restores per-PC placement when still on screen; otherwise defaults to 720x600 centred.
    Private Sub ApplyPlacement()
        Dim w = Math.Max(MinWindowWidth, _store.PcPart.GetNumber(KeyWidth, DefaultWindowWidth))
        Dim h = Math.Max(MinWindowHeight, _store.PcPart.GetNumber(KeyHeight, DefaultWindowHeight))
        Width = w
        Height = h
        Dim hasLeft = Not Double.IsNaN(_store.PcPart.GetNumber(KeyLeft, Double.NaN))
        Dim hasTop = Not Double.IsNaN(_store.PcPart.GetNumber(KeyTop, Double.NaN))
        If hasLeft AndAlso hasTop Then
            Dim leftVal = _store.PcPart.GetNumber(KeyLeft, 0)
            Dim topVal = _store.PcPart.GetNumber(KeyTop, 0)
            If IsOnVirtualScreen(leftVal, topVal, w, h) Then
                WindowStartupLocation = WindowStartupLocation.Manual
                Left = leftVal
                Top = topVal
            Else
                WindowStartupLocation = If(Owner IsNot Nothing, WindowStartupLocation.CenterOwner, WindowStartupLocation.CenterScreen)
            End If
        Else
            WindowStartupLocation = If(Owner IsNot Nothing, WindowStartupLocation.CenterOwner, WindowStartupLocation.CenterScreen)
        End If
        If _store.PcPart.GetNumber(KeyMaximized, 0) = 1 Then
            WindowState = WindowState.Maximized
        End If
    End Sub

    Private Shared Function IsOnVirtualScreen(leftVal As Double, topVal As Double, w As Double, h As Double) As Boolean
        Dim vLeft = SystemParameters.VirtualScreenLeft
        Dim vTop = SystemParameters.VirtualScreenTop
        Dim vRight = vLeft + SystemParameters.VirtualScreenWidth
        Dim vBottom = vTop + SystemParameters.VirtualScreenHeight
        Return leftVal + w >= vLeft + 80 AndAlso leftVal <= vRight - 80 AndAlso
               topVal + h >= vTop + 80 AndAlso topVal <= vBottom - 80
    End Function

    ' Saves window placement and last view to SettingsStore.PcPart (never exchanged).
    Friend Sub SavePlacement()
        Dim bounds = If(WindowState = WindowState.Normal, New Rect(Left, Top, Width, Height), RestoreBounds)
        If bounds.Width >= MinWindowWidth AndAlso bounds.Height >= MinWindowHeight Then
            ' A window that was never shown has no position yet (NaN), which the JSON store refuses.
            If Double.IsFinite(bounds.Left) AndAlso Double.IsFinite(bounds.Top) Then
                _store.PcPart.SetNumber(KeyLeft, bounds.Left)
                _store.PcPart.SetNumber(KeyTop, bounds.Top)
            End If
            _store.PcPart.SetNumber(KeyWidth, bounds.Width)
            _store.PcPart.SetNumber(KeyHeight, bounds.Height)
        End If
        _store.PcPart.SetNumber(KeyMaximized, If(WindowState = WindowState.Maximized, 1, 0))
        _store.PcPart.SetString(KeyLastView, _currentView)
        Try
            _store.PcPart.Save()
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
        End Try
    End Sub

End Class
