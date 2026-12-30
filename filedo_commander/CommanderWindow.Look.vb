Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Shapes
Imports System.Windows.Automation
Imports System.Windows.Interop

' The panel look (FILEDO-0403): the chosen colour scheme, the file colour rules and the two fonts,
' applied to both lists, the F-key bar and the command line. The scheme menu lists every scheme with
' its preview strip; a choice applies at once and is kept in the shared settings. Refused user files
' are listed with their reason; in Windows high contrast the list says Windows' colours are used.
Partial Public NotInheritable Class CommanderWindow

    ' Windows high contrast; the colour lab (FILEDO-0586) turns it on without changing Windows.
    Friend Shared Property HighContrastForTest As Boolean

    Friend Shared ReadOnly Property InHighContrast As Boolean
        Get
            Return HighContrastForTest OrElse SystemParameters.HighContrast
        End Get
    End Property

    Private _schemes As SchemeLibrary
    Private _rules As FileColorRules
    Private _look As PanelScheme

    Friend ReadOnly Property Schemes As SchemeLibrary
        Get
            Return _schemes
        End Get
    End Property

    ' What the panels draw with now (Nothing only when no scheme file could be read).
    Friend ReadOnly Property Look As PanelScheme
        Get
            Return _look
        End Get
    End Property

    Friend ReadOnly Property ChosenSchemeId As String
        Get
            If TwoSchemes Then Return HalfSchemeId(HalfDark)
            Return If(_store.SharedPart.GetString(SchemeLibrary.SchemeSetting), SchemeLibrary.DefaultSchemeId)
        End Get
    End Property

    ' ---- the Look pages (FILEDO-0466) --------------------------------------------------------------

    ' Raised after ApplyLook: the open Look pages read their rows again.
    Friend Event LookChanged As EventHandler

    Private _options As New LookOptions()
    Private _sharedDrives As WrapPanel
    Private _schemeNote As String

    Friend ReadOnly Property Options As LookOptions
        Get
            Return _options
        End Get
    End Property

    ' True when opt-in classic dialog and menu styling is enabled and High Contrast is not active (FILEDO-1527).
    Friend ReadOnly Property UsesClassicDialogs As Boolean
        Get
            Return _options IsNot Nothing AndAlso _options.ClassicDialogs AndAlso Not InHighContrast AndAlso _look IsNot Nothing
        End Get
    End Property

    ' The active panel scheme for classic dialogs, or Nothing when disabled or in High Contrast.
    Friend ReadOnly Property ClassicDialogScheme As PanelScheme
        Get
            Return If(UsesClassicDialogs, _look, Nothing)
        End Get
    End Property

    Friend ReadOnly Property Rules As FileColorRules
        Get
            Return _rules
        End Get
    End Property

    Friend ReadOnly Property ShowsHidden As Boolean
        Get
            Return _showHidden
        End Get
    End Property

    Friend ReadOnly Property SharedDriveBar As WrapPanel
        Get
            Return _sharedDrives
        End Get
    End Property

    ' What the last "Save as" or "Read a colour file" came to, in the window's language.
    Friend ReadOnly Property SchemeNote As String
        Get
            Return _schemeNote
        End Get
    End Property

    ' The half in force now: with two schemes the panels follow Windows while Commander runs (the menus
    ' and dialogs keep the theme the window was built with).
    Private ReadOnly Property HalfDark As Boolean
        Get
            Return ThemePalette.ResolveIsDark(_themeOverride)
        End Get
    End Property

    Private _appliedHalfDark As Boolean
    Private _appliedHighContrast As Boolean

    Private Sub OnUserPreferenceChanged(sender As Object, e As Microsoft.Win32.UserPreferenceChangedEventArgs)
        Dispatcher.BeginInvoke(Sub()
                                   Dim nowDark = HalfDark
                                   If nowDark <> IsDark Then
                                       _isDark = nowDark
                                       _palette = ThemePalette.Build(IsDark, InHighContrast)
                                       ControlLooks.Use(_palette)
                                       ThemePalette.ApplyTitleBar(New WindowInteropHelper(Me).Handle, IsDark)
                                       ApplyLook()
                                   ElseIf TwoSchemes AndAlso nowDark <> _appliedHalfDark Then
                                       ApplyLook()
                                   End If
                               End Sub)
    End Sub

    Friend ReadOnly Property TwoSchemes As Boolean
        Get
            Return _store.SharedPart.GetString(LookOptions.SchemeModeSetting) = "two"
        End Get
    End Property

    ' The scheme of the light or the dark half; the one-scheme choice until the half is set.
    Friend Function HalfSchemeId(dark As Boolean) As String
        Return If(_store.SharedPart.GetString(If(dark, LookOptions.SchemeDarkSetting, LookOptions.SchemeLightSetting)),
                  If(_store.SharedPart.GetString(SchemeLibrary.SchemeSetting), SchemeLibrary.DefaultSchemeId))
    End Function

    Friend ReadOnly Property ChosenScheme As PanelScheme
        Get
            Return If(_schemes.Find(ChosenSchemeId), _schemes.Find(SchemeLibrary.DefaultSchemeId))
        End Get
    End Property

    ' The chosen scheme as it is drawn outside high contrast.
    Friend ReadOnly Property ChosenShown As PanelScheme
        Get
            Return SchemeLibrary.Effective(ChosenScheme, IsDark, False)
        End Get
    End Property

    Friend Sub SetSchemeMode(two As Boolean)
        If two = TwoSchemes Then Return
        Dim shown = ChosenSchemeId
        If two Then
            For Each half In {LookOptions.SchemeLightSetting, LookOptions.SchemeDarkSetting}
                If _store.SharedPart.GetString(half) Is Nothing Then _store.SharedPart.SetString(half, shown)
            Next
        Else
            _store.SharedPart.SetString(SchemeLibrary.SchemeSetting, shown)
        End If
        SetLookText(LookOptions.SchemeModeSetting, If(two, "two", "one"))
    End Sub

    Friend Sub SetLookText(name As String, value As String)
        _store.SharedPart.SetString(name, value)
        KeepLook()
    End Sub

    Friend Sub SetLookFlag(name As String, value As Boolean)
        _store.SharedPart.SetFlag(name, value)
        KeepLook()
    End Sub

    Friend Sub SetLookNumber(name As String, value As Double)
        _store.SharedPart.SetNumber(name, value)
        KeepLook()
    End Sub

    ' Ctrl + wheel over a panel: the next or the previous size of the Settings list, for both panels.
    Friend Sub StepPanelFont(direction As Integer)
        Dim current = Options.FontSize
        Dim wanted = LookOptions.StepFontSize(current, direction)
        If wanted <> current Then SetLookNumber(LookOptions.FontSizeSetting, wanted)
    End Sub

    Friend Sub SetRule(ruleId As String, value As Boolean)
        _rules.SetOn(ruleId, value)
        _rules.Write(_store.SharedPart)
        KeepLook()
    End Sub

    ' The rule list was edited on the File colours page (FILEDO-1542): kept, and the panels show it at once.
    Friend Sub KeepRules()
        _rules.Write(_store.SharedPart)
        KeepLook()
    End Sub

    Friend Sub SetTcRulesEverywhere(value As Boolean)
        _store.SharedPart.SetFlag(TcTakeover.RulesEverywhereSetting, value)
        KeepLook()
    End Sub

    Private Sub KeepLook()
        SaveShared()
        ApplyLook()
    End Sub

    ' A copy of the chosen scheme as the user's own, chosen at once.
    Friend Function SaveAsMyScheme() As String
        Dim source = ChosenScheme
        If source Is Nothing Then Return Nothing
        Dim problem As String = Nothing
        Dim baseId = If(source.Origin = "user", If(SchemeEditor.BaseOf(source), source.Id), source.Id)
        Dim original = If(_schemes.Find(baseId), source)
        Dim name = If(original.Origin = "user", original.Name, String.Format(CommanderText.T("look.myScheme", LanguageCode), original.Name))
        Dim id = SchemeEditor.SaveAs(SchemeLibrary.UserFolder(_store), ChosenShown, baseId, name, problem)
        If id Is Nothing Then
            _schemeNote = String.Format(CommanderText.T("colours.saveFailed", LanguageCode), problem)
            RaiseEvent LookChanged(Me, EventArgs.Empty)
            Return Nothing
        End If
        UseNewScheme(id)
        Return id
    End Function

    Friend Function ExportCurrentScheme(path As String) As Boolean
        Dim problem As String = Nothing
        If Not SchemeEditor.ExportScheme(ChosenScheme, IsDark, path, problem) Then
            _schemeNote = String.Format(CommanderText.T("colours.saveFailed", LanguageCode), problem)
            RaiseEvent LookChanged(Me, EventArgs.Empty)
            Return False
        End If
        _schemeNote = String.Format(CommanderText.T("colours.exported", LanguageCode), path)
        RaiseEvent LookChanged(Me, EventArgs.Empty)
        Return True
    End Function

    Friend Function ImportSchemeFile(path As String) As String
        Dim problem As String = Nothing
        Dim id = SchemeEditor.ImportScheme(path, SchemeLibrary.UserFolder(_store), problem)
        If id Is Nothing Then
            _schemeNote = String.Format(CommanderText.T("colours.readFailed", LanguageCode), problem)
            RaiseEvent LookChanged(Me, EventArgs.Empty)
            Return Nothing
        End If
        UseNewScheme(id)
        Return id
    End Function

    Friend Function ReadFarColours(path As String) As String
        Dim problem As String = Nothing
        Dim id = SchemeEditor.ReadFarFile(path, SchemeLibrary.UserFolder(_store), CommanderText.T("look.farScheme", LanguageCode), problem)
        If id Is Nothing Then
            _schemeNote = String.Format(CommanderText.T("colours.readFailed", LanguageCode), problem)
            RaiseEvent LookChanged(Me, EventArgs.Empty)
            Return Nothing
        End If
        UseNewScheme(id)
        Return id
    End Function

    Friend Function ReadTcColours(path As String) As Boolean
        Dim problem As String = Nothing
        Dim ids = SchemeEditor.ReadTcFile(path, SchemeLibrary.UserFolder(_store), CommanderText.T("look.tcScheme", LanguageCode), problem)
        If ids Is Nothing Then
            _schemeNote = String.Format(CommanderText.T("colours.readFailed", LanguageCode), problem)
            RaiseEvent LookChanged(Me, EventArgs.Empty)
            Return False
        End If
        If ids(0) IsNot Nothing AndAlso ids(1) IsNot Nothing Then
            _store.SharedPart.SetString(LookOptions.SchemeLightSetting, ids(0))
            _store.SharedPart.SetString(LookOptions.SchemeDarkSetting, ids(1))
            _store.SharedPart.SetString(LookOptions.SchemeModeSetting, "two")
            _schemes = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, SchemeLibrary.UserFolder(_store))
            KeepLook()
            _schemeNote = String.Format(CommanderText.T("colours.saved", LanguageCode), ChosenScheme.Name)
            RaiseEvent LookChanged(Me, EventArgs.Empty)
        Else
            UseNewScheme(If(ids(0), ids(1)))
        End If
        Return True
    End Function

    Private Sub UseNewScheme(id As String)
        _schemes = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, SchemeLibrary.UserFolder(_store))
        ChooseScheme(id)
        _schemeNote = String.Format(CommanderText.T("colours.saved", LanguageCode), ChosenScheme.Name)
        RaiseEvent LookChanged(Me, EventArgs.Empty)
    End Sub

    Friend Function EditColor(role As String, c As Color) As Boolean
        Dim problem As String = Nothing
        Return AfterEdit(SchemeEditor.SetColor(ChosenScheme, role, c, problem), problem)
    End Function

    Friend Function ClearColor(role As String) As Boolean
        Dim problem As String = Nothing
        Return AfterEdit(SchemeEditor.ClearColor(ChosenScheme, role, problem), problem)
    End Function

    Friend Function EditCursorStyle(frame As Boolean) As Boolean
        Dim problem As String = Nothing
        Return AfterEdit(SchemeEditor.SetCursorStyle(ChosenScheme, frame, problem), problem)
    End Function

    Private Function AfterEdit(done As Boolean, problem As String) As Boolean
        If done Then
            _schemeNote = Nothing
            LoadLook()
        Else
            _schemeNote = String.Format(CommanderText.T("colours.saveFailed", LanguageCode), problem)
            RaiseEvent LookChanged(Me, EventArgs.Empty)
        End If
        Return done
    End Function

    ' ---- "Why this colour?" ------------------------------------------------------------------------

    ' The rule that paints the file under the cursor, or Nothing.
    Friend Function PaintingRule() As String
        If _rules Is Nothing Then Return Nothing
        Return _rules.Classify(ActiveHost.View.List.CursorItem, DateTime.Now, _look, AddressOf ActiveHost.View.List.CustomCellValue, ColumnRegistry)
    End Function

    Friend Sub ShowWhyColour()
        Dim rule = PaintingRule()
        If rule Is Nothing Then Return
        If rule.StartsWith(TcColorRules.RolePrefix, StringComparison.Ordinal) Then rule = "tc"
        OpenSettings(SettingsPageFileColours.PageId, SettingsPageFileColours.RowId(rule))
    End Sub

    ' ---- the layout parts ---------------------------------------------------------------------------

    Private Sub ApplyParts()
        MenuBar.Visibility = If(_options.ShowMenu, Visibility.Visible, Visibility.Collapsed)
        MenuBar.FontFamily = FontFamily
        FitMenuBar()
        ShowCommandLinePart()
        FKeyBar.Visibility = If(_options.ShowFKeys, Visibility.Visible, Visibility.Collapsed)
        ShowBottomRow()
        If _strip IsNot Nothing Then PaintStrip()
        _sharedDrives.Visibility = If(_options.DriveBar = "shared", Visibility.Visible, Visibility.Collapsed)
        For Each b In _sharedDrives.Children.OfType(Of Button)()
            b.BorderThickness = New Thickness(If(_options.Flat, 0, 1))
        Next
    End Sub

    ' A hidden command line still shows while it holds text, so nothing typed goes unseen.
    Private Sub ShowCommandLinePart()
        CommandLine.Visibility = If(_options.ShowCommandLine OrElse CommandLine.Text.Length > 0, Visibility.Visible, Visibility.Collapsed)
        _commandRow.Visibility = CommandLine.Visibility
        ' FILEDO-0805: the hint sits in the line exactly while it holds nothing to read.
        CommandHint.Visibility = If(CommandLine.Text.Length = 0, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Friend Sub SetSharedDrives(drives As List(Of DriveEntry))
        Dim focusedName As String = Nothing
        If _sharedDrives.IsKeyboardFocusWithin Then
            Dim focused = TryCast(Keyboard.FocusedElement, Button)
            If focused IsNot Nothing AndAlso ReferenceEquals(focused.Parent, _sharedDrives) Then
                focusedName = AutomationProperties.GetName(focused)
            End If
        End If
        _sharedDrives.Children.Clear()
        Dim culture = CultureFor(LanguageCode)
        For Each d In If(drives, New List(Of DriveEntry)())
            Dim entry = d
            Dim description = entry.Describe(LanguageCode, culture)
            Dim b As New PanelDriveButton(selectable:=True) With {
                .DriveRoot = entry.Root,
                .Content = New TextBlock() With {.Text = If(entry.Caption, entry.Letter.TrimEnd(":"c)), .VerticalAlignment = VerticalAlignment.Center},
                .Padding = New Thickness(4, 0, 4, 0), .Focusable = False,
                .Background = Role("Control"), .Foreground = Role(If(entry.Ready, "TextPrimary", "TextMuted")),
                .BorderBrush = Role("Border"), .Tag = entry.Root, .ToolTip = description,
                .BorderThickness = New Thickness(If(_options.Flat, 0, 1))
            }
            AutomationProperties.SetName(b, PanelHost.DriveButtonName(entry, LanguageCode))
            AutomationProperties.SetHelpText(b, description)
            AddHandler b.Click, Sub()
                                    ActiveHost.GoToDrive(entry.Root)
                                    FocusPanel(ActiveHost)
                                End Sub
            _sharedDrives.Children.Add(b)
        Next
        MarkSharedDrive()
        If focusedName IsNot Nothing Then
            Dim all = _sharedDrives.Children.OfType(Of PanelDriveButton)().ToList()
            Dim restore = all.FirstOrDefault(Function(btn) String.Equals(AutomationProperties.GetName(btn), focusedName, StringComparison.Ordinal))
            If restore Is Nothing Then restore = all.FirstOrDefault()
            restore?.FocusTemporarily()
        End If
    End Sub

    ' The drive of the active panel's folder stands out on the shared bar.
    Private Sub MarkSharedDrive()
        If _sharedDrives Is Nothing Then Return
        Dim folder = If(ActiveHost.View.Folder, "")
        Dim root = DriveProbe.RootOf(folder)
        For Each b In _sharedDrives.Children.OfType(Of Button)()
            Dim tagRoot = TryCast(b.Tag, String)
            Dim selected = If(String.IsNullOrEmpty(tagRoot), False,
                              String.Equals(tagRoot, root, StringComparison.OrdinalIgnoreCase) OrElse
                              folder.StartsWith(tagRoot, StringComparison.OrdinalIgnoreCase))
            If TypeOf b Is PanelDriveButton Then DirectCast(b, PanelDriveButton).IsSelected = selected
            If _look IsNot Nothing Then
                b.Background = _look.Brush(If(selected, "cursor.bar", "keybar.surface"))
                b.Foreground = _look.Brush(If(selected, "cursor.text", "keybar.text"))
                b.BorderBrush = _look.Brush("frame")
            Else
                b.Background = Role(If(selected, "SurfaceSelected", "Control"))
                b.Foreground = Role("TextPrimary")
                b.BorderBrush = Role("Border")
            End If
        Next
    End Sub

    Friend Sub LoadLook()
        _schemes = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, SchemeLibrary.UserFolder(_store))
        _rules = FileColorRules.Read(_store.SharedPart)
        SchemePreview.RuleName = Function(id)
                                     Dim entry = _rules?.Model.Find(id)
                                     Return If(entry IsNot Nothing AndAlso entry.Name.Length > 0, entry.Name, id)
                                 End Function
        ApplyLook()
    End Sub

    Friend Sub ApplyLook()
        If InHighContrast <> _appliedHighContrast Then
            _appliedHighContrast = InHighContrast
            _palette = ThemePalette.Build(IsDark, InHighContrast)
            ControlLooks.Use(_palette)
        End If
        _options = LookOptions.Read(_store.SharedPart)
        _appliedHalfDark = HalfDark
        _look = SchemeLibrary.Effective(ChosenScheme, IsDark, InHighContrast)
        If _rules IsNot Nothing Then
            _rules.ColumnRegistry = ColumnRegistry
            _rules.Model.SyncTc(_store.SharedPart)
            Dim useOwn = Not InHighContrast AndAlso
                         (ChosenScheme?.Id = TcTakeover.SchemeId OrElse _store.SharedPart.GetFlag(TcTakeover.RulesEverywhereSetting, False))
            _rules.UseTcFromModel = useOwn
            _rules.Own = Nothing
        End If
        FontFamily = SchemeFonts.Pick(SystemFonts.MessageFontFamily, _options.WindowFont)
        Icons.OwnOnNetwork = _options.IconsOnNetwork
        Dim panelFont = SchemeFonts.Pick(SystemFonts.MessageFontFamily,
                                         _store.SharedPart.GetString(SchemeLibrary.PanelFontSetting), _look?.PanelFont)
        Dim monoFont = SchemeFonts.Pick(SystemFonts.MessageFontFamily,
                                        _store.SharedPart.GetString(SchemeLibrary.MonoFontSetting), _look?.MonoFont, "Consolas")
        For Each host In {LeftHost, RightHost}
            host.View.List.Rules = _rules
            host.View.List.Scheme = _look
            host.View.List.SetFontFamily(panelFont)
            host.ApplyLook(_options, _look)
            If host.View.List.Items.Count > 0 Then host.View.TriggerColumnFill()
        Next
        ApplyParts()
        Background = If(_look IsNot Nothing, _look.Brush("surface"), Role("SurfaceWindow"))
        StyleMenuBar()
        If TypeOf MenuBar.Parent Is Panel Then
            DirectCast(MenuBar.Parent, Panel).Background = If(_look IsNot Nothing, _look.Brush("header.surface"), Role("SurfaceRaised"))
        End If
        If FileDoButton IsNot Nothing Then
            FileDoButton.Background = If(_look IsNot Nothing, _look.Brush("keybar.surface"), Role("Control"))
            FileDoButton.Foreground = If(_look IsNot Nothing, _look.Brush("keybar.text"), Role("TextPrimary"))
            FileDoButton.BorderBrush = If(_look IsNot Nothing, _look.Brush("frame"), Role("Border"))
        End If
        StyleWindowButtons()
        ApplyReadouts()
        _sharedDrives.Background = If(_look IsNot Nothing, _look.Brush("surface"), Role("SurfaceSunken"))
        MarkSharedDrive()
        ' FILEDO-0939: the Sort to strip follows the scheme too; its slots repaint with it.
        If SortBarPanel IsNot Nothing Then DrawSortBar()
        RefreshBars()
        CommandLine.FontFamily = monoFont
        CommandHint.FontFamily = monoFont
        If _look IsNot Nothing Then
            CommandLine.Background = _look.Brush("cmdline.surface")
            CommandLine.Foreground = _look.Brush("cmdline.text")
            CommandLine.CaretBrush = _look.Brush("cmdline.text")
            CommandPrompt.Foreground = _look.Brush("cmdline.text")
            ' FILEDO-0805: the hint is the line's own text colour at half strength.
            Dim faint = _look.ColorOf("cmdline.text")
            faint.A = CByte(faint.A \ 2)
            Dim faintBrush As New SolidColorBrush(faint)
            faintBrush.Freeze()
            CommandHint.Foreground = faintBrush
        Else
            CommandLine.Background = Role("SurfaceSunken")
            CommandLine.Foreground = Role("TextPrimary")
            CommandPrompt.Foreground = Role("TextPrimary")
            CommandHint.Foreground = Role("TextMuted")
        End If
        If CommandHelpButton IsNot Nothing Then
            CommandHelpButton.BorderThickness = New Thickness(If(_options.Flat, 0, 1))
            If _look IsNot Nothing Then
                CommandHelpButton.Background = _look.Brush("keybar.surface")
                CommandHelpButton.Foreground = _look.Brush("keybar.text")
                CommandHelpButton.BorderBrush = _look.Brush("frame")
            Else
                CommandHelpButton.Background = Role("Control")
                CommandHelpButton.Foreground = Role("TextPrimary")
                CommandHelpButton.BorderBrush = Role("Border")
            End If
        End If
        ApplyHelpCardLook()
        PaintFKeyBar()
        ApplyQuickViewTheme()
        ApplySearchTheme()
        RaiseEvent LookChanged(Me, EventArgs.Empty)
    End Sub

    Friend Sub PaintFKeyBar()
        FKeyBar.Background = If(_look IsNot Nothing, _look.Brush("keybar.surface"), Role("SurfaceRaised"))
        For Each b In FKeyBar.Children.OfType(Of Button)()
            If _look IsNot Nothing Then
                b.Background = _look.Brush("keybar.surface")
                b.Foreground = _look.Brush("keybar.text")
                b.BorderBrush = _look.Brush("frame")
            Else
                b.Background = Role("Control")
                b.Foreground = Role("TextPrimary")
                b.BorderBrush = Role("Border")
            End If
            b.BorderThickness = New Thickness(If(_options.Flat, 0, 1))
        Next
    End Sub

    ' Windows high contrast turned on or off: every scheme gives way to Windows' colours, and back.
    Private Sub OnSystemParameterChanged(sender As Object, e As ComponentModel.PropertyChangedEventArgs)
        If e.PropertyName <> NameOf(SystemParameters.HighContrast) Then Return
        Dispatcher.BeginInvoke(Sub() ApplyLook())
    End Sub

    ' Applies a scheme at once and keeps the choice.
    Friend Sub ChooseScheme(id As String)
        If _schemes.Find(id) Is Nothing Then Return
        _store.SharedPart.SetString(If(Not TwoSchemes, SchemeLibrary.SchemeSetting,
                                       If(HalfDark, LookOptions.SchemeDarkSetting, LookOptions.SchemeLightSetting)), id)
        Try
            _store.SharedPart.Save()
        Catch
            ' A read-only settings folder keeps the choice for this session only.
        End Try
        ApplyLook()
    End Sub

    ' The "Colour scheme" sub-menu, rebuilt each time it opens (a new user file shows at once).
    Friend Function SchemeMenu() As MenuItem
        Dim top As New MenuItem() With {.Header = CommanderText.T("look.schemes", LanguageCode).Replace("_", "__"), .Tag = "look.schemes"}
        SetMenuIcon(top, MenuGlyphs.SchemesMenuGlyph)
        top.Items.Add(New MenuItem())
        AddHandler top.SubmenuOpened, Sub(s, e)
                                          If e.OriginalSource Is top Then FillSchemeMenu(top)
                                      End Sub
        Return top
    End Function

    Private Shared ReadOnly ClassicSchemeIds As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase) From {
        "norton-commander", "volkov-commander", "dos-navigator-light", "dos-navigator-dark", "far-manager"
    }

    Private Shared ReadOnly ModernSchemeIds As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase) From {
        "explorer", "explorer-dark", "total-commander-light", "total-commander-dark", "follow-windows"
    }

    Private Sub FillSchemeMenu(top As MenuItem)
        top.Items.Clear()
        _schemes = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, SchemeLibrary.UserFolder(_store))
        If InHighContrast Then
            top.Items.Add(New MenuItem() With {.Header = CommanderText.T("look.highContrast", LanguageCode), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
        End If
        Dim current = ChosenSchemeId
        Dim makeSchemeItem = Function(scheme As PanelScheme) As MenuItem
                                 Dim s = scheme
                                 Dim shown = SchemeLibrary.Effective(s, IsDark, False)
                                 Dim displayName = FirstStartScreen.LookName(s.Id, s.Name, s.Origin, LanguageCode)
                                 Dim item As New MenuItem() With {
                                     .Header = PreviewHeader(shown, displayName), .IsCheckable = True,
                                     .IsChecked = String.Equals(s.Id, current, StringComparison.OrdinalIgnoreCase),
                                     .Tag = s.Id}
                                 SetMenuIcon(item, MenuGlyphs.ForRole("scheme.item"))
                                 AutomationProperties.SetName(item, displayName)
                                 AddHandler item.Click, Sub() ChooseScheme(s.Id)
                                 Return item
                             End Function

        Dim tail As New List(Of Control)()
        If _schemes.Refused.Count > 0 Then tail.Add(New Separator())
        For Each reason In _schemes.Refused
            tail.Add(New MenuItem() With {.Header = String.Format(CommanderText.T("look.refused", LanguageCode), reason).Replace("_", "__"), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
        Next
        tail.Add(New Separator())
        Dim folderItem As New MenuItem() With {.Header = CommanderText.T("look.userFolder", LanguageCode)}
        SetMenuIcon(folderItem, MenuGlyphs.ForRole("scheme.userFolder"))
        AddHandler folderItem.Click, Sub() OpenUserSchemeFolder()
        tail.Add(folderItem)
        Dim reloadItem As New MenuItem() With {.Header = CommanderText.T("look.reload", LanguageCode)}
        SetMenuIcon(reloadItem, MenuGlyphs.ForRole("scheme.reload"))
        AddHandler reloadItem.Click, Sub() LoadLook()
        tail.Add(reloadItem)

        Dim budget = MenuItemBudget()
        If _schemes.Schemes.Count + 2 <= budget Then
            For Each scheme In _schemes.Schemes
                top.Items.Add(makeSchemeItem(scheme))
            Next
            For Each c In tail
                top.Items.Add(c)
            Next
            Return
        End If

        Dim classicItems As New List(Of MenuItem)()
        Dim modernItems As New List(Of MenuItem)()
        Dim userItems As New List(Of MenuItem)()
        For Each scheme In _schemes.Schemes
            Dim mi = makeSchemeItem(scheme)
            If ClassicSchemeIds.Contains(scheme.Id) Then
                classicItems.Add(mi)
            ElseIf ModernSchemeIds.Contains(scheme.Id) OrElse String.Equals(scheme.Origin, "builtin", StringComparison.OrdinalIgnoreCase) Then
                modernItems.Add(mi)
            Else
                userItems.Add(mi)
            End If
        Next
        Dim schemeGroups As New List(Of MenuItem)()
        If classicItems.Count > 0 Then
            Dim title = CommanderText.T("menu.group.schemesClassic", LanguageCode)
            Dim iconFactory = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.schemesClassic"))
            schemeGroups.Add(MenuGrouping.MakeGroup(title, MenuGrouping.PartitionItems(classicItems, LanguageCode, title, budget, iconFactory).Cast(Of Control)(), iconFactory:=iconFactory))
        End If
        If modernItems.Count > 0 Then
            Dim title = CommanderText.T("menu.group.schemesModern", LanguageCode)
            Dim iconFactory = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.schemesModern"))
            schemeGroups.Add(MenuGrouping.MakeGroup(title, MenuGrouping.PartitionItems(modernItems, LanguageCode, title, budget, iconFactory).Cast(Of Control)(), iconFactory:=iconFactory))
        End If
        If userItems.Count > 0 Then
            Dim title = CommanderText.T("menu.group.schemesUser", LanguageCode)
            Dim iconFactory = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.schemesUser"))
            schemeGroups.Add(MenuGrouping.MakeGroup(title, MenuGrouping.PartitionItems(userItems, LanguageCode, title, budget, iconFactory).Cast(Of Control)(), iconFactory:=iconFactory))
        End If
        MenuGrouping.AppendWithTail(top.Items, schemeGroups, tail, LanguageCode, CommanderText.T("look.schemes", LanguageCode), maxItems:=budget, groupIconFactory:=MenuIconFactory(MenuGlyphs.SchemesMenuGlyph))
    End Sub

    ' A scheme's name after its preview strip: a small sample of its surface with its inks.
    Private Function PreviewHeader(scheme As PanelScheme, name As String) As Object
        Dim row As New StackPanel() With {.Orientation = Orientation.Horizontal}
        If scheme IsNot Nothing Then
            Dim strip As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 8, 0),
                                                .Background = scheme.Brush("surface")}
            For Each c In scheme.PreviewColors()
                strip.Children.Add(New Rectangle() With {.Width = 10, .Height = 12, .Fill = ThemePalette.FrozenBrush(c),
                                                         .Margin = New Thickness(1)})
            Next
            row.Children.Add(New Border() With {.Child = strip, .BorderBrush = Role("Border"), .BorderThickness = New Thickness(1)})
        End If
        row.Children.Add(New TextBlock() With {.Text = name, .VerticalAlignment = VerticalAlignment.Center})
        Return row
    End Function

    Private Sub OpenUserSchemeFolder()
        Dim folder = SchemeLibrary.UserFolder(_store)
        Try
            Directory.CreateDirectory(folder)
            Process.Start(New ProcessStartInfo("explorer.exe", ArgQuoting.EscapeArg(folder)) With {.UseShellExecute = False})
        Catch
            ' Explorer did not start; nothing else to do here.
        End Try
    End Sub

End Class
