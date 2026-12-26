Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports Sza.UiKit.Model

' Find and sort > Sort to (FILEDO-0722): FMS_Win's ten destinations, read only, and whether the cursor
' goes to the next file after a move. FMS_Win's settings are never written.
Public NotInheritable Class SettingsPageSortTo

    Public Const KeyNextFile As String = "sortto.nextFile"

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        ' FMS_Win rewrites its destinations while it runs; the folders are checked off the window's thread.
        context.Window.Invoke().RefreshSortBar()

        ' Literal ids: packaging\write-site-settings.ps1 reads the rows from this source.
        Dim destinationGrp As New SettingGroup("sortto-destinations", CommanderText.T("grp.sortto.destinations")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                SlotRow(context, "sortto-dest-1", "1"),
                SlotRow(context, "sortto-dest-2", "2"),
                SlotRow(context, "sortto-dest-3", "3"),
                SlotRow(context, "sortto-dest-4", "4"),
                SlotRow(context, "sortto-dest-5", "5"),
                SlotRow(context, "sortto-dest-6", "6"),
                SlotRow(context, "sortto-dest-7", "7"),
                SlotRow(context, "sortto-dest-8", "8"),
                SlotRow(context, "sortto-dest-9", "9"),
                SlotRow(context, "sortto-dest-0", "0")
            }
        }

        Dim afterGrp As New SettingGroup("sortto-after", CommanderText.T("grp.sortto.after")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("sortto-next", CommanderText.T("row.sortto.nextFile")) With {
                    .Description = CommanderText.T("row.sortto.nextFile.hint"),
                    .HelpAnchor = "sortto-next",
                    .Keywords = SettingsTexts.Words("kw.sortto"),
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetFlag(KeyNextFile, True),
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 w.Store.SharedPart.SetFlag(KeyNextFile, v)
                                 w.Store.SharedPart.Save()
                             End Sub,
                    .DefaultValue = Function() True
                }
            }
        }

        Return New SettingsPage With {.Groups = {destinationGrp, afterGrp}}
    End Function

    Private Shared Function SlotRow(context As SettingsContext, id As String, digit As String) As InfoSetting
        Return New InfoSetting(id, Format("row.sortto.slot", digit)) With {
            .Description = CommanderText.T("row.sortto.slot.hint"),
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words("kw.sortto"),
            .IsData = True,
            .LtrValue = True,
            .Value = Function() SlotText(context.Window.Invoke(), digit)
        }
    End Function

    Private Shared Function Format(key As String, word As String) As String
        Return String.Format(CultureInfo.CurrentCulture, CommanderText.T(key), word)
    End Function

    Private Shared Function SlotText(window As CommanderWindow, digit As String) As String
        Dim entry = window.SortSlots.FirstOrDefault(Function(s) s.Digit.ToString(CultureInfo.InvariantCulture) = digit)
        If entry Is Nothing OrElse entry.Folder.Length = 0 Then Return CommanderText.T("sortto.empty")
        If entry.Available Then Return entry.Folder
        Return entry.Folder & " (" & CommanderText.T("sortto.missing") & ")"
    End Function

End Class
