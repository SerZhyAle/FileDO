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

    ' The user's width of the section list: the limits, the way back, what a small or narrow window does, what is kept.
    Private Sub CheckRailResize(check As Action(Of String, Boolean, String))
        Dim near = Function(a As Double, b As Double) Math.Abs(a - b) < 0.001
        check("rail-resize:clamp-inside", near(RailResizer.Clamp(300, 176, 400), 300), "")
        check("rail-resize:clamp-min", near(RailResizer.Clamp(100, 176, 400), 176), "")
        check("rail-resize:clamp-max", near(RailResizer.Clamp(500, 176, 400), 400), "")
        check("rail-resize:clamp-small-window", near(RailResizer.Clamp(300, 176, 120), 176), "a window too small gives the minimum")
        check("rail-resize:max-half", near(RailResizer.MaxWidthFor(1200, 1.0), 600), "half of a wide window")
        check("rail-resize:max-page", near(RailResizer.MaxWidthFor(800, 1.0), 320), "the page keeps 480")
        check("rail-resize:no-choice-is-auto", near(RailResizer.EffectiveWidth(0, 216, 1200, 1.0, 176), 216), "")
        check("rail-resize:choice-applied", near(RailResizer.EffectiveWidth(300, 216, 1200, 1.0, 176), 300), "")
        check("rail-resize:choice-scales", near(RailResizer.EffectiveWidth(300, 324, 2400, 1.5, 264), 450), "design units times the interface scale")
        check("rail-resize:narrow-is-auto", near(RailResizer.EffectiveWidth(300, 216, 600, 1.0, 176), 216), "the drawer keeps the kit's width")
        check("rail-resize:unmeasured-window", near(RailResizer.EffectiveWidth(300, 216, 0, 1.0, 176), 300), "")
        check("rail-resize:small-window-is-narrower", near(RailResizer.EffectiveWidth(500, 216, 900, 1.0, 176), 420), "")
        check("rail-resize:choice-returns", near(RailResizer.EffectiveWidth(500, 216, 1600, 1.0, 176), 500), "a resize never overwrites the choice")
        ShellSettings.SetRailWidthUnits(333)
        check("rail-resize:kept", ShellSettings.RailWidthUnits() = 333, "")
        ShellSettings.SetRailWidthUnits(50)
        check("rail-resize:out-of-range-is-none", ShellSettings.RailWidthUnits() = 0, "")
        ShellSettings.SetRailWidthUnits(0)
        check("rail-resize:way-back", ShellSettings.RailWidthUnits() = 0, "")
    End Sub

End Module
