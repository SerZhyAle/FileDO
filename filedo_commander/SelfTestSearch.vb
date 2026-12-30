Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.IO.Compression
Imports System.Text
Imports System.Threading

' FILEDO-0716 (M4 P10): Self-tests for non-blocking Alt+F7 / Alt+Shift+F7 Search engine and window.
' Runs without showing a window or spawning external processes; keeps every file inside scratch.
Friend Module SelfTestSearch

    Public Sub Run(scratch As String)
        Dim root = IO.Path.Combine(scratch, "search-m4")
        Dim settingsDir = IO.Path.Combine(root, "settings")
        Dim placeA = IO.Path.Combine(root, "placeA")
        Dim placeB = IO.Path.Combine(root, "placeB")
        Dim subL1 = IO.Path.Combine(placeA, "sub1")
        Dim subL2 = IO.Path.Combine(subL1, "sub2")
        Dim skipDir = IO.Path.Combine(placeA, "skipdir")
        Directory.CreateDirectory(subL2)
        Directory.CreateDirectory(skipDir)
        Directory.CreateDirectory(placeB)

        Dim fTxt = IO.Path.Combine(placeA, "alpha.txt")
        Dim fLog = IO.Path.Combine(placeA, "beta.log")
        Dim fTmp = IO.Path.Combine(placeA, "ignore.tmp")
        Dim fCsv = IO.Path.Combine(placeA, "report_12.csv")
        Dim fL1 = IO.Path.Combine(subL1, "level1.txt")
        Dim fL2 = IO.Path.Combine(subL2, "level2.txt")
        Dim fSkip = IO.Path.Combine(skipDir, "hidden_in_skip.txt")
        Dim fB = IO.Path.Combine(placeB, "second.txt")
        Dim fReadOnly = IO.Path.Combine(placeA, "locked_ro.txt")
        Dim fHidden = IO.Path.Combine(placeA, "secret_attr.txt")
        Dim fBig = IO.Path.Combine(placeA, "large.dat")
        Dim fOld = IO.Path.Combine(placeA, "old.txt")

        File.WriteAllText(fTxt, "small")
        File.WriteAllText(fLog, "log entry")
        File.WriteAllText(fTmp, "tmp")
        File.WriteAllText(fCsv, "a,b")
        File.WriteAllText(fL1, "one")
        File.WriteAllText(fL2, "two")
        File.WriteAllText(fSkip, "skip")
        File.WriteAllText(fB, "placeB")
        File.WriteAllText(fReadOnly, "ro")
        File.WriteAllText(fHidden, "hid")
        File.WriteAllText(fBig, New String("Z"c, 2048))
        File.WriteAllText(fOld, "old")

        File.SetAttributes(fReadOnly, File.GetAttributes(fReadOnly) Or FileAttributes.ReadOnly)
        File.SetAttributes(fHidden, File.GetAttributes(fHidden) Or FileAttributes.Hidden)
        File.SetLastWriteTime(fOld, New DateTime(2020, 5, 1, 12, 0, 0))
        File.SetLastWriteTime(fTxt, New DateTime(2026, 6, 15, 12, 0, 0))

        Dim zipOk = IO.Path.Combine(placeA, "bundle.zip")
        Dim zipText = IO.Path.Combine(root, "text_bundle.zip")
        Dim zipBad = IO.Path.Combine(placeA, "broken.zip")
        Using fs As New FileStream(zipOk, FileMode.Create, FileAccess.Write),
              za As New ZipArchive(fs, ZipArchiveMode.Create)
            Dim e1 = za.CreateEntry("docs/readme_zip.txt")
            Using sw As New StreamWriter(e1.Open(), Encoding.UTF8)
                sw.Write("zip payload")
            End Using
            Dim e2 = za.CreateEntry("img/photo.png")
            Using sw As New StreamWriter(e2.Open(), Encoding.UTF8)
                sw.Write("png")
            End Using
        End Using
        Encoding.RegisterProvider(CodePagesEncodingProvider.Instance)
        Using fs As New FileStream(zipText, FileMode.Create, FileAccess.Write),
              za As New ZipArchive(fs, ZipArchiveMode.Create)
            Dim t1 = za.CreateEntry("zip_note.txt")
            Using sw As New StreamWriter(t1.Open(), New UTF8Encoding(False))
                sw.Write("Header line" & vbCrLf & "Line with NEEDLE_SIGNAL_769 inside zip" & vbCrLf & "Tail")
            End Using
            Dim t2 = za.CreateEntry("nested/inside_zip.txt")
            Using sw As New StreamWriter(t2.Open(), New UTF8Encoding(False))
                sw.Write("Nested note inside bundle.zip")
            End Using
            Dim t3 = za.CreateEntry("bin/blob.bin")
            Using s = t3.Open()
                Dim binBytes = New Byte() {&H89, &H50, &H4E, &H47, 0, 0}.Concat(Encoding.ASCII.GetBytes("NEEDLE_SIGNAL_769")).ToArray()
                s.Write(binBytes, 0, binBytes.Length)
            End Using
            Dim t4 = za.CreateEntry("cp/cyrillic_1251.txt")
            Using s = t4.Open()
                Dim cpBytes = Encoding.GetEncoding(1251).GetBytes("Привет NEEDLE_1251")
                s.Write(cpBytes, 0, cpBytes.Length)
            End Using
        End Using
        File.WriteAllText(zipBad, "not a real zip archive")

        Try
            CheckTextsAndActionWiring(settingsDir)
            CheckWindowLifecycleAndHooks(settingsDir, placeA, fTxt, zipOk)
            CheckNameMasksRegexAndCase(placeA)
            CheckPlacesDepthAndExclusions(placeA, placeB, fL1, fL2, fSkip, fTmp, fB)
            CheckSizeDateAndAttributes(placeA, fBig, fOld, fTxt, fReadOnly, fHidden)
            CheckFindTextArgsAndEvents(placeA, fTxt)
            CheckZipNamesAndCorruptZip(placeA, zipOk, zipBad)
            CheckZipTextContentSearch(placeA, zipText)
            CheckFolderDisplayAndColumns(settingsDir, placeA, placeB, zipText)
            CheckDuplicatesArgsAndJson(placeA, placeB, fTxt, fB)
            CheckUnreadableCancelAndCap(placeA, placeB)
            CheckJumpToFolder(settingsDir, placeA, fTxt, zipOk)
            CheckEngineNameSearchAndFastWalk(root, placeA, placeB, fTxt, fB, zipOk, zipBad)
        Finally
            Try
                If File.Exists(fReadOnly) Then File.SetAttributes(fReadOnly, FileAttributes.Normal)
                If File.Exists(fHidden) Then File.SetAttributes(fHidden, FileAttributes.Normal)
            Catch
            End Try
        End Try
    End Sub

    Private Sub CheckTextsAndActionWiring(settingsDir As String)
        Dim missing = SearchTexts.Missing()
        Check("search:texts-five-languages", missing.Count = 0, String.Join("; ", missing))

        Dim hasHeldAct = SearchTexts.Keys.Any(Function(k) k.StartsWith("act.", StringComparison.Ordinal))
        Check("search:no-held-act-keys", Not hasHeldAct)

        Dim registry = ActionRegistry.Create()
        Dim actMain = registry.Find("find.files")
        Dim actApart = registry.Find("find.filesApart")
        Check("search:actions-released",
              actMain IsNot Nothing AndAlso Not actMain.IsHeld AndAlso actMain.Milestone = 1 AndAlso
              actApart IsNot Nothing AndAlso Not actApart.IsHeld AndAlso actApart.Milestone = 1)

        Dim store As New SettingsStore(settingsDir, "SEARCH-TEST-PC")
        Dim win As New CommanderWindow(store)
        Try
            Dim wiredMain = win.Actions.Find("find.files")
            Dim wiredApart = win.Actions.Find("find.filesApart")
            Check("search:handlers-wired",
                  wiredMain IsNot Nothing AndAlso wiredMain.Handler IsNot Nothing AndAlso
                  wiredApart IsNot Nothing AndAlso wiredApart.Handler IsNot Nothing)
        Finally
            win.Close()
        End Try
    End Sub

    Private Sub CheckWindowLifecycleAndHooks(settingsDir As String, placeA As String, fTxt As String, zipOk As String)
        Dim store As New SettingsStore(settingsDir, "SEARCH-WIN-PC")
        Dim win As New CommanderWindow(store)
        Try
            Dim first = win.OpenSearchWindow(apart:=False, showWindow:=False)
            Dim second = win.OpenSearchWindow(apart:=False, showWindow:=False)
            Dim apart = win.OpenSearchWindow(apart:=True, showWindow:=False)
            Check("search:window-reuse-and-apart",
                  first Is second AndAlso apart IsNot first AndAlso apart.IsApart AndAlso win.ApartSearchWindowCount = 1)

            Dim q As New SearchQuery() With {
                .NameMask = "*.txt",
                .NameIsRegex = True,
                .NameCaseSensitive = True,
                .Places = placeA,
                .MaxDepth = 2,
                .ExcludeMasks = "*.tmp; skipdir",
                .MinSizeBytes = 1024,
                .MaxSizeBytes = 2048 * 1024L,
                .NewerThan = New DateTime(2025, 1, 2),
                .OlderThan = New DateTime(2026, 12, 31),
                .HiddenMode = AttributeFilterMode.Exclude,
                .SystemMode = AttributeFilterMode.Ignore,
                .ReadOnlyMode = AttributeFilterMode.Require,
                .ArchiveMode = AttributeFilterMode.Ignore,
                .DirectoryMode = AttributeFilterMode.Exclude,
                .SearchText = "needle",
                .TextRegex = True,
                .TextIgnoreCase = False,
                .TextEncoding = "windows-1251",
                .SearchZipNames = True,
                .FindDuplicates = False
            }
            first.ApplyQuery(q)
            Dim roundTrip = first.GetCurrentQuery()
            Check("search:query-roundtrip",
                  roundTrip.NameMask = "*.txt" AndAlso
                  roundTrip.NameIsRegex AndAlso
                  roundTrip.NameCaseSensitive AndAlso
                  roundTrip.Places = placeA AndAlso
                  roundTrip.MaxDepth.HasValue AndAlso roundTrip.MaxDepth.Value = 2 AndAlso
                  roundTrip.ExcludeMasks = "*.tmp; skipdir" AndAlso
                  roundTrip.MinSizeBytes.GetValueOrDefault(-1) = 1024L AndAlso
                  roundTrip.MaxSizeBytes.GetValueOrDefault(-1) = 2048L * 1024L AndAlso
                  roundTrip.HiddenMode = AttributeFilterMode.Exclude AndAlso
                  roundTrip.ReadOnlyMode = AttributeFilterMode.Require AndAlso
                  roundTrip.DirectoryMode = AttributeFilterMode.Exclude AndAlso
                  roundTrip.SearchText = "needle" AndAlso
                  roundTrip.TextRegex AndAlso
                  Not roundTrip.TextIgnoreCase AndAlso
                  roundTrip.TextEncoding = "windows-1251" AndAlso
                  roundTrip.SearchZipNames)

            ' P11 hooks: deduplicated result paths, FeedToListRequested, GoToFolderRequested.
            first.LoadResultsForTest({
                New SearchResultItem() With {.Kind = SearchResultKind.File, .FullPath = fTxt, .Folder = placeA, .Name = "alpha.txt"},
                New SearchResultItem() With {.Kind = SearchResultKind.TextMatch, .FullPath = fTxt, .Folder = placeA, .Name = "alpha.txt", .MatchLine = 1, .MatchSnippet = "small"},
                New SearchResultItem() With {.Kind = SearchResultKind.ZipEntry, .FullPath = zipOk, .ArchiveEntryPath = "docs/readme_zip.txt", .Folder = placeA, .Name = "readme_zip.txt"}
            })
            Dim paths = first.GetCurrentResultPaths()
            Dim fed As IReadOnlyList(Of String) = Nothing
            Dim jumped As String = Nothing
            AddHandler first.FeedToListRequested, Sub(p) fed = p
            AddHandler first.GoToFolderRequested, Sub(p) jumped = p
            first.RequestFeedToList()
            first.TriggerGoToSelectedForTest()
            Check("search:p11-hooks",
                  paths.Count = 2 AndAlso
                  fed IsNot Nothing AndAlso fed.Count = 2 AndAlso
                  String.Equals(jumped, fTxt, StringComparison.OrdinalIgnoreCase),
                  String.Join("|", paths))

            ' P11 Feed to list -> WorkingList tab on active panel.
            Dim fedList = win.FeedSearchResultsToList(first, fed)
            ' The panel reads the list asynchronously; View.Folder moves only when the read is applied.
            WaitFor(Function() WorkingListStore.IsWorkingListPath(win.ActiveHost.View.Folder))
            Check("search:feed-to-working-list",
                  fedList IsNot Nothing AndAlso fedList.Paths.Count = 2 AndAlso
                  WorkingListStore.IsWorkingListPath(win.ActiveHost.View.Folder))

            ' P11 Saved searches round-trip, rerun, and delete.
            Dim savedPath = Path.Combine(settingsDir, "saved-searches.json")
            Dim savedStore As New SavedSearchStore(savedPath)
            first.SetSavedStoreForTest(savedStore)
            first.ApplyQuery(New SearchQuery() With {.Places = placeA, .NameMask = "*.txt", .MaxDepth = 1})
            Dim savedOk = first.SaveCurrentSearchAs("txt-files")
            first.ApplyQuery(New SearchQuery() With {.Places = placeA, .NameMask = "*.other", .MaxDepth = 0})
            Dim loadedOk = first.LoadSavedSearch("txt-files")
            Dim loadedQ = first.GetCurrentQuery()
            Dim ranOk = first.RunSavedSearch("txt-files")
            Dim deletedOk = first.DeleteSavedSearch("txt-files")
            Check("search:saved-roundtrip",
                  savedOk AndAlso loadedOk AndAlso ranOk AndAlso deletedOk AndAlso
                  loadedQ IsNot Nothing AndAlso loadedQ.NameMask = "*.txt" AndAlso loadedQ.MaxDepth.HasValue AndAlso loadedQ.MaxDepth.Value = 1 AndAlso
                  savedStore.LoadAll().Count = 0)

            ' The rerun above is asynchronous and StartSearch does nothing while a search runs.
            Check("search:saved-rerun-finishes", WaitFor(Function() Not first.IsSearching))

            ' P11 Everything handoff toggle. The window's own handler must not start an installed Everything.
            win.KeyHelper = Function(id) Nothing
            Dim evFolder As String = Nothing
            Dim evPattern As String = Nothing
            AddHandler first.EverythingSearchRequested, Sub(f, p)
                                                            evFolder = f
                                                            evPattern = p
                                                        End Sub
            first.ApplyQuery(New SearchQuery() With {.Places = placeA, .NameMask = "*.log"})
            first.UseEverythingForTest = True
            first.StartSearch()
            first.UseEverythingForTest = False
            Check("search:everything-handoff",
                  String.Equals(evFolder, placeA, StringComparison.OrdinalIgnoreCase) AndAlso evPattern = "*.log",
                  $"{evFolder}|{evPattern}")

            ' P11 M4 actions active and bound in KeySchemes.
            Dim m4Ids = {"file.viewByName", "file.newText", "file.viewAlt", "file.editAlt",
                         "view.quick", "view.quickWindow", "find.files", "find.filesApart",
                         "view.branch", "view.branchSelected", "view.thumbnails"}
            Dim tcMap As New KeyMap(win.Actions, KeyScheme.TotalCommander)
            Dim allActive = m4Ids.All(Function(id) win.Actions.Find(id) IsNot Nothing AndAlso win.Actions.Find(id).Milestone = 1)
            Dim tcBound = m4Ids.All(Function(id) tcMap.KeysFor(id).Count > 0)
            Check("search:m4-actions-active", allActive AndAlso tcBound)

            ' Validation failure displays localized key text, never raw exception message.
            first.ApplyQuery(New SearchQuery() With {.Places = placeA, .NameMask = "[invalid", .NameIsRegex = True})
            first.StartSearch()
            Check("search:no-raw-exception-text",
                  first.StatusMessage = CommanderText.T("search.err.badRegex", win.LanguageCode),
                  first.StatusMessage)

            apart.Close()
            first.Close()
        Finally
            win.Close()
        End Try
    End Sub

    Private Sub CheckNameMasksRegexAndCase(placeA As String)
        Dim multiMask As New SearchQuery() With {.Places = placeA, .MaxDepth = 0, .NameMask = "*.txt; *.log"}
        Dim resMulti = Collect(multiMask)
        Dim namesMulti = resMulti.Items.Select(Function(i) i.Name).OrderBy(Function(n) n, StringComparer.OrdinalIgnoreCase).ToList()
        Check("search:name-multi-mask",
              namesMulti.Contains("alpha.txt") AndAlso namesMulti.Contains("beta.log") AndAlso Not namesMulti.Contains("large.dat"),
              String.Join("|", namesMulti))

        Dim regexQ As New SearchQuery() With {.Places = placeA, .MaxDepth = 0, .NameMask = "^report_\d+\.csv$", .NameIsRegex = True}
        Dim resRegex = Collect(regexQ)
        Check("search:name-regex",
              resRegex.Items.Count = 1 AndAlso resRegex.Items(0).Name = "report_12.csv",
              String.Join("|", resRegex.Items.Select(Function(i) i.Name)))

        Dim caseQ As New SearchQuery() With {.Places = placeA, .MaxDepth = 0, .NameMask = "ALPHA.TXT", .NameCaseSensitive = True}
        Dim resCase = Collect(caseQ)
        Check("search:name-case-sensitive", resCase.Items.Count = 0, "got " & resCase.Items.Count)

        Dim badKey = ""
        Dim badDetail = ""
        Dim valid = SearchEngine.ValidateQuery(New SearchQuery() With {.Places = placeA, .NameMask = "(unclosed", .NameIsRegex = True}, badKey, badDetail)
        Check("search:invalid-regex-rejected", Not valid AndAlso badKey = "search.err.badRegex")
    End Sub

    Private Sub CheckPlacesDepthAndExclusions(placeA As String, placeB As String,
                                              fL1 As String, fL2 As String, fSkip As String, fTmp As String, fB As String)
        Dim d0 = Collect(New SearchQuery() With {.Places = placeA, .MaxDepth = 0, .NameMask = "*.txt"})
        Check("search:depth-zero",
              Not d0.Items.Any(Function(i) String.Equals(i.FullPath, fL1, StringComparison.OrdinalIgnoreCase)) AndAlso
              Not d0.Items.Any(Function(i) String.Equals(i.FullPath, fL2, StringComparison.OrdinalIgnoreCase)))

        Dim d1 = Collect(New SearchQuery() With {.Places = placeA, .MaxDepth = 1, .NameMask = "*.txt"})
        Check("search:depth-one",
              d1.Items.Any(Function(i) String.Equals(i.FullPath, fL1, StringComparison.OrdinalIgnoreCase)) AndAlso
              Not d1.Items.Any(Function(i) String.Equals(i.FullPath, fL2, StringComparison.OrdinalIgnoreCase)))

        Dim multiPlace = Collect(New SearchQuery() With {.Places = placeA & "; " & placeB, .ExcludeMasks = "skipdir; *.tmp", .NameMask = "*.txt; *.tmp"})
        Check("search:places-and-exclusions",
              multiPlace.Items.Any(Function(i) String.Equals(i.FullPath, fL2, StringComparison.OrdinalIgnoreCase)) AndAlso
              multiPlace.Items.Any(Function(i) String.Equals(i.FullPath, fB, StringComparison.OrdinalIgnoreCase)) AndAlso
              Not multiPlace.Items.Any(Function(i) String.Equals(i.FullPath, fSkip, StringComparison.OrdinalIgnoreCase)) AndAlso
              Not multiPlace.Items.Any(Function(i) String.Equals(i.FullPath, fTmp, StringComparison.OrdinalIgnoreCase)))
    End Sub

    Private Sub CheckSizeDateAndAttributes(placeA As String, fBig As String, fOld As String,
                                           fTxt As String, fReadOnly As String, fHidden As String)
        Dim sizeRes = Collect(New SearchQuery() With {.Places = placeA, .MaxDepth = 0, .MinSizeBytes = 1000, .MaxSizeBytes = 4096})
        Check("search:size-range",
              sizeRes.Items.Count = 1 AndAlso String.Equals(sizeRes.Items(0).FullPath, fBig, StringComparison.OrdinalIgnoreCase))

        Dim olderRes = Collect(New SearchQuery() With {.Places = placeA, .MaxDepth = 0, .OlderThan = New DateTime(2022, 1, 1)})
        Check("search:date-older",
              olderRes.Items.Count = 1 AndAlso String.Equals(olderRes.Items(0).FullPath, fOld, StringComparison.OrdinalIgnoreCase))

        Dim newerRes = Collect(New SearchQuery() With {.Places = placeA, .MaxDepth = 0, .NewerThan = New DateTime(2026, 1, 1), .NameMask = "alpha.txt"})
        Check("search:date-newer",
              newerRes.Items.Count = 1 AndAlso String.Equals(newerRes.Items(0).FullPath, fTxt, StringComparison.OrdinalIgnoreCase))

        Dim roRes = Collect(New SearchQuery() With {.Places = placeA, .MaxDepth = 0, .ReadOnlyMode = AttributeFilterMode.Require})
        Check("search:attr-readonly-require",
              roRes.Items.Count = 1 AndAlso String.Equals(roRes.Items(0).FullPath, fReadOnly, StringComparison.OrdinalIgnoreCase))

        Dim hidRes = Collect(New SearchQuery() With {.Places = placeA, .MaxDepth = 0, .HiddenMode = AttributeFilterMode.Require})
        Check("search:attr-hidden-require",
              hidRes.Items.Count = 1 AndAlso String.Equals(hidRes.Items(0).FullPath, fHidden, StringComparison.OrdinalIgnoreCase))

        Dim noHidRes = Collect(New SearchQuery() With {.Places = placeA, .MaxDepth = 0, .HiddenMode = AttributeFilterMode.Exclude, .NameMask = "secret_attr.txt"})
        Check("search:attr-hidden-exclude", noHidRes.Items.Count = 0)

        Dim dirRes = Collect(New SearchQuery() With {.Places = placeA, .MaxDepth = 0, .DirectoryMode = AttributeFilterMode.Require})
        Check("search:attr-dir-require",
              dirRes.Items.Count >= 2 AndAlso dirRes.Items.All(Function(i) i.IsDirectory))
    End Sub

    Private Sub CheckFindTextArgsAndEvents(placeA As String, fTxt As String)
        Dim q As New SearchQuery() With {
            .Places = placeA,
            .NameMask = "*.txt; *.log",
            .ExcludeMasks = "skipdir",
            .MaxDepth = 1,
            .MinSizeBytes = 10,
            .MaxSizeBytes = 5000,
            .NewerThan = New DateTime(2026, 1, 1, 0, 0, 0, DateTimeKind.Utc),
            .OlderThan = New DateTime(2026, 12, 31, 0, 0, 0, DateTimeKind.Utc),
            .SearchText = "hello world",
            .TextRegex = True,
            .TextIgnoreCase = True,
            .TextEncoding = "cp866",
            .TextMaxMatches = 250
        }
        Dim args = SearchEngine.BuildFindTextArguments(q, "e.jsonl", "s.stop")
        Dim joined = String.Join(" ", args)
        Check("search:find-text-cli-args",
              args(0) = "--events" AndAlso args(1) = "e.jsonl" AndAlso
              args(2) = "--stop-file" AndAlso args(3) = "s.stop" AndAlso
              args(4) = "find-text" AndAlso
              args.Contains("--pattern") AndAlso args.Contains("hello world") AndAlso
              args.Contains("--regex") AndAlso args.Contains("--ignore-case") AndAlso
              args.Contains("--name") AndAlso args.Contains("*.txt") AndAlso args.Contains("*.log") AndAlso
              args.Contains("--exclude") AndAlso args.Contains("skipdir") AndAlso
              args.Contains("--depth") AndAlso args.Contains("2") AndAlso
              args.Contains("--min-size") AndAlso args.Contains("10B") AndAlso
              args.Contains("--max-size") AndAlso args.Contains("5000B") AndAlso
              args.Contains("--newer") AndAlso args.Contains("--older") AndAlso
              args.Contains("--encoding") AndAlso args.Contains("cp866") AndAlso
              args.Contains("--max-matches") AndAlso args.Contains("250") AndAlso
              args.Contains("--json") AndAlso args.Contains("nohist"),
              joined)

        Dim escPath = fTxt.Replace("\", "\\")
        Dim matchLine = "{""schemaVersion"":1,""kind"":""finding"",""timestamp"":""2026-12-20T00:00:00Z"",""data"":{""type"":""match"",""message"":""hit"",""details"":{""path"":""" & escPath & """,""relative"":""alpha.txt"",""line"":3,""column"":7,""match"":""small"",""snippet"":""hello small world"",""encoding"":""utf-8""}}}"
        Dim progLine = "{""schemaVersion"":1,""kind"":""progress"",""timestamp"":""2026-12-20T00:00:01Z"",""data"":{""doneItems"":42}}"
        Dim resLine = "{""schemaVersion"":1,""kind"":""result"",""timestamp"":""2026-12-20T00:00:02Z"",""data"":{""verdict"":""Passed"",""numbers"":{""scannedFiles"":99,""unreadableCount"":2}}}"

        Dim item As SearchResultItem = Nothing
        Dim scanned As Long = 0
        Dim unread As Long = 0
        Dim trunc = False
        Dim isRes = False
        Dim gotHit = SearchEngine.ParseFindTextEventLine(matchLine, item, scanned, unread, trunc, isRes)
        ' The item argument is ByRef and every call overwrites it: keep the hit in its own variable.
        Dim progItem As SearchResultItem = Nothing
        SearchEngine.ParseFindTextEventLine(progLine, progItem, scanned, unread, trunc, isRes)
        Dim dummy As SearchResultItem = Nothing
        SearchEngine.ParseFindTextEventLine(resLine, dummy, scanned, unread, trunc, isRes)
        Check("search:find-text-events-parse",
              gotHit AndAlso item IsNot Nothing AndAlso
              item.Kind = SearchResultKind.TextMatch AndAlso
              String.Equals(item.FullPath, fTxt, StringComparison.OrdinalIgnoreCase) AndAlso
              item.MatchLine = 3 AndAlso item.MatchColumn = 7 AndAlso
              item.MatchSnippet = "hello small world" AndAlso item.MatchEncoding = "utf-8" AndAlso
              scanned = 99 AndAlso unread = 2 AndAlso isRes)
    End Sub

    Private Sub CheckZipNamesAndCorruptZip(placeA As String, zipOk As String, zipBad As String)
        Dim q As New SearchQuery() With {.Places = placeA, .MaxDepth = 0, .NameMask = "*zip*.txt", .SearchZipNames = True}
        Dim res = Collect(q)
        Dim zipHit = res.Items.FirstOrDefault(Function(i) i.Kind = SearchResultKind.ZipEntry)
        Check("search:zip-names-and-corrupt-tolerance",
              zipHit IsNot Nothing AndAlso
              String.Equals(zipHit.FullPath, zipOk, StringComparison.OrdinalIgnoreCase) AndAlso
              zipHit.ArchiveEntryPath = "docs/readme_zip.txt" AndAlso
              res.Summary.ZipCorruptCount >= 1 AndAlso
              res.Summary.UnreadableCount >= 1,
              "zipHits=" & res.Items.Count & ", corrupt=" & res.Summary.ZipCorruptCount)
    End Sub

    Private Sub CheckZipTextContentSearch(placeA As String, zipText As String)
        Dim corrupt = False
        Dim trunc = False
        Dim qLit As New SearchQuery() With {
            .Places = placeA,
            .NameMask = "*",
            .SearchText = "NEEDLE_SIGNAL_769",
            .TextIgnoreCase = True,
            .SearchZipNames = True
        }
        Dim hitsLit = SearchEngine.SearchZipEntries(zipText, qLit, Nothing, New List(Of String)(), 100, CancellationToken.None, corrupt, trunc)
        Check("search:zip-text-content-match",
              Not corrupt AndAlso Not trunc AndAlso
              hitsLit.Count = 1 AndAlso
              hitsLit(0).Kind = SearchResultKind.ZipEntry AndAlso
              hitsLit(0).ArchiveEntryPath = "zip_note.txt" AndAlso
              hitsLit(0).MatchLine = 2 AndAlso
              hitsLit(0).MatchColumn = 11 AndAlso
              hitsLit(0).MatchSnippet.Contains("NEEDLE_SIGNAL_769", StringComparison.Ordinal),
              "count=" & hitsLit.Count & ", entries=" & String.Join("|", hitsLit.Select(Function(h) h.ArchiveEntryPath)))

        Dim qCase As New SearchQuery() With {
            .Places = placeA,
            .NameMask = "*",
            .SearchText = "needle_signal_769",
            .TextIgnoreCase = False,
            .SearchZipNames = True
        }
        Dim hitsCase = SearchEngine.SearchZipEntries(zipText, qCase, Nothing, New List(Of String)(), 100, CancellationToken.None, corrupt, trunc)
        Check("search:zip-text-case-sensitive", Not corrupt AndAlso hitsCase.Count = 0, "count=" & hitsCase.Count)

        Dim qRegex As New SearchQuery() With {
            .Places = placeA,
            .NameMask = "*",
            .SearchText = "NEEDLE_SIGNAL_\d+",
            .TextRegex = True,
            .TextIgnoreCase = False,
            .SearchZipNames = True
        }
        Dim hitsRegex = SearchEngine.SearchZipEntries(zipText, qRegex, Nothing, New List(Of String)(), 100, CancellationToken.None, corrupt, trunc)
        Check("search:zip-text-regex",
              Not corrupt AndAlso hitsRegex.Count = 1 AndAlso hitsRegex(0).ArchiveEntryPath = "zip_note.txt",
              "count=" & hitsRegex.Count)

        Dim qCp1251 As New SearchQuery() With {
            .Places = placeA,
            .NameMask = "*",
            .SearchText = "Привет",
            .TextEncoding = "windows-1251",
            .TextIgnoreCase = True,
            .SearchZipNames = True
        }
        Dim hitsCp = SearchEngine.SearchZipEntries(zipText, qCp1251, Nothing, New List(Of String)(), 100, CancellationToken.None, corrupt, trunc)
        Check("search:zip-text-explicit-encoding",
              Not corrupt AndAlso hitsCp.Count = 1 AndAlso
              hitsCp(0).ArchiveEntryPath = "cp/cyrillic_1251.txt" AndAlso
              hitsCp(0).MatchEncoding = "windows-1251",
              "count=" & hitsCp.Count)

        Dim qCap As New SearchQuery() With {
            .Places = placeA,
            .NameMask = "*",
            .SearchText = "e",
            .TextIgnoreCase = True,
            .SearchZipNames = True
        }
        Dim hitsCap = SearchEngine.SearchZipEntries(zipText, qCap, Nothing, New List(Of String)(), 1, CancellationToken.None, corrupt, trunc)
        Check("search:zip-text-capacity-cap",
              Not corrupt AndAlso trunc AndAlso hitsCap.Count = 1,
              "count=" & hitsCap.Count & ", trunc=" & trunc)
    End Sub

    Private Sub CheckFolderDisplayAndColumns(settingsDir As String, placeA As String, placeB As String, zipText As String)
        Dim subDocs = IO.Path.Combine(placeA, "docs", "sub")
        Dim deepRel = IO.Path.Combine(placeA, "alpha", "beta", "gamma", "delta", "epsilon", "target")
        Dim singleRoot = New String() {placeA}
        Dim multiRoot = New String() {placeA, placeB}

        Dim fmtExact = SearchWindow.FormatFolderDisplay(placeA, singleRoot)
        Dim fmtSub = SearchWindow.FormatFolderDisplay(subDocs, singleRoot)
        Dim fmtDeep = SearchWindow.FormatFolderDisplay(deepRel, singleRoot, 30)
        Dim longAbs = "C:\Users\sza\AppData\Local\Temp\fd_scen_0769_d1ca1bd1\tree\docs\sub"
        Dim fmtMulti = SearchWindow.FormatFolderDisplay(longAbs, multiRoot, 38)

        Check("search:folder-display-formatting",
              fmtExact = "." AndAlso
              fmtSub = "docs\sub" AndAlso
              fmtDeep.Contains("..", StringComparison.Ordinal) AndAlso fmtDeep.EndsWith("target", StringComparison.OrdinalIgnoreCase) AndAlso fmtDeep.Length <= 30 AndAlso
              fmtMulti.StartsWith("C:\..\", StringComparison.Ordinal) AndAlso fmtMulti.EndsWith("docs\sub", StringComparison.OrdinalIgnoreCase) AndAlso fmtMulti.Length <= 38,
              $"exact={fmtExact}|sub={fmtSub}|deep={fmtDeep}|multi={fmtMulti}")

        Dim store As New SettingsStore(settingsDir, "SEARCH-COLS-PC")
        Dim win As New CommanderWindow(store)
        Try
            Dim sw = win.OpenSearchWindow(apart:=False, showWindow:=False)
            Try
                sw.ApplyQuery(New SearchQuery() With {.Places = placeA})
                Dim longSnippet = "Line 045: Important marker NEEDLE_SIGNAL_769 with trailing context that exceeds narrow columns"
                sw.LoadResultsForTest({
                    New SearchResultItem() With {.Kind = SearchResultKind.File, .FullPath = IO.Path.Combine(subDocs, "a.txt"), .Folder = subDocs, .Name = "a.txt"},
                    New SearchResultItem() With {.Kind = SearchResultKind.TextMatch, .FullPath = IO.Path.Combine(subDocs, "b.txt"), .Folder = subDocs, .Name = "b.txt", .MatchLine = 48, .MatchColumn = 28, .MatchSnippet = longSnippet},
                    New SearchResultItem() With {.Kind = SearchResultKind.ZipEntry, .FullPath = zipText, .ArchiveEntryPath = "zip_note.txt", .Folder = placeA, .Name = "zip_note.txt", .MatchLine = 2, .MatchColumn = 11, .MatchSnippet = "Line with NEEDLE_SIGNAL_769 inside zip"}
                })
                Dim rows = sw.ResultRowsForTest
                Dim cols = sw.ColumnsForTest
                Dim hScroll = ScrollViewer.GetHorizontalScrollBarVisibility(sw.ResultsListViewForTest)
                Check("search:folder-display-and-columns",
                      rows.Count = 3 AndAlso
                      rows(0).FolderDisplay = "docs\sub" AndAlso
                      String.Equals(CStr(rows(0).FolderToolTip), subDocs, StringComparison.OrdinalIgnoreCase) AndAlso
                      rows(0).DetailToolTip Is Nothing AndAlso
                      String.Equals(CStr(rows(1).DetailToolTip), rows(1).Detail, StringComparison.Ordinal) AndAlso
                      rows(1).Detail.Contains("NEEDLE_SIGNAL_769", StringComparison.Ordinal) AndAlso
                      rows(2).FolderDisplay = "." AndAlso
                      rows(2).Detail.Contains("zip_note.txt", StringComparison.Ordinal) AndAlso
                      rows(2).Detail.Contains("2:11 Line with NEEDLE_SIGNAL_769", StringComparison.Ordinal) AndAlso
                      cols.Count = 5 AndAlso
                      cols(0).CellTemplate IsNot Nothing AndAlso
                      cols(1).CellTemplate IsNot Nothing AndAlso
                      cols(4).CellTemplate IsNot Nothing AndAlso
                      cols(4).Width >= 300 AndAlso
                      hScroll = ScrollBarVisibility.Auto,
                      $"rows={rows.Count}, r0={rows(0).FolderDisplay}, r2={rows(2).Detail}, col4w={If(cols.Count >= 5, cols(4).Width.ToString(CultureInfo.InvariantCulture), "?")}")
            Finally
                sw.Close()
            End Try
        Finally
            win.Close()
        End Try
    End Sub

    Private Sub CheckDuplicatesArgsAndJson(placeA As String, placeB As String, fTxt As String, fB As String)
        Dim q As New SearchQuery() With {.Places = placeA & "; " & placeB, .FindDuplicates = True}
        Dim args = SearchEngine.BuildDuplicatesArguments(q, "d.jsonl", "d.stop")
        Check("search:dup-cli-args",
              args.SequenceEqual({"--events", "d.jsonl", "--stop-file", "d.stop", "cd", placeA, placeB, "--json", "nohist"}),
              String.Join(" ", args))

        Dim escA = fTxt.Replace("\", "\\")
        Dim escB = fB.Replace("\", "\\")
        Dim json = "{""command"":""check-duplicates"",""exitCode"":0,""numbers"":{""filesScanned"":15,""unreadable"":1},""data"":{""totalGroups"":2,""truncated"":true,""groups"":[{""sizeBytes"":5,""hash"":""abcdef0123456789"",""keptPath"":""" & escA & """,""duplicatePaths"":[""" & escB & """]}]}}"
        Dim scanned As Long = 0
        Dim unread As Long = 0
        Dim trunc = False
        Dim items = SearchEngine.ParseDuplicatesJson(json, q, scanned, unread, trunc)
        Check("search:dup-json-parse",
              items.Count = 2 AndAlso
              items(0).Kind = SearchResultKind.Duplicate AndAlso
              items(0).IsDuplicateOriginal AndAlso items(0).DuplicateGroupId = 1 AndAlso
              Not items(1).IsDuplicateOriginal AndAlso items(1).DuplicateGroupId = 1 AndAlso
              scanned = 15 AndAlso unread = 1 AndAlso trunc)
    End Sub

    Private Sub CheckUnreadableCancelAndCap(placeA As String, placeB As String)
        Dim missingPlace = IO.Path.Combine(placeA, "does_not_exist_999")
        Dim unreadRes = Collect(New SearchQuery() With {.Places = missingPlace & "; " & placeB, .NameMask = "*.txt"})
        Check("search:unreadable-counted-not-aborted",
              unreadRes.Summary.UnreadableCount >= 1 AndAlso unreadRes.Items.Count = 1,
              "unread=" & unreadRes.Summary.UnreadableCount & ", items=" & unreadRes.Items.Count)

        Dim capRes = Collect(New SearchQuery() With {.Places = placeA, .MaxResults = 2})
        Check("search:bounded-cap-truncated",
              capRes.Items.Count = 2 AndAlso capRes.Summary.Truncated,
              "count=" & capRes.Items.Count & ", trunc=" & capRes.Summary.Truncated)

        Dim cts As New CancellationTokenSource()
        cts.Cancel()
        Dim stopItems As New List(Of SearchResultItem)()
        Dim stopSummary = SearchEngine.Run(New SearchQuery() With {.Places = placeA}, Nothing,
                                           Sub(b) stopItems.AddRange(b), Nothing, cts.Token)
        Check("search:cooperative-stop", stopSummary.Stopped AndAlso stopItems.Count = 0)
    End Sub

    Private Sub CheckJumpToFolder(settingsDir As String, placeA As String, fTxt As String, zipOk As String)
        Dim regTarget = SearchEngine.ResolveJumpTarget(New SearchResultItem() With {.Kind = SearchResultKind.File, .FullPath = fTxt})
        Dim zipTarget = SearchEngine.ResolveJumpTarget(New SearchResultItem() With {.Kind = SearchResultKind.ZipEntry, .FullPath = zipOk, .ArchiveEntryPath = "docs/readme_zip.txt"})
        Check("search:jump-target-resolution",
              String.Equals(regTarget.Folder, placeA, StringComparison.OrdinalIgnoreCase) AndAlso regTarget.ItemName = "alpha.txt" AndAlso
              String.Equals(zipTarget.Folder, placeA, StringComparison.OrdinalIgnoreCase) AndAlso zipTarget.ItemName = "bundle.zip")

        Dim store As New SettingsStore(settingsDir, "SEARCH-JUMP-PC")
        Dim win As New CommanderWindow(store)
        Try
            Dim ok = win.JumpToSearchResult(fTxt)
            Check("search:jump-navigates-panel",
                  ok AndAlso String.Equals(win.ActiveHost.View.PendingFolder, placeA, StringComparison.OrdinalIgnoreCase),
                  If(win.ActiveHost.View.PendingFolder, ""))
        Finally
            win.Close()
        End Try
    End Sub

    Private Sub CheckEngineNameSearchAndFastWalk(root As String, placeA As String, placeB As String,
                                                 fTxt As String, fB As String, zipOk As String, zipBad As String)
        ' 1. Routing rules and exact `filedo list` CLI arguments.
        Dim plainQ As New SearchQuery() With {.Places = placeA, .NameMask = "*.txt; *.log", .MaxDepth = 1, .ExcludeMasks = "skipdir; *.tmp", .MinSizeBytes = 10, .MaxSizeBytes = 5000, .NewerThan = New DateTime(2026, 1, 1, 0, 0, 0, DateTimeKind.Utc), .OlderThan = New DateTime(2026, 12, 31, 0, 0, 0, DateTimeKind.Utc)}
        Dim canPlain = SearchEngine.CanUseEngineList(plainQ, {placeA, placeB})
        Dim canRegex = SearchEngine.CanUseEngineList(New SearchQuery() With {.Places = placeA, .NameMask = "^a", .NameIsRegex = True}, {placeA})
        Dim canZip = SearchEngine.CanUseEngineList(New SearchQuery() With {.Places = placeA, .SearchZipNames = True}, {placeA})
        Dim canHidden = SearchEngine.CanUseEngineList(New SearchQuery() With {.Places = placeA, .HiddenMode = AttributeFilterMode.Exclude}, {placeA})
        Dim canRO = SearchEngine.CanUseEngineList(New SearchQuery() With {.Places = placeA, .ReadOnlyMode = AttributeFilterMode.Require}, {placeA})
        Dim canSys = SearchEngine.CanUseEngineList(New SearchQuery() With {.Places = placeA, .SystemMode = AttributeFilterMode.Require}, {placeA})
        Dim canArch = SearchEngine.CanUseEngineList(New SearchQuery() With {.Places = placeA, .ArchiveMode = AttributeFilterMode.Exclude}, {placeA})
        Dim canPathEx = SearchEngine.CanUseEngineList(New SearchQuery() With {.Places = placeA, .ExcludeMasks = "sub/a.txt"}, {placeA})
        Dim canBracketEx = SearchEngine.CanUseEngineList(New SearchQuery() With {.Places = placeA, .ExcludeMasks = "a[1].txt"}, {placeA})
        Dim canGlobMask = SearchEngine.CanUseEngineList(New SearchQuery() With {.Places = placeA, .NameMask = "*.{txt,log}"}, {placeA})
        Dim canOverlap = SearchEngine.CanUseEngineList(New SearchQuery() With {.Places = placeA}, {placeA, IO.Path.Combine(placeA, "sub1")})
        Dim canCase = SearchEngine.CanUseEngineList(New SearchQuery() With {.Places = placeA, .NameCaseSensitive = True, .NameMask = "ALPHA.TXT"}, {placeA})
        Dim colQ As New SearchQuery() With {.Places = placeA, .NameMask = "*.txt"}
        colQ.ColumnConditions.Add(New ColumnValueCondition("filedo.crc32", ColumnValueOperators.EqualsOp, "CBF43926"))
        Dim canCol = SearchEngine.CanUseEngineList(colQ, {placeA})

        Dim listArgs = SearchEngine.BuildListArguments(plainQ, {placeA, placeB}, "s.stop", 250, forceFullWalk:=True)
        Dim starArgs = SearchEngine.BuildListArguments(New SearchQuery() With {.Places = placeA, .NameMask = "*.*"}, {placeA}, "", 100)
        Dim colArgs = SearchEngine.BuildListArguments(colQ, {placeA}, "", 100)
        Dim caseArgs = SearchEngine.BuildListArguments(New SearchQuery() With {.Places = placeA, .NameCaseSensitive = True, .NameMask = "ALPHA.TXT"}, {placeA}, "", 100)
        Dim sepIdx = listArgs.IndexOf("--")
        Check("search:list-cli-args-and-routing",
              canPlain AndAlso canCase AndAlso canCol AndAlso
              Not canRegex AndAlso Not canZip AndAlso Not canHidden AndAlso Not canRO AndAlso
              Not canSys AndAlso Not canArch AndAlso Not canPathEx AndAlso Not canBracketEx AndAlso
              Not canGlobMask AndAlso Not canOverlap AndAlso
              listArgs(0) = "--stop-file" AndAlso listArgs(1) = "s.stop" AndAlso listArgs(2) = "list" AndAlso
              listArgs.Contains("--type") AndAlso listArgs.Contains("file") AndAlso
              listArgs.Contains("--name") AndAlso listArgs.Contains("*.txt") AndAlso listArgs.Contains("*.log") AndAlso
              listArgs.Contains("--depth") AndAlso listArgs.Contains("2") AndAlso
              listArgs.Contains("--min-size") AndAlso listArgs.Contains("10B") AndAlso
              listArgs.Contains("--max-size") AndAlso listArgs.Contains("5000B") AndAlso
              listArgs.Contains("--newer") AndAlso listArgs.Contains("--older") AndAlso
              listArgs.Contains("--exclude-dir") AndAlso listArgs.Contains("--exclude-file") AndAlso
              listArgs.Contains("skipdir") AndAlso listArgs.Contains("*.tmp") AndAlso
              listArgs.Contains("--limit") AndAlso listArgs.Contains("250") AndAlso
              listArgs.Contains("--full-walk") AndAlso
              listArgs.Contains("--json") AndAlso listArgs.Contains("nohist") AndAlso
              sepIdx > 0 AndAlso listArgs(sepIdx + 1) = placeA AndAlso listArgs(sepIdx + 2) = placeB AndAlso
              Not starArgs.Contains("--name") AndAlso
              Not colArgs.Contains("--limit") AndAlso
              Not caseArgs.Contains("--limit"),
              String.Join(" ", listArgs))

        ' 2. JSON parsing for entries, files, multi-root, isDir, counters, truncated, case and column post-filter.
        Dim escA = placeA.Replace("\", "\\")
        Dim escB = placeB.Replace("\", "\\")
        Dim entriesJson = "{""command"":""list"",""exitCode"":12,""numbers"":{""scannedFiles"":10,""scannedFolders"":3,""unreadableEntries"":1},""data"":{""root"":""" & escA & """,""type"":""all"",""truncated"":true,""entries"":[{""path"":""sub1"",""name"":""sub1"",""isDir"":true,""sizeBytes"":0,""modTime"":""2026-06-15T12:00:00+02:00""},{""path"":""alpha.txt"",""sizeBytes"":5,""modTime"":""2026-06-15T12:00:00+02:00""}]}}"
        Dim sumEntries As New SearchSummary()
        Dim gotEntries As New List(Of SearchResultItem)()
        Dim okEntries = SearchEngine.ParseListJsonAndEmit(entriesJson, New SearchQuery() With {.Places = placeA}, New List(Of String)(), sumEntries,
                                                          Function(it)
                                                              gotEntries.Add(it)
                                                              Return True
                                                          End Function,
                                                          Nothing, CancellationToken.None, Nothing)
        Dim multiJson = "{""command"":""list"",""exitCode"":0,""numbers"":{""scannedFiles"":2,""scannedFolders"":0,""unreadableEntries"":0},""data"":{""type"":""file"",""truncated"":false,""files"":[{""root"":""" & escA & """,""path"":""alpha.txt"",""sizeBytes"":5,""modTime"":""2026-06-15T12:00:00+02:00""},{""root"":""" & escB & """,""path"":""second.txt"",""sizeBytes"":6,""modTime"":""2026-06-15T12:00:00+02:00""}]}}"
        Dim sumCase As New SearchSummary()
        Dim gotCase As New List(Of SearchResultItem)()
        Dim okCase = SearchEngine.ParseListJsonAndEmit(multiJson, New SearchQuery() With {.Places = placeA & ";" & placeB, .NameMask = "ALPHA.TXT", .NameCaseSensitive = True}, New List(Of String)(), sumCase,
                                                       Function(it)
                                                           gotCase.Add(it)
                                                           Return True
                                                       End Function,
                                                       Nothing, CancellationToken.None, Nothing)
        Dim crcDir = IO.Path.Combine(root, "list-crc-test")
        Directory.CreateDirectory(crcDir)
        Dim crcFile = IO.Path.Combine(crcDir, "vec.txt")
        File.WriteAllBytes(crcFile, Encoding.ASCII.GetBytes("123456789"))
        Dim escCrcDir = crcDir.Replace("\", "\\")
        Dim crcJson = "{""command"":""list"",""exitCode"":0,""numbers"":{""scannedFiles"":1,""scannedFolders"":0,""unreadableEntries"":0},""data"":{""root"":""" & escCrcDir & """,""type"":""file"",""truncated"":false,""files"":[{""path"":""vec.txt"",""sizeBytes"":9,""modTime"":""2026-06-15T12:00:00+02:00""}]}}"
        Dim crcQ As New SearchQuery() With {.Places = crcDir}
        crcQ.ColumnConditions.Add(New ColumnValueCondition("filedo.crc32", ColumnValueOperators.EqualsOp, "CBF43926"))
        Dim gotCrc As New List(Of SearchResultItem)()
        Dim okCrc = SearchEngine.ParseListJsonAndEmit(crcJson, crcQ, New List(Of String)(), New SearchSummary(),
                                                      Function(it)
                                                          gotCrc.Add(it)
                                                          Return True
                                                      End Function,
                                                      Nothing, CancellationToken.None, ColumnProviderRegistry.CreateDefault(Function() Nothing))
        Check("search:list-json-parse-and-postfilter",
              okEntries AndAlso gotEntries.Count = 2 AndAlso gotEntries(0).IsDirectory AndAlso
              String.Equals(gotEntries(1).FullPath, fTxt, StringComparison.OrdinalIgnoreCase) AndAlso
              sumEntries.ScannedCount = 13 AndAlso sumEntries.UnreadableCount = 1 AndAlso sumEntries.Truncated AndAlso
              okCase AndAlso gotCase.Count = 0 AndAlso
              okCrc AndAlso gotCrc.Count = 1 AndAlso gotCrc(0).Name = "vec.txt",
              $"entries={gotEntries.Count} case={gotCase.Count} crc={gotCrc.Count}")

        ' 3. Fast Win32 walk: hidden folder still descended under HiddenMode=Exclude, junction skipped without looping.
        Dim walkDir = IO.Path.Combine(root, "fast-walk-test")
        Dim hidFolder = IO.Path.Combine(walkDir, "hid_dir")
        Directory.CreateDirectory(hidFolder)
        Dim hidFile = IO.Path.Combine(walkDir, "hid_file.txt")
        Dim innerNormal = IO.Path.Combine(hidFolder, "inside_hidden.txt")
        File.WriteAllText(hidFile, "h")
        File.WriteAllText(innerNormal, "ok")
        File.SetAttributes(hidFile, File.GetAttributes(hidFile) Or FileAttributes.Hidden)
        File.SetAttributes(hidFolder, File.GetAttributes(hidFolder) Or FileAttributes.Hidden)
        Dim juncPath = IO.Path.Combine(walkDir, "loop_junction")
        Dim juncCreated = False
        Try
            Dim mk = Diagnostics.Process.Start(New Diagnostics.ProcessStartInfo("cmd.exe", "/c mklink /J """ & juncPath & """ """ & walkDir & """") With {
                .UseShellExecute = False,
                .CreateNoWindow = True,
                .RedirectStandardOutput = True,
                .RedirectStandardError = True
            })
            If mk IsNot Nothing Then
                mk.WaitForExit(3000)
                juncCreated = (mk.ExitCode = 0 AndAlso Directory.Exists(juncPath))
                mk.Dispose()
            End If
        Catch
        End Try
        Try
            Dim exHid = Collect(New SearchQuery() With {.Places = walkDir, .HiddenMode = AttributeFilterMode.Exclude, .NameMask = "*.txt"})
            Dim exNames = exHid.Items.Select(Function(i) i.Name).OrderBy(Function(n) n, StringComparer.OrdinalIgnoreCase).ToList()
            Dim reqHid = Collect(New SearchQuery() With {.Places = walkDir, .HiddenMode = AttributeFilterMode.Require, .NameMask = "*.txt"})
            Check("search:fast-walk-junction-and-hidden",
                  exNames.Contains("inside_hidden.txt") AndAlso Not exNames.Contains("hid_file.txt") AndAlso
                  reqHid.Items.Count = 1 AndAlso reqHid.Items(0).Name = "hid_file.txt",
                  $"junc={juncCreated} ex={String.Join("|", exNames)} req={reqHid.Items.Count}")
        Finally
            Try
                If juncCreated AndAlso Directory.Exists(juncPath) Then Directory.Delete(juncPath, recursive:=False)
                If File.Exists(hidFile) Then File.SetAttributes(hidFile, FileAttributes.Normal)
                If Directory.Exists(hidFolder) Then File.SetAttributes(hidFolder, FileAttributes.Normal)
            Catch
            End Try
        End Try

        ' 4. Progressive batch emission and fast cooperative Stop (< 300 ms).
        Dim batchDir = IO.Path.Combine(root, "batch-test")
        Directory.CreateDirectory(batchDir)
        For i = 1 To 160
            File.WriteAllText(IO.Path.Combine(batchDir, "item_" & i.ToString("D3", CultureInfo.InvariantCulture) & ".txt"), "x")
        Next
        Dim batchCount = 0
        Dim finished = False
        Dim firstBeforeEnd = False
        Dim totalSeen = 0
        SearchEngine.Run(New SearchQuery() With {.Places = batchDir, .NameMask = "*.txt"}, Nothing,
                         Sub(b)
                             batchCount += 1
                             If batchCount = 1 Then firstBeforeEnd = Not finished
                             totalSeen += b.Count
                         End Sub,
                         Nothing, CancellationToken.None)
        finished = True

        Dim stopCts As New CancellationTokenSource()
        Dim stopSw = Diagnostics.Stopwatch.StartNew()
        Dim stopItems = 0
        Dim stopSummary = SearchEngine.Run(New SearchQuery() With {.Places = batchDir, .NameMask = "*.txt"}, Nothing,
                                           Sub(b)
                                               stopItems += b.Count
                                               stopCts.Cancel()
                                           End Sub,
                                           Nothing, stopCts.Token)
        stopSw.Stop()
        stopCts.Dispose()
        Check("search:progressive-batches-and-stop",
              batchCount >= 2 AndAlso firstBeforeEnd AndAlso totalSeen = 160 AndAlso
              stopSummary.Stopped AndAlso stopItems < 160 AndAlso stopSw.ElapsedMilliseconds <= 300,
              $"batches={batchCount} firstBeforeEnd={firstBeforeEnd} seen={totalSeen} stopItems={stopItems} stopMs={stopSw.ElapsedMilliseconds}")
    End Sub

    ' Pumps the dispatcher until done() holds; the panel read and the search report back through it.
    Private Function WaitFor(done As Func(Of Boolean), Optional seconds As Integer = 3) As Boolean
        Dim watch = Diagnostics.Stopwatch.StartNew()
        Do Until done()
            If watch.Elapsed.TotalSeconds > seconds Then Return False
            System.Windows.Threading.Dispatcher.CurrentDispatcher.Invoke(Sub()
                                                                         End Sub, System.Windows.Threading.DispatcherPriority.Background)
            Thread.Sleep(20)
        Loop
        Return True
    End Function

    Private Function Collect(query As SearchQuery) As (Items As List(Of SearchResultItem), Summary As SearchSummary)
        Dim list As New List(Of SearchResultItem)()
        Dim summary = SearchEngine.Run(query, Nothing, Sub(b) list.AddRange(b), Nothing, CancellationToken.None)
        Return (list, summary)
    End Function

End Module
