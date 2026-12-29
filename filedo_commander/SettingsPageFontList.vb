Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports Sza.UiKit.Model

' The Font and list page (FILEDO-0466): the panel and window fonts, how rows look, what the columns
' show, icons and hidden files. Every row writes at once and the Commander window follows.
Public NotInheritable Class SettingsPageFontList

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        Dim fonts As New SettingGroup("font-list-fonts", CommanderText.T("grp.font.fonts")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                Choice(context, "panel-font", "row.font.panel", SchemeLibrary.PanelFontSetting, "", Function() FontChoices("font.scheme")),
                New ChoiceSetting("panel-font-size", CommanderText.T("row.font.size")) With {
                    .Description = CommanderText.T("row.font.size.hint"),
                    .HelpAnchor = "panel-font-size",
                    .Keywords = SettingsTexts.Words("kw.font"),
                    .Choices = Function() {New ChoiceItem("0", CommanderText.T("font.windows"))}.Concat(
                        LookOptions.FontSizes.Select(Function(n) New ChoiceItem(Number(n), Number(n)))).ToArray(),
                    .Read = Function() Number(context.Window.Invoke().Options.FontSize),
                    .Write = Sub(v) context.Window.Invoke().SetLookNumber(LookOptions.FontSizeSetting, Double.Parse(v, CultureInfo.InvariantCulture)),
                    .DefaultValue = Function() "0"
                },
                Flag(context, "panel-font-bold", "row.font.bold", LookOptions.FontBoldSetting, False, "kw.font"),
                Choice(context, "command-line-font", "row.font.commandLine", SchemeLibrary.MonoFontSetting, "", Function() MonoFontChoices("font.scheme")),
                Choice(context, "window-font", "row.font.window", LookOptions.WindowFontSetting, "", Function() FontChoices("font.windows"))
            }
        }
        Dim rows As New SettingGroup("font-list-rows", CommanderText.T("grp.font.rows")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                Choice(context, "row-height", "row.list.height", LookOptions.RowHeightSetting, "normal",
                       Function() Items("list.height.", "normal", "dense")),
                Choice(context, "zebra", "row.list.zebra", LookOptions.ZebraSetting, "scheme",
                       Function() Items("list.zebra.", "scheme", "on", "off")),
                Choice(context, "folder-mark", "row.list.folderMark", LookOptions.FolderMarkSetting, "scheme",
                       Function() Items("list.folderMark.", "scheme", "brackets", "none")),
                Flag(context, "ext-column", "row.list.extColumn", LookOptions.ExtColumnSetting, True, "kw.columns"),
                Flag(context, "dots-in-roots", "row.list.dots", LookOptions.DotsInRootsSetting, False, "kw.columns"),
                Choice(context, "size-format", "row.list.size", LookOptions.SizeFormatSetting, "bytes",
                       Function() Items("list.size.", "bytes", "k", "m", "auto")),
                Choice(context, "year", "row.list.year", LookOptions.YearSetting, "4",
                       Function() Items("list.year.", "4", "2"))
            }
        }
        Dim files As New SettingGroup("font-list-files", CommanderText.T("grp.font.files")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("icons", CommanderText.T("row.list.icons")) With {
                    .Description = CommanderText.T("row.list.icons.hint"),
                    .Keywords = SettingsTexts.Words("kw.icons"),
                    .HelpAnchor = "icons",
                    .Choices = Function() Items("list.icons.", "none", "standard", "own"),
                    .Read = Function() context.Window.Invoke().Icons.Mode.ToString().ToLowerInvariant(),
                    .Write = Sub(v) context.Window.Invoke().SetIconMode(If(v = "none", IconMode.None, If(v = "standard", IconMode.Standard, IconMode.Own))),
                    .DefaultValue = Function() "own"
                },
                Flag(context, "icons-network", "row.list.iconsNetwork", LookOptions.IconsOnNetworkSetting, True, "kw.icons"),
                New BoolSetting("hidden-files", CommanderText.T("row.list.hidden")) With {
                    .Keywords = SettingsTexts.Words("kw.hidden"),
                    .HelpAnchor = "hidden-files",
                    .Read = Function() context.Window.Invoke().ShowsHidden,
                    .Write = Sub(v) context.Window.Invoke().SetShowHidden(v),
                    .DefaultValue = Function() False
                }
            }
        }
        Return New SettingsPage With {.Groups = {fonts, rows, files}}
    End Function

    Private Shared Function Number(n As Integer) As String
        Return n.ToString(CultureInfo.InvariantCulture)
    End Function

    Private Shared Function FontChoices(firstKey As String) As ChoiceItem()
        Return {New ChoiceItem("", CommanderText.T(firstKey))}.Concat(SchemeFonts.Offered().Select(Function(n) New ChoiceItem(n, n))).ToArray()
    End Function

    Private Shared Function MonoFontChoices(firstKey As String) As ChoiceItem()
        Return {New ChoiceItem("", CommanderText.T(firstKey))}.Concat(SchemeFonts.OfferedMono().Select(Function(n) New ChoiceItem(n, n))).ToArray()
    End Function

    Friend Shared Function Items(prefix As String, ParamArray ids As String()) As ChoiceItem()
        Return ids.Select(Function(id) New ChoiceItem(id, CommanderText.T(prefix & id))).ToArray()
    End Function

    ' A choice kept as a word in the shared settings.
    Friend Shared Function Choice(context As SettingsContext, id As String, key As String, setting As String, shipped As String,
                                  choices As Func(Of ChoiceItem())) As SettingBase
        Return New ChoiceSetting(id, CommanderText.T(key)) With {
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words(If(id.EndsWith("font", StringComparison.Ordinal), "kw.font", "kw.columns")),
            .Key = setting,
            .Choices = choices,
            .Read = Function() context.Window.Invoke().Store.SharedPart.GetString(setting, shipped),
            .Write = Sub(v) context.Window.Invoke().SetLookText(setting, v),
            .DefaultValue = Function() shipped
        }
    End Function

    ' An on / off choice kept in the shared settings.
    Friend Shared Function Flag(context As SettingsContext, id As String, key As String, setting As String, shipped As Boolean,
                                words As String) As SettingBase
        Return New BoolSetting(id, CommanderText.T(key)) With {
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words(words),
            .Key = setting,
            .Read = Function() context.Window.Invoke().Store.SharedPart.GetFlag(setting, shipped),
            .Write = Sub(v) context.Window.Invoke().SetLookFlag(setting, v),
            .DefaultValue = Function() shipped
        }
    End Function

End Class
