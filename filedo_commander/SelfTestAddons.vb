Option Strict On
Option Explicit On
Option Infer On

Imports System.Buffers.Binary
Imports System.Globalization
Imports System.IO
Imports System.IO.Compression
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Threading
Imports System.Threading.Tasks

' The minimal add-on host in filedo_commander.exe --selftest (FILEDO-0449). A fake add-on (this program with
' --addon-fake) serves a scratch folder: its place lists in a panel read, a file copies out and in as a
' transfer job with progress, a request on a hanging folder ends at its time limit with a plain message
' while a plain folder still reads at once, and an add-on that died starts again on the next request.
Friend Module SelfTestAddons

    Private Const FakeId As String = "selftest-fake"
    ' How the fake add-on starts: this program by default; a module run by reflection points elsewhere.
    Friend Property FakeProgram As String
    Friend Property FakePrefix As New List(Of String)()

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        Dim folder = Path.Combine(root, "addons")
        Dim served = Path.Combine(folder, "served")
        Dim local = Path.Combine(folder, "local")
        Directory.CreateDirectory(Path.Combine(served, "docs"))
        Directory.CreateDirectory(Path.Combine(served, "hang"))
        Directory.CreateDirectory(local)
        Dim payload(300 * 1024 - 1) As Byte
        For i = 0 To payload.Length - 1
            payload(i) = CByte(i Mod 251)
        Next
        File.WriteAllBytes(Path.Combine(served, "docs", "big.bin"), payload)

        CheckPaths()
        Dim arguments As New List(Of String)(FakePrefix)
        arguments.AddRange({AddonServer.FakeArgument, served})
        AddonRegistry.AddForTest(New AddonDefinition() With {
            .Id = FakeId, .Name = "Fake add-on", .Program = If(FakeProgram, Environment.ProcessPath), .Arguments = arguments})
        Dim savedLimit = AddonHost.DefaultLimit
        AddonHost.DefaultLimit = TimeSpan.FromSeconds(1.5)
        Try
            Dim host = AddonRegistry.HostOf(FakeId)
            Check("addon:fixed-list", host IsNot Nothing AndAlso AddonRegistry.HostOf("not-shipped") Is Nothing)
            Dim hello = host.Request("hello", Nothing, AddonHost.DefaultLimit)
            Check("addon:hello-versioned", hello.Ok AndAlso AddonChannel.VersionOf(hello.Answer) = AddonChannel.Version, hello.Problem)

            Dim top = FolderReader.Read(AddonPlace.PathOf(FakeId), CancellationToken.None)
            Check("addon:place-lists", top IsNot Nothing AndAlso top.ErrorCode = 0 AndAlso
                  top.Items.Any(Function(i) i.Name = "docs" AndAlso i.IsFolder), If(AddonPlace.LastProblem, ""))
            Dim docs = FolderReader.Read(AddonPlace.PathOf(FakeId, "docs"), CancellationToken.None)
            Check("addon:inner-lists", docs IsNot Nothing AndAlso docs.Items.Any(Function(i) i.Name = "big.bin" AndAlso i.Size = payload.Length))

            ' Out of the add-on, as a job with progress.
            Dim outJob As New AddonTransfer()
            Dim ticks = 0
            AddHandler outJob.Progressed, Sub() Interlocked.Increment(ticks)
            Dim outOk = outJob.CopyOut(FakeId, "docs", {"big.bin"}, local, CancellationToken.None)
            Dim copied = Path.Combine(local, "big.bin")
            Check("addon:copy-out", outOk AndAlso File.Exists(copied) AndAlso File.ReadAllBytes(copied).SequenceEqual(payload),
                  String.Join("; ", outJob.Problems))
            Check("addon:copy-out-progress", ticks >= 5 AndAlso outJob.BytesTotal = payload.Length AndAlso outJob.BytesDone = payload.Length,
                  "ticks=" & ticks & " bytes=" & outJob.BytesDone & "/" & outJob.BytesTotal)

            ' Into the add-on.
            Dim upload = Path.Combine(local, "up.txt")
            File.WriteAllText(upload, "into the add-on")
            Dim inJob As New AddonTransfer()
            Dim inOk = inJob.CopyIn({upload}, FakeId, "docs", CancellationToken.None)
            Check("addon:copy-in", inOk AndAlso File.Exists(Path.Combine(served, "docs", "up.txt")) AndAlso inJob.Done = 1,
                  String.Join("; ", inJob.Problems))

            ' A temporary copy for an outside program (FILEDO-0432 sources).
            Dim tempTarget = Path.Combine(folder, "temp-copy")
            Directory.CreateDirectory(tempTarget)
            Dim source = VirtualItems.Sources.FirstOrDefault(Function(s) s.Owns(AddonPlace.PathOf(FakeId, "docs")))
            Dim temp = source?.CopyOut(AddonPlace.PathOf(FakeId, "docs"), "up.txt", tempTarget)
            Check("addon:temp-copy", temp IsNot Nothing AndAlso File.ReadAllText(temp) = "into the add-on")

            ' A hanging request ends at its limit; the other panel (a plain folder) reads meanwhile.
            Dim startsBefore = host.Starts
            Dim watch = Stopwatch.StartNew()
            Dim hung = Task.Run(Function() FolderReader.Read(AddonPlace.PathOf(FakeId, "hang"), CancellationToken.None))
            Thread.Sleep(200)
            Dim plainWatch = Stopwatch.StartNew()
            Dim plain = FolderReader.Read(local, CancellationToken.None)
            plainWatch.Stop()
            Check("addon:other-panel-works", plain IsNot Nothing AndAlso plain.ErrorCode = 0 AndAlso Not hung.IsCompleted AndAlso
                  plainWatch.ElapsedMilliseconds < 1000, plainWatch.ElapsedMilliseconds & " ms")
            Dim ended = hung.Wait(TimeSpan.FromSeconds(10))
            watch.Stop()
            Dim problem = If(AddonPlace.LastProblem, "")
            Check("addon:hang-times-out", ended AndAlso hung.Result.ErrorCode <> 0 AndAlso
                  watch.Elapsed >= TimeSpan.FromSeconds(1.2) AndAlso watch.Elapsed < TimeSpan.FromSeconds(6) AndAlso
                  problem.Contains("did not answer within 2 s"), watch.ElapsedMilliseconds & " ms; " & problem)
            Dim after = FolderReader.Read(AddonPlace.PathOf(FakeId, "docs"), CancellationToken.None)
            Check("addon:restart-after-hang", after IsNot Nothing AndAlso after.ErrorCode = 0 AndAlso host.Starts = startsBefore + 1,
                  "starts " & startsBefore & "->" & host.Starts & "; " & If(after?.Problem, ""))

            ' A crashed add-on starts again on the next request.
            Dim p = host.ProcessForTest
            p?.Kill(True)
            p?.WaitForExit(5000)
            Dim afterCrash = host.Request("list", New Dictionary(Of String, String) From {{"path", "docs"}}, AddonHost.DefaultLimit)
            Check("addon:restart-after-crash", afterCrash.Ok AndAlso host.Starts = startsBefore + 2, afterCrash.Problem)

            ' FILEDO-1431: an update closes the add-on through its hidden window.
            Dim running = host.ProcessForTest
            Dim windows = TopWindowsOf(running.Id)
            For Each w In windows
                Dim answer As IntPtr
                SendMessageTimeout(w, &H11UI, IntPtr.Zero, IntPtr.Zero, 2UI, 2000UI, answer)
                SendMessageTimeout(w, &H16UI, New IntPtr(1), IntPtr.Zero, 2UI, 2000UI, answer)
            Next
            Check("addon:closes-on-end-session", windows.Count > 0 AndAlso running.WaitForExit(5000), "windows=" & windows.Count)
        Finally
            AddonHost.DefaultLimit = savedLimit
            AddonRegistry.RemoveForTest(FakeId)
        End Try

        RunOpenHostChecks(folder)
        RunKindWiringChecks(folder)
        RunStarterColumnAddonsChecks(folder)
    End Sub

    ' FILEDO-1528: open add-on host manifest validation, store persistence, Store guard, TC DLL refusal,
    ' and --addon-sample (all four kinds, hang timeout/kill/restart, crash report/restart).
    Private Sub RunOpenHostChecks(folder As String)
        Dim missingTexts = AddonTexts.Missing()
        Check("addon:texts-five-languages", missingTexts.Count = 0, String.Join("; ", missingTexts))

        Dim openDir = Path.Combine(folder, "open-host")
        Dim storeDir = Path.Combine(openDir, "store")
        Dim sampleDir = Path.Combine(openDir, "sample")
        Dim sampleRoot = Path.Combine(openDir, "sample-root")
        Dim droppedDir = Path.Combine(openDir, "dropped")
        Directory.CreateDirectory(storeDir)
        Directory.CreateDirectory(sampleDir)
        Directory.CreateDirectory(Path.Combine(sampleRoot, "docs"))
        Directory.CreateDirectory(droppedDir)
        File.WriteAllText(Path.Combine(sampleRoot, "docs", "note.txt"), "sample content")

        Dim exePath = If(FakeProgram, Environment.ProcessPath)
        Dim sampleManifestPath = Path.Combine(sampleDir, AddonManifestLoader.ManifestFileName)
        File.WriteAllText(sampleManifestPath, SampleAddon.BuildManifestJson(exePath, sampleRoot, "sample-test", 15))

        ' Valid manifest.
        Dim valid = AddonManifestLoader.LoadFile(sampleManifestPath)
        Check("addon:manifest-valid", valid.Ok AndAlso valid.Manifest.Id = "sample-test" AndAlso
              valid.Manifest.Kinds.Count = 4 AndAlso valid.Manifest.Columns.Count = 2 AndAlso
              valid.Manifest.Extensions.Contains(".sample") AndAlso valid.Manifest.Actions.Count = 3,
              If(valid.Problem, ""))

        ' Bad channel version.
        Dim badChanJson = SampleAddon.BuildManifestJson(exePath, sampleRoot, "bad-chan", 15).Replace("""channelVersion"": 1", """channelVersion"": 99")
        Dim badChan = AddonManifestLoader.Parse(badChanJson, sampleDir)
        Check("addon:manifest-bad-channel", Not badChan.Ok AndAlso badChan.Problem.Contains("channelVersion"), badChan.Problem)

        ' Missing executable.
        Dim missingExePath = Path.Combine(openDir, "does-not-exist-addon.exe")
        Dim missingExeJson = SampleAddon.BuildManifestJson(missingExePath, sampleRoot, "missing-exe", 15)
        Dim missingExe = AddonManifestLoader.Parse(missingExeJson, sampleDir)
        Check("addon:manifest-missing-exe", Not missingExe.Ok AndAlso missingExe.Problem.Contains("not found"), missingExe.Problem)

        ' Unsupported kind.
        Dim badKindJson = SampleAddon.BuildManifestJson(exePath, sampleRoot, "bad-kind", 15).Replace("""action""", """telemetry""")
        Dim badKind = AddonManifestLoader.Parse(badKindJson, sampleDir)
        Check("addon:manifest-bad-kind", Not badKind.Ok AndAlso badKind.Problem.Contains("telemetry"), badKind.Problem)

        ' Total Commander binary plugins and DLLs refused.
        Dim tcExts = {".wdx", ".wdx64", ".wlx", ".wlx64", ".wcx", ".wcx64", ".wfx", ".wfx64", ".dll"}
        Dim tcAllRefused = True
        Dim tcDetail = ""
        For Each ext In tcExts
            Dim dllPath = Path.Combine(openDir, "plugin" & ext)
            File.WriteAllText(dllPath, "not a plugin")
            Dim res = AddonManifestLoader.Parse(SampleAddon.BuildManifestJson(dllPath, sampleRoot, "tc-test", 15), sampleDir)
            If res.Ok OrElse res.Code <> "addon.tcDllRefused" Then
                tcAllRefused = False
                tcDetail = ext & ": " & If(res.Ok, "accepted", res.Code & " / " & res.Problem)
                Exit For
            End If
        Next
        Check("addon:manifest-tc-dll-refused", tcAllRefused, tcDetail)

        ' Dropped manifest in store folder is never auto-installed.
        Dim droppedManifest = Path.Combine(storeDir, AddonManifestLoader.ManifestFileName)
        File.WriteAllText(droppedManifest, SampleAddon.BuildManifestJson(exePath, sampleRoot, "auto-drop", 15))
        Dim savedStoreOverride = PackagingInfo.OverrideForTest
        Try
            PackagingInfo.OverrideForTest = False
            Dim scratchStore As New AddonStore(storeDir)
            AddonRegistry.UseStore(scratchStore)
            Check("addon:never-auto-installed", AddonRegistry.Installed().Count = 0 AndAlso AddonRegistry.HostOf("auto-drop") Is Nothing)

            ' Store lifecycle + persistence + PhoneAddon untouched.
            Dim problem As String = Nothing
            Dim installed = AddonRegistry.Install(sampleManifestPath, problem)
            Dim persisted As New AddonStore(storeDir)
            Dim foundAfterReload = persisted.Find("sample-test")
            Dim byKindOk = AddonRegistry.ByKind(AddonKind.Place).Any(Function(d) d.Id = "sample-test") AndAlso
                           AddonRegistry.ByKind(AddonKind.Column).Any(Function(d) d.Id = "sample-test") AndAlso
                           AddonRegistry.ByKind(AddonKind.Viewer).Any(Function(d) d.Id = "sample-test") AndAlso
                           AddonRegistry.ByKind(AddonKind.Action).Any(Function(d) d.Id = "sample-test")
            Dim phoneProtected = Not AddonRegistry.SetEnabled(PhoneAddon.AddonId, False, problem) AndAlso
                                 Not AddonRegistry.SetTimeout(PhoneAddon.AddonId, 5, problem) AndAlso
                                 Not AddonRegistry.Remove(PhoneAddon.AddonId, problem) AndAlso
                                 AddonRegistry.All().Any(Function(d) d.Id = PhoneAddon.AddonId AndAlso d.IsBuiltIn)
            Dim host = AddonRegistry.HostOf("sample-test")
            Check("addon:store-lifecycle-persist", installed IsNot Nothing AndAlso foundAfterReload IsNot Nothing AndAlso
                  byKindOk AndAlso phoneProtected AndAlso host IsNot Nothing, If(problem, ""))

            ' Four kinds end-to-end on --addon-sample.
            Dim hello = host.RequestJson("hello", Nothing, host.EffectiveLimit())
            Dim listReply = host.RequestJson("list", New JsonObject() From {{"path", "docs"}}, host.EffectiveLimit())
            Dim colsPayload As New JsonObject() From {{"paths", New JsonArray(Path.Combine(sampleRoot, "docs", "note.txt"))}}
            Dim colsReply = host.RequestJson("columns", colsPayload, host.EffectiveLimit())
            Dim viewReply = host.RequestJson("view", New JsonObject() From {{"path", Path.Combine(sampleRoot, "docs", "note.txt")}}, host.EffectiveLimit())
            Dim actReply = host.RequestJson("action", New JsonObject() From {
                {"action", "ping"},
                {"paths", New JsonArray(Path.Combine(sampleRoot, "docs", "note.txt"))}}, host.EffectiveLimit())
            Check("addon:sample-four-kinds",
                  hello.Ok AndAlso AddonChannel.VersionOf(hello.Answer) = AddonChannel.Version AndAlso
                  listReply.Ok AndAlso listReply.Answer("items") IsNot Nothing AndAlso
                  colsReply.Ok AndAlso colsReply.Answer("values") IsNot Nothing AndAlso
                  viewReply.Ok AndAlso If(viewReply.Answer("text")?.ToString(), "") = "sample content" AndAlso
                  actReply.Ok AndAlso If(actReply.Answer("message")?.ToString(), "").Contains("ping"),
                  String.Join(" | ", {hello.Problem, listReply.Problem, colsReply.Problem, viewReply.Problem, actReply.Problem}.Where(Function(s) s IsNot Nothing)))

            ' Timeout update persists and triggers hang timeout + termination + clean restart.
            Dim toOk = AddonRegistry.SetTimeout("sample-test", 1, problem)
            Dim toRec = New AddonStore(storeDir).Find("sample-test")
            Dim toPersisted = (toRec IsNot Nothing AndAlso toRec.TimeoutSeconds = 1)
            Dim startsBeforeHang = host.Starts
            Dim hungReply = host.RequestJson("action", New JsonObject() From {{"action", "hang"}}, host.EffectiveLimit())
            Dim afterHangReply = host.RequestJson("action", New JsonObject() From {{"action", "ping"}}, host.EffectiveLimit())
            Check("addon:sample-hang-timeout-restart",
                  toOk AndAlso toPersisted AndAlso hungReply.TimedOut AndAlso host.Timeouts >= 1 AndAlso
                  afterHangReply.Ok AndAlso host.Starts = startsBeforeHang + 1,
                  $"to={toOk}/{toPersisted} timedOut={hungReply.TimedOut} timeouts={host.Timeouts} starts={startsBeforeHang}->{host.Starts} after={afterHangReply.Problem}")

            ' Crash reporting + restart on next request.
            Dim startsBeforeCrash = host.Starts
            Dim crashReply = host.RequestJson("action", New JsonObject() From {{"action", "crash"}}, host.EffectiveLimit())
            Dim afterCrashReply = host.RequestJson("action", New JsonObject() From {{"action", "ping"}}, host.EffectiveLimit())
            Check("addon:sample-crash-report-restart",
                  crashReply.Crashed AndAlso host.Crashes >= 1 AndAlso afterCrashReply.Ok AndAlso
                  host.Starts = startsBeforeCrash + 1,
                  $"crashed={crashReply.Crashed} exit={crashReply.ExitCode} crashes={host.Crashes} starts={startsBeforeCrash}->{host.Starts} after={afterCrashReply.Problem}")

            ' Disable stops host and persists; re-enable restores; remove drops record without deleting manifest.
            Dim disOk = AddonRegistry.SetEnabled("sample-test", False, problem)
            Dim disRec = New AddonStore(storeDir).Find("sample-test")
            Dim disPersisted = (disRec IsNot Nothing AndAlso Not disRec.Enabled)
            Dim hostWhenDisabled = AddonRegistry.HostOf("sample-test")
            Dim enOk = AddonRegistry.SetEnabled("sample-test", True, problem)
            Dim storeBlockedOk = False
            PackagingInfo.OverrideForTest = True
            AddonRegistry.ReloadStore()
            Dim storeInstallProb As String = Nothing
            Dim storeInstall = AddonRegistry.Install(droppedManifest, storeInstallProb)
            Dim storeExtHost = AddonRegistry.HostOf("sample-test")
            Dim storePhoneOk = AddonRegistry.All().Any(Function(d) d.Id = PhoneAddon.AddonId) AndAlso
                               AddonRegistry.HostOf(PhoneAddon.AddonId) IsNot Nothing
            storeBlockedOk = (storeInstall Is Nothing) AndAlso (storeExtHost Is Nothing) AndAlso storePhoneOk AndAlso
                             Not AddonRegistry.Installed().First(Function(r) r.Id = "sample-test").IsUsable
            Check("addon:store-build-guard", storeBlockedOk, If(storeInstallProb, ""))

            PackagingInfo.OverrideForTest = False
            AddonRegistry.ReloadStore()
            Dim remOk = AddonRegistry.Remove("sample-test", problem)
            Dim remPersisted = New AddonStore(storeDir).Find("sample-test") Is Nothing
            Check("addon:store-disable-remove-persist",
                  disOk AndAlso disPersisted AndAlso hostWhenDisabled Is Nothing AndAlso enOk AndAlso
                  remOk AndAlso remPersisted AndAlso File.Exists(sampleManifestPath) AndAlso
                  AddonRegistry.All().Any(Function(d) d.Id = PhoneAddon.AddonId),
                  If(problem, ""))
        Finally
            PackagingInfo.OverrideForTest = savedStoreOverride
            AddonRegistry.ResetStoreForTest()
        End Try
    End Sub

    Private Function PumpUntil(predicate As Func(Of Boolean), timeoutMs As Integer) As Boolean
        Dim sw = Stopwatch.StartNew()
        While Not predicate() AndAlso sw.ElapsedMilliseconds < timeoutMs
            Dim frame As New System.Windows.Threading.DispatcherFrame()
            System.Windows.Threading.Dispatcher.CurrentDispatcher.BeginInvoke(
                System.Windows.Threading.DispatcherPriority.Background, Sub() frame.Continue = False)
            System.Windows.Threading.Dispatcher.PushFrame(frame)
            Threading.Thread.Sleep(10)
        End While
        Return predicate()
    End Function

    ' FILEDO-1532: end-to-end wiring of place, column, viewer, and action add-on kinds
    ' against --addon-sample with hang timeout and crash isolation.
    Private Sub RunKindWiringChecks(folder As String)
        Dim wireDir = Path.Combine(folder, "wire-kinds")
        Dim storeDir = Path.Combine(wireDir, "store")
        Dim sampleDir = Path.Combine(wireDir, "sample")
        Dim sampleRoot = Path.Combine(wireDir, "sample-root")
        Dim docsDir = Path.Combine(sampleRoot, "docs")
        Dim hangDir = Path.Combine(sampleRoot, "hang")
        Dim crashDir = Path.Combine(sampleRoot, "crash")
        Dim settingsDir = Path.Combine(wireDir, "settings")
        Directory.CreateDirectory(storeDir)
        Directory.CreateDirectory(sampleDir)
        Directory.CreateDirectory(docsDir)
        Directory.CreateDirectory(hangDir)
        Directory.CreateDirectory(crashDir)
        Directory.CreateDirectory(settingsDir)

        Dim noteTxt = Path.Combine(docsDir, "note.txt")
        Dim plainBin = Path.Combine(docsDir, "data.bin")
        Dim hangFile = Path.Combine(hangDir, "slow.txt")
        Dim crashFile = Path.Combine(crashDir, "boom.txt")
        File.WriteAllText(noteTxt, "sample content")
        File.WriteAllBytes(plainBin, New Byte() {1, 2, 3, 4})
        File.WriteAllText(hangFile, "slow")
        File.WriteAllText(crashFile, "boom")

        Dim exePath = If(FakeProgram, Environment.ProcessPath)
        Dim sampleManifestPath = Path.Combine(sampleDir, AddonManifestLoader.ManifestFileName)
        File.WriteAllText(sampleManifestPath, SampleAddon.BuildManifestJson(exePath, sampleRoot, "sample-wire", 15))

        Dim savedStoreOverride = PackagingInfo.OverrideForTest
        Dim w As CommanderWindow = Nothing
        Try
            PackagingInfo.OverrideForTest = False
            AddonRegistry.UseStore(New AddonStore(storeDir))
            Dim problem As String = Nothing
            Dim installed = AddonRegistry.Install(sampleManifestPath, problem)
            Check("addon:wire-install-sample", installed IsNot Nothing, If(problem, ""))
            If installed Is Nothing Then Return

            Dim winStore As New SettingsStore(settingsDir, "SELFTEST-PC")
            w = New CommanderWindow(winStore) With {.StartFolder = Nothing}
            w.FoundPrograms = New List(Of FoundProgram)()

            ' 1. Place add-on appears in PlaceMenuItems (excluding built-in phone), lists docs, stops GoUp at root, hides when disabled.
            Dim placeMenu = w.PlaceMenuItems(w.LeftHost)
            Dim hasSamplePlace = placeMenu.Any(Function(m) String.Equals(CStr(m.Tag), "place.addon.sample-wire", StringComparison.Ordinal))
            Dim noPhoneInPlaceMenu = Not placeMenu.Any(Function(m) String.Equals(CStr(m.Tag), "place.addon." & PhoneAddon.AddonId, StringComparison.OrdinalIgnoreCase))
            Dim listed = FolderReader.Read(AddonPlace.PathOf("sample-wire"), CancellationToken.None)
            Dim listsDocs = listed IsNot Nothing AndAlso listed.ErrorCode = 0 AndAlso listed.Items.Any(Function(i) i.Name = "docs" AndAlso i.IsFolder)
            w.LeftHost.View.Folder = AddonPlace.PathOf("sample-wire")
            w.LeftHost.GoUp()
            Dim stayedAtRoot = String.Equals(w.LeftHost.View.Folder, AddonPlace.PathOf("sample-wire"), StringComparison.OrdinalIgnoreCase)
            AddonRegistry.SetEnabled("sample-wire", False, problem)
            Dim hiddenWhenDisabled = Not w.PlaceMenuItems(w.LeftHost).Any(Function(m) String.Equals(CStr(m.Tag), "place.addon.sample-wire", StringComparison.Ordinal))
            AddonRegistry.SetEnabled("sample-wire", True, problem)
            Check("addon:wire-place-menu-and-panel",
                  hasSamplePlace AndAlso noPhoneInPlaceMenu AndAlso listsDocs AndAlso stayedAtRoot AndAlso hiddenWhenDisabled,
                  $"menu={hasSamplePlace} noPhone={noPhoneInPlaceMenu} docs={listsDocs} root={stayedAtRoot} hidden={hiddenWhenDisabled}")

            ' 2. Column add-on registers async provider, fills off UI thread, unregisters when disabled.
            Dim colTag = w.ColumnRegistry.FindField("addon.sample-wire.tag")
            Dim colLen = w.ColumnRegistry.FindField("addon.sample-wire.nameLength")
            Dim colFieldsOk = colTag IsNot Nothing AndAlso colTag.IsAsync AndAlso colLen IsNot Nothing AndAlso colLen.IsAsync
            Dim noteItem As New PanelItem("note.txt", 14, DateTime.Now, False) With {.FullPath = noteTxt}
            Dim viewDef As New ColumnViewDef() With {
                .Id = "wire-cols",
                .Columns = New List(Of ColumnSpec) From {
                    New ColumnSpec(StandardColumnProvider.NameField, "col.name"),
                    New ColumnSpec("addon.sample-wire.tag", "", ColumnAlign.Left, 120),
                    New ColumnSpec("addon.sample-wire.nameLength", "", ColumnAlign.Right, 80)
                }
            }
            Dim tagVal As ColumnValue = Nothing
            Dim lenVal As ColumnValue = Nothing
            Dim colFillMs As Long = -1
            Dim colIdleOk = False
            Using filler As New ColumnValueFiller(w.ColumnRegistry)
                Dim swCol = Stopwatch.StartNew()
                filler.BeginFill(docsDir, {noteItem}, viewDef, 0, 10, CultureInfo.InvariantCulture, New LookOptions())
                colFillMs = swCol.ElapsedMilliseconds
                colIdleOk = filler.WaitForIdleAsync(4000).GetAwaiter().GetResult()
                filler.TryGetValue(noteItem, "addon.sample-wire.tag", tagVal)
                filler.TryGetValue(noteItem, "addon.sample-wire.nameLength", lenVal)
            End Using
            AddonRegistry.SetEnabled("sample-wire", False, problem)
            Dim unregistered = w.ColumnRegistry.FindField("addon.sample-wire.tag") Is Nothing
            AddonRegistry.SetEnabled("sample-wire", True, problem)
            Dim reregistered = w.ColumnRegistry.FindField("addon.sample-wire.tag") IsNot Nothing
            Check("addon:wire-column-provider-bg",
                  colFieldsOk AndAlso colFillMs < 100 AndAlso colIdleOk AndAlso
                  tagVal IsNot Nothing AndAlso tagVal.DisplayText = "sample:note.txt" AndAlso
                  lenVal IsNot Nothing AndAlso lenVal.NumericValue.HasValue AndAlso lenVal.NumericValue.Value = 8 AndAlso
                  unregistered AndAlso reregistered,
                  $"fields={colFieldsOk} ms={colFillMs} idle={colIdleOk} tag={tagVal?.DisplayText} len={lenVal?.NumericValue} unreg={unregistered} rereg={reregistered}")

            ' 3. Viewer add-on routes F3 (after primaryViewerExe override) and Quick View off the UI thread.
            Dim opts As New PanelOptions()
            Dim planAddon = ViewerRouter.PlanView(noteTxt, opts, "", "")
            Dim planOverride = ViewerRouter.PlanView(noteTxt, opts, "", "", "C:\custom\viewer.exe")
            Dim planBin = ViewerRouter.PlanView(plainBin, opts, "", "")
            Dim viewGot As AddonViewResult = Nothing
            w.AddonViewResultForTest = Sub(r) viewGot = r
            w.LaunchViewerPlan(planAddon, Nothing, Nothing)
            Dim viewArrived = PumpUntil(Function() viewGot IsNot Nothing, 4000)
            w.AddonViewResultForTest = Nothing
            Dim qvData = QuickViewContent.Load(noteTxt, "en")
            Dim qvOk = qvData IsNot Nothing AndAlso qvData.Kind = QuickViewKind.Text AndAlso
                       qvData.TextContent = "sample content" AndAlso
                       qvData.Facts.Any(Function(f) f.Value = "Sample add-on")
            Check("addon:wire-viewer-f3-and-qv",
                  planAddon.Kind = ViewerRouteKind.AddonViewer AndAlso planAddon.AddonId = "sample-wire" AndAlso
                  planOverride.Kind = ViewerRouteKind.CustomViewer AndAlso
                  planBin.Kind = ViewerRouteKind.BuiltInViewer AndAlso
                  viewArrived AndAlso viewGot.Ok AndAlso viewGot.Text = "sample content" AndAlso qvOk,
                  $"plan={planAddon.Kind} ov={planOverride.Kind} bin={planBin.Kind} view={viewArrived}/{viewGot?.Ok}/{viewGot?.Text} qv={qvOk}")

            ' 4. Action add-on exposes entries in command list, selection menu, Explorer extras, and folder menu.
            w.LeftHost.View.Folder = docsDir
            w.LeftHost.View.List.SetItems(New List(Of PanelItem) From {noteItem}, "note.txt")
            Dim ctx = ActionContext.ForSelection(docsDir, {noteItem}, noteItem)
            ctx.Host = w.LeftHost
            ctx.OtherHost = w.RightHost
            Dim pingCmdId = AddonActionWiring.CommandIdOf("sample-wire", "ping")
            Dim inCmdList = w.CommandListRows(ctx).Any(Function(t) t.Item1.Id = pingCmdId)
            Dim selMenu = w.BuildSelectionContextMenu(w.LeftHost, New Point(0, 0))
            Dim selAddonBranch = selMenu.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) String.Equals(CStr(m.Tag), "menu.addons", StringComparison.Ordinal))
            Dim inSelMenu = selAddonBranch IsNot Nothing AndAlso
                            selAddonBranch.Items.OfType(Of MenuItem)().Any(Function(m) String.Equals(CStr(m.Tag), pingCmdId, StringComparison.Ordinal))
            Dim expExtras = w.BuildExplorerMenuExtras(Nothing, ctx)
            Dim inExpMenu = expExtras.Any(Function(e) e.SubItems IsNot Nothing AndAlso e.SubItems.Any(Function(s) s.ActionId = pingCmdId))
            Dim folderExtrasSeen As List(Of ShellMenuExtra) = Nothing
            w.OnFolderMenuForTest = Sub(f, ex) folderExtrasSeen = ex
            Dim folderMenuShown = w.ShowFolderMenu(w.LeftHost, docsDir, Nothing)
            w.OnFolderMenuForTest = Nothing
            Dim inFolderMenu = folderMenuShown AndAlso folderExtrasSeen IsNot Nothing AndAlso
                               folderExtrasSeen.Any(Function(e) e.SubItems IsNot Nothing AndAlso e.SubItems.Any(Function(s) s.ActionId = pingCmdId))
            Dim sampleDef = AddonRegistry.ByKind(AddonKind.Action).FirstOrDefault(Function(d) d.Id = "sample-wire")
            Dim pingDecl = sampleDef?.Actions.FirstOrDefault(Function(a) a.Id = "ping")
            Dim actTask = w.RunAddonActionAsync(sampleDef, pingDecl, ctx)
            Dim actDone = PumpUntil(Function() actTask.IsCompleted, 4000)
            Dim actOk = actDone AndAlso actTask.Result IsNot Nothing AndAlso actTask.Result.Ok AndAlso
                        actTask.Result.Message.Contains("ping")
            Check("addon:wire-action-menus-and-cmdlist",
                  inCmdList AndAlso inSelMenu AndAlso inExpMenu AndAlso inFolderMenu AndAlso actOk,
                  $"cmd={inCmdList} sel={inSelMenu} exp={inExpMenu} fld={inFolderMenu} act={actDone}/{actTask.Result?.Ok}/{actTask.Result?.Problem}")

            ' 5. Hang timeout and crash isolation across viewer, action, and column providers.
            AddonRegistry.SetTimeout("sample-wire", 1, problem)
            Dim host = AddonRegistry.HostOf("sample-wire")
            Dim hangQvTask = Task.Run(Function() QuickViewContent.Load(hangFile, "en"))
            Thread.Sleep(150)
            Dim plainWatch = Stopwatch.StartNew()
            Dim plainRead = FolderReader.Read(docsDir, CancellationToken.None)
            plainWatch.Stop()
            Dim plainFast = plainRead IsNot Nothing AndAlso plainRead.ErrorCode = 0 AndAlso plainWatch.ElapsedMilliseconds < 500
            Dim hangQvDone = hangQvTask.Wait(6000)
            Dim hangQvData = If(hangQvDone, hangQvTask.Result, Nothing)
            Dim hangQvIsolated = hangQvDone AndAlso hangQvData IsNot Nothing AndAlso
                                 hangQvData.Kind = QuickViewKind.Unreadable AndAlso
                                 host.Timeouts >= 1 AndAlso
                                 Not String.IsNullOrEmpty(hangQvData.Notice)

            Dim hangDecl = sampleDef?.Actions.FirstOrDefault(Function(a) a.Id = "hang")
            Dim hangActTask = w.RunAddonActionAsync(sampleDef, hangDecl, ctx)
            Dim hangActDone = PumpUntil(Function() hangActTask.IsCompleted, 6000)
            Dim hangActTimedOut = hangActDone AndAlso hangActTask.Result IsNot Nothing AndAlso
                                  Not hangActTask.Result.Ok AndAlso hangActTask.Result.TimedOut
            Dim restartActTask = w.RunAddonActionAsync(sampleDef, pingDecl, ctx)
            Dim restartActDone = PumpUntil(Function() restartActTask.IsCompleted, 4000)
            Dim restartActOk = restartActDone AndAlso restartActTask.Result IsNot Nothing AndAlso restartActTask.Result.Ok

            Dim crashProblemSeen As String = Nothing
            Dim crashProv As New AddonColumnProvider(sampleDef, Sub(id, msg) crashProblemSeen = msg)
            Dim crashReg As New ColumnProviderRegistry()
            crashReg.Register(crashProv)
            Dim crashItem As New PanelItem("boom.txt", 4, DateTime.Now, False) With {.FullPath = crashFile}
            Dim crashVal As ColumnValue = Nothing
            Dim afterCrashVal As ColumnValue = Nothing
            Dim colView As New ColumnViewDef() With {
                .Id = "crash-cols",
                .Columns = New List(Of ColumnSpec) From {New ColumnSpec("addon.sample-wire.tag", "", ColumnAlign.Left, 120)}
            }
            Using crashFiller As New ColumnValueFiller(crashReg)
                crashFiller.BeginFill(crashDir, {crashItem}, colView, 0, 5, CultureInfo.InvariantCulture, New LookOptions())
                Dim cfDone = crashFiller.WaitForIdleAsync(4000).GetAwaiter().GetResult()
                crashFiller.TryGetValue(crashItem, "addon.sample-wire.tag", crashVal)
                crashFiller.BeginFill(docsDir, {noteItem}, colView, 0, 5, CultureInfo.InvariantCulture, New LookOptions())
                Dim rcDone = crashFiller.WaitForIdleAsync(4000).GetAwaiter().GetResult()
                crashFiller.TryGetValue(noteItem, "addon.sample-wire.tag", afterCrashVal)
                Dim crashIsolated = cfDone AndAlso rcDone AndAlso
                                    crashVal IsNot Nothing AndAlso crashVal.Outcome = ColumnValueOutcome.Inaccessible AndAlso
                                    Not String.IsNullOrEmpty(crashProblemSeen) AndAlso
                                    afterCrashVal IsNot Nothing AndAlso afterCrashVal.DisplayText = "sample:note.txt"
                Check("addon:wire-hang-and-crash-isolation",
                      plainFast AndAlso hangQvIsolated AndAlso hangActTimedOut AndAlso restartActOk AndAlso crashIsolated,
                      $"plain={plainFast}({plainWatch.ElapsedMilliseconds}ms) qvHang={hangQvIsolated} actHang={hangActTimedOut} actRestart={restartActOk} colCrash={crashIsolated}({crashVal?.Outcome}/{afterCrashVal?.DisplayText})")
            End Using
        Finally
            If w IsNot Nothing Then
                w.OnFolderMenuForTest = Nothing
                w.AddonViewResultForTest = Nothing
                w.Close()
            End If
            PackagingInfo.OverrideForTest = savedStoreOverride
            AddonRegistry.ResetStoreForTest()
        End Try
    End Sub

    ' FILEDO-1534: starter out-of-process column add-ons (image, video, doc), manifests,
    ' synthetic fixtures, P01 owner views background fill, configurable timeout, enable/disable,
    ' built-in removal protection, and Store-build compatibility.
    Private Sub RunStarterColumnAddonsChecks(folder As String)
        Dim missingColTexts = ColumnTexts.Missing()
        If missingColTexts.Count > 0 Then
            Check("addon:starter-manifests-valid", False, "ColumnTexts missing: " & String.Join("; ", missingColTexts))
            Return
        End If

        Dim exePath = If(FakeProgram, Environment.ProcessPath)
        Dim exeDir = Path.GetDirectoryName(exePath)
        Dim baseDir = If(File.Exists(Path.Combine(If(exeDir, ""), "addons", "image", "addon.json")), exeDir, AppContext.BaseDirectory)

        ' 1. Validate all three addon.json v1 manifests.
        Dim imgManifest = AddonManifestLoader.LoadFile(Path.Combine(baseDir, "addons", "image", "addon.json"))
        Dim vidManifest = AddonManifestLoader.LoadFile(Path.Combine(baseDir, "addons", "video", "addon.json"))
        Dim docManifest = AddonManifestLoader.LoadFile(Path.Combine(baseDir, "addons", "doc", "addon.json"))
        Dim imgColsOk = imgManifest.Ok AndAlso {"dimensions", "bitDepth", "camera", "iso", "exposure"}.All(Function(c) imgManifest.Manifest.Columns.Any(Function(d) d.Id = c))
        Dim vidColsOk = vidManifest.Ok AndAlso {"resolution", "duration", "fps", "codec"}.All(Function(c) vidManifest.Manifest.Columns.Any(Function(d) d.Id = c))
        Dim docColsOk = docManifest.Ok AndAlso {"pages", "title", "author"}.All(Function(c) docManifest.Manifest.Columns.Any(Function(d) d.Id = c))
        Dim manifestsOk = imgManifest.Ok AndAlso vidManifest.Ok AndAlso docManifest.Ok AndAlso
                          imgManifest.Manifest.Id = "image" AndAlso vidManifest.Manifest.Id = "video" AndAlso docManifest.Manifest.Id = "doc" AndAlso
                          imgManifest.Manifest.ChannelVersion = AddonChannel.Version AndAlso
                          vidManifest.Manifest.ChannelVersion = AddonChannel.Version AndAlso
                          docManifest.Manifest.ChannelVersion = AddonChannel.Version AndAlso
                          imgManifest.Manifest.HasKind(AddonKind.Column) AndAlso
                          vidManifest.Manifest.HasKind(AddonKind.Column) AndAlso
                          docManifest.Manifest.HasKind(AddonKind.Column) AndAlso
                          imgColsOk AndAlso vidColsOk AndAlso docColsOk
        Check("addon:starter-manifests-valid", manifestsOk,
              $"img={imgManifest.Ok}/{imgManifest.Problem} vid={vidManifest.Ok}/{vidManifest.Problem} doc={docManifest.Ok}/{docManifest.Problem} base={baseDir}")

        Dim fixDir = Path.Combine(folder, "starter-fixtures")
        Dim storeDir = Path.Combine(fixDir, "store")
        Directory.CreateDirectory(fixDir)
        Directory.CreateDirectory(storeDir)

        ' Build synthetic image fixtures.
        Dim jpgPath = Path.Combine(fixDir, "photo.jpg")
        Dim pngPath = Path.Combine(fixDir, "icon.png")
        Dim bmpPath = Path.Combine(fixDir, "sample.bmp")
        Dim gifPath = Path.Combine(fixDir, "anim.gif")
        Dim webpPath = Path.Combine(fixDir, "alpha.webp")
        Dim badJpgPath = Path.Combine(fixDir, "corrupt.jpg")
        Dim txtPath = Path.Combine(fixDir, "readme.txt")
        File.WriteAllBytes(jpgPath, BuildSyntheticJpegWithExif(1920, 1080, "Canon", "Canon EOS R6", 1, 1UI, 250UI, 28UI, 10UI, 400, 50UI, 1UI))
        File.WriteAllBytes(pngPath, BuildSyntheticPng(640, 480, 8, 6))
        File.WriteAllBytes(bmpPath, BuildSyntheticBmp(320, 240, 24))
        File.WriteAllBytes(gifPath, BuildSyntheticGif(120, 90, 8))
        File.WriteAllBytes(webpPath, BuildSyntheticWebpVp8l(100, 80, True))
        File.WriteAllBytes(badJpgPath, New Byte() {&HFF, &HD8, &HFF, &HE1, &H0, &H5})
        File.WriteAllText(txtPath, "plain text")

        ' Build synthetic video fixtures.
        Dim mp4Path = Path.Combine(fixDir, "clip.mp4")
        Dim mkvPath = Path.Combine(fixDir, "movie.mkv")
        Dim aviPath = Path.Combine(fixDir, "old.avi")
        Dim badMp4Path = Path.Combine(fixDir, "corrupt.mp4")
        File.WriteAllBytes(mp4Path, BuildSyntheticMp4(1920, 1080, 83, 30, "avc1", "mp4a"))
        File.WriteAllBytes(mkvPath, BuildSyntheticMkv(1280, 720, 125000.0, 24.0, "V_VP9", "A_OPUS"))
        File.WriteAllBytes(aviPath, BuildSyntheticAvi(640, 360, 25, 500, "MJPG"))
        File.WriteAllBytes(badMp4Path, New Byte() {0, 0, 0, 4, &H66, &H74})

        ' Build synthetic document fixtures.
        Dim pdfPath = Path.Combine(fixDir, "manual.pdf")
        Dim docxPath = Path.Combine(fixDir, "report.docx")
        Dim epubPath = Path.Combine(fixDir, "book.epub")
        Dim fb2Path = Path.Combine(fixDir, "novel.fb2")
        Dim badPdfPath = Path.Combine(fixDir, "corrupt.pdf")
        File.WriteAllBytes(pdfPath, Encoding.Latin1.GetBytes("%PDF-1.4" & vbLf & "1 0 obj << /Type /Pages /Count 7 >> endobj" & vbLf & "2 0 obj << /Title (Field Manual) /Author (Ada Lovelace) /Subject (Testing) >> endobj" & vbLf & "%%EOF"))
        BuildSyntheticDocx(docxPath, "Quarterly Report", "Grace Hopper", "Metrics", 12)
        BuildSyntheticEpub(epubPath, "Deep Space", "Isaac Asimov", 4)
        File.WriteAllText(fb2Path, "<?xml version=""1.0"" encoding=""utf-8""?><FictionBook><description><title-info><genre>sf</genre><author><first-name>Stanislaw</first-name><last-name>Lem</last-name></author><book-title>Solaris</book-title></title-info></description></FictionBook>", Encoding.UTF8)
        File.WriteAllBytes(badPdfPath, Encoding.Latin1.GetBytes("%PDF-broken"))

        Dim savedStoreOverride = PackagingInfo.OverrideForTest
        Try
            PackagingInfo.OverrideForTest = False
            AddonRegistry.UseStore(New AddonStore(storeDir))

            ' 2. Image facts over live out-of-process AddonChannel v1.
            Dim imgHost = AddonRegistry.HostOf(StarterColumnAddons.ImageId)
            Dim imgReply = imgHost?.RequestJson("columns", New JsonObject() From {
                {"paths", New JsonArray(jpgPath, pngPath, bmpPath, gifPath, webpPath, badJpgPath)}
            }, imgHost.EffectiveLimit())
            Dim imgVals = TryCast(imgReply?.Answer?("values"), JsonObject)
            Dim jpgRow = TryCast(imgVals?(jpgPath), JsonObject)
            Dim pngRow = TryCast(imgVals?(pngPath), JsonObject)
            Dim bmpRow = TryCast(imgVals?(bmpPath), JsonObject)
            Dim gifRow = TryCast(imgVals?(gifPath), JsonObject)
            Dim webpRow = TryCast(imgVals?(webpPath), JsonObject)
            Dim badJpgRow = TryCast(imgVals?(badJpgPath), JsonObject)
            Dim imgOk = imgReply IsNot Nothing AndAlso imgReply.Ok AndAlso
                        jpgRow IsNot Nothing AndAlso
                        StrOf(jpgRow, "dimensions") = "1920 x 1080" AndAlso
                        IntOf(jpgRow, "bitDepth") = 24 AndAlso
                        StrOf(jpgRow, "camera") = "Canon EOS R6" AndAlso
                        IntOf(jpgRow, "iso") = 400 AndAlso
                        StrOf(jpgRow, "exposure") = "1/250 s" AndAlso
                        StrOf(jpgRow, "aperture") = "f/2.8" AndAlso
                        StrOf(jpgRow, "focalLength") = "50 mm" AndAlso
                        IntOf(jpgRow, "orientation") = 1 AndAlso
                        pngRow IsNot Nothing AndAlso StrOf(pngRow, "dimensions") = "640 x 480" AndAlso IntOf(pngRow, "bitDepth") = 32 AndAlso
                        bmpRow IsNot Nothing AndAlso StrOf(bmpRow, "dimensions") = "320 x 240" AndAlso IntOf(bmpRow, "bitDepth") = 24 AndAlso
                        gifRow IsNot Nothing AndAlso StrOf(gifRow, "dimensions") = "120 x 90" AndAlso IntOf(gifRow, "bitDepth") = 8 AndAlso
                        webpRow IsNot Nothing AndAlso StrOf(webpRow, "dimensions") = "100 x 80" AndAlso IntOf(webpRow, "bitDepth") = 32 AndAlso
                        badJpgRow IsNot Nothing AndAlso badJpgRow.Count = 0
            Check("addon:starter-image-facts", imgOk,
                  $"ok={imgReply?.Ok} jpg={jpgRow?.ToJsonString()} png={pngRow?.ToJsonString()} bmp={bmpRow?.ToJsonString()} gif={gifRow?.ToJsonString()} webp={webpRow?.ToJsonString()} prob={imgReply?.Problem}")

            ' 3. Video facts over live out-of-process AddonChannel v1.
            Dim vidHost = AddonRegistry.HostOf(StarterColumnAddons.VideoId)
            Dim vidReply = vidHost?.RequestJson("columns", New JsonObject() From {
                {"paths", New JsonArray(mp4Path, mkvPath, aviPath, badMp4Path)}
            }, vidHost.EffectiveLimit())
            Dim vidVals = TryCast(vidReply?.Answer?("values"), JsonObject)
            Dim mp4Row = TryCast(vidVals?(mp4Path), JsonObject)
            Dim mkvRow = TryCast(vidVals?(mkvPath), JsonObject)
            Dim aviRow = TryCast(vidVals?(aviPath), JsonObject)
            Dim badMp4Row = TryCast(vidVals?(badMp4Path), JsonObject)
            Dim vidOk = vidReply IsNot Nothing AndAlso vidReply.Ok AndAlso
                        mp4Row IsNot Nothing AndAlso
                        StrOf(mp4Row, "resolution") = "1920 x 1080" AndAlso
                        StrOf(mp4Row, "duration") = "01:23" AndAlso
                        Math.Abs(DblOf(mp4Row, "fps") - 30.0) < 0.1 AndAlso
                        StrOf(mp4Row, "codec") = "H.264 / AAC" AndAlso
                        mkvRow IsNot Nothing AndAlso
                        StrOf(mkvRow, "resolution") = "1280 x 720" AndAlso
                        StrOf(mkvRow, "duration") = "02:05" AndAlso
                        Math.Abs(DblOf(mkvRow, "fps") - 24.0) < 0.1 AndAlso
                        StrOf(mkvRow, "codec") = "VP9 / Opus" AndAlso
                        aviRow IsNot Nothing AndAlso
                        StrOf(aviRow, "resolution") = "640 x 360" AndAlso
                        StrOf(aviRow, "duration") = "00:20" AndAlso
                        Math.Abs(DblOf(aviRow, "fps") - 25.0) < 0.1 AndAlso
                        StrOf(aviRow, "codec") = "MJPEG" AndAlso
                        badMp4Row IsNot Nothing AndAlso badMp4Row.Count = 0
            Check("addon:starter-video-facts", vidOk,
                  $"ok={vidReply?.Ok} mp4={mp4Row?.ToJsonString()} mkv={mkvRow?.ToJsonString()} avi={aviRow?.ToJsonString()} prob={vidReply?.Problem}")

            ' 4. Document facts over live out-of-process AddonChannel v1.
            Dim docHost = AddonRegistry.HostOf(StarterColumnAddons.DocId)
            Dim docReply = docHost?.RequestJson("columns", New JsonObject() From {
                {"paths", New JsonArray(pdfPath, docxPath, epubPath, fb2Path, badPdfPath)}
            }, docHost.EffectiveLimit())
            Dim docVals = TryCast(docReply?.Answer?("values"), JsonObject)
            Dim pdfRow = TryCast(docVals?(pdfPath), JsonObject)
            Dim docxRow = TryCast(docVals?(docxPath), JsonObject)
            Dim epubRow = TryCast(docVals?(epubPath), JsonObject)
            Dim fb2Row = TryCast(docVals?(fb2Path), JsonObject)
            Dim badPdfRow = TryCast(docVals?(badPdfPath), JsonObject)
            Dim docOk = docReply IsNot Nothing AndAlso docReply.Ok AndAlso
                        pdfRow IsNot Nothing AndAlso IntOf(pdfRow, "pages") = 7 AndAlso StrOf(pdfRow, "title") = "Field Manual" AndAlso StrOf(pdfRow, "author") = "Ada Lovelace" AndAlso
                        docxRow IsNot Nothing AndAlso IntOf(docxRow, "pages") = 12 AndAlso StrOf(docxRow, "title") = "Quarterly Report" AndAlso StrOf(docxRow, "author") = "Grace Hopper" AndAlso
                        epubRow IsNot Nothing AndAlso IntOf(epubRow, "pages") = 4 AndAlso StrOf(epubRow, "title") = "Deep Space" AndAlso StrOf(epubRow, "author") = "Isaac Asimov" AndAlso
                        fb2Row IsNot Nothing AndAlso StrOf(fb2Row, "title") = "Solaris" AndAlso StrOf(fb2Row, "author") = "Stanislaw Lem" AndAlso
                        badPdfRow IsNot Nothing AndAlso badPdfRow.Count = 0
            Check("addon:starter-doc-facts", docOk,
                  $"ok={docReply?.Ok} pdf={pdfRow?.ToJsonString()} docx={docxRow?.ToJsonString()} epub={epubRow?.ToJsonString()} fb2={fb2Row?.ToJsonString()} prob={docReply?.Problem}")

            ' 5. Background ColumnValueFiller against P01 owner views, timeout persistence, toggle, remove protection, Store build.
            Dim reg = ColumnProviderRegistry.CreateDefault()
            AddonColumnSync.SyncRegistry(reg)
            Dim fieldsOk = reg.FindField("addon.image.dimensions") IsNot Nothing AndAlso reg.IsAsyncField("addon.image.dimensions") AndAlso
                           reg.FindField("addon.video.fps") IsNot Nothing AndAlso reg.IsAsyncField("addon.video.fps") AndAlso
                           reg.FindField("addon.doc.pages") IsNot Nothing AndAlso reg.IsAsyncField("addon.doc.pages")

            Dim viewStore As New ColumnViewStore()
            Dim photoItem As New PanelItem("photo.jpg", 100, DateTime.Now, False) With {.FullPath = jpgPath}
            Dim videoItem As New PanelItem("clip.mp4", 100, DateTime.Now, False) With {.FullPath = mp4Path}
            Dim docItem As New PanelItem("manual.pdf", 100, DateTime.Now, False) With {.FullPath = pdfPath}
            Dim txtItem As New PanelItem("readme.txt", 10, DateTime.Now, False) With {.FullPath = txtPath}
            Dim batchItems = {photoItem, videoItem, docItem, txtItem}

            Dim bgOk = True
            Dim bgDetail = ""
            Using filler As New ColumnValueFiller(reg)
                Dim checkView = Function(viewId As String, targetItem As PanelItem, fieldId As String, expected As String) As Boolean
                                    Dim vDef = viewStore.FindById(viewId)
                                    If vDef Is Nothing Then
                                        bgDetail &= viewId & ":missing "
                                        Return False
                                    End If
                                    Dim sw = Stopwatch.StartNew()
                                    filler.BeginFill(fixDir, batchItems, vDef, 0, 10, CultureInfo.InvariantCulture, New LookOptions())
                                    Dim beginMs = sw.ElapsedMilliseconds
                                    Dim done = filler.WaitForIdleAsync(4000).GetAwaiter().GetResult()
                                    Dim val As ColumnValue = Nothing
                                    Dim txtVal As ColumnValue = Nothing
                                    filler.TryGetValue(targetItem, fieldId, val)
                                    filler.TryGetValue(txtItem, fieldId, txtVal)
                                    Dim ok = beginMs < 100 AndAlso done AndAlso val IsNot Nothing AndAlso val.DisplayText = expected AndAlso
                                             txtVal IsNot Nothing AndAlso txtVal.Outcome = ColumnValueOutcome.Unsupported
                                    If Not ok Then bgDetail &= $"{viewId}/{fieldId}:begin={beginMs}ms,done={done},got={val?.DisplayText},txt={txtVal?.Outcome} "
                                    Return ok
                                End Function
                bgOk = bgOk AndAlso checkView("photo-date-size", photoItem, "addon.image.dimensions", "1920 x 1080")
                bgOk = bgOk AndAlso checkView("photo-exif", photoItem, "addon.image.bitDepth", "24")
                bgOk = bgOk AndAlso checkView("photo-exif", photoItem, "addon.image.camera", "Canon EOS R6")
                bgOk = bgOk AndAlso checkView("video-info", videoItem, "addon.video.resolution", "1920 x 1080")
                bgOk = bgOk AndAlso checkView("video-info", videoItem, "addon.video.fps", "30")
                bgOk = bgOk AndAlso checkView("video-info", videoItem, "addon.video.codec", "H.264 / AAC")
                bgOk = bgOk AndAlso checkView("pdf-info", docItem, "addon.doc.pages", "7")
                bgOk = bgOk AndAlso checkView("ebooks", docItem, "addon.doc.author", "Ada Lovelace")
            End Using

            Dim prob As String = Nothing
            Dim toOk = AddonRegistry.SetTimeout(StarterColumnAddons.ImageId, 7, prob)
            Dim reloadedTimeout = New AddonStore(storeDir).GetStarterOverride(StarterColumnAddons.ImageId)?.TimeoutSeconds
            Dim liveTimeout = CInt(Math.Round(imgHost.EffectiveLimit().TotalSeconds))
            Dim disOk = AddonRegistry.SetEnabled(StarterColumnAddons.DocId, False, prob)
            AddonColumnSync.SyncRegistry(reg)
            Dim docGone = reg.FindField("addon.doc.pages") Is Nothing
            Dim enOk = AddonRegistry.SetEnabled(StarterColumnAddons.DocId, True, prob)
            AddonColumnSync.SyncRegistry(reg)
            Dim docBack = reg.FindField("addon.doc.pages") IsNot Nothing
            Dim removeRefused = Not AddonRegistry.Remove(StarterColumnAddons.ImageId, prob)
            Dim installedEmpty = AddonRegistry.Installed().Count = 0

            PackagingInfo.OverrideForTest = True
            AddonRegistry.ReloadStore()
            Dim storeAllowsStarters = AddonRegistry.ByKind(AddonKind.Column).Any(Function(d) d.Id = StarterColumnAddons.ImageId) AndAlso
                                      AddonRegistry.HostOf(StarterColumnAddons.ImageId) IsNot Nothing
            Dim cfgOk = toOk AndAlso reloadedTimeout.HasValue AndAlso reloadedTimeout.Value = 7 AndAlso liveTimeout = 7 AndAlso
                        disOk AndAlso docGone AndAlso enOk AndAlso docBack AndAlso
                        removeRefused AndAlso installedEmpty AndAlso storeAllowsStarters

            Check("addon:starter-views-bg-and-config",
                  fieldsOk AndAlso bgOk AndAlso cfgOk,
                  $"fields={fieldsOk} bg={bgOk}({bgDetail.Trim()}) cfg={cfgOk} to={reloadedTimeout}/{liveTimeout} dis={docGone}/{docBack} rmRefused={removeRefused} inst={AddonRegistry.Installed().Count} store={storeAllowsStarters}")
        Finally
            PackagingInfo.OverrideForTest = savedStoreOverride
            AddonRegistry.ResetStoreForTest()
        End Try
    End Sub

    Private Function StrOf(obj As JsonObject, key As String) As String
        Return If(obj?(key)?.ToString(), "")
    End Function

    Private Function IntOf(obj As JsonObject, key As String) As Integer
        Try
            Return If(obj?(key) Is Nothing, -1, obj(key).GetValue(Of Integer)())
        Catch
            Return -1
        End Try
    End Function

    Private Function DblOf(obj As JsonObject, key As String) As Double
        Try
            Return If(obj?(key) Is Nothing, -1.0, obj(key).GetValue(Of Double)())
        Catch
            Return -1.0
        End Try
    End Function

    ' --- Synthetic media & document fixture builders (FILEDO-1534) ---

    Private Function BuildSyntheticJpegWithExif(width As Integer, height As Integer, make As String, model As String,
                                                orientation As UShort, expNum As UInteger, expDen As UInteger,
                                                fNum As UInteger, fDen As UInteger, iso As UShort,
                                                focalNum As UInteger, focalDen As UInteger) As Byte()
        Using tiffMs As New MemoryStream()
            Dim makeBytes = Encoding.ASCII.GetBytes(make & ChrW(0))
            Dim modelBytes = Encoding.ASCII.GetBytes(model & ChrW(0))
            Dim ifd0Off = 8
            Dim ifd0Count = 4
            Dim ifd0Size = 2 + ifd0Count * 12 + 4
            Dim makeOff = ifd0Off + ifd0Size
            Dim modelOff = makeOff + makeBytes.Length
            Dim exifIfdOff = modelOff + modelBytes.Length
            Dim exifCount = 4
            Dim exifSize = 2 + exifCount * 12 + 4
            Dim expOff = exifIfdOff + exifSize
            Dim fOff = expOff + 8
            Dim focalOff = fOff + 8

            WriteAscii(tiffMs, "II")
            WriteU16LE(tiffMs, 42US)
            WriteU32LE(tiffMs, CUInt(ifd0Off))

            WriteU16LE(tiffMs, CUShort(ifd0Count))
            WriteIfdEntryLE(tiffMs, &H10FUS, 2US, CUInt(makeBytes.Length), CUInt(makeOff))
            WriteIfdEntryLE(tiffMs, &H110US, 2US, CUInt(modelBytes.Length), CUInt(modelOff))
            WriteIfdEntryLE(tiffMs, &H112US, 3US, 1UI, CUInt(orientation))
            WriteIfdEntryLE(tiffMs, &H8769US, 4US, 1UI, CUInt(exifIfdOff))
            WriteU32LE(tiffMs, 0UI)

            tiffMs.Write(makeBytes, 0, makeBytes.Length)
            tiffMs.Write(modelBytes, 0, modelBytes.Length)

            WriteU16LE(tiffMs, CUShort(exifCount))
            WriteIfdEntryLE(tiffMs, &H829AUS, 5US, 1UI, CUInt(expOff))
            WriteIfdEntryLE(tiffMs, &H829DUS, 5US, 1UI, CUInt(fOff))
            WriteIfdEntryLE(tiffMs, &H8827US, 3US, 1UI, CUInt(iso))
            WriteIfdEntryLE(tiffMs, &H920AUS, 5US, 1UI, CUInt(focalOff))
            WriteU32LE(tiffMs, 0UI)

            WriteU32LE(tiffMs, expNum) : WriteU32LE(tiffMs, expDen)
            WriteU32LE(tiffMs, fNum) : WriteU32LE(tiffMs, fDen)
            WriteU32LE(tiffMs, focalNum) : WriteU32LE(tiffMs, focalDen)

            Dim tiff = tiffMs.ToArray()
            Using ms As New MemoryStream()
                ms.Write({&HFF, &HD8}, 0, 2) ' SOI
                ' APP1 Exif
                ms.Write({&HFF, &HE1}, 0, 2)
                WriteU16BE(ms, CUShort(2 + 6 + tiff.Length))
                ms.Write(Encoding.ASCII.GetBytes("Exif" & ChrW(0) & ChrW(0)), 0, 6)
                ms.Write(tiff, 0, tiff.Length)
                ' SOF0
                ms.Write({&HFF, &HC0}, 0, 2)
                WriteU16BE(ms, 17US)
                ms.WriteByte(8)
                WriteU16BE(ms, CUShort(height))
                WriteU16BE(ms, CUShort(width))
                ms.WriteByte(3)
                ms.Write({1, &H11, 0, 2, &H11, 0, 3, &H11, 0}, 0, 9)
                ' EOI
                ms.Write({&HFF, &HD9}, 0, 2)
                Return ms.ToArray()
            End Using
        End Using
    End Function

    Private Function BuildSyntheticPng(width As Integer, height As Integer, bitDepth As Byte, colorType As Byte) As Byte()
        Using ms As New MemoryStream()
            ms.Write({&H89, &H50, &H4E, &H47, &HD, &HA, &H1A, &HA}, 0, 8)
            WriteU32BE(ms, 13UI)
            WriteAscii(ms, "IHDR")
            WriteU32BE(ms, CUInt(width))
            WriteU32BE(ms, CUInt(height))
            ms.Write({bitDepth, colorType, 0, 0, 0}, 0, 5)
            WriteU32BE(ms, 0UI) ' dummy CRC
            WriteU32BE(ms, 0UI)
            WriteAscii(ms, "IEND")
            WriteU32BE(ms, 0UI)
            Return ms.ToArray()
        End Using
    End Function

    Private Function BuildSyntheticBmp(width As Integer, height As Integer, bpp As UShort) As Byte()
        Using ms As New MemoryStream()
            WriteAscii(ms, "BM")
            WriteU32LE(ms, 54UI)
            WriteU32LE(ms, 0UI)
            WriteU32LE(ms, 54UI)
            WriteU32LE(ms, 40UI) ' BITMAPINFOHEADER
            WriteU32LE(ms, CUInt(width))
            WriteU32LE(ms, CUInt(height))
            WriteU16LE(ms, 1US)
            WriteU16LE(ms, bpp)
            ms.Write(New Byte(23) {}, 0, 24)
            Return ms.ToArray()
        End Using
    End Function

    Private Function BuildSyntheticGif(width As Integer, height As Integer, bitDepth As Integer) As Byte()
        Using ms As New MemoryStream()
            WriteAscii(ms, "GIF89a")
            WriteU16LE(ms, CUShort(width))
            WriteU16LE(ms, CUShort(height))
            ms.WriteByte(CByte(&H80 Or (Math.Max(1, Math.Min(8, bitDepth)) - 1)))
            ms.Write({0, 0, &H3B}, 0, 3)
            Return ms.ToArray()
        End Using
    End Function

    Private Function BuildSyntheticWebpVp8l(width As Integer, height As Integer, hasAlpha As Boolean) As Byte()
        Dim bits = CUInt(width - 1) Or (CUInt(height - 1) << 14) Or If(hasAlpha, 1UI << 28, 0UI)
        Using ms As New MemoryStream()
            WriteAscii(ms, "RIFF")
            WriteU32LE(ms, 18UI)
            WriteAscii(ms, "WEBP")
            WriteAscii(ms, "VP8L")
            WriteU32LE(ms, 6UI)
            ms.WriteByte(&H2F)
            WriteU32LE(ms, bits)
            ms.WriteByte(0)
            Return ms.ToArray()
        End Using
    End Function

    Private Function BuildSyntheticMp4(width As Integer, height As Integer, durationSecs As Integer, fps As Integer,
                                       videoFourCc As String, audioFourCc As String) As Byte()
        Dim ftyp = IsoBox("ftyp", Encoding.ASCII.GetBytes("isom"), New Byte() {0, 0, 2, 0}, Encoding.ASCII.GetBytes("isom"))

        Dim mvhdBody As New MemoryStream()
        WriteU32BE(mvhdBody, 0UI) ' ver/flags
        WriteU32BE(mvhdBody, 0UI) ' ctime
        WriteU32BE(mvhdBody, 0UI) ' mtime
        WriteU32BE(mvhdBody, 1000UI) ' timescale
        WriteU32BE(mvhdBody, CUInt(durationSecs * 1000)) ' duration
        mvhdBody.Write(New Byte(80 - 1) {}, 0, 80)
        Dim mvhd = IsoBox("mvhd", mvhdBody.ToArray())

        Dim tkhdBody As New MemoryStream()
        WriteU32BE(tkhdBody, 0UI) ' ver/flags
        tkhdBody.Write(New Byte(72 - 1) {}, 0, 72)
        WriteU32BE(tkhdBody, CUInt(width) << 16)
        WriteU32BE(tkhdBody, CUInt(height) << 16)
        Dim tkhd = IsoBox("tkhd", tkhdBody.ToArray())

        Dim mdhdBody As New MemoryStream()
        WriteU32BE(mdhdBody, 0UI) : WriteU32BE(mdhdBody, 0UI) : WriteU32BE(mdhdBody, 0UI)
        WriteU32BE(mdhdBody, 30000UI)
        WriteU32BE(mdhdBody, CUInt(durationSecs * 30000))
        mdhdBody.Write(New Byte(3) {}, 0, 4)
        Dim mdhd = IsoBox("mdhd", mdhdBody.ToArray())

        Dim hdlrV = IsoBox("hdlr", New Byte(7) {}, Encoding.ASCII.GetBytes("vide"), New Byte(11) {})
        Dim stsdVEntry As New MemoryStream()
        WriteU32BE(stsdVEntry, 44UI)
        WriteAscii(stsdVEntry, videoFourCc)
        stsdVEntry.Write(New Byte(23) {}, 0, 24)
        WriteU16BE(stsdVEntry, CUShort(width))
        WriteU16BE(stsdVEntry, CUShort(height))
        stsdVEntry.Write(New Byte(7) {}, 0, 8)
        Dim stsdV = IsoBox("stsd", New Byte(3) {}, New Byte() {0, 0, 0, 1}, stsdVEntry.ToArray())
        Dim sttsBody As New MemoryStream()
        WriteU32BE(sttsBody, 0UI)
        WriteU32BE(sttsBody, 1UI)
        WriteU32BE(sttsBody, CUInt(durationSecs * fps))
        WriteU32BE(sttsBody, CUInt(30000 \ fps))
        Dim stts = IsoBox("stts", sttsBody.ToArray())
        Dim vTrak = IsoBox("trak", tkhd, IsoBox("mdia", mdhd, hdlrV, IsoBox("minf", IsoBox("stbl", stsdV, stts))))

        Dim hdlrA = IsoBox("hdlr", New Byte(7) {}, Encoding.ASCII.GetBytes("soun"), New Byte(11) {})
        Dim stsdAEntry As New MemoryStream()
        WriteU32BE(stsdAEntry, 16UI)
        WriteAscii(stsdAEntry, audioFourCc)
        stsdAEntry.Write(New Byte(7) {}, 0, 8)
        Dim stsdA = IsoBox("stsd", New Byte(3) {}, New Byte() {0, 0, 0, 1}, stsdAEntry.ToArray())
        Dim aTrak = IsoBox("trak", IsoBox("mdia", hdlrA, IsoBox("minf", IsoBox("stbl", stsdA))))

        Dim moov = IsoBox("moov", mvhd, vTrak, aTrak)
        Using ms As New MemoryStream()
            ms.Write(ftyp, 0, ftyp.Length)
            ms.Write(moov, 0, moov.Length)
            Return ms.ToArray()
        End Using
    End Function

    Private Function IsoBox(fourCc As String, ParamArray parts As Byte()()) As Byte()
        Dim total = 8 + parts.Sum(Function(p) p.Length)
        Using ms As New MemoryStream(total)
            WriteU32BE(ms, CUInt(total))
            WriteAscii(ms, fourCc)
            For Each p In parts
                ms.Write(p, 0, p.Length)
            Next
            Return ms.ToArray()
        End Using
    End Function

    Private Function BuildSyntheticMkv(width As Integer, height As Integer, durationMs As Double, fps As Double,
                                       videoCodecId As String, audioCodecId As String) As Byte()
        Dim docType = EbmlEl({&H42, &H82}, Encoding.ASCII.GetBytes("matroska"))
        Dim ebmlHdr = EbmlEl({&H1A, &H45, &HDF, &HA3}, docType)

        Dim tsScale = EbmlEl({&H2A, &HD7, &HB1}, New Byte() {&HF, &H42, &H40}) ' 1000000 ns
        Dim durBuf(7) As Byte
        BinaryPrimitives.WriteDoubleBigEndian(durBuf, durationMs)
        Dim durEl = EbmlEl({&H44, &H89}, durBuf)
        Dim infoEl = EbmlEl({&H15, &H49, &HA9, &H66}, ConcatBytes(tsScale, durEl))

        Dim defDurNs = CUInt(Math.Round(1000000000.0 / fps))
        Dim defDurBuf(3) As Byte
        BinaryPrimitives.WriteUInt32BigEndian(defDurBuf, defDurNs)
        Dim vidW(1) As Byte : BinaryPrimitives.WriteUInt16BigEndian(vidW, CUShort(width))
        Dim vidH(1) As Byte : BinaryPrimitives.WriteUInt16BigEndian(vidH, CUShort(height))
        Dim videoNode = EbmlEl({&HE0}, ConcatBytes(EbmlEl({&HB0}, vidW), EbmlEl({&HBA}, vidH)))
        Dim vTrack = EbmlEl({&HAE}, ConcatBytes(
            EbmlEl({&H83}, New Byte() {1}),
            EbmlEl({&H86}, Encoding.ASCII.GetBytes(videoCodecId)),
            EbmlEl({&H23, &HE3, &H83}, defDurBuf),
            videoNode))
        Dim aTrack = EbmlEl({&HAE}, ConcatBytes(
            EbmlEl({&H83}, New Byte() {2}),
            EbmlEl({&H86}, Encoding.ASCII.GetBytes(audioCodecId))))
        Dim tracksEl = EbmlEl({&H16, &H54, &HAE, &H6B}, ConcatBytes(vTrack, aTrack))
        Dim segment = EbmlEl({&H18, &H53, &H80, &H67}, ConcatBytes(infoEl, tracksEl))
        Return ConcatBytes(ebmlHdr, segment)
    End Function

    Private Function EbmlEl(idBytes As Byte(), payload As Byte()) As Byte()
        Dim sz = payload.Length
        Using ms As New MemoryStream()
            ms.Write(idBytes, 0, idBytes.Length)
            If sz < &H7F Then
                ms.WriteByte(CByte(&H80 Or sz))
            Else
                ms.WriteByte(CByte(&H40 Or ((sz >> 8) And &H3F)))
                ms.WriteByte(CByte(sz And &HFF))
            End If
            ms.Write(payload, 0, payload.Length)
            Return ms.ToArray()
        End Using
    End Function

    Private Function BuildSyntheticAvi(width As Integer, height As Integer, fps As Integer, frames As Integer, fourCc As String) As Byte()
        Dim avih As New MemoryStream()
        WriteU32LE(avih, CUInt(1000000 \ fps)) ' dwMicroSecPerFrame
        avih.Write(New Byte(11) {}, 0, 12)
        WriteU32LE(avih, CUInt(frames)) ' dwTotalFrames
        avih.Write(New Byte(11) {}, 0, 12)
        WriteU32LE(avih, CUInt(width)) ' dwWidth
        WriteU32LE(avih, CUInt(height)) ' dwHeight
        avih.Write(New Byte(15) {}, 0, 16)
        Dim avihChunk = RiffChunk("avih", avih.ToArray())

        Dim strh As New MemoryStream()
        WriteAscii(strh, "vids")
        WriteAscii(strh, fourCc)
        strh.Write(New Byte(11) {}, 0, 12)
        WriteU32LE(strh, 1UI) ' dwScale
        WriteU32LE(strh, CUInt(fps)) ' dwRate
        WriteU32LE(strh, 0UI) ' dwStart
        WriteU32LE(strh, CUInt(frames)) ' dwLength
        strh.Write(New Byte(19) {}, 0, 20)
        Dim strl = RiffList("strl", RiffChunk("strh", strh.ToArray()))
        Dim hdrl = RiffList("hdrl", ConcatBytes(avihChunk, strl))
        Dim body = ConcatBytes(Encoding.ASCII.GetBytes("AVI "), hdrl)
        Return RiffChunk("RIFF", body)
    End Function

    Private Function RiffChunk(fourCc As String, payload As Byte()) As Byte()
        Using ms As New MemoryStream()
            WriteAscii(ms, fourCc)
            WriteU32LE(ms, CUInt(payload.Length))
            ms.Write(payload, 0, payload.Length)
            If payload.Length Mod 2 = 1 Then ms.WriteByte(0)
            Return ms.ToArray()
        End Using
    End Function

    Private Function RiffList(listType As String, payload As Byte()) As Byte()
        Return RiffChunk("LIST", ConcatBytes(Encoding.ASCII.GetBytes(listType), payload))
    End Function

    Private Sub BuildSyntheticDocx(path As String, title As String, author As String, subject As String, pages As Integer)
        Using fs = File.Create(path)
            Using zip As New ZipArchive(fs, ZipArchiveMode.Create)
                WriteZipText(zip, "docProps/core.xml",
                             $"<?xml version=""1.0"" encoding=""utf-8""?><cp:coreProperties xmlns:cp=""http://schemas.openxmlformats.org/package/2006/metadata/core-properties"" xmlns:dc=""http://purl.org/dc/elements/1.1/""><dc:title>{title}</dc:title><dc:creator>{author}</dc:creator><dc:subject>{subject}</dc:subject></cp:coreProperties>")
                WriteZipText(zip, "docProps/app.xml",
                             $"<?xml version=""1.0"" encoding=""utf-8""?><Properties xmlns=""http://schemas.openxmlformats.org/officeDocument/2006/extended-properties""><Pages>{pages}</Pages></Properties>")
            End Using
        End Using
    End Sub

    Private Sub BuildSyntheticEpub(path As String, title As String, author As String, spineItems As Integer)
        Using fs = File.Create(path)
            Using zip As New ZipArchive(fs, ZipArchiveMode.Create)
                WriteZipText(zip, "META-INF/container.xml",
                             "<?xml version=""1.0"" encoding=""utf-8""?><container version=""1.0"" xmlns=""urn:oasis:names:tc:opendocument:xmlns:container""><rootfiles><rootfile full-path=""OEBPS/content.opf"" media-type=""application/oebps-package+xml""/></rootfiles></container>")
                Dim refs = String.Concat(Enumerable.Range(1, spineItems).Select(Function(i) $"<itemref idref=""c{i}""/>"))
                WriteZipText(zip, "OEBPS/content.opf",
                             $"<?xml version=""1.0"" encoding=""utf-8""?><package xmlns=""http://www.idpf.org/2007/opf"" version=""3.0""><metadata xmlns:dc=""http://purl.org/dc/elements/1.1/""><dc:title>{title}</dc:title><dc:creator>{author}</dc:creator></metadata><spine>{refs}</spine></package>")
            End Using
        End Using
    End Sub

    Private Sub WriteZipText(zip As ZipArchive, entryPath As String, content As String)
        Dim entry = zip.CreateEntry(entryPath)
        Using s = entry.Open()
            Dim b = Encoding.UTF8.GetBytes(content)
            s.Write(b, 0, b.Length)
        End Using
    End Sub

    Private Sub WriteAscii(s As Stream, text As String)
        Dim b = Encoding.ASCII.GetBytes(text)
        s.Write(b, 0, b.Length)
    End Sub

    Private Sub WriteU16LE(s As Stream, v As UShort)
        Dim b(1) As Byte
        BinaryPrimitives.WriteUInt16LittleEndian(b, v)
        s.Write(b, 0, 2)
    End Sub

    Private Sub WriteU16BE(s As Stream, v As UShort)
        Dim b(1) As Byte
        BinaryPrimitives.WriteUInt16BigEndian(b, v)
        s.Write(b, 0, 2)
    End Sub

    Private Sub WriteU32LE(s As Stream, v As UInteger)
        Dim b(3) As Byte
        BinaryPrimitives.WriteUInt32LittleEndian(b, v)
        s.Write(b, 0, 4)
    End Sub

    Private Sub WriteU32BE(s As Stream, v As UInteger)
        Dim b(3) As Byte
        BinaryPrimitives.WriteUInt32BigEndian(b, v)
        s.Write(b, 0, 4)
    End Sub

    Private Sub WriteIfdEntryLE(s As Stream, tag As UShort, typ As UShort, count As UInteger, valOrOff As UInteger)
        WriteU16LE(s, tag)
        WriteU16LE(s, typ)
        WriteU32LE(s, count)
        WriteU32LE(s, valOrOff)
    End Sub

    Private Function ConcatBytes(ParamArray chunks As Byte()()) As Byte()
        Dim total = chunks.Sum(Function(c) c.Length)
        Dim res(total - 1) As Byte
        Dim off = 0
        For Each c In chunks
            Buffer.BlockCopy(c, 0, res, off, c.Length)
            off += c.Length
        Next
        Return res
    End Function

    Private Delegate Function WindowVisitor(hwnd As IntPtr, lParam As IntPtr) As Boolean

    <DllImport("user32.dll")>
    Private Function EnumWindows(visitor As WindowVisitor, lParam As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function GetWindowThreadProcessId(hwnd As IntPtr, ByRef processId As Integer) As Integer
    End Function

    <DllImport("user32.dll", CharSet:=CharSet.Unicode)>
    Private Function SendMessageTimeout(hwnd As IntPtr, msg As UInteger, wParam As IntPtr, lParam As IntPtr,
                                        flags As UInteger, timeoutMs As UInteger, ByRef result As IntPtr) As IntPtr
    End Function

    Private Function TopWindowsOf(processId As Integer) As List(Of IntPtr)
        Dim found As New List(Of IntPtr)()
        EnumWindows(Function(hwnd, lParam)
                        Dim owner = 0
                        GetWindowThreadProcessId(hwnd, owner)
                        If owner = processId Then found.Add(hwnd)
                        Return True
                    End Function, IntPtr.Zero)
        Return found
    End Function

    Private Sub CheckPaths()
        Dim id As String = Nothing, inner As String = Nothing
        Check("addon:path-form", AddonPlace.Split(AddonPlace.PathOf("phone", "DCIM/Camera"), id, inner) AndAlso id = "phone" AndAlso
              inner = "DCIM/Camera" AndAlso AddonPlace.Split(AddonPlace.PathOf("phone"), id, inner) AndAlso inner = "" AndAlso
              Not AddonPlace.IsAddonPath("C:\addons") AndAlso Not FolderWatch.ShouldWatch(AddonPlace.PathOf("phone"), "always", "") AndAlso
              Not NetworkPlaces.Wakes(AddonPlace.PathOf("phone")))
    End Sub
End Module
