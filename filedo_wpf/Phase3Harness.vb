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
                  allJobIds.Count = 36 AndAlso customOk AndAlso cmdCustom,
                  $"jobs={allJobIds.Count}, missing={missingJobs.Count}, command={cmdCustom}")

            Dim phase3Keys As New List(Of String) From {
                "shell_step1", "shell_step2", "shell_step3", "shell_step4",
                "shell_btn_run_cmd", "shell_btn_stop", "shell_btn_copy_cmd", "shell_btn_open_in_cmd",
                "shell_btn_show_output", "shell_btn_hide_output", "shell_btn_copy_output",
                "shell_btn_end_run_now", "shell_btn_remove_copy", "shell_btn_run_again",
                "shell_wipe_needs_console", "shell_wipe_needs_y", "shell_wipe_confirm_hint",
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
                "shell_cred_empty", "shell_cred_short", "shell_cred_mismatch", "shell_cred_ok",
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

            ' 4. damaged (check + 29 flags + invalid leading zero rejected)
            Dim jChk = makeJob("rail_job_damaged")
            jChk.SetTargetForTest("D:\Data")
            jChk.SetCheckFlagForTest("min-mb", "1.5")
            jChk.SetCheckFlagForTest("workers", "09")
            jChk.SetCheckFlagForTest("dry-run", "1")
            Dim chkCmd = jChk.CurrentCommand()
            check("job:04-damaged",
                  chkCmd.Contains("check D:\Data") AndAlso chkCmd.Contains("--min-mb 1.5") AndAlso
                  chkCmd.Contains("--dry-run") AndAlso Not chkCmd.Contains("09") AndAlso Not jChk.RunEnabledNow,
                  chkCmd)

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
            check("job:09-clean", jCln.RunEnabledNow AndAlso jCln.CurrentCommand().Contains("D: clean --yes"), jCln.CurrentCommand())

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
            check("job:10-copy-7-strategies", copyOk, "all 7 copy verbs built and enabled")

            Dim copyDefaultNoResume = Not jCopy.CurrentCommand().Contains("--resume")
            jCopy.SetCopyResumeForTest(True)
            Dim copyWithResume = jCopy.CurrentCommand().Contains("--resume") AndAlso jCopy.RunEnabledNow
            jCopy.SetCopyResumeForTest(False)
            Dim copyClearedResume = Not jCopy.CurrentCommand().Contains("--resume")
            check("job:10b-copy-resume", copyDefaultNoResume AndAlso copyWithResume AndAlso copyClearedResume, jCopy.CurrentCommand())

            ' 11. fill (default del)
            Dim jFill = makeJob("rail_job_fill")
            jFill.SetTargetForTest("D:")
            check("job:11-fill", jFill.CurrentCommand().Contains("D: fill 100 del") AndAlso jFill.RunEnabledNow, jFill.CurrentCommand())

            ' 12. wipe (root block + empty block + -y + WIPE + cmd quoting for &)
            Dim jWipe = makeJob("rail_job_wipe")
            jWipe.SetTargetForTest("C:\")
            Dim wipeRootBlocked = Not jWipe.RunEnabledNow AndAlso jWipe.RunBlockedReason <> ""
            Dim wipeDir = Path.Combine(tempDir, "A&B")
            Directory.CreateDirectory(wipeDir)
            jWipe.SetTargetForTest(wipeDir)
            jWipe.SetCountForTest(0, 0)
            Dim wipeEmptyBlocked = Not jWipe.RunEnabledNow
            jWipe.SetCountForTest(2, 1)
            jWipe.SetWipeInputsForTest("WIPE", False)
            Dim wipeNoYBlocked = Not jWipe.RunEnabledNow
            jWipe.SetWipeInputsForTest("WIPE", True)
            Dim cmdQuoted = jWipe.CommandForCmd()
            Dim pctQuoted = ArgQuoting.JoinArgsForCmd({"D:\A&B%1", "wipe"})
            check("job:12-wipe-safety",
                  wipeRootBlocked AndAlso wipeEmptyBlocked AndAlso wipeNoYBlocked AndAlso jWipe.RunEnabledNow AndAlso
                  cmdQuoted.Contains("""") AndAlso cmdQuoted.Contains("A&B") AndAlso pctQuoted.Contains("""^%"""),
                  $"cmd='{cmdQuoted}'")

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
            check("job:14-unsecure",
                  jUns.RunEnabledNow AndAlso jUns.CurrentCommand().Contains("pe:FILEDO_SHELL_CRED") AndAlso
                  Not jUns.CurrentCommand().Contains("Secret123") AndAlso unsDestKey = "shell_fdsec_dest_name",
                  jUns.CurrentCommand())

            ' 15. reveal
            Dim jRev = makeJob("rail_job_reveal")
            jRev.SetTargetForTest("D:\Doc.fd-sec")
            jRev.SetCredentialPairForTest("Secret123", "")
            check("job:15-reveal",
                  jRev.RunEnabledNow AndAlso jRev.CurrentCommand().Contains("reveal pe:FILEDO_SHELL_CRED") AndAlso
                  Not jRev.CurrentCommand().Contains("Secret123"),
                  jRev.CurrentCommand())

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

            check("command:35-all-gates-and-redaction",
                  opsOk AndAlso credRedacted AndAlso Not mayRemPwd AndAlso Not mayRemNoHist AndAlso mayRemClean AndAlso
                  all10Ok AndAlso resetOnEdit AndAlso batchOk AndAlso cmdRootBlocked,
                  $"ops={WpfCommandPageView.Operations.Length}, 10words={all10Ok}, batch={batchOk}, rootBlocked={cmdRootBlocked}")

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
            Dim streamCopyOk = False
            For copyTry = 1 To 3
                streamCopyOk = streamView.CopyAll()
                If streamCopyOk Then Exit For
                System.Threading.Thread.Sleep(20)
            Next
            check("streaming:36-100k-lines-responsive",
                  streamCtrl.JobRun.LogHub.TotalReceivedLines = totalLines AndAlso
                  streamView.LineCount > 0 AndAlso streamView.LineCount <= streamView.MaxLines AndAlso
                  streamView.FollowsTail AndAlso allTxt.Contains("[100000]") AndAlso streamCopyOk AndAlso maxStallMs < 500.0,
                  $"lines={totalLines}, retained={streamView.LineCount}, follows={streamView.FollowsTail}, last={allTxt.Contains("[100000]")}, copy={streamCopyOk}, maxStallMs={maxStallMs:0.0}, elapsedMs={swStream.ElapsedMilliseconds}")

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
                        check($"probe:{pid}:{lang}:{themeName}", faults.Count = 0,
                              If(faults.Count = 0, "0 faults", String.Join(" | ", faults.Select(Function(x) x.ToString()))))
                    Next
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
