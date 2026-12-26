Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text

' filedo_commander.exe --selftest rows of FILEDO-0437 ("m3keys:"): each released key reaches its action
' in its scheme, the owner's keys read from Total Commander, the keys of bar buttons, Shift+letter
' with the filter, the .bak copies as one run with one undo, and Ctrl+C refused as a user key. The
' window is never shown; programs are not started (FileDO runs on scratch files only).
Friend Module SelfTestM3Keys

    Private NotInheritable Class Recorder
        Implements IProgramLauncher
        Public ReadOnly Property Started As New List(Of ProcessStartInfo)()
        Public Function Start(info As ProcessStartInfo) As Process Implements IProgramLauncher.Start
            Started.Add(info)
            Return Nothing
        End Function
    End Class

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check("m3keys:" & name, ok, detail)
    End Sub

    Private Function Ids(map As KeyMap, chord As String) As String
        Dim a = map.Resolve(KeyChord.Parse(chord))
        Return If(a Is Nothing, "-", a.Id)
    End Function

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "m3keys")
        Directory.CreateDirectory(root)
        CheckSchemeKeys()
        CheckTakenOver(root)
        CheckRefusals()
        CheckWindow(root)
        CheckBakRun(root)
    End Sub

    Private Sub CheckSchemeKeys()
        Dim registry = ActionRegistry.Create()
        Dim tc As New KeyMap(registry)
        Dim nc As New KeyMap(registry, KeyScheme.NortonDos)
        Dim both = {"Shift+Alt+F11|bar.focusTop", "Shift+Alt+F12|bar.focusSide", "Ctrl+Shift+F5|file.shortcut",
                    "Ctrl+Alt+F1|bar.pinned.1", "Ctrl+Alt+F4|bar.pinned.4", "Ctrl+Alt+F12|bar.pinned.12", "Ctrl+Alt+F5|arc.pack",
                     "Ctrl+Shift+F6|window.partNext", "Ctrl+Shift+F7|window.partPrev"}
        Dim expected = both.Select(Function(e) "tc|" & e).Concat(both.Select(Function(e) "nc|" & e)).
            Concat({"tc|Alt+1|bar.category.1", "tc|Alt+5|bar.category.5", "tc|Alt+6|bar.menu", "nc|F2|menu.user"})
        Dim wrong = expected.Select(Function(e) e.Split("|"c)).Where(Function(f)
                                                                         Dim map = If(f(0) = "tc", tc, nc)
                                                                         Dim a = map.Resolve(KeyChord.Parse(f(1)))
                                                                         Return a Is Nothing OrElse a.Id <> f(2) OrElse a.IsHeld
                                                                     End Function).Select(Function(f) f(0) & " " & f(1)).ToList()
        Check("released-keys-per-scheme", wrong.Count = 0, String.Join(", ", wrong))
    End Sub

    ' A synthetic Total Commander: its key file, its user commands and two bars no button leads to.
    Private Sub CheckTakenOver(root As String)
        Dim folder = Path.Combine(root, "tc")
        Directory.CreateDirectory(folder)
        Dim write = Sub(name As String, lines As String())
                        File.WriteAllText(Path.Combine(folder, name), String.Join(vbCrLf, lines), Encoding.ASCII)
                    End Sub
        write("wincmd.ini", {"[Configuration]", "DarkMode=0", "[Buttonbar]", "Buttonbar=%COMMANDER_PATH%\default.bar",
                             "[Shortcuts]", "F2=cm_RenameOnly", "F3=cm_CopyFullNamesToClip", "F4=cm_CopyNamesToClip",
                             "F5=cm_SetAttrib", "F6=cM_eDiTpAtH", "F8=cm_NoSuchCommand",
                             "F9=cm_CreateShortcut", "S+F7=em_poisk", "S+B=em_bak", "S+H=em_hideonoff",
                             "S+OEM_-=em_|", "A+I=em_internet_url", "A+N=em_Notepad", "A+1=em_bar1", "A+6=em_Alternativ.bar",
                             "CAS+F=em_fix", "C+OEM_US`~=em_executor"})
        write("usercmd.ini", {"[em_fix]", "cmd=fix.cmd", "[em_executor]", "cmd=executor.exe", "[em_internet_url]", "cmd=openbar links.bar",
                              "[em_Alternativ.bar]", "cmd=openbar alt.bar"})
        write("default.bar", {"[Buttonbar]", "Buttoncount=7", "cmd1=cm_RenameOnly", "cmd2=cm_CopyFullNamesToClip",
                              "cmd3=cm_CopyNamesToClip", "cmd4=cm_SetAttrib", "cmd5=CM_EDITPATH",
                              "cmd6=cm_CreateShortcut", "cmd7=cm_NoSuchCommand"})
        write("links.bar", {"[Buttonbar]", "Buttoncount=1", "cmd1=notepad.exe", "menu1=Links"})
        write("alt.bar", {"[Buttonbar]", "Buttoncount=1", "cmd1=calc.exe", "menu1=Alternative"})
        write("category.bar", {"[Buttonbar]", "Buttoncount=0"})
        Dim importedFiles = SnapshotFiles(folder)

        Dim problem As String = Nothing
        Dim registry = ActionRegistry.Create()
        Dim invoked = 0
        For Each id In {"file.rename", "files.copyNames", "files.copyNamesOnly", "files.attributes", "path.edit", "file.shortcut"}
            registry.Attach(id, Sub(context) invoked += 1)
        Next
        Dim read = TcReader.Read(Path.Combine(folder, "wincmd.ini"), registry, problem)
        If read Is Nothing Then
            Check("tc-read", False, problem)
            Return
        End If
        Dim map As New KeyMap(registry)
        For Each k In read.Keys.Where(Function(r) r.Verdict = TcKeyVerdict.Taken)
            map.Mine(k.Chord) = k.ActionId
        Next
        Dim expected = {"F9|file.shortcut", "Shift+F7|find.everything", "Shift+B|files.bak", "Shift+H|files.hiddenToggle",
                        "Shift+Minus|bar.menu", "Alt+I|bar.menu", "Alt+N|file.notepad", "Alt+1|bar.category.1", "Alt+6|bar.menu"}
        Dim wrong = expected.Select(Function(e) e.Split("|"c)).Where(Function(f) Ids(map, f(0)) <> f(1)).
            Select(Function(f) f(0) & "=" & Ids(map, f(0))).ToList()
        Check("owner-keys-reach-actions", wrong.Count = 0, String.Join(", ", wrong))
        Dim aliasExpected = {"cm_RenameOnly|file.rename", "cm_CopyFullNamesToClip|files.copyNames",
                             "cm_CopyNamesToClip|files.copyNamesOnly", "cm_SetAttrib|files.attributes",
                             "cM_eDiTpAtH|path.edit", "cm_CreateShortcut|file.shortcut"}
        Dim aliasWrong = aliasExpected.Select(Function(e) e.Split("|"c)).Where(Function(f)
                                                                                 Dim row = read.Keys.SingleOrDefault(Function(k) String.Equals(k.TcCommand, f(0), StringComparison.OrdinalIgnoreCase))
                                                                                 Return row Is Nothing OrElse row.Verdict <> TcKeyVerdict.Taken OrElse row.ActionId <> f(1)
                                                                             End Function).Select(Function(f) f(0) & "=" & If(read.Keys.FirstOrDefault(Function(k) String.Equals(k.TcCommand, f(0), StringComparison.OrdinalIgnoreCase))?.ActionId, "-"))
        Check("mapped-alias-keys-exact-actions", Not aliasWrong.Any(), String.Join(", ", aliasWrong))
        Dim unknownKey = read.Keys.SingleOrDefault(Function(k) k.TcCommand = "cm_NoSuchCommand")
        Check("unknown-key-skipped-with-reason", unknownKey IsNot Nothing AndAlso unknownKey.Verdict = TcKeyVerdict.Dropped AndAlso
              unknownKey.Reason = "Commander has no such command", unknownKey?.Reason)
        Dim scripts = read.Keys.Where(Function(r) r.ActionId IsNot Nothing AndAlso r.ActionId.StartsWith(TcKeys.UserCommandPrefix, StringComparison.Ordinal)).ToList()
        Check("script-keys-taken", scripts.Count = 2 AndAlso scripts.All(Function(r) r.Verdict = TcKeyVerdict.Taken) AndAlso
              scripts.Any(Function(r) r.Chord = "Ctrl+Backquote"), String.Join(", ", scripts.Select(Function(r) r.Chord & " " & r.Verdict.ToString())))

        Dim bars = TcBarReader.Read(Path.Combine(folder, "wincmd.ini"), problem, exists:=Function(p) True)
        Dim imported = bars?.BarAt(BarPlace.Top)
        Dim barExpected = {"file.rename", "files.copyNames", "files.copyNamesOnly", "files.attributes", "path.edit", "file.shortcut"}
        Dim barIds = If(imported Is Nothing, New List(Of String)(), imported.Items.Select(Function(i) i.Run.Target).ToList())
        Check("mapped-alias-bar-actions-exact", barExpected.SequenceEqual(barIds), String.Join(",", barIds))
        Check("unknown-bar-command-skipped-with-reason", bars IsNot Nothing AndAlso bars.Dropped.Any(Function(d) d = "cm_NoSuchCommand - Commander has no such command"),
              If(bars Is Nothing, problem, String.Join(";", bars.Dropped)))
        Check("alias-import-does-not-invoke-actions", invoked = 0, invoked.ToString())
        Check("alias-import-leaves-fixture-files-unchanged", SameFiles(folder, importedFiles))
        ' No category bar in this one, so nothing to hang the keyed bars on: they come with a category bar.
        write("wincmd.ini", {"[Configuration]", "DarkMode=0", "[Buttonbar]", "Buttonbar=%COMMANDER_PATH%\default.bar",
                             "[Shortcuts]", "A+1=openbar category.bar", "A+I=em_internet_url", "A+6=em_Alternativ.bar"})
        bars = TcBarReader.Read(Path.Combine(folder, "wincmd.ini"), problem, exists:=Function(p) True)
        Dim category = bars?.Bars.FirstOrDefault(Function(b) b.Place = BarPlace.Category)
        Dim keyed = If(category Is Nothing, "", String.Join(",", category.Items.Where(Function(i) i.Type = BarItemType.SubBar).Select(Function(i) i.Key)))
        Check("bar-keys-read", keyed = "Alt+6,Alt+I" OrElse keyed = "Alt+I,Alt+6", keyed & " " & problem)
    End Sub

    Private Sub CheckRefusals()
        Dim registry = ActionRegistry.Create()
        Dim map As New KeyMap(registry)
        Dim copy = map.Assign("Ctrl+C", "panel.swap", True)
        Dim letter = map.Assign("B", "panel.swap", True)
        Dim shifted = map.Assign("Shift+B", "panel.swap")
        Dim home = map.Assign("Ctrl+C", "clip.copy")
        Check("ctrl-c-refused-with-reason", copy.Outcome = AssignOutcome.Refused AndAlso copy.Reason = "refuse.typing" AndAlso
              letter.Reason = "refuse.typing" AndAlso shifted.Outcome = AssignOutcome.Done AndAlso home.Outcome = AssignOutcome.Done AndAlso
              CommanderText.T(copy.Reason) <> copy.Reason AndAlso BarEdits.KeyRefusal("Ctrl+C") = "bars.refuse.typing" AndAlso
              BarEdits.KeyRefusal("Shift+B") Is Nothing, copy.Outcome.ToString() & " " & copy.Reason)
    End Sub

    Private Sub CheckWindow(root As String)
        Dim folder = Path.Combine(root, "panel")
        Dim other = Path.Combine(root, "other")
        Directory.CreateDirectory(folder)
        Directory.CreateDirectory(other)
        File.WriteAllText(Path.Combine(folder, "one.txt"), "1")
        File.WriteAllText(Path.Combine(folder, "two.txt"), "2")
        Dim store As New SettingsStore(Path.Combine(root, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store) With {.AltGrDown = Function() False}
        Try
            Dim plans As New List(Of RunPlan)()
            Dim launcher As New Recorder()
            Dim menus As New List(Of ContextMenu)()
            w.KeyRunPlan = Sub(build) plans.Add(build.Invoke())
            w.KeyLauncher = launcher
            w.KeyShowMenu = Sub(m) menus.Add(m)
            w.KeyHelper = Function(id) "C:\Helpers\" & id & ".exe"
            Dim left = w.LeftHost
            Show(left, folder)
            Show(w.RightHost, other)
            left.View.List.SetMarks(Function(i) Not i.IsParent, True)

            w.Bindings.Mine("Shift+B") = "files.bak"
            w.Bindings.Mine("Shift+H") = "files.hiddenToggle"
            w.Bindings.Mine("Shift+F7") = "find.everything"
            Dim bak = w.HandleWindowKey(Key.B, ModifierKeys.Shift) AndAlso plans.Count = 1 AndAlso plans(0).Kind = RunKind.Bak AndAlso
                      plans(0).Steps.Count = 2 AndAlso plans(0).Steps.All(Function(s) s(0) = "copy" AndAlso s(2) = s(1) & ".bak")
            Check("shift-b-one-plan-two-copies", bak, plans.Count.ToString())
            Dim hide = w.HandleWindowKey(Key.H, ModifierKeys.Shift) AndAlso plans.Count = 2 AndAlso plans(1).Steps.Single().Contains("+h")
            Check("shift-h-hides", hide, plans.Count.ToString())
            Dim found = w.HandleWindowKey(Key.F7, ModifierKeys.Shift) AndAlso launcher.Started.Count = 1 AndAlso
                        launcher.Started(0).ArgumentList.SequenceEqual({"-path", left.View.Folder})
            Check("shift-f7-everything", found, launcher.Started.Count.ToString())
            Dim made = w.HandleWindowKey(Key.F5, ModifierKeys.Control Or ModifierKeys.Shift)
            Dim link = Path.Combine(other, "one.lnk")
            Check("ctrl-shift-f5-shortcuts", made AndAlso File.Exists(link) AndAlso File.Exists(Path.Combine(other, "two.lnk")) AndAlso
                  String.Equals(ShellShortcut.TargetOf(link), Path.Combine(left.View.Folder, "one.txt"), StringComparison.OrdinalIgnoreCase))

            ' A filter that holds text takes Shift+B as a letter; the Norton scheme always does.
            plans.Clear()
            left.View.NameFilter = "o"
            Dim typed = Not w.HandleWindowKey(Key.B, ModifierKeys.Shift) AndAlso w.HandleTyped("n") AndAlso left.View.NameFilter = "on"
            w.EndTyping()
            w.Bindings.Scheme = KeyScheme.NortonDos
            Dim line = Not w.HandleWindowKey(Key.B, ModifierKeys.Shift)
            w.Bindings.Scheme = KeyScheme.TotalCommander
            Check("shift-letter-types", typed AndAlso line AndAlso plans.Count = 0, typed & "/" & line)

            ' A user command and a bar with keyed buttons: their keys run them, the numbers count buttons.
            w.BarSet.UserCommands.Add(New UserCommand() With {.Id = "em_fix", .Name = "Fix", .Program = "fix.cmd"})
            Dim bar = w.CurrentTopBar()
            bar.Items.Clear()
            Dim keyed = BarItem.Button(ButtonKind.Action, "files.bak")
            keyed.Key = "Ctrl+Shift+F11"
            Dim sub_ As New BarItem() With {.Type = BarItemType.SubBar, .Caption = "Links", .Key = "Alt+I"}
            sub_.Items.Add(BarItem.Button(ButtonKind.Action, "files.bak"))
            bar.Items.Add(keyed)
            bar.Items.Add(BarItem.Separator())
            bar.Items.Add(sub_)
            w.RefreshBars()
            w.Bindings.Mine("Ctrl+Shift+Alt+F") = TcKeys.UserCommandPrefix & "em_fix"
            w.Bindings.Mine("Alt+I") = "bar.menu"
            left.View.List.SetMarks(Function(i) Not i.IsParent, True)
            Check("user-command-has-action", Ids(w.Bindings, "Ctrl+Shift+Alt+F") = "user.em_fix" AndAlso
                  w.Actions.Find("user.em_fix").CanRun AndAlso w.Actions.Find("user.em_fix").Name() = "Fix")
            Dim byKey = w.HandleWindowKey(Key.F11, ModifierKeys.Control Or ModifierKeys.Shift) AndAlso plans.Count = 1
            Dim bySub = w.HandleWindowKey(Key.I, ModifierKeys.Alt) AndAlso menus.Count = 1 AndAlso menus(0).Items.Count = 1
            Check("bar-button-keys", byKey AndAlso bySub, byKey & "/" & bySub)
            w.RunAction(w.Actions.Find("bar.pinned.1"))
            w.RunAction(w.Actions.Find("bar.pinned.2"))
            w.RunAction(w.Actions.Find("bar.menu"))
            Check("pinned-numbers-and-bar-menu", plans.Count = 2 AndAlso menus.Count = 3 AndAlso menus(2).Items.Count > 0,
                  plans.Count & "/" & menus.Count)
        Finally
            w.Close()
        End Try
    End Sub

    ' The panel holds the folder's real files at once, without the reader's thread.
    Private Sub Show(host As PanelHost, folder As String)
        Dim items = New List(Of PanelItem) From {PanelItem.Parent()}
        items.AddRange(Directory.GetFiles(folder).Select(Function(f) New PanelItem(Path.GetFileName(f), 1, DateTime.Now, False)))
        host.View.Apply(New TimedReadResult(ReadOutcome.Shown, folder, New FolderReader.Result(folder, items, 0, TimeSpan.Zero)), Nothing)
    End Sub

    Private Function SnapshotFiles(folder As String) As Dictionary(Of String, Byte())
        Return Directory.GetFiles(folder).ToDictionary(Function(path) path, Function(path) File.ReadAllBytes(path), StringComparer.OrdinalIgnoreCase)
    End Function

    Private Function SameFiles(folder As String, before As Dictionary(Of String, Byte())) As Boolean
        Dim after = SnapshotFiles(folder)
        Return after.Count = before.Count AndAlso before.All(Function(pair)
                                                                 Dim bytes As Byte() = Nothing
                                                                 Return after.TryGetValue(pair.Key, bytes) AndAlso pair.Value.SequenceEqual(bytes)
                                                             End Function)
    End Function

    ' Shift+B's plan through the real filedo.exe: one run, two copies, one undo takes both back.
    Private Sub CheckBakRun(root As String)
        Dim exe = SelfTestRuns.FindCli()
        If exe Is Nothing Then
            Check("bak-filedo-found", False, "no filedo.exe: set FILEDO_CLI or put FileDO beside Commander")
            Return
        End If
        Dim folder = Path.Combine(root, "bak")
        Directory.CreateDirectory(folder)
        Dim files = {Path.Combine(folder, "a.txt"), Path.Combine(folder, "b.txt")}
        For Each f In files
            File.WriteAllText(f, "selftest")
        Next
        Dim store As New RunStore(Path.Combine(root, "store-bak"))
        Dim copied = SelfTestRuns.RunNow(RunPlanner.Bak(files), store, exe)
        Dim both = files.All(Function(f) File.Exists(f & ".bak"))
        Dim undone = SelfTestRuns.UndoLast(store, exe)
        Check("bak-one-run-one-undo", copied.State = "done" AndAlso copied.FileDoRun > 0 AndAlso both AndAlso store.All().Count = 2 AndAlso
              undone.Item2 IsNot Nothing AndAlso undone.Item2.State = "done" AndAlso
              files.All(Function(f) File.Exists(f) AndAlso Not File.Exists(f & ".bak")),
              copied.State & " run " & copied.FileDoRun & " " & copied.Message)
    End Sub
End Module
