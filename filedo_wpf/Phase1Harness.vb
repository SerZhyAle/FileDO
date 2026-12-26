Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Windows
Imports System.Windows.Controls
Imports System.Windows.Media
Imports System.Windows.Media.Imaging
Imports System.Windows.Threading
Imports Microsoft.Win32
Imports Sza.UiKit.Glyphs
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model
Imports Sza.UiKit.Probe
Imports Sza.UiKit.Shell

' Automated Phase 1 verification (--verify-phase1), synthetic screenshots (--capture-phase1),
' and desktop timing harness (--bench-pages).
Public Module Phase1Harness

    Private Const Rounds As Integer = 20
    Private Const WarmBudgetMs As Double = 150.0
    Private Const FirstBudgetMs As Double = 500.0

    <DllImport("dwmapi.dll")>
    Private Function DwmFlush() As Integer
    End Function

    Public Function RunVerify() As Integer
        System.Threading.SynchronizationContext.SetSynchronizationContext(New DispatcherSynchronizationContext(Dispatcher.CurrentDispatcher))
        Dim failures As New List(Of String)()
        Dim passCount As Integer = 0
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
        Dim savedDemo = HistoryPageSpec.DemoRowsForCapture
        Dim savedKeyOverride = ShellSettings.KeyPathOverride
        Dim savedCtxRoot = ExplorerContextMenu.RegRootForTest
        Dim savedMachineCtxRoot = ExplorerContextMenu.MachineRegRootForTest
        Dim savedStartupPath = StartupRegistration.RunPathOverride
        Dim scratchId = Guid.NewGuid().ToString("N")
        Dim scratchRegKey = "Software\FileDO_WpfTest_" & scratchId
        Dim scratchCtxRoot = "Software\FileDO_WpfCtxTest_" & scratchId
        Dim scratchMachineCtxRoot = "Software\FileDO_WpfMachineCtxTest_" & scratchId
        Dim scratchStartupKey = "Software\FileDO_WpfStartupTest_" & scratchId
        Dim tempDir = Path.Combine(Path.GetTempPath(), "filedo_wpf_verify_" & scratchId)

        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Try
            ' 1. Glyph provenance & catalog verification.
            Dim provProblems = GlyphProvenance.Problems()
            check("glyphs:provenance", provProblems.Count = 0,
                  If(provProblems.Count = 0,
                     $"{GlyphProvenance.RecordedCount()} verified ({GlyphProvenance.CatalogVersions()})",
                     String.Join("; ", provProblems)))

            Dim catalog = FileDoKitHost.EnsureKitSession(host, ownsHost)
            Dim gc = GlyphCatalog.Current

            Dim requiredGlyphs = {
                "action.choose-file", "action.choose-folder", "action.clear-input", "action.confirm",
                "action.copy", "action.paste", "action.redo", "action.refresh", "action.search",
                "action.undo", "app.help", "app.info", "app.settings", "content.history",
                "nav.back", "nav.collapse", "nav.dropdown", "nav.exit", "nav.expand", "nav.forward",
                "nav.go-to", "nav.more", "nav.open-external", "status.error", "status.locked",
                "status.ok", "status.unknown", "status.warning"
            }
            Dim missingGlyphs = requiredGlyphs.Where(Function(g) gc.Find(g) Is Nothing).ToList()
            check("glyphs:catalog-all", missingGlyphs.Count = 0,
                  If(missingGlyphs.Count = 0, $"{requiredGlyphs.Length} kit+shell glyphs parsed", "missing: " & String.Join(", ", missingGlyphs)))

            ' Verify all 6 groups and 44 entries have valid glyphs; Commander's own entry is the 45th where it is installed.
            Dim tree = ShellWindowSpec.BuildNavTree(host)
            Dim entries = New List(Of NavEntry)()
            For Each sec In tree.Sections
                If sec.Entries IsNot Nothing Then entries.AddRange(sec.Entries)
            Next
            Dim badNavGlyphs = entries.Where(Function(e) gc.Find(e.Glyph) Is Nothing).Select(Function(e) e.Id & ":" & e.Glyph).ToList()
            check("nav:tree-5-groups-42-entries", tree.Sections.Length = 6 AndAlso entries.Count = If(CommanderLink.Find() Is Nothing, 44, 45) AndAlso badNavGlyphs.Count = 0,
                  $"sections={tree.Sections.Length}, entries={entries.Count}, badGlyphs={badNavGlyphs.Count}")

            ' 2. Five-language localization & IKitStrings parity.
            For Each lang In Localization.Languages
                Dim d = Localization.GetDict(lang)
                ShellSettings.LanguageOverride = lang
                Dim s = host.Strings
                Dim ok = d.Count > 1000 AndAlso Not String.IsNullOrWhiteSpace(s.Search) AndAlso
                         Not String.IsNullOrWhiteSpace(s.Apply) AndAlso Not String.IsNullOrWhiteSpace(s.DetailsPane)
                check("i18n:" & lang, ok, $"dict={d.Count}, search='{s.Search}'")
            Next
            ShellSettings.LanguageOverride = Nothing

            ' 3. Settings HKCU round-trip on scratch registry keys (no user HKCU pollution).
            ShellSettings.ValuesForTest = Nothing
            ShellSettings.KeyPathOverride = scratchRegKey
            ExplorerContextMenu.RegRootForTest = scratchCtxRoot
            ExplorerContextMenu.MachineRegRootForTest = scratchMachineCtxRoot
            StartupRegistration.RunPathOverride = scratchStartupKey

            ShellSettings.SetThemeChoice("dark")
            ShellSettings.SetLanguage("ru")
            ShellSettings.SetHistoryEnabled(False)
            ShellSettings.SetMinimizeToTray(True)
            ShellSettings.SetFinishNotification(False)
            ShellSettings.SetAcceptsRestrictedCommands(True)
            Dim startupErr As String = Nothing
            Dim startupOk = StartupRegistration.SetChoice("tray", startupErr)
            Dim ctxMsg As String = Nothing
            Dim ctxApplyOk = ExplorerContextMenu.Apply(True, {"file_secure", "file_unsecure", "file_reveal", "file_info", "folder_backup"}, ctxMsg)
            Dim ctxHasKeys As Boolean = False
            Dim ctxGroupLabel As String = Nothing
            Dim ctxUnsecureApplies As String = Nothing
            Dim ctxRevealApplies As String = Nothing
            Dim ctxSecureApplies As String = Nothing
            Dim ctxInfoApplies As String = Nothing
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath)
                ctxGroupLabel = TryCast(k?.GetValue("MUIVerb"), String)
            End Using
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath & "\shell\70Info\command")
                ctxHasKeys = k IsNot Nothing
            End Using
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath & "\shell\20Unsecure")
                ctxUnsecureApplies = TryCast(k?.GetValue("AppliesTo"), String)
            End Using
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath & "\shell\30Reveal")
                ctxRevealApplies = TryCast(k?.GetValue("AppliesTo"), String)
            End Using
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath & "\shell\10Secure")
                ctxSecureApplies = TryCast(k?.GetValue("AppliesTo"), String)
            End Using
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath & "\shell\70Info")
                ctxInfoApplies = TryCast(k?.GetValue("AppliesTo"), String)
            End Using
            Dim ctxAppliesOk = ctxUnsecureApplies = ExplorerContextMenu.ContainerAppliesTo AndAlso
                               ctxRevealApplies = ExplorerContextMenu.ContainerAppliesTo AndAlso
                               ctxSecureApplies Is Nothing AndAlso
                               ctxInfoApplies Is Nothing

            ' HKLM-wins: active machine FileDO file menu suppresses HKCU file menu and cleans stale owned copy,
            ' while leaving folder menu intact when HKLM Directory\shell\FileDO is absent.
            Using mk = Registry.CurrentUser.CreateSubKey(scratchMachineCtxRoot & "\Classes\" & ExplorerContextMenu.MachineFileGroupRelPath)
                mk.SetValue("MUIVerb", "File DO..", RegistryValueKind.String)
                mk.SetValue(ExplorerContextMenu.OwnerValueName, "C:\Program Files\FileDO\filedo.exe", RegistryValueKind.String)
            End Using
            ' The menu made by an earlier start is doubled now: it goes without Settings being applied, the
            ' folder one, which the installer has not registered, stays (FILEDO-0990).
            Dim ctxDoubledGone = ExplorerContextMenu.Apply(True, {"folder_backup"}, ctxMsg)
            Using uk = Registry.CurrentUser.CreateSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath)
                uk.SetValue(ExplorerContextMenu.OwnerValueName, "C:\old\filedo_win.exe", RegistryValueKind.String)
            End Using
            ctxDoubledGone = ctxDoubledGone AndAlso ExplorerContextMenu.RemoveDoubledMenus() AndAlso Not ExplorerContextMenu.RemoveDoubledMenus()
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath)
                ctxDoubledGone = ctxDoubledGone AndAlso k Is Nothing
            End Using
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FolderGroupRelPath)
                ctxDoubledGone = ctxDoubledGone AndAlso k IsNot Nothing
            End Using
            Dim ctxHklmApplyOk = ExplorerContextMenu.Apply(True, {"file_info", "folder_backup"}, ctxMsg)
            Dim ctxFileSuppressed As Boolean = False
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath)
                ctxFileSuppressed = ctxDoubledGone AndAlso k Is Nothing
            End Using
            Dim ctxFolderKept As Boolean = False
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FolderGroupRelPath & "\shell\10Backup\command")
                ctxFolderKept = k IsNot Nothing
            End Using
            ' Unowned HKCU file key must not be deleted on HKLM-wins stand-down.
            Using uk = Registry.CurrentUser.CreateSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath)
                uk.SetValue("MUIVerb", "Custom", RegistryValueKind.String)
            End Using
            Dim ctxUnownedSafeOk = ExplorerContextMenu.Apply(True, {"file_info", "folder_backup"}, ctxMsg)
            Dim ctxUnownedKept As Boolean = False
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath)
                ctxUnownedKept = k IsNot Nothing
            End Using
            Registry.CurrentUser.DeleteSubKeyTree(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath, False)
            Registry.CurrentUser.DeleteSubKeyTree(scratchMachineCtxRoot, False)

            ' Language change resync (FILEDO-0869): rewrites per-user FileDO.ContextMenu labels
            ' immediately when ContextMenuEnabled is True and not suppressed by HKLM.
            ShellSettings.SetLanguage("en")
            Dim ctxResyncApplyOk = ExplorerContextMenu.Apply(True, {"file_secure", "folder_backup"}, ctxMsg)
            Dim ctxResyncEnSecure As String = Nothing
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath & "\shell\10Secure")
                ctxResyncEnSecure = TryCast(k?.GetValue("MUIVerb"), String)
            End Using
            ShellSettings.SetLanguage("ru")
            ExplorerContextMenu.ResyncForLanguageChange()
            Dim ctxResyncRuSecure As String = Nothing
            Dim ctxResyncRuBackup As String = Nothing
            Dim ctxResyncGroupLabel As String = Nothing
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath)
                ctxResyncGroupLabel = TryCast(k?.GetValue("MUIVerb"), String)
            End Using
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath & "\shell\10Secure")
                ctxResyncRuSecure = TryCast(k?.GetValue("MUIVerb"), String)
            End Using
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FolderGroupRelPath & "\shell\10Backup")
                ctxResyncRuBackup = TryCast(k?.GetValue("MUIVerb"), String)
            End Using
            ' Disabled ContextMenuEnabled leaves registry untouched on language change.
            ShellSettings.SetContextMenuEnabled(False)
            ShellSettings.SetLanguage("de")
            ExplorerContextMenu.ResyncForLanguageChange()
            Dim ctxResyncDisabledSecure As String = Nothing
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath & "\shell\10Secure")
                ctxResyncDisabledSecure = TryCast(k?.GetValue("MUIVerb"), String)
            End Using
            ' HKLM-wins during resync suppresses HKCU file group while updating folder group.
            ShellSettings.SetContextMenuEnabled(True)
            Using mk = Registry.CurrentUser.CreateSubKey(scratchMachineCtxRoot & "\Classes\" & ExplorerContextMenu.MachineFileGroupRelPath)
                mk.SetValue("MUIVerb", "File DO..", RegistryValueKind.String)
                mk.SetValue(ExplorerContextMenu.OwnerValueName, "C:\Program Files\FileDO\filedo.exe", RegistryValueKind.String)
            End Using
            ShellSettings.SetLanguage("fr")
            ExplorerContextMenu.ResyncForLanguageChange()
            Dim ctxResyncHklmFileGone As Boolean = False
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath)
                ctxResyncHklmFileGone = k Is Nothing
            End Using
            Dim ctxResyncFrBackup As String = Nothing
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FolderGroupRelPath & "\shell\10Backup")
                ctxResyncFrBackup = TryCast(k?.GetValue("MUIVerb"), String)
            End Using
            Registry.CurrentUser.DeleteSubKeyTree(scratchMachineCtxRoot, False)
            ShellSettings.SetLanguage("ru")
            Dim ctxResyncOk = ctxResyncApplyOk AndAlso
                              ctxResyncEnSecure = Localization.GetDict("en")("rail_job_secure") AndAlso
                              ctxResyncRuSecure = Localization.GetDict("ru")("rail_job_secure") AndAlso
                              ctxResyncRuBackup = Localization.GetDict("ru")("rail_job_backup") AndAlso
                              ctxResyncGroupLabel = ExplorerContextMenu.DefaultGroupLabel AndAlso
                              ctxResyncDisabledSecure = Localization.GetDict("ru")("rail_job_secure") AndAlso
                              ctxResyncHklmFileGone AndAlso
                              ctxResyncFrBackup = Localization.GetDict("fr")("rail_job_backup")

            Dim ctxRemoveOk = ExplorerContextMenu.Apply(False, Array.Empty(Of String)(), ctxMsg)
            Dim ctxRemoved As Boolean = False
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath)
                ctxRemoved = k Is Nothing
            End Using

            Dim settingsOk = ShellSettings.ThemeChoice() = "dark" AndAlso
                             ShellSettings.Language() = "ru" AndAlso
                             Not ShellSettings.HistoryEnabled() AndAlso
                             ShellSettings.MinimizeToTray() AndAlso
                             Not ShellSettings.FinishNotification() AndAlso
                             ShellSettings.AcceptsRestrictedCommands() AndAlso
                             startupOk AndAlso ShellSettings.Autostart() = "tray" AndAlso
                             ctxApplyOk AndAlso ctxHasKeys AndAlso ctxAppliesOk AndAlso ctxGroupLabel = ExplorerContextMenu.DefaultGroupLabel AndAlso
                             ctxHklmApplyOk AndAlso ctxFileSuppressed AndAlso ctxFolderKept AndAlso
                             ctxUnownedSafeOk AndAlso ctxUnownedKept AndAlso
                             ctxResyncOk AndAlso
                             ctxRemoveOk AndAlso ctxRemoved
            check("settings:registry-roundtrip", settingsOk,
                  $"theme={ShellSettings.ThemeChoice()}, lang={ShellSettings.Language()}, startup={startupOk}, ctxWrite={ctxHasKeys}, ctxApplies={ctxAppliesOk}, label={ctxGroupLabel}, hklmWin={ctxFileSuppressed}/{ctxFolderKept}, unownedKept={ctxUnownedKept}, ctxResync={ctxResyncOk}, ctxClean={ctxRemoved}")

            ' 4. History ReadReportView round-trip (small and truncated).
            Directory.CreateDirectory(tempDir)
            Dim smallPath = Path.Combine(tempDir, "report_small.log")
            File.WriteAllText(smallPath, "Line 1" & Environment.NewLine & "Verdict: PASS", New UTF8Encoding(False))
            Dim smallRead = HistoryPageSpec.ReadReportView(smallPath, "truncated")

            Dim bigPath = Path.Combine(tempDir, "report_big.log")
            Dim sb As New StringBuilder()
            For i = 1 To 10000
                sb.AppendLine($"2026-12-10 12:00:00 line {i:00000} synthetic test payload for head/tail cut verification")
            Next
            File.WriteAllText(bigPath, sb.ToString(), New UTF8Encoding(False))
            Dim bigRead = HistoryPageSpec.ReadReportView(bigPath, "truncated")
            check("history:read-report-view",
                  smallRead.Contains("Verdict: PASS") AndAlso bigRead.Contains("line 00001") AndAlso bigRead.Contains("[.. truncated ..]") AndAlso bigRead.Contains("line 10000"),
                  $"smallLen={smallRead.Length}, bigLen={bigRead.Length}")

            ' 4b. History report header parsing (operation + status) and Protect novice labels (FILEDO-0785).
            Dim hOpKey = ""
            Dim hOpFallback = ""
            Dim hVerdict = ""
            HistoryPageSpec.ParseReportHeaderLines(
                {
                    "FileDO Run Report",
                    "Command: --events ""C:\Users\demo\runs\1.jsonl"" --stop-file ""C:\Users\demo\runs\1.stop"" ""C:\My Docs\secret.txt"" secure --turbo pe:FILEDO_SHELL_CRED",
                    "Verdict: Done",
                    "Exit Code: 0",
                    New String("-"c, 60)
                }, hOpKey, hOpFallback, hVerdict)
            Dim parseSecOk = (hOpKey = "rail_job_secure" AndAlso hVerdict = "done")

            HistoryPageSpec.ParseReportHeaderLines(
                {
                    "Command: --events a.jsonl --stop-file a.stop ""D:\Vault\a.fd-sec"" unsecure del",
                    "Verdict: Failed",
                    "Exit Code: 20"
                }, hOpKey, hOpFallback, hVerdict)
            Dim parseUnsOk = (hOpKey = "rail_job_unsecure" AndAlso hVerdict = "failed")

            HistoryPageSpec.ParseReportHeaderLines(
                {
                    "Command: filedo backup verify ""E:\Backups\a.zip""",
                    "Verdict: Stopped",
                    "Exit Code: 16"
                }, hOpKey, hOpFallback, hVerdict)
            Dim parseBkOk = (hOpKey = "rail_job_backup_verify" AndAlso hVerdict = "stopped")

            HistoryPageSpec.ParseReportHeaderLines(
                {
                    "Command: vd mount ""D:\disk.fdd""",
                    "Exit Code: 0"
                }, hOpKey, hOpFallback, hVerdict)
            Dim parseVdOk = (hOpKey = "rail_job_vd_mount" AndAlso hVerdict = "done")

            HistoryPageSpec.ParseReportHeaderLines(
                {
                    "Command: file ""C:\tmp\x.bin"" wipe -y",
                    "Verdict: Not proven"
                }, hOpKey, hOpFallback, hVerdict)
            Dim parseWipeOk = (hOpKey = "rail_job_wipe" AndAlso hVerdict = "not_proven")

            Dim emptyRow As New HistoryPageSpec.HistoryReportRow With {.FileName = "report_empty.log"}
            Dim fallbackOk = (HistoryPageSpec.OperationDisplay(emptyRow) = "report_empty.log" AndAlso
                              HistoryPageSpec.StatusDisplay(emptyRow) = "-" AndAlso
                              HistoryPageSpec.StatusTone(emptyRow) = Tone.Neutral)
            Dim demos = HistoryPageSpec.SyntheticDemoRows()
            Dim demoOk = (demos.Count = 3 AndAlso
                          demos(0).OperationKey = "rail_job_speed" AndAlso demos(0).VerdictKind = "passed" AndAlso
                          demos(1).OperationKey = "rail_job_damaged" AndAlso demos(1).VerdictKind = "passed" AndAlso
                          demos(2).OperationKey = "rail_job_capacity" AndAlso demos(2).VerdictKind = "passed")
            check("history:parse-header",
                  parseSecOk AndAlso parseUnsOk AndAlso parseBkOk AndAlso parseVdOk AndAlso parseWipeOk AndAlso fallbackOk AndAlso demoOk,
                  $"sec={parseSecOk}, uns={parseUnsOk}, bk={parseBkOk}, vd={parseVdOk}, wipe={parseWipeOk}, fallback={fallbackOk}, demo={demoOk}")

            Dim histPage = HistoryPageSpec.Build(host)
            Dim hasDupRefresh = histPage.List.Commands.Any(Function(c) String.Equals(c.Id, "refresh-reports", StringComparison.Ordinal))
            check("history:single-refresh-cmd",
                  Not hasDupRefresh,
                  If(hasDupRefresh, "refresh-reports still registered", $"commands={histPage.List.Commands.Length}, no refresh-reports"))

            Dim saveCopyCmd = histPage.List.Commands.FirstOrDefault(Function(c) String.Equals(c.Id, "save-report-copy", StringComparison.Ordinal))
            Dim saveCmdMetaOk = (saveCopyCmd IsNot Nothing AndAlso
                                 saveCopyCmd.Glyph = "action.export" AndAlso
                                 saveCopyCmd.NeedsSelection AndAlso
                                 saveCopyCmd.SingleSelection AndAlso
                                 saveCopyCmd.Place = (CommandPlace.Bar Or CommandPlace.RowMenu))
            Dim copyRealPath = Path.Combine(tempDir, "report_copy_real.log")
            File.WriteAllText(copyRealPath, "stale", New UTF8Encoding(False))
            Dim realRow As New HistoryPageSpec.HistoryReportRow With {.FullPath = smallPath, .FileName = "report_small.log"}
            HistoryPageSpec.CopyReportTo(realRow, copyRealPath)
            Dim copyRealOk = File.ReadAllText(copyRealPath, New UTF8Encoding(False)).Contains("Verdict: PASS")
            Dim copyDemoPath = Path.Combine(tempDir, "report_copy_demo.log")
            Dim demoRow = demos(0)
            HistoryPageSpec.CopyReportTo(demoRow, copyDemoPath)
            Dim demoBytes = File.ReadAllBytes(copyDemoPath)
            Dim demoNoBom = Not (demoBytes.Length >= 3 AndAlso demoBytes(0) = &HEF AndAlso demoBytes(1) = &HBB AndAlso demoBytes(2) = &HBF)
            Dim copyDemoOk = demoNoBom AndAlso File.ReadAllText(copyDemoPath, New UTF8Encoding(False)).Contains("Read speed: 512.4 MB/s")
            Dim saveStringsOk = True
            Dim saveStringsDetail = ""
            For Each langCode In New String() {"en", "ru", "uk", "de", "fr"}
                Dim d = Localization.GetDict(langCode)
                For Each sk In New String() {"shell_btn_save_report_copy", "shell_report_save_filter", "shell_report_saved_fmt", "shell_report_save_failed"}
                    Dim v = ""
                    If Not d.TryGetValue(sk, v) OrElse String.IsNullOrWhiteSpace(v) OrElse v.Contains("...") OrElse v.Contains("|") Then
                        saveStringsOk = False : saveStringsDetail &= $"{langCode}:{sk}={v}; "
                    End If
                Next
            Next
            check("history:save-copy-cmd",
                  saveCmdMetaOk AndAlso copyRealOk AndAlso copyDemoOk AndAlso saveStringsOk,
                  $"meta={saveCmdMetaOk}, real={copyRealOk}, demo={copyDemoOk}, i18n={saveStringsOk}{If(saveStringsDetail = "", "", " " & saveStringsDetail)}")

            Dim kitStrings As IKitStrings = New FileDoKitStrings()
            Dim bareNothing = New Dictionary(Of String, String)(StringComparer.Ordinal) From {
                {"en", "Nothing selected"},
                {"ru", "Ничего не выбрано"},
                {"uk", "Нічого не вибрано"},
                {"de", "Nichts ausgewählt"},
                {"fr", "Aucune sélection"}
            }
            Dim tipOk = True
            Dim tipDetail = ""
            Dim seenTips As New HashSet(Of String)(StringComparer.Ordinal)
            Dim savedLangTip = ShellSettings.LanguageOverride
            Try
                For Each langCode In New String() {"en", "ru", "uk", "de", "fr"}
                    ShellSettings.LanguageOverride = langCode
                    Dim tip = kitStrings.NothingSelected
                    If String.IsNullOrWhiteSpace(tip) OrElse
                       String.Equals(tip, bareNothing(langCode), StringComparison.Ordinal) OrElse
                       tip.Contains("...") OrElse
                       Not seenTips.Add(tip) Then
                        tipOk = False : tipDetail &= $"{langCode}:{tip}; "
                    End If
                Next
            Finally
                ShellSettings.LanguageOverride = savedLangTip
            End Try
            check("kit:nothing-selected-tip", tipOk, If(tipOk, "5 locales distinct tip", tipDetail))

            Dim labelsOk = True
            Dim labelDetail = ""
            Dim prevLang = ShellSettings.LanguageOverride
            Try
                For Each langCode In New String() {"en", "ru", "uk", "de", "fr"}
                    Dim d = Localization.GetDict(langCode)
                    For Each rk In New String() {"shell_run_mode_turbo", "shell_run_mode_background", "shell_run_mode_verified"}
                        Dim v = ""
                        If Not d.TryGetValue(rk, v) OrElse v.Contains("--") Then
                            labelsOk = False : labelDetail &= $"{langCode}:{rk}={v}; "
                        End If
                    Next
                    If d.ContainsKey("shell_opt_here") Then
                        labelsOk = False : labelDetail &= $"{langCode}:shell_opt_here-present; "
                    End If
                    For Each hk In New String() {"rail_job_secure", "shell_fdsec_dest", "shell_fdsec_unsecure_dest",
                                                 "shell_history_col_time", "shell_history_col_operation",
                                                 "shell_history_col_status", "shell_history_col_report", "shell_history_col_size",
                                                 "shell_history_unit_b", "shell_history_unit_kib", "shell_history_unit_mib",
                                                 "rail_job_vd_save"}
                        Dim v = ""
                        If Not d.TryGetValue(hk, v) OrElse String.IsNullOrWhiteSpace(v) Then
                            labelsOk = False : labelDetail &= $"{langCode}:missing-{hk}; "
                        End If
                    Next
                    If langCode = "en" Then
                        If Not d("rail_job_secure").ToLowerInvariant().Contains("folder") Then
                            labelsOk = False : labelDetail &= "en:rail_job_secure-no-folder; "
                        End If
                        If Not d("shell_fdsec_unsecure_dest").ToLowerInvariant().Contains("beside the container") Then
                            labelsOk = False : labelDetail &= "en:shell_fdsec_unsecure_dest-no-beside; "
                        End If
                    End If
                    If langCode = "ru" AndAlso (d("rail_job_vd_save").ToLowerInvariant().Contains("ram") OrElse Not d("rail_job_vd_save").Contains("ОЗУ")) Then
                        labelsOk = False : labelDetail &= $"ru:rail_job_vd_save={d("rail_job_vd_save")}; "
                    ElseIf langCode = "uk" AndAlso (d("rail_job_vd_save").ToLowerInvariant().Contains("ram") OrElse Not d("rail_job_vd_save").Contains("ОЗП")) Then
                        labelsOk = False : labelDetail &= $"uk:rail_job_vd_save={d("rail_job_vd_save")}; "
                    ElseIf (langCode = "en" OrElse langCode = "de" OrElse langCode = "fr") AndAlso Not d("rail_job_vd_save").Contains("(RAM)") Then
                        labelsOk = False : labelDetail &= $"{langCode}:rail_job_vd_save={d("rail_job_vd_save")}; "
                    End If

                    ShellSettings.LanguageOverride = langCode
                    Localization.ResetShellDict()
                    Dim expectedB = "980 " & d("shell_history_unit_b")
                    Dim expectedKiB = "1.8 " & d("shell_history_unit_kib")
                    Dim expectedMiB = "2.0 " & d("shell_history_unit_mib")
                    Dim gotB = HistoryPageSpec.SizeDisplay(demos(2))
                    Dim gotKiB = HistoryPageSpec.SizeDisplay(demos(0))
                    Dim gotMiB = HistoryPageSpec.FormatSize(2L * 1024L * 1024L)
                    If gotB <> expectedB OrElse gotKiB <> expectedKiB OrElse gotMiB <> expectedMiB Then
                        labelsOk = False : labelDetail &= $"{langCode}:size({gotB}/{gotKiB}/{gotMiB}); "
                    End If
                Next
            Finally
                ShellSettings.LanguageOverride = prevLang
                Localization.ResetShellDict()
            End Try
            check("protect:novice-labels", labelsOk, If(labelsOk, "5 locales clean", labelDetail))

            ' 4c. First-launch Check landing and plain-language Check option captions + CLI-token tooltips (FILEDO-0863).
            Dim landingSpec = ShellWindowSpec.CreateWindowSpec(host)
            Dim savedValsForDefault = ShellSettings.ValuesForTest
            ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
            Dim defaultLastPage = ShellSettings.LastPage()
            ShellSettings.ValuesForTest = savedValsForDefault
            Dim landingOk = String.Equals(landingSpec.FirstPage, "rail_job_capacity", StringComparison.Ordinal) AndAlso
                            String.Equals(defaultLastPage, "rail_job_capacity", StringComparison.Ordinal)
            Dim optOk = True
            Dim optDetail = ""
            Dim optPairs = {
                Tuple.Create("shell_opt_autodel", "fl_del", "del"),
                Tuple.Create("shell_opt_nodel", "fl_nodel", "nodel"),
                Tuple.Create("shell_opt_short", "fl_short", "short"),
                Tuple.Create("shell_opt_nohist", "fl_nohist", "nohist")
            }
            Dim rawTokens = {"(del)", "(nodel)", "(short)", "(nohist)", "history.json", "--"}
            prevLang = ShellSettings.LanguageOverride
            Dim savedDriveReads = WpfJobPageView.DriveReadsEnabled
            Try
                WpfJobPageView.DriveReadsEnabled = False
                For Each langCode In Localization.Languages
                    Dim d = Localization.GetDict(langCode)
                    For Each pair In optPairs
                        Dim cap = ""
                        If Not d.TryGetValue(pair.Item1, cap) OrElse String.IsNullOrWhiteSpace(cap) Then
                            optOk = False : optDetail &= $"{langCode}:missing-{pair.Item1}; "
                        Else
                            For Each tok In rawTokens
                                If cap.Contains(tok) Then
                                    optOk = False : optDetail &= $"{langCode}:{pair.Item1}-has-{tok}; "
                                End If
                            Next
                        End If
                        Dim tip = ""
                        If Not d.TryGetValue(pair.Item2, tip) OrElse String.IsNullOrWhiteSpace(tip) OrElse
                           Not tip.Contains(pair.Item3) OrElse
                           (pair.Item3 = "nohist" AndAlso Not tip.Contains("history.json")) Then
                            optOk = False : optDetail &= $"{langCode}:{pair.Item2}-bad-tip; "
                        End If
                    Next
                Next
                ShellSettings.LanguageOverride = "en"
                Localization.ResetShellDict()
                Dim capView As New WpfJobPageView(host, New JobSessionController(), "rail_job_capacity", Nothing)
                Dim tips = capView.OptionTooltipsForTest()
                For Each pair In optPairs
                    Dim tipVal As String = Nothing
                    If Not tips.TryGetValue(pair.Item1, tipVal) OrElse String.IsNullOrWhiteSpace(tipVal) OrElse
                       Not tipVal.Contains(pair.Item3) OrElse
                       (pair.Item3 = "nohist" AndAlso Not tipVal.Contains("history.json")) Then
                        optOk = False : optDetail &= $"view:{pair.Item1}-tip={tipVal}; "
                    End If
                Next
            Finally
                WpfJobPageView.DriveReadsEnabled = savedDriveReads
                ShellSettings.LanguageOverride = prevLang
                Localization.ResetShellDict()
            End Try
            check("check:first-launch-and-options",
                  landingOk AndAlso optOk,
                  If(landingOk AndAlso optOk,
                     $"firstPage={landingSpec.FirstPage}, defaultLastPage={defaultLastPage}, 5 locales + view tooltips ok",
                     $"firstPage={landingSpec.FirstPage}, defaultLastPage={defaultLastPage}, {optDetail}"))

            ' 4d. Plain-language Speed subtitle, Thorough warning, and Capacity explanation (FILEDO-0864).
            Dim scOk = True
            Dim scDetail = ""
            Dim scKeys = {
                "purpose_job_speed",
                "shell_preset_thorough_speed",
                "shell_preset_thorough_speed_tip",
                "shell_hint_speed_thorough",
                "shell_hint_capacity_how"
            }
            Dim ruMissingYo = {"займет", "разделенное", "свое "}
            Dim enDash = ChrW(&H2013)
            Dim emDash = ChrW(&H2014)
            prevLang = ShellSettings.LanguageOverride
            savedDriveReads = WpfJobPageView.DriveReadsEnabled
            Try
                WpfJobPageView.DriveReadsEnabled = False
                For Each langCode In Localization.Languages
                    Dim d = Localization.GetDict(langCode)
                    For Each k In scKeys
                        Dim val = ""
                        If Not d.TryGetValue(k, val) OrElse String.IsNullOrWhiteSpace(val) Then
                            scOk = False : scDetail &= $"{langCode}:missing-{k}; "
                            Continue For
                        End If
                        If val.Contains("...") OrElse val.Contains(enDash) OrElse val.Contains(emDash) Then
                            scOk = False : scDetail &= $"{langCode}:style-{k}; "
                        End If
                        If langCode = "ru" Then
                            For Each bad In ruMissingYo
                                If val.Contains(bad) Then
                                    scOk = False : scDetail &= $"{langCode}:yo-{k}-{bad.Trim()}; "
                                End If
                            Next
                        End If
                    Next
                    Dim speedPurpose = ""
                    Dim thoroughCap = ""
                    Dim thoroughTip = ""
                    Dim speedHint = ""
                    Dim capHint = ""
                    d.TryGetValue("purpose_job_speed", speedPurpose)
                    d.TryGetValue("shell_preset_thorough_speed", thoroughCap)
                    d.TryGetValue("shell_preset_thorough_speed_tip", thoroughTip)
                    d.TryGetValue("shell_hint_speed_thorough", speedHint)
                    d.TryGetValue("shell_hint_capacity_how", capHint)
                    If speedPurpose.IndexOf("configurable payload sizes", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
                       speedPurpose.Contains("(max)") Then
                        scOk = False : scDetail &= $"{langCode}:purpose-jargon; "
                    End If
                    If thoroughCap.Contains("(max)") Then
                        scOk = False : scDetail &= $"{langCode}:thorough-cap-has-max; "
                    End If
                    If Not thoroughTip.Contains("(max)") Then
                        scOk = False : scDetail &= $"{langCode}:thorough-tip-missing-max; "
                    End If
                    If Not speedHint.Contains("10") Then
                        scOk = False : scDetail &= $"{langCode}:speed-hint-missing-10; "
                    End If
                    If Not capHint.Contains("95%") OrElse Not capHint.Contains("100") OrElse Not capHint.Contains("1000") Then
                        scOk = False : scDetail &= $"{langCode}:cap-hint-missing-facts; "
                    End If
                Next

                ShellSettings.LanguageOverride = "en"
                Localization.ResetShellDict()
                Dim speedView As New WpfJobPageView(host, New JobSessionController(), "rail_job_speed", Nothing)
                speedView.Measure(New Size(900, 700))
                speedView.Arrange(New Rect(0, 0, 900, 700))
                If speedView.ThoroughPresetCaptionForTest.Contains("(max)") OrElse
                   Not speedView.ThoroughPresetTooltipForTest.Contains("(max)") OrElse
                   Not speedView.PresetHintVisibleForTest OrElse
                   speedView.PresetHintAutomationIdForTest <> "preset-hint" OrElse
                   speedView.PresetHintTextForTest <> Localization.T("shell_hint_speed_thorough") OrElse
                   Double.IsNaN(speedView.DesiredSize.Width) OrElse Double.IsNaN(speedView.DesiredSize.Height) Then
                    scOk = False : scDetail &= "speed-view-mismatch; "
                End If
                speedView.SelectThoroughPresetForTest()
                If Not speedView.PresetHintVisibleForTest OrElse
                   speedView.PresetHintTextForTest <> Localization.T("shell_hint_speed_thorough") Then
                    scOk = False : scDetail &= "speed-thorough-hint-mismatch; "
                End If

                Dim capHintView As New WpfJobPageView(host, New JobSessionController(), "rail_job_capacity", Nothing)
                capHintView.Measure(New Size(900, 700))
                capHintView.Arrange(New Rect(0, 0, 900, 700))
                If capHintView.ThoroughPresetTooltipForTest <> "" OrElse
                   Not capHintView.PresetHintVisibleForTest OrElse
                   capHintView.PresetHintTextForTest <> Localization.T("shell_hint_capacity_how") OrElse
                   Double.IsNaN(capHintView.DesiredSize.Width) OrElse Double.IsNaN(capHintView.DesiredSize.Height) Then
                    scOk = False : scDetail &= "cap-view-mismatch; "
                End If

                Dim infoHintView As New WpfJobPageView(host, New JobSessionController(), "rail_job_info", Nothing)
                If infoHintView.PresetHintVisibleForTest Then
                    scOk = False : scDetail &= "info-view-hint-visible; "
                End If
            Finally
                WpfJobPageView.DriveReadsEnabled = savedDriveReads
                ShellSettings.LanguageOverride = prevLang
                Localization.ResetShellDict()
            End Try
            check("check:speed-capacity-copy",
                  scOk,
                  If(scOk, "5 locales clean + house style + speed/capacity/info live view hints ok", scDetail))

            ' 4e. Capacity progress card: secondsLeft parsing, fallback estimation, and live display (FILEDO-0865).
            Dim progOk = True
            Dim progDetail = ""
            Dim savedProgVals = ShellSettings.ValuesForTest
            prevLang = ShellSettings.LanguageOverride
            savedDriveReads = WpfJobPageView.DriveReadsEnabled
            Try
                WpfJobPageView.DriveReadsEnabled = False
                ShellSettings.LanguageOverride = "en"
                Localization.ResetShellDict()
                ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()

                Dim evPath = Path.Combine(tempDir, "progress_events.jsonl")
                Dim lines = New String() {
                    "{""schemaVersion"":1,""kind"":""progress"",""timestamp"":""2026-12-22T00:00:01Z"",""data"":{""doneItems"":0,""totalItems"":10,""doneBytes"":10485760,""totalBytes"":10737418240,""speedBps"":52428800,""secondsLeft"":204,""message"":""Test""}}",
                    "{""schemaVersion"":1,""kind"":""progress"",""timestamp"":""2026-12-22T00:00:02Z"",""data"":{""doneItems"":1,""totalItems"":10,""doneBytes"":1073741824,""totalBytes"":10737418240,""speedBps"":52428800,""message"":""Test""}}",
                    "{""schemaVersion"":1,""kind"":""progress"",""timestamp"":""2026-12-22T00:00:03Z"",""data"":{""doneItems"":10,""totalItems"":10,""doneBytes"":10737418240,""totalBytes"":10737418240,""speedBps"":52428800,""secondsLeft"":0,""message"":""Test""}}"
                }
                File.WriteAllText(evPath, String.Join(vbLf, lines) & vbLf, New UTF8Encoding(False))
                Dim received As New List(Of CliProgressInfo)()
                Using runner As New CliRunner()
                    AddHandler runner.ProgressReported, Sub(p) received.Add(p)
                    runner.PollEventsForTest(evPath)
                End Using
                If received.Count <> 3 Then
                    progOk = False : progDetail &= $"received={received.Count}; "
                Else
                    If Not received(0).SecondsLeft.HasValue OrElse received(0).SecondsLeft.Value <> 204.0 Then
                        progOk = False : progDetail &= $"ev0-left={received(0).SecondsLeft}; "
                    End If
                    If received(1).SecondsLeft.HasValue Then
                        progOk = False : progDetail &= $"ev1-left-present={received(1).SecondsLeft}; "
                    End If
                    If Not received(2).SecondsLeft.HasValue OrElse received(2).SecondsLeft.Value <> 0.0 Then
                        progOk = False : progDetail &= $"ev2-left={received(2).SecondsLeft}; "
                    End If
                End If

                ' EstimateRemaining preference: CLI secondsLeft >= 0 -> byte ratio -> percent fallback.
                Dim estCli = WpfUiHelpers.EstimateRemaining(New CliProgressInfo With {.DoneBytes = 10L * 1024L * 1024L, .TotalBytes = 10240L * 1024L * 1024L, .SecondsLeft = 204.0}, TimeSpan.FromSeconds(10))
                Dim estZero = WpfUiHelpers.EstimateRemaining(New CliProgressInfo With {.DoneItems = 10, .TotalItems = 10, .SecondsLeft = 0.0}, TimeSpan.FromSeconds(10))
                Dim estByte = WpfUiHelpers.EstimateRemaining(New CliProgressInfo With {.DoneBytes = 10L * 1024L * 1024L, .TotalBytes = 10240L * 1024L * 1024L}, TimeSpan.FromSeconds(10))
                Dim estPct = WpfUiHelpers.EstimateRemaining(New CliProgressInfo With {.DoneItems = 3, .TotalItems = 10}, TimeSpan.FromSeconds(9))
                Dim estNeg = WpfUiHelpers.EstimateRemaining(New CliProgressInfo With {.DoneItems = 3, .TotalItems = 10, .SecondsLeft = -5.0}, TimeSpan.FromSeconds(9))
                Dim estHuge = WpfUiHelpers.EstimateRemaining(New CliProgressInfo With {.DoneItems = 3, .TotalItems = 10, .SecondsLeft = 1.0E+30}, TimeSpan.FromSeconds(9))
                If Not estCli.HasValue OrElse CInt(estCli.Value.TotalSeconds) <> 204 OrElse
                   Not estZero.HasValue OrElse CInt(estZero.Value.TotalSeconds) <> 0 OrElse
                   Not estByte.HasValue OrElse Math.Abs(estByte.Value.TotalSeconds - 10230.0) > 1.0 OrElse
                   Not estPct.HasValue OrElse Math.Abs(estPct.Value.TotalSeconds - 21.0) > 0.1 OrElse
                   Not estNeg.HasValue OrElse Math.Abs(estNeg.Value.TotalSeconds - 21.0) > 0.1 OrElse
                   Not estHuge.HasValue OrElse Math.Abs(estHuge.Value.TotalSeconds - 21.0) > 0.1 Then
                    progOk = False : progDetail &= $"est(cli={estCli},zero={estZero},byte={estByte},pct={estPct},neg={estNeg},huge={estHuge}); "
                End If

                ' Live ApplyProgress rendering with Settings switches ON vs OFF and item-only verify pass.
                Dim progView As New WpfJobPageView(host, New JobSessionController(), "rail_job_capacity", Nothing)
                If received.Count = 3 Then
                    progView.ApplyProgressForTest(received(0), TimeSpan.FromSeconds(10), "E:\")
                    If progView.ProgressBarIndeterminateForTest OrElse
                       Not progView.ProgressPercentVisibleForTest OrElse
                       progView.ProgressPercentTextForTest <> "0%" OrElse
                       Not progView.ProgressThroughputVisibleForTest OrElse
                       Not progView.ProgressThroughputTextForTest.Contains("50.0 MB/s") OrElse
                       Not progView.ProgressThroughputTextForTest.Contains("10.0 / 10240.0 MB") OrElse
                       Not progView.ProgressThroughputTextForTest.Contains("(0 / 10)") OrElse
                       Not progView.ProgressTimeTextForTest.Contains("Elapsed: 00:10") OrElse
                       Not progView.ProgressTimeTextForTest.Contains("Remaining: 03:24") Then
                        progOk = False : progDetail &= $"card-on(ind={progView.ProgressBarIndeterminateForTest},pct={progView.ProgressPercentTextForTest},tp={progView.ProgressThroughputTextForTest},t={progView.ProgressTimeTextForTest}); "
                    End If

                    ShellSettings.SetProgressShowSpeed(False)
                    ShellSettings.SetProgressShowTotals(False)
                    ShellSettings.SetProgressShowRemaining(False)
                    progView.ApplyProgressForTest(received(0), TimeSpan.FromSeconds(10), "E:\")
                    If progView.ProgressThroughputVisibleForTest OrElse
                       progView.ProgressTimeTextForTest.Contains("Remaining") OrElse
                       progView.ProgressTimeTextForTest <> "Elapsed: 00:10" Then
                        progOk = False : progDetail &= $"card-off(tpVis={progView.ProgressThroughputVisibleForTest},t={progView.ProgressTimeTextForTest}); "
                    End If

                    ShellSettings.SetProgressShowSpeed(True)
                    ShellSettings.SetProgressShowTotals(True)
                    ShellSettings.SetProgressShowRemaining(True)
                    Dim verifyP As New CliProgressInfo With {.DoneItems = 4, .TotalItems = 10, .SecondsLeft = 15.0, .Message = "Verify"}
                    progView.ApplyProgressForTest(verifyP, TimeSpan.FromSeconds(12), "E:\")
                    If progView.ProgressBarIndeterminateForTest OrElse
                       progView.ProgressPercentTextForTest <> "40%" OrElse
                       Not progView.ProgressThroughputVisibleForTest OrElse
                       progView.ProgressThroughputTextForTest <> "4 / 10" OrElse
                       Not progView.ProgressTimeTextForTest.Contains("Remaining: 00:15") Then
                        progOk = False : progDetail &= $"card-verify(pct={progView.ProgressPercentTextForTest},tp={progView.ProgressThroughputTextForTest},t={progView.ProgressTimeTextForTest}); "
                    End If
                End If
            Finally
                ShellSettings.ValuesForTest = savedProgVals
                WpfJobPageView.DriveReadsEnabled = savedDriveReads
                ShellSettings.LanguageOverride = prevLang
                Localization.ResetShellDict()
            End Try
            check("check:capacity-progress-card",
                  progOk,
                  If(progOk, "secondsLeft parse + EstimateRemaining + ApplyProgress ON/OFF/verify ok", progDetail))

            ' 4f. Copy strategies, Erase SSD/size hints, clean checkbox labels, and UI-culture size formatting (FILEDO-0846).
            Dim ceOk = True
            Dim ceDetail = ""
            Dim ceKeys = {
                "purpose_job_copy", "op_synccopy", "shell_copy_no_overwrite_note",
                "shell_hint_fill_ssd", "shell_lbl_params_size", "shell_placeholder_size_default",
                "shell_placeholder_count_default", "shell_opt_verify", "fl_verify"
            }
            Dim ceOptKeys = {
                "shell_opt_verify", "shell_opt_autodel", "shell_opt_nohist",
                "shell_run_mode_turbo", "shell_run_mode_background", "shell_run_mode_verified"
            }
            Dim ceBadTokens = {"(fill verify)", "(del)", "(nohist)", "history.json", "--turbo", "--background", "--verified", "--"}
            prevLang = ShellSettings.LanguageOverride
            savedDriveReads = WpfJobPageView.DriveReadsEnabled
            Dim prevThreadCulture = System.Threading.Thread.CurrentThread.CurrentCulture
            Try
                WpfJobPageView.DriveReadsEnabled = False
                If CliRules.CopyStrategyLabelKeys.Length <> CliRules.CopyVerbs.Length Then
                    ceOk = False : ceDetail &= "copy-strat-len-mismatch; "
                End If
                For Each langCode In Localization.Languages
                    Dim d = Localization.GetDict(langCode)
                    For Each k In ceKeys.Concat(CliRules.CopyStrategyLabelKeys)
                        Dim val = ""
                        If Not d.TryGetValue(k, val) OrElse String.IsNullOrWhiteSpace(val) Then
                            ceOk = False : ceDetail &= $"{langCode}:missing-{k}; "
                            Continue For
                        End If
                        If val.Contains("...") OrElse val.Contains(enDash) OrElse val.Contains(emDash) Then
                            ceOk = False : ceDetail &= $"{langCode}:style-{k}; "
                        End If
                    Next
                    For i = 0 To CliRules.CopyVerbs.Length - 1
                        Dim lbl = ""
                        d.TryGetValue(CliRules.CopyStrategyLabelKeys(i), lbl)
                        If String.Equals(lbl.Trim(), CliRules.CopyVerbs(i), StringComparison.OrdinalIgnoreCase) OrElse
                           Not lbl.Contains(" - ") Then
                            ceOk = False : ceDetail &= $"{langCode}:strat-{CliRules.CopyVerbs(i)}='{lbl}'; "
                        End If
                    Next
                    If d("purpose_job_copy").StartsWith(d("rail_job_copy"), StringComparison.OrdinalIgnoreCase) Then
                        ceOk = False : ceDetail &= $"{langCode}:copy-header-repeat; "
                    End If
                    If Not d("shell_hint_fill_ssd").Contains("SSD") OrElse
                       d("shell_hint_fill_ssd").IndexOf("copy-on-write", StringComparison.OrdinalIgnoreCase) < 0 Then
                        ceOk = False : ceDetail &= $"{langCode}:fill-ssd-missing; "
                    End If
                    Dim szLbl = d("shell_lbl_params_size")
                    If Not szLbl.Contains("10240") OrElse szLbl.Contains("GB") OrElse szLbl.Contains("ГБ") OrElse szLbl.Contains("Go") Then
                        ceOk = False : ceDetail &= $"{langCode}:size-units='{szLbl}'; "
                    End If
                    For Each okKey In ceOptKeys
                        Dim cap = d(okKey)
                        For Each tok In ceBadTokens
                            If cap.Contains(tok) Then
                                ceOk = False : ceDetail &= $"{langCode}:{okKey}-has-{tok}; "
                            End If
                        Next
                    Next
                    If Not d("fl_verify").Contains("fill verify") Then
                        ceOk = False : ceDetail &= $"{langCode}:fl_verify-missing-token; "
                    End If
                Next

                ' Live Copy view: plain-language strategy items, exact CLI verbs, Step 3 no-overwrite note, clean tooltips.
                ShellSettings.LanguageOverride = "en"
                Localization.ResetShellDict()
                Dim copyView As New WpfJobPageView(host, New JobSessionController(), "rail_job_copy", Nothing)
                copyView.SetTargetForTest("D:\Src")
                copyView.SetSecondTargetForTest("D:\Dst")
                Dim stratItems = copyView.CopyStrategyItemsForTest()
                If stratItems.Count <> CliRules.CopyVerbs.Length OrElse
                   Not copyView.CopyNoOverwriteNoteVisibleForTest OrElse
                   copyView.CopyNoOverwriteNoteTextForTest <> Localization.T("shell_copy_no_overwrite_note") Then
                    ceOk = False : ceDetail &= $"copy-view(items={stratItems.Count},noOv={copyView.CopyNoOverwriteNoteVisibleForTest}); "
                End If
                For i = 0 To CliRules.CopyVerbs.Length - 1
                    If stratItems(i) <> Localization.T(CliRules.CopyStrategyLabelKeys(i)) Then
                        ceOk = False : ceDetail &= $"copy-item-{i}; "
                    End If
                    copyView.SetCopyStrategyForTest(CliRules.CopyVerbs(i))
                    If Not copyView.CurrentCommand().StartsWith("filedo.exe " & CliRules.CopyVerbs(i) & " ", StringComparison.Ordinal) Then
                        ceOk = False : ceDetail &= $"copy-cmd-{CliRules.CopyVerbs(i)}; "
                    End If
                Next

                ' Live Fill view: SSD limitation note, consistent MB label, 100 MB placeholder toggling, fill verify tooltip.
                Dim fillView As New WpfJobPageView(host, New JobSessionController(), "rail_job_fill", Nothing)
                fillView.SetTargetForTest("D:")
                Dim fillTips = fillView.OptionTooltipsForTest()
                If Not fillView.PresetHintVisibleForTest OrElse
                   fillView.PresetHintTextForTest <> Localization.T("shell_hint_fill_ssd") OrElse
                   fillView.CopyNoOverwriteNoteVisibleForTest OrElse
                   fillView.SizeLabelTextForTest <> Localization.T("shell_lbl_params_size") OrElse
                   Not fillView.SizePlaceholderVisibleForTest OrElse
                   fillView.SizePlaceholderTextForTest <> "100 MB" OrElse
                   Not fillView.CurrentCommand().Contains("D: fill 100 del") OrElse
                   Not If(fillTips("shell_opt_verify"), "").Contains("fill verify") Then
                    ceOk = False : ceDetail &= $"fill-view(hint={fillView.PresetHintVisibleForTest},phVis={fillView.SizePlaceholderVisibleForTest},ph='{fillView.SizePlaceholderTextForTest}',tip='{fillTips("shell_opt_verify")}'); "
                End If
                fillView.SetSizeForTest("250")
                If fillView.SizePlaceholderVisibleForTest OrElse Not fillView.CurrentCommand().Contains("D: fill 250 del") Then
                    ceOk = False : ceDetail &= "fill-placeholder-not-hidden; "
                End If
                fillView.SetSizeForTest("")
                If Not fillView.SizePlaceholderVisibleForTest Then
                    ceOk = False : ceDetail &= "fill-placeholder-not-restored; "
                End If

                ' Active UI-language number formatting independent of host OS thread culture.
                System.Threading.Thread.CurrentThread.CurrentCulture = CultureInfo.GetCultureInfo("ru-RU")
                ShellSettings.LanguageOverride = "en"
                Localization.ResetShellDict()
                Dim enWipe = Localization.Format(Localization.T("shell_blast_result_fmt"), 3L, 0.0, 1L)
                Dim enDrive = Localization.Format(Localization.T("shell_drive_row_fmt"), "C:", "Win", "NTFS", 125.9, 55.0)
                If Not enWipe.Contains("0.0 MB") OrElse Not enDrive.Contains("125.9 GB, free 55.0 GB") Then
                    ceOk = False : ceDetail &= $"en-fmt(wipe='{enWipe}',drive='{enDrive}'); "
                End If

                System.Threading.Thread.CurrentThread.CurrentCulture = CultureInfo.GetCultureInfo("en-US")
                ShellSettings.LanguageOverride = "ru"
                Localization.ResetShellDict()
                Dim ruWipe = Localization.Format(Localization.T("shell_blast_result_fmt"), 3L, 0.0, 1L)
                Dim ruDrive = Localization.Format(Localization.T("shell_drive_row_fmt"), "C:", "Win", "NTFS", 125.9, 55.0)
                If Not ruWipe.Contains("0,0 МБ") OrElse Not ruDrive.Contains("125,9 ГБ, свободно 55,0 ГБ") Then
                    ceOk = False : ceDetail &= $"ru-fmt(wipe='{ruWipe}',drive='{ruDrive}'); "
                End If
            Finally
                System.Threading.Thread.CurrentThread.CurrentCulture = prevThreadCulture
                WpfJobPageView.DriveReadsEnabled = savedDriveReads
                ShellSettings.LanguageOverride = prevLang
                Localization.ResetShellDict()
            End Try
            check("copy-erase:novice-copy-and-locale",
                  ceOk,
                  If(ceOk, "5 locales + Copy/Fill live views + UI-culture numeric formatting ok", ceDetail))

            ' 5. LayoutProbe on Settings and History across Light/Dark and EN/RU.
            ShellSettings.KeyPathOverride = Nothing
            ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
            HistoryPageSpec.DemoRowsForCapture = HistoryPageSpec.SyntheticDemoRows()

            Dim winSpec = catalog.Windows(0)
            For Each lang In New String() {"en", "ru"}
                For Each themeName In New String() {"light", "dark"}
                    ShellSettings.LanguageOverride = lang
                    Localization.ResetShellDict()
                    host.ThemeOverride = themeName
                    Dim sceneSettings As New ProbeScene With {
                        .Language = lang,
                        .Theme = themeName,
                        .Profile = KitProfile.Compact,
                        .ScalePercent = 100,
                        .SetId = "unpackaged",
                        .State = "default"
                    }
                    Dim fSettings = LayoutProbe.Check(winSpec, "rail_job_settings", sceneSettings, host)
                    SelfTest.DrainIdleForProbe()
                    check($"probe:settings:{lang}:{themeName}", fSettings.Count = 0,
                          If(fSettings.Count = 0, "0 faults", String.Join(" | ", fSettings.Select(Function(x) x.ToString()))))

                    Dim sceneHistory As New ProbeScene With {
                        .Language = lang,
                        .Theme = themeName,
                        .Profile = KitProfile.Compact,
                        .ScalePercent = 100,
                        .SetId = "unpackaged",
                        .State = "selected"
                    }
                    Dim fHistory = LayoutProbe.Check(winSpec, "rail_job_history", sceneHistory, host)
                    SelfTest.DrainIdleForProbe()
                    Dim renderedHistory = PageRenderer.RenderPage(winSpec, "rail_job_history", sceneHistory, host)
                    Dim oldRefreshCount = renderedHistory.Elements.Where(Function(el) String.Equals(el.AutomationId, "refresh-reports", StringComparison.Ordinal)).Count()
                    Dim kitRefreshCount = renderedHistory.Elements.Where(Function(el) String.Equals(el.AutomationId, "list-refresh", StringComparison.Ordinal)).Count()
                    check($"probe:history:{lang}:{themeName}",
                          fHistory.Count = 0 AndAlso renderedHistory.Image.PixelWidth > 0 AndAlso oldRefreshCount = 0 AndAlso kitRefreshCount = 1,
                          If(fHistory.Count = 0 AndAlso oldRefreshCount = 0 AndAlso kitRefreshCount = 1,
                             $"0 faults, {renderedHistory.Image.PixelWidth}x{renderedHistory.Image.PixelHeight}, list-refresh=1",
                             $"oldRefresh={oldRefreshCount}, kitRefresh={kitRefreshCount}, faults={String.Join(" | ", fHistory.Select(Function(x) x.ToString()))}"))
                    renderedHistory = Nothing
                    SelfTest.DrainIdleForProbe(collect:=True)
                Next
            Next
        Catch ex As Exception
            failures.Add("exception: " & ex.ToString())
            Console.WriteLine("FAIL  verify-phase1 threw: " & ex.ToString())
        Finally
            ShellSettings.ValuesForTest = savedValues
            ShellSettings.LanguageOverride = savedLang
            Localization.ResetShellDict()
            HistoryPageSpec.DemoRowsForCapture = savedDemo
            ShellSettings.KeyPathOverride = savedKeyOverride
            ExplorerContextMenu.RegRootForTest = savedCtxRoot
            ExplorerContextMenu.MachineRegRootForTest = savedMachineCtxRoot
            StartupRegistration.RunPathOverride = savedStartupPath
            Try
                Registry.CurrentUser.DeleteSubKeyTree(scratchRegKey, False)
            Catch
            End Try
            Try
                Registry.CurrentUser.DeleteSubKeyTree(scratchCtxRoot, False)
            Catch
            End Try
            Try
                Registry.CurrentUser.DeleteSubKeyTree(scratchMachineCtxRoot, False)
            Catch
            End Try
            Try
                Registry.CurrentUser.DeleteSubKeyTree(scratchStartupKey, False)
            Catch
            End Try
            Try
                If Directory.Exists(tempDir) Then Directory.Delete(tempDir, True)
            Catch
            End Try
            If ownsHost Then host?.Dispose()
        End Try

        If failures.Count = 0 Then
            Console.WriteLine($"verify-phase1: PASS ({passCount} checks)")
            Return 0
        End If
        Console.WriteLine($"verify-phase1: FAIL ({failures.Count} failures, {passCount} passed)")
        Return 1
    End Function

    Public Function RunCapture(outDir As String) As Integer
        System.Threading.SynchronizationContext.SetSynchronizationContext(New DispatcherSynchronizationContext(Dispatcher.CurrentDispatcher))
        If String.IsNullOrWhiteSpace(outDir) Then
            Console.WriteLine("capture-phase1: FAIL (output directory required)")
            Return 1
        End If
        Directory.CreateDirectory(outDir)

        Dim savedValues = ShellSettings.ValuesForTest
        Dim savedLang = ShellSettings.LanguageOverride
        Dim savedDemo = HistoryPageSpec.DemoRowsForCapture
        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Try
            ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
            HistoryPageSpec.DemoRowsForCapture = HistoryPageSpec.SyntheticDemoRows()
            Dim catalog = FileDoKitHost.EnsureKitSession(host, ownsHost)
            Dim winSpec = catalog.Windows(0)

            Dim win = KitApp.OpenWindow(winSpec, IntPtr.Zero, "rail_job_settings")
            win.Width = 1200
            win.Height = 720
            win.WindowState = WindowState.Normal

            For Each lang In New String() {"en", "ru"}
                ShellSettings.LanguageOverride = lang
                Localization.ResetShellDict()
                host.NotifyLanguageChanged()
                DrainDispatcher(win, DispatcherPriority.ContextIdle)

                For Each themeName In New String() {"light", "dark"}
                    host.ThemeOverride = themeName
                    host.NotifyThemeChanged()
                    DrainDispatcher(win, DispatcherPriority.ContextIdle)

                    win.Navigate("rail_job_settings")
                    DrainDispatcher(win, DispatcherPriority.ContextIdle)
                    System.Threading.Thread.Sleep(60)
                    DrainDispatcher(win, DispatcherPriority.ContextIdle)
                    Dim sPath = Path.Combine(outDir, $"settings-{themeName}-{lang}.png")
                    SaveWindowContentPng(win, sPath)
                    Console.WriteLine("CAPTURED " & sPath)

                    win.Navigate("rail_job_history")
                    DrainDispatcher(win, DispatcherPriority.ContextIdle)
                    System.Threading.Thread.Sleep(80)
                    DrainDispatcher(win, DispatcherPriority.ContextIdle)
                    SelectFirstListRow(win)
                    DrainDispatcher(win, DispatcherPriority.ContextIdle)
                    System.Threading.Thread.Sleep(60)
                    DrainDispatcher(win, DispatcherPriority.ContextIdle)
                    Dim hPath = Path.Combine(outDir, $"history-{themeName}-{lang}.png")
                    SaveWindowContentPng(win, hPath)
                    Console.WriteLine("CAPTURED " & hPath)
                Next
            Next
            Console.WriteLine("capture-phase1: PASS (8 screenshots)")
            Return 0
        Catch ex As Exception
            Console.WriteLine("capture-phase1: FAIL - " & ex.ToString())
            Return 1
        Finally
            KitApp.CloseAll()
            ShellSettings.ValuesForTest = savedValues
            ShellSettings.LanguageOverride = savedLang
            Localization.ResetShellDict()
            HistoryPageSpec.DemoRowsForCapture = savedDemo
            If ownsHost Then host?.Dispose()
        End Try
    End Function

    Private Sub DrainDispatcher(win As KitWindow, priority As DispatcherPriority)
        Dim frame As New DispatcherFrame()
        win.Dispatcher.BeginInvoke(priority, New DispatcherOperationCallback(Function(arg)
                                                                                frame.Continue = False
                                                                                Return Nothing
                                                                            End Function), Nothing)
        Dispatcher.PushFrame(frame)
        win.UpdateLayout()
        DwmFlush()
    End Sub

    Private Sub SelectFirstListRow(root As DependencyObject)
        Dim kl = FindVisualChild(Of Sza.UiKit.Controls.KitList)(root)
        If kl IsNot Nothing AndAlso HistoryPageSpec.DemoRowsForCapture IsNot Nothing AndAlso HistoryPageSpec.DemoRowsForCapture.Count > 0 Then
            kl.Selection.[Select](New String() {HistoryPageSpec.DemoRowsForCapture(0).FullPath})
        End If
    End Sub

    Private Function FindVisualChild(Of T As DependencyObject)(parent As DependencyObject) As T
        If parent Is Nothing Then Return Nothing
        Dim count = VisualTreeHelper.GetChildrenCount(parent)
        For i = 0 To count - 1
            Dim child = VisualTreeHelper.GetChild(parent, i)
            Dim typed = TryCast(child, T)
            If typed IsNot Nothing Then Return typed
            Dim nested = FindVisualChild(Of T)(child)
            If nested IsNot Nothing Then Return nested
        Next
        Return Nothing
    End Function

    Private Sub SaveWindowContentPng(win As KitWindow, path As String)
        Dim target = TryCast(win.Content, FrameworkElement)
        If target Is Nothing Then Throw New InvalidOperationException("Window content is empty.")
        Dim w = Math.Max(1, CInt(Math.Round(target.ActualWidth)))
        Dim h = Math.Max(1, CInt(Math.Round(target.ActualHeight)))
        Dim rtb As New RenderTargetBitmap(w, h, 96.0, 96.0, PixelFormats.Pbgra32)
        rtb.Render(target)
        rtb.Freeze()
        Dim enc As New PngBitmapEncoder()
        enc.Frames.Add(BitmapFrame.Create(rtb))
        Using fs As New FileStream(path, FileMode.Create, FileAccess.Write, FileShare.None)
            enc.Save(fs)
        End Using
    End Sub

    Private NotInheritable Class TimingSample
        Public Kind As String
        Public Destination As String
        Public Window As Integer
        Public Round As Integer
        Public FromKey As String
        Public HandlerMs As Double
        Public FrameMs As Double
    End Class

    Public Function RunBenchPages(outDir As String) As Integer
        System.Threading.SynchronizationContext.SetSynchronizationContext(New DispatcherSynchronizationContext(Dispatcher.CurrentDispatcher))
        If String.IsNullOrWhiteSpace(outDir) Then
            Console.WriteLine("bench-pages: FAIL (output directory required)")
            Return 1
        End If
        Directory.CreateDirectory(outDir)

        Dim savedValues = ShellSettings.ValuesForTest
        Dim savedReports = ShellLog.ReportsDirForTest
        Dim savedLang = ShellSettings.LanguageOverride
        Dim tempReports = Path.Combine(Path.GetTempPath(), "filedo_wpf_bench_" & Guid.NewGuid().ToString("N"))
        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Dim samples As New List(Of TimingSample)()

        Try
            Directory.CreateDirectory(tempReports)
            For Each demo In HistoryPageSpec.SyntheticDemoRows()
                File.WriteAllText(Path.Combine(tempReports, demo.FileName), demo.DemoContent, New UTF8Encoding(False))
            Next
            ShellLog.ReportsDirForTest = tempReports
            ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
            ShellSettings.LanguageOverride = "en"
            Localization.ResetShellDict()

            Dim catalog = FileDoKitHost.EnsureKitSession(host, ownsHost)
            Dim winSpec = catalog.Windows(0)

            ' First visits: 20 fresh windows starting on About-stub and rotating first visit between Settings & History.
            Dim destinations = New String() {"rail_job_settings", "rail_job_history"}
            For w = 1 To Rounds
                Dim order = If(w Mod 2 = 1,
                               New String() {"rail_job_settings", "rail_job_history"},
                               New String() {"rail_job_history", "rail_job_settings"})
                Dim win = OpenWindowTimed(winSpec, "rail_job_about", w, samples)
                Try
                    Dim from = "rail_job_about"
                    For Each dest In order
                        samples.Add(VisitTimed(win, dest, from, "first", w, 1))
                        from = dest
                    Next
                Finally
                    CloseWindowAndDrain(win)
                End Try
            Next

            ' Warm rounds in one window: prime both pages, then 20 rounds alternating Settings <-> History.
            Dim warmWin = OpenWindowTimed(winSpec, "rail_job_about", Rounds + 1, Nothing)
            Try
                Dim from = "rail_job_about"
                For Each dest In destinations
                    VisitTimed(warmWin, dest, from, "prime", 0, 0)
                    from = dest
                Next
                For r = 1 To Rounds
                    For Each dest In destinations
                        samples.Add(VisitTimed(warmWin, dest, from, "warm", Rounds + 1, r))
                        from = dest
                    Next
                Next
            Finally
                CloseWindowAndDrain(warmWin)
            End Try

            Dim csvPath = Path.Combine(outDir, "wpf-page-timings.csv")
            WriteSamplesCsv(csvPath, samples)
            Dim txtPath = Path.Combine(outDir, "wpf-page-timings.txt")
            WriteSummaryTxt(txtPath, samples)
            Console.WriteLine("bench-pages: PASS -> " & txtPath)
            Return 0
        Catch ex As Exception
            Console.WriteLine("bench-pages: FAIL - " & ex.ToString())
            Return 1
        Finally
            KitApp.CloseAll()
            ShellSettings.ValuesForTest = savedValues
            ShellLog.ReportsDirForTest = savedReports
            ShellSettings.LanguageOverride = savedLang
            Localization.ResetShellDict()
            Try
                If Directory.Exists(tempReports) Then Directory.Delete(tempReports, True)
            Catch
            End Try
            If ownsHost Then host?.Dispose()
        End Try
    End Function

    Private Function OpenWindowTimed(spec As WindowSpec, startPage As String, windowIdx As Integer, samples As List(Of TimingSample)) As KitWindow
        ShellSettings.SetLastPage(startPage)
        Dim sw = Stopwatch.StartNew()
        Dim win = KitApp.OpenWindow(spec, IntPtr.Zero, startPage)
        Dim handlerMs = sw.Elapsed.TotalMilliseconds
        SettleWpfFrame(win)
        Dim frameMs = sw.Elapsed.TotalMilliseconds
        If samples IsNot Nothing Then
            samples.Add(New TimingSample With {
                .Kind = "first", .Destination = "window-open", .Window = windowIdx, .Round = 1,
                .FromKey = "", .HandlerMs = handlerMs, .FrameMs = frameMs
            })
        End If
        Return win
    End Function

    Private Function VisitTimed(win As KitWindow, dest As String, from As String, kind As String, windowIdx As Integer, round As Integer) As TimingSample
        Dim sw = Stopwatch.StartNew()
        win.Navigate(dest)
        Dim handlerMs = sw.Elapsed.TotalMilliseconds
        SettleWpfFrame(win)
        Dim frameMs = sw.Elapsed.TotalMilliseconds
        Return New TimingSample With {
            .Kind = kind, .Destination = dest, .Window = windowIdx, .Round = round,
            .FromKey = from, .HandlerMs = handlerMs, .FrameMs = frameMs
        }
    End Function

    Private Sub SettleWpfFrame(win As KitWindow)
        Dim frame As New DispatcherFrame()
        win.Dispatcher.BeginInvoke(DispatcherPriority.ContextIdle, New DispatcherOperationCallback(Function(arg)
                                                                                                      frame.Continue = False
                                                                                                      Return Nothing
                                                                                                  End Function), Nothing)
        Dispatcher.PushFrame(frame)
        win.UpdateLayout()
        DwmFlush()
    End Sub

    Private Sub CloseWindowAndDrain(win As KitWindow)
        If win Is Nothing Then Return
        Try
            win.Close()
        Catch
        End Try
        Dim frame As New DispatcherFrame()
        Dispatcher.CurrentDispatcher.BeginInvoke(DispatcherPriority.Background, New DispatcherOperationCallback(Function(arg)
                                                                                                                  frame.Continue = False
                                                                                                                  Return Nothing
                                                                                                              End Function), Nothing)
        Dispatcher.PushFrame(frame)
    End Sub

    Private Sub WriteSamplesCsv(path As String, samples As List(Of TimingSample))
        Dim sb As New StringBuilder()
        sb.AppendLine("kind,destination,window,round,from,handler_ms,frame_ms")
        For Each s In samples
            sb.AppendLine(String.Join(",", s.Kind, s.Destination,
                                      s.Window.ToString(CultureInfo.InvariantCulture),
                                      s.Round.ToString(CultureInfo.InvariantCulture),
                                      s.FromKey,
                                      s.HandlerMs.ToString("0.0", CultureInfo.InvariantCulture),
                                      s.FrameMs.ToString("0.0", CultureInfo.InvariantCulture)))
        Next
        File.WriteAllText(path, sb.ToString(), New UTF8Encoding(False))
    End Sub

    Private Sub WriteSummaryTxt(path As String, samples As List(Of TimingSample))
        Dim sb As New StringBuilder()
        sb.AppendLine("wpf shell page timings (FILEDO-0275) - navigation to presented frame, milliseconds")
        sb.AppendLine($"runtime: {RuntimeInformation.FrameworkDescription}, process {If(Environment.Is64BitProcess, "64-bit", "32-bit")}")
        sb.AppendLine($"os: {RuntimeInformation.OSDescription} ({RuntimeInformation.OSArchitecture})")
        sb.AppendLine($"budgets: warm p95 < {WarmBudgetMs:0.0} ms, first visit p95 < {FirstBudgetMs:0.0} ms")
        sb.AppendLine("kind,destination,count,p95,median,max,handler-p95")
        For Each bucket In samples.GroupBy(Function(s) s.Kind & "|" & s.Destination).OrderBy(Function(g) g.Key, StringComparer.Ordinal)
            Dim list = bucket.ToList()
            Dim frames = list.Select(Function(s) s.FrameMs).ToList()
            Dim handlers = list.Select(Function(s) s.HandlerMs).ToList()
            sb.AppendLine(String.Join(",",
                                      list(0).Kind,
                                      list(0).Destination,
                                      list.Count.ToString(CultureInfo.InvariantCulture),
                                      NearestRank(frames, 0.95).ToString("0.0", CultureInfo.InvariantCulture),
                                      NearestRank(frames, 0.5).ToString("0.0", CultureInfo.InvariantCulture),
                                      frames.Max().ToString("0.0", CultureInfo.InvariantCulture),
                                      NearestRank(handlers, 0.95).ToString("0.0", CultureInfo.InvariantCulture)))
        Next
        File.WriteAllText(path, sb.ToString(), New UTF8Encoding(False))
    End Sub

    Private Function NearestRank(values As List(Of Double), fraction As Double) As Double
        If values Is Nothing OrElse values.Count = 0 Then Return 0.0
        Dim sorted = values.OrderBy(Function(v) v).ToList()
        Dim rank = CInt(Math.Ceiling(fraction * sorted.Count))
        Return sorted(Math.Max(1, Math.Min(sorted.Count, rank)) - 1)
    End Function

End Module
