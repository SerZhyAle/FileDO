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

    Friend Sub Run(root As String)
        Dim missing = ExchangeTexts.Missing()
        Dim failKeys = [Enum].GetValues(Of DeviceFailureKind)().Select(Function(k) DeviceFailure.TextKey(k)).
                       Where(Function(k) Not ExchangeTexts.Lookup(k, "en", Nothing)).ToList()
        Check("devices:texts-five-languages", missing.Count = 0 AndAlso failKeys.Count = 0, String.Join(", ", missing.Concat(failKeys).Take(5)))
        CheckPure()
        CheckLinked()
        CheckRecycleDelete(root)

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

        Dim made As Integer = 0
        Dim dropNext As Long = -1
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
                Dim client As New FolderDeviceClient(If(f.RequiresPin, guarded, remote)) With {.DropAfterBytes = dropNext, .ReadOnlyFolder = readOnlyNext}
                dropNext = -1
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

            ' The connection drops in the middle of the first file: the job ends naming what did not come through.
            DeviceSessions.Drop("r-open")
            dropNext = 8 * 1024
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

            DeviceSessions.EntryIdForTest = "entry-other"
            Check("linked:other-sign-in-shows-none", LinkedDevices.Current().Count = 0 AndAlso DevicePlace.ListAbove(DevicePlace.PathOf("r-d"), cursor) Is Nothing)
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
End Module
