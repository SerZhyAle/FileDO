Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Reflection
Imports System.Text
Imports System.Text.RegularExpressions
Imports System.Threading
Imports System.Windows
Imports System.Windows.Controls
Imports System.Windows.Threading
Imports Sza.UiKit.Shell
Imports Sza.UiKit.Theme

' Full headless in-process self-test (`filedo_win.exe --selftest` / `selftest run`).
' Runs Phase 1-4 verification harnesses, context-help checks, embedded CLI fixture parity tests,
' localization parity, theme/contrast checks, wipe safety parity, and writes filedo_win_selftest.log.
Public Module SelfTest

    Private ReadOnly Log As New StringBuilder()
    Private PassCount As Integer = 0
    Private Failures As Integer = 0

    ' only: "colour-lab" runs that group alone (FILEDO-0587, its direct 5 s run).
    Public Function Run(Optional only As String = Nothing) As Integer
        ' What Main left on this thread, read before anything here sets one: a kit list built under any other context
        ' applies its rows off the window thread and shows "Could not load the list".
        Dim mainContext = SynchronizationContext.Current
        If SynchronizationContext.Current Is Nothing Then
            SynchronizationContext.SetSynchronizationContext(New DispatcherSynchronizationContext(Dispatcher.CurrentDispatcher))
        End If
        Log.Clear()
        PassCount = 0
        Failures = 0

        Dim check = Sub(name As String, ok As Boolean, detail As String)
                        If ok Then
                            PassCount += 1
                            Line("PASS  " & name & If(String.IsNullOrEmpty(detail), "", " - " & detail))
                        Else
                            Failures += 1
                            Line("FAIL  " & name & If(String.IsNullOrEmpty(detail), "", " - " & detail))
                        End If
                    End Sub

        Dim savedValues = ShellSettings.ValuesForTest
        Dim savedLang = ShellSettings.LanguageOverride
        Dim savedDriveReads = WpfJobPageView.DriveReadsEnabled
        Dim savedDiskProbe = DiskProbe.Enabled
        Dim savedDriveHealth = DriveHealthProbe.Enabled
        Dim savedPkg = PackagingInfo.OverrideForTest
        Dim sharedHost As FileDoKitHost = Nothing
        Dim sharedOwnsHost = False

        check("window-thread:context", TypeOf mainContext Is DispatcherSynchronizationContext,
              If(mainContext Is Nothing, "none", mainContext.GetType().Name))

        Try
            ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
            ShellSettings.LanguageOverride = Nothing
            Localization.ResetShellDict()
            WpfJobPageView.DriveReadsEnabled = False
            DiskProbe.Enabled = False
            DriveHealthProbe.Enabled = False
            PackagingInfo.OverrideForTest = False
            FileDoKitHost.EnsureKitSession(sharedHost, sharedOwnsHost)

            If only = "colour-lab" Then
                ShellSettings.LanguageOverride = "en"
                Localization.ResetShellDict()
                Guard(check, "colour-lab", Sub() SelfTestColourLab.Run(check))
                Exit Try
            End If

            RunHarness(check, "phase1", AddressOf Phase1Harness.RunVerify)
            DrainIdleForProbe(collect:=True)
            RunHarness(check, "phase2", AddressOf Phase2Harness.RunVerify)
            DrainIdleForProbe(collect:=True)
            RunHarness(check, "phase3", AddressOf Phase3Harness.RunVerify)
            DrainIdleForProbe(collect:=True)
            RunHarness(check, "phase4", AddressOf Phase4Harness.RunVerify)
            DrainIdleForProbe(collect:=True)

            ShellSettings.LanguageOverride = "en"
            Localization.ResetShellDict()

            Guard(check, "help", Sub() SelfTestHelp.RunChecks(check))
            Guard(check, "event-sample", Sub() CheckEventStreamSample(check))
            Guard(check, "vectors", Sub() CheckRedactionVectors(check))
            Guard(check, "vd-words", Sub() CheckVdWordsMatchCli(check))
            Guard(check, "vd-golden", Sub() CheckGoldenSnapshot(check))
            Guard(check, "arg-quoting", Sub() CheckArgQuoting(check))
            Guard(check, "backup-set", Sub() SelfTestBackupSet.RunChecks(check))
            Guard(check, "structured-preview", Sub() SelfTestStructuredPreview.RunChecks(check))
            Guard(check, "locale-keys", Sub() CheckLocaleKeySets(check))
            Guard(check, "settings-progress", Sub() CheckProgressPrefs(check))
            Guard(check, "settings-groups", Sub() CheckSettingsGroups(check, sharedHost))
            Guard(check, "settings-defender", Sub() CheckDefenderSettings(check, sharedHost))
            Guard(check, "palette", Sub() CheckPaletteCompleteness(check))
            Guard(check, "control-ink", Sub() CheckControlInk(check))
            Guard(check, "colour-lab", Sub() SelfTestColourLab.Run(check))
            DrainIdleForProbe(collect:=True)
            Guard(check, "wipe-safety", Sub() CheckWipeSafetyParity(check))
            Guard(check, "about-stamp", Sub() CheckAboutStamp(check))
            Guard(check, "about-page", Sub() CheckAboutPage(check, sharedHost))
            Guard(check, "rail-resize", Sub() CheckRailResize(check))
            DrainIdleForProbe(collect:=True)
            Guard(check, "details-resize", Sub() CheckDetailsResize(check))
            Guard(check, "header-pair-language", Sub() CheckHeaderPairLanguage(check))
            DrainIdleForProbe(collect:=True)
            Guard(check, "jobhost", Sub() SelfTestJobHost.RunChecks(check))
            Guard(check, "packaged-mode", Sub() CheckPackagedMode(check))
            Guard(check, "app-data-dir", Sub() CheckAppDataDirIsolation(check))
            Guard(check, "session-log", Sub() SelfTestSessionLog.RunChecks(check))
        Finally
            KitApp.CloseAll()
            If sharedOwnsHost Then sharedHost?.Dispose()
            ShellSettings.ValuesForTest = savedValues
            ShellSettings.LanguageOverride = savedLang
            Localization.ResetShellDict()
            WpfJobPageView.DriveReadsEnabled = savedDriveReads
            DiskProbe.Enabled = savedDiskProbe
            DriveHealthProbe.Enabled = savedDriveHealth
            PackagingInfo.OverrideForTest = savedPkg
        End Try

        Dim summary = String.Format(CultureInfo.InvariantCulture, "selftest: {0} passed, {1} failed", PassCount, Failures)
        Line(summary)
        Dim logPath = WriteLog()
        Console.WriteLine(summary & " (" & logPath & ")")
        Return If(Failures = 0, 0, 1)
    End Function

    ' Drains lower-priority dispatcher work (such as KitWindow SearchIndex ApplicationIdle items
    ' queued by LayoutProbe / PageRenderer / ColourLab) so closed probe windows and visual trees
    ' become collectible instead of accumulating across --selftest (FILEDO-0885).
    Friend Sub DrainIdleForProbe(Optional collect As Boolean = False)
        Dim disp = Dispatcher.CurrentDispatcher
        If disp IsNot Nothing AndAlso Not disp.HasShutdownStarted AndAlso Not disp.HasShutdownFinished Then
            Dim frame As New DispatcherFrame()
            disp.BeginInvoke(DispatcherPriority.SystemIdle, New Action(Sub() frame.Continue = False))
            Dispatcher.PushFrame(frame)
        End If
        If collect Then
            System.Runtime.GCSettings.LargeObjectHeapCompactionMode = System.Runtime.GCLargeObjectHeapCompactionMode.CompactOnce
            GC.Collect(2, GCCollectionMode.Forced, True, True)
            GC.WaitForPendingFinalizers()
            GC.Collect(2, GCCollectionMode.Forced, True, True)
        End If
    End Sub

    Private Sub RunHarness(check As Action(Of String, Boolean, String), name As String, fn As Func(Of Integer))
        Try
            Dim code = fn.Invoke()
            check("harness:" & name, code = 0, "exit=" & code.ToString(CultureInfo.InvariantCulture))
        Catch ex As Exception
            ShellLog.Write("selftest-" & name, ex)
            check("harness:" & name, False, "threw " & ex.GetType().Name)
        End Try
    End Sub

    Private Sub Guard(check As Action(Of String, Boolean, String), name As String, work As Action)
        Try
            work.Invoke()
        Catch ex As Exception
            ShellLog.Write("selftest-" & name, ex)
            check(name, False, "threw " & ex.GetType().Name)
        End Try
    End Sub

    Private Sub Line(text As String)
        Log.AppendLine(text)
    End Sub

    Private Function WriteLog() As String
        Dim dir = AppContext.BaseDirectory
        If String.IsNullOrEmpty(dir) Then
            dir = ShellLog.ResolveAppDataDir()
        End If
        Dim pathOut = Path.Combine(dir, "filedo_win_selftest.log")
        Try
            File.WriteAllText(pathOut, Log.ToString(), New UTF8Encoding(False))
            Return pathOut
        Catch
            Dim fallbackDir = ShellLog.ResolveAppDataDir()
            Try
                Directory.CreateDirectory(fallbackDir)
                Dim fallback = Path.Combine(fallbackDir, "filedo_win_selftest.log")
                File.WriteAllText(fallback, Log.ToString(), New UTF8Encoding(False))
                Return fallback
            Catch
                Return pathOut
            End Try
        End Try
    End Function

    ' FILEDO-0512: packaged-mode detection (one probe for FileDO and Commander) and the Store build's
    ' one-time Commander notice: shown only packaged, with Commander present, and not shown before.
    Private Sub CheckPackagedMode(check As Action(Of String, Boolean, String))
        Dim saved = PackagingInfo.OverrideForTest
        Try
            PackagingInfo.OverrideForTest = Nothing
            Dim real = PackagingInfo.Probe()
            Dim seen = PackagingInfo.IsPackaged()
            PackagingInfo.OverrideForTest = True
            Dim seam = PackagingInfo.IsPackaged()
            Dim rule = CommanderLink.ShouldAnnounce(True, True, False) AndAlso
                       Not CommanderLink.ShouldAnnounce(False, True, False) AndAlso
                       Not CommanderLink.ShouldAnnounce(True, False, False) AndAlso
                       Not CommanderLink.ShouldAnnounce(True, True, True)
            Dim spec = WpfShellDialogs.CommanderNotice(Localization.GetDict("en"))
            Dim openDefault = spec.Answers.Length = 2 AndAlso spec.Answers(0).IsDefault AndAlso
                              spec.Answers(1).Role = Sza.UiKit.Model.AnswerRole.Cancel
            Dim missing = Localization.Languages.Where(Function(lang)
                                                           Dim d = Localization.GetDict(lang)
                                                           Return {"shell_commander_notice_title", "shell_commander_notice", "shell_btn_commander_open"}.
                                                               Any(Function(k) Not d.ContainsKey(k) OrElse String.IsNullOrWhiteSpace(d(k)))
                                                       End Function).ToList()
            check("packaged-mode:detection-and-commander-notice",
                  seen = real AndAlso seam AndAlso rule AndAlso openDefault AndAlso missing.Count = 0,
                  $"probe={real} seen={seen} seam={seam} rule={rule} openDefault={openDefault} missing={String.Join(",", missing)}")
        Finally
            PackagingInfo.OverrideForTest = saved
        End Try
    End Sub

    Private Sub CheckAppDataDirIsolation(check As Action(Of String, Boolean, String))
        Dim savedEnv = Environment.GetEnvironmentVariable(ShellLog.AppDataDirEnvVar)
        Dim savedReports = ShellLog.ReportsDirForTest
        Dim savedPreset = PrunePresetStore.PathOverride
        Dim scratch = Path.Combine(Path.GetTempPath(), "FileDO-selftest-appdata-" & Guid.NewGuid().ToString("N").Substring(0, 8))
        Try
            ShellLog.ReportsDirForTest = Nothing
            PrunePresetStore.PathOverride = Nothing

            Dim rawTarget = "  " & Path.Combine(scratch, "sub", "..", "isolated") & "  "
            Dim wantRoot = Path.GetFullPath(rawTarget.Trim())
            Environment.SetEnvironmentVariable(ShellLog.AppDataDirEnvVar, rawTarget)

            Dim presetOnRead = PrunePresetStore.FilePath
            Dim noDirAfterPreset = Not Directory.Exists(wantRoot)
            Dim resolved = ShellLog.ResolveAppDataDir()
            Dim noDirAfterResolve = Not Directory.Exists(wantRoot)
            Dim appData = ShellLog.GetAppDataDir()
            Dim reports = ShellLog.GetReportsDir()
            Dim redirectedOk = (presetOnRead = Path.Combine(wantRoot, "prune-presets.json")) AndAlso
                               noDirAfterPreset AndAlso
                               (resolved = wantRoot) AndAlso
                               noDirAfterResolve AndAlso
                               (appData = wantRoot) AndAlso
                               (reports = Path.Combine(wantRoot, "reports"))

            Dim customReports = Path.Combine(scratch, "reports-override")
            Dim customPreset = Path.Combine(scratch, "preset-override.json")
            ShellLog.ReportsDirForTest = customReports
            PrunePresetStore.PathOverride = customPreset
            Dim overridesOk = (ShellLog.GetReportsDir() = customReports) AndAlso
                              (PrunePresetStore.FilePath = customPreset)

            ShellLog.ReportsDirForTest = Nothing
            PrunePresetStore.PathOverride = Nothing
            Dim defaultRoot = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "FileDO")
            Dim defaultPreset = Path.Combine(defaultRoot, "prune-presets.json")

            Environment.SetEnvironmentVariable(ShellLog.AppDataDirEnvVar, "   ")
            Dim blankOk = (ShellLog.ResolveAppDataDir() = defaultRoot) AndAlso
                          (PrunePresetStore.FilePath = defaultPreset)

            Environment.SetEnvironmentVariable(ShellLog.AppDataDirEnvVar, Nothing)
            Dim unsetOk = (ShellLog.ResolveAppDataDir() = defaultRoot) AndAlso
                          (PrunePresetStore.FilePath = defaultPreset)

            check("app-data-dir:isolation",
                  redirectedOk AndAlso overridesOk AndAlso blankOk AndAlso unsetOk,
                  $"redirected={redirectedOk} overrides={overridesOk} blank={blankOk} unset={unsetOk}")
        Finally
            Environment.SetEnvironmentVariable(ShellLog.AppDataDirEnvVar, savedEnv)
            ShellLog.ReportsDirForTest = savedReports
            PrunePresetStore.PathOverride = savedPreset
            Try
                If Directory.Exists(scratch) Then Directory.Delete(scratch, True)
            Catch
            End Try
        End Try
    End Sub

    Private Sub CheckEventStreamSample(check As Action(Of String, Boolean, String))
        Dim tempPath = Path.Combine(Path.GetTempPath(), "filedo_wpf_sample_" & Guid.NewGuid().ToString("N") & ".jsonl")
        Try
            Using src = Assembly.GetExecutingAssembly().GetManifestResourceStream("FileDOWpf.events.sample-v1.jsonl")
                If src Is Nothing Then
                    check("sample:resource", False, "missing FileDOWpf.events.sample-v1.jsonl")
                    Return
                End If
                Using dst As New FileStream(tempPath, FileMode.Create, FileAccess.Write, FileShare.None)
                    src.CopyTo(dst)
                End Using
            End Using

            Dim steps As New List(Of String)()
            Dim progressItems As Long = 0
            Dim findingMessage As String = ""
            Dim noteMessage As String = ""
            Dim verdict As String = ""
            Using runner As New CliRunner()
                AddHandler runner.StepChanged, Sub(n, d) steps.Add(n)
                AddHandler runner.ProgressReported, Sub(p) progressItems = p.DoneItems
                AddHandler runner.FindingReported, Sub(t, m, d) findingMessage = m
                AddHandler runner.NoteReported, Sub(m) noteMessage = m
                AddHandler runner.ResultReceived, Sub(r) verdict = r.Verdict
                runner.PollEventsForTest(tempPath)
            End Using
            check("sample:events-decoded",
                  steps.Count > 0 AndAlso steps(0) = "write" AndAlso progressItems = 1 AndAlso
                  findingMessage = "An example finding" AndAlso noteMessage = "An example note" AndAlso verdict = "Done",
                  $"step={If(steps.FirstOrDefault(), "")}, items={progressItems}, verdict={verdict}")
        Finally
            Try
                If File.Exists(tempPath) Then File.Delete(tempPath)
            Catch
            End Try
        End Try
    End Sub

    Private Sub CheckRedactionVectors(check As Action(Of String, Boolean, String))
        Dim vectors As String = Nothing
        Using src = Assembly.GetExecutingAssembly().GetManifestResourceStream("FileDOWpf.redaction.vectors.tsv")
            If src IsNot Nothing Then
                Using r As New StreamReader(src, Encoding.UTF8)
                    vectors = r.ReadToEnd()
                End Using
            End If
        End Using
        If vectors Is Nothing Then
            check("report:vectors", False, "missing FileDOWpf.redaction.vectors.tsv")
            Return
        End If
        Dim n = 0
        For Each raw In vectors.Replace(vbCr, "").Split(ControlChars.Lf)
            If raw.Trim() = "" OrElse raw.StartsWith("#", StringComparison.Ordinal) Then Continue For
            n += 1
            Dim sep = raw.IndexOf(vbTab & "=>" & vbTab, StringComparison.Ordinal)
            If sep < 0 Then
                check("report:vector:" & n.ToString(CultureInfo.InvariantCulture), False, "no =>")
                Continue For
            End If
            Dim input = raw.Substring(0, sep).Split(ControlChars.Tab)
            Dim want = String.Join(vbTab, raw.Substring(sep + 4).Split(ControlChars.Tab))
            Dim got = String.Join(vbTab, CliRunner.RedactCommandArgs(input))
            check("report:vector:" & n.ToString(CultureInfo.InvariantCulture), got = want, got.Replace(vbTab, " "))
        Next
        check("report:vectors", n > 0, n.ToString(CultureInfo.InvariantCulture) & " vectors")
    End Sub

    Private Sub CheckVdWordsMatchCli(check As Action(Of String, Boolean, String))
        Dim src As String = Nothing
        Using s = Assembly.GetExecutingAssembly().GetManifestResourceStream("FileDOWpf.vdisk_verbs.go")
            If s IsNot Nothing Then
                Using r As New StreamReader(s, Encoding.UTF8)
                    src = r.ReadToEnd()
                End Using
            End If
        End Using
        If src Is Nothing Then
            check("command:vd-words-match-cli", False, "missing FileDOWpf.vdisk_verbs.go")
            Return
        End If
        Dim problems As New List(Of String)()
        For Each pair In New Object()() {
            New Object() {"list_of_flags_for_vd", DiskCommands.VdNamespaceWords},
            New Object() {"vdFormatWords", DiskCommands.VdFormatWords},
            New Object() {"vdDestroyWords", DiskCommands.VdDestroyWords},
            New Object() {"vdUnmountWords", DiskCommands.VdUnmountWords}}
            Dim name = DirectCast(pair(0), String)
            Dim mine = DirectCast(pair(1), String())
            Dim m = Regex.Match(src, "\b" & name & "\s*=\s*\[\]string\{([^}]*)\}")
            If Not m.Success Then
                problems.Add(name & " not found")
                Continue For
            End If
            Dim theirs = Regex.Matches(m.Groups(1).Value, """([^""]*)""").
                         Cast(Of Match)().Select(Function(x) x.Groups(1).Value).OrderBy(Function(x) x, StringComparer.Ordinal).ToArray()
            Dim ours = mine.Select(Function(x) x.ToLowerInvariant()).OrderBy(Function(x) x, StringComparer.Ordinal).ToArray()
            If Not theirs.SequenceEqual(ours) Then
                problems.Add(name & ": CLI {" & String.Join(",", theirs) & "} GUI {" & String.Join(",", ours) & "}")
            End If
        Next
        check("command:vd-words-match-cli", problems.Count = 0, String.Join("; ", problems))
    End Sub

    Private Sub CheckGoldenSnapshot(check As Action(Of String, Boolean, String))
        Dim raw As String = ""
        Using src = Assembly.GetExecutingAssembly().GetManifestResourceStream("FileDOWpf.vdstatus.golden.json")
            If src IsNot Nothing Then
                Using r As New StreamReader(src, Encoding.UTF8)
                    raw = String.Join("", r.ReadToEnd().Replace(vbCr, "").Split(ControlChars.Lf).Select(Function(l) l.Trim()).ToArray())
                End Using
            End If
        End Using
        If raw = "" Then
            check("vd:golden-snapshot", False, "missing FileDOWpf.vdstatus.golden.json")
            Return
        End If
        Dim problem As String = ""
        Dim snap = DiskSnapshot.Parse(raw, problem)
        check("vd:golden-snapshot", snap IsNot Nothing AndAlso snap.Disks IsNot Nothing AndAlso snap.Disks.Count > 0,
              If(snap Is Nothing, problem, snap.Disks.Count.ToString(CultureInfo.InvariantCulture) & " disks"))
    End Sub

    Private Sub CheckArgQuoting(check As Action(Of String, Boolean, String))
        check("arg-quoting:simple", ArgQuoting.EscapeArg("C:\work\test.dat") = "C:\work\test.dat", "")
        check("arg-quoting:spaces", ArgQuoting.EscapeArg("C:\My Files\test.dat") = """C:\My Files\test.dat""", "")
        check("arg-quoting:trailing-slash", ArgQuoting.EscapeArg("C:\My Files\") = """C:\My Files\\""", "")
        check("arg-quoting:cmd-percent", ArgQuoting.EscapeArgForCmd("C:\R&D\%TEMP%").Contains("^%"), ArgQuoting.EscapeArgForCmd("C:\R&D\%TEMP%"))
    End Sub

    Private Sub CheckLocaleKeySets(check As Action(Of String, Boolean, String))
        Dim enOwn = Localization.OwnKeysForTest("en")
        For Each lang In Localization.Languages
            Dim d = Localization.GetDict(lang)
            Dim own = Localization.OwnKeysForTest(lang)
            Dim missing = enOwn.Where(Function(k) Not own.Contains(k)).ToList()
            Dim extra = own.Where(Function(k) Not enOwn.Contains(k)).ToList()
            check("locale-keys:" & lang, missing.Count = 0 AndAlso extra.Count = 0 AndAlso d.Count = enOwn.Count,
                  $"missing={missing.Count}, extra={extra.Count}")
        Next
    End Sub

    ' FILEDO-0605: the run-strip switches default to shown, round-trip through the
    ' store, and every new caption exists in all five language tables.
    Private Sub CheckProgressPrefs(check As Action(Of String, Boolean, String))
        Dim saved = ShellSettings.ValuesForTest
        ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
        Try
            Dim defaults = ShellSettings.ProgressShowRemaining() AndAlso ShellSettings.ProgressShowSpeed() AndAlso
                ShellSettings.ProgressShowTotals() AndAlso ShellSettings.ProgressShowTarget()
            ShellSettings.SetProgressShowRemaining(False)
            ShellSettings.SetProgressShowSpeed(False)
            ShellSettings.SetProgressShowTotals(False)
            ShellSettings.SetProgressShowTarget(False)
            Dim off = Not ShellSettings.ProgressShowRemaining() AndAlso Not ShellSettings.ProgressShowSpeed() AndAlso
                Not ShellSettings.ProgressShowTotals() AndAlso Not ShellSettings.ProgressShowTarget()
            ShellSettings.SetProgressShowRemaining(True)
            ShellSettings.SetProgressShowSpeed(True)
            ShellSettings.SetProgressShowTotals(True)
            ShellSettings.SetProgressShowTarget(True)
            Dim restored = ShellSettings.ProgressShowRemaining() AndAlso ShellSettings.ProgressShowSpeed() AndAlso
                ShellSettings.ProgressShowTotals() AndAlso ShellSettings.ProgressShowTarget()
            check("settings:progress-prefs", defaults AndAlso off AndAlso restored,
                  $"defaults={defaults} off={off} on={restored}")
            Dim keys = New String() {
                "settings_group_progress",
                "settings_progress_remaining", "settings_progress_remaining_hint",
                "settings_progress_speed", "settings_progress_speed_hint",
                "settings_progress_totals", "settings_progress_totals_hint",
                "settings_progress_target", "settings_progress_target_hint",
                "shell_remaining", "shell_progress_target_fmt"
            }
            Dim missing = Localization.Languages.Where(Function(lang)
                                                           Dim own = Localization.OwnKeysForTest(lang)
                                                           Return keys.Any(Function(k) Not own.Contains(k))
                                                       End Function).ToList()
            check("settings:locale:progress", missing.Count = 0, String.Join(",", missing))
        Finally
            ShellSettings.ValuesForTest = saved
        End Try
    End Sub

    ' FILEDO-0878: Windows integration, External control, and Window positions are separate
    ' groups with intact row ids, registry keys, help locators, and 5-locale own keys.
    Private Sub CheckSettingsGroups(check As Action(Of String, Boolean, String), host As FileDoKitHost)
        Dim page = SettingsPageSpec.Build(host)
        Dim byId = page.Groups.ToDictionary(Function(g) g.Id, StringComparer.Ordinal)
        Dim hasGroups = byId.ContainsKey("windows") AndAlso byId.ContainsKey("external-control") AndAlso byId.ContainsKey("window-positions")
        If Not hasGroups Then
            check("settings:groups:split", False, String.Join(",", byId.Keys))
            Return
        End If
        Dim winRows = byId("windows").Rows.Select(Function(r) r.Id).ToArray()
        Dim extRows = byId("external-control").Rows.Select(Function(r) r.Id).ToArray()
        Dim posRows = byId("window-positions").Rows.Select(Function(r) r.Id).ToArray()
        Dim cmdBool = TryCast(byId("external-control").Rows.FirstOrDefault(Function(r) r.Id = "commands"), Sza.UiKit.Model.BoolSetting)
        Dim splitOk = winRows.SequenceEqual({"autoplay", "autoplay-system"}) AndAlso
                      extRows.SequenceEqual({"commands"}) AndAlso
                      posRows.SequenceEqual({"reset"}) AndAlso
                      cmdBool IsNot Nothing AndAlso cmdBool.Key = "ShellCommandsRestricted" AndAlso
                      byId("windows").InitiallyOpen AndAlso byId("external-control").InitiallyOpen AndAlso byId("window-positions").InitiallyOpen
        check("settings:groups:split", splitOk,
              $"windows=[{String.Join(",", winRows)}] external-control=[{String.Join(",", extRows)}] window-positions=[{String.Join(",", posRows)}]")

        Dim helpPage = HelpContent.PageById("settings")
        Dim locators = If(helpPage Is Nothing, New HashSet(Of String)(StringComparer.Ordinal),
                          New HashSet(Of String)(helpPage.Elements.Select(Function(e) e.Locator), StringComparer.Ordinal))
        Dim neededLocators = New String() {
            "settings-group:windows:header", "setting:autoplay", "setting:autoplay-system",
            "settings-group:external-control:header", "setting:commands",
            "settings-group:window-positions:header", "setting:reset"
        }
        Dim missingLocators = neededLocators.Where(Function(l) Not locators.Contains(l)).ToList()
        check("settings:groups:help-locators", missingLocators.Count = 0, String.Join(",", missingLocators))

        Dim keys = New String() {"settings_windows", "settings_group_external_control", "settings_window_positions", "settings_window_positions_saved"}
        Dim missingLangs = Localization.Languages.Where(Function(lang)
                                                            Dim own = Localization.OwnKeysForTest(lang)
                                                            Return keys.Any(Function(k) Not own.Contains(k))
                                                        End Function).ToList()
        check("settings:groups:locale", missingLangs.Count = 0, String.Join(",", missingLangs))
    End Sub

    ' FILEDO-1872 (APP-COMMANDS section 22): Microsoft Defender settings group shows current state,
    ' previews exact CLI targets before elevation, runs add (--yes) and remove without touching Defender
    ' when declined, reports verified results, explains scanning loss and Store updates, and keeps
    ' Windows Security fallback.
    ' The commands continue on the dispatcher (they Await on the UI thread), so a blocking wait on this thread would
    ' never end: pump it until the task is done, at most 20 s.
    Private Sub RunPumped(task As System.Threading.Tasks.Task)
        Dim waited = System.Diagnostics.Stopwatch.StartNew()
        While Not task.IsCompleted
            If waited.ElapsedMilliseconds > 20000 Then Throw New TimeoutException("the command did not finish in 20 s")
            Dim frame As New System.Windows.Threading.DispatcherFrame()
            System.Windows.Threading.Dispatcher.CurrentDispatcher.BeginInvoke(
                System.Windows.Threading.DispatcherPriority.Background, Sub() frame.Continue = False)
            System.Windows.Threading.Dispatcher.PushFrame(frame)
            If Not task.IsCompleted Then System.Threading.Thread.Sleep(5)
        End While
        task.GetAwaiter().GetResult()
    End Sub

    Private Sub CheckDefenderSettings(check As Action(Of String, Boolean, String), host As FileDoKitHost)
        Dim savedStatusRunner = WindowAntivirus.StatusRunnerForTest
        Dim savedActionRunner = WindowAntivirus.ActionRunnerForTest
        Dim savedElevated = WindowAntivirus.IsElevatedOverride
        Dim savedCli = WindowAntivirus.FindCliOverride
        Dim savedConfirm = SettingsPageSpec.ConfirmDefenderOverride
        Dim savedPackaged = PackagingInfo.OverrideForTest
        Try
            WindowAntivirus.FindCliOverride = Function() "C:\Program Files\FileDO\filedo.exe"
            WindowAntivirus.IsElevatedOverride = Function() False
            PackagingInfo.OverrideForTest = False
            Dim statusJson = "{""schemaVersion"":1,""status"":""done"",""exitCode"":0,""data"":{""state"":""unknown"",""paths"":[""C:\\Program Files\\FileDO""],""processes"":[""C:\\Program Files\\FileDO\\filedo.exe"",""C:\\Program Files\\FileDO\\filedo_win.exe""]}}"
            Dim activeStatus = New AntivirusExecOutput With {.ExitCode = 0, .StdoutText = statusJson}
            WindowAntivirus.StatusRunnerForTest = Function(exe, args) activeStatus

            Dim parsedStates = {
                WindowAntivirus.ParseStatusOutput(0, statusJson.Replace("""unknown""", """excluded""")).State,
                WindowAntivirus.ParseStatusOutput(0, statusJson.Replace("""unknown""", """partial""")).State,
                WindowAntivirus.ParseStatusOutput(0, statusJson.Replace("""unknown""", """not-excluded""")).State,
                WindowAntivirus.ParseStatusOutput(0, statusJson).State
            }
            Dim inactive = WindowAntivirus.ParseStatusOutput(11, "{""status"":""failed"",""exitCode"":11,""reason"":""target-missing"",""data"":{""state"":""unknown"",""paths"":[],""processes"":[]}}")

            Dim page = SettingsPageSpec.Build(host)
            Dim group = page.Groups.FirstOrDefault(Function(g) g.Id = "defender")
            Dim rows = If(group Is Nothing, New List(Of Sza.UiKit.Model.SettingBase)(), group.Rows.ToList())
            Dim stateRow = rows.OfType(Of Sza.UiKit.Model.InfoSetting)().FirstOrDefault(Function(r) r.Id = "defender-state")
            Dim actionRow = rows.OfType(Of Sza.UiKit.Model.ActionSetting)().FirstOrDefault(Function(r) r.Id = "defender-open")
            Dim storeRow = rows.OfType(Of Sza.UiKit.Model.InfoSetting)().FirstOrDefault(Function(r) r.Id = "defender-store-note")
            Dim addCmd = actionRow?.Commands?.FirstOrDefault(Function(c) c.Id = "defender-add")
            Dim removeCmd = actionRow?.Commands?.FirstOrDefault(Function(c) c.Id = "defender-remove")
            Dim openCmd = actionRow?.Commands?.FirstOrDefault(Function(c) c.Id = "defender-open-run")

            Dim helpTarget = Help.Resolve("shell.settings", "group-defender")
            Dim helpOk = helpTarget.Anchor = "e-group-defender" AndAlso rows.All(Function(r) r.HelpAnchor = "group-defender")

            Dim storeHiddenDesktop = storeRow IsNot Nothing AndAlso Not storeRow.VisibleWhen.Invoke()
            PackagingInfo.OverrideForTest = True
            Dim storeShownPackaged = storeRow IsNot Nothing AndAlso storeRow.VisibleWhen.Invoke()
            Dim storeConfirm = WindowAntivirus.BuildConfirmText(True, WindowAntivirus.ParseStatusOutput(0, statusJson), True, False)
            Dim storeNoteInConfirm = storeConfirm.Contains(Localization.T("settings_defender_store_note"), StringComparison.Ordinal)
            PackagingInfo.OverrideForTest = False

            Dim calls As New List(Of String)()
            WindowAntivirus.ActionRunnerForTest = Function(exe, args, elev)
                                                      calls.Add(String.Join(" ", args) & "|elev=" & elev.ToString())
                                                      Return New AntivirusExecOutput With {.ExitCode = 0}
                                                  End Function
            Dim seenConfirm As String = ""
            SettingsPageSpec.ConfirmDefenderOverride = Function(isAdd, q)
                                                           seenConfirm = q
                                                           Return False
                                                       End Function
            RunPumped(addCmd.Run(Nothing))
            Dim declinedNoOp = calls.Count = 0 AndAlso
                               seenConfirm.Contains("C:\Program Files\FileDO", StringComparison.Ordinal) AndAlso
                               seenConfirm.Contains("filedo_win.exe", StringComparison.Ordinal)

            SettingsPageSpec.ConfirmDefenderOverride = Function(isAdd, q) True
            WindowAntivirus.ActionRunnerForTest = Function(exe, args, elev)
                                                      calls.Add(String.Join(" ", args) & "|elev=" & elev.ToString())
                                                      Return New AntivirusExecOutput With {.Cancelled = True}
                                                  End Function
            RunPumped(addCmd.Run(Nothing))
            Dim uacCancelledOk = calls.Count = 1 AndAlso calls(0) = "antivirus add --yes --json|elev=True" AndAlso
                                 stateRow.Value.Invoke() = Localization.T("settings_defender_state_unknown") AndAlso
                                 SettingsPageSpec.LastDefenderNoticeForTest = Localization.T("settings_defender_cancelled")

            calls.Clear()
            WindowAntivirus.ActionRunnerForTest = Function(exe, args, elev)
                                                      calls.Add(String.Join(" ", args) & "|elev=" & elev.ToString())
                                                      Return New AntivirusExecOutput With {.ExitCode = 0}
                                                  End Function
            RunPumped(addCmd.Run(Nothing))
            Dim addedOk = calls.Count = 1 AndAlso calls(0) = "antivirus add --yes --json|elev=True" AndAlso
                          stateRow.Value.Invoke() = Localization.T("settings_defender_state_excluded") AndAlso
                          SettingsPageSpec.LastDefenderNoticeForTest = Localization.T("settings_defender_done_add")

            calls.Clear()
            Dim seenRemoveConfirm As String = ""
            SettingsPageSpec.ConfirmDefenderOverride = Function(isAdd, q)
                                                           seenRemoveConfirm = q
                                                           Return True
                                                       End Function
            RunPumped(removeCmd.Run(Nothing))
            Dim removedOk = calls.Count = 1 AndAlso calls(0) = "antivirus remove --json|elev=True" AndAlso
                            seenRemoveConfirm.Contains(Localization.T("settings_defender_confirm_remove_stale"), StringComparison.Ordinal) AndAlso
                            stateRow.Value.Invoke() = Localization.T("settings_defender_state_not_excluded") AndAlso
                            SettingsPageSpec.LastDefenderNoticeForTest = Localization.T("settings_defender_done_remove")

            calls.Clear()
            WindowAntivirus.ActionRunnerForTest = Function(exe, args, elev) New AntivirusExecOutput With {.ExitCode = 1}
            RunPumped(addCmd.Run(Nothing))
            Dim failFallbackOk = SettingsPageSpec.LastDefenderNoticeForTest = Localization.T("settings_defender_err_not_verified") AndAlso
                                 openCmd IsNot Nothing

            calls.Clear()
            WindowAntivirus.IsElevatedOverride = Function() True
            WindowAntivirus.ActionRunnerForTest = Function(exe, args, elev)
                                                      calls.Add(String.Join(" ", args) & "|elev=" & elev.ToString())
                                                      Return New AntivirusExecOutput With {.ExitCode = 0, .StdoutText = statusJson.Replace("""unknown""", """excluded""")}
                                                  End Function
            RunPumped(addCmd.Run(Nothing))
            Dim directElevatedOk = calls.Count = 1 AndAlso calls(0) = "antivirus add --yes --json|elev=False" AndAlso
                                   stateRow.Value.Invoke() = Localization.T("settings_defender_state_excluded")

            Dim localeKeys = New String() {
                "settings_group_defender", "settings_defender_state_label", "settings_defender_action_label",
                "settings_defender_hint", "settings_defender_store_label", "settings_defender_store_note",
                "settings_defender_add", "settings_defender_remove", "settings_defender_open",
                "settings_defender_state_checking", "settings_defender_state_excluded", "settings_defender_state_partial",
                "settings_defender_state_not_excluded", "settings_defender_state_unknown", "settings_defender_state_inactive",
                "settings_defender_state_no_cli", "settings_defender_state_failed", "settings_defender_confirm_add",
                "settings_defender_confirm_remove", "settings_defender_confirm_remove_stale", "settings_defender_paths_label",
                "settings_defender_processes_label", "settings_defender_will_elevate", "settings_defender_done_add",
                "settings_defender_done_remove", "settings_defender_cancelled", "settings_defender_err_inactive",
                "settings_defender_err_admin", "settings_defender_err_not_verified", "settings_defender_err_no_cli",
                "settings_defender_err_failed", "settings_defender_err_no_targets"
            }
            Dim missingLangs = Localization.Languages.Where(Function(lang)
                                                                Dim own = Localization.OwnKeysForTest(lang)
                                                                Return localeKeys.Any(Function(k) Not own.Contains(k))
                                                            End Function).ToList()

            check("settings:defender",
                  parsedStates.SequenceEqual({"excluded", "partial", "not-excluded", "unknown"}) AndAlso inactive.DefenderInactive AndAlso
                  group IsNot Nothing AndAlso stateRow IsNot Nothing AndAlso actionRow IsNot Nothing AndAlso
                  addCmd IsNot Nothing AndAlso removeCmd IsNot Nothing AndAlso openCmd IsNot Nothing AndAlso
                  helpOk AndAlso storeHiddenDesktop AndAlso storeShownPackaged AndAlso storeNoteInConfirm AndAlso
                  declinedNoOp AndAlso uacCancelledOk AndAlso addedOk AndAlso removedOk AndAlso failFallbackOk AndAlso
                  directElevatedOk AndAlso missingLangs.Count = 0,
                  $"help={helpOk} declined={declinedNoOp} uacCancel={uacCancelledOk} add={addedOk} remove={removedOk} fail={failFallbackOk} direct={directElevatedOk} missing={String.Join(",", missingLangs)}")
        Finally
            WindowAntivirus.StatusRunnerForTest = savedStatusRunner
            WindowAntivirus.ActionRunnerForTest = savedActionRunner
            WindowAntivirus.IsElevatedOverride = savedElevated
            WindowAntivirus.FindCliOverride = savedCli
            SettingsPageSpec.ConfirmDefenderOverride = savedConfirm
            SettingsPageSpec.LastDefenderNoticeForTest = Nothing
            PackagingInfo.OverrideForTest = savedPackaged
        End Try
    End Sub

    Private Sub CheckPaletteCompleteness(check As Action(Of String, Boolean, String))
        For Each isDark In New Boolean() {False, True}
            Dim name = If(isDark, "dark", "light")
            Dim pal = ThemePalette.Build(isDark, False)
            Dim cWin = pal.ColorOf("SurfaceWindow")
            Dim cSurf = pal.ColorOf("SurfaceRaised")
            Dim cText = pal.ColorOf("TextPrimary")
            Dim cAccent = pal.ColorOf("Accent")
            Dim cAccentInk = pal.ColorOf("AccentInk")
            Dim rText = ThemePalette.ContrastRatio(cText, cSurf)
            Dim rAccent = ThemePalette.ContrastRatio(cAccentInk, cAccent)
            check("palette:" & name,
                  cWin.A = 255 AndAlso cSurf.A = 255 AndAlso cText.A = 255 AndAlso rText >= 4.5 AndAlso rAccent >= 3.0,
                  $"textContrast={rText:0.00}, accentContrast={rAccent:0.00}")
        Next
    End Sub

    ' A stock WPF template paints its own light-theme colours: black captions on the dark cards, white fields.
    ' Every control the pages build must carry a themed style and write in the palette's ink.
    Private Sub CheckControlInk(check As Action(Of String, Boolean, String))
        Dim want = Application.Current.TryFindResource(ThemeResources.Key("TextPrimary"))?.ToString()
        Dim pair As New SecretPairControl("secret")
        Dim made As New Dictionary(Of String, Control)(StringComparer.Ordinal) From {
            {"checkbox", WpfControlKit.MakeCheckBox("x")},
            {"radio", WpfControlKit.MakeRadioButton("x", "self-test")},
            {"text", WpfControlKit.MakeTextBox("x")},
            {"mono-text", WpfControlKit.MakeMonoTextBox("x")},
            {"combo", WpfControlKit.MakeComboBox("x")},
            {"editable-combo", WpfControlKit.MakeComboBox("x", editable:=True)},
            {"button", WpfControlKit.MakeGlyphButton("x", "action.run")},
            {"password", pair.PasswordBox},
            {"revealed-password", pair.RevealBox}
        }
        For Each entry In made
            Dim ink = entry.Value.Foreground?.ToString()
            check("control-ink:" & entry.Key,
                  entry.Value.Style IsNot Nothing AndAlso want IsNot Nothing AndAlso ink = want,
                  $"styled={entry.Value.Style IsNot Nothing}, ink={ink}, palette={want}")
        Next

        For Each isDark In New Boolean() {False, True}
            Dim pal = ThemePalette.Build(isDark, False)
            Dim onDanger = ThemePalette.ContrastRatio(pal.ColorOf("SurfaceRaised"), pal.ColorOf("Danger"))
            Dim warning = ThemePalette.ContrastRatio(pal.ColorOf(WpfControlKit.TextInk("Warning")), pal.ColorOf("SurfaceRaised"))
            check("control-ink:status:" & If(isDark, "dark", "light"), onDanger >= 4.5 AndAlso warning >= 4.5,
                  $"dangerFill={onDanger:0.00}, warningText={warning:0.00}")
        Next
    End Sub

    Private Sub CheckWipeSafetyParity(check As Action(Of String, Boolean, String))
        Dim sysRoot = Environment.GetEnvironmentVariable("SystemRoot")
        Dim lad = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData)
        check("wipe-safety:aliases", WipeSafety.IsWipeAlias("wipe") AndAlso WipeSafety.IsWipeAlias("W") AndAlso Not WipeSafety.IsWipeAlias("wi"), "")
        check("wipe-safety:roots",
              WipeSafety.DangerKey("C:\") <> "" AndAlso
              WipeSafety.DangerKey("\\.\C:\") <> "" AndAlso
              WipeSafety.DangerKey("\\?\UNC\srv\share") <> "",
              "root spellings caught")
        If Not String.IsNullOrEmpty(sysRoot) Then
            check("wipe-safety:sysroot", WipeSafety.DangerKey(Path.Combine(sysRoot, "System32")) <> "", "")
        End If
        If Not String.IsNullOrEmpty(lad) Then
            check("wipe-safety:localappdata-filedo", WipeSafety.DangerKey(Path.Combine(lad, "FileDO")) <> "", "")
        End If
    End Sub

    Private Sub CheckAboutStamp(check As Action(Of String, Boolean, String))
        Dim stamp = LogReport.BuildStamp()
        check("about:build-stamp", Not String.IsNullOrWhiteSpace(stamp), stamp)
        Dim fmtOk = LogReport.FormatCliVersion(26, 12, 21, 33, "26.12.21.33") = "2612210033" AndAlso
                    LogReport.FormatCliVersion(26, 12, 21, 0, "26.12.21.0") = "2612210000" AndAlso
                    LogReport.FormatCliVersion(26, 12, 19, 2356, "26.12.19.2356") = "2612192356" AndAlso
                    LogReport.FormatCliVersion(1, 0, 0, 0, "1.0.0.0") = "1.0.0.0" AndAlso
                    LogReport.FormatCliVersion(0, 0, 0, 0, "0.0.0.0") = "" AndAlso
                    LogReport.FormatCliVersion(0, 0, 0, 0, "") = ""
        check("about:cli-version-format", fmtOk, LogReport.FormatCliVersion(26, 12, 21, 33, "26.12.21.33"))
    End Sub

    Private Sub CheckAboutPage(check As Action(Of String, Boolean, String), host As FileDoKitHost)
        Dim page = AboutPageSpec.Build(host)
        Dim groupIds = page.Groups.Select(Function(g) g.Id).ToArray()
        Dim expectedGroups = {"about-overview", "about-links", "about-related", "about-license-logs"}
        check("about:groups", groupIds.SequenceEqual(expectedGroups), String.Join(",", groupIds))

        Dim linksGroup = page.Groups.FirstOrDefault(Function(g) g.Id = "about-links")
        Dim linkIds = If(linksGroup Is Nothing, Array.Empty(Of String)(), linksGroup.Rows.Select(Function(r) r.Id).ToArray())
        Dim expectedLinks = {"about-help-index", "about-topics", "about-site", "about-releases", "about-source",
                             "about-support", "about-issues", "about-privacy", "about-license-text"}
        check("about:links-layout",
              linksGroup IsNot Nothing AndAlso linksGroup.Flow = Sza.UiKit.Model.GroupFlow.Auto AndAlso
              linkIds.SequenceEqual(expectedLinks),
              If(linksGroup Is Nothing, "missing", $"flow={linksGroup.Flow} rows={linkIds.Length}"))

        Dim overviewGroup = page.Groups.FirstOrDefault(Function(g) g.Id = "about-overview")
        Dim overviewIds = If(overviewGroup Is Nothing, Array.Empty(Of String)(), overviewGroup.Rows.Select(Function(r) r.Id).ToArray())
        Dim requiredOverview = {"about-description", "about-build", "about-cli", "about-author", "about-license", "about-author-site"}
        Dim authorRow As Sza.UiKit.Model.InfoSetting = If(overviewGroup Is Nothing, Nothing, TryCast(overviewGroup.Rows.FirstOrDefault(Function(r) r.Id = "about-author"), Sza.UiKit.Model.InfoSetting))
        Dim siteRow As Sza.UiKit.Model.SettingBase = If(overviewGroup Is Nothing, Nothing, overviewGroup.Rows.FirstOrDefault(Function(r) r.Id = "about-author-site"))
        Dim authorVal As String = If(authorRow IsNot Nothing AndAlso authorRow.Value IsNot Nothing, authorRow.Value.Invoke(), "")
        Dim siteCaption As String = If(siteRow?.Caption, "")
        check("about:author",
              overviewIds.Length >= requiredOverview.Length AndAlso
              overviewIds.Take(requiredOverview.Length).SequenceEqual(requiredOverview) AndAlso
              authorVal = Links.AuthorName AndAlso Not authorVal.Contains("@"c) AndAlso
              siteCaption = Links.Portfolio AndAlso Not siteCaption.Contains("@"c),
              $"author={authorVal} site={siteCaption}")

        Dim requiredKeys = {"about_description", "about_build", "about_cli", "about_cli_missing", "about_author",
                            "about_license", "about_links", "about_topics", "about_site", "about_releases",
                            "about_source", "about_support", "about_issues", "about_privacy", "about_license_text",
                            "about_related", "about_logs", "about_logs_hint", "about_send"}
        Dim missing = New List(Of String)()
        For Each lang In Localization.Languages
            Dim d = Localization.GetDict(lang)
            For Each k In requiredKeys
                If Not d.ContainsKey(k) OrElse String.IsNullOrWhiteSpace(d(k)) Then
                    missing.Add(lang & ":" & k)
                End If
            Next
        Next
        check("about:locales", missing.Count = 0, String.Join(",", missing))

        Dim commanderRow = If(overviewGroup Is Nothing, Nothing, TryCast(overviewGroup.Rows.FirstOrDefault(Function(r) r.Id = "about-commander"), Sza.UiKit.Model.ActionSetting))
        If commanderRow IsNot Nothing Then
            Dim openCmd = commanderRow.Commands.FirstOrDefault(Function(c) c.Id = "open-commander")
            check("about:commander-glyph",
                  openCmd IsNot Nothing AndAlso openCmd.Glyph = "nav.open-external",
                  If(openCmd Is Nothing, "missing", openCmd.Glyph))
        End If

        Dim headingKeys = {"about_links", "about_related", "about_logs"}
        Dim trailingColons = New List(Of String)()
        For Each lang In Localization.Languages
            Dim d = Localization.GetDict(lang)
            For Each k In headingKeys
                If d.ContainsKey(k) AndAlso d(k).TrimEnd().EndsWith(":") Then
                    trailingColons.Add(lang & ":" & k)
                End If
            Next
        Next
        check("about:heading-colons", trailingColons.Count = 0, String.Join(",", trailingColons))
    End Sub

    ' The user's width of the section list (SETTINGS-NAVIGATION section 2 rule 8). The handle and its limits belong to
    ' the kit and are tested there; this holds what FileDO owes it: the handle's name, the width kept per window, and
    ' that the shell window carries the handle, keeps a choice made with the keyboard and gives the kit's width back.
    Private Sub CheckRailResize(check As Action(Of String, Boolean, String))
        Const ShellKey As String = "filedo.shell"
        Const DiskSettingsKey As String = "filedo.disk-settings"
        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Try
            Dim catalog = FileDoKitHost.EnsureKitSession(host, ownsHost)

            Dim named = TryCast(host.Strings, Sza.UiKit.Host.IKitRailStrings)
            check("rail-resize:handle-name", named IsNot Nothing AndAlso named.RailResizeName = Localization.T("rail_resize"), "")

            Dim kept = Function(key As String) host.LoadNavState(key).RailWidthUnits
            Dim keep = Sub(key As String, units As Integer) host.SaveNavState(key, New Sza.UiKit.Host.NavState With {.RailWidthUnits = units})
            keep(ShellKey, 333)
            check("rail-resize:kept", kept(ShellKey) = 333, "")
            keep(DiskSettingsKey, 250)
            check("rail-resize:per-window", kept(ShellKey) = 333 AndAlso kept(DiskSettingsKey) = 250, "")
            keep(ShellKey, 50)
            check("rail-resize:out-of-range-is-none", kept(ShellKey) = 0, "")
            keep(DiskSettingsKey, 0)

            ' The live window: the choice is written when the window closes, so each step closes and opens it again.
            Dim factor = host.Metrics().Factor
            Dim openShell = Function() As KitWindow
                                Dim w = KitApp.OpenWindow(catalog.Windows(0), IntPtr.Zero, "rail_job_settings")
                                w.WindowState = WindowState.Normal
                                w.Width = 1200 * factor
                                w.Height = 720 * factor
                                w.Dispatcher.Invoke(Sub()
                                                    End Sub, DispatcherPriority.ContextIdle)
                                w.UpdateLayout()
                                Return w
                            End Function
            Dim isHandle As Func(Of FrameworkElement, Boolean) =
                Function(fe) System.Windows.Automation.AutomationProperties.GetAutomationId(fe) = "rail-handle"

            Dim handle = FindElement(openShell(), isHandle)
            check("rail-resize:handle", handle IsNot Nothing AndAlso handle.IsVisible, "")
            If handle Is Nothing Then Return
            PressKey(handle, System.Windows.Input.Key.Right)
            KitApp.CloseAll()
            Dim widened = kept(ShellKey)
            check("rail-resize:keyboard-kept", widened > 0, widened.ToString(CultureInfo.InvariantCulture))

            Dim win = openShell()
            Dim pane = FindElement(win, Function(fe) fe.Name = "PART_TreePane")
            check("rail-resize:choice-returns", pane IsNot Nothing AndAlso Math.Abs(pane.Width - widened * factor) <= 1.5, "")
            handle = FindElement(win, isHandle)
            If handle IsNot Nothing Then PressKey(handle, System.Windows.Input.Key.Home)
            KitApp.CloseAll()
            check("rail-resize:way-back", handle IsNot Nothing AndAlso kept(ShellKey) = 0, "")
        Finally
            KitApp.CloseAll()
            If ownsHost Then host?.Dispose()
        End Try
    End Sub

    ' The border between the disk list and its details. The handle and its limits belong to the kit; this holds that the
    ' Disk Manager carries it under its own name, that a moved border is still there when the window is opened again,
    ' and that Home gives the automatic size back - below the list and, in a wide window, beside it.
    Private Sub CheckDetailsResize(check As Action(Of String, Boolean, String))
        Const ContextKey As String = "disk-manager"
        Const ListId As String = "disk-manager-list"
        Dim savedReads = DiskManagerController.SuppressReadsForTest
        Dim savedWelcome = DiskManagerController.SuppressWelcomeForTest
        Dim savedSnap = DiskManagerController.SyntheticSnapshotForTest
        Dim savedDisks = DiskManagerController.SyntheticDisksForTest
        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Try
            Dim problem = ""
            DiskManagerController.SuppressReadsForTest = True
            DiskManagerController.SuppressWelcomeForTest = True
            DiskManagerController.SyntheticSnapshotForTest = DiskSnapshot.Parse(Capture.SampleSnapshotLine(), problem)
            DiskManagerController.SyntheticDisksForTest = New VdDisksDoc()
            FileDoKitHost.EnsureKitSession(host, ownsHost)

            Dim named = TryCast(host.Strings, Sza.UiKit.Host.IKitDetailsStrings)
            check("details-resize:handle-name", named IsNot Nothing AndAlso named.DetailsResizeName = Localization.T("details_resize"), "")

            Dim spec = DiskManagerWindowSpec.CreateWindowSpec(host, New DiskManagerController(host))
            Dim factor = host.Metrics().Factor
            Dim pump = Sub(w As Window)
                           w.Dispatcher.Invoke(Sub()
                                               End Sub, DispatcherPriority.ContextIdle)
                           w.UpdateLayout()
                       End Sub
            Dim openDisks = Function(width As Double) As Window
                                Dim w = KitApp.OpenWindow(spec, IntPtr.Zero, ContextKey)
                                w.WindowState = WindowState.Normal
                                w.Width = width * factor
                                w.Height = 700 * factor
                                pump(w)
                                Return w
                            End Function
            Dim byId = Function(w As Window, id As String) FindElement(w,
                           Function(fe) System.Windows.Automation.AutomationProperties.GetAutomationId(fe) = id)
            Dim stored = Function() host.LoadListState(ContextKey, ListId)

            ' Narrow: the details stand below the list and the border moves up and down.
            Dim win = openDisks(800)
            Dim handle = byId(win, "details-handle")
            Dim pane = byId(win, "details-pane")
            check("details-resize:handle", handle IsNot Nothing AndAlso handle.IsVisible AndAlso pane IsNot Nothing, "")
            If handle Is Nothing OrElse pane Is Nothing Then Return
            Dim before = pane.ActualHeight
            PressKey(handle, System.Windows.Input.Key.Up)
            PressKey(handle, System.Windows.Input.Key.Up)
            pump(win)
            Dim taller = pane.ActualHeight
            check("details-resize:below-moves", taller > before, String.Format(CultureInfo.InvariantCulture, "{0:0} -> {1:0}", before, taller))
            KitApp.CloseAll()

            win = openDisks(800)
            pane = byId(win, "details-pane")
            check("details-resize:below-returns", pane IsNot Nothing AndAlso Math.Abs(pane.ActualHeight - taller) <= 1.5,
                  If(pane Is Nothing, "no pane", pane.ActualHeight.ToString("0", CultureInfo.InvariantCulture)))
            handle = byId(win, "details-handle")
            If handle IsNot Nothing Then PressKey(handle, System.Windows.Input.Key.Home)
            pump(win)
            check("details-resize:below-way-back", stored() IsNot Nothing AndAlso stored().DetailsHeightUnits = 0 AndAlso
                  pane IsNot Nothing AndAlso Math.Abs(pane.ActualHeight - before) <= 1.5, "")

            ' The pointer: the thumb reports how far it was pulled; the size is kept when it is let go.
            Dim thumb = TryCast(handle, System.Windows.Controls.Primitives.Thumb)
            If thumb IsNot Nothing AndAlso pane IsNot Nothing Then
                Dim start = pane.ActualHeight
                thumb.RaiseEvent(New System.Windows.Controls.Primitives.DragStartedEventArgs(0, 0))
                thumb.RaiseEvent(New System.Windows.Controls.Primitives.DragDeltaEventArgs(0, -120))
                pump(win)
                Dim keptEarly = stored().DetailsHeightUnits
                thumb.RaiseEvent(New System.Windows.Controls.Primitives.DragCompletedEventArgs(0, 0, False))
                check("details-resize:drag", Math.Abs(pane.ActualHeight - (start + 120)) <= 1.5 AndAlso keptEarly = 0 AndAlso
                      Math.Abs(stored().DetailsHeightUnits * factor - pane.ActualHeight) <= 1.5,
                      String.Format(CultureInfo.InvariantCulture, "{0:0} -> {1:0}", start, pane.ActualHeight))

                ' Pulled far past both ends, the list keeps its rows and the pane its one line.
                thumb.RaiseEvent(New System.Windows.Controls.Primitives.DragDeltaEventArgs(0, -5000))
                pump(win)
                Dim most = pane.ActualHeight
                thumb.RaiseEvent(New System.Windows.Controls.Primitives.DragDeltaEventArgs(0, 5000))
                pump(win)
                check("details-resize:limits", most < win.ActualHeight - 100 * factor AndAlso pane.ActualHeight >= 20 * factor,
                      String.Format(CultureInfo.InvariantCulture, "{0:0} .. {1:0}", pane.ActualHeight, most))
                PressKey(handle, System.Windows.Input.Key.Home)
            Else
                check("details-resize:drag", False, "not a thumb")
            End If
            KitApp.CloseAll()

            ' Wide: the details stand beside the list and the same border moves left and right.
            win = openDisks(1200)
            handle = byId(win, "details-handle")
            pane = byId(win, "details-pane")
            If handle Is Nothing OrElse pane Is Nothing Then
                check("details-resize:beside-moves", False, "no handle")
                Return
            End If
            Dim narrow = pane.ActualWidth
            PressKey(handle, System.Windows.Input.Key.Left)
            pump(win)
            check("details-resize:beside-moves", pane.ActualWidth > narrow AndAlso stored().DetailsWidthUnits > 0,
                  String.Format(CultureInfo.InvariantCulture, "{0:0} -> {1:0}", narrow, pane.ActualWidth))
            PressKey(handle, System.Windows.Input.Key.Home)
            pump(win)
            check("details-resize:beside-way-back", stored().DetailsWidthUnits = 0 AndAlso Math.Abs(pane.ActualWidth - narrow) <= 1.5, "")
        Finally
            KitApp.CloseAll()
            If ownsHost Then host?.Dispose()
            DiskManagerController.SuppressReadsForTest = savedReads
            DiskManagerController.SuppressWelcomeForTest = savedWelcome
            DiskManagerController.SyntheticSnapshotForTest = savedSnap
            DiskManagerController.SyntheticDisksForTest = savedDisks
        End Try
    End Sub

    ' FILEDO-0856: the Settings header's expand-all / collapse-all pair takes the new language's names on a live
    ' switch (the kit kept the previous language's buttons before Sza.UiKit 0.17.0).
    Private Sub CheckHeaderPairLanguage(check As Action(Of String, Boolean, String))
        Dim savedLang = ShellSettings.LanguageOverride
        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Try
            ShellSettings.LanguageOverride = "en"
            Localization.ResetShellDict()
            Dim catalog = FileDoKitHost.EnsureKitSession(host, ownsHost)
            Dim win = KitApp.OpenWindow(catalog.Windows(0), IntPtr.Zero, "rail_job_settings")
            Dim pump = Sub()
                           win.Dispatcher.Invoke(Sub()
                                                 End Sub, DispatcherPriority.ContextIdle)
                           win.UpdateLayout()
                       End Sub
            ' The name a screen reader gets, not the property the button was built with.
            Dim uiaName = Function(id As String) As String
                              Dim fe = FindElement(win, Function(x) System.Windows.Automation.AutomationProperties.GetAutomationId(x) = id)
                              If fe Is Nothing Then Return "(missing)"
                              Dim peer = System.Windows.Automation.Peers.UIElementAutomationPeer.CreatePeerForElement(fe)
                              Return If(peer Is Nothing, "(no peer)", peer.GetName())
                          End Function
            pump()
            Dim en = uiaName("@expand-all") & " / " & uiaName("@collapse-all")
            check("header-pair:en", en = "Expand all / Collapse all", en)

            ShellSettings.LanguageOverride = "ru"
            Localization.ResetShellDict()
            host.NotifyLanguageChanged()
            Dim ru = ""
            ' The header is rebuilt by the window's own dispatcher; a busy PC needs more than one pass.
            For i = 1 To 30
                pump()
                ru = uiaName("@expand-all") & " / " & uiaName("@collapse-all")
                If Not ru.Contains("(missing)") Then Exit For
                System.Threading.Thread.Sleep(100)
            Next
            check("header-pair:ru-after-live-switch", ru = "Развернуть все / Свернуть все", ru)
        Finally
            KitApp.CloseAll()
            If ownsHost Then host?.Dispose()
            ShellSettings.LanguageOverride = savedLang
            Localization.ResetShellDict()
        End Try
    End Sub

    Private Function FindElement(root As DependencyObject, test As Func(Of FrameworkElement, Boolean)) As FrameworkElement
        Dim fe = TryCast(root, FrameworkElement)
        If fe IsNot Nothing AndAlso test(fe) Then Return fe
        For i = 0 To System.Windows.Media.VisualTreeHelper.GetChildrenCount(root) - 1
            Dim hit = FindElement(System.Windows.Media.VisualTreeHelper.GetChild(root, i), test)
            If hit IsNot Nothing Then Return hit
        Next
        Return Nothing
    End Function

    Private Sub PressKey(element As UIElement, pressed As System.Windows.Input.Key)
        Dim args As New System.Windows.Input.KeyEventArgs(System.Windows.Input.Keyboard.PrimaryDevice,
                                                          PresentationSource.FromVisual(element), 0, pressed)
        args.RoutedEvent = System.Windows.Input.Keyboard.KeyDownEvent
        element.RaiseEvent(args)
    End Sub

End Module
