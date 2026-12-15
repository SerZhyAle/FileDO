Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Threading
Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' History & Run Reports page on Sza.UiKit ListPage with DetailsPlace.Beside and async ReadReportView.
Public Module HistoryPageSpec

    Public Const ReportHeadBytes As Integer = 4 * 1024
    Public Const ReportTailBytes As Integer = 256 * 1024

    Friend DemoRowsForCapture As IReadOnlyList(Of HistoryReportRow) = Nothing

    Public NotInheritable Class HistoryReportRow
        Public Property FullPath As String
        Public Property FileName As String
        Public Property WrittenAt As DateTime
        Public Property SizeBytes As Long
        Public Property DisplayTime As String
        Public Property DisplaySize As String
        Public Property DemoContent As String
    End Class

    Private NotInheritable Class HistorySnapshot
        Public StatusText As String = ""
        Public Rows As IReadOnlyList(Of HistoryReportRow) = Array.Empty(Of HistoryReportRow)()
        Public DirPath As String = ""
        Public HasError As Boolean
    End Class

    Public Function Build(host As FileDoKitHost) As ListPage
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
            .FilterText = Function(r) r.DisplayTime & " " & r.FileName,
            .Empty = Function() New EmptyState(Localization.T("shell_no_history_records")) With {
                .Glyph = "content.history"
            },
            .Columns = {
                New ListColumn(Of HistoryReportRow)("time", ColumnHeader("time"), Function(r) r.DisplayTime) With {
                    .SortKey = Function(r) r.WrittenAt,
                    .MinWidth = 135,
                    .Required = True
                },
                New ListColumn(Of HistoryReportRow)("name", ColumnHeader("name"), Function(r) r.FileName) With {
                    .MinWidth = 180,
                    .Weight = 2.0,
                    .LtrValue = True
                },
                New ListColumn(Of HistoryReportRow)("size", ColumnHeader("size"), Function(r) r.DisplaySize) With {
                    .Align = ColumnAlign.End,
                    .SortKey = Function(r) r.SizeBytes,
                    .MinWidth = 72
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
                },
                New KitCommand("refresh-reports", Localization.T("shell_btn_refresh"),
                               Function(ctx)
                                   Return ctx.Session.RefreshAsync()
                               End Function) With {
                    .Glyph = "action.refresh",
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
                    list.Add(New HistoryReportRow With {
                        .FullPath = fi.FullName,
                        .FileName = fi.Name,
                        .WrittenAt = fi.LastWriteTime,
                        .SizeBytes = fi.Length,
                        .DisplayTime = fi.LastWriteTime.ToString("yyyy-MM-dd HH:mm:ss", CultureInfo.InvariantCulture),
                        .DisplaySize = FormatSize(fi.Length)
                    })
                Next
            End If
        Catch ex As Exception
            ShellLog.Write("list the run reports", ex)
            snapshot.HasError = True
            snapshot.StatusText = Localization.Format(Localization.T("shell_report_read_error"), Problems.Cause(ex))
        End Try
        snapshot.Rows = list
        Return list
    End Function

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

    Private Function FormatSize(bytes As Long) As String
        If bytes < 1024L Then Return bytes.ToString(CultureInfo.InvariantCulture) & " B"
        If bytes < 1024L * 1024L Then Return (bytes / 1024.0).ToString("0.0", CultureInfo.InvariantCulture) & " KiB"
        Return (bytes / (1024.0 * 1024.0)).ToString("0.0", CultureInfo.InvariantCulture) & " MiB"
    End Function

    Private Function ColumnHeader(col As String) As String
        Dim lang = ShellSettings.Language()
        Select Case col
            Case "time"
                Select Case lang
                    Case "ru" : Return "Время"
                    Case "uk" : Return "Час"
                    Case "de" : Return "Zeit"
                    Case "fr" : Return "Heure"
                    Case Else : Return "Time"
                End Select
            Case "name"
                Select Case lang
                    Case "ru" : Return "Отчёт"
                    Case "uk" : Return "Звіт"
                    Case "de" : Return "Bericht"
                    Case "fr" : Return "Rapport"
                    Case Else : Return "Report"
                End Select
            Case Else
                Select Case lang
                    Case "ru" : Return "Размер"
                    Case "uk" : Return "Розмір"
                    Case "de" : Return "Größe"
                    Case "fr" : Return "Taille"
                    Case Else : Return "Size"
                End Select
        End Select
    End Function

    Friend Function SyntheticDemoRows() As IReadOnlyList(Of HistoryReportRow)
        Return {
            New HistoryReportRow With {
                .FullPath = "%LOCALAPPDATA%\FileDO\reports\report_20261210_184207.log",
                .FileName = "report_20261210_184207.log",
                .WrittenAt = New DateTime(2026, 12, 10, 18, 42, 7),
                .SizeBytes = 1842L,
                .DisplayTime = "2026-12-10 18:42:07",
                .DisplaySize = "1.8 KiB",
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
                .DisplaySize = "4.1 KiB",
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
                .DisplaySize = "980 B",
                .DemoContent = "FileDO run report" & Environment.NewLine &
                               "Command: filedo E: test 1024" & Environment.NewLine &
                               "Started: 2026-12-09 09:03:51" & Environment.NewLine &
                               "Duration: 00:00:44" & Environment.NewLine &
                               "Exit code: 0" & Environment.NewLine &
                               "Verdict: PASS"
            }
        }
    End Function

End Module
