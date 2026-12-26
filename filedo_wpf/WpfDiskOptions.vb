Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Controls
Imports Sza.UiKit.Theme

' WPF ports of filedo_win_vb/DiskPanel.vb (DiskOptionsPanel and DiskResultPanel).
Public NotInheritable Class WpfDiskOptionsPanel
    Inherits StackPanel

    Public Event Changed()

    Public Const FormatWord As String = "FORMAT"
    Public Const DestroyWord As String = "DESTROY"
    Public Const DiscardWord As String = "DISCARD"
    Private Const ShortPassword As Integer = 12

    Private ReadOnly _dict As Dictionary(Of String, String)
    Private _verb As String = ""
    Private _suspendEvents As Boolean = False

    Private _knownFacts As ContainerFacts = Nothing
    Private _factsChecking As Boolean = False

    Private _factsLabel As TextBlock
    Private _noteLabel As TextBlock
    Private _elevationLabel As TextBlock

    Private _sizeRow As StackPanel
    Private _sizeLabel As TextBlock
    Private _sizeBox As TextBox

    Private _profileRow As StackPanel
    Private _profileLabel As TextBlock
    Private _profilePlain As RadioButton
    Private _profileFast As RadioButton
    Private _profileRam As RadioButton
    Private _profileVault As RadioButton
    Private _profileNotice As TextBlock

    Private _labelRow As StackPanel
    Private _volLabelLabel As TextBlock
    Private _volLabelBox As TextBox

    Private _fsRow As StackPanel
    Private _fsLabel As TextBlock
    Private _fsCombo As ComboBox

    Private _roCheck As CheckBox
    Private _letterRow As StackPanel
    Private _letterLabel As TextBlock
    Private _letterCombo As ComboBox

    Private _forceCheck As CheckBox
    Private _nosaveCheck As CheckBox
    Private _wipeCheck As CheckBox

    Private _exportRow As StackPanel
    Private _exportRaw As RadioButton
    Private _exportVhd As RadioButton

    Private _destRow As Grid
    Private _destLabel As TextBlock
    Private _destBox As TextBox
    Private _destBrowseBtn As Button

    Private _nopassCheck As CheckBox
    Private _nopassNotice As TextBlock

    Private _autoRow As StackPanel
    Private _autoOnRadio As RadioButton
    Private _autoOffRadio As RadioButton

    Private _nameRow As StackPanel
    Private _rememberRadio As RadioButton
    Private _forgetRadio As RadioButton
    Private _nameLabel As TextBlock
    Private _nameBox As TextBox

    Private _listRow As StackPanel
    Private _listRadio As RadioButton
    Private _statusRadio As RadioButton

    Private _credBlock As StackPanel
    Private _credLabel As TextBlock
    Private _credPair As SecretPairControl
    Private _credShowCheck As CheckBox
    Private _credConfirmLabel As TextBlock
    Private _credConfirmPair As SecretPairControl
    Private _newCredLabel As TextBlock
    Private _newCredPair As SecretPairControl
    Private _newCredConfirmLabel As TextBlock
    Private _newCredConfirmPair As SecretPairControl
    Private _credNotice As TextBlock
    Private _credHint As TextBlock

    Private _confirmRow As StackPanel
    Private _confirmLabel As TextBlock
    Private _confirmBox As TextBox

    Public Sub New()
        _dict = Localization.GetDict(ShellSettings.Language())
        Orientation = Orientation.Vertical
        Margin = New Thickness(0, 2, 0, 4)
        Visibility = Visibility.Collapsed
        UseLayoutRounding = True
        BuildContent()
    End Sub

    Private Function L(key As String) As String
        Dim v As String = Nothing
        If _dict IsNot Nothing AndAlso _dict.TryGetValue(key, v) Then Return v
        Return key
    End Function

    Private Function NewRow(Optional vertical As Boolean = False) As StackPanel
        Return New StackPanel() With {
            .Orientation = If(vertical, Orientation.Vertical, Orientation.Horizontal),
            .Margin = New Thickness(0, 2, 0, 4)
        }
    End Function

    Private Function NewLabel(key As String) As TextBlock
        Dim tb = WpfControlKit.MakeLabel(L(key))
        tb.VerticalAlignment = VerticalAlignment.Center
        tb.Margin = New Thickness(0, 2, 8, 2)
        Return tb
    End Function

    Private Function NewNote(Optional role As String = "TextMuted") As TextBlock
        Dim tb = WpfControlKit.MakeLabel("", role)
        tb.Margin = New Thickness(0, 2, 0, 6)
        Return tb
    End Function

    Private Function NewBox(nameKey As String, width As Double) As TextBox
        Dim b = WpfControlKit.MakeTextBox(L(nameKey), width)
        b.HorizontalAlignment = HorizontalAlignment.Left
        b.Margin = New Thickness(0, 2, 8, 2)
        AddHandler b.TextChanged, Sub() OnChanged()
        Return b
    End Function

    Private Function NewCheck(key As String) As CheckBox
        Dim c = WpfControlKit.MakeCheckBox(L(key), New Thickness(0, 2, 0, 2))
        AddHandler c.Checked, Sub() OnChanged()
        AddHandler c.Unchecked, Sub() OnChanged()
        Return c
    End Function

    Private Function NewRadio(key As String, group As String) As RadioButton
        Dim r = WpfControlKit.MakeRadioButton(L(key), group, New Thickness(0, 2, 12, 2))
        AddHandler r.Checked, Sub() OnChanged()
        Return r
    End Function

    Private Sub BuildContent()
        _factsLabel = NewNote("TextPrimary")
        _factsLabel.FontWeight = FontWeights.SemiBold
        _noteLabel = NewNote("TextMuted")
        _elevationLabel = NewNote("TextMuted")

        _sizeRow = NewRow()
        _sizeLabel = NewLabel("vd_lbl_size")
        _sizeBox = NewBox("vd_lbl_size", 120)
        _sizeRow.Children.Add(_sizeLabel)
        _sizeRow.Children.Add(_sizeBox)

        _profileRow = NewRow(vertical:=True)
        _profileLabel = NewLabel("vd_lbl_profile")
        _profilePlain = NewRadio("vd_profile_plain", "vd_profile")
        _profileFast = NewRadio("vd_profile_fast", "vd_profile")
        _profileRam = NewRadio("vd_profile_ram", "vd_profile")
        _profileVault = NewRadio("vd_profile_vault", "vd_profile")
        _profileNotice = NewNote("TextMuted")
        For Each el As UIElement In New UIElement() {_profileLabel, _profilePlain, _profileFast, _profileRam, _profileVault, _profileNotice}
            _profileRow.Children.Add(el)
        Next

        _labelRow = NewRow()
        _volLabelLabel = NewLabel("vd_lbl_label")
        _volLabelBox = NewBox("vd_lbl_label", 200)
        _labelRow.Children.Add(_volLabelLabel)
        _labelRow.Children.Add(_volLabelBox)

        _fsRow = NewRow()
        _fsLabel = NewLabel("vd_lbl_fs")
        _fsCombo = WpfControlKit.MakeComboBox(L("vd_lbl_fs"), editable:=False, width:=120)
        _fsCombo.Items.Add("ntfs")
        _fsCombo.Items.Add("exfat")
        _fsCombo.SelectedIndex = 0
        AddHandler _fsCombo.SelectionChanged, Sub() OnChanged()
        _fsRow.Children.Add(_fsLabel)
        _fsRow.Children.Add(_fsCombo)

        _roCheck = NewCheck("vd_opt_ro")

        _letterRow = NewRow()
        _letterLabel = NewLabel("vd_lbl_letter")
        _letterCombo = WpfControlKit.MakeComboBox(L("vd_lbl_letter"), editable:=False, width:=160)
        AddHandler _letterCombo.SelectionChanged, Sub() OnChanged()
        _letterRow.Children.Add(_letterLabel)
        _letterRow.Children.Add(_letterCombo)

        _forceCheck = NewCheck("vd_opt_force")
        _nosaveCheck = NewCheck("vd_opt_nosave")
        _wipeCheck = NewCheck("vd_opt_wipe")

        _exportRow = NewRow(vertical:=True)
        _exportRaw = NewRadio("vd_export_raw", "vd_export")
        _exportVhd = NewRadio("vd_export_vhd", "vd_export")
        _exportRow.Children.Add(NewLabel("vd_lbl_export_form"))
        _exportRow.Children.Add(_exportRaw)
        _exportRow.Children.Add(_exportVhd)

        _destRow = New Grid() With {.Margin = New Thickness(0, 2, 0, 4)}
        _destRow.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        _destRow.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        _destRow.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        _destLabel = NewLabel("vd_lbl_dest")
        _destBox = WpfControlKit.MakeTextBox(L("vd_lbl_dest"))
        _destBox.Margin = New Thickness(0, 2, 8, 2)
        AddHandler _destBox.TextChanged, Sub() OnChanged()
        _destBrowseBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_browse_file"), "action.choose-file", Nothing, New Thickness(0, 2, 0, 2))
        AddHandler _destBrowseBtn.Click, AddressOf BrowseDest_Click
        Grid.SetColumn(_destLabel, 0)
        Grid.SetColumn(_destBox, 1)
        Grid.SetColumn(_destBrowseBtn, 2)
        _destRow.Children.Add(_destLabel)
        _destRow.Children.Add(_destBox)
        _destRow.Children.Add(_destBrowseBtn)

        _nopassCheck = NewCheck("vd_opt_nopass")
        _nopassNotice = NewNote("Warning")
        _nopassNotice.FontWeight = FontWeights.SemiBold

        _autoRow = NewRow(vertical:=True)
        _autoOnRadio = NewRadio("vd_auto_on", "vd_auto")
        _autoOffRadio = NewRadio("vd_auto_off", "vd_auto")
        _autoRow.Children.Add(_autoOnRadio)
        _autoRow.Children.Add(_autoOffRadio)

        _nameRow = NewRow(vertical:=True)
        _rememberRadio = NewRadio("vd_remember", "vd_name_mode")
        _forgetRadio = NewRadio("vd_forget", "vd_name_mode")
        Dim nameInner = NewRow()
        _nameLabel = NewLabel("vd_lbl_name")
        _nameBox = NewBox("vd_lbl_name", 180)
        nameInner.Children.Add(_nameLabel)
        nameInner.Children.Add(_nameBox)
        _nameRow.Children.Add(_rememberRadio)
        _nameRow.Children.Add(nameInner)
        _nameRow.Children.Add(_forgetRadio)

        _listRow = NewRow(vertical:=True)
        _listRadio = NewRadio("vd_list_registered", "vd_list_mode")
        _statusRadio = NewRadio("vd_list_mounted", "vd_list_mode")
        _listRow.Children.Add(_listRadio)
        _listRow.Children.Add(_statusRadio)

        BuildCredentialBlock()

        _confirmRow = NewRow(vertical:=True)
        _confirmRow.Margin = New Thickness(0, 6, 0, 0)
        _confirmLabel = NewLabel("vd_confirm_format")
        _confirmLabel.FontWeight = FontWeights.SemiBold
        _confirmLabel.VerticalAlignment = VerticalAlignment.Top
        _confirmLabel.Margin = New Thickness(0, 2, 0, 4)
        _confirmLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key("DangerInk"))
        _confirmBox = NewBox("vd_confirm_format", 130)
        _confirmBox.Margin = New Thickness(0, 2, 0, 4)
        _confirmRow.Children.Add(_confirmLabel)
        _confirmRow.Children.Add(_confirmBox)

        For Each el As UIElement In New UIElement() {
            _factsLabel, _sizeRow, _profileRow, _labelRow, _fsRow, _roCheck, _letterRow,
            _forceCheck, _nosaveCheck, _wipeCheck, _exportRow, _destRow, _nopassCheck, _nopassNotice,
            _autoRow, _nameRow, _listRow, _credBlock, _noteLabel, _elevationLabel, _confirmRow
        }
            Children.Add(el)
        Next
    End Sub

    Private Sub BuildCredentialBlock()
        _credBlock = NewRow(vertical:=True)
        _credBlock.Margin = New Thickness(0, 6, 0, 2)

        _credLabel = NewLabel("shell_lbl_password")
        _credPair = New SecretPairControl(L("shell_lbl_password"), 300)
        _credPair.Host.HorizontalAlignment = HorizontalAlignment.Left
        _credPair.Host.Margin = New Thickness(0, 2, 0, 4)
        AddHandler _credPair.TextChanged, Sub() OnChanged()

        _credShowCheck = WpfControlKit.MakeCheckBox(L("shell_cred_show"), New Thickness(0, 2, 0, 4))
        AddHandler _credShowCheck.Checked, Sub() ToggleReveal(True)
        AddHandler _credShowCheck.Unchecked, Sub() ToggleReveal(False)

        _credConfirmLabel = NewLabel("shell_cred_confirm")
        _credConfirmPair = New SecretPairControl(L("shell_cred_confirm"), 300)
        _credConfirmPair.Host.HorizontalAlignment = HorizontalAlignment.Left
        _credConfirmPair.Host.Margin = New Thickness(0, 2, 0, 4)
        AddHandler _credConfirmPair.TextChanged, Sub() OnChanged()

        _newCredLabel = NewLabel("vd_lbl_new_password")
        _newCredPair = New SecretPairControl(L("vd_lbl_new_password"), 300)
        _newCredPair.Host.HorizontalAlignment = HorizontalAlignment.Left
        _newCredPair.Host.Margin = New Thickness(0, 2, 0, 4)
        AddHandler _newCredPair.TextChanged, Sub() OnChanged()

        _newCredConfirmLabel = NewLabel("vd_lbl_new_password_again")
        _newCredConfirmPair = New SecretPairControl(L("vd_lbl_new_password_again"), 300)
        _newCredConfirmPair.Host.HorizontalAlignment = HorizontalAlignment.Left
        _newCredConfirmPair.Host.Margin = New Thickness(0, 2, 0, 4)
        AddHandler _newCredConfirmPair.TextChanged, Sub() OnChanged()

        _credNotice = NewNote("Warning")
        _credNotice.FontWeight = FontWeights.SemiBold
        _credHint = NewNote("TextMuted")
        _credHint.Text = L("shell_cred_out_of_sight")

        For Each el As UIElement In New UIElement() {
            _credLabel, _credPair.Host, _credConfirmLabel, _credConfirmPair.Host,
            _newCredLabel, _newCredPair.Host, _newCredConfirmLabel, _newCredConfirmPair.Host,
            _credShowCheck, _credNotice, _credHint
        }
            _credBlock.Children.Add(el)
        Next
    End Sub

    Private Sub ToggleReveal(show As Boolean)
        _credPair.Revealed = show
        _credConfirmPair.Revealed = show
        _newCredPair.Revealed = show
        _newCredConfirmPair.Revealed = show
    End Sub

    Public Sub Configure(verbOfJob As String)
        _suspendEvents = True
        _verb = If(verbOfJob, "")

        _sizeRow.Visibility = Vis(_verb = "new" OrElse _verb = "grow")
        _sizeLabel.Text = If(_verb = "grow", L("vd_lbl_new_size"), L("vd_lbl_size"))
        AutomationProperties.SetName(_sizeBox, _sizeLabel.Text)
        _profileRow.Visibility = Vis(_verb = "new")
        _labelRow.Visibility = Vis(_verb = "new" OrElse _verb = "format")
        _fsRow.Visibility = Vis(_verb = "format")
        _roCheck.Visibility = Vis(_verb = "mount")
        _letterRow.Visibility = Vis(_verb = "mount")
        _forceCheck.Visibility = Vis(_verb = "unmount")
        _nosaveCheck.Visibility = Vis(_verb = "unmount")
        _wipeCheck.Visibility = Vis(_verb = "destroy")
        _exportRow.Visibility = Vis(_verb = "export")
        _destRow.Visibility = Vis(_verb = "export" OrElse _verb = "seal" OrElse _verb = "clone")
        _nopassCheck.Visibility = Vis(_verb = "seal" OrElse _verb = "clone")
        _autoRow.Visibility = Vis(_verb = "auto")
        _nameRow.Visibility = Vis(_verb = "add")
        _listRow.Visibility = Vis(_verb = "list")
        _elevationLabel.Visibility = Vis(DiskCommands.NeedsTransport(_verb))
        _elevationLabel.Text = If(_verb = "auto", L("vd_auto_elevation_note"), L("vd_elevation_note"))

        _credLabel.Text = If(_verb = "pass", L("vd_lbl_old_password"), L("shell_lbl_password"))
        _credPair.UpdateAccessibleName(_credLabel.Text)
        _credConfirmLabel.Visibility = Vis(_verb = "new")
        _credConfirmPair.Host.Visibility = Vis(_verb = "new")
        _newCredLabel.Visibility = Vis(_verb = "pass")
        _newCredPair.Host.Visibility = Vis(_verb = "pass")
        _newCredConfirmLabel.Visibility = Vis(_verb = "pass")
        _newCredConfirmPair.Host.Visibility = Vis(_verb = "pass")

        If _verb = "mount" Then FillLetters()

        _suspendEvents = False
        RefreshState()
    End Sub

    Public Sub Reset()
        _suspendEvents = True
        _knownFacts = Nothing
        _factsChecking = False
        For Each b In New TextBox() {_sizeBox, _volLabelBox, _destBox, _nameBox, _confirmBox}
            b.Text = ""
        Next
        For Each sp In New SecretPairControl() {_credPair, _credConfirmPair, _newCredPair, _newCredConfirmPair}
            sp.Text = ""
        Next
        For Each c In New CheckBox() {_roCheck, _forceCheck, _nosaveCheck, _wipeCheck, _nopassCheck, _credShowCheck}
            c.IsChecked = False
        Next
        ToggleReveal(False)
        _profilePlain.IsChecked = True
        _exportRaw.IsChecked = True
        _autoOnRadio.IsChecked = True
        _rememberRadio.IsChecked = True
        _listRadio.IsChecked = True
        _fsCombo.SelectedIndex = 0
        If _letterCombo.Items.Count > 0 Then _letterCombo.SelectedIndex = 0
        _suspendEvents = False
        RefreshState()
    End Sub

    Public Sub ApplyPreset(preset As String)
        Select Case If(preset, "")
            Case "off" : _autoOffRadio.IsChecked = True
            Case "ro" : _roCheck.IsChecked = True
            Case "mounted" : _statusRadio.IsChecked = True
        End Select
    End Sub

    Private Sub FillLetters()
        Dim keep = If(_letterCombo.SelectedIndex > 0, CStr(_letterCombo.SelectedItem), "")
        _letterCombo.Items.Clear()
        _letterCombo.Items.Add(L("vd_letter_auto"))
        Dim used As New HashSet(Of Char)()
        Try
            For Each d In DriveInfo.GetDrives()
                If d.Name.Length > 0 Then used.Add(Char.ToUpperInvariant(d.Name(0)))
            Next
        Catch ex As Exception
            ShellLog.Write("list drive letters", ex)
        End Try
        For c = AscW("D"c) To AscW("Z"c)
            Dim ch = ChrW(c)
            If Not used.Contains(ch) Then _letterCombo.Items.Add(ch & ":")
        Next
        Dim at = If(keep = "", 0, _letterCombo.Items.IndexOf(keep))
        _letterCombo.SelectedIndex = Math.Max(0, at)
    End Sub

    Public Sub ClearFacts()
        _knownFacts = Nothing
        _factsChecking = False
        RefreshState()
    End Sub

    Public Sub SetFactsChecking(path As String)
        _knownFacts = ContainerFacts.Unknown(path)
        _factsChecking = True
        RefreshState()
    End Sub

    Public Sub SetFacts(f As ContainerFacts)
        _knownFacts = f
        _factsChecking = False
        RefreshState()
    End Sub

    Public ReadOnly Property Facts As ContainerFacts
        Get
            Return _knownFacts
        End Get
    End Property

    Private ReadOnly Property Protection As DiskProtection
        Get
            If _knownFacts Is Nothing OrElse Not _knownFacts.Read Then Return DiskProtection.Unknown
            Return _knownFacts.Protection
        End Get
    End Property

    Private Function FactsText() As String
        If _knownFacts Is Nothing Then Return ""
        If _factsChecking Then Return L("vd_facts_checking")
        If Not _knownFacts.Read Then Return L("vd_facts_unknown")
        Dim lines As New List(Of String)()
        lines.Add(If(_knownFacts.Protection = DiskProtection.Obfuscated, L("vd_facts_obfuscated"), L("vd_facts_encrypted")))
        If _knownFacts.Profile <> "" Then lines.Add(Localization.Format(L("vd_facts_profile_fmt"), _knownFacts.Profile))
        If _knownFacts.IsMounted Then
            lines.Add(Localization.Format(L("vd_facts_mounted_fmt"), _knownFacts.MountedLetter))
        ElseIf _knownFacts.Clean.HasValue AndAlso Not _knownFacts.Clean.Value Then
            Dim key = If(_verb = "grow" OrElse _verb = "compact", "vd_facts_unclean_writer_fmt", "vd_facts_unclean_fmt")
            lines.Add(Localization.Format(L(key), If(_knownFacts.LastGoodSave = "", "-", _knownFacts.LastGoodSave)))
        End If
        Return String.Join(Environment.NewLine, lines.ToArray())
    End Function

    Private Function FactsWarn() As Boolean
        If _knownFacts Is Nothing OrElse Not _knownFacts.Read Then Return False
        Return _knownFacts.Protection = DiskProtection.Obfuscated OrElse
               (Not _knownFacts.IsMounted AndAlso _knownFacts.Clean.HasValue AndAlso Not _knownFacts.Clean.Value)
    End Function

    Private Function CredentialShown() As Boolean
        If Not DiskCommands.TakesCredential(_verb) Then Return False
        If _verb = "new" Then Return True
        Return Protection <> DiskProtection.Obfuscated
    End Function

    Public ReadOnly Property Credential As String
        Get
            Return If(CredentialShown(), _credPair.Text, "")
        End Get
    End Property

    Public Function ToOptions() As DiskOptions
        Dim profile = "plain"
        If _profileFast.IsChecked.GetValueOrDefault() Then profile = "fast"
        If _profileRam.IsChecked.GetValueOrDefault() Then profile = "ram"
        If _profileVault.IsChecked.GetValueOrDefault() Then profile = "vault"
        Return New DiskOptions With {
            .Size = _sizeBox.Text,
            .Profile = profile,
            .Label = _volLabelBox.Text,
            .FileSystem = CStr(If(_fsCombo.SelectedItem, "ntfs")),
            .ReadOnly = _roCheck.IsChecked.GetValueOrDefault(),
            .Letter = If(_letterCombo.SelectedIndex > 0, CStr(_letterCombo.SelectedItem), ""),
            .Force = _forceCheck.IsChecked.GetValueOrDefault(),
            .NoSave = _nosaveCheck.IsChecked.GetValueOrDefault(),
            .Wipe = _wipeCheck.IsChecked.GetValueOrDefault(),
            .NoPass = _nopassCheck.IsChecked.GetValueOrDefault(),
            .ExportForm = If(_exportVhd.IsChecked.GetValueOrDefault(), "vhd", "raw"),
            .Dest = ResolvedDest(),
            .AutoOn = _autoOnRadio.IsChecked.GetValueOrDefault(),
            .Remember = _rememberRadio.IsChecked.GetValueOrDefault(),
            .Name = _nameBox.Text,
            .ShowMounted = _statusRadio.IsChecked.GetValueOrDefault(),
            .HasCredential = CredentialShown() AndAlso _credPair.Text <> "",
            .HasNewCredential = (_verb = "pass" AndAlso _newCredPair.Text <> ""),
            .Protection = Protection
        }
    End Function

    Private Function ResolvedDest() As String
        Dim t = _destBox.Text.Trim()
        If t = "" Then Return ""
        Return If(TargetPath.Resolve(t), t)
    End Function

    Public Function EnvironmentForRun() As Dictionary(Of String, String)
        Dim o = ToOptions()
        Dim env As New Dictionary(Of String, String)()
        If o.HasCredential Then env(DiskCommands.CredentialEnvName) = _credPair.Text
        If o.HasNewCredential Then env(DiskCommands.NewCredentialEnvName) = _newCredPair.Text
        Return If(env.Count = 0, Nothing, env)
    End Function

    Public Function IsDestructiveNow(jobIsDestructive As Boolean) As Boolean
        Return jobIsDestructive OrElse (_verb = "unmount" AndAlso _nosaveCheck.IsChecked.GetValueOrDefault())
    End Function

    Public Function ReversibilityNow(ofJob As String) As String
        If _verb = "unmount" AndAlso _nosaveCheck.IsChecked.GetValueOrDefault() Then Return "permanent"
        Return ofJob
    End Function

    Public Function ConfirmWord() As String
        Select Case _verb
            Case "format" : Return FormatWord
            Case "destroy" : Return DestroyWord
            Case "unmount" : Return If(_nosaveCheck.IsChecked.GetValueOrDefault(), DiscardWord, "")
        End Select
        Return ""
    End Function

    Public Function BlockReason(target As String) As String
        Dim t = If(target, "").Trim()

        If _verb = "new" Then
            If Not DiskCommands.IsFddPath(t) Then Return L("vd_need_fdd")
            If FileExistsQuietly(t) Then Return L("vd_new_exists")
        ElseIf DiskCommands.ActsOnContainer(_verb) Then
            Dim letterOk = (_verb = "unmount" AndAlso TargetPath.IsDriveToken(t.TrimEnd("\"c)))
            If Not letterOk AndAlso Not DiskCommands.IsFddPath(t) Then Return L("vd_need_fdd")
        End If

        If DiskCommands.NeedsTransport(_verb) AndAlso PackagingInfo.IsPackaged() Then Return L("vd_packaged")

        If _knownFacts IsNot Nothing AndAlso _knownFacts.Read Then
            If _verb = "mount" AndAlso _knownFacts.IsMounted Then Return Localization.Format(L("vd_block_already_mounted_fmt"), _knownFacts.MountedLetter)
            If DiskCommands.RefusedWhileMounted(_verb) AndAlso _knownFacts.IsMounted Then Return Localization.Format(L("vd_block_mounted_fmt"), _knownFacts.MountedLetter)
            If (_verb = "unmount" OrElse _verb = "save") AndAlso Not _knownFacts.IsMounted Then Return L("vd_block_not_mounted")
            If _verb = "pass" AndAlso _knownFacts.Protection = DiskProtection.Obfuscated Then Return L("vd_block_pass_obfuscated")
        End If

        If _verb = "new" OrElse _verb = "grow" Then
            If Not DiskCommands.IsSize(_sizeBox.Text) Then Return L("vd_need_size")
        End If
        If _verb = "export" OrElse _verb = "seal" OrElse _verb = "clone" Then
            Dim d = _destBox.Text.Trim()
            If d = "" Then Return L("vd_need_dest")
            If TargetPath.Resolve(d) Is Nothing Then Return L("shell_target_not_absolute")
            If (_verb = "seal" OrElse _verb = "clone") AndAlso Not DiskCommands.IsFddPath(d) Then Return L("vd_need_fdd_dest")
            If String.Equals(ResolvedDest(), t, StringComparison.OrdinalIgnoreCase) Then Return L("vd_dest_is_source")
            If FileExistsQuietly(ResolvedDest()) Then Return L("vd_dest_exists")
        End If
        If _verb = "add" AndAlso _rememberRadio.IsChecked.GetValueOrDefault() AndAlso _nameBox.Text.Trim().Contains(" ") Then Return L("vd_name_one_word")

        If _verb = "new" Then
            If _profileVault.IsChecked.GetValueOrDefault() AndAlso _credPair.Text = "" Then Return L("vd_cred_vault_needs")
            If _credPair.Text <> _credConfirmPair.Text Then Return L("shell_cred_mismatch")
        ElseIf _verb = "pass" Then
            If _credPair.Text = "" Then Return L("vd_cred_needed_old")
            If _newCredPair.Text = "" Then Return L("vd_pass_empty_new")
            If _newCredPair.Text <> _newCredConfirmPair.Text Then Return L("shell_cred_mismatch")
        ElseIf DiskCommands.TakesCredential(_verb) AndAlso Protection = DiskProtection.Encrypted AndAlso _credPair.Text = "" Then
            Return L("vd_cred_needed")
        End If

        Dim word = ConfirmWord()
        If word <> "" AndAlso _confirmBox.Text.Trim() <> word Then Return _confirmLabel.Text
        Return ""
    End Function

    Public ReadOnly Property ConfirmPromptText As String
        Get
            Dim word = ConfirmWord()
            If word <> "" AndAlso _confirmBox IsNot Nothing AndAlso _confirmBox.Text.Trim() <> word Then
                Return If(_confirmLabel IsNot Nothing, _confirmLabel.Text, "")
            End If
            Return ""
        End Get
    End Property

    Private Shared Function FileExistsQuietly(path As String) As Boolean
        Try
            Return Not String.IsNullOrEmpty(path) AndAlso (File.Exists(path) OrElse Directory.Exists(path))
        Catch
            Return False
        End Try
    End Function

    Public Sub ForgetConfirmation()
        If _confirmBox IsNot Nothing Then _confirmBox.Text = ""
    End Sub

    Private Sub OnChanged()
        If _suspendEvents Then Return
        RefreshState()
        RaiseEvent Changed()
    End Sub

    Private Sub RefreshState()
        _factsLabel.Text = FactsText()
        _factsLabel.Visibility = Vis(_factsLabel.Text <> "")
        _factsLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(If(FactsWarn(), "WarningInk", "TextPrimary")))

        _noteLabel.Text = L("vd_note_" & If(_verb = "", "list", _verb))
        If _verb = "auto" Then _noteLabel.Text = If(_autoOffRadio.IsChecked.GetValueOrDefault(), L("vd_auto_off_note"), L("vd_auto_on_note"))
        If _verb = "add" Then _noteLabel.Text = If(_forgetRadio.IsChecked.GetValueOrDefault(), L("vd_forget_note"), L("vd_remember_note"))
        If _verb = "export" AndAlso _exportVhd.IsChecked.GetValueOrDefault() Then _noteLabel.Text &= " " & L("vd_export_vhd_note")

        If _profileRam.IsChecked.GetValueOrDefault() Then
            _profileNotice.Text = L("vd_profile_ram_note")
        ElseIf _profileVault.IsChecked.GetValueOrDefault() Then
            _profileNotice.Text = L("vd_profile_vault_note")
        ElseIf _profileFast.IsChecked.GetValueOrDefault() Then
            _profileNotice.Text = L("vd_profile_fast_note")
        Else
            _profileNotice.Text = L("vd_profile_plain_note")
        End If
        _profileNotice.SetResourceReference(TextBlock.ForegroundProperty,
            ThemeResources.Key(If(_profileRam.IsChecked.GetValueOrDefault() OrElse _profileVault.IsChecked.GetValueOrDefault(), "WarningInk", "TextMuted")))

        Dim npVisible = (_nopassCheck.Visibility = Visibility.Visible) AndAlso _nopassCheck.IsChecked.GetValueOrDefault()
        _nopassNotice.Visibility = Vis(npVisible)
        _nopassNotice.Text = L("vd_nopass_note")

        Dim remChecked = _rememberRadio.IsChecked.GetValueOrDefault()
        _nameBox.IsEnabled = remChecked
        _nameLabel.IsEnabled = remChecked

        _credBlock.Visibility = Vis(CredentialShown())
        _credNotice.Text = CredentialNoticeText()
        _credNotice.Visibility = Vis(_credNotice.Text <> "")
        _credNotice.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(If(NoticeWarns(), "WarningInk", "TextMuted")))

        For Each cb In New CheckBox() {_nosaveCheck, _wipeCheck, _forceCheck}
            cb.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key(If(cb.IsChecked.GetValueOrDefault(), "Danger", "TextPrimary")))
        Next

        Dim sizeText = _sizeBox.Text.Trim()
        If sizeText <> "" AndAlso Not DiskCommands.IsSize(sizeText) Then
            _sizeBox.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("Danger"))
        Else
            _sizeBox.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("TextPrimary"))
        End If

        Dim word = ConfirmWord()
        _confirmRow.Visibility = Vis(word <> "")
        Select Case _verb
            Case "format" : _confirmLabel.Text = L("vd_confirm_format")
            Case "destroy" : _confirmLabel.Text = L("vd_confirm_destroy")
            Case Else : _confirmLabel.Text = L("vd_confirm_nosave")
        End Select
        AutomationProperties.SetName(_confirmBox, _confirmLabel.Text)
        If word = "" Then
            _suspendEvents = True
            _confirmBox.Text = ""
            _suspendEvents = False
        End If
    End Sub

    Private Function CredentialNoticeText() As String
        Select Case _verb
            Case "new"
                If _credPair.Text = "" Then Return If(_profileVault.IsChecked.GetValueOrDefault(), L("vd_cred_vault_needs"), L("vd_cred_empty_new"))
                If _credConfirmPair.Text <> _credPair.Text Then Return L("shell_cred_mismatch")
                If _credPair.Text.Length < ShortPassword Then Return L("shell_cred_short")
                Return L("vd_cred_ok_new")
            Case "pass"
                If _newCredPair.Text = "" Then Return L("vd_pass_empty_new")
                If _newCredConfirmPair.Text <> _newCredPair.Text Then Return L("shell_cred_mismatch")
                If _newCredPair.Text.Length < ShortPassword Then Return L("shell_cred_short")
                Return L("vd_pass_ok")
        End Select
        If _credPair.Text <> "" Then Return ""
        Return If(Protection = DiskProtection.Encrypted, L("vd_cred_needed"), L("vd_cred_unknown"))
    End Function

    Private Function NoticeWarns() As Boolean
        Select Case _credNotice.Text
            Case L("vd_cred_ok_new"), L("vd_pass_ok"), L("vd_cred_unknown") : Return False
        End Select
        Return True
    End Function

    Private Sub BrowseDest_Click(sender As Object, e As RoutedEventArgs)
        Dim filter As String
        If _verb = "export" Then
            filter = If(_exportVhd.IsChecked.GetValueOrDefault(),
                        DiskCommands.FileFilter(L("vd_filter_vhd"), "*.vhd", L("vd_filter_all")),
                        DiskCommands.FileFilter(L("vd_filter_img"), "*.img", L("vd_filter_all")))
        Else
            filter = DiskCommands.FileFilter(L("vd_filter_fdd"), "*.fdd", L("vd_filter_all"))
        End If
        Dim picked As String = ""
        If WpfUiHelpers.SaveFile(IntPtr.Zero, L("vd_lbl_dest"), filter, _destBox.Text, picked) Then
            _destBox.Text = picked
        End If
    End Sub

    Private Shared Function Vis(flag As Boolean) As Visibility
        Return If(flag, Visibility.Visible, Visibility.Collapsed)
    End Function

    Public Sub SaveTo(kept As KeptJobInput)
        If kept Is Nothing Then Return
        Dim o = ToOptions()
        kept.DiskSize = o.Size
        kept.DiskProfile = o.Profile
        kept.DiskLabel = o.Label
        kept.DiskFileSystem = o.FileSystem
        kept.DiskReadOnly = o.ReadOnly
        kept.DiskLetter = o.Letter
        kept.DiskExportForm = o.ExportForm
        kept.DiskDest = _destBox.Text
        kept.DiskNoPass = o.NoPass
        kept.DiskAutoOn = o.AutoOn
        kept.DiskRemember = o.Remember
        kept.DiskName = o.Name
        kept.DiskShowMounted = o.ShowMounted
    End Sub

    Public Sub RestoreFrom(kept As KeptJobInput)
        If kept Is Nothing Then Return
        _suspendEvents = True
        _sizeBox.Text = If(kept.DiskSize, "")
        _profilePlain.IsChecked = (kept.DiskProfile = "plain" OrElse String.IsNullOrEmpty(kept.DiskProfile))
        _profileFast.IsChecked = (kept.DiskProfile = "fast")
        _profileRam.IsChecked = (kept.DiskProfile = "ram")
        _profileVault.IsChecked = (kept.DiskProfile = "vault")
        _volLabelBox.Text = If(kept.DiskLabel, "")
        _fsCombo.SelectedIndex = If(kept.DiskFileSystem = "exfat", 1, 0)
        _roCheck.IsChecked = kept.DiskReadOnly
        If Not String.IsNullOrEmpty(kept.DiskLetter) Then
            If Not _letterCombo.Items.Contains(kept.DiskLetter) Then _letterCombo.Items.Add(kept.DiskLetter)
            _letterCombo.SelectedItem = kept.DiskLetter
        End If
        _exportVhd.IsChecked = (kept.DiskExportForm = "vhd")
        _exportRaw.IsChecked = (kept.DiskExportForm <> "vhd")
        _destBox.Text = If(kept.DiskDest, "")
        _nopassCheck.IsChecked = kept.DiskNoPass
        _autoOnRadio.IsChecked = kept.DiskAutoOn
        _autoOffRadio.IsChecked = Not kept.DiskAutoOn
        _rememberRadio.IsChecked = kept.DiskRemember
        _forgetRadio.IsChecked = Not kept.DiskRemember
        _nameBox.Text = If(kept.DiskName, "")
        _statusRadio.IsChecked = kept.DiskShowMounted
        _listRadio.IsChecked = Not kept.DiskShowMounted
        _suspendEvents = False
        RefreshState()
    End Sub

    Friend Sub SetForTest(o As DiskOptions, password As String, newPassword As String, typed As String)
        _suspendEvents = True
        _sizeBox.Text = o.Size
        _profilePlain.IsChecked = (o.Profile = "plain")
        _profileFast.IsChecked = (o.Profile = "fast")
        _profileRam.IsChecked = (o.Profile = "ram")
        _profileVault.IsChecked = (o.Profile = "vault")
        _volLabelBox.Text = o.Label
        _fsCombo.SelectedIndex = If(o.FileSystem = "exfat", 1, 0)
        _roCheck.IsChecked = o.ReadOnly
        If o.Letter <> "" Then
            If Not _letterCombo.Items.Contains(o.Letter) Then _letterCombo.Items.Add(o.Letter)
            _letterCombo.SelectedItem = o.Letter
        ElseIf _letterCombo.Items.Count > 0 Then
            _letterCombo.SelectedIndex = 0
        End If
        _forceCheck.IsChecked = o.Force
        _nosaveCheck.IsChecked = o.NoSave
        _wipeCheck.IsChecked = o.Wipe
        _nopassCheck.IsChecked = o.NoPass
        _exportVhd.IsChecked = (o.ExportForm = "vhd")
        _exportRaw.IsChecked = (o.ExportForm <> "vhd")
        _destBox.Text = o.Dest
        _autoOnRadio.IsChecked = o.AutoOn
        _autoOffRadio.IsChecked = Not o.AutoOn
        _rememberRadio.IsChecked = o.Remember
        _forgetRadio.IsChecked = Not o.Remember
        _nameBox.Text = o.Name
        _statusRadio.IsChecked = o.ShowMounted
        _listRadio.IsChecked = Not o.ShowMounted
        _credPair.Text = If(password, "")
        _credConfirmPair.Text = If(password, "")
        _newCredPair.Text = If(newPassword, "")
        _newCredConfirmPair.Text = If(newPassword, "")
        _confirmBox.Text = If(typed, "")
        _suspendEvents = False
        RefreshState()
        RaiseEvent Changed()
    End Sub

    Friend ReadOnly Property CredentialShownForTest As Boolean
        Get
            Return CredentialShown()
        End Get
    End Property

