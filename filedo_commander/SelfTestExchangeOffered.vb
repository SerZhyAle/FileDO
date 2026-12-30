Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading

' Headless self-test suite for FILEDO-1656: personal-mode offered-storage model without Share Manager.
' Runs with a stand-in IExchangeOfferedWorker (zero real workers, zero listening ports, zero network calls)
' plus a real NTFS junction created inside scratch %TEMP% pointing into a blocked secret-store folder.
Friend Module SelfTestExchangeOffered

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private Function Wait(Of T)(work As Func(Of Task(Of T))) As T
        Return Task.Run(work).GetAwaiter().GetResult()
    End Function

    Private Sub WaitTask(work As Func(Of Task))
        Task.Run(work).GetAwaiter().GetResult()
    End Sub

    Private NotInheritable Class FakeOfferedWorker
        Implements IExchangeOfferedWorker

        Public Property BlockedPathsSupported As Boolean = True
        Public Property RecycleDeleteSupported As Boolean = True
        Public Property FailEnsureRunning As Boolean
        Public Property Running As Boolean
        Public Property EnsureCalls As Integer
        Public Property StartCalls As Integer
        Public Property StopCalls As Integer
        Public Property SetCalls As Integer
        Public Property LastFolders As List(Of ExchangeKitSharedFolder) = New List(Of ExchangeKitSharedFolder)()
        Public Property LastBlockedPaths As List(Of String) = New List(Of String)()

        Private Function MakeStatusAnswer() As ExchangeKitWorkerAnswer
            Return New ExchangeKitWorkerAnswer With {
                .Ok = True,
                .Status = New ExchangeKitWorkerStatus With {
                    .Running = Running,
                    .BlockedPathsSupported = BlockedPathsSupported,
                    .RecycleDeleteSupported = RecycleDeleteSupported}}
        End Function

        Public Function EnsureRunning() As ExchangeKitWorkerAnswer Implements IExchangeOfferedWorker.EnsureRunning
            EnsureCalls += 1
            If FailEnsureRunning Then Return Nothing
            Return MakeStatusAnswer()
        End Function

        Public Function TryStatus(timeoutMs As Integer) As ExchangeKitWorkerAnswer Implements IExchangeOfferedWorker.TryStatus
            If FailEnsureRunning Then Return Nothing
            Return MakeStatusAnswer()
        End Function

        Public Function SetSharedFolders(folders As IEnumerable(Of ExchangeKitSharedFolder), blockedPaths As IEnumerable(Of String)) As ExchangeKitWorkerAnswer Implements IExchangeOfferedWorker.SetSharedFolders
            SetCalls += 1
            LastFolders = If(folders, Array.Empty(Of ExchangeKitSharedFolder)()).Select(
                Function(f) New ExchangeKitSharedFolder With {
                    .Name = f.Name, .HostPath = f.HostPath, .[ReadOnly] = f.ReadOnly, .AccessPin = f.AccessPin}).ToList()
            LastBlockedPaths = If(blockedPaths, Array.Empty(Of String)()).ToList()
            Return New ExchangeKitWorkerAnswer With {.Ok = True}
        End Function

        Public Function StartSharing() As ExchangeKitWorkerAnswer Implements IExchangeOfferedWorker.StartSharing
            StartCalls += 1
            Running = True
            Return MakeStatusAnswer()
        End Function

        Public Function StopSharing(Optional timeoutMs As Integer = 10000) As ExchangeKitWorkerAnswer Implements IExchangeOfferedWorker.StopSharing
            StopCalls += 1
            Running = False
            Return MakeStatusAnswer()
        End Function

        Public Function InvalidatePinSessions() As ExchangeKitWorkerAnswer Implements IExchangeOfferedWorker.InvalidatePinSessions
            Return New ExchangeKitWorkerAnswer With {.Ok = True}
        End Function
    End Class

    Private NotInheritable Class FakeOfferedPorts
        Implements IExchangeOfferedPorts

        Public Property EntryId As String = ""
        Public Property PersonalActive As Boolean
        Public Property IsOwner As Boolean = True
        Public Property ShareManagerInstalled As Boolean
        Public Property Drives As New List(Of OfferedDriveInfo)()
        Public Property PreLink As New List(Of PublishedFolderRecord)()
        Public Property SecretRoots As New List(Of String)()
        Public Property ExistingFolders As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Public Property LinkMap As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Public Property UseRealLinks As Boolean
        Public Property Worker As New FakeOfferedWorker()
        Public Property Published As New List(Of ExchangeKitPublishRequest)()
        Public Property UnpublishedIds As New List(Of String)()
        Public Property RoleRefreshes As Integer
        Private _nextId As Integer

        Public Function CurrentEntryId() As String Implements IExchangeOfferedPorts.CurrentEntryId
            Return EntryId
        End Function

        Public Function IsPersonalActive() As Boolean Implements IExchangeOfferedPorts.IsPersonalActive
            Return PersonalActive
        End Function

        Public Function IsConnectionOwner() As Boolean Implements IExchangeOfferedPorts.IsConnectionOwner
            Return IsOwner
        End Function

        Public Function IsShareManagerInstalled() As Boolean Implements IExchangeOfferedPorts.IsShareManagerInstalled
            Return ShareManagerInstalled
        End Function

        Public Function EnumerateReadyDrives() As IReadOnlyList(Of OfferedDriveInfo) Implements IExchangeOfferedPorts.EnumerateReadyDrives
            Return Drives.ToArray()
        End Function

        Public Function ReadPreLinkRecords(id As String) As IReadOnlyList(Of PublishedFolderRecord) Implements IExchangeOfferedPorts.ReadPreLinkRecords
            Return PreLink.ToArray()
        End Function

        Public Function ProtectedSecretRoots() As IReadOnlyList(Of String) Implements IExchangeOfferedPorts.ProtectedSecretRoots
            Return SecretRoots.ToArray()
        End Function

        Public Function ResolveLink(segmentPath As String) As String Implements IExchangeOfferedPorts.ResolveLink
            Dim target = ""
            If LinkMap.TryGetValue(OfferedPathGuard.NormalizePath(segmentPath), target) Then Return target
            If UseRealLinks Then Return OfferedPathGuard.ResolveFileSystemLink(segmentPath)
            Return ""
        End Function

        Public Function FolderExists(candidate As String) As Boolean Implements IExchangeOfferedPorts.FolderExists
            If ExistingFolders.Contains(OfferedPathGuard.NormalizePath(candidate)) Then Return True
            If UseRealLinks Then Return Directory.Exists(candidate)
            Return False
        End Function

        Public Function IsNetworkDrive(rootPath As String) As Boolean Implements IExchangeOfferedPorts.IsNetworkDrive
            Return False
        End Function

        Public Function CreateWorker() As IExchangeOfferedWorker Implements IExchangeOfferedPorts.CreateWorker
            Return Worker
        End Function

        Public Function PublishFolderAsync(id As String, w As IExchangeOfferedWorker, request As ExchangeKitPublishRequest,
                                           ct As CancellationToken) As Task(Of OfferedPublishReply) Implements IExchangeOfferedPorts.PublishFolderAsync
            Published.Add(request)
            _nextId += 1
            Dim assigned = If(String.IsNullOrEmpty(request.ResourceId), "res-" & _nextId.ToString(Globalization.CultureInfo.InvariantCulture), request.ResourceId)
            Return Task.FromResult(New OfferedPublishReply With {.Outcome = ExchangeKitPublishOutcome.Published, .ResourceId = assigned})
        End Function

        Public Function UnpublishAsync(id As String, resourceId As String, ct As CancellationToken) As Task Implements IExchangeOfferedPorts.UnpublishAsync
            UnpublishedIds.Add(resourceId)
            Return Task.CompletedTask
        End Function

        Public Sub RefreshRoles() Implements IExchangeOfferedPorts.RefreshRoles
            RoleRefreshes += 1
        End Sub
    End Class

    Private Function CreateJunction(linkPath As String, targetPath As String) As Boolean
        Try
            Dim psi As New ProcessStartInfo("cmd.exe") With {
                .UseShellExecute = False,
                .CreateNoWindow = True,
                .RedirectStandardOutput = True,
                .RedirectStandardError = True}
            psi.ArgumentList.Add("/c")
            psi.ArgumentList.Add("mklink")
            psi.ArgumentList.Add("/J")
            psi.ArgumentList.Add(linkPath)
            psi.ArgumentList.Add(targetPath)
            Using p = Process.Start(psi)
                If p Is Nothing Then Return False
                If Not p.WaitForExit(5000) Then
                    Try : p.Kill() : Catch : End Try
                    Return False
                End If
                Return p.ExitCode = 0 AndAlso Directory.Exists(linkPath)
            End Using
        Catch
            Return False
        End Try
    End Function

    Friend Sub Run(root As String)
        Dim offeredRoot = Path.Combine(root, "offered-selftest")
        Directory.CreateDirectory(offeredRoot)
        Try
            CheckDormantAndPath(offeredRoot)
            CheckBeforeLinkAndStrict(offeredRoot)
            CheckUntouchedHotPlugAndUnlink(offeredRoot)
            CheckWorkerLacksBlockedPaths(offeredRoot)
            CheckShareManagerSingleProducer(offeredRoot)
            CheckEditedFlowAndEmptyList(offeredRoot)
            CheckPreLinkPinPreservation(offeredRoot)
            CheckTraversalAndRealJunction(offeredRoot)
            CheckDriveMetadata(offeredRoot)
            CheckTextsComplete()
        Finally
            ExchangeOffered.ResetForTest()
        End Try
    End Sub

    Private Sub CheckDormantAndPath(root As String)
        Dim secretsDir = Path.Combine(root, "dormant-secrets")
        Dim store As New OfferedStore(Function() secretsDir)
        Dim loaded = store.Load()
        Dim besidePublished = String.Equals(
            Path.GetDirectoryName(store.FilePath()),
            secretsDir,
            StringComparison.OrdinalIgnoreCase) AndAlso
            String.Equals(Path.GetFileName(store.FilePath()), "offered.json", StringComparison.Ordinal)
        Dim noDirCreated = Not Directory.Exists(secretsDir) AndAlso Not loaded.HasPersistedState
        Dim saved = store.Save(New OfferedStoredState With {.StateKind = OfferedStateKind.Edited, .HasPersistedState = True})
        Dim noLeftover = Directory.GetFiles(secretsDir).All(Function(f) Not SettingsStore.IsTempWriteFile(Path.GetFileName(f)))
        Check("offered:persisted-beside-published-and-atomic", besidePublished AndAlso noDirCreated AndAlso saved AndAlso noLeftover,
              "file=" & store.FilePath() & " noDir=" & noDirCreated & " saved=" & saved)
    End Sub

    Private Sub CheckBeforeLinkAndStrict(root As String)
        Dim secretsDir = Path.Combine(root, "before-link-secrets")
        Dim store As New OfferedStore(Function() secretsDir)
        Dim ports = BasePorts()
        ports.EntryId = ""
        ports.PersonalActive = False
        Dim coord As New ExchangeOfferedCoordinator(store, ports)
        WaitTask(Function() coord.ApplyNowAsync())
        Dim snapUnlinked = coord.Snapshot("en")

        ports.EntryId = "entry-1"
        ports.PersonalActive = False
        WaitTask(Function() coord.ApplyNowAsync())
        Dim snapStrict = coord.Snapshot("en")

        Check("offered:before-link-and-strict-no-worker-no-role",
              ports.Worker.EnsureCalls = 0 AndAlso ports.Worker.StartCalls = 0 AndAlso ports.Published.Count = 0 AndAlso
              Not coord.IsOfferingNow() AndAlso Not coord.IsTargetPathAllowed("D:\a.txt") AndAlso
              Not File.Exists(store.FilePath()) AndAlso
              snapUnlinked.Entries.All(Function(e) Not e.IsOfferedNow AndAlso e.HoldReason = OfferedHoldReason.NotLinked) AndAlso
              snapStrict.Entries.All(Function(e) Not e.IsOfferedNow AndAlso e.HoldReason = OfferedHoldReason.StrictMode),
              "ensure=" & ports.Worker.EnsureCalls & " start=" & ports.Worker.StartCalls)
    End Sub

    Private Sub CheckUntouchedHotPlugAndUnlink(root As String)
        Dim secretsDir = Path.Combine(root, "untouched-secrets")
        Dim store As New OfferedStore(Function() secretsDir)
        Dim ports = BasePorts()
        ports.EntryId = "entry-1"
        ports.PersonalActive = True
        Dim changedCount = 0
        Dim roleEvents = 0
        Dim coord As New ExchangeOfferedCoordinator(store, ports)
        AddHandler coord.Changed, Sub(s, e) changedCount += 1
        AddHandler coord.RolesChanged, Sub(s, e) roleEvents += 1

        WaitTask(Function() coord.RefreshDrivesAsync()) ' baseline initialization
        WaitTask(Function() coord.ApplyNowAsync())
        Dim snap1 = coord.Snapshot("en")
        Dim offeredOk = snap1.State = OfferedStateKind.Untouched AndAlso
                        snap1.Producer = OfferedProducer.Commander AndAlso
                        snap1.Entries.Count = 2 AndAlso
                        snap1.Entries.All(Function(e) e.IsOfferedNow AndAlso Not e.IsReadOnly) AndAlso
                        coord.IsOfferingNow() AndAlso
                        ports.Worker.SetCalls = 1 AndAlso ports.Worker.StartCalls = 1 AndAlso
                        ports.Worker.LastFolders.Count = 2 AndAlso
                        ports.Worker.LastFolders.All(Function(f) f.AccessPin Is Nothing AndAlso Not f.ReadOnly) AndAlso
                        ports.Worker.LastBlockedPaths.Count = ports.SecretRoots.Count AndAlso
                        coord.IsTargetPathAllowed("C:\Work\a.txt") AndAlso
                        Not coord.IsTargetPathAllowed("C:\Users\alice\AppData\Local\FileDO\Commander\exchange\token")

        ' Hot-plug E:\ in Untouched state -> auto-offered.
        ports.Drives.Add(New OfferedDriveInfo("E:\", "USB", DriveType.Removable))
        ports.ExistingFolders.Add("E:\")
        Dim plugChanged = Wait(Function() coord.RefreshDrivesAsync())
        Dim snap2 = coord.Snapshot("en")
        Dim hotPlugOk = plugChanged AndAlso snap2.Entries.Count = 3 AndAlso snap2.PendingNewDrives.Count = 0 AndAlso
                        ports.Worker.LastFolders.Any(Function(f) String.Equals(f.HostPath, "E:\", StringComparison.OrdinalIgnoreCase))

        ' Unlink -> withdraws resources, stops worker, opens nothing, never starts worker again.
        ports.EntryId = ""
        ports.PersonalActive = False
        Dim ensureBefore = ports.Worker.EnsureCalls
        WaitTask(Function() coord.ApplyNowAsync())
        Dim afterUnlinkOk = Not coord.IsOfferingNow() AndAlso ports.Worker.StopCalls >= 1 AndAlso
                            ports.UnpublishedIds.Count = 3 AndAlso Not coord.IsTargetPathAllowed("D:\file.txt")
        WaitTask(Function() coord.ApplyNowAsync())
        Dim staysStoppedOk = ports.Worker.EnsureCalls = ensureBefore

        Check("offered:untouched-hotplug-and-unlink",
              offeredOk AndAlso hotPlugOk AndAlso afterUnlinkOk AndAlso staysStoppedOk AndAlso changedCount > 0 AndAlso roleEvents >= 2,
              "offered=" & offeredOk & " hot=" & hotPlugOk & " unlink=" & afterUnlinkOk & " stopped=" & staysStoppedOk & " roles=" & roleEvents)
    End Sub

    Private Sub CheckWorkerLacksBlockedPaths(root As String)
        Dim secretsDir = Path.Combine(root, "noblocked-secrets")
        Dim store As New OfferedStore(Function() secretsDir)
        Dim ports = BasePorts()
        ports.EntryId = "entry-1"
        ports.PersonalActive = True
        ports.Worker.BlockedPathsSupported = False
        ports.Worker.RecycleDeleteSupported = False
        Dim coord As New ExchangeOfferedCoordinator(store, ports)
        WaitTask(Function() coord.ApplyNowAsync())
        Dim snap = coord.Snapshot("en")
        Dim cEntry = snap.Entries.FirstOrDefault(Function(e) String.Equals(e.HostPath, "C:\", StringComparison.OrdinalIgnoreCase))
        Dim dEntry = snap.Entries.FirstOrDefault(Function(e) String.Equals(e.HostPath, "D:\", StringComparison.OrdinalIgnoreCase))
        Dim addC = coord.AddDrive("C:\", "en")
        Check("offered:worker-lacks-blocked-paths",
              cEntry IsNot Nothing AndAlso Not cEntry.IsOfferedNow AndAlso cEntry.HoldReason = OfferedHoldReason.WorkerLacksBlockedPaths AndAlso
              dEntry IsNot Nothing AndAlso dEntry.IsOfferedNow AndAlso
              snap.WorkerBlockedPathsSupported.HasValue AndAlso Not snap.WorkerBlockedPathsSupported.Value AndAlso
              snap.WarningText.Length > 0 AndAlso
              ports.Worker.LastFolders.Count = 1 AndAlso String.Equals(ports.Worker.LastFolders(0).HostPath, "D:\", StringComparison.OrdinalIgnoreCase) AndAlso
              Not coord.IsTargetPathAllowed("C:\Work\a.txt") AndAlso coord.IsTargetPathAllowed("D:\Work\a.txt") AndAlso
              Not addC.Ok AndAlso addC.Refusal = OfferedPathRefusal.WorkerLacksBlockedPaths AndAlso Not File.Exists(store.FilePath()),
              "cHeld=" & (cEntry IsNot Nothing AndAlso cEntry.HoldReason = OfferedHoldReason.WorkerLacksBlockedPaths) & " addC=" & addC.Refusal.ToString())
    End Sub

    Private Sub CheckShareManagerSingleProducer(root As String)
        Dim secretsDir = Path.Combine(root, "sm-secrets")
        Dim store As New OfferedStore(Function() secretsDir)
        Dim ports = BasePorts()
        ports.EntryId = "entry-1"
        ports.PersonalActive = True
        ports.ShareManagerInstalled = True
        Dim coord As New ExchangeOfferedCoordinator(store, ports)
        WaitTask(Function() coord.ApplyNowAsync())
        Dim initialOk = coord.Producer = OfferedProducer.ShareManager AndAlso Not coord.IsOfferingNow() AndAlso
                        ports.Worker.EnsureCalls = 0 AndAlso ports.Published.Count = 0 AndAlso
                        Not coord.AddDrive("D:\", "en").Ok AndAlso
                        coord.AddDrive("D:\", "en").Refusal = OfferedPathRefusal.ShareManagerInstalled

        ' Start without Share Manager, then Share Manager appears -> Commander withdraws its offer.
        ports.ShareManagerInstalled = False
        WaitTask(Function() coord.ApplyNowAsync())
        Dim startedOk = coord.IsOfferingNow() AndAlso ports.Worker.StartCalls = 1 AndAlso ports.Published.Count = 2
        ports.ShareManagerInstalled = True
        WaitTask(Function() coord.ApplyNowAsync())
        Dim withdrewOk = coord.Producer = OfferedProducer.ShareManager AndAlso Not coord.IsOfferingNow() AndAlso
                         ports.Worker.StopCalls >= 1 AndAlso ports.UnpublishedIds.Count = 2 AndAlso
                         coord.Snapshot("en").Entries.All(Function(e) Not e.IsOfferedNow AndAlso e.HoldReason = OfferedHoldReason.ShareManagerInstalled)

        Check("offered:share-manager-single-producer-and-withdraw",
              initialOk AndAlso startedOk AndAlso withdrewOk,
              "init=" & initialOk & " started=" & startedOk & " withdrew=" & withdrewOk)
    End Sub

    Private Sub CheckEditedFlowAndEmptyList(root As String)
        Dim secretsDir = Path.Combine(root, "edited-secrets")
        Dim store As New OfferedStore(Function() secretsDir)
        Dim ports = BasePorts()
        ports.EntryId = "entry-1"
        ports.PersonalActive = True
        Dim coord As New ExchangeOfferedCoordinator(store, ports)
        WaitTask(Function() coord.RefreshDrivesAsync())
        WaitTask(Function() coord.ApplyNowAsync())

        Dim dEntry = coord.Snapshot("en").Entries.First(Function(e) String.Equals(e.HostPath, "D:\", StringComparison.OrdinalIgnoreCase))
        Dim renamed = Wait(Function() coord.RenameAsync(dEntry.Id, "Media Drive", "en"))
        Dim ro = Wait(Function() coord.SetReadOnlyAsync(dEntry.Id, True, "en"))
        Dim removed = Wait(Function() coord.RemoveAsync("C:\", "en"))

        Dim snap = coord.Snapshot("en")
        Dim dAfter = snap.Entries.Single()
        Dim editedOk = renamed.Ok AndAlso ro.Ok AndAlso removed.Ok AndAlso
                       snap.State = OfferedStateKind.Edited AndAlso
                       dAfter.Id = dEntry.Id AndAlso dAfter.Name = "Media Drive" AndAlso dAfter.IsReadOnly AndAlso
                       Not coord.IsTargetPathAllowed("C:\Work\a.txt") AndAlso coord.IsTargetPathAllowed("D:\Photos\1.jpg") AndAlso
                       ports.Worker.LastFolders.Count = 1 AndAlso ports.Worker.LastFolders(0).ReadOnly

        ' Plug F:\ in Edited state -> offered only in PendingNewDrives, not added automatically.
        ports.Drives.Add(New OfferedDriveInfo("F:\", "Backup", DriveType.Removable))
        ports.ExistingFolders.Add("F:\")
        WaitTask(Function() coord.RefreshDrivesAsync())
        Dim pendingSnap = coord.Snapshot("en")
        Dim pendingOk = pendingSnap.Entries.Count = 1 AndAlso
                        pendingSnap.PendingNewDrives.Any(Function(p) String.Equals(p.RootPath, "F:\", StringComparison.OrdinalIgnoreCase)) AndAlso
                        Not coord.IsTargetPathAllowed("F:\x.txt")

        ' Empty edited list persists as Edited, opens nothing, stops serving.
        Dim rmLast = Wait(Function() coord.RemoveAsync(dEntry.Id, "en"))
        Dim emptySnap = coord.Snapshot("en")
        Dim emptyOk = rmLast.Ok AndAlso emptySnap.State = OfferedStateKind.Edited AndAlso emptySnap.IsEmpty AndAlso
                      Not coord.IsOfferingNow() AndAlso Not coord.IsTargetPathAllowed("D:\x.txt") AndAlso
                      Not ports.Worker.Running

        ' Show all drives again returns to Untouched and re-offers C:\, D:\, F:\.
        Dim reset = Wait(Function() coord.ShowAllDrivesAgainAsync("en"))
        Dim resetSnap = coord.Snapshot("en")
        Dim resetOk = reset.Ok AndAlso resetSnap.State = OfferedStateKind.Untouched AndAlso
                      resetSnap.Entries.Count = 3 AndAlso resetSnap.PendingNewDrives.Count = 0 AndAlso
                      ports.Worker.Running AndAlso ports.Worker.LastFolders.Count = 3

        Check("offered:edited-flow-empty-and-reset",
              editedOk AndAlso pendingOk AndAlso emptyOk AndAlso resetOk,
              "edited=" & editedOk & " pending=" & pendingOk & " empty=" & emptyOk & " reset=" & resetOk)
    End Sub

    Private Sub CheckPreLinkPinPreservation(root As String)
        Dim secretsDir = Path.Combine(root, "prelink-secrets")
        Dim store As New OfferedStore(Function() secretsDir)
        Dim ports = BasePorts()
        ports.EntryId = "entry-1"
        ports.PersonalActive = True
        ports.ExistingFolders.Add("D:\Photos")
        ports.PreLink.Add(New PublishedFolderRecord With {
            .EntryId = "entry-1",
            .ResourceId = "res-pre-1",
            .Name = "PhotosRoot",
            .DisplayName = "Family Photos",
            .HostPath = "D:\Photos",
            .PinProtected = True,
            .ReadOnly = True})
        Dim coord As New ExchangeOfferedCoordinator(store, ports)
        WaitTask(Function() coord.ApplyNowAsync())
        Dim snap = coord.Snapshot("en")
        Dim preEntry = snap.Entries.SingleOrDefault()
        Dim pubReq = ports.Published.LastOrDefault()
        Dim workerRow = ports.Worker.LastFolders.SingleOrDefault()
        Dim startOk = snap.State = OfferedStateKind.Edited AndAlso snap.StartedFromPreLink AndAlso snap.CanAddAllDrives AndAlso
                      preEntry IsNot Nothing AndAlso preEntry.Name = "Family Photos" AndAlso preEntry.PinProtected AndAlso
                      preEntry.ResourceId = "res-pre-1" AndAlso preEntry.IsReadOnly AndAlso
                      workerRow IsNot Nothing AndAlso workerRow.Name = "PhotosRoot" AndAlso workerRow.AccessPin Is Nothing AndAlso
                      pubReq IsNot Nothing AndAlso pubReq.FolderName = "PhotosRoot" AndAlso pubReq.ResourceId = "res-pre-1" AndAlso pubReq.RequirePin

        ' AddAllDrives keeps pre-link folder and its PIN intact.
        Dim addAll = Wait(Function() coord.AddAllDrivesAsync("en"))
        Dim afterAddAll = coord.Snapshot("en")
        Dim preAfter = afterAddAll.Entries.FirstOrDefault(Function(e) String.Equals(e.HostPath, "D:\Photos", StringComparison.OrdinalIgnoreCase))
        Dim addAllOk = addAll.Ok AndAlso afterAddAll.Entries.Count = 3 AndAlso
                       preAfter IsNot Nothing AndAlso preAfter.PinProtected AndAlso preAfter.ResourceId = "res-pre-1" AndAlso
                       ports.Worker.LastFolders.Any(Function(f) f.Name = "PhotosRoot" AndAlso f.AccessPin Is Nothing) AndAlso
                       ports.PreLink.Count = 1

        ' Remove then re-add pre-link folder restores WorkerName, ResourceId, and PinProtected.
        Wait(Function() coord.RemoveAsync("D:\Photos", "en"))
        Dim reAdded = Wait(Function() coord.AddFolderAsync("D:\Photos", "en"))
        Dim reEntry = coord.Snapshot("en").Entries.FirstOrDefault(Function(e) String.Equals(e.HostPath, "D:\Photos", StringComparison.OrdinalIgnoreCase))
        Dim reAddOk = reAdded.Ok AndAlso reEntry IsNot Nothing AndAlso reEntry.PinProtected AndAlso reEntry.ResourceId = "res-pre-1" AndAlso
                      ports.PreLink.Count = 1

        Check("offered:prelink-published-preserves-pins",
              startOk AndAlso addAllOk AndAlso reAddOk,
              "start=" & startOk & " addAll=" & addAllOk & " reAdd=" & reAddOk)
    End Sub

    Private Sub CheckTraversalAndRealJunction(root As String)
        Dim localAppData = Path.Combine(root, "fake-local")
        Dim programData = Path.Combine(root, "fake-programdata")
        Dim roamingAppData = Path.Combine(root, "fake-roaming")
        Dim blockedFileDo = Path.Combine(localAppData, "FileDO", "Commander", "exchange")
        Dim blockedShareMgr = Path.Combine(localAppData, "FastMediaSorterCompanion")
        Dim blockedFms = Path.Combine(localAppData, "SZA", "FastMediaSorter")
        Dim blockedProgData = Path.Combine(programData, "FastMediaSorterCompanion")
        Dim blockedProtectR = Path.Combine(roamingAppData, "Microsoft", "Protect")
        Dim blockedProtectL = Path.Combine(localAppData, "Microsoft", "Protect")
        Dim normalFolder = Path.Combine(root, "safe-data")
        Dim junctionPath = Path.Combine(normalFolder, "sneaky-link")
        Directory.CreateDirectory(blockedFileDo)
        Directory.CreateDirectory(blockedShareMgr)
        Directory.CreateDirectory(normalFolder)

        Dim secretRoots = OfferedPathGuard.ProtectedSecretStoreRoots(localAppData, programData, roamingAppData)
        Dim cPath = ""
        Dim refKind = OfferedPathRefusal.None

        ' 1. ".." traversal rejected.
        Dim traversalOk = Not OfferedPathGuard.ValidateOfferedRoot(normalFolder & "\..\fake-local\FileDO", cPath, refKind, secretRoots) AndAlso
                          refKind = OfferedPathRefusal.Traversal AndAlso
                          Not OfferedPathGuard.IsRelativePathAllowed({normalFolder}, normalFolder, "..\fake-local\FileDO", secretRoots)

        ' 2. Every required secret-store root refused directly.
        Dim allBlocked = {blockedFileDo, blockedShareMgr, blockedFms, blockedProgData, blockedProtectR, blockedProtectL}
        Dim directOk = allBlocked.All(Function(b) Not OfferedPathGuard.ValidateOfferedRoot(b, cPath, refKind, secretRoots) AndAlso
                                                  refKind = OfferedPathRefusal.SecretStore)

        ' 3. Symlink/junction loop rejected.
        Dim loopResolver As Func(Of String, String) = Function(p)
                                                          If String.Equals(p, "D:\LoopA", StringComparison.OrdinalIgnoreCase) Then Return "D:\LoopB"
                                                          If String.Equals(p, "D:\LoopB", StringComparison.OrdinalIgnoreCase) Then Return "D:\LoopA"
                                                          Return ""
                                                      End Function
        Dim loopOk = Not OfferedPathGuard.ValidateOfferedRoot("D:\LoopA", cPath, refKind, secretRoots, loopResolver) AndAlso
                     refKind = OfferedPathRefusal.InvalidPath

        ' 4. Real NTFS junction pointing into a blocked secret-store folder is refused everywhere.
        Dim jCreated = CreateJunction(junctionPath, blockedFileDo)
        Dim junctionOk = False
        Try
            If jCreated Then
                Dim store As New OfferedStore(Function() Path.Combine(root, "junc-secrets"))
                Dim ports = BasePorts()
                ports.EntryId = "entry-1"
                ports.PersonalActive = True
                ports.UseRealLinks = True
                ports.SecretRoots = secretRoots.ToList()
                ports.ExistingFolders.Add(normalFolder)
                Dim coord As New ExchangeOfferedCoordinator(store, ports)
                Dim addRes = coord.AddFolder(junctionPath, "en")
                Dim addSubRes = coord.AddFolder(Path.Combine(junctionPath, "sub"), "en")
                Dim relBlocked = Not coord.IsRelativeTargetPathAllowed(normalFolder, "sneaky-link\token.dat")
                Dim absBlocked = Not coord.IsTargetPathAllowed(Path.Combine(junctionPath, "token.dat"))
                Dim safeAllowed = coord.AddFolder(normalFolder, "en").Ok AndAlso coord.IsTargetPathAllowed(Path.Combine(normalFolder, "ok.txt"))
                junctionOk = Not addRes.Ok AndAlso addRes.Refusal = OfferedPathRefusal.SecretStore AndAlso
                             Not addSubRes.Ok AndAlso addSubRes.Refusal = OfferedPathRefusal.SecretStore AndAlso
                             relBlocked AndAlso absBlocked AndAlso safeAllowed
            End If
        Finally
            If jCreated AndAlso Directory.Exists(junctionPath) Then
                Try : Directory.Delete(junctionPath) : Catch : End Try
            End If
        End Try

        Check("offered:traversal-secrets-and-real-junction",
              traversalOk AndAlso directOk AndAlso loopOk AndAlso jCreated AndAlso junctionOk,
              "trav=" & traversalOk & " direct=" & directOk & " loop=" & loopOk & " jCreated=" & jCreated & " jOk=" & junctionOk)
    End Sub

    Friend Sub CheckDriveMetadata(root As String)
        Const GiB As Long = 1024L * 1024L * 1024L
        Dim secretsDir = Path.Combine(root, "drivemeta-secrets-" & Guid.NewGuid().ToString("N").Substring(0, 8))
        Dim store As New OfferedStore(Function() secretsDir)
        Dim ports As New FakeOfferedPorts()
        ports.SecretRoots.AddRange(OfferedPathGuard.ProtectedSecretStoreRoots("C:\Users\alice\AppData\Local", "C:\ProgramData", "C:\Users\alice\AppData\Roaming"))
        ports.EntryId = "entry-1"
        ports.PersonalActive = True
        ports.Drives.Add(New OfferedDriveInfo("C:\", "System", DriveType.Fixed, 50L * GiB, 250L * GiB))
        ports.Drives.Add(New OfferedDriveInfo("D:\", "sz840gb", DriveType.Fixed, 212L * GiB, 840L * GiB))
        ports.ExistingFolders.Add("C:\")
        ports.ExistingFolders.Add("D:\")
        ports.ExistingFolders.Add("D:\Photos")

        Dim nowUtc = New DateTime(2026, 12, 29, 9, 0, 0, DateTimeKind.Utc)
        Dim coord As New ExchangeOfferedCoordinator(store, ports) With {.Clock = Function() nowUtc}
        WaitTask(Function() coord.ApplyNowAsync())

        Dim pubC = ports.Published.FirstOrDefault(Function(p) p.Drive IsNot Nothing AndAlso p.Drive.Letter = "C")
        Dim pubD = ports.Published.FirstOrDefault(Function(p) p.Drive IsNot Nothing AndAlso p.Drive.Letter = "D")
        Dim initialOk = ports.Published.Count = 2 AndAlso
                        pubC IsNot Nothing AndAlso pubC.Drive.VolumeLabel = "System" AndAlso pubC.Drive.DriveType = ExchangeKitResourceDrive.DriveTypeFixed AndAlso
                        pubC.Drive.FreeBytes.GetValueOrDefault() = 50L * GiB AndAlso pubC.Drive.TotalBytes.GetValueOrDefault() = 250L * GiB AndAlso
                        pubD IsNot Nothing AndAlso pubD.Drive.VolumeLabel = "sz840gb" AndAlso
                        pubD.Drive.FreeBytes.GetValueOrDefault() = 212L * GiB AndAlso pubD.Drive.TotalBytes.GetValueOrDefault() = 840L * GiB

        ' Add single shared folder -> Drive metadata MUST be Nothing.
        Dim addFolder = Wait(Function() coord.AddFolderAsync("D:\Photos", "en"))
        Dim pubFolder = ports.Published.LastOrDefault(Function(p) p.FolderName = "Photos")
        Dim folderOmitsDrive = addFolder.Ok AndAlso pubFolder IsNot Nothing AndAlso pubFolder.Drive Is Nothing

        ' Small free-space change within cooldown -> no republish.
        ports.Published.Clear()
        nowUtc = nowUtc.AddSeconds(120)
        ports.Drives(1) = New OfferedDriveInfo("D:\", "sz840gb", DriveType.Fixed, 210L * GiB, 840L * GiB)
        WaitTask(Function() coord.ApplyNowAsync())
        Dim cooldownHeld = ports.Published.Count = 0

        ' Past 300 s cooldown with >= 1 GiB delta -> republishes D:\ only.
        nowUtc = nowUtc.AddSeconds(200)
        WaitTask(Function() coord.ApplyNowAsync())
        Dim spaceRepublished = ports.Published.Count = 1 AndAlso ports.Published(0).Drive IsNot Nothing AndAlso
                               ports.Published(0).Drive.Letter = "D" AndAlso
                               ports.Published(0).Drive.FreeBytes.GetValueOrDefault() = 210L * GiB

        ' User rename changes DisplayName immediately while keeping OS VolumeLabel intact.
        ports.Published.Clear()
        Dim dEntry = coord.Snapshot("en").Entries.First(Function(e) String.Equals(e.HostPath, "D:\", StringComparison.OrdinalIgnoreCase))
        Dim renamed = Wait(Function() coord.RenameAsync(dEntry.Id, "Films", "en"))
        Dim renameOk = renamed.Ok AndAlso ports.Published.Count = 1 AndAlso
                       ports.Published(0).DisplayName = "Films" AndAlso
                       ports.Published(0).Drive IsNot Nothing AndAlso ports.Published(0).Drive.VolumeLabel = "sz840gb"

        Check("offered:drive-metadata-and-hysteresis",
              initialOk AndAlso folderOmitsDrive AndAlso cooldownHeld AndAlso spaceRepublished AndAlso renameOk,
              $"init={initialOk} folderNull={folderOmitsDrive} cool={cooldownHeld} repub={spaceRepublished} rename={renameOk}")
    End Sub

    Private Sub CheckTextsComplete()
        Dim offeredKeys = ExchangeTexts.Keys.Where(Function(k) k.StartsWith("exch.offered.", StringComparison.Ordinal)).ToList()
        Dim problems As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            For Each key In offeredKeys
                Dim text = ExchangeTexts.T(key, lang)
                If String.IsNullOrWhiteSpace(text) OrElse text = key Then problems.Add(lang & ":" & key)
                If text.ToLowerInvariant().Contains("paranoid") Then problems.Add("jargon:" & lang & ":" & key)
            Next
        Next
        Check("offered:texts-complete", offeredKeys.Count >= 12 AndAlso problems.Count = 0,
              "keys=" & offeredKeys.Count & " problems=" & String.Join(",", problems.Take(6)))
    End Sub

    Private Function BasePorts() As FakeOfferedPorts
        Dim secrets = OfferedPathGuard.ProtectedSecretStoreRoots("C:\Users\alice\AppData\Local", "C:\ProgramData", "C:\Users\alice\AppData\Roaming")
        Dim p As New FakeOfferedPorts()
        p.SecretRoots.AddRange(secrets)
        p.Drives.Add(New OfferedDriveInfo("C:\", "System", DriveType.Fixed))
        p.Drives.Add(New OfferedDriveInfo("D:\", "Data", DriveType.Fixed))
        p.ExistingFolders.Add("C:\")
        p.ExistingFolders.Add("D:\")
        Return p
    End Function

End Module
