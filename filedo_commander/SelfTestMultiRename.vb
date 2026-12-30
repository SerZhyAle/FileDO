Option Strict On
Option Explicit On
Option Infer On

Imports FileDOCommander.FileDOCommander
Imports System.Globalization
Imports System.IO

' FILEDO-0701: the multi-rename plan - masks, facts, presets, preflight, ordering and the one chain.
Friend Module SelfTestMultiRename

    Friend Sub Run(scratch As String)
        Dim dir = Path.Combine(scratch, "multi-rename")
        Directory.CreateDirectory(dir)
        Dim make = Function(name As String)
                       Dim p = Path.Combine(dir, name)
                       File.WriteAllText(p, name)
                       File.SetLastWriteTime(p, New DateTime(2024, 3, 5, 7, 8, 9))
                       Return p
                   End Function
        Dim a = make("a.TXT")
        Dim b = make("b.txt")
        make("taken.txt")
        Dim items = MultiRename.ReadItems({a, b})
        Dim names = Function(o As RenameOptions) String.Join("|", MultiRename.Preview(items, o).Select(Function(r) r.NewName))
        Dim states = Function(o As RenameOptions) String.Join("|", MultiRename.Preview(items, o).Select(Function(r) r.Status))

        Dim got = names(New RenameOptions() With {.NameMask = "[N]_[C]_[Y][M][D]-[h][m][s]", .CounterStart = 5, .CounterStep = 5, .CounterWidth = 3})
        SelfTest.Check("mren:masks-counter-date", got = "a_005_20240305-070809.TXT|b_010_20240305-070809.txt", got)
        got = names(New RenameOptions() With {.NameMask = "x [N]", .Find = "x ", .Replace = "y", .CaseMode = RenameCase.Lower})
        SelfTest.Check("mren:replace-and-case", got = "ya.txt|yb.txt", got)
        got = names(New RenameOptions() With {.NameMask = "zz [N]", .Find = "^(\w+) (\w+)$", .Replace = "$2 $1", .UseRegex = True, .CaseMode = RenameCase.Words})
        SelfTest.Check("mren:regex-and-words", got = "A Zz.txt|B Zz.txt", got)

        items(0).Facts = New FactResult(a, FactOutcome.Supported, New DateTime(2020, 1, 2), New MusicTags() With {.Artist = "AC/DC", .Title = "T"})
        items(0).ProductName = "Prod"
        items(0).ProductVersion = "1.2"
        Dim first = Function(id As String) MultiRename.Preview(items, MultiRename.Preset(id))(0).NewName
        got = String.Join("|", MultiRename.PresetIds.Select(first))
        SelfTest.Check("mren:six-presets", got = "AC-DC - T.TXT|a 2020-01-02.TXT|a.TXT|a.txt|multi-rename 01.TXT|Prod 1.2.TXT", got)
        got = states(MultiRename.Preset("music"))
        SelfTest.Check("mren:missing-fact-blocks", got = "ok|missing" AndAlso Not MultiRename.CanStart(MultiRename.Preview(items, MultiRename.Preset("music"))), got)

        SelfTest.Check("mren:invalid-names", Not {"", "a:b", "x.", "x ", "con.txt", "LPT1", "a\b"}.Any(Function(n) MultiRename.ValidName(n)) AndAlso
                       MultiRename.ValidName("com10.txt"))
        got = states(New RenameOptions() With {.NameMask = "[Q]"})
        SelfTest.Check("mren:unknown-token", got = "invalid|invalid", got)
        got = states(New RenameOptions() With {.NameMask = "same"})
        SelfTest.Check("mren:batch-clash", got = "clash|clash", got)
        got = states(New RenameOptions() With {.NameMask = "taken", .ExtMask = "txt", .CounterStart = 1})
        SelfTest.Check("mren:disk-clash", got = "clash|clash", got)

        Dim row = Function(oldName As String, newName As String) New RenameRow() With {.Status = "ok",
                      .Item = New RenameItem() With {.FullPath = Path.Combine(dir, oldName)}, .NewPath = Path.Combine(dir, newName)}
        Dim order = Function(rows As RenameRow()) String.Join(" ", MultiRename.Moves(rows.ToList(), Function() "t").
                        Select(Function(m) Path.GetFileName(m.Item1) & ">" & Path.GetFileName(m.Item2)))
        got = order({row("1", "2"), row("2", "3")})
        SelfTest.Check("mren:dependency-order", got = "2>3 1>2", got)
        got = order({row("1", "2"), row("2", "3"), row("3", "1")})
        SelfTest.Check("mren:cycle", got = "1>rename-t.tmp 3>1 2>3 rename-t.tmp>2", got)
        got = order({row("n", "N")})
        SelfTest.Check("mren:case-only", got = "n>N", got)

        Dim preview = MultiRename.Preview(items, New RenameOptions() With {.NameMask = "[N]-new"})
        Dim plan = MultiRename.Plan(preview, dir)
        SelfTest.Check("mren:one-atomic-chain", plan.Kind = RunKind.Rename AndAlso plan.Steps.Count = 2 AndAlso plan.Atomic AndAlso
                       plan.StopOnError AndAlso plan.Arguments("c", "e", "s").Contains("--atomic"))
        File.AppendAllText(b, "changed")
        SelfTest.Check("mren:stale-input", Not MultiRename.Recheck(preview) AndAlso preview(1).Status = "stale", preview(1).Status)

        Dim inner = Path.Combine(dir, "sub")
        Directory.CreateDirectory(inner)
        File.WriteAllText(Path.Combine(inner, "f"), "f")
        Dim nested = MultiRename.Preview(MultiRename.ReadItems({inner, Path.Combine(inner, "f")}), New RenameOptions() With {.NameMask = "[N]2"})
        SelfTest.Check("mren:nested-refused", nested(1).Status = "nested" AndAlso Not MultiRename.CanStart(nested), nested(1).Status)

        Dim gone = MultiRename.Preview(MultiRename.ReadItems({Path.Combine(dir, "gone.txt")}), New RenameOptions() With {.NameMask = "n"})
        SelfTest.Check("mren:inaccessible-input", gone(0).Status = "stale" AndAlso Not MultiRename.CanStart(gone), gone(0).Status)

        Dim w As New CommanderWindow(New SettingsStore(Path.Combine(dir, "settings"), "SELFTEST-PC"))
        w.CloseAnswerForTest = Function() "keep"
        Try
            Dim submitted As RunPlan = Nothing
            w.MultiRenamePromptForTest = Function(rows) True
            w.MultiRenameOptionsForTest = New RenameOptions() With {.NameMask = "[N]-2"}
            w.RenameBatchSubmitForTest = Sub(made) submitted = made
            w.RunAction(w.Actions.Find("files.multiRename"),
                        ActionContext.ForSelection(dir, {New PanelItem("a.TXT", 1, DateTime.Now, False) With {.Marked = True}}, Nothing))
            SelfTest.Check("mren:action-submits-one-job", submitted IsNot Nothing AndAlso submitted.Steps.Count = 1 AndAlso
                           submitted.Steps(0)(2).EndsWith("a-2.TXT", StringComparison.Ordinal) AndAlso submitted.Atomic)
        Finally
            w.Close()
        End Try

        SelfTest.Check("mren:debounce-150ms", CommanderWindow.MultiRenameDebounceMs = 150, CommanderWindow.MultiRenameDebounceMs.ToString(CultureInfo.InvariantCulture))
        Check5kSpeed(dir)
        Check1000RandomPlans(dir)
    End Sub

    Private Sub Check5kSpeed(dir As String)
        Dim fakeDir = Path.Combine(dir, "perf5k")
        Const count = 5000
        Dim names As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim items As New List(Of RenameItem)(count)
        Dim stamp As New DateTime(2025, 1, 2, 3, 4, 5)
        For i = 1 To count
            Dim name = "item" & i.ToString("D4", CultureInfo.InvariantCulture) & ".txt"
            names.Add(name)
            items.Add(New RenameItem() With {
                .FullPath = Path.Combine(fakeDir, name),
                .Exists = True,
                .Modified = stamp,
                .Length = i
            })
        Next
        Dim byFolder As New Dictionary(Of String, HashSet(Of String))(StringComparer.OrdinalIgnoreCase)
        byFolder(fakeDir) = names
        Dim snap As New RenameDiskSnapshot(byFolder)
        Dim shiftOpts As New RenameOptions() With {.NameMask = "item[C]", .ExtMask = "[E]", .CounterStart = 2, .CounterWidth = 4}

        ' Warm up JIT before measuring.
        Dim warmRows = MultiRename.Preview(items.Take(8).ToList(), shiftOpts, Nothing, Nothing, snap)
        MultiRename.Moves(warmRows)

        Dim sw = Stopwatch.StartNew()
        Dim rows = MultiRename.Preview(items, shiftOpts, Nothing, Nothing, snap)
        sw.Stop()
        Dim previewMs = sw.Elapsed.TotalMilliseconds

        sw.Restart()
        Dim moves = MultiRename.Moves(rows)
        sw.Stop()
        Dim movesMs = sw.Elapsed.TotalMilliseconds

        Dim okRows = rows.Count = count AndAlso
                     rows(0).NewName = "item0002.txt" AndAlso
                     rows(count - 1).NewName = "item5001.txt" AndAlso
                     rows.All(Function(r) r.Status = "ok")
        Dim okMoves = moves.Count = count AndAlso
                      Path.GetFileName(moves(0).Item1) = "item5000.txt" AndAlso
                      Path.GetFileName(moves(0).Item2) = "item5001.txt" AndAlso
                      Path.GetFileName(moves(count - 1).Item1) = "item0001.txt" AndAlso
                      Path.GetFileName(moves(count - 1).Item2) = "item0002.txt"

        ' Also time 5,000 folders including a nested item.
        Dim folderItems As New List(Of RenameItem)(count)
        Dim folderNames As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For i = 1 To count - 1
            Dim name = "dir" & i.ToString("D4", CultureInfo.InvariantCulture)
            folderNames.Add(name)
            folderItems.Add(New RenameItem() With {
                .FullPath = Path.Combine(fakeDir, name),
                .IsFolder = True,
                .Exists = True,
                .Modified = stamp
            })
        Next
        folderItems.Add(New RenameItem() With {
            .FullPath = Path.Combine(fakeDir, "dir0001", "child"),
            .IsFolder = True,
            .Exists = True,
            .Modified = stamp
        })
        Dim folderByDir As New Dictionary(Of String, HashSet(Of String))(StringComparer.OrdinalIgnoreCase)
        folderByDir(fakeDir) = folderNames
        folderByDir(Path.Combine(fakeDir, "dir0001")) = New HashSet(Of String)(StringComparer.OrdinalIgnoreCase) From {"child"}
        Dim folderSnap As New RenameDiskSnapshot(folderByDir)
        Dim folderOpts As New RenameOptions() With {.NameMask = "[N]-new", .ExtMask = ""}
        sw.Restart()
        Dim folderRows = MultiRename.Preview(folderItems, folderOpts, Nothing, Nothing, folderSnap)
        sw.Stop()
        Dim folderPreviewMs = sw.Elapsed.TotalMilliseconds
        Dim nestedOk = folderRows(count - 1).Status = "nested"

        Dim detail = String.Format(CultureInfo.InvariantCulture,
                                   "preview={0:0.0}ms moves={1:0.0}ms folders={2:0.0}ms okRows={3} okMoves={4} nestedOk={5}",
                                   previewMs, movesMs, folderPreviewMs, okRows, okMoves, nestedOk)
        SelfTest.Check("mren:5k-preview-and-moves-speed",
                       okRows AndAlso okMoves AndAlso nestedOk AndAlso
                       previewMs <= 30.0 AndAlso movesMs <= 50.0 AndAlso folderPreviewMs <= 30.0,
                       detail)
    End Sub

    Private Sub OldMarkClashes(rows As List(Of RenameRow))
        Dim taken As New Dictionary(Of String, Integer)(StringComparer.OrdinalIgnoreCase)
        Dim leaving As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each r In rows
            Dim n = 0
            taken.TryGetValue(r.NewPath, n)
            taken(r.NewPath) = n + 1
            If r.Status = "ok" Then leaving.Add(r.Item.FullPath)
        Next
        For Each r In rows.Where(Function(x) x.Status = "ok")
            Dim onDisk = File.Exists(r.NewPath) OrElse Directory.Exists(r.NewPath)
            If taken(r.NewPath) > 1 OrElse (onDisk AndAlso Not leaving.Contains(r.NewPath)) Then r.Status = "clash"
        Next
        For Each folder In rows.Where(Function(x) x.Item.IsFolder)
            Dim prefix = folder.Item.FullPath.TrimEnd("\"c) & "\"
            For Each inner In rows.Where(Function(x) x.Item.FullPath.StartsWith(prefix, StringComparison.OrdinalIgnoreCase))
                inner.Status = "nested"
            Next
        Next
    End Sub

    Private Function OldMoves(rows As IList(Of RenameRow), newToken As Func(Of String)) As List(Of Tuple(Of String, String))
        Dim result As New List(Of Tuple(Of String, String))()
        Dim pending = rows.Where(Function(r) r.Status = "ok").
            Select(Function(r) Tuple.Create(r.Item.FullPath, r.NewPath)).ToList()
        While pending.Count > 0
            Dim sources As New HashSet(Of String)(pending.Select(Function(p) p.Item1), StringComparer.OrdinalIgnoreCase)
            Dim free = pending.Where(Function(p) String.Equals(p.Item1, p.Item2, StringComparison.OrdinalIgnoreCase) OrElse
                                                 Not sources.Contains(p.Item2)).ToList()
            If free.Count > 0 Then
                result.AddRange(free)
                pending = pending.Except(free).ToList()
            Else
                Dim first = pending(0)
                Dim parked = ""
                For attempt = 1 To 20
                    Dim candidate = Path.Combine(If(Path.GetDirectoryName(first.Item1), ""), "rename-" & newToken() & ".tmp")
                    If Not File.Exists(candidate) AndAlso Not Directory.Exists(candidate) Then
                        parked = candidate
                        Exit For
                    End If
                Next
                If parked.Length = 0 Then Throw New IOException("no free temporary name beside " & first.Item1)
                result.Add(Tuple.Create(first.Item1, parked))
                pending(0) = Tuple.Create(parked, first.Item2)
            End If
        End While
        Return result
    End Function

    Private Sub Check1000RandomPlans(dir As String)
        Dim randDir = Path.Combine(dir, "rand1000")
        Directory.CreateDirectory(randDir)
        Dim diskSet As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For k = 0 To 2
            Dim name = "disk" & k.ToString(CultureInfo.InvariantCulture) & ".txt"
            File.WriteAllText(Path.Combine(randDir, name), name)
            diskSet.Add(name)
        Next
        Dim byFolder As New Dictionary(Of String, HashSet(Of String))(StringComparer.OrdinalIgnoreCase)
        byFolder(randDir) = diskSet
        Dim snap As New RenameDiskSnapshot(byFolder)
        Dim rng As New Random(1988)
        Dim mismatches = 0
        Dim firstDetail = ""
        Dim clashPlans = 0
        Dim movePlans = 0
        Dim cyclePlans = 0

        For trial = 0 To 999
            Dim n = rng.Next(4, 22)
            Dim kind = trial Mod 5
            Dim items As New List(Of RenameItem)(n)
            Dim oldRows As New List(Of RenameRow)(n)
            Dim newRowsSnap As New List(Of RenameRow)(n)
            Dim newRowsDisk As New List(Of RenameRow)(n)

            Dim addRow = Sub(fullPath As String, newPath As String, isFolder As Boolean, initialStatus As String)
                             Dim item As New RenameItem() With {.FullPath = fullPath, .IsFolder = isFolder, .Exists = True}
                             Dim oldN = Path.GetFileName(fullPath)
                             Dim newN = Path.GetFileName(newPath)
                             oldRows.Add(New RenameRow() With {.Item = item, .OldName = oldN, .NewName = newN, .NewPath = newPath, .Status = initialStatus})
                             newRowsSnap.Add(New RenameRow() With {.Item = item, .OldName = oldN, .NewName = newN, .NewPath = newPath, .Status = initialStatus})
                             newRowsDisk.Add(New RenameRow() With {.Item = item, .OldName = oldN, .NewName = newN, .NewPath = newPath, .Status = initialStatus})
                         End Sub

            If kind = 0 Then
                ' Pure permutation (single or multiple cycles, fixed points, case-only renames).
                Dim perm(n - 1) As Integer
                For i = 0 To n - 1
                    perm(i) = i
                Next
                For i = n - 1 To 1 Step -1
                    Dim j = rng.Next(i + 1)
                    Dim tmp = perm(i)
                    perm(i) = perm(j)
                    perm(j) = tmp
                Next
                For i = 0 To n - 1
                    Dim src = "f" & i.ToString(CultureInfo.InvariantCulture) & ".txt"
                    Dim dst = If(perm(i) = i, "F" & i.ToString(CultureInfo.InvariantCulture) & ".txt",
                                 "f" & perm(i).ToString(CultureInfo.InvariantCulture) & ".txt")
                    addRow(Path.Combine(randDir, src), Path.Combine(randDir, dst), False, "ok")
                Next
            ElseIf kind = 1 Then
                ' Shifted chain + optional tail cycle.
                Dim shift = rng.Next(1, Math.Max(2, n \ 2))
                For i = 0 To n - 1
                    Dim src = "c" & i.ToString(CultureInfo.InvariantCulture) & ".dat"
                    Dim dstIdx = i + shift
                    If rng.Next(4) = 0 AndAlso i >= n - 2 Then dstIdx = rng.Next(n)
                    Dim dst = "c" & dstIdx.ToString(CultureInfo.InvariantCulture) & ".dat"
                    addRow(Path.Combine(randDir, src), Path.Combine(randDir, dst), False, "ok")
                Next
            ElseIf kind = 2 Then
                ' Random targets including batch clashes and real disk clashes.
                For i = 0 To n - 1
                    Dim src = "r" & i.ToString(CultureInfo.InvariantCulture) & ".txt"
                    Dim dst As String
                    Dim r = rng.Next(10)
                    If r = 0 Then
                        dst = "disk" & rng.Next(3).ToString(CultureInfo.InvariantCulture) & ".txt"
                    ElseIf r <= 3 Then
                        dst = "r" & rng.Next(Math.Max(1, n \ 2)).ToString(CultureInfo.InvariantCulture) & ".txt"
                    Else
                        dst = "u" & i.ToString(CultureInfo.InvariantCulture) & ".txt"
                    End If
                    Dim st = If(String.Equals(src, dst, StringComparison.Ordinal), "same", "ok")
                    addRow(Path.Combine(randDir, src), Path.Combine(randDir, dst), False, st)
                Next
            ElseIf kind = 3 Then
                ' Folders and nested children.
                Dim fCount = Math.Max(1, rng.Next(1, Math.Min(5, n)))
                For i = 0 To fCount - 1
                    Dim fp = Path.Combine(randDir, "dir" & i.ToString(CultureInfo.InvariantCulture))
                    addRow(fp, fp & "_2", True, "ok")
                Next
                For i = fCount To n - 1
                    Dim parentIdx = rng.Next(fCount + 1)
                    Dim p = If(parentIdx < fCount,
                               Path.Combine(randDir, "dir" & parentIdx.ToString(CultureInfo.InvariantCulture), If(rng.Next(2) = 0, "sub\leaf" & i.ToString(CultureInfo.InvariantCulture), "leaf" & i.ToString(CultureInfo.InvariantCulture))),
                               Path.Combine(randDir, "outside" & i.ToString(CultureInfo.InvariantCulture)))
                    addRow(p, p & "_2", rng.Next(4) = 0, "ok")
                Next
            Else
                ' Mixed statuses with case-only, same, stale, and cycle subset.
                Dim cycLen = Math.Max(2, rng.Next(2, Math.Min(6, n + 1)))
                For i = 0 To cycLen - 1
                    Dim src = "m" & i.ToString(CultureInfo.InvariantCulture) & ".log"
                    Dim dst = "m" & ((i + 1) Mod cycLen).ToString(CultureInfo.InvariantCulture) & ".log"
                    addRow(Path.Combine(randDir, src), Path.Combine(randDir, dst), False, "ok")
                Next
                For i = cycLen To n - 1
                    Dim src = "x" & i.ToString(CultureInfo.InvariantCulture) & ".log"
                    Dim pick = rng.Next(4)
                    If pick = 0 Then
                        addRow(Path.Combine(randDir, src), Path.Combine(randDir, src), False, "same")
                    ElseIf pick = 1 Then
                        addRow(Path.Combine(randDir, src), Path.Combine(randDir, src.ToUpperInvariant()), False, "ok")
                    ElseIf pick = 2 Then
                        addRow(Path.Combine(randDir, src), Path.Combine(randDir, "x" & i.ToString(CultureInfo.InvariantCulture) & "-n.log"), False, "ok")
                    Else
                        addRow(Path.Combine(randDir, src), Path.Combine(randDir, src), False, "stale")
                    End If
                Next
            End If

            ' Compare MarkClashes via MultiRename.Preview is tested via direct call on MarkClashes through Recheck?
            ' Build a RenameOptions-independent check: run Preview only when status is deterministic, or use Reflection to call MarkClashes directly.
            Dim markMethod = GetType(MultiRename).GetMethod("MarkClashes", Reflection.BindingFlags.NonPublic Or Reflection.BindingFlags.Static)
            OldMarkClashes(oldRows)
            markMethod.Invoke(Nothing, New Object() {newRowsSnap, snap})
            markMethod.Invoke(Nothing, New Object() {newRowsDisk, Nothing})
            clashPlans += 1

            Dim clashOk = True
            For i = 0 To oldRows.Count - 1
                If oldRows(i).Status <> newRowsSnap(i).Status OrElse oldRows(i).Status <> newRowsDisk(i).Status Then
                    mismatches += 1
                    If firstDetail.Length = 0 Then
                        firstDetail = $"trial={trial} kind={kind} row={i} old={oldRows(i).Status} snap={newRowsSnap(i).Status} disk={newRowsDisk(i).Status}"
                    End If
                    clashOk = False
                    Exit For
                End If
            Next

            If clashOk AndAlso MultiRename.CanStart(oldRows) Then
                movePlans += 1
                Dim oldTok = 0
                Dim newTok = 0
                Dim expected = OldMoves(oldRows, Function()
                                                     oldTok += 1
                                                     Return "t" & oldTok.ToString(CultureInfo.InvariantCulture)
                                                 End Function)
                Dim actual = MultiRename.Moves(newRowsSnap, Function()
                                                                newTok += 1
                                                                Return "t" & newTok.ToString(CultureInfo.InvariantCulture)
                                                            End Function)
                If newTok > 0 Then cyclePlans += 1
                If expected.Count <> actual.Count Then
                    mismatches += 1
                    If firstDetail.Length = 0 Then firstDetail = $"trial={trial} kind={kind} moves count expected={expected.Count} actual={actual.Count}"
                Else
                    For i = 0 To expected.Count - 1
                        If Not String.Equals(expected(i).Item1, actual(i).Item1, StringComparison.OrdinalIgnoreCase) OrElse
                           Not String.Equals(expected(i).Item2, actual(i).Item2, StringComparison.OrdinalIgnoreCase) Then
                            mismatches += 1
                            If firstDetail.Length = 0 Then
                                firstDetail = $"trial={trial} kind={kind} move={i} exp={expected(i).Item1}>{expected(i).Item2} act={actual(i).Item1}>{actual(i).Item2}"
                            End If
                            Exit For
                        End If
                    Next
                End If
            End If
        Next

        SelfTest.Check("mren:1000-random-plans-parity",
                       mismatches = 0 AndAlso clashPlans = 1000 AndAlso movePlans > 0 AndAlso cyclePlans > 0,
                       $"clashPlans={clashPlans} movePlans={movePlans} cyclePlans={cyclePlans} mismatches={mismatches}" &
                       If(firstDetail.Length = 0, "", " (" & firstDetail & ")"))
    End Sub

End Module
