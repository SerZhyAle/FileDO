Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes

' The file operations' part of filedo_commander.exe --selftest (FILEDO-0404). Static rows prove the
' plans (one chain per action, never an overwrite, the 2,000-item batch), the run store (Ctrl+Z takes the
' newest own run, a closed Commander's runs are settled or marked cut-off), the questions' defaults, drop
' effects and names. The run rows start the real filedo.exe (FILEDO_CLI, else beside Commander, where
' FileDO is installed or on PATH) only inside the self-test's scratch folder under %TEMP%, never on a
' data volume, and take back everything they did.
Friend Module SelfTestRuns

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "runs")
        Directory.CreateDirectory(root)
        CheckPlans(root)
        CheckStore(root)
        CheckQuestions(root)
        CheckDropAndNames()
        CheckWindowWiring(root)
        SelfTestJobs.Run(root)
        Dim exe = FindCli()
        If exe Is Nothing Then
            Check("runs:filedo-found", False, "no filedo.exe: set FILEDO_CLI or put FileDO beside Commander")
            Return
        End If
        RunsCopyAndUndo(root, exe)
        RunsBinAndClash(root, exe)
        RunsBigAndStop(root, exe)
    End Sub

    Friend Function FindCli() As String
        Dim chosen = Environment.GetEnvironmentVariable("FILEDO_CLI")
        If Not String.IsNullOrEmpty(chosen) AndAlso File.Exists(chosen) Then Return chosen
        Dim found = CommandLineRun.FindFileDoCli()
        If found IsNot Nothing Then Return found
        For Each folderOnPath In If(Environment.GetEnvironmentVariable("PATH"), "").Split(";"c)
            Try
                Dim candidate = Path.Combine(folderOnPath.Trim(), "filedo.exe")
                If folderOnPath.Trim().Length > 0 AndAlso File.Exists(candidate) Then Return candidate
            Catch
            End Try
        Next
        Return Nothing
    End Function

    Private Function MakeFiles(folder As String, count As Integer, Optional prefix As String = "f") As List(Of String)
        Directory.CreateDirectory(folder)
        Dim list As New List(Of String)()
        For i = 0 To count - 1
            Dim p = Path.Combine(folder, prefix & i.ToString("D4", Globalization.CultureInfo.InvariantCulture) & ".txt")
            File.WriteAllText(p, "selftest " & i.ToString(Globalization.CultureInfo.InvariantCulture))
            list.Add(p)
        Next
        Return list
    End Function

    Private Function Has(stepArgs As String(), ParamArray words As String()) As Boolean
        Return words.All(Function(w) stepArgs.Contains(w))
    End Function

    ' ---- plans ------------------------------------------------------------------------------------

    Private Sub CheckPlans(root As String)
        Dim src = Path.Combine(root, "plan-src")
        Dim files = MakeFiles(src, 2)
        Dim sub_ = Path.Combine(src, "sub")
        MakeFiles(sub_, 1)
        Dim dst = Path.Combine(root, "plan-dst")
        Directory.CreateDirectory(dst)

        Dim copy = RunPlanner.Copy({files(0), sub_}, dst)
        Check("runs:plan-copy-one-step-per-item", copy.Steps.Count = 2 AndAlso
              copy.Steps(0).SequenceEqual({"copy", files(0), dst}) AndAlso copy.Steps(1).SequenceEqual({"copy", sub_, Path.Combine(dst, "sub")}),
              String.Join(" | ", copy.Steps.Select(Function(s) String.Join(" ", s))))
        Dim fresh = RunPlanner.Copy({files(0)}, Path.Combine(root, "plan-new"))
        Check("runs:plan-copy-makes-destination", fresh.Steps.Count = 2 AndAlso fresh.Steps(0)(0) = "mkdir")

        Dim move = RunPlanner.Move({files(0), files(1)}, dst)
        Dim m = move.Steps.Last()
        Check("runs:plan-move-keeps", move.Steps.Count = 1 AndAlso m(0) = "move" AndAlso Has(m, "--yes", "--on-conflict", "keep", "to") AndAlso
              Not m.Any(Function(a) a.Equals("--replace", StringComparison.OrdinalIgnoreCase) OrElse a.Equals("replace", StringComparison.OrdinalIgnoreCase)),
              String.Join(" ", m))

        Dim bin = RunPlanner.Delete({files(0)}, False).Steps.Single()
        Dim gone = RunPlanner.Delete({files(0)}, True).Steps.Single()
        Check("runs:plan-delete", bin(0) = "delete" AndAlso Has(bin, "--yes") AndAlso Not bin.Contains("--permanent") AndAlso Has(gone, "--permanent"))

        Dim attrib = RunPlanner.Attributes({files(0), files(1)}, {"+r", "-h"}, True).Steps.Single()
        Check("runs:plan-attrib", attrib.SequenceEqual({"attrib", files(0), files(1), "+r", "-h", "--recurse"}), String.Join(" ", attrib))
        Dim touch = RunPlanner.Dates({files(0)}, New DateTime(2020, 1, 2, 3, 4, 5), True, True, False, False).Steps.Single()
        Check("runs:plan-touch", touch.SequenceEqual({"touch", files(0), "--date", "2020-01-02 03:04:05", "--modified", "--created"}), String.Join(" ", touch))

        Dim rename = RunPlanner.Rename(files(0), Path.Combine(src, "renamed.txt")).Steps.Single()
        Check("runs:plan-rename-is-move", rename.SequenceEqual({"move", files(0), Path.Combine(src, "renamed.txt"), "--yes"}))

        Dim undoArgs = RunPlanner.Undo(42).Arguments("c.json", "e.jsonl", "s.stop")
        Dim chainArgs = copy.Arguments("c.json", "e.jsonl", "s.stop")
        Check("runs:plan-arguments", undoArgs.SequenceEqual({"--events", "e.jsonl", "--stop-file", "s.stop", "undo", "42", "--json"}) AndAlso
              chainArgs.SequenceEqual({"--events", "e.jsonl", "--stop-file", "s.stop", "chain", "--file", "c.json", "--json"}))

        Dim json = JsonNode.Parse(copy.ChainJson())
        Check("runs:plan-chain-json", json("continueOnError").GetValue(Of Boolean)() AndAlso json("steps").AsArray().Count = 2 AndAlso
              json("steps")(1)("args")(2).GetValue(Of String)() = Path.Combine(dst, "sub"))

        ' A destination that holds a file of the same name, and a merged folder with one file there already.
        File.WriteAllText(Path.Combine(dst, Path.GetFileName(files(0))), "other")
        Directory.CreateDirectory(Path.Combine(dst, "sub"))
        Dim inner = Directory.GetFiles(sub_)(0)
        File.WriteAllText(Path.Combine(dst, "sub", Path.GetFileName(inner)), "other")
        Dim clash = RunPlanner.Copy({files(0), files(1), sub_}, dst)
        Check("runs:plan-does-not-look", Not clash.ClashesSearched AndAlso clash.Clashes.Count = 0 AndAlso clash.FoldersListed = 0)
        RunPlanner.FindClashes(clash)
        RunPlanner.FindClashes(clash)
        Check("runs:plan-clash-folders-listed-once", clash.FoldersListed = 2, clash.FoldersListed.ToString(Globalization.CultureInfo.InvariantCulture))
        Check("runs:plan-clashes-listed", clash.Clashes.Count = 2 AndAlso clash.ClashesComplete AndAlso
              clash.Clashes.Contains(Path.Combine(dst, Path.GetFileName(files(0)))) AndAlso
              clash.Clashes.Contains(Path.Combine(dst, "sub", Path.GetFileName(inner))), String.Join("; ", clash.Clashes))

        ' FILEDO-0751: keep-tree targets are the paths relative to the base
        ' under the destination; missing folders are made parents-first, each
        ' file copies into its tree folder, and the common root is the base.
        Dim treeSrc = {files(0), Path.Combine(sub_, Path.GetFileName(inner))}
        Dim tree = RunPlanner.Copy(treeSrc, dst, True, src)
        Check("runs:plan-keep-tree-targets", RunPlanner.CommonRoot(treeSrc) = src AndAlso
              RunPlanner.CopyTarget(tree, files(0)) = Path.Combine(dst, Path.GetFileName(files(0))) AndAlso
              RunPlanner.CopyTarget(tree, treeSrc(1)) = Path.Combine(dst, "sub", Path.GetFileName(inner)) AndAlso
              RunPlanner.CopyTarget(tree, Path.Combine(root, "elsewhere.txt")) = "" AndAlso
              tree.Steps.Count = 3 AndAlso
              tree.Steps(0).SequenceEqual({"mkdir", Path.Combine(dst, "sub")}) AndAlso
              tree.Steps(1).SequenceEqual({"copy", files(0), dst}) AndAlso
              tree.Steps(2).SequenceEqual({"copy", treeSrc(1), Path.Combine(dst, "sub")}),
              String.Join(" | ", tree.Steps.Select(Function(s) String.Join(" ", s))))
    End Sub

    ' ---- store ------------------------------------------------------------------------------------

    Friend Sub CheckStore(root As String)
        Dim store As New RunStore(Path.Combine(root, "store-static"))
        Dim t0 = DateTime.UtcNow.AddMinutes(-10)
        Dim records = {
            New RunRecord() With {.Id = "a", .Kind = RunKind.Copy, .Started = t0, .State = "done", .FileDoRun = 10},
            New RunRecord() With {.Id = "b", .Kind = RunKind.Move, .Started = t0.AddMinutes(1), .State = "undone", .FileDoRun = 11},
            New RunRecord() With {.Id = "c", .Kind = RunKind.Delete, .Started = t0.AddMinutes(2), .State = "running", .FileDoRun = 12, .Pid = 0},
            New RunRecord() With {.Id = "d", .Kind = RunKind.Undo, .Started = t0.AddMinutes(3), .State = "done", .FileDoRun = 13},
            New RunRecord() With {.Id = "e", .Kind = RunKind.Copy, .Started = t0.AddMinutes(4), .State = "running", .Pid = 0}
        }
        For Each r In records
            store.Save(r)
        Next
        Dim last = store.LastUndoable()
        Check("runs:store-last-own-undoable", last IsNot Nothing AndAlso last.Id = "a", If(last?.Id, "none"))
        ' "c" ended while no Commander watched: its events file has the result; "e" has none: cut off.
        File.WriteAllText(store.PathOf("c", ".events.jsonl"),
                          "{""schemaVersion"":1,""kind"":""run"",""data"":{}}" & vbLf &
                          "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Done"",""numbers"":{""runId"":77}}}" & vbLf)
        Dim cut = store.Settle()
        Dim c = store.Load("c")
        Dim e = store.Load("e")
        Check("runs:store-settled-from-events", c IsNot Nothing AndAlso c.State = "done" AndAlso c.FileDoRun = 77, If(c?.State, "none"))
        Check("runs:store-cut-off-kept", cut.Count = 1 AndAlso cut(0).Id = "e" AndAlso e IsNot Nothing AndAlso e.State = "cut-off")
        Dim settledLast = store.LastUndoable()
        Check("runs:store-ctrl-z-newest", settledLast IsNot Nothing AndAlso settledLast.Id = "c", If(settledLast?.Id, "none"))
        store.Prune(2)
        Check("runs:store-prune", store.All().Count = 2)

        ' FILEDO-1989: default RunStore during self-tests is isolated away from the real profile.
        Dim defaultRuns = Path.GetFullPath(RunStore.OpenDefault().Folder)
        Dim realRuns = Path.GetFullPath(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "FileDO", "Commander", "runs"))
        Dim tempRoot = Path.GetFullPath(Path.GetTempPath()).TrimEnd(Path.DirectorySeparatorChar) & Path.DirectorySeparatorChar
        Check("runs:store-selftest-isolated",
              defaultRuns.StartsWith(tempRoot, StringComparison.OrdinalIgnoreCase) AndAlso
              defaultRuns.Contains("filedo_commander_selftest_", StringComparison.OrdinalIgnoreCase) AndAlso
              Not String.Equals(defaultRuns, realRuns, StringComparison.OrdinalIgnoreCase),
              defaultRuns)

        ' FILEDO-1989: dead hosted records (dead card process or aged cardless with dead host) are settled and pruned,
        ' including .items.txt and .items.chain.json sidecars, while real completed runs remain untouched.
        Dim deadCards = Path.Combine(root, "cards-dead")
        Directory.CreateDirectory(deadCards)
        File.WriteAllText(Path.Combine(deadCards, "dead-card.json"), "{""state"":""running"",""pid"":99999,""pidStart"":12345}")
        Dim deadStore As New RunStore(Path.Combine(root, "store-hosted-dead")) With {
            .CardsDir = deadCards,
            .IsHostAlive = Function() False,
            .IsProcessAlive = Function(pid, start) False
        }
        Dim oldTime = DateTime.UtcNow.AddDays(-2)
        Dim recDeadCard As New RunRecord() With {.Id = "20261201-100000-000-1-1", .Kind = RunKind.Copy, .Started = oldTime, .State = "running", .HostRunId = "dead-card"}
        Dim recOldNoCard As New RunRecord() With {.Id = "20261201-100000-000-1-2", .Kind = RunKind.Copy, .Started = oldTime, .State = "running", .HostRunId = "t1"}
        Dim recRealDone As New RunRecord() With {.Id = "20261130-100000-000-1-1", .Kind = RunKind.Copy, .Started = DateTime.UtcNow.AddDays(-3), .State = "done", .FileDoRun = 50}
        deadStore.Save(recDeadCard)
        deadStore.Save(recOldNoCard)
        deadStore.Save(recRealDone)
        File.WriteAllText(deadStore.PathOf(recDeadCard.Id, ".items.txt"), "x")
        File.WriteAllText(deadStore.PathOf(recDeadCard.Id, ".items.chain.json"), "{}")
        Dim deadCut = deadStore.Settle()
        Dim bothCut = deadCut.Count = 2 AndAlso deadStore.Load(recDeadCard.Id)?.State = "cut-off" AndAlso deadStore.Load(recOldNoCard.Id)?.State = "cut-off"
        deadStore.Prune()
        Dim deadGone = Not File.Exists(deadStore.PathOf(recDeadCard.Id, ".json")) AndAlso
                       Not File.Exists(deadStore.PathOf(recDeadCard.Id, ".items.txt")) AndAlso
                       Not File.Exists(deadStore.PathOf(recDeadCard.Id, ".items.chain.json")) AndAlso
                       Not File.Exists(deadStore.PathOf(recOldNoCard.Id, ".json"))
        Dim realAfter = deadStore.Load(recRealDone.Id)
        Dim realKept = realAfter IsNot Nothing AndAlso realAfter.State = "done" AndAlso realAfter.FileDoRun = 50
        Check("runs:store-hosted-dead-settled-and-pruned", bothCut AndAlso deadGone AndAlso realKept,
              $"cut={deadCut.Count} deadGone={deadGone} realKept={realKept}")

        ' FILEDO-1989: live hosted records (real live process card and old cardless with live host) stay untouched.
        Dim liveCards = Path.Combine(root, "cards-live")
        Directory.CreateDirectory(liveCards)
        Dim selfProc = Process.GetCurrentProcess()
        Dim selfStart = selfProc.StartTime.ToFileTimeUtc()
        File.WriteAllText(Path.Combine(liveCards, "live-card.json"),
                          "{""state"":""running"",""pid"":" & selfProc.Id.ToString(Globalization.CultureInfo.InvariantCulture) &
                          ",""pidStart"":" & selfStart.ToString(Globalization.CultureInfo.InvariantCulture) & "}")
        Dim liveStore As New RunStore(Path.Combine(root, "store-hosted-live")) With {
            .CardsDir = liveCards,
            .IsHostAlive = Function() True
        }
        Dim recLiveCard As New RunRecord() With {.Id = "20261201-110000-000-1-1", .Kind = RunKind.Copy, .Started = oldTime, .State = "running", .HostRunId = "live-card"}
        Dim recLiveHost As New RunRecord() With {.Id = "20261201-110000-000-1-2", .Kind = RunKind.Copy, .Started = oldTime, .State = "running", .HostRunId = "t2"}
        liveStore.Save(recLiveCard)
        liveStore.Save(recLiveHost)
        Dim liveCut = liveStore.Settle()
        liveStore.Prune()
        Check("runs:store-hosted-live-untouched",
              liveCut.Count = 0 AndAlso liveStore.Load(recLiveCard.Id)?.State = "running" AndAlso liveStore.Load(recLiveHost.Id)?.State = "running",
              $"cut={liveCut.Count}")

        ' FILEDO-1989: with 1,000 records, LastUndoable reads newest first and completes in <= 5 ms without reading all files.
        Dim perfStore As New RunStore(Path.Combine(root, "store-perf-1000"))
        Dim firstId = ""
        Dim perfBase = DateTime.UtcNow.AddHours(-2)
        For i = 1 To 1000
            Dim id = perfStore.NewId()
            If i = 1 Then firstId = id
            Dim rec As New RunRecord() With {
                .Id = id,
                .Kind = If(i >= 998, RunKind.Undo, RunKind.Copy),
                .Started = perfBase.AddMilliseconds(i),
                .State = If(i = 995, "done", If(i <= 994, "running", "done")),
                .FileDoRun = If(i = 995, 995L, If(i >= 998, CLng(i), 0L))
            }
            perfStore.Save(rec)
        Next
        perfStore.Load(firstId)
        Dim sw = Diagnostics.Stopwatch.StartNew()
        Dim foundUndo = perfStore.LastUndoable()
        sw.Stop()
        Dim undoFilesRead = perfStore.LastFilesRead
        Dim newestNonUndo = perfStore.FindLast(Function(r) r.Kind <> RunKind.Undo)
        Dim nonUndoFilesRead = perfStore.LastFilesRead
        Dim byRun = perfStore.FindUndoableByFileDoRun(995L)
        Check("runs:store-last-undoable-1000-fast",
              foundUndo IsNot Nothing AndAlso foundUndo.FileDoRun = 995L AndAlso
              undoFilesRead <= 10 AndAlso sw.ElapsedMilliseconds <= 5 AndAlso
              newestNonUndo IsNot Nothing AndAlso newestNonUndo.Kind <> RunKind.Undo AndAlso nonUndoFilesRead <= 5 AndAlso
              byRun.Count = 1 AndAlso byRun(0).FileDoRun = 995L,
              $"run={If(foundUndo?.FileDoRun, -1)} read={undoFilesRead} ms={sw.ElapsedMilliseconds} nonUndoRead={nonUndoFilesRead} byRun={byRun.Count}")
    End Sub

    Private Sub CheckQuestions(root As String)
        Dim settings As New SettingsStore(Path.Combine(root, "questions"), "SELFTEST-PC")
        Dim allAsk = Questions.All.All(Function(k) Questions.Asks(settings.SharedPart, k))
        settings.SharedPart.SetString(Questions.DeleteForGood, "no")
        Check("runs:questions-ask", allAsk AndAlso Questions.All.Length = 4 AndAlso Not Questions.Asks(settings.SharedPart, Questions.DeleteForGood))
        Dim emptyDir = Path.Combine(Path.GetTempPath(), "filedo_cmd_empty_" & Guid.NewGuid().ToString("N"))
        Directory.CreateDirectory(emptyDir)
        Try
            Dim uncOk = CommanderWindow.HasUncPath({"\\server\share\file.txt"}) AndAlso Not CommanderWindow.HasUncPath({emptyDir})
            Dim probeOk = Not CommanderWindow.AnyFolderHasContentAsync({emptyDir}, 2000).GetAwaiter().GetResult()
            Check("delete:probe-off-ui-thread", uncOk AndAlso probeOk)
        Finally
            Try : Directory.Delete(emptyDir, True) : Catch : End Try
        End Try
    End Sub

    Private Sub CheckDropAndNames()
        Dim both = DragDropEffects.Copy Or DragDropEffects.Move
        Dim src = {"C:\a\x.txt"}
        Check("runs:drop-effects",
              CommanderWindow.DropEffectFor(src, "C:\b", DragDropKeyStates.None, both) = DragDropEffects.Move AndAlso
              CommanderWindow.DropEffectFor(src, "D:\b", DragDropKeyStates.None, both) = DragDropEffects.Copy AndAlso
              CommanderWindow.DropEffectFor(src, "C:\b", DragDropKeyStates.ControlKey, both) = DragDropEffects.Copy AndAlso
              CommanderWindow.DropEffectFor(src, "D:\b", DragDropKeyStates.ShiftKey, both) = DragDropEffects.Move AndAlso
              CommanderWindow.DropEffectFor(src, "C:\b", DragDropKeyStates.None, DragDropEffects.Copy) = DragDropEffects.Copy)
        Check("runs:names",
              CommanderWindow.ValidName("report.txt", False) AndAlso Not CommanderWindow.ValidName("a:b", False) AndAlso
              Not CommanderWindow.ValidName("a\b", False) AndAlso CommanderWindow.ValidName("a\b", True) AndAlso
              Not CommanderWindow.ValidName("..", False) AndAlso Not CommanderWindow.ValidName("  ", True))
        Check("runs:destination-typed",
              CommanderWindow.ResolveFolder("C:\a", "  ""D:\x""  ") = "D:\x" AndAlso CommanderWindow.ResolveFolder("C:\a", "b") = "C:\a\b" AndAlso
              CommanderWindow.ResolveFolder("C:\a", "  ") Is Nothing AndAlso CommanderWindow.SamePath("C:\a\", "c:\A"))
        ' FILEDO-0641 (OPS-04): reject destinations equal to or inside a source folder without tripping on sibling prefixes.
        Check("runs:refuse-copy-into-own-subfolder",
              CommanderWindow.IsSameOrInside("C:\a", "C:\a") AndAlso
              CommanderWindow.IsSameOrInside("C:\a\", "c:\A") AndAlso
              CommanderWindow.IsSameOrInside("C:\a", "C:\a\sub") AndAlso
              CommanderWindow.IsSameOrInside("C:\a", "C:\a\sub\deep") AndAlso
              Not CommanderWindow.IsSameOrInside("C:\a", "C:\ab") AndAlso
              Not CommanderWindow.IsSameOrInside("C:\a", "C:\b") AndAlso
              Not CommanderWindow.IsSameOrInside("C:\a", "D:\a\sub") AndAlso
              Not CommanderWindow.IsSameOrInside("", "C:\a") AndAlso
              Not CommanderWindow.IsSameOrInside("C:\a", ""))
    End Sub

    ' Every M1 file action has its handler; the run line sits right above the Sort to bar, and that one above the row of the F-key bar (FILEDO-1149).
    Private Sub CheckWindowWiring(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "window"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Dim ids = {"files.copy", "files.move", "files.delete", "files.deleteNow", "files.deleteCursor", "folder.new", "folder.newInTarget",
                   "file.rename", "files.copyHere", "run.undo", "file.view", "file.edit", "files.copyNames", "files.copyNamesOnly",
                   "app.console", "app.powershell", "file.properties", "files.attributes", "files.dates", "clip.copy", "clip.cut", "clip.paste"}
        Dim idle = ids.Where(Function(id) Not w.Actions.Find(id).CanRun).ToList()
        Check("runs:actions-attached", idle.Count = 0, String.Join(", ", idle))
        Dim rootPanel = TryCast(w.RunLine.Parent, DockPanel)
        Dim order = If(rootPanel Is Nothing, -1, rootPanel.Children.IndexOf(w.RunLine) - rootPanel.Children.IndexOf(TryCast(w.FKeyBar.Parent, UIElement)))
        Check("runs:line-above-fkeys", order = 2 AndAlso w.RunLine.Visibility = Visibility.Collapsed AndAlso
              DockPanel.GetDock(w.RunLine) = Dock.Bottom, "order=" & order.ToString(Globalization.CultureInfo.InvariantCulture))
        Dim plan = RunPlanner.Copy(Enumerable.Range(0, 3).Select(Function(i) "C:\x\" & i.ToString(Globalization.CultureInfo.InvariantCulture)).ToList(), "D:\y")
        Check("runs:line-says-what", w.Describe(plan).Contains("D:\y") AndAlso w.Describe(plan).Contains("3"), w.Describe(plan))
        w.Close()
    End Sub

    ' ---- real runs in the scratch folder ----------------------------------------------------------

    Friend Function RunNow(plan As RunPlan, store As RunStore, exe As String) As RunRecord
        Dim run = RunProcess.Start(plan, store, exe)
        If run Is Nothing Then Return New RunRecord() With {.State = "not-started"}
        Return run.WaitAsync().GetAwaiter().GetResult()
    End Function

    ' Ctrl+Z exactly as the window does it: the newest own undoable record, then "undone".
    Friend Function UndoLast(store As RunStore, exe As String) As Tuple(Of RunRecord, RunRecord)
        Dim last = store.LastUndoable()
        If last Is Nothing Then Return Tuple.Create(CType(Nothing, RunRecord), New RunRecord() With {.State = "nothing"})
        Dim r = RunNow(RunPlanner.Undo(last.FileDoRun), store, exe)
        If r.State = "done" Then
            last.State = "undone"
            store.Save(last)
        End If
        Return Tuple.Create(last, r)
    End Function

    Private Function FileCount(folder As String) As Integer
        Return If(Directory.Exists(folder), Directory.GetFiles(folder, "*", SearchOption.AllDirectories).Length, 0)
    End Function

    ' Three groups, each with its own store, so each can also run alone (each under five seconds).
    Friend Sub RunsCopyAndUndo(root As String, exe As String)
        Dim store As New RunStore(Path.Combine(root, "store-copy"))

        ' F5 of 50 items: one filedo.exe, one chain, one undo id.
        Dim src = Path.Combine(root, "src")
        Dim fifty = MakeFiles(src, 50)
        Dim dst = Path.Combine(root, "dst")
        Directory.CreateDirectory(dst)
        Dim plan = RunPlanner.Copy(fifty, dst)
        Dim copied = RunNow(plan, store, exe)
        Check("runs:copy-50-one-run", copied.State = "done" AndAlso copied.FileDoRun > 0 AndAlso plan.Steps.Count = 50 AndAlso
              FileCount(dst) = 50 AndAlso store.All().Count = 1,
              copied.State & " run " & copied.FileDoRun & " files " & FileCount(dst) & " " & copied.Message)

        ' Another program's FileDO run meanwhile: never in Commander's store, never undone by Ctrl+Z.
        Dim other = Path.Combine(root, "other")
        Directory.CreateDirectory(other)
        Dim info As New ProcessStartInfo(exe) With {.UseShellExecute = False, .CreateNoWindow = True, .RedirectStandardOutput = True}
        For Each a In {"copy", fifty(0), other, "nohist", "--json"}
            info.ArgumentList.Add(a)
        Next
        Using p = Process.Start(info)
            p.StandardOutput.ReadToEnd()
            p.WaitForExit()
        End Using
        Dim undone = UndoLast(store, exe)
        Check("runs:undo-removes-copies", undone.Item1 IsNot Nothing AndAlso undone.Item1.Id = copied.Id AndAlso undone.Item2.State = "done" AndAlso
              FileCount(dst) = 0 AndAlso FileCount(src) = 50, undone.Item2.State & " left " & FileCount(dst) & " " & undone.Item2.Message)
        Check("runs:other-run-untouched", FileCount(other) = 1 AndAlso store.LastUndoable() Is Nothing)

    End Sub

    Friend Sub RunsBinAndClash(root As String, exe As String)
        Dim store As New RunStore(Path.Combine(root, "store-bin"))
        Dim src = Path.Combine(root, "src2")
        Dim fifty = MakeFiles(src, 3)
        ' F8: to the Recycle Bin, then Ctrl+Z brings the files back.
        Dim binDir = Path.Combine(root, "bin")
        Dim three = MakeFiles(binDir, 3, "d")
        Dim deleted = RunNow(RunPlanner.Delete(three, False), store, exe)
        Dim goneOk = deleted.State = "done" AndAlso deleted.FileDoRun > 0 AndAlso FileCount(binDir) = 0
        Dim back = UndoLast(store, exe)
        Check("runs:delete-bin-and-back", goneOk AndAlso back.Item2.State = "done" AndAlso three.All(Function(f) File.Exists(f)),
              deleted.State & "/" & back.Item2.State & " " & FileCount(binDir))

        ' A clash: the file at the destination is kept as it was and listed; a move keeps both.
        Dim clashDst = Path.Combine(root, "clash")
        Directory.CreateDirectory(clashDst)
        Dim keepCopy = Path.Combine(clashDst, Path.GetFileName(fifty(1)))
        Dim keepMove = Path.Combine(clashDst, Path.GetFileName(fifty(2)))
        File.WriteAllText(keepCopy, "kept by the copy - a longer text")
        File.WriteAllText(keepMove, "kept by the move - a longer text")
        Dim cp = RunPlanner.Copy({fifty(1)}, clashDst)
        RunPlanner.FindClashes(cp)
        Dim cr = RunNow(cp, store, exe)
        Dim mp = RunPlanner.Move({fifty(2)}, clashDst)
        RunPlanner.FindClashes(mp)
        Dim mr = RunNow(mp, store, exe)
        Check("runs:clash-kept-listed", cr.State = "done" AndAlso cr.ClashCount = 1 AndAlso cr.Clashes.Contains(keepCopy) AndAlso
              File.ReadAllText(keepCopy) = "kept by the copy - a longer text" AndAlso mr.ClashCount = 1 AndAlso
              File.ReadAllText(keepMove) = "kept by the move - a longer text" AndAlso File.Exists(fifty(2)),
              cr.State & "/" & mr.State & " " & cr.Message)

    End Sub

    Friend Sub RunsBigAndStop(root As String, exe As String)
        Dim store As New RunStore(Path.Combine(root, "store-big"))
        ' 2,000 items: one chain of 2,000 steps in one process with a short command line; Stop ends it.
        Dim big = Path.Combine(root, "big")
        Dim many = MakeFiles(big, 2000, "b")
        Dim bigDst = Path.Combine(root, "bigdst")
        Directory.CreateDirectory(bigDst)
        Dim bigPlan = RunPlanner.Copy(many, bigDst)
        Dim run = RunProcess.Start(bigPlan, store, exe)
        Check("runs:2000-one-batch", run IsNot Nothing AndAlso bigPlan.Steps.Count = 2000 AndAlso run.CommandLine.Length < 1000 AndAlso
              bigPlan.ChainJson().Length < 4 * 1024 * 1024, If(run Is Nothing, "not started", run.CommandLine.Length & " chars"))
        If run Is Nothing Then Return
        Dim started = DateTime.UtcNow
        While FileCount(bigDst) = 0 AndAlso Not run.HasEnded AndAlso (DateTime.UtcNow - started).TotalSeconds < 5
            Threading.Thread.Sleep(20)
        End While
        run.Stop()
        Dim stopped = run.WaitAsync().GetAwaiter().GetResult()
        Dim copiedSoFar = FileCount(bigDst)
        Dim cleaned = UndoLast(store, exe)
        Check("runs:stop-ends-run", stopped.State = "stopped" AndAlso stopped.ExitCode.GetValueOrDefault() = 16 AndAlso stopped.FileDoRun > 0 AndAlso
              copiedSoFar < 2000 AndAlso cleaned.Item2.State = "done" AndAlso FileCount(bigDst) = 0,
              stopped.State & " exit " & stopped.ExitCode.GetValueOrDefault() & " copied " & copiedSoFar & " left " & FileCount(bigDst))
    End Sub
End Module
