Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Threading

' Same-PC automatic circle join, active-only local handover serving, and persistent Undo
' (FILEDO-1651, DEVICE-EXCHANGE 1.43 section 67 item IX, REMOTE-CONTROL 0.29 rule R29,
' WINDOW.md 0.29 sections 3, 4a, 4b, and 6).
'
' Adds no exchange wire of its own: every call goes through ExchangeCircle and Sza.ExchangeKit.
' - While unlinked and not suppressed by a prior Undo, tries JoinCircleLocalAsync at startup and
'   periodically. With no sibling running it stays silent, writes nothing, and raises no notice.
' - Signed out, discovery runs before connection ownership is possible and enrolls automatically.
' - Signed in and unlinked (as connection owner), it passes existingEntryId so the kit joins on
'   the same server/login or refuses another account without mutating it.
' - Undo revokes via UndoLocalCircleJoinForEntryAsync, persists a secret-free marker on this PC
'   so auto-join stays off until an explicit link succeeds, and leaves saved grants untouched.
' - StartLocalHandoverServerAsync is called strictly while this process owns the connection AND
'   GetCircleStatus reports an active circle (trap guard: the kit creates a circle otherwise).
'   The server tracks HoldGeneration and is torn down on every hold replacement, entry switch,
'   ownership loss, Undo, and shutdown.

Public NotInheritable Class LocalHandoverAccountInfo
    Public Property HasEntry As Boolean
    Public Property SignedIn As Boolean
    Public Property EntryId As String = ""
    Public Property Server As String = ""
    Public Property Login As String = ""
    Public Property DeviceName As String = ""

    Public Function MatchesAccount(otherServer As String, otherLogin As String) As Boolean
        Dim aServer = If(Server, "").Trim()
        Dim bServer = If(otherServer, "").Trim()
        Dim aLogin = If(Login, "").Trim()
        Dim bLogin = If(otherLogin, "").Trim()
        If aServer.Length = 0 OrElse bServer.Length = 0 OrElse aLogin.Length = 0 OrElse bLogin.Length = 0 Then Return False
        Return String.Equals(aServer, bServer, StringComparison.OrdinalIgnoreCase) AndAlso
               String.Equals(aLogin, bLogin, StringComparison.OrdinalIgnoreCase)
    End Function

    Public Shared Function SignedOut() As LocalHandoverAccountInfo
        Return New LocalHandoverAccountInfo()
    End Function

    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "LocalHandoverAccount(hasEntry={0}, signedIn={1})", HasEntry, SignedIn)
    End Function
End Class

Public Interface ILocalHandoverUndoStore
    Function IsSuppressed() As Boolean
    Sub MarkSuppressed()
    Sub ClearSuppressed()
End Interface

' Stores a secret-free per-PC suppression marker beside the kit's per-PC store (never in synced
' settings). IsSuppressed() never creates folders or writes to disk.
Public NotInheritable Class FileLocalHandoverUndoStore
    Implements ILocalHandoverUndoStore

    Public Const MarkerFileName As String = "local-handover-undo.json"
    Private Const MarkerSchemaVersion As Integer = 1

    Private ReadOnly _secretsDirectoryProvider As Func(Of String)
    Private ReadOnly _utf8NoBom As New UTF8Encoding(False)

    Public Sub New(Optional secretsDirectoryProvider As Func(Of String) = Nothing)
        _secretsDirectoryProvider = If(secretsDirectoryProvider, AddressOf CommanderExchange.SecretsDirectory)
    End Sub

    Public Function MarkerPath() As String
        Dim dir = _secretsDirectoryProvider.Invoke()
        If String.IsNullOrWhiteSpace(dir) Then Return ""
        Return Path.Combine(dir, MarkerFileName)
    End Function

    Public Function IsSuppressed() As Boolean Implements ILocalHandoverUndoStore.IsSuppressed
        Dim path = MarkerPath()
        If path.Length = 0 OrElse Not File.Exists(path) Then Return False
        Try
            Using doc = JsonDocument.Parse(File.ReadAllText(path, _utf8NoBom))
                Dim prop As JsonElement
                If doc.RootElement.ValueKind = JsonValueKind.Object AndAlso
                   doc.RootElement.TryGetProperty("suppressed", prop) AndAlso
                   prop.ValueKind = JsonValueKind.True Then
                    Return True
                End If
            End Using
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is JsonException OrElse TypeOf ex Is Security.SecurityException
        End Try
        Return False
    End Function

    Public Sub MarkSuppressed() Implements ILocalHandoverUndoStore.MarkSuppressed
        Dim path = MarkerPath()
        If path.Length = 0 Then Return
        Try
            Dim dir = IO.Path.GetDirectoryName(path)
            If Not String.IsNullOrEmpty(dir) Then Directory.CreateDirectory(dir)
            Dim payload = "{""schemaVersion"":" & MarkerSchemaVersion.ToString(CultureInfo.InvariantCulture) & ",""suppressed"":true}" & vbLf
            SettingsStore.WriteAtomic(path, _utf8NoBom.GetBytes(payload))
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is Security.SecurityException
            CommanderAppData.LogSaveFailure("ExchangeLocalHandover", path, ex)
        End Try
    End Sub

    Public Sub ClearSuppressed() Implements ILocalHandoverUndoStore.ClearSuppressed
        Dim path = MarkerPath()
        If path.Length = 0 OrElse Not File.Exists(path) Then Return
        Try
            File.Delete(path)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is Security.SecurityException
        End Try
    End Sub
End Class

Public NotInheritable Class SamePcJoinNotice
    Public Property Generation As Long
    Public Property EntryId As String = ""
    Public Property CircleId As String = ""
    Public Property DidEnrollNewAccount As Boolean

    Public Function Message(lang As String) As String
        Return PersonalTexts.Format("notice-same-pc-joined", lang, "{program}", CommanderExchange.ProgramName(CommanderExchange.Product, lang))
    End Function

    Public Function UndoActionText(lang As String) As String
        Return PersonalTexts.T("notice-same-pc-undo", lang)
    End Function

    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "SamePcJoinNotice(gen={0}, enrolled={1})", Generation, DidEnrollNewAccount)
    End Function
