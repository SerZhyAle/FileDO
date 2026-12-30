Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Threading
Imports System.Windows.Automation

' Headless stand-in self-tests for same-PC auto-join, active-only local handover serving,
' persistent Undo, and single-recipient window notices (FILEDO-1651): runs via
' --selftest exchange-local-handover and as part of SelfTestExchange. Zero network calls,
' zero real registry writes, zero visible windows.
Friend Module SelfTestExchangeLocalHandover

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private NotInheritable Class FakeHold
        Implements IAsyncDisposable

        Public Disposed As Integer

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Interlocked.Increment(Disposed)
            Return ValueTask.CompletedTask
        End Function
    End Class

    Private NotInheritable Class FakeHandoverServer
        Implements IExchangeLocalHandoverServer

        Public ReadOnly EntryId As String
        Public ReadOnly HoldGen As Long
        Public ReadOnly PipeSecret As String
        Public Disposed As Integer

        Public Sub New(entryId As String, holdGen As Long, Optional pipeSecret As String = "PIPE-SENTINEL-SECRET-99")
            Me.EntryId = entryId
            Me.HoldGen = holdGen
            Me.PipeSecret = pipeSecret
        End Sub

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Interlocked.Increment(Disposed)
            Return ValueTask.CompletedTask
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            Interlocked.Increment(Disposed)
        End Sub

        Public Overrides Function ToString() As String
            Return "FakeHandoverServer(active)"
        End Function
    End Class

    Private NotInheritable Class FakeHandoverPorts
        Implements ILocalHandoverCoordinatorPorts

        Public Account As LocalHandoverAccountInfo = LocalHandoverAccountInfo.SignedOut()
        Public Owner As Boolean
        Public HeldId As String = ""
        Public HoldGen As Long
        Public Status As ExchangeCircleStatusInfo = ExchangeCircleStatusInfo.Inactive()

        Public SiblingPresent As Boolean
        Public SiblingServer As String = "exchange.example:8443"
        Public SiblingLogin As String = "owner@example"
        Public SiblingCircleId As String = "circle-local-1"

        Public JoinCalls As Integer
        Public EnrollCalls As Integer
        Public ReuseCalls As Integer
        Public NetworkCalls As Integer
        Public CircleCreateCalls As Integer
        Public ServerStartCalls As Integer
        Public UndoCalls As Integer
        Public RefreshCalls As Integer
        Public LastExistingEntryId As String = ""
        Public LastUndoEntryId As String = ""
        Public LastUndoCircleId As String = ""
        Public ReadOnly Servers As New List(Of FakeHandoverServer)()

        Public OnJoinAsync As Func(Of String, String, Task(Of ExchangeCircleJoinReply))
        Public OnUndoAsync As Func(Of String, String, Task(Of ExchangeCircleRotationReply))
        Public OnStartServerAsync As Func(Of Task(Of ExchangeLocalHandoverServerResult))

        Public Function CurrentAccount() As LocalHandoverAccountInfo Implements ILocalHandoverCoordinatorPorts.CurrentAccount
            Return Account
        End Function

        Public Function IsConnectionOwner() As Boolean Implements ILocalHandoverCoordinatorPorts.IsConnectionOwner
            Return Owner
        End Function

        Public Function HeldEntryId() As String Implements ILocalHandoverCoordinatorPorts.HeldEntryId
            Return HeldId
        End Function

        Public Function HoldGeneration() As Long Implements ILocalHandoverCoordinatorPorts.HoldGeneration
            Return HoldGen
        End Function

        Public Function GetCircleStatus() As ExchangeCircleStatusInfo Implements ILocalHandoverCoordinatorPorts.GetCircleStatus
            Return Status
        End Function

        Public Health As New ExchangeCircleHealthInfo()

        Public Function GetCircleHealthAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements ILocalHandoverCoordinatorPorts.GetCircleHealthAsync
            Return Task.FromResult(Health)
        End Function

        Public Async Function JoinCircleLocalAsync(deviceName As String, existingEntryId As String, timeoutMs As Integer,
                                                   ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements ILocalHandoverCoordinatorPorts.JoinCircleLocalAsync
            Interlocked.Increment(JoinCalls)
            LastExistingEntryId = If(existingEntryId, "")
            If OnJoinAsync IsNot Nothing Then Return Await OnJoinAsync(deviceName, existingEntryId).ConfigureAwait(False)
            If Not SiblingPresent Then
                Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.NotRunning, "no-sibling")
            End If
            Interlocked.Increment(NetworkCalls)
            If String.IsNullOrEmpty(existingEntryId) Then
                Interlocked.Increment(EnrollCalls)
                Account = New LocalHandoverAccountInfo With {
                    .HasEntry = True,
                    .SignedIn = True,
                    .EntryId = "entry-enrolled",
                    .Server = SiblingServer,
                    .Login = SiblingLogin,
                    .DeviceName = deviceName
                }
                Owner = True
                HeldId = "entry-enrolled"
                HoldGen += 1
                Status = New ExchangeCircleStatusInfo With {.EntryId = "entry-enrolled", .IsActive = True, .CircleId = SiblingCircleId, .Epoch = 1UI}
                Return New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .EntryId = "entry-enrolled", .CircleId = SiblingCircleId, .Epoch = 1UI}
            End If
            If Not Account.MatchesAccount(SiblingServer, SiblingLogin) Then
                Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused, "scope-mismatch")
            End If
            Interlocked.Increment(ReuseCalls)
            Status = New ExchangeCircleStatusInfo With {.EntryId = existingEntryId, .IsActive = True, .CircleId = SiblingCircleId, .Epoch = 1UI}
            Return New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .EntryId = existingEntryId, .CircleId = SiblingCircleId, .Epoch = 1UI}
        End Function

        Public Async Function StartLocalHandoverServerAsync(timeoutMs As Integer,
                                                            ct As CancellationToken) As Task(Of ExchangeLocalHandoverServerResult) Implements ILocalHandoverCoordinatorPorts.StartLocalHandoverServerAsync
            Interlocked.Increment(ServerStartCalls)
            If OnStartServerAsync IsNot Nothing Then Return Await OnStartServerAsync().ConfigureAwait(False)
            If Not Status.IsActive Then
                Interlocked.Increment(CircleCreateCalls)
                Status = New ExchangeCircleStatusInfo With {.EntryId = Account.EntryId, .IsActive = True, .CircleId = "accidental-circle", .Epoch = 1UI}
            End If
            Dim srv As New FakeHandoverServer(Account.EntryId, HoldGen)
            SyncLock Servers
                Servers.Add(srv)
            End SyncLock
            Return New ExchangeLocalHandoverServerResult With {.Outcome = ExchangeKitCircleOutcome.Ok, .Server = srv}
        End Function

        Public Async Function UndoLocalCircleJoinForEntryAsync(expectedEntryId As String, expectedCircleId As String, timeoutMs As Integer,
                                                               ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements ILocalHandoverCoordinatorPorts.UndoLocalCircleJoinForEntryAsync
            Interlocked.Increment(UndoCalls)
            LastUndoEntryId = If(expectedEntryId, "")
            LastUndoCircleId = If(expectedCircleId, "")
            If OnUndoAsync IsNot Nothing Then Return Await OnUndoAsync(expectedEntryId, expectedCircleId).ConfigureAwait(False)
            Status = ExchangeCircleStatusInfo.Inactive(Account.EntryId)
            Return New ExchangeCircleRotationReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .NewEpoch = 2UI, .RecipientCount = 0}
        End Function

        Public Function RefreshAfterEnrollAsync(ct As CancellationToken) As Task Implements ILocalHandoverCoordinatorPorts.RefreshAfterEnrollAsync
            Interlocked.Increment(RefreshCalls)
            Return Task.CompletedTask
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
        End Sub
    End Class

    Private NotInheritable Class FakeFacadePorts
        Implements IExchangeCirclePorts

        Public EntryId As String = "e1"
        Public Owner As Boolean = True
        Public HeldId As String = "e1"
        Public Status As ExchangeCircleStatusInfo = ExchangeCircleStatusInfo.Inactive("e1")
        Public StartCalls As Integer
        Public JoinCalls As Integer
        Public UndoCalls As Integer
        Public ThrowOnStart As Exception
        Public ReadOnly Servers As New List(Of FakeHandoverServer)()

        Public Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.CircleStateChanged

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
            Return ExchangeKitAccessMode.Personal
        End Function

        Public Function SetAccessMode(entryId As String, mode As ExchangeKitAccessMode) As Boolean Implements IExchangeCirclePorts.SetAccessMode
            Return True
        End Function

        Public Function ListMyDevicesAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)) Implements IExchangeCirclePorts.ListMyDevicesAsync
            Return Task.FromResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo))(Array.Empty(Of ExchangeCircleDeviceInfo)())
        End Function

        Public Function EnsureCircleAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.EnsureCircleAsync
            Return Task.FromResult(Status)
        End Function

        Public Function CreateCircleLinkAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleLinkInvite) Implements IExchangeCirclePorts.CreateCircleLinkAsync
            Return Task.FromResult(Of IExchangeCircleLinkInvite)(Nothing)
        End Function

        Public Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                              confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleByLinkAsync
            Return Task.FromResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused))
        End Function

        Public Function StartCircleSasApproverAsync(entryId As String,
                                                    onPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)),
                                                    timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleSasApprover) Implements IExchangeCirclePorts.StartCircleSasApproverAsync
            Return Task.FromResult(Of IExchangeCircleSasApprover)(Nothing)
        End Function

        Public Function StartCircleSasJoinAsync(entryId As String, approverDeviceId As String, timeoutMs As Integer,
                                                ct As CancellationToken) As Task(Of IExchangeCircleSasJoin) Implements IExchangeCirclePorts.StartCircleSasJoinAsync
            Return Task.FromResult(Of IExchangeCircleSasJoin)(Nothing)
        End Function

        Public Function RemoveCircleMemberAsync(entryId As String, targetDeviceId As String, timeoutMs As Integer,
                                                ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.RemoveCircleMemberAsync
            Return Task.FromResult(ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused))
        End Function

        Public Function UndoLocalCircleJoinAsync(entryId As String, timeoutMs As Integer,
                                                 ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.UndoLocalCircleJoinAsync
            Interlocked.Increment(UndoCalls)
            Return Task.FromResult(New ExchangeCircleRotationReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .NewEpoch = 2UI})
        End Function

        Public Function JoinCircleLocalAsync(deviceName As String, existingEntryId As String, timeoutMs As Integer,
                                             ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleLocalAsync
            Interlocked.Increment(JoinCalls)
            Return Task.FromResult(New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .EntryId = existingEntryId, .CircleId = "c1", .Epoch = 1UI})
        End Function

        Public Function StartLocalHandoverServerAsync(entryId As String, timeoutMs As Integer,
                                                      ct As CancellationToken) As Task(Of IExchangeLocalHandoverServer) Implements IExchangeCirclePorts.StartLocalHandoverServerAsync
            Interlocked.Increment(StartCalls)
            If ThrowOnStart IsNot Nothing Then Throw ThrowOnStart
            Dim s As New FakeHandoverServer(entryId, 1)
            SyncLock Servers
                Servers.Add(s)
            End SyncLock
            Return Task.FromResult(Of IExchangeLocalHandoverServer)(s)
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
        End Sub
    End Class

    Friend Sub Run(root As String)
        CheckNoSiblingSilentAndLaterTick(root)
        CheckEnrollReuseAndAccountMismatch(root)
        CheckSingleEnrollmentAcrossCallers(root)
        CheckUndoPersistsStaleGuardAndGrants(root)
        CheckServerLifecycleAndHoldReplacement(root)
        CheckWindowNoticeRoutingAndSecrets(root)
        CheckTextsFiveLanguages()
        CheckBehindStopsServerAndEpochRestarts(root)
    End Sub

    Private NotInheritable Class SharedEnrollState
        Public ReadOnly Gate As New Object()
        Public EntryId As String = ""
        Public DeviceId As String = ""
        Public Server As String = ""
        Public Login As String = ""
        Public DeviceName As String = ""
        Public Owner As Boolean
        Public HoldGen As Long
        Public Status As ExchangeCircleStatusInfo = ExchangeCircleStatusInfo.Inactive()

        Public EnrollCalls As Integer
        Public JoinLocalCalls As Integer
        Public JoinLinkCalls As Integer
        Public RefreshCalls As Integer

        Public LocalEnrollStarted As TaskCompletionSource(Of Boolean)
        Public LocalEnrollRelease As TaskCompletionSource(Of Boolean)
        Public LinkEnrollStarted As TaskCompletionSource(Of Boolean)
        Public LinkEnrollRelease As TaskCompletionSource(Of Boolean)
        Public FailNextEnroll As Boolean
    End Class

    Private NotInheritable Class SharedEnrollCirclePorts
        Implements IExchangeCirclePorts
        Implements IExchangeCircleEntryDetails

        Private ReadOnly _state As SharedEnrollState

        Public Sub New(state As SharedEnrollState)
            _state = state
        End Sub

        Public Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.CircleStateChanged

        Public Function CurrentEntryId() As String Implements IExchangeCirclePorts.CurrentEntryId
            SyncLock _state.Gate
                Return _state.EntryId
            End SyncLock
        End Function

        Public Function CurrentDeviceId() As String Implements IExchangeCircleEntryDetails.CurrentDeviceId
            SyncLock _state.Gate
                Return _state.DeviceId
            End SyncLock
        End Function

        Public Function CurrentEntryServer() As String Implements IExchangeCircleEntryDetails.CurrentEntryServer
            SyncLock _state.Gate
                Return _state.Server
            End SyncLock
        End Function

        Public Function IsConnectionOwner() As Boolean Implements IExchangeCirclePorts.IsConnectionOwner
            SyncLock _state.Gate
                Return _state.Owner
            End SyncLock
        End Function

        Public Function HeldEntryId() As String Implements IExchangeCirclePorts.HeldEntryId
            SyncLock _state.Gate
                Return _state.EntryId
            End SyncLock
        End Function

        Public Function GetCircleStatus(entryId As String) As ExchangeCircleStatusInfo Implements IExchangeCirclePorts.GetCircleStatus
            SyncLock _state.Gate
                If String.IsNullOrEmpty(entryId) OrElse Not String.Equals(_state.EntryId, entryId, StringComparison.Ordinal) Then
                    Return ExchangeCircleStatusInfo.Inactive(entryId)
                End If
                Return _state.Status
            End SyncLock
        End Function

        Public Health As New ExchangeCircleHealthInfo()

        Public Function GetCircleHealthAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements IExchangeCirclePorts.GetCircleHealthAsync
            Return Task.FromResult(Health)
        End Function

        Public Function GetAccessMode(entryId As String) As ExchangeKitAccessMode Implements IExchangeCirclePorts.GetAccessMode
            Return ExchangeKitAccessMode.Strict
        End Function

        Public Function SetAccessMode(entryId As String, mode As ExchangeKitAccessMode) As Boolean Implements IExchangeCirclePorts.SetAccessMode
            Return False
        End Function

        Public Function ListMyDevicesAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)) Implements IExchangeCirclePorts.ListMyDevicesAsync
            Return Task.FromResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo))(Array.Empty(Of ExchangeCircleDeviceInfo)())
        End Function

        Public Function EnsureCircleAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.EnsureCircleAsync
            Return Task.FromResult(ExchangeCircleStatusInfo.Inactive(entryId))
        End Function

        Public Function CreateCircleLinkAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleLinkInvite) Implements IExchangeCirclePorts.CreateCircleLinkAsync
            Return Task.FromResult(Of IExchangeCircleLinkInvite)(Nothing)
        End Function

        Public Async Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                                    confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleByLinkAsync
            Interlocked.Increment(_state.JoinLinkCalls)
            Interlocked.Increment(_state.EnrollCalls)
            If _state.LinkEnrollStarted IsNot Nothing Then _state.LinkEnrollStarted.TrySetResult(True)
            If _state.LinkEnrollRelease IsNot Nothing Then Await _state.LinkEnrollRelease.Task.ConfigureAwait(False)
            SyncLock _state.Gate
                If _state.FailNextEnroll Then
                    _state.FailNextEnroll = False
                    Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Offline, "offline")
                End If
                _state.EntryId = "entry-link"
                _state.DeviceId = "dev-link"
                _state.Server = If(input?.Endpoint, "server-a.invalid:443")
                _state.Login = "owner@example"
                _state.DeviceName = deviceName
                _state.Owner = True
                _state.HoldGen += 1
                _state.Status = New ExchangeCircleStatusInfo With {.EntryId = "entry-link", .IsActive = True, .CircleId = "circle-link", .Epoch = 2UI}
                Return New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .EntryId = "entry-link", .DeviceId = "dev-link", .CircleId = "circle-link", .Epoch = 2UI}
            End SyncLock
        End Function

        Public Function StartCircleSasApproverAsync(entryId As String,
                                                    onPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)),
                                                    timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleSasApprover) Implements IExchangeCirclePorts.StartCircleSasApproverAsync
            Return Task.FromResult(Of IExchangeCircleSasApprover)(Nothing)
        End Function

        Public Function StartCircleSasJoinAsync(entryId As String, approverDeviceId As String, timeoutMs As Integer,
                                                ct As CancellationToken) As Task(Of IExchangeCircleSasJoin) Implements IExchangeCirclePorts.StartCircleSasJoinAsync
            Return Task.FromResult(Of IExchangeCircleSasJoin)(Nothing)
        End Function

        Public Function RemoveCircleMemberAsync(entryId As String, targetDeviceId As String, timeoutMs As Integer,
                                                ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.RemoveCircleMemberAsync
            Return Task.FromResult(ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused))
        End Function

        Public Function UndoLocalCircleJoinAsync(entryId As String, timeoutMs As Integer,
                                                 ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.UndoLocalCircleJoinAsync
            Return Task.FromResult(ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused))
        End Function

        Public Async Function JoinCircleLocalAsync(deviceName As String, existingEntryId As String, timeoutMs As Integer,
                                                   ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleLocalAsync
            Interlocked.Increment(_state.JoinLocalCalls)
            If String.IsNullOrEmpty(existingEntryId) Then
                Interlocked.Increment(_state.EnrollCalls)
            End If
            If _state.LocalEnrollStarted IsNot Nothing Then _state.LocalEnrollStarted.TrySetResult(True)
            If _state.LocalEnrollRelease IsNot Nothing Then Await _state.LocalEnrollRelease.Task.ConfigureAwait(False)
            SyncLock _state.Gate
                If _state.FailNextEnroll Then
                    _state.FailNextEnroll = False
                    Return ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Offline, "offline")
                End If
                _state.EntryId = "entry-1"
                _state.DeviceId = "dev-1"
                _state.Server = "server-a.invalid:443"
                _state.Login = "owner@example"
                _state.DeviceName = deviceName
                _state.Owner = True
                _state.HoldGen += 1
                _state.Status = New ExchangeCircleStatusInfo With {.EntryId = "entry-1", .IsActive = True, .CircleId = "circle-1", .Epoch = 1UI}
                Return New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .EntryId = "entry-1", .DeviceId = "dev-1", .CircleId = "circle-1", .Epoch = 1UI}
            End SyncLock
        End Function

        Public Function StartLocalHandoverServerAsync(entryId As String, timeoutMs As Integer,
                                                      ct As CancellationToken) As Task(Of IExchangeLocalHandoverServer) Implements IExchangeCirclePorts.StartLocalHandoverServerAsync
            Return Task.FromResult(Of IExchangeLocalHandoverServer)(New FakeHandoverServer(entryId, _state.HoldGen))
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
        End Sub
    End Class

    Private NotInheritable Class SharedEnrollHandoverPorts
        Implements ILocalHandoverCoordinatorPorts

        Private ReadOnly _state As SharedEnrollState
        Private ReadOnly _facade As ExchangeCircleFacade
        Public JoinEntered As TaskCompletionSource(Of Boolean)

        Public Sub New(state As SharedEnrollState, facade As ExchangeCircleFacade)
            _state = state
            _facade = facade
        End Sub

        Public Function CurrentAccount() As LocalHandoverAccountInfo Implements ILocalHandoverCoordinatorPorts.CurrentAccount
            SyncLock _state.Gate
                If String.IsNullOrEmpty(_state.EntryId) Then Return LocalHandoverAccountInfo.SignedOut()
                Return New LocalHandoverAccountInfo With {
                    .HasEntry = True, .SignedIn = True, .EntryId = _state.EntryId,
                    .Server = _state.Server, .Login = _state.Login, .DeviceName = _state.DeviceName
                }
            End SyncLock
        End Function

        Public Function IsConnectionOwner() As Boolean Implements ILocalHandoverCoordinatorPorts.IsConnectionOwner
            SyncLock _state.Gate
                Return _state.Owner
            End SyncLock
        End Function

        Public Function HeldEntryId() As String Implements ILocalHandoverCoordinatorPorts.HeldEntryId
            SyncLock _state.Gate
                Return _state.EntryId
            End SyncLock
        End Function

        Public Function HoldGeneration() As Long Implements ILocalHandoverCoordinatorPorts.HoldGeneration
            SyncLock _state.Gate
                Return _state.HoldGen
            End SyncLock
        End Function

        Public Function GetCircleStatus() As ExchangeCircleStatusInfo Implements ILocalHandoverCoordinatorPorts.GetCircleStatus
            Return _facade.GetCircleStatus()
        End Function

        Public Function GetCircleHealthAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements ILocalHandoverCoordinatorPorts.GetCircleHealthAsync
            Return _facade.GetCircleHealthAsync(timeoutMs, ct)
        End Function

        Public Function JoinCircleLocalAsync(deviceName As String, existingEntryId As String, timeoutMs As Integer,
                                             ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements ILocalHandoverCoordinatorPorts.JoinCircleLocalAsync
            If JoinEntered IsNot Nothing Then JoinEntered.TrySetResult(True)
            Return _facade.JoinCircleLocalAsync(deviceName, existingEntryId, timeoutMs, ct)
        End Function

        Public Function StartLocalHandoverServerAsync(timeoutMs As Integer,
                                                      ct As CancellationToken) As Task(Of ExchangeLocalHandoverServerResult) Implements ILocalHandoverCoordinatorPorts.StartLocalHandoverServerAsync
            Return _facade.StartLocalHandoverServerAsync(timeoutMs, ct)
        End Function

        Public Function UndoLocalCircleJoinForEntryAsync(expectedEntryId As String, expectedCircleId As String, timeoutMs As Integer,
                                                         ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements ILocalHandoverCoordinatorPorts.UndoLocalCircleJoinForEntryAsync
            Return _facade.UndoLocalCircleJoinForEntryAsync(expectedEntryId, expectedCircleId, timeoutMs, ct)
        End Function

        Public Function RefreshAfterEnrollAsync(ct As CancellationToken) As Task Implements ILocalHandoverCoordinatorPorts.RefreshAfterEnrollAsync
            Interlocked.Increment(_state.RefreshCalls)
            Return Task.CompletedTask
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
        End Sub
    End Class

    Private NotInheritable Class SharedEnrollCliCirclePorts
        Implements IExchangeCliCirclePorts

        Private ReadOnly _state As SharedEnrollState
        Private ReadOnly _facade As ExchangeCircleFacade
        Public JoinEntered As TaskCompletionSource(Of Boolean)

        Public Sub New(state As SharedEnrollState, facade As ExchangeCircleFacade)
            _state = state
            _facade = facade
        End Sub

        Public ReadOnly Property IsSignedIn As Boolean Implements IExchangeCliCirclePorts.IsSignedIn
            Get
                SyncLock _state.Gate
                    Return Not String.IsNullOrEmpty(_state.EntryId)
                End SyncLock
            End Get
        End Property

        Public ReadOnly Property IsPersonal As Boolean Implements IExchangeCliCirclePorts.IsPersonal
            Get
                Return _facade.IsPersonal
            End Get
        End Property

        Public CircleHealth As New ExchangeCircleHealthInfo()

        Public Function GetCircleHealthAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements IExchangeCliCirclePorts.GetCircleHealthAsync
            Return Task.FromResult(CircleHealth)
        End Function

        Public Function StoredDeviceName() As String Implements IExchangeCliCirclePorts.StoredDeviceName
            SyncLock _state.Gate
                Return _state.DeviceName
            End SyncLock
        End Function

        Public Function TakeConnectionAsync(ct As CancellationToken) As Task(Of Boolean) Implements IExchangeCliCirclePorts.TakeConnectionAsync
            SyncLock _state.Gate
                Return Task.FromResult(_state.Owner)
            End SyncLock
        End Function

        Public Function ReleaseConnectionAsync() As Task Implements IExchangeCliCirclePorts.ReleaseConnectionAsync
            Return Task.CompletedTask
        End Function

        Public Function ListMyDevicesAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of MyDevicesReadResult) Implements IExchangeCliCirclePorts.ListMyDevicesAsync
            Return _facade.ListMyDevicesAsync(timeoutMs, ct)
        End Function

        Public Function EnsureCircleAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleEnsureResult) Implements IExchangeCliCirclePorts.EnsureCircleAsync
            Return _facade.EnsureCircleAsync(timeoutMs, ct)
        End Function

        Public Function CreateCircleLinkAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleLinkInviteResult) Implements IExchangeCliCirclePorts.CreateCircleLinkAsync
            Return _facade.CreateCircleLinkAsync(timeoutMs, ct)
        End Function

        Public Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                              confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCliCirclePorts.JoinCircleByLinkAsync
            If JoinEntered IsNot Nothing Then JoinEntered.TrySetResult(True)
            Return _facade.JoinCircleByLinkAsync(input, deviceName, timeoutMs, confirmTrust, ct)
        End Function

        Public Function RemoveCircleMemberAsync(deviceId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCliCirclePorts.RemoveCircleMemberAsync
            Return _facade.RemoveCircleMemberAsync(deviceId, timeoutMs, ct)
        End Function

        Public Function GetAccessMode() As ExchangeKitAccessMode Implements IExchangeCliCirclePorts.GetAccessMode
            Return ExchangeKitAccessMode.Strict
        End Function

        Public Function SetAccessMode(mode As ExchangeKitAccessMode) As Boolean Implements IExchangeCliCirclePorts.SetAccessMode
            Return False
        End Function

        Public Sub AppendModeLog(mode As ExchangeKitAccessMode, hasYes As Boolean, callerPid As Integer) Implements IExchangeCliCirclePorts.AppendModeLog
        End Sub

        Public Function CallerPid() As Integer Implements IExchangeCliCirclePorts.CallerPid
            Return Environment.ProcessId
        End Function
    End Class

    Private NotInheritable Class SharedEnrollCliPorts
        Implements IExchangeCliPorts
        Implements IExchangeCliEnrollLockProvider

        Private ReadOnly _lock As IExchangeEnrollLock
        Private ReadOnly _gate As New Object()
        Public Entry As ExchangeCliEntryInfo
        Public SignInCalls As Integer
        Public FirstStarted As TaskCompletionSource(Of Boolean)
        Public FirstRelease As TaskCompletionSource(Of Boolean)

        Public Sub New(enrollLock As IExchangeEnrollLock)
            _lock = enrollLock
        End Sub

        Public Function EnrollLock() As IExchangeEnrollLock Implements IExchangeCliEnrollLockProvider.EnrollLock
            Return _lock
        End Function

        Public Function GetEntry() As ExchangeCliEntryInfo Implements IExchangeCliPorts.GetEntry
            SyncLock _gate
                Return Entry
            End SyncLock
        End Function

        Public Function TakesCommands() As Boolean Implements IExchangeCliPorts.TakesCommands
            Return False
        End Function

        Public Async Function SignInAsync(input As ExchangeKitSignInInput, login As String, password As String, deviceName As String,
                                          confirmTrust As Func(Of String, String, Boolean),
                                          ct As CancellationToken) As Task(Of ExchangeCliSignInReply) Implements IExchangeCliPorts.SignInAsync
            Dim n = Interlocked.Increment(SignInCalls)
            If n = 1 AndAlso FirstStarted IsNot Nothing Then FirstStarted.TrySetResult(True)
            If n = 1 AndAlso FirstRelease IsNot Nothing Then Await FirstRelease.Task.ConfigureAwait(False)
            SyncLock _gate
                Entry = New ExchangeCliEntryInfo With {
                    .EntryId = "cli-entry-1", .Server = input.Server, .Login = login,
                    .DeviceName = deviceName, .NeedsSignIn = False
                }
            End SyncLock
            Return New ExchangeCliSignInReply With {.Outcome = ExchangeKitSignInOutcome.Added}
        End Function

        Public Function SignInWithPairingCodeAsync(input As ExchangeKitSignInInput, login As String, pairingCode As String, deviceName As String,
                                                   confirmTrust As Func(Of String, String, Boolean),
                                                   ct As CancellationToken) As Task(Of ExchangeCliSignInReply) Implements IExchangeCliPorts.SignInWithPairingCodeAsync
            Return SignInAsync(input, login, pairingCode, deviceName, confirmTrust, ct)
        End Function

        Public Function RegisterAsync(input As ExchangeKitSignInInput, login As String, password As String, deviceName As String,
                                      sharedInvitationWord As String, confirmTrust As Func(Of String, String, Boolean),
                                      ct As CancellationToken) As Task(Of ExchangeCliSignInReply) Implements IExchangeCliPorts.RegisterAsync
            Return SignInAsync(input, login, password, deviceName, confirmTrust, ct)
        End Function

        Public Function SignOutAsync(ct As CancellationToken) As Task(Of Boolean) Implements IExchangeCliPorts.SignOutAsync
            SyncLock _gate
                Entry = Nothing
            End SyncLock
            Return Task.FromResult(True)
        End Function
    End Class

    Private Function MakeSampleLinkText(server As String) As String
        Dim b64 = Function(n As Integer) Convert.ToBase64String(New Byte(n - 1) {}).TrimEnd("="c).Replace("+"c, "-"c).Replace("/"c, "_"c)
        Dim fp = "SHA256:" & Convert.ToBase64String(New Byte(31) {}).TrimEnd("="c)
        Return "FMSLINK1:x=" & Uri.EscapeDataString(server) & "&fp=" & Uri.EscapeDataString(fp) & "&u=lab&c=ABCDEFGH&lid=" & b64(16) &
               "&ls=" & b64(32) & "&inv=" & b64(16) & "&ik=" & b64(32) &
               "&exp=" & (DateTimeOffset.UtcNow.ToUnixTimeSeconds() + 600).ToString(Globalization.CultureInfo.InvariantCulture)
    End Function

    Friend Sub CheckSingleEnrollmentAcrossCallers(root As String)
        Dim baseDir = Path.Combine(root, "enroll-3callers-test")
        Directory.CreateDirectory(baseDir)
        Dim secretsDir = Path.Combine(baseDir, "secrets-never-created")
        Dim linkFileA = Path.Combine(baseDir, "join-a.fmslink")
        Dim linkFileB = Path.Combine(baseDir, "join-b.fmslink")
        Dim secretFile = Path.Combine(baseDir, "secret.txt")
        File.WriteAllText(linkFileA, MakeSampleLinkText("server-a.invalid:443"), New UTF8Encoding(False))
        File.WriteAllText(linkFileB, MakeSampleLinkText("server-b.invalid:443"), New UTF8Encoding(False))
        File.WriteAllText(secretFile, "test-secret-value", New UTF8Encoding(False))
        Dim lock1 As New SecretsDirectoryExchangeEnrollLock(Function() secretsDir)
        Dim lock2 As New SecretsDirectoryExchangeEnrollLock(Function() secretsDir)
        Dim lock3 As New SecretsDirectoryExchangeEnrollLock(Function() secretsDir)

        ' Scenario 1: Background handover enrolls first; Window link + CLI link wait and reuse.
        Dim s1 As New SharedEnrollState() With {
            .LocalEnrollStarted = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously),
            .LocalEnrollRelease = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
        }
        Dim ok1 = False
        Using f1 As New ExchangeCircleFacade(New SharedEnrollCirclePorts(s1), lock1),
              f2 As New ExchangeCircleFacade(New SharedEnrollCirclePorts(s1), lock2),
              f3 As New ExchangeCircleFacade(New SharedEnrollCirclePorts(s1), lock3),
              coord As New ExchangeLocalHandoverCoordinator(New SharedEnrollHandoverPorts(s1, f1),
                                                            New FileLocalHandoverUndoStore(Function() secretsDir),
                                                            enableTimer:=False)
            Dim notices1 As New List(Of SamePcNoticeChangeEventArgs)()
            AddHandler coord.SamePcNoticeChanged, Sub(sender, e)
                                                      SyncLock notices1
                                                          notices1.Add(e)
                                                      End SyncLock
                                                  End Sub
            Dim linkInput = ExchangeKitCircleLinkInput.FromText(File.ReadAllText(linkFileA))
            Dim cliOut As New StringWriter()
            Dim cliErr As New StringWriter()
            Dim cliPorts As New SharedEnrollCliCirclePorts(s1, f3) With {
                .JoinEntered = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
            }
            Dim tBg = Task.Run(Function() coord.TryDiscoverOnceAsync())
            s1.LocalEnrollStarted.Task.Wait(2000)
            Dim tWin = Task.Run(Function() f2.JoinCircleByLinkAsync(linkInput, "PC (FileDO)"))
            Dim tCli = Task.Run(Function() ExchangeCli.Run({"exchange", "link", "--from", linkFileA, "--json"}, Nothing, cliOut, cliErr, cliPorts))
            cliPorts.JoinEntered.Task.Wait(2000)
            Thread.Sleep(40)
            Dim waitedProperly = s1.EnrollCalls = 1 AndAlso Not tWin.IsCompleted AndAlso Not tCli.IsCompleted
            s1.LocalEnrollRelease.TrySetResult(True)
            Task.WaitAll({tBg, tWin, tCli}, 4000)
            Dim winReply = tWin.Result
            Dim cliExit = tCli.Result
            Dim cliJson = cliOut.ToString()
            Dim cliJoined = False
            Try
                Using doc = System.Text.Json.JsonDocument.Parse(cliJson)
                    Dim dataEl As System.Text.Json.JsonElement
                    Dim outEl As System.Text.Json.JsonElement
                    If doc.RootElement.TryGetProperty("data", dataEl) AndAlso dataEl.TryGetProperty("outcome", outEl) Then
                        cliJoined = String.Equals(outEl.GetString(), "joined", StringComparison.Ordinal)
                    End If
                End Using
            Catch
                cliJoined = False
            End Try
            ok1 = waitedProperly AndAlso
                  s1.EnrollCalls = 1 AndAlso s1.JoinLocalCalls = 1 AndAlso s1.JoinLinkCalls = 0 AndAlso
                  tBg.Result AndAlso notices1.Count = 1 AndAlso
                  winReply.Succeeded AndAlso winReply.ReusedExisting AndAlso
                  winReply.EntryId = "entry-1" AndAlso winReply.DeviceId = "dev-1" AndAlso
                  winReply.CircleId = "circle-1" AndAlso winReply.Epoch = 1UI AndAlso
                  cliExit = 0 AndAlso cliJoined AndAlso File.Exists(linkFileA) AndAlso
                  Not Directory.Exists(secretsDir)
            linkInput?.Dispose()
            coord.StopAsync(500).GetAwaiter().GetResult()
        End Using

        ' Scenario 2a: Reverse order - Window link enrolls first; Background handover + CLI wait and reuse.
        Dim s2 As New SharedEnrollState() With {
            .LinkEnrollStarted = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously),
            .LinkEnrollRelease = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
        }
        Dim ok2a = False
        Using f1 As New ExchangeCircleFacade(New SharedEnrollCirclePorts(s2), lock1),
              f2 As New ExchangeCircleFacade(New SharedEnrollCirclePorts(s2), lock2),
              f3 As New ExchangeCircleFacade(New SharedEnrollCirclePorts(s2), lock3)
            Dim bgPorts As New SharedEnrollHandoverPorts(s2, f1) With {
                .JoinEntered = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
            }
            Using coord As New ExchangeLocalHandoverCoordinator(bgPorts,
                                                                New FileLocalHandoverUndoStore(Function() secretsDir),
                                                                enableTimer:=False)
                Dim linkInput = ExchangeKitCircleLinkInput.FromText(File.ReadAllText(linkFileA))
                Dim cliOut As New StringWriter()
                Dim cliErr As New StringWriter()
                Dim cliPorts As New SharedEnrollCliCirclePorts(s2, f3) With {
                    .JoinEntered = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
                }
                Dim tWin = Task.Run(Function() f2.JoinCircleByLinkAsync(linkInput, "PC (FileDO)"))
                s2.LinkEnrollStarted.Task.Wait(2000)
                Dim tBg = Task.Run(Function() coord.TryDiscoverOnceAsync())
                Dim tCli = Task.Run(Function() ExchangeCli.Run({"exchange", "link", "--from", linkFileA, "--json"}, Nothing, cliOut, cliErr, cliPorts))
                bgPorts.JoinEntered.Task.Wait(2000)
                cliPorts.JoinEntered.Task.Wait(2000)
                Thread.Sleep(40)
                s2.LinkEnrollRelease.TrySetResult(True)
                Task.WaitAll({tWin, tBg, tCli}, 4000)
                ok2a = s2.EnrollCalls = 1 AndAlso s2.JoinLinkCalls = 1 AndAlso s2.JoinLocalCalls = 0 AndAlso
                       tWin.Result.Succeeded AndAlso Not tWin.Result.ReusedExisting AndAlso
                       tBg.Result AndAlso s2.RefreshCalls = 1 AndAlso coord.PendingNotice Is Nothing AndAlso
                       tCli.Result = 0 AndAlso File.Exists(linkFileA)
                linkInput?.Dispose()
                coord.StopAsync(500).GetAwaiter().GetResult()
            End Using
        End Using

        ' Scenario 2b: Concurrent CLI exchange sign-in callers share the enrollment lock.
        Dim cliSignInPorts As New SharedEnrollCliPorts(lock1) With {
            .FirstStarted = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously),
            .FirstRelease = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
        }
        Dim outA As New StringWriter()
        Dim errA As New StringWriter()
        Dim outB As New StringWriter()
        Dim errB As New StringWriter()
        Dim tSignInA = Task.Run(Function() ExchangeCli.Run({"exchange", "sign-in", "--server", "server-a.invalid:443", "--login", "owner@example", "--secret-file", secretFile, "--json"}, cliSignInPorts, outA, errA))
        cliSignInPorts.FirstStarted.Task.Wait(2000)
        Dim tSignInB = Task.Run(Function() ExchangeCli.Run({"exchange", "sign-in", "--server", "server-a.invalid:443", "--login", "owner@example", "--secret-file", secretFile, "--json"}, cliSignInPorts, outB, errB))
        Thread.Sleep(40)
        Dim signInWaited = cliSignInPorts.SignInCalls = 1 AndAlso Not tSignInB.IsCompleted
        cliSignInPorts.FirstRelease.TrySetResult(True)
        Task.WaitAll({tSignInA, tSignInB}, 4000)
        Dim secondOutcomeAlready = False
        Try
            Using doc = System.Text.Json.JsonDocument.Parse(outB.ToString())
                Dim dataEl As System.Text.Json.JsonElement
                Dim outEl As System.Text.Json.JsonElement
                If doc.RootElement.TryGetProperty("data", dataEl) AndAlso dataEl.TryGetProperty("outcome", outEl) Then
                    secondOutcomeAlready = String.Equals(outEl.GetString(), "already", StringComparison.Ordinal)
                End If
            End Using
        Catch
            secondOutcomeAlready = False
        End Try
        Dim ok2b = signInWaited AndAlso cliSignInPorts.SignInCalls = 1 AndAlso tSignInA.Result = 0 AndAlso tSignInB.Result = 0 AndAlso secondOutcomeAlready

        ' Scenario 3: Failure recovery, different-server mismatch refusal, and waiter cancellation.
        Dim s3a As New SharedEnrollState() With {.FailNextEnroll = True}
        Dim ok3a = False
        Using f1 As New ExchangeCircleFacade(New SharedEnrollCirclePorts(s3a), lock1),
              f2 As New ExchangeCircleFacade(New SharedEnrollCirclePorts(s3a), lock2)
            Dim rFail = f1.JoinCircleLocalAsync("PC", "").GetAwaiter().GetResult()
            Dim rNext = f2.JoinCircleLocalAsync("PC", "").GetAwaiter().GetResult()
            ok3a = Not rFail.Succeeded AndAlso rNext.Succeeded AndAlso s3a.EnrollCalls = 2
        End Using

        Dim s3b As New SharedEnrollState() With {
            .LocalEnrollStarted = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously),
            .LocalEnrollRelease = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
        }
        Dim ok3b = False
        Using f1 As New ExchangeCircleFacade(New SharedEnrollCirclePorts(s3b), lock1),
              f2 As New ExchangeCircleFacade(New SharedEnrollCirclePorts(s3b), lock2)
            Dim linkB = ExchangeKitCircleLinkInput.FromText(File.ReadAllText(linkFileB))
            Dim tFirst = Task.Run(Function() f1.JoinCircleLocalAsync("PC", ""))
            s3b.LocalEnrollStarted.Task.Wait(2000)
            Dim tOther = Task.Run(Function() f2.JoinCircleByLinkAsync(linkB, "PC"))
            Thread.Sleep(40)
            s3b.LocalEnrollRelease.TrySetResult(True)
            Task.WaitAll({tFirst, tOther}, 4000)
            ok3b = s3b.EnrollCalls = 1 AndAlso tFirst.Result.Succeeded AndAlso
                   Not tOther.Result.Succeeded AndAlso tOther.Result.Outcome = ExchangeKitCircleOutcome.Cancelled AndAlso
                   tOther.Result.RefusalReason = "entry-changed"
            linkB?.Dispose()
        End Using

        Dim ok3c = False
        Dim held = lock1.AcquireAsync().GetAwaiter().GetResult()
        Using cts As New CancellationTokenSource()
            Dim waiter = Task.Run(Function() lock2.AcquireAsync(cts.Token))
            Thread.Sleep(40)
            cts.Cancel()
            Dim cancelled = False
            Try
                waiter.GetAwaiter().GetResult()
            Catch ex As OperationCanceledException
                cancelled = True
            End Try
            held.Dispose()
            Dim afterLease = lock3.AcquireAsync().GetAwaiter().GetResult()
            afterLease.Dispose()
            ok3c = cancelled
        End Using

        Check("local-handover:single-enroll-three-callers",
              ok1 AndAlso ok2a AndAlso ok2b AndAlso ok3a AndAlso ok3b AndAlso ok3c,
              $"s1={ok1} s2a={ok2a} s2b={ok2b} s3a={ok3a} s3b={ok3b} s3c={ok3c} e1={s1.EnrollCalls} e2={s2.EnrollCalls} cliCalls={cliSignInPorts.SignInCalls}")
    End Sub

    Private Sub CheckNoSiblingSilentAndLaterTick(root As String)
        Dim secretsDir = Path.Combine(root, "local-no-sibling")
        Dim undoStore As New FileLocalHandoverUndoStore(Function() secretsDir)
        Dim ports As New FakeHandoverPorts() With {.SiblingPresent = False}
        Dim notices As New List(Of SamePcNoticeChangeEventArgs)()
        Dim win As New Object()

        Using coord As New ExchangeLocalHandoverCoordinator(ports, undoStore, enableTimer:=False)
            AddHandler coord.SamePcNoticeChanged, Sub(s, e) notices.Add(e)

            coord.AttachWindowAsync(win).GetAwaiter().GetResult()
            Dim retryResult = coord.TryDiscoverOnceAsync().GetAwaiter().GetResult()
            Dim dirCreated = Directory.Exists(secretsDir) AndAlso Directory.GetFiles(secretsDir, "*", SearchOption.AllDirectories).Length > 0
            Dim silentOk = Not retryResult AndAlso
                           ports.JoinCalls = 2 AndAlso
                           ports.EnrollCalls = 0 AndAlso
                           ports.NetworkCalls = 0 AndAlso
                           ports.CircleCreateCalls = 0 AndAlso
                           ports.ServerStartCalls = 0 AndAlso
                           Not dirCreated AndAlso
                           notices.Count = 0 AndAlso
                           Not coord.IsServing

            ports.SiblingPresent = True
            Dim joined = coord.TryDiscoverOnceAsync().GetAwaiter().GetResult()
            Dim laterOk = joined AndAlso
                          ports.EnrollCalls = 1 AndAlso
                          ports.NetworkCalls = 1 AndAlso
                          ports.RefreshCalls = 1 AndAlso
                          ports.ServerStartCalls = 1 AndAlso
                          coord.IsServing AndAlso
                          notices.Count = 1 AndAlso
                          notices(0).Notice IsNot Nothing AndAlso
                          Object.ReferenceEquals(notices(0).RecipientWindow, win)

            coord.StopAsync(500).GetAwaiter().GetResult()
            Check("local-handover:no-sibling-silent-and-later-tick",
                  silentOk AndAlso laterOk,
                  $"silent={silentOk} later={laterOk} joins={ports.JoinCalls} enrolls={ports.EnrollCalls} net={ports.NetworkCalls} srv={ports.ServerStartCalls} notices={notices.Count} dirCreated={dirCreated}")
        End Using
    End Sub

    Private Sub CheckEnrollReuseAndAccountMismatch(root As String)
        ' (a) Signed-out enrollment runs before connection ownership.
        Dim pEnroll As New FakeHandoverPorts() With {.SiblingPresent = True, .Owner = False}
        Using cEnroll As New ExchangeLocalHandoverCoordinator(pEnroll, New FileLocalHandoverUndoStore(Function() Path.Combine(root, "lh-a")), enableTimer:=False)
            Dim okA = cEnroll.TryDiscoverOnceAsync().GetAwaiter().GetResult() AndAlso pEnroll.EnrollCalls = 1 AndAlso pEnroll.LastExistingEntryId = ""
            cEnroll.StopAsync(500).GetAwaiter().GetResult()

            ' (b) Signed in to same server & login reuses existingEntryId with 0 enrollment.
            Dim pReuse As New FakeHandoverPorts() With {
                .SiblingPresent = True,
                .Owner = True,
                .HeldId = "entry-same",
                .HoldGen = 1,
                .Account = New LocalHandoverAccountInfo With {
                    .HasEntry = True, .SignedIn = True, .EntryId = "entry-same",
                    .Server = "exchange.example:8443", .Login = "OWNER@EXAMPLE", .DeviceName = "Desk"
                },
                .Status = ExchangeCircleStatusInfo.Inactive("entry-same")
            }
            Dim okB = False
            Using cReuse As New ExchangeLocalHandoverCoordinator(pReuse, New FileLocalHandoverUndoStore(Function() Path.Combine(root, "lh-b")), enableTimer:=False)
                okB = cReuse.TryDiscoverOnceAsync().GetAwaiter().GetResult() AndAlso
                      pReuse.EnrollCalls = 0 AndAlso pReuse.ReuseCalls = 1 AndAlso
                      pReuse.LastExistingEntryId = "entry-same" AndAlso cReuse.PendingNotice IsNot Nothing AndAlso
                      Not cReuse.PendingNotice.DidEnrollNewAccount
                cReuse.StopAsync(500).GetAwaiter().GetResult()
            End Using

            ' (c) Different server -> no mutation.
            Dim pDiffSrv As New FakeHandoverPorts() With {
                .SiblingPresent = True, .Owner = True, .HeldId = "entry-other-srv", .HoldGen = 1,
                .Account = New LocalHandoverAccountInfo With {
                    .HasEntry = True, .SignedIn = True, .EntryId = "entry-other-srv",
                    .Server = "other.example:8443", .Login = "owner@example"
                },
                .Status = ExchangeCircleStatusInfo.Inactive("entry-other-srv")
            }
            Dim okC = False
            Using cDiffSrv As New ExchangeLocalHandoverCoordinator(pDiffSrv, New FileLocalHandoverUndoStore(Function() Path.Combine(root, "lh-c")), enableTimer:=False)
                okC = Not cDiffSrv.TryDiscoverOnceAsync().GetAwaiter().GetResult() AndAlso
                      pDiffSrv.EnrollCalls = 0 AndAlso pDiffSrv.ReuseCalls = 0 AndAlso
                      Not pDiffSrv.Status.IsActive AndAlso cDiffSrv.PendingNotice Is Nothing AndAlso
                      Not cDiffSrv.IsServing
                cDiffSrv.StopAsync(500).GetAwaiter().GetResult()
            End Using

            ' (d) Different login -> no mutation.
            Dim pDiffLogin As New FakeHandoverPorts() With {
                .SiblingPresent = True, .Owner = True, .HeldId = "entry-other-login", .HoldGen = 1,
                .Account = New LocalHandoverAccountInfo With {
                    .HasEntry = True, .SignedIn = True, .EntryId = "entry-other-login",
                    .Server = "exchange.example:8443", .Login = "someone-else@example"
                },
                .Status = ExchangeCircleStatusInfo.Inactive("entry-other-login")
            }
            Dim okD = False
            Using cDiffLogin As New ExchangeLocalHandoverCoordinator(pDiffLogin, New FileLocalHandoverUndoStore(Function() Path.Combine(root, "lh-d")), enableTimer:=False)
                okD = Not cDiffLogin.TryDiscoverOnceAsync().GetAwaiter().GetResult() AndAlso
                      pDiffLogin.EnrollCalls = 0 AndAlso pDiffLogin.ReuseCalls = 0 AndAlso
                      Not pDiffLogin.Status.IsActive AndAlso cDiffLogin.PendingNotice Is Nothing AndAlso
                      Not cDiffLogin.IsServing
                cDiffLogin.StopAsync(500).GetAwaiter().GetResult()
            End Using

            ' (e) AsksAgain -> 0 join calls / no mutation.
            Dim pAsks As New FakeHandoverPorts() With {
                .SiblingPresent = True,
                .Account = New LocalHandoverAccountInfo With {
                    .HasEntry = True, .SignedIn = False, .EntryId = "entry-revoked",
                    .Server = "exchange.example:8443", .Login = "owner@example"
                }
            }
            Dim okE = False
            Using cAsks As New ExchangeLocalHandoverCoordinator(pAsks, New FileLocalHandoverUndoStore(Function() Path.Combine(root, "lh-e")), enableTimer:=False)
                okE = Not cAsks.TryDiscoverOnceAsync().GetAwaiter().GetResult() AndAlso
                      pAsks.JoinCalls = 0 AndAlso pAsks.ServerStartCalls = 0 AndAlso cAsks.PendingNotice Is Nothing
                cAsks.StopAsync(500).GetAwaiter().GetResult()
            End Using

            ' (f) Concurrent ticks + 2 windows -> strictly 1 join and 1 notice to 1 recipient.
            Dim pConc As New FakeHandoverPorts() With {.SiblingPresent = True}
            Dim joinStarted As New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
            Dim joinRelease As New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
            pConc.OnJoinAsync = Async Function(devName, existingId)
                                    joinStarted.TrySetResult(True)
                                    Await joinRelease.Task.ConfigureAwait(False)
                                    pConc.Account = New LocalHandoverAccountInfo With {
                                        .HasEntry = True, .SignedIn = True, .EntryId = "entry-conc",
                                        .Server = pConc.SiblingServer, .Login = pConc.SiblingLogin
                                    }
                                    pConc.Owner = True
                                    pConc.HeldId = "entry-conc"
                                    pConc.HoldGen = 1
                                    pConc.Status = New ExchangeCircleStatusInfo With {.EntryId = "entry-conc", .IsActive = True, .CircleId = "c-conc", .Epoch = 1UI}
                                    Return New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .EntryId = "entry-conc", .CircleId = "c-conc", .Epoch = 1UI}
                                End Function
            Dim concNotices As New List(Of SamePcNoticeChangeEventArgs)()
            Dim winA As New Object()
            Dim winB As New Object()
            Dim okF = False
            Using cConc As New ExchangeLocalHandoverCoordinator(pConc, New FileLocalHandoverUndoStore(Function() Path.Combine(root, "lh-f")), enableTimer:=False)
                AddHandler cConc.SamePcNoticeChanged, Sub(s, e)
                                                          SyncLock concNotices
                                                              concNotices.Add(e)
                                                          End SyncLock
                                                      End Sub
                Dim t1 = Task.Run(Function() cConc.AttachWindowAsync(winA))
                joinStarted.Task.Wait(2000)
                Dim t2 = Task.Run(Function() cConc.AttachWindowAsync(winB))
                Dim t3 = Task.Run(Function() cConc.TryDiscoverOnceAsync())
                Thread.Sleep(30)
                joinRelease.TrySetResult(True)
                Task.WaitAll({t1, t2, t3}, 3000)
                okF = pConc.JoinCalls = 1 AndAlso
                      concNotices.Count = 1 AndAlso
                      concNotices(0).Notice IsNot Nothing AndAlso
                      Object.ReferenceEquals(concNotices(0).RecipientWindow, winA)
                cConc.StopAsync(500).GetAwaiter().GetResult()
            End Using

            Check("local-handover:enroll-reuse-and-account-mismatch",
                  okA AndAlso okB AndAlso okC AndAlso okD AndAlso okE AndAlso okF,
                  $"a={okA} b={okB} c={okC} d={okD} e={okE} f={okF}")
        End Using
    End Sub

    Private Sub CheckUndoPersistsStaleGuardAndGrants(root As String)
        Dim secretsDir = Path.Combine(root, "lh-undo-secrets")
        Dim grantsDir = Path.Combine(secretsDir, ExternalControlStore.EntriesFolderName, "entry-enrolled")
        Directory.CreateDirectory(grantsDir)
        Dim grantPath = Path.Combine(grantsDir, ExternalControlStore.SettingsFileName)
        Dim grantBytes = Encoding.UTF8.GetBytes("{""listening"":false,""grants"":{""dev-1"":{""status"":""allow""}}}" & vbLf)
        File.WriteAllBytes(grantPath, grantBytes)

        Dim store As New FileLocalHandoverUndoStore(Function() secretsDir)
        Dim ports1 As New FakeHandoverPorts() With {.SiblingPresent = True}
        Dim undoOk = False
        Dim grantsUnchanged = False
        Dim staleAccountOk = False
        Dim staleCircleOk = False
        Dim restartSuppressedOk = False
        Dim explicitClearsOk = False

        Using c1 As New ExchangeLocalHandoverCoordinator(ports1, store, enableTimer:=False)
            Dim joined = c1.TryDiscoverOnceAsync().GetAwaiter().GetResult()
            Dim notice = c1.PendingNotice
            ' Stale notice against different account -> 0 Undo calls.
            Dim origAcct = ports1.Account
            ports1.Account = New LocalHandoverAccountInfo With {.HasEntry = True, .SignedIn = True, .EntryId = "entry-other", .Server = "s", .Login = "l"}
            Dim staleAcctReply = c1.UndoNoticeAsync(notice).GetAwaiter().GetResult()
            staleAccountOk = joined AndAlso staleAcctReply.Outcome = ExchangeKitCircleOutcome.Cancelled AndAlso
                             ports1.UndoCalls = 0 AndAlso c1.PendingNotice Is Nothing
            ports1.Account = origAcct

            ' Re-join to test stale circle guard.
            ports1.Status = ExchangeCircleStatusInfo.Inactive("entry-enrolled")
            Dim joined2 = c1.TryDiscoverOnceAsync().GetAwaiter().GetResult()
            Dim notice2 = c1.PendingNotice
            ports1.Status = New ExchangeCircleStatusInfo With {.EntryId = "entry-enrolled", .IsActive = True, .CircleId = "circle-different", .Epoch = 2UI}
            Dim staleCircleReply = c1.UndoNoticeAsync(notice2).GetAwaiter().GetResult()
            staleCircleOk = joined2 AndAlso staleCircleReply.Outcome = ExchangeKitCircleOutcome.Cancelled AndAlso
                            ports1.UndoCalls = 0 AndAlso c1.PendingNotice Is Nothing

            ' Re-join and Undo validly.
            ports1.Status = ExchangeCircleStatusInfo.Inactive("entry-enrolled")
            Dim joined3 = c1.TryDiscoverOnceAsync().GetAwaiter().GetResult()
            Dim notice3 = c1.PendingNotice
            Dim undoReply = c1.UndoNoticeAsync(notice3).GetAwaiter().GetResult()
            undoOk = joined3 AndAlso undoReply.Succeeded AndAlso ports1.UndoCalls = 1 AndAlso
                     ports1.LastUndoEntryId = "entry-enrolled" AndAlso
                     ports1.LastUndoCircleId = "circle-local-1" AndAlso
                     Not c1.IsServing AndAlso store.IsSuppressed()
            grantsUnchanged = File.ReadAllBytes(grantPath).SequenceEqual(grantBytes)
            c1.StopAsync(500).GetAwaiter().GetResult()
        End Using

        ' Restart with new coordinator over the same FileLocalHandoverUndoStore.
        Dim ports2 As New FakeHandoverPorts() With {.SiblingPresent = True}
        Using c2 As New ExchangeLocalHandoverCoordinator(ports2, store, enableTimer:=False)
            Dim whileSuppressed = c2.TryDiscoverOnceAsync().GetAwaiter().GetResult()
            ' Mere sign-in keeps auto-join suppressed.
            ports2.Account = New LocalHandoverAccountInfo With {.HasEntry = True, .SignedIn = True, .EntryId = "entry-signed", .Server = "exchange.example:8443", .Login = "owner@example"}
            ports2.Owner = True
            ports2.HeldId = "entry-signed"
            ports2.HoldGen = 1
            ports2.Status = ExchangeCircleStatusInfo.Inactive("entry-signed")
            Dim afterSignIn = c2.TryDiscoverOnceAsync().GetAwaiter().GetResult()
            restartSuppressedOk = Not whileSuppressed AndAlso Not afterSignIn AndAlso ports2.JoinCalls = 0

            ' Explicit link clears suppression so discovery can run again.
            c2.NotifyExplicitLinkSucceededAsync().GetAwaiter().GetResult()
            Dim afterClear = c2.TryDiscoverOnceAsync().GetAwaiter().GetResult()
            explicitClearsOk = Not store.IsSuppressed() AndAlso afterClear AndAlso ports2.JoinCalls = 1
            c2.StopAsync(500).GetAwaiter().GetResult()
        End Using

        Check("local-handover:undo-persists-stale-guard-and-grants",
              undoOk AndAlso grantsUnchanged AndAlso staleAccountOk AndAlso staleCircleOk AndAlso restartSuppressedOk AndAlso explicitClearsOk,
              $"undo={undoOk} grants={grantsUnchanged} staleAcct={staleAccountOk} staleCircle={staleCircleOk} restart={restartSuppressedOk} explicit={explicitClearsOk}")
    End Sub

    Private Sub CheckServerLifecycleAndHoldReplacement(root As String)
        ' 1. Facade trap guard: inactive circle and standby NEVER call StartLocalHandoverServerAsync.
        Dim facadePorts As New FakeFacadePorts() With {.EntryId = "e1", .Owner = True, .HeldId = "e1", .Status = ExchangeCircleStatusInfo.Inactive("e1")}
        Dim trapOk = False
        Using facade As New ExchangeCircleFacade(facadePorts)
            Dim rInactive = facade.StartLocalHandoverServerAsync().GetAwaiter().GetResult()
            facadePorts.Owner = False
            facadePorts.Status = New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 1UI}
            Dim rStandby = facade.StartLocalHandoverServerAsync().GetAwaiter().GetResult()
            trapOk = rInactive.Outcome = ExchangeKitCircleOutcome.NoCircleState AndAlso
                     rStandby.Outcome = ExchangeKitCircleOutcome.NotRunning AndAlso
                     facadePorts.StartCalls = 0
        End Using

        ' 2. Coordinator server lifecycle: single active start, entry replacement (e1->e2 active, e2->e3 inactive),
        '    same-entry hold replacement, loss of ownership, and final StopAsync.
        Dim ports As New FakeHandoverPorts() With {
            .Owner = True,
            .HeldId = "e1",
            .HoldGen = 1,
            .Account = New LocalHandoverAccountInfo With {.HasEntry = True, .SignedIn = True, .EntryId = "e1", .Server = "s", .Login = "l"},
            .Status = New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 1UI}
        }
        Dim lifecycleOk = False
        Using coord As New ExchangeLocalHandoverCoordinator(ports, New FileLocalHandoverUndoStore(Function() Path.Combine(root, "lh-srv")), enableTimer:=False)
            coord.SyncServerAsync().GetAwaiter().GetResult()
            coord.SyncServerAsync().GetAwaiter().GetResult()
            Dim singleStart = ports.ServerStartCalls = 1 AndAlso coord.IsServing AndAlso coord.ServingEntryId = "e1"

            ' Entry switch e1 -> e2 (both active, IsOwner stays True).
            ports.Account = New LocalHandoverAccountInfo With {.HasEntry = True, .SignedIn = True, .EntryId = "e2", .Server = "s", .Login = "l2"}
            ports.HeldId = "e2"
            ports.HoldGen = 2
            ports.Status = New ExchangeCircleStatusInfo With {.EntryId = "e2", .IsActive = True, .CircleId = "c2", .Epoch = 1UI}
            coord.NotifyAccountOrCircleChangedAsync().GetAwaiter().GetResult()
            Dim replacedEntry = ports.ServerStartCalls = 2 AndAlso ports.Servers(0).Disposed = 1 AndAlso coord.ServingEntryId = "e2"

            ' Same-entry hold replacement (HoldGeneration bump).
            ports.HoldGen = 3
            coord.NotifyAccountOrCircleChangedAsync().GetAwaiter().GetResult()
            Dim replacedHold = ports.ServerStartCalls = 3 AndAlso ports.Servers(1).Disposed = 1 AndAlso coord.ServingHoldGeneration = 3

            ' Switch to inactive entry e3 -> disposes server and starts NONE.
            ports.Account = New LocalHandoverAccountInfo With {.HasEntry = True, .SignedIn = True, .EntryId = "e3", .Server = "s", .Login = "l3"}
            ports.HeldId = "e3"
            ports.HoldGen = 4
            ports.Status = ExchangeCircleStatusInfo.Inactive("e3")
            coord.NotifyAccountOrCircleChangedAsync().GetAwaiter().GetResult()
            Dim inactiveStopped = ports.ServerStartCalls = 3 AndAlso ports.Servers(2).Disposed = 1 AndAlso Not coord.IsServing

            ' Back to active e2, then lose ownership, then re-acquire and StopAsync.
            ports.Account = New LocalHandoverAccountInfo With {.HasEntry = True, .SignedIn = True, .EntryId = "e2", .Server = "s", .Login = "l2"}
            ports.HeldId = "e2"
            ports.HoldGen = 5
            ports.Status = New ExchangeCircleStatusInfo With {.EntryId = "e2", .IsActive = True, .CircleId = "c2", .Epoch = 1UI}
            coord.NotifyAccountOrCircleChangedAsync().GetAwaiter().GetResult()
            ports.Owner = False
            coord.NotifyAccountOrCircleChangedAsync().GetAwaiter().GetResult()
            Dim lostOwnerStopped = ports.ServerStartCalls = 4 AndAlso ports.Servers(3).Disposed = 1 AndAlso Not coord.IsServing

            ports.Owner = True
            ports.HoldGen = 6
            coord.NotifyAccountOrCircleChangedAsync().GetAwaiter().GetResult()
            coord.StopAsync(500).GetAwaiter().GetResult()
            Dim finalStopped = ports.ServerStartCalls = 5 AndAlso ports.Servers(4).Disposed = 1 AndAlso Not coord.IsServing

            lifecycleOk = singleStart AndAlso replacedEntry AndAlso replacedHold AndAlso inactiveStopped AndAlso lostOwnerStopped AndAlso finalStopped AndAlso ports.CircleCreateCalls = 0
        End Using

        ' 3. Real ExchangeConnectionOwner raises HoldChanged on entry replacement while OwnershipChanged stays silent.
        Dim lockDir = Path.Combine(root, "lh-conn-lock")
        Directory.CreateDirectory(lockDir)
        Dim entryName = "e1"
        Dim ownerEvents As New List(Of Boolean)()
        Dim holdEvents As New List(Of ExchangeConnectionHoldState)()
        Dim connOwner As New ExchangeConnectionOwner(
            Function() lockDir,
            Function() entryName,
            Function(id, ct) Task.FromResult(Of IAsyncDisposable)(New FakeHold()),
            Sub(r)
            End Sub,
            25)
        AddHandler connOwner.OwnershipChanged, Sub(s, v) ownerEvents.Add(v)
        AddHandler connOwner.HoldChanged, Sub(s, st) holdEvents.Add(st)
        Dim connOk = False
        Try
            Dim w As New Object()
            connOwner.AttachWindowAsync(w).GetAwaiter().GetResult()
            entryName = "e2"
            connOwner.RefreshAsync().GetAwaiter().GetResult()
            connOk = ownerEvents.Count = 1 AndAlso ownerEvents(0) AndAlso
                     holdEvents.Count = 2 AndAlso
                     holdEvents(0).IsOwner AndAlso holdEvents(0).EntryId = "e1" AndAlso
                     holdEvents(1).IsOwner AndAlso holdEvents(1).EntryId = "e2" AndAlso
                     holdEvents(1).Generation > holdEvents(0).Generation
        Finally
            connOwner.StopAsync(500).GetAwaiter().GetResult()
        End Try

        Check("local-handover:server-lifecycle-and-hold-replacement",
              trapOk AndAlso lifecycleOk AndAlso connOk,
              $"trap={trapOk} lifecycle={lifecycleOk} conn={connOk} ownerEv={ownerEvents.Count} holdEv={holdEvents.Count}")
    End Sub

    Private Sub CheckWindowNoticeRoutingAndSecrets(root As String)
        Dim sentinelSecret = "SECRET-SENTINEL-XYZ-98765"
        Dim storeDir = Path.Combine(root, "lh-win-settings")
        Dim secretsDir = Path.Combine(root, "lh-win-secrets")
        Directory.CreateDirectory(storeDir)
        Dim settingsStore As New SettingsStore(storeDir)
        Dim undoStore As New FileLocalHandoverUndoStore(Function() secretsDir)
        Dim ports As New FakeHandoverPorts() With {
            .SiblingPresent = True,
            .OnUndoAsync = Function(e, c) Task.FromResult(ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.RevokeFailed, sentinelSecret))
        }

        Dim win1 As New CommanderWindow(settingsStore)
        Dim win2 As New CommanderWindow(settingsStore)
        Try
            Using coord As New ExchangeLocalHandoverCoordinator(ports, undoStore, enableTimer:=False)
                coord.AttachWindowAsync(win1).GetAwaiter().GetResult()
                coord.AttachWindowAsync(win2).GetAwaiter().GetResult()
                Dim pending = coord.PendingNotice
                Dim recipient = coord.PendingRecipient

                win1.HandleSamePcNoticeChanged(recipient, pending)
                win2.HandleSamePcNoticeChanged(recipient, pending)

                Dim w1Shown = ports.JoinCalls = 1 AndAlso pending IsNot Nothing AndAlso
                              win1.CircleNoticeBarControl.Visibility = Visibility.Visible AndAlso
                              AutomationProperties.GetAutomationId(win1.CircleNoticeTextControl) = "notice-same-pc-joined" AndAlso
                              AutomationProperties.GetAutomationId(win1.CircleNoticeRemoveButton) = "notice-same-pc-undo" AndAlso
                              win1.CircleNoticeRemoveButton.Content.ToString() = PersonalTexts.T("notice-same-pc-undo", win1.LanguageCode)
                Dim w2Hidden = win2.CircleNoticeBarControl.Visibility = Visibility.Collapsed

                ' Undo failure carries a secret sentinel in RefusalReason -> localized error text must not leak it.
                Dim undoFailed = Not win1.InvokeSamePcNoticeUndoAsync(coord).GetAwaiter().GetResult()
                Dim failText = ExchangeLocalHandover.UndoFailureText(
                    ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.RevokeFailed, sentinelSecret), "en")
                Dim noLeakText = Not failText.Contains(sentinelSecret, StringComparison.Ordinal) AndAlso
                                 Not pending.ToString().Contains(sentinelSecret, StringComparison.Ordinal) AndAlso
                                 Not ports.Account.ToString().Contains(sentinelSecret, StringComparison.Ordinal) AndAlso
                                 ports.Servers.All(Function(s) Not s.ToString().Contains(s.PipeSecret, StringComparison.Ordinal))

                ' Subsequent successful Undo clears the bar.
                ports.OnUndoAsync = Nothing
                ports.Status = New ExchangeCircleStatusInfo With {.EntryId = "entry-enrolled", .IsActive = True, .CircleId = "circle-local-1", .Epoch = 1UI}
                Dim undoSucceeded = win1.InvokeSamePcNoticeUndoAsync(coord).GetAwaiter().GetResult()
                Dim clearedAfterUndo = win1.CircleNoticeBarControl.Visibility = Visibility.Collapsed

                ' Subsequent device-added notice restores notice-device-added-remove AutomationId.
                Dim dev As New ExchangeCircleDeviceInfo With {.DeviceId = "d2", .Name = "Phone", .Presence = "online", .Status = ExchangeKitMyDeviceStatus.LinkedMember, .IsLinked = True}
                Dim snap1 = ExchangeCircle.BuildMyDevicesSnapshot(True, New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1"}, Array.Empty(Of ExchangeCircleDeviceInfo)(), True, False)
                Dim snap2 = ExchangeCircle.BuildMyDevicesSnapshot(True, New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1"}, {dev}, True, False)
                win1.ObserveJoinNotice(New MyDevicesReadResult With {.EntryId = "e1", .Snapshot = snap1}, "e1")
                win1.ObserveJoinNotice(New MyDevicesReadResult With {.EntryId = "e1", .Snapshot = snap2}, "e1")
                Dim restoredRemoveId = AutomationProperties.GetAutomationId(win1.CircleNoticeRemoveButton) = "notice-device-added-remove"

                ' Scan all written files under settings and secrets folders for sentinel secrets.
                Dim leakedInFiles = False
                For Each folder In {storeDir, secretsDir}
                    If Not Directory.Exists(folder) Then Continue For
                    For Each filePath In Directory.EnumerateFiles(folder, "*", SearchOption.AllDirectories)
                        Dim body = File.ReadAllText(filePath, Encoding.UTF8)
                        If body.Contains(sentinelSecret, StringComparison.Ordinal) OrElse
                           body.Contains("PIPE-SENTINEL-SECRET-99", StringComparison.Ordinal) Then
                            leakedInFiles = True
                        End If
                    Next
                Next

                Check("local-handover:window-notice-routing-and-secrets",
                      w1Shown AndAlso w2Hidden AndAlso undoFailed AndAlso noLeakText AndAlso
                      undoSucceeded AndAlso clearedAfterUndo AndAlso restoredRemoveId AndAlso Not leakedInFiles,
                      $"w1={w1Shown} w2={w2Hidden} fail={undoFailed} noLeak={noLeakText} ok={undoSucceeded} clear={clearedAfterUndo} restore={restoredRemoveId} fileLeak={leakedInFiles}")
                coord.StopAsync(500).GetAwaiter().GetResult()
            End Using
        Finally
            win2.Close()
            win1.Close()
        End Try
    End Sub

    Private Sub CheckTextsFiveLanguages()
        Dim keys = {"exch.local.undo.failed", "exch.local.undo.accountChanged"}
        Dim bad As New List(Of String)()
        For Each k In keys
            For Each lang In SharedPrefs.Languages
                Dim val = ExchangeTexts.T(k, lang)
                If String.IsNullOrWhiteSpace(val) OrElse val = k Then bad.Add(lang & ":" & k)
                If val.Contains("...", StringComparison.Ordinal) OrElse val.Contains(ChrW(&H2014)) OrElse val.Contains(ChrW(&H2013)) Then
                    bad.Add("style:" & lang & ":" & k)
                End If
                If k = "exch.local.undo.failed" AndAlso Not val.Contains("{0}", StringComparison.Ordinal) Then
                    bad.Add("ph:" & lang & ":" & k)
                End If
            Next
        Next
        For Each lang In SharedPrefs.Languages
            Dim joined = PersonalTexts.T("notice-same-pc-joined", lang)
            Dim undo = PersonalTexts.T("notice-same-pc-undo", lang)
            If String.IsNullOrWhiteSpace(joined) OrElse Not joined.Contains("{program}", StringComparison.Ordinal) Then
                bad.Add("ph:" & lang & ":notice-same-pc-joined")
            End If
            If String.IsNullOrWhiteSpace(undo) OrElse undo = "notice-same-pc-undo" Then
                bad.Add(lang & ":notice-same-pc-undo")
            End If
        Next
        Check("local-handover:texts-five-languages", bad.Count = 0, String.Join(", ", bad))
    End Sub

    Private Sub CheckBehindStopsServerAndEpochRestarts(root As String)
        Dim healthyHealth As New ExchangeCircleHealthInfo With {.EntryId = "e1", .IsCircleActive = True, .IsBehind = False, .ShowRelinkNote = False, .MayGiveSecret = True, .LocalEpoch = 1UI}
        Dim behindHealth As New ExchangeCircleHealthInfo With {.EntryId = "e1", .IsCircleActive = True, .IsBehind = True, .ShowRelinkNote = True, .MayGiveSecret = False, .LocalEpoch = 1UI, .HighestPeerEpoch = 2UI}
        Dim ports As New FakeHandoverPorts() With {
            .Owner = True, .HeldId = "e1", .HoldGen = 1,
            .Account = New LocalHandoverAccountInfo With {.HasEntry = True, .SignedIn = True, .EntryId = "e1", .Server = "s", .Login = "l"},
            .Status = New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 1UI},
            .Health = healthyHealth
        }
        Dim coordOk = False
        Using coord As New ExchangeLocalHandoverCoordinator(ports, New FileLocalHandoverUndoStore(Function() Path.Combine(root, "lh-behind")), enableTimer:=False)
            coord.SyncServerAsync().GetAwaiter().GetResult()
            Dim startedOk = ports.ServerStartCalls = 1 AndAlso coord.IsServing

            ports.Health = behindHealth
            coord.SyncServerAsync().GetAwaiter().GetResult()
            Dim stoppedOk = ports.Servers(0).Disposed = 1 AndAlso Not coord.IsServing AndAlso ports.ServerStartCalls = 1
            coord.SyncServerAsync().GetAwaiter().GetResult()
            Dim suppressedOk = Not coord.IsServing AndAlso ports.ServerStartCalls = 1

            ports.Health = New ExchangeCircleHealthInfo With {.EntryId = "e1", .IsCircleActive = True, .IsBehind = False, .ShowRelinkNote = False, .MayGiveSecret = True, .LocalEpoch = 2UI}
            ports.Status = New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 2UI}
            coord.SyncServerAsync().GetAwaiter().GetResult()
            Dim restartedOk = ports.ServerStartCalls = 2 AndAlso coord.IsServing

            ports.Status = New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 3UI}
            coord.SyncServerAsync().GetAwaiter().GetResult()
            Dim replacedOk = ports.Servers(1).Disposed = 1 AndAlso ports.ServerStartCalls = 3 AndAlso coord.IsServing

            coord.StopAsync(500).GetAwaiter().GetResult()
            coordOk = startedOk AndAlso stoppedOk AndAlso suppressedOk AndAlso restartedOk AndAlso replacedOk
        End Using

        Dim facadePorts As New FakeFacadePorts() With {
            .EntryId = "e1", .Owner = True, .HeldId = "e1",
            .Status = New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 1UI},
            .ThrowOnStart = New InvalidOperationException("circle is behind")
        }
        Dim facadeOk = False
        Using facade As New ExchangeCircleFacade(facadePorts)
            Dim res = facade.StartLocalHandoverServerAsync().GetAwaiter().GetResult()
            facadeOk = res.Outcome = ExchangeKitCircleOutcome.Refused AndAlso res.RefusalReason = "behind"
        End Using

        Check("local-handover:behind-stops-server-and-epoch-restarts-r52", coordOk AndAlso facadeOk,
              $"coord={coordOk} facade={facadeOk} starts={ports.ServerStartCalls}")
    End Sub

End Module
