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
        CheckProgressiveAndFinalSort(root)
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

    Private Function MakeSyntheticBranchItems(root As String, count As Integer) As List(Of PanelItem)
        Dim exts = New String() {".txt", ".log", ".bin", ".md", ".csv", ".dat"}
        Dim baseDate = New DateTime(2026, 6, 1, 12, 0, 0)
        Dim list As New List(Of PanelItem)(count)
        For i = 0 To count - 1
            ' Deterministic permutation spreads folder names, extensions and sizes across batches.
            Dim k = (i * 7919) Mod count
            Dim dirName = "d" & (k Mod 40).ToString("D2", CultureInfo.InvariantCulture)
            Dim subName = "s" & ((k \ 40) Mod 20).ToString("D2", CultureInfo.InvariantCulture)
            Dim ext = exts(k Mod exts.Length)
            Dim rel = dirName & "\" & subName & "\f" & k.ToString("D5", CultureInfo.InvariantCulture) & ext
            Dim full = Path.Combine(root, rel)
            list.Add(New PanelItem(rel, CLng(k) * 17L, baseDate.AddSeconds(-k), False) With {.FullPath = full})
        Next
        Return list
    End Function

    Private Function IsSortedBy(items As IReadOnlyList(Of PanelItem), sort As PanelSort) As Boolean
        For i = 0 To items.Count - 2
            If sort.Compare(items(i), items(i + 1)) > 0 Then Return False
        Next
        Return True
    End Function

    Private Function NewSizedBranchView() As PanelView
        Dim view As New PanelView(Function(role) ThemePalette.FallbackBrush(role), "en")
        view.Width = 640
        view.Height = 400
        view.Measure(New Size(640, 400))
        view.Arrange(New Rect(0, 0, 640, 400))
        view.List.Measure(New Size(640, 400))
        view.List.Arrange(New Rect(0, 0, 640, 400))
        Return view
    End Function

    Private Function DrainDispatcherStep(priority As System.Windows.Threading.DispatcherPriority) As Double
        Dim sw = Stopwatch.StartNew()
        Dim frame As New System.Windows.Threading.DispatcherFrame()
        System.Windows.Threading.Dispatcher.CurrentDispatcher.BeginInvoke(
            priority, Sub() frame.Continue = False)
        System.Windows.Threading.Dispatcher.PushFrame(frame)
        sw.Stop()
        Return sw.Elapsed.TotalMilliseconds
    End Function

    Private Sub CheckProgressiveAndFinalSort(root As String)
        ' 1. Progressive batch growth doubles batch sizes while preserving non-progressive small batches.
        Dim progDir = Path.Combine(root, "prog")
        Directory.CreateDirectory(progDir)
        For i = 1 To 20
            File.WriteAllText(Path.Combine(progDir, "p" & i.ToString("D2", CultureInfo.InvariantCulture) & ".txt"), "x")
        Next
        Dim progSizes As New List(Of Integer)()
        Dim progOpts As New BranchViewOptions() With {
            .BatchSize = 2,
            .BatchIntervalMs = 60000,
            .ProgressiveBatching = True,
            .ProgressiveBatchIntervalMs = 60000
        }
        BranchViewScanner.Scan(progDir, {progDir}, CancellationToken.None, progOpts,
                               Sub(b, p)
                                   If b.Count > 0 Then progSizes.Add(b.Count)
                               End Sub)
        Dim fixedSizes As New List(Of Integer)()
        Dim fixedOpts As New BranchViewOptions() With {
            .BatchSize = 2,
            .BatchIntervalMs = 60000,
            .ProgressiveBatching = False
        }
        BranchViewScanner.Scan(progDir, {progDir}, CancellationToken.None, fixedOpts,
                               Sub(b, p)
                                   If b.Count > 0 Then fixedSizes.Add(b.Count)
                               End Sub)
        Dim expectedProg = New Integer() {2, 4, 8, 6}
        Dim expectedFixed = Enumerable.Repeat(2, 10).ToArray()
        Check("branch:progressive-batch-growth",
              progSizes.SequenceEqual(expectedProg) AndAlso fixedSizes.SequenceEqual(expectedFixed),
              "prog=" & String.Join(",", progSizes) & " fixed=" & String.Join(",", fixedSizes))

        ' 2. 50,000-item progressive branch view timing, final sort parity, and UI state preservation.
        Dim fakeRoot = Path.Combine(root, "synth50k")
        Dim allItems = MakeSyntheticBranchItems(fakeRoot, 50000)
        Dim view50k = NewSizedBranchView()
        Dim batch1Rendered As New ManualResetEventSlim(False)
        Dim batch2Allowed As New ManualResetEventSlim(False)
        Dim emittedBatches = 0
        Dim emittedSizes As New List(Of Integer)()
        view50k.BranchScanFunc =
            Function(rf, scopes, tok, opts, onBatch)
                Dim sw = Stopwatch.StartNew()
                Dim collected As New List(Of PanelItem)(allItems.Count)
                Dim idx = 0
                Dim batchSize = Math.Max(1, opts.BatchSize)
                Dim firstBatch = True
                While idx < allItems.Count AndAlso Not tok.IsCancellationRequested
                    Dim take = Math.Min(batchSize, allItems.Count - idx)
                    Dim chunk = allItems.GetRange(idx, take)
                    idx += take
                    collected.AddRange(chunk)
                    emittedBatches += 1
                    emittedSizes.Add(chunk.Count)
                    Dim prog As New BranchViewProgress With {.FileCount = collected.Count}
                    onBatch?.Invoke(chunk, prog)
                    If firstBatch Then
                        firstBatch = False
                        batch1Rendered.Set()
                        batch2Allowed.Wait(5000, tok)
                    End If
                    If opts.ProgressiveBatching Then
                        batchSize = BranchViewScanner.NextProgressiveBatchSize(batchSize, opts.MaxItems)
                    End If
                End While
                sw.Stop()
                Return New BranchViewResult(rf, collected, 0, 0, tok.IsCancellationRequested, False, opts.MaxItems, sw.Elapsed)
            End Function

        Dim totalUiMs = 0.0
        Dim maxUiStepMs = 0.0
        Dim recordStep = Sub(ms As Double)
                             totalUiMs += ms
                             If ms > maxUiStepMs Then maxUiStepMs = ms
                         End Sub

        Dim startSw = Stopwatch.StartNew()
        Dim task50k = view50k.BeginBranchView(fakeRoot, {fakeRoot}, False)
        startSw.Stop()
        recordStep(startSw.Elapsed.TotalMilliseconds)

        Dim waited1 = Stopwatch.StartNew()
        While Not batch1Rendered.IsSet AndAlso waited1.ElapsedMilliseconds < 5000
            Thread.Sleep(5)
        End While
        ' Pump until batch 1 is applied on the UI thread.
        Dim pumped1 = Stopwatch.StartNew()
        While view50k.List.Items.Count < 251 AndAlso pumped1.ElapsedMilliseconds < 5000
            recordStep(DrainDispatcherStep(System.Windows.Threading.DispatcherPriority.ContextIdle))
            If view50k.List.Items.Count < 251 Then Thread.Sleep(5)
        End While
        Dim batch1Applied = view50k.List.Items.Count = 251 AndAlso view50k.Branch.IsScanning
        Dim versionBeforeComplete = view50k.List.ContentVersion

        ' Set cursor, 3 marks, and scroll position after first batch appears.
        Dim markIndices = New Integer() {5, 60, 120}
        Dim expectedMarks As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each mi In markIndices
            view50k.List.ToggleMark(mi)
            expectedMarks.Add(view50k.List.Items(mi).IdentityKey)
        Next
        view50k.List.MoveCursor(60)
        Dim expectedCursorKey = view50k.List.CursorItem?.IdentityKey
        view50k.List.ScrollTo(50)
        Dim expectedTop = view50k.List.TopIndex
        Dim versionAfterMarks = view50k.List.ContentVersion

        batch2Allowed.Set()

        Dim pumpSw = Stopwatch.StartNew()
        While Not task50k.IsCompleted AndAlso pumpSw.ElapsedMilliseconds < 15000
            recordStep(DrainDispatcherStep(System.Windows.Threading.DispatcherPriority.ContextIdle))
            If Not task50k.IsCompleted Then Thread.Sleep(5)
        End While
        ' Drain any remaining queued UI work after completion.
        recordStep(DrainDispatcherStep(System.Windows.Threading.DispatcherPriority.ContextIdle))
        Dim updatesAfterMarks = view50k.List.ContentVersion - versionAfterMarks
        Dim finalItems = view50k.List.Items
        Dim finalMarked = finalItems.Where(Function(i) i.Marked).Select(Function(i) i.IdentityKey).ToList()
        Dim marksOk = finalMarked.Count = expectedMarks.Count AndAlso finalMarked.All(Function(k) expectedMarks.Contains(k))
        Dim cursorOk = expectedCursorKey IsNot Nothing AndAlso String.Equals(view50k.List.CursorItem?.IdentityKey, expectedCursorKey, StringComparison.OrdinalIgnoreCase)
        Dim topOk = view50k.List.TopIndex = expectedTop
        Dim sortedOk = finalItems.Count = 50001 AndAlso finalItems(0).IsParent AndAlso IsSortedBy(finalItems, view50k.List.Sort)
        Dim stateOk = task50k.IsCompleted AndAlso Not task50k.IsFaulted AndAlso view50k.Branch.IsActive AndAlso Not view50k.Branch.IsScanning AndAlso view50k.Branch.FileCount = 50000
        Dim timingOk = totalUiMs <= 500.0 AndAlso maxUiStepMs <= 100.0
        Dim progressiveOk = batch1Applied AndAlso emittedBatches >= 2 AndAlso updatesAfterMarks >= 1 AndAlso versionBeforeComplete > 0
        Check("branch:50k-progressive-timing-and-state",
              timingOk AndAlso stateOk AndAlso sortedOk AndAlso cursorOk AndAlso marksOk AndAlso topOk AndAlso progressiveOk,
              $"totalUiMs={totalUiMs:0.0} maxStepMs={maxUiStepMs:0.0} batches={emittedBatches} sizes={String.Join(",", emittedSizes)} updatesAfterMarks={updatesAfterMarks} sorted={sortedOk} cursor={cursorOk} marks={marksOk} top={topOk} ({view50k.List.TopIndex}/{expectedTop}) b1={batch1Applied} state={stateOk}")

        ' 3. Rapid batches arriving while the UI thread is busy are coalesced.
        Dim coalesceRoot = Path.Combine(root, "coalesce")
        Dim coalesceItems = MakeSyntheticBranchItems(coalesceRoot, 1000)
        Dim viewCoalesce = NewSizedBranchView()
        Dim allQueued As New ManualResetEventSlim(False)
        Dim releaseFinish As New ManualResetEventSlim(False)
        viewCoalesce.BranchScanFunc =
            Function(rf, scopes, tok, opts, onBatch)
                For i = 0 To 49
                    Dim chunk = coalesceItems.GetRange(i * 20, 20)
                    onBatch?.Invoke(chunk, New BranchViewProgress With {.FileCount = (i + 1) * 20})
                Next
                allQueued.Set()
                releaseFinish.Wait(5000, tok)
                Return New BranchViewResult(rf, New List(Of PanelItem)(coalesceItems), 0, 0, False, False, opts.MaxItems, TimeSpan.Zero)
            End Function
        Dim taskCoalesce = viewCoalesce.BeginBranchView(coalesceRoot, {coalesceRoot}, False)
        Dim baseVer = viewCoalesce.List.ContentVersion
        allQueued.Wait(5000)
        DrainDispatcherStep(System.Windows.Threading.DispatcherPriority.ContextIdle)
        Dim batchDelta = viewCoalesce.List.ContentVersion - baseVer
        Dim countAfterCoalesce = viewCoalesce.List.Items.Count
        releaseFinish.Set()
        Dim waitCoalesce = Stopwatch.StartNew()
        While Not taskCoalesce.IsCompleted AndAlso waitCoalesce.ElapsedMilliseconds < 5000
            DrainDispatcherStep(System.Windows.Threading.DispatcherPriority.ContextIdle)
            If Not taskCoalesce.IsCompleted Then Thread.Sleep(5)
        End While
        DrainDispatcherStep(System.Windows.Threading.DispatcherPriority.ContextIdle)
        Check("branch:coalesce-rapid-batches",
              batchDelta >= 1 AndAlso batchDelta <= 5 AndAlso countAfterCoalesce = 1001 AndAlso
              viewCoalesce.List.Items.Count = 1001 AndAlso IsSortedBy(viewCoalesce.List.Items, viewCoalesce.List.Sort),
              $"batchDelta={batchDelta} midCount={countAfterCoalesce} finalCount={viewCoalesce.List.Items.Count}")

        ' 4. Cooperative cancel mid-scan keeps sorted partial items and IsCancelled=True.
        Dim cancelRoot = Path.Combine(root, "cancel50k")
        Dim cancelItems = MakeSyntheticBranchItems(cancelRoot, 250)
        Dim viewCancel = NewSizedBranchView()
        Dim cancelBatchSent As New ManualResetEventSlim(False)
        Dim allowCancelReturn As New ManualResetEventSlim(False)
        viewCancel.BranchScanFunc =
            Function(rf, scopes, tok, opts, onBatch)
                onBatch?.Invoke(New List(Of PanelItem)(cancelItems), New BranchViewProgress With {.FileCount = cancelItems.Count})
                cancelBatchSent.Set()
                allowCancelReturn.Wait(5000)
                Return New BranchViewResult(rf, New List(Of PanelItem)(cancelItems), 0, 0, tok.IsCancellationRequested, False, opts.MaxItems, TimeSpan.Zero)
            End Function
        Dim taskCancel = viewCancel.BeginBranchView(cancelRoot, {cancelRoot}, False)
        cancelBatchSent.Wait(5000)
        Dim waitCancelUi = Stopwatch.StartNew()
        While viewCancel.List.Items.Count < 251 AndAlso waitCancelUi.ElapsedMilliseconds < 5000
            DrainDispatcherStep(System.Windows.Threading.DispatcherPriority.ContextIdle)
            If viewCancel.List.Items.Count < 251 Then Thread.Sleep(5)
        End While
        viewCancel.StopBranchScan()
        allowCancelReturn.Set()
        Dim waitCancelDone = Stopwatch.StartNew()
        While Not taskCancel.IsCompleted AndAlso waitCancelDone.ElapsedMilliseconds < 5000
            DrainDispatcherStep(System.Windows.Threading.DispatcherPriority.ContextIdle)
            If Not taskCancel.IsCompleted Then Thread.Sleep(5)
        End While
        DrainDispatcherStep(System.Windows.Threading.DispatcherPriority.ContextIdle)
        Check("branch:cancel-mid-scan-keeps-sorted-partial",
              viewCancel.Branch.IsActive AndAlso Not viewCancel.Branch.IsScanning AndAlso viewCancel.Branch.IsCancelled AndAlso
              viewCancel.List.Items.Count = 251 AndAlso IsSortedBy(viewCancel.List.Items, viewCancel.List.Sort),
              $"active={viewCancel.Branch.IsActive} scanning={viewCancel.Branch.IsScanning} cancelled={viewCancel.Branch.IsCancelled} count={viewCancel.List.Items.Count}")
    End Sub
End Module
