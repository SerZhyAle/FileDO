Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading

' Other devices' folders in filedo_commander.exe --selftest (FILEDO-0452), with folders of this PC standing in for the
' devices' folders behind the same client interface: the place lists, both copy directions run as transfers with
' progress, a clash keeps both, a move keeps a source whose copy or delete failed, a connection dropped mid-copy names
' what came through and leaves no partial file, F7/F8 below the top only, a protected folder takes its PIN once and
' forgets a refused one, a folder this Commander cannot open stays listed, no PIN reaches a file, sign-out forgets
' the PINs and the temporary copies go with their session. The real-server rows (direct, tunnel, changed key,
' unsupported protection, wrong PIN over SSH) run in SelfTestExchange against the exchange fixture's producer.
Friend Module SelfTestDevices

    Private Const Pin As String = "246813"
    Private Const Secret As String = "descriptor-pass-7731"

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    ' In the program a click always comes from the message loop, so what follows an Await returns to the window's
    ' thread. A check that clicks outside a loop needs the same context: without it the rest of the click runs on a
    ' pool thread and the first touch of the window ends the process.
    Private Sub OnWindowContext(work As Action)
        Dim before = SynchronizationContext.Current
        SynchronizationContext.SetSynchronizationContext(
            New System.Windows.Threading.DispatcherSynchronizationContext(System.Windows.Threading.Dispatcher.CurrentDispatcher))
        Try
            work()
        Finally
            SynchronizationContext.SetSynchronizationContext(before)
        End Try
    End Sub

    Friend Sub Run(root As String)
        Dim missing = ExchangeTexts.Missing()
        Dim failKeys = [Enum].GetValues(Of DeviceFailureKind)().Select(Function(k) DeviceFailure.TextKey(k)).
                       Where(Function(k) Not ExchangeTexts.Lookup(k, "en", Nothing)).ToList()
        Check("devices:texts-five-languages", missing.Count = 0 AndAlso failKeys.Count = 0, String.Join(", ", missing.Concat(failKeys).Take(5)))
        CheckPure()
        CheckLinked()
        CheckRemoteDrives()
        OnWindowContext(Sub() CheckDriveBarUia(root))
        OnWindowContext(Sub() CheckLinkedDeviceConnect(root))
        Dim dlgDetail = ""
        Check("devices:dialogs-no-internal-address", VerifyRemoteDialogs(dlgDetail), dlgDetail)
        CheckRecycleDelete(root)
        CheckTwoLegProgress(root)
        CheckRetryAndReasons(root)
        CheckFailureReportAndRetry(root)
        CheckStagingSafetyAndSpace(root)
        CheckConcurrentProgressAndPool(root)
        CheckSmallFilePipeline(root)
        CheckDirectPeerCopy(root)
        CheckFileDates(root)

        Dim base = Path.Combine(root, "devices")
        Dim remote = Path.Combine(base, "remote")
        Dim guarded = Path.Combine(base, "guarded")
        Dim pc = Path.Combine(base, "pc")
        Directory.CreateDirectory(Path.Combine(remote, "sub", "deep"))
        Directory.CreateDirectory(guarded)
        Directory.CreateDirectory(pc)
        Dim big(200 * 1024 - 1) As Byte
        For i = 0 To big.Length - 1
            big(i) = CByte(i Mod 251)
        Next
        File.WriteAllText(Path.Combine(remote, "a.txt"), "alpha")
        File.WriteAllBytes(Path.Combine(remote, "big.bin"), big)
        File.WriteAllText(Path.Combine(remote, "sub", "b.txt"), "beta")
        File.WriteAllText(Path.Combine(remote, "sub", "deep", "c.txt"), "gamma")
        File.WriteAllText(Path.Combine(guarded, "g.txt"), "guarded")

        Dim savedRetryDelay = DeviceTransfer.RetryDelay
        DeviceTransfer.RetryDelay = Sub(attempt, ct) ct.ThrowIfCancellationRequested()
        Dim made As Integer = 0
        Dim dropNext As Long = -1
        Dim dropRemaining As Integer = 0
        Dim readOnlyNext As Boolean = False
        DeviceSessions.ResetForTest()
        DeviceSessions.EntryIdForTest = "entry-test"
        DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {
            New DeviceFolder With {.ResourceId = "r-open", .DeviceId = "d-1", .DeviceName = "Phone", .Name = "Photos", .IsOnline = True},
            New DeviceFolder With {.ResourceId = "r-pin", .DeviceId = "d-1", .DeviceName = "Phone", .Name = "Private", .IsOnline = True, .RequiresPin = True},
            New DeviceFolder With {.ResourceId = "r-new", .DeviceId = "d-1", .DeviceName = "Phone", .Name = "Future", .IsOnline = True, .CanOpen = False}})
        DeviceSessions.ClientForTest =
            Function(f, givenPin)
                made += 1
                If f.RequiresPin AndAlso givenPin <> Pin Then Throw New DeviceFailure(DeviceFailureKind.WrongPin)
                Dim drop = If(dropRemaining > 0, dropNext, -1L)
                If dropRemaining > 0 Then
                    dropRemaining -= 1
                    If dropRemaining = 0 Then dropNext = -1
                End If
                Dim client As New FolderDeviceClient(If(f.RequiresPin, guarded, remote)) With {.DropAfterBytes = drop, .ReadOnlyFolder = readOnlyNext}
                Return client
            End Function
        Try
            Dim listed = DevicePlace.Read(DevicePlace.PathOf("r-open"), CancellationToken.None)
            Check("devices:list", listed IsNot Nothing AndAlso listed.ErrorCode = 0 AndAlso listed.Items.Any(Function(i) i.Name = "a.txt" AndAlso Not i.IsFolder) AndAlso
                  listed.Items.Any(Function(i) i.Name = "sub" AndAlso i.IsFolder), If(listed?.Problem, ""))
            Check("devices:menu-lists-folders", DeviceSessions.FoldersOf("d-1").Select(Function(f) f.Name).SequenceEqual({"Future", "Photos", "Private"}))

            ' Out of the device folder: a file and a whole folder, one transfer, with byte progress.
            Dim out = Path.Combine(pc, "out")
            Dim t1 As New DeviceTransfer()
            Dim ticks = 0
            AddHandler t1.Progressed, Sub() ticks += 1
            Dim ok1 = t1.CopyOut("r-open", "", {"a.txt", "big.bin", "sub"}, out, False, CancellationToken.None)
            Check("devices:copy-out-job", ok1 AndAlso t1.Done = 4 AndAlso t1.Total = 4 AndAlso ticks > 4 AndAlso t1.BytesDone = t1.BytesTotal AndAlso
                  File.ReadAllText(Path.Combine(out, "sub", "deep", "c.txt")) = "gamma" AndAlso File.ReadAllBytes(Path.Combine(out, "big.bin")).SequenceEqual(big) AndAlso
                  Not Directory.EnumerateFiles(out, "*" & DeviceTransfer.PartSuffix, SearchOption.AllDirectories).Any(),
                  $"done {t1.Done}/{t1.Total} ticks {ticks} problems {String.Join("; ", t1.Problems)}")

            Dim t2 As New DeviceTransfer()
            File.WriteAllText(Path.Combine(out, "a.txt" & DeviceTransfer.PartSuffix), "existing-local-part")
            t2.CopyOut("r-open", "", {"a.txt"}, out, False, CancellationToken.None)
            Check("devices:clash-keeps-both", File.Exists(Path.Combine(out, "a (2).txt")) AndAlso File.ReadAllText(Path.Combine(out, "a.txt")) = "alpha" AndAlso
                  File.ReadAllText(Path.Combine(out, "a.txt" & DeviceTransfer.PartSuffix)) = "existing-local-part")

            ' Into the device folder: a file and a folder, then the same file again (keeps both there too).
            Dim upFolder = Path.Combine(pc, "up")
            Directory.CreateDirectory(Path.Combine(upFolder, "inner"))
            File.WriteAllText(Path.Combine(upFolder, "inner", "u.txt"), "up")
            File.WriteAllText(Path.Combine(pc, "single.txt"), "single")
            Dim t3 As New DeviceTransfer()
            Dim ok3 = t3.CopyIn({Path.Combine(pc, "single.txt"), upFolder}, "r-open", "sub", False, CancellationToken.None)
            Dim existingPart = Path.Combine(remote, "sub", "single.txt" & DeviceTransfer.PartSuffix)
            File.WriteAllText(existingPart, "existing-remote-part")
            Dim t3b As New DeviceTransfer()
            t3b.CopyIn({Path.Combine(pc, "single.txt")}, "r-open", "sub", False, CancellationToken.None)
            Check("devices:copy-in-job", ok3 AndAlso t3.Done = 2 AndAlso File.ReadAllText(Path.Combine(remote, "sub", "up", "inner", "u.txt")) = "up" AndAlso
                  File.Exists(Path.Combine(remote, "sub", "single (2).txt")) AndAlso
                  Directory.EnumerateFiles(remote, "*" & DeviceTransfer.PartSuffix, SearchOption.AllDirectories).SequenceEqual({existingPart}) AndAlso
                  File.ReadAllText(existingPart) = "existing-remote-part",
                  String.Join("; ", t3.Problems))

            Dim moveFolder = Path.Combine(pc, "move-folder")
            Directory.CreateDirectory(Path.Combine(moveFolder, "inner"))
            File.WriteAllText(Path.Combine(moveFolder, "inner", "child.txt"), "child")
            Dim folderUp As New DeviceTransfer()
            Dim folderDown As New DeviceTransfer()
            Dim folderUpOk = folderUp.CopyIn({moveFolder}, "r-open", "sub", True, CancellationToken.None)
            Dim folderDownOk = folderDown.CopyOut("r-open", "sub", {"move-folder"}, Path.Combine(pc, "returned"), True, CancellationToken.None)
            Check("devices:move-folder-both-ways", folderUpOk AndAlso folderDownOk AndAlso Not Directory.Exists(moveFolder) AndAlso
                  Not Directory.Exists(Path.Combine(remote, "sub", "move-folder")) AndAlso
                  File.ReadAllText(Path.Combine(pc, "returned", "move-folder", "inner", "child.txt")) = "child")

            Dim changingFolder = Path.Combine(remote, "changing")
            Directory.CreateDirectory(changingFolder)
            File.WriteAllText(Path.Combine(changingFolder, "old.txt"), "old")
            Dim changing As New DeviceTransfer()
            Dim changedOk = changing.CopyOut("r-open", "", {"changing"}, Path.Combine(pc, "changed"), True, CancellationToken.None,
                Function(local)
                    File.WriteAllText(Path.Combine(changingFolder, "new.txt"), "new")
                    Return True
                End Function)
            Check("devices:move-keeps-new-child", Not changedOk AndAlso File.ReadAllText(Path.Combine(changingFolder, "new.txt")) = "new" AndAlso
                  File.ReadAllText(Path.Combine(pc, "changed", "changing", "old.txt")) = "old")

            ' F6 both ways; a refused source delete or a refused arrival keeps the source.
            Dim t4 As New DeviceTransfer()
            Dim ok4 = t4.CopyOut("r-open", "sub", {"single.txt"}, Path.Combine(pc, "moved"), True, CancellationToken.None)
            Dim t5 As New DeviceTransfer()
            File.WriteAllText(Path.Combine(pc, "goes.txt"), "goes")
            Dim ok5 = t5.CopyIn({Path.Combine(pc, "goes.txt")}, "r-open", "", True, CancellationToken.None)
            Check("devices:move-both-ways", ok4 AndAlso ok5 AndAlso File.Exists(Path.Combine(pc, "moved", "single.txt")) AndAlso
                  Not File.Exists(Path.Combine(remote, "sub", "single.txt")) AndAlso Not File.Exists(Path.Combine(pc, "goes.txt")) AndAlso
                  File.Exists(Path.Combine(remote, "goes.txt")))
            DeviceSessions.Drop("r-open")
            readOnlyNext = True
            Dim t6 As New DeviceTransfer()
            Dim ok6 = t6.CopyOut("r-open", "", {"goes.txt"}, Path.Combine(pc, "moved2"), True, CancellationToken.None)
            File.WriteAllText(Path.Combine(pc, "stays.txt"), "stays")
            Dim t7 As New DeviceTransfer()
            Dim ok7 = t7.CopyIn({Path.Combine(pc, "stays.txt")}, "r-open", "", True, CancellationToken.None)
            Check("devices:move-keeps-source", Not ok6 AndAlso File.Exists(Path.Combine(remote, "goes.txt")) AndAlso
                  File.Exists(Path.Combine(pc, "moved2", "goes.txt")) AndAlso Not ok7 AndAlso File.Exists(Path.Combine(pc, "stays.txt")) AndAlso
                  t7.Unfinished.Contains("stays.txt"), String.Join("; ", t6.Problems.Concat(t7.Problems)))
            DeviceSessions.Drop("r-open")
            readOnlyNext = False

            ' The connection drops on every retry attempt of the first file: the job ends naming what did not come through.
            DeviceSessions.Drop("r-open")
            dropNext = 8 * 1024
            dropRemaining = DeviceTransfer.MaxTransferAttempts
            Dim dropped = Path.Combine(pc, "dropped")
            Dim t8 As New DeviceTransfer()
            Dim ok8 = t8.CopyOut("r-open", "", {"big.bin", "sub"}, dropped, False, CancellationToken.None)
            Check("devices:drop-mid-copy", Not ok8 AndAlso t8.Broke IsNot Nothing AndAlso t8.Broke.Kind = DeviceFailureKind.Dropped AndAlso
                  t8.Unfinished.Contains("big.bin") AndAlso t8.Unfinished.Contains("sub") AndAlso
                  Not File.Exists(Path.Combine(dropped, "big.bin")) AndAlso
                  Not Directory.EnumerateFiles(dropped, "*" & DeviceTransfer.PartSuffix, SearchOption.AllDirectories).Any() AndAlso
                  File.Exists(Path.Combine(remote, "big.bin")) AndAlso
                  CommanderWindow.DeviceSummary(t8, CancellationToken.None, "en").Contains("big.bin"),
                  CommanderWindow.DeviceSummary(t8, CancellationToken.None, "en"))
            DeviceSessions.Drop("r-open")

            ' F7 and F8 below the top only.
            DeviceTransfer.MakeFolder("r-open", "made", CancellationToken.None)
            Dim twice As DeviceFailure = Nothing
            Try
                DeviceTransfer.MakeFolder("r-open", "made", CancellationToken.None)
            Catch ex As DeviceFailure
                twice = ex
            End Try
            DeviceTransfer.DeleteTree("r-open", "sub", True, CancellationToken.None)
            Dim top As DeviceFailure = Nothing
            Try
                DeviceTransfer.DeleteTree("r-open", "", True, CancellationToken.None)
            Catch ex As DeviceFailure
                top = ex
            End Try
            Check("devices:mkdir-delete", Directory.Exists(Path.Combine(remote, "made")) AndAlso twice IsNot Nothing AndAlso twice.Kind = DeviceFailureKind.Exists AndAlso
                  Not Directory.Exists(Path.Combine(remote, "sub")) AndAlso top IsNot Nothing AndAlso top.Kind = DeviceFailureKind.Denied AndAlso Directory.Exists(remote))

            ' Shift+F6 / F2 in-place rename on remote device folder (file, folder, guards, read-only).
            DeviceTransfer.Rename("r-open", "a.txt", "a-renamed.txt", CancellationToken.None)
            Dim fileRenamed = File.Exists(Path.Combine(remote, "a-renamed.txt")) AndAlso
                              File.ReadAllText(Path.Combine(remote, "a-renamed.txt")) = "alpha" AndAlso
                              Not File.Exists(Path.Combine(remote, "a.txt"))
            DeviceTransfer.Rename("r-open", "made", "made-renamed", CancellationToken.None)
            Dim dirRenamed = Directory.Exists(Path.Combine(remote, "made-renamed")) AndAlso
                             Not Directory.Exists(Path.Combine(remote, "made"))
            Dim collisionKind As DeviceFailureKind? = Nothing
            Try
                DeviceTransfer.Rename("r-open", "a-renamed.txt", "big.bin", CancellationToken.None)
            Catch ex As DeviceFailure
                collisionKind = ex.Kind
            End Try
            Dim rootRenKind As DeviceFailureKind? = Nothing
            Try
                DeviceTransfer.Rename("r-open", "", "x", CancellationToken.None)
            Catch ex As DeviceFailure
                rootRenKind = ex.Kind
            End Try
            Dim crossFolderKind As DeviceFailureKind? = Nothing
            Try
                DeviceTransfer.Rename("r-open", "a-renamed.txt", "made-renamed/a.txt", CancellationToken.None)
            Catch ex As DeviceFailure
                crossFolderKind = ex.Kind
            End Try
            DeviceSessions.Drop("r-open")
            readOnlyNext = True
            Dim roRenKind As DeviceFailureKind? = Nothing
            Try
                DeviceTransfer.Rename("r-open", "a-renamed.txt", "ro.txt", CancellationToken.None)
            Catch ex As DeviceFailure
                roRenKind = ex.Kind
            End Try
            DeviceSessions.Drop("r-open")
            readOnlyNext = False
            DeviceTransfer.Rename("r-open", "a-renamed.txt", "a.txt", CancellationToken.None)
            Check("devices:rename", fileRenamed AndAlso dirRenamed AndAlso
                  collisionKind.HasValue AndAlso collisionKind.Value = DeviceFailureKind.Exists AndAlso
                  rootRenKind.HasValue AndAlso rootRenKind.Value = DeviceFailureKind.Denied AndAlso
                  crossFolderKind.HasValue AndAlso crossFolderKind.Value = DeviceFailureKind.Denied AndAlso
                  roRenKind.HasValue AndAlso roRenKind.Value = DeviceFailureKind.Denied AndAlso
                  File.Exists(Path.Combine(remote, "a.txt")),
                  $"file={fileRenamed} dir={dirRenamed} coll={collisionKind} root={rootRenKind} cross={crossFolderKind} ro={roRenKind}")

            Dim renResId As String = Nothing, renFrom As String = "", renTo As String = "", renErr As String = ""
            Dim validOk = CommanderWindow.ValidateDeviceRename(DevicePlace.PathOf("r-open", "sub"), "a.txt", "b.txt", renResId, renFrom, renTo, renErr)
            Dim validFrom = renFrom, validTo = renTo
            Dim badOk = CommanderWindow.ValidateDeviceRename(DevicePlace.PathOf("r-open", "sub"), "a.txt", "bad:name", renResId, renFrom, renTo, renErr)
            Dim badErr = renErr
            Dim sameOk = CommanderWindow.ValidateDeviceRename(DevicePlace.PathOf("r-open", "sub"), "a.txt", "a.txt", renResId, renFrom, renTo, renErr)
            Check("devices:rename-dispatch",
                  CommanderWindow.IsAllowedOnDevice("file.rename") AndAlso CommanderWindow.IsAllowedOnDevice("folder.new") AndAlso
                  CommanderWindow.IsAllowedOnDevice("files.delete") AndAlso Not CommanderWindow.IsAllowedOnDevice("files.attributes") AndAlso
                  Not CommanderWindow.IsAllowedOnDevice("files.copyHere") AndAlso
                  validOk AndAlso validFrom = "sub/a.txt" AndAlso validTo = "sub/b.txt" AndAlso
                  Not badOk AndAlso badErr = "run.badName" AndAlso Not sameOk AndAlso renErr = "",
                  $"valid={validOk} from={validFrom} to={validTo} bad={badOk}/{badErr} same={sameOk}/{renErr}")

            ' A protected folder: no PIN, a wrong one (forgotten), the right one kept for the session.
            Dim noPin = DevicePlace.Read(DevicePlace.PathOf("r-pin"), CancellationToken.None)
            DevicePins.Put("entry-test", "r-pin", "000000")
            Dim wrong = DevicePlace.Read(DevicePlace.PathOf("r-pin"), CancellationToken.None)
            Dim forgotten = DevicePins.Get("entry-test", "r-pin") Is Nothing
            DevicePins.Put("entry-test", "r-pin", Pin)
            Dim before = made
            Dim right = DevicePlace.Read(DevicePlace.PathOf("r-pin"), CancellationToken.None)
            Dim again = DevicePlace.Read(DevicePlace.PathOf("r-pin"), CancellationToken.None)
            Check("devices:pin-once", noPin.NeedsPin AndAlso wrong.NeedsPin AndAlso noPin.Problem = ExchangeTexts.T("exch.folder.fail.pinNeeded") AndAlso
                  wrong.Problem = ExchangeTexts.T("exch.folder.fail.wrongPin") AndAlso forgotten AndAlso right.ErrorCode = 0 AndAlso
                  right.Items.Any(Function(i) i.Name = "g.txt") AndAlso again.ErrorCode = 0 AndAlso made = before + 1 AndAlso
                  DevicePins.Get("entry-test", "r-pin") = Pin, $"made {made - before}")

            Dim savedTemp = CommanderTemp.RootOverride
            Try
                CommanderTemp.RootOverride = Path.Combine(base, "bridge")
                File.WriteAllText(Path.Combine(remote, "bridge.txt"), "across")
                Dim bridge As New DeviceTransfer()
                Dim okBridge = DeviceBridge.Copy(DevicePlace.PathOf("r-open"), DevicePlace.PathOf("r-pin"), {"bridge.txt"}, True, Nothing, bridge, CancellationToken.None)
                Check("devices:bridge-move", okBridge AndAlso bridge.Done = 1 AndAlso bridge.BytesDone > 0 AndAlso
                      Not File.Exists(Path.Combine(remote, "bridge.txt")) AndAlso File.ReadAllText(Path.Combine(guarded, "bridge.txt")) = "across" AndAlso
                      Not Directory.EnumerateFileSystemEntries(CommanderTemp.Root).Any())
                Dim self As New DeviceTransfer()
                Check("devices:bridge-same-folder-refused", Not DeviceBridge.Copy(DevicePlace.PathOf("r-pin"), DevicePlace.PathOf("r-pin"), {"bridge.txt"}, True, Nothing, self, CancellationToken.None) AndAlso
                      File.ReadAllText(Path.Combine(guarded, "bridge.txt")) = "across")
                DeviceSessions.Drop("r-pin")
                readOnlyNext = True
                File.WriteAllText(Path.Combine(remote, "preserve.txt"), "source")
                Dim badBridge As New DeviceTransfer()
                Check("devices:bridge-keeps-source", Not DeviceBridge.Copy(DevicePlace.PathOf("r-open"), DevicePlace.PathOf("r-pin"), {"preserve.txt"}, True, Nothing, badBridge, CancellationToken.None) AndAlso
                      File.ReadAllText(Path.Combine(remote, "preserve.txt")) = "source" AndAlso Not File.Exists(Path.Combine(guarded, "preserve.txt")))
                readOnlyNext = False
                DeviceSessions.Drop("r-pin")
            Finally
                CommanderTemp.RootOverride = savedTemp
            End Try

            Dim locked = DevicePlace.Read(DevicePlace.PathOf("r-new"), CancellationToken.None)
            Check("devices:unsupported-listed-not-opened", locked.ErrorCode <> 0 AndAlso
                  locked.Problem = ExchangeTexts.T("exch.folder.fail.unsupported") AndAlso DeviceSessions.FolderOf("r-new") IsNot Nothing)

            Dim panel As New PanelView(Function(r) Brushes.Transparent, "en")
            Dim pinPath = DevicePlace.PathOf("r-pin")
            panel.Apply(New TimedReadResult(ReadOutcome.Unreadable, pinPath, noPin), Nothing)
            Dim askShown = panel.MessageState = "pin" AndAlso panel.PinRow.Visibility = Visibility.Visible AndAlso
                           panel.RetryButton.Visibility = Visibility.Collapsed AndAlso Not panel.PinOpenButton.IsEnabled
            panel.PinBox.Password = Pin
            Dim enabledOnType = panel.PinOpenButton.IsEnabled
            DevicePins.Forget("entry-test", "r-pin")
            Dim submitTarget = panel.StoreTypedPin()
            Dim storedAndCleared = submitTarget = pinPath AndAlso panel.PinBox.Password = "" AndAlso DevicePins.Get("entry-test", "r-pin") = Pin
            panel.Apply(New TimedReadResult(ReadOutcome.Unreadable, pinPath, wrong), Nothing)
            Dim wrongKeepsPrompt = panel.MessageState = "pin" AndAlso panel.PinRow.Visibility = Visibility.Visible AndAlso panel.PinBox.Password = ""
            panel.Apply(New TimedReadResult(ReadOutcome.Unreadable, DevicePlace.PathOf("r-new"), locked), Nothing)
            Dim otherHidesPrompt = panel.MessageState = "unreadable" AndAlso panel.PinRow.Visibility = Visibility.Collapsed AndAlso
                                   panel.RetryButton.Visibility = Visibility.Visible
            panel.Apply(New TimedReadResult(ReadOutcome.Shown, pinPath, right), Nothing)
            Dim shownHidesPrompt = panel.MessageState Is Nothing AndAlso panel.PinRow.Visibility = Visibility.Collapsed
            Check("devices:pin-inline-panel", askShown AndAlso enabledOnType AndAlso storedAndCleared AndAlso
                  wrongKeepsPrompt AndAlso otherHidesPrompt AndAlso shownHidesPrompt,
                  $"ask={askShown} en={enabledOnType} stored={storedAndCleared} wrong={wrongKeepsPrompt} other={otherHidesPrompt} shown={shownHidesPrompt}")

            ' F3 / outside programs: a temporary copy in its own session, gone with it.
            Dim views As New ArchiveViews() With {.Root = Path.Combine(base, "views"), .Source = DevicePlace.Current}
            Dim session As String = Nothing, problem As String = Nothing
            Dim copies = views.CopyOut(DevicePlace.PathOf("r-open"), {"a.txt"}, session, problem)
            Dim shown = copies IsNot Nothing AndAlso copies.Count = 1 AndAlso File.ReadAllText(copies(0)) = "alpha"
            views.Remove(session)
            Check("devices:temp-copy-goes", shown AndAlso Not Directory.Exists(session), problem)

            ' Nothing secret reaches a file: no PIN and no access secret anywhere under the self-test's folders.
            Dim leaks = Directory.EnumerateFiles(root, "*", SearchOption.AllDirectories).
                Where(Function(f) Not f.StartsWith(base, StringComparison.OrdinalIgnoreCase)).
                Where(Function(f)
                          Try
                              Dim text = File.ReadAllText(f)
                              Return text.Contains(Pin) OrElse text.Contains(Secret)
                          Catch
                              Return False
                          End Try
                      End Function).ToList()
            Check("devices:no-secret-in-files", leaks.Count = 0, String.Join(", ", leaks.Take(3)))

            DeviceSessions.CloseAll()
            Check("devices:sign-out-forgets", DevicePins.Count = 0 AndAlso DevicePins.Get("entry-test", "r-pin") Is Nothing)
        Finally
            DeviceTransfer.RetryDelay = savedRetryDelay
            DeviceSessions.ResetForTest()
        End Try

        ' Headless remote exchange probe in deterministic fake-root mode (FILEDO-1624).
        Dim probeDir = Path.Combine(base, "probe-fake-root")
        Dim probeReport = Path.Combine(base, "probe-fake-report.json")
        Directory.CreateDirectory(probeDir)
        File.WriteAllText(Path.Combine(probeDir, "existing.txt"), "ok")
        Dim probeExit = ExchangeRemoteProbe.Run({ExchangeRemoteProbe.ProbeSwitch, "--fake-root", probeDir, "--out", probeReport})
        Dim probeOk = False
        Dim probeDetail = "exit=" & probeExit
        If probeExit = 0 AndAlso File.Exists(probeReport) Then
            Dim node = System.Text.Json.Nodes.JsonNode.Parse(File.ReadAllText(probeReport))
            Dim verdict = CStr(node("verdict"))
            Dim stepMap = New Dictionary(Of String, String)(StringComparer.Ordinal)
            For Each st In node("steps").AsArray()
                stepMap(CStr(st("id"))) = CStr(st("status"))
            Next
            Dim required = {"browse", "mkdir", "copy-in", "rename", "copy-out", "error-handling", "delete-cleanup", "no-secret-leak"}
            Dim allPass = required.All(Function(k) stepMap.ContainsKey(k) AndAlso stepMap(k) = "PASS")
            Dim cleanDir = Directory.GetDirectories(probeDir).Length = 0
            probeOk = (verdict = "PASS") AndAlso allPass AndAlso cleanDir
            probeDetail = $"verdict={verdict} allPass={allPass} cleanDir={cleanDir}"
        End If
        Check("devices:remote-probe-fake", probeOk, probeDetail)
    End Sub

    ' FILEDO-1652: a linked device's root list, the way back, the refusals and what the drive bar holds, with a
    ' stand-in account list and folder client.
    Private Sub CheckLinked()
        DeviceSessions.ResetForTest()
        LinkedDevices.ResetForTest()
        LinkedDevices.LocalMachineNameForTest = "SELFTEST-PC"
        DeviceSessions.EntryIdForTest = "entry-test"
        DeviceSessions.ClientForTest = Function(f, givenPin) Nothing
        DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {
            New DeviceFolder With {.ResourceId = "r-c", .DeviceId = "d-pc", .DeviceName = "Desk", .Name = "C:"},
            New DeviceFolder With {.ResourceId = "r-d", .DeviceId = "d-pc", .DeviceName = "Desk", .Name = "D:"},
            New DeviceFolder With {.ResourceId = "r-one", .DeviceId = "d-phone", .DeviceName = "Phone", .Name = "Storage"}})
        Try
            Check("linked:unlinked-bar-empty", LinkedDevices.Current().Count = 0)
            LinkedDevices.Take("entry-test", {
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-tab", .Name = "Atab", .Presence = "offline"},
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-phone", .Name = "Phone", .Presence = "online"},
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-me", .Name = "Me", .IsThisDevice = True},
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-pc", .Name = "Desk", .Presence = "online"}})
            Dim bar = String.Join(",", LinkedDevices.Current().Select(Function(d) d.Name))
            Check("linked:bar-online-first", bar = "Desk,Phone,Atab", bar)

            Dim list = DevicePlace.ListPath("d-pc")
            Dim read = FolderReader.Read(list, CancellationToken.None)
            Dim names = String.Join(",", read.Items.Select(Function(i) i.Name))
            Check("linked:root-lists-offered", read.ErrorCode = 0 AndAlso names = "C,D" AndAlso read.Items.All(Function(i) i.IsFolder AndAlso Not i.IsParent), names)
            Check("linked:row-opens-folder", DevicePlace.Resolve(Path.Combine(list, "D")) = DevicePlace.PathOf("r-d") AndAlso DevicePlace.Resolve(list) = list)
            Check("linked:one-storage-at-once", LinkedDevices.TargetOf("d-phone") = DevicePlace.PathOf("r-one") AndAlso LinkedDevices.TargetOf("d-pc") = list)

            Dim cursor As String = Nothing
            Check("linked:way-back", DevicePlace.ListAbove(DevicePlace.PathOf("r-d"), cursor) = list AndAlso cursor = "D" AndAlso
                  DevicePlace.ListAbove(DevicePlace.PathOf("r-d", "sub"), cursor) Is Nothing)

            Dim local = "C:\pc"
            Check("linked:refusals", {"folder.new", "file.rename", "files.delete", "files.copy"}.All(Function(a) CommanderWindow.LinkedListRefuses(a, list, local)) AndAlso
                  CommanderWindow.LinkedListRefuses("files.copy", local, list) AndAlso Not CommanderWindow.LinkedListRefuses("files.copy", local, local) AndAlso
                  DeviceBridge.Refusal(DevicePlace.PathOf("r-one"), list, False) = "exch.folder.copyFirst" AndAlso
                  DeviceBridge.Refusal(DevicePlace.PathOf("r-one"), DevicePlace.PathOf("r-c"), False) = "")

            ' FILEDO-1863: a device without files takes no place, two of one name are told apart, no id is shown.
            Dim twins As ExchangeCircleDeviceInfo() = {
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-pc", .Name = "MARK", .Product = "fms-windows", .Presence = "online"},
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-phone", .Name = "MARK", .Product = "cyrflip-windows", .Presence = "online"},
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-tab", .Name = "Atab", .Presence = "online"}}
            LinkedDevices.Take("entry-test", twins, {"d-pc", "d-phone"})
            Dim captions = LinkedDevices.Captions(LinkedDevices.Places())
            Dim placed = String.Join(",", LinkedDevices.Places().Select(Function(d) captions(d.DeviceId)).OrderBy(Function(x) x, StringComparer.Ordinal))
            Check("linked:only-offering-devices-named-apart", placed = "MARK (CyrFlip),MARK (FMS Share)" AndAlso LinkedDevices.Current().Count = 3, placed)
            Dim shown = DevicePlace.Caption(DevicePlace.PathOf("r-d", "mp3"))
            Check("linked:path-shows-names", shown = "MARK (FMS Share) \ D: \ mp3" AndAlso PanelTab.FolderName(DevicePlace.PathOf("r-d")) = "MARK (FMS Share) \ D:" AndAlso
                  DevicePlace.DeviceIdOf(DevicePlace.PathOf("r-d", "mp3")) = "d-pc", shown)

            ' FILEDO-2059: one place of a computer is called by the computer alone.
            LinkedDevices.Take("entry-test", {
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-w25", .Name = "W25 (FMS Share)", .Product = "fms-windows", .Presence = "online"},
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-tab", .Name = "Galaxy Tab (FMS)", .Product = "fms-android", .Presence = "online"}},
                {"d-w25", "d-tab"})
            Dim computers = String.Join(",", LinkedDevices.Places().Select(Function(d) LinkedDevices.CaptionOf(d.DeviceId)).OrderBy(Function(x) x, StringComparer.Ordinal))
            Check("linked:one-program-shows-computer", computers = "Galaxy Tab,W25", computers)

            ' Own computer filtering: excludes sibling Windows programs on the local machine name, keeps mobile and other PCs.
            LinkedDevices.LocalMachineNameForTest = "HW11"
            LinkedDevices.Take("entry-test", {
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-self", .Name = "HW11 (FileDO)", .Product = "filedo-windows", .Presence = "online", .IsThisDevice = True},
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-hw-fms", .Name = "HW11 (FMS Share)", .Product = "fms-windows", .Presence = "online"},
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-hw-bare", .Name = "HW11", .Product = "fms-windows", .Presence = "online"},
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-hw-and", .Name = "HW11", .Product = "fms-android", .Presence = "online"},
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-sz", .Name = "SZAMEDIA", .Product = "fms-windows", .Presence = "online"},
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-w25", .Name = "W25 (FMS Share)", .Product = "fms-windows", .Presence = "online"}},
                {"d-self", "d-hw-fms", "d-hw-bare", "d-hw-and", "d-sz", "d-w25"})
            Dim ownFiltered = String.Join(",", LinkedDevices.Places().Select(Function(d) d.DeviceId).OrderBy(Function(x) x, StringComparer.Ordinal))
            Check("linked:excludes-own-computer", ownFiltered = "d-hw-and,d-sz,d-w25", ownFiltered)
            LinkedDevices.LocalMachineNameForTest = "SELFTEST-PC"

            DeviceSessions.EntryIdForTest = "entry-other"
            Check("linked:other-sign-in-shows-none", LinkedDevices.Current().Count = 0 AndAlso DevicePlace.ListAbove(DevicePlace.PathOf("r-d"), cursor) Is Nothing)
        Finally
            LinkedDevices.ResetForTest()
            DeviceSessions.ResetForTest()
        End Try
    End Sub

    ' FILEDO-1901 / DEVICE-EXCHANGE 1.55 section 78 item JV: remote drives sorted first by letter with drive icon,
    ' localized free/total space, shared folders below, older-peer fallback, duplicate labels, and title/drive-bar parity.
    Friend Sub CheckRemoteDrives()
        Const GiB As Long = 1024L * 1024L * 1024L
        DeviceSessions.ResetForTest()
        LinkedDevices.ResetForTest()
        LinkedDevices.LocalMachineNameForTest = "SELFTEST-PC"
        DeviceSessions.EntryIdForTest = "entry-remote-drives"
        DeviceSessions.ClientForTest = Function(f, pin) Nothing
        Dim folders As New List(Of DeviceFolder) From {
            New DeviceFolder With {.ResourceId = "r-photo", .DeviceId = "d-sz", .DeviceName = "SZAMEDIA", .Name = "PHOTO"},
            New DeviceFolder With {.ResourceId = "r-sza4", .DeviceId = "d-sz", .DeviceName = "SZAMEDIA", .Name = "sza4ext",
                                   .Drive = New ExchangeKitResourceDrive("E", "sza4ext", ExchangeKitResourceDrive.DriveTypeRemovable, 10L * GiB, 32L * GiB)},
            New DeviceFolder With {.ResourceId = "r-mp3", .DeviceId = "d-sz", .DeviceName = "SZAMEDIA", .Name = "mp3"},
            New DeviceFolder With {.ResourceId = "r-pool", .DeviceId = "d-sz", .DeviceName = "SZAMEDIA", .Name = "PoolVol",
                                   .Drive = New ExchangeKitResourceDrive("", "PoolVol", ExchangeKitResourceDrive.DriveTypeOther, 5L * GiB, 50L * GiB)},
            New DeviceFolder With {.ResourceId = "r-ape", .DeviceId = "d-sz", .DeviceName = "SZAMEDIA", .Name = "apeflac"},
            New DeviceFolder With {.ResourceId = "r-d", .DeviceId = "d-sz", .DeviceName = "SZAMEDIA", .Name = "sz840gb",
                                   .Drive = New ExchangeKitResourceDrive("D", "sz840gb", ExchangeKitResourceDrive.DriveTypeFixed, 212L * GiB, 840L * GiB)},
            New DeviceFolder With {.ResourceId = "r-c", .DeviceId = "d-sz", .DeviceName = "SZAMEDIA", .Name = "SYS250",
                                   .Drive = New ExchangeKitResourceDrive("C", "SYS250", ExchangeKitResourceDrive.DriveTypeFixed, 50L * GiB, 250L * GiB)},
            New DeviceFolder With {.ResourceId = "r-dup-e", .DeviceId = "d-dup", .DeviceName = "NAS", .Name = "Backup",
                                   .Drive = New ExchangeKitResourceDrive("E", "Backup", ExchangeKitResourceDrive.DriveTypeFixed, 100L * GiB, 500L * GiB)},
            New DeviceFolder With {.ResourceId = "r-dup-d", .DeviceId = "d-dup", .DeviceName = "NAS", .Name = "Backup",
                                   .Drive = New ExchangeKitResourceDrive("D", "Backup", ExchangeKitResourceDrive.DriveTypeFixed, 200L * GiB, 500L * GiB)},
            New DeviceFolder With {.ResourceId = "r-ren", .DeviceId = "d-edge", .DeviceName = "Edge", .Name = "Films",
                                   .Drive = New ExchangeKitResourceDrive("D", "sz840gb", ExchangeKitResourceDrive.DriveTypeFixed, 212L * GiB, 840L * GiB)},
            New DeviceFolder With {.ResourceId = "r-unlbl", .DeviceId = "d-edge", .DeviceName = "Edge", .Name = "E:",
                                   .Drive = New ExchangeKitResourceDrive("E", "", ExchangeKitResourceDrive.DriveTypeFixed)},
            New DeviceFolder With {.ResourceId = "r-pref", .DeviceId = "d-edge", .DeviceName = "Edge", .Name = "F: Media",
                                   .Drive = New ExchangeKitResourceDrive("F", "Media", ExchangeKitResourceDrive.DriveTypeFixed, 12L * GiB, 100L * GiB)},
            New DeviceFolder With {.ResourceId = "r-suf", .DeviceId = "d-edge", .DeviceName = "Edge", .Name = "Data (G:)",
                                   .Drive = New ExchangeKitResourceDrive("G", "Data", ExchangeKitResourceDrive.DriveTypeFixed, 20L * GiB, 100L * GiB)},
            New DeviceFolder With {.ResourceId = "r-off", .DeviceId = "d-edge", .DeviceName = "Edge", .Name = "Archive", .IsOnline = False,
                                   .Drive = New ExchangeKitResourceDrive("H", "Archive", ExchangeKitResourceDrive.DriveTypeRemovable, 4L * GiB, 16L * GiB)}
        }
        DeviceSessions.SetFoldersForTest(folders)
        LinkedDevices.Take("entry-remote-drives", {
            New ExchangeCircleDeviceInfo With {.DeviceId = "d-sz", .Name = "SZAMEDIA", .Product = "fms-windows", .Presence = "online"},
            New ExchangeCircleDeviceInfo With {.DeviceId = "d-dup", .Name = "NAS", .Product = "fms-windows", .Presence = "online"},
            New ExchangeCircleDeviceInfo With {.DeviceId = "d-edge", .Name = "Edge", .Product = "fms-windows", .Presence = "online"}},
            {"d-sz", "d-dup", "d-edge"})
        Try
            ' 1. Mixed drives and shared folders: drives first by letter, unlettered drive next, shared folders below.
            Dim listPath = DevicePlace.ListPath("d-sz")
            Dim read = DevicePlace.Read(listPath, CancellationToken.None)
            Dim list As New PanelList(Function(r) Brushes.Transparent, "en")
            list.SetItems(read.Items)
            Dim orderedIds = String.Join(",", list.Items.Select(Function(i) i.RemoteResourceId))
            Dim expectedIds = "r-c,r-d,r-sza4,r-pool,r-ape,r-mp3,r-photo"
            Dim dItem = list.Items.FirstOrDefault(Function(i) i.RemoteResourceId = "r-d")
            Dim eItem = list.Items.FirstOrDefault(Function(i) i.RemoteResourceId = "r-sza4")
            Dim poolItem = list.Items.FirstOrDefault(Function(i) i.RemoteResourceId = "r-pool")
            Dim folderItem = list.Items.FirstOrDefault(Function(i) i.RemoteResourceId = "r-mp3")
            Dim dExpected = "D: sz840gb, 212 GB free of 840 GB"
            Dim dOk = dItem IsNot Nothing AndAlso dItem.DisplayLabel = dExpected AndAlso
                      dItem.IsRemoteDrive AndAlso dItem.RemoteDriveType.Value = DriveType.Fixed
            Dim eOk = eItem IsNot Nothing AndAlso eItem.IsRemoteDrive AndAlso eItem.RemoteDriveType.Value = DriveType.Removable
            Dim poolOk = poolItem IsNot Nothing AndAlso poolItem.IsRemoteDrive AndAlso poolItem.RemoteDriveType.Value = DriveType.Unknown AndAlso
                         poolItem.SortGroup = 1
            Dim fOk = folderItem IsNot Nothing AndAlso Not folderItem.IsRemoteDrive AndAlso folderItem.DisplayLabel = "mp3" AndAlso
                      folderItem.SortGroup = 2

            ' Localized drive.space wording.
            Dim ruText = DevicePlace.DriveRowText(DeviceSessions.FolderOf("r-d"), "ru")
            Dim ukText = DevicePlace.DriveRowText(DeviceSessions.FolderOf("r-d"), "uk")
            Dim locOk = ruText.StartsWith("D: sz840gb, ", StringComparison.Ordinal) AndAlso ruText.Contains("свободно", StringComparison.Ordinal) AndAlso
                        ukText.StartsWith("D: sz840gb, ", StringComparison.Ordinal) AndAlso ukText.Contains("вільно", StringComparison.Ordinal)

            ' Icons: drive row gets a non-null stock drive icon distinct from the generic folder icon.
            Dim icons As New ShellIcons() With {.Mode = IconMode.Standard}
            Dim driveImg = icons.IconFor(listPath, dItem)
            Dim folderImg = icons.IconFor(listPath, folderItem)
            Dim plainFolderImg = icons.KindIcon("", True)
            Dim iconsOk = driveImg IsNot Nothing AndAlso folderImg IsNot Nothing AndAlso
                          ReferenceEquals(folderImg, plainFolderImg) AndAlso Not ReferenceEquals(driveImg, plainFolderImg)

            Check("devices:remote-drives-mixed-order-and-icons",
                  read.ErrorCode = 0 AndAlso orderedIds = expectedIds AndAlso dOk AndAlso eOk AndAlso poolOk AndAlso fOk AndAlso locOk AndAlso iconsOk,
                  $"ids={orderedIds} d='{dItem?.DisplayLabel}' ru='{ruText}' uk='{ukText}' icons={iconsOk}")

            ' 2. Edge cases: user-renamed, missing space, no double-prefix, suffix strip, offline drive retains metadata.
            Dim renText = DevicePlace.DriveRowText(DeviceSessions.FolderOf("r-ren"), "en")
            Dim unlblText = DevicePlace.DriveRowText(DeviceSessions.FolderOf("r-unlbl"), "en")
            Dim prefText = DevicePlace.DriveRowText(DeviceSessions.FolderOf("r-pref"), "en")
            Dim sufText = DevicePlace.DriveRowText(DeviceSessions.FolderOf("r-suf"), "en")
            Dim offRead = DevicePlace.Read(DevicePlace.ListPath("d-edge"), CancellationToken.None)
            Dim offItem = offRead.Items.FirstOrDefault(Function(i) i.RemoteResourceId = "r-off")
            Dim edgeOk = renText = "D: Films, 212 GB free of 840 GB" AndAlso
                         unlblText.StartsWith("E: ", StringComparison.Ordinal) AndAlso Not unlblText.Contains("E: E", StringComparison.Ordinal) AndAlso
                         Not unlblText.Contains("0 B", StringComparison.Ordinal) AndAlso Not unlblText.Contains("free of", StringComparison.OrdinalIgnoreCase) AndAlso
                         prefText.StartsWith("F: Media, ", StringComparison.Ordinal) AndAlso Not prefText.Contains("F: F:", StringComparison.Ordinal) AndAlso
                         sufText.StartsWith("G: Data, ", StringComparison.Ordinal) AndAlso Not sufText.Contains("(G:)", StringComparison.Ordinal) AndAlso
                         offItem IsNot Nothing AndAlso offItem.IsRemoteDrive AndAlso offItem.RemoteDriveType.Value = DriveType.Removable
            Check("devices:remote-drives-missing-letter-and-labels", edgeOk,
                  $"ren='{renText}' unlbl='{unlblText}' pref='{prefText}' suf='{sufText}' off={offItem?.IsRemoteDrive}")

            ' 3. Equal volume labels distinguished by drive letter with unique row tokens and round-trip resolve/parse.
            Dim dupList = DevicePlace.ListPath("d-dup")
            Dim dupRead = DevicePlace.Read(dupList, CancellationToken.None)
            Dim dupD = dupRead.Items.FirstOrDefault(Function(i) i.RemoteResourceId = "r-dup-d")
            Dim dupE = dupRead.Items.FirstOrDefault(Function(i) i.RemoteResourceId = "r-dup-e")
            Dim curD As String = Nothing, curE As String = Nothing
            Dim aboveD = DevicePlace.ListAbove(DevicePlace.PathOf("r-dup-d"), curD)
            Dim aboveE = DevicePlace.ListAbove(DevicePlace.PathOf("r-dup-e"), curE)
            Dim parsedD As String = Nothing, parsedE As String = Nothing
            Dim pDOk = DevicePlace.TryParseDisplay("NAS > D: Backup > sub", parsedD, "en")
            Dim pEOk = DevicePlace.TryParseDisplay("NAS > E: Backup > sub", parsedE, "en")
            Dim dupOk = dupRead.Items.Count = 2 AndAlso dupD IsNot Nothing AndAlso dupE IsNot Nothing AndAlso
                        dupRead.Items(0).RemoteResourceId = "r-dup-d" AndAlso dupRead.Items(1).RemoteResourceId = "r-dup-e" AndAlso
                        dupD.DisplayLabel.StartsWith("D: Backup, ", StringComparison.Ordinal) AndAlso
                        dupE.DisplayLabel.StartsWith("E: Backup, ", StringComparison.Ordinal) AndAlso
                        Not String.Equals(dupD.Name, dupE.Name, StringComparison.OrdinalIgnoreCase) AndAlso
                        DevicePlace.Resolve(Path.Combine(dupList, dupD.Name)) = DevicePlace.PathOf("r-dup-d") AndAlso
                        DevicePlace.Resolve(Path.Combine(dupList, dupE.Name)) = DevicePlace.PathOf("r-dup-e") AndAlso
                        aboveD = dupList AndAlso curD = dupD.Name AndAlso aboveE = dupList AndAlso curE = dupE.Name AndAlso
                        pDOk AndAlso parsedD = DevicePlace.PathOf("r-dup-d", "sub") AndAlso
                        pEOk AndAlso parsedE = DevicePlace.PathOf("r-dup-e", "sub")
            Check("devices:remote-drives-duplicate-labels", dupOk,
                  $"d='{dupD?.Name}/{dupD?.DisplayLabel}' e='{dupE?.Name}/{dupE?.DisplayLabel}' pD='{parsedD}' pE='{parsedE}'")

            ' 4. Panel title, path crumbs, tab caption, and drive-bar parity.
            Dim dRoot = DevicePlace.PathOf("r-d")
            Dim dSub = DevicePlace.PathOf("r-d", "Films")
            Dim expectedPathRoot = "SZAMEDIA \ D: sz840gb"
            Dim expectedPathSub = "SZAMEDIA \ D: sz840gb \ Films"
            Dim expectedBarRoot = "SZAMEDIA \ " & dExpected
            Dim capRoot = DevicePlace.Caption(dRoot, "en")
            Dim capSub = DevicePlace.Caption(dSub, "en")
            Dim tabRoot = PanelTab.FolderName(dRoot)
            Dim barSub = DevicePlace.DriveBarText(dSub, "en")
            Dim crumbs = PanelHost.PathParts(dSub, "en")
            Dim dispSub = DevicePlace.DisplayPath(dSub, "en")
            Dim parityOk = capRoot = expectedPathRoot AndAlso capSub = expectedPathSub AndAlso
                           tabRoot = DevicePlace.Caption(dRoot) AndAlso barSub = expectedBarRoot AndAlso
                           crumbs.Count = 3 AndAlso crumbs(1).Item1 = "D: sz840gb" AndAlso
                           Not capSub.Contains("free of", StringComparison.OrdinalIgnoreCase) AndAlso
                           dispSub = "SZAMEDIA > D: sz840gb > Films"
            Check("devices:remote-drives-title-and-bar-parity", parityOk,
                  $"capRoot='{capRoot}' capSub='{capSub}' tab='{tabRoot}' bar='{barSub}' crumb1='{If(crumbs.Count > 1, crumbs(1).Item1, "")}' disp='{dispSub}'")
        Finally
            LinkedDevices.ResetForTest()
            DeviceSessions.ResetForTest()
        End Try
    End Sub

    ' Proves FILEDO-1658: bin vs permanent delete questions naming the device, whole-folder delete, fallback, and file-by-file delete.
    Private Sub CheckRecycleDelete(root As String)
        Dim binFolder As New DeviceFolder With {.ResourceId = "r-bin", .DeviceId = "d-bin", .DeviceName = "Desk", .Name = "C:", .RecycleBin = True}
        Dim permFolder As New DeviceFolder With {.ResourceId = "r-perm", .DeviceId = "d-perm", .DeviceName = "Phone", .Name = "Storage", .RecycleBin = False}

        Dim binMsg As String = "", binYes As String = ""
        CommanderWindow.DeviceDeleteQuestion(binFolder, "notes.txt", "en", binMsg, binYes)
        Check("devices:delete-question-bin",
              binMsg.Contains("Recycle Bin", StringComparison.Ordinal) AndAlso binMsg.Contains("Desk", StringComparison.Ordinal) AndAlso
              binMsg.Contains("notes.txt", StringComparison.Ordinal) AndAlso binYes = CommanderText.T("ask.deleteFolder.yes", "en"),
              binMsg & " | " & binYes)

        Dim permMsg As String = "", permYes As String = ""
        CommanderWindow.DeviceDeleteQuestion(permFolder, "notes.txt", "en", permMsg, permYes)
        Check("devices:delete-question-permanent",
              permMsg.Contains("cannot be undone", StringComparison.Ordinal) AndAlso permMsg.Contains("notes.txt", StringComparison.Ordinal) AndAlso
              permYes = CommanderText.T("fkey.f8", "en"),
              permMsg & " | " & permYes)

        Dim base = Path.Combine(root, "devices-recycle")
        Dim wholeRoot = Path.Combine(base, "whole")
        Dim fallbackRoot = Path.Combine(base, "fallback")
        Dim permRoot = Path.Combine(base, "perm")
        For Each d In {wholeRoot, fallbackRoot, permRoot}
            Directory.CreateDirectory(Path.Combine(d, "sub"))
            File.WriteAllText(Path.Combine(d, "sub", "one.txt"), "1")
        Next

        Dim wholeClient As New FolderDeviceClient(wholeRoot) With {.DeletesFolderWhole = True}
        Dim fallbackClient As New FolderDeviceClient(fallbackRoot) With {.DeletesFolderWhole = False}
        Dim permClient As New FolderDeviceClient(permRoot) With {.DeletesFolderWhole = False}
        Dim fbFolder As New DeviceFolder With {.ResourceId = "r-fb", .DeviceId = "d-fb", .DeviceName = "Desk", .Name = "D:", .RecycleBin = True}

        DeviceSessions.ResetForTest()
        DeviceSessions.EntryIdForTest = "entry-test"
        DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {binFolder, fbFolder, permFolder})
        DeviceSessions.ClientForTest = Function(f, pin)
                                           If f.ResourceId = "r-bin" Then Return wholeClient
                                           If f.ResourceId = "r-fb" Then Return fallbackClient
                                           Return permClient
                                       End Function
        Try
            DeviceTransfer.DeleteTree("r-bin", "sub", True, CancellationToken.None)
            Check("devices:delete-folder-whole",
                  Not Directory.Exists(Path.Combine(wholeRoot, "sub")) AndAlso
                  wholeClient.DeleteCalls.SequenceEqual({"dir:sub"}),
                  String.Join(",", wholeClient.DeleteCalls))

            DeviceTransfer.DeleteTree("r-fb", "sub", True, CancellationToken.None)
            Check("devices:delete-folder-fallback",
                  Not Directory.Exists(Path.Combine(fallbackRoot, "sub")) AndAlso
                  fallbackClient.DeleteCalls.SequenceEqual({"dir:sub", "file:sub/one.txt", "dir:sub"}),
                  String.Join(",", fallbackClient.DeleteCalls))

            DeviceTransfer.DeleteTree("r-perm", "sub", True, CancellationToken.None)
            Check("devices:delete-folder-permanent-tree",
                  Not Directory.Exists(Path.Combine(permRoot, "sub")) AndAlso
                  permClient.DeleteCalls.SequenceEqual({"file:sub/one.txt", "dir:sub"}),
                  String.Join(",", permClient.DeleteCalls))
        Finally
            DeviceSessions.ResetForTest()
        End Try
    End Sub

    Private Sub CheckPure()
        Dim id As String = Nothing, inner As String = Nothing
        Dim p = DevicePlace.PathOf("res-1", "a/b")
        Check("devices:path-roundtrip", p = "\\filedo.places\exchange\res-1\a\b" AndAlso DevicePlace.Split(p, id, inner) AndAlso id = "res-1" AndAlso
              inner = "a/b" AndAlso Not DevicePlace.IsDevicePath("C:\x") AndAlso Not DevicePlace.IsDevicePath(AddonPlace.PathOf("phone", "x")))
        Dim leaves = False
        Try
            DevicePaths.Clean("a/../../etc")
        Catch ex As DeviceFailure
            leaves = ex.Kind = DeviceFailureKind.Denied
        End Try
        Check("devices:boundary", leaves AndAlso DevicePaths.Join("a", "b") = "a/b" AndAlso DevicePaths.Join("", "b") = "b")
        Dim rejected = 0
        For Each name In {"..", "C:\outside", "a\b", "a/b", "file:stream", "CON.txt", "name."}
            Try
                DeviceTransfer.LocalName(name)
            Catch ex As DeviceFailure When ex.Kind = DeviceFailureKind.Denied
                rejected += 1
            End Try
        Next
        Check("devices:local-name-boundary", rejected = 7 AndAlso DeviceTransfer.LocalName("photo.jpg") = "photo.jpg")

        Dim key = {CByte(0), CByte(0), CByte(0), CByte(7), CByte(115), CByte(115), CByte(104)}
        Dim print = SftpFolderClient.FingerprintOf(key)
        Check("devices:host-key-pinned", print.StartsWith("SHA256:", StringComparison.Ordinal) AndAlso Not print.EndsWith("=", StringComparison.Ordinal) AndAlso
              print.Length = 50 AndAlso SftpFolderClient.KeyMatches(print, key) AndAlso Not SftpFolderClient.KeyMatches(print, {CByte(1)}) AndAlso
              Not SftpFolderClient.KeyMatches("", key), print)

        Dim access As New DeviceFolderAccess With {.RequiresPin = True, .RootPath = "/Photos/2026", .Password = Secret}
        Dim answers = access.AnswerPinPrompts({"Resource", "Password", "PIN"}, Pin)
        Check("devices:pin-prompts", answers IsNot Nothing AndAlso answers.SequenceEqual({"Photos", Secret, Pin}) AndAlso
              access.AnswerPinPrompts({"Password", "PIN"}, Pin) Is Nothing AndAlso access.AnswerPinPrompts({"Resource", "Password", "PIN"}, "") Is Nothing AndAlso
              Not access.ToString().Contains(Secret))

        Check("devices:failure-classes",
              SftpFolderClient.Classify(New Renci.SshNet.Common.SftpPermissionDeniedException("x")).Kind = DeviceFailureKind.Denied AndAlso
              SftpFolderClient.Classify(New Renci.SshNet.Common.SftpPathNotFoundException("x")).Kind = DeviceFailureKind.NotFound AndAlso
              SftpFolderClient.Classify(New Renci.SshNet.Common.SshConnectionException("x")).Kind = DeviceFailureKind.Dropped AndAlso
              SftpFolderClient.Classify(New Renci.SshNet.Common.SshOperationTimeoutException("x")).Kind = DeviceFailureKind.TimedOut AndAlso
              DeviceSessions.AccessFailure("this kit version cannot open the resource").Kind = DeviceFailureKind.Unsupported AndAlso
              DeviceSessions.AccessFailure("no such resource").Kind = DeviceFailureKind.NotFound AndAlso
              DeviceSessions.AccessFailure("no access: Refused sealed-failed").Kind = DeviceFailureKind.NoAccess AndAlso
              DeviceSessions.AccessFailure("no access: Refused no-access").Kind = DeviceFailureKind.NoAccess AndAlso
              DeviceSessions.AccessFailure("no access: Refused e2e-missing").Kind = DeviceFailureKind.ThisPcNoKey AndAlso
              DeviceSessions.AccessFailure("no access: Refused e2e-missing-peer").Kind = DeviceFailureKind.PeerNoKey AndAlso
              DeviceSessions.AccessFailure("no access: Refused key-changed").Kind = DeviceFailureKind.ProtectionKeyChanged AndAlso
              DeviceSessions.AccessFailure("no access: Refused server-no-e2e").Kind = DeviceFailureKind.ServerNoE2e AndAlso
              DeviceSessions.AccessFailure("no access: Refused unknown-resource").Kind = DeviceFailureKind.NotFound AndAlso
              DeviceSessions.AccessFailure("no access: NotRunning ").Kind = DeviceFailureKind.NotConnected AndAlso
              DeviceSessions.AccessFailure("no resource list: NotRunning").Kind = DeviceFailureKind.NotConnected AndAlso
              DeviceSessions.AccessFailure("no access: Refused something-new").Reason = "something-new")
        Dim named As New DeviceFailure(DeviceFailureKind.NoAccess) With {.Device = "Pixel 8"}
        Check("devices:failure-names-device", named.Words("en").StartsWith("Device Pixel 8 has not", StringComparison.Ordinal) AndAlso
              New DeviceFailure(DeviceFailureKind.NoAccess).Words("en").StartsWith("Device has not", StringComparison.Ordinal))

        Dim device = DevicePlace.PathOf("res-1")
        Check("devices:other-places-routes", CommanderWindow.DeviceCopyRefusal(device, "C:\pc") = "" AndAlso
              CommanderWindow.DeviceCopyRefusal("C:\pc", device) = "" AndAlso
              CommanderWindow.DeviceCopyRefusal(device, DevicePlace.PathOf("res-2")) = "" AndAlso
              CommanderWindow.DeviceCopyRefusal(device, AddonPlace.PathOf("phone", "Pixel/DCIM")) = "" AndAlso
              DeviceBridge.Refusal(AddonPlace.PathOf("phone", "Pixel/DCIM"), device, True) = "phone.copyOnly" AndAlso
              CommanderWindow.DeviceCopyRefusal(NetworkDevices.Root & "\x", device) = "exch.folder.copyFirst" AndAlso
              CommanderWindow.SendRefusal(New ActionContext() With {.Folder = device}) <> "")
    End Sub

    Private Sub CheckTwoLegProgress(root As String)
        ' 1. Pure TransferProgressModel two-leg test with fake clock.
        Dim now = New DateTime(2026, 12, 29, 10, 0, 0, DateTimeKind.Utc)
        Dim model As New TransferProgressModel() With {.Clock = Function() now}
        Dim f1 = 200L * 1024L
        Dim f2 = 400L * 1024L
        Dim percents As New List(Of Integer)()
        model.BeginPlan(2, f1 + f2, 2)
        percents.Add(model.Percent)
        Dim startOk = model.Percent = 0 AndAlso model.BytesTotal = (f1 + f2) AndAlso model.TotalFiles = 2

        model.BeginLeg(TransferPhase.Receiving)
        now = now.AddSeconds(1)
        model.ReportLegBytes(100L * 1024L)
        percents.Add(model.Percent)
        Dim earlySpeedOk = model.SpeedBps > 0 AndAlso model.SecondsLeft > 0 AndAlso model.PhaseKey = "receiving"
        now = now.AddSeconds(1)
        model.CompleteLeg(f1)
        percents.Add(model.Percent)
        Dim f1Leg1Pct = model.Percent

        model.BeginLeg(TransferPhase.Sending)
        Dim noJumpAtLeg2 = model.Percent = f1Leg1Pct AndAlso model.PhaseKey = "sending"
        now = now.AddSeconds(1)
        model.ReportLegBytes(100L * 1024L)
        percents.Add(model.Percent)
        now = now.AddSeconds(1)
        model.CompleteLeg(f1)
        model.CompleteFile()
        percents.Add(model.Percent)
        Dim f1DoneOk = model.Percent = 33 AndAlso model.DoneFiles = 1

        model.BeginLeg(TransferPhase.Receiving)
        now = now.AddSeconds(1)
        model.ReportLegBytes(200L * 1024L)
        percents.Add(model.Percent)
        now = now.AddSeconds(1)
        model.CompleteLeg(f2)
        percents.Add(model.Percent)
        Dim f2Leg1Ok = model.Percent = 66

        model.BeginLeg(TransferPhase.Sending)
        now = now.AddSeconds(1)
        model.ReportLegBytes(200L * 1024L)
        percents.Add(model.Percent)
        now = now.AddSeconds(1)
        model.CompleteLeg(f2)
        model.CompleteFile()
        model.Finish(True)
        percents.Add(model.Percent)

        Dim mono = True
        For i = 1 To percents.Count - 1
            If percents(i) < percents(i - 1) Then mono = False
        Next
        Check("devices:progress-model-two-leg",
              startOk AndAlso earlySpeedOk AndAlso f1Leg1Pct = 16 AndAlso noJumpAtLeg2 AndAlso
              f1DoneOk AndAlso f2Leg1Ok AndAlso mono AndAlso model.Percent = 100 AndAlso
              model.BytesDone = (f1 + f2) AndAlso model.DoneFiles = 2 AndAlso model.SecondsLeft = 0 AndAlso model.PhaseKey = "",
              $"start={startOk} early={earlySpeedOk} f1L1={f1Leg1Pct} noJump={noJumpAtLeg2} f1Done={f1DoneOk} f2L1={f2Leg1Ok} mono={mono} pcts={String.Join(",", percents)}")

        ' Failure byte skipping stays monotonic without jumping back.
        Dim failModel As New TransferProgressModel() With {.Clock = Function() now}
        failModel.BeginPlan(2, 200L * 1024L, 2)
        failModel.BeginLeg(TransferPhase.Receiving)
        failModel.CompleteLeg(100L * 1024L)
        Dim beforeSkip = failModel.Percent
        failModel.BeginLeg(TransferPhase.Sending)
        failModel.ReportLegBytes(20L * 1024L)
        Dim atFail = failModel.Percent
        failModel.SkipRemainingBytes(80L * 1024L, 1)
        Check("devices:progress-model-skip-monotonic",
              beforeSkip = 25 AndAlso atFail = 30 AndAlso failModel.Percent >= atFail AndAlso failModel.BytesTotal = 160L * 1024L,
              $"before={beforeSkip} atFail={atFail} after={failModel.Percent} total={failModel.BytesTotal}")

        ' Zero-byte two-leg transfer advances strictly by steps 0 -> 25 -> 50 -> 75 -> 100.
        Dim zeroModel As New TransferProgressModel() With {.Clock = Function() now}
        Dim zeroSteps As New List(Of Integer)()
        zeroModel.BeginPlan(2, 0L, 2)
        zeroSteps.Add(zeroModel.Percent)
        zeroModel.BeginLeg(TransferPhase.Receiving) : zeroModel.CompleteLeg(0L) : zeroSteps.Add(zeroModel.Percent)
        zeroModel.BeginLeg(TransferPhase.Sending) : zeroModel.CompleteLeg(0L) : zeroModel.CompleteFile() : zeroSteps.Add(zeroModel.Percent)
        zeroModel.BeginLeg(TransferPhase.Receiving) : zeroModel.CompleteLeg(0L) : zeroSteps.Add(zeroModel.Percent)
        zeroModel.BeginLeg(TransferPhase.Sending) : zeroModel.CompleteLeg(0L) : zeroModel.CompleteFile() : zeroModel.Finish(True) : zeroSteps.Add(zeroModel.Percent)
        Check("devices:progress-model-zero-bytes",
              zeroSteps.SequenceEqual({0, 25, 50, 75, 100}),
              String.Join(",", zeroSteps))

        ' 2. Real DeviceBridge.Copy two-leg folder transfer with strip/window formatting.
        Dim base = Path.Combine(root, "devices-two-leg")
        Dim srcRoot = Path.Combine(base, "src")
        Dim dstRoot = Path.Combine(base, "dst")
        Dim stageRoot = Path.Combine(base, "staging")
        Dim srcFolder = Path.Combine(srcRoot, "walk-src")
        Directory.CreateDirectory(Path.Combine(srcFolder, "sub"))
        Directory.CreateDirectory(dstRoot)
        Directory.CreateDirectory(stageRoot)
        Dim payload(200 * 1024 - 1) As Byte
        For i = 0 To payload.Length - 1
            payload(i) = CByte((i * 7 + 3) Mod 251)
        Next
        Dim smallBytes = System.Text.Encoding.UTF8.GetBytes(New String("x"c, 16 * 1024))
        File.WriteAllBytes(Path.Combine(srcFolder, "one.bin"), payload)
        File.WriteAllBytes(Path.Combine(srcFolder, "two.txt"), smallBytes)
        File.WriteAllBytes(Path.Combine(srcFolder, "sub", "three.bin"), payload)
        Dim expectedSourceBytes = CLng(payload.Length) + CLng(smallBytes.Length) + CLng(payload.Length)

        Dim savedTemp = CommanderTemp.RootOverride
        Dim store As New SettingsStore(Path.Combine(base, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        DeviceSessions.ResetForTest()
        DeviceSessions.EntryIdForTest = "entry-test"
        DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {
            New DeviceFolder With {.ResourceId = "r-src", .DeviceId = "d-src", .DeviceName = "SZAMEDIA", .Name = "Share", .IsOnline = True},
            New DeviceFolder With {.ResourceId = "r-dst", .DeviceId = "d-dst", .DeviceName = "W25", .Name = "C:", .IsOnline = True}})
        DeviceSessions.ClientForTest = Function(f, pin) New FolderDeviceClient(If(f.ResourceId = "r-src", srcRoot, dstRoot))
        Try
            CommanderTemp.RootOverride = stageRoot
            Dim tickTime = New DateTime(2026, 12, 29, 10, 0, 0, DateTimeKind.Utc)
            Dim transfer As New DeviceTransfer() With {.Clock = Function() tickTime}
            Dim job As New StripJob() With {.RunId = "two-leg-1", .Verb = "exchange", .CardState = "running", .Describe = "Copy walk-src to W25"}
            transfer.FilesTarget = job.Files

            Dim seenPercents As New List(Of Integer)()
            Dim seenPhases As New HashSet(Of String)(StringComparer.Ordinal)
            Dim seenDone As New List(Of Long)()
            Dim sawSpeed = False
            Dim sawEta = False
            Dim recvStrip = ""
            Dim sendStrip = ""
            Dim midTotalText = ""

            AddHandler transfer.Progressed,
                Sub()
                    tickTime = tickTime.AddMilliseconds(500)
                    CommanderWindow.ApplyTransferProgress(job, transfer)
                    If job.Percent >= 0 Then seenPercents.Add(job.Percent)
                    If job.TransferPhase <> "" Then seenPhases.Add(job.TransferPhase)
                    If seenDone.Count = 0 OrElse seenDone(seenDone.Count - 1) <> job.DoneItems Then seenDone.Add(job.DoneItems)
                    If job.SpeedBps > 0 Then sawSpeed = True
                    If job.SecondsLeft > 0 Then sawEta = True
                    Dim line = w.StripLineText(job)
                    If recvStrip = "" AndAlso job.TransferPhase = "receiving" AndAlso job.SpeedBps > 0 AndAlso job.SecondsLeft >= 0 AndAlso job.Percent > 0 Then
                        recvStrip = line
                        midTotalText = JobProgressWindow.TotalText(job, "en")
                    End If
                    If sendStrip = "" AndAlso job.TransferPhase = "sending" AndAlso job.Percent > 0 Then
                        sendStrip = line
                    End If
                End Sub

            Dim ok = DeviceBridge.Copy(DevicePlace.PathOf("r-src"), DevicePlace.PathOf("r-dst"), {"walk-src"}, False, Nothing, transfer, CancellationToken.None)
            Dim bridgeMono = seenPercents.Count > 2
            For i = 1 To seenPercents.Count - 1
                If seenPercents(i) < seenPercents(i - 1) Then bridgeMono = False
            Next
            Dim hasMid = seenPercents.Any(Function(p) p > 0 AndAlso p < 100)
            Dim dstMatch = File.ReadAllBytes(Path.Combine(dstRoot, "walk-src", "one.bin")).SequenceEqual(payload) AndAlso
                           File.ReadAllBytes(Path.Combine(dstRoot, "walk-src", "two.txt")).SequenceEqual(smallBytes) AndAlso
                           File.ReadAllBytes(Path.Combine(dstRoot, "walk-src", "sub", "three.bin")).SequenceEqual(payload)
            Dim stageClean = Not Directory.EnumerateFileSystemEntries(stageRoot).Any()
            Dim textsOk = JobStripTexts.Missing().Count = 0
            Dim recvWord = CommanderText.T("strip.phase.receiving", w.LanguageCode)
            Dim sendWord = CommanderText.T("strip.phase.sending", w.LanguageCode)
            Dim stripCulture = CommanderWindow.CultureFor(w.LanguageCode)
            Dim filesZero = String.Format(stripCulture, CommanderText.T("jobprog.files", w.LanguageCode), 0, 3)
            Dim leftWord = CommanderText.T("strip.left", w.LanguageCode).Replace("{0}", "").Trim()
            Dim stripRecvOk = recvStrip.Contains(recvWord) AndAlso recvStrip.Contains("%") AndAlso recvStrip.Contains(filesZero) AndAlso
                              recvStrip.Contains("KB") AndAlso recvStrip.Contains("/s") AndAlso recvStrip.Contains(leftWord)
            Dim stripSendOk = sendStrip.Contains(sendWord) AndAlso sendStrip.Contains("%") AndAlso sendStrip.Contains(filesZero) AndAlso
                              sendStrip.Contains("KB")
            Dim totalOk = midTotalText.Contains("%") AndAlso midTotalText.Contains("Files:") AndAlso midTotalText.Contains("of 3") AndAlso
                          midTotalText.Contains("KB") AndAlso midTotalText.Contains("/s") AndAlso midTotalText.Contains("left")

            Check("devices:progress-bridge-two-leg",
                  ok AndAlso transfer.Total = 3 AndAlso transfer.BytesTotal = expectedSourceBytes AndAlso
                  seenPhases.Contains("receiving") AndAlso seenPhases.Contains("sending") AndAlso
                  bridgeMono AndAlso hasMid AndAlso transfer.Percent = 100 AndAlso job.SecondsLeft = 0 AndAlso
                  seenDone.SequenceEqual({0L, 1L, 2L, 3L}) AndAlso sawSpeed AndAlso sawEta AndAlso
                  job.Files.Reported AndAlso JobProgressWindow.Offered(job) AndAlso
                  dstMatch AndAlso stageClean AndAlso textsOk AndAlso stripRecvOk AndAlso stripSendOk AndAlso totalOk,
                  $"ok={ok} total={transfer.Total} bt={transfer.BytesTotal}/{expectedSourceBytes} phases={String.Join("/", seenPhases)} mono={bridgeMono} mid={hasMid} done={String.Join(",", seenDone)} spd={sawSpeed} eta={sawEta} dst={dstMatch} clean={stageClean} texts={textsOk} recv='{recvStrip}' send='{sendStrip}' tot='{midTotalText}'")
        Finally
            w.Close()
            CommanderTemp.RootOverride = savedTemp
            DeviceSessions.ResetForTest()
        End Try
    End Sub

    ' Wrapper client for deterministic retry, reconnect, peer-reason and uncertain-publication selftests.
    Private NotInheritable Class FaultingDeviceClient
        Implements IDeviceFolderClient

        Private ReadOnly _inner As FolderDeviceClient
        Private ReadOnly _onDispose As Action
        Public Property DownloadAttempts As Integer
        Public Property UploadAttempts As Integer
        Public Property RenameAttempts As Integer
        Public Property Disposed As Boolean
        Public ReadOnly Property UploadTempNames As New List(Of String)()
        Public ReadOnly Property DownloadEntries As New List(Of String)()
        Public Property OnDownload As Action(Of FolderDeviceClient, String, Stream, Action(Of Long), CancellationToken, Integer)
        Public Property OnUpload As Action(Of FolderDeviceClient, Stream, String, Action(Of Long), CancellationToken, Integer)
        Public Property OnRename As Action(Of FolderDeviceClient, String, String, Integer)

        Public Sub New(root As String, Optional onDispose As Action = Nothing)
            _inner = New FolderDeviceClient(root)
            _onDispose = onDispose
        End Sub

        Public ReadOnly Property IsConnected As Boolean Implements IDeviceFolderClient.IsConnected
            Get
                Return Not Disposed AndAlso _inner.IsConnected
            End Get
        End Property

        Public Function List(inner As String) As List(Of AddonItem) Implements IDeviceFolderClient.List
            Return _inner.List(inner)
        End Function

        Public Function Stat(inner As String) As AddonItem Implements IDeviceFolderClient.Stat
            Return _inner.Stat(inner)
        End Function

        Public Sub Download(inner As String, target As Stream, progress As Action(Of Long), token As CancellationToken) Implements IDeviceFolderClient.Download
            DownloadAttempts += 1
            DownloadEntries.Add(inner)
            If OnDownload IsNot Nothing Then
                OnDownload.Invoke(_inner, inner, target, progress, token, DownloadAttempts)
                Return
            End If
            _inner.Download(inner, target, progress, token)
        End Sub

        Public Sub Upload(source As Stream, inner As String, progress As Action(Of Long), token As CancellationToken) Implements IDeviceFolderClient.Upload
            UploadAttempts += 1
            UploadTempNames.Add(inner)
            If OnUpload IsNot Nothing Then
                OnUpload.Invoke(_inner, source, inner, progress, token, UploadAttempts)
                Return
            End If
            _inner.Upload(source, inner, progress, token)
        End Sub

        Public Sub SetModified(inner As String, modifiedUtc As DateTime) Implements IDeviceFolderClient.SetModified
            _inner.SetModified(inner, modifiedUtc)
        End Sub

        Public Sub MakeFolder(inner As String) Implements IDeviceFolderClient.MakeFolder
            _inner.MakeFolder(inner)
        End Sub

        Public Sub Delete(inner As String, isFolder As Boolean) Implements IDeviceFolderClient.Delete
            _inner.Delete(inner, isFolder)
        End Sub

        Public Sub Rename(fromInner As String, toInner As String) Implements IDeviceFolderClient.Rename
            RenameAttempts += 1
            If OnRename IsNot Nothing Then
                OnRename.Invoke(_inner, fromInner, toInner, RenameAttempts)
                Return
            End If
            _inner.Rename(fromInner, toInner)
        End Sub

        Public Sub Dispose() Implements IDisposable.Dispose
            If Not Disposed Then
                Disposed = True
                _onDispose?.Invoke()
            End If
            _inner.Dispose()
        End Sub
    End Class

    Private Sub CheckRetryAndReasons(root As String)
        ' 1. Peer error reason classification and 5-language wording.
        Dim busyEx = SftpFolderClient.Classify(New Renci.SshNet.Common.SftpException(Renci.SshNet.Sftp.StatusCode.Failure, "file locked by backup"))
        Dim refusedEx = SftpFolderClient.Classify(New Renci.SshNet.Common.SftpException(Renci.SshNet.Sftp.StatusCode.Failure, "write rejected by policy"))
        Dim noSpaceEx = SftpFolderClient.Classify(New Renci.SshNet.Common.SftpException(Renci.SshNet.Sftp.StatusCode.Failure, "disk quota exceeded"))
        Dim lostEx = SftpFolderClient.Classify(New Renci.SshNet.Common.SftpException(Renci.SshNet.Sftp.StatusCode.ConnectionLost, "peer reset stream"))
        Dim genericEx = SftpFolderClient.Classify(New Renci.SshNet.Common.SftpException(Renci.SshNet.Sftp.StatusCode.Failure, "Failure"))
        Dim unsafePathEx = SftpFolderClient.Classify(New Renci.SshNet.Common.SftpException(Renci.SshNet.Sftp.StatusCode.Failure, "C:\Users\alice\secret.txt: disk full"))
        Dim langs = {"en", "ru", "uk", "de", "fr"}
        Dim langOk = True
        Dim langDetail = ""
        For Each lang In langs
            Dim wBusy = busyEx.Words(lang)
            Dim wRefused = refusedEx.Words(lang)
            Dim wNoSpace = noSpaceEx.Words(lang)
            Dim wLost = lostEx.Words(lang)
            Dim distinct = {wBusy, wRefused, wNoSpace, wLost}.Distinct(StringComparer.Ordinal).Count() = 4
            Dim detailsOk = wBusy.Contains("file locked by backup") AndAlso wRefused.Contains("write rejected by policy") AndAlso
                            wNoSpace.Contains("disk quota exceeded") AndAlso wLost.Contains("peer reset stream")
            If Not distinct OrElse Not detailsOk Then
                langOk = False
                langDetail = $"{lang}: distinct={distinct} details={detailsOk} [{wBusy} | {wRefused} | {wNoSpace} | {wLost}]"
                Exit For
            End If
        Next
        Check("devices:peer-reasons-five-languages",
              busyEx.Kind = DeviceFailureKind.Busy AndAlso refusedEx.Kind = DeviceFailureKind.Denied AndAlso
              noSpaceEx.Kind = DeviceFailureKind.NoSpace AndAlso lostEx.Kind = DeviceFailureKind.Dropped AndAlso
              genericEx.Kind = DeviceFailureKind.Failed AndAlso genericEx.PeerDetail = "" AndAlso
              unsafePathEx.Kind = DeviceFailureKind.NoSpace AndAlso unsafePathEx.PeerDetail = "" AndAlso
              langOk,
              If(langDetail.Length > 0, langDetail, $"kinds={busyEx.Kind}/{refusedEx.Kind}/{noSpaceEx.Kind}/{lostEx.Kind}/{genericEx.Kind}/{unsafePathEx.Kind}"))

        Dim base = Path.Combine(root, "devices-retry")
        Dim srcRoot = Path.Combine(base, "src")
        Dim dstRoot = Path.Combine(base, "dst")
        Dim pcRoot = Path.Combine(base, "pc")
        Dim stageRoot = Path.Combine(base, "staging")
        For Each d In {srcRoot, dstRoot, pcRoot, stageRoot}
            Directory.CreateDirectory(d)
        Next
        Dim payload(64 * 1024 - 1) As Byte
        For i = 0 To payload.Length - 1
            payload(i) = CByte((i * 13 + 7) Mod 251)
        Next
        Dim halfPayload = 32 * 1024
        File.WriteAllBytes(Path.Combine(srcRoot, "one.bin"), payload)
        File.WriteAllBytes(Path.Combine(pcRoot, "up.bin"), payload)

        Dim savedRetryDelay = DeviceTransfer.RetryDelay
        Dim savedTemp = CommanderTemp.RootOverride
        DeviceTransfer.RetryDelay = Sub(attempt, ct) ct.ThrowIfCancellationRequested()
        CommanderTemp.RootOverride = stageRoot
        DeviceSessions.ResetForTest()
        DeviceSessions.EntryIdForTest = "entry-retry"
        DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {
            New DeviceFolder With {.ResourceId = "r-src", .DeviceId = "d-src", .DeviceName = "SZAMEDIA", .Name = "Share", .IsOnline = True},
            New DeviceFolder With {.ResourceId = "r-dst", .DeviceId = "d-dst", .DeviceName = "W25", .Name = "C:", .IsOnline = True}})
        Try
            ' 2a. Download fails once (Busy with partial bytes) then succeeds on attempt 2.
            Dim dlOnceAttempts = 0
            Dim dlOnceParts As New List(Of String)()
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Return New FaultingDeviceClient(srcRoot) With {
                                                   .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                     dlOnceAttempts += 1
                                                                     If dlOnceAttempts = 1 Then
                                                                         target.Write(payload, 0, 16 * 1024)
                                                                         progress?.Invoke(16 * 1024)
                                                                         Throw New DeviceFailure(DeviceFailureKind.Busy, "busy")
                                                                     End If
                                                                     c.Download(entry, target, progress, ct)
                                                                 End Sub}
                                           End Function
            Dim dlOnceDir = Path.Combine(pcRoot, "dl-once")
            Directory.CreateDirectory(dlOnceDir)
            Dim dlOncePart = DeviceTransfer.DownloadWithRetry("r-src", "one.bin", dlOnceDir, payload.Length, Nothing, CancellationToken.None,
                                                              Sub(a, p) dlOnceParts.Add(p))
            File.Move(dlOncePart, Path.Combine(dlOnceDir, "one.bin"))
            Dim dlOnceOk = dlOnceAttempts = 2 AndAlso dlOnceParts.Distinct(StringComparer.OrdinalIgnoreCase).Count() = 2 AndAlso
                           Not Directory.EnumerateFiles(dlOnceDir, "*" & DeviceTransfer.PartSuffix).Any() AndAlso
                           File.ReadAllBytes(Path.Combine(dlOnceDir, "one.bin")).SequenceEqual(payload)
            DeviceSessions.Drop("r-src")

            ' 2b. Upload fails once (Busy with partial remote part) then succeeds on attempt 2.
            Dim ulOnceAttempts = 0
            Dim ulOnceParts As New List(Of String)()
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Return New FaultingDeviceClient(dstRoot) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   ulOnceAttempts += 1
                                                                   ulOnceParts.Add(inner)
                                                                   If ulOnceAttempts = 1 Then
                                                                       Using dst = New FileStream(Path.Combine(dstRoot, inner.Replace("/"c, "\"c)), FileMode.CreateNew, FileAccess.Write)
                                                                           dst.Write(payload, 0, 16 * 1024)
                                                                       End Using
                                                                       progress?.Invoke(16 * 1024)
                                                                       Throw New DeviceFailure(DeviceFailureKind.Busy, "busy")
                                                                   End If
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub}
                                           End Function
            Dim ulOnceTransfer As New DeviceTransfer()
            Dim ulOnceOk = ulOnceTransfer.CopyIn({Path.Combine(pcRoot, "up.bin")}, "r-dst", "", False, CancellationToken.None) AndAlso
                           ulOnceAttempts = 2 AndAlso ulOnceParts.Distinct(StringComparer.OrdinalIgnoreCase).Count() = 2 AndAlso
                           ulOnceTransfer.Done = 1 AndAlso ulOnceTransfer.BytesDone = payload.Length AndAlso
                           ulOnceTransfer.BytesTotal = payload.Length AndAlso
                           Not Directory.EnumerateFiles(dstRoot, "*" & DeviceTransfer.PartSuffix, SearchOption.AllDirectories).Any()
            File.Delete(Path.Combine(dstRoot, "up.bin"))
            DeviceSessions.Drop("r-dst")

            ' 2c. Download fails twice (Busy on client #1) then succeeds on attempt 3 after Drop opens client #2.
            Dim dlEvents As New List(Of String)()
            Dim dlConnCount = 0
            Dim dlAttempts = 0
            DeviceSessions.ClientForTest = Function(f, pin)
                                               dlConnCount += 1
                                               Dim idNum = dlConnCount
                                               dlEvents.Add("open:" & idNum)
                                               Return New FaultingDeviceClient(srcRoot, Sub() dlEvents.Add("dispose:" & idNum)) With {
                                                   .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                     dlAttempts += 1
                                                                     If dlAttempts <= 2 Then
                                                                         target.Write(payload, 0, 8 * 1024)
                                                                         progress?.Invoke(8 * 1024)
                                                                         Throw New DeviceFailure(DeviceFailureKind.Busy, "busy")
                                                                     End If
                                                                     c.Download(entry, target, progress, ct)
                                                                 End Sub}
                                           End Function
            Dim dlRecDir = Path.Combine(pcRoot, "dl-rec")
            Dim dlRecTransfer As New DeviceTransfer()
            Dim dlRecOk = dlRecTransfer.CopyOut("r-src", "", {"one.bin"}, dlRecDir, False, CancellationToken.None) AndAlso
                          dlAttempts = 3 AndAlso dlConnCount = 2 AndAlso
                          dlEvents.IndexOf("dispose:1") >= 0 AndAlso dlEvents.IndexOf("dispose:1") < dlEvents.IndexOf("open:2") AndAlso
                          dlRecTransfer.Done = 1 AndAlso dlRecTransfer.BytesDone = payload.Length AndAlso dlRecTransfer.BytesTotal = payload.Length AndAlso
                          Not Directory.EnumerateFiles(dlRecDir, "*" & DeviceTransfer.PartSuffix).Any()
            DeviceSessions.Drop("r-src")

            ' 2d. Upload fails twice (Busy with partial remote part on client #1) then succeeds on attempt 3 on client #2.
            Dim ulEvents As New List(Of String)()
            Dim ulConnCount = 0
            Dim ulAttempts = 0
            Dim ulRecParts As New List(Of String)()
            DeviceSessions.ClientForTest = Function(f, pin)
                                               ulConnCount += 1
                                               Dim idNum = ulConnCount
                                               ulEvents.Add("open:" & idNum)
                                               Return New FaultingDeviceClient(dstRoot, Sub() ulEvents.Add("dispose:" & idNum)) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   ulAttempts += 1
                                                                   ulRecParts.Add(inner)
                                                                   If ulAttempts <= 2 Then
                                                                       Using dst = New FileStream(Path.Combine(dstRoot, inner.Replace("/"c, "\"c)), FileMode.CreateNew, FileAccess.Write)
                                                                           dst.Write(payload, 0, 8 * 1024)
                                                                       End Using
                                                                       progress?.Invoke(8 * 1024)
                                                                       Throw New DeviceFailure(DeviceFailureKind.Busy, "busy")
                                                                   End If
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub}
                                           End Function
            Dim ulRecTransfer As New DeviceTransfer()
            Dim ulRecOk = ulRecTransfer.CopyIn({Path.Combine(pcRoot, "up.bin")}, "r-dst", "", False, CancellationToken.None) AndAlso
                          ulAttempts = 3 AndAlso ulConnCount = 2 AndAlso ulRecParts.Distinct(StringComparer.OrdinalIgnoreCase).Count() = 3 AndAlso
                          ulEvents.IndexOf("dispose:1") >= 0 AndAlso ulEvents.IndexOf("dispose:1") < ulEvents.IndexOf("open:2") AndAlso
                          ulRecTransfer.Done = 1 AndAlso ulRecTransfer.BytesDone = payload.Length AndAlso ulRecTransfer.BytesTotal = payload.Length AndAlso
                          Not Directory.EnumerateFiles(dstRoot, "*" & DeviceTransfer.PartSuffix, SearchOption.AllDirectories).Any()
            File.Delete(Path.Combine(dstRoot, "up.bin"))
            DeviceSessions.Drop("r-dst")

            Check("devices:retry-once-and-reconnect",
                  dlOnceOk AndAlso ulOnceOk AndAlso dlRecOk AndAlso ulRecOk,
                  $"dlOnce={dlOnceOk} ulOnce={ulOnceOk} dlRec={dlRecOk}({dlAttempts}/{dlConnCount}/{String.Join(",", dlEvents)}) ulRec={ulRecOk}({ulAttempts}/{ulConnCount}/{String.Join(",", ulEvents)})")

            ' 3. Terminal classes never retry (1 attempt each), cancellation stops immediately, uncertain rename stops safely.
            Dim terminals = {DeviceFailureKind.SignIn, DeviceFailureKind.PinNeeded, DeviceFailureKind.WrongPin,
                             DeviceFailureKind.PasswordRefused, DeviceFailureKind.KeyChanged, DeviceFailureKind.Unsupported,
                             DeviceFailureKind.Exists, DeviceFailureKind.NotFound, DeviceFailureKind.Denied, DeviceFailureKind.NoSpace}
            Dim termDir = Path.Combine(pcRoot, "term")
            Directory.CreateDirectory(termDir)
            Dim termOk = True
            Dim termDetail = ""
            For Each kind In terminals
                Dim k = kind
                Dim dlTermAttempts = 0
                DeviceSessions.Drop("r-src")
                DeviceSessions.ClientForTest = Function(f, pin)
                                                   Return New FaultingDeviceClient(srcRoot) With {
                                                       .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                         dlTermAttempts += 1
                                                                         Throw New DeviceFailure(k)
                                                                     End Sub}
                                               End Function
                Try
                    DeviceTransfer.DownloadWithRetry("r-src", "one.bin", termDir, payload.Length, Nothing, CancellationToken.None)
                    termOk = False : termDetail = $"dl {k} did not throw"
                Catch ex As DeviceFailure When ex.Kind = k
                End Try
                If dlTermAttempts <> 1 Then termOk = False : termDetail = $"dl {k} attempts={dlTermAttempts}"

                Dim ulTermAttempts = 0
                DeviceSessions.Drop("r-dst")
                DeviceSessions.ClientForTest = Function(f, pin)
                                                   Return New FaultingDeviceClient(dstRoot) With {
                                                       .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                       ulTermAttempts += 1
                                                                       Throw New DeviceFailure(k)
                                                                   End Sub}
                                               End Function
                Try
                    DeviceTransfer.UploadWithRetry("r-dst", Path.Combine(pcRoot, "up.bin"), "up.bin", payload.Length, Nothing, CancellationToken.None)
                    termOk = False : termDetail = $"ul {k} did not throw"
                Catch ex As DeviceFailure When ex.Kind = k
                End Try
                If ulTermAttempts <> 1 Then termOk = False : termDetail = $"ul {k} attempts={ulTermAttempts}"
            Next
            Dim termClean = Not Directory.EnumerateFiles(termDir, "*" & DeviceTransfer.PartSuffix).Any() AndAlso
                            Not Directory.EnumerateFiles(dstRoot, "*" & DeviceTransfer.PartSuffix, SearchOption.AllDirectories).Any()

            ' Cancellation during RetryDelay stops after attempt 1.
            Dim cancelAttempts = 0
            Dim cancelHit = False
            Using cts As New CancellationTokenSource()
                DeviceTransfer.RetryDelay = Sub(attempt, ct)
                                                cts.Cancel()
                                                ct.ThrowIfCancellationRequested()
                                            End Sub
                DeviceSessions.Drop("r-src")
                DeviceSessions.ClientForTest = Function(f, pin)
                                                   Return New FaultingDeviceClient(srcRoot) With {
                                                       .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                         cancelAttempts += 1
                                                                         Throw New DeviceFailure(DeviceFailureKind.Busy)
                                                                     End Sub}
                                               End Function
                Try
                    DeviceTransfer.DownloadWithRetry("r-src", "one.bin", termDir, payload.Length, Nothing, cts.Token)
                Catch ex As OperationCanceledException
                    cancelHit = True
                End Try
            End Using
            DeviceTransfer.RetryDelay = Sub(attempt, ct) ct.ThrowIfCancellationRequested()
            Dim cancelClean = cancelHit AndAlso cancelAttempts = 1 AndAlso Not Directory.EnumerateFiles(termDir, "*" & DeviceTransfer.PartSuffix).Any()

            ' Uncertain publication: Rename moves temp -> final on disk then throws Dropped.
            Dim uncSource = Path.Combine(pcRoot, "unc.txt")
            File.WriteAllText(uncSource, "uncertain")
            Dim uncUploadAttempts = 0
            DeviceSessions.Drop("r-dst")
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Return New FaultingDeviceClient(dstRoot) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   uncUploadAttempts += 1
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub,
                                                   .OnRename = Sub(c, fromInner, toInner, n)
                                                                   c.Rename(fromInner, toInner)
                                                                   Throw New DeviceFailure(DeviceFailureKind.Dropped, "ack lost")
                                                               End Sub}
                                           End Function
            Dim uncTransfer As New DeviceTransfer()
            Dim uncOk = uncTransfer.CopyIn({uncSource}, "r-dst", "", True, CancellationToken.None)
            Dim uncSafe = Not uncOk AndAlso uncUploadAttempts = 1 AndAlso File.Exists(uncSource) AndAlso
                          File.Exists(Path.Combine(dstRoot, "unc.txt")) AndAlso Not File.Exists(Path.Combine(dstRoot, "unc (2).txt")) AndAlso
                          uncTransfer.Broke IsNot Nothing AndAlso uncTransfer.Broke.UncertainPublication

            Check("devices:retry-terminal-classes-and-cancel",
                  termOk AndAlso termClean AndAlso cancelClean AndAlso uncSafe,
                  $"term={termOk}({termDetail}) clean={termClean} cancel={cancelClean}({cancelAttempts}) unc={uncSafe}(att={uncUploadAttempts})")

            ' 4. Remote-to-remote nested 3-file folder move: partial failure on leg 1, leg 2, and leg 2 retry from staging.
            Dim bBase = Path.Combine(base, "bridge-partial")
            Dim bSrc1 = Path.Combine(bBase, "src1")
            Dim bDst1 = Path.Combine(bBase, "dst1")
            Dim bSrc2 = Path.Combine(bBase, "src2")
            Dim bDst2 = Path.Combine(bBase, "dst2")
            Dim bSrc3 = Path.Combine(bBase, "src3")
            Dim bDst3 = Path.Combine(bBase, "dst3")
            Dim midBytes(halfPayload - 1) As Byte
            For i = 0 To midBytes.Length - 1
                midBytes(i) = CByte((i + 5) Mod 251)
            Next
            For Each s In {bSrc1, bSrc2, bSrc3}
                Directory.CreateDirectory(Path.Combine(s, "walk-src", "sub"))
                File.WriteAllBytes(Path.Combine(s, "walk-src", "one.bin"), payload)
                File.WriteAllBytes(Path.Combine(s, "walk-src", "two.txt"), midBytes)
                File.WriteAllBytes(Path.Combine(s, "walk-src", "sub", "three.bin"), payload)
            Next
            For Each d In {bDst1, bDst2, bDst3}
                Directory.CreateDirectory(d)
            Next
            Dim totalSourceBytes = CLng(payload.Length) + CLng(midBytes.Length) + CLng(payload.Length)

            ' 4a. Leg 1 permanent failure on walk-src/two.txt (Denied: read refused).
            DeviceSessions.Drop("r-src") : DeviceSessions.Drop("r-dst")
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-src" Then
                                                   Return New FaultingDeviceClient(bSrc1) With {
                                                       .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                         If String.Equals(entry, "walk-src/two.txt", StringComparison.OrdinalIgnoreCase) Then
                                                                             Throw New DeviceFailure(DeviceFailureKind.Denied, "read refused") With {.PeerDetail = "read refused"}
                                                                         End If
                                                                         c.Download(entry, target, progress, ct)
                                                                     End Sub}
                                               End If
                                               Return New FaultingDeviceClient(bDst1)
                                           End Function
            Dim l1Transfer As New DeviceTransfer()
            Dim l1Pcts As New List(Of Integer)()
            AddHandler l1Transfer.Progressed, Sub()
                                                  If l1Transfer.Percent >= 0 Then l1Pcts.Add(l1Transfer.Percent)
                                              End Sub
            Dim l1Ok = DeviceBridge.Copy(DevicePlace.PathOf("r-src"), DevicePlace.PathOf("r-dst"), {"walk-src"}, True, Nothing, l1Transfer, CancellationToken.None)
            Dim l1Mono = True
            For i = 1 To l1Pcts.Count - 1
                If l1Pcts(i) < l1Pcts(i - 1) Then l1Mono = False
            Next
            Dim l1Sum = CommanderWindow.DeviceSummary(l1Transfer, CancellationToken.None, "en")
            Dim l1Fail = If(l1Transfer.Failures.Count = 1, l1Transfer.Failures(0), Nothing)
            Dim l1Pass = Not l1Ok AndAlso l1Transfer.Done = 2 AndAlso l1Transfer.Total = 3 AndAlso
                         l1Fail IsNot Nothing AndAlso l1Fail.RelativePath = "walk-src/two.txt" AndAlso
                         l1Fail.Reason.Contains("read refused") AndAlso
                         l1Fail.SourceResourceId = "r-src" AndAlso l1Fail.SourcePath = "walk-src/two.txt" AndAlso
                         l1Fail.TargetResourceId = "r-dst" AndAlso l1Fail.TargetPath = "walk-src/two.txt" AndAlso
                         File.Exists(Path.Combine(bSrc1, "walk-src", "one.bin")) AndAlso
                         File.Exists(Path.Combine(bSrc1, "walk-src", "two.txt")) AndAlso
                         File.Exists(Path.Combine(bSrc1, "walk-src", "sub", "three.bin")) AndAlso
                         File.Exists(Path.Combine(bDst1, "walk-src", "one.bin")) AndAlso
                         File.Exists(Path.Combine(bDst1, "walk-src", "sub", "three.bin")) AndAlso
                         Not File.Exists(Path.Combine(bDst1, "walk-src", "two.txt")) AndAlso
                         l1Transfer.BytesDone = CLng(payload.Length) + CLng(payload.Length) AndAlso
                         l1Transfer.BytesTotal = l1Transfer.BytesDone AndAlso l1Mono AndAlso
                         l1Sum.Contains("2 of 3") AndAlso l1Sum.Contains("walk-src/two.txt") AndAlso l1Sum.Contains("read refused")

            ' 4b. Leg 2 permanent failure on walk-src/two.txt (16 KB written then NoSpace: volume full).
            DeviceSessions.Drop("r-src") : DeviceSessions.Drop("r-dst")
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-src" Then Return New FaultingDeviceClient(bSrc2)
                                               Return New FaultingDeviceClient(bDst2) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   If source.CanSeek AndAlso source.Length = CLng(midBytes.Length) Then
                                                                       Dim buf(16 * 1024 - 1) As Byte
                                                                       Dim got = source.Read(buf, 0, buf.Length)
                                                                       Using dst = New FileStream(Path.Combine(bDst2, inner.Replace("/"c, "\"c)), FileMode.CreateNew, FileAccess.Write)
                                                                           dst.Write(buf, 0, got)
                                                                       End Using
                                                                       progress?.Invoke(got)
                                                                       Throw New DeviceFailure(DeviceFailureKind.NoSpace, "volume full") With {.PeerDetail = "volume full"}
                                                                   End If
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub}
                                           End Function
            Dim l2Transfer As New DeviceTransfer()
            Dim l2Pcts As New List(Of Integer)()
            AddHandler l2Transfer.Progressed, Sub()
                                                  If l2Transfer.Percent >= 0 Then l2Pcts.Add(l2Transfer.Percent)
                                              End Sub
            Dim l2Ok = DeviceBridge.Copy(DevicePlace.PathOf("r-src"), DevicePlace.PathOf("r-dst"), {"walk-src"}, True, Nothing, l2Transfer, CancellationToken.None)
            Dim l2Mono = True
            For i = 1 To l2Pcts.Count - 1
                If l2Pcts(i) < l2Pcts(i - 1) Then l2Mono = False
            Next
            Dim l2ExpectedBytes = CLng(payload.Length) + (CLng(midBytes.Length) + 16L * 1024L) \ 2L + CLng(payload.Length)
            Dim l2Sum = CommanderWindow.DeviceSummary(l2Transfer, CancellationToken.None, "en")
            Dim l2Fail = If(l2Transfer.Failures.Count = 1, l2Transfer.Failures(0), Nothing)
            Dim l2Pass = Not l2Ok AndAlso l2Transfer.Done = 2 AndAlso l2Transfer.Total = 3 AndAlso
                         l2Fail IsNot Nothing AndAlso l2Fail.Kind = DeviceFailureKind.NoSpace AndAlso
                         l2Fail.RelativePath = "walk-src/two.txt" AndAlso l2Fail.Reason.Contains("volume full") AndAlso
                         l2Fail.SourceResourceId = "r-src" AndAlso l2Fail.SourcePath = "walk-src/two.txt" AndAlso
                         l2Fail.TargetResourceId = "r-dst" AndAlso l2Fail.TargetPath = "walk-src/two.txt" AndAlso
                         File.Exists(Path.Combine(bSrc2, "walk-src", "one.bin")) AndAlso
                         File.Exists(Path.Combine(bSrc2, "walk-src", "two.txt")) AndAlso
                         File.Exists(Path.Combine(bSrc2, "walk-src", "sub", "three.bin")) AndAlso
                         Not Directory.EnumerateFileSystemEntries(stageRoot).Any() AndAlso
                         Not Directory.EnumerateFiles(bDst2, "*" & DeviceTransfer.PartSuffix, SearchOption.AllDirectories).Any() AndAlso
                         l2Transfer.BytesDone = l2ExpectedBytes AndAlso l2Transfer.BytesTotal = l2ExpectedBytes AndAlso l2Mono AndAlso
                         l2Sum.Contains("2 of 3") AndAlso l2Sum.Contains("walk-src/two.txt") AndAlso l2Sum.Contains("volume full")

            ' 4c. Leg 2 retries from staging twice (Busy, 16 KB each) and succeeds on attempt 3 after reconnect.
            Dim r3SrcDownloads = 0
            Dim r3DstMidAttempts = 0
            Dim r3DstMidTempNames As New List(Of String)()
            DeviceSessions.Drop("r-src") : DeviceSessions.Drop("r-dst")
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-src" Then
                                                   Return New FaultingDeviceClient(bSrc3) With {
                                                       .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                         If String.Equals(entry, "walk-src/two.txt", StringComparison.OrdinalIgnoreCase) Then r3SrcDownloads += 1
                                                                         c.Download(entry, target, progress, ct)
                                                                     End Sub}
                                               End If
                                               Return New FaultingDeviceClient(bDst3) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   If source.CanSeek AndAlso source.Length = CLng(midBytes.Length) Then
                                                                       r3DstMidAttempts += 1
                                                                       r3DstMidTempNames.Add(inner)
                                                                       If r3DstMidAttempts <= 2 Then
                                                                           Dim buf(16 * 1024 - 1) As Byte
                                                                           Dim got = source.Read(buf, 0, buf.Length)
                                                                           Using dst = New FileStream(Path.Combine(bDst3, inner.Replace("/"c, "\"c)), FileMode.CreateNew, FileAccess.Write)
                                                                               dst.Write(buf, 0, got)
                                                                           End Using
                                                                           progress?.Invoke(got)
                                                                           Throw New DeviceFailure(DeviceFailureKind.Busy, "busy")
                                                                       End If
                                                                   End If
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub}
                                           End Function
            Dim r3Transfer As New DeviceTransfer()
            Dim r3Pcts As New List(Of Integer)()
            AddHandler r3Transfer.Progressed, Sub()
                                                  If r3Transfer.Percent >= 0 Then r3Pcts.Add(r3Transfer.Percent)
                                              End Sub
            Dim r3Ok = DeviceBridge.Copy(DevicePlace.PathOf("r-src"), DevicePlace.PathOf("r-dst"), {"walk-src"}, True, Nothing, r3Transfer, CancellationToken.None)
            Dim r3Mono = True
            For i = 1 To r3Pcts.Count - 1
                If r3Pcts(i) < r3Pcts(i - 1) Then r3Mono = False
            Next
            Dim r3Pass = r3Ok AndAlso r3SrcDownloads = 1 AndAlso r3DstMidAttempts = 3 AndAlso
                         r3DstMidTempNames.Distinct(StringComparer.OrdinalIgnoreCase).Count() = 3 AndAlso
                         r3Transfer.Done = 3 AndAlso r3Transfer.Total = 3 AndAlso
                         r3Transfer.BytesDone = totalSourceBytes AndAlso r3Transfer.BytesTotal = totalSourceBytes AndAlso r3Mono AndAlso
                         Not Directory.Exists(Path.Combine(bSrc3, "walk-src")) AndAlso
                         File.Exists(Path.Combine(bDst3, "walk-src", "one.bin")) AndAlso
                         File.Exists(Path.Combine(bDst3, "walk-src", "two.txt")) AndAlso
                         File.Exists(Path.Combine(bDst3, "walk-src", "sub", "three.bin")) AndAlso
                         Not Directory.EnumerateFileSystemEntries(stageRoot).Any() AndAlso
                         Not Directory.EnumerateFiles(bDst3, "*" & DeviceTransfer.PartSuffix, SearchOption.AllDirectories).Any()

            Check("devices:bridge-move-partial-both-legs",
                  l1Pass AndAlso l2Pass AndAlso r3Pass,
                  $"l1={l1Pass}({l1Transfer.Done}/{l1Transfer.Total} bd={l1Transfer.BytesDone}/{l1Transfer.BytesTotal}) l2={l2Pass}({l2Transfer.Done}/{l2Transfer.Total} bd={l2Transfer.BytesDone}/{l2ExpectedBytes}) r3={r3Pass}(srcDl={r3SrcDownloads} dstAtt={r3DstMidAttempts})")
        Finally
            DeviceTransfer.RetryDelay = savedRetryDelay
            CommanderTemp.RootOverride = savedTemp
            DeviceSessions.ResetForTest()
        End Try
    End Sub

    Private Function FindVisualChildByAutomationId(Of T As DependencyObject)(node As DependencyObject, automationId As String) As T
        If node Is Nothing Then Return Nothing
        If TypeOf node Is T AndAlso String.Equals(System.Windows.Automation.AutomationProperties.GetAutomationId(node), automationId, StringComparison.Ordinal) Then
            Return DirectCast(node, T)
        End If
        For Each child In LogicalTreeHelper.GetChildren(node)
            Dim dep = TryCast(child, DependencyObject)
            If dep Is Nothing Then Continue For
            Dim found = FindVisualChildByAutomationId(Of T)(dep, automationId)
            If found IsNot Nothing Then Return found
        Next
        Return Nothing
    End Function

    Private Sub CheckFailureReportAndRetry(root As String)
        ' 1. Summary formatting for 0, 1, and many failures (5 languages, house style, no copied-file wall).
        Dim okTransfer As New DeviceTransfer() With {.Done = 301, .Total = 301}
        okTransfer.Copied.Add("ok-01.bin")
        Dim zeroOk = CommanderWindow.DeviceSummary(okTransfer, CancellationToken.None, "en") Is Nothing

        Dim oneTransfer As New DeviceTransfer() With {.Done = 300, .Total = 301}
        For i = 1 To 50
            oneTransfer.Copied.Add($"ok-{i:00}.bin")
        Next
        Dim busyFail As New DeviceFailure(DeviceFailureKind.Busy, "busy") With {.Device = "W25"}
        oneTransfer.RecordFileFailure("файл 95 тест.bin", busyFail, "r-src", "файл 95 тест.bin", "r-dst", "файл 95 тест.bin", False, 1024)
        Dim oneEn = CommanderWindow.DeviceSummary(oneTransfer, CancellationToken.None, "en")
        Dim expectedOnePrefix = "300 of 301 files copied. 1 was not: файл 95 тест.bin ("
        Dim oneEnOk = oneEn IsNot Nothing AndAlso oneEn.StartsWith(expectedOnePrefix, StringComparison.Ordinal) AndAlso
                      oneEn.Contains(busyFail.Words("en")) AndAlso Not oneEn.Contains("ok-01.bin") AndAlso Not oneEn.Contains("ok-50.bin")
        Dim oneLangOk = True
        Dim oneLangDetail = ""
        For Each lang In SharedPrefs.Languages
            Dim s = CommanderWindow.DeviceSummary(oneTransfer, CancellationToken.None, lang)
            If String.IsNullOrWhiteSpace(s) OrElse Not s.Contains("300") OrElse Not s.Contains("301") OrElse
               Not s.Contains("файл 95 тест.bin") OrElse s.Contains("ok-01.bin") OrElse
               s.Contains("...") OrElse s.Contains(ChrW(&H2026)) OrElse s.Contains(ChrW(&H2013)) OrElse s.Contains(ChrW(&H2014)) Then
                oneLangOk = False
                oneLangDetail = $"{lang}:{s}"
                Exit For
            End If
        Next

        Dim threeTransfer As New DeviceTransfer() With {.Done = 7, .Total = 10}
        For i = 1 To 7
            threeTransfer.Copied.Add($"good-{i}.bin")
        Next
        For i = 1 To 3
            threeTransfer.RecordFileFailure($"bad-{i}.bin", New DeviceFailure(DeviceFailureKind.Denied, "refused"), "r-src", $"bad-{i}.bin", "r-dst", $"bad-{i}.bin", False, 512)
        Next
        Dim threeEn = CommanderWindow.DeviceSummary(threeTransfer, CancellationToken.None, "en")
        Dim threeOk = threeEn IsNot Nothing AndAlso threeEn.StartsWith("7 of 10 files copied. 3 were not:", StringComparison.Ordinal) AndAlso
                      threeEn.Contains("bad-1.bin") AndAlso threeEn.Contains("bad-2.bin") AndAlso threeEn.Contains("bad-3.bin") AndAlso
                      Not threeEn.Contains("good-1.bin") AndAlso Not threeEn.Contains(".. and")

        Dim sixTransfer As New DeviceTransfer() With {.Done = 4, .Total = 10}
        For i = 1 To 4
            sixTransfer.Copied.Add($"good-{i}.bin")
        Next
        For i = 1 To 6
            sixTransfer.RecordFileFailure($"miss-{i}.bin", New DeviceFailure(DeviceFailureKind.NoSpace, "disk full"), "r-src", $"miss-{i}.bin", "r-dst", $"miss-{i}.bin", False, 512)
        Next
        Dim sixEn = CommanderWindow.DeviceSummary(sixTransfer, CancellationToken.None, "en")
        Dim sixOk = sixEn IsNot Nothing AndAlso sixEn.StartsWith("4 of 10 files copied. 6 were not:", StringComparison.Ordinal) AndAlso
                    sixEn.Contains("miss-1.bin") AndAlso sixEn.Contains("miss-3.bin") AndAlso
                    sixEn.Contains(".. and 3 more") AndAlso Not sixEn.Contains("good-1.bin")

        Check("devices:failure-summary-zero-one-many",
              zeroOk AndAlso oneEnOk AndAlso oneLangOk AndAlso threeOk AndAlso sixOk,
              $"zero={zeroOk} oneEn={oneEnOk} oneLang={oneLangOk}({oneLangDetail}) three={threeOk} six={sixOk} | one='{oneEn}' | six='{sixEn}'")

        ' 2. InfoStrip actions and resizable failure-details window.
        Dim w As CommanderWindow = Nothing
        Dim uiIssues As New List(Of String)()
        Try
            Dim settingsDir = Path.Combine(root, "failure-ui-" & Guid.NewGuid().ToString("N").Substring(0, 8))
            Dim store As New SettingsStore(settingsDir, "SELFTEST-PC")
            w = New CommanderWindow(store)
            Dim retriedItems As List(Of DeviceTransferFailure) = Nothing
            w.RetryHandlerForTest = Sub(items) retriedItems = items
            Dim reportCalls = 0
            w.FailureReportHandlerForTest = Sub(tr, onRetry) reportCalls += 1

            ' Single failure: Try again visible, Show list collapsed; click hides strip and retries only the 1 file.
            w.ShowDeviceTransferProblem(w.ActiveHost, oneEn, oneTransfer, w.LeftHost, w.RightHost, DevicePlace.PathOf("r-dst"), False, "en")
            If w.ActiveHost.InfoStrip.Visibility <> Visibility.Visible Then uiIssues.Add("one-strip-hidden")
            If w.ActiveHost.InfoTone <> PanelInfoTone.Warning Then uiIssues.Add("one-tone")
            If w.ActiveHost.InfoAction.Visibility <> Visibility.Visible OrElse CStr(w.ActiveHost.InfoAction.Content) <> "Try again" Then uiIssues.Add("one-retry-btn")
            If w.ActiveHost.InfoSecondaryAction.Visibility <> Visibility.Collapsed Then uiIssues.Add("one-secondary-visible")
            w.ActiveHost.InfoAction.RaiseEvent(New RoutedEventArgs(Button.ClickEvent))
            If w.ActiveHost.InfoStrip.Visibility <> Visibility.Collapsed Then uiIssues.Add("one-strip-not-closed")
            If retriedItems Is Nothing OrElse retriedItems.Count <> 1 OrElse retriedItems(0).RelativePath <> "файл 95 тест.bin" Then uiIssues.Add("one-retry-items")

            ' Many failures: both Try again and Show list.. visible; dialog lists all 6 failures with no copied files or internal paths.
            retriedItems = Nothing
            w.ShowDeviceTransferProblem(w.ActiveHost, sixEn, sixTransfer, w.LeftHost, w.RightHost, DevicePlace.PathOf("r-dst"), False, "en")
            If w.ActiveHost.InfoAction.Visibility <> Visibility.Visible OrElse CStr(w.ActiveHost.InfoAction.Content) <> "Try again" Then uiIssues.Add("many-retry-btn")
            If w.ActiveHost.InfoSecondaryAction.Visibility <> Visibility.Visible OrElse CStr(w.ActiveHost.InfoSecondaryAction.Content) <> "Show list.." Then uiIssues.Add("many-list-btn")
            w.ActiveHost.InfoSecondaryAction.RaiseEvent(New RoutedEventArgs(Button.ClickEvent))
            If reportCalls <> 1 Then uiIssues.Add("many-report-call=" & reportCalls)

            Dim winRetries = 0
            Dim reportWin = DeviceFailureReportWindow.Build(w, sixTransfer, "en", AddressOf w.Role, Sub() winRetries += 1)
            If reportWin.ResizeMode <> ResizeMode.CanResizeWithGrip Then uiIssues.Add("win-not-resizable")
            Dim listBox = FindVisualChildByAutomationId(Of TextBox)(reportWin, "deviceFailure:list")
            Dim winRetryBtn = FindVisualChildByAutomationId(Of Button)(reportWin, "deviceFailure:retry")
            If listBox Is Nothing Then
                uiIssues.Add("win-no-list")
            Else
                For i = 1 To 6
                    If Not listBox.Text.Contains($"miss-{i}.bin") Then uiIssues.Add("win-missing-miss-" & i)
                Next
                If listBox.Text.Contains("good-1.bin") Then uiIssues.Add("win-has-copied")
                If listBox.Text.Contains("filedo.places", StringComparison.OrdinalIgnoreCase) Then uiIssues.Add("win-has-internal-path")
            End If
            If winRetryBtn Is Nothing Then
                uiIssues.Add("win-no-retry")
            Else
                winRetryBtn.RaiseEvent(New RoutedEventArgs(Button.ClickEvent))
                If winRetries <> 1 Then uiIssues.Add("win-retry-count=" & winRetries)
            End If
            reportWin.Close()
        Catch ex As Exception
            uiIssues.Add("exception:" & ex.Message)
        Finally
            If w IsNot Nothing Then
                w.RetryHandlerForTest = Nothing
                w.FailureReportHandlerForTest = Nothing
                w.Close()
            End If
        End Try
        Check("devices:failure-report-window-and-infostrip", uiIssues.Count = 0, String.Join("; ", uiIssues))

        ' 3. RetryFailures retries only the failed file(s) across local->remote, remote->local, and remote->remote.
        Dim rBase = Path.Combine(root, "devices-retry-only")
        Dim stageRoot = Path.Combine(rBase, "staging")
        Dim lrLocal = Path.Combine(rBase, "lr-local")
        Dim lrRemote = Path.Combine(rBase, "lr-remote")
        Dim rlRemote = Path.Combine(rBase, "rl-remote")
        Dim rlLocal = Path.Combine(rBase, "rl-local")
        Dim rrSrc = Path.Combine(rBase, "rr-src")
        Dim rrDst = Path.Combine(rBase, "rr-dst")
        For Each d In {stageRoot, Path.Combine(lrLocal, "sub"), lrRemote, Path.Combine(rlRemote, "sub"), rlLocal, Path.Combine(rrSrc, "walk-src", "sub"), rrDst}
            Directory.CreateDirectory(d)
        Next
        File.WriteAllText(Path.Combine(lrLocal, "a.txt"), "lr-a")
        File.WriteAllText(Path.Combine(lrLocal, "bad.txt"), "lr-bad")
        File.WriteAllText(Path.Combine(lrLocal, "sub", "c.txt"), "lr-c")
        File.WriteAllText(Path.Combine(rlRemote, "a.txt"), "rl-a")
        File.WriteAllText(Path.Combine(rlRemote, "bad.txt"), "rl-bad")
        File.WriteAllText(Path.Combine(rlRemote, "sub", "c.txt"), "rl-c")
        File.WriteAllText(Path.Combine(rrSrc, "walk-src", "one.txt"), "rr-1")
        File.WriteAllText(Path.Combine(rrSrc, "walk-src", "bad.txt"), "rr-bad")
        File.WriteAllText(Path.Combine(rrSrc, "walk-src", "sub", "three.txt"), "rr-3")

        Dim savedDelay = DeviceTransfer.RetryDelay
        Dim savedTemp = CommanderTemp.RootOverride
        DeviceTransfer.RetryDelay = Sub(attempt, ct) ct.ThrowIfCancellationRequested()
        CommanderTemp.RootOverride = stageRoot
        DeviceSessions.ResetForTest()
        DeviceSessions.EntryIdForTest = "entry-retry-only"
        DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {
            New DeviceFolder With {.ResourceId = "r-lr", .DeviceId = "d-lr", .DeviceName = "LR", .Name = "Share", .IsOnline = True},
            New DeviceFolder With {.ResourceId = "r-rl", .DeviceId = "d-rl", .DeviceName = "RL", .Name = "Share", .IsOnline = True},
            New DeviceFolder With {.ResourceId = "r-rr-s", .DeviceId = "d-s", .DeviceName = "SRC", .Name = "Share", .IsOnline = True},
            New DeviceFolder With {.ResourceId = "r-rr-d", .DeviceId = "d-d", .DeviceName = "DST", .Name = "Share", .IsOnline = True}})
        Try
            ' 3a. Local -> Remote
            Dim lrFail = True
            Dim lrRetryUploads = 0
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Return New FaultingDeviceClient(lrRemote) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   If Not lrFail Then lrRetryUploads += 1
                                                                   If lrFail AndAlso source.CanSeek AndAlso source.Length = CLng("lr-bad".Length) Then
                                                                       Throw New DeviceFailure(DeviceFailureKind.Denied, "refused")
                                                                   End If
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub}
                                           End Function
            Dim lrInit As New DeviceTransfer()
            Dim lrInitOk = lrInit.CopyIn({Path.Combine(lrLocal, "a.txt"), Path.Combine(lrLocal, "bad.txt"), Path.Combine(lrLocal, "sub")}, "r-lr", "", False, CancellationToken.None)
            lrFail = False
            DeviceSessions.Drop("r-lr")
            Dim lrRetry As New DeviceTransfer()
            Dim lrRetryOk = lrRetry.RetryFailures(lrInit.Failures, CancellationToken.None)
            Dim lrPass = Not lrInitOk AndAlso lrInit.Failures.Count = 1 AndAlso lrRetryOk AndAlso lrRetryUploads = 1 AndAlso
                         lrRetry.Done = 1 AndAlso lrRetry.Total = 1 AndAlso
                         CommanderWindow.DeviceSummary(lrRetry, CancellationToken.None, "en") Is Nothing AndAlso
                         File.ReadAllText(Path.Combine(lrRemote, "bad.txt")) = "lr-bad" AndAlso
                         Not File.Exists(Path.Combine(lrRemote, "a (2).txt")) AndAlso
                         Not File.Exists(Path.Combine(lrRemote, "sub", "c (2).txt"))

            ' 3b. Remote -> Local
            Dim rlFail = True
            Dim rlRetryDownloads = 0
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Return New FaultingDeviceClient(rlRemote) With {
                                                   .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                     If Not rlFail Then rlRetryDownloads += 1
                                                                     If rlFail AndAlso String.Equals(entry, "bad.txt", StringComparison.OrdinalIgnoreCase) Then
                                                                         Throw New DeviceFailure(DeviceFailureKind.Busy, "busy")
                                                                     End If
                                                                     c.Download(entry, target, progress, ct)
                                                                 End Sub}
                                           End Function
            Dim rlInit As New DeviceTransfer()
            Dim rlInitOk = rlInit.CopyOut("r-rl", "", {"a.txt", "bad.txt", "sub"}, rlLocal, False, CancellationToken.None)
            rlFail = False
            DeviceSessions.Drop("r-rl")
            Dim rlRetry As New DeviceTransfer()
            Dim rlRetryOk = rlRetry.RetryFailures(rlInit.Failures, CancellationToken.None)
            Dim rlPass = Not rlInitOk AndAlso rlInit.Failures.Count = 1 AndAlso rlRetryOk AndAlso rlRetryDownloads = 1 AndAlso
                         rlRetry.Done = 1 AndAlso rlRetry.Total = 1 AndAlso
                         CommanderWindow.DeviceSummary(rlRetry, CancellationToken.None, "en") Is Nothing AndAlso
                         File.ReadAllText(Path.Combine(rlLocal, "bad.txt")) = "rl-bad" AndAlso
                         Not File.Exists(Path.Combine(rlLocal, "a (2).txt")) AndAlso
                         Not File.Exists(Path.Combine(rlLocal, "sub", "c (2).txt"))

            ' 3c. Remote -> Remote
            Dim rrFail = True
            Dim rrRetryDownloads = 0
            Dim rrRetryUploads = 0
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-rr-s" Then
                                                   Return New FaultingDeviceClient(rrSrc) With {
                                                       .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                         If Not rrFail Then rrRetryDownloads += 1
                                                                         c.Download(entry, target, progress, ct)
                                                                     End Sub}
                                               End If
                                               Return New FaultingDeviceClient(rrDst) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   If Not rrFail Then rrRetryUploads += 1
                                                                   If rrFail AndAlso source.CanSeek AndAlso source.Length = CLng("rr-bad".Length) Then
                                                                       Throw New DeviceFailure(DeviceFailureKind.NoSpace, "disk full")
                                                                   End If
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub}
                                           End Function
            Dim rrInit As New DeviceTransfer()
            Dim rrInitOk = DeviceBridge.Copy(DevicePlace.PathOf("r-rr-s"), DevicePlace.PathOf("r-rr-d"), {"walk-src"}, False, Nothing, rrInit, CancellationToken.None)
            rrFail = False
            DeviceSessions.Drop("r-rr-s") : DeviceSessions.Drop("r-rr-d")
            Dim rrRetry As New DeviceTransfer()
            Dim rrRetryOk = rrRetry.RetryFailures(rrInit.Failures, CancellationToken.None)
            Dim rrPass = Not rrInitOk AndAlso rrInit.Failures.Count = 1 AndAlso rrRetryOk AndAlso
                         rrRetryDownloads = 1 AndAlso rrRetryUploads = 1 AndAlso
                         rrRetry.Done = 1 AndAlso rrRetry.Total = 1 AndAlso
                         CommanderWindow.DeviceSummary(rrRetry, CancellationToken.None, "en") Is Nothing AndAlso
                         File.ReadAllText(Path.Combine(rrDst, "walk-src", "bad.txt")) = "rr-bad" AndAlso
                         Not File.Exists(Path.Combine(rrDst, "walk-src", "one (2).txt")) AndAlso
                         Not File.Exists(Path.Combine(rrDst, "walk-src", "sub", "three (2).txt")) AndAlso
                         Not Directory.EnumerateFileSystemEntries(stageRoot).Any()

            Check("devices:retry-failed-only-all-directions",
                  lrPass AndAlso rlPass AndAlso rrPass,
                  $"lr={lrPass}(up={lrRetryUploads}) rl={rlPass}(dl={rlRetryDownloads}) rr={rrPass}(dl={rrRetryDownloads},up={rrRetryUploads})")
        Finally
            DeviceTransfer.RetryDelay = savedDelay
            CommanderTemp.RootOverride = savedTemp
            DeviceSessions.ResetForTest()
        End Try
    End Sub

    Private Sub CollectWindowTexts(node As Object, found As List(Of String), seen As HashSet(Of Object))
        If node Is Nothing Then Return
        If Not TypeOf node Is String AndAlso Not seen.Add(node) Then Return
        Dim win = TryCast(node, Window)
        If win IsNot Nothing Then
            If Not String.IsNullOrEmpty(win.Title) Then found.Add(win.Title)
            CollectWindowTexts(win.Content, found, seen)
            Return
        End If
        Dim tb = TryCast(node, TextBlock)
        If tb IsNot Nothing Then
            If Not String.IsNullOrEmpty(tb.Text) Then found.Add(tb.Text)
        End If
        Dim box = TryCast(node, TextBox)
        If box IsNot Nothing Then
            If Not String.IsNullOrEmpty(box.Text) Then found.Add(box.Text)
        End If
        Dim cc = TryCast(node, ContentControl)
        If cc IsNot Nothing Then
            If TypeOf cc.Content Is String Then
                found.Add(CStr(cc.Content))
            ElseIf cc.Content IsNot Nothing Then
                CollectWindowTexts(cc.Content, found, seen)
            End If
        End If
        Dim ic = TryCast(node, ItemsControl)
        If ic IsNot Nothing Then
            Dim src = If(ic.ItemsSource, CType(ic.Items, IEnumerable))
            If src IsNot Nothing Then
                For Each item In src
                    If item Is Nothing Then Continue For
                    Dim s = item.ToString()
                    If Not String.IsNullOrEmpty(s) Then found.Add(s)
                    If TypeOf item Is DependencyObject Then CollectWindowTexts(item, found, seen)
                Next
            End If
        End If
        Dim dep = TryCast(node, DependencyObject)
        If dep IsNot Nothing Then
            Dim autoName = System.Windows.Automation.AutomationProperties.GetName(dep)
            If Not String.IsNullOrEmpty(autoName) Then found.Add(autoName)
            For Each child In LogicalTreeHelper.GetChildren(dep)
                CollectWindowTexts(child, found, seen)
            Next
        End If
    End Sub

    Friend Function VerifyRemoteDialogs(ByRef detail As String) As Boolean
        detail = ""
        Dim prevFolders = DeviceSessions.Folders()
        Dim prevEntry = DeviceSessions.EntryIdForTest
        Dim prevClient = DeviceSessions.ClientForTest
        DeviceSessions.ResetForTest()
        LinkedDevices.ResetForTest()
        LinkedDevices.LocalMachineNameForTest = "SELFTEST-PC"
        DeviceSessions.EntryIdForTest = "entry-dlg"
        DeviceSessions.ClientForTest = Function(f, pin) Nothing
        DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {
            New DeviceFolder With {.ResourceId = "zXhWuUwsVi91GSwlst_i1A", .DeviceId = "d-w25", .DeviceName = "W25", .Name = "C:"},
            New DeviceFolder With {.ResourceId = "r-d", .DeviceId = "d-w25", .DeviceName = "W25", .Name = "D:"},
            New DeviceFolder With {.ResourceId = "r-m1", .DeviceId = "d-m1", .DeviceName = "MARK", .Name = "C:"},
            New DeviceFolder With {.ResourceId = "r-m2", .DeviceId = "d-m2", .DeviceName = "MARK", .Name = "C:"}})
        LinkedDevices.Take("entry-dlg", {
            New ExchangeCircleDeviceInfo With {.DeviceId = "d-w25", .Name = "W25", .Product = "fms-windows", .Presence = "online"},
            New ExchangeCircleDeviceInfo With {.DeviceId = "d-m1", .Name = "MARK", .Product = "fms-windows", .Presence = "online"},
            New ExchangeCircleDeviceInfo With {.DeviceId = "d-m2", .Name = "MARK", .Product = "cyrflip-windows", .Presence = "online"}},
            {"d-w25", "d-m1", "d-m2"})
        Try
            Dim remote = DevicePlace.PathOf("zXhWuUwsVi91GSwlst_i1A", "Downloads")
            Dim expectedDisplay = "W25 > C > Downloads"
            Dim shownRemote = DevicePlace.DisplayPath(remote, "en")
            If shownRemote <> expectedDisplay Then
                detail = $"DisplayPath mismatch: got '{shownRemote}', expected '{expectedDisplay}'"
                Return False
            End If
            Dim shownList = DevicePlace.DisplayPath(DevicePlace.ListPath("d-w25"), "en")
            If shownList <> "W25" Then
                detail = $"ListPath DisplayPath mismatch: got '{shownList}'"
                Return False
            End If
            Dim addonShown = DevicePlace.DisplayPath(AddonPlace.PathOf("phone", "Pixel/DCIM"), "en")
            Dim netShown = DevicePlace.DisplayPath(NetworkDevices.Root & "\group\host", "en")
            Dim unknownShown = DevicePlace.DisplayPath(DevicePlace.PathOf("unknown-id-999", "sub"), "en")
            If addonShown.Contains("filedo.places", StringComparison.OrdinalIgnoreCase) OrElse
               netShown.Contains("filedo.places", StringComparison.OrdinalIgnoreCase) OrElse
               unknownShown.Contains("filedo.places", StringComparison.OrdinalIgnoreCase) OrElse
               unknownShown.Contains("unknown-id-999", StringComparison.OrdinalIgnoreCase) Then
                detail = $"Internal leak in non-standard DisplayPath: addon='{addonShown}' net='{netShown}' unknown='{unknownShown}'"
                Return False
            End If
            Dim cap = DevicePlace.Caption(DevicePlace.PathOf("r-m1", "mp3"))
            If cap <> "MARK (FMS Share) \ C: \ mp3" Then
                detail = $"Caption compatibility broken: got '{cap}'"
                Return False
            End If

            ' Round-trip parsing checks.
            Dim parsed As String = Nothing
            If Not DevicePlace.TryParseDisplay("W25 > C > Downloads", parsed, "en") OrElse parsed <> remote Then
                detail = $"TryParseDisplay failed for 'W25 > C > Downloads': got '{parsed}'"
                Return False
            End If
            If Not DevicePlace.TryParseDisplay("W25 > C > Downloads > 2026", parsed, "en") OrElse parsed <> DevicePlace.PathOf("zXhWuUwsVi91GSwlst_i1A", "Downloads/2026") Then
                detail = $"TryParseDisplay failed for nested folder: got '{parsed}'"
                Return False
            End If
            If Not DevicePlace.TryParseDisplay("W25 > C: > Downloads", parsed, "en") OrElse parsed <> remote Then
                detail = $"TryParseDisplay failed for colon drive: got '{parsed}'"
                Return False
            End If
            If Not DevicePlace.TryParseDisplay("W25 \ C: \ Downloads", parsed, "en") OrElse parsed <> remote Then
                detail = $"TryParseDisplay failed for backslash caption: got '{parsed}'"
                Return False
            End If
            If Not DevicePlace.TryParseDisplay("W25 > D", parsed, "en") OrElse parsed <> DevicePlace.PathOf("r-d") Then
                detail = $"TryParseDisplay failed for 'W25 > D': got '{parsed}'"
                Return False
            End If
            If Not DevicePlace.TryParseDisplay("MARK (FMS Share) > C > Photos", parsed, "en") OrElse parsed <> DevicePlace.PathOf("r-m1", "Photos") Then
                detail = $"TryParseDisplay failed for disambiguated device: got '{parsed}'"
                Return False
            End If
            Dim unknownRaw = DevicePlace.PathOf("unlisted-id", "Box")
            If DevicePlace.ResolveDestination("C:\local", DevicePlace.DisplayPath(unknownRaw, "en"), unknownRaw, "en") <> unknownRaw Then
                detail = "ResolveDestination did not preserve unknown initialInternal"
                Return False
            End If
            If DevicePlace.ResolveDestination("C:\local", "W25 > C > ..\secret", Nothing, "en") IsNot Nothing Then
                detail = "ResolveDestination allowed traversal"
                Return False
            End If
            If DevicePlace.ResolveDestination("C:\local", "NOPE > C > Downloads", Nothing, "en") IsNot Nothing Then
                detail = "ResolveDestination accepted unknown '>' device"
                Return False
            End If
            If DevicePlace.ResolveDestination("C:\local", "sub", Nothing, "en") <> "C:\local\sub" Then
                detail = "ResolveDestination broke local relative path"
                Return False
            End If

            ' Logical-tree sweep over all dialogs (never shown).
            Dim role As Func(Of String, Brush) = Function(name) Brushes.Black
            Dim destInput As TextBox = Nothing
            Dim textLine As TextBox = Nothing
            Dim readClashes As Func(Of List(Of ClashItem)) = Nothing
            Dim keptRecord As New RunRecord() With {.Clashes = New List(Of String) From {remote & "\file.txt"}, .ClashCount = 1, .ClashesComplete = True}

            Dim dialogs = New Dictionary(Of String, Window) From {
                {"Copy", CopyMovePrompt.Build(Nothing, "Copy", "Copy walk-src to:", remote, True, CopyWay.Smart, New List(Of String)(), "en", role, Nothing, destInput)},
                {"Move", CopyMovePrompt.Build(Nothing, "Move", "Move walk-src to:", remote, False, CopyWay.Smart, New List(Of String)(), "en", role, Nothing, destInput)},
                {"Delete", ConfirmPrompt.Build(Nothing, "Delete", remote & Environment.NewLine & "Delete walk-src?", "Delete", "en", role)},
                {"Rename", TextPrompt.Build(Nothing, "Rename", remote & Environment.NewLine & "New name for a.txt:", "a.txt", "OK", "en", role, -1, "", Nothing, textLine)},
                {"NewFolder", TextPrompt.Build(Nothing, "New folder", remote & Environment.NewLine & "Name:", "", "Create", "en", role, -1, "", Nothing, textLine)},
                {"Conflict", ClashListWindow.Build(Nothing, New List(Of String) From {remote & "\a.txt"}, "en", role, readClashes, ClashDecision.Skip, remote)},
                {"KeptList", KeptListWindow.Build(Nothing, keptRecord, "en", role)},
                {"Archive", ArchivePrompt.Build(Nothing, "Unpack", "Unpack a.zip to " & remote, remote, True, New List(Of String)(), "en", role, True, False, Nothing)},
                {"ArchivePack", ArchivePackDialog.Build(Nothing, "a.txt", remote & "\a.zip", False, New List(Of String)(), "en", role, False).Window},
                {"Close", ClosePrompt.Build(Nothing, "Close", "Copying to " & remote, "en", role, Nothing)}
            }
            Dim needDisplay = {"Copy", "Move", "Delete", "Rename", "NewFolder", "Conflict", "KeptList", "Archive", "ArchivePack", "Close"}
            For Each pair In dialogs
                Dim texts As New List(Of String)()
                CollectWindowTexts(pair.Value, texts, New HashSet(Of Object)())
                Dim leak = texts.FirstOrDefault(Function(s) s.IndexOf("filedo.places", StringComparison.OrdinalIgnoreCase) >= 0)
                If leak IsNot Nothing Then
                    detail = $"Dialog '{pair.Key}' leaked internal address: '{leak}'"
                    Return False
                End If
                If needDisplay.Contains(pair.Key) AndAlso Not texts.Any(Function(s) s.Contains(expectedDisplay, StringComparison.Ordinal)) Then
                    detail = $"Dialog '{pair.Key}' missing '{expectedDisplay}'"
                    Return False
                End If
            Next
            Dim clashItems = readClashes()
            If clashItems.Count <> 1 OrElse clashItems(0).Item <> remote & "\a.txt" Then
                detail = "ClashListWindow did not preserve raw internal Item path"
                Return False
            End If

            ' Result and undo formatting checks.
            Dim doneMsg = DevicePlace.SanitizeText("Done - Copy walk-src to " & remote, "en")
            Dim failMsg = DevicePlace.SanitizeText("Not finished - Copy walk-src to " & remote & ": denied", "en")
            Dim undoRec As New RunRecord() With {.Kind = RunKind.Copy, .Items = 1, .FirstItem = "walk-src", .Destination = remote}
            Dim undoText = ClashPlanner.FormatUndoText(Nothing, undoRec, "en")
            For Each pair In {Tuple.Create("done", doneMsg), Tuple.Create("fail", failMsg), Tuple.Create("undo", undoText)}
                If pair.Item2.IndexOf("filedo.places", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
                   Not pair.Item2.Contains(expectedDisplay, StringComparison.Ordinal) Then
                    detail = $"Message '{pair.Item1}' invalid: '{pair.Item2}'"
                    Return False
                End If
            Next
            detail = $"dialogs={dialogs.Count} ok"
            Return True
        Finally
            LinkedDevices.ResetForTest()
            DeviceSessions.ResetForTest()
            DeviceSessions.EntryIdForTest = prevEntry
            DeviceSessions.ClientForTest = prevClient
            DeviceSessions.SetFoldersForTest(prevFolders)
        End Try
    End Function

    ' FILEDO-1904: drive bar buttons expose leaf UIA Button peers with localized names, SelectionItem state,
    ' Invoke (opening a linked computer and a local drive without a mouse), and keyboard part-walk stepping.
    Friend Sub CheckDriveBarUia(root As String)
        Dim prevEntry = DeviceSessions.EntryIdForTest
        Dim prevClient = DeviceSessions.ClientForTest
        DeviceSessions.ResetForTest()
        LinkedDevices.ResetForTest()
        LinkedDevices.LocalMachineNameForTest = "SELFTEST-PC"
        Dim w As CommanderWindow = Nothing
        Dim issues As New List(Of String)()
        Try
            DeviceSessions.EntryIdForTest = "entry-uia"
            DeviceSessions.ClientForTest = Function(f, pin) Nothing
            DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {
                New DeviceFolder With {.ResourceId = "r-sz-c", .DeviceId = "d-szamedia", .DeviceName = "SZAMEDIA", .Name = "C:"},
                New DeviceFolder With {.ResourceId = "r-sz-d", .DeviceId = "d-szamedia", .DeviceName = "SZAMEDIA", .Name = "D:"},
                New DeviceFolder With {.ResourceId = "r-tab-p", .DeviceId = "d-tab", .DeviceName = "Galaxy Tab", .Name = "Photos"}})
            Dim szDevice As New ExchangeCircleDeviceInfo With {.DeviceId = "d-szamedia", .Name = "SZAMEDIA", .Product = "fms-windows", .Presence = "online"}
            Dim tabDevice As New ExchangeCircleDeviceInfo With {.DeviceId = "d-tab", .Name = "Galaxy Tab", .Product = "fms-android", .Presence = "online"}
            LinkedDevices.Take("entry-uia", {szDevice, tabDevice}, {"d-szamedia", "d-tab"})

            Dim settingsDir = Path.Combine(root, "drive-bar-uia-" & Guid.NewGuid().ToString("N").Substring(0, 8))
            Dim store As New SettingsStore(settingsDir, "SELFTEST-PC")
            w = New CommanderWindow(store)
            w.LeftHost.View.ReadFunc = Function(folder, ct)
                                           If DevicePlace.IsListPath(folder) Then Return FolderReader.Read(folder, ct)
                                           Return New FolderReader.Result(folder, New List(Of PanelItem) From {PanelItem.Parent()}, 0, TimeSpan.Zero)
                                       End Function
            w.LeftHost.View.Folder = "C:\work"
            Dim drives As New List(Of DriveEntry) From {
                New DriveEntry("C:\", DriveType.Fixed) With {.Ready = True, .Label = "System"},
                New DriveEntry("D:\", DriveType.Fixed) With {.Ready = True, .Label = "Data"},
                New DriveEntry(AddonPlace.PathOf(PhoneAddon.AddonId, "Pixel"), DriveType.Unknown) With {.Ready = True, .Caption = "Pixel", .KindText = "phone.drive"}
            }
            w.LeftHost.SetDrives(drives)

            ' 1. Localized names in all five UI languages and no missing text keys.
            If PanelTexts.Missing().Count > 0 Then issues.Add("panel-texts-missing")
            If ExchangeTexts.Missing().Count > 0 Then issues.Add("exchange-texts-missing")
            If PanelHost.DriveButtonName(drives(0), "en") <> "Drive C" Then issues.Add("en-drive-name=" & PanelHost.DriveButtonName(drives(0), "en"))
            If PanelHost.DriveButtonName(drives(2), "en") <> "Phone Pixel" Then issues.Add("en-phone-name=" & PanelHost.DriveButtonName(drives(2), "en"))
            If CommanderWindow.LinkedButtonName(szDevice, "SZAMEDIA", "en") <> "Computer SZAMEDIA" Then issues.Add("en-pc-name=" & CommanderWindow.LinkedButtonName(szDevice, "SZAMEDIA", "en"))
            If CommanderWindow.LinkedButtonName(tabDevice, "Galaxy Tab", "en") <> "Device Galaxy Tab" Then issues.Add("en-tab-name=" & CommanderWindow.LinkedButtonName(tabDevice, "Galaxy Tab", "en"))
            For Each lang In SharedPrefs.Languages
                Dim dn = PanelHost.DriveButtonName(drives(0), lang)
                Dim pn = PanelHost.DriveButtonName(drives(2), lang)
                Dim cn = CommanderWindow.LinkedButtonName(szDevice, "SZAMEDIA", lang)
                Dim tn = CommanderWindow.LinkedButtonName(tabDevice, "Galaxy Tab", lang)
                If String.IsNullOrWhiteSpace(dn) OrElse dn.Contains("drive.", StringComparison.Ordinal) Then issues.Add(lang & ":drive-name")
                If String.IsNullOrWhiteSpace(pn) OrElse pn.Contains("drive.", StringComparison.Ordinal) Then issues.Add(lang & ":phone-name")
                If String.IsNullOrWhiteSpace(cn) OrElse cn.Contains("exch.", StringComparison.Ordinal) Then issues.Add(lang & ":pc-name")
                If String.IsNullOrWhiteSpace(tn) OrElse tn.Contains("exch.", StringComparison.Ordinal) Then issues.Add(lang & ":tab-name")
            Next

            ' 2. UIA peers on every button in the per-panel drive bar.
            Dim btns = w.LeftHost.DriveButtons.Children.OfType(Of Button)().ToList()
            Dim peers = btns.Select(Function(b) Tuple.Create(b, System.Windows.Automation.Peers.UIElementAutomationPeer.CreatePeerForElement(b))).ToList()
            Dim findPeer = Function(name As String) peers.FirstOrDefault(Function(p) String.Equals(p.Item2?.GetName(), name, StringComparison.Ordinal))?.Item2
            If btns.Count < 6 Then issues.Add("btn-count=" & btns.Count)
            For Each pair In peers
                Dim p = pair.Item2
                If p Is Nothing Then
                    issues.Add("null-peer")
                    Continue For
                End If
                If p.GetAutomationControlType() <> System.Windows.Automation.Peers.AutomationControlType.Button Then issues.Add("not-button:" & p.GetName())
                If p.GetChildren() IsNot Nothing AndAlso p.GetChildren().Count > 0 Then issues.Add("not-leaf:" & p.GetName())
                If Not p.IsKeyboardFocusable() Then issues.Add("not-focusable:" & p.GetName())
                If TryCast(p.GetPattern(System.Windows.Automation.Peers.PatternInterface.Invoke), System.Windows.Automation.Provider.IInvokeProvider) Is Nothing Then
                    issues.Add("no-invoke:" & p.GetName())
                End If
                Dim pBtn = TryCast(pair.Item1, PanelDriveButton)
                Dim sel = TryCast(p.GetPattern(System.Windows.Automation.Peers.PatternInterface.SelectionItem), System.Windows.Automation.Provider.ISelectionItemProvider)
                If pBtn IsNot Nothing AndAlso pBtn.IsSelectable Then
                    If sel Is Nothing Then issues.Add("no-selection:" & p.GetName())
                ElseIf pBtn IsNot Nothing AndAlso Not pBtn.IsSelectable Then
                    If sel IsNot Nothing Then issues.Add("unexpected-selection:" & p.GetName())
                End If
            Next

            Dim cPeer = findPeer("Drive C")
            Dim dPeer = findPeer("Drive D")
            Dim szPeer = findPeer("Computer SZAMEDIA")
            Dim tabPeer = findPeer("Device Galaxy Tab")
            Dim devPeer = findPeer(ExchangeTexts.T("exch.devices", "en"))
            If cPeer Is Nothing OrElse dPeer Is Nothing OrElse szPeer Is Nothing OrElse tabPeer Is Nothing OrElse devPeer Is Nothing Then
                issues.Add("missing-named-peers")
            Else
                Dim isSel = Function(p As System.Windows.Automation.Peers.AutomationPeer) DirectCast(p.GetPattern(System.Windows.Automation.Peers.PatternInterface.SelectionItem), System.Windows.Automation.Provider.ISelectionItemProvider).IsSelected
                Dim pumpUntil = Sub(pred As Func(Of Boolean))
                                    Dim sw = Diagnostics.Stopwatch.StartNew()
                                    While Not pred() AndAlso sw.ElapsedMilliseconds < 3000
                                        Dim frame As New System.Windows.Threading.DispatcherFrame()
                                        System.Windows.Threading.Dispatcher.CurrentDispatcher.BeginInvoke(
                                            System.Windows.Threading.DispatcherPriority.Background, Sub() frame.Continue = False)
                                        System.Windows.Threading.Dispatcher.PushFrame(frame)
                                        Thread.Sleep(10)
                                    End While
                                End Sub

                ' 3. Initial selection state.
                If Not isSel(cPeer) OrElse isSel(dPeer) OrElse isSel(szPeer) OrElse isSel(tabPeer) Then
                    issues.Add($"init-sel:C={isSel(cPeer)},D={isSel(dPeer)},SZ={isSel(szPeer)},Tab={isSel(tabPeer)}")
                End If

                ' 4. Invoke "Computer SZAMEDIA" without a mouse.
                DirectCast(szPeer.GetPattern(System.Windows.Automation.Peers.PatternInterface.Invoke), System.Windows.Automation.Provider.IInvokeProvider).Invoke()
                pumpUntil(Function() String.Equals(DevicePlace.DeviceIdOf(w.LeftHost.View.Folder), "d-szamedia", StringComparison.Ordinal))
                If Not String.Equals(DevicePlace.DeviceIdOf(w.LeftHost.View.Folder), "d-szamedia", StringComparison.Ordinal) OrElse
                   Not isSel(szPeer) OrElse isSel(cPeer) Then
                    issues.Add($"invoke-sz:folder={w.LeftHost.View.Folder},SZ={isSel(szPeer)},C={isSel(cPeer)}")
                End If

                ' 5. Invoke "Drive D" without a mouse.
                DirectCast(dPeer.GetPattern(System.Windows.Automation.Peers.PatternInterface.Invoke), System.Windows.Automation.Provider.IInvokeProvider).Invoke()
                pumpUntil(Function() String.Equals(w.LeftHost.View.Folder, "D:\", StringComparison.OrdinalIgnoreCase))
                If Not String.Equals(w.LeftHost.View.Folder, "D:\", StringComparison.OrdinalIgnoreCase) OrElse
                   Not isSel(dPeer) OrElse isSel(szPeer) Then
                    issues.Add($"invoke-d:folder={w.LeftHost.View.Folder},D={isSel(dPeer)},SZ={isSel(szPeer)}")
                End If

                ' 6. SelectionItem.Select() on "Drive C".
                DirectCast(cPeer.GetPattern(System.Windows.Automation.Peers.PatternInterface.SelectionItem), System.Windows.Automation.Provider.ISelectionItemProvider).Select()
                pumpUntil(Function() String.Equals(w.LeftHost.View.Folder, "C:\", StringComparison.OrdinalIgnoreCase))
                If Not String.Equals(w.LeftHost.View.Folder, "C:\", StringComparison.OrdinalIgnoreCase) OrElse
                   Not isSel(cPeer) OrElse isSel(dPeer) Then
                    issues.Add($"select-c:folder={w.LeftHost.View.Folder},C={isSel(cPeer)},D={isSel(dPeer)}")
                End If

                ' 7. Shared drive bar peers and Invoke.
                w.SetLookText(LookOptions.DriveBarSetting, "shared")
                w.SetSharedDrives(drives.Take(2).ToList())
                Dim sharedBtns = w.SharedDriveBar.Children.OfType(Of Button)().ToList()
                Dim sharedPeers = sharedBtns.Select(Function(b) System.Windows.Automation.Peers.UIElementAutomationPeer.CreatePeerForElement(b)).ToList()
                Dim sharedC = sharedPeers.FirstOrDefault(Function(p) p?.GetName() = "Drive C")
                Dim sharedD = sharedPeers.FirstOrDefault(Function(p) p?.GetName() = "Drive D")
                If sharedC Is Nothing OrElse sharedD Is Nothing OrElse Not isSel(sharedC) OrElse isSel(sharedD) Then
                    issues.Add("shared-bar-init")
                Else
                    If (sharedC.GetChildren() IsNot Nothing AndAlso sharedC.GetChildren().Count > 0) OrElse Not sharedC.IsKeyboardFocusable() Then
                        issues.Add("shared-bar-peer-shape")
                    End If
                    DirectCast(sharedD.GetPattern(System.Windows.Automation.Peers.PatternInterface.Invoke), System.Windows.Automation.Provider.IInvokeProvider).Invoke()
                    pumpUntil(Function() String.Equals(w.LeftHost.View.Folder, "D:\", StringComparison.OrdinalIgnoreCase))
                    If Not String.Equals(w.LeftHost.View.Folder, "D:\", StringComparison.OrdinalIgnoreCase) OrElse
                       Not isSel(sharedD) OrElse isSel(sharedC) Then
                        issues.Add($"shared-invoke-d:folder={w.LeftHost.View.Folder},D={isSel(sharedD)},C={isSel(sharedC)}")
                    End If
                End If

                ' 8. Keyboard part availability, stepping across every button, and Esc return.
                Dim availShared = w.PartAvailable(CommanderWindow.WindowPart.Drives)
                w.SetLookText(LookOptions.DriveBarSetting, "none")
                Dim availNone = w.PartAvailable(CommanderWindow.WindowPart.Drives)
                w.SetLookText(LookOptions.DriveBarSetting, "panel")
                Dim availPanel = w.PartAvailable(CommanderWindow.WindowPart.Drives)
                If Not availShared OrElse availNone OrElse Not availPanel Then
                    issues.Add($"part-avail:shared={availShared},none={availNone},panel={availPanel}")
                End If
                Dim navButtons = CommanderWindow.DriveBarButtonsOf(w.ActiveDriveBar())
                If navButtons.Count <> btns.Count Then
                    issues.Add("nav-count-mismatch")
                Else
                    Dim steppedRight = CommanderWindow.StepDriveBarButton(navButtons, navButtons(0), Key.Right)
                    Dim steppedLeftWrap = CommanderWindow.StepDriveBarButton(navButtons, navButtons(0), Key.Left)
                    Dim steppedRightWrap = CommanderWindow.StepDriveBarButton(navButtons, navButtons(navButtons.Count - 1), Key.Right)
                    Dim steppedHome = CommanderWindow.StepDriveBarButton(navButtons, navButtons(navButtons.Count - 1), Key.Home)
                    Dim steppedEnd = CommanderWindow.StepDriveBarButton(navButtons, navButtons(0), Key.End)
                    If steppedRight IsNot navButtons(1) OrElse
                       steppedLeftWrap IsNot navButtons(navButtons.Count - 1) OrElse
                       steppedRightWrap IsNot navButtons(0) OrElse
                       steppedHome IsNot navButtons(0) OrElse
                       steppedEnd IsNot navButtons(navButtons.Count - 1) Then
                        issues.Add("step-keys")
                    End If
                End If
                w.LastFocusedHost = Nothing
                If Not w.DriveBarKey(Key.Escape, ModifierKeys.None) OrElse w.LastFocusedHost IsNot w.ActiveHost Then
                    issues.Add("esc-return")
                End If
            End If
        Catch ex As Exception
            issues.Add("exception:" & ex.Message)
        Finally
            w?.Close()
            LinkedDevices.ResetForTest()
            DeviceSessions.ResetForTest()
            DeviceSessions.EntryIdForTest = prevEntry
            DeviceSessions.ClientForTest = prevClient
        End Try
        Check("drives:uia-invoke-and-keyboard", issues.Count = 0, String.Join("; ", issues))
    End Sub

    Friend Sub CheckLinkedDeviceConnect(root As String)
        Dim prevEntry = DeviceSessions.EntryIdForTest
        Dim prevClient = DeviceSessions.ClientForTest
        DeviceSessions.ResetForTest()
        LinkedDevices.ResetForTest()
        LinkedDevices.LocalMachineNameForTest = "SELFTEST-PC"
        Dim w As CommanderWindow = Nothing
        Dim issues As New List(Of String)()
        Try
            ' 1. Five-language exch.connecting / exch.connecting.esc strings and house style.
            For Each key In {"exch.connecting", "exch.connecting.esc"}
                For Each lang In SharedPrefs.Languages
                    Dim txt = ExchangeTexts.T(key, lang)
                    If String.IsNullOrWhiteSpace(txt) OrElse txt = key OrElse
                       txt.Contains("...") OrElse txt.Contains(ChrW(&H2026)) OrElse txt.Contains(ChrW(&H2014)) Then
                        issues.Add($"text:{lang}:{key}")
                    End If
                Next
            Next
            If Not ExchangeTexts.T("exch.connecting", "en").Contains("{0}") Then issues.Add("connecting-placeholder")

            DeviceSessions.EntryIdForTest = "entry-conn"
            Dim multiFolders As New List(Of DeviceFolder) From {
                New DeviceFolder With {.ResourceId = "r-sz-c", .DeviceId = "d-szamedia", .DeviceName = "SZAMEDIA", .Name = "C:"},
                New DeviceFolder With {.ResourceId = "r-sz-d", .DeviceId = "d-szamedia", .DeviceName = "SZAMEDIA", .Name = "D:"}}
            Dim singleFolders As New List(Of DeviceFolder) From {
                New DeviceFolder With {.ResourceId = "r-one", .DeviceId = "d-one", .DeviceName = "ONEPC", .Name = "Files"}}
            DeviceSessions.SetFoldersForTest(multiFolders)
            DeviceSessions.ClientForTest = Function(f, pin) Nothing
            Dim szDevice As New ExchangeCircleDeviceInfo With {.DeviceId = "d-szamedia", .Name = "SZAMEDIA", .Product = "fms-windows", .Presence = "online"}
            Dim oneDevice As New ExchangeCircleDeviceInfo With {.DeviceId = "d-one", .Name = "ONEPC", .Product = "fms-windows", .Presence = "online"}
            LinkedDevices.LocalMachineNameForTest = "SELFTEST-PC"
            LinkedDevices.Take("entry-conn", {szDevice, oneDevice}, {"d-szamedia", "d-one"})

            Dim settingsDir = Path.Combine(root, "linked-connect-" & Guid.NewGuid().ToString("N").Substring(0, 8))
            Dim store As New SettingsStore(settingsDir, "SELFTEST-PC")
            w = New CommanderWindow(store)
            w.LeftHost.View.Folder = "C:\work"
            Dim drives As New List(Of DriveEntry) From {
                New DriveEntry("C:\", DriveType.Fixed) With {.Ready = True, .Label = "System"},
                New DriveEntry("D:\", DriveType.Fixed) With {.Ready = True, .Label = "Data"}}
            w.LeftHost.SetDrives(drives)
            w.SetActive(False)

            Dim pumpUntil = Sub(pred As Func(Of Boolean), limitMs As Integer)
                                Dim sw = Diagnostics.Stopwatch.StartNew()
                                While Not pred() AndAlso sw.ElapsedMilliseconds < limitMs
                                    Dim frame As New System.Windows.Threading.DispatcherFrame()
                                    System.Windows.Threading.Dispatcher.CurrentDispatcher.BeginInvoke(
                                        System.Windows.Threading.DispatcherPriority.Background, Sub() frame.Continue = False)
                                    System.Windows.Threading.Dispatcher.PushFrame(frame)
                                    Thread.Sleep(5)
                                End While
                            End Sub

            Dim getBtn = Function(deviceId As String) w.LeftHost.DriveButtons.Children.OfType(Of PanelDriveButton)().
                             FirstOrDefault(Function(b) String.Equals(b.LinkedDeviceId, deviceId, StringComparison.Ordinal))
            Dim szBtn = getBtn("d-szamedia")
            If szBtn Is Nothing Then
                issues.Add("missing-sz-button")
            Else
                ' 2. Immediate connecting message (< 300 ms).
                Dim calls = 0
                Dim firstTcs As New TaskCompletionSource(Of List(Of DeviceFolder))(TaskCreationOptions.RunContinuationsAsynchronously)
                Dim firstToken As CancellationToken = CancellationToken.None
                w.ReadLinkedFoldersForTest = Function(id, ct)
                                                 calls += 1
                                                 firstToken = ct
                                                 Return firstTcs.Task
                                             End Function
                Dim clickWatch = Diagnostics.Stopwatch.StartNew()
                szBtn.Activate()
                clickWatch.Stop()
                Dim msgText = If(w.LeftHost.View.MessageText.Text, "")
                If clickWatch.ElapsedMilliseconds > 300 OrElse
                   w.LeftHost.View.MessageState <> "connecting" OrElse
                   Not msgText.Contains("Connecting to SZAMEDIA..") OrElse
                   Not msgText.Contains("Esc") Then
                    issues.Add($"immediate:{clickWatch.ElapsedMilliseconds}ms,state={w.LeftHost.View.MessageState},msg={msgText}")
                End If

                ' 3. Duplicate click while connecting does not start a second request.
                szBtn.Activate()
                If calls <> 1 OrElse w.LeftHost.View.MessageState <> "connecting" Then
                    issues.Add($"dedupe:calls={calls},state={w.LeftHost.View.MessageState}")
                End If

                ' 4. Esc cancels, keeps prior folder, and late completion is ignored.
                Dim escHandled = w.HandleWindowKey(Key.Escape, ModifierKeys.None)
                ' This panel never listed a file, so Esc puts back the note of an empty folder.
                If Not escHandled OrElse Not firstToken.IsCancellationRequested OrElse
                   w.LeftHost.View.MessageState <> "empty" OrElse
                   w.LeftHost.View.Folder <> "C:\work" Then
                    issues.Add($"esc:handled={escHandled},cancelled={firstToken.IsCancellationRequested},state={w.LeftHost.View.MessageState},folder={w.LeftHost.View.Folder}")
                End If
                firstTcs.TrySetResult(multiFolders)
                pumpUntil(Function() False, 80)
                If w.LeftHost.View.Folder <> "C:\work" OrElse w.LeftHost.View.MessageState <> "empty" Then
                    issues.Add($"late-after-esc:folder={w.LeftHost.View.Folder},state={w.LeftHost.View.MessageState}")
                End If

                ' 5. TimedOut failure shows plain words naming SZAMEDIA (no raw internal address or exception name) and allows retry.
                calls = 0
                w.ReadLinkedFoldersForTest = Function(id, ct)
                                                 calls += 1
                                                 Return Task.FromException(Of List(Of DeviceFolder))(New DeviceFailure(DeviceFailureKind.TimedOut))
                                             End Function
                szBtn.Activate()
                pumpUntil(Function() w.LeftHost.View.MessageState = "unreadable", 1500)
                Dim errText = If(w.LeftHost.View.MessageText.Text, "")
                If w.LeftHost.View.MessageState <> "unreadable" OrElse
                   Not errText.Contains("SZAMEDIA") OrElse
                   errText.Contains("filedo.places", StringComparison.OrdinalIgnoreCase) OrElse
                   errText.Contains("Exception", StringComparison.Ordinal) Then
                    issues.Add($"timeout:state={w.LeftHost.View.MessageState},msg={errText}")
                End If

                ' 6a. Multi-drive success opens DevicePlace.ListPath in one fetch (no double fetch).
                calls = 0
                w.ReadLinkedFoldersForTest = Function(id, ct)
                                                 calls += 1
                                                 Return Task.FromResult(multiFolders)
                                             End Function
                szBtn.Activate()
                pumpUntil(Function() String.Equals(w.LeftHost.View.Folder, DevicePlace.ListPath("d-szamedia"), StringComparison.OrdinalIgnoreCase), 1500)
                If calls <> 1 OrElse
                   Not String.Equals(w.LeftHost.View.Folder, DevicePlace.ListPath("d-szamedia"), StringComparison.OrdinalIgnoreCase) OrElse
                   w.LeftHost.View.List.Items.Count <> 2 Then
                    issues.Add($"multi:calls={calls},folder={w.LeftHost.View.Folder},items={w.LeftHost.View.List.Items.Count}")
                End If

                ' 6b. Single-folder success keeps connecting state during folder listing, then shows files.
                Dim oneBtn = getBtn("d-one")
                Dim listGate As New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
                Dim sawConnectingDuringList = False
                w.LeftHost.View.Folder = "C:\work"
                w.LeftHost.View.ReadFunc = Function(folder, ct)
                                               If String.Equals(folder, DevicePlace.PathOf("r-one"), StringComparison.OrdinalIgnoreCase) Then
                                                   sawConnectingDuringList = (w.LeftHost.View.MessageState = "connecting")
                                                   listGate.Task.Wait(1000)
                                                   Return New FolderReader.Result(folder, New List(Of PanelItem) From {
                                                       PanelItem.Parent(),
                                                       New PanelItem("readme.txt", 12, DateTime.UtcNow, False, FileAttributes.Normal)}, 0, TimeSpan.Zero)
                                               End If
                                               Return New FolderReader.Result(folder, New List(Of PanelItem) From {PanelItem.Parent()}, 0, TimeSpan.Zero)
                                           End Function
                w.ReadLinkedFoldersForTest = Function(id, ct) Task.FromResult(singleFolders)
                If oneBtn Is Nothing Then
                    issues.Add("missing-one-button")
                Else
                    oneBtn.Activate()
                    pumpUntil(Function() sawConnectingDuringList, 1000)
                    listGate.TrySetResult(True)
                    pumpUntil(Function() String.Equals(w.LeftHost.View.Folder, DevicePlace.PathOf("r-one"), StringComparison.OrdinalIgnoreCase) AndAlso w.LeftHost.View.MessageState Is Nothing, 1500)
                    If Not sawConnectingDuringList OrElse
                       Not String.Equals(w.LeftHost.View.Folder, DevicePlace.PathOf("r-one"), StringComparison.OrdinalIgnoreCase) OrElse
                       Not w.LeftHost.View.List.Items.Any(Function(i) i.Name = "readme.txt") Then
                        issues.Add($"single:sawConn={sawConnectingDuringList},folder={w.LeftHost.View.Folder}")
                    End If
                End If

                ' 7. Clicking local drive D:\ during a running connection cancels pending connection and opens D:\.
                Dim hangTcs As New TaskCompletionSource(Of List(Of DeviceFolder))(TaskCreationOptions.RunContinuationsAsynchronously)
                Dim hangToken As CancellationToken = CancellationToken.None
                w.LeftHost.View.ReadFunc = Function(folder, ct) New FolderReader.Result(folder, New List(Of PanelItem) From {
                    PanelItem.Parent(),
                    New PanelItem("local.txt", 1, DateTime.UtcNow, False, FileAttributes.Normal)}, 0, TimeSpan.Zero)
                w.ReadLinkedFoldersForTest = Function(id, ct)
                                                 hangToken = ct
                                                 Return hangTcs.Task
                                             End Function
                szBtn = getBtn("d-szamedia")
                Dim dBtn = w.LeftHost.DriveButtons.Children.OfType(Of PanelDriveButton)().
                               FirstOrDefault(Function(b) String.Equals(b.DriveRoot, "D:\", StringComparison.OrdinalIgnoreCase))
                If szBtn Is Nothing OrElse dBtn Is Nothing Then
                    issues.Add("missing-local-cancel-buttons")
                Else
                    szBtn.Activate()
                    dBtn.Activate()
                    pumpUntil(Function() String.Equals(w.LeftHost.View.Folder, "D:\", StringComparison.OrdinalIgnoreCase), 1500)
                    hangTcs.TrySetResult(multiFolders)
                    pumpUntil(Function() False, 80)
                    If Not hangToken.IsCancellationRequested OrElse
                       Not String.Equals(w.LeftHost.View.Folder, "D:\", StringComparison.OrdinalIgnoreCase) Then
                        issues.Add($"local-cancel:cancelled={hangToken.IsCancellationRequested},folder={w.LeftHost.View.Folder}")
                    End If
                End If

                ' 8. SetDrives defers rebuild while a drive button is pressed until Click releases it.
                w.LeftHost.SetDrives(drives)
                Dim pressedSz = getBtn("d-szamedia")
                If pressedSz Is Nothing Then
                    issues.Add("missing-pressed-button")
                Else
                    w.ReadLinkedFoldersForTest = Function(id, ct) Task.FromResult(multiFolders)
                    w.LeftHost.ButtonIsPressed = Function(b) ReferenceEquals(b, pressedSz)
                    Dim newDrives = drives.Take(1).ToList()
                    w.LeftHost.SetDrives(newDrives)
                    Dim keptWhilePressed = w.LeftHost.DriveButtons.Children.Contains(pressedSz) AndAlso w.LeftHost.Drives.Count = 2
                    w.LeftHost.ButtonIsPressed = Function(b) False
                    pressedSz.RaiseEvent(New RoutedEventArgs(System.Windows.Controls.Primitives.ButtonBase.ClickEvent))
                    pumpUntil(Function() w.LeftHost.Drives.Count = 1, 1500)
                    Dim appliedAfterRelease = w.LeftHost.Drives.Count = 1 AndAlso Not w.LeftHost.DriveButtons.Children.Contains(pressedSz)
                    If Not keptWhilePressed OrElse Not appliedAfterRelease Then
                        issues.Add($"defer-setdrives:kept={keptWhilePressed},applied={appliedAfterRelease}")
                    End If
                End If
            End If
        Catch ex As Exception
            issues.Add("exception:" & ex.Message)
        Finally
            w?.Close()
            LinkedDevices.ResetForTest()
            DeviceSessions.ResetForTest()
            DeviceSessions.EntryIdForTest = prevEntry
            DeviceSessions.ClientForTest = prevClient
        End Try
        Check("devices:linked-device-connect", issues.Count = 0, String.Join("; ", issues))
    End Sub

    Private Sub CheckStagingSafetyAndSpace(root As String)
        Dim base = Path.Combine(root, "devices-staging-safety")
        Dim srcRoot = Path.Combine(base, "src")
        Dim dstRoot = Path.Combine(base, "dst")
        Dim stageRoot = Path.Combine(base, "staging")
        For Each d In {srcRoot, dstRoot, stageRoot}
            Directory.CreateDirectory(d)
        Next
        Dim payload(64 * 1024 - 1) As Byte
        For i = 0 To payload.Length - 1
            payload(i) = CByte((i * 17 + 11) Mod 251)
        Next
        File.WriteAllBytes(Path.Combine(srcRoot, "one.bin"), payload)
        File.WriteAllBytes(Path.Combine(srcRoot, "two.bin"), payload)
        Dim expectedRequired = DeviceBridge.RequiredStagingBytes(payload.Length, 2L * payload.Length)

        Dim savedTemp = CommanderTemp.RootOverride
        Dim savedProbe = DeviceBridge.FreeSpaceProbe
        Dim savedDelay = DeviceTransfer.RetryDelay
        Dim savedEntry = DeviceSessions.EntryIdForTest
        Dim savedClient = DeviceSessions.ClientForTest
        Dim savedFolders = DeviceSessions.Folders()
        Try
            ' 1. Free-space formula and 5-language local temp message (house style, distinct from remote noSpace).
            Dim smallReq = DeviceBridge.RequiredStagingBytes(1024L, 4096L, 64L * 1024L * 1024L, 16L * 1024L * 1024L)
            Dim cappedReq = DeviceBridge.RequiredStagingBytes(2L * 1024L * 1024L, 200L * 1024L * 1024L, 64L * 1024L * 1024L, 16L * 1024L * 1024L)
            Dim largeReq = DeviceBridge.RequiredStagingBytes(100L * 1024L * 1024L, 120L * 1024L * 1024L, 64L * 1024L * 1024L, 16L * 1024L * 1024L)
            Dim formulaOk = (smallReq = 4096L + 16L * 1024L * 1024L) AndAlso
                            (cappedReq = 80L * 1024L * 1024L) AndAlso
                            (largeReq = 116L * 1024L * 1024L)
            Dim textsOk = True
            Dim textDetail = ""
            For Each lang In SharedPrefs.Languages
                Dim localMsg = ExchangeTexts.T("exch.folder.fail.localTempNoSpace", lang)
                Dim remoteMsg = ExchangeTexts.T("exch.folder.fail.noSpace", lang)
                If String.IsNullOrWhiteSpace(localMsg) OrElse localMsg = "exch.folder.fail.localTempNoSpace" OrElse
                   localMsg = remoteMsg OrElse localMsg.Contains("{0}") OrElse
                   localMsg.Contains("...") OrElse localMsg.Contains(ChrW(&H2026)) OrElse
                   localMsg.Contains(ChrW(&H2013)) OrElse localMsg.Contains(ChrW(&H2014)) Then
                    textsOk = False
                    textDetail = $"{lang}:{localMsg}"
                    Exit For
                End If
            Next
            Check("devices:staging-space-formula-and-texts", formulaOk AndAlso textsOk,
                  $"formula={formulaOk}({smallReq},{cappedReq},{largeReq}) texts={textsOk}({textDetail})")

            CommanderTemp.RootOverride = stageRoot
            DeviceTransfer.RetryDelay = Sub(attempt, ct) ct.ThrowIfCancellationRequested()
            DeviceSessions.ResetForTest()
            DeviceSessions.EntryIdForTest = "entry-staging"
            DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {
                New DeviceFolder With {.ResourceId = "r-st-src", .DeviceId = "d-st-src", .DeviceName = "SRC", .Name = "Share", .IsOnline = True},
                New DeviceFolder With {.ResourceId = "r-st-dst", .DeviceId = "d-st-dst", .DeviceName = "DST", .Name = "Share", .IsOnline = True}})

            Dim countDeviceCopyDirs = Function() If(Directory.Exists(stageRoot), Directory.GetDirectories(stageRoot, CommanderTemp.DeviceCopyPrefix & "*").Length, 0)

            ' 2. Insufficient free space refuses before any download and leaves zero device-copy-* folders.
            Dim dlCalls = 0
            Dim ulCalls = 0
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-st-src" Then
                                                   Return New FaultingDeviceClient(srcRoot) With {
                                                       .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                         Interlocked.Increment(dlCalls)
                                                                         c.Download(entry, target, progress, ct)
                                                                     End Sub}
                                               End If
                                               Return New FaultingDeviceClient(dstRoot) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   Interlocked.Increment(ulCalls)
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub}
                                           End Function
            DeviceBridge.FreeSpaceProbe = Function(folder) expectedRequired - 1L
            Dim lowSpaceTransfer As New DeviceTransfer()
            Dim lowOk = DeviceBridge.Copy(DevicePlace.PathOf("r-st-src"), DevicePlace.PathOf("r-st-dst"), {"one.bin", "two.bin"}, False, Nothing, lowSpaceTransfer, CancellationToken.None)
            Dim lowSummary = CommanderWindow.DeviceSummary(lowSpaceTransfer, CancellationToken.None, "en")
            Dim lowRefusedClean = Not lowOk AndAlso dlCalls = 0 AndAlso ulCalls = 0 AndAlso
                                  lowSpaceTransfer.Broke IsNot Nothing AndAlso lowSpaceTransfer.Broke.Kind = DeviceFailureKind.LocalTempNoSpace AndAlso
                                  Not String.IsNullOrEmpty(lowSummary) AndAlso lowSummary.Contains("temporary folder", StringComparison.OrdinalIgnoreCase) AndAlso
                                  countDeviceCopyDirs() = 0

            DeviceBridge.FreeSpaceProbe = Function(folder) expectedRequired
            Dim exactSpaceTransfer As New DeviceTransfer()
            Dim exactOk = DeviceBridge.Copy(DevicePlace.PathOf("r-st-src"), DevicePlace.PathOf("r-st-dst"), {"one.bin", "two.bin"}, False, Nothing, exactSpaceTransfer, CancellationToken.None)
            Dim exactClean = exactOk AndAlso dlCalls = 2 AndAlso ulCalls = 2 AndAlso countDeviceCopyDirs() = 0
            For Each name In {"one.bin", "two.bin"}
                Dim p = Path.Combine(dstRoot, name)
                If File.Exists(p) Then File.Delete(p)
            Next
            Check("devices:staging-insufficient-space-refuses", lowRefusedClean AndAlso exactClean,
                  $"low={lowRefusedClean}(dl={dlCalls},ul={ulCalls},dirs={countDeviceCopyDirs()},sum='{lowSummary}') exact={exactClean}")

            ' 3. Cancel mid-Leg-1 and mid-Leg-2 both leave zero device-copy-* folders (with lock verified while active).
            Dim sawLockLeg1 = False
            Using cts1 As New CancellationTokenSource()
                DeviceSessions.Drop("r-st-src") : DeviceSessions.Drop("r-st-dst")
                DeviceSessions.ClientForTest = Function(f, pin)
                                                   If f.ResourceId = "r-st-src" Then
                                                       Return New FaultingDeviceClient(srcRoot) With {
                                                           .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                             Dim dirs = Directory.GetDirectories(stageRoot, CommanderTemp.DeviceCopyPrefix & "*")
                                                                             sawLockLeg1 = dirs.Any(Function(d) File.Exists(Path.Combine(d, CommanderTemp.DeviceCopyLockFileName)))
                                                                             target.Write(payload, 0, 8192)
                                                                             cts1.Cancel()
                                                                             ct.ThrowIfCancellationRequested()
                                                                         End Sub}
                                                   End If
                                                   Return New FaultingDeviceClient(dstRoot)
                                               End Function
                Dim cancel1 As New DeviceTransfer()
                Dim c1Ok = DeviceBridge.Copy(DevicePlace.PathOf("r-st-src"), DevicePlace.PathOf("r-st-dst"), {"one.bin"}, False, Nothing, cancel1, cts1.Token)
                Dim c1Clean = Not c1Ok AndAlso sawLockLeg1 AndAlso countDeviceCopyDirs() = 0

                Dim sawLockLeg2 = False
                Using cts2 As New CancellationTokenSource()
                    DeviceSessions.Drop("r-st-src") : DeviceSessions.Drop("r-st-dst")
                    DeviceSessions.ClientForTest = Function(f, pin)
                                                       If f.ResourceId = "r-st-src" Then Return New FaultingDeviceClient(srcRoot)
                                                       Return New FaultingDeviceClient(dstRoot) With {
                                                           .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                           Dim dirs = Directory.GetDirectories(stageRoot, CommanderTemp.DeviceCopyPrefix & "*")
                                                                           sawLockLeg2 = dirs.Any(Function(d) File.Exists(Path.Combine(d, CommanderTemp.DeviceCopyLockFileName)))
                                                                           Dim buf(8191) As Byte
                                                                           Dim got = source.Read(buf, 0, buf.Length)
                                                                           cts2.Cancel()
                                                                           ct.ThrowIfCancellationRequested()
                                                                       End Sub}
                                                   End Function
                    Dim cancel2 As New DeviceTransfer()
                    Dim c2Ok = DeviceBridge.Copy(DevicePlace.PathOf("r-st-src"), DevicePlace.PathOf("r-st-dst"), {"one.bin"}, False, Nothing, cancel2, cts2.Token)
                    Dim c2Clean = Not c2Ok AndAlso sawLockLeg2 AndAlso countDeviceCopyDirs() = 0
                    Check("devices:staging-cancel-mid-transfer-clean", c1Clean AndAlso c2Clean,
                          $"c1={c1Clean}(lock={sawLockLeg1}) c2={c2Clean}(lock={sawLockLeg2}) dirs={countDeviceCopyDirs()}")
                End Using
            End Using

            ' 4. Failed file (Leg 1 Denied, Leg 2 NoSpace) and transport error (Dropped) leave zero device-copy-* folders.
            DeviceSessions.Drop("r-st-src") : DeviceSessions.Drop("r-st-dst")
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-st-src" Then
                                                   Return New FaultingDeviceClient(srcRoot) With {
                                                       .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                         target.Write(payload, 0, 4096)
                                                                         Throw New DeviceFailure(DeviceFailureKind.Denied, "read denied")
                                                                     End Sub}
                                               End If
                                               Return New FaultingDeviceClient(dstRoot)
                                           End Function
            Dim fail1 As New DeviceTransfer()
            Dim f1Ok = DeviceBridge.Copy(DevicePlace.PathOf("r-st-src"), DevicePlace.PathOf("r-st-dst"), {"one.bin"}, False, Nothing, fail1, CancellationToken.None)
            Dim f1Clean = Not f1Ok AndAlso countDeviceCopyDirs() = 0

            DeviceSessions.Drop("r-st-src") : DeviceSessions.Drop("r-st-dst")
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-st-src" Then Return New FaultingDeviceClient(srcRoot)
                                               Return New FaultingDeviceClient(dstRoot) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   Throw New DeviceFailure(DeviceFailureKind.NoSpace, "disk full")
                                                               End Sub}
                                           End Function
            Dim fail2 As New DeviceTransfer()
            Dim f2Ok = DeviceBridge.Copy(DevicePlace.PathOf("r-st-src"), DevicePlace.PathOf("r-st-dst"), {"one.bin"}, False, Nothing, fail2, CancellationToken.None)
            Dim f2Clean = Not f2Ok AndAlso countDeviceCopyDirs() = 0

            DeviceSessions.Drop("r-st-src") : DeviceSessions.Drop("r-st-dst")
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-st-src" Then
                                                   Return New FaultingDeviceClient(srcRoot) With {
                                                       .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                         target.Write(payload, 0, 4096)
                                                                         Throw New DeviceFailure(DeviceFailureKind.Dropped, "connection reset")
                                                                     End Sub}
                                               End If
                                               Return New FaultingDeviceClient(dstRoot)
                                           End Function
            Dim fail3 As New DeviceTransfer()
            Dim f3Ok = DeviceBridge.Copy(DevicePlace.PathOf("r-st-src"), DevicePlace.PathOf("r-st-dst"), {"one.bin"}, False, Nothing, fail3, CancellationToken.None)
            Dim f3Clean = Not f3Ok AndAlso fail3.Broke IsNot Nothing AndAlso fail3.Broke.Kind = DeviceFailureKind.Dropped AndAlso countDeviceCopyDirs() = 0
            Check("devices:staging-failed-file-and-transport-clean", f1Clean AndAlso f2Clean AndAlso f3Clean,
                  $"l1={f1Clean} l2={f2Clean} drop={f3Clean} dirs={countDeviceCopyDirs()}")

            ' 5. Immediate sweep removes unlocked crash residue (with or without stale .lock) while preserving active locked folders.
            Dim orphanNoLock = Path.Combine(stageRoot, CommanderTemp.DeviceCopyPrefix & "orphan-nolock")
            Dim orphanStaleLock = Path.Combine(stageRoot, CommanderTemp.DeviceCopyPrefix & "orphan-stalelock")
            Dim activeManual = Path.Combine(stageRoot, CommanderTemp.DeviceCopyPrefix & "active-manual")
            Dim keepOther = Path.Combine(stageRoot, "keep-other")
            For Each d In {orphanNoLock, orphanStaleLock, activeManual, keepOther}
                Directory.CreateDirectory(d)
            Next
            File.WriteAllText(Path.Combine(orphanNoLock, "part.filedo-part"), "residue")
            File.WriteAllText(Path.Combine(orphanStaleLock, "part.filedo-part"), "residue")
            File.WriteAllText(Path.Combine(orphanStaleLock, CommanderTemp.DeviceCopyLockFileName), "")
            File.WriteAllText(Path.Combine(keepOther, "note.txt"), "recent")

            Dim sweepInsideOk = False
            Dim manualLockPath = Path.Combine(activeManual, CommanderTemp.DeviceCopyLockFileName)
            Using manualLock = New FileStream(manualLockPath, FileMode.CreateNew, FileAccess.ReadWrite, FileShare.None, 1, FileOptions.DeleteOnClose)
                DeviceSessions.Drop("r-st-src") : DeviceSessions.Drop("r-st-dst")
                DeviceSessions.ClientForTest = Function(f, pin)
                                                   If f.ResourceId = "r-st-src" Then
                                                       Return New FaultingDeviceClient(srcRoot) With {
                                                           .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                             CommanderTemp.SweepOrphanedDeviceCopies(stageRoot)
                                                                             CommanderTemp.Sweep(stageRoot)
                                                                             Dim activeDirs = Directory.GetDirectories(stageRoot, CommanderTemp.DeviceCopyPrefix & "*")
                                                                             sweepInsideOk = Not Directory.Exists(orphanNoLock) AndAlso
                                                                                             Not Directory.Exists(orphanStaleLock) AndAlso
                                                                                             Directory.Exists(activeManual) AndAlso
                                                                                             Directory.Exists(keepOther) AndAlso
                                                                                             activeDirs.Length = 2
                                                                             c.Download(entry, target, progress, ct)
                                                                         End Sub}
                                                   End If
                                                   Return New FaultingDeviceClient(dstRoot)
                                               End Function
                Dim sweepTransfer As New DeviceTransfer()
                Dim sweepTransferOk = DeviceBridge.Copy(DevicePlace.PathOf("r-st-src"), DevicePlace.PathOf("r-st-dst"), {"one.bin"}, False, Nothing, sweepTransfer, CancellationToken.None)
                sweepInsideOk = sweepInsideOk AndAlso sweepTransferOk AndAlso
                                Directory.GetDirectories(stageRoot, CommanderTemp.DeviceCopyPrefix & "*").Length = 1 AndAlso
                                Directory.Exists(activeManual)
            End Using
            CommanderTemp.SweepOrphanedDeviceCopies(stageRoot)
            Dim afterUnlockClean = Not Directory.Exists(activeManual) AndAlso Directory.Exists(keepOther) AndAlso countDeviceCopyDirs() = 0
            Check("devices:staging-startup-sweep-lock-safety", sweepInsideOk AndAlso afterUnlockClean,
                  $"inside={sweepInsideOk} afterUnlock={afterUnlockClean} dirs={countDeviceCopyDirs()}")
        Finally
            DeviceBridge.FreeSpaceProbe = savedProbe
            CommanderTemp.RootOverride = savedTemp
            DeviceTransfer.RetryDelay = savedDelay
            DeviceSessions.ResetForTest()
            DeviceSessions.EntryIdForTest = savedEntry
            DeviceSessions.ClientForTest = savedClient
            DeviceSessions.SetFoldersForTest(savedFolders)
        End Try
    End Sub

    Private Sub CheckConcurrentProgressAndPool(root As String)
        ' 1. Concurrent additive TransferProgressModel: sliding 8s window, ETA, monotonicity, zero-byte, and multi-thread contention.
        Dim now = New DateTime(2026, 12, 29, 12, 0, 0, DateTimeKind.Utc)
        Dim model As New TransferProgressModel() With {.Clock = Function() now}
        Dim pcts As New List(Of Integer)()
        model.BeginPlan(4, 6000L, 2)
        pcts.Add(model.Percent)
        Dim planOk = (model.Percent = 0 AndAlso model.BytesTotal = 6000L AndAlso model.TotalSteps = 8 AndAlso model.DoneSteps = 0)

        now = now.AddSeconds(1) : model.AddLegBytes(500L, TransferPhase.Receiving) : pcts.Add(model.Percent)
        Dim recvPhaseOk = (model.PhaseKey = "receiving")
        now = now.AddSeconds(1) : model.AddLegBytes(500L, TransferPhase.Sending) : pcts.Add(model.Percent)
        Dim sendPhaseOk = (model.PhaseKey = "sending")
        now = now.AddSeconds(1) : model.CompleteLegStep(500L, TransferPhase.Receiving) : pcts.Add(model.Percent)
        now = now.AddSeconds(1) : model.AddLegBytes(500L, TransferPhase.Sending) : pcts.Add(model.Percent)
        Dim earlySpeed = model.SpeedBps
        Dim earlyEta = model.SecondsLeft
        For sec = 1 To 8
            now = now.AddSeconds(1)
            model.AddLegBytes(1000L, If(sec Mod 2 = 0, TransferPhase.Sending, TransferPhase.Receiving))
            pcts.Add(model.Percent)
        Next
        Dim windowSpeed = model.SpeedBps
        Dim windowEta = model.SecondsLeft
        Dim windowOk = (earlySpeed > 225 AndAlso earlySpeed < 275 AndAlso earlyEta > 18 AndAlso earlyEta < 22 AndAlso
                        windowSpeed > 425 AndAlso windowSpeed < 525 AndAlso windowEta > 0 AndAlso windowEta < 3.0)
        For stepIdx = 2 To 8
            now = now.AddSeconds(1)
            model.CompleteLegStep(If(stepIdx = 8, 2000L, 0L), TransferPhase.Sending)
            pcts.Add(model.Percent)
        Next
        For fileIdx = 1 To 4
            model.CompleteFile()
        Next
        model.Finish(True)
        pcts.Add(model.Percent)
        Dim mono = True
        For i = 1 To pcts.Count - 1
            If pcts(i) < pcts(i - 1) OrElse pcts(i) < 0 OrElse pcts(i) > 100 Then mono = False
        Next
        Dim finalOk = (model.Percent = 100 AndAlso model.BytesDone = 6000L AndAlso model.DoneSteps = 8 AndAlso
                       model.DoneFiles = 4 AndAlso model.SecondsLeft = 0 AndAlso model.PhaseKey = "")

        ' Zero-byte additive steps: 0 -> 25 -> 50 -> 75 -> 100.
        Dim zeroModel As New TransferProgressModel() With {.Clock = Function() now}
        Dim zeroSteps As New List(Of Integer)()
        zeroModel.BeginPlan(2, 0L, 2) : zeroSteps.Add(zeroModel.Percent)
        For i = 1 To 4
            zeroModel.CompleteLegStep(0L, If(i Mod 2 = 1, TransferPhase.Receiving, TransferPhase.Sending))
            zeroSteps.Add(zeroModel.Percent)
        Next
        Dim zeroOk = zeroSteps.SequenceEqual({0, 25, 50, 75, 100}) AndAlso zeroModel.DoneSteps = 4 AndAlso zeroModel.TotalSteps = 4

        ' Real 8-worker contention test with dedicated monotonic observer.
        Dim mt As New TransferProgressModel()
        mt.BeginPlan(8, 8L * 100L * 1024L, 2)
        Dim mtMono = True
        Dim mtStop = 0
        Dim observer = Task.Run(
            Sub()
                Dim lastPct = -1
                While Volatile.Read(mtStop) = 0
                    Dim p = mt.Percent
                    If p < lastPct OrElse p < 0 OrElse p > 100 Then mtMono = False
                    If p > lastPct Then lastPct = p
                    Thread.Yield()
                End While
                Dim finalP = mt.Percent
                If finalP < lastPct OrElse finalP < 0 OrElse finalP > 100 Then mtMono = False
            End Sub)
        Dim workers(7) As Task
        For wi = 0 To 7
            Dim idx = wi
            workers(idx) = Task.Run(
                Sub()
                    For chunk = 1 To 10
                        mt.AddLegBytes(10L * 1024L, TransferPhase.Receiving)
                    Next
                    mt.CompleteLegStep(0L, TransferPhase.Receiving)
                    For chunk = 1 To 9
                        mt.AddLegBytes(10L * 1024L, TransferPhase.Sending)
                    Next
                    mt.CompleteLegStep(10L * 1024L, TransferPhase.Sending)
                    mt.CompleteFile()
                End Sub)
        Next
        Task.WaitAll(workers)
        Volatile.Write(mtStop, 1)
        observer.Wait()
        mt.Finish(True)
        Dim mtOk = mtMono AndAlso mt.Percent = 100 AndAlso mt.BytesDone = mt.BytesTotal AndAlso
                   mt.DoneSteps = 16 AndAlso mt.DoneFiles = 8
        Check("devices:progress-model-concurrent-monotonic",
              planOk AndAlso recvPhaseOk AndAlso sendPhaseOk AndAlso windowOk AndAlso mono AndAlso finalOk AndAlso zeroOk AndAlso mtOk,
              $"plan={planOk} win={windowOk}(s1={earlySpeed:F1},e1={earlyEta:F1},s2={windowSpeed:F1},e2={windowEta:F1}) mono={mono} final={finalOk} zero={zeroOk} mt={mtOk}")

        ' Setup scratch folders and restore state in Finally.
        Dim base = Path.Combine(root, "devices-pool")
        Dim srcRoot = Path.Combine(base, "src")
        Dim dstRoot = Path.Combine(base, "dst")
        Dim dlRoot = Path.Combine(base, "dl")
        For Each d In {srcRoot, dstRoot, dlRoot}
            Directory.CreateDirectory(d)
        Next
        Dim payload(32 * 1024 - 1) As Byte
        For i = 0 To payload.Length - 1
            payload(i) = CByte((i * 19 + 5) Mod 251)
        Next
        For i = 1 To 4
            File.WriteAllBytes(Path.Combine(srcRoot, $"f{i}.bin"), payload)
        Next

        Dim savedRetryDelay = DeviceTransfer.RetryDelay
        Dim savedEntry = DeviceSessions.EntryIdForTest
        Dim savedClient = DeviceSessions.ClientForTest
        Dim savedFolders = DeviceSessions.Folders()
        Try
            DeviceTransfer.RetryDelay = Sub(attempt, ct) ct.ThrowIfCancellationRequested()
            DeviceSessions.ResetForTest()
            DeviceSessions.EntryIdForTest = "entry-pool"
            DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {
                New DeviceFolder With {.ResourceId = "r-pool-src", .DeviceId = "d-pool-src", .DeviceName = "SRC", .Name = "Share", .IsOnline = True},
                New DeviceFolder With {.ResourceId = "r-pool-dst", .DeviceId = "d-pool-dst", .DeviceName = "DST", .Name = "Share", .IsOnline = True}})

            ' 2. Cap enforcement (4 slots), 5th blocks until release, cancel while waiting & opening, Dispose releases all.
            Dim capOpened = 0
            Dim capDisposed = 0
            Dim capLive = 0
            Dim capMaxLive = 0
            Dim capGate As New Object()
            DeviceSessions.ClientForTest = Function(f, pin)
                                               SyncLock capGate
                                                   capOpened += 1
                                                   capLive += 1
                                                   If capLive > capMaxLive Then capMaxLive = capLive
                                               End SyncLock
                                               Return New FaultingDeviceClient(srcRoot, Sub()
                                                                                            SyncLock capGate
                                                                                                capDisposed += 1
                                                                                                capLive -= 1
                                                                                            End SyncLock
                                                                                        End Sub)
                                           End Function
            Dim capPool As New DeviceTransferPool("r-pool-src", 4)
            Dim leases As New List(Of DeviceTransferPool.Lease)()
            Dim fifthStarted As New ManualResetEventSlim(False)
            Dim fifthTask As Task(Of DeviceTransferPool.Lease)
            Dim cancelWaitHit = False
            Dim cancelOpenHit = False
            Dim capCheckOk = False
            Try
                For i = 1 To 4
                    leases.Add(capPool.Acquire(CancellationToken.None))
                Next
                fifthTask = Task.Run(Function()
                                         fifthStarted.Set()
                                         Return capPool.Acquire(CancellationToken.None)
                                     End Function)
                fifthStarted.Wait(2000)
                Thread.Sleep(60)
                Dim blockedAtCap = (Not fifthTask.IsCompleted AndAlso capOpened = 4 AndAlso capPool.ActiveCount = 4 AndAlso capPool.LiveCount = 4)

                Using ctsWait As New CancellationTokenSource()
                    Dim waiter = Task.Run(Sub()
                                              Try
                                                  Using l = capPool.Acquire(ctsWait.Token)
                                                  End Using
                                              Catch ex As OperationCanceledException
                                                  cancelWaitHit = True
                                              End Try
                                          End Sub)
                    Thread.Sleep(40)
                    ctsWait.Cancel()
                    waiter.Wait(2000)
                End Using

                leases(0).Dispose()
                leases.RemoveAt(0)
                Dim waited5 = fifthTask.Wait(2000)
                Dim reusedSlot = waited5 AndAlso capOpened = 4 AndAlso capPool.ActiveCount = 4
                If waited5 Then leases.Add(fifthTask.Result)
                For Each l In leases
                    l.Dispose()
                Next
                leases.Clear()
                capCheckOk = blockedAtCap AndAlso reusedSlot AndAlso cancelWaitHit AndAlso capPool.IdleCount = 4 AndAlso capPool.LiveCount = 4
            Finally
                For Each l In leases
                    l.Dispose()
                Next
                capPool.Dispose()
                capPool.Dispose() ' idempotent
            End Try

            ' Cancel during open: client opened after token cancelled must be disposed immediately.
            Dim cancelOpenOpened = 0
            Dim cancelOpenDisposed = 0
            Using ctsOpen As New CancellationTokenSource()
                DeviceSessions.ClientForTest = Function(f, pin)
                                                   Interlocked.Increment(cancelOpenOpened)
                                                   ctsOpen.Cancel()
                                                   Return New FaultingDeviceClient(srcRoot, Sub() Interlocked.Increment(cancelOpenDisposed))
                                               End Function
                Using cancelPool As New DeviceTransferPool("r-pool-src", 2)
                    Try
                        Using l = cancelPool.Acquire(ctsOpen.Token)
                        End Using
                    Catch ex As OperationCanceledException
                        cancelOpenHit = True
                    End Try
                    cancelOpenHit = cancelOpenHit AndAlso cancelOpenOpened = 1 AndAlso cancelOpenDisposed = 1 AndAlso cancelPool.LiveCount = 0
                End Using
            End Using
            Check("devices:transfer-pool-cap-and-dispose",
                  capCheckOk AndAlso capMaxLive = 4 AndAlso capDisposed = capOpened AndAlso capLive = 0 AndAlso capPool.LiveCount = 0 AndAlso cancelOpenHit,
                  $"cap={capCheckOk} opened={capOpened} maxLive={capMaxLive} disposed={capDisposed} live={capLive} cancelWait={cancelWaitHit} cancelOpen={cancelOpenHit}")

            ' 3. Busy / transport fallback to 1 slot, shared-idle-session drop for first slot, and WrongPin non-fallback.
            Dim busyOpened = 0
            Dim busyLive = 0
            Dim busyMaxLive = 0
            Dim busyDisposed = 0
            Dim busyGate As New Object()
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Dim n As Integer
                                               SyncLock busyGate
                                                   busyOpened += 1
                                                   n = busyOpened
                                                   If n = 1 Then
                                                       busyLive += 1
                                                       If busyLive > busyMaxLive Then busyMaxLive = busyLive
                                                   End If
                                               End SyncLock
                                               If n >= 2 Then Throw New DeviceFailure(DeviceFailureKind.Busy, "max connections reached")
                                               Return New FaultingDeviceClient(srcRoot, Sub()
                                                                                            SyncLock busyGate
                                                                                                busyDisposed += 1
                                                                                                busyLive -= 1
                                                                                            End SyncLock
                                                                                        End Sub)
                                           End Function
            Dim busyOk = False
            Using busyPool As New DeviceTransferPool("r-pool-src", 4)
                Using l1 = busyPool.Acquire(CancellationToken.None)
                    Dim t2 = Task.Run(Function() busyPool.Acquire(CancellationToken.None))
                    Dim sw = Stopwatch.StartNew()
                    While busyPool.EffectiveCap <> 1 AndAlso sw.ElapsedMilliseconds < 2000
                        Thread.Sleep(10)
                    End While
                    Dim fellBack = (busyPool.EffectiveCap = 1 AndAlso Not t2.IsCompleted)
                    l1.Dispose()
                    Dim t2Done = t2.Wait(2000)
                    If t2Done Then
                        Using l2 = t2.Result
                            busyOk = fellBack AndAlso busyMaxLive = 1 AndAlso busyPool.ActiveCount = 1
                        End Using
                    End If
                End Using
                busyPool.Dispose()
                busyOk = busyOk AndAlso busyLive = 0 AndAlso busyDisposed = 1 AndAlso busyPool.LiveCount = 0
            End Using

            ' Transport refusal (Dropped) on extra open also falls back to 1 slot.
            Dim dropOpened = 0
            Dim dropOk = False
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Dim n = Interlocked.Increment(dropOpened)
                                               If n >= 2 Then Throw New DeviceFailure(DeviceFailureKind.Dropped, "slot limit closed")
                                               Return New FaultingDeviceClient(srcRoot)
                                           End Function
            Using dropPool As New DeviceTransferPool("r-pool-src", 4)
                Using l1 = dropPool.Acquire(CancellationToken.None)
                    Dim t2 = Task.Run(Function() dropPool.Acquire(CancellationToken.None))
                    Dim sw = Stopwatch.StartNew()
                    While dropPool.EffectiveCap <> 1 AndAlso sw.ElapsedMilliseconds < 2000
                        Thread.Sleep(10)
                    End While
                    Dim fellBack = (dropPool.EffectiveCap = 1 AndAlso Not t2.IsCompleted)
                    l1.Dispose()
                    If t2.Wait(2000) Then
                        Using l2 = t2.Result
                            dropOk = fellBack
                        End Using
                    End If
                End Using
            End Using

            ' First pool slot drops an idle shared DeviceSessions connection once on Busy (SHARE-SESSION rule 10).
            DeviceSessions.Drop("r-pool-src")
            Dim sharedDisposed = False
            Dim sharedFirstOpen = True
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If sharedFirstOpen Then
                                                   sharedFirstOpen = False
                                                   Return New FaultingDeviceClient(srcRoot, Sub() sharedDisposed = True)
                                               End If
                                               If Not sharedDisposed Then Throw New DeviceFailure(DeviceFailureKind.Busy, "shared slot held")
                                               Return New FaultingDeviceClient(srcRoot)
                                           End Function
            Dim sharedClient = DeviceSessions.ClientOf("r-pool-src", CancellationToken.None)
            Dim rule10FirstOk = False
            Using firstPool As New DeviceTransferPool("r-pool-src", 2)
                Using l = firstPool.Acquire(CancellationToken.None)
                    rule10FirstOk = (sharedClient IsNot Nothing AndAlso sharedDisposed AndAlso firstPool.LiveCount = 1)
                End Using
            End Using
            DeviceSessions.Drop("r-pool-src")

            ' WrongPin propagates immediately without falling back to 1 slot.
            Dim pinOpened = 0
            Dim pinPropagated = False
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Dim n = Interlocked.Increment(pinOpened)
                                               If n >= 2 Then Throw New DeviceFailure(DeviceFailureKind.WrongPin)
                                               Return New FaultingDeviceClient(srcRoot)
                                           End Function
            Using pinPool As New DeviceTransferPool("r-pool-src", 4)
                Using l1 = pinPool.Acquire(CancellationToken.None)
                    Try
                        Using l2 = pinPool.Acquire(CancellationToken.None)
                        End Using
                    Catch ex As DeviceFailure When ex.Kind = DeviceFailureKind.WrongPin
                        pinPropagated = (pinPool.EffectiveCap = 4)
                    End Try
                End Using
            End Using
            Check("devices:transfer-pool-busy-fallback-to-one",
                  busyOk AndAlso dropOk AndAlso rule10FirstOk AndAlso pinPropagated,
                  $"busy={busyOk}(maxLive={busyMaxLive},disp={busyDisposed}) drop={dropOk} rule10First={rule10FirstOk} pin={pinPropagated}")

            ' 4. Pooled concurrent DownloadWithRetry/UploadWithRetry, 3-attempt reconnect order, orphan cleanup, UncertainPublication.
            Dim concMax = 0
            Dim concNow = 0
            Dim concLive = 0
            Dim concDisposed = 0
            Dim concOpened = 0
            Dim concGate As New Object()
            DeviceSessions.ClientForTest = Function(f, pin)
                                               SyncLock concGate
                                                   concOpened += 1
                                                   concLive += 1
                                               End SyncLock
                                               Dim rootPath = If(f.ResourceId = "r-pool-src", srcRoot, dstRoot)
                                               Return New FaultingDeviceClient(rootPath, Sub()
                                                                                             SyncLock concGate
                                                                                                 concDisposed += 1
                                                                                                 concLive -= 1
                                                                                             End SyncLock
                                                                                         End Sub) With {
                                                   .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                     Dim cur = Interlocked.Increment(concNow)
                                                                     SyncLock concGate
                                                                         If cur > concMax Then concMax = cur
                                                                     End SyncLock
                                                                     Thread.Sleep(25)
                                                                     Try
                                                                         c.Download(entry, target, progress, ct)
                                                                     Finally
                                                                         Interlocked.Decrement(concNow)
                                                                     End Try
                                                                 End Sub}
                                           End Function
            Dim concOk = False
            Dim stagedFiles(3) As String
            Using srcPool As New DeviceTransferPool("r-pool-src", 4)
                Dim dlTasks = Enumerable.Range(1, 4).Select(
                    Function(i) Task.Run(Function()
                                             Return DeviceTransfer.DownloadWithRetry(srcPool, $"f{i}.bin", dlRoot, payload.Length, Nothing, CancellationToken.None)
                                         End Function)).ToArray()
                Task.WaitAll(dlTasks)
                stagedFiles = dlTasks.Select(Function(t) t.Result).ToArray()
                concOk = stagedFiles.All(Function(p) File.Exists(p) AndAlso File.ReadAllBytes(p).SequenceEqual(payload)) AndAlso srcPool.LiveCount <= 4
            End Using
            Using dstPool As New DeviceTransferPool("r-pool-dst", 4)
                Dim ulTasks = Enumerable.Range(1, 4).Select(
                    Function(i) Task.Run(Function()
                                             Return DeviceTransfer.UploadWithRetry(dstPool, stagedFiles(i - 1), $"up{i}.bin", payload.Length, Nothing, CancellationToken.None)
                                         End Function)).ToArray()
                Task.WaitAll(ulTasks)
                concOk = concOk AndAlso ulTasks.All(Function(t) File.ReadAllBytes(Path.Combine(dstRoot, t.Result)).SequenceEqual(payload)) AndAlso
                         Not Directory.EnumerateFiles(dstRoot, "*" & DeviceTransfer.PartSuffix, SearchOption.AllDirectories).Any()
            End Using
            For Each p In stagedFiles
                If Not String.IsNullOrEmpty(p) AndAlso File.Exists(p) Then File.Delete(p)
            Next
            concOk = concOk AndAlso concLive = 0 AndAlso concDisposed = concOpened AndAlso
                     Not Directory.EnumerateFiles(dlRoot, "*" & DeviceTransfer.PartSuffix).Any()

            ' Pooled DownloadWithRetry: 2 Busy failures -> Drop() disposes client 1 before opening client 2.
            Dim dlEvents As New List(Of String)()
            Dim dlConn = 0
            Dim dlAtt = 0
            Dim dlParts As New List(Of String)()
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Dim idNum = Interlocked.Increment(dlConn)
                                               SyncLock dlEvents : dlEvents.Add("open:" & idNum) : End SyncLock
                                               Return New FaultingDeviceClient(srcRoot, Sub()
                                                                                            SyncLock dlEvents : dlEvents.Add("dispose:" & idNum) : End SyncLock
                                                                                        End Sub) With {
                                                   .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                     dlAtt += 1
                                                                     If dlAtt <= 2 Then
                                                                         target.Write(payload, 0, 4096)
                                                                         Throw New DeviceFailure(DeviceFailureKind.Busy, "busy")
                                                                     End If
                                                                     c.Download(entry, target, progress, ct)
                                                                 End Sub}
                                           End Function
            Dim dlRetryOk = False
            Using dlRetryPool As New DeviceTransferPool("r-pool-src", 2)
                Dim part = DeviceTransfer.DownloadWithRetry(dlRetryPool, "f1.bin", dlRoot, payload.Length, Nothing, CancellationToken.None,
                                                            Sub(a, p) dlParts.Add(p))
                dlRetryOk = dlAtt = 3 AndAlso dlConn = 2 AndAlso dlParts.Distinct(StringComparer.OrdinalIgnoreCase).Count() = 3 AndAlso
                            dlEvents.IndexOf("dispose:1") >= 0 AndAlso dlEvents.IndexOf("dispose:1") < dlEvents.IndexOf("open:2") AndAlso
                            File.ReadAllBytes(part).SequenceEqual(payload)
                File.Delete(part)
            End Using
            dlRetryOk = dlRetryOk AndAlso Not Directory.EnumerateFiles(dlRoot, "*" & DeviceTransfer.PartSuffix).Any()

            ' Pooled UploadWithRetry: 2 Busy failures with orphan remote part -> Drop() disposes 1 before 2, orphans cleaned.
            Dim ulEvents As New List(Of String)()
            Dim ulConn = 0
            Dim ulAtt = 0
            Dim ulParts As New List(Of String)()
            Dim ulSrc = Path.Combine(srcRoot, "f1.bin")
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Dim idNum = Interlocked.Increment(ulConn)
                                               SyncLock ulEvents : ulEvents.Add("open:" & idNum) : End SyncLock
                                               Return New FaultingDeviceClient(dstRoot, Sub()
                                                                                            SyncLock ulEvents : ulEvents.Add("dispose:" & idNum) : End SyncLock
                                                                                        End Sub) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   ulAtt += 1
                                                                   ulParts.Add(inner)
                                                                   If ulAtt <= 2 Then
                                                                       Using dst = New FileStream(Path.Combine(dstRoot, inner.Replace("/"c, "\"c)), FileMode.CreateNew, FileAccess.Write)
                                                                           dst.Write(payload, 0, 4096)
                                                                       End Using
                                                                       Throw New DeviceFailure(DeviceFailureKind.Busy, "busy")
                                                                   End If
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub}
                                           End Function
            Dim ulRetryOk = False
            Using ulRetryPool As New DeviceTransferPool("r-pool-dst", 2)
                Dim uploaded = DeviceTransfer.UploadWithRetry(ulRetryPool, ulSrc, "pool-retry.bin", payload.Length, Nothing, CancellationToken.None)
                ulRetryOk = ulAtt = 3 AndAlso ulConn = 2 AndAlso ulParts.Distinct(StringComparer.OrdinalIgnoreCase).Count() = 3 AndAlso
                            ulEvents.IndexOf("dispose:1") >= 0 AndAlso ulEvents.IndexOf("dispose:1") < ulEvents.IndexOf("open:2") AndAlso
                            File.ReadAllBytes(Path.Combine(dstRoot, uploaded)).SequenceEqual(payload) AndAlso
                            Not Directory.EnumerateFiles(dstRoot, "*" & DeviceTransfer.PartSuffix, SearchOption.AllDirectories).Any()
            End Using

            ' Pooled UploadWithRetry: UncertainPublication stops after 1 attempt without duplicating.
            Dim uncAttempts = 0
            Dim uncCaught As DeviceFailure = Nothing
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Return New FaultingDeviceClient(dstRoot) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   uncAttempts += 1
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub,
                                                   .OnRename = Sub(c, fromInner, toInner, n)
                                                                   c.Rename(fromInner, toInner)
                                                                   Throw New DeviceFailure(DeviceFailureKind.Dropped, "ack lost")
                                                               End Sub}
                                           End Function
            Using uncPool As New DeviceTransferPool("r-pool-dst", 2)
                Try
                    DeviceTransfer.UploadWithRetry(uncPool, ulSrc, "pool-unc.bin", payload.Length, Nothing, CancellationToken.None)
                Catch ex As DeviceFailure
                    uncCaught = ex
                End Try
            End Using
            Dim uncOk = uncAttempts = 1 AndAlso uncCaught IsNot Nothing AndAlso uncCaught.UncertainPublication AndAlso
                        File.Exists(Path.Combine(dstRoot, "pool-unc.bin")) AndAlso Not File.Exists(Path.Combine(dstRoot, "pool-unc (2).bin"))

            Check("devices:transfer-pool-retry-and-guards",
                  concOk AndAlso dlRetryOk AndAlso ulRetryOk AndAlso uncOk,
                  $"conc={concOk}(max={concMax},live={concLive}) dlRetry={dlRetryOk}({dlAtt}/{dlConn}/{String.Join(",", dlEvents)}) ulRetry={ulRetryOk}({ulAtt}/{ulConn}/{String.Join(",", ulEvents)}) unc={uncOk}(att={uncAttempts})")
        Finally
            DeviceTransfer.RetryDelay = savedRetryDelay
            DeviceSessions.ResetForTest()
            DeviceSessions.EntryIdForTest = savedEntry
            DeviceSessions.ClientForTest = savedClient
            DeviceSessions.SetFoldersForTest(savedFolders)
        End Try
    End Sub

    Private Sub CheckSmallFilePipeline(root As String)
        Dim base = Path.Combine(root, "devices-pipeline")
        Dim stageRoot = Path.Combine(base, "staging")
        Directory.CreateDirectory(stageRoot)

        Dim savedTemp = CommanderTemp.RootOverride
        Dim savedProbe = DeviceBridge.FreeSpaceProbe
        Dim savedBudget = DeviceBridge.StagingBudgetOverride
        Dim savedThreshold = DeviceBridge.SmallFileThresholdOverride
        Dim savedDelay = DeviceTransfer.RetryDelay
        Dim savedEntry = DeviceSessions.EntryIdForTest
        Dim savedClient = DeviceSessions.ClientForTest
        Dim savedFolders = DeviceSessions.Folders()

        Dim countDeviceCopyDirs = Function() If(Directory.Exists(stageRoot), Directory.GetDirectories(stageRoot, CommanderTemp.DeviceCopyPrefix & "*").Length, 0)
        Dim makePayload = Function(size As Integer, seed As Integer) As Byte()
                              Dim data(size - 1) As Byte
                              For i = 0 To data.Length - 1
                                  data(i) = CByte((i * 31 + seed * 17 + 7) Mod 251)
                              Next
                              Return data
                          End Function
        Dim currentStagedBytes = Function() As Long
                                     If Not Directory.Exists(stageRoot) Then Return 0L
                                     Dim sum = 0L
                                     For Each stageDir In Directory.GetDirectories(stageRoot, CommanderTemp.DeviceCopyPrefix & "*")
                                         For Each f In Directory.GetFiles(stageDir, "*" & DeviceTransfer.PartSuffix)
                                             Try
                                                 sum += New FileInfo(f).Length
                                             Catch
                                             End Try
                                         Next
                                     Next
                                     Return sum
                                 End Function

        Try
            CommanderTemp.RootOverride = stageRoot
            DeviceBridge.FreeSpaceProbe = Function(folder) -1L
            DeviceBridge.StagingBudgetOverride = Nothing
            DeviceBridge.SmallFileThresholdOverride = Nothing
            DeviceTransfer.RetryDelay = Sub(attempt, ct) ct.ThrowIfCancellationRequested()
            DeviceSessions.ResetForTest()
            DeviceSessions.EntryIdForTest = "entry-pipeline"
            DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {
                New DeviceFolder With {.ResourceId = "r-pipe-src", .DeviceId = "d-pipe-src", .DeviceName = "SRC", .Name = "Share", .IsOnline = True},
                New DeviceFolder With {.ResourceId = "r-pipe-dst", .DeviceId = "d-pipe-dst", .DeviceName = "DST", .Name = "Share", .IsOnline = True}})

            ' 1. Receive and send overlap concurrently across bounded lanes (<= 4).
            Dim ovSrc = Path.Combine(base, "ov-src")
            Dim ovDst = Path.Combine(base, "ov-dst")
            Directory.CreateDirectory(ovSrc)
            Directory.CreateDirectory(ovDst)
            Dim ovNames(5) As String
            Dim ovData As New Dictionary(Of String, Byte())(StringComparer.Ordinal)
            For i = 0 To 5
                Dim name = $"ov-{i + 1:00}.bin"
                ovNames(i) = name
                Dim bytes = makePayload(32 * 1024, i + 1)
                ovData(name) = bytes
                File.WriteAllBytes(Path.Combine(ovSrc, name), bytes)
            Next
            Dim ovActiveDl = 0
            Dim ovActiveUl = 0
            Dim ovMaxDl = 0
            Dim ovMaxUl = 0
            Dim ovSawOverlap = False
            Dim ovGate As New Object()
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-pipe-src" Then
                                                   Return New FaultingDeviceClient(ovSrc) With {
                                                       .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                         Dim dlNow = Interlocked.Increment(ovActiveDl)
                                                                         SyncLock ovGate
                                                                             If dlNow > ovMaxDl Then ovMaxDl = dlNow
                                                                             If Volatile.Read(ovActiveUl) > 0 Then ovSawOverlap = True
                                                                         End SyncLock
                                                                         Thread.Sleep(35)
                                                                         Try
                                                                             c.Download(entry, target, progress, ct)
                                                                         Finally
                                                                             Interlocked.Decrement(ovActiveDl)
                                                                         End Try
                                                                     End Sub}
                                               End If
                                               Return New FaultingDeviceClient(ovDst) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   Dim ulNow = Interlocked.Increment(ovActiveUl)
                                                                   SyncLock ovGate
                                                                       If ulNow > ovMaxUl Then ovMaxUl = ulNow
                                                                       If Volatile.Read(ovActiveDl) > 0 Then ovSawOverlap = True
                                                                   End SyncLock
                                                                   Thread.Sleep(35)
                                                                   Try
                                                                       c.Upload(source, inner, progress, ct)
                                                                   Finally
                                                                       Interlocked.Decrement(ovActiveUl)
                                                                   End Try
                                                               End Sub}
                                           End Function
            Dim ovTransfer As New DeviceTransfer()
            Dim ovOk = DeviceBridge.Copy(DevicePlace.PathOf("r-pipe-src"), DevicePlace.PathOf("r-pipe-dst"), ovNames, False, Nothing, ovTransfer, CancellationToken.None)
            Dim ovIntegrity = ovNames.All(Function(nm) File.Exists(Path.Combine(ovDst, nm)) AndAlso File.ReadAllBytes(Path.Combine(ovDst, nm)).SequenceEqual(ovData(nm)))
            Check("devices:pipeline-receive-send-overlap",
                  ovOk AndAlso ovSawOverlap AndAlso ovMaxDl >= 2 AndAlso ovMaxDl <= 4 AndAlso ovMaxUl >= 2 AndAlso ovMaxUl <= 4 AndAlso
                  ovIntegrity AndAlso ovTransfer.Done = 6 AndAlso countDeviceCopyDirs() = 0,
                  $"ok={ovOk} overlap={ovSawOverlap} maxDl={ovMaxDl} maxUl={ovMaxUl} intact={ovIntegrity} done={ovTransfer.Done} dirs={countDeviceCopyDirs()}")

            ' 2. 16 small files transfer significantly faster than serial floor (800 ms) with monotonic progress and intact bytes.
            Dim spSrc = Path.Combine(base, "sp-src")
            Dim spDst = Path.Combine(base, "sp-dst")
            Directory.CreateDirectory(spSrc)
            Directory.CreateDirectory(spDst)
            Dim spNames(15) As String
            Dim spData As New Dictionary(Of String, Byte())(StringComparer.Ordinal)
            For i = 0 To 15
                Dim name = $"sp-{i + 1:00}.bin"
                spNames(i) = name
                Dim bytes = makePayload(16 * 1024, i + 100)
                spData(name) = bytes
                File.WriteAllBytes(Path.Combine(spSrc, name), bytes)
            Next
            DeviceSessions.Drop("r-pipe-src") : DeviceSessions.Drop("r-pipe-dst")
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-pipe-src" Then
                                                   Return New FaultingDeviceClient(spSrc) With {
                                                       .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                         Thread.Sleep(25)
                                                                         c.Download(entry, target, progress, ct)
                                                                     End Sub}
                                               End If
                                               Return New FaultingDeviceClient(spDst) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   Thread.Sleep(25)
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub}
                                           End Function
            Dim spTransfer As New DeviceTransfer()
            Dim spPcts As New List(Of Integer)()
            Dim spPctGate As New Object()
            AddHandler spTransfer.Progressed, Sub()
                                                  Dim p = spTransfer.Percent
                                                  If p >= 0 Then
                                                      SyncLock spPctGate
                                                          spPcts.Add(p)
                                                      End SyncLock
                                                  End If
                                              End Sub
            Dim sw = Stopwatch.StartNew()
            Dim spOk = DeviceBridge.Copy(DevicePlace.PathOf("r-pipe-src"), DevicePlace.PathOf("r-pipe-dst"), spNames, False, Nothing, spTransfer, CancellationToken.None)
            sw.Stop()
            Dim spMono = spPcts.Count > 2 AndAlso spPcts(0) = 0 AndAlso spPcts.Any(Function(p) p > 0 AndAlso p < 100) AndAlso spPcts(spPcts.Count - 1) = 100
            For i = 1 To spPcts.Count - 1
                If spPcts(i) < spPcts(i - 1) OrElse spPcts(i) < 0 OrElse spPcts(i) > 100 Then spMono = False
            Next
            Dim spIntegrity = spNames.All(Function(nm) File.Exists(Path.Combine(spDst, nm)) AndAlso File.ReadAllBytes(Path.Combine(spDst, nm)).SequenceEqual(spData(nm)))
            Check("devices:pipeline-small-files-speedup-and-integrity",
                  spOk AndAlso sw.ElapsedMilliseconds < 480 AndAlso spIntegrity AndAlso spTransfer.Done = 16 AndAlso
                  spTransfer.BytesDone = spTransfer.BytesTotal AndAlso spMono AndAlso countDeviceCopyDirs() = 0,
                  $"ok={spOk} ms={sw.ElapsedMilliseconds} intact={spIntegrity} done={spTransfer.Done} bd={spTransfer.BytesDone}/{spTransfer.BytesTotal} mono={spMono} dirs={countDeviceCopyDirs()}")

            ' 3. Cancel mid-pipeline leaves zero device-copy-* dirs, zero remote .filedo-part files, and zero leaked pool sessions.
            Dim cnSrc = Path.Combine(base, "cn-src")
            Dim cnDst = Path.Combine(base, "cn-dst")
            Directory.CreateDirectory(cnSrc)
            Directory.CreateDirectory(cnDst)
            Dim cnNames(11) As String
            For i = 0 To 11
                Dim name = $"cn-{i + 1:00}.bin"
                cnNames(i) = name
                File.WriteAllBytes(Path.Combine(cnSrc, name), makePayload(32 * 1024, i + 200))
            Next
            Dim cnSrcOpened = 0
            Dim cnSrcLive = 0
            Dim cnDstOpened = 0
            Dim cnDstDisposed = 0
            Dim cnDstLive = 0
            Dim cnCancelOnce = 0
            Using cnCts As New CancellationTokenSource()
                DeviceSessions.Drop("r-pipe-src") : DeviceSessions.Drop("r-pipe-dst")
                DeviceSessions.ClientForTest = Function(f, pin)
                                                   If f.ResourceId = "r-pipe-src" Then
                                                       Interlocked.Increment(cnSrcOpened)
                                                       Interlocked.Increment(cnSrcLive)
                                                       Return New FaultingDeviceClient(cnSrc, Sub() Interlocked.Decrement(cnSrcLive)) With {
                                                           .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                             If ct.WaitHandle.WaitOne(40) Then ct.ThrowIfCancellationRequested()
                                                                             c.Download(entry, target, progress, ct)
                                                                         End Sub}
                                                   End If
                                                   Interlocked.Increment(cnDstOpened)
                                                   Interlocked.Increment(cnDstLive)
                                                   Return New FaultingDeviceClient(cnDst, Sub()
                                                                                                Interlocked.Increment(cnDstDisposed)
                                                                                                Interlocked.Decrement(cnDstLive)
                                                                                            End Sub) With {
                                                       .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                       If Interlocked.Exchange(cnCancelOnce, 1) = 0 Then cnCts.Cancel()
                                                                       If ct.WaitHandle.WaitOne(40) Then ct.ThrowIfCancellationRequested()
                                                                       c.Upload(source, inner, progress, ct)
                                                                   End Sub}
                                               End Function
                Dim cnTransfer As New DeviceTransfer()
                Dim cnOk = DeviceBridge.Copy(DevicePlace.PathOf("r-pipe-src"), DevicePlace.PathOf("r-pipe-dst"), cnNames, False, Nothing, cnTransfer, cnCts.Token)
                Dim cnPartLeft = Directory.EnumerateFiles(cnDst, "*" & DeviceTransfer.PartSuffix, SearchOption.AllDirectories).Any()
                Dim cnSrcLiveBeforeDrop = Volatile.Read(cnSrcLive)
                Dim cnDstLiveAfter = Volatile.Read(cnDstLive)
                Dim cnDstDispAfter = Volatile.Read(cnDstDisposed)
                DeviceSessions.Drop("r-pipe-src") : DeviceSessions.Drop("r-pipe-dst")
                Dim cnSrcLiveAfterDrop = Volatile.Read(cnSrcLive)
                Check("devices:pipeline-cancel-mid-flight-clean",
                      Not cnOk AndAlso countDeviceCopyDirs() = 0 AndAlso Not cnPartLeft AndAlso
                      cnDstLiveAfter = 0 AndAlso cnDstDispAfter = cnDstOpened AndAlso
                      cnSrcOpened >= 3 AndAlso cnSrcLiveBeforeDrop <= 1 AndAlso cnSrcLiveAfterDrop = 0 AndAlso
                      cnTransfer.Unfinished.Count > 0,
                      $"ok={cnOk} dirs={countDeviceCopyDirs()} parts={cnPartLeft} dstLive={cnDstLiveAfter} dstDisp={cnDstDispAfter}/{cnDstOpened} srcOpen={cnSrcOpened} srcLive={cnSrcLiveBeforeDrop}/{cnSrcLiveAfterDrop} unfin={cnTransfer.Unfinished.Count}")
            End Using

            ' 4. Partial failure preserves exact per-plan move semantics and UncertainPublication aborts safely.
            Dim pfSrc = Path.Combine(base, "pf-src")
            Dim pfDst = Path.Combine(base, "pf-dst")
            Directory.CreateDirectory(Path.Combine(pfSrc, "good-dir"))
            Directory.CreateDirectory(Path.Combine(pfSrc, "bad-dir"))
            Directory.CreateDirectory(pfDst)
            Dim failPayload = makePayload(20 * 1024 + 333, 999)
            For i = 1 To 4
                File.WriteAllBytes(Path.Combine(pfSrc, "good-dir", $"g{i}.bin"), makePayload(16 * 1024, i + 300))
                If i = 3 Then
                    File.WriteAllBytes(Path.Combine(pfSrc, "bad-dir", "fail.bin"), failPayload)
                Else
                    File.WriteAllBytes(Path.Combine(pfSrc, "bad-dir", $"b{i}.bin"), makePayload(16 * 1024, i + 350))
                End If
            Next
            DeviceSessions.Drop("r-pipe-src") : DeviceSessions.Drop("r-pipe-dst")
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-pipe-src" Then Return New FaultingDeviceClient(pfSrc)
                                               Return New FaultingDeviceClient(pfDst) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   If source.CanSeek AndAlso source.Length = CLng(failPayload.Length) Then
                                                                       Throw New DeviceFailure(DeviceFailureKind.NoSpace, "disk full")
                                                                   End If
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub}
                                           End Function
            Dim pfTransfer As New DeviceTransfer()
            Dim pfOk = DeviceBridge.Copy(DevicePlace.PathOf("r-pipe-src"), DevicePlace.PathOf("r-pipe-dst"), {"good-dir", "bad-dir"}, True, Nothing, pfTransfer, CancellationToken.None)
            Dim pfGoodMoved = Not Directory.Exists(Path.Combine(pfSrc, "good-dir")) AndAlso
                              Enumerable.Range(1, 4).All(Function(i) File.Exists(Path.Combine(pfDst, "good-dir", $"g{i}.bin")))
            Dim pfBadKept = Directory.Exists(Path.Combine(pfSrc, "bad-dir")) AndAlso
                            File.Exists(Path.Combine(pfSrc, "bad-dir", "b1.bin")) AndAlso
                            File.Exists(Path.Combine(pfSrc, "bad-dir", "b2.bin")) AndAlso
                            File.Exists(Path.Combine(pfSrc, "bad-dir", "fail.bin")) AndAlso
                            File.Exists(Path.Combine(pfSrc, "bad-dir", "b4.bin"))
            Dim pfFailNamed = pfTransfer.Failures.Count = 1 AndAlso
                              pfTransfer.Failures(0).RelativePath = "bad-dir/fail.bin" AndAlso
                              pfTransfer.Failures(0).Kind = DeviceFailureKind.NoSpace
            Dim pfClean = countDeviceCopyDirs() = 0 AndAlso
                          Not Directory.EnumerateFiles(pfDst, "*" & DeviceTransfer.PartSuffix, SearchOption.AllDirectories).Any()

            ' 4b. UncertainPublication during pipelined move stops without duplicating and leaks zero destination pool clients.
            Dim unSrc = Path.Combine(base, "un-src")
            Dim unDst = Path.Combine(base, "un-dst")
            Directory.CreateDirectory(Path.Combine(unSrc, "unc-dir"))
            Directory.CreateDirectory(unDst)
            Dim uncPayload = makePayload(24 * 1024 + 111, 444)
            File.WriteAllBytes(Path.Combine(unSrc, "unc-dir", "u1.bin"), uncPayload)
            File.WriteAllBytes(Path.Combine(unSrc, "unc-dir", "u2.bin"), makePayload(16 * 1024, 445))
            Dim unDstLive = 0
            Dim unDstOpened = 0
            Dim unDstDisposed = 0
            DeviceSessions.Drop("r-pipe-src") : DeviceSessions.Drop("r-pipe-dst")
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-pipe-src" Then Return New FaultingDeviceClient(unSrc)
                                               Interlocked.Increment(unDstOpened)
                                               Interlocked.Increment(unDstLive)
                                               Return New FaultingDeviceClient(unDst, Sub()
                                                                                            Interlocked.Increment(unDstDisposed)
                                                                                            Interlocked.Decrement(unDstLive)
                                                                                        End Sub) With {
                                                   .OnRename = Sub(c, fromInner, toInner, n)
                                                                   Dim isUnc = String.Equals(Path.GetFileName(toInner.Replace("/"c, "\"c)), "u1.bin", StringComparison.OrdinalIgnoreCase)
                                                                   c.Rename(fromInner, toInner)
                                                                   If isUnc Then Throw New DeviceFailure(DeviceFailureKind.Dropped, "ack lost")
                                                               End Sub}
                                           End Function
            Dim unTransfer As New DeviceTransfer()
            Dim unOk = DeviceBridge.Copy(DevicePlace.PathOf("r-pipe-src"), DevicePlace.PathOf("r-pipe-dst"), {"unc-dir"}, True, Nothing, unTransfer, CancellationToken.None)
            Dim unDstLiveBeforeDrop = Volatile.Read(unDstLive)
            DeviceSessions.Drop("r-pipe-dst")
            Dim unDstLiveAfterDrop = Volatile.Read(unDstLive)
            Dim unDstDispAfterDrop = Volatile.Read(unDstDisposed)
            Dim unSafe = Not unOk AndAlso unTransfer.Broke IsNot Nothing AndAlso unTransfer.Broke.UncertainPublication AndAlso
                         Not File.Exists(Path.Combine(unDst, "unc-dir", "u1 (2).bin")) AndAlso
                         File.Exists(Path.Combine(unSrc, "unc-dir", "u1.bin")) AndAlso
                         countDeviceCopyDirs() = 0 AndAlso unDstLiveBeforeDrop <= 1 AndAlso unDstLiveAfterDrop = 0 AndAlso unDstDispAfterDrop = unDstOpened
            Check("devices:pipeline-partial-failure-and-move-semantics",
                  Not pfOk AndAlso pfGoodMoved AndAlso pfBadKept AndAlso pfFailNamed AndAlso pfClean AndAlso unSafe,
                  $"pfOk={pfOk} goodMoved={pfGoodMoved} badKept={pfBadKept} failNamed={pfFailNamed} clean={pfClean} unSafe={unSafe}(dstLive={unDstLiveBeforeDrop}/{unDstLiveAfterDrop},disp={unDstDispAfterDrop}/{unDstOpened})")

            ' 5a. Staging byte budget caps peak in-flight .filedo-part bytes.
            Dim bgSrc = Path.Combine(base, "bg-src")
            Dim bgDst = Path.Combine(base, "bg-dst")
            Directory.CreateDirectory(bgSrc)
            Directory.CreateDirectory(bgDst)
            Dim bgNames(7) As String
            Dim bgData As New Dictionary(Of String, Byte())(StringComparer.Ordinal)
            For i = 0 To 7
                Dim name = $"bg-{i + 1:00}.bin"
                bgNames(i) = name
                Dim bytes = makePayload(32 * 1024, i + 500)
                bgData(name) = bytes
                File.WriteAllBytes(Path.Combine(bgSrc, name), bytes)
            Next
            Dim peakStaged As Long = 0
            Dim recordPeak = Sub()
                                 Dim cur = currentStagedBytes()
                                 Dim prev = Interlocked.Read(peakStaged)
                                 While cur > prev
                                     Dim seen = Interlocked.CompareExchange(peakStaged, cur, prev)
                                     If seen = prev Then Exit While
                                     prev = seen
                                 End While
                             End Sub
            DeviceBridge.StagingBudgetOverride = 96L * 1024L
            DeviceSessions.Drop("r-pipe-src") : DeviceSessions.Drop("r-pipe-dst")
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-pipe-src" Then
                                                   Return New FaultingDeviceClient(bgSrc) With {
                                                       .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                         recordPeak()
                                                                         c.Download(entry, target, progress, ct)
                                                                         target.Flush()
                                                                         recordPeak()
                                                                         Thread.Sleep(20)
                                                                     End Sub}
                                               End If
                                               Return New FaultingDeviceClient(bgDst) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   recordPeak()
                                                                   Thread.Sleep(25)
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub}
                                           End Function
            Dim bgTransfer As New DeviceTransfer()
            Dim bgOk = DeviceBridge.Copy(DevicePlace.PathOf("r-pipe-src"), DevicePlace.PathOf("r-pipe-dst"), bgNames, False, Nothing, bgTransfer, CancellationToken.None)
            Dim bgIntact = bgNames.All(Function(nm) File.Exists(Path.Combine(bgDst, nm)) AndAlso File.ReadAllBytes(Path.Combine(bgDst, nm)).SequenceEqual(bgData(nm)))
            DeviceBridge.StagingBudgetOverride = Nothing

            ' 5b. Files above SmallFileThresholdBytes run strictly serially (max 1 active across both legs).
            Dim lgSrc = Path.Combine(base, "lg-src")
            Dim lgDst = Path.Combine(base, "lg-dst")
            Directory.CreateDirectory(lgSrc)
            Directory.CreateDirectory(lgDst)
            Dim lgNames(2) As String
            Dim lgData As New Dictionary(Of String, Byte())(StringComparer.Ordinal)
            For i = 0 To 2
                Dim name = $"lg-{i + 1:00}.bin"
                lgNames(i) = name
                Dim bytes = makePayload(32 * 1024, i + 600)
                lgData(name) = bytes
                File.WriteAllBytes(Path.Combine(lgSrc, name), bytes)
            Next
            Dim lgActive = 0
            Dim lgMax = 0
            Dim lgGate As New Object()
            DeviceBridge.SmallFileThresholdOverride = 24L * 1024L
            DeviceSessions.Drop("r-pipe-src") : DeviceSessions.Drop("r-pipe-dst")
            DeviceSessions.ClientForTest = Function(f, pin)
                                               If f.ResourceId = "r-pipe-src" Then
                                                   Return New FaultingDeviceClient(lgSrc) With {
                                                       .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                         Dim cur = Interlocked.Increment(lgActive)
                                                                         SyncLock lgGate
                                                                             If cur > lgMax Then lgMax = cur
                                                                         End SyncLock
                                                                         Thread.Sleep(25)
                                                                         Try
                                                                             c.Download(entry, target, progress, ct)
                                                                         Finally
                                                                             Interlocked.Decrement(lgActive)
                                                                         End Try
                                                                     End Sub}
                                               End If
                                               Return New FaultingDeviceClient(lgDst) With {
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   Dim cur = Interlocked.Increment(lgActive)
                                                                   SyncLock lgGate
                                                                       If cur > lgMax Then lgMax = cur
                                                                   End SyncLock
                                                                   Thread.Sleep(25)
                                                                   Try
                                                                       c.Upload(source, inner, progress, ct)
                                                                   Finally
                                                                       Interlocked.Decrement(lgActive)
                                                                   End Try
                                                               End Sub}
                                           End Function
            Dim lgTransfer As New DeviceTransfer()
            Dim lgOk = DeviceBridge.Copy(DevicePlace.PathOf("r-pipe-src"), DevicePlace.PathOf("r-pipe-dst"), lgNames, False, Nothing, lgTransfer, CancellationToken.None)
            Dim lgIntact = lgNames.All(Function(nm) File.Exists(Path.Combine(lgDst, nm)) AndAlso File.ReadAllBytes(Path.Combine(lgDst, nm)).SequenceEqual(lgData(nm)))
            Check("devices:pipeline-budget-bound-and-large-file-serial",
                  bgOk AndAlso bgIntact AndAlso peakStaged <= 96L * 1024L AndAlso
                  lgOk AndAlso lgIntact AndAlso lgMax = 1 AndAlso countDeviceCopyDirs() = 0,
                  $"bg={bgOk}(intact={bgIntact},peak={peakStaged}/{96L * 1024L}) lg={lgOk}(intact={lgIntact},max={lgMax}) dirs={countDeviceCopyDirs()}")
        Finally
            DeviceBridge.StagingBudgetOverride = savedBudget
            DeviceBridge.SmallFileThresholdOverride = savedThreshold
            DeviceBridge.FreeSpaceProbe = savedProbe
            CommanderTemp.RootOverride = savedTemp
            DeviceTransfer.RetryDelay = savedDelay
            DeviceSessions.ResetForTest()
            DeviceSessions.EntryIdForTest = savedEntry
            DeviceSessions.ClientForTest = savedClient
            DeviceSessions.SetFoldersForTest(savedFolders)
        End Try
    End Sub

    Private NotInheritable Class FakePeerCopyTransport
        Implements IDevicePeerCopyTransport

        Public CommandsByDevice As New Dictionary(Of String, IReadOnlyList(Of ExchangeKitRemoteCommand))(StringComparer.Ordinal)
        Public StartHandler As Func(Of String, String, RemoteControlPeerCopyStartRequest, String, Boolean, RemoteControlPeerCopyStartResult)
        Public StatusPageHandler As Func(Of String, String, RemoteControlPeerCopyStatusRequest, CancellationToken, RemoteControlPeerCopyStatusResult)
        Public CollectStatusHandler As Func(Of String, String, String, RemoteControlPeerCopyStatusResult)
        Public CancelHandler As Func(Of String, String, String, RemoteControlPeerCopyCancelResult)

        Public StartCalls As Integer
        Public LastSourceAdvertisesPush As Boolean
        Public LastStartDestinationId As String = ""
        Public LastStartRequest As RemoteControlPeerCopyStartRequest
        Public StatusExecutorIds As New List(Of String)()
        Public CancelCalls As New List(Of Tuple(Of String, String))()

        Public Function GetRemoteCommandsAsync(entryId As String, targetDeviceId As String, timeoutMs As Integer, lang As String,
                                               ct As CancellationToken) As Task(Of IReadOnlyList(Of ExchangeKitRemoteCommand)) Implements IDevicePeerCopyTransport.GetRemoteCommandsAsync
            Dim list As IReadOnlyList(Of ExchangeKitRemoteCommand) = Nothing
            If CommandsByDevice.TryGetValue(targetDeviceId, list) Then Return Task.FromResult(list)
            Return Task.FromResult(Of IReadOnlyList(Of ExchangeKitRemoteCommand))(Array.Empty(Of ExchangeKitRemoteCommand)())
        End Function

        Public Function StartPeerCopyAsync(entryId As String, destinationDeviceId As String, request As RemoteControlPeerCopyStartRequest,
                                           timeoutMs As Integer, sourceDeviceId As String, sourceAdvertisesPush As Boolean,
                                           ct As CancellationToken) As Task(Of RemoteControlPeerCopyStartResult) Implements IDevicePeerCopyTransport.StartPeerCopyAsync
            StartCalls += 1
            LastStartDestinationId = destinationDeviceId
            LastStartRequest = request
            LastSourceAdvertisesPush = sourceAdvertisesPush
            If StartHandler IsNot Nothing Then
                Return Task.FromResult(StartHandler.Invoke(entryId, destinationDeviceId, request, sourceDeviceId, sourceAdvertisesPush))
            End If
            Return Task.FromResult(Of RemoteControlPeerCopyStartResult)(Nothing)
        End Function

        Public Function GetPeerCopyStatusAsync(entryId As String, executorDeviceId As String, request As RemoteControlPeerCopyStatusRequest,
                                               timeoutMs As Integer, ct As CancellationToken) As Task(Of RemoteControlPeerCopyStatusResult) Implements IDevicePeerCopyTransport.GetPeerCopyStatusAsync
            StatusExecutorIds.Add(executorDeviceId)
            If StatusPageHandler IsNot Nothing Then
                Return Task.FromResult(StatusPageHandler.Invoke(entryId, executorDeviceId, request, ct))
            End If
            Return Task.FromResult(Of RemoteControlPeerCopyStatusResult)(Nothing)
        End Function

        Public Function CollectPeerCopyStatusAsync(entryId As String, executorDeviceId As String, jobId As String, timeoutMs As Integer,
                                                   pageLimit As Integer, ct As CancellationToken) As Task(Of RemoteControlPeerCopyStatusResult) Implements IDevicePeerCopyTransport.CollectPeerCopyStatusAsync
            StatusExecutorIds.Add(executorDeviceId)
            If CollectStatusHandler IsNot Nothing Then
                Return Task.FromResult(CollectStatusHandler.Invoke(entryId, executorDeviceId, jobId))
            End If
            Return Task.FromResult(Of RemoteControlPeerCopyStatusResult)(Nothing)
        End Function

        Public Function CancelPeerCopyAsync(entryId As String, executorDeviceId As String, jobId As String, timeoutMs As Integer,
                                            ct As CancellationToken) As Task(Of RemoteControlPeerCopyCancelResult) Implements IDevicePeerCopyTransport.CancelPeerCopyAsync
            CancelCalls.Add(Tuple.Create(executorDeviceId, jobId))
            If CancelHandler IsNot Nothing Then
                Return Task.FromResult(CancelHandler.Invoke(entryId, executorDeviceId, jobId))
            End If
            Return Task.FromResult(New RemoteControlPeerCopyCancelResult(True, jobId, True, RemoteControlStatus.Done, 0, ""))
        End Function
    End Class

    Private Function MakePeerCopyCommands(supportsPull As Boolean, supportsPush As Boolean) As IReadOnlyList(Of ExchangeKitRemoteCommand)
        If Not supportsPull AndAlso Not supportsPush Then Return Array.Empty(Of ExchangeKitRemoteCommand)()
        Dim dirs As New List(Of String)()
        If supportsPull Then dirs.Add(RemoteControlPeerCopyLimits.DirectionPull)
        If supportsPush Then dirs.Add(RemoteControlPeerCopyLimits.DirectionPush)
        Dim verb As New RemoteControlOfferedVerb(
            RemoteControlPeerCopyVerbs.Start,
            "Direct peer copy",
            RemoteControlRisk.WritesUserData,
            RemoteControlConfirm.Grant,
            {"direction"},
            25000,
            args:={New RemoteControlOfferedArg("direction", "enum", False, "Direction", dirs)},
            remoteTitle:="Direct peer copy",
            remoteAccess:="always")
        Dim ctor = GetType(ExchangeKitRemoteCommand).GetConstructor(
            Reflection.BindingFlags.Instance Or Reflection.BindingFlags.NonPublic,
            Nothing,
            {GetType(RemoteControlOfferedVerb)},
            Nothing)
        Return New List(Of ExchangeKitRemoteCommand) From {DirectCast(ctor.Invoke({verb}), ExchangeKitRemoteCommand)}
    End Function

    Private Function MakePeerCopyStatus(jobId As String, state As RemoteControlPeerCopyState,
                                        filesDone As Long, filesTotal As Long, bytesDone As Long, bytesTotal As Long,
                                        Optional direction As String = "pull",
                                        Optional completed As IEnumerable(Of RemoteControlPeerCopyCompletedItem) = Nothing,
                                        Optional failures As IEnumerable(Of RemoteControlPeerCopyFailure) = Nothing,
                                        Optional jobReason As String = "",
                                        Optional moreCompleted As Boolean = False,
                                        Optional moreFailures As Boolean = False,
                                        Optional succeeded As Boolean = True,
                                        Optional status As RemoteControlStatus = RemoteControlStatus.Done,
                                        Optional reason As String = "",
                                        Optional fallback As RemoteControlPeerCopyFallback = Nothing) As RemoteControlPeerCopyStatusResult
        Dim completedList = If(completed, Array.Empty(Of RemoteControlPeerCopyCompletedItem)()).ToList()
        Dim failureList = If(failures, Array.Empty(Of RemoteControlPeerCopyFailure)()).ToList()
        Return New RemoteControlPeerCopyStatusResult(
            succeeded, status, If(succeeded, 0, 1), reason,
            jobId, state, RemoteControlPeerCopyStates.Token(state), direction, RemoteControlPeerCopyLimits.TransportDirect,
            filesDone, filesTotal, bytesDone, bytesTotal, "",
            completedList.Count, failureList.Count, completedList, moreCompleted,
            failureList, moreFailures, jobReason, "", "", fallback)
    End Function

    ' FILEDO-1929 / DEVICE-EXCHANGE 1.54 item JU / REMOTE-CONTROL 0.38 rule 38:
    ' deterministic direct peer-to-peer copy dispatch, push retry, progress/cancel/partial failure,
    ' verified-only Move cleanup, host-key-mismatch hard stop, lost status safety, and relay fallback.
    Private Sub CheckDirectPeerCopy(root As String)
        Dim base = Path.Combine(root, "devices-peercopy")
        Dim stageRoot = Path.Combine(base, "staging")
        Directory.CreateDirectory(stageRoot)

        Dim savedTemp = CommanderTemp.RootOverride
        Dim savedProbe = DeviceBridge.FreeSpaceProbe
        Dim savedDelay = DeviceTransfer.RetryDelay
        Dim savedPollDelay = DevicePeerCopy.PollDelayForTest
        Dim savedTransport = DevicePeerCopy.TransportForTest
        Dim savedEntry = DeviceSessions.EntryIdForTest
        Dim savedClient = DeviceSessions.ClientForTest
        Dim savedFolders = DeviceSessions.Folders()

        Dim countStageEntries = Function() If(Directory.Exists(stageRoot), Directory.EnumerateFileSystemEntries(stageRoot).Count(), 0)

        Try
            CommanderTemp.RootOverride = stageRoot
            DeviceTransfer.RetryDelay = Sub(attempt, ct) ct.ThrowIfCancellationRequested()
            DevicePeerCopy.PollDelayForTest = Sub(ms, ct) ct.ThrowIfCancellationRequested()
            DeviceSessions.ResetForTest()
            DeviceSessions.EntryIdForTest = "entry-peercopy"
            DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {
                New DeviceFolder With {.ResourceId = "r-pc-src", .DeviceId = "d-src", .DeviceName = "SRC-PC", .Name = "Share", .IsOnline = True, .RecycleBin = True},
                New DeviceFolder With {.ResourceId = "r-pc-dst", .DeviceId = "d-dst", .DeviceName = "DST-PC", .Name = "Share", .IsOnline = True}})

            ' 1. Direct target-pull happy path: non-overwriting targetName, monotonic progress, zero local staging, Move with RecycleBin.
            Dim d1Src = Path.Combine(base, "d1-src")
            Dim d1Dst = Path.Combine(base, "d1-dst")
            Directory.CreateDirectory(Path.Combine(d1Src, "trip"))
            Directory.CreateDirectory(d1Dst)
            File.WriteAllText(Path.Combine(d1Src, "alpha.txt"), "alpha")
            File.WriteAllText(Path.Combine(d1Src, "trip", "p1.jpg"), "photo1")
            Dim relayCalls1 = 0
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Return New FaultingDeviceClient(If(f.ResourceId = "r-pc-src", d1Src, d1Dst)) With {
                                                   .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                     Interlocked.Increment(relayCalls1)
                                                                     c.Download(entry, target, progress, ct)
                                                                 End Sub,
                                                   .OnUpload = Sub(c, source, inner, progress, ct, n)
                                                                   Interlocked.Increment(relayCalls1)
                                                                   c.Upload(source, inner, progress, ct)
                                                               End Sub}
                                           End Function
            DeviceBridge.FreeSpaceProbe = Function(folder) 0L
            Dim t1 As New FakePeerCopyTransport()
            t1.CommandsByDevice("d-dst") = MakePeerCopyCommands(True, False)
            t1.CommandsByDevice("d-src") = MakePeerCopyCommands(True, False)
            Dim t1Poll = 0
            t1.StartHandler = Function(eId, dstId, req, srcId, srcPush)
                                  Return New RemoteControlPeerCopyStartResult(
                                      True, req.JobId, RemoteControlPeerCopyState.Running, "pull", "direct", dstId,
                                      False, RemoteControlStatus.Accepted, 0, "",
                                      New RemoteControlPeerCopyFallback(RemoteControlPeerCopyFallbackAction.None), Nothing)
                              End Function
            t1.StatusPageHandler = Function(eId, execId, req, ct)
                                       t1Poll += 1
                                       If t1Poll = 1 Then Return MakePeerCopyStatus(req.JobId, RemoteControlPeerCopyState.Running, 1, 2, 50, 100)
                                       Return MakePeerCopyStatus(req.JobId, RemoteControlPeerCopyState.Done, 2, 2, 100, 100)
                                   End Function
            t1.CollectStatusHandler = Function(eId, execId, jobId)
                                          Return MakePeerCopyStatus(jobId, RemoteControlPeerCopyState.Done, 2, 2, 100, 100,
                                                            completed:={
                                                                New RemoteControlPeerCopyCompletedItem("alpha.txt", "alpha (2).txt", 1, 40, True),
                                                                New RemoteControlPeerCopyCompletedItem("trip", "trip", 1, 60, True)})
                                      End Function
            DevicePeerCopy.TransportForTest = t1
            Dim r1 As New DeviceTransfer()
            Dim pcts1 As New List(Of Integer)()
            AddHandler r1.Progressed, Sub()
                                          If r1.Percent >= 0 Then pcts1.Add(r1.Percent)
                                      End Sub
            Dim ok1 = DeviceBridge.Copy(DevicePlace.PathOf("r-pc-src"), DevicePlace.PathOf("r-pc-dst"), {"alpha.txt", "trip"}, True, Nothing, r1, CancellationToken.None)
            Dim mono1 = pcts1.Count >= 3 AndAlso pcts1(0) = 0 AndAlso pcts1.Any(Function(p) p > 0 AndAlso p < 100) AndAlso pcts1(pcts1.Count - 1) = 100
            For i = 1 To pcts1.Count - 1
                If pcts1(i) < pcts1(i - 1) Then mono1 = False
            Next
            Check("devices:peer-copy-direct-pull-and-move",
                  ok1 AndAlso relayCalls1 = 0 AndAlso countStageEntries() = 0 AndAlso mono1 AndAlso
                  r1.Copied.Contains("alpha (2).txt") AndAlso r1.Copied.Contains("trip") AndAlso
                  Not File.Exists(Path.Combine(d1Src, "alpha.txt")) AndAlso Not Directory.Exists(Path.Combine(d1Src, "trip")),
                  $"ok={ok1} relay={relayCalls1} stage={countStageEntries()} mono={mono1} copied={String.Join(",", r1.Copied)} prob={String.Join(";", r1.Problems)}")

            ' 2. Optional push retry when source advertises push.
            Dim d2Src = Path.Combine(base, "d2-src")
            Directory.CreateDirectory(d2Src)
            File.WriteAllText(Path.Combine(d2Src, "push.txt"), "push")
            DeviceSessions.Drop("r-pc-src") : DeviceSessions.Drop("r-pc-dst")
            Dim relayCalls2 = 0
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Return New FaultingDeviceClient(If(f.ResourceId = "r-pc-src", d2Src, d1Dst)) With {
                                                   .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                     Interlocked.Increment(relayCalls2)
                                                                     c.Download(entry, target, progress, ct)
                                                                 End Sub}
                                           End Function
            Dim t2 As New FakePeerCopyTransport()
            t2.CommandsByDevice("d-dst") = MakePeerCopyCommands(True, False)
            t2.CommandsByDevice("d-src") = MakePeerCopyCommands(True, True)
            t2.StartHandler = Function(eId, dstId, req, srcId, srcPush)
                                  Return New RemoteControlPeerCopyStartResult(
                                      True, req.JobId, RemoteControlPeerCopyState.Running, "push", "direct", srcId,
                                      True, RemoteControlStatus.Accepted, 0, "",
                                      New RemoteControlPeerCopyFallback(RemoteControlPeerCopyFallbackAction.None), Nothing)
                              End Function
            t2.StatusPageHandler = Function(eId, execId, req, ct) MakePeerCopyStatus(req.JobId, RemoteControlPeerCopyState.Done, 1, 1, 4, 4, direction:="push")
            t2.CollectStatusHandler = Function(eId, execId, jobId)
                                          Return MakePeerCopyStatus(jobId, RemoteControlPeerCopyState.Done, 1, 1, 4, 4, direction:="push",
                                                            completed:={New RemoteControlPeerCopyCompletedItem("push.txt", "push.txt", 1, 4, True)})
                                      End Function
            DevicePeerCopy.TransportForTest = t2
            Dim r2 As New DeviceTransfer()
            Dim ok2 = DeviceBridge.Copy(DevicePlace.PathOf("r-pc-src"), DevicePlace.PathOf("r-pc-dst"), {"push.txt"}, True, Nothing, r2, CancellationToken.None)
            Check("devices:peer-copy-push-retry",
                  ok2 AndAlso t2.LastSourceAdvertisesPush AndAlso relayCalls2 = 0 AndAlso countStageEntries() = 0 AndAlso
                  t2.StatusExecutorIds.Count >= 2 AndAlso t2.StatusExecutorIds.All(Function(id) id = "d-src") AndAlso
                  Not File.Exists(Path.Combine(d2Src, "push.txt")),
                  $"ok={ok2} srcPush={t2.LastSourceAdvertisesPush} execs={String.Join(",", t2.StatusExecutorIds)} relay={relayCalls2}")

            ' 3. Cancel during polling sends CancelPeerCopyAsync and preserves source files on Move.
            Dim d3Src = Path.Combine(base, "d3-src")
            Directory.CreateDirectory(d3Src)
            File.WriteAllText(Path.Combine(d3Src, "keep.txt"), "keep")
            DeviceSessions.Drop("r-pc-src") : DeviceSessions.Drop("r-pc-dst")
            DeviceSessions.ClientForTest = Function(f, pin) New FaultingDeviceClient(If(f.ResourceId = "r-pc-src", d3Src, d1Dst))
            Using cts3 As New CancellationTokenSource()
                Dim t3 As New FakePeerCopyTransport()
                t3.CommandsByDevice("d-dst") = MakePeerCopyCommands(True, False)
                t3.CommandsByDevice("d-src") = MakePeerCopyCommands(True, False)
                t3.StartHandler = Function(eId, dstId, req, srcId, srcPush)
                                      Return New RemoteControlPeerCopyStartResult(
                                          True, req.JobId, RemoteControlPeerCopyState.Running, "pull", "direct", dstId,
                                          False, RemoteControlStatus.Accepted, 0, "",
                                          New RemoteControlPeerCopyFallback(RemoteControlPeerCopyFallbackAction.None), Nothing)
                                  End Function
                t3.StatusPageHandler = Function(eId, execId, req, ct)
                                           cts3.Cancel()
                                           Return MakePeerCopyStatus(req.JobId, RemoteControlPeerCopyState.Running, 0, 1, 0, 4)
                                       End Function
                DevicePeerCopy.TransportForTest = t3
                Dim r3 As New DeviceTransfer()
                Dim ok3 = DeviceBridge.Copy(DevicePlace.PathOf("r-pc-src"), DevicePlace.PathOf("r-pc-dst"), {"keep.txt"}, True, Nothing, r3, cts3.Token)
                Check("devices:peer-copy-cancel-keeps-source",
                      Not ok3 AndAlso t3.CancelCalls.Count = 1 AndAlso t3.CancelCalls(0).Item1 = "d-dst" AndAlso
                      t3.CancelCalls(0).Item2 = t3.LastStartRequest.JobId AndAlso
                      File.Exists(Path.Combine(d3Src, "keep.txt")) AndAlso r3.Unfinished.Contains("keep.txt") AndAlso countStageEntries() = 0,
                      $"ok={ok3} cancels={t3.CancelCalls.Count} srcExists={File.Exists(Path.Combine(d3Src, "keep.txt"))} unfin={String.Join(",", r3.Unfinished)}")
            End Using

            ' 4. Partial failure + changed folder guard on Move: deletes only verified unchanged items, never relays.
            Dim d4Src = Path.Combine(base, "d4-src")
            Directory.CreateDirectory(Path.Combine(d4Src, "bad-dir"))
            Directory.CreateDirectory(Path.Combine(d4Src, "changed-dir"))
            File.WriteAllText(Path.Combine(d4Src, "good.txt"), "good")
            File.WriteAllText(Path.Combine(d4Src, "bad-dir", "fail.bin"), "fail")
            File.WriteAllText(Path.Combine(d4Src, "changed-dir", "orig.txt"), "orig")
            File.WriteAllText(Path.Combine(d4Src, "changed-dir", "extra.txt"), "extra")
            DeviceSessions.Drop("r-pc-src") : DeviceSessions.Drop("r-pc-dst")
            Dim relayCalls4 = 0
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Return New FaultingDeviceClient(If(f.ResourceId = "r-pc-src", d4Src, d1Dst)) With {
                                                   .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                     Interlocked.Increment(relayCalls4)
                                                                     c.Download(entry, target, progress, ct)
                                                                 End Sub}
                                           End Function
            Dim t4 As New FakePeerCopyTransport()
            t4.CommandsByDevice("d-dst") = MakePeerCopyCommands(True, False)
            t4.CommandsByDevice("d-src") = MakePeerCopyCommands(True, False)
            t4.StartHandler = Function(eId, dstId, req, srcId, srcPush)
                                  Return New RemoteControlPeerCopyStartResult(
                                      True, req.JobId, RemoteControlPeerCopyState.Running, "pull", "direct", dstId,
                                      False, RemoteControlStatus.Accepted, 0, "",
                                      New RemoteControlPeerCopyFallback(RemoteControlPeerCopyFallbackAction.None), Nothing)
                              End Function
            t4.StatusPageHandler = Function(eId, execId, req, ct) MakePeerCopyStatus(req.JobId, RemoteControlPeerCopyState.Partial, 2, 3, 20, 30, jobReason:="disk-full")
            t4.CollectStatusHandler = Function(eId, execId, jobId)
                                          Return MakePeerCopyStatus(jobId, RemoteControlPeerCopyState.Partial, 2, 3, 20, 30,
                                                            completed:={
                                                                New RemoteControlPeerCopyCompletedItem("good.txt", "good.txt", 1, 4, True),
                                                                New RemoteControlPeerCopyCompletedItem("changed-dir", "changed-dir", 1, 4, True),
                                                                New RemoteControlPeerCopyCompletedItem("bad-dir", "bad-dir", 0, 0, False)},
                                                            failures:={New RemoteControlPeerCopyFailure("bad-dir", "bad-dir/fail.bin", "disk-full")},
                                                            jobReason:="disk-full")
                                      End Function
            DevicePeerCopy.TransportForTest = t4
            Dim r4 As New DeviceTransfer()
            Dim ok4 = DeviceBridge.Copy(DevicePlace.PathOf("r-pc-src"), DevicePlace.PathOf("r-pc-dst"), {"good.txt", "bad-dir", "changed-dir"}, True, Nothing, r4, CancellationToken.None)
            Check("devices:peer-copy-partial-failure-and-verified-move",
                  Not ok4 AndAlso relayCalls4 = 0 AndAlso
                  Not File.Exists(Path.Combine(d4Src, "good.txt")) AndAlso
                  File.Exists(Path.Combine(d4Src, "bad-dir", "fail.bin")) AndAlso
                  File.Exists(Path.Combine(d4Src, "changed-dir", "extra.txt")) AndAlso
                  r4.Failures.Any(Function(f) f.RelativePath = "bad-dir/fail.bin" AndAlso f.Kind = DeviceFailureKind.NoSpace) AndAlso
                  r4.Unfinished.Contains("bad-dir"),
                  $"ok={ok4} relay={relayCalls4} goodGone={Not File.Exists(Path.Combine(d4Src, "good.txt"))} badKept={File.Exists(Path.Combine(d4Src, "bad-dir", "fail.bin"))} changedKept={File.Exists(Path.Combine(d4Src, "changed-dir", "extra.txt"))} fail={r4.Failures.Count}")

            ' 5. Mid-transfer fallback copies ONLY unverified remaining items and keeps progress monotonic.
            Dim d5Src = Path.Combine(base, "d5-src")
            Dim d5Dst = Path.Combine(base, "d5-dst")
            Directory.CreateDirectory(d5Src)
            Directory.CreateDirectory(d5Dst)
            File.WriteAllText(Path.Combine(d5Src, "first.txt"), "1111")
            File.WriteAllText(Path.Combine(d5Src, "second.txt"), "22222222")
            DeviceSessions.Drop("r-pc-src") : DeviceSessions.Drop("r-pc-dst")
            DeviceBridge.FreeSpaceProbe = Function(folder) -1L
            Dim relayedEntries5 As New List(Of String)()
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Return New FaultingDeviceClient(If(f.ResourceId = "r-pc-src", d5Src, d5Dst)) With {
                                                   .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                     relayedEntries5.Add(entry)
                                                                     c.Download(entry, target, progress, ct)
                                                                 End Sub}
                                           End Function
            Dim t5 As New FakePeerCopyTransport()
            t5.CommandsByDevice("d-dst") = MakePeerCopyCommands(True, False)
            t5.CommandsByDevice("d-src") = MakePeerCopyCommands(True, False)
            t5.StartHandler = Function(eId, dstId, req, srcId, srcPush)
                                  Return New RemoteControlPeerCopyStartResult(
                                      True, req.JobId, RemoteControlPeerCopyState.Running, "pull", "direct", dstId,
                                      False, RemoteControlStatus.Accepted, 0, "",
                                      New RemoteControlPeerCopyFallback(RemoteControlPeerCopyFallbackAction.None), Nothing)
                              End Function
            t5.StatusPageHandler = Function(eId, execId, req, ct) MakePeerCopyStatus(req.JobId, RemoteControlPeerCopyState.Failed, 1, 2, 4, 12, jobReason:="peer-disconnected")
            t5.CollectStatusHandler = Function(eId, execId, jobId)
                                          Return MakePeerCopyStatus(jobId, RemoteControlPeerCopyState.Failed, 1, 2, 4, 12,
                                                            completed:={New RemoteControlPeerCopyCompletedItem("first.txt", "first.txt", 1, 4, True)},
                                                            jobReason:="peer-disconnected",
                                                            fallback:=New RemoteControlPeerCopyFallback(RemoteControlPeerCopyFallbackAction.FallbackUnverifiedOnly, "peer-disconnected"))
                                      End Function
            DevicePeerCopy.TransportForTest = t5
            Dim r5 As New DeviceTransfer()
            Dim pcts5 As New List(Of Integer)()
            AddHandler r5.Progressed, Sub()
                                          If r5.Percent >= 0 Then pcts5.Add(r5.Percent)
                                      End Sub
            Dim ok5 = DeviceBridge.Copy(DevicePlace.PathOf("r-pc-src"), DevicePlace.PathOf("r-pc-dst"), {"first.txt", "second.txt"}, True, Nothing, r5, CancellationToken.None)
            Dim mono5 = pcts5.Count >= 2 AndAlso pcts5(pcts5.Count - 1) = 100
            For i = 1 To pcts5.Count - 1
                If pcts5(i) < pcts5(i - 1) Then mono5 = False
            Next
            Check("devices:peer-copy-mid-transfer-fallback-unverified-only",
                  ok5 AndAlso mono5 AndAlso Not relayedEntries5.Contains("first.txt") AndAlso relayedEntries5.Contains("second.txt") AndAlso
                  Not File.Exists(Path.Combine(d5Src, "first.txt")) AndAlso Not File.Exists(Path.Combine(d5Src, "second.txt")) AndAlso
                  File.ReadAllText(Path.Combine(d5Dst, "second.txt")) = "22222222",
                  $"ok={ok5} mono={mono5} relayed={String.Join(",", relayedEntries5)} prob={String.Join(";", r5.Problems)}")

            ' 6. host-key-mismatch is a hard stop on both start and mid-transfer status: zero relay, zero staging, source kept.
            Dim d6Src = Path.Combine(base, "d6-src")
            Directory.CreateDirectory(d6Src)
            File.WriteAllText(Path.Combine(d6Src, "sec.txt"), "secret")
            DeviceSessions.Drop("r-pc-src") : DeviceSessions.Drop("r-pc-dst")
            Dim relayCalls6 = 0
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Return New FaultingDeviceClient(If(f.ResourceId = "r-pc-src", d6Src, d1Dst)) With {
                                                   .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                     Interlocked.Increment(relayCalls6)
                                                                     c.Download(entry, target, progress, ct)
                                                                 End Sub}
                                           End Function
            Dim t6a As New FakePeerCopyTransport()
            t6a.CommandsByDevice("d-dst") = MakePeerCopyCommands(True, False)
            t6a.CommandsByDevice("d-src") = MakePeerCopyCommands(True, False)
            t6a.StartHandler = Function(eId, dstId, req, srcId, srcPush)
                                   Return New RemoteControlPeerCopyStartResult(
                                       False, "", RemoteControlPeerCopyState.Failed, "pull", "", dstId,
                                       False, RemoteControlStatus.Refused, 1, "host-key-mismatch",
                                       New RemoteControlPeerCopyFallback(RemoteControlPeerCopyFallbackAction.SecurityRefusal, "host-key-mismatch"), Nothing)
                               End Function
            DevicePeerCopy.TransportForTest = t6a
            Dim r6a As New DeviceTransfer()
            Dim ok6a = DeviceBridge.Copy(DevicePlace.PathOf("r-pc-src"), DevicePlace.PathOf("r-pc-dst"), {"sec.txt"}, True, Nothing, r6a, CancellationToken.None)
            Dim t6b As New FakePeerCopyTransport()
            t6b.CommandsByDevice("d-dst") = MakePeerCopyCommands(True, False)
            t6b.CommandsByDevice("d-src") = MakePeerCopyCommands(True, False)
            t6b.StartHandler = Function(eId, dstId, req, srcId, srcPush)
                                   Return New RemoteControlPeerCopyStartResult(
                                       True, req.JobId, RemoteControlPeerCopyState.Running, "pull", "direct", dstId,
                                       False, RemoteControlStatus.Accepted, 0, "",
                                       New RemoteControlPeerCopyFallback(RemoteControlPeerCopyFallbackAction.None), Nothing)
                               End Function
            t6b.StatusPageHandler = Function(eId, execId, req, ct) MakePeerCopyStatus(req.JobId, RemoteControlPeerCopyState.Failed, 0, 1, 0, 6, jobReason:="host-key-mismatch")
            t6b.CollectStatusHandler = Function(eId, execId, jobId)
                                           Return MakePeerCopyStatus(jobId, RemoteControlPeerCopyState.Failed, 0, 1, 0, 6, jobReason:="host-key-mismatch",
                                                             fallback:=New RemoteControlPeerCopyFallback(RemoteControlPeerCopyFallbackAction.SecurityRefusal, "host-key-mismatch"))
                                       End Function
            DevicePeerCopy.TransportForTest = t6b
            Dim r6b As New DeviceTransfer()
            Dim ok6b = DeviceBridge.Copy(DevicePlace.PathOf("r-pc-src"), DevicePlace.PathOf("r-pc-dst"), {"sec.txt"}, True, Nothing, r6b, CancellationToken.None)
            Check("devices:peer-copy-host-key-mismatch-hard-stop",
                  Not ok6a AndAlso r6a.Broke IsNot Nothing AndAlso r6a.Broke.Kind = DeviceFailureKind.KeyChanged AndAlso
                  Not ok6b AndAlso r6b.Broke IsNot Nothing AndAlso r6b.Broke.Kind = DeviceFailureKind.KeyChanged AndAlso
                  relayCalls6 = 0 AndAlso countStageEntries() = 0 AndAlso File.Exists(Path.Combine(d6Src, "sec.txt")),
                  $"ok6a={ok6a}/{r6a.Broke?.Kind} ok6b={ok6b}/{r6b.Broke?.Kind} relay={relayCalls6}")

            ' 7. Seamless automatic fallback to pipelined relay on unsupported target and every pre-transfer refusal reason.
            Dim reasons = {"", "not-permitted", "direct-unreachable", "pin-required", "protection-unsupported", "busy", "resource-not-found", "timeout"}
            Dim allFallbackOk = True
            Dim fbDetail = ""
            For Each reason In reasons
                Dim fbSrc = Path.Combine(base, "fb-" & If(reason = "", "unsupported", reason) & "-src")
                Dim fbDst = Path.Combine(base, "fb-" & If(reason = "", "unsupported", reason) & "-dst")
                Directory.CreateDirectory(fbSrc)
                Directory.CreateDirectory(fbDst)
                File.WriteAllText(Path.Combine(fbSrc, "f.txt"), "payload-" & reason)
                DeviceSessions.Drop("r-pc-src") : DeviceSessions.Drop("r-pc-dst")
                DeviceSessions.ClientForTest = Function(f, pin) New FaultingDeviceClient(If(f.ResourceId = "r-pc-src", fbSrc, fbDst))
                Dim tf As New FakePeerCopyTransport()
                If reason = "" Then
                    tf.CommandsByDevice("d-dst") = Array.Empty(Of ExchangeKitRemoteCommand)()
                Else
                    tf.CommandsByDevice("d-dst") = MakePeerCopyCommands(True, False)
                    tf.CommandsByDevice("d-src") = MakePeerCopyCommands(True, False)
                    Dim capturedReason = reason
                    tf.StartHandler = Function(eId, dstId, req, srcId, srcPush)
                                          Return New RemoteControlPeerCopyStartResult(
                                              False, "", RemoteControlPeerCopyState.Failed, "pull", "", dstId,
                                              False, RemoteControlStatus.Refused, 1, capturedReason,
                                              RemoteControlPeerCopyClassifier.Classify(RemoteControlStatus.Refused, capturedReason, "pull", False, 0, False),
                                              Nothing)
                                      End Function
                End If
                DevicePeerCopy.TransportForTest = tf
                Dim rf As New DeviceTransfer()
                Dim okf = DeviceBridge.Copy(DevicePlace.PathOf("r-pc-src"), DevicePlace.PathOf("r-pc-dst"), {"f.txt"}, False, Nothing, rf, CancellationToken.None)
                If Not okf OrElse Not File.Exists(Path.Combine(fbDst, "f.txt")) OrElse File.ReadAllText(Path.Combine(fbDst, "f.txt")) <> "payload-" & reason Then
                    allFallbackOk = False
                    fbDetail &= $" [{reason}:ok={okf}]"
                End If
            Next
            Check("devices:peer-copy-fallback-to-relay", allFallbackOk AndAlso countStageEntries() = 0, fbDetail.Trim())

            ' 8. Lost status polls never trigger duplicate relay and never delete Move sources.
            Dim d8Src = Path.Combine(base, "d8-src")
            Directory.CreateDirectory(d8Src)
            File.WriteAllText(Path.Combine(d8Src, "lost.txt"), "lost")
            DeviceSessions.Drop("r-pc-src") : DeviceSessions.Drop("r-pc-dst")
            Dim relayCalls8 = 0
            DeviceSessions.ClientForTest = Function(f, pin)
                                               Return New FaultingDeviceClient(If(f.ResourceId = "r-pc-src", d8Src, d1Dst)) With {
                                                   .OnDownload = Sub(c, entry, target, progress, ct, n)
                                                                     Interlocked.Increment(relayCalls8)
                                                                     c.Download(entry, target, progress, ct)
                                                                 End Sub}
                                           End Function
            Dim t8 As New FakePeerCopyTransport()
            t8.CommandsByDevice("d-dst") = MakePeerCopyCommands(True, False)
            t8.CommandsByDevice("d-src") = MakePeerCopyCommands(True, False)
            t8.StartHandler = Function(eId, dstId, req, srcId, srcPush)
                                  Return New RemoteControlPeerCopyStartResult(
                                      True, req.JobId, RemoteControlPeerCopyState.Running, "pull", "direct", dstId,
                                      False, RemoteControlStatus.Accepted, 0, "",
                                      New RemoteControlPeerCopyFallback(RemoteControlPeerCopyFallbackAction.None), Nothing)
                              End Function
            t8.StatusPageHandler = Function(eId, execId, req, ct)
                                       Return MakePeerCopyStatus(req.JobId, RemoteControlPeerCopyState.Unknown, 0, 1, 0, 4,
                                                         succeeded:=False, status:=RemoteControlStatus.Failed, reason:="timeout",
                                                         fallback:=New RemoteControlPeerCopyFallback(RemoteControlPeerCopyFallbackAction.SurfaceError, "timeout"))
                                   End Function
            DevicePeerCopy.TransportForTest = t8
            Dim r8 As New DeviceTransfer()
            Dim ok8 = DeviceBridge.Copy(DevicePlace.PathOf("r-pc-src"), DevicePlace.PathOf("r-pc-dst"), {"lost.txt"}, True, Nothing, r8, CancellationToken.None)
            Check("devices:peer-copy-lost-status-no-duplicate-relay",
                  Not ok8 AndAlso r8.Broke IsNot Nothing AndAlso r8.Broke.Kind = DeviceFailureKind.TimedOut AndAlso
                  relayCalls8 = 0 AndAlso File.Exists(Path.Combine(d8Src, "lost.txt")) AndAlso countStageEntries() = 0,
                  $"ok={ok8} broke={r8.Broke?.Kind} relay={relayCalls8} srcExists={File.Exists(Path.Combine(d8Src, "lost.txt"))}")
        Finally
            DevicePeerCopy.TransportForTest = savedTransport
            DevicePeerCopy.PollDelayForTest = savedPollDelay
            DeviceBridge.FreeSpaceProbe = savedProbe
            CommanderTemp.RootOverride = savedTemp
            DeviceTransfer.RetryDelay = savedDelay
            DeviceSessions.ResetForTest()
            DeviceSessions.EntryIdForTest = savedEntry
            DeviceSessions.ClientForTest = savedClient
            DeviceSessions.SetFoldersForTest(savedFolders)
        End Try
    End Sub

    ' FILEDO-2060: a copied or moved file keeps its date in all three directions, below a folder and in both lanes of the
    ' computer-to-computer copy; a device that ignores dates is named once and the copy still succeeds.
    Private Sub CheckFileDates(root As String)
        Dim base = Path.Combine(root, "devices-dates")
        Dim pc = Path.Combine(base, "pc")
        Dim one = Path.Combine(base, "one")
        Dim two = Path.Combine(base, "two")
        Dim stageRoot = Path.Combine(base, "staging")
        For Each folder In {pc, one, two, stageRoot}
            Directory.CreateDirectory(folder)
        Next
        ' Relative path -> its date: a summer and a winter one, and one before 1980.
        Dim dates As New Dictionary(Of String, DateTime)(StringComparer.Ordinal) From {
            {"top.txt", New DateTime(2019, 7, 4, 5, 6, 8, DateTimeKind.Utc)},
            {"trip\big.bin", New DateTime(2021, 1, 2, 23, 59, 58, DateTimeKind.Utc)},
            {"trip\deep\old.txt", New DateTime(1975, 3, 1, 12, 0, 0, DateTimeKind.Utc)}}
        Dim names = {"top.txt", "trip"}
        Dim fill = Sub(folder As String)
                       For Each d In dates
                           Dim filePath = Path.Combine(folder, d.Key)
                           Directory.CreateDirectory(Path.GetDirectoryName(filePath))
                           File.WriteAllBytes(filePath, New Byte(If(d.Key.EndsWith(".bin", StringComparison.Ordinal), 64 * 1024, 100) - 1) {})
                           File.SetLastWriteTimeUtc(filePath, d.Value)
                       Next
                   End Sub
        Dim wrong = Function(folder As String) String.Join(",", dates.Where(
            Function(d) Not File.Exists(Path.Combine(folder, d.Key)) OrElse
                        (File.GetLastWriteTimeUtc(Path.Combine(folder, d.Key)) - d.Value).Duration() > TimeSpan.FromSeconds(2)).Select(Function(d) d.Key))
        Dim fresh = Function(name As String)
                        Dim folder = Path.Combine(base, name)
                        Directory.CreateDirectory(folder)
                        Return folder
                    End Function

        Dim savedTemp = CommanderTemp.RootOverride
        Dim savedProbe = DeviceBridge.FreeSpaceProbe
        Dim savedThreshold = DeviceBridge.SmallFileThresholdOverride
        Dim savedDelay = DeviceTransfer.RetryDelay
        Dim savedPollDelay = DevicePeerCopy.PollDelayForTest
        Dim savedTransport = DevicePeerCopy.TransportForTest
        Dim savedEntry = DeviceSessions.EntryIdForTest
        Dim savedClient = DeviceSessions.ClientForTest
        Dim savedFolders = DeviceSessions.Folders()
        Try
            CommanderTemp.RootOverride = stageRoot
            DeviceBridge.FreeSpaceProbe = Function(folder) 1L << 40
            DeviceBridge.SmallFileThresholdOverride = 32L * 1024L
            DeviceTransfer.RetryDelay = Sub(attempt, ct) ct.ThrowIfCancellationRequested()
            DevicePeerCopy.PollDelayForTest = Sub(ms, ct) ct.ThrowIfCancellationRequested()
            DevicePeerCopy.TransportForTest = Nothing
            Dim oneRoot = one, twoRoot = two
            Dim oldTarget = False
            Dim connect = Sub(sourceRoot As String, targetRoot As String, targetIgnoresDates As Boolean)
                              oneRoot = sourceRoot
                              twoRoot = targetRoot
                              oldTarget = targetIgnoresDates
                              DeviceSessions.ResetForTest()
                              DeviceSessions.EntryIdForTest = "entry-dates"
                              DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {
                                  New DeviceFolder With {.ResourceId = "r-one", .DeviceId = "d-one", .DeviceName = "ONE-PC", .Name = "Share", .IsOnline = True},
                                  New DeviceFolder With {.ResourceId = "r-two", .DeviceId = "d-two", .DeviceName = "TWO-PC", .Name = "Share", .IsOnline = True}})
                              DeviceSessions.ClientForTest = Function(f, pin) New FolderDeviceClient(If(f.ResourceId = "r-one", oneRoot, twoRoot)) With {
                                  .IgnoresDates = oldTarget AndAlso f.ResourceId = "r-two"}
                          End Sub

            Dim detail As New List(Of String)()
            For Each moving In {False, True}
                Dim tag = If(moving, "move", "copy")
                fill(pc)
                fill(one)
                ' This PC -> a device.
                Dim upTo = fresh("up-" & tag)
                connect(one, upTo, False)
                Dim up As New DeviceTransfer()
                Dim upOk = up.CopyIn(names.Select(Function(n) Path.Combine(pc, n)).ToList(), "r-two", "", moving, CancellationToken.None)
                If Not upOk OrElse wrong(upTo) <> "" OrElse up.DatesNotKept OrElse File.Exists(Path.Combine(pc, "top.txt")) = moving Then detail.Add($"up-{tag}: ok={upOk} wrong={wrong(upTo)} lost={up.DatesNotKept}")
                ' A device -> another device through this PC.
                Dim acrossTo = fresh("across-" & tag)
                connect(one, acrossTo, False)
                Dim across As New DeviceTransfer()
                Dim acrossOk = DeviceBridge.Copy(DevicePlace.PathOf("r-one"), DevicePlace.PathOf("r-two"), names, moving, Nothing, across, CancellationToken.None)
                If Not acrossOk OrElse wrong(acrossTo) <> "" OrElse across.DatesNotKept OrElse File.Exists(Path.Combine(one, "top.txt")) = moving Then detail.Add($"across-{tag}: ok={acrossOk} wrong={wrong(acrossTo)} lost={across.DatesNotKept}")
                ' A device -> this PC.
                fill(one)
                Dim downTo = fresh("down-" & tag)
                connect(one, two, False)
                Dim down As New DeviceTransfer()
                Dim downOk = down.CopyOut("r-one", "", names, downTo, moving, CancellationToken.None)
                If Not downOk OrElse wrong(downTo) <> "" OrElse down.DatesNotKept OrElse File.Exists(Path.Combine(one, "top.txt")) = moving Then detail.Add($"down-{tag}: ok={downOk} wrong={wrong(downTo)} lost={down.DatesNotKept}")
            Next
            Check("devices:dates-three-directions", detail.Count = 0, String.Join("; ", detail))

            ' A device that accepts a date and ignores it: the files arrive, one sentence names the device.
            fill(pc)
            fill(one)
            Dim oldUp = fresh("old-up"), oldAcross = fresh("old-across")
            connect(one, oldUp, True)
            Dim lostUp As New DeviceTransfer()
            Dim lostUpOk = lostUp.CopyIn(names.Select(Function(n) Path.Combine(pc, n)).ToList(), "r-two", "", False, CancellationToken.None)
            connect(one, oldAcross, True)
            Dim lostAcross As New DeviceTransfer()
            Dim lostAcrossOk = DeviceBridge.Copy(DevicePlace.PathOf("r-one"), DevicePlace.PathOf("r-two"), names, False, Nothing, lostAcross, CancellationToken.None)
            Dim note = CommanderWindow.DatesNote(lostUp, "en")
            Check("devices:dates-old-device-said-once",
                  lostUpOk AndAlso lostAcrossOk AndAlso lostUp.Problems.Count = 0 AndAlso lostAcross.Problems.Count = 0 AndAlso
                  note IsNot Nothing AndAlso note.Split("TWO-PC").Length = 2 AndAlso CommanderWindow.DatesNote(lostAcross, "en") = note AndAlso
                  CommanderWindow.DeviceSummary(lostUp, CancellationToken.None, "en") Is Nothing AndAlso
                  CommanderWindow.DatesNote(New DeviceTransfer(), "en") Is Nothing AndAlso
                  Not CommanderWindow.DatesNote(New DeviceTransfer() With {.DatesNotKept = True}, "en").Contains("{"c),
                  $"up={lostUpOk} across={lostAcrossOk} note='{note}' acrossNote='{CommanderWindow.DatesNote(lostAcross, "en")}'")

            ' A failed file that is copied again keeps its date too.
            Dim againTo = fresh("again-to"), againPc = fresh("again-pc")
            connect(one, againTo, False)
            Dim deep = "trip\deep\old.txt", deepInner = "trip/deep/old.txt"
            Dim again As New DeviceTransfer()
            Dim againOk = again.RetryFailures({
                New DeviceTransferFailure With {.SourcePath = Path.Combine(pc, "top.txt"), .TargetResourceId = "r-two", .TargetPath = "sent.txt", .ExpectedBytes = 100},
                New DeviceTransferFailure With {.SourceResourceId = "r-one", .SourcePath = "top.txt", .TargetPath = Path.Combine(againPc, "received.txt"), .ExpectedBytes = 100},
                New DeviceTransferFailure With {.SourceResourceId = "r-one", .SourcePath = deepInner, .TargetResourceId = "r-two", .TargetPath = "across.txt", .ExpectedBytes = 100}}, CancellationToken.None)
            Dim againDates = {File.GetLastWriteTimeUtc(Path.Combine(againTo, "sent.txt")) = dates("top.txt"),
                              File.GetLastWriteTimeUtc(Path.Combine(againPc, "received.txt")) = dates("top.txt"),
                              File.GetLastWriteTimeUtc(Path.Combine(againTo, "across.txt")) = dates(deep)}
            Check("devices:dates-retried-files", againOk AndAlso againDates.All(Function(x) x) AndAlso Not again.DatesNotKept,
                  $"ok={againOk} dates={String.Join("/", againDates)} problems={String.Join(";", again.Problems)}")

            ' The direct copy between two computers is made by one of them: its dates are looked at before a move deletes.
            Dim direct = Function(keeps As Boolean) As String
                             fill(one)
                             Dim target = fresh("direct-" & keeps.ToString())
                             fill(target)
                             If Not keeps Then
                                 For Each d In dates.Keys
                                     File.SetLastWriteTimeUtc(Path.Combine(target, d), DateTime.UtcNow)
                                 Next
                             End If
                             connect(one, target, False)
                             Dim transport As New FakePeerCopyTransport()
                             transport.CommandsByDevice("d-two") = MakePeerCopyCommands(True, False)
                             transport.CommandsByDevice("d-one") = MakePeerCopyCommands(True, False)
                             transport.StartHandler = Function(eId, dstId, req, srcId, srcPush)
                                                          Return New RemoteControlPeerCopyStartResult(
                                                              True, req.JobId, RemoteControlPeerCopyState.Running, "pull", "direct", dstId,
                                                              False, RemoteControlStatus.Accepted, 0, "",
                                                              New RemoteControlPeerCopyFallback(RemoteControlPeerCopyFallbackAction.None), Nothing)
                                                      End Function
                             transport.StatusPageHandler = Function(eId, execId, req, ct) MakePeerCopyStatus(req.JobId, RemoteControlPeerCopyState.Done, 2, 2, 100, 100)
                             transport.CollectStatusHandler = Function(eId, execId, jobId)
                                                                  Return MakePeerCopyStatus(jobId, RemoteControlPeerCopyState.Done, 2, 2, 100, 100,
                                                                                    completed:={New RemoteControlPeerCopyCompletedItem("trip", "trip", 2, 60, True)})
                                                              End Function
                             DevicePeerCopy.TransportForTest = transport
                             Dim report As New DeviceTransfer()
                             Dim ok = DeviceBridge.Copy(DevicePlace.PathOf("r-one"), DevicePlace.PathOf("r-two"), {"trip"}, True, Nothing, report, CancellationToken.None)
                             Return $"{ok}/{report.Problems.Count}/{Directory.Exists(Path.Combine(one, "trip"))}/{report.DatesNotKeptOn}"
                         End Function
            Dim kept = direct(True), lost = direct(False)
            Check("devices:dates-direct-copy-said", kept = "True/0/False/" AndAlso lost = "True/0/False/TWO-PC", $"kept={kept} lost={lost}")
        Finally
            DevicePeerCopy.TransportForTest = savedTransport
            DevicePeerCopy.PollDelayForTest = savedPollDelay
            DeviceBridge.SmallFileThresholdOverride = savedThreshold
            DeviceBridge.FreeSpaceProbe = savedProbe
            CommanderTemp.RootOverride = savedTemp
            DeviceTransfer.RetryDelay = savedDelay
            DeviceSessions.ResetForTest()
            DeviceSessions.EntryIdForTest = savedEntry
            DeviceSessions.ClientForTest = savedClient
            DeviceSessions.SetFoldersForTest(savedFolders)
        End Try
    End Sub
End Module
