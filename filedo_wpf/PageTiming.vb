Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Threading
Imports System.Windows
Imports System.Windows.Interop
Imports System.Windows.Threading
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' Complete-frame timings of the WPF shell's destinations (SETTINGS-NAVIGATION 2.0 section 5 rule 4,
' WINDOWS-UI section 5). Run as the last step of `ui-drive run` (UiDrive.vb) on the live screen.
'
' One sample is navigation activation to presented frame: clock starts before KitWindow.Navigate
' and stops once queued Dispatcher/Win32 paint & messages drain and DwmFlush completes.
Public Module PageTiming

    Friend Const WarmBudgetMs As Double = 150
    Friend Const FirstBudgetMs As Double = 500
    Private Const Rounds As Integer = 20
    Private Const SettleCapMs As Integer = 3000

    ' Baseline destinations (SETTINGS-NAVIGATION section 5 rule 4): every distinct page builder
    ' (History, Command, OperationGuide, Settings, About) plus representative JobPageSpec variants
    ' covering all three specialized option panels (Check, Backup, Disk) and standard/duplicates jobs.
    Private ReadOnly BaselineKeys As String() = {
        "rail_job_capacity",
        "rail_job_damaged",
        "rail_job_duplicates",
        "rail_job_backup",
        "rail_job_vd_new",
        "rail_job_history",
        "rail_job_command",
        "rail_job_commands",
        "rail_job_settings",
        "rail_job_about"
    }

    Friend NotInheritable Class Verdict
        Friend ReadOnly Name As String
        Friend ReadOnly Ok As Boolean
        Friend ReadOnly Detail As String

        Friend Sub New(name As String, ok As Boolean, detail As String)
            Me.Name = name
            Me.Ok = ok
            Me.Detail = detail
        End Sub
    End Class

    Private NotInheritable Class Sample
        Friend Kind As String
        Friend Destination As String
        Friend Window As Integer
        Friend Round As Integer
        Friend FromKey As String
        Friend HandlerMs As Double
        Friend FrameMs As Double
        Friend Settled As Boolean
    End Class

    <DllImport("dwmapi.dll")>
    Private Function DwmFlush() As Integer
    End Function

    <DllImport("user32.dll")>
    Private Function GetQueueStatus(flags As UInteger) As UInteger
    End Function

    <DllImport("user32.dll")>
    Private Function RedrawWindow(hWnd As IntPtr, lprcUpdate As IntPtr, hrgnUpdate As IntPtr, flags As UInteger) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function GetGuiResources(hProcess As IntPtr, uiFlags As UInteger) As UInteger
    End Function

    Private Const QS_PAINT As UInteger = &H20
    Private Const RDW_UPDATENOW As UInteger = &H100
    Private Const RDW_ALLCHILDREN As UInteger = &H80
    Private Const GR_GDIOBJECTS As UInteger = 0
    Private Const GR_USEROBJECTS As UInteger = 1

    Friend Function Run(folder As String) As List(Of Verdict)
        If SynchronizationContext.Current Is Nothing Then
            SynchronizationContext.SetSynchronizationContext(New DispatcherSynchronizationContext(Dispatcher.CurrentDispatcher))
        End If
        Directory.CreateDirectory(folder)

        Dim verdicts As New List(Of Verdict)()
        Dim samples As New List(Of Sample)()
        Dim growth As String = ""
        Dim growthOk As Boolean = True

        Dim savedValues = ShellSettings.ValuesForTest
        Dim savedLang = ShellSettings.LanguageOverride
        Dim savedDriveReads = WpfJobPageView.DriveReadsEnabled
        Dim savedDiskProbe = DiskProbe.Enabled
        Dim savedDriveHealth = DriveHealthProbe.Enabled
        Dim savedPkg = PackagingInfo.OverrideForTest
        Dim savedReports = ShellLog.ReportsDirForTest
        Dim tempReports = Path.Combine(Path.GetTempPath(), "filedo_wpf_timing_" & Guid.NewGuid().ToString("N"))

        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Dim measuredDpi As Integer = 96
        Dim measuredDestinations As Integer = 0
        Dim totalDestinations As Integer = 0
        Dim runClock = Stopwatch.StartNew()
        Try
            Directory.CreateDirectory(tempReports)
            For Each demo In HistoryPageSpec.SyntheticDemoRows()
                File.WriteAllText(Path.Combine(tempReports, demo.FileName), demo.DemoContent, New UTF8Encoding(False))
            Next
            ShellLog.ReportsDirForTest = tempReports
            ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
            ShellSettings.LanguageOverride = "en"
            Localization.ResetShellDict()
            WpfJobPageView.DriveReadsEnabled = False
            DiskProbe.Enabled = False
            DriveHealthProbe.Enabled = False
            PackagingInfo.OverrideForTest = False

            Dim catalog = FileDoKitHost.EnsureKitSession(host, ownsHost)
            Dim winSpec = catalog.Windows(0)

            Dim allDestinations = DestinationKeys(host)
            totalDestinations = allDestinations.Count
            Dim destinations = BaselineDestinations(allDestinations)
            measuredDestinations = destinations.Count
            Console.WriteLine("page-timing: starting " & measuredDestinations.ToString(CultureInfo.InvariantCulture) &
                              " baseline destinations (of " & totalDestinations.ToString(CultureInfo.InvariantCulture) &
                              "), " & Rounds.ToString(CultureInfo.InvariantCulture) & " rounds")

            ' First visits: 20 fresh windows starting on About, visiting every other baseline page in rotated order.
            For w = 1 To Rounds
                Dim shell = OpenShell(winSpec, "rail_job_about", w, samples, measuredDpi)
                Try
                    Dim order = Rotate(destinations.Where(Function(k) k <> "rail_job_about").ToList(), w - 1)
                    Dim from = "rail_job_about"
                    For Each key In order
                        samples.Add(Visit(shell, key, from, "first", w, 1))
                        from = key
                    Next
                Finally
                    CloseShell(shell)
                End Try
                If w Mod 5 = 0 OrElse w = Rounds Then
                    Console.WriteLine("page-timing: first-visits " & w.ToString(CultureInfo.InvariantCulture) & "/" &
                                      Rounds.ToString(CultureInfo.InvariantCulture) & " (" &
                                      runClock.Elapsed.TotalSeconds.ToString("0.0", CultureInfo.InvariantCulture) & "s)")
                End If
            Next

            ' First visits of About starting from Command.
            For w = 1 To Rounds
                Dim shell = OpenShell(winSpec, "rail_job_command", Rounds + w, samples, measuredDpi)
                Try
                    samples.Add(Visit(shell, "rail_job_about", "rail_job_command", "first", Rounds + w, 1))
                Finally
                    CloseShell(shell)
                End Try
            Next
            Console.WriteLine("page-timing: about-first " & Rounds.ToString(CultureInfo.InvariantCulture) & "/" &
                              Rounds.ToString(CultureInfo.InvariantCulture) & " (" &
                              runClock.Elapsed.TotalSeconds.ToString("0.0", CultureInfo.InvariantCulture) & "s)")

            ' Warm rounds in one window: prime every baseline destination once, then run Rounds passes.
            Dim warmShell = OpenShell(winSpec, "rail_job_command", 2 * Rounds + 1, Nothing, measuredDpi)
            Try
                Dim from = "rail_job_command"
                For Each key In destinations
                    Visit(warmShell, key, from, "prime", 0, 0)
                    from = key
                Next
                Dim objectsAfterFirst As Long = 0
                For r = 1 To Rounds
                    For Each key In destinations
                        samples.Add(Visit(warmShell, key, from, "warm", 2 * Rounds + 1, r))
                        from = key
                    Next
                    If r = 1 Then objectsAfterFirst = GuiObjects()
                    If r Mod 5 = 0 OrElse r = Rounds Then
                        Console.WriteLine("page-timing: warm-rounds " & r.ToString(CultureInfo.InvariantCulture) & "/" &
                                          Rounds.ToString(CultureInfo.InvariantCulture) & " (" &
                                          runClock.Elapsed.TotalSeconds.ToString("0.0", CultureInfo.InvariantCulture) & "s)")
                    End If
                Next
                Dim objectsAfterLast = GuiObjects()
                Dim grew = objectsAfterLast - objectsAfterFirst
                growthOk = grew <= Math.Max(30L, objectsAfterFirst \ 20L)
                growth = "user+gdi objects after round 1: " & objectsAfterFirst.ToString(CultureInfo.InvariantCulture) &
                         ", after round " & Rounds.ToString(CultureInfo.InvariantCulture) & ": " &
                         objectsAfterLast.ToString(CultureInfo.InvariantCulture)
            Finally
                CloseShell(warmShell)
            End Try
        Catch ex As Exception
            ShellLog.Write("page-timing", ex)
            verdicts.Add(New Verdict("page-timing:run", False, ex.GetType().Name & " (see the shell log)"))
        Finally
            KitApp.CloseAll()
            ShellSettings.ValuesForTest = savedValues
            ShellSettings.LanguageOverride = savedLang
            Localization.ResetShellDict()
            WpfJobPageView.DriveReadsEnabled = savedDriveReads
            DiskProbe.Enabled = savedDiskProbe
            DriveHealthProbe.Enabled = savedDriveHealth
            PackagingInfo.OverrideForTest = savedPkg
            ShellLog.ReportsDirForTest = savedReports
            Try
                If Directory.Exists(tempReports) Then Directory.Delete(tempReports, True)
            Catch
            End Try
            If ownsHost Then host?.Dispose()
        End Try

        WriteSamples(Path.Combine(folder, "page-timings.csv"), samples)
        Dim summary As New StringBuilder()
        summary.AppendLine("page timings (SP-0169 S5, WPF) - activation to presented frame, milliseconds")
        For Each line In Environment_(measuredDpi, measuredDestinations, totalDestinations)
            summary.AppendLine(line)
        Next
        summary.AppendLine("budgets: warm p95 < " & Num(WarmBudgetMs) & ", first visit p95 < " & Num(FirstBudgetMs) &
                           "; nearest-rank p95 over every recorded sample")
        summary.AppendLine("kind,destination,count,p95,median,max,over-budget,handler-p95,unsettled")
        For Each bucket In samples.GroupBy(Function(s) s.Kind & "|" & s.Destination).OrderBy(Function(g) g.Key, StringComparer.Ordinal)
            Dim list = bucket.ToList()
            Dim kind = list(0).Kind
            Dim budget = If(kind = "warm", WarmBudgetMs, FirstBudgetMs)
            Dim frames = list.Select(Function(s) s.FrameMs).ToList()
            Dim p95 = NearestRank(frames, 0.95)
            Dim median = NearestRank(frames, 0.5)
            Dim max = frames.Max()
            Dim over = frames.Where(Function(v) v >= budget).Count()
            Dim unsettled = list.Where(Function(s) Not s.Settled).Count()
            Dim handlerP95 = NearestRank(list.Select(Function(s) s.HandlerMs).ToList(), 0.95)
            summary.AppendLine(String.Join(",", kind, list(0).Destination, list.Count.ToString(CultureInfo.InvariantCulture),
                                           Num(p95), Num(median), Num(max), over.ToString(CultureInfo.InvariantCulture),
                                           Num(handlerP95), unsettled.ToString(CultureInfo.InvariantCulture)))
            Dim name = "page-timing:" & kind & ":" & list(0).Destination
            Dim enough = list.Count >= Rounds
            verdicts.Add(New Verdict(name & ":p95", enough AndAlso p95 < budget,
                                     "p95 " & Num(p95) & " ms of " & list.Count.ToString(CultureInfo.InvariantCulture) &
                                     ", max " & Num(max) & ", budget " & Num(budget)))
            verdicts.Add(New Verdict(name & ":repeated", over < 2, over.ToString(CultureInfo.InvariantCulture) &
                                     " samples at or over " & Num(budget) & " ms"))
            verdicts.Add(New Verdict(name & ":settled", unsettled = 0, unsettled.ToString(CultureInfo.InvariantCulture) &
                                     " samples hit the " & SettleCapMs.ToString(CultureInfo.InvariantCulture) & " ms cap"))
        Next
        verdicts.Add(New Verdict("page-timing:warm-no-growth", growthOk AndAlso growth <> "", If(growth = "", "not measured", growth)))
        summary.AppendLine(growth)
        For Each v In verdicts.Where(Function(x) Not x.Ok)
            summary.AppendLine("FAIL " & v.Name & " - " & v.Detail)
        Next
        Try
            File.WriteAllText(Path.Combine(folder, "page-timings.txt"), summary.ToString(), New UTF8Encoding(False))
        Catch ex As Exception
            verdicts.Add(New Verdict("page-timing:summary-written", False, ex.GetType().Name))
        End Try
        Return verdicts
    End Function

    Private Function DestinationKeys(host As FileDoKitHost) As List(Of String)
        Dim tree = ShellWindowSpec.BuildNavTree(host)
        Dim keys As New List(Of String)()
        If tree.Sections IsNot Nothing Then
            For Each sec In tree.Sections
                If sec.Entries Is Nothing Then Continue For
                For Each entry In sec.Entries
                    If TypeOf entry Is PageNode AndAlso Not keys.Contains(entry.Id) Then
                        keys.Add(entry.Id)
                    End If
                Next
            Next
        End If
        Return keys
    End Function

    Private Function BaselineDestinations(allKeys As List(Of String)) As List(Of String)
        Dim available As New HashSet(Of String)(allKeys, StringComparer.Ordinal)
        Dim selected As New List(Of String)()
        For Each key In BaselineKeys
            If available.Contains(key) AndAlso Not selected.Contains(key) Then
                selected.Add(key)
            End If
        Next
        Return If(selected.Count > 0, selected, allKeys)
    End Function

    Private Function Rotate(keys As List(Of String), by As Integer) As List(Of String)
        If keys.Count = 0 Then Return keys
        Dim n = by Mod keys.Count
        Return keys.Skip(n).Concat(keys.Take(n)).ToList()
    End Function

    Private Function OpenShell(spec As WindowSpec, startKey As String, window As Integer,
                               samples As List(Of Sample), ByRef measuredDpi As Integer) As KitWindow
        ShellSettings.SetLastPage(startKey)
        Dim clock = Stopwatch.StartNew()
        Dim shell = KitApp.OpenWindow(spec, IntPtr.Zero, startKey)
        Dim handler = clock.Elapsed.TotalMilliseconds
        Dim settled = CompleteFrame(shell)
        Dim frame = clock.Elapsed.TotalMilliseconds
        Try
            Dim src = PresentationSource.FromVisual(shell)
            If src?.CompositionTarget IsNot Nothing Then
                measuredDpi = CInt(Math.Round(src.CompositionTarget.TransformToDevice.M11 * 96.0))
            End If
        Catch
        End Try
        If samples IsNot Nothing Then
            samples.Add(New Sample With {
                .Kind = "first", .Destination = "window-open", .Window = window, .Round = 1,
                .FromKey = "", .HandlerMs = handler, .FrameMs = frame, .Settled = settled
            })
        End If
        Return shell
    End Function

    Private Sub CloseShell(shell As KitWindow)
        If shell Is Nothing Then Return
        Try
            shell.Close()
        Catch
        End Try
        PumpDispatcherOnce(DispatcherPriority.Background)
    End Sub

    Private Function Visit(shell As KitWindow, key As String, from As String, kind As String, window As Integer, round As Integer) As Sample
        Dim clock = Stopwatch.StartNew()
        shell.Navigate(key)
        Dim handler = clock.Elapsed.TotalMilliseconds
        Dim settled = CompleteFrame(shell)
        Dim frame = clock.Elapsed.TotalMilliseconds
        Return New Sample With {
            .Kind = kind, .Destination = key, .Window = window, .Round = round, .FromKey = from,
            .HandlerMs = handler, .FrameMs = frame, .Settled = settled
        }
    End Function

    Private Function CompleteFrame(shell As KitWindow) As Boolean
        Dim cap = Stopwatch.StartNew()
        If shell IsNot Nothing Then
            Try
                shell.UpdateLayout()
            Catch
            End Try
        End If
        ' Drain Layout/DataBind/Render/Loaded/Input/Background work queued by Navigate or OpenWindow.
        PumpDispatcherOnce(DispatcherPriority.ContextIdle)
        If shell IsNot Nothing Then
            Try
                shell.UpdateLayout()
                Dim hwnd = New WindowInteropHelper(shell).Handle
                If hwnd <> IntPtr.Zero Then
                    RedrawWindow(hwnd, IntPtr.Zero, IntPtr.Zero, RDW_UPDATENOW Or RDW_ALLCHILDREN)
                End If
            Catch
            End Try
        End If
        ' Wait only on pending paint messages; never spin on QS_POSTMESSAGE, which WPF MediaContext keeps active.
        Dim settled = False
        Do
            PumpDispatcherOnce(DispatcherPriority.Render)
            If ((GetQueueStatus(QS_PAINT) >> 16) And &HFFFFUI) = 0UI Then
                settled = True
                Exit Do
            End If
            Thread.Sleep(1)
        Loop While cap.ElapsedMilliseconds < SettleCapMs
        Try
            DwmFlush()
        Catch
        End Try
        Return settled AndAlso cap.ElapsedMilliseconds < SettleCapMs
    End Function

    Private Sub PumpDispatcherOnce(priority As DispatcherPriority)
        Dim frame As New DispatcherFrame()
        Dispatcher.CurrentDispatcher.BeginInvoke(
            priority,
            New DispatcherOperationCallback(Function(arg)
                                                frame.Continue = False
                                                Return Nothing
                                            End Function),
            Nothing)
        Dispatcher.PushFrame(frame)
    End Sub

    Private Function GuiObjects() As Long
        Using self = Process.GetCurrentProcess()
            Return CLng(GetGuiResources(self.Handle, GR_USEROBJECTS)) + CLng(GetGuiResources(self.Handle, GR_GDIOBJECTS))
        End Using
    End Function

    Friend Function NearestRank(values As List(Of Double), fraction As Double) As Double
        If values Is Nothing OrElse values.Count = 0 Then Return 0
        Dim sorted = values.OrderBy(Function(v) v).ToList()
        Dim rank = CInt(Math.Ceiling(fraction * sorted.Count))
        Return sorted(Math.Max(1, Math.Min(sorted.Count, rank)) - 1)
    End Function

    Private Function Environment_(dpi As Integer, measuredDestinations As Integer, totalDestinations As Integer) As List(Of String)
        Dim lines As New List(Of String)()
        lines.Add("build: " & LogReport.BuildStamp())
        lines.Add("system: " & RuntimeInformation.OSDescription & " (" & RuntimeInformation.OSArchitecture.ToString() & ")")
        lines.Add("runtime: " & RuntimeInformation.FrameworkDescription & ", process " & If(Environment.Is64BitProcess, "64-bit", "32-bit"))
        lines.Add("processor: " & If(Environment.GetEnvironmentVariable("PROCESSOR_IDENTIFIER"), "unknown") & ", " &
                  Environment.ProcessorCount.ToString(CultureInfo.InvariantCulture) & " logical")
        lines.Add("language: " & ShellSettings.Language() & ", dpi: " & dpi.ToString(CultureInfo.InvariantCulture) &
                  ", interface scale: 1.0")
        lines.Add("samples: " & Rounds.ToString(CultureInfo.InvariantCulture) & " first visits and " &
                  Rounds.ToString(CultureInfo.InvariantCulture) & " warm transitions per baseline destination (" &
                  measuredDestinations.ToString(CultureInfo.InvariantCulture) & " of " &
                  totalDestinations.ToString(CultureInfo.InvariantCulture) & ")")
        Return lines
    End Function

    Private Sub WriteSamples(path As String, samples As List(Of Sample))
        Dim csv As New StringBuilder()
        csv.AppendLine("kind,destination,window,round,from,handler_ms,frame_ms,settled")
        For Each s In samples
            csv.AppendLine(String.Join(",", s.Kind, s.Destination,
                                       s.Window.ToString(CultureInfo.InvariantCulture),
                                       s.Round.ToString(CultureInfo.InvariantCulture),
                                       s.FromKey,
                                       Num(s.HandlerMs), Num(s.FrameMs), If(s.Settled, "1", "0")))
        Next
        Try
            File.WriteAllText(path, csv.ToString(), New UTF8Encoding(False))
        Catch ex As Exception
            ShellLog.Write("page-timing", ex)
        End Try
    End Sub

    Private Function Num(value As Double) As String
        Return value.ToString("0.0", CultureInfo.InvariantCulture)
    End Function

End Module
