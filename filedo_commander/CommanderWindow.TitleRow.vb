Option Strict On
Option Explicit On
Option Infer On

Imports System.Runtime.InteropServices
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives
Imports System.Windows.Interop

' The menu row is the window's title row (FILEDO-1082): Windows' own caption takes no line of the screen.
' The window keeps its ordinary style - shadow, snapping, sizing edges, system menu, taskbar title - and
' only the caption strip is claimed as client area (WM_NCCALCSIZE). An empty place of the row answers as
' the caption, so it drags, a double click maximizes and a right click opens the system menu; the buttons
' at the right edge are Commander's own. The maximize button answers HTMAXBUTTON, which is how Windows 11
' knows where to offer its snap layouts.
Partial Public Class CommanderWindow

    Friend Const OnTopSetting As String = "window.onTop"
    ' Kept free beside the menu, so that a narrow window can still be dragged.
    Friend Const TitleGrip As Double = 48
    Private Const WindowButtonWidth As Double = 36
    Private Const TitleRowHeight As Double = 24

    Friend Enum TitlePart
        None
        Control
        Maximize
        Caption
    End Enum

    Friend Property TitleRow As DockPanel
    Friend Property TitleReadouts As TextBlock
    Friend Property WindowButtons As StackPanel
    Friend Property OnTopButton As ToggleButton
    Friend Property FullScreenButton As Button
    Friend Property MinimizeButton As Button
    Friend Property MaximizeButton As Button
    Friend Property CloseButton As Button
    Private _maximizeHover As Boolean
    Private _maximizePressed As Boolean

    ' The buttons at the right edge of the menu row, in the order they stand.
    Private Sub BuildWindowButtons()
        OnTopButton = New ToggleButton()
        FullScreenButton = New Button()
        MinimizeButton = New Button()
        MaximizeButton = New Button()
        CloseButton = New Button()
        AddHandler OnTopButton.Click, Sub() ToggleOnTop()
        AddHandler FullScreenButton.Click, Sub() ToggleFullScreen()
        AddHandler MinimizeButton.Click, Sub() WindowState = WindowState.Minimized
        AddHandler MaximizeButton.Click, Sub() ToggleMaximized()
        AddHandler CloseButton.Click, Sub() Close()
        AddHandler CloseButton.MouseEnter, Sub() StyleWindowButtons()
        AddHandler CloseButton.MouseLeave, Sub() StyleWindowButtons()
        WindowButtons = New StackPanel() With {.Orientation = Orientation.Horizontal}
        For Each b In New ButtonBase() {OnTopButton, FullScreenButton, MinimizeButton, MaximizeButton, CloseButton}
            b.Width = WindowButtonWidth
            b.MinHeight = TitleRowHeight
            b.Focusable = False
            b.HorizontalContentAlignment = HorizontalAlignment.Center
            b.VerticalContentAlignment = VerticalAlignment.Center
            WindowButtons.Children.Add(b)
        Next
        AddHandler StateChanged, Sub() StyleWindowButtons()
    End Sub

    ' Optional system readouts in the title row (FILEDO-1530); non-hit-testable so drag and snap stay intact.
    Private Sub BuildTitleReadouts()
        TitleReadouts = New TextBlock() With {
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(8, 0, 8, 0),
            .TextTrimming = TextTrimming.CharacterEllipsis,
            .Visibility = Visibility.Collapsed,
            .Focusable = False,
            .IsHitTestVisible = False
        }
        AutomationProperties.SetName(TitleReadouts, CommanderText.T("readout.bar.name", LanguageCode))
        AddHandler TitleReadouts.SizeChanged, Sub(s, e)
                                                  If e.WidthChanged Then FitMenuBar()
                                              End Sub
    End Sub

    ' Colours, pictures and names; repeated when the scheme, the keys or the window's state change.
    Friend Sub StyleWindowButtons()
        If WindowButtons Is Nothing Then Return
        Dim ink = If(_look IsNot Nothing, _look.Brush("header.text"), Role("TextPrimary"))
        Dim large = _fullScreen OrElse WindowState = WindowState.Maximized
        OnTopButton.Template = FlatButtons.Template
        OnTopButton.IsChecked = Topmost
        DressWindowButton(OnTopButton, If(Topmost, "view.always-on-top", "view.always-on-top--off"), ink, "act.app.onTop", "app.onTop")
        DressWindowButton(FullScreenButton, If(_fullScreen, "media.exit-fullscreen", "media.fullscreen"), ink,
                          If(_fullScreen, "win.exitFullScreen", "act.app.fullScreen"), "app.fullScreen")
        DressWindowButton(MinimizeButton, "nav.minimize", ink, "win.minimize", "app.minimize")
        DressWindowButton(MaximizeButton, If(large, "nav.restore", "nav.maximize"), ink, If(large, "win.restore", "win.maximize"), "")
        ' The system's own red under the pointer; high contrast keeps the frame of the template.
        Dim warn = CloseButton.IsMouseOver AndAlso Not InHighContrast
        DressWindowButton(CloseButton, "nav.close", If(warn, Brushes.White, ink), "win.close", "")
        If warn Then CloseButton.Background = ThemePalette.FrozenBrush(Color.FromRgb(&HC4, &H2B, &H1C))
        ' The pointer over the maximize button belongs to Windows, so its hover is drawn here.
        If _maximizeHover Then MaximizeButton.Background = VeilOf(ink)
    End Sub

    Private Sub DressWindowButton(b As ButtonBase, glyph As String, ink As Brush, textKey As String, action As String)
        b.Background = Brushes.Transparent
        b.Foreground = ink
        If InHighContrast Then
            b.ClearValue(Control.BorderThicknessProperty)
        Else
            b.BorderThickness = New Thickness(0)
        End If
        b.Content = New Shapes.Path() With {
            .Data = BarGlyphs.Find(_store, glyph), .Fill = ink, .Stretch = Stretch.None,
            .Width = 24, .Height = 24, .LayoutTransform = New ScaleTransform(16 / 24, 16 / 24)}
        Dim name = CommanderText.T(textKey, LanguageCode)
        b.ToolTip = WithKey(name, If(action = "", "", Bindings.KeyText(action)))
        AutomationProperties.SetName(b, name)
    End Sub

    Private Function VeilOf(ink As Brush) As Brush
        Dim solid = TryCast(ink, SolidColorBrush)
        If solid Is Nothing Then Return Brushes.Transparent
        Dim share = If(_maximizePressed, FlatButtons.PressedVeil, FlatButtons.HoverVeil)
        Return ThemePalette.FrozenBrush(Color.FromArgb(CByte(255 * share), solid.Color.R, solid.Color.G, solid.Color.B))
    End Function

    Friend Sub ToggleMaximized()
        If _fullScreen Then
            ToggleFullScreen()
        Else
            WindowState = If(WindowState = WindowState.Maximized, WindowState.Normal, WindowState.Maximized)
        End If
    End Sub

    Friend Sub ToggleOnTop()
        Topmost = Not Topmost
        StyleWindowButtons()
        _store.PcPart.SetFlag(OnTopSetting, Topmost)
        Try
            _store.PcPart.Save()
        Catch
            ' A settings folder that cannot be written loses the choice at the next start, never the click.
        End Try
    End Sub

    ' What stands at a place of the window's content.
    Friend Function TitlePartAt(place As Point) As TitlePart
        If TitleRow Is Nothing OrElse Not TitleRow.IsVisible Then Return TitlePart.None
        Dim p = DirectCast(Content, UIElement).TranslatePoint(place, TitleRow)
        If p.X < 0 OrElse p.Y < 0 OrElse p.X >= TitleRow.ActualWidth OrElse p.Y >= TitleRow.ActualHeight Then Return TitlePart.None
        Return PartOf(TryCast(TitleRow.InputHitTest(p), DependencyObject))
    End Function

    ' What an element of the title row is for Windows; an empty place of the row or of the menu is the caption.
    Friend Function PartOf(hit As DependencyObject) As TitlePart
        While hit IsNot Nothing AndAlso hit IsNot TitleRow
            If hit Is MaximizeButton Then Return TitlePart.Maximize
            If TypeOf hit Is ButtonBase OrElse TypeOf hit Is MenuItem Then Return TitlePart.Control
            ' The letters of a caption are no part of the visual tree; asking it about them throws.
            hit = If(If(TypeOf hit Is Visual, VisualTreeHelper.GetParent(hit), Nothing), LogicalTreeHelper.GetParent(hit))
        End While
        Return If(_fullScreen, TitlePart.None, TitlePart.Caption)
    End Function

    ' ---- Windows' side ------------------------------------------------------------------------------

    Private Const WmNcCalcSize As Integer = &H83
    Private Const WmNcHitTest As Integer = &H84
    Private Const WmNcMouseMove As Integer = &HA0
    Private Const WmNcLButtonDown As Integer = &HA1
    Private Const WmNcLButtonUp As Integer = &HA2
    Private Const WmNcLButtonDblClk As Integer = &HA3
    Private Const WmNcRButtonUp As Integer = &HA5
    Private Const WmNcMouseLeave As Integer = &H2A2
    Private Const HtClient As Integer = 1
    Private Const HtCaption As Integer = 2
    Private Const HtMaxButton As Integer = 9
    Private Const HtTop As Integer = 12
    Private Const GwlStyle As Integer = -16
    Private Const WsCaption As Integer = &HC00000
    Private Const SmCySizeFrame As Integer = 33
    Private Const SmCxPaddedBorder As Integer = 92
    Private Const AbmGetAutoHideBarEx As Integer = 11

    ' Called once the window has its handle: from here on the caption strip belongs to the menu row.
    Private Sub TakeTitleRow()
        Dim handle = New WindowInteropHelper(Me).Handle
        HwndSource.FromHwnd(handle)?.AddHook(AddressOf TitleRowHook)
        ' NOSIZE, NOMOVE, NOZORDER, NOACTIVATE, FRAMECHANGED.
        SetWindowPos(handle, IntPtr.Zero, 0, 0, 0, 0, &H1 Or &H2 Or &H4 Or &H10 Or &H20)
    End Sub

    Private Function TitleRowHook(hwnd As IntPtr, msg As Integer, wParam As IntPtr, lParam As IntPtr, ByRef handled As Boolean) As IntPtr
        Select Case msg
            Case WmNcCalcSize
                ' Full screen has no caption (WindowStyle.None) and stays Windows' own business.
                If wParam = IntPtr.Zero OrElse (GetWindowLong(hwnd, GwlStyle) And WsCaption) <> WsCaption Then Return IntPtr.Zero
                Dim top = Marshal.ReadInt32(lParam, 4)
                Dim result = DefWindowProc(hwnd, msg, wParam, lParam)
                handled = True
                If result <> IntPtr.Zero Then Return result
                ' A maximized window hangs over the screen by its sizing frame.
                If IsZoomed(hwnd) Then
                    top += FrameHeight(hwnd)
                    LeaveAutoHideBar(hwnd, lParam, top)
                End If
                Marshal.WriteInt32(lParam, 4, top)
            Case WmNcHitTest
                Dim answer = DefWindowProc(hwnd, msg, wParam, lParam)
                handled = True
                If answer.ToInt64() <> HtClient Then Return answer
                Return New IntPtr(HitCode(hwnd, ScreenPoint(lParam)))
            Case WmNcMouseMove
                HoverMaximize(hwnd, wParam.ToInt64() = HtMaxButton)
            Case WmNcMouseLeave
                HoverMaximize(hwnd, False)
            Case WmNcLButtonDown, WmNcLButtonDblClk
                ' Windows would draw its old button here.
                If wParam.ToInt64() <> HtMaxButton Then Exit Select
                handled = True
                _maximizePressed = True
                StyleWindowButtons()
            Case WmNcLButtonUp
                If wParam.ToInt64() <> HtMaxButton Then Exit Select
                handled = True
                Dim pressed = _maximizePressed
                _maximizePressed = False
                If pressed Then ToggleMaximized()
                StyleWindowButtons()
            Case WmNcRButtonUp
                If wParam.ToInt64() <> HtCaption Then Exit Select
                handled = True
                ShowWindowMenu(hwnd, ScreenPoint(lParam))
        End Select
        Return IntPtr.Zero
    End Function

    ' Windows keeps the entries of its menu in step only for a caption it draws, so their state is set here.
    Private Sub ShowWindowMenu(hwnd As IntPtr, screen As Point)
        Dim menu = GetSystemMenu(hwnd, False)
        Dim normal = WindowState = WindowState.Normal
        For Each entry In {(Id:=&HF120, Allowed:=Not normal), (Id:=&HF010, Allowed:=normal), (Id:=&HF000, Allowed:=normal), (Id:=&HF030, Allowed:=normal)}
            EnableMenuItem(menu, entry.Id, If(entry.Allowed, 0, 1))
        Next
        Dim scale = VisualTreeHelper.GetDpi(Me)
        SystemCommands.ShowSystemMenu(Me, New Point(screen.X / scale.DpiScaleX, screen.Y / scale.DpiScaleY))
    End Sub

    Private Function HitCode(hwnd As IntPtr, screen As Point) As Integer
        Dim root = TryCast(Content, UIElement)
        If root Is Nothing OrElse PresentationSource.FromVisual(root) Is Nothing Then Return HtClient
        Dim part = TitlePartAt(root.PointFromScreen(screen))
        ' The upper sizing edge lies inside the row now; over a button or a menu it is only a thin line.
        Dim box As NativeBox
        If WindowState = WindowState.Normal AndAlso GetWindowRect(hwnd, box) Then
            Dim edge = FrameHeight(hwnd)
            If part = TitlePart.Control OrElse part = TitlePart.Maximize Then edge \= 3
            If screen.Y < box.Top + edge Then Return HtTop
        End If
        Select Case part
            Case TitlePart.Maximize : Return HtMaxButton
            Case TitlePart.Caption : Return HtCaption
            Case Else : Return HtClient
        End Select
    End Function

    Private Sub HoverMaximize(hwnd As IntPtr, hover As Boolean)
        If hover = _maximizeHover Then Return
        _maximizeHover = hover
        If hover Then
            ' TME_LEAVE, TME_NONCLIENT: without it nothing tells that the pointer went away.
            Dim ask As New TrackMouse With {.Size = Marshal.SizeOf(Of TrackMouse)(), .Flags = &H12, .Window = hwnd}
            TrackMouseEvent(ask)
        Else
            _maximizePressed = False
        End If
        StyleWindowButtons()
    End Sub

    Private Shared Function ScreenPoint(lParam As IntPtr) As Point
        Dim packed = lParam.ToInt64()
        Dim x = CInt(packed And &HFFFF)
        Dim y = CInt((packed >> 16) And &HFFFF)
        ' A monitor to the left of or above the main one has negative places.
        Return New Point(If(x > 32767, x - 65536, x), If(y > 32767, y - 65536, y))
    End Function

    Private Shared Function FrameHeight(hwnd As IntPtr) As Integer
        Dim dpi = GetDpiForWindow(hwnd)
        Return GetSystemMetricsForDpi(SmCySizeFrame, dpi) + GetSystemMetricsForDpi(SmCxPaddedBorder, dpi)
    End Function

    ' A taskbar that hides itself comes back only when a line of its edge is left free.
    Private Shared Sub LeaveAutoHideBar(hwnd As IntPtr, lParam As IntPtr, ByRef top As Integer)
        Dim info As New MonitorFacts With {.Size = Marshal.SizeOf(Of MonitorFacts)()}
        If Not GetMonitorInfo(MonitorFromWindow(hwnd, 2), info) Then Return
        For edge = 0 To 3
            Dim ask As New BarFacts With {.Size = Marshal.SizeOf(Of BarFacts)(), .Edge = edge, .Box = info.Monitor}
            If SHAppBarMessage(AbmGetAutoHideBarEx, ask) = IntPtr.Zero Then Continue For
            Select Case edge
                Case 0 : Marshal.WriteInt32(lParam, 0, Marshal.ReadInt32(lParam, 0) + 2)
                Case 1 : top += 2
                Case 2 : Marshal.WriteInt32(lParam, 8, Marshal.ReadInt32(lParam, 8) - 2)
                Case 3 : Marshal.WriteInt32(lParam, 12, Marshal.ReadInt32(lParam, 12) - 2)
            End Select
        Next
    End Sub

    <StructLayout(LayoutKind.Sequential)>
    Private Structure NativeBox
        Public Left As Integer
        Public Top As Integer
        Public Right As Integer
        Public Bottom As Integer
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure MonitorFacts
        Public Size As Integer
        Public Monitor As NativeBox
        Public Work As NativeBox
        Public Flags As Integer
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure BarFacts
        Public Size As Integer
        Public Window As IntPtr
        Public Callback As Integer
        Public Edge As Integer
        Public Box As NativeBox
        Public Param As IntPtr
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure TrackMouse
        Public Size As Integer
        Public Flags As Integer
        Public Window As IntPtr
        Public HoverTime As Integer
    End Structure

    <DllImport("user32.dll", EntryPoint:="DefWindowProcW")>
    Private Shared Function DefWindowProc(hwnd As IntPtr, msg As Integer, wParam As IntPtr, lParam As IntPtr) As IntPtr
    End Function

    <DllImport("user32.dll", EntryPoint:="GetWindowLongW")>
    Private Shared Function GetWindowLong(hwnd As IntPtr, index As Integer) As Integer
    End Function

    <DllImport("user32.dll")>
    Private Shared Function SetWindowPos(hwnd As IntPtr, after As IntPtr, x As Integer, y As Integer, w As Integer, h As Integer, flags As Integer) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Shared Function GetWindowRect(hwnd As IntPtr, ByRef box As NativeBox) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Shared Function GetSystemMenu(hwnd As IntPtr, revert As Boolean) As IntPtr
    End Function

    <DllImport("user32.dll")>
    Private Shared Function EnableMenuItem(menu As IntPtr, id As Integer, state As Integer) As Integer
    End Function

    <DllImport("user32.dll")>
    Private Shared Function IsZoomed(hwnd As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Shared Function GetDpiForWindow(hwnd As IntPtr) As Integer
    End Function

    <DllImport("user32.dll")>
    Private Shared Function GetSystemMetricsForDpi(index As Integer, dpi As Integer) As Integer
    End Function

    <DllImport("user32.dll")>
    Private Shared Function MonitorFromWindow(hwnd As IntPtr, flags As Integer) As IntPtr
    End Function

    <DllImport("user32.dll", EntryPoint:="GetMonitorInfoW")>
    Private Shared Function GetMonitorInfo(monitor As IntPtr, ByRef info As MonitorFacts) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Shared Function TrackMouseEvent(ByRef ask As TrackMouse) As Boolean
    End Function

    <DllImport("shell32.dll")>
    Private Shared Function SHAppBarMessage(message As Integer, ByRef data As BarFacts) As IntPtr
    End Function

End Class
