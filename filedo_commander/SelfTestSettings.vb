Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Threading
Imports Sza.UiKit.Glyphs
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model

' The Settings window (FILEDO-0465): it builds, the rail keeps the M1 order for the pages present, every
' row has a default and a help anchor, a familiar word finds its General row, there is one instance only,
' the openings are there with no default key, timings reach the sink, and the five languages carry
' every new text. No registry value is written (SharedPrefs.ValuesForTest).
Friend Module SelfTestSettings

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim savedHeadless = CommanderSettings.HeadlessForTest
        CommanderSettings.HeadlessForTest = True
        Try
            SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
            SharedPrefs.ValuesForTest(SharedPrefs.ThemeValueName) = "light"
            Dim store As New SettingsStore(Path.Combine(scratch, "settings-window"), "SELFTEST-PC")
            Dim owner As New CommanderWindow(store)
            Dim host = CommanderSettings.KitHost(store)
            Dim context As New SettingsContext With {.Host = host, .Window = Function() owner}

            CheckTexts()
            CheckRail(context)
            CheckGlyphs(host)
            CheckRows(context)
            CheckSearch(context)
            CheckOpenings(owner)
            CheckTiming(host)
            CheckWindow(owner)
            CheckAboutReset(context, scratch)
            owner.Close()
            SelfTestLookPages.Run(scratch)
            SelfTestKeysPage.Run(scratch)
            SelfTestPanelsPages.Run(scratch)
            SelfTestOperationsPages.Run(scratch)
            SelfTestJobsSettings.Run(scratch)
            SelfTestTransfer.Run(scratch)
            SelfTestM3Settings.Run(scratch)
            SelfTestM4Settings.Run(scratch)
            SelfTestM6Settings.Run(scratch)
            SelfTestM5Settings.Run(scratch)
            SelfTestM7Settings.Run(scratch)
        Finally
            CommanderSettings.CloseForGood()
            CommanderSettings.HeadlessForTest = savedHeadless
        End Try
    End Sub

    Private Sub CheckTexts()
        Dim missing = SettingsTexts.Missing()
        missing.AddRange(CommanderKitStrings.Missing())
        missing.AddRange(CommanderKitStrings.MissingSettingsWords())
        For Each page In CommanderSettings.Pages
            For Each key In {page.CaptionKey, page.PurposeKey}
                If Not SettingsTexts.Has(key) Then missing.Add("no text " & key)
            Next
        Next
        For Each group In CommanderSettings.M1Order.Select(Function(l) l.Substring(0, l.IndexOf("|"c))).Where(Function(g) g.Length > 0).Distinct()
            If Not SettingsTexts.Has("sec." & group) Then missing.Add("no text sec." & group)
        Next
        Check("settings:five-languages", missing.Count = 0, String.Join("; ", missing.Take(8)))
    End Sub

    Private Sub CheckRail(context As SettingsContext)
        Dim tree = CommanderSettings.BuildNavTree(context)
        Dim order = CommanderSettings.RailOrder(tree)
        Dim present = New HashSet(Of String)(CommanderSettings.Pages.Select(Function(p) p.Id))
        Dim expected = CommanderSettings.M1Order.Select(Function(l) l.Substring(l.IndexOf("|"c) + 1)).Where(Function(id) present.Contains(id)).ToList()
        Check("settings:rail-m1-order", order.SequenceEqual(expected) AndAlso order.Count = CommanderSettings.Pages.Length AndAlso
                                        order.First() = "general" AndAlso order.Last() = "about", String.Join(",", order))
        Dim unknown = CommanderSettings.Pages.Where(Function(p) CommanderSettings.GroupOf(p.Id) Is Nothing).Select(Function(p) p.Id).ToList()
        Check("settings:pages-in-m1-table", unknown.Count = 0, String.Join(",", unknown))
        Dim emptySection = tree.Sections.Any(Function(s) s.Entries Is Nothing OrElse s.Entries.Length = 0)
        ' One section per group that has a page (a page without a group is a section of its own).
        Dim sectionsWanted = order.Select(Function(id) If(String.IsNullOrEmpty(CommanderSettings.GroupOf(id)), "page-" & id, CommanderSettings.GroupOf(id))).Distinct().Count()
        Check("settings:no-empty-group", Not emptySection AndAlso tree.Sections.Length = sectionsWanted, tree.Sections.Length & " sections, " & sectionsWanted & " wanted")
    End Sub

    ' FILEDO-0574: every page of the tree draws its own picture (no two pages share a glyph id) and every id
    ' is a vendored vocabulary drawing the kit can find.
    Private Sub CheckGlyphs(host As CommanderKitHost)
        Dim groups = CommanderSettings.Pages.GroupBy(Function(p) p.Glyph, StringComparer.Ordinal).Where(Function(g) g.Count() > 1)
        Dim shared1 = groups.Select(Function(g) g.Key & " <- " & String.Join("+", g.Select(Function(p) p.Id))).ToList()
        Check("settings:page-glyphs-distinct", shared1.Count = 0, String.Join("; ", shared1))
        Dim catalog As New GlyphCatalog(host)
        Dim unknown = CommanderSettings.Pages.Where(Function(p) catalog.Find(p.Glyph) Is Nothing).Select(Function(p) p.Id & "=" & p.Glyph).ToList()
        Check("settings:page-glyphs-vendored", unknown.Count = 0, String.Join("; ", unknown))
    End Sub

    Private Sub CheckRows(context As SettingsContext)
        Dim bad As New List(Of String)()
        Dim count = 0
        For Each page In CommanderSettings.Pages
            For Each row In CommanderSettings.AllRows(page.Build(context))
                count += 1
                If String.IsNullOrWhiteSpace(row.HelpAnchor) Then bad.Add(page.Id & "/" & row.Id & " help")
                Dim defaultProp = row.GetType().GetProperty("DefaultValue")
                If defaultProp IsNot Nothing AndAlso defaultProp.GetValue(row) Is Nothing Then bad.Add(page.Id & "/" & row.Id & " default")
            Next
        Next
        Check("settings:rows-default-and-help", count > 0 AndAlso bad.Count = 0, count & " rows; " & String.Join(", ", bad.Take(8)))
        Dim generalRows = CommanderSettings.AllRows(CommanderSettings.Entry("general").Build(context)).ToList()
        Dim general = generalRows.Select(Function(r) r.Id).ToList()
        Check("settings:general-rows", general.SequenceEqual({"language", "theme", "scheme", "keymap", "take-over-tc", "first-start"}), String.Join(",", general))
        Dim firstStartRow = TryCast(generalRows.FirstOrDefault(Function(r) r.Id = "first-start"), Sza.UiKit.Model.ActionSetting)
        Dim firstStartDistinct = True
        Dim firstStartDetail = ""
        Dim prevLang = SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName)
        For Each lang In SharedPrefs.Languages
            SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = lang
            Dim rowTitle = CommanderText.T("row.general.firstStart")
            Dim btnTitle = CommanderText.T("row.general.firstStart.btn")
            If String.IsNullOrWhiteSpace(rowTitle) OrElse String.IsNullOrWhiteSpace(btnTitle) OrElse
               rowTitle = "row.general.firstStart" OrElse btnTitle = "row.general.firstStart.btn" OrElse
               String.Equals(rowTitle, btnTitle, StringComparison.OrdinalIgnoreCase) Then
                firstStartDistinct = False
                firstStartDetail &= lang & ":" & rowTitle & "/" & btnTitle & " "
            End If
        Next
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = prevLang
        Dim wiredDistinct = firstStartRow IsNot Nothing AndAlso firstStartRow.Commands IsNot Nothing AndAlso
                            firstStartRow.Commands.Length = 1 AndAlso
                            Not String.Equals(firstStartRow.Caption, firstStartRow.Commands(0).Caption, StringComparison.OrdinalIgnoreCase)
        If Not wiredDistinct Then firstStartDetail &= "wired:" & If(firstStartRow Is Nothing, "missing", firstStartRow.Caption & "/" & String.Join(",", If(firstStartRow.Commands, Array.Empty(Of Sza.UiKit.Model.KitCommand)()).Select(Function(c) c.Caption)))
        Check("settings:first-start-distinct-labels", firstStartDistinct AndAlso wiredDistinct, firstStartDetail)
        Dim expected = CommanderSettings.Pages.Select(Function(p) CommanderHelpContent.SettingsId(p.HelpPageId))
        Dim missing = expected.Where(Function(id) Help.Resolve(id).HelpId <> id).ToList()
        Check("settings:help-page-routes", missing.Count = 0, String.Join(",", missing))
        Dim generalSurface = CommanderHelpContent.SettingsId("general")
        Dim root = Help.Resolve(CommanderSettings.HelpSurface)
        Dim theme = Help.Resolve(generalSurface, "theme")
        Dim unknown = Help.Resolve(generalSurface, "no-such-setting")
        Check("settings:help-address", root.HelpId = generalSurface AndAlso theme.HelpId = generalSurface AndAlso
                                       theme.Anchor = "e-theme" AndAlso unknown.HelpId = generalSurface AndAlso unknown.Anchor = "",
              root.HelpId & " / " & theme.HelpId & "#" & theme.Anchor)
    End Sub

    Private Sub CheckSearch(context As SettingsContext)
        Dim found = CommanderSettings.FindRows(context, "Configuration")
        Check("settings:search-familiar-word", found.Count > 0 AndAlso found.All(Function(f) f.StartsWith("general/", StringComparison.Ordinal)),
              String.Join(",", found))
        Dim none = CommanderSettings.FindRows(context, "zzqx-nothing")
        Check("settings:search-misses", none.Count = 0, String.Join(",", none))
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "ru"
        Dim ru = CommanderSettings.FindRows(context, "Конфигурация")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Check("settings:search-current-language", ru.Any(Function(f) f.StartsWith("general/", StringComparison.Ordinal)), String.Join(",", ru))
    End Sub

    Private Sub CheckOpenings(owner As CommanderWindow)
        Dim ids = {"app.settings"}.Concat(CommanderSettings.Pages.Select(Function(p) CommanderSettings.PageCommandId(p.Id))).ToList()
        Dim runnable = ids.All(Function(id) owner.Actions.Find(id) IsNot Nothing AndAlso owner.Actions.Find(id).CanRun)
        Check("settings:commands", runnable AndAlso owner.Actions.Find("settings.general").Name("en") = "Settings - General", String.Join(",", ids))
        Dim keyed = ids.Where(Function(id) owner.Bindings.KeysFor(id).Count > 0).ToList()
        Check("settings:no-default-key", keyed.Count = 0, String.Join(",", keyed))
        Dim firstItems = owner.MenuLayout().Where(Function(m) m.Item1 = "menu.configuration" OrElse m.Item1 = "menu.options").Select(Function(m) m.Item2(0)).ToList()
        Check("settings:menu-first", firstItems.Count = 1 AndAlso firstItems(0) = "app.settings", String.Join(",", firstItems))
        Dim listed = owner.CommandListRows(owner.CurrentContext()).Any(Function(r) r.Item1.Id = "app.settings")
        Check("settings:command-list", listed)
    End Sub

    Private Sub CheckTiming(host As CommanderKitHost)
        CommanderSettings.Timings.Clear()
        host.TimingComplete("general", KitTimingKind.FirstVisit, host.TimingBegin())
        Check("settings:timing-sink", CommanderSettings.Timings.Count = 1 AndAlso CommanderSettings.Timings(0).StartsWith("FirstVisit general ", StringComparison.Ordinal),
              String.Join(";", CommanderSettings.Timings))
    End Sub

    Private Sub CheckWindow(owner As CommanderWindow)
        Dim first = CommanderSettings.Open(owner, "general")
        Flush()
        Check("settings:window-builds", first IsNot Nothing AndAlso first.CurrentPageId = "general" AndAlso
                                        Not first.IsVisible AndAlso
                                        first.Title.EndsWith(CommanderText.T("settings.title"), StringComparison.Ordinal), If(first?.CurrentPageId, "no window") & " | " & first?.Title)
        Dim second = CommanderSettings.Open(owner, "about")
        Flush()
        Check("settings:one-instance", second Is first AndAlso second.CurrentPageId = "about" AndAlso
                                       Not second.IsVisible AndAlso
                                       Sza.UiKit.Shell.KitApp.OpenWindows.Where(Function(w) w.Spec.Id = CommanderSettings.WindowId).Count() <= 1,
              If(second?.CurrentPageId, "no window"))
        first.Close()
        Flush()
        Check("settings:close-hides", CommanderSettings.Current Is first AndAlso Not CommanderSettings.IsOpenVisible AndAlso Not first.IsVisible)
        Dim again = CommanderSettings.Open(owner)
        Flush()
        Check("settings:reopens-same", again Is first AndAlso CommanderSettings.IsOpenVisible AndAlso Not again.IsVisible AndAlso again.CurrentPageId = "about")
        CommanderSettings.CloseForGood()
        Flush()
        Check("settings:closes-for-good", CommanderSettings.Current Is Nothing)
    End Sub

    Private Sub CheckAboutReset(context As SettingsContext, scratch As String)
        Dim aboutRows = CommanderSettings.AllRows(CommanderSettings.Entry("about").Build(context)).ToList()
        Dim settingsRow = TryCast(aboutRows.FirstOrDefault(Function(r) r.Id = "about-reset-settings"), ActionSetting)
        Dim interfaceRow = TryCast(aboutRows.FirstOrDefault(Function(r) r.Id = "about-reset-interface"), ActionSetting)
        Dim distinctLabels = True
        Dim labelDetail = ""
        Dim prevLang = SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName)
        Try
            For Each lang In SharedPrefs.Languages
                SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = lang
                Dim btn = CommanderText.T("about.resetBtn")
                For Each key In {"about.resetSettings", "about.resetInterface"}
                    Dim rowCap = CommanderText.T(key)
                    If String.IsNullOrWhiteSpace(rowCap) OrElse String.IsNullOrWhiteSpace(btn) OrElse
                       rowCap = key OrElse btn = "about.resetBtn" OrElse
                       String.Equals(rowCap, btn, StringComparison.OrdinalIgnoreCase) Then
                        distinctLabels = False
                        labelDetail &= lang & ":" & rowCap & "/" & btn & " "
                    End If
                Next
            Next
        Finally
            SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = prevLang
        End Try
        Dim rowsOk = settingsRow IsNot Nothing AndAlso settingsRow.Commands IsNot Nothing AndAlso settingsRow.Commands.Length = 1 AndAlso
                     interfaceRow IsNot Nothing AndAlso interfaceRow.Commands IsNot Nothing AndAlso interfaceRow.Commands.Length = 1 AndAlso
                     distinctLabels
        Check("settings:about-reset-rows", rowsOk, labelDetail)

        ' Test ResetInterface preserves language, open tabs, hotlist, pinned, keys, ops, temp and user commands.
        Dim ifaceDir = Path.Combine(scratch, "about-reset-interface")
        Dim ifaceStore As New SettingsStore(ifaceDir, "SELFTEST-PC")
        PopulateResetStore(ifaceStore, ifaceDir, "C:\keep-tab-iface")
        Dim ifaceWin As New CommanderWindow(ifaceStore)
        Dim savedPrefs = New Dictionary(Of String, Object)(SharedPrefs.ValuesForTest)
        Try
            SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "ru"
            SharedPrefs.ValuesForTest(SharedPrefs.ThemeValueName) = "dark"
            CommanderReset.ResetInterface(ifaceWin)
            Dim sh = ifaceStore.SharedPart
            Dim pc = ifaceStore.PcPart
            Dim panels = WindowPanels.FromJson(pc.GetNode("panels.window1"), 20)
            Dim customBarGone = Not File.Exists(Path.Combine(ifaceDir, BarLibrary.BarsFolderName, "custom.json"))
            Dim starterExists = File.Exists(Path.Combine(ifaceDir, BarLibrary.BarsFolderName, "center.json"))
            Dim userCmdKept = File.Exists(Path.Combine(ifaceDir, BarLibrary.UserCommandsFileName))
            Dim tabKept = panels.Left.Tabs.Any(Function(t) String.Equals(t.Folder, "C:\keep-tab-iface", StringComparison.OrdinalIgnoreCase))
            Dim ok = SharedPrefs.ThemeChoice() = "auto" AndAlso
                     SharedPrefs.Language() = "ru" AndAlso
                     Not sh.HasKey("look.scheme") AndAlso
                     Not sh.HasKey("layout.menu") AndAlso
                     Not sh.HasKey("colours.rulesOff") AndAlso
                     Not sh.HasKey("bars.center") AndAlso
                     Not sh.HasKey(CommanderKitHost.NavSetting) AndAlso
                     Not pc.HasKey("window.left") AndAlso
                     Not pc.HasKey("placement.commander.settings") AndAlso
                     Not panels.Stacked AndAlso
                     Math.Abs(panels.Ratio - 0.5) < 0.001 AndAlso
                     panels.Left.ViewMode = PanelViewMode.Full AndAlso
                     tabKept AndAlso
                     customBarGone AndAlso starterExists AndAlso userCmdKept AndAlso
                     sh.HasKey(Hotlist.SettingName) AndAlso
                     sh.HasKey(PinnedFolders.Setting) AndAlso
                     sh.GetString("keys.scheme") = "nc" AndAlso
                     Not sh.GetFlag("files.recycle", True) AndAlso
                     pc.GetString(CommanderTemp.FolderSetting) = "C:\temp"
            Check("settings:about-reset-interface", ok,
                  $"theme={SharedPrefs.ThemeChoice()} lang={SharedPrefs.Language()} stacked={panels.Stacked} ratio={panels.Ratio} view={panels.Left.ViewMode} tab={tabKept} customGone={customBarGone} starter={starterExists} userCmd={userCmdKept}")
        Finally
            ifaceWin.Close()
            SharedPrefs.ValuesForTest = savedPrefs
        End Try

        ' Test ResetSettings clears keys/ops/temp/tc and finish sound, preserves language, firstStart, hotlist, pinned, workspaces, user commands, receivedSeenUtc and tabs.
        Dim fullDir = Path.Combine(scratch, "about-reset-settings")
        Dim fullStore As New SettingsStore(fullDir, "SELFTEST-PC")
        PopulateResetStore(fullStore, fullDir, "C:\keep-tab-full")
        fullStore.SharedPart.SetFlag(FirstStartScreen.ShownSetting, True)
        fullStore.SharedPart.SetString(WorkspaceList.Setting, "[]")
        fullStore.SharedPart.Save()
        fullStore.PcPart.SetString("receivedSeenUtc", "2026-01-01")
        fullStore.PcPart.SetString(SettingsPageAdvanced.PointedTcSetting, "C:\tc")
        fullStore.PcPart.Save()
        Dim fullWin As New CommanderWindow(fullStore)
        Dim savedPrefs2 = New Dictionary(Of String, Object)(SharedPrefs.ValuesForTest)
        Try
            SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "ru"
            SharedPrefs.ValuesForTest(SharedPrefs.ThemeValueName) = "dark"
            SharedPrefs.SetFinishSound(True)
            SharedPrefs.SetFinishNotice(False)
            CommanderReset.ResetSettings(fullWin)
            Dim sh = fullStore.SharedPart
            Dim pc = fullStore.PcPart
            Dim panels = WindowPanels.FromJson(pc.GetNode("panels.window1"), 20)
            Dim tabKept = panels.Left.Tabs.Any(Function(t) String.Equals(t.Folder, "C:\keep-tab-full", StringComparison.OrdinalIgnoreCase))
            Dim userCmdKept = File.Exists(Path.Combine(fullDir, BarLibrary.UserCommandsFileName))
            Dim ok = SharedPrefs.ThemeChoice() = "auto" AndAlso
                     SharedPrefs.Language() = "ru" AndAlso
                     Not sh.HasKey("keys.scheme") AndAlso
                     Not sh.HasKey("files.recycle") AndAlso
                     Not pc.HasKey(CommanderTemp.FolderSetting) AndAlso
                     Not pc.HasKey(SettingsPageAdvanced.PointedTcSetting) AndAlso
                     Not SharedPrefs.FinishSound() AndAlso
                     SharedPrefs.FinishNotice() AndAlso
                     sh.GetFlag(FirstStartScreen.ShownSetting, False) AndAlso
                     sh.HasKey(Hotlist.SettingName) AndAlso
                     sh.HasKey(PinnedFolders.Setting) AndAlso
                     sh.HasKey(WorkspaceList.Setting) AndAlso
                     userCmdKept AndAlso
                     pc.GetString("receivedSeenUtc") = "2026-01-01" AndAlso
                     tabKept
            Check("settings:about-reset-settings", ok,
                  $"theme={SharedPrefs.ThemeChoice()} lang={SharedPrefs.Language()} sound={SharedPrefs.FinishSound()} notice={SharedPrefs.FinishNotice()} tab={tabKept} userCmd={userCmdKept}")
        Finally
            fullWin.Close()
            SharedPrefs.ValuesForTest = savedPrefs2
        End Try

        ' Test ConfirmResetOverride: False keeps layout.menu=False; True resets it.
        Dim confirmDir = Path.Combine(scratch, "about-reset-confirm")
        Dim confirmStore As New SettingsStore(confirmDir, "SELFTEST-PC")
        confirmStore.SharedPart.SetFlag(LookOptions.MenuSetting, False)
        confirmStore.SharedPart.Save()
        Dim confirmWin As New CommanderWindow(confirmStore)
        Dim confirmHost = New CommanderKitHost(confirmStore)
        Dim confirmCtx As New SettingsContext With {.Host = confirmHost, .Window = Function() confirmWin}
        Dim savedOverride = SettingsPageAbout.ConfirmResetOverride
        Dim savedPrefs3 = New Dictionary(Of String, Object)(SharedPrefs.ValuesForTest)
        Try
            Dim built = DirectCast(SettingsPageAbout.Build(confirmCtx), SettingsPage)
            Dim cmd = CommanderSettings.AllRows(built).OfType(Of ActionSetting)().First(Function(r) r.Id = "about-reset-interface").Commands(0)
            SettingsPageAbout.ConfirmResetOverride = Function(id, q) False
            cmd.Run(New CommandContext(Array.Empty(Of String)(), Array.Empty(Of Object)(), Nothing)).GetAwaiter().GetResult()
            Dim keptOnCancel = Not confirmStore.SharedPart.GetFlag(LookOptions.MenuSetting, True)
            SettingsPageAbout.ConfirmResetOverride = Function(id, q) True
            cmd.Run(New CommandContext(Array.Empty(Of String)(), Array.Empty(Of Object)(), Nothing)).GetAwaiter().GetResult()
            Dim clearedOnConfirm = Not confirmStore.SharedPart.HasKey(LookOptions.MenuSetting)
            Check("settings:about-reset-confirm", keptOnCancel AndAlso clearedOnConfirm,
                  $"keptOnCancel={keptOnCancel} clearedOnConfirm={clearedOnConfirm}")
        Finally
            SettingsPageAbout.ConfirmResetOverride = savedOverride
            confirmWin.Close()
            confirmHost.Dispose()
            SharedPrefs.ValuesForTest = savedPrefs3
        End Try
    End Sub

    Private Sub PopulateResetStore(store As SettingsStore, folder As String, tabFolder As String)
        Dim sh = store.SharedPart
        sh.SetString("look.scheme", "custom")
        sh.SetFlag("layout.menu", False)
        sh.SetString("colours.rulesOff", "age.day")
        sh.SetFlag("bars.center", False)
        sh.SetString(CommanderKitHost.NavSetting, "{}")
        sh.SetString(Hotlist.SettingName, "[]")
        sh.SetString(PinnedFolders.Setting, "[]")
        sh.SetString("keys.scheme", "nc")
        sh.SetFlag("files.recycle", False)
        sh.Save()

        Dim pc = store.PcPart
        pc.SetNumber("window.left", 123)
        pc.SetString("placement.commander.settings", "{}")
        pc.SetString(CommanderTemp.FolderSetting, "C:\temp")
        Dim panels As New WindowPanels() With {.Stacked = True, .Ratio = 0.25}
        panels.Left.Tabs.Add(New PanelTab(tabFolder))
        panels.Left.ViewMode = PanelViewMode.Brief
        panels.Right.Tabs.Add(New PanelTab("C:\"))
        pc.SetNode("panels.window1", panels.ToJson())
        pc.Save()

        Dim barsDir = Path.Combine(folder, BarLibrary.BarsFolderName)
        Directory.CreateDirectory(barsDir)
        File.WriteAllText(Path.Combine(barsDir, "custom.json"), "{}")
        File.WriteAllText(Path.Combine(folder, BarLibrary.UserCommandsFileName), "{}")
    End Sub

    Private Sub Flush()
        Dispatcher.CurrentDispatcher.Invoke(Sub()
                                            End Sub, DispatcherPriority.ContextIdle)
    End Sub

End Module
