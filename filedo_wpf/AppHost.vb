Option Strict On
Option Explicit On
Option Infer On

Imports System.ComponentModel
Imports System.Diagnostics
Imports System.Runtime.InteropServices
Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Interop
Imports System.Windows.Media
Imports System.Windows.Threading
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' WPF process lifecycle coordinator (ShutdownMode.OnExplicitShutdown): manages main shell + Disk Manager
' windows, minimize-to-tray, exit confirmation while jobs run, Windows session shutdown, HwndSource
' single-instance hand-over listener, and monitor-follow placement (zero WinForms).
Public NotInheritable Class AppHost
    Implements IDisposable

    Public Shared Current As AppHost

    Private ReadOnly _dispatcher As Dispatcher
    Private ReadOnly _kitHost As FileDoKitHost
    Private ReadOnly _jobController As JobSessionController
    Private ReadOnly _dmController As DiskManagerController
    Private ReadOnly _catalog As KitCatalog
    Private ReadOnly _hiddenWindows As New HashSet(Of Window)()
    Private ReadOnly _lastNormalState As New Dictionary(Of Window, WindowState)()
    Private ReadOnly _tray As TrayIcon
    Private ReadOnly _listener As HostListener

    Private _shellWindow As KitWindow
    Private _managerWindow As KitWindow
    Private _managerShown As Boolean
    Private _trayHeld As Boolean
    Private _exiting As Boolean
    Private _commandExiting As Boolean
    Private _endingSession As Boolean
    Private _leftoverOfferPending As Boolean
    Private _suppressAppShutdown As Boolean
    Private _disposed As Boolean

    Public Sub New(kitHost As FileDoKitHost,
                   jobController As JobSessionController,
                   dmController As DiskManagerController,
                   catalog As KitCatalog,
                   Optional openShell As Boolean = True,
                   Optional openManager As Boolean = False,
                   Optional hiddenStart As Boolean = False,
                   Optional initialPage As String = Nothing,
                   Optional offerLeftoverCleanup As Boolean = False,
                   Optional enableTrayNativeIcon As Boolean = True,
                   Optional startListener As Boolean = True,
                   Optional suppressAppShutdown As Boolean = False)
        Current = Me
        _dispatcher = Dispatcher.CurrentDispatcher
        _kitHost = kitHost
        _jobController = jobController
        _dmController = dmController
        _catalog = catalog
        _trayHeld = hiddenStart
        _leftoverOfferPending = offerLeftoverCleanup
        _suppressAppShutdown = suppressAppShutdown

        _tray = New TrayIcon(Me, enableTrayNativeIcon)
        _tray.UpdateState()

        If startListener Then
            Try
                _listener = New HostListener(Me, _dispatcher)
            Catch ex As Exception
                ShellLog.Write("listen for a second start", ex)
            End Try
        End If

        If Application.Current IsNot Nothing Then
            AddHandler Application.Current.SessionEnding, AddressOf OnApplicationSessionEnding
        End If

        If openShell Then
            ShowShell(initialPage)
        End If
        If openManager OrElse hiddenStart Then
            ShowManager(Not hiddenStart)
        End If
    End Sub

    Public ReadOnly Property TrayHeld As Boolean
        Get
            Return _trayHeld
        End Get
    End Property

    Public ReadOnly Property Tray As TrayIcon
        Get
            Return _tray
        End Get
    End Property

    Public ReadOnly Property JobController As JobSessionController
        Get
            Return _jobController
        End Get
    End Property

    Public ReadOnly Property DmController As DiskManagerController
        Get
            Return _dmController
        End Get
    End Property

    Public ReadOnly Property RunningJobs As Integer
        Get
            Return RunSnapshot.RunningCount(Runs())
        End Get
    End Property

    Public ReadOnly Property ShellOpen As Boolean
        Get
            Return _shellWindow IsNot Nothing AndAlso IsWindowAlive(_shellWindow)
        End Get
    End Property

    Public ReadOnly Property ManagerOpen As Boolean
        Get
            Return _managerWindow IsNot Nothing AndAlso IsWindowAlive(_managerWindow) AndAlso _managerShown
        End Get
    End Property

    Public ReadOnly Property IsClosing As Boolean
        Get
            Return _exiting OrElse (_shellWindow IsNot Nothing AndAlso _jobController.ClosePending)
        End Get
    End Property

    Public ReadOnly Property IsEndingSession As Boolean
        Get
            Return _endingSession
        End Get
    End Property

    Public ReadOnly Property IsCommandExiting As Boolean
        Get
            Return _commandExiting
        End Get
    End Property

    Public ReadOnly Property MountedDisks As Integer
        Get
            Return If(_dmController Is Nothing, 0, _dmController.MountedCount)
        End Get
    End Property

    Friend Function Runs() As List(Of RunInfo)
        Dim list As New List(Of RunInfo)()
        If ShellOpen Then list.AddRange(_jobController.Runs())
        If _managerWindow IsNot Nothing AndAlso IsWindowAlive(_managerWindow) Then
            list.AddRange(_dmController.Runs())
        ElseIf _dmController IsNot Nothing AndAlso _dmController.IsBusy Then
            list.AddRange(_dmController.Runs())
        End If
        Return list
    End Function

    Public Function RunsLeft(whereOption As String) As Integer
        Return Runs().Where(Function(r) RunSnapshot.Includes(whereOption, r.Place)).Count()
    End Function

    Public Function StopRuns(whereOption As String, ByRef cleared As Integer) As Integer
        Dim asked = 0
        cleared = 0
        If ShellOpen AndAlso RunSnapshot.Includes(whereOption, RunSnapshot.WhereShell) Then
            asked += _jobController.StopRuns()
        End If
        If _dmController IsNot Nothing AndAlso RunSnapshot.Includes(whereOption, RunSnapshot.WhereManager) Then
            asked += _dmController.StopForCommand(cleared)
        End If
        Return asked
    End Function

    Public Sub MinimizeWindow(window As Window)
        If window Is Nothing Then Return
        _hiddenWindows.Add(window)
        _trayHeld = True
        _tray.UpdateState()
        window.Hide()
        _dmController?.RequestRead()
    End Sub

    Public Sub Restored(window As Window)
        If window IsNot Nothing Then _hiddenWindows.Remove(window)
        _hiddenWindows.RemoveWhere(Function(w) Not IsWindowAlive(w))
        _trayHeld = (_hiddenWindows.Count > 0)
        _tray?.UpdateState()
    End Sub

    Public Sub ShowShell(Optional pageId As String = Nothing, Optional followFrom As Window = Nothing,
                         Optional followPointerIfNoSource As Boolean = False)
        Dim created = False
        If _shellWindow Is Nothing OrElse Not IsWindowAlive(_shellWindow) Then
            Dim spec = _catalog.Find("filedo.shell")
            _shellWindow = KitApp.OpenWindow(spec, IntPtr.Zero, pageId, Nothing)
            AttachShellWindow(_shellWindow)
            created = True
        Else
            BringBackWindow(_shellWindow)
            If Not String.IsNullOrEmpty(pageId) Then _shellWindow.Navigate(pageId, Nothing)
        End If
        _jobController.CancelPendingClose()
        _jobController.ActiveShellWindow = _shellWindow
        If followFrom IsNot Nothing OrElse followPointerIfNoSource Then
            MoveWindowToUserMonitor(_shellWindow, followFrom)
        End If
        If created AndAlso _leftoverOfferPending Then
            _leftoverOfferPending = False
            Dim w = _shellWindow
            _dispatcher.BeginInvoke(DispatcherPriority.Loaded, Sub() OfferLeftoverCleanup(w))
        End If
    End Sub

    Public Sub ShowSettings(Optional fromWindow As Window = Nothing)
        ShowShell("rail_job_settings", fromWindow, followPointerIfNoSource:=True)
    End Sub

    Public Sub OpenDiskManagerFromWindow(fromWindow As Window)
        ShowManager(True, fromWindow, followPointerIfNoSource:=(fromWindow Is Nothing))
    End Sub

    Public Sub OpenDiskManagerFrom(ownerHandle As IntPtr)
        Dim src As Window = Nothing
        If ownerHandle <> IntPtr.Zero AndAlso Application.Current IsNot Nothing Then
            For Each w As Window In Application.Current.Windows
                If New WindowInteropHelper(w).Handle = ownerHandle Then
                    src = w
                    Exit For
                End If
            Next
        End If
        ShowManager(True, src, followPointerIfNoSource:=(src Is Nothing))
    End Sub

    Public Sub ShowManager(Optional showWindow As Boolean = True, Optional followFrom As Window = Nothing,
                           Optional followPointerIfNoSource As Boolean = False)
        If showWindow Then _managerShown = True
        If _managerWindow Is Nothing OrElse Not IsWindowAlive(_managerWindow) Then
            _managerShown = showWindow
            If showWindow Then
                Dim spec = _catalog.Find("filedo.disk-manager")
                _managerWindow = KitApp.OpenWindow(spec, IntPtr.Zero, Nothing, Nothing)
                AttachManagerWindow(_managerWindow)
                Restored(_managerWindow)
            Else
                _dmController?.RequestRead()
            End If
        ElseIf showWindow Then
            _dmController?.CancelPendingClose()
            BringBackWindow(_managerWindow)
        End If
        If showWindow AndAlso _managerWindow IsNot Nothing AndAlso (followFrom IsNot Nothing OrElse followPointerIfNoSource) Then
            MoveWindowToUserMonitor(_managerWindow, followFrom)
        End If
    End Sub

    Public Sub OpenHelpIndex()
        _kitHost.OpenHelpIndex()
    End Sub

    Public Sub UnmountAll()
        If _dmController Is Nothing Then Return
        ShowManager(True)
        Dim owner = If(_managerWindow?.Session IsNot Nothing, _managerWindow.Session.OwnerHandle, IntPtr.Zero)
        _dmController.UnmountAllFromTray(owner)
    End Sub

    Public Sub StopJobs()
        _jobController?.StopRuns()
        _dmController?.StopStoppable()
    End Sub

    Public Sub RefreshTraySnapshot()
        _dmController?.RequestRead()
    End Sub

    Public Sub NotifyFinished()
        _tray?.Finished()
    End Sub

    Public Sub EndingSession()
        _endingSession = True
        _trayHeld = False
        _exiting = True
    End Sub

    Public Sub RequestExit(Optional fromCommand As Boolean = False)
        _exiting = True
        _commandExiting = fromCommand
        If _shellWindow IsNot Nothing AndAlso IsWindowAlive(_shellWindow) Then
            If _jobController.AnyRunActive() Then BringBackWindow(_shellWindow)
            _shellWindow.Close()
            If _shellWindow IsNot Nothing AndAlso IsWindowAlive(_shellWindow) AndAlso Not _jobController.ClosePending Then
                _exiting = False
                _commandExiting = False
                Return
            End If
        End If
        If _managerWindow IsNot Nothing AndAlso IsWindowAlive(_managerWindow) Then
            If _dmController.IsBusy Then BringBackWindow(_managerWindow)
            _managerWindow.Close()
            If _managerWindow IsNot Nothing AndAlso IsWindowAlive(_managerWindow) AndAlso Not _dmController.ClosePending Then
                _exiting = False
                _commandExiting = False
                Return
            End If
        End If
        ExitIfIdle()
    End Sub

    Private Sub AttachShellWindow(w As KitWindow)
        If w Is Nothing Then Return
        Try
            Dim ico = AppIcons.LoadShellWindowIcon()
            If ico IsNot Nothing Then w.Icon = ico
        Catch ex As Exception
            ShellLog.Write("apply shell window icon", ex)
        End Try
        _lastNormalState(w) = If(w.WindowState = WindowState.Minimized, WindowState.Normal, w.WindowState)
        AddHandler w.StateChanged,
            Sub(s, e)
                If w.WindowState <> WindowState.Minimized Then
                    _lastNormalState(w) = w.WindowState
                ElseIf w.IsVisible AndAlso ShellSettings.MinimizeToTray() Then
                    MinimizeWindow(w)
                End If
            End Sub
        AddHandler w.Closed,
            Sub(s, e)
                If _shellWindow Is w Then _shellWindow = Nothing
                If _jobController.ActiveShellWindow Is w Then _jobController.ActiveShellWindow = Nothing
                _hiddenWindows.Remove(w)
                _lastNormalState.Remove(w)
                ExitIfIdle()
            End Sub
    End Sub

    Private Sub AttachManagerWindow(w As KitWindow)
        If w Is Nothing Then Return
        Try
            Dim ico = AppIcons.LoadDiskManagerWindowIcon()
            If ico IsNot Nothing Then w.Icon = ico
        Catch ex As Exception
            ShellLog.Write("apply disk manager window icon", ex)
        End Try
        ' The session from the start: the poll, the state-folder watcher and the status line run on it, and until a
        ' command was chosen the window had none of them ("Reading the state of the disks.." stayed for good).
        Try
            _dmController.AttachSession(w.Session)
        Catch ex As Exception
            ShellLog.Write("watch the disk list", ex)
        End Try
        _lastNormalState(w) = If(w.WindowState = WindowState.Minimized, WindowState.Normal, w.WindowState)
        AddHandler w.StateChanged,
            Sub(s, e)
                If w.WindowState <> WindowState.Minimized Then
                    _lastNormalState(w) = w.WindowState
                ElseIf w.IsVisible AndAlso ShellSettings.MinimizeToTray() Then
                    MinimizeWindow(w)
                End If
            End Sub
        AddHandler w.Closed,
            Sub(s, e)
                If _managerWindow Is w Then
                    _managerWindow = Nothing
                    _managerShown = False
                End If
                _hiddenWindows.Remove(w)
                _lastNormalState.Remove(w)
                ExitIfIdle()
            End Sub
    End Sub

    Private Sub BringBackWindow(w As KitWindow)
        If w Is Nothing OrElse Not IsWindowAlive(w) Then Return
        If Not w.IsVisible Then w.Show()
        If w.WindowState = WindowState.Minimized Then
            Dim targetState = WindowState.Normal
            _lastNormalState.TryGetValue(w, targetState)
            If targetState = WindowState.Minimized Then targetState = WindowState.Normal
            w.WindowState = targetState
        End If
        w.Activate()
        Restored(w)
    End Sub

    Private Sub ExitIfIdle()
        Dim shellGone = _shellWindow Is Nothing OrElse Not IsWindowAlive(_shellWindow)
        Dim managerGone = _managerWindow Is Nothing OrElse Not IsWindowAlive(_managerWindow) OrElse (Not _managerShown AndAlso Not _dmController.IsBusy)
        If shellGone AndAlso managerGone AndAlso (Not _trayHeld OrElse _exiting) Then
            Dispose()
            If Current Is Me Then Current = Nothing
            If Not _suppressAppShutdown Then
                Application.Current?.Shutdown()
            End If
        End If
    End Sub

    Private Sub OnApplicationSessionEnding(sender As Object, e As SessionEndingCancelEventArgs)
        EndingSession()
    End Sub

    Private Async Sub OfferLeftoverCleanup(shellWin As KitWindow)
        Dim found As Boolean
        Try
            found = Await Task.Run(AddressOf TargetPath.HasOperationsFiles)
        Catch ex As Exception
            ShellLog.Write("look for leftover test files", ex)
            Return
        End Try
        If Not found OrElse _disposed OrElse shellWin Is Nothing OrElse Not IsWindowAlive(shellWin) OrElse
           Not shellWin.IsVisible OrElse _jobController.AnyRunActive() Then Return
        Dim dict = Localization.ForShell()
        Dim owner = If(shellWin.Session IsNot Nothing, shellWin.Session.OwnerHandle, IntPtr.Zero)
        Dim pick = WpfShellDialogs.Ask(owner, DestructiveDialogs.LeftoverTestFiles(dict, TargetPath.OperationsFolder()))
        ShellLog.Info("leftover test files: " & If(pick = 0, "opened Clean", "kept"))
        If pick = 0 Then
            _jobController.RequestCleanOn(TargetPath.SystemDriveToken(), shellWin.Session)
        End If
    End Sub

    Private Shared Function IsWindowAlive(w As Window) As Boolean
        If w Is Nothing Then Return False
        Return PresentationSource.FromVisual(w) IsNot Nothing OrElse w.IsLoaded OrElse w.IsVisible
    End Function

    Public Shared Sub ShellRunFinished()
        If Current Is Nothing Then Return
        Current.NotifyFinished()
        Current._dmController?.RequestRead()
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        If _disposed Then Return
        _disposed = True
        If Application.Current IsNot Nothing Then
            RemoveHandler Application.Current.SessionEnding, AddressOf OnApplicationSessionEnding
        End If
        _tray.Dispose()
        _listener?.Dispose()
        If Current Is Me Then Current = Nothing
    End Sub

    ' ---- Monitor-follow placement (pure Win32 + WPF DPI, zero WinForms) -----

    <StructLayout(LayoutKind.Sequential)>
    Private Structure POINTAPI
        Public X As Integer
        Public Y As Integer
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure RECTAPI
        Public Left As Integer
        Public Top As Integer
        Public Right As Integer
        Public Bottom As Integer
    End Structure

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Auto)>
    Private Structure MONITORINFO
        Public cbSize As Integer
        Public rcMonitor As RECTAPI
        Public rcWork As RECTAPI
        Public dwFlags As Integer
    End Structure

    Private Const MONITOR_DEFAULTTONEAREST As UInteger = 2UI

    <DllImport("user32.dll")>
    Private Shared Function GetCursorPos(ByRef lpPoint As POINTAPI) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Shared Function MonitorFromPoint(pt As POINTAPI, dwFlags As UInteger) As IntPtr
    End Function

    <DllImport("user32.dll")>
    Private Shared Function MonitorFromWindow(hwnd As IntPtr, dwFlags As UInteger) As IntPtr
    End Function

    <DllImport("user32.dll", CharSet:=CharSet.Auto)>
    Private Shared Function GetMonitorInfo(hMonitor As IntPtr, ByRef lpmi As MONITORINFO) As Boolean
    End Function

    Private Shared Sub MoveWindowToUserMonitor(target As Window, source As Window)
        If target Is Nothing Then Return
        Try
            Dim targetHwnd = New WindowInteropHelper(target).Handle
            If targetHwnd = IntPtr.Zero Then Return
            Dim hMon As IntPtr = IntPtr.Zero
            If source IsNot Nothing AndAlso source.IsVisible AndAlso source.WindowState <> WindowState.Minimized Then
                Dim srcHwnd = New WindowInteropHelper(source).Handle
                If srcHwnd <> IntPtr.Zero Then hMon = MonitorFromWindow(srcHwnd, MONITOR_DEFAULTTONEAREST)
            End If
            If hMon = IntPtr.Zero Then
                Dim pt As POINTAPI
                If GetCursorPos(pt) Then hMon = MonitorFromPoint(pt, MONITOR_DEFAULTTONEAREST)
            End If
            If hMon = IntPtr.Zero Then Return
            Dim currentMon = MonitorFromWindow(targetHwnd, MONITOR_DEFAULTTONEAREST)
            If currentMon = hMon Then Return

            Dim mi As New MONITORINFO() With {.cbSize = Marshal.SizeOf(Of MONITORINFO)()}
            If Not GetMonitorInfo(hMon, mi) Then Return

            Dim dpi = VisualTreeHelper.GetDpi(target)
            Dim scaleX = If(dpi.DpiScaleX > 0, dpi.DpiScaleX, 1.0)
            Dim scaleY = If(dpi.DpiScaleY > 0, dpi.DpiScaleY, 1.0)
            Dim workLeft = mi.rcWork.Left / scaleX
            Dim workTop = mi.rcWork.Top / scaleY
            Dim workW = (mi.rcWork.Right - mi.rcWork.Left) / scaleX
            Dim workH = (mi.rcWork.Bottom - mi.rcWork.Top) / scaleY
            Dim w = If(target.ActualWidth > 0, target.ActualWidth, target.Width)
            Dim h = If(target.ActualHeight > 0, target.ActualHeight, target.Height)
            target.Left = workLeft + Math.Max(0.0, (workW - w) / 2.0)
            target.Top = workTop + Math.Max(0.0, (workH - h) / 2.0)
        Catch ex As Exception
            ShellLog.Write("move window to user monitor", ex)
        End Try
    End Sub

    ' ---- Single-instance second-start hand-over ----------------------------

    <DllImport("user32.dll", CharSet:=CharSet.Unicode)>
    Private Shared Function RegisterWindowMessage(name As String) As Integer
    End Function

    Private Delegate Function EnumWindowsProc(hwnd As IntPtr, lParam As IntPtr) As Boolean

    <DllImport("user32.dll")>
    Private Shared Function EnumWindows(callback As EnumWindowsProc, lParam As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Shared Function GetWindowThreadProcessId(hwnd As IntPtr, ByRef pid As Integer) As Integer
    End Function

    <DllImport("user32.dll")>
    Private Shared Function AllowSetForegroundWindow(pid As Integer) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Shared Function SendMessageTimeout(hwnd As IntPtr, msg As Integer, wParam As IntPtr, lParam As IntPtr,
                                               flags As Integer, timeoutMs As Integer, ByRef result As IntPtr) As IntPtr
    End Function

    Private Const SMTO_ABORTIFHUNG As Integer = &H2

    Public Shared ReadOnly ShowDisksMessage As Integer = RegisterWindowMessage("FileDO.Shell.ShowDiskManager")
    Public Shared ReadOnly ShowShellMessage As Integer = RegisterWindowMessage("FileDO.Shell.ShowShell")
    Public Const HandOverSendMs As Integer = 2000

    Public Shared Function HandOverDisks() As Boolean
        Return HandOver(ShowDisksMessage)
    End Function

    Public Shared Function HandOverShell() As Boolean
        Return HandOver(ShowShellMessage)
    End Function

    Private Shared Function HandOver(message As Integer) As Boolean
        If message = 0 Then Return False
        Try
            Using self = Process.GetCurrentProcess()
                Dim others = Process.GetProcessesByName(self.ProcessName)
                Try
                    For Each p In others
                        If p.Id = self.Id Then Continue For
                        AllowSetForegroundWindow(p.Id)
                        If AskWindowsOf(p.Id, message) Then Return True
                    Next
                Finally
                    For Each p In others
                        p.Dispose()
                    Next
                End Try
            End Using
        Catch ex As Exception
            ShellLog.Write("hand over to running copy", ex)
        End Try
        Return False
    End Function

    Public Shared Function AskWindow(hwnd As IntPtr, message As Integer, timeoutMs As Integer) As Boolean
        If hwnd = IntPtr.Zero OrElse message = 0 Then Return False
        Dim result As IntPtr = IntPtr.Zero
        Return SendMessageTimeout(hwnd, message, IntPtr.Zero, IntPtr.Zero, SMTO_ABORTIFHUNG, timeoutMs, result) <> IntPtr.Zero AndAlso
               result = New IntPtr(1)
    End Function

    Private Shared Function AskWindowsOf(pid As Integer, message As Integer) As Boolean
        Dim answered = False
        EnumWindows(Function(hwnd, l)
                        Dim owner = 0
                        GetWindowThreadProcessId(hwnd, owner)
                        If owner <> pid Then Return True
                        If AskWindow(hwnd, message, HandOverSendMs) Then
                            answered = True
                            Return False
                        End If
                        Return True
                    End Function, IntPtr.Zero)
        Return answered
    End Function

End Class

' Hidden top-level HwndSource window for receiving FileDO.Shell.ShowShell / ShowDiskManager hand-over signals.
Public NotInheritable Class HostListener
    Implements IDisposable

    Private Const WS_EX_TOOLWINDOW As Integer = &H80

    Private ReadOnly _host As AppHost
    Private ReadOnly _dispatcher As Dispatcher
    Private _source As HwndSource

    Public Sub New(owner As AppHost, dispatcher As Dispatcher)
        _host = owner
        _dispatcher = dispatcher
        Dim params As New HwndSourceParameters("FileDO.HostListener") With {
            .ParentWindow = IntPtr.Zero,
            .WindowStyle = 0,
            .ExtendedWindowStyle = WS_EX_TOOLWINDOW,
            .Width = 0,
            .Height = 0
        }
        _source = New HwndSource(params)
        _source.AddHook(AddressOf WndProc)
    End Sub

    Public ReadOnly Property Handle As IntPtr
        Get
            Return If(_source Is Nothing, IntPtr.Zero, _source.Handle)
        End Get
    End Property

    Private Const WM_DEVICECHANGE As Integer = &H219
    Private Const DBT_DEVNODES_CHANGED As Integer = &H7
    Private Const DBT_DEVICEARRIVAL As Integer = &H8000
    Private Const DBT_DEVICEREMOVECOMPLETE As Integer = &H8004

    Private Function WndProc(hwnd As IntPtr, msg As Integer, wParam As IntPtr, lParam As IntPtr, ByRef handled As Boolean) As IntPtr
        If msg = WM_DEVICECHANGE Then
            Dim code = wParam.ToInt64() And &HFFFFL
            If code = DBT_DEVNODES_CHANGED OrElse code = DBT_DEVICEARRIVAL OrElse code = DBT_DEVICEREMOVECOMPLETE Then
                _dispatcher.BeginInvoke(DispatcherPriority.Background, Sub() _host.DmController?.OnDeviceChanged())
            End If
            Return IntPtr.Zero
        End If
        Dim wantsManager = (msg = AppHost.ShowDisksMessage AndAlso AppHost.ShowDisksMessage <> 0)
        Dim wantsShell = (msg = AppHost.ShowShellMessage AndAlso AppHost.ShowShellMessage <> 0)
        If wantsManager OrElse wantsShell Then
            handled = True
            Dim open As Action = If(wantsManager, Sub() _host.ShowManager(True), Sub() _host.ShowShell())
            _dispatcher.BeginInvoke(DispatcherPriority.Normal, open)
            Return New IntPtr(1)
        End If
        Return IntPtr.Zero
    End Function

    Public Sub Dispose() Implements IDisposable.Dispose
        Dim s = _source
        _source = Nothing
        If s IsNot Nothing Then
            s.RemoveHook(AddressOf WndProc)
            s.Dispose()
        End If
    End Sub

End Class
