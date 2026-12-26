Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes

' FILEDO-0711 (M4 P08): Self-tests for the working list virtual panel tab.
' Runs without showing a window and keeps every file inside the provided scratch folder.
Friend Module SelfTestWorkingList

    Public Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "working-list")
        Dim settingsDir = Path.Combine(root, "settings")
        Dim dirA = Path.Combine(root, "folder-a")
        Dim dirB = Path.Combine(root, "folder-b")
        Dim subB = Path.Combine(dirB, "sub")
        Dim dest = Path.Combine(root, "dest")
        Directory.CreateDirectory(dirA)
        Directory.CreateDirectory(subB)
        Directory.CreateDirectory(dest)

        Dim fileA1 = Path.Combine(dirA, "alpha.txt")
        Dim fileA2 = Path.Combine(dirA, "shared.txt")
        Dim fileB1 = Path.Combine(dirB, "shared.txt")
        Dim missingFile = Path.Combine(dirB, "gone.txt")
        File.WriteAllText(fileA1, "alpha")
        File.WriteAllText(fileA2, "from-a")
        File.WriteAllText(fileB1, "from-b-longer")

        CheckSchemeAndHelpers()
        CheckAddRemoveAndMissing(fileA1, fileA2, fileB1, subB, missingFile)
        CheckPersistenceRoundTrip(settingsDir, root, fileA1, fileB1, subB, missingFile)
        CheckTabAndWindowPanelsRoundTrip()
        CheckSingleJobPlans(fileA1, fileA2, fileB1, subB, dest, root)
        CheckSelectionAndKeyBinding(settingsDir, dirA, fileA1, fileA2, fileB1)
    End Sub

    Private Sub CheckSchemeAndHelpers()
        Dim place = WorkingListStore.PlaceFor("My Finds")
        Check("wl:scheme-roundtrip", WorkingListStore.IsWorkingListPath(place) AndAlso
                                     Not WorkingListStore.IsWorkingListPath("C:\Windows") AndAlso
                                     WorkingListStore.NameOfPlace(place) = "My Finds" AndAlso
                                     WorkingListStore.PlaceFor(place) = place, place)
        Dim safe = WorkingListStore.SafeFileName("A:B/C*D?""<E>|F")
        Check("wl:safe-file-name", Not safe.Any(Function(ch) Path.GetInvalidFileNameChars().Contains(ch) OrElse ch = ":"c) AndAlso
                                   safe.Length > 0, safe)
        Dim unique = WorkingListStore.UniqueName("Search", {"Search", "search 2"})
        Check("wl:unique-name", String.Equals(unique, "Search 3", StringComparison.OrdinalIgnoreCase), unique)
    End Sub

    Private Sub CheckAddRemoveAndMissing(fileA1 As String, fileA2 As String, fileB1 As String, subB As String, missingFile As String)
        Dim wl As New WorkingList("Multi")
        Dim added = wl.AddPaths({fileA1, fileA1.ToUpperInvariant(), fileA2, fileB1, subB, missingFile, "", WorkingListStore.PlaceFor("Other")})
        Check("wl:add-dedup-multifolder", added = 5 AndAlso wl.Count = 5, "added=" & added & " count=" & wl.Count)
        Check("wl:contains-case-insensitive", wl.ContainsPath(fileA1.ToLowerInvariant()) AndAlso wl.ContainsPath(subB & "\"))

        Dim items = wl.BuildItems()
        Dim a1Item = items.FirstOrDefault(Function(i) String.Equals(i.FullPath, fileA1, StringComparison.OrdinalIgnoreCase))
        Dim subItem = items.FirstOrDefault(Function(i) String.Equals(i.FullPath, subB, StringComparison.OrdinalIgnoreCase))
        Dim goneItem = items.FirstOrDefault(Function(i) String.Equals(i.FullPath, missingFile, StringComparison.OrdinalIgnoreCase))
        Check("wl:build-items-metadata", items.Count = 5 AndAlso
                                         a1Item IsNot Nothing AndAlso Not a1Item.IsMissing AndAlso Not a1Item.IsFolder AndAlso a1Item.Size = 5 AndAlso
                                         subItem IsNot Nothing AndAlso subItem.IsFolder AndAlso Not subItem.IsMissing AndAlso
                                         goneItem IsNot Nothing AndAlso goneItem.IsMissing, "items=" & items.Count)

        Dim parentOfA1 = WorkingList.ParentFolderOf(a1Item)
        Dim parentOfGone = WorkingList.ParentFolderOf(goneItem)
        Check("wl:parent-folder-of", String.Equals(parentOfA1, Path.GetDirectoryName(fileA1), StringComparison.OrdinalIgnoreCase) AndAlso
                                     String.Equals(parentOfGone, Path.GetDirectoryName(missingFile), StringComparison.OrdinalIgnoreCase) AndAlso
                                     WorkingList.ParentFolderOf(WorkingListStore.PlaceFor("X")) Is Nothing)

        ' IdentityKey keeps two items with the same Name from different folders distinct.
        Dim sharedItems = items.Where(Function(i) String.Equals(i.Name, "shared.txt", StringComparison.OrdinalIgnoreCase)).ToList()
        Check("wl:distinct-identity-keys", sharedItems.Count = 2 AndAlso
                                           Not String.Equals(sharedItems(0).IdentityKey, sharedItems(1).IdentityKey, StringComparison.OrdinalIgnoreCase))

        ' Removing from working list never deletes files on disk.
        Dim removed = wl.RemovePath(fileA1)
        Check("wl:remove-keeps-file-on-disk", removed AndAlso wl.Count = 4 AndAlso Not wl.ContainsPath(fileA1) AndAlso File.Exists(fileA1))

        ' ActionContext.Paths returns real full paths across multiple folders.
        Dim ctx = ActionContext.ForSelection(wl.Place, sharedItems, sharedItems(0))
        ctx.Items = sharedItems
        Check("wl:action-context-full-paths", ctx.Paths.Count = 2 AndAlso
                                              ctx.Paths.Contains(fileA2, StringComparer.OrdinalIgnoreCase) AndAlso
                                              ctx.Paths.Contains(fileB1, StringComparer.OrdinalIgnoreCase),
              String.Join("|", ctx.Paths))
    End Sub

    Private Sub CheckPersistenceRoundTrip(settingsDir As String, root As String, fileA1 As String, fileB1 As String, subB As String, missingFile As String)
        Dim store As New WorkingListStore(settingsDir)
        Dim wl As New WorkingList("Saved Picks")
        wl.AddPaths({fileA1, fileB1, subB, missingFile})
        Dim savedPath = store.Save(wl)
        Dim expectedDir = Path.Combine(settingsDir, WorkingListStore.FolderName)
        Check("wl:save-named-in-settings", File.Exists(savedPath) AndAlso
                                           String.Equals(Path.GetDirectoryName(savedPath), expectedDir, StringComparison.OrdinalIgnoreCase), savedPath)

        Dim json = TryCast(JsonNode.Parse(File.ReadAllText(savedPath)), JsonObject)
        Check("wl:saved-readable-json", json IsNot Nothing AndAlso
                                        json("schemaVersion") IsNot Nothing AndAlso
                                        json("paths") IsNot Nothing AndAlso
                                        TryCast(json("paths"), JsonArray).Count = 4)

        ' Reload with a fresh store instance (simulates restart).
        Dim freshStore As New WorkingListStore(settingsDir)
        Dim listed = freshStore.ListSaved()
        Dim reloaded = freshStore.LoadNamed("Saved Picks")
        Check("wl:reload-named-roundtrip", listed.Contains("Saved Picks") AndAlso
                                           reloaded IsNot Nothing AndAlso
                                           reloaded.Count = 4 AndAlso
                                           reloaded.ContainsPath(fileA1) AndAlso
                                           reloaded.ContainsPath(subB),
              String.Join(",", listed))

        ' Custom user-chosen path round-trip.
        Dim customFile = Path.Combine(root, "custom-list.json")
        store.Save(wl, customFile)
        Dim fromCustom = freshStore.LoadFrom(customFile)
        Check("wl:reload-custom-path", File.Exists(customFile) AndAlso
                                       fromCustom IsNot Nothing AndAlso
                                       fromCustom.Count = 4 AndAlso
                                       String.Equals(fromCustom.SavedPath, Path.GetFullPath(customFile), StringComparison.OrdinalIgnoreCase))

        ' Delete saved list.
        Dim deleted = freshStore.DeleteSaved("Saved Picks")
        Check("wl:delete-saved", deleted AndAlso Not File.Exists(savedPath))
    End Sub

    Private Sub CheckTabAndWindowPanelsRoundTrip()
        Dim place = WorkingListStore.PlaceFor("Project Finds")
        Dim tab As New PanelTab(place, True)
        Dim json = tab.ToJson()
        Dim restored = PanelTab.FromJson(json)
        Check("wl:panel-tab-roundtrip", restored IsNot Nothing AndAlso
                                        String.Equals(restored.Folder, place, StringComparison.Ordinal) AndAlso
                                        restored.Locked AndAlso
                                        restored.Caption() = "Project Finds",
              If(restored Is Nothing, "nothing", restored.Folder & " / " & restored.Caption()))

        Dim panels As New WindowPanels()
        panels.Left.Tabs.Add(New PanelTab(place))
        panels.Left.ActiveTab = 0
        Dim panelsBack = WindowPanels.FromJson(panels.ToJson(), 50)
        Check("wl:window-panels-roundtrip", panelsBack.Left.Tabs.Count = 1 AndAlso
                                            WorkingListStore.IsWorkingListPath(panelsBack.Left.Tabs(0).Folder) AndAlso
                                            WorkingListStore.NameOfPlace(panelsBack.Left.Tabs(0).Folder) = "Project Finds")
    End Sub

    Private Sub CheckSingleJobPlans(fileA1 As String, fileA2 As String, fileB1 As String, subB As String, dest As String, root As String)
        Dim sources = {fileA1, fileA2, fileB1, subB}

        Dim copy = WorkingListJobs.CopyPlan(sources, dest)
        Check("wl:plan-copy-single-job", copy.Kind = RunKind.Copy AndAlso copy.Sources.Count = 4 AndAlso
                                         copy.Destination = dest AndAlso copy.Steps.Count = 4,
              "steps=" & copy.Steps.Count)

        ' FILEDO-0751: the tree pass-through keeps same-named files from
        ' different folders apart and makes the tree folders first.
        Dim tree = WorkingListJobs.CopyPlan(sources, dest, True, root)
        Dim treeDirA2 = Path.GetDirectoryName(RunPlanner.CopyTarget(tree, fileA2))
        Check("wl:plan-copy-keep-tree", tree.KeepTree AndAlso tree.BaseRoot = root AndAlso
                                        RunPlanner.CopyTarget(tree, fileA2) <> RunPlanner.CopyTarget(tree, fileB1) AndAlso
                                        tree.Steps.Count > 4 AndAlso
                                        tree.Steps.Any(Function(s) s(0) = "copy" AndAlso s(2) = treeDirA2),
              "steps=" & tree.Steps.Count)

        Dim move = WorkingListJobs.MovePlan(sources, dest)
        Check("wl:plan-move-single-job", move.Kind = RunKind.Move AndAlso move.Sources.Count = 4 AndAlso
                                         move.Steps.Count = 1 AndAlso move.Steps(0)(0) = "move" AndAlso
                                         move.Steps(0).Contains(fileA1) AndAlso move.Steps(0).Contains(fileB1),
              "steps=" & move.Steps.Count)

        Dim delBin = WorkingListJobs.DeletePlan(sources, False)
        Dim delPerm = WorkingListJobs.DeletePlan(sources, True)
        Check("wl:plan-delete-single-job", delBin.Kind = RunKind.Delete AndAlso delBin.Sources.Count = 4 AndAlso
                                           delBin.Steps.Count = 1 AndAlso Not delBin.Steps(0).Contains("--permanent") AndAlso
                                           delPerm.Kind = RunKind.DeleteNow AndAlso delPerm.Steps(0).Contains("--permanent"))

        Dim zipPath = Path.Combine(root, "packed.zip")
        Dim pack = WorkingListJobs.PackPlan(sources, zipPath, False)
        Check("wl:plan-pack-single-job", pack.Kind = RunKind.Pack AndAlso pack.Sources.Count = 4 AndAlso pack.Steps.Count >= 1)

        Dim listFile = Path.Combine(root, "items.txt")
        Dim hashCmd = WorkingListJobs.HashCommand(sources, listFile)
        Dim secCmd = WorkingListJobs.SecureCommand(sources, listFile)
        Check("wl:plan-hash-secure-single-job", hashCmd IsNot Nothing AndAlso hashCmd.Contains("--items-from") AndAlso
                                                secCmd IsNot Nothing AndAlso secCmd.Contains("--items-from"))

        Check("wl:resolve-folder-guards", CommanderWindow.ResolveFolder(WorkingListStore.PlaceFor("X"), "relative") Is Nothing AndAlso
                                          String.Equals(CommanderWindow.ResolveFolder(WorkingListStore.PlaceFor("X"), dest), Path.GetFullPath(dest), StringComparison.OrdinalIgnoreCase))
    End Sub

    Private Sub CheckSelectionAndKeyBinding(settingsDir As String, dirA As String, fileA1 As String, fileA2 As String, fileB1 As String)
        Dim registry = ActionRegistry.Create()
        Dim actionDef = registry.Find("view.selectedOnly")
        Check("wl:selected-only-action-m1", actionDef IsNot Nothing AndAlso actionDef.Milestone = 1,
              If(actionDef Is Nothing, "missing", actionDef.Id & " m=" & actionDef.Milestone))

        Dim store As New SettingsStore(settingsDir, "WL-TEST-PC")
        Dim window As New CommanderWindow(store)
        Try
            Dim wired = window.Actions.Find("view.selectedOnly")
            Check("wl:selected-only-action-wired", wired IsNot Nothing AndAlso wired.CanRun)

            window.LeftHost.State.Tabs.Clear()
            window.LeftHost.State.Tabs.Add(New PanelTab(dirA))
            window.LeftHost.State.ActiveTab = 0
            window.LeftHost.View.Folder = dirA
            Dim listItems = New List(Of PanelItem) From {
                New PanelItem("alpha.txt", 5, DateTime.UtcNow, False) With {.Marked = True},
                New PanelItem("shared.txt", 6, DateTime.UtcNow, False) With {.Marked = True}
            }
            window.LeftHost.View.List.SetItems(listItems)

            ' Run through the wired view.selectedOnly action handler (Ctrl+Shift+A).
            Dim created = window.OpenSelectionAsWorkingList(window.LeftHost)
            Check("wl:open-selection-creates-tab", created IsNot Nothing AndAlso created.Count = 2 AndAlso
                                                   window.LeftHost.State.Tabs.Count = 2 AndAlso
                                                   WorkingListStore.IsWorkingListPath(window.LeftHost.State.Current.Folder),
                  If(created Is Nothing, "nothing", created.Place))

            window.LeftHost.View.Folder = created.Place
            Dim added = window.AddPathsToWorkingList(window.LeftHost, {fileB1})
            Check("wl:add-paths-to-active-tab", added = 1 AndAlso created.ContainsPath(fileB1), "added=" & added)
            Dim fed = window.FeedToWorkingList(window.RightHost, "Fed Finds", {fileA1, fileA2, fileB1})
            Dim fedReloaded = If(fed Is Nothing, Nothing, window.WorkingLists.LoadNamed(fed.Name))
            Check("wl:feed-to-working-list", fed IsNot Nothing AndAlso fed.Count = 3 AndAlso
                                             WorkingListStore.IsWorkingListPath(window.RightHost.State.Current.Folder) AndAlso
                                             fedReloaded IsNot Nothing AndAlso fedReloaded.Count = 3,
                  If(fed Is Nothing, "nothing", fed.Place))
        Finally
            window.Close()
        End Try
    End Sub
End Module
