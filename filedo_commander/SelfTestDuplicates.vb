Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes

' The reviewed duplicate plan (FILEDO-0703) in filedo_commander.exe --selftest: the keep rules,
' the refusals (incomplete, unchosen, stale) and the plan handed back to FileDO. No process is run.
Friend Module SelfTestDuplicates

    Private Function Snapshot(path As String) As JsonObject
        Dim info As New FileInfo(path)
        Return New JsonObject() From {
            {"path", JsonValue.Create(path)},
            {"size", JsonValue.Create(info.Length)},
            {"modTimeUnixNano", JsonValue.Create((info.LastWriteTimeUtc.Ticks - DateTime.UnixEpoch.Ticks) * 100)}}
    End Function

    Friend Sub Run(root As String)
        Dim folder = Path.Combine(root, "dups")
        Dim older = Path.Combine(folder, "keep", "a.bin")
        Dim newer = Path.Combine(folder, "other", "a.bin")
        For Each p In {older, newer}
            Directory.CreateDirectory(Path.GetDirectoryName(p))
            File.WriteAllText(p, "same")
        Next
        File.SetLastWriteTimeUtc(older, New DateTime(2020, 1, 1, 0, 0, 0, DateTimeKind.Utc))
        Dim document As New JsonObject() From {
            {"schemaVersion", JsonValue.Create(1)},
            {"unreadable", JsonValue.Create(0)},
            {"groups", New JsonArray(New JsonObject() From {{"keeper", Snapshot(newer)}, {"victims", New JsonArray(Snapshot(older))}})}}
        Dim plan = DuplicatePlan.Parse(document.ToJsonString())

        SelfTest.Check("dups:unchosen-refused", Not plan.CanApply AndAlso plan.RemovalCount = 1)
        plan.KeepByDate(True)
        SelfTest.Check("dups:keep-newest", plan.Groups(0).Members(plan.Groups(0).Keep).Path = newer)
        plan.KeepByDate(False)
        SelfTest.Check("dups:keep-oldest", plan.Groups(0).Members(plan.Groups(0).Keep).Path = older)
        plan.KeepByDate(True)
        SelfTest.Check("dups:keep-location", plan.KeepByLocation(Path.Combine(folder, "keep")) = 1 AndAlso
                       plan.Groups(0).Members(plan.Groups(0).Keep).Path = older)
        plan.Groups(0).Keep = 0
        Dim reviewed = DuplicatePlan.Parse(plan.ReviewedJson())
        SelfTest.Check("dups:manual-choice-in-plan", reviewed.Groups(0).Members(0).Path = newer AndAlso
                       reviewed.Groups(0).Members(1).Path = older)
        plan.Unreadable = 1
        SelfTest.Check("dups:incomplete-refused", Not plan.CanApply)
        plan.Unreadable = 0
        SelfTest.Check("dups:current", plan.FirstStale() Is Nothing)
        File.WriteAllText(older, "changed")
        SelfTest.Check("dups:stale", plan.FirstStale() = older)
        SelfTest.Check("dups:apply-arguments", String.Join("|", DuplicatePlan.ApplyArguments("p")) =
                       "cd|from|plan|p|delete|-y|--require-unchanged")
        SelfTest.Check("dups:texts", DuplicateTexts.Missing().Count = 0)
    End Sub
End Module
