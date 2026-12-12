Option Strict On
Option Explicit On
Option Infer On

Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' Modal Settings + About window for Disk Manager (ports filedo_win_vb/DiskSettingsDialog.vb).
Public Module DiskSettingsWindowSpec

    Private _lastPage As String = "rail_job_settings"

    Public Function CreateWindowSpec(host As FileDoKitHost) As WindowSpec
        Return New WindowSpec("filedo.disk-settings",
                              Function() Localization.T("rail_job_settings"),
                              Function() BuildNavTree(host)) With {
            .Kind = WindowKind.Shell,
            .Modal = True,
            .Searchable = False,
            .DefaultWidth = 788,
            .DefaultHeight = 610,
            .MinWidth = 600,
            .MinHeight = 420,
            .ContextKey = "filedo.disk-settings",
            .HelpSurface = "disk.settings",
            .FirstPage = _lastPage
        }
    End Function

    Public Function BuildNavTree(host As FileDoKitHost) As NavTree
        Dim settingsNode As New PageNode("rail_job_settings", Localization.T("rail_job_settings"), "app.settings") With {
            .IdentityInk = "program.app",
            .HelpId = "shell.settings",
            .Purpose = Localization.T("purpose_job_settings"),
            .Content = Function()
                           _lastPage = "rail_job_settings"
                           Return SettingsPageSpec.Build(host)
                       End Function
        }
        Dim aboutNode As New PageNode("rail_job_about", Localization.T("rail_job_about"), "app.info") With {
            .IdentityInk = "program.app",
            .HelpId = "shell.about",
            .Purpose = Localization.T("purpose_job_about"),
            .Content = Function()
                           _lastPage = "rail_job_about"
                           Return AboutPageSpec.Build(host)
                       End Function
        }
        Return New NavTree With {
            .Sections = {
                New NavSection("disk-settings-nav", Localization.T("rail_job_settings")) With {
                    .Collapsible = False,
                    .InitiallyOpen = True,
                    .Entries = {settingsNode, aboutNode}
                }
            }
        }
    End Function

    Public Sub Show(host As FileDoKitHost, ownerHandle As IntPtr)
        Dim spec = CreateWindowSpec(host)
        KitApp.OpenModal(spec, ownerHandle)
    End Sub

End Module
