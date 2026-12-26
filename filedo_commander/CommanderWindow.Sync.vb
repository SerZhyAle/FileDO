Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' FILEDO-0911: Compare folders opens the comparison of the two panel folders.
' FILEDO-0912: Synchronize runs the chosen plan as one FileDO job ("apply"), so it has one
' progress line, one result and one undo.
Partial Public Class CommanderWindow

    Private Sub OpenFolderComparison()
        OpenComparison(LeftHost.View.Folder, RightHost.View.Folder, SettingsPageCompareSync.IsQuickDefault(_store))
    End Sub

    Private Sub OpenComparison(left As String, right As String, quick As Boolean)
        Dim window As New SyncWindow(AddressOf Role, LanguageCode, left, right,
                                     AddressOf FileDoExe,
                                     quick,
                                     SettingsPageCompareSync.RecurseDefault(_store)) With {.FontFamily = FontFamily}
        If IsLoaded Then window.Owner = Me
        window.Synchronize = Sub(plan, source) RunSync(plan, left, right, AddressOf source.JobEnded, AddressOf source.JobNotStarted)
        window.Show()
    End Sub

    ' Hands the plan to the job host once. ended gets the key of SyncTexts that says how it went.
    Friend Sub RunSync(plan As SyncPlan, left As String, right As String, ended As Action(Of String), notStarted As Action)
        Dim planFile As String
        Try
            Directory.CreateDirectory(_runStore.Folder)
            planFile = _runStore.PathOf(_runStore.NewId(), ".sync.json")
            File.WriteAllText(planFile, plan.Chosen())
        Catch ex As Exception
            ShowNote(ActiveHost, TF("run.failed", "", ex.Message))
            notStarted.Invoke()
            Return
        End Try
        Dim job As New RunPlan() With {.Kind = RunKind.Command,
            .Destination = String.Format(CommanderText.T("sync.job", LanguageCode), left, right)}
        job.Sources.Add(left)
        job.Sources.Add(right)
        StartJob(Function() job, New JobChoice(),
                 Sub(record)
                     Dim feed As New StripJob() With {.EventsPath = record.EventsPath}
                     JobFeed.ReadEvents(feed)
                     Dim key = SyncEndKey(record.State, feed.Problems)
                     If key = "sync.stale" Then
                         ShowNote(ActiveHost, CommanderText.T(key, LanguageCode), CommanderText.T("sync.compare", LanguageCode),
                                  AddressOf OpenFolderComparison)
                     End If
                     Try
                         File.Delete(planFile)
                     Catch
                     End Try
                     ended.Invoke(key)
                 End Sub,
                 handed:=New List(Of String) From {"apply", planFile, "--yes"},
                 onNotStarted:=notStarted)
    End Sub

    ' The result event carries no token for a stale plan, so it is told by FileDO's own words
    ' (cmd/filedo/dryrun_apply_sync.go and dryrun_apply.go).
    Friend Shared Function SyncEndKey(state As String, problems As IEnumerable(Of String)) As String
        If state = "done" Then Return "sync.done"
        If problems.Any(Function(p) p.Contains("the sync plan is stale", StringComparison.Ordinal) OrElse
                                    p.Contains("changed since the plan was built", StringComparison.Ordinal)) Then Return "sync.stale"
        Return "sync.jobFailed"
    End Function

End Class
