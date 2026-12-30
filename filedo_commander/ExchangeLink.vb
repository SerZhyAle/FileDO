Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading

' Pure helpers, ZXing QR bitmap rendering, facade adapter, and SAS approver coordinator
' for the single-act link window (FILEDO-1649, DEVICE-EXCHANGE 1.43 section 67,
' REMOTE-CONTROL 0.29 rules 32 to 36, WINDOW.md 0.29 sections 3, 4a, and 6).
' Adds no exchange wire and no NuGet package (ZXing ships with Sza.ExchangeKit 0.10.0).
' No secret (link text, circle secret, pairing/SAS code) is written to logs, settings, or ToString().

Public Enum ExchangeLinkMode
    Loading = 0
    ServerUnsupported = 1
    Invite = 2
    JoinByLink = 3
    JoinBySas = 4
End Enum

Friend Interface IExchangeLinkOperations
    ReadOnly Property IsSignedIn As Boolean
    ReadOnly Property IsPersonal As Boolean
    ReadOnly Property IsConnectionOwner As Boolean
    Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo)

    Function GetCircleHealthAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo)
    Function ListMyDevicesAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of MyDevicesReadResult)
    Function EnsureCircleAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleEnsureResult)
    Function CreateCircleLinkAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleLinkInviteResult)
    Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                   confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply)
    Function StartCircleSasApproverAsync(onPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)),
                                         timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleSasApproverResult)
    Function StartCircleSasJoinAsync(approverDeviceId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleSasJoinResult)
End Interface

Friend NotInheritable Class DefaultExchangeLinkOperations
    Implements IExchangeLinkOperations

    Public Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo) Implements IExchangeLinkOperations.CircleStateChanged

    Public Sub New()
        AddHandler ExchangeCircle.CircleStateChanged, AddressOf OnCircleChanged
    End Sub

    Private Sub OnCircleChanged(sender As Object, status As ExchangeCircleStatusInfo)
        RaiseEvent CircleStateChanged(Me, status)
    End Sub

    Public ReadOnly Property IsSignedIn As Boolean Implements IExchangeLinkOperations.IsSignedIn
        Get
            Return CommanderWindow.CurrentState() = ExchangeState.SignedIn
        End Get
    End Property

    Public ReadOnly Property IsPersonal As Boolean Implements IExchangeLinkOperations.IsPersonal
        Get
            Return ExchangeCircle.IsPersonal
        End Get
    End Property

    Public Function GetCircleHealthAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements IExchangeLinkOperations.GetCircleHealthAsync
        Return ExchangeCircle.GetCircleHealthAsync(timeoutMs, ct)
    End Function

    Public ReadOnly Property IsConnectionOwner As Boolean Implements IExchangeLinkOperations.IsConnectionOwner
        Get
            Return ExchangeConnection.IsOwner
        End Get
    End Property

    Public Function ListMyDevicesAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of MyDevicesReadResult) Implements IExchangeLinkOperations.ListMyDevicesAsync
        Return ExchangeCircle.ListMyDevicesAsync(timeoutMs, ct)
    End Function

    Public Function EnsureCircleAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleEnsureResult) Implements IExchangeLinkOperations.EnsureCircleAsync
        Return ExchangeCircle.EnsureCircleAsync(timeoutMs, ct)
    End Function

    Public Function CreateCircleLinkAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleLinkInviteResult) Implements IExchangeLinkOperations.CreateCircleLinkAsync
        Return ExchangeCircle.CreateCircleLinkAsync(timeoutMs, ct)
    End Function

    Public Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                          confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeLinkOperations.JoinCircleByLinkAsync
        Return ExchangeCircle.JoinCircleByLinkAsync(input, deviceName, timeoutMs, confirmTrust, ct)
    End Function

    Public Function StartCircleSasApproverAsync(onPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)),
                                                timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleSasApproverResult) Implements IExchangeLinkOperations.StartCircleSasApproverAsync
        Return ExchangeCircle.StartCircleSasApproverAsync(onPrompt, timeoutMs, ct)
    End Function

    Public Function StartCircleSasJoinAsync(approverDeviceId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleSasJoinResult) Implements IExchangeLinkOperations.StartCircleSasJoinAsync
        Return ExchangeCircle.StartCircleSasJoinAsync(approverDeviceId, timeoutMs, ct)
    End Function
