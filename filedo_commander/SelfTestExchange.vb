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
              ExchangeDeviceName.HostPart("Desk (old)") = "Desk (old)")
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
    End Sub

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
