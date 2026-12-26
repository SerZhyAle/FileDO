Option Strict On
Option Explicit On
Option Infer On

Imports Sza.UiKit.Model

' Settings > Programs > Archives (FILEDO-0457): how archives open, pack and unpack, which kinds go to 7-Zip
' and which to FMS_Win, and the temporary copies. There is no password row: none is ever kept.
Public NotInheritable Class SettingsPageArchives

    Public Const PageId As String = "archives"

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        Return New SettingsPage With {.Groups = {
            Group("archives-open", "grp.arc.open",
                Flag(context, "archive-enter", "row.arc.enter", ArchiveOptions.OpenOnEnterSetting,
                     Function(w) w.ArchivesOpenOnEnter, Sub(w, v) w.SetOperationFlag(ArchiveOptions.OpenOnEnterSetting, v)),
                Flag(context, "archive-temp-delete", "row.arc.tempDelete", ArchiveOptions.DeleteCopiesSetting,
                     Function(w) w.ArchivesDeleteCopies, Sub(w, v) w.SetArchiveDeleteCopies(v))),
            Group("archives-pack", "grp.arc.pack",
                New ChoiceSetting("archive-pack-format", CommanderText.T("row.arc.packTo")) With {
                    .Description = CommanderText.T("row.arc.packTo.hint"),
                    .HelpAnchor = "archive-pack-format",
                    .Keywords = SettingsTexts.Words("kw.archives"),
                    .Key = ArchiveOptions.PackFormatSetting,
                    .Choices = Function() SettingsPageFontList.Items("arc.packTo.", ArchiveOptions.PackAuto, ArchiveOptions.PackZip),
                    .Read = Function() context.Window.Invoke().ArchivePackFormat,
                    .Write = Sub(v) context.Window.Invoke().SetOperationText(ArchiveOptions.PackFormatSetting, v),
                    .DefaultValue = Function() ArchiveOptions.PackAuto
                },
                Flag(context, "archive-unpack-folder", "row.arc.unpackFolder", ArchiveOptions.UnpackFolderSetting,
                     Function(w) w.ArchivesUnpackFolder, Sub(w, v) w.SetOperationFlag(ArchiveOptions.UnpackFolderSetting, v)),
                Flag(context, "archive-background", "row.arc.background", ArchiveOptions.BackgroundSetting,
                     Function(w) w.ArchivesInBackground, Sub(w, v) w.SetOperationFlag(ArchiveOptions.BackgroundSetting, v))),
            Group("archives-kinds", "grp.arc.kinds",
                Kinds(context, "archive-kinds-7zip", "row.arc.kinds7zip", Places.SevenZipKindsSetting, Places.DefaultSevenZipKinds,
                      Function() Places.SevenZipKinds),
                Kinds(context, "archive-kinds-fms", "row.arc.kindsFms", Places.FmsKindsSetting, Places.DefaultFmsKinds,
                      Function() Places.FmsKinds))}}
    End Function

    Private Shared Function Flag(context As SettingsContext, id As String, key As String, setting As String,
                                 read As Func(Of CommanderWindow, Boolean),
                                 write As Action(Of CommanderWindow, Boolean)) As SettingBase
        Return New BoolSetting(id, CommanderText.T(key)) With {
            .Description = CommanderText.T(key & ".hint"),
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words("kw.archives"),
            .Key = setting,
            .Read = Function() read(context.Window.Invoke()),
            .Write = Sub(v) write(context.Window.Invoke(), v),
            .DefaultValue = Function() True
        }
    End Function

    Private Shared Function Kinds(context As SettingsContext, id As String, key As String, setting As String,
                                  usual As String(), current As Func(Of String())) As SettingBase
        Return New TextSetting(id, CommanderText.T(key)) With {
            .Description = CommanderText.T(key & ".hint"),
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words("kw.archives"),
            .Read = Function() String.Join(" ", current()),
            .Write = Sub(v) context.Window.Invoke().SetArchiveKinds(setting, v),
            .DefaultValue = Function() String.Join(" ", usual)
        }
    End Function

    Private Shared Function Group(id As String, captionKey As String, ParamArray rows As SettingBase()) As SettingGroup
        Return New SettingGroup(id, CommanderText.T(captionKey)) With {.InitiallyOpen = True, .Flow = GroupFlow.OneColumn, .Rows = rows}
    End Function

End Class
