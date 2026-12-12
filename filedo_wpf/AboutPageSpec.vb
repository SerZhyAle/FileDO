Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' Main-window About page on Sza.UiKit SettingsPage (ABOUT-PAGE 1.1).
' Ports filedo_win_vb/AboutView.vb.
Public Module AboutPageSpec

    Public Function Build(host As FileDoKitHost) As SettingsPage
        Dim overviewGroup As New SettingGroup("about-overview", Localization.T("rail_job_about")) With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("about-description", "") With {
                    .Value = Function() Localization.T("about_description")
                },
                New InfoSetting("about-build", Localization.T("about_build")) With {
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function() LogReport.BuildStamp()
                },
                New InfoSetting("about-cli", Localization.T("about_cli")) With {
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function() LogReport.CliVersion(Localization.T("about_cli_missing"))
                },
                New InfoSetting("about-author", Localization.T("about_author")) With {
                    .IsData = True,
                    .Value = Function() Links.AuthorName
                },
                New ActionSetting("about-author-site", Links.Portfolio) With {
                    .Commands = {
                        New KitCommand("open-portfolio", Links.Portfolio,
                                       Function(ctx)
                                           Links.Open(ctx.Session.OwnerHandle, Links.Portfolio)
                                           Return Task.CompletedTask
                                       End Function) With {
                            .Glyph = "nav.open-external",
                            .Hint = Links.Portfolio
                        }
                    }
                }
            }
        }

        Dim linksGroup As New SettingGroup("about-links", Localization.T("about_links")) With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ActionSetting("about-help-index", Localization.T("vd_mgr_name_help")) With {
                    .Commands = {
                        New KitCommand("open-help-index", Localization.T("vd_mgr_name_help"),
                                       Function(ctx)
                                           host.OpenHelp("index", "")
                                           Return Task.CompletedTask
                                       End Function) With {.Glyph = "app.help"}
                    }
                },
                UrlActionRow("about-topics", "about_topics", Links.Topics),
                UrlActionRow("about-site", "about_site", Links.Site),
                UrlActionRow("about-releases", "about_releases", Links.Releases),
                UrlActionRow("about-source", "about_source", Links.GitHub),
                UrlActionRow("about-support", "about_support", Links.Support),
                UrlActionRow("about-issues", "about_issues", Links.Issues),
                UrlActionRow("about-privacy", "about_privacy", Links.Privacy),
                UrlActionRow("about-license-text", "about_license_text", Links.License)
            }
        }

        Dim relatedRows As New List(Of SettingBase)()
        For i = 0 To Links.Related.Length - 1
            Dim entry = Links.Related(i)
            Dim url = entry(0)
            Dim titleKey = entry(1)
            Dim noteKey = entry(2)
            relatedRows.Add(New ActionSetting("about-related-" & i.ToString(), Localization.T(titleKey)) With {
                .Description = Localization.T(noteKey),
                .Commands = {
                    New KitCommand("open-related-" & i.ToString(), Localization.T(titleKey),
                                   Function(ctx)
                                       Links.Open(ctx.Session.OwnerHandle, url)
                                       Return Task.CompletedTask
                                   End Function) With {
                        .Glyph = "nav.open-external",
                        .Hint = url
                    }
                }
            })
        Next

        Dim relatedGroup As New SettingGroup("about-related", Localization.T("about_related")) With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = relatedRows.ToArray()
        }

        Dim licenseAndLogsGroup As New SettingGroup("about-license-logs", Localization.T("about_license")) With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("about-license", "") With {
                    .Value = Function() Localization.T("about_license")
                },
                New InfoSetting("about-logs-hint", "") With {
                    .Value = Function() Localization.Multiline(Localization.T("about_logs_hint"))
                },
                New ActionSetting("about-send-logs", Localization.T("ui_send_logs")) With {
                    .Description = Localization.Multiline(Localization.T("logs_tip")),
                    .Commands = {
                        New KitCommand("send-logs", Localization.T("ui_send_logs"),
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

        Return New SettingsPage With {
            .Groups = {overviewGroup, linksGroup, relatedGroup, licenseAndLogsGroup}
        }
    End Function

    Private Function UrlActionRow(id As String, labelKey As String, url As String) As ActionSetting
        Return New ActionSetting(id, Localization.T(labelKey)) With {
            .Commands = {
                New KitCommand("open-" & id, Localization.T(labelKey),
                               Function(ctx)
                                   Links.Open(ctx.Session.OwnerHandle, url)
                                   Return Task.CompletedTask
                               End Function) With {
                    .Glyph = "nav.open-external",
                    .Hint = url
                }
            }
        }
    End Function

End Module
