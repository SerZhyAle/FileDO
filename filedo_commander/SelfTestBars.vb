Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes

' The bars' part of filedo_commander.exe --selftest (FILEDO-0429): every button kind through its file,
' the refusals, the keys, no stored password, the starter bars, export and import. Scratch folder only.
Friend Module SelfTestBars

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "bars-test")
        CheckRoundTrip(Path.Combine(root, "roundtrip"))
        CheckRefusals(Path.Combine(root, "refusals"))
        CheckStarters(Path.Combine(root, "starters"))
        CheckGlyphs(Path.Combine(root, "glyphs"))
        CheckExportImport(Path.Combine(root, "export"))
        CheckOnScreen(Path.Combine(root, "screen"))
        SelfTestBarEdit.Run(Path.Combine(root, "edit"))
        SelfTestChains.Run(Path.Combine(root, "chains"))
    End Sub

    Private Function EveryKindBar() As CommandBar
        Dim bar As New CommandBar() With {.FileName = "all-kinds", .Place = BarPlace.Top, .Caption = "Все кнопки ü"}
        For Each kind In [Enum].GetValues(GetType(ButtonKind)).Cast(Of ButtonKind)()
            bar.Items.Add(BarItem.Button(kind, "target " & kind.ToString(), caption:="Кнопка " & kind.ToString(),
                                         parameters:="""D:\a b\c.txt"" P:\x pe:MY_VAR"))
        Next
        Dim full = bar.Items(0)
        full.Icon = "icon.svg"
        full.Key = "Ctrl+Shift+B"
        full.Run.WorkingFolder = "D:\work"
        full.Run.RunMode = ButtonRunMode.Queue
        full.Run.Queue = "nas"
        full.Run.RunAsAdmin = True
        full.ShiftClick = New ButtonRun() With {.Kind = ButtonKind.Program, .Target = "notepad.exe", .RunMode = ButtonRunMode.Background}
        full.CtrlClick = New ButtonRun() With {.Kind = ButtonKind.Folder, .Target = "D:\"}
        bar.Items.Add(BarItem.Separator())
        Dim subBar As New BarItem() With {.Type = BarItemType.SubBar, .Caption = "sub", .Key = "Alt+Shift+M"}
        Dim inner As New BarItem() With {.Type = BarItemType.SubBar, .Caption = "inner"}
        inner.Items.Add(BarItem.Button(ButtonKind.Action, "nav.back"))
        subBar.Items.Add(inner)
        bar.Items.Add(subBar)
        Return bar
    End Function

    Private Sub CheckRoundTrip(folder As String)
        Dim library As New BarLibrary(folder)
        Dim saved = library.SaveBar(EveryKindBar())
        library.UserCommands.Add(New UserCommand() With {.Id = "bak", .Name = "Копия .bak", .Program = "filedo.exe",
                                 .Parameters = "copy %P%N %P%N.bak", .WorkingFolder = "%P", .RunMode = ButtonRunMode.Background, .RunAsAdmin = True})
        Dim savedCommands = library.SaveUserCommands()
        Check("bars:saved", saved Is Nothing AndAlso savedCommands Is Nothing, If(saved, savedCommands)?.ToString())

        Dim file = Path.Combine(library.BarsFolder, "all-kinds.json")
        Dim before = IO.File.ReadAllText(file, Encoding.UTF8)
        Dim commandsFile = Path.Combine(folder, BarLibrary.UserCommandsFileName)
        Dim commandsBefore = IO.File.ReadAllText(commandsFile, Encoding.UTF8)
        Dim again As New BarLibrary(folder)
        again.Load()
        Check("bars:loaded-clean", again.Problems.Count = 0 AndAlso again.Bars.Count = 1 AndAlso again.UserCommands.Count = 1,
              String.Join("; ", again.Problems))
        If again.Bars.Count <> 1 Then Return
        again.SaveBar(again.Bars(0))
        again.SaveUserCommands()
        Check("bars:every-kind-roundtrip-unchanged", IO.File.ReadAllText(file, Encoding.UTF8) = before AndAlso
                                                     IO.File.ReadAllText(commandsFile, Encoding.UTF8) = commandsBefore)
        Dim bar = again.Bars(0)
        Dim kinds = bar.Items.Where(Function(i) i.Type = BarItemType.Button).Select(Function(i) i.Run.Kind).ToList()
        Dim first = bar.Items(0)
        Check("bars:every-field-read", kinds.SequenceEqual([Enum].GetValues(GetType(ButtonKind)).Cast(Of ButtonKind)()) AndAlso
                                       first.Icon = "icon.svg" AndAlso first.Run.Queue = "nas" AndAlso first.Run.RunAsAdmin AndAlso
                                       first.Run.RunMode = ButtonRunMode.Queue AndAlso first.ShiftClick.RunMode = ButtonRunMode.Background AndAlso
                                       first.CtrlClick.Kind = ButtonKind.Folder AndAlso
                                       bar.Items.Last().Items(0).Items(0).Run.Target = "nav.back")
        Check("bars:readable-text", before.Contains("Все кнопки ü") AndAlso before.Contains("""schemaVersion"": 1"))
    End Sub

    Private Sub CheckRefusals(folder As String)
        Dim library As New BarLibrary(folder)
        library.SaveBar(EveryKindBar())
        Dim bars = library.BarsFolder
        Dim write = Sub(name As String, content As String) IO.File.WriteAllText(Path.Combine(bars, name), content, Encoding.UTF8)
        write("newer.json", "{""schemaVersion"": 99, ""type"": ""bar"", ""place"": ""center"", ""items"": []}")
        write("broken.json", "{ not json")
        write("wrong.json", "{""schemaVersion"": 1, ""type"": ""bar"", ""place"": ""category"", ""slot"": 9, ""items"": []}")
        write("secret.json", "{""schemaVersion"": 1, ""type"": ""bar"", ""place"": ""center"", ""items"": [{""type"": ""button"", ""run"": " &
              "{""kind"": ""fileDo"", ""target"": ""secure"", ""parameters"": ""p:hunter2""}}]}")
        write("twin.json", "{""schemaVersion"": 1, ""type"": ""bar"", ""place"": ""top"", ""items"": []}")
        write("hand.json", "// by hand" & vbLf & "{""schemaVersion"": 1, ""type"": ""bar"", ""place"": ""category"", ""slot"": 4, " &
              """items"": [{""type"": ""button"", ""key"": ""Ctrl+IntlBackslash"", ""run"": {""kind"": ""folder"", ""target"": ""D:\\""}},],}")
        IO.File.WriteAllText(Path.Combine(folder, BarLibrary.UserCommandsFileName), "[", Encoding.UTF8)
        library.Load()

        Dim refused = library.Problems.ToDictionary(Function(p) p.FileName, Function(p) p.ReasonKey)
        Dim expected = New Dictionary(Of String, String) From {
            {"newer.json", BarProblem.Version}, {"broken.json", BarProblem.Broken}, {"wrong.json", BarProblem.Broken},
            {"secret.json", BarProblem.Secret}, {"twin.json", BarProblem.Place}, {BarLibrary.UserCommandsFileName, BarProblem.Broken}}
        Check("bars:refused-by-name", refused.Count = expected.Count AndAlso
                                      expected.All(Function(e) refused.ContainsKey(e.Key) AndAlso refused(e.Key) = e.Value),
              String.Join("; ", library.Problems.Select(Function(p) p.FileName & "=" & p.ReasonKey)))
        Check("bars:others-still-load", library.Bars.Count = 2 AndAlso library.BarAt(BarPlace.Category, 4) IsNot Nothing AndAlso
                                        library.BarAt(BarPlace.Top) IsNot Nothing)
        Check("bars:refusal-names-the-file", SharedPrefs.Languages.All(Function(l) library.Problems.All(
              Function(p) p.Message(l).Contains(p.FileName) AndAlso p.Message(l) <> p.ReasonKey)))

        Dim over = library.SaveBar(New CommandBar() With {.FileName = "broken", .Place = BarPlace.Category, .Slot = 5})
        library.SaveUserCommands()
        Check("bars:refused-file-kept", over IsNot Nothing AndAlso
                                        IO.File.ReadAllText(Path.Combine(bars, "broken.json"), Encoding.UTF8) = "{ not json" AndAlso
                                        IO.File.ReadAllText(Path.Combine(folder, BarLibrary.UserCommandsFileName), Encoding.UTF8) = "[")

        Dim hand = library.BarAt(BarPlace.Category, 4)
        Dim inert = hand IsNot Nothing AndAlso hand.Items.Count = 1 AndAlso hand.Items(0).Chord Is Nothing
        If inert Then
            inert = library.SaveBar(hand) Is Nothing AndAlso
                    IO.File.ReadAllText(Path.Combine(bars, "hand.json"), Encoding.UTF8).Contains("Ctrl+IntlBackslash")
        End If
        Check("bars:unknown-key-inert", inert)
        Dim loose As New BarItem() With {.Key = " shift + ctrl + b "}
        Check("bars:key-read-canonical", loose.Chord IsNot Nothing AndAlso loose.Chord.Text = "Ctrl+Shift+B" AndAlso
                                         New BarItem() With {.Key = "Alt+F4"}.Chord Is Nothing)

        Dim secretBar As New CommandBar() With {.FileName = "pw", .Place = BarPlace.Category, .Slot = 5}
        secretBar.Items.Add(BarItem.Button(ButtonKind.FileDo, "secure", parameters:="""p:hunter2"""))
        Dim result = library.SaveBar(secretBar)
        Check("bars:password-never-written", result IsNot Nothing AndAlso result.ReasonKey = BarProblem.Secret AndAlso
                                             Not IO.File.Exists(Path.Combine(bars, "pw.json")))
        Check("bars:password-shapes", BarSecrets.HasPassword("x --password=abc") AndAlso BarSecrets.HasPassword("a -pabc", "C:\7z\7z.exe") AndAlso
                                      Not BarSecrets.HasPassword("P:\dir p:\a.fd-sec pe:VAR pf:D:\pw.txt -p 22 --password-file=x", "ssh.exe"))
        Check("bars:no-path-in-a-name", Not BarLibrary.IsFileName("..\x") AndAlso Not BarLibrary.IsFileName("a.b") AndAlso
                                        BarLibrary.IsFileName("my-programs"))
    End Sub

    Private Sub CheckStarters(folder As String)
        Dim library As New BarLibrary(folder)
        Check("bars:starters-seeded", library.SeedStarters())
        library.Load()
        Dim registry = ActionRegistry.Create()
        Dim targets = Flatten(library.Bars.SelectMany(Function(b) b.Items)).Where(Function(i) i.Type = BarItemType.Button).ToList()
        Dim unknown = targets.Where(Function(i) i.Run.Kind = ButtonKind.Action AndAlso registry.Find(i.Run.Target) Is Nothing).
            Select(Function(i) i.Run.Target).ToList()
        Check("bars:starters-load", library.Problems.Count = 0 AndAlso library.Bars.Count = 4 AndAlso
                                    library.BarAt(BarPlace.Category, 1)?.FileName = "filedo" AndAlso
                                    library.BarAt(BarPlace.Category, 2)?.FileName = "my-programs" AndAlso
                                    library.BarAt(BarPlace.Category, 3) IsNot Nothing AndAlso
                                    library.BarAt(BarPlace.Center) IsNot Nothing, String.Join("; ", library.Problems))
        Check("bars:starter-actions-exist", unknown.Count = 0, String.Join(", ", unknown))
        ' A held action has no name yet, and shows nowhere.
        Dim named = targets.Where(Function(i) i.Run.Kind <> ButtonKind.Action OrElse Not registry.Find(i.Run.Target).IsHeld).ToList()
        Check("bars:starter-names", SharedPrefs.Languages.All(Function(l) named.All(
              Function(i) i.DisplayName(l).Length > 0 AndAlso Not i.DisplayName(l).StartsWith("bars.", StringComparison.Ordinal) AndAlso
                          Not i.DisplayName(l).StartsWith("act.", StringComparison.Ordinal))))

        Dim mine = library.BarAt(BarPlace.Category, 2)
        If mine IsNot Nothing Then
            Dim none = CommandBar.Visible(mine.Items, Function(id) False)
            Dim one = CommandBar.Visible(mine.Items, Function(id) id = "prog.cyrflip.open")
            Check("bars:only-installed-programs-show", none.Count = 0 AndAlso one.Count = 1)
        End If
        Dim center = library.BarAt(BarPlace.Center)
        If center IsNot Nothing Then
            Dim shown = CommandBar.Visible(center.Items, Function(id) id = "nav.back" OrElse id = "find.files")
            Check("bars:no-stray-separators", shown.Count = 3 AndAlso shown(1).Type = BarItemType.Separator,
                  shown.Count.ToString())
        End If

        IO.File.Delete(Path.Combine(library.BarsFolder, "user.json"))
        Check("bars:deleted-bar-stays-deleted", Not library.SeedStarters() AndAlso
                                                Not IO.File.Exists(Path.Combine(library.BarsFolder, "user.json")))
    End Sub

    ' FILEDO-0576: every button of the starter bars has a catalog glyph (no two on one bar alike), and every
    ' glyph the table or a starter file names is in the vendored catalog. A button is judged by the picture it
    ' draws (MakeBarButton): the id written in the file first, then the table.
    Private Sub CheckGlyphs(folder As String)
        Dim store As New SettingsStore(folder, "SELFTEST-PC")
        Dim library As New BarLibrary(Path.Combine(folder, "bars"))
        library.SeedStarters()
        library.Load()
        Dim bare As New List(Of String)()
        Dim twins As New List(Of String)()
        Dim drawn As Func(Of BarItem, String) =
            Function(i) If(BarGlyphs.OwnGlyphId(i).Length > 0, BarGlyphs.OwnGlyphId(i), BarGlyphs.BuiltInGlyphId(i))
        Dim written As New List(Of String)()
        For Each bar In library.Bars
            Dim shown = bar.Items.Where(Function(i) i.Type <> BarItemType.Separator).ToList()
            For Each item In shown
                If drawn(item) Is Nothing Then bare.Add(bar.FileName & ":" & item.DisplayName("en"))
                If BarGlyphs.OwnGlyphId(item).Length > 0 Then written.Add(BarGlyphs.OwnGlyphId(item))
            Next
            For Each dup In shown.GroupBy(drawn).Where(Function(g) g.Key IsNot Nothing AndAlso g.Count() > 1)
                twins.Add(bar.FileName & ":" & dup.Key)
            Next
        Next
        Check("bars:glyph-every-starter-button", library.Bars.Count = 4 AndAlso bare.Count = 0, String.Join("; ", bare))
        Check("bars:glyph-distinct-on-a-bar", twins.Count = 0, String.Join("; ", twins))
        Dim unknown = BarGlyphs.MappedIds().Concat(written).Where(Function(id) BarGlyphs.Find(store, id) Is Nothing).ToList()
        Check("bars:glyph-vendored", unknown.Count = 0, String.Join(", ", unknown))
        Dim own As New BarItem() With {.Type = BarItemType.Button, .Icon = "action.copy", .Run = New ButtonRun() With {.Kind = ButtonKind.Program, .Target = "x.exe"}}
        Dim fileIcon As New BarItem() With {.Type = BarItemType.Button, .Icon = "C:\icons\x.png", .Run = New ButtonRun() With {.Kind = ButtonKind.Program, .Target = "x.exe"}}
        Check("bars:glyph-owner-choice", BarGlyphs.OwnGlyphId(own) = "action.copy" AndAlso BarGlyphs.OwnGlyphId(fileIcon) = "" AndAlso
                                         BarGlyphs.BuiltInGlyphId(BarItem.Button(ButtonKind.Program, "x.exe", caption:="X")) Is Nothing)
    End Sub

    Private Function Flatten(items As IEnumerable(Of BarItem)) As IEnumerable(Of BarItem)
        Return items.SelectMany(Function(i) {i}.Concat(Flatten(i.Items)))
    End Function

    Private Sub CheckExportImport(folder As String)
        Dim source As New BarLibrary(Path.Combine(folder, "from"))
        source.SeedStarters()
        source.UserCommands.Add(New UserCommand() With {.Id = "n", .Program = "notepad.exe"})
        source.SaveUserCommands()
        source.Load()
        Dim part = source.ExportPart()

        Dim target As New BarLibrary(Path.Combine(folder, "to"))
        target.SaveBar(New CommandBar() With {.FileName = "own", .Place = BarPlace.Category, .Slot = 1})
        target.SaveBar(New CommandBar() With {.FileName = "extra", .Place = BarPlace.Category, .Slot = 5})
        target.UserCommands.Add(New UserCommand() With {.Id = "kept", .Program = "calc.exe"})
        target.SaveUserCommands()

        Dim merged = target.ImportPart(part, replace:=False)
        Check("bars:import-merge", merged Is Nothing AndAlso target.Problems.Count = 0 AndAlso target.Bars.Count = 5 AndAlso
                                   target.BarAt(BarPlace.Category, 1)?.FileName = "filedo" AndAlso target.UserCommands.Count = 2,
              merged?.ToString())
        Dim replaced = target.ImportPart(part, replace:=True)
        Check("bars:import-replace", replaced Is Nothing AndAlso target.ExportPart().ToJsonString() = part.ToJsonString(),
              replaced?.ToString())

        Dim evil = DirectCast(part.DeepClone(), JsonObject)
        evil("bars").AsArray()(0)("file") = "..\evil"
        Dim refused = target.ImportPart(evil, replace:=True)
        Check("bars:import-refused-changes-nothing", refused IsNot Nothing AndAlso
                                                     target.ExportPart().ToJsonString() = part.ToJsonString())

        ' FILEDO-0554: the chain file a button names travels in the part; a different file of that name
        ' on the other PC is kept, the imported one goes beside it and the button follows it.
        Dim sampleName = ChainFiles.SampleFile
        Dim sampleText = File.ReadAllText(ChainFiles.Resolve(source.Folder, sampleName))
        Check("bars:export-chains", part("chains")?(sampleName)?.GetValue(Of String)() = sampleText)
        Dim other As New BarLibrary(Path.Combine(folder, "other"))
        Dim ownChain = ChainFiles.Resolve(other.Folder, sampleName)
        Directory.CreateDirectory(Path.GetDirectoryName(ownChain))
        File.WriteAllText(ownChain, "{""name"":""mine"",""steps"":[{""name"":""s1"",""args"":[""list""]}]}")
        Dim conflict = other.ImportPart(part, replace:=True)
        Dim renamed = sampleName.Replace(ChainFiles.Ending, "-2" & ChainFiles.Ending)
        Dim targets = other.Bars.SelectMany(Function(b) b.Items).Where(Function(i) i.Run IsNot Nothing AndAlso i.Run.Kind = ButtonKind.Chain).
            Select(Function(i) i.Run.Target).ToList()
        Check("bars:import-chain-kept-and-beside", conflict Is Nothing AndAlso File.ReadAllText(ownChain).Contains("mine") AndAlso
                                                   File.ReadAllText(ChainFiles.Resolve(other.Folder, renamed)) = sampleText AndAlso
                                                   targets.Count > 0 AndAlso targets.All(Function(t) t = renamed),
              conflict?.ToString() & " " & String.Join(",", targets))
        Dim again = other.ImportPart(part, replace:=True)
        Check("bars:import-chain-again-no-third-copy", again Is Nothing AndAlso
                                                      Not File.Exists(ChainFiles.Resolve(other.Folder, sampleName.Replace(ChainFiles.Ending, "-3" & ChainFiles.Ending))))
    End Sub

    ' FILEDO-0430: the bars on screen - the starter bars draw, Alt+1..Alt+5 switch, a sub-bar opens, the
    ' centre bar hides and shows from the View menu, the focus keys reach the bars, a missing program
    ' says so in one plain line. Focus landing in a shown window is checked on the stage machine.
    Private Sub CheckOnScreen(folder As String)
        Dim store As New SettingsStore(folder, "SELFTEST-PC")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim w As New CommanderWindow(store)
        Try
            Check("bars-screen:starters-draw", w.CurrentTopBar()?.FileName = "filedo" AndAlso w.BarCategory = 1 AndAlso
                                               w.TopBarItems.Children.OfType(Of Button)().Count() >= 5 AndAlso
                                               w.BarMenuItems().Count = 3 AndAlso
                                               w.BarMenuItems().All(Function(m) m.Visibility = Visibility.Visible AndAlso m.Icon IsNot Nothing) AndAlso
                                               w.BarMenuItems().Single(Function(m) m.IsChecked) Is w.BarMenuItems()(0) AndAlso
                                               w.CenterBar.Children.OfType(Of Button)().Count() >= 3 AndAlso
                                               w.CenterBar.Visibility = Visibility.Visible,
                  w.TopBarItems.Children.Count & "/" & w.CenterBar.Children.Count)
            Dim heldShown = w.CenterBar.Children.OfType(Of Button)().Any(
                Function(b) DirectCast(b.Tag, BarItem).Run IsNot Nothing AndAlso DirectCast(b.Tag, BarItem).Run.Kind = ButtonKind.Action AndAlso w.Actions.Find(DirectCast(b.Tag, BarItem).Run.Target).IsHeld)
            Check("bars-screen:held-actions-hidden", Not heldShown)

            w.HandleWindowKey(Key.D2, ModifierKeys.Alt)
            Dim second = w.CurrentTopBar()?.FileName
            w.HandleWindowKey(Key.D3, ModifierKeys.Alt)
            Dim third = w.CurrentTopBar()?.FileName
            w.HandleWindowKey(Key.D5, ModifierKeys.Alt)
            Dim stays = w.CurrentTopBar()?.FileName
            w.HandleWindowKey(Key.D1, ModifierKeys.Alt)
            Check("bars-screen:alt-digits-switch", second = "my-programs" AndAlso third = "user" AndAlso stays = "user" AndAlso
                                                   w.CurrentTopBar()?.FileName = "filedo" AndAlso
                                                   store.SharedPart.GetNumber(CommanderWindow.BarCategorySetting, -1) = 1,
                  second & "/" & third & "/" & stays)

            Dim subButton = w.TopBarItems.Children.OfType(Of Button)().FirstOrDefault(Function(b) DirectCast(b.Tag, BarItem).Type = BarItemType.SubBar)
            Dim subMenu = If(subButton Is Nothing, Nothing, w.BuildSubBarMenu(DirectCast(subButton.Tag, BarItem)))
            Check("bars-screen:sub-bar-opens", subMenu IsNot Nothing AndAlso subMenu.Items.OfType(Of MenuItem)().Count() = 7 AndAlso
                                               CStr(subMenu.Items.OfType(Of MenuItem)().First().Header) = "copy")

            Dim inMenu = w.MenuActionIds().Contains("view.centerBar")
            w.RunAction(w.Actions.Find("view.centerBar"))
            Dim hidden = w.CenterBar.Visibility = Visibility.Collapsed AndAlso Not store.SharedPart.GetFlag(CommanderWindow.CenterBarSetting, True)
            w.RunAction(w.Actions.Find("view.centerBar"))
            Check("bars-screen:center-bar-view-menu", inMenu AndAlso hidden AndAlso w.CenterBar.Visibility = Visibility.Visible)

            Dim top = w.Bindings.Resolve(KeyChord.Parse("Shift+Alt+F11"))
            Dim side = w.Bindings.Resolve(KeyChord.Parse("Shift+Alt+F12"))
            Check("bars-screen:focus-keys", top IsNot Nothing AndAlso top.Id = "bar.focusTop" AndAlso top.CanRun AndAlso
                                            side IsNot Nothing AndAlso side.Id = "bar.focusSide" AndAlso side.CanRun,
                  top?.Id & "/" & side?.Id)
            Dim named = w.TopBarItems.Children.OfType(Of Button)().Concat(w.CenterBar.Children.OfType(Of Button)()).
                All(Function(b) Automation.AutomationProperties.GetName(b).Length > 0 AndAlso b.ToolTip IsNot Nothing)
            Dim backTip = w.CenterBar.Children.OfType(Of Button)().FirstOrDefault(Function(b) DirectCast(b.Tag, BarItem).Run?.Target = "nav.back")
            Dim backLine = If(backTip Is Nothing, "", DirectCast(DirectCast(backTip.ToolTip, StackPanel).Children(0), TextBlock).Text)
            Check("bars-screen:named-with-keys", named AndAlso backLine.EndsWith(")"), backLine)

            ' FILEDO-0576: built-in buttons are icons (a glyph, no caption) with the full name in the tooltip; the
            ' large-icons setting scales them; a button with no glyph keeps its caption.
            Dim bars = w.TopBarItems.Children.OfType(Of Button)().Concat(w.CenterBar.Children.OfType(Of Button)()).ToList()
            Dim captioned = bars.Where(Function(b) TypeOf b.Content Is TextBlock).Select(Function(b) Automation.AutomationProperties.GetName(b)).ToList()
            Check("bars-screen:icon-only", bars.Count >= 8 AndAlso captioned.Count = 0, String.Join("; ", captioned))
            Dim fullTips = bars.All(Function(b)
                                        Dim first = TryCast(TryCast(b.ToolTip, StackPanel)?.Children(0), TextBlock)
                                        Dim item = DirectCast(b.Tag, BarItem)
                                        Return first IsNot Nothing AndAlso first.Text.StartsWith(item.DisplayName("en"), StringComparison.Ordinal)
                                    End Function)
            Check("bars-screen:full-tooltip", fullTips)
            Dim captionKept = w.MakeBarButton(BarItem.Button(ButtonKind.Program, "C:\no-such-folder-0576\tool.exe", caption:="Very Long Tool Name|Ctrl hint"), False)
            Dim captionTipLines = TryCast(captionKept.ToolTip, StackPanel)?.Children.OfType(Of TextBlock)().Select(Function(t) t.Text).ToList()
            Dim subNoIcon = w.MakeBarButton(New BarItem() With {.Type = BarItemType.SubBar, .Caption = "Network settings"}, False)
            Dim subStack = TryCast(subNoIcon.Content, StackPanel)
            Dim actionFallback = w.MakeBarButton(BarItem.Button(ButtonKind.Action, "file.newText"), False)
            Dim hintSubBar As New BarItem() With {.Type = BarItemType.SubBar, .Caption = "Hints"}
            hintSubBar.Items.Add(BarItem.Button(ButtonKind.Program, "notepad.exe", caption:="PE Network|Ctrl-click updates"))
            Dim hintMenu = w.BuildSubBarMenu(hintSubBar)
            Dim hintItem = hintMenu.Items.OfType(Of MenuItem)().FirstOrDefault()
            Dim hintOk = hintItem IsNot Nothing AndAlso CStr(hintItem.Header) = "PE Network" AndAlso
                         CStr(hintItem.ToolTip).Contains("Ctrl-click updates")
            Check("bars-screen:always-icon-with-tooltip",
                  Not TypeOf captionKept.Content Is TextBlock AndAlso
                  captionTipLines IsNot Nothing AndAlso captionTipLines.Any(Function(l) l.Contains("Very Long Tool Name")) AndAlso
                  captionTipLines.Any(Function(l) l.Contains("Ctrl hint")) AndAlso
                  Not TypeOf subNoIcon.Content Is TextBlock AndAlso subStack IsNot Nothing AndAlso subStack.Children.Count = 2 AndAlso
                  Not TypeOf actionFallback.Content Is TextBlock AndAlso hintOk,
                  $"prog={captionKept.Content?.GetType().Name} sub={subNoIcon.Content?.GetType().Name} act={actionFallback.Content?.GetType().Name} hint={hintOk}")
            Dim backButton = w.CenterBar.Children.OfType(Of Button)().FirstOrDefault(Function(b) DirectCast(b.Tag, BarItem).Run?.Target = "nav.back")
            Dim smallSize = If(TryCast(backButton?.Content, System.Windows.Shapes.Path)?.Width, 0.0)
            w.RunAction(w.Actions.Find("view.barLargeIcons"))
            Dim largeButton = w.CenterBar.Children.OfType(Of Button)().FirstOrDefault(Function(b) DirectCast(b.Tag, BarItem).Run?.Target = "nav.back")
            Dim largeSize = If(TryCast(largeButton?.Content, System.Windows.Shapes.Path)?.Width, 0.0)
            w.RunAction(w.Actions.Find("view.barLargeIcons"))
            Check("bars-screen:large-icons-scale", smallSize = 16.0 AndAlso largeSize = 32.0, smallSize & "/" & largeSize)

            Dim missing = BarItem.Button(ButtonKind.Program, "C:\no-such-folder-0430\tool.exe", caption:="Tool")
            Dim button = w.MakeBarButton(missing, False)
            Dim tipLines = DirectCast(button.ToolTip, StackPanel).Children.Count
            w.RunBarButton(missing.Run, "Tool")
            Dim note = w.ActiveHost.InfoText.Text
            Check("bars-screen:missing-program-plain-line", tipLines = 2 AndAlso
                                                            note = "Tool: C:\no-such-folder-0430\tool.exe is not on this PC.", note)

            Check("bars-screen:dated-name", CommanderWindow.DatedName(New PanelItem("report.txt", 0, Date.Now, False), New Date(2026, 12, 17)) =
                                            "2026-12-17 report")

            ' FILEDO-0651 (NAV-02): FindFileDoCli honors FILEDO_CLI and PATH.
            Dim cliDir = Path.Combine(folder, "cli-path")
            Directory.CreateDirectory(cliDir)
            Dim fakeCli = Path.Combine(cliDir, "filedo.exe")
            File.WriteAllText(fakeCli, "")
            Dim savedCliEnv = Environment.GetEnvironmentVariable("FILEDO_CLI")
            Try
                Environment.SetEnvironmentVariable("FILEDO_CLI", fakeCli)
                Dim foundByEnv = CommandLineRun.FindFileDoCli()
                Check("cli:find-filedo-on-path", String.Equals(foundByEnv, fakeCli, StringComparison.OrdinalIgnoreCase), If(foundByEnv, "nothing"))
            Finally
                Environment.SetEnvironmentVariable("FILEDO_CLI", savedCliEnv)
            End Try

            ' FILEDO-0651 (NAV-03): starter FileDO bar launches GUI actions rather than raw CLI strings.
            Dim starterFileDo = StarterBars.Create().FirstOrDefault(Function(b) b.FileName = "filedo")
            Dim actionKeys = {"bars.compare", "bars.duplicates", "bars.backup", "bars.archive", "bars.secure", "bars.checkCard"}
            Dim allActions = starterFileDo IsNot Nothing AndAlso
                             actionKeys.All(Function(k) starterFileDo.Items.Any(Function(i) i.TextKey = k AndAlso i.Run IsNot Nothing AndAlso i.Run.Kind = ButtonKind.Action AndAlso i.Run.Target <> ""))
            Check("bars:starter-runs-actions", allActions, If(starterFileDo Is Nothing, "no filedo bar", starterFileDo.Items.Count.ToString()))

            CheckToolbarGuidance(w, folder, fakeCli)
        Finally
            w.Close()
        End Try
    End Sub

    ' FILEDO-0777: toolbar buttons open a direct launch/guided dialog or show a plain-language hint instead
    ' of silently dumping raw CLI text into the command bar or failing silently on an unfit selection.
    Private Sub CheckToolbarGuidance(w As CommanderWindow, folder As String, fakeCli As String)
        Dim savedCliEnv = Environment.GetEnvironmentVariable("FILEDO_CLI")
        Dim savedDiskOverride = w.DiskManagerLaunchOverride
        Dim savedCopyPrompt = w.CopyPromptForTest
        Try
            Environment.SetEnvironmentVariable("FILEDO_CLI", fakeCli)
            Dim srcDir = Path.Combine(folder, "guidance-src")
            Dim dstDir = Path.Combine(folder, "guidance-dst")
            Directory.CreateDirectory(srcDir)
            Directory.CreateDirectory(dstDir)
            Dim sampleFile = Path.Combine(srcDir, "notes.txt")
            File.WriteAllText(sampleFile, "sample")
            Dim fileItem As New PanelItem("notes.txt", 6, Date.Now, False) With {.FullPath = sampleFile}
            Dim parentOnly = New FolderReader.Result(srcDir, New List(Of PanelItem) From {PanelItem.Parent()}, 0, TimeSpan.Zero)
            Dim withFile = New FolderReader.Result(srcDir, New List(Of PanelItem) From {PanelItem.Parent(), fileItem}, 0, TimeSpan.Zero)
            Dim dstResult = New FolderReader.Result(dstDir, New List(Of PanelItem) From {PanelItem.Parent()}, 0, TimeSpan.Zero)
            w.RightHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, dstDir, dstResult), Nothing)
            w.SetActive(False)

            ' 1. Disk Manager launches directly without writing into the command line.
            Dim diskCalls = 0
            w.DiskManagerLaunchOverride = Sub() diskCalls += 1
            w.CommandLine.Text = ""
            w.RunBarButton(New ButtonRun() With {.Kind = ButtonKind.FileDo, .Target = "app.disk-manager_show"}, "Disk Manager")
            Check("bars:filedo-disk-manager-opens", diskCalls = 1 AndAlso w.CommandLine.Text = "",
                  $"calls={diskCalls} cmd={w.CommandLine.Text}")

            ' 2. Legacy starter ButtonKind.FileDo buttons route to existing actions (no raw CLI dump).
            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, srcDir, parentOnly), Nothing)
            w.CommandLine.Text = ""
            w.ActiveHost.InfoText.Text = ""
            w.RunBarButton(New ButtonRun() With {.Kind = ButtonKind.FileDo, .Target = "archive"}, "Archive")
            Dim legacyArchiveNote = w.ActiveHost.InfoText.Text
            Dim legacyArchiveNoCmd = w.CommandLine.Text = ""

            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, srcDir, withFile), "notes.txt")
            w.CommandLine.Text = ""
            w.ActiveHost.InfoText.Text = ""
            w.RunBarButton(New ButtonRun() With {.Kind = ButtonKind.FileDo, .Target = "check-duplicates"}, "Find duplicates")
            Dim legacyDupNote = w.ActiveHost.InfoText.Text
            Dim legacyDupNoCmd = w.CommandLine.Text = ""
            Check("bars:filedo-legacy-routes-to-action",
                  legacyArchiveNoCmd AndAlso legacyArchiveNote.Contains("select files or folders first") AndAlso
                  legacyDupNoCmd AndAlso legacyDupNote.Contains("select a folder first"),
                  legacyArchiveNote & " | " & legacyDupNote)

            ' 3. Copy-way buttons show selection hint when empty, open guided copy dialog when items are selected,
            ' and JobPlanner.Command emits the chosen copy verb.
            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, srcDir, parentOnly), Nothing)
            w.CommandLine.Text = ""
            w.ActiveHost.InfoText.Text = ""
            w.RunBarButton(New ButtonRun() With {.Kind = ButtonKind.FileDo, .Target = "fastcopy"}, "fastcopy")
            Dim emptyCopyNote = w.ActiveHost.InfoText.Text
            Dim emptyCopyNoCmd = w.CommandLine.Text = ""

            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, srcDir, withFile), "notes.txt")
            Dim promptTitle = ""
            Dim promptDest = ""
            Dim promptShowWay = True
            Dim promptCalled = False
            w.CopyPromptForTest = Function(title, label, initial, showWay, way)
                                      promptCalled = True
                                      promptTitle = title
                                      promptDest = initial
                                      promptShowWay = showWay
                                      Return Nothing
                                  End Function
            w.CommandLine.Text = ""
            w.RunBarButton(New ButtonRun() With {.Kind = ButtonKind.FileDo, .Target = "fastcopy"}, "fastcopy")
            Dim fastCmd = JobPlanner.Command(RunPlanner.Copy({sampleFile}, dstDir), "L", CopyWay.Smart, "fastcopy")
            Dim syncCmd = JobPlanner.Command(RunPlanner.Copy({sampleFile}, dstDir), "L", CopyWay.Smart, "synccopy")
            Check("bars:filedo-copy-way-dialog",
                  emptyCopyNoCmd AndAlso emptyCopyNote.Contains("select files or folders first") AndAlso
                  promptCalled AndAlso promptTitle.Contains("fastcopy") AndAlso promptDest = dstDir AndAlso
                  Not promptShowWay AndAlso w.CommandLine.Text = "" AndAlso
                  fastCmd IsNot Nothing AndAlso fastCmd(0) = "fastcopy" AndAlso
                  syncCmd IsNot Nothing AndAlso syncCmd(0) = "synccopy",
                  $"called={promptCalled} title={promptTitle} showWay={promptShowWay} cmd={w.CommandLine.Text}")

            ' 4. Action buttons on unfit selections display a plain-language hint instead of doing nothing.
            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, srcDir, withFile), "notes.txt")
            w.ActiveHost.InfoText.Text = ""
            w.RunBarButton(New ButtonRun() With {.Kind = ButtonKind.Action, .Target = "tool.duplicates"}, "Find duplicates")
            Dim folderHint = w.ActiveHost.InfoText.Text
            w.ActiveHost.InfoText.Text = ""
            w.RunBarButton(New ButtonRun() With {.Kind = ButtonKind.Action, .Target = "arc.unpack"}, "Unpack")
            Dim kindHint = w.ActiveHost.InfoText.Text
            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, srcDir, parentOnly), Nothing)
            w.ActiveHost.InfoText.Text = ""
            w.RunBarButton(New ButtonRun() With {.Kind = ButtonKind.Action, .Target = "arc.pack"}, "Archive")
            Dim itemsHint = w.ActiveHost.InfoText.Text
            Check("bars:action-unfit-selection-hint",
                  folderHint.Contains("select a folder first") AndAlso
                  kindHint.Contains("zip") AndAlso
                  itemsHint.Contains("select files or folders first"),
                  folderHint & " | " & kindHint & " | " & itemsHint)

            ' 5. A plain "compare" marks the differences between the panels (FILEDO-1430) and types nothing.
            w.CommandLine.Text = ""
            w.ActiveHost.InfoText.Text = ""
            w.RunBarButton(New ButtonRun() With {.Kind = ButtonKind.FileDo, .Target = "compare"}, "Compare")
            Check("bars:filedo-compare-marks-differences",
                  w.CommandLine.Text = "" AndAlso w.ActiveHost.InfoText.Text.Length > 0 AndAlso
                  Not w.ActiveHost.InfoText.Text.Contains("Enter"),
                  w.CommandLine.Text & " | " & w.ActiveHost.InfoText.Text)

            ' 6. Remaining custom FileDO commands place the command in the command bar AND show a localized hint.
            w.CommandLine.Text = ""
            w.ActiveHost.InfoText.Text = ""
            w.RunBarButton(New ButtonRun() With {.Kind = ButtonKind.FileDo, .Target = "compare", .Parameters = "--sync-plan"}, "Compare")
            Dim compareLine = w.CommandLine.Text
            Dim compareHint = w.ActiveHost.InfoText.Text
            w.CommandLine.Text = ""
            w.ActiveHost.InfoText.Text = ""
            w.RunBarButton(New ButtonRun() With {.Kind = ButtonKind.FileDo, .Target = "speed", .Parameters = "--size 10m"}, "Speed")
            Dim customLine = w.CommandLine.Text
            Dim customHint = w.ActiveHost.InfoText.Text
            Dim hintKeys = {"bars.needSelection", "bars.needItem", "bars.needFolder", "bars.needFile",
                            "bars.needFileKind", "bars.cmdHint", "bars.cmdHint.compare"}
            Dim allLocalesOk = SharedPrefs.Languages.All(Function(l) hintKeys.All(
                Function(k)
                    Dim v = CommanderText.T(k, l)
                    Return Not String.IsNullOrWhiteSpace(v) AndAlso v <> k
                End Function))
            Check("bars:filedo-custom-shows-hint",
                  compareLine = "filedo compare --sync-plan " AndAlso compareHint.Contains("Enter") AndAlso
                  customLine = "filedo speed --size 10m " AndAlso customHint.Contains("Enter") AndAlso
                  w.CommandLineWanted AndAlso allLocalesOk,
                  compareLine & " | " & compareHint & " | " & customHint)
        Finally
            w.DiskManagerLaunchOverride = savedDiskOverride
            w.CopyPromptForTest = savedCopyPrompt
            Environment.SetEnvironmentVariable("FILEDO_CLI", savedCliEnv)
        End Try
    End Sub

End Module
