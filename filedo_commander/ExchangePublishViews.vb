Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation

' What the person sees of folder publishing (FILEDO-1434): the opt-in warning, the publish dialog and the section
' of this PC's device window. The work itself is ExchangePublish. No exception text reaches the screen, and the PIN
' lives only in the PasswordBox and the one call that uses it.
Friend Module PublishViews

    ' The warning before publishing is allowed; Cancel is the safe default.
    Friend Function AskTurnOn(owner As Window, lang As String, role As Func(Of String, Brush)) As Boolean
        Return ConfirmPrompt.Ask(owner, ExchangeTexts.T("exch.pub.warn.title", lang), ExchangeTexts.T("exch.pub.warn", lang),
                                 ExchangeTexts.T("exch.pub.warn.yes", lang), lang, role)
    End Function

    Friend Function OutcomeText(outcome As PublishOutcome, name As String, lang As String) As String
        Select Case outcome
            Case PublishOutcome.Done : Return String.Format(ExchangeTexts.T("exch.pub.done", lang), name)
            Case PublishOutcome.PublishingOff : Return ExchangeTexts.T("exch.pub.isOff", lang)
            Case PublishOutcome.NotALocalFolder : Return ExchangeTexts.T("exch.pub.notLocal", lang)
            Case PublishOutcome.NotSignedIn : Return ExchangeTexts.T("exch.clip.signIn", lang)
            Case PublishOutcome.WorkerFailed : Return ExchangeTexts.T("exch.pub.worker", lang)
            Case PublishOutcome.Unreachable : Return ExchangeTexts.T("exch.clip.offline", lang)
            Case Else : Return ExchangeTexts.T("exch.pub.refused", lang)
        End Select
    End Function

    ' The display name and the optional PIN of one folder; False when the person cancelled.
    Friend Function AskFolder(owner As Window, folder As String, lang As String, role As Func(Of String, Brush),
                              ByRef displayName As String, ByRef pin As String) As Boolean
        Dim w = MakeWindow(ExchangeTexts.T("exch.pub.dlg.title", lang), role)
        w.Owner = owner
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        Dim stack As New StackPanel() With {.Margin = New Thickness(12), .MaxWidth = 560}
        stack.Children.Add(New TextBlock() With {.Text = folder, .TextWrapping = TextWrapping.Wrap, .Foreground = role("TextMuted")})
        stack.Children.Add(New TextBlock() With {.Text = ExchangeTexts.T("exch.pub.dlg.name", lang), .Margin = New Thickness(0, 8, 0, 2)})
        Dim leaf = Path.GetFileName(Path.TrimEndingDirectorySeparator(folder))
        Dim nameBox As New TextBox() With {.Text = If(String.IsNullOrEmpty(leaf), folder, leaf), .MinWidth = 420,
                                           .Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"), .BorderBrush = role("Accent")}
        AutomationProperties.SetName(nameBox, ExchangeTexts.T("exch.pub.dlg.name", lang))
        stack.Children.Add(nameBox)
        stack.Children.Add(New TextBlock() With {.Text = ExchangeTexts.T("exch.pub.dlg.pin", lang), .Margin = New Thickness(0, 8, 0, 2),
                                                 .TextWrapping = TextWrapping.Wrap})
        Dim pinBox As New PasswordBox() With {.Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(pinBox, ExchangeTexts.T("exch.pub.dlg.pin", lang))
        stack.Children.Add(pinBox)
        Dim ok = MakeButton(ExchangeTexts.T("exch.pub.dlg.go", lang), role)
        ok.IsDefault = True
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True
        AddHandler ok.Click, Sub() w.DialogResult = True
        stack.Children.Add(ButtonRow(CommanderHelp.DialogHelp(w, CommanderHelpContent.PublishDialog, lang, role), ok, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub()
                                 nameBox.Focus()
                                 nameBox.SelectAll()
                             End Sub
        If w.ShowDialog() <> True Then Return False
        displayName = nameBox.Text.Trim()
        pin = pinBox.Password
        pinBox.Clear()
        Return True
    End Function

    Friend Function StateText(state As ExchangeKitPublishedState?, lang As String) As String
        Select Case state
            Case ExchangeKitPublishedState.Published : Return ExchangeTexts.T("exch.pub.state.published", lang)
            Case ExchangeKitPublishedState.Pending : Return ExchangeTexts.T("exch.pub.state.pending", lang)
            Case ExchangeKitPublishedState.Refused : Return ExchangeTexts.T("exch.pub.state.refused", lang)
            Case Else : Return ExchangeTexts.T("exch.pub.state.none", lang)
        End Select
    End Function

    Private NotInheritable Class SectionState
        Public Busy As Integer
        Public Filled As Boolean
    End Class

    ' This PC's device window: the switch and every folder that is published, each with its own stop.
    Friend Function ThisPcSection(lang As String, role As Func(Of String, Brush)) As UIElement
        Dim panel As New StackPanel() With {.Margin = New Thickness(0, 10, 0, 0), .MaxWidth = 560}
        Dim state As New SectionState()
        Fill(panel, lang, role, state, "")
        state.Filled = True
        Dim refresh As EventHandler = Sub(s, e)
                                          If System.Threading.Interlocked.CompareExchange(state.Busy, 0, 0) <> 0 Then Return
                                          panel.Dispatcher.BeginInvoke(
                                              Sub()
                                                  If System.Threading.Interlocked.CompareExchange(state.Busy, 0, 0) = 0 Then Fill(panel, lang, role, state, "")
                                              End Sub)
                                      End Sub
        AddHandler panel.Loaded, Sub()
                                     RemoveHandler ExchangePublish.Changed, refresh
                                     RemoveHandler ExchangePublish.RolesChanged, refresh
                                     AddHandler ExchangePublish.Changed, refresh
                                     AddHandler ExchangePublish.RolesChanged, refresh
                                     If state.Filled Then
                                         state.Filled = False
                                     Else
                                         Fill(panel, lang, role, state, "")
                                     End If
                                 End Sub
        AddHandler panel.Unloaded, Sub()
                                       RemoveHandler ExchangePublish.Changed, refresh
                                       RemoveHandler ExchangePublish.RolesChanged, refresh
                                   End Sub
        Return panel
    End Function

    Private Sub Fill(panel As StackPanel, lang As String, role As Func(Of String, Brush), state As SectionState, note As String)
        panel.Children.Clear()
        panel.Children.Add(New TextBlock() With {.Text = ExchangeTexts.T("exch.pub.heading", lang), .FontWeight = FontWeights.SemiBold})
        Dim isOn = ExchangePublish.IsOn()
        Dim toggle As New CheckBox() With {.Content = ExchangeTexts.T("exch.pub.switch", lang), .IsChecked = isOn,
                                           .Foreground = role("TextPrimary"), .Margin = New Thickness(0, 6, 0, 0)}
        AddHandler toggle.Click, Async Sub()
                                     Dim want = toggle.IsChecked.GetValueOrDefault()
                                     If want AndAlso Not AskTurnOn(Window.GetWindow(panel), lang, role) Then
                                         toggle.IsChecked = False
                                         Return
                                     End If
                                     Await RunAsync(panel, lang, role, state, Function() ExchangePublish.SetOnAsync(want))
                                 End Sub
        panel.Children.Add(toggle)
        Dim rows As List(Of PublishedFolderRow)
        Try
            rows = ExchangePublish.List()
        Catch
            ' the kit could not read its store: the records alone are shown
            rows = ExchangePublish.ReadRecords().Select(Function(r) New PublishedFolderRow With {.Folder = r}).ToList()
        End Try
        If rows.Count = 0 Then panel.Children.Add(Line(ExchangeTexts.T("exch.pub.none", lang), role("TextMuted")))
        Dim list As New StackPanel()
        For Each row In rows
            Dim folder = row.Folder
            Dim head = folder.DisplayName
            If folder.PinProtected Then head &= "  (" & ExchangeTexts.T("exch.folder.pinMark", lang) & ")"
            list.Children.Add(Line(head, role("TextPrimary")))
            list.Children.Add(New TextBlock() With {.Text = folder.HostPath, .TextWrapping = TextWrapping.Wrap, .Foreground = role("TextMuted")})
            Dim stateInk = If(row.State.HasValue AndAlso row.State.Value = ExchangeKitPublishedState.Published,
                              role("TextMuted"), role("Accent"))
            list.Children.Add(New TextBlock() With {.Text = StateText(row.State, lang), .TextWrapping = TextWrapping.Wrap, .Foreground = stateInk})
            Dim stopOne = MakeButton(ExchangeTexts.T("exch.pub.stop", lang), role)
            stopOne.HorizontalAlignment = HorizontalAlignment.Left
            stopOne.Margin = New Thickness(0, 4, 0, 0)
            AutomationProperties.SetName(stopOne, ExchangeTexts.T("exch.pub.stop", lang) & " - " & folder.DisplayName)
            Dim id = folder.ResourceId
            AddHandler stopOne.Click, Async Sub() Await RunAsync(panel, lang, role, state, Function() ExchangePublish.UnpublishAsync(id))
            list.Children.Add(stopOne)
        Next
        panel.Children.Add(New ScrollViewer() With {.Content = list, .MaxHeight = 260, .VerticalScrollBarVisibility = ScrollBarVisibility.Auto})
        If rows.Count > 0 Then
            Dim stopAll = MakeButton(ExchangeTexts.T("exch.pub.stopAll", lang), role)
            stopAll.HorizontalAlignment = HorizontalAlignment.Left
            stopAll.Margin = New Thickness(0, 8, 0, 0)
            AddHandler stopAll.Click, Async Sub() Await RunAsync(panel, lang, role, state, Function() ExchangePublish.UnpublishAllAsync())
            panel.Children.Add(stopAll)
        End If
        If note <> "" Then panel.Children.Add(Line(note, role("Accent")))
    End Sub

    Private Function Line(text As String, ink As Brush) As TextBlock
        Return New TextBlock() With {.Text = text, .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 6, 0, 0), .Foreground = ink}
    End Function

    ' One change off the window's thread; the section is then read again.
    Private Async Function RunAsync(panel As StackPanel, lang As String, role As Func(Of String, Brush), state As SectionState, work As Func(Of Task)) As Task
        System.Threading.Interlocked.Increment(state.Busy)
        panel.IsEnabled = False
        Dim note = ""
        Try
            Await Task.Run(work)
        Catch
            note = ExchangeTexts.T("exch.pub.failed", lang)
        Finally
            panel.IsEnabled = True
            Fill(panel, lang, role, state, note)
            System.Threading.Interlocked.Decrement(state.Busy)
        End Try
    End Function

End Module
