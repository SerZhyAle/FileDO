Option Strict On
Option Explicit On
Option Infer On

Imports Sza.UiKit.Model

' The General page (FILEDO-0465): language (FileDO's one value, shared with its window), light, dark or
' Windows, the colour scheme and the key map. Every row writes at once and the Commander window follows.
' "Take over from Total Commander" opens the Total Commander page (FILEDO-0470); "First-start questions"
' opens the first-start screen (FILEDO-0471).
Public NotInheritable Class SettingsPageGeneral

    Public Shared ReadOnly LanguageNames As String() = {"English", "Русский", "Українська", "Deutsch", "Français"}

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        Dim languageGroup As New SettingGroup("general-language", CommanderText.T("grp.general.language")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("language", CommanderText.T("row.language")) With {
                    .Description = CommanderText.T("row.language.hint"),
                    .Keywords = SettingsTexts.Words("kw.language", "kw.oldmenus"),
                    .HelpAnchor = "language",
                    .Key = SharedPrefs.LanguageValueName,
                    .Choices = Function() SharedPrefs.Languages.Select(Function(code, i) New ChoiceItem(code, LanguageNames(i))).ToArray(),
                    .Read = Function() SharedPrefs.Language(),
                    .Write = Sub(v) WriteLanguage(context, v),
                    .DefaultValue = Function() "en"
                }
            }
        }

        Dim lookGroup As New SettingGroup("general-look", CommanderText.T("grp.general.look")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("theme", CommanderText.T("row.theme")) With {
                    .Description = CommanderText.T("row.theme.hint"),
                    .Keywords = SettingsTexts.Words("kw.theme", "kw.oldmenus"),
                    .HelpAnchor = "theme",
                    .Key = SharedPrefs.ThemeValueName,
                    .Choices = Function() New ChoiceItem() {
                        New ChoiceItem("auto", CommanderText.T("theme.auto")),
                        New ChoiceItem("light", CommanderText.T("theme.light")),
                        New ChoiceItem("dark", CommanderText.T("theme.dark"))},
                    .Read = Function() SharedPrefs.ThemeChoice(),
                    .Write = Sub(v) WriteTheme(context, v),
                    .DefaultValue = Function() "auto"
                },
                New ChoiceSetting("scheme", CommanderText.T("look.schemes")) With {
                    .Description = CommanderText.T("row.scheme.hint"),
                    .Keywords = SettingsTexts.Words("kw.scheme", "kw.oldmenus"),
                    .HelpAnchor = "scheme",
                    .Key = SchemeLibrary.SchemeSetting,
                    .Choices = Function() SchemeChoices(context),
                    .Read = Function() context.Window.Invoke().ChosenSchemeId,
                    .Write = Sub(v) context.Window.Invoke().ChooseScheme(v),
                    .DefaultValue = Function() SchemeLibrary.DefaultSchemeId
                },
                New ChoiceSetting("keymap", CommanderText.T("row.keymap")) With {
                    .Description = CommanderText.T("row.keymap.hint"),
                    .Keywords = SettingsTexts.Words("kw.keymap", "kw.oldmenus"),
                    .HelpAnchor = "keymap",
                    .Key = "keys.scheme",
                    .Choices = Function() New ChoiceItem() {
                        New ChoiceItem("tc", ActionTexts.ActionName("scheme.tc")),
                        New ChoiceItem("nc", ActionTexts.ActionName("scheme.nc"))},
                    .Read = Function() If(context.Window.Invoke().Bindings.Scheme = KeyScheme.NortonDos, "nc", "tc"),
                    .Write = Sub(v) context.Window.Invoke().SetScheme(If(v = "nc", KeyScheme.NortonDos, KeyScheme.TotalCommander)),
                    .DefaultValue = Function() "tc"
                }
            }
        }

        ' FILEDO-0470: the way to the Total Commander page.
        Dim moveGroup As New SettingGroup("general-move", CommanderText.T("grp.general.move")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New LinkSetting("take-over-tc", CommanderText.T("row.general.takeOver")) With {
                    .Description = CommanderText.T("row.general.takeOver.hint"),
                    .Keywords = SettingsTexts.Words("kw.tc"),
                    .HelpAnchor = "take-over-tc",
                    .TargetPage = "total-commander"
                },
                New ActionSetting("first-start", CommanderText.T("row.general.firstStart")) With {
                    .Description = CommanderText.T("row.general.firstStart.hint"),
                    .HelpAnchor = "first-start",
                    .Commands = {
                        New KitCommand("first-start", CommanderText.T("row.general.firstStart.btn"),
                                       Function(ctx)
                                           ' After the command: the screen closes this Settings window.
                                           Dim w = context.Window.Invoke()
                                           w.Dispatcher.BeginInvoke(Sub() w.ShowFirstStart())
                                           Return Task.CompletedTask
                                       End Function)
                    }
                }
            }
        }

        Return New SettingsPage With {.Groups = {languageGroup, lookGroup, moveGroup}}
    End Function

    Private Shared Function SchemeChoices(context As SettingsContext) As ChoiceItem()
        Dim w = context.Window.Invoke()
        Dim library = If(w.Schemes, SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, SchemeLibrary.UserFolder(context.Host.Store)))
        Dim lang = SharedPrefs.Language()
        Return library.Schemes.Select(Function(s) New ChoiceItem(s.Id, FirstStartScreen.LookName(s.Id, s.Name, s.Origin, lang))).ToArray()
    End Function

    Private Shared Sub WriteLanguage(context As SettingsContext, value As String)
        If Not SharedPrefs.Languages.Contains(value) OrElse value = SharedPrefs.Language() Then Return
        If Not SharedPrefs.WriteValue(SharedPrefs.LanguageValueName, value) Then Return
        context.Host.NotifyLanguageChanged()
        context.Window.Invoke().Rebuild()
    End Sub

    Private Shared Sub WriteTheme(context As SettingsContext, value As String)
        Dim norm = SharedPrefs.NormalizeThemeChoice(value)
        If norm = SharedPrefs.ThemeChoice() Then Return
        If Not SharedPrefs.WriteValue(SharedPrefs.ThemeValueName, norm) Then Return
        context.Host.NotifyThemeChanged()
        context.Window.Invoke().Rebuild()
    End Sub

End Class
