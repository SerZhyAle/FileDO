Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Media
Imports Sza.UiKit.Model

' WPF Disk Manager window on Sza.UiKit WindowSpec + ListPage + DetailsPlace.Beside + KitMenus.
' Ports filedo_win_vb/DiskManager.vb (layout, 10 columns, toolbar, More/row/empty menus, details pane).
Public Module DiskManagerWindowSpec

    Private ReadOnly DetailActions As DiskAction() = {
        DiskAction.RepairVolume, DiskAction.Mount, DiskAction.MountReadOnly, DiskAction.Unmount, DiskAction.UnmountImage, DiskAction.OpenDrive,
        DiskAction.SaveNow, DiskAction.Info, DiskAction.Verify,
        DiskAction.AutoOn, DiskAction.AutoOff,
        DiskAction.Autostart, DiskAction.AddToList, DiskAction.ChangePassword, DiskAction.ImageToFile,
        DiskAction.ShareDisk, DiskAction.OpenShared, DiskAction.CloseShared, DiskAction.UnshareDisk,
        DiskAction.ShareAutoOn, DiskAction.ShareAutoOff
    }

    Public Function CreateWindowSpec(host As FileDoKitHost,
                                     Optional controller As DiskManagerController = Nothing,
                                     Optional onJobRequested As Action(Of String, String, String) = Nothing,
                                     Optional onShellRequested As Action = Nothing) As WindowSpec
        Dim ctrl = If(controller, New DiskManagerController(host, onJobRequested, onShellRequested))
        Return New WindowSpec("filedo.disk-manager",
                              Function() Localization.T("vd_mgr_title"),
                              Function() BuildNavTree(ctrl)) With {
            .Kind = WindowKind.SinglePage,
            .Searchable = False,
            .DefaultWidth = 980,
            .DefaultHeight = 600,
            .MinWidth = 720,
            .MinHeight = 480,
            .PlacementKey = "DiskManager",
            .ContextKey = "filedo.disk-manager",
            .HelpSurface = "disk-manager",
            .StatusLine = Function() ctrl.BuildStatusLine(),
            .MayClose = Function() ctrl.ConfirmClose()
        }
    End Function

    Public Function BuildNavTree(ctrl As DiskManagerController) As NavTree
        Dim page As New PageNode("disk-manager", Localization.T("vd_mgr_title"), DiskGlyphs.DiskContainer) With {
            .IdentityInk = "program.disks",
            .HelpId = "disk-manager",
            .Content = Function() BuildPage(ctrl)
        }
        Return NavTree.Single(page)
    End Function

    Public Function BuildPage(ctrl As DiskManagerController) As ListPage
        Dim listSpec As New ListSpec(Of DiskRecord)(
            "disk-manager-list",
            Function(r) r.Key,
            Function(ct) ctrl.LoadRowsAsync()) With {
            .Filter = True,
            .MultiSelect = True,
            .DetailsPlace = DetailsPlace.Beside,
            .FilterText = Function(r) ctrl.FilterTextOf(r),
            .RowTone = Function(r) DiskStates.ToneOf(r, ctrl.RowState(r)),
            .Empty = Function() BuildEmptyState(ctrl),
            .Columns = BuildColumns(ctrl),
            .Commands = BuildCommands(ctrl),
            .EmptyAreaCommands = BuildEmptyAreaCommands(ctrl),
            .DefaultCommand = "default-action",
            .Details = Function(r) BuildDetails(ctrl, r)
        }

        Return New ListPage With {
            .List = listSpec,
            .ToolsInHeader = False
        }
    End Function

    Public Sub SplitEmptyStateMessage(message As String, ByRef heading As String, ByRef detail As String)
        Dim text = If(message, "").Trim()
        heading = text
        detail = ""
        Dim sep = text.IndexOf(". ", StringComparison.Ordinal)
        If sep > 0 AndAlso sep + 2 < text.Length Then
            heading = text.Substring(0, sep + 1).Trim()
            detail = text.Substring(sep + 2).Trim()
        End If
    End Sub

    Private Function BuildEmptyState(ctrl As DiskManagerController) As EmptyState
        Dim heading = ""
        Dim detail = ""
        SplitEmptyStateMessage(ctrl.EmptyStateMessage(), heading, detail)
        Dim state As New EmptyState(heading) With {
            .Detail = detail,
            .Glyph = DiskGlyphs.DiskContainer
        }
        If ctrl.Snapshot IsNot Nothing AndAlso ctrl.Snapshot.Disks.Count = 0 Then
            state.Command = New KitCommand("empty-new-disk", Localization.T("vd_mgr_act_new"),
                                           Function(ctx)
                                               ctrl.Perform(DiskAction.NewDisk, Array.Empty(Of DiskRecord)(), ctx.Session.OwnerHandle)
                                               Return Task.CompletedTask
                                           End Function) With {
                .Glyph = DiskGlyphs.CreateDisk,
                .Shortcut = DiskShortcuts.TextFor(DiskAction.NewDisk)
            }
        End If
        Return state
    End Function

    Private Function BuildColumns(ctrl As DiskManagerController) As ListColumn(Of DiskRecord)()
        Return {
            New ListColumn(Of DiskRecord)("name", Localization.T("vd_col_name"), Function(r) ctrl.DisplayName(r)) With {
                .MinWidth = 140,
                .Weight = 1.4,
                .Required = True,
                .Glyph = Function(r) DiskStates.GlyphOf(r, ctrl.RowState(r)),
                .Tone = Function(r) DiskStates.ToneOf(r, ctrl.RowState(r))
            },
            New ListColumn(Of DiskRecord)("drive", Localization.T("vd_col_drive"), Function(r) r.Letter) With {
                .MinWidth = 52,
                .LtrValue = True
            },
            New ListColumn(Of DiskRecord)("state", Localization.T("vd_col_state"), Function(r) ctrl.RowStateText(r)) With {
                .MinWidth = 180,
                .Weight = 1.8,
                .Tone = Function(r) DiskStates.ToneOf(r, ctrl.RowState(r))
            },
            New ListColumn(Of DiskRecord)("profile", Localization.T("vd_col_profile"), Function(r) DiskStates.ProfileText(r)) With {
                .MinWidth = 64
            },
            New ListColumn(Of DiskRecord)("protection", Localization.T("vd_mgr_col_protection"),
                                          Function(r) DiskStates.ProtectionText(r, Localization.GetDict(ShellSettings.Language()))) With {
                .MinWidth = 120
            },
            New ListColumn(Of DiskRecord)("size", Localization.T("vd_col_size"),
                                          Function(r) If(r.IsImage OrElse r.LogicalSize <= 0, "-", DiskStates.SizeText(r.LogicalSize))) With {
                .Align = ColumnAlign.End,
                .SortKey = Function(r) r.LogicalSize,
                .MinWidth = 68
            },
            New ListColumn(Of DiskRecord)("auto", Localization.T("vd_mgr_col_auto"),
                                          Function(r) If(r.AutoMount, Localization.T("vd_mgr_auto_yes"), "")) With {
                .MinWidth = 68
            },
            New ListColumn(Of DiskRecord)("path", Localization.T("vd_col_file"),
                                          Function(r) If(r.IsPartition, r.PartitionPlace, r.Path)) With {
                .MinWidth = 200,
                .Weight = 2.0,
                .DefaultVisible = False,
                .Trim = ColumnTrim.Middle,
                .LtrValue = True
            },
            New ListColumn(Of DiskRecord)("since", Localization.T("vd_mgr_col_since"),
                                          Function(r) If(r.MountedAt.HasValue, r.MountedAt.Value.LocalDateTime.ToString("g", CultureInfo.CurrentCulture), "")) With {
                .MinWidth = 130,
                .DefaultVisible = False,
                .SortKey = Function(r) If(r.MountedAt.HasValue, r.MountedAt.Value, DateTimeOffset.MinValue)
            },
            New ListColumn(Of DiskRecord)("carrier", Localization.T("vd_mgr_col_carrier"), Function(r) ctrl.CarrierText(r)) With {
                .MinWidth = 72
            }
        }
    End Function

    Private Function BuildCommands(ctrl As DiskManagerController) As KitCommand()
        Dim cmds As New List(Of KitCommand)()

        ' Hidden default double-click / Enter action (mount at rest, open mounted).
        cmds.Add(New KitCommand("default-action", Localization.T("vd_mgr_key_default"),
                                Function(ctx)
                                    Dim sel = SelectedList(ctx)
                                    If sel.Count = 1 Then
                                        Dim act = DiskStates.DefaultAction(ctrl.RowState(sel(0)))
                                        If act.HasValue Then ctrl.Perform(act.Value, sel, ctx.Session.OwnerHandle)
                                    End If
                                    Return Task.CompletedTask
                                End Function) With {
            .NeedsSelection = True,
            .SingleSelection = True,
            .Place = CType(0, CommandPlace)
        })

        ' Toolbar primary actions (CommandPlace.Bar) + row context menu where applicable.
        cmds.Add(ActionCmd(ctrl, DiskAction.NewDisk, "vd_mgr_btn_new", CommandPlace.Bar, needsSelection:=False, singleSelection:=False))
        cmds.Add(New KitCommand("add-to-list", Localization.T("vd_mgr_btn_add"),
                                Function(ctx)
                                    ctrl.AttachSession(ctx.Session)
                                    ctrl.BrowseAndAdd(ctx.Session.OwnerHandle)
                                    Return Task.CompletedTask
                                End Function) With {
            .Glyph = DiskGlyphs.For(DiskAction.AddToList),
            .Shortcut = DiskShortcuts.KeyText(System.Windows.Input.Key.O, System.Windows.Input.ModifierKeys.Control),
            .Hint = Localization.T("vd_mgr_btn_add_tip"),
            .Place = CommandPlace.Bar
        })

        cmds.Add(ActionCmd(ctrl, DiskAction.Mount, "vd_mgr_btn_mount", CommandPlace.Bar Or CommandPlace.RowMenu, startsGroup:=True))
        cmds.Add(New KitCommand("unmount-selected", Localization.T("vd_mgr_btn_unmount"),
                                Function(ctx)
                                    ctrl.AttachSession(ctx.Session)
                                    Dim sel = SelectedList(ctx)
                                    ctrl.Perform(DiskManagerController.UnmountActionFor(sel), sel, ctx.Session.OwnerHandle)
                                    Return Task.CompletedTask
                                End Function) With {
            .Glyph = DiskGlyphs.For(DiskAction.Unmount),
            .Shortcut = DiskShortcuts.TextFor(DiskAction.Unmount),
            .NeedsSelection = True,
            .Place = CommandPlace.Bar Or CommandPlace.RowMenu,
            .Visible = Function() Not DiskStates.HiddenInBuild(DiskAction.Unmount, ctrl.Context()),
            .CanRun = Function(ctx)
                          Dim sel = SelectedList(ctx)
                          Return ctrl.WhyText(DiskManagerController.UnmountActionFor(sel), sel) = ""
                      End Function,
            .DisabledReason = Function(ctx)
                                  Dim sel = SelectedList(ctx)
                                  Return ctrl.WhyText(DiskManagerController.UnmountActionFor(sel), sel)
                              End Function
        })
        cmds.Add(ActionCmd(ctrl, DiskAction.OpenDrive, "vd_mgr_btn_open", CommandPlace.Bar Or CommandPlace.RowMenu))
        cmds.Add(ActionCmd(ctrl, DiskAction.SaveNow, "vd_mgr_btn_save", CommandPlace.Bar Or CommandPlace.RowMenu))
        cmds.Add(New KitCommand("act-repairvolume", Localization.T("vd_mgr_btn_repair"),
                                Function(ctx)
                                    ctrl.AttachSession(ctx.Session)
                                    ctrl.Perform(DiskAction.RepairVolume, SelectedList(ctx), ctx.Session.OwnerHandle)
                                    Return Task.CompletedTask
                                End Function) With {
            .Glyph = DiskGlyphs.For(DiskAction.RepairVolume),
            .Place = CommandPlace.Bar Or CommandPlace.RowMenu Or CommandPlace.More,
            .Rank = CommandRank.Primary,
            .Elevated = DiskStates.Elevates(DiskAction.RepairVolume),
            .NeedsSelection = True,
            .SingleSelection = True,
            .Shortcut = DiskShortcuts.TextFor(DiskAction.RepairVolume),
            .Visible = Function() Not DiskStates.HiddenInBuild(DiskAction.RepairVolume, ctrl.Context()) AndAlso ctrl.HasRepairableDisk(),
            .CanRun = Function(ctx) ctrl.WhyText(DiskAction.RepairVolume, SelectedList(ctx)) = "",
            .DisabledReason = Function(ctx) ctrl.WhyText(DiskAction.RepairVolume, SelectedList(ctx))
        })

        ' RowMenu + More actions.
        Dim rowAndMore As DiskAction() = {
            DiskAction.MountReadOnly, DiskAction.MountAs, DiskAction.Info, DiskAction.Verify,
            DiskAction.CheckVolume, DiskAction.AutoOn, DiskAction.AutoOff,
            DiskAction.AddToList, DiskAction.Forget, DiskAction.ShowInFolder, DiskAction.CopyPath,
            DiskAction.ImageToFile, DiskAction.Export, DiskAction.Compact, DiskAction.Grow,
            DiskAction.Seal, DiskAction.Clone, DiskAction.ChangePassword,
            DiskAction.ShareDisk, DiskAction.OpenShared, DiskAction.CloseShared, DiskAction.UnshareDisk,
            DiskAction.ShareAutoOn, DiskAction.ShareAutoOff,
            DiskAction.Format, DiskAction.Destroy
        }
        For Each act In rowAndMore
            Dim startsGrp = (act = DiskAction.ImageToFile OrElse act = DiskAction.ShareDisk OrElse act = DiskAction.Format)
            Dim isSingle = Not DiskStates.AppliesToMany(act)
            cmds.Add(ActionCmd(ctrl, act, DiskStates.LabelKey(act, Nothing),
                               CommandPlace.RowMenu Or CommandPlace.More,
                               needsSelection:=True, singleSelection:=isSingle, startsGroup:=startsGrp))
        Next

        ' Global More actions.
        cmds.Add(ActionCmd(ctrl, DiskAction.MountImage, "vd_mgr_act_mount_image", CommandPlace.More, needsSelection:=False, singleSelection:=False, startsGroup:=True))
        cmds.Add(ActionCmd(ctrl, DiskAction.Adopt, "vd_mgr_act_adopt", CommandPlace.More, needsSelection:=False, singleSelection:=False))
        cmds.Add(ActionCmd(ctrl, DiskAction.Autostart, "vd_mgr_act_autostart", CommandPlace.More, needsSelection:=False, singleSelection:=False))

        ' Toolbar utility buttons (Settings, Main window; Refresh is provided by ListPage's list-refresh,
        ' and Help is provided by WindowSpec's header @help plus the More menu entries below).
        cmds.Add(New KitCommand("open-settings", Localization.T("rail_job_settings"),
                                Function(ctx)
                                    ctrl.AttachSession(ctx.Session)
                                    ctrl.ShowSettings(ctx.Session.OwnerHandle)
                                    Return Task.CompletedTask
                                End Function) With {
            .Glyph = "app.settings",
            .Hint = Localization.T("vd_mgr_btn_settings_tip"),
            .HideCaption = True,
            .Place = CommandPlace.Bar,
            .StartsGroup = True
        })
        cmds.Add(New KitCommand("open-main-window", Localization.T("vd_mgr_btn_main"),
                                Function(ctx)
                                    ctrl.AttachSession(ctx.Session)
                                    ctrl.RequestShellWindow()
                                    Return Task.CompletedTask
                                End Function) With {
            .Glyph = "nav.go-to",
            .Shortcut = DiskShortcuts.KeyText(System.Windows.Input.Key.O, System.Windows.Input.ModifierKeys.Control Or System.Windows.Input.ModifierKeys.Shift),
            .Hint = Localization.T("vd_tip_main"),
            .Place = CommandPlace.Bar
        })
        cmds.Add(New KitCommand("help-dialog-more", Localization.T("vd_help_menu_help"),
                                Function(ctx)
                                    ctrl.AttachSession(ctx.Session)
                                    DiskPageDialogs.ShowHelpDialog(ctx.Session.OwnerHandle,
                                                                   Localization.GetDict(ShellSettings.Language()),
                                                                   ctrl.Context().Packaged)
                                    Return Task.CompletedTask
                                End Function) With {
            .Glyph = DiskGlyphs.Help,
            .Place = CommandPlace.More,
            .StartsGroup = True
        })
        cmds.Add(New KitCommand("welcome-dialog-more", Localization.T("vd_help_menu_first"),
                                Function(ctx)
                                    ctrl.AttachSession(ctx.Session)
                                    ctrl.ShowWelcome(ctx.Session.OwnerHandle)
                                    Return Task.CompletedTask
                                End Function) With {
            .Glyph = DiskGlyphs.Tour,
            .Place = CommandPlace.More
        })
        cmds.Add(New KitCommand("stop-verify", Localization.T("vd_mgr_btn_stop"),
                                Function(ctx)
                                    ctrl.StopStoppable()
                                    Return Task.CompletedTask
                                End Function) With {
            .Glyph = DiskGlyphs.StopRun,
            .Place = CommandPlace.More,
            .Visible = Function() ctrl.HasStoppableRunning()
        })
        cmds.Add(New KitCommand("clear-queue", Localization.T("vd_mgr_btn_clear_queue"),
                                Function(ctx)
                                    ctrl.ClearQueue()
                                    Return Task.CompletedTask
                                End Function) With {
            .Glyph = DiskGlyphs.ClearQueue,
            .Place = CommandPlace.More,
            .Visible = Function() ctrl.HasQueued()
        })

        Return cmds.ToArray()
    End Function

    Private Function BuildEmptyAreaCommands(ctrl As DiskManagerController) As KitCommand()
        Return {
            ActionCmd(ctrl, DiskAction.NewDisk, "vd_mgr_act_new", CommandPlace.RowMenu, needsSelection:=False, singleSelection:=False),
            New KitCommand("space-add", Localization.T("vd_mgr_btn_add"),
                           Function(ctx)
                               ctrl.BrowseAndAdd(ctx.Session.OwnerHandle)
                               Return Task.CompletedTask
                           End Function) With {
                .Glyph = DiskGlyphs.For(DiskAction.AddToList),
                .Shortcut = DiskShortcuts.KeyText(System.Windows.Input.Key.O, System.Windows.Input.ModifierKeys.Control)
            },
            ActionCmd(ctrl, DiskAction.MountImage, "vd_mgr_act_mount_image", CommandPlace.RowMenu, needsSelection:=False, singleSelection:=False),
            ActionCmd(ctrl, DiskAction.Adopt, "vd_mgr_act_adopt", CommandPlace.RowMenu, needsSelection:=False, singleSelection:=False),
            New KitCommand("space-refresh", Localization.T("vd_mgr_act_refresh"),
                           Function(ctx)
                               Return ctx.Session.RefreshAsync()
                           End Function) With {
                .Glyph = DiskGlyphs.For(DiskAction.Refresh),
                .Shortcut = DiskShortcuts.TextFor(DiskAction.Refresh),
                .StartsGroup = True
            }
        }
    End Function

    Private Function VerifyToneOf(outcome As String) As Tone
        Select Case outcome
            Case "passed" : Return Tone.Ok
            Case "failed" : Return Tone.Danger
            Case "stopped" : Return Tone.Warning
            Case Else : Return Tone.Neutral
        End Select
    End Function

    Private Function BuildDetails(ctrl As DiskManagerController, r As DiskRecord) As SettingGroup()
        Dim title = ctrl.DisplayName(r)
        Dim lines = ctrl.DetailSentences(r)
        lines.AddRange(ctrl.GroupedWhySentences({r}))

        Dim groups As New List(Of SettingGroup) From {
            New SettingGroup("disk-detail", title) With {
                .Collapsible = False,
                .InitiallyOpen = True,
                .Flow = GroupFlow.OneColumn,
                .Rows = {
                    New InfoSetting("disk-summary", "") With {
                        .Value = Function() String.Join(Environment.NewLine, lines)
                    }
                }
            }
        }

        Dim guidance = ctrl.VerifyGuidanceLines(r)
        If guidance.Count > 0 Then
            Dim verifyTone = VerifyToneOf(ctrl.VerifyOutcome(r))
            groups.Add(New SettingGroup("disk-verify", Localization.T("vd_mgr_guide_title")) With {
                .Collapsible = False,
                .InitiallyOpen = True,
                .Flow = GroupFlow.OneColumn,
                .Rows = {
                    New InfoSetting("disk-verify-guidance", "") With {
                        .Value = Function() String.Join(Environment.NewLine, guidance),
                        .Tone = Function() verifyTone
                    },
                    New ActionSetting("disk-verify-help", "") With {
                        .Commands = {
                            New KitCommand("detail-verify-help", Localization.T("vd_mgr_guide_help_link"),
                                           Function(ctx)
                                               ctrl.AttachSession(ctx.Session)
                                               ctrl.OpenHelpPage()
                                               Return Task.CompletedTask
                                           End Function) With {
                                .Glyph = DiskGlyphs.Help
                            }
                        }
                    }
                }
            })
        End If

        Dim offeredCmds As New List(Of KitCommand)()
        Dim sel = New DiskRecord() {r}
        For Each act In DetailActions
            If ctrl.Offered(act, sel) AndAlso ctrl.WhyText(act, sel) = "" Then
                Dim captured = act
                offeredCmds.Add(New KitCommand("detail-" & act.ToString().ToLowerInvariant(),
                                               Localization.T(DiskStates.LabelKey(act, Nothing)),
                                               Function(ctx)
                                                   ctrl.AttachSession(ctx.Session)
                                                   ctrl.Perform(captured, sel, ctx.Session.OwnerHandle)
                                                   Return Task.CompletedTask
                                               End Function) With {
                    .Glyph = DiskGlyphs.For(act),
                    .Rank = If(act = DiskAction.RepairVolume, CommandRank.Primary, If(DiskStates.KindOf(act) = DiskActionKind.Destructive, CommandRank.Destructive, CommandRank.Normal)),
                    .Shortcut = DiskShortcuts.TextFor(act)
                })
            End If
        Next
        If offeredCmds.Count > 0 Then
            groups.Add(New SettingGroup("disk-actions-group", Localization.T("vd_mgr_detail_show")) With {
                .Collapsible = False,
                .InitiallyOpen = True,
                .Flow = GroupFlow.OneColumn,
                .Rows = {
                    New ActionSetting("disk-actions", "") With {
                        .Commands = offeredCmds.ToArray()
                    }
                }
            })
        End If

        Dim infoRows = ctrl.InfoRows(r)
        If infoRows.Count > 0 Then
            Dim settingRows As New List(Of SettingBase)()
            For Each row In infoRows
                Dim capturedVal = row.Value
                settingRows.Add(New InfoSetting(row.Id, row.Label) With {
                    .Value = Function() capturedVal,
                    .Monospace = row.Monospace
                })
            Next
            groups.Add(New SettingGroup("disk-info", Localization.T("vd_mgr_detail_info_title")) With {
                .Collapsible = True,
                .InitiallyOpen = True,
                .Flow = GroupFlow.OneColumn,
                .Rows = settingRows.ToArray()
            })
        End If

        Return groups.ToArray()
    End Function

    Public Sub SyncEmptyFilterVisibility(root As DependencyObject, hasDisks As Boolean)
        If root Is Nothing Then Return
        Dim filterEl = FindByAutomationId(root, "list-filter")
        If filterEl Is Nothing Then Return
        Dim target = FindToolRowHost(filterEl)
        If target Is Nothing Then target = filterEl
        target.Visibility = If(hasDisks, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Private Function FindByAutomationId(root As DependencyObject, automationId As String) As FrameworkElement
        If root Is Nothing Then Return Nothing
        Dim fe = TryCast(root, FrameworkElement)
        If fe IsNot Nothing AndAlso String.Equals(AutomationProperties.GetAutomationId(fe), automationId, StringComparison.Ordinal) Then
            Return fe
        End If
        Dim count = VisualTreeHelper.GetChildrenCount(root)
        For i = 0 To count - 1
            Dim found = FindByAutomationId(VisualTreeHelper.GetChild(root, i), automationId)
            If found IsNot Nothing Then Return found
        Next
        Return Nothing
    End Function

    Private Function FindToolRowHost(el As DependencyObject) As FrameworkElement
        Dim cur = VisualTreeHelper.GetParent(el)
        Dim fallback As FrameworkElement = Nothing
        While cur IsNot Nothing
            Dim fe = TryCast(cur, FrameworkElement)
            If fe IsNot Nothing Then
                If fallback Is Nothing Then fallback = fe
                If String.Equals(fe.GetType().Name, "ListToolRow", StringComparison.Ordinal) Then Return fe
            End If
            cur = VisualTreeHelper.GetParent(cur)
        End While
        Return fallback
    End Function

    Private Function ActionCmd(ctrl As DiskManagerController, act As DiskAction, labelKey As String, place As CommandPlace,
                               Optional needsSelection As Boolean = True, Optional singleSelection As Boolean = True,
                               Optional startsGroup As Boolean = False) As KitCommand
        Dim captured = act
        Dim isDestructive = (DiskStates.KindOf(act) = DiskActionKind.Destructive)
        Return New KitCommand("act-" & act.ToString().ToLowerInvariant(),
                              Localization.T(labelKey),
                              Function(ctx)
                                  ctrl.AttachSession(ctx.Session)
                                  ctrl.Perform(captured, SelectedList(ctx), ctx.Session.OwnerHandle)
                                  Return Task.CompletedTask
                              End Function) With {
            .Glyph = DiskGlyphs.For(act),
            .Place = place,
            .Rank = If(isDestructive, CommandRank.Destructive, CommandRank.Normal),
            .Elevated = DiskStates.Elevates(act),
            .NeedsSelection = needsSelection,
            .SingleSelection = singleSelection,
            .StartsGroup = startsGroup,
            .Shortcut = DiskShortcuts.TextFor(act),
            .Visible = Function() Not DiskStates.HiddenInBuild(captured, ctrl.Context()),
            .CanRun = Function(ctx) ctrl.WhyText(captured, SelectedList(ctx)) = "",
            .DisabledReason = Function(ctx) ctrl.WhyText(captured, SelectedList(ctx))
        }
    End Function

    Private Function SelectedList(ctx As CommandContext) As IList(Of DiskRecord)
        Dim out As New List(Of DiskRecord)()
        If ctx IsNot Nothing AndAlso ctx.SelectedRows IsNot Nothing Then
            For Each item In ctx.SelectedRows
                Dim r = TryCast(item, DiskRecord)
                If r IsNot Nothing Then out.Add(r)
            Next
        End If
        Return out
    End Function

End Module
