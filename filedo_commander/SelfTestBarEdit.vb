Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' The bar editing part of filedo_commander.exe --selftest (FILEDO-0431): a dropped program becomes a
' button that survives a restart, files dropped on a button reach it, Pin adds a command-list action,
' the editor refuses Ctrl+C with its reason and hides the run-mode row for a window action, a Queue
' button on 300 items is one job, and buttons move and go by keyboard. Scratch folder only; a recording
' sink stands in for the job host.
Friend Module SelfTestBarEdit

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(folder As String)
        Directory.CreateDirectory(folder)
        Dim store As New SettingsStore(Path.Combine(folder, "settings"), "SELFTEST-PC")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim w As New CommanderWindow(store)
        Dim sink As New RecordingSink() With {.Folder = folder}
        w.JobSink = sink
        w.Runs = New RunStore(Path.Combine(folder, "store"))
        Try
            CheckDrop(w, store, folder)
            CheckLnkDrop(w, store, folder)
            CheckBarFileDrop(w, store, folder)
            CheckContextMenusAndMutations(w, store)
            CheckResetCenterBar(w, store)
            CheckCustomBarLifecycle(w, store)
            CheckDropMarkerAndEdgeInsert(w)
            CheckFilesOnButton(w, sink, folder)
            CheckPin(w, store)
            CheckEditor(w)
            CheckQueue300(w, sink, folder)
            CheckMoveRemove(w, store)
        Finally
            w.Close()
        End Try
    End Sub

    Private Function Reloaded(store As SettingsStore, fileName As String) As CommandBar
        Dim again As New BarLibrary(store.Folder)
        again.Load()
        Return again.Bars.FirstOrDefault(Function(b) b.FileName = fileName)
    End Function

    Private Sub CheckDrop(w As CommanderWindow, store As SettingsStore, folder As String)
        Dim tool = Path.Combine(folder, "My Tool.exe")
        File.WriteAllBytes(tool, {77, 90})
        Dim bar = w.CurrentTopBar()
        Dim added = w.AddDroppedToBar(bar, {tool, folder}, Nothing)
        Dim again = Reloaded(store, bar.FileName)
        Dim program = again?.Items.FirstOrDefault(Function(i) i.Run IsNot Nothing AndAlso i.Run.Target = tool)
        Dim folderButton = again?.Items.FirstOrDefault(Function(i) i.Run IsNot Nothing AndAlso i.Run.Kind = ButtonKind.Folder)
        Check("bars-edit:dropped-program-survives-restart", added = 2 AndAlso program IsNot Nothing AndAlso program.Run.Kind = ButtonKind.Program AndAlso
              program.DisplayName() = "My Tool" AndAlso program.Icon = tool AndAlso folderButton IsNot Nothing AndAlso
              w.TopBarItems.Children.OfType(Of Button)().Any(Function(b) DirectCast(b.Tag, BarItem).Run?.Target = tool),
              $"added={added} found={program IsNot Nothing}")
        Dim command = BarEdits.ButtonFromText("filedo hash --algo sha256")
        Check("bars-edit:dropped-command", command IsNot Nothing AndAlso command.Run.Kind = ButtonKind.FileDo AndAlso command.Run.Target = "hash" AndAlso
              command.Run.Parameters = "--algo sha256" AndAlso BarEdits.ButtonFromText("--bad") Is Nothing)
    End Sub

    Private Sub CheckLnkDrop(w As CommanderWindow, store As SettingsStore, folder As String)
        Dim lnkDir = Path.Combine(folder, "lnk")
        Directory.CreateDirectory(lnkDir)
        Dim workDir = Path.Combine(lnkDir, "work")
        Directory.CreateDirectory(workDir)
        Dim target = Path.Combine(lnkDir, "SampleApp.exe")
        File.WriteAllBytes(target, {77, 90})
        Dim iconFile = Path.Combine(lnkDir, "custom.ico")
        File.WriteAllBytes(iconFile, {0, 0, 1, 0})
        Dim lnkPath = Path.Combine(lnkDir, "Launch Sample.lnk")
        ShellShortcut.Create(lnkPath, target, "--flag ""val 1""", workDir, iconFile, 0)
        Dim bar = w.CurrentTopBar()
        Dim added = w.AddDroppedToBar(bar, {lnkPath}, Nothing)
        Dim again = Reloaded(store, bar.FileName)
        Dim resolved = again?.Items.FirstOrDefault(Function(i) i.Caption = "Launch Sample")
        Dim resolvedOk = added = 1 AndAlso resolved IsNot Nothing AndAlso
                         resolved.Run IsNot Nothing AndAlso resolved.Run.Kind = ButtonKind.Program AndAlso
                         String.Equals(resolved.Run.Target, target, StringComparison.OrdinalIgnoreCase) AndAlso
                         resolved.Run.Parameters = "--flag ""val 1""" AndAlso
                         String.Equals(resolved.Run.WorkingFolder, workDir, StringComparison.OrdinalIgnoreCase) AndAlso
                         String.Equals(resolved.Icon, iconFile, StringComparison.OrdinalIgnoreCase)

        Dim corrupt = Path.Combine(lnkDir, "Broken.lnk")
        File.WriteAllText(corrupt, "not a shortcut")
        Dim fallback = BarEdits.ButtonFromPath(corrupt)
        Dim fallbackOk = fallback IsNot Nothing AndAlso fallback.Run.Kind = ButtonKind.Program AndAlso
                         String.Equals(fallback.Run.Target, corrupt, StringComparison.OrdinalIgnoreCase) AndAlso
                         fallback.Caption = "Broken"

        Dim secretLnk = Path.Combine(lnkDir, "Secret.lnk")
        ShellShortcut.Create(secretLnk, target, "--password=hunter2", workDir)
        Dim stripped = BarEdits.ButtonFromPath(secretLnk)
        Dim strippedOk = stripped IsNot Nothing AndAlso stripped.Run.Parameters = "" AndAlso
                         String.Equals(stripped.Run.Target, target, StringComparison.OrdinalIgnoreCase)

        Check("bars-edit:lnk-resolves-and-falls-back", resolvedOk AndAlso fallbackOk AndAlso strippedOk,
              $"resolved={resolvedOk} fallback={fallbackOk} stripped={strippedOk}")
    End Sub

    Private Sub CheckBarFileDrop(w As CommanderWindow, store As SettingsStore, folder As String)
        Dim tcDir = Path.Combine(folder, "tc-drop")
        Directory.CreateDirectory(tcDir)
        Dim validBar = Path.Combine(tcDir, "MyTcBar.bar")
        File.WriteAllLines(validBar, {"[Buttonbar]", "Buttoncount=2", "cmd1=notepad.exe", "menu1=Notepad", "cmd2=calc.exe", "menu2=Calc"})
        Dim corruptBar = Path.Combine(tcDir, "Broken.bar")
        File.WriteAllText(corruptBar, "not a bar file")

        Dim top = w.CurrentTopBar()
        Dim beforeCount = top.Items.Count
        Dim addedSub = w.AddDroppedToBar(top, {validBar}, Nothing)
        Dim reloadedTop = Reloaded(store, top.FileName)
        Dim subItem = reloadedTop?.Items.FirstOrDefault(Function(i) i.Type = BarItemType.SubBar AndAlso i.Caption = "MyTcBar")
        Dim rawOnTop = reloadedTop IsNot Nothing AndAlso reloadedTop.Items.Any(Function(i) i.Run IsNot Nothing AndAlso
                                                                                String.Equals(i.Run.Target, validBar, StringComparison.OrdinalIgnoreCase))

        Dim emptyBar = w.CreateTopBar("Empty Bar")
        Dim addedInline = If(emptyBar Is Nothing, 0, w.AddDroppedToBar(emptyBar, {validBar}, Nothing))
        Dim reloadedEmpty = If(emptyBar Is Nothing, Nothing, Reloaded(store, emptyBar.FileName))
        Dim inlineOk = addedInline = 2 AndAlso reloadedEmpty IsNot Nothing AndAlso reloadedEmpty.Items.Count = 2 AndAlso
                       reloadedEmpty.Items.All(Function(i) i.Type = BarItemType.Button AndAlso i.Run.Kind = ButtonKind.Program)

        w.ActiveHost.InfoText.Text = ""
        Dim addedBad = w.AddDroppedToBar(top, {corruptBar}, Nothing)
        Dim badOk = addedBad = 0 AndAlso w.ActiveHost.InfoText.Text.Length > 0 AndAlso
                    Not top.Items.Any(Function(i) i.Run IsNot Nothing AndAlso
                                      String.Equals(i.Run.Target, corruptBar, StringComparison.OrdinalIgnoreCase))
        If emptyBar IsNot Nothing Then w.DeleteBar(emptyBar)
        w.SelectBar(1)
        Check("bars-edit:bar-file-drop", addedSub = 1 AndAlso subItem IsNot Nothing AndAlso subItem.Items.Count = 2 AndAlso
              Not rawOnTop AndAlso inlineOk AndAlso badOk,
              $"sub={addedSub} inline={inlineOk} bad={badOk} before={beforeCount}")
    End Sub

    Private Sub CheckContextMenusAndMutations(w As CommanderWindow, store As SettingsStore)
        Dim bar = w.CurrentTopBar()
        Dim first = bar.Items.First(Function(i) i.Type = BarItemType.Button)
        first.Key = "Ctrl+Shift+F12"
        Dim btnMenu = w.BuildBarButtonMenu(bar, first)
        Dim btnTags = btnMenu.Items.OfType(Of MenuItem)().Select(Function(m) CStr(m.Tag)).ToList()
        Dim expectedBtn = {"bars.btnMenu.edit", "bars.btnMenu.moveLeft", "bars.btnMenu.moveRight",
                           "bars.btnMenu.insertSep", "bars.btnMenu.duplicate", "bars.btnMenu.remove",
                           "bars.menu.newBar", "bars.menu.renameBar", "bars.menu.deleteBar"}
        Dim btnIconsOk = btnMenu.Items.OfType(Of MenuItem)().All(Function(m) m.Icon IsNot Nothing)

        Dim emptyMenu = w.BuildBarEmptyMenu(bar)
        Dim emptyTags = emptyMenu.Items.OfType(Of MenuItem)().Select(Function(m) CStr(m.Tag)).ToList()
        Dim emptyIconsOk = emptyMenu.Items.OfType(Of MenuItem)().All(Function(m) m.Icon IsNot Nothing)
        Dim hasAlwaysImport = emptyTags.Contains("bars.menu.importTc") AndAlso
                              emptyTags.Contains("bars.menu.newBar") AndAlso
                              emptyTags.Contains("bars.menu.renameBar") AndAlso
                              emptyTags.Contains("bars.menu.deleteBar")

        Dim sep = w.InsertSeparatorBefore(first)
        Dim sepAt = bar.Items.IndexOf(sep)
        Dim firstAfterSep = bar.Items.IndexOf(first)
        Dim dup = w.DuplicateBarItem(first)
        Dim afterEdit = Reloaded(store, bar.FileName)
        Dim dupPersisted = dup IsNot Nothing AndAlso dup.Key = "" AndAlso
                           afterEdit IsNot Nothing AndAlso afterEdit.Items.Count = bar.Items.Count AndAlso
                           afterEdit.Items(sepAt).Type = BarItemType.Separator
        If dup IsNot Nothing Then w.RemoveBarItem(dup)
        If sep IsNot Nothing Then w.RemoveBarItem(sep)
        first.Key = ""

        Dim textsOk = BarTexts.Missing().Count = 0
        Check("bars-edit:context-menus-and-mutations",
              expectedBtn.All(Function(t) btnTags.Contains(t)) AndAlso btnIconsOk AndAlso
              hasAlwaysImport AndAlso emptyIconsOk AndAlso sepAt >= 0 AndAlso firstAfterSep = sepAt + 1 AndAlso
              dupPersisted AndAlso textsOk,
              $"btnIcons={btnIconsOk} import={hasAlwaysImport} emptyIcons={emptyIconsOk} dup={dupPersisted} textsOk={textsOk}")
    End Sub

    Private Sub CheckResetCenterBar(w As CommanderWindow, store As SettingsStore)
        Dim center = w.BarSet.BarAt(BarPlace.Center)
        Dim centerBtn = center?.Items.FirstOrDefault(Function(i) i.Type = BarItemType.Button)
        Dim emptyMenu = w.BuildBarEmptyMenu(center)
        Dim btnMenu = w.BuildBarButtonMenu(center, centerBtn)
        Dim emptyReset = emptyMenu.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) "bars.menu.resetCenter".Equals(m.Tag))
        Dim btnReset = btnMenu.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) "bars.menu.resetCenter".Equals(m.Tag))
        Dim menusOk = emptyReset IsNot Nothing AndAlso emptyReset.Icon IsNot Nothing AndAlso
                      btnReset IsNot Nothing AndAlso btnReset.Icon IsNot Nothing

        Dim tcVert As New CommandBar() With {.FileName = "tc-vertical", .Place = BarPlace.Center, .Caption = "TC Vertical"}
        tcVert.Items.Add(BarItem.Button(ButtonKind.Action, "files.copy"))
        tcVert.Items.Add(BarItem.Button(ButtonKind.Action, "files.move"))
        Dim centerPath = Path.Combine(w.BarSet.BarsFolder, "center.json")
        Dim tcPath = Path.Combine(w.BarSet.BarsFolder, "tc-vertical.json")
        If File.Exists(centerPath) Then File.Delete(centerPath)
        w.BarSet.SaveBar(tcVert)
        w.LoadBars()
        Dim replacedBefore = w.BarSet.BarAt(BarPlace.Center)?.FileName = "tc-vertical" AndAlso File.Exists(tcPath)

        Dim resetOk = w.ResetCenterBar()
        Dim expectedCount = StarterBars.CenterBar().Items.Count
        Dim afterReset = w.BarSet.BarAt(BarPlace.Center)
        Dim diskReset = afterReset IsNot Nothing AndAlso afterReset.FileName = "center" AndAlso
                        afterReset.Items.Count = expectedCount AndAlso
                        File.Exists(centerPath) AndAlso Not File.Exists(tcPath)
        Check("bars-edit:reset-center-bar", menusOk AndAlso replacedBefore AndAlso resetOk AndAlso diskReset,
              $"menus={menusOk} replaced={replacedBefore} reset={resetOk} disk={diskReset}")
    End Sub

    Private Sub CheckCustomBarLifecycle(w As CommanderWindow, store As SettingsStore)
        Dim created = w.CreateTopBar("Custom Tools")
        Dim createdFile = If(created?.FileName, "")
        Dim createdOk = created IsNot Nothing AndAlso w.CurrentTopBar() Is created AndAlso
                        Reloaded(store, createdFile) IsNot Nothing AndAlso
                        w.BarMenuItems().Any(Function(m) Automation.AutomationProperties.GetName(m) = "Custom Tools")

        Dim renamedOk = created IsNot Nothing AndAlso w.RenameBar(created, "Renamed Tools") AndAlso
                        created.Caption = "Renamed Tools" AndAlso created.TextKey = "" AndAlso
                        w.BarMenuItems().Any(Function(m) Automation.AutomationProperties.GetName(m) = "Renamed Tools")

        Dim centerRefused = Not w.DeleteBar(w.BarSet.BarAt(BarPlace.Center))
        Dim deletedOk = created IsNot Nothing AndAlso w.DeleteBar(created) AndAlso
                        Reloaded(store, createdFile) Is Nothing AndAlso
                        Not w.BarMenuItems().Any(Function(m) Automation.AutomationProperties.GetName(m) = "Renamed Tools")

        Dim extras = New List(Of CommandBar)()
        While w.BarSet.Bars.Where(Function(b) b.Place <> BarPlace.Center).Count() > 1
            Dim victim = w.BarSet.Bars.Last(Function(b) b.Place <> BarPlace.Center)
            extras.Add(victim)
            w.DeleteBar(victim)
        End While
        Dim lastRefused = Not w.CanDeleteBar(w.CurrentTopBar()) AndAlso Not w.DeleteBar(w.CurrentTopBar())
        For Each b In extras
            w.BarSet.SaveBar(b)
            w.BarSet.Bars.Add(b)
        Next
        w.ShowCategory(1)

        Check("bars-edit:custom-bar-lifecycle", createdOk AndAlso renamedOk AndAlso centerRefused AndAlso deletedOk AndAlso lastRefused,
              $"created={createdOk} renamed={renamedOk} centerRefused={centerRefused} deleted={deletedOk} lastRefused={lastRefused}")
    End Sub

    Private Sub CheckDropMarkerAndEdgeInsert(w As CommanderWindow)
        Dim insertEdge = BarEdits.ShouldInsertDroppedFiles({"a.exe"}, True, True, False, True)
        Dim insertShift = BarEdits.ShouldInsertDroppedFiles({"a.exe"}, True, False, True, True)
        Dim insertEmpty = BarEdits.ShouldInsertDroppedFiles({"a.exe"}, False, False, False, True)
        Dim insertBar = BarEdits.ShouldInsertDroppedFiles({"x.bar"}, True, False, False, True)
        Dim runCenter = Not BarEdits.ShouldInsertDroppedFiles({"a.exe"}, True, False, False, True)

        Dim hRects As New List(Of Tuple(Of Integer, Rect)) From {
            Tuple.Create(0, New Rect(0, 0, 40, 28)),
            Tuple.Create(1, New Rect(44, 0, 40, 28))}
        Dim leftEdge = BarEdits.ResolveDropSlot(hRects, New Point(2, 14), False, 2, 120, 30)
        Dim center = BarEdits.ResolveDropSlot(hRects, New Point(20, 14), False, 2, 120, 30)
        Dim rightEdge = BarEdits.ResolveDropSlot(hRects, New Point(38, 14), False, 2, 120, 30)
        Dim gap = BarEdits.ResolveDropSlot(hRects, New Point(42, 14), False, 2, 120, 30)

        Dim vRects As New List(Of Tuple(Of Integer, Rect)) From {
            Tuple.Create(0, New Rect(0, 0, 32, 32)),
            Tuple.Create(1, New Rect(0, 36, 32, 32))}
        Dim vBottom = BarEdits.ResolveDropSlot(vRects, New Point(16, 66), True, 2, 32, 100)

        w.ShowBarDropMarker(w.TopBarItems, leftEdge, False)
        Dim shown = w.DropMarkerVisible AndAlso w.DropMarkerPanel Is w.TopBarItems AndAlso w.DropMarkerIndex = 0
        w.HideBarDropMarker()
        Dim hidden = Not w.DropMarkerVisible AndAlso w.DropMarkerPanel Is Nothing AndAlso w.DropMarkerIndex = -1

        Check("bars-edit:drop-marker-and-edge-insert",
              insertEdge AndAlso insertShift AndAlso insertEmpty AndAlso insertBar AndAlso runCenter AndAlso
              leftEdge.InsertIndex = 0 AndAlso leftEdge.OnEdge AndAlso
              Not center.OnEdge AndAlso
              rightEdge.InsertIndex = 1 AndAlso rightEdge.OnEdge AndAlso
              gap.InsertIndex = 1 AndAlso Not gap.OnButton AndAlso
              vBottom.InsertIndex = 2 AndAlso vBottom.OnEdge AndAlso
              shown AndAlso hidden,
              $"left={leftEdge.InsertIndex} right={rightEdge.InsertIndex} gap={gap.InsertIndex} v={vBottom.InsertIndex} shown={shown} hidden={hidden}")
    End Sub

    Private Sub CheckFilesOnButton(w As CommanderWindow, sink As RecordingSink, folder As String)
        Dim files = {Path.Combine(folder, "a b.txt"), Path.Combine(folder, "c.txt")}
        Dim line = BarEdits.WithFiles("/open", files)
        Dim programOk = line = "/open """ & files(0) & """ " & files(1) AndAlso
                        CommanderWindow.AcceptsFiles(New ButtonRun() With {.Kind = ButtonKind.Program}) AndAlso
                        Not CommanderWindow.AcceptsFiles(New ButtonRun() With {.Kind = ButtonKind.Folder})
        Dim run As New ButtonRun() With {.Kind = ButtonKind.FileDo, .Target = "hash"}
        Dim job = w.BarJob(run, files, JobPlace.Start)
        Dim before = sink.Requests.Count
        Dim answer As JobAnswer = Nothing
        w.SubmitJob(job.Item1, job.Item2, answer, job.Item3)
        Dim got = sink.Requests.Skip(before).ToList()
        Dim listFile = If(got.Count = 1, got(0).Handed(got(0).Handed.IndexOf("--items-from") + 1), "")
        Check("bars-edit:files-on-button-reach-it", programOk AndAlso got.Count = 1 AndAlso got(0).Handed(0) = "hash" AndAlso
              File.Exists(listFile) AndAlso File.ReadAllLines(listFile).SequenceEqual(files), line)
    End Sub

    Private Sub CheckPin(w As CommanderWindow, store As SettingsStore)
        Dim bar = w.BarSet.BarAt(BarPlace.Category, 3)
        Dim pinned = w.PinAction("mark.invert", bar)
        Dim again = Reloaded(store, bar.FileName)
        Check("bars-edit:pin-adds-action", pinned AndAlso again IsNot Nothing AndAlso
              again.Items.Any(Function(i) i.Run IsNot Nothing AndAlso i.Run.Kind = ButtonKind.Action AndAlso i.Run.Target = "mark.invert"))
    End Sub

    Private Sub CheckEditor(w As CommanderWindow)
        Dim action = BarItem.Button(ButtonKind.Action, "view.centerBar")
        Dim editor = w.MakeButtonEditor(action)
        editor.KeyBox.Text = "Ctrl+C"
        Dim refused = Not editor.Validate()
        Dim reason = editor.KeyReason.Text
        editor.KeyBox.Text = "Ctrl+Shift+F11"
        Dim accepted = editor.Validate()
        Check("bars-edit:ctrl-c-refused-with-reason", refused AndAlso reason = CommanderText.T("bars.refuse.typing") AndAlso accepted AndAlso
              BarEdits.KeyRefusal("Shift+Insert") = "bars.refuse.typing" AndAlso BarEdits.KeyRefusal("F1") = "refuse.fixed" AndAlso
              BarEdits.KeyRefusal("") Is Nothing, reason)
        Dim fileDo = BarItem.Button(ButtonKind.FileDo, "hash")
        Dim fileDoEditor = w.MakeButtonEditor(fileDo)
        fileDoEditor.RunModeBox.SelectedIndex = CInt(ButtonRunMode.Queue)
        fileDoEditor.QueueBox.Text = "nas"
        fileDoEditor.KeyBox.Text = "alt+shift+h"
        fileDoEditor.Apply()
        editor.Close()
        fileDoEditor.Close()
        Check("bars-edit:run-mode-row-only-for-jobs", editor.RunModeRow.Visibility = Visibility.Collapsed AndAlso
              fileDoEditor.RunModeRow.Visibility = Visibility.Visible AndAlso fileDo.Run.RunMode = ButtonRunMode.Queue AndAlso
              fileDo.Run.Queue = "nas" AndAlso fileDo.Key.Length > 0 AndAlso fileDo.Chord IsNot Nothing AndAlso fileDo.Chord.TriggerKey = Key.H, fileDo.Key)
    End Sub

    Private Sub CheckQueue300(w As CommanderWindow, sink As RecordingSink, folder As String)
        Dim many = Enumerable.Range(0, 300).Select(Function(i) Path.Combine(folder, "src", "f" & i.ToString("D3", Globalization.CultureInfo.InvariantCulture))).ToList()
        Dim run As New ButtonRun() With {.Kind = ButtonKind.FileDo, .Target = "hash", .Parameters = "--algo sha256",
                                         .RunMode = ButtonRunMode.Queue, .Queue = "nas"}
        Dim job = w.BarJob(run, many)
        Dim before = sink.Requests.Count
        Dim answer As JobAnswer = Nothing
        Dim record = w.SubmitJob(job.Item1, job.Item2, answer, job.Item3)
        Dim got = sink.Requests.Skip(before).ToList()
        Dim listFile = If(got.Count = 1, got(0).Handed(got(0).Handed.IndexOf("--items-from") + 1), "")
        Dim lines = If(File.Exists(listFile), File.ReadAllLines(listFile), Array.Empty(Of String)())
        Check("bars-edit:queue-300-one-job", got.Count = 1 AndAlso got(0).Place = JobPlace.Queue AndAlso got(0).QueueName = "nas" AndAlso
              got(0).Handed.Take(3).SequenceEqual({"hash", "--algo", "sha256"}) AndAlso lines.SequenceEqual(many) AndAlso
              record IsNot Nothing AndAlso record.Items = 300, $"requests={got.Count} lines={lines.Length}")
    End Sub

    Private Sub CheckMoveRemove(w As CommanderWindow, store As SettingsStore)
        Dim bar = w.CurrentTopBar()
        Dim first = bar.Items.First(Function(i) i.Type = BarItemType.Button)
        Dim at = bar.Items.IndexOf(first)
        Dim moved = w.MoveBarItem(first, 1)
        Dim afterMove = Reloaded(store, bar.FileName)
        Dim movedOk = moved AndAlso bar.Items.IndexOf(first) = at + 1 AndAlso afterMove IsNot Nothing AndAlso
                      afterMove.Items(at + 1).DisplayName() = first.DisplayName()
        Dim count = bar.Items.Count
        Dim removed = w.RemoveBarItem(first)
        Dim afterRemove = Reloaded(store, bar.FileName)
        Check("bars-edit:move-and-remove", movedOk AndAlso removed AndAlso afterRemove IsNot Nothing AndAlso afterRemove.Items.Count = count - 1 AndAlso
              BarEdits.MoveItem(New List(Of BarItem)(), 0, 1) = False, $"moved={movedOk} removed={removed}")
    End Sub
End Module
