Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Threading
Imports Sza.UiKit.Controls
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model
Imports Sza.UiKit.Probe
Imports Sza.UiKit.Shell

' Automated Phase 3 verification (--verify-phase3) covering all 38 rows of FILEDO-0277:
' - All 34 job pages + Command page wired onto CustomPage (zero stubs)
' - 5-language localization tables
' - Full 34-job parity matrix (targets, presets, flags, credentials, destructive gates)
' - Command page 32 operations, pe: redaction, MayRemember, batch `from` scanning, all 10 typed words
' - 100,000-line streaming responsiveness through LogStreamHub + KitLogView
' - CliRunner.Judge, RedactCommandArgs, RunExplanation (all 6 tokens x 5 langs), ResultNumberLines
' - Active-run survival, busy refusal, unread verdict preservation, and non-sensitive KeepInput
' - LayoutProbe.Check (0 faults) across Light/Dark and EN/RU on representative job pages & Command page
Public Module Phase3Harness

    Private NotInheritable Class FakePageSession
        Implements IPageSession

        Public ReadOnly Navigated As New List(Of String)()

        Public ReadOnly Property OwnerHandle As IntPtr Implements IPageSession.OwnerHandle
            Get
                Return IntPtr.Zero
            End Get
        End Property

        Public ReadOnly Property Cancel As System.Threading.CancellationToken Implements IPageSession.Cancel
            Get
                Return System.Threading.CancellationToken.None
            End Get
        End Property

        Public Function RefreshAsync() As Task Implements IPageSession.RefreshAsync
            Return Task.CompletedTask
        End Function

        Public Sub Notify(text As String, Optional tone As Tone = Tone.Neutral) Implements IPageSession.Notify
        End Sub

        Public Sub Navigate(pageId As String, Optional rowId As String = Nothing) Implements IPageSession.Navigate
            Navigated.Add(If(pageId, ""))
        End Sub

        Public Sub OpenWindow(windowId As String, Optional pageId As String = Nothing) Implements IPageSession.OpenWindow
        End Sub

        Public Function ShowAsync(dialog As DialogSpec) As Task(Of DialogOutcome) Implements IPageSession.ShowAsync
            Return Task.FromResult(Of DialogOutcome)(Nothing)
        End Function

        Public Function RunAsync(job As ProgressDialog) As Task(Of DialogOutcome) Implements IPageSession.RunAsync
            Return Task.FromResult(Of DialogOutcome)(Nothing)
        End Function

        Public Sub CloseWindow(Optional result As Object = Nothing) Implements IPageSession.CloseWindow
        End Sub

        Public Function RunInStatusAsync(caption As String, work As Func(Of IProgressSink, System.Threading.CancellationToken, Task)) As Task Implements IPageSession.RunInStatusAsync
            Return Task.CompletedTask
        End Function

        Public Sub SetTitleDetail(text As String) Implements IPageSession.SetTitleDetail
        End Sub

        Public Sub SetStatus(text As String, Optional tone As Tone = Tone.Neutral) Implements IPageSession.SetStatus
        End Sub
    End Class

    Public Function RunVerify() As Integer
        SynchronizationContextSet()
        Dim failures As New List(Of String)()
        Dim passCount = 0
        Dim check = Sub(name As String, ok As Boolean, detail As String)
                        If ok Then
                            passCount += 1
                            Console.WriteLine($"PASS  {name} - {detail}")
                        Else
                            failures.Add($"{name}: {detail}")
                            Console.WriteLine($"FAIL  {name} - {detail}")
                        End If
                    End Sub

        Dim savedValues = ShellSettings.ValuesForTest
        Dim savedLang = ShellSettings.LanguageOverride
        Dim savedDriveReads = WpfJobPageView.DriveReadsEnabled
        Dim savedDiskProbe = DiskProbe.Enabled
        Dim savedDriveHealth = DriveHealthProbe.Enabled
        Dim savedPkg = PackagingInfo.OverrideForTest
        Dim tempDir = Path.Combine(Path.GetTempPath(), "filedo_wpf_phase3_" & Guid.NewGuid().ToString("N"))

        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Dim controller As JobSessionController = Nothing
        Try
            Directory.CreateDirectory(tempDir)
            ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
            ShellSettings.LanguageOverride = "en"
            Localization.ResetShellDict()
            WpfJobPageView.DriveReadsEnabled = False
            DiskProbe.Enabled = False
            DriveHealthProbe.Enabled = False
            PackagingInfo.OverrideForTest = False

            Dim catalog = FileDoKitHost.EnsureKitSession(host, ownsHost)
            controller = New JobSessionController()
            Dim shellWin = catalog.Windows(0)

            ' Group A: All 37 Phase 3 pages wired as CustomPage (0 stubs) + 5-language completeness.
            Dim tree = ShellWindowSpec.BuildNavTree(host, controller)
            Dim pageNodes = tree.Sections.Where(Function(s) s.Entries IsNot Nothing).
                SelectMany(Function(s) s.Entries).OfType(Of PageNode)().ToList()
            Dim allJobIds = JobCatalogue.GetAllJobs().Select(Function(j) j.Id).ToList()
            Dim customOk = True
            Dim missingJobs As New List(Of String)()
            For Each jid In allJobIds
                Dim pn = pageNodes.FirstOrDefault(Function(n) String.Equals(n.Id, jid, StringComparison.Ordinal))
                If pn Is Nothing OrElse pn.Content Is Nothing OrElse Not TypeOf pn.Content.Invoke() Is CustomPage Then
                    customOk = False
                    missingJobs.Add(jid)
                End If
            Next
            Dim cmdNode = pageNodes.FirstOrDefault(Function(n) String.Equals(n.Id, "rail_job_command", StringComparison.Ordinal))
            Dim cmdCustom = cmdNode IsNot Nothing AndAlso cmdNode.Content IsNot Nothing AndAlso TypeOf cmdNode.Content.Invoke() Is CustomPage
            check("nav:37-custom-pages-no-stubs",
                  allJobIds.Count = 37 AndAlso customOk AndAlso cmdCustom,
                  $"jobs={allJobIds.Count}, missing={missingJobs.Count}, command={cmdCustom}")

            Dim phase3Keys As New List(Of String) From {
                "shell_step1", "shell_step2", "shell_step3", "shell_step4",
                "shell_btn_run_cmd", "shell_btn_stop", "shell_btn_copy_cmd", "shell_btn_open_in_cmd",
                "shell_btn_show_output", "shell_btn_hide_output", "shell_btn_copy_output",
                "shell_stopped_files_removed",
                "shell_res_dup_groups_show_fmt", "shell_res_dup_groups_hide_fmt", "shell_res_dup_tag_copy",
                "shell_res_cmp_diffs_show_fmt", "shell_res_cmp_diffs_hide_fmt", "shell_res_cmp_tag_diff",
                "shell_res_cmp_diffs_more_fmt",
                "shell_btn_end_run_now", "shell_btn_remove_copy", "shell_btn_run_again", "shell_btn_change_settings",
                "chk_common_hint", "chk_lbl_mode", "chk_mode_quick", "chk_mode_balanced", "chk_mode_deep",
                "chk_lbl_threshold", "chk_lbl_single_reader", "chk_sr_auto", "chk_sr_on", "chk_sr_off",
                "chk_lbl_report", "chk_report_none", "chk_report_csv", "chk_report_json",
                "chk_lbl_report_file", "chk_advanced_show", "chk_advanced_show_fmt", "chk_advanced_hide",
                "shell_inspect_mode_find_text", "shell_inspect_mode_text_info", "shell_inspect_find_note",
                "shell_inspect_find_pattern", "shell_inspect_find_pattern_hint", "shell_inspect_find_ignore_case",
                "shell_inspect_find_regex", "shell_inspect_find_files_only", "shell_inspect_find_max_matches",
                "shell_inspect_find_hint", "shell_inspect_need_pattern", "shell_inspect_encoding",
                "shell_inspect_encoding_auto", "shell_inspect_text_info_note", "shell_inspect_text_show",
                "shell_inspect_text_show_all", "shell_inspect_text_show_issues", "shell_inspect_text_show_mixed",
                "shell_inspect_text_include_binary",
                "res_num_searched_files", "res_num_scanned_bytes", "res_num_match_count",
                "res_num_skipped_binary", "res_num_skipped_encoding", "res_num_skipped_too_large",
                "res_num_unreadable_count", "res_num_text_files", "res_num_binary_files",
                "res_num_mixed_files", "res_num_broken_files", "res_num_issue_files",
                "res_num_crlf_files", "res_num_lf_files", "res_num_cr_files",
                "res_num_none_eol_files", "res_num_bom_files",
                "res_num_volume_name", "res_num_file_system", "res_num_disk_model",
                "res_num_subst_target", "res_num_free_bytes", "res_num_available_bytes",
                "res_num_usage_percent", "res_num_size_bytes", "res_num_file_count",
                "res_num_folder_count",
                "shell_wipe_needs_console", "shell_wipe_confirm_hint", "shell_wipe_confirm_mismatch",
                "shell_dup_delete_confirm", "shell_dup_move_confirm", "shell_cmp_delete_confirm",
                "shell_dup_preview_plan_note", "shell_dup_preview_title", "shell_dup_preview_subtitle_del",
                "shell_dup_preview_subtitle_move_fmt", "shell_dup_preview_rule_fmt",
                "shell_dup_preview_stats_del_fmt", "shell_dup_preview_stats_move_fmt",
                "shell_dup_preview_unreadable_fmt", "shell_dup_preview_none_title", "shell_dup_preview_none_fmt",
                "shell_dup_preview_group_fmt", "shell_dup_preview_tag_keep", "shell_dup_preview_tag_delete",
                "shell_dup_preview_tag_move", "shell_dup_preview_more_fmt", "shell_dup_preview_open_list",
                "shell_dup_preview_apply", "shell_dup_preview_stale_hdr_fmt", "shell_dup_preview_stale_changed",
                "shell_dup_preview_stale_missing", "shell_dup_preview_stale_keeper_changed",
                "shell_dup_preview_stale_keeper_missing", "shell_dup_preview_apply_err_hdr_fmt",
                "shell_dup_preview_stale_more_fmt", "shell_file_open_failed",
                "shell_drive_health_title", "shell_drive_health_loading",
                "shell_drive_health_not_reported", "shell_drive_health_requires_admin",
                "shell_drive_health_unavailable", "shell_drive_health_field_unavail",
                "shell_drive_health_lbl_temp", "shell_drive_health_lbl_wear",
                "shell_drive_health_lbl_read_err", "shell_drive_health_lbl_write_err",
                "shell_drive_health_lbl_media_err", "shell_drive_health_lbl_hours",
                "shell_drive_health_temp_fmt", "shell_drive_health_wear_fmt",
                "shell_drive_health_hours_fmt", "shell_drive_health_err_uncorr_fmt",
                "shell_drive_health_note",
                "shell_probe_confirm_hint", "shell_cmd_wipe_confirm", "shell_cmd_clean_confirm",
                "shell_cmd_probe_write_confirm", "shell_cmd_probe_fix_confirm", "shell_cmd_recover_confirm",
                "vd_confirm_format", "vd_confirm_destroy", "vd_confirm_nosave",
                "shell_cred_empty", "shell_cred_short", "shell_cred_mismatch", "shell_cred_ok", "shell_cred_unlock_empty",
                "shell_fdsec_credential_or_tamper", "shell_fdsec_damaged",
                "shell_fdsec_reveal_removed", "shell_fdsec_created_fmt", "shell_fdsec_restored_fmt",
                "shell_fdsec_outputs_more_fmt", "shell_btn_open_folder",
                "shell_bk_note_sec", "shell_bk_created_fmt", "shell_bk_auto_comp_saved_fmt",
                "shell_bk_auto_comp_pct_fmt", "shell_bk_auto_comp_nosave_fmt", "shell_rs_numbered_copy_fmt",
                "shell_busy_fmt", "shell_close_running_title", "shell_close_running",
                "shell_cmd_delete_confirm", "shell_cmd_delete_permanent_confirm",
                "shell_nobin_title", "shell_nobin_network", "shell_nobin_drive", "shell_nobin_off", "shell_nobin_large",
                "shell_nobin_dup_fmt", "shell_nobin_cmp_fmt", "shell_nobin_secure_fmt", "shell_nobin_unsecure_fmt",
                "shell_nobin_sides_fmt", "shell_nobin_mixed_fmt", "shell_btn_delete_for_good",
                "shell_btn_source_to_bin", "shell_btn_target_to_bin", "shell_btn_source_for_good", "shell_btn_target_for_good"
            }
            phase3Keys.AddRange(RunExplanation.TableKeys)
            For Each jid In allJobIds
                phase3Keys.Add(jid)
            Next
            For Each lang In Localization.Languages
                Dim d = Localization.GetDict(lang)
                Dim missing = phase3Keys.Where(Function(k) Not d.ContainsKey(k) OrElse String.IsNullOrWhiteSpace(d(k))).Distinct().ToList()
                check("i18n:phase3-" & lang, missing.Count = 0,
                      If(missing.Count = 0, $"all {phase3Keys.Distinct().Count()} keys present", "missing: " & String.Join(", ", missing.Take(6))))
            Next

            ' Group B: Full 34-job parity checks.
            Dim fakeSession As New FakePageSession()
            Dim makeJob = Function(id As String) As WpfJobPageView
                              Return New WpfJobPageView(host, New JobSessionController(), id, fakeSession)
                          End Function

            ' 1. capacity (test)
            Dim jCap = makeJob("rail_job_capacity")
            jCap.SetTargetForTest("D:")
            Dim capDefault = jCap.CurrentCommand()
            jCap.SetSizeForTest("500")
            check("job:01-capacity", capDefault.Contains("D: test 100") AndAlso jCap.CurrentCommand().Contains("D: test 500") AndAlso jCap.RunEnabledNow,
                  jCap.CurrentCommand())

            ' 2. speed
            Dim jSpd = makeJob("rail_job_speed")
            jSpd.SetTargetForTest("E:")
            check("job:02-speed", jSpd.CurrentCommand().Contains("E: speed 100") AndAlso jSpd.RunEnabledNow, jSpd.CurrentCommand())

            ' 3. info
            Dim jInf = makeJob("rail_job_info")
            jInf.SetTargetForTest("D:")
            check("job:03-info", jInf.CurrentCommand().Contains("D: info") AndAlso jInf.RunEnabledNow, jInf.CurrentCommand())

            ' 3b. drive health counters card (FILEDO-0295): ok partial (nil != 0), not_reported, requires_admin, unavailable, non-drive collapse
            Dim parsedHealthOk = DriveHealthReport.ParseJson("{""schema"":""filedo.drive-info"",""version"":1,""path"":""D:"",""diskModel"":""Test NVMe"",""diskInterface"":""nvme"",""health"":{""status"":""ok"",""temperatureC"":47,""wearPercent"":0,""mediaErrors"":0,""powerOnHours"":4465}}")
            jInf.SetDriveHealthForTest(parsedHealthOk)
            Dim hp = jInf.DriveHealthPanelForTest
            Dim healthRowText = hp.RowSummaryForTest()
            Dim healthOkState = parsedHealthOk IsNot Nothing AndAlso
                                parsedHealthOk.Health.WearPercent.HasValue AndAlso parsedHealthOk.Health.WearPercent.Value = 0 AndAlso
                                Not parsedHealthOk.Health.ReadErrorsTotal.HasValue AndAlso
                                hp.Visibility = Visibility.Visible AndAlso
                                hp.RowsCountForTest = 6 AndAlso
                                healthRowText.Contains("47 °C") AndAlso
                                healthRowText.Contains("0%") AndAlso
                                healthRowText.Contains("Unavailable") AndAlso
                                healthRowText.Contains("4 465 h") AndAlso
                                hp.NoteTextForTest.Contains("Windows")

            Dim prevLang = ShellSettings.LanguageOverride
            ShellSettings.LanguageOverride = "en"
            Try
                Dim parsedNotRep = DriveHealthReport.ParseJson("{""schema"":""filedo.drive-info"",""version"":1,""path"":""E:"",""health"":{""status"":""not_reported""}}")
                jInf.SetDriveHealthForTest(parsedNotRep)
                Dim notRepOk = parsedNotRep IsNot Nothing AndAlso hp.RowsCountForTest = 0 AndAlso
                               hp.StatusTextForTest.Contains("Not reported by this drive or adapter")

                Dim parsedAdmin = DriveHealthReport.ParseJson("{""schema"":""filedo.drive-info"",""version"":1,""path"":""F:"",""health"":{""status"":""requires_admin""}}")
                jInf.SetDriveHealthForTest(parsedAdmin)
                Dim adminOk = parsedAdmin IsNot Nothing AndAlso hp.RowsCountForTest = 0 AndAlso
                              hp.StatusTextForTest.Contains("Unavailable without administrator rights")

                Dim parsedTimeout = DriveHealthReport.ParseJson("{""schema"":""filedo.drive-info"",""version"":1,""path"":""G:"",""health"":{""status"":""timeout""}}")
                jInf.SetDriveHealthForTest(parsedTimeout)
                Dim timeoutOk = parsedTimeout IsNot Nothing AndAlso hp.RowsCountForTest = 0 AndAlso
                                hp.StatusTextForTest.Contains("Unavailable")

                Dim badVerNull = DriveHealthReport.ParseJson("{""schema"":""filedo.drive-info"",""version"":2,""path"":""C:""}") Is Nothing
                jInf.SetTargetForTest("D:\Photos")
                Dim folderCollapsed = hp.Visibility = Visibility.Collapsed
                check("job:03b-drive-health",
                      healthOkState AndAlso notRepOk AndAlso adminOk AndAlso timeoutOk AndAlso badVerNull AndAlso folderCollapsed,
                      $"ok={healthOkState}, notRep={notRepOk}, admin={adminOk}, timeout={timeoutOk}, badVer={badVerNull}, collapse={folderCollapsed}")
            Finally
                ShellSettings.LanguageOverride = prevLang
            End Try

            ' 3d. checkup (FILEDO-1292): Quick default, Full warning, Custom hidden, drive-only validation, plain-language step names
            Dim jCheckup = makeJob("rail_job_checkup")
            jCheckup.SetTargetForTest("E:")
            Dim chkQuickOk = jCheckup.QuickPresetCheckedForTest AndAlso
                             Not jCheckup.PresetCustomVisibleForTest AndAlso
                             jCheckup.RunEnabledNow AndAlso
                             jCheckup.CurrentCommand().Contains("checkup E: quick") AndAlso
                             jCheckup.PresetHintTextForTest = Localization.T("shell_hint_checkup_quick")
            jCheckup.SelectThoroughPresetForTest()
            Dim chkFullOk = jCheckup.RunEnabledNow AndAlso
                            jCheckup.CurrentCommand().Contains("checkup E: full") AndAlso
                            jCheckup.PresetHintTextForTest = Localization.T("shell_hint_checkup_full")
            jCheckup.SetTargetForTest("E:\Subfolder")
            Dim chkFolderBlocked = Not jCheckup.RunEnabledNow AndAlso jCheckup.RunBlockedReason = Localization.T("shell_need_drive")
            Dim chkStepsOk = JobRunState.StepDisplayText("checkup", "checkup-info", "E:\") = Localization.T("shell_checkup_step_info") AndAlso
                             JobRunState.StepDisplayText("checkup", "checkup-speed", "E:\") = Localization.T("shell_checkup_step_speed") AndAlso
                             JobRunState.StepDisplayText("checkup", "checkup-capacity", "E:\") = Localization.T("shell_checkup_step_capacity") AndAlso
                             JobRunState.StepDisplayText("checkup", "write", "Writing 100 test files") = Localization.T("shell_checkup_step_capacity_write") AndAlso
                             JobRunState.StepDisplayText("checkup", "verify", "Re-reading 100 test files") = Localization.T("shell_checkup_step_capacity_verify") AndAlso
                             JobRunState.StepDisplayText("test", "write", "Writing 100 test files") = "Writing 100 test files"
            check("job:03d-checkup",
                  chkQuickOk AndAlso chkFullOk AndAlso chkFolderBlocked AndAlso chkStepsOk,
                  $"quick={chkQuickOk}, full={chkFullOk}, folderBlocked={chkFolderBlocked}, steps={chkStepsOk}")

            ' 3c. inspect (list / sizes / hash + bare one-letter path refusal)
            Dim jIns = makeJob("rail_job_inspect")
            jIns.SetTargetForTest("a")
            Dim bareLetterRefused = Not jIns.RunEnabledNow AndAlso jIns.RunBlockedReason <> ""
            jIns.SetTargetForTest("D:\Photos")
            jIns.SetInspectForTest("list", namePattern:="*.log", newer:="2h", minSize:="10MB", sortBy:="size", order:="desc", limit:="25", depth:="3")
            Dim insListCmd = jIns.CurrentCommand()
            Dim insListOk = jIns.RunEnabledNow AndAlso
                            insListCmd.Contains("list D:\Photos") AndAlso insListCmd.Contains("--name *.log") AndAlso
                            insListCmd.Contains("--newer 2h") AndAlso insListCmd.Contains("--min-size 10MB") AndAlso
                            insListCmd.Contains("--sort size") AndAlso insListCmd.Contains("--desc") AndAlso
                            insListCmd.Contains("--limit 25") AndAlso insListCmd.Contains("--depth 3")

            jIns.SetInspectForTest("sizes", depth:="0")
            Dim insSizesBadDepth = Not jIns.RunEnabledNow
            jIns.SetInspectForTest("sizes", depth:="2", limit:="10")
            Dim insSizesCmd = jIns.CurrentCommand()
            Dim insSizesOk = jIns.RunEnabledNow AndAlso insSizesCmd.Contains("sizes D:\Photos") AndAlso
                             insSizesCmd.Contains("--depth 2") AndAlso insSizesCmd.Contains("--limit 10")

            jIns.SetTargetForTest("D:\Archive.zip")
            jIns.SetInspectForTest("hash", algo:="sha1", hashAction:="compute")
            Dim insHashComputeOk = jIns.RunEnabledNow AndAlso jIns.CurrentCommand().Contains("hash D:\Archive.zip --algo sha1")
            jIns.SetInspectForTest("hash", algo:="md5", hashAction:="expect", expectHex:="deadbeef")
            Dim insHashBadExp = Not jIns.RunEnabledNow
            jIns.SetInspectForTest("hash", algo:="md5", hashAction:="expect", expectHex:="d41d8cd98f00b204e9800998ecf8427e")
            Dim insHashExpOk = jIns.RunEnabledNow AndAlso jIns.CurrentCommand().Contains("--algo md5 --expect d41d8cd98f00b204e9800998ecf8427e")
            jIns.SetInspectForTest("hash", hashAction:="check", listFile:="a")
            Dim insHashCheckBareBlocked = Not jIns.RunEnabledNow
            jIns.SetInspectForTest("hash", hashAction:="check", listFile:="D:\sums.sha256")
            Dim insHashCheckOk = jIns.RunEnabledNow AndAlso jIns.CurrentCommand().Contains("--check D:\sums.sha256")
            jIns.SetInspectForTest("hash", hashAction:="write", listFile:="b", forceWrite:=True)
            Dim insHashWriteBareBlocked = Not jIns.RunEnabledNow
            jIns.SetInspectForTest("hash", hashAction:="write", listFile:="D:\out.sha256", forceWrite:=True)
            Dim insHashWriteOk = jIns.RunEnabledNow AndAlso jIns.CurrentCommand().Contains("--write D:\out.sha256 --force")

            check("job:03c-inspect-list-sizes-hash",
                  bareLetterRefused AndAlso insListOk AndAlso insSizesBadDepth AndAlso insSizesOk AndAlso
                  insHashComputeOk AndAlso insHashBadExp AndAlso insHashExpOk AndAlso
                  insHashCheckBareBlocked AndAlso insHashCheckOk AndAlso
                  insHashWriteBareBlocked AndAlso insHashWriteOk,
                  $"bare={bareLetterRefused}, list={insListOk}, sizes={insSizesOk}/{insSizesBadDepth}, hash={insHashComputeOk}/{insHashExpOk}/{insHashCheckOk}/{insHashWriteOk}")

            ' 3d. inspect Find text & Text info modes + Command/picker discovery + localized verdict numbers (FILEDO-0781)
            jIns.SetTargetForTest("D:\Archive")
            jIns.SetInspectForTest("find-text", findPattern:="")
            Dim findEmptyBlocked = Not jIns.RunEnabledNow AndAlso jIns.RunBlockedReason <> ""
            jIns.SetInspectForTest("find-text", findPattern:="invoice", ignoreCase:=True)
            Dim findBasicCmd = jIns.CurrentCommand()
            Dim findBasicOk = jIns.RunEnabledNow AndAlso jIns.InspectPanelForTest.AcceptsFileTarget AndAlso
                              findBasicCmd.Contains("find-text D:\Archive") AndAlso
                              findBasicCmd.Contains("--pattern invoice") AndAlso
                              findBasicCmd.Contains("--ignore-case")
            jIns.SetInspectForTest("find-text", findPattern:="err\d+", ignoreCase:=False, useRegex:=True, filesOnly:=True,
                                   namePattern:="*.log", depth:="3", maxMatches:="25", encoding:="windows-1251")
            Dim findFullCmd = jIns.CurrentCommand()
            Dim findFullOk = jIns.RunEnabledNow AndAlso
                             findFullCmd.Contains("--pattern err\d+") AndAlso
                             findFullCmd.Contains("--regex") AndAlso
                             Not findFullCmd.Contains("--ignore-case") AndAlso
                             findFullCmd.Contains("--files-only") AndAlso
                             findFullCmd.Contains("--name *.log") AndAlso
                             findFullCmd.Contains("--depth 3") AndAlso
                             findFullCmd.Contains("--max-matches 25") AndAlso
                             findFullCmd.Contains("--encoding windows-1251")
            jIns.SetInspectForTest("find-text", findPattern:="hello", depth:="abc")
            Dim findBadNumBlocked = Not jIns.RunEnabledNow

            Dim keptFind As New KeptJobInput()
            jIns.SetInspectForTest("find-text", findPattern:="needle", ignoreCase:=True, useRegex:=True, filesOnly:=False,
                                   namePattern:="*.txt", depth:="2", maxMatches:="40", encoding:="utf-8")
            jIns.InspectPanelForTest.SaveTo(keptFind)
            jIns.InspectPanelForTest.Reset()
            jIns.InspectPanelForTest.RestoreFrom(keptFind)
            Dim findRoundTripCmd = String.Join(" ", jIns.InspectPanelForTest.ToArgs("D:\Archive"))
            Dim findRoundTripOk = jIns.InspectPanelForTest.ActiveVerb = "find-text" AndAlso
                                  findRoundTripCmd.Contains("--pattern needle") AndAlso
                                  findRoundTripCmd.Contains("--regex") AndAlso
                                  findRoundTripCmd.Contains("--ignore-case") AndAlso
                                  findRoundTripCmd.Contains("--name *.txt") AndAlso
                                  findRoundTripCmd.Contains("--depth 2") AndAlso
                                  findRoundTripCmd.Contains("--max-matches 40") AndAlso
                                  findRoundTripCmd.Contains("--encoding utf-8")

            jIns.SetInspectForTest("text-info", textShow:="all", includeBinary:=True)
            Dim tiAllCmd = jIns.CurrentCommand()
            Dim tiAllOk = jIns.RunEnabledNow AndAlso jIns.InspectPanelForTest.AcceptsFileTarget AndAlso
                          tiAllCmd.Contains("text-info D:\Archive") AndAlso tiAllCmd.Contains("--include-binary")
            jIns.SetInspectForTest("text-info", textShow:="issues", includeBinary:=True, namePattern:="*.md", depth:="2", limit:="50", encoding:="cp866")
            Dim tiIssuesCmd = jIns.CurrentCommand()
            Dim tiIssuesOk = jIns.RunEnabledNow AndAlso
                             tiIssuesCmd.Contains("--only-issues") AndAlso Not tiIssuesCmd.Contains("--include-binary") AndAlso
                             tiIssuesCmd.Contains("--name *.md") AndAlso tiIssuesCmd.Contains("--depth 2") AndAlso
                             tiIssuesCmd.Contains("--limit 50") AndAlso tiIssuesCmd.Contains("--encoding cp866")
            jIns.SetInspectForTest("text-info", textShow:="mixed")
            Dim tiMixedOk = jIns.RunEnabledNow AndAlso jIns.CurrentCommand().Contains("--only-mixed")
            jIns.SetInspectForTest("text-info", limit:="-1")
            Dim tiBadNumBlocked = Not jIns.RunEnabledNow

            Dim cmdHasFindText = Array.IndexOf(WpfCommandPageView.Operations, "find-text") >= 0 AndAlso
                                 Array.IndexOf(WpfCommandPageView.Operations, "text-info") >= 0
            Dim pickerSpec = OperationPickerDialogSpec.Build(Localization.GetDict("en"), "find-text", "en")
            Dim pickerEntries = OperationGuide.Entries.Where(Function(e) OperationGuidePageSpec.OnCommandPage(e)).Select(Function(e) e.Word).ToList()
            Dim pickerHasBoth = pickerSpec IsNot Nothing AndAlso pickerEntries.Contains("find-text") AndAlso pickerEntries.Contains("text-info")
            Dim findNums As New Dictionary(Of String, Object) From {
                {"scannedFiles", 12}, {"searchedFiles", 10}, {"scannedBytes", 4096L},
                {"matchedFiles", 3}, {"matchCount", 7}, {"skippedBinary", 2}, {"unreadableCount", 0}
            }
            Dim findFormattedRu = ResultSummaryFormatter.FormatLines(findNums, Localization.GetDict("ru"))
            Dim summaryRuOk = findFormattedRu.Any(Function(l) l.StartsWith("Найдено совпадений: 7", StringComparison.Ordinal)) AndAlso
                              findFormattedRu.Any(Function(l) l.StartsWith("Просмотрено данных: 4.00 KiB", StringComparison.Ordinal))

            ' FILEDO-1337: the Data mode builds the preview's line, refuses by name and keeps its setup.
            jIns.SetInspectForTest("data", encoding:="cp866")
            jIns.SetTargetForTest("D:\Archive\a.json")
            Dim dataJson = String.Join("|", jIns.InspectPanelForTest.ToArgs("D:\Archive\a.json"))
            Dim dataTail = String.Join("|", jIns.InspectPanelForTest.ToArgs("D:\Archive\a.jsonl"))
            Dim keptData As New KeptJobInput()
            jIns.InspectPanelForTest.SaveTo(keptData)
            jIns.InspectPanelForTest.Reset()
            jIns.InspectPanelForTest.RestoreFrom(keptData)
            check("job:03e-inspect-data",
                  dataJson = "data|get|D:\Archive\a.json||--json|--encoding|cp866" AndAlso
                  dataTail = "data|query|D:\Archive\a.jsonl|--tail|100|--json|--encoding|cp866" AndAlso
                  jIns.InspectPanelForTest.BlockReasonKey("D:\Archive\a.csv") = "preview_refusal_unknown" AndAlso
                  jIns.InspectPanelForTest.ActiveVerb = "data" AndAlso keptData.InspectDataEncodingIndex > 0,
                  $"json={dataJson}, jsonl={dataTail}")
            jIns.SetTargetForTest("D:\Archive")

            check("job:03d-inspect-find-text-and-text-info",
                  findEmptyBlocked AndAlso findBasicOk AndAlso findFullOk AndAlso findBadNumBlocked AndAlso findRoundTripOk AndAlso
                  tiAllOk AndAlso tiIssuesOk AndAlso tiMixedOk AndAlso tiBadNumBlocked AndAlso
                  cmdHasFindText AndAlso pickerHasBoth AndAlso summaryRuOk,
                  $"find={findEmptyBlocked}/{findBasicOk}/{findFullOk}/{findBadNumBlocked}/{findRoundTripOk}, textInfo={tiAllOk}/{tiIssuesOk}/{tiMixedOk}/{tiBadNumBlocked}, cmd={cmdHasFindText}, picker={pickerHasBoth}, summaryRu={summaryRuOk}")

            ' 4. damaged (check + 29 flags + invalid leading zero rejected + exclusive pairs + path inputs)
            Dim jChk = makeJob("rail_job_damaged")
            jChk.SetTargetForTest("D:\Data")
            jChk.SetCheckFlagForTest("min-mb", "1.5")
            jChk.SetCheckFlagForTest("workers", "09")
            jChk.SetCheckFlagForTest("dry-run", "1")
            jChk.SetCheckFlagForTest("precount", "1")
            jChk.SetCheckFlagForTest("no-precount", "1")
            jChk.SetCheckFlagForTest("verbose", "1")
            jChk.SetCheckFlagForTest("quiet", "1")
            jChk.SetCheckFlagForTest("report-file", "C:\Temp\check-report.csv")
            jChk.SetCheckFlagForTest("good-list", "C:\Temp\good.txt")
            Dim chkCmd = jChk.CurrentCommand()
            check("job:04-damaged",
                  chkCmd.Contains("check D:\Data") AndAlso chkCmd.Contains("--min-mb 1.5") AndAlso
                  chkCmd.Contains("--dry-run") AndAlso Not chkCmd.Contains("09") AndAlso Not jChk.RunEnabledNow AndAlso
                  chkCmd.Contains("--no-precount") AndAlso Not chkCmd.Contains("--precount") AndAlso
                  chkCmd.Contains("--quiet") AndAlso Not chkCmd.Contains("--verbose") AndAlso
                  chkCmd.Contains("--report-file C:\Temp\check-report.csv") AndAlso
                  chkCmd.Contains("--good-list C:\Temp\good.txt"),
                  chkCmd)

            ' 4b. damaged novice UX, locale-safe choice serialization, index round-trip, and result-card actions (FILEDO-0780)
            Dim savedLang04b = ShellSettings.LanguageOverride
            Dim noviceOk = False
            Dim noviceDetail = ""
            Try
                ShellSettings.LanguageOverride = "ru"
                Localization.ResetShellDict()
                Dim chkCtrl As New JobSessionController()
                Dim jNov = New WpfJobPageView(host, chkCtrl, "rail_job_damaged", fakeSession)
                jNov.SetTargetForTest("D:\Archive")
                Dim defaultCollapsed = Not jNov.CheckOptionsForTest.IsAdvancedExpandedForTest AndAlso Not jNov.CheckOptionsForTest.IsReportFileVisibleForTest
                jNov.SetCheckFlagForTest("mode", "balanced")
                jNov.SetCheckFlagForTest("threshold", "3.5")
                jNov.SetCheckFlagForTest("single-reader", "on")
                jNov.SetCheckFlagForTest("report", "csv")
                Dim reportRevealed = jNov.CheckOptionsForTest.IsReportFileVisibleForTest
                Dim ruCmd = jNov.CurrentCommand()
                Dim ruArgsOk = ruCmd.Contains("--mode balanced") AndAlso ruCmd.Contains("--threshold 3.5") AndAlso
                               ruCmd.Contains("--single-reader on") AndAlso ruCmd.Contains("--report csv")
                jNov.SetCheckFlagForTest("min-mb", "10")
                Dim advCountShown = jNov.CheckOptionsForTest.AdvancedToggleTextForTest.Contains("1")
                Dim exported = jNov.CheckOptionsForTest.ExportValues()
                Dim idxOk = exported("mode") = "2" AndAlso exported("single-reader") = "2" AndAlso exported("report") = "1"
                jNov.CheckOptionsForTest.ToggleAdvancedForTest()
                Dim toggledOpen = jNov.CheckOptionsForTest.IsAdvancedExpandedForTest
                jNov.CheckOptionsForTest.Reset()
                Dim resetOk = Not jNov.CheckOptionsForTest.IsAdvancedExpandedForTest AndAlso Not jNov.CheckOptionsForTest.IsReportFileVisibleForTest
                jNov.CheckOptionsForTest.ImportValues(exported)
                Dim rtCmd = jNov.CurrentCommand()
                Dim rtOk = rtCmd.Contains("--mode balanced") AndAlso rtCmd.Contains("--single-reader on") AndAlso
                           rtCmd.Contains("--report csv") AndAlso rtCmd.Contains("--min-mb 10") AndAlso
                           jNov.CheckOptionsForTest.IsReportFileVisibleForTest

                ' Post-run result card on non-destructive damaged check
                jNov.SaveKeptInputNowForTest()
                chkCtrl.JobRun.BeginSyntheticRunForTest("rail_job_damaged", "Check", "check", pageVisible:=True)
                chkCtrl.JobRun.CompleteSyntheticRunForTest(New CliRunResult With {.Verdict = "Passed", .ExitCode = 0, .Duration = TimeSpan.FromSeconds(1)}, pageVisible:=False)
                Dim jNovRes = New WpfJobPageView(host, chkCtrl, "rail_job_damaged", fakeSession)
                Dim dmgBtnsOk = jNovRes.ChangeSettingsButtonVisibleForTest AndAlso jNovRes.RunAgainButtonVisibleForTest
                jNovRes.ClickChangeSettingsForTest()
                Dim backToSetupOk = (jNovRes.VerdictTextForTest = "")

                ' Post-run result card on destructive wipe hides Run again
                Dim wipeCtrl As New JobSessionController()
                wipeCtrl.JobRun.BeginSyntheticRunForTest("rail_job_wipe", "Wipe", "wipe", pageVisible:=True)
                wipeCtrl.JobRun.CompleteSyntheticRunForTest(New CliRunResult With {.Verdict = "Done", .ExitCode = 0, .Duration = TimeSpan.FromSeconds(1)}, pageVisible:=False)
                Dim jWipeRes = New WpfJobPageView(host, wipeCtrl, "rail_job_wipe", fakeSession)
                Dim wipeBtnsOk = jWipeRes.ChangeSettingsButtonVisibleForTest AndAlso Not jWipeRes.RunAgainButtonVisibleForTest

                noviceOk = defaultCollapsed AndAlso reportRevealed AndAlso ruArgsOk AndAlso advCountShown AndAlso
                           idxOk AndAlso toggledOpen AndAlso resetOk AndAlso rtOk AndAlso
                           dmgBtnsOk AndAlso backToSetupOk AndAlso wipeBtnsOk
                noviceDetail = $"def={defaultCollapsed}, rep={reportRevealed}, ru={ruArgsOk}, cnt={advCountShown}, idx={idxOk}, tog={toggledOpen}, rst={resetOk}, rt={rtOk}, dmg={dmgBtnsOk}, back={backToSetupOk}, wipe={wipeBtnsOk}"
            Finally
                ShellSettings.LanguageOverride = savedLang04b
                Localization.ResetShellDict()
            End Try
            check("job:04b-damaged-novice-and-result", noviceOk, noviceDetail)

            ' 5. probe (typed drive letter required)
            Dim jProbe = makeJob("rail_job_probe")
            jProbe.SetTargetForTest("D:")
            Dim probeBlocked = Not jProbe.RunEnabledNow
            jProbe.SetConfirmWordForTest("D:")
            check("job:05-probe", probeBlocked AndAlso jProbe.RunEnabledNow AndAlso jProbe.CurrentCommand().Contains("D: probe yes"),
                  jProbe.CurrentCommand())

            ' 6. recover (typed drive letter required)
            Dim jRec = makeJob("rail_job_recover")
            jRec.SetTargetForTest("D:")
            Dim recBlocked = Not jRec.RunEnabledNow
            jRec.SetConfirmWordForTest("d:")
            check("job:06-recover", recBlocked AndAlso jRec.RunEnabledNow AndAlso jRec.CurrentCommand().Contains("D: recover yes"),
                  jRec.CurrentCommand())

            ' 7. duplicates (cd: report vs delete vs move)
            Dim jDup = makeJob("rail_job_duplicates")
            jDup.SetTargetForTest("D:\Dupes")
            Dim dupRepOk = jDup.RunEnabledNow
            jDup.SetDupActionForTest("del")
            Dim dupDelBlocked = Not jDup.RunEnabledNow
            jDup.SetConfirmWordForTest("DELETE")
            Dim dupDelOk = jDup.RunEnabledNow AndAlso jDup.CurrentCommand().Contains("del -y")
            jDup.SetDupActionForTest("move", "D:\Trash")
            Dim dupMoveBlocked = Not jDup.RunEnabledNow
            jDup.SetConfirmWordForTest("MOVE")
            check("job:07-duplicates",
                  dupRepOk AndAlso dupDelBlocked AndAlso dupDelOk AndAlso dupMoveBlocked AndAlso jDup.RunEnabledNow AndAlso jDup.CurrentCommand().Contains("move D:\Trash -y"),
                  jDup.CurrentCommand())

            ' 7b. duplicates preview card (FILEDO-0293): non-empty Cancel-default, empty no-apply, large-set cap
            Dim enDict = Localization.GetDict("en")
            Dim previewPanel As New WpfDuplicatePreviewPanel(enDict)
            Dim parsedEmpty = DuplicatePreviewPlan.ParseJson("{""schemaVersion"":1,""rootPath"":""D:\\Empty"",""selectionMode"":"""",""totalFiles"":5,""unreadable"":0,""duplicateGroups"":0,""duplicateFiles"":0,""duplicateSize"":0,""groups"":[]}")
            previewPanel.ShowPreview(New PendingDuplicateCleanup With {.Action = "del", .Plan = parsedEmpty})
            Dim emptyOk = parsedEmpty IsNot Nothing AndAlso previewPanel.EmptyStateVisibleForTest AndAlso Not previewPanel.ApplyButtonVisibleForTest AndAlso previewPanel.CancelIsDefaultForTest

            Dim bigPlan As New DuplicatePreviewPlan With {
                .RootPath = "D:\Big",
                .SelectionMode = "old",
                .TotalFiles = 250,
                .DuplicateGroups = 120,
                .DuplicateFiles = 120,
                .DuplicateSize = 120L * 4096L
            }
            For gi = 1 To 120
                Dim grp As New DuplicatePreviewGroup With {
                    .Size = 4096,
                    .Keeper = New DuplicatePreviewFile With {.Path = $"D:\Big\k{gi}.bin", .Size = 4096}
                }
                grp.Victims.Add(New DuplicatePreviewFile With {.Path = $"D:\Big\v{gi}.bin", .Size = 4096})
                bigPlan.Groups.Add(grp)
            Next
            previewPanel.ShowPreview(New PendingDuplicateCleanup With {.Action = "move", .MoveDir = "D:\Trash", .ReportPath = "D:\Big\list.lst", .Plan = bigPlan})
            Dim bigOk = previewPanel.ApplyButtonVisibleForTest AndAlso previewPanel.CancelIsDefaultForTest AndAlso
                        Not previewPanel.EmptyStateVisibleForTest AndAlso
                        previewPanel.ShownGroupCountForTest = DuplicatePreviewPlan.MaxPreviewGroupsShown AndAlso
                        previewPanel.MoreNoticeVisibleForTest
            check("job:07b-duplicates-preview", emptyOk AndAlso bigOk,
                  $"empty={emptyOk}, big={bigOk}, shown={previewPanel.ShownGroupCountForTest}")

            ' 8. compare
            Dim jCmp = makeJob("rail_job_compare")
            jCmp.SetTargetForTest("D:\Src")
            jCmp.SetCompareForTest("D:\Dst", "")
            Dim cmpSafeOk = jCmp.RunEnabledNow
            jCmp.SetCompareForTest("D:\Dst", "del source")
            Dim cmpDelBlocked = Not jCmp.RunEnabledNow
            jCmp.SetConfirmWordForTest("DELETE")
            check("job:08-compare", cmpSafeOk AndAlso cmpDelBlocked AndAlso jCmp.RunEnabledNow AndAlso jCmp.CurrentCommand().Contains("--yes"),
                  jCmp.CurrentCommand())

            ' 9. clean
            Dim jCln = makeJob("rail_job_clean")
            jCln.SetTargetForTest("D:")
            check("job:09-clean",
                  jCln.RunEnabledNow AndAlso jCln.CurrentCommand().Contains("D: clean --yes") AndAlso
                  jCln.StartButtonToneForTest = "Danger",
                  $"cmd='{jCln.CurrentCommand()}' tone='{jCln.StartButtonToneForTest}'")

            ' 9b. clean page, Prune mode: preset round-trip, command lines, five-language keys (FILEDO-1238)
            PrunePresetStore.PathOverride = Path.Combine(tempDir, "prune-presets.json")
            Try
                Dim rules As New PrunePreset With {.Name = "mine", .OlderThan = "14d", .KeepNewest = "3", .Excludes = "*.keep; -x"}
                PrunePresetStore.Save(rules)
                Dim loaded = PrunePresetStore.Load()
                Dim saved = loaded.Count = 1 AndAlso loaded(0).Name = "mine" AndAlso loaded(0).OlderThan = "14d" AndAlso Not loaded(0).Permanent
                PrunePresetStore.Delete("MINE")
                check("job:09b-prune-presets", saved AndAlso PrunePresetStore.Load().Count = 0, $"saved={saved}")

                Dim jPrune = makeJob("rail_job_clean")
                jPrune.SetPruneForTest(rules)
                jPrune.SetTargetForTest("D:\Old")
                Dim preview = jPrune.CurrentCommand()
                Dim recycle = String.Join(" ", jPrune.PruneApplyArgsForTest())
                Dim previewOk = jPrune.RunEnabledNow AndAlso jPrune.StartButtonToneForTest = "Accent"
                rules.Permanent = True
                jPrune.SetPruneForTest(rules)
                jPrune.SetTargetForTest("D:\Old")
                Dim permanent = String.Join(" ", jPrune.PruneApplyArgsForTest())
                check("job:09c-prune-command",
                      previewOk AndAlso preview.Contains("prune D:\Old --older 14d --keep-newest 3") AndAlso
                      preview.Contains("--exclude=-x") AndAlso Not preview.Contains("--apply") AndAlso Not preview.Contains("--yes") AndAlso
                      recycle.EndsWith("--apply --yes", StringComparison.Ordinal) AndAlso
                      permanent.EndsWith("--apply --permanent --yes", StringComparison.Ordinal),
                      $"preview='{preview}' recycle='{recycle}' permanent='{permanent}'")
            Finally
                PrunePresetStore.PathOverride = Nothing
            End Try

            Dim pruneKeys = Localization.GetDict("en").Keys.Where(Function(k) k.StartsWith("shell_prune_", StringComparison.Ordinal)).ToList()
            Dim pruneAbsent = Localization.Languages.SelectMany(Function(lang)
                                                               Dim d = Localization.GetDict(lang)
                                                               Return pruneKeys.Where(Function(k) Not d.ContainsKey(k)).Select(Function(k) lang & ":" & k)
                                                           End Function).ToList()
            check("job:09d-prune-languages", pruneKeys.Count > 30 AndAlso pruneAbsent.Count = 0, String.Join(", ", pruneAbsent))

            ' 10. copy (all 7 strategies)
            Dim jCopy = makeJob("rail_job_copy")
            jCopy.SetTargetForTest("D:\Src")
            jCopy.SetSecondTargetForTest("D:\Dst")
            Dim copyOk = True
            For Each strat In CliRules.CopyVerbs
                jCopy.SetCopyStrategyForTest(strat)
                If Not jCopy.CurrentCommand().StartsWith("filedo.exe " & strat & " ", StringComparison.Ordinal) OrElse Not jCopy.RunEnabledNow Then
                    copyOk = False
                End If
            Next
            check("job:10-copy-7-strategies", copyOk AndAlso jCopy.StartButtonToneForTest = "Accent",
                  $"all 7 copy verbs built and enabled; tone='{jCopy.StartButtonToneForTest}'")

            Dim copyDefaultNoResume = Not jCopy.CurrentCommand().Contains("--resume")
            jCopy.SetCopyResumeForTest(True)
            Dim copyWithResume = jCopy.CurrentCommand().Contains("--resume") AndAlso jCopy.RunEnabledNow
            jCopy.SetCopyResumeForTest(False)
            Dim copyClearedResume = Not jCopy.CurrentCommand().Contains("--resume")
            check("job:10b-copy-resume", copyDefaultNoResume AndAlso copyWithResume AndAlso copyClearedResume, jCopy.CurrentCommand())

            ' 11. fill (default del)
            Dim jFill = makeJob("rail_job_fill")
            jFill.SetTargetForTest("D:")
            check("job:11-fill",
                  jFill.CurrentCommand().Contains("D: fill 100 del") AndAlso jFill.RunEnabledNow AndAlso
                  jFill.StartButtonToneForTest = "Danger",
                  $"cmd='{jFill.CurrentCommand()}' tone='{jFill.StartButtonToneForTest}'")

            ' 12. wipe (root block + empty block + mismatch hint + auto -y + WIPE + Danger tone + cmd quoting for &)
            Dim jWipe = makeJob("rail_job_wipe")
            jWipe.SetTargetForTest("C:\")
            Dim wipeRootBlocked = Not jWipe.RunEnabledNow AndAlso jWipe.RunBlockedReason <> ""
            Dim wipeDir = Path.Combine(tempDir, "A&B")
            Directory.CreateDirectory(wipeDir)
            jWipe.SetTargetForTest(wipeDir)
            jWipe.SetCountForTest(0, 0)
            Dim wipeEmptyBlocked = Not jWipe.RunEnabledNow
            jWipe.SetCountForTest(2, 1)
            Dim wipeEmptyInputQuiet = Not jWipe.RunEnabledNow AndAlso Not jWipe.WipeMismatchHintVisible
            jWipe.SetWipeInputsForTest("WRONG")
            Dim wipeWrongHint = Not jWipe.RunEnabledNow AndAlso jWipe.WipeMismatchHintVisible
            jWipe.SetWipeInputsForTest("wipe")
            Dim wipeLowerHint = Not jWipe.RunEnabledNow AndAlso jWipe.WipeMismatchHintVisible
            jWipe.SetWipeInputsForTest("WIPE")
            Dim wipeExactOk = jWipe.RunEnabledNow AndAlso Not jWipe.WipeMismatchHintVisible AndAlso
                              jWipe.StartButtonToneForTest = "Danger"
            Dim cmdQuoted = jWipe.CommandForCmd()
            Dim pctQuoted = ArgQuoting.JoinArgsForCmd({"D:\A&B%1", "wipe"})
            check("job:12-wipe-safety",
                  wipeRootBlocked AndAlso wipeEmptyBlocked AndAlso wipeEmptyInputQuiet AndAlso
                  wipeWrongHint AndAlso wipeLowerHint AndAlso wipeExactOk AndAlso
                  cmdQuoted.Contains(" wipe -y") AndAlso cmdQuoted.Contains("""") AndAlso
                  cmdQuoted.Contains("A&B") AndAlso pctQuoted.Contains("""^%"""),
                  $"cmd='{cmdQuoted}' tone='{jWipe.StartButtonToneForTest}'")

            ' 13. secure
            Dim jSec = makeJob("rail_job_secure")
            jSec.SetTargetForTest("D:\Doc.txt")
            jSec.SetCredentialPairForTest("MyStrongSecret!1", "WrongConfirm")
            Dim secMismatch = Not jSec.RunEnabledNow
            jSec.SetCredentialPairForTest("MyStrongSecret!1", "MyStrongSecret!1")
            Dim secSafe = jSec.RunEnabledNow AndAlso jSec.CurrentCommand().Contains("pe:FILEDO_SHELL_CRED") AndAlso
                          Not jSec.CurrentCommand().Contains("MyStrongSecret!1")
            jSec.SetFdsecDispositionForTest("wipe")
            Dim secWipeBlocked = Not jSec.RunEnabledNow
            jSec.SetConfirmWordForTest("WIPE")
            check("job:13-secure", secMismatch AndAlso secSafe AndAlso secWipeBlocked AndAlso jSec.RunEnabledNow,
                  jSec.CurrentCommand())

            ' 14. unsecure
            Dim jUns = makeJob("rail_job_unsecure")
            jUns.SetTargetForTest("D:\Doc.fd-sec")
            jUns.SetCredentialPairForTest("Secret123", "")
            Dim unsDestKey = FdsecResults.ExitKeyFor("unsecure", 14, "target cannot be created on this PC")
            Dim unsOtherIo = FdsecResults.ExitKeyFor("unsecure", 14, "read error")
            Dim uns20 = FdsecResults.ExitKeyFor("unsecure", 20, "")
            Dim uns21 = FdsecResults.ExitKeyFor("unsecure", 21, "")
            Dim sec20 = FdsecResults.ExitKeyFor("secure", 20, "")
            Dim sec21 = FdsecResults.ExitKeyFor("secure", 21, "")
            check("job:14-unsecure",
                  jUns.RunEnabledNow AndAlso jUns.CurrentCommand().Contains("pe:FILEDO_SHELL_CRED") AndAlso
                  Not jUns.CurrentCommand().Contains("Secret123") AndAlso unsDestKey = "shell_fdsec_dest_name" AndAlso
                  unsOtherIo = "" AndAlso uns20 = "shell_fdsec_credential_or_tamper" AndAlso
                  uns21 = "shell_fdsec_damaged" AndAlso sec20 = "" AndAlso sec21 = "",
                  jUns.CurrentCommand())

            ' 15. reveal
            Dim jRev = makeJob("rail_job_reveal")
            jRev.SetTargetForTest("D:\Doc.fd-sec")
            jRev.SetCredentialPairForTest("Secret123", "")
            Dim revDestKey = FdsecResults.ExitKeyFor("reveal", 14, "target cannot be created on this PC")
            Dim rev20 = FdsecResults.ExitKeyFor("reveal", 20, "")
            Dim rev21 = FdsecResults.ExitKeyFor("reveal", 21, "")
            check("job:15-reveal",
                  jRev.RunEnabledNow AndAlso jRev.CurrentCommand().Contains("reveal pe:FILEDO_SHELL_CRED") AndAlso
                  Not jRev.CurrentCommand().Contains("Secret123") AndAlso revDestKey = "shell_fdsec_dest_name" AndAlso
                  rev20 = "shell_fdsec_credential_or_tamper" AndAlso rev21 = "shell_fdsec_damaged",
                  jRev.CurrentCommand())

            ' FILEDO-0784: Protect result paths, clean reveal-removed verdict, and tailored password notices.
            Dim secOut = FdsecResults.OutputPathsFor("secure",
                "OK D:\Notes\plan.txt -> D:\Notes\plan.fd-sec (suite 2, encrypted, 1.0 KiB, 1 chunks, container 1.2 KiB)" & vbLf &
                "OK D:\Notes\dir -> D:\Notes\my (dir).fd-sec (obfuscation only - NO SECRECY (empty password), folder of 2 entries: 1 files, 1 folders, 10 B, container 1.0 KiB)")
            Dim unsOut = FdsecResults.OutputPathsFor("unsecure",
                "OK D:\Notes\plan.fd-sec -> D:\Notes\report (1).txt (report (1).txt, 1.0 KiB)" & vbLf &
                "OK D:\Notes\dir.fd-sec -> D:\Notes\dir (folder of 2 entries: 1 files, 1 folders, 10 B)")
            Dim secRes As New CliRunResult With {
                .ExitCode = 0, .Verdict = "Done", .Duration = TimeSpan.FromSeconds(1),
                .Output = "OK D:\Notes\plan.txt -> D:\Notes\plan.fd-sec (suite 2, encrypted, 1.0 KiB, 1 chunks, container 1.2 KiB)"
            }
            jSec.ShowResultForTest(secRes)
            Dim unsRes As New CliRunResult With {
                .ExitCode = 0, .Verdict = "Done", .Duration = TimeSpan.FromSeconds(1),
                .Output = "OK D:\Notes\plan.fd-sec -> D:\Notes\plan.txt (plan.txt, 1.0 KiB)"
            }
            jUns.ShowResultForTest(unsRes)
            check("fdsec-verdict-paths",
                  secOut.Count = 2 AndAlso secOut(0) = "D:\Notes\plan.fd-sec" AndAlso secOut(1) = "D:\Notes\my (dir).fd-sec" AndAlso
                  unsOut.Count = 2 AndAlso unsOut(0) = "D:\Notes\report (1).txt" AndAlso unsOut(1) = "D:\Notes\dir" AndAlso
                  jSec.FdsecOutputsTextForTest.Contains("D:\Notes\plan.fd-sec") AndAlso jSec.FdsecOpenFolderButtonCountForTest = 1 AndAlso
                  jUns.FdsecOutputsTextForTest.Contains("D:\Notes\plan.txt") AndAlso jUns.FdsecOpenFolderButtonCountForTest = 1,
                  $"sec={jSec.FdsecOutputsTextForTest} ({jSec.FdsecOpenFolderButtonCountForTest}) uns={jUns.FdsecOutputsTextForTest} ({jUns.FdsecOpenFolderButtonCountForTest})")

            Dim revCleanRes As New CliRunResult With {
                .ExitCode = 0, .Verdict = "Stopped", .Duration = TimeSpan.FromSeconds(5),
                .Output = "Reveal closed (stopped)."
            }
            jRev.ShowResultForTest(revCleanRes)
            Dim revCleanOk = jRev.VerdictGlyphIdForTest = "status.ok" AndAlso
                             jRev.VerdictTextForTest = Localization.T("shell_verdict_done") AndAlso
                             jRev.VerdictReasonTextForTest.Contains(Localization.T("shell_fdsec_reveal_removed"))
            Dim revAbortRes As New CliRunResult With {
                .ExitCode = 16, .Verdict = "Stopped", .Duration = TimeSpan.FromSeconds(1),
                .Output = "Stopped: nothing was revealed."
            }
            jRev.ShowResultForTest(revAbortRes)
            Dim revAbortOk = jRev.VerdictGlyphIdForTest = "status.warning" AndAlso
                             jRev.VerdictTextForTest = Localization.T("shell_verdict_stopped") AndAlso
                             Not jRev.VerdictReasonTextForTest.Contains(Localization.T("shell_fdsec_reveal_removed"))
            check("fdsec-reveal-done", revCleanOk AndAlso revAbortOk,
                  $"clean={revCleanOk} abort={revAbortOk}")

            Dim jSecNote = makeJob("rail_job_secure")
            jSecNote.SetCredentialPairForTest("MyStrongSecret!1", "MyStrongSecret!1")
            Dim secNoDup = jSecNote.CredentialNoticeTextForTest = Localization.T("shell_cred_ok") AndAlso
                           jSecNote.FdsecNoticeTextForTest.IndexOf("recovery", StringComparison.OrdinalIgnoreCase) < 0
            Dim jUnsNotice = makeJob("rail_job_unsecure")
            jUnsNotice.SetCredentialPairForTest("", "")
            Dim unsEmptyNotice = jUnsNotice.CredentialNoticeTextForTest = Localization.T("shell_cred_unlock_empty")
            jUnsNotice.SetCredentialPairForTest("AnyPass", "")
            Dim unsTypedNotice = jUnsNotice.CredentialNoticeTextForTest = ""
            Dim jRevNotice = makeJob("rail_job_reveal")
            jRevNotice.SetCredentialPairForTest("", "")
            Dim revEmptyNotice = jRevNotice.CredentialNoticeTextForTest = Localization.T("shell_cred_unlock_empty")
            jRevNotice.SetCredentialPairForTest("AnyPass", "")
            Dim revTypedNotice = jRevNotice.CredentialNoticeTextForTest = ""
            check("fdsec-cred-notices",
                  secNoDup AndAlso unsEmptyNotice AndAlso unsTypedNotice AndAlso revEmptyNotice AndAlso revTypedNotice,
                  $"secNoDup={secNoDup} unsEmpty={unsEmptyNotice} unsTyped={unsTypedNotice} revEmpty={revEmptyNotice} revTyped={revTypedNotice}")

            ' 16. backup
            Dim jBk = makeJob("rail_job_backup")
            jBk.SetTargetForTest("D:\Photos")
            jBk.SetBackupForTest("D:\Backups", True, False, "6", False, False, True, False, keep:="3", stem:="Photos")
            jBk.SetCredentialPairForTest("BackupPass123", "Mismatch")
            Dim bkMismatch = Not jBk.RunEnabledNow
            jBk.SetCredentialPairForTest("BackupPass123", "BackupPass123")
            check("job:16-backup",
                  bkMismatch AndAlso jBk.RunEnabledNow AndAlso jBk.CurrentCommand().Contains("sec") AndAlso
                  jBk.CurrentCommand().Contains("pe:FILEDO_SHELL_CRED") AndAlso Not jBk.CurrentCommand().Contains("BackupPass123"),
                  jBk.CurrentCommand())

            ' 17. restore
            Dim jRs = makeJob("rail_job_restore")
            jRs.SetTargetForTest("D:\Backups\Photos.fd-sec")
            jRs.SetBackupForTest("D:\Restored", False, False, "", False, False, True, True)
            jRs.SetCredentialPairForTest("BackupPass123", "")
            check("job:17-restore",
                  jRs.RunEnabledNow AndAlso jRs.CurrentCommand().Contains("del y") AndAlso
                  jRs.CurrentCommand().Contains("pe:FILEDO_SHELL_CRED") AndAlso Not jRs.CurrentCommand().Contains("BackupPass123"),
                  jRs.CurrentCommand())

            ' 17b. backup verify
            Dim jBv = makeJob("rail_job_backup_verify")
            jBv.SetTargetForTest("D:\Backups\notes.txt")
            Dim bvBlocked = Not jBv.RunEnabledNow
            jBv.SetTargetForTest("D:\Backups\Photos.zip")
            Dim bvPlainOk = jBv.RunEnabledNow AndAlso jBv.CurrentCommand().Contains("backup verify") AndAlso
                            Not jBv.CurrentCommand().Contains("pe:FILEDO_SHELL_CRED") AndAlso
                            Not jBv.CurrentCommand().Contains(" to ")
            jBv.SetTargetForTest("D:\Backups\Photos.fd-sec")
            jBv.SetCredentialPairForTest("BackupPass123", "")
            check("job:17b-backup-verify",
                  bvBlocked AndAlso bvPlainOk AndAlso jBv.RunEnabledNow AndAlso
                  jBv.CurrentCommand().Contains("backup verify") AndAlso
                  jBv.CurrentCommand().Contains("pe:FILEDO_SHELL_CRED") AndAlso
                  Not jBv.CurrentCommand().Contains("BackupPass123"),
                  jBv.CurrentCommand())

            ' 17c. FILEDO-0821: backup/restore verdict paths, Open folder buttons, auto-compression summary, numbered restore notice, dynamic backup note
            Dim bkNotePanel As New WpfBackupOptionsPanel()
            bkNotePanel.Configure("backup")
            Dim noteDefault = bkNotePanel.NoteTextForTest
            bkNotePanel.SetForTest(True, False, "", False, False, True, False)
            Dim noteSealed = bkNotePanel.NoteTextForTest
            bkNotePanel.SetForTest(False, False, "", False, False, True, False, keep:="3")
            Dim noteGen = bkNotePanel.NoteTextForTest
            bkNotePanel.SetForTest(True, False, "", False, False, True, False, keepDays:="7")
            Dim noteDays = bkNotePanel.NoteTextForTest
            check("job:17c-backup-dynamic-note",
                  noteDefault.Contains(".zip") AndAlso noteSealed.Contains(".fd-sec") AndAlso
                  noteGen = "" AndAlso noteDays = "",
                  $"default={noteDefault.Length} sealed={noteSealed.Contains(".fd-sec")} gen='{noteGen}' days='{noteDays}'")

            Dim jBkRes = makeJob("rail_job_backup")
            jBkRes.ShowResultForTest(New CliRunResult With {
                .ExitCode = 0,
                .Verdict = "Done",
                .Output = "density: level 6 (probe 1.2 s, 10 files, saving 60 %)" & Environment.NewLine &
                          "OK D:\Photos -> D:\Backups\Photos-2612210033.zip (level 6, 10 files, 10.00 MiB -> 4.00 MiB)",
                .ResultInfo = New CliResultInfo With {
                    .Verdict = "Done",
                    .Numbers = New Dictionary(Of String, Object)(StringComparer.Ordinal) From {
                        {"level", 6L},
                        {"probeSeconds", 1.2},
                        {"bytes", 10L * 1024L * 1024L},
                        {"archiveBytes", 4L * 1024L * 1024L}
                    }
                }
            })
            Dim bkOutText = jBkRes.FdsecOutputsTextForTest
            Dim bkOpenBtns = jBkRes.FdsecOpenFolderButtonCountForTest
            Dim sealedPaths = BackupResults.OutputPathsFor("backup",
                "OK -> D:\Backups\Photos-2612210033.fd-sec (sealed, suite 1, encrypted; 10 files, 10 MiB -> container 4 MiB)" & Environment.NewLine &
                "The zip was kept, as asked: D:\Backups\Photos-2612210033.zip - it is NOT protected; anyone who has it can open it.")
            check("job:17d-backup-verdict-card",
                  bkOutText.Contains("D:\Backups\Photos-2612210033.zip") AndAlso
                  bkOutText.Contains("60%") AndAlso bkOpenBtns = 1 AndAlso
                  sealedPaths.Count = 2 AndAlso
                  sealedPaths(0) = "D:\Backups\Photos-2612210033.fd-sec" AndAlso
                  sealedPaths(1) = "D:\Backups\Photos-2612210033.zip",
                  $"out={bkOutText} btns={bkOpenBtns} sealed={sealedPaths.Count}")

            Dim jRsRes = makeJob("rail_job_restore")
            jRsRes.ShowResultForTest(New CliRunResult With {
                .ExitCode = 0,
                .Verdict = "Done",
                .Output = "OK D:\Backups\Work.zip -> D:\Restored\Work-1 (5 files, 2.00 KiB)",
                .ResultInfo = New CliResultInfo With {
                    .Verdict = "Done",
                    .Numbers = New Dictionary(Of String, Object)(StringComparer.Ordinal) From {
                        {"files", 5L},
                        {"bytes", 2048L},
                        {"renamedFiles", 1L}
                    }
                }
            })
            Dim rsOutText = jRsRes.FdsecOutputsTextForTest
            Dim rsOpenBtns = jRsRes.FdsecOpenFolderButtonCountForTest
            check("job:17e-restore-verdict-card",
                  rsOutText.Contains("D:\Restored\Work-1") AndAlso
                  rsOutText.Contains("Work-1") AndAlso
                  rsOutText.Contains("(") AndAlso rsOpenBtns = 1,
                  $"out={rsOutText} btns={rsOpenBtns}")

            ' FILEDO-0371: deleting where there is no Recycle Bin.
            SelfTestRecycleBin.RunChecks(check, host, makeJob)

            ' 18..34. All 17 Disks job pages
            Dim mountedFacts = New ContainerFacts With {.Path = "D:\Vault.fdd", .Read = True, .Protection = DiskProtection.Encrypted, .MountedLetter = "V:", .Clean = True}
            Dim unmountedFacts = New ContainerFacts With {.Path = "D:\Vault.fdd", .Read = True, .Protection = DiskProtection.Encrypted, .MountedLetter = "", .Clean = True}
            Dim obfFacts = New ContainerFacts With {.Path = "D:\Vault.fdd", .Read = True, .Protection = DiskProtection.Obfuscated, .MountedLetter = "", .Clean = True}

            Dim jVdList = makeJob("rail_job_vd_list")
            Dim vd18 = jVdList.RunEnabledNow AndAlso jVdList.CurrentCommand().Contains("vd status json")

            Dim jVdNew = makeJob("rail_job_vd_new")
            jVdNew.SetTargetForTest(Path.Combine(tempDir, "NewDisk.fdd"))
            jVdNew.SetDiskForTest(New DiskOptions With {.Size = "2G", .Profile = "vault"}, "VaultPass!1234", "", "")
            Dim vd19 = jVdNew.RunEnabledNow AndAlso jVdNew.CurrentCommand().Contains("pe:FILEDO_SHELL_CRED") AndAlso Not jVdNew.CurrentCommand().Contains("VaultPass!1234")

            Dim jVdMnt = makeJob("rail_job_vd_mount")
            jVdMnt.SetTargetForTest("D:\Vault.fdd")
            jVdMnt.SetDiskFactsForTest(mountedFacts)
            Dim mntRefusedMounted = Not jVdMnt.RunEnabledNow
            jVdMnt.SetDiskFactsForTest(unmountedFacts)
            jVdMnt.SetDiskForTest(New DiskOptions With {.Letter = "M:"}, "MountPass!123", "", "")
            Dim vd20 = mntRefusedMounted AndAlso jVdMnt.RunEnabledNow AndAlso jVdMnt.CurrentCommand().Contains("pe:FILEDO_SHELL_CRED")

            Dim jVdUnm = makeJob("rail_job_vd_unmount")
            jVdUnm.SetTargetForTest("D:\Vault.fdd")
            jVdUnm.SetDiskFactsForTest(mountedFacts)
            jVdUnm.SetDiskForTest(New DiskOptions With {.NoSave = True}, "", "", "")
            Dim unmBlocked = Not jVdUnm.RunEnabledNow
            jVdUnm.SetDiskForTest(New DiskOptions With {.NoSave = True}, "", "", "DISCARD")
            Dim vd21 = unmBlocked AndAlso jVdUnm.RunEnabledNow AndAlso jVdUnm.CurrentCommand().Contains("nosave")

            Dim jVdInf = makeJob("rail_job_vd_info")
            jVdInf.SetTargetForTest("D:\Vault.fdd")
            Dim vd22 = jVdInf.RunEnabledNow AndAlso jVdInf.CurrentCommand().Contains("info")

            Dim jVdVfy = makeJob("rail_job_vd_verify")
            jVdVfy.SetTargetForTest("D:\Vault.fdd")
            jVdVfy.SetDiskFactsForTest(unmountedFacts)
            jVdVfy.SetDiskForTest(New DiskOptions(), "Pass!123", "", "")
            Dim vd23 = jVdVfy.RunEnabledNow AndAlso jVdVfy.CurrentCommand().Contains("verify")

            Dim jVdExp = makeJob("rail_job_vd_export")
            jVdExp.SetTargetForTest("D:\Vault.fdd")
            jVdExp.SetDiskFactsForTest(unmountedFacts)
            jVdExp.SetDiskForTest(New DiskOptions With {.Dest = Path.Combine(tempDir, "out.img"), .ExportForm = "raw"}, "Pass!123", "", "")
            Dim vd24 = jVdExp.RunEnabledNow AndAlso jVdExp.CurrentCommand().Contains("pe:FILEDO_SHELL_CRED")

            Dim jVdSave = makeJob("rail_job_vd_save")
            jVdSave.SetTargetForTest("D:\Vault.fdd")
            jVdSave.SetDiskFactsForTest(mountedFacts)
            Dim vd25 = jVdSave.RunEnabledNow AndAlso jVdSave.CurrentCommand().Contains("save")

            Dim jVdCmp = makeJob("rail_job_vd_compact")
            jVdCmp.SetTargetForTest("D:\Vault.fdd")
            jVdCmp.SetDiskFactsForTest(mountedFacts)
            Dim cmpMountedBlocked = Not jVdCmp.RunEnabledNow
            jVdCmp.SetDiskFactsForTest(obfFacts)
            Dim vd26 = cmpMountedBlocked AndAlso jVdCmp.RunEnabledNow

            Dim jVdGrow = makeJob("rail_job_vd_grow")
            jVdGrow.SetTargetForTest("D:\Vault.fdd")
            jVdGrow.SetDiskFactsForTest(mountedFacts)
            jVdGrow.SetDiskForTest(New DiskOptions With {.Size = "4G"}, "Pass!123", "", "")
            Dim growMountedBlocked = Not jVdGrow.RunEnabledNow
            jVdGrow.SetDiskFactsForTest(unmountedFacts)
            jVdGrow.SetDiskForTest(New DiskOptions With {.Size = "4G"}, "Pass!123", "", "")
            Dim vd27 = growMountedBlocked AndAlso jVdGrow.RunEnabledNow

            Dim jVdFmt = makeJob("rail_job_vd_format")
            jVdFmt.SetTargetForTest("D:\Vault.fdd")
            jVdFmt.SetDiskFactsForTest(mountedFacts)
            jVdFmt.SetDiskForTest(New DiskOptions With {.FileSystem = "ntfs"}, "Pass!123", "", "FORMAT")
            Dim fmtMountedBlocked = Not jVdFmt.RunEnabledNow
            jVdFmt.SetDiskFactsForTest(unmountedFacts)
            jVdFmt.SetDiskForTest(New DiskOptions With {.FileSystem = "ntfs"}, "Pass!123", "", "")
            Dim fmtNeedWord = Not jVdFmt.RunEnabledNow
            jVdFmt.SetDiskForTest(New DiskOptions With {.FileSystem = "ntfs"}, "Pass!123", "", "FORMAT")
            Dim vd28 = fmtMountedBlocked AndAlso fmtNeedWord AndAlso jVdFmt.RunEnabledNow

            Dim jVdSeal = makeJob("rail_job_vd_seal")
            jVdSeal.SetTargetForTest("D:\Vault.fdd")
            jVdSeal.SetDiskFactsForTest(obfFacts)
            jVdSeal.SetDiskForTest(New DiskOptions With {.Dest = Path.Combine(tempDir, "sealed.fdd"), .NoPass = True}, "", "", "")
            Dim vd29 = jVdSeal.RunEnabledNow AndAlso jVdSeal.CurrentCommand().Contains("seal")

            Dim jVdClone = makeJob("rail_job_vd_clone")
            jVdClone.SetTargetForTest("D:\Vault.fdd")
            jVdClone.SetDiskFactsForTest(obfFacts)
            jVdClone.SetDiskForTest(New DiskOptions With {.Dest = Path.Combine(tempDir, "cloned.fdd")}, "", "", "")
            Dim vd30 = jVdClone.RunEnabledNow AndAlso jVdClone.CurrentCommand().Contains("clone")

            Dim jVdPass = makeJob("rail_job_vd_pass")
            jVdPass.SetTargetForTest("D:\Vault.fdd")
            jVdPass.SetDiskFactsForTest(unmountedFacts)
            jVdPass.SetDiskForTest(New DiskOptions(), "OldPass!123", "NewPass!456", "")
            Dim passEnv = jVdPass.RunEnvironmentForTest()
            Dim vd31 = jVdPass.RunEnabledNow AndAlso passEnv IsNot Nothing AndAlso
                       passEnv.ContainsKey(DiskCommands.CredentialEnvName) AndAlso
                       passEnv.ContainsKey(DiskCommands.NewCredentialEnvName) AndAlso
                       Not jVdPass.CurrentCommand().Contains("OldPass!123") AndAlso
                       Not jVdPass.CurrentCommand().Contains("NewPass!456")

            Dim jVdDst = makeJob("rail_job_vd_destroy")
            jVdDst.SetTargetForTest("D:\Vault.fdd")
            jVdDst.SetDiskFactsForTest(mountedFacts)
            jVdDst.SetDiskForTest(New DiskOptions(), "", "", "DESTROY")
            Dim dstMountedBlocked = Not jVdDst.RunEnabledNow
            jVdDst.SetDiskFactsForTest(unmountedFacts)
            jVdDst.SetDiskForTest(New DiskOptions(), "", "", "")
            Dim dstNeedWord = Not jVdDst.RunEnabledNow
            jVdDst.SetDiskForTest(New DiskOptions(), "", "", "DESTROY")
            Dim vd32 = dstMountedBlocked AndAlso dstNeedWord AndAlso jVdDst.RunEnabledNow

            Dim jVdAuto = makeJob("rail_job_vd_auto")
            jVdAuto.SetTargetForTest("D:\Vault.fdd")
            Dim vd33 = jVdAuto.RunEnabledNow AndAlso jVdAuto.CurrentCommand().Contains("vd auto")

            Dim jVdAdd = makeJob("rail_job_vd_add")
            jVdAdd.SetTargetForTest("D:\Vault.fdd")
            Dim vd34 = jVdAdd.RunEnabledNow AndAlso jVdAdd.CurrentCommand().Contains("vd add")

            check("job:18-34-all-17-disks",
                  vd18 AndAlso vd19 AndAlso vd20 AndAlso vd21 AndAlso vd22 AndAlso vd23 AndAlso
                  vd24 AndAlso vd25 AndAlso vd26 AndAlso vd27 AndAlso vd28 AndAlso vd29 AndAlso
                  vd30 AndAlso vd31 AndAlso vd32 AndAlso vd33 AndAlso vd34,
                  "all 17 Disks job pages verified")

            ' Group C: Command page (#35)
            Dim cmdCtrl As New JobSessionController()
            Dim cmdPage As New WpfCommandPageView(host, cmdCtrl, fakeSession)
            Dim opsOk = True
            For idx = 0 To WpfCommandPageView.Operations.Length - 1
                Dim op = cmdPage.SelectOperation(idx)
                If String.IsNullOrEmpty(op) OrElse String.IsNullOrEmpty(cmdPage.CurrentCommandLine()) OrElse String.IsNullOrEmpty(cmdPage.CurrentHint()) Then
                    opsOk = False
                End If
            Next
            ' pe: redaction & mismatch
            Dim secOpIdx = Array.IndexOf(WpfCommandPageView.Operations, "secure")
            cmdPage.SelectOperation(secOpIdx)
            cmdPage.SetTargetForTest("D:\Doc.txt")
            cmdPage.SetCredentialPairForTest("CmdSecret!99", "CmdSecret!99")
            Dim cmdSecLine = cmdPage.CurrentCommandLine()
            Dim cmdSecCopy = cmdPage.CopyPayload()
            Dim credRedacted = cmdSecLine.Contains("pe:FILEDO_SHELL_CRED") AndAlso
                               Not cmdSecLine.Contains("CmdSecret!99") AndAlso
                               Not cmdSecCopy.Contains("CmdSecret!99")
            Dim mayRemPwd = ShellSettings.MayRemember({"D:\Doc.txt", "secure", "p:CmdSecret!99"})
            Dim mayRemNoHist = ShellSettings.MayRemember({"D:", "speed", "nohist"})
            Dim mayRemClean = ShellSettings.MayRemember({"D:", "speed", "100"})

            ' All 10 typed words + WipeSafety + batch from + reset on line edit
            Dim typedCases As New List(Of Tuple(Of String, String)) From {
                Tuple.Create("filedo.exe " & wipeDir & " wipe -y", "WIPE"),
                Tuple.Create("filedo.exe D:\Dup cd del -y", "DELETE"),
                Tuple.Create("filedo.exe D:\Dup cd move D:\Trash -y", "MOVE"),
                Tuple.Create("filedo.exe D:\Disk.fdd format force", "FORMAT"),
                Tuple.Create("filedo.exe D:\Disk.fdd destroy force", "DESTROY"),
                Tuple.Create("filedo.exe D:\Disk.fdd unmount nosave force", "DISCARD"),
                Tuple.Create("filedo.exe D: recover yes", "RECOVER"),
                Tuple.Create("filedo.exe D: probe fix", "FIX"),
                Tuple.Create("filedo.exe D: probe yes", "PROBE"),
                Tuple.Create("filedo.exe D: clean --yes", "CLEAN")
            }
            Dim all10Ok = True
            For Each tc In typedCases
                If cmdPage.RunEnabledForTest(tc.Item1, "WRONG") OrElse Not cmdPage.RunEnabledForTest(tc.Item1, tc.Item2) Then
                    all10Ok = False
                End If
            Next
            ' Confirmation reset on command line edit
            cmdPage.SetLineForTest("filedo.exe D:\Other wipe -y")
            Dim resetOnEdit = Not cmdPage.RunEnabledForTest("filedo.exe D:\Other wipe -y", "")
            ' Batch from file scanning
            Dim batchFile = Path.Combine(tempDir, "batch.lst")
            File.WriteAllText(batchFile, "# comment" & Environment.NewLine & "filedo.exe " & wipeDir & " wipe -y" & Environment.NewLine)
            Dim batchOk = Not cmdPage.RunEnabledForTest("filedo.exe from """ & batchFile & """", "DELETE") AndAlso
                          cmdPage.RunEnabledForTest("filedo.exe from """ & batchFile & """", "WIPE")
            ' Root block on Command page
            Dim cmdRootBlocked = Not cmdPage.RunEnabledForTest("filedo.exe C:\ wipe -y", "WIPE")

            ' FILEDO-0801: fdsec and disk exit-code explanations on Command page ShowVerdict
            Dim verdictOk = True
            Dim expectLine = Sub(line As String, res As CliRunResult, expected As String)
                                 cmdPage.SetLineForTest(line)
                                 cmdPage.ShowVerdictForTest(res)
                                 If Not cmdPage.VerdictTextForTest.Contains(expected) Then verdictOk = False
                             End Sub
            Dim destExpected = Localization.Format(Localization.T("shell_fdsec_dest_name"), FdsecResults.RefusedCharacters)
            expectLine("filedo.exe D:\Doc.fd-sec reveal pe:FILEDO_SHELL_CRED",
                       New CliRunResult With {.Verdict = "Failed", .ExitCode = 20},
                       Localization.T("shell_fdsec_credential_or_tamper"))
            expectLine("filedo.exe D:\Doc.fd-sec reveal pe:FILEDO_SHELL_CRED",
                       New CliRunResult With {.Verdict = "Failed", .ExitCode = 21},
                       Localization.T("shell_fdsec_damaged"))
            expectLine("filedo.exe D:\Doc.fd-sec unsecure pe:FILEDO_SHELL_CRED",
                       New CliRunResult With {.Verdict = "Not proven", .ExitCode = 14, .Output = "target cannot be created on this PC"},
                       destExpected)
            cmdPage.SetLineForTest("filedo.exe D:\Doc.fd-sec unsecure pe:FILEDO_SHELL_CRED")
            cmdPage.ShowVerdictForTest(New CliRunResult With {.Verdict = "Failed", .ExitCode = 20, .Reason = "shell_verdict_mismatch"})
            If Not cmdPage.VerdictTextForTest.Contains(Localization.T("shell_verdict_mismatch")) OrElse
               cmdPage.VerdictTextForTest.Contains(Localization.T("shell_fdsec_credential_or_tamper")) Then verdictOk = False
            cmdPage.SetLineForTest("filedo.exe D:\Doc.fd-sec secure pe:FILEDO_SHELL_CRED")
            cmdPage.ShowVerdictForTest(New CliRunResult With {.Verdict = "Failed", .ExitCode = 20})
            If cmdPage.VerdictTextForTest.Contains(Localization.T("shell_fdsec_credential_or_tamper")) Then verdictOk = False
            expectLine("filedo.exe vd mount D:\Disk.fdd",
                       New CliRunResult With {.Verdict = "Failed", .ExitCode = 20},
                       Localization.T("vd_exit_3"))
            expectLine("filedo.exe vd chkdsk D:\Disk.fdd",
                       New CliRunResult With {.Verdict = "Failed", .ExitCode = 21},
                       Localization.T("vd_exit_4_chkdsk"))
            expectLine("filedo.exe D:\Disk.fdd shrink",
                       New CliRunResult With {.Verdict = "Failed", .ExitCode = 10, .Output = DiskCommands.OfflineWriterRefusal},
                       Localization.T("vd_exit_2_writer"))
            If cmdPage.VerdictTextForTest.Contains(Localization.T("shell_fdsec_credential_or_tamper")) Then verdictOk = False

            check("command:35-all-gates-and-redaction",
                  opsOk AndAlso credRedacted AndAlso Not mayRemPwd AndAlso Not mayRemNoHist AndAlso mayRemClean AndAlso
                  all10Ok AndAlso resetOnEdit AndAlso batchOk AndAlso cmdRootBlocked AndAlso verdictOk,
                  $"ops={WpfCommandPageView.Operations.Length}, 10words={all10Ok}, batch={batchOk}, rootBlocked={cmdRootBlocked}, verdictOk={verdictOk}")

            ' FILEDO-0854: Preserve Command-page password across live UI language rebuild without persisting to ShellSettings
            Dim prevLangForCred = ShellSettings.LanguageOverride
            Dim prevCmdOp = ShellSettings.CommandPageState("Op")
            Dim prevCmdTarget = ShellSettings.CommandPageState("Target")
            Dim prevCmdDest = ShellSettings.CommandPageState("Dest")
            Dim prevCmdWrap = ShellSettings.CommandPageState("OutputWrap")
            Dim langCtrl As JobSessionController = Nothing
            Try
                ShellSettings.LanguageOverride = "en"
                Localization.ResetShellDict()
                langCtrl = New JobSessionController()
                Dim enPage As New WpfCommandPageView(host, langCtrl, fakeSession)
                enPage.SelectOperation(secOpIdx)
                enPage.SetTargetForTest("D:\LangSwitch.txt")
                enPage.SetCredentialPairForTest("LangSecret!42", "LangSecret!42")
                enPage.SetCredentialRevealedForTest(True)
                enPage.RememberState()

                Dim nothingPersisted = True
                For Each kv In ShellSettings.ValuesForTest
                    If kv.Key IsNot Nothing AndAlso kv.Key.Contains("LangSecret!42") Then nothingPersisted = False
                    Dim sVal = TryCast(kv.Value, String)
                    If sVal IsNot Nothing AndAlso sVal.Contains("LangSecret!42") Then nothingPersisted = False
                    Dim arrVal = TryCast(kv.Value, String())
                    If arrVal IsNot Nothing AndAlso arrVal.Any(Function(x) x IsNot Nothing AndAlso x.Contains("LangSecret!42")) Then
                        nothingPersisted = False
                    End If
                Next

                ShellSettings.LanguageOverride = "ru"
                Localization.ResetShellDict()
                Dim ruPage As New WpfCommandPageView(host, langCtrl, fakeSession)
                Dim retainedOk = (ruPage.CredentialTextForTest = "LangSecret!42") AndAlso
                                 (ruPage.ConfirmTextForTest = "LangSecret!42") AndAlso
                                 ruPage.CredentialRevealedForTest
                Dim ruLine = ruPage.CurrentCommandLine()
                Dim ruPreviewOk = ruLine.Contains("pe:FILEDO_SHELL_CRED") AndAlso Not ruLine.Contains("LangSecret!42")
                Dim ruNoEmptyWarn = ruPage.CredentialNoticeVisibleForTest AndAlso
                                    (ruPage.CredentialNoticeTextForTest = Localization.T("shell_cred_ok")) AndAlso
                                    (ruPage.CredentialNoticeTextForTest <> Localization.T("shell_cred_empty"))

                ' Mismatch warning stays consistent in Russian after language switch rebuild
                ruPage.SetCredentialPairForTest("LangSecret!42", "WrongConfirm")
                ruPage.SetCredentialRevealedForTest(False)
                ShellSettings.LanguageOverride = "en"
                Localization.ResetShellDict()
                Dim enMismatchPage As New WpfCommandPageView(host, langCtrl, fakeSession)
                Dim mismatchOk = enMismatchPage.CredentialNoticeVisibleForTest AndAlso
                                 (enMismatchPage.CredentialNoticeTextForTest = Localization.T("shell_cred_mismatch")) AndAlso
                                 Not enMismatchPage.CredentialRevealedForTest

                ' Clearing on non-credential operation change
                Dim speedOpIdx = Array.IndexOf(WpfCommandPageView.Operations, "speed")
                enMismatchPage.SelectOperation(speedOpIdx)
                Dim clearedOnOpChange = (langCtrl.GetCommandCredential() Is Nothing)

                ' Explicit PendingCommandOp handoff clears stale volatile credential
                enMismatchPage.SelectOperation(secOpIdx)
                enMismatchPage.SetCredentialPairForTest("TempPass!1", "TempPass!1")
                enMismatchPage.RememberState()
                langCtrl.PendingCommandOp = "secure"
                Dim handoffPage As New WpfCommandPageView(host, langCtrl, fakeSession)
                Dim clearedOnHandoff = (langCtrl.GetCommandCredential() Is Nothing) AndAlso
                                       (handoffPage.CredentialTextForTest = "") AndAlso
                                       handoffPage.CredentialNoticeVisibleForTest AndAlso
                                       (handoffPage.CredentialNoticeTextForTest = Localization.T("shell_cred_empty"))

                ' Clearing on Dispose (window close / shutdown contract)
                handoffPage.SetCredentialPairForTest("DisposePass!2", "DisposePass!2")
                langCtrl.Dispose()
                Dim clearedOnDispose = (langCtrl.GetCommandCredential() Is Nothing)
                langCtrl = Nothing

                check("command:preserve-credential-on-language-switch",
                      nothingPersisted AndAlso retainedOk AndAlso ruPreviewOk AndAlso ruNoEmptyWarn AndAlso
                      mismatchOk AndAlso clearedOnOpChange AndAlso clearedOnHandoff AndAlso clearedOnDispose,
                      $"noPersist={nothingPersisted}, retained={retainedOk}, preview={ruPreviewOk}, noEmptyWarn={ruNoEmptyWarn}, mismatch={mismatchOk}, opClear={clearedOnOpChange}, handoffClear={clearedOnHandoff}, disposeClear={clearedOnDispose}")
            Finally
                langCtrl?.Dispose()
                ShellSettings.LanguageOverride = prevLangForCred
                ShellSettings.SetCommandPageState("Op", prevCmdOp)
                ShellSettings.SetCommandPageState("Target", prevCmdTarget)
                ShellSettings.SetCommandPageState("Dest", prevCmdDest)
                ShellSettings.SetCommandPageState("OutputWrap", prevCmdWrap)
                Localization.ResetShellDict()
            End Try

            ' FILEDO-0876: Command builder flag labels/tooltips (all 5 locales) and output wrap toggle state
            Dim prevLang0876 = ShellSettings.LanguageOverride
            Dim prevOp0876 = ShellSettings.CommandPageState("Op")
            Dim prevTarget0876 = ShellSettings.CommandPageState("Target")
            Dim prevDest0876 = ShellSettings.CommandPageState("Dest")
            Dim prevWrap0876 = ShellSettings.CommandPageState("OutputWrap")
            Dim flagsWrapOk = True
            Dim flagsWrapDetail = ""
            Try
                Dim requiredKeys0876 As String() = {
                    "cmd_flag_short", "cmd_flag_del", "cmd_flag_del_original", "cmd_flag_del_container", "cmd_flag_del_archive",
                    "fl_del_original", "fl_del_container", "fl_del_archive",
                    "cmd_flag_nodel", "cmd_flag_max", "cmd_flag_verify", "cmd_flag_yes", "cmd_flag_fix", "cmd_flag_format",
                    "cmd_flag_all_users", "cmd_flag_wipe", "cmd_flag_rename", "cmd_flag_here", "cmd_flag_rw", "cmd_flag_keep",
                    "cmd_flag_resume", "cmd_flag_turbo", "cmd_flag_background", "cmd_flag_verified", "cmd_flag_nohist", "cmd_flag_force",
                    "fl_force", "shell_cmd_wrap_output", "shell_cmd_wrap_output_tip"
                }
                For Each lang0876 In Localization.Languages
                    Dim ownKeys = Localization.OwnKeysForTest(lang0876)
                    Dim d0876 = Localization.GetDict(lang0876)
                    For Each rk In requiredKeys0876
                        If Not ownKeys.Contains(rk) OrElse Not d0876.ContainsKey(rk) OrElse String.IsNullOrWhiteSpace(d0876(rk)) Then
                            flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:missing:{rk}; "
                        End If
                    Next
                    ShellSettings.LanguageOverride = lang0876
                    ShellSettings.SetCommandPageState("OutputWrap", "")
                    Localization.ResetShellDict()
                    Dim p0876 As New WpfCommandPageView(host, New JobSessionController(), fakeSession)
                    For opIdx = 0 To WpfCommandPageView.Operations.Length - 1
                        Dim opName = p0876.SelectOperation(opIdx)
                        Dim entries = p0876.VisibleFlagEntriesForTest()
                        For Each ent In entries
                            If String.IsNullOrWhiteSpace(ent.Item1) OrElse String.IsNullOrWhiteSpace(ent.Item2) Then
                                flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:{opName}:empty; "
                            ElseIf ent.Item3 AndAlso ent.Item1.IndexOf("("c) <= 0 Then
                                flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:{opName}:notoken:{ent.Item1}; "
                            End If
                        Next
                        Select Case opName
                            Case "speed", "test", "fill"
                                If Not entries.Any(Function(e) e.Item1.Contains(d0876("cmd_flag_del")) AndAlso e.Item1.Contains("(del)") AndAlso e.Item2 = d0876("fl_del")) Then
                                    flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:{opName}:del-tip; "
                                End If
                            Case "secure"
                                If Not entries.Any(Function(e) e.Item1.Contains(d0876("cmd_flag_del_original")) AndAlso e.Item1.Contains("(del)") AndAlso e.Item2 = d0876("fl_del_original")) Then
                                    flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:secure:del-tip; "
                                End If
                            Case "unsecure"
                                If Not entries.Any(Function(e) e.Item1.Contains(d0876("cmd_flag_del_container")) AndAlso e.Item1.Contains("(del)") AndAlso e.Item2 = d0876("fl_del_container")) OrElse
                                   Not entries.Any(Function(e) e.Item1.Contains("(here)") AndAlso e.Item2 = d0876("fl_here")) Then
                                    flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:unsecure:tips; "
                                End If
                            Case "restore"
                                If Not entries.Any(Function(e) e.Item1.Contains(d0876("cmd_flag_del_archive")) AndAlso e.Item1.Contains("(del)") AndAlso e.Item2 = d0876("fl_del_archive")) Then
                                    flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:restore:del-tip; "
                                End If
                            Case "wipe"
                                If Not entries.Any(Function(e) e.Item1.Contains(d0876("cmd_flag_force")) AndAlso e.Item1.Contains("(-y)")) Then
                                    flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:wipe:force; "
                                End If
                            Case "backup"
                                If Not entries.Any(Function(e) e.Item1.Contains(d0876("cmd_flag_force")) AndAlso e.Item1.Contains("(y)")) Then
                                    flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:backup:force; "
                                End If
                            Case "archive"
                                If Not entries.Any(Function(e) e.Item1.Contains(d0876("cmd_flag_force")) AndAlso e.Item1.Contains("(--yes)")) Then
                                    flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:archive:force; "
                                End If
                            Case "fdsec register"
                                If entries.Any(Function(e) e.Item1.Contains("(-all-users)") AndAlso e.Item2.Contains("HKLM")) Then
                                    flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:fdsec-register:hklm; "
                                End If
                            Case "mirror"
                                If Not entries.Any(Function(e) e.Item1.Contains("(--verify)")) Then
                                    flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:mirror:verify-token; "
                                End If
                            Case "attrib"
                                If Not entries.Any(Function(e) e.Item1.Contains("(--recurse)")) Then
                                    flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:attrib:recurse-token; "
                                End If
                            Case "cd"
                                If Not entries.Any(Function(e) e.Item1 = d0876("shell_dup_quiet")) Then
                                    flagsWrapOk = False : flagsWrapDetail &= $"{lang0876}:cd:quiet; "
                                End If
                        End Select
                    Next
                Next

                ' Output wrap toggle: default off, toggle on/off, preserve text/selection/tail-follow, persist across language rebuild.
                ShellSettings.LanguageOverride = "en"
                ShellSettings.SetCommandPageState("OutputWrap", "")
                Localization.ResetShellDict()
                Dim wrapPageEn As New WpfCommandPageView(host, New JobSessionController(), fakeSession)
                Dim wrapDefaultOff = (Not wrapPageEn.OutputWrapCheckForTest.IsChecked.GetValueOrDefault()) AndAlso (Not wrapPageEn.IsOutputWrappedForTest)
                Dim longLine = "Destination: D:\VeryLongFolderNameForWrapCheck\SubfolderAlpha\SubfolderBeta\SubfolderGamma\finished-output-archive.fd-sec"
                wrapPageEn.LogViewForTest.Append(longLine)
                wrapPageEn.OutputWrapCheckForTest.IsChecked = True
                Dim wrapTurnedOn = wrapPageEn.IsOutputWrappedForTest
                Dim allBefore = wrapPageEn.LogViewForTest.GetAllText()
                wrapPageEn.LogViewForTest.SelectAll()
                Dim selWrap = wrapPageEn.LogViewForTest.GetSelectedText()
                Dim tailOn = wrapPageEn.LogViewForTest.FollowsTail
                wrapPageEn.RememberState()

                ShellSettings.LanguageOverride = "ru"
                Localization.ResetShellDict()
                Dim wrapPageRu As New WpfCommandPageView(host, New JobSessionController(), fakeSession)
                Dim wrapPersistedRu = wrapPageRu.OutputWrapCheckForTest.IsChecked.GetValueOrDefault() AndAlso
                                      wrapPageRu.IsOutputWrappedForTest AndAlso
                                      (TryCast(wrapPageRu.OutputWrapCheckForTest.Content, System.Windows.Controls.TextBlock)?.Text = Localization.T("shell_cmd_wrap_output"))

                wrapPageEn.OutputWrapCheckForTest.IsChecked = False
                Dim wrapTurnedOff = (Not wrapPageEn.IsOutputWrappedForTest) AndAlso
                                    wrapPageEn.LogViewForTest.GetAllText().Contains(longLine) AndAlso
                                    wrapPageEn.LogViewForTest.FollowsTail

                If Not (wrapDefaultOff AndAlso wrapTurnedOn AndAlso allBefore.Contains(longLine) AndAlso selWrap.Contains(longLine) AndAlso tailOn AndAlso wrapPersistedRu AndAlso wrapTurnedOff) Then
                    flagsWrapOk = False
                    flagsWrapDetail &= $"wrap(def={wrapDefaultOff},on={wrapTurnedOn},all={allBefore.Contains(longLine)},sel={selWrap.Contains(longLine)},tail={tailOn},ru={wrapPersistedRu},off={wrapTurnedOff})"
                End If
            Finally
                ShellSettings.LanguageOverride = prevLang0876
                ShellSettings.SetCommandPageState("Op", prevOp0876)
                ShellSettings.SetCommandPageState("Target", prevTarget0876)
                ShellSettings.SetCommandPageState("Dest", prevDest0876)
                ShellSettings.SetCommandPageState("OutputWrap", prevWrap0876)
                Localization.ResetShellDict()
            End Try
            check("command:flags-labels-tooltips-and-output-wrap",
                  flagsWrapOk,
                  If(flagsWrapOk, "5 locales x all ops flag labels/tooltips + wrap toggle verified", flagsWrapDetail))

            ' Group D: 100,000-line streaming output responsiveness (#36)
            Dim streamCtrl As New JobSessionController()
            Dim streamView As New KitLogView("StreamTest") With {
                .MaxLines = LogStreamHub.MaxBufferedLines,
                .Width = 700,
                .Height = 240
            }
            streamView.Measure(New Size(700, 240))
            streamView.Arrange(New Rect(0, 0, 700, 240))
            AddHandler streamCtrl.JobRun.LogHub.BatchAppended, Sub(batch) streamView.AppendLines(batch)
            AddHandler streamCtrl.JobRun.LogHub.Cleared, Sub() streamView.Clear()

            Dim totalLines = 100000
            Dim maxStallMs As Double = 0.0
            Dim lastBeat = Stopwatch.GetTimestamp()
            Dim swStream = Stopwatch.StartNew()
            Dim frame As New DispatcherFrame()
            Dim beatTimer As New DispatcherTimer(TimeSpan.FromMilliseconds(15), DispatcherPriority.Send,
                Sub()
                    Dim nowTicks = Stopwatch.GetTimestamp()
                    Dim gapMs = (nowTicks - lastBeat) * 1000.0 / Stopwatch.Frequency
                    If gapMs > maxStallMs Then maxStallMs = gapMs
                    lastBeat = nowTicks
                End Sub, Dispatcher.CurrentDispatcher)
            beatTimer.Start()
            streamCtrl.JobRun.LogHub.Start()

            Dim producer = Task.Run(
                Sub()
                    Dim chunk As New List(Of String)(500)
                    For idx = 1 To totalLines
                        chunk.Add($"[{idx:000000}] stream payload line for 100k responsiveness check")
                        If chunk.Count >= 500 Then
                            streamCtrl.JobRun.LogHub.EnqueueMany(chunk)
                            chunk.Clear()
                        End If
                    Next
                    If chunk.Count > 0 Then streamCtrl.JobRun.LogHub.EnqueueMany(chunk)
                End Sub)

            Dim uiDisp = Dispatcher.CurrentDispatcher
            Task.Run(
                Async Function()
                    Await producer
                    Await uiDisp.BeginInvoke(DispatcherPriority.Background,
                                             Sub()
                                                 streamCtrl.JobRun.LogHub.Stop()
                                                 frame.Continue = False
                                             End Sub)
                End Function)
            Dispatcher.PushFrame(frame)
            beatTimer.Stop()
            swStream.Stop()

            Dim allTxt = streamView.GetAllText()
            ' Copy all puts exactly GetAllText on the clipboard. The clipboard of the person at this PC is left
            ' alone here (FILEDO-1371): writing it is tested in Sza.UiKit, and a busy one is no defect of this page.
            check("streaming:36-100k-lines-responsive",
                  streamCtrl.JobRun.LogHub.TotalReceivedLines = totalLines AndAlso
                  streamView.LineCount > 0 AndAlso streamView.LineCount <= streamView.MaxLines AndAlso
                  streamView.FollowsTail AndAlso allTxt.Contains("[100000]") AndAlso maxStallMs < 500.0,
                  $"lines={totalLines}, retained={streamView.LineCount}, follows={streamView.FollowsTail}, last={allTxt.Contains("[100000]")}, maxStallMs={maxStallMs:0.0}, elapsedMs={swStream.ElapsedMilliseconds}")

            ' Group E: Runner / EventStream / RunExplanation (#37)
            Dim judgeReason = ""
            Dim j1 = CliRunner.Judge(0, New CliResultInfo With {.Verdict = "Passed"}, False, 0, judgeReason) = "Passed"
            Dim j2 = CliRunner.Judge(1, New CliResultInfo With {.Verdict = "Failed"}, False, 0, judgeReason) = "Failed"
            Dim j3 = CliRunner.Judge(16, New CliResultInfo With {.Verdict = "Stopped"}, True, 0, judgeReason) = "Stopped"
            Dim j4 = CliRunner.Judge(0, New CliResultInfo With {.Verdict = "Failed"}, False, 0, judgeReason) = "Not proven" AndAlso judgeReason = "shell_verdict_mismatch"
            Dim j5 = CliRunner.Judge(0, New CliResultInfo With {.Verdict = "Passed"}, False, 99, judgeReason) = "Not proven" AndAlso judgeReason = "shell_channel_unsupported"
            Dim j6 = CliRunner.Judge(20, New CliResultInfo With {.Verdict = "Failed"}, False, 0, judgeReason) = "Failed"
            Dim j7 = CliRunner.Judge(22, New CliResultInfo With {.Verdict = "Not proven"}, False, 0, judgeReason) = "Not proven"
            Dim j8 = CliRunner.Judge(3, New CliResultInfo With {.Verdict = "Failed"}, False, 0, judgeReason) = "Not proven" AndAlso judgeReason = "shell_verdict_mismatch"
            Dim diskKeysOk = DiskCommands.ExitKey(10) = "vd_exit_2" AndAlso
                             DiskCommands.ExitKey(20) = "vd_exit_3" AndAlso
                             DiskCommands.ExitKey(21) = "vd_exit_4" AndAlso
                             DiskCommands.ExitKey(14) = "vd_exit_5" AndAlso
                             DiskCommands.ExitKey(22) = "vd_exit_6" AndAlso
                             DiskCommands.ExitKey(23) = "vd_exit_7" AndAlso
                             DiskCommands.ExitKey(24) = "vd_exit_8"
            j4 = j4 AndAlso j6 AndAlso j7 AndAlso j8 AndAlso diskKeysOk

            Dim red1 = CliRunner.RedactCommandArgs({"D:\a.txt", "secure", "p:hunter2", "pe:FILEDO_SHELL_CRED"})
            Dim redOk = red1.SequenceEqual({"D:\a.txt", "secure", "p:***", "pe:FILEDO_SHELL_CRED"})

            Dim explainOk = True
            Dim explainSamples As New List(Of Tuple(Of String, Dictionary(Of String, Object))) From {
                Tuple.Create(RunExplanation.DestinationName, New Dictionary(Of String, Object)()),
                Tuple.Create(RunExplanation.FillInsufficientSpace, New Dictionary(Of String, Object) From {{"fileBytes", 1024L * 1024L}, {"freeBytes", 512L * 1024L}, {"reserveBytes", 256L * 1024L}}),
                Tuple.Create(RunExplanation.TestInsufficientSpace, New Dictionary(Of String, Object) From {{"requiredBytes", 104857600L}, {"availableBytes", 10485760L}}),
                Tuple.Create(RunExplanation.ContainerInsufficientSpace, New Dictionary(Of String, Object) From {{"freeBytes", 1048576L}, {"neededBytes", 5242880L}}),
                Tuple.Create(RunExplanation.VolumeFull, New Dictionary(Of String, Object)()),
                Tuple.Create(RunExplanation.FileInUse, New Dictionary(Of String, Object)()),
                Tuple.Create("unknown-token", New Dictionary(Of String, Object)())
            }
            For Each lang In Localization.Languages
                Dim d = Localization.GetDict(lang)
                Dim ci = CultureInfo.GetCultureInfo(lang)
                For Each exSample In explainSamples
                    Dim r As New CliRunResult With {.Verdict = "Not proven", .ErrorReason = exSample.Item1, .ErrorDetails = exSample.Item2}
                    If String.IsNullOrWhiteSpace(RunExplanation.SentenceFor(r, d, ci)) Then explainOk = False
                Next
            Next

            Dim bag As New Dictionary(Of String, Object) From {
                {"files", 42},
                {"empty", Nothing},
                {"nested", New Dictionary(Of String, Object) From {{"a", 1}}},
                {"arr", New List(Of Object) From {1, 2}},
                {"rate", "100 MB/s"}
            }
            Dim numLines = WpfJobPageView.ResultNumberLines(bag)
            check("engine:37-judge-redact-explain",
                  j1 AndAlso j2 AndAlso j3 AndAlso j4 AndAlso j5 AndAlso redOk AndAlso explainOk AndAlso numLines.Count = 2,
                  $"judge=5/5, redact={redOk}, explain5langs={explainOk}, numLines={numLines.Count}")

            ' Group F: Active-run survival, busy refusal, unread verdict & KeepInput (#38)
            Dim lifeCtrl As New JobSessionController()
            lifeCtrl.JobRun.BeginSyntheticRunForTest("rail_job_speed", "Speed", "speed", pageVisible:=True)
            lifeCtrl.JobRun.LogHub.Enqueue("speed run line 1")
            lifeCtrl.JobRun.LogHub.FlushNow()
            ' Switch away to Settings/History/Command (pageVisible = False)
            lifeCtrl.JobRun.SetActiveJobVisible("rail_job_speed", False)
            Dim busyMsg = ""
            Dim refusedSwitch = Not lifeCtrl.CanSwitchToJob("rail_job_wipe", busyMsg) AndAlso busyMsg <> ""
            Dim allowedSame = lifeCtrl.CanSwitchToJob("rail_job_speed", busyMsg)
            Dim statusWhileAway = lifeCtrl.StatusLineNow()
            ' Run completes while away
            lifeCtrl.JobRun.CompleteSyntheticRunForTest(New CliRunResult With {.Verdict = "Passed", .ExitCode = 0, .Duration = TimeSpan.FromSeconds(3)}, pageVisible:=False)
            Dim unreadFlag = lifeCtrl.JobRun.HasUnreadVerdict
            Dim statusUnread = lifeCtrl.StatusLineNow()
            ' Re-open speed page -> verdict shown & unread cleared on Loaded
            Dim resumedView As New WpfJobPageView(host, lifeCtrl, "rail_job_speed", fakeSession)
            Dim verdictShown = resumedView.VerdictTextForTest
            lifeCtrl.JobRun.SetActiveJobVisible("rail_job_speed", True)
            Dim clearedAfterVisit = Not lifeCtrl.JobRun.HasUnreadVerdict

            ' KeepInput non-sensitive survival + credential/confirmation non-retention
            Dim keepCtrl As New JobSessionController()
            Dim jSecKeep = New WpfJobPageView(host, keepCtrl, "rail_job_secure", fakeSession)
            jSecKeep.SetTargetForTest("D:\KeepMe.txt")
            jSecKeep.SetCredentialPairForTest("TopSecret!123", "TopSecret!123")
            jSecKeep.SetFdsecDispositionForTest("wipe")
            jSecKeep.SetConfirmWordForTest("WIPE")
            jSecKeep.SaveKeptInputNowForTest()
            Dim jSecBack = New WpfJobPageView(host, keepCtrl, "rail_job_secure", fakeSession)
            Dim keptTargetOk = jSecBack.CurrentCommand().Contains("D:\KeepMe.txt")
            Dim credCleared = (jSecBack.CredentialTextForTest = "") AndAlso (jSecBack.ConfirmTextForTest = "")

            check("lifecycle:38-survival-verdict-keepinput",
                  refusedSwitch AndAlso allowedSame AndAlso statusWhileAway IsNot Nothing AndAlso
                  unreadFlag AndAlso statusUnread IsNot Nothing AndAlso verdictShown <> "" AndAlso
                  clearedAfterVisit AndAlso keptTargetOk AndAlso credCleared,
                  $"refusedOther={refusedSwitch}, unread={unreadFlag}, verdict='{verdictShown}', keptTarget={keptTargetOk}, secretCleared={credCleared}")

            ' Verdict card localized numbers, IEC byte formatting & exported report path (#39, FILEDO-0779)
            Dim checkBag As New Dictionary(Of String, Object) From {
                {"checkedFiles", 7L}, {"damagedFiles", 0L}, {"knownDamagedFiles", 0L},
                {"newlyDamagedFiles", 0L}, {"onlineOnlyFiles", 0L}, {"skippedGoodFiles", 0L},
                {"totalFiles", 7L}, {"unreadableEntries", 0L}, {"unverifiedFiles", 1L}
            }
            Dim sizesBag As New Dictionary(Of String, Object) From {
                {"rootFilesBytes", 0L}, {"rootFilesCount", 0L}, {"shownFolders", 4L},
                {"subfolderCount", 4L}, {"totalBytes", 10748136L}, {"totalFiles", 7L},
                {"totalFolders", 5L}, {"unreadableEntries", 0L}
            }
            Dim hashBag As New Dictionary(Of String, Object) From {
                {"hashedBytes", 160L}, {"hashedFiles", 1L}, {"unreadableEntries", 0L}
            }
            Dim fallbackBag As New Dictionary(Of String, Object) From {
                {"customMetricBytes", 2048L}, {"extraCheckCount", 3L}
            }
            Dim localesOk = True
            Dim rawForbidden = {"checkedFiles", "damagedFiles", "unverifiedFiles", "rootFilesBytes", "totalBytes", "hashedBytes", "unreadableEntries"}
            For Each lang In Localization.Languages
                Dim d = Localization.GetDict(lang)
                Dim chkLines = WpfJobPageView.ResultNumberLines(checkBag, d)
                Dim szLines = WpfJobPageView.ResultNumberLines(sizesBag, d)
                Dim hsLines = WpfJobPageView.ResultNumberLines(hashBag, d)
                Dim joined = String.Join(vbLf, chkLines.Concat(szLines).Concat(hsLines))
                For Each rawKey In rawForbidden
                    If joined.Contains(rawKey) Then localesOk = False
                Next
                If Not szLines.Any(Function(l) l.Contains("10.25 MiB")) Then localesOk = False
                If Not szLines.Any(Function(l) l.EndsWith(": 0 B")) Then localesOk = False
                If Not hsLines.Any(Function(l) l.EndsWith(": 160 B")) Then localesOk = False
                Dim dmgLine = chkLines.FirstOrDefault(Function(l) l.StartsWith(d("res_num_damaged_files") & ": "))
                Dim unvLine = chkLines.FirstOrDefault(Function(l) l.StartsWith(d("res_num_unverified_files") & ": "))
                If String.IsNullOrEmpty(dmgLine) OrElse String.IsNullOrEmpty(unvLine) OrElse d("res_num_damaged_files") = d("res_num_unverified_files") Then
                    localesOk = False
                End If
            Next
            Dim fbLines = WpfJobPageView.ResultNumberLines(fallbackBag, Localization.GetDict("en"))
            Dim fallbackOk = fbLines.Contains("Custom metric bytes: 2.00 KiB") AndAlso fbLines.Contains("Extra check count: 3")

            Dim repCtrl As New JobSessionController()
            repCtrl.JobRun.BeginSyntheticRunForTest("rail_job_damaged", "Check", "check", pageVisible:=False)
            Dim repResult As New CliRunResult With {
                .Verdict = "Passed",
                .ExitCode = 0,
                .Duration = TimeSpan.FromSeconds(1),
                .ResultInfo = New CliResultInfo With {
                    .Verdict = "Passed",
                    .Numbers = sizesBag,
                    .Reports = New List(Of String) From {"C:\Temp\check-report.csv"}
                }
            }
            repCtrl.JobRun.CompleteSyntheticRunForTest(repResult, pageVisible:=False)
            Dim repView As New WpfJobPageView(host, repCtrl, "rail_job_damaged", fakeSession)
            Dim repNumText = repView.ResultNumbersTextForTest
            Dim repPathText = repView.ExportedReportsTextForTest
            Dim repBtnCount = repView.ExportedReportButtonCountForTest
            Dim cardOk = repNumText.Contains("10.25 MiB") AndAlso Not repNumText.Contains("totalBytes") AndAlso
                         repPathText.Contains("C:\Temp\check-report.csv") AndAlso repBtnCount = 2

            check("verdict-card:39-localized-numbers-and-report",
                  localesOk AndAlso fallbackOk AndAlso cardOk,
                  $"locales5={localesOk}, fallback={fallbackOk}, card={cardOk}, btns={repBtnCount}")

            ' Result card output expander & stopped capacity summary (#40, FILEDO-0851)
            Dim npCtrl As New JobSessionController()
            npCtrl.JobRun.BeginSyntheticRunForTest("rail_job_capacity", "Capacity", "test", pageVisible:=False)
            npCtrl.JobRun.CompleteSyntheticRunForTest(New CliRunResult With {
                .Verdict = "Not proven",
                .ExitCode = 11,
                .Duration = TimeSpan.FromSeconds(1)
            }, pageVisible:=False)
            Dim npView As New WpfJobPageView(host, npCtrl, "rail_job_capacity", fakeSession)
            Dim npShownOk = npView.ToggleOutputButtonVisibleForTest AndAlso
                            npView.ToggleOutputAutomationIdForTest = "help:output" AndAlso
                            npView.ToggleOutputButtonTextForTest = Localization.T("shell_btn_show_output") AndAlso
                            Not npView.RawOutputDrawerVisibleForTest AndAlso
                            npView.VerdictReasonTextForTest.Contains(Localization.T("shell_why_generic"))
            npView.ClickToggleOutputForTest()
            Dim npOpenOk = npView.RawOutputDrawerVisibleForTest AndAlso
                           npView.ToggleOutputButtonTextForTest = Localization.T("shell_btn_hide_output")
            npView.ClickToggleOutputForTest()
            Dim npCloseOk = Not npView.RawOutputDrawerVisibleForTest AndAlso
                            npView.ToggleOutputButtonTextForTest = Localization.T("shell_btn_show_output")
            npView.ClickToggleOutputForTest()
            npView.ClickChangeSettingsForTest()
            Dim npResetOk = Not npView.ToggleOutputButtonVisibleForTest AndAlso
                            Not npView.RawOutputDrawerVisibleForTest AndAlso
                            npView.ToggleOutputButtonTextForTest = Localization.T("shell_btn_show_output")

            Dim stCtrl As New JobSessionController()
            stCtrl.JobRun.BeginSyntheticRunForTest("rail_job_capacity", "Capacity", "test", pageVisible:=False)
            stCtrl.JobRun.CompleteSyntheticRunForTest(New CliRunResult With {
                .Verdict = "Stopped",
                .ExitCode = 16,
                .Duration = TimeSpan.FromSeconds(4),
                .ResultInfo = New CliResultInfo With {
                    .Verdict = "Stopped",
                    .Numbers = New Dictionary(Of String, Object) From {
                        {"filesWritten", 3L},
                        {"bytesWritten", 314572800L},
                        {"filesDeleted", 3L},
                        {"filesNotDeleted", 0L}
                    }
                }
            }, pageVisible:=False)
            Dim stView As New WpfJobPageView(host, stCtrl, "rail_job_capacity", fakeSession)
            Dim stNum = stView.ResultNumbersTextForTest
            Dim stNumsOk = stNum.Contains(Localization.T("res_num_files_written") & ": 3") AndAlso
                           stNum.Contains(Localization.T("res_num_bytes_written") & ": 300.00 MiB") AndAlso
                           stNum.Contains(Localization.T("res_num_files_deleted") & ": 3") AndAlso
                           stNum.Contains(Localization.T("res_num_files_not_deleted") & ": 0")
            Dim stCleanMsgOk = stView.VerdictReasonTextForTest.Contains(Localization.T("shell_stopped_files_removed"))
            Dim stBtnOk = stView.ToggleOutputButtonVisibleForTest AndAlso
                          stView.ToggleOutputAutomationIdForTest = "help:output" AndAlso
                          Not stView.RawOutputDrawerVisibleForTest
            stView.ClickToggleOutputForTest()
            stBtnOk = stBtnOk AndAlso stView.RawOutputDrawerVisibleForTest AndAlso
                      stView.ToggleOutputButtonTextForTest = Localization.T("shell_btn_hide_output")

            Dim stLeftView = makeJob("rail_job_capacity")
            stLeftView.ShowResultForTest(New CliRunResult With {
                .Verdict = "Stopped",
                .ExitCode = 16,
                .Duration = TimeSpan.FromSeconds(4),
                .ResultInfo = New CliResultInfo With {
                    .Verdict = "Stopped",
                    .Numbers = New Dictionary(Of String, Object) From {
                        {"filesWritten", 3L},
                        {"bytesWritten", 314572800L},
                        {"filesDeleted", 2L},
                        {"filesNotDeleted", 1L}
                    },
                    .FilesLeft = New List(Of String) From {"E:\FILL_002.tmp"}
                }
            })
            Dim stLeftOk = stLeftView.ToggleOutputButtonVisibleForTest AndAlso
                           Not stLeftView.VerdictReasonTextForTest.Contains(Localization.T("shell_stopped_files_removed"))

            Dim stOtherView = makeJob("rail_job_damaged")
            stOtherView.ShowResultForTest(New CliRunResult With {
                .Verdict = "Stopped",
                .ExitCode = 16,
                .Duration = TimeSpan.FromSeconds(2)
            })
            Dim stOtherOk = stOtherView.ToggleOutputButtonVisibleForTest AndAlso
                            Not stOtherView.VerdictReasonTextForTest.Contains(Localization.T("shell_stopped_files_removed"))

            Dim inspView = makeJob("rail_job_inspect")
            inspView.ShowResultForTest(New CliRunResult With {
                .Verdict = "Done",
                .ExitCode = 0,
                .Duration = TimeSpan.FromSeconds(1)
            })
            Dim inspOk = inspView.ToggleOutputButtonVisibleForTest AndAlso
                         inspView.RawOutputDrawerVisibleForTest AndAlso
                         inspView.ToggleOutputButtonTextForTest = Localization.T("shell_btn_hide_output")

            check("verdict-card:40-output-expander-and-stopped-summary",
                  npShownOk AndAlso npOpenOk AndAlso npCloseOk AndAlso npResetOk AndAlso
                  stNumsOk AndAlso stCleanMsgOk AndAlso stBtnOk AndAlso stLeftOk AndAlso stOtherOk AndAlso inspOk,
                  $"np={npShownOk}/{npOpenOk}/{npCloseOk}/{npResetOk}, st={stNumsOk}/{stCleanMsgOk}/{stBtnOk}, left={stLeftOk}, other={stOtherOk}, insp={inspOk}")

            ' Target info result card details (#41, FILEDO-0852)
            Dim devInfoBag As New Dictionary(Of String, Object) From {
                {"volumeName", "007"},
                {"fileSystem", "NTFS"},
                {"diskModel", "Test NVMe"},
                {"substTarget", "C:\Temp\Drive"},
                {"totalBytes", 107374182400L},
                {"freeBytes", 27811405824L},
                {"availableBytes", 27811405824L},
                {"usagePercent", 74.1},
                {"fileCount", 2L},
                {"folderCount", 1L}
            }
            Dim blankInfoBag As New Dictionary(Of String, Object) From {
                {"volumeName", "   "},
                {"diskModel", ""},
                {"fileSystem", "NTFS"}
            }
            Dim infoRawForbidden = {"volumeName", "fileSystem", "diskModel", "substTarget", "totalBytes", "freeBytes", "availableBytes", "usagePercent", "sizeBytes", "fileCount", "folderCount"}
            Dim infoLocalesOk = True
            For Each lang In Localization.Languages
                Dim d = Localization.GetDict(lang)
                Dim lines = WpfJobPageView.ResultNumberLines(devInfoBag, d)
                Dim joined = String.Join(vbLf, lines)
                For Each rawKey In infoRawForbidden
                    If joined.Contains(rawKey) Then infoLocalesOk = False
                Next
                Dim expectedOrder = {
                    d("res_num_volume_name") & ": 007",
                    d("res_num_file_system") & ": NTFS",
                    d("res_num_disk_model") & ": Test NVMe",
                    d("res_num_subst_target") & ": C:\Temp\Drive",
                    d("res_num_total_bytes") & ": 100.00 GiB",
                    d("res_num_free_bytes") & ": 25.90 GiB",
                    d("res_num_available_bytes") & ": 25.90 GiB",
                    d("res_num_usage_percent") & ": 74.1%",
                    d("res_num_file_count") & ": 2",
                    d("res_num_folder_count") & ": 1"
                }
                If lines.Count <> expectedOrder.Length Then
                    infoLocalesOk = False
                Else
                    For i = 0 To expectedOrder.Length - 1
                        If lines(i) <> expectedOrder(i) Then infoLocalesOk = False
                    Next
                End If
                Dim blankLines = WpfJobPageView.ResultNumberLines(blankInfoBag, d)
                If blankLines.Count <> 1 OrElse blankLines(0) <> (d("res_num_file_system") & ": NTFS") Then
                    infoLocalesOk = False
                End If
            Next

            Dim infoCtrl As New JobSessionController()
            infoCtrl.JobRun.BeginSyntheticRunForTest("rail_job_info", "Target info", "info", pageVisible:=False)
            infoCtrl.JobRun.CompleteSyntheticRunForTest(New CliRunResult With {
                .Verdict = "Done",
                .ExitCode = 0,
                .Duration = TimeSpan.FromSeconds(0),
                .ResultInfo = New CliResultInfo With {
                    .Verdict = "Done",
                    .Numbers = New Dictionary(Of String, Object) From {
                        {"volumeName", "Data"},
                        {"fileSystem", "NTFS"},
                        {"totalBytes", 10737418240L},
                        {"freeBytes", 5368709120L},
                        {"availableBytes", 5368709120L},
                        {"usagePercent", 50.0},
                        {"sizeBytes", 2048L},
                        {"fileCount", 2L},
                        {"folderCount", 1L}
                    }
                }
            }, pageVisible:=False)
            Dim infoView As New WpfJobPageView(host, infoCtrl, "rail_job_info", fakeSession)
            Dim infoNum = infoView.ResultNumbersTextForTest
            Dim infoCardOk = infoNum.Contains(Localization.T("res_num_volume_name") & ": Data") AndAlso
                             infoNum.Contains(Localization.T("res_num_file_system") & ": NTFS") AndAlso
                             infoNum.Contains(Localization.T("res_num_total_bytes") & ": 10.00 GiB") AndAlso
                             infoNum.Contains(Localization.T("res_num_free_bytes") & ": 5.00 GiB") AndAlso
                             infoNum.Contains(Localization.T("res_num_usage_percent") & ": 50.0%") AndAlso
                             infoNum.Contains(Localization.T("res_num_size_bytes") & ": 2.00 KiB") AndAlso
                             infoNum.Contains(Localization.T("res_num_file_count") & ": 2") AndAlso
                             infoNum.Contains(Localization.T("res_num_folder_count") & ": 1") AndAlso
                             Not infoRawForbidden.Any(Function(k) infoNum.Contains(k))

            check("verdict-card:41-target-info-details",
                  infoLocalesOk AndAlso infoCardOk,
                  $"locales5={infoLocalesOk}, card={infoCardOk}")

            ' File facts of a program on the Info card (FILEDO-1050)
            Dim factsInfo = Function(state As String) "{""data"":{""type"":""file"",""binary"":{""kind"":""program"",""architecture"":""x64"",""fileVersion"":""1.2.3.4""}," &
                """signature"":{""state"":""" & state & """,""signer"":""Acme"",""source"":""embedded"",""revocation"":""not checked""}," &
                """downloadMark"":{""present"":true,""zoneId"":3},""access"":{""read"":[""everyone""],""change"":[]}}}"
            Const nobodyAnswer As String = "{""exitCode"":0,""data"":{""holders"":[],""incomplete"":false}}"
            Dim factsOk = True
            For Each lang In Localization.Languages
                Dim d = Localization.GetDict(lang)
                For Each pair In New String()() {New String() {"valid", "fact_sig_valid"}, New String() {"notValid", "fact_sig_not_valid"},
                                                 New String() {"notSigned", "fact_sig_not_signed"}, New String() {"couldNotVerify", "fact_unverified"}}
                    Dim lines = New FileFacts With {.InfoJson = factsInfo(pair(0)), .HoldersJson = nobodyAnswer}.Lines(d)
                    Dim joined = String.Join(vbLf, lines.Select(Function(l) l.Text))
                    For Each key In New String() {"fact_file_version", "fact_architecture", "fact_signature", "fact_download", "fact_access", "fact_holders", "fact_holders_nobody", "fact_zone_3", pair(1)}
                        If Not joined.Contains(d(key)) Then factsOk = False
                    Next
                    If {"fileVersion", "downloadMark", "notSigned", "notValid", "couldNotVerify", "zoneId"}.Any(Function(k) joined.Contains(k)) Then factsOk = False
                    If lines.Any(Function(l) l.Role = "Warning") <> (pair(0) = "notValid") Then factsOk = False
                Next
                For Each holdersReply In New String() {"", "{""exitCode"":2,""data"":{""holders"":[],""incomplete"":true}}"}
                    Dim lines = New FileFacts With {.InfoJson = factsInfo("valid"), .HoldersJson = holdersReply}.Lines(d)
                    If Not lines.Last().Text.EndsWith(d("fact_holders_unknown"), StringComparison.Ordinal) Then factsOk = False
                Next
                Dim held = New FileFacts With {.InfoJson = factsInfo("valid"),
                    .HoldersJson = "{""exitCode"":0,""data"":{""holders"":[{""pid"":7,""name"":""editor""}],""incomplete"":false}}"}.Lines(d)
                If Not held.Last().Text.EndsWith("editor (PID 7)", StringComparison.Ordinal) Then factsOk = False
                If New FileFacts With {.InfoJson = "{""data"":{""type"":""file""}}"}.Lines(d).Count <> 0 Then factsOk = False
            Next
            check("verdict-card:41b-file-facts", factsOk AndAlso infoView.FileFactsTextForTest = "", $"facts5={factsOk}")

            ' Duplicate files & Compare two folders result summary + inline expandable file list (#42, FILEDO-0840)
            Dim dupMetricsBag As New Dictionary(Of String, Object) From {
                {"duplicateBytes", 229376L},
                {"duplicateFiles", 2L},
                {"duplicateGroups", 2L},
                {"filesScanned", 5L},
                {"keptOriginals", 2L},
                {"minFileSizeBytes", 16L}
            }
            Dim cmpMetricsBag As New Dictionary(Of String, Object) From {
                {"differentFiles", 1L},
                {"onlyInSource", 1L},
                {"onlyInTarget", 1L},
                {"sameFiles", 1L},
                {"totalSource", 3L},
                {"totalTarget", 3L}
            }
            Dim dupCmpForbidden = {
                "duplicateBytes", "duplicateFiles", "duplicateGroups", "filesScanned", "keptOriginals", "minFileSizeBytes",
                "differentFiles", "onlyInSource", "onlyInTarget", "sameFiles", "totalSource", "totalTarget"
            }
            Dim dupCmpLocalesOk = True
            For Each lang In Localization.Languages
                Dim d = Localization.GetDict(lang)
                Dim dLines = WpfJobPageView.ResultNumberLines(dupMetricsBag, d)
                Dim cLines = WpfJobPageView.ResultNumberLines(cmpMetricsBag, d)
                Dim allJoined = String.Join(vbLf, dLines.Concat(cLines))
                For Each rawKey In dupCmpForbidden
                    If allJoined.Contains(rawKey) Then dupCmpLocalesOk = False
                Next
                If Not dLines.Any(Function(l) l.Contains("224.00 KiB")) Then dupCmpLocalesOk = False
                If Not dLines.Any(Function(l) l.EndsWith(": 16 B")) Then dupCmpLocalesOk = False
                If Not cLines.Any(Function(l) l.StartsWith(d("res_num_only_in_source") & ": 1")) Then dupCmpLocalesOk = False
                If Not cLines.Any(Function(l) l.StartsWith(d("res_num_only_in_target") & ": 1")) Then dupCmpLocalesOk = False
                If Not cLines.Any(Function(l) l.StartsWith(d("res_num_different_files") & ": 1")) Then dupCmpLocalesOk = False
            Next

            Dim dupPlan As New DuplicatePreviewPlan With {
                .DuplicateGroups = 2,
                .DuplicateFiles = 2,
                .DuplicateSize = 229376L,
                .Groups = New List(Of DuplicatePreviewGroup) From {
                    New DuplicatePreviewGroup With {
                        .Size = 114688L,
                        .Keeper = New DuplicatePreviewFile With {.Path = "D:\Photos\orig1.jpg", .Size = 114688L},
                        .Victims = New List(Of DuplicatePreviewFile) From {
                            New DuplicatePreviewFile With {.Path = "D:\Photos\copy1.jpg", .Size = 114688L}
                        }
                    },
                    New DuplicatePreviewGroup With {
                        .Size = 114688L,
                        .Keeper = New DuplicatePreviewFile With {.Path = "D:\Photos\orig2.jpg", .Size = 114688L},
                        .Victims = New List(Of DuplicatePreviewFile) From {
                            New DuplicatePreviewFile With {.Path = "D:\Photos\copy2.jpg", .Size = 114688L}
                        }
                    }
                }
            }
            Dim dupResView = makeJob("rail_job_duplicates")
            dupResView.ShowResultForTest(New CliRunResult With {
                .Verdict = "Done",
                .ExitCode = 0,
                .Duration = TimeSpan.FromSeconds(1),
                .ReportPath = "C:\Temp\report_dup.log",
                .DuplicatePlan = dupPlan,
                .ResultInfo = New CliResultInfo With {
                    .Verdict = "Done",
                    .Numbers = dupMetricsBag
                }
            })
            Dim dupNumText = dupResView.ResultNumbersTextForTest
            Dim dupDetailText = dupResView.ResultDetailsTextForTest
            Dim dupCardOk = dupNumText.Contains("224.00 KiB") AndAlso
                            Not dupCmpForbidden.Any(Function(k) dupNumText.Contains(k)) AndAlso
                            dupResView.ResultDetailsVisibleForTest AndAlso
                            dupResView.ResultDetailsExpandedForTest AndAlso
                            dupResView.OpenRunReportButtonVisibleForTest AndAlso
                            dupResView.ToggleOutputButtonVisibleForTest AndAlso
                            dupDetailText.Contains("D:\Photos\orig1.jpg") AndAlso
                            dupDetailText.Contains("D:\Photos\copy2.jpg") AndAlso
                            Not dupResView.ResultDetailsMoreVisibleForTest
            dupResView.ClickResultDetailsToggleForTest()
            Dim dupToggleOk = Not dupResView.ResultDetailsExpandedForTest AndAlso
                              dupResView.ResultDetailsToggleTextForTest = Localization.Format(Localization.T("shell_res_dup_groups_show_fmt"), 2)
            dupResView.ClickResultDetailsToggleForTest()
            dupToggleOk = dupToggleOk AndAlso dupResView.ResultDetailsExpandedForTest
            dupResView.ClickChangeSettingsForTest()
            Dim dupResetOk = Not dupResView.ResultDetailsVisibleForTest AndAlso Not dupResView.OpenRunReportButtonVisibleForTest

            Dim cmpReportSample = String.Join(Environment.NewLine, New String() {
                "FileDO Compare Report",
                "Summary",
                "Only in source: 1 files, 11 B",
                "",
                "Files present on both sides with different sizes:",
                "changed.txt | src=5 B | dst=27 B",
                "",
                "Only in source:",
                "sub\only-src.txt | 11 B",
                "",
                "Only in target:",
                "sub\only-dst.txt | 11 B"
            })
            Dim cmpParsed = CompareReportSummary.ParseText(cmpReportSample)
            Dim cmpParseOk = cmpParsed.TotalCount = 3 AndAlso
                             cmpParsed.TotalDifferent = 1 AndAlso
                             cmpParsed.TotalOnlySource = 1 AndAlso
                             cmpParsed.TotalOnlyTarget = 1 AndAlso
                             cmpParsed.Different(0).RelPath = "changed.txt" AndAlso
                             cmpParsed.OnlySource(0).RelPath = "sub\only-src.txt" AndAlso
                             cmpParsed.OnlyTarget(0).RelPath = "sub\only-dst.txt"

            Dim cmpResView = makeJob("rail_job_compare")
            cmpResView.ShowResultForTest(New CliRunResult With {
                .Verdict = "Done",
                .ExitCode = 0,
                .Duration = TimeSpan.FromSeconds(1),
                .ReportPath = "C:\Temp\report_cmp.log",
                .CompareSummary = cmpParsed,
                .ResultInfo = New CliResultInfo With {
                    .Verdict = "Done",
                    .Numbers = cmpMetricsBag,
                    .Reports = New List(Of String) From {"C:\Temp\compare_report_20261222_120000.log"}
                }
            })
            Dim cmpNumText = cmpResView.ResultNumbersTextForTest
            Dim cmpDetailText = cmpResView.ResultDetailsTextForTest
            Dim cmpCardOk = Not dupCmpForbidden.Any(Function(k) cmpNumText.Contains(k)) AndAlso
                            cmpResView.ResultDetailsVisibleForTest AndAlso
                            cmpResView.ResultDetailsExpandedForTest AndAlso
                            cmpResView.OpenRunReportButtonVisibleForTest AndAlso
                            cmpResView.ExportedReportButtonCountForTest = 2 AndAlso
                            cmpDetailText.Contains("changed.txt") AndAlso
                            cmpDetailText.Contains("sub\only-src.txt") AndAlso
                            cmpDetailText.Contains("sub\only-dst.txt")
            cmpResView.ClickResultDetailsToggleForTest()
            Dim cmpToggleOk = Not cmpResView.ResultDetailsExpandedForTest AndAlso
                              cmpResView.ResultDetailsToggleTextForTest = Localization.Format(Localization.T("shell_res_cmp_diffs_show_fmt"), 3)
            cmpResView.ClickChangeSettingsForTest()
            Dim cmpResetOk = Not cmpResView.ResultDetailsVisibleForTest AndAlso Not cmpResView.OpenRunReportButtonVisibleForTest

            check("verdict-card:42-dup-compare-inline-summary",
                  dupCmpLocalesOk AndAlso dupCardOk AndAlso dupToggleOk AndAlso dupResetOk AndAlso
                  cmpParseOk AndAlso cmpCardOk AndAlso cmpToggleOk AndAlso cmpResetOk,
                  $"locales5={dupCmpLocalesOk}, dup={dupCardOk}/{dupToggleOk}/{dupResetOk}, cmp={cmpParseOk}/{cmpCardOk}/{cmpToggleOk}/{cmpResetOk}")

            ' Copy re-run no-replace clash explanation (#43, FILEDO-0843)
            Dim copyKeptPureNums As New Dictionary(Of String, Object) From {
                {"alreadyThereFiles", 2L},
                {"copiedBytes", 0L},
                {"copiedFiles", 0L},
                {"damagedSkippedFiles", 0L},
                {"failedFiles", 0L},
                {"keptFiles", 1L},
                {"nameCollisions", 0L},
                {"notRegularFiles", 0L},
                {"uncheckedFiles", 0L}
            }
            Dim copyKeptMixedNums As New Dictionary(Of String, Object)(copyKeptPureNums, StringComparer.Ordinal)
            copyKeptMixedNums("copiedFiles") = 3L
            Dim copyKeptFailedNums As New Dictionary(Of String, Object)(copyKeptPureNums, StringComparer.Ordinal)
            copyKeptFailedNums("failedFiles") = 1L
            Dim copyKeptVerifyFailNums As New Dictionary(Of String, Object)(copyKeptPureNums, StringComparer.Ordinal)
            copyKeptVerifyFailNums("verifyFailedFiles") = 1L
            Dim nonCopyKeptNums As New Dictionary(Of String, Object) From {{"keptFiles", 1L}}

            Dim copyKeptLocalesOk = True
            For Each lang In Localization.Languages
                Dim d = Localization.GetDict(lang)
                Dim ci = CultureInfo.GetCultureInfo(lang)
                Dim genericText = Localization.Multiline(d(RunExplanation.GenericKey))

                Dim pureRes As New CliRunResult With {
                    .Verdict = "Not proven",
                    .ExitCode = 2,
                    .ResultInfo = New CliResultInfo With {.Verdict = "Not proven", .Numbers = copyKeptPureNums}
                }
                Dim pureText = RunExplanation.SentenceFor(pureRes, d, ci)
                Dim wantPure = Localization.Format(Localization.Multiline(d(RunExplanation.CopyKeptKey)), "1", "2")
                If pureText <> wantPure OrElse pureText = genericText Then copyKeptLocalesOk = False

                Dim mixedRes As New CliRunResult With {
                    .Verdict = "Not proven",
                    .ExitCode = 2,
                    .ResultInfo = New CliResultInfo With {.Verdict = "Not proven", .Numbers = copyKeptMixedNums}
                }
                Dim mixedText = RunExplanation.SentenceFor(mixedRes, d, ci)
                Dim wantMixed = Localization.Format(Localization.Multiline(d(RunExplanation.CopyKeptWithCopiedKey)), "1", "3", "2")
                If mixedText <> wantMixed OrElse mixedText = genericText Then copyKeptLocalesOk = False

                Dim failRes As New CliRunResult With {
                    .Verdict = "Not proven",
                    .ExitCode = 2,
                    .ResultInfo = New CliResultInfo With {.Verdict = "Not proven", .Numbers = copyKeptFailedNums}
                }
                If RunExplanation.SentenceFor(failRes, d, ci) <> genericText Then copyKeptLocalesOk = False

                Dim vFailRes As New CliRunResult With {
                    .Verdict = "Not proven",
                    .ExitCode = 2,
                    .ResultInfo = New CliResultInfo With {.Verdict = "Not proven", .Numbers = copyKeptVerifyFailNums}
                }
                If RunExplanation.SentenceFor(vFailRes, d, ci) <> genericText Then copyKeptLocalesOk = False

                Dim wrongExitRes As New CliRunResult With {
                    .Verdict = "Not proven",
                    .ExitCode = 14,
                    .ResultInfo = New CliResultInfo With {.Verdict = "Not proven", .Numbers = copyKeptPureNums}
                }
                If RunExplanation.SentenceFor(wrongExitRes, d, ci) <> genericText Then copyKeptLocalesOk = False

                Dim tokenRes As New CliRunResult With {
                    .Verdict = "Not proven",
                    .ExitCode = 2,
                    .ErrorReason = RunExplanation.FileInUse,
                    .ResultInfo = New CliResultInfo With {.Verdict = "Not proven", .Numbers = copyKeptPureNums}
                }
                If RunExplanation.SentenceFor(tokenRes, d, ci) <> Localization.Multiline(d("shell_why_file_in_use")) Then copyKeptLocalesOk = False

                Dim nonCopyRes As New CliRunResult With {
                    .Verdict = "Not proven",
                    .ExitCode = 2,
                    .ResultInfo = New CliResultInfo With {.Verdict = "Not proven", .Numbers = nonCopyKeptNums}
                }
                If RunExplanation.SentenceFor(nonCopyRes, d, ci) <> genericText Then copyKeptLocalesOk = False

                Dim budgetRes As New CliRunResult With {
                    .Verdict = "Not proven",
                    .ExitCode = 2,
                    .Output = "Error: stopped at the --max-duration limit (1s): copied 0 file(s)",
                    .ResultInfo = New CliResultInfo With {.Verdict = "Not proven", .Numbers = copyKeptPureNums}
                }
                If RunExplanation.SentenceFor(budgetRes, d, ci) <> genericText Then copyKeptLocalesOk = False
            Next

            Dim copyClashView = makeJob("rail_job_copy")
            copyClashView.ShowResultForTest(New CliRunResult With {
                .Verdict = "Not proven",
                .ExitCode = 2,
                .Duration = TimeSpan.FromSeconds(1),
                .ResultInfo = New CliResultInfo With {.Verdict = "Not proven", .Numbers = copyKeptPureNums}
            })
            Dim expectedCardText = Localization.Format(Localization.Multiline(Localization.T(RunExplanation.CopyKeptKey)), "1", "2")
            Dim copyClashCardOk = copyClashView.VerdictReasonTextForTest = expectedCardText AndAlso
                                  Not copyClashView.VerdictReasonTextForTest.Contains(Localization.T(RunExplanation.GenericKey)) AndAlso
                                  copyClashView.ToggleOutputButtonVisibleForTest

            check("verdict-card:43-copy-kept-explanation",
                  copyKeptLocalesOk AndAlso copyClashCardOk,
                  $"locales5={copyKeptLocalesOk}, card={copyClashCardOk}")

            ' Group G: LayoutProbe.Check (0 faults) across Light/Dark and EN/RU on representative job pages + Command page.
            Dim probePages = {
                "rail_job_capacity", "rail_job_inspect", "rail_job_wipe", "rail_job_secure", "rail_job_duplicates",
                "rail_job_damaged", "rail_job_backup", "rail_job_vd_new", "rail_job_vd_format",
                "rail_job_command"
            }
            For Each lang In New String() {"en", "ru"}
                For Each themeName In New String() {"light", "dark"}
                    ShellSettings.LanguageOverride = lang
                    Localization.ResetShellDict()
                    host.ThemeOverride = themeName
                    Dim sc As New ProbeScene With {
                        .Language = lang,
                        .Theme = themeName,
                        .Profile = KitProfile.Compact,
                        .ScalePercent = 100,
                        .SetId = "unpackaged",
                        .State = "default"
                    }
                    For Each pid In probePages
                        Dim faults = LayoutProbe.Check(shellWin, pid, sc, host)
                        SelfTest.DrainIdleForProbe()
                        check($"probe:{pid}:{lang}:{themeName}", faults.Count = 0,
                              If(faults.Count = 0, "0 faults", String.Join(" | ", faults.Select(Function(x) x.ToString()))))
                    Next
                    SelfTest.DrainIdleForProbe(collect:=True)
                Next
            Next

        Catch ex As Exception
            failures.Add("exception: " & ex.ToString())
            Console.WriteLine("FAIL  verify-phase3 threw: " & ex.ToString())
        Finally
            ShellSettings.ValuesForTest = savedValues
            ShellSettings.LanguageOverride = savedLang
            Localization.ResetShellDict()
            WpfJobPageView.DriveReadsEnabled = savedDriveReads
            DiskProbe.Enabled = savedDiskProbe
            DriveHealthProbe.Enabled = savedDriveHealth
            PackagingInfo.OverrideForTest = savedPkg
            Try
                If Directory.Exists(tempDir) Then Directory.Delete(tempDir, True)
            Catch
            End Try
            controller?.Dispose()
            If ownsHost Then host?.Dispose()
        End Try

        If failures.Count = 0 Then
            Console.WriteLine($"verify-phase3: PASS ({passCount} checks)")
            Return 0
        End If
        Console.WriteLine($"verify-phase3: FAIL ({failures.Count} failures, {passCount} passed)")
        Return 1
    End Function

    Private Sub SynchronizationContextSet()
        System.Threading.SynchronizationContext.SetSynchronizationContext(New DispatcherSynchronizationContext(Dispatcher.CurrentDispatcher))
    End Sub

End Module
