Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading.Tasks
Imports Microsoft.Win32
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' Pre-send review of the redacted diagnostic archive (DIAGNOSTIC-REPORT 0.16 invariants 1-2).
' Ports filedo_win_vb/LogArchiveReviewDialog.vb onto Sza.UiKit.Model.ReportDialog.
Public Module LogArchiveReviewDialogSpec

    Public Function Build(pkg As LogArchivePackage, dict As Dictionary(Of String, String), ownerHandle As IntPtr) As ReportDialog
        Dim p = If(pkg, New LogArchivePackage())

        Dim tableSpec As New ListSpec(Of LogArchiveEntryInfo)(
            "archive-entries",
            Function(item) item.Name & "|" & item.UncompressedBytes.ToString(),
            Function(ct) Task.FromResult(Of IReadOnlyList(Of LogArchiveEntryInfo))(p.Entries)) With {
            .Filter = False,
            .DetailsPlace = DetailsPlace.Below,
            .Empty = Function() New EmptyState(T(dict, "logs_none")) With {.Glyph = "app.info"},
            .Columns = {
                New ListColumn(Of LogArchiveEntryInfo)("name", T(dict, "logs_review_entries_lbl"), Function(item) item.Name) With {
                    .MinWidth = 180,
                    .Weight = 2.0,
                    .Required = True,
                    .LtrValue = True
                },
                New ListColumn(Of LogArchiveEntryInfo)("size", T(dict, "vd_col_size"), Function(item) LogReport.FormatByteSize(item.UncompressedBytes)) With {
                    .Align = ColumnAlign.End,
                    .MinWidth = 80
                },
                New ListColumn(Of LogArchiveEntryInfo)("status", T(dict, "vd_col_state"), Function(item) StatusText(dict, item.Status)) With {
                    .MinWidth = 110
                }
            },
            .Details = Function(item) BuildEntryDetails(p, dict, item)
        }

        Dim openCmd As New KitCommand("open-archive", T(dict, "logs_review_btn_open"),
                                      Function(ctx)
                                          If Not LogReport.OpenArchiveFile(p.ArchivePath) Then
                                              WpfShellDialogs.Notice(ownerHandle, T(dict, "logs_title"),
                                                                     Localization.Format(TM(dict, "logs_review_open_failed_fmt"),
                                                                                         p.ArchivePath, T(dict, "logs_problem_explorer")))
                                          End If
                                          Return Task.CompletedTask
                                      End Function) With {
            .Glyph = "content.folder",
            .Place = CommandPlace.Bar
        }

        Dim saveCmd As New KitCommand("save-copy", T(dict, "logs_review_btn_save"),
                                      Function(ctx)
                                          SaveCopyInteractive(ownerHandle, p, dict)
                                          Return Task.CompletedTask
                                      End Function) With {
            .Glyph = "action.save",
            .Place = CommandPlace.Bar
        }

        Dim cancelAns As New DialogAnswer("cancel", T(dict, "shell_btn_cancel"), AnswerRole.Cancel) With {
            .Glyph = "action.cancel",
            .IsDefault = p.OverAttachmentCeiling
        }
        Dim sendAns As New DialogAnswer("send", T(dict, "logs_review_btn_send"), AnswerRole.Affirmative) With {
            .Glyph = "action.email",
            .Enabled = Not p.OverAttachmentCeiling,
            .IsDefault = Not p.OverAttachmentCeiling
        }

        Dim summaryParts As New List(Of String) From {
            Localization.Format(T(dict, "logs_review_summary_fmt"), p.FileName, LogReport.FormatByteSize(p.ByteSize))
        }
        If p.OverAttachmentCeiling Then
            summaryParts.Add(Localization.Format(TM(dict, "logs_review_over_ceiling_fmt"),
                                                 LogReport.FormatByteSize(p.AttachmentCeilingBytes)))
        End If
        summaryParts.Add(TM(dict, "logs_review_privacy"))

        Return New ReportDialog("log-archive-review", T(dict, "logs_title"), String.Join(Environment.NewLine & Environment.NewLine, summaryParts)) With {
            .Severity = If(p.OverAttachmentCeiling, Tone.Warning, Tone.Info),
            .Width = DialogWidth.Wide,
            .Table = tableSpec,
            .Commands = {openCmd, saveCmd},
            .Answers = {cancelAns, sendAns}
        }
    End Function

    Public Function Show(ownerHandle As IntPtr, pkg As LogArchivePackage) As Boolean
        Dim dict = Localization.GetDict(ShellSettings.Language())
        Dim spec = Build(pkg, dict, ownerHandle)
        Dim outcome = KitDialogs.Show(ownerHandle, spec)
        Return outcome IsNot Nothing AndAlso String.Equals(outcome.AnswerId, "send", StringComparison.Ordinal)
    End Function

    Private Function BuildEntryDetails(pkg As LogArchivePackage, dict As Dictionary(Of String, String),
                                       item As LogArchiveEntryInfo) As SettingGroup()
        Dim text As String
        If item Is Nothing OrElse Not item.InZip OrElse item.Status = LogArchiveEntryStatus.Unreadable Then
            text = T(dict, "logs_review_preview_unavailable")
        Else
            Try
                Dim truncated = False
                text = LogReport.ReadEntryPreview(pkg.ArchivePath, item.Name, truncated)
                If truncated Then
                    text &= Environment.NewLine & Environment.NewLine &
                            Localization.Format(T(dict, "logs_review_preview_truncated_fmt"),
                                                LogReport.MaxPreviewChars.ToString(System.Globalization.CultureInfo.InvariantCulture))
                End If
            Catch ex As Exception
                ShellLog.Write("send logs: preview entry " & item.Name, ex)
                text = T(dict, "logs_review_preview_unavailable")
            End Try
        End If
        Return {
            New SettingGroup("entry-preview", T(dict, "logs_review_preview_lbl")) With {
                .Collapsible = False,
                .InitiallyOpen = True,
                .Flow = GroupFlow.OneColumn,
                .Rows = {
                    New InfoSetting("preview-body", "") With {
                        .Value = Function() text,
                        .Monospace = True,
                        .LtrValue = True
                    }
                }
            }
        }
    End Function

    Private Sub SaveCopyInteractive(ownerHandle As IntPtr, pkg As LogArchivePackage, dict As Dictionary(Of String, String))
        Dim dlg As New SaveFileDialog() With {
            .Title = T(dict, "logs_review_btn_save"),
            .FileName = pkg.FileName,
            .DefaultExt = "zip",
            .Filter = T(dict, "logs_review_save_filter") & "|*.zip"
        }
        If dlg.ShowDialog(WpfUiHelpers.OwnerWindowOf(ownerHandle)) <> True OrElse String.IsNullOrWhiteSpace(dlg.FileName) Then Return
        Try
            File.Copy(pkg.ArchivePath, dlg.FileName, overwrite:=True)
        Catch ex As Exception
            ShellLog.Write("send logs: save archive copy", ex)
            If WpfShellDialogs.Problem(ownerHandle,
                                       Localization.Format(TM(dict, "logs_review_save_failed_fmt"), dlg.FileName, Problems.Cause(ex)),
                                       T(dict, "shell_btn_retry"), offerLogs:=False, actionGlyph:="action.retry") Then
                SaveCopyInteractive(ownerHandle, pkg, dict)
            End If
        End Try
    End Sub

    Private Function StatusText(dict As Dictionary(Of String, String), status As LogArchiveEntryStatus) As String
        Select Case status
            Case LogArchiveEntryStatus.Truncated : Return T(dict, "logs_review_status_truncated")
            Case LogArchiveEntryStatus.Omitted : Return T(dict, "logs_review_status_omitted")
            Case LogArchiveEntryStatus.Unreadable : Return T(dict, "logs_review_status_unreadable")
            Case Else : Return T(dict, "logs_review_status_included")
        End Select
    End Function

    Private Function T(dict As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(key, v) Then Return v
        Return Localization.T(key)
    End Function

    Private Function TM(dict As Dictionary(Of String, String), key As String) As String
        Return Localization.Multiline(T(dict, key))
    End Function

End Module
