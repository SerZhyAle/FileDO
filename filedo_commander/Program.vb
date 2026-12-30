Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Threading

' Entry point of filedo_commander.exe (FILEDO-0399). Several Commander windows may run at once:
' there is no single-instance lock, each start opens its own window over the same settings folder.
'
'   filedo_commander.exe              open a window
'   filedo_commander.exe --selftest   run the self-test, write filedo_commander_selftest.log, exit 0/1
'   filedo_commander.exe selftest run the same, verb spelling
'   filedo_commander.exe --selftest colour-lab   the colour lab alone (FILEDO-0586)
'   filedo_commander.exe --selftest addons       the add-on host suite alone (FILEDO-1528)
'   filedo_commander.exe --selftest schemes      the scheme contrast/export/import/Far/TC tab-title suite alone (FILEDO-1526)
'   filedo_commander.exe --selftest fact-columns the built-in fact columns & FactReader adapter suite alone (FILEDO-1531)
'   filedo_commander.exe --selftest m7-settings  the M7 Settings pages suite alone (FILEDO-1535)
'   filedo_commander.exe --selftest tc-diff      the repeatable TC diff and Open-in-TC suite alone (FILEDO-1537)
'   filedo_commander.exe --selftest col-integration the column-value integration suite alone (FILEDO-1533)
'   filedo_commander.exe --selftest declared-actions the APP-COMMANDS 0.9 fileAction suite alone (FILEDO-1544)
'   filedo_commander.exe --selftest exchange-connection the exchange single-owner connection lifecycle suite alone (FILEDO-1564)
'   filedo_commander.exe --selftest exchange-cli the headless exchange CLI verbs suite alone (FILEDO-1590)
'   filedo_commander.exe --selftest exchange-circle the personal-access circle core and words suite alone (FILEDO-1648)
'   filedo_commander.exe --selftest exchange-link the single-act link window, SAS prompt, ids and words suite alone (FILEDO-1649)
'   filedo_commander.exe --selftest my-devices   the My devices window, removal and join-notice suite alone (FILEDO-1650)
'   filedo_commander.exe --selftest exchange-local-handover the same-PC auto-join, handover server and persistent Undo suite alone (FILEDO-1651)
'   filedo_commander.exe --selftest exchange-offered the personal-mode offered-storage model suite alone (FILEDO-1656)
'   filedo_commander.exe --selftest offered-folders  the offered-folders window, entries and publish redirect suite alone (FILEDO-1657)
'   filedo_commander.exe --selftest exchange-remote the remote exchange rename and probe checks alone (FILEDO-1624)
'   filedo_commander.exe --selftest sort-filter  parallel PanelSort and 100k filter checks alone (FILEDO-2036)
'   filedo_commander.exe --selftest viewer       text viewer sibling cache, Span byte search and async search checks alone (FILEDO-2038)
'   filedo_commander.exe --selftest branch-view  branch view progressive batching, 50k timing and final sort checks alone (FILEDO-2037)
'   filedo_commander.exe --selftest columns      column views, cross-refresh cache and SSD parallel fill checks alone (FILEDO-2043)
'   filedo_commander.exe --selftest multi-rename multi-rename speed, 1,000-plan parity and debounce checks alone (FILEDO-1988)
'   filedo_commander.exe --selftest archives     zip forward-parse speed/parity and multi-file extract checks alone (FILEDO-1988)
'   filedo_commander.exe --selftest runs-store   run store isolation, hosted settle/prune and LastUndoable speed checks alone (FILEDO-1989)
'   filedo_commander.exe --probe-remote-exchange --out <report.json> ...   headless remote exchange resource probe (FILEDO-1624)
'   filedo_commander.exe commands --json [--lang <tag>]   the embedded remote verb manifest (CommanderManifest.vb, FILEDO-0787)
'   filedo_commander.exe exchange status|sign-in|sign-out ...   local-only headless exchange CLI (ExchangeCli.vb, FILEDO-1590)
'   filedo_commander.exe show --page external-control   open External control (WINDOW.md section 2 item 9, FILEDO-0791)
'   filedo_commander.exe --measure <out.json> ...   the measured list scene (MeasureScene.vb, FILEDO-0400)
'   filedo_commander.exe --measure-start <out.json> time from start to the first drawn window
'   filedo_commander.exe --find-programs <out.json>  find the owner's programs, write name, version, source (FILEDO-0405)
'   filedo_commander.exe --tc-preview <out.json> [folder]  read Total Commander's settings (read-only), write counts only (FILEDO-0406)
'   filedo_commander.exe --addon-fake <folder>   the self-test's fake add-on (AddonServer.vb, FILEDO-0449)
'   filedo_commander.exe --addon-sample [folder] the sample add-on for all 4 kinds (SampleAddon.vb, FILEDO-1528)
'   filedo_commander.exe --addon-image          starter picture facts column add-on (StarterColumnAddons.vb, FILEDO-1534)
'   filedo_commander.exe --addon-video          starter video facts column add-on (StarterColumnAddons.vb, FILEDO-1534)
'   filedo_commander.exe --addon-doc            starter document facts column add-on (StarterColumnAddons.vb, FILEDO-1534)
'   filedo_commander.exe --addon-phone [--fake-device <folder>]   the phone add-on (PhoneAddon.vb, FILEDO-0450)
'   filedo_commander.exe --help-capture <page> --out <file.png> ...   one help picture (HelpCaptureScene.vb, FILEDO-0500)
'   filedo_commander.exe --help-capture-batch <manifest.json>   many help pictures in one run (HelpCaptureScene.vb, FILEDO-1772)
'   filedo_commander.exe --help-walk <log>   F1 on the jobs surfaces, real windows (HelpWalk.vb, FILEDO-0564)
Public Module Program

    Public Const ShowPageExternalControl As String = "external-control"

    ' Result of parsing "show --page <name>": Handled = True when args(0) is "show";
    ' ExitCode = 0 with Page set, or ExitCode = 10 with ErrorText on invalid syntax/page.
    Friend NotInheritable Class ShowPageParseResult
        Public Property Handled As Boolean
        Public Property ExitCode As Integer
        Public Property Page As String = ""
        Public Property ErrorText As String = ""
    End Class

    Friend Function ParseShowPage(args As String()) As ShowPageParseResult
        If args Is Nothing OrElse args.Length = 0 OrElse Not String.Equals(args(0), "show", StringComparison.OrdinalIgnoreCase) Then
            Return New ShowPageParseResult() With {.Handled = False}
        End If
        Dim page As String = Nothing
        Dim i = 1
        While i < args.Length
            Dim a = If(args(i), "")
            If String.Equals(a, "--page", StringComparison.OrdinalIgnoreCase) Then
                i += 1
                If i >= args.Length OrElse String.IsNullOrWhiteSpace(args(i)) Then
                    Return New ShowPageParseResult() With {.Handled = True, .ExitCode = 10,
                                                            .ErrorText = "show: --page needs a page name (such as external-control)."}
                End If
                page = args(i).Trim()
            ElseIf String.Equals(a, CommanderPlace.SettingsArgument, StringComparison.OrdinalIgnoreCase) Then
                i += 1
                If i >= args.Length OrElse String.IsNullOrWhiteSpace(args(i)) Then
                    Return New ShowPageParseResult() With {.Handled = True, .ExitCode = 10,
                                                            .ErrorText = "show: --settings needs a folder path."}
                End If
            Else
                Return New ShowPageParseResult() With {.Handled = True, .ExitCode = 10,
                                                        .ErrorText = "show: unknown option " & a & "."}
            End If
            i += 1
        End While
        If Not String.Equals(page, ShowPageExternalControl, StringComparison.OrdinalIgnoreCase) Then
            Return New ShowPageParseResult() With {.Handled = True, .ExitCode = 10,
                                                    .ErrorText = "show: expected --page external-control."}
        End If
        Return New ShowPageParseResult() With {.Handled = True, .ExitCode = 0, .Page = ShowPageExternalControl}
    End Function

    <STAThread>
    Public Function Main(args As String()) As Integer
        If IsSelfTest(args) Then Return SelfTest.Run(args.Contains("colour-lab"), args.Contains("addons"), args.Contains("schemes"), args.Contains("fact-columns"), args.Contains("declared-actions"), args.Contains("m7-settings"), args.Contains("tc-diff"), args.Contains("col-integration"), args.Contains("exchange-connection"), args.Contains("exchange-remote"), args.Contains("exchange-cli"), args.Contains("exchange-circle"), args.Contains("exchange-link"), args.Contains("my-devices"), args.Contains("exchange-local-handover"), args.Contains("exchange-offered"), args.Contains("offered-folders"), args.Contains("sort-filter"), args.Contains("viewer"), args.Contains("branch-view"), args.Contains("columns"), args.Contains("multi-rename"), args.Contains("archives"), args.Contains("runs-store"))
        ' FILEDO-0432: the self-test's fake program records the arguments it receives.
        If args.Length >= 2 AndAlso String.Equals(args(0), "--record-args", StringComparison.Ordinal) Then Return SelfTestUserCommands.RecordArgs(args)
        ' FILEDO-0445: the self-test's fake 7-Zip records its arguments and answers a recorded listing.
        If args.Length >= 2 AndAlso String.Equals(args(0), SelfTestSevenZip.FakeSwitch, StringComparison.Ordinal) Then Return SelfTestSevenZip.Fake(args)
        ' FILEDO-0449: the self-test's fake add-on serves a folder over the add-on channel.
        If AddonServer.IsFake(args) Then Return AddonServer.Run(args)
        ' FILEDO-0450: the phone add-on (or its fake device for the self-test).
        If PhoneAddon.IsPhone(args) Then Return PhoneAddon.Run(args)
        ' FILEDO-1528: the sample add-on for self-tests and release proof.
        If SampleAddon.IsSample(args) Then Return SampleAddon.Run(args)
        ' FILEDO-1534: starter out-of-process column add-ons (image, video, doc).
        Dim starterExit = 0
        If StarterColumnAddons.TryRun(args, starterExit) Then Return starterExit
        If MeasureScene.IsMeasure(args) Then Return MeasureScene.Run(args)
        If HelpCaptureScene.IsCapture(args) Then Return HelpCaptureScene.Run(args)
        If HelpCaptureScene.IsBatch(args) Then Return HelpCaptureScene.RunBatch(args)
        If args.Length > 0 AndAlso String.Equals(args(0), HelpCaptureScene.WalkSwitch, StringComparison.Ordinal) Then Return HelpCaptureScene.RunWalk(args)
        ' FILEDO-0787: the local read-only manifest listing (commands --json [--lang <tag>]); no settings written, no window.
        If args.Length >= 1 AndAlso String.Equals(args(0), "commands", StringComparison.OrdinalIgnoreCase) Then Return CommanderManifest.Run(args)
        ' FILEDO-1590: local-only headless exchange CLI verbs (status, sign-in, sign-out); no window created.
        If ExchangeCli.IsExchangeCommand(args) Then Return ExchangeCli.Run(args)
        ' FILEDO-0791: "show --page external-control" (WINDOW.md section 2 item 9); changes no setting.
        Dim showPage = ParseShowPage(args)
        If showPage.Handled AndAlso showPage.ExitCode <> 0 Then
            Console.Error.WriteLine(showPage.ErrorText)
            Return showPage.ExitCode
        End If
        Dim openExternalControl = showPage.Handled AndAlso String.Equals(showPage.Page, ShowPageExternalControl, StringComparison.Ordinal)
        If args.Length = 2 AndAlso String.Equals(args(0), "--find-programs", StringComparison.OrdinalIgnoreCase) Then Return FindPrograms(args(1))
        If args.Length >= 2 AndAlso args.Length <= 3 AndAlso String.Equals(args(0), "--tc-preview", StringComparison.OrdinalIgnoreCase) Then Return TcPreview(args(1), If(args.Length = 3, args(2), Nothing))
        ' FILEDO-1624: headless remote exchange resource probe (zero visible windows, PIN via env only).
        If ExchangeRemoteProbe.IsProbe(args) Then Return ExchangeRemoteProbe.Run(args)

        Dim app As New Application() With {.ShutdownMode = ShutdownMode.OnMainWindowClose}
        AddHandler app.DispatcherUnhandledException, AddressOf OnUnhandled
        AddHandler app.SessionEnding, AddressOf OnSessionEnding
        ' FILEDO-0470: "--settings <folder>" (the administrator restart keeps the folder in use).
        ' FILEDO-0644: parse --settings <folder> and 0-2 positional folder arguments independently.
        Dim settingsDir = SettingsArgumentValue(args)
        Dim chosenSettings = settingsDir IsNot Nothing
        Dim store = If(chosenSettings, New SettingsStore(settingsDir), SettingsStore.OpenDefault())
        CommanderTemp.Choose(store.PcPart.GetString(CommanderTemp.FolderSetting, ""))
        ' FILEDO-0508: a folder from Explorer's "Open in FileDO Commander" always gets a window of its
        ' own, so the folder is never lost in a hand-over to a running one.
        Dim folders = If(openExternalControl, Array.Empty(Of String)(), FolderArguments(args))
        Dim leftFolder = If(folders.Length >= 1, folders(0), Nothing)
        Dim rightFolder = If(folders.Length >= 2, folders(1), Nothing)
        If Not openExternalControl AndAlso leftFolder Is Nothing AndAlso CommanderPlace.OneWindow(store) AndAlso CommanderPlace.ForwardToRunning() Then Return 0
        System.Threading.Tasks.Task.Run(Sub() CommanderTemp.SweepOrphanedDeviceCopies())
        RegisterForUpdateRestart(If(chosenSettings, store.Folder, Nothing))
        ' FILEDO-0471: asked before the window writes anything.
        Dim firstStart = FirstStartScreen.IsDue(store)
        Dim window As New CommanderWindow(store) With {.FindProgramsOnStart = True, .FirstStartDue = firstStart, .OpenFolder = leftFolder, .OpenRightFolder = rightFolder, .ShowExternalControlOnStart = openExternalControl}
        Try
            Return app.Run(window)
        Finally
            ExchangeLocalHandover.StopForExit()
            ExchangeConnection.StopForExit()
            AddonRegistry.StopAll()
        End Try
    End Function

    Friend Function SettingsArgumentValue(args As String()) As String
        If args Is Nothing Then Return Nothing
        For i = 0 To args.Length - 2
            If String.Equals(args(i), CommanderPlace.SettingsArgument, StringComparison.OrdinalIgnoreCase) Then
                Dim raw = args(i + 1).Trim().Trim(""""c)
                If raw.Length = 0 Then Return Nothing
                Try
                    Return Path.GetFullPath(raw)
                Catch
                    Return Nothing
                End Try
            End If
        Next
        Return Nothing
    End Function

    ' Positional folder arguments: 0, 1 (active panel, Explorer's "Open in FileDO Commander":
    ' "<dir>\filedo_commander.exe" "%V"), or 2 (left and right panels, FILEDO-0644).
    ' Explorer hands a drive root over as C:\" (the backslash escapes the closing quote), so a
    ' trailing quote is dropped and a bare drive gets its backslash back.
    Friend Function FolderArguments(args As String()) As String()
        If args Is Nothing OrElse args.Length = 0 Then Return Array.Empty(Of String)()
        Dim result As New List(Of String)(2)
        Dim i = 0
        While i < args.Length
            If String.Equals(args(i), CommanderPlace.SettingsArgument, StringComparison.OrdinalIgnoreCase) Then
                i += 2
                Continue While
            End If
            Dim normalized = NormalizeFolderArg(args(i))
            If normalized IsNot Nothing Then
                result.Add(normalized)
                If result.Count = 2 Then Exit While
            End If
            i += 1
        End While
        Return result.ToArray()
    End Function

    Friend Function FolderArgument(args As String()) As String
        Dim folders = FolderArguments(args)
        Return If(folders.Length = 1, folders(0), Nothing)
    End Function

    Private Function NormalizeFolderArg(arg As String) As String
        If arg Is Nothing Then Return Nothing
        Dim raw = arg.Trim().Trim(""""c)
        If raw.Length = 0 OrElse raw.StartsWith("-", StringComparison.Ordinal) Then Return Nothing
        If raw.Length = 2 AndAlso raw(1) = ":"c Then raw &= "\"
        Try
            Dim full = Path.GetFullPath(raw)
            ' FILEDO-1410: a network folder is not probed here - an unreachable computer holds the answer
            ' for about 20 s before any window exists. The panel reads it off the UI thread and shows
            ' its own message with Retry.
            If IsNetworkFolder(full) Then Return full
            Return If(Directory.Exists(full), full, Nothing)
        Catch
            Return Nothing
        End Try
    End Function

    ' A share ("\\computer\share..") or a folder on a mapped network drive; neither answer asks the network.
    Friend Function IsNetworkFolder(full As String) As Boolean
        Dim root = If(Path.GetPathRoot(full), "")
        If root.StartsWith("\\?\", StringComparison.Ordinal) OrElse root.StartsWith("\\.\", StringComparison.Ordinal) Then Return False
        If root.StartsWith("\\", StringComparison.Ordinal) Then Return root.TrimStart("\"c).TrimEnd("\"c).Contains("\"c)
        Return root.Length = 3 AndAlso New DriveInfo(root).DriveType = DriveType.Network
    End Function

    ' FILEDO-0508: an update of FileDO closes Commander through Windows' Restart Manager (always, on a
    ' quiet install). Registered here, Windows starts it again once the update is done, with the same
    ' settings folder; each window then reopens its saved panels (WindowSlot) and lists any FileDO run
    ' the update cut off (FILEDO-0404). Only after an update: not after a crash, a hang or a reboot.
    Private Const RestartNoCrash As Integer = 1
    Private Const RestartNoHang As Integer = 2
    Private Const RestartNoReboot As Integer = 8

    <Runtime.InteropServices.DllImport("kernel32.dll", CharSet:=Runtime.InteropServices.CharSet.Unicode)>
    Private Function RegisterApplicationRestart(commandLine As String, flags As Integer) As Integer
    End Function

    Private Sub RegisterForUpdateRestart(settingsFolder As String)
        Try
            Dim line = If(settingsFolder Is Nothing, "", CommanderPlace.SettingsArgument & " """ & settingsFolder & """")
            RegisterApplicationRestart(line, RestartNoCrash Or RestartNoHang Or RestartNoReboot)
        Catch
            ' Without the registration Commander simply stays closed after an update.
        End Try
    End Sub

    ' Windows ends the session, or an update closes Commander: every window keeps its panels first.
    Private Sub OnSessionEnding(sender As Object, e As SessionEndingCancelEventArgs)
        For Each w In Application.Current.Windows.OfType(Of CommanderWindow)().ToList()
            Try
                w.SaveOnClose()
            Catch ex As Exception
                CommanderAppData.LogSaveFailure("SessionEnding", "", ex)
            End Try
        Next
    End Sub

    Friend Function IsSelfTest(args As String()) As Boolean
        If args Is Nothing OrElse args.Length = 0 Then Return False
        If args.Any(Function(a) String.Equals(a, "--selftest", StringComparison.OrdinalIgnoreCase)) Then Return True
        Return args.Length >= 2 AndAlso
               String.Equals(args(0), "selftest", StringComparison.OrdinalIgnoreCase) AndAlso
               String.Equals(args(1), "run", StringComparison.OrdinalIgnoreCase)
    End Function

    ' A read-only search: no settings written, no private path in the output (only name, version, source).
    Private Function FindPrograms(outFile As String) As Integer
        Dim found = New ProgramFinder(New FinderSources()).FindAll()
        Dim arr As New System.Text.Json.Nodes.JsonArray()
        For Each f In found
            Dim copies As New System.Text.Json.Nodes.JsonArray()
            For Each c In f.Copies
                copies.Add(New System.Text.Json.Nodes.JsonObject From {{"source", c.Source.ToString()}, {"version", c.Version}, {"callable", c.Callable}, {"running", c.Running}, {"inUse", c Is f.InUse}})
            Next
            arr.Add(New System.Text.Json.Nodes.JsonObject From {{"program", f.Program.Name}, {"installed", f.Installed}, {"answered", f.Probe.Answered}, {"timedOut", f.Probe.TimedOut}, {"commandSet", f.Probe.CommandSet}, {"verbs", f.Probe.Verbs.Count}, {"copies", copies}})
        Next
        File.WriteAllText(outFile, arr.ToJsonString(New System.Text.Json.JsonSerializerOptions With {.WriteIndented = True}))
        Return 0
    End Function

    ' Reads Total Commander's settings without writing anything there or in Commander's settings; the
    ' output holds counts only (no hotlist name, no path). Exit 0 read, 2 not found, 3 refused.
    Private Function TcPreview(outFile As String, pointed As String) As Integer
        Dim main = If(pointed Is Nothing, TcFolder.Find(), TcFolder.MainFileIn(pointed))
        Dim result As New System.Text.Json.Nodes.JsonObject()
        Dim code = 0
        If main Is Nothing Then
            result("problem") = "Total Commander's settings file was not found."
            code = 2
        Else
            Dim problem As String = Nothing
            Dim s = TcReader.Read(main, ActionRegistry.Create(), problem)
            If s Is Nothing Then
                result("problem") = problem
                code = 3
            Else
                result = TcTakeover.Counts(s)
                Dim schemeProblem As String = Nothing
                result("schemeBuilt") = TcTakeover.BuildSchemeJson(s, schemeProblem) IsNot Nothing
                ' FILEDO-0436: the bars and user commands, counts only.
                Dim barProblem As String = Nothing
                Dim barSet = TcBarReader.Read(main, barProblem)
                If barSet IsNot Nothing Then result("bars") = barSet.Counts() Else result("barsProblem") = barProblem
            End If
        End If
        File.WriteAllText(outFile, result.ToJsonString(New System.Text.Json.JsonSerializerOptions With {.WriteIndented = True}))
        Return code
    End Function

    ' Crash log path inside Commander's per-user folder (redirected by FILEDO_APP_DATA_DIR).
    Friend Function CrashLogPath() As String
        Return Path.Combine(CommanderAppData.CommanderRoot(), "filedo_commander_errors.log")
    End Function

    ' No exception text on screen: the cause goes to a log in the per-user folder and the program ends.
    Private Sub OnUnhandled(sender As Object, e As DispatcherUnhandledExceptionEventArgs)
        Try
            Dim logFile = CrashLogPath()
            Directory.CreateDirectory(Path.GetDirectoryName(logFile))
            File.AppendAllText(logFile,
                               DateTime.Now.ToString("yyyy-MM-dd HH:mm:ss") & " " & e.Exception.ToString() & Environment.NewLine)
        Catch
        End Try
        e.Handled = True
        Application.Current?.Shutdown(1)
    End Sub

End Module
