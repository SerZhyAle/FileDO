Option Strict On
Option Explicit On
Option Infer On

Imports System.Reflection
Imports System.Threading.Tasks
Imports System.Windows.Interop
Imports Sza.UiKit.About
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' The About page (FILEDO-0465, ABOUT-PAGE): name, FileDO version from the build, the author block,
' product page, help, licence and privacy, related programs, and Commander reset actions.
' Uses KitAboutModel/KitAboutVersion as its structured metadata source while keeping the SettingsPage
' wrapper because CommanderSettings.AllRows/FindRows and SelfTestSettings require SettingsPage rows
' (about-reset-*, HelpAnchor, Keywords, ConfirmResetOverride). KitProductIdentity is skipped because
' Sza.UiKit 26.1227.1748 ignores parts[] where Commander's assets/commander.ico app.about entry lives.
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

    ' Test seam: answers the reset confirmation question itself (Nothing: the real dialog opens).
    Friend Shared Property ConfirmResetOverride As Func(Of String, String, Boolean)

    ' The build stamp the program was built with (build.ps1 passes FileDO's version; "dev" by hand).
    ' Normalizes any "+metadata" suffix through KitAboutVersion (ABOUT-PAGE 1.1).
    Public Shared Function BuildStamp() As String
        Dim asm = GetType(SettingsPageAbout).Assembly
        Dim stamp = asm.GetCustomAttributes(Of AssemblyMetadataAttribute)().FirstOrDefault(Function(a) a.Key = "BuildStamp")?.Value
        Return If(String.IsNullOrWhiteSpace(stamp), "dev", KitAboutVersion.Normalize(stamp))
    End Function

    Public Shared Function BuildModel(context As SettingsContext) As KitAboutModel
        Return New KitAboutModel With {
            .ProductName = CommanderText.T("title"),
            .Description = CommanderText.T("about.description"),
            .Version = BuildStamp(),
            .Assembly = GetType(SettingsPageAbout).Assembly,
            .AuthorLabel = CommanderText.T("about.author"),
            .AuthorName = AuthorName,
            .AuthorUrl = AuthorSite,
            .WebsiteLink = New KitAboutLink(CommanderText.T("about.product"), CommanderPage, "about-product"),
            .HelpLinks = {
                New KitAboutLink(CommanderText.T("about.help"), Nothing, "about-help") With {
                    .HelpAnchor = "about-help",
                    .OpenAction = Sub() context.Host.OpenHelp(CommanderSettings.HelpSurface, "")
                }
            },
            .Links = {
                New KitAboutLink(CommanderText.T("about.source"), SourcePage, "about-source"),
                New KitAboutLink(CommanderText.T("about.licenceText"), LicencePage, "about-licence-text"),
                New KitAboutLink(CommanderText.T("about.privacy"), PrivacyPage, "about-privacy")
            },
            .Companions = {
                New KitAboutLink(CommanderText.T("rel.filedo"), ProductPage, "about-related-filedo") With {
                    .Description = CommanderText.T("rel.filedo.note")
                },
                New KitAboutLink(CommanderText.T("rel.fms"), FmsPage, "about-related-fms") With {
                    .Description = CommanderText.T("rel.fms.note")
                }
            },
            .Labels = New KitAboutLabels With {
                .About = CommanderText.T("page.about"),
                .Version = CommanderText.T("about.version"),
                .Author = CommanderText.T("about.author"),
                .Links = CommanderText.T("grp.about.links"),
                .Companions = CommanderText.T("grp.about.related")
            },
            .OpenUrl = Sub(uri) CommanderKitHost.OpenAddress(uri.AbsoluteUri)
        }
    End Function

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        Dim model = BuildModel(context)
        Dim labels = model.EffectiveLabels()

        Dim overview As New SettingGroup("about-overview", "") With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("about-name", "") With {
                    .HelpAnchor = "about-name",
                    .Value = Function() model.ProductName & " - " & model.Description
                },
                New InfoSetting("about-version", labels.Version) With {
                    .HelpAnchor = "about-version",
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function() model.EffectiveVersion()
                },
                New InfoSetting("about-author", model.AuthorLabel) With {
                    .HelpAnchor = "about-author",
                    .IsData = True,
                    .Value = Function() model.AuthorName
                },
                New InfoSetting("about-licence", "") With {
                    .HelpAnchor = "about-licence",
                    .Value = Function() CommanderText.T("about.licence")
                },
                LinkRow("about-author-site", CommanderText.T("about.authorSite"), model.AuthorUrl)
            }
        }

        Dim helpLink = model.HelpLinks(0)
        Dim linkRows As New List(Of SettingBase) From {
            New ActionSetting(helpLink.Id, helpLink.Label) With {
                .HelpAnchor = helpLink.HelpAnchor,
                .Commands = {
                    New KitCommand("open-help", helpLink.Label,
                                   Function(ctx)
                                       helpLink.OpenAction.Invoke()
                                       Return Task.CompletedTask
                                   End Function) With {.Glyph = "app.help", .HideCaption = True}
                }
            },
            LinkRow(model.WebsiteLink)
        }
        For Each link In model.Links
            linkRows.Add(LinkRow(link))
        Next

        Dim links As New SettingGroup("about-links", labels.Links) With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = linkRows.ToArray()
        }

        Dim related As New SettingGroup("about-related", labels.Companions) With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = model.Companions.Select(Function(c) DirectCast(LinkRow(c), SettingBase)).ToArray()
        }

        Dim reset As New SettingGroup("about-reset", CommanderText.T("grp.about.reset")) With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ActionSetting("about-reset-settings", CommanderText.T("about.resetSettings")) With {
                    .Description = CommanderText.T("about.resetSettings.hint"),
                    .Keywords = SettingsTexts.Words("kw.reset"),
                    .HelpAnchor = "about-reset-settings",
                    .Commands = {
                        New KitCommand("reset-settings", CommanderText.T("about.resetBtn"),
                                       Function(ctx)
                                           RunReset(context, True)
                                           Return Task.CompletedTask
                                       End Function)
                    }
                },
                New ActionSetting("about-reset-interface", CommanderText.T("about.resetInterface")) With {
                    .Description = CommanderText.T("about.resetInterface.hint"),
                    .Keywords = SettingsTexts.Words("kw.reset"),
                    .HelpAnchor = "about-reset-interface",
                    .Commands = {
                        New KitCommand("reset-interface", CommanderText.T("about.resetBtn"),
                                       Function(ctx)
                                           RunReset(context, False)
                                           Return Task.CompletedTask
                                       End Function)
                    }
                }
            }
        }

        Return New SettingsPage With {.Groups = {overview, links, related, reset}}
    End Function

    Private Shared Function ConfirmReset(id As String, title As String, question As String) As Boolean
        If ConfirmResetOverride IsNot Nothing Then Return ConfirmResetOverride(id, question)
        Dim spec As New QuestionDialog(id, title, question) With {
            .Answers = {
                New DialogAnswer("reset", CommanderText.T("about.resetConfirmYes"), AnswerRole.Affirmative),
                New DialogAnswer("cancel", CommanderText.T("adv.cancel"), AnswerRole.Cancel) With {.IsDefault = True}}
        }
        Dim owner = CommanderSettings.Current
        Dim hwnd = If(owner Is Nothing, IntPtr.Zero, New WindowInteropHelper(owner).Handle)
        Return KitDialogs.Show(hwnd, spec).IsAffirmative
    End Function

    Private Shared Sub RunReset(context As SettingsContext, fullSettings As Boolean)
        Dim id = If(fullSettings, "about-reset-settings", "about-reset-interface")
        Dim title = CommanderText.T(If(fullSettings, "about.resetSettings", "about.resetInterface"))
        Dim question = CommanderText.T(If(fullSettings, "about.resetSettings.confirm", "about.resetInterface.confirm"))
        If Not ConfirmReset(id, title, question) Then Return
        Dim w = context.Window.Invoke()
        Dim apply = Sub()
                        Dim wasOpen = CommanderSettings.IsOpenVisible
                        CommanderSettings.CloseForGood()
                        If fullSettings Then
                            CommanderReset.ResetSettings(w)
                        Else
                            CommanderReset.ResetInterface(w)
                        End If
                        context.Host.NotifyThemeChanged()
                        Dim fresh = w.ReloadAfterReset()
                        If wasOpen AndAlso fresh.IsVisible Then CommanderSettings.Open(fresh, "about")
                        fresh.ShowNoteText(CommanderText.T(If(fullSettings, "about.resetSettings.done", "about.resetInterface.done"), fresh.LanguageCode))
                    End Sub
        If ConfirmResetOverride IsNot Nothing Then
            apply()
        Else
            w.Dispatcher.BeginInvoke(apply)
        End If
    End Sub

    Private Shared Function LinkRow(link As KitAboutLink) As ActionSetting
        Return LinkRow(link.Id, link.Label, link.Address, link.Description)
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
