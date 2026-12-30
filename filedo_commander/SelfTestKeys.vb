Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes

' filedo_commander.exe --selftest rows of FILEDO-0402: the chord notation and its refusals, the action
' table and its names, the two schemes (shared keys alike, disagreeing keys per scheme, held keys,
' Windows keys win), assigning and storing keys, the F-key bar under modifiers, typing (filter, jump,
' command line; F5 right after typing), INPUT-CHORD item M, the command list by selection, the menus
' of both schemes, group marks, the command line and its history, panels on and off. No window is
' shown and nothing is started.
Friend Module SelfTestKeys

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        CheckChords()
        CheckTables()
        CheckSchemes()
        CheckAssignAndStore(scratch)
        CheckCommandLine(scratch)
        CheckWindow(scratch)
        CheckFocusContinuityAndDriveJump(scratch)
        CheckEnRuCopyAudit()
    End Sub

    Private Function Ids(map As KeyMap, chord As String) As String
        Dim a = map.Resolve(KeyChord.Parse(chord))
        Return If(a Is Nothing, "-", a.Id)
    End Function

    ' ---- notation ---------------------------------------------------------------------------------

    Private Sub CheckChords()
        Check("chord:canonical", KeyChord.Canonical("control + shift + f12") = "Ctrl+Shift+F12" AndAlso
                                 KeyChord.Canonical("alt+ctrl+del") = "Ctrl+Alt+Delete" AndAlso
                                 KeyChord.Canonical("win+shift+pgdn") = "Shift+Win+PageDown" AndAlso
                                 KeyChord.Canonical("Ctrl++F12") = "Ctrl+F12" AndAlso KeyChord.Canonical("ctrl+ctrl+a") = "Ctrl+A" AndAlso
                                 KeyChord.Canonical("Escape") = "Esc" AndAlso KeyChord.Canonical("ctrl+numpadadd") = "Ctrl+NumpadAdd")
        Check("chord:inert", KeyChord.Canonical("") Is Nothing AndAlso KeyChord.Canonical("Ctrl+Shift") Is Nothing AndAlso
                             KeyChord.Canonical("Ctrl+A+B") Is Nothing AndAlso KeyChord.Canonical("Ctrl+Hyper+F12") Is Nothing AndAlso
                             KeyChord.Canonical("Ctrl+IntlBackslash") Is Nothing)
        Dim tokens = {"A", "Z", "0", "9", "F1", "F24", "Space", "Enter", "Tab", "Esc", "Backspace", "Delete", "Insert", "Home", "End",
                      "PageUp", "PageDown", "PrintScreen", "Left", "Right", "Up", "Down", "Numpad0", "Numpad9", "NumpadAdd",
                      "NumpadSubtract", "NumpadMultiply", "NumpadDivide", "NumpadDecimal", "BracketLeft", "BracketRight",
                      "Period", "Comma", "Equal", "Minus", "Backslash", "Backquote"}
        Dim bad = tokens.Where(Function(t) KeyChord.FromKey(KeyChord.Parse(t).TriggerKey, ModifierKeys.None).Text <> t).ToList()
        Check("chord:wpf-keys", bad.Count = 0 AndAlso KeyChord.FromKey(Key.Add, ModifierKeys.Control).Text = "Ctrl+NumpadAdd" AndAlso
                                KeyChord.FromKey(Key.Return, ModifierKeys.None).Text = "Enter" AndAlso
                                KeyChord.FromKey(Key.LeftShift, ModifierKeys.Shift) Is Nothing AndAlso
                                KeyChord.FromKey(Key.OemBackslash, ModifierKeys.Control) Is Nothing, String.Join(",", bad))
        Dim saved = ChordRules.TypesOnLayouts
        Try
            ChordRules.TypesOnLayouts = Function(c) c.Trigger = "E"
            Dim r = Function(t As String) ChordRules.Refusal(KeyChord.Parse(t))
            Check("chord:refusals", r("Alt+F4") = "refuse.windows" AndAlso r("Alt+Space") = "refuse.windows" AndAlso
                                    r("F1") = "refuse.fixed" AndAlso r("Shift+F10") = "refuse.fixed" AndAlso r("F10") = "refuse.fixed" AndAlso
                                    r("Ctrl+Alt+E") = "refuse.altgr" AndAlso r("Ctrl+Alt+T") Is Nothing AndAlso
                                    r("Ctrl+C") Is Nothing AndAlso r("Shift+B") Is Nothing)
        Finally
            ChordRules.TypesOnLayouts = saved
        End Try
    End Sub

    ' ---- the tables -------------------------------------------------------------------------------

    Private Sub CheckTables()
        Dim registry = ActionRegistry.Create()
        Dim nameless As New List(Of String)()
        For Each a In registry.All.Where(Function(x) Not x.IsHeld)
            For Each lang In SharedPrefs.Languages
                Dim n = a.Name(lang)
                If String.IsNullOrWhiteSpace(n) OrElse n.StartsWith("act.", StringComparison.Ordinal) Then nameless.Add(lang & ":" & a.Id)
            Next
        Next
        Check("actions:names-five-languages", nameless.Count = 0, String.Join(", ", nameless.Take(8)))
        Dim heldNamed = registry.All.Where(Function(x) x.IsHeld AndAlso ActionTexts.Has("act." & x.Id)).Select(Function(x) x.Id).ToList()
        Check("actions:held-have-no-words", heldNamed.Count = 0, String.Join(", ", heldNamed))
        Dim all = Pairs(Fixed).Concat(Pairs(SharedKeys)).Concat(Pairs(TotalCommanderKeys)).Concat(Pairs(NortonDosKeys)).ToList()
        Dim unknown = all.Where(Function(p) registry.Find(p.Value) Is Nothing OrElse KeyChord.Canonical(p.Key) <> p.Key).Select(Function(p) p.Key & "=" & p.Value).ToList()
        Check("keys:tables-canonical-and-known", unknown.Count = 0, String.Join(", ", unknown))
        Dim sharedSet = New HashSet(Of String)(Pairs(SharedKeys).Select(Function(p) p.Key))
        Dim twice = Pairs(TotalCommanderKeys).Concat(Pairs(NortonDosKeys)).Concat(Pairs(Fixed)).Where(Function(p) sharedSet.Contains(p.Key)).Select(Function(p) p.Key).ToList()
        Dim dup = Pairs(SharedKeys).GroupBy(Function(p) p.Key).Where(Function(g) g.Count() > 1).Select(Function(g) g.Key).ToList()
        Check("keys:no-key-shared-and-per-scheme", twice.Count = 0 AndAlso dup.Count = 0, String.Join(", ", twice.Concat(dup)))
    End Sub

    Private Sub CheckSchemes()
        Dim registry = ActionRegistry.Create()
        Dim tc As New KeyMap(registry, KeyScheme.TotalCommander)
        Dim nc As New KeyMap(registry, KeyScheme.NortonDos)
        Dim differ = Pairs(SharedKeys).Where(Function(p) Ids(tc, p.Key) <> p.Value OrElse Ids(nc, p.Key) <> p.Value).Select(Function(p) p.Key).ToList()
        Dim core = {"F3", "F4", "F5", "F6", "F7", "F8", "Tab", "Insert", "NumpadAdd", "NumpadSubtract", "Ctrl+U", "Ctrl+R", "Ctrl+Q",
                    "Ctrl+Backslash", "Ctrl+PageUp", "Alt+F1", "Alt+F2", "Alt+F7", "Alt+F8", "Ctrl+Enter"}
        Dim coreBad = core.Where(Function(c) Ids(tc, c) = "-" OrElse Ids(tc, c) <> Ids(nc, c)).ToList()
        Check("schemes:shared-keys-same-action", differ.Count = 0 AndAlso coreBad.Count = 0, String.Join(", ", differ.Concat(coreBad)))
        ' FILEDO-0805: Alt+D edits the panel path in both schemes, as in Explorer and the browsers.
        Check("schemes:alt-d-path-edit", Ids(tc, "Alt+D") = "path.edit" AndAlso Ids(nc, "Alt+D") = "path.edit")
        Dim expected = {
            "F2|panel.reread|menu.user", "Ctrl+F1|view.brief|panel.leftOnOff", "Ctrl+F2|view.full|panel.rightOnOff",
            "Ctrl+P|cmdline.curPath|panel.inactiveOnOff", "Ctrl+H|view.hidden|view.branch", "Ctrl+NumpadAdd|mark.all|mark.sameColour",
            "Ctrl+NumpadSubtract|mark.none|mark.sameColourOff", "Shift+F8|files.deleteNow|files.deleteCursor",
            "Alt+F6|arc.unpack|file.rename", "Shift+F1|view.columnMenu|arc.pack", "Shift+F2|compare.lists|arc.unpack", "Alt+K|-|view.columnMenu",
            "Ctrl+F8|view.tree|sync.folders", "Alt+A|files.attributes|-", "Alt+Q|files.attributes|-", "Alt+X|-|app.quit", "Alt+R|-|panel.reread",
            "Alt+1|bar.category.1|nav.hotlist.1", "Alt+E|-|files.attributes"}
        Dim wrong = expected.Select(Function(e) e.Split("|"c)).Where(Function(f) Ids(tc, f(0)) <> f(1) OrElse Ids(nc, f(0)) <> f(2)).
            Select(Function(f) f(0) & ": " & Ids(tc, f(0)) & "/" & Ids(nc, f(0))).ToList()
        Check("schemes:disagreeing-keys-per-scheme", wrong.Count = 0, String.Join(", ", wrong))
        ' FILEDO-0717 (M4 P11) released the Milestone 4 keys.
        Dim live = {"Ctrl+Q", "Alt+F7", "Ctrl+B", "Ctrl+M", "Ctrl+1", "Ctrl+5", "Ctrl+0", "Ctrl+Shift+1", "Ctrl+Shift+2", "Ctrl+Shift+3", "Ctrl+Shift+4", "Ctrl+Shift+F2"}
        Dim liveBad = live.Where(Function(c)
                                     Dim a = tc.Resolve(KeyChord.Parse(c))
                                     Return a Is Nothing OrElse a.IsHeld OrElse a IsNot nc.Resolve(KeyChord.Parse(c))
                                 End Function).ToList()
        Check("schemes:released-keys-live", liveBad.Count = 0, String.Join(", ", liveBad))
        Dim heldActionTest = New ActionRegistry()
        For Each a In registry.All
            If a.Id = "view.columns" Then
                heldActionTest.Add(New CommanderAction(a.Id, 9, a.Target, a.Runs))
            Else
                heldActionTest.Add(a)
            End If
        Next
        Dim tcHeld As New KeyMap(heldActionTest, KeyScheme.TotalCommander)
        Dim ncHeld As New KeyMap(heldActionTest, KeyScheme.NortonDos)
        Dim held = {"Ctrl+1|9", "Ctrl+5|9", "Ctrl+0|9"}
        Dim heldBad = held.Select(Function(h) h.Split("|"c)).Where(Function(f)
                                                                         Dim a = tcHeld.Resolve(KeyChord.Parse(f(0)))
                                                                         Dim b = ncHeld.Resolve(KeyChord.Parse(f(0)))
                                                                         Return a Is Nothing OrElse b Is Nothing OrElse Not a.IsHeld OrElse
                                                                                a.Milestone.ToString() <> f(1) OrElse a IsNot b
                                                                     End Function).Select(Function(f) f(0)).ToList()
        Check("schemes:held-keys", heldBad.Count = 0, String.Join(", ", heldBad))
        Dim fixedOk = {"F1|app.help", "F10|app.menu", "Shift+F10|panel.selectionMenu", "Alt+F4|app.quit"}.
            All(Function(x) Ids(tc, x.Split("|"c)(0)) = x.Split("|"c)(1) AndAlso Ids(nc, x.Split("|"c)(0)) = x.Split("|"c)(1))
        tc.Mine("F1") = "panel.swap"
        tc.User("Alt+F4") = "panel.swap"
        nc.F10Quits = True
        tc.F10Quits = True
        Check("schemes:windows-keys-win", fixedOk AndAlso Ids(tc, "F1") = "app.help" AndAlso Ids(tc, "Alt+F4") = "app.quit" AndAlso
                                          Ids(nc, "F10") = "app.quit" AndAlso Ids(tc, "F10") = "app.menu")
        Check("schemes:typing-follows-scheme", tc.EffectiveTyping = TypingMode.Filter AndAlso nc.EffectiveTyping = TypingMode.CommandLine)
    End Sub

    Private Sub CheckAssignAndStore(scratch As String)
        Dim registry = ActionRegistry.Create()
        Dim map As New KeyMap(registry)
        Dim done = map.Assign("ctrl + shift + k", "panel.swap")
        Dim heldReg As New ActionRegistry()
        For Each a In registry.All
            If a.Id = "view.columns" Then
                heldReg.Add(New CommanderAction(a.Id, 9, a.Target, a.Runs))
            Else
                heldReg.Add(a)
            End If
        Next
        Dim heldMap As New KeyMap(heldReg)
        Dim heldTry = heldMap.Assign("Ctrl+1", "panel.swap")
        Dim windowsTry = map.Assign("Alt+F4", "panel.swap")
        Dim taken = map.Assign("Ctrl+T", "panel.swap")
        Dim replaced = map.Assign("Ctrl+T", "panel.swap", True)
        Dim inert = map.Assign("Ctrl+Hyper+K", "panel.swap")
        Check("keys:assign", done.Outcome = AssignOutcome.Done AndAlso Ids(map, "Ctrl+Shift+K") = "panel.swap" AndAlso
                             map.SourceOf(KeyChord.Parse("Ctrl+Shift+K")) = "user" AndAlso
                             heldTry.Outcome = AssignOutcome.Held AndAlso windowsTry.Reason = "refuse.windows" AndAlso
                             taken.Outcome = AssignOutcome.Taken AndAlso taken.Owner = "tab.new" AndAlso
                             replaced.Outcome = AssignOutcome.Done AndAlso Ids(map, "Ctrl+T") = "panel.swap" AndAlso
                             inert.Reason = "refuse.inert" AndAlso
                             map.KeysFor("panel.swap").Select(Function(k) k.Text).SequenceEqual({"Ctrl+Shift+K", "Ctrl+T", "Ctrl+U"}),
              String.Join(",", map.KeysFor("panel.swap").Select(Function(k) k.Text)))
        map.Assign("Space", "")
        Check("keys:unbind", Ids(map, "Space") = "-" AndAlso map.IsUnbound(KeyChord.Parse("Space")))
        map.Mine("F2") = "file.rename"
        heldMap.Mine("Ctrl+1") = "panel.swap"
        Check("keys:mine-layer", Ids(map, "F2") = "file.rename" AndAlso map.SourceOf(KeyChord.Parse("F2")) = "mine" AndAlso
                                 heldReg.Find(Ids(heldMap, "Ctrl+1")).IsHeld)
        Dim store As New SettingsStore(Path.Combine(scratch, "keys"), "SELFTEST-PC")
        map.Scheme = KeyScheme.NortonDos
        map.Typing = TypingMode.Jump
        map.Save(store.SharedPart)
        store.SharedPart.Save()
        Dim node = TryCast(store.SharedPart.GetNode(KeyMap.UserSetting), JsonObject)
        Dim again As New KeyMap(ActionRegistry.Create())
        again.Load(New SettingsStore(Path.Combine(scratch, "keys"), "SELFTEST-PC").SharedPart)
        Check("keys:stored-in-chord-notation", node IsNot Nothing AndAlso node.ContainsKey("Ctrl+Shift+K") AndAlso node.ContainsKey("Space") AndAlso
                                               again.Scheme = KeyScheme.NortonDos AndAlso again.Typing = TypingMode.Jump AndAlso
                                               Ids(again, "Ctrl+Shift+K") = "panel.swap" AndAlso again.IsUnbound(KeyChord.Parse("Space")))
        Dim lenient As New JsonObject()
        lenient("control + shift + j") = JsonValue.Create("panel.other")
        lenient("Ctrl+Hyper+F") = JsonValue.Create("panel.swap")
        store.SharedPart.SetNode(KeyMap.UserSetting, lenient)
        again.Load(store.SharedPart)
        Check("keys:lenient-read-canonical", again.User.ContainsKey("Ctrl+Shift+J") AndAlso again.User.Count = 1)
        CheckQuickSearchLayoutChar()
    End Sub

    Private Sub CheckQuickSearchLayoutChar()
        Dim win As New CommanderWindow(New SettingsStore(Path.Combine(Path.GetTempPath(), "fd_qs_" & Guid.NewGuid().ToString("N"))))
        win.SetPanelText(PanelOptions.QuickKeysSetting, "alt")
        ' Alt+G: no action is bound to it, so the quick search gets the key.
        win.QuickSearchLayoutChar = Function(k) If(k = Input.Key.G, "ф", Nothing)
        Dim view = win.ActiveHost.View
        Dim names As New List(Of PanelItem) From {PanelItem.Parent(), New PanelItem("фото.txt", 1, New DateTime(2026, 1, 1), False)}
        view.Apply(New TimedReadResult(ReadOutcome.Shown, Path.GetTempPath(), New FolderReader.Result(Path.GetTempPath(), names, 0, TimeSpan.Zero)), Nothing)
        Dim handled = win.HandleWindowKey(Input.Key.G, Input.ModifierKeys.Alt)
        Dim used = handled AndAlso (view.JumpText = "ф" OrElse view.NameFilter = "ф")
        Check("keys:quick-search-uses-layout-char", used, "jump=" & view.JumpText & " filter=" & view.NameFilter)
        win.Close()
    End Sub

    ' ---- the command line -------------------------------------------------------------------------

    ' A folder that answers late: the key returns at once, the names come later, and a line that was edited
    ' or left in the meantime stays as it is.
    Private Sub CheckLateCompletion(win As CommanderWindow)
        Dim savedWait = CommandLineRun.ListWait
        Dim savedGrace = win.CompletionGrace
        CommandLineRun.ListWait = TimeSpan.FromSeconds(20)
        win.CompletionGrace = TimeSpan.FromMilliseconds(20)
        Dim late = Function(presses As Integer, meanwhile As Action) As String
                       Using gate As New Threading.ManualResetEventSlim(False)
                           CommandLineRun.ListForTest = Function(dir, programsOnly)
                                                            gate.Wait(20000)
                                                            Return New List(Of String) From {"Late1.txt", "Late2.txt", "Late3.txt"}
                                                        End Function
                           win.CommandLine.Text = "run La"
                           win.CommandLine.CaretIndex = 6
                           For i = 1 To presses
                               win.CommandLineKey(Input.Key.Tab, Input.ModifierKeys.None)
                           Next
                           Dim held = win.CompletionPending AndAlso win.CommandLine.Text = "run La"
                           meanwhile()
                           gate.Set()
                           Dim waited = Diagnostics.Stopwatch.StartNew()
                           While win.CompletionPending AndAlso waited.ElapsedMilliseconds < 5000
                               Dim frame As New Threading.DispatcherFrame()
                               win.Dispatcher.BeginInvoke(Threading.DispatcherPriority.Background, Sub() frame.Continue = False)
                               Threading.Dispatcher.PushFrame(frame)
                               Threading.Thread.Sleep(5)
                           End While
                           Return If(held, "", "not held: ") & If(win.CompletionPending, "no answer: ", "") & win.CommandLine.Text
                       End Using
                   End Function
        Try
            Dim once = late(1, Sub() Return)
            Dim twice = late(2, Sub() Return)
            Check("completion:late-answer", once = "run Late1.txt" AndAlso twice = "run Late2.txt", once & "|" & twice)
            Dim edited = late(1, Sub() win.CommandLine.Text = "run Lam")
            Dim leftLine = late(1, Sub() win.CommandLineWanted = False)
            Check("completion:late-answer-keeps-edited-line", edited = "run Lam" AndAlso leftLine = "run La" AndAlso Not win.CommandLineWanted, edited & "|" & leftLine)
        Finally
            CommandLineRun.ListForTest = Nothing
            CommandLineRun.ListWait = savedWait
            win.CompletionGrace = savedGrace
        End Try
    End Sub

    Private Sub CheckCommandLine(scratch As String)
        Dim folder = Path.Combine(scratch, "line")
        Directory.CreateDirectory(Path.Combine(folder, "sub"))
        File.WriteAllText(Path.Combine(folder, "a.txt"), "x")
        File.WriteAllText(Path.Combine(folder, "Alpha.jpg"), "x")
        Dim k = Function(t As String) CommandLineRun.Classify(t, folder)
        Check("cmdline:classify", k("filedo list .").Kind = LineKind.FileDo AndAlso k("filedo list .").Arguments = "list ." AndAlso
                                  k("cd sub").Kind = LineKind.ChangeFolder AndAlso k("cd sub").Target = Path.Combine(folder, "sub") AndAlso
                                  k("sub").Kind = LineKind.ChangeFolder AndAlso k("a.txt").Kind = LineKind.OpenFile AndAlso
                                  k("https://example.org/x").Kind = LineKind.Url AndAlso k("www.example.org").Target = "https://www.example.org" AndAlso
                                  k("cmd").Kind = LineKind.Console AndAlso k("D:").Target = "D:\" AndAlso k("  ").Kind = LineKind.None AndAlso
                                  k("notepad a.txt").Kind = LineKind.Program AndAlso k("notepad a.txt").Arguments = "a.txt" AndAlso
                                  k("""C:\Program Files\x y.exe"" -a").Target = "C:\Program Files\x y.exe" AndAlso
                                  k("""C:\Program Files\x y.exe"" -a").Arguments = "-a")
        Dim oldPath = Environment.GetEnvironmentVariable("PATH")
        Environment.SetEnvironmentVariable("PATH", "")
        Dim spaced = Path.Combine(folder, "Space name.txt")
        File.WriteAllText(spaced, "x")
        Dim spaceMatches = CommandLineRun.Complete("run ""Space", 11, folder)
        Dim preserved = CommandLineRun.Complete("prefix Alp suffix", 10, folder)
        Check("completion:empty", CommandLineRun.Complete("", 0, folder).Count = 4)
        Dim partialMatches = CommandLineRun.Complete("Al", 2, folder)
        Check("completion:partial", partialMatches.Any(Function(m) m.Line = "Alpha.jpg"), String.Join("|", partialMatches.Select(Function(m) m.Line)))
        Dim multiple = CommandLineRun.Complete("", 0, folder)
        Check("completion:multiple", multiple.Count > 1 AndAlso multiple.SequenceEqual(multiple.OrderBy(Function(m) m.Line.Trim(""""c), StringComparer.OrdinalIgnoreCase)))
        Check("completion:spaces", spaceMatches.Any(Function(m) m.Line = "run ""Space name.txt"""))
        Check("completion:preserve", preserved.Any(Function(m) m.Line.StartsWith("prefix ", StringComparison.Ordinal) AndAlso m.Line.EndsWith(" suffix", StringComparison.Ordinal)))
        Dim pathFolder = Path.Combine(scratch, "completion-path")
        Directory.CreateDirectory(pathFolder)
        File.WriteAllText(Path.Combine(pathFolder, "PathTool.exe"), "x")
        File.WriteAllText(Path.Combine(pathFolder, "PathNote.txt"), "x")
        Environment.SetEnvironmentVariable("PATH", pathFolder & ";" & pathFolder)
        Dim pathMatches = CommandLineRun.Complete("Path", 4, folder)
        Check("completion:path", pathMatches.Count = 1 AndAlso pathMatches(0).Line = "PathTool.exe", String.Join("|", pathMatches.Select(Function(m) m.Line)))
        Dim lines = Function(text As String) String.Join("|", CommandLineRun.Complete(text, text.Length, folder).Select(Function(m) m.Line))
        Check("completion:argument-no-programs", lines("notepad Path") = "" AndAlso lines("  Path") = "  PathTool.exe" AndAlso
                                                 lines("notepad Al") = "notepad Alpha.jpg", lines("notepad Path"))
        File.WriteAllText(Path.Combine(folder, "sub", "Fine.txt"), "x")
        File.WriteAllText(Path.Combine(folder, "sub", "PathSub.txt"), "x")
        Directory.CreateDirectory(Path.Combine(folder, "two words"))
        File.WriteAllText(Path.Combine(folder, "two words", "Fine.txt"), "x")
        Check("completion:folder-part", lines("notepad sub\fi") = "notepad sub\Fine.txt" AndAlso lines("sub/fi") = "sub/Fine.txt" AndAlso
                                        lines("sub\Path") = "sub\PathSub.txt" AndAlso lines("run .\sub\..\Al") = "run .\sub\..\Alpha.jpg" AndAlso
                                        lines("run " & folder & "\sub\fi").EndsWith("\sub\Fine.txt", StringComparison.Ordinal),
              lines("notepad sub\fi") & "|" & lines("sub\Path"))
        Check("completion:folder-part-spaces", lines("run ""two words\fi") = "run ""two words\Fine.txt""" AndAlso
                                               lines("run ""two words""\fi") = "run ""two words\Fine.txt""", lines("run ""two words\fi"))
        Check("completion:switch-and-missing-folder", lines("dir /b") = "" AndAlso lines("run nosuch\fi") = "")
        Check("cmdline:root-of-panel-drive", CommandLineRun.Classify("cd \x", "Q:\work").Target = "Q:\x" AndAlso
                                             CommandLineRun.Classify("cd \\srv\share", "Q:\work").Target = "\\srv\share")
        ' A PATH folder that does not answer: the names of the other folders still come, and in time.
        Dim savedWait = CommandLineRun.ListWait
        Using gate As New Threading.ManualResetEventSlim(False)
            CommandLineRun.ListWait = TimeSpan.FromMilliseconds(300)
            CommandLineRun.ListForTest = Function(dir, programsOnly)
                                             If Not programsOnly Then Return New List(Of String) From {"Pathless.txt"}
                                             gate.Wait(20000)
                                             Return New List(Of String)()
                                         End Function
            Dim waited = Diagnostics.Stopwatch.StartNew()
            Dim offered = lines("Path")
            Check("completion:dead-folder-left-out", offered = "Pathless.txt" AndAlso waited.ElapsedMilliseconds < 10000, offered & " ms=" & waited.ElapsedMilliseconds)
            gate.Set()
        End Using
        CommandLineRun.ListForTest = Nothing
        CommandLineRun.ListWait = savedWait
        Environment.SetEnvironmentVariable("PATH", "")
        Dim interaction = New CommanderWindow(New SettingsStore(Path.Combine(scratch, "completion-window"), "SELFTEST-PC"))
        Dim historyBeforeCompletion = interaction.Commands.Lines.Count
        Environment.SetEnvironmentVariable("PATH", "")
        Dim completionFolder = Path.Combine(scratch, "completion-interaction")
        Directory.CreateDirectory(completionFolder)
        File.WriteAllText(Path.Combine(completionFolder, "Alpha.txt"), "x")
        File.WriteAllText(Path.Combine(completionFolder, "Alpine.txt"), "x")
        File.WriteAllText(Path.Combine(completionFolder, "Space name.txt"), "x")
        interaction.CompletionGrace = TimeSpan.FromSeconds(10)
        interaction.ActiveHost.View.Folder = completionFolder
        interaction.CommandLineWanted = True
        interaction.CommandLine.Text = ""
        interaction.CommandLineKey(Input.Key.Tab, Input.ModifierKeys.None)
        Check("completion:interaction-empty", interaction.CommandLine.Text = "Alpha.txt" AndAlso interaction.CommandLineWanted,
              "text=" & interaction.CommandLine.Text & " folder=" & interaction.ActiveHost.View.Folder)
        interaction.CommandLine.Text = "Al"
        interaction.CommandLine.CaretIndex = 2
        interaction.CommandLineKey(Input.Key.Tab, Input.ModifierKeys.None)
        Dim first = interaction.CommandLine.Text
        interaction.CommandLineKey(Input.Key.Tab, Input.ModifierKeys.None)
        Dim second = interaction.CommandLine.Text
        interaction.CommandLineKey(Input.Key.Space, Input.ModifierKeys.Control)
        Dim wrapped = interaction.CommandLine.Text
        interaction.CommandLine.Text = "run ""Space"
        interaction.CommandLine.CaretIndex = interaction.CommandLine.Text.Length
        interaction.CommandLineKey(Input.Key.Tab, Input.ModifierKeys.None)
        Check("completion:interaction-spaces", interaction.CommandLine.Text = "run ""Space name.txt""" AndAlso interaction.CommandLineWanted)
        interaction.CommandLine.Text = "missing"
        interaction.CommandLine.CaretIndex = 7
        interaction.CommandLineWanted = True
        interaction.CommandLineKey(Input.Key.Tab, Input.ModifierKeys.None)
        Dim tabNoMatch = interaction.CommandLine.Text = "missing" AndAlso interaction.CommandLineWanted
        interaction.CommandLineWanted = True
        interaction.CommandLine.Text = "missing"
        interaction.CommandLine.CaretIndex = 7
        interaction.CommandLineKey(Input.Key.Space, Input.ModifierKeys.Control)
        Check("completion:tab-cycle", first = "Alpha.txt" AndAlso second = "Alpine.txt" AndAlso wrapped = first)
        Check("completion:tab-no-match-keeps-line", tabNoMatch)
        Check("completion:ctrl-space-no-match-keeps-line", interaction.CommandLine.Text = "missing" AndAlso interaction.CommandLineWanted)
        Dim otherFolder = Path.Combine(scratch, "completion-other")
        Directory.CreateDirectory(otherFolder)
        File.WriteAllText(Path.Combine(otherFolder, "missing.txt"), "x")
        interaction.ActiveHost.View.Folder = otherFolder
        interaction.CommandLineKey(Input.Key.Space, Input.ModifierKeys.Control)
        Check("completion:folder-change", interaction.CommandLine.Text = "missing.txt" AndAlso interaction.CommandLineWanted)
        CheckLateCompletion(interaction)
        Check("completion:no-execute", interaction.Commands.Lines.Count = historyBeforeCompletion)
        interaction.Close()
        Environment.SetEnvironmentVariable("PATH", oldPath)
        Dim history As New CommandHistory()
        history.Add("one")
        history.Add("two")
        history.Add("one")
        Dim up1 = history.Step(True)
        Dim up2 = history.Step(True)
        Dim down = history.Step(False)
        Dim past = history.Step(False)
        Dim store As New SettingsStore(Path.Combine(scratch, "line-store"), "SELFTEST-PC")
        history.Save(store.SharedPart)
        Dim back As New CommandHistory()
        back.Load(store.SharedPart)
        Check("cmdline:history", history.Lines.SequenceEqual({"one", "two"}) AndAlso up1 = "one" AndAlso up2 = "two" AndAlso
                                 down = "one" AndAlso past = "" AndAlso back.Lines.SequenceEqual({"one", "two"}),
              String.Join("|", history.Lines) & " " & up1 & "/" & up2 & "/" & down & "/" & past)
        history.Add("7z x a.7z -psecret")
        history.Add("""C:\Program Files\7-Zip\7z.exe"" x a.7z -psecret")
        history.Add("tool --password=x")
        store.SharedPart.SetNode(CommandHistory.Setting, New System.Text.Json.Nodes.JsonArray("tool --password=x", "one"))
        back.Load(store.SharedPart)
        Check("cmdline:history-no-password", history.Lines.SequenceEqual({"one", "two"}) AndAlso back.Lines.SequenceEqual({"one"}) AndAlso
              Not store.SharedPart.GetNode(CommandHistory.Setting).ToJsonString().Contains("password"),
              String.Join("|", history.Lines) & " / " & String.Join("|", back.Lines))
    End Sub

    ' ---- the window -------------------------------------------------------------------------------

    Private Function Items() As List(Of PanelItem)
        Return New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("beta.txt", 300, New DateTime(2026, 3, 1), False),
            New PanelItem("Alpha.jpg", 100, New DateTime(2026, 1, 1), False),
            New PanelItem("zeta", 0, New DateTime(2026, 2, 1), True),
            New PanelItem("gamma.doc", 200, New DateTime(2026, 4, 1), False),
            New PanelItem("Archive", 0, New DateTime(2026, 5, 1), True),
            New PanelItem("alpha2.jpg", 5, New DateTime(2026, 6, 1), False)
        }
    End Function

    Private Sub Fill(host As PanelHost, folder As String)
        For Each i In Items()
            i.Marked = False
        Next
        host.View.Apply(New TimedReadResult(ReadOutcome.Shown, folder, New FolderReader.Result(folder, Items(), 0, TimeSpan.Zero)), Nothing)
    End Sub

    Private Function Shown(host As PanelHost) As String
        Return String.Join("|", host.View.List.Items.Select(Function(i) i.Name))
    End Function

    Private Sub CheckWindow(scratch As String)
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim store As New SettingsStore(Path.Combine(scratch, "keys-window"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store) With {.AltGrDown = Function() False, .QuickSearchLayoutChar = Function(key) Nothing}
        Dim left = w.LeftHost
        Dim folder = Path.Combine(scratch, "keys-folder")
        Fill(left, folder)
        Dim got As List(Of String) = Nothing
        w.Actions.Attach("files.copy", Sub(c) got = c.Items.Select(Function(i) i.Name).ToList())
        Dim copied As Integer = 0
        w.Actions.Attach("clip.copy", Sub(c) copied += 1)

        ' The F-key bar follows the scheme and the held modifiers; held keys have no label.
        Dim tcBar = w.FKeyLabels()
        w.UpdateFKeyBar(ModifierKeys.Shift)
        Dim shiftBar = w.FKeyLabels()
        w.UpdateFKeyBar(ModifierKeys.Alt)
        Dim altBar = w.FKeyLabels()
        Dim altHeld = w.FKeyBar.Children.OfType(Of Button)().Any(Function(b) TypeOf b.Tag Is CommanderAction AndAlso DirectCast(b.Tag, CommanderAction).IsHeld)
        w.UpdateFKeyBar(ModifierKeys.None)
        Check("fkeybar:total-commander", tcBar.SequenceEqual({"F2 Read again", "F3 View", "F4 Edit", "F5 Copy", "F6 Move", "F7 New folder", "F8 Delete", "Alt+F4 Exit"}) AndAlso
                                         shiftBar.Contains("Shift+F1 Column view menu") AndAlso shiftBar.Contains("Shift+F5 Copy here under a new name") AndAlso shiftBar.Contains("Shift+F8 Delete permanently") AndAlso
                                         altBar.Contains("Alt+F1 Drive of the left panel") AndAlso altBar.Contains("Alt+F7 Search files..") AndAlso altBar.Contains("Alt+F3 View in alternate viewer") AndAlso
                                         altBar.Contains("Alt+F4 Exit") AndAlso Not altHeld,
              String.Join(" | ", tcBar) & " // " & String.Join(" | ", shiftBar) & " // " & String.Join(" | ", altBar))
        ' A key whose action has no handler is greyed; every action on this bar is wired, so F3's is taken away here.
        Dim view = w.Actions.Find("file.view")
        Dim viewHandler = view.Handler
        view.Handler = Nothing
        w.UpdateFKeyBar(ModifierKeys.None, True)
        Dim greyed = w.FKeyBar.Children.OfType(Of Button)().First().IsEnabled AndAlso
                     Not w.FKeyBar.Children.OfType(Of Button)().ElementAt(1).IsEnabled
        view.Handler = viewHandler
        w.UpdateFKeyBar(ModifierKeys.None, True)
        Check("fkeybar:pending-greyed", greyed AndAlso w.FKeyBar.Children.OfType(Of Button)().ElementAt(1).IsEnabled)

        ' FILEDO-0830: closing a ContextMenu, a MenuBar submenu, or returning keyboard focus resyncs
        ' the F-key bar from the real modifier keys instead of leaving Ctrl/Alt labels stuck.
        Try
            w.UpdateFKeyBar(ModifierKeys.Control)
            Dim stuckCtrl = Not w.FKeyLabels().SequenceEqual(tcBar)
            Dim hotlistMenu = w.BuildHotlistMenu(left)
            hotlistMenu.PlacementTarget = left.View.List
            Dim ownerLinked = Window.GetWindow(left.View.List) Is w
            hotlistMenu.RaiseEvent(New RoutedEventArgs(ContextMenu.ClosedEvent))
            Dim afterHotlist = w.FKeyLabels().SequenceEqual(tcBar)

            w.UpdateFKeyBar(ModifierKeys.Alt)
            Dim historyMenu = w.BuildHistoryMenu(left)
            historyMenu.PlacementTarget = left.View.List
            historyMenu.RaiseEvent(New RoutedEventArgs(ContextMenu.ClosedEvent))
            Dim afterHistory = w.FKeyLabels().SequenceEqual(tcBar)

            ' Selection context menu opens at AbsolutePoint with no PlacementTarget.
            w.UpdateFKeyBar(ModifierKeys.Control)
            Dim noTargetMenu As New ContextMenu()
            noTargetMenu.RaiseEvent(New RoutedEventArgs(ContextMenu.ClosedEvent))
            Dim afterNoTarget = w.FKeyLabels().SequenceEqual(tcBar)

            ' Must reflect real held modifiers (not hardcoded ModifierKeys.None).
            w.FKeyModifiers = Function() ModifierKeys.Shift
            w.UpdateFKeyBar(ModifierKeys.Alt)
            hotlistMenu.RaiseEvent(New RoutedEventArgs(ContextMenu.ClosedEvent))
            Dim afterHeldShift = w.FKeyLabels().SequenceEqual(shiftBar)
            w.FKeyModifiers = Function() Keyboard.Modifiers

            w.UpdateFKeyBar(ModifierKeys.Alt)
            Dim topMenu = w.MenuBar.Items.OfType(Of MenuItem)().First()
            topMenu.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuClosedEvent))
            Dim afterMenuBar = w.FKeyLabels().SequenceEqual(tcBar)

            w.UpdateFKeyBar(ModifierKeys.Control)
            Dim focusArgs As New KeyboardFocusChangedEventArgs(Keyboard.PrimaryDevice, 0, w.CommandLine, left.View.List) With {
                .RoutedEvent = Keyboard.GotKeyboardFocusEvent
            }
            left.View.List.RaiseEvent(focusArgs)
            Dim afterFocus = w.FKeyLabels().SequenceEqual(tcBar)

            Check("fkeybar:resync-after-popup-close",
                  stuckCtrl AndAlso ownerLinked AndAlso afterHotlist AndAlso afterHistory AndAlso
                  afterNoTarget AndAlso afterHeldShift AndAlso afterMenuBar AndAlso afterFocus,
                  $"stuckCtrl={stuckCtrl} owner={ownerLinked} hotlist={afterHotlist} history={afterHistory} noTarget={afterNoTarget} shift={afterHeldShift} menuBar={afterMenuBar} focus={afterFocus}")
        Finally
            w.FKeyModifiers = Function() Keyboard.Modifiers
            w.UpdateFKeyBar(ModifierKeys.None, True)
        End Try

        ' Total Commander typing: the list filters and keeps the focus; F5 right after it acts on the cursor file.
        Check("typing:filter-on-typing", w.HandleTyped("g") AndAlso left.View.NameFilter = "g" AndAlso Shown(left) = "..|gamma.doc" AndAlso
                                         left.View.List.CursorItem.Name = "gamma.doc" AndAlso left.TypingStrip.Visibility = Visibility.Visible, Shown(left))
        Check("typing:f5-after-typing-cursor-file", w.HandleWindowKey(Key.F5, ModifierKeys.None) AndAlso got IsNot Nothing AndAlso got.SequenceEqual({"gamma.doc"}),
              If(got Is Nothing, "nothing ran", String.Join(",", got)))
        w.HandleTyped("q")
        Check("typing:key-matching-nothing-not-taken", left.View.NameFilter = "g")
        w.HandleWindowKey(Key.Escape, ModifierKeys.None)
        Check("typing:esc-clears", left.View.NameFilter = "" AndAlso left.View.List.Items.Count = 7 AndAlso left.TypingStrip.Visibility = Visibility.Collapsed)
        For Each i In left.View.List.Items
            i.Marked = i.Name = "Alpha.jpg" OrElse i.Name = "gamma.doc"
        Next
        w.HandleTyped("al")
        got = Nothing
        w.HandleWindowKey(Key.F5, ModifierKeys.None)
        Check("typing:f5-after-typing-marked-shown", got IsNot Nothing AndAlso got.SequenceEqual({"Alpha.jpg"}), If(got Is Nothing, "nothing ran", String.Join(",", got)))
        w.HandleWindowKey(Key.Back, ModifierKeys.None)
        Check("typing:backspace-shortens", left.View.NameFilter = "a", left.View.NameFilter)
        ' While the filter holds text a Shift+letter types; with it empty the Shift+letter command runs.
        w.Bindings.Mine("Shift+B") = "clip.copy"
        Dim typedShift = Not w.HandleWindowKey(Key.B, ModifierKeys.Shift) AndAlso copied = 0
        w.EndTyping()
        For Each i In left.View.List.Items
            i.Marked = False
        Next
        left.View.List.MoveCursor(1)
        Dim fired = w.HandleWindowKey(Key.B, ModifierKeys.Shift) AndAlso copied = 1
        Check("typing:shift-letter-only-when-empty", typedShift AndAlso fired, typedShift & "/" & fired)

        ' INPUT-CHORD item M: with a text field focused, Ctrl+C reaches no action; without, it runs.
        copied = 0
        Dim inField = Not w.RouteKey(Key.C, ModifierKeys.Control, True) AndAlso copied = 0
        Dim inList = w.RouteKey(Key.C, ModifierKeys.Control, False) AndAlso copied = 1
        Check("item-m:text-field-takes-every-key", inField AndAlso inList, inField & "/" & inList)

        ' Held keys show nowhere; Ctrl+1 now switches to column view 1 (FILEDO-1524).
        Dim before = left.View.List.CursorIndex
        Dim rows = w.CommandListRows(w.CurrentContext())
        Check("held:do-nothing-and-show-nowhere", w.HandleWindowKey(Key.D1, ModifierKeys.Control) AndAlso
                                                  left.IsColumnViewActive("folder-sizes") AndAlso
                                                  left.View.List.CursorIndex = before AndAlso rows.All(Function(r) Not r.Item1.IsHeld) AndAlso
                                                  w.Bindings.KeyText("view.quick") = "Ctrl+Q")

        ' The command list fits the selection.
        Dim onParent = ActionContext.ForSelection(folder, Items(), PanelItem.Parent())
        Dim fileItems = Items()
        Dim onFile = ActionContext.ForSelection(folder, fileItems, fileItems(1))
        Dim onFolder = ActionContext.ForSelection(folder, fileItems, fileItems(3))
        Dim idsOf = Function(c As ActionContext) w.CommandListRows(c).Select(Function(r) r.Item1.Id).ToList()
        Check("command-list:by-selection", idsOf(onParent).All(Function(id) w.Actions.Find(id).Target = ActionTarget.Panel) AndAlso
                                           idsOf(onFile).Contains("files.copy") AndAlso idsOf(onFile).Contains("file.open") AndAlso
                                           Not idsOf(onFile).Contains("nav.into") AndAlso idsOf(onFolder).Contains("nav.into") AndAlso
                                           idsOf(onFolder).Contains("files.copy") AndAlso Not idsOf(onFolder).Contains("file.open") AndAlso
                                           Not idsOf(onFile).Contains("app.commandList") AndAlso
                                           w.CommandListRows(onFile).First(Function(r) r.Item1.Id = "files.copy").Item3 = "F5")

        ' Jump: the cursor moves, the list is not filtered.
        w.SetTyping(TypingMode.Jump)
        w.HandleTyped("ga")
        Check("typing:jump", left.View.JumpText = "ga" AndAlso left.View.List.CursorItem.Name = "gamma.doc" AndAlso left.View.List.Items.Count = 7)
        w.EndTyping()
        w.SetTyping(TypingMode.FollowScheme)

        ' Menus: Total Commander's and Norton's hold the same actions.
        Dim tcMenus = w.MenuTops().Select(Function(m) CStr(m.Header)).ToList()
        Dim tcIds = w.MenuActionIds()
        w.SetScheme(KeyScheme.NortonDos)
        Dim ncMenus = w.MenuTops().Select(Function(m) CStr(m.Header)).ToList()
        Dim ncBar = w.FKeyLabels()
        Check("menus:per-scheme-same-actions", tcMenus.SequenceEqual({"_Files", "_Mark", "_Commands", "_Show", "Co_nfiguration"}) AndAlso
                                               ncMenus.SequenceEqual({"_Left", "_Files", "_Commands", "_Options", "Rig_ht"}) AndAlso
                                               tcIds.SetEquals(w.MenuActionIds()),
              String.Join(",", tcMenus) & " / " & String.Join(",", ncMenus))
        w.Bindings.F10Quits = True
        w.UpdateFKeyBar(ModifierKeys.None, True)
        Dim quitBar = w.FKeyLabels()
        w.Bindings.F10Quits = False
        w.UpdateFKeyBar(ModifierKeys.None, True)
        Check("fkeybar:norton", ncBar.Count = 9 AndAlso ncBar(0) = "F2 User menu" AndAlso ncBar(7) = "F9 Menu" AndAlso
                                ncBar(8) = "F10" AndAlso quitBar(8) = "F10 Exit", String.Join(" | ", ncBar) & " // " & quitBar(8))

        ' Norton: letters go to the command line; Alt+letter is the quick search; Esc leaves the line.
        Dim toLine = w.HandleTyped("d") AndAlso w.CommandLine.Text = "d" AndAlso w.CommandLineWanted AndAlso left.View.NameFilter = ""
        w.CommandLineKey(Key.Escape, ModifierKeys.None)
        Dim cleared = w.CommandLine.Text = "" AndAlso Not w.CommandLineWanted
        Check("typing:norton-letters-to-command-line", toLine AndAlso cleared, toLine & "/" & cleared)
        w.HandleWindowKey(Key.Z, ModifierKeys.Alt)
        Check("typing:norton-alt-letter-quick-search", left.View.JumpText = "z" AndAlso left.View.List.CursorItem.Name = "zeta",
              "jump=" & left.View.JumpText & " cursor=" & left.View.List.CursorItem?.Name & " active=" & (w.ActiveHost Is left) & " shown=" & Shown(left))
        w.EndTyping()
        w.HandleWindowKey(Key.F1, ModifierKeys.Control)
        Check("panels:norton-ctrl-f1-left-off", Not w.PanelShown(False) AndAlso left.Visibility = Visibility.Collapsed AndAlso
                                               w.RightHost.IsActivePanel AndAlso w.Divider.Visibility = Visibility.Collapsed AndAlso
                                               w.PanelsGrid.ColumnDefinitions(0).Width.Value = 0)
        w.HandleWindowKey(Key.F1, ModifierKeys.Control)
        w.SetActive(False)
        w.SetScheme(KeyScheme.TotalCommander)
        Check("schemes:switch-is-live", w.Bindings.Scheme = KeyScheme.TotalCommander AndAlso w.PanelShown(False) AndAlso
                                        w.FKeyLabels().Count = 8 AndAlso CStr(DirectCast(w.MenuBar.Items(0), MenuItem).Header) = "_Files")

        ' FILEDO-0805: Alt+D starts path editing in the active panel; the empty line shows its faint hint.
        Dim hintTextsOk = SharedPrefs.Languages.All(Function(lang)
                                                        Dim h = CommanderText.T("commandline.hint", lang)
                                                        Dim l = CommanderText.T("list.name", lang)
                                                        Return Not String.IsNullOrWhiteSpace(h) AndAlso h <> "commandline.hint" AndAlso h <> l
                                                    End Function) AndAlso
                          CommanderText.T("list.name", "en") = "File list" AndAlso
                          CommanderText.T("row.kind", "en") = "row"
        Dim hintShown = hintTextsOk AndAlso Not w.CommandHint.IsHitTestVisible AndAlso
                        w.CommandHint.Text = CommanderText.T("commandline.hint", "en") AndAlso
                        w.CommandHint.Visibility = Visibility.Visible
        w.HandleWindowKey(Key.D, ModifierKeys.Alt)
        Dim altD = w.ActiveHost.PathEditor.Visibility = Visibility.Visible
        w.ActiveHost.PathEditor.Visibility = Visibility.Collapsed
        w.CommandLine.Text = "d"
        Dim hintHidden = w.CommandHint.Visibility = Visibility.Collapsed
        w.CommandLine.Clear()
        Dim hintBack = w.CommandHint.Visibility = Visibility.Visible
        Check("keys:alt-d-begins-path-edit", altD)
        Check("cmdline:hint", hintShown AndAlso hintHidden AndAlso hintBack,
              "texts=" & hintTextsOk & " shown=" & hintShown & " hidden=" & hintHidden & " back=" & hintBack)

        ' FILEDO-0833: main-window F1 opens the main Help page directly without showing the overlay card.
        Dim openedSurface As String = Nothing
        w.HelpPageOpener = Sub(surface) openedSurface = surface
        Dim f1Handled = w.TriggerHelpKey()
        w.HelpPageOpener = Nothing
        Check("keys:f1-opens-main-help-directly", f1Handled AndAlso openedSurface = CommanderHelpContent.Main AndAlso
                                                  w.LabHelpCard.Visibility = Visibility.Collapsed,
              $"handled={f1Handled} surface={openedSurface} card={w.LabHelpCard.Visibility}")

        ' Group marks.
        Fill(left, folder)
        Dim list = left.View.List
        w.MarkMask(left, "*.jpg *.doc", True)
        Dim masked = String.Join("|", list.Items.Where(Function(i) i.Marked).Select(Function(i) i.Name))
        list.InvertMarks()
        Dim inverted = String.Join("|", list.Items.Where(Function(i) i.Marked).Select(Function(i) i.Name))
        list.RestoreMarks()
        Dim restored = String.Join("|", list.Items.Where(Function(i) i.Marked).Select(Function(i) i.Name))
        w.HandleWindowKey(Key.A, ModifierKeys.Control)
        Dim allMarked = list.MarkedCount = 6
        list.SetMarks(Function(i) True, False)
        list.MoveCursor(1)
        list.ToggleMark(1)
        list.MoveCursor(4)
        w.HandleWindowKey(Key.Space, ModifierKeys.Shift)
        Dim toCursor = list.MarkedCount = 4
        Check("marks:groups", masked = "Alpha.jpg|alpha2.jpg|gamma.doc" AndAlso inverted = "beta.txt" AndAlso restored = masked AndAlso
                              allMarked AndAlso toCursor, masked & " / " & inverted & " / " & restored & " / " & list.MarkedCount)

        ' Swap with tabs.
        w.LeftHost.State.Tabs.Clear()
        w.LeftHost.State.Tabs.Add(New PanelTab("C:\one"))
        w.RightHost.State.Tabs.Clear()
        w.RightHost.State.Tabs.AddRange({New PanelTab("C:\two"), New PanelTab("C:\three")})
        w.SwapPanels(True)
        Check("panels:swap-with-tabs", w.LeftHost.State.Tabs.Count = 2 AndAlso w.RightHost.State.Tabs(0).Folder = "C:\one" AndAlso
                                       w.LeftHost.TabStrip.Children.Count = 2)
        w.Close()
    End Sub

    ' FILEDO-1625: Esc returns focus to the active panel from every window part, Alt+F1/Alt+F2 drive
    ' menus support immediate letter jump (escaping _ in labels), and daily flows leave focus in place.
    Private Sub CheckFocusContinuityAndDriveJump(scratch As String)
        Dim savedLang = SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName)
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim dirA = Path.Combine(scratch, "focus-a")
        Dim dirB = Path.Combine(scratch, "focus-b")
        Dim subDir = Path.Combine(dirA, "sub")
        Directory.CreateDirectory(subDir)
        Directory.CreateDirectory(dirB)
        Dim sampleFile = Path.Combine(dirA, "sample.txt")
        File.WriteAllText(sampleFile, "hello")
        File.WriteAllText(Path.Combine(subDir, "nested.txt"), "nested")

        Dim store As New SettingsStore(Path.Combine(scratch, "focus-continuity"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store) With {.AltGrDown = Function() False, .QuickSearchLayoutChar = Function(key) Nothing}
        Dim savedQuery = DriveProbe.QueryForTest
        DriveProbe.QueryForTest = Function(e) True
        Try
            w.LeftHost.View.ReadFunc = Function(p, t) New FolderReader.Result(p, New List(Of PanelItem) From {
                PanelItem.Parent(),
                New PanelItem("sample.txt", 5, New DateTime(2026, 1, 1), False) With {.FullPath = sampleFile}
            }, 0, TimeSpan.Zero)
            w.RightHost.View.ReadFunc = Function(p, t) New FolderReader.Result(p, New List(Of PanelItem) From {
                PanelItem.Parent()
            }, 0, TimeSpan.Zero)
            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, dirA, New FolderReader.Result(dirA, New List(Of PanelItem) From {
                PanelItem.Parent(),
                New PanelItem("sample.txt", 5, New DateTime(2026, 1, 1), False) With {.FullPath = sampleFile}
            }, 0, TimeSpan.Zero)), "sample.txt")
            w.RightHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, dirB, New FolderReader.Result(dirB, New List(Of PanelItem) From {
                PanelItem.Parent()
            }, 0, TimeSpan.Zero)), Nothing)

            Dim escIssues As New List(Of String)()
            For Each rightActive In {False, True}
                w.SetActive(rightActive)
                Dim target = w.ActiveHost
                Dim side = If(rightActive, "right", "left")

                ' Command line Esc
                w.CommandLine.Text = "dir"
                w.CommandLineWanted = True
                w.LastFocusedHost = Nothing
                If Not w.CommandLineKey(Key.Escape, ModifierKeys.None) OrElse w.LastFocusedHost IsNot target OrElse w.CommandLineWanted OrElse w.CommandLine.Text.Length > 0 Then
                    escIssues.Add(side & ":cmdline")
                End If

                ' Quick filter Esc
                w.ArmFilter()
                w.HandleTyped("s")
                w.LastFocusedHost = Nothing
                If Not w.HandleWindowKey(Key.Escape, ModifierKeys.None) OrElse w.LastFocusedHost IsNot target OrElse target.View.NameFilter.Length > 0 Then
                    escIssues.Add(side & ":filter")
                End If

                ' Top / centre bar Esc
                w.LastFocusedHost = Nothing
                If Not w.BarKey(Key.Escape, ModifierKeys.None) OrElse w.LastFocusedHost IsNot target Then
                    escIssues.Add(side & ":bar")
                End If

                ' Tab strip Esc
                w.LastFocusedHost = Nothing
                If Not w.TabStripKey(Key.Escape, ModifierKeys.None) OrElse w.LastFocusedHost IsNot target Then
                    escIssues.Add(side & ":tabs")
                End If

                ' Corners Esc
                w.LastFocusedHost = Nothing
                If Not w.CornerKey(Key.Escape, ModifierKeys.None) OrElse w.LastFocusedHost IsNot target Then
                    escIssues.Add(side & ":corners")
                End If

                ' Drive bar Esc
                w.LastFocusedHost = Nothing
                If Not w.DriveBarKey(Key.Escape, ModifierKeys.None) OrElse w.LastFocusedHost IsNot target Then
                    escIssues.Add(side & ":drives")
                End If
            Next
            Check("focus:esc-returns-from-all-parts", escIssues.Count = 0, String.Join(", ", escIssues))

            ' Alt+F1 / Alt+F2 drive menu letter jump (flat and grouped) + underscore escaping + Esc return.
            Dim drives As New List(Of DriveEntry) From {
                New DriveEntry("C:\", DriveType.Fixed) With {.Ready = True, .Label = "System"},
                New DriveEntry("D:\", DriveType.Removable) With {.Ready = True, .Label = "MY_USB"}
            }
            Dim driveIssues As New List(Of String)()
            Dim savedHeight = w.PanelHeightOverrideForTest
            Try
                For Each mode In {Tuple.Create("flat", 2000.0), Tuple.Create("grouped", w.MenuItemRowHeight() * 4 + 8)}
                    w.PanelHeightOverrideForTest = mode.Item2
                    w.SetActive(True)
                    Dim dmLeft = w.BuildDriveMenu(w.LeftHost, drives)
                    Dim allHeaders As New List(Of String)()
                    Dim collectHeaders As Action(Of System.Collections.IEnumerable) = Nothing
                    collectHeaders = Sub(col As System.Collections.IEnumerable)
                                         For Each obj In col
                                             Dim mi = TryCast(obj, MenuItem)
                                             If mi Is Nothing Then Continue For
                                             If mi.HasItems Then
                                                 collectHeaders(mi.Items)
                                             ElseIf TypeOf mi.Header Is String Then
                                                 allHeaders.Add(CStr(mi.Header))
                                             End If
                                         Next
                                     End Sub
                    collectHeaders(dmLeft.Items)
                    If Not allHeaders.Any(Function(h) h.Contains("MY__USB")) Then driveIssues.Add(mode.Item1 & ":underscore-not-escaped")
                    w.LastFocusedHost = Nothing
                    Dim jumpedLeft = w.TryDriveMenuLetterJump(dmLeft, w.LeftHost, Key.D, ModifierKeys.None, drives)
                    If Not jumpedLeft OrElse w.LastFocusedHost IsNot w.LeftHost OrElse Not w.LeftHost.IsActivePanel OrElse
                       Not String.Equals(w.LeftHost.State.Current.Folder, "D:\", StringComparison.OrdinalIgnoreCase) Then
                        driveIssues.Add(mode.Item1 & ":jump-left")
                    End If

                    Dim dmRight = w.BuildDriveMenu(w.RightHost, drives)
                    w.LastFocusedHost = Nothing
                    Dim jumpedRight = w.TryDriveMenuLetterJump(dmRight, w.RightHost, Key.C, ModifierKeys.None, drives)
                    If Not jumpedRight OrElse w.LastFocusedHost IsNot w.RightHost OrElse Not w.RightHost.IsActivePanel OrElse
                       Not String.Equals(w.RightHost.State.Current.Folder, "C:\", StringComparison.OrdinalIgnoreCase) Then
                        driveIssues.Add(mode.Item1 & ":jump-right")
                    End If

                    w.LastFocusedHost = Nothing
                    If Not w.TryDriveMenuLetterJump(dmRight, w.RightHost, Key.Escape, ModifierKeys.None, drives) OrElse
                       w.LastFocusedHost IsNot w.ActiveHost Then
                        driveIssues.Add(mode.Item1 & ":esc")
                    End If
                Next
            Finally
                w.PanelHeightOverrideForTest = savedHeight
            End Try
            Check("focus:drive-menu-letter-jump", driveIssues.Count = 0, String.Join(", ", driveIssues))

            ' Daily flows: Ctrl+D hotlist, F3, F4, F5, F6, F7, F8 (deleteNow cancel), Alt+F7 search.
            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, dirA, New FolderReader.Result(dirA, New List(Of PanelItem) From {
                PanelItem.Parent(),
                New PanelItem("sample.txt", 5, New DateTime(2026, 1, 1), False) With {.FullPath = sampleFile}
            }, 0, TimeSpan.Zero)), "sample.txt")
            w.SetActive(False)
            Dim flowIssues As New List(Of String)()

            ' Ctrl+D hotlist click + hotkey entry 1
            w.AddToHotlist(dirB)
            Dim hm = w.BuildHotlistMenu(w.LeftHost)
            Dim firstEntry = hm.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) m.IsEnabled)
            w.LastFocusedHost = Nothing
            firstEntry?.RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
            If firstEntry Is Nothing OrElse w.LastFocusedHost IsNot w.LeftHost Then flowIssues.Add("hotlist-click")
            w.SetActive(True)
            w.LastFocusedHost = Nothing
            w.RunAction(w.Actions.Find("nav.hotlist.1"))
            If w.LastFocusedHost IsNot w.RightHost Then flowIssues.Add("hotlist-entry1")

            ' Restore sample.txt on LeftHost for F3/F4/F5/F6/F7/F8/Alt+F7
            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, dirA, New FolderReader.Result(dirA, New List(Of PanelItem) From {
                PanelItem.Parent(),
                New PanelItem("sample.txt", 5, New DateTime(2026, 1, 1), False) With {.FullPath = sampleFile}
            }, 0, TimeSpan.Zero)), "sample.txt")
            w.SetActive(False)

            w.ViewerLaunchOverride = Sub(plan) Return
            w.CopyPromptForTest = Function(t, l, d, sw, iw) Nothing
            w.NewFolderPromptForTest = Function(initial) Nothing
            w.DeleteConfirmForTest = Function(msg) False
            Try
                For Each actId In {"file.view", "file.edit", "files.copy", "files.move", "folder.new", "files.deleteNow"}
                    w.LastFocusedHost = Nothing
                    Dim ran = w.RunAction(w.Actions.Find(actId))
                    If Not ran OrElse w.LastFocusedHost IsNot w.LeftHost Then flowIssues.Add(actId)
                Next
            Finally
                w.ViewerLaunchOverride = Nothing
                w.CopyPromptForTest = Nothing
                w.NewFolderPromptForTest = Nothing
                w.DeleteConfirmForTest = Nothing
            End Try

            ' Alt+F7 search: jump to result + close returns focus
            Dim searchWin = w.OpenSearchWindow(apart:=False, showWindow:=False)
            w.LastFocusedHost = Nothing
            Dim jumped = w.JumpToSearchResult(sampleFile)
            If Not jumped OrElse w.LastFocusedHost IsNot w.LeftHost Then flowIssues.Add("search-jump")
            w.LastFocusedHost = Nothing
            searchWin.Close()
            If w.LastFocusedHost IsNot w.LeftHost Then flowIssues.Add("search-close")

            Check("focus:daily-flows-return", flowIssues.Count = 0, String.Join(", ", flowIssues))
        Finally
            DriveProbe.QueryForTest = savedQuery
            SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = savedLang
            w.Close()
        End Try
    End Sub

    ' FILEDO-1625: all 5 languages complete and EN/RU house-style audit across polished copy keys.
    Private Sub CheckEnRuCopyAudit()
        Dim missing = CommanderText.MissingTexts()
        Dim badStyle As New List(Of String)()
        Dim keys = {
            "act.panel.selectionMenu", "mask.mark", "mask.unmark", "workspace.replace", "workspace.deleteAsk",
            "act.mark.mask", "act.mark.unmask", "act.mark.invert", "act.mark.restore", "act.mark.all", "act.mark.none",
            "act.bar.focusSide", "act.view.centerBar", "act.filter.quick", "menu.group.panelsBars",
            "bars.name.center", "bars.diskManager", "bars.betweenPanels", "bars.dlg.resetCenterPrompt", "bars.centerResetDone",
            "run.cutoff", "run.busy", "run.nothingToUndo", "run.sameFolder",
            "gd.label.full", "gd.recv.note", "exch.dlg.title", "exch.folder.partial",
            "exch.folder.partial.one", "exch.folder.partial.more", "exch.folder.datesLost", "exch.folder.retry",
            "exch.folder.failed.show", "exch.folder.failed.title", "exch.folder.run.retry"
        }
        For Each k In keys
            For Each lang In SharedPrefs.Languages
                Dim txt = CommanderText.T(k, lang)
                If txt = k OrElse txt.Contains("...") OrElse txt.Contains(ChrW(&H2026)) OrElse
                   txt.Contains(ChrW(&H2013)) OrElse txt.Contains(ChrW(&H2014)) OrElse
                   txt.Contains("„„") OrElse txt.Contains(ChrW(&H201C) & ChrW(&H201C)) Then
                    badStyle.Add($"{lang}:{k}")
                End If
            Next
        Next
        Dim exactOk = CommanderText.T("act.mark.all", "ru") = "Отметить всё" AndAlso
                      CommanderText.T("act.filter.quick", "en") = "Quick filter" AndAlso
                      CommanderText.T("act.filter.quick", "ru") = "Быстрый фильтр" AndAlso
                      CommanderText.T("bars.diskManager", "en") = "Disk Manager" AndAlso
                      CommanderText.T("bars.diskManager", "ru") = "Диспетчер дисков" AndAlso
                      CommanderText.T("exch.dlg.title", "ru") = "Вход в свои устройства" AndAlso
                      CommanderText.T("workspace.replace", "ru").Contains("«{0}»") AndAlso
                      CommanderText.T("workspace.deleteAsk", "uk").Contains("«{0}»") AndAlso
                      CommanderText.T("gd.recv.note", "de").Contains(ChrW(&H201E) & "{2}" & ChrW(&H201C)) AndAlso
                      CommanderText.T("run.busy", "en").StartsWith("An operation is already running", StringComparison.Ordinal)
        Check("copy:en-ru-audit-and-five-languages", missing.Count = 0 AndAlso badStyle.Count = 0 AndAlso exactOk,
              $"missing={missing.Count} badStyle={String.Join(",", badStyle)} exact={exactOk}")
    End Sub
End Module
