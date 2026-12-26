Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes

' The folder comparison (FILEDO-0911) in filedo_commander.exe --selftest: the states a plan row
' arrives in, the direction changes, the counts, the filters and the words. No process is run.
' FILEDO-0912: Synchronize hands one job to a recording sink; a stale refusal names the way out.
Friend Module SelfTestSync

    Private Function Side(exists As Boolean) As JsonObject
        Return New JsonObject() From {
            {"path", JsonValue.Create("x")}, {"exists", JsonValue.Create(exists)},
            {"size", JsonValue.Create(If(exists, 4L, 0L))}, {"modTimeUnixNano", JsonValue.Create(0L)}}
    End Function

    Private Function Item(rel As String, result As String, action As String, Optional left As Boolean = True,
                          Optional right As Boolean = True) As JsonObject
        Return New JsonObject() From {
            {"relPath", JsonValue.Create(rel)}, {"result", JsonValue.Create(result)}, {"action", JsonValue.Create(action)},
            {"source", Side(left)}, {"destination", Side(right)}}
    End Function

    Friend Sub Run()
        Dim document As New JsonObject() From {
            {"schemaVersion", JsonValue.Create(1)}, {"operation", JsonValue.Create("sync")},
            {"items", New JsonArray(
                Item("same", "same", "equal"),
                Item("diff", "different", "unresolved"),
                Item("left", "onlyLeft", "copy-right", right:=False),
                Item("right", "onlyRight", "copy-left", left:=False),
                Item("bad", "unreadable", "copy-right"),
                Item("clash", "collision", "unresolved"))}}
        Dim plan = SyncPlan.Parse(document.ToJsonString())
        Dim rows = plan.Rows

        SelfTest.Check("sync:states", String.Join("|", rows.Select(Function(r) r.Action)) =
                       "equal|unresolved|copy-right|copy-left|unresolved|unresolved")
        SelfTest.Check("sync:absent-side", Not rows(2).RightSize.HasValue AndAlso Not rows(3).LeftSize.HasValue AndAlso
                       rows(2).LeftSize.Value = 4)
        rows(4).NextChoice()
        rows(5).NextChoice()
        SelfTest.Check("sync:unproven-locked", rows(4).Action = SyncPlan.Unresolved AndAlso rows(5).Action = SyncPlan.Unresolved)
        Dim seen As New List(Of String)()
        For i = 1 To 5
            rows(1).NextChoice()
            seen.Add(rows(1).Action)
        Next
        SelfTest.Check("sync:direction-cycle", String.Join("|", seen) = "copy-right|copy-left|delete-left|delete-right|unresolved")
        SelfTest.Check("sync:no-copy-from-nothing", Not rows(2).Choices.Contains(SyncPlan.CopyLeft) AndAlso
                       Not rows(2).Choices.Contains(SyncPlan.DeleteRight) AndAlso
                       Not rows(3).Choices.Contains(SyncPlan.CopyRight) AndAlso Not rows(3).Choices.Contains(SyncPlan.DeleteLeft))
        rows(2).NextChoice()
        rows(3).NextChoice()
        SelfTest.Check("sync:deletions-counted", plan.Count(SyncPlan.DeleteLeft) = 1 AndAlso plan.Count(SyncPlan.DeleteRight) = 1 AndAlso
                       plan.Shown(SyncFilter.Deletions).Count = 2)
        SelfTest.Check("sync:filters", plan.Shown(SyncFilter.All).Count = 6 AndAlso plan.Shown(SyncFilter.Differences).Count = 5 AndAlso
                       plan.Shown(SyncFilter.Unresolved).Count = 3)
        SelfTest.Check("sync:overlap", SyncPlan.Overlapping("C:\a", "C:\a\") AndAlso SyncPlan.Overlapping("C:\a", "C:\a\b") AndAlso
                       Not SyncPlan.Overlapping("C:\a", "C:\ab"))
        SelfTest.Check("sync:arguments",
                       String.Join("|", SyncPlan.ScanArguments("l", "r", False, False, "p", "s")) =
                       "--stop-file|s|compare|l|r|--sync-plan|--plan-out|p|nohist" AndAlso
                       String.Join("|", SyncPlan.ScanArguments("l", "r", True, True, "p", "s")) =
                       "--stop-file|s|compare|l|r|--sync-plan|--quick|--recurse|--plan-out|p|nohist")
        Dim wanted = {SyncPlan.CopyLeft, SyncPlan.CopyRight, SyncPlan.DeleteLeft, SyncPlan.DeleteRight, SyncPlan.Equal, SyncPlan.Unresolved}.
            Select(Function(a) "sync.dir." & a).Concat(rows.Select(Function(r) "sync.result." & r.Result))
        SelfTest.Check("sync:texts", SyncTexts.Missing().Count = 0 AndAlso wanted.All(Function(k) SyncTexts.Has(k)))
    End Sub

    ' Called by SelfTestJobs with its window and recording sink: no job reaches a real host.
    Friend Sub RunSubmit(w As CommanderWindow, sink As RecordingSink, folder As String)
        w.Runs = New RunStore(Path.Combine(folder, "sync-store"))
        Dim inline = w.ProgramsInline
        w.ProgramsInline = True
        Try
            Dim document As New JsonObject() From {
                {"schemaVersion", JsonValue.Create(1)}, {"operation", JsonValue.Create("sync")},
                {"items", New JsonArray(
                    Item("diff", "different", "unresolved"),
                    Item("left", "onlyLeft", "copy-right", right:=False),
                    Item("right", "onlyRight", "copy-left", left:=False))}}
            Dim plan = SyncPlan.Parse(document.ToJsonString())
            plan.Rows(0).NextChoice()
            plan.Rows(2).NextChoice()
            Dim before = sink.Requests.Count
            Dim ended = ""
            w.RunSync(plan, "C:\l", "C:\r", Sub(k) ended = k, Sub() ended = "not-started")
            Dim got = sink.Requests.Skip(before).ToList()
            Dim handed = If(got.Count = 1, got(0).Handed, New List(Of String)())
            Dim sent As SyncPlan = Nothing
            If handed.Count = 3 AndAlso File.Exists(handed(1)) Then sent = SyncPlan.Parse(File.ReadAllText(handed(1)))
            SelfTest.Check("sync:one-job", sent IsNot Nothing AndAlso handed(0) = "apply" AndAlso handed(2) = "--yes" AndAlso
                           String.Join("|", sent.Rows.Select(Function(r) r.Action)) = "copy-right|copy-right|delete-right" AndAlso
                           ended = "", String.Join(" ", handed))

            Dim record = w.ActiveJobs.LastOrDefault()
            If record IsNot Nothing Then
                File.WriteAllText(record.EventsPath,
                    "{""kind"":""finding"",""data"":{""type"":""error"",""message"":""apply: the sync plan is stale; nothing was written""}}" & vbLf &
                    "{""kind"":""result"",""data"":{""verdict"":""Failed""}}" & vbLf)
                w.PollJobs()
            End If
            SelfTest.Check("sync:stale-refusal", ended = "sync.stale" AndAlso
                           CommanderText.T(ended, "en").Contains("Compare again", StringComparison.Ordinal), ended)
            SelfTest.Check("sync:end-words", CommanderWindow.SyncEndKey("done", New String() {}) = "sync.done" AndAlso
                           CommanderWindow.SyncEndKey("failed", New String() {"disk full"}) = "sync.jobFailed")
        Finally
            w.ProgramsInline = inline
        End Try
    End Sub
End Module
