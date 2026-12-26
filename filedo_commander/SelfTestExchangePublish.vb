Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports Microsoft.Win32

' Folder publishing in filedo_commander.exe --selftest (FILEDO-1435, FILEDO-0454). Static rows verify the
' default-off switch, resource-producer role gating, non-local/virtual path refusals, Store-build guard,
' root-name/pipe helpers, and 5-language strings. When FILEDO_EXCHANGE_FIXTURE names the exchange lab's
' test server, the server rows run against it with the packaged fms-share-worker.exe and a second real
' ExchangeKitClient on the same account: publishing starts the worker, the test client lists the folder,
' stopping one removes it, stopping all removes all, a PIN-protected folder refuses missing/wrong PINs and
' allows the right PIN, turning publishing off stops serving cleanly, and the PIN never reaches disk.
' Everything lives in scratch folders and scratch HKCU keys cleaned up on exit.
Friend Module SelfTestExchangePublish

    Private Const TestPin As String = "482913"

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private Function Wait(Of T)(work As Func(Of Task(Of T))) As T
        Return Task.Run(work).GetAwaiter().GetResult()
    End Function

    Private Sub WaitTask(work As Func(Of Task))
        Task.Run(work).GetAwaiter().GetResult()
    End Sub

    Private Function ShareWorker() As ExchangeKitShareWorker
        Dim secrets = CommanderExchange.SecretsDirectory()
        Return New ExchangeKitShareWorker(New ExchangeKitShareWorkerOptions With {
            .WorkerPath = ExchangeKitShareWorker.PackagedWorkerPath(AppContext.BaseDirectory),
            .DataDir = Path.Combine(secrets, ExchangePublish.WorkerFolderName),
            .PipeName = ExchangePublish.PipeName(secrets)})
    End Function

    Friend Sub CheckStatic(root As String)
        Dim savedPlaces = CommanderExchange.PlacesForTest
        Dim savedOverride = PackagingInfo.OverrideForTest
        Dim savedWorker = ExchangePublish.WorkerPathForTest
        Dim scratchFolder = Path.Combine(root, "publish-static-folder")
        Directory.CreateDirectory(scratchFolder)
        Try
            CommanderExchange.PlacesForTest = SelfTestExchange.ScratchPlaces(root)
            CommanderExchange.ResetForTest()
            ExchangePublish.WorkerPathForTest = Nothing
            PackagingInfo.OverrideForTest = False

            ' Off by default on a fresh scratch HKCU key.
            Check("exch:publish-off-by-default", Not ExchangePublish.IsOn() AndAlso ExchangePublish.List().Count = 0)

            ' resource-producer is absent while off, present only while on.
            Dim rolesOff = ExchangePublish.RolesFor(False)
            Dim rolesOn = ExchangePublish.RolesFor(True)
            Dim hostOff = CommanderExchange.HostValues()
            Check("exch:publish-role-gated-pure",
                  Not rolesOff.Contains(ExchangePublish.ProducerRole) AndAlso
                  rolesOn.Contains(ExchangePublish.ProducerRole) AndAlso
                  Not hostOff.Roles.Contains(ExchangePublish.ProducerRole),
                  "off=" & String.Join(",", rolesOff) & " on=" & String.Join(",", rolesOn))

            ' Publishing refuses while off.
            Dim offReport = Wait(Function() ExchangePublish.PublishAsync(scratchFolder))
            Check("exch:publish-refuses-when-off", offReport.Outcome = PublishOutcome.PublishingOff, offReport.Outcome.ToString())

            ' A Store build publishes like any other: switching on takes resource-producer.
            PackagingInfo.OverrideForTest = True
            Dim storeOn = Wait(Function() ExchangePublish.SetOnAsync(True))
            Dim storeRoles = CommanderExchange.HostValues().Roles
            Dim storeOff = Wait(Function() ExchangePublish.SetOnAsync(False))
            Check("exch:publish-store-producer",
                  storeOn = PublishOutcome.Done AndAlso
                  storeRoles.Contains(ExchangePublish.ProducerRole) AndAlso
                  storeOff = PublishOutcome.Done AndAlso
                  Not ExchangePublish.IsOn(),
                  "setOn=" & storeOn.ToString() & " roles=" & String.Join(",", storeRoles))

            ' Non-local, virtual, device, addon, missing, and secrets-overlapping paths are refused.
            PackagingInfo.OverrideForTest = False
            Dim secrets = CommanderExchange.SecretsDirectory()
            Directory.CreateDirectory(secrets)
            Dim secretsChild = Path.Combine(secrets, "sub")
            Directory.CreateDirectory(secretsChild)
            Dim secretsParent = Path.GetDirectoryName(Path.TrimEndingDirectorySeparator(secrets))
            Dim goodOk = ExchangePublish.IsPublishable(scratchFolder, secrets)
            Dim badPaths = {"", "   ", "\\server\share\folder", "relative\folder",
                            Path.Combine(root, "does-not-exist-publish"),
                            DevicePlace.PathOf("res-1", ""),
                            AddonPlace.PathOf("phone", "DCIM"),
                            secrets, secretsChild, secretsParent}
            Dim acceptedBad = badPaths.Where(Function(p) ExchangePublish.IsPublishable(p, secrets)).ToList()
            Check("exch:publish-refuses-non-local", goodOk AndAlso acceptedBad.Count = 0,
                  "good=" & goodOk.ToString() & " badAccepted=" & String.Join("|", acceptedBad))

            ' Turning publishing on updates HostValues().Roles and refuses non-local paths cleanly.
            Dim turnedOn = Wait(Function() ExchangePublish.SetOnAsync(True))
            Dim hostOn = CommanderExchange.HostValues()
            Dim virtualAttempt = Wait(Function() ExchangePublish.PublishAsync(DevicePlace.PathOf("res-1", "")))
            Dim turnedOff = Wait(Function() ExchangePublish.SetOnAsync(False))
            Dim hostAfter = CommanderExchange.HostValues()
            Check("exch:publish-switch-roles-and-refusal",
                  turnedOn = PublishOutcome.Done AndAlso
                  hostOn.Roles.Contains(ExchangePublish.ProducerRole) AndAlso
                  virtualAttempt.Outcome = PublishOutcome.NotALocalFolder AndAlso
                  turnedOff = PublishOutcome.Done AndAlso
                  Not ExchangePublish.IsOn() AndAlso
                  Not hostAfter.Roles.Contains(ExchangePublish.ProducerRole),
                  "on=" & turnedOn.ToString() & " virt=" & virtualAttempt.Outcome.ToString() & " off=" & turnedOff.ToString())

            ' RootName uniqueness and PipeName isolation per secrets folder.
            Dim firstRoot = ExchangePublish.RootName(scratchFolder, Array.Empty(Of String)())
            Dim secondRoot = ExchangePublish.RootName(scratchFolder, {firstRoot})
            Dim pipeA = ExchangePublish.PipeName(Path.Combine(root, "secrets-a"))
            Dim pipeB = ExchangePublish.PipeName(Path.Combine(root, "secrets-b"))
            Check("exch:publish-root-and-pipe",
                  firstRoot <> "" AndAlso secondRoot = firstRoot & " 2" AndAlso
                  pipeA.StartsWith("filedo-commander-share-", StringComparison.Ordinal) AndAlso
                  pipeA <> pipeB AndAlso pipeA = ExchangePublish.PipeName(Path.Combine(root, "secrets-a").ToUpperInvariant()),
                  firstRoot & "/" & secondRoot & " " & pipeA & " " & pipeB)

            ' Action and all exch.pub.* strings exist in all 5 languages; every outcome maps to plain text.
            Dim action = ActionRegistry.Create().Find("devices.publishFolder")
            Dim pubKeys = ExchangeTexts.Keys.Where(Function(k) k.StartsWith("exch.pub.", StringComparison.Ordinal)).ToList()
            Dim missingTexts As New List(Of String)()
            For Each lang In SharedPrefs.Languages
                For Each k In pubKeys
                    Dim v = ExchangeTexts.T(k, lang)
                    If String.IsNullOrWhiteSpace(v) OrElse v = k Then missingTexts.Add(lang & ":" & k)
                Next
                Dim actName = ActionTexts.ActionName("devices.publishFolder", lang)
                If String.IsNullOrWhiteSpace(actName) OrElse actName.StartsWith("act.", StringComparison.Ordinal) Then
                    missingTexts.Add(lang & ":act.devices.publishFolder")
                End If
                For Each outcome As PublishOutcome In [Enum].GetValues(Of PublishOutcome)()
                    Dim text = PublishViews.OutcomeText(outcome, "Docs", lang)
                    If String.IsNullOrWhiteSpace(text) OrElse text.StartsWith("exch.", StringComparison.Ordinal) Then
                        missingTexts.Add(lang & ":outcome." & outcome.ToString())
                    End If
                Next
                Dim stateWords As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
                For Each st As ExchangeKitPublishedState? In New ExchangeKitPublishedState?() {
                    ExchangeKitPublishedState.Published, ExchangeKitPublishedState.Pending, ExchangeKitPublishedState.Refused, Nothing}
                    Dim text = PublishViews.StateText(st, lang)
                    If String.IsNullOrWhiteSpace(text) OrElse text.StartsWith("exch.", StringComparison.Ordinal) Then
                        missingTexts.Add(lang & ":state." & If(st.HasValue, st.Value.ToString(), "none"))
                    ElseIf Not stateWords.Add(text) Then
                        missingTexts.Add(lang & ":dupState." & text)
                    End If
                Next
            Next
            Check("exch:publish-texts-complete",
                  action IsNot Nothing AndAlso Not action.IsHeld AndAlso action.Target = ActionTarget.Panel AndAlso
                  pubKeys.Count >= 15 AndAlso missingTexts.Count = 0,
                  "keys=" & pubKeys.Count & " missing=" & String.Join(",", missingTexts.Take(8)))
        Finally
            PackagingInfo.OverrideForTest = savedOverride
            ExchangePublish.WorkerPathForTest = savedWorker
            CommanderExchange.PlacesForTest = savedPlaces
        End Try
    End Sub

    Private Function WaitForResource(client As ExchangeKitClient, entryId As String, resourceId As String,
                                     shouldExist As Boolean, ByRef found As ExchangeKitResource) As Boolean
        Dim watch = Stopwatch.StartNew()
        Do
            found = Nothing
            Try
                Dim list = Wait(Function() client.ListResourcesAsync(entryId, 10000))
                found = list.FirstOrDefault(Function(r) String.Equals(r.ResourceId, resourceId, StringComparison.Ordinal))
            Catch
                ' Retry briefly while the directory settles.
            End Try
            If shouldExist AndAlso found IsNot Nothing Then Return True
            If Not shouldExist AndAlso found Is Nothing Then Return True
            Threading.Thread.Sleep(150)
        Loop While watch.ElapsedMilliseconds < 5000
        Return False
    End Function

    Private Function WaitWorkerStopped(worker As ExchangeKitShareWorker) As Boolean
        Dim watch = Stopwatch.StartNew()
        Do
            Try
                Dim answer = worker.TryStatus(800)
                If answer Is Nothing OrElse answer.Status Is Nothing OrElse Not answer.Status.Running Then Return True
            Catch
                Return True
            End Try
            Threading.Thread.Sleep(150)
        Loop While watch.ElapsedMilliseconds < 3000
        Return False
    End Function

    Private Function ConnectPublished(client As ExchangeKitClient, entryId As String, resourceId As String,
                                      pin As String, ByRef tunnel As ExchangeKitTunnel) As SftpFolderClient
        tunnel = Nothing
        Dim access = DeviceFolderAccess.FromKit(Wait(Function() client.GetResourceAccessAsync(entryId, resourceId, 10000)))
        For Each host In access.Hosts
            Try
                Return SftpFolderClient.Connect(access, host, access.Port, pin, TimeSpan.FromSeconds(5), CancellationToken.None)
            Catch ex As DeviceFailure When ex.IsTransport
                ' Fall through to next host or tunnel.
            End Try
        Next
        tunnel = client.OpenTunnel(entryId, resourceId)
        Return SftpFolderClient.Connect(access, tunnel.Host, tunnel.Port, pin, TimeSpan.FromSeconds(5), CancellationToken.None)
    End Function

    Friend Sub CheckWithServer(root As String, serverFolder As String, connection As String, login As String, password As String)
        Dim savedOverride = PackagingInfo.OverrideForTest
        Dim savedWorker = ExchangePublish.WorkerPathForTest
        Dim peerKey = "Software\FileDO\Commander\ExchangePubClientSelfTest-" & Path.GetFileName(root)
        Dim peerSecrets = Path.Combine(serverFolder, "publish-client-secrets")
        Dim pubPlain = Path.Combine(serverFolder, "publish-plain")
        Dim pubPin = Path.Combine(serverFolder, "publish-pin")
        Directory.CreateDirectory(pubPlain)
        Directory.CreateDirectory(pubPin)
        File.WriteAllText(Path.Combine(pubPlain, "plain.txt"), "hello-plain")
        File.WriteAllText(Path.Combine(pubPin, "secret.txt"), "hello-pin")
        Dim peerClient As ExchangeKitClient = Nothing
        Dim peerEntryId As String = Nothing
        Try
            PackagingInfo.OverrideForTest = False
            ExchangePublish.WorkerPathForTest = Nothing

            peerClient = New ExchangeKitClient(New ExchangeKitHost With {
                .Product = CommanderExchange.Product,
                .Roles = {"resource-consumer"},
                .RegistryKeyPath = peerKey,
                .SecretsDirectory = peerSecrets})
            Dim signIn = Wait(Function() peerClient.SignInAsync(ExchangeKitSignInInput.FromText(connection), login, password, "PublishLabClient", Nothing))
            peerEntryId = signIn.EntryId
            If signIn.Outcome <> ExchangeKitSignInOutcome.Added OrElse String.IsNullOrEmpty(peerEntryId) Then
                Check("exch:server-publish-on-starts-worker", False, "test client sign-in failed: " & signIn.Outcome.ToString())
                Return
            End If

            ' 1. Turning publishing on and publishing a folder starts the packaged share worker.
            Dim onResult = Wait(Function() ExchangePublish.SetOnAsync(True))
            Dim plainReport = Wait(Function() ExchangePublish.PublishAsync(pubPlain, "", True, Nothing, "PlainShare"))
            Dim worker = ShareWorker()
            Dim workerAnswer = worker.TryStatus(1500)
            Dim workerRunning = workerAnswer IsNot Nothing AndAlso workerAnswer.Status IsNot Nothing AndAlso workerAnswer.Status.Running
            Check("exch:server-publish-on-starts-worker",
                  onResult = PublishOutcome.Done AndAlso
                  plainReport.Outcome = PublishOutcome.Done AndAlso
                  Not String.IsNullOrEmpty(plainReport.ResourceId) AndAlso
                  workerRunning,
                  "on=" & onResult.ToString() & " pub=" & plainReport.Outcome.ToString() & " running=" & workerRunning.ToString())
            If plainReport.Outcome <> PublishOutcome.Done Then Return

            ' 2. The test client on the same account lists the published folder.
            Dim plainListed As ExchangeKitResource = Nothing
            Dim listed = WaitForResource(peerClient, peerEntryId, plainReport.ResourceId, True, plainListed)
            Check("exch:server-publish-list", listed AndAlso plainListed IsNot Nothing AndAlso Not plainListed.RequiresPin,
                  If(listed, plainListed.Name, "not listed"))

            ' 3. A PIN-protected folder refuses a client without the PIN (and wrong PIN) and allows the right PIN.
            Dim pinReport = Wait(Function() ExchangePublish.PublishAsync(pubPin, TestPin, True, Nothing, "PinShare"))
            Dim pinListed As ExchangeKitResource = Nothing
            Dim pinSeen = pinReport.Outcome = PublishOutcome.Done AndAlso
                          WaitForResource(peerClient, peerEntryId, pinReport.ResourceId, True, pinListed)
            Dim refusedNoPin = False
            Dim refusedWrongPin = False
            Dim allowedRightPin = False
            Dim pinDetail = "pub=" & pinReport.Outcome.ToString() & " seen=" & pinSeen.ToString()
            If pinSeen AndAlso pinListed IsNot Nothing AndAlso pinListed.RequiresPin Then
                Dim t1 As ExchangeKitTunnel = Nothing
                Try
                    Using c = ConnectPublished(peerClient, peerEntryId, pinReport.ResourceId, Nothing, t1)
                        ' Must not succeed without PIN.
                    End Using
                Catch ex As DeviceFailure When ex.Kind = DeviceFailureKind.PinNeeded OrElse ex.Kind = DeviceFailureKind.WrongPin
                    refusedNoPin = True
                Catch ex As Exception
                    pinDetail &= " noPinEx=" & ex.GetType().Name
                Finally
                    t1?.Dispose()
                End Try

                Dim t2 As ExchangeKitTunnel = Nothing
                Try
                    Using c = ConnectPublished(peerClient, peerEntryId, pinReport.ResourceId, "000000", t2)
                        ' Must not succeed with wrong PIN.
                    End Using
                Catch ex As DeviceFailure When ex.Kind = DeviceFailureKind.WrongPin
                    refusedWrongPin = True
                Catch ex As Exception
                    pinDetail &= " wrongPinEx=" & ex.GetType().Name
                Finally
                    t2?.Dispose()
                End Try

                Dim t3 As ExchangeKitTunnel = Nothing
                Try
                    Using c = ConnectPublished(peerClient, peerEntryId, pinReport.ResourceId, TestPin, t3)
                        Dim entries = c.List("")
                        allowedRightPin = entries.Any(Function(e) e.Name = "secret.txt")
                    End Using
                Catch ex As Exception
                    pinDetail &= " rightPinEx=" & ex.GetType().Name
                Finally
                    t3?.Dispose()
                End Try
            End If
            Check("exch:server-publish-pin-refused-without-pin", pinSeen AndAlso refusedNoPin AndAlso refusedWrongPin,
                  pinDetail & " noPin=" & refusedNoPin.ToString() & " wrongPin=" & refusedWrongPin.ToString())
            Check("exch:server-publish-pin-allowed-with-pin", pinSeen AndAlso allowedRightPin,
                  pinDetail & " rightPin=" & allowedRightPin.ToString())

            ' 4. Stopping one folder removes it while keeping the other published.
            WaitTask(Function() ExchangePublish.UnpublishAsync(plainReport.ResourceId))
            Dim plainAfter As ExchangeKitResource = Nothing
            Dim plainGone = WaitForResource(peerClient, peerEntryId, plainReport.ResourceId, False, plainAfter)
            Dim remaining = ExchangePublish.List()
            Check("exch:server-publish-unpublish-one",
                  plainGone AndAlso
                  Not remaining.Any(Function(r) r.Folder.ResourceId = plainReport.ResourceId) AndAlso
                  remaining.Any(Function(r) r.Folder.ResourceId = pinReport.ResourceId),
                  "gone=" & plainGone.ToString() & " remaining=" & remaining.Count.ToString())

            ' 5. Stopping all removes every published folder.
            WaitTask(Function() ExchangePublish.UnpublishAllAsync())
            Dim pinAfter As ExchangeKitResource = Nothing
            Dim pinGone = WaitForResource(peerClient, peerEntryId, pinReport.ResourceId, False, pinAfter)
            Check("exch:server-publish-unpublish-all",
                  pinGone AndAlso ExchangePublish.List().Count = 0,
                  "pinGone=" & pinGone.ToString() & " count=" & ExchangePublish.List().Count.ToString())

            ' 6. Turning publishing off stops the share worker from serving cleanly.
            WaitTask(Function() ExchangePublish.SetOnAsync(False))
            Dim stopped = WaitWorkerStopped(worker)
            Check("exch:server-publish-off-stops-worker",
                  Not ExchangePublish.IsOn() AndAlso
                  Not CommanderExchange.HostValues().Roles.Contains(ExchangePublish.ProducerRole) AndAlso
                  stopped,
                  "isOn=" & ExchangePublish.IsOn().ToString() & " stopped=" & stopped.ToString())

            ' 7. Plaintext PIN is not written into settings or Commander's own exchange store.
            Dim secrets = CommanderExchange.SecretsDirectory()
            Dim settingsFolder = SettingsStore.ResolveFolder(AppContext.BaseDirectory)
            Dim foundPin = If(SelfTestExchange.FolderHolds(settingsFolder, {secrets}, {TestPin}),
                              SelfTestExchange.FolderHolds(root, {secrets, serverFolder}, {TestPin}))
            Dim recordsPath = Path.Combine(secrets, ExchangePublish.RecordsFileName)
            Dim pinInRecords = File.Exists(recordsPath) AndAlso File.ReadAllText(recordsPath).Contains(TestPin, StringComparison.Ordinal)
            Check("exch:server-publish-pin-not-stored", foundPin Is Nothing AndAlso Not pinInRecords, If(foundPin, ""))
        Catch ex As Exception
            Check("exch:server-publish-no-exception", False, ex.GetType().Name)
        Finally
            Try
                If ExchangePublish.IsOn() Then WaitTask(Function() ExchangePublish.SetOnAsync(False))
            Catch
            End Try
            Try
                If peerClient IsNot Nothing AndAlso Not String.IsNullOrEmpty(peerEntryId) Then
                    Wait(Function() peerClient.SignOutAsync(peerEntryId, 5000))
                End If
            Catch
            End Try
            Try
                Registry.CurrentUser.DeleteSubKeyTree(peerKey, False)
            Catch
            End Try
            PackagingInfo.OverrideForTest = savedOverride
            ExchangePublish.WorkerPathForTest = savedWorker
        End Try
    End Sub

End Module
