Option Strict On
Option Explicit On
Option Infer On

Imports Sza.UiKit.Model

' Find and sort > Rename presets (FILEDO-0724): the six built-in multi-rename presets
' (matching the owner's Total Commander presets) and the optional CyrFlip layout/CapsLock step.
Public NotInheritable Class SettingsPageRenamePresets

    Public Const KeyCyrFlip As String = "multirename.cyrflipStep"

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        ' Literal ids: packaging\write-site-settings.ps1 reads the rows from this source.
        Dim presetsGrp As New SettingGroup("rename-presets-saved", CommanderText.T("grp.rename.presets")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("rename-preset-music", CommanderText.T("mren.preset.music")) With {
                    .Description = CommanderText.T("row.rename.preset.hint"),
                    .HelpAnchor = "rename-preset-music",
                    .Keywords = SettingsTexts.Words("kw.rename"),
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function() DescribePreset("music")
                },
                New InfoSetting("rename-preset-dateTaken", CommanderText.T("mren.preset.dateTaken")) With {
                    .Description = CommanderText.T("row.rename.preset.hint"),
                    .HelpAnchor = "rename-preset-dateTaken",
                    .Keywords = SettingsTexts.Words("kw.rename"),
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function() DescribePreset("dateTaken")
                },
                New InfoSetting("rename-preset-underscores", CommanderText.T("mren.preset.underscores")) With {
                    .Description = CommanderText.T("row.rename.preset.hint"),
                    .HelpAnchor = "rename-preset-underscores",
                    .Keywords = SettingsTexts.Words("kw.rename"),
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function() DescribePreset("underscores")
                },
                New InfoSetting("rename-preset-lower", CommanderText.T("mren.preset.lower")) With {
                    .Description = CommanderText.T("row.rename.preset.hint"),
                    .HelpAnchor = "rename-preset-lower",
                    .Keywords = SettingsTexts.Words("kw.rename"),
                    .IsData = True,
                    .Value = Function() DescribePreset("lower")
                },
                New InfoSetting("rename-preset-parent", CommanderText.T("mren.preset.parent")) With {
                    .Description = CommanderText.T("row.rename.preset.hint"),
                    .HelpAnchor = "rename-preset-parent",
                    .Keywords = SettingsTexts.Words("kw.rename"),
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function() DescribePreset("parent")
                },
                New InfoSetting("rename-preset-product", CommanderText.T("mren.preset.product")) With {
                    .Description = CommanderText.T("row.rename.preset.hint"),
                    .HelpAnchor = "rename-preset-product",
                    .Keywords = SettingsTexts.Words("kw.rename"),
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function() DescribePreset("product")
                }
            }
        }

        Dim cyrFlipGrp As New SettingGroup("rename-presets-cyrflip", CommanderText.T("grp.rename.cyrflip")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("rename-cyrflip", CommanderText.T("row.rename.cyrflip")) With {
                    .Description = CommanderText.T("row.rename.cyrflip.hint"),
                    .HelpAnchor = "rename-cyrflip",
                    .Keywords = SettingsTexts.Words("kw.rename"),
                    .Key = KeyCyrFlip,
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetFlag(KeyCyrFlip, True),
                    .Write = Sub(v) context.Window.Invoke().SetOperationFlag(KeyCyrFlip, v),
                    .DefaultValue = Function() True
                },
                New InfoSetting("rename-cyrflip-status", CommanderText.T("row.rename.cyrflipStatus")) With {
                    .Description = CommanderText.T("row.rename.cyrflipStatus.hint"),
                    .HelpAnchor = "rename-cyrflip-status",
                    .Keywords = SettingsTexts.Words("kw.rename"),
                    .Value = Function() CyrFlipStatusText(context.Window.Invoke())
                }
            }
        }

        Return New SettingsPage With {.Groups = {presetsGrp, cyrFlipGrp}}
    End Function

    Public Shared Function DescribePreset(presetId As String) As String
        Dim o = MultiRename.Preset(presetId)
        Dim parts As New List(Of String)()
        If o.NameMask <> "[N]" Then
            parts.Add(If(o.CounterWidth > 1, o.NameMask & " (" & New String("0"c, Math.Max(1, o.CounterWidth - 1)) & "1)", o.NameMask))
        End If
        If o.ExtMask <> "[E]" Then parts.Add("." & o.ExtMask)
        If o.Find.Length > 0 Then parts.Add("""" & o.Find & """ -> """ & o.Replace & """")
        If o.CaseMode <> RenameCase.Keep Then parts.Add(CommanderText.T("mren.case." & o.CaseMode.ToString()))
        Return String.Join(", ", parts)
    End Function

    Private Shared Function CyrFlipStatusText(window As CommanderWindow) As String
        Dim owner = window?.FoundProgramByKey("cyrflip")
        Return CommanderText.T(If(owner IsNot Nothing AndAlso owner.Installed, "row.rename.cyrflip.found", "row.rename.cyrflip.missing"))
    End Function

End Class
