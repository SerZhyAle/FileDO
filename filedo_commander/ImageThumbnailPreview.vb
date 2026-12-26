Option Strict On
Option Explicit On
Option Infer On

Imports System.Runtime.InteropServices
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Input
Imports System.Windows.Media.Imaging
Imports System.Windows.Threading

' A short-lived, non-activating image preview for a Commander panel row.
Friend NotInheritable Class ImageThumbnailPreview
    Implements IDisposable

    Private Const PreviewWidth As Double = 320
    Private Const PreviewHeight As Double = 240
    Friend Const BorderThicknessDip As Double = 1
    Friend Const BorderPaddingDip As Double = 6
    Friend Const ChromeDip As Double = (BorderThicknessDip + BorderPaddingDip) * 2
    Friend Const OffsetDip As Double = 16
    Private ReadOnly _role As Func(Of String, Brush)
    Private _generation As Integer
    Private _window As Window
    Private _owner As Window
    Private _timer As DispatcherTimer
    Private _listening As Boolean
    Private _decodeCts As CancellationTokenSource

    Public Sub New(role As Func(Of String, Brush))
        _role = If(role IsNot Nothing, role, New Func(Of String, Brush)(AddressOf ThemePalette.FallbackBrush))
    End Sub

    Friend Shared Function FitSize(pixelWidth As Integer, pixelHeight As Integer) As Size
        If pixelWidth <= 0 OrElse pixelHeight <= 0 Then Return New Size(0, 0)
        Dim scale = Math.Min(1.0, Math.Min(PreviewWidth / pixelWidth, PreviewHeight / pixelHeight))
        Return New Size(pixelWidth * scale, pixelHeight * scale)
    End Function

    Friend Shared Function DecodeMaxEdge(dpi As DpiScale) As Integer
        Dim scale = Math.Max(1.0, Math.Max(If(Double.IsNaN(dpi.DpiScaleX), 1.0, dpi.DpiScaleX),
                                           If(Double.IsNaN(dpi.DpiScaleY), 1.0, dpi.DpiScaleY)))
        Dim target = CInt(Math.Ceiling(Math.Max(PreviewWidth, PreviewHeight) * scale))
        Return Math.Max(CInt(PreviewWidth), Math.Min(1280, target))
    End Function

    Friend Shared Function ClampPlacement(screenPoint As Point, imageSize As Size, workAreaDip As Rect,
                                          dpiScaleX As Double, dpiScaleY As Double,
                                          Optional chromeDip As Double = ChromeDip,
                                          Optional offsetDip As Double = OffsetDip) As Point
        Dim sx = If(dpiScaleX > 0 AndAlso Not Double.IsNaN(dpiScaleX), dpiScaleX, 1.0)
        Dim sy = If(dpiScaleY > 0 AndAlso Not Double.IsNaN(dpiScaleY), dpiScaleY, 1.0)
        Dim popupWidth = imageSize.Width + chromeDip
        Dim popupHeight = imageSize.Height + chromeDip
        Dim left = screenPoint.X / sx + offsetDip
        Dim top = screenPoint.Y / sy + offsetDip
        left = Math.Max(workAreaDip.Left, Math.Min(left, workAreaDip.Right - popupWidth))
        top = Math.Max(workAreaDip.Top, Math.Min(top, workAreaDip.Bottom - popupHeight))
        Return New Point(left, top)
    End Function

    Public Async Sub Show(owner As Window, path As String, screenPoint As Point)
        Cancel()
        Dim generation = Volatile.Read(_generation)
        If owner Is Nothing OrElse String.IsNullOrWhiteSpace(path) Then Return
        If Not owner.IsVisible OrElse PresentationSource.FromVisual(owner) Is Nothing Then Return

        Dim dpi = VisualTreeHelper.GetDpi(owner)
        Dim maxEdge = DecodeMaxEdge(dpi)
        StartListening(owner)

        Dim cts As New CancellationTokenSource()
        _decodeCts = cts
        Dim picture As BitmapSource = Nothing
        Try
            picture = Await Task.Run(Function() ThumbnailCache.DecodeNonLocking(path, maxEdge, cts.Token))
        Catch
            picture = Nothing
        Finally
            If ReferenceEquals(_decodeCts, cts) Then _decodeCts = Nothing
            cts.Dispose()
        End Try

        If generation <> Volatile.Read(_generation) Then Return
        If picture Is Nothing OrElse Not owner.IsVisible OrElse PresentationSource.FromVisual(owner) Is Nothing Then
            StopListening()
            Return
        End If

        Dim fitted = FitSize(picture.PixelWidth, picture.PixelHeight)
        If fitted.Width <= 0 OrElse fitted.Height <= 0 Then
            StopListening()
            Return
        End If

        Dim workDip = MonitorWorkAreaDip(screenPoint, dpi)
        Dim placed = ClampPlacement(screenPoint, fitted, workDip, dpi.DpiScaleX, dpi.DpiScaleY)
        Dim image As New Image() With {
            .Source = picture,
            .Width = fitted.Width,
            .Height = fitted.Height,
            .Stretch = Stretch.Uniform
        }
        RenderOptions.SetBitmapScalingMode(image, BitmapScalingMode.HighQuality)

        Dim preview As New Window() With {
            .WindowStyle = WindowStyle.None,
            .ResizeMode = ResizeMode.NoResize,
            .ShowInTaskbar = False,
            .ShowActivated = False,
            .SizeToContent = SizeToContent.WidthAndHeight,
            .Left = placed.X,
            .Top = placed.Y,
            .Background = _role("SurfaceRaised"),
            .Content = New Border() With {
                .Padding = New Thickness(BorderPaddingDip),
                .Background = _role("SurfaceSunken"),
                .BorderBrush = _role("Border"),
                .BorderThickness = New Thickness(BorderThicknessDip),
                .Child = image
            }
        }
        _window = preview
        AddHandler preview.Closed, Sub()
                                       If ReferenceEquals(_window, preview) Then
                                           _window = Nothing
                                           StopTimer()
                                           StopListening()
                                       End If
                                   End Sub
        Try
            preview.Owner = owner
            preview.Show()
        Catch
            If ReferenceEquals(_window, preview) Then _window = Nothing
            StopTimer()
            StopListening()
            Try
                preview.Close()
            Catch
            End Try
            Return
        End Try
        _timer = New DispatcherTimer(DispatcherPriority.Background, owner.Dispatcher) With {.Interval = TimeSpan.FromSeconds(3)}
        AddHandler _timer.Tick, Sub() Cancel()
        _timer.Start()
    End Sub

    Public Sub Cancel()
        Interlocked.Increment(_generation)
        Dim pending = _decodeCts
        _decodeCts = Nothing
        If pending IsNot Nothing Then
            Try
                pending.Cancel()
            Catch
            End Try
        End If
        CloseCurrent()
    End Sub

    Private Sub StartListening(owner As Window)
        StopListening()
        _owner = owner
        AddHandler InputManager.Current.PreProcessInput, AddressOf OnInput
        AddHandler owner.Deactivated, AddressOf OnOwnerDeactivated
        AddHandler owner.StateChanged, AddressOf OnOwnerStateChanged
        _listening = True
    End Sub

    Private Sub OnInput(sender As Object, e As PreProcessInputEventArgs)
        Dim mouse = TryCast(e.StagingItem.Input, MouseButtonEventArgs)
        If mouse IsNot Nothing AndAlso
           mouse.RoutedEvent Is System.Windows.Input.Mouse.PreviewMouseDownEvent AndAlso
           mouse.ButtonState = MouseButtonState.Pressed Then
            Cancel()
        End If
    End Sub

    Private Sub OnOwnerDeactivated(sender As Object, e As EventArgs)
        Cancel()
    End Sub

    Private Sub OnOwnerStateChanged(sender As Object, e As EventArgs)
        If _owner IsNot Nothing AndAlso _owner.WindowState = WindowState.Minimized Then
            Cancel()
        End If
    End Sub

    Private Sub StopTimer()
        If _timer IsNot Nothing Then
            _timer.Stop()
            _timer = Nothing
        End If
    End Sub

    Private Sub CloseCurrent()
        StopListening()
        StopTimer()
        Dim old = _window
        _window = Nothing
        If old IsNot Nothing Then old.Close()
    End Sub

    Private Sub StopListening()
        If _listening Then
            RemoveHandler InputManager.Current.PreProcessInput, AddressOf OnInput
            If _owner IsNot Nothing Then
                RemoveHandler _owner.Deactivated, AddressOf OnOwnerDeactivated
                RemoveHandler _owner.StateChanged, AddressOf OnOwnerStateChanged
            End If
            _owner = Nothing
            _listening = False
        End If
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        Cancel()
    End Sub

    Private Shared Function MonitorWorkAreaDip(point As Point, dpi As DpiScale) As Rect
        Dim sx = If(dpi.DpiScaleX > 0 AndAlso Not Double.IsNaN(dpi.DpiScaleX), dpi.DpiScaleX, 1.0)
        Dim sy = If(dpi.DpiScaleY > 0 AndAlso Not Double.IsNaN(dpi.DpiScaleY), dpi.DpiScaleY, 1.0)
        Dim monitor = MonitorFromPoint(New NativePoint(CInt(Math.Round(point.X)), CInt(Math.Round(point.Y))), 2UI)
        Dim info As New MonitorInfo With {.Size = Marshal.SizeOf(Of MonitorInfo)()}
        If monitor <> IntPtr.Zero AndAlso GetMonitorInfo(monitor, info) Then
            Return New Rect(info.Work.Left / sx, info.Work.Top / sy,
                            (info.Work.Right - info.Work.Left) / sx,
                            (info.Work.Bottom - info.Work.Top) / sy)
        End If
        ' SystemParameters.WorkArea is already in device-independent units.
        Return SystemParameters.WorkArea
    End Function

    Private Structure Rectangle
        Public Left As Integer
        Public Top As Integer
        Public Right As Integer
        Public Bottom As Integer
        Public Sub New(leftValue As Integer, topValue As Integer, rightValue As Integer, bottomValue As Integer)
            Left = leftValue
            Top = topValue
            Right = rightValue
            Bottom = bottomValue
        End Sub
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure NativePoint
        Public X As Integer
        Public Y As Integer
        Public Sub New(xValue As Integer, yValue As Integer)
            X = xValue
            Y = yValue
        End Sub
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure MonitorInfo
        Public Size As Integer
        Public Monitor As Rectangle
        Public Work As Rectangle
        Public Flags As Integer
    End Structure

    <DllImport("user32.dll")>
    Private Shared Function MonitorFromPoint(point As NativePoint, flags As UInteger) As IntPtr
    End Function

    <DllImport("user32.dll", CharSet:=CharSet.Auto)>
    Private Shared Function GetMonitorInfo(monitor As IntPtr, ByRef info As MonitorInfo) As Boolean
    End Function
End Class
