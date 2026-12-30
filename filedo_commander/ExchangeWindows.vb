Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation

' The device exchange windows of Commander (FILEDO-0451): the sign-in dialog and one window per device.
' Sign-in only (DEVICE-EXCHANGE item IC): a connection text pasted, or a QR picture or invitation file opened,
' then the login and the password of an account that exists. The address the password goes to is shown before
' the password is typed. The password lives only in the PasswordBox and the one call that uses it.
Public NotInheritable Class ExchangeSignInWindow
    Inherits Window

    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _text As TextBox
    Private ReadOnly _at As TextBlock
    Private ReadOnly _login As TextBox
    Private ReadOnly _password As PasswordBox
    Private ReadOnly _device As TextBox
    Private ReadOnly _kept As ExchangeKitEntry
    Private _deviceTyped As Boolean
    Private _filling As Boolean
    Private ReadOnly _note As TextBlock
    Private ReadOnly _go As Button
    Private _input As ExchangeKitSignInInput

    ' Set when the sign-in worked.
    Public Property Result As ExchangeKitSignInResult
    Public Property Attempt As CommanderSignInAttempt

    Public Sub New(lang As String, role As Func(Of String, Brush), Optional reason As String = "")
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New System.Windows.Interop.WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        _lang = lang
        _role = role
        Title = ExchangeTexts.T("exch.dlg.title", lang)
        SizeToContent = SizeToContent.WidthAndHeight
        ResizeMode = ResizeMode.NoResize
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        ShowInTaskbar = False
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")
        Dim stack As New StackPanel() With {.Margin = New Thickness(12), .MaxWidth = 560}
        If reason <> "" Then
            stack.Children.Add(New TextBlock() With {.Text = reason, .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 0, 0, 8),
                                                     .Foreground = role("Accent")})
        End If
        stack.Children.Add(New TextBlock() With {.Text = ExchangeTexts.T("exch.dlg.intro", lang), .TextWrapping = TextWrapping.Wrap,
                                                 .Margin = New Thickness(0, 0, 0, 8)})
        stack.Children.Add(Label("exch.dlg.text"))
        _text = New TextBox() With {.MinWidth = 520, .Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"),
                                    .BorderBrush = role("Accent")}
        AutomationProperties.SetName(_text, ExchangeTexts.T("exch.dlg.text", lang))
        AddHandler _text.TextChanged, Sub() Classify(ExchangeKitSignInInput.FromText(_text.Text))
        stack.Children.Add(_text)
        Dim openFile = MakeButton(ExchangeTexts.T("exch.dlg.file", lang), role)
        openFile.Margin = New Thickness(0, 6, 0, 0)
        openFile.HorizontalAlignment = HorizontalAlignment.Left
        AddHandler openFile.Click, Sub() PickFile()
        stack.Children.Add(openFile)
        _at = New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 8, 0, 0), .Foreground = role("TextMuted")}
        stack.Children.Add(_at)
        stack.Children.Add(Label("exch.dlg.login"))
        _login = New TextBox() With {.Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(_login, ExchangeTexts.T("exch.dlg.login", lang))
        stack.Children.Add(_login)
        stack.Children.Add(Label("exch.dlg.password"))
        _password = New PasswordBox() With {.Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(_password, ExchangeTexts.T("exch.dlg.password", lang))
        stack.Children.Add(_password)
        stack.Children.Add(Label("exch.dlg.device"))
        _device = New TextBox() With {.Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border"),
                                      .MaxLength = ExchangeDeviceName.MaxLength}
        AutomationProperties.SetName(_device, ExchangeTexts.T("exch.dlg.device", lang))
        AddHandler _device.TextChanged, Sub()
                                            If Not _filling Then _deviceTyped = True
                                        End Sub
        stack.Children.Add(_device)
        _kept = CommanderExchange.Entry()
        AddHandler _login.TextChanged, Sub() FillDeviceName()
        _note = New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 8, 0, 0), .Foreground = role("Accent")}
        AutomationProperties.SetLiveSetting(_note, AutomationLiveSetting.Polite)
        stack.Children.Add(_note)
        _go = MakeButton(ExchangeTexts.T("exch.dlg.go", lang), role)
        _go.IsDefault = True
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True
        AddHandler _go.Click, AddressOf OnGo
        stack.Children.Add(ButtonRow(CommanderHelp.DialogHelp(Me, CommanderHelpContent.SignInDialog, lang, role), _go, cancel))
        Content = stack
        Classify(ExchangeKitSignInInput.FromText(""))
        AddHandler Loaded, Sub() _text.Focus()
    End Sub

    Private Function Label(key As String) As TextBlock
        Return New TextBlock() With {.Text = ExchangeTexts.T(key, _lang), .Margin = New Thickness(0, 8, 0, 2)}
    End Function

    Private Sub Classify(input As ExchangeKitSignInInput)
        _input = input
        _at.Text = If(input.IsUsable, String.Format(ExchangeTexts.T("exch.dlg.at", _lang),
                                                     If(input.ServerName <> "", input.ServerName & " (" & input.Server & ")", input.Server)), "")
        _note.Text = If(input.IsUsable OrElse input.Refusal = ExchangeKitInputRefusal.Empty, "", CommanderExchange.InputText(input, _lang))
        FillDeviceName()
    End Sub

    ' The name the sign-in will use, until the person types one (item JA, DN-4 and DN-5): the kept entry's, or the
    ' default once another account is being entered.
    Private Sub FillDeviceName()
        If _deviceTyped Then Return
        Dim login = _login.Text.Trim()
        Dim another = _input IsNot Nothing AndAlso _input.IsUsable AndAlso login <> "" AndAlso
                      Not CommanderExchange.IsAccount(_kept, _input.Server, login)
        _filling = True
        _device.Text = ExchangeDeviceName.ForSignIn("", If(another, "", _kept?.DeviceName))
        _filling = False
    End Sub

    Private Sub PickFile()
        Dim dialog As New Microsoft.Win32.OpenFileDialog() With {
            .Filter = ExchangeTexts.T("exch.dlg.filter", _lang) & "|*.fmsexch;*.png;*.jpg;*.jpeg;*.bmp;*.gif|*.*|*.*"}
        If dialog.ShowDialog(Me) <> True Then Return
        ' the text box keeps no copy of a file's content: an invitation may hold a one-time code
        _text.Text = ""
        Classify(ExchangeKitSignInInput.FromFile(dialog.FileName))
        If _input.IsUsable Then _login.Focus()
    End Sub

    Private Async Sub OnGo(sender As Object, e As RoutedEventArgs)
        If _input Is Nothing OrElse Not _input.IsUsable Then
            _note.Text = CommanderExchange.InputText(_input, _lang)
            Return
        End If
        If _login.Text.Trim() = "" OrElse _password.Password = "" Then
            _note.Text = ExchangeTexts.T("exch.out.noLogin", _lang)
            Return
        End If
        _go.IsEnabled = False
        _note.Text = ExchangeTexts.T("exch.dlg.working", _lang)
        Dim owner As Window = Me
        Dim ask As Func(Of String, String, Boolean) =
            Function(server, code) owner.Dispatcher.Invoke(
                Function() ConfirmPrompt.Ask(owner, ExchangeTexts.T("exch.trust.title", _lang),
                                             String.Format(ExchangeTexts.T("exch.trust.ask", _lang), server, code),
                                             ExchangeTexts.T("exch.trust.yes", _lang), _lang, _role))
        Dim attempt As CommanderSignInAttempt
        Try
            attempt = Await CommanderExchange.SignInOrReuseAsync(_input, _login.Text.Trim(), _password.Password, ask,
                                                                 deviceName:=If(_deviceTyped, _device.Text, ""))
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is InvalidOperationException OrElse
                                   TypeOf ex Is UnauthorizedAccessException
            _note.Text = String.Format(ExchangeTexts.T("exch.out.failed", _lang), ex.GetType().Name)
            _go.IsEnabled = True
            Return
        End Try
        _go.IsEnabled = True
        If attempt.Succeeded Then
            _password.Clear()
            Me.Attempt = attempt
            Result = attempt.Result
            DialogResult = True
            Return
        End If
        _note.Text = CommanderExchange.OutcomeText(attempt.Result, _lang)
    End Sub

    ' The attempt when the person signed in (or reused a concurrent enrollment), else Nothing.
    Public Shared Function Ask(owner As Window, lang As String, role As Func(Of String, Brush), Optional reason As String = "") As CommanderSignInAttempt
        Dim w As New ExchangeSignInWindow(lang, role, reason) With {.Owner = owner}
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        Return If(w.ShowDialog() = True, w.Attempt, Nothing)
    End Function