End Class

Friend NotInheritable Class FacadeExchangeLinkOperations
    Implements IExchangeLinkOperations

    Private ReadOnly _facade As ExchangeCircleFacade
    Private ReadOnly _isSignedIn As Func(Of Boolean)
    Private ReadOnly _isOwner As Func(Of Boolean)

    Public Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo) Implements IExchangeLinkOperations.CircleStateChanged

    Public Sub New(facade As ExchangeCircleFacade, isSignedIn As Func(Of Boolean), isOwner As Func(Of Boolean))
        If facade Is Nothing Then Throw New ArgumentNullException(NameOf(facade))
        _facade = facade
        _isSignedIn = If(isSignedIn, Function() False)
        _isOwner = If(isOwner, Function() False)
        AddHandler _facade.CircleStateChanged, AddressOf OnCircleChanged
    End Sub

    Private Sub OnCircleChanged(sender As Object, status As ExchangeCircleStatusInfo)
        RaiseEvent CircleStateChanged(Me, status)
    End Sub

    Public ReadOnly Property IsSignedIn As Boolean Implements IExchangeLinkOperations.IsSignedIn
        Get
            Return _isSignedIn.Invoke()
        End Get
    End Property

    Public ReadOnly Property IsPersonal As Boolean Implements IExchangeLinkOperations.IsPersonal
        Get
            Return _facade.IsPersonal
        End Get
    End Property

    Public ReadOnly Property IsConnectionOwner As Boolean Implements IExchangeLinkOperations.IsConnectionOwner
        Get
            Return _isOwner.Invoke()
        End Get
    End Property

    Public Function GetCircleHealthAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements IExchangeLinkOperations.GetCircleHealthAsync
        Return _facade.GetCircleHealthAsync(timeoutMs, ct)
    End Function

    Public Function ListMyDevicesAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of MyDevicesReadResult) Implements IExchangeLinkOperations.ListMyDevicesAsync
        Return _facade.ListMyDevicesAsync(timeoutMs, ct)
    End Function

    Public Function EnsureCircleAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleEnsureResult) Implements IExchangeLinkOperations.EnsureCircleAsync
        Return _facade.EnsureCircleAsync(timeoutMs, ct)
    End Function

    Public Function CreateCircleLinkAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleLinkInviteResult) Implements IExchangeLinkOperations.CreateCircleLinkAsync
        Return _facade.CreateCircleLinkAsync(timeoutMs, ct)
    End Function

    Public Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                          confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeLinkOperations.JoinCircleByLinkAsync
        Return _facade.JoinCircleByLinkAsync(input, deviceName, timeoutMs, confirmTrust, ct)
    End Function

    Public Function StartCircleSasApproverAsync(onPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)),
                                                timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleSasApproverResult) Implements IExchangeLinkOperations.StartCircleSasApproverAsync
        Return _facade.StartCircleSasApproverAsync(onPrompt, timeoutMs, ct)
    End Function

    Public Function StartCircleSasJoinAsync(approverDeviceId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleSasJoinResult) Implements IExchangeLinkOperations.StartCircleSasJoinAsync
        Return _facade.StartCircleSasJoinAsync(approverDeviceId, timeoutMs, ct)
    End Function
End Class

