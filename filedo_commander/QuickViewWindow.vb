Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Interop

' Separate non-blocking Quick View window (Ctrl+Shift+Q, FILEDO-0714, phase P07 of FILEDO-0384).
' Follows the active Commander panel cursor and detaches cleanly when closed.
Public NotInheritable Class QuickViewWindow
    Inherits Window

    Private ReadOnly _lang As String
    Private ReadOnly _hintBorder As Border
    Private ReadOnly _hintText As TextBlock
    Private _detached As Boolean

    Public ReadOnly Property Viewer As QuickViewControl
    Public ReadOnly Property IsDetached As Boolean
        Get
            Return _detached
        End Get
    End Property

    Public Sub New(role As Func(Of String, Brush), languageCode As String,
                   Optional fileDoExeResolver As Func(Of String) = Nothing)
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())

        _lang = If(String.IsNullOrEmpty(languageCode), SharedPrefs.Language(), languageCode)
        Title = CommanderText.T("qv.title", _lang)
        Width = Math.Max(460, SystemParameters.WorkArea.Width * 0.42)
        Height = Math.Max(360, SystemParameters.WorkArea.Height * 0.58)
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")

        Dim root As New DockPanel() With {.LastChildFill = True}
        _hintText = New TextBlock() With {
            .Text = CommanderText.T("qv.window.hint", _lang),
            .Foreground = role("TextMuted"),
            .FontSize = 11,
            .Margin = New Thickness(8, 3, 8, 4),
            .TextWrapping = TextWrapping.Wrap
        }
        _hintBorder = New Border() With {
            .Child = _hintText,
            .Background = role("SurfaceRaised"),
            .BorderBrush = role("Border"),
            .BorderThickness = New Thickness(0, 1, 0, 0)
        }
        DockPanel.SetDock(_hintBorder, Dock.Bottom)
        root.Children.Add(_hintBorder)

        Viewer = New QuickViewControl(role, _lang, fileDoExeResolver, showClose:=False) With {
            .BorderThickness = New Thickness(0)
        }
        root.Children.Add(Viewer)
        Content = root

        AddHandler PreviewKeyDown, Sub(s, e)
                                       If e.Key = Key.Escape AndAlso Keyboard.Modifiers = ModifierKeys.None Then
                                           Close()
                                           e.Handled = True
                                       End If
                                   End Sub
        AddHandler Closed, Sub() Detach()
    End Sub

    Public Sub ShowItem(path As String, Optional immediate As Boolean = False)
        If _detached Then Return
        Dim trimmed = If(path, "").Trim()
        If String.IsNullOrEmpty(trimmed) Then
            Title = CommanderText.T("qv.title", _lang)
        Else
            Dim label = trimmed
            Try
                Dim name = IO.Path.GetFileName(trimmed.TrimEnd("\"c, "/"c))
                If Not String.IsNullOrEmpty(name) Then label = name
            Catch
            End Try
            Title = String.Format(CommanderText.T("qv.title.item", _lang), label)
        End If
        Viewer.ShowPath(trimmed, immediate)
    End Sub

    Public Sub ApplyTheme(role As Func(Of String, Brush))
        If role Is Nothing Then Return
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")
        _hintText.Foreground = role("TextMuted")
        _hintBorder.Background = role("SurfaceRaised")
        _hintBorder.BorderBrush = role("Border")
        Viewer.ApplyTheme(role)
    End Sub

    Public Sub Detach()
        If _detached Then Return
        _detached = True
        Viewer.Dispose()
    End Sub

End Class
