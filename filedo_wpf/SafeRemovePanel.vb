Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Controls

' "Safely remove" and its answer on the window's Drive Info page (FILEDO-1067).
Public NotInheritable Class SafeRemovePanel
    Inherits StackPanel

    Private ReadOnly _button As New Button() With {.HorizontalAlignment = HorizontalAlignment.Left, .Padding = New Thickness(12, 3, 12, 3)}
    Private ReadOnly _answer As New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 6, 0, 0)}
    Private _letter As String = ""

    Public Sub New()
        Margin = New Thickness(0, 8, 0, 0)
        Visibility = Visibility.Collapsed
        Children.Add(_button)
        Children.Add(_answer)
        AddHandler _button.Click, AddressOf OnClick
    End Sub

    ' token: "E:"; anything that cannot be taken out hides the panel.
    Public Sub ShowFor(token As String)
        Dim letter = If(SafeRemove.CanEject(token & "\"), token, "")
        If letter <> _letter Then _answer.Text = ""
        _letter = letter
        _button.Content = SafeRemove.T(ShellSettings.Language(), "button")
        _button.IsEnabled = True
        Visibility = If(letter.Length > 0, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Private Sub OnClick(sender As Object, e As RoutedEventArgs)
        Dim letter = _letter
        Dim lang = ShellSettings.Language()
        _button.IsEnabled = False
        _answer.Text = SafeRemove.T(lang, "removing", letter)
        Task.Run(Function() SafeRemove.Run(CliRunner.LocateCLI(), letter, lang)).ContinueWith(
            Sub(t)
                Dispatcher.BeginInvoke(
                    Sub()
                        If letter <> _letter Then Return
                        _answer.Text = t.Result.Text
                        _button.IsEnabled = Not t.Result.Removed
                        _button.Content = SafeRemove.T(lang, If(t.Result.Removed, "button", "retry"))
                    End Sub)
            End Sub)
    End Sub
End Class
