Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Controls
Imports Sza.UiKit.Controls
Imports Sza.UiKit.Glyphs
Imports Sza.UiKit.Model
Imports Sza.UiKit.Theme

' CustomPage builder & view for the expert Command page (FILEDO-0277).
' Ports filedo_win_vb/CommandView.vb onto WPF + KitLogView + JobSessionController.
Public Module CommandPageSpec

    Public Function Build(host As FileDoKitHost, controller As JobSessionController) As CustomPage
        Return New CustomPage With {
            .Create = Function(session) New WpfCommandPageView(host, controller, session)
        }
    End Function

End Module

Public NotInheritable Class WpfCommandPageView
    Inherits Grid

    Public Shared ReadOnly Operations As String() = {
        "info", "speed", "test", "fill", "clean", "probe", "recover",
        "cd", "compare", "check",
        "copy", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy", "rehash",
        "wipe", "secure", "unsecure", "reveal", "fdsec info", "fdsec verify",
        "backup", "backup sec", "restore",
        "from", "hist", "fdsec register", "fdsec unregister", "help"
    }

    Private Shared ReadOnly TargetFirstOps As String() = {
        "info", "speed", "test", "fill", "clean", "probe", "recover", "cd", "wipe",
        "secure", "unsecure", "reveal"
    }

    Private Shared ReadOnly NoTargetOps As String() = {
        "hist", "help", "fdsec register", "fdsec unregister"
    }

    Private Shared ReadOnly WordRank As String() = {
        "", "CLEAN", "MOVE", "DELETE", "DISCARD", "PROBE", "FIX", "RECOVER",
        WpfDiskOptionsPanel.FormatWord, WpfDiskOptionsPanel.DestroyWord, "WIPE"
    }

    Private Shared ReadOnly ProbeYesWords As String() = {"yes", "y", "allright", "force"}
    Private Shared ReadOnly CleanYesWords As String() = {"--yes", "-y", "yes", "y", "--force", "/y"}

    Private ReadOnly _host As FileDoKitHost
    Private ReadOnly _controller As JobSessionController
    Private ReadOnly _session As IPageSession
    Private ReadOnly _dict As Dictionary(Of String, String)

    Private _scroll As ScrollViewer
    Private _stack As StackPanel

    ' Input card
    Private _inputCard As Border
    Private _opCombo As ComboBox
    Private _browseOpsBtn As Button
    Private _opHintLabel As TextBlock
    Private _targetLabel As TextBlock
    Private _targetRow As Grid
    Private _targetCombo As ComboBox
    Private _browseFolderBtn As Button
    Private _browseFileBtn As Button
    Private _paramLabel As TextBlock
    Private _paramRow As Grid
    Private _paramBox As TextBox
    Private _browseDestBtn As Button
    Private _flagsLabel As TextBlock
    Private _flagsFlow As WrapPanel

    Private _flagCheckShort As CheckBox
    Private _flagCheckDel As CheckBox
    Private _flagCheckNoDel As CheckBox
    Private _flagCheckMax As CheckBox
    Private _flagCheckVerify As CheckBox
    Private _flagCheckYes As CheckBox
    Private _flagCheckFix As CheckBox
    Private _flagCheckFormat As CheckBox
    Private _flagCheckAllUsers As CheckBox
    Private _flagCheckNoHist As CheckBox
    Private _flagCheckForce As CheckBox
    Private _flagCheckWipe As CheckBox
    Private _flagCheckRename As CheckBox
    Private _flagCheckHere As CheckBox
    Private _flagCheckRw As CheckBox
    Private _flagCheckKeep As CheckBox

    Private _rulesRow As StackPanel
    Private _dupRuleLabel As TextBlock
    Private _dupRuleCombo As ComboBox
    Private _dupActionLabel As TextBlock
    Private _dupActionCombo As ComboBox
    Private _dupMoveBox As TextBox
    Private _dupMoveBrowseBtn As Button
    Private _dupListLabel As TextBlock
    Private _dupListBox As TextBox
    Private _dupQuietCheck As CheckBox
    Private _cmpRuleLabel As TextBlock
    Private _cmpRuleCombo As ComboBox
    Private _ruleNotice As TextBlock
    Private _checkOptions As WpfCheckOptionsPanel

    Private _credRow As StackPanel
    Private _credLabel As TextBlock
    Private _credPair As SecretPairControl
    Private _credShowCheck As CheckBox
    Private _credConfirmLabel As TextBlock
    Private _credConfirmPair As SecretPairControl
    Private _credNoticeLabel As TextBlock
    Private _fdsecNoticeLabel As TextBlock

    ' Run card
    Private _runCard As Border
    Private _cmdLineBox As TextBox
    Private _wipeRow As StackPanel
    Private _wipeLabel As TextBlock
    Private _wipeBox As TextBox
    Private _wipeNotice As TextBlock
    Private _runBtn As Button
    Private _stopBtn As Button
    Private _copyBtn As Button
    Private _shortcutBtn As Button
    Private _recentBtn As Button
    Private _verdictGlyph As KitGlyph
    Private _verdictLabel As TextBlock
    Private _progressBar As ProgressBar
    Private _logView As KitLogView

    Private _suspendEvents As Boolean = False
    Private _drivesListed As Boolean = False
    Private _delTickedByFill As Boolean = False
    Private _confirmationLine As String = ""
    Private _subscribedToRun As Boolean = False

    Public Sub New(host As FileDoKitHost, controller As JobSessionController, session As IPageSession)
        _host = host
        _controller = controller
        _session = session
        _dict = Localization.GetDict(ShellSettings.Language())

        UseLayoutRounding = True
        SnapsToDevicePixels = True

        BuildLayout()
        PopulateControls()
        ApplyPendingHandoff()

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
        _stack = New StackPanel() With {
            .Orientation = Orientation.Vertical,
            .Margin = New Thickness(0, 0, 0, 12)
        }

        BuildInputCard()
        BuildRunCard()

        _stack.Children.Add(_inputCard)
        _stack.Children.Add(_runCard)
        _scroll.Content = _stack
        Children.Add(_scroll)
    End Sub

    Private Sub BuildInputCard()
        _inputCard = WpfControlKit.MakeCard()
        Dim stack As New StackPanel() With {.Orientation = Orientation.Vertical}

        stack.Children.Add(WpfControlKit.MakeStepHeader(L("shell_step1")))
        stack.Children.Add(WpfControlKit.MakeLabel(L("ui_operation")))

        Dim opRow As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        _opCombo = WpfControlKit.MakeComboBox(L("ui_operation"), editable:=False, width:=260)
        AutomationProperties.SetAutomationId(_opCombo, "help:operation")
        _opCombo.Margin = New Thickness(0, 0, 8, 0)
        AddHandler _opCombo.SelectionChanged, Sub() If Not _suspendEvents Then ApplyOperationShape()
        _browseOpsBtn = WpfControlKit.MakeGlyphButton(L("opguide_browse"), "app.command-line", Nothing, New Thickness(0))
        _browseOpsBtn.ToolTip = L("opguide_browse_tip")
        AddHandler _browseOpsBtn.Click, AddressOf BrowseOperations_Click
        opRow.Children.Add(_opCombo)
        opRow.Children.Add(_browseOpsBtn)
        stack.Children.Add(opRow)

        _opHintLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _opHintLabel.Margin = New Thickness(0, 2, 0, 8)
        stack.Children.Add(_opHintLabel)

        ' Step 2
        stack.Children.Add(WpfControlKit.MakeStepHeader(L("shell_step2")))
        _targetLabel = WpfControlKit.MakeLabel(L("shell_lbl_target"))
        stack.Children.Add(_targetLabel)

        _targetRow = New Grid() With {.Margin = New Thickness(0, 2, 0, 8)}
        AutomationProperties.SetAutomationId(_targetRow, "help:target")
        _targetRow.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        _targetRow.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        _targetRow.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})

        _targetCombo = WpfControlKit.MakeComboBox(L("shell_lbl_target"), editable:=True)
        _targetCombo.Margin = New Thickness(0, 0, 8, 0)
        AddHandler _targetCombo.SelectionChanged, Sub() If Not _suspendEvents Then BuildCommandLine()
        _targetCombo.[AddHandler](System.Windows.Controls.Primitives.TextBoxBase.TextChangedEvent,
                                  New TextChangedEventHandler(Sub(s, e) If Not _suspendEvents Then BuildCommandLine()))

        _browseFolderBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_browse_folder"), "action.choose-folder", Nothing, New Thickness(0, 0, 8, 0))
        AddHandler _browseFolderBtn.Click,
            Sub()
                Dim picked = ""
                If WpfUiHelpers.ChooseFolder(OwnerHandle(), L("shell_dlg_select_folder"), ShellSettings.TargetRole, _targetCombo.Text, picked) Then
                    _targetCombo.Text = picked
                End If
            End Sub

        _browseFileBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_browse_file"), "action.choose-file", Nothing, New Thickness(0))
        AddHandler _browseFileBtn.Click,
            Sub()
                Dim picked = ""
                If WpfUiHelpers.ChooseFile(OwnerHandle(), L("shell_dlg_select_file"), "", ShellSettings.TargetRole, _targetCombo.Text, picked) Then
                    _targetCombo.Text = picked
                End If
            End Sub

        Grid.SetColumn(_targetCombo, 0)
        Grid.SetColumn(_browseFolderBtn, 1)
        Grid.SetColumn(_browseFileBtn, 2)
        _targetRow.Children.Add(_targetCombo)
        _targetRow.Children.Add(_browseFolderBtn)
        _targetRow.Children.Add(_browseFileBtn)
        stack.Children.Add(_targetRow)

        ' Step 3
        stack.Children.Add(WpfControlKit.MakeStepHeader(L("shell_step3")))
        _paramLabel = WpfControlKit.MakeLabel(L("shell_lbl_params"))
        stack.Children.Add(_paramLabel)

        _paramRow = New Grid() With {.Margin = New Thickness(0, 2, 0, 6)}
        AutomationProperties.SetAutomationId(_paramRow, "help:parameter")
        _paramRow.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        _paramRow.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        _paramBox = WpfControlKit.MakeTextBox(L("shell_lbl_params"))
        _paramBox.Margin = New Thickness(0, 0, 8, 0)
        AddHandler _paramBox.TextChanged, Sub() If Not _suspendEvents Then BuildCommandLine()
        _browseDestBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_browse_folder"), "action.choose-folder", Nothing, New Thickness(0))
        _browseDestBtn.Visibility = Visibility.Collapsed
        AddHandler _browseDestBtn.Click,
            Sub()
                Dim picked = ""
                If WpfUiHelpers.ChooseFolder(OwnerHandle(), L("shell_dlg_select_dest"), ShellSettings.DestinationRole, _paramBox.Text, picked) Then
                    _paramBox.Text = picked
                End If
            End Sub
        Grid.SetColumn(_paramBox, 0)
        Grid.SetColumn(_browseDestBtn, 1)
        _paramRow.Children.Add(_paramBox)
        _paramRow.Children.Add(_browseDestBtn)
        stack.Children.Add(_paramRow)

        _flagsLabel = WpfControlKit.MakeLabel(L("ui_flags"))
        stack.Children.Add(_flagsLabel)

        _flagsFlow = New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        AutomationProperties.SetAutomationId(_flagsFlow, "help:flags")
        _flagCheckShort = NewFlag("short", "fl_short")
        _flagCheckDel = NewFlag("del", "fl_del")
        AddHandler _flagCheckDel.Click, Sub() _delTickedByFill = False
        _flagCheckNoDel = NewFlag("nodel", "fl_nodel")
        _flagCheckMax = NewFlag("max", "fl_max")
        _flagCheckVerify = NewFlag("verify", "fl_verify")
        _flagCheckYes = NewFlag("yes", "fl_yes")
        _flagCheckYes.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("Danger"))
        _flagCheckFix = NewFlag("fix", "fl_fix")
        _flagCheckFormat = NewFlag("format", "fl_format")
        _flagCheckFormat.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("Danger"))
        _flagCheckAllUsers = NewFlag("-all-users", "fl_all_users")
        _flagCheckNoHist = NewFlag("nohist", "fl_nohist")
        _flagCheckWipe = NewFlag("wipe", "fl_fdsec_wipe")
        _flagCheckRename = NewFlag("rename", "fl_rename")
        _flagCheckHere = NewFlag("here", "fl_here")
        _flagCheckRw = NewFlag("-rw", "fl_rw")
        _flagCheckKeep = NewFlag("-keep", "fl_keep")
        _flagCheckForce = NewFlag("-y / --force", "fl_force")
        _flagCheckForce.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("Danger"))

        For Each c In New CheckBox() {
            _flagCheckShort, _flagCheckDel, _flagCheckNoDel, _flagCheckMax, _flagCheckVerify,
            _flagCheckYes, _flagCheckFix, _flagCheckFormat, _flagCheckAllUsers,
            _flagCheckWipe, _flagCheckRename, _flagCheckHere, _flagCheckRw, _flagCheckKeep,
            _flagCheckNoHist, _flagCheckForce
        }
            _flagsFlow.Children.Add(c)
        Next
        stack.Children.Add(_flagsFlow)

        BuildRulesRow()
        BuildCredentialRow()
        _checkOptions = New WpfCheckOptionsPanel() With {.Visibility = Visibility.Collapsed}
        AddHandler _checkOptions.Changed, Sub() If Not _suspendEvents Then BuildCommandLine()

        stack.Children.Add(_rulesRow)
        stack.Children.Add(_credRow)
        stack.Children.Add(_fdsecNoticeLabel)
        stack.Children.Add(_checkOptions)

        _inputCard.Child = stack
    End Sub

    Private Function NewFlag(text As String, helpKey As String) As CheckBox
        Dim c = WpfControlKit.MakeCheckBox(text)
        c.Visibility = Visibility.Collapsed
        c.ToolTip = L(helpKey)
        AddHandler c.Checked, Sub() If Not _suspendEvents Then BuildCommandLine()
        AddHandler c.Unchecked, Sub() If Not _suspendEvents Then BuildCommandLine()
        Return c
    End Function

    Private Sub BuildRulesRow()
        _rulesRow = New StackPanel() With {.Orientation = Orientation.Vertical, .Margin = New Thickness(0, 6, 0, 2), .Visibility = Visibility.Collapsed}

        Dim dupWrap As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        _dupRuleLabel = WpfControlKit.MakeLabel(L("shell_dup_rule"))
        _dupRuleLabel.VerticalAlignment = VerticalAlignment.Center
        _dupRuleLabel.Margin = New Thickness(0, 0, 6, 0)
        _dupRuleCombo = WpfControlKit.MakeComboBox(L("shell_dup_rule"), editable:=False)
        _dupRuleCombo.MinWidth = 150
        _dupRuleCombo.Margin = New Thickness(0, 2, 16, 2)
        For Each tok In CliRules.DupRuleTokens
            _dupRuleCombo.Items.Add(If(tok = "", L("shell_dup_rule_default"), tok))
        Next
        _dupRuleCombo.SelectedIndex = 0
        AddHandler _dupRuleCombo.SelectionChanged, Sub() If Not _suspendEvents Then RuleChanged()

        _dupActionLabel = WpfControlKit.MakeLabel(L("shell_dup_action"))
        _dupActionLabel.VerticalAlignment = VerticalAlignment.Center
        _dupActionLabel.Margin = New Thickness(0, 0, 6, 0)
        _dupActionCombo = WpfControlKit.MakeComboBox(L("shell_dup_action"), editable:=False)
        _dupActionCombo.MinWidth = 150
        _dupActionCombo.Margin = New Thickness(0, 2, 12, 2)
        _dupActionCombo.Items.Add(L("shell_dup_report"))
        _dupActionCombo.Items.Add("del")
        _dupActionCombo.Items.Add("move")
        _dupActionCombo.SelectedIndex = 0
        AddHandler _dupActionCombo.SelectionChanged, Sub() If Not _suspendEvents Then RuleChanged()

        _dupMoveBox = WpfControlKit.MakeTextBox(L("dup_move"), 170)
        _dupMoveBox.Margin = New Thickness(0, 2, 6, 2)
        _dupMoveBox.IsEnabled = False
        AddHandler _dupMoveBox.TextChanged, Sub() If Not _suspendEvents Then BuildCommandLine()

        _dupMoveBrowseBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_browse_folder"), "action.choose-folder", Nothing, New Thickness(0, 2, 16, 2))
        _dupMoveBrowseBtn.IsEnabled = False
        AddHandler _dupMoveBrowseBtn.Click,
            Sub()
                Dim picked = ""
                If WpfUiHelpers.ChooseFolder(OwnerHandle(), L("shell_dlg_select_dest"), ShellSettings.DestinationRole, _dupMoveBox.Text, picked) Then
                    _dupMoveBox.Text = picked
                End If
            End Sub

        _dupListLabel = WpfControlKit.MakeLabel(L("ui_list"))
        _dupListLabel.VerticalAlignment = VerticalAlignment.Center
        _dupListLabel.Margin = New Thickness(0, 0, 6, 0)
        _dupListBox = WpfControlKit.MakeTextBox(L("ui_list"), 150)
        _dupListBox.Margin = New Thickness(0, 2, 16, 2)
        AddHandler _dupListBox.TextChanged, Sub() If Not _suspendEvents Then BuildCommandLine()

        _dupQuietCheck = WpfControlKit.MakeCheckBox("quiet")
        _dupQuietCheck.ToolTip = L("shell_dup_quiet")
        AddHandler _dupQuietCheck.Checked, Sub() If Not _suspendEvents Then BuildCommandLine()
        AddHandler _dupQuietCheck.Unchecked, Sub() If Not _suspendEvents Then BuildCommandLine()

        _cmpRuleLabel = WpfControlKit.MakeLabel(L("cmp_label"))
        _cmpRuleLabel.VerticalAlignment = VerticalAlignment.Center
        _cmpRuleLabel.Margin = New Thickness(0, 0, 6, 0)
        _cmpRuleCombo = WpfControlKit.MakeComboBox(L("cmp_label"), editable:=False)
        _cmpRuleCombo.MinWidth = 150
        _cmpRuleCombo.Margin = New Thickness(0, 2, 16, 2)
        For Each tok In CliRules.CmpRuleTokens
            _cmpRuleCombo.Items.Add(If(tok = "", L("shell_cmp_rule_none"), tok))
        Next
        _cmpRuleCombo.SelectedIndex = 0
        AddHandler _cmpRuleCombo.SelectionChanged, Sub() If Not _suspendEvents Then RuleChanged()

        For Each el As UIElement In New UIElement() {
            _dupRuleLabel, _dupRuleCombo, _dupActionLabel, _dupActionCombo, _dupMoveBox, _dupMoveBrowseBtn,
            _dupListLabel, _dupListBox, _dupQuietCheck, _cmpRuleLabel, _cmpRuleCombo
        }
            dupWrap.Children.Add(el)
        Next

        _ruleNotice = WpfControlKit.MakeLabel("", "TextMuted")
        _rulesRow.Children.Add(dupWrap)
        _rulesRow.Children.Add(_ruleNotice)
    End Sub

    Private Sub BuildCredentialRow()
        _credRow = New StackPanel() With {.Orientation = Orientation.Vertical, .Margin = New Thickness(0, 6, 0, 2), .Visibility = Visibility.Collapsed}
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
        _fdsecNoticeLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _fdsecNoticeLabel.Visibility = Visibility.Collapsed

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

    Private Sub BuildRunCard()
        _runCard = WpfControlKit.MakeCard(New Thickness(0))
        Dim stack As New StackPanel() With {.Orientation = Orientation.Vertical}

        stack.Children.Add(WpfControlKit.MakeStepHeader(L("shell_step4")))
        stack.Children.Add(WpfControlKit.MakeLabel(L("shell_lbl_command_editable")))

        _cmdLineBox = WpfControlKit.MakeMonoTextBox(L("shell_lbl_command_editable"))
        AutomationProperties.SetAutomationId(_cmdLineBox, "help:commandline")
        _cmdLineBox.Margin = New Thickness(0, 2, 0, 8)
        AddHandler _cmdLineBox.TextChanged, Sub() If Not _suspendEvents Then UpdateRunButtonState()
        stack.Children.Add(_cmdLineBox)

        _wipeRow = New StackPanel() With {.Orientation = Orientation.Vertical, .Margin = New Thickness(0, 0, 0, 8), .Visibility = Visibility.Collapsed}
        _wipeLabel = WpfControlKit.MakeLabel(L("shell_cmd_wipe_confirm"), "Danger", bold:=True)
        _wipeBox = WpfControlKit.MakeTextBox(L("shell_cmd_wipe_confirm"), 150)
        _wipeBox.HorizontalAlignment = HorizontalAlignment.Left
        _wipeBox.Margin = New Thickness(0, 2, 0, 4)
        AddHandler _wipeBox.TextChanged, Sub() If Not _suspendEvents Then UpdateRunButtonState()
        _wipeNotice = WpfControlKit.MakeLabel("", "Warning")
        _wipeNotice.Visibility = Visibility.Collapsed
        _wipeRow.Children.Add(_wipeLabel)
        _wipeRow.Children.Add(_wipeBox)
        _wipeRow.Children.Add(_wipeNotice)
        stack.Children.Add(_wipeRow)

        Dim btnFlow As New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 0, 8)}
        _runBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_run_cmd"), "action.run", "Accent")
        AutomationProperties.SetAutomationId(_runBtn, "help:run")
        AddHandler _runBtn.Click, AddressOf RunBtn_Click
        AddHandler _runBtn.IsEnabledChanged, Sub() WpfControlKit.ApplyButtonTone(_runBtn, If(_runBtn.IsEnabled, "Accent", Nothing))

        _stopBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_stop"), "action.cancel", Nothing)
        AutomationProperties.SetAutomationId(_stopBtn, "help:stop")
        _stopBtn.IsEnabled = False
        AddHandler _stopBtn.Click, Sub() _controller?.CommandRun.RequestStop()
        AddHandler _stopBtn.IsEnabledChanged, Sub() WpfControlKit.ApplyButtonTone(_stopBtn, If(_stopBtn.IsEnabled, "Danger", Nothing))

        _copyBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_copy_cmd"), "action.copy")
        AutomationProperties.SetAutomationId(_copyBtn, "help:copy")
        AddHandler _copyBtn.Click, Sub() WpfUiHelpers.CopyText(OwnerHandle(), CopyPayload())

        _shortcutBtn = WpfControlKit.MakeGlyphButton(L("shortcut_create"), "action.create-shortcut")
        AutomationProperties.SetAutomationId(_shortcutBtn, "help:shortcut")
        AddHandler _shortcutBtn.Click, Sub() ShortcutDialogSpec.ShowFor(OwnerHandle(), _cmdLineBox.Text, LineWipes(LineArgs()))

        _recentBtn = WpfControlKit.MakeGlyphButton(L("shell_mem_recent"), "content.history")
        _recentBtn.ToolTip = L("shell_mem_recent_tip")
        AddHandler _recentBtn.Click, AddressOf ShowRecentMenu_Click

        btnFlow.Children.Add(_runBtn)
        btnFlow.Children.Add(_stopBtn)
        btnFlow.Children.Add(_copyBtn)
        btnFlow.Children.Add(_shortcutBtn)
        btnFlow.Children.Add(_recentBtn)
        stack.Children.Add(btnFlow)

        Dim vRow As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 0, 6)}
        _verdictGlyph = New KitGlyph() With {.GlyphId = "status.ok", .Side = 18, .Margin = New Thickness(0, 0, 6, 0), .Visibility = Visibility.Collapsed}
        _verdictLabel = WpfControlKit.MakeLabel("", "TextPrimary", bold:=True)
        vRow.Children.Add(_verdictGlyph)
        vRow.Children.Add(_verdictLabel)
        stack.Children.Add(vRow)

        _progressBar = New ProgressBar() With {
            .Height = 14,
            .Minimum = 0,
            .Maximum = 100,
            .Margin = New Thickness(0, 0, 0, 8),
            .Visibility = Visibility.Collapsed
        }
        AutomationProperties.SetName(_progressBar, L("shell_state_running"))
        stack.Children.Add(_progressBar)

        _logView = New KitLogView(L("shell_btn_show_output")) With {
            .MaxLines = LogStreamHub.MaxBufferedLines,
            .Height = 240,
            .CopyCaption = L("shell_btn_copy_output"),
            .CopyAllCaption = L("shell_btn_copy_output")
        }
        AutomationProperties.SetName(_logView, L("shell_btn_show_output"))
        AutomationProperties.SetAutomationId(_logView, "help:output")
        stack.Children.Add(_logView)

        _runCard.Child = stack
    End Sub

    Private Sub PopulateControls()
        _suspendEvents = True
        _opCombo.Items.Clear()
        For Each op In Operations
            _opCombo.Items.Add(op)
        Next
        _opCombo.SelectedIndex = 0
        _suspendEvents = False
        ApplyOperationShape()
        RestoreRemembered()
    End Sub

    Private Sub ApplyPendingHandoff()
        If _controller Is Nothing Then Return
        If _controller.PendingCommandLine IsNot Nothing Then
            Dim line = _controller.PendingCommandLine
            Dim cred = _controller.PendingCommandCredential
            _controller.PendingCommandLine = Nothing
            _controller.PendingCommandCredential = Nothing
            SetCommand(line, cred)
        ElseIf Not String.IsNullOrEmpty(_controller.PendingCommandOp) Then
            Dim op = _controller.PendingCommandOp
            Dim target = _controller.PendingCommandTarget
            _controller.PendingCommandOp = Nothing
            _controller.PendingCommandTarget = Nothing
            If Not String.IsNullOrEmpty(target) Then
                ChooseOperationOnTarget(op, target)
            Else
                ChooseOperation(op)
            End If
        End If

        Dim snap = _controller.CommandRun.LogHub.SnapshotLines()
        If snap.Count > 0 Then
            _logView.Clear()
            _logView.AppendLines(snap)
        End If
        SyncCommandRunUi()
    End Sub

    Private Sub OnLoaded(sender As Object, e As RoutedEventArgs)
        If _controller IsNot Nothing Then
            _controller.CommandRun.IsPageVisible = True
            _controller.CommandRun.MarkResultSeen()
            SubscribeRunEvents()
            SyncCommandRunUi()
        End If
    End Sub

    Private Sub OnUnloaded(sender As Object, e As RoutedEventArgs)
        UnsubscribeRunEvents()
        RememberState()
        If _controller IsNot Nothing Then
            _controller.CommandRun.IsPageVisible = False
        End If
    End Sub

    Private Sub SubscribeRunEvents()
        If _controller Is Nothing OrElse _subscribedToRun Then Return
        _subscribedToRun = True
        AddHandler _controller.CommandRun.StateChanged, AddressOf SyncCommandRunUi
        AddHandler _controller.CommandRun.LogHub.BatchAppended, AddressOf OnLogBatchAppended
        AddHandler _controller.CommandRun.LogHub.Cleared, AddressOf OnLogCleared
    End Sub

    Private Sub UnsubscribeRunEvents()
        If _controller Is Nothing OrElse Not _subscribedToRun Then Return
        _subscribedToRun = False
        RemoveHandler _controller.CommandRun.StateChanged, AddressOf SyncCommandRunUi
        RemoveHandler _controller.CommandRun.LogHub.BatchAppended, AddressOf OnLogBatchAppended
        RemoveHandler _controller.CommandRun.LogHub.Cleared, AddressOf OnLogCleared
    End Sub

    Private Sub OnLogBatchAppended(lines As IReadOnlyList(Of String))
        If lines Is Nothing OrElse lines.Count = 0 Then Return
        _logView.AppendLines(lines)
    End Sub

    Private Sub OnLogCleared()
        _logView.Clear()
    End Sub

    Private Sub SyncCommandRunUi()
        If _controller Is Nothing Then Return
        Dim cr = _controller.CommandRun
        If cr.IsRunning Then
            _runBtn.IsEnabled = False
            If cr.EndNowOffered Then
                WpfControlKit.UpdateGlyphButtonText(_stopBtn, L("shell_btn_end_run_now"))
                _stopBtn.IsEnabled = True
                _verdictLabel.Text = L("shell_stop_not_honoured")
            ElseIf cr.VerdictState = "stopping" Then
                WpfControlKit.UpdateGlyphButtonText(_stopBtn, L("shell_btn_stop"))
                _stopBtn.IsEnabled = False
                _verdictLabel.Text = L("shell_stop_requested")
            Else
                WpfControlKit.UpdateGlyphButtonText(_stopBtn, If(cr.IsRevealing, L("shell_btn_remove_copy"), L("shell_btn_stop")))
                _stopBtn.IsEnabled = True
                _verdictLabel.Text = L("shell_state_running")
            End If
            _verdictLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key("Accent"))
            _verdictGlyph.Visibility = Visibility.Collapsed
            _progressBar.Visibility = Visibility.Visible
            If cr.CurrentProgress IsNot Nothing AndAlso cr.CurrentProgress.Percent() >= 0 Then
                _progressBar.IsIndeterminate = False
                _progressBar.Value = cr.CurrentProgress.Percent()
            Else
                _progressBar.IsIndeterminate = True
            End If
        Else
            _stopBtn.IsEnabled = False
            WpfControlKit.UpdateGlyphButtonText(_stopBtn, L("shell_btn_stop"))
            _progressBar.Visibility = Visibility.Collapsed
            If cr.LastResult IsNot Nothing Then
                ShowVerdict(cr.LastResult)
            End If
            UpdateRunButtonState()
        End If
    End Sub

    Private Function CurrentOp() As String
        If _opCombo.SelectedItem Is Nothing Then Return ""
        Return _opCombo.SelectedItem.ToString()
    End Function

    Public Function ChooseOperation(word As String) As Boolean
        Dim index = Array.IndexOf(Operations, word)
        If index < 0 Then Return False
        _opCombo.SelectedIndex = index
        Return True
    End Function

    Public Sub ChooseOperationOnTarget(word As String, target As String)
        ChooseOperation(word)
        _targetCombo.Text = If(target, "")
        BuildCommandLine()
    End Sub

    Private Sub BrowseOperations_Click(sender As Object, e As RoutedEventArgs)
        Dim res = OperationPickerDialogSpec.Show(OwnerHandle(), CurrentOp())
        If String.IsNullOrEmpty(res.Choice) Then Return
        If res.Result = OperationPickerDialogSpec.OperationPickerResult.Use Then
            ChooseOperation(res.Choice)
        ElseIf res.Result = OperationPickerDialogSpec.OperationPickerResult.Guide Then
            _session?.Navigate("rail_job_commands", res.Choice)
        End If
    End Sub

    Private Shared Function IsFdsecOp(op As String) As Boolean
        Return Array.IndexOf(New String() {"secure", "unsecure", "reveal", "fdsec info", "fdsec verify"}, op) >= 0
    End Function

    Private Shared Function IsBackupOp(op As String) As Boolean
        Return op = "backup" OrElse op = "backup sec" OrElse op = "restore"
    End Function

    Private Shared Function TakesCredential(op As String) As Boolean
        Return IsFdsecOp(op) OrElse op = "backup sec" OrElse op = "restore"
    End Function

    Private Shared Function TakesDrive(op As String) As Boolean
        Return Array.IndexOf(New String() {"info", "speed", "test", "fill", "clean", "cd",
                                           "probe", "recover", "wipe", "rehash"}, op) >= 0
    End Function

    Private Shared Function TakesFile(op As String) As Boolean
        Return Array.IndexOf(New String() {"info", "check", "from", "restore", "rehash",
                                           "copy", "fastcopy", "synccopy", "balanced",
                                           "maxcopy", "smartcopy", "safecopy"}, op) >= 0 OrElse
               IsFdsecOp(op)
    End Function

    Private Shared Function IsCopyOp(op As String) As Boolean
        Return Array.IndexOf(CliRules.CopyVerbs, op) >= 0
    End Function

    Private Shared Function TakesNoTarget(op As String) As Boolean
        Return Array.IndexOf(NoTargetOps, op) >= 0
    End Function

    Private Shared Function TakesDestination(op As String) As Boolean
        Return IsCopyOp(op) OrElse op = "compare" OrElse op = "secure" OrElse op = "unsecure" OrElse IsBackupOp(op)
    End Function

    Private Sub ApplyOperationShape()
        Dim op = CurrentOp()
        If op = "" Then Return

        _opHintLabel.Text = L("op_" & op.Replace(" ", "_"))

        If TakesDrive(op) Then
            If Not _drivesListed Then
                Try
                    Dim at = 0
                    For Each d In DriveInfo.GetDrives()
                        _targetCombo.Items.Insert(at, d.Name.Substring(0, 2))
                        at += 1
                    Next
                Catch ex As Exception
                    ShellLog.Write("list drives", ex)
                End Try
                _drivesListed = True
            End If
            If _targetCombo.Text.Trim() = "" AndAlso _targetCombo.Items.Count > 0 Then _targetCombo.SelectedIndex = 0
        Else
            _targetCombo.Items.Clear()
            _drivesListed = False
        End If

        Dim needsTarget = Not TakesNoTarget(op)
        _targetLabel.Visibility = If(needsTarget, Visibility.Visible, Visibility.Collapsed)
        _targetRow.Visibility = If(needsTarget, Visibility.Visible, Visibility.Collapsed)
        _browseFolderBtn.Visibility = If(needsTarget, Visibility.Visible, Visibility.Collapsed)
        _browseFileBtn.Visibility = If(needsTarget AndAlso TakesFile(op), Visibility.Visible, Visibility.Collapsed)

        If needsTarget Then
            For Each remembered In ShellSettings.RecentPaths(ShellSettings.TargetRole)
                If Not _targetCombo.Items.Contains(remembered) Then _targetCombo.Items.Add(remembered)
            Next
        End If
        Dim destination = TakesDestination(op)
        _browseDestBtn.Visibility = If(destination, Visibility.Visible, Visibility.Collapsed)

        Select Case op
            Case "compare" : _targetLabel.Text = L("ui_source")
            Case "wipe", "cd" : _targetLabel.Text = L("ui_folder")
            Case "info", "check", "rehash" : _targetLabel.Text = L("shell_lbl_target")
            Case "from" : _targetLabel.Text = L("ui_list")
            Case "restore" : _targetLabel.Text = L("shell_lbl_file")
            Case Else
                If IsCopyOp(op) Then
                    _targetLabel.Text = L("ui_source")
                ElseIf IsFdsecOp(op) Then
                    _targetLabel.Text = L("shell_lbl_file")
                Else
                    _targetLabel.Text = L("shell_lbl_target_drive_folder")
                End If
        End Select

        Select Case op
            Case "speed", "fill" : _paramLabel.Text = L("shell_lbl_params_size")
            Case "test" : _paramLabel.Text = L("shell_lbl_params_count")
            Case "compare" : _paramLabel.Text = L("ui_dest")
            Case Else
                If IsCopyOp(op) Then
                    _paramLabel.Text = L("ui_dest")
                ElseIf op = "secure" OrElse op = "unsecure" OrElse IsBackupOp(op) Then
                    _paramLabel.Text = L("shell_fdsec_dest")
                Else
                    _paramLabel.Text = L("shell_lbl_params")
                End If
        End Select

        AutomationProperties.SetName(_targetCombo, _targetLabel.Text)
        AutomationProperties.SetName(_paramBox, _paramLabel.Text)

        ApplyFlagShape(op)
        RuleChanged()
    End Sub

    Private Sub ApplyFlagShape(op As String)
        _suspendEvents = True
        If op = "fill" Then
            If Not _flagCheckDel.IsChecked.GetValueOrDefault() Then
                _flagCheckDel.IsChecked = True
                _delTickedByFill = True
            End If
        ElseIf _delTickedByFill Then
            _delTickedByFill = False
            _flagCheckDel.IsChecked = False
        End If

        SetVis(_flagCheckShort, Array.IndexOf(New String() {"info", "speed", "cd"}, op) >= 0)
        SetVis(_flagCheckDel, Array.IndexOf(New String() {"speed", "test", "fill", "secure", "unsecure", "restore"}, op) >= 0)
        SetVis(_flagCheckNoDel, op = "speed")
        SetVis(_flagCheckMax, op = "speed")
        SetVis(_flagCheckVerify, op = "fill")
        SetVis(_flagCheckYes, op = "probe" OrElse op = "recover")
        SetVis(_flagCheckFix, op = "probe")
        SetVis(_flagCheckFormat, op = "recover")
        SetVis(_flagCheckAllUsers, op = "fdsec register")
        SetVis(_flagCheckWipe, op = "secure")
        SetVis(_flagCheckRename, op = "secure")
        SetVis(_flagCheckHere, op = "unsecure")
        SetVis(_flagCheckRw, op = "reveal")
        SetVis(_flagCheckKeep, op = "reveal")
        SetVis(_flagCheckForce, (op = "wipe") OrElse (op = "secure") OrElse (op = "unsecure") OrElse (op = "cd") OrElse IsBackupOp(op))
        SetVis(_flagCheckNoHist, op <> "help")
        _flagsLabel.Visibility = If(AnyFlagVisible(), Visibility.Visible, Visibility.Collapsed)

        Dim fdsec = TakesCredential(op)
        _credRow.Visibility = If(fdsec, Visibility.Visible, Visibility.Collapsed)
        Dim wantsConfirm = (op = "secure" OrElse op = "backup sec")
        _credConfirmLabel.Visibility = If(wantsConfirm, Visibility.Visible, Visibility.Collapsed)
        _credConfirmPair.Host.Visibility = If(wantsConfirm, Visibility.Visible, Visibility.Collapsed)
        If Not fdsec Then
            _credPair.Text = ""
            _credConfirmPair.Text = ""
            _credShowCheck.IsChecked = False
            ToggleCredShow(False)
        End If

        Dim dup = (op = "cd")
        Dim cmp = (op = "compare")
        SetVis(_dupRuleLabel, dup)
        SetVis(_dupRuleCombo, dup)
        SetVis(_dupActionLabel, dup)
        SetVis(_dupActionCombo, dup)
        SetVis(_dupMoveBox, dup)
        SetVis(_dupMoveBrowseBtn, dup)
        SetVis(_dupListLabel, dup)
        SetVis(_dupListBox, dup)
        SetVis(_dupQuietCheck, dup)
        SetVis(_cmpRuleLabel, cmp)
        SetVis(_cmpRuleCombo, cmp)
        _ruleNotice.Visibility = If(dup OrElse cmp, Visibility.Visible, Visibility.Collapsed)
        _rulesRow.Visibility = If(dup OrElse cmp, Visibility.Visible, Visibility.Collapsed)
        _checkOptions.Visibility = If(op = "check", Visibility.Visible, Visibility.Collapsed)
        _suspendEvents = False

        UpdateFdsecNotice()
        UpdateRunButtonState()
    End Sub

    Private Shared Sub SetVis(el As UIElement, flag As Boolean)
        el.Visibility = If(flag, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Private Function AnyFlagVisible() As Boolean
        For Each child As UIElement In _flagsFlow.Children
            If child.Visibility = Visibility.Visible Then Return True
        Next
        Return False
    End Function

    Private Sub RuleChanged()
        Dim moving = (_dupActionCombo.SelectedIndex = 2)
        _dupMoveBox.IsEnabled = moving
        _dupMoveBrowseBtn.IsEnabled = moving

        Select Case CurrentOp()
            Case "cd" : _ruleNotice.Text = L(CliRules.DupRuleKeys(Math.Max(_dupRuleCombo.SelectedIndex, 0)))
            Case "compare" : _ruleNotice.Text = L(CliRules.CmpRuleKeys(Math.Max(_cmpRuleCombo.SelectedIndex, 0)))
            Case Else : _ruleNotice.Text = ""
        End Select

        BuildCommandLine()
    End Sub

    Private Sub CredentialChanged()
        If _suspendEvents Then Return
        UpdateFdsecNotice()
        UpdateRunButtonState()
    End Sub

    Private Sub UpdateFdsecNotice()
        Dim op = CredentialVerb(LineArgs())
        If op = "" Then op = CurrentOp()
        If Not TakesCredential(op) Then
            _fdsecNoticeLabel.Visibility = Visibility.Collapsed
            Return
        End If

        Dim pwd = _credPair.Text
        Dim role = "Warning"
        If pwd.Length = 0 Then
            _credNoticeLabel.Text = L("shell_cred_empty")
        ElseIf pwd.Length < 12 Then
            _credNoticeLabel.Text = L("shell_cred_short")
        ElseIf (op = "secure" OrElse op = "backup sec") AndAlso _credConfirmPair.Text <> pwd Then
            _credNoticeLabel.Text = L("shell_cred_mismatch")
        Else
            _credNoticeLabel.Text = L("shell_cred_ok")
            role = "TextMuted"
        End If
        _credNoticeLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(WpfControlKit.TextInk(role)))

        Dim unanswerable = (op = "secure") AndAlso Not IsBackupOp(CurrentOp()) AndAlso
                           (_flagCheckWipe.IsChecked.GetValueOrDefault() OrElse _flagCheckDel.IsChecked.GetValueOrDefault()) AndAlso
                           Not _flagCheckForce.IsChecked.GetValueOrDefault()
        If unanswerable Then
            _fdsecNoticeLabel.Text = L("shell_cmd_fdsec_needs_y")
            _fdsecNoticeLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key("WarningInk"))
            _fdsecNoticeLabel.Visibility = Visibility.Visible
        Else
            _fdsecNoticeLabel.Text = L("shell_cred_out_of_sight")
            _fdsecNoticeLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key("TextMuted"))
            _fdsecNoticeLabel.Visibility = Visibility.Visible
        End If
    End Sub

    Private Sub BuildCommandLine()
        Dim target = _targetCombo.Text.Trim()
        Dim op = CurrentOp()
        Dim param = _paramBox.Text.Trim()

        If IsFdsecOp(op) Then
            _cmdLineBox.Text = "filedo.exe " & ArgQuoting.JoinArgs(FdsecArgs(op, target, param))
            Return
        End If
        If IsBackupOp(op) Then
            _cmdLineBox.Text = "filedo.exe " & ArgQuoting.JoinArgs(BackupArgs(op, target, param))
            Return
        End If

        Dim args As New List(Of String)()
        If TakesNoTarget(op) Then
            args.AddRange(op.Split(" "c))
        ElseIf Array.IndexOf(TargetFirstOps, op) >= 0 Then
            If Not String.IsNullOrEmpty(target) Then args.Add(target)
            If Not String.IsNullOrEmpty(op) Then args.Add(op)
        Else
            If Not String.IsNullOrEmpty(op) Then args.Add(op)
            If Not String.IsNullOrEmpty(target) Then args.Add(target)
        End If

        If Not (op = "fill" AndAlso _flagCheckVerify.IsChecked.GetValueOrDefault()) Then
            If Not String.IsNullOrEmpty(param) Then args.Add(param)
        End If

        If _flagCheckVerify.Visibility = Visibility.Visible AndAlso _flagCheckVerify.IsChecked.GetValueOrDefault() Then args.Add("verify")
        If _flagCheckMax.Visibility = Visibility.Visible AndAlso _flagCheckMax.IsChecked.GetValueOrDefault() Then args.Add("max")
        If _flagCheckDel.Visibility = Visibility.Visible AndAlso _flagCheckDel.IsChecked.GetValueOrDefault() AndAlso
           Not (op = "fill" AndAlso _flagCheckVerify.IsChecked.GetValueOrDefault()) Then args.Add("del")
        If _flagCheckNoDel.Visibility = Visibility.Visible AndAlso _flagCheckNoDel.IsChecked.GetValueOrDefault() Then args.Add("nodel")
        If _flagCheckShort.Visibility = Visibility.Visible AndAlso _flagCheckShort.IsChecked.GetValueOrDefault() Then args.Add("short")
        If _flagCheckYes.Visibility = Visibility.Visible AndAlso _flagCheckYes.IsChecked.GetValueOrDefault() Then args.Add("yes")
        If _flagCheckFix.Visibility = Visibility.Visible AndAlso _flagCheckFix.IsChecked.GetValueOrDefault() Then args.Add("fix")
        If _flagCheckFormat.Visibility = Visibility.Visible AndAlso _flagCheckFormat.IsChecked.GetValueOrDefault() Then args.Add("format")
        If _flagCheckAllUsers.Visibility = Visibility.Visible AndAlso _flagCheckAllUsers.IsChecked.GetValueOrDefault() Then args.Add("-all-users")
        If _flagCheckForce.Visibility = Visibility.Visible AndAlso _flagCheckForce.IsChecked.GetValueOrDefault() Then args.Add("-y")

        Select Case op
            Case "cd" : args.AddRange(DuplicateArgs())
            Case "compare"
                Dim rule = CliRules.CmpRuleTokens(Math.Max(_cmpRuleCombo.SelectedIndex, 0))
                If rule <> "" Then args.AddRange(rule.Split(" "c))
            Case "check" : args.AddRange(_checkOptions.ToArgs())
        End Select

        If _flagCheckNoHist.Visibility = Visibility.Visible AndAlso _flagCheckNoHist.IsChecked.GetValueOrDefault() Then args.Add("nohist")
        _cmdLineBox.Text = "filedo.exe " & ArgQuoting.JoinArgs(args)
    End Sub

    Private Function FdsecArgs(op As String, target As String, param As String) As List(Of String)
        Dim args As New List(Of String)()
        If op.StartsWith("fdsec ", StringComparison.Ordinal) Then
            args.AddRange(op.Split(" "c))
            If Not String.IsNullOrEmpty(target) Then args.Add(target)
        Else
            If Not String.IsNullOrEmpty(target) Then args.Add(target)
            args.Add(op)
        End If

        If _flagCheckDel.Visibility = Visibility.Visible AndAlso _flagCheckDel.IsChecked.GetValueOrDefault() Then args.Add("del")
        If _flagCheckWipe.Visibility = Visibility.Visible AndAlso _flagCheckWipe.IsChecked.GetValueOrDefault() Then args.Add("wipe")
        If _flagCheckRename.Visibility = Visibility.Visible AndAlso _flagCheckRename.IsChecked.GetValueOrDefault() Then args.Add("rename")
        If _flagCheckHere.Visibility = Visibility.Visible AndAlso _flagCheckHere.IsChecked.GetValueOrDefault() Then args.Add("here")
        If _flagCheckRw.Visibility = Visibility.Visible AndAlso _flagCheckRw.IsChecked.GetValueOrDefault() Then args.Add("-rw")
        If _flagCheckKeep.Visibility = Visibility.Visible AndAlso _flagCheckKeep.IsChecked.GetValueOrDefault() Then args.Add("-keep")

        If (op = "secure" OrElse op = "unsecure") AndAlso param <> "" AndAlso Not _flagCheckRename.IsChecked.GetValueOrDefault() Then
            args.Add("to")
            args.Add(param)
        End If
        If _flagCheckForce.Visibility = Visibility.Visible AndAlso _flagCheckForce.IsChecked.GetValueOrDefault() Then args.Add("-y")
        args.Add("pe:" & DiskCommands.CredentialEnvName)
        If _flagCheckNoHist.IsChecked.GetValueOrDefault() Then args.Add("nohist")
        Return args
    End Function

    Private Function BackupArgs(op As String, target As String, param As String) As List(Of String)
        Dim args As New List(Of String) From {If(op = "restore", "restore", "backup")}
        If target <> "" Then args.Add(target)
        If param <> "" Then
            args.Add("to")
            args.Add(param)
        End If
        If op = "backup sec" Then args.Add("sec")
        If _flagCheckDel.Visibility = Visibility.Visible AndAlso _flagCheckDel.IsChecked.GetValueOrDefault() Then args.Add("del")
        If _flagCheckForce.Visibility = Visibility.Visible AndAlso _flagCheckForce.IsChecked.GetValueOrDefault() Then args.Add("y")
        Dim sealedArchive = op = "restore" AndAlso target.EndsWith(".fd-sec", StringComparison.OrdinalIgnoreCase)
        If op = "backup sec" OrElse sealedArchive Then args.Add("pe:" & DiskCommands.CredentialEnvName)
        If _flagCheckNoHist.IsChecked.GetValueOrDefault() Then args.Add("nohist")
        Return args
    End Function

    Private Function DuplicateArgs() As List(Of String)
        Dim args As New List(Of String)()
        Dim rule = CliRules.DupRuleTokens(Math.Max(_dupRuleCombo.SelectedIndex, 0))
        If rule <> "" Then args.Add(rule)

        Select Case _dupActionCombo.SelectedIndex
            Case 1 : args.Add("del")
            Case 2
                Dim dir = _dupMoveBox.Text.Trim()
                If dir <> "" Then
                    args.Add("move")
                    args.Add(dir)
                End If
        End Select

        Dim listPath = _dupListBox.Text.Trim()
        If listPath <> "" Then
            args.Add("list")
            args.Add(listPath)
        End If
        If _dupQuietCheck.IsChecked.GetValueOrDefault() Then args.Add("quiet")
        Return args
    End Function

    Private Sub UpdateRunButtonState()
        If _runBtn Is Nothing OrElse (_controller IsNot Nothing AndAlso _controller.CommandRun.IsRunning) Then Return

        Dim line = _cmdLineBox.Text.Trim()
        If line <> _confirmationLine Then
            _confirmationLine = line
            _wipeBox.Text = ""
        End If
        Dim args = LineArgs()

        Dim credVerb = CredentialVerb(args)
        Dim namesVariable = NamesCredentialVariable(args)
        _credRow.Visibility = If(credVerb <> "" OrElse namesVariable, Visibility.Visible, Visibility.Collapsed)
        Dim showConfirm = (credVerb = "secure" OrElse IsBackupSecLine(args))
        _credConfirmLabel.Visibility = If(showConfirm, Visibility.Visible, Visibility.Collapsed)
        _credConfirmPair.Host.Visibility = If(showConfirm, Visibility.Visible, Visibility.Collapsed)

        Dim mismatched = showConfirm AndAlso (_credConfirmPair.Text <> _credPair.Text)
        If mismatched Then
            _runBtn.IsEnabled = False
            _runBtn.ToolTip = L("shell_cred_mismatch")
            Return
        End If

        If namesVariable AndAlso (credVerb = "secure" OrElse credVerb = "unsecure") AndAlso _credPair.Text = "" Then
            _runBtn.IsEnabled = False
            _runBtn.ToolTip = L("shell_cmd_cred_needed")
            _wipeRow.Visibility = Visibility.Collapsed
            Return
        End If

        Dim word = ConfirmationWord(args)
        Dim wipes = (word <> "")
        _wipeRow.Visibility = If(wipes, Visibility.Visible, Visibility.Collapsed)
        _wipeNotice.Visibility = Visibility.Collapsed
        If Not wipes Then
            _wipeBox.Text = ""
            _runBtn.IsEnabled = True
            _runBtn.ToolTip = ""
            Return
        End If

        Dim confirmKey As String
        Select Case word
            Case WpfDiskOptionsPanel.FormatWord : confirmKey = "vd_confirm_format"
            Case WpfDiskOptionsPanel.DestroyWord : confirmKey = "vd_confirm_destroy"
            Case "DISCARD" : confirmKey = "vd_confirm_nosave"
            Case "DELETE" : confirmKey = "shell_dup_delete_confirm"
            Case "MOVE" : confirmKey = "shell_dup_move_confirm"
            Case "RECOVER" : confirmKey = "shell_cmd_recover_confirm"
            Case "FIX" : confirmKey = "shell_cmd_probe_fix_confirm"
            Case "PROBE" : confirmKey = "shell_cmd_probe_write_confirm"
            Case "CLEAN" : confirmKey = "shell_cmd_clean_confirm"
            Case Else : confirmKey = "shell_cmd_wipe_confirm"
        End Select
        _wipeLabel.Text = L(confirmKey)
        AutomationProperties.SetName(_wipeBox, _wipeLabel.Text)

        Dim danger = If(word = "WIPE", WipeDanger(args), "")
        If danger <> "" Then
            _wipeNotice.Text = Localization.Format(L("shell_wipe_needs_console"), L(danger))
            _wipeNotice.Visibility = Visibility.Visible
            _runBtn.IsEnabled = False
            _runBtn.ToolTip = _wipeNotice.Text
            Return
        End If

        If word = "WIPE" AndAlso Not args.Any(Function(a) a = "-y" OrElse a = "--force" OrElse a = "--yes") Then
            _wipeNotice.Text = L("shell_cmd_wipe_needs_y")
            _wipeNotice.Visibility = Visibility.Visible
        End If

        _runBtn.IsEnabled = (_wipeBox.Text.Trim() = word)
        _runBtn.ToolTip = If(_runBtn.IsEnabled, "", _wipeLabel.Text)
    End Sub

    Private Shared Function IsBackupSecLine(args As List(Of String)) As Boolean
        Return args.Any(Function(a) String.Equals(a, "backup", StringComparison.OrdinalIgnoreCase)) AndAlso
               args.Any(Function(a) String.Equals(a, "sec", StringComparison.OrdinalIgnoreCase))
    End Function

    Public Function CopyPayload() As String
        Dim args = LineArgs()
        If args.Count = 0 Then Return _cmdLineBox.Text
        Return "filedo.exe " & ArgQuoting.JoinArgsForCmd(args)
    End Function

    Private Function LineArgs() As List(Of String)
        Dim cmd = If(_cmdLineBox Is Nothing, "", _cmdLineBox.Text.Trim())
        If cmd.StartsWith("filedo.exe ", StringComparison.OrdinalIgnoreCase) Then
            cmd = cmd.Substring("filedo.exe ".Length).Trim()
        ElseIf cmd.Equals("filedo.exe", StringComparison.OrdinalIgnoreCase) Then
            cmd = ""
        End If
        Try
            Return New List(Of String)(ArgQuoting.SplitArgs(cmd))
        Catch ex As Exception
            ShellLog.Write("read the command line", ex)
            Return New List(Of String)()
        End Try
    End Function

    Private Shared Function WipeDanger(args As List(Of String)) As String
        For i = 0 To args.Count - 1
            If Array.IndexOf(CliRunner.FdsecFamilyTokens, args(i).ToLowerInvariant()) >= 0 Then Return ""
            If i > 0 AndAlso DiskCommands.IsOneOfWords(args(i), DiskCommands.VdDestroyWords) AndAlso
               (DiskCommands.IsFddPath(args(i - 1)) OrElse DiskCommands.IsOneOfWords(args(i - 1), DiskCommands.VdNamespaceWords)) Then Return ""
        Next
        For i = 1 To args.Count - 1
            If WipeSafety.IsWipeAlias(args(i)) Then
                Return WipeSafety.DangerKey(TargetPath.AsChildSeesIt(args(i - 1)))
            End If
        Next
        Return ""
    End Function

    Private Shared Function LineWipes(args As List(Of String)) As Boolean
        Return ConfirmationWord(args) = "WIPE"
    End Function

    Private Shared Function Stronger(a As String, b As String) As String
        Return If(Array.IndexOf(WordRank, b) > Array.IndexOf(WordRank, a), b, a)
    End Function

    Public Shared Function ConfirmationWord(args As List(Of String)) As String
        Return ConfirmationWord(args, New HashSet(Of String)(StringComparer.OrdinalIgnoreCase), 0)
    End Function

    Private Shared Function ConfirmationWord(args As List(Of String), seen As HashSet(Of String), depth As Integer) As String
        Dim word = ""
        Dim after = Function(i As Integer, words As String()) args.Skip(i + 1).Any(Function(a) DiskCommands.IsOneOfWords(a, words))
        Dim vdDestroyAt = -1
        For i = 0 To args.Count - 1
            Dim t = args(i)
            Dim vdSlot = i > 0 AndAlso (DiskCommands.IsFddPath(args(i - 1)) OrElse
                                        DiskCommands.IsOneOfWords(args(i - 1), DiskCommands.VdNamespaceWords))
            Select Case t.ToLowerInvariant()
                Case "from", "batch", "script"
                    If i + 1 >= args.Count Then Return "WIPE"
                    word = Stronger(word, BatchListConfirmationWord(args(i + 1), seen, depth + 1))
                Case "recover", "repair"
                    If i > 0 AndAlso Not args.Take(i).Any(Function(a) String.Equals(a, "probe", StringComparison.OrdinalIgnoreCase)) Then
                        word = Stronger(word, "RECOVER")
                    End If
                Case "probe"
                    If i > 0 Then
                        If after(i, {"fix", "repair"}) Then word = Stronger(word, "FIX")
                        If after(i, ProbeYesWords) Then word = Stronger(word, "PROBE")
                    End If
                Case "cd", "check-duplicates", "duplicate", "compare", "cmp"
                    If after(i, {"del", "delete"}) Then word = Stronger(word, "DELETE")
                    If after(i, {"move"}) Then word = Stronger(word, "MOVE")
                Case "clean", "cln"
                    If i > 0 AndAlso after(i, CleanYesWords) Then word = Stronger(word, "CLEAN")
                Case "c"
                    If i = 1 AndAlso after(i, CleanYesWords) Then word = Stronger(word, "CLEAN")
            End Select
            If DiskCommands.IsOneOfWords(t, DiskCommands.VdFormatWords) AndAlso
               (vdSlot OrElse args.Take(i).Any(Function(a) String.Equals(a, "probe", StringComparison.OrdinalIgnoreCase))) Then
                word = Stronger(word, WpfDiskOptionsPanel.FormatWord)
            End If
            If DiskCommands.IsOneOfWords(t, DiskCommands.VdDestroyWords) AndAlso vdSlot Then
                word = Stronger(word, WpfDiskOptionsPanel.DestroyWord)
                If vdDestroyAt < 0 Then vdDestroyAt = i
            End If
            If DiskCommands.IsOneOfWords(t, DiskCommands.VdUnmountWords) AndAlso i > 0 AndAlso after(i, {"nosave"}) Then
                word = Stronger(word, "DISCARD")
            End If
            If WipeSafety.IsWipeAlias(t) AndAlso Not (vdDestroyAt >= 0 AndAlso i > vdDestroyAt) Then
                word = Stronger(word, "WIPE")
            End If
        Next
        Return word
    End Function

    Private Shared Function BatchListConfirmationWord(listPath As String, seen As HashSet(Of String), depth As Integer) As String
        Try
            If depth >= 16 Then Return "WIPE"
            Dim full = TargetPath.AsChildSeesIt(listPath)
            If Not seen.Add(full) Then Return "WIPE"
            Dim info As New FileInfo(full)
            If Not info.Exists OrElse info.Length > 4 * 1024 * 1024 Then Return "WIPE"
            Dim strongest = ""
            For Each raw In File.ReadAllLines(full)
                Dim line = raw.Trim()
                If line = "" OrElse line.StartsWith("#") Then Continue For
                Dim fields = ArgQuoting.SplitArgs(line).ToList()
                If fields.Count > 0 AndAlso fields(0).EndsWith("filedo.exe", StringComparison.OrdinalIgnoreCase) Then fields.RemoveAt(0)
                strongest = Stronger(strongest, ConfirmationWord(fields, seen, depth))
                If strongest = "WIPE" Then Exit For
            Next
            seen.Remove(full)
            Return strongest
        Catch
            Return "WIPE"
        End Try
    End Function

    Private Shared Function CredentialVerb(args As List(Of String)) As String
        For i = 0 To args.Count - 1
            Select Case args(i).ToLowerInvariant()
                Case "secure", "sec" : Return "secure"
                Case "unsecure", "uns", "unsec" : Return "unsecure"
                Case "reveal", "rev" : Return "reveal"
                Case "restore", "-restore"
                    If args.Any(Function(a) a.EndsWith(".fd-sec", StringComparison.OrdinalIgnoreCase)) Then Return "unsecure"
                    Return ""
                Case "fdsec", "fds"
                    If i + 1 < args.Count Then
                        Select Case args(i + 1).ToLowerInvariant()
                            Case "info" : Return "fdsec info"
                            Case "verify" : Return "fdsec verify"
                        End Select
                    End If
                    Return ""
            End Select
        Next
        Return ""
    End Function

    Private Shared Function NamesCredentialVariable(args As List(Of String)) As Boolean
        For Each a In args
            If String.Equals(a, "pe:" & DiskCommands.CredentialEnvName, StringComparison.OrdinalIgnoreCase) Then Return True
        Next
        Return False
    End Function

    Private Sub RestoreRemembered()
        Dim op = ShellSettings.CommandPageState("Op")
        Dim index = If(op = "", -1, Array.IndexOf(Operations, op))
        If index >= 0 Then _opCombo.SelectedIndex = index
        Dim target = ShellSettings.CommandPageState("Target")
        If target <> "" AndAlso Not TakesNoTarget(CurrentOp()) Then _targetCombo.Text = target
        Dim destination = ShellSettings.CommandPageState("Dest")
        If destination <> "" AndAlso TakesDestination(CurrentOp()) Then _paramBox.Text = destination
    End Sub

    Public Sub RememberState()
        Dim op = CurrentOp()
        If op = "" Then Return
        ShellSettings.SetCommandPageState("Op", op)
        Dim keepPaths = ShellSettings.HistoryEnabled()
        ShellSettings.SetCommandPageState("Target", If(keepPaths AndAlso Not TakesNoTarget(op), _targetCombo.Text.Trim(), ""))
        ShellSettings.SetCommandPageState("Dest", If(keepPaths AndAlso TakesDestination(op), _paramBox.Text.Trim(), ""))
    End Sub

    Private Sub RememberRun(shownLine As String, args As IList(Of String))
        RememberState()
        If Not ShellSettings.MayRemember(args) Then Return
        ShellSettings.RememberCommand(shownLine)
        Dim op = CurrentOp()
        Dim target = _targetCombo.Text.Trim()
        If target <> "" AndAlso Not TakesNoTarget(op) Then ShellSettings.RememberPath(ShellSettings.TargetRole, target)
        Dim destination = _paramBox.Text.Trim()
        If destination <> "" AndAlso TakesDestination(op) Then ShellSettings.RememberPath(ShellSettings.DestinationRole, destination)
    End Sub

    Private Sub ShowRecentMenu_Click(sender As Object, e As RoutedEventArgs)
        Dim menu As New ContextMenu()
        Dim recent = ShellSettings.RecentCommands()
        If recent.Count = 0 Then
            menu.Items.Add(New MenuItem() With {.Header = L("shell_mem_none"), .IsEnabled = False})
        Else
            For Each recalled In recent
                Dim line = recalled
                Dim header = If(line.Length > 100, line.Substring(0, 97) & "..", line)
                Dim item As New MenuItem() With {.Header = header, .ToolTip = line}
                AddHandler item.Click, Sub() SetCommand(line)
                menu.Items.Add(item)
            Next
        End If
        menu.Items.Add(New Separator())
        Dim forgetItem As New MenuItem() With {.Header = L("shell_mem_forget")}
        AddHandler forgetItem.Click,
            Sub()
                ShellSettings.ForgetRemembered()
                Dim typed = _targetCombo.Text
                _targetCombo.Items.Clear()
                _drivesListed = False
                ApplyOperationShape()
                _targetCombo.Text = typed
            End Sub
        menu.Items.Add(forgetItem)
        menu.PlacementTarget = _recentBtn
        menu.IsOpen = True
    End Sub

    Public Sub SetCommand(cmd As String, Optional credential As String = "")
        _wipeBox.Text = ""
        _credShowCheck.IsChecked = False
        ToggleCredShow(False)
        _credPair.Text = If(credential, "")
        _credConfirmPair.Text = If(credential, "")
        _cmdLineBox.Text = If(cmd, "")
        UpdateFdsecNotice()
        UpdateRunButtonState()
    End Sub

    Private Async Sub RunBtn_Click(sender As Object, e As RoutedEventArgs)
        If _controller Is Nothing OrElse _controller.CommandRun.IsRunning Then Return
        UpdateRunButtonState()
        If Not _runBtn.IsEnabled Then Return

        Dim shownLine = _cmdLineBox.Text.Trim()
        Dim cmd = shownLine
        If cmd.StartsWith("filedo.exe ", StringComparison.OrdinalIgnoreCase) Then
            cmd = cmd.Substring("filedo.exe ".Length).Trim()
        End If
        Dim args = ArgQuoting.SplitArgs(cmd).ToList()
        RememberRun(shownLine, args)

        Dim revealing = (CurrentOp() = "reveal") AndAlso Not _flagCheckRw.IsChecked.GetValueOrDefault()
        Dim env As Dictionary(Of String, String) = Nothing
        If cmd.IndexOf("pe:" & DiskCommands.CredentialEnvName, StringComparison.OrdinalIgnoreCase) >= 0 AndAlso
           Not String.IsNullOrEmpty(_credPair.Text) Then
            env = New Dictionary(Of String, String) From {{DiskCommands.CredentialEnvName, _credPair.Text}}
        End If

        Await _controller.CommandRun.StartRunAsync(args, revealing, env)
        _wipeBox.Text = ""
        UpdateRunButtonState()
    End Sub

    Private Sub ShowVerdict(res As CliRunResult)
        If res Is Nothing Then Return
        Dim word = L("shell_verdict_" & res.Verdict.ToLowerInvariant().Replace(" ", "_"))
        Dim line = word & " - " &
                   Localization.Format(L("shell_result_summary_fmt"), WpfUiHelpers.FormatDuration(res.Duration), res.ExitCode)
        If Not String.IsNullOrEmpty(res.Reason) Then line &= Environment.NewLine & L(res.Reason)
        Dim why = RunExplanation.SentenceFor(res)
        If why <> "" Then line &= Environment.NewLine & why

        Dim glyphId = "status.unknown"
        Dim role = "TextMuted"
        Select Case res.Verdict.ToLowerInvariant()
            Case "passed", "done" : glyphId = "status.ok" : role = "Success"
            Case "failed" : glyphId = "status.error" : role = "Danger"
            Case "stopped" : glyphId = "status.warning" : role = "Warning"
        End Select

        _verdictGlyph.GlyphId = glyphId
        _verdictGlyph.SetResourceReference(KitGlyph.InkProperty, ThemeResources.Key(role))
        _verdictGlyph.Visibility = Visibility.Visible
        _verdictLabel.Text = line
        _verdictLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(WpfControlKit.TextInk(role)))
    End Sub

    Private Function OwnerHandle() As IntPtr
        Return If(_session IsNot Nothing, _session.OwnerHandle, IntPtr.Zero)
    End Function

    ' ---- Test seams for Phase3Harness ----

    Friend Function SelectOperation(index As Integer) As String
        _opCombo.SelectedIndex = index
        Return CurrentOp()
    End Function

    Friend Sub SetTargetForTest(value As String)
        _targetCombo.Text = If(value, "")
        BuildCommandLine()
    End Sub

    Friend Sub SetParameterForTest(value As String)
        _paramBox.Text = If(value, "")
        BuildCommandLine()
    End Sub

    Friend Sub SetCredentialPairForTest(first As String, second As String)
        _credPair.Text = If(first, "")
        _credConfirmPair.Text = If(second, "")
        CredentialChanged()
    End Sub

    Friend Sub SetLineForTest(line As String)
        _cmdLineBox.Text = If(line, "")
        UpdateRunButtonState()
    End Sub

    Friend Function RunEnabledForTest(line As String, typed As String) As Boolean
        _cmdLineBox.Text = If(line, "")
        _wipeBox.Text = If(typed, "")
        UpdateRunButtonState()
        Return _runBtn.IsEnabled
    End Function

    Friend Function ConfirmationWordForTest() As String
        Return ConfirmationWord(LineArgs())
    End Function

    Friend Function CurrentCommandLine() As String
        Return _cmdLineBox.Text
    End Function

    Friend Function CurrentHint() As String
        Return _opHintLabel.Text
    End Function

    Friend ReadOnly Property LogViewForTest As KitLogView
        Get
            Return _logView
        End Get
    End Property

    Friend ReadOnly Property VerdictTextForTest As String
        Get
            Return _verdictLabel.Text
        End Get
    End Property

    Friend Sub ShowVerdictForTest(res As CliRunResult)
        ShowVerdict(res)
    End Sub

End Class
