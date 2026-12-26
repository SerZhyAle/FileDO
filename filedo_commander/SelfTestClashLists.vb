Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text

' FILEDO-0419: the three clash ways, the settled clash list as one job, retry the failed items only, and the
' undo list with the "who ran it" switch. Nothing here runs FileDO: the jobs go to the recording sink.
Friend Module SelfTestClashLists

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private Function Handed(sink As RecordingSink, before As Integer) As List(Of String)
        Dim got = sink.Requests.Skip(before).ToList()
        If got.Count <> 1 Then Return New List(Of String)()
        Return got(0).Handed.ToList()
    End Function

    Friend Sub Run(w As CommanderWindow, sink As RecordingSink, store As SettingsStore, folder As String)
        Dim src = Path.Combine(folder, "clash-src")
        Dim dst = Path.Combine(folder, "clash-dst")
        Directory.CreateDirectory(src)
        Directory.CreateDirectory(Path.Combine(src, "sub"))
        Directory.CreateDirectory(Path.Combine(dst, "sub"))
        For Each n In {"a.txt", "b.txt", "c.txt"}
            File.WriteAllText(Path.Combine(src, n), "new " & n)
        Next
        File.WriteAllText(Path.Combine(src, "sub", "x.txt"), "new x")
        File.WriteAllText(Path.Combine(dst, "a.txt"), "old a")
        File.WriteAllText(Path.Combine(dst, "sub", "x.txt"), "old x")
        Dim sources = {"a.txt", "b.txt", "c.txt", "sub"}.Select(Function(n) Path.Combine(src, n)).ToList()
        Dim answer As JobAnswer = Nothing

        ' The default way is "at the end": the command carries no clash rule; the run keeps and lists clashes.
        Dim before = sink.Requests.Count
        w.SubmitJob(RunPlanner.Copy(sources, dst), New JobChoice(), answer)
        Dim plain = Handed(sink, before)
        Check("clash:at-end-default", w.SavedClashWay() = ClashWay.AtEnd AndAlso plain.Count > 0 AndAlso plain(0) = "copy" AndAlso
                                      Not plain.Contains("--on-conflict"), String.Join(" ", plain))

        ' The clashing items are the exact source files that collide, including nested files inside a merged folder.
        File.WriteAllText(Path.Combine(src, "sub", "y.txt"), "new y")
        Dim nestedClash = Path.Combine(src, "sub", "x.txt")
        Dim items = ClashPlanner.ClashingItems(RunPlanner.Copy(sources, dst))
        Check("clash:items-of-plan", items.Count = 2 AndAlso items.Contains(sources(0)) AndAlso items.Contains(nestedClash), String.Join(", ", items))

        ' A fixed rule never asks: copy and move carry it.
        store.SharedPart.SetString(ClashPlanner.WaySetting, "fixed")
        store.SharedPart.SetString(ClashPlanner.RuleSetting, "replace")
        before = sink.Requests.Count
        w.SubmitJob(RunPlanner.Copy(sources, dst), New JobChoice() With {.Place = JobPlace.Queue, .QueueName = "Q"}, answer)
        Dim fixedCopy = Handed(sink, before)
        before = sink.Requests.Count
        w.SubmitJob(RunPlanner.Move(sources, dst), New JobChoice(), answer)
        Dim fixedMove = Handed(sink, before)
        Dim ruleOf = Function(a As List(Of String)) If(a.IndexOf("--on-conflict") >= 0 AndAlso a.IndexOf("--on-conflict") + 1 < a.Count, a(a.IndexOf("--on-conflict") + 1), "")
        Check("clash:fixed-rule", ruleOf(fixedCopy) = "replace" AndAlso ruleOf(fixedMove) = "replace" AndAlso
                                  fixedMove.Where(Function(x) x = "--on-conflict").Count() = 1,
              String.Join(" ", fixedCopy) & " | " & String.Join(" ", fixedMove))

        ' "Ask before a clash rule overwrites a file": only for a rule that replaces, and only until turned off.
        Dim clashing = RunPlanner.Copy(sources, dst)
        Dim asksReplace = w.AsksBeforeOverwrite(clashing, New JobChoice())
        store.SharedPart.SetString(Questions.Overwrite, "no")
        Dim asksOff = w.AsksBeforeOverwrite(clashing, New JobChoice())
        store.SharedPart.SetString(Questions.Overwrite, "")
        store.SharedPart.SetString(ClashPlanner.RuleSetting, "rename")
        Dim asksRename = w.AsksBeforeOverwrite(clashing, New JobChoice())
        store.SharedPart.SetString(ClashPlanner.RuleSetting, "replace")
        Check("clash:asks-before-overwrite", asksReplace AndAlso Not asksOff AndAlso Not asksRename,
              asksReplace & " " & asksOff & " " & asksRename)

        ' Check first: settled items by their decisions, the rest (including merged folder sub) with keep, one job;
        ' a skipped nested file leaves the folder in rest so non-clashing files inside it still copy.
        store.SharedPart.SetString(ClashPlanner.WaySetting, "first")
        Dim plan = RunPlanner.Copy(sources, dst)
        plan.Settled = New List(Of ClashItem) From {
            New ClashItem() With {.Item = sources(0), .Decision = ClashDecision.Replace},
            New ClashItem() With {.Item = nestedClash, .Decision = ClashDecision.Skip}}
        before = sink.Requests.Count
        w.SubmitJob(plan, New JobChoice() With {.Way = CopyWay.Safe}, answer)
        Dim checkedCmd = Handed(sink, before)
        Dim chainText = If(checkedCmd.Count = 3 AndAlso checkedCmd(0) = "chain" AndAlso File.Exists(checkedCmd(2)), File.ReadAllText(checkedCmd(2)), "")
        Dim restList = If(chainText = "", "", chainText.Split(""""c).FirstOrDefault(Function(s) s.EndsWith(".items.txt", StringComparison.OrdinalIgnoreCase)))
        Dim rest = If(String.IsNullOrEmpty(restList), New List(Of String)(), ClashPlanner.ReadList(restList.Replace("\\", "\")))
        Check("clash:check-first-one-job", chainText.Contains("""replace""") AndAlso chainText.Contains("""safecopy""") AndAlso
                                           chainText.Contains("""keep""") AndAlso rest.Count = 3 AndAlso
                                           Not rest.Contains(sources(0)) AndAlso rest.Contains(sources(3)),
              String.Join(" ", checkedCmd) & " | " & chainText)

        ' Check first with Verified mode and a replaced nested clash targets the matching subfolder with --verified.
        Dim nestedPlan = RunPlanner.Copy(sources, dst)
        nestedPlan.Settled = New List(Of ClashItem) From {
            New ClashItem() With {.Item = nestedClash, .Decision = ClashDecision.Replace}}
        before = sink.Requests.Count
        w.SubmitJob(nestedPlan, New JobChoice() With {.Way = CopyWay.Verified}, answer)
        Dim nestedCmd = Handed(sink, before)
        Dim nestedChain = If(nestedCmd.Count = 3 AndAlso nestedCmd(0) = "chain" AndAlso File.Exists(nestedCmd(2)), File.ReadAllText(nestedCmd(2)), "")
        Check("clash:check-first-nested-verified", nestedChain.Contains("""--verified""") AndAlso
                                                   nestedChain.Contains(Json(Path.Combine(dst, "sub"))) AndAlso
                                                   nestedChain.Contains("""replace"""),
              String.Join(" ", nestedCmd) & " | " & nestedChain)
        store.SharedPart.SetString(ClashPlanner.WaySetting, "end")

        ' "Replace for all" on a clash list: one copy with --on-conflict replace (old copies to the Recycle Bin).
        Dim all = ClashPlanner.SettledCommand(items.Select(Function(i) New ClashItem() With {.Item = i, .Decision = ClashDecision.Replace}),
                                              dst, False, Path.Combine(folder, "clash-redo"))
        Dim none = ClashPlanner.SettledCommand(items.Select(Function(i) New ClashItem() With {.Item = i}), dst, False, Path.Combine(folder, "clash-none"))
        Check("clash:replace-for-all", all IsNot Nothing AndAlso all(0) = "copy" AndAlso ruleOf(all) = "replace" AndAlso
                                       ClashPlanner.ReadList(all(2)).Count = 2 AndAlso none Is Nothing, If(all Is Nothing, "", String.Join(" ", all)))

        ' The result event names the lists and the undo number; retry runs only the failed list.
        Dim events = Path.Combine(folder, "clash-events.jsonl")
        Dim failed = Path.Combine(folder, "failed.lst")
        File.WriteAllText(failed, sources(1) & vbCrLf, New UTF8Encoding(False))
        File.WriteAllText(events, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Not proven"",""clashList"":" & Json(Path.Combine(folder, "clash.lst")) &
                                  ",""failedList"":" & Json(failed) & ",""undo"":{""runId"":4242}}}" & vbLf, New UTF8Encoding(False))
        Dim job As New StripJob() With {.EventsPath = events, .RunId = "r1", .CardState = "done", .Origin = "owner",
                                        .FinishedAt = DateTime.Now}
        job.Args.AddRange({"copy", "--items-from", "C:\x.txt", dst, "--keep-folder-dates"})
        JobFeed.ReadEvents(job)
        Dim retry = ClashPlanner.RetryCommand(job.Args, job.FailedList)
        Check("clash:retry-failed-only", job.FailedList = failed AndAlso job.ClashList.EndsWith("clash.lst") AndAlso job.UndoRun = 4242 AndAlso
                                         retry IsNot Nothing AndAlso String.Join(" ", retry) = "copy --items-from " & failed & " " & dst,
              If(retry Is Nothing, "", String.Join(" ", retry)))

        ' FILEDO-0751: keep-tree plans map clashes onto the tree, settle a
        ' nested clash into its tree folder, and carry the flags on retry.
        Dim treePlan = RunPlanner.Copy(sources, dst, True, src)
        Dim treeItems = ClashPlanner.ClashingItems(treePlan)
        Dim treeSteps = ClashPlanner.SettledSteps({New ClashItem() With {.Item = nestedClash, .Decision = ClashDecision.Replace}},
                                                  dst, False, Path.Combine(folder, "clash-tree"), CopyWay.Smart, sources, True, src)
        Dim treeStepsInferred = ClashPlanner.SettledSteps({New ClashItem() With {.Item = nestedClash, .Decision = ClashDecision.Replace}},
                                                          dst, False, Path.Combine(folder, "clash-tree-inferred"), CopyWay.Smart, sources, True, "")
        Dim treeStepsRedo = ClashPlanner.SettledSteps({New ClashItem() With {.Item = nestedClash, .Decision = ClashDecision.Replace}},
                                                      dst, False, Path.Combine(folder, "clash-tree-redo"), CopyWay.Smart, Nothing, True, src)
        Dim treeArgs = New List(Of String) From {"copy", "--items-from", "C:\x.txt", dst, "--keep-tree", "--base-root", src}
        Dim treeRetry = ClashPlanner.RetryCommand(treeArgs, failed)
        Check("clash:keep-tree-settle-retry", treeItems.Count = 2 AndAlso treeItems.Contains(sources(0)) AndAlso treeItems.Contains(nestedClash) AndAlso
              treeSteps.Count = 1 AndAlso treeSteps(0)(0) = "copy" AndAlso treeSteps(0)(3) = Path.Combine(dst, "sub") AndAlso
              treeStepsInferred.Count = 1 AndAlso treeStepsInferred(0)(3) = Path.Combine(dst, "sub") AndAlso
              treeStepsRedo.Count = 1 AndAlso treeStepsRedo(0)(3) = Path.Combine(dst, "sub") AndAlso
              treeRetry.SequenceEqual({"copy", "--items-from", failed, dst, "--keep-tree", "--base-root", src}) AndAlso
              ClashPlanner.KeepTreeOfArgs(treeArgs).Item1 AndAlso ClashPlanner.KeepTreeOfArgs(treeArgs).Item2 = src AndAlso
              Not ClashPlanner.KeepTreeOfArgs(job.Args).Item1,
              String.Join(" | ", treeSteps.Select(Function(s) String.Join(" ", s))) & " | " & String.Join(" ", treeRetry))

        ' The undo list shows the owner's own runs; a script's run appears only with the switch on.
        Dim script As New StripJob() With {.RunId = "r2", .CardState = "done", .Origin = "script", .UndoRun = 77, .FinishedAt = DateTime.Now}
        Dim jobs = New List(Of StripJob) From {job, script}
        Dim own = ClashPlanner.UndoRows(jobs, False)
        Dim everyone = ClashPlanner.UndoRows(jobs, True)
        Check("clash:undo-list-who-ran-it", own.Count = 1 AndAlso own(0).UndoRun = 4242 AndAlso everyone.Count = 2 AndAlso
                                            everyone.Any(Function(r) r.UndoRun = 77), own.Count & "/" & everyone.Count)
        Check("clash:undo-list-action", w.Actions.Find("run.undoList") IsNot Nothing AndAlso w.Actions.Find("run.undoList").CanRun)

        ' FILEDO-0542: a run that ended well before this window opened is off the strip but still on the undo list,
        ' also when its events file is longer than one read takes.
        Dim cards = Path.Combine(folder, "undo-cards")
        Directory.CreateDirectory(cards)
        Dim longEvents = Path.Combine(folder, "undo-events.jsonl")
        Dim progress = "{""kind"":""progress"",""data"":{""message"":""" & New String("x"c, 1000) & """}}" & vbLf
        File.WriteAllText(longEvents, String.Concat(Enumerable.Repeat(progress, 4500)) &
                                      "{""kind"":""result"",""data"":{""verdict"":""Done"",""undo"":{""runId"":5151}}}" & vbLf,
                          New UTF8Encoding(False))
        Dim ended = DateTimeOffset.Now.AddHours(-1).ToString("o", Globalization.CultureInfo.InvariantCulture)
        File.WriteAllText(Path.Combine(cards, "r3.json"),
                          "{""state"":""done"",""verb"":""copy"",""origin"":""owner"",""verdict"":""Done"",""exitCode"":0,""args"":[""copy""]," &
                          """startedAt"":" & Json(ended) & ",""finishedAt"":" & Json(ended) & ",""eventsPath"":" & Json(longEvents) & "}",
                          New UTF8Encoding(False))
        Dim feed = New JobFeed(cards)
        Dim onStrip = feed.Read().Count
        Dim offered = ClashPlanner.UndoRows(feed.ReadEnded(), False)
        Check("clash:undo-list-through-feed", onStrip = 0 AndAlso offered.Count = 1 AndAlso offered(0).UndoRun = 5151,
              onStrip & "/" & offered.Count)

        ' FILEDO-0834: undo list shows plain localized descriptions (no raw CLI flags or AppData .items.txt paths)
        ' and omits undo operations as well as already-undone runs.
        Dim itemsList = Path.Combine(folder, "20261222-004145-195-10300-1.items.txt")
        File.WriteAllText(itemsList, sources(0) & vbCrLf, New UTF8Encoding(False))
        Dim tBase = DateTime.Now
        Dim copyJob As New StripJob() With {.RunId = "u1", .Verb = "copy", .CardState = "done", .Origin = "owner",
                                            .Verdict = "Done", .ExitCode = 0, .UndoRun = 1, .FinishedAt = tBase.AddMinutes(-3)}
        copyJob.Args.AddRange({"copy", "--items-from", itemsList, dst, "--keep-folder-dates"})
        Dim moveJob As New StripJob() With {.RunId = "u2", .Verb = "move", .CardState = "done", .Origin = "owner",
                                            .Verdict = "Done", .ExitCode = 0, .UndoRun = 2, .FinishedAt = tBase.AddMinutes(-2)}
        moveJob.Args.AddRange({sources(1), "to", dst, "--yes", "--on-conflict", "keep", "--keep-folder-dates"})
        Dim delJob As New StripJob() With {.RunId = "u3", .Verb = "delete", .CardState = "done", .Origin = "owner",
                                           .Verdict = "Done", .ExitCode = 0, .UndoRun = 3, .FinishedAt = tBase.AddMinutes(-1)}
        delJob.Args.AddRange({sources(2), "--yes"})
        Dim prunedListJob As New StripJob() With {.RunId = "u4", .Verb = "copy", .CardState = "done", .Origin = "owner",
                                                  .Verdict = "Done", .ExitCode = 0, .UndoRun = 4, .FinishedAt = tBase.AddMinutes(-4)}
        prunedListJob.Args.AddRange({"copy", "--items-from", Path.Combine(folder, "gone.items.txt"), dst})

        Dim plainRows = ClashPlanner.UndoRows({copyJob, moveJob, delJob, prunedListJob}, False, Nothing, "en")
        Dim delRow = plainRows.FirstOrDefault(Function(r) r.UndoRun = 3)
        Dim moveRow = plainRows.FirstOrDefault(Function(r) r.UndoRun = 2)
        Dim copyRow = plainRows.FirstOrDefault(Function(r) r.UndoRun = 1)
        Dim prunedRow = plainRows.FirstOrDefault(Function(r) r.UndoRun = 4)
        Check("clash:undo-list-plain-text",
              plainRows.Count = 4 AndAlso
              delRow IsNot Nothing AndAlso delRow.Text.Contains("Recycle Bin") AndAlso delRow.Text.Contains("c.txt") AndAlso Not delRow.Text.Contains("--yes") AndAlso
              moveRow IsNot Nothing AndAlso moveRow.Text.Contains("Moving") AndAlso moveRow.Text.Contains("b.txt") AndAlso moveRow.Text.Contains(dst) AndAlso
              Not moveRow.Text.Contains("--yes") AndAlso Not moveRow.Text.Contains("--on-conflict") AndAlso Not moveRow.Text.Contains("--keep-folder-dates") AndAlso
              copyRow IsNot Nothing AndAlso copyRow.Text.Contains("Copying") AndAlso copyRow.Text.Contains("a.txt") AndAlso copyRow.Text.Contains(dst) AndAlso
              Not copyRow.Text.Contains("--items-from") AndAlso Not copyRow.Text.Contains(".items.txt") AndAlso
              prunedRow IsNot Nothing AndAlso prunedRow.Text.Contains("Copying") AndAlso prunedRow.Text.Contains("items") AndAlso
              Not prunedRow.Text.Contains("--items-from") AndAlso Not prunedRow.Text.Contains("gone.items.txt"),
              String.Join(" | ", plainRows.Select(Function(r) r.UndoRun & ":" & r.Text)))

        Dim undoDone As New StripJob() With {.RunId = "u5", .Verb = "undo", .CardState = "done", .Origin = "owner",
                                             .Verdict = "Done", .ExitCode = 0, .UndoRun = 3, .FinishedAt = tBase}
        undoDone.Args.Add("3")
        Dim undoFailed As New StripJob() With {.RunId = "u6", .Verb = "undo", .CardState = "done", .Origin = "owner",
                                               .Verdict = "Not proven", .ExitCode = 1, .UndoRun = 2, .FinishedAt = tBase}
        undoFailed.Args.Add("2")
        Dim records = New List(Of RunRecord) From {
            New RunRecord() With {.Id = "rec1", .Kind = RunKind.Copy, .State = "undone", .FileDoRun = 1, .HostRunId = "u1"},
            New RunRecord() With {.Id = "rec4", .Kind = RunKind.Copy, .State = "done", .FileDoRun = 4, .HostRunId = "u4", .Items = 3, .Destination = dst}
        }
        Dim filteredRows = ClashPlanner.UndoRows({copyJob, moveJob, delJob, prunedListJob, undoDone, undoFailed}, False, records, "en")
        Check("clash:undo-list-omits-undone",
              filteredRows.Count = 2 AndAlso
              filteredRows.Any(Function(r) r.UndoRun = 2) AndAlso
              filteredRows.Any(Function(r) r.UndoRun = 4 AndAlso r.Text.Contains("3 items")) AndAlso
              Not filteredRows.Any(Function(r) r.UndoRun = 3 OrElse r.UndoRun = 1),
              String.Join(" | ", filteredRows.Select(Function(r) r.UndoRun & ":" & r.Text)))

        ' FILEDO-0651 (OPS-10): clash list shows source and destination size/date and uses a virtualized ListBox.
        Dim detail = ClashListWindow.BuildDetail(sources(0), dst)
        Check("clash:list-shows-size-and-date", detail.Contains(" B") AndAlso detail.Contains("->"), detail)
        Dim listBox = ClashListWindow.CreateListBox(New List(Of Object)(), {"Replace", "Skip"}, AddressOf w.Role)
        Check("clash:list-virtualized", VirtualizingPanel.GetIsVirtualizing(listBox) AndAlso
                                        VirtualizingPanel.GetVirtualizationMode(listBox) = VirtualizationMode.Recycling AndAlso
                                        listBox.ItemTemplate IsNot Nothing,
              "virt=" & VirtualizingPanel.GetIsVirtualizing(listBox) & " mode=" & VirtualizingPanel.GetVirtualizationMode(listBox).ToString())
    End Sub

    Private Function Json(s As String) As String
        Return """" & s.Replace("\", "\\").Replace("""", "\""") & """"
    End Function
End Module
