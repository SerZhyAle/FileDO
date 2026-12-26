Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text.Json
Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' "Open in job page" and "Undo" of the History page (FILEDO-1069). Neither starts a job, and Undo is filedo.exe's own
' engine behind its own preview and one question.
Public Module HistoryActions

    Private _undoing As Boolean

    Public Sub Describe(row As HistoryPageSpec.HistoryReportRow)
        Dim side = RunSidecar.Read(row.FullPath)
        If side IsNot Nothing Then
            row.UndoRunId = side.UndoRunId
            row.Undone = side.Undone
        End If
        Dim jobId = If(side IsNot Nothing AndAlso side.JobId <> "", side.JobId, row.OperationKey)
        If String.IsNullOrEmpty(jobId) OrElse JobCatalogue.GetJob(jobId) Is Nothing Then Return
        row.JobId = jobId
        If side IsNot Nothing AndAlso side.Setup IsNot Nothing Then
            row.Input = side.Setup
            Return
        End If
        row.Input = InputFromCommand(ReadCommandLine(row.FullPath))
        row.InputIsPartial = True
    End Sub

    Private Function ReadCommandLine(reportPath As String) As String
        Try
            For Each line In File.ReadLines(reportPath).Take(8)
                If line.StartsWith("Command:", StringComparison.OrdinalIgnoreCase) Then Return line.Substring(8).Trim()
            Next
        Catch ex As Exception
            ShellLog.Write("read a report's command", ex)
        End Try
        Return ""
    End Function

    ' What an older report records for sure: the paths, in their order. Nothing else is guessed; Nothing without one.
    Public Function InputFromCommand(commandLine As String) As KeptJobInput
        Dim tokens = ArgQuoting.SplitArgs(commandLine)
        Dim paths As New List(Of String)()
        Dim i = 0
        While i < tokens.Count
            Dim t = tokens(i)
            If t = "--events" OrElse t = "--stop-file" OrElse t = "--plan-out" Then
                i += 2
                Continue While
            End If
            i += 1
            If t.StartsWith("-", StringComparison.Ordinal) OrElse t.Contains("***") Then Continue While
            If t.EndsWith("filedo.exe", StringComparison.OrdinalIgnoreCase) Then Continue While
            If t.IndexOf("\"c) >= 0 OrElse (t.Length >= 2 AndAlso t(1) = ":"c AndAlso Char.IsLetter(t(0))) Then paths.Add(t)
        End While
        If paths.Count = 0 Then Return Nothing
        Return New KeptJobInput With {.PathsOnly = True, .Target = paths(0), .SecondTarget = If(paths.Count > 1, paths(1), "")}
    End Function

    ' One question to filedo.exe for the whole list: which recorded runs can still be undone.
    Public Sub MarkGoneUndoRecords(rows As IReadOnlyList(Of HistoryPageSpec.HistoryReportRow))
        Dim asked = rows.Where(Function(r) r.UndoRunId > 0 AndAlso Not r.Undone).ToList()
        If asked.Count = 0 Then Return
        Try
            Using doc = RunSidecar.RunCli("undo", "list", "--all", "--limit", "100000", "--json", "nohist")
                Dim open As New HashSet(Of Long)()
                For Each item In doc.RootElement.GetProperty("data").GetProperty("runs").EnumerateArray()
                    Dim state = item.GetProperty("availability").GetString()
                    If state = "available" OrElse state = "partial" Then open.Add(item.GetProperty("runId").GetInt64())
                Next
                For Each r In asked
                    r.UndoGone = Not open.Contains(r.UndoRunId)
                Next
            End Using
        Catch ex As Exception
            ' Undo's own preview still refuses a record that is gone.
            ShellLog.Write("list the undo records", ex)
        End Try
    End Sub

    Public Function WhyNotOpen(row As HistoryPageSpec.HistoryReportRow) As String
        If row Is Nothing Then Return ""
        If row.JobId = "" Then Return Localization.T("shell_hist_no_job")
        If row.Input Is Nothing Then Return Localization.T("shell_hist_no_target")
        Return ""
    End Function

    Public Function WhyNotUndo(row As HistoryPageSpec.HistoryReportRow) As String
        If row Is Nothing Then Return ""
        If row.UndoRunId <= 0 Then Return Localization.T("shell_hist_no_undo")
        If row.Undone Then Return Localization.T("shell_hist_undone")
        If row.UndoGone Then Return Localization.T("shell_hist_undo_gone")
        Return ""
    End Function

    Public Sub OpenInJobPage(row As HistoryPageSpec.HistoryReportRow, controller As JobSessionController, session As IPageSession)
        If controller Is Nothing OrElse WhyNotOpen(row) <> "" OrElse row Is Nothing Then Return
        If controller.JobRun.IsRunning Then
            session.Notify(Localization.Format(Localization.T("shell_busy_fmt"), controller.JobRun.ActiveJobLabel), Tone.Warning)
            Return
        End If
        controller.ForgetInput(row.JobId)
        controller.SaveKeptInput(row.JobId, SavedSetupStore.Clone(row.Input))
        If row.InputIsPartial Then session.Notify(Localization.T("shell_hist_partial"), Tone.Warning)
        session.Navigate(row.JobId, Nothing)
    End Sub

    Public Async Function UndoAsync(row As HistoryPageSpec.HistoryReportRow, session As IPageSession) As Task
        If row Is Nothing OrElse _undoing OrElse WhyNotUndo(row) <> "" Then Return
        _undoing = True
        Try
            Dim id = row.UndoRunId.ToString(CultureInfo.InvariantCulture)
            Dim planned As Long
            Dim conflicts As Long
            Dim lost As Long
            Using doc = Await Task.Run(Function() RunSidecar.RunCli("undo", id, "--dry-run", "--json", "nohist"))
                Dim root = doc.RootElement
                If Number(root, "exitCode") <> 0 Then
                    row.UndoGone = True
                    session.Notify(Localization.T("shell_hist_undo_gone"), Tone.Warning)
                    Return
                End If
                Dim numbers = root.GetProperty("numbers")
                Dim already As JsonElement
                If root.GetProperty("data").TryGetProperty("alreadyUndone", already) AndAlso already.ValueKind = JsonValueKind.True Then
                    MarkUndone(row)
                    session.Notify(Localization.T("shell_hist_undone"), Tone.Neutral)
                    Return
                End If
                planned = Number(numbers, "plannedFiles")
                conflicts = Number(numbers, "conflicts")
                lost = Number(numbers, "lostCount")
            End Using

            If WpfShellDialogs.Ask(session.OwnerHandle, "history-undo", Localization.T("shell_hist_undo"),
                                   Localization.Format(Localization.T("shell_hist_undo_confirm_fmt"), id, planned, conflicts, lost),
                                   New String() {Localization.T("shell_hist_undo"), Localization.T("shell_btn_cancel")},
                                   1, 1, 0, New String() {"action.undo", "action.cancel"}) <> 0 Then Return

            Using doc = Await Task.Run(Function() RunSidecar.RunCli("undo", id, "--json"))
                Dim root = doc.RootElement
                If Number(root, "exitCode") = 0 Then
                    MarkUndone(row)
                    Dim restored = Number(root.GetProperty("numbers"), "restoredCount")
                    session.Notify(Localization.Format(Localization.T("shell_hist_undo_done_fmt"), restored), Tone.Ok)
                Else
                    Dim counts = root.GetProperty("numbers")
                    Dim said = "exit " & Number(root, "exitCode").ToString(CultureInfo.InvariantCulture) &
                               ", conflicts " & Number(counts, "conflictCount").ToString(CultureInfo.InvariantCulture) &
                               ", lost " & Number(counts, "lostCount").ToString(CultureInfo.InvariantCulture)
                    session.Notify(Localization.Format(Localization.T("shell_hist_undo_failed_fmt"), said), Tone.Danger)
                End If
            End Using
        Catch ex As Exception
            ShellLog.Write("undo a run from History", ex)
            session.Notify(Localization.Format(Localization.T("shell_hist_undo_failed_fmt"), Problems.Cause(ex)), Tone.Danger)
        Finally
            _undoing = False
        End Try
    End Function

    Private Sub MarkUndone(row As HistoryPageSpec.HistoryReportRow)
        row.Undone = True
        RunSidecar.Change(row.FullPath, Sub(d) d.Undone = True)
    End Sub

    Private Function Number(obj As JsonElement, name As String) As Long
        Dim el As JsonElement
        Dim v As Long = 0
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.Number AndAlso el.TryGetInt64(v) Then Return v
        Return 0L
    End Function

End Module
