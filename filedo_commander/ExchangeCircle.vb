Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Threading

' Personal-access circle facade, pure "My devices" snapshot, and pure notice joiner
' (FILEDO-1648, DEVICE-EXCHANGE 1.43 section 67, REMOTE-CONTROL 0.29 rules 32 to 36,
' WINDOW.md 0.29 sections 3, 4a, 4b, and 6).
'
' Wraps Sza.ExchangeKit 0.10.0 circle calls behind IExchangeCirclePorts (same testability
' pattern as IExchangeCliPorts in ExchangeCli.vb). All calls run off the UI thread; mutating
' calls are serialized and gated on ExchangeConnection.IsOwner and matching active entry id
' (except JoinCircleByLinkAsync while signed out, which enrolls a new account). Late events
' and stale results from a replaced entry are dropped. No secret (link text, circle secret,
' pairing/SAS code) is written to ToString(), logs, settings, or error texts.

Public NotInheritable Class ExchangeCircleStatusInfo
    Public Property EntryId As String = ""
    Public Property IsActive As Boolean
    Public Property CircleId As String = ""
    Public Property Epoch As UInteger
    Public Property RemovedCount As Integer

    Public Shared Function Inactive(Optional entryId As String = "") As ExchangeCircleStatusInfo
        Return New ExchangeCircleStatusInfo With {.EntryId = If(entryId, ""), .IsActive = False}
    End Function

    Public Shared Function FromKit(status As ExchangeKitCircleStatus) As ExchangeCircleStatusInfo
        If status Is Nothing Then Return Inactive()
        Return New ExchangeCircleStatusInfo With {
            .EntryId = If(status.EntryId, ""),
            .IsActive = status.IsActive,
            .CircleId = If(status.CircleId, ""),
            .Epoch = status.Epoch,
            .RemovedCount = status.RemovedCount
        }
    End Function

    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "CircleStatus(active={0}, epoch={1}, removed={2})",
                             IsActive, Epoch, RemovedCount)
    End Function
End Class

' The kit's behind verdict (DEVICE-EXCHANGE 1.57 items JW and JX). Unknown blocks nothing: the kit refreshes
' the directory and refuses by itself on every call that gives something out.
Public NotInheritable Class ExchangeCircleHealthInfo
    Public Property EntryId As String = ""
    Public Property IsCircleActive As Boolean
    Public Property IsBehind As Boolean
    Public Property ShowRelinkNote As Boolean
    Public Property MayGiveSecret As Boolean = True
    Public Property LocalEpoch As UInteger
    Public Property HighestPeerEpoch As UInteger
    Public Property VerifiedPeersAtLocalEpoch As Integer

    Public Shared Function Unknown(Optional entryId As String = "") As ExchangeCircleHealthInfo
        Return New ExchangeCircleHealthInfo With {.EntryId = If(entryId, "")}
    End Function

    Public Shared Function FromKit(health As ExchangeKitCircleHealth) As ExchangeCircleHealthInfo
        If health Is Nothing Then Return Unknown()
        Return New ExchangeCircleHealthInfo With {
            .EntryId = If(health.EntryId, ""),
            .IsCircleActive = health.IsCircleActive,
            .IsBehind = health.IsBehind,
            .ShowRelinkNote = health.ShowRelinkNote,
            .MayGiveSecret = health.MayGiveSecret,
            .LocalEpoch = health.LocalEpoch,
            .HighestPeerEpoch = health.HighestPeerEpoch,
            .VerifiedPeersAtLocalEpoch = health.VerifiedPeersAtLocalEpoch
        }
    End Function

    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "CircleHealth(behind={0}, mayGive={1}, epoch={2}, peerEpoch={3})",
                             IsBehind, MayGiveSecret, LocalEpoch, HighestPeerEpoch)
    End Function
End Class

Public NotInheritable Class ExchangeCircleDeviceInfo
    Public Property DeviceId As String = ""
    Public Property Name As String = ""
    Public Property Product As String = ""
    Public Property Presence As String = ""
    Public Property IsThisDevice As Boolean
    Public Property Status As ExchangeKitMyDeviceStatus
    Public Property IsLinked As Boolean
    Public Property RequiresUpdate As Boolean
    Public Property CanReceiveFiles As Boolean
    Public Property CircleEpoch As UInteger

    Public ReadOnly Property IsOnline As Boolean
        Get
            Return String.Equals(Presence, "online", StringComparison.Ordinal)
        End Get
    End Property

    Public Shared Function FromKit(d As ExchangeKitMyDevice) As ExchangeCircleDeviceInfo
        If d Is Nothing Then Return Nothing
        Return New ExchangeCircleDeviceInfo With {
            .DeviceId = If(d.DeviceId, ""),
            .Name = If(d.Name, ""),
            .Product = If(d.Product, ""),
            .Presence = If(d.Presence, ""),
            .IsThisDevice = d.IsThisDevice,
            .Status = d.Status,
            .IsLinked = d.IsLinked,
            .RequiresUpdate = d.RequiresUpdate OrElse d.InOwnCircleWithoutCapability,
            .CanReceiveFiles = d.CanReceiveFiles,
            .CircleEpoch = d.CircleEpoch
        }
    End Function

    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "CircleDevice(name={0}, status={1}, linked={2}, online={3})",
                             Name, Status, IsLinked, IsOnline)
    End Function
End Class

Public NotInheritable Class ExchangeCircleJoinReply
    Public Property Outcome As ExchangeKitCircleOutcome
    Public Property EntryId As String = ""
    Public Property DeviceId As String = ""
    Public Property CircleId As String = ""
    Public Property Epoch As UInteger
    Public Property RefusalReason As String = ""
    Public Property ReusedExisting As Boolean

    Public ReadOnly Property Succeeded As Boolean
        Get
            Return Outcome = ExchangeKitCircleOutcome.Ok
        End Get
    End Property

    Public Shared Function FromKit(r As ExchangeKitCircleJoinResult) As ExchangeCircleJoinReply
        If r Is Nothing Then Return Failed(ExchangeKitCircleOutcome.Refused, "empty-result")
        Return New ExchangeCircleJoinReply With {
            .Outcome = r.Outcome,
            .EntryId = If(r.EntryId, ""),
            .DeviceId = If(r.DeviceId, ""),
            .CircleId = If(r.CircleId, ""),
            .Epoch = r.Epoch,
            .RefusalReason = If(r.RefusalReason, "")
        }
    End Function

    Public Shared Function Failed(outcome As ExchangeKitCircleOutcome, Optional refusalReason As String = "") As ExchangeCircleJoinReply
        Return New ExchangeCircleJoinReply With {
            .Outcome = outcome,
            .RefusalReason = If(refusalReason, "")
        }
    End Function

    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "CircleJoin(outcome={0}, epoch={1})", Outcome, Epoch)
    End Function
End Class

Public NotInheritable Class ExchangeCircleRotationReply
    Public Property Outcome As ExchangeKitCircleOutcome
    Public Property NewEpoch As UInteger
    Public Property RecipientCount As Integer
    Public Property Rotated As Boolean = True
    Public Property RefusalReason As String = ""

    Public ReadOnly Property Succeeded As Boolean
        Get
            Return Outcome = ExchangeKitCircleOutcome.Ok
        End Get
    End Property

    Public Shared Function FromKit(r As ExchangeKitCircleRotationResult) As ExchangeCircleRotationReply
        If r Is Nothing Then Return Failed(ExchangeKitCircleOutcome.Refused, "empty-result")
        Return New ExchangeCircleRotationReply With {
            .Outcome = r.Outcome,
            .NewEpoch = r.NewEpoch,
            .RecipientCount = r.RecipientCount,
            .Rotated = r.Rotated,
            .RefusalReason = If(r.RefusalReason, "")
        }
    End Function

    Public Shared Function Failed(outcome As ExchangeKitCircleOutcome, Optional refusalReason As String = "") As ExchangeCircleRotationReply
        Return New ExchangeCircleRotationReply With {
            .Outcome = outcome,
            .Rotated = False,
            .RefusalReason = If(refusalReason, "")
        }
    End Function

    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "CircleRotation(outcome={0}, epoch={1}, recipients={2})",
                             Outcome, NewEpoch, RecipientCount)
    End Function
End Class

Public NotInheritable Class ExchangeCircleSasPromptInfo
    Public Property SessionId As String = ""
    Public Property JoinerDeviceId As String = ""
    Public Property JoinerDeviceName As String = ""
    Public Property SasCode As String = ""

    Public Shared Function FromKit(p As ExchangeKitCircleSasPrompt) As ExchangeCircleSasPromptInfo
        If p Is Nothing Then Return Nothing
        Return New ExchangeCircleSasPromptInfo With {
            .SessionId = If(p.SessionId, ""),
            .JoinerDeviceId = If(p.JoinerDeviceId, ""),
            .JoinerDeviceName = If(p.JoinerDeviceName, ""),
            .SasCode = If(p.SasCode, "")
        }
    End Function

    ' Never include SasCode in ToString().
    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "CircleSasPrompt(joiner={0})", JoinerDeviceName)
    End Function
End Class

Public Interface IExchangeCircleLinkInvite
    Inherits IAsyncDisposable, IDisposable

    ReadOnly Property LinkId As String
    ReadOnly Property LinkText As String
    ReadOnly Property ExpiresAtUnix As Long
    Function WriteToFile(filePath As String) As Boolean
    Function WaitForJoinAsync(timeoutMs As Integer, Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleJoinReply)
End Interface

Public Interface IExchangeCircleSasApprover
    Inherits IAsyncDisposable, IDisposable
End Interface

Public Interface IExchangeCircleSasJoin
    Inherits IAsyncDisposable, IDisposable

    ReadOnly Property SessionId As String
    ReadOnly Property SasCode As String
    Function WaitForSasCodeAsync(timeoutMs As Integer, Optional ct As CancellationToken = Nothing) As Task(Of String)
    Function WaitForCompletionAsync(timeoutMs As Integer, Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleJoinReply)
    Function AbortAsync(Optional ct As CancellationToken = Nothing) As Task
End Interface

Public Interface IExchangeLocalHandoverServer
    Inherits IAsyncDisposable, IDisposable
End Interface

Public NotInheritable Class ExchangeLocalHandoverServerResult
    Public Property Outcome As ExchangeKitCircleOutcome
    Public Property Server As IExchangeLocalHandoverServer
    Public Property RefusalReason As String = ""

    Public ReadOnly Property Succeeded As Boolean
        Get
            Return Outcome = ExchangeKitCircleOutcome.Ok AndAlso Server IsNot Nothing
        End Get
    End Property

    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "LocalHandoverServer(outcome={0}, active={1})",
                             Outcome, Server IsNot Nothing)
    End Function
End Class

Public NotInheritable Class ExchangeCircleEnsureResult
    Public Property Outcome As ExchangeKitCircleOutcome
    Public Property Status As ExchangeCircleStatusInfo = ExchangeCircleStatusInfo.Inactive()
    Public Property RefusalReason As String = ""

    Public ReadOnly Property Succeeded As Boolean
        Get
            Return Outcome = ExchangeKitCircleOutcome.Ok AndAlso Status IsNot Nothing AndAlso Status.IsActive
        End Get
    End Property

    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "CircleEnsure(outcome={0}, active={1})",
                             Outcome, Status IsNot Nothing AndAlso Status.IsActive)
    End Function
End Class

Public NotInheritable Class ExchangeCircleLinkInviteResult
    Public Property Outcome As ExchangeKitCircleOutcome
    Public Property Invite As IExchangeCircleLinkInvite
    Public Property RefusalReason As String = ""

    Public ReadOnly Property Succeeded As Boolean
        Get
            Return Outcome = ExchangeKitCircleOutcome.Ok AndAlso Invite IsNot Nothing
        End Get
    End Property

    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "CircleLinkInvite(outcome={0}, hasInvite={1})",
                             Outcome, Invite IsNot Nothing)
    End Function
