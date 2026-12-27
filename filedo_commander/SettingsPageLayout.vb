Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' The Layout page (FILEDO-0466): which parts of the Commander window show, the drive bar per panel or
' one shared, the panels side by side or one above the other, and the flat look.
Public NotInheritable Class SettingsPageLayout

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        Dim parts As New SettingGroup("layout-parts", CommanderText.T("grp.layout.parts")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                SettingsPageFontList.Flag(context, "show-menu", "row.layout.menu", LookOptions.MenuSetting, True, "kw.layout"),
                SettingsPageFontList.Choice(context, "drive-bar", "row.layout.driveBar", LookOptions.DriveBarSetting, "panel",
                                            Function() SettingsPageFontList.Items("layout.driveBar.", "panel", "shared", "none")),
                SettingsPageFontList.Flag(context, "show-path", "row.layout.path", LookOptions.PathLineSetting, True, "kw.layout"),
                SettingsPageFontList.Flag(context, "show-tabs", "row.layout.tabs", LookOptions.TabsSetting, True, "kw.layout"),
                SettingsPageFontList.Flag(context, "show-header", "row.layout.header", LookOptions.HeaderSetting, True, "kw.layout"),
                SettingsPageFontList.Flag(context, "show-status", "row.layout.status", LookOptions.StatusSetting, True, "kw.layout"),
                SettingsPageFontList.Flag(context, "show-command-line", "row.layout.commandLine", LookOptions.CommandLineSetting, True, "kw.layout"),
                SettingsPageFontList.Flag(context, "show-fkeys", "row.layout.fkeys", LookOptions.FKeysSetting, True, "kw.layout"),
                New ChoiceSetting("jobs-strip-lines", CommanderText.T("row.layout.jobsStripLines")) With {
                    .Description = CommanderText.T("row.layout.jobsStripLines.hint"),
                    .HelpAnchor = "jobs-strip-lines",
                    .Keywords = SettingsTexts.Words("kw.layout", "kw.jobs"),
                    .Key = LookOptions.JobsStripLinesSetting,
                    .Choices = Function() Enumerable.Range(0, CommanderWindow.StripMaxLines + 1).
                        Select(Function(n) New ChoiceItem(n.ToString(Globalization.CultureInfo.InvariantCulture),
                                                          CommanderText.T("layout.jobsStripLines." & n.ToString(Globalization.CultureInfo.InvariantCulture)))).ToArray(),
                    .Read = Function() context.Window.Invoke().Options.JobsStripLines.ToString(Globalization.CultureInfo.InvariantCulture),
                    .Write = Sub(v)
                                 Dim n As Integer = 0
                                 Integer.TryParse(v, n)
                                 context.Window.Invoke().SetLookNumber(LookOptions.JobsStripLinesSetting, Math.Clamp(n, 0, CommanderWindow.StripMaxLines))
                             End Sub,
                    .DefaultValue = Function() "0"
                }
            }
        }
        Dim readouts As New SettingGroup("layout-readouts", CommanderText.T("grp.layout.readouts")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("readouts-place", CommanderText.T("row.layout.readouts")) With {
                    .Description = CommanderText.T("row.layout.readouts.hint"),
                    .HelpAnchor = "readouts-place",
                    .Keywords = SettingsTexts.Words("kw.readouts"),
                    .Key = LookOptions.ReadoutsPlaceSetting,
                    .Choices = Function() SettingsPageFontList.Items("layout.readouts.", "off", "title", "status"),
                    .Read = Function() context.Window.Invoke().Options.ReadoutsPlace,
                    .Write = Sub(v) context.Window.Invoke().SetLookText(LookOptions.ReadoutsPlaceSetting, v),
                    .DefaultValue = Function() "off"
                },
                ReadoutFlag(context, "readout-time", "row.layout.readoutTime", LookOptions.ReadoutTimeSetting),
                ReadoutFlag(context, "readout-cpu", "row.layout.readoutCpu", LookOptions.ReadoutCpuSetting),
                ReadoutFlag(context, "readout-memory", "row.layout.readoutMemory", LookOptions.ReadoutMemorySetting),
                ReadoutFlag(context, "readout-network", "row.layout.readoutNetwork", LookOptions.ReadoutNetworkSetting)
            }
        }
        Dim arrangement As New SettingGroup("layout-arrangement", CommanderText.T("grp.layout.arrangement")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("panels", CommanderText.T("row.layout.panels")) With {
                    .HelpAnchor = "panels",
                    .Keywords = SettingsTexts.Words("kw.layout"),
                    .Choices = Function() SettingsPageFontList.Items("layout.panels.", "side", "stacked"),
                    .Read = Function() If(context.Window.Invoke().Stacked, "stacked", "side"),
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 If w.Stacked <> (v = "stacked") Then w.ToggleStacked()
                             End Sub,
                    .DefaultValue = Function() "side"
                },
                SettingsPageFontList.Flag(context, "flat", "row.layout.flat", LookOptions.FlatSetting, False, "kw.layout"),
                New ActionSetting("corners", CommanderText.T("row.layout.corners")) With {
                    .HelpAnchor = "flat",
                    .Keywords = SettingsTexts.Words("kw.layout"),
                    .Commands = {
                        New KitCommand("open-corners", CommanderText.T("corner.choose"),
                                       Function(ctx)
                                           context.Window.Invoke().ShowCornersDialog()
                                           Return Task.CompletedTask
                                       End Function),
                        SetCommand(context, "basic"),
                        SetCommand(context, "full")
                    }
                }
            }
        }
        Return New SettingsPage With {.Groups = {parts, readouts, arrangement},
                                       .Subscribe = Function(redraw) New LookWatch(context.Window.Invoke(), redraw)}
    End Function

    Private Shared Function ReadoutFlag(context As SettingsContext, id As String, key As String, setting As String) As SettingBase
        Return New BoolSetting(id, CommanderText.T(key)) With {
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words("kw.readouts"),
            .Key = setting,
            .EnabledWhen = Function() context.Window.Invoke().Options.ReadoutsPlace <> "off",
            .Read = Function() context.Window.Invoke().Store.SharedPart.GetFlag(setting, True),
            .Write = Sub(v) context.Window.Invoke().SetLookFlag(setting, v),
            .DefaultValue = Function() True
        }
    End Function

    ' FILEDO-0980: "Basic set" and "Full set" for a person who emptied the corners.
    Private Shared Function SetCommand(context As SettingsContext, kind As String) As KitCommand
        Return New KitCommand("corners-" & kind, CommanderText.T("corner.set." & kind & "Button"),
                              Function(ctx)
                                  context.Window.Invoke().TakeCornerSet(kind)
                                  Return Task.CompletedTask
                              End Function)
    End Function

End Class
