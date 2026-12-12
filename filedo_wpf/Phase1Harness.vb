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
        Dim savedStartupPath = StartupRegistration.RunPathOverride
        Dim scratchId = Guid.NewGuid().ToString("N")
        Dim scratchRegKey = "Software\FileDO_WpfTest_" & scratchId
        Dim scratchCtxRoot = "Software\FileDO_WpfCtxTest_" & scratchId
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

            ' Verify all 5 groups + 40 entries (matching RailRow.All 45 rows) have valid glyphs.
            Dim tree = ShellWindowSpec.BuildNavTree(host)
            Dim entries = New List(Of NavEntry)()
            For Each sec In tree.Sections
                If sec.Entries IsNot Nothing Then entries.AddRange(sec.Entries)
            Next
            Dim badNavGlyphs = entries.Where(Function(e) gc.Find(e.Glyph) Is Nothing).Select(Function(e) e.Id & ":" & e.Glyph).ToList()
            check("nav:tree-5-groups-40-entries", tree.Sections.Length = 6 AndAlso entries.Count = 40 AndAlso badNavGlyphs.Count = 0,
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
            Dim ctxApplyOk = ExplorerContextMenu.Apply(True, {"file_info", "folder_backup"}, ctxMsg)
            Dim ctxHasKeys As Boolean = False
            Using k = Registry.CurrentUser.OpenSubKey(scratchCtxRoot & "\Classes\" & ExplorerContextMenu.FileGroupRelPath & "\shell\70Info\command")
                ctxHasKeys = k IsNot Nothing
            End Using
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
                             ctxApplyOk AndAlso ctxHasKeys AndAlso ctxRemoveOk AndAlso ctxRemoved
            check("settings:registry-roundtrip", settingsOk,
                  $"theme={ShellSettings.ThemeChoice()}, lang={ShellSettings.Language()}, startup={startupOk}, ctxWrite={ctxHasKeys}, ctxClean={ctxRemoved}")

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
                    Dim renderedHistory = PageRenderer.RenderPage(winSpec, "rail_job_history", sceneHistory, host)
                    check($"probe:history:{lang}:{themeName}", fHistory.Count = 0 AndAlso renderedHistory.Image.PixelWidth > 0,
                          If(fHistory.Count = 0, $"0 faults, {renderedHistory.Image.PixelWidth}x{renderedHistory.Image.PixelHeight}",
                             String.Join(" | ", fHistory.Select(Function(x) x.ToString()))))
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
