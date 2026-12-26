Option Strict On
Option Explicit On
Option Infer On

Imports Sza.UiKit.Model

' Find and sort > Compare and sync (FILEDO-0724): default compare mode (content by default,
' optional quick size-and-date), optional subfolders, and read-only Recycle Bin policy.
Public NotInheritable Class SettingsPageCompareSync

    Public Const KeyMode As String = "sync.compareMode"
    Public Const ModeContent As String = "content"
    Public Const ModeQuick As String = "quick"
    Public Const KeyRecurse As String = "sync.includeSubfolders"

    Public Shared Function IsQuickDefault(store As SettingsStore) As Boolean
        Return String.Equals(store?.SharedPart?.GetString(KeyMode, ModeContent), ModeQuick, StringComparison.OrdinalIgnoreCase)
    End Function

    Public Shared Function RecurseDefault(store As SettingsStore) As Boolean
        Return If(store?.SharedPart?.GetFlag(KeyRecurse, False), False)
    End Function

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        ' Literal ids: packaging\write-site-settings.ps1 reads the rows from this source.
        Dim compareGrp As New SettingGroup("sync-compare", CommanderText.T("grp.sync.compare")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("sync-mode", CommanderText.T("row.sync.mode")) With {
                    .Description = CommanderText.T("row.sync.mode.hint"),
                    .HelpAnchor = "sync-mode",
                    .Keywords = SettingsTexts.Words("kw.sync"),
                    .Key = KeyMode,
                    .Choices = Function() SettingsPageFontList.Items("sync.mode.", ModeContent, ModeQuick),
                    .Read = Function() If(IsQuickDefault(context.Window.Invoke().Store), ModeQuick, ModeContent),
                    .Write = Sub(v) context.Window.Invoke().SetOperationText(KeyMode, If(String.Equals(v, ModeQuick, StringComparison.OrdinalIgnoreCase), ModeQuick, ModeContent)),
                    .DefaultValue = Function() "content"
                },
                New BoolSetting("sync-recurse", CommanderText.T("row.sync.recurse")) With {
                    .Description = CommanderText.T("row.sync.recurse.hint"),
                    .HelpAnchor = "sync-recurse",
                    .Keywords = SettingsTexts.Words("kw.sync"),
                    .Key = KeyRecurse,
                    .Read = Function() RecurseDefault(context.Window.Invoke().Store),
                    .Write = Sub(v) context.Window.Invoke().SetOperationFlag(KeyRecurse, v),
                    .DefaultValue = Function() False
                }
            }
        }

        Dim safetyGrp As New SettingGroup("sync-safety", CommanderText.T("grp.sync.safety")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("sync-recycle-bin", CommanderText.T("row.sync.recycleBin")) With {
                    .Description = CommanderText.T("row.sync.recycleBin.hint"),
                    .HelpAnchor = "sync-recycle-bin",
                    .Keywords = SettingsTexts.Words("kw.sync"),
                    .Value = Function() CommanderText.T("row.sync.recycleBin.always")
                }
            }
        }

        Return New SettingsPage With {.Groups = {compareGrp, safetyGrp}}
    End Function

End Class