Public Module ExchangeLink

    Public Const DefaultInviteWaitMs As Integer = 600000
    Public Const DefaultSasWaitMs As Integer = 120000
    Public Const MaxAutoRenews As Integer = 10
    Public Const DefaultQrSizePx As Integer = 280
    Public Const LinkFileFilterSuffix As String = "|*.fmslink;*.png;*.jpg;*.jpeg;*.bmp;*.gif|*.*|*.*"
    Public Const SaveLinkFileFilterSuffix As String = "|*.fmslink|*.*|*.*"

    ' Plain words in all five languages for every ExchangeKitCircleOutcome value.
    ' NotOffered maps directly to WINDOW.md 0.29's my-devices-server-update.
    Public Function OutcomeText(outcome As ExchangeKitCircleOutcome, lang As String) As String
        Select Case outcome
            Case ExchangeKitCircleOutcome.Ok : Return ""
            Case ExchangeKitCircleOutcome.NotOffered : Return PersonalTexts.T("my-devices-server-update", lang)
            Case ExchangeKitCircleOutcome.NoCircleState : Return ExchangeTexts.T("exch.circle.out.noState", lang)
            Case ExchangeKitCircleOutcome.Offline : Return ExchangeTexts.T("exch.circle.out.offline", lang)
            Case ExchangeKitCircleOutcome.Expired : Return ExchangeTexts.T("exch.circle.out.expired", lang)
            Case ExchangeKitCircleOutcome.Refused : Return ExchangeTexts.T("exch.circle.out.refused", lang)
            Case ExchangeKitCircleOutcome.UntrustedPeer : Return ExchangeTexts.T("exch.circle.out.untrustedPeer", lang)
            Case ExchangeKitCircleOutcome.ProofMismatch : Return ExchangeTexts.T("exch.circle.out.proofMismatch", lang)
            Case ExchangeKitCircleOutcome.BadInput : Return ExchangeTexts.T("exch.circle.out.badInput", lang)
            Case ExchangeKitCircleOutcome.BadBox : Return ExchangeTexts.T("exch.circle.out.badBox", lang)
            Case ExchangeKitCircleOutcome.StoreFailed : Return ExchangeTexts.T("exch.circle.out.storeFailed", lang)
            Case ExchangeKitCircleOutcome.PublishFailed : Return ExchangeTexts.T("exch.circle.out.publishFailed", lang)
            Case ExchangeKitCircleOutcome.RevokeFailed : Return ExchangeTexts.T("exch.circle.out.revokeFailed", lang)
            Case ExchangeKitCircleOutcome.EpochOverflow : Return ExchangeTexts.T("exch.circle.out.epochOverflow", lang)
            Case ExchangeKitCircleOutcome.NotRunning : Return ExchangeTexts.T("exch.circle.out.notRunning", lang)
            Case ExchangeKitCircleOutcome.Aborted : Return ExchangeTexts.T("exch.circle.out.aborted", lang)
            Case ExchangeKitCircleOutcome.Cancelled : Return ExchangeTexts.T("exch.circle.out.cancelled", lang)
            Case ExchangeKitCircleOutcome.TimedOut : Return ExchangeTexts.T("exch.circle.out.timedOut", lang)
            Case ExchangeKitCircleOutcome.EnrollmentFailed : Return ExchangeTexts.T("exch.circle.out.enrollmentFailed", lang)
            Case Else : Return ExchangeTexts.T("exch.circle.out.refused", lang)
        End Select
    End Function

    ' Plain words for ExchangeKitCircleLinkInput refusals (never echoing the pasted link).
    Public Function InputRefusalText(input As ExchangeKitCircleLinkInput, lang As String) As String
        If input Is Nothing Then Return ExchangeTexts.T("exch.link.in.empty", lang)
        If input.IsUsable Then Return ""
        Select Case If(input.ReasonToken, "").Trim().ToLowerInvariant()
            Case "empty" : Return ExchangeTexts.T("exch.link.in.empty", lang)
            Case "not-a-link" : Return ExchangeTexts.T("exch.link.in.notLink", lang)
            Case "no-qr-code", "no-qr" : Return ExchangeTexts.T("exch.link.in.noQr", lang)
            Case "file-io-error", "file-unreadable" : Return ExchangeTexts.T("exch.link.in.unreadable", lang)
            Case "file-too-large" : Return ExchangeTexts.T("exch.link.in.tooLarge", lang)
            Case "expired" : Return ExchangeTexts.T("exch.circle.out.expired", lang)
            Case "newer-major", "unsupported-version" : Return ExchangeTexts.T("exch.link.in.newer", lang)
            Case Else : Return ExchangeTexts.T("exch.link.in.invalid", lang)
        End Select
    End Function

    ' True when the kit refused or ended an invite because this device is behind the circle (DEVICE-EXCHANGE 1.57 item JX).
    Public Function IsBehindRefusal(refusalReason As String) As Boolean
        Dim clean = If(refusalReason, "").Trim()
        If clean.Length = 0 Then Return False
        Return String.Equals(clean, "behind", StringComparison.OrdinalIgnoreCase) OrElse
               clean.IndexOf("circle is behind", StringComparison.OrdinalIgnoreCase) >= 0
    End Function

    ' Picks the best linked peer to approve a 6-digit SAS join when signed in and not yet linked.
    ' Relies on BuildMyDevicesSnapshot keeping raw Status/IsLinked inside UnlinkedDevices while
    ' this PC is unlinked.
    Public Function FindSasApprover(snapshot As MyDevicesSnapshot) As ExchangeCircleDeviceInfo
        If snapshot Is Nothing OrElse Not snapshot.SignedIn OrElse snapshot.IsPersonal OrElse snapshot.ServerLacksCircle OrElse
           snapshot.IsBehind OrElse Not snapshot.MayGiveSecret Then
            Return Nothing
        End If
        If snapshot.UnlinkedDevices Is Nothing OrElse snapshot.UnlinkedDevices.Count = 0 Then Return Nothing
        Return snapshot.UnlinkedDevices.
            Where(Function(d) d IsNot Nothing AndAlso Not d.IsThisDevice AndAlso
                              (d.IsLinked OrElse d.Status = ExchangeKitMyDeviceStatus.LinkedMember)).
            OrderBy(Function(d) If(d.IsOnline, 0, 1)).
            ThenBy(Function(d) If(d.Name, ""), StringComparer.CurrentCultureIgnoreCase).
            ThenBy(Function(d) If(d.DeviceId, ""), StringComparer.Ordinal).
            FirstOrDefault()
    End Function

    ' Resolves the single window's active flow without ever asking the user to pick a mode.
    Public Function ChooseMode(snapshot As MyDevicesSnapshot,
                               ByRef sasApprover As ExchangeCircleDeviceInfo,
                               Optional forceJoinOnly As Boolean = False) As ExchangeLinkMode
        sasApprover = Nothing
        If forceJoinOnly Then Return ExchangeLinkMode.JoinByLink
        If snapshot Is Nothing OrElse Not snapshot.SignedIn Then Return ExchangeLinkMode.JoinByLink
        If snapshot.ServerLacksCircle Then Return ExchangeLinkMode.ServerUnsupported
        If snapshot.IsBehind OrElse Not snapshot.MayGiveSecret Then Return ExchangeLinkMode.JoinByLink
        If snapshot.IsPersonal Then Return ExchangeLinkMode.Invite
        sasApprover = FindSasApprover(snapshot)
        If sasApprover IsNot Nothing Then Return ExchangeLinkMode.JoinBySas
        Return ExchangeLinkMode.Invite
    End Function

    ' Renders a QR bitmap using Sza.ExchangeKit's transitive ZXing.Net dependency (no new package).
    Public Function RenderQrBitmap(linkText As String, Optional sizePx As Integer = DefaultQrSizePx) As BitmapSource
        If String.IsNullOrEmpty(linkText) Then Return Nothing
        Dim sz = Math.Max(120, sizePx)
        Dim writer As New ZXing.BarcodeWriterPixelData With {
            .Format = ZXing.BarcodeFormat.QR_CODE,
            .Options = New ZXing.Common.EncodingOptions With {.Width = sz, .Height = sz, .Margin = 2, .PureBarcode = True}
        }
        Dim pixels = writer.Write(linkText)
        If pixels Is Nothing OrElse pixels.Width <= 0 OrElse pixels.Height <= 0 Then Return Nothing
        Dim bmp = BitmapSource.Create(pixels.Width, pixels.Height, 96, 96, PixelFormats.Bgra32, Nothing, pixels.Pixels, pixels.Width * 4)
        bmp.Freeze()
        Return bmp
    End Function

    Public Function IsPictureFile(filePath As String) As Boolean
        Dim ext = IO.Path.GetExtension(If(filePath, "")).ToLowerInvariant()
        Return ext = ".png" OrElse ext = ".jpg" OrElse ext = ".jpeg" OrElse ext = ".bmp" OrElse ext = ".gif"
    End Function

