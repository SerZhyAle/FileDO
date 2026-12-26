Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation

' The button editor (FILEDO-0431), opened by a right-click on a bar button: caption, icon, key, what it
' runs, working folder, parameters, how it runs (Start, Background, Queue - offered only where the job
' host can run it), run as administrator, and the Shift-click and Ctrl-click runs. A refused key is
' named with its reason under the key box and OK stays refused until it is fixed or emptied.
Public NotInheritable Class ButtonEditor
    Inherits Window

    Public ReadOnly Property CaptionBox As New TextBox()
    Public ReadOnly Property IconBox As New TextBox()
    Public ReadOnly Property KeyBox As New TextBox()
    Public ReadOnly Property KeyReason As New TextBlock() With {.TextWrapping = TextWrapping.Wrap}
    Public ReadOnly Property TargetBox As New TextBox()
    Public ReadOnly Property FolderBox As New TextBox()
    Public ReadOnly Property ParametersBox As New TextBox()
    Public ReadOnly Property RunModeRow As New StackPanel() With {.Orientation = Orientation.Horizontal}
    Public ReadOnly Property RunModeBox As New ComboBox() With {.MinWidth = 140}
    Public ReadOnly Property QueueBox As New ComboBox() With {.IsEditable = True, .MinWidth = 140}
    Public ReadOnly Property AdminBox As New CheckBox()
    Public ReadOnly Property ShiftBox As New TextBox()
    Public ReadOnly Property CtrlBox As New TextBox()
    Public Property RemoveChosen As Boolean
    ' FILEDO-0433: "Edit steps" of a chain button, taken up after the button itself is saved.
    Public Property EditStepsChosen As Boolean

    Private ReadOnly _item As BarItem
    Private ReadOnly _lang As String

    Public Sub New(item As BarItem, runModeOffered As Boolean, queues As IEnumerable(Of String), lang As String, role As Func(Of String, Brush))
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New System.Windows.Interop.WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        _item = item
        _lang = lang
        Title = T("bars.edit.title") & " - " & item.DisplayName(lang)
        Width = 520
        SizeToContent = SizeToContent.Height
        ResizeMode = ResizeMode.NoResize
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        ShowInTaskbar = False
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")
        Dim grid As New Grid() With {.Margin = New Thickness(12)}
        grid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        grid.ColumnDefinitions.Add(New ColumnDefinition())
        Dim run = If(item.Run, New ButtonRun())
        CaptionBox.Text = item.Caption
        IconBox.Text = item.Icon
        KeyBox.Text = item.Key
        TargetBox.Text = run.Target
        FolderBox.Text = run.WorkingFolder
        ParametersBox.Text = run.Parameters
        AdminBox.IsChecked = run.RunAsAdmin
        AdminBox.Content = T("bars.edit.admin")
        ShiftBox.Text = If(item.ShiftClick?.Target, "")
        CtrlBox.Text = If(item.CtrlClick?.Target, "")
        For Each mode In {"dlg.start", "job.background", "job.queue"}
            RunModeBox.Items.Add(CommanderText.T(mode, lang))
        Next
        RunModeBox.SelectedIndex = CInt(run.RunMode)
        For Each q In queues
            QueueBox.Items.Add(q)
        Next
        QueueBox.Text = run.Queue
        RunModeRow.Children.Add(RunModeBox)
        RunModeRow.Children.Add(QueueBox)
        RunModeRow.Visibility = If(runModeOffered, Visibility.Visible, Visibility.Collapsed)
        QueueBox.Visibility = If(RunModeBox.SelectedIndex = CInt(ButtonRunMode.Queue), Visibility.Visible, Visibility.Collapsed)
        AddHandler RunModeBox.SelectionChanged, Sub() QueueBox.Visibility = If(RunModeBox.SelectedIndex = CInt(ButtonRunMode.Queue), Visibility.Visible, Visibility.Collapsed)
        KeyReason.Foreground = role("Danger")
        AddHandler KeyBox.TextChanged, Sub() Validate()

        Dim rows As New List(Of Tuple(Of String, FrameworkElement)) From {
            Tuple.Create("bars.edit.caption", DirectCast(CaptionBox, FrameworkElement)),
            Tuple.Create("bars.edit.icon", DirectCast(IconBox, FrameworkElement)),
            Tuple.Create("bars.edit.key", DirectCast(KeyBox, FrameworkElement)),
            Tuple.Create("", DirectCast(KeyReason, FrameworkElement)),
            Tuple.Create("bars.edit.target", DirectCast(TargetBox, FrameworkElement)),
            Tuple.Create("bars.edit.folder", DirectCast(FolderBox, FrameworkElement)),
            Tuple.Create("bars.edit.parameters", DirectCast(ParametersBox, FrameworkElement)),
            Tuple.Create("bars.edit.runMode", DirectCast(RunModeRow, FrameworkElement)),
            Tuple.Create("", DirectCast(AdminBox, FrameworkElement)),
            Tuple.Create("bars.edit.shift", DirectCast(ShiftBox, FrameworkElement)),
            Tuple.Create("bars.edit.ctrl", DirectCast(CtrlBox, FrameworkElement))}
        For Each row In rows
            grid.RowDefinitions.Add(New RowDefinition() With {.Height = GridLength.Auto})
            Dim r = grid.RowDefinitions.Count - 1
            row.Item2.Margin = New Thickness(0, 2, 0, 2)
            Dim box = TryCast(row.Item2, Control)
            If box IsNot Nothing AndAlso Not TypeOf box Is CheckBox Then
                box.Background = role("SurfaceSunken")
                box.Foreground = role("TextPrimary")
                box.BorderBrush = role("Border")
            End If
            If row.Item1.Length > 0 Then
                Dim label As New Label() With {.Content = "_" & T(row.Item1), .Target = If(row.Item2 Is RunModeRow, RunModeBox, row.Item2),
                                               .Foreground = role("TextPrimary"), .Padding = New Thickness(0, 4, 8, 4)}
                Grid.SetRow(label, r)
                grid.Children.Add(label)
                AutomationProperties.SetName(row.Item2, T(row.Item1))
                label.Visibility = row.Item2.Visibility
            End If
            Grid.SetRow(row.Item2, r)
            Grid.SetColumn(row.Item2, 1)
            grid.Children.Add(row.Item2)
        Next
        AutomationProperties.SetName(RunModeBox, T("bars.edit.runMode"))
        AutomationProperties.SetName(QueueBox, T("bars.edit.queue"))
        AutomationProperties.SetAutomationId(CaptionBox, "help:caption")
        AutomationProperties.SetAutomationId(KeyBox, "help:key")
        AutomationProperties.SetAutomationId(TargetBox, "help:target")
        AutomationProperties.SetAutomationId(ParametersBox, "help:parameters")
        AutomationProperties.SetAutomationId(RunModeRow, "help:run-mode")
        AutomationProperties.SetAutomationId(AdminBox, "help:admin")
        AutomationProperties.SetAutomationId(ShiftBox, "help:clicks")

        Dim footer As New DockPanel() With {.Margin = New Thickness(0, 10, 0, 0)}
        Dim helpControl = CommanderHelp.DialogHelp(Me, CommanderHelpContent.ButtonEditor, lang, role)
        DockPanel.SetDock(helpControl, Dock.Left)
        footer.Children.Add(helpControl)
        Dim buttons As New StackPanel() With {.Orientation = Orientation.Horizontal, .HorizontalAlignment = HorizontalAlignment.Right}
        Dim remove As New Button() With {.Content = T("bars.edit.remove"), .Padding = New Thickness(10, 2, 10, 2), .Margin = New Thickness(0, 0, 24, 0)}
        AddHandler remove.Click, Sub()
                                     RemoveChosen = True
                                     DialogResult = True
                                 End Sub
        Dim ok As New Button() With {.Content = CommanderText.T("bars.edit.ok", lang), .IsDefault = True, .MinWidth = 80, .Margin = New Thickness(0, 0, 6, 0)}
        AddHandler ok.Click, Sub()
                                 If Validate() Then DialogResult = True
                             End Sub
        Dim cancel As New Button() With {.Content = CommanderText.T("adv.cancel", lang), .IsCancel = True, .MinWidth = 80}
        buttons.Children.Add(remove)
        If run.Kind = ButtonKind.Chain Then
            Dim steps As New Button() With {.Content = T("chain.editSteps"), .Padding = New Thickness(10, 2, 10, 2), .Margin = New Thickness(0, 0, 6, 0)}
            AddHandler steps.Click, Sub()
                                        If Not Validate() Then Return
                                        EditStepsChosen = True
                                        DialogResult = True
                                    End Sub
            buttons.Children.Add(steps)
        End If
        buttons.Children.Add(ok)
        buttons.Children.Add(cancel)
        footer.Children.Add(buttons)
        grid.RowDefinitions.Add(New RowDefinition() With {.Height = GridLength.Auto})
        Grid.SetRow(footer, grid.RowDefinitions.Count - 1)
        Grid.SetColumnSpan(footer, 2)
        grid.Children.Add(footer)
        Content = grid
        AddHandler Loaded, Sub() CaptionBox.Focus()
        Validate()
    End Sub

    Private Function T(key As String) As String
        Return CommanderText.T(key, _lang)
    End Function

    ' The key box's refusal in words, "" when it may be used.
    Public ReadOnly Property KeyRefusalText As String
        Get
            Dim reason = BarEdits.KeyRefusal(KeyBox.Text)
            Return If(reason Is Nothing, "", T(reason))
        End Get
    End Property

    Public Function Validate() As Boolean
        KeyReason.Text = KeyRefusalText
        KeyReason.Visibility = If(KeyReason.Text.Length = 0, Visibility.Collapsed, Visibility.Visible)
        Return KeyReason.Text.Length = 0
    End Function

    ' Writes the boxes into the item; the key stays as typed in the chord notation.
    Public Sub Apply()
        Dim item = _item
        item.Caption = CaptionBox.Text.Trim()
        item.Icon = IconBox.Text.Trim()
        Dim chord As KeyChord = Nothing
        item.Key = If(KeyChord.TryParse(KeyBox.Text.Trim(), chord), chord.Text, "")
        If item.Run Is Nothing Then item.Run = New ButtonRun()
        item.Run.Target = TargetBox.Text.Trim()
        item.Run.WorkingFolder = FolderBox.Text.Trim()
        item.Run.Parameters = ParametersBox.Text.Trim()
        item.Run.RunAsAdmin = AdminBox.IsChecked.GetValueOrDefault()
        If RunModeRow.Visibility = Visibility.Visible Then
            item.Run.RunMode = CType(Math.Max(0, RunModeBox.SelectedIndex), ButtonRunMode)
            item.Run.Queue = If(item.Run.RunMode = ButtonRunMode.Queue, QueueBox.Text.Trim(), "")
        Else
            item.Run.RunMode = ButtonRunMode.Start
            item.Run.Queue = ""
        End If
        item.ShiftClick = ClickRun(ShiftBox.Text, item.ShiftClick)
        item.CtrlClick = ClickRun(CtrlBox.Text, item.CtrlClick)
    End Sub

    ' A Shift- or Ctrl-click run from its box: a folder opens, anything else runs as a program; empty = none.
    Private Shared Function ClickRun(text As String, old As ButtonRun) As ButtonRun
        Dim target = text.Trim()
        If target.Length = 0 Then Return Nothing
        If old IsNot Nothing AndAlso old.Target = target Then Return old
        Dim made = BarEdits.ButtonFromPath(target)
        Return made.Run
    End Function
End Class
