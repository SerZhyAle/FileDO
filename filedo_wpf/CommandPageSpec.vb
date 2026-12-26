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

    ' The words whose lines this page writes by hand (secrets, backups, duplicates, compare, check and
    ' the rest of the original builder). Every other command the command database marks for the
    ' Command page is built from its catalog record (FILEDO-0343): targets, options, ranges, tooltips.
    Private Shared ReadOnly BespokeOps As String() = {
        "info", "list", "sizes", "hash", "text-info", "speed", "test", "fill", "clean", "probe", "recover",
        "cd", "compare", "check", "delete", "undo",
        "copy", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy", "move", "rehash",
        "wipe", "secure", "unsecure", "reveal", "fdsec info", "fdsec verify",
        "backup", "backup sec", "restore", "backup verify",
        "replace-text", "wait", "query", "from", "hist", "fdsec register", "fdsec unregister", "help"
    }

    ' The operation list: the database's Command page commands in its group order (the Disks group is
    ' the Disk Manager's), then the page's own words the database has no row for ("help").
    Public Shared ReadOnly Operations As String() = BuildOperations()

    Private Shared ReadOnly TargetFirstOps As String() = {
        "info", "speed", "test", "fill", "clean", "probe", "recover", "cd", "wipe",
        "secure", "unsecure", "reveal"
    }

    ' Shared modifiers the fixed check boxes already carry; the rest of a command's shared options
    ' become generated fields.
    Private Shared ReadOnly FixedSharedOptions As String() = {
        "json", "nohist", "quiet", "turbo", "background", "verified", "resume", "yes", "credential"
    }

    Private Shared Function BuildOperations() As String()
        Dim words As New List(Of String)()
        For Each group In CommandCatalog.GroupOrder
            If group = "disks" Then Continue For
            For Each c In CommandCatalog.Commands
                If c.Group <> group OrElse c.Audience <> "user" OrElse Not c.ShowInCommandPage Then Continue For
                Dim w = BespokeWordFor(c)
                If Not words.Contains(w) Then words.Add(w)
                If c.Name = "backup" AndAlso Not words.Contains("backup sec") Then words.Add("backup sec")
            Next
        Next
        For Each w In BespokeOps
            If Not words.Contains(w) Then words.Add(w)
        Next
        Return words.ToArray()
    End Function

    ' The page's own word for a catalog command: "cd" for check-duplicates, "query" for the query family.
    Private Shared Function BespokeWordFor(c As CatalogCommand) As String
        If Array.IndexOf(BespokeOps, c.Name) >= 0 Then Return c.Name
        If c.Family = "query" Then Return "query"
        For Each a In c.Aliases
            If Array.IndexOf(BespokeOps, a) >= 0 Then Return a
        Next
        Return c.Name
    End Function

    ' The operation word this page lists for a catalog name or alias, "" when the page does not build it.
    Public Shared Function GuiWordFor(name As String) As String
        If String.IsNullOrEmpty(name) Then Return ""
        If Array.IndexOf(Operations, name) >= 0 Then Return name
        Dim c = CommandCatalog.Resolve(name)
        If c Is Nothing Then Return ""
        Dim w = BespokeWordFor(c)
        Return If(Array.IndexOf(Operations, w) >= 0, w, "")
    End Function

    ' True for an operation this page builds from its catalog record rather than by hand.
    Private Shared Function IsCatalogBuilt(op As String) As Boolean
        Return op <> "" AndAlso Array.IndexOf(BespokeOps, op) < 0 AndAlso CommandCatalog.Resolve(op) IsNot Nothing
    End Function

    Private Shared ReadOnly WordRank As String() = {
        "", "CLEAN", "MOVE", "DELETE", "DISCARD", "PROBE", "FIX", "RECOVER",
        WpfDiskOptionsPanel.FormatWord, WpfDiskOptionsPanel.DestroyWord, "WIPE"
    }

    Private Shared ReadOnly ProbeYesWords As String() = {"yes", "y", "allright", "force"}
    Private Shared ReadOnly CleanYesWords As String() = {"--yes", "-y", "yes", "y", "--force", "/y"}
    Private Shared ReadOnly WrapLogItemTemplate As DataTemplate = BuildWrapLogItemTemplate()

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
    Private _flagCheckResume As CheckBox
    Private _flagCheckTurbo As CheckBox
    Private _flagCheckBackground As CheckBox
    Private _flagCheckVerified As CheckBox

    ' The generated fields of a catalog-built operation: one per option of its catalog record.
    Private NotInheritable Class OptionField
        Public Param As CatalogParam
        Public Box As FrameworkElement
        Public Hint As TextBlock

        Public Function Value() As String
            Dim cb = TryCast(Box, CheckBox)
            If cb IsNot Nothing Then Return If(cb.IsChecked.GetValueOrDefault(), "true", "")
            Dim combo = TryCast(Box, ComboBox)
            If combo IsNot Nothing Then
                If combo.IsEditable Then Return combo.Text.Trim()
                Return If(combo.SelectedIndex > 0, CStr(combo.SelectedItem), "")
            End If
            Dim tb = TryCast(Box, TextBox)
            If tb IsNot Nothing Then Return tb.Text.Trim()
            Return ""
        End Function
    End Class

    Private _catalogFlow As WrapPanel
    Private ReadOnly _optionFields As New List(Of OptionField)()
    Private _builtLine As String = ""
    Private _optionProblem As String = ""
    Private _optionNotice As TextBlock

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
    Private _cmdTargetLabel As TextBlock
    Private _cmdMetaRow As WrapPanel
    Private _cmdPercentLabel As TextBlock
    Private _cmdThroughputLabel As TextBlock
    Private _cmdTimeLabel As TextBlock
    Private _outputWrapCheck As CheckBox
    Private _logView As KitLogView

    Private _suspendEvents As Boolean = False
    Private _initializing As Boolean = False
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

        _initializing = True
        Try
            BuildLayout()
            PopulateControls()
            ApplyPendingHandoff()
        Finally
            _initializing = False
        End Try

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
        _flagCheckShort = NewFlag("cmd_flag_short", "short", "fl_short")
        _flagCheckDel = NewFlag("cmd_flag_del", "del", "fl_del")
        AddHandler _flagCheckDel.Click, Sub() _delTickedByFill = False
        _flagCheckNoDel = NewFlag("cmd_flag_nodel", "nodel", "fl_nodel")
        _flagCheckMax = NewFlag("cmd_flag_max", "max", "fl_max")
        _flagCheckVerify = NewFlag("cmd_flag_verify", "verify", "fl_verify")
        _flagCheckYes = NewFlag("cmd_flag_yes", "yes", "fl_yes")
        _flagCheckYes.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("Danger"))
        _flagCheckFix = NewFlag("cmd_flag_fix", "fix", "fl_fix")
        _flagCheckFormat = NewFlag("cmd_flag_format", "format", "fl_format")
        _flagCheckFormat.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("Danger"))
        _flagCheckAllUsers = NewFlag("cmd_flag_all_users", "-all-users", "fl_all_users")
        _flagCheckNoHist = NewFlag("cmd_flag_nohist", "nohist", "fl_nohist")
        _flagCheckWipe = NewFlag("cmd_flag_wipe", "wipe", "fl_fdsec_wipe")
        _flagCheckRename = NewFlag("cmd_flag_rename", "rename", "fl_rename")
        _flagCheckHere = NewFlag("cmd_flag_here", "here", "fl_here")
        _flagCheckRw = NewFlag("cmd_flag_rw", "-rw", "fl_rw")
        _flagCheckKeep = NewFlag("cmd_flag_keep", "-keep", "fl_keep")
        _flagCheckResume = NewFlag("cmd_flag_resume", "--resume", "fl_resume")
        _flagCheckTurbo = NewFlag("cmd_flag_turbo", "--turbo", "fl_turbo")
        _flagCheckBackground = NewFlag("cmd_flag_background", "--background", "fl_background")
        _flagCheckVerified = NewFlag("cmd_flag_verified", "--verified", "fl_verified")
        AddHandler _flagCheckTurbo.Checked,
            Sub()
                If Not _suspendEvents AndAlso _flagCheckBackground.IsChecked.GetValueOrDefault() Then
                    _suspendEvents = True
                    _flagCheckBackground.IsChecked = False
                    _suspendEvents = False
                    BuildCommandLine()
                End If
            End Sub
        AddHandler _flagCheckBackground.Checked,
            Sub()
                If Not _suspendEvents AndAlso _flagCheckTurbo.IsChecked.GetValueOrDefault() Then
                    _suspendEvents = True
                    _flagCheckTurbo.IsChecked = False
                    _suspendEvents = False
                    BuildCommandLine()
                End If
            End Sub
        AddHandler _flagCheckVerify.Checked, Sub() If Not _suspendEvents Then UpdateRunModeFlagsForFill()
        AddHandler _flagCheckVerify.Unchecked, Sub() If Not _suspendEvents Then UpdateRunModeFlagsForFill()
        _flagCheckForce = NewFlag("cmd_flag_force", "-y", "fl_force")
        _flagCheckForce.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("Danger"))

        For Each c In New CheckBox() {
            _flagCheckShort, _flagCheckDel, _flagCheckNoDel, _flagCheckMax, _flagCheckVerify,
            _flagCheckYes, _flagCheckFix, _flagCheckFormat, _flagCheckAllUsers,
            _flagCheckWipe, _flagCheckRename, _flagCheckHere, _flagCheckRw, _flagCheckKeep,
            _flagCheckResume, _flagCheckTurbo, _flagCheckBackground, _flagCheckVerified,
            _flagCheckNoHist, _flagCheckForce
        }
            _flagsFlow.Children.Add(c)
        Next
        stack.Children.Add(_flagsFlow)

        _catalogFlow = New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4), .Visibility = Visibility.Collapsed}
        AutomationProperties.SetAutomationId(_catalogFlow, "help:flags")
        stack.Children.Add(_catalogFlow)
        _optionNotice = WpfControlKit.MakeLabel("", "Warning")
        _optionNotice.Visibility = Visibility.Collapsed
        stack.Children.Add(_optionNotice)

        BuildRulesRow()
        BuildCredentialRow()
        _checkOptions = New WpfCheckOptionsPanel(Function() OwnerHandle()) With {.Visibility = Visibility.Collapsed}
        AddHandler _checkOptions.Changed, Sub() If Not _suspendEvents Then BuildCommandLine()

        stack.Children.Add(_rulesRow)
        stack.Children.Add(_credRow)
        stack.Children.Add(_fdsecNoticeLabel)
        stack.Children.Add(_checkOptions)

        _inputCard.Child = stack
    End Sub

    Private Function FormatFlagCaption(labelKey As String, token As String) As String
        Return L(labelKey) & " (" & token & ")"
    End Function

    Private Shared Function ForceFlagToken(op As String) As String
        If IsCatalogBuilt(op) Then Return "--yes"
        If IsBackupOp(op) Then Return "y"
        Return "-y"
    End Function

    Private Function NewFlag(labelKey As String, token As String, helpKey As String) As CheckBox
        Dim c = WpfControlKit.MakeCheckBox(FormatFlagCaption(labelKey, token))
        c.Visibility = Visibility.Collapsed
        c.ToolTip = L(helpKey)
        c.Tag = helpKey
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
        For Each key In CliRules.DupRuleLabelKeys
            _dupRuleCombo.Items.Add(L(key))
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

        _dupQuietCheck = WpfControlKit.MakeCheckBox(L("shell_dup_quiet"))
        _dupQuietCheck.ToolTip = L("shell_dup_quiet")
        AddHandler _dupQuietCheck.Checked, Sub() If Not _suspendEvents Then BuildCommandLine()
        AddHandler _dupQuietCheck.Unchecked, Sub() If Not _suspendEvents Then BuildCommandLine()

        _cmpRuleLabel = WpfControlKit.MakeLabel(L("cmp_label"))
        _cmpRuleLabel.VerticalAlignment = VerticalAlignment.Center
        _cmpRuleLabel.Margin = New Thickness(0, 0, 6, 0)
        _cmpRuleCombo = WpfControlKit.MakeComboBox(L("cmp_label"), editable:=False)
        _cmpRuleCombo.MinWidth = 150
        _cmpRuleCombo.Margin = New Thickness(0, 2, 16, 2)
        For Each key In CliRules.CmpRuleLabelKeys
            _cmpRuleCombo.Items.Add(L(key))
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
        If Not _suspendEvents AndAlso Not _initializing Then
            SaveVolatileCredential()
        End If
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

        _progressBar = WpfControlKit.MakeProgressBar()
        _progressBar.Margin = New Thickness(0, 0, 0, 8)
        _progressBar.Visibility = Visibility.Collapsed
        AutomationProperties.SetName(_progressBar, L("shell_state_running"))
        stack.Children.Add(_progressBar)

        _cmdTargetLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _cmdTargetLabel.Margin = New Thickness(0, 0, 0, 6)
        _cmdTargetLabel.Visibility = Visibility.Collapsed
        stack.Children.Add(_cmdTargetLabel)

        _cmdMetaRow = New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 0, 6)}
        _cmdPercentLabel = WpfControlKit.MakeLabel("", "TextPrimary", bold:=True)
        _cmdPercentLabel.Margin = New Thickness(0, 0, 16, 0)
        _cmdThroughputLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _cmdThroughputLabel.Margin = New Thickness(0, 0, 16, 0)
        _cmdTimeLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _cmdMetaRow.Children.Add(_cmdPercentLabel)
        _cmdMetaRow.Children.Add(_cmdThroughputLabel)
        _cmdMetaRow.Children.Add(_cmdTimeLabel)
        _cmdMetaRow.Visibility = Visibility.Collapsed
        stack.Children.Add(_cmdMetaRow)

        _outputWrapCheck = WpfControlKit.MakeCheckBox(L("shell_cmd_wrap_output"), New Thickness(0, 0, 0, 4))
        _outputWrapCheck.ToolTip = L("shell_cmd_wrap_output_tip")
        AutomationProperties.SetAutomationId(_outputWrapCheck, "cmd:output-wrap")
        AddHandler _outputWrapCheck.Checked, Sub() ApplyOutputWrap(True)
        AddHandler _outputWrapCheck.Unchecked, Sub() ApplyOutputWrap(False)
        stack.Children.Add(_outputWrapCheck)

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

    Private Shared Function BuildWrapLogItemTemplate() As DataTemplate
        Dim tpl As New DataTemplate()
        Dim factory As New FrameworkElementFactory(GetType(TextBlock))
        factory.SetBinding(TextBlock.TextProperty, New System.Windows.Data.Binding("Text"))
        factory.SetValue(TextBlock.TextWrappingProperty, TextWrapping.Wrap)
        tpl.VisualTree = factory
        tpl.Seal()
        Return tpl
    End Function

    ' Keeps Kit.LogList style and VirtualizingPanel.ScrollUnit="Item" intact so KitLogView trim offsets
    ' and SelfTestColourLab element classification continue to match unchanged.
    Private Sub ApplyOutputWrap(wrap As Boolean)
        If _logView Is Nothing Then Return
        Dim list = TryCast(_logView.Content, ListBox)
        If list Is Nothing Then Return
        If wrap Then
            ScrollViewer.SetHorizontalScrollBarVisibility(list, ScrollBarVisibility.Disabled)
            list.ItemTemplate = WrapLogItemTemplate
        Else
            list.ClearValue(ItemsControl.ItemTemplateProperty)
            list.ClearValue(ScrollViewer.HorizontalScrollBarVisibilityProperty)
        End If
        If _logView.FollowsTail Then _logView.ScrollToEnd()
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
            _controller.ClearCommandCredential()
            SetCommand(line, cred)
            If Not String.IsNullOrEmpty(cred) Then SaveVolatileCredential()
        ElseIf Not String.IsNullOrEmpty(_controller.PendingCommandOp) Then
            Dim op = _controller.PendingCommandOp
            Dim target = _controller.PendingCommandTarget
            _controller.PendingCommandOp = Nothing
            _controller.PendingCommandTarget = Nothing
            _controller.ClearCommandCredential()
            If Not String.IsNullOrEmpty(target) Then
                ChooseOperationOnTarget(op, target)
            Else
                ChooseOperation(op)
            End If
        Else
            RestoreVolatileCredential()
        End If

        Dim snap = _controller.CommandRun.LogHub.SnapshotLines()
        If snap.Count > 0 Then
            _logView.Clear()
            _logView.AppendLines(snap)
        End If
        SyncCommandRunUi()
    End Sub

    Private Sub SaveVolatileCredential()
        If _controller Is Nothing Then Return
        Dim op = CurrentOp()
        If Not TakesCredential(op) Then
            _controller.ClearCommandCredential()
            Return
        End If
        _controller.SaveCommandCredential(op, _credPair.Text, _credConfirmPair.Text, _credShowCheck.IsChecked.GetValueOrDefault())
    End Sub

    Private Sub RestoreVolatileCredential()
        If _controller Is Nothing Then Return
        Dim saved = _controller.GetCommandCredential()
        If saved Is Nothing Then Return
        Dim op = CurrentOp()
        If Not TakesCredential(op) OrElse Not String.Equals(saved.Op, op, StringComparison.Ordinal) Then Return
        _suspendEvents = True
        _credPair.Text = saved.Password
        _credConfirmPair.Text = saved.Confirm
        _credShowCheck.IsChecked = saved.Revealed
        ToggleCredShow(saved.Revealed)
        _suspendEvents = False
        UpdateFdsecNotice()
        UpdateRunButtonState()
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
        AddHandler ShellSettings.ValuesChanged, AddressOf SyncCommandRunUi
    End Sub

    Private Sub UnsubscribeRunEvents()
        If _controller Is Nothing OrElse Not _subscribedToRun Then Return
        _subscribedToRun = False
        RemoveHandler _controller.CommandRun.StateChanged, AddressOf SyncCommandRunUi
        RemoveHandler _controller.CommandRun.LogHub.BatchAppended, AddressOf OnLogBatchAppended
        RemoveHandler _controller.CommandRun.LogHub.Cleared, AddressOf OnLogCleared
        RemoveHandler ShellSettings.ValuesChanged, AddressOf SyncCommandRunUi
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
                _verdictLabel.Text = If(String.IsNullOrEmpty(cr.CurrentStepText), L("shell_state_running"), cr.CurrentStepText)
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
            ShowCommandProgress(cr)
        Else
            _stopBtn.IsEnabled = False
            WpfControlKit.UpdateGlyphButtonText(_stopBtn, L("shell_btn_stop"))
            _progressBar.Visibility = Visibility.Collapsed
            _cmdTargetLabel.Visibility = Visibility.Collapsed
            _cmdMetaRow.Visibility = Visibility.Collapsed
            If cr.LastResult IsNot Nothing Then
                ShowVerdict(cr.LastResult)
            End If
            UpdateRunButtonState()
        End If
    End Sub

    ' FILEDO-0605: the command run strip mirrors the job strip - the command line as
    ' the target, percent, speed, totals, elapsed and remaining time.
    Private Sub ShowCommandProgress(cr As CommandRunState)
        Dim p = cr.CurrentProgress
        Dim pct = If(p Is Nothing, -1, p.Percent())
        If pct >= 0 Then
            _cmdPercentLabel.Text = pct.ToString(Globalization.CultureInfo.InvariantCulture) & "%"
            _cmdPercentLabel.Visibility = Visibility.Visible
        Else
            _cmdPercentLabel.Text = ""
            _cmdPercentLabel.Visibility = Visibility.Collapsed
        End If
        Dim parts As New List(Of String)()
        If ShellSettings.ProgressShowSpeed() AndAlso p IsNot Nothing AndAlso p.SpeedBps > 0 Then
            parts.Add((p.SpeedBps / (1024.0 * 1024.0)).ToString("0.0", Globalization.CultureInfo.InvariantCulture) & " MB/s")
        End If
        If ShellSettings.ProgressShowTotals() AndAlso p IsNot Nothing Then
            If p.TotalBytes > 0 Then
                parts.Add($"{(p.DoneBytes / (1024.0 * 1024.0)):0.0} / {(p.TotalBytes / (1024.0 * 1024.0)):0.0} MB")
            ElseIf p.TotalItems > 0 Then
                parts.Add($"{p.DoneItems} / {p.TotalItems}")
            End If
        End If
        _cmdThroughputLabel.Text = String.Join("  ", parts)
        _cmdThroughputLabel.Visibility = If(parts.Count > 0, Visibility.Visible, Visibility.Collapsed)
        Dim timeText = L("shell_elapsed") & ": " & WpfUiHelpers.FormatDuration(cr.Elapsed)
        If ShellSettings.ProgressShowRemaining() Then
            Dim left = WpfUiHelpers.EstimateRemaining(cr.Elapsed, pct)
            If left.HasValue Then timeText &= "  " & L("shell_remaining") & ": " & WpfUiHelpers.FormatDuration(left.Value)
        End If
        _cmdTimeLabel.Text = timeText
        _cmdMetaRow.Visibility = Visibility.Visible
        If ShellSettings.ProgressShowTarget() AndAlso _cmdLineBox IsNot Nothing AndAlso
           Not String.IsNullOrWhiteSpace(_cmdLineBox.Text) Then
            _cmdTargetLabel.Text = Localization.Format(L("shell_progress_target_fmt"), _cmdLineBox.Text.Trim())
            _cmdTargetLabel.Visibility = Visibility.Visible
        Else
            _cmdTargetLabel.Text = ""
            _cmdTargetLabel.Visibility = Visibility.Collapsed
        End If
    End Sub

    Private Function CurrentOp() As String
        If _opCombo.SelectedItem Is Nothing Then Return ""
        Return _opCombo.SelectedItem.ToString()
    End Function

    Public Function ChooseOperation(word As String) As Boolean
        Dim index = Array.IndexOf(Operations, GuiWordFor(word))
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
            OperationGuidePageSpec.ShowWord(_session, res.Choice)
        End If
    End Sub

    Private Shared Function IsFdsecOp(op As String) As Boolean
        Return Array.IndexOf(New String() {"secure", "unsecure", "reveal", "fdsec info", "fdsec verify"}, op) >= 0
    End Function

    Private Shared Function IsBackupOp(op As String) As Boolean
        Return op = "backup" OrElse op = "backup sec" OrElse op = "restore" OrElse op = "backup verify"
    End Function

    Private Shared Function TakesCredential(op As String) As Boolean
        Return IsFdsecOp(op) OrElse op = "backup sec" OrElse op = "restore" OrElse op = "backup verify"
    End Function

    ' What an operation's target may be comes from the command database's object kinds (FILEDO-0343);
    ' a word the database has no row for ("help") takes no target.
    Private Shared Function TakesDrive(op As String) As Boolean
        Dim c = CommandCatalog.Resolve(op)
        Return c IsNot Nothing AndAlso c.TakesKind("device")
    End Function

    Private Shared Function TakesFile(op As String) As Boolean
        Dim c = CommandCatalog.Resolve(op)
        Return c IsNot Nothing AndAlso c.ObjectKinds().Any(
            Function(k) k = "file" OrElse k = "mask" OrElse k = "list-file" OrElse k = "fdsec-container" OrElse k = "fdd-container")
    End Function

    Private Shared Function IsCopyOp(op As String) As Boolean
        Return Array.IndexOf(CliRules.CopyVerbs, op) >= 0
    End Function

    Private Shared Function TakesNoTarget(op As String) As Boolean
        Dim c = CommandCatalog.Resolve(op)
        Return c Is Nothing OrElse c.TakesNoTarget()
    End Function

    Private Shared Function TakesDestination(op As String) As Boolean
        Dim c = CommandCatalog.Resolve(op)
        Return c IsNot Nothing AndAlso c.HasDestination()
    End Function

    ' The line under the operation list: the database's one-line description in the window's language.
    Private Function OpHint(op As String) As String
        Dim c = CommandCatalog.Resolve(op)
        Dim text = If(c Is Nothing, "", CommandCatalog.CommandText(c.Name, "short"))
        If text = "" Then text = L("op_" & op.Replace(" ", "_").Replace("-"c, "_"))
        Return text
    End Function

    Private Sub ApplyOperationShape()
        Dim op = CurrentOp()
        If op = "" Then Return

        _opHintLabel.Text = OpHint(op)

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

        If IsCatalogBuilt(op) Then
            ApplyCatalogLabels(op, destination)
        Else
            ApplyBespokeLabels(op)
        End If

        AutomationProperties.SetName(_targetCombo, _targetLabel.Text)
        AutomationProperties.SetName(_paramBox, _paramLabel.Text)

        ApplyFlagShape(op)
        RuleChanged()
    End Sub

    ' The target and parameter captions of a catalog-built operation, from its object roles.
    Private Sub ApplyCatalogLabels(op As String, destination As Boolean)
        Dim c = CommandCatalog.Resolve(op)
        Dim roles = c.Targets.Where(Function(t) t.Role <> "destination").Select(Function(t) t.Role).ToArray()
        If c.ObjectKinds().All(Function(k) k = "list-file") Then
            _targetLabel.Text = L("ui_list")
        ElseIf roles.Contains("source") Then
            _targetLabel.Text = L("ui_source")
        ElseIf roles.Contains("container") Then
            _targetLabel.Text = L("shell_lbl_file")
        Else
            _targetLabel.Text = L("shell_lbl_target")
        End If
        _paramLabel.Text = If(destination, L("ui_dest"), L("shell_lbl_params"))
    End Sub

    Private Sub ApplyBespokeLabels(op As String)
        Select Case op
            Case "compare", "move" : _targetLabel.Text = L("ui_source")
            Case "wipe", "cd" : _targetLabel.Text = L("ui_folder")
            Case "info", "hash", "check", "delete", "replace-text", "text-info", "wait", "rehash" : _targetLabel.Text = L("shell_lbl_target")
            Case "from" : _targetLabel.Text = L("ui_list")
            Case "restore", "backup verify" : _targetLabel.Text = L("shell_lbl_file")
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
            Case "compare", "move" : _paramLabel.Text = L("ui_dest")
            Case Else
                If IsCopyOp(op) Then
                    _paramLabel.Text = L("ui_dest")
                ElseIf op = "secure" OrElse op = "unsecure" OrElse (IsBackupOp(op) AndAlso op <> "backup verify") Then
                    _paramLabel.Text = L("shell_fdsec_dest")
                Else
                    _paramLabel.Text = L("shell_lbl_params")
                End If
        End Select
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
        SetVis(_flagCheckResume, IsCopyOp(op))
        SetVis(_flagCheckTurbo, SupportsTurboOp(op))
        SetVis(_flagCheckBackground, SupportsBackgroundOp(op))
        SetVis(_flagCheckVerified, SupportsVerifiedOp(op))
        SetVis(_flagCheckForce, (op = "wipe") OrElse (op = "delete") OrElse (op = "move") OrElse (op = "secure") OrElse (op = "unsecure") OrElse (op = "cd") OrElse (IsBackupOp(op) AndAlso op <> "backup verify"))
        SetVis(_flagCheckNoHist, op <> "help")

        ' A catalog-built operation shows the fixed shared modifiers its record names and one generated
        ' field per option; every operation's check boxes take their tooltips from the database.
        Dim cmd = CommandCatalog.Resolve(op)
        Dim catalogBuilt = IsCatalogBuilt(op)
        If catalogBuilt Then
            For Each child As UIElement In _flagsFlow.Children
                child.Visibility = Visibility.Collapsed
            Next
            Dim refs = cmd.SharedOptionRefs
            SetVis(_flagCheckResume, refs.Contains("resume"))
            SetVis(_flagCheckTurbo, refs.Contains("turbo"))
            SetVis(_flagCheckBackground, refs.Contains("background"))
            SetVis(_flagCheckVerified, refs.Contains("verified"))
            SetVis(_flagCheckNoHist, refs.Contains("nohist"))
            SetVis(_flagCheckForce, refs.Contains("yes"))
        End If
        Dim delLabelKey = "cmd_flag_del"
        Dim delTipKey = "fl_del"
        Select Case op
            Case "secure" : delLabelKey = "cmd_flag_del_original" : delTipKey = "fl_del_original"
            Case "unsecure" : delLabelKey = "cmd_flag_del_container" : delTipKey = "fl_del_container"
            Case "restore" : delLabelKey = "cmd_flag_del_archive" : delTipKey = "fl_del_archive"
        End Select
        WpfControlKit.SetToggleCaption(_flagCheckDel, FormatFlagCaption(delLabelKey, "del"))
        _flagCheckDel.Tag = delTipKey
        WpfControlKit.SetToggleCaption(_flagCheckForce, FormatFlagCaption("cmd_flag_force", ForceFlagToken(op)))

        BuildOptionFields(If(catalogBuilt, cmd, Nothing))
        ApplyCatalogTips(cmd)
        _flagsLabel.Visibility = If(AnyFlagVisible() OrElse _optionFields.Count > 0, Visibility.Visible, Visibility.Collapsed)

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
            If Not _initializing Then _controller?.ClearCommandCredential()
        ElseIf Not _initializing Then
            SaveVolatileCredential()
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

    ' One generated field per option of a catalog-built operation: its own parameters, then the shared
    ' modifiers the fixed check boxes do not carry. A destination "to" is the parameter box, and an
    ' option that is on by default with no way to turn it off has nothing to show.
    Private Sub BuildOptionFields(cmd As CatalogCommand)
        _optionFields.Clear()
        _catalogFlow.Children.Clear()
        _optionNotice.Visibility = Visibility.Collapsed
        If cmd Is Nothing Then
            _catalogFlow.Visibility = Visibility.Collapsed
            Return
        End If
        Dim sharedParams = cmd.SharedOptionRefs.Where(Function(id) Array.IndexOf(FixedSharedOptions, id) < 0).
                               Select(Function(id) CommandCatalog.SharedOption(id)).Where(Function(p) p IsNot Nothing)
        For Each p In cmd.Parameters.Concat(sharedParams)
            If p.Id = "to" AndAlso cmd.HasDestination() Then Continue For
            If p.Kind = "bool" AndAlso p.DefaultValue = "true" Then Continue For
            If p.Kind = "credential" Then Continue For
            _optionFields.Add(MakeOptionField(cmd, p))
        Next
        _catalogFlow.Visibility = If(_optionFields.Count > 0, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Private Function MakeOptionField(cmd As CatalogCommand, p As CatalogParam) As OptionField
        Dim label = CommandCatalog.ParamText(cmd, p, "label")
        If label = "" Then
            label = p.Spelling
        ElseIf p.Position <> "positional" AndAlso p.Spelling <> "" AndAlso p.Spelling.IndexOf("|"c) < 0 Then
            Dim bareToken = p.Spelling.TrimStart("-"c)
            If p.Spelling.StartsWith("-"c) AndAlso bareToken <> "" AndAlso
               label.EndsWith(" (" & bareToken & ")", StringComparison.OrdinalIgnoreCase) Then
                label = label.Substring(0, label.Length - (" (" & bareToken & ")").Length) & " (" & p.Spelling & ")"
            ElseIf label.IndexOf("(" & p.Spelling & ")", StringComparison.OrdinalIgnoreCase) < 0 Then
                label = label & " (" & p.Spelling & ")"
            End If
        End If
        Dim tip = CommandCatalog.ParamText(cmd, p, "tooltip")
        Dim help = CommandCatalog.ParamText(cmd, p, "help")
        Dim tipText = If(tip = "", label, tip)
        If help <> "" AndAlso help <> tip Then tipText = tipText & Environment.NewLine & help

        Dim f As New OptionField With {.Param = p}
        Dim cell As New StackPanel With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 16, 2)}
        If p.Kind = "bool" Then
            Dim cb = WpfControlKit.MakeCheckBox(label, New Thickness(0))
            AddHandler cb.Checked, Sub() OptionChanged()
            AddHandler cb.Unchecked, Sub() OptionChanged()
            f.Box = cb
        Else
            Dim caption = WpfControlKit.MakeLabel(If(p.Required, label & " *", label))
            caption.VerticalAlignment = VerticalAlignment.Center
            caption.Margin = New Thickness(0, 0, 6, 0)
            cell.Children.Add(caption)
            If cmd.Id = "split" AndAlso p.Id = "size" Then
                ' FILEDO-1073: the part sizes with a name, and any other size typed in.
                Dim sizes = WpfControlKit.MakeComboBox(label, editable:=True, width:=180.0)
                For Each v In {"fat32", "dvd", "2GB", "100MB"}
                    sizes.Items.Add(v)
                Next
                sizes.AddHandler(System.Windows.Controls.Primitives.TextBoxBase.TextChangedEvent,
                                 New TextChangedEventHandler(Sub(s, a) OptionChanged()))
                f.Box = sizes
            ElseIf p.Kind = "enum" Then
                Dim combo = WpfControlKit.MakeComboBox(label)
                combo.MinWidth = 110
                combo.Items.Add("")
                For Each v In p.Values
                    combo.Items.Add(v)
                Next
                combo.SelectedIndex = 0
                AddHandler combo.SelectionChanged, Sub() OptionChanged()
                f.Box = combo
            Else
                Dim wide = (p.Kind = "path" OrElse p.Kind = "string" OrElse p.Kind = "glob")
                Dim tb = WpfControlKit.MakeTextBox(label, If(wide, 180.0, 90.0))
                AddHandler tb.TextChanged, Sub() OptionChanged()
                f.Box = tb
            End If
        End If
        f.Box.ToolTip = tipText
        AutomationProperties.SetAutomationId(f.Box, "option:" & p.Id)
        cell.Children.Add(f.Box)

        Dim range = p.RangeHint()
        If range <> "" AndAlso p.Kind <> "enum" Then
            f.Hint = WpfControlKit.MakeLabel(range, "TextMuted")
            f.Hint.VerticalAlignment = VerticalAlignment.Center
            f.Hint.Margin = New Thickness(6, 0, 0, 0)
            f.Hint.FlowDirection = FlowDirection.LeftToRight
            cell.Children.Add(f.Hint)
        End If
        _catalogFlow.Children.Add(cell)
        Return f
    End Function

    Private Sub OptionChanged()
        If _suspendEvents Then Return
        BuildCommandLine()
    End Sub

    ' The conflicts the database declares for an option id of the current operation.
    Private Function ConflictsOf(id As String) As String()
        Dim f = _optionFields.FirstOrDefault(Function(x) x.Param.Id = id)
        If f IsNot Nothing Then Return f.Param.ConflictsWith
        Dim p = CommandCatalog.SharedOption(id)
        Return If(p Is Nothing, Array.Empty(Of String)(), p.ConflictsWith)
    End Function

    Private Function SpellingOf(id As String) As String
        Dim f = _optionFields.FirstOrDefault(Function(x) x.Param.Id = id)
        If f IsNot Nothing Then Return f.Param.Spelling
        Dim p = CommandCatalog.SharedOption(id)
        Return If(p Is Nothing, id, p.Spelling)
    End Function

    ' Checks the generated fields against the database: ranges, conflicts and required options. An option
    ' that would conflict with one already chosen is greyed out; the first problem found is returned.
    Private Function ValidateOptions() As String
        Dim problem = ""
        Dim active As New HashSet(Of String)(StringComparer.Ordinal)
        For Each f In _optionFields
            If f.Value() <> "" Then active.Add(f.Param.Id)
        Next
        If _flagCheckVerified.Visibility = Visibility.Visible AndAlso _flagCheckVerified.IsChecked.GetValueOrDefault() Then active.Add("verified")
        For Each f In _optionFields
            Dim p = f.Param
            Dim v = f.Value()
            Dim clash = active.FirstOrDefault(Function(a) a <> p.Id AndAlso (p.ConflictsWith.Contains(a) OrElse ConflictsOf(a).Contains(p.Id)))
            f.Box.IsEnabled = (v <> "" OrElse clash Is Nothing)
            Dim bad = False
            If v <> "" AndAlso p.Kind <> "bool" AndAlso Not p.Accepts(v) Then
                bad = True
                If problem = "" Then problem = Localization.Format(L("shell_cmd_option_range_fmt"), p.Spelling, If(p.RangeHint() = "", p.Kind, p.RangeHint()))
            ElseIf v <> "" AndAlso clash IsNot Nothing Then
                bad = True
                If problem = "" Then problem = Localization.Format(L("shell_cmd_option_conflict_fmt"), p.Spelling, SpellingOf(clash))
            ElseIf v = "" AndAlso p.Required Then
                If problem = "" Then problem = Localization.Format(L("shell_cmd_option_required_fmt"), p.Spelling)
            End If
            If f.Hint IsNot Nothing Then
                f.Hint.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(If(bad, "WarningInk", "TextMuted")))
            End If
        Next
        Return problem
    End Function

    ' Fixed check boxes use their accurate plain-language fl_* tooltips on bespoke operations (where
    ' some catalog entries are terse or generic); catalog-built shared flags keep catalog tooltips first
    ' so conflict notes such as --dry-run stay visible, falling back to fl_* when absent.
    Private Sub ApplyCatalogTips(cmd As CatalogCommand)
        Dim map As New List(Of Tuple(Of CheckBox, String)) From {
            Tuple.Create(_flagCheckShort, "short"), Tuple.Create(_flagCheckDel, "del"),
            Tuple.Create(_flagCheckNoDel, "nodel"), Tuple.Create(_flagCheckMax, "max"),
            Tuple.Create(_flagCheckVerify, "verify"), Tuple.Create(_flagCheckYes, ""),
            Tuple.Create(_flagCheckFix, "fix"), Tuple.Create(_flagCheckFormat, "format"),
            Tuple.Create(_flagCheckAllUsers, "all-users"), Tuple.Create(_flagCheckWipe, "wipe"),
            Tuple.Create(_flagCheckRename, "rename"), Tuple.Create(_flagCheckHere, "here"),
            Tuple.Create(_flagCheckRw, "rw"), Tuple.Create(_flagCheckKeep, ""),
            Tuple.Create(_flagCheckResume, "resume"), Tuple.Create(_flagCheckTurbo, "turbo"),
            Tuple.Create(_flagCheckBackground, "background"), Tuple.Create(_flagCheckVerified, "verified"),
            Tuple.Create(_flagCheckNoHist, "nohist"), Tuple.Create(_flagCheckForce, "yes")
        }
        Dim catalogBuilt = IsCatalogBuilt(CurrentOp())
        For Each m In map
            Dim tip = ""
            Dim fallbackKey = CStr(m.Item1.Tag)
            If catalogBuilt AndAlso m.Item2 <> "" Then
                Dim p As CatalogParam = Nothing
                If cmd IsNot Nothing Then p = cmd.FindParam(m.Item2)
                If p Is Nothing Then p = CommandCatalog.SharedOption(m.Item2)
                If p IsNot Nothing Then tip = CommandCatalog.ParamText(cmd, p, "tooltip")
            End If
            If tip = "" AndAlso fallbackKey <> "" Then tip = L(fallbackKey)
            If tip = "" AndAlso m.Item2 <> "" Then
                Dim p As CatalogParam = Nothing
                If cmd IsNot Nothing Then p = cmd.FindParam(m.Item2)
                If p Is Nothing Then p = CommandCatalog.SharedOption(m.Item2)
                If p IsNot Nothing Then tip = CommandCatalog.ParamText(cmd, p, "tooltip")
            End If
            m.Item1.ToolTip = tip
        Next

        ' The parameter box of a hand-built operation (speed's size, test's count) names its first
        ' positional value and that value's range.
        _paramBox.ToolTip = Nothing
        If cmd IsNot Nothing AndAlso Not IsCatalogBuilt(CurrentOp()) Then
            Dim pp = cmd.Parameters.FirstOrDefault(Function(p) p.Position = "positional" AndAlso p.Kind <> "bool" AndAlso p.Kind <> "path")
            If pp IsNot Nothing Then
                Dim t = CommandCatalog.ParamText(cmd, pp, "tooltip")
                Dim r = pp.RangeHint()
                _paramBox.ToolTip = If(t = "", pp.Spelling, t) & If(r = "" OrElse t.Contains(r), "", " (" & r & ")")
            End If
        End If
    End Sub

    ' The line of a catalog-built operation: words in the record's grammar, the target, the destination
    ' (behind "to" where the record spells it so), the free parameters, then every chosen option.
    Private Function CatalogArgs(op As String, target As String, param As String) As List(Of String)
        Dim c = CommandCatalog.Resolve(op)
        Dim args As New List(Of String)()
        Dim words = c.Name.Split(" "c)
        If c.Grammar = "target-first" AndAlso target <> "" Then
            args.Add(target)
            args.AddRange(words)
        Else
            args.AddRange(words)
            If target <> "" AndAlso Not c.TakesNoTarget() Then args.Add(target)
        End If
        If param <> "" Then
            Dim toParam = c.FindParam("to")
            If c.HasDestination() AndAlso toParam IsNot Nothing Then
                args.AddRange(toParam.Emit(param))
            ElseIf c.HasDestination() Then
                args.Add(param)
            Else
                Try
                    args.AddRange(ArgQuoting.SplitArgs(param))
                Catch ex As Exception
                    ShellLog.Write("read the parameters", ex)
                End Try
            End If
        End If
        For Each f In _optionFields
            Dim v = f.Value()
            If v <> "" Then args.AddRange(f.Param.Emit(v))
        Next
        If _flagCheckResume.Visibility = Visibility.Visible AndAlso _flagCheckResume.IsChecked.GetValueOrDefault() Then args.Add("--resume")
        AppendSelectedRunModeFlags(args)
        If _flagCheckForce.Visibility = Visibility.Visible AndAlso _flagCheckForce.IsChecked.GetValueOrDefault() Then args.Add("--yes")
        If _flagCheckNoHist.Visibility = Visibility.Visible AndAlso _flagCheckNoHist.IsChecked.GetValueOrDefault() Then args.Add("nohist")
        Return args
    End Function

    Private Function SupportsTurboOp(op As String) As Boolean
        Return IsCopyOp(op) OrElse op = "rehash" OrElse op = "wipe" OrElse op = "secure" OrElse op = "unsecure" OrElse
               IsBackupOp(op) OrElse op = "cd" OrElse op = "compare" OrElse op = "check" OrElse op = "from" OrElse
               op = "list" OrElse op = "sizes" OrElse op = "hash" OrElse op = "delete" OrElse op = "move" OrElse
               op = "undo" OrElse op = "replace-text" OrElse op = "text-info" OrElse
               (op = "fill" AndAlso Not _flagCheckVerify.IsChecked.GetValueOrDefault())
    End Function

    Private Function SupportsBackgroundOp(op As String) As Boolean
        Return SupportsTurboOp(op) OrElse op = "test" OrElse op = "fill" OrElse op = "clean" OrElse
               op = "reveal" OrElse op = "fdsec verify"
    End Function

    Private Function SupportsVerifiedOp(op As String) As Boolean
        Return IsCopyOp(op) OrElse op = "rehash" OrElse op = "wipe" OrElse op = "secure" OrElse op = "unsecure" OrElse
               op = "backup" OrElse op = "backup sec" OrElse op = "restore" OrElse op = "from" OrElse
               op = "move" OrElse op = "replace-text" OrElse
               (op = "fill" AndAlso Not _flagCheckVerify.IsChecked.GetValueOrDefault())
    End Function

    Private Sub UpdateRunModeFlagsForFill()
        Dim op = CurrentOp()
        If op <> "fill" Then Return
        SetVis(_flagCheckTurbo, SupportsTurboOp(op))
        SetVis(_flagCheckVerified, SupportsVerifiedOp(op))
        _flagsLabel.Visibility = If(AnyFlagVisible(), Visibility.Visible, Visibility.Collapsed)
        BuildCommandLine()
    End Sub

    Private Sub AppendSelectedRunModeFlags(args As List(Of String))
        If _flagCheckTurbo.Visibility = Visibility.Visible AndAlso _flagCheckTurbo.IsChecked.GetValueOrDefault() Then
            args.Add("--turbo")
        ElseIf _flagCheckBackground.Visibility = Visibility.Visible AndAlso _flagCheckBackground.IsChecked.GetValueOrDefault() Then
            args.Add("--background")
        End If
        If _flagCheckVerified.Visibility = Visibility.Visible AndAlso _flagCheckVerified.IsChecked.GetValueOrDefault() Then
            args.Add("--verified")
        End If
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
        If Not _initializing Then SaveVolatileCredential()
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

        Dim isCreating = (op = "secure" OrElse op = "backup sec")
        Dim role = "TextMuted"
        Dim key = FdsecResults.CredentialNoticeKey(isCreating, _credPair.Text, _credConfirmPair.Text, role)
        If key = "" Then
            _credNoticeLabel.Text = ""
            _credNoticeLabel.Visibility = Visibility.Collapsed
        Else
            _credNoticeLabel.Text = L(key)
            _credNoticeLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(WpfControlKit.TextInk(role)))
            _credNoticeLabel.Visibility = Visibility.Visible
        End If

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
        _optionProblem = ""

        If IsFdsecOp(op) Then
            _cmdLineBox.Text = "filedo.exe " & ArgQuoting.JoinArgs(FdsecArgs(op, target, param))
            Return
        End If
        If IsBackupOp(op) Then
            _cmdLineBox.Text = "filedo.exe " & ArgQuoting.JoinArgs(BackupArgs(op, target, param))
            Return
        End If
        If IsCatalogBuilt(op) Then
            _optionProblem = ValidateOptions()
            _optionNotice.Text = _optionProblem
            _optionNotice.Visibility = If(_optionProblem = "", Visibility.Collapsed, Visibility.Visible)
            _builtLine = "filedo.exe " & ArgQuoting.JoinArgs(CatalogArgs(op, target, param))
            _cmdLineBox.Text = _builtLine
            UpdateRunButtonState()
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
        If _flagCheckResume.Visibility = Visibility.Visible AndAlso _flagCheckResume.IsChecked.GetValueOrDefault() Then args.Add("--resume")
        AppendSelectedRunModeFlags(args)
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
        AppendSelectedRunModeFlags(args)
        args.Add("pe:" & DiskCommands.CredentialEnvName)
        If _flagCheckNoHist.IsChecked.GetValueOrDefault() Then args.Add("nohist")
        Return args
    End Function

    Private Function BackupArgs(op As String, target As String, param As String) As List(Of String)
        If op = "backup verify" Then
            Dim vArgs As New List(Of String) From {"backup", "verify"}
            If target <> "" Then vArgs.Add(target)
            If target.EndsWith(".fd-sec", StringComparison.OrdinalIgnoreCase) Then
                vArgs.Add("pe:" & DiskCommands.CredentialEnvName)
            End If
            AppendSelectedRunModeFlags(vArgs)
            If _flagCheckNoHist.IsChecked.GetValueOrDefault() Then vArgs.Add("nohist")
            Return vArgs
        End If
        Dim args As New List(Of String) From {If(op = "restore", "restore", "backup")}
        If target <> "" Then args.Add(target)
        If param <> "" Then
            args.Add("to")
            args.Add(param)
        End If
        If op = "backup sec" Then args.Add("sec")
        If _flagCheckDel.Visibility = Visibility.Visible AndAlso _flagCheckDel.IsChecked.GetValueOrDefault() Then args.Add("del")
        If _flagCheckForce.Visibility = Visibility.Visible AndAlso _flagCheckForce.IsChecked.GetValueOrDefault() Then args.Add("y")
        AppendSelectedRunModeFlags(args)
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

        ' A generated option out of its range, clashing with another or missing: the line as built is
        ' not run (a line typed by hand is the console's to judge).
        If _optionProblem <> "" AndAlso line = _builtLine.Trim() Then
            _runBtn.IsEnabled = False
            _runBtn.ToolTip = _optionProblem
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
            Case "DELETE"
                ' The line runs as typed: what happens to the files is what the line says (FILEDO-0371).
                confirmKey = If(args.Any(Function(a) String.Equals(a, PermanentDelete.Flag, StringComparison.OrdinalIgnoreCase) OrElse
                                                     String.Equals(a, "--no-undo", StringComparison.OrdinalIgnoreCase)),
                                "shell_cmd_delete_permanent_confirm", "shell_cmd_delete_confirm")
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
                Case "delete", "del", "rm", "move", "mv"
                    If i = 0 AndAlso after(i, {"--permanent"}) Then word = Stronger(word, "DELETE")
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
        Return Stronger(word, CatalogConfirmationWord(args, seen, depth))
    End Function

    ' The command database's rule for a verb-first line (FILEDO-0343): the record's typed word when
    ' every word of one of its destructiveWhen sets is on the line ("--prune --permanent"), and for
    ' chain the strongest word of its steps, read like the lines of a from list.
    Private Shared Function CatalogConfirmationWord(args As List(Of String), seen As HashSet(Of String), depth As Integer) As String
        If args.Count = 0 Then Return ""
        Dim c = CommandCatalog.Resolve(args(0))
        If c Is Nothing OrElse c.Grammar = "target-first" OrElse c.ConfirmationWord = "" Then Return ""
        If Array.IndexOf(WordRank, c.ConfirmationWord) < 0 Then Return ""
        If c.Name = "chain" Then Return ChainConfirmationWord(args, seen, depth)
        Dim rest = args.Skip(1).Select(Function(a) a.ToLowerInvariant()).ToList()
        If rest.Contains("--no-undo") Then rest.Add("--permanent")
        For Each rule In c.DestructiveWhen
            If rule = "always" Then Return c.ConfirmationWord
            If rule.StartsWith("depends-on-", StringComparison.Ordinal) Then Continue For
            Dim need = rule.ToLowerInvariant().Split(New Char() {" "c}, StringSplitOptions.RemoveEmptyEntries)
            If need.Length > 0 AndAlso need.All(Function(n) rest.Contains(n)) Then Return c.ConfirmationWord
        Next
        Return ""
    End Function

    Private Shared Function ChainConfirmationWord(args As List(Of String), seen As HashSet(Of String), depth As Integer) As String
        If depth >= 16 Then Return "WIPE"
        Dim strongest = ""
        Dim i = 1
        While i < args.Count
            Dim t = args(i).ToLowerInvariant()
            Select Case t
                Case "--step"
                    If i + 1 >= args.Count Then Return "WIPE"
                    strongest = Stronger(strongest, StepWord(args(i + 1), seen, depth))
                    i += 1
                Case "--file"
                    If i + 1 >= args.Count Then Return "WIPE"
                    strongest = Stronger(strongest, BatchListConfirmationWord(args(i + 1), seen, depth + 1))
                    i += 1
                Case "--stdin", "-"
                    Return "WIPE"
                Case "--as", "--require", "--detail-file", "--max-duration", "--max-files", "--max-bytes", "--retry-locked", "--receipt", "--plan-out", "--stop-file"
                    i += 1
                Case Else
                    If Not t.StartsWith("-", StringComparison.Ordinal) Then strongest = Stronger(strongest, StepWord(args(i), seen, depth))
            End Select
            If strongest = "WIPE" Then Return strongest
            i += 1
        End While
        Return strongest
    End Function

    Private Shared Function StepWord(stepLine As String, seen As HashSet(Of String), depth As Integer) As String
        Try
            Dim fields = ArgQuoting.SplitArgs(stepLine).ToList()
            If fields.Count > 0 AndAlso fields(0).EndsWith("filedo.exe", StringComparison.OrdinalIgnoreCase) Then fields.RemoveAt(0)
            Return ConfirmationWord(fields, seen, depth + 1)
        Catch
            Return "WIPE"
        End Try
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
                Case "backup", "-backup"
                    If i + 1 < args.Count AndAlso String.Equals(args(i + 1), "verify", StringComparison.OrdinalIgnoreCase) AndAlso
                       args.Any(Function(a) a.EndsWith(".fd-sec", StringComparison.OrdinalIgnoreCase)) Then Return "unsecure"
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
        Dim wrapOut = (ShellSettings.CommandPageState("OutputWrap") = "1")
        _outputWrapCheck.IsChecked = wrapOut
        ApplyOutputWrap(wrapOut)
    End Sub

    Public Sub RememberState()
        Dim op = CurrentOp()
        If op = "" Then Return
        ShellSettings.SetCommandPageState("Op", op)
        Dim keepPaths = ShellSettings.HistoryEnabled()
        ShellSettings.SetCommandPageState("Target", If(keepPaths AndAlso Not TakesNoTarget(op), _targetCombo.Text.Trim(), ""))
        ShellSettings.SetCommandPageState("Dest", If(keepPaths AndAlso TakesDestination(op), _paramBox.Text.Trim(), ""))
        ShellSettings.SetCommandPageState("OutputWrap", If(_outputWrapCheck.IsChecked.GetValueOrDefault(), "1", "0"))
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
        _suspendEvents = True
        _wipeBox.Text = ""
        _credShowCheck.IsChecked = False
        ToggleCredShow(False)
        _credPair.Text = If(credential, "")
        _credConfirmPair.Text = If(credential, "")
        _cmdLineBox.Text = If(cmd, "")
        _suspendEvents = False
        If Not _initializing Then
            If String.IsNullOrEmpty(credential) Then
                _controller?.ClearCommandCredential()
            Else
                SaveVolatileCredential()
            End If
        End If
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

    Private Shared Function DiskVerb(args As List(Of String)) As String
        If args Is Nothing OrElse args.Count < 2 Then Return ""
        For i = 0 To args.Count - 2
            Dim lt = args(i).ToLowerInvariant()
            If Array.IndexOf(CliRunner.FdsecFamilyTokens, lt) >= 0 Then Return ""
            Dim nextTok = args(i + 1).ToLowerInvariant()
            If DiskCommands.IsOneOfWords(lt, DiskCommands.VdNamespaceWords) Then
                Return NormalizeDiskVerb(nextTok)
            End If
            If DiskCommands.IsFddPath(args(i)) AndAlso Array.IndexOf(CliRunner.VdRedactVerbs, nextTok) >= 0 Then
                Return NormalizeDiskVerb(nextTok)
            End If
        Next
        Return ""
    End Function

    Private Shared Function NormalizeDiskVerb(verb As String) As String
        Select Case verb
            Case "shrink" : Return "compact"
            Case "resize" : Return "grow"
            Case Else : Return verb
        End Select
    End Function

    Private Sub ShowVerdict(res As CliRunResult)
        If res Is Nothing Then Return
        Dim args = LineArgs()
        Dim dVerb = DiskVerb(args)
        Dim credVerb = If(dVerb <> "", "", CredentialVerb(args))
        Dim op = If(credVerb <> "", credVerb, If(dVerb <> "", "", CurrentOp()))
        Dim revealCleanClose = FdsecResults.IsRevealCleanClose(op, res)
        Dim word = L(If(revealCleanClose, "shell_verdict_done", "shell_verdict_" & res.Verdict.ToLowerInvariant().Replace(" ", "_")))
        Dim line = word & " - " &
                   Localization.Format(L("shell_result_summary_fmt"), WpfUiHelpers.FormatDuration(res.Duration), res.ExitCode)
        Dim fdsecKey = ""
        Dim diskKey = ""
        If Not String.IsNullOrEmpty(res.Reason) Then
            line &= Environment.NewLine & L(res.Reason)
        ElseIf FdsecResults.IsRevealCopyRemoved(op, res) Then
            fdsecKey = "shell_fdsec_reveal_removed"
            line &= Environment.NewLine & L(fdsecKey)
        Else
            If op <> "" Then fdsecKey = FdsecResults.ExitKeyFor(op, res.ExitCode, res.Output)
            If fdsecKey = "shell_fdsec_dest_name" Then
                line &= Environment.NewLine & Localization.Format(L(fdsecKey), FdsecResults.RefusedCharacters)
            ElseIf fdsecKey <> "" Then
                line &= Environment.NewLine & L(fdsecKey)
            ElseIf dVerb <> "" Then
                diskKey = DiskCommands.ExitKeyFor(dVerb, res.ExitCode, res.Output)
                If diskKey <> "" Then line &= Environment.NewLine & L(diskKey)
            End If
        End If
        If fdsecKey = "" AndAlso diskKey = "" Then
            Dim why = RunExplanation.SentenceFor(res)
            If why <> "" Then line &= Environment.NewLine & why
        End If

        Dim glyphId = "status.unknown"
        Dim role = "TextMuted"
        If revealCleanClose Then
            glyphId = "status.ok" : role = "Success"
        Else
            Select Case res.Verdict.ToLowerInvariant()
                Case "passed", "done" : glyphId = "status.ok" : role = "Success"
                Case "failed" : glyphId = "status.error" : role = "Danger"
                Case "stopped" : glyphId = "status.warning" : role = "Warning"
            End Select
        End If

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

    Friend Sub SetCredentialRevealedForTest(revealed As Boolean)
        _credShowCheck.IsChecked = revealed
        ToggleCredShow(revealed)
    End Sub

    Friend ReadOnly Property CredentialTextForTest As String
        Get
            Return _credPair.Text
        End Get
    End Property

    Friend ReadOnly Property ConfirmTextForTest As String
        Get
            Return _credConfirmPair.Text
        End Get
    End Property

    Friend ReadOnly Property CredentialRevealedForTest As Boolean
        Get
            Return _credShowCheck.IsChecked.GetValueOrDefault() AndAlso _credPair.Revealed AndAlso _credConfirmPair.Revealed
        End Get
    End Property

    Friend ReadOnly Property CredentialNoticeTextForTest As String
        Get
            Return _credNoticeLabel.Text
        End Get
    End Property

    Friend ReadOnly Property CredentialNoticeVisibleForTest As Boolean
        Get
            Return _credNoticeLabel.Visibility = Visibility.Visible
        End Get
    End Property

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

    Friend ReadOnly Property OutputWrapCheckForTest As CheckBox
        Get
            Return _outputWrapCheck
        End Get
    End Property

    Friend ReadOnly Property IsOutputWrappedForTest As Boolean
        Get
            Dim list = If(_logView Is Nothing, Nothing, TryCast(_logView.Content, ListBox))
            If list Is Nothing Then Return False
            Return ScrollViewer.GetHorizontalScrollBarVisibility(list) = ScrollBarVisibility.Disabled AndAlso
                   list.ItemTemplate Is WrapLogItemTemplate
        End Get
    End Property

    Friend Function VisibleFlagEntriesForTest() As List(Of Tuple(Of String, String, Boolean))
        Dim items As New List(Of Tuple(Of String, String, Boolean))()
        Dim textOf = Function(cb As CheckBox) As String
                         Dim tb = TryCast(cb.Content, TextBlock)
                         Return If(tb IsNot Nothing, tb.Text, If(cb.Content Is Nothing, "", cb.Content.ToString()))
                     End Function
        For Each child As UIElement In _flagsFlow.Children
            Dim cb = TryCast(child, CheckBox)
            If cb IsNot Nothing AndAlso cb.Visibility = Visibility.Visible Then
                items.Add(Tuple.Create(textOf(cb), If(TryCast(cb.ToolTip, String), ""), True))
            End If
        Next
        For Each f In _optionFields
            If f.Box.Visibility <> Visibility.Visible Then Continue For
            Dim needsToken = (f.Param.Position <> "positional")
            Dim cb = TryCast(f.Box, CheckBox)
            If cb IsNot Nothing Then
                items.Add(Tuple.Create(textOf(cb), If(TryCast(cb.ToolTip, String), ""), needsToken))
            Else
                Dim cell = TryCast(f.Box.Parent, Panel)
                Dim caption = If(cell Is Nothing, Nothing, cell.Children.OfType(Of TextBlock)().FirstOrDefault())
                items.Add(Tuple.Create(If(caption Is Nothing, f.Param.Spelling, caption.Text), If(TryCast(f.Box.ToolTip, String), ""), needsToken))
            End If
        Next
        If _rulesRow.Visibility = Visibility.Visible AndAlso _dupQuietCheck.Visibility = Visibility.Visible Then
            items.Add(Tuple.Create(textOf(_dupQuietCheck), If(TryCast(_dupQuietCheck.ToolTip, String), ""), True))
        End If
        Return items
    End Function

    Friend ReadOnly Property VerdictTextForTest As String
        Get
            Return _verdictLabel.Text
        End Get
    End Property

    Friend Sub ShowVerdictForTest(res As CliRunResult)
        ShowVerdict(res)
    End Sub

End Class
