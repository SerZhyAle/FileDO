Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Controls
Imports System.Windows.Threading
Imports Sza.UiKit.Controls
Imports Sza.UiKit.Glyphs
Imports Sza.UiKit.Model
Imports Sza.UiKit.Theme

' CustomPage builder & view for all 34 FileDO job pages (FILEDO-0277).
' Replaces WinForms JobView while reusing JobCatalogue, WipeSafety, TargetPath,
' CliRunner, RunExplanation, DiskCommands, WpfBackupOptionsPanel, WpfCheckOptionsPanel,
' WpfDiskOptionsPanel, and Sza.UiKit KitLogView.
Public Module JobPageSpec

    Public Function Build(host As FileDoKitHost, controller As JobSessionController, jobId As String) As CustomPage
        Return New CustomPage With {
            .Create = Function(session) New WpfJobPageView(host, controller, jobId, session)
        }
    End Function

End Module

Public NotInheritable Class WpfJobPageView
    Inherits Grid

    Private Const DupDeleteWord As String = "DELETE"
    Private Const DupMoveWord As String = "MOVE"
    Private Const FilesLeftShown As Integer = 6

    Public Shared Property DriveReadsEnabled As Boolean = True

    Private Shared ReadOnly _driveReads As New Dictionary(Of String, Task(Of DriveFacts))(StringComparer.OrdinalIgnoreCase)

    Friend NotInheritable Class DriveFacts
        Public Ready As Boolean
        Public Label As String = ""
        Public FileSystem As String = ""
        Public SizeGb As Double
        Public FreeGb As Double
    End Class

    Private ReadOnly _host As FileDoKitHost
    Private ReadOnly _controller As JobSessionController
    Private ReadOnly _jobId As String
    Private ReadOnly _session As IPageSession
    Private ReadOnly _dict As Dictionary(Of String, String)
    Private ReadOnly _job As JobDefinition

    Private _scroll As ScrollViewer
    Private _contentStack As StackPanel
    Private _busyBanner As Border
    Private _busyBannerText As TextBlock
    Private _goActiveRunBtn As Button

    ' Step 2: Target card
    Private _targetCard As Border
    Private _targetHeader As TextBlock
    Private _targetLabel As TextBlock
    Private _targetCombo As ComboBox
    Private _targetBrowseBtn As Button
    Private _targetBrowseFolderBtn As Button
    Private _secondTargetLabel As TextBlock
    Private _secondTargetGrid As Grid
    Private _secondTargetBox As TextBox
    Private _secondTargetBrowseBtn As Button
    Private _blastRadiusRow As StackPanel
    Private _blastRadiusLabel As TextBlock
    Private _skipCountBtn As Button
    Private _dropHintLabel As TextBlock

    ' Drive health counters card (rail_job_info, FILEDO-0295)
    Private _driveHealthCard As WpfDriveHealthPanel

    ' Step 3: Parameters card
    Private _paramsCard As Border
    Private _paramsHeader As TextBlock
    Private _presetRow As StackPanel
    Private _presetQuick As RadioButton
    Private _presetThorough As RadioButton
    Private _presetCustom As RadioButton
    Private _presetHintLabel As TextBlock
    Private _sizeRow As StackPanel
    Private _sizeLabel As TextBlock
    Private _sizeBox As TextBox
    Private _sizePlaceholder As TextBlock
    Private _optionsPanel As WrapPanel
    Private _optionsCheckAutoDel As CheckBox
    Private _optionsCheckNoDel As CheckBox
    Private _optionsCheckShort As CheckBox
    Private _optionsCheckVerify As CheckBox
    Private _optionsCheckProbeFix As CheckBox
    Private _optionsCheckForceFormat As CheckBox
    Private _optionsCheckNoHist As CheckBox

    Private _runModeRow As WrapPanel
    Private _runModeLabel As TextBlock
    Private _runModeTurboCheck As CheckBox
    Private _runModeBgCheck As CheckBox
    Private _runModeVerifiedCheck As CheckBox

    Private _dupRow As StackPanel
    Private _dupRuleCombo As ComboBox
    Private _dupRuleNotice As TextBlock
    Private _dupActionReport As RadioButton
    Private _dupActionDelete As RadioButton
    Private _dupActionMove As RadioButton
    Private _dupMoveBox As TextBox
    Private _dupMoveBrowseBtn As Button
    Private _dupListCheck As CheckBox
    Private _dupListBox As TextBox
    Private _dupQuietCheck As CheckBox

    Private _cmpRow As StackPanel
    Private _cmpRuleCombo As ComboBox
    Private _cmpRuleNotice As TextBlock

    Private _copyRow As StackPanel
    Private _copyStrategyCombo As ComboBox
    Private _copyStrategyNotice As TextBlock
    Private _copyResumeCheck As CheckBox
    Private _copyResumeHint As TextBlock

    Private _checkOptions As WpfCheckOptionsPanel
    Private _diskPanel As WpfDiskOptionsPanel
    Private _backupPanel As WpfBackupOptionsPanel
    Private _inspectPanel As WpfInspectOptionsPanel
    Private _prunePanel As WpfPruneOptionsPanel
    Private _pruneApplyBtn As Button

    Private _credRow As StackPanel
    Private _credLabel As TextBlock
    Private _credPair As SecretPairControl
    Private _credShowCheck As CheckBox
    Private _credConfirmLabel As TextBlock
    Private _credConfirmPair As SecretPairControl
    Private _credNoticeLabel As TextBlock

    Private _fdsecRow As StackPanel
    Private _fdsecOriginalLabel As TextBlock
    Private _fdsecKeepRadio As RadioButton
    Private _fdsecDelRadio As RadioButton
    Private _fdsecWipeRadio As RadioButton
    Private _fdsecRenameCheck As CheckBox
    Private _fdsecDelContainerCheck As CheckBox
    Private _fdsecKeepCopyCheck As CheckBox
    Private _fdsecRwCheck As CheckBox
    Private _fdsecNoticeLabel As TextBlock
    Private _credHintLabel As TextBlock

    Private _wipeConfirmRow As StackPanel
    Private _wipeConfirmLabel As TextBlock
    Private _wipeConfirmBox As TextBox
    Private _wipeConfirmMismatchLabel As TextBlock

    ' Step 4: Plan card
    Private _planCard As Border
    Private _planHeader As TextBlock
    Private _touchesLabel As TextBlock
    Private _badgesRow As WrapPanel
    Private _reversibilityBadge As Border
    Private _destructiveBadge As Border
    Private _elevationBadge As Border
    Private _redirectNoticeLabel As TextBlock
    Private _dupPreviewPlanNote As TextBlock
    Private _copyNoOverwriteNote As TextBlock
    Private _runBlockedLabel As TextBlock
    Private _commandLabel As TextBlock
    Private _commandBox As TextBox
    Private _startBtn As Button
    Private _copyCmdBtn As Button
    Private _openInCmdBtn As Button
    Private _shortcutBtn As Button

    ' Live Run strip
    Private _runStrip As Border
    Private _opLabel As TextBlock
    Private _stateBadge As Border
    Private _stepLabel As TextBlock
    Private _stopBtn As Button
    Private _progressBar As ProgressBar
    Private _targetLineLabel As TextBlock
    Private _percentLabel As TextBlock
    Private _throughputLabel As TextBlock
    Private _timeLabel As TextBlock
    Private _toggleOutputBtn As Button

    ' Duplicate cleanup preview card
    Private _dupPreviewCard As WpfDuplicatePreviewPanel

    ' Verdict card
    Private _resultCard As Border
    Private _verdictGlyph As KitGlyph
    Private _verdictBadge As Border
    Private _verdictReasonLabel As TextBlock
    Private _fdsecOutputsBox As StackPanel
    Private _resultNumbersLabel As TextBlock
    Private _checkupPanel As CheckupCardPanel
    Private _fileFactsBox As StackPanel
    Private _previewView As StructuredPreviewView
    Private _resultDetailBox As StackPanel
    Private _resultDetailToggleBtn As Button
    Private _resultDetailFrame As Border
    Private _resultDetailStack As StackPanel
    Private _resultDetailMoreLabel As TextBlock
    Private _resultDetailShowCaption As String = ""
    Private _resultDetailHideCaption As String = ""
    Private _dupFindingsBox As StackPanel
    Private _filesLeftLabel As TextBlock
    Private _exportedReportsBox As StackPanel
    Private _reportsLabel As TextBlock
    Private _diskResult As WpfDiskResultPanel
    Private _actionCleanBtn As Button
    Private _actionSpaceViewBtn As Button
    Private _actionOpenRunReportBtn As Button
    Private _actionOpenReportBtn As Button
    Private _actionChangeSettingsBtn As Button
    Private _actionRunAgainBtn As Button
    Private _lastRunReportPath As String = ""

    ' Streaming Output Drawer (KitLogView)
    Private _rawOutputDrawer As Border
    Private _logView As KitLogView
    Private _copyOutputBtn As Button

    ' State
    Private _suspendEvents As Boolean = False
    Private _showsPresets As Boolean = False
    Private _showsSize As Boolean = False
    Private _showsDup As Boolean = False
    Private _showsCompare As Boolean = False
    Private _showsCopy As Boolean = False
    Private _showsCheck As Boolean = False
    Private _optionChecksShown As Boolean = False
    Private _dupWordAsked As String = ""
    Private _targetFromOutside As Boolean = False
    Private _rewritingDriveRow As Boolean = False
    Private _driveListGeneration As Integer = 0
    Private _countedFiles As Long = -1
    Private _countedFolders As Long = -1
    Private _countingCts As CancellationTokenSource = Nothing
    Private _diskFactsTimer As DispatcherTimer = Nothing
    Private _diskFactsGeneration As Integer = 0
    Private _diskFactsPath As String = ""
    Private _driveHealthTimer As DispatcherTimer = Nothing
    Private _driveHealthGeneration As Integer = 0
    Private _driveHealthTarget As String = ""
    Private _blockedBusyMode As Boolean = False
    Private _suppressKeepOnUnload As Boolean = False
    Private _subscribedToRun As Boolean = False

    Public Sub New(host As FileDoKitHost, controller As JobSessionController, jobId As String, session As IPageSession)
        _host = host
        _controller = controller
        _jobId = jobId
        _session = session
        _dict = Localization.GetDict(ShellSettings.Language())
        _job = JobCatalogue.GetJob(jobId)

        UseLayoutRounding = True
        SnapsToDevicePixels = True
        AllowDrop = True
        AddHandler DragEnter, AddressOf OnFileDragEnter
        AddHandler Drop, AddressOf OnFileDrop

        BuildLayout()
        InitializeJobState()

        AddHandler Loaded, AddressOf OnLoaded
        AddHandler Unloaded, AddressOf OnUnloaded
    End Sub

    Private Function L(key As String) As String
        Dim v As String = Nothing
        If _dict IsNot Nothing AndAlso _dict.TryGetValue(key, v) Then Return v
        Return Localization.T(key)
    End Function

    Private Sub BuildLayout()
        _scroll = New ScrollViewer() With {
            .HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
            .VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            .Padding = New Thickness(0, 0, 4, 8)
        }
        _contentStack = New StackPanel() With {
            .Orientation = Orientation.Vertical,
            .Margin = New Thickness(0, 0, 0, 12)
        }

        BuildBusyBanner()
        BuildTargetCard()
        _driveHealthCard = New WpfDriveHealthPanel(_dict)
        BuildParamsCard()
        BuildPlanCard()
        BuildRunStrip()
        BuildDupPreviewCard()
        BuildResultCard()
        BuildRawOutputDrawer()

        _contentStack.Children.Add(_busyBanner)
        _contentStack.Children.Add(New SavedSetupBar(_jobId, AddressOf L, AddressOf OwnerHandle,
                                                     AddressOf CaptureKeptInput, AddressOf ApplySavedSetup))
        _contentStack.Children.Add(_targetCard)
        _contentStack.Children.Add(_driveHealthCard)
        _contentStack.Children.Add(_paramsCard)
        _contentStack.Children.Add(_planCard)
        _contentStack.Children.Add(_runStrip)
        _contentStack.Children.Add(_dupPreviewCard)
        _contentStack.Children.Add(_resultCard)
        _contentStack.Children.Add(_toggleOutputBtn)
        _contentStack.Children.Add(_rawOutputDrawer)

        _scroll.Content = _contentStack
        Children.Add(_scroll)
    End Sub

    Private Sub BuildBusyBanner()
        _busyBanner = WpfControlKit.MakeCard()
        _busyBanner.Visibility = Visibility.Collapsed
        WpfControlKit.SetCardAccent(_busyBanner, True)

        Dim row As New DockPanel() With {.LastChildFill = True}
        _goActiveRunBtn = WpfControlKit.MakeGlyphButton(L("nav.go-to"), "nav.go-to", "Accent", New Thickness(8, 0, 0, 0))
        AddHandler _goActiveRunBtn.Click,
            Sub()
                If _controller IsNot Nothing AndAlso Not String.IsNullOrEmpty(_controller.JobRun.ActiveJobId) Then
                    _session?.Navigate(_controller.JobRun.ActiveJobId, Nothing)
                End If
            End Sub
        DockPanel.SetDock(_goActiveRunBtn, Dock.Right)

        _busyBannerText = WpfControlKit.MakeLabel("", "Danger", bold:=True)
        _busyBannerText.VerticalAlignment = VerticalAlignment.Center
        row.Children.Add(_goActiveRunBtn)
        row.Children.Add(_busyBannerText)
        _busyBanner.Child = row
    End Sub

    Private Sub BuildTargetCard()
        _targetCard = WpfControlKit.MakeCard()
        AutomationProperties.SetAutomationId(_targetCard, "help:target")
        Dim stack As New StackPanel() With {.Orientation = Orientation.Vertical}

        _targetHeader = WpfControlKit.MakeStepHeader(L("shell_step1_target"))
        _targetLabel = WpfControlKit.MakeLabel(L("shell_lbl_target"))

        Dim row1 As New Grid() With {.Margin = New Thickness(0, 2, 0, 6)}
        row1.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        row1.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        row1.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})

        _targetCombo = WpfControlKit.MakeComboBox(L("shell_lbl_target"), editable:=True)
        _targetCombo.Margin = New Thickness(0, 0, 8, 0)
        AddHandler _targetCombo.SelectionChanged, Sub() OnTargetComboChanged()
        _targetCombo.[AddHandler](System.Windows.Controls.Primitives.TextBoxBase.TextChangedEvent,
                                  New TextChangedEventHandler(Sub(s, e) OnTargetTextEdited()))

        _targetBrowseBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_browse"), "action.choose-folder", Nothing, New Thickness(0, 0, 8, 0))
        AddHandler _targetBrowseBtn.Click, AddressOf BrowseTarget_Click

        _targetBrowseFolderBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_browse_folder"), "action.choose-folder", Nothing, New Thickness(0))
        _targetBrowseFolderBtn.Visibility = Visibility.Collapsed
        AddHandler _targetBrowseFolderBtn.Click, AddressOf BrowseTargetFolder_Click

        Grid.SetColumn(_targetCombo, 0)
        Grid.SetColumn(_targetBrowseBtn, 1)
        Grid.SetColumn(_targetBrowseFolderBtn, 2)
        row1.Children.Add(_targetCombo)
        row1.Children.Add(_targetBrowseBtn)
        row1.Children.Add(_targetBrowseFolderBtn)

        _secondTargetLabel = WpfControlKit.MakeLabel(L("shell_lbl_dest"))
        _secondTargetLabel.Visibility = Visibility.Collapsed

        _secondTargetGrid = New Grid() With {.Margin = New Thickness(0, 2, 0, 6), .Visibility = Visibility.Collapsed}
        _secondTargetGrid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        _secondTargetGrid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        _secondTargetBox = WpfControlKit.MakeTextBox(L("shell_lbl_dest"))
        _secondTargetBox.Margin = New Thickness(0, 0, 8, 0)
        AddHandler _secondTargetBox.TextChanged, Sub() If Not _suspendEvents Then UpdatePlanCard()
        _secondTargetBrowseBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_browse_folder"), "action.choose-folder", Nothing, New Thickness(0))
        AddHandler _secondTargetBrowseBtn.Click, AddressOf BrowseSecondTarget_Click
        Grid.SetColumn(_secondTargetBox, 0)
        Grid.SetColumn(_secondTargetBrowseBtn, 1)
        _secondTargetGrid.Children.Add(_secondTargetBox)
        _secondTargetGrid.Children.Add(_secondTargetBrowseBtn)

        _blastRadiusRow = New StackPanel() With {
            .Orientation = Orientation.Horizontal,
            .Margin = New Thickness(0, 2, 0, 4),
            .Visibility = Visibility.Collapsed
        }
        _blastRadiusLabel = WpfControlKit.MakeLabel("", "Warning", bold:=True)
        _blastRadiusLabel.VerticalAlignment = VerticalAlignment.Center
        _blastRadiusLabel.Margin = New Thickness(0, 0, 8, 0)
        _skipCountBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_skip_count"), "action.cancel", Nothing, New Thickness(0))
        _skipCountBtn.Visibility = Visibility.Collapsed
        AddHandler _skipCountBtn.Click, Sub() SkipCounting()
        _blastRadiusRow.Children.Add(_blastRadiusLabel)
        _blastRadiusRow.Children.Add(_skipCountBtn)

        _dropHintLabel = WpfControlKit.MakeLabel(L("shell_drop_hint"), "TextMuted")
        _dropHintLabel.FontSize = 11.5

        For Each el As UIElement In New UIElement() {_targetHeader, _targetLabel, row1, _secondTargetLabel, _secondTargetGrid, _blastRadiusRow, _dropHintLabel}
            stack.Children.Add(el)
        Next
        _targetCard.Child = stack
    End Sub

    Private Sub BuildParamsCard()
        _paramsCard = WpfControlKit.MakeCard()
        AutomationProperties.SetAutomationId(_paramsCard, "help:options")
        Dim stack As New StackPanel() With {.Orientation = Orientation.Vertical}

        _paramsHeader = WpfControlKit.MakeStepHeader(L("shell_step2_params"))

        _presetRow = New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 6), .Visibility = Visibility.Collapsed}
        _presetQuick = WpfControlKit.MakeRadioButton(L("shell_preset_quick"), "job_preset")
        _presetThorough = WpfControlKit.MakeRadioButton(L("shell_preset_thorough"), "job_preset")
        _presetCustom = WpfControlKit.MakeRadioButton(L("shell_preset_custom"), "job_preset")
        AddHandler _presetQuick.Checked, Sub() PresetChanged()
        AddHandler _presetThorough.Checked, Sub() PresetChanged()
        AddHandler _presetCustom.Checked, Sub() PresetChanged()
        _presetRow.Children.Add(_presetQuick)
        _presetRow.Children.Add(_presetThorough)
        _presetRow.Children.Add(_presetCustom)

        _presetHintLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _presetHintLabel.FontSize = 11.5
        _presetHintLabel.Margin = New Thickness(0, 0, 0, 6)
        _presetHintLabel.Visibility = Visibility.Collapsed
        AutomationProperties.SetAutomationId(_presetHintLabel, "preset-hint")

        _sizeRow = New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 6), .Visibility = Visibility.Collapsed}
        _sizeLabel = WpfControlKit.MakeLabel(L("shell_lbl_params_size"))
        _sizeLabel.VerticalAlignment = VerticalAlignment.Center
        _sizeLabel.Margin = New Thickness(0, 0, 8, 0)
        _sizeBox = WpfControlKit.MakeTextBox(L("shell_lbl_params_size"), 120)
        AddHandler _sizeBox.TextChanged, Sub() If Not _suspendEvents Then UpdatePlanCard()
        Dim sizeBoxHost = WpfControlKit.WrapWithPlaceholder(_sizeBox, L("shell_placeholder_size_default"), _sizePlaceholder)
        _sizeRow.Children.Add(_sizeLabel)
        _sizeRow.Children.Add(sizeBoxHost)

        _optionsPanel = New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        _optionsCheckAutoDel = MakeOption("shell_opt_autodel")
        _optionsCheckAutoDel.ToolTip = L("fl_del")
        _optionsCheckNoDel = MakeOption("shell_opt_nodel")
        _optionsCheckNoDel.ToolTip = L("fl_nodel")
        _optionsCheckShort = MakeOption("shell_opt_short")
        _optionsCheckShort.ToolTip = L("fl_short")
        _optionsCheckVerify = MakeOption("shell_opt_verify")
        _optionsCheckVerify.ToolTip = L("fl_verify")
        _optionsCheckProbeFix = MakeOption("shell_opt_probe_fix")
        _optionsCheckForceFormat = MakeOption("shell_opt_force_format")
        _optionsCheckNoHist = MakeOption("shell_opt_nohist")
        _optionsCheckNoHist.ToolTip = L("fl_nohist")
        For Each c In New CheckBox() {
            _optionsCheckAutoDel, _optionsCheckNoDel, _optionsCheckShort, _optionsCheckVerify,
            _optionsCheckProbeFix, _optionsCheckForceFormat, _optionsCheckNoHist
        }
            _optionsPanel.Children.Add(c)
        Next

        BuildDuplicateRow()
        BuildCompareRow()
        BuildCopyRow()
        BuildRunModeRow()

        _checkOptions = New WpfCheckOptionsPanel(Function() OwnerHandle()) With {.Visibility = Visibility.Collapsed}
        AddHandler _checkOptions.Changed, Sub() If Not _suspendEvents Then UpdatePlanCard()

        _diskPanel = New WpfDiskOptionsPanel() With {.Visibility = Visibility.Collapsed}
        AddHandler _diskPanel.Changed,
            Sub()
                If _suspendEvents Then Return
                ApplyDestructiveAccent()
                UpdatePlanCard()
            End Sub

        _backupPanel = New WpfBackupOptionsPanel() With {.Visibility = Visibility.Collapsed}
        AddHandler _backupPanel.Changed,
            Sub()
                If _suspendEvents Then Return
                ApplyBackupShape()
                ApplyDestructiveAccent()
                UpdatePlanCard()
            End Sub

        _inspectPanel = New WpfInspectOptionsPanel(Function() OwnerHandle()) With {.Visibility = Visibility.Collapsed}
        AddHandler _inspectPanel.ModeChanged, AddressOf OnInspectModeChanged
        AddHandler _inspectPanel.Changed, Sub() If Not _suspendEvents Then UpdatePlanCard()

        _prunePanel = New WpfPruneOptionsPanel(Function() OwnerHandle()) With {.Visibility = Visibility.Collapsed}
        AddHandler _prunePanel.ModeChanged, AddressOf OnPruneModeChanged
        AddHandler _prunePanel.Changed, Sub() If Not _suspendEvents Then UpdatePlanCard()

        BuildCredentialRow()
        BuildFdsecOptions()

        _wipeConfirmRow = New StackPanel() With {.Orientation = Orientation.Vertical, .Margin = New Thickness(0, 6, 0, 4), .Visibility = Visibility.Collapsed}
        _wipeConfirmLabel = WpfControlKit.MakeLabel(L("shell_wipe_confirm_hint"), "Danger", bold:=True)
        Dim wipeInputLine As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        _wipeConfirmBox = WpfControlKit.MakeTextBox(L("shell_wipe_confirm_hint"), 150)
        _wipeConfirmBox.HorizontalAlignment = HorizontalAlignment.Left
        _wipeConfirmBox.Margin = New Thickness(0, 0, 8, 0)
        AddHandler _wipeConfirmBox.TextChanged, Sub() If Not _suspendEvents Then UpdateStartButtonState()
        _wipeConfirmMismatchLabel = WpfControlKit.MakeLabel(L("shell_wipe_confirm_mismatch"), "Danger")
        _wipeConfirmMismatchLabel.VerticalAlignment = VerticalAlignment.Center
        _wipeConfirmMismatchLabel.Visibility = Visibility.Collapsed
        wipeInputLine.Children.Add(_wipeConfirmBox)
        wipeInputLine.Children.Add(_wipeConfirmMismatchLabel)
        _wipeConfirmRow.Children.Add(_wipeConfirmLabel)
        _wipeConfirmRow.Children.Add(wipeInputLine)

        For Each el As UIElement In New UIElement() {
            _paramsHeader, _presetRow, _presetHintLabel, _sizeRow, _optionsPanel, _runModeRow,
            _prunePanel, _dupRow, _cmpRow, _copyRow, _checkOptions, _diskPanel, _backupPanel, _inspectPanel,
            _credRow, _fdsecRow, _wipeConfirmRow
        }
            stack.Children.Add(el)
        Next
        _paramsCard.Child = stack
    End Sub

    Private Function MakeOption(key As String) As CheckBox
        Dim c = WpfControlKit.MakeCheckBox(L(key))
        c.Visibility = Visibility.Collapsed
        AddHandler c.Checked, Sub() OptionChanged()
        AddHandler c.Unchecked, Sub() OptionChanged()
        Return c
    End Function

    Private Sub BuildDuplicateRow()
        _dupRow = New StackPanel() With {.Orientation = Orientation.Vertical, .Visibility = Visibility.Collapsed}

        Dim ruleLine As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        Dim ruleLbl = WpfControlKit.MakeLabel(L("shell_dup_rule"))
        ruleLbl.VerticalAlignment = VerticalAlignment.Center
        ruleLbl.Margin = New Thickness(0, 0, 8, 0)
        _dupRuleCombo = WpfControlKit.MakeComboBox(L("shell_dup_rule"), editable:=False)
        _dupRuleCombo.MinWidth = 190
        For Each key In CliRules.DupRuleLabelKeys
            _dupRuleCombo.Items.Add(L(key))
        Next
        _dupRuleCombo.SelectedIndex = 0
        AddHandler _dupRuleCombo.SelectionChanged, Sub() OptionChanged()
        ruleLine.Children.Add(ruleLbl)
        ruleLine.Children.Add(_dupRuleCombo)

        _dupRuleNotice = WpfControlKit.MakeLabel(L("cdrule_default"), "TextMuted")
        _dupRuleNotice.Margin = New Thickness(0, 0, 0, 6)

        Dim actLine As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        Dim actLbl = WpfControlKit.MakeLabel(L("shell_dup_action"))
        actLbl.VerticalAlignment = VerticalAlignment.Center
        actLbl.Margin = New Thickness(0, 0, 8, 0)
        _dupActionReport = WpfControlKit.MakeRadioButton(L("shell_dup_report"), "dup_action")
        _dupActionDelete = WpfControlKit.MakeRadioButton(L("shell_dup_delete"), "dup_action")
        _dupActionMove = WpfControlKit.MakeRadioButton(L("dup_move"), "dup_action")
        _dupActionReport.IsChecked = True
        AddHandler _dupActionReport.Checked, Sub() OptionChanged()
        AddHandler _dupActionDelete.Checked, Sub() OptionChanged()
        AddHandler _dupActionMove.Checked, Sub() OptionChanged()

        _dupMoveBox = WpfControlKit.MakeTextBox(L("dup_move"), 200)
        _dupMoveBox.Margin = New Thickness(0, 2, 8, 2)
        _dupMoveBox.IsEnabled = False
        AddHandler _dupMoveBox.TextChanged, Sub() If Not _suspendEvents Then UpdatePlanCard()

        _dupMoveBrowseBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_browse_folder"), "action.choose-folder", Nothing, New Thickness(0, 2, 0, 2))
        _dupMoveBrowseBtn.IsEnabled = False
        AddHandler _dupMoveBrowseBtn.Click,
            Sub()
                Dim picked = ""
                If WpfUiHelpers.ChooseFolder(OwnerHandle(), L("shell_dlg_select_dest"), ShellSettings.DestinationRole, _dupMoveBox.Text, picked) Then
                    _dupMoveBox.Text = picked
                End If
            End Sub

        actLine.Children.Add(actLbl)
        actLine.Children.Add(_dupActionReport)
        actLine.Children.Add(_dupActionDelete)
        actLine.Children.Add(_dupActionMove)
        actLine.Children.Add(_dupMoveBox)
        actLine.Children.Add(_dupMoveBrowseBtn)

        Dim listLine As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        _dupListCheck = WpfControlKit.MakeCheckBox(L("shell_dup_list"))
        AddHandler _dupListCheck.Checked, Sub() OptionChanged()
        AddHandler _dupListCheck.Unchecked, Sub() OptionChanged()
        _dupListBox = WpfControlKit.MakeTextBox(L("ui_list"), 180)
        _dupListBox.Text = "duplicates.lst"
        _dupListBox.IsEnabled = False
        _dupListBox.Margin = New Thickness(0, 2, 16, 2)
        AddHandler _dupListBox.TextChanged, Sub() If Not _suspendEvents Then UpdatePlanCard()
        _dupQuietCheck = WpfControlKit.MakeCheckBox(L("shell_dup_quiet"))
        AddHandler _dupQuietCheck.Checked, Sub() OptionChanged()
        AddHandler _dupQuietCheck.Unchecked, Sub() OptionChanged()

        listLine.Children.Add(_dupListCheck)
        listLine.Children.Add(_dupListBox)
        listLine.Children.Add(_dupQuietCheck)

        _dupRow.Children.Add(ruleLine)
        _dupRow.Children.Add(_dupRuleNotice)
        _dupRow.Children.Add(actLine)
        _dupRow.Children.Add(listLine)
    End Sub

    Private Sub BuildCompareRow()
        _cmpRow = New StackPanel() With {.Orientation = Orientation.Vertical, .Visibility = Visibility.Collapsed}
        Dim line As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        Dim lbl = WpfControlKit.MakeLabel(L("cmp_label"))
        lbl.VerticalAlignment = VerticalAlignment.Center
        lbl.Margin = New Thickness(0, 0, 8, 0)
        _cmpRuleCombo = WpfControlKit.MakeComboBox(L("cmp_label"), editable:=False)
        _cmpRuleCombo.MinWidth = 190
        For Each key In CliRules.CmpRuleLabelKeys
            _cmpRuleCombo.Items.Add(L(key))
        Next
        _cmpRuleCombo.SelectedIndex = 0
        AddHandler _cmpRuleCombo.SelectionChanged, Sub() OptionChanged()
        line.Children.Add(lbl)
        line.Children.Add(_cmpRuleCombo)

        _cmpRuleNotice = WpfControlKit.MakeLabel(L("cmprule_none"), "TextMuted")
        _cmpRuleNotice.Margin = New Thickness(0, 0, 0, 6)
        _cmpRow.Children.Add(line)
        _cmpRow.Children.Add(_cmpRuleNotice)
    End Sub

    Private Sub BuildCopyRow()
        _copyRow = New StackPanel() With {.Orientation = Orientation.Vertical, .Visibility = Visibility.Collapsed}
        Dim line As New Grid() With {.Margin = New Thickness(0, 2, 0, 4)}
        line.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        line.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        Dim lbl = WpfControlKit.MakeLabel(L("shell_copy_strategy"))
        lbl.VerticalAlignment = VerticalAlignment.Center
        lbl.Margin = New Thickness(0, 0, 8, 0)
        Grid.SetColumn(lbl, 0)
        _copyStrategyCombo = WpfControlKit.MakeComboBox(L("shell_copy_strategy"), editable:=False)
        _copyStrategyCombo.MinWidth = 220
        _copyStrategyCombo.HorizontalAlignment = HorizontalAlignment.Left
        For Each key In CliRules.CopyStrategyLabelKeys
            _copyStrategyCombo.Items.Add(L(key))
        Next
        _copyStrategyCombo.SelectedIndex = 0
        AddHandler _copyStrategyCombo.SelectionChanged, Sub() OptionChanged()
        Grid.SetColumn(_copyStrategyCombo, 1)
        line.Children.Add(lbl)
        line.Children.Add(_copyStrategyCombo)

        _copyStrategyNotice = WpfControlKit.MakeLabel(L("op_copy"), "TextMuted")
        _copyStrategyNotice.Margin = New Thickness(0, 0, 0, 6)
        _copyResumeCheck = WpfControlKit.MakeCheckBox(L("shell_copy_resume"), New Thickness(0, 2, 0, 2))
        AddHandler _copyResumeCheck.Checked, Sub() OptionChanged()
        AddHandler _copyResumeCheck.Unchecked, Sub() OptionChanged()
        _copyResumeHint = WpfControlKit.MakeLabel(L("shell_copy_resume_hint"), "TextMuted")
        _copyResumeHint.Margin = New Thickness(0, 0, 0, 6)
        _copyRow.Children.Add(line)
        _copyRow.Children.Add(_copyStrategyNotice)
        _copyRow.Children.Add(_copyResumeCheck)
        _copyRow.Children.Add(_copyResumeHint)
    End Sub

    Private Sub BuildRunModeRow()
        _runModeRow = New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4), .Visibility = Visibility.Collapsed}
        _runModeLabel = WpfControlKit.MakeLabel(L("shell_run_mode_label"))
        _runModeLabel.VerticalAlignment = VerticalAlignment.Center
        _runModeLabel.Margin = New Thickness(0, 2, 8, 2)

        _runModeTurboCheck = WpfControlKit.MakeCheckBox(L("shell_run_mode_turbo"), New Thickness(0, 2, 12, 2))
        _runModeTurboCheck.ToolTip = L("fl_turbo")
        _runModeBgCheck = WpfControlKit.MakeCheckBox(L("shell_run_mode_background"), New Thickness(0, 2, 12, 2))
        _runModeBgCheck.ToolTip = L("fl_background")
        _runModeVerifiedCheck = WpfControlKit.MakeCheckBox(L("shell_run_mode_verified"), New Thickness(0, 2, 0, 2))
        _runModeVerifiedCheck.ToolTip = L("fl_verified")

        AddHandler _runModeTurboCheck.Checked,
            Sub()
                If Not _suspendEvents AndAlso _runModeBgCheck.IsChecked.GetValueOrDefault() Then
                    _suspendEvents = True
                    _runModeBgCheck.IsChecked = False
                    _suspendEvents = False
                End If
                OptionChanged()
            End Sub
        AddHandler _runModeTurboCheck.Unchecked, Sub() OptionChanged()
        AddHandler _runModeBgCheck.Checked,
            Sub()
                If Not _suspendEvents AndAlso _runModeTurboCheck.IsChecked.GetValueOrDefault() Then
                    _suspendEvents = True
                    _runModeTurboCheck.IsChecked = False
                    _suspendEvents = False
                End If
                OptionChanged()
            End Sub
        AddHandler _runModeBgCheck.Unchecked, Sub() OptionChanged()
        AddHandler _runModeVerifiedCheck.Checked, Sub() OptionChanged()
        AddHandler _runModeVerifiedCheck.Unchecked, Sub() OptionChanged()

        _runModeRow.Children.Add(_runModeLabel)
        _runModeRow.Children.Add(_runModeTurboCheck)
        _runModeRow.Children.Add(_runModeBgCheck)
        _runModeRow.Children.Add(_runModeVerifiedCheck)
    End Sub

    Private Sub BuildCredentialRow()
        _credRow = New StackPanel() With {.Orientation = Orientation.Vertical, .Margin = New Thickness(0, 6, 0, 4), .Visibility = Visibility.Collapsed}
        _credLabel = WpfControlKit.MakeLabel(L("shell_lbl_password"))

        Dim row1 As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        _credPair = New SecretPairControl(L("shell_lbl_password"), 280)
        _credPair.Host.Margin = New Thickness(0, 0, 8, 0)
        AddHandler _credPair.TextChanged, Sub() CredentialChanged()
        _credShowCheck = WpfControlKit.MakeCheckBox(L("shell_cred_show"), New Thickness(0))
        AddHandler _credShowCheck.Checked, Sub() ToggleCredShow(True)
        AddHandler _credShowCheck.Unchecked, Sub() ToggleCredShow(False)
        row1.Children.Add(_credPair.Host)
        row1.Children.Add(_credShowCheck)

        _credConfirmLabel = WpfControlKit.MakeLabel(L("shell_cred_confirm"))
        _credConfirmPair = New SecretPairControl(L("shell_cred_confirm"), 280)
        _credConfirmPair.Host.HorizontalAlignment = HorizontalAlignment.Left
        _credConfirmPair.Host.Margin = New Thickness(0, 2, 0, 4)
        AddHandler _credConfirmPair.TextChanged, Sub() CredentialChanged()

        _credNoticeLabel = WpfControlKit.MakeLabel(L("shell_cred_empty"), "Warning", bold:=True)

        _credRow.Children.Add(_credLabel)
        _credRow.Children.Add(row1)
        _credRow.Children.Add(_credConfirmLabel)
        _credRow.Children.Add(_credConfirmPair.Host)
        _credRow.Children.Add(_credNoticeLabel)
    End Sub

    Private Sub ToggleCredShow(show As Boolean)
        _credPair.Revealed = show
        _credConfirmPair.Revealed = show
    End Sub

    Private Sub BuildFdsecOptions()
        _fdsecRow = New StackPanel() With {.Orientation = Orientation.Vertical, .Margin = New Thickness(0, 4, 0, 4), .Visibility = Visibility.Collapsed}

        _fdsecOriginalLabel = WpfControlKit.MakeLabel(L("shell_fdsec_original"), "TextPrimary", bold:=True)
        _fdsecKeepRadio = WpfControlKit.MakeRadioButton(L("shell_fdsec_keep"), "fdsec_disp")
        _fdsecDelRadio = WpfControlKit.MakeRadioButton(L("shell_fdsec_del"), "fdsec_disp")
        _fdsecWipeRadio = WpfControlKit.MakeRadioButton(L("shell_fdsec_wipe"), "fdsec_disp")
        _fdsecKeepRadio.IsChecked = True
        AddHandler _fdsecKeepRadio.Checked, Sub() FdsecOptionChanged()
        AddHandler _fdsecDelRadio.Checked, Sub() FdsecOptionChanged()
        AddHandler _fdsecWipeRadio.Checked, Sub() FdsecOptionChanged()

        _fdsecRenameCheck = WpfControlKit.MakeCheckBox(L("shell_fdsec_rename"))
        _fdsecDelContainerCheck = WpfControlKit.MakeCheckBox(L("shell_fdsec_del_container"))
        _fdsecKeepCopyCheck = WpfControlKit.MakeCheckBox(L("shell_fdsec_keep_copy"))
        _fdsecRwCheck = WpfControlKit.MakeCheckBox(L("shell_fdsec_rw"))
        For Each c In New CheckBox() {_fdsecRenameCheck, _fdsecDelContainerCheck, _fdsecKeepCopyCheck, _fdsecRwCheck}
            AddHandler c.Checked, Sub() FdsecOptionChanged()
            AddHandler c.Unchecked, Sub() FdsecOptionChanged()
        Next

        _fdsecNoticeLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _credHintLabel = WpfControlKit.MakeLabel(L("shell_cred_out_of_sight"), "TextMuted")

        For Each el As UIElement In New UIElement() {
            _fdsecOriginalLabel, _fdsecKeepRadio, _fdsecDelRadio, _fdsecWipeRadio,
            _fdsecRenameCheck, _fdsecDelContainerCheck, _fdsecKeepCopyCheck, _fdsecRwCheck,
            _fdsecNoticeLabel, _credHintLabel
        }
            _fdsecRow.Children.Add(el)
        Next
    End Sub

    Private Sub BuildPlanCard()
        _planCard = WpfControlKit.MakeCard()
        AutomationProperties.SetAutomationId(_planCard, "help:plan")
        Dim stack As New StackPanel() With {.Orientation = Orientation.Vertical}

        _planHeader = WpfControlKit.MakeStepHeader(L("shell_step3_check"))
        _touchesLabel = WpfControlKit.MakeLabel("", "TextMuted")

        _badgesRow = New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 4, 0, 4)}
        _reversibilityBadge = WpfControlKit.MakeBadge("", "Control", "TextPrimary")
        _destructiveBadge = WpfControlKit.MakeBadge(L("shell_badge_destructive"), "DangerTint", "Danger")
        _destructiveBadge.Visibility = Visibility.Collapsed
        _elevationBadge = WpfControlKit.MakeBadge(L("shell_badge_elevation"), "WarningTint", "Warning")
        _elevationBadge.Visibility = Visibility.Collapsed
        _badgesRow.Children.Add(_reversibilityBadge)
        _badgesRow.Children.Add(_destructiveBadge)
        _badgesRow.Children.Add(_elevationBadge)

        _redirectNoticeLabel = WpfControlKit.MakeLabel("", "Info")
        _redirectNoticeLabel.Visibility = Visibility.Collapsed

        _dupPreviewPlanNote = WpfControlKit.MakeLabel(L("shell_dup_preview_plan_note"), "Info")
        _dupPreviewPlanNote.Visibility = Visibility.Collapsed

        _copyNoOverwriteNote = WpfControlKit.MakeLabel(L("shell_copy_no_overwrite_note"), "Info")
        _copyNoOverwriteNote.Visibility = Visibility.Collapsed

        _runBlockedLabel = WpfControlKit.MakeLabel("", "Danger", bold:=True)
        _runBlockedLabel.Visibility = Visibility.Collapsed

        _commandLabel = WpfControlKit.MakeLabel(L("shell_lbl_command"), "TextMuted")
        _commandBox = WpfControlKit.MakeMonoTextBox(L("shell_lbl_command"), isReadOnly:=True)
        AutomationProperties.SetAutomationId(_commandBox, "help:command")
        _commandBox.Margin = New Thickness(0, 2, 0, 8)

        Dim btnRow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 0)}
        _startBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_run_cmd"), "action.run")
        AutomationProperties.SetAutomationId(_startBtn, "help:run")
        AddHandler _startBtn.Click, AddressOf StartBtn_Click
        AddHandler _startBtn.IsEnabledChanged, Sub() ApplyStartButtonTone()
        AddHandler _startBtn.IsEnabledChanged, Sub() UpdatePruneApplyButton()

        _pruneApplyBtn = WpfControlKit.MakeGlyphButton(L("shell_prune_btn_recycle"), "action.delete")
        _pruneApplyBtn.Visibility = Visibility.Collapsed
        AddHandler _pruneApplyBtn.Click, AddressOf PruneApplyBtn_Click

        _copyCmdBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_copy_cmd"), "action.copy")
        AutomationProperties.SetAutomationId(_copyCmdBtn, "help:copy")
        AddHandler _copyCmdBtn.Click, Sub() WpfUiHelpers.CopyText(OwnerHandle(), CommandForCmd())

        _openInCmdBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_open_in_cmd"), "app.command-line")
        AutomationProperties.SetAutomationId(_openInCmdBtn, "help:open")
        AddHandler _openInCmdBtn.Click, AddressOf OpenInCmdBtn_Click

        _shortcutBtn = WpfControlKit.MakeGlyphButton(L("shortcut_create"), "action.create-shortcut")
        AddHandler _shortcutBtn.Click,
            Sub()
                ShortcutDialogSpec.ShowFor(OwnerHandle(), _commandBox.Text,
                                           _job IsNot Nothing AndAlso _job.DefaultVerb = "wipe")
            End Sub

        btnRow.Children.Add(_startBtn)
        btnRow.Children.Add(_pruneApplyBtn)
        btnRow.Children.Add(_copyCmdBtn)
        btnRow.Children.Add(_openInCmdBtn)
        btnRow.Children.Add(_shortcutBtn)

        For Each el As UIElement In New UIElement() {
            _planHeader, _touchesLabel, _badgesRow,
            _redirectNoticeLabel, _dupPreviewPlanNote, _copyNoOverwriteNote, _runBlockedLabel, _commandLabel, _commandBox, btnRow
        }
            stack.Children.Add(el)
        Next
        _planCard.Child = stack
    End Sub

    Private Sub BuildRunStrip()
        _runStrip = WpfControlKit.MakeCard()
        _runStrip.Visibility = Visibility.Collapsed
        Dim stack As New StackPanel() With {.Orientation = Orientation.Vertical}

        _opLabel = WpfControlKit.MakeLabel("", "TextPrimary", bold:=True)
        _opLabel.Margin = New Thickness(0, 0, 0, 6)

        Dim topRow As New DockPanel() With {.LastChildFill = True, .Margin = New Thickness(0, 0, 0, 8)}
        _stopBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_stop"), "action.cancel", "Danger", New Thickness(8, 0, 0, 0))
        AutomationProperties.SetAutomationId(_stopBtn, "help:stop")
        AddHandler _stopBtn.Click, Sub() _controller?.JobRun.RequestStop()
        AddHandler _stopBtn.IsEnabledChanged, Sub() WpfControlKit.ApplyButtonTone(_stopBtn, If(_stopBtn.IsEnabled, "Danger", Nothing))
        DockPanel.SetDock(_stopBtn, Dock.Right)

        _stateBadge = WpfControlKit.MakeBadge(L("shell_state_running"), "InfoTint", "Info")
        _stateBadge.VerticalAlignment = VerticalAlignment.Center
        DockPanel.SetDock(_stateBadge, Dock.Left)

        _stepLabel = WpfControlKit.MakeLabel(L("shell_step_starting"), "TextPrimary")
        _stepLabel.VerticalAlignment = VerticalAlignment.Center
        _stepLabel.Margin = New Thickness(6, 0, 8, 0)

        topRow.Children.Add(_stopBtn)
        topRow.Children.Add(_stateBadge)
        topRow.Children.Add(_stepLabel)

        _progressBar = WpfControlKit.MakeProgressBar()
        _progressBar.Margin = New Thickness(0, 0, 0, 6)
        AutomationProperties.SetName(_progressBar, L("shell_state_running"))
        AutomationProperties.SetAutomationId(_progressBar, "help:progress")

        _targetLineLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _targetLineLabel.Margin = New Thickness(0, 0, 0, 6)

        Dim metaRow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 0, 6)}
        _percentLabel = WpfControlKit.MakeLabel("", "TextPrimary", bold:=True)
        _percentLabel.Margin = New Thickness(0, 0, 16, 0)
        _throughputLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _throughputLabel.Margin = New Thickness(0, 0, 16, 0)
        _timeLabel = WpfControlKit.MakeLabel("", "TextMuted")
        metaRow.Children.Add(_percentLabel)
        metaRow.Children.Add(_throughputLabel)
        metaRow.Children.Add(_timeLabel)

        stack.Children.Add(_opLabel)
        stack.Children.Add(topRow)
        stack.Children.Add(_progressBar)
        stack.Children.Add(_targetLineLabel)
        stack.Children.Add(metaRow)
        _runStrip.Child = stack
    End Sub

    Private Sub BuildDupPreviewCard()
        _dupPreviewCard = New WpfDuplicatePreviewPanel(_dict)
        AddHandler _dupPreviewCard.CancelRequested, AddressOf OnDupPreviewCancel
        AddHandler _dupPreviewCard.OpenFullListRequested, AddressOf OnDupPreviewOpenFullList
        AddHandler _dupPreviewCard.ApplyRequested, AddressOf OnDupPreviewApply
    End Sub

    Private Sub BuildResultCard()
        _resultCard = WpfControlKit.MakeCard()
        AutomationProperties.SetAutomationId(_resultCard, "help:result")
        _resultCard.Visibility = Visibility.Collapsed
        Dim stack As New StackPanel() With {.Orientation = Orientation.Vertical}

        Dim vRow As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 0, 8)}
        _verdictGlyph = New KitGlyph() With {.GlyphId = "status.ok", .Side = 22, .Margin = New Thickness(0, 0, 8, 0), .VerticalAlignment = VerticalAlignment.Center}
        _verdictGlyph.SetResourceReference(KitGlyph.InkProperty, ThemeResources.Key("Success"))
        _verdictBadge = WpfControlKit.MakeBadge("", "SuccessTint", "Success")
        _verdictBadge.VerticalAlignment = VerticalAlignment.Center
        vRow.Children.Add(_verdictGlyph)
        vRow.Children.Add(_verdictBadge)

        _verdictReasonLabel = WpfControlKit.MakeLabel("", "TextPrimary")
        _verdictReasonLabel.Visibility = Visibility.Collapsed
        _fdsecOutputsBox = New StackPanel() With {
            .Orientation = Orientation.Vertical,
            .Margin = New Thickness(0, 6, 0, 4),
            .Visibility = Visibility.Collapsed
        }
        _resultNumbersLabel = WpfControlKit.MakeLabel("", "TextPrimary")
        _fileFactsBox = New StackPanel() With {
            .Orientation = Orientation.Vertical,
            .Visibility = Visibility.Collapsed
        }

        _checkupPanel = New CheckupCardPanel()

        _previewView = New StructuredPreviewView()

        _resultDetailBox = New StackPanel() With {
            .Orientation = Orientation.Vertical,
            .Margin = New Thickness(0, 6, 0, 6),
            .Visibility = Visibility.Collapsed
        }
        _resultDetailToggleBtn = WpfControlKit.MakeGlyphButton("", "nav.collapse", Nothing, New Thickness(0, 0, 0, 6))
        _resultDetailToggleBtn.HorizontalAlignment = HorizontalAlignment.Left
        AutomationProperties.SetAutomationId(_resultDetailToggleBtn, "result:inline-details-toggle")
        AddHandler _resultDetailToggleBtn.Click, Sub() ToggleResultDetails()

        _resultDetailStack = New StackPanel() With {
            .Orientation = Orientation.Vertical,
            .Margin = New Thickness(8, 6, 8, 6)
        }
        Dim detailScroll As New ScrollViewer() With {
            .Content = _resultDetailStack,
            .MaxHeight = 260,
            .HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
            .VerticalScrollBarVisibility = ScrollBarVisibility.Auto
        }
        _resultDetailFrame = New Border() With {
            .Child = detailScroll,
            .BorderThickness = New Thickness(1),
            .CornerRadius = New CornerRadius(4),
            .Margin = New Thickness(0, 0, 0, 4),
            .UseLayoutRounding = True,
            .Visibility = Visibility.Collapsed
        }
        _resultDetailFrame.SetResourceReference(Border.BackgroundProperty, ThemeResources.Key("Surface"))
        _resultDetailFrame.SetResourceReference(Border.BorderBrushProperty, ThemeResources.Key("Border"))

        _resultDetailMoreLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _resultDetailMoreLabel.Visibility = Visibility.Collapsed

        _resultDetailBox.Children.Add(_resultDetailToggleBtn)
        _resultDetailBox.Children.Add(_resultDetailFrame)
        _resultDetailBox.Children.Add(_resultDetailMoreLabel)

        _dupFindingsBox = New StackPanel() With {
            .Orientation = Orientation.Vertical,
            .Margin = New Thickness(0, 6, 0, 4),
            .Visibility = Visibility.Collapsed
        }
        _filesLeftLabel = WpfControlKit.MakeLabel("", "Warning", bold:=True)
        _filesLeftLabel.Visibility = Visibility.Collapsed
        _exportedReportsBox = New StackPanel() With {
            .Orientation = Orientation.Vertical,
            .Margin = New Thickness(0, 6, 0, 4),
            .Visibility = Visibility.Collapsed
        }
        _reportsLabel = WpfControlKit.MakeLabel("", "TextMuted")

        _diskResult = New WpfDiskResultPanel()
        AddHandler _diskResult.JobRequested,
            Sub(key, target, preset)
                _controller?.RequestDiskJob(key, target, preset, _session)
            End Sub
        AddHandler _diskResult.ManagerRequested,
            Sub()
                _session?.OpenWindow("filedo.disk-manager", Nothing)
            End Sub

        Dim actRow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 6, 0, 0)}
        _actionCleanBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_clean_files"), "action.delete")
        _actionCleanBtn.Visibility = Visibility.Collapsed
        AddHandler _actionCleanBtn.Click,
            Sub()
                Dim target = If(_controller IsNot Nothing, _controller.JobRun.LastRunTarget, "")
                _controller?.RequestCleanOn(target, _session)
            End Sub

        _actionOpenRunReportBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_open_report"), "nav.open-external")
        _actionOpenRunReportBtn.Visibility = Visibility.Collapsed
        AutomationProperties.SetAutomationId(_actionOpenRunReportBtn, "result:open-run-report")
        AddHandler _actionOpenRunReportBtn.Click,
            Sub()
                If Not String.IsNullOrWhiteSpace(_lastRunReportPath) Then
                    WpfUiHelpers.OpenTextFile(OwnerHandle(), _lastRunReportPath)
                End If
            End Sub

        _actionOpenReportBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_show_reports_dir"), "nav.open-external")
        _actionOpenReportBtn.Visibility = Visibility.Collapsed
        AddHandler _actionOpenReportBtn.Click,
            Sub()
                Try
                    WpfUiHelpers.OpenFolder(OwnerHandle(), ShellLog.GetReportsDir())
                Catch ex As Exception
                    ShellLog.Write("find the reports folder", ex)
                    WpfShellDialogs.Problem(OwnerHandle(), Problems.Cause(ex))
                End Try
            End Sub

        _actionChangeSettingsBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_change_settings"), "nav.back")
        AddHandler _actionChangeSettingsBtn.Click,
            Sub()
                _controller?.JobRun.ClearVerdict()
                ShowSetupCards()
            End Sub

        _actionRunAgainBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_run_again"), "action.run", "Accent")
        AddHandler _actionRunAgainBtn.Click,
            Sub()
                If IsDestructiveNow() OrElse Not RunEnabledNow Then
                    _controller?.JobRun.ClearVerdict()
                    ShowSetupCards()
                    Return
                End If
                _controller?.JobRun.ClearVerdict()
                StartBtn_Click(Nothing, Nothing)
            End Sub

        _actionSpaceViewBtn = WpfControlKit.MakeGlyphButton(DiskSpaceTexts.T("interactive", ShellSettings.Language()), "nav.open-external")
        _actionSpaceViewBtn.Visibility = Visibility.Collapsed
        AutomationProperties.SetAutomationId(_actionSpaceViewBtn, "result:space-view")
        AddHandler _actionSpaceViewBtn.Click, Sub() OpenDiskSpaceView()

        actRow.Children.Add(_actionSpaceViewBtn)
        actRow.Children.Add(_actionCleanBtn)
        actRow.Children.Add(_actionOpenRunReportBtn)
        actRow.Children.Add(_actionOpenReportBtn)
        actRow.Children.Add(_actionChangeSettingsBtn)
        actRow.Children.Add(_actionRunAgainBtn)

        For Each el As UIElement In New UIElement() {vRow, _verdictReasonLabel, _fdsecOutputsBox, _checkupPanel, _resultNumbersLabel, _fileFactsBox, _previewView, _resultDetailBox, _dupFindingsBox, _filesLeftLabel, _exportedReportsBox, _reportsLabel, _diskResult, actRow}
            stack.Children.Add(el)
        Next
        _resultCard.Child = stack
    End Sub

    Private Sub BuildRawOutputDrawer()
        _toggleOutputBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_show_output"), "nav.expand", Nothing, New Thickness(0, 0, 0, 8))
        _toggleOutputBtn.HorizontalAlignment = HorizontalAlignment.Left
        _toggleOutputBtn.Visibility = Visibility.Collapsed
        AutomationProperties.SetAutomationId(_toggleOutputBtn, "help:output")
        AddHandler _toggleOutputBtn.Click, Sub() ToggleOutputDrawer()

        _rawOutputDrawer = WpfControlKit.MakeCard()
        _rawOutputDrawer.Visibility = Visibility.Collapsed
        Dim stack As New StackPanel() With {.Orientation = Orientation.Vertical}

        _logView = New KitLogView(L("shell_btn_show_output")) With {
            .MaxLines = LogStreamHub.MaxBufferedLines,
            .Height = 220,
            .Margin = New Thickness(0, 0, 0, 8),
            .CopyCaption = L("shell_btn_copy_output"),
            .CopyAllCaption = L("shell_btn_copy_output")
        }
        AutomationProperties.SetName(_logView, L("shell_btn_show_output"))

        _copyOutputBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_copy_output"), "action.copy")
        _copyOutputBtn.HorizontalAlignment = HorizontalAlignment.Left
        AddHandler _copyOutputBtn.Click, Sub() _logView.CopyAll()

        stack.Children.Add(_logView)
        stack.Children.Add(_copyOutputBtn)
        _rawOutputDrawer.Child = stack
    End Sub

    Private Sub InitializeJobState()
        If _job Is Nothing Then Return
        ResetViewCore()
        PopulateTargets()

        Dim busyMsg = ""
        If _controller IsNot Nothing AndAlso Not _controller.CanSwitchToJob(_jobId, busyMsg) Then
            _blockedBusyMode = True
            _busyBannerText.Text = busyMsg
            _busyBanner.Visibility = Visibility.Visible
            BindToActiveRun()
            _session?.SetStatus(busyMsg, Tone.Warning)
            Dispatcher.BeginInvoke(DispatcherPriority.Normal,
                                   Sub()
                                       _session?.Navigate(_controller.JobRun.ActiveJobId, Nothing)
                                   End Sub)
            Return
        End If

        If _controller IsNot Nothing AndAlso String.Equals(_controller.JobRun.ActiveJobId, _jobId, StringComparison.Ordinal) AndAlso
           _controller.JobRun.HoldsRunOrUnseenResult Then
            If Not _controller.JobRun.IsRunning Then
                Dim kept = _controller.TakeKeptInput(_jobId)
                If kept IsNot Nothing Then
                    RestoreKeptInput(kept)
                    UpdatePlanCard()
                End If
            End If
            BindToActiveRun()
            Return
        End If

        If _controller IsNot Nothing AndAlso _jobId = "rail_job_duplicates" AndAlso _controller.PendingDupPreview IsNot Nothing Then
            BindToActiveRun()
            Return
        End If

        ' Apply pending handoff (Clean after test, Disk Manager delegated job, Explorer/open start) OR kept input.
        If _controller IsNot Nothing AndAlso String.Equals(_controller.PendingJobId, _jobId, StringComparison.Ordinal) Then
            Dim pTarget = _controller.PendingJobTarget
            Dim pPreset = _controller.PendingJobPreset
            Dim pDecision = _controller.PendingDiskDecision
            Dim pAutoRun = _controller.PendingAutoRun
            _controller.PendingJobId = Nothing
            _controller.PendingJobTarget = Nothing
            _controller.PendingJobPreset = Nothing
            _controller.PendingDiskDecision = Nothing
            _controller.PendingAutoRun = False
            If Not String.IsNullOrEmpty(pTarget) Then SetTarget(pTarget)
            If Not String.IsNullOrEmpty(pPreset) AndAlso IsDisk() Then
                _diskPanel.ApplyPreset(pPreset)
            End If
            If pDecision IsNot Nothing AndAlso IsDisk() Then
                If pDecision.ReadOnly Then _diskPanel.ApplyPreset("ro")
                If pDecision.Facts IsNot Nothing Then _diskPanel.SetFacts(pDecision.Facts)
                ApplyDestructiveAccent()
            End If
            UpdatePlanCard()
            If pAutoRun Then
                Dispatcher.BeginInvoke(DispatcherPriority.Loaded,
                                       Sub()
                                           If RunEnabledNow Then StartBtn_Click(Nothing, Nothing)
                                       End Sub)
            End If
            Return
        ElseIf _controller IsNot Nothing Then
            Dim kept = _controller.TakeKeptInput(_jobId)
            If kept IsNot Nothing Then RestoreKeptInput(kept)
        End If

        UpdatePlanCard()
        ScheduleDriveHealthRead()
    End Sub

    Private Sub OnLoaded(sender As Object, e As RoutedEventArgs)
        If _controller IsNot Nothing AndAlso Not _blockedBusyMode Then
            _controller.JobRun.SetActiveJobVisible(_jobId, True)
            _controller.BusyNotice = ""
        End If
        SubscribeRunEvents()
        If _controller IsNot Nothing AndAlso
           (_blockedBusyMode OrElse
            (String.Equals(_controller.JobRun.ActiveJobId, _jobId, StringComparison.Ordinal) AndAlso _controller.JobRun.HoldsRunOrUnseenResult) OrElse
            (_jobId = "rail_job_duplicates" AndAlso _controller.PendingDupPreview IsNot Nothing)) Then
            SyncRunOrResultUi()
        End If
    End Sub

    Private Sub OnUnloaded(sender As Object, e As RoutedEventArgs)
        UnsubscribeRunEvents()
        If _diskFactsTimer IsNot Nothing Then _diskFactsTimer.Stop()
        If _driveHealthTimer IsNot Nothing Then _driveHealthTimer.Stop()
        _driveHealthGeneration += 1
        If _countingCts IsNot Nothing Then
            _countingCts.Cancel()
            _countingCts = Nothing
        End If
        If _controller IsNot Nothing AndAlso Not _blockedBusyMode Then
            _controller.JobRun.SetActiveJobVisible(_jobId, False)
            If Not _suppressKeepOnUnload AndAlso Not _controller.JobRun.IsRunning Then
                _controller.SaveKeptInput(_jobId, CaptureKeptInput())
            End If
        End If
    End Sub

    Private Sub SubscribeRunEvents()
        If _controller Is Nothing OrElse _subscribedToRun Then Return
        _subscribedToRun = True
        AddHandler _controller.JobRun.StateChanged, AddressOf OnRunStateChanged
        AddHandler _controller.JobRun.LogHub.BatchAppended, AddressOf OnLogBatchAppended
        AddHandler _controller.JobRun.LogHub.Cleared, AddressOf OnLogCleared
        AddHandler _controller.DupPreviewChanged, AddressOf OnRunStateChanged
        AddHandler ShellSettings.ValuesChanged, AddressOf OnRunStateChanged
    End Sub

    Private Sub UnsubscribeRunEvents()
        If _controller Is Nothing OrElse Not _subscribedToRun Then Return
        _subscribedToRun = False
        RemoveHandler _controller.JobRun.StateChanged, AddressOf OnRunStateChanged
        RemoveHandler _controller.JobRun.LogHub.BatchAppended, AddressOf OnLogBatchAppended
        RemoveHandler _controller.JobRun.LogHub.Cleared, AddressOf OnLogCleared
        RemoveHandler _controller.DupPreviewChanged, AddressOf OnRunStateChanged
        RemoveHandler ShellSettings.ValuesChanged, AddressOf OnRunStateChanged
    End Sub

    Private Sub OnLogBatchAppended(lines As IReadOnlyList(Of String))
        If lines Is Nothing OrElse lines.Count = 0 Then Return
        _logView.AppendLines(lines)
    End Sub

    Private Sub OnLogCleared()
        _logView.Clear()
    End Sub

    Private Sub BindToActiveRun()
        If _controller Is Nothing Then Return
        If IsLoaded Then SubscribeRunEvents()
        Dim snap = _controller.JobRun.LogHub.SnapshotLines()
        _logView.Clear()
        If snap.Count > 0 Then _logView.AppendLines(snap)
        SyncRunOrResultUi()
    End Sub

    Private Sub OnRunStateChanged()
        If _blockedBusyMode Then
            SyncRunOrResultUi()
            Return
        End If
        If _controller Is Nothing Then Return
        If _jobId = "rail_job_duplicates" AndAlso (_controller.PendingDupPreview IsNot Nothing OrElse _dupPreviewCard.Visibility = Visibility.Visible) Then
            SyncRunOrResultUi()
            Return
        End If
        If Not String.Equals(_controller.JobRun.ActiveJobId, _jobId, StringComparison.Ordinal) Then Return
        SyncRunOrResultUi()
    End Sub

    Private Sub SyncRunOrResultUi()
        If _controller Is Nothing Then Return
        Dim jr = _controller.JobRun
        If jr.IsRunning Then
            _targetCard.Visibility = Visibility.Collapsed
            _driveHealthCard.Visibility = Visibility.Collapsed
            _paramsCard.Visibility = Visibility.Collapsed
            _planCard.Visibility = Visibility.Collapsed
            _dupPreviewCard.Visibility = Visibility.Collapsed
            _resultCard.Visibility = Visibility.Collapsed
            _runStrip.Visibility = Visibility.Visible
            _toggleOutputBtn.Visibility = Visibility.Visible

            Dim badgeRole = If(jr.CurrentStateKey = "shell_state_stopping", "Warning", "Info")
            Dim tintRole = If(jr.CurrentStateKey = "shell_state_stopping", "WarningTint", "InfoTint")
            WpfControlKit.UpdateBadge(_stateBadge, L(If(String.IsNullOrEmpty(jr.CurrentStateKey), "shell_state_running", jr.CurrentStateKey)), tintRole, badgeRole)
            _stepLabel.Text = jr.CurrentStepText
            If jr.EndNowOffered Then
                WpfControlKit.UpdateGlyphButtonText(_stopBtn, L("shell_btn_end_run_now"))
                _stopBtn.IsEnabled = True
            Else
                WpfControlKit.UpdateGlyphButtonText(_stopBtn, If(jr.IsRevealing, L("shell_btn_remove_copy"), L("shell_btn_stop")))
                _stopBtn.IsEnabled = (jr.CurrentStateKey <> "shell_state_stopping")
            End If
            Dim opName = jr.ActiveJobLabel
            If String.IsNullOrWhiteSpace(opName) AndAlso _job IsNot Nothing Then opName = L(_job.LabelKey)
            _opLabel.Text = If(opName, "")
            _opLabel.Visibility = If(String.IsNullOrWhiteSpace(opName), Visibility.Collapsed, Visibility.Visible)
            ApplyProgress(jr.CurrentProgress, jr.Elapsed, jr.LastRunTarget)
        ElseIf _jobId = "rail_job_duplicates" AndAlso _controller.ActiveDupPreviewScan IsNot Nothing Then
            ' Preview scan just ended and JobSessionController is loading the plan file.
            Return
        ElseIf _jobId = "rail_job_duplicates" AndAlso _controller.PendingDupPreview IsNot Nothing Then
            _targetCard.Visibility = Visibility.Collapsed
            _driveHealthCard.Visibility = Visibility.Collapsed
            _paramsCard.Visibility = Visibility.Collapsed
            _planCard.Visibility = Visibility.Collapsed
            _runStrip.Visibility = Visibility.Collapsed
            _resultCard.Visibility = Visibility.Collapsed
            _toggleOutputBtn.Visibility = Visibility.Collapsed
            SetOutputDrawerVisible(False)
            _dupPreviewCard.ShowPreview(_controller.PendingDupPreview)
            _dupPreviewCard.FocusSafeDefault()
        ElseIf jr.LastResult IsNot Nothing AndAlso (String.Equals(jr.ActiveJobId, _jobId, StringComparison.Ordinal)) Then
            _targetCard.Visibility = Visibility.Collapsed
            _driveHealthCard.Visibility = If(_jobId = "rail_job_info" AndAlso _driveHealthCard.HasReport, Visibility.Visible, Visibility.Collapsed)
            _paramsCard.Visibility = Visibility.Collapsed
            _planCard.Visibility = Visibility.Collapsed
            _runStrip.Visibility = Visibility.Collapsed
            _dupPreviewCard.Visibility = Visibility.Collapsed
            ShowResultCard(jr.LastResult)
        Else
            ShowSetupCards()
        End If
    End Sub

    Private Sub ShowSetupCards()
        _targetCard.Visibility = If(_job Is Nothing OrElse _job.TargetKind <> JobDefinition.TargetType.None, Visibility.Visible, Visibility.Collapsed)
        If _jobId = "rail_job_info" Then
            ScheduleDriveHealthRead()
        Else
            _driveHealthCard.Visibility = Visibility.Collapsed
        End If
        UpdateParamsVisibility()
        _planCard.Visibility = Visibility.Visible
        _runStrip.Visibility = Visibility.Collapsed
        _dupPreviewCard.Visibility = Visibility.Collapsed
        _resultCard.Visibility = Visibility.Collapsed
        _lastRunReportPath = ""
        _actionOpenRunReportBtn.Visibility = Visibility.Collapsed
        ClearResultDetails()
        _toggleOutputBtn.Visibility = Visibility.Collapsed
        SetOutputDrawerVisible(False)
    End Sub

    ' FILEDO-0605 / FILEDO-0865: the informative strip - operation and target lines,
    ' percent, speed, written byte/item totals, elapsed and remaining time (preferring
    ' CLI secondsLeft) - with one Settings switch per element.
    Private Sub ApplyProgress(p As CliProgressInfo, elapsed As TimeSpan, target As String)
        Dim pct = If(p Is Nothing, -1, p.Percent())
        If pct >= 0 Then
            _progressBar.IsIndeterminate = False
            _progressBar.Value = pct
            _percentLabel.Text = pct.ToString(CultureInfo.InvariantCulture) & "%"
            _percentLabel.Visibility = Visibility.Visible
        Else
            _progressBar.IsIndeterminate = True
            _percentLabel.Text = ""
            _percentLabel.Visibility = Visibility.Collapsed
        End If
        Dim parts As New List(Of String)()
        If ShellSettings.ProgressShowSpeed() AndAlso p IsNot Nothing AndAlso p.SpeedBps > 0 Then
            parts.Add((p.SpeedBps / (1024.0 * 1024.0)).ToString("0.0", CultureInfo.InvariantCulture) & " MB/s")
        End If
        If ShellSettings.ProgressShowTotals() AndAlso p IsNot Nothing Then
            If p.TotalBytes > 0 Then
                Dim doneMb = (p.DoneBytes / (1024.0 * 1024.0)).ToString("0.0", CultureInfo.InvariantCulture)
                Dim totalMb = (p.TotalBytes / (1024.0 * 1024.0)).ToString("0.0", CultureInfo.InvariantCulture)
                Dim totalsText = doneMb & " / " & totalMb & " MB"
                If p.TotalItems > 0 Then
                    totalsText &= " (" & p.DoneItems.ToString(CultureInfo.InvariantCulture) & " / " & p.TotalItems.ToString(CultureInfo.InvariantCulture) & ")"
                End If
                parts.Add(totalsText)
            ElseIf p.TotalItems > 0 Then
                parts.Add(p.DoneItems.ToString(CultureInfo.InvariantCulture) & " / " & p.TotalItems.ToString(CultureInfo.InvariantCulture))
            End If
        End If
        _throughputLabel.Text = String.Join("  ", parts)
        _throughputLabel.Visibility = If(parts.Count > 0, Visibility.Visible, Visibility.Collapsed)
        Dim timeText = L("shell_elapsed") & ": " & WpfUiHelpers.FormatDuration(elapsed)
        If ShellSettings.ProgressShowRemaining() Then
            Dim left = WpfUiHelpers.EstimateRemaining(p, elapsed)
            If left.HasValue Then timeText &= "  " & L("shell_remaining") & ": " & WpfUiHelpers.FormatDuration(left.Value)
        End If
        _timeLabel.Text = timeText
        If ShellSettings.ProgressShowTarget() AndAlso Not String.IsNullOrWhiteSpace(target) Then
            _targetLineLabel.Text = Localization.Format(L("shell_progress_target_fmt"), target)
            _targetLineLabel.Visibility = Visibility.Visible
        Else
            _targetLineLabel.Text = ""
            _targetLineLabel.Visibility = Visibility.Collapsed
        End If
    End Sub

    Private Sub SetOutputDrawerVisible(show As Boolean)
        _rawOutputDrawer.Visibility = If(show, Visibility.Visible, Visibility.Collapsed)
        WpfControlKit.UpdateGlyphButtonText(_toggleOutputBtn,
                                            If(show, L("shell_btn_hide_output"), L("shell_btn_show_output")),
                                            If(show, "nav.collapse", "nav.expand"))
    End Sub

    Private Sub ToggleOutputDrawer()
        SetOutputDrawerVisible(_rawOutputDrawer.Visibility <> Visibility.Visible)
    End Sub

    Private Sub ResetViewCore()
        _suspendEvents = True
        _countedFiles = -1
        _countedFolders = -1
        _dupWordAsked = ""
        _driveHealthGeneration += 1
        _driveHealthTarget = ""
        If _driveHealthTimer IsNot Nothing Then _driveHealthTimer.Stop()
        _driveHealthCard.Clear()
        _wipeConfirmBox.Text = ""
        _wipeConfirmMismatchLabel.Visibility = Visibility.Collapsed
        _wipeConfirmRow.Visibility = If(_job IsNot Nothing AndAlso _job.Id = "rail_job_wipe", Visibility.Visible, Visibility.Collapsed)

        _credPair.Text = ""
        _credConfirmPair.Text = ""
        _credShowCheck.IsChecked = False
        ToggleCredShow(False)
        _fdsecKeepRadio.IsChecked = True
        _fdsecRenameCheck.IsChecked = False
        _fdsecDelContainerCheck.IsChecked = False
        _fdsecKeepCopyCheck.IsChecked = False
        _fdsecRwCheck.IsChecked = False
        _fdsecKeepCopyCheck.IsEnabled = True
        _fdsecRwCheck.IsEnabled = True
        _secondTargetBox.IsEnabled = True
        _secondTargetBrowseBtn.IsEnabled = True

        For Each c In New CheckBox() {
            _optionsCheckAutoDel, _optionsCheckNoDel, _optionsCheckShort, _optionsCheckVerify,
            _optionsCheckProbeFix, _optionsCheckForceFormat,
            _optionsCheckNoHist, _dupListCheck, _dupQuietCheck
        }
            c.IsChecked = False
            c.IsEnabled = True
        Next
        _sizeBox.Text = ""
        _sizeBox.IsEnabled = True
        _dupRuleCombo.SelectedIndex = 0
        _dupActionReport.IsChecked = True
        _dupMoveBox.Text = ""
        _dupListBox.Text = "duplicates.lst"
        _cmpRuleCombo.SelectedIndex = 0
        _copyStrategyCombo.SelectedIndex = 0
        _copyResumeCheck.IsChecked = False
        _runModeTurboCheck.IsChecked = False
        _runModeBgCheck.IsChecked = False
        _runModeVerifiedCheck.IsChecked = False
        _checkOptions.Reset()

        Dim pair = (_job IsNot Nothing AndAlso _job.TargetKind = JobDefinition.TargetType.SourceAndTarget)
        _secondTargetLabel.Visibility = If(pair, Visibility.Visible, Visibility.Collapsed)
        _secondTargetGrid.Visibility = If(pair, Visibility.Visible, Visibility.Collapsed)
        _blastRadiusRow.Visibility = Visibility.Collapsed
        _skipCountBtn.Visibility = Visibility.Collapsed
        _targetCard.Visibility = If(_job Is Nothing OrElse _job.TargetKind <> JobDefinition.TargetType.None, Visibility.Visible, Visibility.Collapsed)

        _diskFactsGeneration += 1
        _diskFactsPath = ""
        _diskPanel.Reset()
        _diskResult.Clear()
        _backupPanel.Reset()
        _inspectPanel.Reset()
        _prunePanel.Reset()

        ApplyJobShape()
        If _job IsNot Nothing AndAlso _job.DefaultVerb = "fill" Then _optionsCheckAutoDel.IsChecked = True

        _suspendEvents = False
    End Sub

    Private Sub ApplyJobShape()
        If _job Is Nothing Then Return

        _targetBrowseFolderBtn.Visibility = If(_job.DefaultVerb = "secure", Visibility.Visible, Visibility.Collapsed)
        Select Case _job.TargetKind
            Case JobDefinition.TargetType.File
                _targetLabel.Text = If(_job.DefaultVerb = "secure", L("shell_lbl_file_or_folder"), L("shell_lbl_file"))
                WpfControlKit.UpdateGlyphButtonText(_targetBrowseBtn, L("shell_btn_browse_file"), "action.choose-file")
            Case JobDefinition.TargetType.Folder
                _targetLabel.Text = L("ui_folder")
                WpfControlKit.UpdateGlyphButtonText(_targetBrowseBtn, L("shell_btn_browse_folder"), "action.choose-folder")
            Case JobDefinition.TargetType.SourceAndTarget
                _targetLabel.Text = L("ui_source")
                WpfControlKit.UpdateGlyphButtonText(_targetBrowseBtn, L("shell_btn_browse_folder"), "action.choose-folder")
            Case Else
                _targetLabel.Text = L("shell_lbl_target_drive_folder")
                WpfControlKit.UpdateGlyphButtonText(_targetBrowseBtn, L("shell_btn_browse_folder"), "action.choose-folder")
        End Select

        If IsDisk() Then
            Select Case _job.DefaultVerb
                Case "new" : _targetLabel.Text = L("vd_lbl_new_container")
                Case "unmount" : _targetLabel.Text = L("vd_lbl_unmount_target")
                Case Else : _targetLabel.Text = L("vd_lbl_container")
            End Select
            WpfControlKit.UpdateGlyphButtonText(_targetBrowseBtn, L("shell_btn_browse_file"), "action.choose-file")
        End If
        If _job.DefaultVerb = "backup" Then _targetLabel.Text = L("shell_lbl_backup_source")
        If _job.DefaultVerb = "restore" OrElse _job.DefaultVerb = "backup verify" Then _targetLabel.Text = L("shell_lbl_backup_file")
        If IsCheckup() Then _targetLabel.Text = L("shell_lbl_drive")
        If IsInspect() Then ApplyInspectTargetShape()
        _dropHintLabel.Text = If(IsDisk() AndAlso _job.DefaultVerb = "new", L("vd_new_drop_hint"), L("shell_drop_hint"))
        AutomationProperties.SetName(_targetCombo, _targetLabel.Text)

        _openInCmdBtn.Visibility = If(IsDisk() AndAlso _job.DefaultVerb = "pass", Visibility.Collapsed, Visibility.Visible)

        Select Case _job.DefaultVerb
            Case "speed"
                WpfControlKit.SetToggleCaption(_presetQuick, L("shell_preset_quick_speed"))
                WpfControlKit.SetToggleCaption(_presetThorough, L("shell_preset_thorough_speed"))
                _presetThorough.ToolTip = L("shell_preset_thorough_speed_tip")
                WpfControlKit.SetToggleCaption(_presetCustom, L("shell_preset_custom_speed"))
                _presetCustom.Visibility = Visibility.Visible
                _showsPresets = True
            Case "test"
                WpfControlKit.SetToggleCaption(_presetQuick, L("shell_preset_quick_test"))
                WpfControlKit.SetToggleCaption(_presetThorough, L("shell_preset_thorough_test"))
                _presetThorough.ToolTip = Nothing
                WpfControlKit.SetToggleCaption(_presetCustom, L("shell_preset_custom_test"))
                _presetCustom.Visibility = Visibility.Visible
                _showsPresets = True
            Case "checkup"
                WpfControlKit.SetToggleCaption(_presetQuick, L("shell_preset_quick_checkup"))
                WpfControlKit.SetToggleCaption(_presetThorough, L("shell_preset_full_checkup"))
                _presetThorough.ToolTip = L("shell_preset_full_checkup_tip")
                _presetCustom.Visibility = Visibility.Collapsed
                _showsPresets = True
            Case Else
                _presetThorough.ToolTip = Nothing
                _presetCustom.Visibility = Visibility.Visible
                _showsPresets = False
        End Select
        _presetRow.Visibility = If(_showsPresets, Visibility.Visible, Visibility.Collapsed)
        _presetQuick.IsChecked = True
        UpdatePresetHint()

        ApplyOptionShape()
        ApplyFdsecShape()
        ApplyBackupShape()
        UpdateParamsVisibility()
        ApplyDestructiveAccent()
    End Sub

    Private Sub ApplyOptionShape()
        If _job Is Nothing Then Return
        Dim verb = If(IsDisk(), "", If(IsPrune(), "prune", _job.DefaultVerb))
        _prunePanel.Visibility = If(IsCleanJob(), Visibility.Visible, Visibility.Collapsed)
        _diskPanel.Visibility = If(IsDisk(), Visibility.Visible, Visibility.Collapsed)
        If IsDisk() Then _diskPanel.Configure(_job.DefaultVerb)
        _backupPanel.Visibility = If(IsBackup(), Visibility.Visible, Visibility.Collapsed)
        If IsBackup() Then _backupPanel.Configure(_job.DefaultVerb)
        _inspectPanel.Visibility = If(IsInspect(), Visibility.Visible, Visibility.Collapsed)

        SetVis(_optionsCheckAutoDel, verb = "test" OrElse verb = "fill")
        SetVis(_optionsCheckNoDel, verb = "speed")
        SetVis(_optionsCheckShort, verb = "info" OrElse verb = "speed")
        SetVis(_optionsCheckVerify, verb = "fill")
        SetVis(_optionsCheckProbeFix, verb = "probe")
        SetVis(_optionsCheckForceFormat, verb = "recover")
        SetVis(_optionsCheckNoHist, Not IsFdsec() AndAlso Not IsDisk())
        _optionChecksShown = AnyOptionCheckRequested(verb)
        ApplyRunModeShape(If(IsInspect(), _inspectPanel.ActiveVerb, verb))

        _showsDup = (verb = "cd")
        _showsCompare = (verb = "compare")
        _showsCopy = (verb = "copy")
        _showsCheck = (verb = "check")
        _dupRow.Visibility = If(_showsDup, Visibility.Visible, Visibility.Collapsed)
        _cmpRow.Visibility = If(_showsCompare, Visibility.Visible, Visibility.Collapsed)
        _copyRow.Visibility = If(_showsCopy, Visibility.Visible, Visibility.Collapsed)
        _checkOptions.Visibility = If(_showsCheck, Visibility.Visible, Visibility.Collapsed)

        _sizeLabel.Text = If(verb = "test", L("shell_lbl_params_count"), L("shell_lbl_params_size"))
        AutomationProperties.SetName(_sizeBox, _sizeLabel.Text)
        Dim sizePlaceholder = If(verb = "test", L("shell_placeholder_count_default"), L("shell_placeholder_size_default"))
        If _sizePlaceholder IsNot Nothing Then
            _sizePlaceholder.Text = sizePlaceholder
            _sizePlaceholder.Visibility = If(String.IsNullOrEmpty(_sizeBox.Text) AndAlso Not String.IsNullOrEmpty(sizePlaceholder),
                                             Visibility.Visible, Visibility.Collapsed)
        End If
        AutomationProperties.SetHelpText(_sizeBox, sizePlaceholder)

        UpdateOptionExclusions()
        UpdateOptionNotices()
    End Sub

    Private Shared Sub SetVis(el As UIElement, visible As Boolean)
        el.Visibility = If(visible, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Private Sub UpdateSizeRowVisibility()
        If _job Is Nothing Then Return
        Dim verb = _job.DefaultVerb
        _showsSize = (verb = "fill") OrElse ((verb = "speed" OrElse verb = "test") AndAlso _presetCustom.IsChecked.GetValueOrDefault())
        _sizeRow.Visibility = If(_showsSize, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Private Function AnyOptionCheckRequested(verb As String) As Boolean
        If IsDisk() Then Return False
        Select Case verb
            Case "test", "speed", "fill", "info", "probe", "recover", "wipe"
                Return True
            Case Else
                Return Not IsFdsec()
        End Select
    End Function

    Private Sub UpdateOptionExclusions()
        If _job Is Nothing Then Return
        _optionsCheckAutoDel.IsEnabled = True
        _optionsCheckNoDel.IsEnabled = True

        If _job.DefaultVerb = "fill" Then
            Dim verifying = _optionsCheckVerify.IsChecked.GetValueOrDefault()
            _sizeBox.IsEnabled = Not verifying
            _optionsCheckAutoDel.IsEnabled = Not verifying
            ApplyRunModeShape("fill")
        End If

        If _job.DefaultVerb = "cd" Then
            Dim mv = _dupActionMove.IsChecked.GetValueOrDefault()
            _dupMoveBox.IsEnabled = mv
            _dupMoveBrowseBtn.IsEnabled = mv
            _dupListBox.IsEnabled = _dupListCheck.IsChecked.GetValueOrDefault()
        End If

        UpdateSizeRowVisibility()
    End Sub

    Private Sub UpdateOptionNotices()
        If _job Is Nothing Then Return
        If _dupRuleCombo.SelectedIndex >= 0 Then
            _dupRuleNotice.Text = L(CliRules.DupRuleKeys(_dupRuleCombo.SelectedIndex))
        End If
        If _cmpRuleCombo.SelectedIndex >= 0 Then
            _cmpRuleNotice.Text = L(CliRules.CmpRuleKeys(_cmpRuleCombo.SelectedIndex))
        End If
        If _copyStrategyCombo.SelectedIndex >= 0 Then
            _copyStrategyNotice.Text = L("op_" & CliRules.CopyVerbs(_copyStrategyCombo.SelectedIndex))
        End If
    End Sub

    Private Sub PresetChanged()
        If _suspendEvents Then Return
        UpdatePresetHint()
        UpdateSizeRowVisibility()
        UpdatePlanCard()
    End Sub

    Private Sub UpdatePresetHint()
        If _job Is Nothing Then Return
        Select Case _job.DefaultVerb
            Case "speed"
                _presetHintLabel.Text = L("shell_hint_speed_thorough")
                _presetHintLabel.Visibility = Visibility.Visible
                Dim role = If(_presetThorough.IsChecked.GetValueOrDefault(), "Warning", "TextMuted")
                _presetHintLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(WpfControlKit.TextInk(role)))
            Case "test"
                _presetHintLabel.Text = L("shell_hint_capacity_how")
                _presetHintLabel.Visibility = Visibility.Visible
                _presetHintLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(WpfControlKit.TextInk("TextMuted")))
            Case "checkup"
                Dim full = _presetThorough.IsChecked.GetValueOrDefault()
                _presetHintLabel.Text = L(If(full, "shell_hint_checkup_full", "shell_hint_checkup_quick"))
                _presetHintLabel.Visibility = Visibility.Visible
                Dim role = If(full, "Warning", "TextMuted")
                _presetHintLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(WpfControlKit.TextInk(role)))
            Case "fill"
                _presetHintLabel.Text = L("shell_hint_fill_ssd")
                _presetHintLabel.Visibility = Visibility.Visible
                _presetHintLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(WpfControlKit.TextInk("Warning")))
            Case Else
                _presetHintLabel.Text = ""
                _presetHintLabel.Visibility = Visibility.Collapsed
        End Select
    End Sub

    Private Sub OptionChanged()
        If _suspendEvents Then Return
        UpdateOptionExclusions()
        UpdateOptionNotices()
        If _showsDup Then
            UpdateParamsVisibility()
            UpdateBlastRadius()
        End If
        If _showsCompare Then UpdateParamsVisibility()
        ApplyDestructiveAccent()
        UpdatePlanCard()
    End Sub

    Private Function IsDisk() As Boolean
        Return _job IsNot Nothing AndAlso _job.GroupKey = DiskCommands.GroupKey
    End Function

    Private Function IsFdsec() As Boolean
        If _job Is Nothing Then Return False
        Select Case _job.DefaultVerb
            Case "secure", "unsecure", "reveal" : Return True
            Case Else : Return False
        End Select
    End Function

    Private Function IsBackup() As Boolean
        If _job Is Nothing Then Return False
        Return _job.DefaultVerb = "backup" OrElse _job.DefaultVerb = "restore" OrElse _job.DefaultVerb = "backup verify"
    End Function

    Private Function IsInspect() As Boolean
        Return _job IsNot Nothing AndAlso _job.Id = "rail_job_inspect"
    End Function

    Private Function IsCheckup() As Boolean
        Return _job IsNot Nothing AndAlso _job.DefaultVerb = "checkup"
    End Function

    Private Sub OnInspectModeChanged()
        If _suspendEvents OrElse Not IsInspect() Then Return
        ApplyInspectTargetShape()
        ApplyRunModeShape(_inspectPanel.ActiveVerb)
        UpdatePlanCard()
    End Sub

    Private Sub ApplyInspectTargetShape()
        If Not IsInspect() Then Return
        If _inspectPanel.ActiveVerb = "data" Then
            _targetLabel.Text = L("shell_inspect_data_file")
            WpfControlKit.UpdateGlyphButtonText(_targetBrowseBtn, L("shell_btn_browse_file"), "action.choose-file")
            _targetBrowseFolderBtn.Visibility = Visibility.Collapsed
        ElseIf _inspectPanel.AcceptsFileTarget Then
            _targetLabel.Text = L("shell_lbl_file_or_folder")
            WpfControlKit.UpdateGlyphButtonText(_targetBrowseBtn, L("shell_btn_browse_file"), "action.choose-file")
            _targetBrowseFolderBtn.Visibility = Visibility.Visible
        Else
            _targetLabel.Text = L("shell_lbl_target_drive_folder")
            WpfControlKit.UpdateGlyphButtonText(_targetBrowseBtn, L("shell_btn_browse_folder"), "action.choose-folder")
            _targetBrowseFolderBtn.Visibility = Visibility.Collapsed
        End If
        AutomationProperties.SetName(_targetCombo, _targetLabel.Text)
    End Sub

    ' FILEDO-1238: the Clean job's second mode. Its target is a folder, and the start button only previews.
    Private Function IsCleanJob() As Boolean
        Return _job IsNot Nothing AndAlso _job.Id = "rail_job_clean"
    End Function

    Private Function IsPrune() As Boolean
        Return IsCleanJob() AndAlso _prunePanel.IsPrune
    End Function

    Private Sub OnPruneModeChanged()
        If _suspendEvents OrElse Not IsCleanJob() Then Return
        ApplyPruneShape()
        TargetChanged()
    End Sub

    Private Sub ApplyPruneShape()
        If Not IsCleanJob() Then Return
        Dim was = _suspendEvents
        _suspendEvents = True
        _targetLabel.Text = L(If(IsPrune(), "ui_folder", "shell_lbl_target_drive_folder"))
        AutomationProperties.SetName(_targetCombo, _targetLabel.Text)
        PopulateTargets()
        ApplyOptionShape()
        _suspendEvents = was
        UpdateParamsVisibility()
        ApplyDestructiveAccent()
    End Sub

    Private Sub UpdatePruneApplyButton()
        If _pruneApplyBtn Is Nothing OrElse _prunePanel Is Nothing Then Return
        _pruneApplyBtn.Visibility = If(IsPrune(), Visibility.Visible, Visibility.Collapsed)
        If Not IsPrune() Then Return
        WpfControlKit.UpdateGlyphButtonText(_pruneApplyBtn,
                                            L(If(_prunePanel.Permanent, "shell_prune_btn_permanent", "shell_prune_btn_recycle")),
                                            "action.delete")
        _pruneApplyBtn.IsEnabled = _startBtn.IsEnabled
        _pruneApplyBtn.ToolTip = "filedo.exe " & ArgQuoting.JoinArgs(PruneArgs(apply:=True))
        WpfControlKit.ApplyButtonTone(_pruneApplyBtn, If(_pruneApplyBtn.IsEnabled, "Danger", Nothing))
    End Sub

    Private Function PruneArgs(apply As Boolean) As List(Of String)
        Dim args = _prunePanel.Rules().ToArgs(GetRawTarget(), apply)
        If _optionsCheckNoHist.IsChecked.GetValueOrDefault() Then args.Add("nohist")
        Return args
    End Function

    Private Async Sub PruneApplyBtn_Click(sender As Object, e As RoutedEventArgs)
        If _controller Is Nothing OrElse _controller.JobRun.IsRunning OrElse Not IsPrune() Then Return
        Dim args = PruneArgs(apply:=True)
        Dim question = DestructiveDialogs.PruneFolder(_dict, GetRawTarget(), _prunePanel.Permanent)
        ' Nothing starts that is no longer what the question was asked about.
        If WpfShellDialogs.Ask(OwnerHandle(), question) <> 0 OrElse _controller.JobRun.IsRunning OrElse
           Not PruneArgs(apply:=True).SequenceEqual(args) Then Return
        _suppressKeepOnUnload = True
        Dim form = CaptureKeptInput()
        _controller.SaveKeptInput(_jobId, form)
        Dim res = Await _controller.JobRun.StartRunAsync(
            _jobId, L("shell_prune_mode"), "prune",
            False, False, False, False, GetRawTarget(),
            args, Nothing, False, dupResultPlanPath:="")
        RememberRun(res, args, form)
        _suppressKeepOnUnload = False
    End Sub

    Private Function BackupWantsPassword() As Boolean
        If Not IsBackup() Then Return False
        If _job.DefaultVerb = "backup" Then Return _backupPanel.Sealed
        Return GetRawTarget().EndsWith(".fd-sec", StringComparison.OrdinalIgnoreCase)
    End Function

    Private Function BackupIsDestructiveNow() As Boolean
        Return IsBackup() AndAlso _backupPanel.IsDestructiveNow()
    End Function

    Private Function DupIsMoveNow() As Boolean
        If _job Is Nothing OrElse _job.DefaultVerb <> "cd" Then Return False
        Return _dupActionMove.IsChecked.GetValueOrDefault()
    End Function

    Private Function DupIsDestructiveNow() As Boolean
        If _job Is Nothing OrElse _job.DefaultVerb <> "cd" Then Return False
        Return _dupActionDelete.IsChecked.GetValueOrDefault() OrElse _dupActionMove.IsChecked.GetValueOrDefault()
    End Function

    Private Function DupConfirmWord() As String
        Return If(_dupActionMove.IsChecked.GetValueOrDefault(), DupMoveWord, DupDeleteWord)
    End Function

    Private Function CmpIsDestructiveNow() As Boolean
        If _job Is Nothing OrElse _job.DefaultVerb <> "compare" Then Return False
        Return _cmpRuleCombo.SelectedIndex > 0
    End Function

    Private Function FdsecIsDestructiveNow() As Boolean
        If Not IsFdsec() Then Return False
        If _job.DefaultVerb = "secure" Then Return _fdsecDelRadio.IsChecked.GetValueOrDefault() OrElse _fdsecWipeRadio.IsChecked.GetValueOrDefault()
        If _job.DefaultVerb = "unsecure" Then Return _fdsecDelContainerCheck.IsChecked.GetValueOrDefault()
        Return False
    End Function

    Private Function FdsecNeedsTypedConfirm() As Boolean
        Return IsFdsec() AndAlso _job.DefaultVerb = "secure" AndAlso _fdsecWipeRadio.IsChecked.GetValueOrDefault()
    End Function

    Private Function DiskIsDestructiveNow() As Boolean
        Return IsDisk() AndAlso _diskPanel.IsDestructiveNow(_job.IsDestructive)
    End Function

    Private Function NeedsDriveConfirm() As Boolean
        If _job Is Nothing Then Return False
        Return _job.DefaultVerb = "probe" OrElse _job.DefaultVerb = "recover"
    End Function

    Private Sub ApplyBackupShape()
        If Not IsBackup() Then Return
        Dim wantsPw = BackupWantsPassword()
        Dim sealing = _backupPanel.Sealed
        _credRow.Visibility = If(wantsPw, Visibility.Visible, Visibility.Collapsed)
        _credConfirmLabel.Visibility = If(sealing, Visibility.Visible, Visibility.Collapsed)
        _credConfirmPair.Host.Visibility = If(sealing, Visibility.Visible, Visibility.Collapsed)
        _fdsecRow.Visibility = If(wantsPw, Visibility.Visible, Visibility.Collapsed)
        For Each child As UIElement In _fdsecRow.Children
            child.Visibility = If(child Is _credHintLabel, Visibility.Visible, Visibility.Collapsed)
        Next
        If Not wantsPw AndAlso (_credPair.Text <> "" OrElse _credConfirmPair.Text <> "") Then
            _suspendEvents = True
            _credPair.Text = ""
            _credConfirmPair.Text = ""
            _suspendEvents = False
        End If
        Dim wantsDest = (_job.DefaultVerb <> "backup verify")
        _secondTargetLabel.Visibility = If(wantsDest, Visibility.Visible, Visibility.Collapsed)
        _secondTargetGrid.Visibility = If(wantsDest, Visibility.Visible, Visibility.Collapsed)
        If wantsDest Then
            _secondTargetLabel.Text = If(_job.DefaultVerb = "backup", L("shell_bk_dest"), L("shell_rs_dest"))
            AutomationProperties.SetName(_secondTargetBox, _secondTargetLabel.Text)
        End If
        UpdateCredentialNotice()
    End Sub

    Private Sub ApplyFdsecShape()
        Dim fdsec = IsFdsec()
        _credRow.Visibility = If(fdsec, Visibility.Visible, Visibility.Collapsed)
        _fdsecRow.Visibility = If(fdsec, Visibility.Visible, Visibility.Collapsed)
        _fdsecNoticeLabel.Visibility = Visibility.Visible
        _credHintLabel.Visibility = Visibility.Visible
        If Not fdsec Then
            _secondTargetLabel.Text = L("shell_lbl_dest")
            _wipeConfirmLabel.Text = L("shell_wipe_confirm_hint")
            Return
        End If

        Dim verb = _job.DefaultVerb
        _credConfirmLabel.Visibility = If(verb = "secure", Visibility.Visible, Visibility.Collapsed)
        _credConfirmPair.Host.Visibility = If(verb = "secure", Visibility.Visible, Visibility.Collapsed)

        SetVis(_fdsecOriginalLabel, verb = "secure")
        SetVis(_fdsecKeepRadio, verb = "secure")
        SetVis(_fdsecDelRadio, verb = "secure")
        SetVis(_fdsecWipeRadio, verb = "secure")
        SetVis(_fdsecRenameCheck, verb = "secure")
        SetVis(_fdsecDelContainerCheck, verb = "unsecure")
        SetVis(_fdsecKeepCopyCheck, verb = "reveal")
        SetVis(_fdsecRwCheck, verb = "reveal")

        Dim wantsDest = (verb = "secure" OrElse verb = "unsecure")
        _secondTargetLabel.Visibility = If(wantsDest, Visibility.Visible, Visibility.Collapsed)
        _secondTargetGrid.Visibility = If(wantsDest, Visibility.Visible, Visibility.Collapsed)
        _secondTargetLabel.Text = If(verb = "unsecure", L("shell_fdsec_unsecure_dest"), L("shell_fdsec_dest"))
        AutomationProperties.SetName(_secondTargetBox, _secondTargetLabel.Text)

        Select Case verb
            Case "reveal" : _fdsecNoticeLabel.Text = L("shell_fdsec_reveal_where")
            Case "secure" : _fdsecNoticeLabel.Text = L("shell_fdsec_secure_note")
            Case Else : _fdsecNoticeLabel.Text = L("shell_fdsec_unsecure_note")
        End Select

        UpdateCredentialNotice()
        UpdateFdsecExclusions()
    End Sub

    Private Sub UpdateFdsecExclusions()
        If Not IsFdsec() Then Return
        If _job.DefaultVerb = "secure" Then
            Dim named = _fdsecRenameCheck.IsChecked.GetValueOrDefault()
            _secondTargetBox.IsEnabled = Not named
            _secondTargetBrowseBtn.IsEnabled = Not named
            If named Then _secondTargetBox.Text = ""
        Else
            _secondTargetBox.IsEnabled = True
            _secondTargetBrowseBtn.IsEnabled = True
        End If

        If _job.DefaultVerb = "reveal" Then
            _fdsecKeepCopyCheck.IsEnabled = Not _fdsecRwCheck.IsChecked.GetValueOrDefault()
            _fdsecRwCheck.IsEnabled = Not _fdsecKeepCopyCheck.IsChecked.GetValueOrDefault()
        End If
    End Sub

    Private Sub CredentialChanged()
        If _suspendEvents Then Return
        UpdateCredentialNotice()
        UpdatePlanCard()
    End Sub

    Private Sub FdsecOptionChanged()
        If _suspendEvents Then Return
        UpdateFdsecExclusions()
        UpdateParamsVisibility()
        ApplyDestructiveAccent()
        UpdatePlanCard()
    End Sub

    Private Sub UpdateCredentialNotice()
        Dim isCreating = _job IsNot Nothing AndAlso
                         (_job.DefaultVerb = "secure" OrElse (IsBackup() AndAlso _backupPanel.Sealed))
        Dim role = "TextMuted"
        Dim key = FdsecResults.CredentialNoticeKey(isCreating, _credPair.Text, _credConfirmPair.Text, role)
        If key = "" Then
            _credNoticeLabel.Text = ""
            _credNoticeLabel.Visibility = Visibility.Collapsed
            Return
        End If
        _credNoticeLabel.Text = L(key)
        _credNoticeLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(WpfControlKit.TextInk(role)))
        _credNoticeLabel.Visibility = Visibility.Visible
    End Sub

    Private Sub UpdateParamsVisibility()
        If _job Is Nothing Then Return
        Dim any = _showsPresets OrElse _showsSize OrElse _showsDup OrElse _showsCompare OrElse
                  _showsCopy OrElse _showsCheck OrElse _job.IsDestructive OrElse IsFdsec() OrElse
                  _optionChecksShown OrElse IsDisk() OrElse IsBackup() OrElse IsInspect() OrElse
                  (_runModeRow.Visibility = Visibility.Visible)
        _paramsCard.Visibility = If(any, Visibility.Visible, Visibility.Collapsed)
        _planHeader.Text = If(any, L("shell_step3_check"), L("shell_step2_check"))
        _paramsHeader.Text = L("shell_step2_params")
        If _job.TargetKind = JobDefinition.TargetType.None Then
            _paramsHeader.Text = L("shell_step1_params")
            _planHeader.Text = If(any, L("shell_step2_check"), L("shell_step1_check"))
        End If

        If IsFdsec() Then
            _wipeConfirmLabel.Text = L("shell_fdsec_wipe_confirm")
            _wipeConfirmRow.Visibility = If(FdsecNeedsTypedConfirm(), Visibility.Visible, Visibility.Collapsed)
            If _wipeConfirmRow.Visibility <> Visibility.Visible Then _wipeConfirmBox.Text = ""
        End If

        If _job.DefaultVerb = "cd" Then
            Dim destructive = DupIsDestructiveNow()
            Dim word = If(destructive, DupConfirmWord(), "")
            If word <> _dupWordAsked Then _wipeConfirmBox.Text = ""
            _dupWordAsked = word
            _wipeConfirmLabel.Text = If(_dupActionMove.IsChecked.GetValueOrDefault(), L("shell_dup_move_confirm"), L("shell_dup_delete_confirm"))
            _wipeConfirmRow.Visibility = If(destructive, Visibility.Visible, Visibility.Collapsed)
        End If

        If _job.DefaultVerb = "compare" Then
            Dim destructive = CmpIsDestructiveNow()
            If Not destructive Then _wipeConfirmBox.Text = ""
            _wipeConfirmLabel.Text = L("shell_cmp_delete_confirm")
            _wipeConfirmRow.Visibility = If(destructive, Visibility.Visible, Visibility.Collapsed)
        End If

        If NeedsDriveConfirm() Then
            _wipeConfirmLabel.Text = L("shell_probe_confirm_hint")
            _wipeConfirmRow.Visibility = Visibility.Visible
        End If

        AutomationProperties.SetName(_wipeConfirmBox, _wipeConfirmLabel.Text)
    End Sub

    Private Function IsDestructiveNow() As Boolean
        Return (_job IsNot Nothing AndAlso _job.IsDestructive AndAlso Not IsPrune()) OrElse
               FdsecIsDestructiveNow() OrElse DupIsDestructiveNow() OrElse
               CmpIsDestructiveNow() OrElse DiskIsDestructiveNow() OrElse BackupIsDestructiveNow()
    End Function

    Private Function StartButtonTone() As String
        If _startBtn Is Nothing OrElse Not _startBtn.IsEnabled Then Return Nothing
        Return If(IsDestructiveNow(), "Danger", "Accent")
    End Function

    Private Sub ApplyStartButtonTone()
        If _startBtn Is Nothing Then Return
        WpfControlKit.ApplyButtonTone(_startBtn, StartButtonTone())
    End Sub

    Private Sub UpdateWipeMismatchHint()
        If _wipeConfirmMismatchLabel Is Nothing Then Return
        If _job IsNot Nothing AndAlso _job.Id = "rail_job_wipe" AndAlso _wipeConfirmRow.Visibility = Visibility.Visible Then
            Dim typed = _wipeConfirmBox.Text.Trim()
            _wipeConfirmMismatchLabel.Visibility = If(typed <> "" AndAlso typed <> "WIPE", Visibility.Visible, Visibility.Collapsed)
        Else
            _wipeConfirmMismatchLabel.Visibility = Visibility.Collapsed
        End If
    End Sub

    Private Sub ApplyDestructiveAccent()
        Dim destructive = IsDestructiveNow()
        WpfControlKit.SetCardAccent(_paramsCard, destructive)
        WpfControlKit.SetCardAccent(_planCard, destructive)
        ApplyStartButtonTone()
    End Sub

    ' ---- Drive listing & target resolution ----

    Private Sub PopulateTargets()
        _driveListGeneration += 1
        _targetCombo.Items.Clear()
        _targetFromOutside = False
        If _job Is Nothing Then Return
        If _job.TargetKind <> JobDefinition.TargetType.Drive OrElse IsPrune() Then
            _targetCombo.Text = ""
            Return
        End If

        Dim letters As New List(Of String)()
        Try
            For Each d In DriveInfo.GetDrives()
                letters.Add(d.Name)
            Next
        Catch ex As Exception
            ShellLog.Write("list drives", ex)
        End Try
        For Each letter In letters
            _targetCombo.Items.Add(letter)
        Next
        If _targetCombo.Items.Count > 0 Then _targetCombo.SelectedIndex = 0
        If DriveReadsEnabled Then StartDriveReads(letters, _driveListGeneration)
    End Sub

    Private Sub StartDriveReads(letters As List(Of String), generation As Integer)
        For i = 0 To letters.Count - 1
            Dim row = i
            ReadDriveOnce(letters(i)).ContinueWith(
                Sub(read As Task(Of DriveFacts))
                    Dispatcher.BeginInvoke(DispatcherPriority.Background,
                                           Sub() ApplyDriveFacts(generation, row, read.Result))
                End Sub, TaskScheduler.Default)
        Next
    End Sub

    Private Shared Function ReadDriveOnce(name As String) As Task(Of DriveFacts)
        SyncLock _driveReads
            Dim running As Task(Of DriveFacts) = Nothing
            If _driveReads.TryGetValue(name, running) AndAlso Not running.IsCompleted Then Return running
            running = Task.Factory.StartNew(Of DriveFacts)(Function() ReadDrive(name), CancellationToken.None,
                                                           TaskCreationOptions.LongRunning, TaskScheduler.Default)
            _driveReads(name) = running
            Return running
        End SyncLock
    End Function

    Private Shared Function ReadDrive(name As String) As DriveFacts
        Dim facts As New DriveFacts()
        Try
            Dim d As New DriveInfo(name)
            If Not d.IsReady Then Return facts
            facts.Label = If(String.IsNullOrEmpty(d.VolumeLabel), d.DriveType.ToString(), d.VolumeLabel)
            facts.FileSystem = d.DriveFormat
            facts.SizeGb = d.TotalSize / (1024.0 * 1024.0 * 1024.0)
            facts.FreeGb = d.TotalFreeSpace / (1024.0 * 1024.0 * 1024.0)
            facts.Ready = True
        Catch ex As Exception
            ShellLog.Write("read drive", ex)
        End Try
        Return facts
    End Function

    Private Sub ApplyDriveFacts(generation As Integer, index As Integer, facts As DriveFacts)
        If generation <> _driveListGeneration OrElse facts Is Nothing OrElse Not facts.Ready Then Return
        If index < 0 OrElse index >= _targetCombo.Items.Count Then Return

        Dim bare = CStr(_targetCombo.Items(index))
        Dim row = Localization.Format(L("shell_drive_row_fmt"), bare, facts.Label, facts.FileSystem, facts.SizeGb, facts.FreeGb)
        Dim shown = _targetCombo.Text
        Dim follows = Not _targetFromOutside AndAlso String.Equals(shown, bare, StringComparison.Ordinal)

        _rewritingDriveRow = True
        Try
            _targetCombo.Items(index) = row
            If follows Then
                _targetCombo.SelectedIndex = index
                _targetCombo.Text = row
            ElseIf _targetCombo.Text <> shown Then
                _targetCombo.Text = shown
            End If
        Finally
            _rewritingDriveRow = False
        End Try

        If _controller Is Nothing OrElse Not _controller.JobRun.IsRunning Then UpdatePlanCard()
    End Sub

    Private Function ListedDriveInBox() As String
        If _job Is Nothing OrElse _job.TargetKind <> JobDefinition.TargetType.Drive OrElse _targetFromOutside Then Return Nothing
        Dim text = _targetCombo.Text
        For Each item In _targetCombo.Items
            Dim row = TryCast(item, String)
            If row IsNot Nothing AndAlso row.Length >= 2 AndAlso row(1) = ":"c AndAlso
               String.Equals(row, text, StringComparison.Ordinal) Then Return row.Substring(0, 2)
        Next
        Return Nothing
    End Function

    Private Function SelectDriveRow(drive As String) As Boolean
        For i = 0 To _targetCombo.Items.Count - 1
            If CStr(_targetCombo.Items(i)).StartsWith(drive, StringComparison.OrdinalIgnoreCase) Then
                _targetFromOutside = False
                _targetCombo.SelectedIndex = i
                Return True
            End If
        Next
        Return False
    End Function

    Private Sub OnTargetComboChanged()
        If _suspendEvents OrElse _rewritingDriveRow Then Return
        If _targetCombo.SelectedItem IsNot Nothing Then
            _targetFromOutside = False
        End If
        TargetChanged()
    End Sub

    Private Sub OnTargetTextEdited()
        If _suspendEvents OrElse _rewritingDriveRow Then Return
        If _targetCombo.SelectedItem Is Nothing OrElse Not String.Equals(_targetCombo.Text, CStr(_targetCombo.SelectedItem), StringComparison.Ordinal) Then
            _targetFromOutside = True
        End If
        TargetChanged()
    End Sub

    Public Sub SetTarget(path As String)
        _targetFromOutside = True
        _targetCombo.Text = If(path, "")
        TargetChanged()
    End Sub

    Private Function TargetText() As String
        Dim text = If(_targetCombo.Text, "").Trim()
        If String.IsNullOrEmpty(text) Then Return ""
        For Each item In _targetCombo.Items
            Dim row = TryCast(item, String)
            If row IsNot Nothing AndAlso row.Length >= 2 AndAlso row(1) = ":"c AndAlso
               String.Equals(row.Trim(), text, StringComparison.Ordinal) Then
                If _targetFromOutside AndAlso row.Length <= 3 Then Exit For
                Return row.Substring(0, 2)
            End If
        Next
        Return text
    End Function

    Private Function GetRawTarget() As String
        If _job IsNot Nothing AndAlso _job.TargetKind = JobDefinition.TargetType.None Then Return ""
        Dim text = TargetText()
        If text = "" Then Return ""
        Return If(TargetPath.Resolve(text), text)
    End Function

    Private Function TargetRefused() As Boolean
        Dim text = TargetText()
        Return text <> "" AndAlso TargetPath.Resolve(text) Is Nothing
    End Function

    Private Shared Function ResolvedOrRaw(text As String) As String
        If String.IsNullOrWhiteSpace(text) Then Return ""
        Return If(TargetPath.Resolve(text), text.Trim())
    End Function

    Private Function SecondPathsRefused() As Boolean
        Dim wantsDest = _job IsNot Nothing AndAlso
                        (_job.TargetKind = JobDefinition.TargetType.SourceAndTarget OrElse
                         (IsBackup() AndAlso _job.DefaultVerb <> "backup verify") OrElse
                         (IsFdsec() AndAlso (_job.DefaultVerb = "secure" OrElse _job.DefaultVerb = "unsecure")))
        If wantsDest AndAlso _secondTargetBox.IsEnabled AndAlso _secondTargetBox.Text.Trim() <> "" AndAlso
           TargetPath.Resolve(_secondTargetBox.Text) Is Nothing Then Return True
        If _showsDup AndAlso _dupActionMove.IsChecked.GetValueOrDefault() AndAlso _dupMoveBox.Text.Trim() <> "" AndAlso
           TargetPath.Resolve(_dupMoveBox.Text) Is Nothing Then Return True
        If IsInspect() AndAlso _inspectPanel.HasRefusedPath() Then Return True
        Return False
    End Function

    Private Sub TargetChanged()
        If _rewritingDriveRow Then Return
        If IsDisk() Then _diskPanel.ForgetConfirmation()
        If IsBackup() Then
            _backupPanel.SetTarget(GetRawTarget())
            ApplyBackupShape()
        End If
        ScheduleDiskFacts()
        ScheduleDriveHealthRead()
        UpdatePlanCard()
        UpdateBlastRadius()
    End Sub

    Private Sub ScheduleDriveHealthRead()
        If _jobId <> "rail_job_info" Then
            _driveHealthCard.Visibility = Visibility.Collapsed
            Return
        End If
        Dim drive = DriveHealthProbe.NormalizeDriveToken(GetRawTarget())
        If drive = "" OrElse TargetRefused() Then
            _driveHealthGeneration += 1
            If _driveHealthTimer IsNot Nothing Then _driveHealthTimer.Stop()
            _driveHealthTarget = ""
            _driveHealthCard.Clear()
            Return
        End If
        If String.Equals(drive, _driveHealthTarget, StringComparison.OrdinalIgnoreCase) AndAlso _driveHealthCard.HasReport Then
            _driveHealthCard.Visibility = Visibility.Visible
            Return
        End If
        _driveHealthGeneration += 1
        If _driveHealthTimer IsNot Nothing Then _driveHealthTimer.Stop()
        _driveHealthTarget = drive
        _driveHealthCard.SetLoading(drive)
        If Not DriveHealthProbe.Enabled Then Return
        If _driveHealthTimer Is Nothing Then
            _driveHealthTimer = New DispatcherTimer() With {.Interval = TimeSpan.FromMilliseconds(150)}
            AddHandler _driveHealthTimer.Tick, AddressOf StartDriveHealthRead
        End If
        _driveHealthTimer.Start()
    End Sub

    Private Sub StartDriveHealthRead(sender As Object, e As EventArgs)
        _driveHealthTimer.Stop()
        Dim generation = _driveHealthGeneration
        Dim drive = _driveHealthTarget
        Task.Run(
            Sub()
                Dim report = DriveHealthProbe.Query(drive)
                Dispatcher.BeginInvoke(DispatcherPriority.Background,
                                       Sub()
                                           If generation <> _driveHealthGeneration Then Return
                                           _driveHealthCard.SetReport(report)
                                       End Sub)
            End Sub)
    End Sub

    Private Sub ScheduleDiskFacts()
        If Not IsDisk() OrElse Not DiskCommands.ActsOnContainer(_job.DefaultVerb) Then Return
        Dim path = GetRawTarget()
        If String.Equals(path, _diskFactsPath, StringComparison.OrdinalIgnoreCase) AndAlso _diskPanel.Facts IsNot Nothing Then Return
        _diskFactsGeneration += 1
        If _diskFactsTimer IsNot Nothing Then _diskFactsTimer.Stop()
        If Not DiskCommands.IsFddPath(path) OrElse TargetRefused() Then
            _diskFactsPath = ""
            _diskPanel.ClearFacts()
            Return
        End If
        _diskFactsPath = path
        _diskPanel.SetFactsChecking(path)
        If Not DiskProbe.Enabled Then
            _diskPanel.SetFacts(ContainerFacts.Unknown(path))
            Return
        End If
        If _diskFactsTimer Is Nothing Then
            _diskFactsTimer = New DispatcherTimer() With {.Interval = TimeSpan.FromMilliseconds(400)}
            AddHandler _diskFactsTimer.Tick, AddressOf StartDiskFactsRead
        End If
        _diskFactsTimer.Start()
    End Sub

    Private Sub StartDiskFactsRead(sender As Object, e As EventArgs)
        _diskFactsTimer.Stop()
        Dim generation = _diskFactsGeneration
        Dim path = _diskFactsPath
        Task.Run(Sub()
                     Dim f = DiskProbe.Info(path)
                     Dispatcher.BeginInvoke(DispatcherPriority.Normal,
                                            Sub()
                                                If generation <> _diskFactsGeneration Then Return
                                                _diskPanel.SetFacts(f)
                                                ApplyDestructiveAccent()
                                                UpdatePlanCard()
                                            End Sub)
                 End Sub)
    End Sub

    ' ---- Blast-radius pre-count ----

    Private Function CountsTarget() As Boolean
        If _job Is Nothing Then Return False
        If _job.DefaultVerb = "wipe" Then Return True
        Return _job.DefaultVerb = "cd" AndAlso _dupActionDelete.IsChecked.GetValueOrDefault()
    End Function

    Private Sub UpdateBlastRadius()
        Dim target = GetRawTarget()
        If Not CountsTarget() OrElse target = "" OrElse TargetRefused() OrElse
           (_job.DefaultVerb = "wipe" AndAlso WipeSafety.DangerKey(target) <> "") Then
            If _countingCts IsNot Nothing Then
                _countingCts.Cancel()
                _countingCts = Nothing
            End If
            _countedFiles = -1
            _countedFolders = -1
            _blastRadiusRow.Visibility = Visibility.Collapsed
            _skipCountBtn.Visibility = Visibility.Collapsed
            Return
        End If
        StartBlastRadiusCount()
    End Sub

    Private Sub StartBlastRadiusCount()
        If _countingCts IsNot Nothing Then _countingCts.Cancel()
        _countingCts = New CancellationTokenSource()
        Dim token = _countingCts.Token
        Dim target = GetRawTarget()
        If TargetPath.IsDriveToken(target) Then target &= "\"

        _countedFiles = -1
        _countedFolders = -1
        _blastRadiusRow.Visibility = Visibility.Visible
        _skipCountBtn.Visibility = Visibility.Visible
        _blastRadiusLabel.Text = L("shell_blast_counting")
        UpdatePlanCard()

        Task.Run(
            Sub()
                Try
                    If Not Directory.Exists(target) Then
                        Dispatcher.BeginInvoke(DispatcherPriority.Background, Sub() CountNotFinished(token))
                        Return
                    End If
                    Dim files As Long = 0
                    Dim folders As Long = 0
                    Dim bytes As Long = 0
                    Dim di As New DirectoryInfo(target)
                    For Each entry In di.EnumerateFileSystemInfos("*", SearchOption.AllDirectories)
                        If token.IsCancellationRequested Then Return
                        Dim fi = TryCast(entry, FileInfo)
                        If fi IsNot Nothing Then
                            files += 1
                            bytes += fi.Length
                        Else
                            folders += 1
                        End If
                    Next
                    Dispatcher.BeginInvoke(DispatcherPriority.Background,
                                           Sub()
                                               If Not token.IsCancellationRequested Then CountFinished(files, folders, bytes)
                                           End Sub)
                Catch ex As Exception
                    Dispatcher.BeginInvoke(DispatcherPriority.Background, Sub() CountNotFinished(token))
                End Try
            End Sub, token)
    End Sub

    Private Sub CountFinished(files As Long, folders As Long, bytes As Long)
        _countedFiles = files
        _countedFolders = folders
        _skipCountBtn.Visibility = Visibility.Collapsed
        If files = 0 AndAlso folders = 0 Then
            _blastRadiusLabel.Text = L("shell_blast_nothing")
        Else
            _blastRadiusLabel.Text = Localization.Format(L("shell_blast_result_fmt"), files, bytes / (1024.0 * 1024.0), folders)
        End If
        UpdatePlanCard()
    End Sub

    Private Sub CountNotFinished(token As CancellationToken)
        If token.IsCancellationRequested Then Return
        _countedFiles = -1
        _countedFolders = -1
        _skipCountBtn.Visibility = Visibility.Collapsed
        _blastRadiusLabel.Text = L("shell_blast_not_counted")
        UpdatePlanCard()
    End Sub

    Private Function WipeTargetIsEmpty() As Boolean
        Return _job IsNot Nothing AndAlso _job.DefaultVerb = "wipe" AndAlso _countedFiles = 0 AndAlso _countedFolders = 0
    End Function

    Private Sub SkipCounting()
        If _countingCts IsNot Nothing Then
            _countingCts.Cancel()
            _countingCts = Nothing
        End If
        _countedFiles = -1
        _countedFolders = -1
        _skipCountBtn.Visibility = Visibility.Collapsed
        _blastRadiusLabel.Text = L("shell_blast_not_counted")
        UpdatePlanCard()
    End Sub

    Private Sub OnFileDragEnter(sender As Object, e As DragEventArgs)
        e.Effects = If(e.Data.GetDataPresent(DataFormats.FileDrop), DragDropEffects.Link, DragDropEffects.None)
        e.Handled = True
    End Sub

    Private Sub OnFileDrop(sender As Object, e As DragEventArgs)
        Try
            Dim paths = TryCast(e.Data.GetData(DataFormats.FileDrop), String())
            If paths Is Nothing OrElse paths.Length = 0 Then Return
            SetTarget(paths(0))
            If paths.Length > 1 AndAlso _secondTargetGrid.Visibility = Visibility.Visible Then _secondTargetBox.Text = paths(1)
        Catch
        End Try
    End Sub

    ' ---- Plan card & gating ----

    Private Sub UpdatePlanCard()
        If _job Is Nothing Then Return
        Dim target = GetRawTarget()

        If _job.TargetKind = JobDefinition.TargetType.SourceAndTarget Then
            Dim secondTarget = _secondTargetBox.Text.Trim()
            _touchesLabel.Text = Localization.Format(
                Localization.Multiline(L("shell_touches_pair_fmt")),
                If(target = "", L("shell_target_none"), target),
                If(secondTarget = "", L("shell_target_none"), secondTarget))
        Else
            _touchesLabel.Text = Localization.Format(L("shell_touches_fmt"), If(target = "", L("shell_target_none"), target))
        End If

        Dim reversibility = _job.Reversibility
        If IsFdsec() Then
            If _fdsecWipeRadio.IsChecked.GetValueOrDefault() Then
                reversibility = "permanent"
            ElseIf FdsecIsDestructiveNow() Then
                reversibility = "partly reversible"
            End If
        End If
        ' Deleted files stay in the Recycle Bin where the drive has one (FILEDO-0371).
        If DupIsDestructiveNow() OrElse CmpIsDestructiveNow() Then reversibility = "partly reversible"
        If IsDisk() Then reversibility = _diskPanel.ReversibilityNow(reversibility)
        If BackupIsDestructiveNow() Then reversibility = "partly reversible"
        If IsBackup() AndAlso _backupPanel.RetiresBackups Then reversibility = "partly reversible"
        If IsPrune() Then reversibility = If(_prunePanel.Permanent, "permanent", "reversible")
        WpfControlKit.UpdateBadge(_reversibilityBadge, L("shell_rev_" & reversibility.Replace(" ", "_")), "Control", "TextPrimary")

        If DupIsMoveNow() Then
            WpfControlKit.UpdateBadge(_destructiveBadge, L("shell_badge_moves_files"), "WarningTint", "Warning")
            _destructiveBadge.Visibility = Visibility.Visible
        ElseIf IsDestructiveNow() OrElse (IsPrune() AndAlso _prunePanel.Permanent) Then
            WpfControlKit.UpdateBadge(_destructiveBadge, L("shell_badge_destructive"), "DangerTint", "Danger")
            _destructiveBadge.Visibility = Visibility.Visible
        Else
            _destructiveBadge.Visibility = Visibility.Collapsed
        End If
        _elevationBadge.Visibility = If(_job.NeedsElevation, Visibility.Visible, Visibility.Collapsed)

        Dim verb = If(IsPrune(), "prune", _job.DefaultVerb)
        Dim redirected = (verb = "speed" OrElse verb = "fill" OrElse verb = "test" OrElse verb = "clean" OrElse verb = "checkup") AndAlso
                         TargetPath.IsSystemVolumeRoot(target)
        _redirectNoticeLabel.Text = If(verb = "clean", L("shell_redirect_notice_clean"), L("shell_redirect_notice"))
        _redirectNoticeLabel.Visibility = If(redirected, Visibility.Visible, Visibility.Collapsed)
        _dupPreviewPlanNote.Visibility = If(_showsDup AndAlso DupIsDestructiveNow(), Visibility.Visible, Visibility.Collapsed)
        _copyNoOverwriteNote.Visibility = If(_showsCopy, Visibility.Visible, Visibility.Collapsed)

        Dim cmdArgs = BuildCommandArgs(forPreview:=True)
        _commandBox.Text = "filedo.exe " & ArgQuoting.JoinArgs(cmdArgs)
        WpfControlKit.UpdateGlyphButtonText(_startBtn, Localization.Format(L("shell_btn_run_action"), L(_job.LabelKey)))
        If IsPrune() Then WpfControlKit.UpdateGlyphButtonText(_startBtn, L("shell_prune_btn_preview"))
        _startBtn.ToolTip = _commandBox.Text

        UpdateStartButtonState()
        UpdatePruneApplyButton()
    End Sub

    Private Sub ShowRunBlocked(reason As String)
        _runBlockedLabel.Text = If(reason, "")
        _runBlockedLabel.Visibility = If(String.IsNullOrEmpty(reason), Visibility.Collapsed, Visibility.Visible)
    End Sub

    Private Sub UpdateStartButtonState()
        ShowRunBlocked("")
        If _wipeConfirmMismatchLabel IsNot Nothing Then _wipeConfirmMismatchLabel.Visibility = Visibility.Collapsed
        If _job Is Nothing Then
            _startBtn.IsEnabled = False
            Return
        End If

        Dim target = GetRawTarget()
        If String.IsNullOrEmpty(target) AndAlso _job.TargetKind <> JobDefinition.TargetType.None Then
            _startBtn.IsEnabled = False
            _startBtn.ToolTip = L("shell_need_target")
            If _job.Id = "rail_job_wipe" Then
                _wipeConfirmRow.Visibility = Visibility.Visible
                UpdateWipeMismatchHint()
            End If
            Return
        End If

        If TargetRefused() OrElse SecondPathsRefused() Then
            _startBtn.IsEnabled = False
            If _job.Id = "rail_job_wipe" Then _wipeConfirmRow.Visibility = Visibility.Collapsed
            ShowRunBlocked(L("shell_target_not_absolute"))
            _startBtn.ToolTip = _runBlockedLabel.Text
            Return
        End If

        If IsCheckup() AndAlso DriveHealthProbe.NormalizeDriveToken(target) = "" Then
            _startBtn.IsEnabled = False
            ShowRunBlocked(L("shell_need_drive"))
            _startBtn.ToolTip = _runBlockedLabel.Text
            Return
        End If

        If _job.TargetKind = JobDefinition.TargetType.SourceAndTarget AndAlso
           String.IsNullOrEmpty(_secondTargetBox.Text.Trim()) Then
            _startBtn.IsEnabled = False
            _startBtn.ToolTip = L("shell_need_dest")
            Return
        End If

        If IsDisk() Then
            Dim reason = _diskPanel.BlockReason(target)
            _startBtn.IsEnabled = (reason = "")
            If reason <> "" Then
                Dim confirmPrompt = _diskPanel.ConfirmPromptText
                If String.IsNullOrEmpty(confirmPrompt) OrElse Not String.Equals(reason, confirmPrompt, StringComparison.Ordinal) Then
                    ShowRunBlocked(reason)
                End If
                _startBtn.ToolTip = reason
            End If
            Return
        End If

        If IsPrune() Then
            Dim key = _prunePanel.Rules().BlockReasonKey()
            _startBtn.IsEnabled = (key = "")
            If key <> "" Then
                ShowRunBlocked(L(key))
                _startBtn.ToolTip = _runBlockedLabel.Text
            End If
            Return
        End If

        If Not ParametersComplete() Then
            _startBtn.IsEnabled = False
            Return
        End If

        If IsInspect() Then
            Dim key = _inspectPanel.BlockReasonKey(target)
            If key <> "" Then
                _startBtn.IsEnabled = False
                ShowRunBlocked(L(key))
                _startBtn.ToolTip = _runBlockedLabel.Text
                Return
            End If
            _startBtn.IsEnabled = True
            Return
        End If

        If IsBackup() Then
            Dim key = _backupPanel.BlockReasonKey(target, ResolvedOrRaw(_secondTargetBox.Text))
            If key <> "" Then
                _startBtn.IsEnabled = False
                ShowRunBlocked(L(key))
                _startBtn.ToolTip = _runBlockedLabel.Text
                Return
            End If
            If _backupPanel.Sealed AndAlso _credConfirmPair.Text <> _credPair.Text Then
                _startBtn.IsEnabled = False
                _startBtn.ToolTip = L("shell_cred_mismatch")
                Return
            End If
            _startBtn.IsEnabled = True
            Return
        End If

        If _job.Id = "rail_job_wipe" Then
            Dim danger = WipeSafety.DangerKey(target)
            If danger <> "" Then
                _startBtn.IsEnabled = False
                _wipeConfirmRow.Visibility = Visibility.Collapsed
                ShowRunBlocked(Localization.Format(L("shell_wipe_needs_console"), L(danger)))
                _startBtn.ToolTip = _runBlockedLabel.Text
                Return
            End If

            If WipeTargetIsEmpty() Then
                _startBtn.IsEnabled = False
                _wipeConfirmRow.Visibility = Visibility.Collapsed
                ShowRunBlocked(L("shell_blast_nothing"))
                _startBtn.ToolTip = _runBlockedLabel.Text
                Return
            End If
            _wipeConfirmRow.Visibility = Visibility.Visible
            UpdateWipeMismatchHint()
            _startBtn.IsEnabled = (_wipeConfirmBox.Text.Trim() = "WIPE")
            If Not _startBtn.IsEnabled Then _startBtn.ToolTip = L("shell_wipe_confirm_hint")
            Return
        End If

        If NeedsDriveConfirm() Then
            Dim typed = _wipeConfirmBox.Text.Trim().TrimEnd("\"c)
            _startBtn.IsEnabled = String.Equals(typed, target.TrimEnd("\"c), StringComparison.OrdinalIgnoreCase)
            If Not _startBtn.IsEnabled Then _startBtn.ToolTip = L("shell_probe_confirm_hint")
            Return
        End If

        If DupIsDestructiveNow() Then
            _startBtn.IsEnabled = (_wipeConfirmBox.Text.Trim() = DupConfirmWord())
            If Not _startBtn.IsEnabled Then _startBtn.ToolTip = _wipeConfirmLabel.Text
            Return
        End If

        If CmpIsDestructiveNow() Then
            _startBtn.IsEnabled = (_wipeConfirmBox.Text.Trim() = DupDeleteWord)
            If Not _startBtn.IsEnabled Then _startBtn.ToolTip = _wipeConfirmLabel.Text
            Return
        End If

        If IsFdsec() Then
            If _job.DefaultVerb = "secure" AndAlso _credConfirmPair.Text <> _credPair.Text Then
                _startBtn.IsEnabled = False
                _startBtn.ToolTip = L("shell_cred_mismatch")
                Return
            End If
            If FdsecNeedsTypedConfirm() AndAlso _wipeConfirmBox.Text.Trim() <> "WIPE" Then
                _startBtn.IsEnabled = False
                _startBtn.ToolTip = L("shell_fdsec_wipe_confirm")
                Return
            End If
            _startBtn.IsEnabled = True
            Return
        End If

        _startBtn.IsEnabled = True
    End Sub

    Private Function ParametersComplete() As Boolean
        If _showsSize AndAlso _sizeBox.IsEnabled Then
            Dim v = _sizeBox.Text.Trim()
            If _showsPresets AndAlso _presetCustom.IsChecked.GetValueOrDefault() AndAlso v = "" Then
                _startBtn.ToolTip = L("shell_need_size")
                Return False
            End If
            If v <> "" AndAlso Not WpfUiHelpers.IsWholeNumber(v) Then
                _startBtn.ToolTip = L("shell_bad_number")
                Return False
            End If
        End If

        If _showsDup Then
            If _dupActionMove.IsChecked.GetValueOrDefault() AndAlso _dupMoveBox.Text.Trim() = "" Then
                _startBtn.ToolTip = L("shell_need_move_dir")
                Return False
            End If
            If _dupListCheck.IsChecked.GetValueOrDefault() AndAlso _dupListBox.Text.Trim() = "" Then
                _startBtn.ToolTip = L("shell_need_list_file")
                Return False
            End If
        End If

        If _showsCheck AndAlso _checkOptions.HasInvalidNumber() Then
            _startBtn.ToolTip = L("shell_bad_number")
            Return False
        End If

        Return True
    End Function

    Private Function BuildCommandArgs(Optional forPreview As Boolean = False) As List(Of String)
        Dim args As New List(Of String)()
        If _job Is Nothing Then Return args
        Dim target = GetRawTarget()
        Dim hasTarget = Not String.IsNullOrEmpty(target)

        If IsDisk() Then
            args.AddRange(DiskCommands.Build(_job.DefaultVerb, target, _diskPanel.ToOptions()))
            Return args
        End If

        If IsPrune() Then Return PruneArgs(apply:=False)

        If IsInspect() Then
            args.AddRange(_inspectPanel.ToArgs(target))
        Else
        Select Case _job.DefaultVerb
            Case "test", "speed", "fill"
                If hasTarget Then args.Add(target)
                args.Add(_job.DefaultVerb)
                If _job.DefaultVerb = "speed" Then
                    args.Add(SizeArgument("100", "max"))
                ElseIf _job.DefaultVerb = "test" Then
                    args.Add(SizeArgument("100", "1000"))
                ElseIf _optionsCheckVerify.IsChecked.GetValueOrDefault() Then
                    args.Add("verify")
                Else
                    Dim mb = _sizeBox.Text.Trim()
                    args.Add(If(mb = "", "100", mb))
                End If
                If _optionsCheckAutoDel.IsChecked.GetValueOrDefault() AndAlso Not _optionsCheckVerify.IsChecked.GetValueOrDefault() AndAlso
                   _job.DefaultVerb <> "speed" Then args.Add("del")
                If _optionsCheckNoDel.IsChecked.GetValueOrDefault() AndAlso _job.DefaultVerb = "speed" Then args.Add("nodel")
                If _optionsCheckShort.IsChecked.GetValueOrDefault() AndAlso _job.DefaultVerb = "speed" Then args.Add("short")

            Case "checkup"
                args.Add("checkup")
                If hasTarget Then args.Add(target)
                args.Add(If(_presetThorough.IsChecked.GetValueOrDefault(), "full", "quick"))

            Case "info"
                If hasTarget Then args.Add(target)
                args.Add(If(_optionsCheckShort.IsChecked.GetValueOrDefault(), "short", "info"))

            Case "clean"
                If hasTarget Then args.Add(target)
                args.Add("clean")
                args.Add("--yes")

            Case "probe"
                If hasTarget Then args.Add(target)
                args.Add("probe")
                args.Add("yes")
                If _optionsCheckProbeFix.IsChecked.GetValueOrDefault() Then args.Add("fix")

            Case "recover"
                If hasTarget Then args.Add(target)
                args.Add("recover")
                args.Add("yes")
                If _optionsCheckForceFormat.IsChecked.GetValueOrDefault() Then args.Add("format")

            Case "check"
                args.Add("check")
                If hasTarget Then args.Add(target)
                args.AddRange(_checkOptions.ToArgs())

            Case "cd"
                If hasTarget Then args.Add(target)
                args.Add("cd")
                args.AddRange(DuplicateOptionArgs())

            Case "compare"
                args.Add("compare")
                If hasTarget Then args.Add(target)
                Dim dest = ResolvedOrRaw(_secondTargetBox.Text)
                If Not String.IsNullOrEmpty(dest) Then args.Add(dest)
                Dim rule = CliRules.CmpRuleTokens(Math.Max(_cmpRuleCombo.SelectedIndex, 0))
                If rule <> "" Then args.AddRange(rule.Split(" "c))
                If CmpIsDestructiveNow() Then args.Add("--yes")

            Case "copy"
                args.Add(CliRules.CopyVerbs(Math.Max(_copyStrategyCombo.SelectedIndex, 0)))
                If hasTarget Then args.Add(target)
                Dim dest = ResolvedOrRaw(_secondTargetBox.Text)
                If Not String.IsNullOrEmpty(dest) Then args.Add(dest)
                If _copyResumeCheck.IsChecked.GetValueOrDefault() Then args.Add("--resume")

            Case "wipe"
                If hasTarget Then args.Add(target)
                args.Add("wipe")
                args.Add("-y")

            Case "secure", "unsecure", "reveal"
                If hasTarget Then args.Add(target)
                args.Add(_job.DefaultVerb)
                args.AddRange(FdsecOptionArgs())
                If forPreview OrElse Not String.IsNullOrEmpty(_credPair.Text) Then
                    args.Add("pe:" & DiskCommands.CredentialEnvName)
                Else
                    args.Add("p:")
                End If

            Case "backup", "restore"
                args.Add(_job.DefaultVerb)
                If hasTarget Then args.Add(target)
                Dim dest = ResolvedOrRaw(_secondTargetBox.Text)
                If dest <> "" Then
                    args.Add("to")
                    args.Add(dest)
                End If
                args.AddRange(_backupPanel.ToArgs())
                If BackupWantsPassword() Then
                    args.Add(If(forPreview OrElse Not String.IsNullOrEmpty(_credPair.Text), "pe:" & DiskCommands.CredentialEnvName, "p:"))
                End If

            Case "backup verify"
                args.Add("backup")
                args.Add("verify")
                If hasTarget Then args.Add(target)
                If BackupWantsPassword() Then
                    args.Add(If(forPreview OrElse Not String.IsNullOrEmpty(_credPair.Text), "pe:" & DiskCommands.CredentialEnvName, "p:"))
                End If
        End Select
        End If

        If _runModeTurboCheck.Visibility = Visibility.Visible AndAlso _runModeTurboCheck.IsChecked.GetValueOrDefault() Then
            args.Add("--turbo")
        ElseIf _runModeBgCheck.Visibility = Visibility.Visible AndAlso _runModeBgCheck.IsChecked.GetValueOrDefault() Then
            args.Add("--background")
        End If
        If _runModeVerifiedCheck.Visibility = Visibility.Visible AndAlso _runModeVerifiedCheck.IsChecked.GetValueOrDefault() Then
            args.Add("--verified")
        End If
        If Not IsFdsec() AndAlso _optionsCheckNoHist.IsChecked.GetValueOrDefault() Then args.Add("nohist")
        Return args
    End Function

    Private Function SizeArgument(quick As String, thorough As String) As String
        If _presetCustom.IsChecked.GetValueOrDefault() Then
            Dim v = _sizeBox.Text.Trim()
            If v <> "" Then Return v
        End If
        Return If(_presetThorough.IsChecked.GetValueOrDefault(), thorough, quick)
    End Function

    Private Function DuplicateOptionArgs() As List(Of String)
        Dim args As New List(Of String)()
        Dim rule = CliRules.DupRuleTokens(Math.Max(_dupRuleCombo.SelectedIndex, 0))
        If rule <> "" Then args.Add(rule)

        If _dupActionDelete.IsChecked.GetValueOrDefault() Then
            args.Add("del")
            args.Add("-y")
        ElseIf _dupActionMove.IsChecked.GetValueOrDefault() Then
            Dim dir = ResolvedOrRaw(_dupMoveBox.Text)
            If dir <> "" Then
                args.Add("move")
                args.Add(dir)
                args.Add("-y")
            End If
        End If

        If _dupListCheck.IsChecked.GetValueOrDefault() Then
            Dim p = _dupListBox.Text.Trim()
            If p <> "" Then
                args.Add("list")
                args.Add(p)
            End If
        End If

        If _dupQuietCheck.IsChecked.GetValueOrDefault() Then args.Add("quiet")
        Return args
    End Function

    Private Function FdsecOptionArgs() As List(Of String)
        Dim args As New List(Of String)()
        If Not IsFdsec() Then Return args
        Select Case _job.DefaultVerb
            Case "secure"
                If _fdsecDelRadio.IsChecked.GetValueOrDefault() Then args.Add("del")
                If _fdsecWipeRadio.IsChecked.GetValueOrDefault() Then args.Add("wipe")
                If _fdsecRenameCheck.IsChecked.GetValueOrDefault() Then args.Add("rename")
                Dim dest = ResolvedOrRaw(_secondTargetBox.Text)
                If Not _fdsecRenameCheck.IsChecked.GetValueOrDefault() AndAlso dest <> "" Then
                    args.Add("to")
                    args.Add(dest)
                End If
            Case "unsecure"
                If _fdsecDelContainerCheck.IsChecked.GetValueOrDefault() Then args.Add("del")
                Dim dest = ResolvedOrRaw(_secondTargetBox.Text)
                If dest <> "" Then
                    args.Add("to")
                    args.Add(dest)
                End If
            Case "reveal"
                If _fdsecRwCheck.IsChecked.GetValueOrDefault() Then args.Add("-rw")
                If _fdsecKeepCopyCheck.IsChecked.GetValueOrDefault() Then args.Add("-keep")
        End Select
        If FdsecIsDestructiveNow() Then args.Add("-y")
        Return args
    End Function

    ' ---- Actions & Execution ----

    Private Sub BrowseTarget_Click(sender As Object, e As RoutedEventArgs)
        Dim picked = ""
        If IsDisk() Then
            Dim filter = DiskCommands.FileFilter(L("vd_filter_fdd"), "*.fdd", L("vd_filter_all"))
            If _job.DefaultVerb = "new" Then
                If WpfUiHelpers.SaveFile(OwnerHandle(), L("vd_lbl_new_container"), filter, _targetCombo.Text, picked) Then SetTarget(picked)
            Else
                If WpfUiHelpers.ChooseFile(OwnerHandle(), L("vd_lbl_container"), filter, ShellSettings.TargetRole, _targetCombo.Text, picked) Then SetTarget(picked)
            End If
            Return
        End If

        If _job IsNot Nothing AndAlso (_job.DefaultVerb = "restore" OrElse _job.DefaultVerb = "backup verify") Then
            Dim filter = DiskCommands.FileFilter(L("shell_filter_backup"), "*.zip;*.fd-sec", L("vd_filter_all"))
            If WpfUiHelpers.ChooseFile(OwnerHandle(), L("shell_dlg_select_backup"), filter, ShellSettings.TargetRole, _targetCombo.Text, picked) Then SetTarget(picked)
            Return
        End If

        If _job IsNot Nothing AndAlso (_job.TargetKind = JobDefinition.TargetType.File OrElse (IsInspect() AndAlso _inspectPanel.AcceptsFileTarget)) Then
            If WpfUiHelpers.ChooseFile(OwnerHandle(), L("shell_dlg_select_file"), "", ShellSettings.TargetRole, _targetCombo.Text, picked) Then SetTarget(picked)
            Return
        End If

        If WpfUiHelpers.ChooseFolder(OwnerHandle(), L("shell_dlg_select_folder"), ShellSettings.TargetRole, _targetCombo.Text, picked) Then SetTarget(picked)
    End Sub

    Private Sub BrowseTargetFolder_Click(sender As Object, e As RoutedEventArgs)
        Dim picked = ""
        Dim titleKey = If(IsInspect(), "shell_dlg_select_folder", "shell_dlg_select_folder_secure")
        If WpfUiHelpers.ChooseFolder(OwnerHandle(), L(titleKey), ShellSettings.TargetRole, _targetCombo.Text, picked) Then SetTarget(picked)
    End Sub

    Private Sub BrowseSecondTarget_Click(sender As Object, e As RoutedEventArgs)
        Dim picked = ""
        If WpfUiHelpers.ChooseFolder(OwnerHandle(), L("shell_dlg_select_dest"), ShellSettings.DestinationRole, _secondTargetBox.Text, picked) Then
            _secondTargetBox.Text = picked
        End If
    End Sub

    Private Sub OpenInCmdBtn_Click(sender As Object, e As RoutedEventArgs)
        If _controller Is Nothing Then Return
        Dim cred = If(IsFdsec() OrElse BackupWantsPassword(), _credPair.Text, If(IsDisk(), _diskPanel.Credential, ""))
        _controller.RequestOpenInCommand(_commandBox.Text, cred, _session)
    End Sub

    Private Async Sub StartBtn_Click(sender As Object, e As RoutedEventArgs)
        If _controller Is Nothing OrElse _controller.JobRun.IsRunning OrElse _job Is Nothing OrElse _settlingDelete Then Return
        If _job.DefaultVerb = "clean" AndAlso Not IsPrune() AndAlso Not ConfirmClean() Then Return

        If _showsDup AndAlso DupIsDestructiveNow() Then
            Await StartDuplicatePreviewScanAsync()
            Return
        End If

        Dim args = BuildCommandArgs()
        Dim request = BinRequestNow()
        If request IsNot Nothing Then
            Dim setUp = args
            args = Await SettleDeletionAsync(args, request)
            ' Nothing starts that is no longer what the page showed when the drives were read.
            If args Is Nothing OrElse _controller.JobRun.IsRunning OrElse Not BuildCommandArgs().SequenceEqual(setUp) Then Return
        End If
        Dim env As Dictionary(Of String, String) = Nothing
        If IsFdsec() OrElse BackupWantsPassword() Then
            If Not String.IsNullOrEmpty(_credPair.Text) Then
                env = New Dictionary(Of String, String) From {{DiskCommands.CredentialEnvName, _credPair.Text}}
            End If
        ElseIf IsDisk() Then
            env = _diskPanel.EnvironmentForRun()
        End If

        Dim revealing = (IsFdsec() AndAlso _job.DefaultVerb = "reveal" AndAlso Not _fdsecRwCheck.IsChecked.GetValueOrDefault())
        Dim diskShowMounted = IsDisk() AndAlso _diskPanel.ToOptions().ShowMounted
        Dim elevate = (Not IsDisk()) AndAlso _job.NeedsElevation

        _suppressKeepOnUnload = True
        Dim form = CaptureKeptInput()
        _controller.SaveKeptInput(_jobId, form)

        Dim dupScanPlanPath = ""
        If _showsDup AndAlso Not DupIsDestructiveNow() Then
            Try
                Dim stamp = DateTime.Now.ToString("yyyyMMdd_HHmmss", CultureInfo.InvariantCulture) & "_" & Guid.NewGuid().ToString("N").Substring(0, 6)
                dupScanPlanPath = Path.Combine(CliRunner.GetRunsDir(), "dup-scan-" & stamp & ".json")
                args.Add("--plan-out")
                args.Add(dupScanPlanPath)
            Catch ex As Exception
                ShellLog.Write("prepare duplicate scan plan path", ex)
                dupScanPlanPath = ""
            End Try
        End If

        If IsCheckup() Then CheckupCard.AskFor(args)

        Dim runVerb = If(IsInspect(), _inspectPanel.ActiveVerb, If(IsPrune(), "prune", _job.DefaultVerb))
        Dim res = Await _controller.JobRun.StartRunAsync(
            _jobId, L(If(IsPrune(), "shell_prune_mode", _job.LabelKey)), runVerb,
            IsDisk(), IsFdsec(), revealing, diskShowMounted, GetRawTarget(),
            args, env, elevate, dupResultPlanPath:=dupScanPlanPath)
        CheckupCard.Unask(args)
        RememberRun(res, args, form)
        _suppressKeepOnUnload = False
    End Sub

    Private Async Function StartDuplicatePreviewScanAsync() As Task
        _controller.ClearPendingDupPreview(deleteTempFiles:=True)

        Dim target = GetRawTarget()
        Dim rule = CliRules.DupRuleTokens(Math.Max(_dupRuleCombo.SelectedIndex, 0))
        Dim isMove = _dupActionMove.IsChecked.GetValueOrDefault()
        Dim moveDir = If(isMove, ResolvedOrRaw(_dupMoveBox.Text), "")
        Dim noHist = _optionsCheckNoHist.IsChecked.GetValueOrDefault()

        Dim stamp = DateTime.Now.ToString("yyyyMMdd_HHmmss", CultureInfo.InvariantCulture) & "_" & Guid.NewGuid().ToString("N").Substring(0, 6)
        Dim runsDir = CliRunner.GetRunsDir()
        Dim planPath = Path.Combine(runsDir, "dup-plan-" & stamp & ".json")
        Dim reportPath As String
        Dim reportIsTemp As Boolean

        If _dupListCheck.IsChecked.GetValueOrDefault() AndAlso _dupListBox.Text.Trim() <> "" Then
            Dim userList = _dupListBox.Text.Trim()
            reportPath = If(Path.IsPathRooted(userList), userList, Path.Combine(CliRunner.GetAppDataDir(), userList))
            reportIsTemp = False
        Else
            reportPath = Path.Combine(runsDir, "dup-list-" & stamp & ".lst")
            reportIsTemp = True
        End If

        Dim scanArgs As New List(Of String) From {target, "cd"}
        If rule <> "" Then scanArgs.Add(rule)
        scanArgs.Add("list")
        scanArgs.Add(reportPath)
        scanArgs.Add("--plan-out")
        scanArgs.Add(planPath)
        If _dupQuietCheck.IsChecked.GetValueOrDefault() Then scanArgs.Add("quiet")
        If noHist Then scanArgs.Add("nohist")

        _controller.ActiveDupPreviewScan = New PendingDuplicateCleanup With {
            .PlanPath = planPath,
            .ReportPath = reportPath,
            .ReportIsTemp = reportIsTemp,
            .TargetPath = target,
            .Action = If(isMove, "move", "del"),
            .MoveDir = moveDir,
            .RuleToken = rule,
            .NoHist = noHist
        }

        _suppressKeepOnUnload = True
        _controller.SaveKeptInput(_jobId, CaptureKeptInput())

        Await _controller.JobRun.StartRunAsync(
            _jobId, L(_job.LabelKey), _job.DefaultVerb,
            False, False, False, False, target,
            scanArgs, Nothing, False)
        _suppressKeepOnUnload = False
    End Function

    Private Sub OnDupPreviewCancel()
        If _controller Is Nothing Then Return
        _controller.ClearPendingDupPreview(deleteTempFiles:=True)
        ShowSetupCards()
    End Sub

    Private Sub OnDupPreviewOpenFullList()
        Dim pending = If(_controller IsNot Nothing, _controller.PendingDupPreview, Nothing)
        If pending Is Nothing OrElse String.IsNullOrWhiteSpace(pending.ReportPath) Then Return
        WpfUiHelpers.OpenTextFile(OwnerHandle(), pending.ReportPath)
    End Sub

    Private Async Sub OnDupPreviewApply()
        If _controller Is Nothing OrElse _controller.JobRun.IsRunning OrElse _job Is Nothing OrElse _settlingDelete Then Return
        Dim pending = _controller.PendingDupPreview
        If pending Is Nothing OrElse pending.Plan Is Nothing OrElse pending.Plan.DuplicateGroups <= 0 Then Return

        Dim applyArgs = DupApplyArgs(pending)
        Dim request = DupBinRequest(pending)
        If request IsNot Nothing Then
            ' The preview stays on screen until the run really starts.
            applyArgs = Await SettleDeletionAsync(applyArgs, request)
            If applyArgs Is Nothing OrElse _controller.JobRun.IsRunning OrElse pending IsNot _controller.PendingDupPreview Then Return
        End If
        _controller.PendingDupPreview = Nothing

        _suppressKeepOnUnload = True
        Try
            Dim form = CaptureKeptInput()
            Dim res = Await _controller.JobRun.StartRunAsync(
                _jobId, L(_job.LabelKey), _job.DefaultVerb,
                False, False, False, False, pending.TargetPath,
                applyArgs, Nothing, False)
            RememberRun(res, applyArgs, form)
        Finally
            pending.CleanupTempFiles()
            _suppressKeepOnUnload = False
        End Try
    End Sub

    Private Function DupApplyArgs(pending As PendingDuplicateCleanup) As List(Of String)
        Dim args As New List(Of String) From {"cd", "from", "plan", pending.PlanPath}
        If String.Equals(pending.Action, "move", StringComparison.OrdinalIgnoreCase) Then
            args.Add("move")
            args.Add(pending.MoveDir)
        Else
            args.Add("del")
        End If
        args.Add("-y")
        If pending.NoHist Then args.Add("nohist")
        Return args
    End Function

    ' ---- Deleting where there is no Recycle Bin (FILEDO-0371) ----

    Private _settlingDelete As Boolean

    ' The copies a duplicate cleanup deletes; Nothing for a cleanup that moves them.
    Private Function DupBinRequest(pending As PendingDuplicateCleanup) As BinRequest
        If Not String.Equals(pending.Action, "del", StringComparison.OrdinalIgnoreCase) Then Return Nothing
        Dim request As New BinRequest With {.Kind = DeleteKind.Duplicates}
        Dim side As New BinSide With {.Folder = pending.TargetPath}
        For Each g In pending.Plan.Groups
            For Each v In g.Victims
                side.Files.Add(New KeyValuePair(Of String, Long)(v.Path, v.Size))
                request.Bytes += v.Size
            Next
        Next
        request.Sides.Add(side)
        Return request
    End Function

    ' What the run set up on the page deletes; Nothing when it deletes nothing that could be kept.
    Private Function BinRequestNow() As BinRequest
        Dim target = GetRawTarget()
        If target = "" Then Return Nothing
        If CmpIsDestructiveNow() Then
            ' "del old" deletes from either folder, "del source" and "del old target" from one.
            Dim words = CliRules.CmpRuleTokens(_cmpRuleCombo.SelectedIndex).Split(" "c)
            Dim one = If(words.Length > 2, words(2), If(words(1) = "source" OrElse words(1) = "target", words(1), ""))
            Dim request As New BinRequest With {.Kind = DeleteKind.Compare}
            ' The sizes are not known before the comparison, so only the drive itself is judged.
            If one <> "target" Then request.Sides.Add(BinSideOf("source", target, 0))
            If one <> "source" Then request.Sides.Add(BinSideOf("target", ResolvedOrRaw(_secondTargetBox.Text), 0))
            Return request
        End If
        If Not IsFdsec() Then Return Nothing
        Dim kind As DeleteKind
        If _job.DefaultVerb = "secure" AndAlso _fdsecDelRadio.IsChecked.GetValueOrDefault() Then
            kind = DeleteKind.Secure
        ElseIf _job.DefaultVerb = "unsecure" AndAlso _fdsecDelContainerCheck.IsChecked.GetValueOrDefault() Then
            kind = DeleteKind.Unsecure
        Else
            Return Nothing
        End If
        Dim sealed As New BinRequest With {.Kind = kind}
        sealed.Sides.Add(BinSideOf("", target, -1))
        Return sealed
    End Function

    Private Shared Function BinSideOf(side As String, path As String, size As Long) As BinSide
        Dim result As New BinSide With {.Side = side, .Folder = path}
        result.Files.Add(New KeyValuePair(Of String, Long)(path, size))
        Return result
    End Function

    ' The run's arguments once the drives are read and, where there is no Recycle Bin, the person has
    ' answered; Nothing: do not start.
    Private Async Function SettleDeletionAsync(args As List(Of String), request As BinRequest) As Task(Of List(Of String))
        _settlingDelete = True
        Try
            _startBtn.IsEnabled = False
            ' A sealed folder is counted and a sleeping drive woken: off the UI thread.
            Await Task.Run(Sub() request.Judge())
            UpdateStartButtonState()
            Return PermanentDelete.Settle(args, request, _dict,
                                          Function(q) WpfShellDialogs.Ask(OwnerHandle(), q))
        Finally
            _settlingDelete = False
        End Try
    End Function

    Friend Function StartArgsForTest(answer As Func(Of QuestionDialog, Integer)) As List(Of String)
        Dim args = BuildCommandArgs()
        Dim request = BinRequestNow()
        If request Is Nothing Then Return args
        request.Judge()
        Return PermanentDelete.Settle(args, request, _dict, answer)
    End Function

    Friend Function DupApplyArgsForTest(pending As PendingDuplicateCleanup, answer As Func(Of QuestionDialog, Integer)) As List(Of String)
        Dim args = DupApplyArgs(pending)
        Dim request = DupBinRequest(pending)
        If request Is Nothing Then Return args
        request.Judge()
        Return PermanentDelete.Settle(args, request, _dict, answer)
    End Function

    Private Function ConfirmClean() As Boolean
        Dim dlg = DestructiveDialogs.CleanTestFiles(_dict, GetRawTarget())
        Return WpfShellDialogs.Ask(OwnerHandle(), dlg) = 0
    End Function

    Private Sub ShowResultCard(res As CliRunResult)
        _resultCard.Visibility = Visibility.Visible
        If res Is Nothing Then Return
        _toggleOutputBtn.Visibility = Visibility.Visible

        Dim revealCleanClose = IsFdsec() AndAlso _job IsNot Nothing AndAlso
                               FdsecResults.IsRevealCleanClose(_job.DefaultVerb, res)
        Dim verdictKey = If(revealCleanClose, "shell_verdict_done", "shell_verdict_" & res.Verdict.ToLowerInvariant().Replace(" ", "_"))
        Dim glyphId = "status.unknown"
        Dim fgRole = "TextPrimary"
        Dim bgRole = "StatusUnknownFill"
        If revealCleanClose Then
            glyphId = "status.ok" : fgRole = "Success" : bgRole = "SuccessTint"
        Else
            Select Case res.Verdict.ToLowerInvariant()
                Case "passed", "done"
                    glyphId = "status.ok" : fgRole = "Success" : bgRole = "SuccessTint"
                Case "failed"
                    glyphId = "status.error" : fgRole = "Danger" : bgRole = "DangerTint"
                Case "stopped"
                    glyphId = "status.warning" : fgRole = "Warning" : bgRole = "WarningTint"
            End Select
        End If

        _verdictGlyph.GlyphId = glyphId
        _verdictGlyph.SetResourceReference(KitGlyph.InkProperty, ThemeResources.Key(fgRole))
        WpfControlKit.UpdateBadge(_verdictBadge, L(verdictKey), bgRole, fgRole)

        Dim reasonLines As New List(Of String)()
        If Not String.IsNullOrEmpty(res.Reason) Then reasonLines.Add(L(res.Reason))
        Dim fdsecKey = ""
        If IsFdsec() AndAlso _job IsNot Nothing AndAlso String.IsNullOrEmpty(res.Reason) Then
            If FdsecResults.IsRevealCopyRemoved(_job.DefaultVerb, res) Then
                fdsecKey = "shell_fdsec_reveal_removed"
                reasonLines.Add(L(fdsecKey))
            Else
                fdsecKey = FdsecResults.ExitKeyFor(_job.DefaultVerb, res.ExitCode, res.Output)
                If fdsecKey = "shell_fdsec_dest_name" Then
                    reasonLines.Add(Localization.Format(L(fdsecKey), FdsecResults.RefusedCharacters))
                ElseIf fdsecKey <> "" Then
                    reasonLines.Add(L(fdsecKey))
                End If
            End If
        End If
        Dim pageSaysWhy = (fdsecKey <> "") OrElse
                          (IsDisk() AndAlso _job IsNot Nothing AndAlso DiskCommands.ExitKeyFor(_job.DefaultVerb, res.ExitCode, res.Output) <> "")
        ' FILEDO-1337: a preview says why in its own place, in one sentence.
        Dim preview = If(IsInspect(), StructuredPreview.ReadAnswer(res.AnswerLine), Nothing)
        _previewView.ShowModel(preview)
        If Not pageSaysWhy AndAlso preview Is Nothing Then
            Dim why = RunExplanation.SentenceFor(res)
            If why <> "" Then reasonLines.Add(why)
        End If
        If Not revealCleanClose AndAlso String.Equals(res.Verdict, "Stopped", StringComparison.OrdinalIgnoreCase) AndAlso
           StoppedAllFilesRemoved(res) Then
            reasonLines.Add(L("shell_stopped_files_removed"))
        End If
        If IsDisk() AndAlso _job IsNot Nothing Then
            Dim dKey = DiskCommands.ExitKeyFor(_job.DefaultVerb, res.ExitCode, res.Output)
            If dKey <> "" Then reasonLines.Add(L(dKey))
            Dim diskTarget = GetRawTarget()
            If String.IsNullOrWhiteSpace(diskTarget) AndAlso _controller IsNot Nothing Then
                diskTarget = _controller.JobRun.LastRunTarget
            End If
            _diskResult.ShowResult(_job.DefaultVerb, If(_controller IsNot Nothing, _controller.JobRun.DiskShowMounted, False), res, diskTarget)
        Else
            _diskResult.Clear()
        End If

        ' FILEDO-1293: a checkup shows the command's own verdict; a run ended before it answered proved nothing.
        Dim card = res.Checkup
        If IsCheckup() Then
            If card IsNot Nothing Then
                _verdictGlyph.GlyphId = card.GlyphId
                _verdictGlyph.SetResourceReference(KitGlyph.InkProperty, ThemeResources.Key(card.Role))
                WpfControlKit.UpdateBadge(_verdictBadge, L(card.VerdictKey), card.Role & "Tint", card.Role)
                If card.NeedsFullHint Then reasonLines.Add(L("shell_checkup_quick_hint"))
            ElseIf String.Equals(res.Verdict, "Stopped", StringComparison.OrdinalIgnoreCase) Then
                WpfControlKit.UpdateBadge(_verdictBadge, L("shell_checkup_unverified"), bgRole, fgRole)
            End If
        End If
        _checkupPanel.ShowFor(res)

        _verdictReasonLabel.Text = String.Join(Environment.NewLine, reasonLines)
        _verdictReasonLabel.Visibility = If(reasonLines.Count > 0, Visibility.Visible, Visibility.Collapsed)

        Dim numStr = Localization.Format(L("shell_result_summary_fmt"), WpfUiHelpers.FormatDuration(res.Duration), res.ExitCode)
        If res.ResultInfo IsNot Nothing AndAlso card Is Nothing Then
            For Each line In ResultNumberLines(res.ResultInfo.Numbers, _dict)
                numStr &= Environment.NewLine & line
            Next
        End If
        _resultNumbersLabel.Text = numStr
        PopulateFileFacts(res)
        PopulateFdsecOutputs(res)
        PopulateResultDetails(res)
        If preview IsNot Nothing Then ClearResultDetails()
        PopulateDuplicateFindings(res)
        PopulateExportedReports(res)

        _lastRunReportPath = If(res.ReportPath, "").Trim()
        _actionOpenRunReportBtn.Visibility = If(_lastRunReportPath <> "", Visibility.Visible, Visibility.Collapsed)

        Dim filesLeft = If(res.ResultInfo IsNot Nothing, res.ResultInfo.FilesLeft, Nothing)
        If filesLeft IsNot Nothing AndAlso filesLeft.Count > 0 Then
            Dim shown = filesLeft.Take(FilesLeftShown).ToList()
            Dim text = L("shell_files_left_warning") & Environment.NewLine & String.Join(Environment.NewLine, shown)
            If filesLeft.Count > shown.Count Then
                text &= Environment.NewLine & Localization.Format(L("shell_files_left_more_fmt"), filesLeft.Count - shown.Count)
            End If
            _filesLeftLabel.Text = text
            _filesLeftLabel.Visibility = Visibility.Visible
            _actionCleanBtn.Visibility = Visibility.Visible
        Else
            _filesLeftLabel.Visibility = Visibility.Collapsed
            _actionCleanBtn.Visibility = Visibility.Collapsed
        End If

        If ShellSettings.HistoryEnabled() Then
            Try
                _reportsLabel.Text = Localization.Format(L("shell_reports_dir_fmt"), ShellLog.GetReportsDir())
                _actionOpenReportBtn.Visibility = Visibility.Visible
            Catch ex As Exception
                ShellLog.Write("find the reports folder", ex)
                _reportsLabel.Text = Localization.Format(L("shell_report_read_error"), Problems.Cause(ex))
                _actionOpenReportBtn.Visibility = Visibility.Collapsed
            End Try
        Else
            _reportsLabel.Text = L("shell_history_off")
            _actionOpenReportBtn.Visibility = Visibility.Collapsed
        End If

        If _controller IsNot Nothing AndAlso _controller.HasKeptInput(_jobId) AndAlso String.IsNullOrEmpty(GetRawTarget()) Then
            Dim kept = _controller.TakeKeptInput(_jobId)
            If kept IsNot Nothing Then
                RestoreKeptInput(kept)
                UpdatePlanCard()
            End If
        End If

        ShowSpaceViewButton(res)

        _actionChangeSettingsBtn.Visibility = Visibility.Visible
        _actionRunAgainBtn.Visibility = If((Not IsDestructiveNow()) AndAlso RunEnabledNow, Visibility.Visible, Visibility.Collapsed)

        If IsInspect() AndAlso preview Is Nothing Then
            SetOutputDrawerVisible(True)
        End If
    End Sub

    ' FILEDO-1070: a finished "sizes" run offers the Disk space window over the same folder.
    Private _spaceViewTarget As String = ""
    Private _spaceViewRunStarted As DateTime?

    Private Sub ShowSpaceViewButton(res As CliRunResult)
        _spaceViewRunStarted = Nothing
        If _controller IsNot Nothing AndAlso _controller.JobRun.LastResult Is res AndAlso _controller.JobRun.StartedAt > DateTime.MinValue Then
            _spaceViewRunStarted = _controller.JobRun.StartedAt
        End If
        Dim target = ""
        If IsInspect() AndAlso _inspectPanel.ActiveVerb = "sizes" Then
            target = GetRawTarget()
            If String.IsNullOrWhiteSpace(target) AndAlso _controller IsNot Nothing Then target = _controller.JobRun.LastRunTarget
            target = If(target, "").Trim().Trim(""""c)
            ' A bare "D:" means the current folder of that drive; the whole drive is meant.
            If target.Length = 2 AndAlso target(1) = ":"c Then target &= "\"
        End If
        _spaceViewTarget = If(IO.Directory.Exists(target), target, "")
        _actionSpaceViewBtn.Content = DiskSpaceTexts.T("interactive", ShellSettings.Language())
        _actionSpaceViewBtn.Visibility = If(_spaceViewTarget <> "", Visibility.Visible, Visibility.Collapsed)
    End Sub

    Private Sub OpenDiskSpaceView()
        If _spaceViewTarget = "" Then Return
        Dim host As New DiskSpaceHost() With {
            .Role = Function(name) TryCast(System.Windows.Application.Current.TryFindResource(ThemeResources.Key(name)), System.Windows.Media.Brush),
            .Language = ShellSettings.Language(),
            .Engine = AddressOf CliRunner.LocateCLI,
            .KeepLook = ShellSettings.HistoryEnabled() AndAlso (_optionsCheckNoHist Is Nothing OrElse Not _optionsCheckNoHist.IsChecked.GetValueOrDefault()),
            .CompareBefore = _spaceViewRunStarted,
            .Report = AddressOf ShellLog.Write,
            .OpenKey = "open.explorer",
            .OpenPlace = Sub(folder, name)
                             Try
                                 Dim arguments = If(name Is Nothing, """" & folder & """", "/select,""" & IO.Path.Combine(folder, name) & """")
                                 Using System.Diagnostics.Process.Start("explorer.exe", arguments)
                                 End Using
                             Catch ex As Exception
                                 ShellLog.Write("show a folder in Explorer", ex)
                                 WpfShellDialogs.Problem(OwnerHandle(), Problems.Cause(ex))
                             End Try
                         End Sub}
        Dim window As New DiskSpaceWindow(_spaceViewTarget, host)
        Dim interop As New System.Windows.Interop.WindowInteropHelper(window) With {.Owner = OwnerHandle()}
        window.Show()
    End Sub

    Private Shared Function StoppedAllFilesRemoved(res As CliRunResult) As Boolean
        If res Is Nothing OrElse res.ResultInfo Is Nothing Then Return False
        If res.ResultInfo.FilesLeft IsNot Nothing AndAlso res.ResultInfo.FilesLeft.Count > 0 Then Return False
        Dim nums = res.ResultInfo.Numbers
        If nums Is Nothing Then Return False
        Dim raw As Object = Nothing
        If Not nums.TryGetValue("filesNotDeleted", raw) OrElse raw Is Nothing Then Return False
        Dim notDeleted As Long
        Return TryReadWholeNumber(raw, notDeleted) AndAlso notDeleted = 0L
    End Function

    Private Shared Function TryReadWholeNumber(value As Object, ByRef result As Long) As Boolean
        If TypeOf value Is Long Then
            result = DirectCast(value, Long)
            Return True
        End If
        If TypeOf value Is Integer Then
            result = CLng(DirectCast(value, Integer))
            Return True
        End If
        If TypeOf value Is Short Then
            result = CLng(DirectCast(value, Short))
            Return True
        End If
        If TypeOf value Is Byte Then
            result = CLng(DirectCast(value, Byte))
            Return True
        End If
        If TypeOf value Is UInteger Then
            result = CLng(DirectCast(value, UInteger))
            Return True
        End If
        If TypeOf value Is ULong Then
            Dim u = DirectCast(value, ULong)
            If u <= CULng(Long.MaxValue) Then
                result = CLng(u)
                Return True
            End If
            Return False
        End If
        If TypeOf value Is Double Then
            Dim d = DirectCast(value, Double)
            If Not Double.IsNaN(d) AndAlso Not Double.IsInfinity(d) AndAlso d = Math.Truncate(d) AndAlso
               d >= CDbl(Long.MinValue) AndAlso d <= CDbl(Long.MaxValue) Then
                result = CLng(d)
                Return True
            End If
            Return False
        End If
        If TypeOf value Is String Then
            Return Long.TryParse(DirectCast(value, String), NumberStyles.Integer, CultureInfo.InvariantCulture, result)
        End If
        Return False
    End Function

    Private Sub PopulateFileFacts(res As CliRunResult)
        _fileFactsBox.Children.Clear()
        If res.FileFacts IsNot Nothing Then
            For Each line In res.FileFacts.Lines(_dict)
                _fileFactsBox.Children.Add(WpfControlKit.MakeLabel(line.Text, line.Role))
            Next
        End If
        _fileFactsBox.Visibility = If(_fileFactsBox.Children.Count > 0, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Private Sub PopulateFdsecOutputs(res As CliRunResult)
        _fdsecOutputsBox.Children.Clear()
        If _job Is Nothing OrElse res Is Nothing Then
            _fdsecOutputsBox.Visibility = Visibility.Collapsed
            Return
        End If

        Dim isFdsecVerb = IsFdsec()
        Dim isBackupVerb = String.Equals(_job.DefaultVerb, "backup", StringComparison.OrdinalIgnoreCase)
        Dim isRestoreVerb = String.Equals(_job.DefaultVerb, "restore", StringComparison.OrdinalIgnoreCase)
        If Not isFdsecVerb AndAlso Not isBackupVerb AndAlso Not isRestoreVerb Then
            _fdsecOutputsBox.Visibility = Visibility.Collapsed
            Return
        End If

        Dim okVerdict = String.Equals(res.Verdict, "Done", StringComparison.OrdinalIgnoreCase) OrElse
                        String.Equals(res.Verdict, "Passed", StringComparison.OrdinalIgnoreCase)
        Dim incompleteBackup = isBackupVerb AndAlso
                               String.Equals(res.ErrorReason, "backup-incomplete", StringComparison.OrdinalIgnoreCase)
        If Not ((res.ExitCode = 0 AndAlso okVerdict) OrElse incompleteBackup) Then
            _fdsecOutputsBox.Visibility = Visibility.Collapsed
            Return
        End If

        Dim paths As List(Of String) = If(isFdsecVerb,
                                          FdsecResults.OutputPathsFor(_job.DefaultVerb, res.Output),
                                          BackupResults.OutputPathsFor(_job.DefaultVerb, res.Output))

        Dim labelKey As String
        If isBackupVerb Then
            labelKey = "shell_bk_created_fmt"
        ElseIf isFdsecVerb AndAlso _job.DefaultVerb = "secure" Then
            labelKey = "shell_fdsec_created_fmt"
        Else
            labelKey = "shell_fdsec_restored_fmt"
        End If

        Const MaxShown As Integer = 10
        Dim shown = Math.Min(paths.Count, MaxShown)
        For i = 0 To shown - 1
            Dim capturedPath = paths(i)
            _fdsecOutputsBox.Children.Add(WpfControlKit.MakeLabel(
                Localization.Format(L(labelKey), capturedPath), "TextPrimary", bold:=True))

            If isRestoreVerb AndAlso i = 0 AndAlso BackupResults.IsNumberedRestoreCopy(res) Then
                Dim trimmed = capturedPath.TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar)
                Dim folderName = Path.GetFileName(trimmed)
                If String.IsNullOrEmpty(folderName) Then folderName = capturedPath
                _fdsecOutputsBox.Children.Add(WpfControlKit.MakeLabel(
                    Localization.Format(L("shell_rs_numbered_copy_fmt"), folderName), "Warning", bold:=True))
            End If

            Dim btnRow As New WrapPanel() With {
                .Orientation = Orientation.Horizontal,
                .Margin = New Thickness(0, 4, 0, 4)
            }
            Dim openFolderBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_open_folder"), "content.folder")
            AddHandler openFolderBtn.Click,
                Sub()
                    If Directory.Exists(capturedPath) Then
                        WpfUiHelpers.OpenFolder(OwnerHandle(), capturedPath)
                    Else
                        WpfUiHelpers.RevealFile(OwnerHandle(), capturedPath)
                    End If
                End Sub
            btnRow.Children.Add(openFolderBtn)
            _fdsecOutputsBox.Children.Add(btnRow)
        Next

        If paths.Count > shown Then
            _fdsecOutputsBox.Children.Add(WpfControlKit.MakeLabel(
                Localization.Format(L("shell_fdsec_outputs_more_fmt"), paths.Count - shown), "TextMuted"))
        End If

        If isBackupVerb Then
            Dim compSummary = BackupResults.AutoCompressionSummary(_job.DefaultVerb, res, _dict)
            If Not String.IsNullOrEmpty(compSummary) Then
                _fdsecOutputsBox.Children.Add(WpfControlKit.MakeLabel(compSummary, "TextPrimary"))
            End If
        End If

        _fdsecOutputsBox.Visibility = If(_fdsecOutputsBox.Children.Count > 0, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Private Sub ClearResultDetails()
        _resultDetailStack.Children.Clear()
        _resultDetailShowCaption = ""
        _resultDetailHideCaption = ""
        _resultDetailMoreLabel.Text = ""
        _resultDetailMoreLabel.Visibility = Visibility.Collapsed
        _resultDetailFrame.Visibility = Visibility.Collapsed
        _resultDetailBox.Visibility = Visibility.Collapsed
    End Sub

    Private Sub SetResultDetailsExpanded(expanded As Boolean)
        _resultDetailFrame.Visibility = If(expanded, Visibility.Visible, Visibility.Collapsed)
        _resultDetailMoreLabel.Visibility = If(expanded AndAlso Not String.IsNullOrEmpty(_resultDetailMoreLabel.Text), Visibility.Visible, Visibility.Collapsed)
        WpfControlKit.UpdateGlyphButtonText(_resultDetailToggleBtn,
                                            If(expanded, _resultDetailHideCaption, _resultDetailShowCaption),
                                            If(expanded, "nav.collapse", "nav.expand"))
    End Sub

    Private Sub ToggleResultDetails()
        If _resultDetailBox.Visibility <> Visibility.Visible Then Return
        SetResultDetailsExpanded(_resultDetailFrame.Visibility <> Visibility.Visible)
    End Sub

    Private Sub PopulateResultDetails(res As CliRunResult)
        ClearResultDetails()
        If res Is Nothing Then Return

        If String.Equals(_jobId, "rail_job_duplicates", StringComparison.Ordinal) AndAlso
           res.DuplicatePlan IsNot Nothing AndAlso res.DuplicatePlan.Groups.Count > 0 Then
            Const MaxInlineDupGroups As Integer = 50
            Dim plan = res.DuplicatePlan
            Dim totalGroups = Math.Max(plan.DuplicateGroups, plan.Groups.Count)
            Dim shownCount = Math.Min(plan.Groups.Count, MaxInlineDupGroups)
            _resultDetailShowCaption = Localization.Format(L("shell_res_dup_groups_show_fmt"), totalGroups)
            _resultDetailHideCaption = Localization.Format(L("shell_res_dup_groups_hide_fmt"), totalGroups)

            Dim keepTag = L("shell_dup_preview_tag_keep")
            Dim copyTag = L("shell_res_dup_tag_copy")
            For i = 0 To shownCount - 1
                Dim g = plan.Groups(i)
                Dim grpPanel As New StackPanel() With {
                    .Orientation = Orientation.Vertical,
                    .Margin = New Thickness(0, If(i = 0, 0, 8), 0, 4)
                }
                Dim grpHdr = WpfControlKit.MakeLabel(
                    Localization.Format(L("shell_dup_preview_group_fmt"), i + 1, 1 + g.Victims.Count, ResultSummaryFormatter.FormatBytes(g.Size)),
                    "TextMuted", bold:=True)
                grpHdr.Margin = New Thickness(0, 0, 0, 3)
                grpPanel.Children.Add(grpHdr)
                grpPanel.Children.Add(MakeResultDetailRow(keepTag, "SuccessTint", "Success", g.Keeper.Path))
                For Each v In g.Victims
                    grpPanel.Children.Add(MakeResultDetailRow(copyTag, "WarningTint", "Warning", v.Path))
                Next
                _resultDetailStack.Children.Add(grpPanel)
            Next

            If totalGroups > shownCount Then
                _resultDetailMoreLabel.Text = Localization.Format(L("shell_dup_preview_more_fmt"), shownCount, totalGroups)
            End If
            _resultDetailBox.Visibility = Visibility.Visible
            SetResultDetailsExpanded(True)
            Return
        End If

        If String.Equals(_jobId, "rail_job_compare", StringComparison.Ordinal) AndAlso
           res.CompareSummary IsNot Nothing AndAlso res.CompareSummary.TotalCount > 0 Then
            Dim cmp = res.CompareSummary
            _resultDetailShowCaption = Localization.Format(L("shell_res_cmp_diffs_show_fmt"), cmp.TotalCount)
            _resultDetailHideCaption = Localization.Format(L("shell_res_cmp_diffs_hide_fmt"), cmp.TotalCount)

            Dim diffTag = L("shell_res_cmp_tag_diff")
            Dim srcTag = L("res_num_only_in_source")
            Dim dstTag = L("res_num_only_in_target")
            For Each item In cmp.Different
                _resultDetailStack.Children.Add(MakeResultDetailRow(diffTag, "WarningTint", "Warning", FormatCompareItemText(item)))
            Next
            For Each item In cmp.OnlySource
                _resultDetailStack.Children.Add(MakeResultDetailRow(srcTag, "InfoTint", "Info", FormatCompareItemText(item)))
            Next
            For Each item In cmp.OnlyTarget
                _resultDetailStack.Children.Add(MakeResultDetailRow(dstTag, "InfoTint", "Info", FormatCompareItemText(item)))
            Next

            If cmp.TotalCount > cmp.ShownCount Then
                _resultDetailMoreLabel.Text = Localization.Format(L("shell_res_cmp_diffs_more_fmt"), cmp.ShownCount, cmp.TotalCount)
            End If
            _resultDetailBox.Visibility = Visibility.Visible
            SetResultDetailsExpanded(True)
        End If
    End Sub

    Private Shared Function FormatCompareItemText(item As CompareReportItem) As String
        If item Is Nothing Then Return ""
        If String.IsNullOrWhiteSpace(item.Detail) Then Return item.RelPath
        Return item.RelPath & " (" & item.Detail & ")"
    End Function

    Private Shared Function MakeResultDetailRow(tagText As String, bgRole As String, fgRole As String, itemText As String) As DockPanel
        Dim row As New DockPanel() With {
            .LastChildFill = True,
            .Margin = New Thickness(0, 1, 0, 2)
        }
        Dim badge = WpfControlKit.MakeBadge(tagText, bgRole, fgRole)
        badge.Margin = New Thickness(0, 0, 8, 0)
        badge.VerticalAlignment = VerticalAlignment.Center
        DockPanel.SetDock(badge, Dock.Left)

        Dim pathLbl = WpfControlKit.MakeLabel(itemText, "TextPrimary")
        pathLbl.Margin = New Thickness(0)
        pathLbl.VerticalAlignment = VerticalAlignment.Center

        row.Children.Add(badge)
        row.Children.Add(pathLbl)
        Return row
    End Function

    Private Sub PopulateDuplicateFindings(res As CliRunResult)
        _dupFindingsBox.Children.Clear()
        If res Is Nothing OrElse res.Findings Is Nothing OrElse res.Findings.Count = 0 Then
            _dupFindingsBox.Visibility = Visibility.Collapsed
            Return
        End If

        Dim stale As New List(Of CliFindingInfo)()
        Dim errs As New List(Of CliFindingInfo)()
        For Each f In res.Findings
            If f Is Nothing Then Continue For
            If String.Equals(f.FindingType, "skipped_stale", StringComparison.Ordinal) Then
                stale.Add(f)
            ElseIf String.Equals(f.FindingType, "apply_error", StringComparison.Ordinal) Then
                errs.Add(f)
            End If
        Next
        If stale.Count = 0 AndAlso errs.Count = 0 Then
            _dupFindingsBox.Visibility = Visibility.Collapsed
            Return
        End If

        Const MaxListed As Integer = 15
        If stale.Count > 0 Then
            _dupFindingsBox.Children.Add(WpfControlKit.MakeLabel(
                Localization.Format(L("shell_dup_preview_stale_hdr_fmt"), stale.Count), "Warning", bold:=True))
            Dim shown = Math.Min(stale.Count, MaxListed)
            For i = 0 To shown - 1
                Dim item = stale(i)
                Dim reasonKey = StaleReasonKey(item)
                Dim line = If(reasonKey <> "", "- " & item.Message & " (" & L(reasonKey) & ")", "- " & item.Message)
                _dupFindingsBox.Children.Add(WpfControlKit.MakeLabel(line, "TextPrimary"))
            Next
            If stale.Count > shown Then
                _dupFindingsBox.Children.Add(WpfControlKit.MakeLabel(
                    Localization.Format(L("shell_dup_preview_stale_more_fmt"), stale.Count - shown), "TextMuted"))
            End If
        End If

        If errs.Count > 0 Then
            _dupFindingsBox.Children.Add(WpfControlKit.MakeLabel(
                Localization.Format(L("shell_dup_preview_apply_err_hdr_fmt"), errs.Count), "Danger", bold:=True))
            Dim shown = Math.Min(errs.Count, MaxListed)
            For i = 0 To shown - 1
                _dupFindingsBox.Children.Add(WpfControlKit.MakeLabel("- " & errs(i).Message, "TextPrimary"))
            Next
            If errs.Count > shown Then
                _dupFindingsBox.Children.Add(WpfControlKit.MakeLabel(
                    Localization.Format(L("shell_dup_preview_stale_more_fmt"), errs.Count - shown), "TextMuted"))
            End If
        End If

        _dupFindingsBox.Visibility = Visibility.Visible
    End Sub

    Private Shared Function StaleReasonKey(item As CliFindingInfo) As String
        If item Is Nothing OrElse item.Details Is Nothing Then Return ""
        Dim raw As Object = Nothing
        If Not item.Details.TryGetValue("reason", raw) OrElse raw Is Nothing Then Return ""
        Select Case raw.ToString()
            Case "changed" : Return "shell_dup_preview_stale_changed"
            Case "missing" : Return "shell_dup_preview_stale_missing"
            Case "keeper_changed" : Return "shell_dup_preview_stale_keeper_changed"
            Case "keeper_missing" : Return "shell_dup_preview_stale_keeper_missing"
            Case Else : Return ""
        End Select
    End Function

    Private Sub PopulateExportedReports(res As CliRunResult)
        _exportedReportsBox.Children.Clear()
        Dim reports = If(res IsNot Nothing AndAlso res.ResultInfo IsNot Nothing, res.ResultInfo.Reports, Nothing)
        If reports Is Nothing OrElse reports.Count = 0 Then
            _exportedReportsBox.Visibility = Visibility.Collapsed
            Return
        End If

        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each rawPath In reports
            Dim reportPath = If(rawPath, "").Trim()
            If reportPath = "" OrElse Not seen.Add(reportPath) Then Continue For

            Dim capturedPath = reportPath
            _exportedReportsBox.Children.Add(WpfControlKit.MakeLabel(
                Localization.Format(L("shell_exported_report_fmt"), capturedPath), "TextPrimary", bold:=True))

            Dim btnRow As New WrapPanel() With {
                .Orientation = Orientation.Horizontal,
                .Margin = New Thickness(0, 4, 0, 4)
            }
            Dim openBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_open_report"), "nav.open-external")
            AddHandler openBtn.Click, Sub() WpfUiHelpers.OpenTextFile(OwnerHandle(), capturedPath)

            Dim revealBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_reveal_report"), "content.folder")
            AddHandler revealBtn.Click, Sub() WpfUiHelpers.RevealFile(OwnerHandle(), capturedPath)

            btnRow.Children.Add(openBtn)
            btnRow.Children.Add(revealBtn)
            _exportedReportsBox.Children.Add(btnRow)
        Next

        _exportedReportsBox.Visibility = If(_exportedReportsBox.Children.Count > 0, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Public Shared Function ResultNumberLines(numbers As Dictionary(Of String, Object)) As List(Of String)
        Return ResultSummaryFormatter.FormatLines(numbers)
    End Function

    Public Shared Function ResultNumberLines(numbers As Dictionary(Of String, Object), dict As Dictionary(Of String, String)) As List(Of String)
        Return ResultSummaryFormatter.FormatLines(numbers, dict)
    End Function

    ' ---- KeepInput (non-sensitive only) ----

    Private Function CaptureKeptInput() As KeptJobInput
        Dim kept As New KeptJobInput With {
            .Target = _targetCombo.Text,
            .TargetDrive = If(ListedDriveInBox(), ""),
            .SecondTarget = _secondTargetBox.Text,
            .Size = _sizeBox.Text,
            .PresetIndex = If(_presetThorough.IsChecked.GetValueOrDefault(), 1, If(_presetCustom.IsChecked.GetValueOrDefault(), 2, 0)),
            .AutoDel = _optionsCheckAutoDel.IsChecked.GetValueOrDefault(),
            .NoDel = _optionsCheckNoDel.IsChecked.GetValueOrDefault(),
            .ShortFlag = _optionsCheckShort.IsChecked.GetValueOrDefault(),
            .Verify = _optionsCheckVerify.IsChecked.GetValueOrDefault(),
            .ProbeFix = _optionsCheckProbeFix.IsChecked.GetValueOrDefault(),
            .ForceFormat = _optionsCheckForceFormat.IsChecked.GetValueOrDefault(),
            .NoHist = _optionsCheckNoHist.IsChecked.GetValueOrDefault(),
            .DupRule = Math.Max(0, _dupRuleCombo.SelectedIndex),
            .CmpRule = Math.Max(0, _cmpRuleCombo.SelectedIndex),
            .CopyStrategy = Math.Max(0, _copyStrategyCombo.SelectedIndex),
            .CopyResume = _copyResumeCheck.IsChecked.GetValueOrDefault(),
            .RunModeTurbo = _runModeTurboCheck.IsChecked.GetValueOrDefault(),
            .RunModeBackground = _runModeBgCheck.IsChecked.GetValueOrDefault(),
            .RunModeVerified = _runModeVerifiedCheck.IsChecked.GetValueOrDefault(),
            .DupMove = _dupActionMove.IsChecked.GetValueOrDefault(),
            .DupMovePath = _dupMoveBox.Text,
            .DupListChecked = _dupListCheck.IsChecked.GetValueOrDefault(),
            .DupListPath = _dupListBox.Text,
            .DupQuiet = _dupQuietCheck.IsChecked.GetValueOrDefault(),
            .CheckFlags = _checkOptions.ExportValues()
        }
        _backupPanel.SaveTo(kept)
        _diskPanel.SaveTo(kept)
        _inspectPanel.SaveTo(kept)
        If IsCleanJob() Then
            kept.PruneMode = _prunePanel.IsPrune
            kept.PruneRules = _prunePanel.Rules()
        End If
        Return kept
    End Function

    Private Sub RestoreKeptInput(kept As KeptJobInput)
        If kept Is Nothing OrElse _job Is Nothing Then Return
        If kept.PathsOnly Then
            If _secondTargetBox.IsEnabled Then _secondTargetBox.Text = If(kept.SecondTarget, "")
            If Not String.IsNullOrEmpty(kept.Target) Then SetTarget(kept.Target)
            Return
        End If
        _suspendEvents = True
        If _showsPresets Then
            Select Case kept.PresetIndex
                Case 1 : _presetThorough.IsChecked = True
                Case 2 : If IsCheckup() Then _presetQuick.IsChecked = True Else _presetCustom.IsChecked = True
                Case Else : _presetQuick.IsChecked = True
            End Select
            If IsCheckup() Then UpdatePresetHint()
        End If
        _optionsCheckAutoDel.IsChecked = kept.AutoDel
        _optionsCheckNoDel.IsChecked = kept.NoDel
        _optionsCheckShort.IsChecked = kept.ShortFlag
        _optionsCheckVerify.IsChecked = kept.Verify
        _optionsCheckProbeFix.IsChecked = kept.ProbeFix
        _optionsCheckForceFormat.IsChecked = kept.ForceFormat
        _optionsCheckNoHist.IsChecked = kept.NoHist
        _sizeBox.Text = If(kept.Size, "")
        If kept.DupRule >= 0 AndAlso kept.DupRule < _dupRuleCombo.Items.Count Then _dupRuleCombo.SelectedIndex = kept.DupRule
        If kept.CmpRule >= 0 AndAlso kept.CmpRule < _cmpRuleCombo.Items.Count Then _cmpRuleCombo.SelectedIndex = kept.CmpRule
        If kept.CopyStrategy >= 0 AndAlso kept.CopyStrategy < _copyStrategyCombo.Items.Count Then _copyStrategyCombo.SelectedIndex = kept.CopyStrategy
        _copyResumeCheck.IsChecked = kept.CopyResume
        _runModeTurboCheck.IsChecked = kept.RunModeTurbo
        _runModeBgCheck.IsChecked = kept.RunModeBackground AndAlso Not kept.RunModeTurbo
        _runModeVerifiedCheck.IsChecked = kept.RunModeVerified
        If kept.DupMove Then _dupActionMove.IsChecked = True
        _dupMoveBox.Text = If(kept.DupMovePath, "")
        _dupListCheck.IsChecked = kept.DupListChecked
        If Not String.IsNullOrEmpty(kept.DupListPath) Then _dupListBox.Text = kept.DupListPath
        _dupQuietCheck.IsChecked = kept.DupQuiet
        If _secondTargetBox.IsEnabled Then _secondTargetBox.Text = If(kept.SecondTarget, "")
        _checkOptions.ImportValues(kept.CheckFlags)
        _backupPanel.RestoreFrom(kept)
        _diskPanel.RestoreFrom(kept)
        _inspectPanel.RestoreFrom(kept)
        If IsCleanJob() Then
            _prunePanel.Restore(kept.PruneMode, kept.PruneRules)
            ApplyPruneShape()
        End If
        _suspendEvents = False

        If Not String.IsNullOrEmpty(kept.TargetDrive) Then
            If Not SelectDriveRow(kept.TargetDrive) Then SetTarget(kept.TargetDrive)
        ElseIf Not String.IsNullOrEmpty(kept.Target) Then
            SetTarget(kept.Target)
        End If
        If IsBackup() Then
            _backupPanel.SetTarget(GetRawTarget())
            ApplyBackupShape()
        End If
        If IsInspect() Then
            ApplyInspectTargetShape()
            ApplyRunModeShape(_inspectPanel.ActiveVerb)
        End If
        UpdateOptionExclusions()
        UpdateOptionNotices()
        UpdateParamsVisibility()
        ApplyDestructiveAccent()
    End Sub

    ' A saved setup fills the form only: the typed confirmation is asked again, and a delete disposition picked for
    ' the previous folder does not carry over to this one.
    Private Sub ApplySavedSetup(kept As KeptJobInput)
        If _job Is Nothing OrElse _blockedBusyMode OrElse (_controller IsNot Nothing AndAlso _controller.JobRun.IsRunning) Then Return
        _wipeConfirmBox.Text = ""
        _dupActionReport.IsChecked = True
        RestoreKeptInput(kept)
        UpdatePlanCard()
        ScheduleDriveHealthRead()
    End Sub

    ' What History needs to open this run in the job page again. A sealed or secure run keeps no form.
    Private Sub RememberRun(res As CliRunResult, args As IList(Of String), setup As KeptJobInput)
        If res Is Nothing OrElse String.IsNullOrEmpty(res.ReportPath) OrElse CliRunner.IsSensitiveRun(args) Then Return
        Dim kept = SavedSetupStore.Clone(setup)
        kept.BackupRootConsent = False
        RunSidecar.Change(res.ReportPath, Sub(d)
                                              d.JobId = _jobId
                                              d.Setup = kept
                                          End Sub)
    End Sub

    Private Function OwnerHandle() As IntPtr
        Return If(_session IsNot Nothing, _session.OwnerHandle, IntPtr.Zero)
    End Function

    Private Sub ApplyRunModeShape(verb As String)
        Dim turbo As Boolean = False
        Dim bg As Boolean = False
        Dim ver As Boolean = False
        If IsDisk() AndAlso _job IsNot Nothing Then
            Select Case _job.DefaultVerb
                Case "new", "clone", "seal", "export"
                    turbo = True : bg = True : ver = True
                Case "compact"
                    turbo = True : bg = True
                Case "verify", "grow"
                    bg = True
            End Select
        Else
            Select Case verb
                Case "copy", "backup", "restore", "secure", "unsecure", "wipe"
                    turbo = True : bg = True : ver = True
                Case "fill"
                    bg = True
                    If Not _optionsCheckVerify.IsChecked.GetValueOrDefault() Then
                        turbo = True : ver = True
                    End If
                Case "check", "cd", "compare", "list", "sizes", "find-text", "text-info"
                    turbo = True : bg = True
                Case "hash"
                    turbo = True : bg = True : ver = (IsInspect() AndAlso _inspectPanel.IsHashWriteMode)
                Case "test", "clean", "reveal"
                    bg = True
            End Select
        End If
        SetVis(_runModeTurboCheck, turbo)
        SetVis(_runModeBgCheck, bg)
        SetVis(_runModeVerifiedCheck, ver)
        _runModeRow.Visibility = If(turbo OrElse bg OrElse ver, Visibility.Visible, Visibility.Collapsed)
    End Sub

    ' ---- Test seams for Phase3Harness ----

    Friend Sub SetTargetForTest(path As String)
        SetTarget(path)
    End Sub

    Friend Sub SetSecondTargetForTest(path As String)
        _secondTargetBox.Text = If(path, "")
        UpdatePlanCard()
    End Sub

    Friend Sub SetPruneForTest(rules As PrunePreset)
        _prunePanel.Restore(True, rules)
        ApplyPruneShape()
        UpdatePlanCard()
    End Sub

    Friend Function PruneApplyArgsForTest() As List(Of String)
        Return PruneArgs(apply:=True)
    End Function

    Friend Function CurrentCommand() As String
        Return _commandBox.Text
    End Function

    Friend Function CommandForCmd() As String
        If _job Is Nothing Then Return _commandBox.Text
        Return "filedo.exe " & ArgQuoting.JoinArgsForCmd(BuildCommandArgs(forPreview:=True))
    End Function

    Friend ReadOnly Property RunEnabledNow As Boolean
        Get
            Return _startBtn.IsEnabled
        End Get
    End Property

    Friend ReadOnly Property RunBlockedReason As String
        Get
            Return If(_runBlockedLabel.Visibility = Visibility.Visible, _runBlockedLabel.Text, "")
        End Get
    End Property

    Friend ReadOnly Property WipeMismatchHintVisible As Boolean
        Get
            Return _wipeConfirmMismatchLabel IsNot Nothing AndAlso _wipeConfirmMismatchLabel.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property StartButtonToneForTest As String
        Get
            Return If(StartButtonTone(), "")
        End Get
    End Property

    Friend Sub SetWipeInputsForTest(typed As String)
        _wipeConfirmBox.Text = If(typed, "")
        UpdateStartButtonState()
    End Sub

    Friend Sub SetCountForTest(files As Long, folders As Long)
        _countedFiles = files
        _countedFolders = folders
        UpdatePlanCard()
    End Sub

    Friend Sub SetDupActionForTest(action As String, Optional moveTo As String = "")
        Select Case If(action, "").ToLowerInvariant()
            Case "del", "delete" : _dupActionDelete.IsChecked = True
            Case "move"
                _dupActionMove.IsChecked = True
                _dupMoveBox.Text = moveTo
            Case Else : _dupActionReport.IsChecked = True
        End Select
        OptionChanged()
    End Sub

    Friend Sub SetCompareForTest(dest As String, rule As String)
        _secondTargetBox.Text = If(dest, "")
        Dim idx = Array.IndexOf(CliRules.CmpRuleTokens, If(rule, ""))
        If idx >= 0 Then _cmpRuleCombo.SelectedIndex = idx
        OptionChanged()
    End Sub

    Friend Sub SetCopyStrategyForTest(strategy As String)
        Dim idx = Array.IndexOf(CliRules.CopyVerbs, If(strategy, "copy"))
        If idx >= 0 Then _copyStrategyCombo.SelectedIndex = idx
        OptionChanged()
    End Sub

    Friend Sub SetCopyResumeForTest(enabled As Boolean)
        _copyResumeCheck.IsChecked = enabled
        OptionChanged()
    End Sub

    Friend Sub SetConfirmWordForTest(typed As String)
        _wipeConfirmBox.Text = If(typed, "")
        UpdateStartButtonState()
    End Sub

    Friend Sub SetCredentialPairForTest(first As String, second As String)
        _credPair.Text = If(first, "")
        _credConfirmPair.Text = If(second, "")
        CredentialChanged()
    End Sub

    Friend Sub SetFdsecDispositionForTest(disp As String, Optional dest As String = "", Optional rename As Boolean = False, Optional delContainer As Boolean = False)
        If _fdsecKeepRadio.Visibility = Visibility.Visible Then
            Select Case If(disp, "keep").ToLowerInvariant()
                Case "del" : _fdsecDelRadio.IsChecked = True
                Case "wipe" : _fdsecWipeRadio.IsChecked = True
                Case Else : _fdsecKeepRadio.IsChecked = True
            End Select
        End If
        _fdsecRenameCheck.IsChecked = rename
        _fdsecDelContainerCheck.IsChecked = delContainer
        If Not String.IsNullOrEmpty(dest) Then _secondTargetBox.Text = dest
        FdsecOptionChanged()
    End Sub

    Friend Sub SetBackupForTest(dest As String, sealed As Boolean, keepZip As Boolean, level As String, root As Boolean,
                                skipLinks As Boolean, suffix As Boolean, del As Boolean,
                                Optional keep As String = "", Optional stem As String = "",
                                Optional keepDays As String = "", Optional keepMonthly As Boolean = False)
        _secondTargetBox.Text = If(dest, "")
        _backupPanel.SetForTest(sealed, keepZip, level, root, skipLinks, suffix, del, keep, stem, keepDays, keepMonthly)
    End Sub

    Friend Sub SetDiskForTest(o As DiskOptions, password As String, newPassword As String, typed As String)
        _diskPanel.SetForTest(o, password, newPassword, typed)
    End Sub

    Friend Sub SetDiskFactsForTest(f As ContainerFacts)
        _diskPanel.SetFacts(f)
        ApplyDestructiveAccent()
        UpdatePlanCard()
    End Sub

    Friend Sub SetDriveHealthForTest(report As DriveHealthReport)
        _driveHealthCard.SetReport(report)
    End Sub

    Friend Sub SetInspectForTest(mode As String,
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
        _inspectPanel.SetForTest(mode, namePattern, newer, older, minSize, maxSize, sortBy, order, limit, depth, algo, hashAction, expectHex, listFile, forceWrite,
                                 findPattern, ignoreCase, useRegex, filesOnly, maxMatches, encoding, textShow, includeBinary)
    End Sub

    Friend ReadOnly Property InspectPanelForTest As WpfInspectOptionsPanel
        Get
            Return _inspectPanel
        End Get
    End Property

    Friend ReadOnly Property DriveHealthPanelForTest As WpfDriveHealthPanel
        Get
            Return _driveHealthCard
        End Get
    End Property

    Friend Sub SetSizeForTest(text As String)
        If _showsPresets Then _presetCustom.IsChecked = True
        _sizeBox.Text = If(text, "")
        UpdatePlanCard()
    End Sub

    Friend Sub SetCheckFlagForTest(name As String, value As String)
        _checkOptions.SetFlagForTest(name, value)
        UpdatePlanCard()
    End Sub

    Friend Function RunEnvironmentForTest() As Dictionary(Of String, String)
        If IsDisk() Then Return _diskPanel.EnvironmentForRun()
        If (IsFdsec() OrElse BackupWantsPassword()) AndAlso Not String.IsNullOrEmpty(_credPair.Text) Then
            Return New Dictionary(Of String, String) From {{DiskCommands.CredentialEnvName, _credPair.Text}}
        End If
        Return Nothing
    End Function

    Friend Sub SaveKeptInputNowForTest()
        _controller?.SaveKeptInput(_jobId, CaptureKeptInput())
    End Sub

    Friend ReadOnly Property LogViewForTest As KitLogView
        Get
            Return _logView
        End Get
    End Property

    Friend ReadOnly Property VerdictTextForTest As String
        Get
            If _resultCard.Visibility <> Visibility.Visible Then Return ""
            Dim tb = TryCast(_verdictBadge.Child, TextBlock)
            Return If(tb IsNot Nothing, tb.Text, "")
        End Get
    End Property

    Friend ReadOnly Property VerdictGlyphIdForTest As String
        Get
            If _resultCard.Visibility <> Visibility.Visible Then Return ""
            Return If(_verdictGlyph.GlyphId, "")
        End Get
    End Property

    Friend ReadOnly Property VerdictReasonTextForTest As String
        Get
            If _resultCard.Visibility <> Visibility.Visible OrElse _verdictReasonLabel.Visibility <> Visibility.Visible Then Return ""
            Return If(_verdictReasonLabel.Text, "")
        End Get
    End Property

    Friend ReadOnly Property CredentialNoticeTextForTest As String
        Get
            If _credNoticeLabel.Visibility <> Visibility.Visible Then Return ""
            Return If(_credNoticeLabel.Text, "")
        End Get
    End Property

    Friend ReadOnly Property FdsecNoticeTextForTest As String
        Get
            If _fdsecNoticeLabel.Visibility <> Visibility.Visible Then Return ""
            Return If(_fdsecNoticeLabel.Text, "")
        End Get
    End Property

    Friend ReadOnly Property FdsecOutputsTextForTest As String
        Get
            If _resultCard.Visibility <> Visibility.Visible OrElse _fdsecOutputsBox.Visibility <> Visibility.Visible Then Return ""
            Dim parts As New List(Of String)()
            For Each child As UIElement In _fdsecOutputsBox.Children
                Dim tb = TryCast(child, TextBlock)
                If tb IsNot Nothing AndAlso Not String.IsNullOrEmpty(tb.Text) Then parts.Add(tb.Text)
            Next
            Return String.Join(Environment.NewLine, parts)
        End Get
    End Property

    Friend ReadOnly Property FdsecOpenFolderButtonCountForTest As Integer
        Get
            If _resultCard.Visibility <> Visibility.Visible OrElse _fdsecOutputsBox.Visibility <> Visibility.Visible Then Return 0
            Dim count = 0
            For Each child As UIElement In _fdsecOutputsBox.Children
                Dim row = TryCast(child, WrapPanel)
                If row IsNot Nothing Then
                    For Each btn As UIElement In row.Children
                        If TypeOf btn Is Button Then count += 1
                    Next
                End If
            Next
            Return count
        End Get
    End Property

    Friend Sub ShowResultForTest(res As CliRunResult)
        ShowResultCard(res)
    End Sub

    Friend ReadOnly Property ResultNumbersTextForTest As String
        Get
            If _resultCard.Visibility <> Visibility.Visible Then Return ""
            Return If(_resultNumbersLabel.Text, "")
        End Get
    End Property

    Friend ReadOnly Property FileFactsTextForTest As String
        Get
            If _resultCard.Visibility <> Visibility.Visible OrElse _fileFactsBox.Visibility <> Visibility.Visible Then Return ""
            Return String.Join(vbLf, _fileFactsBox.Children.OfType(Of TextBlock)().Select(Function(t) t.Text))
        End Get
    End Property

    Friend ReadOnly Property ExportedReportsTextForTest As String
        Get
            If _resultCard.Visibility <> Visibility.Visible OrElse _exportedReportsBox.Visibility <> Visibility.Visible Then Return ""
            Dim parts As New List(Of String)()
            For Each child As UIElement In _exportedReportsBox.Children
                Dim tb = TryCast(child, TextBlock)
                If tb IsNot Nothing AndAlso Not String.IsNullOrEmpty(tb.Text) Then parts.Add(tb.Text)
            Next
            Return String.Join(Environment.NewLine, parts)
        End Get
    End Property

    Friend ReadOnly Property ExportedReportButtonCountForTest As Integer
        Get
            If _resultCard.Visibility <> Visibility.Visible OrElse _exportedReportsBox.Visibility <> Visibility.Visible Then Return 0
            Dim count = 0
            For Each child As UIElement In _exportedReportsBox.Children
                Dim row = TryCast(child, WrapPanel)
                If row IsNot Nothing Then
                    For Each btn As UIElement In row.Children
                        If TypeOf btn Is Button Then count += 1
                    Next
                End If
            Next
            Return count
        End Get
    End Property

    Friend ReadOnly Property IsBusyBannerVisibleForTest As Boolean
        Get
            Return _busyBanner.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property CredentialTextForTest As String
        Get
            Return _credPair.Text
        End Get
    End Property

    Friend ReadOnly Property ConfirmTextForTest As String
        Get
            Return _wipeConfirmBox.Text
        End Get
    End Property

    Friend ReadOnly Property CheckOptionsForTest As WpfCheckOptionsPanel
        Get
            Return _checkOptions
        End Get
    End Property

    Friend ReadOnly Property ChangeSettingsButtonVisibleForTest As Boolean
        Get
            Return _resultCard.Visibility = Visibility.Visible AndAlso _actionChangeSettingsBtn.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property RunAgainButtonVisibleForTest As Boolean
        Get
            Return _resultCard.Visibility = Visibility.Visible AndAlso _actionRunAgainBtn.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property DropHintTextForTest As String
        Get
            Return If(_dropHintLabel IsNot Nothing, _dropHintLabel.Text, "")
        End Get
    End Property

    Friend ReadOnly Property RunBlockedVisibleForTest As Boolean
        Get
            Return _runBlockedLabel IsNot Nothing AndAlso _runBlockedLabel.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property RunBlockedTextForTest As String
        Get
            Return If(_runBlockedLabel IsNot Nothing, _runBlockedLabel.Text, "")
        End Get
    End Property

    Friend ReadOnly Property DiskResultMountNowVisibleForTest As Boolean
        Get
            Return _resultCard.Visibility = Visibility.Visible AndAlso _diskResult IsNot Nothing AndAlso _diskResult.MountNowVisibleForTest
        End Get
    End Property

    Friend ReadOnly Property DiskResultManagerVisibleForTest As Boolean
        Get
            Return _resultCard.Visibility = Visibility.Visible AndAlso _diskResult IsNot Nothing AndAlso _diskResult.ManagerVisibleForTest
        End Get
    End Property

    Friend ReadOnly Property StartButtonForTest As Button
        Get
            Return _startBtn
        End Get
    End Property

    Friend ReadOnly Property ScrollViewerForTest As ScrollViewer
        Get
            Return _scroll
        End Get
    End Property

    Friend Sub ClickChangeSettingsForTest()
        _controller?.JobRun.ClearVerdict()
        ShowSetupCards()
    End Sub

    Friend ReadOnly Property ToggleOutputButtonVisibleForTest As Boolean
        Get
            Return _toggleOutputBtn.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property ToggleOutputButtonTextForTest As String
        Get
            Dim sp = TryCast(_toggleOutputBtn.Content, StackPanel)
            If sp IsNot Nothing Then
                For Each child In sp.Children
                    Dim tb = TryCast(child, TextBlock)
                    If tb IsNot Nothing Then Return If(tb.Text, "")
                Next
            End If
            Return ""
        End Get
    End Property

    Friend ReadOnly Property RawOutputDrawerVisibleForTest As Boolean
        Get
            Return _rawOutputDrawer.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property ToggleOutputAutomationIdForTest As String
        Get
            Return AutomationProperties.GetAutomationId(_toggleOutputBtn)
        End Get
    End Property

    Friend Sub ClickToggleOutputForTest()
        ToggleOutputDrawer()
    End Sub

    Friend Function OptionTooltipsForTest() As Dictionary(Of String, String)
        Return New Dictionary(Of String, String)(StringComparer.Ordinal) From {
            {"shell_opt_autodel", TryCast(_optionsCheckAutoDel?.ToolTip, String)},
            {"shell_opt_nodel", TryCast(_optionsCheckNoDel?.ToolTip, String)},
            {"shell_opt_short", TryCast(_optionsCheckShort?.ToolTip, String)},
            {"shell_opt_verify", TryCast(_optionsCheckVerify?.ToolTip, String)},
            {"shell_opt_nohist", TryCast(_optionsCheckNoHist?.ToolTip, String)},
            {"shell_run_mode_turbo", TryCast(_runModeTurboCheck?.ToolTip, String)},
            {"shell_run_mode_background", TryCast(_runModeBgCheck?.ToolTip, String)},
            {"shell_run_mode_verified", TryCast(_runModeVerifiedCheck?.ToolTip, String)}
        }
    End Function

    Friend Function CopyStrategyItemsForTest() As List(Of String)
        Dim items As New List(Of String)()
        If _copyStrategyCombo IsNot Nothing Then
            For Each item In _copyStrategyCombo.Items
                items.Add(If(TryCast(item, String), ""))
            Next
        End If
        Return items
    End Function

    Friend ReadOnly Property CopyNoOverwriteNoteVisibleForTest As Boolean
        Get
            Return _copyNoOverwriteNote IsNot Nothing AndAlso _copyNoOverwriteNote.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property CopyNoOverwriteNoteTextForTest As String
        Get
            Return If(_copyNoOverwriteNote?.Text, "")
        End Get
    End Property

    Friend ReadOnly Property SizeLabelTextForTest As String
        Get
            Return If(_sizeLabel?.Text, "")
        End Get
    End Property

    Friend ReadOnly Property SizePlaceholderTextForTest As String
        Get
            Return If(_sizePlaceholder?.Text, "")
        End Get
    End Property

    Friend ReadOnly Property SizePlaceholderVisibleForTest As Boolean
        Get
            Return _sizePlaceholder IsNot Nothing AndAlso _sizePlaceholder.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property PresetHintTextForTest As String
        Get
            Return If(_presetHintLabel?.Text, "")
        End Get
    End Property

    Friend ReadOnly Property PresetHintVisibleForTest As Boolean
        Get
            Return _presetHintLabel IsNot Nothing AndAlso _presetHintLabel.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property ThoroughPresetCaptionForTest As String
        Get
            Dim tb = TryCast(_presetThorough?.Content, TextBlock)
            Return If(tb?.Text, "")
        End Get
    End Property

    Friend ReadOnly Property ThoroughPresetTooltipForTest As String
        Get
            Return If(TryCast(_presetThorough?.ToolTip, String), "")
        End Get
    End Property

    Friend Sub SelectThoroughPresetForTest()
        _presetThorough.IsChecked = True
    End Sub

    Friend ReadOnly Property QuickPresetCheckedForTest As Boolean
        Get
            Return _presetQuick.IsChecked.GetValueOrDefault()
        End Get
    End Property

    Friend ReadOnly Property PresetCustomVisibleForTest As Boolean
        Get
            Return _presetCustom.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property PresetHintAutomationIdForTest As String
        Get
            Return If(_presetHintLabel Is Nothing, "", AutomationProperties.GetAutomationId(_presetHintLabel))
        End Get
    End Property

    Friend Sub ApplyProgressForTest(p As CliProgressInfo, elapsed As TimeSpan, target As String)
        ApplyProgress(p, elapsed, target)
    End Sub

    Friend ReadOnly Property ProgressBarIndeterminateForTest As Boolean
        Get
            Return _progressBar.IsIndeterminate
        End Get
    End Property

    Friend ReadOnly Property ProgressPercentTextForTest As String
        Get
            Return If(_percentLabel.Text, "")
        End Get
    End Property

    Friend ReadOnly Property ProgressPercentVisibleForTest As Boolean
        Get
            Return _percentLabel.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property ProgressThroughputTextForTest As String
        Get
            Return If(_throughputLabel.Text, "")
        End Get
    End Property

    Friend ReadOnly Property ProgressThroughputVisibleForTest As Boolean
        Get
            Return _throughputLabel.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property ProgressTimeTextForTest As String
        Get
            Return If(_timeLabel.Text, "")
        End Get
    End Property

    Friend ReadOnly Property ResultDetailsVisibleForTest As Boolean
        Get
            Return _resultCard.Visibility = Visibility.Visible AndAlso _resultDetailBox.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property ResultDetailsExpandedForTest As Boolean
        Get
            Return ResultDetailsVisibleForTest AndAlso _resultDetailFrame.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property ResultDetailsMoreVisibleForTest As Boolean
        Get
            Return ResultDetailsExpandedForTest AndAlso _resultDetailMoreLabel.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property ResultDetailsToggleTextForTest As String
        Get
            Dim sp = TryCast(_resultDetailToggleBtn?.Content, StackPanel)
            If sp IsNot Nothing Then
                For Each child In sp.Children
                    Dim tb = TryCast(child, TextBlock)
                    If tb IsNot Nothing Then Return If(tb.Text, "")
                Next
            End If
            Return ""
        End Get
    End Property

    Friend ReadOnly Property ResultDetailsTextForTest As String
        Get
            If Not ResultDetailsVisibleForTest Then Return ""
            Dim parts As New List(Of String)()
            CollectTextBlocks(_resultDetailStack, parts)
            If _resultDetailMoreLabel.Visibility = Visibility.Visible AndAlso Not String.IsNullOrEmpty(_resultDetailMoreLabel.Text) Then
                parts.Add(_resultDetailMoreLabel.Text)
            End If
            Return String.Join(Environment.NewLine, parts)
        End Get
    End Property

    Private Shared Sub CollectTextBlocks(parent As DependencyObject, output As List(Of String))
        If parent Is Nothing Then Return
        Dim tb = TryCast(parent, TextBlock)
        If tb IsNot Nothing Then
            If Not String.IsNullOrEmpty(tb.Text) Then output.Add(tb.Text)
            Return
        End If
        Dim panel = TryCast(parent, Panel)
        If panel IsNot Nothing Then
            For Each child As UIElement In panel.Children
                CollectTextBlocks(child, output)
            Next
            Return
        End If
        Dim border = TryCast(parent, Border)
        If border IsNot Nothing AndAlso border.Child IsNot Nothing Then
            CollectTextBlocks(border.Child, output)
        End If
    End Sub

    Friend Sub ClickResultDetailsToggleForTest()
        ToggleResultDetails()
    End Sub

    Friend ReadOnly Property OpenRunReportButtonVisibleForTest As Boolean
        Get
            Return _resultCard.Visibility = Visibility.Visible AndAlso _actionOpenRunReportBtn.Visibility = Visibility.Visible
        End Get
    End Property

End Class
