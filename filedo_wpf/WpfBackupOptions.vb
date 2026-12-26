Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Windows
Imports System.Windows.Controls
Imports Sza.UiKit.Theme

' WPF port of filedo_win_vb/BackupOptions.vb: Step 3 of Backup and Restore job pages.
Public NotInheritable Class WpfBackupOptionsPanel
    Inherits StackPanel

    Public Event Changed()

    Private Shared ReadOnly LevelTokens As String() = {"", "0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}
    Private Shared ReadOnly ReservedDeviceNames As String() = {
        "CON", "PRN", "AUX", "NUL",
        "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
        "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9"}

    Private ReadOnly _dict As Dictionary(Of String, String)
    Private _verb As String = ""
    Private _targetIsRoot As Boolean = False
    Private _suspendEvents As Boolean = False

    Private _noteLabel As TextBlock
    Private _levelLabel As TextBlock
    Private _levelCombo As ComboBox
    Private _sealCheck As CheckBox
    Private _keepZipCheck As CheckBox
    Private _skipLinksCheck As CheckBox
    Private _genLabel As TextBlock
    Private _genBox As TextBox
    Private _keepDaysLabel As TextBlock
    Private _keepDaysBox As TextBox
    Private _keepMonthlyCheck As CheckBox
    Private _stemLabel As TextBlock
    Private _stemBox As TextBox
    Private _genNote As TextBlock
    Private _keepDaysNote As TextBlock
    Private _rootCheck As CheckBox
    Private _rootNote As TextBlock
    Private _suffixCheck As CheckBox
    Private _delCheck As CheckBox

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

    Private Sub BuildContent()
        _noteLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _noteLabel.Margin = New Thickness(0, 0, 0, 6)

        _levelLabel = WpfControlKit.MakeLabel(L("shell_bk_level"))
        _levelCombo = WpfControlKit.MakeComboBox(L("shell_bk_level"), editable:=False)
        _levelCombo.MinWidth = 360
        _levelCombo.HorizontalAlignment = HorizontalAlignment.Left
        _levelCombo.Margin = New Thickness(0, 0, 0, 6)
        For Each token In LevelTokens
            _levelCombo.Items.Add(LevelCaption(token))
        Next
        _levelCombo.SelectedIndex = 0
        AddHandler _levelCombo.SelectionChanged, Sub() Raise()

        _sealCheck = NewCheck("shell_bk_sec")
        _keepZipCheck = NewCheck("shell_bk_keep_zip")
        _keepZipCheck.Margin = New Thickness(18, 2, 0, 2)
        _skipLinksCheck = NewCheck("shell_bk_skip_links")

        _genLabel = WpfControlKit.MakeLabel(L("shell_bk_gen"))
        _genLabel.Margin = New Thickness(0, 6, 0, 2)
        _genBox = WpfControlKit.MakeTextBox(L("shell_bk_gen"), 100)
        _genBox.HorizontalAlignment = HorizontalAlignment.Left
        AddHandler _genBox.TextChanged, Sub() Raise()

        _keepDaysLabel = WpfControlKit.MakeLabel(L("shell_bk_keep_days"))
        _keepDaysLabel.Margin = New Thickness(0, 6, 0, 2)
        _keepDaysBox = WpfControlKit.MakeTextBox(L("shell_bk_keep_days"), 100)
        _keepDaysBox.HorizontalAlignment = HorizontalAlignment.Left
        AddHandler _keepDaysBox.TextChanged, Sub() Raise()

        _keepMonthlyCheck = NewCheck("shell_bk_keep_monthly")
        _keepMonthlyCheck.Margin = New Thickness(18, 2, 0, 2)

        _stemLabel = WpfControlKit.MakeLabel(L("shell_bk_stem"))
        _stemLabel.Margin = New Thickness(0, 4, 0, 2)
        _stemBox = WpfControlKit.MakeTextBox(L("shell_bk_stem"), 320)
        _stemBox.HorizontalAlignment = HorizontalAlignment.Left
        AddHandler _stemBox.TextChanged, Sub() Raise()

        _genNote = WpfControlKit.MakeLabel(L("shell_bk_gen_note"), "TextMuted")
        _keepDaysNote = WpfControlKit.MakeLabel(L("shell_bk_keep_days_note"), "TextMuted")

        _rootCheck = NewCheck("shell_bk_root")
        _rootNote = WpfControlKit.MakeLabel(L("shell_bk_root_note"), "Warning")
        _rootNote.Margin = New Thickness(18, 0, 0, 4)

        _suffixCheck = NewCheck("shell_rs_suffix")
        _delCheck = NewCheck("shell_rs_del")

        For Each el As UIElement In New UIElement() {
            _noteLabel, _levelLabel, _levelCombo, _sealCheck, _keepZipCheck, _skipLinksCheck,
            _genLabel, _genBox, _keepDaysLabel, _keepDaysBox, _keepMonthlyCheck,
            _stemLabel, _stemBox, _genNote, _keepDaysNote, _rootCheck, _rootNote,
            _suffixCheck, _delCheck
        }
            Children.Add(el)
        Next
    End Sub

    Private Function LevelCaption(token As String) As String
        Select Case token
            Case "" : Return L("shell_bk_level_auto")
            Case "0", "1", "6", "9" : Return L("shell_bk_level_" & token)
            Case Else : Return token
        End Select
    End Function

    Private Function NewCheck(key As String) As CheckBox
        Dim c = WpfControlKit.MakeCheckBox(L(key), New Thickness(0, 2, 0, 2))
        AddHandler c.Checked, Sub() Raise()
        AddHandler c.Unchecked, Sub() Raise()
        Return c
    End Function

    Private Sub Raise()
        If _suspendEvents Then Return
        ApplyExclusions()
        RaiseEvent Changed()
    End Sub

    Public Sub Configure(newVerb As String)
        _verb = If(newVerb, "")
        Dim backup = (_verb = "backup")
        Dim restore = (_verb = "restore")
        _noteLabel.Text = If(backup, L("shell_bk_note"), If(restore, L("shell_rs_note"), L("shell_bv_note")))
        Dim bVis = If(backup, Visibility.Visible, Visibility.Collapsed)
        Dim rVis = If(restore, Visibility.Visible, Visibility.Collapsed)

        _levelLabel.Visibility = bVis
        _levelCombo.Visibility = bVis
        _sealCheck.Visibility = bVis
        _keepZipCheck.Visibility = bVis
        _skipLinksCheck.Visibility = bVis
        _genLabel.Visibility = bVis
        _genBox.Visibility = bVis
        _keepDaysLabel.Visibility = bVis
        _keepDaysBox.Visibility = bVis
        _keepMonthlyCheck.Visibility = bVis
        _stemLabel.Visibility = bVis
        _stemBox.Visibility = bVis
        _suffixCheck.Visibility = rVis
        _delCheck.Visibility = rVis

        ApplyRootShape()
        ApplyExclusions()
    End Sub

    Public Sub SetTarget(target As String)
        Dim wasRoot = _targetIsRoot
        _targetIsRoot = (_verb = "backup") AndAlso IsRootPath(target)
        If wasRoot AndAlso Not _targetIsRoot Then
            _suspendEvents = True
            _rootCheck.IsChecked = False
            _suspendEvents = False
        End If
        ApplyRootShape()
    End Sub

    Private Sub ApplyRootShape()
        Dim vis = If((_verb = "backup") AndAlso _targetIsRoot, Visibility.Visible, Visibility.Collapsed)
        _rootCheck.Visibility = vis
        _rootNote.Visibility = vis
    End Sub

    Private Sub ApplyExclusions()
        Dim haveSet = SetChosen()
        Dim haveDays = DaysRetentionChosen()
        Dim haveRetention = haveSet OrElse haveDays
        _genLabel.IsEnabled = Not haveDays
        _genBox.IsEnabled = Not haveDays
        _keepDaysLabel.IsEnabled = Not haveSet
        _keepDaysBox.IsEnabled = Not haveSet
        _keepMonthlyCheck.IsEnabled = haveDays
        If Not haveDays AndAlso _keepMonthlyCheck.IsChecked.GetValueOrDefault() Then
            _suspendEvents = True
            _keepMonthlyCheck.IsChecked = False
            _suspendEvents = False
        End If
        Dim sealedNow = _sealCheck.IsChecked.GetValueOrDefault()
        _keepZipCheck.IsEnabled = sealedNow AndAlso Not haveRetention
        If (Not sealedNow OrElse haveRetention) AndAlso _keepZipCheck.IsChecked.GetValueOrDefault() Then
            _suspendEvents = True
            _keepZipCheck.IsChecked = False
            _suspendEvents = False
        End If
        _stemLabel.IsEnabled = haveRetention
        _stemBox.IsEnabled = haveRetention
        _genNote.Visibility = If((_verb = "backup") AndAlso haveSet AndAlso Not haveDays, Visibility.Visible, Visibility.Collapsed)
        _keepDaysNote.Visibility = If((_verb = "backup") AndAlso haveDays AndAlso Not haveSet, Visibility.Visible, Visibility.Collapsed)
        If _verb = "backup" Then
            If haveRetention Then
                _noteLabel.Visibility = Visibility.Collapsed
            Else
                _noteLabel.Text = If(sealedNow, L("shell_bk_note_sec"), L("shell_bk_note"))
                _noteLabel.Visibility = Visibility.Visible
            End If
        Else
            _noteLabel.Visibility = Visibility.Visible
        End If

        Dim delNow = _delCheck.IsChecked.GetValueOrDefault()
        If delNow AndAlso Not _suffixCheck.IsChecked.GetValueOrDefault() Then
            _suspendEvents = True
            _suffixCheck.IsChecked = True
            _suspendEvents = False
        End If
        _suffixCheck.IsEnabled = Not delNow

        _delCheck.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key(If(delNow, "Danger", "TextPrimary")))
        _genBox.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key(If(haveSet AndAlso KeepCount() = 0, "Danger", "TextPrimary")))
        _keepDaysBox.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key(If(haveDays AndAlso KeepDaysCount() = 0, "Danger", "TextPrimary")))
        Dim badStem = (haveSet AndAlso Not StemUsable(StemText())) OrElse (haveDays AndAlso Not StemUsableForDays(StemText()))
        _stemBox.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key(If(badStem, "Danger", "TextPrimary")))
    End Sub

    Public Sub Reset()
        _suspendEvents = True
        _levelCombo.SelectedIndex = 0
        _sealCheck.IsChecked = False
        _keepZipCheck.IsChecked = False
        _skipLinksCheck.IsChecked = False
        _genBox.Text = ""
        _keepDaysBox.Text = ""
        _keepMonthlyCheck.IsChecked = False
        _stemBox.Text = ""
        _rootCheck.IsChecked = False
        _suffixCheck.IsChecked = True
        _delCheck.IsChecked = False
        _targetIsRoot = False
        _suspendEvents = False
        ApplyRootShape()
        ApplyExclusions()
    End Sub

    Private Function SetChosen() As Boolean
        Return Not String.IsNullOrWhiteSpace(_genBox.Text)
    End Function

    Private Function DaysRetentionChosen() As Boolean
        Return Not String.IsNullOrWhiteSpace(_keepDaysBox.Text)
    End Function

    Private Shared Function ParseWhole1To999(text As String) As Integer
        Dim n As Integer
        If Integer.TryParse(text.Trim(), NumberStyles.None, CultureInfo.InvariantCulture, n) AndAlso
           n >= 1 AndAlso n <= 999 Then Return n
        Return 0
    End Function

    Private Function KeepCount() As Integer
        Return ParseWhole1To999(_genBox.Text)
    End Function

    Private Function KeepDaysCount() As Integer
        Return ParseWhole1To999(_keepDaysBox.Text)
    End Function

    Private Function StemText() As String
        Return _stemBox.Text.Trim()
    End Function

    Public Shared Function StemUsable(stem As String) As Boolean
        Return StemUsableFor(stem, 4 + 7)
    End Function

    Public Shared Function StemUsableForDays(stem As String) As Boolean
        Return StemUsableFor(stem, 11 + 7)
    End Function

    Private Shared Function StemUsableFor(stem As String, suffixLen As Integer) As Boolean
        If String.IsNullOrEmpty(stem) Then Return True
        If stem = "." OrElse stem = ".." Then Return False
        If stem.EndsWith("."c) OrElse stem.EndsWith(" "c) Then Return False
        If stem.IndexOfAny(New Char() {"<"c, ">"c, ":"c, """"c, "|"c, "?"c, "*"c, "\"c, "/"c}) >= 0 Then Return False
        For Each ch In stem
            If AscW(ch) < &H20 OrElse AscW(ch) = &H7F Then Return False
        Next
        Dim device = stem
        Dim dot = device.IndexOf("."c)
        If dot >= 0 Then device = device.Substring(0, dot)
        If Array.IndexOf(ReservedDeviceNames, device.TrimEnd(" "c).ToUpperInvariant()) >= 0 Then Return False
        Return stem.Length + suffixLen <= 255
    End Function

    Private Shared Function LooksLikeArchive(path As String) As Boolean
        Dim p = path.Trim()
        Return p.EndsWith(".zip", StringComparison.OrdinalIgnoreCase) OrElse
               p.EndsWith(".fd-sec", StringComparison.OrdinalIgnoreCase)
    End Function

    Public ReadOnly Property NumberedSet As Boolean
        Get
            Return _verb = "backup" AndAlso KeepCount() > 0
        End Get
    End Property

    Public ReadOnly Property RetiresBackups As Boolean
        Get
            Return _verb = "backup" AndAlso (KeepCount() > 0 OrElse KeepDaysCount() > 0)
        End Get
    End Property

    Public ReadOnly Property Sealed As Boolean
        Get
            Return _verb = "backup" AndAlso _sealCheck.IsChecked.GetValueOrDefault()
        End Get
    End Property

    Public Function IsDestructiveNow() As Boolean
        Return _verb = "restore" AndAlso _delCheck.IsChecked.GetValueOrDefault()
    End Function

    Public Function BlockReasonKey(target As String, destination As String) As String
        If target = "" Then Return ""
        If _verb = "restore" OrElse _verb = "backup verify" Then
            If Not (target.EndsWith(".zip", StringComparison.OrdinalIgnoreCase) OrElse
                    target.EndsWith(".fd-sec", StringComparison.OrdinalIgnoreCase)) Then Return "shell_rs_need_archive"
            Return ""
        End If
        If SetChosen() AndAlso DaysRetentionChosen() Then Return "shell_bk_retention_conflict"
        If SetChosen() Then
            If KeepCount() = 0 Then Return "shell_bk_gen_range"
            If Not StemUsable(StemText()) Then Return "shell_bk_stem_bad"
            If destination <> "" AndAlso LooksLikeArchive(destination) Then Return "shell_bk_gen_dest"
        End If
        If DaysRetentionChosen() Then
            If KeepDaysCount() = 0 Then Return "shell_bk_keep_days_range"
            If Not StemUsableForDays(StemText()) Then Return "shell_bk_stem_bad"
            If destination <> "" AndAlso LooksLikeArchive(destination) Then Return "shell_bk_keep_days_dest"
        End If
        If Not _targetIsRoot Then Return ""
        If TargetPath.IsSystemVolumeRoot(target) Then Return "shell_bk_system_drive"
        If Not _rootCheck.IsChecked.GetValueOrDefault() Then Return "shell_bk_need_root"
        If destination = "" Then Return "shell_bk_root_needs_dest"
        Return ""
    End Function

    Public Function ToArgs() As List(Of String)
        Dim args As New List(Of String)()
        If _verb = "backup" Then
            Dim level = LevelTokens(Math.Max(_levelCombo.SelectedIndex, 0))
            If level <> "" Then
                args.Add("level")
                args.Add(level)
            End If
            If _sealCheck.IsChecked.GetValueOrDefault() Then args.Add("sec")
            If _sealCheck.IsChecked.GetValueOrDefault() AndAlso _keepZipCheck.IsChecked.GetValueOrDefault() Then args.Add("keep-zip")
            If _targetIsRoot AndAlso _rootCheck.IsChecked.GetValueOrDefault() Then
                args.Add("root")
                args.Add("y")
            End If
            If _skipLinksCheck.IsChecked.GetValueOrDefault() Then args.Add("skip-links")
            Dim keep = KeepCount()
            Dim days = KeepDaysCount()
            If keep > 0 AndAlso days = 0 Then
                args.Add("gen")
                args.Add(keep.ToString(CultureInfo.InvariantCulture))
                Dim stem = StemText()
                If stem <> "" AndAlso StemUsable(stem) Then
                    args.Add("stem")
                    args.Add(stem)
                End If
            ElseIf days > 0 AndAlso keep = 0 Then
                args.Add("keep-days")
                args.Add(days.ToString(CultureInfo.InvariantCulture))
                If _keepMonthlyCheck.IsChecked.GetValueOrDefault() Then args.Add("keep-monthly")
                Dim stem = StemText()
                If stem <> "" AndAlso StemUsableForDays(stem) Then
                    args.Add("stem")
                    args.Add(stem)
                End If
            End If
        ElseIf _verb = "restore" Then
            If _suffixCheck.IsChecked.GetValueOrDefault() Then args.Add("suffix")
            If _delCheck.IsChecked.GetValueOrDefault() Then
                args.Add("del")
                args.Add("y")
            End If
        End If
        Return args
    End Function

    Public Shared Function IsRootPath(path As String) As Boolean
        If String.IsNullOrWhiteSpace(path) Then Return False
        Try
            Dim p = path.Trim()
            If p.Length = 2 AndAlso p(1) = ":"c Then Return True
            Dim root = IO.Path.GetPathRoot(p)
            If String.IsNullOrEmpty(root) Then Return False
            Return String.Equals(root.TrimEnd("\"c, "/"c), p.TrimEnd("\"c, "/"c), StringComparison.OrdinalIgnoreCase)
        Catch
            Return False
        End Try
    End Function

    Public Sub SaveTo(kept As KeptJobInput)
        If kept Is Nothing Then Return
        kept.BackupLevelIndex = Math.Max(0, _levelCombo.SelectedIndex)
        kept.BackupSealed = _sealCheck.IsChecked.GetValueOrDefault()
        kept.BackupKeepZip = _keepZipCheck.IsChecked.GetValueOrDefault()
        kept.BackupSkipLinks = _skipLinksCheck.IsChecked.GetValueOrDefault()
        kept.BackupGen = _genBox.Text
        kept.BackupKeepDays = _keepDaysBox.Text
        kept.BackupKeepMonthly = _keepMonthlyCheck.IsChecked.GetValueOrDefault()
        kept.BackupStem = _stemBox.Text
        kept.BackupRootConsent = _rootCheck.IsChecked.GetValueOrDefault()
        kept.RestoreSuffix = _suffixCheck.IsChecked.GetValueOrDefault()
    End Sub

    Public Sub RestoreFrom(kept As KeptJobInput)
        If kept Is Nothing Then Return
        _suspendEvents = True
        If kept.BackupLevelIndex >= 0 AndAlso kept.BackupLevelIndex < _levelCombo.Items.Count Then
            _levelCombo.SelectedIndex = kept.BackupLevelIndex
        End If
        _sealCheck.IsChecked = kept.BackupSealed
        _keepZipCheck.IsChecked = kept.BackupKeepZip
        _skipLinksCheck.IsChecked = kept.BackupSkipLinks
        _genBox.Text = If(kept.BackupGen, "")
        _keepDaysBox.Text = If(kept.BackupKeepDays, "")
        _keepMonthlyCheck.IsChecked = kept.BackupKeepMonthly
        _stemBox.Text = If(kept.BackupStem, "")
        _rootCheck.IsChecked = kept.BackupRootConsent
        _suffixCheck.IsChecked = kept.RestoreSuffix
        _suspendEvents = False
        ApplyExclusions()
    End Sub

    Friend Sub SetForTest(sealed As Boolean, keepZip As Boolean, level As String, root As Boolean, skipLinks As Boolean,
                          suffix As Boolean, del As Boolean, Optional keep As String = "", Optional stem As String = "",
                          Optional keepDays As String = "", Optional keepMonthly As Boolean = False)
        _suspendEvents = True
        _sealCheck.IsChecked = sealed
        _keepZipCheck.IsChecked = keepZip
        _levelCombo.SelectedIndex = Math.Max(Array.IndexOf(LevelTokens, level), 0)
        _rootCheck.IsChecked = root
        _skipLinksCheck.IsChecked = skipLinks
        _genBox.Text = keep
        _keepDaysBox.Text = keepDays
        _keepMonthlyCheck.IsChecked = keepMonthly
        _stemBox.Text = stem
        _suffixCheck.IsChecked = suffix
        _delCheck.IsChecked = del
        _suspendEvents = False
        Raise()
    End Sub

    Friend ReadOnly Property NoteTextForTest As String
        Get
            If _noteLabel Is Nothing OrElse _noteLabel.Visibility <> Visibility.Visible Then Return ""
            Return If(_noteLabel.Text, "")
        End Get
    End Property

End Class
