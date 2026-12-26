Option Strict On
Option Explicit On
Option Infer On

Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' WPF question, notice, problem, and destructive-confirmation builders on Sza.UiKit QuestionDialog / KitDialogs.
' Ports filedo_win_vb/ShellDialog.vb and DestructiveDialogs.
Public Module WpfShellDialogs

    Public Function BuildQuestion(id As String, title As String, text As String, choices As String(),
                                  cancelAt As Integer, Optional defaultAt As Integer = -1,
                                  Optional dangerAt As Integer = -1, Optional glyphs As String() = Nothing) As QuestionDialog
        Dim items = If(choices, Array.Empty(Of String)())
        Dim effectiveCancel = If(cancelAt >= 0 AndAlso cancelAt < items.Length, cancelAt, items.Length - 1)
        Dim effectiveDefault = If(defaultAt >= 0 AndAlso defaultAt < items.Length, defaultAt, effectiveCancel)
        If dangerAt >= 0 AndAlso dangerAt < items.Length Then
            ' Destructive confirmations never default to the destructive answer.
            effectiveDefault = effectiveCancel
        End If

        Dim answers As New List(Of DialogAnswer)(items.Length)
        For i = 0 To items.Length - 1
            Dim role As AnswerRole
            Dim glyphId As String = Nothing
            If items.Length = 1 Then
                role = AnswerRole.Cancel
                glyphId = "nav.close"
            ElseIf i = dangerAt Then
                role = AnswerRole.Destructive
                glyphId = If(glyphs IsNot Nothing AndAlso i < glyphs.Length, glyphs(i), Nothing)
            ElseIf i = effectiveCancel Then
                role = AnswerRole.Cancel
                glyphId = "action.cancel"
            ElseIf i = effectiveDefault Then
                role = AnswerRole.Affirmative
                glyphId = If(glyphs IsNot Nothing AndAlso i < glyphs.Length, glyphs(i), "action.confirm")
            Else
                role = AnswerRole.Other
                glyphId = If(glyphs IsNot Nothing AndAlso i < glyphs.Length, glyphs(i), Nothing)
            End If

            answers.Add(New DialogAnswer("ans-" & i.ToString(), items(i), role) With {
                .Glyph = glyphId,
                .IsDefault = (i = effectiveDefault)
            })
        Next

        Return New QuestionDialog(id, title, text) With {
            .Severity = If(dangerAt >= 0, Tone.Warning, Tone.Info),
            .Width = DialogWidth.Medium,
            .Answers = answers.ToArray()
        }
    End Function

    Public Function BuildDestructive(id As String, title As String, text As String, choices As String(),
                                     safeAt As Integer, dangerAt As Integer,
                                     Optional glyphs As String() = Nothing) As QuestionDialog
        Return BuildQuestion(id, title, text, choices, safeAt, safeAt, dangerAt, glyphs)
    End Function

    Public Function Ask(ownerHandle As IntPtr, spec As QuestionDialog) As Integer
        If spec Is Nothing Then Return -1
        Dim outcome = KitDialogs.Show(ownerHandle, spec)
        If outcome Is Nothing OrElse String.IsNullOrEmpty(outcome.AnswerId) Then
            Return CancelIndexOf(spec)
        End If
        If outcome.AnswerId.StartsWith("ans-", StringComparison.Ordinal) Then
            Dim idx As Integer
            If Integer.TryParse(outcome.AnswerId.Substring(4), idx) Then Return idx
        End If
        Return CancelIndexOf(spec)
    End Function

    Public Function Ask(ownerHandle As IntPtr, id As String, title As String, text As String, choices As String(),
                        cancelAt As Integer, Optional defaultAt As Integer = -1,
                        Optional dangerAt As Integer = -1, Optional glyphs As String() = Nothing) As Integer
        Return Ask(ownerHandle, BuildQuestion(id, title, text, choices, cancelAt, defaultAt, dangerAt, glyphs))
    End Function

    Public Sub Notice(ownerHandle As IntPtr, title As String, text As String)
        Ask(ownerHandle, "notice", title, text, New String() {Localization.T("shell_btn_close")}, 0)
    End Sub

    ' FILEDO-0512: the Store build's one-time notice that FileDO Commander is installed. Open is the
    ' default answer; Close keeps the window as it is. A notice, not a question: nothing is changed.
    Public Function CommanderNotice(d As Dictionary(Of String, String)) As QuestionDialog
        Dim t = Function(key As String) If(d IsNot Nothing AndAlso d.ContainsKey(key), d(key), Localization.T(key))
        Return BuildQuestion("commander-notice", t("shell_commander_notice_title"),
                             Localization.Multiline(t("shell_commander_notice")),
                             New String() {t("shell_btn_commander_open"), t("shell_btn_close")}, 1, 0,
                             glyphs:=New String() {"nav.open-external", Nothing})
    End Function

    Public Function Problem(ownerHandle As IntPtr, text As String, Optional actionText As String = Nothing,
                            Optional offerLogs As Boolean = True, Optional actionGlyph As String = Nothing) As Boolean
        Dim choices As New List(Of String)()
        Dim glyphs As New List(Of String)()
        If Not String.IsNullOrEmpty(actionText) Then
            choices.Add(actionText)
            glyphs.Add(If(actionGlyph, "action.confirm"))
        End If
        Dim logsAt = -1
        If offerLogs Then
            logsAt = choices.Count
            choices.Add(Localization.T("shell_btn_send_logs"))
            glyphs.Add("action.email")
        End If
        choices.Add(Localization.T("shell_btn_close"))
        glyphs.Add("action.cancel")
        Dim closeAt = choices.Count - 1

        Dim body = If(text, "")
        If offerLogs Then
            body &= Environment.NewLine & Environment.NewLine & Localization.T("shell_problem_logged")
        End If

        Dim spec = BuildQuestion("problem", Localization.T("shell_problem_title"), body,
                                 choices.ToArray(), closeAt,
                                 If(String.IsNullOrEmpty(actionText), closeAt, 0), -1, glyphs.ToArray())
        spec.Severity = Tone.Danger
        Dim pick = Ask(ownerHandle, spec)
        If logsAt >= 0 AndAlso pick = logsAt Then
            LogSender.Run(ownerHandle)
            Return False
        End If
        Return (Not String.IsNullOrEmpty(actionText)) AndAlso pick = 0
    End Function

    Private Function CancelIndexOf(spec As QuestionDialog) As Integer
        If spec.Answers Is Nothing Then Return 0
        For i = 0 To spec.Answers.Length - 1
            If spec.Answers(i).Role = AnswerRole.Cancel Then Return i
        Next
        Return Math.Max(0, spec.Answers.Length - 1)
    End Function