End Class

Public NotInheritable Class SamePcNoticeChangeEventArgs
    Inherits EventArgs

    Public Property RecipientWindow As Object
    Public Property Notice As SamePcJoinNotice
End Class

Public Interface ILocalHandoverCoordinatorPorts
    Inherits IDisposable

    Function CurrentAccount() As LocalHandoverAccountInfo
    Function IsConnectionOwner() As Boolean
    Function HeldEntryId() As String
    Function HoldGeneration() As Long
    Function GetCircleStatus() As ExchangeCircleStatusInfo
    Function GetCircleHealthAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo)
    Function JoinCircleLocalAsync(deviceName As String, existingEntryId As String, timeoutMs As Integer,
                                  ct As CancellationToken) As Task(Of ExchangeCircleJoinReply)
    Function StartLocalHandoverServerAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeLocalHandoverServerResult)
    Function UndoLocalCircleJoinForEntryAsync(expectedEntryId As String, expectedCircleId As String, timeoutMs As Integer,
                                              ct As CancellationToken) As Task(Of ExchangeCircleRotationReply)
    Function RefreshAfterEnrollAsync(ct As CancellationToken) As Task
End Interface

Public NotInheritable Class ExchangeLocalHandoverCoordinator
    Implements IDisposable

    Public Const DefaultDiscoveryIntervalMs As Integer = 30000

    Private ReadOnly _ports As ILocalHandoverCoordinatorPorts
    Private ReadOnly _undoStore As ILocalHandoverUndoStore
    Private ReadOnly _timeoutMs As Integer
    Private ReadOnly _discoveryIntervalMs As Integer
    Private ReadOnly _enableTimer As Boolean

    Private ReadOnly _discoveryGate As New SemaphoreSlim(1, 1)
    Private ReadOnly _serverGate As New SemaphoreSlim(1, 1)
    Private ReadOnly _windowGate As New Object()
    Private ReadOnly _windows As New List(Of Object)()
    Private _activeWindow As Object
    Private _discoveryTimer As Timer
    Private _discoveryTickBusy As Integer

    Private ReadOnly _stateGate As New Object()
    Private _pendingNotice As SamePcJoinNotice
    Private _pendingRecipient As Object
    Private _noticeGeneration As Long

    Private _activeServer As IExchangeLocalHandoverServer
    Private _activeServerEntryId As String = ""
    Private _activeServerHoldGeneration As Long = -1
    ' A moved epoch restarts the server: the kit closes it by itself while behind, and the catch-up moves the epoch.
    Private _activeServerEpoch As UInteger
    Private _disposed As Integer

    Public Event SamePcNoticeChanged As EventHandler(Of SamePcNoticeChangeEventArgs)
    Public Event JoinedLocally As EventHandler(Of SamePcJoinNotice)

    Public Sub New(ports As ILocalHandoverCoordinatorPorts,
                   undoStore As ILocalHandoverUndoStore,
                   Optional timeoutMs As Integer = ExchangeCircleFacade.DefaultTimeoutMs,
                   Optional discoveryIntervalMs As Integer = DefaultDiscoveryIntervalMs,
                   Optional enableTimer As Boolean = True)
        If ports Is Nothing Then Throw New ArgumentNullException(NameOf(ports))
        If undoStore Is Nothing Then Throw New ArgumentNullException(NameOf(undoStore))
        _ports = ports
        _undoStore = undoStore
        _timeoutMs = If(timeoutMs > 0, timeoutMs, ExchangeCircleFacade.DefaultTimeoutMs)
        _discoveryIntervalMs = Math.Max(50, discoveryIntervalMs)
        _enableTimer = enableTimer
    End Sub

    Public ReadOnly Property PendingNotice As SamePcJoinNotice
        Get
            SyncLock _stateGate
                Return _pendingNotice
            End SyncLock
        End Get
    End Property

    Public ReadOnly Property PendingRecipient As Object
        Get
            SyncLock _stateGate
                Return _pendingRecipient
            End SyncLock
        End Get
    End Property

    Public ReadOnly Property IsServing As Boolean
        Get
            Return Volatile.Read(_activeServer) IsNot Nothing AndAlso Volatile.Read(_disposed) = 0
        End Get
    End Property

    Public ReadOnly Property ServingEntryId As String
        Get
            Return Volatile.Read(_activeServerEntryId)
        End Get
    End Property

    Public ReadOnly Property ServingHoldGeneration As Long
        Get
            Return Interlocked.Read(_activeServerHoldGeneration)
        End Get
    End Property

    Private Function IsDisposed() As Boolean
        Return Volatile.Read(_disposed) <> 0
    End Function

    Private Shared Function Normalize(value As String) As String
        Return If(value, "").Trim()
    End Function

    Private Function SelectRecipientLocked() As Object
        If _activeWindow IsNot Nothing AndAlso _windows.Any(Function(w) Object.ReferenceEquals(w, _activeWindow)) Then
            Return _activeWindow
        End If
        If _windows.Count > 0 Then Return _windows(0)
        Return Nothing
    End Function

    Private Function CurrentRecipient() As Object
        SyncLock _windowGate
            Return SelectRecipientLocked()
        End SyncLock
    End Function

    Private Function HasOpenWindows() As Boolean
        SyncLock _windowGate
            Return _windows.Count > 0 AndAlso Not IsDisposed()
        End SyncLock
    End Function

    Private Sub StartDiscoveryTimer()
        If Not _enableTimer Then Return
        SyncLock _windowGate
            If IsDisposed() OrElse _windows.Count = 0 Then Return
            If _discoveryTimer Is Nothing Then
                _discoveryTimer = New Timer(AddressOf OnDiscoveryTick, Nothing, _discoveryIntervalMs, _discoveryIntervalMs)
            End If
        End SyncLock
    End Sub

    Private Sub StopDiscoveryTimer()
        Dim timer As Timer = Nothing
        SyncLock _windowGate
            timer = _discoveryTimer
            _discoveryTimer = Nothing
        End SyncLock
        timer?.Dispose()
    End Sub

    Private Sub OnDiscoveryTick(state As Object)
        If Interlocked.CompareExchange(_discoveryTickBusy, 1, 0) <> 0 Then Return
        Task.Run(Async Function()
                     Try
                         If HasOpenWindows() Then
                             Await TryDiscoverOnceAsync(CancellationToken.None).ConfigureAwait(False)
                             Await SyncServerAsync(CancellationToken.None).ConfigureAwait(False)
                         End If
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                         ' silent discovery never ends the program
                     Finally
                         Interlocked.Exchange(_discoveryTickBusy, 0)
                     End Try
                 End Function)
    End Sub

    Public Async Function AttachWindowAsync(windowKey As Object, Optional ct As CancellationToken = Nothing) As Task
        If windowKey Is Nothing Then Throw New ArgumentNullException(NameOf(windowKey))
        If IsDisposed() Then Return
        SyncLock _windowGate
            If Not _windows.Any(Function(w) Object.ReferenceEquals(w, windowKey)) Then
                _windows.Add(windowKey)
            End If
            If _activeWindow Is Nothing Then _activeWindow = windowKey
        End SyncLock
        StartDiscoveryTimer()
        Await TryDiscoverOnceAsync(ct).ConfigureAwait(False)
        Await SyncServerAsync(ct).ConfigureAwait(False)
    End Function

    Public Sub MarkWindowActive(windowKey As Object)
        If windowKey Is Nothing OrElse IsDisposed() Then Return
        SyncLock _windowGate
            If Not _windows.Any(Function(w) Object.ReferenceEquals(w, windowKey)) Then
                _windows.Add(windowKey)
            End If
            _activeWindow = windowKey
        End SyncLock
    End Sub

    Public Async Function DetachWindowAsync(windowKey As Object, Optional ct As CancellationToken = Nothing) As Task
        Dim reassignNotice As SamePcJoinNotice = Nothing
        Dim reassignRecipient As Object = Nothing
        Dim emptyWindows As Boolean
        SyncLock _windowGate
            If windowKey IsNot Nothing Then
                _windows.RemoveAll(Function(w) Object.ReferenceEquals(w, windowKey))
                If Object.ReferenceEquals(_activeWindow, windowKey) Then _activeWindow = Nothing
            End If
            emptyWindows = _windows.Count = 0
            If Not emptyWindows Then
                reassignRecipient = SelectRecipientLocked()
            End If
        End SyncLock
        If emptyWindows Then
            StopDiscoveryTimer()
            Await StopServerAsync().ConfigureAwait(False)
            Return
        End If
        SyncLock _stateGate
            If _pendingNotice IsNot Nothing AndAlso Object.ReferenceEquals(_pendingRecipient, windowKey) Then
                _pendingRecipient = reassignRecipient
                reassignNotice = _pendingNotice
            End If
        End SyncLock
        If reassignNotice IsNot Nothing Then
            RaiseNoticeChanged(reassignRecipient, reassignNotice)
        End If
    End Function

    ' Attempts one silent same-PC join when unlinked and not suppressed by a prior Undo.
    ' Signed-out discovery runs before connection ownership is possible; signed-in discovery
    ' runs only for the connection owner and passes existingEntryId.
    Public Async Function TryDiscoverOnceAsync(Optional ct As CancellationToken = Nothing) As Task(Of Boolean)
        If IsDisposed() Then Return False
        Dim acquired = False
        Try
            Await _discoveryGate.WaitAsync(ct).ConfigureAwait(False)
            acquired = True
            If IsDisposed() Then Return False
            If _undoStore.IsSuppressed() Then Return False

            Dim acct = SafeAccount()
            If acct.HasEntry AndAlso Not acct.SignedIn Then Return False

            Dim status = SafeCircleStatus()
            If acct.SignedIn AndAlso status IsNot Nothing AndAlso status.IsActive Then Return False

            Dim didEnroll = Not acct.HasEntry
            Dim existingEntryId = ""
            Dim deviceName = ""
            If didEnroll Then
                deviceName = ExchangeDeviceName.DefaultName()
            Else
                Dim cleanEntry = Normalize(acct.EntryId)
                If cleanEntry.Length = 0 Then Return False
                If Not _ports.IsConnectionOwner() Then Return False
                Dim held = Normalize(_ports.HeldEntryId())
                If held.Length > 0 AndAlso Not String.Equals(held, cleanEntry, StringComparison.Ordinal) Then Return False
                existingEntryId = cleanEntry
                deviceName = ExchangeDeviceName.ForSignIn("", acct.DeviceName)
            End If

            Dim reply As ExchangeCircleJoinReply
            Try
                reply = Await _ports.JoinCircleLocalAsync(deviceName, existingEntryId, _timeoutMs, ct).ConfigureAwait(False)
            Catch ex As OperationCanceledException
                Return False
            Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                Return False
            End Try

            If reply Is Nothing OrElse Not reply.Succeeded OrElse IsDisposed() Then Return False

            If didEnroll Then
                Try
                    Await _ports.RefreshAfterEnrollAsync(ct).ConfigureAwait(False)
                Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                    ' post-enroll refresh is best-effort; notice still binds to reply ids
                End Try
            End If

            Dim afterAcct = SafeAccount()
            Dim afterStatus = SafeCircleStatus()
            Dim joinedEntryId = Normalize(reply.EntryId)
            If joinedEntryId.Length = 0 Then joinedEntryId = Normalize(afterAcct.EntryId)
            Dim joinedCircleId = Normalize(reply.CircleId)
            If joinedCircleId.Length = 0 AndAlso afterStatus IsNot Nothing AndAlso afterStatus.IsActive Then
                joinedCircleId = Normalize(afterStatus.CircleId)
            End If

            Dim recipient = CurrentRecipient()
            Dim notice As SamePcJoinNotice
            If reply.ReusedExisting Then
                ' Another caller already enrolled and linked this PC while we waited (FILEDO-1903):
                ' refresh state and start serving, but emit no duplicate/spurious Undo notice.
                notice = New SamePcJoinNotice With {
                    .Generation = 0,
                    .EntryId = joinedEntryId,
                    .CircleId = joinedCircleId,
                    .DidEnrollNewAccount = didEnroll
                }
                RaiseJoinedLocally(notice)
                Await SyncServerAsync(ct).ConfigureAwait(False)
                Return True
            End If
            SyncLock _stateGate
                _noticeGeneration += 1
                notice = New SamePcJoinNotice With {
                    .Generation = _noticeGeneration,
                    .EntryId = joinedEntryId,
                    .CircleId = joinedCircleId,
                    .DidEnrollNewAccount = didEnroll
                }
                _pendingNotice = notice
                _pendingRecipient = recipient
            End SyncLock

            RaiseJoinedLocally(notice)
            RaiseNoticeChanged(recipient, notice)
            Await SyncServerAsync(ct).ConfigureAwait(False)
            Return True
        Catch ex As ObjectDisposedException
            Return False
        Catch ex As OperationCanceledException
            Return False
        Finally
            If acquired Then ReleaseGate(_discoveryGate)
        End Try
    End Function

    ' Starts or tears down the local handover IPC server to match the exact live hold and active circle.
    ' Never calls StartLocalHandoverServerAsync when the circle is inactive or ownership is absent.
    Public Async Function SyncServerAsync(Optional ct As CancellationToken = Nothing) As Task
        Dim acquired = False
        Try
            ' Read before the server gate: it can take a network round trip and must not hold up a stop.
            Dim mayGive = Await MayGiveSecretAsync(ct).ConfigureAwait(False)
            Await _serverGate.WaitAsync(ct).ConfigureAwait(False)
            acquired = True

            Dim wantActive = False
            Dim wantEntry = ""
            Dim wantGen As Long = -1
            Dim wantEpoch As UInteger = 0UI
            If mayGive AndAlso Not IsDisposed() AndAlso _ports.IsConnectionOwner() Then
                Dim acct = SafeAccount()
                Dim cleanEntry = Normalize(acct.EntryId)
                Dim held = Normalize(_ports.HeldEntryId())
                Dim status = SafeCircleStatus()
                Dim statusEntry = If(status Is Nothing, "", Normalize(status.EntryId))
                If acct.SignedIn AndAlso cleanEntry.Length > 0 AndAlso
                   (held.Length = 0 OrElse String.Equals(held, cleanEntry, StringComparison.Ordinal)) AndAlso
                   status IsNot Nothing AndAlso status.IsActive AndAlso
                   (statusEntry.Length = 0 OrElse String.Equals(statusEntry, cleanEntry, StringComparison.Ordinal)) Then
                    wantActive = True
                    wantEntry = cleanEntry
                    wantGen = _ports.HoldGeneration()
                    wantEpoch = status.Epoch
                End If
            End If

            If _activeServer IsNot Nothing Then
                If wantActive AndAlso
                   String.Equals(_activeServerEntryId, wantEntry, StringComparison.Ordinal) AndAlso
                   _activeServerHoldGeneration = wantGen AndAlso
                   _activeServerEpoch = wantEpoch Then
                    Return
                End If
                Await DisposeActiveServerLockedAsync().ConfigureAwait(False)
            End If

            If Not wantActive Then Return

            Dim started As ExchangeLocalHandoverServerResult
            Try
                started = Await _ports.StartLocalHandoverServerAsync(_timeoutMs, ct).ConfigureAwait(False)
            Catch ex As OperationCanceledException
                Return
            Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                Return
            End Try

            If started Is Nothing OrElse Not started.Succeeded Then Return

            Dim stillValid = False
            If Not IsDisposed() AndAlso _ports.IsConnectionOwner() Then
                Dim acctNow = SafeAccount()
                Dim entryNow = Normalize(acctNow.EntryId)
                Dim heldNow = Normalize(_ports.HeldEntryId())
                Dim genNow = _ports.HoldGeneration()
                Dim statusNow = SafeCircleStatus()
                Dim statusEntryNow = If(statusNow Is Nothing, "", Normalize(statusNow.EntryId))
                stillValid = acctNow.SignedIn AndAlso
                             String.Equals(entryNow, wantEntry, StringComparison.Ordinal) AndAlso
                             (heldNow.Length = 0 OrElse String.Equals(heldNow, wantEntry, StringComparison.Ordinal)) AndAlso
                             genNow = wantGen AndAlso
                             statusNow IsNot Nothing AndAlso statusNow.IsActive AndAlso
                             (statusEntryNow.Length = 0 OrElse String.Equals(statusEntryNow, wantEntry, StringComparison.Ordinal))
            End If

            If Not stillValid Then
                Await SafeDisposeServerAsync(started.Server).ConfigureAwait(False)
                Return
            End If

            _activeServer = started.Server
            Volatile.Write(_activeServerEntryId, wantEntry)
            Interlocked.Exchange(_activeServerHoldGeneration, wantGen)
            _activeServerEpoch = wantEpoch
        Catch ex As ObjectDisposedException
        Catch ex As OperationCanceledException
        Finally
            If acquired Then ReleaseGate(_serverGate)
        End Try
    End Function

    ' DEVICE-EXCHANGE 1.57 item JX: a computer that is behind hands the circle to nobody. A read that fails
    ' blocks nothing: the kit's own server start refuses while behind.
    Private Async Function MayGiveSecretAsync(ct As CancellationToken) As Task(Of Boolean)
        If IsDisposed() Then Return True
        Try
            If Not _ports.IsConnectionOwner() Then Return True
            Dim health = Await _ports.GetCircleHealthAsync(_timeoutMs, ct).ConfigureAwait(False)
            Return health Is Nothing OrElse health.MayGiveSecret
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            Return True
        End Try
    End Function

    Public Async Function UndoNoticeAsync(notice As SamePcJoinNotice,
                                          Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleRotationReply)
        If notice Is Nothing Then
            Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "notice-missing")
        End If
        Dim acquired = False
        Try
            Await _discoveryGate.WaitAsync(ct).ConfigureAwait(False)
            acquired = True
            If IsDisposed() Then
                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.NotRunning, "disposed")
            End If

            If Not IsNoticeValidLocked(notice) Then
                ClearPendingIfMatches(notice.Generation)
                Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "account-or-circle-changed")
            End If

            Await StopServerAsync().ConfigureAwait(False)

            Dim reply As ExchangeCircleRotationReply
            Try
                reply = Await _ports.UndoLocalCircleJoinForEntryAsync(notice.EntryId, notice.CircleId, _timeoutMs, ct).ConfigureAwait(False)
            Catch ex As OperationCanceledException
                reply = ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "cancelled")
            Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                reply = ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused, "operation-failed")
            End Try

            If reply IsNot Nothing AndAlso reply.Succeeded Then
                _undoStore.MarkSuppressed()
                ClearPendingIfMatches(notice.Generation)
                Return reply
            End If

            If reply IsNot Nothing AndAlso
               (String.Equals(reply.RefusalReason, "entry-changed", StringComparison.Ordinal) OrElse
                String.Equals(reply.RefusalReason, "circle-changed", StringComparison.Ordinal)) Then
                ClearPendingIfMatches(notice.Generation)
            End If

            Await SyncServerAsync(ct).ConfigureAwait(False)
            Return If(reply, ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused, "empty-result"))
        Catch ex As ObjectDisposedException
            Return ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.NotRunning, "disposed")
        Finally
            If acquired Then ReleaseGate(_discoveryGate)
        End Try
    End Function

    Public Function DismissNotice(Optional expectedGeneration As Long = -1) As Boolean
        Dim dismissed = False
        SyncLock _stateGate
            If _pendingNotice Is Nothing Then Return False
            If expectedGeneration >= 0 AndAlso _pendingNotice.Generation <> expectedGeneration Then Return False
            _pendingNotice = Nothing
            _pendingRecipient = Nothing
            dismissed = True
        End SyncLock
        If dismissed Then RaiseNoticeChanged(Nothing, Nothing)
        Return dismissed
    End Function

    Public Async Function NotifyExplicitLinkSucceededAsync(Optional ct As CancellationToken = Nothing) As Task
        If IsDisposed() Then Return
        _undoStore.ClearSuppressed()
        DismissNotice()
        Await SyncServerAsync(ct).ConfigureAwait(False)
    End Function

    Public Async Function NotifyAccountOrCircleChangedAsync(Optional ct As CancellationToken = Nothing) As Task
        If IsDisposed() Then Return
        Dim stale As SamePcJoinNotice = Nothing
        SyncLock _stateGate
            If _pendingNotice IsNot Nothing AndAlso Not IsNoticeLiveValid(_pendingNotice) Then
                stale = _pendingNotice
                _pendingNotice = Nothing
                _pendingRecipient = Nothing
            End If
        End SyncLock
        If stale IsNot Nothing Then RaiseNoticeChanged(Nothing, Nothing)
        Await SyncServerAsync(ct).ConfigureAwait(False)
    End Function

    Private Function IsNoticeValidLocked(notice As SamePcJoinNotice) As Boolean
        SyncLock _stateGate
            If _pendingNotice Is Nothing Then Return False
            If _pendingNotice.Generation <> notice.Generation Then Return False
            If Not String.Equals(Normalize(_pendingNotice.EntryId), Normalize(notice.EntryId), StringComparison.Ordinal) Then Return False
            If Not String.Equals(Normalize(_pendingNotice.CircleId), Normalize(notice.CircleId), StringComparison.Ordinal) Then Return False
        End SyncLock
        Return IsNoticeLiveValid(notice)
    End Function

    Private Function IsNoticeLiveValid(notice As SamePcJoinNotice) As Boolean
        If notice Is Nothing Then Return False
        Dim acct = SafeAccount()
        Dim wantEntry = Normalize(notice.EntryId)
        If Not acct.SignedIn OrElse wantEntry.Length = 0 Then Return False
        If Not String.Equals(Normalize(acct.EntryId), wantEntry, StringComparison.Ordinal) Then Return False
        Dim status = SafeCircleStatus()
        If status Is Nothing OrElse Not status.IsActive Then Return False
        Dim statusEntry = Normalize(status.EntryId)
        If statusEntry.Length > 0 AndAlso Not String.Equals(statusEntry, wantEntry, StringComparison.Ordinal) Then Return False
        Dim wantCircle = Normalize(notice.CircleId)
        If wantCircle.Length > 0 AndAlso Not String.Equals(Normalize(status.CircleId), wantCircle, StringComparison.Ordinal) Then Return False
        Return True
    End Function

    Private Sub ClearPendingIfMatches(generation As Long)
        Dim cleared = False
        SyncLock _stateGate
            If _pendingNotice IsNot Nothing AndAlso _pendingNotice.Generation = generation Then
                _pendingNotice = Nothing
                _pendingRecipient = Nothing
                cleared = True
            End If
        End SyncLock
        If cleared Then RaiseNoticeChanged(Nothing, Nothing)
    End Sub

    Public Async Function SuspendServerAsync(Optional ct As CancellationToken = Nothing) As Task
        Dim acquired = False
        Try
            Await _serverGate.WaitAsync(ct).ConfigureAwait(False)
            acquired = True
            Await DisposeActiveServerLockedAsync().ConfigureAwait(False)
        Catch ex As ObjectDisposedException
        Catch ex As OperationCanceledException
        Finally
            If acquired Then ReleaseGate(_serverGate)
        End Try
    End Function

    Public Async Function StopServerAsync() As Task
        Dim acquired = False
        Try
            Await _serverGate.WaitAsync().ConfigureAwait(False)
            acquired = True
            Await DisposeActiveServerLockedAsync().ConfigureAwait(False)
        Catch ex As ObjectDisposedException
        Finally
            If acquired Then ReleaseGate(_serverGate)
        End Try
    End Function

    Private Async Function DisposeActiveServerLockedAsync() As Task
        Dim server = _activeServer
        _activeServer = Nothing
        Volatile.Write(_activeServerEntryId, "")
        Interlocked.Exchange(_activeServerHoldGeneration, -1)
        If server IsNot Nothing Then
            Await SafeDisposeServerAsync(server).ConfigureAwait(False)
        End If
    End Function

    Public Async Function StopAsync(Optional timeoutMs As Integer = 2500) As Task
        If Interlocked.Exchange(_disposed, 1) <> 0 Then Return
        StopDiscoveryTimer()
        SyncLock _windowGate
            _windows.Clear()
            _activeWindow = Nothing
        End SyncLock
        SyncLock _stateGate
            _pendingNotice = Nothing
            _pendingRecipient = Nothing
        End SyncLock
        Await StopServerAsync().ConfigureAwait(False)
    End Function

    Private Function SafeAccount() As LocalHandoverAccountInfo
        Try
            Dim info = _ports.CurrentAccount()
            Return If(info, LocalHandoverAccountInfo.SignedOut())
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            Return LocalHandoverAccountInfo.SignedOut()
        End Try
    End Function

    Private Function SafeCircleStatus() As ExchangeCircleStatusInfo
        Try
            Return _ports.GetCircleStatus()
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            Return ExchangeCircleStatusInfo.Inactive()
        End Try
    End Function

    Private Shared Async Function SafeDisposeServerAsync(server As IExchangeLocalHandoverServer) As Task
        If server Is Nothing Then Return
        Try
            Await server.DisposeAsync().ConfigureAwait(False)
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            ' shutdown proceeds even if pipe teardown fails
        End Try
    End Function

    Private Shared Sub ReleaseGate(gate As SemaphoreSlim)
        Try
            gate.Release()
        Catch ex As ObjectDisposedException
        End Try
    End Sub

    Private Sub RaiseNoticeChanged(recipient As Object, notice As SamePcJoinNotice)
        Try
            RaiseEvent SamePcNoticeChanged(Me, New SamePcNoticeChangeEventArgs With {.RecipientWindow = recipient, .Notice = notice})
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            ' observer failure never breaks handover state transitions
        End Try
    End Sub

    Private Sub RaiseJoinedLocally(notice As SamePcJoinNotice)
        Try
            RaiseEvent JoinedLocally(Me, notice)
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            ' observer failure never breaks handover state transitions
        End Try
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        If Interlocked.Exchange(_disposed, 1) = 0 Then
            StopDiscoveryTimer()
            SyncLock _windowGate
                _windows.Clear()
                _activeWindow = Nothing
            End SyncLock
            SyncLock _stateGate
                _pendingNotice = Nothing
                _pendingRecipient = Nothing
            End SyncLock
            Dim server = Interlocked.Exchange(_activeServer, Nothing)
            Volatile.Write(_activeServerEntryId, "")
            Interlocked.Exchange(_activeServerHoldGeneration, -1)
            If server IsNot Nothing Then
                Try
                    server.Dispose()
                Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                End Try
            End If
        End If
        _ports.Dispose()
        _discoveryGate.Dispose()
        _serverGate.Dispose()
    End Sub

