Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation

' The F5/F6 dialog of M2 (FILEDO-0417): the destination, then Start (the default, so Enter starts, as in
' Total Commander), Background and Queue; F2 inside the dialog picks a queue, as Total Commander's F2
' does. For a copy, FileDO's way of copying is one expandable line (smart by default). Colours come only
' from the window's palette roles.
Public NotInheritable Class CopyMovePrompt

    ' The destination and the choice; Nothing when cancelled.
    Public Shared Function Ask(owner As Window, title As String, label As String, initial As String, isCopy As Boolean,
                               way As CopyWay, queues As IList(Of String), lang As String, role As Func(Of String, Brush),
                               ByRef choice As JobChoice, Optional enter As JobPlace = JobPlace.Start,
                               Optional showTree As Boolean = False, Optional treeChecked As Boolean = False,
                               Optional treeBase As String = "", Optional showWay As Boolean = True) As String
        choice = Nothing
        Dim result As JobChoice = Nothing
        Dim input As TextBox = Nothing
        Dim w = Build(owner, title, label, initial, isCopy, way, queues, lang, role,
                      Sub(c) result = c, input, enter, showTree, treeChecked, treeBase, showWay)
        If w.ShowDialog() <> True OrElse result Is Nothing Then Return Nothing
        choice = result
        Return input.Text
    End Function

    Friend Shared Function Build(owner As Window, title As String, label As String, initial As String, isCopy As Boolean,
                                 way As CopyWay, queues As IList(Of String), lang As String, role As Func(Of String, Brush),
                                 onChoice As Action(Of JobChoice), ByRef destInput As TextBox,
                                 Optional enter As JobPlace = JobPlace.Start, Optional showTree As Boolean = False,
                                 Optional treeChecked As Boolean = False, Optional treeBase As String = "",
                                 Optional showWay As Boolean = True) As Window
        Dim pal = DialogPalette.Resolve(owner, role)
        title = DevicePlace.SanitizeText(title, lang)
        label = DevicePlace.SanitizeText(label, lang)
        Dim w = MakeWindow(title, pal)
        w.Owner = owner
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(New TextBlock() With {.Text = label, .Margin = New Thickness(0, 0, 0, 6), .MaxWidth = 640, .TextWrapping = TextWrapping.Wrap})
        Dim input As New TextBox() With {.Text = DevicePlace.DisplayPath(If(initial, ""), lang), .MinWidth = 480, .Background = pal.EditSurface,
                                         .Foreground = pal.EditText, .CaretBrush = pal.EditText, .BorderBrush = pal.Accent}
        AutomationProperties.SetName(input, label)
        AutomationProperties.SetAutomationId(input, "help:destination")
        stack.Children.Add(input)
        destInput = input

        Dim picked = way
        Dim wayLine As Expander = Nothing
        If isCopy AndAlso showWay Then
            Dim ways As New StackPanel() With {.Margin = New Thickness(18, 4, 0, 0)}
            wayLine = New Expander() With {.Margin = New Thickness(0, 10, 0, 0), .Foreground = pal.TextPrimary, .IsExpanded = False}
            AutomationProperties.SetAutomationId(wayLine, "help:copy-way")
            Dim setHeader = Sub() wayLine.Header = String.Format(CommanderText.T("job.way", lang), CommanderText.T("job.way." & JobPlanner.WayWord(picked), lang))
            For Each option_ In {CopyWay.Smart, CopyWay.Safe, CopyWay.Verified}
                Dim value = option_
                Dim radio As New RadioButton() With {.Content = CommanderText.T("job.way." & JobPlanner.WayWord(value), lang), .GroupName = "way",
                                                     .IsChecked = value = way, .Foreground = pal.TextPrimary, .Margin = New Thickness(0, 2, 0, 2)}
                AddHandler radio.Checked, Sub()
                                              picked = value
                                              setHeader()
                                          End Sub
                ways.Children.Add(radio)
            Next
            setHeader()
            wayLine.Content = ways
            stack.Children.Add(wayLine)
        End If

        ' FILEDO-0751: the opt-in tree mode beside the way of copying.
        Dim treeBox As CheckBox = Nothing
        Dim baseBox As TextBox = Nothing
        If isCopy AndAlso showTree Then
            treeBox = New CheckBox() With {.Content = CommanderText.T("job.keepTree", lang), .Foreground = pal.TextPrimary,
                                           .Margin = New Thickness(0, 8, 0, 0), .IsChecked = treeChecked}
            AutomationProperties.SetAutomationId(treeBox, "help:keep-tree")
            stack.Children.Add(treeBox)
            stack.Children.Add(New TextBlock() With {.Text = CommanderText.T("job.keepTree.base", lang), .Foreground = pal.TextPrimary,
                                                    .Margin = New Thickness(18, 4, 0, 2), .MaxWidth = 640, .TextWrapping = TextWrapping.Wrap})
            baseBox = New TextBox() With {.Text = DevicePlace.DisplayPath(If(treeBase, ""), lang), .MinWidth = 480, .Margin = New Thickness(18, 0, 0, 0),
                                          .Background = pal.EditSurface, .Foreground = pal.EditText, .CaretBrush = pal.EditText,
                                          .BorderBrush = pal.Accent, .IsEnabled = treeChecked}
            AutomationProperties.SetAutomationId(baseBox, "help:tree-base")
            AddHandler treeBox.Checked, Sub() baseBox.IsEnabled = True
            AddHandler treeBox.Unchecked, Sub() baseBox.IsEnabled = False
            stack.Children.Add(baseBox)
        End If

        Dim start = MakeButton(CommanderText.T("dlg.start", lang), pal)
        AutomationProperties.SetAutomationId(start, "help:start")
        Dim background = MakeButton(CommanderText.T("job.background", lang), pal)
        Dim queue = MakeButton(CommanderText.T("job.queueButton", lang), pal)
        ' FILEDO-0421: Enter presses the button the owner chose in Settings.
        start.IsDefault = enter = JobPlace.Start
        background.IsDefault = enter = JobPlace.Background
        queue.IsDefault = enter = JobPlace.Queue
        queue.ToolTip = CommanderText.T("job.queueKey", lang)
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", lang), pal)
        cancel.IsCancel = True
        Dim treeOn As Func(Of Boolean) = Function() treeBox IsNot Nothing AndAlso treeBox.IsChecked.GetValueOrDefault()
        Dim treeRoot = Function() If(treeOn() AndAlso baseBox IsNot Nothing, baseBox.Text.Trim(), "")
        AddHandler start.Click, Sub()
                                    onChoice?.Invoke(New JobChoice() With {.Place = JobPlace.Start, .Way = picked,
                                                                           .KeepTree = treeOn(), .BaseRoot = treeRoot()})
                                    w.DialogResult = True
                                End Sub
        AddHandler background.Click, Sub()
                                         onChoice?.Invoke(New JobChoice() With {.Place = JobPlace.Background, .Way = picked,
                                                                                .KeepTree = treeOn(), .BaseRoot = treeRoot()})
                                         w.DialogResult = True
                                     End Sub
        Dim toQueue = Sub()
                          Dim name = QueuePrompt.Ask(w, queues, lang, role)
                          If name Is Nothing Then Return
                          onChoice?.Invoke(New JobChoice() With {.Place = JobPlace.Queue, .QueueName = name, .Way = picked,
                                                                 .KeepTree = treeOn(), .BaseRoot = treeRoot()})
                          w.DialogResult = True
                      End Sub
        AddHandler queue.Click, Sub() toQueue()
        AddHandler w.PreviewKeyDown, Sub(s, e)
                                         If e.Key = Key.F2 AndAlso Keyboard.Modifiers = ModifierKeys.None Then
                                             e.Handled = True
                                             toQueue()
                                         End If
                                     End Sub
        Dim helpControl = CommanderHelp.DialogHelp(w, CommanderHelpContent.CopyMove, lang, pal.HelpRole)
        stack.Children.Add(ButtonRow(helpControl, start, background, queue, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub()
                                 input.Focus()
                                 input.SelectAll()
                             End Sub
        Return w
    End Function
End Class

' F2 in the F5/F6 dialog, and "into a queue" elsewhere: the queues used before and a new name.
Public NotInheritable Class QueuePrompt
    Public Shared Function Ask(owner As Window, queues As IList(Of String), lang As String, role As Func(Of String, Brush)) As String
        Dim box As ComboBox = Nothing
        Dim w = Build(owner, queues, lang, role, box)
        Return If(w.ShowDialog() = True, box.Text.Trim(), Nothing)
    End Function

    Friend Shared Function Build(owner As Window, queues As IList(Of String), lang As String, role As Func(Of String, Brush),
                                 ByRef combo As ComboBox) As Window
        Dim pal = DialogPalette.Resolve(owner, role)
        Dim w = MakeWindow(CommanderText.T("job.queueTitle", lang), pal)
        w.Owner = owner
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim label = CommanderText.T("job.queueLabel", lang)
        stack.Children.Add(New TextBlock() With {.Text = label, .Margin = New Thickness(0, 0, 0, 6)})
        Dim box As New ComboBox() With {.IsEditable = True, .MinWidth = 320, .Foreground = pal.TextPrimary}
        If pal.IsClassic Then
            box.Background = pal.EditSurface
            box.Foreground = pal.EditText
            box.BorderBrush = pal.Border
        End If
        AutomationProperties.SetName(box, label)
        For Each q In If(queues, New List(Of String)())
            box.Items.Add(q)
        Next
        If box.Items.Count > 0 Then box.Text = CStr(box.Items(0))
        stack.Children.Add(box)
        combo = box
        Dim hint As New TextBlock() With {.Foreground = pal.TextMuted, .Margin = New Thickness(0, 6, 0, 0), .MaxWidth = 420,
                                          .TextWrapping = TextWrapping.Wrap, .Visibility = Visibility.Collapsed,
                                          .Text = CommanderText.T("job.queueBad", lang)}
        stack.Children.Add(hint)
        Dim ok = MakeButton(CommanderText.T("hed.ok", lang), pal)
        ok.IsDefault = True
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", lang), pal)
        cancel.IsCancel = True
        AddHandler ok.Click, Sub()
                                 If JobPlanner.ValidQueueName(If(box.Text, "").Trim()) Then
                                     w.DialogResult = True
                                 Else
                                     hint.Visibility = Visibility.Visible
                                 End If
                             End Sub
        stack.Children.Add(ButtonRow(CommanderHelp.DialogHelp(w, CommanderHelpContent.QueuePick, lang, pal.HelpRole), ok, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub() box.Focus()
        Return w
    End Function
End Class

' Closing Commander with its jobs running or waiting (FILEDO-0422): keep them going in FileDO in the tray (the
' default, so Enter keeps them), stop them at a safe point, or Cancel (Esc), which leaves the window open.
' The answer is "keep", "stop" or "cancel".
Public NotInheritable Class ClosePrompt
    Public Shared Function Ask(owner As Window, title As String, text As String, lang As String, role As Func(Of String, Brush)) As String
        Dim answer = "cancel"
        Dim w = Build(owner, title, text, lang, role, Sub(a) answer = a)
        Return If(w.ShowDialog() = True, answer, "cancel")
    End Function

    Friend Shared Function Build(owner As Window, title As String, text As String, lang As String, role As Func(Of String, Brush),
                                 onAnswer As Action(Of String)) As Window
        Dim pal = DialogPalette.Resolve(owner, role)
        title = DevicePlace.SanitizeText(title, lang)
        text = DevicePlace.SanitizeText(text, lang)
        Dim w = MakeWindow(title, pal)
        w.Owner = owner
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(New TextBlock() With {.Text = text, .MaxWidth = 560, .TextWrapping = TextWrapping.Wrap})
        Dim keep = MakeButton("_" & CommanderText.T("job.closeKeep", lang), pal)
        keep.IsDefault = True
        Dim stopIt = MakeButton("_" & CommanderText.T("job.closeStop", lang), pal)
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", lang), pal)
        cancel.IsCancel = True
        AddHandler keep.Click, Sub()
                                   onAnswer?.Invoke("keep")
                                   w.DialogResult = True
                               End Sub
        AddHandler stopIt.Click, Sub()
                                     onAnswer?.Invoke("stop")
                                     w.DialogResult = True
                                 End Sub
        stack.Children.Add(ButtonRow(CommanderHelp.DialogHelp(w, CommanderHelpContent.CloseQuestion, lang, pal.HelpRole), keep, stopIt, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub() keep.Focus()
        Return w
    End Function
End Class
