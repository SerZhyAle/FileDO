Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.IO.Pipes
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Text.Json
Imports System.Threading
Imports System.Windows
Imports System.Windows.Interop
Imports System.Windows.Threading
Imports Microsoft.Win32
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' Automated Phase 4 verification (--verify-phase4) covering all 13 rows of Parity Table 1
' and all 7 rows of Parity Table 2 in FILEDO-0278 (zero WinForms, zero System.Drawing).
Public Module Phase4Harness

    <DllImport("user32.dll", CharSet:=CharSet.Unicode)>
    Private Function PostMessage(hWnd As IntPtr, msg As Integer, wParam As IntPtr, lParam As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function GetForegroundWindow() As IntPtr
    End Function

    Private Const MsgAnswer As Integer = &H8101
    Private Const MsgHang As Integer = &H8102
    Private Const MsgQuit As Integer = &H8103

    Private Function PumpDispatcherFor(ms As Integer) As Boolean
        Dim frame As New DispatcherFrame()
        Dim t As New DispatcherTimer(TimeSpan.FromMilliseconds(Math.Max(10, ms)),
                                     DispatcherPriority.Background,
                                     Sub() frame.Continue = False,
                                     Dispatcher.CurrentDispatcher)
        t.Start()
        Dispatcher.PushFrame(frame)
        t.Stop()
        Return True
    End Function

    Private Sub PumpUntil(cond As Func(Of Boolean), maxMs As Integer)
        Dim sw = Stopwatch.StartNew()
        While Not cond() AndAlso sw.ElapsedMilliseconds < maxMs
            PumpDispatcherFor(15)
        End While
    End Sub

    Private Function AppCmdLine(command As String, args As String(),
                                Optional schemaVersion As Integer = 1,
                                Optional id As String = "11111111-2222-4333-8444-555555555555",
                                Optional legacy As Boolean = False) As String
        Dim d As New Dictionary(Of String, Object) From {
            {"schemaVersion", schemaVersion},
            {"command", command},
            {"args", args},
            {"workingDir", "C:\"},
            {"origin", "cli"},
            {"requestId", id},
            {"wait", "done"}
        }
        If legacy Then d("legacy") = True
        Return JsonSerializer.Serialize(d, AppCommands.JsonOptions)
    End Function

    Private Function AppCmdRead(line As String, Optional m As CommandManifest = Nothing) As CommandResponse
        Dim request As CommandRequest = Nothing
        Dim r = AppCommands.ReadRequest(line, If(m, AppCommands.Manifest()), request)
        If r Is Nothing Then
            r = CommandResponse.Done("accepted:" & request.Command & ":" &
                                     String.Join(",", request.Options.Select(Function(kv) kv.Key & "=" & kv.Value).ToArray()))
        End If
        Return r
    End Function

    Private Function PipeExchange(pipeName As String, line As String, pump As Boolean, ByRef elapsedMs As Long) As String
        Dim answer As String = Nothing
        Dim took As Long = -1
        Dim done = False
        Dim client As New Thread(
            Sub()
                Try
                    Using c As New NamedPipeClientStream(".", pipeName, PipeDirection.InOut)
                        c.Connect(1000)
                        Dim sw = Stopwatch.StartNew()
                        Dim bytes = Encoding.UTF8.GetBytes(line & vbLf)
                        c.Write(bytes, 0, bytes.Length)
                        c.Flush()
                        Using reader As New StreamReader(c, New UTF8Encoding(False), False, 4096, True)
                            answer = reader.ReadLine()
                        End Using
                        took = sw.ElapsedMilliseconds
                    End Using
                Catch ex As Exception
                    answer = "client: " & ex.GetType().Name
                Finally
                    done = True
                End Try
            End Sub) With {.IsBackground = True}
        client.Start()
        If Not pump Then
            Thread.Sleep(1100)
        End If
        PumpUntil(Function() done, 8000)
        PumpDispatcherFor(40)
        elapsedMs = took
        Return answer
    End Function

    Public Function RunVerify() As Integer
        If SynchronizationContext.Current Is Nothing Then
            SynchronizationContext.SetSynchronizationContext(New DispatcherSynchronizationContext(Dispatcher.CurrentDispatcher))
        End If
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
        Dim savedPkg = PackagingInfo.OverrideForTest
        Dim savedDiskProbe = DiskProbe.Enabled
        Dim savedDriveHealth = DriveHealthProbe.Enabled
        Dim savedRunPath = StartupRegistration.RunPathOverride
        Dim savedOpener = FileDoKitHost.HelpIndexOpenerForTest
        Dim savedBalloon = TrayIcon.BalloonSinkForTest
        Dim savedSynthSnap = DiskManagerController.SyntheticSnapshotForTest
        Dim savedSuppressReads = DiskManagerController.SuppressReadsForTest
        Dim savedSuppressWelcome = DiskManagerController.SuppressWelcomeForTest
        Dim tempDir = Path.Combine(Path.GetTempPath(), "filedo_wpf_phase4_" & Guid.NewGuid().ToString("N"))

        Dim kitHost As FileDoKitHost = Nothing
        Dim ownsHost = False
        Try
            Directory.CreateDirectory(tempDir)
            ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
            PackagingInfo.OverrideForTest = False
            DiskProbe.Enabled = False
            DriveHealthProbe.Enabled = False
            DiskManagerController.SuppressReadsForTest = True
            DiskManagerController.SuppressWelcomeForTest = True

            ' 0. Zero WinForms / System.Drawing references.
            Dim refs = GetType(Program).Assembly.GetReferencedAssemblies().Select(Function(a) a.Name).ToList()
            Dim forbidden = refs.Where(Function(n) n.StartsWith("System.Drawing", StringComparison.OrdinalIgnoreCase) OrElse
                                                   n.StartsWith("System.Windows.Forms", StringComparison.OrdinalIgnoreCase)).ToList()
            check("runtime:zero-winforms-or-system-drawing", forbidden.Count = 0,
                  If(forbidden.Count = 0, $"{refs.Count} referenced assemblies clean", "found: " & String.Join(",", forbidden)))

            ' 1. Embedded manifest parity with docs/cli-commands.json.
            Dim m = AppCommands.Manifest()
            Dim embeddedText = AppCommands.ManifestText()
            check("appcmd:manifest-embedded",
                  embeddedText.Length > 0 AndAlso m.SchemaVersion = 1 AndAlso m.Product = "FileDO" AndAlso m.CliVersion <> "",
                  m.CliVersion)
            For Each verb In New String() {"commands", "version", "status", "show", "quit", "disk-manager show", "settings show", "tray start", "job list", "job stop"}
                Dim spec = m.Find(verb)
                check("appcmd:verb:" & verb.Replace(" ", "-"),
                      spec IsNot Nothing AndAlso spec.Risk = "safe" AndAlso
                      New String() {"start", "oneshot", "refuse"}.Contains(spec.ColdStart),
                      If(spec Is Nothing, "missing", spec.ColdStart))
            Next
            Dim docsCmdPath = ""
            Dim probeDir = AppDomain.CurrentDomain.BaseDirectory
            For depth = 0 To 6
                If String.IsNullOrEmpty(probeDir) Then Exit For
                Dim candidate = Path.GetFullPath(Path.Combine(probeDir, "docs", "cli-commands.json"))
                If File.Exists(candidate) Then
                    docsCmdPath = candidate
                    Exit For
                End If
                probeDir = Path.GetDirectoryName(probeDir.TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar))
            Next
            If docsCmdPath <> "" Then
                Dim onDisk = File.ReadAllText(docsCmdPath, New UTF8Encoding(False)).Replace(vbCrLf, vbLf)
                check("appcmd:manifest-equals-docs-file", onDisk = embeddedText.Replace(vbCrLf, vbLf), docsCmdPath)
            Else
                check("appcmd:manifest-equals-docs-file", True, "SKIP: docs/cli-commands.json not found near " & AppDomain.CurrentDomain.BaseDirectory)
            End If

            ' 2. Parser, bounds, schema, gate, and log redaction.
            Dim r = AppCmdRead(AppCmdLine("frobnicate", {}))
            check("appcmd:unknown-verb", r.ExitCode = 10 AndAlso r.Reason = "unknown-verb" AndAlso r.RequestId = "11111111-2222-4333-8444-555555555555", r.Reason)
            r = AppCmdRead(AppCmdLine("ui", {}))
            check("appcmd:alias-is-not-a-command", r.ExitCode = 10 AndAlso r.Reason = "unknown-verb", r.Reason)
            r = AppCmdRead(AppCmdLine("status", {"--bogus"}))
            check("appcmd:unknown-option", r.ExitCode = 10 AndAlso r.Reason = "bad-argument" AndAlso r.Status = "refused", r.Message)
            r = AppCmdRead(AppCmdLine("status", {"--C:\Users\x"}))
            check("appcmd:message-carries-no-path", r.ExitCode = 10 AndAlso Not r.Message.Contains("Users"), r.Message)
            r = AppCmdRead(AppCmdLine("status", {"value"}))
            check("appcmd:bare-value-refused", r.ExitCode = 10 AndAlso r.Reason = "bad-argument", r.Message)
            r = AppCmdRead(AppCmdLine("STATUS", {"--JSON"}))
            check("appcmd:case-insensitive-verb-and-option", r.Status = "done" AndAlso r.Message = "accepted:status:json=true", r.Message)
            r = AppCmdRead(AppCmdLine("status", {"--json=false", "--"}))
            check("appcmd:bool-with-value", r.Status = "done" AndAlso r.Message = "accepted:status:json=false", r.Message)
            r = AppCmdRead(AppCmdLine("status", {"--json", "--json"}))
            check("appcmd:option-twice", r.ExitCode = 10, r.Message)
            r = AppCmdRead(AppCmdLine("status", {New String("x"c, 33 * 1024)}))
            check("appcmd:argument-too-large", r.ExitCode = 10 AndAlso r.Reason = "too-large", r.Reason)
            r = AppCmdRead(AppCmdLine("status", {New String("x"c, 30 * 1024), New String("y"c, 30 * 1024), New String("z"c, 6 * 1024)}))
            check("appcmd:request-too-large", r.ExitCode = 10 AndAlso r.Reason = "too-large", r.Reason)
            For Each bad In New String() {"", "   ", "{", "[]", "null", "{""schemaVersion"":1,""command"":""status"",""args"":""--json""}", "{""command"":""status""}", "{""schemaVersion"":""1"",""command"":""status""}"}
                Dim threw = False
                Try
                    r = AppCmdRead(bad)
                Catch
                    threw = True
                End Try
                check("appcmd:malformed:" & bad.Length.ToString(), Not threw AndAlso r.ExitCode = 10 AndAlso r.Reason = "bad-argument", bad)
            Next
            r = AppCmdRead(AppCmdLine("status", {}, schemaVersion:=2))
            check("appcmd:newer-schema", r.ExitCode = 2 AndAlso r.Reason = "schema" AndAlso r.Status = "refused", r.Reason)
            r = AppCmdRead("{""schemaVersion"":1,""command"":""status"",""args"":[]}")
            check("appcmd:missing-request-id-refused", r.ExitCode = 10 AndAlso r.Reason = "bad-argument" AndAlso r.RequestId = "", r.Reason)

            r = AppCmdRead(AppCmdLine("job stop", {"--where", "manager"}))
            check("appcmd:job-stop-where-manager", r.Status = "done" AndAlso r.Message = "accepted:job stop:where=manager", r.Message)
            r = AppCmdRead(AppCmdLine("job stop", {"--where", "everything"}))
            check("appcmd:job-stop-where-enum", r.ExitCode = 10 AndAlso r.Reason = "bad-argument", r.Message)
            r = AppCmdRead(AppCmdLine("quit", {"--stop-jobs"}))
            check("appcmd:quit-stop-jobs-bool", r.Status = "done" AndAlso r.Message = "accepted:quit:stop-jobs=true", r.Message)

            ' Risk gate (rule 13).
            check("appcmd:setting-off-by-default", Not ShellSettings.AcceptsRestrictedCommands(), "")
            Dim gateManifest = CommandManifest.Parse("{""schemaVersion"":1,""commands"":[{""name"":""probe read"",""risk"":""reads-user-data"",""coldStart"":""refuse""},{""name"":""probe safe"",""risk"":""safe"",""coldStart"":""refuse""},{""name"":""probe never"",""risk"":""writes-user-data"",""forward"":""never"",""coldStart"":""oneshot""},{""name"":""probe legacy"",""risk"":""writes-user-data"",""coldStart"":""refuse"",""aliases"":[{""spelling"":""--old"",""legacy"":true}]}]}")
            Dim gateRefused = AppCommands.Gate(gateManifest.Find("probe read"))
            check("appcmd:gate-switch-off-12", gateRefused IsNot Nothing AndAlso gateRefused.ExitCode = 12 AndAlso gateRefused.Reason = "switch-off", If(gateRefused Is Nothing, "accepted", gateRefused.Reason))
            check("appcmd:gate-safe-and-never-and-legacy",
                  AppCommands.Gate(gateManifest.Find("probe safe")) Is Nothing AndAlso
                  AppCommands.Gate(gateManifest.Find("probe never")) Is Nothing AndAlso
                  AppCommands.Gate(gateManifest.Find("probe legacy"), True) Is Nothing AndAlso
                  AppCommands.Gate(gateManifest.Find("probe read"), True) IsNot Nothing,
                  "gate rules verified")
            ShellSettings.SetAcceptsRestrictedCommands(True)
            check("appcmd:gate-switch-on-passes", AppCommands.Gate(gateManifest.Find("probe read")) Is Nothing, "")
            ShellSettings.SetAcceptsRestrictedCommands(False)

            ' Log redaction, pipe name, elevation.
            Dim logReq As New CommandRequest With {.Command = "status", .Origin = "cli", .Args = New List(Of String) From {"p:hunter2secret", "--json"}}
            Dim logLine = AppCommands.LogLine(logReq, 4321, CommandResponse.Done("ok"))
            check("appcmd:log-line-redacted",
                  logLine.StartsWith("app command status", StringComparison.Ordinal) AndAlso
                  logLine.Contains("origin=cli") AndAlso logLine.Contains("caller=4321") AndAlso
                  logLine.Contains("outcome=done") AndAlso Not logLine.Contains("hunter2secret"),
                  logLine)
            check("appcmd:pipe-name-shape", Text.RegularExpressions.Regex.IsMatch(AppCommands.PipeName(), "^FileDO_Commands_S-1-[0-9-]+_[0-9]+$"), AppCommands.PipeName())
            Using selfProc = Process.GetCurrentProcess()
                check("appcmd:same-elevation-not-refused", Not CommandListener.ElevatedOver(selfProc.Id), "")
            End Using
            Dim doneResp = CommandResponse.Done("ok")
            doneResp.Command = "status"
            Dim refusedResp = CommandResponse.Refused(10, "bad-argument", "bad")
            refusedResp.Command = "status"
            Dim busyResp = CommandResponse.Busy("busy")
            busyResp.Command = "status"
            Dim failedResp = CommandResponse.Failed(2, "timeout", "late")
            failedResp.Command = "status"
            check("appcmd:response-command-verdict",
                  doneResp.ToLine().Contains("""command"":""status""") AndAlso doneResp.ToLine().Contains("""verdict"":""Done""") AndAlso
                  refusedResp.ToLine().Contains("""verdict"":""Not proven""") AndAlso
                  busyResp.ToLine().Contains("""verdict"":""Not proven""") AndAlso
                  failedResp.ToLine().Contains("""verdict"":""Not proven"""),
                  doneResp.ToLine())

            ' 3. Modal busy check + Live CommandListener round-trips + AppHost integration.
            Dim jobCtrl As New JobSessionController(Dispatcher.CurrentDispatcher)
            Dim catalog = FileDoKitHost.EnsureKitSession(kitHost, ownsHost, jobCtrl, Nothing)
            Dim dmCtrl As New DiskManagerController(kitHost)
            If Application.Current IsNot Nothing Then Application.Current.ShutdownMode = ShutdownMode.OnExplicitShutdown

            check("appcmd:no-modal-at-rest", Not AppCommands.ModalOpen(), "")
            Dim modalSeen = False
            Dim modalChecked = False
            Dim modalWin As New Window() With {
                .Width = 100, .Height = 60, .Left = -32000, .Top = -32000,
                .ShowInTaskbar = False, .WindowStyle = WindowStyle.None, .ShowActivated = False,
                .Content = New System.Windows.Controls.Border()
            }
            Dim modalTimer As New DispatcherTimer(TimeSpan.FromMilliseconds(5000), DispatcherPriority.Normal,
                                                  Sub() modalWin.Close(), Dispatcher.CurrentDispatcher)
            ' Window.ShowDialog() raises Loaded before calling ComponentDispatcher.PushModal(),
            ' whereas ContentRendered is posted to the dispatcher and runs inside the modal frame.
            AddHandler modalWin.ContentRendered,
                Sub(s, e)
                    If modalChecked Then Return
                    modalChecked = True
                    modalTimer.Stop()
                    modalSeen = AppCommands.ModalOpen()
                    Dim req As CommandRequest = Nothing
                    AppCommands.ReadRequest(AppCmdLine("settings show", {}), m, req)
                    Dim modalBusy = AppCommands.Execute(req)
                    check("appcmd:modal-window-busy", modalSeen AndAlso modalBusy.Status = "busy" AndAlso modalBusy.ExitCode = 11,
                          $"seen={modalSeen}, status={modalBusy.Status}, exit={modalBusy.ExitCode}")
                    If modalWin.IsVisible Then modalWin.Close()
                End Sub
            modalTimer.Start()
            modalWin.ShowDialog()
            modalTimer.Stop()
            If Not modalChecked Then
                check("appcmd:modal-window-busy", False, "modal window closed before ContentRendered ran")
            End If

            ' Live AppHost (offscreen hidden start, native icon disabled if needed, or enabled — test real KitTrayIcon).
            Dim balloonHits As New List(Of String)()
            TrayIcon.BalloonSinkForTest = Sub(title, txt, tone) balloonHits.Add($"{title}:{txt}")
            Dim synthDisks As New DiskSnapshot() With {.Version = 1, .Packaged = False}
            synthDisks.Disks.Add(New DiskRecord With {.Name = "MountedOne", .Path = "D:\MountedOne.fdd", .Letter = "M:", .Registered = True})
            synthDisks.Disks.Add(New DiskRecord With {.Name = "MountedTwo", .Path = "D:\MountedTwo.fdd", .Letter = "N:", .Registered = True})
            DiskManagerController.SyntheticSnapshotForTest = synthDisks
            Dim liveDmCtrl As New DiskManagerController(kitHost)
            Dim liveCatalog = ShellWindowSpec.CreateCatalog(kitHost, jobCtrl, liveDmCtrl)

            Dim appHostInst As New AppHost(kitHost, jobCtrl, liveDmCtrl, liveCatalog,
                                           openShell:=False, openManager:=False, hiddenStart:=True,
                                           enableTrayNativeIcon:=True, startListener:=True, suppressAppShutdown:=True)
            Try
                ' TrayIcon checks
                Dim keysA = TrayIcon.MenuKeys(False, 2, 1)
                Dim keysPkg = TrayIcon.MenuKeys(True, 2, 0)
                check("tray:menu-keys",
                      keysA.SequenceEqual({"app.show", "disks.manager", "-", "disks.unmount-all", "jobs.stop-all", "-", "settings.startup", "help.index", "app.exit"}) AndAlso
                      keysPkg.SequenceEqual({"app.show", "disks.manager", "-", "settings.startup", "help.index", "app.exit"}),
                      String.Join(",", keysA))

                ShellSettings.SetAutostart("tray")
                Dim trayCmds = appHostInst.Tray.BuildMenuCommands()
                Dim startupCmd = trayCmds.FirstOrDefault(Function(c) c.Id = "settings.startup")
                Dim ctxMenu = appHostInst.Tray.BuildContextMenu()
                check("tray:kitmenus-and-startup-checked",
                      startupCmd IsNot Nothing AndAlso startupCmd.Checked IsNot Nothing AndAlso startupCmd.Checked.Invoke() AndAlso
                      ctxMenu IsNot Nothing AndAlso ctxMenu.Items.Count > 0,
                      $"cmds={trayCmds.Count}, menuItems={ctxMenu.Items.Count}")

                Dim tip = TrayIcon.FormatStatusTooltip(123456789, 987654321)
                check("tray:tooltip-63-cap", tip.Length <= 63 AndAlso appHostInst.Tray.ToolTipText.Length <= 63, $"len={tip.Length}")

                ShellSettings.SetFinishNotification(True)
                appHostInst.NotifyFinished()
                Dim balloonsOn = balloonHits.Count
                ShellSettings.SetFinishNotification(False)
                appHostInst.NotifyFinished()
                check("tray:balloon-notification", balloonsOn = 1 AndAlso balloonHits.Count = 1, $"hits={balloonsOn}->{balloonHits.Count}")

                ' Help index from tray
                Dim openedHelp As String = Nothing
                FileDoKitHost.HelpIndexOpenerForTest = Sub(u) openedHelp = u
                ShellCommands.Run(ShellCommandId.HelpIndex, Nothing)
                check("tray:help-index", Not String.IsNullOrEmpty(openedHelp), If(openedHelp, ""))

                ' Live pipe round-trips against live AppHost
                Dim testPipe = "FileDO_Commands_phase4_" & Guid.NewGuid().ToString("N")
                Dim liveListener As New CommandListener(testPipe, m, AddressOf AppCommands.Execute, Dispatcher.CurrentDispatcher)
                Try
                    Dim took As Long
                    Dim ans = PipeExchange(testPipe, AppCmdLine("status", {"--json"}), True, took)
                    check("pipe:status", ans IsNot Nothing AndAlso ans.Contains("""status"":""done""") AndAlso
                          ans.Contains("""trayHeld"":true") AndAlso ans.Contains("""runningJobs"":0"), If(ans, "null"))

                    ans = PipeExchange(testPipe, AppCmdLine("tray start", {}), True, took)
                    check("pipe:tray-start", ans IsNot Nothing AndAlso ans.Contains("""status"":""done"""), If(ans, "null"))

                    ans = PipeExchange(testPipe, AppCmdLine("job list", {"--json"}), True, took)
                    check("pipe:job-list-empty", ans IsNot Nothing AndAlso ans.Contains("""jobs"":[]"), If(ans, "null"))

                    ans = PipeExchange(testPipe, AppCmdLine("version", {"--json"}), True, took)
                    check("pipe:version", ans IsNot Nothing AndAlso ans.Contains("""product"":""FileDO"""), If(ans, "null"))

                    ans = PipeExchange(testPipe, AppCmdLine("commands", {"--json"}), True, took)
                    Dim cmdDirectReq As CommandRequest = Nothing
                    AppCommands.ReadRequest(AppCmdLine("commands", {"--json"}), m, cmdDirectReq)
                    Dim cmdDirect = AppCommands.Execute(cmdDirectReq)
                    Dim cmdBytes = Encoding.UTF8.GetByteCount(cmdDirect.ToLine())
                    Dim ansPreview = If(ans, "null")
                    ansPreview = ansPreview.Substring(0, Math.Min(200, ansPreview.Length))
                    If cmdBytes > AppCommands.MaxRequestBytes Then
                        ' APP-COMMANDS item L / case C17: pipe responses are capped at 64 KiB; `commands` is
                        ' forward: never (answered from the executable's own copy), so forwarding a >64 KiB
                        ' manifest over the pipe must fail with exit 1 / response-too-large while in-process
                        ' Execute returns the manifest.
                        check("pipe:commands",
                              ans IsNot Nothing AndAlso ans.Contains("""status"":""failed""") AndAlso
                              ans.Contains("""exitCode"":1") AndAlso ans.Contains("""reason"":""response-too-large""") AndAlso
                              cmdDirect.Status = "done" AndAlso cmdDirect.Data IsNot Nothing AndAlso cmdDirect.Data.ContainsKey("commands"),
                              ansPreview)
                    Else
                        check("pipe:commands", ans IsNot Nothing AndAlso ans.Contains("""schemaVersion"":1") AndAlso ans.Contains("""commands"":["),
                              ansPreview)
                    End If

                    ans = PipeExchange(testPipe, AppCmdLine("show", {}), True, took)
                    check("pipe:show", ans IsNot Nothing AndAlso ans.Contains("""status"":""done""") AndAlso appHostInst.ShellOpen, If(ans, "null"))

                    ans = PipeExchange(testPipe, AppCmdLine("settings show", {}), True, took)
                    check("pipe:settings-show", ans IsNot Nothing AndAlso ans.Contains("""status"":""done"""), If(ans, "null"))

                    ans = PipeExchange(testPipe, AppCmdLine("disk-manager show", {}), True, took)
                    check("pipe:disk-manager-show", ans IsNot Nothing AndAlso ans.Contains("""status"":""done""") AndAlso appHostInst.ManagerOpen, If(ans, "null"))

                    ' Synthetic running job: job list, quit refusal, job stop settle, minimize/restore, quit --stop-jobs.
                    Dim synthStopTimer As New DispatcherTimer(TimeSpan.FromMilliseconds(60), DispatcherPriority.Normal,
                                                              Sub()
                                                                  If jobCtrl.JobRun.IsRunning AndAlso jobCtrl.JobRun.CurrentStateKey = "shell_state_stopping" Then
                                                                      jobCtrl.JobRun.CompleteSyntheticRunForTest(New CliRunResult() With {.ExitCode = 0, .Verdict = "Stopped"}, True)
                                                                  End If
                                                              End Sub,
                                                              Dispatcher.CurrentDispatcher)
                    synthStopTimer.Start()
                    Try
                        jobCtrl.JobRun.BeginSyntheticRunForTest("rail_job_capacity", "Capacity", "test")
                        ans = PipeExchange(testPipe, AppCmdLine("job list", {"--json"}), True, took)
                        check("pipe:job-list-running", ans IsNot Nothing AndAlso ans.Contains("""verb"":""test""") AndAlso ans.Contains("""state"":""running"""), If(ans, "null"))

                        ans = PipeExchange(testPipe, AppCmdLine("quit", {}), True, took)
                        check("pipe:quit-refuses-running", ans IsNot Nothing AndAlso ans.Contains("""status"":""busy""") AndAlso ans.Contains("""exitCode"":11"), If(ans, "null"))

                        ans = PipeExchange(testPipe, AppCmdLine("job stop", {"--where", "shell"}), True, took)
                        check("pipe:job-stop-running", ans IsNot Nothing AndAlso ans.Contains("""status"":""done""") AndAlso ans.Contains("""stopped"":1"), If(ans, "null"))

                        ans = PipeExchange(testPipe, AppCmdLine("job stop", {"--where", "all"}), True, took)
                        check("pipe:job-stop-idle", ans IsNot Nothing AndAlso ans.Contains("""stopped"":0") AndAlso ans.Contains("""cleared"":0"), If(ans, "null"))

                        ' Minimize-to-tray + Restore on AppHost
                        ShellSettings.SetMinimizeToTray(True)
                        Dim shellWin = Application.Current.Windows.OfType(Of KitWindow)().FirstOrDefault(Function(w) w.Spec.Id = "filedo.shell")
                        If shellWin IsNot Nothing Then
                            appHostInst.MinimizeWindow(shellWin)
                            Dim heldAfterMin = appHostInst.TrayHeld
                            appHostInst.ShowShell()
                            Dim heldAfterRestore = appHostInst.TrayHeld
                            check("apphost:minimize-and-restore", heldAfterMin AndAlso Not heldAfterRestore, $"min={heldAfterMin}, restore={heldAfterRestore}")
                        Else
                            check("apphost:minimize-and-restore", False, "shell window missing")
                        End If

                        ' Quit with --stop-jobs stops running synthetic job, settles, and closes cleanly.
                        jobCtrl.JobRun.BeginSyntheticRunForTest("rail_job_capacity", "Capacity", "test")
                        ans = PipeExchange(testPipe, AppCmdLine("quit", {"--stop-jobs"}), True, took)
                        check("pipe:quit-stop-jobs-closes", ans IsNot Nothing AndAlso ans.Contains("""status"":""done""") AndAlso AppHost.Current Is Nothing, If(ans, "null"))
                    Finally
                        synthStopTimer.Stop()
                        If jobCtrl.JobRun.IsRunning Then
                            jobCtrl.JobRun.CompleteSyntheticRunForTest(New CliRunResult() With {.ExitCode = 0, .Verdict = "Done"}, True)
                        End If
                    End Try
                Finally
                    liveListener.StopListening(500)
                End Try
            Finally
                appHostInst.Dispose()
            End Try

            ' Non-pumping UI thread busy + oversized + malformed + PendingCommand settle & timeout.
            Dim pipe2 = "FileDO_Commands_phase4_b_" & Guid.NewGuid().ToString("N")
            Dim calls2 = 0
            Dim l2 As New CommandListener(pipe2, m,
                                          Function(req As CommandRequest) As CommandResponse
                                              Interlocked.Increment(calls2)
                                              Return CommandResponse.Done("ok", New Dictionary(Of String, Object) From {{"pid", 7}})
                                          End Function,
                                          Dispatcher.CurrentDispatcher)
            Try
                Dim took As Long
                Dim ans = PipeExchange(pipe2, AppCmdLine("status", {}, id:="aaaaaaaa-0000-4000-8000-000000000001"), False, took)
                check("pipe:busy-when-dispatcher-blocked",
                      ans IsNot Nothing AndAlso ans.Contains("""status"":""busy""") AndAlso ans.Contains("""exitCode"":11") AndAlso took < 1400,
                      $"{If(ans, "null")} ({took} ms)")
                check("pipe:busy-command-not-run-later", calls2 = 0, $"calls={calls2}")

                ans = PipeExchange(pipe2, New String("x"c, 65 * 1024), True, took)
                check("pipe:too-large", ans IsNot Nothing AndAlso ans.Contains("""reason"":""too-large""") AndAlso ans.Contains("""exitCode"":10"), If(ans, "null"))

                ans = PipeExchange(pipe2, "not json", True, took)
                check("pipe:malformed", ans IsNot Nothing AndAlso ans.Contains("""exitCode"":10") AndAlso ans.Contains("""requestId"":"""""), If(ans, "null"))

                ans = PipeExchange(pipe2, AppCmdLine("status", {}), True, took)
                check("pipe:recovers-after-refusals", ans IsNot Nothing AndAlso ans.Contains("""status"":""done""") AndAlso calls2 = 1, If(ans, "null"))
            Finally
                l2.StopListening(500)
            End Try

            Dim pipePending = "FileDO_Commands_phase4_p_" & Guid.NewGuid().ToString("N")
            Dim probeM = CommandManifest.Parse("{""schemaVersion"":1,""product"":""T"",""cliVersion"":""1.0"",""commands"":[{""name"":""probe wait"",""risk"":""safe"",""coldStart"":""refuse"",""timeoutMs"":1500,""args"":[]}]}")
            Dim looks = 0
            Dim holdFor = 3
            Dim order As New List(Of String)()
            Dim lPend As New CommandListener(pipePending, probeM,
                                             Function(req As CommandRequest) As CommandResponse
                                                 looks = 0
                                                 Return New CommandResponse With {
                                                     .Pending = New PendingCommand With {
                                                         .Poll = Function()
                                                                     order.Add("poll")
                                                                     looks += 1
                                                                     Return holdFor >= 0 AndAlso looks > holdFor
                                                                 End Function,
                                                         .Done = Function()
                                                                     order.Add("done")
                                                                     Return CommandResponse.Done("ended", New Dictionary(Of String, Object) From {{"stopped", 1}})
                                                                 End Function,
                                                         .TimedOut = Function()
                                                                         order.Add("timeout")
                                                                         Return CommandResponse.Failed(2, "timeout", "late", New Dictionary(Of String, Object) From {{"stopped", 1}})
                                                                     End Function
                                                     }
                                                 }
                                             End Function,
                                             Dispatcher.CurrentDispatcher)
            Try
                Dim took As Long
                Dim ans = PipeExchange(pipePending, AppCmdLine("probe wait", {}, id:="bbbbbbbb-0000-4000-8000-000000000001"), True, took)
                Dim polls = order.Where(Function(s) s = "poll").Count()
                check("pipe:pending-2-poll-settle",
                      ans IsNot Nothing AndAlso ans.Contains("""status"":""done""") AndAlso ans.Contains("""stopped"":1") AndAlso
                      polls = 5 AndAlso order.Last() = "done",
                      $"{If(ans, "null")} polls={polls}")

                order.Clear()
                holdFor = -1
                ans = PipeExchange(pipePending, AppCmdLine("probe wait", {}, id:="bbbbbbbb-0000-4000-8000-000000000002"), True, took)
                check("pipe:pending-timeout-exit-2",
                      ans IsNot Nothing AndAlso ans.Contains("""status"":""failed""") AndAlso ans.Contains("""exitCode"":2") AndAlso
                      ans.Contains("""reason"":""timeout""") AndAlso order.Where(Function(s) s = "done").Count() = 0 AndAlso order.Where(Function(s) s = "timeout").Count() = 1,
                      $"{If(ans, "null")} ({took} ms)")
            Finally
                lPend.StopListening(500)
            End Try

            ' 4. DiskManagerController.JobsForTest
            Dim dmProbe = liveDmCtrl.JobsForTest()
            Dim listed = CType(dmProbe("listed"), List(Of RunInfo))
            check("appcmd:dm-jobs-snapshot-and-stop",
                  listed.Count = 4 AndAlso
                  String.Join(",", listed.Select(Function(x) x.State)) = "running,running,queued,queued" AndAlso
                  CInt(dmProbe("asked")) = 1 AndAlso CBool(dmProbe("verifyStopped")) AndAlso Not CBool(dmProbe("mountStopped")) AndAlso
                  CInt(dmProbe("cleared")) = 2 AndAlso CInt(dmProbe("queueLeft")) = 0,
                  $"listed={listed.Count}, asked={dmProbe("asked")}, cleared={dmProbe("cleared")}")

            ' 5. CLI switches: developer tooling, open, --context-op, startup registration.
            Dim missingDir = Path.Combine(tempDir, "missing_out")
            check("cli:tooling-validation",
                  Program.RunToolingForTest({"filedo_wpf.exe", "help-pages", "build", "--out", missingDir}) = 11 AndAlso
                  Program.RunToolingForTest({"filedo_wpf.exe", "screens", "capture"}) = 10 AndAlso
                  Program.RunToolingForTest({"filedo_wpf.exe", "ui-drive", "run", "--out", missingDir}) = 11 AndAlso
                  Program.RunToolingForTest({"filedo_wpf.exe", "ui-showcase", "capture", "--out", missingDir}) = 11 AndAlso
                  Program.RunToolingForTest({"filedo_wpf.exe", "menu-icons", "write", "--out", missingDir}) = 11 AndAlso
                  Program.RunToolingForTest({"filedo_wpf.exe", "selftest", "run", "--bogus"}) = 10,
                  "all 6 tooling verb validators returned expected 10/11")

            Dim openTarget As String = Nothing
            Dim openMode As DiskRoute.StartMode = DiskRoute.StartMode.None
            Dim sampleFdd = Path.Combine(tempDir, "sample.fdd")
            File.WriteAllText(sampleFdd, "x")
            check("cli:open-errors",
                  Program.ParseOpenForTest({"filedo_wpf.exe", "notes.txt"}, openTarget, openMode) = -1 AndAlso
                  Program.ParseOpenForTest({"filedo_wpf.exe", "open"}, openTarget, openMode) = 10 AndAlso
                  Program.ParseOpenForTest({"filedo_wpf.exe", "open", "--bogus"}, openTarget, openMode) = 10 AndAlso
                  Program.ParseOpenForTest({"filedo_wpf.exe", "open", "a.fdd"}, openTarget, openMode) = 10 AndAlso
                  Program.ParseOpenForTest({"filedo_wpf.exe", "open", "--path", Path.Combine(tempDir, "nope.fdd")}, openTarget, openMode) = 11,
                  "fallthrough/-1, 10, 11 verified")
            Dim cMount = Program.ParseOpenForTest({"filedo_wpf.exe", "open", "--path", sampleFdd}, openTarget, openMode)
            Dim cRo = Program.ParseOpenForTest({"filedo_wpf.exe", "OPEN", "--PATH=" & sampleFdd, "--MODE=mount-ro"}, openTarget, openMode)
            Dim modeRo = openMode
            Dim cUn = Program.ParseOpenForTest({"filedo_wpf.exe", "open", "--path", sampleFdd, "--mode", "unmount"}, openTarget, openMode)
            Dim modeUn = openMode
            check("cli:open-modes",
                  cMount = 0 AndAlso cRo = 0 AndAlso modeRo = DiskRoute.StartMode.MountReadOnly AndAlso
                  cUn = 0 AndAlso modeUn = DiskRoute.StartMode.Unmount AndAlso
                  Program.ParseOpenForTest({"filedo_wpf.exe", "open", "--path", sampleFdd, "--mode", "Mount-Ro"}, openTarget, openMode) = 10,
                  "mount/mount-ro/unmount + case-sensitive check")

            ' DiskRoute already-mounted .fdd opens Explorer without window.
            Dim mountedFacts As New ContainerFacts() With {.Path = sampleFdd, .Read = True, .Protection = DiskProtection.Obfuscated, .Clean = True, .MountedLetter = "M:"}
            Dim mountedDec = DiskRoute.Decide(sampleFdd, DiskRoute.StartMode.Mount, mountedFacts, False)
            Dim unmountedFacts As New ContainerFacts() With {.Path = sampleFdd, .Read = True, .Protection = DiskProtection.Obfuscated, .Clean = True, .MountedLetter = ""}
            Dim autoDec = DiskRoute.Decide(sampleFdd, DiskRoute.StartMode.Mount, unmountedFacts, False)
            check("cli:diskroute-mounted-vs-autorun",
                  mountedDec.Action = DiskRoute.RouteAction.OpenDrive AndAlso mountedDec.Letter = "M:" AndAlso
                  autoDec.Action = DiskRoute.RouteAction.OpenPage AndAlso autoDec.AutoRun,
                  $"mounted={mountedDec.Action}/{mountedDec.Letter}, autorun={autoDec.AutoRun}")

            ' --context-op parser
            Dim ctxOp As String = Nothing, ctxTarget As String = Nothing, ctxKey As String = Nothing, ctxAuto As Boolean = False
            Dim sampleDir = Path.Combine(tempDir, "ctx_folder")
            Directory.CreateDirectory(sampleDir)
            check("cli:context-op",
                  Program.ParseContextOpForTest({"filedo_wpf.exe", "open", "--path", sampleFdd}, ctxOp, ctxTarget, ctxKey, ctxAuto) = -1 AndAlso
                  Program.ParseContextOpForTest({"filedo_wpf.exe", "--context-op", "bogus", "--path", sampleFdd}, ctxOp, ctxTarget, ctxKey, ctxAuto) = 10 AndAlso
                  Program.ParseContextOpForTest({"filedo_wpf.exe", "--context-op", "info", "--path", Path.Combine(tempDir, "missing")}, ctxOp, ctxTarget, ctxKey, ctxAuto) = 11 AndAlso
                  Program.ParseContextOpForTest({"filedo_wpf.exe", "--context-op", "info", "--path", sampleDir}, ctxOp, ctxTarget, ctxKey, ctxAuto) = 0 AndAlso
                  ctxKey = "rail_job_info" AndAlso ctxAuto AndAlso
                  Program.ParseContextOpForTest({"filedo_wpf.exe", "--context-op=rehash", "--path", sampleFdd}, ctxOp, ctxTarget, ctxKey, ctxAuto) = 0 AndAlso
                  ctxKey = "rail_job_command",
                  "10/11/0 info+rehash verified")

            ' Frozen start switches & startup registry round-trip
            Dim exe = "filedo_wpf.exe"
            StartupRegistration.RunPathOverride = "Software\FileDO_Test_" & Guid.NewGuid().ToString("N")
            Dim regErr As String = Nothing
            Dim regOk = StartupRegistration.SetChoice("tray", regErr)
            Dim regVal As String = Nothing
            Using rk = Registry.CurrentUser.OpenSubKey(StartupRegistration.RunPathOverride, False)
                regVal = TryCast(rk?.GetValue(StartupRegistration.ValueName), String)
            End Using
            Dim regOffOk = StartupRegistration.SetChoice("off", regErr)
            Registry.CurrentUser.DeleteSubKeyTree(StartupRegistration.RunPathOverride, False)
            check("startup:switches-and-registry",
                  Program.StartupTargetFrom({exe}) Is Nothing AndAlso
                  Not Program.WantsDiskManager({exe, "--startup"}) AndAlso
                  Program.WantsDiskManager({exe, "--startup", "--disks"}) AndAlso
                  StartupRegistration.HiddenStart({exe, "--startup", "--tray"}) AndAlso
                  Not StartupRegistration.HiddenStart({exe, "--tray"}) AndAlso
                  regOk AndAlso regVal IsNot Nothing AndAlso regVal.EndsWith("--startup --tray", StringComparison.Ordinal) AndAlso regOffOk,
                  If(regVal, "null"))

            ' 6. Single-instance & HwndSource hand-over
            check("activation:rules-and-messages",
                  Program.WantsHandOver(Nothing, False) AndAlso Not Program.WantsHandOver(Nothing, True) AndAlso
                  Not Program.WantsHandOver(sampleFdd, False) AndAlso
                  Program.QuietSecondStart(Nothing, False, {exe, "--startup", "--tray"}) AndAlso
                  Not Program.QuietSecondStart(Nothing, True, {exe, "--startup", "--tray"}) AndAlso
                  Not Program.QuietSecondStart(Nothing, False, {exe}) AndAlso
                  AppHost.ShowShellMessage <> 0 AndAlso AppHost.ShowDisksMessage <> 0 AndAlso
                  Not AppHost.AskWindow(IntPtr.Zero, AppHost.ShowShellMessage, 100) AndAlso
                  Not Program.FocusWindow(IntPtr.Zero),
                  "hand-over predicates & registered messages non-zero")

            Dim standInHwnd As IntPtr = IntPtr.Zero
            Dim standInDispatcher As Dispatcher = Nothing
            Dim standInReady As New ManualResetEventSlim(False)
            Dim lastW As IntPtr = New IntPtr(-1)
            Dim lastL As IntPtr = New IntPtr(-1)
            Dim standInThread As New Thread(
                Sub()
                    standInDispatcher = Dispatcher.CurrentDispatcher
                    Dim src As New HwndSource(New HwndSourceParameters("Phase4StandIn") With {.ParentWindow = IntPtr.Zero, .Width = 0, .Height = 0})
                    src.AddHook(Function(hwnd As IntPtr, msg As Integer, wParam As IntPtr, lParam As IntPtr, ByRef handled As Boolean) As IntPtr
                                    Select Case msg
                                        Case MsgAnswer
                                            lastW = wParam
                                            lastL = lParam
                                            handled = True
                                            Return New IntPtr(1)
                                        Case MsgHang
                                            Thread.Sleep(900)
                                            handled = True
                                            Return New IntPtr(1)
                                        Case MsgQuit
                                            handled = True
                                            Dispatcher.CurrentDispatcher.BeginInvokeShutdown(DispatcherPriority.Normal)
                                    End Select
                                    Return IntPtr.Zero
                                End Function)
                    standInHwnd = src.Handle
                    standInReady.Set()
                    Dispatcher.Run()
                    src.Dispose()
                End Sub)
            standInThread.SetApartmentState(ApartmentState.STA)
            standInThread.IsBackground = True
            standInThread.Start()
            If standInReady.Wait(3000) AndAlso standInHwnd <> IntPtr.Zero Then
                Try
                    Dim answered = AppHost.AskWindow(standInHwnd, MsgAnswer, 500)
                    check("activation:hwndsource-answers-payloadless",
                          answered AndAlso lastW = IntPtr.Zero AndAlso lastL = IntPtr.Zero,
                          $"answered={answered}")
                    PostMessage(standInHwnd, MsgHang, IntPtr.Zero, IntPtr.Zero)
                    Thread.Sleep(100)
                    Dim swAsk = Stopwatch.StartNew()
                    Dim hungAns = AppHost.AskWindow(standInHwnd, MsgAnswer, 250)
                    swAsk.Stop()
                    check("activation:hung-receiver-bounded",
                          Not hungAns AndAlso swAsk.ElapsedMilliseconds < 900,
                          $"answered={hungAns}, {swAsk.ElapsedMilliseconds} ms")
                    Dim recovered = False
                    Dim swRec = Stopwatch.StartNew()
                    While swRec.ElapsedMilliseconds < 2500 AndAlso Not recovered
                        recovered = AppHost.AskWindow(standInHwnd, MsgAnswer, 250)
                        If Not recovered Then Thread.Sleep(50)
                    End While
                    check("activation:receiver-recovers", recovered, $"{swRec.ElapsedMilliseconds} ms")
                Finally
                    PostMessage(standInHwnd, MsgQuit, IntPtr.Zero, IntPtr.Zero)
                    standInThread.Join(2000)
                End Try
            Else
                check("activation:hwndsource-standin", False, "stand-in failed to start")
            End If

            ' 7. Pure WPF MenuIcons: menu-icons write + ICO decode + mono/plated parity.
            Dim iconOutDir = Path.Combine(tempDir, "menu_icons")
            Directory.CreateDirectory(iconOutDir)
            Dim iconWriteCode = Program.RunToolingForTest({"filedo_wpf.exe", "menu-icons", "write", "--out", iconOutDir})
            check("menu-icons:cli-write-exit-0", iconWriteCode = 0, $"code={iconWriteCode}")

            For Each id In MenuIcons.AllIds
                Dim outFile = Path.Combine(iconOutDir, id & ".ico")
                Dim writtenBytes = If(File.Exists(outFile), File.ReadAllBytes(outFile), Nothing)
                Dim embeddedBytes = MenuIcons.EmbeddedIco(id)
                Dim decodedWritten = If(writtenBytes IsNot Nothing, MenuIcons.ReadIco(writtenBytes), New Dictionary(Of Integer, BgraImage)())
                Dim decodedEmbedded = If(embeddedBytes IsNot Nothing, MenuIcons.ReadIco(embeddedBytes), New Dictionary(Of Integer, BgraImage)())
                Dim hasAll8 = MenuIcons.Sizes.All(Function(sz) decodedWritten.ContainsKey(sz) AndAlso decodedEmbedded.ContainsKey(sz))
                Dim formatOk = True
                If MenuIcons.IsPlated(id) Then
                    Dim badSizes As New List(Of String)()
                    For Each sz In MenuIcons.Sizes
                        Dim img As BgraImage = Nothing
                        If Not decodedWritten.TryGetValue(sz, img) Then
                            badSizes.Add(sz.ToString())
                            Continue For
                        End If
                        Dim plate = MenuIcons.PlateRect(sz)
                        Dim ratio = MenuIcons.PlateGlyphSquare(sz).Width / CDbl(plate.Width)
                        Dim cb, cg, cr, ca, kb, kg, kr, ka As Byte
                        img.GetPixel(sz \ 2, sz \ 2, cb, cg, cr, ca)
                        img.GetPixel(0, 0, kb, kg, kr, ka)
                        Dim plateCol = ThemePalette.AppIconPlate
                        Dim inkCol = ThemePalette.AppIconInk
                        Dim platePx = 0, inkPx = 0
                        For y = 0 To sz - 1
                            For x = 0 To sz - 1
                                Dim pb, pg, pr, pa As Byte
                                img.GetPixel(x, y, pb, pg, pr, pa)
                                If pa = 255 Then
                                    If Math.Abs(CInt(pr) - plateCol.R) <= 3 AndAlso Math.Abs(CInt(pg) - plateCol.G) <= 3 AndAlso Math.Abs(CInt(pb) - plateCol.B) <= 3 Then platePx += 1
                                    If Math.Abs(CInt(pr) - inkCol.R) <= 3 AndAlso Math.Abs(CInt(pg) - inkCol.G) <= 3 AndAlso Math.Abs(CInt(pb) - inkCol.B) <= 3 Then inkPx += 1
                                End If
                            Next
                        Next
                        If ca <> 255 OrElse ka <> 0 OrElse platePx * 4 < sz * sz OrElse inkPx * 50 < sz * sz OrElse ratio < 0.55 OrElse ratio > 0.65 Then
                            badSizes.Add($"{sz}:ca={ca},ka={ka},p={platePx},i={inkPx},r={ratio:0.00}")
                        End If
                    Next
                    Dim genericBytes = MenuIcons.EmbeddedIco(MenuIcons.PlatedGlyphId(id))
                    Dim notGeneric = writtenBytes IsNot Nothing AndAlso genericBytes IsNot Nothing AndAlso Not writtenBytes.SequenceEqual(genericBytes)
                    Dim contrast = ThemePalette.ContrastRatio(ThemePalette.AppIconInk, ThemePalette.AppIconPlate)
                    check("menu-icons:plated:" & id,
                          hasAll8 AndAlso badSizes.Count = 0 AndAlso notGeneric AndAlso contrast >= 3.0,
                          $"sizes=8, contrast={contrast:0.00}, issues={String.Join(";", badSizes)}")
                Else
                    Dim worstDelta = 0
                    Dim offToneTotal = 0
                    Dim lowInkSizes As New List(Of String)()
                    Dim tone = MenuIcons.Tone
                    For Each sz In MenuIcons.Sizes
                        Dim wImg As BgraImage = Nothing, eImg As BgraImage = Nothing
                        If Not decodedWritten.TryGetValue(sz, wImg) OrElse Not decodedEmbedded.TryGetValue(sz, eImg) Then
                            formatOk = False
                            Continue For
                        End If
                        Dim inked = 0
                        For y = 0 To sz - 1
                            For x = 0 To sz - 1
                                Dim wb, wg, wr, wa, eb, eg, er, ea As Byte
                                wImg.GetPixel(x, y, wb, wg, wr, wa)
                                eImg.GetPixel(x, y, eb, eg, er, ea)
                                worstDelta = Math.Max(worstDelta, Math.Abs(CInt(wa) - CInt(ea)))
                                If wa > 0 Then
                                    inked += 1
                                    If wa >= 32 AndAlso (Math.Abs(CInt(wr) - tone.R) > 3 OrElse Math.Abs(CInt(wg) - tone.G) > 3 OrElse Math.Abs(CInt(wb) - tone.B) > 3) Then
                                        offToneTotal += 1
                                    End If
                                End If
                            Next
                        Next
                        If inked * 16 < sz * sz Then lowInkSizes.Add($"{sz}:{inked}")
                    Next
                    check("menu-icons:mono:" & id,
                          hasAll8 AndAlso formatOk AndAlso offToneTotal = 0 AndAlso lowInkSizes.Count = 0,
                          $"offTone={offToneTotal}, maxAlphaDeltaVsGdi={worstDelta}, lowInk={lowInkSizes.Count}")
                End If
            Next

            ' 8. Global exception safety: Problems.Cause strips raw exception messages.
            Dim rawCause = Problems.Cause(New InvalidOperationException("RAW_INTERNAL_DETAIL_DO_NOT_SHOW"))
            check("runtime:problems-no-raw-exception",
                  Not String.IsNullOrWhiteSpace(rawCause) AndAlso Not rawCause.Contains("RAW_INTERNAL_DETAIL_DO_NOT_SHOW"),
                  rawCause)

        Catch ex As Exception
            failures.Add("unhandled: " & ex.ToString())
            Console.WriteLine("FAIL  unhandled - " & ex.GetType().Name)
        Finally
            Try
                If Directory.Exists(tempDir) Then Directory.Delete(tempDir, True)
            Catch
            End Try
            ShellSettings.ValuesForTest = savedValues
            PackagingInfo.OverrideForTest = savedPkg
            DiskProbe.Enabled = savedDiskProbe
            DriveHealthProbe.Enabled = savedDriveHealth
            StartupRegistration.RunPathOverride = savedRunPath
            FileDoKitHost.HelpIndexOpenerForTest = savedOpener
            TrayIcon.BalloonSinkForTest = savedBalloon
            DiskManagerController.SyntheticSnapshotForTest = savedSynthSnap
            DiskManagerController.SuppressReadsForTest = savedSuppressReads
            DiskManagerController.SuppressWelcomeForTest = savedSuppressWelcome
            If ownsHost Then kitHost?.Dispose()
        End Try

        If failures.Count = 0 Then
            Console.WriteLine($"verify-phase4: PASS ({passCount} checks)")
            Return 0
        Else
            Console.WriteLine($"verify-phase4: FAIL ({failures.Count} failures, {passCount} passed)")
            Return 1
        End If
    End Function

End Module