End Class

Public NotInheritable Class ExchangeCircleSasApproverResult
    Public Property Outcome As ExchangeKitCircleOutcome
    Public Property Handle As IExchangeCircleSasApprover
    Public Property RefusalReason As String = ""

    Public ReadOnly Property Succeeded As Boolean
        Get
            Return Outcome = ExchangeKitCircleOutcome.Ok AndAlso Handle IsNot Nothing
        End Get
    End Property

    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "CircleSasApprover(outcome={0}, hasHandle={1})",
                             Outcome, Handle IsNot Nothing)
    End Function
End Class

Public NotInheritable Class ExchangeCircleSasJoinResult
    Public Property Outcome As ExchangeKitCircleOutcome
    Public Property Handle As IExchangeCircleSasJoin
    Public Property RefusalReason As String = ""

    Public ReadOnly Property Succeeded As Boolean
        Get
            Return Outcome = ExchangeKitCircleOutcome.Ok AndAlso Handle IsNot Nothing
        End Get
    End Property

    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "CircleSasJoin(outcome={0}, hasHandle={1})",
                             Outcome, Handle IsNot Nothing)
    End Function
End Class

Public NotInheritable Class MyDevicesSnapshot
    Public Property SignedIn As Boolean
    Public Property IsPersonal As Boolean
    Public Property CircleId As String = ""
    Public Property CircleEpoch As UInteger
    Public Property ServerLacksCircle As Boolean
    Public Property Unreachable As Boolean
    Public Property ShowUpgradeOffer As Boolean
    Public Property IsBehind As Boolean
    Public Property ShowRelinkNote As Boolean
    Public Property MayGiveSecret As Boolean = True
    Public Property ThisDevice As ExchangeCircleDeviceInfo
    Public Property LinkedMembers As IReadOnlyList(Of ExchangeCircleDeviceInfo) = Array.Empty(Of ExchangeCircleDeviceInfo)()
    Public Property UnlinkedDevices As IReadOnlyList(Of ExchangeCircleDeviceInfo) = Array.Empty(Of ExchangeCircleDeviceInfo)()
    Public Property UpdateNeededDevices As IReadOnlyList(Of ExchangeCircleDeviceInfo) = Array.Empty(Of ExchangeCircleDeviceInfo)()
    Public Property KeyChangedDevices As IReadOnlyList(Of ExchangeCircleDeviceInfo) = Array.Empty(Of ExchangeCircleDeviceInfo)()

    Public ReadOnly Property HasLinkedMembers As Boolean
        Get
            Return LinkedMembers IsNot Nothing AndAlso LinkedMembers.Count > 0
        End Get
    End Property

    Public ReadOnly Property IsEmpty As Boolean
        Get
            Return (LinkedMembers Is Nothing OrElse LinkedMembers.Count = 0) AndAlso
                   (UnlinkedDevices Is Nothing OrElse UnlinkedDevices.Count = 0) AndAlso
                   (UpdateNeededDevices Is Nothing OrElse UpdateNeededDevices.Count = 0) AndAlso
                   (KeyChangedDevices Is Nothing OrElse KeyChangedDevices.Count = 0)
        End Get
    End Property
End Class

Public NotInheritable Class MyDevicesReadResult
    Public Property Snapshot As MyDevicesSnapshot = New MyDevicesSnapshot()
    Public Property EntryId As String = ""
    Public Property StaleEntry As Boolean
    Public Property AsksAgain As ExchangeKitSignInRequiredReason?
End Class

Public NotInheritable Class CircleAddedNotice
    Public Property Devices As IReadOnlyList(Of ExchangeCircleDeviceInfo) = Array.Empty(Of ExchangeCircleDeviceInfo)()
    Public Property Message As String = ""
    ' The button follows the number of device records, not of computers (REMOTE-CONTROL 0.42, WINDOW.md section 4a):
    ' one record is removed, two or more open "My devices".
    Public Property ActionText As String = ""
    Public Property ActionWordId As String = "notice-device-added-remove"
    Public Property SingleDeviceId As String = ""
    ' The catalog word the message is made of.
    Public Property WordId As String = "notice-device-added"

    Public ReadOnly Property Count As Integer
        Get
            Return If(Devices Is Nothing, 0, Devices.Count)
        End Get
    End Property

    Public ReadOnly Property IsCoalesced As Boolean
        Get
            Return Count > 1
        End Get
    End Property
End Class

Friend NotInheritable Class BrokerSignInRequiredException
    Inherits Exception

    Public ReadOnly Property Reason As ExchangeKitSignInRequiredReason

    Public Sub New(reason As ExchangeKitSignInRequiredReason)
        MyBase.New(reason.ToString())
        Me.Reason = reason
    End Sub
End Class

Public Interface IExchangeCirclePorts
    Inherits IDisposable

    Function CurrentEntryId() As String
    Function IsConnectionOwner() As Boolean
    Function HeldEntryId() As String
    Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo)

    Function GetCircleStatus(entryId As String) As ExchangeCircleStatusInfo
    Function GetCircleHealthAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo)
    Function GetAccessMode(entryId As String) As ExchangeKitAccessMode
    Function SetAccessMode(entryId As String, mode As ExchangeKitAccessMode) As Boolean
    Function ListMyDevicesAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IReadOnlyList(Of ExchangeCircleDeviceInfo))
    Function EnsureCircleAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleStatusInfo)
    Function CreateCircleLinkAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleLinkInvite)
    Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                   confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply)
    Function StartCircleSasApproverAsync(entryId As String,
                                         onPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)),
                                         timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleSasApprover)
    Function StartCircleSasJoinAsync(entryId As String, approverDeviceId As String, timeoutMs As Integer,
                                     ct As CancellationToken) As Task(Of IExchangeCircleSasJoin)
    Function RemoveCircleMemberAsync(entryId As String, targetDeviceId As String, timeoutMs As Integer,
                                     ct As CancellationToken) As Task(Of ExchangeCircleRotationReply)
    Function UndoLocalCircleJoinAsync(entryId As String, timeoutMs As Integer,
                                      ct As CancellationToken) As Task(Of ExchangeCircleRotationReply)
    Function JoinCircleLocalAsync(deviceName As String, existingEntryId As String, timeoutMs As Integer,
                                  ct As CancellationToken) As Task(Of ExchangeCircleJoinReply)
    Function StartLocalHandoverServerAsync(entryId As String, timeoutMs As Integer,
                                           ct As CancellationToken) As Task(Of IExchangeLocalHandoverServer)
End Interface

' Optional companion interface exposing the current entry's device id and server so concurrent
' enrollment callers can reuse an already-completed enrollment and reject server mismatches (FILEDO-1903).
Public Interface IExchangeCircleEntryDetails
    Function CurrentDeviceId() As String
    Function CurrentEntryServer() As String
End Interface

