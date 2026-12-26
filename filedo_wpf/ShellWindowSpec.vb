Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' Full 46-entry FileDO navigation tree hosted on Sza.UiKit NavTree + Shell WindowSpec.
Public Module ShellWindowSpec

    Public Function CreateWindowSpec(host As FileDoKitHost,
                                     Optional controller As JobSessionController = Nothing) As WindowSpec
        Dim ctrl = If(controller, New JobSessionController())
        Return New WindowSpec("filedo.shell",
                              Function() "FileDO",
                              Function() BuildNavTree(host, ctrl)) With {
            .Kind = WindowKind.Shell,
            .Searchable = True,
            .DefaultWidth = 1200,
            .DefaultHeight = 720,
            .MinWidth = 720,
            .MinHeight = 460,
            .PlacementKey = "Shell",
            .ContextKey = "filedo.shell",
            .HelpSurface = "shell",
            .FirstPage = "rail_job_capacity",
            .StatusLine = Function()
                              Dim w = KitApp.OpenWindows.FirstOrDefault(Function(x) String.Equals(x.Spec.Id, "filedo.shell", StringComparison.Ordinal))
                              If w IsNot Nothing Then ctrl.ActiveShellWindow = w
                              Return ctrl.StatusLineNow()
                          End Function,
            .MayClose = Function()
                            Dim w = KitApp.OpenWindows.FirstOrDefault(Function(x) String.Equals(x.Spec.Id, "filedo.shell", StringComparison.Ordinal))
                            If w IsNot Nothing Then ctrl.ActiveShellWindow = w
                            Dim h = If(w?.Session IsNot Nothing, w.Session.OwnerHandle, IntPtr.Zero)
                            Return ctrl.MayClose(h)
                        End Function
        }
    End Function

    Public Function CreateCatalog(host As FileDoKitHost) As KitCatalog
        Dim controller As New JobSessionController()
        Dim dmController As New DiskManagerController(host)
        Return CreateCatalog(host, controller, dmController)
    End Function

    Public Function CreateCatalog(host As FileDoKitHost,
                                  controller As JobSessionController,
                                  dmController As DiskManagerController) As KitCatalog
        Dim shellSpec = CreateWindowSpec(host, controller)
        Dim wiredDmController As New DiskManagerController(
            host,
            onJobRequested:=Sub(jobKey, target, preset)
                                controller.RequestDiskJob(jobKey, target, preset)
                                OpenShellPage(shellSpec, jobKey, Nothing)
                            End Sub,
            onShellRequested:=Sub()
                                  OpenShellPage(shellSpec, Nothing, Nothing)
                              End Sub)
        If dmController IsNot Nothing Then
            wiredDmController = dmController
            wiredDmController.SetCallbacks(
                Sub(jobKey, target, preset)
                    controller.RequestDiskJob(jobKey, target, preset)
                    OpenShellPage(shellSpec, jobKey, Nothing)
                End Sub,
                Sub()
                    OpenShellPage(shellSpec, Nothing, Nothing)
                End Sub)
        End If
        Dim dmSpec = DiskManagerWindowSpec.CreateWindowSpec(host, wiredDmController)
        Dim dmSettingsSpec = DiskSettingsWindowSpec.CreateWindowSpec(host)
        Return New KitCatalog("FileDO", {shellSpec, dmSpec, dmSettingsSpec}, Array.Empty(Of DialogScene)())
    End Function

    Private Sub OpenShellPage(shellSpec As WindowSpec, pageId As String, rowId As String)
        If AppHost.Current IsNot Nothing Then
            AppHost.Current.ShowShell(pageId)
            Return
        End If
        Dim existing = KitApp.OpenWindows.FirstOrDefault(Function(w) String.Equals(w.Spec.Id, shellSpec.Id, StringComparison.Ordinal))
        If existing IsNot Nothing Then
            If Not String.IsNullOrEmpty(pageId) Then existing.Navigate(pageId, rowId)
            existing.Activate()
            Return
        End If
        KitApp.OpenWindow(shellSpec, IntPtr.Zero, pageId, rowId)
    End Sub

    Private Sub OpenDiskManager(host As FileDoKitHost, ownerHandle As IntPtr)
        If AppHost.Current IsNot Nothing Then
            AppHost.Current.OpenDiskManagerFrom(ownerHandle)
            Return
        End If
        Dim existing = KitApp.OpenWindows.FirstOrDefault(Function(w) String.Equals(w.Spec.Id, "filedo.disk-manager", StringComparison.Ordinal))
        If existing IsNot Nothing Then
            existing.Activate()
            Return
        End If
        Dim cat = KitApp.Catalog
        Dim spec = If(cat?.Find("filedo.disk-manager"), DiskManagerWindowSpec.CreateWindowSpec(host))
        KitApp.OpenWindow(spec, ownerHandle, Nothing)
    End Sub

    Public Function BuildNavTree(host As FileDoKitHost,
                                 Optional controller As JobSessionController = Nothing) As NavTree
        Dim ctrl = If(controller, New JobSessionController())
        Dim checkSection As New NavSection("rail_group_check", Localization.T("rail_group_check")) With {
            .InitiallyOpen = True,
            .Entries = {
                JobPageNode(host, ctrl, "rail_job_capacity", "feature.capacity-test", "program.check"),
                JobPageNode(host, ctrl, "rail_job_speed", "feature.speed-test", "program.check"),
                JobPageNode(host, ctrl, "rail_job_checkup", "system.storage", "program.check"),
                JobPageNode(host, ctrl, "rail_job_info", "app.info", "program.check"),
                JobPageNode(host, ctrl, "rail_job_inspect", "action.search", "program.check"),
                JobPageNode(host, ctrl, "rail_job_damaged", "action.verify", "program.check"),
                JobPageNode(host, ctrl, "rail_job_probe", "feature.raw-probe", "program.check"),
                JobPageNode(host, ctrl, "rail_job_recover", "action.recover-drive", "program.check")
            }
        }

        Dim tidySection As New NavSection("rail_group_tidy", Localization.T("rail_group_tidy")) With {
            .InitiallyOpen = True,
            .Entries = {
                JobPageNode(host, ctrl, "rail_job_duplicates", "action.find-duplicates", "program.tidy"),
                JobPageNode(host, ctrl, "rail_job_compare", "action.compare", "program.tidy"),
                JobPageNode(host, ctrl, "rail_job_clean", "action.delete", "program.tidy")
            }
        }

        Dim eraseSection As New NavSection("rail_group_erase", Localization.T("rail_group_erase")) With {
            .InitiallyOpen = True,
            .Entries = {
                JobPageNode(host, ctrl, "rail_job_fill", "action.fill-space", "program.erase"),
                JobPageNode(host, ctrl, "rail_job_wipe", "action.wipe", "program.erase")
            }
        }

        Dim protectSection As New NavSection("rail_group_protect", Localization.T("rail_group_protect")) With {
            .InitiallyOpen = True,
            .Entries = {
                JobPageNode(host, ctrl, "rail_job_secure", "action.secure", "program.protect"),
                JobPageNode(host, ctrl, "rail_job_unsecure", "action.unsecure", "program.protect"),
                JobPageNode(host, ctrl, "rail_job_reveal", "nav.open-external", "program.protect"),
                JobPageNode(host, ctrl, "rail_job_backup", "action.archive", "program.protect"),
                JobPageNode(host, ctrl, "rail_job_restore", "action.unarchive", "program.protect"),
                JobPageNode(host, ctrl, "rail_job_backup_verify", "action.verify", "program.protect"),
                New PageNode("rail_job_backup_sets", Localization.T("rail_job_backup_sets"), "action.archive") With {
                    .IdentityInk = "program.protect",
                    .HelpId = Help.ShellSurfaceId("rail_job_backup_sets"),
                    .Purpose = PurposeText("rail_job_backup_sets"),
                    .Content = Function() BackupSetsPageSpec.Build(host, ctrl)
                }
            }
        }

        Dim disksSection As New NavSection("rail_group_disks", Localization.T("rail_group_disks")) With {
            .InitiallyOpen = True,
            .Entries = {
                New JumpNode("rail_job_vd_manager", Localization.T("rail_job_vd_manager"), "content.disk-container",
                             Sub(session)
                                 OpenDiskManager(host, If(session Is Nothing, IntPtr.Zero, session.OwnerHandle))
                             End Sub) With {
                    .IdentityInk = "program.disks",
                    .TargetWindow = "filedo.disk-manager"
                },
                JobPageNode(host, ctrl, "rail_job_vd_list", "content.disk-container", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_new", "action.create-disk", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_mount", "action.mount-disk", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_unmount", "action.unmount-disk", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_info", "app.info", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_verify", "action.verify", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_export", "action.export", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_save", "action.save", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_compact", "action.compact", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_grow", "action.grow", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_format", "action.format", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_seal", "action.seal", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_clone", "action.copy", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_pass", "action.change-password", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_destroy", "action.delete", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_auto", "action.auto-mount", "program.disks"),
                JobPageNode(host, ctrl, "rail_job_vd_add", "action.remember-name", "program.disks")
            }
        }

        Dim standaloneSection As New NavSection("rail_group_general", "") With {
            .Collapsible = False,
            .Entries = {
                JobPageNode(host, ctrl, "rail_job_copy", "action.copy", "program.copy"),
                New PageNode("rail_job_history", Localization.T("rail_job_history"), "content.history") With {
                    .IdentityInk = "program.history",
                    .HelpId = Help.ShellSurfaceId("rail_job_history"),
                    .Purpose = PurposeText("rail_job_history"),
                    .Content = Function() HistoryPageSpec.Build(host, controller)
                },
                New PageNode("rail_job_command", Localization.T("rail_job_command"), "app.command-line") With {
                    .IdentityInk = "program.command",
                    .HelpId = Help.ShellSurfaceId("rail_job_command"),
                    .Purpose = PurposeText("rail_job_command"),
                    .Content = Function() CommandPageSpec.Build(host, ctrl)
                },
                New PageNode("rail_job_commands", Localization.T("rail_job_commands"), "app.help") With {
                    .IdentityInk = "program.command",
                    .HelpId = Help.ShellSurfaceId("rail_job_commands"),
                    .Purpose = PurposeText("rail_job_commands"),
                    .Content = Function() OperationGuidePageSpec.Build(host, Sub(word, sess) ctrl.RequestUseOperation(word, sess))
                },
                New PageNode("rail_job_settings", Localization.T("rail_job_settings"), "app.settings") With {
                    .IdentityInk = "program.app",
                    .HelpId = Help.ShellSurfaceId("rail_job_settings"),
                    .Purpose = PurposeText("rail_job_settings"),
                    .Content = Function() SettingsPageSpec.Build(host)
                },
                New PageNode("rail_job_about", Localization.T("rail_job_about"), "app.info") With {
                    .IdentityInk = "program.app",
                    .HelpId = Help.ShellSurfaceId("rail_job_about"),
                    .Purpose = PurposeText("rail_job_about"),
                    .Content = Function() AboutPageSpec.Build(host)
                }
            }
        }

        ' FILEDO-0508: FileDO Commander's button, after Copy - only when Commander is installed.
        If CommanderLink.Find() IsNot Nothing Then
            Dim withCommander = standaloneSection.Entries.ToList()
            withCommander.Insert(1, New JumpNode("rail_job_commander", Localization.T("rail_job_commander"), "content.folder",
                                                 Sub(session) CommanderLink.Open()) With {
                .IdentityInk = "program.copy"
            })
            standaloneSection.Entries = withCommander.ToArray()
        End If

        Return New NavTree With {
            .Sections = {checkSection, tidySection, eraseSection, protectSection, disksSection, standaloneSection}
        }
    End Function

    Private Function JobPageNode(host As FileDoKitHost, controller As JobSessionController,
                                 key As String, glyph As String, ink As String) As PageNode
        Return New PageNode(key, Localization.T(key), glyph) With {
            .IdentityInk = ink,
            .HelpId = Help.ShellSurfaceId(key),
            .Purpose = PurposeText(key),
            .Content = Function() JobPageSpec.Build(host, controller, key)
        }
    End Function

    Private Function PurposeText(railKey As String) As String
        Dim pKey = "purpose_" & railKey.Replace("rail_job_", "job_")
        Dim text = Localization.T(pKey)
        If String.Equals(text, pKey, StringComparison.Ordinal) Then
            Return Localization.T(railKey)
        End If
        Return text
    End Function

End Module
