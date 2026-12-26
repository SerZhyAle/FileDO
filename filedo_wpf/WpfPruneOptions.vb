Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows
Imports System.Windows.Controls

' The Clean job page's mode switch and the rules of its Prune mode (FILEDO-1238). Preview and apply
' are the page's own buttons; this panel only holds what the user chose.
Public NotInheritable Class WpfPruneOptionsPanel
    Inherits StackPanel

    Public Event Changed()
    Public Event ModeChanged()

    Private ReadOnly _dict As Dictionary(Of String, String)
    Private ReadOnly _ownerProvider As Func(Of IntPtr)
    Private _quiet As Boolean = False

    Private _cleanRadio As RadioButton
    Private _pruneRadio As RadioButton
    Private _rules As StackPanel
    Private _presetCombo As ComboBox
    Private _saveBtn As Button
    Private _deleteBtn As Button
    Private _olderBox As TextBox
    Private _keepBox As TextBox
    Private _sizeBox As TextBox
    Private _unitsCheck As CheckBox
    Private _datedCheck As CheckBox
    Private _excludesBox As TextBox
    Private _pinsBox As TextBox
    Private _permanentCheck As CheckBox

    ' The built-ins come first; _presets(i) is row i of the preset box.
    Private _presets As New List(Of PrunePreset)()
    Private _builtInCount As Integer = 0

    Public Sub New(Optional ownerProvider As Func(Of IntPtr) = Nothing)
        _dict = Localization.GetDict(ShellSettings.Language())
        _ownerProvider = ownerProvider
        Orientation = Orientation.Vertical
        Margin = New Thickness(0, 2, 0, 4)
        UseLayoutRounding = True
        BuildContent()
    End Sub

    Friend ReadOnly Property IsPrune As Boolean
        Get
            Return _pruneRadio.IsChecked.GetValueOrDefault()
        End Get
    End Property

    Friend ReadOnly Property Permanent As Boolean
        Get
            Return _permanentCheck.IsChecked.GetValueOrDefault()
        End Get
    End Property

    Private Function L(key As String) As String
        Dim v As String = Nothing
        If _dict IsNot Nothing AndAlso _dict.TryGetValue(key, v) Then Return v
        Return Localization.T(key)
    End Function

    Private Function OwnerHandle() As IntPtr
        If _ownerProvider Is Nothing Then Return IntPtr.Zero
        Return _ownerProvider.Invoke()
    End Function

    Private Sub BuildContent()
        Dim modeLabel = WpfControlKit.MakeLabel(L("shell_inspect_mode"), "TextPrimary", bold:=True)
        Dim modeRow As New WrapPanel() With {.Margin = New Thickness(0, 2, 0, 6)}
        _cleanRadio = WpfControlKit.MakeRadioButton(L("rail_job_clean"), "clean_mode")
        _pruneRadio = WpfControlKit.MakeRadioButton(L("shell_prune_mode"), "clean_mode")
        _cleanRadio.IsChecked = True
        AddHandler _cleanRadio.Checked, Sub() OnModeChanged()
        AddHandler _pruneRadio.Checked, Sub() OnModeChanged()
        modeRow.Children.Add(_cleanRadio)
        modeRow.Children.Add(_pruneRadio)

        _rules = New StackPanel() With {.Visibility = Visibility.Collapsed}
        Dim note = WpfControlKit.MakeLabel(L("shell_prune_note"), "TextMuted")
        note.Margin = New Thickness(0, 0, 0, 6)
        _rules.Children.Add(note)

        Dim presetRow = MakeRow()
        AddLabel(presetRow, "shell_prune_preset")
        _presetCombo = WpfControlKit.MakeComboBox(L("shell_prune_preset"), editable:=True, width:=240)
        _presetCombo.Margin = New Thickness(0, 2, 8, 2)
        ' Typing a new name must not autocomplete to a preset and load it over the rules being saved.
        _presetCombo.IsTextSearchEnabled = False
        _saveBtn = WpfControlKit.MakeGlyphButton(L("shell_prune_preset_save"), "action.save", Nothing, New Thickness(0, 2, 8, 2))
        _deleteBtn = WpfControlKit.MakeGlyphButton(L("shell_prune_preset_delete"), "action.delete", Nothing, New Thickness(0, 2, 0, 2))
        AddHandler _presetCombo.SelectionChanged, Sub() OnPresetPicked()
        _presetCombo.[AddHandler](System.Windows.Controls.Primitives.TextBoxBase.TextChangedEvent,
                                  New TextChangedEventHandler(Sub(s, e) UpdatePresetButtons()))
        AddHandler _saveBtn.Click, Sub() SavePreset()
        AddHandler _deleteBtn.Click, Sub() DeletePreset()
        presetRow.Children.Add(_presetCombo)
        presetRow.Children.Add(_saveBtn)
        presetRow.Children.Add(_deleteBtn)

        Dim ruleRow = MakeRow()
        _olderBox = AddBox(ruleRow, "shell_prune_older", 90)
        _keepBox = AddBox(ruleRow, "shell_prune_keep", 70)
        _sizeBox = AddBox(ruleRow, "shell_prune_max_size", 100)

        Dim unitRow = MakeRow()
        _unitsCheck = MakeCheck(unitRow, "shell_prune_units")
        _datedCheck = MakeCheck(unitRow, "shell_prune_dated_only")

        Dim listRow = MakeRow()
        _excludesBox = AddBox(listRow, "shell_prune_excludes", 220)
        _pinsBox = AddBox(listRow, "shell_prune_pins", 220)

        Dim hint = WpfControlKit.MakeLabel(L("shell_prune_hint"), "TextMuted")
        hint.Margin = New Thickness(0, 2, 0, 4)
        _rules.Children.Add(hint)

        Dim permanentRow = MakeRow()
        _permanentCheck = MakeCheck(permanentRow, "shell_prune_permanent")

        Children.Add(modeLabel)
        Children.Add(modeRow)
        Children.Add(_rules)
    End Sub

    Private Function MakeRow() As WrapPanel
        Dim row As New WrapPanel() With {.Margin = New Thickness(0, 2, 0, 4)}
        _rules.Children.Add(row)
        Return row
    End Function

    Private Sub AddLabel(row As WrapPanel, key As String)
        Dim lbl = WpfControlKit.MakeLabel(L(key))
        lbl.VerticalAlignment = VerticalAlignment.Center
        lbl.Margin = New Thickness(0, 2, 6, 2)
        row.Children.Add(lbl)
    End Sub

    Private Function AddBox(row As WrapPanel, key As String, width As Double) As TextBox
        AddLabel(row, key)
        Dim box = WpfControlKit.MakeTextBox(L(key), width)
        box.Margin = New Thickness(0, 2, 16, 2)
        AddHandler box.TextChanged, Sub() Raise()
        row.Children.Add(box)
        Return box
    End Function

    Private Function MakeCheck(row As WrapPanel, key As String) As CheckBox
        Dim box = WpfControlKit.MakeCheckBox(L(key), New Thickness(0, 4, 14, 2))
        AddHandler box.Checked, Sub() Raise()
        AddHandler box.Unchecked, Sub() Raise()
        row.Children.Add(box)
        Return box
    End Function

    Private Sub Raise()
        If _quiet Then Return
        _datedCheck.IsEnabled = _unitsCheck.IsChecked.GetValueOrDefault()
        RaiseEvent Changed()
    End Sub

    Private Sub OnModeChanged()
        _rules.Visibility = If(IsPrune, Visibility.Visible, Visibility.Collapsed)
        If IsPrune AndAlso _presets.Count = 0 Then ReloadPresets("")
        If Not _quiet Then RaiseEvent ModeChanged()
    End Sub

    Friend Function Rules() As PrunePreset
        Return New PrunePreset With {
            .Name = If(_presetCombo.Text, "").Trim(),
            .OlderThan = _olderBox.Text.Trim(),
            .KeepNewest = _keepBox.Text.Trim(),
            .MaxSize = _sizeBox.Text.Trim(),
            .Units = _unitsCheck.IsChecked.GetValueOrDefault(),
            .DatedOnly = _unitsCheck.IsChecked.GetValueOrDefault() AndAlso _datedCheck.IsChecked.GetValueOrDefault(),
            .Excludes = _excludesBox.Text,
            .Pins = _pinsBox.Text,
            .Permanent = Permanent
        }
    End Function

    Friend Sub ShowRules(p As PrunePreset)
        _quiet = True
        _olderBox.Text = If(p.OlderThan, "")
        _keepBox.Text = If(p.KeepNewest, "")
        _sizeBox.Text = If(p.MaxSize, "")
        _unitsCheck.IsChecked = p.Units
        _datedCheck.IsChecked = p.DatedOnly
        _excludesBox.Text = If(p.Excludes, "")
        _pinsBox.Text = If(p.Pins, "")
        _permanentCheck.IsChecked = p.Permanent
        _quiet = False
        Raise()
    End Sub

    Friend Sub Reset()
        _quiet = True
        _cleanRadio.IsChecked = True
        _presetCombo.SelectedIndex = -1
        _presetCombo.Text = ""
        _presets.Clear()
        _quiet = False
        ShowRules(New PrunePreset())
    End Sub

    Friend Sub Restore(prune As Boolean, p As PrunePreset)
        If prune Then _pruneRadio.IsChecked = True Else _cleanRadio.IsChecked = True
        If p Is Nothing Then Return
        ShowRules(p)
        _quiet = True
        _presetCombo.Text = If(p.Name, "")
        _quiet = False
        UpdatePresetButtons()
    End Sub

    Private Sub ReloadPresets(keepName As String)
        Dim saved As New List(Of PrunePreset)()
        Try
            saved = PrunePresetStore.Load()
        Catch ex As Exception
            Report(ex)
        End Try
        _presets = PrunePresetStore.BuiltIns(_dict)
        _builtInCount = _presets.Count
        _presets.AddRange(saved)

        Dim was = _quiet
        _quiet = True
        _presetCombo.Items.Clear()
        For Each p In _presets
            _presetCombo.Items.Add(p.Name)
        Next
        _presetCombo.SelectedIndex = If(keepName = "", -1, IndexOfName(keepName))
        _presetCombo.Text = keepName
        _quiet = was
        UpdatePresetButtons()
    End Sub

    Private Function IndexOfName(name As String) As Integer
        Return _presets.FindIndex(Function(p) PrunePresetStore.SameName(p.Name, name))
    End Function

    Private Sub OnPresetPicked()
        If _quiet Then Return
        Dim at = _presetCombo.SelectedIndex
        If at >= 0 AndAlso at < _presets.Count Then ShowRules(_presets(at))
        UpdatePresetButtons()
    End Sub

    Private Sub UpdatePresetButtons()
        Dim name = If(_presetCombo.Text, "").Trim()
        Dim at = IndexOfName(name)
        _saveBtn.IsEnabled = name <> "" AndAlso (at < 0 OrElse at >= _builtInCount)
        _deleteBtn.IsEnabled = at >= _builtInCount
        _saveBtn.ToolTip = If(at >= 0 AndAlso at < _builtInCount, L("shell_prune_builtin_readonly"), Nothing)
        ToolTipService.SetShowOnDisabled(_saveBtn, True)
    End Sub

    Private Sub SavePreset()
        Dim rules = Me.Rules()
        If IndexOfName(rules.Name) >= 0 AndAlso
           WpfShellDialogs.Ask(OwnerHandle(), DestructiveDialogs.ReplacePrunePreset(_dict, rules.Name)) <> 0 Then Return
        Try
            PrunePresetStore.Save(rules)
        Catch ex As Exception
            Report(ex)
            Return
        End Try
        ReloadPresets(rules.Name)
    End Sub

    Private Sub DeletePreset()
        Dim name = If(_presetCombo.Text, "").Trim()
        If WpfShellDialogs.Ask(OwnerHandle(), DestructiveDialogs.DeletePrunePreset(_dict, name)) <> 0 Then Return
        Try
            PrunePresetStore.Delete(name)
        Catch ex As Exception
            Report(ex)
            Return
        End Try
        ReloadPresets("")
    End Sub

    Private Sub Report(ex As Exception)
        ShellLog.Write("prune presets", ex)
        WpfShellDialogs.Notice(OwnerHandle(), L("shell_prune_mode"),
                               Localization.Format(L("shell_prune_preset_error_fmt"), Problems.Cause(ex)))
    End Sub

End Class
