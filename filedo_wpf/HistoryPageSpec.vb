Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Threading
Imports System.Threading.Tasks
Imports Microsoft.Win32
Imports Sza.UiKit.Model

' History & Run Reports page on Sza.UiKit ListPage with DetailsPlace.Beside and async ReadReportView.
Public Module HistoryPageSpec

    Public Const ReportHeadBytes As Integer = 4 * 1024
    Public Const ReportTailBytes As Integer = 256 * 1024
    Private Const MaxHeaderLines As Integer = 24

    Friend DemoRowsForCapture As IReadOnlyList(Of HistoryReportRow) = Nothing

    Public NotInheritable Class HistoryReportRow
        Public Property FullPath As String
        Public Property FileName As String
        Public Property WrittenAt As DateTime
        Public Property SizeBytes As Long
        Public Property DisplayTime As String
        Public Property DisplaySize As String
        Public Property OperationKey As String = ""
        Public Property OperationFallback As String = ""
        Public Property VerdictKind As String = ""
        Public Property DemoContent As String
        ' FILEDO-1069: the job page this run can be opened in, its form, and its undo record.
        Public Property JobId As String = ""
        Public Property Input As KeptJobInput
        Public Property InputIsPartial As Boolean
        Public Property UndoRunId As Long
        Public Property Undone As Boolean
        Public Property UndoGone As Boolean
    End Class

    Private NotInheritable Class HistorySnapshot
        Public StatusText As String = ""
        Public Rows As IReadOnlyList(Of HistoryReportRow) = Array.Empty(Of HistoryReportRow)()
        Public DirPath As String = ""
        Public HasError As Boolean
    End Class

    Public Function Build(host As FileDoKitHost, Optional controller As JobSessionController = Nothing) As ListPage
        Dim latest As New HistorySnapshot()

        Dim statusGroup As New SettingGroup("history-status-group", "") With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("history-status", "") With {
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function()
                                 If String.IsNullOrEmpty(latest.StatusText) Then
                                     If DemoRowsForCapture IsNot Nothing Then
                                         Return Localization.Format(Localization.T("shell_reports_dir_fmt"), "%LOCALAPPDATA%\FileDO\reports")
                                     End If
                                     If ShellSettings.HistoryEnabled() Then
                                         Return Localization.Format(Localization.T("shell_reports_dir_fmt"), ShellLog.GetReportsDir())
                                     End If
                                     Return Localization.T("shell_history_off")
                                 End If
                                 Return latest.StatusText
                             End Function,
                    .Tone = Function() If(latest.HasError, Tone.Danger, Tone.Neutral)
                }
            }
        }

        Dim listSpec As New ListSpec(Of HistoryReportRow)(
            "history-reports",
            Function(r) r.FullPath,
            Function(ct) If(DemoRowsForCapture IsNot Nothing,
                            Task.FromResult(LoadReports(latest)),
                            Task.Run(Function() LoadReports(latest), ct))) With {
            .Filter = True,
            .DetailsPlace = DetailsPlace.Beside,
            .Sizing = ColumnSizing.User,
            .DefaultSort = "time",
            .DefaultSortDescending = True,
            .FilterText = Function(r) r.DisplayTime & " " & OperationDisplay(r) & " " & StatusDisplay(r) & " " & r.FileName,
            .Empty = Function() New EmptyState(Localization.T("shell_no_history_records")) With {
                .Glyph = "content.history"
            },
            .Columns = {
                New ListColumn(Of HistoryReportRow)("time", Localization.T("shell_history_col_time"), Function(r) r.DisplayTime) With {
                    .SortKey = Function(r) r.WrittenAt,
                    .MinWidth = 130,
                    .Required = True
                },
                New ListColumn(Of HistoryReportRow)("operation", Localization.T("shell_history_col_operation"), Function(r) OperationDisplay(r)) With {
                    .MinWidth = 150,
                    .Weight = 2.0
                },
                New ListColumn(Of HistoryReportRow)("status", Localization.T("shell_history_col_status"), Function(r) StatusDisplay(r)) With {
                    .MinWidth = 84,
                    .Weight = 0.8,
                    .Tone = Function(r) StatusTone(r)
                },
                New ListColumn(Of HistoryReportRow)("size", Localization.T("shell_history_col_size"), Function(r) SizeDisplay(r)) With {
                    .Align = ColumnAlign.End,
                    .SortKey = Function(r) r.SizeBytes,
                    .MinWidth = 68
                },
                New ListColumn(Of HistoryReportRow)("name", Localization.T("shell_history_col_report"), Function(r) r.FileName) With {
                    .MinWidth = 170,
                    .Weight = 1.5,
                    .LtrValue = True,
                    .DefaultVisible = False
                }
            },
            .Commands = {
                New KitCommand("open-report", Localization.T("shell_btn_open_report"),
                               Function(ctx)
                                   Dim row = TryCast(ctx.SelectedRows.FirstOrDefault(), HistoryReportRow)
                                   If row Is Nothing OrElse String.IsNullOrEmpty(row.FullPath) Then Return Task.CompletedTask
                                   Try
                                       Process.Start(New ProcessStartInfo("notepad.exe", """" & row.FullPath & """") With {.UseShellExecute = False})
                                   Catch ex As Exception
                                       ShellLog.Write("open report in notepad", ex)
                                       ctx.Session.Notify(Localization.Format(Localization.T("shell_report_open_failed"), Problems.Cause(ex)), Tone.Danger)
                                   End Try
                                   Return Task.CompletedTask
                               End Function) With {
                    .Glyph = "nav.open-external",
                    .NeedsSelection = True,
                    .SingleSelection = True,
                    .Place = CommandPlace.Bar Or CommandPlace.RowMenu
                },
                New KitCommand("save-report-copy", Localization.T("shell_btn_save_report_copy"),
                               Function(ctx)
                                   Dim row = TryCast(ctx.SelectedRows.FirstOrDefault(), HistoryReportRow)
                                   If row Is Nothing OrElse (row.DemoContent Is Nothing AndAlso String.IsNullOrEmpty(row.FullPath)) Then Return Task.CompletedTask
                                   SaveReportCopyInteractive(ctx.Session, row)
                                   Return Task.CompletedTask
                               End Function) With {
                    .Glyph = "action.export",
                    .NeedsSelection = True,
                    .SingleSelection = True,
                    .Place = CommandPlace.Bar Or CommandPlace.RowMenu
                },
                New KitCommand("open-in-job", Localization.T("shell_hist_open_job"),
                               Function(ctx)
                                   HistoryActions.OpenInJobPage(TryCast(ctx.SelectedRows.FirstOrDefault(), HistoryReportRow),
                                                                controller, ctx.Session)
                                   Return Task.CompletedTask
                               End Function) With {
                    .Glyph = "nav.go-to",
                    .NeedsSelection = True,
                    .SingleSelection = True,
                    .Place = CommandPlace.Bar Or CommandPlace.RowMenu,
                    .DisabledReason = Function(ctx) HistoryActions.WhyNotOpen(TryCast(ctx.SelectedRows.FirstOrDefault(), HistoryReportRow))
                },
                New KitCommand("undo-run", Localization.T("shell_hist_undo"),
                               Function(ctx) HistoryActions.UndoAsync(TryCast(ctx.SelectedRows.FirstOrDefault(), HistoryReportRow), ctx.Session)) With {
                    .Glyph = "action.undo",
                    .NeedsSelection = True,
                    .SingleSelection = True,
                    .Place = CommandPlace.Bar Or CommandPlace.RowMenu,
                    .DisabledReason = Function(ctx) HistoryActions.WhyNotUndo(TryCast(ctx.SelectedRows.FirstOrDefault(), HistoryReportRow))
                },
                New KitCommand("show-folder", Localization.T("shell_btn_show_reports_dir"),
                               Function(ctx)
                                   Try
                                       Dim dir = If(String.IsNullOrEmpty(latest.DirPath), ShellLog.GetReportsDir(), latest.DirPath)
                                       Process.Start(New ProcessStartInfo("explorer.exe", """" & dir & """") With {.UseShellExecute = False})
                                   Catch ex As Exception
                                       ShellLog.Write("open reports folder", ex)
                                       ctx.Session.Notify(Problems.Cause(ex), Tone.Danger)
                                   End Try
                                   Return Task.CompletedTask
                               End Function) With {
                    .Glyph = "action.choose-folder",
                    .Place = CommandPlace.Bar
                }
            },
            .DefaultCommand = "open-report",
            .Details = Function(row) BuildDetails(row)
        }

        Return New ListPage With {
            .Above = {statusGroup},
            .List = listSpec
        }
    End Function

    Private Sub SaveReportCopyInteractive(session As IPageSession, row As HistoryReportRow)
        Dim defaultName = If(String.IsNullOrEmpty(row.FileName),
                             If(String.IsNullOrEmpty(row.FullPath), "report.log", Path.GetFileName(row.FullPath)),
                             row.FileName)
        Dim dlg As New SaveFileDialog() With {
            .Title = Localization.T("shell_btn_save_report_copy"),
            .FileName = defaultName,
            .DefaultExt = "log",
            .Filter = DiskCommands.FileFilter(Localization.T("shell_report_save_filter"), "*.log", Localization.T("vd_filter_all"))
        }
        If dlg.ShowDialog(WpfUiHelpers.OwnerWindowOf(session.OwnerHandle)) <> True OrElse String.IsNullOrWhiteSpace(dlg.FileName) Then Return
        Try
            CopyReportTo(row, dlg.FileName)
            session.Notify(Localization.Format(Localization.T("shell_report_saved_fmt"), dlg.FileName), Tone.Ok)
        Catch ex As Exception
            ShellLog.Write("save report copy", ex)
            session.Notify(Localization.Format(Localization.T("shell_report_save_failed"), Problems.Cause(ex)), Tone.Danger)
        End Try
    End Sub

    Public Sub CopyReportTo(row As HistoryReportRow, destinationPath As String)
        If row Is Nothing Then Throw New ArgumentNullException(NameOf(row))
        If String.IsNullOrWhiteSpace(destinationPath) Then Throw New ArgumentException("Destination path is empty.", NameOf(destinationPath))
        If row.DemoContent IsNot Nothing Then
            File.WriteAllText(destinationPath, row.DemoContent, New UTF8Encoding(False))
        Else
            File.Copy(row.FullPath, destinationPath, overwrite:=True)
        End If
    End Sub

    Public Function OperationDisplay(row As HistoryReportRow) As String
        If row Is Nothing Then Return ""
        If Not String.IsNullOrEmpty(row.OperationKey) Then
            Return Localization.T(row.OperationKey)
        End If
        If Not String.IsNullOrEmpty(row.OperationFallback) Then
            Return row.OperationFallback
        End If
        Return If(row.FileName, "")
    End Function

    Public Function StatusDisplay(row As HistoryReportRow) As String
        If row Is Nothing Then Return ""
        Select Case row.VerdictKind
            Case "passed" : Return Localization.T("shell_verdict_passed")
            Case "done" : Return Localization.T("shell_verdict_done")
            Case "failed" : Return Localization.T("shell_verdict_failed")
            Case "stopped" : Return Localization.T("shell_verdict_stopped")
            Case "not_proven" : Return Localization.T("shell_verdict_not_proven")
            Case Else : Return "-"
        End Select
    End Function

    Public Function SizeDisplay(row As HistoryReportRow) As String
        If row Is Nothing Then Return ""
        Return FormatSize(row.SizeBytes)
    End Function

    Public Function StatusTone(row As HistoryReportRow) As Tone
        If row Is Nothing Then Return Tone.Neutral
        Select Case row.VerdictKind
            Case "passed", "done" : Return Tone.Ok
            Case "failed" : Return Tone.Danger
            Case "stopped", "not_proven" : Return Tone.Warning
            Case Else : Return Tone.Neutral
        End Select
    End Function

    Private Function BuildDetails(row As HistoryReportRow) As SettingGroup()
        Dim info As New InfoSetting("report-text", "") With {
            .Monospace = True,
            .LtrValue = True
        }
        If row.DemoContent IsNot Nothing Then
            Dim txt = row.DemoContent
            info.Value = Function() txt
        Else
            Dim path = row.FullPath
            Dim note = Localization.T("shell_report_truncated")
            info.Compute = Function(ct)
                               Return Task.Run(
                                   Function()
                                       Try
                                           Return ReadReportView(path, note)
                                       Catch ex As Exception
                                           ShellLog.Write("read report " & path, ex)
                                           Return Localization.Format(Localization.T("shell_report_read_error"), Problems.Cause(ex))
                                       End Try
                                   End Function, ct)
                           End Function
        End If
        Return {
            New SettingGroup("report-content", Localization.T("shell_history_details")) With {
                .Collapsible = False,
                .InitiallyOpen = True,
                .Flow = GroupFlow.OneColumn,
                .Rows = {info}
            }
        }
    End Function

    Private Function LoadReports(snapshot As HistorySnapshot) As IReadOnlyList(Of HistoryReportRow)
        If DemoRowsForCapture IsNot Nothing Then
            snapshot.DirPath = "%LOCALAPPDATA%\FileDO\reports"
            snapshot.StatusText = Localization.Format(Localization.T("shell_reports_dir_fmt"), snapshot.DirPath)
            snapshot.HasError = False
            snapshot.Rows = DemoRowsForCapture
            Return snapshot.Rows
        End If

        Dim list As New List(Of HistoryReportRow)()
        Try
            Dim dir = ShellLog.GetReportsDir()
            snapshot.DirPath = dir
            snapshot.HasError = False
            snapshot.StatusText = If(ShellSettings.HistoryEnabled(),
                                     Localization.Format(Localization.T("shell_reports_dir_fmt"), dir),
                                     Localization.T("shell_history_off"))
            If Directory.Exists(dir) Then
                Dim files = Directory.GetFiles(dir, "report_*.log").
                    Select(Function(p) New FileInfo(p)).
                    OrderByDescending(Function(fi) fi.LastWriteTime).
                    ToList()
                For Each fi In files
                    Dim opKey = ""
                    Dim opFallback = ""
                    Dim verdictKind = ""
                    ReadReportHeader(fi.FullName, opKey, opFallback, verdictKind)
                    Dim row = New HistoryReportRow With {
                        .FullPath = fi.FullName,
                        .FileName = fi.Name,
                        .WrittenAt = fi.LastWriteTime,
                        .SizeBytes = fi.Length,
                        .DisplayTime = fi.LastWriteTime.ToString("yyyy-MM-dd HH:mm:ss", CultureInfo.InvariantCulture),
                        .DisplaySize = FormatSize(fi.Length),
                        .OperationKey = opKey,
                        .OperationFallback = opFallback,
                        .VerdictKind = verdictKind
                    }
                    HistoryActions.Describe(row)
                    list.Add(row)
                Next
                HistoryActions.MarkGoneUndoRecords(list)
            End If
        Catch ex As Exception
            ShellLog.Write("list the run reports", ex)
            snapshot.HasError = True
            snapshot.StatusText = Localization.Format(Localization.T("shell_report_read_error"), Problems.Cause(ex))
        End Try
        snapshot.Rows = list
        Return list
    End Function

    Public Sub ReadReportHeader(path As String, ByRef opKey As String, ByRef opFallback As String, ByRef verdictKind As String)
        opKey = ""
        opFallback = ""
        verdictKind = ""
        If String.IsNullOrEmpty(path) Then Return
        Try
            Dim lines As New List(Of String)()
            Using fs As New FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Using r As New StreamReader(fs, New UTF8Encoding(False), True)
                    Dim totalChars = 0
                    While lines.Count < MaxHeaderLines AndAlso totalChars < ReportHeadBytes
                        Dim line = r.ReadLine()
                        If line Is Nothing Then Exit While
                        If IsHeaderSeparator(line) Then Exit While
                        lines.Add(line)
                        totalChars += line.Length + 2
                    End While
                End Using
            End Using
            ParseReportHeaderLines(lines, opKey, opFallback, verdictKind)
        Catch
            ' Leave fallback values empty so one locked or corrupt report never blocks the History list.
        End Try
    End Sub

    Public Sub ParseReportHeaderLines(lines As IEnumerable(Of String), ByRef opKey As String,
                                      ByRef opFallback As String, ByRef verdictKind As String)
        opKey = ""
        opFallback = ""
        verdictKind = ""
        If lines Is Nothing Then Return

        Dim rawCommand = ""
        Dim rawVerdict = ""
        Dim rawExitCode = ""

        For Each raw In lines
            If raw Is Nothing Then Continue For
            Dim line = raw.Trim()
            If line.Length = 0 Then Continue For
            If IsHeaderSeparator(line) Then Exit For

            If rawCommand = "" AndAlso line.StartsWith("Command:", StringComparison.OrdinalIgnoreCase) Then
                rawCommand = line.Substring(8).Trim()
            ElseIf rawVerdict = "" AndAlso line.StartsWith("Verdict:", StringComparison.OrdinalIgnoreCase) Then
                rawVerdict = line.Substring(8).Trim()
            ElseIf rawExitCode = "" AndAlso line.StartsWith("Exit Code:", StringComparison.OrdinalIgnoreCase) Then
                rawExitCode = line.Substring(10).Trim()
            End If
        Next

        ParseCommandOperation(rawCommand, opKey, opFallback)
        verdictKind = ParseVerdictKind(rawVerdict, rawExitCode)
    End Sub

    Private Function IsHeaderSeparator(line As String) As Boolean
        If String.IsNullOrEmpty(line) OrElse line.Length < 8 Then Return False
        For Each ch In line
            If ch <> "-"c Then Return False
        Next
        Return True
    End Function

    Public Function ParseVerdictKind(rawVerdict As String, rawExitCode As String) As String
        Dim v = If(rawVerdict, "").Trim().ToLowerInvariant()
        Select Case v
            Case "passed", "pass"
                Return "passed"
            Case "done", "ok"
                Return "done"
            Case "failed", "fail", "defect", "error"
                Return "failed"
            Case "stopped", "cancelled", "canceled", "interrupted"
                Return "stopped"
            Case "not proven", "could not verify", "unknown"
                Return "not_proven"
        End Select

        Dim code As Integer
        If Integer.TryParse(If(rawExitCode, "").Trim(), NumberStyles.Integer, CultureInfo.InvariantCulture, code) Then
            If code = 0 Then Return "done"
            If code = 16 Then Return "stopped"
            Return "failed"
        End If
        Return ""
    End Function

    Public Sub ParseCommandOperation(commandLine As String, ByRef opKey As String, ByRef fallback As String)
        opKey = ""
        fallback = ""
        If String.IsNullOrWhiteSpace(commandLine) Then Return

        Dim tokens = ArgQuoting.SplitArgs(commandLine)
        Dim i = 0
        While i < tokens.Count
            Dim lt = tokens(i).Trim().ToLowerInvariant()
            If lt = "--events" OrElse lt = "--stop-file" Then
                i += 2
            ElseIf lt.StartsWith("--events=", StringComparison.Ordinal) OrElse
                   lt.StartsWith("--stop-file=", StringComparison.Ordinal) Then
                i += 1
            ElseIf IsLeadingOptionFlag(lt) Then
                i += 1
            Else
                Exit While
            End If
        End While

        If i < tokens.Count AndAlso IsExecutableToken(tokens(i)) Then
            i += 1
        End If

        Dim rest As New List(Of String)()
        While i < tokens.Count
            Dim tok = tokens(i).Trim()
            If tok.Length > 0 Then rest.Add(tok)
            i += 1
        End While
        If rest.Count = 0 Then Return

        If rest.Count >= 3 AndAlso IsTargetKindWord(rest(0).ToLowerInvariant()) Then
            If TryMatchVerb(rest, 2, opKey, fallback) Then Return
            If Not LooksLikePath(rest(2)) AndAlso Not rest(2).StartsWith("-", StringComparison.Ordinal) Then
                fallback = rest(2)
            End If
            Return
        End If

        If TryMatchVerb(rest, 0, opKey, fallback) Then Return
        If rest.Count >= 2 AndAlso TryMatchVerb(rest, 1, opKey, fallback) Then Return

        If Not LooksLikePath(rest(0)) AndAlso Not rest(0).StartsWith("-", StringComparison.Ordinal) Then
            fallback = rest(0)
        End If
    End Sub

    Private Function IsLeadingOptionFlag(lt As String) As Boolean
        Select Case lt
            Case "--json", "--pause", "--no-history", "--nohist", "nohist",
                 "--turbo", "--background", "--bg", "--verified",
                 "--yes", "-y", "--force", "--quiet", "-q"
                Return True
            Case Else
                Return False
        End Select
    End Function

    Private Function IsExecutableToken(token As String) As Boolean
        Dim t = If(token, "").Trim()
        If t.Length = 0 Then Return False
        Dim sep = Math.Max(t.LastIndexOf("\"c), t.LastIndexOf("/"c))
        Dim leaf = If(sep >= 0, t.Substring(sep + 1), t).ToLowerInvariant()
        Select Case leaf
            Case "filedo", "filedo.exe", "filedo_check", "filedo_check.exe",
                 "filedo_fill", "filedo_fill.exe", "filedo_test", "filedo_test.exe"
                Return True
            Case Else
                Return False
        End Select
    End Function

    Private Function IsTargetKindWord(lt As String) As Boolean
        Return lt = "device" OrElse lt = "folder" OrElse lt = "file" OrElse lt = "network"
    End Function

    Private Function LooksLikePath(token As String) As Boolean
        If String.IsNullOrEmpty(token) Then Return False
        Return token.IndexOf("\"c) >= 0 OrElse token.IndexOf("/"c) >= 0 OrElse token.IndexOf(":"c) >= 0
    End Function

    Private Function TryMatchVerb(tokens As List(Of String), idx As Integer, ByRef opKey As String, ByRef fallback As String) As Boolean
        If idx < 0 OrElse idx >= tokens.Count Then Return False
        Dim w0 = tokens(idx).ToLowerInvariant()
        Dim w1 = If(idx + 1 < tokens.Count, tokens(idx + 1).ToLowerInvariant(), "")

        If w0 = "backup" AndAlso w1 = "verify" Then
            opKey = "rail_job_backup_verify"
            Return True
        End If

        If w0 = "vd" Then
            Dim subVerb = CanonicalVdSubVerb(w1)
            If subVerb <> "" AndAlso JobCatalogue.GetJob("rail_job_vd_" & subVerb) IsNot Nothing Then
                opKey = "rail_job_vd_" & subVerb
                Return True
            End If
            fallback = If(w1 = "", "vd", "vd " & w1)
            Return True
        End If

        If (w0 = "fdsec" OrElse w0 = "fds") AndAlso w1 <> "" Then
            fallback = "fdsec " & w1
            Return True
        End If

        If w0 = "receipt" AndAlso w1 = "verify" Then
            fallback = "receipt verify"
            Return True
        End If

        ' FILEDO-1337: the Inspect page's Data mode.
        If w0 = "data" AndAlso (w1 = "get" OrElse w1 = "query") Then
            opKey = "rail_job_inspect"
            Return True
        End If

        Select Case w0
            Case "test" : opKey = "rail_job_capacity" : Return True
            Case "speed" : opKey = "rail_job_speed" : Return True
            Case "info" : opKey = "rail_job_info" : Return True
            Case "list", "ls", "sizes", "find-text", "text-info", "hash", "inspect"
                opKey = "rail_job_inspect" : Return True
            Case "check", "chk" : opKey = "rail_job_damaged" : Return True
            Case "probe" : opKey = "rail_job_probe" : Return True
            Case "recover" : opKey = "rail_job_recover" : Return True
            Case "cd", "check-duplicates" : opKey = "rail_job_duplicates" : Return True
            Case "compare", "cmp" : opKey = "rail_job_compare" : Return True
            Case "clean" : opKey = "rail_job_clean" : Return True
            Case "copy", "cp", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy"
                opKey = "rail_job_copy" : Return True
            Case "fill" : opKey = "rail_job_fill" : Return True
            Case "wipe" : opKey = "rail_job_wipe" : Return True
            Case "secure", "sec" : opKey = "rail_job_secure" : Return True
            Case "unsecure", "uns", "unsec" : opKey = "rail_job_unsecure" : Return True
            Case "reveal", "rev" : opKey = "rail_job_reveal" : Return True
            Case "backup" : opKey = "rail_job_backup" : Return True
            Case "restore" : opKey = "rail_job_restore" : Return True
            Case "archive", "mirror", "offload", "select", "chain", "apply", "rehash",
                 "query", "undo", "from", "batch", "help", "version", "status", "job", "vm", "power"
                fallback = w0 : Return True
            Case Else
                Return False
        End Select
    End Function

    Private Function CanonicalVdSubVerb(subVerb As String) As String
        Select Case subVerb
            Case "create" : Return "new"
            Case "mnt", "attach" : Return "mount"
            Case "umount", "detach" : Return "unmount"
            Case "i" : Return "info"
            Case "vfy" : Return "verify"
            Case "ext", "extract" : Return "export"
            Case "shrink" : Return "compact"
            Case "resize" : Return "grow"
            Case "erase" : Return "destroy"
            Case "ls" : Return "list"
            Case Else : Return subVerb
        End Select
    End Function

    Private Sub ApplyParsedHeader(row As HistoryReportRow, content As String)
        If row Is Nothing OrElse String.IsNullOrEmpty(content) Then Return
        Dim lines = content.Split(New String() {ControlChars.CrLf, ControlChars.Lf, ControlChars.Cr}, StringSplitOptions.None)
        Dim opKey = ""
        Dim opFallback = ""
        Dim verdictKind = ""
        ParseReportHeaderLines(lines, opKey, opFallback, verdictKind)
        row.OperationKey = opKey
        row.OperationFallback = opFallback
        row.VerdictKind = verdictKind
    End Sub

    ' Exact parity with filedo_win_vb/HistoryView.vb ReadReportView: full when <= 260 KiB, else head + note + tail on line boundaries.
    Public Function ReadReportView(path As String, truncatedNote As String) As String
        Using fs As New FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
            If fs.Length <= ReportHeadBytes + ReportTailBytes Then
                Using r As New StreamReader(fs, New UTF8Encoding(False), True)
                    Return r.ReadToEnd()
                End Using
            End If

            Dim head = ReadBytes(fs, 0, ReportHeadBytes)
            Dim tail = ReadBytes(fs, fs.Length - ReportTailBytes, ReportTailBytes)

            Dim headText = Encoding.UTF8.GetString(head)
            Dim lastNl = headText.LastIndexOf(ControlChars.Lf)
            If lastNl >= 0 Then headText = headText.Substring(0, lastNl + 1)

            Dim tailText = Encoding.UTF8.GetString(tail)
            Dim firstNl = tailText.IndexOf(ControlChars.Lf)
            If firstNl >= 0 Then tailText = tailText.Substring(firstNl + 1)

            Return headText & Environment.NewLine & "[.. " & truncatedNote & " ..]" & Environment.NewLine &
                   Environment.NewLine & tailText
        End Using
    End Function

    Private Function ReadBytes(fs As FileStream, offset As Long, count As Integer) As Byte()
        Dim buf(count - 1) As Byte
        fs.Seek(offset, SeekOrigin.Begin)
        Dim got = 0
        While got < count
            Dim n = fs.Read(buf, got, count - got)
            If n <= 0 Then Exit While
            got += n
        End While
        If got < count Then ReDim Preserve buf(Math.Max(0, got) - 1)
        Return buf
    End Function

    Public Function FormatSize(bytes As Long) As String
        If bytes < 1024L Then Return bytes.ToString(CultureInfo.InvariantCulture) & " " & Localization.T("shell_history_unit_b")
        If bytes < 1024L * 1024L Then Return (bytes / 1024.0).ToString("0.0", CultureInfo.InvariantCulture) & " " & Localization.T("shell_history_unit_kib")
        Return (bytes / (1024.0 * 1024.0)).ToString("0.0", CultureInfo.InvariantCulture) & " " & Localization.T("shell_history_unit_mib")
    End Function

    Friend Function SyntheticDemoRows() As IReadOnlyList(Of HistoryReportRow)
        Dim rows = {
            New HistoryReportRow With {
                .FullPath = "%LOCALAPPDATA%\FileDO\reports\report_20261210_184207.log",
                .FileName = "report_20261210_184207.log",
                .WrittenAt = New DateTime(2026, 12, 10, 18, 42, 7),
                .SizeBytes = 1842L,
                .DisplayTime = "2026-12-10 18:42:07",
                .DemoContent = "FileDO run report" & Environment.NewLine &
                               "Command: filedo speed D:\" & Environment.NewLine &
                               "Started: 2026-12-10 18:42:07" & Environment.NewLine &
                               "Duration: 00:01:12" & Environment.NewLine &
                               "Read speed: 512.4 MB/s" & Environment.NewLine &
                               "Write speed: 468.9 MB/s" & Environment.NewLine &
                               "Exit code: 0" & Environment.NewLine &
                               "Verdict: PASS"
            },
            New HistoryReportRow With {
                .FullPath = "%LOCALAPPDATA%\FileDO\reports\report_20261210_171533.log",
                .FileName = "report_20261210_171533.log",
                .WrittenAt = New DateTime(2026, 12, 10, 17, 15, 33),
                .SizeBytes = 4210L,
                .DisplayTime = "2026-12-10 17:15:33",
                .DemoContent = "FileDO run report" & Environment.NewLine &
                               "Command: filedo D:\Work check" & Environment.NewLine &
                               "Started: 2026-12-10 17:15:33" & Environment.NewLine &
                               "Duration: 00:00:18" & Environment.NewLine &
                               "Checked files: 1,240" & Environment.NewLine &
                               "Exit code: 0" & Environment.NewLine &
                               "Verdict: PASS"
            },
            New HistoryReportRow With {
                .FullPath = "%LOCALAPPDATA%\FileDO\reports\report_20261209_090351.log",
                .FileName = "report_20261209_090351.log",
                .WrittenAt = New DateTime(2026, 12, 9, 9, 3, 51),
                .SizeBytes = 980L,
                .DisplayTime = "2026-12-09 09:03:51",
                .DemoContent = "FileDO run report" & Environment.NewLine &
                               "Command: filedo E: test 1024" & Environment.NewLine &
                               "Started: 2026-12-09 09:03:51" & Environment.NewLine &
                               "Duration: 00:00:44" & Environment.NewLine &
                               "Exit code: 0" & Environment.NewLine &
                               "Verdict: PASS"
            }
        }
        For Each r In rows
            ApplyParsedHeader(r, r.DemoContent)
        Next
        Return rows
    End Function

End Module
