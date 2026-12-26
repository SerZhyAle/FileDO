Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' Find and sort > Search (FILEDO-0718): saved searches management, whether Shift+F7 name search
' goes to Everything, text search encodings, and what "Feed to list" does.
Public NotInheritable Class SettingsPageSearch

    Public Const KeyEverything As String = "search.everything"
    Public Const KeyEncoding As String = "search.textEncoding"
    Public Const KeyFeedMode As String = "search.feedToListMode"
    Public Const FeedActivePanel As String = "activePanel"

    Private Const AutoEncoding As String = "auto"

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        Dim savedGrp As New SettingGroup("search-saved", CommanderText.T("grp.search.saved")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("search-saved-list", CommanderText.T("row.search.savedList")) With {
                    .Description = CommanderText.T("row.search.savedList.hint"),
                    .HelpAnchor = "search-saved-list",
                    .Keywords = SettingsTexts.Words("kw.search"),
                    .Value = Function()
                                 Dim names = context.Window.Invoke().SavedSearches.LoadAll().Select(Function(s) s.Name).ToList()
                                 Return If(names.Count = 0, CommanderText.T("row.search.savedList.none"), String.Join(", ", names))
                             End Function
                },
                New ActionSetting("search-clear-saved", CommanderText.T("row.search.clearSaved")) With {
                    .HelpAnchor = "search-clear-saved",
                    .Keywords = SettingsTexts.Words("kw.search"),
                    .Commands = {
                        New KitCommand("search-clear-saved-run", CommanderText.T("row.search.clearSaved"),
                                       Function(ctx)
                                           Dim w = context.Window.Invoke()
                                           w.SavedSearches.Clear()
                                           w.SearchChoicesChanged()
                                           ctx.Session?.Notify(CommanderText.T("row.search.clearSaved.done"), Tone.Ok)
                                           Return Task.CompletedTask
                                       End Function)
                    }
                }
            }
        }

        Dim nameGrp As New SettingGroup("search-name", CommanderText.T("grp.search.name")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("search-everything", CommanderText.T("row.search.everything")) With {
                    .Description = CommanderText.T("row.search.everything.hint"),
                    .HelpAnchor = "search-everything",
                    .Keywords = SettingsTexts.Words("kw.search"),
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetFlag(KeyEverything, False),
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 w.SetOperationFlag(KeyEverything, v)
                                 w.SearchChoicesChanged()
                             End Sub,
                    .DefaultValue = Function() False
                }
            }
        }

        Dim textGrp As New SettingGroup("search-text", CommanderText.T("grp.search.text")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("search-encodings", CommanderText.T("row.search.encodings")) With {
                    .Description = CommanderText.T("row.search.encodings.hint"),
                    .HelpAnchor = "search-encodings",
                    .Keywords = SettingsTexts.Words("kw.search"),
                    .Choices = Function() {New ChoiceItem("auto", CommanderText.T("row.search.encodings.auto"))}.
                        Concat(SearchQuery.SupportedEncodings.Where(Function(e) e <> "").Select(Function(e) New ChoiceItem(e, e))).ToArray(),
                    .Read = Function()
                                Dim stored = context.Window.Invoke().Store.SharedPart.GetString(KeyEncoding, "")
                                Return If(stored = "", AutoEncoding, stored)
                            End Function,
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 w.SetOperationText(KeyEncoding, If(v = AutoEncoding, "", v))
                                 w.SearchChoicesChanged()
                             End Sub,
                    .DefaultValue = Function() AutoEncoding
                }
            }
        }

        Dim feedGrp As New SettingGroup("search-feed", CommanderText.T("grp.search.feed")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("search-feed-mode", CommanderText.T("row.search.feedMode")) With {
                    .Description = CommanderText.T("row.search.feedMode.hint"),
                    .HelpAnchor = "search-feed-mode",
                    .Keywords = SettingsTexts.Words("kw.search"),
                    .Choices = Function() SettingsPageFontList.Items("search.feed.", "newTab", FeedActivePanel),
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetString(KeyFeedMode, "newTab"),
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 w.Store.SharedPart.SetString(KeyFeedMode, If(v, "newTab"))
                                 w.Store.SharedPart.Save()
                             End Sub,
                    .DefaultValue = Function() "newTab"
                }
            }
        }

        Return New SettingsPage With {.Groups = {savedGrp, nameGrp, textGrp, feedGrp}}
    End Function

End Class
