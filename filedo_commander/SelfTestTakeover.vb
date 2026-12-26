Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text

' The self-test rows of FILEDO-0406 (run from SelfTest.Run): a synthetic Total Commander folder (made-up
' names only) with a UTF-16 main file and sections redirected to other files; every section parses,
' keys sort into taken, held, offered-off and dropped with reasons, the colour scheme builds, the
' Total Commander files are left untouched, a take-over writes Commander's settings and Undo puts them
' back, and an unreadable or foreign file is refused with a plain message.
Friend Module SelfTestTakeover

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private ReadOnly MainLines As String() = {
        "[Configuration]", "DarkMode=0",
        "[AllResolutions]", "FontName=Sample Sans", "FontSize=9", "FontWeight=700",
        "[DirMenu]", "RedirectSection=%COMMANDER_PATH%\User\DirMenu.ini",
        "[Shortcuts]", "RedirectSection=%COMMANDER_PATH%\User\Shortcuts.ini",
        "[ShortcutsWin]", "F2=cm_CompareFilesByContent", "F5=em_TeraCopy_cope", "W=em_webinst", "F4=em_f4",
        "[Colors]", "RedirectSection=%COMMANDER_PATH%\colors\theme.ini",
        "[left]", "path=C:\Delta\",
        "[lefttabs]", "0_path=C:\Alpha\", "1_path=C:\Beta\", "activetab=1",
        "[righttabs]", "0_path=D:\Gamma\", "activetab=0",
        "[Selection]", "0=*.txt", "1=2026-01*",
        "[MkDirHistory]", "0=12", "1=11", "2=draft",
        "[searches]", "Recent_SearchFor=", "Recent_SearchFlags=0|000002000020|||1|0|||||0000|",
        "Pictures_SearchFor=*.jpg;*.png", "Pictures_SearchFlags=0|000002000020||||||||22220|0000|"}

    Private ReadOnly ShortcutLines As String() = {
        "[Shortcuts]", "F2=cm_RenameSingleFile", "C+H=cm_SwitchHidSys", "C+HOME=cm_GoToFirstFile", "CA+P=em_PS",
        "F9=cm_CreateShortcut", "C+1=cm_SrcCustomView1", "S+OEM_-=em_|", "C+OEM_US`~=em_executor",
        "S+U=em_unpackUPX", "C+K=cm_NoSuchCommand", "A+F4=cm_Exit"}

    Private ReadOnly DirMenuLines As String() = {
        "[DirMenu]", "menu1=&Work", "cmd1=cd C:\Alpha", "menu2=-", "menu3=-Sub", "menu4=Beta", "cmd4=cd C:\Beta",
        "menu5=--", "menu6=Desktop", "cmd6=cm_OpenDesktop"}

    Private ReadOnly ThemeLines As String() = {
        "[Colors]", "BackColor=16777215", "ForeColor=0", "CursorColor=8388608", "CursorText=16777215", "MarkColor=255",
        "ColorFilter1=>Recent", "ColorFilter1Color=255", "ColorFilter2=>Pictures", "ColorFilter2Color=32768"}

    ' FILEDO-0464: every condition kind, from a synthetic Total Commander file to the painted row. The rules in
    ' order: a mask with an exclusion, a size over 1 MB, folders only, a mask not older than 2 days, then two
    ' that cannot colour a list (a hidden-attribute condition, a date range).
    Private ReadOnly ConditionLines As String() = {
        "[Configuration]", "DarkMode=0",
        "[Colors]",
        "ColorFilter1=>Text", "ColorFilter1Color=1", "ColorFilter2=>Big", "ColorFilter2Color=2",
        "ColorFilter3=>Dirs", "ColorFilter3Color=3", "ColorFilter4=>Fresh", "ColorFilter4Color=4",
        "ColorFilter5=>Hidden", "ColorFilter5Color=5", "ColorFilter6=>Dated", "ColorFilter6Color=6",
        "[searches]",
        "Text_SearchFor=*.txt|skip*", "Text_SearchFlags=0|000002000020||||||||22220|0000|",
        "Big_SearchFor=", "Big_SearchFlags=0|000002000020|||||1|1|2||0000|",
        "Dirs_SearchFor=", "Dirs_SearchFlags=0|000002000020||||||||22221|0000|",
        "Fresh_SearchFor=*.log", "Fresh_SearchFlags=0|000002000020|||2|1|||||0000|",
        "Hidden_SearchFor=*.*", "Hidden_SearchFlags=0|000002000020||||||||21222|0000|",
        "Dated_SearchFor=*.*", "Dated_SearchFlags=0|000002000020|01.01.2020|31.12.2020|||||||0000|"}

    Private Sub RuleConditions(scratch As String, registry As ActionRegistry, scheme As PanelScheme)
        Dim main = Path.Combine(scratch, "tc-conditions.ini")
        File.WriteAllText(main, String.Join(vbCrLf, ConditionLines), Encoding.ASCII)
        Dim problem As String = Nothing
        Dim s = TcReader.Read(main, registry, problem)
        Dim store As New SettingsStore(Path.Combine(scratch, "tc-conditions"), "SELFTEST")
        Dim applied = If(s Is Nothing, problem, TcTakeover.Apply(store, s))
        store.SharedPart.Reload()
        Dim own = TcColorRules.Read(store.SharedPart)
        If applied IsNot Nothing OrElse own Is Nothing Then
            Check("tc:rules-conditions", False, If(applied, "no rules stored"))
            Return
        End If

        Dim now = DateTime.Now
        Dim rules As New FileColorRules() With {.Own = own}
        Dim paint = Function(name As String, size As Long, age As TimeSpan, folder As Boolean) If(rules.Classify(
            New PanelItem(name, size, now - age, folder), now, scheme), "none")
        Dim old = TimeSpan.FromDays(10)
        Dim got = {paint("a.txt", 1, old, False), paint("skip.txt", 1, old, False),
                   paint("big.bin", 2L << 20, old, False), paint("edge.bin", 1L << 20, old, False),
                   paint("work", 0, old, True), paint("x.log", 1, TimeSpan.FromDays(1), False),
                   paint("x.log", 1, TimeSpan.FromDays(3), False)}
        Check("tc:rules-conditions", got.SequenceEqual({"tc:#010000", "none", "tc:#020000", "none", "tc:#030000", "tc:#040000", "none"}),
              String.Join(",", got))

        Dim fresh = TimeSpan.FromMinutes(5)
        Check("tc:rules-ahead-of-builtin", paint("new.dat", 1, fresh, False) = "age.minutes" AndAlso
              paint("a.txt", 1, fresh, False) = "tc:#010000", paint("new.dat", 1, fresh, False) & "," & paint("a.txt", 1, fresh, False))

        Dim preview = TcTakeover.PreviewLines(s, "en")
        Check("tc:rules-refused", own.Count = 4 AndAlso
              preview.Contains("Not taken: colour rule Hidden - an attribute condition is not supported") AndAlso
              preview.Contains("Not taken: colour rule Dated - a date range is not supported"),
              own.Count & "; " & String.Join("; ", preview.Where(Function(l) l.Contains("colour rule "))))
    End Sub

    Public Sub Run(scratch As String)
        Dim tc = Path.Combine(scratch, "tc-fixture")
        Directory.CreateDirectory(Path.Combine(tc, "User"))
        Directory.CreateDirectory(Path.Combine(tc, "colors"))
        Dim main = Path.Combine(tc, "wincmd.ini")
        File.WriteAllText(main, String.Join(vbCrLf, MainLines), New UnicodeEncoding(False, True))
        File.WriteAllText(Path.Combine(tc, "User", "Shortcuts.ini"), String.Join(vbCrLf, ShortcutLines), Encoding.ASCII)
        File.WriteAllText(Path.Combine(tc, "User", "DirMenu.ini"), String.Join(vbCrLf, DirMenuLines), New UnicodeEncoding(False, True))
        File.WriteAllText(Path.Combine(tc, "colors", "theme.ini"), String.Join(vbCrLf, ThemeLines), New UTF8Encoding(True))
        Dim before = Directory.GetFiles(tc, "*", SearchOption.AllDirectories).ToDictionary(Function(f) f, Function(f) File.ReadAllBytes(f))
        Dim SnapshotFiles = Function(folder As String) Directory.GetFiles(folder, "*", SearchOption.AllDirectories).
            ToDictionary(Function(f) f.Substring(folder.Length).TrimStart(Path.DirectorySeparatorChar), Function(f) File.ReadAllBytes(f), StringComparer.OrdinalIgnoreCase)
        Dim SameFiles = Function(folder As String, snapshot As Dictionary(Of String, Byte()))
                            Dim current = SnapshotFiles(folder)
                            Return current.Count = snapshot.Count AndAlso snapshot.All(Function(p) current.ContainsKey(p.Key) AndAlso current(p.Key).SequenceEqual(p.Value))
                        End Function

        Check("tc:find-pointed-folder", TcFolder.MainFileIn(tc) = main)
        Dim problem As String = Nothing
        Dim registry = ActionRegistry.Create()
        Dim s = TcReader.Read(main, registry, problem)
        Check("tc:read", s IsNot Nothing, problem)
        If s Is Nothing Then Return
        Check("tc:sections-all-read", s.NotRead.Count = 0, String.Join("; ", s.NotRead))
        Check("tc:hotlist", s.HotlistEntries = 2 AndAlso s.Hotlist.Lines.Count = 4 AndAlso s.Hotlist.Lines(0).KeyLetter = "W" AndAlso
              s.Hotlist.Lines(0).Title = "Work" AndAlso s.Hotlist.Lines(3).Level = 1, "entries " & s.HotlistEntries & ", lines " & s.Hotlist.Lines.Count)
        Check("tc:tabs", s.LeftTabs.Count = 3 AndAlso s.LeftTabs(1) = "C:\Delta\" AndAlso s.RightTabs.Count = 1 AndAlso s.LeftActiveTab = 1,
              s.LeftTabs.Count & "/" & s.RightTabs.Count)
        Check("tc:font", s.FontName = "Sample Sans" AndAlso s.FontSize = 9 AndAlso s.FontBold)
        Check("tc:colours", s.Colors.Count = 5 AndAlso s.Colors("mark.text") = System.Windows.Media.Color.FromRgb(255, 0, 0) AndAlso
              s.Colors("cursor.bar") = System.Windows.Media.Color.FromRgb(0, 0, 128), "colours " & s.Colors.Count)
        Check("tc:colour-rules", s.ColorRules.Count = 2 AndAlso s.ColorRules(1).Search = "Pictures")
        Check("tc:masks-and-new-folders", s.SelectionMasks.Count = 2 AndAlso s.NewFolderNames.Count = 3)

        Check("tc:key-chord-notation", TcKeys.ChordText("CAS+F", False) = "Ctrl+Shift+Alt+F" AndAlso TcKeys.ChordText("S+OEM_-", False) = "Shift+Minus" AndAlso
              TcKeys.ChordText("S+F8", True) = "Shift+Win+F8" AndAlso TcKeys.ChordText("C+HOME", False) = "Ctrl+Home")
        Dim taken = s.Keys.Where(Function(k) k.Verdict = TcKeyVerdict.Taken).Select(Function(k) k.Chord).ToList()
        Check("tc:keys-taken", taken.SequenceEqual({"F2", "Ctrl+H", "Ctrl+Home", "Ctrl+Alt+P", "F9", "Ctrl+1", "Shift+Minus", "Ctrl+Backquote"}), String.Join(",", taken))
        Dim held = s.Keys.Where(Function(k) k.Verdict = TcKeyVerdict.Held).Select(Function(k) k.TcKey).ToList()
        Dim sampleHeld = TcKeys.Sort(New List(Of KeyValuePair(Of String, String)) From {New KeyValuePair(Of String, String)("C+9", "em_f9")}, False, registry)
        Check("tc:keys-held", held.Count = 0 AndAlso sampleHeld.Count = 1 AndAlso sampleHeld(0).Verdict = TcKeyVerdict.Held AndAlso
              sampleHeld(0).Reason.StartsWith("waits for M", StringComparison.Ordinal), String.Join(",", held))
        Dim offered = s.Keys.Where(Function(k) k.Verdict = TcKeyVerdict.OfferedOff).Select(Function(k) k.Chord).ToList()
        Check("tc:keys-offered-off", offered.SequenceEqual({"Win+F2", "Win+F4"}), String.Join(",", offered))
        Dim dropped = s.Keys.Where(Function(k) k.Verdict = TcKeyVerdict.Dropped).ToList()
        Check("tc:keys-dropped-with-reasons", dropped.Count = 5 AndAlso dropped.All(Function(k) k.Reason.Length > 0),
              String.Join(",", dropped.Select(Function(k) k.TcKey & ":" & k.Reason)))

        Dim schemeProblem As String = Nothing
        Dim json = TcTakeover.BuildSchemeJson(s, schemeProblem)
        Dim scheme = If(json Is Nothing, Nothing, PanelScheme.Parse(json, TcTakeover.SchemeId, "user", schemeProblem))
        Check("tc:scheme-built", scheme IsNot Nothing AndAlso Not scheme.IsDark AndAlso scheme.PanelFont = "Sample Sans" AndAlso
              scheme.ColorOf("mark.text") = System.Windows.Media.Color.FromRgb(255, 0, 0), schemeProblem)
        ' FILEDO-0923: the fixture's cursor colour frames the row; it never fills the chrome.
        Check("tc:scheme-cursor-colour-frames", scheme IsNot Nothing AndAlso scheme.CursorFrame AndAlso
              scheme.ColorOf("cursor.frame") = System.Windows.Media.Color.FromRgb(0, 0, 128) AndAlso
              scheme.ColorOf("cursor.bar") = System.Windows.Media.Color.FromRgb(&HCC, &HE8, &HFF) AndAlso
              scheme.ColorOf("cursor.text") = System.Windows.Media.Color.FromRgb(0, 0, 0))
        ' FILEDO-0925: the taken-over colours, as the panels draw them, hold every pair.
        Dim drawn = SchemeLibrary.Effective(scheme, False, False)
        Check("tc:scheme-lifted-readable", drawn IsNot Nothing AndAlso drawn.FailingPairs().Count = 0,
              If(drawn Is Nothing, "no scheme", String.Join("; ", drawn.FailingPairs())))
        Check("tc:preview-lines", TcTakeover.PreviewLines(s).Count = 6 + dropped.Count)

        ' Take over into a scratch settings folder, then undo.
        Dim store As New SettingsStore(Path.Combine(scratch, "tc-settings"), "SELFTEST")
        Dim userSchemeDir = SchemeLibrary.UserFolder(store)
        Directory.CreateDirectory(userSchemeDir)
        Dim userSchemeFile = Path.Combine(userSchemeDir, TcTakeover.SchemeId & ".json")
        Dim originalSchemeBytes = New UTF8Encoding(True).GetBytes("{""name"":""Existing"",""dark"":false}" & vbCrLf)
        File.WriteAllBytes(userSchemeFile, originalSchemeBytes)
        store.SharedPart.SetString(SchemeLibrary.SchemeSetting, "far-manager")
        store.SharedPart.SetString(KeyMap.SchemeSetting, "tc")
        store.SharedPart.Save()
        Dim prePanels As New WindowPanels()
        prePanels.Left.Tabs.Add(New PanelTab("C:\PreLeft"))
        prePanels.Right.Tabs.Add(New PanelTab("D:\PreRight"))
        prePanels.Write(store.PcPart, 0)
        store.PcPart.Save()
        Dim coreBeforeShared = File.ReadAllText(store.SharedPart.FilePath, Encoding.UTF8)
        Dim coreBeforePc = File.ReadAllText(store.PcPart.FilePath, Encoding.UTF8)
        Dim applied = TcTakeover.Apply(store, s)
        Check("tc:takeover", applied Is Nothing, applied)
        store.SharedPart.Reload()
        store.PcPart.Reload()
        Dim map As New KeyMap(registry)
        map.Load(store.SharedPart)
        Dim tcTakenResolved = map.Resolve(KeyChord.Parse("F2"))?.Id = "file.rename" AndAlso
                              map.Resolve(KeyChord.Parse("Ctrl+H"))?.Id = "view.hidden" AndAlso
                              map.Resolve(KeyChord.Parse("Ctrl+Home"))?.Id = "nav.first" AndAlso
                              map.Resolve(KeyChord.Parse("Ctrl+Alt+P"))?.Id = "app.powershell" AndAlso
                              map.Resolve(KeyChord.Parse("F9"))?.Id = "file.shortcut" AndAlso
                              map.Resolve(KeyChord.Parse("Shift+Minus"))?.Id = "bar.menu" AndAlso
                              map.Mine.ContainsKey("Ctrl+Backquote") AndAlso map.Mine("Ctrl+Backquote") = "user.em_executor"
        Dim tcBaseKept = map.Resolve(KeyChord.Parse("Ctrl+P"))?.Id = "cmdline.curPath" AndAlso
                         map.Resolve(KeyChord.Parse("Ctrl+F1"))?.Id = "view.brief"
        Dim winKeysOff = map.Resolve(KeyChord.Parse("Win+F2")) Is Nothing AndAlso
                         map.Resolve(KeyChord.Parse("Win+F4")) Is Nothing AndAlso
                         Not map.Mine.ContainsKey("Win+F2") AndAlso Not map.Mine.ContainsKey("Win+F4")
        Check("tc:takeover-keys", map.Mine.Count = 8 AndAlso tcTakenResolved AndAlso tcBaseKept AndAlso winKeysOff,
              "mine " & map.Mine.Count & "; taken=" & tcTakenResolved & "; base=" & tcBaseKept & "; winOff=" & winKeysOff)
        Check("tc:takeover-scheme", store.SharedPart.GetString(SchemeLibrary.SchemeSetting) = TcTakeover.SchemeId AndAlso
              File.Exists(userSchemeFile))
        Check("tc:takeover-hotlist-tabs", Hotlist.Read(store.SharedPart).Lines.Count = 4 AndAlso
              WindowPanels.Read(store.PcPart, 0, 10).Left.Tabs.Count = 3)
        ' FILEDO-0556: each stored part has a reader.
        Dim own = TcColorRules.Read(store.SharedPart)
        Dim now = DateTime.Now
        Dim rules As New FileColorRules() With {.Own = own}
        Dim paint = Function(name As String, modified As DateTime) rules.Classify(
            New PanelItem(name, 1, modified, False), now, scheme)
        Check("tc:reader-colour-rules", own IsNot Nothing AndAlso own.Count = 2 AndAlso
              paint("a.txt", now.AddMinutes(-5)) = "tc:#FF0000" AndAlso paint("a.JPG", now.AddDays(-3)) = "tc:#008000" AndAlso
              paint("a.txt", now.AddDays(-3)) Is Nothing)
        Check("tc:reader-selection-masks", PanelOptions.OfferedMasks(store.SharedPart).SequenceEqual({"*.txt", "2026-01*"}))
        Dim names = TcTakeover.ReadList(store.SharedPart, TcTakeover.NewFolderSetting)
        Dim line As TextBox = Nothing
        Dim asked = TextPrompt.Build(Nothing, "t", "l", "", "OK", "en", Function(r) Brushes.Gray, -1, "", names, line)
        Dim offeredList = CType(asked.Content, StackPanel).Children.OfType(Of ListBox)().FirstOrDefault()
        If offeredList IsNot Nothing Then offeredList.SelectedIndex = 1
        Check("tc:reader-new-folder-names", names.SequenceEqual({"12", "11", "draft"}) AndAlso line.Text = "11")
        asked.Close()

        Check("tc:undo", TcTakeover.CanUndo(store) AndAlso TcTakeover.Undo(store))
        store.SharedPart.Reload()
        store.PcPart.Reload()
        Dim coreAfterShared = File.ReadAllText(store.SharedPart.FilePath, Encoding.UTF8)
        Dim coreAfterPc = File.ReadAllText(store.PcPart.FilePath, Encoding.UTF8)
        Dim restoredSchemeBytes = If(File.Exists(userSchemeFile), File.ReadAllBytes(userSchemeFile), Array.Empty(Of Byte)())
        Dim coreExact = SameJsonObject(coreBeforeShared, coreAfterShared) AndAlso
                        SameJsonObject(coreBeforePc, coreAfterPc) AndAlso
                        restoredSchemeBytes.SequenceEqual(originalSchemeBytes)
        Dim mapAfterUndo As New KeyMap(registry)
        mapAfterUndo.Load(store.SharedPart)
        Check("tc:undo-restored", store.SharedPart.GetString(SchemeLibrary.SchemeSetting) = "far-manager" AndAlso
              store.SharedPart.GetNode(KeyMap.MineSetting) Is Nothing AndAlso store.SharedPart.GetNode(Hotlist.SettingName) Is Nothing AndAlso
              Not store.SharedPart.HasKey(TcTakeover.UndoSetting) AndAlso Not store.SharedPart.HasKey(KeyMap.MineSetting) AndAlso
              mapAfterUndo.Resolve(KeyChord.Parse("F2"))?.Id = "panel.reread" AndAlso
              WindowPanels.Read(store.PcPart, 0, 10).Left.Tabs(0).Folder = "C:\PreLeft" AndAlso
              coreExact AndAlso Not TcTakeover.CanUndo(store),
              "exact=" & coreExact & "; F2=" & mapAfterUndo.Resolve(KeyChord.Parse("F2"))?.Id)

        ' Distinct base-scheme precedence: under Norton/DOS, imported keys override colliding NC bindings
        ' while untouched NC base bindings stay active; Undo restores the NC bindings.
        Dim ncStore As New SettingsStore(Path.Combine(scratch, "tc-settings-nc"), "SELFTEST")
        ncStore.SharedPart.SetString(KeyMap.SchemeSetting, "nc")
        ncStore.SharedPart.SetString(SchemeLibrary.SchemeSetting, "far-manager")
        ncStore.SharedPart.Save()
        Dim ncApplied = TcTakeover.Apply(ncStore, s)
        ncStore.SharedPart.Reload()
        Dim ncMap As New KeyMap(registry)
        ncMap.Load(ncStore.SharedPart)
        Check("tc:takeover-keys-nc-precedence", ncApplied Is Nothing AndAlso
              ncMap.Scheme = KeyScheme.NortonDos AndAlso
              ncMap.Resolve(KeyChord.Parse("F2"))?.Id = "file.rename" AndAlso
              ncMap.Resolve(KeyChord.Parse("Ctrl+H"))?.Id = "view.hidden" AndAlso
              ncMap.Resolve(KeyChord.Parse("Ctrl+F1"))?.Id = "panel.leftOnOff" AndAlso
              ncMap.Resolve(KeyChord.Parse("Ctrl+P"))?.Id = "panel.inactiveOnOff",
              $"F2={ncMap.Resolve(KeyChord.Parse("F2"))?.Id}; Ctrl+H={ncMap.Resolve(KeyChord.Parse("Ctrl+H"))?.Id}; Ctrl+F1={ncMap.Resolve(KeyChord.Parse("Ctrl+F1"))?.Id}")
        Dim ncUndone = TcTakeover.Undo(ncStore)
        ncStore.SharedPart.Reload()
        Dim ncRestored As New KeyMap(registry)
        ncRestored.Load(ncStore.SharedPart)
        Check("tc:takeover-keys-nc-undo", ncUndone AndAlso
              ncRestored.Scheme = KeyScheme.NortonDos AndAlso
              ncRestored.Resolve(KeyChord.Parse("F2"))?.Id = "menu.user" AndAlso
              ncRestored.Resolve(KeyChord.Parse("Ctrl+H"))?.Id = "view.branch" AndAlso
              ncRestored.Resolve(KeyChord.Parse("Ctrl+F1"))?.Id = "panel.leftOnOff" AndAlso
              Not File.Exists(Path.Combine(SchemeLibrary.UserFolder(ncStore), TcTakeover.SchemeId & ".json")),
              $"undone={ncUndone}; F2={ncRestored.Resolve(KeyChord.Parse("F2"))?.Id}; Ctrl+H={ncRestored.Resolve(KeyChord.Parse("Ctrl+H"))?.Id}")

        ' Separate bar and command actions each own their snapshot and must restore every persisted file.
        Dim barFolder = Path.Combine(scratch, "tc-bar-settings")
        Dim bars = New BarLibrary(barFolder)
        bars.SaveBar(StarterBars.Create().First())
        bars.UserCommands.Add(New UserCommand() With {.Id = "existing", .Name = "Existing", .Program = "sample.exe"})
        bars.SaveUserCommands()
        Dim barBefore = SnapshotFiles(barFolder)
        Dim imported As New TcBarSet()
        imported.Bars.Add(New CommandBar() With {.FileName = "imported", .Place = BarPlace.Top, .Slot = 0})
        imported.UserCommands.Add(New UserCommand() With {.Id = "incoming", .Name = "Incoming", .Program = "other.exe"})
        Check("tc:bars-apply", TcBarTakeIn.Apply(bars, imported, takeCommands:=False, undoFileName:=SettingsPageBars.BarsUndoFile) Is Nothing)
        Check("tc:bars-undo", TcBarTakeIn.Undo(bars, SettingsPageBars.BarsUndoFile) AndAlso SameFiles(barFolder, barBefore))
        Dim afterBarUndo = SnapshotFiles(barFolder)
        Check("tc:commands-apply", TcBarTakeIn.Apply(bars, imported, takeBars:=Array.Empty(Of String)(), takeCommands:=True,
              undoFileName:=SettingsPageUserCommands.UserCommandsUndoFile) Is Nothing)
        Check("tc:commands-undo", TcBarTakeIn.Undo(bars, SettingsPageUserCommands.UserCommandsUndoFile) AndAlso SameFiles(barFolder, afterBarUndo))

        Dim untouched = before.All(Function(p) File.Exists(p.Key) AndAlso File.ReadAllBytes(p.Key).SequenceEqual(p.Value)) AndAlso
                        Directory.GetFiles(tc, "*", SearchOption.AllDirectories).Length = before.Count
        Check("tc:tc-folder-untouched", untouched)

        MalformedAndMissingKeys(scratch, registry)
        BarFixtureAndUndoAudit(scratch, SnapshotFiles, SameFiles)
        UndoUiActionsAudit(scratch)

        RuleConditions(scratch, registry, scheme)
        ConfigScalars(scratch, registry)
        ConfigExtras(scratch, registry)
        LayoutFlags(scratch, registry)
        ColumnsAndAssociations(scratch, registry)
        RepeatableDiffAndSideBySide(scratch, registry)
        CrossFamilyPreviewAndRepeatUndo(scratch, registry)

        ' Refusals: a binary file, a foreign ini, a missing file - each with a plain message.
        Dim binary = Path.Combine(scratch, "tc-binary.ini")
        File.WriteAllBytes(binary, {0, 1, 2, 3, 200, 7, 0, 9})
        Dim p1 As String = Nothing, p2 As String = Nothing, p3 As String = Nothing
        Dim foreign = Path.Combine(scratch, "tc-foreign.ini")
        File.WriteAllText(foreign, "[Other]" & vbCrLf & "a=1")
        Check("tc:refuse-binary", TcReader.Read(binary, registry, p1) Is Nothing AndAlso p1 IsNot Nothing AndAlso p1.StartsWith("The ", StringComparison.Ordinal), p1)
        Dim foreignRead = TcReader.Read(foreign, registry, p2)
        Check("tc:refuse-foreign", foreignRead Is Nothing AndAlso p2 IsNot Nothing,
              If(p2, "read: " & If(foreignRead Is Nothing, "nothing", foreignRead.Keys.Count & " keys")))
        Check("tc:refuse-missing", TcReader.Read(Path.Combine(scratch, "none.ini"), registry, p3) Is Nothing AndAlso p3 IsNot Nothing, p3)
        LocalizedSchemeRefusals(scratch, registry)
    End Sub

    ' FILEDO-1536: custom column views, file-kind actions and tab/title colours from a synthetic file. Two
    ' views map (one with a key that collides with a built-in view, one with a free key), one has only plugin
    ' fields; the file kinds fall into mapped, done by FileDO itself and not taken; the take-over adds the
    ' views next to the user's own, a repeat does not double them, Undo puts the setting back exactly and
    ' the Total Commander file is never touched.
    Private ReadOnly ColumnAssocLines As String() = {
        "[Configuration]", "DarkMode=0",
        "[Shortcuts]", "C+1=cm_SrcCustomView1", "CS+F7=cm_SrcCustomView2",
        "[Colors]", "BackColor=16777215", "ForeColor=0", "ActiveTitle=255", "InactiveTitle=65280", "ActiveTabColor=16711680",
        "[CustomFields]", "Titles=Sizes and dates|Media|Plugins only",
        "Contents1=[=tc.size.bytes]\n[=tc.writedate]\n[=tc.creationdate.yMD]",
        "Headers1=Bytes\nChanged\nMade", "Widths1=200,80,110,120",
        "Contents2=[=tc.size]\n[=id3.Artist]\n[=tc.attributes]\n[=tc.writedate] [=tc.writetime]\n[=tc.accessdate]",
        "Headers2=Size\nArtist\nAttr\nWhen\nOpened", "Widths2=-100,70,120,60,80,90",
        "Contents3=[=id3.Title]",
        "[Associations]",
        "Filter1=*.txt *.log", "Filter1_open=***CM_LIST %1",
        "Filter2=*.docx", "Filter2_open=**",
        "Filter3=*.psd", "Filter3_open=""C:\Tools\paint.exe"" ""%1""",
        "Filter4=*.xyz", "Filter4_open=***CM_NOSUCH",
        "Filter5=*.nop",
        "mp3=player.exe %1"}

    Private Sub ColumnsAndAssociations(scratch As String, registry As ActionRegistry)
        Dim dir = Path.Combine(scratch, "tc-columns-assoc")
        Directory.CreateDirectory(dir)
        Dim main = Path.Combine(dir, "wincmd.ini")
        File.WriteAllText(main, String.Join(vbCrLf, ColumnAssocLines) & vbCrLf, New UTF8Encoding(False))
        Dim sourceBefore = File.ReadAllBytes(main)
        Dim p As String = Nothing
        Dim s = TcReader.Read(main, registry, p)
        If s Is Nothing Then
            Check("tc:columns-read", False, p)
            Return
        End If

        Dim v1 = s.ColumnViews.FirstOrDefault(Function(v) v.Number = 1)
        Dim v2 = s.ColumnViews.FirstOrDefault(Function(v) v.Number = 2)
        Dim v3 = s.ColumnViews.FirstOrDefault(Function(v) v.Number = 3)
        Check("tc:columns-views-read", s.ColumnViews.Count = 3 AndAlso v1 IsNot Nothing AndAlso v2 IsNot Nothing AndAlso v3 IsNot Nothing AndAlso
              v1.Taken AndAlso v2.Taken AndAlso Not v3.Taken AndAlso v1.Title = "Sizes and dates" AndAlso v3.Title = "Plugins only",
              "views " & s.ColumnViews.Count)
        If v1 Is Nothing OrElse v2 Is Nothing OrElse v3 Is Nothing Then Return
        Check("tc:columns-mapped",
              v1.Columns.Select(Function(c) c.FieldId).SequenceEqual({StandardColumnProvider.NameField, StandardColumnProvider.SizeField, StandardColumnProvider.ModifiedField, "filedo.created"}) AndAlso
              v2.Columns.Select(Function(c) c.FieldId).SequenceEqual({StandardColumnProvider.NameField, StandardColumnProvider.SizeField, "filedo.accessed"}),
              String.Join(",", v1.Columns.Select(Function(c) c.FieldId)) & " | " & String.Join(",", v2.Columns.Select(Function(c) c.FieldId)))
        Check("tc:columns-widths-headers", v1.Columns(1).WidthDips = 80 AndAlso v1.Columns(3).WidthDips = 120 AndAlso v1.Columns(1).Title = "Bytes" AndAlso
              v1.Columns(1).Align = ColumnAlign.Right AndAlso v2.Columns(2).WidthDips = 90 AndAlso v2.Columns(2).Title = "Opened" AndAlso
              Double.IsNaN(v1.Columns(0).WidthDips))
        Check("tc:columns-skipped-reasons", v2.Skipped.Count = 3 AndAlso v3.Skipped.Count = 1 AndAlso
              v2.Skipped.Select(Function(c) c.ReasonKey).SequenceEqual({"tc.column.plugin", "tc.column.noEquivalent", "tc.column.combined"}) AndAlso
              v3.Skipped(0).ReasonKey = "tc.column.plugin",
              String.Join(",", v2.Skipped.Select(Function(c) c.ReasonKey)))
        Check("tc:columns-keys", v1.Shortcut = "" AndAlso v1.RefusedChord = "Ctrl+1" AndAlso v1.RefusedKey = "tc.view.keyTaken" AndAlso
              v2.Shortcut = "Ctrl+Shift+F7" AndAlso v2.RefusedChord = "",
              "v1 '" & v1.Shortcut & "'/'" & v1.RefusedChord & "'; v2 '" & v2.Shortcut & "'")

        Dim kinds = s.Associations
        Check("tc:assoc-sorted", kinds.Count = 6 AndAlso
              kinds(0).Filter = "*.txt *.log" AndAlso kinds(0).Verdict = TcAssociationVerdict.Mapped AndAlso kinds(0).ActionId = "file.view" AndAlso
              kinds(1).Verdict = TcAssociationVerdict.OwnHandling AndAlso
              kinds(2).Verdict = TcAssociationVerdict.Skipped AndAlso kinds(2).ReasonKey = "tc.assoc.program" AndAlso
              kinds(3).Verdict = TcAssociationVerdict.Skipped AndAlso kinds(3).ReasonKey = "tc.assoc.noInternal" AndAlso
              kinds(4).Verdict = TcAssociationVerdict.Skipped AndAlso kinds(4).ReasonKey = "tc.assoc.noCommand" AndAlso
              kinds(5).Filter = "*.mp3" AndAlso kinds(5).ReasonKey = "tc.assoc.program",
              String.Join(",", kinds.Select(Function(k) k.Filter & ":" & k.Verdict)))
        Check("tc:tab-title-colours", s.TabTitleColourCount = 3 AndAlso s.Colors.ContainsKey("tab.active.surface") AndAlso
              s.Colors.ContainsKey("title.inactive.surface"), "roles " & s.TabTitleColourCount)

        Dim counts = TcTakeover.Counts(s)
        Check("tc:columns-counts", counts("columnViews").GetValue(Of Integer)() = 2 AndAlso counts("columnViewsNotTaken").GetValue(Of Integer)() = 1 AndAlso
              counts("columns").GetValue(Of Integer)() = 5 AndAlso counts("columnsNotTaken").GetValue(Of Integer)() = 4 AndAlso
              counts("associationsMapped").GetValue(Of Integer)() = 1 AndAlso counts("associationsOwn").GetValue(Of Integer)() = 1 AndAlso
              counts("associationsNotTaken").GetValue(Of Integer)() = 4 AndAlso counts("tabTitleColours").GetValue(Of Integer)() = 3,
              counts.ToJsonString())

        Dim previewOk = True
        Dim previewDetail = ""
        For Each lang In SharedPrefs.Languages
            Dim lines = TcTakeover.PreviewLines(s, lang)
            Dim t = Function(key As String) CommanderText.T(key, lang)
            Dim culture = Globalization.CultureInfo.CurrentCulture
            Dim expected As String() = {
                String.Format(culture, t("tc.takeover.views"), 2, 1, 5, 4),
                String.Format(culture, t("tc.takeover.notTakenColumn"), "[=id3.Artist]", "Media", t("tc.column.plugin")),
                String.Format(culture, t("tc.takeover.notTakenView"), "Plugins only", t("tc.view.noColumns")),
                String.Format(culture, t("tc.takeover.notTakenViewKey"), "Ctrl+1", "Sizes and dates", t("tc.view.keyTaken")),
                String.Format(culture, t("tc.takeover.assoc"), 1, 1, 4),
                String.Format(culture, t("tc.takeover.notTakenAssoc"), "*.psd", t("tc.assoc.program")),
                String.Format(culture, t("tc.takeover.tabTitle"), 3),
                t("tc.takeover.readouts")}
            For Each ex In expected
                If Not lines.Contains(ex) Then
                    previewOk = False
                    previewDetail = lang & ": missing " & ex
                    Exit For
                End If
            Next
            If expected.Any(Function(ex) ex.Length = 0 OrElse ex.StartsWith("tc.", StringComparison.Ordinal)) Then
                previewOk = False
                previewDetail = lang & ": an untranslated text"
            End If
            If Not previewOk Then Exit For
        Next
        Check("tc:columns-preview-localized", previewOk, previewDetail)

        Dim store As New SettingsStore(Path.Combine(scratch, "tc-columns-settings"), "SELFTEST")
        Dim seeded = ColumnViewStore.DefaultViews()
        seeded.First(Function(v) v.Id = "music-tags").Visible = True
        seeded.Add(New ColumnViewDef() With {.Id = "mine", .CustomName = "Mine", .Visible = True, .Shortcut = "Ctrl+Shift+F7",
                   .Columns = New List(Of ColumnSpec) From {New ColumnSpec(StandardColumnProvider.NameField, "col.name")}})
        Dim seededStore As New ColumnViewStore(seeded)
        seededStore.Save(store.SharedPart)
        store.SharedPart.Save()
        Dim beforeShared = File.ReadAllText(store.SharedPart.FilePath, Encoding.UTF8)

        Dim applied = TcTakeover.Apply(store, s)
        store.SharedPart.Reload()
        Dim after = ColumnViewStore.Load(store.SharedPart)
        Dim t1 = after.FindById("tc-view-1")
        Dim t2 = after.FindById("tc-view-2")
        Check("tc:columns-apply", applied Is Nothing AndAlso t1 IsNot Nothing AndAlso t2 IsNot Nothing AndAlso after.FindById("tc-view-3") Is Nothing AndAlso
              t1.Visible AndAlso Not t1.IsBuiltIn AndAlso t1.CustomName = "Sizes and dates" AndAlso t1.Columns.Count = 4 AndAlso t1.Shortcut = "" AndAlso
              after.FindById("music-tags").Visible AndAlso after.FindById("folder-sizes").Shortcut = "Ctrl+1" AndAlso after.FindById("mine") IsNot Nothing,
              If(applied, "views " & after.Views.Count))
        ' The user's own view keeps the key it already had; the imported view that asked for it goes without.
        Check("tc:columns-key-not-stolen", t2 IsNot Nothing AndAlso t2.Shortcut = "" AndAlso after.FindById("mine").Shortcut = "Ctrl+Shift+F7",
              If(t2 Is Nothing, "no view", "'" & t2.Shortcut & "'"))

        Dim again = TcTakeover.Apply(store, s)
        store.SharedPart.Reload()
        Dim repeated = ColumnViewStore.Load(store.SharedPart)
        Check("tc:columns-repeat", again Is Nothing AndAlso repeated.Views.Where(Function(v) v.Id.StartsWith(TcColumnView.IdPrefix, StringComparison.Ordinal)).Count() = 2 AndAlso
              repeated.Views.Count = after.Views.Count)

        Check("tc:columns-undo", TcTakeover.Undo(store))
        store.SharedPart.Reload()
        Dim afterShared = File.ReadAllText(store.SharedPart.FilePath, Encoding.UTF8)
        Dim undone = ColumnViewStore.Load(store.SharedPart)
        Check("tc:columns-undo-restored", SameJsonObject(beforeShared, afterShared) AndAlso undone.FindById("tc-view-1") Is Nothing AndAlso
              undone.FindById("mine") IsNot Nothing AndAlso undone.FindById("music-tags").Visible)
        Check("tc:columns-source-untouched", File.ReadAllBytes(main).SequenceEqual(sourceBefore))
    End Sub

    ' FILEDO-1537: sanitized last-read snapshot, repeatable change-only diff preview, full preview toggle,
    ' Undo restoring/removing the snapshot, read-only TC folder, and Open in Total Commander toggle/action.
    Private Sub RepeatableDiffAndSideBySide(scratch As String, registry As ActionRegistry)
        Dim tc = Path.Combine(scratch, "tc-diff-side-by-side")
        Directory.CreateDirectory(tc)
        Dim main = Path.Combine(tc, "wincmd.ini")
        Dim exePath = Path.Combine(tc, "TOTALCMD64.EXE")
        Dim exeBytes = Encoding.ASCII.GetBytes("MZ-SYNTHETIC-TC")
        File.WriteAllBytes(exePath, exeBytes)
        Dim lines As String() = {
            "[Configuration]", "DarkMode=0", "SingleClickStart=1", "SpaceMovesDown=0",
            "[DirMenu]", "menu1=Work", "cmd1=cd C:\Private\SecretHotlist",
            "[left]", "path=C:\Private\TabOne\",
            "[Shortcuts]", "C+1=cm_SrcCustomView1", "CS+F7=cm_SrcCustomView2",
            "[Colors]", "BackColor=16777215", "ForeColor=0", "ActiveTitle=255",
            "[Layout]", "CmdLine=1", "StatusBar=1",
            "[CustomFields]", "Titles=Sizes and dates|Media|Plugins only",
            "Contents1=[=tc.size.bytes]\n[=tc.writedate]\n[=tc.creationdate.yMD]",
            "Headers1=Bytes\nChanged\nMade", "Widths1=200,80,110,120",
            "Contents2=[=tc.size]\n[=id3.Artist]",
            "Headers2=Size\nArtist", "Widths2=200,70,120",
            "Contents3=[=id3.Title]",
            "[Associations]",
            "Filter1=*.txt *.log", "Filter1_open=***CM_LIST %1",
            "Filter2=*.psd", "Filter2_open=""C:\Tools\paint.exe"" ""%1"""}
        Dim initialText = String.Join(vbCrLf, lines) & vbCrLf
        File.WriteAllText(main, initialText, New UTF8Encoding(False))
        Dim fileCountBefore = Directory.GetFiles(tc, "*", SearchOption.AllDirectories).Length

        Dim store As New SettingsStore(Path.Combine(scratch, "store-tc-diff"), "SELFTEST-PC")
        store.SharedPart.SetString(SchemeLibrary.SchemeSetting, "far-manager")
        store.SharedPart.Save()
        store.PcPart.SetString(SettingsPageAdvanced.PointedTcSetting, tc)
        store.PcPart.Save()
        Dim beforeShared = File.ReadAllText(store.SharedPart.FilePath, Encoding.UTF8)

        Dim problem As String = Nothing
        Dim s1 = TcReader.Read(main, registry, problem)
        Dim apply1 = If(s1 Is Nothing, problem, TcTakeover.Apply(store, s1))
        store.SharedPart.Reload()
        Dim snapNode = store.SharedPart.GetNode(TcTakeover.SnapshotSetting)
        Dim rawSnap = If(snapNode Is Nothing, "", snapNode.ToJsonString())
        Dim forbidden = {"SecretHotlist", "TabOne", "Sizes and dates", "id3.Artist", "paint.exe", "Media", "Plugins only"}
        Dim sanitizedOk = apply1 Is Nothing AndAlso TcTakeover.HasSnapshot(store) AndAlso
                          Not forbidden.Any(Function(tok) rawSnap.Contains(tok, StringComparison.OrdinalIgnoreCase))
        Check("tc:diff-snapshot-sanitized", sanitizedOk, If(apply1, rawSnap.Substring(0, Math.Min(120, rawSnap.Length))))

        ' Second read with no changes -> diff says no changes; full preview still shows everything.
        Dim s2 As TcSettings = Nothing
        Dim diffNone = SettingsPageAdvanced.TcPreview(store, s2)
        Dim fullSame = SettingsPageAdvanced.TcPreview(store, s2, fullPreview:=True)
        Check("tc:diff-no-changes", s2 IsNot Nothing AndAlso diffNone.Count = 1 AndAlso
              diffNone(0) = CommanderText.T("tc.diff.none") AndAlso
              fullSame.SequenceEqual(TcTakeover.PreviewLines(s2)),
              String.Join(" | ", diffNone))

        ' Edit ONLY one column view (Contents1), leave everything else unchanged.
        Dim editedText = initialText.Replace(
            "Contents1=[=tc.size.bytes]\n[=tc.writedate]\n[=tc.creationdate.yMD]",
            "Contents1=[=tc.size.bytes]\n[=tc.writedate]\n[=tc.accessdate]",
            StringComparison.Ordinal)
        File.WriteAllText(main, editedText, New UTF8Encoding(False))
        Dim afterEditBytes = File.ReadAllBytes(main)

        Dim s3 As TcSettings = Nothing
        Dim diffOne = SettingsPageAdvanced.TcPreview(store, s3)
        Dim snap = TcTakeover.LoadSnapshot(store)
        Dim allLangOk = s3 IsNot Nothing AndAlso snap IsNot Nothing
        Dim langDetail = ""
        If allLangOk Then
            For Each lang In SharedPrefs.Languages
                Dim dLines = TcTakeover.DiffPreviewLines(s3, snap, lang)
                Dim expected = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.diff.viewChanged", lang), "Sizes and dates", 3, 0)
                If dLines.Count <> 1 OrElse dLines(0) <> expected Then
                    allLangOk = False
                    langDetail = lang & ": " & String.Join(" | ", dLines)
                    Exit For
                End If
            Next
        End If
        Dim defaultEnOk = diffOne.Count = 1 AndAlso
                          diffOne(0) = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.diff.viewChanged"), "Sizes and dates", 3, 0)
        Check("tc:diff-single-column-view-change", allLangOk AndAlso defaultEnOk, If(langDetail, String.Join(" | ", diffOne)))

        Dim fullAfterEdit = SettingsPageAdvanced.TcPreview(store, s3, fullPreview:=True)
        Check("tc:diff-full-preview-option", s3 IsNot Nothing AndAlso fullAfterEdit.Count > 1 AndAlso
              fullAfterEdit.SequenceEqual(TcTakeover.PreviewLines(s3)), "count=" & fullAfterEdit.Count)

        ' Repeat apply updates snapshot; Undo removes snapshot and restores exact prior shared JSON.
        Dim apply2 = TcTakeover.Apply(store, s3)
        store.SharedPart.Reload()
        Dim s4 As TcSettings = Nothing
        Dim diffAfterReapply = SettingsPageAdvanced.TcPreview(store, s4)
        Dim undone = TcTakeover.Undo(store)
        store.SharedPart.Reload()
        Dim afterShared = File.ReadAllText(store.SharedPart.FilePath, Encoding.UTF8)
        Check("tc:diff-repeat-and-undo", apply2 Is Nothing AndAlso
              diffAfterReapply.Count = 1 AndAlso diffAfterReapply(0) = CommanderText.T("tc.diff.none") AndAlso
              undone AndAlso Not TcTakeover.HasSnapshot(store) AndAlso
              SameJsonObject(beforeShared, afterShared),
              $"apply2={apply2}; after={String.Join(" | ", diffAfterReapply)}; undone={undone}")

        ' Open in Total Commander toggle and action.
        Dim savedOverride = TcFolder.FindExecutableOverride
        Dim targetFolder = Path.Combine(scratch, "tc-open-target")
        Directory.CreateDirectory(targetFolder)
        Dim host = New CommanderKitHost(store)
        Dim owner As New CommanderWindow(store)
        Try
            Dim context As New SettingsContext With {.Host = host, .Window = Function() owner}
            Dim act = owner.Actions.Find("app.openTotalCommander")
            Dim ctx = New ActionContext() With {.Folder = targetFolder, .Host = owner.LeftHost}
            Dim launched As New List(Of Diagnostics.ProcessStartInfo)()
            owner.OnOpenInTotalCommanderForTest = Sub(info) launched.Add(info)

            TcFolder.FindExecutableOverride = Function(p) Nothing
            Dim page = CommanderSettings.Entry("total-commander").Build(context)
            Dim rows = CommanderSettings.AllRows(page).ToList()
            Dim openRow = rows.OfType(Of Sza.UiKit.Model.BoolSetting)().FirstOrDefault(Function(r) r.Id = "tc-open-in-tc")
            Dim fullRow = rows.OfType(Of Sza.UiKit.Model.BoolSetting)().FirstOrDefault(Function(r) r.Id = "tc-full-preview")
            store.PcPart.SetFlag(SettingsPageAdvanced.OpenInTcSetting, True)
            store.PcPart.Save()
            Dim blockedMissing = openRow IsNot Nothing AndAlso fullRow IsNot Nothing AndAlso
                                 Not openRow.EnabledWhen.Invoke() AndAlso
                                 openRow.DisabledReason.Invoke() = CommanderText.T("adv.tc.exeNotFound") AndAlso
                                 Not owner.CanOpenInTotalCommander() AndAlso
                                 act IsNot Nothing AndAlso Not owner.RunAction(act, ctx) AndAlso
                                 launched.Count = 0
            store.PcPart.SetFlag(SettingsPageAdvanced.OpenInTcSetting, False)
            store.PcPart.Save()
            Check("tc:open-in-tc-not-found", blockedMissing,
                  $"openRow={openRow IsNot Nothing}; fullRow={fullRow IsNot Nothing}; launched={launched.Count}")

            TcFolder.FindExecutableOverride = Nothing
            Dim enabledWithExe = openRow IsNot Nothing AndAlso openRow.EnabledWhen.Invoke() AndAlso openRow.DisabledReason.Invoke() Is Nothing
            Dim blockedOff = Not owner.CanOpenInTotalCommander() AndAlso Not owner.RunAction(act, ctx) AndAlso launched.Count = 0
            If openRow IsNot Nothing Then openRow.Write.Invoke(True)
            Dim fitted = owner.Actions.Fitting(ctx).Any(Function(a) a.Id = "app.openTotalCommander")
            Dim ran = owner.CanOpenInTotalCommander() AndAlso owner.RunAction(act, ctx)
            Dim launchOk = launched.Count = 1 AndAlso
                           String.Equals(launched(0).FileName, exePath, StringComparison.OrdinalIgnoreCase) AndAlso
                           launched(0).Arguments = "/O /T /L=""" & targetFolder & """"
            Check("tc:open-in-tc-toggle-and-launch", enabledWithExe AndAlso blockedOff AndAlso fitted AndAlso ran AndAlso launchOk,
                  $"en={enabledWithExe}; off={blockedOff}; fit={fitted}; ran={ran}; launched={launched.Count}")
        Finally
            owner.OnOpenInTotalCommanderForTest = Nothing
            TcFolder.FindExecutableOverride = savedOverride
            owner.Close()
            host.Dispose()
        End Try

        Check("tc:diff-source-readonly", File.ReadAllBytes(main).SequenceEqual(afterEditBytes) AndAlso
              File.ReadAllBytes(exePath).SequenceEqual(exeBytes) AndAlso
              Directory.GetFiles(tc, "*", SearchOption.AllDirectories).Length = fileCountBefore)
    End Sub

    Private Sub ConfigScalars(scratch As String, registry As ActionRegistry)
        Dim dir = Path.Combine(scratch, "tc-config-scalars")
        Directory.CreateDirectory(dir)
        Dim redirPath = Path.Combine(dir, "config-redirected.ini")
        Dim redirBytes = Text.Encoding.UTF8.GetBytes("[Configuration]" & vbCrLf & "SingleClickStart=1" & vbCrLf & "SpaceMovesDown=0" & vbCrLf & "ShowHiddenSystem=1" & vbCrLf)
        File.WriteAllBytes(redirPath, redirBytes)
        Dim mainPath = Path.Combine(dir, "wincmd.ini")
        Dim mainBytes = Text.Encoding.UTF8.GetBytes("[Configuration]" & vbCrLf & "RedirectSection=%COMMANDER_PATH%\config-redirected.ini" & vbCrLf)
        File.WriteAllBytes(mainPath, mainBytes)

        Dim p As String = Nothing
        Dim s = TcReader.Read(mainPath, registry, p)
        Check("tc:config-redirected-read", s IsNot Nothing AndAlso s.OpenClicks = "single" AndAlso s.SpaceMovesDown.HasValue AndAlso Not s.SpaceMovesDown.Value, p)
        Check("tc:config-skip-hidden-system", s IsNot Nothing AndAlso s.SkippedConfig.Any(Function(x) x.Contains("ShowHiddenSystem", StringComparison.Ordinal)))
        Dim preview = If(s Is Nothing, New List(Of String)(), TcTakeover.PreviewLines(s, "en"))
        Check("tc:config-proposed-preview", preview.Contains("Setting: " & CommanderText.T("row.mouse.clicks", "en") & " - " & CommanderText.T("mouse.clicks.single", "en")) AndAlso
              preview.Contains("Setting: " & CommanderText.T("row.space.moves", "en") & " - " & CommanderText.T("tc.takeover.off", "en")),
              String.Join(" | ", preview))

        Dim store As New SettingsStore(Path.Combine(scratch, "store-config-scalars"), "SELFTEST-PC")
        store.SharedPart.SetString(PanelOptions.OpenClicksSetting, "double")
        store.SharedPart.SetFlag(PanelOptions.SpaceMovesSetting, True)
        store.SharedPart.Save()

        Dim applyErr = TcTakeover.Apply(store, s)
        Check("tc:config-apply", applyErr Is Nothing AndAlso
              store.SharedPart.GetString(PanelOptions.OpenClicksSetting) = "single" AndAlso
              Not store.SharedPart.GetFlag(PanelOptions.SpaceMovesSetting, True), applyErr)

        ' Repeat import is idempotent.
        Dim repeatErr = TcTakeover.Apply(store, s)
        Check("tc:config-repeat", repeatErr Is Nothing AndAlso
              store.SharedPart.GetString(PanelOptions.OpenClicksSetting) = "single" AndAlso
              Not store.SharedPart.GetFlag(PanelOptions.SpaceMovesSetting, True), repeatErr)

        ' Undo restores previous Commander settings.
        Check("tc:config-undo", TcTakeover.Undo(store) AndAlso
              store.SharedPart.GetString(PanelOptions.OpenClicksSetting) = "double" AndAlso
              store.SharedPart.GetFlag(PanelOptions.SpaceMovesSetting, False))

        ' Absent keys preserve current values.
        Dim absentPath = Path.Combine(dir, "absent.ini")
        File.WriteAllText(absentPath, "[Configuration]" & vbCrLf & "DarkMode=0" & vbCrLf)
        Dim sAbsent = TcReader.Read(absentPath, registry, p)
        Check("tc:config-absent-preserve", sAbsent IsNot Nothing AndAlso TcTakeover.Apply(store, sAbsent) Is Nothing AndAlso
              store.SharedPart.GetString(PanelOptions.OpenClicksSetting) = "double" AndAlso
              store.SharedPart.GetFlag(PanelOptions.SpaceMovesSetting, False))

        ' Malformed values are previewed and skipped, preserving current values.
        Dim malPath = Path.Combine(dir, "malformed.ini")
        File.WriteAllText(malPath, "[Configuration]" & vbCrLf & "SingleClickStart=2" & vbCrLf & "SpaceMovesDown=yes" & vbCrLf)
        Dim sMal = TcReader.Read(malPath, registry, p)
        Dim malPreview = If(sMal Is Nothing, New List(Of String)(), TcTakeover.PreviewLines(sMal))
        Check("tc:config-malformed-preview-skip", sMal IsNot Nothing AndAlso
              malPreview.Any(Function(x) x.Contains("SingleClickStart=2", StringComparison.Ordinal)) AndAlso
              malPreview.Any(Function(x) x.Contains("SpaceMovesDown=yes", StringComparison.Ordinal)) AndAlso
              TcTakeover.Apply(store, sMal) Is Nothing AndAlso
              store.SharedPart.GetString(PanelOptions.OpenClicksSetting) = "double" AndAlso
              store.SharedPart.GetFlag(PanelOptions.SpaceMovesSetting, False))

        ' Source files remain byte-for-byte unchanged.
        Check("tc:config-no-write", File.ReadAllBytes(mainPath).SequenceEqual(mainBytes) AndAlso
              File.ReadAllBytes(redirPath).SequenceEqual(redirBytes))
    End Sub

    Private Sub ConfigExtras(scratch As String, registry As ActionRegistry)
        Dim dir = Path.Combine(scratch, "tc-config-extras")
        Directory.CreateDirectory(dir)
        Dim mainPath = Path.Combine(dir, "wincmd.ini")
        Dim mainBytes = Text.Encoding.UTF8.GetBytes("[Configuration]" & vbCrLf & "DarkMode=0" & vbCrLf & "ShowCentury=0" & vbCrLf & "UseRightButton=1" & vbCrLf)
        File.WriteAllBytes(mainPath, mainBytes)

        Dim p As String = Nothing
        Dim s = TcReader.Read(mainPath, registry, p)
        Check("tc:config-extras-read", s IsNot Nothing AndAlso s.YearDigits = "2" AndAlso s.RightButtonSelects.HasValue AndAlso s.RightButtonSelects.Value, p)
        Dim preview = If(s Is Nothing, New List(Of String)(), TcTakeover.PreviewLines(s, "en"))
        Check("tc:config-extras-proposed-preview", preview.Contains("Setting: " & CommanderText.T("row.list.year", "en") & " - " & CommanderText.T("list.year.2", "en")) AndAlso
              preview.Contains("Setting: " & CommanderText.T("row.mouse.right", "en") & " - " & CommanderText.T("mouse.right.select", "en")),
              String.Join(" | ", preview))

        Dim store As New SettingsStore(Path.Combine(scratch, "store-config-extras"), "SELFTEST-PC")
        store.SharedPart.SetString(LookOptions.YearSetting, "4")
        store.SharedPart.SetFlag(CommanderWindow.RightButtonSetting, False)
        store.SharedPart.Save()

        Dim applyErr = TcTakeover.Apply(store, s)
        Check("tc:config-extras-apply", applyErr Is Nothing AndAlso
              store.SharedPart.GetString(LookOptions.YearSetting) = "2" AndAlso
              store.SharedPart.GetFlag(CommanderWindow.RightButtonSetting, True), applyErr)

        Dim repeatErr = TcTakeover.Apply(store, s)
        Check("tc:config-extras-repeat", repeatErr Is Nothing AndAlso
              store.SharedPart.GetString(LookOptions.YearSetting) = "2" AndAlso
              store.SharedPart.GetFlag(CommanderWindow.RightButtonSetting, True), repeatErr)

        Check("tc:config-extras-undo", TcTakeover.Undo(store) AndAlso
              store.SharedPart.GetString(LookOptions.YearSetting) = "4" AndAlso
              Not store.SharedPart.GetFlag(CommanderWindow.RightButtonSetting, True))

        Dim absentPath = Path.Combine(dir, "absent.ini")
        File.WriteAllText(absentPath, "[Configuration]" & vbCrLf & "DarkMode=0" & vbCrLf)
        Dim sAbsent = TcReader.Read(absentPath, registry, p)
        Check("tc:config-extras-absent-preserve", sAbsent IsNot Nothing AndAlso TcTakeover.Apply(store, sAbsent) Is Nothing AndAlso
              store.SharedPart.GetString(LookOptions.YearSetting) = "4" AndAlso
              Not store.SharedPart.GetFlag(CommanderWindow.RightButtonSetting, True))

        Dim malPath = Path.Combine(dir, "malformed.ini")
        File.WriteAllText(malPath, "[Configuration]" & vbCrLf & "ShowCentury=3" & vbCrLf & "UseRightButton=yes" & vbCrLf)
        Dim sMal = TcReader.Read(malPath, registry, p)
        Dim malPreview = If(sMal Is Nothing, New List(Of String)(), TcTakeover.PreviewLines(sMal))
        Check("tc:config-extras-malformed-preview-skip", sMal IsNot Nothing AndAlso
              malPreview.Any(Function(x) x.Contains("ShowCentury=3", StringComparison.Ordinal)) AndAlso
              malPreview.Any(Function(x) x.Contains("UseRightButton=yes", StringComparison.Ordinal)) AndAlso
              TcTakeover.Apply(store, sMal) Is Nothing AndAlso
              store.SharedPart.GetString(LookOptions.YearSetting) = "4" AndAlso
              Not store.SharedPart.GetFlag(CommanderWindow.RightButtonSetting, True))

        Check("tc:config-extras-no-write", File.ReadAllBytes(mainPath).SequenceEqual(mainBytes))
    End Sub

    Private Sub LayoutFlags(scratch As String, registry As ActionRegistry)
        Dim dir = Path.Combine(scratch, "tc-layout-flags")
        Directory.CreateDirectory(dir)
        Dim redirPath = Path.Combine(dir, "layout-redirected.ini")
        Dim redirBytes = Text.Encoding.UTF8.GetBytes("[Layout]" & vbCrLf & "CmdLine=0" & vbCrLf & "StatusBar=1" & vbCrLf & "KeyButtons=0" & vbCrLf & "DirectoryTabs=1" & vbCrLf & "TabHeader=0" & vbCrLf & "CurDir=1" & vbCrLf & "DriveBar1=1" & vbCrLf)
        File.WriteAllBytes(redirPath, redirBytes)
        Dim mainPath = Path.Combine(dir, "wincmd.ini")
        Dim mainBytes = Text.Encoding.UTF8.GetBytes("[Configuration]" & vbCrLf & "DarkMode=0" & vbCrLf & "[Layout]" & vbCrLf & "RedirectSection=%COMMANDER_PATH%\layout-redirected.ini" & vbCrLf)
        File.WriteAllBytes(mainPath, mainBytes)

        Dim p As String = Nothing
        Dim s = TcReader.Read(mainPath, registry, p)
        Check("tc:layout-redirected-read", s IsNot Nothing AndAlso
              s.ShowCommandLine.HasValue AndAlso Not s.ShowCommandLine.Value AndAlso
              s.ShowStatus.HasValue AndAlso s.ShowStatus.Value AndAlso
              s.ShowFKeys.HasValue AndAlso Not s.ShowFKeys.Value AndAlso
              s.ShowTabs.HasValue AndAlso s.ShowTabs.Value AndAlso
              s.ShowHeader.HasValue AndAlso Not s.ShowHeader.Value AndAlso
              s.ShowPath.HasValue AndAlso s.ShowPath.Value, p)
        Check("tc:layout-skip-drive-bar", s IsNot Nothing AndAlso s.SkippedConfig.Any(Function(x) x.Contains("Layout.DriveBar1", StringComparison.Ordinal)))
        Dim preview = If(s Is Nothing, New List(Of String)(), TcTakeover.PreviewLines(s, "en"))
        Check("tc:layout-proposed-preview", preview.Contains("Layout: " & CommanderText.T("row.layout.commandLine", "en") & " - " & CommanderText.T("tc.takeover.hide", "en")) AndAlso
              preview.Contains("Layout: " & CommanderText.T("row.layout.status", "en") & " - " & CommanderText.T("tc.takeover.show", "en")) AndAlso
              preview.Contains("Layout: " & CommanderText.T("row.layout.fkeys", "en") & " - " & CommanderText.T("tc.takeover.hide", "en")) AndAlso
              preview.Contains("Layout: " & CommanderText.T("row.layout.tabs", "en") & " - " & CommanderText.T("tc.takeover.show", "en")) AndAlso
              preview.Contains("Layout: " & CommanderText.T("row.layout.header", "en") & " - " & CommanderText.T("tc.takeover.hide", "en")) AndAlso
              preview.Contains("Layout: " & CommanderText.T("row.layout.path", "en") & " - " & CommanderText.T("tc.takeover.show", "en")),
              String.Join(" | ", preview))

        Dim store As New SettingsStore(Path.Combine(scratch, "store-layout-flags"), "SELFTEST-PC")
        store.SharedPart.SetFlag(LookOptions.CommandLineSetting, True)
        store.SharedPart.SetFlag(LookOptions.StatusSetting, False)
        store.SharedPart.SetFlag(LookOptions.FKeysSetting, True)
        store.SharedPart.SetFlag(LookOptions.TabsSetting, False)
        store.SharedPart.SetFlag(LookOptions.HeaderSetting, True)
        store.SharedPart.SetFlag(LookOptions.PathLineSetting, False)
        store.SharedPart.Save()

        Dim applyErr = TcTakeover.Apply(store, s)
        Check("tc:layout-apply", applyErr Is Nothing AndAlso
              Not store.SharedPart.GetFlag(LookOptions.CommandLineSetting, True) AndAlso
              store.SharedPart.GetFlag(LookOptions.StatusSetting, False) AndAlso
              Not store.SharedPart.GetFlag(LookOptions.FKeysSetting, True) AndAlso
              store.SharedPart.GetFlag(LookOptions.TabsSetting, False) AndAlso
              Not store.SharedPart.GetFlag(LookOptions.HeaderSetting, True) AndAlso
              store.SharedPart.GetFlag(LookOptions.PathLineSetting, False), applyErr)

        Dim repeatErr = TcTakeover.Apply(store, s)
        Check("tc:layout-repeat", repeatErr Is Nothing AndAlso
              Not store.SharedPart.GetFlag(LookOptions.CommandLineSetting, True) AndAlso
              store.SharedPart.GetFlag(LookOptions.PathLineSetting, False), repeatErr)

        Check("tc:layout-undo", TcTakeover.Undo(store) AndAlso
              store.SharedPart.GetFlag(LookOptions.CommandLineSetting, True) AndAlso
              Not store.SharedPart.GetFlag(LookOptions.StatusSetting, True) AndAlso
              store.SharedPart.GetFlag(LookOptions.FKeysSetting, True) AndAlso
              Not store.SharedPart.GetFlag(LookOptions.TabsSetting, True) AndAlso
              store.SharedPart.GetFlag(LookOptions.HeaderSetting, True) AndAlso
              Not store.SharedPart.GetFlag(LookOptions.PathLineSetting, True))

        Dim absentPath = Path.Combine(dir, "absent.ini")
        File.WriteAllText(absentPath, "[Configuration]" & vbCrLf & "DarkMode=0" & vbCrLf)
        Dim sAbsent = TcReader.Read(absentPath, registry, p)
        Check("tc:layout-absent-preserve", sAbsent IsNot Nothing AndAlso TcTakeover.Apply(store, sAbsent) Is Nothing AndAlso
              store.SharedPart.GetFlag(LookOptions.CommandLineSetting, True) AndAlso
              Not store.SharedPart.GetFlag(LookOptions.PathLineSetting, True))

        Dim malPath = Path.Combine(dir, "malformed.ini")
        File.WriteAllText(malPath, "[Configuration]" & vbCrLf & "DarkMode=0" & vbCrLf & "[Layout]" & vbCrLf & "CmdLine=2" & vbCrLf & "StatusBar=yes" & vbCrLf)
        Dim sMal = TcReader.Read(malPath, registry, p)
        Dim malPreview = If(sMal Is Nothing, New List(Of String)(), TcTakeover.PreviewLines(sMal))
        Check("tc:layout-malformed-preview-skip", sMal IsNot Nothing AndAlso
              malPreview.Any(Function(x) x.Contains("Layout.CmdLine=2", StringComparison.Ordinal)) AndAlso
              malPreview.Any(Function(x) x.Contains("Layout.StatusBar=yes", StringComparison.Ordinal)) AndAlso
              TcTakeover.Apply(store, sMal) Is Nothing AndAlso
              store.SharedPart.GetFlag(LookOptions.CommandLineSetting, True) AndAlso
              Not store.SharedPart.GetFlag(LookOptions.PathLineSetting, True))

        Check("tc:layout-no-write", File.ReadAllBytes(mainPath).SequenceEqual(mainBytes) AndAlso
              File.ReadAllBytes(redirPath).SequenceEqual(redirBytes))
    End Sub

    Private Sub CrossFamilyPreviewAndRepeatUndo(scratch As String, registry As ActionRegistry)
        Dim dir = Path.Combine(scratch, "tc-cross-family")
        Directory.CreateDirectory(dir)
        Dim p As String = Nothing

        ' 1. All 10 mapped settings + opaque keys across all 5 languages.
        Dim allPath = Path.Combine(dir, "all-10.ini")
        Dim allBytes = Encoding.UTF8.GetBytes(String.Join(vbCrLf,
            "[Configuration]", "DarkMode=0",
            "SingleClickStart=1", "SpaceMovesDown=0", "ShowCentury=0", "UseRightButton=1",
            "ShowHiddenSystem=1", "OpaqueSecret=top-secret-cfg-value",
            "[Layout]",
            "CmdLine=0", "StatusBar=1", "KeyButtons=0", "DirectoryTabs=1", "TabHeader=0", "CurDir=1",
            "OpaqueLayout=top-secret-layout-value") & vbCrLf)
        File.WriteAllBytes(allPath, allBytes)
        Dim sAll = TcReader.Read(allPath, registry, p)
        Dim counts = If(sAll Is Nothing, Nothing, TcTakeover.Counts(sAll))
        Dim countsOk = counts IsNot Nothing AndAlso
                       counts("settingsProposed").GetValue(Of Integer)() = 10 AndAlso
                       counts("settingsSkipped").GetValue(Of Integer)() = 2
        Dim langOk = sAll IsNot Nothing
        Dim langDetail = ""
        If sAll IsNot Nothing Then
            For Each lang In SharedPrefs.Languages
                Dim lines = TcTakeover.PreviewLines(sAll, lang)
                Dim settingFmt = CommanderText.T("tc.takeover.setting", lang)
                Dim layoutFmt = CommanderText.T("tc.takeover.layout", lang)
                Dim expected As String() = {
                    String.Format(Globalization.CultureInfo.CurrentCulture, settingFmt, CommanderText.T("row.mouse.clicks", lang), CommanderText.T("mouse.clicks.single", lang)),
                    String.Format(Globalization.CultureInfo.CurrentCulture, settingFmt, CommanderText.T("row.space.moves", lang), CommanderText.T("tc.takeover.off", lang)),
                    String.Format(Globalization.CultureInfo.CurrentCulture, settingFmt, CommanderText.T("row.list.year", lang), CommanderText.T("list.year.2", lang)),
                    String.Format(Globalization.CultureInfo.CurrentCulture, settingFmt, CommanderText.T("row.mouse.right", lang), CommanderText.T("mouse.right.select", lang)),
                    String.Format(Globalization.CultureInfo.CurrentCulture, layoutFmt, CommanderText.T("row.layout.commandLine", lang), CommanderText.T("tc.takeover.hide", lang)),
                    String.Format(Globalization.CultureInfo.CurrentCulture, layoutFmt, CommanderText.T("row.layout.status", lang), CommanderText.T("tc.takeover.show", lang)),
                    String.Format(Globalization.CultureInfo.CurrentCulture, layoutFmt, CommanderText.T("row.layout.fkeys", lang), CommanderText.T("tc.takeover.hide", lang)),
                    String.Format(Globalization.CultureInfo.CurrentCulture, layoutFmt, CommanderText.T("row.layout.tabs", lang), CommanderText.T("tc.takeover.show", lang)),
                    String.Format(Globalization.CultureInfo.CurrentCulture, layoutFmt, CommanderText.T("row.layout.header", lang), CommanderText.T("tc.takeover.hide", lang)),
                    String.Format(Globalization.CultureInfo.CurrentCulture, layoutFmt, CommanderText.T("row.layout.path", lang), CommanderText.T("tc.takeover.show", lang)),
                    CommanderText.T("tc.takeover.skipHiddenSystem", lang),
                    String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.takeover.skipLayout", lang), "OpaqueLayout")}
                For Each exLine In expected
                    If Not lines.Contains(exLine) Then
                        langOk = False
                        langDetail = lang & ": missing " & exLine
                        Exit For
                    End If
                Next
                If lines.Any(Function(l) l.Contains("top-secret-cfg-value", StringComparison.Ordinal) OrElse
                                         l.Contains("top-secret-layout-value", StringComparison.Ordinal) OrElse
                                         l.Contains("OpaqueSecret", StringComparison.Ordinal)) Then
                    langOk = False
                    langDetail = lang & ": leaked opaque value"
                End If
                If Not langOk Then Exit For
            Next
        End If
        Check("tc:preview-all-10-localized", countsOk AndAlso langOk, If(langDetail, p))

        ' 2. Last-line-wins for repeated keys in [Configuration] and [Layout].
        Dim dupPath = Path.Combine(dir, "last-line-wins.ini")
        File.WriteAllText(dupPath, String.Join(vbCrLf,
            "[Configuration]", "SingleClickStart=bad", "SingleClickStart=1",
            "[Layout]", "CmdLine=1", "CmdLine=bad") & vbCrLf, Encoding.UTF8)
        Dim sDup = TcReader.Read(dupPath, registry, p)
        Check("tc:config-layout-last-line-wins", sDup IsNot Nothing AndAlso
              sDup.OpenClicks = "single" AndAlso
              Not sDup.SkippedConfigItems.Any(Function(x) x.Key = "SingleClickStart") AndAlso
              Not sDup.ShowCommandLine.HasValue AndAlso
              sDup.SkippedConfigItems.Any(Function(x) x.Kind = TcSkipKind.Malformed01 AndAlso x.Key = "Layout.CmdLine" AndAlso x.RawValue = "bad"), p)

        ' 3. Changed-source repeat import across two window slots preserves the pre-first-import baseline.
        Dim s1Path = Path.Combine(dir, "first.ini")
        Dim s1Bytes = Encoding.UTF8.GetBytes(String.Join(vbCrLf,
            "[Configuration]", "DarkMode=1", "SingleClickStart=1", "SpaceMovesDown=0", "ShowCentury=0",
            "[Layout]", "CmdLine=0", "CurDir=1",
            "[left]", "path=C:\FirstTab\") & vbCrLf)
        File.WriteAllBytes(s1Path, s1Bytes)
        Dim s2Path = Path.Combine(dir, "second.ini")
        Dim s2Bytes = Encoding.UTF8.GetBytes(String.Join(vbCrLf,
            "[Configuration]", "DarkMode=0", "SingleClickStart=0", "ShowCentury=2",
            "[Layout]", "CmdLine=1", "CurDir=0",
            "[right]", "path=D:\SecondTab\") & vbCrLf)
        File.WriteAllBytes(s2Path, s2Bytes)
        Dim s1 = TcReader.Read(s1Path, registry, p)
        Dim s2 = TcReader.Read(s2Path, registry, p)

        Dim store As New SettingsStore(Path.Combine(scratch, "store-cross-repeat"), "SELFTEST-PC")
        Dim schemeFile = Path.Combine(SchemeLibrary.UserFolder(store), TcTakeover.SchemeId & ".json")
        Directory.CreateDirectory(Path.GetDirectoryName(schemeFile))
        Dim origScheme = New UTF8Encoding(True).GetBytes("{""name"":""Original"",""dark"":false}" & vbCrLf)
        File.WriteAllBytes(schemeFile, origScheme)
        store.SharedPart.SetString(PanelOptions.OpenClicksSetting, "double")
        store.SharedPart.SetString(LookOptions.YearSetting, "4")
        store.SharedPart.SetFlag(LookOptions.CommandLineSetting, True)
        store.SharedPart.Save()
        Dim slot0Orig As New WindowPanels()
        slot0Orig.Left.Tabs.Add(New PanelTab("C:\Slot0Orig"))
        slot0Orig.Write(store.PcPart, 0)
        store.PcPart.Save()

        Dim err1 = If(s1 Is Nothing, p, TcTakeover.Apply(store, s1, 0))
        Dim err2 = If(s2 Is Nothing, p, TcTakeover.Apply(store, s2, 1))
        store.SharedPart.Reload()
        store.PcPart.Reload()
        Dim postS2Ok = err1 Is Nothing AndAlso err2 Is Nothing AndAlso
                       store.SharedPart.GetString(PanelOptions.OpenClicksSetting) = "double" AndAlso
                       Not store.SharedPart.GetFlag(PanelOptions.SpaceMovesSetting, True) AndAlso
                       store.SharedPart.GetString(LookOptions.YearSetting) = "2" AndAlso
                       store.SharedPart.GetFlag(LookOptions.CommandLineSetting, False) AndAlso
                       Not store.SharedPart.GetFlag(LookOptions.PathLineSetting, True) AndAlso
                       store.PcPart.HasKey(WindowPanels.KeyFor(1))
        Dim undone = TcTakeover.Undo(store)
        store.SharedPart.Reload()
        store.PcPart.Reload()
        Dim restoredOk = undone AndAlso
                         store.SharedPart.GetString(PanelOptions.OpenClicksSetting) = "double" AndAlso
                         store.SharedPart.GetString(LookOptions.YearSetting) = "4" AndAlso
                         store.SharedPart.GetFlag(LookOptions.CommandLineSetting, False) AndAlso
                         Not store.SharedPart.HasKey(PanelOptions.SpaceMovesSetting) AndAlso
                         Not store.SharedPart.HasKey(LookOptions.PathLineSetting) AndAlso
                         File.Exists(schemeFile) AndAlso File.ReadAllBytes(schemeFile).SequenceEqual(origScheme) AndAlso
                         WindowPanels.Read(store.PcPart, 0, 10).Left.Tabs(0).Folder = "C:\Slot0Orig" AndAlso
                         Not store.PcPart.HasKey(WindowPanels.KeyFor(1)) AndAlso
                         Not TcTakeover.CanUndo(store) AndAlso
                         File.ReadAllBytes(allPath).SequenceEqual(allBytes) AndAlso
                         File.ReadAllBytes(s1Path).SequenceEqual(s1Bytes) AndAlso
                         File.ReadAllBytes(s2Path).SequenceEqual(s2Bytes)
        Check("tc:repeat-changed-multi-slot-undo", postS2Ok AndAlso restoredOk,
              $"postS2={postS2Ok}; restored={restoredOk}; err1={err1}; err2={err2}")

        ' 4. Repeat import when no scheme file existed originally deletes the file on single Undo.
        Dim freshStore As New SettingsStore(Path.Combine(scratch, "store-cross-no-scheme"), "SELFTEST-PC")
        Dim freshSchemeFile = Path.Combine(SchemeLibrary.UserFolder(freshStore), TcTakeover.SchemeId & ".json")
        Dim fErr1 = TcTakeover.Apply(freshStore, s1, 0)
        Dim fErr2 = TcTakeover.Apply(freshStore, s2, 0)
        Dim fCreated = File.Exists(freshSchemeFile)
        Dim fUndone = TcTakeover.Undo(freshStore)
        Check("tc:repeat-undo-absent-scheme", fErr1 Is Nothing AndAlso fErr2 Is Nothing AndAlso
              fCreated AndAlso fUndone AndAlso Not File.Exists(freshSchemeFile) AndAlso
              Not TcTakeover.CanUndo(freshStore),
              $"fErr1={fErr1}; fErr2={fErr2}; created={fCreated}; undone={fUndone}")
    End Sub

    Private Function SameJsonObject(leftJson As String, rightJson As String) As Boolean
        Dim leftObj = TryCast(System.Text.Json.Nodes.JsonNode.Parse(leftJson), System.Text.Json.Nodes.JsonObject)
        Dim rightObj = TryCast(System.Text.Json.Nodes.JsonNode.Parse(rightJson), System.Text.Json.Nodes.JsonObject)
        If leftObj Is Nothing OrElse rightObj Is Nothing Then Return False
        If leftObj.Count <> rightObj.Count Then Return False
        For Each pair In leftObj
            Dim other As System.Text.Json.Nodes.JsonNode = Nothing
            If Not rightObj.TryGetPropertyValue(pair.Key, other) Then Return False
            If Not System.Text.Json.Nodes.JsonNode.DeepEquals(pair.Value, other) Then Return False
        Next
        Return True
    End Function

    Private Sub MalformedAndMissingKeys(scratch As String, registry As ActionRegistry)
        Dim dir = Path.Combine(scratch, "tc-malformed-keys")
        Directory.CreateDirectory(dir)
        Dim sentinel = Path.Combine(dir, "must-not-run.txt")
        Dim mainPath = Path.Combine(dir, "wincmd.ini")
        Dim lines As String() = {
            "[Configuration]", "DarkMode=0",
            "[Shortcuts]",
            "=cm_Copy",
            "F7=",
            "C+OEM_UNKNOWN=cm_Copy",
            "F2=cm_RenameSingleFile",
            "C+E=em_sentinel"}
        File.WriteAllText(mainPath, String.Join(vbCrLf, lines), Encoding.UTF8)
        File.WriteAllText(Path.Combine(dir, "usercmd.ini"),
                          "[em_sentinel]" & vbCrLf & "cmd=cmd.exe" & vbCrLf & "param=/c echo ran > """ & sentinel & """" & vbCrLf,
                          Encoding.UTF8)
        Dim problem As String = Nothing
        Dim s = TcReader.Read(mainPath, registry, problem)
        Dim preview = If(s Is Nothing, New List(Of String)(), TcTakeover.PreviewLines(s))
        Dim store As New SettingsStore(Path.Combine(scratch, "tc-malformed-store"), "SELFTEST")
        Dim applied = If(s Is Nothing, problem, TcTakeover.Apply(store, s))
        Dim unknownRow = s?.Keys.FirstOrDefault(Function(k) k.TcKey = "C+OEM_UNKNOWN")
        Dim ok = s IsNot Nothing AndAlso applied Is Nothing AndAlso
                 unknownRow IsNot Nothing AndAlso unknownRow.Verdict = TcKeyVerdict.Held AndAlso
                 preview.Any(Function(l) l.Contains("C+OEM_UNKNOWN", StringComparison.Ordinal) AndAlso l.Contains("cannot name this key", StringComparison.Ordinal)) AndAlso
                 Not s.Keys.Any(Function(k) k.TcKey.Length = 0 OrElse k.TcCommand.Length = 0) AndAlso
                 Not File.Exists(sentinel)
        Check("tc:keys-malformed-and-missing", ok, If(problem, String.Join(" | ", preview.Where(Function(l) l.Contains("OEM_UNKNOWN")))))
    End Sub

    Private Sub BarFixtureAndUndoAudit(scratch As String,
                                       snapshotFiles As Func(Of String, Dictionary(Of String, Byte())),
                                       sameFiles As Func(Of String, Dictionary(Of String, Byte()), Boolean))
        Dim tc = Path.Combine(scratch, "tc-bars-audit-src")
        Directory.CreateDirectory(Path.Combine(tc, "User"))
        Directory.CreateDirectory(Path.Combine(tc, "Bars"))
        Dim sentinel = Path.Combine(tc, "must-not-run.txt")
        File.WriteAllText(Path.Combine(tc, "wincmd.ini"), String.Join(vbCrLf,
            "[Configuration]", "DarkMode=0",
            "[Buttonbar]", "Buttonbar=%COMMANDER_PATH%\Bars\top.bar",
            "[Shortcuts]", "RedirectSection=%COMMANDER_PATH%\User\Shortcuts.ini"), New UnicodeEncoding(False, True))
        File.WriteAllText(Path.Combine(tc, "User", "Shortcuts.ini"),
            "[Shortcuts]" & vbCrLf & "A+1=openbar %COMMANDER_PATH%\Bars\cat1.bar" & vbCrLf, Encoding.UTF8)
        File.WriteAllText(Path.Combine(tc, "Bars", "top.bar"), String.Join(vbCrLf,
            "[Buttonbar]", "Buttoncount=2",
            "cmd1=em_run", "menu1=Run sentinel",
            "cmd2=C:\NoSuchDir\MissingTool.exe", "menu2=MissingTool.exe"), Encoding.ASCII)
        File.WriteAllText(Path.Combine(tc, "Bars", "cat1.bar"), String.Join(vbCrLf,
            "[Buttonbar]", "Buttoncount=1",
            "cmd1=cm_Copy", "menu1=Copy"), Encoding.ASCII)
        File.WriteAllText(Path.Combine(tc, "usercmd.ini"), String.Join(vbCrLf,
            "[em_run]", "cmd=cmd.exe", "param=/c echo ran > """ & sentinel & """", "menu=Sentinel",
            "[em_empty]", "cmd="), Encoding.UTF8)
        Dim srcBefore = snapshotFiles(tc)

        Dim problem As String = Nothing
        Dim read = TcBarReader.Read(Path.Combine(tc, "wincmd.ini"), problem, exists:=Function(p) False)
        Dim preview = If(read Is Nothing, New List(Of String)(), read.PreviewLines())
        Dim partialOk = read IsNot Nothing AndAlso read.UserCommands.Any(Function(c) c.Id = "em_run") AndAlso
                        read.Dropped.Any(Function(d) d.Contains("em_empty", StringComparison.Ordinal)) AndAlso
                        read.Missing.Any(Function(m) m.EndsWith("MissingTool.exe", StringComparison.OrdinalIgnoreCase)) AndAlso
                        preview.Any(Function(l) l.Contains("MissingTool.exe", StringComparison.Ordinal)) AndAlso
                        Not File.Exists(sentinel)

        ' Fresh bar folder without user-commands.json: out-of-order undo restores exact files and absence.
        Dim freshDir = Path.Combine(scratch, "tc-bars-fresh")
        Dim freshLib As New BarLibrary(freshDir)
        freshLib.SaveBar(StarterBars.Create().First())
        Dim freshBefore = snapshotFiles(freshDir)
        Dim barsErr = If(read Is Nothing, problem, TcBarTakeIn.Apply(freshLib, read, takeBars:=Nothing, takeCommands:=False, undoFileName:=SettingsPageBars.BarsUndoFile))
        Dim noUserCmdAfterBarsOnly = Not File.Exists(Path.Combine(freshDir, BarLibrary.UserCommandsFileName))
        Dim cmdsErr = If(read Is Nothing, problem, TcBarTakeIn.Apply(freshLib, read, takeBars:=Array.Empty(Of String)(), takeCommands:=True, undoFileName:=SettingsPageUserCommands.UserCommandsUndoFile))
        Dim undoBarsFirst = TcBarTakeIn.Undo(freshLib, SettingsPageBars.BarsUndoFile)
        freshLib.Load()
        Dim cmdsSurvivedBarsUndo = freshLib.FindCommand("em_run") IsNot Nothing AndAlso
                                   freshLib.BarAt(BarPlace.Top) Is Nothing AndAlso
                                   freshLib.BarAt(BarPlace.Category, 1)?.FileName = "filedo"
        Dim undoCmdsSecond = TcBarTakeIn.Undo(freshLib, SettingsPageUserCommands.UserCommandsUndoFile)
        Dim exactRestored = sameFiles(freshDir, freshBefore)
        Check("tc:bars-fixture-roundtrip", partialOk AndAlso barsErr Is Nothing AndAlso cmdsErr Is Nothing AndAlso
              noUserCmdAfterBarsOnly AndAlso Not File.Exists(sentinel),
              $"partial={partialOk}; barsErr={barsErr}; cmdsErr={cmdsErr}; noCmd={noUserCmdAfterBarsOnly}")
        Check("tc:bars-out-of-order-undo", undoBarsFirst AndAlso cmdsSurvivedBarsUndo AndAlso undoCmdsSecond AndAlso exactRestored,
              $"barsUndo={undoBarsFirst}; survived={cmdsSurvivedBarsUndo}; cmdsUndo={undoCmdsSecond}; exact={exactRestored}")

        ' Refused import (password parameter) preserves an existing valid undo file and bar state.
        Dim guardedDir = Path.Combine(scratch, "tc-bars-guarded")
        Dim guardedLib As New BarLibrary(guardedDir)
        guardedLib.SaveBar(StarterBars.Create().First())
        Dim goodErr = TcBarTakeIn.Apply(guardedLib, read, takeBars:=Nothing, takeCommands:=False, undoFileName:=SettingsPageBars.BarsUndoFile)
        Dim undoPath = Path.Combine(guardedDir, SettingsPageBars.BarsUndoFile)
        Dim savedUndoBytes = If(File.Exists(undoPath), File.ReadAllBytes(undoPath), Array.Empty(Of Byte)())
        Dim secretSet As New TcBarSet()
        secretSet.UserCommands.Add(New UserCommand() With {.Id = "em_secret", .Name = "Secret", .Program = "tool.exe", .Parameters = "--password=plain"})
        Dim refusedErr = TcBarTakeIn.Apply(guardedLib, secretSet, takeBars:=Array.Empty(Of String)(), takeCommands:=True, undoFileName:=SettingsPageBars.BarsUndoFile)
        Dim undoKept = File.Exists(undoPath) AndAlso File.ReadAllBytes(undoPath).SequenceEqual(savedUndoBytes)
        Dim guardedRestored = TcBarTakeIn.Undo(guardedLib, SettingsPageBars.BarsUndoFile)
        Check("tc:bars-refused-keeps-undo", goodErr Is Nothing AndAlso refusedErr IsNot Nothing AndAlso undoKept AndAlso guardedRestored,
              $"good={goodErr}; refused={refusedErr}; undoKept={undoKept}; restored={guardedRestored}")

        Check("tc:bars-source-untouched", sameFiles(tc, srcBefore) AndAlso Not File.Exists(sentinel))
    End Sub

    Private Sub UndoUiActionsAudit(scratch As String)
        Dim store As New SettingsStore(Path.Combine(scratch, "tc-undo-ui"), "SELFTEST-PC")
        Dim host = New CommanderKitHost(store)
        Dim owner As New CommanderWindow(store)
        Try
            Dim context As New SettingsContext With {.Host = host, .Window = Function() owner}
            Dim advRows = CommanderSettings.AllRows(CommanderSettings.Entry("total-commander").Build(context)).OfType(Of Sza.UiKit.Model.ActionSetting)().ToList()
            Dim barsRows = CommanderSettings.AllRows(CommanderSettings.Entry("bars").Build(context)).OfType(Of Sza.UiKit.Model.ActionSetting)().ToList()
            Dim ucmdRows = CommanderSettings.AllRows(CommanderSettings.Entry("user-commands").Build(context)).OfType(Of Sza.UiKit.Model.ActionSetting)().ToList()
            Dim advCoreUndo = advRows.SelectMany(Function(r) r.Commands).FirstOrDefault(Function(c) c.Id = "tc-undo")
            Dim advBarsUndo = advRows.SelectMany(Function(r) r.Commands).FirstOrDefault(Function(c) c.Id = "tc-bars-undo")
            Dim barsUndo = barsRows.SelectMany(Function(r) r.Commands).FirstOrDefault(Function(c) c.Id = "bars-tc-undo")
            Dim ucmdUndo = ucmdRows.SelectMany(Function(r) r.Commands).FirstOrDefault(Function(c) c.Id = "ucmd-tc-undo")
            Dim advHintEn = CommanderText.T("row.adv.tcUndo.hint", "en")
            Dim advHint = advRows.FirstOrDefault(Function(r) r.Id = "tc-undo")?.Description
            Dim distinctCaptions = advCoreUndo IsNot Nothing AndAlso advBarsUndo IsNot Nothing AndAlso
                                   barsUndo IsNot Nothing AndAlso ucmdUndo IsNot Nothing AndAlso
                                   Not String.Equals(barsUndo.Caption, ucmdUndo.Caption, StringComparison.Ordinal) AndAlso
                                   Not String.Equals(advCoreUndo.Caption, advBarsUndo.Caption, StringComparison.Ordinal) AndAlso
                                   Not String.IsNullOrWhiteSpace(advHint) AndAlso
                                   advHintEn.Contains("bars", StringComparison.OrdinalIgnoreCase)
            Check("tc:undo-ui-actions", distinctCaptions,
                  $"adv={advCoreUndo?.Caption}/{advBarsUndo?.Caption}; bars={barsUndo?.Caption}; ucmd={ucmdUndo?.Caption}")
        Finally
            owner.Close()
            host.Dispose()
        End Try
    End Sub

    Private Sub LocalizedSchemeRefusals(scratch As String, registry As ActionRegistry)
        Dim savedLang = SharedPrefs.LanguageOverride
        Dim userDir = Path.Combine(scratch, "tc-scheme-i18n")
        Directory.CreateDirectory(userDir)
        Dim binary = Path.Combine(userDir, "binary.ini")
        File.WriteAllBytes(binary, {0, 1, 2, 3, 200, 7})
        Dim noColors = Path.Combine(userDir, "no-colors.ini")
        File.WriteAllText(noColors, "[Configuration]" & vbCrLf & "DarkMode=0")
        Dim missingFile = Path.Combine(userDir, "does-not-exist.ini")
        Dim condIni = Path.Combine(userDir, "cond-i18n.ini")
        File.WriteAllText(condIni, String.Join(vbCrLf, ConditionLines), Encoding.ASCII)
        Try
            Dim allOk = True
            Dim failures As New List(Of String)()
            For Each lang In {"ru", "uk", "de", "fr"}
                SharedPrefs.LanguageOverride = lang
                Dim p As String = Nothing
                If SchemeEditor.ReadTcFile(binary, userDir, "TC", p) IsNot Nothing OrElse p <> CommanderText.T("tc.ini.notSettings", lang) Then
                    allOk = False
                    failures.Add(lang & ":ini-notSettings=" & p)
                End If
                If SchemeEditor.ReadTcFile(missingFile, userDir, "TC", p) IsNot Nothing OrElse
                   p <> String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.ini.unreadable", lang), NameOf(FileNotFoundException)) Then
                    allOk = False
                    failures.Add(lang & ":ini-unreadable=" & p)
                End If
                If SchemeEditor.ReadTcFile(noColors, userDir, "TC", p) IsNot Nothing OrElse p <> CommanderText.T("tc.scheme.noColorsSection", lang) Then
                    allOk = False
                    failures.Add(lang & ":noColors=" & p)
                End If
                If PanelScheme.Parse("{", "x", "user", p) IsNot Nothing OrElse p <> String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.invalidJson", lang), 1) Then
                    allOk = False
                    failures.Add(lang & ":invalidJson=" & p)
                End If
                Dim ruleReason = TcColorRules.Problem("*.*", "0|0|01.01.2020|31.12.2020|||||||0000|")
                If ruleReason <> CommanderText.T("tc.colorRule.dateRange", lang) Then
                    allOk = False
                    failures.Add(lang & ":dateRange=" & ruleReason)
                End If
                Dim cond = TcReader.Read(condIni, registry, p)
                Dim preview = If(cond Is Nothing, New List(Of String)(), TcTakeover.PreviewLines(cond, lang))
                Dim expectedAttr = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.takeover.notTakenRule", lang), "Hidden", CommanderText.T("tc.colorRule.attribute", lang))
                If Not preview.Contains(expectedAttr) Then
                    allOk = False
                    failures.Add(lang & ":preview-attr")
                End If
            Next
            Check("tc:scheme-refusals-localized", allOk, String.Join("; ", failures))
        Finally
            SharedPrefs.LanguageOverride = savedLang
        End Try
    End Sub
End Module
