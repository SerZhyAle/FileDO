Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Text.Json.Nodes

' filedo_commander.exe --selftest (FILEDO-0399): proves the settings round-trip in a scratch folder
' (shared part and per-PC part, atomic writes), that language and light/dark come from FileDO's own
' values, and that the window builds with its placeholder rows. It writes no registry value (FileDO's
' values are answered from SharedPrefs.ValuesForTest) and shows no window. FILEDO-0400 adds the panel
' list: its sort order, keys and marks, the UI Automation names in five languages, and the folder
' reader on a scratch folder (cancel included). FILEDO-0401 adds the panels (SelfTestPanels.vb), FILEDO-0402 the actions, keys and command line (SelfTestKeys.vb), FILEDO-0429 the bars
' and user commands (SelfTestBars.vb). The log goes beside the
' exe as filedo_commander_selftest.log; exit 0 = every check passed, 1 = at least one failed.
Friend Module SelfTest

    Private ReadOnly Log As New StringBuilder()
    Private Passed As Integer
    Private Failed As Integer

    ' A panel lists its folder on a worker thread: pump the dispatcher until it has arrived.
    Friend Sub PumpUntilListed(host As PanelHost, folder As String)
        Dim waited = Diagnostics.Stopwatch.StartNew()
        While Not (String.Equals(host.View.Folder, folder, StringComparison.OrdinalIgnoreCase) AndAlso
                   (host.View.MessageState Is Nothing OrElse host.View.MessageState = "empty")) AndAlso
              waited.ElapsedMilliseconds < 3000
            Dim frame As New System.Windows.Threading.DispatcherFrame()
            System.Windows.Threading.Dispatcher.CurrentDispatcher.BeginInvoke(
                System.Windows.Threading.DispatcherPriority.Background, Sub() frame.Continue = False)
            System.Windows.Threading.Dispatcher.PushFrame(frame)
            Threading.Thread.Sleep(10)
        End While
    End Sub

    Friend Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        If ok Then Passed += 1 Else Failed += 1
        Log.AppendLine(If(ok, "PASS  ", "FAIL  ") & name & If(String.IsNullOrEmpty(detail), "", " - " & detail))
    End Sub

    Private Const EventObjectShow As UInteger = &H8002UI
    Private Const WinEventOutOfContext As UInteger = 0UI
    Private Const ObjIdWindow As Integer = 0
    Private Const ChildIdSelf As Integer = 0

    Private Delegate Sub WinEventDelegate(hWinEventHook As IntPtr, eventType As UInteger, hwnd As IntPtr,
                                          idObject As Integer, idChild As Integer, dwEventThread As UInteger,
                                          dwmsEventTime As UInteger)
    Private Delegate Function EnumWindowsProc(hwnd As IntPtr, lParam As IntPtr) As Boolean

    <DllImport("user32.dll")>
    Private Function SetWinEventHook(eventMin As UInteger, eventMax As UInteger, hmodWinEventProc As IntPtr,
                                     lpfnWinEventProc As WinEventDelegate, idProcess As UInteger,
                                     idThread As UInteger, dwFlags As UInteger) As IntPtr
    End Function

    <DllImport("user32.dll")>
    Private Function UnhookWinEvent(hWinEventHook As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function EnumWindows(lpEnumFunc As EnumWindowsProc, lParam As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function IsWindowVisible(hwnd As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function GetParent(hwnd As IntPtr) As IntPtr
    End Function

    <DllImport("user32.dll")>
    Private Function GetWindowThreadProcessId(hwnd As IntPtr, ByRef processId As UInteger) As UInteger
    End Function

    <DllImport("user32.dll", CharSet:=CharSet.Unicode)>
    Private Function GetClassName(hwnd As IntPtr, lpClassName As StringBuilder, nMaxCount As Integer) As Integer
    End Function

    <DllImport("user32.dll", CharSet:=CharSet.Unicode)>
    Private Function GetWindowText(hwnd As IntPtr, lpString As StringBuilder, nMaxCount As Integer) As Integer
    End Function

    <DllImport("kernel32.dll")>
    Private Function GetCurrentProcessId() As UInteger
    End Function

    Private Function DescribeWindow(hwnd As IntPtr) As String
        Dim cls As New StringBuilder(128)
        Dim title As New StringBuilder(256)
        GetClassName(hwnd, cls, cls.Capacity)
        GetWindowText(hwnd, title, title.Capacity)
        Return cls.ToString() & ":" & title.ToString()
    End Function

    ' One group of checks: an exception fails that group by name, and the later groups still run.
    Private Sub Guarded(group As String, checks As Action)
        Try
            checks()
        Catch ex As Exception
            Check("selftest:no-exception:" & group, False, ex.GetType().Name & ": " & ex.Message)
        End Try
    End Sub

    ' labOnly: the colour lab alone ("--selftest colour-lab", FILEDO-0586), its direct 5 s run.
    ' addonsOnly: the add-on host checks alone ("--selftest addons", FILEDO-1528).
    ' schemesOnly: the scheme contrast/export/import/Far/TC tab-title checks alone ("--selftest schemes", FILEDO-1526).
    ' factColumnsOnly: the built-in FileDO fact column and FactReader adapter checks alone ("--selftest fact-columns", FILEDO-1531).
    ' declaredActionsOnly: the APP-COMMANDS 0.9 fileAction model, discovery, probe and cache v3 checks alone ("--selftest declared-actions", FILEDO-1544).
    ' m7SettingsOnly: the M7 Settings pages checks alone ("--selftest m7-settings", FILEDO-1535).
    ' tcDiffOnly: the repeatable TC diff and Open-in-TC checks alone ("--selftest tc-diff", FILEDO-1537).
    ' colIntegrationOnly: the column-value integration checks across Search, Multi-rename and colour rules alone ("--selftest col-integration", FILEDO-1533).
    ' exchangeConnectionOnly: the exchange static and single-owner connection lifecycle checks alone ("--selftest exchange-connection", FILEDO-1564).
    ' exchangeCliOnly: the headless exchange CLI verbs checks alone ("--selftest exchange-cli", FILEDO-1590).
    ' exchangeCircleOnly: the personal-access circle core and words checks alone ("--selftest exchange-circle", FILEDO-1648).
    ' exchangeLinkOnly: the single-act link window, SAS prompt, ids and refusal words checks alone ("--selftest exchange-link", FILEDO-1649).
    ' myDevicesOnly: the My devices window, account-bound removal and join-notice checks alone ("--selftest my-devices", FILEDO-1650).
    ' exchangeLocalHandoverOnly: the same-PC auto-join, handover server and persistent Undo checks alone ("--selftest exchange-local-handover", FILEDO-1651).
    ' exchangeOfferedOnly: the personal-mode offered-storage model without Share Manager ("--selftest exchange-offered", FILEDO-1656).
    ' offeredFoldersOnly: the "What is open to my devices" window, entries and publish redirect ("--selftest offered-folders", FILEDO-1657).
    ' exchangeRemoteOnly: the remote exchange rename and fake-mode probe checks alone ("--selftest exchange-remote", FILEDO-1624).
    ' sortFilterOnly: parallel PanelSort and 100k filter checks alone ("--selftest sort-filter", FILEDO-2036).
    ' viewerOnly: text viewer sibling cache, Span byte search and async search checks alone ("--selftest viewer", FILEDO-2038).
    ' branchViewOnly: branch view progressive batching, 50k timing and final sort checks alone ("--selftest branch-view", FILEDO-2037).
    ' columnsOnly: column views, cross-refresh cache and SSD parallel fill checks alone ("--selftest columns", FILEDO-2043).
    ' multiRenameOnly: multi-rename speed, 1,000-plan parity and debounce checks alone ("--selftest multi-rename", FILEDO-1988).
    ' archivesOnly: zip forward-parse speed/parity and multi-file extract checks alone ("--selftest archives", FILEDO-1988).
    ' runsStoreOnly: run store isolation, dead/live hosted settle/prune and 1,000-record LastUndoable speed checks alone ("--selftest runs-store", FILEDO-1989).
    Public Function Run(Optional labOnly As Boolean = False, Optional addonsOnly As Boolean = False, Optional schemesOnly As Boolean = False, Optional factColumnsOnly As Boolean = False, Optional declaredActionsOnly As Boolean = False, Optional m7SettingsOnly As Boolean = False, Optional tcDiffOnly As Boolean = False, Optional colIntegrationOnly As Boolean = False, Optional exchangeConnectionOnly As Boolean = False, Optional exchangeRemoteOnly As Boolean = False, Optional exchangeCliOnly As Boolean = False, Optional exchangeCircleOnly As Boolean = False, Optional exchangeLinkOnly As Boolean = False, Optional myDevicesOnly As Boolean = False, Optional exchangeLocalHandoverOnly As Boolean = False, Optional exchangeOfferedOnly As Boolean = False, Optional offeredFoldersOnly As Boolean = False, Optional sortFilterOnly As Boolean = False, Optional viewerOnly As Boolean = False, Optional branchViewOnly As Boolean = False, Optional columnsOnly As Boolean = False, Optional multiRenameOnly As Boolean = False, Optional archivesOnly As Boolean = False, Optional runsStoreOnly As Boolean = False) As Integer
        Log.Clear()
        Passed = 0
        Failed = 0
        Dim savedValues = SharedPrefs.ValuesForTest
        Dim savedLang = SharedPrefs.LanguageOverride
        Dim savedVar = Environment.GetEnvironmentVariable(SettingsStore.FolderVariable)
        Dim savedHeadless = CommanderSettings.HeadlessForTest
        Dim savedAddonStore = AddonStore.DefaultFolderOverride
        Dim scratch = Path.Combine(Path.GetTempPath(), "filedo_commander_selftest_" & Guid.NewGuid().ToString("N"))
        ' FILEDO-0421: the history length is FileDO's own setting; no check may touch the person's state folder.
        Dim savedState = Environment.GetEnvironmentVariable("FILEDO_STATE_DIR")
        Dim savedRuns = Environment.GetEnvironmentVariable(RunStore.FolderVariable)
        Dim currentPid = GetCurrentProcessId()
        Dim shownWindows As New List(Of String)()
        Dim onWinEvent As WinEventDelegate = Sub(hHook, ev, hwnd, idObj, idChild, th, tm)
                                                 If idObj <> ObjIdWindow OrElse idChild <> ChildIdSelf OrElse hwnd = IntPtr.Zero Then Return
                                                 If GetParent(hwnd) <> IntPtr.Zero OrElse Not IsWindowVisible(hwnd) Then Return
                                                 Dim desc = DescribeWindow(hwnd)
                                                 If Not shownWindows.Contains(desc) Then shownWindows.Add(desc)
                                             End Sub
        Dim eventHook = SetWinEventHook(EventObjectShow, EventObjectShow, IntPtr.Zero, onWinEvent, currentPid, 0UI, WinEventOutOfContext)
        Try
            CommanderSettings.HeadlessForTest = True
            AddonStore.DefaultFolderOverride = Path.Combine(scratch, "addons-store")
            AddonRegistry.ResetStoreForTest()
            SharedPrefs.LanguageOverride = Nothing
            SharedPrefs.ValuesForTest = New Dictionary(Of String, Object)(StringComparer.Ordinal)
            CommanderPlace.PointerFileOverride = Path.Combine(scratch, "pointer", "settings-folder.txt")
            Environment.SetEnvironmentVariable("FILEDO_STATE_DIR", Path.Combine(scratch, "state"))
            Environment.SetEnvironmentVariable(RunStore.FolderVariable, Path.Combine(scratch, "runs-store"))
            ' FILEDO-0451: the window's device section reads the kit's store; point it at scratch places first
            CommanderExchange.PlacesForTest = SelfTestExchange.ScratchPlaces(scratch)
            ' FILEDO-0453: nothing is received into, or counted in, the real Downloads folder
            ReceivedPlace.OwnFolderOverride = Path.Combine(scratch, "received-own")
            If labOnly Then
                SelfTestColourLab.Run(scratch)
            ElseIf addonsOnly Then
                SelfTestAddons.Run(scratch)
            ElseIf schemesOnly Then
                SelfTestLook.RunSchemeFeatures(scratch)
            ElseIf factColumnsOnly Then
                SelfTestFactColumns.Run(scratch)
            ElseIf m7SettingsOnly Then
                SelfTestM7Settings.Run(scratch)
            ElseIf tcDiffOnly Then
                SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
                SelfTestTakeover.Run(scratch)
                SelfTestAdvanced.Run(scratch)
            ElseIf declaredActionsOnly Then
                SelfTestDeclaredActions.Run(scratch)
            ElseIf colIntegrationOnly Then
                SelfTestColumnIntegration.Run(scratch)
            ElseIf exchangeConnectionOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestExchange.CheckStatic(scratch)
                SelfTestExchange.CheckConnectionLifecycle(scratch)
            ElseIf exchangeCliOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestExchangeCli.Run(scratch)
            ElseIf exchangeCircleOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestExchangeCircle.Run(scratch)
            ElseIf exchangeLinkOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestExchangeLink.Run(scratch)
            ElseIf myDevicesOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestMyDevices.Run(scratch)
            ElseIf exchangeLocalHandoverOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestExchangeLocalHandover.Run(scratch)
            ElseIf exchangeOfferedOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestExchangeOffered.Run(scratch)
            ElseIf offeredFoldersOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestOfferedFolders.Run(scratch)
            ElseIf sortFilterOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestPanels.CheckParallelSortAndFilter()
            ElseIf viewerOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestViewer.Run(scratch)
            ElseIf branchViewOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestBranchView.Run(scratch)
            ElseIf columnsOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestColumns.Run(scratch)
            ElseIf multiRenameOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestMultiRename.Run(scratch)
            ElseIf archivesOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestArchives.Run(scratch)
            ElseIf runsStoreOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestRuns.CheckStore(scratch)
            ElseIf exchangeRemoteOnly Then
                Directory.CreateDirectory(scratch)
                SelfTestExchange.CheckStatic(scratch)
                SelfTestDevices.Run(scratch)
            Else
                Guarded("CheckTexts", Sub() CheckTexts())
                Guarded("CheckSettings", Sub() CheckSettings(scratch))
                Guarded("CheckFolderChoice", Sub() CheckFolderChoice(scratch))
                Guarded("CheckAppDataDirIsolation", Sub() CheckAppDataDirIsolation(scratch))
                Guarded("CheckFileDoValues", Sub() CheckFileDoValues(scratch))
                Guarded("CheckWindow", Sub() CheckWindow(scratch))
                Guarded("CheckListOrder", Sub() CheckListOrder())
                Guarded("CheckListKeysAndMarks", Sub() CheckListKeysAndMarks())
                Guarded("CheckListAutomation", Sub() CheckListAutomation())
                Guarded("CheckFolderReader", Sub() CheckFolderReader(scratch))
                Guarded("SelfTestPanels", Sub() SelfTestPanels.Run(scratch))
                ' FILEDO-0445: no row depends on whether this PC has 7-Zip.
                SevenZip.Use(Nothing)
                Guarded("SelfTestKeys", Sub() SelfTestKeys.Run(scratch))
                Guarded("SelfTestMenus", Sub() SelfTestMenus.Run(scratch))
                Guarded("SelfTestLook", Sub() SelfTestLook.Run(scratch))
                Guarded("SelfTestRuns", Sub() SelfTestRuns.Run(scratch))
                Guarded("SelfTestPrograms", Sub() SelfTestPrograms.Run(scratch))
                Guarded("SelfTestAssistants", Sub() SelfTestAssistants.Run(scratch))
                Guarded("SelfTestLaunch", Sub() SelfTestLaunch.Run(scratch))
                Guarded("SelfTestTakeover", Sub() SelfTestTakeover.Run(scratch))
                Guarded("SelfTestTcBars", Sub() SelfTestTcBars.Run(scratch))
                Guarded("SelfTestSettings", Sub() SelfTestSettings.Run(scratch))
                Guarded("SelfTestAdvanced", Sub() SelfTestAdvanced.Run(scratch))
                Guarded("SelfTestFirstStart", Sub() SelfTestFirstStart.Run(scratch))
                Guarded("SelfTestBars", Sub() SelfTestBars.Run(scratch))
                Guarded("SelfTestCorners", Sub() SelfTestCorners.Run())
                Guarded("SelfTestUserCommands", Sub() SelfTestUserCommands.Run(scratch))
                Guarded("SelfTestM3Keys", Sub() SelfTestM3Keys.Run(scratch))
                Guarded("SelfTestSortTo", Sub() SelfTestSortTo.Run(scratch))
                Guarded("SelfTestArchives", Sub() SelfTestArchives.Run(scratch))
                Guarded("SelfTestSevenZip", Sub() SelfTestSevenZip.Run(scratch))
                Guarded("SelfTestSecrets", Sub() SelfTestSecrets.Run(scratch))
                Guarded("SelfTestPlaces", Sub() SelfTestPlaces.Run(scratch))
                Guarded("SelfTestDisks", Sub() SelfTestDisks.Run(scratch))
                Guarded("SelfTestTools", Sub() SelfTestTools.Run(scratch))
                Guarded("SelfTestExchange", Sub() SelfTestExchange.Run(scratch))
                Guarded("SelfTestExternalControl", Sub() SelfTestExternalControl.Run(scratch))
                Guarded("SelfTestExternalControlGrants", Sub() SelfTestExternalControlGrants.Run(scratch))
                Guarded("SelfTestExternalControlWindow", Sub() SelfTestExternalControlWindow.Run(scratch))
                Guarded("SelfTestAddons", Sub() SelfTestAddons.Run(scratch))
                Guarded("SelfTestPhone", Sub() SelfTestPhone.Run(scratch))
                Guarded("SelfTestDevices", Sub() SelfTestDevices.Run(scratch))
                Guarded("SelfTestThumbnailCache", Sub() SelfTestThumbnailCache.Run(scratch))
                Guarded("SelfTestThumbnailView", Sub() SelfTestThumbnailView.Run(scratch))
                Guarded("SelfTestViewer", Sub() SelfTestViewer.Run(scratch))
                Guarded("SelfTestViewerRouting", Sub() SelfTestViewerRouting.Run(scratch))
                Guarded("SelfTestWorkingList", Sub() SelfTestWorkingList.Run(scratch))
                Guarded("SelfTestQuickView", Sub() SelfTestQuickView.Run(scratch))
                Guarded("SelfTestBranchView", Sub() SelfTestBranchView.Run(scratch))
                Guarded("SelfTestSearch", Sub() SelfTestSearch.Run(scratch))
                Guarded("SelfTestTree", Sub() SelfTestTree.Run(scratch))
                Guarded("SelfTestColourLab", Sub() SelfTestColourLab.Run(scratch))
                Guarded("SelfTestFactReader", Sub() SelfTestFactReader.Run(scratch))
                Guarded("SelfTestMultiRename", Sub() SelfTestMultiRename.Run(scratch))
                Guarded("SelfTestDuplicates", Sub() SelfTestDuplicates.Run(scratch))
                Guarded("SelfTestSync", Sub() SelfTestSync.Run())
                Guarded("SelfTestTempDir", Sub() SelfTestTempDir.Run())
                Guarded("SelfTestUsageStatistics", Sub() SelfTestUsageStatistics.Run())
                Guarded("SelfTestActivityLog", Sub() SelfTestActivityLog.Run())
                Guarded("SelfTestColumns", Sub() SelfTestColumns.Run(scratch))
                Guarded("SelfTestFactColumns", Sub() SelfTestFactColumns.Run(scratch))
                Guarded("SelfTestColumnIntegration", Sub() SelfTestColumnIntegration.Run(scratch))
            End If
            EnumWindows(Function(hwnd, lp)
                            Dim pid As UInteger = 0UI
                            GetWindowThreadProcessId(hwnd, pid)
                            If pid = currentPid AndAlso GetParent(hwnd) = IntPtr.Zero AndAlso IsWindowVisible(hwnd) Then
                                Dim desc = DescribeWindow(hwnd)
                                If Not shownWindows.Contains(desc) Then shownWindows.Add(desc)
                            End If
                            Return True
                        End Function, IntPtr.Zero)
            Check("selftest:no-visible-windows", shownWindows.Count = 0, String.Join("; ", shownWindows.Take(6)))
        Catch ex As Exception
            Check("selftest:no-exception", False, ex.GetType().Name & ": " & ex.Message)
        Finally
            If eventHook <> IntPtr.Zero Then UnhookWinEvent(eventHook)
            GC.KeepAlive(onWinEvent)
            CommanderSettings.CloseForGood()
            CommanderSettings.HeadlessForTest = savedHeadless
            SharedPrefs.ValuesForTest = savedValues
            SharedPrefs.LanguageOverride = savedLang
            CommanderPlace.PointerFileOverride = Nothing
            Environment.SetEnvironmentVariable(SettingsStore.FolderVariable, savedVar)
            Environment.SetEnvironmentVariable("FILEDO_STATE_DIR", savedState)
            Environment.SetEnvironmentVariable(RunStore.FolderVariable, savedRuns)
            Try
                Microsoft.Win32.Registry.CurrentUser.DeleteSubKeyTree(SelfTestExchange.ScratchPlaces(scratch).Item1, False)
            Catch
            End Try
            CommanderExchange.PlacesForTest = Nothing
            CommanderExchange.ResetForTest()
            ReceivedPlace.OwnFolderOverride = Nothing
            AddonStore.DefaultFolderOverride = savedAddonStore
            AddonRegistry.ResetStoreForTest()
            Try
                If Directory.Exists(scratch) Then Directory.Delete(scratch, True)
            Catch
            End Try
        End Try
        Log.AppendLine(String.Format("selftest: {0} passed, {1} failed", Passed, Failed))
        WriteLog()
        Return If(Failed = 0, 0, 1)
    End Function

    Private Sub CheckTexts()
        Dim missing = CommanderText.MissingTexts()
        Check("texts:five-languages", missing.Count = 0, String.Join("; ", missing))
        Dim menuKeys = {"cmd_menu_file", "cmd_menu_select", "cmd_menu_tools", "cmd_menu_programs", "cmd_menu_send", "cmd_menu_explorer"}
        Dim langs = {"en", "ru", "uk", "de", "fr"}
        Dim rawMenu As New List(Of String)()
        For Each k In menuKeys
            For Each lang In langs
                If CommanderText.T(k, lang) = k Then rawMenu.Add(k & ":" & lang)
            Next
        Next
        Check("texts:cmd-menu-keys", rawMenu.Count = 0, String.Join(", ", rawMenu))
        Dim scale150 As New System.Windows.Media.Matrix(1.0 / 1.5, 0, 0, 1.0 / 1.5, 0, 0)
        Dim dip = scale150.Transform(New Point(150, 300))
        Check("menu:placement-in-dips", Math.Abs(dip.X - 100.0) < 0.01 AndAlso Math.Abs(dip.Y - 200.0) < 0.01,
              String.Format("{0:F1},{1:F1}", dip.X, dip.Y))
    End Sub

    Private Sub CheckSettings(scratch As String)
        Dim folder = Path.Combine(scratch, "roundtrip")
        Dim store As New SettingsStore(folder, "SELFTEST-PC")
        store.SharedPart.SetString("probe.shared", "shared - ü ї ß")
        store.SharedPart.SetNumber("probe.number", 42.5)
        store.SharedPart.Save()
        store.PcPart.SetString("probe.pc", "this pc only")
        Dim place As New WindowPlacement(10, 20, 900, 600, True)
        place.Write(store.PcPart)
        store.PcPart.Save()

        Dim sharedFile = Path.Combine(folder, SettingsStore.SharedFileName)
        Dim pcFile = Path.Combine(folder, "pc-SELFTEST-PC.json")
        Check("settings:files-written", File.Exists(sharedFile) AndAlso File.Exists(pcFile), folder)

        Dim again As New SettingsStore(folder, "SELFTEST-PC")
        Check("settings:shared-roundtrip", again.SharedPart.GetString("probe.shared") = "shared - ü ї ß" AndAlso
                                           again.SharedPart.GetNumber("probe.number", 0) = 42.5)
        Check("settings:pc-roundtrip", again.PcPart.GetString("probe.pc") = "this pc only")
        Dim back = WindowPlacement.Read(again.PcPart)
        Check("settings:window-place-roundtrip", back IsNot Nothing AndAlso back.ToString() = place.ToString(),
              If(back Is Nothing, "nothing read", back.ToString()))

        Dim other As New SettingsStore(folder, "OTHER-PC")
        Check("settings:shared-seen-by-other-pc", other.SharedPart.GetString("probe.shared") = "shared - ü ї ß")
        Check("settings:pc-part-kept-apart", other.PcPart.GetString("probe.pc") Is Nothing AndAlso
                                             again.SharedPart.GetString("probe.pc") Is Nothing AndAlso
                                             again.PcPart.GetString("probe.shared") Is Nothing)

        Dim sharedJson = TryCast(JsonNode.Parse(File.ReadAllText(sharedFile, Encoding.UTF8)), JsonObject)
        Dim readable = sharedJson IsNot Nothing AndAlso sharedJson("schemaVersion") IsNot Nothing AndAlso sharedJson("scope") IsNot Nothing
        If readable Then
            readable = sharedJson("schemaVersion").GetValue(Of Integer)() = SettingsStore.SchemaVersion AndAlso
                       sharedJson("scope").GetValue(Of String)() = "shared"
        End If
        Check("settings:readable-json", readable)

        ' A second save replaces the file whole and leaves no temporary file behind.
        again.SharedPart.SetString("probe.shared", "second")
        again.SharedPart.Save()
        Dim third As New SettingsStore(folder, "SELFTEST-PC")
        Check("settings:atomic-replace", third.SharedPart.GetString("probe.shared") = "second" AndAlso
                                         Not third.HasLeftoverWrites(),
              String.Join(", ", Directory.GetFiles(folder).Select(Function(f) Path.GetFileName(f))))

        ' A target another program holds for a moment is still replaced (FILEDO-1364).
        Dim held As New FileStream(sharedFile, FileMode.Open, FileAccess.Read, FileShare.ReadWrite)
        Dim release = Threading.Tasks.Task.Delay(150).ContinueWith(Sub(t) held.Dispose())
        Dim refusal As String = Nothing
        Try
            SettingsStore.WriteAtomic(sharedFile, File.ReadAllBytes(pcFile))
        Catch ex As Exception
            refusal = ex.Message
        End Try
        release.Wait()
        Check("settings:replace-held-target", refusal Is Nothing AndAlso
              File.ReadAllBytes(sharedFile).SequenceEqual(File.ReadAllBytes(pcFile)) AndAlso
              Not third.HasLeftoverWrites(), refusal)

        ' HasLeftoverWrites detects both legacy .writing-* and Sza.AtomicFile .tmp leftovers.
        Dim legacyTmp = Path.Combine(folder, "probe.json.writing-abc")
        Dim atomicTmp = Path.Combine(folder, "probe.json.0123456789abcdef0123456789abcdef.tmp")
        File.WriteAllText(legacyTmp, "x")
        Dim seesLegacy = third.HasLeftoverWrites()
        File.Delete(legacyTmp)
        File.WriteAllText(atomicTmp, "x")
        Dim seesAtomic = third.HasLeftoverWrites()
        File.Delete(atomicTmp)
        Check("settings:leftover-detects-both", seesLegacy AndAlso seesAtomic AndAlso Not third.HasLeftoverWrites(),
              $"legacy={seesLegacy} atomic={seesAtomic}")

        ' Persistent denial preserves existing bytes, throws, and leaves no temporary file behind.
        Dim beforeBytes = File.ReadAllBytes(sharedFile)
        Dim denied = False
        Using blocker As New FileStream(sharedFile, FileMode.Open, FileAccess.Read, FileShare.None)
            Try
                SettingsStore.WriteAtomic(sharedFile, Encoding.UTF8.GetBytes("{""denied"":true}"))
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                denied = True
            End Try
        End Using
        Check("settings:persistent-denial-clean", denied AndAlso
              File.ReadAllBytes(sharedFile).SequenceEqual(beforeBytes) AndAlso
              Not third.HasLeftoverWrites(),
              String.Join(", ", Directory.GetFiles(folder).Select(Function(f) Path.GetFileName(f))))

        ' A damaged file reads as empty and the next save rewrites it.
        File.WriteAllText(pcFile, "{ not json", Encoding.UTF8)
        Dim damaged As New SettingsStore(folder, "SELFTEST-PC")
        Dim readsEmpty = damaged.PcPart.GetString("probe.pc") Is Nothing
        damaged.PcPart.SetString("probe.pc", "rewritten")
        damaged.PcPart.Save()
        Dim healed As New SettingsStore(folder, "SELFTEST-PC")
        Check("settings:damaged-file-recovers", readsEmpty AndAlso healed.PcPart.GetString("probe.pc") = "rewritten")

        Check("settings:pc-name-as-file-name", SettingsStore.SafePcName("A B/C:\D") = "ABCD" AndAlso
                                               SettingsStore.SafePcName("") = "this-pc")
    End Sub

    Private Sub CheckFolderChoice(scratch As String)
        Dim chosen = Path.Combine(scratch, "chosen")
        Environment.SetEnvironmentVariable(SettingsStore.FolderVariable, chosen)
        Check("settings:folder-from-variable", SettingsStore.ResolveFolder(scratch) = Path.GetFullPath(chosen))
        Environment.SetEnvironmentVariable(SettingsStore.FolderVariable, Nothing)
        Dim programDir = Path.Combine(scratch, "program")
        Directory.CreateDirectory(programDir)
        Check("settings:folder-beside-program", SettingsStore.ResolveFolder(programDir) = Path.Combine(programDir, "settings"))
    End Sub

    Friend Sub CheckAppDataDirIsolation(scratch As String)
        Dim savedAppData = Environment.GetEnvironmentVariable(CommanderAppData.EnvVar)
        Dim savedSettings = Environment.GetEnvironmentVariable(SettingsStore.FolderVariable)
        Dim savedRuns = Environment.GetEnvironmentVariable(RunStore.FolderVariable)
        Dim savedReveal = Environment.GetEnvironmentVariable("FILEDO_FDSEC_REVEAL_ROOT")
        Dim savedPointer = CommanderPlace.PointerFileOverride
        Dim savedPlaces = CommanderExchange.PlacesForTest
        Try
            Dim isoRoot = Path.Combine(scratch, "appdata-iso")
            Directory.CreateDirectory(isoRoot)
            Dim blocker = Path.Combine(isoRoot, "not-a-dir")
            File.WriteAllText(blocker, "blocks settings subfolder creation")
            Dim nonTempSettings = Path.Combine(Path.GetPathRoot(scratch), "FileDO-NonTemp-Probe", "settings")
            Dim tempSettings = Path.Combine(isoRoot, "temp-settings")
            Dim unnormalized = "  " & Path.Combine(isoRoot, "nested", "..", "root") & "  "
            Dim expectedAppData = Path.GetFullPath(Path.Combine(isoRoot, "root"))
            Dim expectedCmd = Path.Combine(expectedAppData, "Commander")
            Dim expectedReveal = Path.Combine(expectedAppData, "reveal")
            Dim defaultAppData = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "FileDO")
            Dim defaultCmd = Path.Combine(defaultAppData, "Commander")
            Dim defaultReveal = Path.Combine(defaultAppData, "reveal")

            Environment.SetEnvironmentVariable(SettingsStore.FolderVariable, Nothing)
            Environment.SetEnvironmentVariable(RunStore.FolderVariable, Nothing)
            Environment.SetEnvironmentVariable("FILEDO_FDSEC_REVEAL_ROOT", Nothing)
            CommanderPlace.PointerFileOverride = Nothing
            CommanderExchange.PlacesForTest = Nothing
            Environment.SetEnvironmentVariable(CommanderAppData.EnvVar, unnormalized)

            Dim launchesRedir = LaunchHistory.FileFor(nonTempSettings)
            Dim statsRedir = UsageStatistics.FileFor(nonTempSettings)
            Dim regRedir = CommanderExchange.RegistryKey()
            Dim hostRegRedir = CommanderExchange.HostValues().RegistryKeyPath
            Dim redirectOk =
                String.Equals(SettingsStore.DefaultFolder(blocker), Path.Combine(expectedCmd, "settings"), StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(CommanderPlace.PointerFile, Path.Combine(expectedCmd, "settings-folder.txt"), StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(ActivityLog.FolderFor(nonTempSettings), Path.Combine(expectedCmd, "logs"), StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(Path.GetDirectoryName(launchesRedir), expectedCmd, StringComparison.OrdinalIgnoreCase) AndAlso
                Path.GetFileName(launchesRedir).StartsWith("launches-", StringComparison.OrdinalIgnoreCase) AndAlso
                launchesRedir.EndsWith(".json", StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(Path.GetDirectoryName(statsRedir), expectedCmd, StringComparison.OrdinalIgnoreCase) AndAlso
                Path.GetFileName(statsRedir).StartsWith("statistics-", StringComparison.OrdinalIgnoreCase) AndAlso
                statsRedir.EndsWith(".json", StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(RunStore.OpenDefault().Folder, Path.Combine(expectedCmd, "runs"), StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(ThumbnailCache.DefaultCacheFolder(), Path.Combine(expectedCmd, "thumbnails"), StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(CommanderExchange.SecretsDirectory(), Path.Combine(expectedCmd, "exchange"), StringComparison.OrdinalIgnoreCase) AndAlso
                Not String.Equals(regRedir, CommanderExchange.RegistryKeyPath, StringComparison.OrdinalIgnoreCase) AndAlso
                Not regRedir.StartsWith(CommanderExchange.RegistryKeyPath & "\", StringComparison.OrdinalIgnoreCase) AndAlso
                regRedir.StartsWith("Software\FileDO\Commander\ExchangeAppData-", StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(hostRegRedir, regRedir, StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(SecretPlace.RevealRoot(), expectedReveal, StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(Program.CrashLogPath(), Path.Combine(expectedCmd, "filedo_commander_errors.log"), StringComparison.OrdinalIgnoreCase)

            Environment.SetEnvironmentVariable(CommanderAppData.EnvVar, expectedAppData.ToLowerInvariant() & "\")
            Dim regSame = CommanderExchange.RegistryKey()
            Environment.SetEnvironmentVariable(CommanderAppData.EnvVar, Path.Combine(isoRoot, "other-root"))
            Dim regOther = CommanderExchange.RegistryKey()
            Environment.SetEnvironmentVariable(CommanderAppData.EnvVar, unnormalized)
            Dim regIsolateOk =
                String.Equals(regSame, regRedir, StringComparison.OrdinalIgnoreCase) AndAlso
                Not String.Equals(regOther, regRedir, StringComparison.OrdinalIgnoreCase) AndAlso
                Not String.Equals(regOther, CommanderExchange.RegistryKeyPath, StringComparison.OrdinalIgnoreCase)

            Dim tempShortcutOk =
                String.Equals(ActivityLog.FolderFor(tempSettings), Path.Combine(tempSettings, "logs"), StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(LaunchHistory.FileFor(tempSettings), Path.Combine(tempSettings, "launches.local"), StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(UsageStatistics.FileFor(tempSettings), Path.Combine(tempSettings, "statistics.local"), StringComparison.OrdinalIgnoreCase)

            Dim defaultSecretsOk =
                String.Equals(CommanderExchange.DefaultSecretsDirectory(), Path.Combine(defaultCmd, "exchange"), StringComparison.OrdinalIgnoreCase)

            Dim ovSettings = Path.Combine(isoRoot, "ov-settings")
            Dim ovRuns = Path.Combine(isoRoot, "ov-runs")
            Dim ovReveal = Path.Combine(isoRoot, "ov-reveal")
            Dim ovPointer = Path.Combine(isoRoot, "ov-pointer.txt")
            Dim ovPlaces = Tuple.Create("Software\FileDO\Commander\OverrideTest", Path.Combine(isoRoot, "ov-exchange"))
            Environment.SetEnvironmentVariable(SettingsStore.FolderVariable, ovSettings)
            Environment.SetEnvironmentVariable(RunStore.FolderVariable, ovRuns)
            Environment.SetEnvironmentVariable("FILEDO_FDSEC_REVEAL_ROOT", ovReveal)
            CommanderPlace.PointerFileOverride = ovPointer
            CommanderExchange.PlacesForTest = ovPlaces
            Dim overrideOk =
                String.Equals(SettingsStore.ResolveFolder(blocker), Path.GetFullPath(ovSettings), StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(RunStore.OpenDefault().Folder, ovRuns, StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(SecretPlace.RevealRoot(), ovReveal, StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(CommanderPlace.PointerFile, ovPointer, StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(CommanderExchange.SecretsDirectory(), ovPlaces.Item2, StringComparison.OrdinalIgnoreCase) AndAlso
                String.Equals(CommanderExchange.RegistryKey(), ovPlaces.Item1, StringComparison.OrdinalIgnoreCase)

            Environment.SetEnvironmentVariable(SettingsStore.FolderVariable, Nothing)
            Environment.SetEnvironmentVariable(RunStore.FolderVariable, Nothing)
            Environment.SetEnvironmentVariable("FILEDO_FDSEC_REVEAL_ROOT", Nothing)
            CommanderPlace.PointerFileOverride = Nothing
            CommanderExchange.PlacesForTest = Nothing

            Dim matchesDefault = Function() As Boolean
                                     Dim lDef = LaunchHistory.FileFor(nonTempSettings)
                                     Dim sDef = UsageStatistics.FileFor(nonTempSettings)
                                     Return String.Equals(SettingsStore.DefaultFolder(blocker), Path.Combine(defaultCmd, "settings"), StringComparison.OrdinalIgnoreCase) AndAlso
                                            String.Equals(CommanderPlace.PointerFile, Path.Combine(defaultCmd, "settings-folder.txt"), StringComparison.OrdinalIgnoreCase) AndAlso
                                            String.Equals(ActivityLog.FolderFor(nonTempSettings), Path.Combine(defaultCmd, "logs"), StringComparison.OrdinalIgnoreCase) AndAlso
                                            String.Equals(Path.GetDirectoryName(lDef), defaultCmd, StringComparison.OrdinalIgnoreCase) AndAlso
                                            Path.GetFileName(lDef).StartsWith("launches-", StringComparison.OrdinalIgnoreCase) AndAlso
                                            lDef.EndsWith(".json", StringComparison.OrdinalIgnoreCase) AndAlso
                                            String.Equals(Path.GetDirectoryName(sDef), defaultCmd, StringComparison.OrdinalIgnoreCase) AndAlso
                                            Path.GetFileName(sDef).StartsWith("statistics-", StringComparison.OrdinalIgnoreCase) AndAlso
                                            sDef.EndsWith(".json", StringComparison.OrdinalIgnoreCase) AndAlso
                                            String.Equals(RunStore.OpenDefault().Folder, Path.Combine(defaultCmd, "runs"), StringComparison.OrdinalIgnoreCase) AndAlso
                                            String.Equals(ThumbnailCache.DefaultCacheFolder(), Path.Combine(defaultCmd, "thumbnails"), StringComparison.OrdinalIgnoreCase) AndAlso
                                            String.Equals(CommanderExchange.SecretsDirectory(), Path.Combine(defaultCmd, "exchange"), StringComparison.OrdinalIgnoreCase) AndAlso
                                            String.Equals(CommanderExchange.RegistryKey(), CommanderExchange.RegistryKeyPath, StringComparison.OrdinalIgnoreCase) AndAlso
                                            String.Equals(SecretPlace.RevealRoot(), defaultReveal, StringComparison.OrdinalIgnoreCase) AndAlso
                                            String.Equals(Program.CrashLogPath(), Path.Combine(defaultCmd, "filedo_commander_errors.log"), StringComparison.OrdinalIgnoreCase)
                                 End Function

            Environment.SetEnvironmentVariable(CommanderAppData.EnvVar, "   ")
            Dim blankOk = matchesDefault()
            Environment.SetEnvironmentVariable(CommanderAppData.EnvVar, Nothing)
            Dim unsetOk = matchesDefault()

            Check("app-data-dir:isolation", redirectOk AndAlso regIsolateOk AndAlso tempShortcutOk AndAlso defaultSecretsOk AndAlso overrideOk AndAlso blankOk AndAlso unsetOk,
                  $"redirect={redirectOk} regIsolate={regIsolateOk} tempShortcut={tempShortcutOk} defaultSecrets={defaultSecretsOk} override={overrideOk} blank={blankOk} unset={unsetOk}")
        Finally
            Environment.SetEnvironmentVariable(CommanderAppData.EnvVar, savedAppData)
            Environment.SetEnvironmentVariable(SettingsStore.FolderVariable, savedSettings)
            Environment.SetEnvironmentVariable(RunStore.FolderVariable, savedRuns)
            Environment.SetEnvironmentVariable("FILEDO_FDSEC_REVEAL_ROOT", savedReveal)
            CommanderPlace.PointerFileOverride = savedPointer
            CommanderExchange.PlacesForTest = savedPlaces
        End Try
    End Sub

    Private Sub CheckFileDoValues(scratch As String)
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "de"
        SharedPrefs.ValuesForTest(SharedPrefs.ThemeValueName) = "dark"
        Check("fileDo-values:language", SharedPrefs.Language() = "de" AndAlso CommanderText.T("menu.files") = "Dateien")
        Check("fileDo-values:theme", SharedPrefs.ThemeChoice() = "dark" AndAlso ThemePalette.ResolveIsDark())

        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "uk"
        SharedPrefs.ValuesForTest(SharedPrefs.ThemeValueName) = "light"
        Check("fileDo-values:follows-change", SharedPrefs.Language() = "uk" AndAlso Not ThemePalette.ResolveIsDark() AndAlso
                                              CommanderText.T("menu.files") = "Файли")

        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "xx"
        SharedPrefs.ValuesForTest(SharedPrefs.ThemeValueName) = "purple"
        Check("fileDo-values:unknown-falls-back", SharedPrefs.Languages.Contains(SharedPrefs.Language()) AndAlso
                                                  SharedPrefs.ThemeChoice() = "auto")
    End Sub

    Private Sub CheckWindow(scratch As String)
        Dim store As New SettingsStore(Path.Combine(scratch, "window"), "SELFTEST-PC")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "fr"
        SharedPrefs.ValuesForTest(SharedPrefs.ThemeValueName) = "dark"
        Dim first As New CommanderWindow(store)
        Check("window:follows-fileDo", first.LanguageCode = "fr" AndAlso first.IsDark,
              first.LanguageCode & If(first.IsDark, " dark", " light"))
        Check("window:title", first.Title = "FileDO Commander", first.Title)
        Check("window:menu-bar", first.MenuTops().Count = 5 AndAlso first.BarMenuItems().Count = 3 AndAlso
                                 CStr(DirectCast(first.MenuBar.Items(0), MenuItem).Header) = "_Fichiers")
        Check("window:two-panels-and-divider", first.LeftPanel IsNot Nothing AndAlso first.RightPanel IsNot Nothing AndAlso
                                               first.Divider IsNot Nothing AndAlso
                                               Grid.GetColumn(first.LeftPanel) = 0 AndAlso Grid.GetColumn(first.RightPanel) = 2)
        Check("window:fkey-bar", first.FKeyBar.Children.Count = 8)
        Check("window:command-line", first.CommandLine IsNot Nothing)
        Check("window:icon", first.Icon IsNot Nothing)

        ' A second window beside the first: no single-instance lock.
        SharedPrefs.ValuesForTest(SharedPrefs.ThemeValueName) = "light"
        Dim second As New CommanderWindow(store)
        Check("window:several-at-once", second IsNot first AndAlso Not second.IsDark)
        first.Close()
        second.Close()

        Dim frameScheme = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, Nothing).Find("total-commander-dark")
        Dim framePairs = If(frameScheme IsNot Nothing, frameScheme.Pairs(), New List(Of (Ink As String, Back As String, Floor As Double))())
        ' FILEDO-0925: under a frame cursor the marked ink lies on the surface, never on cursor.bar.
        Check("scheme:pairs-include-cursor-frame", frameScheme IsNot Nothing AndAlso frameScheme.CursorFrame AndAlso
              framePairs.Any(Function(p) p.Ink = "mark.cursor" AndAlso p.Back = "surface") AndAlso
              Not framePairs.Any(Function(p) p.Ink = "mark.cursor" AndAlso p.Back = "cursor.bar"))
    End Sub

    ' ---- the panel list (FILEDO-0400) ----------------------------------------------------------

    Private Function NewList(Optional lang As String = "en") As PanelList
        Dim list As New PanelList(Function(role) ThemePalette.FallbackBrush(role), lang)
        list.Measure(New Size(640, 400))
        list.Arrange(New Rect(0, 0, 640, 400))
        Return list
    End Function

    Private Function Sample() As List(Of PanelItem)
        Return New List(Of PanelItem) From {
            New PanelItem("beta.txt", 300, New DateTime(2026, 3, 1), False),
            New PanelItem("Alpha.jpg", 100, New DateTime(2026, 1, 1), False),
            New PanelItem("zeta", 0, New DateTime(2026, 2, 1), True),
            PanelItem.Parent(),
            New PanelItem("gamma.doc", 200, New DateTime(2026, 4, 1), False),
            New PanelItem("Archive", 0, New DateTime(2026, 5, 1), True),
            New PanelItem(".gitignore", 5, New DateTime(2026, 6, 1), False)
        }
    End Function

    Private Function Names(list As PanelList) As String
        Return String.Join("|", list.Items.Select(Function(i) i.Name))
    End Function

    Private Sub CheckListOrder()
        Dim list = NewList()
        list.SetItems(Sample())
        Check("list:sort-name", Names(list) = "..|Archive|zeta|.gitignore|Alpha.jpg|beta.txt|gamma.doc", Names(list))
        list.SortBy(PanelColumn.Name)
        Check("list:sort-name-desc", Names(list) = "..|zeta|Archive|gamma.doc|beta.txt|Alpha.jpg|.gitignore", Names(list))
        list.SortBy(PanelColumn.Size, False)
        Check("list:sort-size", Names(list) = "..|Archive|zeta|.gitignore|Alpha.jpg|gamma.doc|beta.txt", Names(list))
        list.SortBy(PanelColumn.Size)
        Check("list:sort-size-desc-folders-by-name", Names(list) = "..|Archive|zeta|beta.txt|gamma.doc|Alpha.jpg|.gitignore", Names(list))
        list.SortBy(PanelColumn.Ext, False)
        Check("list:sort-ext", Names(list) = "..|Archive|zeta|.gitignore|gamma.doc|Alpha.jpg|beta.txt", Names(list))
        list.SortBy(PanelColumn.Modified, False)
        Check("list:sort-date", Names(list) = "..|zeta|Archive|Alpha.jpg|beta.txt|gamma.doc|.gitignore", Names(list))
        Check("list:ext-split", PanelItem.ExtensionOf(".gitignore") = "" AndAlso PanelItem.ExtensionOf("a.tar.gz") = "gz" AndAlso
                                New PanelItem("a.tar.gz", 1, DateTime.Now, False).BaseName = "a.tar")

        ' The cursor stays on its item when the order changes.
        list.SortBy(PanelColumn.Name, False)
        list.MoveCursor(4)
        Dim before = list.CursorItem.Name
        list.SortBy(PanelColumn.Size, True)
        Check("list:sort-keeps-cursor", list.CursorItem.Name = before, before & " -> " & list.CursorItem.Name)

        ' 100,000 rows sort and land in a list quickly enough for the screen thread.
        Dim big = MeasureScene.Synthetic(100000, "ru")
        Dim watch = Stopwatch.StartNew()
        list.SetItems(big)
        watch.Stop()
        Check("list:100k-set-and-sort", list.Items.Count = 100001 AndAlso list.Items(0).IsParent AndAlso
                                         watch.ElapsedMilliseconds < 2000, watch.ElapsedMilliseconds & " ms")
    End Sub

    Private Sub CheckListKeysAndMarks()
        Dim list = NewList()
        list.SetItems(Sample())
        Dim opened As PanelItem = Nothing
        AddHandler list.OpenRequested, Sub(s, item) opened = item
        list.HandleKey(Key.End, ModifierKeys.None)
        Check("keys:end", list.CursorIndex = 6)
        list.HandleKey(Key.Home, ModifierKeys.None)
        Check("keys:home", list.CursorIndex = 0)
        list.HandleKey(Key.Down, ModifierKeys.None)
        list.HandleKey(Key.Down, ModifierKeys.None)
        list.HandleKey(Key.Up, ModifierKeys.None)
        Check("keys:up-down", list.CursorIndex = 1)
        list.HandleKey(Key.Enter, ModifierKeys.None)
        Check("keys:enter-folder", opened IsNot Nothing AndAlso opened.Name = "Archive")
        list.HandleKey(Key.Home, ModifierKeys.None)
        opened = Nothing
        list.HandleKey(Key.Enter, ModifierKeys.None)
        Check("keys:enter-parent", opened IsNot Nothing AndAlso opened.IsParent)
        list.HandleKey(Key.End, ModifierKeys.None)
        opened = Nothing
        Dim fileAsked As PanelItem = Nothing
        AddHandler list.FileOpenRequested, Sub(s, item) fileAsked = item
        Check("keys:enter-file-asks-open", list.HandleKey(Key.Enter, ModifierKeys.None) AndAlso opened Is Nothing AndAlso
                                            fileAsked IsNot Nothing AndAlso fileAsked.Name = "gamma.doc")

        ' Marks: ".." never; Insert and Space toggle the mark and move down.
        list.HandleKey(Key.Home, ModifierKeys.None)
        list.HandleKey(Key.Insert, ModifierKeys.None)
        Check("marks:parent-never", list.MarkedCount = 0 AndAlso list.CursorIndex = 1)
        list.HandleKey(Key.Insert, ModifierKeys.None)
        Check("marks:insert", list.MarkedCount = 1 AndAlso list.CursorIndex = 2 AndAlso list.Items(1).Marked)
        list.HandleKey(Key.Insert, ModifierKeys.None)
        Check("marks:insert-twice", list.MarkedCount = 2 AndAlso list.CursorIndex = 3 AndAlso list.Items(1).Marked AndAlso list.Items(2).Marked)
        list.HandleKey(Key.Up, ModifierKeys.None)
        list.HandleKey(Key.Insert, ModifierKeys.None)
        Check("marks:insert-unmarks", list.MarkedCount = 1 AndAlso list.CursorIndex = 3 AndAlso list.Items(1).Marked AndAlso Not list.Items(2).Marked)
        list.MoveCursor(1)
        list.HandleKey(Key.Space, ModifierKeys.None)
        Check("marks:space-unmarks-and-moves-down", list.MarkedCount = 0 AndAlso list.CursorIndex = 2 AndAlso Not list.Items(1).Marked)
        list.HandleKey(Key.Space, ModifierKeys.None)
        list.HandleKey(Key.Space, ModifierKeys.None)
        Check("marks:space-twice", list.MarkedCount = 2 AndAlso list.Items(2).Marked AndAlso list.Items(3).Marked AndAlso list.CursorIndex = 4)
        list.SortBy(PanelColumn.Name)
        Check("marks:kept-by-sort", list.MarkedCount = 2)

        ' Page keys on many rows move by a page minus one and stay in range.
        list.SetItems(MeasureScene.Synthetic(1000, "en"))
        Dim page = list.VisibleRows - 1
        list.HandleKey(Key.PageDown, ModifierKeys.None)
        Check("keys:pagedown", list.CursorIndex = page AndAlso list.IsRowVisible(list.CursorIndex), list.CursorIndex & " of page " & page)
        list.HandleKey(Key.PageUp, ModifierKeys.None)
        Check("keys:pageup", list.CursorIndex = 0)
        list.HandleKey(Key.End, ModifierKeys.None)
        Check("keys:end-scrolls", list.CursorIndex = 1000 AndAlso list.IsRowVisible(1000) AndAlso list.TopIndex > 0)
        Check("keys:ctrl-not-taken", Not list.HandleKey(Key.Down, ModifierKeys.Control))
    End Sub

    Private Sub CheckListAutomation()
        For Each lang In SharedPrefs.Languages
            Dim list = NewList(lang)
            list.SetItems(Sample())
            list.MoveCursor(4)
            list.ToggleMark(4)
            Dim peer = TryCast(Automation.Peers.UIElementAutomationPeer.CreatePeerForElement(list), PanelListAutomationPeer)
            If peer Is Nothing Then
                Check("uia:" & lang & ":peer", False, "no PanelListAutomationPeer")
                Continue For
            End If
            Dim children = peer.GetChildren()
            Dim row = TryCast(children(4), PanelRowAutomationPeer)
            Dim marked = CommanderText.T("row.marked", lang)
            Dim ok = peer.GetAutomationControlType() = Automation.Peers.AutomationControlType.DataGrid AndAlso
                     peer.GetName() = CommanderText.T("list.name", lang) AndAlso
                     peer.RowCount = 7 AndAlso peer.ColumnCount = 4 AndAlso
                     children.Count = 7 AndAlso
                     children(0).GetName() = CommanderText.T("row.parent", lang) AndAlso
                     row IsNot Nothing AndAlso row.GetName() = "Alpha.jpg, " & CommanderText.T("row.file", lang) & ", " & marked AndAlso
                     row.IsSelected AndAlso
                     children(1).GetName() = "Archive, " & CommanderText.T("row.folder", lang) AndAlso
                     row.GetChildren().Count = 4 AndAlso row.GetChildren()(1).GetName() = "jpg"
            Check("uia:" & lang & ":grid-rows-names", ok,
                  If(row Is Nothing, "no row", row.GetName()) & " / " & children.Count & " children")
        Next
        Dim plain = NewList()
        plain.SetItems(MeasureScene.Synthetic(100000, "en"))
        Dim bigPeer = DirectCast(Automation.Peers.UIElementAutomationPeer.CreatePeerForElement(plain), PanelListAutomationPeer)
        Dim count = bigPeer.GetChildren().Count
        Check("uia:virtualized-children", bigPeer.RowCount = 100001 AndAlso count <= plain.VisibleRows + 1, count & " peers")
        ' GetItem connects an off-screen row and its cells to the tree, or the client gets no provider (FILEDO-0930).
        bigPeer.GetItem(90000, 0)
        Dim far = bigPeer.RowPeer(90000)
        Check("uia:offscreen-row-connected", far.GetParent() Is bigPeer AndAlso far.Cell(0).GetParent() Is far AndAlso
              bigPeer.GetChildren().Count <= plain.VisibleRows + 2)
    End Sub

    Private Sub CheckFolderReader(scratch As String)
        Dim folder = Path.Combine(scratch, "reader")
        Directory.CreateDirectory(Path.Combine(folder, "sub"))
        File.WriteAllText(Path.Combine(folder, "a.txt"), "12345")
        File.WriteAllText(Path.Combine(folder, "ü ї.dat"), "")
        Dim result = FolderReader.Read(folder, Threading.CancellationToken.None)
        Dim names = String.Join("|", result.Items.Select(Function(i) i.Name).OrderBy(Function(n) n, StringComparer.Ordinal))
        Dim a = result.Items.FirstOrDefault(Function(i) i.Name = "a.txt")
        Check("reader:lists-folder", result.ErrorCode = 0 AndAlso names = "..|a.txt|sub|ü ї.dat", names)
        Check("reader:size-and-kind", a IsNot Nothing AndAlso a.Size = 5 AndAlso a.Modified > DateTime.Now.AddMinutes(-10) AndAlso
                                      result.Items.Single(Function(i) i.Name = "sub").IsFolder)
        Dim empty = FolderReader.Read(Path.Combine(folder, "sub"), Threading.CancellationToken.None)
        Check("reader:empty-folder", empty.ErrorCode = 0 AndAlso empty.Items.Count = 1 AndAlso empty.Items(0).IsParent)
        Dim missing = FolderReader.Read(Path.Combine(folder, "missing"), Threading.CancellationToken.None)
        Check("reader:missing-folder-error", missing.ErrorCode <> 0)
        Dim root = FolderReader.Read(Path.GetPathRoot(folder), Threading.CancellationToken.None)
        Check("reader:root-has-no-parent-row", root.Items.Count = 0 OrElse Not root.Items(0).IsParent)
        Dim cancelled As New Threading.CancellationTokenSource()
        cancelled.Cancel()
        For i = 1 To 4200
            File.WriteAllText(Path.Combine(folder, "sub", "f" & i.ToString(Globalization.CultureInfo.InvariantCulture)), "")
        Next
        Check("reader:cancelled-returns-nothing", FolderReader.Read(Path.Combine(folder, "sub"), cancelled.Token) Is Nothing)
    End Sub

    Private Sub WriteLog()
        Dim text = Log.ToString()
        Try
            File.WriteAllText(Path.Combine(AppContext.BaseDirectory, "filedo_commander_selftest.log"), text, Encoding.UTF8)
        Catch
            Try
                File.WriteAllText(Path.Combine(Path.GetTempPath(), "filedo_commander_selftest.log"), text, Encoding.UTF8)
            Catch
            End Try
        End Try
        Try
            Console.Out.Write(text)
        Catch
        End Try
    End Sub

End Module
