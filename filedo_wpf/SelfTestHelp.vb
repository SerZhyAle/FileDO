Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.RegularExpressions
Imports System.Windows.Automation
Imports System.Windows.Controls
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' The in-app help against the contract (SP-0168; CONTEXT-HELP rule 19 and rung 1 of section 4).
' Ports filedo_win_vb/SelfTestHelp.vb to the WPF shell and Sza.UiKit specs.
Public Module SelfTestHelp

    Private Function HelpBaseline() As List(Of String)
        Dim lines As New List(Of String)()
        Dim root = Help.Root()
        ' An installed copy ships the help folder without this build-time list: read the embedded one then.
        If root = "" OrElse Not File.Exists(Path.Combine(root, "help-baseline.txt")) Then
            Using stream = GetType(HelpMap).Assembly.GetManifestResourceStream("FileDOWpf.help-baseline.txt")
                If stream IsNot Nothing Then
                    Using reader As New StreamReader(stream)
                        While Not reader.EndOfStream
                            Dim t = If(reader.ReadLine(), "").Trim()
                            If t <> "" AndAlso Not t.StartsWith("#", StringComparison.Ordinal) Then lines.Add(t)
                        End While
                    End Using
                End If
            End Using
            Return lines
        End If
        Dim f = Path.Combine(root, "help-baseline.txt")
        If Not File.Exists(f) Then Return lines
        For Each ln In File.ReadAllLines(f)
            Dim t = ln.Trim()
            If t <> "" AndAlso Not t.StartsWith("#", StringComparison.Ordinal) Then lines.Add(t)
        Next
        Return lines
    End Function

    Private Function Few(items As IEnumerable(Of String)) As String
        Return String.Join(", ", items.Take(8).ToArray())
    End Function

    Friend Sub RunChecks(check As Action(Of String, Boolean, String))
        Help.ResetForTest()
        Dim map = Help.Map()
        check("help:map-loads", map IsNot Nothing AndAlso map.SchemaVersion = 1 AndAlso map.Surfaces.Count > 0, Help.Root())
        If map Is Nothing Then Return
        Using host As New FileDoKitHost()
            CheckHelpMapAgainstSource(check, host, map)
            CheckHelpContent(check)
            CheckHelpResolver(check, map)
            CheckHelpKeyAndButton(check, host)
            CheckHelpPages(check)
            CheckHelpStrings(check)
        End Using
    End Sub

    Private Sub CheckHelpMapAgainstSource(check As Action(Of String, Boolean, String), host As FileDoKitHost, map As HelpMap)
        Dim baseline = HelpBaseline()
        Dim en = Localization.GetDict("en")
        Dim tree = ShellWindowSpec.BuildNavTree(host)
        Dim railKeys As New List(Of String)()
        If tree.Sections IsNot Nothing Then
            For Each sec In tree.Sections
                If sec.Entries Is Nothing Then Continue For
                For Each entry In sec.Entries
                    ' The Commander button (FILEDO-0508) starts another program: no page here, so no map row,
                    ' and it is in the rail only where Commander is installed.
                    If entry.Id = "rail_job_commander" Then Continue For
                    railKeys.Add(entry.Id)
                Next
            Next
        End If

        check("help:rail-rows", railKeys.All(Function(k) map.ByRail(k) IsNot Nothing),
              Few(railKeys.Where(Function(k) map.ByRail(k) Is Nothing)))
        check("help:no-ghost-rail-rows",
              map.Surfaces.All(Function(s) s.Rail = "" OrElse railKeys.Contains(s.Rail)),
              Few(map.Surfaces.Where(Function(s) s.Rail <> "" AndAlso Not railKeys.Contains(s.Rail)).Select(Function(s) s.Id)))
        check("help:ids-unique", map.Surfaces.Select(Function(s) s.Id).Distinct().Count() = map.Surfaces.Count, "")

        Dim catalog = ShellWindowSpec.CreateCatalog(host)
        Dim shellSpec = catalog.Find("filedo.shell")
        Dim dmSpec = catalog.Find("filedo.disk-manager")
        Dim dmSettingsSpec = catalog.Find("filedo.disk-settings")
        check("help:window-specs",
              shellSpec IsNot Nothing AndAlso shellSpec.HelpSurface = "shell" AndAlso map.ById("shell") IsNot Nothing AndAlso
              dmSpec IsNot Nothing AndAlso dmSpec.HelpSurface = "disk-manager" AndAlso map.ById("disk-manager") IsNot Nothing AndAlso
              dmSettingsSpec IsNot Nothing AndAlso dmSettingsSpec.HelpSurface = "disk.settings" AndAlso map.ById("disk.settings") IsNot Nothing,
              "shell, disk-manager, disk.settings registered")

        Dim forms = New String() {"layer", "page", "both", "inherit", "none"}
        check("help:forms", map.Surfaces.All(Function(s) forms.Contains(s.Form)), Few(map.Surfaces.Where(Function(s) Not forms.Contains(s.Form)).Select(Function(s) s.Id)))
        check("help:reasons", map.Surfaces.Where(Function(s) s.Form = "inherit" OrElse s.Form = "none").All(Function(s) s.Reason.Trim() <> ""),
              Few(map.Surfaces.Where(Function(s) (s.Form = "inherit" OrElse s.Form = "none") AndAlso s.Reason.Trim() = "").Select(Function(s) s.Id)))
        check("help:inherit-parents", map.Surfaces.Where(Function(s) s.Form = "inherit").All(Function(s) InheritsFromPage(map, s)),
              Few(map.Surfaces.Where(Function(s) s.Form = "inherit" AndAlso Not InheritsFromPage(map, s)).Select(Function(s) s.Id)))
        check("help:names", map.Surfaces.All(Function(s) en.ContainsKey(s.NameKey) AndAlso en(s.NameKey) = s.Name),
              Few(map.Surfaces.Where(Function(s) Not (en.ContainsKey(s.NameKey) AndAlso en(s.NameKey) = s.Name)).Select(Function(s) s.Id)))
        check("help:page-rows-have-ids", map.Surfaces.Where(Function(s) s.Form = "page" OrElse s.Form = "both").All(Function(s) s.HelpId <> ""), "")

        Dim pageRows = map.Surfaces.Where(Function(s) s.HelpId <> "").Select(Function(s) s.HelpId).Distinct().ToList()
        Dim unwritten = pageRows.Where(Function(h) HelpContent.PageById(h) Is Nothing).ToList()
        Dim owedPages = baseline.Where(Function(b) b.StartsWith("page ", StringComparison.Ordinal)).Select(Function(b) b.Substring(5)).ToList()
        check("help:pages-written-or-baselined", unwritten.All(Function(h) owedPages.Contains(h)), Few(unwritten.Where(Function(h) Not owedPages.Contains(h))))
        check("help:baseline-pages-not-stale", owedPages.All(Function(h) unwritten.Contains(h)), Few(owedPages.Where(Function(h) Not unwritten.Contains(h))))
        check("help:fallbacks-written", map.Surfaces.Where(Function(s) s.Fallback <> "").All(Function(s) HelpContent.PageById(s.Fallback) IsNot Nothing), "")

        Dim knownKinds = New String() {"page ", "ask ", "absent "}
        check("help:baseline-known-lines", baseline.All(Function(b) knownKinds.Any(Function(k) b.StartsWith(k, StringComparison.Ordinal))),
              Few(baseline.Where(Function(b) Not knownKinds.Any(Function(k) b.StartsWith(k, StringComparison.Ordinal)))))
    End Sub

    Private Function InheritsFromPage(map As HelpMap, s As HelpSurface) As Boolean
        Dim cur = s
        For i = 1 To 8
            If cur.Form <> "inherit" Then Return cur.Form = "page" OrElse cur.Form = "both" OrElse cur.Form = "layer"
            cur = map.ById(cur.Parent)
            If cur Is Nothing Then Return False
        Next
        Return False
    End Function

    Private Sub CheckHelpContent(check As Action(Of String, Boolean, String))
        Dim pages = HelpContent.Pages
        check("help:pages-unique", pages.Select(Function(p) p.Id).Distinct().Count() = pages.Length, "")
        Dim en = Localization.GetDict("en")
        For Each p In pages
            Dim ids = p.Elements.Select(Function(e) e.Id).ToList()
            check("help:content:" & p.Id & ":elements", ids.Distinct().Count() = ids.Count AndAlso ids.Contains("help"), "")
            check("help:content:" & p.Id & ":steps", p.StepKeys.Length <= 7, p.StepKeys.Length.ToString())
            Dim badRefs As New List(Of String)()
            For Each k In p.StepKeys
                For Each m As Match In Regex.Matches(en(k), "\[([a-z0-9-]+)\]")
                    If Not ids.Contains(m.Groups(1).Value) Then badRefs.Add(k & ":" & m.Groups(1).Value)
                Next
            Next
            check("help:content:" & p.Id & ":step-references", badRefs.Count = 0, Few(badRefs))
            Dim locators = p.Elements.Where(Function(e) e.Locator <> "").Select(Function(e) e.Locator).ToList()
            check("help:content:" & p.Id & ":locators", locators.Distinct().Count() = locators.Count, "")
        Next

        For Each lang In Localization.Languages
            Dim own = Localization.OwnKeysForTest(lang)
            Dim missing As New List(Of String)()
            Dim dict = Localization.GetDict(lang)
            For Each k In HelpKeys()
                If Not dict.ContainsKey(k) Then missing.Add(k)
                If k.StartsWith("help_", StringComparison.Ordinal) AndAlso Not own.Contains(k) Then missing.Add(k & " (own)")
            Next
            check("help:keys:" & lang, missing.Count = 0, Few(missing))
        Next
    End Sub

    Private Function HelpKeys() As List(Of String)
        Dim keys As New List(Of String)()
        For Each p In HelpContent.Pages
            keys.Add(p.TitleKey)
            keys.Add(p.ForKey)
            keys.AddRange(p.StepKeys)
            If p.NoOrderKey <> "" Then keys.Add(p.NoOrderKey)
            For Each e In p.Elements
                keys.Add(e.NameKey)
                keys.Add(e.OneKey)
                keys.Add(e.FullKey)
                If e.NextKey <> "" Then keys.Add(e.NextKey)
                If e.UndoKey <> "" Then keys.Add(e.UndoKey)
            Next
            For Each r In p.Related
                keys.Add(r.TitleKey)
                keys.Add(r.NoteKey)
            Next
        Next
        For Each k In New String() {"help_ui_index", "help_ui_kind_window", "help_ui_kind_index", "help_ui_order", "help_ui_elements", "help_ui_related",
                                    "help_ui_next", "help_ui_undo", "help_ui_shortcut", "help_ui_demo", "help_ui_unpinned", "help_ui_pill_window",
                                    "help_ui_pill_site", "help_ui_pill_sibling", "help_ui_pill_portal", "help_ui_captured", "help_ui_support", "help_ui_issues", "help_ui_alt",
                                    "help_ix_title", "help_ix_lead", "help_ix_main", "help_ix_disks", "help_ix_site", "help_ix_dm_note",
                                    "help_ix_guides_title", "help_ix_guides_note", "tray_help"}
            keys.Add(k)
        Next
        Return keys.Distinct().ToList()
    End Function

    Private Sub CheckHelpResolver(check As Action(Of String, Boolean, String), map As HelpMap)
        Dim command = Help.Resolve("shell.command")
        check("help:resolve:page", command.HelpId = "command" AndAlso command.Anchor = "", command.HelpId)
        check("help:resolve:element", Help.Resolve("shell.command", "operation").Anchor = "e-operation", "")
        check("help:resolve:unknown-element", Help.Resolve("shell.command", "nothing-here").Anchor = "", "")
        check("help:resolve:settings-row", Help.Resolve("shell.settings", "setting-theme").Anchor = "e-setting-theme", "")
        Dim wipe = Help.Resolve("shell.wipe")
        check("help:resolve:fallback", wipe.HelpId = If(Help.PageExists("job-wipe", "en"), "job-wipe", "job-page"), wipe.HelpId)
        check("help:resolve:frame-element", Help.Resolve("shell.damaged", "target").Anchor = "e-target" OrElse Help.PageExists("job-damaged", "en"), "")
        check("help:resolve:inherit", Help.Resolve("disk.password").HelpId = "disk-manager" AndAlso Help.Resolve("disk.settings").HelpId = "settings", "")
        check("help:resolve:none", Help.Resolve("shell-dialog").HelpId = Help.IndexId AndAlso Help.Resolve("disk.base").HelpId = Help.IndexId, "")
        check("help:resolve:unknown-surface", Help.Resolve("no-such-surface").HelpId = Help.IndexId, "")
        check("help:resolve:disk-manager", Help.Resolve("disk-manager", "mount").Anchor = "e-mount", "")

        For Each p In CommanderHelpContent.Pages
            Dim row = map.ById(p.SurfaceId)
            Dim target = Help.Resolve(p.SurfaceId)
            check("help:commander:page:" & p.Id, row IsNot Nothing AndAlso row.Form = "page" AndAlso target.HelpId = p.Id, target.HelpId)
        Next
        For Each surface In {CommanderHelpContent.NewFolder, CommanderHelpContent.Delete, CommanderHelpContent.CommandList, CommanderHelpContent.Bars,
                             CommanderHelpContent.FolderHistory}
            Dim element = CommanderHelpContent.InheritedElement(surface)
            Dim target = Help.Resolve(surface)
            check("help:commander:anchor:" & surface,
                  target.HelpId = CommanderHelpContent.Main AndAlso target.Anchor = HelpContent.AnchorOf(element),
                  target.HelpId & "#" & target.Anchor)
        Next
        For Each pair In {Tuple.Create(CommanderHelpContent.Viewer, "commander-viewer"),
                          Tuple.Create(CommanderHelpContent.QuickView, "commander-quick-view"),
                          Tuple.Create(CommanderHelpContent.Search, "commander-search"),
                          Tuple.Create(CommanderHelpContent.SettingsId("thumbnails"), "commander-settings-thumbnails"),
                          Tuple.Create(CommanderHelpContent.SettingsId("viewer"), "commander-settings-viewer"),
                          Tuple.Create(CommanderHelpContent.SettingsId("search"), "commander-settings-search"),
                          Tuple.Create(CommanderHelpContent.RenameMany, "commander-multi-rename"),
                          Tuple.Create(CommanderHelpContent.CompareFolders, "commander-compare-folders"),
                          Tuple.Create(CommanderHelpContent.Duplicates, "commander-duplicates"),
                          Tuple.Create(CommanderHelpContent.SettingsId("rename-presets"), "commander-settings-rename-presets"),
                          Tuple.Create(CommanderHelpContent.SettingsId("compare-sync"), "commander-settings-compare-sync")}
            Dim target = Help.Resolve(pair.Item1)
            check("help:commander:m4-map:" & pair.Item1, target.HelpId = pair.Item2, target.HelpId)
        Next
        ' FILEDO-0425: the small windows of the jobs surfaces open a topic of another page.
        For Each pair In {Tuple.Create(CommanderHelpContent.UndoList, CommanderHelpContent.JobsStrip),
                          Tuple.Create(CommanderHelpContent.QueuePick, CommanderHelpContent.Queues),
                          Tuple.Create(CommanderHelpContent.JobProgress, CommanderHelpContent.JobDetails),
                          Tuple.Create(CommanderHelpContent.CloseQuestion, CommanderHelpContent.SettingsId("when-closes"))}
            Dim element = CommanderHelpContent.InheritedElement(pair.Item1)
            Dim target = Help.Resolve(pair.Item1)
            check("help:commander:anchor:" & pair.Item1,
                  target.HelpId = pair.Item2 AndAlso target.Anchor = HelpContent.AnchorOf(element),
                  target.HelpId & "#" & target.Anchor)
        Next
        ' FILEDO-0618: the M3 inherit surfaces open a topic of their settings page.
        For Each pair In {Tuple.Create(CommanderHelpContent.UserCommandEditor, CommanderHelpContent.SettingsId("user-commands")),
                          Tuple.Create(CommanderHelpContent.CommandPreview, CommanderHelpContent.SettingsId("user-commands")),
                          Tuple.Create(CommanderHelpContent.TcBarPreview, CommanderHelpContent.SettingsId("bars")),
                          Tuple.Create(CommanderHelpContent.ProgramSaysNo, CommanderHelpContent.SettingsId("my-programs")),
                          Tuple.Create(CommanderHelpContent.ExternalControl, CommanderHelpContent.SettingsId("drives-network"))}
            Dim element = CommanderHelpContent.InheritedElement(pair.Item1)
            Dim target = Help.Resolve(pair.Item1)
            check("help:commander:anchor:" & pair.Item1,
                  target.HelpId = pair.Item2 AndAlso target.Anchor = HelpContent.AnchorOf(element),
                  target.HelpId & "#" & target.Anchor)
        Next
        Dim commanderRow = map.ById(CommanderHelpContent.Main)
        check("help:commander:card", commanderRow IsNot Nothing AndAlso commanderRow.Reason.Contains("help card", StringComparison.Ordinal), "")

        Dim addr = Help.Address(Help.Resolve("shell.settings", "setting-theme"))
        check("help:address", addr.Contains("settings.html") AndAlso addr.Contains("?theme=") AndAlso addr.EndsWith("#e-setting-theme", StringComparison.Ordinal), addr)

        Dim temp = Path.Combine(Path.GetTempPath(), "filedo_help_test_" & Guid.NewGuid().ToString("N"))
        Try
            Directory.CreateDirectory(Path.Combine(temp, "en"))
            Directory.CreateDirectory(Path.Combine(temp, "de"))
            File.WriteAllText(Path.Combine(temp, "en", "p.html"), "x")
            File.WriteAllText(Path.Combine(temp, "de", "q.html"), "x")
            File.WriteAllText(Path.Combine(temp, "en", "q.html"), "x")
            Help.RootForTest = temp
            check("help:file:own-language", Help.PageFile("q", "de").EndsWith("de\q.html", StringComparison.Ordinal), "")
            check("help:file:english-fallback", Help.PageFile("p", "de").EndsWith("en\p.html", StringComparison.Ordinal), "")
            check("help:file:missing", Help.PageFile("zz", "de") = "", "")
        Finally
            Help.RootForTest = Nothing
            Try
                Directory.Delete(temp, True)
            Catch
            End Try
        End Try

        Dim exe As String = Nothing
        Dim args As String = Nothing
        Dim url = "file:///C:/Program%20Files/FileDO/help/en/settings.html?theme=dark#e-setting-theme"
        check("help:browser:chrome-style", Help.SplitBrowserCommand("""C:\Program Files\Google\Chrome\Application\chrome.exe"" --single-argument %1", url, exe, args) AndAlso
              exe = "C:\Program Files\Google\Chrome\Application\chrome.exe" AndAlso args = "--single-argument " & url, exe & " | " & args)
        check("help:browser:firefox-style", Help.SplitBrowserCommand("""C:\Program Files\Mozilla Firefox\firefox.exe"" -osint -url ""%1""", url, exe, args) AndAlso
              args = "-osint -url """ & url & """", args)
        check("help:browser:no-place-for-it", Help.SplitBrowserCommand("""C:\Apps\b.exe"" --new-window", url, exe, args) AndAlso args = "--new-window """ & url & """", args)
        check("help:browser:not-a-program", Not Help.SplitBrowserCommand("", url, exe, args) AndAlso Not Help.SplitBrowserCommand("rundll32.dll x %1", url, exe, args), "")

        ' WPF focus element identification via AutomationId & FrameworkElement.Name
        Dim hostPanel As New StackPanel()
        AutomationProperties.SetAutomationId(hostPanel, "help:target")
        Dim field As New TextBox()
        hostPanel.Children.Add(field)

        Dim rowPanel As New StackPanel()
        AutomationProperties.SetAutomationId(rowPanel, "setting:theme")
        Dim inner As New TextBox()
        rowPanel.Children.Add(inner)

        Dim helpBtn As New Button()
        AutomationProperties.SetAutomationId(helpBtn, "help:help")

        check("help:element-of:named-parent", Help.ElementOf(field) = "target", Help.ElementOf(field))
        check("help:element-of:setting-row", Help.ElementOf(inner) = "setting-theme", Help.ElementOf(inner))
        check("help:element-of:nothing", Help.ElementOf(New TextBlock()) = "", "")
        check("help:element-of:help-button", Help.ElementOf(helpBtn) = "", Help.ElementOf(helpBtn))
    End Sub

    Private Sub CheckHelpKeyAndButton(check As Action(Of String, Boolean, String), host As FileDoKitHost)
        Dim opened As New List(Of String)()
        Help.OpenerForTest = Sub(a) opened.Add(a)
        Try
            check("help:host-exists",
                  host.HelpExists("shell.command", "") AndAlso host.HelpExists("disk-manager", "") AndAlso host.HelpExists("shell.settings", "setting-theme"),
                  "host HelpExists true for shell, disk-manager, settings")
            check("help:host-exists-rejects-unknown-and-bad-anchor",
                  Not host.HelpExists("shell.shell.history", "") AndAlso
                  Not host.HelpExists("no-such-surface", "") AndAlso
                  Not host.HelpExists("shell-dialog", "") AndAlso
                  Not host.HelpExists("history-status", "") AndAlso
                  Not host.HelpExists("shell.history", "history-status") AndAlso
                  Not host.HelpExists("shell.settings", "nothing-here") AndAlso
                  host.HelpExists("shell.history", "") AndAlso
                  host.HelpExists("shell.history", "help") AndAlso
                  host.HelpExists("shell.commands", "") AndAlso
                  host.HelpExists("shell.about", ""),
                  "host HelpExists rejects dotted shell.shell.*, unknown surfaces, form=none, and missing anchors")
            For Each pair In New Tuple(Of String, String)() {
                Tuple.Create("rail_job_history", "history.html"),
                Tuple.Create("rail_job_command", "command.html"),
                Tuple.Create("rail_job_commands", "command.html"),
                Tuple.Create("rail_job_settings", "settings.html"),
                Tuple.Create("rail_job_about", "about.html")}
                opened.Clear()
                Dim sid = Help.ShellSurfaceId(pair.Item1)
                host.OpenHelp(sid, Nothing)
                Dim u = If(opened.Count = 1, opened(0), "")
                check("help:standalone:" & pair.Item1,
                      Not host.HelpExists("shell." & sid, Nothing) AndAlso host.HelpExists(sid, Nothing) AndAlso u.Contains("/" & pair.Item2 & "?theme="),
                      u)
            Next

            opened.Clear()
            host.OpenHelp(Help.ShellSurfaceId("rail_job_command"), "e-operation")
            Dim cmdUrl = If(opened.Count = 1, opened(0), "")
            check("help:host-open-shell", cmdUrl = Help.Address(Help.Resolve("shell.command", "operation")), cmdUrl)

            opened.Clear()
            host.OpenHelp("disk-manager", "")
            Dim dmUrl = If(opened.Count = 1, opened(0), "")
            check("help:host-open-disk-manager", dmUrl = Help.Address(Help.Resolve("disk-manager")), dmUrl)

            opened.Clear()
            host.OpenHelp(Help.ShellSurfaceId("rail_job_command"), "help")
            Dim topUrl = If(opened.Count = 1, opened(0), "")
            check("help:button-focus-opens-top", topUrl = Help.Address(Help.Resolve("shell.command")), topUrl)
        Finally
            Help.OpenerForTest = Nothing
        End Try
        check("help:tray-entry", TrayIcon.MenuKeys(False, 0, 0).Contains("help.index") AndAlso TrayIcon.MenuKeys(True, 0, 0).Contains("help.index"), "")
    End Sub

    Private Sub CheckHelpPages(check As Action(Of String, Boolean, String))
        Dim shot As New HelpShot With {.Width = 1180, .Height = 760}
        check("help:languages", HelpPages.HelpLanguages.SequenceEqual(Localization.Languages), "")
        For Each lang In Localization.Languages
            Dim dict = Localization.GetDict(lang)
            For Each p In HelpContent.Pages
                shot.Pins.Clear()
                For Each e In p.Elements.Where(Function(x) x.Locator <> "" AndAlso x.Extra = "")
                    shot.Pins.Add(New HelpPin With {.ElementId = e.Id, .X = 10, .Y = 10})
                Next
                shot.Glyphs.Clear()
                If GlyphProvenance.VerifiedSvgText("app.help") <> "" AndAlso p.ElementById("help") IsNot Nothing Then
                    shot.Glyphs("help") = "app.help"
                End If
                Dim html = HelpPages.RenderPage(p, lang, dict, shot, "2610211200")
                Dim problems = HelpPageProblems(p, lang, dict, html, shot.Glyphs.Count)
                check("help:page:" & p.Id & ":" & lang, problems.Count = 0, Few(problems))
            Next
            Dim index = HelpPages.RenderIndex(lang, dict, "2610211200")
            Dim missingLinks = HelpContent.Pages.Where(Function(p) Not index.Contains("href=""" & p.Id & ".html""")).Select(Function(p) p.Id)
            Dim indexExtra As New List(Of String)(ProductPictureProblems(index))
            indexExtra.AddRange(UiKitProblems(index))
            check("help:index:" & lang, index.Contains("lang=""" & lang & """") AndAlso Not missingLinks.Any() AndAlso indexExtra.Count = 0,
                  Few(missingLinks.Concat(indexExtra)))
        Next
    End Sub

    Private Function ProductPictureProblems(html As String) As List(Of String)
        Dim bad As New List(Of String)()
        Dim row = html.IndexOf("<div class=""title-row""><img class=""product-mark"" src=""../" & HelpPages.HeadPicture & """", StringComparison.Ordinal)
        If row < 0 OrElse html.IndexOf("<h1>", StringComparison.Ordinal) < row Then bad.Add("product picture before the title")
        Dim img = html.IndexOf("<img class=""product-mark""", StringComparison.Ordinal)
        Dim heading = Regex.Match(html, "<h1>(.*?)</h1>", RegexOptions.Singleline).Groups(1).Value
        Dim alt = If(heading.IndexOf("FileDO", StringComparison.Ordinal) >= 0, "", "FileDO")
        If img >= 0 AndAlso Not Regex.IsMatch(html.Substring(img), "^<img[^>]*\balt=""" & alt & """") Then bad.Add("product picture alt")
        If Not html.Contains("<link rel=""icon"" type=""image/png"" href=""../" & HelpPages.PageIcon & """>") Then bad.Add("page icon")
        Return bad
    End Function

    Private Function UiKitProblems(html As String) As List(Of String)
        Dim bad As New List(Of String)()
        Dim sheets = New String() {"../sza-kit.css", "../uikit/tokens.css", "../uikit/glyphs.css", "../uikit/sza-uikit.css", "../help.css"}
        Dim at = -1
        For Each href In sheets
            Dim i = html.IndexOf("<link rel=""stylesheet"" href=""" & href & """>", at + 1, StringComparison.Ordinal)
            If i < 0 Then
                bad.Add("stylesheet " & href)
                Exit For
            End If
            at = i
        Next
        If Not html.Contains("<script src=""../uikit/sza-uikit.js""></script>") Then bad.Add("uikit classic script")
        Return bad
    End Function

    ' The operations a help page has to list: the Command page's and the job page's share of the database.
    Private Function WantedOperationIds(p As HelpPageDef) As List(Of String)
        Dim cmds As IEnumerable(Of CatalogCommand)
        Select Case p.Id
            Case "command" : cmds = CommandCatalog.GuideCommands().Where(Function(c) c.ShowInCommandPage)
            Case "job-page" : cmds = CommandCatalog.GuideCommands().Where(Function(c) c.RailJobId <> "")
            Case Else : Return New List(Of String)()
        End Select
        Return cmds.Select(Function(c) "op-" & c.Name.Replace(" "c, "-"c)).ToList()
    End Function

    Private Function HelpPageProblems(p As HelpPageDef,lang As String, dict As Dictionary(Of String, String), whole As String,
                                      glyphCount As Integer) As List(Of String)
        Dim bad As New List(Of String)()
        bad.AddRange(ProductPictureProblems(whole))
        bad.AddRange(UiKitProblems(whole))
        Dim glyphs = Regex.Matches(whole, "<span class=""name""><svg class=""glyph"" viewBox=""[^""]+"" aria-hidden=""true"" focusable=""false"">")
        If glyphs.Count <> glyphCount Then bad.Add("glyphs " & glyphs.Count.ToString() & " of " & glyphCount.ToString())
        Dim html = Regex.Replace(whole, "<script>.*?</script>", "", RegexOptions.Singleline)
        If Not html.Contains("<html lang=""" & lang & """ dir=""ltr"">") Then bad.Add("lang/dir")
        If Not html.Contains("<meta name=""referrer"" content=""no-referrer"">") Then bad.Add("referrer")
        Dim marks = New String() {"<h1>", "class=""lead""", "class=""shot""", "<h2>", "class=""elements""", "class=""related""", "class=""help-foot"""}
        Dim at = -1
        For Each mk In marks
            Dim i = html.IndexOf(mk, at + 1, StringComparison.Ordinal)
            If i < 0 Then
                bad.Add("part " & mk)
                Exit For
            End If
            at = i
        Next
        If Not Regex.IsMatch(html, "<img class=""on-dark""[^>]* alt=""[^""]+""") Then bad.Add("alt")
        If Regex.IsMatch(html, "<(?!a )[^>]*\b(src|href)=""https?:") Then bad.Add("remote resource")
        Dim badScriptSrc = Regex.Matches(html, "<script[^>]*\bsrc=([^\s>]+)").Cast(Of Match)().
            Any(Function(m) m.Groups(1).Value <> """../uikit/sza-uikit.js""")
        If html.Contains("@import") OrElse html.Contains("url(") OrElse badScriptSrc Then bad.Add("import/url/script src")
        If Regex.IsMatch(html, "<link[^>]*(fonts\.googleapis|googleapis)") Then bad.Add("web font")
        Dim ids = Regex.Matches(html, "<details class=""el"" id=""([^""]+)""").Cast(Of Match)().Select(Function(m) m.Groups(1).Value).ToList()
        If ids.Count <> p.Elements.Length OrElse ids.Distinct().Count() <> ids.Count Then bad.Add("entries " & ids.Count.ToString())
        ' The operations list (FILEDO-0345) has its own entries: one for each command the page offers, in the
        ' database's order, and no id of the page is used twice.
        Dim ops = Regex.Matches(html, "<details class=""el op"" id=""([^""]+)""").Cast(Of Match)().Select(Function(m) m.Groups(1).Value).ToList()
        If Not ops.SequenceEqual(WantedOperationIds(p)) Then bad.Add("operations " & ops.Count.ToString())
        Dim allIds = Regex.Matches(html, "<[^>]*\sid=""([^""]+)""").Cast(Of Match)().Select(Function(m) m.Groups(1).Value).ToList()
        If allIds.Distinct().Count() <> allIds.Count Then bad.Add("ids used twice")
        For Each m As Match In Regex.Matches(html, "href=""#([^""]+)""")
            If Not ids.Contains(m.Groups(1).Value) Then bad.Add("anchor " & m.Groups(1).Value)
        Next
        For Each m As Match In Regex.Matches(html, "href=""([a-z0-9-]+)\.html""")
            Dim target = m.Groups(1).Value
            If target <> Help.IndexId AndAlso HelpContent.PageById(target) Is Nothing Then bad.Add("link " & target)
        Next
        If Not html.Contains("<h1>" & HelpPages.HtmlText(dict(p.TitleKey)) & "</h1>") Then bad.Add("title")
        If html.Contains("...") Then bad.Add("three dots")
        Return bad
    End Function

    Private Sub CheckHelpStrings(check As Action(Of String, Boolean, String))
        For Each pair In New KeyValuePair(Of String, String())() {
                New KeyValuePair(Of String, String())("en", HelpStrings.EnLines()),
                New KeyValuePair(Of String, String())("ru", HelpStrings.RuLines()),
                New KeyValuePair(Of String, String())("uk", HelpStrings.UkLines()),
                New KeyValuePair(Of String, String())("de", HelpStrings.DeLines()),
                New KeyValuePair(Of String, String())("fr", HelpStrings.FrLines())}
            Dim bad As New List(Of String)()
            Dim seen As New HashSet(Of String)()
            For Each ln In pair.Value
                Dim i = ln.IndexOf("|"c)
                If i <= 0 Then
                    bad.Add("no key: " & ln.Substring(0, Math.Min(20, ln.Length)))
                    Continue For
                End If
                Dim key = ln.Substring(0, i)
                Dim value = ln.Substring(i + 1)
                If Not seen.Add(key) Then bad.Add("twice " & key)
                If value.Contains("|") OrElse value.Contains("...") OrElse value.Contains(ChrW(&H2014)) OrElse value.Contains(ChrW(&H2013)) Then bad.Add("style " & key)
                If value.Trim() = "" Then bad.Add("empty " & key)
            Next
            check("help:strings:style:" & pair.Key, bad.Count = 0, Few(bad))
        Next
        Dim reference = HelpStrings.EnLines().Select(Function(l) l.Substring(0, l.IndexOf("|"c))).ToList()
        For Each pair In New KeyValuePair(Of String, String())() {
                New KeyValuePair(Of String, String())("ru", HelpStrings.RuLines()),
                New KeyValuePair(Of String, String())("uk", HelpStrings.UkLines()),
                New KeyValuePair(Of String, String())("de", HelpStrings.DeLines()),
                New KeyValuePair(Of String, String())("fr", HelpStrings.FrLines())}
            Dim mine = pair.Value.Select(Function(l) l.Substring(0, l.IndexOf("|"c))).ToList()
            check("help:strings:parity:" & pair.Key, mine.OrderBy(Function(k) k).SequenceEqual(reference.OrderBy(Function(k) k)),
                  Few(reference.Except(mine).Concat(mine.Except(reference))))
        Next
    End Sub

End Module