End Class

' One device of the account in a window of its own. The later phases fill it with the device's folders, sending,
' the clipboard and commands; this one shows what the device is, whether it is on, and what it takes.
Public NotInheritable Class ExchangeDeviceWindow
    Inherits Window

    Public ReadOnly Property DeviceId As String

    ' send: what "Send the selected files" does; Nothing for a device that takes no files (FILEDO-0453).
    ' folders (FILEDO-0452): the device's published folders, each a line and what opening it does (Nothing: listed only).
    Public Sub New(row As ExchangeDeviceRow, lang As String, role As Func(Of String, Brush), Optional send As Action = Nothing,
                   Optional folders As IList(Of Tuple(Of String, Action)) = Nothing, Optional commands As Action = Nothing,
                   Optional clipboard As IList(Of Tuple(Of String, Action)) = Nothing, Optional publishing As UIElement = Nothing)
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New System.Windows.Interop.WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        DeviceId = row.DeviceId
        Title = String.Format(ExchangeTexts.T("exch.win.title", lang), row.Name)
        SizeToContent = SizeToContent.WidthAndHeight
        MinWidth = 360
        ResizeMode = ResizeMode.CanMinimize
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(New TextBlock() With {.Text = row.Name, .FontSize = 16, .FontWeight = FontWeights.SemiBold})
        Dim lines As New List(Of String) From {
            String.Format(ExchangeTexts.T("exch.win.state", lang), ExchangeTexts.T(If(row.IsOnline, "exch.online", "exch.offline"), lang)),
            String.Format(ExchangeTexts.T("exch.win.program", lang), CommanderExchange.ProgramName(row.Product, lang))}
        If row.IsThisDevice Then lines.Add(ExchangeTexts.T("exch.win.isThisPc", lang))
        If row.CanReceiveFiles Then lines.Add(ExchangeTexts.T("exch.win.takesFiles", lang))
        For Each line In lines
            stack.Children.Add(New TextBlock() With {.Text = line, .Margin = New Thickness(0, 6, 0, 0), .TextWrapping = TextWrapping.Wrap})
        Next
        If folders IsNot Nothing AndAlso folders.Count > 0 Then
            stack.Children.Add(New TextBlock() With {.Text = ExchangeTexts.T("exch.folder.heading", lang), .Margin = New Thickness(0, 10, 0, 0),
                                                     .FontWeight = FontWeights.SemiBold})
            For Each f In folders
                Dim item = f
                Dim b = MakeButton(item.Item1, role)
                b.HorizontalAlignment = HorizontalAlignment.Left
                b.Margin = New Thickness(0, 4, 0, 0)
                b.IsEnabled = item.Item2 IsNot Nothing
                AddHandler b.Click, Sub()
                                        item.Item2?.Invoke()
                                        Me.Close()
                                    End Sub
                stack.Children.Add(b)
            Next
        End If
        ' FILEDO-0455: the account's clipboard and the device's commands.
        Dim extras As New List(Of Tuple(Of String, Action))()
        If clipboard IsNot Nothing Then extras.AddRange(clipboard)
        If commands IsNot Nothing Then extras.Add(Tuple.Create(ExchangeTexts.T("exch.cmd.open", lang), commands))
        For Each x In extras
            Dim item = x
            Dim b = MakeButton(item.Item1, role)
            b.HorizontalAlignment = HorizontalAlignment.Left
            b.Margin = New Thickness(0, 6, 0, 0)
            AddHandler b.Click, Sub() item.Item2.Invoke()
            stack.Children.Add(b)
        Next
        ' FILEDO-1434: this PC's published folders.
        If publishing IsNot Nothing Then stack.Children.Add(publishing)
        Dim close = MakeButton(ExchangeTexts.T("exch.win.close", lang), role)
        close.IsCancel = True
        AddHandler close.Click, Sub() Me.Close()
        If send IsNot Nothing Then
            Dim sendButton = MakeButton(ExchangeTexts.T("exch.send.selection", lang), role)
            AddHandler sendButton.Click, Sub() send()
            stack.Children.Add(ButtonRow(CommanderHelp.DialogHelp(Me, CommanderHelpContent.DeviceDialog, lang, role), sendButton, close))
        Else
            stack.Children.Add(ButtonRow(CommanderHelp.DialogHelp(Me, CommanderHelpContent.DeviceDialog, lang, role), close))
        End If
        Content = stack
    End Sub
End Class
