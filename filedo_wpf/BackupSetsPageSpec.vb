Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Threading
Imports Microsoft.Win32
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' The "Backup sets" page (FILEDO-1328): make and edit a set and see what will go in. It runs the
' `filedo backup set ..` lines of BackupSetData.vb and shows their answers; what is left out, what
' looks like a secret and what a set may hold are the CLI's rules, never this page's.
' Packing (FILEDO-1329) is `backup set run` on the window's job runner, the one the job pages use.
Partial Public Module BackupSetsPageSpec

    Public Enum BackupSetRowKind
        ItemFolder
        ItemFile
        LeavePlace
        LeaveFolders
        LeaveFiles
        KeptSecret
        PlanItem
        PlanTotal
        PlanLeftOut
        PlanSecret
    End Enum

    Public NotInheritable Class BackupSetRow
        Public Property Kind As BackupSetRowKind
        ' The path or the name pattern the row is about; empty on the total rows.
        Public Property Value As String = ""
        Public Property Files As Long? = Nothing
        Public Property Bytes As Long? = Nothing
    End Class

    ' What the page has read. Replaced whole, never edited in place: the list loads off the UI thread.
    Private NotInheritable Class PageState
        Public Sets As List(Of BackupSetModel)
        Public Problem As String = ""
        Public Changed As Action
    End Class

    Private NotInheritable Class Unsubscribe
        Implements IDisposable

        Private ReadOnly _release As Action

        Public Sub New(release As Action)
            _release = release
        End Sub

        Public Sub Dispose() Implements IDisposable.Dispose
            _release()
        End Sub
    End Class

    ' Kept while the window lives, so coming back to the page shows the same set.
    Private _selected As String = ""

    ' The pack choices, kept while the window lives. The password is never kept.
    Private _destination As String = ""
    Private _level As String = ""
    Private _seal As Boolean = False
    Private _keepZip As Boolean = False
    Private _skipLinks As Boolean = False
    ' The last pack of this window: its set, verdict and the archive(s) it made.
    Private _packedSet As String = ""
    Private _packedVerdict As String = ""
    Private _packedPaths As String = ""
    ' A restore runs under the same page id (FILEDO-1330): only this says the run is a pack.
    Private _packing As Boolean = False

    Private Const PageId As String = "rail_job_backup_sets"

    Public Function Build(host As FileDoKitHost, controller As JobSessionController) As ListPage
        Dim state As New PageState()

        Dim contents As New ListSpec(Of BackupSetRow)(
            "backup-set-contents",
            Function(r) r.Kind.ToString() & "|" & r.Value,
            Function(ct) LoadContentsAsync(state, ct)) With {
            .MultiSelect = True,
            .Empty = Function() New EmptyState(Localization.T(If(_selected = "", "backupset_empty_none", "backupset_empty_set"))) With {
                .Glyph = "action.archive"
            },
            .Columns = {
                New ListColumn(Of BackupSetRow)("kind", Localization.T("backupset_col_kind"), Function(r) KindText(r.Kind)) With {
                    .MinWidth = 180,
                    .Required = True
                },
                New ListColumn(Of BackupSetRow)("value", Localization.T("backupset_col_path"), Function(r) r.Value) With {
                    .MinWidth = 260,
                    .Weight = 3.0,
                    .LtrValue = True,
                    .Required = True
                }
            },
            .Commands = {
                SetCommand(state, "add-folder", "backupset_add_folder", "action.choose-folder",
                           Function(ctx) EditAsync(state, ctx, Function(name) AddLine(name, PickFolders(ctx)))),
                SetCommand(state, "add-files", "backupset_add_files", "action.choose-file",
                           Function(ctx) EditAsync(state, ctx, Function(name) AddLine(name, PickFiles(ctx)))),
                SetCommand(state, "leave-folder", "backupset_leave_folder", "action.clear-input",
                           Function(ctx) EditAsync(state, ctx, Function(name) LeavePlaceLine(name, PickFolders(ctx)))),
                SetCommand(state, "leave-file", "backupset_leave_file", "action.clear-input",
                           Function(ctx) EditAsync(state, ctx, Function(name) LeavePlaceLine(name, PickFiles(ctx)))),
                SetCommand(state, "leave-dir-name", "backupset_leave_dir_name", "action.clear-input",
                           Function(ctx) EditAsync(state, ctx, Function(name)
                                                                  Dim text = AskText(ctx, "backupset_leave_dir_name", "backupset_lbl_folder_name")
                                                                  Return If(text = "", Nothing, BackupSetArgs.Exclude(name, dirs:={text}))
                                                              End Function)),
                SetCommand(state, "leave-glob", "backupset_leave_glob", "action.clear-input",
                           Function(ctx) EditAsync(state, ctx, Function(name)
                                                                  Dim text = AskText(ctx, "backupset_leave_glob", "backupset_lbl_glob")
                                                                  Return If(text = "", Nothing, BackupSetArgs.Exclude(name, files:={text}))
                                                              End Function)),
                SetCommand(state, "keep-secret-file", "backupset_keep_secret", "action.confirm",
                           Function(ctx) EditAsync(state, ctx, Function(name)
                                                                  Dim files = PickFiles(ctx)
                                                                  Return If(files.Length = 0, Nothing, BackupSetArgs.IncludeSecret(name, files))
                                                              End Function)),
                New KitCommand("remove-rows", Localization.T("backupset_remove"),
                               Function(ctx) RemoveRowsAsync(state, ctx)) With {
                    .Glyph = "action.delete",
                    .NeedsSelection = True,
                    .Place = CommandPlace.Bar Or CommandPlace.RowMenu
                }
            }
        }

        Dim plan As New ListSpec(Of BackupSetRow)(
            "backup-set-plan",
            Function(r) r.Kind.ToString() & "|" & r.Value,
            Function(ct) LoadPlanAsync(state, ct)) With {
            .Empty = Function() New EmptyState(Localization.T(If(_selected = "", "backupset_empty_none", "backupset_empty_set"))) With {
                .Glyph = "action.archive"
            },
            .Columns = {
                New ListColumn(Of BackupSetRow)("kind", Localization.T("backupset_col_kind"), Function(r) KindText(r.Kind)) With {
                    .MinWidth = 180,
                    .Required = True
                },
                New ListColumn(Of BackupSetRow)("value", Localization.T("backupset_col_path"), Function(r) r.Value) With {
                    .MinWidth = 240,
                    .Weight = 3.0,
                    .LtrValue = True,
                    .Required = True
                },
                New ListColumn(Of BackupSetRow)("files", Localization.T("backupset_col_files"),
                                                Function(r) If(r.Files.HasValue, r.Files.Value.ToString("N0", CultureInfo.CurrentCulture), "")) With {
                    .Align = ColumnAlign.End,
                    .MinWidth = 70
                },
                New ListColumn(Of BackupSetRow)("size", Localization.T("shell_history_col_size"),
                                                Function(r) If(r.Bytes.HasValue, HistoryPageSpec.FormatSize(r.Bytes.Value), "")) With {
                    .Align = ColumnAlign.End,
                    .MinWidth = 80
                }
            },
            .Commands = {
                New KitCommand("keep-it", Localization.T("backupset_keep_it"),
                               Function(ctx)
                                   Dim row = TryCast(ctx.SelectedRows.FirstOrDefault(), BackupSetRow)
                                   If row Is Nothing OrElse row.Kind <> BackupSetRowKind.PlanSecret Then Return Task.CompletedTask
                                   Return EditAsync(state, ctx, Function(name) BackupSetArgs.IncludeSecret(name, {row.Value}))
                               End Function) With {
                    .Glyph = "action.confirm",
                    .NeedsSelection = True,
                    .SingleSelection = True,
                    .Place = CommandPlace.Bar Or CommandPlace.RowMenu,
                    .DisabledReason = Function(ctx)
                                          Dim row = TryCast(ctx.SelectedRows.FirstOrDefault(), BackupSetRow)
                                          Return If(row IsNot Nothing AndAlso row.Kind = BackupSetRowKind.PlanSecret,
                                                    "", Localization.T("backupset_keep_it_why"))
                                      End Function
                }
            }
        }

        Return New ListPage With {
            .Views = {
                New ListPageView("contents", Localization.T("backupset_view_contents"), contents) With {.Above = {SetGroup(state, ""), PackGroup(state, controller, ""), ProblemGroup(state, "contents")}},
                New ListPageView("plan", Localization.T("backupset_view_plan"), plan) With {.Above = {SetGroup(state, "-plan"), PackGroup(state, controller, "-plan"), ProblemGroup(state, "plan")}},
                OpenView(state, controller)
            },
            .Refresh = Function(ct) LoadSetsAsync(state, ct),
            .Subscribe = Function(changed)
                             state.Changed = changed
                             Dim run = controller.JobRun
                             Dim running = run.IsRunning
                             Dim onRun As JobRunState.StateChangedEventHandler =
                                 Sub()
                                     ' Only a start or an end redraws: the status line shows the progress.
                                     If run.IsRunning = running Then Return
                                     running = run.IsRunning
                                     Dim redraw = state.Changed
                                     If redraw IsNot Nothing Then Dispatcher.CurrentDispatcher.BeginInvoke(redraw)
                                 End Sub
                             AddHandler run.StateChanged, onRun
                             run.SetActiveJobVisible(PageId, True)
                             Return New Unsubscribe(Sub()
                                                        RemoveHandler run.StateChanged, onRun
                                                        run.SetActiveJobVisible(PageId, False)
                                                        state.Changed = Nothing
                                                    End Sub)
                         End Function
        }
    End Function

    ' Why the last run failed. It stands above each view's list: those rows are read again after a load.
    Private Function ProblemGroup(state As PageState, viewId As String) As SettingGroup
        Return New SettingGroup("backup-set-problem-" & viewId, "") With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .VisibleWhen = Function() state.Problem <> "",
            .Rows = {
                New InfoSetting("backup-set-problem-" & viewId & "-text", "") With {
                    .IsData = True,
                    .Value = Function() state.Problem,
                    .Tone = Function() Tone.Danger
                }
            }
        }
    End Function

    ' Built once per view, so each copy carries its own ids.
    Private Function SetGroup(state As PageState, suffix As String) As SettingGroup
        Return New SettingGroup("backup-set-pick" & suffix, "") With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("backup-set" & suffix, Localization.T("backupset_lbl_set")) With {
                    .Choices = Function()
                                   Dim sets = state.Sets
                                   If sets Is Nothing OrElse sets.Count = 0 Then Return {New ChoiceItem("", "-")}
                                   Return sets.Select(Function(s) New ChoiceItem(s.Name, s.Name)).ToArray()
                               End Function,
                    .Read = Function() _selected,
                    .Write = Sub(v)
                                 If String.Equals(v, _selected, StringComparison.Ordinal) Then Return
                                 _selected = If(v, "")
                                 ' After the drop-down has finished its own change.
                                 Dim changed = state.Changed
                                 If changed IsNot Nothing Then Dispatcher.CurrentDispatcher.BeginInvoke(changed)
                             End Sub
                }
            },
            .Commands = {
                New KitCommand("new-set" & suffix, Localization.T("backupset_new"),
                               Function(ctx) NewSetAsync(state, ctx)) With {
                    .Glyph = "action.archive"
                },
                New KitCommand("delete-set" & suffix, Localization.T("backupset_delete"),
                               Function(ctx) EditAsync(state, ctx, Function(name) BackupSetArgs.Delete(name))) With {
                    .Glyph = "action.delete",
                    .Rank = CommandRank.Destructive,
                    .CanRun = Function(ctx) _selected <> "",
                    .Confirm = Function(ctx) New QuestionDialog("backup-set-delete", Localization.T("backupset_delete"),
                                                                Localization.Format(Localization.T("backupset_delete_fmt"), _selected)) With {
                        .Answers = {
                            New DialogAnswer("delete", Localization.T("backupset_delete"), AnswerRole.Affirmative),
                            New DialogAnswer("cancel", Localization.T("shell_btn_cancel"), AnswerRole.Cancel) With {.IsDefault = True}
                        }
                    }
                }
            }
        }
    End Function

    Private Function SetCommand(state As PageState, id As String, captionKey As String, glyph As String,
                                run As Func(Of CommandContext, Task)) As KitCommand
        Return New KitCommand(id, Localization.T(captionKey), run) With {
            .Glyph = glyph,
            .DisabledReason = Function(ctx) If(_selected = "", Localization.T("backupset_empty_none"), "")
        }
    End Function

    ' ---- pack ----

    Private Function PackingHere(controller As JobSessionController) As Boolean
        Return controller.JobRun.IsRunning AndAlso
               String.Equals(controller.JobRun.ActiveJobId, PageId, StringComparison.Ordinal)
    End Function

    Private Function PackGroup(state As PageState, controller As JobSessionController, suffix As String) As SettingGroup
        Return New SettingGroup("backup-set-pack" & suffix, Localization.T("backupset_pack_group")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("backup-set-destination" & suffix, Localization.T("backupset_lbl_dest")) With {
                    .IsData = True,
                    .Value = Function() If(_destination = "", Localization.T("backupset_dest_none"), _destination)
                },
                New ChoiceSetting("backup-set-level" & suffix, Localization.T("shell_bk_level")) With {
                    .Choices = Function() LevelChoices(),
                    .Read = Function() _level,
                    .Write = Sub(v) _level = If(v, "")
                },
                New BoolSetting("backup-set-seal" & suffix, Localization.T("shell_bk_sec")) With {
                    .Read = Function() _seal,
                    .Write = Sub(v) _seal = v
                },
                New BoolSetting("backup-set-keep-zip" & suffix, Localization.T("shell_bk_keep_zip")) With {
                    .Read = Function() _keepZip,
                    .Write = Sub(v) _keepZip = v
                },
                New BoolSetting("backup-set-skip-links" & suffix, Localization.T("shell_bk_skip_links")) With {
                    .Read = Function() _skipLinks,
                    .Write = Sub(v) _skipLinks = v
                },
                New InfoSetting("backup-set-packed" & suffix, Localization.T("backupset_lbl_last")) With {
                    .IsData = True,
                    .Value = Function() If(_packing AndAlso PackingHere(controller), Localization.T("backupset_packing"), PackedText())
                }
            },
            .Commands = {
                New KitCommand("pack-to-folder" & suffix, Localization.T("backupset_dest_folder"),
                               Function(ctx)
                                   Dim dlg As New OpenFolderDialog()
                                   If dlg.ShowDialog(WpfUiHelpers.OwnerWindowOf(ctx.Session.OwnerHandle)) <> True Then Return Task.CompletedTask
                                   _destination = dlg.FolderName
                                   Return ctx.Session.RefreshAsync()
                               End Function) With {
                    .Glyph = "action.choose-folder"
                },
                New KitCommand("pack-to-file" & suffix, Localization.T("backupset_dest_file"),
                               Function(ctx)
                                   ' The CLI never replaces a file, so the picker asks nothing about one.
                                   Dim dlg As New SaveFileDialog() With {
                                       .OverwritePrompt = False,
                                       .FileName = _selected,
                                       .Filter = If(_seal, "*.fd-sec|*.fd-sec", "*.zip|*.zip")
                                   }
                                   If dlg.ShowDialog(WpfUiHelpers.OwnerWindowOf(ctx.Session.OwnerHandle)) <> True Then Return Task.CompletedTask
                                   _destination = dlg.FileName
                                   Return ctx.Session.RefreshAsync()
                               End Function) With {
                    .Glyph = "action.choose-file"
                },
                New KitCommand("pack-set" & suffix, Localization.T("backupset_pack"),
                               Function(ctx) StartPack(state, controller, ctx)) With {
                    .Glyph = "action.archive",
                    .DisabledReason = Function(ctx)
                                          If _selected = "" Then Return Localization.T("backupset_empty_none")
                                          If _destination = "" Then Return Localization.T("backupset_pack_why_dest")
                                          If controller.JobRun.IsRunning Then Return Localization.Format(Localization.T("shell_busy_fmt"), controller.JobRun.ActiveJobLabel)
                                          Return ""
                                      End Function
                },
                New KitCommand("pack-stop" & suffix, Localization.T("shell_btn_stop"),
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

    Private Function LevelChoices() As ChoiceItem()
        Return {"", "0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}.Select(
            Function(token)
                Dim caption = token
                If token = "" Then caption = Localization.T("shell_bk_level_auto")
                If token = "0" OrElse token = "1" OrElse token = "6" OrElse token = "9" Then caption = Localization.T("shell_bk_level_" & token)
                Return New ChoiceItem(token, caption)
            End Function).ToArray()
    End Function

    Private Function PackedText() As String
        If _packedVerdict = "" Then Return "-"
        Dim word = Localization.T("shell_verdict_" & _packedVerdict.ToLowerInvariant().Replace(" ", "_"))
        Dim text = _packedSet & " - " & word
        Return If(_packedPaths = "", text, text & Environment.NewLine & _packedPaths)
    End Function

    ' The run options of the page's choices; keep-zip means nothing without the seal.
    Friend Function PackOptions(destination As String, level As String, seal As Boolean, keepZip As Boolean,
                                skipLinks As Boolean, password As String) As BackupSetRunOptions
        Return New BackupSetRunOptions With {
            .Destination = destination,
            .Level = If(level = "", -1, Integer.Parse(level, CultureInfo.InvariantCulture)),
            .Seal = seal,
            .KeepZip = seal AndAlso keepZip,
            .SkipLinks = skipLinks,
            .Password = If(seal, password, "")
        }
    End Function

    ' Returns at once: a command that lasted as long as the run would hold the page, Stop included.
    Private Function StartPack(state As PageState, controller As JobSessionController, ctx As CommandContext) As Task
        If _selected = "" OrElse _destination = "" OrElse controller.JobRun.IsRunning Then Return Task.CompletedTask
        Dim password As String = ""
        If _seal AndAlso Not AskPassword(ctx, password) Then Return Task.CompletedTask
        Dim name = _selected
        Dim line = BackupSetArgs.Run(name, PackOptions(_destination, _level, _seal, _keepZip, _skipLinks, password))
        Dim ignored = PackAsync(state, controller, ctx.Session, name, line)
        Return Task.CompletedTask
    End Function

    Private Async Function PackAsync(state As PageState, controller As JobSessionController, session As IPageSession,
                                     name As String, line As BackupSetLine) As Task
        _packedVerdict = ""
        _packedPaths = ""
        Try
            _packing = True
            Dim res = Await controller.JobRun.StartRunAsync(
                PageId, Localization.T(PageId), "backup", False, False, False, False, _destination,
                line.Args, line.EnvVars)
            _packing = False
            If res Is Nothing Then Return
            _packedSet = name
            _packedVerdict = res.Verdict
            _packedPaths = String.Join(Environment.NewLine, BackupResults.OutputPathsFor("backup", res.Output))
            Dim answer = BackupSetAnswer.FromRun(res)
            state.Problem = ""
            If res.ExitCode <> 0 AndAlso res.Verdict <> "Stopped" Then
                Dim why = If(answer Is Nothing OrElse answer.Message = "",
                             "exit " & res.ExitCode.ToString(CultureInfo.InvariantCulture), answer.Message)
                state.Problem = Localization.Format(Localization.T("backupset_failed_fmt"), why)
                session.Notify(state.Problem, Tone.Danger)
            End If
            Await session.RefreshAsync()
        Catch ex As Exception
            ShellLog.Write("pack a backup set", ex)
        Finally
            _packing = False
        End Try
    End Function

    ' Typed twice; empty is allowed and seals as obfuscation only, as on the Backup page.
    Private Function AskPassword(ctx As CommandContext, ByRef password As String) As Boolean
        Dim typed As String = Nothing
        Dim dlg As New SecretDialog("backup-set-password", Localization.T("backupset_pack"),
                                    Localization.T("shell_cred_empty"),
                                    Function(secret, ct)
                                        typed = If(secret, "")
                                        Return Task.FromResult(Of String)(Nothing)
                                    End Function) With {
            .Width = DialogWidth.Medium,
            .FieldCaption = Localization.T("shell_lbl_password"),
            .Confirm = True,
            .MinLength = 0,
            .AcceptCaption = Localization.T("backupset_pack"),
            .EmptyNotice = Localization.T("shell_cred_empty")
        }
        Dim outcome = KitDialogs.Show(ctx.Session.OwnerHandle, dlg)
        If outcome Is Nothing OrElse Not outcome.IsAffirmative OrElse typed Is Nothing Then Return False
        password = typed
        Return True
    End Function

    ' ---- rows ----

    Friend Function ContentRows(model As BackupSetModel) As IReadOnlyList(Of BackupSetRow)
        Dim rows As New List(Of BackupSetRow)()
        If model Is Nothing Then Return rows
        For Each item In model.Items
            rows.Add(New BackupSetRow With {
                .Kind = If(item.Kind = "file", BackupSetRowKind.ItemFile, BackupSetRowKind.ItemFolder),
                .Value = item.Path
            })
        Next
        For Each rule In model.Excludes
            Dim kind = If(rule.Kind = "path", BackupSetRowKind.LeavePlace,
                          If(rule.Kind = "dir", BackupSetRowKind.LeaveFolders, BackupSetRowKind.LeaveFiles))
            rows.Add(New BackupSetRow With {.Kind = kind, .Value = rule.Pattern})
        Next
        For Each kept In model.SecretIncludes
            rows.Add(New BackupSetRow With {.Kind = BackupSetRowKind.KeptSecret, .Value = kept})
        Next
        Return rows
    End Function

    Friend Function PlanRows(plan As BackupSetPlanModel) As IReadOnlyList(Of BackupSetRow)
        Dim rows As New List(Of BackupSetRow)()
        If plan Is Nothing Then Return rows
        For Each item In plan.Items
            rows.Add(New BackupSetRow With {.Kind = BackupSetRowKind.PlanItem, .Value = item.Path, .Files = item.Files, .Bytes = item.Bytes})
        Next
        rows.Add(New BackupSetRow With {.Kind = BackupSetRowKind.PlanTotal, .Files = plan.Files, .Bytes = plan.Bytes})
        rows.Add(New BackupSetRow With {.Kind = BackupSetRowKind.PlanLeftOut, .Files = plan.Excluded})
        For Each secret In plan.SecretExcluded
            rows.Add(New BackupSetRow With {.Kind = BackupSetRowKind.PlanSecret, .Value = secret.Path})
        Next
        Return rows
    End Function

    Private Function KindText(kind As BackupSetRowKind) As String
        Select Case kind
            Case BackupSetRowKind.ItemFolder : Return Localization.T("backupset_kind_folder")
            Case BackupSetRowKind.ItemFile : Return Localization.T("backupset_kind_file")
            Case BackupSetRowKind.LeavePlace : Return Localization.T("backupset_kind_leave_place")
            Case BackupSetRowKind.LeaveFolders : Return Localization.T("backupset_kind_leave_dirs")
            Case BackupSetRowKind.LeaveFiles : Return Localization.T("backupset_kind_leave_files")
            Case BackupSetRowKind.KeptSecret : Return Localization.T("backupset_kind_kept")
            Case BackupSetRowKind.PlanItem : Return Localization.T("backupset_kind_goes_in")
            Case BackupSetRowKind.PlanTotal : Return Localization.T("backupset_kind_total")
            Case BackupSetRowKind.PlanLeftOut : Return Localization.T("backupset_kind_left_out")
            Case Else : Return Localization.T("backupset_kind_secret")
        End Select
    End Function

    ' ---- reads ----

    Private Async Function LoadSetsAsync(state As PageState, ct As CancellationToken) As Task
        Dim answer = Await RunAsync(state, BackupSetArgs.List(), ct, keepReport:=False).ConfigureAwait(False)
        If answer Is Nothing Then
            state.Sets = New List(Of BackupSetModel)()
            Return
        End If
        state.Sets = answer.Sets
        If Not answer.Sets.Any(Function(s) String.Equals(s.Name, _selected, StringComparison.Ordinal)) Then
            _selected = If(answer.Sets.Count > 0, answer.Sets(0).Name, "")
        End If
    End Function

    ' The selected set as the CLI shows it; Nothing when there is none or it could not be read.
    Private Async Function LoadSetAsync(state As PageState, ct As CancellationToken) As Task(Of BackupSetModel)
        If state.Sets Is Nothing Then Await LoadSetsAsync(state, ct).ConfigureAwait(False)
        If _selected = "" Then Return Nothing
        Dim answer = Await RunAsync(state, BackupSetArgs.Show(_selected), ct, keepReport:=False).ConfigureAwait(False)
        Return answer?.SetData
    End Function

    Private Async Function LoadContentsAsync(state As PageState, ct As CancellationToken) As Task(Of IReadOnlyList(Of BackupSetRow))
        Return ContentRows(Await LoadSetAsync(state, ct).ConfigureAwait(False))
    End Function

    Private Async Function LoadPlanAsync(state As PageState, ct As CancellationToken) As Task(Of IReadOnlyList(Of BackupSetRow))
        ' A set with no items has nothing to plan; the CLI refuses it.
        Dim model = Await LoadSetAsync(state, ct).ConfigureAwait(False)
        If model Is Nothing OrElse model.Items.Count = 0 Then Return PlanRows(Nothing)
        Dim answer = Await RunAsync(state, BackupSetArgs.Plan(model.Name), ct, keepReport:=False).ConfigureAwait(False)
        Return PlanRows(answer?.Plan)
    End Function

    ' Nothing when the run failed; the page then says why.
    Private Async Function RunAsync(state As PageState, line As BackupSetLine, ct As CancellationToken,
                                    keepReport As Boolean) As Task(Of BackupSetAnswer)
        Using runner As New CliRunner() With {.KeepReport = keepReport}
            Using ct.Register(Sub() runner.RequestStop())
                Dim run = Await runner.ExecuteAsync(line.Args, line.EnvVars).ConfigureAwait(False)
                Dim answer = BackupSetAnswer.FromRun(run)
                If run.ExitCode = 0 AndAlso answer IsNot Nothing Then
                    state.Problem = ""
                    Return answer
                End If
                If Not ct.IsCancellationRequested Then
                    Dim why = If(answer Is Nothing OrElse answer.Message = "", "exit " & run.ExitCode.ToString(CultureInfo.InvariantCulture), answer.Message)
                    state.Problem = Localization.Format(Localization.T("backupset_failed_fmt"), why)
                End If
                Return Nothing
            End Using
        End Using
    End Function

    ' ---- changes ----

    Private Async Function NewSetAsync(state As PageState, ctx As CommandContext) As Task
        Dim name = AskText(ctx, "backupset_new", "shell_setup_name")
        If name = "" Then Return
        Dim answer = Await RunAsync(state, BackupSetArgs.Create(name), CancellationToken.None, keepReport:=True)
        If answer IsNot Nothing Then
            _selected = name
        Else
            ctx.Session.Notify(state.Problem, Tone.Danger)
        End If
        Await ctx.Session.RefreshAsync()
    End Function

    ' Runs one change of the selected set; a line of Nothing means the person picked nothing.
    Private Async Function EditAsync(state As PageState, ctx As CommandContext,
                                     build As Func(Of String, BackupSetLine)) As Task
        If _selected = "" Then Return
        Dim line = build(_selected)
        If line Is Nothing Then Return
        If Await RunAsync(state, line, CancellationToken.None, keepReport:=True) Is Nothing Then
            ctx.Session.Notify(state.Problem, Tone.Danger)
        End If
        Await ctx.Session.RefreshAsync()
    End Function

    Private Async Function RemoveRowsAsync(state As PageState, ctx As CommandContext) As Task
        Dim name = _selected
        Dim rows = ctx.SelectedRows.OfType(Of BackupSetRow)().ToList()
        If name = "" OrElse rows.Count = 0 Then Return
        Dim values = Function(kinds As BackupSetRowKind()) rows.Where(Function(r) kinds.Contains(r.Kind)).Select(Function(r) r.Value).ToArray()

        Dim lines As New List(Of BackupSetLine)()
        Dim items = values({BackupSetRowKind.ItemFolder, BackupSetRowKind.ItemFile})
        If items.Length > 0 Then lines.Add(BackupSetArgs.Remove(name, items))
        Dim places = values({BackupSetRowKind.LeavePlace})
        Dim dirs = values({BackupSetRowKind.LeaveFolders})
        Dim globs = values({BackupSetRowKind.LeaveFiles})
        If places.Length + dirs.Length + globs.Length > 0 Then
            lines.Add(BackupSetArgs.Exclude(name, places, dirs, globs, takeBack:=True))
        End If
        Dim kept = values({BackupSetRowKind.KeptSecret})
        If kept.Length > 0 Then lines.Add(BackupSetArgs.IncludeSecret(name, kept, takeBack:=True))

        For Each line In lines
            If Await RunAsync(state, line, CancellationToken.None, keepReport:=True) Is Nothing Then
                ctx.Session.Notify(state.Problem, Tone.Danger)
                Exit For
            End If
        Next
        Await ctx.Session.RefreshAsync()
    End Function

    Private Function AddLine(name As String, paths As String()) As BackupSetLine
        Return If(paths.Length = 0, Nothing, BackupSetArgs.Add(name, paths))
    End Function

    Private Function LeavePlaceLine(name As String, paths As String()) As BackupSetLine
        Return If(paths.Length = 0, Nothing, BackupSetArgs.Exclude(name, paths:=paths))
    End Function

    ' ---- questions ----

    Private Function PickFolders(ctx As CommandContext) As String()
        Dim dlg As New OpenFolderDialog() With {.Multiselect = True}
        If dlg.ShowDialog(WpfUiHelpers.OwnerWindowOf(ctx.Session.OwnerHandle)) <> True Then Return Array.Empty(Of String)()
        Return dlg.FolderNames
    End Function

    Private Function PickFiles(ctx As CommandContext) As String()
        Dim dlg As New OpenFileDialog() With {.Multiselect = True}
        If dlg.ShowDialog(WpfUiHelpers.OwnerWindowOf(ctx.Session.OwnerHandle)) <> True Then Return Array.Empty(Of String)()
        Return dlg.FileNames
    End Function

    ' "" when the person cancels.
    Private Function AskText(ctx As CommandContext, titleKey As String, labelKey As String) As String
        Dim title = Localization.T(titleKey)
        Dim draft As New DraftValues()
        draft.SetValue("text", "")
        Dim check As Func(Of DraftValues, DraftResult) =
            Function(vals)
                If If(vals.[Get](Of String)("text"), "").Trim() = "" Then
                    Return DraftResult.Refused(Localization.T("backupset_need_text"), "text")
                End If
                Return DraftResult.Applied
            End Function
        Dim dlg As New EditorDialog("backup-set-text", title,
                                    {New SettingGroup("backup-set-text-group", "") With {
                                        .Collapsible = False,
                                        .InitiallyOpen = True,
                                        .Flow = GroupFlow.OneColumn,
                                        .Rows = {New TextSetting("text", Localization.T(labelKey)) With {
                                                     .Read = Function() "",
                                                     .Write = Sub(v)
                                                              End Sub}}
                                    }},
                                    Function(vals, ct) Task.FromResult(check(vals))) With {
            .Width = DialogWidth.Medium,
            .Draft = draft,
            .SaveCaption = title,
            .InitialFocus = "text",
            .Validate = check
        }
        Dim outcome = KitDialogs.Show(ctx.Session.OwnerHandle, dlg)
        If outcome Is Nothing OrElse Not outcome.IsAffirmative Then Return ""
        Return If(outcome.Values?.[Get](Of String)("text"), "").Trim()
    End Function

End Module
