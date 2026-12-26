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

    Private Sub Flush()
        Dispatcher.CurrentDispatcher.Invoke(Sub()
                                            End Sub, DispatcherPriority.ContextIdle)
    End Sub

End Module
