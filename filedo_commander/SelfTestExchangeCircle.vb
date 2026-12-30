Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading

' Headless personal-access circle core self-tests (FILEDO-1648): runs via --selftest exchange-circle
' and as part of SelfTestExchange. Uses a deterministic FakeCirclePorts and scratch folders only:
' zero network calls, zero real registry writes, zero visible windows.
Friend Module SelfTestExchangeCircle

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private NotInheritable Class FakeLinkInvite
        Implements IExchangeCircleLinkInvite

        Public Property LinkId As String = "link-fake-1" Implements IExchangeCircleLinkInvite.LinkId
        Public Property LinkText As String = "FMSLINK1:secret-test" Implements IExchangeCircleLinkInvite.LinkText
        Public Property ExpiresAtUnix As Long = 1900000000L Implements IExchangeCircleLinkInvite.ExpiresAtUnix
        Public Disposed As Integer

        Public Function WriteToFile(filePath As String) As Boolean Implements IExchangeCircleLinkInvite.WriteToFile
            Return True
        End Function

        Public Function WaitForJoinAsync(timeoutMs As Integer, Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCircleLinkInvite.WaitForJoinAsync
            Return Task.FromResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Expired, "expired"))
        End Function

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Interlocked.Increment(Disposed)
            Return ValueTask.CompletedTask
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            Interlocked.Increment(Disposed)
        End Sub

        Public Overrides Function ToString() As String
            Return "FakeLinkInvite(disposed=" & Disposed.ToString() & ")"
        End Function
    End Class

    Private NotInheritable Class FakeSasApprover
        Implements IExchangeCircleSasApprover

        Public Disposed As Integer

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Interlocked.Increment(Disposed)
            Return ValueTask.CompletedTask
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            Interlocked.Increment(Disposed)
        End Sub
    End Class

    Private NotInheritable Class FakeSasJoin
        Implements IExchangeCircleSasJoin

        Public Property SessionId As String = "sas-1" Implements IExchangeCircleSasJoin.SessionId
        Public Property SasCode As String = "654321" Implements IExchangeCircleSasJoin.SasCode
        Public Disposed As Integer

        Public Function WaitForSasCodeAsync(timeoutMs As Integer, Optional ct As CancellationToken = Nothing) As Task(Of String) Implements IExchangeCircleSasJoin.WaitForSasCodeAsync
            Return Task.FromResult(SasCode)
        End Function

        Public Function WaitForCompletionAsync(timeoutMs As Integer, Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCircleSasJoin.WaitForCompletionAsync
            Return Task.FromResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Ok))
        End Function

        Public Function AbortAsync(Optional ct As CancellationToken = Nothing) As Task Implements IExchangeCircleSasJoin.AbortAsync
            Return Task.CompletedTask
        End Function

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Interlocked.Increment(Disposed)
            Return ValueTask.CompletedTask
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            Interlocked.Increment(Disposed)
        End Sub

        Public Overrides Function ToString() As String
            Return "FakeSasJoin(disposed=" & Disposed.ToString() & ")"
        End Function
    End Class

    Private NotInheritable Class FakeCirclePorts
        Implements IExchangeCirclePorts

        Public EntryId As String = ""
        Public Owner As Boolean
        Public HeldId As String = ""
        Public Status As ExchangeCircleStatusInfo = ExchangeCircleStatusInfo.Inactive()
        Public AccessMode As ExchangeKitAccessMode = ExchangeKitAccessMode.Personal
        Public Devices As IReadOnlyList(Of ExchangeCircleDeviceInfo) = Array.Empty(Of ExchangeCircleDeviceInfo)()
        Public ThrowOnList As Exception
        Public ThrowOnCreateLink As Exception
        Public ThrowOnStartSasApprover As Exception
        Public ThrowOnStartHandover As Exception
        Public RemoveReplyOverride As ExchangeCircleRotationReply

        Public EnsureCalls As Integer
        Public CreateLinkCalls As Integer
        Public JoinCalls As Integer
        Public SasApproverCalls As Integer
        Public SasJoinCalls As Integer
        Public RemoveCalls As Integer
        Public UndoCalls As Integer
        Public LocalJoinCalls As Integer
        Public HandoverStartCalls As Integer
        Public LastWorkerThreadId As Integer
        Public LastCalledEntryId As String = ""

        Public OnEnsureAsync As Func(Of String, Task(Of ExchangeCircleStatusInfo))
        Public OnListAsync As Func(Of String, Task(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)))

        Public Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.CircleStateChanged

        Public Sub RaiseStateChanged(status As ExchangeCircleStatusInfo)
            RaiseEvent CircleStateChanged(Me, status)
        End Sub

        Public Function CurrentEntryId() As String Implements IExchangeCirclePorts.CurrentEntryId
            Return EntryId
        End Function

        Public Function IsConnectionOwner() As Boolean Implements IExchangeCirclePorts.IsConnectionOwner
            Return Owner
        End Function

        Public Function HeldEntryId() As String Implements IExchangeCirclePorts.HeldEntryId
            Return HeldId
        End Function

        Public Function GetCircleStatus(entryId As String) As ExchangeCircleStatusInfo Implements IExchangeCirclePorts.GetCircleStatus
            Return Status
        End Function

        Public Health As New ExchangeCircleHealthInfo()

        Public Function GetCircleHealthAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements IExchangeCirclePorts.GetCircleHealthAsync
            Return Task.FromResult(Health)
        End Function

        Public Function GetAccessMode(entryId As String) As ExchangeKitAccessMode Implements IExchangeCirclePorts.GetAccessMode
            Return AccessMode
        End Function

        Public Function SetAccessMode(entryId As String, mode As ExchangeKitAccessMode) As Boolean Implements IExchangeCirclePorts.SetAccessMode
            AccessMode = mode
            Return True
        End Function

        Public Async Function ListMyDevicesAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)) Implements IExchangeCirclePorts.ListMyDevicesAsync
            LastWorkerThreadId = Thread.CurrentThread.ManagedThreadId
            LastCalledEntryId = entryId
            If ThrowOnList IsNot Nothing Then Throw ThrowOnList
            If OnListAsync IsNot Nothing Then Return Await OnListAsync(entryId).ConfigureAwait(False)
            Return Devices
        End Function

        Public Async Function EnsureCircleAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.EnsureCircleAsync
            Interlocked.Increment(EnsureCalls)
            LastWorkerThreadId = Thread.CurrentThread.ManagedThreadId
            LastCalledEntryId = entryId
            If OnEnsureAsync IsNot Nothing Then Return Await OnEnsureAsync(entryId).ConfigureAwait(False)
            Return Status
        End Function

        Public Function CreateCircleLinkAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleLinkInvite) Implements IExchangeCirclePorts.CreateCircleLinkAsync
            Interlocked.Increment(CreateLinkCalls)
            LastWorkerThreadId = Thread.CurrentThread.ManagedThreadId
            LastCalledEntryId = entryId
            If ThrowOnCreateLink IsNot Nothing Then Throw ThrowOnCreateLink
            Return Task.FromResult(Of IExchangeCircleLinkInvite)(New FakeLinkInvite())
        End Function

        Public Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                              confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleByLinkAsync
            Interlocked.Increment(JoinCalls)
            LastWorkerThreadId = Thread.CurrentThread.ManagedThreadId
            Return Task.FromResult(New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .EntryId = "new-e", .CircleId = "c1", .Epoch = 1UI})
        End Function

        Public Function StartCircleSasApproverAsync(entryId As String,
                                                    onPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)),
                                                    timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleSasApprover) Implements IExchangeCirclePorts.StartCircleSasApproverAsync
            Interlocked.Increment(SasApproverCalls)
            LastWorkerThreadId = Thread.CurrentThread.ManagedThreadId
            LastCalledEntryId = entryId
            If ThrowOnStartSasApprover IsNot Nothing Then Throw ThrowOnStartSasApprover
            Return Task.FromResult(Of IExchangeCircleSasApprover)(New FakeSasApprover())
        End Function

        Public Function StartCircleSasJoinAsync(entryId As String, approverDeviceId As String, timeoutMs As Integer,
                                                ct As CancellationToken) As Task(Of IExchangeCircleSasJoin) Implements IExchangeCirclePorts.StartCircleSasJoinAsync
            Interlocked.Increment(SasJoinCalls)
            LastWorkerThreadId = Thread.CurrentThread.ManagedThreadId
            LastCalledEntryId = entryId
            Return Task.FromResult(Of IExchangeCircleSasJoin)(New FakeSasJoin())
        End Function

        Public Function RemoveCircleMemberAsync(entryId As String, targetDeviceId As String, timeoutMs As Integer,
                                                ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.RemoveCircleMemberAsync
            Interlocked.Increment(RemoveCalls)
            LastWorkerThreadId = Thread.CurrentThread.ManagedThreadId
            LastCalledEntryId = entryId
            If RemoveReplyOverride IsNot Nothing Then Return Task.FromResult(RemoveReplyOverride)
            Return Task.FromResult(New ExchangeCircleRotationReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .NewEpoch = 2UI, .RecipientCount = 1})
        End Function

        Public Function UndoLocalCircleJoinAsync(entryId As String, timeoutMs As Integer,
                                                 ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.UndoLocalCircleJoinAsync
            Interlocked.Increment(UndoCalls)
            LastWorkerThreadId = Thread.CurrentThread.ManagedThreadId
            LastCalledEntryId = entryId
            Return Task.FromResult(New ExchangeCircleRotationReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .NewEpoch = 2UI, .RecipientCount = 0})
        End Function

        Public Function JoinCircleLocalAsync(deviceName As String, existingEntryId As String, timeoutMs As Integer,
                                             ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleLocalAsync
            Interlocked.Increment(LocalJoinCalls)
            LastWorkerThreadId = Thread.CurrentThread.ManagedThreadId
            LastCalledEntryId = existingEntryId
            Return Task.FromResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.NotRunning, "no-sibling"))
        End Function

        Public Function StartLocalHandoverServerAsync(entryId As String, timeoutMs As Integer,
                                                      ct As CancellationToken) As Task(Of IExchangeLocalHandoverServer) Implements IExchangeCirclePorts.StartLocalHandoverServerAsync
            Interlocked.Increment(HandoverStartCalls)
            LastWorkerThreadId = Thread.CurrentThread.ManagedThreadId
            LastCalledEntryId = entryId
            If ThrowOnStartHandover IsNot Nothing Then Throw ThrowOnStartHandover
            Return Task.FromResult(Of IExchangeLocalHandoverServer)(Nothing)
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
        End Sub
    End Class

    Private Function Dev(id As String, name As String, presence As String, status As ExchangeKitMyDeviceStatus,
                         Optional isLinked As Boolean = False, Optional requiresUpdate As Boolean = False,
                         Optional isThis As Boolean = False) As ExchangeCircleDeviceInfo
        Return New ExchangeCircleDeviceInfo With {
            .DeviceId = id,
            .Name = name,
            .Product = "filedo-windows",
            .Presence = presence,
            .Status = status,
            .IsLinked = isLinked,
            .RequiresUpdate = requiresUpdate,
            .IsThisDevice = isThis
        }
    End Function

    Friend Sub Run(root As String)
        CheckUnlinkedPcCreatesNothing(root)
        CheckSnapshotStatesAndOrdering()
        CheckNoticesSingleCoalescedAndDiff()
        CheckKnownMembersNotAnnounced(root)
        CheckWordsCompleteAndPlaceholders()
        CheckOwnershipGuardAndOffUiThread()
        CheckEntryReplacementAndLateEvent()
        CheckServerWithoutFeatureAndSecretHygiene()
        CheckEarlierOwnRecords(root)
        CheckVector07BehindAndFacadeGuards()
        CheckVector07Handover()
        CheckVector07OlderBuild()
        SelfTestPersonalCommands.Run(root)
    End Sub

    ' FILEDO-1866: only a record whose id this PC kept, listed as an offline Commander record that is not this
    ' device, is this PC's earlier one.
    Private Sub CheckEarlierOwnRecords(root As String)
        Dim mine = New String("a"c, 22)
        Dim joined = New String("b"c, 22)
        Dim driveOnly = New String("c"c, 22)
        Dim running = New String("d"c, 22)
        Dim otherProgram = New String("e"c, 22)
        Dim stranger = New String("f"c, 22)
        Dim store = Path.Combine(root, "earlier-own-records")
        Dim entry = Path.Combine(store, "entries", New String("1"c, 32))
        Directory.CreateDirectory(entry)
        For Each id In {mine, joined, running, otherProgram}
            File.WriteAllText(Path.Combine(entry, "device-key-" & id & ".dat"), "")
        Next
        File.WriteAllText(Path.Combine(entry, "device-key-short.dat"), "")
        File.WriteAllText(Path.Combine(store, CommanderDriveExchange.DeviceIdFileName), driveOnly)

        Dim kept = ExchangeOwnRecords.KeptDeviceIds(store)
        Dim offline = ExchangeKitMyDeviceStatus.UnlinkedAccountDevice
        Dim other = Dev(otherProgram, "MARK", "offline", offline)
        other.Product = "fms-windows"
        Dim listed = {
            Dev(mine, "MARK", "offline", offline),
            Dev(joined, "MARK (FileDO)", "offline", offline),
            Dev(driveOnly, "MARK", "offline", offline),
            Dev(running, "MARK", "online", offline),
            other,
            Dev(stranger, "MARK", "offline", offline)
        }
        Dim picked = ExchangeOwnRecords.Earlier(kept, listed, joined)
        Dim ok = kept.Count = 5 AndAlso picked.SequenceEqual({mine, driveOnly}) AndAlso
                 ExchangeOwnRecords.KeptDeviceIds(Path.Combine(root, "no-such-store")).Count = 0
        Check("circle:earlier-own-records", ok, $"kept={kept.Count} picked={picked.Count}")
    End Sub

    Private Sub CheckUnlinkedPcCreatesNothing(root As String)
        CommanderExchange.PlacesForTest = SelfTestExchange.ScratchPlaces(root)
        CommanderExchange.ResetForTest()
        Dim secretsDir = CommanderExchange.SecretsDirectory()
        Dim defaultPersonal = ExchangeCircle.IsPersonal
        Dim defaultStatus = ExchangeCircle.GetCircleStatus()
        Dim filesCreated = If(Directory.Exists(secretsDir), Directory.GetFiles(secretsDir, "*", SearchOption.AllDirectories).Length, 0)

        Dim fake As New FakeCirclePorts With {
            .EntryId = "e1",
            .Owner = True,
            .HeldId = "e1",
            .Status = ExchangeCircleStatusInfo.Inactive("e1"),
            .Devices = {Dev("d-other", "Old Phone", "online", ExchangeKitMyDeviceStatus.UnlinkedAccountDevice, False)}
        }
        Using facade As New ExchangeCircleFacade(fake)
            Dim isPersonalBefore = facade.IsPersonal
            Dim stBefore = facade.GetCircleStatus()
            Dim read = facade.ListMyDevicesAsync().GetAwaiter().GetResult()
            Dim ok = Not defaultPersonal AndAlso Not defaultStatus.IsActive AndAlso filesCreated = 0 AndAlso
                     Not isPersonalBefore AndAlso Not stBefore.IsActive AndAlso
                     read IsNot Nothing AndAlso Not read.Snapshot.IsPersonal AndAlso read.Snapshot.ShowUpgradeOffer AndAlso
                     read.Snapshot.LinkedMembers.Count = 0 AndAlso read.Snapshot.UnlinkedDevices.Count = 1 AndAlso
                     fake.EnsureCalls = 0 AndAlso fake.CreateLinkCalls = 0 AndAlso fake.JoinCalls = 0 AndAlso
                     fake.RemoveCalls = 0 AndAlso fake.UndoCalls = 0 AndAlso fake.SasApproverCalls = 0 AndAlso fake.SasJoinCalls = 0
            Check("circle:unlinked-pc-creates-nothing", ok,
                  $"defaultPersonal={defaultPersonal} files={filesCreated} snapPersonal={read.Snapshot.IsPersonal} offer={read.Snapshot.ShowUpgradeOffer} ensures={fake.EnsureCalls}")
        End Using
    End Sub

    Private Sub CheckSnapshotStatesAndOrdering()
        Dim active = New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 3UI}
        Dim inactive = ExchangeCircleStatusInfo.Inactive("e1")
        Dim mixed = {
            Dev("d-self", "My PC", "online", ExchangeKitMyDeviceStatus.ThisDevice, True, False, True),
            Dev("d-off", "Alpha", "offline", ExchangeKitMyDeviceStatus.LinkedMember, True),
            Dev("d-on2", "Zed", "online", ExchangeKitMyDeviceStatus.LinkedMember, True),
            Dev("d-on1", "Beta", "online", ExchangeKitMyDeviceStatus.LinkedMember, True),
            Dev("d-unlink", "Unlinked Tablet", "online", ExchangeKitMyDeviceStatus.UnlinkedAccountDevice, False),
            Dev("d-false-link", "Sneaky", "online", ExchangeKitMyDeviceStatus.LinkedMember, False),
            Dev("d-upd", "Old App", "online", ExchangeKitMyDeviceStatus.UpdateNeeded, False, True),
            Dev("d-upd-flag", "Flag App", "offline", ExchangeKitMyDeviceStatus.LinkedMember, True, True),
            Dev("d-key", "Reinstalled", "online", ExchangeKitMyDeviceStatus.KeyChanged, False)
        }
        Dim snap = ExchangeCircle.BuildMyDevicesSnapshot(True, active, mixed, True, False)
        Dim linkedOrder = String.Join(",", snap.LinkedMembers.Select(Function(d) d.Name))
        Dim unlinkedIds = String.Join(",", snap.UnlinkedDevices.Select(Function(d) d.DeviceId))
        Dim updIds = String.Join(",", snap.UpdateNeededDevices.Select(Function(d) d.DeviceId))
        Dim keyIds = String.Join(",", snap.KeyChangedDevices.Select(Function(d) d.DeviceId))
        Dim activeOk = snap.SignedIn AndAlso snap.IsPersonal AndAlso Not snap.ShowUpgradeOffer AndAlso Not snap.ServerLacksCircle AndAlso
                       snap.CircleId = "c1" AndAlso snap.CircleEpoch = 3UI AndAlso
                       snap.ThisDevice IsNot Nothing AndAlso snap.ThisDevice.DeviceId = "d-self" AndAlso
                       linkedOrder = "Beta,Zed,Alpha" AndAlso
                       unlinkedIds = "d-false-link,d-unlink" AndAlso
                       updIds = "d-upd,d-upd-flag" AndAlso
                       keyIds = "d-key" AndAlso
                       Not snap.LinkedMembers.Any(Function(d) d.DeviceId = "d-self" OrElse d.DeviceId = "d-unlink" OrElse d.DeviceId = "d-false-link" OrElse d.DeviceId = "d-upd" OrElse d.DeviceId = "d-upd-flag" OrElse d.DeviceId = "d-key")

        Dim unlinkedSnap = ExchangeCircle.BuildMyDevicesSnapshot(True, inactive, mixed, True, False)
        Dim unlinkedOk = unlinkedSnap.SignedIn AndAlso Not unlinkedSnap.IsPersonal AndAlso unlinkedSnap.ShowUpgradeOffer AndAlso
                         Not unlinkedSnap.ServerLacksCircle AndAlso unlinkedSnap.LinkedMembers.Count = 0

        Dim noFeatureSnap = ExchangeCircle.BuildMyDevicesSnapshot(True, active, mixed, False, False)
        Dim noFeatureOk = noFeatureSnap.SignedIn AndAlso noFeatureSnap.ServerLacksCircle AndAlso
                          Not noFeatureSnap.IsPersonal AndAlso Not noFeatureSnap.ShowUpgradeOffer AndAlso
                          noFeatureSnap.LinkedMembers.Count = 0

        Dim outSnap = ExchangeCircle.BuildMyDevicesSnapshot(False, active, mixed, True, False)
        Dim outOk = Not outSnap.SignedIn AndAlso Not outSnap.IsPersonal AndAlso Not outSnap.ShowUpgradeOffer AndAlso
                    Not outSnap.ServerLacksCircle AndAlso outSnap.LinkedMembers.Count = 0

        Check("circle:snapshot-states-and-ordering", activeOk AndAlso unlinkedOk AndAlso noFeatureOk AndAlso outOk,
              $"active={activeOk} order={linkedOrder} unlinked={unlinkedOk} noFeature={noFeatureOk} out={outOk}")
    End Sub

    ' FILEDO-2059: a program seen before and this computer's own programs are no news; an addition names computers.
    Private Sub CheckKnownMembersNotAnnounced(root As String)
        Dim wasMachine = LinkedDevices.LocalMachineNameForTest
        LinkedDevices.LocalMachineNameForTest = "HW11"
        Try
            Dim member =
                Function(id As String, name As String, product As String) As ExchangeCircleDeviceInfo
                    Dim d = Dev(id, name, "online", ExchangeKitMyDeviceStatus.LinkedMember, True)
                    d.Product = product
                    Return d
                End Function
            Dim share = member("d-share", "SZAMEDIA (FMS Share)", "fms-windows")
            Dim cyr = member("d-cyr", "SZAMEDIA (CyrFlip)", "cyrflip-windows")
            Dim cyrAgain = member("d-cyr-2", "SZAMEDIA (CyrFlip)", "cyrflip-windows")
            Dim cyrSecond = member("d-cyr-3", "SZAMEDIA (CyrFlip)", "cyrflip-windows")
            Dim own = member("d-own", "HW11 (CyrFlip)", "cyrflip-windows")
            Dim mark = member("d-mark", "MARK (FMS Share)", "fms-windows")
            Dim w25 = member("d-w25", "W25 (FMS Share)", "fms-windows")

            Dim file = IO.Path.Combine(root, "circle-known-test.json")
            Dim monitor As New CircleJoinNoticeMonitor()
            monitor.UseMemory(New CircleKnownMembers(file))
            Dim observe =
                Function(members As ExchangeCircleDeviceInfo()) As CircleNoticeDecision
                    Dim status As New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1"}
                    Dim snap = ExchangeCircle.BuildMyDevicesSnapshot(True, status, members, True, False)
                    Return monitor.Observe(New MyDevicesReadResult With {.EntryId = "e1", .Snapshot = snap}, "e1", "en")
                End Function
            Dim quiet = Function(d As CircleNoticeDecision) d.Kind = CircleNoticeChangeKind.NoChange

            Dim first = quiet(observe({share, cyr}))
            Dim back = quiet(observe({share})) AndAlso quiet(observe({share, cyr, own}))

            monitor = New CircleJoinNoticeMonitor()
            monitor.UseMemory(New CircleKnownMembers(file))
            Dim restarted = quiet(observe({share})) AndAlso quiet(observe({share, cyr}))
            Dim replaced = quiet(observe({share, cyrAgain}))

            Dim secondOne = observe({share, cyrAgain, cyrSecond})
            Dim second = secondOne.Notice?.Message = "SZAMEDIA was added to your devices."
            monitor.Dismiss()
            Dim two = observe({share, cyrAgain, cyrSecond, mark, w25})
            Dim named = two.Notice?.Message = "Added to your devices: 2. MARK, W25." AndAlso two.Notice.WordId = "notice-devices-added"

            ' A removed device is forgotten once a list comes without it; a late list that still holds it says nothing.
            monitor.Dismiss()
            monitor.ForgetRemoved("e1", "c1", "d-mark")
            Dim late = quiet(observe({share, cyrAgain, cyrSecond, mark, w25}))
            Dim gone = quiet(observe({share, cyrAgain, cyrSecond, w25}))
            Dim relinked = observe({share, cyrAgain, cyrSecond, mark, w25}).Notice?.Message = "MARK was added to your devices."
            Check("circle:removed-device-announced-again", late AndAlso gone AndAlso relinked, $"late={late} gone={gone} relinked={relinked}")

            ' A member that is behind on the first list is no news when it catches up.
            monitor = New CircleJoinNoticeMonitor()
            Dim behind = Dev("d-mark", "MARK (FMS Share)", "online", ExchangeKitMyDeviceStatus.PendingSecretUpdate, False)
            behind.Product = "fms-windows"
            Dim behindFirst = quiet(observe({share, behind}))
            Dim caughtUp = quiet(observe({share, mark}))
            Dim newOne = observe({share, mark, w25}).Notice?.Message = "W25 was added to your devices."
            Check("circle:behind-member-not-announced", behindFirst AndAlso caughtUp AndAlso newOne, $"first={behindFirst} caught={caughtUp} new={newOne}")

            Check("circle:known-members-not-announced", first AndAlso back AndAlso restarted AndAlso replaced AndAlso second AndAlso named,
                  $"first={first} back={back} restarted={restarted} replaced={replaced} second={secondOne.Notice?.Message} two={two.Notice?.Message}")
        Finally
            LinkedDevices.LocalMachineNameForTest = wasMachine
        End Try
    End Sub

    Private Sub CheckNoticesSingleCoalescedAndDiff()
        Dim none = ExchangeCircle.JoinAddedNotices(Array.Empty(Of ExchangeCircleDeviceInfo)(), "en")
        Dim phone = Dev("dev-phone", "Phone", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)
        Dim tablet = Dev("dev-tab", "Tablet", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)
        Dim oneNotice = ExchangeCircle.JoinAddedNotices({phone}, "en")
        Dim singleDup = ExchangeCircle.JoinAddedNotices({phone, phone}, "en")
        Dim both = ExchangeCircle.JoinAddedNotices({phone, tablet}, "en")
        Dim merged = ExchangeCircle.MergeAddedNotice(oneNotice, {tablet}, "en")
        Dim mergedDup = ExchangeCircle.MergeAddedNotice(oneNotice, {phone}, "en")

        Dim removeOk = SharedPrefs.Languages.All(Function(lang)
                                                     Dim n = ExchangeCircle.JoinAddedNotices({phone}, lang)
                                                     Return n IsNot Nothing AndAlso n.ActionText = PersonalTexts.T("notice-device-added-remove", lang) AndAlso
                                                            n.ActionWordId = "notice-device-added-remove"
                                                 End Function)
        ' Two records, of two computers or of one, open the list instead of removing (REMOTE-CONTROL case W39).
        Dim share = Dev("dev-share", "SZAMEDIA (FMS Share)", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)
        Dim cyr = Dev("dev-cyr", "SZAMEDIA (CyrFlip)", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)
        Dim showOk = SharedPrefs.Languages.All(Function(lang)
                                                   Dim word = PersonalTexts.T("notice-devices-added-show", lang)
                                                   Dim two = ExchangeCircle.JoinAddedNotices({phone, tablet}, lang)
                                                   Dim onePc = ExchangeCircle.JoinAddedNotices({share, cyr}, lang)
                                                   Return two.WordId = "notice-devices-added" AndAlso two.ActionText = word AndAlso
                                                          two.ActionWordId = "notice-devices-added-show" AndAlso
                                                          onePc.WordId = "notice-device-added" AndAlso onePc.ActionText = word AndAlso
                                                          onePc.ActionWordId = "notice-devices-added-show"
                                               End Function)

        Dim snap = ExchangeCircle.BuildMyDevicesSnapshot(True,
                                                         New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True},
                                                         {phone, tablet, Dev("dev-un", "Old", "online", ExchangeKitMyDeviceStatus.UnlinkedAccountDevice, False)},
                                                         True, False)
        Dim initialDiff = ExchangeCircle.DetectAddedLinkedMembers(Nothing, snap)
        Dim addedDiff = ExchangeCircle.DetectAddedLinkedMembers({"dev-phone"}, snap)

        Dim ok = none Is Nothing AndAlso
                 oneNotice IsNot Nothing AndAlso oneNotice.Count = 1 AndAlso Not oneNotice.IsCoalesced AndAlso
                 oneNotice.SingleDeviceId = "dev-phone" AndAlso oneNotice.Message = "Phone was added to your devices." AndAlso
                 singleDup IsNot Nothing AndAlso singleDup.Count = 1 AndAlso Not singleDup.IsCoalesced AndAlso
                 both IsNot Nothing AndAlso both.Count = 2 AndAlso both.IsCoalesced AndAlso
                 both.SingleDeviceId = "" AndAlso both.Message = "Added to your devices: 2. Phone, Tablet." AndAlso
                 merged IsNot Nothing AndAlso merged.Count = 2 AndAlso merged.IsCoalesced AndAlso
                 mergedDup IsNot Nothing AndAlso mergedDup.Count = 1 AndAlso Not mergedDup.IsCoalesced AndAlso
                 removeOk AndAlso showOk AndAlso initialDiff.Count = 0 AndAlso addedDiff.Count = 1 AndAlso addedDiff(0).DeviceId = "dev-tab"
        Check("circle:notices-single-coalesced-and-diff", ok,
              $"single={If(oneNotice?.Message, "null")} both={If(both?.Message, "null")} removeOk={removeOk} showOk={showOk} init={initialDiff.Count} diff={addedDiff.Count}")
    End Sub

    Private Sub CheckWordsCompleteAndPlaceholders()
        Dim missing = PersonalTexts.Missing()
        Dim allKeys = PersonalTexts.Keys.ToList()
        Dim badLookup As New List(Of String)()
        Dim badStyle As New List(Of String)()
        For Each k In allKeys
            For Each lang In SharedPrefs.Languages
                Dim p = PersonalTexts.T(k, lang)
                Dim c = CommanderText.T(k, lang)
                If String.IsNullOrWhiteSpace(p) OrElse p = k OrElse c <> p Then badLookup.Add(lang & ":" & k)
                If p.Contains("...", StringComparison.Ordinal) OrElse p.Contains(ChrW(&H2014)) OrElse p.Contains(ChrW(&H2013)) OrElse
                   p.IndexOf("paranoid", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
                   p.IndexOf("параноид", StringComparison.OrdinalIgnoreCase) >= 0 Then
                    badStyle.Add(lang & ":" & k)
                End If
            Next
        Next

        Dim placeholders As New Dictionary(Of String, String) From {
            {"link-sas-prompt", "{deviceName}"},
            {"link-sas-code", "{code}"},
            {"notice-device-added", "{deviceName}"},
            {"notice-devices-added", "{n}"},
            {"my-devices-remove-title", "{deviceName}"},
            {"my-devices-removed-done", "{deviceName}"},
            {"notice-same-pc-joined", "{program}"},
            {"offered-new-drive-offer", "{drive}"}
        }
        Dim badPlaceholders As New List(Of String)()
        For Each pair In placeholders
            For Each lang In SharedPrefs.Languages
                If Not PersonalTexts.T(pair.Key, lang).Contains(pair.Value, StringComparison.Ordinal) Then
                    badPlaceholders.Add(lang & ":" & pair.Key & ":" & pair.Value)
                End If
            Next
        Next

        Dim spotOk = PersonalTexts.T("my-devices", "en") = "My devices" AndAlso
                     PersonalTexts.T("my-devices", "ru") = "Мои устройства" AndAlso
                     PersonalTexts.T("my-devices", "uk") = "Мої пристрої" AndAlso
                     PersonalTexts.T("my-devices", "de") = "Meine Geräte" AndAlso
                     PersonalTexts.T("my-devices", "fr") = "Mes appareils" AndAlso
                     PersonalTexts.T("access-mode.personal", "en") = "Personal" AndAlso
                     PersonalTexts.T("access-mode.strict", "ru") = "Строгий" AndAlso
                     PersonalTexts.T("offered-screen", "uk") = "Що відкрито моїм пристроям"

        Dim ok = missing.Count = 0 AndAlso allKeys.Count = 47 AndAlso
                 badLookup.Count = 0 AndAlso badStyle.Count = 0 AndAlso
                 badPlaceholders.Count = 0 AndAlso spotOk
        Check("circle:words-complete-and-placeholders", ok,
              $"keys={allKeys.Count} missing={missing.Count} lookup={String.Join(",", badLookup.Take(5))} style={String.Join(",", badStyle.Take(5))} ph={String.Join(",", badPlaceholders.Take(5))} spot={spotOk}")
    End Sub

    Private Sub CheckOwnershipGuardAndOffUiThread()
        Dim dummyInput = ExchangeKitCircleLinkInput.FromText("not-valid-link")
        ' 1. Non-owner while signed in: every mutating call returns NotRunning and never touches the port.
        Dim nonOwner As New FakeCirclePorts With {.EntryId = "e1", .Owner = False, .HeldId = "e1"}
        Using facade As New ExchangeCircleFacade(nonOwner)
            Dim r1 = facade.EnsureCircleAsync().GetAwaiter().GetResult()
            Dim r2 = facade.CreateCircleLinkAsync().GetAwaiter().GetResult()
            Dim r3 = facade.StartCircleSasApproverAsync(Function(p, ct) Task.FromResult(False)).GetAwaiter().GetResult()
            Dim r4 = facade.StartCircleSasJoinAsync("d-1").GetAwaiter().GetResult()
            Dim r5 = facade.RemoveCircleMemberAsync("d-1").GetAwaiter().GetResult()
            Dim r6 = facade.UndoLocalCircleJoinAsync().GetAwaiter().GetResult()
            Dim nonOwnerOk = r1.Outcome = ExchangeKitCircleOutcome.NotRunning AndAlso
                             r2.Outcome = ExchangeKitCircleOutcome.NotRunning AndAlso
                             r3.Outcome = ExchangeKitCircleOutcome.NotRunning AndAlso
                             r4.Outcome = ExchangeKitCircleOutcome.NotRunning AndAlso
                             r5.Outcome = ExchangeKitCircleOutcome.NotRunning AndAlso
                             r6.Outcome = ExchangeKitCircleOutcome.NotRunning AndAlso
                             nonOwner.EnsureCalls = 0 AndAlso nonOwner.CreateLinkCalls = 0 AndAlso
                             nonOwner.SasApproverCalls = 0 AndAlso nonOwner.SasJoinCalls = 0 AndAlso
                             nonOwner.RemoveCalls = 0 AndAlso nonOwner.UndoCalls = 0
            Check("circle:non-owner-blocked", nonOwnerOk,
                  $"outcomes={r1.Outcome},{r2.Outcome},{r3.Outcome},{r4.Outcome},{r5.Outcome},{r6.Outcome}")
        End Using
        dummyInput.Dispose()

        ' 2. Owner runs mutations off a dedicated caller thread.
        Dim owner As New FakeCirclePorts With {
            .EntryId = "e1",
            .Owner = True,
            .HeldId = "e1",
            .Status = New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 1UI}
        }
        Dim callerThreadId = 0
        Dim offThreadOk = False
        Dim linkOk = False
        Using facade As New ExchangeCircleFacade(owner)
            Dim t As New Thread(Sub()
                                    callerThreadId = Thread.CurrentThread.ManagedThreadId
                                    Dim ens = facade.EnsureCircleAsync().GetAwaiter().GetResult()
                                    Dim lnk = facade.CreateCircleLinkAsync().GetAwaiter().GetResult()
                                    offThreadOk = ens.Succeeded AndAlso owner.LastWorkerThreadId <> 0 AndAlso owner.LastWorkerThreadId <> callerThreadId
                                    linkOk = lnk.Succeeded AndAlso lnk.Invite IsNot Nothing
                                    If lnk.Invite IsNot Nothing Then lnk.Invite.Dispose()
                                End Sub)
            t.IsBackground = True
            t.Start()
            t.Join(3000)
        End Using
        Check("circle:owner-runs-off-ui-thread", offThreadOk AndAlso linkOk,
              $"caller={callerThreadId} worker={owner.LastWorkerThreadId} off={offThreadOk} link={linkOk}")
    End Sub

    Private Sub CheckEntryReplacementAndLateEvent()
        Dim gateStarted As New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
        Dim gateRelease As New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
        Dim ports As New FakeCirclePorts With {
            .EntryId = "e1",
            .Owner = True,
            .HeldId = "e1",
            .Status = New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 1UI}
        }
        ports.OnEnsureAsync = Async Function(id)
                                  gateStarted.TrySetResult(True)
                                  Await gateRelease.Task.ConfigureAwait(False)
                                  Return New ExchangeCircleStatusInfo With {.EntryId = id, .IsActive = True, .CircleId = "c1", .Epoch = 1UI}
                              End Function

        Dim seenEvents As New List(Of String)()
        Using facade As New ExchangeCircleFacade(ports)
            AddHandler facade.CircleStateChanged, Sub(s, st) seenEvents.Add(st.EntryId & ":" & st.CircleId)

            ' Queue mutation 2 behind mutation 1, then replace the entry before releasing mutation 1.
            Dim firstTask = facade.EnsureCircleAsync()
            gateStarted.Task.Wait(2000)
            Dim secondTask = facade.RemoveCircleMemberAsync("d-1")
            Thread.Sleep(30)
            ports.EntryId = "e2"
            ports.HeldId = "e2"
            ports.Status = ExchangeCircleStatusInfo.Inactive("e2")
            gateRelease.TrySetResult(True)

            Dim firstRes = firstTask.GetAwaiter().GetResult()
            Dim secondRes = secondTask.GetAwaiter().GetResult()
            Dim queuedOk = firstRes.Outcome = ExchangeKitCircleOutcome.Cancelled AndAlso
                           firstRes.RefusalReason = "entry-changed" AndAlso
                           (secondRes.Outcome = ExchangeKitCircleOutcome.NotRunning OrElse secondRes.Outcome = ExchangeKitCircleOutcome.Cancelled) AndAlso
                           ports.RemoveCalls = 0 AndAlso Not facade.IsPersonal

            ' Late event from previous entry e1 must be dropped; event for e2 must be delivered.
            ports.RaiseStateChanged(New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 1UI})
            Dim afterLateCount = seenEvents.Count
            ports.RaiseStateChanged(New ExchangeCircleStatusInfo With {.EntryId = "e2", .IsActive = True, .CircleId = "c2", .Epoch = 1UI})
            Dim eventsOk = afterLateCount = 0 AndAlso seenEvents.Count = 1 AndAlso seenEvents(0) = "e2:c2"

            ' Stale ListMyDevicesAsync across entry switch must discard previous entry devices.
            Dim listStarted As New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
            Dim listRelease As New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
            ports.EntryId = "e2"
            ports.Status = New ExchangeCircleStatusInfo With {.EntryId = "e2", .IsActive = True, .CircleId = "c2", .Epoch = 1UI}
            ports.OnListAsync = Async Function(id)
                                    listStarted.TrySetResult(True)
                                    Await listRelease.Task.ConfigureAwait(False)
                                    Return {Dev("d-old-acct", "OldAcctDev", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)}
                                End Function
            Dim listTask = facade.ListMyDevicesAsync()
            listStarted.Task.Wait(2000)
            ports.EntryId = "e3"
            ports.HeldId = "e3"
            ports.Status = ExchangeCircleStatusInfo.Inactive("e3")
            listRelease.TrySetResult(True)
            Dim listRes = listTask.GetAwaiter().GetResult()
            Dim staleListOk = listRes.StaleEntry AndAlso listRes.EntryId = "e3" AndAlso listRes.Snapshot.LinkedMembers.Count = 0

            Check("circle:entry-replacement-and-late-event", queuedOk AndAlso eventsOk AndAlso staleListOk,
                  $"queued={queuedOk} first={firstRes.Outcome}/{firstRes.RefusalReason} second={secondRes.Outcome} removes={ports.RemoveCalls} events={eventsOk} ({String.Join(",", seenEvents)}) stale={staleListOk}")
        End Using
    End Sub

    Private Sub CheckServerWithoutFeatureAndSecretHygiene()
        Dim ports As New FakeCirclePorts With {
            .EntryId = "e1",
            .Owner = True,
            .HeldId = "e1",
            .Status = ExchangeCircleStatusInfo.Inactive("e1"),
            .ThrowOnCreateLink = New InvalidOperationException("circle feature is not offered by server")
        }
        Using facade As New ExchangeCircleFacade(ports)
            Dim linkRes = facade.CreateCircleLinkAsync().GetAwaiter().GetResult()
            Dim readRes = facade.ListMyDevicesAsync().GetAwaiter().GetResult()
            Dim prompt As New ExchangeCircleSasPromptInfo With {.SessionId = "s1", .JoinerDeviceId = "d1", .JoinerDeviceName = "Phone", .SasCode = "654321"}
            Dim joinReply As New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Refused, .RefusalReason = "denied"}
            Dim linkResObj As New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.Ok, .Invite = New FakeLinkInvite()}
            Dim noSecrets = Not prompt.ToString().Contains("654321", StringComparison.Ordinal) AndAlso
                            Not linkResObj.ToString().Contains("secret-test", StringComparison.Ordinal) AndAlso
                            Not joinReply.ToString().Contains("secret-test", StringComparison.Ordinal)
            linkResObj.Invite.Dispose()
            Dim ok = linkRes.Outcome = ExchangeKitCircleOutcome.NotOffered AndAlso
                     readRes.Snapshot.ServerLacksCircle AndAlso Not readRes.Snapshot.ShowUpgradeOffer AndAlso
                     noSecrets
            Check("circle:server-without-feature-and-secret-hygiene", ok,
                  $"link={linkRes.Outcome} lacks={readRes.Snapshot.ServerLacksCircle} offer={readRes.Snapshot.ShowUpgradeOffer} noSecrets={noSecrets}")
        End Using
    End Sub

    Private Sub CheckVector07BehindAndFacadeGuards()
        Dim vecOk = True
        Dim vecDetail = "skipped: " & CircleVectors.BehindAndHandoverPath & " is not on this PC"
        If File.Exists(CircleVectors.BehindAndHandoverPath) Then
            Dim cases = 0
            Dim wrong = CircleVectors.RunBehind(File.ReadAllText(CircleVectors.BehindAndHandoverPath), cases)
            vecOk = cases = 6 AndAlso wrong.Count = 0
            vecDetail = cases.ToString() & " cases; " & String.Join("; ", wrong)
        End If

        Dim active = New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 1UI}
        Dim peer = Dev("d-peer", "Phone", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)
        Dim behindHealth As New ExchangeCircleHealthInfo With {.EntryId = "e1", .IsCircleActive = True, .IsBehind = True, .ShowRelinkNote = True, .MayGiveSecret = False, .LocalEpoch = 1UI, .HighestPeerEpoch = 2UI, .VerifiedPeersAtLocalEpoch = 1}
        Dim behindSnap = ExchangeCircle.BuildMyDevicesSnapshot(True, active, {peer}, True, False, behindHealth)
        Dim behindSnapOk = behindSnap.IsBehind AndAlso behindSnap.ShowRelinkNote AndAlso Not behindSnap.MayGiveSecret AndAlso behindSnap.LinkedMembers.Count = 1

        Dim aheadActive = New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 2UI}
        Dim aheadHealth As New ExchangeCircleHealthInfo With {.EntryId = "e1", .IsCircleActive = True, .IsBehind = False, .ShowRelinkNote = False, .MayGiveSecret = True, .LocalEpoch = 2UI, .HighestPeerEpoch = 1UI, .VerifiedPeersAtLocalEpoch = 0}
        Dim aheadSnap = ExchangeCircle.BuildMyDevicesSnapshot(True, aheadActive, Array.Empty(Of ExchangeCircleDeviceInfo)(), True, False, aheadHealth)
        Dim aheadSnapOk = Not aheadSnap.IsBehind AndAlso Not aheadSnap.ShowRelinkNote AndAlso aheadSnap.MayGiveSecret

        Dim ports As New FakeCirclePorts With {
            .EntryId = "e1",
            .Owner = True,
            .HeldId = "e1",
            .Status = active,
            .ThrowOnCreateLink = New InvalidOperationException("circle is behind"),
            .ThrowOnStartSasApprover = New InvalidOperationException("circle is behind"),
            .ThrowOnStartHandover = New InvalidOperationException("circle is behind"),
            .RemoveReplyOverride = New ExchangeCircleRotationReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .NewEpoch = 1UI, .RecipientCount = 0, .Rotated = False}
        }
        Using facade As New ExchangeCircleFacade(ports)
            Dim linkRes = facade.CreateCircleLinkAsync().GetAwaiter().GetResult()
            Dim sasRes = facade.StartCircleSasApproverAsync(Function(p, ct) Task.FromResult(False)).GetAwaiter().GetResult()
            Dim handoverRes = facade.StartLocalHandoverServerAsync().GetAwaiter().GetResult()
            Dim removeRes = facade.RemoveCircleMemberAsync("d-peer").GetAwaiter().GetResult()
            Dim facadeOk = linkRes.Outcome = ExchangeKitCircleOutcome.Refused AndAlso linkRes.RefusalReason = "behind" AndAlso
                           sasRes.Outcome = ExchangeKitCircleOutcome.Refused AndAlso sasRes.RefusalReason = "behind" AndAlso
                           handoverRes.Outcome = ExchangeKitCircleOutcome.Refused AndAlso handoverRes.RefusalReason = "behind" AndAlso
                           removeRes.Succeeded AndAlso Not removeRes.Rotated AndAlso removeRes.RecipientCount = 0 AndAlso removeRes.NewEpoch = 1UI
            Check("circle:vector-07-behind-r50-r52", vecOk AndAlso behindSnapOk AndAlso aheadSnapOk AndAlso facadeOk,
                  vecDetail & $" | behindSnap={behindSnapOk} aheadSnap={aheadSnapOk} facade={facadeOk}")
        End Using
    End Sub

    Private Sub CheckVector07Handover()
        If File.Exists(CircleVectors.BehindAndHandoverPath) AndAlso File.Exists(CircleVectors.TestDevicesPath) Then
            Dim orders = 0
            Dim wrong = CircleVectors.RunHandover(File.ReadAllText(CircleVectors.BehindAndHandoverPath), File.ReadAllText(CircleVectors.TestDevicesPath), orders)
            Check("circle:vector-07-handover-r51", orders = 3 AndAlso wrong.Count = 0,
                  orders.ToString() & " orders; " & String.Join("; ", wrong))
        Else
            Check("circle:vector-07-handover-r51", True, "skipped: vector 07 or 00-test-devices.json is not on this PC")
        End If
    End Sub

    Private Sub CheckVector07OlderBuild()
        Dim vecOk = True
        Dim vecDetail = "skipped: vector 07 or 00-test-devices.json is not on this PC"
        If File.Exists(CircleVectors.BehindAndHandoverPath) AndAlso File.Exists(CircleVectors.TestDevicesPath) Then
            Dim steps = 0
            Dim wrong = CircleVectors.RunOlderBuildEnroll(File.ReadAllText(CircleVectors.BehindAndHandoverPath), File.ReadAllText(CircleVectors.TestDevicesPath), steps)
            vecOk = steps = 3 AndAlso wrong.Count = 0
            vecDetail = steps.ToString() & " steps; " & String.Join("; ", wrong)
        End If
        Dim active = New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 1UI}
        Dim healthy As New ExchangeCircleHealthInfo With {.EntryId = "e1", .IsCircleActive = True, .IsBehind = False, .ShowRelinkNote = False, .MayGiveSecret = True, .LocalEpoch = 1UI}
        Dim oldPeer = Dev("d-old", "Old Build", "online", ExchangeKitMyDeviceStatus.UpdateNeeded, False, True)
        Dim snap = ExchangeCircle.BuildMyDevicesSnapshot(True, active, {oldPeer}, True, False, healthy)
        Dim memOk = snap.UpdateNeededDevices.Count = 1 AndAlso snap.LinkedMembers.Count = 0 AndAlso Not snap.ShowRelinkNote AndAlso Not snap.IsBehind
        Check("circle:vector-07-older-build-r53", vecOk AndAlso memOk, vecDetail & $" | mem={memOk}")
    End Sub

End Module
