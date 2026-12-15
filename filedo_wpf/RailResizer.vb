Option Strict On
Option Explicit On
Option Infer On

Imports System.ComponentModel
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Automation.Peers
Imports System.Windows.Controls
Imports System.Windows.Documents
Imports System.Windows.Input
Imports System.Windows.Media
Imports System.Windows.Threading
Imports Sza.UiKit.Probe
Imports Sza.UiKit.Shell
Imports Sza.UiKit.Theme

' The user sets the width of the shell's section list (the rail) with the mouse or the keyboard.
'
' Sza.UiKit sizes the rail by its widest row, up to a ceiling, and has no handle; its ShellView is internal to
' the kit. So the handle is an adorner on the kit's own rail part (PART_TreePane), and the width goes through
' the kit's own RailWidth property: the kit's later automatic writes are noticed and the user's width is put back
' over them. Nothing in the kit is patched, and the kit's automatic width stays the default and the way back
' (double click or Home on the handle). The choice is kept in design units in ShellSettings, so a change of
' interface size carries it along, and a window too small for it only shows a narrower rail - the choice is
' never overwritten by a resize. Retire this file when the kit owns the handle (the catalog proposal
' PROPOSAL-2026-12-15-resizable-rail-width of SETTINGS-NAVIGATION).
Friend NotInheritable Class RailResizer

    Private Const ViewTypeName As String = "ShellView"
    Private Const PaneName As String = "PART_TreePane"

    ' The page keeps at least this much of the window, in design units (the kit's narrow layout is rail 240 + page 480).
    Friend Const PageMinUnits As Double = 480.0
    ' Under this window width the kit shows its section list as a drawer, and the user's width is not applied.
    Friend Const NarrowUnits As Double = 720.0
    Friend Const HandleUnits As Double = 6.0
    Friend Const StepUnits As Double = 16.0
    Friend Const BigStepUnits As Double = 64.0

    Private ReadOnly _window As KitWindow
    Private ReadOnly _host As FileDoKitHost
    Private _view As FrameworkElement
    Private _railWidth As DependencyProperty
    Private _pane As FrameworkElement
    Private _layer As AdornerLayer
    Private _handle As RailHandle
    Private _units As Integer          ' the user's choice in design units; 0 = the kit's automatic width
    Private _auto As Double             ' the last width the kit itself wrote
    Private _asserting As Boolean
    Private _bound As Boolean
    Private _closed As Boolean

    Private Sub New(window As KitWindow, host As FileDoKitHost)
        _window = window
        _host = host
    End Sub

    ''' <summary>Gives the shell window its rail handle. Safe to call right after the window was opened.</summary>
    Friend Shared Sub Attach(window As KitWindow, host As FileDoKitHost)
        If window Is Nothing OrElse host Is Nothing Then Return
        Dim r As New RailResizer(window, host)
        r.Start()
    End Sub

    ''' <summary>The width kept inside the limits; a window too small for the minimum gets the minimum.</summary>
    Friend Shared Function Clamp(width As Double, minWidth As Double, maxWidth As Double) As Double
        If Double.IsNaN(width) OrElse Double.IsInfinity(width) Then Return minWidth
        Dim hi = Math.Max(minWidth, maxWidth)
        Return Math.Max(minWidth, Math.Min(hi, width))
    End Function

    ''' <summary>The widest rail a window allows: the page keeps its minimum and the rail never takes more than half.</summary>
    Friend Shared Function MaxWidthFor(windowWidth As Double, factor As Double) As Double
        Return Math.Min(windowWidth - PageMinUnits * factor, windowWidth * 0.5)
    End Function

    ''' <summary>The width the rail shows: the user's choice inside the limits, or the kit's own width when there is no
    ''' choice or the window is narrow enough for the drawer. A window not measured yet (width 0) keeps the choice
    ''' above the minimum, and the first size change clamps it.</summary>
    Friend Shared Function EffectiveWidth(units As Integer, autoWidth As Double, windowWidth As Double,
                                          factor As Double, minWidth As Double) As Double
        If units <= 0 Then Return autoWidth
        If windowWidth <= 0.0 Then Return Math.Max(minWidth, units * factor)
        If windowWidth < NarrowUnits * factor Then Return autoWidth
        Return Clamp(units * factor, minWidth, MaxWidthFor(windowWidth, factor))
    End Function

    Private Sub Start()
        _units = ShellSettings.RailWidthUnits()
        AddHandler _window.SizeChanged, Sub(s, e) Apply()
        AddHandler _host.ScaleChanged, AddressOf OnScaleChanged
        AddHandler _window.Closed,
            Sub(s, e)
                _closed = True
                RemoveHandler _host.ScaleChanged, AddressOf OnScaleChanged
                Unbind()
            End Sub

        ' The width first, so the first layout already has it; the handle needs the kit's template, which comes with the load.
        Try
            Bind()
        Catch ex As Exception
            ShellLog.Write("rail width: bind", ex)
        End Try
        If _window.IsLoaded Then
            InstallHandle()
        Else
            AddHandler _window.Loaded, Sub(s, e) InstallHandle()
        End If
    End Sub

    Private Sub OnScaleChanged(sender As Object, e As EventArgs)
        If _closed Then Return
        _window.Dispatcher.BeginInvoke(DispatcherPriority.Loaded, New Action(AddressOf Apply))
    End Sub

    Private Sub Bind()
        If _bound Then Return
        _view = FindView(_window)
        If _view Is Nothing Then Return
        Dim desc = DependencyPropertyDescriptor.FromName("RailWidth", _view.GetType(), _view.GetType())
        If desc Is Nothing Then Return
        _railWidth = desc.DependencyProperty
        _auto = CDbl(_view.GetValue(_railWidth))
        ' The kit writes its automatic width again after a language, scale or section change: the user's width goes back over it.
        desc.AddValueChanged(_view, AddressOf OnKitWrote)
        _bound = True
        Apply()
    End Sub

    Private Sub Unbind()
        If Not _bound Then Return
        _bound = False
        Try
            DependencyPropertyDescriptor.FromProperty(_railWidth, _view.GetType()).RemoveValueChanged(_view, AddressOf OnKitWrote)
        Catch ex As Exception
            ShellLog.Write("rail width: unbind", ex)
        End Try
    End Sub

    Private Sub InstallHandle()
        If _closed OrElse _handle IsNot Nothing Then Return
        Try
            If Not _bound Then Bind()
            If Not _bound Then Return
            Dim pane As FrameworkElement = Nothing
            Dim ctl = TryCast(_view, Control)
            If ctl IsNot Nothing AndAlso ctl.Template IsNot Nothing Then
                pane = TryCast(ctl.Template.FindName(PaneName, ctl), FrameworkElement)
            End If
            If pane Is Nothing Then pane = FindNamed(_view, PaneName)
            If pane Is Nothing Then Return
            Dim layer = AdornerLayer.GetAdornerLayer(pane)
            If layer Is Nothing Then Return
            _pane = pane
            _layer = layer
            _handle = New RailHandle(pane, Me, Localization.T("rail_resize"))
            layer.Add(_handle)
            AddHandler pane.IsVisibleChanged, Sub(s, e) SyncHandle()
            AddHandler pane.Unloaded, Sub(s, e) LoseHandle()
            Apply()
        Catch ex As Exception
            ShellLog.Write("rail handle: install", ex)
        End Try
    End Sub

    ' The kit applied its template again (or the window closes): the old part is gone, so look for the new one once the
    ' window is still alive.
    Private Sub LoseHandle()
        If _handle Is Nothing Then Return
        Try
            If _layer IsNot Nothing Then _layer.Remove(_handle)
        Catch ex As Exception
            ShellLog.Write("rail handle: remove", ex)
        End Try
        _handle = Nothing
        _pane = Nothing
        _layer = Nothing
        If Not _closed AndAlso _window.IsVisible Then
            _window.Dispatcher.BeginInvoke(DispatcherPriority.Loaded, New Action(AddressOf InstallHandle))
        End If
    End Sub

    Private Sub OnKitWrote(sender As Object, e As EventArgs)
        If _asserting OrElse Not _bound Then Return
        _auto = CDbl(_view.GetValue(_railWidth))
        Apply()
    End Sub

    Private Sub Apply()
        If Not _bound OrElse _closed Then Return
        Dim m = _host.Metrics()
        Dim target = EffectiveWidth(_units, _auto, _window.ActualWidth, m.Factor, m.RailMinWidth)
        If Math.Abs(CDbl(_view.GetValue(_railWidth)) - target) > 0.01 Then
            _asserting = True
            Try
                _view.SetValue(_railWidth, target)
            Finally
                _asserting = False
            End Try
        End If
        SyncHandle()
    End Sub

    Private Sub SyncHandle()
        If _handle Is Nothing OrElse _pane Is Nothing Then Return
        Dim narrow = _window.ActualWidth > 0.0 AndAlso _window.ActualWidth < NarrowUnits * Factor()
        _handle.Visibility = If(_pane.IsVisible AndAlso Not narrow, Visibility.Visible, Visibility.Collapsed)
        _handle.InvalidateVisual()
    End Sub

    ' --- what the handle asks for -------------------------------------------------------------------------------

    Friend Function CurrentWidth() As Double
        Return If(_pane Is Nothing, 0.0, _pane.ActualWidth)
    End Function

    Friend Function Factor() As Double
        Return Math.Max(0.5, _host.Metrics().Factor)
    End Function

    Friend Sub DragTo(width As Double)
        Dim m = _host.Metrics()
        Dim w = Clamp(width, m.RailMinWidth, MaxWidthFor(_window.ActualWidth, m.Factor))
        _units = CInt(Math.Round(w / Math.Max(0.5, m.Factor)))
        Apply()
    End Sub

    Friend Sub Nudge(deltaUnits As Double)
        DragTo(CurrentWidth() + deltaUnits * Factor())
        Commit()
    End Sub

    Friend Sub Commit()
        ShellSettings.SetRailWidthUnits(_units)
    End Sub

    ''' <summary>Gives the kit's automatic width back.</summary>
    Friend Sub Reset()
        _units = 0
        Apply()
        ShellSettings.SetRailWidthUnits(0)
    End Sub

    ' --- finding the kit's parts ----------------------------------------------------------------------------------

    Private Shared Function FindView(root As DependencyObject) As FrameworkElement
        Dim content = TryCast(TryCast(root, ContentControl)?.Content, FrameworkElement)
        If content IsNot Nothing AndAlso String.Equals(content.GetType().Name, ViewTypeName, StringComparison.Ordinal) Then Return content
        Return FindInTree(root, Function(fe) String.Equals(fe.GetType().Name, ViewTypeName, StringComparison.Ordinal))
    End Function

    Private Shared Function FindNamed(root As DependencyObject, name As String) As FrameworkElement
        Return FindInTree(root, Function(fe) String.Equals(fe.Name, name, StringComparison.Ordinal))
    End Function

    Private Shared Function FindInTree(root As DependencyObject, test As Func(Of FrameworkElement, Boolean)) As FrameworkElement
        Dim fe = TryCast(root, FrameworkElement)
        If fe IsNot Nothing AndAlso test(fe) Then Return fe
        If Not (TypeOf root Is Visual OrElse TypeOf root Is System.Windows.Media.Media3D.Visual3D) Then Return Nothing
        For i = 0 To VisualTreeHelper.GetChildrenCount(root) - 1
            Dim hit = FindInTree(VisualTreeHelper.GetChild(root, i), test)
            If hit IsNot Nothing Then Return hit
        Next
        Return Nothing
    End Function

End Class

''' <summary>The grip on the right edge of the rail: a few units wide, a bar in the accent ink while hovered, dragged
''' or focused; the arrow keys move it, Ctrl makes the step four times larger, Home and a double click give the
''' automatic width back.</summary>
Friend NotInheritable Class RailHandle
    Inherits Adorner

    Private ReadOnly _owner As RailResizer
    Private _hot As Boolean
    Private _dragging As Boolean
    Private _startX As Double
    Private _startWidth As Double

    ' A brush with no colour set is fully transparent and still takes the pointer: the whole grip is clickable.
    Private Shared ReadOnly HitBrush As Brush = MakeHitBrush()

    Private Shared Function MakeHitBrush() As Brush
        Dim b As New SolidColorBrush()
        b.Freeze()
        Return b
    End Function

    Friend Sub New(adorned As UIElement, owner As RailResizer, accessibleName As String)
        MyBase.New(adorned)
        _owner = owner
        Focusable = True
        FocusVisualStyle = Nothing
        Cursor = Cursors.SizeWE
        SnapsToDevicePixels = True
        AutomationProperties.SetName(Me, accessibleName)
        AutomationProperties.SetAutomationId(Me, "rail-handle")
        ProbeHint.SetAllow(Me, ProbeAllow.SmallTarget Or ProbeAllow.Overlap)
    End Sub

    Private Function GripRect() As Rect
        Dim half = RailResizer.HandleUnits * _owner.Factor() / 2.0
        Return New Rect(AdornedElement.RenderSize.Width - half, 0, half * 2.0, AdornedElement.RenderSize.Height)
    End Function

    Protected Overrides Sub OnRender(drawingContext As DrawingContext)
        MyBase.OnRender(drawingContext)
        Dim r = GripRect()
        drawingContext.DrawRectangle(HitBrush, Nothing, r)
        If _hot OrElse _dragging OrElse IsKeyboardFocused Then
            Dim ink = TryCast(TryFindResource(ThemeResources.Key("Accent")), Brush)
            If ink IsNot Nothing Then
                Dim thick = Math.Min(2.0 * _owner.Factor(), r.Width)
                drawingContext.DrawRectangle(ink, Nothing, New Rect(r.X + (r.Width - thick) / 2.0, r.Y, thick, r.Height))
            End If
        End If
    End Sub

    Protected Overrides Sub OnRenderSizeChanged(sizeInfo As SizeChangedInfo)
        MyBase.OnRenderSizeChanged(sizeInfo)
        InvalidateVisual()
    End Sub

    Protected Overrides Sub OnMouseEnter(e As MouseEventArgs)
        MyBase.OnMouseEnter(e)
        _hot = True
        InvalidateVisual()
    End Sub

    Protected Overrides Sub OnMouseLeave(e As MouseEventArgs)
        MyBase.OnMouseLeave(e)
        _hot = False
        InvalidateVisual()
    End Sub

    Protected Overrides Sub OnMouseLeftButtonDown(e As MouseButtonEventArgs)
        MyBase.OnMouseLeftButtonDown(e)
        e.Handled = True
        If e.ClickCount >= 2 Then
            _owner.Reset()
            Return
        End If
        _dragging = True
        ' The pointer is read in the rail's own space, whose left edge stays where it is while the right edge moves.
        _startX = e.GetPosition(AdornedElement).X
        _startWidth = _owner.CurrentWidth()
        CaptureMouse()
        InvalidateVisual()
    End Sub

    Protected Overrides Sub OnMouseMove(e As MouseEventArgs)
        MyBase.OnMouseMove(e)
        If Not _dragging Then Return
        _owner.DragTo(_startWidth + (e.GetPosition(AdornedElement).X - _startX))
    End Sub

    Protected Overrides Sub OnMouseLeftButtonUp(e As MouseButtonEventArgs)
        MyBase.OnMouseLeftButtonUp(e)
        e.Handled = True
        EndDrag()
    End Sub

    Protected Overrides Sub OnLostMouseCapture(e As MouseEventArgs)
        MyBase.OnLostMouseCapture(e)
        EndDrag()
    End Sub

    Private Sub EndDrag()
        If Not _dragging Then Return
        _dragging = False
        If IsMouseCaptured Then ReleaseMouseCapture()
        _owner.Commit()
        InvalidateVisual()
    End Sub

    Protected Overrides Sub OnKeyDown(e As KeyEventArgs)
        MyBase.OnKeyDown(e)
        Dim dir = If(FlowDirection = FlowDirection.RightToLeft, -1.0, 1.0)
        Dim big = (Keyboard.Modifiers And ModifierKeys.Control) = ModifierKeys.Control
        Dim stepUnits = If(big, RailResizer.BigStepUnits, RailResizer.StepUnits)
        Select Case e.Key
            Case Key.Left : _owner.Nudge(-dir * stepUnits)
            Case Key.Right : _owner.Nudge(dir * stepUnits)
            Case Key.Home : _owner.Reset()
            Case Else : Return
        End Select
        e.Handled = True
    End Sub

    Protected Overrides Sub OnGotKeyboardFocus(e As KeyboardFocusChangedEventArgs)
        MyBase.OnGotKeyboardFocus(e)
        InvalidateVisual()
    End Sub

    Protected Overrides Sub OnLostKeyboardFocus(e As KeyboardFocusChangedEventArgs)
        MyBase.OnLostKeyboardFocus(e)
        InvalidateVisual()
    End Sub

    Protected Overrides Function OnCreateAutomationPeer() As AutomationPeer
        Return New RailHandlePeer(Me)
    End Function

    Private NotInheritable Class RailHandlePeer
        Inherits FrameworkElementAutomationPeer

        Friend Sub New(owner As RailHandle)
            MyBase.New(owner)
        End Sub

        Protected Overrides Function GetAutomationControlTypeCore() As AutomationControlType
            Return AutomationControlType.Thumb
        End Function

        Protected Overrides Function GetClassNameCore() As String
            Return "RailHandle"
        End Function
    End Class

End Class
