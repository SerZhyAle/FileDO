Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Threading
Imports System.Threading.Tasks
Imports Microsoft.Win32
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' The "Open an archive" view of the "Backup sets" page (FILEDO-1330): `backup set map` shows what a
' set archive holds and where it would return, `restore --dry-run` shows what writing would do, and
' `restore` writes. Where a file returns to and what differs are the CLI's answers, never this view's.
Partial Public Module BackupSetsPageSpec

    ' What the person has chosen for one archive. The password lives only as long as the page.
    Friend NotInheritable Class BackupSetOpenChoices
        Public Property Archive As String = ""
        ' Nothing for a plain zip.
        Public Property Password As String = Nothing
        Public Property Remap As New BackupSetRemap()
        Public ReadOnly Property Only As New List(Of String)()
        ' Empty until the person decides; nothing is preselected.
        Public Property OnConflict As String = ""

        Public Function Options(dryRun As Boolean) As BackupSetRestoreOptions
            Dim o As New BackupSetRestoreOptions With {
                .Remap = Remap,
                .OnConflict = If(dryRun, "", OnConflict),
                .Password = Password,
                .DryRun = dryRun
            }
            o.OnlyItems.AddRange(Only)
            Return o
        End Function
    End Class

    Private NotInheritable Class OpenState
        Public Choices As New BackupSetOpenChoices()
        Public Map As BackupSetAnswer
        ' The dry run of the present choices; Nothing after any change of them.
        Public Check As BackupSetAnswer
        Public Done As String = ""
        Public Busy As Boolean
    End Class

    Private NotInheritable Class OpenRow
        Public Property Id As String = ""
        Public Property Differs As Boolean
        Public Property Chosen As Boolean = True
        Public Property Original As String = ""
        Public Property Target As String = ""
        Public Property Files As Long? = Nothing
        Public Property Bytes As Long? = Nothing
    End Class

    Private Function OpenView(state As PageState, controller As JobSessionController) As ListPageView
        Dim open As New OpenState()

        Dim list As New ListSpec(Of OpenRow)(
            "backup-set-open",
            Function(r) r.Differs.ToString() & "|" & r.Id & "|" & r.Target,
            Function(ct) Task.FromResult(OpenRows(open))) With {
            .MultiSelect = True,
            .Empty = Function() New EmptyState(Localization.T("backupset_open_empty")) With {.Glyph = "action.archive"},
            .Columns = {
                New ListColumn(Of OpenRow)("kind", Localization.T("backupset_col_kind"),
                                           Function(r) Localization.T(If(r.Differs, "backupset_open_differs",
                                                                         If(r.Chosen, "backupset_open_returned", "backupset_open_not_chosen")))) With {
                    .MinWidth = 130,
                    .Required = True
                },
                New ListColumn(Of OpenRow)("original", Localization.T("backupset_open_col_original"), Function(r) r.Original) With {
                    .MinWidth = 180,
                    .Weight = 2.0,
                    .LtrValue = True
                },
                New ListColumn(Of OpenRow)("target", Localization.T("backupset_open_col_target"), Function(r) r.Target) With {
                    .MinWidth = 220,
                    .Weight = 3.0,
                    .LtrValue = True,
                    .Required = True
                },
                New ListColumn(Of OpenRow)("files", Localization.T("backupset_col_files"),
                                           Function(r) If(r.Files.HasValue, r.Files.Value.ToString("N0", CultureInfo.CurrentCulture), "")) With {
                    .Align = ColumnAlign.End,
                    .MinWidth = 60
                },
                New ListColumn(Of OpenRow)("size", Localization.T("shell_history_col_size"),
                                           Function(r) If(r.Bytes.HasValue, HistoryPageSpec.FormatSize(r.Bytes.Value), "")) With {
                    .Align = ColumnAlign.End,
                    .MinWidth = 70
                }
            },
            .Commands = {
                New KitCommand("open-folder-for", Localization.T("backupset_open_to_folder"),
                               Function(ctx) RemapItemAsync(state, open, ctx)) With {
                    .Glyph = "action.choose-folder",
                    .NeedsSelection = True,
                    .SingleSelection = True,
                    .Place = CommandPlace.Bar Or CommandPlace.RowMenu
                },
                New KitCommand("open-only", Localization.T("backupset_open_only"),
                               Function(ctx)
                                   Dim ids = ctx.SelectedRows.OfType(Of OpenRow)().Where(Function(r) Not r.Differs).Select(Function(r) r.Id).ToList()
                                   If ids.Count = 0 OrElse open.Busy Then Return Task.CompletedTask
                                   open.Choices.Only.Clear()
                                   open.Choices.Only.AddRange(ids)
                                   Return ChangedAsync(open, ctx)
                               End Function) With {
                    .Glyph = "action.confirm",
                    .NeedsSelection = True,
                    .Place = CommandPlace.Bar Or CommandPlace.RowMenu
                },
                New KitCommand("open-all", Localization.T("backupset_open_all"),
                               Function(ctx)
                                   open.Choices.Only.Clear()
                                   Return ChangedAsync(open, ctx)
                               End Function) With {
                    .Glyph = "action.archive",
                    .CanRun = Function(ctx) open.Choices.Only.Count > 0 AndAlso Not open.Busy
                }
            }
        }

        Return New ListPageView("open", Localization.T("backupset_view_open"), list) With {
            .Above = {ArchiveGroup(state, open), TargetGroup(state, open), WriteGroup(state, open, controller),
                      ProblemGroup(state, "open")}
        }
    End Function

    Private Function ArchiveGroup(state As PageState, open As OpenState) As SettingGroup
        Return New SettingGroup("backup-set-open-archive", "") With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("backup-set-open-file", Localization.T("backupset_open_lbl_archive")) With {
                    .IsData = True,
                    .Value = Function() If(open.Choices.Archive = "", "-", open.Choices.Archive)
                },
                New InfoSetting("backup-set-open-made", Localization.T("backupset_lbl_set")) With {
                    .IsData = True,
                    .Value = Function()
                                 Dim m = open.Map?.Manifest
                                 If m Is Nothing Then Return "-"
                                 Return Localization.Format(Localization.T("backupset_open_made_fmt"), m.SetName,
                                                            m.CreatedAt.ToLocalTime().ToString("g", CultureInfo.CurrentCulture), m.SourceHost)
                             End Function
                }
            },
            .Commands = {
                New KitCommand("open-archive", Localization.T("backupset_open_pick"),
                               Function(ctx) PickArchiveAsync(state, open, ctx)) With {
                    .Glyph = "action.choose-file",
                    .CanRun = Function(ctx) Not open.Busy
                }
            }
        }
    End Function

    Private Function TargetGroup(state As PageState, open As OpenState) As SettingGroup
        Dim ready = Function() open.Map IsNot Nothing AndAlso Not open.Busy
        Return New SettingGroup("backup-set-open-targets", Localization.T("backupset_open_targets")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Commands = {
                New KitCommand("open-my-user", Localization.T("backupset_open_my_user"),
                               Function(ctx) RemapAsync(state, open, ctx, Sub(r)
                                                                              r.RemapUser = True
                                                                              r.UserProfile = ""
                                                                          End Sub)) With {
                    .Glyph = "action.confirm",
                    .CanRun = Function(ctx) ready()
                },
                New KitCommand("open-other-user", Localization.T("backupset_open_other_user"),
                               Function(ctx)
                                   Dim folder = PickOneFolder(ctx)
                                   If folder = "" Then Return Task.CompletedTask
                                   Return RemapAsync(state, open, ctx, Sub(r)
                                                                           r.RemapUser = True
                                                                           r.UserProfile = folder
                                                                       End Sub)
                               End Function) With {
                    .Glyph = "action.choose-folder",
                    .CanRun = Function(ctx) ready()
                },
                New KitCommand("open-drive", Localization.T("backupset_open_drive"),
                               Function(ctx)
                                   Dim text = AskText(ctx, "backupset_open_drive", "backupset_open_lbl_drive")
                                   If text = "" Then Return Task.CompletedTask
                                   Dim parts = text.Split("="c)
                                   If parts.Length <> 2 OrElse parts(0).Trim() = "" OrElse parts(1).Trim() = "" Then
                                       ctx.Session.Notify(Localization.T("backupset_open_lbl_drive"), Tone.Danger)
                                       Return Task.CompletedTask
                                   End If
                                   Return RemapAsync(state, open, ctx,
                                                     Sub(r) SetMapping(r.Drives, parts(0).Trim(), parts(1).Trim()))
                               End Function) With {
                    .Glyph = "action.choose-folder",
                    .CanRun = Function(ctx) ready()
                },
                New KitCommand("open-original", Localization.T("backupset_open_original"),
                               Function(ctx) RemapAsync(state, open, ctx, Sub(r)
                                                                              r.Prefixes.Clear()
                                                                              r.Drives.Clear()
                                                                              r.RemapUser = False
                                                                              r.UserProfile = ""
                                                                          End Sub)) With {
                    .Glyph = "action.clear-input",
                    .CanRun = Function(ctx) open.Choices.Archive <> "" AndAlso Not open.Busy
                }
            }
        }
    End Function

    Private Function WriteGroup(state As PageState, open As OpenState, controller As JobSessionController) As SettingGroup
        Return New SettingGroup("backup-set-open-write", Localization.T("backupset_open_write")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("backup-set-open-summary", Localization.T("backupset_open_lbl_check")) With {
                    .IsData = True,
                    .Value = Function() CheckText(open)
                },
                New ChoiceSetting("backup-set-open-conflict", Localization.T("backupset_open_lbl_conflict")) With {
                    .Choices = Function() {"", "keep", "replace", "newer", "rename"}.Select(
                        Function(token) New ChoiceItem(token, Localization.T("backupset_open_conflict_" & If(token = "", "none", token)))).ToArray(),
                    .Read = Function() open.Choices.OnConflict,
                    .Write = Sub(v)
                                 If String.Equals(If(v, ""), open.Choices.OnConflict, StringComparison.Ordinal) Then Return
                                 open.Choices.OnConflict = If(v, "")
                                 Dim changed = state.Changed
                                 If changed IsNot Nothing Then System.Windows.Threading.Dispatcher.CurrentDispatcher.BeginInvoke(changed)
                             End Sub
                }
            },
            .Commands = {
                New KitCommand("open-check", Localization.T("backupset_open_check"),
                               Function(ctx) CheckAsync(state, open, ctx)) With {
                    .Glyph = "action.confirm",
                    .CanRun = Function(ctx) open.Map IsNot Nothing AndAlso Not open.Busy
                },
                New KitCommand("open-return", Localization.T("backupset_open_return"),
                               Function(ctx) StartRestore(state, open, controller, ctx)) With {
                    .Glyph = "action.archive",
                    .DisabledReason = Function(ctx)
                                          If open.Check Is Nothing Then Return Localization.T("backupset_open_why_check")
                                          If open.Check.Conflicts.Count > 0 AndAlso open.Choices.OnConflict = "" Then Return Localization.T("backupset_open_why_conflict")
                                          If controller.JobRun.IsRunning Then Return Localization.Format(Localization.T("shell_busy_fmt"), controller.JobRun.ActiveJobLabel)
                                          Return ""
                                      End Function
                },
                New KitCommand("open-stop", Localization.T("shell_btn_stop"),
                               Function(ctx)
                                   If PackingHere(controller) Then controller.JobRun.RequestStop()
                                   Return Task.CompletedTask
                               End Function) With {
                    .Glyph = "action.cancel",
                    .CanRun = Function(ctx) PackingHere(controller)
                }
            }
        }
    End Function

    Private Function CheckText(open As OpenState) As String
        If open.Check Is Nothing Then Return If(open.Done = "", "-", open.Done)
        Return Localization.Format(Localization.T("backupset_open_check_fmt"),
                                   Number(open.Check, "plannedFiles"), Number(open.Check, "identicalFiles"),
                                   open.Check.Conflicts.Count)
    End Function

    Private Function Number(answer As BackupSetAnswer, name As String) As Long
        Dim n As Long = 0
        answer.Numbers.TryGetValue(name, n)
        Return n
    End Function

    Private Function OpenRows(open As OpenState) As IReadOnlyList(Of OpenRow)
        Dim rows As New List(Of OpenRow)()
        If open.Map Is Nothing Then Return rows
        For Each entry In open.Map.Targets
            rows.Add(New OpenRow With {
                .Id = entry.Id, .Original = entry.OriginalPath, .Target = entry.TargetPath, .Files = entry.Files, .Bytes = entry.Bytes,
                .Chosen = open.Choices.Only.Count = 0 OrElse open.Choices.Only.Contains(entry.Id)
            })
        Next
        If open.Check IsNot Nothing Then
            For Each c In open.Check.Conflicts
                rows.Add(New OpenRow With {.Id = c.ItemId, .Differs = True, .Target = c.TargetPath, .Bytes = c.Size})
            Next
        End If
        Return rows
    End Function

    ' Any change of the choices makes the last check stale and takes the decision back.
    Private Function ChangedAsync(open As OpenState, ctx As CommandContext) As Task
        open.Check = Nothing
        open.Done = ""
        open.Choices.OnConflict = ""
        Return ctx.Session.RefreshAsync()
    End Function

    Private Sub SetMapping(map As List(Of KeyValuePair(Of String, String)), from As String, toPath As String)
        map.RemoveAll(Function(p) String.Equals(p.Key, from, StringComparison.OrdinalIgnoreCase))
        map.Add(New KeyValuePair(Of String, String)(from, toPath))
    End Sub

    Private Function PickOneFolder(ctx As CommandContext) As String
        Dim dlg As New OpenFolderDialog()
        If dlg.ShowDialog(WpfUiHelpers.OwnerWindowOf(ctx.Session.OwnerHandle)) <> True Then Return ""
        Return dlg.FolderName
    End Function

    Private Async Function PickArchiveAsync(state As PageState, open As OpenState, ctx As CommandContext) As Task
        Dim dlg As New OpenFileDialog() With {.Filter = "*.zip;*.fd-sec|*.zip;*.fd-sec"}
        If dlg.ShowDialog(WpfUiHelpers.OwnerWindowOf(ctx.Session.OwnerHandle)) <> True Then Return
        Dim choices As New BackupSetOpenChoices With {.Archive = dlg.FileName}
        If String.Equals(Path.GetExtension(dlg.FileName), ".fd-sec", StringComparison.OrdinalIgnoreCase) Then
            Dim typed As String = Nothing
            If Not AskOpenPassword(ctx, typed) Then Return
            choices.Password = typed
        End If
        open.Choices = choices
        open.Map = Nothing
        Await MapAsync(state, open, ctx)
    End Function

    Private Function AskOpenPassword(ctx As CommandContext, ByRef password As String) As Boolean
        Dim typed As String = Nothing
        Dim dlg As New SecretDialog("backup-set-open-password", Localization.T("backupset_open_pick"),
                                    Localization.T("shell_cred_empty"),
                                    Function(secret, ct)
                                        typed = If(secret, "")
                                        Return Task.FromResult(Of String)(Nothing)
                                    End Function) With {
            .Width = DialogWidth.Medium,
            .FieldCaption = Localization.T("shell_lbl_password"),
            .MinLength = 0,
            .AcceptCaption = Localization.T("backupset_open_pick"),
            .EmptyNotice = Localization.T("shell_cred_empty")
        }
        Dim outcome = KitDialogs.Show(ctx.Session.OwnerHandle, dlg)
        If outcome Is Nothing OrElse Not outcome.IsAffirmative OrElse typed Is Nothing Then Return False
        password = typed
        Return True
    End Function

    Private Async Function MapAsync(state As PageState, open As OpenState, ctx As CommandContext) As Task
        open.Busy = True
        Try
            Dim c = open.Choices
            Dim answer = Await RunAsync(state, BackupSetArgs.Map(c.Archive, c.Remap, c.Password), CancellationToken.None, keepReport:=False)
            open.Map = answer
            If answer Is Nothing Then ctx.Session.Notify(state.Problem, Tone.Danger)
        Finally
            open.Busy = False
        End Try
        Await ChangedAsync(open, ctx)
    End Function

    Private Async Function RemapAsync(state As PageState, open As OpenState, ctx As CommandContext,
                                      change As Action(Of BackupSetRemap)) As Task
        change(open.Choices.Remap)
        Await MapAsync(state, open, ctx)
    End Function

    ' A file item moves with its folder: the mapping is a folder prefix.
    Private Async Function RemapItemAsync(state As PageState, open As OpenState, ctx As CommandContext) As Task
        Dim row = TryCast(ctx.SelectedRows.FirstOrDefault(), OpenRow)
        If row Is Nothing OrElse row.Differs OrElse open.Map Is Nothing OrElse open.Busy Then Return
        Dim target = open.Map.Targets.FirstOrDefault(Function(x) x.Id = row.Id)
        If target Is Nothing Then Return
        Dim from = If(target.Kind = "file", Path.GetDirectoryName(target.OriginalPath), target.OriginalPath)
        Dim folder = PickOneFolder(ctx)
        If folder = "" OrElse String.IsNullOrEmpty(from) Then Return
        Await RemapAsync(state, open, ctx, Sub(r) SetMapping(r.Prefixes, from, folder))
    End Function

    Private Async Function CheckAsync(state As PageState, open As OpenState, ctx As CommandContext) As Task
        If open.Map Is Nothing Then Return
        open.Busy = True
        Try
            open.Choices.OnConflict = ""
            open.Done = ""
            open.Check = Nothing
            open.Check = Await RunAsync(state, BackupSetArgs.Restore(open.Choices.Archive, open.Choices.Options(dryRun:=True)),
                                        CancellationToken.None, keepReport:=False)
            If open.Check Is Nothing Then ctx.Session.Notify(state.Problem, Tone.Danger)
        Finally
            open.Busy = False
        End Try
        Await ctx.Session.RefreshAsync()
    End Function

    ' Returns at once, as packing does, so Stop stays usable.
    Private Function StartRestore(state As PageState, open As OpenState, controller As JobSessionController,
                                  ctx As CommandContext) As Task
        If open.Check Is Nothing OrElse controller.JobRun.IsRunning Then Return Task.CompletedTask
        If open.Check.Conflicts.Count > 0 AndAlso open.Choices.OnConflict = "" Then Return Task.CompletedTask
        Dim line = BackupSetArgs.Restore(open.Choices.Archive, open.Choices.Options(dryRun:=False))
        Dim ignored = RestoreAsync(state, open, controller, ctx.Session, line)
        Return Task.CompletedTask
    End Function

    Private Async Function RestoreAsync(state As PageState, open As OpenState, controller As JobSessionController,
                                        session As IPageSession, line As BackupSetLine) As Task
        Try
            Dim res = Await controller.JobRun.StartRunAsync(
                PageId, Localization.T(PageId), "restore", False, False, False, False, open.Choices.Archive,
                line.Args, line.EnvVars)
            If res Is Nothing Then Return
            Dim answer = BackupSetAnswer.FromRun(res)
            open.Check = Nothing
            open.Choices.OnConflict = ""
            open.Done = Localization.T("shell_verdict_" & res.Verdict.ToLowerInvariant().Replace(" ", "_"))
            state.Problem = ""
            If res.ExitCode <> 0 AndAlso res.Verdict <> "Stopped" Then
                Dim why = If(answer Is Nothing OrElse answer.Message = "",
                             "exit " & res.ExitCode.ToString(CultureInfo.InvariantCulture), answer.Message)
                state.Problem = Localization.Format(Localization.T("backupset_failed_fmt"), why)
                session.Notify(state.Problem, Tone.Danger)
            ElseIf answer IsNot Nothing AndAlso res.ExitCode = 0 Then
                open.Done &= " - " & Localization.Format(Localization.T("backupset_open_done_fmt"),
                                                         Number(answer, "createdFiles"), Number(answer, "replacedFiles"),
                                                         Number(answer, "renamedFiles"), Number(answer, "keptFiles"))
            End If
            Await session.RefreshAsync()
        Catch ex As Exception
            ShellLog.Write("restore a backup set", ex)
        End Try
    End Function

End Module
