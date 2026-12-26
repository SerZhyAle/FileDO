Option Strict On
Option Explicit On
Option Infer On

Imports Sza.UiKit.Model

' Programs > Viewer (FILEDO-0718): wrap, width, default text encoding, hex width, search options,
' and what quick view shows.
Public NotInheritable Class SettingsPageViewer

    Public Const KeyWrap As String = "viewer.wrap"
    Public Const KeyWidth As String = "viewer.wrapWidth"
    Public Const KeyEncoding As String = "viewer.encoding"
    Public Const KeyHexWidth As String = "viewer.hexWidth"
    Public Const KeyCaseSensitive As String = "viewer.searchCaseSensitive"
    Public Const KeyWholeWord As String = "viewer.searchWholeWord"
    Public Const KeyQuickViewMode As String = "viewer.quickViewMode"

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        Dim textGrp As New SettingGroup("viewer-text", CommanderText.T("grp.viewer.text")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("viewer-wrap", CommanderText.T("row.viewer.wrap")) With {
                    .Description = CommanderText.T("row.viewer.wrap.hint"),
                    .HelpAnchor = "viewer-wrap",
                    .Keywords = SettingsTexts.Words("kw.viewer"),
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetFlag(KeyWrap, True),
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 w.Store.SharedPart.SetFlag(KeyWrap, v)
                                 w.Store.SharedPart.Save()
                             End Sub,
                    .DefaultValue = Function() True
                },
                New NumberSetting("viewer-width", CommanderText.T("row.viewer.width")) With {
                    .Description = CommanderText.T("row.viewer.width.hint"),
                    .HelpAnchor = "viewer-width",
                    .Keywords = SettingsTexts.Words("kw.viewer"),
                    .Minimum = 0,
                    .Maximum = 512,
                    .Increment = 8,
                    .Read = Function() CInt(context.Window.Invoke().Store.SharedPart.GetNumber(KeyWidth, 0)),
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 w.Store.SharedPart.SetNumber(KeyWidth, Math.Clamp(v, 0, 512))
                                 w.Store.SharedPart.Save()
                             End Sub,
                    .DefaultValue = Function() 0
                },
                New ChoiceSetting("viewer-encoding", CommanderText.T("row.viewer.encoding")) With {
                    .Description = CommanderText.T("row.viewer.encoding.hint"),
                    .HelpAnchor = "viewer-encoding",
                    .Keywords = SettingsTexts.Words("kw.viewer"),
                    .Choices = Function() {
                        New ChoiceItem("utf-8", "UTF-8"),
                        New ChoiceItem("utf-16", "UTF-16"),
                        New ChoiceItem("windows-1251", "Windows-1251"),
                        New ChoiceItem("windows-1252", "Windows-1252")
                    },
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetString(KeyEncoding, "utf-8"),
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 w.Store.SharedPart.SetString(KeyEncoding, If(v, "utf-8"))
                                 w.Store.SharedPart.Save()
                             End Sub,
                    .DefaultValue = Function() "utf-8"
                }
            }
        }

        Dim hexGrp As New SettingGroup("viewer-hex", CommanderText.T("grp.viewer.hex")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("viewer-hex-width", CommanderText.T("row.viewer.hexWidth")) With {
                    .Description = CommanderText.T("row.viewer.hexWidth.hint"),
                    .HelpAnchor = "viewer-hex-width",
                    .Keywords = SettingsTexts.Words("kw.viewer"),
                    .Choices = Function() {
                        New ChoiceItem("8", "8"),
                        New ChoiceItem("16", "16"),
                        New ChoiceItem("32", "32")
                    },
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetString(KeyHexWidth, "16"),
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 w.Store.SharedPart.SetString(KeyHexWidth, If(v, "16"))
                                 w.Store.SharedPart.Save()
                             End Sub,
                    .DefaultValue = Function() "16"
                }
            }
        }

        Dim searchGrp As New SettingGroup("viewer-search", CommanderText.T("grp.viewer.search")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("viewer-case", CommanderText.T("row.viewer.caseSensitive")) With {
                    .Description = CommanderText.T("row.viewer.caseSensitive.hint"),
                    .HelpAnchor = "viewer-case",
                    .Keywords = SettingsTexts.Words("kw.viewer"),
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetFlag(KeyCaseSensitive, False),
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 w.Store.SharedPart.SetFlag(KeyCaseSensitive, v)
                                 w.Store.SharedPart.Save()
                             End Sub,
                    .DefaultValue = Function() False
                },
                New BoolSetting("viewer-whole-word", CommanderText.T("row.viewer.wholeWord")) With {
                    .Description = CommanderText.T("row.viewer.wholeWord.hint"),
                    .HelpAnchor = "viewer-whole-word",
                    .Keywords = SettingsTexts.Words("kw.viewer"),
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetFlag(KeyWholeWord, False),
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 w.Store.SharedPart.SetFlag(KeyWholeWord, v)
                                 w.Store.SharedPart.Save()
                             End Sub,
                    .DefaultValue = Function() False
                }
            }
        }

        Dim qvGrp As New SettingGroup("viewer-quickview", CommanderText.T("grp.viewer.quickView")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("viewer-quickview-mode", CommanderText.T("row.viewer.quickViewMode")) With {
                    .Description = CommanderText.T("row.viewer.quickViewMode.hint"),
                    .HelpAnchor = "viewer-quickview-mode",
                    .Keywords = SettingsTexts.Words("kw.viewer"),
                    .Choices = Function() SettingsPageFontList.Items("qv.mode.", "auto", "text", "hex"),
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetString(KeyQuickViewMode, "auto"),
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 w.Store.SharedPart.SetString(KeyQuickViewMode, If(v, "auto"))
                                 w.Store.SharedPart.Save()
                             End Sub,
                    .DefaultValue = Function() "auto"
                }
            }
        }

        Return New SettingsPage With {.Groups = {textGrp, hexGrp, searchGrp, qvGrp}}
    End Function

End Class
