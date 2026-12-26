Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Reflection
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Threading
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Controls
Imports System.Windows.Input
Imports System.Windows.Interop
Imports System.Windows.Media
Imports System.Windows.Media.Imaging
Imports System.Windows.Threading
Imports Microsoft.Win32
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' SP-0150: driven visual acceptance run on WPF (`filedo_win.exe --ui-drive <folder>`).
' Shows real windows on screen, exercises Settings groups & collapse focus handoff, cycles Light -> Dark -> Light
' themes on shell & dialogs, verifies state persistence across close/reopen, captures every step as PNG, checks
' the dominant rendered colour against ThemePalette, and runs PageTiming.Run at the end.
Public Module UiDrive

    Private ReadOnly Log As New StringBuilder()
    Private Failures As Integer = 0
    Private ShotFolder As String = ""
    Private LogFilePath As String = ""
    Private DwmFlushDisabled As Boolean = False
    Private PrintWindowDisabled As Boolean = False
    Private PumpTimeoutLogs As Integer = 0

    Friend DwmFlushCallForTest As Func(Of Integer) = Nothing
    Friend Const DwmFlushTimeoutMs As Integer = 1000
    Friend Const PrintWindowTimeoutMs As Integer = 3000
    Friend Const PumpRoundTimeoutMs As Integer = 2000
    Friend Const ModalDialogTimeoutMs As Integer = 15000
    Private Const MaxPumpTimeoutLogs As Integer = 3

    Private NotInheritable Class PrintCaptureState
        Public ReadOnly Hwnd As IntPtr
        Public ReadOnly Width As Integer
        Public ReadOnly Height As Integer
        Public Ok As Boolean
        ' 0 = running, 1 = completed on UI hand-off, 2 = timed out/abandoned by UI thread.
        Public Completed As Integer
        Public HBmp As IntPtr

        Public Sub New(hwnd As IntPtr, width As Integer, height As Integer)
            Me.Hwnd = hwnd
            Me.Width = width
            Me.Height = height
        End Sub
    End Class

    <StructLayout(LayoutKind.Sequential)>
    Private Structure RECT
        Public Left As Integer
        Public Top As Integer
        Public Right As Integer
        Public Bottom As Integer
    End Structure

    <DllImport("user32.dll")>
    Private Function SetForegroundWindow(hWnd As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function GetClientRect(hWnd As IntPtr, ByRef lpRect As RECT) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function PrintWindow(hWnd As IntPtr, hdcBlt As IntPtr, nFlags As UInteger) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function GetDC(hWnd As IntPtr) As IntPtr
    End Function

    <DllImport("user32.dll")>
    Private Function ReleaseDC(hWnd As IntPtr, hDC As IntPtr) As Integer
    End Function

    <DllImport("gdi32.dll")>
    Private Function CreateCompatibleDC(hdc As IntPtr) As IntPtr
    End Function

    <DllImport("gdi32.dll")>
    Private Function DeleteDC(hdc As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("gdi32.dll")>
    Private Function CreateCompatibleBitmap(hdc As IntPtr, nWidth As Integer, nHeight As Integer) As IntPtr
    End Function

    <DllImport("gdi32.dll")>
    Private Function SelectObject(hdc As IntPtr, hObject As IntPtr) As IntPtr
    End Function

    <DllImport("gdi32.dll")>
    Private Function DeleteObject(hObject As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("dwmapi.dll")>
    Private Function DwmFlush() As Integer
    End Function

    Private Const PW_CLIENTONLY As UInteger = 1
    Private Const PW_RENDERFULLCONTENT As UInteger = 2

    Public Function Run(folder As String) As Integer
        If SynchronizationContext.Current Is Nothing Then
            SynchronizationContext.SetSynchronizationContext(New DispatcherSynchronizationContext(Dispatcher.CurrentDispatcher))
        End If
        If String.IsNullOrWhiteSpace(folder) Then
            Console.WriteLine("ui-drive: FAIL (output folder required)")
            Return 1
        End If
        Log.Clear()
        Failures = 0
        DwmFlushDisabled = False
        PrintWindowDisabled = False
        PumpTimeoutLogs = 0
        Directory.CreateDirectory(folder)
        ShotFolder = folder
        LogFilePath = Path.Combine(folder, "ui-drive.log")
        Try
            File.WriteAllText(LogFilePath, "", New UTF8Encoding(False))
        Catch
        End Try
        Dim saved = SnapshotUserValues()
        Dim savedLang = ShellSettings.LanguageOverride
        Dim savedPkg = PackagingInfo.OverrideForTest
        Try
            ShellSettings.LanguageOverride = "en"
            Localization.ResetShellDict()
            PackagingInfo.OverrideForTest = False
            Drive()
        Catch ex As Exception
            Line("ui-drive: crashed: " & ex.ToString())
            Failures += 1
        Finally
            KitApp.CloseAll()
            PackagingInfo.OverrideForTest = savedPkg
            ShellSettings.LanguageOverride = savedLang
            Localization.ResetShellDict()
            RestoreUserValues(saved)
        End Try

        Dim logPath = LogFilePath
        Try
            File.WriteAllText(logPath, Log.ToString(), New UTF8Encoding(False))
        Catch
        End Try
        Console.WriteLine(logPath)
        Try
            Console.Out.Flush()
        Catch
        End Try
        Return If(Failures = 0, 0, 1)
    End Function

    Private Sub Line(text As String)
        Log.AppendLine(text)
        If Not String.IsNullOrEmpty(LogFilePath) Then
            Try
                File.AppendAllText(LogFilePath, text & Environment.NewLine, New UTF8Encoding(False))
            Catch
            End Try
        End If
        Console.WriteLine(text)
        Try
            Console.Out.Flush()
        Catch
        End Try
    End Sub

    Private Sub Check(name As String, ok As Boolean, detail As String)
        Line(If(ok, "PASS ", "FAIL ") & name & If(String.IsNullOrEmpty(detail), "", " - " & detail))
        If Not ok Then Failures += 1
    End Sub

    Private Function SnapshotUserValues() As Dictionary(Of String, Object)
        Dim values As New Dictionary(Of String, Object)()
        Try
            Using k = Registry.CurrentUser.OpenSubKey("Software\FileDO")
                If k Is Nothing Then Return values
                For Each name As String In k.GetValueNames()
                    values(name) = k.GetValue(name)
                Next
            End Using
        Catch
        End Try
        Return values
    End Function

    Private Sub RestoreUserValues(saved As Dictionary(Of String, Object))
        Try
            Using k = Registry.CurrentUser.CreateSubKey("Software\FileDO")
                If k Is Nothing Then Return
                For Each name As String In k.GetValueNames()
                    If Not saved.ContainsKey(name) Then k.DeleteValue(name, False)
                Next
                For Each pair In saved
                    k.SetValue(pair.Key, pair.Value)
                Next
            End Using
        Catch
        End Try
    End Sub

    Friend Sub ResetDwmFlushForTest()
        DwmFlushDisabled = False
        DwmFlushCallForTest = Nothing
    End Sub

    Friend Function TryDwmFlush(Optional timeoutMs As Integer = DwmFlushTimeoutMs) As Boolean
        If DwmFlushDisabled Then Return False
        Dim callFn As Func(Of Integer) = If(DwmFlushCallForTest IsNot Nothing, DwmFlushCallForTest, Function() DwmFlush())
        Dim hr = -1
        Dim done As New ManualResetEventSlim(False)
        Dim worker As New Thread(
            Sub()
                Try
                    hr = callFn.Invoke()
                Catch
                    hr = -1
                Finally
                    Try
                        done.Set()
                    Catch
                    End Try
                End Try
            End Sub) With {
            .IsBackground = True,
            .Name = "FileDO.UiDrive.DwmFlush"
        }
        worker.Start()
        If Not done.Wait(Math.Max(1, timeoutMs)) Then
            DwmFlushDisabled = True
            Line("ui-drive:diag: DwmFlush timed out after " & timeoutMs.ToString(CultureInfo.InvariantCulture) & "ms; skipping further flushes")
            Return False
        End If
        done.Dispose()
        Return hr = 0
    End Function

    Private Sub Pump(Optional rounds As Integer = 6, Optional roundTimeoutMs As Integer = PumpRoundTimeoutMs)
        Dim disp = Dispatcher.CurrentDispatcher
        If disp Is Nothing OrElse disp.HasShutdownStarted OrElse disp.HasShutdownFinished Then Return
        For i = 1 To rounds
            If disp.HasShutdownStarted OrElse disp.HasShutdownFinished Then Return
            Dim frame As New DispatcherFrame()
            Dim timedOut = False
            Dim timer As New DispatcherTimer(DispatcherPriority.Send, disp) With {
                .Interval = TimeSpan.FromMilliseconds(Math.Max(1, roundTimeoutMs))
            }
            AddHandler timer.Tick,
                Sub(s, e)
                    timedOut = True
                    timer.Stop()
                    frame.Continue = False
                End Sub
            timer.Start()
            Try
                disp.BeginInvoke(
                    DispatcherPriority.ContextIdle,
                    New DispatcherOperationCallback(Function(arg)
                                                        frame.Continue = False
                                                        Return Nothing
                                                    End Function),
                    Nothing)
                Dispatcher.PushFrame(frame)
            Finally
                timer.Stop()
            End Try
            If timedOut Then
                If PumpTimeoutLogs < MaxPumpTimeoutLogs Then
                    PumpTimeoutLogs += 1
                    Line("ui-drive:diag: Pump timed out at ContextIdle after " & roundTimeoutMs.ToString(CultureInfo.InvariantCulture) & "ms")
                End If
                Exit For
            End If
            Thread.Sleep(25)
        Next
    End Sub

    Private Sub Foreground(win As Window)
        If win Is Nothing Then Return
        ' Avoid injecting a bare VK_MENU (Alt) tap via keybd_event: on Windows it can trigger
        ' SC_KEYMENU / system-menu modal tracking during nested Dispatcher.PushFrame pumps or
        ' interfere with Alt+Shift input switching on uk-UA hosts.
        Try
            win.Activate()
            Dim hwnd = New WindowInteropHelper(win).Handle
            If hwnd <> IntPtr.Zero Then SetForegroundWindow(hwnd)
        Catch
        End Try
        win.Topmost = True
        Pump(4)
        win.UpdateLayout()
        TryDwmFlush()
        win.Topmost = False
        Pump(2)
    End Sub

    Private Sub SendKey(target As UIElement, k As Key)
        If target Is Nothing Then Return
        Dim src = PresentationSource.FromVisual(target)
        If src Is Nothing Then Return
        target.Focus()
        Keyboard.Focus(target)
        Pump(2)
        Dim args As New KeyEventArgs(Keyboard.PrimaryDevice, src, Environment.TickCount, k) With {
            .RoutedEvent = Keyboard.KeyDownEvent
        }
        target.RaiseEvent(args)
        Pump(4)
    End Sub

    Private Function TryPrintWindowBitmap(hwnd As IntPtr, w As Integer, h As Integer,
                                          Optional timeoutMs As Integer = PrintWindowTimeoutMs) As BitmapSource
        If PrintWindowDisabled OrElse hwnd = IntPtr.Zero OrElse w <= 0 OrElse h <= 0 Then Return Nothing
        Dim disp = Dispatcher.CurrentDispatcher
        If disp Is Nothing OrElse disp.HasShutdownStarted OrElse disp.HasShutdownFinished Then Return Nothing
        Dim state As New PrintCaptureState(hwnd, w, h)
        Dim frame As New DispatcherFrame()
        Dim timer As New DispatcherTimer(DispatcherPriority.Send, disp) With {
            .Interval = TimeSpan.FromMilliseconds(Math.Max(1, timeoutMs))
        }
        AddHandler timer.Tick,
            Sub(s, e)
                timer.Stop()
                frame.Continue = False
            End Sub

        Dim worker As New Thread(
            Sub()
                Dim hBmp = IntPtr.Zero
                Dim screenDc = GetDC(IntPtr.Zero)
                Dim memDc = IntPtr.Zero
                Dim prev = IntPtr.Zero
                Dim ok = False
                Try
                    If screenDc <> IntPtr.Zero Then
                        memDc = CreateCompatibleDC(screenDc)
                        If memDc <> IntPtr.Zero Then
                            hBmp = CreateCompatibleBitmap(screenDc, state.Width, state.Height)
                            If hBmp <> IntPtr.Zero Then
                                prev = SelectObject(memDc, hBmp)
                                ok = PrintWindow(state.Hwnd, memDc, PW_CLIENTONLY Or PW_RENDERFULLCONTENT)
                                If Not ok AndAlso Volatile.Read(state.Completed) = 0 Then
                                    ok = PrintWindow(state.Hwnd, memDc, PW_RENDERFULLCONTENT)
                                End If
                            End If
                        End If
                    End If
                Catch
                    ok = False
                Finally
                    If memDc <> IntPtr.Zero Then
                        If prev <> IntPtr.Zero Then SelectObject(memDc, prev)
                        DeleteDC(memDc)
                    End If
                    If screenDc <> IntPtr.Zero Then ReleaseDC(IntPtr.Zero, screenDc)
                End Try

                state.Ok = ok
                state.HBmp = hBmp
                If Interlocked.CompareExchange(state.Completed, 1, 0) <> 0 Then
                    ' UI thread timed out and abandoned ownership: free the bitmap here once PrintWindow returns.
                    If hBmp <> IntPtr.Zero Then DeleteObject(hBmp)
                    Return
                End If
                Try
                    If Not disp.HasShutdownStarted AndAlso Not disp.HasShutdownFinished Then
                        disp.BeginInvoke(DispatcherPriority.Send, New Action(Sub() frame.Continue = False))
                    End If
                Catch
                End Try
            End Sub) With {
            .IsBackground = True,
            .Name = "FileDO.UiDrive.PrintWindow"
        }

        timer.Start()
        Try
            worker.Start()
            ' Pump the UI thread while PrintWindow runs so any WM_PRINT/WM_PRINTCLIENT sent to hwnd is serviced.
            Dispatcher.PushFrame(frame)
        Finally
            timer.Stop()
        End Try

        If Interlocked.CompareExchange(state.Completed, 2, 0) = 0 Then
            PrintWindowDisabled = True
            Line("ui-drive:diag: PrintWindow timed out after " & timeoutMs.ToString(CultureInfo.InvariantCulture) & "ms; falling back to RenderTargetBitmap")
            Return Nothing
        End If

        Dim captured = state.HBmp
        state.HBmp = IntPtr.Zero
        If captured = IntPtr.Zero Then Return Nothing
        Try
            If state.Ok Then
                Dim src = Imaging.CreateBitmapSourceFromHBitmap(captured, IntPtr.Zero, Int32Rect.Empty, BitmapSizeOptions.FromEmptyOptions())
                src.Freeze()
                Return src
            End If
        Finally
            DeleteObject(captured)
        End Try
        Return Nothing
    End Function

    Private Function CaptureWindowBitmap(win As Window) As BitmapSource
        If win Is Nothing Then Return Nothing
        Foreground(win)
        Dim hwnd = New WindowInteropHelper(win).Handle
        Dim rc As New RECT()
        If hwnd <> IntPtr.Zero AndAlso GetClientRect(hwnd, rc) Then
            Dim w = rc.Right - rc.Left
            Dim h = rc.Bottom - rc.Top
            If w > 0 AndAlso h > 0 Then
                Dim captured = TryPrintWindowBitmap(hwnd, w, h)
                If captured IsNot Nothing Then Return captured
            End If
        End If
        Dim aw = If(Double.IsFinite(win.ActualWidth), win.ActualWidth, 1.0)
        Dim ah = If(Double.IsFinite(win.ActualHeight), win.ActualHeight, 1.0)
        Dim pw = Math.Max(1, CInt(Math.Ceiling(aw)))
        Dim ph = Math.Max(1, CInt(Math.Ceiling(ah)))
        Dim rtb As New RenderTargetBitmap(pw, ph, 96.0, 96.0, PixelFormats.Pbgra32)
        rtb.Render(win)
        rtb.Freeze()
        Return rtb
    End Function

    Private Sub ShotAndCheck(win As Window, name As String, isDark As Boolean)
        Dim pathOut = Path.Combine(ShotFolder, name & ".png")
        Try
            Dim src = CaptureWindowBitmap(win)
            If src Is Nothing Then
                Check("ui-drive:shot:" & name, False, "null bitmap")
                Check("ui-drive:colour:" & name, False, "missing shot")
                Return
            End If
            Dim enc As New PngBitmapEncoder()
            enc.Frames.Add(BitmapFrame.Create(src))
            Using fs As New FileStream(pathOut, FileMode.Create, FileAccess.Write, FileShare.None)
                enc.Save(fs)
            End Using
            Line("shot " & name & ".png")

            Dim conv As BitmapSource = src
            If conv.Format <> PixelFormats.Bgra32 AndAlso conv.Format <> PixelFormats.Pbgra32 Then
                conv = New FormatConvertedBitmap(src, PixelFormats.Bgra32, Nothing, 0)
            End If
            Dim w = conv.PixelWidth
            Dim h = conv.PixelHeight
            Dim stride = w * 4
            Dim pixels(stride * h - 1) As Byte
            conv.CopyPixels(pixels, stride, 0)
            Dim counts As New Dictionary(Of Integer, Integer)()
            For y = 0 To h - 1 Step 3
                Dim rowOff = y * stride
                For x = 0 To w - 1 Step 3
                    Dim idx = rowOff + x * 4
                    Dim b = pixels(idx)
                    Dim g = pixels(idx + 1)
                    Dim r = pixels(idx + 2)
                    Dim rgb = (CInt(r) << 16) Or (CInt(g) << 8) Or CInt(b)
                    Dim n = 0
                    counts.TryGetValue(rgb, n)
                    counts(rgb) = n + 1
                Next
            Next
            Dim bestRgb = 0, bestCount = -1
            For Each pair In counts
                If pair.Value > bestCount Then
                    bestCount = pair.Value
                    bestRgb = pair.Key
                End If
            Next
            Dim br = CByte((bestRgb >> 16) And &HFF)
            Dim bg = CByte((bestRgb >> 8) And &HFF)
            Dim bb = CByte(bestRgb And &HFF)
            Check("ui-drive:colour:" & name,
                  ThemePalette.MatchesDominantThemeRgb(br, bg, bb, isDark),
                  "#" & bestRgb.ToString("X6") & " on " & If(isDark, "dark", "light"))
        Catch ex As Exception
            Check("ui-drive:shot:" & name, False, ex.GetType().Name)
        End Try
    End Sub

    Private Function FindDescendants(Of T As DependencyObject)(root As DependencyObject) As List(Of T)
        Dim out As New List(Of T)()
        If root Is Nothing Then Return out
        Dim n = VisualTreeHelper.GetChildrenCount(root)
        For i = 0 To n - 1
            Dim child = VisualTreeHelper.GetChild(root, i)
            Dim typed = TryCast(child, T)
            If typed IsNot Nothing Then out.Add(typed)
            out.AddRange(FindDescendants(Of T)(child))
        Next
        Return out
    End Function

    Private Function FindByAutomationId(root As DependencyObject, automationId As String) As FrameworkElement
        If root Is Nothing Then Return Nothing
        Dim n = VisualTreeHelper.GetChildrenCount(root)
        For i = 0 To n - 1
            Dim child = VisualTreeHelper.GetChild(root, i)
            Dim fe = TryCast(child, FrameworkElement)
            If fe IsNot Nothing AndAlso String.Equals(AutomationProperties.GetAutomationId(fe), automationId, StringComparison.Ordinal) Then
                Return fe
            End If
            Dim nested = FindByAutomationId(child, automationId)
            If nested IsNot Nothing Then Return nested
        Next
        Return Nothing
    End Function

    Private Function FindAncestorScrollViewer(el As DependencyObject) As ScrollViewer
        Dim cur = el
        While cur IsNot Nothing
            Dim sv = TryCast(cur, ScrollViewer)
            If sv IsNot Nothing Then Return sv
            cur = VisualTreeHelper.GetParent(cur)
        End While
        Return Nothing
    End Function

    Private Function FindGroupBlocks(root As DependencyObject) As List(Of FrameworkElement)
        Dim out As New List(Of FrameworkElement)()
        For Each fe In FindDescendants(Of FrameworkElement)(root)
            If fe.GetType().FullName = "Sza.UiKit.Rows.GroupBlock" Then out.Add(fe)
        Next
        Return out
    End Function

    Private Function GroupModelOf(grp As FrameworkElement) As Object
        If grp Is Nothing Then Return Nothing
        Return grp.GetType().GetProperty("Model", BindingFlags.Instance Or BindingFlags.Public Or BindingFlags.NonPublic)?.GetValue(grp)
    End Function

    Private Function GroupIdOf(grp As FrameworkElement) As String
        Dim m = GroupModelOf(grp)
        If m Is Nothing Then Return ""
        Return If(TryCast(m.GetType().GetProperty("Id")?.GetValue(m), String), "")
    End Function

    Private Function GroupIsOpenOf(grp As FrameworkElement) As Boolean
        Dim m = GroupModelOf(grp)
        If m Is Nothing Then Return False
        Dim v = m.GetType().GetProperty("IsOpen")?.GetValue(m)
        Return TypeOf v Is Boolean AndAlso DirectCast(v, Boolean)
    End Function

    Private Sub SetGroupIsOpenOf(grp As FrameworkElement, open As Boolean)
        Dim m = GroupModelOf(grp)
        If m Is Nothing Then Return
        m.GetType().GetProperty("IsOpen")?.SetValue(m, open)
    End Sub

    Private Function GroupRowCountOf(grp As FrameworkElement) As Integer
        Dim m = GroupModelOf(grp)
        If m Is Nothing Then Return 0
        Dim rows = TryCast(m.GetType().GetProperty("Rows")?.GetValue(m), System.Collections.ICollection)
        Return If(rows Is Nothing, 0, rows.Count)
    End Function

    Private Function GroupHeaderElement(grp As FrameworkElement) As UIElement
        If grp Is Nothing Then Return Nothing
        Dim f = grp.GetType().GetField("_headerBand", BindingFlags.Instance Or BindingFlags.NonPublic Or BindingFlags.Public)
        Dim v = TryCast(f?.GetValue(grp), UIElement)
        If v IsNot Nothing Then Return v
        Return FindDescendants(Of Button)(grp).FirstOrDefault()
    End Function

    Private Sub DriveModalDialog(owner As Window, spec As DialogSpec, onShown As Action(Of Window))
        Dim handled = False
        Dim timer As New DispatcherTimer(DispatcherPriority.Background, Dispatcher.CurrentDispatcher) With {
            .Interval = TimeSpan.FromMilliseconds(120)
        }
        AddHandler timer.Tick,
            Sub(s, e)
                If handled Then Return
                Dim win = Application.Current?.Windows.OfType(Of Window)().
                    FirstOrDefault(Function(w) w IsNot owner AndAlso w.Owner Is owner AndAlso w.IsVisible)
                If win Is Nothing Then Return
                handled = True
                timer.Stop()
                Try
                    onShown(win)
                Finally
                    Try
                        win.Close()
                    Catch
                    End Try
                End Try
            End Sub
        timer.Start()
        Dim deadline = Stopwatch.StartNew()
        Dim t = KitDialogs.ShowAsync(owner, spec)
        While Not t.IsCompleted AndAlso deadline.ElapsedMilliseconds < ModalDialogTimeoutMs
            Pump(2)
        End While
        timer.Stop()
        If Not t.IsCompleted Then
            Line("ui-drive:diag: modal dialog timed out after " & ModalDialogTimeoutMs.ToString(CultureInfo.InvariantCulture) & "ms")
            Try
                Dim stray = Application.Current?.Windows.OfType(Of Window)().
                    FirstOrDefault(Function(w) w IsNot owner AndAlso w.Owner Is owner)
                stray?.Close()
            Catch
            End Try
        End If
    End Sub

    Private Sub Drive()
        ShellSettings.SetThemeChoice("light")
        ShellSettings.SetLanguage("en")
        ShellSettings.SetSettingsGroupExpanded("appearance", True)
        ShellSettings.SetSettingsGroupExpanded("history", True)

        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Try
            Dim catalog = FileDoKitHost.EnsureKitSession(host, ownsHost)
            Dim winSpec = catalog.Windows(0)

            ' 1) Main shell, shown on screen, in light theme.
            Dim shell = KitApp.OpenWindow(winSpec, IntPtr.Zero, "rail_job_command")
            Pump(6)
            Check("ui-drive:shell-shown", shell.IsVisible AndAlso shell.CurrentPageId = "rail_job_command",
                  "page=" & If(shell.CurrentPageId, "none"))
            ShotAndCheck(shell, "01-shell-light", False)

            ' 2) Settings page: independent groups, native editors.
            shell.Navigate("rail_job_settings")
            Pump(6)
            Dim groups = FindGroupBlocks(shell)
            Check("ui-drive:settings-groups", groups.Count >= 4, groups.Count.ToString(CultureInfo.InvariantCulture) & " groups")
            Dim appearance = groups.First(Function(g) GroupIdOf(g) = "appearance")
            Dim historyGroup = groups.First(Function(g) GroupIdOf(g) = "history")
            Check("ui-drive:settings-revealed", GroupIsOpenOf(appearance) AndAlso GroupRowCountOf(appearance) > 0, "")
            ShotAndCheck(shell, "02-settings-light", False)

            ' 3) Collapse hands focus back to the header when it held a descendant (WINDOWS-UI 3.2).
            Dim themeCombo = FindDescendants(Of ComboBox)(appearance).FirstOrDefault()
            Dim themeRowEl = If(DirectCast(themeCombo, FrameworkElement), FindByAutomationId(appearance, "setting:theme"))
            If themeRowEl IsNot Nothing Then
                Foreground(shell)
                themeRowEl.Focus()
                Keyboard.Focus(themeRowEl)
                Pump(3)
            End If
            Dim appHeader = GroupHeaderElement(appearance)
            If appHeader IsNot Nothing Then
                Dim miClick = appearance.GetType().GetMethod("OnHeaderClick", BindingFlags.Instance Or BindingFlags.NonPublic Or BindingFlags.Public)
                If miClick IsNot Nothing Then
                    Dim prms = miClick.GetParameters()
                    If prms.Length = 2 Then
                        miClick.Invoke(appearance, New Object() {appHeader, New MouseButtonEventArgs(Mouse.PrimaryDevice, Environment.TickCount, MouseButton.Left) With {.RoutedEvent = UIElement.MouseLeftButtonUpEvent}})
                    Else
                        miClick.Invoke(appearance, Nothing)
                    End If
                Else
                    SetGroupIsOpenOf(appearance, False)
                End If
                Pump(3)
            Else
                SetGroupIsOpenOf(appearance, False)
                Pump(3)
            End If
            Dim headerFocused = appHeader IsNot Nothing AndAlso (appHeader.IsFocused OrElse appHeader.IsKeyboardFocusWithin)
            Check("ui-drive:collapse-focus-handoff", (Not GroupIsOpenOf(appearance)) AndAlso headerFocused,
                  "open=" & GroupIsOpenOf(appearance).ToString() & ", headerFocused=" & headerFocused.ToString())
            Check("ui-drive:collapse-hides-children", (Not GroupIsOpenOf(appearance)) AndAlso (themeCombo Is Nothing OrElse Not themeCombo.IsVisible), "")
            If appHeader IsNot Nothing Then SendKey(appHeader, Key.Space) Else SetGroupIsOpenOf(appearance, True)
            Pump(3)

            ' 4) Keyboard activation of a group header with Space.
            Dim expandedBefore = GroupIsOpenOf(historyGroup)
            Dim histHeader = GroupHeaderElement(historyGroup)
            Foreground(shell)
            If histHeader IsNot Nothing Then
                histHeader.Focus()
                Keyboard.Focus(histHeader)
                Pump(3)
            End If
            Check("ui-drive:group-header-focused", histHeader IsNot Nothing AndAlso (histHeader.IsFocused OrElse histHeader.IsKeyboardFocusWithin), "")
            SendKey(histHeader, Key.Space)
            Check("ui-drive:group-keyboard-toggle", GroupIsOpenOf(historyGroup) <> expandedBefore,
                  "was " & expandedBefore.ToString() & ", now " & GroupIsOpenOf(historyGroup).ToString())
            SendKey(histHeader, Key.Space)
            Check("ui-drive:group-keyboard-back", GroupIsOpenOf(historyGroup) = expandedBefore, "")

            ' 5) Live theme cycle: light -> dark -> light (APP-STYLE section 2).
            ShellSettings.SetThemeChoice("dark")
            host.NotifyThemeChanged()
            Pump(6)
            ShotAndCheck(shell, "03-settings-dark", True)
            ' Read the box that is on screen now: the one found before the collapse leaves the tree, and a
            ' detached box keeps the brush of the old theme.
            Dim liveAppearance = FindGroupBlocks(shell).FirstOrDefault(Function(g) GroupIdOf(g) = "appearance")
            Dim liveCombo = If(liveAppearance Is Nothing, Nothing, FindDescendants(Of ComboBox)(liveAppearance).FirstOrDefault())
            Check("ui-drive:combo-follows-theme",
                  ThemePalette.BrushMatchesRole(shell.Background, True, "SurfaceWindow", "SurfaceRaised") AndAlso
                  (themeCombo Is Nothing OrElse (liveCombo IsNot Nothing AndAlso
                   ThemePalette.BrushMatchesRole(liveCombo.Background, True, "Control", "SurfaceRaised", "SurfaceWindow"))),
                  "shell=" & ThemePalette.DescribeBrush(shell.Background) &
                  ", combo=" & If(liveCombo Is Nothing, "n/a", ThemePalette.DescribeBrush(liveCombo.Background)) &
                  ", replaced=" & (liveCombo IsNot themeCombo).ToString() &
                  ", visible=" & (liveCombo IsNot Nothing AndAlso liveCombo.IsVisible).ToString())
            ShellSettings.SetThemeChoice("light")
            host.NotifyThemeChanged()
            Pump(6)
            ShotAndCheck(shell, "04-settings-light-again", False)

            ' 6) Small editing dialog: live theme while open, reopened in dark theme (WINDOWS-UI 6.2).
            Dim dict = Localization.GetDict("en")
            Dim dlgSpec1 = DiskSmallDialogs.BuildNameDialog(dict, "C:\work\photos.fdd", "photos", Nothing)
            Dim dlg1Seen = False
            DriveModalDialog(shell, dlgSpec1,
                Sub(dlgWin1)
                    dlg1Seen = True
                    Pump(4)
                    ShotAndCheck(dlgWin1, "05-dialog-light", False)
                    ShellSettings.SetThemeChoice("dark")
                    host.NotifyThemeChanged()
                    Pump(6)
                    ShotAndCheck(dlgWin1, "06-dialog-dark-open", True)
                    Check("ui-drive:dialog-follows-theme",
                          ThemePalette.BrushMatchesRole(dlgWin1.Background, True, "SurfaceWindow", "SurfaceRaised"),
                          ThemePalette.DescribeBrush(dlgWin1.Background))
                End Sub)
            Check("ui-drive:dialog-shown", dlg1Seen, "")

            Dim dlgSpec2 = DiskSmallDialogs.BuildNameDialog(dict, "C:\work\photos.fdd", "photos", Nothing)
            DriveModalDialog(shell, dlgSpec2,
                Sub(dlgWin2)
                    Pump(4)
                    ShotAndCheck(dlgWin2, "07-dialog-reopened-dark", True)
                    Check("ui-drive:dialog-reopened-themed",
                          ThemePalette.BrushMatchesRole(dlgWin2.Background, True, "SurfaceWindow", "SurfaceRaised"),
                          ThemePalette.DescribeBrush(dlgWin2.Background))
                End Sub)
            ShellSettings.SetThemeChoice("light")
            host.NotifyThemeChanged()
            Pump(4)

            ' 6b) Destructive confirmation dialog on screen in both themes.
            Dim destSpec = DestructiveDialogs.CleanTestFiles(dict, "D:\Test")
            Dim destSeen = False
            DriveModalDialog(shell, destSpec,
                Sub(destWin)
                    destSeen = True
                    Pump(4)
                    ShotAndCheck(destWin, "05b-destructive-light", False)
                    ShellSettings.SetThemeChoice("dark")
                    host.NotifyThemeChanged()
                    Pump(6)
                    ShotAndCheck(destWin, "05c-destructive-dark", True)
                    ShellSettings.SetThemeChoice("light")
                    host.NotifyThemeChanged()
                    Pump(4)
                End Sub)
            Check("ui-drive:destructive-shown", destSeen, "")

            ' 7) Close persists the page, expanded groups, and scroll offset (WINDOWS-UI 3.3).
            shell.Navigate("rail_job_settings")
            Pump(4)
            Dim scroll = FindAncestorScrollViewer(appearance)
            If scroll IsNot Nothing Then
                scroll.ScrollToVerticalOffset(160)
                Pump(3)
            End If
            Dim appearanceBeforeClose = GroupIsOpenOf(appearance)
            shell.Close()
            Pump(6)
            Check("ui-drive:last-page-saved", ShellSettings.LastPage() = "rail_job_settings", ShellSettings.LastPage())

            ' 8) Fresh shell restores the page, expanded groups, and scroll position.
            Dim fresh = KitApp.OpenWindow(winSpec, IntPtr.Zero, Nothing)
            Pump(6)
            Check("ui-drive:reopen-last-page", fresh.CurrentPageId = "rail_job_settings", If(fresh.CurrentPageId, "none"))
            Dim freshGroups = FindGroupBlocks(fresh)
            Dim freshAppearance = freshGroups.FirstOrDefault(Function(g) GroupIdOf(g) = "appearance")
            Check("ui-drive:reopen-group-state",
                  freshAppearance IsNot Nothing AndAlso GroupIsOpenOf(freshAppearance) = appearanceBeforeClose,
                  "was " & appearanceBeforeClose.ToString() & ", reopened " & If(freshAppearance Is Nothing, "missing", GroupIsOpenOf(freshAppearance).ToString()))
            Dim freshScroll = FindAncestorScrollViewer(freshAppearance)
            Pump(4)
            Check("ui-drive:reopen-viewport", freshScroll IsNot Nothing AndAlso freshScroll.VerticalOffset > 0,
                  "offset=" & If(freshScroll Is Nothing, "n/a", freshScroll.VerticalOffset.ToString("0.0", CultureInfo.InvariantCulture)))
            ShotAndCheck(fresh, "08-shell-reopened-light", False)
            fresh.Close()
            Pump(4)
        Finally
            If ownsHost Then host?.Dispose()
        End Try

        ' 9) Complete-frame page timings (SETTINGS-NAVIGATION section 5).
        For Each v In PageTiming.Run(ShotFolder)
            Check(v.Name, v.Ok, v.Detail)
        Next
    End Sub

End Module
