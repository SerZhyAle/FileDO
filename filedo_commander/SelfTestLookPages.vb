Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation
Imports System.Windows.Threading

' The self-test rows of the Look pages (FILEDO-0466, run from SelfTestSettings.Run): the four pages
' build inside the Settings window; a scheme, font, row or layout choice reaches the Commander
' window's look at once; a built-in scheme takes no colour and the user's copy does; a Total
' Commander colour file becomes a scheme; "Why this colour?" opens File colours at the painting rule.
Friend Module SelfTestLookPages

    Private ReadOnly PageIds As String() = {"colours", "file-colours", "font-list", "layout"}

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim store As New SettingsStore(Path.Combine(scratch, "look-pages"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        CheckPagesBuild(w)
        CheckSchemes(w, scratch)
        CheckColoursRolesAndReset(w)
        CheckSchemeNamesLanguage(w)
        CheckList(w)
        CheckRowSize(w)
        CheckLayout(w)
        CheckReadouts(w, scratch)
        CheckClassicDialogs(scratch)
        CheckWhyColour(w)
        CommanderSettings.CloseForGood()
        Flush()
        w.Close()
    End Sub

    Private Sub CheckPagesBuild(w As CommanderWindow)
        Dim present = PageIds.Where(Function(id) CommanderSettings.Entry(id) IsNot Nothing AndAlso CommanderSettings.GroupOf(id) = "look").ToList()
        Check("lookpages:in-the-look-group", present.Count = PageIds.Length, String.Join(",", present))
        Dim opened As New List(Of String)()
        For Each id In PageIds
            Dim window = CommanderSettings.Open(w, id)
            Flush()
            If window IsNot Nothing AndAlso window.CurrentPageId = id Then opened.Add(id)
        Next
        Check("lookpages:open-in-window", opened.Count = PageIds.Length, String.Join(",", opened))
    End Sub

    Private Sub CheckSchemes(w As CommanderWindow, scratch As String)
        CommanderSettings.Open(w, "colours")
        Flush()
        w.ChooseScheme("norton-commander")
        Flush()
        Dim hc = SystemParameters.HighContrast
        Check("lookpages:scheme-at-once", hc OrElse w.Look.Id = "norton-commander", w.Look?.Id)
        Dim problem As String = Nothing
        Check("lookpages:builtin-read-only", Not w.EditColor("surface", Colors.Black) AndAlso
              Not Directory.Exists(SchemeLibrary.UserFolder(w.Store)), w.SchemeNote)
        Dim id = w.SaveAsMyScheme()
        Flush()
        Check("lookpages:save-as-my-scheme", id = "my-norton-commander" AndAlso w.ChosenSchemeId = id AndAlso
              w.ChosenScheme.Origin = "user" AndAlso SchemeEditor.BaseOf(w.ChosenScheme) = "norton-commander", If(id, w.SchemeNote))
        Dim wanted = Color.FromRgb(&H10, &H20, &H30)
        Check("lookpages:edit-colour", w.EditColor("surface", wanted) AndAlso (hc OrElse w.LeftView.List.Scheme.ColorOf("surface") = wanted),
              SettingsPageColours.ColourOf(w.ChosenShown, "surface") & " " & w.SchemeNote)
        ' The page's own list follows: the new copy is in it, and the preview follows the pointer.
        Dim chooser = Find(Of SchemeChooser)(CommanderSettings.Current)
        Dim listed = chooser IsNot Nothing AndAlso chooser.List.Items.OfType(Of ListBoxItem)().Any(Function(i) CStr(i.Tag) = id)
        Check("lookpages:list-follows", listed, If(chooser Is Nothing, "no chooser", chooser.List.Items.Count & " rows"))
        If chooser IsNot Nothing Then
            chooser.Point("far-manager")
            Dim pointed = chooser.Preview.Shown?.Id
            chooser.Point(Nothing)
            Check("lookpages:preview-follows-pointer", pointed = "far-manager" AndAlso chooser.Preview.Shown?.Id <> "far-manager" AndAlso
                  w.ChosenSchemeId = id, pointed)
        End If
        Check("lookpages:mark-under-frame", w.EditCursorStyle(True) AndAlso w.EditColor("mark.text", Color.FromRgb(255, 0, 255)) AndAlso
              SettingsPageColours.ColourOf(w.ChosenScheme, "mark.cursor") = "#FF00FF")
        Check("lookpages:panel-cue", w.EditColor("panel.active", Color.FromRgb(255, 0, 0)) AndAlso
              (hc OrElse DirectCast(w.ActiveHost.BorderBrush, SolidColorBrush).Color = Color.FromRgb(255, 0, 0)))
        w.SetSchemeMode(True)
        Dim half = If(w.IsDark, LookOptions.SchemeDarkSetting, LookOptions.SchemeLightSetting)
        w.ChooseScheme("far-manager")
        Check("lookpages:two-halves", w.TwoSchemes AndAlso w.Store.SharedPart.GetString(half) = "far-manager" AndAlso
              w.HalfSchemeId(Not w.IsDark) = id AndAlso w.ChosenSchemeId = "far-manager", w.ChosenSchemeId)
        w.SetSchemeMode(False)
        Check("lookpages:one-look-keeps-shown", Not w.TwoSchemes AndAlso w.ChosenSchemeId = "far-manager", w.ChosenSchemeId)

        Dim tcFile = Path.Combine(scratch, "tc-colours.ini")
        File.WriteAllText(tcFile, "[Colors]" & vbCrLf & "BackColor=0" & vbCrLf & "ForeColor=53760" & vbCrLf & "MarkColor=255" & vbCrLf)
        Dim read = w.ReadTcColours(tcFile)
        Check("lookpages:read-tc-file", read AndAlso w.ChosenSchemeId = "tc-colours" AndAlso
              SettingsPageColours.ColourOf(w.ChosenScheme, "surface") = "#000000" AndAlso
              SettingsPageColours.ColourOf(w.ChosenScheme, "mark.text").StartsWith("#", StringComparison.Ordinal),
              If(w.SchemeNote, w.ChosenSchemeId))
        Dim empty = Path.Combine(scratch, "tc-empty.ini")
        File.WriteAllText(empty, "[Other]" & vbCrLf & "a=1" & vbCrLf)
        Check("lookpages:read-tc-refused", Not w.ReadTcColours(empty) AndAlso w.ChosenSchemeId = "tc-colours", w.SchemeNote)
        w.ChooseScheme(SchemeLibrary.DefaultSchemeId)
        Dim copy = w.SaveAsMyScheme()
        Dim copyName = w.ChosenScheme?.Name
        w.ChooseScheme(SchemeLibrary.DefaultSchemeId)
        Dim second = w.SaveAsMyScheme()
        Check("lookpages:copy-names", copy = "my-follow-windows" AndAlso second = "my-follow-windows-2" AndAlso
              w.ChosenScheme.Name = copyName & " 2", If(second, w.SchemeNote) & " | " & w.ChosenScheme?.Name)
        w.ChooseScheme("tc-colours")
    End Sub

    Private Sub CheckColoursRolesAndReset(w As CommanderWindow)
        Dim ctx As New SettingsContext With {.Host = CommanderSettings.KitHost(w.Store), .Window = Function() w}
        Dim expectedRoles = PanelScheme.RequiredRoles.Concat(PanelScheme.OptionalRoles).ToList()
        Dim missingRoles = expectedRoles.Where(Function(r) Not SettingsPageColours.Roles.Contains(r, StringComparer.Ordinal)).ToList()
        Dim page = DirectCast(CommanderSettingsTransfer.Prepare(CommanderSettings.Entry("colours").Build(ctx)), Sza.UiKit.Model.SettingsPage)
        Dim rowIds = CommanderSettings.AllRows(page).Select(Function(r) r.Id).ToHashSet(StringComparer.Ordinal)
        Dim missingRows = expectedRoles.Where(Function(r) Not rowIds.Contains("colour-" & r.Replace("."c, "-"c))).ToList()
        Check("colours:page-roles-complete", missingRoles.Count = 0 AndAlso missingRows.Count = 0,
              "roles=" & String.Join(",", missingRoles) & " rows=" & String.Join(",", missingRows))

        ' Resetting the colour roles on a user scheme keeps the user scheme active and editable.
        w.ChooseScheme("my-norton-commander")
        Dim isUser = w.ChosenScheme?.Origin = "user"
        Dim baseDef = If(isUser, w.Schemes.Find(SchemeEditor.BaseOf(w.ChosenScheme)), Nothing)
        Dim baseShown = If(baseDef Is Nothing, w.ChosenShown, SchemeLibrary.Effective(baseDef, w.IsDark, False))
        Dim baseSurface = SettingsPageColours.ColourOf(baseShown, "surface")
        w.EditColor("surface", Color.FromRgb(&H11, &H22, &H33))
        Dim rolesGroup = page.Groups.FirstOrDefault(Function(g) g.Id = "colours-roles")
        Dim rolesOnly As New Sza.UiKit.Model.SettingsPage With {.Groups = If(rolesGroup Is Nothing, Array.Empty(Of Sza.UiKit.Model.SettingGroup)(), {rolesGroup})}
        Dim parts = CType(ctx.Host, Sza.UiKit.Host.IKitHost).Parts
        Dim plan = Sza.UiKit.Model.PageReset.Plan(rolesOnly, parts)
        Sza.UiKit.Model.PageReset.Apply(rolesOnly, plan)
        Dim afterSurface = SettingsPageColours.ColourOf(w.ChosenShown, "surface")
        Check("colours:reset-keeps-editable", isUser AndAlso SettingsPageColours.Editable(ctx) AndAlso afterSurface = baseSurface,
              $"user={isUser} editable={SettingsPageColours.Editable(ctx)} surface={afterSurface} base={baseSurface}")

        ' FILEDO-0832: single read-only banner at the top of Colours of this scheme, no per-row DisabledReason.
        Dim banner = TryCast(rolesGroup?.Rows?.FirstOrDefault(), Sza.UiKit.Model.InfoSetting)
        Dim noRowReason = rolesGroup IsNot Nothing AndAlso rolesGroup.Rows.All(Function(r) r.DisabledReason Is Nothing)
        Dim hiddenWhenUser = banner IsNot Nothing AndAlso banner.Id = "colours-read-only" AndAlso Not banner.VisibleWhen.Invoke()
        w.ChooseScheme("norton-commander")
        Dim shownWhenBuiltin = banner IsNot Nothing AndAlso banner.VisibleWhen.Invoke() AndAlso
            banner.Value.Invoke() = CommanderText.T("colours.readOnly") AndAlso
            banner.Tone IsNot Nothing AndAlso banner.Tone.Invoke() = Sza.UiKit.Model.Tone.Info
        Check("colours:read-only-banner", hiddenWhenUser AndAlso shownWhenBuiltin AndAlso noRowReason,
              $"banner={banner?.Id} hidden={hiddenWhenUser} shown={shownWhenBuiltin} noRowReason={noRowReason}")

        ' FILEDO-0832: swatch strip has a 1px border, chooser widens list for Russian names, action labels do not repeat.
        Dim stripRow = TryCast(SchemeChooser.Strip(w.ChosenShown, "Explorer"), StackPanel)
        Dim swatchBorder = TryCast(stripRow?.Children?.OfType(Of Border)().FirstOrDefault(), Border)
        Dim swatchOk = swatchBorder IsNot Nothing AndAlso swatchBorder.BorderThickness = New Thickness(1) AndAlso swatchBorder.BorderBrush IsNot Nothing
        Dim chooserCtrl As New SchemeChooser(Function(id) w.ChosenShown, Sub(id)
                                                                         End Sub)
        Check("colours:swatch-border", swatchOk AndAlso chooserCtrl.List.MinWidth >= 260 AndAlso chooserCtrl.Preview.Width <= 260,
              $"border={swatchOk} listMin={chooserCtrl.List.MinWidth} previewW={chooserCtrl.Preview.Width}")
        Dim actions = CommanderSettings.AllRows(page).OfType(Of Sza.UiKit.Model.ActionSetting)().
            Where(Function(a) a.Id = "save-as" OrElse a.Id = "read-tc-file").ToList()
        Dim labelsDistinct = actions.Count = 2 AndAlso actions.All(Function(a) a.Commands.Length > 0 AndAlso Not String.Equals(a.Caption, a.Commands(0).Caption, StringComparison.OrdinalIgnoreCase))
        Check("colours:labels-distinct", labelsDistinct, String.Join(", ", actions.Select(Function(a) $"{a.Id}:{a.Caption}/{a.Commands(0).Caption}")))

        w.ChooseScheme("tc-colours")
    End Sub

    Private Sub CheckSchemeNamesLanguage(w As CommanderWindow)
        Dim hadLang = SharedPrefs.ValuesForTest IsNot Nothing AndAlso SharedPrefs.ValuesForTest.ContainsKey(SharedPrefs.LanguageValueName)
        Dim prevLang As Object = If(hadLang, SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName), Nothing)
        Dim ctx As New SettingsContext With {.Host = CommanderSettings.KitHost(w.Store), .Window = Function() w}
        Dim userScheme = w.Schemes.Find("my-norton-commander")
        Dim bad As New List(Of String)()
        Try
            For Each lang In {"ru", "de"}
                SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = lang
                CommanderSettings.Open(w, "layout")
                Flush()
                CommanderSettings.Open(w, "colours")
                Flush()
                Dim chooser = Find(Of SchemeChooser)(CommanderSettings.Current)
                If chooser IsNot Nothing Then
                    Dim previewTexts As New List(Of String)()
                    CollectTexts(chooser.Preview, previewTexts)
                    For Each key In {"preview.header", "preview.folder", "preview.text"}
                        Dim want = CommanderText.T(key, lang)
                        If Not previewTexts.Contains(want) Then bad.Add($"{lang}:preview:{key} missing {want}")
                    Next
                End If
                Dim chooserNames = If(chooser Is Nothing, New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase),
                                      chooser.List.Items.OfType(Of ListBoxItem)().ToDictionary(Function(i) CStr(i.Tag), Function(i) AutomationProperties.GetName(i), StringComparer.OrdinalIgnoreCase))
                Dim page = DirectCast(CommanderSettingsTransfer.Prepare(CommanderSettings.Entry("colours").Build(ctx)), Sza.UiKit.Model.SettingsPage)
                Dim rows = CommanderSettings.AllRows(page).OfType(Of Sza.UiKit.Model.ChoiceSetting)().ToList()
                Dim lightNames = rows.First(Function(r) r.Id = "scheme-light").Choices.Invoke().ToDictionary(Function(c) c.Id, Function(c) c.Text, StringComparer.OrdinalIgnoreCase)
                Dim darkNames = rows.First(Function(r) r.Id = "scheme-dark").Choices.Invoke().ToDictionary(Function(c) c.Id, Function(c) c.Text, StringComparer.OrdinalIgnoreCase)
                Dim expected As New List(Of Tuple(Of String, String)) From {
                    Tuple.Create(SchemeLibrary.DefaultSchemeId, CommanderText.T("scheme.follow", lang)),
                    Tuple.Create("dos-navigator-light", "DOS Navigator " & CommanderText.T("scheme.light", lang)),
                    Tuple.Create("total-commander-dark", "Total Commander " & CommanderText.T("scheme.dark", lang))
                }
                If w.Schemes.Find(TcTakeover.SchemeId) IsNot Nothing Then expected.Add(Tuple.Create(TcTakeover.SchemeId, CommanderText.T("scheme.tc", lang)))
                If FirstStartScreen.LookName(TcTakeover.SchemeId, TcTakeover.SchemeName, "user", lang) <> CommanderText.T("scheme.tc", lang) Then bad.Add($"{lang}:helper:{TcTakeover.SchemeId}")
                If userScheme Is Nothing Then
                    If Not bad.Contains("missing:my-norton-commander") Then bad.Add("missing:my-norton-commander")
                Else
                    expected.Add(Tuple.Create(userScheme.Id, userScheme.Name))
                End If
                For Each pair In expected
                    Dim got As String = Nothing
                    If Not chooserNames.TryGetValue(pair.Item1, got) OrElse got <> pair.Item2 Then bad.Add($"{lang}:list:{pair.Item1}={got}")
                    If Not lightNames.TryGetValue(pair.Item1, got) OrElse got <> pair.Item2 Then bad.Add($"{lang}:light:{pair.Item1}={got}")
                    If Not darkNames.TryGetValue(pair.Item1, got) OrElse got <> pair.Item2 Then bad.Add($"{lang}:dark:{pair.Item1}={got}")
                Next
            Next
        Finally
            If hadLang Then
                SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = prevLang
            Else
                SharedPrefs.ValuesForTest?.Remove(SharedPrefs.LanguageValueName)
            End If
        End Try
        Check("colours:scheme-names-follow-language", bad.Count = 0, String.Join(", ", bad))
    End Sub

    Private Sub CheckList(w As CommanderWindow)
        Dim list = w.LeftView.List
        Dim before = list.RowHeight
        w.SetLookNumber(LookOptions.FontSizeSetting, 20)
        w.SetLookFlag(LookOptions.FontBoldSetting, True)
        Check("lookpages:font-at-once", list.RowHeight > before AndAlso w.RightView.List.RowHeight = list.RowHeight AndAlso
              list.Options.FontBold, before & " -> " & list.RowHeight)
        Dim families = SchemeFonts.Offered()
        Dim family = If(families.Contains("Consolas"), "Consolas", families.First())
        w.SetLookText(SchemeLibrary.PanelFontSetting, family)
        w.SetLookText(LookOptions.WindowFontSetting, family)
        Dim mono = SchemeFonts.OfferedMono()
        w.SetLookText(SchemeLibrary.MonoFontSetting, "Consolas")
        Check("lookpages:command-line-font", mono.Contains("Consolas") AndAlso Not mono.Contains("Segoe UI") AndAlso
              w.CommandLine.FontFamily.Source = "Consolas", w.CommandLine.FontFamily.Source)
        Check("lookpages:font-families", list.FontFamilyName = family AndAlso w.FontFamily.Source = family AndAlso
              w.MenuBar.FontFamily.Source = family, list.FontFamilyName)

        Dim item As New PanelItem("name.ext", 5 * 1024 * 1024 + 1, New DateTime(2026, 3, 4, 5, 6, 0), False)
        list.SetItems(New List(Of PanelItem) From {item})
        w.SetLookFlag(LookOptions.ExtColumnSetting, False)
        Check("lookpages:ext-in-name", list.CellText(0, 0) = "name.ext", list.CellText(0, 0))
        w.SetLookText(LookOptions.SizeFormatSetting, "k")
        Dim inK = list.CellText(0, 2)
        w.SetLookText(LookOptions.SizeFormatSetting, "auto")
        Check("lookpages:size-format", inK.EndsWith(" KB", StringComparison.Ordinal) AndAlso list.CellText(0, 2).EndsWith(" MB", StringComparison.Ordinal),
              inK & " | " & list.CellText(0, 2))
        w.SetLookText(LookOptions.YearSetting, "2")
        Dim short2 = list.CellText(0, 3)
        w.SetLookText(LookOptions.YearSetting, "4")
        Check("lookpages:year-digits", Not short2.Contains("2026") AndAlso short2.Contains("26") AndAlso list.CellText(0, 3).Contains("2026"),
              short2 & " | " & list.CellText(0, 3))
        w.SetLookText(LookOptions.ZebraSetting, "on")
        Dim zebraOn = list.ZebraShown
        w.SetLookText(LookOptions.ZebraSetting, "off")
        Check("lookpages:zebra", SystemParameters.HighContrast OrElse (zebraOn AndAlso Not list.ZebraShown))

        Dim root = Path.GetPathRoot(Environment.SystemDirectory)
        w.SetLookFlag(LookOptions.DotsInRootsSetting, True)
        w.LeftView.Folder = root
        Dim withDots = w.LeftView.Filtered(New List(Of PanelItem) From {item}).Any(Function(i) i.IsParent)
        w.LeftView.Folder = Nothing
        w.SetLookFlag(LookOptions.DotsInRootsSetting, False)
        Check("lookpages:dots-in-roots", withDots)
    End Sub

    ' FILEDO-1887: icons follow the panel font, and Ctrl + wheel walks the size list.
    Private Sub CheckRowSize(w As CommanderWindow)
        Dim list = w.LeftView.List
        Dim keptSize = list.Options.FontSize
        Dim ctrl = Input.ModifierKeys.Control
        w.SetLookNumber(LookOptions.FontSizeSetting, 0)
        Dim small = list.IconSize
        Dim smallWanted = list.WantsLargeIcons
        w.SetLookNumber(LookOptions.FontSizeSetting, 20)
        Dim large = list.IconSize
        Dim icons As New ShellIcons() With {.Mode = IconMode.Standard}
        Dim smallSource = TryCast(icons.KindIcon("txt", False), Imaging.BitmapSource)
        Dim largeSource = TryCast(icons.KindIcon("txt", False, True), Imaging.BitmapSource)
        Check("lookpages:icon-grows", Not smallWanted AndAlso list.WantsLargeIcons AndAlso large > small * 1.5 AndAlso
              large <= list.RowHeight AndAlso smallSource IsNot Nothing AndAlso largeSource IsNot Nothing AndAlso
              largeSource.PixelWidth > smallSource.PixelWidth,
              $"{small} -> {large}, row {list.RowHeight}, source {smallSource?.PixelWidth} -> {largeSource?.PixelWidth}")

        w.SetLookNumber(LookOptions.FontSizeSetting, 0)
        Dim taken = list.WheelTurned(120, ctrl)
        Dim up = list.Options.FontSize
        list.WheelTurned(-120, ctrl)
        Dim back = list.Options.FontSize
        list.WheelTurned(-40, ctrl)
        Dim halfway = list.Options.FontSize
        list.WheelTurned(-80, ctrl)
        Dim down = list.Options.FontSize
        Dim plain = list.WheelTurned(120, Input.ModifierKeys.None)
        Check("lookpages:wheel-step", taken AndAlso up = 10 AndAlso back = 0 AndAlso halfway = 0 AndAlso down = 8 AndAlso
              Not plain AndAlso list.Options.FontSize = 8 AndAlso w.RightView.List.Options.FontSize = 8 AndAlso
              LookOptions.Read(w.Store.SharedPart).FontSize = 8,
              $"{up} {back} {halfway} {down} {list.Options.FontSize}")

        list.WheelTurned(-120, ctrl)
        Dim bottom = list.Options.FontSize
        list.WheelTurned(120 * 20, ctrl)
        Check("lookpages:wheel-ends", bottom = 8 AndAlso list.Options.FontSize = 24 AndAlso
              LookOptions.StepFontSize(30, 1) = 30 AndAlso LookOptions.StepFontSize(30, -1) = 24,
              bottom & " " & list.Options.FontSize)
        w.SetLookNumber(LookOptions.FontSizeSetting, keptSize)
    End Sub

    Private Sub CheckLayout(w As CommanderWindow)
        Dim names = {LookOptions.MenuSetting, LookOptions.PathLineSetting, LookOptions.TabsSetting, LookOptions.HeaderSetting,
                     LookOptions.StatusSetting, LookOptions.CommandLineSetting, LookOptions.FKeysSetting}
        For Each name In names
            w.SetLookFlag(name, False)
        Next
        w.SetLookText(LookOptions.DriveBarSetting, "shared")
        Dim host = w.LeftHost
        Check("lookpages:parts-hidden", w.MenuBar.Visibility = Visibility.Collapsed AndAlso
              w.CommandLine.Visibility = Visibility.Collapsed AndAlso w.FKeyBar.Visibility = Visibility.Collapsed AndAlso
              host.View.List.HeaderHeight = 0 AndAlso Not host.StatusLine.IsVisible AndAlso
              w.SharedDriveBar.Visibility = Visibility.Visible AndAlso host.DriveButtons.Visibility = Visibility.Collapsed)
        For Each name In names
            w.SetLookFlag(name, True)
        Next
        w.SetLookText(LookOptions.DriveBarSetting, "panel")
        w.SetLookFlag(LookOptions.FlatSetting, True)
        Check("lookpages:parts-back-flat", w.MenuBar.Visibility = Visibility.Visible AndAlso host.View.List.HeaderHeight > 0 AndAlso
              w.SharedDriveBar.Visibility = Visibility.Collapsed AndAlso
              w.FKeyBar.Children.OfType(Of Button)().All(Function(b) b.BorderThickness.Left = 0))
    End Sub

    Private Sub CheckReadouts(w As CommanderWindow, scratch As String)
        Dim savedNow = w.CornerNow
        Dim savedVisible = w.BeatVisibleForTest
        Dim savedState = w.WindowState
        Dim savedLeft = New List(Of BarItem)(w.Corners.Left)
        Dim savedRight = New List(Of BarItem)(w.Corners.Right)
        Try
            Dim fresh = LookOptions.Read(New SettingsStore(Path.Combine(scratch, "readouts-defaults"), "SELFTEST-PC").SharedPart)
            Dim reqOff = w.MeterWanted()
            Check("lookpages:readouts-defaults",
                  fresh.ReadoutsPlace = "off" AndAlso fresh.ReadoutTime AndAlso fresh.ReadoutCpu AndAlso
                  fresh.ReadoutMemory AndAlso fresh.ReadoutNetwork AndAlso Not fresh.HasAnyReadout AndAlso
                  w.TitleReadouts.Visibility = Visibility.Collapsed AndAlso w.StatusReadoutsBar.Visibility = Visibility.Collapsed AndAlso
                  Not reqOff.Network AndAlso Not reqOff.Load,
                  $"place={fresh.ReadoutsPlace} title={w.TitleReadouts.Visibility} status={w.StatusReadoutsBar.Visibility}")

            w.SetLookText(LookOptions.ReadoutsPlaceSetting, "title")
            Dim titleOk = w.TitleReadouts.Visibility = Visibility.Visible AndAlso
                          w.StatusReadoutsBar.Visibility = Visibility.Collapsed AndAlso
                          w.PartOf(w.TitleReadouts) = CommanderWindow.TitlePart.Caption AndAlso
                          w.PartOf(w.MaximizeButton) = CommanderWindow.TitlePart.Maximize AndAlso
                          w.PartOf(w.CloseButton) = CommanderWindow.TitlePart.Control AndAlso
                          w.PartOf(w.FileDoButton) = CommanderWindow.TitlePart.Control AndAlso
                          w.TitleRow.Children.IndexOf(w.WindowButtons) < w.TitleRow.Children.IndexOf(w.FileDoButton)
            w.SetLookText(LookOptions.ReadoutsPlaceSetting, "status")
            Dim statusOk = w.TitleReadouts.Visibility = Visibility.Collapsed AndAlso
                           w.StatusReadoutsBar.Visibility = Visibility.Visible
            w.SetLookText(LookOptions.ReadoutsPlaceSetting, "off")
            Dim offOk = w.TitleReadouts.Visibility = Visibility.Collapsed AndAlso
                        w.StatusReadoutsBar.Visibility = Visibility.Collapsed
            Check("lookpages:readouts-placement-and-title-hit", titleOk AndAlso statusOk AndAlso offOk,
                  $"title={titleOk} status={statusOk} off={offOk}")

            Dim stamp As New DateTime(2026, 12, 25, 14, 30, 0)
            w.CornerNow = Function() stamp
            w.SetLookText(LookOptions.ReadoutsPlaceSetting, "status")
            w.SetMeterReadingForTest(New MeterReading() With {.HasNetwork = True, .Cpu = 27, .Memory = 61, .Down = 2 * 1024 * 1024, .Up = 512 * 1024})
            Dim fullText = w.FormatReadoutsText()
            Dim timePart = stamp.ToString("g", Globalization.CultureInfo.CurrentCulture)
            Dim formattedOk = fullText.Contains(timePart) AndAlso fullText.Contains("CPU 27%") AndAlso
                              fullText.Contains("RAM 61%") AndAlso fullText.Contains(ChrW(&H2193)) AndAlso
                              fullText.Contains(ChrW(&H2191)) AndAlso w.StatusReadouts.Text = fullText
            w.SetLookFlag(LookOptions.ReadoutCpuSetting, False)
            w.SetLookFlag(LookOptions.ReadoutMemorySetting, False)
            Dim noLoad = Not w.MeterWanted().Load AndAlso w.MeterWanted().Network
            w.SetLookFlag(LookOptions.ReadoutNetworkSetting, False)
            Dim noNet = Not w.MeterWanted().Network
            w.SetLookFlag(LookOptions.ReadoutTimeSetting, False)
            Dim allOffCollapsed = Not w.Options.HasAnyReadout AndAlso w.StatusReadoutsBar.Visibility = Visibility.Collapsed
            Check("lookpages:readouts-toggles-and-format", formattedOk AndAlso noLoad AndAlso noNet AndAlso allOffCollapsed,
                  $"text={fullText} noLoad={noLoad} noNet={noNet} allOff={allOffCollapsed}")

            w.SetLookText(LookOptions.ReadoutsPlaceSetting, "title")
            w.SetLookFlag(LookOptions.ReadoutTimeSetting, True)
            w.SetLookFlag(LookOptions.ReadoutCpuSetting, False)
            w.SetLookFlag(LookOptions.ReadoutMemorySetting, True)
            w.SetLookFlag(LookOptions.ReadoutNetworkSetting, False)
            Dim reloaded = LookOptions.Read(New SettingsStore(w.Store.Folder, "SELFTEST-PC").SharedPart)
            Dim persisted = reloaded.ReadoutsPlace = "title" AndAlso reloaded.ReadoutTime AndAlso
                            Not reloaded.ReadoutCpu AndAlso reloaded.ReadoutMemory AndAlso Not reloaded.ReadoutNetwork
            Dim ctx As New SettingsContext With {.Host = CommanderSettings.KitHost(w.Store), .Window = Function() w}
            Dim layoutRows = CommanderSettings.AllRows(SettingsPageLayout.Build(ctx)).ToList()
            Dim readoutIds = {"readouts-place", "readout-time", "readout-cpu", "readout-memory", "readout-network"}
            Dim rowsOk = readoutIds.All(Function(id)
                                            Dim r = layoutRows.FirstOrDefault(Function(x) x.Id = id)
                                            Return r IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(r.HelpAnchor) AndAlso
                                                   r.Keywords IsNot Nothing AndAlso r.Keywords.Length > 0 AndAlso
                                                   r.GetType().GetProperty("DefaultValue")?.GetValue(r) IsNot Nothing
                                        End Function)
            Dim searched = CommanderSettings.FindRows(ctx, "Readouts")
            Dim searchOk = searched.Any(Function(s) s.StartsWith("layout/readout", StringComparison.Ordinal))
            Check("lookpages:readouts-settings-and-persist", persisted AndAlso rowsOk AndAlso searchOk,
                  $"persisted={persisted} rows={rowsOk} search={String.Join(",", searched)}")

            w.Corners.Left.Clear()
            w.Corners.Right.Clear()
            w.BeatVisibleForTest = True
            w.WindowState = WindowState.Normal
            w.SetLookText(LookOptions.ReadoutsPlaceSetting, "title")
            Dim startedOnShow = w.CornerTimerRunning
            w.BeatVisibleForTest = False
            w.ArmCornerBeat()
            Dim stoppedOnHide = Not w.CornerTimerRunning
            w.BeatVisibleForTest = True
            w.WindowState = WindowState.Minimized
            w.ArmCornerBeat()
            Dim stoppedOnMin = Not w.CornerTimerRunning
            w.WindowState = WindowState.Normal
            w.SetLookText(LookOptions.ReadoutsPlaceSetting, "off")
            Dim stoppedOnOff = Not w.CornerTimerRunning
            Check("lookpages:readouts-timer-stop-on-hide", startedOnShow AndAlso stoppedOnHide AndAlso stoppedOnMin AndAlso stoppedOnOff,
                  $"started={startedOnShow} hide={stoppedOnHide} min={stoppedOnMin} off={stoppedOnOff}")
        Finally
            w.CornerNow = savedNow
            w.BeatVisibleForTest = savedVisible
            w.WindowState = savedState
            w.Corners.Left.Clear()
            w.Corners.Left.AddRange(savedLeft)
            w.Corners.Right.Clear()
            w.Corners.Right.AddRange(savedRight)
            w.SetMeterReadingForTest(Nothing)
            w.SetLookText(LookOptions.ReadoutsPlaceSetting, "off")
            w.SetLookFlag(LookOptions.ReadoutTimeSetting, True)
            w.SetLookFlag(LookOptions.ReadoutCpuSetting, True)
            w.SetLookFlag(LookOptions.ReadoutMemorySetting, True)
            w.SetLookFlag(LookOptions.ReadoutNetworkSetting, True)
        End Try
    End Sub

    Private Sub CheckClassicDialogs(scratch As String)
        Dim savedHc = CommanderWindow.HighContrastForTest
        Dim store As New SettingsStore(Path.Combine(scratch, "classic-dialogs"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Dim created As New List(Of Window)()
        Dim track = Function(win As Window) As Window
                        If win IsNot Nothing Then created.Add(win)
                        Return win
                    End Function
        Dim colorOf = Function(b As Brush) As Color?
                          Dim solid = TryCast(b, SolidColorBrush)
                          Return If(solid Is Nothing, CType(Nothing, Color?), solid.Color)
                      End Function
        Try
            CommanderWindow.HighContrastForTest = False
            ' 1. Default off across all built-in schemes.
            Dim fresh = LookOptions.Read(New SettingsStore(Path.Combine(scratch, "classic-dialogs-fresh"), "SELFTEST-PC").SharedPart)
            Dim allDefaultOff = Not fresh.ClassicDialogs
            For Each id In SchemeLibrary.BuiltinOrder
                w.ChooseScheme(id)
                Dim back = colorOf(TryCast(w.MenuBar.Resources("Menu.Back"), Brush))
                Dim roleBack = colorOf(w.Role("SurfaceRaised"))
                If w.Options.ClassicDialogs OrElse w.UsesClassicDialogs OrElse w.ClassicDialogScheme IsNot Nothing OrElse Not Nullable.Equals(back, roleBack) Then
                    allDefaultOff = False
                End If
            Next
            Check("lookpages:classic-dialogs-default-off", allDefaultOff, $"fresh={fresh.ClassicDialogs}")

            ' 2. Toggle read/write/persist/search/translations/reset on SettingsPageColours.
            Dim ctx As New SettingsContext With {.Host = CommanderSettings.KitHost(w.Store), .Window = Function() w}
            Dim page = CommanderSettings.Entry("colours").Build(ctx)
            Dim row = CommanderSettings.AllRows(page).OfType(Of Sza.UiKit.Model.BoolSetting)().FirstOrDefault(Function(r) r.Id = "classic-dialogs")
            Dim metaOk = row IsNot Nothing AndAlso row.Key = LookOptions.ClassicDialogsSetting AndAlso
                         Not String.IsNullOrWhiteSpace(row.HelpAnchor) AndAlso
                         row.Keywords IsNot Nothing AndAlso row.Keywords.Length > 0 AndAlso
                         Not row.DefaultValue.Invoke() AndAlso Not row.Read.Invoke()
            If row IsNot Nothing Then row.Write.Invoke(True)
            Dim persisted = LookOptions.Read(New SettingsStore(w.Store.Folder, "SELFTEST-PC").SharedPart).ClassicDialogs AndAlso w.Options.ClassicDialogs
            Dim searched = CommanderSettings.FindRows(ctx, "Classic dialogs")
            Dim searchOk = searched.Any(Function(s) s = "colours/classic-dialogs")
            Dim badLangs = New List(Of String)()
            For Each lang In SharedPrefs.Languages
                For Each key In {"row.colours.classicDialogs", "row.colours.classicDialogs.hint"}
                    Dim text = CommanderText.T(key, lang)
                    If String.IsNullOrWhiteSpace(text) OrElse text = key Then badLangs.Add(lang & ":" & key)
                Next
            Next
            If row IsNot Nothing Then row.Write.Invoke(row.DefaultValue.Invoke())
            Dim resetOk = Not w.Options.ClassicDialogs AndAlso Not LookOptions.Read(New SettingsStore(w.Store.Folder, "SELFTEST-PC").SharedPart).ClassicDialogs
            Check("lookpages:classic-dialogs-toggle-reset", metaOk AndAlso persisted AndAlso searchOk AndAlso badLangs.Count = 0 AndAlso resetOk,
                  $"meta={metaOk} persisted={persisted} search={String.Join(",", searched)} badLangs={String.Join(",", badLangs)} reset={resetOk}")

            ' 3. Menu palette binding when enabled, and High Contrast override.
            w.ChooseScheme("norton-commander")
            w.SetLookFlag(LookOptions.ClassicDialogsSetting, True)
            Dim osHc = SystemParameters.HighContrast
            Dim menuOk = True
            If Not osHc Then
                Dim s = w.Look
                menuOk = w.UsesClassicDialogs AndAlso s IsNot Nothing AndAlso
                         Nullable.Equals(colorOf(TryCast(w.MenuBar.Resources("Menu.Back"), Brush)), s.ColorOf("surface")) AndAlso
                         Nullable.Equals(colorOf(TryCast(w.MenuBar.Resources("Menu.Frame"), Brush)), s.ColorOf("frame")) AndAlso
                         Nullable.Equals(colorOf(TryCast(w.MenuBar.Resources("Menu.Ink"), Brush)), s.ColorOf("text")) AndAlso
                         Nullable.Equals(colorOf(TryCast(w.MenuBar.Resources("Menu.Disabled"), Brush)), s.ColorOf("hidden")) AndAlso
                         Nullable.Equals(colorOf(TryCast(w.MenuBar.Resources("Menu.Highlight"), Brush)), s.ColorOf("cursor.bar")) AndAlso
                         Nullable.Equals(colorOf(TryCast(w.MenuBar.Resources("Menu.HighlightInk"), Brush)), s.ColorOf("cursor.text")) AndAlso
                         Nullable.Equals(colorOf(TryCast(w.Resources("Menu.Back"), Brush)), s.ColorOf("surface")) AndAlso
                         Nullable.Equals(colorOf(TryCast(w.Resources("Menu.Ink"), Brush)), s.ColorOf("text"))
            End If
            CommanderWindow.HighContrastForTest = True
            w.ApplyLook()
            Dim hcMenuOk = Not w.UsesClassicDialogs AndAlso w.ClassicDialogScheme Is Nothing AndAlso
                           Nullable.Equals(colorOf(TryCast(w.MenuBar.Resources("Menu.Back"), Brush)), colorOf(w.Role("SurfaceRaised")))
            Check("lookpages:classic-dialogs-menu-and-hc", menuOk AndAlso hcMenuOk, $"menu={menuOk} hcMenu={hcMenuOk}")

            ' 4. Dialog palette binding (classic on, classic off, High Contrast override).
            CommanderWindow.HighContrastForTest = False
            w.ApplyLook()
            Dim classicPalOk = True
            ' A window owns a dialog only once it has a handle; this one is never shown.
            Dim handleOf = Sub(win As Window) Call New Interop.WindowInteropHelper(win).EnsureHandle()
            handleOf(w)
            If Not osHc Then
                Dim s = w.Look
                Dim destInput As TextBox = Nothing
                Dim copyWin = track(CopyMovePrompt.Build(w, "Copy", "To:", "C:\", True, CopyWay.Smart, New List(Of String)(), "en", AddressOf w.Role, Nothing, destInput))
                handleOf(copyWin)
                Dim queueCombo As ComboBox = Nothing
                Dim queueWin = track(QueuePrompt.Build(copyWin, New List(Of String) From {"Q1"}, "en", AddressOf w.Role, queueCombo))
                Dim closeWin = track(ClosePrompt.Build(w, "Close", "Jobs running", "en", AddressOf w.Role, Nothing))
                Dim confirmWin = track(ConfirmPrompt.Build(w, "Delete", "Delete file?", "Delete", "en", AddressOf w.Role))
                Dim textLine As TextBox = Nothing
                Dim textWin = track(TextPrompt.Build(w, "Rename", "New name", "a.txt", "OK", "en", AddressOf w.Role, -1, "", Nothing, textLine))
                Dim cmdWin = DirectCast(track(New CommandListWindow(New List(Of Tuple(Of CommanderAction, String, String))(), "en", AddressOf w.Role, classicScheme:=w.ClassicDialogScheme)), CommandListWindow)
                Dim maskWin = DirectCast(track(New MaskPrompt("mask.prompt", "*.*", "en", AddressOf w.Role, Nothing, classicScheme:=w.ClassicDialogScheme)), MaskPrompt)

                Dim findButton As Func(Of DependencyObject, Button) = Nothing
                findButton = Function(node As DependencyObject) As Button
                                 If node Is Nothing Then Return Nothing
                                 Dim direct = TryCast(node, Button)
                                 If direct IsNot Nothing Then Return direct
                                 For Each child In LogicalTreeHelper.GetChildren(node)
                                     Dim hit = findButton(TryCast(child, DependencyObject))
                                     If hit IsNot Nothing Then Return hit
                                 Next
                                 Return Nothing
                             End Function
                Dim checkWin = Function(win As Window, edit As TextBox) As Boolean
                                   Dim btn = findButton(TryCast(win.Content, DependencyObject))
                                   Dim okWin = Nullable.Equals(colorOf(win.Background), s.ColorOf("surface")) AndAlso
                                               Nullable.Equals(colorOf(win.Foreground), s.ColorOf("text")) AndAlso
                                               Nullable.Equals(colorOf(TryCast(win.Resources("Ctl.Back"), Brush)), s.ColorOf("surface")) AndAlso
                                               Nullable.Equals(colorOf(TryCast(win.Resources("Ctl.Ink"), Brush)), s.ColorOf("text"))
                                   Dim okEdit = edit Is Nothing OrElse (Nullable.Equals(colorOf(edit.Background), s.ColorOf("cmdline.surface")) AndAlso
                                                                        Nullable.Equals(colorOf(edit.Foreground), s.ColorOf("cmdline.text")))
                                   Dim okBtn = btn IsNot Nothing AndAlso Nullable.Equals(colorOf(btn.Background), s.ColorOf("keybar.surface")) AndAlso
                                               Nullable.Equals(colorOf(btn.Foreground), s.ColorOf("keybar.text"))
                                   Return okWin AndAlso okEdit AndAlso okBtn
                               End Function
                classicPalOk = checkWin(copyWin, destInput) AndAlso checkWin(queueWin, Nothing) AndAlso
                               Nullable.Equals(colorOf(queueCombo.Background), s.ColorOf("cmdline.surface")) AndAlso
                               Nullable.Equals(colorOf(queueCombo.Foreground), s.ColorOf("cmdline.text")) AndAlso
                               checkWin(closeWin, Nothing) AndAlso checkWin(confirmWin, Nothing) AndAlso
                               checkWin(textWin, textLine) AndAlso checkWin(cmdWin, cmdWin.Search) AndAlso
                               checkWin(maskWin, maskWin.Input)
            End If

            w.SetLookFlag(LookOptions.ClassicDialogsSetting, False)
            Dim findThemeButton As Func(Of DependencyObject, Button) = Nothing
            findThemeButton = Function(node As DependencyObject) As Button
                                  If node Is Nothing Then Return Nothing
                                  Dim direct = TryCast(node, Button)
                                  If direct IsNot Nothing Then Return direct
                                  For Each child In LogicalTreeHelper.GetChildren(node)
                                      Dim hit = findThemeButton(TryCast(child, DependencyObject))
                                      If hit IsNot Nothing Then Return hit
                                  Next
                                  Return Nothing
                              End Function
            Dim checkThemeWin = Function(win As Window) As Boolean
                                    Dim btn = findThemeButton(TryCast(win.Content, DependencyObject))
                                    Return Nullable.Equals(colorOf(win.Background), colorOf(w.Role("SurfaceWindow"))) AndAlso
                                           Nullable.Equals(colorOf(win.Foreground), colorOf(w.Role("TextPrimary"))) AndAlso
                                           btn IsNot Nothing AndAlso Nullable.Equals(colorOf(btn.Background), colorOf(w.Role("Control"))) AndAlso
                                           Nullable.Equals(colorOf(btn.Foreground), colorOf(w.Role("TextPrimary")))
                                End Function
            Dim offDest As TextBox = Nothing
            Dim offOk = checkThemeWin(track(CopyMovePrompt.Build(w, "Copy", "To:", "C:\", True, CopyWay.Smart, New List(Of String)(), "en", AddressOf w.Role, Nothing, offDest))) AndAlso
                        checkThemeWin(track(ConfirmPrompt.Build(w, "Delete", "Delete file?", "Delete", "en", AddressOf w.Role))) AndAlso
                        checkThemeWin(track(New CommandListWindow(New List(Of Tuple(Of CommanderAction, String, String))(), "en", AddressOf w.Role, classicScheme:=w.ClassicDialogScheme))) AndAlso
                        checkThemeWin(track(New MaskPrompt("mask.prompt", "*.*", "en", AddressOf w.Role, Nothing, classicScheme:=w.ClassicDialogScheme)))

            w.SetLookFlag(LookOptions.ClassicDialogsSetting, True)
            CommanderWindow.HighContrastForTest = True
            w.ApplyLook()
            Dim hcDest As TextBox = Nothing
            Dim hcOk = checkThemeWin(track(CopyMovePrompt.Build(w, "Copy", "To:", "C:\", True, CopyWay.Smart, New List(Of String)(), "en", AddressOf w.Role, Nothing, hcDest))) AndAlso
                       checkThemeWin(track(ConfirmPrompt.Build(w, "Delete", "Delete file?", "Delete", "en", AddressOf w.Role))) AndAlso
                       checkThemeWin(track(New CommandListWindow(New List(Of Tuple(Of CommanderAction, String, String))(), "en", AddressOf w.Role, classicScheme:=w.ClassicDialogScheme))) AndAlso
                       checkThemeWin(track(New MaskPrompt("mask.prompt", "*.*", "en", AddressOf w.Role, Nothing, classicScheme:=w.ClassicDialogScheme)))
            Check("lookpages:classic-dialogs-palette-binding", classicPalOk AndAlso offOk AndAlso hcOk,
                  $"classic={classicPalOk} off={offOk} hc={hcOk}")
        Finally
            CommanderWindow.HighContrastForTest = savedHc
            For Each win In created
                Try
                    win.Close()
                Catch
                End Try
            Next
            w.Close()
        End Try
    End Sub

    Private Sub CheckWhyColour(w As CommanderWindow)
        ' The user scheme chosen above gets a colour for pictures, so a picture has a painting rule.
        w.EditColor("kind.picture", Color.FromRgb(255, 140, 255))
        w.LeftView.List.SetItems(New List(Of PanelItem) From {New PanelItem("photo.jpg", 1, DateTime.Now.AddDays(-30), False)})
        Dim rule = w.PaintingRule()
        Check("lookpages:painting-rule", SystemParameters.HighContrast OrElse rule = "kind.picture", If(rule, "none"))
        CommanderSettings.Open(w, "layout")
        Flush()
        Dim ran = w.RunAction(w.Actions.Find("view.whyColour"))
        Flush()
        Dim current = CommanderSettings.Current
        Dim rows = CommanderSettings.AllRows(CommanderSettings.Entry("file-colours").Build(
            New SettingsContext With {.Host = CommanderSettings.KitHost(w.Store), .Window = Function() w})).Select(Function(r) r.Id).ToList()
        Check("lookpages:why-this-colour", SystemParameters.HighContrast OrElse
              (ran AndAlso current IsNot Nothing AndAlso current.CurrentPageId = "file-colours" AndAlso
               rows.Contains(SettingsPageFileColours.RowId("kind.picture"))), If(current?.CurrentPageId, "no window"))
        w.SetRule("kind.picture", False)
        Check("lookpages:rule-off", w.PaintingRule() Is Nothing AndAlso Not w.RunAction(w.Actions.Find("view.whyColour")))

        ' FILEDO-0556: the taken-over rules paint in another scheme only while the switch is on.
        w.Store.SharedPart.SetNode(TcTakeover.RulesSetting, System.Text.Json.Nodes.JsonNode.Parse(
            "[{""search"":""p"",""color"":""#102030"",""masks"":""*.jpg"",""flags"":""""}]"))
        w.SetTcRulesEverywhere(False)
        Dim without = w.PaintingRule()
        w.SetTcRulesEverywhere(True)
        Check("lookpages:tc-rules-switch", SystemParameters.HighContrast OrElse (without Is Nothing AndAlso w.PaintingRule() = "tc:#102030"),
              If(without, "none") & " / " & If(w.PaintingRule(), "none"))
        w.Store.SharedPart.SetNode(TcTakeover.RulesSetting, Nothing)
        w.SetTcRulesEverywhere(False)
    End Sub

    Private Sub CollectTexts(node As DependencyObject, texts As List(Of String))
        If node Is Nothing Then Return
        Dim block = TryCast(node, TextBlock)
        If block IsNot Nothing AndAlso block.Text.Length > 0 Then texts.Add(block.Text)
        For Each child In LogicalTreeHelper.GetChildren(node)
            Dim dep = TryCast(child, DependencyObject)
            If dep IsNot Nothing Then CollectTexts(dep, texts)
        Next
    End Sub

    Private Function Find(Of T As DependencyObject)(node As DependencyObject) As T
        If node Is Nothing Then Return Nothing
        Dim found = TryCast(node, T)
        If found IsNot Nothing Then Return found
        Dim count = VisualTreeHelper.GetChildrenCount(node)
        If count = 0 Then
            Dim cc = TryCast(node, ContentControl)
            Dim inner = TryCast(cc?.Content, DependencyObject)
            If inner IsNot Nothing Then Return Find(Of T)(inner)
        End If
        For i = 0 To count - 1
            found = Find(Of T)(VisualTreeHelper.GetChild(node, i))
            If found IsNot Nothing Then Return found
        Next
        Return Nothing
    End Function

    Private Sub Flush()
        Dispatcher.CurrentDispatcher.Invoke(Sub()
                                            End Sub, DispatcherPriority.ContextIdle)
    End Sub

End Module
