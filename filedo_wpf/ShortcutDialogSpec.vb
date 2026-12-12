Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Threading.Tasks
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' Desktop shortcut creator dialog on Sza.UiKit EditorDialog (ports filedo_win_vb/ShortcutDialog).
Public Module ShortcutDialogSpec

    Public Function Build(dict As Dictionary(Of String, String), arguments As IList(Of String), exe As String, wipes As Boolean) As EditorDialog
        Dim args = If(arguments, New List(Of String)())
        Dim target = If(exe, "")
        Dim sourceFolder = Path.GetDirectoryName(CliRunner.LocateCLI())
        Dim working = CliRunner.GetAppDataDir()

        Dim draft As New DraftValues()
        draft.SetValue("name", ShortcutWriter.DefaultName(args))
        draft.SetValue("pause", True)

        Dim rows As New List(Of SettingBase) From {
            New TextSetting("name", T(dict, "shortcut_name")) With {
                .MaxLength = 100,
                .Read = Function() ShortcutWriter.DefaultName(args),
                .Write = Sub(v)
                         End Sub
            },
            New BoolSetting("pause", T(dict, "shortcut_pause")) With {
                .Read = Function() True,
                .Write = Sub(v)
                         End Sub
            },
            New InfoSetting("preview", "") With {
                .Monospace = True,
                .LtrValue = True,
                .Value = Function()
                             Dim keepOpen = If(draft.IsChanged("pause"), draft.[Get](Of Boolean)("pause"), True)
                             Return Localization.Format(T(dict, "shortcut_preview"),
                                                        "filedo.exe " & ArgQuoting.JoinArgs(ShortcutWriter.SavedArgs(args, keepOpen)))
                         End Function
            }
        }

        If wipes Then
            Dim wipeTarget = If(args.Count > 0, args(0), "")
            For i = 1 To args.Count - 1
                If WipeSafety.IsWipeAlias(args(i)) Then
                    wipeTarget = args(i - 1)
                    Exit For
                End If
            Next
            rows.Add(New InfoSetting("wipe-warning", "") With {
                .Tone = Function() Tone.Danger,
                .Value = Function() Localization.Format(T(dict, "shortcut_wipe"), wipeTarget)
            })
        End If

        Dim createdPath = ""
        Dim saveFn As Func(Of DraftValues, Threading.CancellationToken, Task(Of DraftResult)) =
            Function(vals, ct)
                Dim rawName = If(vals.[Get](Of String)("name"), "")
                If String.IsNullOrWhiteSpace(rawName) Then
                    Return Task.FromResult(DraftResult.Refused(T(dict, "shortcut_need_name"), "name"))
                End If
                Dim desktop = Environment.GetFolderPath(Environment.SpecialFolder.Desktop)
                If Not Directory.Exists(desktop) Then
                    Return Task.FromResult(DraftResult.Refused(T(dict, "shortcut_no_desktop"), "name"))
                End If
                Dim clean = ShortcutWriter.CleanName(rawName)
                Dim keepOpen = If(vals.IsChanged("pause"), vals.[Get](Of Boolean)("pause"), True)
                Dim iconCandidate = If(String.IsNullOrEmpty(sourceFolder), "", Path.Combine(sourceFolder, "FileDO.ico"))
                Dim icon = If(iconCandidate <> "" AndAlso File.Exists(iconCandidate), iconCandidate, target)
                Try
                    createdPath = ShortcutWriter.Create(desktop, clean, target,
                                                        ArgQuoting.JoinArgs(ShortcutWriter.SavedArgs(args, keepOpen)), working, icon)
                    Return Task.FromResult(DraftResult.Applied)
                Catch ex As Exception
                    ShellLog.Write("create desktop shortcut", ex)
                    Dim msg = T(dict, If(TypeOf ex Is IOException, "shortcut_collision", "shortcut_failed"))
                    Return Task.FromResult(DraftResult.Refused(msg, "name"))
                End Try
            End Function

        Dim dlg As New EditorDialog("shortcut-dialog", T(dict, "shortcut_title"),
                                    {New SettingGroup("shortcut-group", T(dict, "shortcut_title")) With {
                                        .Collapsible = False,
                                        .InitiallyOpen = True,
                                        .Flow = GroupFlow.OneColumn,
                                        .Rows = rows.ToArray()
                                    }},
                                    saveFn) With {
            .Width = DialogWidth.Medium,
            .Draft = draft,
            .SaveCaption = T(dict, "shortcut_create"),
            .InitialFocus = "name",
            .Validate = Function(vals)
                            If String.IsNullOrWhiteSpace(vals.[Get](Of String)("name")) Then
                                Return DraftResult.Refused(T(dict, "shortcut_need_name"), "name")
                            End If
                            Return DraftResult.Applied
                        End Function
        }
        Return dlg
    End Function

    Public Sub ShowFor(ownerHandle As IntPtr, line As String, wipes As Boolean)
        Dim args As List(Of String) = Nothing
        Dim reason = ShortcutWriter.ParseLine(line, args)
        If reason <> "" Then
            WpfShellDialogs.Notice(ownerHandle, Localization.T("shortcut_title"), Localization.T(reason))
            Return
        End If
        Dim exe = ShortcutWriter.ResolveExe()
        If exe = "" Then
            WpfShellDialogs.Notice(ownerHandle, Localization.T("shortcut_title"), Localization.T("shortcut_no_exe"))
            Return
        End If
        Dim dict = Localization.GetDict(ShellSettings.Language())
        Dim spec = Build(dict, args, exe, wipes)
        Dim outcome = KitDialogs.Show(ownerHandle, spec)
        If outcome IsNot Nothing AndAlso outcome.IsAffirmative Then
            Dim name = ShortcutWriter.CleanName(outcome.Values?.[Get](Of String)("name"))
            Dim desktop = Environment.GetFolderPath(Environment.SpecialFolder.Desktop)
            Dim candidate = Path.Combine(desktop, name & ".lnk")
            Dim body = Localization.Format(Localization.T("shortcut_success"), Path.GetFileName(candidate)) &
                       Environment.NewLine & Localization.T("shortcut_uninstall")
            If WpfShellDialogs.Ask(ownerHandle, "shortcut-created", Localization.T("shortcut_title"), body,
                                   New String() {Localization.T("shortcut_show"), Localization.T("shell_btn_close")},
                                   1, 1, -1, New String() {"nav.open-external", "action.cancel"}) = 0 Then
                Try
                    If File.Exists(candidate) Then
                        Process.Start(New ProcessStartInfo("explorer.exe", "/select," & ArgQuoting.EscapeArg(candidate)) With {.UseShellExecute = True})
                    End If
                Catch ex As Exception
                    ShellLog.Write("show desktop shortcut", ex)
                    WpfShellDialogs.Notice(ownerHandle, Localization.T("shortcut_title"), Localization.T("shortcut_show_failed"))
                End Try
            End If
        End If
    End Sub

    Private Function T(dict As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(key, v) Then Return v
        Return Localization.T(key)
    End Function

End Module
