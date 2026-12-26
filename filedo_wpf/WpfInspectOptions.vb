Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Windows
Imports System.Windows.Controls
Imports Sza.UiKit.Theme

' Step 2 options panel for the Files, sizes & checksums job page (FILEDO-0305, FILEDO-0781).
' Drives the existing read-only `list`, `sizes`, `hash`, `find-text`, and `text-info` CLI verbs.
Public NotInheritable Class WpfInspectOptionsPanel
    Inherits StackPanel

    Public Event Changed()
    Public Event ModeChanged()

    Private Shared ReadOnly SortTokens As String() = {"name", "size", "mtime"}
    Private Shared ReadOnly OrderTokens As String() = {"", "asc", "desc"}
    Private Shared ReadOnly AlgoTokens As String() = {"sha256", "sha1", "md5"}
    Private Shared ReadOnly AlgoLabels As String() = {"SHA-256", "SHA-1", "MD5"}
    Private Shared ReadOnly EncodingTokens As String() = {
        "", "utf-8", "utf-16le", "utf-16be", "windows-1251", "windows-1252", "iso-8859-1", "cp866", "koi8-r"
    }
    Private Shared ReadOnly EncodingLabels As String() = {
        "", "UTF-8", "UTF-16 LE", "UTF-16 BE", "Windows-1251", "Windows-1252", "ISO-8859-1", "CP866", "KOI8-R"
    }
    Private Shared ReadOnly TextShowTokens As String() = {"all", "issues", "mixed"}
    Private Shared ReadOnly DataFormatTokens As String() = {"", "json", "jsonl", "xml", "ini"}

    Private ReadOnly _dict As Dictionary(Of String, String)
    Private ReadOnly _ownerProvider As Func(Of IntPtr)
    Private _suspendEvents As Boolean = False

    ' Mode selector
    Private _modeListRadio As RadioButton
    Private _modeSizesRadio As RadioButton
    Private _modeHashRadio As RadioButton
    Private _modeFindTextRadio As RadioButton
    Private _modeTextInfoRadio As RadioButton
    Private _modeDataRadio As RadioButton

    ' Data mode controls (FILEDO-1337)
    Private _dataPanel As StackPanel
    Private _dataFormatCombo As ComboBox
    Private _dataEncodingCombo As ComboBox

    ' List mode controls
    Private _listPanel As StackPanel
    Private _listNameBox As TextBox
    Private _listNewerBox As TextBox
    Private _listOlderBox As TextBox
    Private _listMinSizeBox As TextBox
    Private _listMaxSizeBox As TextBox
    Private _listSortCombo As ComboBox
    Private _listOrderCombo As ComboBox
    Private _listLimitBox As TextBox
    Private _listDepthBox As TextBox

    ' Sizes mode controls
    Private _sizesPanel As StackPanel
    Private _sizesDepthBox As TextBox
    Private _sizesLimitBox As TextBox

    ' Hash mode controls
    Private _hashPanel As StackPanel
    Private _hashAlgoCombo As ComboBox
    Private _hashComputeRadio As RadioButton
    Private _hashExpectRadio As RadioButton
    Private _hashCheckRadio As RadioButton
    Private _hashWriteRadio As RadioButton
    Private _hashExpectRow As StackPanel
    Private _hashExpectBox As TextBox
    Private _hashFileRow As StackPanel
    Private _hashFileLabel As TextBlock
    Private _hashFileBox As TextBox
    Private _hashFileBrowseBtn As Button
    Private _hashForceCheck As CheckBox

    ' Find text mode controls
    Private _findTextPanel As StackPanel
    Private _findPatternBox As TextBox
    Private _findIgnoreCaseCheck As CheckBox
    Private _findRegexCheck As CheckBox
    Private _findFilesOnlyCheck As CheckBox
    Private _findNameBox As TextBox
    Private _findDepthBox As TextBox
    Private _findMaxMatchesBox As TextBox
    Private _findEncodingCombo As ComboBox

    ' Text info mode controls
    Private _textInfoPanel As StackPanel
    Private _textShowCombo As ComboBox
    Private _textIncludeBinaryCheck As CheckBox
    Private _textNameBox As TextBox
    Private _textDepthBox As TextBox
    Private _textLimitBox As TextBox
    Private _textEncodingCombo As ComboBox

    Public Sub New(Optional ownerProvider As Func(Of IntPtr) = Nothing)
        _dict = Localization.GetDict(ShellSettings.Language())
        _ownerProvider = ownerProvider
        Orientation = Orientation.Vertical
        Margin = New Thickness(0, 2, 0, 4)
        Visibility = Visibility.Collapsed
        UseLayoutRounding = True
        BuildContent()
    End Sub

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
        Dim modeRow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 6)}
        _modeListRadio = WpfControlKit.MakeRadioButton(L("shell_inspect_mode_list"), "inspect_mode")
        _modeSizesRadio = WpfControlKit.MakeRadioButton(L("shell_inspect_mode_sizes"), "inspect_mode")
        _modeHashRadio = WpfControlKit.MakeRadioButton(L("shell_inspect_mode_hash"), "inspect_mode")
        _modeFindTextRadio = WpfControlKit.MakeRadioButton(L("shell_inspect_mode_find_text"), "inspect_mode")
        _modeTextInfoRadio = WpfControlKit.MakeRadioButton(L("shell_inspect_mode_text_info"), "inspect_mode")
        _modeDataRadio = WpfControlKit.MakeRadioButton(L("shell_inspect_mode_data"), "inspect_mode")
        _modeListRadio.IsChecked = True
        AddHandler _modeDataRadio.Checked, Sub() OnModeChanged()
        AddHandler _modeListRadio.Checked, Sub() OnModeChanged()
        AddHandler _modeSizesRadio.Checked, Sub() OnModeChanged()
        AddHandler _modeHashRadio.Checked, Sub() OnModeChanged()
        AddHandler _modeFindTextRadio.Checked, Sub() OnModeChanged()
        AddHandler _modeTextInfoRadio.Checked, Sub() OnModeChanged()
        modeRow.Children.Add(_modeListRadio)
        modeRow.Children.Add(_modeSizesRadio)
        modeRow.Children.Add(_modeHashRadio)
        modeRow.Children.Add(_modeFindTextRadio)
        modeRow.Children.Add(_modeTextInfoRadio)
        modeRow.Children.Add(_modeDataRadio)

        BuildListSection()
        BuildSizesSection()
        BuildHashSection()
        BuildFindTextSection()
        BuildTextInfoSection()
        BuildDataSection()

        Children.Add(modeLabel)
        Children.Add(modeRow)
        Children.Add(_listPanel)
        Children.Add(_sizesPanel)
        Children.Add(_hashPanel)
        Children.Add(_findTextPanel)
        Children.Add(_textInfoPanel)
        Children.Add(_dataPanel)

        ApplyVisibility()
    End Sub

    Private Sub BuildListSection()
        _listPanel = New StackPanel() With {.Orientation = Orientation.Vertical}
        Dim note = WpfControlKit.MakeLabel(L("shell_inspect_list_note"), "TextMuted")
        note.Margin = New Thickness(0, 0, 0, 6)
        _listPanel.Children.Add(note)

        Dim nameRow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        _listNameBox = MakeLabeledBox(nameRow, "shell_inspect_name_pattern", 220)
        _listNameBox.ToolTip = L("shell_inspect_name_hint")
        _listPanel.Children.Add(nameRow)

        Dim filterRow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        _listNewerBox = MakeLabeledBox(filterRow, "shell_inspect_newer", 120)
        _listOlderBox = MakeLabeledBox(filterRow, "shell_inspect_older", 120)
        _listMinSizeBox = MakeLabeledBox(filterRow, "shell_inspect_min_size", 110)
        _listMaxSizeBox = MakeLabeledBox(filterRow, "shell_inspect_max_size", 110)
        _listPanel.Children.Add(filterRow)

        Dim sortRow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        Dim sortLbl = WpfControlKit.MakeLabel(L("shell_inspect_sort"))
        sortLbl.VerticalAlignment = VerticalAlignment.Center
        sortLbl.Margin = New Thickness(0, 2, 6, 2)
        _listSortCombo = WpfControlKit.MakeComboBox(L("shell_inspect_sort"), editable:=False, width:=150)
        _listSortCombo.Margin = New Thickness(0, 2, 16, 2)
        _listSortCombo.Items.Add(L("shell_inspect_sort_name"))
        _listSortCombo.Items.Add(L("shell_inspect_sort_size"))
        _listSortCombo.Items.Add(L("shell_inspect_sort_mtime"))
        _listSortCombo.SelectedIndex = 0
        AddHandler _listSortCombo.SelectionChanged, Sub() Raise()

        Dim ordLbl = WpfControlKit.MakeLabel(L("shell_inspect_order"))
        ordLbl.VerticalAlignment = VerticalAlignment.Center
        ordLbl.Margin = New Thickness(0, 2, 6, 2)
        _listOrderCombo = WpfControlKit.MakeComboBox(L("shell_inspect_order"), editable:=False, width:=150)
        _listOrderCombo.Margin = New Thickness(0, 2, 16, 2)
        _listOrderCombo.Items.Add(L("shell_inspect_order_default"))
        _listOrderCombo.Items.Add(L("shell_inspect_order_asc"))
        _listOrderCombo.Items.Add(L("shell_inspect_order_desc"))
        _listOrderCombo.SelectedIndex = 0
        AddHandler _listOrderCombo.SelectionChanged, Sub() Raise()

        sortRow.Children.Add(sortLbl)
        sortRow.Children.Add(_listSortCombo)
        sortRow.Children.Add(ordLbl)
        sortRow.Children.Add(_listOrderCombo)
        _listPanel.Children.Add(sortRow)

        Dim limitRow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        _listLimitBox = MakeLabeledBox(limitRow, "shell_inspect_limit", 90)
        _listDepthBox = MakeLabeledBox(limitRow, "shell_inspect_depth", 90)
        _listPanel.Children.Add(limitRow)

        Dim hint = WpfControlKit.MakeLabel(L("shell_inspect_filters_hint"), "TextMuted")
        hint.Margin = New Thickness(0, 2, 0, 2)
        _listPanel.Children.Add(hint)
    End Sub

    Private Sub BuildSizesSection()
        _sizesPanel = New StackPanel() With {.Orientation = Orientation.Vertical, .Visibility = Visibility.Collapsed}
        Dim note = WpfControlKit.MakeLabel(L("shell_inspect_sizes_note"), "TextMuted")
        note.Margin = New Thickness(0, 0, 0, 6)
        _sizesPanel.Children.Add(note)

        Dim row As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        _sizesDepthBox = MakeLabeledBox(row, "shell_inspect_depth", 90)
        _sizesLimitBox = MakeLabeledBox(row, "shell_inspect_top_folders", 90)
        _sizesPanel.Children.Add(row)
    End Sub

    Private Sub BuildHashSection()
        _hashPanel = New StackPanel() With {.Orientation = Orientation.Vertical, .Visibility = Visibility.Collapsed}
        Dim note = WpfControlKit.MakeLabel(L("shell_inspect_hash_note"), "TextMuted")
        note.Margin = New Thickness(0, 0, 0, 6)
        _hashPanel.Children.Add(note)

        Dim algoRow As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 6)}
        Dim algoLbl = WpfControlKit.MakeLabel(L("shell_inspect_hash_algo"))
        algoLbl.VerticalAlignment = VerticalAlignment.Center
        algoLbl.Margin = New Thickness(0, 0, 8, 0)
        _hashAlgoCombo = WpfControlKit.MakeComboBox(L("shell_inspect_hash_algo"), editable:=False, width:=140)
        For Each label In AlgoLabels
            _hashAlgoCombo.Items.Add(label)
        Next
        _hashAlgoCombo.SelectedIndex = 0
        AddHandler _hashAlgoCombo.SelectionChanged, Sub() Raise()
        algoRow.Children.Add(algoLbl)
        algoRow.Children.Add(_hashAlgoCombo)
        _hashPanel.Children.Add(algoRow)

        Dim actRow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 6)}
        _hashComputeRadio = WpfControlKit.MakeRadioButton(L("shell_inspect_hash_compute"), "inspect_hash_action")
        _hashExpectRadio = WpfControlKit.MakeRadioButton(L("shell_inspect_hash_expect"), "inspect_hash_action")
        _hashCheckRadio = WpfControlKit.MakeRadioButton(L("shell_inspect_hash_check"), "inspect_hash_action")
        _hashWriteRadio = WpfControlKit.MakeRadioButton(L("shell_inspect_hash_write"), "inspect_hash_action")
        _hashComputeRadio.IsChecked = True
        AddHandler _hashComputeRadio.Checked, Sub() OnHashActionChanged()
        AddHandler _hashExpectRadio.Checked, Sub() OnHashActionChanged()
        AddHandler _hashCheckRadio.Checked, Sub() OnHashActionChanged()
        AddHandler _hashWriteRadio.Checked, Sub() OnHashActionChanged()
        actRow.Children.Add(_hashComputeRadio)
        actRow.Children.Add(_hashExpectRadio)
        actRow.Children.Add(_hashCheckRadio)
        actRow.Children.Add(_hashWriteRadio)
        _hashPanel.Children.Add(actRow)

        _hashExpectRow = New StackPanel() With {.Orientation = Orientation.Vertical, .Visibility = Visibility.Collapsed}
        Dim expLbl = WpfControlKit.MakeLabel(L("shell_inspect_hash_expect_lbl"))
        _hashExpectBox = WpfControlKit.MakeMonoTextBox(L("shell_inspect_hash_expect_lbl"))
        _hashExpectBox.Margin = New Thickness(0, 2, 0, 4)
        AddHandler _hashExpectBox.TextChanged, Sub() Raise()
        _hashExpectRow.Children.Add(expLbl)
        _hashExpectRow.Children.Add(_hashExpectBox)
        _hashPanel.Children.Add(_hashExpectRow)

        _hashFileRow = New StackPanel() With {.Orientation = Orientation.Vertical, .Visibility = Visibility.Collapsed}
        _hashFileLabel = WpfControlKit.MakeLabel(L("shell_inspect_hash_check_lbl"))
        Dim fileGrid As New Grid() With {.Margin = New Thickness(0, 2, 0, 4)}
        fileGrid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        fileGrid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        _hashFileBox = WpfControlKit.MakeTextBox(L("shell_inspect_hash_check_lbl"))
        _hashFileBox.Margin = New Thickness(0, 0, 8, 0)
        AddHandler _hashFileBox.TextChanged, Sub() Raise()
        _hashFileBrowseBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_browse_file"), "action.choose-file", Nothing, New Thickness(0))
        AddHandler _hashFileBrowseBtn.Click, AddressOf BrowseHashFile_Click
        Grid.SetColumn(_hashFileBox, 0)
        Grid.SetColumn(_hashFileBrowseBtn, 1)
        fileGrid.Children.Add(_hashFileBox)
        fileGrid.Children.Add(_hashFileBrowseBtn)

        _hashForceCheck = WpfControlKit.MakeCheckBox(L("shell_inspect_hash_force"), New Thickness(0, 4, 0, 2))
        AddHandler _hashForceCheck.Checked, Sub() Raise()
        AddHandler _hashForceCheck.Unchecked, Sub() Raise()

        _hashFileRow.Children.Add(_hashFileLabel)
        _hashFileRow.Children.Add(fileGrid)
        _hashFileRow.Children.Add(_hashForceCheck)
        _hashPanel.Children.Add(_hashFileRow)
    End Sub

    Private Sub BuildFindTextSection()
        _findTextPanel = New StackPanel() With {.Orientation = Orientation.Vertical, .Visibility = Visibility.Collapsed}
        Dim note = WpfControlKit.MakeLabel(L("shell_inspect_find_note"), "TextMuted")
        note.Margin = New Thickness(0, 0, 0, 6)
        _findTextPanel.Children.Add(note)

        Dim patRow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        _findPatternBox = MakeLabeledBox(patRow, "shell_inspect_find_pattern", 220)
        _findPatternBox.ToolTip = L("shell_inspect_find_pattern_hint")
        _findIgnoreCaseCheck = WpfControlKit.MakeCheckBox(L("shell_inspect_find_ignore_case"), New Thickness(0, 4, 14, 2))
        _findIgnoreCaseCheck.IsChecked = True
        _findRegexCheck = WpfControlKit.MakeCheckBox(L("shell_inspect_find_regex"), New Thickness(0, 4, 14, 2))
        _findFilesOnlyCheck = WpfControlKit.MakeCheckBox(L("shell_inspect_find_files_only"), New Thickness(0, 4, 0, 2))
        AddHandler _findIgnoreCaseCheck.Checked, Sub() Raise()
        AddHandler _findIgnoreCaseCheck.Unchecked, Sub() Raise()
        AddHandler _findRegexCheck.Checked, Sub() Raise()
        AddHandler _findRegexCheck.Unchecked, Sub() Raise()
        AddHandler _findFilesOnlyCheck.Checked, Sub() Raise()
        AddHandler _findFilesOnlyCheck.Unchecked, Sub() Raise()
        patRow.Children.Add(_findIgnoreCaseCheck)
        patRow.Children.Add(_findRegexCheck)
        patRow.Children.Add(_findFilesOnlyCheck)
        _findTextPanel.Children.Add(patRow)

        Dim filterRow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        _findNameBox = MakeLabeledBox(filterRow, "shell_inspect_name_pattern", 150)
        _findNameBox.ToolTip = L("shell_inspect_name_hint")
        _findDepthBox = MakeLabeledBox(filterRow, "shell_inspect_depth", 65)
        _findMaxMatchesBox = MakeLabeledBox(filterRow, "shell_inspect_find_max_matches", 70)
        Dim encLbl = WpfControlKit.MakeLabel(L("shell_inspect_encoding"))
        encLbl.VerticalAlignment = VerticalAlignment.Center
        encLbl.Margin = New Thickness(0, 2, 6, 2)
        _findEncodingCombo = MakeEncodingCombo()
        filterRow.Children.Add(encLbl)
        filterRow.Children.Add(_findEncodingCombo)
        _findTextPanel.Children.Add(filterRow)

        Dim hint = WpfControlKit.MakeLabel(L("shell_inspect_find_hint"), "TextMuted")
        hint.Margin = New Thickness(0, 2, 0, 2)
        _findTextPanel.Children.Add(hint)
    End Sub

    Private Sub BuildTextInfoSection()
        _textInfoPanel = New StackPanel() With {.Orientation = Orientation.Vertical, .Visibility = Visibility.Collapsed}
        Dim note = WpfControlKit.MakeLabel(L("shell_inspect_text_info_note"), "TextMuted")
        note.Margin = New Thickness(0, 0, 0, 6)
        _textInfoPanel.Children.Add(note)

        Dim showRow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        Dim showLbl = WpfControlKit.MakeLabel(L("shell_inspect_text_show"))
        showLbl.VerticalAlignment = VerticalAlignment.Center
        showLbl.Margin = New Thickness(0, 2, 6, 2)
        _textShowCombo = WpfControlKit.MakeComboBox(L("shell_inspect_text_show"), editable:=False, width:=220)
        _textShowCombo.Margin = New Thickness(0, 2, 16, 2)
        _textShowCombo.Items.Add(L("shell_inspect_text_show_all"))
        _textShowCombo.Items.Add(L("shell_inspect_text_show_issues"))
        _textShowCombo.Items.Add(L("shell_inspect_text_show_mixed"))
        _textShowCombo.SelectedIndex = 0
        AddHandler _textShowCombo.SelectionChanged, Sub() OnTextShowChanged()

        _textIncludeBinaryCheck = WpfControlKit.MakeCheckBox(L("shell_inspect_text_include_binary"), New Thickness(0, 4, 0, 2))
        AddHandler _textIncludeBinaryCheck.Checked, Sub() Raise()
        AddHandler _textIncludeBinaryCheck.Unchecked, Sub() Raise()
        showRow.Children.Add(showLbl)
        showRow.Children.Add(_textShowCombo)
        showRow.Children.Add(_textIncludeBinaryCheck)
        _textInfoPanel.Children.Add(showRow)

        Dim filterRow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        _textNameBox = MakeLabeledBox(filterRow, "shell_inspect_name_pattern", 170)
        _textNameBox.ToolTip = L("shell_inspect_name_hint")
        _textDepthBox = MakeLabeledBox(filterRow, "shell_inspect_depth", 75)
        _textLimitBox = MakeLabeledBox(filterRow, "shell_inspect_limit", 75)
        Dim encLbl = WpfControlKit.MakeLabel(L("shell_inspect_encoding"))
        encLbl.VerticalAlignment = VerticalAlignment.Center
        encLbl.Margin = New Thickness(0, 2, 6, 2)
        _textEncodingCombo = MakeEncodingCombo()
        filterRow.Children.Add(encLbl)
        filterRow.Children.Add(_textEncodingCombo)
        _textInfoPanel.Children.Add(filterRow)
    End Sub

    Private Sub BuildDataSection()
        _dataPanel = New StackPanel() With {.Orientation = Orientation.Vertical, .Visibility = Visibility.Collapsed}
        Dim note = WpfControlKit.MakeLabel(L("shell_inspect_data_note"), "TextMuted")
        note.Margin = New Thickness(0, 0, 0, 6)
        _dataPanel.Children.Add(note)

        Dim row As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        Dim fmtLbl = WpfControlKit.MakeLabel(L("shell_inspect_data_format"))
        fmtLbl.VerticalAlignment = VerticalAlignment.Center
        fmtLbl.Margin = New Thickness(0, 2, 6, 2)
        _dataFormatCombo = WpfControlKit.MakeComboBox(L("shell_inspect_data_format"), editable:=False, width:=150)
        _dataFormatCombo.Margin = New Thickness(0, 2, 16, 2)
        _dataFormatCombo.Items.Add(L("shell_inspect_encoding_auto"))
        For i = 1 To DataFormatTokens.Length - 1
            _dataFormatCombo.Items.Add(DataFormatTokens(i).ToUpperInvariant())
        Next
        _dataFormatCombo.SelectedIndex = 0
        AddHandler _dataFormatCombo.SelectionChanged, Sub() Raise()

        Dim encLbl = WpfControlKit.MakeLabel(L("shell_inspect_encoding"))
        encLbl.VerticalAlignment = VerticalAlignment.Center
        encLbl.Margin = New Thickness(0, 2, 6, 2)
        _dataEncodingCombo = MakeEncodingCombo()
        row.Children.Add(fmtLbl)
        row.Children.Add(_dataFormatCombo)
        row.Children.Add(encLbl)
        row.Children.Add(_dataEncodingCombo)
        _dataPanel.Children.Add(row)
    End Sub

    Private Function SelectedDataFormat() As String
        Dim idx = Math.Max(0, _dataFormatCombo.SelectedIndex)
        Return If(idx < DataFormatTokens.Length, DataFormatTokens(idx), "")
    End Function

    ' The preview's own line; the size and format refusals are judged before the run.
    Private Function DataRequest(target As String) As PreviewRequest
        Dim length As Long = 0
        Try
            Dim info As New IO.FileInfo(If(TargetPath.Resolve(target), target))
            If info.Exists Then length = info.Length
        Catch ex As Exception
            ShellLog.Info("preview size not read: " & ex.GetType().Name)
        End Try
        Return StructuredPreview.Request(target, length, SelectedDataFormat(), SelectedEncoding(_dataEncodingCombo))
    End Function

    Private Function DataBlockReasonKey(target As String) As String
        If String.IsNullOrWhiteSpace(target) Then Return ""
        If IO.Directory.Exists(If(TargetPath.Resolve(target), target)) Then Return "shell_inspect_data_need_file"
        Dim refusal = DataRequest(target).Refusal
        If refusal Is Nothing Then Return ""
        Return If(refusal.Kind = PreviewRefusalKind.TooLarge, "preview_refusal_toolarge", "preview_refusal_unknown")
    End Function

    Private Function MakeEncodingCombo() As ComboBox
        Dim combo = WpfControlKit.MakeComboBox(L("shell_inspect_encoding"), editable:=False, width:=150)
        combo.Margin = New Thickness(0, 2, 16, 2)
        combo.Items.Add(L("shell_inspect_encoding_auto"))
        For i = 1 To EncodingLabels.Length - 1
            combo.Items.Add(EncodingLabels(i))
        Next
        combo.SelectedIndex = 0
        AddHandler combo.SelectionChanged, Sub() Raise()
        Return combo
    End Function

    Private Sub OnTextShowChanged()
        If _suspendEvents Then Return
        ApplyVisibility()
        RaiseEvent Changed()
    End Sub

    Private Function MakeLabeledBox(container As WrapPanel, labelKey As String, width As Double) As TextBox
        Dim lbl = WpfControlKit.MakeLabel(L(labelKey))
        lbl.VerticalAlignment = VerticalAlignment.Center
        lbl.Margin = New Thickness(0, 2, 6, 2)
        Dim box = WpfControlKit.MakeTextBox(L(labelKey), width)
        box.Margin = New Thickness(0, 2, 16, 2)
        AddHandler box.TextChanged, Sub() Raise()
        container.Children.Add(lbl)
        container.Children.Add(box)
        Return box
    End Function

    Private Sub BrowseHashFile_Click(sender As Object, e As RoutedEventArgs)
        Dim picked = ""
        Dim filter = DiskCommands.FileFilter(L("shell_inspect_list_filter"), "*.sha256;*.sha1;*.md5;*.txt", L("vd_filter_all"))
        If IsHashWriteMode Then
            If WpfUiHelpers.SaveFile(OwnerHandle(), L("shell_inspect_hash_write_lbl"), filter, _hashFileBox.Text, picked) Then
                _hashFileBox.Text = picked
            End If
        Else
            If WpfUiHelpers.ChooseFile(OwnerHandle(), L("shell_inspect_hash_check_lbl"), filter, ShellSettings.DestinationRole, _hashFileBox.Text, picked) Then
                _hashFileBox.Text = picked
            End If
        End If
    End Sub

    Private Sub OnModeChanged()
        If _suspendEvents Then Return
        ApplyVisibility()
        RaiseEvent ModeChanged()
        RaiseEvent Changed()
    End Sub

    Private Sub OnHashActionChanged()
        If _suspendEvents Then Return
        ApplyVisibility()
        RaiseEvent ModeChanged()
        RaiseEvent Changed()
    End Sub

    Private Sub Raise()
        If _suspendEvents Then Return
        ApplyValidationHighlights()
        RaiseEvent Changed()
    End Sub

    Private Sub ApplyVisibility()
        Dim mode = ActiveVerb
        _listPanel.Visibility = If(mode = "list", Visibility.Visible, Visibility.Collapsed)
        _sizesPanel.Visibility = If(mode = "sizes", Visibility.Visible, Visibility.Collapsed)
        _hashPanel.Visibility = If(mode = "hash", Visibility.Visible, Visibility.Collapsed)
        _findTextPanel.Visibility = If(mode = "find-text", Visibility.Visible, Visibility.Collapsed)
        _textInfoPanel.Visibility = If(mode = "text-info", Visibility.Visible, Visibility.Collapsed)
        _dataPanel.Visibility = If(mode = "data", Visibility.Visible, Visibility.Collapsed)

        Dim exp = _hashExpectRadio.IsChecked.GetValueOrDefault()
        Dim chk = _hashCheckRadio.IsChecked.GetValueOrDefault()
        Dim wrt = _hashWriteRadio.IsChecked.GetValueOrDefault()
        _hashExpectRow.Visibility = If(exp, Visibility.Visible, Visibility.Collapsed)
        _hashFileRow.Visibility = If(chk OrElse wrt, Visibility.Visible, Visibility.Collapsed)
        _hashForceCheck.Visibility = If(wrt, Visibility.Visible, Visibility.Collapsed)
        _hashFileLabel.Text = If(wrt, L("shell_inspect_hash_write_lbl"), L("shell_inspect_hash_check_lbl"))
        WpfControlKit.UpdateGlyphButtonText(_hashFileBrowseBtn,
                                            If(wrt, L("shell_btn_browse"), L("shell_btn_browse_file")),
                                            If(wrt, "action.save", "action.choose-file"))
        System.Windows.Automation.AutomationProperties.SetName(_hashFileBox, _hashFileLabel.Text)
        If _textIncludeBinaryCheck IsNot Nothing AndAlso _textShowCombo IsNot Nothing Then
            _textIncludeBinaryCheck.IsEnabled = (_textShowCombo.SelectedIndex <= 0)
        End If
        ApplyValidationHighlights()
    End Sub

    Private Sub ApplyValidationHighlights()
        Dim badListLimit = Not IsNonNegIntOrEmpty(_listLimitBox.Text)
        Dim badListDepth = Not IsNonNegIntOrEmpty(_listDepthBox.Text)
        Dim badSizesDepth = Not IsPosIntOrEmpty(_sizesDepthBox.Text)
        Dim badSizesLimit = Not IsNonNegIntOrEmpty(_sizesLimitBox.Text)
        Dim badExpect = _hashExpectRadio.IsChecked.GetValueOrDefault() AndAlso
                        _hashExpectBox.Text.Trim() <> "" AndAlso
                        Not IsValidExpectedHash(_hashExpectBox.Text.Trim(), SelectedAlgo())
        Dim badFindDepth = Not IsNonNegIntOrEmpty(_findDepthBox.Text)
        Dim badFindMaxMatches = Not IsNonNegIntOrEmpty(_findMaxMatchesBox.Text)
        Dim badTextDepth = Not IsNonNegIntOrEmpty(_textDepthBox.Text)
        Dim badTextLimit = Not IsNonNegIntOrEmpty(_textLimitBox.Text)

        SetBoxTone(_listLimitBox, badListLimit)
        SetBoxTone(_listDepthBox, badListDepth)
        SetBoxTone(_sizesDepthBox, badSizesDepth)
        SetBoxTone(_sizesLimitBox, badSizesLimit)
        SetBoxTone(_hashExpectBox, badExpect)
        SetBoxTone(_findDepthBox, badFindDepth)
        SetBoxTone(_findMaxMatchesBox, badFindMaxMatches)
        SetBoxTone(_textDepthBox, badTextDepth)
        SetBoxTone(_textLimitBox, badTextLimit)
    End Sub

    Private Shared Sub SetBoxTone(box As TextBox, isError As Boolean)
        box.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key(If(isError, "Danger", "TextPrimary")))
    End Sub

    Public ReadOnly Property ActiveVerb As String
        Get
            If _modeSizesRadio IsNot Nothing AndAlso _modeSizesRadio.IsChecked.GetValueOrDefault() Then Return "sizes"
            If _modeHashRadio IsNot Nothing AndAlso _modeHashRadio.IsChecked.GetValueOrDefault() Then Return "hash"
            If _modeFindTextRadio IsNot Nothing AndAlso _modeFindTextRadio.IsChecked.GetValueOrDefault() Then Return "find-text"
            If _modeTextInfoRadio IsNot Nothing AndAlso _modeTextInfoRadio.IsChecked.GetValueOrDefault() Then Return "text-info"
            If _modeDataRadio IsNot Nothing AndAlso _modeDataRadio.IsChecked.GetValueOrDefault() Then Return "data"
            Return "list"
        End Get
    End Property

    Public ReadOnly Property AcceptsFileTarget As Boolean
        Get
            Dim v = ActiveVerb
            Return v = "hash" OrElse v = "find-text" OrElse v = "text-info" OrElse v = "data"
        End Get
    End Property

    Public ReadOnly Property IsHashMode As Boolean
        Get
            Return ActiveVerb = "hash"
        End Get
    End Property

    Public ReadOnly Property IsHashWriteMode As Boolean
        Get
            Return IsHashMode AndAlso _hashWriteRadio IsNot Nothing AndAlso _hashWriteRadio.IsChecked.GetValueOrDefault()
        End Get
    End Property

    Public ReadOnly Property IsHashCheckMode As Boolean
        Get
            Return IsHashMode AndAlso _hashCheckRadio IsNot Nothing AndAlso _hashCheckRadio.IsChecked.GetValueOrDefault()
        End Get
    End Property

    Private Function SelectedAlgo() As String
        Dim idx = If(_hashAlgoCombo Is Nothing, 0, Math.Max(0, _hashAlgoCombo.SelectedIndex))
        If idx >= AlgoTokens.Length Then idx = 0
        Return AlgoTokens(idx)
    End Function

    Private Shared Function SelectedEncoding(combo As ComboBox) As String
        Dim idx = If(combo Is Nothing, 0, Math.Max(0, combo.SelectedIndex))
        If idx >= EncodingTokens.Length Then idx = 0
        Return EncodingTokens(idx)
    End Function

    Public Function HasRefusedPath() As Boolean
        If Not IsHashMode Then Return False
        If Not (IsHashCheckMode OrElse IsHashWriteMode) Then Return False
        Dim raw = _hashFileBox.Text.Trim()
        If raw = "" Then Return False
        Return TargetPath.Resolve(raw) Is Nothing
    End Function

    Public Function BlockReasonKey(Optional target As String = "") As String
        Select Case ActiveVerb
            Case "data"
                Return DataBlockReasonKey(target)
            Case "list"
                If Not IsNonNegIntOrEmpty(_listLimitBox.Text) OrElse Not IsNonNegIntOrEmpty(_listDepthBox.Text) Then
                    Return "shell_bad_number"
                End If
            Case "sizes"
                If Not IsPosIntOrEmpty(_sizesDepthBox.Text) Then Return "shell_inspect_bad_depth"
                If Not IsNonNegIntOrEmpty(_sizesLimitBox.Text) Then Return "shell_bad_number"
            Case "hash"
                If _hashExpectRadio.IsChecked.GetValueOrDefault() Then
                    Dim exp = _hashExpectBox.Text.Trim()
                    If exp = "" Then Return "shell_inspect_need_expect"
                    If Not IsValidExpectedHash(exp, SelectedAlgo()) Then Return "shell_inspect_bad_expect"
                ElseIf IsHashCheckMode Then
                    If _hashFileBox.Text.Trim() = "" Then Return "shell_inspect_need_check_file"
                ElseIf IsHashWriteMode Then
                    If _hashFileBox.Text.Trim() = "" Then Return "shell_inspect_need_write_file"
                End If
            Case "find-text"
                If String.IsNullOrEmpty(_findPatternBox.Text) Then Return "shell_inspect_need_pattern"
                If Not IsNonNegIntOrEmpty(_findDepthBox.Text) OrElse Not IsNonNegIntOrEmpty(_findMaxMatchesBox.Text) Then
                    Return "shell_bad_number"
                End If
            Case "text-info"
                If Not IsNonNegIntOrEmpty(_textDepthBox.Text) OrElse Not IsNonNegIntOrEmpty(_textLimitBox.Text) Then
                    Return "shell_bad_number"
                End If
        End Select
        Return ""
    End Function

    Public Function ToArgs(target As String) As List(Of String)
        Dim args As New List(Of String)()
        Dim verb = ActiveVerb
        If verb = "data" AndAlso Not String.IsNullOrEmpty(target) Then
            ' A refused file is blocked on the page; the CLI refuses it as well.
            Return If(DataRequest(target).Args, New List(Of String) From {"data", "get", target, "", "--json"})
        End If
        args.Add(verb)
        If Not String.IsNullOrEmpty(target) Then args.Add(target)

        Select Case verb
            Case "list"
                Dim pat = _listNameBox.Text.Trim()
                If pat <> "" Then
                    args.Add("--name")
                    args.Add(pat)
                End If
                Dim newer = _listNewerBox.Text.Trim()
                If newer <> "" Then
                    args.Add("--newer")
                    args.Add(newer)
                End If
                Dim older = _listOlderBox.Text.Trim()
                If older <> "" Then
                    args.Add("--older")
                    args.Add(older)
                End If
                Dim minSz = _listMinSizeBox.Text.Trim()
                If minSz <> "" Then
                    args.Add("--min-size")
                    args.Add(minSz)
                End If
                Dim maxSz = _listMaxSizeBox.Text.Trim()
                If maxSz <> "" Then
                    args.Add("--max-size")
                    args.Add(maxSz)
                End If
                Dim sortIdx = Math.Max(0, _listSortCombo.SelectedIndex)
                Dim sortTok = If(sortIdx < SortTokens.Length, SortTokens(sortIdx), "name")
                If sortTok <> "name" Then
                    args.Add("--sort")
                    args.Add(sortTok)
                End If
                Dim ordIdx = Math.Max(0, _listOrderCombo.SelectedIndex)
                Dim ordTok = If(ordIdx < OrderTokens.Length, OrderTokens(ordIdx), "")
                If ordTok = "asc" Then
                    args.Add("--asc")
                ElseIf ordTok = "desc" Then
                    args.Add("--desc")
                End If
                Dim lim = _listLimitBox.Text.Trim()
                If lim <> "" Then
                    args.Add("--limit")
                    args.Add(lim)
                End If
                Dim dep = _listDepthBox.Text.Trim()
                If dep <> "" Then
                    args.Add("--depth")
                    args.Add(dep)
                End If

            Case "sizes"
                Dim dep = _sizesDepthBox.Text.Trim()
                If dep <> "" Then
                    args.Add("--depth")
                    args.Add(dep)
                End If
                Dim lim = _sizesLimitBox.Text.Trim()
                If lim <> "" Then
                    args.Add("--limit")
                    args.Add(lim)
                End If

            Case "hash"
                Dim algo = SelectedAlgo()
                If algo <> "sha256" Then
                    args.Add("--algo")
                    args.Add(algo)
                End If
                If _hashExpectRadio.IsChecked.GetValueOrDefault() Then
                    Dim exp = _hashExpectBox.Text.Trim()
                    If exp <> "" Then
                        args.Add("--expect")
                        args.Add(exp)
                    End If
                ElseIf IsHashCheckMode Then
                    Dim raw = _hashFileBox.Text.Trim()
                    Dim resolved = If(raw = "", "", If(TargetPath.Resolve(raw), raw))
                    If resolved <> "" Then
                        args.Add("--check")
                        args.Add(resolved)
                    End If
                ElseIf IsHashWriteMode Then
                    Dim raw = _hashFileBox.Text.Trim()
                    Dim resolved = If(raw = "", "", If(TargetPath.Resolve(raw), raw))
                    If resolved <> "" Then
                        args.Add("--write")
                        args.Add(resolved)
                    End If
                    If _hashForceCheck.IsChecked.GetValueOrDefault() Then
                        args.Add("--force")
                    End If
                End If

            Case "find-text"
                If Not String.IsNullOrEmpty(_findPatternBox.Text) Then
                    args.Add("--pattern")
                    args.Add(_findPatternBox.Text)
                End If
                If _findRegexCheck.IsChecked.GetValueOrDefault() Then args.Add("--regex")
                If _findIgnoreCaseCheck.IsChecked.GetValueOrDefault() Then args.Add("--ignore-case")
                If _findFilesOnlyCheck.IsChecked.GetValueOrDefault() Then args.Add("--files-only")
                Dim pat = _findNameBox.Text.Trim()
                If pat <> "" Then
                    args.Add("--name")
                    args.Add(pat)
                End If
                Dim dep = _findDepthBox.Text.Trim()
                If dep <> "" Then
                    args.Add("--depth")
                    args.Add(dep)
                End If
                Dim maxM = _findMaxMatchesBox.Text.Trim()
                If maxM <> "" Then
                    args.Add("--max-matches")
                    args.Add(maxM)
                End If
                Dim enc = SelectedEncoding(_findEncodingCombo)
                If enc <> "" Then
                    args.Add("--encoding")
                    args.Add(enc)
                End If

            Case "text-info"
                Select Case Math.Max(0, _textShowCombo.SelectedIndex)
                    Case 1 : args.Add("--only-issues")
                    Case 2 : args.Add("--only-mixed")
                    Case Else
                        If _textIncludeBinaryCheck.IsChecked.GetValueOrDefault() Then args.Add("--include-binary")
                End Select
                Dim pat = _textNameBox.Text.Trim()
                If pat <> "" Then
                    args.Add("--name")
                    args.Add(pat)
                End If
                Dim dep = _textDepthBox.Text.Trim()
                If dep <> "" Then
                    args.Add("--depth")
                    args.Add(dep)
                End If
                Dim lim = _textLimitBox.Text.Trim()
                If lim <> "" Then
                    args.Add("--limit")
                    args.Add(lim)
                End If
                Dim enc = SelectedEncoding(_textEncodingCombo)
                If enc <> "" Then
                    args.Add("--encoding")
                    args.Add(enc)
                End If
        End Select

        Return args
    End Function

    Public Sub Reset()
        _suspendEvents = True
        _modeListRadio.IsChecked = True
        _listNameBox.Text = ""
        _listNewerBox.Text = ""
        _listOlderBox.Text = ""
        _listMinSizeBox.Text = ""
        _listMaxSizeBox.Text = ""
        _listSortCombo.SelectedIndex = 0
        _listOrderCombo.SelectedIndex = 0
        _listLimitBox.Text = ""
        _listDepthBox.Text = ""
        _sizesDepthBox.Text = ""
        _sizesLimitBox.Text = ""
        _hashAlgoCombo.SelectedIndex = 0
        _hashComputeRadio.IsChecked = True
        _hashExpectBox.Text = ""
        _hashFileBox.Text = ""
        _hashForceCheck.IsChecked = False
        _findPatternBox.Text = ""
        _findIgnoreCaseCheck.IsChecked = True
        _findRegexCheck.IsChecked = False
        _findFilesOnlyCheck.IsChecked = False
        _findNameBox.Text = ""
        _findDepthBox.Text = ""
        _findMaxMatchesBox.Text = ""
        _findEncodingCombo.SelectedIndex = 0
        _textShowCombo.SelectedIndex = 0
        _textIncludeBinaryCheck.IsChecked = False
        _textNameBox.Text = ""
        _textDepthBox.Text = ""
        _textLimitBox.Text = ""
        _textEncodingCombo.SelectedIndex = 0
        _dataFormatCombo.SelectedIndex = 0
        _dataEncodingCombo.SelectedIndex = 0
        _suspendEvents = False
        ApplyVisibility()
    End Sub

    Public Sub SaveTo(kept As KeptJobInput)
        If kept Is Nothing Then Return
        kept.InspectMode = ActiveVerb
        kept.InspectNamePattern = _listNameBox.Text
        kept.InspectNewer = _listNewerBox.Text
        kept.InspectOlder = _listOlderBox.Text
        kept.InspectMinSize = _listMinSizeBox.Text
        kept.InspectMaxSize = _listMaxSizeBox.Text
        kept.InspectSortIndex = Math.Max(0, _listSortCombo.SelectedIndex)
        kept.InspectOrderIndex = Math.Max(0, _listOrderCombo.SelectedIndex)
        kept.InspectListLimit = _listLimitBox.Text
        kept.InspectListDepth = _listDepthBox.Text
        kept.InspectSizesDepth = _sizesDepthBox.Text
        kept.InspectSizesLimit = _sizesLimitBox.Text
        kept.InspectHashAlgoIndex = Math.Max(0, _hashAlgoCombo.SelectedIndex)
        kept.InspectHashAction = If(_hashExpectRadio.IsChecked.GetValueOrDefault(), "expect",
                                    If(IsHashCheckMode, "check",
                                       If(IsHashWriteMode, "write", "compute")))
        kept.InspectHashExpect = _hashExpectBox.Text
        kept.InspectHashFile = _hashFileBox.Text
        kept.InspectHashForce = _hashForceCheck.IsChecked.GetValueOrDefault()
        kept.InspectFindPattern = _findPatternBox.Text
        kept.InspectFindIgnoreCase = _findIgnoreCaseCheck.IsChecked.GetValueOrDefault()
        kept.InspectFindRegex = _findRegexCheck.IsChecked.GetValueOrDefault()
        kept.InspectFindFilesOnly = _findFilesOnlyCheck.IsChecked.GetValueOrDefault()
        kept.InspectFindNamePattern = _findNameBox.Text
        kept.InspectFindDepth = _findDepthBox.Text
        kept.InspectFindMaxMatches = _findMaxMatchesBox.Text
        kept.InspectFindEncodingIndex = Math.Max(0, _findEncodingCombo.SelectedIndex)
        kept.InspectTextShowIndex = Math.Max(0, _textShowCombo.SelectedIndex)
        kept.InspectTextIncludeBinary = _textIncludeBinaryCheck.IsChecked.GetValueOrDefault()
        kept.InspectTextNamePattern = _textNameBox.Text
        kept.InspectTextDepth = _textDepthBox.Text
        kept.InspectTextLimit = _textLimitBox.Text
        kept.InspectTextEncodingIndex = Math.Max(0, _textEncodingCombo.SelectedIndex)
        kept.InspectDataFormatIndex = Math.Max(0, _dataFormatCombo.SelectedIndex)
        kept.InspectDataEncodingIndex = Math.Max(0, _dataEncodingCombo.SelectedIndex)
    End Sub

    Public Sub RestoreFrom(kept As KeptJobInput)
        If kept Is Nothing Then Return
        _suspendEvents = True
        Select Case If(kept.InspectMode, "list")
            Case "sizes" : _modeSizesRadio.IsChecked = True
            Case "hash" : _modeHashRadio.IsChecked = True
            Case "find-text" : _modeFindTextRadio.IsChecked = True
            Case "text-info" : _modeTextInfoRadio.IsChecked = True
            Case "data" : _modeDataRadio.IsChecked = True
            Case Else : _modeListRadio.IsChecked = True
        End Select
        _listNameBox.Text = If(kept.InspectNamePattern, "")
        _listNewerBox.Text = If(kept.InspectNewer, "")
        _listOlderBox.Text = If(kept.InspectOlder, "")
        _listMinSizeBox.Text = If(kept.InspectMinSize, "")
        _listMaxSizeBox.Text = If(kept.InspectMaxSize, "")
        If kept.InspectSortIndex >= 0 AndAlso kept.InspectSortIndex < _listSortCombo.Items.Count Then _listSortCombo.SelectedIndex = kept.InspectSortIndex
        If kept.InspectOrderIndex >= 0 AndAlso kept.InspectOrderIndex < _listOrderCombo.Items.Count Then _listOrderCombo.SelectedIndex = kept.InspectOrderIndex
        _listLimitBox.Text = If(kept.InspectListLimit, "")
        _listDepthBox.Text = If(kept.InspectListDepth, "")
        _sizesDepthBox.Text = If(kept.InspectSizesDepth, "")
        _sizesLimitBox.Text = If(kept.InspectSizesLimit, "")
        If kept.InspectHashAlgoIndex >= 0 AndAlso kept.InspectHashAlgoIndex < _hashAlgoCombo.Items.Count Then _hashAlgoCombo.SelectedIndex = kept.InspectHashAlgoIndex
        Select Case If(kept.InspectHashAction, "compute")
            Case "expect" : _hashExpectRadio.IsChecked = True
            Case "check" : _hashCheckRadio.IsChecked = True
            Case "write" : _hashWriteRadio.IsChecked = True
            Case Else : _hashComputeRadio.IsChecked = True
        End Select
        _hashExpectBox.Text = If(kept.InspectHashExpect, "")
        _hashFileBox.Text = If(kept.InspectHashFile, "")
        _hashForceCheck.IsChecked = kept.InspectHashForce
        _findPatternBox.Text = If(kept.InspectFindPattern, "")
        _findIgnoreCaseCheck.IsChecked = kept.InspectFindIgnoreCase
        _findRegexCheck.IsChecked = kept.InspectFindRegex
        _findFilesOnlyCheck.IsChecked = kept.InspectFindFilesOnly
        _findNameBox.Text = If(kept.InspectFindNamePattern, "")
        _findDepthBox.Text = If(kept.InspectFindDepth, "")
        _findMaxMatchesBox.Text = If(kept.InspectFindMaxMatches, "")
        If kept.InspectFindEncodingIndex >= 0 AndAlso kept.InspectFindEncodingIndex < _findEncodingCombo.Items.Count Then _findEncodingCombo.SelectedIndex = kept.InspectFindEncodingIndex
        If kept.InspectTextShowIndex >= 0 AndAlso kept.InspectTextShowIndex < _textShowCombo.Items.Count Then _textShowCombo.SelectedIndex = kept.InspectTextShowIndex
        _textIncludeBinaryCheck.IsChecked = kept.InspectTextIncludeBinary
        _textNameBox.Text = If(kept.InspectTextNamePattern, "")
        _textDepthBox.Text = If(kept.InspectTextDepth, "")
        _textLimitBox.Text = If(kept.InspectTextLimit, "")
        If kept.InspectTextEncodingIndex >= 0 AndAlso kept.InspectTextEncodingIndex < _textEncodingCombo.Items.Count Then _textEncodingCombo.SelectedIndex = kept.InspectTextEncodingIndex
        If kept.InspectDataFormatIndex >= 0 AndAlso kept.InspectDataFormatIndex < _dataFormatCombo.Items.Count Then _dataFormatCombo.SelectedIndex = kept.InspectDataFormatIndex
        If kept.InspectDataEncodingIndex >= 0 AndAlso kept.InspectDataEncodingIndex < _dataEncodingCombo.Items.Count Then _dataEncodingCombo.SelectedIndex = kept.InspectDataEncodingIndex
        _suspendEvents = False
        ApplyVisibility()
    End Sub

    ' ---- Validation helpers (mirrors cmd/filedo/list_cmd.go, sizes_cmd.go, hash_cmd.go) ----

    Private Shared Function IsNonNegIntOrEmpty(raw As String) As Boolean
        Dim t = If(raw, "").Trim()
        If t = "" Then Return True
        Dim n As Integer
        Return Integer.TryParse(t, NumberStyles.Integer, CultureInfo.InvariantCulture, n) AndAlso n >= 0
    End Function

    Private Shared Function IsPosIntOrEmpty(raw As String) As Boolean
        Dim t = If(raw, "").Trim()
        If t = "" Then Return True
        Dim n As Integer
        Return Integer.TryParse(t, NumberStyles.Integer, CultureInfo.InvariantCulture, n) AndAlso n >= 1
    End Function

    Public Shared Function IsValidExpectedHash(raw As String, selectedAlgo As String) As Boolean
        Dim exp = If(raw, "").Trim()
        If exp = "" Then Return False
        Dim algo = If(String.IsNullOrEmpty(selectedAlgo), "sha256", selectedAlgo.ToLowerInvariant())
        Dim colon = exp.IndexOf(":"c)
        If colon > 0 Then
            Dim prefix = exp.Substring(0, colon).Trim().ToLowerInvariant()
            Dim prefAlgo As String
            Select Case prefix
                Case "sha256", "sha-256" : prefAlgo = "sha256"
                Case "sha1", "sha-1" : prefAlgo = "sha1"
                Case "md5" : prefAlgo = "md5"
                Case Else : Return False
            End Select
            If algo <> "sha256" AndAlso algo <> prefAlgo Then Return False
            algo = prefAlgo
            exp = exp.Substring(colon + 1).Trim()
        End If
        Dim wantLen = If(algo = "md5", 32, If(algo = "sha1", 40, 64))
        If exp.Length <> wantLen Then Return False
        For Each ch In exp
            Dim isHex = (ch >= "0"c AndAlso ch <= "9"c) OrElse
                        (ch >= "a"c AndAlso ch <= "f"c) OrElse
                        (ch >= "A"c AndAlso ch <= "F"c)
            If Not isHex Then Return False
        Next
        Return True
    End Function

    ' ---- Test seam for Phase3Harness ----

    Friend Sub SetForTest(mode As String,
                          Optional namePattern As String = "",
                          Optional newer As String = "",
                          Optional older As String = "",
                          Optional minSize As String = "",
                          Optional maxSize As String = "",
                          Optional sortBy As String = "name",
                          Optional order As String = "",
                          Optional limit As String = "",
                          Optional depth As String = "",
                          Optional algo As String = "sha256",
                          Optional hashAction As String = "compute",
                          Optional expectHex As String = "",
                          Optional listFile As String = "",
                          Optional forceWrite As Boolean = False,
                          Optional findPattern As String = "",
                          Optional ignoreCase As Boolean = True,
                          Optional useRegex As Boolean = False,
                          Optional filesOnly As Boolean = False,
                          Optional maxMatches As String = "",
                          Optional encoding As String = "",
                          Optional textShow As String = "all",
                          Optional includeBinary As Boolean = False)
        _suspendEvents = True
        Select Case If(mode, "list").ToLowerInvariant()
            Case "sizes" : _modeSizesRadio.IsChecked = True
            Case "hash" : _modeHashRadio.IsChecked = True
            Case "find-text" : _modeFindTextRadio.IsChecked = True
            Case "text-info" : _modeTextInfoRadio.IsChecked = True
            Case "data" : _modeDataRadio.IsChecked = True
            Case Else : _modeListRadio.IsChecked = True
        End Select
        _listNameBox.Text = If(namePattern, "")
        _listNewerBox.Text = If(newer, "")
        _listOlderBox.Text = If(older, "")
        _listMinSizeBox.Text = If(minSize, "")
        _listMaxSizeBox.Text = If(maxSize, "")
        Dim sIdx = Array.IndexOf(SortTokens, If(sortBy, "name").ToLowerInvariant())
        _listSortCombo.SelectedIndex = If(sIdx >= 0, sIdx, 0)
        Dim oIdx = Array.IndexOf(OrderTokens, If(order, "").ToLowerInvariant())
        _listOrderCombo.SelectedIndex = If(oIdx >= 0, oIdx, 0)
        _listLimitBox.Text = If(limit, "")
        _listDepthBox.Text = If(depth, "")
        _sizesDepthBox.Text = If(depth, "")
        _sizesLimitBox.Text = If(limit, "")
        Dim aIdx = Array.IndexOf(AlgoTokens, If(algo, "sha256").ToLowerInvariant())
        _hashAlgoCombo.SelectedIndex = If(aIdx >= 0, aIdx, 0)
        Select Case If(hashAction, "compute").ToLowerInvariant()
            Case "expect" : _hashExpectRadio.IsChecked = True
            Case "check" : _hashCheckRadio.IsChecked = True
            Case "write" : _hashWriteRadio.IsChecked = True
            Case Else : _hashComputeRadio.IsChecked = True
        End Select
        _hashExpectBox.Text = If(expectHex, "")
        _hashFileBox.Text = If(listFile, "")
        _hashForceCheck.IsChecked = forceWrite
        _findPatternBox.Text = If(findPattern, "")
        _findIgnoreCaseCheck.IsChecked = ignoreCase
        _findRegexCheck.IsChecked = useRegex
        _findFilesOnlyCheck.IsChecked = filesOnly
        _findNameBox.Text = If(namePattern, "")
        _findDepthBox.Text = If(depth, "")
        _findMaxMatchesBox.Text = If(maxMatches, "")
        Dim encIdx = Array.IndexOf(EncodingTokens, If(encoding, "").ToLowerInvariant())
        _findEncodingCombo.SelectedIndex = If(encIdx >= 0, encIdx, 0)
        Dim tsIdx = Array.IndexOf(TextShowTokens, If(textShow, "all").ToLowerInvariant())
        _textShowCombo.SelectedIndex = If(tsIdx >= 0, tsIdx, 0)
        _textIncludeBinaryCheck.IsChecked = includeBinary
        _textNameBox.Text = If(namePattern, "")
        _textDepthBox.Text = If(depth, "")
        _textLimitBox.Text = If(limit, "")
        _textEncodingCombo.SelectedIndex = If(encIdx >= 0, encIdx, 0)
        _dataFormatCombo.SelectedIndex = 0
        _dataEncodingCombo.SelectedIndex = If(encIdx >= 0, encIdx, 0)
        _suspendEvents = False
        ApplyVisibility()
        RaiseEvent ModeChanged()
        RaiseEvent Changed()
    End Sub

End Class
