Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Net.Http
Imports System.Text.Json.Nodes
Imports System.Threading

' Published SFTP folders on the exchange fixture's peer, through the real kit and Commander client.
Friend Module SelfTestDeviceServer
    Private Const Pin As String = "836291"
    Private Const Password As String = "fixture-folder-password-452"

    Private Sub Check(name As String, ok As Boolean)
        SelfTest.Check("exch:server-folder-" & name, ok)
    End Sub

    Private Function Post(http As HttpClient, control As String, route As String, json As String) As JsonNode
        Using payload As New StringContent(json, Text.Encoding.UTF8, "application/json")
            Using response = http.PostAsync("http://" & control & route, payload).GetAwaiter().GetResult()
                response.EnsureSuccessStatusCode()
                Return JsonNode.Parse(response.Content.ReadAsStringAsync().GetAwaiter().GetResult())
            End Using
        End Using
    End Function

    Private Function Create(http As HttpClient, control As String, name As String, Optional tunnel As Boolean = False,
                            Optional guarded As Boolean = False, Optional unsupported As Boolean = False) As JsonNode
        Dim spec As New JsonObject From {
            {"name", JsonValue.Create(name)}, {"rootName", JsonValue.Create(name)}, {"password", JsonValue.Create(Password)},
            {"tunnelOnly", JsonValue.Create(tunnel)}, {"unsupported", JsonValue.Create(unsupported)},
            {"files", JsonNode.Parse("[{""path"":""first.txt"",""text"":""alpha""},{""path"":""sub/child.txt"",""text"":""beta""},{""path"":""large.bin"",""size"":524288}]")}}
        If guarded Then spec.Add("pin", JsonValue.Create(Pin))
        Return Post(http, control, "/resources/create", spec.ToJsonString())("resource")
    End Function

    Private Function Id(resource As JsonNode) As String
        Return resource("resourceId").GetValue(Of String)()
    End Function

    Private Function Read(id As String, Optional inner As String = "") As FolderReader.Result
        Return DevicePlace.Read(DevicePlace.PathOf(id, inner), CancellationToken.None)
    End Function

    Private Function HasFile(list As FolderReader.Result, name As String) As Boolean
        Return list IsNot Nothing AndAlso list.ErrorCode = 0 AndAlso list.Items.Any(Function(i) i.Name = name AndAlso Not i.IsFolder)
    End Function

    Private Function TextIs(path As String, expected As String) As Boolean
        Return File.Exists(path) AndAlso File.ReadAllText(path) = expected
    End Function

    Private Sub Fault(http As HttpClient, control As String, resourceId As String, field As String, value As JsonNode,
                      Optional times As Integer = 0)
        Dim spec As New JsonObject From {{"resourceId", JsonValue.Create(resourceId)}, {field, value}}
        If field = "dropAfterBytes" Then spec.Add("dropTimes", JsonValue.Create(times))
        Post(http, control, "/resources/fault", spec.ToJsonString())
    End Sub

    Friend Sub Run(root As String, serverFolder As String, control As String, peerId As String)
        Dim scratch = Path.Combine(root, "device-server-test")
        Directory.CreateDirectory(scratch)
        Using http As New HttpClient() With {.Timeout = TimeSpan.FromSeconds(15)}
            Try
                Dim direct = Create(http, control, "Direct")
                Dim tunnel = Create(http, control, "Tunnel", tunnel:=True)
                Dim locked = Create(http, control, "Protected", guarded:=True)
                Dim future = Create(http, control, "Future", unsupported:=True)
                Dim directId = Id(direct), tunnelId = Id(tunnel), pinId = Id(locked), futureId = Id(future)
                Dim entryId = DeviceSessions.EntryId()
                Dim list = DeviceSessions.ReadFoldersAsync().GetAwaiter().GetResult()
                Check("directory", list.Where(Function(f) {directId, tunnelId, pinId, futureId}.Contains(f.ResourceId) AndAlso f.DeviceId = peerId).Count() = 4)
                Check("direct-list", HasFile(Read(directId), "first.txt") AndAlso HasFile(Read(directId, "sub"), "child.txt"))
                Check("tunnel-list", tunnel("hosts").AsArray().Count = 0 AndAlso HasFile(Read(tunnelId), "first.txt"))

                Dim output = Path.Combine(scratch, "out")
                Dim down As New DeviceTransfer()
                Dim ticks = 0
                AddHandler down.Progressed, Sub() ticks += 1
                Dim downloaded = down.CopyOut(directId, "", {"first.txt", "sub"}, output, False, CancellationToken.None)
                Check("copy-out", downloaded AndAlso down.Done = 2 AndAlso down.BytesDone = down.BytesTotal AndAlso ticks > 2 AndAlso
                      TextIs(Path.Combine(output, "first.txt"), "alpha") AndAlso TextIs(Path.Combine(output, "sub", "child.txt"), "beta"))

                Dim upload = Path.Combine(scratch, "up.txt")
                File.WriteAllText(upload, "arrival")
                Dim up As New DeviceTransfer()
                ticks = 0
                AddHandler up.Progressed, Sub() ticks += 1
                Dim uploaded = up.CopyIn({upload}, tunnelId, "", False, CancellationToken.None)
                Dim remoteRoot = tunnel("scratch").GetValue(Of String)()
                Check("copy-in", uploaded AndAlso up.Done = 1 AndAlso up.BytesDone = up.BytesTotal AndAlso ticks > 1 AndAlso
                      TextIs(Path.Combine(remoteRoot, "up.txt"), "arrival") AndAlso File.Exists(upload))

                Dim savedTemp = CommanderTemp.RootOverride
                Try
                    CommanderTemp.RootOverride = Path.Combine(scratch, "bridge")
                    Dim zipPath = Path.Combine(scratch, "bridge.zip")
                    Using archive = IO.Compression.ZipFile.Open(zipPath, IO.Compression.ZipArchiveMode.Create)
                        archive.CreateEntry("existing.txt")
                    End Using
                    Dim toZip As New DeviceTransfer(), fromZip As New DeviceTransfer()
                    Dim archived = DeviceBridge.Copy(DevicePlace.PathOf(tunnelId), zipPath, {"up.txt"}, False, Nothing, toZip, CancellationToken.None)
                    Dim returned = DeviceBridge.Copy(zipPath, DevicePlace.PathOf(directId), {"up.txt"}, False, Nothing, fromZip, CancellationToken.None)
                    Check("archive-bridge", archived AndAlso returned AndAlso toZip.Done = 1 AndAlso fromZip.Done = 1 AndAlso
                          TextIs(Path.Combine(direct("scratch").GetValue(Of String)(), "up.txt"), "arrival"))
                Finally
                    CommanderTemp.RootOverride = savedTemp
                End Try

                DeviceTransfer.MakeFolder(tunnelId, "made", CancellationToken.None)
                Dim made = Directory.Exists(Path.Combine(remoteRoot, "made"))
                DeviceTransfer.DeleteTree(tunnelId, "made", True, CancellationToken.None)
                Check("mkdir-delete", made AndAlso Not Directory.Exists(Path.Combine(remoteRoot, "made")))

                ' In-place file and folder rename over real SFTP tunnel (FILEDO-1624).
                DeviceTransfer.Rename(tunnelId, "up.txt", "up-renamed.txt", CancellationToken.None)
                Dim fileRenOk = HasFile(Read(tunnelId), "up-renamed.txt") AndAlso Not HasFile(Read(tunnelId), "up.txt") AndAlso
                                TextIs(Path.Combine(remoteRoot, "up-renamed.txt"), "arrival")
                Dim renCollided = False
                Try
                    DeviceTransfer.Rename(tunnelId, "up-renamed.txt", "first.txt", CancellationToken.None)
                Catch ex As DeviceFailure When ex.Kind = DeviceFailureKind.Exists
                    renCollided = True
                End Try
                DeviceTransfer.MakeFolder(tunnelId, "ren-dir", CancellationToken.None)
                DeviceTransfer.Rename(tunnelId, "ren-dir", "ren-dir-2", CancellationToken.None)
                Dim dirRenOk = Directory.Exists(Path.Combine(remoteRoot, "ren-dir-2")) AndAlso Not Directory.Exists(Path.Combine(remoteRoot, "ren-dir"))
                DeviceTransfer.DeleteTree(tunnelId, "ren-dir-2", True, CancellationToken.None)
                DeviceTransfer.Rename(tunnelId, "up-renamed.txt", "up.txt", CancellationToken.None)
                Check("rename", fileRenOk AndAlso renCollided AndAlso dirRenOk AndAlso HasFile(Read(tunnelId), "up.txt"))

                ' A stop during a download may retain earlier completed files, but never publishes a partial file.
                Using stopJob As New CancellationTokenSource()
                    Dim stopped As New DeviceTransfer()
                    AddHandler stopped.Progressed, Sub()
                                                       If stopped.BytesDone > 0 Then stopJob.Cancel()
                                                   End Sub
                    Dim stopFolder = Path.Combine(scratch, "stopped")
                    Dim ok = stopped.CopyOut(directId, "", {"large.bin"}, stopFolder, False, stopJob.Token)
                    Check("stop", stopJob.IsCancellationRequested AndAlso Not ok AndAlso Not File.Exists(Path.Combine(stopFolder, "large.bin")) AndAlso
                          Not Directory.EnumerateFiles(stopFolder, "*" & DeviceTransfer.PartSuffix).Any())
                End Using
                DeviceSessions.Drop(directId)

                Fault(http, control, directId, "dropAfterBytes", JsonValue.Create(8192), DeviceTransfer.MaxTransferAttempts)
                Dim dropped As New DeviceTransfer()
                Dim dropFolder = Path.Combine(scratch, "drop")
                Dim copied = dropped.CopyOut(directId, "", {"first.txt", "large.bin", "sub"}, dropFolder, False, CancellationToken.None)
                Dim summary = CommanderWindow.DeviceSummary(dropped, CancellationToken.None, "en")
                Check("dropped-copy", Not copied AndAlso dropped.Broke IsNot Nothing AndAlso dropped.Broke.IsTransport AndAlso
                      dropped.Copied.Contains("first.txt") AndAlso dropped.Unfinished.SequenceEqual({"large.bin", "sub"}) AndAlso
                      TextIs(Path.Combine(dropFolder, "first.txt"), "alpha") AndAlso Not File.Exists(Path.Combine(dropFolder, "large.bin")) AndAlso
                      Not Directory.EnumerateFiles(dropFolder, "*" & DeviceTransfer.PartSuffix).Any() AndAlso
                      summary IsNot Nothing AndAlso Not summary.Contains("first.txt") AndAlso summary.Contains("large.bin") AndAlso summary.Contains("1 of ") AndAlso
                      File.Exists(Path.Combine(direct("scratch").GetValue(Of String)(), "large.bin")))
                Check("reconnect", HasFile(Read(directId), "first.txt"))

                For Each id_ In {directId, tunnelId}
                    DeviceSessions.Drop(id_)
                    Fault(http, control, id_, "hostKey", JsonValue.Create(True))
                    Dim changed = Read(id_)
                    Check(If(id_ = directId, "direct-key-refused", "tunnel-key-refused"), changed.ErrorCode <> 0 AndAlso
                          changed.Problem = ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.KeyChanged)))
                    Fault(http, control, id_, "hostKey", JsonValue.Create(False))
                Next

                Dim futureFolder = DeviceSessions.FolderOf(futureId)
                Dim unavailable = Read(futureId)
                Check("unsupported", futureFolder IsNot Nothing AndAlso Not futureFolder.CanOpen AndAlso unavailable.ErrorCode <> 0 AndAlso
                      unavailable.Problem = ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Unsupported)))

                Dim noPin = Read(pinId)
                DevicePins.Put(entryId, pinId, "000000")
                Dim wrong = Read(pinId)
                Check("wrong-pin", noPin.Problem = ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.PinNeeded)) AndAlso
                      wrong.Problem = ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.WrongPin)) AndAlso DevicePins.Get(entryId, pinId) Is Nothing)
                DevicePins.Put(entryId, pinId, Pin)
                Dim correct = Read(pinId)
                ' A reconnect authenticates again with the same in-memory PIN, without asking the person.
                DeviceSessions.Drop(pinId)
                Dim again = Read(pinId)
                Check("pin-once", HasFile(correct, "first.txt") AndAlso HasFile(again, "first.txt") AndAlso DevicePins.Get(entryId, pinId) = Pin)

                Dim views As New ArchiveViews() With {.Root = Path.Combine(scratch, "views"), .Source = DevicePlace.Current}
                Dim session As String = Nothing, problem As String = Nothing
                Dim copies = views.CopyOut(DevicePlace.PathOf(pinId), {"first.txt"}, session, problem)
                Dim complete = copies IsNot Nothing AndAlso copies.Count = 1 AndAlso TextIs(copies(0), "alpha")
                views.Remove(session)
                Check("temporary-copy", complete AndAlso Not Directory.Exists(session))

                Dim settingsFolder = SettingsStore.ResolveFolder(AppContext.BaseDirectory)
                Dim needles = {Pin, Password}
                Check("credentials-not-stored", SelfTestExchange.FolderHolds(root, {serverFolder, CommanderExchange.SecretsDirectory()}, needles) Is Nothing AndAlso
                      SelfTestExchange.FolderHolds(settingsFolder, {CommanderExchange.SecretsDirectory()}, needles) Is Nothing)

                Post(http, control, "/resources/remove", New JsonObject From {{"resourceId", JsonValue.Create(pinId)}}.ToJsonString())
                DeviceSessions.ReadFoldersAsync().GetAwaiter().GetResult()
                Check("removed-forgets-pin", DeviceSessions.FolderOf(pinId) Is Nothing AndAlso DevicePins.Get(entryId, pinId) Is Nothing)
            Catch ex As Exception
                ' The failure type is enough for the log. Access descriptors and the test PIN stay out of it.
                SelfTest.Check("exch:server-folder-no-exception", False, ex.GetType().Name)
            Finally
                DeviceSessions.CloseAll()
            End Try
        End Using
    End Sub
End Module
