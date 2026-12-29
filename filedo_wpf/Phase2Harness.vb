Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Automation.Peers
Imports System.Windows.Automation.Provider
Imports System.Windows.Input
Imports System.Windows.Threading
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model
Imports Sza.UiKit.Probe
Imports Sza.UiKit.Shell

' Automated Phase 2 verification (--verify-phase2) covering:
' - 5-language tables across About, Operation Guide (32 entries), Disk Manager, and all 15 dialogs
' - Safe defaults on all 11 DestructiveDialogs + DiskDestroyPartitionDialog + DiskShareDialog
' - Secret entry single-use TakePassword(), ShortcutWriter p:/pe: rejections, Problems.Cause no raw text
' - DiskSnapshot.Parse + VdDisksDoc.Parse + PartitionCommands.Join
' - LogReport ArchivePackage + Sza.DiagnosticsKit sanitization + OverAttachmentCeiling + DiscardArchive
' - ShortcutWriter Create + ReadBack round-trip
' - Custom accessible DiskMapBar (LayoutSegments, keyboard navigation, tooltips, UIA List/ListItem)
' - Public KitMenus.Create context menu + _OptionHelpPopup absorption
' - LayoutProbe.Check / CheckDialog (0 faults) across Light/Dark and EN/RU
Public Module Phase2Harness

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
        Dim savedSuppressReads = DiskManagerController.SuppressReadsForTest
        Dim savedSuppressWelcome = DiskManagerController.SuppressWelcomeForTest
        Dim savedSynthSnap = DiskManagerController.SyntheticSnapshotForTest
        Dim savedSynthDisks = DiskManagerController.SyntheticDisksForTest
        Dim savedRoots = LogReport.RootsForTest
        Dim savedCeiling = LogReport.AttachmentCeilingForTest
        Dim tempDir = Path.Combine(Path.GetTempPath(), "filedo_wpf_phase2_" & Guid.NewGuid().ToString("N"))

        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Try
            Directory.CreateDirectory(tempDir)
            ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
            DiskManagerController.SuppressReadsForTest = True
            DiskManagerController.SuppressWelcomeForTest = True

            Dim synthDisks = BuildSyntheticDisksDoc()
            Dim synthSnap = BuildSyntheticSnapshot()
            DiskManagerController.SyntheticDisksForTest = synthDisks
            DiskManagerController.SyntheticSnapshotForTest = synthSnap

            Dim catalog = FileDoKitHost.EnsureKitSession(host, ownsHost)

            ' 1. 5-language table completeness (About, OperationGuide 43 entries, DiskManager, Dialogs).
            Dim requiredKeys As New List(Of String) From {
                "about_description", "about_build", "about_cli", "about_author", "about_links", "about_related",
                "about_license", "about_logs_hint", "ui_send_logs", "opguide_intro", "opguide_search",
                "opguide_picker_title", "opguide_use", "vd_mgr_title", "vd_mgr_btn_new", "vd_mgr_btn_add",
                "vd_mgr_btn_mount", "vd_mgr_btn_unmount", "vd_mgr_btn_open", "vd_mgr_btn_save",
                "vd_mgr_act_autostart", "vd_auto_title", "vd_help_title", "vd_welcome_title",
                "vd_share_register", "shortcut_title", "logs_title",
                "vd_mgr_state_unclean_row", "vd_mgr_state_unclean_sealed_row", "vd_mgr_state_unclean_checking",
                "vd_mgr_state_unclean_failed", "vd_mgr_state_unclean_ro", "vd_mgr_state_unclean_ro_clean",
                "vd_mgr_state_unclean_ro_problems", "vd_mgr_state_server_gone_row", "vd_mgr_state_server_gone_retrying_fmt",
                "vd_mgr_state_server_gone_failed", "vd_mgr_state_mounted_recovered", "vd_mgr_state_unsaved_row_fmt",
                "vd_mgr_state_save_failing_row_fmt", "vd_mgr_state_missing_row", "vd_mgr_state_different_row",
                "vd_mgr_state_unreadable_row", "vd_part_state_missing_row", "vd_part_state_missing_waiting",
                "vd_part_state_different_row", "vd_part_state_reconnected", "vd_part_state_mounted_reconnected",
                "vd_mgr_detail_unreadable_next", "vd_mgr_detail_rec_unclean_ro_clean_fmt", "vd_mgr_detail_rec_unclean_ro_problems_fmt",
                "vd_mgr_detail_rec_unclean_ro_other_fmt", "vd_mgr_detail_rec_unclean_retrying_fmt", "vd_mgr_detail_rec_unclean_failed_fmt",
                "vd_mgr_detail_rec_remount_retrying_fmt", "vd_mgr_detail_rec_remount_recovered_fmt", "vd_mgr_detail_rec_remount_failed_fmt",
                "vd_mgr_detail_rec_reconnect_retrying_fmt", "vd_mgr_detail_rec_reconnect_recovered_fmt", "vd_mgr_detail_part_reconnected_fmt",
                "vd_mgr_part_reconnected_fmt",
                "settings_group_vd_repair", "settings_vd_repair_mount", "settings_vd_repair_mount_hint",
                "settings_vd_repair_sight", "settings_vd_repair_sight_hint", "vd_mgr_state_auto_clean_mounted",
                "vd_mgr_state_auto_repaired_mounted", "vd_mgr_state_auto_failed", "vd_mgr_state_sight_clean",
                "vd_mgr_state_sight_repaired", "vd_mgr_detail_rec_auto_clean_fmt", "vd_mgr_detail_rec_auto_repaired_fmt",
                "vd_mgr_detail_rec_auto_failed_fmt"
            }
            requiredKeys.AddRange(PartitionCommands.AllKeys())
            requiredKeys.AddRange({"opguide_filter_object", "opguide_filter_safety", "opguide_filter_all", "opguide_filter_container",
                                   "opguide_works_on_fmt", "opguide_options", "opguide_col_option", "opguide_col_values",
                                   "opguide_col_meaning", "opguide_col_objects", "opguide_col_safety", "opguide_not_on_page",
                                   "shell_cmd_option_range_fmt", "shell_cmd_option_conflict_fmt", "shell_cmd_option_required_fmt"})
            ' The guide's rows and texts are the command database's (FILEDO-0343): every row has its one
            ' line and its three paragraphs in each language.
            check("catalog:loaded", CommandCatalog.LoadError = "" AndAlso CommandCatalog.Commands.Length >= 100 AndAlso
                                    OperationGuide.Entries.Length >= 43,
                  $"commands={CommandCatalog.Commands.Length}, guide={OperationGuide.Entries.Length} {CommandCatalog.LoadError}".Trim())
            Dim paragraphFields As String() = {"whatItDoes", "whenToUse", "whatItChanges"}
            For Each lang In Localization.Languages
                Dim d = Localization.GetDict(lang)
                Dim missing = requiredKeys.Where(Function(k) Not d.ContainsKey(k) OrElse String.IsNullOrWhiteSpace(d(k))).Distinct().ToList()
                Dim badParas = OperationGuide.Entries.Where(
                    Function(e)
                        Return e.ShortText(lang) = "" OrElse
                               paragraphFields.Any(Function(f) CommandCatalog.CommandText(e.Word, f, lang) = "")
                    End Function).Select(Function(e) e.Word).ToList()
                check("i18n:phase2-" & lang, missing.Count = 0 AndAlso badParas.Count = 0 AndAlso OperationGuide.Entries.Length > 0,
                      If(missing.Count = 0 AndAlso badParas.Count = 0,
                         $"all {requiredKeys.Distinct().Count()} keys present, {OperationGuide.Entries.Length} ops (3 paragraphs each)",
                         "missing: " & String.Join(", ", missing.Take(8)) & " badParas: " & String.Join(", ", badParas.Take(8))))
            Next
            ' Every operation of the Command page is a guide row (the page's own "help" excepted), and the
            ' scripting commands of the database are on the page.
            Dim unlisted = WpfCommandPageView.Operations.Where(
                Function(op) op <> "help" AndAlso
                             Not OperationGuide.Entries.Any(Function(e) WpfCommandPageView.GuiWordFor(e.Word) = op)).ToList()
            Dim scripting = {"archive", "offload", "mirror", "select", "chain", "receipt verify"}
            Dim absent = scripting.Where(Function(w) Array.IndexOf(WpfCommandPageView.Operations, w) < 0).ToList()
            check("opguide:matches-command-ops", unlisted.Count = 0 AndAlso absent.Count = 0,
                  $"guide={OperationGuide.Entries.Length}, command={WpfCommandPageView.Operations.Length}" &
                  If(unlisted.Count + absent.Count = 0, "", " unlisted: " & String.Join(", ", unlisted) & " absent: " & String.Join(", ", absent)))
            ' The guided jobs and the database name the same command and agree on Administrator.
            Dim jobProblems As New List(Of String)()
            For Each c In CommandCatalog.Commands.Where(Function(x) x.RailJobId <> "")
                Dim job = JobCatalogue.GetJob(c.RailJobId)
                If job Is Nothing Then
                    jobProblems.Add(c.RailJobId & ":no-job")
                    Continue For
                End If
                Dim verb = If(c.Group = "disks", "vd " & job.DefaultVerb, job.DefaultVerb)
                If CommandCatalog.Resolve(verb) IsNot c Then jobProblems.Add(c.RailJobId & ":verb " & job.DefaultVerb)
                If c.NeedsElevation AndAlso Not job.NeedsElevation Then jobProblems.Add(c.RailJobId & ":elevation")
            Next
            check("catalog:jobs-agree", jobProblems.Count = 0,
                  If(jobProblems.Count = 0, "every catalog rail job registered, same verb, same elevation", String.Join(", ", jobProblems.Take(8))))

            ' 2. All 11 DestructiveDialogs specs across all 5 languages -> Cancel default, Destructive non-default.
            Dim destructiveBad As New List(Of String)()
            For Each lang In Localization.Languages
                Dim d = Localization.GetDict(lang)
                For Each kv In DestructiveDialogs.AllForTest(d)
                    Dim answers = kv.Value.Answers
                    Dim cancelAns = answers.FirstOrDefault(Function(a) a.Role = AnswerRole.Cancel)
                    Dim dangerAns = answers.FirstOrDefault(Function(a) a.Role = AnswerRole.Destructive)
                    If cancelAns Is Nothing OrElse Not cancelAns.IsDefault OrElse dangerAns Is Nothing OrElse dangerAns.IsDefault OrElse kv.Value.Severity <> Tone.Warning Then
                        destructiveBad.Add($"{lang}:{kv.Key}")
                    End If
                Next
            Next
            check("dialogs:destructive-defaults-5-langs", destructiveBad.Count = 0,
                  If(destructiveBad.Count = 0, "11 specs x 5 langs = 55 safe-default checks", "bad: " & String.Join(", ", destructiveBad)))

            ' 3. DiskDestroyPartitionDialog exact typed confirmation + safe default.
            Dim enDict = Localization.GetDict("en")
            Dim destroySpec = DiskPartitionDialogs.BuildDestroyPartitionDialog(enDict, "MyVault", "Disk 2")
            Dim destroyCheck = Not DiskPartitionDialogs.MatchesDestroyName("MyVault", "") AndAlso
                               Not DiskPartitionDialogs.MatchesDestroyName("MyVault", "myvault") AndAlso
                               Not DiskPartitionDialogs.MatchesDestroyName("MyVault", "other") AndAlso
                               DiskPartitionDialogs.MatchesDestroyName("MyVault", "MyVault") AndAlso
                               destroySpec.SaveIsDestructive IsNot Nothing AndAlso
                               destroySpec.SaveIsDestructive(destroySpec.Draft)
            destroySpec.Draft.SetValue("confirm-name", "wrong")
            Dim destroyRefused = destroySpec.Validate(destroySpec.Draft).ChangedIdsCountCheck(False)
            destroySpec.Draft.SetValue("confirm-name", "MyVault")
            Dim destroyAccepted = destroySpec.Validate(destroySpec.Draft).IsAppliedCheck()
            check("dialogs:destroy-partition-exact-safe", destroyCheck AndAlso destroyRefused AndAlso destroyAccepted,
                  "case-sensitive Ordinal match + SaveIsDestructive=True")

            ' 4. DiskShareDialog validation + sealed RO + AutoMount guard + safe default.
            Dim shareRec As New DiskRecord With {.Name = "Vault", .Path = "D:\Vault.fdd", .Profile = "sealed", .AutoMount = True, .Letter = "M:"}
            Dim shareSpec = DiskSmallDialogs.BuildShareDialog(enDict, shareRec)
            Dim shareChecks = Not DiskSmallDialogs.ValidateShareChoices(shareRec, "", True) AndAlso
                              Not DiskSmallDialogs.ValidateShareChoices(shareRec, "..", True) AndAlso
                              Not DiskSmallDialogs.ValidateShareChoices(shareRec, "a/b", True) AndAlso
                              Not DiskSmallDialogs.ValidateShareChoices(shareRec, "Vault", False) AndAlso
                              DiskSmallDialogs.ValidateShareChoices(shareRec, "Vault", True) AndAlso
                              shareSpec.SaveIsDestructive IsNot Nothing AndAlso
                              shareSpec.SaveIsDestructive(shareSpec.Draft)
            check("dialogs:share-validation-safe", shareChecks, "root validation + AutoMount consent + SaveIsDestructive=True")

            ' 5. Password single-use, ShortcutWriter cred refusal, Problems.Cause redaction.
            Dim pwSession As New DiskSmallDialogs.DiskPasswordSession()
            Dim pwSpec = DiskSmallDialogs.BuildPasswordDialog(enDict, "Vault", pwSession)
            Dim checkErr = pwSpec.Check("MySecret!123", System.Threading.CancellationToken.None).GetAwaiter().GetResult()
            Dim firstTake = pwSession.TakePassword()
            Dim secondTake = pwSession.TakePassword()
            Dim parsedArgs As List(Of String) = Nothing
            Dim pBad = ShortcutWriter.ParseLine("filedo.exe a.fd-sec reveal p:hunter2", parsedArgs)
            Dim peBad = ShortcutWriter.ParseLine("filedo.exe a.fd-sec reveal pe:FILEDO_SHELL_CRED", parsedArgs)
            Dim safeCause = Problems.Cause(New UnauthorizedAccessException("SECRET_RAW_EX_MSG"))
            check("security:cred-and-no-raw-exception",
                  checkErr Is Nothing AndAlso firstTake = "MySecret!123" AndAlso secondTake = "" AndAlso
                  pBad = "shortcut_password" AndAlso peBad = "shortcut_shell_cred" AndAlso
                  Not safeCause.Contains("SECRET_RAW_EX_MSG", StringComparison.Ordinal),
                  $"singleUse=True, p={pBad}, pe={peBad}, cause='{safeCause}'")

            ' 6. Snapshot & VdDisksDoc parsing + PartitionCommands.Join.
            Dim dmCtrl As New DiskManagerController(host)
            Dim joinedRows = dmCtrl.LoadRowsAsync().GetAwaiter().GetResult()
            Dim partRow = joinedRows.FirstOrDefault(Function(r) r.IsPartition)
            Dim snapOk = synthSnap.Disks.Count = 6 AndAlso synthDisks.Disks.Count = 2 AndAlso
                         synthDisks.Unregistered().Count = 1 AndAlso
                         partRow IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(partRow.PartitionPlace)
            check("models:snapshot-and-disks-parse", snapOk,
                  $"rows={joinedRows.Count}, unregistered={synthDisks.Unregistered().Count}, partPlace='{If(partRow?.PartitionPlace, "")}'")

            Dim recProb = ""
            Dim recJson = "{""schema"":""filedo.vd-status"",""version"":1,""at"":""2026-12-12T01:00:00Z"",""packaged"":false," &
                          """transport"":{""ready"":true,""initiator_service"":""MSiSCSI"",""reason"":""""}," &
                          """disks"":[" &
                          "{""kind"":""container"",""name"":""UncleanRO"",""path"":""D:\\UncleanRO.fdd"",""container_id"":""r1"",""registered"":true,""file"":""ok"",""profile"":""plain"",""protection"":""obfuscated"",""logical_size"":1073741824,""clean"":false,""auto"":true,""carrier"":""file""," &
                          """mount"":{""letter"":""U:"",""read_only"":true,""mounted_at"":""2026-12-12T00:59:00Z"",""server_alive"":true}," &
                          """recovery"":{""kind"":""unclean_ro"",""state"":""mounted_ro"",""check"":""problems"",""at"":""2026-12-12T00:59:00Z"",""attempts"":1}}," &
                          "{""kind"":""container"",""name"":""CrashDisk"",""path"":""D:\\CrashDisk.fdd"",""container_id"":""r2"",""registered"":true,""file"":""ok"",""profile"":""plain"",""protection"":""obfuscated"",""logical_size"":1073741824,""clean"":false,""auto"":true,""carrier"":""file""," &
                          """mount"":{""letter"":""C:"",""read_only"":false,""mounted_at"":""2026-12-12T00:50:00Z"",""server_alive"":false}," &
                          """recovery"":{""kind"":""remount"",""state"":""retrying"",""at"":""2026-12-12T00:59:30Z"",""attempts"":3}}" &
                          "]}"
            Dim recSnap = DiskSnapshot.Parse(recJson, recProb)
            Dim recRow1 = If(recSnap IsNot Nothing AndAlso recSnap.Disks.Count > 0, recSnap.Disks(0), Nothing)
            Dim recRow2 = If(recSnap IsNot Nothing AndAlso recSnap.Disks.Count > 1, recSnap.Disks(1), Nothing)
            Dim recCtx As New DiskContext With {.Packaged = False, .TransportReady = True}
            Dim recOk = recRow1 IsNot Nothing AndAlso recRow2 IsNot Nothing AndAlso
                        recRow1.Recovery IsNot Nothing AndAlso recRow1.Recovery.Kind = "unclean_ro" AndAlso recRow1.Recovery.Check = "problems" AndAlso
                        recRow2.Recovery IsNot Nothing AndAlso recRow2.Recovery.Kind = "remount" AndAlso recRow2.Recovery.Attempts = 3 AndAlso
                        DiskStates.NeedsRepair(recRow1, DiskStates.StateOf(recRow1, "")) AndAlso
                        DiskStates.WhyNot(DiskAction.RepairVolume, recRow1, DiskStates.StateOf(recRow1, ""), recCtx) = ""
            check("models:recovery-parse-and-repair", recOk,
                  $"prob='{recProb}', uncleanRO={If(recRow1?.Recovery?.State, "")}, remountAttempts={If(recRow2?.Recovery?.Attempts, 0)}")

            ' A shared disk held open for writing has the marker down because it is in use: no warning, no Repair.
            Dim heldOk = True
            For Each held In {(State:="open", ReadOnlyShare:=False, Unclean:=False), (State:="open", ReadOnlyShare:=True, Unclean:=True),
                              (State:="closed", ReadOnlyShare:=False, Unclean:=True), (State:="unknown", ReadOnlyShare:=False, Unclean:=True)}
                Dim rec As New DiskRecord With {.Name = "Shared", .FileState = "ok", .Clean = False, .Shared = True,
                                                .SharedState = held.State, .ShareReadOnly = held.ReadOnlyShare}
                Dim st = DiskStates.StateOf(rec, "")
                heldOk = heldOk AndAlso (st = DiskRowState.Unclean) = held.Unclean AndAlso DiskStates.NeedsRepair(rec, st) = held.Unclean
            Next
            check("models:shared-open-is-not-unclean", heldOk, "")

            ' FILEDO-1428: auto_repair outcomes, the two settings and who is repaired on sight.
            Dim autoOk = True
            Dim enText = Localization.GetDict("en")
            For Each c In {(State:="recovered", Check:="clean", Ro:="false", Row:="vd_mgr_state_auto_clean_mounted", Detail:="vd_mgr_detail_rec_auto_clean_fmt"),
                           (State:="recovered", Check:="problems", Ro:="false", Row:="vd_mgr_state_auto_repaired_mounted", Detail:="vd_mgr_detail_rec_auto_repaired_fmt"),
                           (State:="failed", Check:="failed", Ro:="true", Row:="vd_mgr_state_auto_failed", Detail:="vd_mgr_detail_rec_auto_failed_fmt")}
                Dim autoJson = "{""schema"":""filedo.vd-status"",""version"":1,""at"":""2026-12-12T01:00:00Z"",""disks"":[{""kind"":""container"",""name"":""A"",""path"":""D:\\A.fdd"",""file"":""ok"",""clean"":false," &
                               """mount"":{""letter"":""U:"",""read_only"":" & c.Ro & ",""server_alive"":true}," &
                               """recovery"":{""kind"":""auto_repair"",""state"":""" & c.State & """,""check"":""" & c.Check & """,""report_tail"":""tail-line""}}]}"
                Dim autoProb = ""
                Dim autoSnap = DiskSnapshot.Parse(autoJson, autoProb)
                Dim row = If(autoSnap Is Nothing OrElse autoSnap.Disks.Count = 0, Nothing, autoSnap.Disks(0))
                If row Is Nothing Then
                    autoOk = False
                    Continue For
                End If
                Dim said = DiskStates.RecoveryDetailSentences(row, enText, Function(at) "now")
                autoOk = autoOk AndAlso DiskStates.StateText(row, DiskStates.StateOf(row, ""), "", enText) = enText(c.Row) AndAlso
                         said.Contains(Localization.Format(enText(c.Detail), "now")) AndAlso said.Contains("tail-line")
            Next
            check("models:auto-repair-render", autoOk, "")

            Dim savedState = Environment.GetEnvironmentVariable("FILEDO_STATE_DIR")
            Try
                Environment.SetEnvironmentVariable("FILEDO_STATE_DIR", Path.Combine(tempDir, "repair-state"))
                Dim defaults = VdAutoRepair.Load()
                VdAutoRepair.SetRepairOnSight(True)
                VdAutoRepair.SetRepairOnMount(False)
                Dim saved = VdAutoRepair.Load()
                check("settings:auto-repair-defaults-and-save",
                      defaults.RepairOnMount AndAlso Not defaults.RepairOnSight AndAlso Not saved.RepairOnMount AndAlso saved.RepairOnSight, "")
            Finally
                Environment.SetEnvironmentVariable("FILEDO_STATE_DIR", savedState)
            End Try

            Dim unclean = Function() New DiskRecord With {.Name = "U", .FileState = "ok", .Clean = False}
            Dim eligible = Function(r As DiskRecord) VdAutoRepair.EligibleOnSight(r, DiskStates.StateOf(r, ""))
            Dim excluded = {unclean(), unclean(), unclean(), unclean(), unclean(), unclean(), unclean(), unclean()}
            excluded(0).Profile = "sealed"
            excluded(1).SaveInProgress = True
            excluded(2).Carrier = "partition"
            excluded(3).FileState = "missing"
            excluded(4).Protection = DiskProtection.Encrypted
            excluded(5).Recovery = New DiskRecoveryState With {.Kind = "auto_repair", .State = "failed"}
            excluded(6).Shared = True
            excluded(6).SharedState = "open"
            excluded(7).Letter = "U:"
            check("models:auto-repair-eligibility",
                  eligible(unclean()) AndAlso Not excluded.Any(eligible) AndAlso
                  VdAutoRepair.ChecksAtMount(unclean(), New VdAutoRepair.Settings()) AndAlso
                  Not VdAutoRepair.ChecksAtMount(excluded(1), New VdAutoRepair.Settings()) AndAlso
                  Not VdAutoRepair.ChecksAtMount(unclean(), New VdAutoRepair.Settings With {.RepairOnMount = False}), "")

            ' 7. LogReport archive redaction + ceiling + preview + discard.
            Dim logDir = Path.Combine(tempDir, "logs")
            Directory.CreateDirectory(logDir)
            Dim sampleLog = Path.Combine(logDir, "filedo_wpf.session-123.log")
            File.WriteAllText(sampleLog,
                              "2026-12-11 10:00:00.000 INFO test C:\Users\Alice\vault.fdd" & Environment.NewLine &
                              "2026-12-11 10:00:00.100 INFO password=hunter2" & Environment.NewLine &
                              "2026-12-11 10:00:00.200 INFO GET https://api.example.test/x?token=Tok99ZZ" & Environment.NewLine &
                              "-----BEGIN PRIVATE KEY-----" & Environment.NewLine &
                              "MIIBsyntheticKeyBody" & Environment.NewLine &
                              "-----END PRIVATE KEY-----" & Environment.NewLine &
                              "2026-12-11 10:00:01.000 INFO clean line ok" & Environment.NewLine,
                              New UTF8Encoding(False))
            Dim archiveDir = Path.Combine(tempDir, "out-logs")
            LogReport.AttachmentCeilingForTest = 100L
            Dim pkg = LogReport.ArchivePackageForTest({sampleLog}, archiveDir)
            Dim trunc = False
            Dim logEntry = pkg.Entries.FirstOrDefault(Function(e) e.InZip AndAlso e.Name.StartsWith("logs/", StringComparison.Ordinal))
            Dim preview = If(logEntry Is Nothing, "", LogReport.ReadEntryPreview(pkg.ArchivePath, logEntry.Name, trunc))
            Dim envPreview = LogReport.ReadEntryPreview(pkg.ArchivePath, "environment.txt", trunc)
            Dim overCeil = pkg.OverAttachmentCeiling
            Dim sanitized = preview.Contains("[REDACTED]") AndAlso
                            preview.Contains("clean line ok") AndAlso
                            Not preview.Contains("hunter2") AndAlso
                            Not preview.Contains("Tok99ZZ") AndAlso
                            Not preview.Contains("MIIBsyntheticKeyBody") AndAlso
                            Not preview.Contains("Alice") AndAlso
                            envPreview.Contains("schema_version=1") AndAlso
                            envPreview.Contains("app_id=FileDO")
            Dim discarded = LogReport.DiscardArchive(pkg.ArchivePath) AndAlso Not File.Exists(pkg.ArchivePath)
            LogReport.AttachmentCeilingForTest = 0
            LogReport.AttachmentCeilingForTest = LogReport.MailAttachmentCeilingBytes
            Dim pkgNormal = LogReport.ArchivePackageForTest({sampleLog}, archiveDir)
            check("logs:archive-sanitize-ceiling-discard",
                  overCeil AndAlso sanitized AndAlso discarded AndAlso Not pkgNormal.OverAttachmentCeiling,
                  $"overCeiling={overCeil}, redacted={sanitized}, discarded={discarded}")

            ' 8. ShortcutWriter Create + ReadBack round-trip.
            Dim lnkDir = Path.Combine(tempDir, "links")
            Directory.CreateDirectory(lnkDir)
            Dim lnkPath = ShortcutWriter.Create(lnkDir, "FileDO - speed D", "C:\Windows\System32\cmd.exe", "D: speed 100 --pause", lnkDir, "C:\Windows\System32\cmd.exe")
            Dim rb = ShortcutWriter.ReadBack(lnkPath)
            check("shortcut:create-and-readback",
                  File.Exists(lnkPath) AndAlso rb(1).Contains("--pause"),
                  $"path={Path.GetFileName(lnkPath)}, args='{rb(1)}'")

            ' 9. Custom accessible DiskMapBar (LayoutSegments, Keyboard, Tooltips, UIA List/ListItem).
            Dim gptDisk = synthDisks.Disks(0)
            Dim segs = DiskMapBar.LayoutSegments(gptDisk, 460.0, 34.0, DiskMapBar.MinSegmentDesign)
            Dim segLayoutOk = segs.Count = 5 AndAlso
                              Math.Abs(segs(0).Bounds.Left) < 0.01 AndAlso
                              Math.Abs(segs(segs.Count - 1).Bounds.Right - 460.0) < 0.01 AndAlso
                              segs.All(Function(s) s.Bounds.Width >= DiskMapBar.MinSegmentDesign)
            Dim bar As New DiskMapBar(gptDisk, enDict)
            bar.Measure(New Size(460.0, 34.0))
            bar.Arrange(New Rect(0.0, 0.0, 460.0, 34.0))
            Dim keyOk = bar.HandleNavigationKey(Key.Space) AndAlso bar.SelectedFreeIndex = 1 AndAlso
                        bar.HandleNavigationKey(Key.Right) AndAlso bar.SelectedFreeIndex = 2 AndAlso
                        bar.HandleNavigationKey(Key.Left) AndAlso bar.SelectedFreeIndex = 1 AndAlso
                        bar.HandleNavigationKey(Key.End) AndAlso bar.SelectedFreeIndex = 2 AndAlso
                        bar.HandleNavigationKey(Key.Home) AndAlso bar.SelectedFreeIndex = 1
            Dim segSnap = bar.SegmentsSnapshot()
            Dim tipUnusable = bar.TipOf(segSnap.First(Function(s) s.IsFree AndAlso Not s.Usable))
            Dim tipUsable = bar.TipOf(segSnap.First(Function(s) s.IsFree AndAlso s.Usable))
            Dim peer = TryCast(UIElementAutomationPeer.CreatePeerForElement(bar), DiskMapBarAutomationPeer)
            Dim selProv = TryCast(peer.GetPattern(PatternInterface.Selection), ISelectionProvider)
            Dim children = peer.GetChildren()
            Dim usableChild = TryCast(children.FirstOrDefault(Function(c) DirectCast(c, DiskMapSegmentAutomationPeer).Segment.IsFree AndAlso DirectCast(c, DiskMapSegmentAutomationPeer).Segment.Index = 2), ISelectionItemProvider)
            Dim unusableChild = TryCast(children.FirstOrDefault(Function(c) DirectCast(c, DiskMapSegmentAutomationPeer).Segment.IsFree AndAlso Not DirectCast(c, DiskMapSegmentAutomationPeer).Segment.Usable), ISelectionItemProvider)
            usableChild.Select()
            Dim afterSelect = bar.SelectedFreeIndex = 2 AndAlso selProv.GetSelection().Length = 1
            Dim refusedUnusable = False
            Try
                unusableChild.Select()
            Catch ex As ElementNotEnabledException
                refusedUnusable = True
            End Try
            check("diskmapbar:layout-keyboard-tip-uia",
                  segLayoutOk AndAlso keyOk AndAlso afterSelect AndAlso refusedUnusable AndAlso
                  peer.GetAutomationControlType() = AutomationControlType.List AndAlso
                  Not String.IsNullOrWhiteSpace(peer.GetName()) AndAlso
                  children.Count = 5 AndAlso tipUnusable <> "" AndAlso tipUsable <> "",
                  $"segs={segs.Count}, keys={keyOk}, uiaChildren={children.Count}, refusedUnusable={refusedUnusable}")

            ' 10. Public KitMenus.Create + _OptionHelpPopup absorption.
            Dim ctxMenu = dmCtrl.BuildHelpContextMenu(Nothing)
            Dim settingsPg = SettingsPageSpec.Build(host)
            Dim boolRowsWithHelp = settingsPg.Groups.SelectMany(Function(g) g.Rows).OfType(Of BoolSetting)().Count(Function(b) Not String.IsNullOrWhiteSpace(b.Description))
            check("menus-and-optionhelp:kitmenus-and-descriptions",
                  ctxMenu IsNot Nothing AndAlso ctxMenu.Items.Count >= 8 AndAlso boolRowsWithHelp >= 3,
                  $"menuItems={ctxMenu.Items.Count}, boolRowsWithDescription={boolRowsWithHelp}")

            ' 11. LayoutProbe across Light/Dark and EN/RU on windows & pages.
            Dim shellWin = catalog.Find("filedo.shell")
            Dim dmWin = catalog.Find("filedo.disk-manager")
            Dim dsWin = catalog.Find("filedo.disk-settings")
            Dim autostartRecords = Function() synthSnap.Disks.Where(Function(d) d.Registered AndAlso Not d.IsImage).ToList()

            For Each lang In New String() {"en", "ru"}
                Dim langDict = Localization.GetDict(lang)
                For Each themeName In New String() {"light", "dark"}
                    ShellSettings.LanguageOverride = lang
                    Localization.ResetShellDict()
                    host.ThemeOverride = themeName
                    Dim scDefault As New ProbeScene With {
                        .Language = lang, .Theme = themeName, .Profile = KitProfile.Compact,
                        .ScalePercent = 100, .SetId = "unpackaged", .State = "default"
                    }
                    Dim scSelected As New ProbeScene With {
                        .Language = lang, .Theme = themeName, .Profile = KitProfile.Compact,
                        .ScalePercent = 100, .SetId = "unpackaged", .State = "selected"
                    }

                    Dim fAbout = LayoutProbe.Check(shellWin, "rail_job_about", scDefault, host)
                    SelfTest.DrainIdleForProbe()
                    check($"probe:about:{lang}:{themeName}", fAbout.Count = 0, FaultSummary(fAbout))

                    Dim fGuide = LayoutProbe.Check(shellWin, "rail_job_commands", scSelected, host)
                    SelfTest.DrainIdleForProbe()
                    check($"probe:opguide:{lang}:{themeName}", fGuide.Count = 0, FaultSummary(fGuide))

                    Dim fDmDef = LayoutProbe.Check(dmWin, "disk-manager", scDefault, host)
                    SelfTest.DrainIdleForProbe()
                    check($"probe:diskmgr-default:{lang}:{themeName}", fDmDef.Count = 0, FaultSummary(fDmDef))

                    Dim fDmSel = LayoutProbe.Check(dmWin, "disk-manager", scSelected, host)
                    SelfTest.DrainIdleForProbe()
                    check($"probe:diskmgr-selected:{lang}:{themeName}", fDmSel.Count = 0, FaultSummary(fDmSel))

                    Dim fDsSet = LayoutProbe.Check(dsWin, "rail_job_settings", scDefault, host)
                    SelfTest.DrainIdleForProbe()
                    check($"probe:disksettings-settings:{lang}:{themeName}", fDsSet.Count = 0, FaultSummary(fDsSet))

                    Dim fDsAbout = LayoutProbe.Check(dsWin, "rail_job_about", scDefault, host)
                    SelfTest.DrainIdleForProbe(collect:=True)
                    check($"probe:disksettings-about:{lang}:{themeName}", fDsAbout.Count = 0, FaultSummary(fDsAbout))

                    ' 12. LayoutProbe.CheckDialog on every ported dialog.
                    Dim dialogs As New List(Of KeyValuePair(Of String, DialogSpec)) From {
                        New KeyValuePair(Of String, DialogSpec)("question-forget", DestructiveDialogs.ForgetDisks(langDict, "Vault")),
                        New KeyValuePair(Of String, DialogSpec)("notice", WpfShellDialogs.BuildQuestion("n", langDict("vd_mgr_title"), langDict("vd_mgr_close_mounted"), {langDict("shell_btn_close")}, 0)),
                        New KeyValuePair(Of String, DialogSpec)("log-review", LogArchiveReviewDialogSpec.Build(pkgNormal, langDict, IntPtr.Zero)),
                        New KeyValuePair(Of String, DialogSpec)("log-review-over", LogArchiveReviewDialogSpec.Build(pkg, langDict, IntPtr.Zero)),
                        New KeyValuePair(Of String, DialogSpec)("shortcut", ShortcutDialogSpec.Build(langDict, New List(Of String) From {"D:\", "wipe"}, "filedo.exe", True)),
                        New KeyValuePair(Of String, DialogSpec)("disk-password", DiskSmallDialogs.BuildPasswordDialog(langDict, "Vault", New DiskSmallDialogs.DiskPasswordSession())),
                        New KeyValuePair(Of String, DialogSpec)("disk-mount-as", DiskSmallDialogs.BuildMountAsDialog(langDict, "Vault")),
                        New KeyValuePair(Of String, DialogSpec)("disk-name", DiskSmallDialogs.BuildNameDialog(langDict, "D:\Vault.fdd", "Vault-2", New HashSet(Of String) From {"Vault"})),
                        New KeyValuePair(Of String, DialogSpec)("disk-share", DiskSmallDialogs.BuildShareDialog(langDict, shareRec)),
                        New KeyValuePair(Of String, DialogSpec)("disk-new-part", DiskPartitionDialogs.BuildNewPartitionDialog(langDict, synthDisks, New HashSet(Of String) From {"Vault"}, IntPtr.Zero)),
                        New KeyValuePair(Of String, DialogSpec)("disk-destroy-part", DiskPartitionDialogs.BuildDestroyPartitionDialog(langDict, "PartDisk", "Disk 0")),
                        New KeyValuePair(Of String, DialogSpec)("disk-adopt", DiskPartitionDialogs.BuildAdoptDialog(langDict, synthDisks.Unregistered(), New HashSet(Of String) From {"Vault"})),
                        New KeyValuePair(Of String, DialogSpec)("disk-autostart", DiskPageDialogs.BuildAutostartDialog(langDict, IntPtr.Zero, autostartRecords, Function() synthSnap.Guard, Nothing, Nothing)),
                        New KeyValuePair(Of String, DialogSpec)("disk-help", DiskPageDialogs.BuildHelpDialog(langDict, False, IntPtr.Zero)),
                        New KeyValuePair(Of String, DialogSpec)("disk-welcome", DiskPageDialogs.BuildWelcomeDialog(langDict, False)),
                        New KeyValuePair(Of String, DialogSpec)("op-picker", OperationPickerDialogSpec.Build(langDict, "speed", lang))
                    }
                    For Each dlgKv In dialogs
                        Dim fDlg = LayoutProbe.CheckDialog(dlgKv.Value, scDefault, host)
                        SelfTest.DrainIdleForProbe()
                        check($"probe:dlg:{dlgKv.Key}:{lang}:{themeName}", fDlg.Count = 0, FaultSummary(fDlg))
                    Next
                    SelfTest.DrainIdleForProbe(collect:=True)
                Next
            Next

            LogReport.DiscardArchive(pkgNormal.ArchivePath)
        Catch ex As Exception
            failures.Add("exception: " & ex.ToString())
            Console.WriteLine("FAIL  verify-phase2 threw: " & ex.ToString())
        Finally
            ShellSettings.ValuesForTest = savedValues
            ShellSettings.LanguageOverride = savedLang
            Localization.ResetShellDict()
            DiskManagerController.SuppressReadsForTest = savedSuppressReads
            DiskManagerController.SuppressWelcomeForTest = savedSuppressWelcome
            DiskManagerController.SyntheticSnapshotForTest = savedSynthSnap
            DiskManagerController.SyntheticDisksForTest = savedSynthDisks
            LogReport.RootsForTest = savedRoots
            LogReport.AttachmentCeilingForTest = savedCeiling
            Try
                If Directory.Exists(tempDir) Then Directory.Delete(tempDir, True)
            Catch
            End Try
            If ownsHost Then host?.Dispose()
        End Try

        If failures.Count = 0 Then
            Console.WriteLine($"verify-phase2: PASS ({passCount} checks)")
            Return 0
        End If
        Console.WriteLine($"verify-phase2: FAIL ({failures.Count} failures, {passCount} passed)")
        Return 1
    End Function

    <System.Runtime.CompilerServices.Extension>
    Private Function ChangedIdsCountCheck(res As DraftResult, wantApplied As Boolean) As Boolean
        If res Is Nothing Then Return False
        Return (res Is DraftResult.Applied) = wantApplied
    End Function

    <System.Runtime.CompilerServices.Extension>
    Private Function IsAppliedCheck(res As DraftResult) As Boolean
        Return res Is DraftResult.Applied
    End Function

    Private Sub SynchronizationContextSet()
        System.Threading.SynchronizationContext.SetSynchronizationContext(New DispatcherSynchronizationContext(Dispatcher.CurrentDispatcher))
    End Sub

    Private Function FaultSummary(faults As IReadOnlyList(Of ProbeFault)) As String
        If faults Is Nothing OrElse faults.Count = 0 Then Return "0 faults"
        Return String.Join(" | ", faults.Select(Function(x) x.ToString()))
    End Function

    Private Function BuildSyntheticSnapshot() As DiskSnapshot
        Dim json = "{""schema"":""filedo.vd-status"",""version"":1,""at"":""2026-12-11T09:00:00Z"",""packaged"":false," &
                   """transport"":{""ready"":true,""initiator_service"":""MSiSCSI"",""reason"":""""}," &
                   """fms"":{""availability"":""ready"",""mode"":""session""}," &
                   """guard"":{""installed"":true,""running"":true,""last_run"":""2026-12-11T08:00:00Z"",""ended"":""session""," &
                   """containers"":[{""name"":""Vault"",""path"":""D:\\Vault.fdd"",""action"":""unmount"",""outcome"":""unmounted"",""reason"":""""}]}," &
                   """disks"":[" &
                   "{""kind"":""container"",""name"":""Vault"",""path"":""D:\\Vault.fdd"",""container_id"":""c1"",""registered"":true,""file"":""ok"",""profile"":""plain"",""protection"":""encrypted"",""logical_size"":10737418240,""clean"":true,""auto"":false,""carrier"":""file"",""mount"":{""letter"":""V:"",""read_only"":false,""mounted_at"":""2026-12-11T08:30:00Z"",""server_alive"":true}}," &
                   "{""kind"":""container"",""name"":""ScratchRam"",""path"":""D:\\ScratchRam.fdd"",""container_id"":""c2"",""registered"":true,""file"":""ok"",""profile"":""ram"",""protection"":""obfuscated"",""logical_size"":2147483648,""clean"":false,""auto"":true,""carrier"":""file"",""mount"":{""letter"":""R:"",""read_only"":false,""mounted_at"":""2026-12-11T08:40:00Z"",""server_alive"":true,""ram"":{""dirty_bytes"":12582912,""saving"":false,""last_good_save"":""2026-12-11T08:45:00Z"",""save_error"":""""}}}," &
                   "{""kind"":""container"",""name"":""ArchiveUnclean"",""path"":""E:\\Archive.fdd"",""container_id"":""c3"",""registered"":true,""file"":""ok"",""profile"":""sealed"",""protection"":""encrypted"",""logical_size"":5368709120,""clean"":false,""auto"":false,""shared"":true,""root_name"":""Archive"",""holder"":""fms-session"",""shared_state"":""open"",""autostart"":true,""has_stored_key"":true,""open_handles"":2,""share_read_only"":true,""carrier"":""file""}," &
                   "{""kind"":""container"",""name"":""PartDisk"",""path"":"""",""container_id"":""c4"",""registered"":true,""file"":""ok"",""profile"":""fast"",""protection"":""encrypted"",""logical_size"":21474836480,""clean"":true,""auto"":false,""carrier"":""partition"",""locator"":""fdpart:{11111111-2222-3333-4444-555555555555}""}," &
                   "{""kind"":""container"",""name"":""MissingBackup"",""path"":""Z:\\Missing.fdd"",""container_id"":""c5"",""registered"":true,""file"":""missing"",""profile"":""plain"",""protection"":""obfuscated"",""logical_size"":1073741824,""auto"":false,""carrier"":""file""}," &
                   "{""kind"":""image"",""path"":""D:\\Tools.iso"",""letter"":""I:"",""mounted_at"":""2026-12-11T08:50:00Z""}" &
                   "]}"
        Dim prob = ""
        Return DiskSnapshot.Parse(json, prob)
    End Function

    Private Function BuildSyntheticDisksDoc() As VdDisksDoc
        Dim json = "{""schema"":""filedo.vd-disks"",""version"":1,""available"":true,""reason"":"""",""disks"":[" &
                   "{""number"":0,""guid"":""{AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE}"",""model"":""NVMe Synth 1TB"",""bus"":""NVMe"",""size"":1000204886016,""style"":""gpt"",""online"":true,""usable"":true,""reason"":"""",""warning"":""""," &
                   """partitions"":[{""number"":1,""guid"":""{11111111-2222-3333-4444-555555555555}"",""offset"":1048576,""length"":21474836480,""kind"":""fileDO"",""fileDO"":true,""letters"":[],""registered"":""PartDisk""}," &
                   "{""number"":2,""guid"":""{66666666-7777-8888-9999-000000000000}"",""offset"":107374182400,""length"":10737418240,""kind"":""fileDO"",""fileDO"":true,""letters"":[],""registered"":""""}]," &
                   """free"":[{""offset"":21475885056,""length"":16777216,""usable"":false,""reason"":""too-small""}," &
                   "{""offset"":30000000000,""length"":64424509440,""usable"":true,""reason"":""""}," &
                   "{""offset"":200000000000,""length"":107374182400,""usable"":true,""reason"":""""}]}," &
                   "{""number"":1,""guid"":""{99999999-8888-7777-6666-555555555555}"",""model"":""USB Flash MBR"",""bus"":""USB"",""size"":32000000000,""style"":""mbr"",""online"":true,""usable"":false,""reason"":""mbr"",""warning"":""vhd""," &
                   """partitions"":[{""number"":1,""guid"":"""",""offset"":1048576,""length"":16000000000,""kind"":""basic-data"",""fileDO"":false,""letters"":[""E:""],""registered"":""""}]," &
                   """free"":[{""offset"":16001048576,""length"":15000000000,""usable"":false,""reason"":""mbr""}]}" &
                   "]}"
        Dim prob = ""
        Return VdDisksDoc.Parse(json, prob)
    End Function

End Module
