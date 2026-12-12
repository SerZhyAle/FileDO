Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' Operation Guide page & shared 32-entry OperationGuide table on Sza.UiKit ListPage.
' Ports filedo_win_vb/OperationGuide.vb and filedo_win_vb/OperationGuideView.vb.

Public NotInheritable Class OperationEntry
    Public ReadOnly Word As String
    Public ReadOnly Group As String
    Public ReadOnly Example As String

    Public Sub New(word As String, group As String, example As String)
        Me.Word = word
        Me.Group = group
        Me.Example = example
    End Sub

    Public ReadOnly Property Key As String
        Get
            Return Word.Replace(" "c, "_"c)
        End Get
    End Property

    Public ReadOnly Property ShortKey As String
        Get
            Return "op_" & Key
        End Get
    End Property

    Public ReadOnly Property FullKey As String
        Get
            Return "opfull_" & Key
        End Get
    End Property
End Class

Public Module OperationGuide

    Public ReadOnly Groups As String() = {"check", "tidy", "copy", "erase", "protect", "tools"}

    Public Function GroupKey(group As String) As String
        Select Case group
            Case "check", "tidy", "erase", "protect" : Return "rail_group_" & group
            Case Else : Return "opguide_group_" & group
        End Select
    End Function

    Public ReadOnly Entries As OperationEntry() = {
        New OperationEntry("info", "check", "filedo.exe D: info"),
        New OperationEntry("speed", "check", "filedo.exe E: speed 100"),
        New OperationEntry("test", "check", "filedo.exe F: test del"),
        New OperationEntry("check", "check", "filedo.exe check D:\Data"),
        New OperationEntry("probe", "check", "filedo.exe D: probe"),
        New OperationEntry("recover", "check", "filedo.exe D: recover"),
        New OperationEntry("cd", "tidy", "filedo.exe C:\temp cd"),
        New OperationEntry("compare", "tidy", "filedo.exe compare D:\Source E:\Target"),
        New OperationEntry("clean", "tidy", "filedo.exe E: clean"),
        New OperationEntry("copy", "copy", "filedo.exe copy D:\Source E:\Target"),
        New OperationEntry("fastcopy", "copy", "filedo.exe fastcopy D:\LargeFolder E:\Backup"),
        New OperationEntry("synccopy", "copy", "filedo.exe synccopy D:\Source E:\Target"),
        New OperationEntry("balanced", "copy", "filedo.exe balanced D:\Source E:\Target"),
        New OperationEntry("maxcopy", "copy", "filedo.exe maxcopy D:\Source E:\Target"),
        New OperationEntry("smartcopy", "copy", "filedo.exe smartcopy C:\Source D:\Target"),
        New OperationEntry("safecopy", "copy", "filedo.exe safecopy F:\Photos E:\Backup"),
        New OperationEntry("rehash", "copy", "filedo.exe rehash D:\Photos"),
        New OperationEntry("fill", "erase", "filedo.exe E: fill 1000"),
        New OperationEntry("wipe", "erase", "filedo.exe D:\Temp wipe"),
        New OperationEntry("secure", "protect", "filedo.exe secret.txt secure"),
        New OperationEntry("unsecure", "protect", "filedo.exe secret.fd-sec unsecure"),
        New OperationEntry("reveal", "protect", "filedo.exe holiday.fd-sec reveal"),
        New OperationEntry("fdsec info", "protect", "filedo.exe fdsec info c.fd-sec"),
        New OperationEntry("fdsec verify", "protect", "filedo.exe fdsec verify c.fd-sec"),
        New OperationEntry("backup", "protect", "filedo.exe backup D:\Photos"),
        New OperationEntry("backup sec", "protect", "filedo.exe backup D:\Photos sec"),
        New OperationEntry("restore", "protect", "filedo.exe restore Photos-2611101530.zip"),
        New OperationEntry("from", "tools", "filedo.exe from commands.txt"),
        New OperationEntry("hist", "tools", "filedo.exe hist"),
        New OperationEntry("help", "tools", "filedo.exe help"),
        New OperationEntry("fdsec register", "tools", "filedo.exe fdsec register"),
        New OperationEntry("fdsec unregister", "tools", "filedo.exe fdsec unregister")
    }

    Public Function EntriesOf(group As String) As List(Of OperationEntry)
        Dim found As New List(Of OperationEntry)()
        For Each entry In Entries
            If String.Equals(entry.Group, group, StringComparison.Ordinal) Then found.Add(entry)
        Next
        Return found
    End Function

End Module

