Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation

' The chain editor (FILEDO-0433): FileDO steps in a row, each with what it takes (the selected items, an
' earlier step's result, or nothing) and its options. A new chain also gets its bar and, if wanted, a key.
Public NotInheritable Class ChainEditor
    Inherits Window

    Private Shared ReadOnly Verbs As String() = {"archive", "move", "copy", "safecopy", "delete", "hash", "compare", "secure", "mkdir", "attrib"}

    Friend NotInheritable Class Row
        Public Property Panel As DockPanel
        Public ReadOnly Property VerbBox As New ComboBox() With {.IsEditable = True, .Width = 110}
        Public ReadOnly Property InputBox As New ComboBox() With {.Width = 170, .Margin = New Thickness(6, 0, 6, 0)}
        Public ReadOnly Property OptionsBox As New TextBox() With {.VerticalContentAlignment = VerticalAlignment.Center}
        ' Kept from the file: the step's name and which result it takes.
        Public Property StepName As String = ""
        Public Property Field As String = "artifact"
    End Class

    Public ReadOnly Property NameBox As New TextBox()
    Public ReadOnly Property BarBox As New ComboBox()
    Public ReadOnly Property KeyBox As New TextBox()
    Public ReadOnly Property Reason As New TextBlock() With {.TextWrapping = TextWrapping.Wrap}
    Friend ReadOnly Property Rows As New List(Of Row)()

    Private ReadOnly _rowPanel As New StackPanel()
    Private ReadOnly _bars As List(Of CommandBar)
    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)

    Public Sub New(definition As ChainDefinition, bars As List(Of CommandBar), current As CommandBar, lang As String, role As Func(Of String, Brush))
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New System.Windows.Interop.WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        _bars = bars
        _lang = lang
        _role = role
        Title = T("chain.title")
        Width = 720
        SizeToContent = SizeToContent.Height
        ResizeMode = ResizeMode.NoResize
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        ShowInTaskbar = False
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")
        Dim root As New StackPanel() With {.Margin = New Thickness(12)}
        NameBox.Text = definition.Name
        AddField(root, "chain.name", NameBox)
        root.Children.Add(_rowPanel)
        For Each s In definition.Steps
            AddRow(s)
        Next
        Dim stepButtons As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 4, 0, 4)}
        stepButtons.Children.Add(MakeButton(T("chain.add"), Sub() AddRow(New ChainStep("move", Rows.Count, ""))))
        stepButtons.Children.Add(MakeButton(T("chain.removeLast"), Sub() RemoveLast()))
        root.Children.Add(stepButtons)
        root.Children.Add(New TextBlock() With {.Text = T("chain.hint"), .TextWrapping = TextWrapping.Wrap, .Foreground = role("TextPrimary")})
        If bars.Count > 0 Then
            For Each bar In bars
                BarBox.Items.Add(bar.DisplayName(lang))
            Next
            BarBox.SelectedIndex = Math.Max(0, bars.FindIndex(Function(b) current IsNot Nothing AndAlso b.FileName = current.FileName))
            AddField(root, "chain.bar", BarBox)
            AddField(root, "bars.edit.key", KeyBox)
        End If
        Reason.Foreground = role("Danger")
        Reason.Visibility = Visibility.Collapsed
        root.Children.Add(Reason)
        AutomationProperties.SetAutomationId(NameBox, "help:name")
        AutomationProperties.SetAutomationId(_rowPanel, "help:steps")
        AutomationProperties.SetAutomationId(BarBox, "help:bar")
        AutomationProperties.SetAutomationId(KeyBox, "help:key")
        Dim footer As New DockPanel() With {.Margin = New Thickness(0, 10, 0, 0)}
        Dim helpControl = CommanderHelp.DialogHelp(Me, CommanderHelpContent.ChainEditor, lang, role)
        DockPanel.SetDock(helpControl, Dock.Left)
        footer.Children.Add(helpControl)
        Dim buttons As New StackPanel() With {.Orientation = Orientation.Horizontal, .HorizontalAlignment = HorizontalAlignment.Right}
        Dim ok = MakeButton(T("bars.edit.ok"), Sub()
                                                   If Validate() Then DialogResult = True
                                               End Sub)
        ok.IsDefault = True
        Dim cancel As New Button() With {.Content = T("adv.cancel"), .IsCancel = True, .MinWidth = 80}
        buttons.Children.Add(ok)
        buttons.Children.Add(cancel)
        footer.Children.Add(buttons)
        root.Children.Add(footer)
        Content = root
        AddHandler Loaded, Sub() NameBox.Focus()
    End Sub

    Private Function T(key As String) As String
        Return CommanderText.T(key, _lang)
    End Function

    Private Sub Paint(box As Control)
        box.Background = _role("SurfaceSunken")
        box.Foreground = _role("TextPrimary")
        box.BorderBrush = _role("Border")
    End Sub

    Private Sub AddField(root As Panel, key As String, box As Control)
        Dim line As New DockPanel() With {.Margin = New Thickness(0, 2, 0, 2)}
        Dim label As New Label() With {.Content = "_" & T(key), .Target = box, .MinWidth = 90, .Foreground = _role("TextPrimary")}
        line.Children.Add(label)
        If Not TypeOf box Is ComboBox Then Paint(box)
        AutomationProperties.SetName(box, T(key))
        line.Children.Add(box)
        root.Children.Add(line)
    End Sub

    Private Function MakeButton(text As String, act As Action) As Button
        Dim b As New Button() With {.Content = text, .Padding = New Thickness(10, 2, 10, 2), .Margin = New Thickness(0, 0, 6, 0), .MinWidth = 80}
        AddHandler b.Click, Sub() act()
        Return b
    End Function

    Friend Sub AddRow(s As ChainStep)
        Dim number = Rows.Count + 1
        Dim row As New Row() With {.Panel = New DockPanel() With {.Margin = New Thickness(0, 2, 0, 2)}, .StepName = s.Name, .Field = s.Field}
        For Each verb In Verbs
            row.VerbBox.Items.Add(verb)
        Next
        row.VerbBox.Text = s.Verb
        ' Index 0 = nothing, 1 = the selection, 1 + k = the result of step k.
        row.InputBox.Items.Add(T("chain.input.none"))
        row.InputBox.Items.Add(T("chain.input.selection"))
        For k = 1 To number - 1
            row.InputBox.Items.Add(String.Format(T("chain.input.step"), k))
        Next
        row.InputBox.SelectedIndex = Math.Min(s.Input + 1, row.InputBox.Items.Count - 1)
        row.OptionsBox.Text = s.Options
        Paint(row.OptionsBox)
        Dim label = String.Format(T("chain.step.row"), number)
        AutomationProperties.SetName(row.VerbBox, label)
        AutomationProperties.SetName(row.InputBox, label & " - " & T("chain.input"))
        AutomationProperties.SetName(row.OptionsBox, label & " - " & T("bars.edit.parameters"))
        row.Panel.Children.Add(New TextBlock() With {.Text = number.ToString(Globalization.CultureInfo.InvariantCulture), .Width = 20,
                                                     .VerticalAlignment = VerticalAlignment.Center, .Foreground = _role("TextPrimary")})
        row.Panel.Children.Add(row.VerbBox)
        row.Panel.Children.Add(row.InputBox)
        row.Panel.Children.Add(row.OptionsBox)
        Rows.Add(row)
        _rowPanel.Children.Add(row.Panel)
    End Sub

    ' Only the last step goes: no other step takes its result.
    Friend Sub RemoveLast()
        If Rows.Count <= 1 Then Return
        _rowPanel.Children.Remove(Rows(Rows.Count - 1).Panel)
        Rows.RemoveAt(Rows.Count - 1)
    End Sub

    Public Function ReadDefinition() As ChainDefinition
        Dim made As New ChainDefinition() With {.Name = NameBox.Text.Trim()}
        For Each row In Rows
            made.Steps.Add(New ChainStep(row.VerbBox.Text.Trim(), Math.Max(0, row.InputBox.SelectedIndex) - 1, row.OptionsBox.Text.Trim()) With {
                           .Name = row.StepName, .Field = row.Field})
        Next
        Return made
    End Function

    Public ReadOnly Property ChosenBar As CommandBar
        Get
            Return If(BarBox.SelectedIndex >= 0 AndAlso BarBox.SelectedIndex < _bars.Count, _bars(BarBox.SelectedIndex), Nothing)
        End Get
    End Property

    Public Function Validate() As Boolean
        Dim why = ReadDefinition().Refusal()
        If why Is Nothing Then why = BarEdits.KeyRefusal(KeyBox.Text)
        Reason.Text = If(why Is Nothing, "", T(why))
        Reason.Visibility = If(why Is Nothing, Visibility.Collapsed, Visibility.Visible)
        Return why Is Nothing
    End Function
End Class
