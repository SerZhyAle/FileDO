Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' The pages of the Programs group (FILEDO-0469, extended by FILEDO-0438): my programs (what the finder
' of FILEDO-0405 found, per-program show/hide switches and twin-function providers), open with (Enter on
' pictures and video, the programs of F3 and F4), and helper programs (compare, Everything, consoles).
' An unpinned program that was not found has no row; a pinned missing copy keeps its row so it can be
' cleared or replaced while its functions stay hidden everywhere.
Public NotInheritable Class SettingsPagePrograms

    Public Shared Function BuildMyPrograms(context As SettingsContext) As SettingsPage
        Dim w = context.Window.Invoke()
        Dim pinned = ProgramFinder.ReadPinned(w.Store.PcPart)
        Dim groups As New List(Of SettingGroup)()
        For Each item In w.FoundPrograms.Where(Function(f) f.Installed OrElse pinned.ContainsKey(f.Program.Key))
            Dim pinnedPath As String = Nothing
            pinned.TryGetValue(item.Program.Key, pinnedPath)
            groups.Add(ProgramGroup(context, item, pinnedPath))
        Next
        ' FILEDO-0445: the 7-Zip copy in use, when this PC has one; another 7z.exe may be chosen.
        Dim sevenZipCopy = SevenZip.Found
        If sevenZipCopy IsNot Nothing Then groups.Add(SevenZipGroup(context, sevenZipCopy))
        groups.Add(TwinsGroup(context))
        groups.Add(Group("programs-search", CommanderText.T("grp.programs.search"),
            New ActionSetting("programs-again", CommanderText.T("row.programs.again")) With {
                .HelpAnchor = "programs-again",
                .Keywords = SettingsTexts.Words("kw.programs"),
                .Commands = {
                    New KitCommand("programs-search-again", CommanderText.T("row.programs.again"),
                                   Function(ctx)
                                       context.Window.Invoke().SearchProgramsAgain(Sub() Reopen(context))
                                       Return Task.CompletedTask
                                   End Function)
                }
            }))
        Return New SettingsPage With {.Groups = groups.ToArray()}
    End Function

    Private Shared Function ProgramGroup(context As SettingsContext, item As FoundProgram, pinnedPath As String) As SettingGroup
        Dim key = item.Program.Key
        Dim name = item.Program.Name
        Dim isPinned = Not String.IsNullOrWhiteSpace(pinnedPath)
        Dim state As New List(Of String)()
        Dim used As String
        If item.Installed Then
            used = item.InUse.Path
            If item.InUse.Version.Length > 0 Then state.Add(Format("row.programs.version", item.InUse.Version))
            state.Add(CommanderText.T(If(item.InUse.Running, "row.programs.running", "row.programs.stopped")))
            Dim others = item.Copies.Where(Function(c) c IsNot item.InUse).Select(Function(c) c.Path).ToList()
            If others.Count > 0 Then state.Add(Format("row.programs.others", String.Join("; ", others)))
            state.Add(CommanderText.T("row.programs.other.hint"))
        Else
            used = If(pinnedPath, "")
            state.Add(CommanderText.T("row.programs.missing"))
        End If
        Dim rows As New List(Of SettingBase) From {
            New PathSetting("program-" & key, Format("row.programs.copy", name)) With {
                .Description = String.Join(". ", state),
                .HelpAnchor = "program-copy",
                .Keywords = SettingsTexts.Words("kw.programs"),
                .PathKind = PathKind.File,
                .MustExist = False,
                .Read = Function() used,
                .Write = Sub(v)
                             Dim nextPath = If(v, "").Trim()
                             If String.Equals(nextPath, used, StringComparison.OrdinalIgnoreCase) Then Return
                             Dim w = context.Window.Invoke()
                             w.PinProgram(key, nextPath)
                             w.SearchProgramsAgain(Sub() Reopen(context))
                         End Sub,
                .DefaultValue = Function() If(isPinned, "", used)
            },
            New BoolSetting("show-program-" & key, Format("row.programs.show", name)) With {
                .Description = CommanderText.T("row.programs.show.hint"),
                .HelpAnchor = "program-show",
                .Keywords = SettingsTexts.Words("kw.programs", "kw.twins"),
                .Key = ProgramFinder.ShowSettingPrefix & key,
                .Read = Function() context.Window.Invoke().IsProgramShown(key),
                .Write = Sub(v) context.Window.Invoke().SetProgramShown(key, v),
                .DefaultValue = Function() True
            }}
        If item.Installed AndAlso CommanderWindow.OwnSettingsArguments(item) IsNot Nothing Then
            rows.Add(New ActionSetting("settings-of-" & key, Format("row.programs.own", name)) With {
                .HelpAnchor = "program-settings",
                .Keywords = SettingsTexts.Words("kw.programs"),
                .Commands = {
                    New KitCommand("open-settings-of-" & key, Format("row.programs.own", name),
                                   Function(ctx)
                                       context.Window.Invoke().OpenOwnSettings(item)
                                       Return Task.CompletedTask
                                   End Function) With {.Glyph = "nav.open-external", .HideCaption = True}
                }
            })
        End If
        Return Group("programs-" & key, name, rows.ToArray())
    End Function

    Friend Shared Function TwinChoice(window As CommanderWindow, twinKey As String) As String
        Dim saved = If(window?.Store?.SharedPart?.GetString(ProgramFinder.TwinSettingPrefix & twinKey, ""), "").Trim().ToLowerInvariant()
        Return If(saved = "cyrflip", "cyrflip", "fms")
    End Function

    Private Shared Function TwinsGroup(context As SettingsContext) As SettingGroup
        Return Group("programs-twins", CommanderText.T("grp.programs.twins"),
            New ChoiceSetting("twin-picture-sheet", CommanderText.T("row.programs.twin.sheet")) With {
                .Description = CommanderText.T("row.programs.twin.hint"),
                .HelpAnchor = "twin-picture-sheet",
                .Keywords = SettingsTexts.Words("kw.programs", "kw.twins"),
                .Key = ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet,
                .Choices = Function() SettingsPageFontList.Items("twin.provider.", "fms", "cyrflip"),
                .Read = Function() TwinChoice(context.Window.Invoke(), ProgramFinder.TwinSheet),
                .Write = Sub(v) context.Window.Invoke().SetOperationText(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, If(v = "cyrflip", "cyrflip", "fms")),
                .DefaultValue = Function() "fms"
            },
            New ChoiceSetting("twin-picture-compare", CommanderText.T("row.programs.twin.compare")) With {
                .Description = CommanderText.T("row.programs.twin.hint"),
                .HelpAnchor = "twin-picture-compare",
                .Keywords = SettingsTexts.Words("kw.programs", "kw.twins"),
                .Key = ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinCompare,
                .Choices = Function() SettingsPageFontList.Items("twin.provider.", "fms", "cyrflip"),
                .Read = Function() TwinChoice(context.Window.Invoke(), ProgramFinder.TwinCompare),
                .Write = Sub(v) context.Window.Invoke().SetOperationText(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinCompare, If(v = "cyrflip", "cyrflip", "fms")),
                .DefaultValue = Function() "fms"
            })
    End Function

    Private Shared Function SevenZipGroup(context As SettingsContext, copy As SevenZipCopy) As SettingGroup
        Dim used = copy.Path
        Return Group("programs-7zip", "7-Zip",
            New PathSetting("program-7zip", Format("row.programs.copy", "7-Zip")) With {
                .Description = Format("arc.sevenZip.hint", copy.Version),
                .HelpAnchor = "program-copy",
                .Keywords = SettingsTexts.Words("kw.programs"),
                .PathKind = PathKind.File,
                .MustExist = False,
                .Read = Function() used,
                .Write = Sub(v)
                             If String.Equals(v, used, StringComparison.OrdinalIgnoreCase) Then Return
                             context.Window.Invoke().PinProgram(SevenZip.PinKey, v)
                             SevenZip.Pinned = v
                             SevenZip.Reset()
                             Reopen(context)
                         End Sub,
                .DefaultValue = Function() used
            })
    End Function

    ' The kit builds a page once, so a new search closes the window and opens the page again.
    Private Shared Sub Reopen(context As SettingsContext)
        Dim window = CommanderSettings.Current
        If window Is Nothing OrElse Not window.IsVisible OrElse window.CurrentPageId <> "my-programs" Then Return
        CommanderSettings.Open(context.Window.Invoke(), "my-programs")
    End Sub

    Public Shared Function BuildOpenWith(context As SettingsContext) As SettingsPage
        Return New SettingsPage With {.Groups = {
            Group("open-enter", CommanderText.T("grp.open.enter"),
                New ChoiceSetting("open-media", CommanderText.T("row.open.media")) With {
                    .Description = CommanderText.T("row.open.media.hint"),
                    .HelpAnchor = "open-media",
                    .Keywords = SettingsTexts.Words("kw.openWith"),
                    .Key = CommanderWindow.MediaOpenSetting,
                    .Choices = Function() SettingsPageFontList.Items("open.media.", "fms", "windows"),
                    .Read = Function() If(context.Window.Invoke().MediaOpensInFms, "fms", "windows"),
                    .Write = Sub(v) context.Window.Invoke().SetOperationText(CommanderWindow.MediaOpenSetting, v),
                    .DefaultValue = Function() "fms"
                }),
            Group("open-keys", CommanderText.T("grp.open.keys"),
                ProgramPath(context, "open-viewer", "row.open.viewer", CommanderWindow.ViewerSetting),
                ProgramPath(context, "open-editor", "row.open.editor", Questions.EditorSetting)),
            Group("openwith-kinds", CommanderText.T("grp.openwith.kinds"),
                ProgramPath(context, "openwith-pictures", "row.openwith.pictures", "openwith.pictures"),
                ProgramPath(context, "openwith-video", "row.openwith.video", "openwith.video"),
                ProgramPath(context, "openwith-audio", "row.openwith.audio", "openwith.audio"),
                ProgramPath(context, "openwith-documents", "row.openwith.documents", "openwith.documents"),
                ProgramPath(context, "openwith-archives", "row.openwith.archives", "openwith.archives")),
            Group("openwith-second", CommanderText.T("grp.openwith.second"),
                ProgramPath(context, "open-viewer2", "row.openwith.viewer2", PanelOptions.SecondViewerSetting, refreshPanel:=True),
                ProgramPath(context, "open-editor2", "row.openwith.editor2", PanelOptions.SecondEditorSetting, refreshPanel:=True))}}
    End Function

    Public Shared Function BuildHelperPrograms(context As SettingsContext) As SettingsPage
        Return New SettingsPage With {.Groups = {
            Group("helpers-programs", CommanderText.T("grp.helpers.programs"),
                PcProgramPath(context, "helper-compare", "row.helpers.compare", CommanderWindow.CompareHelperSetting),
                PcProgramPath(context, "helper-everything", "row.helpers.everything", CommanderWindow.EverythingSetting)),
            Group("helpers-console", CommanderText.T("grp.helpers.console"),
                New ChoiceSetting("helper-console", CommanderText.T("row.helpers.console")) With {
                    .Description = CommanderText.T("row.helpers.console.hint"),
                    .HelpAnchor = "helper-console",
                    .Keywords = SettingsTexts.Words("kw.helpers"),
                    .Key = CommanderWindow.ConsoleHelperSetting,
                    .Choices = Function() SettingsPageFontList.Items("helpers.console.", "cmd", "wt", "powershell", "pwsh"),
                    .Read = Function() CommanderWindow.ConsoleChoice(context.Window.Invoke().Store, False),
                    .Write = Sub(v) context.Window.Invoke().SetOperationText(CommanderWindow.ConsoleHelperSetting, v),
                    .DefaultValue = Function() "cmd"
                },
                New ChoiceSetting("helper-powershell", CommanderText.T("row.helpers.powershell")) With {
                    .Description = CommanderText.T("row.helpers.powershell.hint"),
                    .HelpAnchor = "helper-powershell",
                    .Keywords = SettingsTexts.Words("kw.helpers"),
                    .Key = CommanderWindow.PowerShellHelperSetting,
                    .Choices = Function() SettingsPageFontList.Items("helpers.console.", "powershell", "pwsh", "wt"),
                    .Read = Function() CommanderWindow.ConsoleChoice(context.Window.Invoke().Store, True),
                    .Write = Sub(v) context.Window.Invoke().SetOperationText(CommanderWindow.PowerShellHelperSetting, v),
                    .DefaultValue = Function() "powershell"
                })}}
    End Function

    Private Shared Function PcProgramPath(context As SettingsContext, id As String, key As String, setting As String) As SettingBase
        Return New PathSetting(id, CommanderText.T(key)) With {
            .Description = CommanderText.T(key & ".hint"),
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words("kw.helpers"),
            .Key = setting,
            .PathKind = PathKind.File,
            .MustExist = False,
            .Read = Function() context.Window.Invoke().Store.PcPart.GetString(setting, ""),
            .Write = Sub(v)
                         Dim pc = context.Window.Invoke().Store.PcPart
                         Dim clean = If(v, "").Trim()
                         pc.SetString(setting, If(clean.Length = 0, Nothing, clean))
                         Try
                             pc.Save()
                         Catch
                         End Try
                     End Sub,
            .DefaultValue = Function() ""
        }
    End Function

    Private Shared Function ProgramPath(context As SettingsContext, id As String, key As String, setting As String,
                                        Optional refreshPanel As Boolean = False) As SettingBase
        Return New PathSetting(id, CommanderText.T(key)) With {
            .Description = CommanderText.T(key & ".hint"),
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words("kw.openWith"),
            .Key = setting,
            .PathKind = PathKind.File,
            .Read = Function() context.Window.Invoke().Store.SharedPart.GetString(setting, ""),
            .Write = Sub(v)
                         Dim w = context.Window.Invoke()
                         If refreshPanel Then
                             w.SetPanelText(setting, If(v, ""))
                         Else
                             w.SetOperationText(setting, v)
                         End If
                     End Sub,
            .DefaultValue = Function() ""
        }
    End Function

    Private Shared Function Group(id As String, caption As String, ParamArray rows As SettingBase()) As SettingGroup
        Return New SettingGroup(id, caption) With {.InitiallyOpen = True, .Flow = GroupFlow.OneColumn, .Rows = rows}
    End Function

    Private Shared Function Format(key As String, value As String) As String
        Return String.Format(CultureInfo.CurrentCulture, CommanderText.T(key), value)
    End Function

End Class
