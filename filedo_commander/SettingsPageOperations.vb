Option Strict On
Option Explicit On
Option Infer On

Imports Sza.UiKit.Model

' The two pages of the Operations group (FILEDO-0469): copy, move and delete; questions before acting.
' Every row writes at once. FileDO's wipe confirmation word has no row: it cannot be turned off.
Public NotInheritable Class SettingsPageOperations

    Public Shared Function BuildCopyMoveDelete(context As SettingsContext) As SettingsPage
        Return New SettingsPage With {.Groups = {
            Group("ops-delete", "grp.ops.delete",
                Flag(context, "recycle", "row.ops.recycle", CommanderWindow.RecycleSetting, True, "kw.delete", "row.ops.recycle.hint")),
            Group("ops-copy", "grp.ops.copy",
                New ChoiceSetting("copy-way", CommanderText.T("row.ops.way")) With {
                    .HelpAnchor = "copy-way",
                    .Keywords = SettingsTexts.Words("kw.copy"),
                    .Key = JobPlanner.WaySetting,
                    .Choices = Function() {CopyWay.Smart, CopyWay.Safe, CopyWay.Verified}.
                        Select(Function(w) New ChoiceItem(JobPlanner.WayWord(w), CommanderText.T("job.way." & JobPlanner.WayWord(w)))).ToArray(),
                    .Read = Function() JobPlanner.WayWord(JobPlanner.WayOf(SharedFile(context).GetString(JobPlanner.WaySetting))),
                    .Write = Sub(v) context.Window.Invoke().SetOperationText(JobPlanner.WaySetting, v),
                    .DefaultValue = Function() "smart"
                },
                Flag(context, "keep-folder-dates", "row.ops.folderDates", CommanderWindow.FolderDatesSetting, True, "kw.copy", "row.ops.folderDates.hint"),
                Flag(context, "low-priority", "row.ops.lowPriority", CommanderWindow.LowPrioritySetting, False, "kw.copy", "row.ops.lowPriority.hint"),
                New ChoiceSetting("enter-does", CommanderText.T("row.ops.enter")) With {
                    .Description = CommanderText.T("row.ops.enter.hint"),
                    .HelpAnchor = "enter-does",
                    .Keywords = SettingsTexts.Words("kw.copy"),
                    .Key = JobSettings.EnterSetting,
                    .Choices = Function() {New ChoiceItem("start", CommanderText.T("dlg.start")),
                                           New ChoiceItem("background", CommanderText.T("job.background")),
                                           New ChoiceItem("queue", CommanderText.T("job.queue"))},
                    .Read = Function() JobSettings.EnterWord(context.Window.Invoke().SavedEnter()),
                    .Write = Sub(v) context.Window.Invoke().SetOperationText(JobSettings.EnterSetting, v),
                    .DefaultValue = Function() "start"
                })}}
    End Function

    Public Shared Function BuildQuestions(context As SettingsContext) As SettingsPage
        Return New SettingsPage With {.Groups = {
            Group("ops-questions", "grp.ops.questions",
                Question(context, "ask-delete-for-good", "row.ask.deleteForGood", Questions.DeleteForGood, "row.ask.deleteForGood.hint"),
                Question(context, "ask-delete-folder", "row.ask.deleteFolder", Questions.DeleteFolder),
                Question(context, "ask-drag-move", "row.ask.dragMove", Questions.DragMove),
                Question(context, "ask-overwrite", "row.ask.overwrite", Questions.Overwrite))}}
    End Function

    Private Shared Function SharedFile(context As SettingsContext) As SettingsStore.SettingsFile
        Return context.Window.Invoke().Store.SharedPart
    End Function

    Private Shared Function Group(id As String, captionKey As String, ParamArray rows As SettingBase()) As SettingGroup
        Return New SettingGroup(id, CommanderText.T(captionKey)) With {.InitiallyOpen = True, .Flow = GroupFlow.OneColumn, .Rows = rows}
    End Function

    Private Shared Function Flag(context As SettingsContext, id As String, key As String, setting As String, shipped As Boolean,
                                 words As String, hint As String) As SettingBase
        Return New BoolSetting(id, CommanderText.T(key)) With {
            .Description = CommanderText.T(hint),
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words(words),
            .Key = setting,
            .Read = Function() SharedFile(context).GetFlag(setting, shipped),
            .Write = Sub(v) context.Window.Invoke().SetOperationFlag(setting, v),
            .DefaultValue = Function() shipped
        }
    End Function

    ' One kind of question: on means "ask" (no value), off writes "no" (module Questions).
    Private Shared Function Question(context As SettingsContext, id As String, key As String, setting As String,
                                     Optional hint As String = Nothing) As SettingBase
        Return New BoolSetting(id, CommanderText.T(key)) With {
            .Description = If(hint Is Nothing, Nothing, CommanderText.T(hint)),
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words("kw.ask"),
            .Key = setting,
            .Read = Function() Questions.Asks(SharedFile(context), setting),
            .Write = Sub(v) context.Window.Invoke().SetOperationText(setting, If(v, "", "no")),
            .DefaultValue = Function() True
        }
    End Function

End Class
