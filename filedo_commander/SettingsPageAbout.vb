Option Strict On
Option Explicit On
Option Infer On

Imports System.Reflection
Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' The About page (FILEDO-0465, ABOUT-PAGE): name, FileDO version from the build, the author block,
' product page, help, licence and privacy, and the related programs.
Public NotInheritable Class SettingsPageAbout

    Public Const AuthorName As String = "Serhii Zhyhunenko"
    Public Const AuthorSite As String = "https://sza.od.ua"
    Public Const ProductPage As String = "https://serzhyale.github.io/FileDO/"
    ' Commander's own page (FILEDO-0522); ProductPage stays FileDO's and serves the related-program row.
    Public Const CommanderPage As String = "https://serzhyale.github.io/FileDO/commander/"
    Public Const SourcePage As String = "https://github.com/SerZhyAle/FileDO"
    Public Const LicencePage As String = "https://github.com/SerZhyAle/FileDO/blob/main/LICENSE"
    Public Const PrivacyPage As String = "https://serzhyale.github.io/FileDO/privacy.html"
    Public Const FmsPage As String = "https://serzhyale.github.io/FastMediaSorter_Lite/"

    ' The build stamp the program was built with (build.ps1 passes FileDO's version; "dev" by hand).
    Public Shared Function BuildStamp() As String
        Dim asm = GetType(SettingsPageAbout).Assembly
        Dim stamp = asm.GetCustomAttributes(Of AssemblyMetadataAttribute)().FirstOrDefault(Function(a) a.Key = "BuildStamp")?.Value
        Return If(String.IsNullOrWhiteSpace(stamp), "dev", stamp)
    End Function

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        Dim overview As New SettingGroup("about-overview", "") With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("about-name", "") With {
                    .HelpAnchor = "about-name",
                    .Value = Function() CommanderText.T("title") & " - " & CommanderText.T("about.description")
                },
                New InfoSetting("about-version", CommanderText.T("about.version")) With {
                    .HelpAnchor = "about-version",
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function() BuildStamp()
                },
                New InfoSetting("about-author", CommanderText.T("about.author")) With {
                    .HelpAnchor = "about-author",
                    .IsData = True,
                    .Value = Function() AuthorName
                },
                New InfoSetting("about-licence", "") With {
                    .HelpAnchor = "about-licence",
                    .Value = Function() CommanderText.T("about.licence")
                },
                LinkRow("about-author-site", CommanderText.T("about.authorSite"), AuthorSite)
            }
        }

        Dim links As New SettingGroup("about-links", CommanderText.T("grp.about.links")) With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ActionSetting("about-help", CommanderText.T("about.help")) With {
                    .HelpAnchor = "about-help",
                    .Commands = {
                        New KitCommand("open-help", CommanderText.T("about.help"),
                                       Function(ctx)
                                           context.Host.OpenHelp(CommanderSettings.HelpSurface, "")
                                           Return Task.CompletedTask
                                       End Function) With {.Glyph = "app.help", .HideCaption = True}
                    }
                },
                LinkRow("about-product", CommanderText.T("about.product"), CommanderPage),
                LinkRow("about-source", CommanderText.T("about.source"), SourcePage),
                LinkRow("about-licence-text", CommanderText.T("about.licenceText"), LicencePage),
                LinkRow("about-privacy", CommanderText.T("about.privacy"), PrivacyPage)
            }
        }

        Dim related As New SettingGroup("about-related", CommanderText.T("grp.about.related")) With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                LinkRow("about-related-filedo", CommanderText.T("rel.filedo"), ProductPage, CommanderText.T("rel.filedo.note")),
                LinkRow("about-related-fms", CommanderText.T("rel.fms"), FmsPage, CommanderText.T("rel.fms.note"))
            }
        }

        Return New SettingsPage With {.Groups = {overview, links, related}}
    End Function

    Private Shared Function LinkRow(id As String, caption As String, url As String, Optional note As String = Nothing) As ActionSetting
        Return New ActionSetting(id, caption) With {
            .Description = note,
            .HelpAnchor = id,
            .Commands = {
                New KitCommand("open-" & id, caption,
                               Function(ctx)
                                   CommanderKitHost.OpenAddress(url)
                                   Return Task.CompletedTask
                               End Function) With {
                    .Glyph = "nav.open-external",
                    .HideCaption = True,
                    .Hint = url
                }
            }
        }
    End Function

End Class