Public Module OperationGuidePageSpec

    Public Function Build(host As FileDoKitHost,
                          Optional onUse As Action(Of String, IPageSession) = Nothing) As ListPage
        Dim introGroup As New SettingGroup("opguide-intro", Localization.T("rail_job_commands")) With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("opguide-intro-text", "") With {
                    .Value = Function() Localization.Multiline(Localization.T("opguide_intro"))
                }
            }
        }

        Dim listSpec As New ListSpec(Of OperationEntry)(
            "operation-guide-list",
            Function(e) e.Word,
            Function(ct) Task.FromResult(Of IReadOnlyList(Of OperationEntry))(OperationGuide.Entries)) With {
            .Filter = True,
            .DetailsPlace = DetailsPlace.Beside,
            .GroupKey = Function(e) e.Group,
            .GroupCaption = Function(g) Localization.T(OperationGuide.GroupKey(g)),
            .GroupOrder = Function() OperationGuide.Groups,
            .FilterText = Function(e)
                              Return e.Word & " " & Localization.T(e.ShortKey) & " " &
                                     Localization.Multiline(Localization.T(e.FullKey)) & " " & e.Example
                          End Function,
            .Empty = Function() New EmptyState(Localization.T("opguide_search_none")) With {
                .Glyph = "action.search"
            },
            .Columns = {
                New ListColumn(Of OperationEntry)("word", Localization.T("opguide_picker_title"), Function(e) e.Word) With {
                    .MinWidth = 130,
                    .Required = True,
                    .LtrValue = True
                },
                New ListColumn(Of OperationEntry)("brief", Localization.T("purpose_job_commands"), Function(e) Localization.T(e.ShortKey)) With {
                    .Weight = 2.0,
                    .MinWidth = 220
                }
            },
            .Commands = {
                New KitCommand("use-operation", Localization.T("opguide_use"),
                               Function(ctx)
                                   Dim entry = TryCast(ctx.SelectedRows.FirstOrDefault(), OperationEntry)
                                   If entry IsNot Nothing Then
                                       InvokeUse(entry.Word, ctx.Session, onUse)
                                   End If
                                   Return Task.CompletedTask
                               End Function) With {
                    .Glyph = "app.command-line",
                    .NeedsSelection = True,
                    .SingleSelection = True,
                    .Rank = CommandRank.Primary,
                    .Place = CommandPlace.Bar Or CommandPlace.RowMenu
                },
                New KitCommand("browse-operations", Localization.T("opguide_picker_title"),
                               Function(ctx)
                                   Dim selected = TryCast(ctx.SelectedRows.FirstOrDefault(), OperationEntry)
                                   Dim res = OperationPickerDialogSpec.Show(ctx.Session.OwnerHandle, If(selected Is Nothing, "", selected.Word))
                                   If res.Result = OperationPickerDialogSpec.OperationPickerResult.Use Then
                                       InvokeUse(res.Choice, ctx.Session, onUse)
                                   ElseIf res.Result = OperationPickerDialogSpec.OperationPickerResult.Guide AndAlso Not String.IsNullOrEmpty(res.Choice) Then
                                       ctx.Session.Navigate("rail_job_commands", res.Choice)
                                   End If
                                   Return Task.CompletedTask
                               End Function) With {
                    .Glyph = "app.help",
                    .Place = CommandPlace.Bar
                }
            },
            .DefaultCommand = "use-operation",
            .Details = Function(entry) BuildDetails(entry, onUse)
        }

        Return New ListPage With {
            .Above = {introGroup},
            .List = listSpec
        }
    End Function

    Private Function BuildDetails(entry As OperationEntry, onUse As Action(Of String, IPageSession)) As SettingGroup()
        Dim fullText = Localization.Multiline(Localization.T(entry.FullKey))
        Dim exampleText = Localization.Format(Localization.T("opguide_example_fmt"), entry.Example)
        Return {
            New SettingGroup("op-details", entry.Word) With {
                .Collapsible = False,
                .InitiallyOpen = True,
                .Flow = GroupFlow.OneColumn,
                .Rows = {
                    New InfoSetting("op-short", "") With {
                        .Value = Function() Localization.T(entry.ShortKey)
                    },
                    New InfoSetting("op-full", "") With {
                        .Value = Function() fullText
                    },
                    New InfoSetting("op-example", "") With {
                        .Monospace = True,
                        .LtrValue = True,
                        .Value = Function() exampleText
                    },
                    New ActionSetting("op-use", Localization.T("opguide_use")) With {
                        .Commands = {
                            New KitCommand("use-this-op", Localization.T("opguide_use"),
                                           Function(ctx)
                                               InvokeUse(entry.Word, ctx.Session, onUse)
                                               Return Task.CompletedTask
                                           End Function) With {
                                .Glyph = "app.command-line",
                                .Rank = CommandRank.Primary
                            }
                        }
                    }
                }
            }
        }
    End Function

    Private Sub InvokeUse(word As String, session As IPageSession, onUse As Action(Of String, IPageSession))
        If onUse IsNot Nothing Then
            onUse(word, session)
            Return
        End If
        session?.Navigate("rail_job_command", word)
    End Sub

End Module