End Module

Public Module DestructiveDialogs

    Private Function T(d As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        If d IsNot Nothing AndAlso d.TryGetValue(key, v) Then Return v
        Return Localization.T(key)
    End Function

    Private Function TM(d As Dictionary(Of String, String), key As String) As String
        Return Localization.Multiline(T(d, key))
    End Function

    Public Function CleanTestFiles(d As Dictionary(Of String, String), target As String) As QuestionDialog
        Return WpfShellDialogs.BuildDestructive("clean", T(d, "shell_clean_confirm_title"),
                                                Localization.Format(TM(d, "shell_clean_confirm_fmt"), target),
                                                New String() {T(d, "shell_btn_clean_remove"), T(d, "shell_btn_cancel")},
                                                1, 0, New String() {"action.delete", "action.cancel"})
    End Function

    ' FILEDO-1238: the apply step of a prune, and the two changes to a saved preset.
    Public Function PruneFolder(d As Dictionary(Of String, String), folder As String, permanent As Boolean) As QuestionDialog
        Return WpfShellDialogs.BuildDestructive(If(permanent, "prune-permanent", "prune"), T(d, "shell_prune_confirm_title"),
                                                Localization.Format(TM(d, If(permanent, "shell_prune_confirm_permanent_fmt", "shell_prune_confirm_fmt")), folder),
                                                New String() {T(d, If(permanent, "shell_prune_btn_permanent", "shell_prune_btn_recycle")), T(d, "shell_btn_cancel")},
                                                1, 0, New String() {"action.delete", "action.cancel"})
    End Function

    Public Function ReplacePrunePreset(d As Dictionary(Of String, String), name As String) As QuestionDialog
        Return WpfShellDialogs.BuildDestructive("prune-preset-replace", T(d, "shell_prune_preset_save"),
                                                Localization.Format(T(d, "shell_prune_replace_fmt"), name),
                                                New String() {T(d, "shell_prune_preset_save"), T(d, "shell_btn_cancel")},
                                                1, 0, New String() {"action.save", "action.cancel"})
    End Function

    Public Function DeletePrunePreset(d As Dictionary(Of String, String), name As String) As QuestionDialog
        Return WpfShellDialogs.BuildDestructive("prune-preset-delete", T(d, "shell_prune_preset_delete"),
                                                Localization.Format(T(d, "shell_prune_delete_fmt"), name),
                                                New String() {T(d, "shell_prune_preset_delete"), T(d, "shell_btn_cancel")},
                                                1, 0, New String() {"action.delete", "action.cancel"})
    End Function

    Public Function LeftoverTestFiles(d As Dictionary(Of String, String), folder As String) As QuestionDialog
        Return WpfShellDialogs.BuildDestructive("leftover-test-files", T(d, "shell_leftover_title"),
                                                Localization.Format(T(d, "shell_leftover_fmt"), folder),
                                                New String() {T(d, "shell_btn_leftover_open"), T(d, "shell_btn_leftover_keep")},
                                                1, 0, New String() {"action.delete", "action.cancel"})
    End Function

    Public Function StopAndClose(d As Dictionary(Of String, String), runName As String) As QuestionDialog
        Return WpfShellDialogs.BuildDestructive("stop-and-close", T(d, "shell_close_running_title"),
                                                Localization.Format(TM(d, "shell_close_running"), runName),
                                                New String() {T(d, "shell_btn_stop_close"), T(d, "shell_btn_keep_running")},
                                                1, 0, New String() {"action.cancel", "action.cancel"})
    End Function

    Public Function EndRunNow(d As Dictionary(Of String, String), runName As String) As QuestionDialog
        Return WpfShellDialogs.BuildDestructive("end-run-now", T(d, "shell_close_running_title"),
                                                Localization.Format(TM(d, "shell_close_still_running"), runName),
                                                New String() {T(d, "shell_btn_end_now"), T(d, "shell_btn_keep_waiting")},
                                                1, 0, New String() {"action.cancel", "action.cancel"})
    End Function

    Public Function CloseDiskManagerBusy(d As Dictionary(Of String, String), names As String, background As Boolean) As QuestionDialog
        Dim choices As New List(Of String) From {T(d, "vd_mgr_btn_wait"), T(d, "vd_mgr_btn_stop_close")}
        Dim glyphs As New List(Of String) From {"action.cancel", "action.cancel"}
        If background Then
            choices.Add(T(d, "vd_mgr_btn_finish_bg"))
            glyphs.Add("nav.close")
        End If
        Return WpfShellDialogs.BuildDestructive(If(background, "disk-manager-busy", "disk-manager-busy-no-background"),
                                                T(d, "vd_mgr_close_running_title"),
                                                Localization.Format(TM(d, "vd_mgr_close_running_fmt"), names),
                                                choices.ToArray(), 0, 1, glyphs.ToArray())
    End Function

    ' FILEDO-0371: deleting where Windows keeps no Recycle Bin. The safe answer is the default.
    Public Function DeleteWithoutBin(d As Dictionary(Of String, String), why As String, what As String) As QuestionDialog
        Return WpfShellDialogs.BuildDestructive("delete-without-bin", T(d, "shell_nobin_title"),
                                                why & Environment.NewLine & Environment.NewLine & what,
                                                New String() {T(d, "shell_btn_delete_for_good"), T(d, "shell_btn_cancel")},
                                                1, 0, New String() {"action.delete", "action.cancel"})
    End Function

    ' A compare over two folders of which one keeps a Recycle Bin: the run works on one of them.
    Public Function DeleteOneSide(d As Dictionary(Of String, String), why As String, keptFolder As String,
                                  keptSide As String, goneSide As String) As QuestionDialog
        Dim text = why & Environment.NewLine & Environment.NewLine &
                   Localization.Format(TM(d, "shell_nobin_sides_fmt"), keptFolder)
        Return WpfShellDialogs.BuildDestructive("delete-one-side", T(d, "shell_nobin_title"), text,
                                                New String() {T(d, "shell_btn_" & keptSide & "_to_bin"),
                                                              T(d, "shell_btn_" & goneSide & "_for_good"),
                                                              T(d, "shell_btn_cancel")},
                                                2, 1, New String() {"action.confirm", "action.delete", "action.cancel"})
    End Function

    ' Files on drives of both kinds in one run: nothing is deleted.
    Public Function DeleteOnMixedDrives(d As Dictionary(Of String, String), lostRoot As String, keptRoot As String) As QuestionDialog
        Return WpfShellDialogs.BuildQuestion("delete-mixed-drives", T(d, "shell_nobin_title"),
                                             Localization.Format(TM(d, "shell_nobin_mixed_fmt"), lostRoot, keptRoot),
                                             New String() {T(d, "shell_btn_close")}, 0)
    End Function

    Public Function ForgetDisks(d As Dictionary(Of String, String), names As String) As QuestionDialog
        Return WpfShellDialogs.BuildDestructive("forget-disks", T(d, "vd_mgr_confirm_forget_title"),
                                                Localization.Format(TM(d, "vd_mgr_confirm_forget_fmt"), names),
                                                New String() {T(d, "vd_mgr_btn_remove"), T(d, "shell_btn_cancel")},
                                                1, 0, New String() {"action.remove", "action.cancel"})
    End Function

    Public Function UnmountDirtyRam(d As Dictionary(Of String, String), diskName As String, dirtyText As String) As QuestionDialog
        Return WpfShellDialogs.BuildDestructive("unmount-dirty-ram", T(d, "vd_mgr_confirm_unmount_title"),
                                                Localization.Format(TM(d, "vd_mgr_confirm_unmount_ram_fmt"), diskName, dirtyText),
                                                New String() {T(d, "vd_mgr_btn_unmount"), T(d, "shell_btn_cancel")},
                                                1, 0, New String() {"action.unmount-disk", "action.cancel"})
    End Function

    Public Function MountUnclean(d As Dictionary(Of String, String), diskName As String) As QuestionDialog
        Return WpfShellDialogs.BuildDestructive("mount-unclean", T(d, "vd_mgr_confirm_unclean_title"),
                                                Localization.Format(TM(d, "vd_mgr_confirm_unclean_fmt"), diskName),
                                                New String() {T(d, "vd_mgr_btn_mount"), T(d, "shell_btn_cancel")},
                                                1, 0, New String() {"action.mount-disk", "action.cancel"})
    End Function

    Public Function RepairVolume(d As Dictionary(Of String, String), diskName As String) As QuestionDialog
        Return WpfShellDialogs.BuildDestructive("repair-volume", T(d, "vd_mgr_confirm_repair_title"),
                                                Localization.Format(TM(d, "vd_mgr_confirm_repair_fmt"), diskName),
                                                New String() {T(d, "vd_mgr_btn_repair"), T(d, "shell_btn_cancel")},
                                                1, 0, New String() {"action.recover-drive", "action.cancel"})
    End Function

    Public Function CreatePartition(d As Dictionary(Of String, String), text As String) As QuestionDialog
        Return WpfShellDialogs.BuildDestructive("create-partition", T(d, "vd_part_confirm_title"),
                                                Localization.Multiline(text),
                                                New String() {T(d, "vd_part_btn_create_go"), T(d, "shell_btn_cancel")},
                                                1, 0, New String() {"action.create-disk", "action.cancel"})
    End Function

    Public Function AllForTest(d As Dictionary(Of String, String)) As List(Of KeyValuePair(Of String, QuestionDialog))
        Return New List(Of KeyValuePair(Of String, QuestionDialog)) From {
            New KeyValuePair(Of String, QuestionDialog)("clean", CleanTestFiles(d, "D:\Test")),
            New KeyValuePair(Of String, QuestionDialog)("leftover-test-files", LeftoverTestFiles(d, "C:\Temp\FileDO_Operations")),
            New KeyValuePair(Of String, QuestionDialog)("stop-and-close", StopAndClose(d, "Wipe")),
            New KeyValuePair(Of String, QuestionDialog)("end-run-now", EndRunNow(d, "Wipe")),
            New KeyValuePair(Of String, QuestionDialog)("disk-manager-busy", CloseDiskManagerBusy(d, "Mount - Test", True)),
            New KeyValuePair(Of String, QuestionDialog)("disk-manager-busy-no-background", CloseDiskManagerBusy(d, "Mount - Test", False)),
            New KeyValuePair(Of String, QuestionDialog)("forget-disks", ForgetDisks(d, "test")),
            New KeyValuePair(Of String, QuestionDialog)("unmount-dirty-ram", UnmountDirtyRam(d, "test", "12 MB")),
            New KeyValuePair(Of String, QuestionDialog)("mount-unclean", MountUnclean(d, "test")),
            New KeyValuePair(Of String, QuestionDialog)("repair-volume", RepairVolume(d, "test")),
            New KeyValuePair(Of String, QuestionDialog)("create-partition", CreatePartition(d, "Disk 2"))
        }
    End Function

End Module