Public NotInheritable Class ExchangeCircleFacade
    Implements IDisposable

    Public Const DefaultTimeoutMs As Integer = 15000
    Private Const CircleNotOfferedMarker As String = "circle feature is not offered"
    Private Const CircleBehindMarker As String = "circle is behind"

    Private ReadOnly _ports As IExchangeCirclePorts
    Private ReadOnly _enrollLock As IExchangeEnrollLock
    Private ReadOnly _mutationGate As New SemaphoreSlim(1, 1)
    Private ReadOnly _stateGate As New Object()

    Private _disposed As Boolean
    Private _lastEntryId As String = ""
    Private _lastStatus As ExchangeCircleStatusInfo = ExchangeCircleStatusInfo.Inactive()
    Private _serverLacksCircleForEntry As String = ""

    Public Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo)
    Public Event AccessModeChanged As EventHandler(Of ExchangeKitAccessMode)

    Public Sub New(ports As IExchangeCirclePorts, Optional enrollLock As IExchangeEnrollLock = Nothing)
        If ports Is Nothing Then Throw New ArgumentNullException(NameOf(ports))
        _ports = ports
        _enrollLock = If(enrollLock, New InProcessExchangeEnrollLock())
        AddHandler _ports.CircleStateChanged, AddressOf OnPortCircleStateChanged
    End Sub

    Private Shared Function NormalizeEntryId(entryId As String) As String
        Return If(entryId, "").Trim()
    End Function

    Private Shared Function EffectiveTimeout(timeoutMs As Integer) As Integer
        Return If(timeoutMs > 0, timeoutMs, DefaultTimeoutMs)
    End Function

    Private Shared Function IsNotOfferedError(ex As InvalidOperationException) As Boolean
        Return ex IsNot Nothing AndAlso
               If(ex.Message, "").IndexOf(CircleNotOfferedMarker, StringComparison.OrdinalIgnoreCase) >= 0
    End Function

    Private Shared Function IsBehindError(ex As InvalidOperationException) As Boolean
        Return ex IsNot Nothing AndAlso
               If(ex.Message, "").IndexOf(CircleBehindMarker, StringComparison.OrdinalIgnoreCase) >= 0
    End Function

    Private Function IsDisposed() As Boolean
        SyncLock _stateGate
            Return _disposed
        End SyncLock
    End Function

    Private Function CurrentDeviceId() As String
        Dim details = TryCast(_ports, IExchangeCircleEntryDetails)
        If details Is Nothing Then Return ""
        Return If(details.CurrentDeviceId(), "").Trim()
    End Function

    Private Function CurrentEntryServer() As String
        Dim details = TryCast(_ports, IExchangeCircleEntryDetails)
        If details Is Nothing Then Return ""
        Return If(details.CurrentEntryServer(), "").Trim()
    End Function

    Private Function MatchesLinkServer(input As ExchangeKitCircleLinkInput) As Boolean
        Dim cur = CurrentEntryServer()
        Dim want = If(input?.Endpoint, "").Trim()
        If cur.Length = 0 OrElse want.Length = 0 Then Return True
        Return String.Equals(cur, want, StringComparison.OrdinalIgnoreCase)
    End Function

    Private Function BuildReusedJoinReply(entryId As String, status As ExchangeCircleStatusInfo) As ExchangeCircleJoinReply
        Return New ExchangeCircleJoinReply With {
            .Outcome = ExchangeKitCircleOutcome.Ok,
            .EntryId = entryId,
            .DeviceId = CurrentDeviceId(),
            .CircleId = If(status?.CircleId, ""),
            .Epoch = If(status Is Nothing, 0UI, status.Epoch),
            .ReusedExisting = True
        }
    End Function

    Private Function CanMutateEntry(entryId As String) As Boolean
        If entryId.Length = 0 OrElse IsDisposed() Then Return False
        If Not _ports.IsConnectionOwner() Then Return False
        If Not String.Equals(NormalizeEntryId(_ports.CurrentEntryId()), entryId, StringComparison.Ordinal) Then Return False
        Dim held = NormalizeEntryId(_ports.HeldEntryId())
        Return held.Length = 0 OrElse String.Equals(held, entryId, StringComparison.Ordinal)
    End Function

    Private Function EntryMismatchReason(entryId As String) As String
        If IsDisposed() Then Return "disposed"
        If Not String.Equals(NormalizeEntryId(_ports.CurrentEntryId()), entryId, StringComparison.Ordinal) Then Return "entry-changed"
        Return "not-connection-owner"
    End Function

    Private Sub MarkServerLacksCircle(entryId As String)
        SyncLock _stateGate
            _serverLacksCircleForEntry = entryId
        End SyncLock
    End Sub

    Private Sub ClearServerLacksCircle(entryId As String)
        SyncLock _stateGate
            If String.Equals(_serverLacksCircleForEntry, entryId, StringComparison.Ordinal) Then
                _serverLacksCircleForEntry = ""
            End If
        End SyncLock
    End Sub

    Private Function ServerLacksCircleFor(entryId As String) As Boolean
        SyncLock _stateGate
            Return entryId.Length > 0 AndAlso String.Equals(_serverLacksCircleForEntry, entryId, StringComparison.Ordinal)
        End SyncLock
    End Function

    Private Sub RecordStatusIfCurrent(entryId As String, status As ExchangeCircleStatusInfo)
        If status Is Nothing Then Return
        SyncLock _stateGate
            If _disposed Then Return
            If Not String.Equals(NormalizeEntryId(_ports.CurrentEntryId()), entryId, StringComparison.Ordinal) Then Return
            _lastEntryId = entryId
            _lastStatus = status
            If status.IsActive AndAlso String.Equals(_serverLacksCircleForEntry, entryId, StringComparison.Ordinal) Then
                _serverLacksCircleForEntry = ""
            End If
        End SyncLock
    End Sub

    Private Function GetCircleStatusFor(entryId As String) As ExchangeCircleStatusInfo
        If entryId.Length = 0 OrElse IsDisposed() Then Return ExchangeCircleStatusInfo.Inactive()
        Try
            Dim raw = _ports.GetCircleStatus(entryId)
            If raw Is Nothing Then Return ExchangeCircleStatusInfo.Inactive(entryId)
            Dim statusEntryId = NormalizeEntryId(raw.EntryId)
            If statusEntryId.Length > 0 AndAlso Not String.Equals(statusEntryId, entryId, StringComparison.Ordinal) Then
                Return ExchangeCircleStatusInfo.Inactive(entryId)
            End If
            Return New ExchangeCircleStatusInfo With {
                .EntryId = entryId,
                .IsActive = raw.IsActive,
                .CircleId = If(raw.CircleId, ""),
                .Epoch = raw.Epoch,
                .RemovedCount = raw.RemovedCount
            }
        Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse
                                   TypeOf ex Is Security.SecurityException OrElse
                                   TypeOf ex Is InvalidOperationException
            Return ExchangeCircleStatusInfo.Inactive(entryId)
        End Try
    End Function

    Private Sub ReleaseGate()
        Try
            _mutationGate.Release()
        Catch ex As ObjectDisposedException
        End Try
    End Sub

    Private Async Function AcquireGateAsync(ct As CancellationToken) As Task(Of Boolean)
        If IsDisposed() Then Return False
        Try
            Await _mutationGate.WaitAsync(ct).ConfigureAwait(False)
            If IsDisposed() Then
                ReleaseGate()
                Return False
            End If
            Return True
        Catch ex As ObjectDisposedException
            Return False
        End Try
    End Function

    Private Shared Async Function SafeDisposeAsync(item As IAsyncDisposable) As Task
        If item Is Nothing Then Return
        Try
            Await item.DisposeAsync().ConfigureAwait(False)
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
        End Try
    End Function

    ' Pure read: returns the circle status for the currently signed-in entry. Never creates a circle.
    Public Function GetCircleStatus() As ExchangeCircleStatusInfo
        Dim entryId = NormalizeEntryId(_ports.CurrentEntryId())
        Return GetCircleStatusFor(entryId)
    End Function

    ' Pure read of the kit's behind verdict; asks the kit only for an active circle. A read that fails answers Unknown.
    Public Function GetCircleHealthAsync(Optional timeoutMs As Integer = DefaultTimeoutMs,
                                         Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleHealthInfo)
        Dim effective = EffectiveTimeout(timeoutMs)
        Return Task.Run(Async Function() As Task(Of ExchangeCircleHealthInfo)
                            Dim entryId = NormalizeEntryId(_ports.CurrentEntryId())
                            If Not GetCircleStatusFor(entryId).IsActive Then Return ExchangeCircleHealthInfo.Unknown(entryId)
                            Try
                                Dim health = Await _ports.GetCircleHealthAsync(entryId, effective, ct).ConfigureAwait(False)
                                If health Is Nothing OrElse
                                   Not String.Equals(NormalizeEntryId(_ports.CurrentEntryId()), entryId, StringComparison.Ordinal) Then
                                    Return ExchangeCircleHealthInfo.Unknown(entryId)
                                End If
                                Return health
                            Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse
                                                       TypeOf ex Is ExchangeKitSignInRequiredException OrElse
                                                       TypeOf ex Is BrokerSignInRequiredException OrElse
                                                       TypeOf ex Is Net.Sockets.SocketException OrElse
                                                       TypeOf ex Is TimeoutException OrElse
                                                       TypeOf ex Is OperationCanceledException OrElse
                                                       TypeOf ex Is InvalidOperationException OrElse
                                                       TypeOf ex Is ArgumentException
                                Return ExchangeCircleHealthInfo.Unknown(entryId)
                            End Try
                        End Function)
    End Function

    ' Pure read: true only while the kit reports an active circle for the signed-in entry.
    Public ReadOnly Property IsPersonal As Boolean
        Get
            Dim st = GetCircleStatus()
            Return st IsNot Nothing AndAlso st.IsActive AndAlso st.EntryId.Length > 0
        End Get
    End Property

    ' Pure read: the host-set access mode for the signed-in entry (Strict when unlinked or unset).
    Public Function GetAccessMode() As ExchangeKitAccessMode
        Dim entryId = NormalizeEntryId(_ports.CurrentEntryId())
        If entryId.Length = 0 OrElse IsDisposed() Then Return ExchangeKitAccessMode.Strict
        If Not GetCircleStatusFor(entryId).IsActive Then Return ExchangeKitAccessMode.Strict
        Try
            Return _ports.GetAccessMode(entryId)
        Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse
                                   TypeOf ex Is IOException OrElse
                                   TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is Security.SecurityException OrElse
                                   TypeOf ex Is InvalidOperationException
            Return ExchangeKitAccessMode.Strict
        End Try
    End Function

    ' Writes the local-only access mode for the signed-in linked entry without requiring connection ownership.
    Public Function SetAccessMode(mode As ExchangeKitAccessMode) As Boolean
        Dim entryId = NormalizeEntryId(_ports.CurrentEntryId())
        If entryId.Length = 0 OrElse IsDisposed() Then Return False
        If Not GetCircleStatusFor(entryId).IsActive Then Return False
        Dim saved = False
        Try
            saved = _ports.SetAccessMode(entryId, mode)
        Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse
                                   TypeOf ex Is IOException OrElse
                                   TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is Security.SecurityException OrElse
                                   TypeOf ex Is InvalidOperationException
            Return False
        End Try
        If Not saved Then Return False
        Try
            RaiseEvent AccessModeChanged(Me, mode)
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
        End Try
        Return True
    End Function

    ' Reads devices off the UI thread and projects them into MyDevicesSnapshot.
    ' Drops the result if the active entry changed while the call was in flight.
    Public Function ListMyDevicesAsync(Optional timeoutMs As Integer = DefaultTimeoutMs,
                                       Optional ct As CancellationToken = Nothing) As Task(Of MyDevicesReadResult)
        Dim effective = EffectiveTimeout(timeoutMs)
        Return Task.Run(Async Function() As Task(Of MyDevicesReadResult)
                            Dim entryId = NormalizeEntryId(_ports.CurrentEntryId())
                            If entryId.Length = 0 OrElse IsDisposed() Then
                                Return New MyDevicesReadResult With {
                                    .EntryId = "",
                                    .Snapshot = ExchangeCircle.BuildMyDevicesSnapshot(False, Nothing, Nothing, True, False)
                                }
                            End If

                            Dim devices As IReadOnlyList(Of ExchangeCircleDeviceInfo) = Nothing
                            Dim unreachable = False
                            Dim serverSupports = Not ServerLacksCircleFor(entryId)
                            Dim asksAgain As ExchangeKitSignInRequiredReason? = Nothing
                            Try
                                devices = Await _ports.ListMyDevicesAsync(entryId, effective, ct).ConfigureAwait(False)
                            Catch ex As ExchangeKitSignInRequiredException
                                asksAgain = ex.Reason
                            Catch ex As BrokerSignInRequiredException
                                asksAgain = ex.Reason
                            Catch ex As InvalidOperationException When IsNotOfferedError(ex)
                                serverSupports = False
                                MarkServerLacksCircle(entryId)
                            Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse
                                                       TypeOf ex Is Net.Sockets.SocketException OrElse
                                                       TypeOf ex Is TimeoutException OrElse
                                                       TypeOf ex Is OperationCanceledException OrElse
                                                       TypeOf ex Is InvalidOperationException OrElse
                                                       TypeOf ex Is ArgumentException
                                unreachable = True
                            End Try

                            Dim afterEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                            If Not String.Equals(afterEntryId, entryId, StringComparison.Ordinal) Then
                                Return New MyDevicesReadResult With {
                                    .EntryId = afterEntryId,
                                    .StaleEntry = True,
                                    .Snapshot = ExchangeCircle.BuildMyDevicesSnapshot(afterEntryId.Length > 0, Nothing, Nothing, Not ServerLacksCircleFor(afterEntryId), False)
                                }
                            End If

                            If asksAgain.HasValue Then
                                Return New MyDevicesReadResult With {
                                    .EntryId = entryId,
                                    .AsksAgain = asksAgain,
                                    .Snapshot = ExchangeCircle.BuildMyDevicesSnapshot(False, Nothing, Nothing, serverSupports, False)
                                }
                            End If

                            Dim status = GetCircleStatusFor(entryId)
                            If status.IsActive Then
                                serverSupports = True
                                ClearServerLacksCircle(entryId)
                            End If
                            RecordStatusIfCurrent(entryId, status)
                            Dim health As ExchangeCircleHealthInfo = Nothing
                            If status.IsActive AndAlso Not unreachable Then
                                Try
                                    health = Await _ports.GetCircleHealthAsync(entryId, effective, ct).ConfigureAwait(False)
                                Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse
                                                           TypeOf ex Is ExchangeKitSignInRequiredException OrElse
                                                           TypeOf ex Is BrokerSignInRequiredException OrElse
                                                           TypeOf ex Is Net.Sockets.SocketException OrElse
                                                           TypeOf ex Is TimeoutException OrElse
                                                           TypeOf ex Is OperationCanceledException OrElse
                                                           TypeOf ex Is InvalidOperationException OrElse
                                                           TypeOf ex Is ArgumentException
                                    health = Nothing
                                End Try
                                Dim afterHealthEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                                If Not String.Equals(afterHealthEntryId, entryId, StringComparison.Ordinal) Then
                                    Return New MyDevicesReadResult With {
                                        .EntryId = afterHealthEntryId,
                                        .StaleEntry = True,
                                        .Snapshot = ExchangeCircle.BuildMyDevicesSnapshot(afterHealthEntryId.Length > 0, Nothing, Nothing, Not ServerLacksCircleFor(afterHealthEntryId), False)
                                    }
                                End If
                                If health IsNot Nothing Then
                                    Dim healthEntryId = NormalizeEntryId(health.EntryId)
                                    If healthEntryId.Length > 0 AndAlso Not String.Equals(healthEntryId, entryId, StringComparison.Ordinal) Then
                                        health = Nothing
                                    End If
                                End If
                            End If
                            Return New MyDevicesReadResult With {
                                .EntryId = entryId,
                                .Snapshot = ExchangeCircle.BuildMyDevicesSnapshot(True, status, devices, serverSupports, unreachable, health)
                            }
                        End Function)
    End Function

    Public Function EnsureCircleAsync(Optional timeoutMs As Integer = DefaultTimeoutMs,
                                      Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleEnsureResult)
        Dim effective = EffectiveTimeout(timeoutMs)
        Return Task.Run(Async Function() As Task(Of ExchangeCircleEnsureResult)
                            Dim entryId = NormalizeEntryId(_ports.CurrentEntryId())
                            If Not CanMutateEntry(entryId) Then
                                Return New ExchangeCircleEnsureResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = EntryMismatchReason(entryId)}
                            End If
                            Dim acquired = False
                            Try
                                acquired = Await AcquireGateAsync(ct).ConfigureAwait(False)
                                If Not acquired Then Return New ExchangeCircleEnsureResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = "disposed"}
                                If Not CanMutateEntry(entryId) Then
                                    Return New ExchangeCircleEnsureResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = EntryMismatchReason(entryId)}
                                End If
                                Dim status = Await _ports.EnsureCircleAsync(entryId, effective, ct).ConfigureAwait(False)
                                Dim afterEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                                If Not String.Equals(afterEntryId, entryId, StringComparison.Ordinal) Then
                                    Return New ExchangeCircleEnsureResult With {.Outcome = ExchangeKitCircleOutcome.Cancelled, .RefusalReason = "entry-changed"}
                                End If
                                If status Is Nothing OrElse Not status.IsActive Then
                                    Return New ExchangeCircleEnsureResult With {.Outcome = ExchangeKitCircleOutcome.NoCircleState, .Status = If(status, ExchangeCircleStatusInfo.Inactive(entryId)), .RefusalReason = "inactive"}
                                End If
                                ClearServerLacksCircle(entryId)
                                RecordStatusIfCurrent(entryId, status)
                                Return New ExchangeCircleEnsureResult With {.Outcome = ExchangeKitCircleOutcome.Ok, .Status = status}
                            Catch ex As InvalidOperationException When IsNotOfferedError(ex)
                                MarkServerLacksCircle(entryId)
                                Return New ExchangeCircleEnsureResult With {.Outcome = ExchangeKitCircleOutcome.NotOffered, .RefusalReason = "circle-not-offered"}
                            Catch ex As OperationCanceledException
                                Return New ExchangeCircleEnsureResult With {.Outcome = ExchangeKitCircleOutcome.Cancelled, .RefusalReason = "cancelled"}
                            Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is TimeoutException
                                Return New ExchangeCircleEnsureResult With {.Outcome = ExchangeKitCircleOutcome.Offline, .RefusalReason = "offline"}
                            Catch ex As InvalidOperationException
                                Return New ExchangeCircleEnsureResult With {.Outcome = ExchangeKitCircleOutcome.Refused, .RefusalReason = "operation-failed"}
                            Finally
                                If acquired Then ReleaseGate()
                            End Try
                        End Function)
    End Function

    Public Function CreateCircleLinkAsync(Optional timeoutMs As Integer = DefaultTimeoutMs,
                                          Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleLinkInviteResult)
        Dim effective = EffectiveTimeout(timeoutMs)
        Return Task.Run(Async Function() As Task(Of ExchangeCircleLinkInviteResult)
                            Dim entryId = NormalizeEntryId(_ports.CurrentEntryId())
                            If Not CanMutateEntry(entryId) Then
                                Return New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = EntryMismatchReason(entryId)}
                            End If
                            Dim acquired = False
                            Try
                                acquired = Await AcquireGateAsync(ct).ConfigureAwait(False)
                                If Not acquired Then Return New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = "disposed"}
                                If Not CanMutateEntry(entryId) Then
                                    Return New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = EntryMismatchReason(entryId)}
                                End If
                                Dim invite = Await _ports.CreateCircleLinkAsync(entryId, effective, ct).ConfigureAwait(False)
                                Dim afterEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                                If Not String.Equals(afterEntryId, entryId, StringComparison.Ordinal) Then
                                    Await SafeDisposeAsync(invite).ConfigureAwait(False)
                                    Return New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.Cancelled, .RefusalReason = "entry-changed"}
                                End If
                                If invite Is Nothing Then
                                    Return New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.Refused, .RefusalReason = "no-invite"}
                                End If
                                ClearServerLacksCircle(entryId)
                                Return New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.Ok, .Invite = invite}
                            Catch ex As InvalidOperationException When IsNotOfferedError(ex)
                                MarkServerLacksCircle(entryId)
                                Return New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.NotOffered, .RefusalReason = "circle-not-offered"}
                            Catch ex As InvalidOperationException When IsBehindError(ex)
                                Return New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.Refused, .RefusalReason = "behind"}
                            Catch ex As OperationCanceledException
                                Return New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.Cancelled, .RefusalReason = "cancelled"}
                            Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is TimeoutException
                                Return New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.Offline, .RefusalReason = "offline"}
                            Catch ex As InvalidOperationException
                                Return New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.Refused, .RefusalReason = "operation-failed"}
                            Finally
                                If acquired Then ReleaseGate()
                            End Try
                        End Function)
    End Function

    ' Allowed while signed out so a new PC can enroll through a link (FILEDO-1649).
    ' When already signed in, requires connection ownership like every other circle mutation.
    Public Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput,
                                          deviceName As String,
                                          Optional timeoutMs As Integer = DefaultTimeoutMs,
                                          Optional confirmTrust As Func(Of String, String, Boolean) = Nothing,
                                          Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleJoinReply)
        If input Is Nothing OrElse Not input.IsUsable Then
            Return Task.FromResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.BadInput, "bad-link-input"))
        End If
        Dim effective = EffectiveTimeout(timeoutMs)
        Dim cleanName = If(deviceName, "")
        Return Task.Run(Async Function() As Task(Of ExchangeCircleJoinReply)
                            If IsDisposed() Then Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.NotRunning, "disposed")
                            Dim beforeEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                            If beforeEntryId.Length > 0 AndAlso Not CanMutateEntry(beforeEntryId) Then
                                Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.NotRunning, EntryMismatchReason(beforeEntryId))
                            End If
                            Dim wasActiveBefore = beforeEntryId.Length > 0 AndAlso GetCircleStatusFor(beforeEntryId).IsActive
                            Dim enrollLease As IDisposable = Nothing
                            Dim acquired = False
                            Try
                                ' Lock order across the app: _discoveryGate -> _enrollLock -> _mutationGate (FILEDO-1903).
                                enrollLease = Await _enrollLock.AcquireAsync(ct).ConfigureAwait(False)
                                acquired = Await AcquireGateAsync(ct).ConfigureAwait(False)
                                If Not acquired Then Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.NotRunning, "disposed")
                                Dim currentEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                                If beforeEntryId.Length = 0 AndAlso currentEntryId.Length > 0 Then
                                    Dim st = GetCircleStatusFor(currentEntryId)
                                    If st IsNot Nothing AndAlso st.IsActive AndAlso MatchesLinkServer(input) Then
                                        Return BuildReusedJoinReply(currentEntryId, st)
                                    End If
                                    Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Cancelled, "entry-changed")
                                End If
                                If Not String.Equals(currentEntryId, beforeEntryId, StringComparison.Ordinal) Then
                                    Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Cancelled, "entry-changed")
                                End If
                                If currentEntryId.Length > 0 Then
                                    If Not CanMutateEntry(currentEntryId) Then
                                        Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.NotRunning, EntryMismatchReason(currentEntryId))
                                    End If
                                    If Not wasActiveBefore Then
                                        Dim st = GetCircleStatusFor(currentEntryId)
                                        If st IsNot Nothing AndAlso st.IsActive AndAlso MatchesLinkServer(input) Then
                                            Return BuildReusedJoinReply(currentEntryId, st)
                                        End If
                                    End If
                                End If
                                Dim reply = Await _ports.JoinCircleByLinkAsync(input, cleanName, effective, confirmTrust, ct).ConfigureAwait(False)
                                Return If(reply, ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused, "empty-result"))
                            Catch ex As InvalidOperationException When IsNotOfferedError(ex)
                                If beforeEntryId.Length > 0 Then MarkServerLacksCircle(beforeEntryId)
                                Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.NotOffered, "circle-not-offered")
                            Catch ex As OperationCanceledException
                                Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Cancelled, "cancelled")
                            Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is TimeoutException
                                Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Offline, "offline")
                            Catch ex As InvalidOperationException
                                Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused, "operation-failed")
                            Finally
                                If acquired Then ReleaseGate()
                                enrollLease?.Dispose()
                            End Try
                        End Function)
    End Function

    Public Function StartCircleSasApproverAsync(onPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)),
                                                Optional timeoutMs As Integer = DefaultTimeoutMs,
                                                Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleSasApproverResult)
        If onPrompt Is Nothing Then
            Return Task.FromResult(New ExchangeCircleSasApproverResult With {.Outcome = ExchangeKitCircleOutcome.BadInput, .RefusalReason = "missing-prompt-handler"})
        End If
        Dim effective = EffectiveTimeout(timeoutMs)
        Return Task.Run(Async Function() As Task(Of ExchangeCircleSasApproverResult)
                            Dim entryId = NormalizeEntryId(_ports.CurrentEntryId())
                            If Not CanMutateEntry(entryId) Then
                                Return New ExchangeCircleSasApproverResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = EntryMismatchReason(entryId)}
                            End If
                            Dim acquired = False
                            Try
                                acquired = Await AcquireGateAsync(ct).ConfigureAwait(False)
                                If Not acquired Then Return New ExchangeCircleSasApproverResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = "disposed"}
                                If Not CanMutateEntry(entryId) Then
                                    Return New ExchangeCircleSasApproverResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = EntryMismatchReason(entryId)}
                                End If
                                Dim guardedPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)) =
                                    Function(prompt, promptCt)
                                        If prompt Is Nothing OrElse Not CanMutateEntry(entryId) Then Return Task.FromResult(False)
                                        Return onPrompt.Invoke(prompt, promptCt)
                                    End Function
                                Dim handle = Await _ports.StartCircleSasApproverAsync(entryId, guardedPrompt, effective, ct).ConfigureAwait(False)
                                Dim afterEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                                If Not String.Equals(afterEntryId, entryId, StringComparison.Ordinal) Then
                                    Await SafeDisposeAsync(handle).ConfigureAwait(False)
                                    Return New ExchangeCircleSasApproverResult With {.Outcome = ExchangeKitCircleOutcome.Cancelled, .RefusalReason = "entry-changed"}
                                End If
                                If handle Is Nothing Then
                                    Return New ExchangeCircleSasApproverResult With {.Outcome = ExchangeKitCircleOutcome.Refused, .RefusalReason = "no-handle"}
                                End If
                                ClearServerLacksCircle(entryId)
                                Return New ExchangeCircleSasApproverResult With {.Outcome = ExchangeKitCircleOutcome.Ok, .Handle = handle}
                            Catch ex As InvalidOperationException When IsNotOfferedError(ex)
                                MarkServerLacksCircle(entryId)
                                Return New ExchangeCircleSasApproverResult With {.Outcome = ExchangeKitCircleOutcome.NotOffered, .RefusalReason = "circle-not-offered"}
                            Catch ex As InvalidOperationException When IsBehindError(ex)
                                Return New ExchangeCircleSasApproverResult With {.Outcome = ExchangeKitCircleOutcome.Refused, .RefusalReason = "behind"}
                            Catch ex As OperationCanceledException
                                Return New ExchangeCircleSasApproverResult With {.Outcome = ExchangeKitCircleOutcome.Cancelled, .RefusalReason = "cancelled"}
                            Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is TimeoutException
                                Return New ExchangeCircleSasApproverResult With {.Outcome = ExchangeKitCircleOutcome.Offline, .RefusalReason = "offline"}
                            Catch ex As InvalidOperationException
                                Return New ExchangeCircleSasApproverResult With {.Outcome = ExchangeKitCircleOutcome.Refused, .RefusalReason = "operation-failed"}
                            Finally
                                If acquired Then ReleaseGate()
                            End Try
                        End Function)
    End Function

    Public Function StartCircleSasJoinAsync(approverDeviceId As String,
                                            Optional timeoutMs As Integer = DefaultTimeoutMs,
                                            Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleSasJoinResult)
        Dim cleanApprover = If(approverDeviceId, "").Trim()
        If cleanApprover.Length = 0 Then
            Return Task.FromResult(New ExchangeCircleSasJoinResult With {.Outcome = ExchangeKitCircleOutcome.BadInput, .RefusalReason = "missing-approver"})
        End If
        Dim effective = EffectiveTimeout(timeoutMs)
        Return Task.Run(Async Function() As Task(Of ExchangeCircleSasJoinResult)
                            Dim entryId = NormalizeEntryId(_ports.CurrentEntryId())
                            If Not CanMutateEntry(entryId) Then
                                Return New ExchangeCircleSasJoinResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = EntryMismatchReason(entryId)}
                            End If
                            Dim acquired = False
                            Try
                                acquired = Await AcquireGateAsync(ct).ConfigureAwait(False)
                                If Not acquired Then Return New ExchangeCircleSasJoinResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = "disposed"}
                                If Not CanMutateEntry(entryId) Then
                                    Return New ExchangeCircleSasJoinResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = EntryMismatchReason(entryId)}
                                End If
                                Dim handle = Await _ports.StartCircleSasJoinAsync(entryId, cleanApprover, effective, ct).ConfigureAwait(False)
                                Dim afterEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                                If Not String.Equals(afterEntryId, entryId, StringComparison.Ordinal) Then
                                    Await SafeDisposeAsync(handle).ConfigureAwait(False)
                                    Return New ExchangeCircleSasJoinResult With {.Outcome = ExchangeKitCircleOutcome.Cancelled, .RefusalReason = "entry-changed"}
                                End If
                                If handle Is Nothing Then
                                    Return New ExchangeCircleSasJoinResult With {.Outcome = ExchangeKitCircleOutcome.Refused, .RefusalReason = "no-handle"}
                                End If
                                ClearServerLacksCircle(entryId)
                                Return New ExchangeCircleSasJoinResult With {.Outcome = ExchangeKitCircleOutcome.Ok, .Handle = handle}
                            Catch ex As InvalidOperationException When IsNotOfferedError(ex)
                                MarkServerLacksCircle(entryId)
                                Return New ExchangeCircleSasJoinResult With {.Outcome = ExchangeKitCircleOutcome.NotOffered, .RefusalReason = "circle-not-offered"}
                            Catch ex As OperationCanceledException
                                Return New ExchangeCircleSasJoinResult With {.Outcome = ExchangeKitCircleOutcome.Cancelled, .RefusalReason = "cancelled"}
                            Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is TimeoutException
                                Return New ExchangeCircleSasJoinResult With {.Outcome = ExchangeKitCircleOutcome.Offline, .RefusalReason = "offline"}
                            Catch ex As InvalidOperationException
                                Return New ExchangeCircleSasJoinResult With {.Outcome = ExchangeKitCircleOutcome.Refused, .RefusalReason = "operation-failed"}
                            Finally
                                If acquired Then ReleaseGate()
                            End Try
                        End Function)
    End Function

    Public Function RemoveCircleMemberAsync(targetDeviceId As String,
                                            Optional timeoutMs As Integer = DefaultTimeoutMs,
                                            Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleRotationReply)
        Return RemoveCircleMemberForEntryAsync(targetDeviceId, Nothing, Nothing, timeoutMs, ct)
    End Function

    Public Function RemoveCircleMemberForEntryAsync(targetDeviceId As String,
                                                    expectedEntryId As String,
                                                    expectedCircleId As String,
                                                    Optional timeoutMs As Integer = DefaultTimeoutMs,
                                                    Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleRotationReply)
        Dim cleanTarget = If(targetDeviceId, "").Trim()
        If cleanTarget.Length = 0 Then
            Return Task.FromResult(ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.BadInput, "missing-target"))
        End If
        Dim wantEntry = NormalizeEntryId(expectedEntryId)
        Dim wantCircle = If(expectedCircleId, "").Trim()
        Dim effective = EffectiveTimeout(timeoutMs)
        Return Task.Run(Async Function() As Task(Of ExchangeCircleRotationReply)
                            Dim entryId = NormalizeEntryId(_ports.CurrentEntryId())
                            If wantEntry.Length > 0 AndAlso Not String.Equals(entryId, wantEntry, StringComparison.Ordinal) Then
                                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "entry-changed")
                            End If
                            If Not CanMutateEntry(entryId) Then
                                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.NotRunning, EntryMismatchReason(entryId))
                            End If
                            Dim acquired = False
                            Try
                                acquired = Await AcquireGateAsync(ct).ConfigureAwait(False)
                                If Not acquired Then Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.NotRunning, "disposed")
                                Dim currentEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                                If Not String.Equals(currentEntryId, entryId, StringComparison.Ordinal) OrElse
                                   (wantEntry.Length > 0 AndAlso Not String.Equals(currentEntryId, wantEntry, StringComparison.Ordinal)) Then
                                    Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "entry-changed")
                                End If
                                If Not CanMutateEntry(entryId) Then
                                    Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.NotRunning, EntryMismatchReason(entryId))
                                End If
                                If wantCircle.Length > 0 Then
                                    Dim status = GetCircleStatusFor(entryId)
                                    If Not status.IsActive OrElse Not String.Equals(If(status.CircleId, "").Trim(), wantCircle, StringComparison.Ordinal) Then
                                        Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "circle-changed")
                                    End If
                                End If
                                Dim reply = Await _ports.RemoveCircleMemberAsync(entryId, cleanTarget, effective, ct).ConfigureAwait(False)
                                Dim afterEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                                If Not String.Equals(afterEntryId, entryId, StringComparison.Ordinal) Then
                                    Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "entry-changed")
                                End If
                                Return If(reply, ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused, "empty-result"))
                            Catch ex As InvalidOperationException When IsNotOfferedError(ex)
                                MarkServerLacksCircle(entryId)
                                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.NotOffered, "circle-not-offered")
                            Catch ex As OperationCanceledException
                                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "cancelled")
                            Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is TimeoutException
                                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Offline, "offline")
                            Catch ex As InvalidOperationException
                                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused, "operation-failed")
                            Finally
                                If acquired Then ReleaseGate()
                            End Try
                        End Function)
    End Function

    Public Function UndoLocalCircleJoinAsync(Optional timeoutMs As Integer = DefaultTimeoutMs,
                                             Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleRotationReply)
        Return UndoLocalCircleJoinForEntryAsync(Nothing, Nothing, timeoutMs, ct)
    End Function

    Public Function UndoLocalCircleJoinForEntryAsync(expectedEntryId As String,
                                                     expectedCircleId As String,
                                                     Optional timeoutMs As Integer = DefaultTimeoutMs,
                                                     Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleRotationReply)
        Dim wantEntry = NormalizeEntryId(expectedEntryId)
        Dim wantCircle = If(expectedCircleId, "").Trim()
        Dim effective = EffectiveTimeout(timeoutMs)
        Return Task.Run(Async Function() As Task(Of ExchangeCircleRotationReply)
                            Dim entryId = NormalizeEntryId(_ports.CurrentEntryId())
                            If wantEntry.Length > 0 AndAlso Not String.Equals(entryId, wantEntry, StringComparison.Ordinal) Then
                                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "entry-changed")
                            End If
                            If Not CanMutateEntry(entryId) Then
                                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.NotRunning, EntryMismatchReason(entryId))
                            End If
                            Dim acquired = False
                            Try
                                acquired = Await AcquireGateAsync(ct).ConfigureAwait(False)
                                If Not acquired Then Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.NotRunning, "disposed")
                                Dim currentEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                                If Not String.Equals(currentEntryId, entryId, StringComparison.Ordinal) OrElse
                                   (wantEntry.Length > 0 AndAlso Not String.Equals(currentEntryId, wantEntry, StringComparison.Ordinal)) Then
                                    Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "entry-changed")
                                End If
                                If Not CanMutateEntry(entryId) Then
                                    Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.NotRunning, EntryMismatchReason(entryId))
                                End If
                                If wantCircle.Length > 0 Then
                                    Dim status = GetCircleStatusFor(entryId)
                                    If Not status.IsActive OrElse Not String.Equals(If(status.CircleId, "").Trim(), wantCircle, StringComparison.Ordinal) Then
                                        Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "circle-changed")
                                    End If
                                End If
                                Dim reply = Await _ports.UndoLocalCircleJoinAsync(entryId, effective, ct).ConfigureAwait(False)
                                Dim afterEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                                If Not String.Equals(afterEntryId, entryId, StringComparison.Ordinal) Then
                                    Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "entry-changed")
                                End If
                                Return If(reply, ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused, "empty-result"))
                            Catch ex As InvalidOperationException When IsNotOfferedError(ex)
                                MarkServerLacksCircle(entryId)
                                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.NotOffered, "circle-not-offered")
                            Catch ex As OperationCanceledException
                                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "cancelled")
                            Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is TimeoutException
                                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Offline, "offline")
                            Catch ex As InvalidOperationException
                                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused, "operation-failed")
                            Finally
                                If acquired Then ReleaseGate()
                            End Try
                        End Function)
    End Function

    ' Same-PC local IPC join (FILEDO-1651, DEVICE-EXCHANGE 1.43 section 67 item IX, R29).
    ' Signed-out enrollment (existingEntryId empty) runs before connection ownership is possible.
    ' Signed-in join reuses existingEntryId and requires connection ownership and an inactive circle.
    Public Function JoinCircleLocalAsync(deviceName As String,
                                         existingEntryId As String,
                                         Optional timeoutMs As Integer = DefaultTimeoutMs,
                                         Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleJoinReply)
        Dim wantEntry = NormalizeEntryId(existingEntryId)
        Dim cleanName = If(deviceName, "").Trim()
        Dim effective = EffectiveTimeout(timeoutMs)
        Return Task.Run(Async Function() As Task(Of ExchangeCircleJoinReply)
                            If IsDisposed() Then Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.NotRunning, "disposed")
                            Dim beforeEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                            If wantEntry.Length > 0 Then
                                If Not String.Equals(beforeEntryId, wantEntry, StringComparison.Ordinal) Then
                                    Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Cancelled, "entry-changed")
                                End If
                                If Not CanMutateEntry(wantEntry) Then
                                    Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.NotRunning, EntryMismatchReason(wantEntry))
                                End If
                                If GetCircleStatusFor(wantEntry).IsActive Then
                                    Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Cancelled, "already-linked")
                                End If
                            End If
                            Dim enrollLease As IDisposable = Nothing
                            Dim acquired = False
                            Try
                                ' Lock order across the app: _discoveryGate -> _enrollLock -> _mutationGate (FILEDO-1903).
                                enrollLease = Await _enrollLock.AcquireAsync(ct).ConfigureAwait(False)
                                acquired = Await AcquireGateAsync(ct).ConfigureAwait(False)
                                If Not acquired Then Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.NotRunning, "disposed")
                                Dim currentEntryId = NormalizeEntryId(_ports.CurrentEntryId())
                                Dim callEntryId = wantEntry
                                If wantEntry.Length > 0 Then
                                    If Not String.Equals(currentEntryId, wantEntry, StringComparison.Ordinal) Then
                                        Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Cancelled, "entry-changed")
                                    End If
                                    If Not CanMutateEntry(wantEntry) Then
                                        Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.NotRunning, EntryMismatchReason(wantEntry))
                                    End If
                                    Dim st = GetCircleStatusFor(wantEntry)
                                    If st IsNot Nothing AndAlso st.IsActive Then
                                        Return BuildReusedJoinReply(wantEntry, st)
                                    End If
                                ElseIf currentEntryId.Length > 0 Then
                                    Dim st = GetCircleStatusFor(currentEntryId)
                                    If st IsNot Nothing AndAlso st.IsActive Then
                                        Return BuildReusedJoinReply(currentEntryId, st)
                                    End If
                                    If CanMutateEntry(currentEntryId) Then
                                        callEntryId = currentEntryId
                                    Else
                                        Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Cancelled, "entry-changed")
                                    End If
                                End If
                                Dim reply = Await _ports.JoinCircleLocalAsync(cleanName, callEntryId, effective, ct).ConfigureAwait(False)
                                Return If(reply, ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused, "empty-result"))
                            Catch ex As InvalidOperationException When IsNotOfferedError(ex)
                                If wantEntry.Length > 0 Then MarkServerLacksCircle(wantEntry)
                                Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.NotOffered, "circle-not-offered")
                            Catch ex As OperationCanceledException
                                Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Cancelled, "cancelled")
                            Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is TimeoutException
                                Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Offline, "offline")
                            Catch ex As InvalidOperationException
                                Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused, "operation-failed")
                            Finally
                                If acquired Then ReleaseGate()
                                enrollLease?.Dispose()
                            End Try
                        End Function)
    End Function

    ' Starts the local handover IPC server strictly when this process owns the connection AND
    ' GetCircleStatus reports an active circle (trap guard: kit creates a circle when none exists).
    Public Function StartLocalHandoverServerAsync(Optional timeoutMs As Integer = DefaultTimeoutMs,
                                                  Optional ct As CancellationToken = Nothing) As Task(Of ExchangeLocalHandoverServerResult)
        Dim effective = EffectiveTimeout(timeoutMs)
        Return Task.Run(Async Function() As Task(Of ExchangeLocalHandoverServerResult)
                            Dim entryId = NormalizeEntryId(_ports.CurrentEntryId())
                            If Not CanMutateEntry(entryId) Then
                                Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = EntryMismatchReason(entryId)}
                            End If
                            If Not GetCircleStatusFor(entryId).IsActive Then
                                Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.NoCircleState, .RefusalReason = "inactive"}
                            End If
                            Dim acquired = False
                            Try
                                acquired = Await AcquireGateAsync(ct).ConfigureAwait(False)
                                If Not acquired Then Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = "disposed"}
                                If Not CanMutateEntry(entryId) Then
                                    Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.NotRunning, .RefusalReason = EntryMismatchReason(entryId)}
                                End If
                                If Not GetCircleStatusFor(entryId).IsActive Then
                                    Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.NoCircleState, .RefusalReason = "inactive"}
                                End If
                                Dim server = Await _ports.StartLocalHandoverServerAsync(entryId, effective, ct).ConfigureAwait(False)
                                If server Is Nothing Then
                                    Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.Refused, .RefusalReason = "no-server"}
                                End If
                                If Not CanMutateEntry(entryId) OrElse Not GetCircleStatusFor(entryId).IsActive Then
                                    Await SafeDisposeAsync(server).ConfigureAwait(False)
                                    Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.Cancelled, .RefusalReason = "state-changed"}
                                End If
                                ClearServerLacksCircle(entryId)
                                Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.Ok, .Server = server}
                            Catch ex As InvalidOperationException When IsNotOfferedError(ex)
                                MarkServerLacksCircle(entryId)
                                Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.NotOffered, .RefusalReason = "circle-not-offered"}
                            Catch ex As InvalidOperationException When IsBehindError(ex)
                                Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.Refused, .RefusalReason = "behind"}
                            Catch ex As OperationCanceledException
                                Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.Cancelled, .RefusalReason = "cancelled"}
                            Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is TimeoutException
                                Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.Offline, .RefusalReason = "offline"}
                            Catch ex As InvalidOperationException
                                Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.Refused, .RefusalReason = "operation-failed"}
                            Finally
                                If acquired Then ReleaseGate()
                            End Try
                        End Function)
    End Function

    Private Sub OnPortCircleStateChanged(sender As Object, status As ExchangeCircleStatusInfo)
        If status Is Nothing OrElse IsDisposed() Then Return
        Dim currentEntryId = NormalizeEntryId(_ports.CurrentEntryId())
        Dim eventEntryId = NormalizeEntryId(status.EntryId)
        ' Drop late events from a previous entry or after sign-out.
        If currentEntryId.Length = 0 Then Return
        If eventEntryId.Length > 0 AndAlso Not String.Equals(eventEntryId, currentEntryId, StringComparison.Ordinal) Then Return
        Dim normalized As New ExchangeCircleStatusInfo With {
            .EntryId = currentEntryId,
            .IsActive = status.IsActive,
            .CircleId = If(status.CircleId, ""),
            .Epoch = status.Epoch,
            .RemovedCount = status.RemovedCount
        }
        SyncLock _stateGate
            If _disposed Then Return
            _lastEntryId = currentEntryId
            _lastStatus = normalized
            If normalized.IsActive AndAlso String.Equals(_serverLacksCircleForEntry, currentEntryId, StringComparison.Ordinal) Then
                _serverLacksCircleForEntry = ""
            End If
        End SyncLock
        Try
            RaiseEvent CircleStateChanged(Me, normalized)
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            ' observer failure never breaks circle state tracking
        End Try
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        SyncLock _stateGate
            If _disposed Then Return
            _disposed = True
        End SyncLock
        RemoveHandler _ports.CircleStateChanged, AddressOf OnPortCircleStateChanged
        _ports.Dispose()
    End Sub

