Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes

' The device exchange in filedo_commander.exe --selftest (FILEDO-0451). Static rows prove the host values of
' DEVICE-EXCHANGE section 61 (product, roles, the per-PC secret store apart from the settings folder), the device
' order, the plain words (every language, no network terms on the happy path) and the refusals of every input kind.
' With FILEDO_EXCHANGE_FIXTURE naming the exchange lab's local test server (FMS_Win's exchange-fault-fixture.exe,
' built by tests\prove-commander-exchange.ps1) the server rows run against it on loopback: sign-in from an invitation
' file, a QR picture and the connection text, a wrong password, the device list (online first, this PC marked), a
' text search of the settings folder for the device id, login and password, a revoked device that asks again,
' sign-out, and a changed server key that asks again. Everything lives in the scratch folder and a scratch HKCU key.
' The send rows (FILEDO-0453) stand in for the kit's delivery call: which devices are offered, that three files go
' with their names and sizes, that a folder goes as one zip, and the words for every way a delivery ends. With the
' test server the same is sent to its peer device for real, and a file the peer sends is received into Commander's
' own folder (a scratch one here) and counted.
Friend Module SelfTestExchange

    Friend Const FixtureVariable As String = "FILEDO_EXCHANGE_FIXTURE"

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    ' The scratch places of the kit, set before the window is built so nothing reaches the real store.
    Friend Function ScratchPlaces(root As String) As Tuple(Of String, String)
        Return Tuple.Create("Software\FileDO\Commander\ExchangeSelfTest-" & Path.GetFileName(root), Path.Combine(root, "exchange-secrets"))
    End Function

    Friend Sub Run(root As String)
        CheckStatic(root)
        CheckConnectionLifecycle(root)
        SelfTestExchangeCli.Run(root)
        SelfTestExchangeCircle.Run(root)
        SelfTestExchangeLink.Run(root)
        SelfTestMyDevices.Run(root)
        SelfTestExchangeLocalHandover.Run(root)
        SelfTestDrive.Run(root)
        SelfTestDriveExchange.Run(root)
        CheckSend(root)
        CheckReceiveWords(root)
        SelfTestExchangeShare.CheckStatic(root)
        SelfTestExchangePublish.CheckStatic(root)
        SelfTestExchangeOffered.Run(root)
        SelfTestOfferedFolders.Run(root)
        Dim fixture = Environment.GetEnvironmentVariable(FixtureVariable)
        If String.IsNullOrWhiteSpace(fixture) Then Return
        If Not File.Exists(fixture) Then
            Check("exch:fixture-found", False, FixtureVariable & " names no file: " & fixture)
            Return
        End If
        CheckWithServer(root, fixture)
    End Sub

    Friend Sub CheckStatic(root As String)
        CommanderExchange.PlacesForTest = ScratchPlaces(root)
        Dim host = CommanderExchange.HostValues()
        Check("exch:product", host.Product = "filedo-windows")
        Check("exch:roles", host.Roles.SequenceEqual({"resource-consumer", "file-inbox", "clipboard"}) AndAlso
              Not host.Roles.Any(Function(r) r = "resource-producer" OrElse r = "broadcaster" OrElse r = "receiver"),
              String.Join(",", host.Roles))
        Dim local = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "FileDO", "Commander", "exchange")
        Dim secrets = CommanderExchange.DefaultSecretsDirectory()
        Check("exch:secrets-per-pc", secrets = local AndAlso CommanderExchange.RegistryKeyPath = "Software\FileDO\Commander\Exchange" AndAlso
              host.SecretsDirectory = ScratchPlaces(root).Item2, secrets)
        Dim settingsDefault = SettingsStore.DefaultFolder(AppContext.BaseDirectory)
        Check("exch:secrets-apart-from-settings", CommanderExchange.IsApartFrom(settingsDefault, secrets) AndAlso
              CommanderExchange.IsApartFrom(SettingsStore.ResolveFolder(AppContext.BaseDirectory), secrets), settingsDefault)
        Check("exch:apart-rule", Not CommanderExchange.IsApartFrom("C:\a", "C:\a\b") AndAlso Not CommanderExchange.IsApartFrom("C:\a\b", "C:\a") AndAlso
              CommanderExchange.IsApartFrom("C:\a", "C:\ab") AndAlso Not CommanderExchange.IsApartFrom("", "C:\a"))

        Dim rows = {Row("Zed", "offline", False), Row("Beta", "online", False), Row("Yard", "online", True), Row("Alpha", "online", False)}
        Dim names = String.Join(",", CommanderExchange.Ordered(rows).Select(Function(r) r.Name))
        Check("exch:order-online-first", names = "Yard,Alpha,Beta,Zed", names)
        Dim offlineHere = String.Join(",", CommanderExchange.Ordered({Row("B", "offline", True), Row("A", "online", False)}).Select(Function(r) r.Name))
        Check("exch:order-offline-this-pc-after-online", offlineHere = "A,B", offlineHere)

        Dim badLines As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            Dim mine = CommanderExchange.DeviceLine(Row("Desk", "online", True), lang)
            Dim other = CommanderExchange.DeviceLine(Row("Phone", "offline", False), lang)
            If Not mine.Contains(ExchangeTexts.T("exch.thisPc", lang)) OrElse Not mine.Contains(ExchangeTexts.T("exch.online", lang)) OrElse
               other.Contains(ExchangeTexts.T("exch.thisPc", lang)) OrElse Not other.Contains(ExchangeTexts.T("exch.offline", lang)) Then badLines.Add(lang)
        Next
        Check("exch:device-line-marks-this-pc", badLines.Count = 0, String.Join(",", badLines))
        ' FILEDO-1593 (item JA): the default name, its 64-unit cut and what a sign-in keeps
        Dim cut = ExchangeDeviceName.DefaultName(New String("a"c, 54) & Char.ConvertFromUtf32(&H1F600) & "tail")
        Check("exch:device-name-default", ExchangeDeviceName.DefaultName(" " & ChrW(1) & "my " & vbTab & " pc ") = "my pc (FileDO)" AndAlso
              ExchangeDeviceName.DefaultName("") = "Windows PC (FileDO)" AndAlso ExchangeDeviceName.DefaultName("X (filedo)") = "X (filedo)" AndAlso
              cut = New String("a"c, 54) & " (FileDO)", cut)
        Check("exch:device-name-kept", ExchangeDeviceName.ForSignIn(" Desk (old) ", "Stored") = "Desk (old)" AndAlso
              ExchangeDeviceName.ForSignIn("", "MARK") = "MARK" AndAlso ExchangeDeviceName.ForSignIn("", "") = ExchangeDeviceName.DefaultName())
        Check("exch:device-name-host", ExchangeDeviceName.HostPart("MARK (FMS Share)") = "MARK" AndAlso
              ExchangeDeviceName.HostPart("Desk (old)") = "Desk (old)" AndAlso
              ExchangeDeviceName.HostPart("Galaxy Tab A (8.0"", 2019) (FMS)") = "Galaxy Tab A (8.0"", 2019)")
        Check("exch:program-names", CommanderExchange.ProgramName("filedo-windows", "en") = "FileDO Commander" AndAlso
              CommanderExchange.ProgramName("fms-windows", "en") = "Fast Media Sorter & Sharing for Windows" AndAlso
              CommanderExchange.ProgramName("fms-android", "ru").Contains("FastMediaSorter") AndAlso
              CommanderExchange.ProgramName("new-thing", "en") = "new-thing")

        Check("exch:texts-complete", ExchangeTexts.Missing().Count = 0, String.Join("; ", ExchangeTexts.Missing().Take(5)))
        ' no network terms on the happy path (FILEDO-0385 section 3 item 6)
        Dim network = {"server", "endpoint", "host", "port", "tls", "ip address", "certificate", "token"}
        Dim happy = {"exch.devices", "exch.button", "exch.signIn", "exch.signOut", "exch.signOut.ask", "exch.signOut.done", "exch.signedIn",
                     "exch.loading", "exch.online", "exch.offline", "exch.thisPc", "exch.open", "exch.dlg.title", "exch.dlg.intro",
                     "exch.dlg.text", "exch.dlg.file", "exch.dlg.login", "exch.dlg.password", "exch.dlg.device", "exch.dlg.go", "exch.win.state",
                     "exch.win.program", "exch.win.isThisPc", "exch.win.takesFiles"}
        Dim networky = happy.Where(Function(k) network.Any(Function(w) ExchangeTexts.T(k, "en").ToLowerInvariant().Contains(w))).ToList()
        Check("exch:no-network-words", networky.Count = 0, String.Join(",", networky))
        Dim reasons = {ExchangeKitSignInRequiredReason.DeviceRevoked, ExchangeKitSignInRequiredReason.TokenNotAccepted,
                       ExchangeKitSignInRequiredReason.ServerKeyChanged}
        Check("exch:asks-again-words", reasons.Select(Function(r) CommanderExchange.AsksAgainText(r, "en")).Distinct().Count() = 3 AndAlso
              reasons.All(Function(r) Not CommanderExchange.AsksAgainText(r, "uk").StartsWith("exch.", StringComparison.Ordinal)))
        ' DEVICE-EXCHANGE 1.41 item IL: the canonical session-replaced state row, verbatim in every shipped language.
        Check("exch:session-replaced-verbatim",
              ExchangeTexts.T("exch.session.replaced", "en") = "This device is connected from another copy of the program. Close the other copy to restore the connection here." AndAlso
              ExchangeTexts.T("exch.session.replaced", "ru") = "Это устройство подключено из другой копии программы. Закройте другую копию, чтобы восстановить связь здесь." AndAlso
              ExchangeTexts.T("exch.session.replaced", "uk") = "Цей пристрій підключено з іншої копії програми. Закрийте іншу копію, щоб відновити зв'язок тут.",
              ExchangeTexts.T("exch.session.replaced", "en"))
        Dim replacedMissing = SharedPrefs.Languages.Where(Function(lang) ExchangeTexts.T("exch.session.replaced", lang).StartsWith("exch.", StringComparison.Ordinal)).ToList()
        Check("exch:session-replaced-locales", replacedMissing.Count = 0 AndAlso
              Not ExchangeTexts.T("exch.session.replaced", "en").ToLowerInvariant().Contains("update"), String.Join(",", replacedMissing))
        Check("exch:session-replaced-signal",
              CommanderExchange.ReplacedAfter(False, ExchangeKitConnectionState.Reconnecting, "session-replaced") AndAlso
              CommanderExchange.ReplacedAfter(True, ExchangeKitConnectionState.Connecting, "") AndAlso
              Not CommanderExchange.ReplacedAfter(True, ExchangeKitConnectionState.Online, "") AndAlso
              Not CommanderExchange.ReplacedAfter(True, ExchangeKitConnectionState.Stopped, "") AndAlso
              Not CommanderExchange.ReplacedAfter(False, ExchangeKitConnectionState.Connecting, ""))

        Dim empty = ExchangeKitSignInInput.FromText("")
        Dim junk = ExchangeKitSignInInput.FromText("not a string at all")
        Dim missingFile = ExchangeKitSignInInput.FromFile(Path.Combine(root, "no-such-invitation.fmsexch"))
        Dim notPicture = Path.Combine(root, "not-a-picture.png")
        File.WriteAllBytes(notPicture, {1, 2, 3, 4, 5})
        Dim noQr = ExchangeKitSignInInput.FromFile(notPicture)
        Check("exch:input-refusals", empty.Refusal = ExchangeKitInputRefusal.Empty AndAlso junk.Refusal = ExchangeKitInputRefusal.NotAccepted AndAlso
              missingFile.Refusal = ExchangeKitInputRefusal.FileUnreadable AndAlso noQr.Refusal = ExchangeKitInputRefusal.NoQrCode,
              empty.Refusal.ToString() & "," & junk.Refusal.ToString() & "," & missingFile.Refusal.ToString() & "," & noQr.Refusal.ToString())
        Dim words = {empty, junk, missingFile, noQr}.Select(Function(i) CommanderExchange.InputText(i, "en")).ToList()
        Check("exch:input-refusal-words", words.Distinct().Count() = 4 AndAlso words.All(Function(w) w <> "" AndAlso Not w.StartsWith("exch.", StringComparison.Ordinal)),
              String.Join(" | ", words))

        CommanderExchange.ResetForTest()
        Check("exch:fresh-pc-signed-out", CommanderExchange.State() = ExchangeState.SignedOut AndAlso CommanderExchange.Devices().Count = 0)

        Dim rId As String = Nothing, rFrom As String = "", rTo As String = "", rErr As String = ""
        Dim rOk = CommanderWindow.ValidateDeviceRename(DevicePlace.PathOf("res-1", "sub"), "old.txt", "new.txt", rId, rFrom, rTo, rErr)
        Dim renameLocalBad = SharedPrefs.Languages.Where(Function(lang)
                                                             Dim txt = ExchangeTexts.T("exch.folder.run.rename", lang)
                                                             Return txt.StartsWith("exch.", StringComparison.Ordinal) OrElse Not txt.Contains("{0}") OrElse Not txt.Contains("{1}")
                                                         End Function).ToList()
        Check("exch:remote-rename-wired",
              CommanderWindow.IsAllowedOnDevice("file.rename") AndAlso rOk AndAlso rId = "res-1" AndAlso
              rFrom = "sub/old.txt" AndAlso rTo = "sub/new.txt" AndAlso renameLocalBad.Count = 0,
              $"allowed={CommanderWindow.IsAllowedOnDevice("file.rename")} ok={rOk} from={rFrom} to={rTo} badLang={String.Join(",", renameLocalBad)}")
    End Sub

    ' Fake disposable hold for deterministic single-owner connection lifecycle self-tests (FILEDO-1564).
    Private NotInheritable Class FakeHold
        Implements IAsyncDisposable

        Public Disposed As Integer

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Threading.Interlocked.Increment(Disposed)
            Return ValueTask.CompletedTask
        End Function
    End Class

    Private Function IsConnectionLockFree(secretsDir As String) As Boolean
        Dim lockPath = Path.Combine(secretsDir, ExchangeConnectionOwner.LockFileName)
        If Not File.Exists(lockPath) Then Return True
        Try
            Using fs As New FileStream(lockPath, FileMode.Open, FileAccess.ReadWrite, FileShare.None)
                Return True
            End Using
        Catch ex As IOException
            Return False
        End Try
    End Function

    Friend Sub CheckConnectionLifecycle(root As String)
        Dim secrets = Path.Combine(root, "exchange-conn-secrets")
        Directory.CreateDirectory(secrets)
        Dim win1 As New Object()
        Dim win2 As New Object()

        ' 1. Signed out -> attaching a window acquires no hold and does not hold connection.lock.
        Dim acquires1 = 0
        Dim owner1 As New ExchangeConnectionOwner(
            Function() secrets,
            Function() "",
            Function(id, ct)
                Threading.Interlocked.Increment(acquires1)
                Return Task.FromResult(Of IAsyncDisposable)(New FakeHold())
            End Function,
            Sub(r)
            End Sub,
            25)
        Try
            owner1.AttachWindowAsync(win1).GetAwaiter().GetResult()
            Check("exch:conn-signed-out-no-hold", Not owner1.IsOwner AndAlso acquires1 = 0 AndAlso IsConnectionLockFree(secrets),
                  "isOwner=" & owner1.IsOwner & " acquires=" & acquires1)
        Finally
            owner1.StopAsync(500).GetAwaiter().GetResult()
        End Try

        ' 2. Sign-in and sign-out lifecycle transitions.
        Dim currentEntry = ""
        Dim holds2 As New List(Of FakeHold)()
        Dim events2 As New List(Of Boolean)()
        Dim owner2 As New ExchangeConnectionOwner(
            Function() secrets,
            Function() currentEntry,
            Function(id, ct)
                Dim h As New FakeHold()
                SyncLock holds2
                    holds2.Add(h)
                End SyncLock
                Return Task.FromResult(Of IAsyncDisposable)(h)
            End Function,
            Sub(r)
            End Sub,
            25)
        AddHandler owner2.OwnershipChanged, Sub(s, v) events2.Add(v)
        Try
            owner2.AttachWindowAsync(win1).GetAwaiter().GetResult()
            currentEntry = "entry-1"
            owner2.RefreshAsync().GetAwaiter().GetResult()
            Dim signedInOk = owner2.IsOwner AndAlso owner2.HeldEntryId = "entry-1" AndAlso
                             Not IsConnectionLockFree(secrets) AndAlso holds2.Count = 1 AndAlso events2.SequenceEqual({True})
            currentEntry = ""
            owner2.RefreshAsync().GetAwaiter().GetResult()
            Dim signedOutOk = Not owner2.IsOwner AndAlso owner2.HeldEntryId = "" AndAlso
                              IsConnectionLockFree(secrets) AndAlso holds2(0).Disposed = 1 AndAlso events2.SequenceEqual({True, False})
            Check("exch:conn-sign-in-and-sign-out-lifecycle", signedInOk AndAlso signedOutOk,
                  "signedIn=" & signedInOk & " signedOut=" & signedOutOk & " events=" & String.Join(",", events2))
        Finally
            owner2.StopAsync(500).GetAwaiter().GetResult()
        End Try

        ' 3. Multiple windows in one process share one hold until the last window detaches.
        Dim holds3 As New List(Of FakeHold)()
        Dim owner3 As New ExchangeConnectionOwner(
            Function() secrets,
            Function() "entry-1",
            Function(id, ct)
                Dim h As New FakeHold()
                SyncLock holds3
                    holds3.Add(h)
                End SyncLock
                Return Task.FromResult(Of IAsyncDisposable)(h)
            End Function,
            Sub(r)
            End Sub,
            25)
        Try
            owner3.AttachWindowAsync(win1).GetAwaiter().GetResult()
            owner3.AttachWindowAsync(win2).GetAwaiter().GetResult()
            Dim bothOpenOk = owner3.OpenWindowCount = 2 AndAlso owner3.IsOwner AndAlso holds3.Count = 1
            owner3.DetachWindowAsync(win1).GetAwaiter().GetResult()
            Dim oneLeftOk = owner3.OpenWindowCount = 1 AndAlso owner3.IsOwner AndAlso holds3(0).Disposed = 0
            owner3.DetachWindowAsync(win2).GetAwaiter().GetResult()
            Dim noneLeftOk = owner3.OpenWindowCount = 0 AndAlso Not owner3.IsOwner AndAlso holds3(0).Disposed = 1 AndAlso IsConnectionLockFree(secrets)
            Check("exch:conn-multi-window-same-process", bothOpenOk AndAlso oneLeftOk AndAlso noneLeftOk,
                  "both=" & bothOpenOk & " one=" & oneLeftOk & " none=" & noneLeftOk)
        Finally
            owner3.StopAsync(500).GetAwaiter().GetResult()
        End Try

        ' 4. Single-owner contention and handoff across two independent owners sharing one SecretsDirectory.
        Dim acquiresA = 0
        Dim acquiresB = 0
        Dim holdA As FakeHold = Nothing
        Dim holdB As FakeHold = Nothing
        Dim ownerA As New ExchangeConnectionOwner(
            Function() secrets,
            Function() "entry-1",
            Function(id, ct)
                Threading.Interlocked.Increment(acquiresA)
                holdA = New FakeHold()
                Return Task.FromResult(Of IAsyncDisposable)(holdA)
            End Function,
            Sub(r)
            End Sub,
            25)
        Dim ownerB As New ExchangeConnectionOwner(
            Function() secrets,
            Function() "entry-1",
            Function(id, ct)
                Threading.Interlocked.Increment(acquiresB)
                holdB = New FakeHold()
                Return Task.FromResult(Of IAsyncDisposable)(holdB)
            End Function,
            Sub(r)
            End Sub,
            25)
        Try
            ownerA.AttachWindowAsync(win1).GetAwaiter().GetResult()
            ownerB.AttachWindowAsync(win2).GetAwaiter().GetResult()
            Dim contendedOk = ownerA.IsOwner AndAlso acquiresA = 1 AndAlso Not ownerB.IsOwner AndAlso acquiresB = 0
            ownerA.DetachWindowAsync(win1).GetAwaiter().GetResult()
            Dim sw = Stopwatch.StartNew()
            While Not ownerB.IsOwner AndAlso sw.ElapsedMilliseconds < 1500
                Threading.Thread.Sleep(15)
            End While
            Dim handoffOk = Not ownerA.IsOwner AndAlso holdA IsNot Nothing AndAlso holdA.Disposed = 1 AndAlso
                            ownerB.IsOwner AndAlso acquiresB = 1
            ownerB.DetachWindowAsync(win2).GetAwaiter().GetResult()
            Dim releaseOk = Not ownerB.IsOwner AndAlso holdB IsNot Nothing AndAlso holdB.Disposed = 1 AndAlso IsConnectionLockFree(secrets)
            Check("exch:conn-single-owner-contention-and-handoff", contendedOk AndAlso handoffOk AndAlso releaseOk,
                  "contended=" & contendedOk & " handoff=" & handoffOk & " release=" & releaseOk & " ms=" & sw.ElapsedMilliseconds)
        Finally
            ownerA.StopAsync(500).GetAwaiter().GetResult()
            ownerB.StopAsync(500).GetAwaiter().GetResult()
        End Try

        ' 5. RestartAsync disposes the previous hold and acquires a new one while raising ConnectionRestarted.
        Dim holds5 As New List(Of FakeHold)()
        Dim restartedCount = 0
        Dim owner5 As New ExchangeConnectionOwner(
            Function() secrets,
            Function() "entry-1",
            Function(id, ct)
                Dim h As New FakeHold()
                SyncLock holds5
                    holds5.Add(h)
                End SyncLock
                Return Task.FromResult(Of IAsyncDisposable)(h)
            End Function,
            Sub(r)
            End Sub,
            25)
        AddHandler owner5.ConnectionRestarted, Sub(s, e) Threading.Interlocked.Increment(restartedCount)
        Try
            owner5.AttachWindowAsync(win1).GetAwaiter().GetResult()
            owner5.RestartAsync().GetAwaiter().GetResult()
            Check("exch:conn-restart-reacquires",
                  owner5.IsOwner AndAlso holds5.Count = 2 AndAlso holds5(0).Disposed = 1 AndAlso holds5(1).Disposed = 0 AndAlso restartedCount = 1,
                  "holds=" & holds5.Count & " restarted=" & restartedCount)
        Finally
            owner5.StopAsync(500).GetAwaiter().GetResult()
        End Try

        ' 6. Transient failure during hold acquisition releases connection.lock immediately.
        Dim owner6 As New ExchangeConnectionOwner(
            Function() secrets,
            Function() "entry-1",
            Function(id, ct) Task.FromException(Of IAsyncDisposable)(New IOException("network unreachable")),
            Sub(r)
            End Sub,
            25)
        Try
            owner6.AttachWindowAsync(win1).GetAwaiter().GetResult()
            Check("exch:conn-transient-failure-releases-lock", Not owner6.IsOwner AndAlso IsConnectionLockFree(secrets),
                  "isOwner=" & owner6.IsOwner & " lockFree=" & IsConnectionLockFree(secrets))
        Finally
            owner6.StopAsync(500).GetAwaiter().GetResult()
        End Try

        ' 7. Public HoldConnectionAsync exists, FilesArriving forwards, and default roles omit opt-in capabilities.
        Dim holdMethod = GetType(ExchangeKitClient).GetMethod("HoldConnectionAsync", New Type() {GetType(String), GetType(Threading.CancellationToken)})
        Dim arrivingSeen = ""
        Dim arrivingHandler As EventHandler(Of ExchangeKitFilesArrivingEventArgs) = Sub(s, e) arrivingSeen = e.EntryId
        AddHandler CommanderExchange.FilesArriving, arrivingHandler
        Try
            CommanderExchange.RaiseFilesArrivingForTest("entry-push")
        Finally
            RemoveHandler CommanderExchange.FilesArriving, arrivingHandler
        End Try
        Dim defaultRoles = CommanderExchange.HostValues().Roles
        Check("exch:conn-files-arriving-and-default-roles",
              holdMethod IsNot Nothing AndAlso holdMethod.IsPublic AndAlso arrivingSeen = "entry-push" AndAlso
              Not defaultRoles.Contains("resource-producer", StringComparer.Ordinal) AndAlso
              Not defaultRoles.Contains("command-v1", StringComparer.Ordinal),
              "holdMethod=" & (holdMethod IsNot Nothing).ToString() & " arriving=" & arrivingSeen & " roles=" & String.Join(",", defaultRoles))

        ' 8. Command listener transient-failure retry backoff.
        Dim seq = {0, 5, 15, 30}.Select(Function(n) CommanderWindow.NextCommandRetrySeconds(n)).ToArray()
        Check("exch:conn-command-retry-backoff", seq.SequenceEqual({5, 15, 30, 30}), String.Join(",", seq))

        ' 9-16. FILEDO-2029 recovery, standby takeover, broker sharing, session-replaced words, empty-snapshot guard, and panel Retry hook.
        CheckSessionRecoveryAndBroker(root)
    End Sub

    Private NotInheritable Class FakeBrokerBackend
        Implements IExchangeSessionBrokerBackend

        Public Property EntryId As String = "entry-1"
        Public Property Replaced As Boolean
        Public Property MidReadGate As TaskCompletionSource(Of Boolean)
        Public Property CallEntered As TaskCompletionSource(Of Boolean)

        Public Function ActiveEntryId() As String Implements IExchangeSessionBrokerBackend.ActiveEntryId
            Return EntryId
        End Function

        Public Function IsSessionReplaced(entryId As String) As Boolean Implements IExchangeSessionBrokerBackend.IsSessionReplaced
            Return Replaced
        End Function

        Public Function ListDevicesAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of BrokerCallResult(Of List(Of ExchangeDeviceRow))) Implements IExchangeSessionBrokerBackend.ListDevicesAsync
            Dim list As New List(Of ExchangeDeviceRow) From {
                New ExchangeDeviceRow With {.DeviceId = "d-self", .Name = "PC", .Product = "filedo-windows", .Presence = "online", .IsThisDevice = True},
                New ExchangeDeviceRow With {.DeviceId = "d-peer", .Name = "W25", .Product = "fms-windows", .Presence = "online", .CanReceiveFiles = True}
            }
            Return Task.FromResult(BrokerCallResult(Of List(Of ExchangeDeviceRow)).Succeeded(list))
        End Function

        Public Function ListMyDevicesAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of BrokerCallResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo))) Implements IExchangeSessionBrokerBackend.ListMyDevicesAsync
            Dim list As IReadOnlyList(Of ExchangeCircleDeviceInfo) = New List(Of ExchangeCircleDeviceInfo) From {
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-self", .Name = "PC", .Product = "filedo-windows", .Presence = "online", .IsThisDevice = True, .Status = ExchangeKitMyDeviceStatus.ThisDevice},
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-peer", .Name = "W25", .Product = "fms-windows", .Presence = "online", .Status = ExchangeKitMyDeviceStatus.LinkedMember, .IsLinked = True, .CanReceiveFiles = True, .CircleEpoch = 3UI}
            }
            Return Task.FromResult(BrokerCallResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)).Succeeded(list))
        End Function

        Public Function GetCircleHealthAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of BrokerCallResult(Of ExchangeCircleHealthInfo)) Implements IExchangeSessionBrokerBackend.GetCircleHealthAsync
            Return Task.FromResult(BrokerCallResult(Of ExchangeCircleHealthInfo).Succeeded(ExchangeCircleHealthInfo.Unknown(entryId)))
        End Function

        Public Async Function ListResourcesAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of BrokerCallResult(Of List(Of DeviceFolder))) Implements IExchangeSessionBrokerBackend.ListResourcesAsync
            If CallEntered IsNot Nothing Then CallEntered.TrySetResult(True)
            If MidReadGate IsNot Nothing Then
                Await MidReadGate.Task.WaitAsync(ct).ConfigureAwait(False)
            End If
            Dim drive As New ExchangeKitResourceDrive(
                "D",
                "Data",
                ExchangeKitResourceDrive.DriveTypeFixed,
                1024L,
                4096L)
            Dim list As New List(Of DeviceFolder) From {
                New DeviceFolder With {.ResourceId = "res-1", .DeviceId = "d-peer", .DeviceName = "W25", .Name = "D:", .IsOnline = True, .RequiresPin = True, .CanOpen = True, .RecycleBin = True, .Drive = drive}
            }
            Return BrokerCallResult(Of List(Of DeviceFolder)).Succeeded(list)
        End Function

        Public Function GetResourceAccessAsync(entryId As String, resourceId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of BrokerCallResult(Of DeviceFolderAccess)) Implements IExchangeSessionBrokerBackend.GetResourceAccessAsync
            Dim access As New DeviceFolderAccess With {
                .Hosts = {"127.0.0.1"},
                .Port = 2222,
                .Username = "u1",
                .Password = "p1",
                .Fingerprint = "SHA256:abc",
                .RootPath = "/share",
                .RequiresPin = True
            }
            Return Task.FromResult(BrokerCallResult(Of DeviceFolderAccess).Succeeded(access))
        End Function
    End Class

    Private NotInheritable Class FakeLinkedCirclePorts
        Implements IExchangeCirclePorts

        Public Property ReadStarted As TaskCompletionSource(Of Boolean)
        Public Property ReadGate As TaskCompletionSource(Of Boolean)
        Public Property ReadCount As Integer
        Public Property ReturnEmpty As Boolean

        Public Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.CircleStateChanged

        Public Function CurrentEntryId() As String Implements IExchangeCirclePorts.CurrentEntryId
            Return "entry-1"
        End Function

        Public Function IsConnectionOwner() As Boolean Implements IExchangeCirclePorts.IsConnectionOwner
            Return True
        End Function

        Public Function HeldEntryId() As String Implements IExchangeCirclePorts.HeldEntryId
            Return "entry-1"
        End Function

        Public Function GetCircleStatus(entryId As String) As ExchangeCircleStatusInfo Implements IExchangeCirclePorts.GetCircleStatus
            Return New ExchangeCircleStatusInfo With {.EntryId = "entry-1", .IsActive = True, .CircleId = "circle-1", .Epoch = 1UI}
        End Function

        Public Health As New ExchangeCircleHealthInfo()

        Public Function GetCircleHealthAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements IExchangeCirclePorts.GetCircleHealthAsync
            Return Task.FromResult(Health)
        End Function

        Public Function GetAccessMode(entryId As String) As ExchangeKitAccessMode Implements IExchangeCirclePorts.GetAccessMode
            Return ExchangeKitAccessMode.Personal
        End Function

        Public Function SetAccessMode(entryId As String, mode As ExchangeKitAccessMode) As Boolean Implements IExchangeCirclePorts.SetAccessMode
            Return True
        End Function

        Public Async Function ListMyDevicesAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)) Implements IExchangeCirclePorts.ListMyDevicesAsync
            Dim n = Threading.Interlocked.Increment(ReadCount)
            If n = 1 AndAlso ReadStarted IsNot Nothing Then ReadStarted.TrySetResult(True)
            If n = 1 AndAlso ReadGate IsNot Nothing Then Await ReadGate.Task.ConfigureAwait(False)
            If ReturnEmpty Then Return Array.Empty(Of ExchangeCircleDeviceInfo)()
            Return New List(Of ExchangeCircleDeviceInfo) From {
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-self", .Name = "PC", .Product = "filedo-windows", .Presence = "online", .IsThisDevice = True, .Status = ExchangeKitMyDeviceStatus.ThisDevice},
                New ExchangeCircleDeviceInfo With {.DeviceId = "d-peer", .Name = "W25", .Product = "fms-windows", .Presence = "online", .Status = ExchangeKitMyDeviceStatus.LinkedMember, .IsLinked = True}
            }
        End Function

        Public Function EnsureCircleAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.EnsureCircleAsync
            Return Task.FromResult(GetCircleStatus(entryId))
        End Function

        Public Function CreateCircleLinkAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of IExchangeCircleLinkInvite) Implements IExchangeCirclePorts.CreateCircleLinkAsync
            Return Task.FromResult(Of IExchangeCircleLinkInvite)(Nothing)
        End Function

        Public Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer, confirmTrust As Func(Of String, String, Boolean), ct As Threading.CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleByLinkAsync
            Return Task.FromResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused, "unused"))
        End Function

        Public Function StartCircleSasApproverAsync(entryId As String, onPrompt As Func(Of ExchangeCircleSasPromptInfo, Threading.CancellationToken, Task(Of Boolean)), timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of IExchangeCircleSasApprover) Implements IExchangeCirclePorts.StartCircleSasApproverAsync
            Return Task.FromResult(Of IExchangeCircleSasApprover)(Nothing)
        End Function

        Public Function StartCircleSasJoinAsync(entryId As String, approverDeviceId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of IExchangeCircleSasJoin) Implements IExchangeCirclePorts.StartCircleSasJoinAsync
            Return Task.FromResult(Of IExchangeCircleSasJoin)(Nothing)
        End Function

        Public Function RemoveCircleMemberAsync(entryId As String, targetDeviceId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.RemoveCircleMemberAsync
            Return Task.FromResult(ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused, "unused"))
        End Function

        Public Function UndoLocalCircleJoinAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.UndoLocalCircleJoinAsync
            Return Task.FromResult(ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused, "unused"))
        End Function

        Public Function JoinCircleLocalAsync(deviceName As String, existingEntryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleLocalAsync
            Return Task.FromResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused, "unused"))
        End Function

        Public Function StartLocalHandoverServerAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of IExchangeLocalHandoverServer) Implements IExchangeCirclePorts.StartLocalHandoverServerAsync
            Return Task.FromResult(Of IExchangeLocalHandoverServer)(Nothing)
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
        End Sub
    End Class

    Private Sub CheckSessionRecoveryAndBroker(root As String)
        Dim win1 As New Object()
        Dim win2 As New Object()

        ' 9. Explicit Retry on a session-replaced owner suspends lease holders, disposes hold, reacquires, and resumes.
        Dim secrets9 = Path.Combine(root, "exchange-rec-9")
        Directory.CreateDirectory(secrets9)
        Dim holds9 As New List(Of FakeHold)()
        Dim beforeCalls9 = 0
        Dim afterCalls9 = 0
        Dim isReplaced9 = True
        Dim owner9 As New ExchangeConnectionOwner(
            Function() secrets9,
            Function() "entry-1",
            Function(id, ct)
                Dim h As New FakeHold()
                SyncLock holds9
                    holds9.Add(h)
                End SyncLock
                Return Task.FromResult(Of IAsyncDisposable)(h)
            End Function,
            Sub(r)
            End Sub,
            25,
            isSessionReplacedProvider:=Function(id) isReplaced9,
            beforeRestartAsync:=Function(ct)
                                    Threading.Interlocked.Increment(beforeCalls9)
                                    isReplaced9 = False
                                    Return Task.CompletedTask
                                End Function,
            afterRestart:=Sub() Threading.Interlocked.Increment(afterCalls9))
        Try
            owner9.AttachWindowAsync(win1).GetAwaiter().GetResult()
            Dim genBefore = owner9.HoldGeneration
            Dim recovered9 = owner9.RecoverForRetryAsync().GetAwaiter().GetResult()
            Dim genAfter = owner9.HoldGeneration
            Check("exch:conn-session-replaced-retry-restarts",
                  recovered9 AndAlso owner9.IsOwner AndAlso holds9.Count = 2 AndAlso holds9(0).Disposed = 1 AndAlso
                  holds9(1).Disposed = 0 AndAlso beforeCalls9 = 1 AndAlso afterCalls9 = 1 AndAlso genAfter > genBefore,
                  $"recovered={recovered9} holds={holds9.Count} before={beforeCalls9} after={afterCalls9} gen={genBefore}->{genAfter}")
        Finally
            owner9.StopAsync(500).GetAwaiter().GetResult()
        End Try

        ' 10. Standby Retry waits without taking a duplicate hold while owner runs, then takes over immediately once released.
        Dim secrets10 = Path.Combine(root, "exchange-rec-10")
        Directory.CreateDirectory(secrets10)
        Dim acq10A = 0
        Dim acq10B = 0
        Dim owner10A As New ExchangeConnectionOwner(
            Function() secrets10, Function() "entry-1",
            Function(id, ct)
                Threading.Interlocked.Increment(acq10A)
                Return Task.FromResult(Of IAsyncDisposable)(New FakeHold())
            End Function,
            Sub(r)
            End Sub, 5000)
        Dim owner10B As New ExchangeConnectionOwner(
            Function() secrets10, Function() "entry-1",
            Function(id, ct)
                Threading.Interlocked.Increment(acq10B)
                Return Task.FromResult(Of IAsyncDisposable)(New FakeHold())
            End Function,
            Sub(r)
            End Sub, 5000)
        Try
            owner10A.AttachWindowAsync(win1).GetAwaiter().GetResult()
            owner10B.AttachWindowAsync(win2).GetAwaiter().GetResult()
            Dim standbyWhileOwned = owner10B.IsStandby AndAlso Not owner10B.IsOwner AndAlso acq10B = 0
            Dim retryWhileOwned = owner10B.RecoverForRetryAsync().GetAwaiter().GetResult()
            owner10A.DetachWindowAsync(win1).GetAwaiter().GetResult()
            Dim retryAfterClose = owner10B.RecoverForRetryAsync().GetAwaiter().GetResult()
            Check("exch:conn-standby-retry-takes-over",
                  standbyWhileOwned AndAlso Not retryWhileOwned AndAlso acq10B = 1 AndAlso
                  retryAfterClose AndAlso owner10B.IsOwner AndAlso Not owner10B.IsStandby,
                  $"standby={standbyWhileOwned} retryOwned={retryWhileOwned} retryAfter={retryAfterClose} acqB={acq10B}")
        Finally
            owner10A.StopAsync(500).GetAwaiter().GetResult()
            owner10B.StopAsync(500).GetAwaiter().GetResult()
        End Try

        ' 11. Same-user named-pipe broker serves concurrent standby browsing over one hold and preserves DTO fidelity.
        Dim secrets11 = Path.Combine(root, "exchange-rec-11")
        Directory.CreateDirectory(secrets11)
        Dim backend11 As New FakeBrokerBackend()
        Using server11 As New ExchangeSessionBrokerServer(secrets11, backend11)
            Dim tDevices = ExchangeSessionBrokerClient.ListDevicesAsync(secrets11, "entry-1", 3000)
            Dim tMy = ExchangeSessionBrokerClient.ListMyDevicesAsync(secrets11, "entry-1", 3000)
            Dim tRes = ExchangeSessionBrokerClient.ListResourcesAsync(secrets11, "entry-1", 3000)
            Dim tAcc = ExchangeSessionBrokerClient.GetResourceAccessAsync(secrets11, "entry-1", "res-1", 3000)
            Task.WaitAll(tDevices, tMy, tRes, tAcc)
            Dim devOk = tDevices.Result.Outcome = BrokerCallOutcome.Ok AndAlso tDevices.Result.Value.Count = 2
            Dim myOk = tMy.Result.Outcome = BrokerCallOutcome.Ok AndAlso tMy.Result.Value.Count = 2 AndAlso tMy.Result.Value(1).IsLinked AndAlso tMy.Result.Value(1).CircleEpoch = 3UI
            Dim resItem = If(tRes.Result.Value IsNot Nothing AndAlso tRes.Result.Value.Count = 1, tRes.Result.Value(0), Nothing)
            Dim resOk = tRes.Result.Outcome = BrokerCallOutcome.Ok AndAlso resItem IsNot Nothing AndAlso
                        resItem.RequiresPin AndAlso resItem.RecycleBin AndAlso resItem.Drive IsNot Nothing AndAlso
                        resItem.Drive.Letter = "D" AndAlso resItem.Drive.VolumeLabel = "Data" AndAlso
                        resItem.Drive.FreeBytes.HasValue AndAlso resItem.Drive.FreeBytes.Value = 1024L AndAlso
                        resItem.Drive.TotalBytes.HasValue AndAlso resItem.Drive.TotalBytes.Value = 4096L
            Dim accOk = tAcc.Result.Outcome = BrokerCallOutcome.Ok AndAlso tAcc.Result.Value IsNot Nothing AndAlso
                        tAcc.Result.Value.Port = 2222 AndAlso tAcc.Result.Value.Fingerprint = "SHA256:abc" AndAlso
                        tAcc.Result.Value.RootPath = "/share" AndAlso tAcc.Result.Value.RequiresPin
            backend11.Replaced = True
            Dim replacedResp = ExchangeSessionBrokerClient.ListResourcesAsync(secrets11, "entry-1", 3000).GetAwaiter().GetResult()
            Dim mismatchResp = ExchangeSessionBrokerClient.ListResourcesAsync(secrets11, "other-entry", 3000).GetAwaiter().GetResult()
            Check("exch:conn-standby-broker-concurrent",
                  devOk AndAlso myOk AndAlso resOk AndAlso accOk AndAlso
                  replacedResp.Outcome = BrokerCallOutcome.SessionReplaced AndAlso
                  mismatchResp.Outcome = BrokerCallOutcome.EntryMismatch,
                  $"dev={devOk} my={myOk} res={resOk} acc={accOk} repl={replacedResp.Outcome} mis={mismatchResp.Outcome}")
        End Using

        ' 12. Owner closing broker mid-read gives OwnerUnavailable and standby takes over via TryTakeOverAfterBrokerDropAsync.
        Dim secrets12 = Path.Combine(root, "exchange-rec-12")
        Directory.CreateDirectory(secrets12)
        Dim backend12 As New FakeBrokerBackend() With {
            .CallEntered = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously),
            .MidReadGate = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
        }
        Dim acq12B = 0
        Dim owner12A As New ExchangeConnectionOwner(
            Function() secrets12, Function() "entry-1",
            Function(id, ct) Task.FromResult(Of IAsyncDisposable)(New FakeHold()),
            Sub(r)
            End Sub, 5000,
            brokerFactory:=Function(dir) New ExchangeSessionBrokerServer(dir, backend12))
        Dim owner12B As New ExchangeConnectionOwner(
            Function() secrets12, Function() "entry-1",
            Function(id, ct)
                Threading.Interlocked.Increment(acq12B)
                Return Task.FromResult(Of IAsyncDisposable)(New FakeHold())
            End Function,
            Sub(r)
            End Sub, 5000)
        Try
            owner12A.AttachWindowAsync(win1).GetAwaiter().GetResult()
            owner12B.AttachWindowAsync(win2).GetAwaiter().GetResult()
            Dim inflight = ExchangeSessionBrokerClient.ListResourcesAsync(secrets12, "entry-1", 5000)
            Dim entered = backend12.CallEntered.Task.Wait(1500)
            owner12A.DetachWindowAsync(win1).GetAwaiter().GetResult()
            Dim brokerRes12 = inflight.GetAwaiter().GetResult()
            Dim tookOver = owner12B.TryTakeOverAfterBrokerDropAsync().GetAwaiter().GetResult()
            Check("exch:conn-owner-close-mid-read-handoff",
                  entered AndAlso brokerRes12.Outcome = BrokerCallOutcome.OwnerUnavailable AndAlso tookOver AndAlso owner12B.IsOwner AndAlso acq12B = 1,
                  $"entered={entered} outcome={brokerRes12.Outcome} tookOver={tookOver} acqB={acq12B}")
        Finally
            backend12.MidReadGate.TrySetResult(True)
            owner12A.StopAsync(500).GetAwaiter().GetResult()
            owner12B.StopAsync(500).GetAwaiter().GetResult()
        End Try

        ' 13. SessionReplaced failure wording is verbatim across all five languages without PeerDetail; NotConnected stays network wording.
        Dim sr As New DeviceFailure(DeviceFailureKind.SessionReplaced) With {.Device = "W25", .PeerDetail = "detail-must-not-appear"}
        Dim badLangs = SharedPrefs.Languages.Where(
            Function(lang)
                Dim expected = ExchangeTexts.T("exch.session.replaced", lang)
                Return Not String.Equals(sr.Words(lang), expected, StringComparison.Ordinal) OrElse
                       sr.Words(lang).Contains("detail-must-not-appear", StringComparison.Ordinal)
            End Function).ToList()
        Dim nc As New DeviceFailure(DeviceFailureKind.NotConnected)
        Check("exch:conn-session-replaced-failure-words",
              badLangs.Count = 0 AndAlso sr.IsSessionFatal AndAlso Not sr.IsRetryable AndAlso Not sr.IsTransport AndAlso
              Not String.Equals(nc.Words("en"), sr.Words("en"), StringComparison.Ordinal) AndAlso
              nc.Words("en").ToLowerInvariant().Contains("network"),
              $"badLangs={String.Join(",", badLangs)} fatal={sr.IsSessionFatal} retryable={sr.IsRetryable}")

        ' 14. Sign-out cancels recovery, clears IsStandby, stops broker, and clears IsSessionReplacedFor.
        Dim secrets14 = Path.Combine(root, "exchange-rec-14")
        Directory.CreateDirectory(secrets14)
        Dim entry14 = "entry-1"
        Dim acq14B = 0
        Dim brokerDisposed14 = 0
        Dim owner14A As New ExchangeConnectionOwner(
            Function() secrets14, Function() "entry-1",
            Function(id, ct) Task.FromResult(Of IAsyncDisposable)(New FakeHold()),
            Sub(r)
            End Sub, 5000,
            brokerFactory:=Function(dir)
                               Dim srv As New ExchangeSessionBrokerServer(dir, New FakeBrokerBackend())
                               Return New DisposableAction(Sub()
                                                               Threading.Interlocked.Increment(brokerDisposed14)
                                                               srv.Dispose()
                                                           End Sub)
                           End Function)
        Dim owner14B As New ExchangeConnectionOwner(
            Function() secrets14, Function() entry14,
            Function(id, ct)
                Threading.Interlocked.Increment(acq14B)
                Return Task.FromResult(Of IAsyncDisposable)(New FakeHold())
            End Function,
            Sub(r)
            End Sub, 25)
        Try
            owner14A.AttachWindowAsync(win1).GetAwaiter().GetResult()
            owner14B.AttachWindowAsync(win2).GetAwaiter().GetResult()
            Dim wasStandby = owner14B.IsStandby
            entry14 = ""
            Dim recAfterSignOut = owner14B.RecoverForRetryAsync().GetAwaiter().GetResult()
            owner14A.DetachWindowAsync(win1).GetAwaiter().GetResult()
            Check("exch:conn-sign-out-cancels-recovery",
                  wasStandby AndAlso Not recAfterSignOut AndAlso Not owner14B.IsStandby AndAlso Not owner14B.IsOwner AndAlso
                  acq14B = 0 AndAlso brokerDisposed14 = 1 AndAlso Not CommanderExchange.IsSessionReplacedFor("entry-1"),
                  $"wasStandby={wasStandby} rec={recAfterSignOut} isStandby={owner14B.IsStandby} acqB={acq14B} disposed={brokerDisposed14}")
        Finally
            owner14A.StopAsync(500).GetAwaiter().GetResult()
            owner14B.StopAsync(500).GetAwaiter().GetResult()
        End Try

        ' 15. LinkedDevices.RefreshSoon(True) queues a follow-up read during in-flight read and keeps buttons on empty snapshot.
        Dim fakePorts As New FakeLinkedCirclePorts() With {
            .ReadStarted = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously),
            .ReadGate = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
        }
        DeviceSessions.EntryIdForTest = "entry-1"
        LinkedDevices.ResetForTest()
        ExchangeCircle.UsePortsForTest(fakePorts)
        Try
            LinkedDevices.Take("entry-1", {New ExchangeCircleDeviceInfo With {.DeviceId = "d-keep", .Name = "KEEP", .Product = "fms-windows", .Presence = "online", .IsLinked = True}}, {"d-keep"})
            LinkedDevices.RefreshSoon(True)
            Dim started15 = fakePorts.ReadStarted.Task.Wait(1500)
            LinkedDevices.RefreshSoon(True)
            fakePorts.ReturnEmpty = True
            fakePorts.ReadGate.TrySetResult(True)
            Dim sw15 = Stopwatch.StartNew()
            While Threading.Volatile.Read(fakePorts.ReadCount) < 2 AndAlso sw15.ElapsedMilliseconds < 2000
                Threading.Thread.Sleep(15)
            End While
            Threading.Thread.Sleep(40)
            Dim kept = LinkedDevices.Current().Any(Function(d) d.DeviceId = "d-keep")
            Check("exch:linked-refresh-pending-and-empty-guard",
                  started15 AndAlso fakePorts.ReadCount >= 2 AndAlso kept,
                  $"started={started15} reads={fakePorts.ReadCount} kept={kept}")
        Finally
            fakePorts.ReadGate.TrySetResult(True)
            ExchangeCircle.ResetForTest()
            LinkedDevices.ResetForTest()
            DeviceSessions.EntryIdForTest = Nothing
        End Try

        ' 16. PanelView.Retry invokes BeforeDeviceRetryAsync on device paths and skips it on local paths.
        Dim prevHook = PanelView.BeforeDeviceRetryAsync
        Dim retryCalls As New List(Of String)()
        Dim retryOffUi = True
        Dim uiThreadId = Threading.Thread.CurrentThread.ManagedThreadId
        PanelView.BeforeDeviceRetryAsync = Function(p As String, ct As Threading.CancellationToken) As Task
                                               SyncLock retryCalls
                                                   retryCalls.Add(p)
                                               End SyncLock
                                               If Threading.Thread.CurrentThread.ManagedThreadId = uiThreadId Then retryOffUi = False
                                               Return Task.CompletedTask
                                           End Function
        Try
            Dim view As New PanelView(Function(r) System.Windows.Media.Brushes.Transparent, "en") With {
                .ReadFunc = Function(p As String, ct As Threading.CancellationToken) New FolderReader.Result(p, New List(Of PanelItem)(), 0, TimeSpan.Zero)
            }
            Dim devPath = DevicePlace.PathOf("res-retry")
            Dim done1 = PumpTask(view.ShowFolder(devPath, isRetry:=True), 5000)
            Dim done2 = PumpTask(view.ShowFolder(root, isRetry:=True), 5000)
            Dim deviceCalled = done1 AndAlso done2 AndAlso retryCalls.Count = 1 AndAlso String.Equals(retryCalls(0), devPath, StringComparison.Ordinal)
            Check("exch:panel-retry-runs-device-recovery",
                  deviceCalled AndAlso retryOffUi,
                  $"done={done1}/{done2} calls={String.Join(",", retryCalls)} offUi={retryOffUi}")
        Finally
            PanelView.BeforeDeviceRetryAsync = prevHook
        End Try
    End Sub

    Private Function PumpTask(task As Task, timeoutMs As Integer) As Boolean
        Dim sw = Stopwatch.StartNew()
        While Not task.IsCompleted AndAlso sw.ElapsedMilliseconds < timeoutMs
            Dim frame As New Threading.DispatcherFrame()
            Threading.Dispatcher.CurrentDispatcher.BeginInvoke(Threading.DispatcherPriority.Background, Sub() frame.Continue = False)
            Threading.Dispatcher.PushFrame(frame)
            If Not task.IsCompleted Then Threading.Thread.Sleep(10)
        End While
        Return task.IsCompleted
    End Function

    Private NotInheritable Class DisposableAction
        Implements IDisposable
        Private _action As Action
        Public Sub New(action As Action)
            _action = action
        End Sub
        Public Sub Dispose() Implements IDisposable.Dispose
            Dim a = Threading.Interlocked.Exchange(_action, Nothing)
            a?.Invoke()
        End Sub
    End Class

    Private Function Row(name As String, presence As String, isThis As Boolean) As ExchangeDeviceRow
        Return New ExchangeDeviceRow With {.DeviceId = name.ToLowerInvariant(), .Name = name, .Presence = presence, .IsThisDevice = isThis}
    End Function

    ' ---- against the local test server -------------------------------------------------------------

    ' ---- sending (FILEDO-0453) --------------------------------------------------------------------

    Private Sub CheckSend(root As String)
        Dim takes = Function(name As String, here As Boolean, can As Boolean) New ExchangeDeviceRow With {
            .DeviceId = name, .Name = name, .Presence = "online", .IsThisDevice = here, .CanReceiveFiles = can}
        Dim targets = String.Join(",", ExchangeSend.Targets({takes("Here", True, True), takes("Deaf", False, False),
                                                             takes("Phone", False, True)}).Select(Function(r) r.Name))
        Check("exch:send-targets", targets = "Phone", targets)

        Dim taken As New HashSet(Of String)({"Photos.zip"}, StringComparer.OrdinalIgnoreCase)
        Dim first = ExchangeSend.ZipName("C:\x\photos", taken)
        Dim second = ExchangeSend.ZipName("D:\y\photos\", taken)
        Check("exch:send-zip-names", first = "photos (2).zip" AndAlso second = "photos (3).zip", first & ", " & second)

        Dim folder = Path.Combine(root, "exchange-send")
        Directory.CreateDirectory(folder)
        Dim three As New List(Of String)()
        For Each pair In {Tuple.Create("one.txt", 1), Tuple.Create("two.bin", 2000), Tuple.Create("empty.dat", 0)}
            Dim file_ = Path.Combine(folder, pair.Item1)
            File.WriteAllBytes(file_, New Byte(pair.Item2 - 1) {})
            three.Add(file_)
        Next
        Dim handed As New List(Of String)()
        Dim zipEntries = 0
        ExchangeSend.DeliverForTest =
            Function(deviceId, files, token)
                For Each f In files
                    handed.Add(Path.GetFileName(f) & ":" & New FileInfo(f).Length.ToString())
                    If f.EndsWith(".zip", StringComparison.OrdinalIgnoreCase) Then
                        Using zip = IO.Compression.ZipFile.OpenRead(f)
                            zipEntries += zip.Entries.Where(Function(e) e.Name <> "").Count()
                        End Using
                    End If
                Next
                Return Task.FromResult(ExchangeKitSendOutcome.Stored)
            End Function
        Try
            Dim phone = takes("Phone", False, True)
            Dim cli = Places.FindCli()
            Dim sent = Wait(Function() ExchangeSend.SendAsync(phone, three, cli, "en"))
            Check("exch:send-three-files", sent.Sent AndAlso String.Join(",", handed) = "one.txt:1,two.bin:2000,empty.dat:0" AndAlso
                  sent.Text = ExchangeSend.OutcomeText(ExchangeKitSendOutcome.Stored, 3, "Phone", "en"), String.Join(",", handed))

            Dim album = Path.Combine(folder, "album")
            Directory.CreateDirectory(Path.Combine(album, "sub"))
            File.WriteAllText(Path.Combine(album, "a.txt"), "a")
            File.WriteAllText(Path.Combine(album, "sub", "b.txt"), "b")
            handed.Clear()
            Dim packed = Wait(Function() ExchangeSend.SendAsync(phone, {album}, cli, "en"))
            Check("exch:send-folder-one-zip", cli IsNot Nothing AndAlso packed.Sent AndAlso handed.Count = 1 AndAlso
                  handed(0).StartsWith("album.zip:", StringComparison.Ordinal) AndAlso zipEntries = 2,
                  packed.Text & " " & String.Join(",", handed) & " entries=" & zipEntries)

            handed.Clear()
            Dim gone = Wait(Function() ExchangeSend.SendAsync(phone, {three(0), Path.Combine(folder, "no-such")}, cli, "en"))
            Check("exch:send-gone-sends-nothing", Not gone.Sent AndAlso handed.Count = 0 AndAlso gone.Text.Contains("no-such"), gone.Text)
        Finally
            ExchangeSend.DeliverForTest = Nothing
        End Try

        Dim unworded As New List(Of String)()
        For Each outcome As ExchangeKitSendOutcome In [Enum].GetValues(GetType(ExchangeKitSendOutcome))
            For Each lang In SharedPrefs.Languages
                Dim text = ExchangeSend.OutcomeText(outcome, 3, "Phone", lang)
                If String.IsNullOrWhiteSpace(text) OrElse text.Contains("exch.") Then unworded.Add(lang & ":" & outcome.ToString())
            Next
        Next
        Check("exch:send-outcome-words", unworded.Count = 0, String.Join(",", unworded))
        Dim good = String.Join(",", [Enum].GetValues(GetType(ExchangeKitSendOutcome)).Cast(Of ExchangeKitSendOutcome)().
                               Where(AddressOf ExchangeSend.IsSent).Select(Function(o) o.ToString()).OrderBy(Function(s) s, StringComparer.Ordinal))
        Check("exch:send-only-stored-or-delivered", good = "Delivered,Stored", good)

        Dim action = ActionRegistry.Create().Find("devices.send")
        Check("exch:send-command", action IsNot Nothing AndAlso Not action.IsHeld AndAlso action.Target = ActionTarget.Items)
        ' FILEDO-1434
        Dim publish = ActionRegistry.Create().Find("devices.publishFolder")
        Check("exch:publish-command", publish IsNot Nothing AndAlso Not publish.IsHeld AndAlso publish.Target = ActionTarget.Panel)

        Dim item = New PanelItem("one.txt", 1, DateTime.UtcNow, False)
        Dim plain = CommanderWindow.SendRefusal(ActionContext.ForSelection(folder, {item}, item))
        Dim none = CommanderWindow.SendRefusal(ActionContext.ForSelection(folder, Array.Empty(Of PanelItem)(), Nothing))
        Dim onPhone = CommanderWindow.SendRefusal(ActionContext.ForSelection(AddonPlace.PathOf("phone", "DCIM"), {item}, item))
        Check("exch:send-refusals", plain = "" AndAlso none = "exch.send.nothing" AndAlso onPhone = "exch.send.copyFirst",
              plain & "|" & none & "|" & onPhone)
    End Sub

    ' ---- receiving (FILEDO-0453) ------------------------------------------------------------------

    Private Sub CheckReceiveWords(root As String)
        Dim report As New ExchangeReceiveReport()
        For Each name In {"a.jpg", "b.jpg", "c.jpg", "d.jpg", "e.jpg"}
            report.Paths.Add(Path.Combine(root, name))
        Next
        report.Senders.Add("Phone")
        Dim nameless As New ExchangeReceiveReport()
        nameless.Paths.Add(Path.Combine(root, "a.jpg"))
        nameless.Senders.Add("")
        Dim bad As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            Dim many = ExchangeReceive.NoteText(report, lang)
            Dim one = ExchangeReceive.NoteText(nameless, lang)
            If Not many.Contains("Phone") OrElse Not many.Contains("a.jpg, b.jpg, c.jpg (+2)") OrElse many.Contains("d.jpg") OrElse
               Not many.Contains(CommanderText.T("received.place", lang)) OrElse many.Contains("exch.") OrElse
               Not one.Contains(ExchangeTexts.T("exch.recv.unknown", lang)) OrElse one.Contains("exch.") OrElse one.Contains("(+") Then bad.Add(lang)
        Next
        Check("exch:receive-note-words", bad.Count = 0, String.Join(",", bad) & " " & ExchangeReceive.NoteText(report, "en"))

        CommanderExchange.ResetForTest()
        Check("exch:receive-signed-out-does-nothing", Wait(Function() ExchangeReceive.RunOnceAsync()) Is Nothing)
    End Sub

    ' What the test server's peer device has taken, as "name:size".
    Private Function PeerFiles(http As Net.Http.HttpClient, control As String) As List(Of String)
        Dim answer = JsonNode.Parse(http.GetStringAsync("http://" & control & "/files").GetAwaiter().GetResult())
        Dim list = TryCast(answer("files"), JsonArray)
        If list Is Nothing Then Return New List(Of String)()
        Return list.Select(Function(f) CStr(f("name")) & ":" & f("size").GetValue(Of Long)().ToString()).ToList()
    End Function

    ' The peer takes a delivery on its own task: wait for the count, for a few seconds at most.
    Private Function PeerFilesAtLeast(http As Net.Http.HttpClient, control As String, count As Integer) As List(Of String)
        Dim watch = Stopwatch.StartNew()
        Dim files = PeerFiles(http, control)
        While files.Count < count AndAlso watch.ElapsedMilliseconds < 5000
            Threading.Thread.Sleep(50)
            files = PeerFiles(http, control)
        End While
        Return files
    End Function

    Private Sub CheckFilesWithServer(folder As String, control As String, rows As List(Of ExchangeDeviceRow))
        Dim peer = ExchangeSend.Targets(rows).FirstOrDefault()
        Check("exch:server-peer-takes-files", peer IsNot Nothing, String.Join(",", rows.Select(Function(r) r.Name)))
        If peer Is Nothing Then Return
        Dim source = Path.Combine(folder, "outgoing")
        Dim album = Path.Combine(source, "album")
        Directory.CreateDirectory(album)
        File.WriteAllText(Path.Combine(album, "inside.txt"), "inside")
        Dim three As New List(Of String)()
        For Each pair In {Tuple.Create("one.txt", 1), Tuple.Create("two.bin", 2000), Tuple.Create("three.dat", 70000)}
            Dim file_ = Path.Combine(source, pair.Item1)
            File.WriteAllBytes(file_, New Byte(pair.Item2 - 1) {})
            three.Add(file_)
        Next
        Dim cli = Places.FindCli()
        Using http As New Net.Http.HttpClient()
            Dim sent = Wait(Function() ExchangeSend.SendAsync(peer, three, cli, "en"))
            Dim arrived = PeerFilesAtLeast(http, control, 3)
            Check("exch:server-send-three-files", sent.Sent AndAlso
                  String.Join(",", arrived.OrderBy(Function(s) s, StringComparer.Ordinal)) = "one.txt:1,three.dat:70000,two.bin:2000",
                  sent.Text & " | " & String.Join(",", arrived))
            Dim packed = Wait(Function() ExchangeSend.SendAsync(peer, {album}, cli, "en"))
            Dim after = PeerFilesAtLeast(http, control, 4)
            Check("exch:server-send-folder-one-zip", cli IsNot Nothing AndAlso packed.Sent AndAlso after.Count = 4 AndAlso
                  after.Any(Function(f) f.StartsWith("album.zip:", StringComparison.Ordinal)), packed.Text & " | " & String.Join(",", after))

            Dim savedOwn = ReceivedPlace.OwnFolderOverride
            Try
                Dim own = Path.Combine(folder, "received-own")
                ReceivedPlace.OwnFolderOverride = own
                Dim before = DateTime.UtcNow.AddSeconds(-1)
                Dim payload = "{""toDeviceId"":""" & CommanderExchange.Entry().DeviceId & """,""name"":""from-peer.txt"",""text"":""hello""}"
                Using body As New Net.Http.StringContent(payload, Text.Encoding.UTF8, "application/json")
                    http.PostAsync("http://" & control & "/files/send", body).GetAwaiter().GetResult().EnsureSuccessStatusCode()
                End Using
                Dim report = Wait(Function() ExchangeReceive.RunOnceAsync())
                Dim landed = Path.Combine(own, "from-peer.txt")
                Check("exch:server-receive-lands-in-own-folder", report IsNot Nothing AndAlso report.Paths.SequenceEqual({landed}) AndAlso
                      File.Exists(landed) AndAlso File.ReadAllText(landed) = "hello" AndAlso report.Senders.SequenceEqual({peer.Name}),
                      If(report Is Nothing, "no pass", String.Join(",", report.Paths) & " from " & String.Join(",", report.Senders)))
                Check("exch:server-receive-raises-counter", ReceivedPlace.CountSince(own, before) = 1, ReceivedPlace.CountSince(own, before).ToString())
                Dim again = Wait(Function() ExchangeReceive.RunOnceAsync())
                Check("exch:server-receive-taken-once", again IsNot Nothing AndAlso again.Paths.Count = 0 AndAlso
                      Directory.GetFiles(own).Length = 1)
            Finally
                ReceivedPlace.OwnFolderOverride = savedOwn
            End Try
        End Using
    End Sub

    Private Function Wait(Of T)(work As Func(Of Task(Of T))) As T
        Return Task.Run(work).GetAwaiter().GetResult()
    End Function

    Private Function StartFixture(exe As String, root As String, name As String, port As Integer, ByRef proc As Process) As JsonObject
        Dim ready = Path.Combine(root, name & "-ready.json")
        Dim info As New ProcessStartInfo(exe) With {.UseShellExecute = False, .CreateNoWindow = True}
        For Each a In {"--listen", "127.0.0.1:" & port, "--public-endpoint", "127.0.0.1:" & port, "--emulator-host", "127.0.0.1",
                       "--control", "127.0.0.1:0", "--data-dir", Path.Combine(root, name), "--ready-file", ready}
            info.ArgumentList.Add(a)
        Next
        proc = Process.Start(info)
        Dim watch = Stopwatch.StartNew()
        While Not File.Exists(ready) AndAlso watch.ElapsedMilliseconds < 10000 AndAlso Not proc.HasExited
            Threading.Thread.Sleep(100)
        End While
        If Not File.Exists(ready) Then Return Nothing
        Threading.Thread.Sleep(100)
        Return TryCast(JsonNode.Parse(File.ReadAllText(ready)), JsonObject)
    End Function

    Private Sub StopFixture(proc As Process)
        Try
            If proc IsNot Nothing AndAlso Not proc.HasExited Then
                proc.Kill()
                proc.WaitForExit(5000)
            End If
        Catch
        End Try
    End Sub

    Private Function QrPicture(text As String) As Byte()
        ' ZXing draws the pixels; WPF writes the PNG (no System.Drawing in Commander)
        Dim writer As New ZXing.BarcodeWriterPixelData With {
            .Format = ZXing.BarcodeFormat.QR_CODE, .Options = New ZXing.Common.EncodingOptions With {.Width = 600, .Height = 600}}
        Dim pixels = writer.Write(text)
        Dim picture = BitmapSource.Create(pixels.Width, pixels.Height, 96, 96, PixelFormats.Bgra32, Nothing, pixels.Pixels, pixels.Width * 4)
        Dim encoder As New PngBitmapEncoder()
        encoder.Frames.Add(BitmapFrame.Create(picture))
        Using stream As New MemoryStream()
            encoder.Save(stream)
            Return stream.ToArray()
        End Using
    End Function

    ' True when any file under the folder (the secret store left out) holds one of the needles as text.
    Friend Function FolderHolds(folder As String, skip As String(), needles As IEnumerable(Of String)) As String
        If Not Directory.Exists(folder) Then Return Nothing
        For Each f In Directory.EnumerateFiles(folder, "*", SearchOption.AllDirectories)
            If skip.Any(Function(k) Not CommanderExchange.IsApartFrom(k, f)) Then Continue For
            Dim info As New FileInfo(f)
            If info.Length > 8 * 1024 * 1024 Then Continue For
            Dim text As String
            Try
                text = File.ReadAllText(f)
            Catch
                Continue For
            End Try
            For Each n In needles
                If n <> "" AndAlso text.Contains(n, StringComparison.Ordinal) Then Return f
            Next
        Next
        Return Nothing
    End Function

    Private Sub CheckWithServer(root As String, exe As String)
        Dim folder = Path.Combine(root, "exchange-server")
        Directory.CreateDirectory(folder)
        Dim probe As New Net.Sockets.TcpListener(Net.IPAddress.Loopback, 0)
        probe.Start()
        Dim port = CType(probe.LocalEndpoint, Net.IPEndPoint).Port
        probe.Stop()
        Dim fixture As Process = Nothing
        Try
            Dim ready = StartFixture(exe, folder, "server", port, fixture)
            Check("exch:fixture-started", ready IsNot Nothing)
            If ready Is Nothing Then Return
            Dim connection = CStr(ready("connectionString"))
            Dim login = CStr(ready("login"))
            Dim password = CStr(ready("password"))
            Dim control = CStr(ready("controlAddr"))
            CommanderExchange.ResetForTest()
            Dim secrets = CommanderExchange.SecretsDirectory()

            Dim invitation = Path.Combine(folder, "server.fmsexch")
            File.WriteAllText(invitation, connection)
            Dim fromFile = ExchangeKitSignInInput.FromFile(invitation)
            Dim fromPicture = ExchangeKitSignInInput.FromPicture(QrPicture(connection))
            Check("exch:server-inputs-read", fromFile.IsUsable AndAlso fromPicture.IsUsable AndAlso fromFile.Server = fromPicture.Server AndAlso
                  ExchangeKitSignInInput.FromText(connection).IsUsable)

            Dim wrong = Wait(Function() CommanderExchange.SignInAsync(fromFile, login, password & "x", Nothing))
            Check("exch:server-wrong-password", wrong.Outcome = ExchangeKitSignInOutcome.JoinFailed AndAlso
                  CommanderExchange.OutcomeText(wrong, "en") = ExchangeTexts.T("exch.out.badLogin", "en"), wrong.Outcome.ToString() & " " & wrong.RefusalReason)
            Dim added = Wait(Function() CommanderExchange.SignInAsync(fromFile, login, password, Nothing))
            Check("exch:server-sign-in-invitation", added.Outcome = ExchangeKitSignInOutcome.Added, added.Outcome.ToString())
            Dim again = Wait(Function() CommanderExchange.SignInAsync(fromPicture, login, password, Nothing))
            Check("exch:server-sign-in-picture", again.Outcome = ExchangeKitSignInOutcome.Added AndAlso again.EntryId = added.EntryId)
            Check("exch:server-signed-in", CommanderExchange.State() = ExchangeState.SignedIn)

            Dim list = Wait(Function() CommanderExchange.ReadDevicesAsync())
            Dim mine = list.Rows.FirstOrDefault(Function(r) r.IsThisDevice)
            Check("exch:server-device-list", Not list.Unreachable AndAlso mine IsNot Nothing AndAlso mine.Name = ExchangeDeviceName.DefaultName() AndAlso
                  list.Rows.SequenceEqual(CommanderExchange.Ordered(list.Rows)), String.Join(",", list.Rows.Select(Function(r) r.Name & ":" & r.Presence)))

            CheckFilesWithServer(folder, control, list.Rows)
            Dim peer = list.Rows.FirstOrDefault(Function(r) Not r.IsThisDevice)
            Check("exch:server-folder-peer", peer IsNot Nothing)
            If peer IsNot Nothing Then SelfTestDeviceServer.Run(root, folder, control, peer.DeviceId)
            SelfTestExchangeShare.CheckWithServer(folder)
            SelfTestExchangePublish.CheckWithServer(root, folder, connection, login, password)

            Dim entry = CommanderExchange.Entry()
            Dim needles = {entry.DeviceId, password, login}
            Dim settingsFolder = SettingsStore.ResolveFolder(AppContext.BaseDirectory)
            ' the scratch root holds the self-test's settings; the test server's own data folder is left out
            Dim found = If(FolderHolds(root, {secrets, folder}, needles), FolderHolds(settingsFolder, {secrets}, needles))
            Check("exch:server-secret-not-in-settings", found Is Nothing AndAlso Directory.Exists(secrets) AndAlso
                  CommanderExchange.IsApartFrom(settingsFolder, secrets), If(found, ""))
            Check("exch:server-password-not-stored", FolderHolds(secrets, {Path.Combine(root, "none")}, {password}) Is Nothing)

            Using http As New Net.Http.HttpClient()
                Using body As New Net.Http.StringContent("{""revokeDevices"":true}", Text.Encoding.UTF8, "application/json")
                    http.PostAsync("http://" & control & "/reset", body).GetAwaiter().GetResult().EnsureSuccessStatusCode()
                End Using
            End Using
            Dim revoked = Wait(Function() CommanderExchange.ReadDevicesAsync())
            Check("exch:server-revoked-asks-again", revoked.AsksAgain.HasValue AndAlso revoked.AsksAgain.Value = ExchangeKitSignInRequiredReason.DeviceRevoked AndAlso
                  CommanderExchange.State() = ExchangeState.AsksAgain, If(revoked.AsksAgain?.ToString(), "none"))
            Dim back = Wait(Function() CommanderExchange.SignInAsync(fromFile, login, password, Nothing))
            Check("exch:server-signed-in-again", back.Outcome = ExchangeKitSignInOutcome.Added AndAlso CommanderExchange.State() = ExchangeState.SignedIn)

            Dim left = Wait(Function() CommanderExchange.SignOutAsync())
            Check("exch:server-sign-out", left IsNot Nothing AndAlso left.ServerTold AndAlso CommanderExchange.State() = ExchangeState.SignedOut AndAlso
                  Not Directory.Exists(Path.Combine(secrets, "entries", entry.EntryId)))

            ' the same address with a new key: the stored sign-in asks again and the old text is refused
            Dim kept = Wait(Function() CommanderExchange.SignInAsync(ExchangeKitSignInInput.FromText(connection), login, password, Nothing))
            Check("exch:server-sign-in-text", kept.Outcome = ExchangeKitSignInOutcome.Added)
            StopFixture(fixture)
            Dim second = StartFixture(exe, folder, "server-new-key", port, fixture)
            Check("exch:fixture-new-key-started", second IsNot Nothing)
            If second Is Nothing Then Return
            Dim changed = Wait(Function() CommanderExchange.ReadDevicesAsync())
            Check("exch:server-new-key-asks-again", changed.AsksAgain.HasValue AndAlso changed.AsksAgain.Value = ExchangeKitSignInRequiredReason.ServerKeyChanged,
                  If(changed.AsksAgain?.ToString(), "none"))
            Dim mismatch = Wait(Function() CommanderExchange.SignInAsync(ExchangeKitSignInInput.FromText(connection), login, password, Nothing))
            Check("exch:server-new-key-refused", mismatch.Outcome = ExchangeKitSignInOutcome.PinMismatch AndAlso
                  CommanderExchange.OutcomeText(mismatch, "en") = ExchangeTexts.T("exch.out.keyMismatch", "en"), mismatch.Outcome.ToString())
            Dim gone = Wait(Function() CommanderExchange.SignOutAsync())
            Check("exch:server-new-key-sign-out", gone IsNot Nothing AndAlso Not gone.ServerTold AndAlso CommanderExchange.State() = ExchangeState.SignedOut)
        Catch ex As Exception
            Check("exch:server-no-exception", False, ex.GetType().Name & ": " & ex.Message)
        Finally
            StopFixture(fixture)
        End Try
    End Sub

End Module
