Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation
Imports System.Windows.Interop
Imports Sza.UiKit.Help

Friend Module CommanderHelp
    Friend Sub OpenPage(window As Window, surface As String, lang As String, Optional element As String = Nothing)
        Dim commander = TryCast(If(window.Owner, window), CommanderWindow)
        Dim dark As Boolean? = If(commander Is Nothing, Nothing, CType(commander.IsDark, Boolean?))
        Help.Open(New WindowInteropHelper(window).Handle, surface, element, language:=lang, dark:=dark)
    End Sub

    Friend Function HelpButton(window As Window, surface As String, lang As String, role As Func(Of String, Brush),
                               Optional wireClick As Boolean = True) As Button
        Dim caption = CommanderText.T("menu.help", lang) & " (F1)"
        Dim button As New Button() With {.Content = "?", .ToolTip = caption,
            .MinWidth = 28, .Padding = New Thickness(5, 1, 5, 1),
            .Background = role("Control"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(button, caption)
        AutomationProperties.SetAutomationId(button, "help:help")
        If wireClick Then AddHandler button.Click, Sub() OpenPage(window, surface, lang)
        Return button
    End Function

    Friend Function DialogHelp(window As Window, surface As String, lang As String, role As Func(Of String, Brush)) As Button
        Dim button = HelpButton(window, surface, lang, role, wireClick:=False)
        Dim map = Help.Map()?.Kit
        Dim normSurface = Help.NormalizeSurfaceId(surface)
        If map IsNot Nothing AndAlso map.Resolve(normSurface) IsNot Nothing Then
            AddHandler window.PreviewKeyDown,
                Sub(sender, e)
                    If e.Key = Key.F1 AndAlso Keyboard.Modifiers = ModifierKeys.None AndAlso e.IsRepeat Then
                        e.Handled = True
                    End If
                End Sub
            KitHelpBinding.Attach(window, map, normSurface,
                                  Sub(target) OpenPage(window, target.SurfaceId, lang),
                                  helpButton:=button,
                                  updateButtonEnabled:=False)
        Else
            AddHandler window.PreviewKeyDown,
                Sub(sender, e)
                    If e.Key <> Key.F1 OrElse Keyboard.Modifiers <> ModifierKeys.None Then Return
                    e.Handled = True
                    If Not e.IsRepeat Then OpenPage(window, surface, lang)
                End Sub
            AddHandler button.Click, Sub() OpenPage(window, surface, lang)
        End If
        Return button
    End Function
End Module

Partial Public NotInheritable Class CommanderWindow
    Private _helpCard As Border
    Private _helpCardTitle As TextBlock
    Private _helpCardLink As Button

    Private Function BuildHelpCard() As Border
        Dim words As New StackPanel()
        _helpCardTitle = New TextBlock() With {.Text = Title, .Margin = New Thickness(0, 0, 0, 6), .Foreground = Role("TextPrimary")}
        words.Children.Add(_helpCardTitle)
        _helpCardLink = New Button() With {.Content = CommanderText.T("menu.help", LanguageCode),
            .Focusable = False, .IsTabStop = False, .Padding = New Thickness(8, 2, 8, 2),
            .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")}
        AddHandler _helpCardLink.Click, Sub() OpenMainHelp()
        words.Children.Add(_helpCardLink)
        Return New Border() With {.Child = words, .Visibility = Visibility.Collapsed, .Focusable = False,
            .Background = Role("SurfaceRaised"), .BorderBrush = Role("Border"), .BorderThickness = New Thickness(1),
            .Padding = New Thickness(12), .Margin = New Thickness(8),
            .HorizontalAlignment = HorizontalAlignment.Right, .VerticalAlignment = VerticalAlignment.Top}
    End Function

    Private Sub ApplyHelpCardLook()
        If _helpCard Is Nothing Then Return
        If _look IsNot Nothing Then
            _helpCard.Background = _look.Brush("header.surface")
            _helpCard.BorderBrush = _look.Brush("frame")
            If _helpCardTitle IsNot Nothing Then _helpCardTitle.Foreground = _look.Brush("header.text")
            If _helpCardLink IsNot Nothing Then
                _helpCardLink.Background = _look.Brush("keybar.surface")
                _helpCardLink.Foreground = _look.Brush("keybar.text")
                _helpCardLink.BorderBrush = _look.Brush("frame")
                _helpCardLink.BorderThickness = New Thickness(If(_options.Flat, 0, 1))
            End If
        Else
            _helpCard.Background = Role("SurfaceRaised")
            _helpCard.BorderBrush = Role("Border")
            If _helpCardTitle IsNot Nothing Then _helpCardTitle.Foreground = Role("TextPrimary")
            If _helpCardLink IsNot Nothing Then
                _helpCardLink.Background = Role("Control")
                _helpCardLink.Foreground = Role("TextPrimary")
                _helpCardLink.BorderBrush = Role("Border")
                _helpCardLink.BorderThickness = New Thickness(If(_options.Flat, 0, 1))
            End If
        End If
    End Sub

    ' FILEDO-0500: what the help capture switch (HelpCaptureScene.vb) needs from the window.
    Friend Const HelpCardCaptureId As String = "help:card"

    Friend Sub ShowHelpCardForCapture()
        System.Windows.Automation.AutomationProperties.SetAutomationId(_helpCard, HelpCardCaptureId)
        _helpCard.Visibility = Visibility.Visible
    End Sub

    Friend Sub RunForCapture(actionId As String)
        RunAction(Actions.Find(actionId))
    End Sub

    Friend Property HelpPageOpener As Action(Of String)

    Private Sub OpenHelpSurface(surface As String)
        If HelpPageOpener IsNot Nothing Then
            HelpPageOpener.Invoke(surface)
        Else
            CommanderHelp.OpenPage(Me, surface, LanguageCode)
        End If
    End Sub

    Private Sub OpenMainHelp()
        _helpCard.Visibility = Visibility.Collapsed
        OpenHelpSurface(CommanderHelpContent.Main)
    End Sub

    Private Function RouteHelpKey(e As KeyEventArgs) As Boolean
        If Keyboard.Modifiers <> ModifierKeys.None Then Return False
        If e.Key = Key.Escape AndAlso _helpCard.Visibility = Visibility.Visible Then
            _helpCard.Visibility = Visibility.Collapsed
            Return True
        End If
        If e.Key <> Key.F1 Then Return False
        If e.IsRepeat Then Return True
        Return TriggerHelpKey()
    End Function

    Friend Function TriggerHelpKey() As Boolean
        If _helpCard.Visibility = Visibility.Visible Then
            _helpCard.Visibility = Visibility.Collapsed
        ElseIf StripFocused Then
            ' FILEDO-0425: the strip has the focus, so F1 is its page.
            OpenHelpSurface(CommanderHelpContent.JobsStrip)
        ElseIf _commandRow.IsKeyboardFocusWithin Then
            OpenHelpSurface(CommanderHelpContent.CommandLine)
        Else
            OpenMainHelp()
        End If
        Return True
    End Function
End Class