End Module

' Keeps the SAS approver active strictly while this PC is signed in, linked, owns the connection, and is not
' behind (DEVICE-EXCHANGE 1.57 item JX).
' Asks once per session id and refuses overlapping prompts.
Friend NotInheritable Class ExchangeSasApproverHost
    Implements IDisposable

    Private Const MaxRememberedSessions As Integer = 64

    Private ReadOnly _ops As IExchangeLinkOperations
    Private ReadOnly _askPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean))
    Private ReadOnly _gate As New SemaphoreSlim(1, 1)
    Private ReadOnly _seenGate As New Object()
    Private ReadOnly _seenOrder As New Queue(Of String)()
    Private ReadOnly _seenSet As New HashSet(Of String)(StringComparer.Ordinal)

    Private _activeHandle As IExchangeCircleSasApprover
    Private _promptOpen As Integer
    Private _disposed As Integer

    Public Event StateChanged As EventHandler(Of Boolean)

    Public Sub New(ops As IExchangeLinkOperations,
                   askPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)))
        If ops Is Nothing Then Throw New ArgumentNullException(NameOf(ops))
        If askPrompt Is Nothing Then Throw New ArgumentNullException(NameOf(askPrompt))
        _ops = ops
        _askPrompt = askPrompt
    End Sub

    Public ReadOnly Property IsActive As Boolean
        Get
            Return Volatile.Read(_activeHandle) IsNot Nothing AndAlso Volatile.Read(_disposed) = 0
        End Get
    End Property

    Private Function ShouldRun() As Boolean
        Return Volatile.Read(_disposed) = 0 AndAlso
               _ops.IsSignedIn AndAlso _ops.IsPersonal AndAlso _ops.IsConnectionOwner
    End Function

    Public Async Function SyncAsync(Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                                    Optional ct As CancellationToken = Nothing) As Task
        Dim notify As Boolean? = Nothing
        Dim acquired = False
        Try
            ' Read before the gate, so a stop never waits on the network.
            Dim mayGive = Await MayGiveSecretAsync(timeoutMs, ct).ConfigureAwait(False)
            Await _gate.WaitAsync(ct).ConfigureAwait(False)
            acquired = True
            Dim want = mayGive AndAlso ShouldRun()
            Dim has = _activeHandle IsNot Nothing
            If Not want Then
                If has Then
                    Dim stale = _activeHandle
                    _activeHandle = Nothing
                    Await SafeDisposeAsync(stale).ConfigureAwait(False)
                    notify = False
                End If
                Return
            End If
            If has Then Return
            Dim started = Await _ops.StartCircleSasApproverAsync(AddressOf OnPromptAsync, timeoutMs, ct).ConfigureAwait(False)
            If Not ShouldRun() Then
                If started IsNot Nothing AndAlso started.Handle IsNot Nothing Then
                    Await SafeDisposeAsync(started.Handle).ConfigureAwait(False)
                End If
                Return
            End If
            If started IsNot Nothing AndAlso started.Succeeded Then
                _activeHandle = started.Handle
                notify = True
            End If
        Catch ex As ObjectDisposedException
        Catch ex As OperationCanceledException
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            ' approver startup retries on next ownership/circle change
        Finally
            If acquired Then
                Try
                    _gate.Release()
                Catch ex As ObjectDisposedException
                End Try
            End If
        End Try
        If notify.HasValue Then RaiseEvent StateChanged(Me, notify.Value)
    End Function

    ' A read that fails blocks nothing: the kit refuses the approver and the prompt by itself while behind.
    Private Async Function MayGiveSecretAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of Boolean)
        Try
            If Not ShouldRun() Then Return True
            Dim health = Await _ops.GetCircleHealthAsync(timeoutMs, ct).ConfigureAwait(False)
            Return health Is Nothing OrElse health.MayGiveSecret
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            Return True
        End Try
    End Function

    Private Function TryMarkSessionSeen(sessionId As String) As Boolean
        Dim key = If(sessionId, "").Trim()
        If key.Length = 0 Then Return False
        SyncLock _seenGate
            If _seenSet.Contains(key) Then Return False
            _seenSet.Add(key)
            _seenOrder.Enqueue(key)
            While _seenOrder.Count > MaxRememberedSessions
                _seenSet.Remove(_seenOrder.Dequeue())
            End While
            Return True
        End SyncLock
    End Function

    Friend Async Function OnPromptAsync(prompt As ExchangeCircleSasPromptInfo, ct As CancellationToken) As Task(Of Boolean)
        If prompt Is Nothing OrElse Not ShouldRun() Then Return False
        If String.IsNullOrWhiteSpace(prompt.SasCode) Then Return False
        If Not Await MayGiveSecretAsync(ExchangeCircleFacade.DefaultTimeoutMs, ct).ConfigureAwait(False) Then Return False
        If Not TryMarkSessionSeen(prompt.SessionId) Then Return False
        If Interlocked.CompareExchange(_promptOpen, 1, 0) <> 0 Then Return False
        Try
            Return Await _askPrompt.Invoke(prompt, ct).ConfigureAwait(False)
        Catch ex As OperationCanceledException
            Return False
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            Return False
        Finally
            Interlocked.Exchange(_promptOpen, 0)
        End Try
    End Function

    Public Async Function SuspendAsync(Optional ct As CancellationToken = Nothing) As Task
        Dim acquired = False
        Try
            Await _gate.WaitAsync(ct).ConfigureAwait(False)
            acquired = True
            If _activeHandle IsNot Nothing Then
                Dim stale = _activeHandle
                _activeHandle = Nothing
                Await SafeDisposeAsync(stale).ConfigureAwait(False)
            End If
        Catch ex As ObjectDisposedException
        Catch ex As OperationCanceledException
        Finally
            If acquired Then
                Try
                    _gate.Release()
                Catch ex As ObjectDisposedException
                End Try
            End If
        End Try
    End Function

    Public Async Function StopAsync() As Task
        Dim notify = False
        Dim acquired = False
        Try
            Await _gate.WaitAsync().ConfigureAwait(False)
            acquired = True
            If _activeHandle IsNot Nothing Then
                Dim stale = _activeHandle
                _activeHandle = Nothing
                Await SafeDisposeAsync(stale).ConfigureAwait(False)
                notify = True
            End If
        Catch ex As ObjectDisposedException
        Finally
            If acquired Then
                Try
                    _gate.Release()
                Catch ex As ObjectDisposedException
                End Try
            End If
        End Try
        If notify Then RaiseEvent StateChanged(Me, False)
    End Function

    Private Shared Async Function SafeDisposeAsync(handle As IExchangeCircleSasApprover) As Task
        If handle Is Nothing Then Return
        Try
            Await handle.DisposeAsync().ConfigureAwait(False)
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
        End Try
    End Function

    Public Sub Dispose() Implements IDisposable.Dispose
        If Interlocked.Exchange(_disposed, 1) <> 0 Then Return
        Dim stale = Interlocked.Exchange(_activeHandle, Nothing)
        If stale IsNot Nothing Then
            Try
                stale.Dispose()
            Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            End Try
        End If
        _gate.Dispose()
    End Sub
End Class
