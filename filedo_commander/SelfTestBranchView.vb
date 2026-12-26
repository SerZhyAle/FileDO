Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Threading

' FILEDO-0715 (M4 P09): Self-tests for Ctrl+B / Ctrl+Shift+B branch view.
' Runs without showing a window and keeps every file inside the provided scratch folder.
Friend Module SelfTestBranchView

    Public Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "branch-view")
        Dim settingsDir = Path.Combine(root, "settings")
        Dim tree = Path.Combine(root, "tree")
        Dim subA = Path.Combine(tree, "alpha")
        Dim subANested = Path.Combine(subA, "nested")
        Dim subB = Path.Combine(tree, "v1.0")
        Dim subC = Path.Combine(tree, "empty")
        Directory.CreateDirectory(subANested)
        Directory.CreateDirectory(subB)
        Directory.CreateDirectory(subC)

        Dim fRoot = Path.Combine(tree, "top.log")
        Dim fA1 = Path.Combine(subA, "one.txt")
        Dim fA2 = Path.Combine(subANested, "deep.txt")
        Dim fA3 = Path.Combine(subANested, ".gitignore")
        Dim fB1 = Path.Combine(subB, "README")
        Dim fB2 = Path.Combine(subB, "big.bin")

        File.WriteAllText(fRoot, "top")
        File.WriteAllText(fA1, "123456")
        File.WriteAllText(fA2, "12")
        File.WriteAllText(fA3, "ignore")
        File.WriteAllText(fB1, "hello")
        File.WriteAllText(fB2, New String("x"c, 40))

        CheckTextsAndActionWiring(settingsDir)
        CheckRecursiveFlatListing(tree, fRoot, fA1, fA2, fA3, fB1, fB2)
        CheckSortFilterMarkAndPaths(tree, settingsDir)
        CheckCancellationAndBounds(tree, subA, subB)
        CheckUnreadableAndSelectedScope(tree, subA, subANested, subB, fRoot)
        CheckToggleRestoreAndEscape(tree, settingsDir)
    End Sub

    Private Sub CheckTextsAndActionWiring(settingsDir As String)
        Dim missing = BranchViewTexts.Missing()
        Check("branch:texts-five-languages", missing.Count = 0, String.Join("; ", missing))

        Dim registry = ActionRegistry.Create()
        Dim actBranch = registry.Find("view.branch")
        Dim actSel = registry.Find("view.branchSelected")
        ' FILEDO-0717 (M4 P11) released Branch view: both actions are live.
        Check("branch:actions-active",
              actBranch IsNot Nothing AndAlso Not actBranch.IsHeld AndAlso
              actSel IsNot Nothing AndAlso Not actSel.IsHeld)

        Dim store As New SettingsStore(settingsDir, "BRANCH-TEST-PC")
        Dim win As New CommanderWindow(store)
        Try
            Dim wiredB = win.Actions.Find("view.branch")
            Dim wiredS = win.Actions.Find("view.branchSelected")
            Check("branch:handlers-wired",
                  wiredB IsNot Nothing AndAlso wiredB.Handler IsNot Nothing AndAlso
                  wiredS IsNot Nothing AndAlso wiredS.Handler IsNot Nothing)
        Finally
            win.Close()
        End Try
    End Sub

    Private Sub CheckRecursiveFlatListing(tree As String, fRoot As String, fA1 As String, fA2 As String,
                                          fA3 As String, fB1 As String, fB2 As String)
        Dim res = BranchViewScanner.Scan(tree, {tree}, CancellationToken.None)
        Dim rels = res.Items.Select(Function(i) i.Name).OrderBy(Function(n) n, StringComparer.OrdinalIgnoreCase).ToList()
        Dim expected = New String() {"alpha\nested\.gitignore", "alpha\nested\deep.txt", "alpha\one.txt", "top.log", "v1.0\big.bin", "v1.0\README"}
        Check("branch:recursive-flat-relative-paths",
              Not res.WasCancelled AndAlso Not res.WasTruncated AndAlso res.UnreadableCount = 0 AndAlso
              rels.SequenceEqual(expected, StringComparer.OrdinalIgnoreCase),
              String.Join("|", rels))

        Dim readme = res.Items.FirstOrDefault(Function(i) String.Equals(i.FullPath, fB1, StringComparison.OrdinalIgnoreCase))
        Dim gitignore = res.Items.FirstOrDefault(Function(i) String.Equals(i.FullPath, fA3, StringComparison.OrdinalIgnoreCase))
        Dim deep = res.Items.FirstOrDefault(Function(i) String.Equals(i.FullPath, fA2, StringComparison.OrdinalIgnoreCase))
        Check("branch:extension-and-basename-subpaths",
              readme IsNot Nothing AndAlso readme.Ext = "" AndAlso readme.BaseName = "v1.0\README" AndAlso
              gitignore IsNot Nothing AndAlso gitignore.Ext = "" AndAlso gitignore.BaseName = "alpha\nested\.gitignore" AndAlso
              deep IsNot Nothing AndAlso deep.Ext = "txt" AndAlso deep.BaseName = "alpha\nested\deep",
              If(readme Is Nothing, "missing", readme.Ext & "/" & readme.BaseName))

        Dim allHaveFullPath = res.Items.All(Function(i) Not String.IsNullOrEmpty(i.FullPath) AndAlso File.Exists(i.FullPath))
        Check("branch:full-paths-populated", allHaveFullPath)

        Check("branch:can-branch-guards",
              BranchViewScanner.CanBranch(tree) AndAlso
              Not BranchViewScanner.CanBranch("") AndAlso
              Not BranchViewScanner.CanBranch(WorkingListStore.PlaceFor("Test")))
    End Sub

    Private Sub CheckSortFilterMarkAndPaths(tree As String, settingsDir As String)
        Dim view As New PanelView(Function(role) ThemePalette.FallbackBrush(role), "en")
        view.List.Measure(New Size(640, 400))
        view.List.Arrange(New Rect(0, 0, 640, 400))

        Dim res = BranchViewScanner.Scan(tree, {tree}, CancellationToken.None)
        view.Folder = tree
        view.ApplyBranchResult(res, tree, False, tree, "alpha")

        Check("branch:panel-items-loaded", view.IsBranchView AndAlso view.List.Items.Count = 7 AndAlso view.List.Items(0).IsParent)

        ' Sort by size ascending: "..", then deep.txt (2), top.log (3), README (5), one.txt (6), .gitignore (6), big.bin (40).
        view.List.SortBy(PanelColumn.Size, False)
        Check("branch:sort-by-size", view.List.Items(1).Name = "alpha\nested\deep.txt" AndAlso
                                    view.List.Items(view.List.Items.Count - 1).Name = "v1.0\big.bin",
              view.List.Items(1).Name & " .. " & view.List.Items(view.List.Items.Count - 1).Name)

        ' Sort by extension ascending.
        view.List.SortBy(PanelColumn.Ext, False)
        Dim lastExt = view.List.Items(view.List.Items.Count - 1).Ext
        Check("branch:sort-by-ext", lastExt = "txt", lastExt)

        ' Quick filter matches leaf file name inside nested sub-path ("deep" -> "alpha\nested\deep.txt").
        view.NameFilter = "deep"
        Check("branch:quick-filter-leaf-name", view.List.Items.Count = 2 AndAlso view.List.Items(1).Name = "alpha\nested\deep.txt",
              String.Join("|", view.List.Items.Select(Function(i) i.Name)))
        view.NameFilter = ""

        ' Kind filter ("*.txt") filters across nested folders.
        view.KindFilter = "*.txt"
        Dim txtCount = view.List.Items.Where(Function(i) Not i.IsParent).Count()
        Check("branch:kind-filter-across-folders", txtCount = 2, "txt=" & txtCount)
        view.KindFilter = ""

        ' Mark items from two different nested folders and verify ActionContext.Paths gives real full paths.
        view.List.SortBy(PanelColumn.Name, False)
        Dim itemA = view.List.Items.FirstOrDefault(Function(i) i.Name = "alpha\one.txt")
        Dim itemB = view.List.Items.FirstOrDefault(Function(i) i.Name = "v1.0\big.bin")
        If itemA IsNot Nothing Then itemA.Marked = True
        If itemB IsNot Nothing Then itemB.Marked = True
        Dim ctx = ActionContext.ForSelection(view.Folder, view.List.Items, view.List.CursorItem)
        Check("branch:mark-multi-folder-action-paths",
              ctx.Paths.Count = 2 AndAlso
              ctx.Paths.Contains(Path.Combine(tree, "alpha", "one.txt"), StringComparer.OrdinalIgnoreCase) AndAlso
              ctx.Paths.Contains(Path.Combine(tree, "v1.0", "big.bin"), StringComparer.OrdinalIgnoreCase),
              String.Join("|", ctx.Paths))
    End Sub

    Private Sub CheckCancellationAndBounds(tree As String, subA As String, subB As String)
        ' Deterministic mid-scan cancellation after first directory.
        Dim cts As New CancellationTokenSource()
        Dim visited = 0
        Dim cancelOpts As New BranchViewOptions() With {
            .BeforeDirectory = Sub(d)
                                   visited += 1
                                   If visited >= 2 Then cts.Cancel()
                               End Sub
        }
        Dim cancelledRes = BranchViewScanner.Scan(tree, {tree}, cts.Token, cancelOpts)
        Check("branch:cooperative-cancel", cancelledRes.WasCancelled AndAlso cancelledRes.Items.Count < 6,
              "visited=" & visited & " items=" & cancelledRes.Items.Count)

        ' Bounded memory cap stops at MaxItems and sets WasTruncated.
        Dim capOpts As New BranchViewOptions() With {.MaxItems = 2}
        Dim capRes = BranchViewScanner.Scan(tree, {tree}, CancellationToken.None, capOpts)
        Check("branch:bounded-max-items", capRes.WasTruncated AndAlso capRes.Items.Count = 2,
              "items=" & capRes.Items.Count & " trunc=" & capRes.WasTruncated)

        Dim st As New BranchViewState() With {
            .IsActive = True,
            .IsTruncated = capRes.WasTruncated,
            .MaxItems = capRes.MaxItems,
            .FileCount = capRes.Items.Count,
            .UnreadableCount = 1
        }
        Dim summary = st.SummaryText("en", CultureInfo.InvariantCulture)
        Check("branch:summary-mentions-limit-and-unreadable",
              summary.Contains("2") AndAlso summary.Contains("1"), summary)

        ' Batch callback receives streamed items incrementally.
        Dim batches = 0
        Dim batchedItems = 0
        Dim batchOpts As New BranchViewOptions() With {.BatchSize = 2, .BatchIntervalMs = 60000}
        Dim batchRes = BranchViewScanner.Scan(tree, {subA, subB}, CancellationToken.None, batchOpts,
                                              Sub(b, p)
                                                  batches += 1
                                                  batchedItems += b.Count
                                              End Sub)
        Check("branch:stream-batches", batches >= 2 AndAlso batchedItems = batchRes.Items.Count,
              "batches=" & batches & " items=" & batchedItems)
    End Sub

    Private Sub CheckUnreadableAndSelectedScope(tree As String, subA As String, subANested As String, subB As String, fRoot As String)
        ' Unreadable directory is counted without aborting the rest of the scan.
        Dim missingSub = Path.Combine(tree, "does-not-exist-subdir")
        Dim blockedOpts As New BranchViewOptions() With {
            .CanEnterDirectory = Function(d) Not String.Equals(d, subANested, StringComparison.OrdinalIgnoreCase)
        }
        Dim resUnreadable = BranchViewScanner.Scan(tree, {missingSub, subA, subB}, CancellationToken.None, blockedOpts)
        Check("branch:unreadable-counted-not-aborted",
              resUnreadable.UnreadableCount = 2 AndAlso Not resUnreadable.WasCancelled AndAlso
              resUnreadable.Items.Any(Function(i) i.Name = "alpha\one.txt") AndAlso
              resUnreadable.Items.Any(Function(i) i.Name = "v1.0\README"),
              "unreadable=" & resUnreadable.UnreadableCount & " items=" & resUnreadable.Items.Count)

        ' Overlapping scopes (alpha and alpha\nested) never duplicate files.
        Dim overlap = BranchViewScanner.Scan(tree, {subA, subANested}, CancellationToken.None)
        Check("branch:overlapping-scope-dedup",
              overlap.Items.Count = 3,
              String.Join("|", overlap.Items.Select(Function(i) i.Name)))

        ' Ctrl+Shift+B ResolveSelectedScope: marked folders only.
        Dim dirItems = New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("alpha", 0, DateTime.Now, True) With {.Marked = True},
            New PanelItem("v1.0", 0, DateTime.Now, True) With {.Marked = False},
            New PanelItem("top.log", 3, DateTime.Now, False) With {.Marked = True}
        }
        Dim errKey As String = Nothing
        Dim scope = BranchViewScanner.ResolveSelectedScope(tree, dirItems, dirItems(2), errKey)
        Check("branch:selected-scope-marked-folders",
              errKey Is Nothing AndAlso scope.Count = 1 AndAlso
              String.Equals(scope(0), subA, StringComparison.OrdinalIgnoreCase),
              String.Join("|", scope))

        ' Fallback to cursor folder when nothing is marked.
        dirItems(1).Marked = False
        dirItems(3).Marked = False
        Dim cursorScope = BranchViewScanner.ResolveSelectedScope(tree, dirItems, dirItems(2), errKey)
        Check("branch:selected-scope-cursor-folder",
              errKey Is Nothing AndAlso cursorScope.Count = 1 AndAlso
              String.Equals(cursorScope(0), subB, StringComparison.OrdinalIgnoreCase))

        ' File under cursor with no marked folders returns branch.noFolder notice key.
        Dim noScope = BranchViewScanner.ResolveSelectedScope(tree, dirItems, dirItems(3), errKey)
        Check("branch:selected-scope-file-rejected", noScope.Count = 0 AndAlso errKey = "branch.noFolder", errKey)

        ' Scoped scan strictly contains only selected folder's files (excludes top.log and v1.0).
        Dim scopedRes = BranchViewScanner.Scan(tree, {subA}, CancellationToken.None)
        Check("branch:selected-scope-excludes-siblings",
              scopedRes.Items.Count = 3 AndAlso
              scopedRes.Items.All(Function(i) i.Name.StartsWith("alpha\", StringComparison.OrdinalIgnoreCase)) AndAlso
              Not scopedRes.Items.Any(Function(i) String.Equals(i.FullPath, fRoot, StringComparison.OrdinalIgnoreCase)))
    End Sub

    Private Sub CheckToggleRestoreAndEscape(tree As String, settingsDir As String)
        Dim store As New SettingsStore(settingsDir, "BRANCH-WIN-PC")
        Dim win As New CommanderWindow(store)
        Try
            Dim view = win.LeftHost.View
            view.Folder = tree
            Dim res = BranchViewScanner.Scan(tree, {tree}, CancellationToken.None)
            view.ApplyBranchResult(res, tree, False, tree, "alpha")
            Check("branch:restore-state-captured",
                  view.IsBranchView AndAlso view.Branch.RestoreFolder = tree AndAlso view.Branch.RestoreCursor = "alpha")

            ' Simulate scanning flag and press Escape through HandleWindowKey.
            view.Branch.IsScanning = True
            Dim escHandled = win.HandleWindowKey(Key.Escape, ModifierKeys.None)
            Check("branch:escape-stops-scan", escHandled AndAlso Not view.Branch.IsScanning AndAlso view.Branch.IsCancelled)

            ' Toggle off clears branch state cleanly without throwing.
            view.ExitBranchView(False)
            Check("branch:exit-clears-state", Not view.IsBranchView AndAlso view.Branch.ScopeFolders.Count = 0)
        Finally
            win.Close()
        End Try
    End Sub
End Module
