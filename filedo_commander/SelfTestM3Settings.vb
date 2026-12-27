Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Threading
Imports System.Windows.Threading
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model

' The self-test rows of the M3 Settings pages (FILEDO-0438, run from SelfTestSettings.Run):
' Bars, User commands, Helper programs, My programs (twins, show/hide, missing pinned copy),
' Total Commander bars/user commands, search for "button bar", and export/import round-trip.
Friend Module SelfTestM3Settings

    Private ReadOnly NewPages As String() = {"bars", "user-commands", "helper-programs"}

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "m3-settings")
        Directory.CreateDirectory(root)
        Dim store As New SettingsStore(Path.Combine(root, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        w.ProgramsInline = True
        Dim host = CommanderSettings.KitHost(store)
        CommanderSettings.UseStore(store)
        Dim context As New SettingsContext With {.Host = host, .Window = Function() w}
        Try
            CheckPagesOpen(w)
            CheckSearch(w, context)
            CheckBarsPage(w, context, root)
            CheckUserCommandsPage(w, context, root)
            CheckHelperProgramsPage(w, context, root)
            CheckMyProgramsRows(w, context, root)
            CheckTotalCommanderPage(w, context, root)
            CheckExportImport(w, context)
        Finally
            SettingsPageBars.ResetTcReadForTest()
            SettingsPageUserCommands.ResetTcReadForTest()
            CommanderSettings.CloseForGood()
            Flush()
            w.Close()
        End Try
    End Sub

    Private Sub CheckPagesOpen(w As CommanderWindow)
        Dim opened As New List(Of String)()
        For Each id In NewPages
            Dim window = CommanderSettings.Open(w, id)
            Flush()
            If window IsNot Nothing AndAlso window.CurrentPageId = id Then opened.Add(id)
        Next
        Dim groupsOk = CommanderSettings.GroupOf("keys") = "keys-bars" AndAlso
                       CommanderSettings.GroupOf("bars") = "keys-bars" AndAlso
                       CommanderSettings.GroupOf("user-commands") = "keys-bars" AndAlso
                       CommanderSettings.GroupOf("helper-programs") = "programs"
        Check("m3set:pages-open", opened.Count = NewPages.Length AndAlso groupsOk,
              String.Join(",", opened) & " groups=" & groupsOk)
    End Sub

    Private Sub CheckSearch(w As CommanderWindow, context As SettingsContext)
        Dim barHits = CommanderSettings.FindRows(context, "button bar")
        Dim ucmdHits = CommanderSettings.FindRows(context, "usercmd.ini")
        Dim helperHits = CommanderSettings.FindRows(context, "Beyond Compare")
        Dim twinHits = CommanderSettings.FindRows(context, "contact sheet")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "ru"
        Dim ruBarHits = CommanderSettings.FindRows(context, "Панель кнопок")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"

        CommanderSettings.Open(w, "general")
        Flush()
        Dim firstTarget = If(barHits.Count > 0, barHits(0).Split("/"c), Array.Empty(Of String)())
        Dim win = If(firstTarget.Length = 2, CommanderSettings.Open(w, firstTarget(0), firstTarget(1)), Nothing)
        Flush()
        Check("m3set:search-button-bar",
              barHits.Count > 0 AndAlso barHits(0).StartsWith("bars/", StringComparison.Ordinal) AndAlso
              win IsNot Nothing AndAlso win.CurrentPageId = "bars" AndAlso
              ucmdHits.Any(Function(h) h.StartsWith("user-commands/", StringComparison.Ordinal)) AndAlso
              helperHits.Any(Function(h) h.StartsWith("helper-programs/", StringComparison.Ordinal)) AndAlso
              twinHits.Any(Function(h) h.StartsWith("my-programs/", StringComparison.Ordinal)) AndAlso
              ruBarHits.Any(Function(h) h.StartsWith("bars/", StringComparison.Ordinal)),
              $"bar={String.Join(",", barHits.Take(3))} ucmd={String.Join(",", ucmdHits.Take(2))} helper={String.Join(",", helperHits.Take(2))}")
    End Sub

    Private Sub CheckBarsPage(w As CommanderWindow, context As SettingsContext, root As String)
        Dim page = DirectCast(CommanderSettingsTransfer.Prepare(CommanderSettings.Entry("bars").Build(context)), SettingsPage)
        Dim rows = CommanderSettings.AllRows(page).ToList()
        Dim centerRow = rows.OfType(Of BoolSetting)().First(Function(r) r.Id = "center-bar")
        Dim iconsRow = rows.OfType(Of ChoiceSetting)().First(Function(r) r.Id = "bar-icons")

        Dim initiallyVisible = w.CenterBarShown AndAlso w.CenterBar.Visibility = Visibility.Visible
        centerRow.Write.Invoke(False)
        Dim hiddenAtOnce = Not w.CenterBarShown AndAlso w.CenterBar.Visibility = Visibility.Collapsed
        iconsRow.Write.Invoke("large")
        Dim largeAtOnce = w.LargeBarIcons
        Dim parts = CType(context.Host, IKitHost).Parts
        PageReset.Apply(page, PageReset.Plan(page, parts))
        Dim resetBack = w.CenterBarShown AndAlso w.CenterBar.Visibility = Visibility.Visible AndAlso Not w.LargeBarIcons
        Check("m3set:center-bar-live", initiallyVisible AndAlso hiddenAtOnce AndAlso largeAtOnce AndAlso resetBack,
              $"init={initiallyVisible} hidden={hiddenAtOnce} large={largeAtOnce} reset={resetBack}")

        Dim pane As New BarSettingsPane(context)
        Dim picked = pane.SelectBar("filedo")
        Dim beforeCount = pane.Entries.Count
        Dim firstItem = pane.Entries(0).Item
        Dim moved = pane.MoveSelected(1)
        Dim movedOk = moved AndAlso pane.SelectedBar.Items(1) Is firstItem
        Dim sep = pane.AddSeparator()
        Dim sub_ = pane.AddSubBar("Tools")
        Dim addedOk = sep IsNot Nothing AndAlso sub_ IsNot Nothing AndAlso pane.Entries.Count = beforeCount + 2
        Dim removed = pane.RemoveSelected()
        Dim removedOk = removed AndAlso pane.Entries.Count = beforeCount + 1
        ' Move back and remove the added separator so starter state stays tidy.
        pane.ItemsList.SelectedIndex = pane.Entries.ToList().FindIndex(Function(e) e.Item Is sep)
        pane.RemoveSelected()
        pane.ItemsList.SelectedIndex = pane.Entries.ToList().FindIndex(Function(e) e.Item Is firstItem)
        pane.MoveSelected(-1)
        Check("m3set:bars-pane-edit", picked AndAlso movedOk AndAlso addedOk AndAlso removedOk,
              $"picked={picked} moved={movedOk} added={addedOk} removed={removedOk}")

        ' Reset centre bar from BarSettingsPane restores starter center bar and selects it.
        Dim centerBar = w.BarSet.BarAt(BarPlace.Center)
        Dim centerBefore = StarterBars.CenterBar().Items.Count
        pane.SelectBar(centerBar.FileName)
        pane.AddSeparator()
        Dim mutatedCenter = w.BarSet.BarAt(BarPlace.Center).Items.Count = centerBefore + 1
        Dim centerResetOk = pane.ResetCenterBar()
        Dim centerAfter = pane.SelectedBar
        Check("m3set:bars-pane-reset-center",
              mutatedCenter AndAlso centerResetOk AndAlso centerAfter IsNot Nothing AndAlso
              centerAfter.FileName = "center" AndAlso centerAfter.Items.Count = centerBefore,
              $"mutated={mutatedCenter} reset={centerResetOk} sel={centerAfter?.FileName} n={If(centerAfter?.Items.Count, -1)}")

        ' Total Commander bar read / take in / undo from the Bars page.
        Dim tc = WriteTcFixture(root, "tc-bars-page")
        w.Store.PcPart.SetString(SettingsPageAdvanced.PointedTcSetting, tc)
        SettingsPageBars.ResetTcReadForTest()
        Dim preview = SettingsPageBars.ReadTcBars(context)
        Dim took = SettingsPageBars.TakeInTcBars(context)
        Dim hasTop = w.BarSet.BarAt(BarPlace.Top) IsNot Nothing
        Dim cmdsUntouched = w.BarSet.FindCommand("em_bak") Is Nothing
        Dim undone = SettingsPageBars.UndoTcBars(context)
        Dim backNoTop = w.BarSet.BarAt(BarPlace.Top) Is Nothing
        Check("m3set:bars-tc-read", preview.Any(Function(l) l.StartsWith("Bar ", StringComparison.Ordinal)) AndAlso
              took Is Nothing AndAlso hasTop AndAlso cmdsUntouched AndAlso undone AndAlso backNoTop,
              $"took={took} top={hasTop} cmdsUntouched={cmdsUntouched} undo={undone}/{backNoTop}")
    End Sub

    Private Sub CheckUserCommandsPage(w As CommanderWindow, context As SettingsContext, root As String)
        Dim page = TryCast(CommanderSettings.Entry("user-commands").Build(context), ListPage)
        Dim list = TryCast(page?.List, ListSpec(Of UserCommand))
        Dim draft As New DraftValues()
        Dim dlg = SettingsPageUserCommands.CommandDialog(w, Nothing, draft)
        ' Empty program refused.
        draft.SetValue("name", "Bad")
        draft.SetValue("program", "")
        Dim emptyRes = dlg.Save.Invoke(draft, CancellationToken.None).Result
        ' Password in parameters refused.
        draft.SetValue("program", "filedo.exe")
        draft.SetValue("params", "secure %P%N p:hunter2")
        Dim secretRes = dlg.Save.Invoke(draft, CancellationToken.None).Result
        ' Valid user command saved with TC placeholders, Queue mode, admin, per-file and kinds.
        draft.SetValue("name", "Pack photos")
        draft.SetValue("program", "C:\Tools\tool.exe")
        draft.SetValue("params", "%P%N %T %UL")
        draft.SetValue("folder", "C:\Work")
        draft.SetValue("mode", "queue")
        draft.SetValue("queue", "NAS")
        draft.SetValue("admin", True)
        draft.SetValue("perFile", True)
        draft.SetValue("kinds", "jpg png")
        Dim okRes = dlg.Save.Invoke(draft, CancellationToken.None).Result
        Dim rows = list.Load.Invoke(CancellationToken.None).Result
        Dim saved = rows.FirstOrDefault(Function(c) c.Name = "Pack photos")
        Dim savedOk = saved IsNot Nothing AndAlso saved.Program = "C:\Tools\tool.exe" AndAlso
                      saved.Parameters = "%P%N %T %UL" AndAlso saved.WorkingFolder = "C:\Work" AndAlso
                      saved.RunMode = ButtonRunMode.Queue AndAlso saved.Queue = "NAS" AndAlso
                      saved.RunAsAdmin AndAlso saved.PerFile AndAlso saved.FileKinds = "jpg png"
        Dim editErr = If(saved Is Nothing, "missing",
                         SettingsPageUserCommands.SaveCommand(w, saved.Id, "Pack photos 2", saved.Program, "%P%S", saved.WorkingFolder,
                                                              ButtonRunMode.Background, "", False, False, ""))
        Dim edited = w.BarSet.FindCommand(If(saved?.Id, ""))
        Dim editOk = editErr Is Nothing AndAlso edited IsNot Nothing AndAlso edited.Name = "Pack photos 2" AndAlso
                     edited.Parameters = "%P%S" AndAlso edited.RunMode = ButtonRunMode.Background
        Dim removed = saved IsNot Nothing AndAlso SettingsPageUserCommands.RemoveCommand(w, saved.Id) AndAlso
                      w.BarSet.FindCommand(saved.Id) Is Nothing
        Check("m3set:user-commands-crud", emptyRes IsNot DraftResult.Applied AndAlso secretRes IsNot DraftResult.Applied AndAlso
              okRes Is DraftResult.Applied AndAlso savedOk AndAlso editOk AndAlso removed,
              $"saved={savedOk} edit={editOk} removed={removed}")

        ' Total Commander user commands read / take in / undo.
        Dim tc = WriteTcFixture(root, "tc-ucmd-page")
        w.Store.PcPart.SetString(SettingsPageAdvanced.PointedTcSetting, tc)
        SettingsPageUserCommands.ResetTcReadForTest()
        Dim preview = SettingsPageUserCommands.ReadTcCommands(context)
        Dim took = SettingsPageUserCommands.TakeInTcCommands(context)
        Dim hasBak = w.BarSet.FindCommand("em_bak") IsNot Nothing AndAlso w.BarSet.BarAt(BarPlace.Top) Is Nothing
        Dim undone = SettingsPageUserCommands.UndoTcCommands(context)
        Dim gone = w.BarSet.FindCommand("em_bak") Is Nothing
        Check("m3set:user-commands-tc", preview.Any(Function(l) l.Contains("em_bak")) AndAlso took Is Nothing AndAlso
              hasBak AndAlso undone AndAlso gone, $"took={took} bak={hasBak} undo={undone}/{gone}")
    End Sub

    Private Sub CheckHelperProgramsPage(w As CommanderWindow, context As SettingsContext, root As String)
        Dim fakeTools = Path.Combine(root, "helpers")
        Directory.CreateDirectory(fakeTools)
        Dim fakeCompare = Path.Combine(fakeTools, "MyCompare.exe")
        Dim fakeEverything = Path.Combine(fakeTools, "MyEverything.exe")
        File.WriteAllText(fakeCompare, "")
        File.WriteAllText(fakeEverything, "")

        Dim page = DirectCast(CommanderSettings.Entry("helper-programs").Build(context), SettingsPage)
        Dim rows = CommanderSettings.AllRows(page).ToList()
        Dim compareRow = rows.OfType(Of PathSetting)().First(Function(r) r.Id = "helper-compare")
        Dim everythingRow = rows.OfType(Of PathSetting)().First(Function(r) r.Id = "helper-everything")
        Dim consoleRow = rows.OfType(Of ChoiceSetting)().First(Function(r) r.Id = "helper-console")
        Dim psRow = rows.OfType(Of ChoiceSetting)().First(Function(r) r.Id = "helper-powershell")

        compareRow.Write.Invoke(fakeCompare)
        everythingRow.Write.Invoke(fakeEverything)
        consoleRow.Write.Invoke("wt")
        psRow.Write.Invoke("pwsh")

        Dim helpersMenu = w.ResolvedHelperCommands(Function(exe, places) Nothing)
        Dim hasCompare = w.InstalledHelper("helper.bcompare") = fakeCompare AndAlso
                         helpersMenu.Any(Function(h) h.Id = "helper.bcompare" AndAlso h.Program = fakeCompare)
        Dim hasEverything = w.InstalledHelper("helper.everything") = fakeEverything AndAlso
                            helpersMenu.Any(Function(h) h.Id = "helper.everything" AndAlso h.Program = fakeEverything)
        Dim wtInfo = CommanderWindow.ConsoleStartInfo(CommanderWindow.ConsoleChoice(w.Store, False), False, root)
        Dim pwshInfo = CommanderWindow.ConsoleStartInfo(CommanderWindow.ConsoleChoice(w.Store, True), True, root)
        Dim consoleOk = wtInfo.FileName = "wt.exe" AndAlso wtInfo.Arguments.Contains(root) AndAlso pwshInfo.FileName = "pwsh.exe"

        ' Reset back to defaults.
        compareRow.Write.Invoke("")
        everythingRow.Write.Invoke("")
        consoleRow.Write.Invoke("cmd")
        psRow.Write.Invoke("powershell")
        Check("m3set:helper-programs", hasCompare AndAlso hasEverything AndAlso consoleOk,
              $"cmp={hasCompare} ev={hasEverything} con={consoleOk}")
    End Sub

    Private Sub CheckMyProgramsRows(w As CommanderWindow, context As SettingsContext, root As String)
        Dim fakeDir = Path.Combine(root, "fake-progs")
        Directory.CreateDirectory(fakeDir)
        Dim fmsExe = Path.Combine(fakeDir, "FastMediaSorter_LITE.exe")
        Dim cyrExe = Path.Combine(fakeDir, "CyrFlip.exe")
        File.WriteAllText(fmsExe, "")
        File.WriteAllText(cyrExe, "")
        Dim photosDir = Path.Combine(root, "photos")
        Directory.CreateDirectory(photosDir)
        Dim p1 = Path.Combine(photosDir, "a.jpg")
        Dim p2 = Path.Combine(photosDir, "b.jpg")
        File.WriteAllText(p1, "x")
        File.WriteAllText(p2, "y")
        Dim twoPhotos = ActionContext.ForSelection(photosDir, {New PanelItem("a.jpg", 1, DateTime.Now, False) With {.Marked = True},
                                                               New PanelItem("b.jpg", 1, DateTime.Now, False) With {.Marked = True}}, Nothing)

        Dim makeProbe = Function(verbs As String()) As ProbeResult
                            Dim pr As New ProbeResult With {.Answered = True, .CommandSet = "1.0"}
                            For Each v In verbs
                                pr.Verbs.Add(v)
                            Next
                            Return pr
                        End Function
        Dim fakeFactory As Func(Of FinderSources, ProgramFinder) =
            Function(sources)
                Dim fakeSources As New SyntheticSources(sources.Pinned, fakeDir)
                Return New ProgramFinder(fakeSources) With {
                    .Prober = Function(p)
                                  If p.EndsWith("FastMediaSorter_LITE.exe", StringComparison.OrdinalIgnoreCase) Then
                                      Return makeProbe({"open", "picture sheet", "picture compare", "settings open"})
                                  End If
                                  If p.EndsWith("CyrFlip.exe", StringComparison.OrdinalIgnoreCase) Then
                                      Return makeProbe({"picture sheet", "picture compare"})
                                  End If
                                  Return New ProbeResult()
                              End Function
                }
            End Function

        Dim savedFactory = w.ProgramFinderFactory
        Try
            w.ProgramFinderFactory = fakeFactory
            w.SearchProgramsAgain()

            ' 1. Twin provider choice switches right-click menu between FMS_Win and CyrFlip at once.
            Dim page1 = DirectCast(CommanderSettings.Entry("my-programs").Build(context), SettingsPage)
            Dim rows1 = CommanderSettings.AllRows(page1).ToList()
            Dim sheetRow = rows1.OfType(Of ChoiceSetting)().First(Function(r) r.Id = "twin-picture-sheet")
            Dim compareRow = rows1.OfType(Of ChoiceSetting)().First(Function(r) r.Id = "twin-picture-compare")
            Dim beforeIds = w.ProgramMenuItems(twoPhotos).Select(Function(m) m.ActionId).ToList()
            sheetRow.Write.Invoke("cyrflip")
            compareRow.Write.Invoke("cyrflip")
            Dim afterTwinIds = w.ProgramMenuItems(twoPhotos).Select(Function(m) m.ActionId).ToList()
            sheetRow.Write.Invoke("fms")
            compareRow.Write.Invoke("fms")

            ' 2. Show/hide switch hides FMS_Win from right-click menu, command list and bars, then restores.
            Dim showFms = rows1.OfType(Of BoolSetting)().First(Function(r) r.Id = "show-program-fms")
            showFms.Write.Invoke(False)
            Dim hiddenInMenu = Not w.ProgramMenuItems(twoPhotos).Any(Function(m) m.ProgramKey = "fms")
            Dim hiddenInCmds = Not w.CommandListRows(twoPhotos).Any(Function(r) r.Item1.Id.StartsWith("prog.fms.", StringComparison.Ordinal))
            showFms.Write.Invoke(True)
            Dim restoredInMenu = w.ProgramMenuItems(twoPhotos).Any(Function(m) m.ProgramKey = "fms")
            Check("m3set:my-programs-twins-and-show",
                  beforeIds.Contains("prog.fms.sheet") AndAlso Not beforeIds.Contains("prog.cyrflip.sheet") AndAlso
                  afterTwinIds.Contains("prog.cyrflip.sheet") AndAlso afterTwinIds.Contains("prog.cyrflip.compare") AndAlso
                  Not afterTwinIds.Contains("prog.fms.sheet") AndAlso
                  hiddenInMenu AndAlso hiddenInCmds AndAlso restoredInMenu,
                  $"before={String.Join(",", beforeIds)} after={String.Join(",", afterTwinIds)} hidden={hiddenInMenu}/{hiddenInCmds}")

            ' 3. Pointing My programs at a missing copy removes its functions from every menu while keeping the row editable.
            Dim fmsCopyRow = rows1.OfType(Of PathSetting)().First(Function(r) r.Id = "program-fms")
            Dim missingExe = Path.Combine(root, "does-not-exist", "FastMediaSorter_LITE.exe")
            fmsCopyRow.Write.Invoke(missingExe)
            Dim goneFromRightClick = Not w.ProgramMenuItems(twoPhotos).Any(Function(m) m.ProgramKey = "fms")
            Dim goneFromCmdList = Not w.CommandListRows(twoPhotos).Any(Function(r) r.Item1.Id.StartsWith("prog.fms.", StringComparison.Ordinal))
            Dim goneFromMainMenu = Not w.Actions.Find("prog.fms.open").CanRun AndAlso Not w.Actions.Find("prog.fms.sheet").CanRun
            Dim goneFromBars = Not w.BarActionAvailable("prog.fms.sheet")
            Dim pageAfterPin = DirectCast(CommanderSettings.Entry("my-programs").Build(context), SettingsPage)
            Dim rowsAfterPin = CommanderSettings.AllRows(pageAfterPin).ToList()
            Dim stillEditable = rowsAfterPin.OfType(Of PathSetting)().Any(Function(r) r.Id = "program-fms" AndAlso r.Read.Invoke() = missingExe)
            Dim noOwnSettings = Not rowsAfterPin.Any(Function(r) r.Id = "settings-of-fms")
            ' Clearing the pin restores auto-detection.
            rowsAfterPin.OfType(Of PathSetting)().First(Function(r) r.Id = "program-fms").Write.Invoke("")
            Dim restoredAfterClear = w.Actions.Find("prog.fms.sheet").CanRun
            Check("m3set:my-programs-missing-copy",
                  goneFromRightClick AndAlso goneFromCmdList AndAlso goneFromMainMenu AndAlso goneFromBars AndAlso
                  stillEditable AndAlso noOwnSettings AndAlso restoredAfterClear,
                  $"rc={goneFromRightClick} cmd={goneFromCmdList} menu={goneFromMainMenu} bar={goneFromBars} edit={stillEditable} clear={restoredAfterClear}")
        Finally
            w.ProgramFinderFactory = savedFactory
            w.PinProgram("fms", "")
            w.ApplyFoundPrograms(New List(Of FoundProgram)(), Nothing)
        End Try
    End Sub

    Private Sub CheckTotalCommanderPage(w As CommanderWindow, context As SettingsContext, root As String)
        Dim tc = WriteTcFixture(root, "tc-adv-page")
        w.Store.PcPart.SetString(SettingsPageAdvanced.PointedTcSetting, tc)
        Dim page = DirectCast(CommanderSettings.Entry("total-commander").Build(context), SettingsPage)
        Dim rowIds = CommanderSettings.AllRows(page).Select(Function(r) r.Id).ToList()
        Dim hasRows = rowIds.Contains("tc-bars-preview") AndAlso rowIds.Contains("tc-bars-take") AndAlso rowIds.Contains("tc-bars-undo")
        Dim read As TcBarSet = Nothing
        Dim preview = SettingsPageAdvanced.TcBarsPreview(w, read)
        Dim took = SettingsPageAdvanced.TakeInTcBars(w)
        Dim tookOk = took Is Nothing AndAlso w.BarSet.BarAt(BarPlace.Top) IsNot Nothing AndAlso w.BarSet.FindCommand("em_bak") IsNot Nothing
        Dim undone = SettingsPageAdvanced.UndoTcBars(w)
        Dim undoOk = undone AndAlso w.BarSet.BarAt(BarPlace.Top) Is Nothing AndAlso w.BarSet.FindCommand("em_bak") Is Nothing
        Check("m3set:tc-page-bars", hasRows AndAlso read IsNot Nothing AndAlso preview.Count > 0 AndAlso tookOk AndAlso undoOk,
              $"rows={hasRows} took={tookOk} undo={undoOk}")
    End Sub

    Private Sub CheckExportImport(w As CommanderWindow, context As SettingsContext)
        w.SetCenterBar(False)
        w.SetLargeBarIcons(True)
        w.SetOperationText(CommanderWindow.ConsoleHelperSetting, "wt")
        w.SetOperationText(CommanderWindow.PowerShellHelperSetting, "pwsh")
        w.SetOperationText(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, "cyrflip")
        w.SetProgramShown("doc2html", False)
        w.Store.PcPart.SetString(CommanderWindow.CompareHelperSetting, "C:\Local\BCompare.exe")
        SettingsPageUserCommands.SaveCommand(w, Nothing, "Exported cmd", "tool.exe", "%P%N", "", ButtonRunMode.Start, "", False, False, "")

        Dim exported = CommanderSettingsTransfer.ExportText(context)
        Dim excludesPcPath = Not exported.Contains("BCompare.exe", StringComparison.OrdinalIgnoreCase)

        ' Flip every value back before importing.
        w.SetCenterBar(True)
        w.SetLargeBarIcons(False)
        w.SetOperationText(CommanderWindow.ConsoleHelperSetting, "cmd")
        w.SetOperationText(CommanderWindow.PowerShellHelperSetting, "powershell")
        w.SetOperationText(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, "fms")
        w.SetProgramShown("doc2html", True)
        Dim added = w.BarSet.UserCommands.FirstOrDefault(Function(c) c.Name = "Exported cmd")
        If added IsNot Nothing Then SettingsPageUserCommands.RemoveCommand(w, added.Id)

        Dim imported = CommanderSettingsTransfer.ImportText(context, exported)
        w.LoadBars()
        Dim restored = Not imported.Failed AndAlso Not w.CenterBarShown AndAlso w.LargeBarIcons AndAlso
                       CommanderWindow.ConsoleChoice(w.Store, False) = "wt" AndAlso
                       CommanderWindow.ConsoleChoice(w.Store, True) = "pwsh" AndAlso
                       SettingsPagePrograms.TwinChoice(w, ProgramFinder.TwinSheet) = "cyrflip" AndAlso
                       Not w.IsProgramShown("doc2html") AndAlso
                       w.BarSet.UserCommands.Any(Function(c) c.Name = "Exported cmd")
        Check("m3set:export-import-m3", excludesPcPath AndAlso restored,
              $"excl={excludesPcPath} failed={imported.Failed} center={w.CenterBarShown} large={w.LargeBarIcons} con={CommanderWindow.ConsoleChoice(w.Store, False)} twin={SettingsPagePrograms.TwinChoice(w, ProgramFinder.TwinSheet)} showDoc={w.IsProgramShown("doc2html")}")
    End Sub

    Private Function WriteTcFixture(root As String, name As String) As String
        Dim tc = Path.Combine(root, name)
        Dim bars = Path.Combine(tc, "Bars")
        Directory.CreateDirectory(bars)
        File.WriteAllText(Path.Combine(tc, "wincmd.ini"), String.Join(vbCrLf,
            "[Configuration]", "DarkMode=0",
            "[Buttonbar]", "Buttonbar=%COMMANDER_PATH%\Bars\top.bar"), Encoding.UTF8)
        File.WriteAllText(Path.Combine(tc, "usercmd.ini"), String.Join(vbCrLf,
            "[em_bak]", "cmd=cmd.exe", "param=/c echo %P%N", "menu=Backup one"), Encoding.UTF8)
        File.WriteAllText(Path.Combine(bars, "top.bar"), String.Join(vbCrLf,
            "[Buttonbar]", "Buttoncount=2",
            "button1=", "cmd1=cm_Copy", "menu1=Copy",
            "button2=", "cmd2=em_bak", "menu2=Backup one"), Encoding.ASCII)
        Return tc
    End Function

    Private NotInheritable Class SyntheticSources
        Inherits FinderSources

        Private ReadOnly _folder As String

        Public Sub New(pinned As Dictionary(Of String, String), folder As String)
            Me.Pinned = New Dictionary(Of String, String)(pinned, StringComparer.OrdinalIgnoreCase)
            _folder = folder
        End Sub

        Public Overrides Function RunningPaths(exeName As String) As IEnumerable(Of String)
            Return Array.Empty(Of String)()
        End Function

        Public Overrides Function PathDirs() As IEnumerable(Of String)
            Return {_folder}
        End Function

        Public Overrides Function AppPath(exeName As String) As String
            Return Nothing
        End Function

        Public Overrides Function InstallRecordExe(productId As String) As String
            Return Nothing
        End Function

        Public Overrides Function RegisteredProgramRecords() As IEnumerable(Of RegisteredProgramRecord)
            Return Array.Empty(Of RegisteredProgramRecord)()
        End Function

        Public Overrides Function ApplicationsOpen(exeName As String) As String
            Return Nothing
        End Function

        Public Overrides Function StoreCopies(packageName As String, exeName As String) As IEnumerable(Of Tuple(Of String, String))
            Return Array.Empty(Of Tuple(Of String, String))()
        End Function

        Public Overrides Function UninstallEntries() As IEnumerable(Of String())
            Return Array.Empty(Of String())()
        End Function

        Public Overrides Function ExtraFolders(folderKey As String) As IEnumerable(Of String)
            Return Array.Empty(Of String)()
        End Function
    End Class

    Private Sub Flush()
        Dispatcher.CurrentDispatcher.Invoke(Sub()
                                            End Sub, DispatcherPriority.ContextIdle)
    End Sub

End Module
