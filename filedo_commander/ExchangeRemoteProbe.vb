Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Security.Cryptography
Imports System.Text.Json
Imports System.Text.Json.Nodes
Imports System.Threading

' Headless verification probe for Commander's remote exchange device folders (FILEDO-1624).
' Drives Commander's real exchange/SFTP stack (CommanderExchange, DeviceSessions, DevicePlace,
' DeviceTransfer, DevicePins) without opening any window or writing secrets/PINs to logs or reports.
'
'   filedo_commander.exe --probe-remote-exchange --out <report.json>
'       [--device <nameOrId>] [--resource <nameOrId>] [--scratch-prefix <prefix>]
'       [--read-only] [--test-wrong-pin] [--timeout <sec>] [--fake-root <dir>]
'
' Protected folder PINs are read solely from FILEDO_REMOTE_PROBE_PIN and never from command-line arguments.
Friend Module ExchangeRemoteProbe

    Friend Const ProbeSwitch As String = "--probe-remote-exchange"
    Friend Const PinEnvVar As String = "FILEDO_REMOTE_PROBE_PIN"
    Private Const DefaultScratchPrefix As String = "_filedo_remote_probe_"

    Private NotInheritable Class ProbeStep
        Public Property Id As String = ""
        Public Property Status As String = "COULD NOT VERIFY"
        Public Property Detail As String = ""
        Public Property ElapsedMs As Long
    End Class

    Private NotInheritable Class ProbeOptions
        Public Property OutPath As String = ""
        Public Property DeviceFilter As String = ""
        Public Property ResourceFilter As String = ""
        Public Property ScratchPrefix As String = DefaultScratchPrefix
        Public Property ReadOnlyMode As Boolean
        Public Property TestWrongPin As Boolean
        Public Property TimeoutSeconds As Integer = 45
        Public Property FakeRoot As String = ""
    End Class

    Friend Function IsProbe(args As String()) As Boolean
        Return args IsNot Nothing AndAlso args.Length > 0 AndAlso
               String.Equals(args(0), ProbeSwitch, StringComparison.OrdinalIgnoreCase)
    End Function

    Private Function Sanitize(text As String, pin As String) As String
        Dim s = If(text, "")
        If Not String.IsNullOrEmpty(pin) Then s = s.Replace(pin, "[REDACTED]", StringComparison.Ordinal)
        Return s
    End Function

    Private Function CleanPrefix(raw As String) As String
        Dim p = If(raw, "").Trim()
        If p.Length = 0 Then Return DefaultScratchPrefix
        If p.IndexOfAny(Path.GetInvalidFileNameChars()) >= 0 OrElse p.Contains("..", StringComparison.Ordinal) OrElse p.Contains("/"c) OrElse p.Contains("\"c) Then
            Return DefaultScratchPrefix
        End If
        Return p
    End Function

    Private Function Sha256Hex(filePath As String) As String
        Using fs = File.OpenRead(filePath)
            Dim bytes = SHA256.HashData(fs)
            Return Convert.ToHexString(bytes).ToLowerInvariant()
        End Using
    End Function

    Private Function ParseArgs(args As String(), ByRef errorText As String) As ProbeOptions
        errorText = ""
        Dim opts As New ProbeOptions()
        Dim i = 1
        While i < args.Length
            Dim a = If(args(i), "")
            Select Case a.ToLowerInvariant()
                Case "--out"
                    i += 1
                    If i >= args.Length OrElse String.IsNullOrWhiteSpace(args(i)) Then
                        errorText = "--out requires a file path"
                        Return Nothing
                    End If
                    opts.OutPath = Path.GetFullPath(args(i).Trim())
                Case "--device"
                    i += 1
                    If i >= args.Length Then
                        errorText = "--device requires a name or id"
                        Return Nothing
                    End If
                    opts.DeviceFilter = If(args(i), "").Trim()
                Case "--resource"
                    i += 1
                    If i >= args.Length Then
                        errorText = "--resource requires a name or id"
                        Return Nothing
                    End If
                    opts.ResourceFilter = If(args(i), "").Trim()
                Case "--scratch-prefix"
                    i += 1
                    If i >= args.Length Then
                        errorText = "--scratch-prefix requires a prefix"
                        Return Nothing
                    End If
                    opts.ScratchPrefix = CleanPrefix(args(i))
                Case "--read-only"
                    opts.ReadOnlyMode = True
                Case "--test-wrong-pin"
                    opts.TestWrongPin = True
                Case "--timeout"
                    i += 1
                    Dim parsed = 0
                    If i >= args.Length OrElse Not Integer.TryParse(args(i), parsed) Then
                        errorText = "--timeout requires an integer number of seconds"
                        Return Nothing
                    End If
                    opts.TimeoutSeconds = Math.Max(10, Math.Min(300, parsed))
                Case "--fake-root"
                    i += 1
                    If i >= args.Length OrElse String.IsNullOrWhiteSpace(args(i)) Then
                        errorText = "--fake-root requires a directory path"
                        Return Nothing
                    End If
                    opts.FakeRoot = Path.GetFullPath(args(i).Trim())
                Case Else
                    errorText = "unknown option: " & a
                    Return Nothing
            End Select
            i += 1
        End While
        If String.IsNullOrWhiteSpace(opts.OutPath) Then
            errorText = "--out <report.json> is required"
            Return Nothing
        End If
        Return opts
    End Function

    Private Sub AddStep(steps As List(Of ProbeStep), id As String, status As String, detail As String, elapsedMs As Long, pin As String)
        steps.Add(New ProbeStep With {
            .Id = id,
            .Status = status,
            .Detail = Sanitize(detail, pin),
            .ElapsedMs = elapsedMs
        })
    End Sub

    Private Function ComputeVerdict(steps As List(Of ProbeStep)) As String
        If steps.Any(Function(s) s.Status = "FAIL") Then Return "FAIL"
        If steps.Any(Function(s) s.Status = "COULD NOT VERIFY") Then Return "COULD NOT VERIFY"
        Return "PASS"
    End Function

    Private Function BuildReport(mode As String, target As DeviceFolder, steps As List(Of ProbeStep), pin As String) As String
        Dim verdict = ComputeVerdict(steps)
        Dim arr As New JsonArray()
        For Each s In steps
            arr.Add(New JsonObject From {
                {"id", s.Id},
                {"status", s.Status},
                {"detail", Sanitize(s.Detail, pin)},
                {"elapsedMs", s.ElapsedMs}
            })
        Next
        Dim targetObj As New JsonObject From {
            {"deviceName", If(target Is Nothing, "", Sanitize(target.DeviceName, pin))},
            {"resourceName", If(target Is Nothing, "", Sanitize(target.Name, pin))},
            {"requiresPin", If(target Is Nothing, False, target.RequiresPin)}
        }
        Dim counts As New JsonObject From {
            {"pass", steps.Where(Function(s) s.Status = "PASS").Count()},
            {"fail", steps.Where(Function(s) s.Status = "FAIL").Count()},
            {"couldNotVerify", steps.Where(Function(s) s.Status = "COULD NOT VERIFY").Count()},
            {"exempt", steps.Where(Function(s) s.Status = "EXEMPT").Count()}
        }
        Dim root As New JsonObject From {
            {"schemaVersion", 1},
            {"mode", mode},
            {"verdict", verdict},
            {"target", targetObj},
            {"counts", counts},
            {"steps", arr}
        }
        Return root.ToJsonString(New JsonSerializerOptions With {.WriteIndented = True})
    End Function

    Private Function WriteReport(outPath As String, json As String) As Boolean
        Try
            Dim dir = Path.GetDirectoryName(outPath)
            If Not String.IsNullOrEmpty(dir) Then Directory.CreateDirectory(dir)
            File.WriteAllText(outPath, json, New Text.UTF8Encoding(False))
            Return True
        Catch
            Return False
        End Try
    End Function

    Private Function ExitCodeFor(verdict As String) As Integer
        Select Case verdict
            Case "PASS" : Return 0
            Case "FAIL" : Return 1
            Case Else : Return 2
        End Select
    End Function

    Private Function MatchesFilter(filter As String, id As String, name As String) As Boolean
        If String.IsNullOrEmpty(filter) Then Return True
        Return String.Equals(filter, id, StringComparison.OrdinalIgnoreCase) OrElse
               String.Equals(filter, name, StringComparison.OrdinalIgnoreCase)
    End Function

    Friend Function Run(args As String()) As Integer
        Dim parseError As String = ""
        Dim opts = ParseArgs(args, parseError)
        If opts Is Nothing Then
            Console.Error.WriteLine("probe-remote-exchange: " & parseError)
            Return 2
        End If

        Dim isFake = Not String.IsNullOrEmpty(opts.FakeRoot)
        Dim mode = If(isFake, "fake", "live")
        Dim pin = If(Environment.GetEnvironmentVariable(PinEnvVar), "")
        Dim steps As New List(Of ProbeStep)()
        Dim target As DeviceFolder = Nothing
        Dim entryId As String = Nothing
        Dim localScratch = Path.Combine(Path.GetTempPath(), "filedo_remote_probe_" & Guid.NewGuid().ToString("N"))
        Dim remoteScratch = ""
        Dim scratchCreated = False

        Dim savedClient = DeviceSessions.ClientForTest
        Dim savedEntry = DeviceSessions.EntryIdForTest
        Dim savedFolders = DeviceSessions.Folders()

        Using cts As New CancellationTokenSource(TimeSpan.FromSeconds(opts.TimeoutSeconds))
            Dim ct = cts.Token
            Try
                ' 1. Sign-in state
                Dim sw = Stopwatch.StartNew()
                If isFake Then
                    If Not Directory.Exists(opts.FakeRoot) Then
                        AddStep(steps, "sign-in-state", "COULD NOT VERIFY", "fake root directory does not exist", sw.ElapsedMilliseconds, pin)
                        Exit Try
                    End If
                    Dim fakeRequiresPin = opts.TestWrongPin AndAlso Not String.IsNullOrEmpty(pin)
                    DeviceSessions.ResetForTest()
                    entryId = "probe-fake-entry"
                    DeviceSessions.EntryIdForTest = entryId
                    Dim fakeFolder As New DeviceFolder With {
                        .ResourceId = "probe-fake-res",
                        .DeviceId = "probe-fake-dev",
                        .DeviceName = "FakePeer",
                        .Name = "ProbeFolder",
                        .IsOnline = True,
                        .RequiresPin = fakeRequiresPin,
                        .CanOpen = True
                    }
                    DeviceSessions.SetFoldersForTest(New List(Of DeviceFolder) From {fakeFolder})
                    DeviceSessions.ClientForTest =
                        Function(f, givenPin)
                            If f.RequiresPin AndAlso Not String.Equals(givenPin, pin, StringComparison.Ordinal) Then
                                Throw New DeviceFailure(DeviceFailureKind.WrongPin)
                            End If
                            Return New FolderDeviceClient(opts.FakeRoot)
                        End Function
                    AddStep(steps, "sign-in-state", "PASS", "fake probe mode initialized", sw.ElapsedMilliseconds, pin)
                    AddStep(steps, "discover-devices", "EXEMPT", "fake mode uses local test folder", 0, pin)
                Else
                    Dim state = CommanderExchange.State()
                    Dim entry = CommanderExchange.Entry()
                    If state <> ExchangeState.SignedIn OrElse entry Is Nothing OrElse entry.NeedsSignIn Then
                        AddStep(steps, "sign-in-state", "COULD NOT VERIFY", "Commander is not signed in to exchange (" & state.ToString() & ")", sw.ElapsedMilliseconds, pin)
                        Exit Try
                    End If
                    entryId = entry.EntryId
                    AddStep(steps, "sign-in-state", "PASS", "signed in", sw.ElapsedMilliseconds, pin)

                    ' 2. Device discovery
                    sw.Restart()
                    Dim deviceList = CommanderExchange.ReadDevicesAsync(ct).GetAwaiter().GetResult()
                    If deviceList.AsksAgain.HasValue Then
                        AddStep(steps, "discover-devices", "COULD NOT VERIFY", "exchange sign-in needs attention (" & deviceList.AsksAgain.Value.ToString() & ")", sw.ElapsedMilliseconds, pin)
                        Exit Try
                    End If
                    If deviceList.Unreachable Then
                        AddStep(steps, "discover-devices", "COULD NOT VERIFY", "exchange server unreachable", sw.ElapsedMilliseconds, pin)
                        Exit Try
                    End If
                    Dim onlineCount = deviceList.Rows.Where(Function(r) r.IsOnline).Count()
                    AddStep(steps, "discover-devices", "PASS", "found " & deviceList.Rows.Count & " device(s), " & onlineCount & " online", sw.ElapsedMilliseconds, pin)
                End If

                ' 3. Folder discovery
                sw.Restart()
                Dim folders = DeviceSessions.ReadFoldersAsync(ct).GetAwaiter().GetResult()
                Dim matching = folders.Where(Function(f)
                                                 Return MatchesFilter(opts.DeviceFilter, f.DeviceId, f.DeviceName) AndAlso
                                                        MatchesFilter(opts.ResourceFilter, f.ResourceId, f.Name)
                                             End Function).ToList()
                target = matching.FirstOrDefault(Function(f) f.IsOnline AndAlso f.CanOpen)
                If target Is Nothing Then
                    Dim why = If(matching.Count = 0, "no published remote folder matched", "matching folder(s) are offline or cannot be opened")
                    AddStep(steps, "discover-folders", "COULD NOT VERIFY", why & " (total=" & folders.Count & ")", sw.ElapsedMilliseconds, pin)
                    Exit Try
                End If
                AddStep(steps, "discover-folders", "PASS", "selected resource (" & folders.Count & " listed, online=true, requiresPin=" & target.RequiresPin.ToString() & ")", sw.ElapsedMilliseconds, pin)

                ' 4. PIN handling
                sw.Restart()
                If target.RequiresPin Then
                    DevicePins.Forget(entryId, target.ResourceId)
                    Dim noPinRead = DevicePlace.Read(DevicePlace.PathOf(target.ResourceId), ct)
                    Dim gateOk = noPinRead IsNot Nothing AndAlso noPinRead.NeedsPin AndAlso
                                 noPinRead.Problem = ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.PinNeeded))
                    If Not gateOk Then
                        AddStep(steps, "pin-handling", "FAIL", "protected folder did not enforce PIN prompt", sw.ElapsedMilliseconds, pin)
                        Exit Try
                    End If
                    If String.IsNullOrEmpty(pin) Then
                        AddStep(steps, "pin-handling", "PASS", "PIN gate enforced; no PIN supplied", sw.ElapsedMilliseconds, pin)
                        AddStep(steps, "browse", "COULD NOT VERIFY", "PIN required; supply -PinFile or -PinEnv", 0, pin)
                        Exit Try
                    End If
                    If opts.TestWrongPin Then
                        Dim wrongPin = If(String.Equals(pin, "000000", StringComparison.Ordinal), "999999", "000000")
                        DevicePins.Put(entryId, target.ResourceId, wrongPin)
                        Dim wrongRead = DevicePlace.Read(DevicePlace.PathOf(target.ResourceId), ct)
                        Dim wrongOk = wrongRead IsNot Nothing AndAlso wrongRead.NeedsPin AndAlso DevicePins.Get(entryId, target.ResourceId) Is Nothing
                        If Not wrongOk Then
                            AddStep(steps, "pin-handling", "FAIL", "wrong PIN was not rejected or forgotten", sw.ElapsedMilliseconds, pin)
                            Exit Try
                        End If
                    End If
                    DevicePins.Put(entryId, target.ResourceId, pin)
                    AddStep(steps, "pin-handling", "PASS", "PIN gate enforced" & If(opts.TestWrongPin, ", wrong PIN rejected and forgotten", ""), sw.ElapsedMilliseconds, pin)
                Else
                    AddStep(steps, "pin-handling", "EXEMPT", "folder does not require PIN", sw.ElapsedMilliseconds, pin)
                End If

                ' 5. Browse
                sw.Restart()
                Dim topList = DevicePlace.Read(DevicePlace.PathOf(target.ResourceId), ct)
                If topList Is Nothing OrElse topList.ErrorCode <> 0 Then
                    Dim detail = If(topList Is Nothing, "cancelled", topList.Problem)
                    AddStep(steps, "browse", "FAIL", "browse failed: " & detail, sw.ElapsedMilliseconds, pin)
                    Exit Try
                End If
                Dim entryCount = topList.Items.Where(Function(i) Not i.IsParent).Count()
                AddStep(steps, "browse", "PASS", "listed " & entryCount & " item(s)", sw.ElapsedMilliseconds, pin)

                ' 6. Read-only short-circuit
                If opts.ReadOnlyMode Then
                    For Each id In {"mkdir", "copy-in", "rename", "copy-out", "error-handling", "delete-cleanup"}
                        AddStep(steps, id, "EXEMPT", "read-only mode", 0, pin)
                    Next
                    Exit Try
                End If

                ' 7. Mutating checks inside an isolated scratch subfolder with guaranteed cleanup
                Directory.CreateDirectory(localScratch)
                remoteScratch = opts.ScratchPrefix & Guid.NewGuid().ToString("N").Substring(0, 8)
                Try
                    ' 7a. mkdir
                    sw.Restart()
                    DeviceTransfer.MakeFolder(target.ResourceId, remoteScratch, ct)
                    scratchCreated = True
                    Dim afterMkdir = DevicePlace.Read(DevicePlace.PathOf(target.ResourceId), ct)
                    Dim seesScratch = afterMkdir IsNot Nothing AndAlso afterMkdir.ErrorCode = 0 AndAlso
                                      afterMkdir.Items.Any(Function(i) i.IsFolder AndAlso String.Equals(i.Name, remoteScratch, StringComparison.Ordinal))
                    If Not seesScratch Then
                        AddStep(steps, "mkdir", "FAIL", "created scratch folder not visible in remote listing", sw.ElapsedMilliseconds, pin)
                        Throw New OperationCanceledException("abort after mkdir visibility failure")
                    End If
                    AddStep(steps, "mkdir", "PASS", "created isolated scratch folder and verified visibility", sw.ElapsedMilliseconds, pin)

                    ' 7b. copy-in
                    sw.Restart()
                    Dim localFile = Path.Combine(localScratch, "probe.bin")
                    Dim payload(64 * 1024 - 1) As Byte
                    For idx = 0 To payload.Length - 1
                        payload(idx) = CByte((idx * 31 + 17) Mod 251)
                    Next
                    File.WriteAllBytes(localFile, payload)
                    Dim expectedHash = Sha256Hex(localFile)
                    Dim upload As New DeviceTransfer()
                    Dim uploaded = upload.CopyIn({localFile}, target.ResourceId, remoteScratch, False, ct)
                    Dim scratchList = DevicePlace.Read(DevicePlace.PathOf(target.ResourceId, remoteScratch), ct)
                    Dim visibleFile As PanelItem = If(scratchList IsNot Nothing AndAlso scratchList.ErrorCode = 0,
                                                      scratchList.Items.FirstOrDefault(Function(i) Not i.IsFolder AndAlso String.Equals(i.Name, "probe.bin", StringComparison.Ordinal)),
                                                      Nothing)
                    If Not uploaded OrElse upload.Done <> 1 OrElse upload.BytesDone <> upload.BytesTotal OrElse
                       visibleFile Is Nothing OrElse visibleFile.Size <> payload.Length Then
                        AddStep(steps, "copy-in", "FAIL", "upload or visibility check failed: " & String.Join("; ", upload.Problems), sw.ElapsedMilliseconds, pin)
                        Throw New OperationCanceledException("abort after copy-in failure")
                    End If
                    AddStep(steps, "copy-in", "PASS", "uploaded " & payload.Length & " bytes and verified remote visibility", sw.ElapsedMilliseconds, pin)

                    ' 7c. rename (file and folder)
                    sw.Restart()
                    Dim fileFrom = DevicePaths.Join(remoteScratch, "probe.bin")
                    Dim fileTo = DevicePaths.Join(remoteScratch, "probe-renamed.bin")
                    DeviceTransfer.Rename(target.ResourceId, fileFrom, fileTo, ct)
                    Dim subFrom = DevicePaths.Join(remoteScratch, "sub")
                    Dim subTo = DevicePaths.Join(remoteScratch, "sub-renamed")
                    DeviceTransfer.MakeFolder(target.ResourceId, subFrom, ct)
                    DeviceTransfer.Rename(target.ResourceId, subFrom, subTo, ct)
                    Dim afterRename = DevicePlace.Read(DevicePlace.PathOf(target.ResourceId, remoteScratch), ct)
                    Dim renameOk = afterRename IsNot Nothing AndAlso afterRename.ErrorCode = 0 AndAlso
                                   afterRename.Items.Any(Function(i) Not i.IsFolder AndAlso i.Name = "probe-renamed.bin") AndAlso
                                   Not afterRename.Items.Any(Function(i) i.Name = "probe.bin") AndAlso
                                   afterRename.Items.Any(Function(i) i.IsFolder AndAlso i.Name = "sub-renamed") AndAlso
                                   Not afterRename.Items.Any(Function(i) i.Name = "sub")
                    If Not renameOk Then
                        AddStep(steps, "rename", "FAIL", "renamed file or folder not reflected in remote listing", sw.ElapsedMilliseconds, pin)
                    Else
                        AddStep(steps, "rename", "PASS", "renamed file and folder in place and verified listing", sw.ElapsedMilliseconds, pin)
                    End If

                    ' 7d. copy-out with SHA-256 verification
                    sw.Restart()
                    Dim downloadDir = Path.Combine(localScratch, "out")
                    Dim download As New DeviceTransfer()
                    Dim downloaded = download.CopyOut(target.ResourceId, remoteScratch, {"probe-renamed.bin"}, downloadDir, False, ct)
                    Dim downloadedFile = Path.Combine(downloadDir, "probe-renamed.bin")
                    Dim leftoverParts = If(Directory.Exists(downloadDir), Directory.EnumerateFiles(downloadDir, "*" & DeviceTransfer.PartSuffix, SearchOption.AllDirectories).Any(), False)
                    Dim actualHash = If(File.Exists(downloadedFile), Sha256Hex(downloadedFile), "")
                    If Not downloaded OrElse download.Done <> 1 OrElse leftoverParts OrElse Not String.Equals(expectedHash, actualHash, StringComparison.Ordinal) Then
                        AddStep(steps, "copy-out", "FAIL", "download, hash match, or temp-part cleanup failed", sw.ElapsedMilliseconds, pin)
                    Else
                        AddStep(steps, "copy-out", "PASS", "downloaded and verified SHA-256 match with no leftover part files", sw.ElapsedMilliseconds, pin)
                    End If

                    ' 7e. error-handling
                    sw.Restart()
                    Dim dupRejected = False
                    Try
                        DeviceTransfer.MakeFolder(target.ResourceId, subTo, ct)
                    Catch ex As DeviceFailure When ex.Kind = DeviceFailureKind.Exists
                        dupRejected = True
                    End Try
                    Dim traversalRejected = False
                    Try
                        DeviceTransfer.Rename(target.ResourceId, fileTo, "../escape", ct)
                    Catch ex As DeviceFailure When ex.Kind = DeviceFailureKind.Denied
                        traversalRejected = True
                    End Try
                    Dim collisionRejected = False
                    Try
                        DeviceTransfer.Rename(target.ResourceId, fileTo, subTo, ct)
                    Catch ex As DeviceFailure When ex.Kind = DeviceFailureKind.Exists
                        collisionRejected = True
                    End Try
                    Dim missingList = DevicePlace.Read(DevicePlace.PathOf(target.ResourceId, DevicePaths.Join(remoteScratch, "no-such-dir")), ct)
                    Dim missingRejected = missingList IsNot Nothing AndAlso missingList.ErrorCode <> 0
                    If dupRejected AndAlso traversalRejected AndAlso collisionRejected AndAlso missingRejected Then
                        AddStep(steps, "error-handling", "PASS", "duplicate mkdir, traversal rename, collision rename, and missing read all refused", sw.ElapsedMilliseconds, pin)
                    Else
                        AddStep(steps, "error-handling", "FAIL", $"dup={dupRejected} traversal={traversalRejected} collision={collisionRejected} missing={missingRejected}", sw.ElapsedMilliseconds, pin)
                    End If
                Catch ex As OperationCanceledException When ex.Message.StartsWith("abort after ", StringComparison.Ordinal)
                    ' step already recorded FAIL; proceed to Finally cleanup
                Finally
                    sw.Restart()
                    If scratchCreated Then
                        Try
                            DeviceTransfer.DeleteTree(target.ResourceId, remoteScratch, True, CancellationToken.None)
                            Dim afterDelete = DevicePlace.Read(DevicePlace.PathOf(target.ResourceId), CancellationToken.None)
                            Dim gone = afterDelete IsNot Nothing AndAlso afterDelete.ErrorCode = 0 AndAlso
                                       Not afterDelete.Items.Any(Function(i) String.Equals(i.Name, remoteScratch, StringComparison.Ordinal))
                            If gone Then
                                AddStep(steps, "delete-cleanup", "PASS", "deleted scratch folder and verified removal", sw.ElapsedMilliseconds, pin)
                            Else
                                AddStep(steps, "delete-cleanup", "FAIL", "scratch folder still visible after DeleteTree", sw.ElapsedMilliseconds, pin)
                            End If
                        Catch ex As Exception
                            AddStep(steps, "delete-cleanup", "FAIL", "cleanup failed: " & ex.GetType().Name, sw.ElapsedMilliseconds, pin)
                        End Try
                    End If
                End Try
            Catch ex As DeviceFailure
                Dim status = If(ex.Kind = DeviceFailureKind.Offline OrElse ex.Kind = DeviceFailureKind.TimedOut OrElse ex.Kind = DeviceFailureKind.NotConnected, "COULD NOT VERIFY", "FAIL")
                AddStep(steps, "probe-runtime", status, ex.Kind.ToString() & ": " & ex.Words("en"), 0, pin)
            Catch ex As OperationCanceledException
                AddStep(steps, "probe-runtime", "COULD NOT VERIFY", "probe timed out or cancelled", 0, pin)
            Catch ex As Exception
                AddStep(steps, "probe-runtime", "FAIL", "unexpected " & ex.GetType().Name, 0, pin)
            Finally
                ' 8. Secret/PIN leak check & cleanup
                Dim leakSw = Stopwatch.StartNew()
                Try
                    If isFake Then
                        DeviceSessions.ResetForTest()
                        DeviceSessions.ClientForTest = savedClient
                        DeviceSessions.EntryIdForTest = savedEntry
                        DeviceSessions.SetFoldersForTest(savedFolders)
                    Else
                        DeviceSessions.CloseAll()
                    End If
                Catch
                End Try
                Try
                    If Directory.Exists(localScratch) Then Directory.Delete(localScratch, True)
                Catch
                End Try
                Dim pinsCleared = (DevicePins.Count = 0)
                Dim settingsLeak As String = Nothing
                If Not String.IsNullOrEmpty(pin) Then
                    Try
                        Dim settingsFolder = SettingsStore.ResolveFolder(AppContext.BaseDirectory)
                        settingsLeak = SelfTestExchange.FolderHolds(settingsFolder, {CommanderExchange.SecretsDirectory()}, {pin})
                    Catch
                    End Try
                End If
                Dim leakOk = pinsCleared AndAlso settingsLeak Is Nothing
                If leakOk Then
                    AddStep(steps, "no-secret-leak", "PASS", "in-memory PINs cleared and no PIN found in settings", leakSw.ElapsedMilliseconds, pin)
                Else
                    AddStep(steps, "no-secret-leak", "FAIL", $"pinsCleared={pinsCleared} settingsLeak={(settingsLeak IsNot Nothing)}", leakSw.ElapsedMilliseconds, pin)
                End If

                Dim json = BuildReport(mode, target, steps, pin)
                If Not String.IsNullOrEmpty(pin) AndAlso json.Contains(pin, StringComparison.Ordinal) Then
                    steps.RemoveAll(Function(s) s.Id = "no-secret-leak")
                    AddStep(steps, "no-secret-leak", "FAIL", "serialized report contained PIN value", 0, pin)
                    json = BuildReport(mode, target, steps, pin)
                End If
                WriteReport(opts.OutPath, json)
            End Try
        End Using

        Dim finalVerdict = ComputeVerdict(steps)
        Console.WriteLine("probe-remote-exchange: " & finalVerdict & " (mode=" & mode & ", steps=" & steps.Count & ")")
        Return ExitCodeFor(finalVerdict)
    End Function

End Module
