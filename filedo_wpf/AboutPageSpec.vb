Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading.Tasks
Imports Sza.UiKit.About
Imports Sza.UiKit.Model

' Main-window About page on Sza.UiKit About model + SettingsPage wrapper (ABOUT-PAGE 1.1).
' KitAboutView's fixed vertical UserControl cannot host the CLI version row, in-overview CommanderLink row,
' GroupFlow.Auto link grid with glyphs, or primary LogSender action without breaking SelfTest/HelpCapture parity;
' therefore Build(host) projects a SettingsPage wrapper from BuildModel(host) (KitAboutModel + KitProductIdentity).
' Ports filedo_win_vb/AboutView.vb.
Public Module AboutPageSpec

    Private Const IdentityManifestResource As String = "FileDOWpf.identity-manifest.json"
    Private _identity As KitProductIdentity

    Public Function LoadIdentity() As KitProductIdentity
        If _identity IsNot Nothing Then Return _identity
        Using stream As Stream = GetType(AboutPageSpec).Assembly.GetManifestResourceStream(IdentityManifestResource)
            If stream Is Nothing Then
                _identity = KitProductIdentity.EmptyDegraded("Embedded identity manifest not found: " & IdentityManifestResource)
            Else
                _identity = KitProductIdentity.LoadFromStream(stream)
            End If
        End Using
        Return _identity
    End Function

    Public Function BuildModel(host As FileDoKitHost) As KitAboutModel
        Dim identity = LoadIdentity()
        Dim related As New List(Of KitAboutLink)()
        For i = 0 To Links.Related.Length - 1
            Dim entry = Links.Related(i)
            related.Add(New KitAboutLink(Localization.T(entry(1)), entry(0), "about-related-" & i.ToString()) With {
                .Description = Localization.T(entry(2))
            })
        Next

        Return New KitAboutModel With {
            .ProductName = If(identity.IsLoaded AndAlso Not String.IsNullOrWhiteSpace(identity.Product), identity.Product, "FileDO"),
            .Description = Localization.T("about_description"),
            .Version = LogReport.BuildStamp(),
            .Assembly = GetType(AboutPageSpec).Assembly,
            .Identity = identity,
            .AuthorLabel = Localization.T("about_author"),
            .AuthorName = Links.AuthorName,
            .AuthorUrl = Links.Portfolio,
            .WebsiteLink = New KitAboutLink(Localization.T("about_site"), Links.Site, "about-site"),
            .HelpLinks = {
                New KitAboutLink(Localization.T("vd_mgr_name_help"), Nothing, "about-help-index") With {
                    .OpenAction = Sub() host.OpenHelp("index", "")
                },
                New KitAboutLink(Localization.T("about_topics"), Links.Topics, "about-topics")
            },
            .Links = {
                New KitAboutLink(Localization.T("about_releases"), Links.Releases, "about-releases"),
                New KitAboutLink(Localization.T("about_source"), Links.GitHub, "about-source"),
                New KitAboutLink(Localization.T("about_support"), Links.Support, "about-support"),
                New KitAboutLink(Localization.T("about_issues"), Links.Issues, "about-issues"),
                New KitAboutLink(Localization.T("about_privacy"), Links.Privacy, "about-privacy"),
                New KitAboutLink(Localization.T("about_license_text"), Links.License, "about-license-text")
            },
            .Credits = {
                New KitAboutCredit(Localization.T("about_license"), address:=Links.License)
            },
            .Companions = related.ToArray(),
            .Labels = New KitAboutLabels With {
                .About = Localization.T("rail_job_about"),
                .Version = Localization.T("about_build"),
                .Author = Localization.T("about_author"),
                .Links = Localization.T("about_links"),
                .Companions = Localization.T("about_related")
            },
            .OpenUrl = Sub(uri) Links.Open(IntPtr.Zero, uri.AbsoluteUri)
        }
    End Function

    Public Function Build(host As FileDoKitHost) As SettingsPage
        Dim model = BuildModel(host)
        Dim labels = model.EffectiveLabels()

        Dim overviewGroup As New SettingGroup("about-overview", "") With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("about-description", "") With {
                    .Value = Function() model.Description
                },
                New InfoSetting("about-build", labels.Version) With {
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function() model.EffectiveVersion()
                },
                New InfoSetting("about-cli", Localization.T("about_cli")) With {
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function() LogReport.CliVersion(Localization.T("about_cli_missing"))
                },
                New InfoSetting("about-author", model.AuthorLabel) With {
                    .IsData = True,
                    .Value = Function() model.AuthorName
                },
                New InfoSetting("about-license", "") With {
                    .Value = Function() Localization.T("about_license")
                },
                New ActionSetting("about-author-site", model.AuthorUrl) With {
                    .Commands = {
                        New KitCommand("open-portfolio", model.AuthorUrl,
                                       Function(ctx)
                                           Links.Open(ctx.Session.OwnerHandle, model.AuthorUrl)
                                           Return Task.CompletedTask
                                       End Function) With {
                            .Glyph = "nav.open-external",
                            .HideCaption = True,
                            .Hint = model.AuthorUrl
                        }
                    }
                }
            }
        }

        Dim helpIndex = model.HelpLinks(0)
        Dim linkRows As New List(Of SettingBase) From {
            New ActionSetting(helpIndex.Id, helpIndex.Label) With {
                .Commands = {
                    New KitCommand("open-help-index", helpIndex.Label,
                                   Function(ctx)
                                       helpIndex.OpenAction.Invoke()
                                       Return Task.CompletedTask
                                   End Function) With {.Glyph = "app.help", .HideCaption = True}
                }
            },
            LinkActionRow(model.HelpLinks(1)),
            LinkActionRow(model.WebsiteLink)
        }
        For Each link In model.Links
            linkRows.Add(LinkActionRow(link))
        Next

        Dim linksGroup As New SettingGroup("about-links", labels.Links) With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.Auto,
            .Rows = linkRows.ToArray()
        }

        Dim relatedRows As New List(Of SettingBase)()
        For i = 0 To model.Companions.Count - 1
            Dim companion = model.Companions(i)
            Dim url = companion.Address
            relatedRows.Add(New ActionSetting(companion.Id, companion.Label) With {
                .Description = companion.Description,
                .Commands = {
                    New KitCommand("open-related-" & i.ToString(), companion.Label,
                                   Function(ctx)
                                       Links.Open(ctx.Session.OwnerHandle, url)
                                       Return Task.CompletedTask
                                   End Function) With {
                        .Glyph = "nav.open-external",
                        .HideCaption = True,
                        .Hint = url
                    }
                }
            })
        Next

        Dim relatedGroup As New SettingGroup("about-related", labels.Companions) With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = relatedRows.ToArray()
        }

        Dim logsGroup As New SettingGroup("about-license-logs", Localization.T("about_logs")) With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ActionSetting("about-send-logs", Localization.T("ui_send_logs")) With {
                    .Description = Localization.Multiline(Localization.T("about_logs_hint")),
                    .Commands = {
                        New KitCommand("send-logs", Localization.T("about_send"),
                                       Function(ctx)
                                           LogSender.Run(ctx.Session.OwnerHandle)
                                           Return Task.CompletedTask
                                       End Function) With {
                            .Glyph = "action.email",
                            .Rank = CommandRank.Primary
                        }
                    }
                }
            }
        }

        ' FILEDO-0508: the FileDO Commander line, with its Open button, only when Commander is installed.
        ' FILEDO-0522: the line names the installed Commander's own version.
        Dim commanderExe = CommanderLink.Find()
        If commanderExe IsNot Nothing Then
            Dim commanderTitle = (Localization.T("rail_job_commander") & " " & CommanderLink.VersionOf(commanderExe)).TrimEnd()
            Dim commanderRow As New ActionSetting("about-commander", commanderTitle) With {
                .Description = Localization.T("about_commander"),
                .Commands = {
                    New KitCommand("open-commander", Localization.T("about_commander_open"),
                                   Function(ctx)
                                       CommanderLink.Open()
                                       Return Task.CompletedTask
                                   End Function) With {
                        .Glyph = "nav.open-external"
                    }
                }
            }
            overviewGroup.Rows = overviewGroup.Rows.Concat({commanderRow}).ToArray()
        End If

        Return New SettingsPage With {
            .Groups = {overviewGroup, linksGroup, relatedGroup, logsGroup}
        }
    End Function

    Private Function LinkActionRow(link As KitAboutLink) As ActionSetting
        Dim url = link.Address
        Return New ActionSetting(link.Id, link.Label) With {
            .Commands = {
                New KitCommand("open-" & link.Id, link.Label,
                               Function(ctx)
                                   Links.Open(ctx.Session.OwnerHandle, url)
                                   Return Task.CompletedTask
                               End Function) With {
                    .Glyph = "nav.open-external",
                    .HideCaption = True,
                    .Hint = url
                }
            }
        }
    End Function

End Module
