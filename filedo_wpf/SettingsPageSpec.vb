Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' Settings page descriptor over ShellSettings, StartupRegistration, AutoPlayControl, and ExplorerContextMenu.
Public Module SettingsPageSpec

    Public Function Build(host As FileDoKitHost) As SettingsPage
        Dim startupDraft As New DraftValues()
        Dim ctxDraft As New DraftValues()

        Dim startupSet As New DraftSet(
            "startup",
            Localization.T("settings_startup_apply"),
            Function(vals)
                Dim choice = vals.[Get](Of String)("startup")
                If String.IsNullOrEmpty(choice) Then choice = ShellSettings.Autostart()
                Dim err As String = Nothing
                If StartupRegistration.SetChoice(choice, err) Then
                    Return Task.FromResult(DraftResult.Applied)
                End If
                Return Task.FromResult(DraftResult.Refused(If(err, Localization.T("shell_cause_unexpected")), "startup"))
            End Function) With {
            .Values = startupDraft
        }

        Dim ctxSet As New DraftSet(
            "context-menu",
            Localization.T("settings_ctx_apply"),
            Function(vals)
                Dim enabled = vals.[Get](Of Boolean)("ctx-enable")
                Dim selected As New List(Of String)()
                For Each op In ExplorerContextMenu.AllOps
                    If vals.[Get](Of Boolean)("ctx-op:" & op.Id) Then
                        selected.Add(op.Id)
                    End If
                Next
                Dim msg As String = Nothing
                If ExplorerContextMenu.Apply(enabled, selected, msg) Then
                    Return Task.FromResult(DraftResult.Applied)
                End If
                Return Task.FromResult(DraftResult.Refused(If(msg, Localization.T("shell_cause_unexpected")), "ctx-enable"))
            End Function) With {
            .Values = ctxDraft
        }

        Dim appearanceGroup As New SettingGroup("appearance", Localization.T("settings_appearance")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("theme", Localization.T("shell_settings_theme")) With {
                    .Description = Localization.T("settings_theme_hint"),
                    .Key = "ShellTheme",
                    .Choices = Function() New ChoiceItem() {
                        New ChoiceItem("auto", Localization.T("shell_theme_auto")),
                        New ChoiceItem("light", Localization.T("shell_theme_light")),
                        New ChoiceItem("dark", Localization.T("shell_theme_dark"))
                    },
                    .Read = Function() ShellSettings.ThemeChoice(),
                    .Write = Sub(v)
                                 ShellSettings.SetThemeChoice(v)
                                 host.NotifyThemeChanged()
                             End Sub,
                    .DefaultValue = Function() "auto"
                },
                New ChoiceSetting("language", Localization.T("shell_settings_lang")) With {
                    .Description = Localization.T("shell_settings_lang_hint"),
                    .Key = "GuiLang",
                    .Choices = Function()
                                   Dim items As New List(Of ChoiceItem)(Localization.Languages.Length)
                                   For i = 0 To Localization.Languages.Length - 1
                                       items.Add(New ChoiceItem(Localization.Languages(i), Localization.LanguageNames(i)))
                                   Next
                                   Return items.ToArray()
                               End Function,
                    .Read = Function() ShellSettings.Language(),
                    .Write = Sub(v)
                                 Dim prevLang = ShellSettings.Language()
                                 ShellSettings.SetLanguage(v)
                                 If Not String.Equals(prevLang, ShellSettings.Language(), StringComparison.Ordinal) Then
                                     ExplorerContextMenu.ResyncForLanguageChange()
                                 End If
                                 host.NotifyLanguageChanged()
                             End Sub,
                    .DefaultValue = Function() "en"
                }
            }
        }

        Dim historyGroup As New SettingGroup("history", Localization.T("shell_settings_history_title")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("history", Localization.T("shell_settings_history")) With {
                    .Description = Localization.T("shell_settings_history_hint"),
                    .Key = "ShellHistory",
                    .Read = Function() ShellSettings.HistoryEnabled(),
                    .Write = Sub(v) ShellSettings.SetHistoryEnabled(v),
                    .DefaultValue = Function() True
                }
            }
        }

        ' FILEDO-0605: one switch per run-strip element; every Write raises
        ' ValuesChanged, so the visible strip follows on touch.
        Dim progressGroup As New SettingGroup("progress", Localization.T("settings_group_progress")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("progress-remaining", Localization.T("settings_progress_remaining")) With {
                    .Description = Localization.T("settings_progress_remaining_hint"),
                    .Key = "ShellProgressRemaining",
                    .Read = Function() ShellSettings.ProgressShowRemaining(),
                    .Write = Sub(v) ShellSettings.SetProgressShowRemaining(v),
                    .DefaultValue = Function() True
                },
                New BoolSetting("progress-speed", Localization.T("settings_progress_speed")) With {
                    .Description = Localization.T("settings_progress_speed_hint"),
                    .Key = "ShellProgressSpeed",
                    .Read = Function() ShellSettings.ProgressShowSpeed(),
                    .Write = Sub(v) ShellSettings.SetProgressShowSpeed(v),
                    .DefaultValue = Function() True
                },
                New BoolSetting("progress-totals", Localization.T("settings_progress_totals")) With {
                    .Description = Localization.T("settings_progress_totals_hint"),
                    .Key = "ShellProgressTotals",
                    .Read = Function() ShellSettings.ProgressShowTotals(),
                    .Write = Sub(v) ShellSettings.SetProgressShowTotals(v),
                    .DefaultValue = Function() True
                },
                New BoolSetting("progress-target", Localization.T("settings_progress_target")) With {
                    .Description = Localization.T("settings_progress_target_hint"),
                    .Key = "ShellProgressTarget",
                    .Read = Function() ShellSettings.ProgressShowTarget(),
                    .Write = Sub(v) ShellSettings.SetProgressShowTarget(v),
                    .DefaultValue = Function() True
                }
            }
        }

        Dim startupRows As New List(Of SettingBase) From {
            New ChoiceSetting("startup", Localization.T("settings_startup")) With {
                .Description = Localization.T("settings_startup_hint"),
                .Key = "ShellAutostart",
                .Part = "unpackaged",
                .Apply = ApplyMode.Draft,
                .DraftSet = "startup",
                .Choices = Function() New ChoiceItem() {
                    New ChoiceItem("off", Localization.T("settings_startup_off")),
                    New ChoiceItem("shell", Localization.T("settings_startup_shell")),
                    New ChoiceItem("manager", Localization.T("settings_startup_manager")),
                    New ChoiceItem("tray", Localization.T("settings_startup_tray"))
                },
                .Read = Function() ShellSettings.Autostart(),
                .Write = Sub(v)
                             Dim err As String = Nothing
                             StartupRegistration.SetChoice(v, err)
                         End Sub,
                .DefaultValue = Function() "off"
            },
            New ActionSetting("startup-system", Localization.T("settings_startup")) With {
                .Description = Localization.T("settings_startup_packaged"),
                .Part = "packaged",
                .Commands = {
                    New KitCommand("open-startup-settings", Localization.T("settings_open_windows"),
                                   Function(ctx)
                                       AutoPlayControl.OpenUri("ms-settings:startupapps")
                                       Return Task.CompletedTask
                                   End Function) With {.Glyph = "nav.open-external"}
                }
            },
            New BoolSetting("minimize", Localization.T("settings_minimize_tray")) With {
                .Description = Localization.T("settings_minimize_hint"),
                .Key = "ShellMinimizeToTray",
                .Read = Function() ShellSettings.MinimizeToTray(),
                .Write = Sub(v) ShellSettings.SetMinimizeToTray(v),
                .DefaultValue = Function() False
            },
            New BoolSetting("notification", Localization.T("settings_notify")) With {
                .Description = Localization.T("settings_notify_hint"),
                .Key = "ShellFinishNotification",
                .Read = Function() ShellSettings.FinishNotification(),
                .Write = Sub(v) ShellSettings.SetFinishNotification(v),
                .DefaultValue = Function() True
            }
        }

        Dim startupGroup As New SettingGroup("startup", Localization.T("settings_group_startup")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = startupRows.ToArray()
        }

        Dim windowsGroup As New SettingGroup("windows", Localization.T("settings_windows")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ActionSetting("autoplay", Localization.T("settings_autoplay")) With {
                    .Description = Localization.T("settings_autoplay_hint"),
                    .Part = "unpackaged",
                    .Commands = {
                        New KitCommand("disable-autoplay", Localization.T("settings_btn_disable"),
                                       Function(ctx)
                                           Dim err As String = Nothing
                                           If AutoPlayControl.Disable(err) Then
                                               ctx.Session.Notify(Localization.T("settings_autoplay_done"), Tone.Ok)
                                           Else
                                               ctx.Session.Notify(If(err, Localization.T("shell_cause_unexpected")), Tone.Danger)
                                           End If
                                           Return Task.CompletedTask
                                       End Function) With {.Glyph = "action.autoplay-disable"},
                        New KitCommand("open-autoplay", Localization.T("settings_open_windows"),
                                       Function(ctx)
                                           AutoPlayControl.OpenSettings()
                                           Return Task.CompletedTask
                                       End Function) With {.Glyph = "nav.open-external"}
                    }
                },
                New ActionSetting("autoplay-system", Localization.T("settings_autoplay")) With {
                    .Description = Localization.T("settings_autoplay_hint"),
                    .Part = "packaged",
                    .Commands = {
                        New KitCommand("open-autoplay-packaged", Localization.T("settings_open_windows"),
                                       Function(ctx)
                                           AutoPlayControl.OpenSettings()
                                           Return Task.CompletedTask
                                       End Function) With {.Glyph = "nav.open-external"}
                    }
                }
            }
        }

        Dim externalControlGroup As New SettingGroup("external-control", Localization.T("settings_group_external_control")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("commands", Localization.T("settings_commands_restricted")) With {
                    .Description = Localization.T("settings_commands_restricted_hint"),
                    .Key = "ShellCommandsRestricted",
                    .Read = Function() ShellSettings.AcceptsRestrictedCommands(),
                    .Write = Sub(v) ShellSettings.SetAcceptsRestrictedCommands(v),
                    .DefaultValue = Function() False
                }
            }
        }

        ' FILEDO-1428: both values live in FileDO's state folder, shared with filedo.exe.
        Dim vdRepairGroup As New SettingGroup("vdisk-repair", Localization.T("settings_group_vd_repair")) With {
            .InitiallyOpen = True,
            .Part = "unpackaged",
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("vd-repair-mount", Localization.T("settings_vd_repair_mount")) With {
                    .Description = Localization.T("settings_vd_repair_mount_hint"),
                    .Key = "VdRepairOnMount",
                    .Read = Function() VdAutoRepair.Load().RepairOnMount,
                    .Write = Sub(v) VdAutoRepair.SetRepairOnMount(v),
                    .DefaultValue = Function() True
                },
                New BoolSetting("vd-repair-sight", Localization.T("settings_vd_repair_sight")) With {
                    .Description = Localization.T("settings_vd_repair_sight_hint"),
                    .Key = "VdRepairOnSight",
                    .Read = Function() VdAutoRepair.Load().RepairOnSight,
                    .Write = Sub(v) VdAutoRepair.SetRepairOnSight(v),
                    .DefaultValue = Function() False
                }
            }
        }

        Dim windowPositionsGroup As New SettingGroup("window-positions", Localization.T("settings_window_positions")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ActionSetting("reset", Localization.T("settings_window_positions_saved")) With {
                    .Description = Localization.T("settings_reset_hint"),
                    .Commands = {
                        New KitCommand("reset-placements", Localization.T("settings_btn_reset"),
                                       Function(ctx)
                                           ShellSettings.ResetPlacements()
                                           ctx.Session.Notify(Localization.T("settings_reset"), Tone.Ok)
                                           Return Task.CompletedTask
                                       End Function) With {.Glyph = "action.reset"}
                    }
                }
            }
        }

        Dim fileCtxRows As New List(Of SettingBase) From {
            New BoolSetting("ctx-enable", Localization.T("settings_ctx_enable")) With {
                .Description = Localization.T("settings_ctx_enable_hint"),
                .Key = "ContextMenuEnabled",
                .Part = "unpackaged",
                .Apply = ApplyMode.Draft,
                .DraftSet = "context-menu",
                .Read = Function() ShellSettings.ContextMenuEnabled(),
                .Write = Sub(v) ShellSettings.SetContextMenuEnabled(v),
                .DefaultValue = Function() False
            },
            New InfoSetting("ctx-packaged", "") With {
                .Part = "packaged",
                .Value = Function() Localization.T("settings_ctx_packaged")
            }
        }

        For Each op In ExplorerContextMenu.FileOps()
            Dim opId = op.Id
            fileCtxRows.Add(New BoolSetting("ctx-op:" & opId, Localization.T(op.LabelKey)) With {
                .Description = Localization.T(op.HintKey),
                .Glyph = op.IconId,
                .Part = "unpackaged",
                .Apply = ApplyMode.Draft,
                .DraftSet = "context-menu",
                .EnabledWhen = Function() ctxDraft.[Get](Of Boolean)("ctx-enable"),
                .Read = Function() ShellSettings.ContextMenuOps().Contains(opId),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() op.DefaultSelected
            })
        Next

        Dim folderCtxRows As New List(Of SettingBase)()
        For Each op In ExplorerContextMenu.FolderOps()
            Dim opId = op.Id
            folderCtxRows.Add(New BoolSetting("ctx-op:" & opId, Localization.T(op.LabelKey)) With {
                .Description = Localization.T(op.HintKey),
                .Glyph = op.IconId,
                .Part = "unpackaged",
                .Apply = ApplyMode.Draft,
                .DraftSet = "context-menu",
                .EnabledWhen = Function() ctxDraft.[Get](Of Boolean)("ctx-enable"),
                .Read = Function() ShellSettings.ContextMenuOps().Contains(opId),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() op.DefaultSelected
            })
        Next

        Dim ctxFilesGroup As New SettingGroup("context-menu", Localization.T("settings_ctx_group")) With {
            .Description = Localization.T("settings_ctx_files_heading"),
            .InitiallyOpen = ShellSettings.ContextMenuEnabled(),
            .Flow = GroupFlow.Auto,
            .Rows = fileCtxRows.ToArray()
        }

        Dim ctxFoldersGroup As New SettingGroup("context-menu-folders", Localization.T("settings_ctx_folders_heading")) With {
            .InitiallyOpen = ShellSettings.ContextMenuEnabled(),
            .Part = "unpackaged",
            .Flow = GroupFlow.Auto,
            .Rows = folderCtxRows.ToArray()
        }

        Return New SettingsPage With {
            .DraftSets = {startupSet, ctxSet},
            .Groups = {appearanceGroup, historyGroup, progressGroup, startupGroup, windowsGroup, externalControlGroup, vdRepairGroup, windowPositionsGroup, ctxFilesGroup, ctxFoldersGroup}
        }
    End Function

End Module
