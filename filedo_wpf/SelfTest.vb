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

    Public Function Run(Optional unused As String = Nothing) As Integer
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

            RunHarness(check, "phase1", AddressOf Phase1Harness.RunVerify)
            RunHarness(check, "phase2", AddressOf Phase2Harness.RunVerify)
            RunHarness(check, "phase3", AddressOf Phase3Harness.RunVerify)
            RunHarness(check, "phase4", AddressOf Phase4Harness.RunVerify)

            ShellSettings.LanguageOverride = "en"
            Localization.ResetShellDict()

            Guard(check, "help", Sub() SelfTestHelp.RunChecks(check))
            Guard(check, "event-sample", Sub() CheckEventStreamSample(check))
            Guard(check, "vectors", Sub() CheckRedactionVectors(check))
            Guard(check, "vd-words", Sub() CheckVdWordsMatchCli(check))
            Guard(check, "vd-golden", Sub() CheckGoldenSnapshot(check))
            Guard(check, "arg-quoting", Sub() CheckArgQuoting(check))
            Guard(check, "locale-keys", Sub() CheckLocaleKeySets(check))
            Guard(check, "palette", Sub() CheckPaletteCompleteness(check))
            Guard(check, "control-ink", Sub() CheckControlInk(check))
            Guard(check, "wipe-safety", Sub() CheckWipeSafetyParity(check))
            Guard(check, "about-stamp", Sub() CheckAboutStamp(check))
            Guard(check, "rail-resize", Sub() CheckRailResize(check))
            Guard(check, "details-resize", Sub() CheckDetailsResize(check))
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
            dir = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "FileDO")
        End If
        Dim pathOut = Path.Combine(dir, "filedo_win_selftest.log")
        Try
            File.WriteAllText(pathOut, Log.ToString(), New UTF8Encoding(False))
            Return pathOut
        Catch
            Dim fallbackDir = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "FileDO")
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