End Class

Public Module ExchangeCircle

    Private NotInheritable Class KitLinkInviteAdapter
        Implements IExchangeCircleLinkInvite

        Private ReadOnly _inner As ExchangeKitCircleLinkInvite

        Public Sub New(inner As ExchangeKitCircleLinkInvite)
            _inner = inner
        End Sub

        Public ReadOnly Property LinkId As String Implements IExchangeCircleLinkInvite.LinkId
            Get
                Return If(_inner.LinkId, "")
            End Get
        End Property

        Public ReadOnly Property LinkText As String Implements IExchangeCircleLinkInvite.LinkText
            Get
                Return If(_inner.LinkText, "")
            End Get
        End Property

        Public ReadOnly Property ExpiresAtUnix As Long Implements IExchangeCircleLinkInvite.ExpiresAtUnix
            Get
                Return _inner.ExpiresAtUnix
            End Get
        End Property

        Public Function WriteToFile(filePath As String) As Boolean Implements IExchangeCircleLinkInvite.WriteToFile
            Return _inner.WriteToFile(filePath)
        End Function

        Public Async Function WaitForJoinAsync(timeoutMs As Integer, Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCircleLinkInvite.WaitForJoinAsync
            Dim res = Await _inner.WaitForJoinAsync(timeoutMs, ct).ConfigureAwait(False)
            Return ExchangeCircleJoinReply.FromKit(res)
        End Function

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Return _inner.DisposeAsync()
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            _inner.Dispose()
        End Sub

        ' Never include LinkText in ToString().
        Public Overrides Function ToString() As String
            Return String.Format(CultureInfo.InvariantCulture, "LinkInvite(expiresAt={0})", ExpiresAtUnix)
        End Function
    End Class

    Private NotInheritable Class KitSasApproverAdapter
        Implements IExchangeCircleSasApprover

        Private ReadOnly _inner As ExchangeKitCircleSasApproverHandle

        Public Sub New(inner As ExchangeKitCircleSasApproverHandle)
            _inner = inner
        End Sub

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Return _inner.DisposeAsync()
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            _inner.Dispose()
        End Sub
    End Class

    Private NotInheritable Class KitSasJoinAdapter
        Implements IExchangeCircleSasJoin

        Private ReadOnly _inner As ExchangeKitCircleSasJoinHandle

        Public Sub New(inner As ExchangeKitCircleSasJoinHandle)
            _inner = inner
        End Sub

        Public ReadOnly Property SessionId As String Implements IExchangeCircleSasJoin.SessionId
            Get
                Return If(_inner.SessionId, "")
            End Get
        End Property

        Public ReadOnly Property SasCode As String Implements IExchangeCircleSasJoin.SasCode
            Get
                Return If(_inner.SasCode, "")
            End Get
        End Property

        Public Function WaitForSasCodeAsync(timeoutMs As Integer, Optional ct As CancellationToken = Nothing) As Task(Of String) Implements IExchangeCircleSasJoin.WaitForSasCodeAsync
            Return _inner.WaitForSasCodeAsync(timeoutMs, ct)
        End Function

        Public Async Function WaitForCompletionAsync(timeoutMs As Integer, Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCircleSasJoin.WaitForCompletionAsync
            Dim res = Await _inner.WaitForCompletionAsync(timeoutMs, ct).ConfigureAwait(False)
            Return ExchangeCircleJoinReply.FromKit(res)
        End Function

        Public Function AbortAsync(Optional ct As CancellationToken = Nothing) As Task Implements IExchangeCircleSasJoin.AbortAsync
            Return _inner.AbortAsync(ct)
        End Function

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Return _inner.DisposeAsync()
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            _inner.Dispose()
        End Sub

        ' Never include SasCode in ToString().
        Public Overrides Function ToString() As String
            Return "SasJoin(active)"
        End Function
    End Class

    Private NotInheritable Class KitLocalHandoverServerAdapter
        Implements IExchangeLocalHandoverServer

        Private ReadOnly _inner As ExchangeKitLocalHandoverServer

        Public Sub New(inner As ExchangeKitLocalHandoverServer)
            _inner = inner
        End Sub

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Return _inner.DisposeAsync()
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            _inner.Dispose()
        End Sub

        ' Never include PipeName in ToString().
        Public Overrides Function ToString() As String
            Return "LocalHandoverServer(active)"
        End Function
    End Class

    Private NotInheritable Class DefaultExchangeCirclePorts
        Implements IExchangeCirclePorts
        Implements IExchangeCircleEntryDetails

        Private ReadOnly _gate As New Object()
        Private _subscribedClient As ExchangeKitClient
        Private _disposed As Boolean

        Public Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.CircleStateChanged

        Private Function ClientWithEvent() As ExchangeKitClient
            Dim client = CommanderExchange.Client()
            SyncLock _gate
                If Not _disposed AndAlso _subscribedClient IsNot client Then
                    If _subscribedClient IsNot Nothing Then
                        RemoveHandler _subscribedClient.CircleStateChanged, AddressOf OnClientCircleStateChanged
                    End If
                    AddHandler client.CircleStateChanged, AddressOf OnClientCircleStateChanged
                    _subscribedClient = client
                End If
            End SyncLock
            Return client
        End Function

        Private Sub OnClientCircleStateChanged(sender As Object, e As ExchangeKitCircleStateChangedEventArgs)
            If e Is Nothing OrElse e.Status Is Nothing Then Return
            RaiseEvent CircleStateChanged(Me, ExchangeCircleStatusInfo.FromKit(e.Status))
        End Sub

        Public Function CurrentEntryId() As String Implements IExchangeCirclePorts.CurrentEntryId
            If CommanderExchange.State() <> ExchangeState.SignedIn Then Return ""
            Dim e = CommanderExchange.Entry()
            Return If(e Is Nothing OrElse String.IsNullOrEmpty(e.EntryId), "", e.EntryId)
        End Function

        Public Function CurrentDeviceId() As String Implements IExchangeCircleEntryDetails.CurrentDeviceId
            If CommanderExchange.State() <> ExchangeState.SignedIn Then Return ""
            Dim e = CommanderExchange.Entry()
            Return If(e Is Nothing OrElse String.IsNullOrEmpty(e.DeviceId), "", e.DeviceId)
        End Function

        Public Function CurrentEntryServer() As String Implements IExchangeCircleEntryDetails.CurrentEntryServer
            If CommanderExchange.State() <> ExchangeState.SignedIn Then Return ""
            Dim e = CommanderExchange.Entry()
            Return If(e Is Nothing OrElse String.IsNullOrEmpty(e.Server), "", e.Server)
        End Function

        Public Function IsConnectionOwner() As Boolean Implements IExchangeCirclePorts.IsConnectionOwner
            Return ExchangeConnection.IsOwner
        End Function

        Public Function HeldEntryId() As String Implements IExchangeCirclePorts.HeldEntryId
            Return ExchangeConnection.HeldEntryId
        End Function

        Public Function GetCircleStatus(entryId As String) As ExchangeCircleStatusInfo Implements IExchangeCirclePorts.GetCircleStatus
            If String.IsNullOrEmpty(entryId) Then Return ExchangeCircleStatusInfo.Inactive("")
            Return ExchangeCircleStatusInfo.FromKit(ClientWithEvent().GetCircleStatus(entryId))
        End Function

        Public Async Function GetCircleHealthAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements IExchangeCirclePorts.GetCircleHealthAsync
            Dim secretsDir = ""
            If ExchangeConnection.ShouldRouteViaBroker(secretsDir) Then
                Dim brokerRes = Await ExchangeSessionBrokerClient.GetCircleHealthAsync(secretsDir, entryId, timeoutMs, ct).ConfigureAwait(False)
                Select Case brokerRes.Outcome
                    Case BrokerCallOutcome.Ok
                        Return brokerRes.Value
                    Case BrokerCallOutcome.OwnerUnavailable
                        If Not Await ExchangeConnection.TryTakeOverAfterBrokerDropAsync(ct).ConfigureAwait(False) Then
                            Throw New IOException("session-replaced")
                        End If
                    Case BrokerCallOutcome.SignInRequired
                        Throw New BrokerSignInRequiredException(If(brokerRes.SignInReason, ExchangeKitSignInRequiredReason.TokenNotAccepted))
                    Case Else
                        ' includes an older owner that does not know the operation
                        Throw New IOException("broker:" & brokerRes.Outcome.ToString())
                End Select
            End If
            If CommanderExchange.IsSessionReplacedFor(entryId) Then
                Throw New IOException("session-replaced")
            End If
            Dim health = Await ClientWithEvent().GetCircleHealthAsync(entryId, timeoutMs, ct).ConfigureAwait(False)
            Return ExchangeCircleHealthInfo.FromKit(health)
        End Function

        Public Function GetAccessMode(entryId As String) As ExchangeKitAccessMode Implements IExchangeCirclePorts.GetAccessMode
            If String.IsNullOrEmpty(entryId) Then Return ExchangeKitAccessMode.Strict
            Return ClientWithEvent().GetAccessMode(entryId)
        End Function

        Public Function SetAccessMode(entryId As String, mode As ExchangeKitAccessMode) As Boolean Implements IExchangeCirclePorts.SetAccessMode
            If String.IsNullOrEmpty(entryId) Then Return False
            Return ClientWithEvent().SetAccessMode(entryId, mode)
        End Function

        Public Async Function ListMyDevicesAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)) Implements IExchangeCirclePorts.ListMyDevicesAsync
            If ExchangeConnection.OpenWindowCount > 0 Then
                Await ExchangeConnection.EnsureSyncedAsync(ct).ConfigureAwait(False)
            End If
            Dim secretsDir = ""
            If ExchangeConnection.ShouldRouteViaBroker(secretsDir) Then
                Dim brokerRes = Await ExchangeSessionBrokerClient.ListMyDevicesAsync(secretsDir, entryId, timeoutMs, ct).ConfigureAwait(False)
                Select Case brokerRes.Outcome
                    Case BrokerCallOutcome.Ok
                        If brokerRes.Value Is Nothing OrElse brokerRes.Value.Count = 0 Then
                            Throw New IOException("no device list: offline")
                        End If
                        Return brokerRes.Value
                    Case BrokerCallOutcome.OwnerUnavailable
                        If Not Await ExchangeConnection.TryTakeOverAfterBrokerDropAsync(ct).ConfigureAwait(False) Then
                            Throw New IOException("session-replaced")
                        End If
                    Case BrokerCallOutcome.SignInRequired
                        Throw New BrokerSignInRequiredException(If(brokerRes.SignInReason, ExchangeKitSignInRequiredReason.TokenNotAccepted))
                    Case Else
                        Throw New IOException("broker:" & brokerRes.Outcome.ToString())
                End Select
            End If
            If CommanderExchange.IsSessionReplacedFor(entryId) Then
                Throw New IOException("session-replaced")
            End If
            Dim list = Await ClientWithEvent().ListMyDevicesAsync(entryId, timeoutMs, ct).ConfigureAwait(False)
            If list Is Nothing OrElse list.Count = 0 Then
                Throw New IOException("no device list: offline")
            End If
            Dim result As New List(Of ExchangeCircleDeviceInfo)(list.Count)
            For Each item In list
                Dim mapped = ExchangeCircleDeviceInfo.FromKit(item)
                If mapped IsNot Nothing Then result.Add(mapped)
            Next
            Return result
        End Function

        Public Async Function EnsureCircleAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.EnsureCircleAsync
            Dim status = Await ClientWithEvent().EnsureCircleAsync(entryId, timeoutMs, ct).ConfigureAwait(False)
            Return ExchangeCircleStatusInfo.FromKit(status)
        End Function

        Public Async Function CreateCircleLinkAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleLinkInvite) Implements IExchangeCirclePorts.CreateCircleLinkAsync
            Dim invite = Await ClientWithEvent().CreateCircleLinkAsync(entryId, timeoutMs, ct).ConfigureAwait(False)
            Return If(invite Is Nothing, Nothing, New KitLinkInviteAdapter(invite))
        End Function

        Public Async Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                                    confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleByLinkAsync
            Dim res = Await ClientWithEvent().JoinCircleByLinkAsync(input, deviceName, timeoutMs, confirmTrust, ct).ConfigureAwait(False)
            Return Await RemoveEarlierOwnRecordsAsync(ExchangeCircleJoinReply.FromKit(res), timeoutMs, ct).ConfigureAwait(False)
        End Function

        ' FILEDO-1866: an enrolling join makes this PC a new record; its earlier one goes.
        Private Async Function RemoveEarlierOwnRecordsAsync(reply As ExchangeCircleJoinReply, timeoutMs As Integer,
                                                            ct As CancellationToken) As Task(Of ExchangeCircleJoinReply)
            Await ExchangeOwnRecords.RemoveAfterJoinAsync(ClientWithEvent(), reply, timeoutMs, ct).ConfigureAwait(False)
            Return reply
        End Function

        Public Async Function StartCircleSasApproverAsync(entryId As String,
                                                          onPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)),
                                                          timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleSasApprover) Implements IExchangeCirclePorts.StartCircleSasApproverAsync
            Dim adapter As Func(Of ExchangeKitCircleSasPrompt, CancellationToken, Task(Of Boolean)) =
                Function(prompt, promptCt) onPrompt.Invoke(ExchangeCircleSasPromptInfo.FromKit(prompt), promptCt)
            Dim handle = Await ClientWithEvent().StartCircleSasApproverAsync(entryId, adapter, timeoutMs, ct).ConfigureAwait(False)
            Return If(handle Is Nothing, Nothing, New KitSasApproverAdapter(handle))
        End Function

        Public Async Function StartCircleSasJoinAsync(entryId As String, approverDeviceId As String, timeoutMs As Integer,
                                                      ct As CancellationToken) As Task(Of IExchangeCircleSasJoin) Implements IExchangeCirclePorts.StartCircleSasJoinAsync
            Dim handle = Await ClientWithEvent().StartCircleSasJoinAsync(entryId, approverDeviceId, timeoutMs, ct).ConfigureAwait(False)
            Return If(handle Is Nothing, Nothing, New KitSasJoinAdapter(handle))
        End Function

        Public Async Function RemoveCircleMemberAsync(entryId As String, targetDeviceId As String, timeoutMs As Integer,
                                                      ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.RemoveCircleMemberAsync
            Dim res = Await ClientWithEvent().RemoveCircleMemberAsync(entryId, targetDeviceId, timeoutMs, ct).ConfigureAwait(False)
            Return ExchangeCircleRotationReply.FromKit(res)
        End Function

        Public Async Function UndoLocalCircleJoinAsync(entryId As String, timeoutMs As Integer,
                                                       ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.UndoLocalCircleJoinAsync
            Dim res = Await ClientWithEvent().UndoLocalCircleJoinAsync(entryId, timeoutMs, ct).ConfigureAwait(False)
            Return ExchangeCircleRotationReply.FromKit(res)
        End Function

        Public Async Function JoinCircleLocalAsync(deviceName As String, existingEntryId As String, timeoutMs As Integer,
                                                   ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleLocalAsync
            Dim existingArg = If(String.IsNullOrEmpty(existingEntryId), Nothing, existingEntryId)
            Dim res = Await ClientWithEvent().JoinCircleLocalAsync(deviceName, timeoutMs, Nothing, existingArg, ct).ConfigureAwait(False)
            Dim reply = ExchangeCircleJoinReply.FromKit(res)
            If existingArg IsNot Nothing Then Return reply
            Return Await RemoveEarlierOwnRecordsAsync(reply, timeoutMs, ct).ConfigureAwait(False)
        End Function

        Public Async Function StartLocalHandoverServerAsync(entryId As String, timeoutMs As Integer,
                                                            ct As CancellationToken) As Task(Of IExchangeLocalHandoverServer) Implements IExchangeCirclePorts.StartLocalHandoverServerAsync
            Dim server = Await ClientWithEvent().StartLocalHandoverServerAsync(entryId, timeoutMs, Nothing, ct).ConfigureAwait(False)
            Return If(server Is Nothing, Nothing, New KitLocalHandoverServerAdapter(server))
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            Dim client As ExchangeKitClient = Nothing
            SyncLock _gate
                _disposed = True
                client = _subscribedClient
                _subscribedClient = Nothing
            End SyncLock
            If client IsNot Nothing Then
                RemoveHandler client.CircleStateChanged, AddressOf OnClientCircleStateChanged
            End If
        End Sub
    End Class

    Private ReadOnly _facadeGate As New Object()
    Private _facade As ExchangeCircleFacade

    Public Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo)
    Public Event AccessModeChanged As EventHandler(Of ExchangeKitAccessMode)

    Private Function CurrentFacade() As ExchangeCircleFacade
        SyncLock _facadeGate
            If _facade Is Nothing Then
                _facade = New ExchangeCircleFacade(
                    New DefaultExchangeCirclePorts(),
                    New SecretsDirectoryExchangeEnrollLock(AddressOf CommanderExchange.SecretsDirectory))
                AddHandler _facade.CircleStateChanged, AddressOf OnFacadeCircleStateChanged
                AddHandler _facade.AccessModeChanged, AddressOf OnFacadeAccessModeChanged
            End If
            Return _facade
        End SyncLock
    End Function

    Private Sub OnFacadeCircleStateChanged(sender As Object, status As ExchangeCircleStatusInfo)
        RaiseEvent CircleStateChanged(Nothing, status)
    End Sub

    Private Sub OnFacadeAccessModeChanged(sender As Object, mode As ExchangeKitAccessMode)
        RaiseEvent AccessModeChanged(Nothing, mode)
    End Sub

    Public ReadOnly Property IsPersonal As Boolean
        Get
            Return CurrentFacade().IsPersonal
        End Get
    End Property

    Public Function GetAccessMode() As ExchangeKitAccessMode
        Return CurrentFacade().GetAccessMode()
    End Function

    Public Function SetAccessMode(mode As ExchangeKitAccessMode) As Boolean
        Return CurrentFacade().SetAccessMode(mode)
    End Function

    Public Function GetCircleStatus() As ExchangeCircleStatusInfo
        Return CurrentFacade().GetCircleStatus()
    End Function

    Public Function GetCircleHealthAsync(Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                         Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleHealthInfo)
        Return CurrentFacade().GetCircleHealthAsync(timeoutMs, ct)
    End Function

    Public Function ListMyDevicesAsync(Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                       Optional ct As CancellationToken = Nothing) As Task(Of MyDevicesReadResult)
        Return CurrentFacade().ListMyDevicesAsync(timeoutMs, ct)
    End Function

    Public Async Function EnsureCircleAsync(Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                            Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleEnsureResult)
        Dim res = Await CurrentFacade().EnsureCircleAsync(timeoutMs, ct).ConfigureAwait(False)
        If res IsNot Nothing AndAlso res.Succeeded Then ExchangeLocalHandover.NotifyExplicitLinkSucceeded()
        Return res
    End Function

    Public Function CreateCircleLinkAsync(Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                          Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleLinkInviteResult)
        Return CurrentFacade().CreateCircleLinkAsync(timeoutMs, ct)
    End Function

    Public Async Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput,
                                                deviceName As String,
                                                Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                                Optional confirmTrust As Func(Of String, String, Boolean) = Nothing,
                                                Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleJoinReply)
        Dim res = Await CurrentFacade().JoinCircleByLinkAsync(input, deviceName, timeoutMs, confirmTrust, ct).ConfigureAwait(False)
        If res IsNot Nothing AndAlso res.Succeeded Then ExchangeLocalHandover.NotifyExplicitLinkSucceeded()
        Return res
    End Function

    Public Function StartCircleSasApproverAsync(onPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)),
                                                Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                                Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleSasApproverResult)
        Return CurrentFacade().StartCircleSasApproverAsync(onPrompt, timeoutMs, ct)
    End Function

    Public Function StartCircleSasJoinAsync(approverDeviceId As String,
                                            Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                            Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleSasJoinResult)
        Return CurrentFacade().StartCircleSasJoinAsync(approverDeviceId, timeoutMs, ct)
    End Function

    Public Function RemoveCircleMemberAsync(targetDeviceId As String,
                                            Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                            Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleRotationReply)
        Return CurrentFacade().RemoveCircleMemberAsync(targetDeviceId, timeoutMs, ct)
    End Function

    Public Function RemoveCircleMemberForEntryAsync(targetDeviceId As String,
                                                    expectedEntryId As String,
                                                    expectedCircleId As String,
                                                    Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                                    Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleRotationReply)
        Return CurrentFacade().RemoveCircleMemberForEntryAsync(targetDeviceId, expectedEntryId, expectedCircleId, timeoutMs, ct)
    End Function

    Public Function UndoLocalCircleJoinAsync(Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                             Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleRotationReply)
        Return CurrentFacade().UndoLocalCircleJoinAsync(timeoutMs, ct)
    End Function

    Public Function UndoLocalCircleJoinForEntryAsync(expectedEntryId As String,
                                                     expectedCircleId As String,
                                                     Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                                     Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleRotationReply)
        Return CurrentFacade().UndoLocalCircleJoinForEntryAsync(expectedEntryId, expectedCircleId, timeoutMs, ct)
    End Function

    Public Function JoinCircleLocalAsync(deviceName As String,
                                         existingEntryId As String,
                                         Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                         Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleJoinReply)
        Return CurrentFacade().JoinCircleLocalAsync(deviceName, existingEntryId, timeoutMs, ct)
    End Function

    Public Function StartLocalHandoverServerAsync(Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                                  Optional ct As CancellationToken = Nothing) As Task(Of ExchangeLocalHandoverServerResult)
        Return CurrentFacade().StartLocalHandoverServerAsync(timeoutMs, ct)
    End Function

    ' ---- Pure "My devices" read model --------------------------------------------------------------

    ' Projects raw device rows into the seven WINDOW.md 0.29 section 4a categories.
    ' An unlinked device is never returned in LinkedMembers (even if Status=LinkedMember
    ' while IsLinked=False or while IsPersonal=False).
    Public Function BuildMyDevicesSnapshot(signedIn As Boolean,
                                           circleStatus As ExchangeCircleStatusInfo,
                                           devices As IEnumerable(Of ExchangeCircleDeviceInfo),
                                           Optional serverSupportsCircle As Boolean = True,
                                           Optional unreachable As Boolean = False,
                                           Optional circleHealth As ExchangeCircleHealthInfo = Nothing) As MyDevicesSnapshot
        Dim serverLacksCircle = signedIn AndAlso Not serverSupportsCircle
        Dim isPersonal = signedIn AndAlso serverSupportsCircle AndAlso circleStatus IsNot Nothing AndAlso circleStatus.IsActive
        Dim showUpgradeOffer = signedIn AndAlso serverSupportsCircle AndAlso Not isPersonal
        Dim hasHealth = isPersonal AndAlso Not unreachable AndAlso circleHealth IsNot Nothing
        Dim isBehind = hasHealth AndAlso circleHealth.IsBehind
        Dim showRelinkNote = hasHealth AndAlso circleHealth.ShowRelinkNote
        Dim mayGiveSecret = If(hasHealth, circleHealth.MayGiveSecret, True)

        Dim thisDevice As ExchangeCircleDeviceInfo = Nothing
        Dim linked As New List(Of ExchangeCircleDeviceInfo)()
        Dim unlinked As New List(Of ExchangeCircleDeviceInfo)()
        Dim updateNeeded As New List(Of ExchangeCircleDeviceInfo)()
        Dim keyChanged As New List(Of ExchangeCircleDeviceInfo)()
        Dim seen As New HashSet(Of String)(StringComparer.Ordinal)

        If devices IsNot Nothing Then
            For Each d In devices
                If d Is Nothing Then Continue For
                Dim id = If(d.DeviceId, "").Trim()
                If id.Length > 0 AndAlso Not seen.Add(id) Then Continue For

                If d.IsThisDevice OrElse d.Status = ExchangeKitMyDeviceStatus.ThisDevice Then
                    If thisDevice Is Nothing Then thisDevice = d
                ElseIf d.Status = ExchangeKitMyDeviceStatus.KeyChanged Then
                    keyChanged.Add(d)
                ElseIf d.Status = ExchangeKitMyDeviceStatus.UpdateNeeded OrElse d.RequiresUpdate Then
                    updateNeeded.Add(d)
                ElseIf isPersonal AndAlso d.Status = ExchangeKitMyDeviceStatus.LinkedMember AndAlso d.IsLinked Then
                    linked.Add(d)
                Else
                    unlinked.Add(d)
                End If
            Next
        End If

        Return New MyDevicesSnapshot With {
            .SignedIn = signedIn,
            .IsPersonal = isPersonal,
            .CircleId = If(isPersonal AndAlso circleStatus IsNot Nothing, If(circleStatus.CircleId, ""), ""),
            .CircleEpoch = If(isPersonal AndAlso circleStatus IsNot Nothing, circleStatus.Epoch, 0UI),
            .ServerLacksCircle = serverLacksCircle,
            .Unreachable = unreachable,
            .ShowUpgradeOffer = showUpgradeOffer,
            .IsBehind = isBehind,
            .ShowRelinkNote = showRelinkNote,
            .MayGiveSecret = mayGiveSecret,
            .ThisDevice = thisDevice,
            .LinkedMembers = SortPeerList(linked),
            .UnlinkedDevices = SortPeerList(unlinked),
            .UpdateNeededDevices = SortPeerList(updateNeeded),
            .KeyChangedDevices = SortPeerList(keyChanged)
        }
    End Function

    Private Function SortPeerList(items As List(Of ExchangeCircleDeviceInfo)) As IReadOnlyList(Of ExchangeCircleDeviceInfo)
        Return items.
            OrderBy(Function(d) If(d.IsOnline, 0, 1)).
            ThenBy(Function(d) If(d.Name, ""), StringComparer.CurrentCultureIgnoreCase).
            ThenBy(Function(d) If(d.DeviceId, ""), StringComparer.Ordinal).
            ToList()
    End Function

    ' ---- Pure notice joiner ------------------------------------------------------------------------

    ' Coalesces devices that appear together into one notice (Nothing when empty). It names computers, not programs
    ' (FILEDO-2059): several programs of one computer read as that computer.
    Public Function JoinAddedNotices(devices As IEnumerable(Of ExchangeCircleDeviceInfo),
                                     Optional lang As String = Nothing) As CircleAddedNotice
        If devices Is Nothing Then Return Nothing
        Dim unique As New List(Of ExchangeCircleDeviceInfo)()
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each d In devices
            If d Is Nothing OrElse d.IsThisDevice OrElse d.Status = ExchangeKitMyDeviceStatus.ThisDevice Then Continue For
            Dim id = If(d.DeviceId, "").Trim()
            Dim key = If(id.Length > 0, "id:" & id, "name:" & If(d.Name, "").Trim())
            If key = "name:" Then Continue For
            If seen.Add(key) Then unique.Add(d)
        Next
        If unique.Count = 0 Then Return Nothing

        Dim actionId = If(unique.Count = 1, "notice-device-added-remove", "notice-devices-added-show")
        Dim actionText = PersonalTexts.T(actionId, lang)
        Dim computers = unique.Select(Function(d) MyDevicesModel.ComputerNameOf(d)).
            Distinct(StringComparer.CurrentCultureIgnoreCase).ToList()
        Dim singleId = If(unique.Count = 1, If(unique(0).DeviceId, "").Trim(), "")
        If computers.Count = 1 Then
            Return New CircleAddedNotice With {
                .Devices = unique,
                .Message = PersonalTexts.Format("notice-device-added", lang, "{deviceName}", computers(0)),
                .ActionText = actionText,
                .ActionWordId = actionId,
                .SingleDeviceId = singleId
            }
        End If

        Return New CircleAddedNotice With {
            .Devices = unique,
            .Message = PersonalTexts.Format("notice-devices-added", lang, "{n}", computers.Count.ToString(CultureInfo.InvariantCulture)) &
                       " " & String.Join(", ", computers) & ".",
            .ActionText = actionText,
            .ActionWordId = actionId,
            .SingleDeviceId = "",
            .WordId = "notice-devices-added"
        }
    End Function

    ' Combines a pending notice with newly arrived devices into one deduplicated notice.
    Public Function MergeAddedNotice(pending As CircleAddedNotice,
                                     newlyAdded As IEnumerable(Of ExchangeCircleDeviceInfo),
                                     Optional lang As String = Nothing) As CircleAddedNotice
        Dim combined As New List(Of ExchangeCircleDeviceInfo)()
        If pending IsNot Nothing AndAlso pending.Devices IsNot Nothing Then combined.AddRange(pending.Devices)
        If newlyAdded IsNot Nothing Then combined.AddRange(newlyAdded)
        Return JoinAddedNotices(combined, lang)
    End Function

    ' Returns newly linked members absent from previousLinkedIds (empty on initial load when previousLinkedIds Is Nothing).
    Public Function DetectAddedLinkedMembers(previousLinkedIds As IEnumerable(Of String),
                                             snapshot As MyDevicesSnapshot) As IReadOnlyList(Of ExchangeCircleDeviceInfo)
        If previousLinkedIds Is Nothing OrElse snapshot Is Nothing OrElse Not snapshot.IsPersonal Then
            Return Array.Empty(Of ExchangeCircleDeviceInfo)()
        End If
        Dim prev As New HashSet(Of String)(StringComparer.Ordinal)
        For Each id In previousLinkedIds
            Dim clean = If(id, "").Trim()
            If clean.Length > 0 Then prev.Add(clean)
        Next
        Dim added As New List(Of ExchangeCircleDeviceInfo)()
        For Each d In snapshot.LinkedMembers
            If d Is Nothing Then Continue For
            Dim id = If(d.DeviceId, "").Trim()
            If id.Length > 0 AndAlso Not prev.Contains(id) Then added.Add(d)
        Next
        Return added
    End Function

    ' Replaces the process-wide facade between self-test scratch runs.
    Friend Sub ResetForTest()
        Dim oldFacade As ExchangeCircleFacade
        SyncLock _facadeGate
            oldFacade = _facade
            _facade = Nothing
        End SyncLock
        If oldFacade IsNot Nothing Then
            RemoveHandler oldFacade.CircleStateChanged, AddressOf OnFacadeCircleStateChanged
            RemoveHandler oldFacade.AccessModeChanged, AddressOf OnFacadeAccessModeChanged
            oldFacade.Dispose()
        End If
    End Sub

    ' Installs a test ports implementation on the process-wide facade (call ResetForTest in Finally).
    Friend Sub UsePortsForTest(ports As IExchangeCirclePorts)
        ResetForTest()
        If ports Is Nothing Then Return
        SyncLock _facadeGate
            _facade = New ExchangeCircleFacade(ports)
            AddHandler _facade.CircleStateChanged, AddressOf OnFacadeCircleStateChanged
            AddHandler _facade.AccessModeChanged, AddressOf OnFacadeAccessModeChanged
        End SyncLock
    End Sub

End Module