End Class

Public Module ExchangeLocalHandover

    Private NotInheritable Class DefaultLocalHandoverCoordinatorPorts
        Implements ILocalHandoverCoordinatorPorts

        Public Function CurrentAccount() As LocalHandoverAccountInfo Implements ILocalHandoverCoordinatorPorts.CurrentAccount
            Dim e = CommanderExchange.Entry()
            If e Is Nothing Then Return LocalHandoverAccountInfo.SignedOut()
            Dim state = CommanderExchange.State()
            Return New LocalHandoverAccountInfo With {
                .HasEntry = True,
                .SignedIn = state = ExchangeState.SignedIn AndAlso Not String.IsNullOrEmpty(e.EntryId),
                .EntryId = If(e.EntryId, "").Trim(),
                .Server = If(e.Server, "").Trim(),
                .Login = If(e.Login, "").Trim(),
                .DeviceName = If(e.DeviceName, "").Trim()
            }
        End Function

        Public Function IsConnectionOwner() As Boolean Implements ILocalHandoverCoordinatorPorts.IsConnectionOwner
            Return ExchangeConnection.IsOwner
        End Function

        Public Function HeldEntryId() As String Implements ILocalHandoverCoordinatorPorts.HeldEntryId
            Return ExchangeConnection.HeldEntryId
        End Function

        Public Function HoldGeneration() As Long Implements ILocalHandoverCoordinatorPorts.HoldGeneration
            Return ExchangeConnection.HoldGeneration
        End Function

        Public Function GetCircleStatus() As ExchangeCircleStatusInfo Implements ILocalHandoverCoordinatorPorts.GetCircleStatus
            Return ExchangeCircle.GetCircleStatus()
        End Function

        Public Function GetCircleHealthAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements ILocalHandoverCoordinatorPorts.GetCircleHealthAsync
            Return ExchangeCircle.GetCircleHealthAsync(timeoutMs, ct)
        End Function

        Public Function JoinCircleLocalAsync(deviceName As String, existingEntryId As String, timeoutMs As Integer,
                                             ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements ILocalHandoverCoordinatorPorts.JoinCircleLocalAsync
            Return ExchangeCircle.JoinCircleLocalAsync(deviceName, existingEntryId, timeoutMs, ct)
        End Function

        Public Function StartLocalHandoverServerAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeLocalHandoverServerResult) Implements ILocalHandoverCoordinatorPorts.StartLocalHandoverServerAsync
            Return ExchangeCircle.StartLocalHandoverServerAsync(timeoutMs, ct)
        End Function

        Public Function UndoLocalCircleJoinForEntryAsync(expectedEntryId As String, expectedCircleId As String, timeoutMs As Integer,
                                                         ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements ILocalHandoverCoordinatorPorts.UndoLocalCircleJoinForEntryAsync
            Return ExchangeCircle.UndoLocalCircleJoinForEntryAsync(expectedEntryId, expectedCircleId, timeoutMs, ct)
        End Function

        Public Async Function RefreshAfterEnrollAsync(ct As CancellationToken) As Task Implements ILocalHandoverCoordinatorPorts.RefreshAfterEnrollAsync
            Await ExchangeConnection.RefreshAsync(ct).ConfigureAwait(False)
            LinkedDevices.RefreshSoon(True)
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
        End Sub
    End Class

    Private ReadOnly _gate As New Object()
    Private _coordinator As ExchangeLocalHandoverCoordinator
    Private _subscribed As Boolean

    Public Event SamePcNoticeChanged As EventHandler(Of SamePcNoticeChangeEventArgs)
    Public Event JoinedLocally As EventHandler(Of SamePcJoinNotice)

    Private Function EnsureCoordinator() As ExchangeLocalHandoverCoordinator
        SyncLock _gate
            If _coordinator Is Nothing Then
                _coordinator = New ExchangeLocalHandoverCoordinator(
                    New DefaultLocalHandoverCoordinatorPorts(),
                    New FileLocalHandoverUndoStore())
                AddHandler _coordinator.SamePcNoticeChanged, AddressOf OnCoordinatorNoticeChanged
                AddHandler _coordinator.JoinedLocally, AddressOf OnCoordinatorJoinedLocally
            End If
            If Not _subscribed Then
                _subscribed = True
                AddHandler ExchangeConnection.HoldChanged, AddressOf OnExternalHoldChanged
                AddHandler ExchangeCircle.CircleStateChanged, AddressOf OnExternalCircleChanged
                AddHandler CommanderExchange.Changed, AddressOf OnExternalExchangeChanged
                ExchangeConnection.RegisterRestartParticipant(_coordinator, AddressOf SuspendServerAsync, Nothing)
            End If
            Return _coordinator
        End SyncLock
    End Function

    Friend Function SuspendServerAsync(Optional ct As CancellationToken = Nothing) As Task
        Dim coord As ExchangeLocalHandoverCoordinator
        SyncLock _gate
            coord = _coordinator
        End SyncLock
        If coord Is Nothing Then Return Task.CompletedTask
        Return coord.SuspendServerAsync(ct)
    End Function

    Private Sub OnCoordinatorNoticeChanged(sender As Object, e As SamePcNoticeChangeEventArgs)
        RaiseEvent SamePcNoticeChanged(Nothing, e)
    End Sub

    Private Sub OnCoordinatorJoinedLocally(sender As Object, notice As SamePcJoinNotice)
        RaiseEvent JoinedLocally(Nothing, notice)
    End Sub

    Private Sub OnExternalHoldChanged(sender As Object, state As ExchangeConnectionHoldState)
        NotifyAccountOrCircleChangedSoon()
    End Sub

    Private Sub OnExternalCircleChanged(sender As Object, status As ExchangeCircleStatusInfo)
        NotifyAccountOrCircleChangedSoon()
    End Sub

    Private Sub OnExternalExchangeChanged(sender As Object, e As EventArgs)
        NotifyAccountOrCircleChangedSoon()
    End Sub

    Private Sub NotifyAccountOrCircleChangedSoon()
        Dim coord As ExchangeLocalHandoverCoordinator
        SyncLock _gate
            coord = _coordinator
        End SyncLock
        If coord Is Nothing Then Return
        Task.Run(Async Function()
                     Try
                         Await coord.NotifyAccountOrCircleChangedAsync().ConfigureAwait(False)
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                     End Try
                 End Function)
    End Sub

    Public Sub AttachWindowSoon(windowKey As Object)
        Dim coord = EnsureCoordinator()
        Task.Run(Async Function()
                     Try
                         Await coord.AttachWindowAsync(windowKey).ConfigureAwait(False)
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                     End Try
                 End Function)
    End Sub

    Public Sub MarkWindowActive(windowKey As Object)
        Dim coord As ExchangeLocalHandoverCoordinator
        SyncLock _gate
            coord = _coordinator
        End SyncLock
        coord?.MarkWindowActive(windowKey)
    End Sub

    Public Sub DetachWindowSoon(windowKey As Object)
        Dim coord As ExchangeLocalHandoverCoordinator
        SyncLock _gate
            coord = _coordinator
        End SyncLock
        If coord Is Nothing Then Return
        Task.Run(Async Function()
                     Try
                         Await coord.DetachWindowAsync(windowKey).ConfigureAwait(False)
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                     End Try
                 End Function)
    End Sub

    Public Function DismissNotice(Optional expectedGeneration As Long = -1) As Boolean
        Dim coord As ExchangeLocalHandoverCoordinator
        SyncLock _gate
            coord = _coordinator
        End SyncLock
        Return coord IsNot Nothing AndAlso coord.DismissNotice(expectedGeneration)
    End Function

    Public Function UndoNoticeAsync(notice As SamePcJoinNotice,
                                    Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleRotationReply)
        Return EnsureCoordinator().UndoNoticeAsync(notice, ct)
    End Function

    Public Sub NotifyExplicitLinkSucceeded()
        Dim coord = EnsureCoordinator()
        Task.Run(Async Function()
                     Try
                         Await coord.NotifyExplicitLinkSucceededAsync().ConfigureAwait(False)
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                     End Try
                 End Function)
    End Sub

    ' Localized, secret-free failure text for Undo. Never echoes raw RefusalReason or exception text.
    Public Function UndoFailureText(reply As ExchangeCircleRotationReply, lang As String) As String
        If reply IsNot Nothing AndAlso
           (String.Equals(reply.RefusalReason, "account-or-circle-changed", StringComparison.Ordinal) OrElse
            String.Equals(reply.RefusalReason, "entry-changed", StringComparison.Ordinal) OrElse
            String.Equals(reply.RefusalReason, "circle-changed", StringComparison.Ordinal)) Then
            Return ExchangeTexts.T("exch.local.undo.accountChanged", lang)
        End If
        Dim detail = If(reply Is Nothing, "", ExchangeLink.OutcomeText(reply.Outcome, lang))
        If Not String.IsNullOrWhiteSpace(detail) Then
            Return String.Format(CultureInfo.CurrentCulture, ExchangeTexts.T("exch.local.undo.failed", lang), detail)
        End If
        Return ExchangeTexts.T("exch.local.undo.failed", lang).Replace(" {0}", "").Trim()
    End Function

    Public Sub StopForExit()
        Dim coord As ExchangeLocalHandoverCoordinator
        SyncLock _gate
            coord = _coordinator
        End SyncLock
        If coord Is Nothing Then Return
        Try
            Task.Run(Function() coord.StopAsync(2500)).GetAwaiter().GetResult()
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
        End Try
    End Sub

    Friend Sub ResetForTest()
        Dim oldCoord As ExchangeLocalHandoverCoordinator
        Dim wasSubscribed As Boolean
        SyncLock _gate
            oldCoord = _coordinator
            _coordinator = Nothing
            wasSubscribed = _subscribed
            _subscribed = False
        End SyncLock
        If wasSubscribed Then
            RemoveHandler ExchangeConnection.HoldChanged, AddressOf OnExternalHoldChanged
            RemoveHandler ExchangeCircle.CircleStateChanged, AddressOf OnExternalCircleChanged
            RemoveHandler CommanderExchange.Changed, AddressOf OnExternalExchangeChanged
        End If
        If oldCoord IsNot Nothing Then
            ExchangeConnection.UnregisterRestartParticipant(oldCoord)
            RemoveHandler oldCoord.SamePcNoticeChanged, AddressOf OnCoordinatorNoticeChanged
            RemoveHandler oldCoord.JoinedLocally, AddressOf OnCoordinatorJoinedLocally
            Try
                Task.Run(Function() oldCoord.StopAsync(500)).GetAwaiter().GetResult()
            Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            End Try
            oldCoord.Dispose()
        End If
    End Sub

End Module
