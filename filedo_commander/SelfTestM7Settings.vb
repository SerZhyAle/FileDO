Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes
Imports System.Windows.Threading
Imports Sza.UiKit.Glyphs
Imports Sza.UiKit.Model

' Self-test for M7 Settings pages (FILEDO-1535):
' - Look > Columns (SettingsPageColumns)
' - Programs > Add-ons (SettingsPageAddons)
' Verifies rail placement, each page's own help route, distinct vendored glyphs, column view
' visibility/edit/reset/persistence, add-on install/toggle/timeout/remove/Store policy,
' and 5-language text completeness and Settings search.
Friend Module SelfTestM7Settings

    Private ReadOnly NewPages As String() = {SettingsPageColumns.PageId, SettingsPageAddons.PageId}

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check("m7-settings:" & name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "m7-settings")
        Directory.CreateDirectory(root)
        Dim store As New SettingsStore(Path.Combine(root, "settings"), "SELFTEST-PC")
        Dim addonDir = Path.Combine(root, "addons-store")
        Directory.CreateDirectory(addonDir)
        Dim savedAddonDir = AddonStore.DefaultFolderOverride
        Dim savedStoreFlag = PackagingInfo.OverrideForTest
        Dim savedLang = SharedPrefs.LanguageOverride
        Dim savedPicker = SettingsPageAddons.PickManifestOverride
        Dim savedHeadless = CommanderSettings.HeadlessForTest
        CommanderSettings.HeadlessForTest = True
        AddonStore.DefaultFolderOverride = addonDir
        AddonRegistry.UseStore(New AddonStore(addonDir))
        Dim w As New CommanderWindow(store) With {.ProgramsInline = True}
        Dim host = CommanderSettings.KitHost(store)
        CommanderSettings.UseStore(store)
        Dim context As New SettingsContext With {.Host = host, .Window = Function() w}
        Try
            CheckPagesOpen(w, host)
            CheckColumnsVisibility(w, store, context)
            CheckColumnsEditAndReset(w, store)
            CheckAddonsLifecycle(root)
            CheckAddonsStorePolicy(context, root)
            CheckSearchInFiveLanguages(context)
        Finally
            SettingsPageAddons.PickManifestOverride = savedPicker
            PackagingInfo.OverrideForTest = savedStoreFlag
            SharedPrefs.LanguageOverride = savedLang
            CommanderSettings.CloseForGood()
            Flush()
            w.Close()
            AddonStore.DefaultFolderOverride = savedAddonDir
            AddonRegistry.ResetStoreForTest()
            CommanderSettings.HeadlessForTest = savedHeadless
        End Try
    End Sub

    Private Sub CheckPagesOpen(w As CommanderWindow, host As CommanderKitHost)
        Dim opened As New List(Of String)()
        For Each id In NewPages
            Dim window = CommanderSettings.Open(w, id)
            Flush()
            If window IsNot Nothing AndAlso window.CurrentPageId = id Then opened.Add(id)
        Next
        Dim colEntry = CommanderSettings.Entry(SettingsPageColumns.PageId)
        Dim addonEntry = CommanderSettings.Entry(SettingsPageAddons.PageId)
        Dim groupsOk = CommanderSettings.GroupOf(SettingsPageColumns.PageId) = "look" AndAlso
                       CommanderSettings.GroupOf(SettingsPageAddons.PageId) = "programs"
        Dim helpIdsOk = colEntry IsNot Nothing AndAlso colEntry.HelpPageId = SettingsPageColumns.PageId AndAlso
                        addonEntry IsNot Nothing AndAlso addonEntry.HelpPageId = SettingsPageAddons.PageId AndAlso
                        Help.Resolve(CommanderHelpContent.SettingsId(colEntry.HelpPageId)).HelpId = CommanderHelpContent.SettingsId(SettingsPageColumns.PageId) AndAlso
                        Help.Resolve(CommanderHelpContent.SettingsId(addonEntry.HelpPageId)).HelpId = CommanderHelpContent.SettingsId(SettingsPageAddons.PageId)
        Dim catalog As New GlyphCatalog(host)
        Dim allDistinct = CommanderSettings.Pages.GroupBy(Function(p) p.Glyph, StringComparer.Ordinal).All(Function(g) g.Count() = 1)
        Dim glyphsOk = colEntry IsNot Nothing AndAlso addonEntry IsNot Nothing AndAlso
                       catalog.Find(colEntry.Glyph) IsNot Nothing AndAlso catalog.Find(addonEntry.Glyph) IsNot Nothing AndAlso
                       allDistinct
        Dim localOk = CommanderSettingsTransfer.LocalPages.Contains(SettingsPageAddons.PageId)
        Check("pages-open", opened.Count = NewPages.Length AndAlso groupsOk AndAlso helpIdsOk AndAlso glyphsOk AndAlso localOk,
              $"opened={String.Join(",", opened)} groups={groupsOk} help={helpIdsOk} glyphs={glyphsOk} local={localOk}")
    End Sub

    Private Sub CheckColumnsVisibility(w As CommanderWindow, store As SettingsStore, context As SettingsContext)
        Dim page = DirectCast(SettingsPageColumns.Build(context), ListPage)
        Dim rows = CommanderSettings.AllRows(page).OfType(Of BoolSetting)().
            Where(Function(r) r.Id.StartsWith("colview-", StringComparison.Ordinal)).ToList()
        Dim expectedIds = SettingsPageColumns.BuiltInViewIds.Select(Function(id) "colview-" & id).ToList()
        Dim orderOk = rows.Select(Function(r) r.Id).SequenceEqual(expectedIds) AndAlso rows.Count = 14

        Dim folderRow = rows.FirstOrDefault(Function(r) r.Id = "colview-folder-sizes")
        Dim photoRow = rows.FirstOrDefault(Function(r) r.Id = "colview-photo-date-size")
        Dim musicRow = rows.FirstOrDefault(Function(r) r.Id = "colview-music-tags")
        Dim defaultsOk = folderRow IsNot Nothing AndAlso photoRow IsNot Nothing AndAlso musicRow IsNot Nothing AndAlso
                         folderRow.DefaultValue.Invoke() AndAlso folderRow.Read.Invoke() AndAlso
                         photoRow.DefaultValue.Invoke() AndAlso photoRow.Read.Invoke() AndAlso
                         Not musicRow.DefaultValue.Invoke() AndAlso Not musicRow.Read.Invoke() AndAlso
                         rows.Skip(2).All(Function(r) Not r.DefaultValue.Invoke())

        musicRow.Write.Invoke(True)
        folderRow.Write.Invoke(False)
        Dim reloaded = ColumnViewStore.Load(store.SharedPart)
        Dim persistedOk = reloaded.FindById("music-tags").Visible AndAlso
                          Not reloaded.FindById("folder-sizes").Visible AndAlso
                          musicRow.Read.Invoke() AndAlso Not folderRow.Read.Invoke()

        musicRow.Write.Invoke(musicRow.DefaultValue.Invoke())
        folderRow.Write.Invoke(folderRow.DefaultValue.Invoke())
        Dim resetOk = Not musicRow.Read.Invoke() AndAlso folderRow.Read.Invoke()

        Check("columns-visibility", orderOk AndAlso defaultsOk AndAlso persistedOk AndAlso resetOk,
              $"order={orderOk} defaults={defaultsOk} persisted={persistedOk} reset={resetOk}")
    End Sub

    Private Sub CheckColumnsEditAndReset(w As CommanderWindow, store As SettingsStore)
        Dim problemField As String = Nothing
        Dim emptyErr = SettingsPageColumns.SaveViewColumns(w, "comments", "Comments", "   ", True, problemField)
        Dim emptyRejected = emptyErr IsNot Nothing AndAlso problemField = "columns"

        Dim badErr = SettingsPageColumns.SaveViewColumns(w, "comments", "Comments", "std.name bogus.field", True, problemField)
        Dim badRejected = badErr IsNot Nothing AndAlso problemField = "columns"

        Dim okErr = SettingsPageColumns.SaveViewColumns(w, "comments", "My comments", "std.name, filedo.comment; std.size", True, problemField)
        Dim edited = w.ColumnViews.FindById("comments")
        Dim editOk = okErr Is Nothing AndAlso edited.CustomName = "My comments" AndAlso edited.Visible AndAlso
                     edited.Columns.Select(Function(c) c.FieldId).SequenceEqual({"std.name", "filedo.comment", "std.size"})
        Dim reloaded = ColumnViewStore.Load(store.SharedPart).FindById("comments")
        Dim editPersisted = reloaded IsNot Nothing AndAlso reloaded.CustomName = "My comments" AndAlso reloaded.Visible AndAlso
                            reloaded.Columns.Count = 3

        edited.Widths("std.name") = 250
        edited.SortFieldId = "std.size"
        edited.SortDescending = True
        Dim folderView = w.ColumnViews.FindById("folder-sizes")
        folderView.Widths("std.name") = 300
        Dim resetOne = SettingsPageColumns.ResetViewWidthsAndSort(w, "comments")
        Dim resetOneOk = resetOne AndAlso edited.Widths.Count = 0 AndAlso
                         edited.SortFieldId = StandardColumnProvider.NameField AndAlso Not edited.SortDescending AndAlso
                         folderView.Widths.Count = 1

        Dim resetAllCount = SettingsPageColumns.ResetAllWidthsAndSort(w)
        Dim resetAllOk = resetAllCount = w.ColumnViews.Views.Count AndAlso
                         w.ColumnViews.Views.All(Function(v) v.Widths.Count = 0 AndAlso v.SortFieldId = StandardColumnProvider.NameField AndAlso Not v.SortDescending)

        Dim restoreOk = SettingsPageColumns.ResetViewToDefault(w, "comments") AndAlso
                        String.IsNullOrEmpty(edited.CustomName) AndAlso
                        Not edited.Visible AndAlso
                        edited.Columns.Count = 5

        Check("columns-edit-and-reset", emptyRejected AndAlso badRejected AndAlso editOk AndAlso editPersisted AndAlso resetOneOk AndAlso resetAllOk AndAlso restoreOk,
              $"empty={emptyRejected} bad={badRejected} edit={editOk} persisted={editPersisted} resetOne={resetOneOk} resetAll={resetAllOk} restore={restoreOk}")
    End Sub

    Private Sub CheckAddonsLifecycle(root As String)
        Dim initialItems = SettingsPageAddons.BuildItems()
        Dim hasStarters = StarterColumnAddons.StarterIds.All(Function(id) initialItems.Any(Function(i) i.Id = id AndAlso i.IsStarter))

        Dim extDir = Path.Combine(root, "ext-addon")
        Directory.CreateDirectory(extDir)
        Dim manifestPath = Path.Combine(extDir, "addon.json")
        Dim manifest As New JsonObject() From {
            {"manifestVersion", 1},
            {"channelVersion", AddonChannel.Version},
            {"id", "selftest-m7-sample"},
            {"name", "M7 Sample Add-on"},
            {"version", "1.0.0"},
            {"kinds", New JsonArray(AddonKind.Action)},
            {"executable", Environment.ProcessPath},
            {"arguments", New JsonArray(SampleAddon.SampleArgument)},
            {"defaultTimeoutSeconds", 12},
            {"actions", New JsonArray(New JsonObject() From {{"id", "ping"}, {"name", "Ping"}, {"scope", "any"}})}
        }
        File.WriteAllText(manifestPath, manifest.ToJsonString())

        Dim wdxPath = Path.Combine(extDir, "bad.wdx")
        File.WriteAllText(wdxPath, "fake")
        Dim badManifestPath = Path.Combine(extDir, "bad.json")
        Dim badManifest As New JsonObject() From {
            {"manifestVersion", 1},
            {"channelVersion", AddonChannel.Version},
            {"id", "selftest-m7-bad"},
            {"name", "Bad Plugin"},
            {"version", "1.0.0"},
            {"kinds", New JsonArray(AddonKind.Action)},
            {"executable", wdxPath},
            {"actions", New JsonArray(New JsonObject() From {{"id", "x"}, {"name", "X"}, {"scope", "any"}})}
        }
        File.WriteAllText(badManifestPath, badManifest.ToJsonString())

        Dim problem As String = Nothing
        Dim wdxRejected = SettingsPageAddons.InstallFromPath(badManifestPath, problem) Is Nothing

        Dim installed = SettingsPageAddons.InstallFromPath(manifestPath, problem)
        Dim installOk = installed IsNot Nothing AndAlso problem Is Nothing AndAlso
                        SettingsPageAddons.BuildItems().Any(Function(i) i.Id = "selftest-m7-sample" AndAlso i.Enabled AndAlso Not i.IsStarter)

        Dim offOk = SettingsPageAddons.SetAddonEnabled("selftest-m7-sample", False, problem) AndAlso
                    Not SettingsPageAddons.BuildItems().First(Function(i) i.Id = "selftest-m7-sample").Enabled
        Dim onOk = SettingsPageAddons.SetAddonEnabled("selftest-m7-sample", True, problem) AndAlso
                   SettingsPageAddons.BuildItems().First(Function(i) i.Id = "selftest-m7-sample").Enabled

        Dim timeoutLowRefused = Not SettingsPageAddons.SetAddonTimeout("selftest-m7-sample", 0, problem)
        Dim timeoutHighRefused = Not SettingsPageAddons.SetAddonTimeout("selftest-m7-sample", 999, problem)
        Dim timeoutSetOk = SettingsPageAddons.SetAddonTimeout("selftest-m7-sample", 45, problem) AndAlso
                           SettingsPageAddons.BuildItems().First(Function(i) i.Id = "selftest-m7-sample").TimeoutSeconds = 45

        Dim starterRefused = Not SettingsPageAddons.RemoveAddon(StarterColumnAddons.ImageId, problem)
        Dim removeOk = SettingsPageAddons.RemoveAddon("selftest-m7-sample", problem) AndAlso
                       Not SettingsPageAddons.BuildItems().Any(Function(i) i.Id = "selftest-m7-sample") AndAlso
                       File.Exists(manifestPath)

        Check("addons-lifecycle", hasStarters AndAlso wdxRejected AndAlso installOk AndAlso offOk AndAlso onOk AndAlso
              timeoutLowRefused AndAlso timeoutHighRefused AndAlso timeoutSetOk AndAlso starterRefused AndAlso removeOk,
              $"starters={hasStarters} wdx={wdxRejected} install={installOk} toggle={offOk AndAlso onOk} timeout={timeoutLowRefused AndAlso timeoutHighRefused AndAlso timeoutSetOk} starterRef={starterRefused} remove={removeOk}")
    End Sub

    Private Sub CheckAddonsStorePolicy(context As SettingsContext, root As String)
        Dim saved = PackagingInfo.OverrideForTest
        Try
            PackagingInfo.OverrideForTest = True
            Dim page = DirectCast(SettingsPageAddons.Build(context), ListPage)
            Dim rows = CommanderSettings.AllRows(page).ToList()
            Dim notice = TryCast(rows.FirstOrDefault(Function(r) r.Id = "addons-store-notice"), InfoSetting)
            Dim install = TryCast(rows.FirstOrDefault(Function(r) r.Id = "addons-install"), ActionSetting)
            Dim noticeOk = notice IsNot Nothing AndAlso notice.VisibleWhen IsNot Nothing AndAlso notice.VisibleWhen.Invoke() AndAlso
                           notice.Value.Invoke() = AddonTexts.T("addon.storeBlocked")
            Dim installDisabled = install IsNot Nothing AndAlso install.EnabledWhen IsNot Nothing AndAlso Not install.EnabledWhen.Invoke()
            Dim problem As String = Nothing
            Dim dummyManifest = Path.Combine(root, "ext-addon", "addon.json")
            Dim refused = SettingsPageAddons.InstallFromPath(dummyManifest, problem) Is Nothing AndAlso Not String.IsNullOrEmpty(problem)
            Check("addons-store-policy", noticeOk AndAlso installDisabled AndAlso refused,
                  $"notice={noticeOk} disabled={installDisabled} refused={refused}")
        Finally
            PackagingInfo.OverrideForTest = saved
        End Try
    End Sub

    Private Sub CheckSearchInFiveLanguages(context As SettingsContext)
        Dim missingTexts = SettingsTexts.Missing()
        Dim previous = SharedPrefs.LanguageOverride
        Dim lost As New List(Of String)()
        Dim badMeta As New List(Of String)()
        Try
            For Each lang In SharedPrefs.Languages
                SharedPrefs.LanguageOverride = lang
                For Each pageId In NewPages
                    For Each row In CommanderSettings.AllRows(CommanderSettings.Entry(pageId).Build(context))
                        If lang = "en" Then
                            If String.IsNullOrWhiteSpace(row.HelpAnchor) Then badMeta.Add(pageId & "/" & row.Id & ":help")
                            Dim defaultProp = row.GetType().GetProperty("DefaultValue")
                            If defaultProp IsNot Nothing AndAlso defaultProp.GetValue(row) Is Nothing Then badMeta.Add(pageId & "/" & row.Id & ":default")
                        End If
                        If Not CommanderSettings.FindRows(context, row.Caption).Contains(pageId & "/" & row.Id) Then
                            lost.Add(lang & ":" & pageId & "/" & row.Id)
                        End If
                    Next
                Next
                Dim kwCols = SettingsTexts.Words("kw.columnViews")
                If kwCols.Length = 0 OrElse Not CommanderSettings.FindRows(context, kwCols(0)).Any(Function(f) f.StartsWith("columns/", StringComparison.Ordinal)) Then
                    lost.Add(lang & ":kw.columnViews")
                End If
                Dim kwAddons = SettingsTexts.Words("kw.addons")
                If kwAddons.Length = 0 OrElse Not CommanderSettings.FindRows(context, kwAddons(0)).Any(Function(f) f.StartsWith("add-ons/", StringComparison.Ordinal)) Then
                    lost.Add(lang & ":kw.addons")
                End If
            Next
            SharedPrefs.LanguageOverride = "en"
            Dim configHits = CommanderSettings.FindRows(context, "Configuration")
            Dim configOk = configHits.Count > 0 AndAlso configHits.All(Function(f) f.StartsWith("general/", StringComparison.Ordinal))
            Check("search-5langs", missingTexts.Count = 0 AndAlso badMeta.Count = 0 AndAlso lost.Count = 0 AndAlso configOk,
                  $"missing={missingTexts.Count} meta={String.Join(",", badMeta.Take(6))} lost={String.Join(",", lost.Take(8))} configOk={configOk}")
        Finally
            SharedPrefs.LanguageOverride = previous
        End Try
    End Sub

    Private Sub Flush()
        Dim frame As New DispatcherFrame()
        Dispatcher.CurrentDispatcher.BeginInvoke(DispatcherPriority.Background,
            New Action(Sub() frame.Continue = False))
        Dispatcher.PushFrame(frame)
    End Sub

End Module