End Class

' WPF port of filedo_win_vb/DiskPanel.vb DiskResultPanel.
Public NotInheritable Class WpfDiskResultPanel
    Inherits StackPanel

    Public Event JobRequested(key As String, target As String, preset As String)
    Public Event ManagerRequested()

    Private NotInheritable Class DiskTableItem
        Public Property Col1 As String = ""
        Public Property Col2 As String = ""
        Public Property Col3 As String = ""
        Public Property Col4 As String = ""
        Public Property Col5 As String = ""
    End Class

    Private ReadOnly _dict As Dictionary(Of String, String)
    Private ReadOnly _messageLabel As TextBlock
    Private ReadOnly _table As ListView
    Private ReadOnly _buttonRow As WrapPanel
    Private ReadOnly _openDriveBtn As Button
    Private ReadOnly _unmountBtn As Button
    Private ReadOnly _autoOffBtn As Button
    Private ReadOnly _mountNowBtn As Button
    Private ReadOnly _managerBtn As Button

    Private _rows As New List(Of DiskRecord)()
    Private _mountedLetter As String = ""
    Private _createdPath As String = ""
    Private _showingList As Boolean = False
    Private _showingCreated As Boolean = False

    Public Sub New()
        _dict = Localization.GetDict(ShellSettings.Language())
        Orientation = Orientation.Vertical
        Margin = New Thickness(0, 8, 0, 4)
        Visibility = Visibility.Collapsed
        UseLayoutRounding = True

        _messageLabel = WpfControlKit.MakeLabel("", "TextPrimary")
        _messageLabel.Visibility = Visibility.Collapsed

        _table = New ListView() With {
            .Height = 180,
            .Margin = New Thickness(0, 4, 0, 8),
            .Visibility = Visibility.Collapsed,
            .SelectionMode = SelectionMode.Single
        }
        AutomationProperties.SetName(_table, L("vd_table_name"))
        AddHandler _table.SelectionChanged, Sub() UpdateButtons()

        _buttonRow = New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 0, 4)}
        _openDriveBtn = WpfControlKit.MakeGlyphButton(L("vd_btn_open_drive"), "nav.open-external")
        AddHandler _openDriveBtn.Click, AddressOf OpenDrive_Click
        _unmountBtn = WpfControlKit.MakeGlyphButton(L("vd_btn_unmount_row"), "action.unmount-disk")
        AddHandler _unmountBtn.Click, Sub() RequestForSelected("rail_job_vd_unmount", "")
        _autoOffBtn = WpfControlKit.MakeGlyphButton(L("vd_btn_auto_off_row"), "action.auto-mount")
        AddHandler _autoOffBtn.Click, Sub() RequestForSelected("rail_job_vd_auto", "off")
        _mountNowBtn = WpfControlKit.MakeGlyphButton(L("vd_btn_mount_now"), DiskGlyphs.MountDisk, "Accent")
        AddHandler _mountNowBtn.Click, Sub()
                                           If _createdPath <> "" Then RaiseEvent JobRequested("rail_job_vd_mount", _createdPath, "")
                                       End Sub
        _managerBtn = WpfControlKit.MakeGlyphButton(L("vd_mgr_title"), "nav.go-to")
        AddHandler _managerBtn.Click, Sub() RaiseEvent ManagerRequested()

        _buttonRow.Children.Add(_openDriveBtn)
        _buttonRow.Children.Add(_unmountBtn)
        _buttonRow.Children.Add(_autoOffBtn)
        _buttonRow.Children.Add(_mountNowBtn)
        _buttonRow.Children.Add(_managerBtn)

        Children.Add(_messageLabel)
        Children.Add(_table)
        Children.Add(_buttonRow)
    End Sub

    Private Function L(key As String) As String
        Dim v As String = Nothing
        If _dict IsNot Nothing AndAlso _dict.TryGetValue(key, v) Then Return v
        Return key
    End Function

    Public Sub Clear()
        Visibility = Visibility.Collapsed
        _rows.Clear()
        _table.ItemsSource = Nothing
        _table.Visibility = Visibility.Collapsed
        _messageLabel.Visibility = Visibility.Collapsed
        _mountedLetter = ""
        _createdPath = ""
        _showingList = False
        _showingCreated = False
        UpdateButtons()
    End Sub

    Public Sub ShowResult(verb As String, showMounted As Boolean, res As CliRunResult, Optional targetPath As String = "")
        Clear()
        If res Is Nothing Then Return
        Dim output = If(res.Output, "")
        If verb = "list" AndAlso res.ExitCode = 0 Then
            _showingList = True
            Dim problem = ""
            Dim snap = DiskSnapshot.Parse(output, problem)
            If snap IsNot Nothing Then
                _rows = snap.Disks.Where(Function(d) If(showMounted, d.IsMounted, d.Registered)).ToList()
                _rows.Sort(AddressOf DiskStates.DefaultOrder)
            End If
            FillTable(showMounted)
            Dim message = ""
            If snap Is Nothing Then
                message = L(problem)
            ElseIf _rows.Count = 0 Then
                message = L(If(showMounted, "vd_list_none_mounted", "vd_list_none_registered"))
            End If
            _messageLabel.Text = message
            _messageLabel.Visibility = If(message <> "", Visibility.Visible, Visibility.Collapsed)
            _table.Visibility = If(_rows.Count > 0, Visibility.Visible, Visibility.Collapsed)
            Visibility = Visibility.Visible
        ElseIf verb = "mount" AndAlso res.ExitCode = 0 Then
            _mountedLetter = DiskCommands.MountedLetterIn(output)
            Visibility = If(_mountedLetter <> "", Visibility.Visible, Visibility.Collapsed)
        ElseIf verb = "new" AndAlso res.ExitCode = 0 Then
            _showingCreated = True
            _createdPath = If(targetPath, "").Trim()
            Visibility = Visibility.Visible
        End If
        UpdateButtons()
    End Sub

    Private Sub FillTable(showMounted As Boolean)
        Dim gv As New GridView()
        Dim items As New List(Of DiskTableItem)()
        If showMounted Then
            gv.Columns.Add(New GridViewColumn With {.Header = L("vd_col_drive"), .Width = 60, .DisplayMemberBinding = New System.Windows.Data.Binding("Col1")})
            gv.Columns.Add(New GridViewColumn With {.Header = L("vd_col_file"), .Width = 320, .DisplayMemberBinding = New System.Windows.Data.Binding("Col2")})
            gv.Columns.Add(New GridViewColumn With {.Header = L("vd_col_state"), .Width = 340, .DisplayMemberBinding = New System.Windows.Data.Binding("Col3")})
            For Each r In _rows
                items.Add(New DiskTableItem With {.Col1 = r.Letter, .Col2 = r.Path, .Col3 = StateText(r)})
            Next
        Else
            gv.Columns.Add(New GridViewColumn With {.Header = L("vd_col_name"), .Width = 120, .DisplayMemberBinding = New System.Windows.Data.Binding("Col1")})
            gv.Columns.Add(New GridViewColumn With {.Header = L("vd_col_profile"), .Width = 70, .DisplayMemberBinding = New System.Windows.Data.Binding("Col2")})
            gv.Columns.Add(New GridViewColumn With {.Header = L("vd_col_size"), .Width = 80, .DisplayMemberBinding = New System.Windows.Data.Binding("Col3")})
            gv.Columns.Add(New GridViewColumn With {.Header = L("vd_col_file"), .Width = 260, .DisplayMemberBinding = New System.Windows.Data.Binding("Col4")})
            gv.Columns.Add(New GridViewColumn With {.Header = L("vd_col_state"), .Width = 220, .DisplayMemberBinding = New System.Windows.Data.Binding("Col5")})
            For Each r In _rows
                items.Add(New DiskTableItem With {
                    .Col1 = r.Name,
                    .Col2 = r.Profile,
                    .Col3 = If(r.LogicalSize > 0, DiskStates.SizeText(r.LogicalSize), "-"),
                    .Col4 = r.Path,
                    .Col5 = StateText(r)
                })
            Next
        End If
        _table.View = gv
        _table.ItemsSource = items
    End Sub

    Private Function StateText(r As DiskRecord) As String
        Dim text = DiskStates.StateText(r, DiskStates.StateOf(r, ""), "", _dict)
        If r.IsMounted Then text = r.Letter & "  " & text
        If r.AutoMount Then text &= "; " & L("vd_list_auto_on")
        Return text
    End Function

    Private Function SelectedRow() As DiskRecord
        Dim i = _table.SelectedIndex
        Return If(i >= 0 AndAlso i < _rows.Count, _rows(i), Nothing)
    End Function

    Private Sub UpdateButtons()
        Dim r = SelectedRow()
        If _showingList Then
            WpfControlKit.UpdateGlyphButtonText(_openDriveBtn, L("vd_btn_open_drive"))
            _openDriveBtn.Visibility = Visibility.Visible
            _openDriveBtn.IsEnabled = (r IsNot Nothing AndAlso r.Letter <> "")
            _unmountBtn.Visibility = Visibility.Visible
            _unmountBtn.IsEnabled = (r IsNot Nothing AndAlso r.Letter <> "")
            _autoOffBtn.Visibility = Visibility.Visible
            _autoOffBtn.IsEnabled = (r IsNot Nothing AndAlso r.AutoMount AndAlso r.Path <> "")
            _mountNowBtn.Visibility = Visibility.Collapsed
            WpfControlKit.UpdateGlyphButtonText(_managerBtn, L("vd_mgr_title"))
            _managerBtn.Visibility = Visibility.Visible
        ElseIf _showingCreated Then
            _openDriveBtn.Visibility = Visibility.Collapsed
            _unmountBtn.Visibility = Visibility.Collapsed
            _autoOffBtn.Visibility = Visibility.Collapsed
            Dim canMount = (Not PackagingInfo.IsPackaged()) AndAlso _createdPath <> ""
            _mountNowBtn.Visibility = If(canMount, Visibility.Visible, Visibility.Collapsed)
            _mountNowBtn.IsEnabled = canMount
            WpfControlKit.UpdateGlyphButtonText(_managerBtn, L("vd_btn_open_manager"))
            _managerBtn.Visibility = Visibility.Visible
            _managerBtn.IsEnabled = True
        Else
            _openDriveBtn.Visibility = If(_mountedLetter <> "", Visibility.Visible, Visibility.Collapsed)
            _openDriveBtn.IsEnabled = True
            WpfControlKit.UpdateGlyphButtonText(_openDriveBtn, Localization.Format(L("vd_btn_open_drive_fmt"), _mountedLetter))
            _unmountBtn.Visibility = Visibility.Collapsed
            _autoOffBtn.Visibility = Visibility.Collapsed
            _mountNowBtn.Visibility = Visibility.Collapsed
            _managerBtn.Visibility = Visibility.Collapsed
        End If
    End Sub

    Private Sub OpenDrive_Click(sender As Object, e As RoutedEventArgs)
        Dim letter = _mountedLetter
        If _showingList Then
            Dim r = SelectedRow()
            If r Is Nothing Then Return
            letter = r.Letter
        End If
        If letter = "" Then Return
        WpfUiHelpers.OpenFolder(IntPtr.Zero, letter & "\")
    End Sub

    Private Sub RequestForSelected(key As String, preset As String)
        Dim r = SelectedRow()
        If r Is Nothing Then Return
        Dim target = If(key = "rail_job_vd_unmount" AndAlso r.Letter <> "", r.Letter, r.Path)
        RaiseEvent JobRequested(key, target, preset)
    End Sub

    Friend ReadOnly Property RowCountForTest As Integer
        Get
            Return _rows.Count
        End Get
    End Property

    Friend ReadOnly Property OpenDriveTextForTest As String
        Get
            If _openDriveBtn.Visibility <> Visibility.Visible Then Return ""
            Return AutomationProperties.GetName(_openDriveBtn)
        End Get
    End Property

    Friend ReadOnly Property MountNowVisibleForTest As Boolean
        Get
            Return Visibility = Visibility.Visible AndAlso _mountNowBtn.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property ManagerVisibleForTest As Boolean
        Get
            Return Visibility = Visibility.Visible AndAlso _managerBtn.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property CreatedPathForTest As String
        Get
            Return _createdPath
        End Get
    End Property

End Class
