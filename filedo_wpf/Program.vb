Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Interop
Imports System.Windows.Threading
Imports Sza.ActivationKit
Imports Sza.DiagnosticsKit
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' Entry point for filedo_wpf.exe: developer tooling, open verb, Explorer context-op launch,
' single-instance hand-over, startup modes, AppHost + TrayIcon + CommandListener lifecycle,
' and global unhandled exception handling (zero WinForms, zero System.Drawing).
Public Module Program

    <DllImport("user32.dll")>
    Private Function SetForegroundWindow(hWnd As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function ShowWindowAsync(hWnd As IntPtr, nCmdShow As Integer) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function IsIconic(hWnd As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function IsHungAppWindow(hWnd As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function GetForegroundWindow() As IntPtr
    End Function

    Private Const SW_RESTORE As Integer = 9
    Private Const InstanceMutexName As String = "Local\FileDO.Shell"
    Private Const HandOverWaitMs As Integer = 5000

    Private instanceLock As SingleInstanceLock

    Private NotInheritable Class ToolingSpec
        Public ReadOnly Verb As String
        Public ReadOnly Legacy As String
        Public ReadOnly TakesFolder As Boolean
        Public ReadOnly Handler As Func(Of String, Integer)

        Public Sub New(verb As String, legacy As String, takesFolder As Boolean, handler As Func(Of String, Integer))
            Me.Verb = verb
            Me.Legacy = legacy
            Me.TakesFolder = takesFolder
            Me.Handler = handler
        End Sub
    End Class

    Private NotInheritable Class ToolingCall
        Public ReadOnly Spec As ToolingSpec
        Public ReadOnly Folder As String
        Public ReadOnly Problem As String
        Public ReadOnly IsVerb As Boolean

        Public Sub New(spec As ToolingSpec, folder As String, problem As String, Optional isVerb As Boolean = False)
            Me.Spec = spec
            Me.Folder = folder
            Me.Problem = problem
            Me.IsVerb = isVerb
        End Sub

        Public Function Run() As Integer
            If Problem IsNot Nothing Then
                Console.Error.WriteLine(Problem)
                Return 10
            End If
            If IsVerb AndAlso Spec.TakesFolder AndAlso Not Directory.Exists(Folder) Then
                Console.Error.WriteLine(Folder & " does not exist; create it first.")
                Return 11
            End If
            Return Spec.Handler.Invoke(Folder)
        End Function
    End Class

    Private ReadOnly Tooling As ToolingSpec() = {
        New ToolingSpec("menu-icons write", "--write-menu-icons", True, AddressOf RunWriteMenuIcons),
        New ToolingSpec("ui-drive run", "--ui-drive", True, AddressOf UiDrive.Run),
        New ToolingSpec("screens capture", "--capture-screens", True, AddressOf Capture.Run),
        New ToolingSpec("ui-showcase capture", "--capture-ui-showcase", True, AddressOf Showcase.Run),
        New ToolingSpec("help-pages build", "--build-help", True, AddressOf HelpPages.Build),
        New ToolingSpec("selftest run", "--selftest", False, AddressOf SelfTest.Run)
    }

    Private Function ToolingCallOf(argv As String()) As ToolingCall
        If argv Is Nothing Then Return Nothing
        For Each spec As ToolingSpec In Tooling
            Dim words = spec.Verb.Split(" "c)
            If argv.Length < words.Length + 1 Then Continue For
            Dim named = True
            For i = 0 To words.Length - 1
                If Not String.Equals(argv(i + 1), words(i), StringComparison.OrdinalIgnoreCase) Then named = False
            Next
            If named Then Return VerbCall(spec, argv, words.Length + 1)
        Next
        For Each spec As ToolingSpec In Tooling
            Dim legacyAt = Array.IndexOf(argv, spec.Legacy)
            If legacyAt >= 0 Then
                Dim folder As String = Nothing
                ' "--selftest colour-lab" hands the group name to the self-test.
                If (spec.TakesFolder OrElse spec.Legacy = "--selftest") AndAlso legacyAt + 1 < argv.Length Then folder = argv(legacyAt + 1)
                Return New ToolingCall(spec, folder, Nothing)
            End If
        Next
        Return Nothing
    End Function

    Private Function VerbCall(spec As ToolingSpec, argv As String(), first As Integer) As ToolingCall
        If Not spec.TakesFolder Then
            If argv.Length = first Then Return New ToolingCall(spec, Nothing, Nothing, True)
            Return New ToolingCall(spec, Nothing, spec.Verb & " takes no option; remove " & argv(first), True)
        End If
        If argv.Length = first + 2 AndAlso String.Equals(argv(first), "--out", StringComparison.OrdinalIgnoreCase) AndAlso argv(first + 1).Length > 0 Then
            Return New ToolingCall(spec, argv(first + 1), Nothing, True)
        End If
        If argv.Length = first + 1 AndAlso argv(first).StartsWith("--out=", StringComparison.OrdinalIgnoreCase) AndAlso argv(first).Length > 6 Then
            Return New ToolingCall(spec, argv(first).Substring(6), Nothing, True)
        End If
        Return New ToolingCall(spec, Nothing, spec.Verb & " needs --out <folder>", True)
    End Function

    Public Function RunToolingForTest(argv As String()) As Integer
        Dim call_ = ToolingCallOf(argv)
        If call_ Is Nothing Then Return -1
        Return call_.Run()
    End Function

    Private Function RunWriteMenuIcons(folder As String) As Integer
        Dim code = 1
        Try
            If folder IsNot Nothing AndAlso GlyphProvenance.Problems().Count = 0 Then
                For Each written In MenuIcons.WriteAll(folder)
                    Console.WriteLine(written)
                Next
                code = 0
            End If
        Catch ex As Exception
            ShellLog.Write("write-menu-icons", ex)
        End Try
        Return code
    End Function

    Private NotInheritable Class OpenCall
        Public ReadOnly TargetPath As String
        Public ReadOnly Mode As DiskRoute.StartMode
        Public ReadOnly ExitCode As Integer
        Public ReadOnly Message As String

        Public Sub New(targetPath As String, mode As DiskRoute.StartMode, exitCode As Integer, message As String)
            Me.TargetPath = targetPath
            Me.Mode = mode
            Me.ExitCode = exitCode
            Me.Message = message
        End Sub
    End Class

    Private Function OpenCallOf(argv As String()) As OpenCall
        If argv Is Nothing OrElse argv.Length < 2 Then Return Nothing
        If Not String.Equals(argv(1), "open", StringComparison.OrdinalIgnoreCase) Then Return Nothing

        Dim pathVal As String = Nothing
        Dim modeVal As String = Nothing
        Dim seenPath = False
        Dim seenMode = False
        Dim i = 2
        While i < argv.Length
            Dim a = If(argv(i), "")
            If a = "--" Then
                If i + 1 < argv.Length Then Return New OpenCall(Nothing, DiskRoute.StartMode.None, 10, "open takes no bare value; use --path <file>")
                Exit While
            End If
            If Not a.StartsWith("--", StringComparison.Ordinal) OrElse a.Length = 2 Then
                Return New OpenCall(Nothing, DiskRoute.StartMode.None, 10, "open takes --path <file>; remove " & a)
            End If
            Dim body = a.Substring(2)
            Dim eq = body.IndexOf("="c)
            Dim name = If(eq >= 0, body.Substring(0, eq), body)
            Dim hasValue = eq >= 0
            Dim value = If(hasValue, body.Substring(eq + 1), "")
            If String.Equals(name, "path", StringComparison.OrdinalIgnoreCase) Then
                If seenPath Then Return New OpenCall(Nothing, DiskRoute.StartMode.None, 10, "--path is given twice")
                seenPath = True
                If Not hasValue Then
                    If i + 1 >= argv.Length Then Return New OpenCall(Nothing, DiskRoute.StartMode.None, 10, "--path needs a file")
                    i += 1
                    value = If(argv(i), "")
                End If
                If String.IsNullOrWhiteSpace(value) Then Return New OpenCall(Nothing, DiskRoute.StartMode.None, 10, "--path needs a file")
                pathVal = value
            ElseIf String.Equals(name, "mode", StringComparison.OrdinalIgnoreCase) Then
                If seenMode Then Return New OpenCall(Nothing, DiskRoute.StartMode.None, 10, "--mode is given twice")
                seenMode = True
                If Not hasValue Then
                    If i + 1 >= argv.Length Then Return New OpenCall(Nothing, DiskRoute.StartMode.None, 10, "--mode needs one of mount, mount-ro, unmount, info, verify, compact, password, seal, export")
                    i += 1
                    value = If(argv(i), "")
                End If
                If value <> "mount" AndAlso value <> "mount-ro" AndAlso value <> "unmount" AndAlso value <> "info" AndAlso value <> "verify" AndAlso
                   value <> "compact" AndAlso value <> "password" AndAlso value <> "seal" AndAlso value <> "export" Then
                    Return New OpenCall(Nothing, DiskRoute.StartMode.None, 10, "--mode takes one of mount, mount-ro, unmount, info, verify, compact, password, seal, export")
                End If
                modeVal = value
            Else
                Return New OpenCall(Nothing, DiskRoute.StartMode.None, 10, "--" & name & " is not an option of open")
            End If
            i += 1
        End While

        If Not seenPath OrElse String.IsNullOrWhiteSpace(pathVal) Then
            Return New OpenCall(Nothing, DiskRoute.StartMode.None, 10, "open needs --path <file>")
        End If
        Dim fullPath As String
        Try
            fullPath = Path.GetFullPath(pathVal)
        Catch
            Return New OpenCall(Nothing, DiskRoute.StartMode.None, 10, "open needs a valid file path")
        End Try
        If Not File.Exists(fullPath) Then
            Return New OpenCall(Nothing, DiskRoute.StartMode.None, 11, fullPath & " does not exist.")
        End If
        Dim startMode = DiskRoute.StartMode.Mount
        If modeVal = "mount-ro" Then
            startMode = DiskRoute.StartMode.MountReadOnly
        ElseIf modeVal = "unmount" Then
            startMode = DiskRoute.StartMode.Unmount
        ElseIf modeVal = "info" Then
            startMode = DiskRoute.StartMode.Info
        ElseIf modeVal = "verify" Then
            startMode = DiskRoute.StartMode.Verify
        ElseIf modeVal = "compact" Then
            startMode = DiskRoute.StartMode.Compact
        ElseIf modeVal = "password" Then
            startMode = DiskRoute.StartMode.ChangePassword
        ElseIf modeVal = "seal" Then
            startMode = DiskRoute.StartMode.Seal
        ElseIf modeVal = "export" Then
            startMode = DiskRoute.StartMode.Export
        End If
        Return New OpenCall(fullPath, startMode, 0, Nothing)
    End Function

    Public Function ParseOpenForTest(argv As String(), ByRef target As String, ByRef mode As DiskRoute.StartMode) As Integer
        target = Nothing
        mode = DiskRoute.StartMode.None
        Dim call_ = OpenCallOf(argv)
        If call_ Is Nothing Then Return -1
        target = call_.TargetPath
        mode = call_.Mode
        Return call_.ExitCode
    End Function

    Public Function ParseContextOpForTest(argv As String(), ByRef op As String, ByRef target As String,
                                         ByRef jobKey As String, ByRef autoRun As Boolean) As Integer
        op = Nothing
        target = Nothing
        jobKey = Nothing
        autoRun = False
        Dim call_ = ExplorerContextMenu.ParseLaunch(argv)
        If call_ Is Nothing Then Return -1
        op = call_.Op
        target = call_.TargetPath
        jobKey = call_.GuiJobKey
        autoRun = call_.AutoRun
        Return call_.ExitCode
    End Function

    <STAThread>
    Public Function Main(args As String()) As Integer
        Try
            Console.OutputEncoding = New System.Text.UTF8Encoding(False)
        Catch
        End Try

        Dim argList = If(args, Array.Empty(Of String)())
        For i = 0 To argList.Length - 1
            Dim a = If(argList(i), "")
            If String.Equals(a, "--verify-phase1", StringComparison.OrdinalIgnoreCase) Then
                Return Phase1Harness.RunVerify()
            End If
            If String.Equals(a, "--verify-phase2", StringComparison.OrdinalIgnoreCase) Then
                Return Phase2Harness.RunVerify()
            End If
            If String.Equals(a, "--verify-phase3", StringComparison.OrdinalIgnoreCase) Then
                Return Phase3Harness.RunVerify()
            End If
            If String.Equals(a, "--verify-phase4", StringComparison.OrdinalIgnoreCase) Then
                Return Phase4Harness.RunVerify()
            End If
            If String.Equals(a, "--capture-phase1", StringComparison.OrdinalIgnoreCase) Then
                Dim outDir = If(i + 1 < argList.Length, argList(i + 1), "")
                Return Phase1Harness.RunCapture(outDir)
            End If
            If String.Equals(a, "--bench-pages", StringComparison.OrdinalIgnoreCase) Then
                Dim outDir = If(i + 1 < argList.Length, argList(i + 1), "")
                Return Phase1Harness.RunBenchPages(outDir)
            End If
        Next

        Dim argv = Environment.GetCommandLineArgs()
        If argv Is Nothing OrElse argv.Length = 0 Then
            argv = New String() {"filedo_wpf.exe"}.Concat(argList).ToArray()
        End If

        ' The window thread's context, set before anything can install a plain one: the SystemEvents subscription of
        ' FileDoKitHost would otherwise leave a context that posts to the thread pool, and a kit list built before the
        ' dispatcher loop would then apply its rows off the window thread ("Could not load the list").
        System.Threading.SynchronizationContext.SetSynchronizationContext(
            New DispatcherSynchronizationContext(Dispatcher.CurrentDispatcher))

        Dim safeExit = SafeExitCli.Parse(argv)
        If safeExit IsNot Nothing Then Return safeExit.Run()

        Dim toolingCall = ToolingCallOf(argv)
        If toolingCall IsNot Nothing Then
            Return toolingCall.Run()
        End If

        Dim openCall = OpenCallOf(argv)
        If openCall IsNot Nothing AndAlso openCall.ExitCode <> 0 Then
            Console.Error.WriteLine(openCall.Message)
            Return openCall.ExitCode
        End If

        Dim contextCall = ExplorerContextMenu.ParseLaunch(argv)
        If contextCall IsNot Nothing AndAlso contextCall.ExitCode <> 0 Then
            Console.Error.WriteLine(contextCall.Message)
            Return contextCall.ExitCode
        End If

        ' A console command asked of the window program is refused, never answered with a window (FILEDO-1864).
        If openCall Is Nothing AndAlso contextCall Is Nothing Then
            Dim refusal = ForeignCommandRefusal(argv)
            If refusal IsNot Nothing Then
                Console.Error.WriteLine(refusal)
                Return 10
            End If
        End If

        AddHandler AppDomain.CurrentDomain.UnhandledException, AddressOf OnUnhandledException
        Dim crashCaptureHandle = FileDoDiagnostics.InstallCrashCapture()

        Dim target = If(openCall IsNot Nothing, openCall.TargetPath,
                        If(contextCall IsNot Nothing, contextCall.TargetPath, StartupTargetFrom(argv)))
        Dim disksOnly = openCall Is Nothing AndAlso contextCall Is Nothing AndAlso target Is Nothing AndAlso WantsDiskManager(argv)
        Dim first = If(openCall IsNot Nothing OrElse contextCall IsNot Nothing, False, ClaimSingleInstance())
        ' A start for the tray alone asks for no window, so a copy that already runs is all it wanted: handing over
        ' would raise FileDO's window above the program that only needed the tray (FILEDO-0382).
        If openCall Is Nothing AndAlso contextCall Is Nothing AndAlso QuietSecondStart(target, first, argv) Then Return 0
        If openCall Is Nothing AndAlso contextCall Is Nothing AndAlso WantsHandOver(target, first) Then
            If disksOnly AndAlso AppHost.HandOverDisks() Then Return 0
            If Not disksOnly AndAlso AppHost.HandOverShell() Then Return 0
            If HandOverToRunningCopy(disksOnly) Then Return 0
        End If

        Dim diskDecision As DiskRoute.Decision = Nothing
        If contextCall Is Nothing AndAlso target IsNot Nothing AndAlso DiskRoute.IsContainer(target) Then
            diskDecision = If(openCall IsNot Nothing,
                              DiskStartDecision(target, openCall.Mode),
                              DiskStartDecision(target, argv))
            If diskDecision.Action = DiskRoute.RouteAction.OpenDrive Then
                AutoPlayControl.OpenUri(diskDecision.Letter & "\")
                Return 0
            End If
        End If

        StartSweep()
        ShellLog.Info("session started")
        ShellLog.Debug("start: " & StartLogLine(argv.Skip(1).ToArray()))

        Dim initialPage As String = Nothing
        For i = 0 To argList.Length - 2
            If String.Equals(argList(i), "--page", StringComparison.OrdinalIgnoreCase) Then
                initialPage = argList(i + 1)
            End If
        Next

        Dim appHostInstance As AppHost = Nothing
        Dim host As New FileDoKitHost()
        Try
            Dim jobController As New JobSessionController(Dispatcher.CurrentDispatcher)
            Dim dmController As New DiskManagerController(host)
            Dim catalog = ShellWindowSpec.CreateCatalog(host, jobController, dmController)
            KitApp.Ensure(host, catalog)
            WpfControlKit.ApplyDialogStyleOverrides(Application.Current?.Resources)
            If Application.Current IsNot Nothing Then
                Application.Current.ShutdownMode = ShutdownMode.OnExplicitShutdown
                AddHandler Application.Current.DispatcherUnhandledException, AddressOf OnDispatcherUnhandledException
            End If

            Dim hiddenStart = (target Is Nothing AndAlso contextCall Is Nothing AndAlso StartupRegistration.HiddenStart(argv))
            If hiddenStart Then
                appHostInstance = New AppHost(host, jobController, dmController, catalog,
                                              openShell:=False, openManager:=False, hiddenStart:=True, ownsQueue:=first)
            ElseIf disksOnly Then
                appHostInstance = New AppHost(host, jobController, dmController, catalog,
                                              openShell:=False, openManager:=True, hiddenStart:=False, ownsQueue:=first)
            ElseIf diskDecision IsNot Nothing AndAlso diskDecision.Action = DiskRoute.RouteAction.ManagerAction Then
                appHostInstance = New AppHost(host, jobController, dmController, catalog,
                                              openShell:=False, openManager:=True, hiddenStart:=False, ownsQueue:=first)
                Dim started = appHostInstance
                Dim dec = diskDecision
                Dispatcher.CurrentDispatcher.BeginInvoke(DispatcherPriority.ApplicationIdle,
                                                         New Action(Sub() started.RunDiskStartAction(dec)))
            Else
                initialPage = ConfigureStartupTarget(jobController, target, diskDecision, contextCall, initialPage)
                Dim plainStart = (target Is Nothing AndAlso contextCall Is Nothing)
                appHostInstance = New AppHost(host, jobController, dmController, catalog,
                                              openShell:=True, openManager:=False, hiddenStart:=False,
                                              initialPage:=initialPage, offerLeftoverCleanup:=plainStart, ownsQueue:=first)
            End If

            If first Then
                CommandListener.Start()
                System.Threading.Tasks.Task.Run(Sub() ExplorerContextMenu.RemoveDoubledMenus())
            End If
            Dim exitCode = If(Application.Current IsNot Nothing, Application.Current.Run(), 0)
            CommandListener.Shutdown(1500)
            Return exitCode
        Catch ex As Exception
            ShellLog.Write("the window could not open", ex)
            WpfShellDialogs.Problem(IntPtr.Zero, Localization.Format(Localization.T("shell_open_failed"), Problems.Cause(ex)))
            Return 1
        Finally
            CommandListener.Shutdown(1500)
            appHostInstance?.Dispose()
            host.Dispose()
            crashCaptureHandle?.Dispose()
            ReleaseSingleInstanceMutex()
        End Try
    End Function

    Private Function ConfigureStartupTarget(jobController As JobSessionController,
                                            target As String,
                                            diskDecision As DiskRoute.Decision,
                                            contextCall As ExplorerContextMenu.ContextLaunch,
                                            fallbackPage As String) As String
        If contextCall IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(contextCall.TargetPath) Then
            If contextCall.GuiJobKey = "rail_job_command" Then
                jobController.PendingCommandOp = contextCall.Op
                jobController.PendingCommandTarget = contextCall.TargetPath
                Return "rail_job_command"
            End If
            If JobCatalogue.GetJob(contextCall.GuiJobKey) IsNot Nothing Then
                jobController.PendingJobId = contextCall.GuiJobKey
                jobController.PendingJobTarget = contextCall.TargetPath
                jobController.PendingAutoRun = contextCall.AutoRun
                Return contextCall.GuiJobKey
            End If
        End If
        If String.IsNullOrWhiteSpace(target) Then Return fallbackPage
        Try
            If Not File.Exists(target) Then Return fallbackPage
        Catch
            Return fallbackPage
        End Try

        If DiskRoute.IsContainer(target) Then
            Dim dec = If(diskDecision, DiskRoute.Decide(target, DiskRoute.StartMode.Mount, ContainerFacts.Unknown(target), PackagingInfo.IsPackaged()))
            jobController.PendingJobId = dec.JobKey
            jobController.PendingJobTarget = target
            jobController.PendingDiskDecision = dec
            jobController.PendingAutoRun = dec.AutoRun
            Return dec.JobKey
        End If

        Dim key = If(target.EndsWith(".fd-sec", StringComparison.OrdinalIgnoreCase), "rail_job_reveal", "rail_job_secure")
        jobController.PendingJobId = key
        jobController.PendingJobTarget = target
        Return key
    End Function

    ' The refusal for a command line this program does not take, or Nothing when the window may open. Refused: a
    ' first word that is neither a switch nor anything path-like nor an existing file or folder ("commands",
    ' "exchange"), and the console-only switches. A path, even a missing one, still opens the window as before.
    Public Function ForeignCommandRefusal(argv As String()) As String
        If argv Is Nothing OrElse argv.Length < 2 Then Return Nothing
        Dim first = If(argv(1), "")
        Dim consoleSwitch = argv.Skip(1).Any(Function(a) String.Equals(a, "--json", StringComparison.OrdinalIgnoreCase)) OrElse
                            {"--help", "-h", "/?", "--version"}.Contains(first, StringComparer.OrdinalIgnoreCase)
        If Not consoleSwitch Then
            If String.IsNullOrWhiteSpace(first) OrElse first.StartsWith("-", StringComparison.Ordinal) OrElse
               first.StartsWith("/", StringComparison.Ordinal) Then Return Nothing
            If first.IndexOfAny({"\"c, "/"c, ":"c, "."c}) >= 0 Then Return Nothing
            If File.Exists(first) OrElse Directory.Exists(first) Then Return Nothing
        End If
        Return "filedo_win.exe is the window program and does not take '" & first & "'; run it with filedo.exe."
    End Function

    Public Function WantsDiskManager(args As String()) As Boolean
        If args Is Nothing Then Return False
        Return args.Skip(1).Any(Function(a) String.Equals(a, "--disks", StringComparison.OrdinalIgnoreCase))
    End Function

    Public Function StartLogLine(args As String()) As String
        Dim out = CliRunner.RedactCommandArgs(If(args, Array.Empty(Of String)()))
        For i = 0 To out.Count - 1
            Dim t = out(i)
            If t.StartsWith("p:", StringComparison.Ordinal) AndAlso t <> "p:***" Then
                Dim v = t.Substring(2)
                If v = "" OrElse (v(0) <> "\"c AndAlso v(0) <> "/"c) Then out(i) = "p:***"
            End If
        Next
        Return String.Join(" ", out)
    End Function

    Public Function StartupTarget() As String
        Return StartupTargetFrom(Environment.GetCommandLineArgs())
    End Function

    Public Function StartupTargetFrom(args As String()) As String
        If args Is Nothing Then Return Nothing
        For i As Integer = 1 To args.Length - 1
            Dim a = args(i)
            If String.IsNullOrWhiteSpace(a) Then Continue For
            If a.StartsWith("-", StringComparison.Ordinal) OrElse a.StartsWith("/", StringComparison.Ordinal) Then Continue For
            Try
                If File.Exists(a) Then Return Path.GetFullPath(a)
            Catch
            End Try
        Next
        Return Nothing
    End Function

    Public Function DiskStartDecision(path As String, args As String()) As DiskRoute.Decision
        Return DiskStartDecision(path, DiskRoute.ModeFrom(args))
    End Function

    Public Function DiskStartDecision(path As String, mode As DiskRoute.StartMode) As DiskRoute.Decision
        If mode = DiskRoute.StartMode.None Then mode = DiskRoute.StartMode.Mount
        Return DiskRoute.Decide(path, mode, DiskProbe.Info(path), PackagingInfo.IsPackaged())
    End Function

    Private Function ClaimSingleInstance() As Boolean
        Try
            Dim held As SingleInstanceLock = Nothing
            Dim result = SingleInstanceLock.TryAcquire(InstanceMutexName, TimeSpan.Zero, held)
            If result = SingleInstanceLockResult.Acquired Then
                instanceLock = held
                Return True
            End If
            If result = SingleInstanceLockResult.AccessDenied Then
                ShellLog.Info("single-instance claim: access denied (another copy may be elevated)")
            End If
            Return False
        Catch ex As Exception
            ShellLog.Write("single-instance claim", ex)
            Return True
        End Try
    End Function

    Private Sub ReleaseSingleInstanceMutex()
        Try
            instanceLock?.Dispose()
            instanceLock = Nothing
        Catch
        End Try
    End Sub

    Public Function WantsHandOver(target As String, first As Boolean) As Boolean
        Return target Is Nothing AndAlso Not first
    End Function

    Public Function QuietSecondStart(target As String, first As Boolean, args As String()) As Boolean
        Return WantsHandOver(target, first) AndAlso StartupRegistration.HiddenStart(args) AndAlso Not WantsDiskManager(args)
    End Function

    Private Function HandOverToRunningCopy(Optional wantsManager As Boolean = False) As Boolean
        Dim deadline = DateTime.Now.AddMilliseconds(HandOverWaitMs)
        Do
            If wantsManager Then
                If AppHost.HandOverDisks() Then Return True
            Else
                If AppHost.HandOverShell() Then Return True
            End If
            If FocusWindow(RunningCopyWindow()) Then Return True
            If DateTime.Now >= deadline Then Exit Do
            Thread.Sleep(100)
        Loop
        Return False
    End Function

    Public Function FocusWindow(hwnd As IntPtr) As Boolean
        If hwnd = IntPtr.Zero Then Return False
        If IsHungAppWindow(hwnd) Then Return False
        If IsIconic(hwnd) Then ShowWindowAsync(hwnd, SW_RESTORE)
        SetForegroundWindow(hwnd)
        Return GetForegroundWindow() = hwnd
    End Function

    Private Function RunningCopyWindow() As IntPtr
        Try
            Using me_ = Process.GetCurrentProcess()
                Dim others = Process.GetProcessesByName(me_.ProcessName)
                Try
                    For Each p In others
                        If p.Id <> me_.Id AndAlso p.MainWindowHandle <> IntPtr.Zero Then Return p.MainWindowHandle
                    Next
                Finally
                    For Each p In others
                        p.Dispose()
                    Next
                End Try
            End Using
        Catch ex As Exception
            ShellLog.Write("single-instance check", ex)
        End Try
        Return IntPtr.Zero
    End Function

    Private Sub StartSweep()
        Task.Run(Sub()
                     Try
                         CliRunner.SweepOldRuns()
                     Catch ex As Exception
                         ShellLog.Write("sweep old runs and reports", ex)
                     End Try
                 End Sub)
    End Sub

    Private Sub OnDispatcherUnhandledException(sender As Object, e As DispatcherUnhandledExceptionEventArgs)
        e.Handled = True
        Try
            FileDoDiagnostics.CrashLog().Record(CrashKind.Fatal, e.Exception)
        Catch
        End Try
        ShellLog.Write("unhandled on the window thread", e.Exception)
        Try
            Dim ownerHandle = IntPtr.Zero
            If Application.Current IsNot Nothing AndAlso Application.Current.Windows.Count > 0 Then
                ownerHandle = New WindowInteropHelper(Application.Current.Windows(0)).Handle
            End If
            WpfShellDialogs.Problem(ownerHandle, Localization.T("shell_unhandled") & Environment.NewLine & Problems.Cause(e.Exception))
        Catch ex As Exception
            ShellLog.Write("showing the unhandled-exception notice", ex)
        End Try
    End Sub

    Private Sub OnUnhandledException(sender As Object, e As UnhandledExceptionEventArgs)
        ShellLog.Write("unhandled, the process is ending", TryCast(e.ExceptionObject, Exception))
        Try
            MessageBox.Show(Localization.T("shell_unhandled") & Environment.NewLine & Environment.NewLine &
                            Localization.T("shell_problem_logged"), Localization.T("shell_problem_title"),
                            MessageBoxButton.OK, MessageBoxImage.Error)
        Catch ex As Exception
            ShellLog.Write("showing the ending notice", ex)
        End Try
    End Sub

End Module
