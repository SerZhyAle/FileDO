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
        CheckUndoPersistsStaleGuardAndGrants(root)
        CheckServerLifecycleAndHoldReplacement(root)
        CheckWindowNoticeRoutingAndSecrets(root)
        CheckTextsFiveLanguages()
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

End Module
