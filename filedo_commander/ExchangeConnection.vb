Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading

' Holds one live exchange control stream per signed-in PC across all Commander windows and processes
' (FILEDO-1564, DEVICE-EXCHANGE 1.37 section 61 / 1.41 items IJ-IL). Acquiring the hold does not set
' command-v1 or resource-producer; those remain governed by their own opt-in switches. A SecretsDirectory-
' scoped exclusive lock file (connection.lock) coordinates two Commander processes on one PC so only one
' holds the live connection at a time and a surviving process takes over when the owner exits.

Public NotInheritable Class ExchangeConnectionHoldState
    Public Property IsOwner As Boolean
    Public Property EntryId As String = ""
    Public Property Generation As Long
End Class

Public NotInheritable Class ExchangeConnectionOwner

    Public Const LockFileName As String = "connection.lock"
    Public Const DefaultStandbyIntervalMs As Integer = 1500

    Private ReadOnly _secretsDirectoryProvider As Func(Of String)
    Private ReadOnly _entryIdProvider As Func(Of String)
    Private ReadOnly _acquireHoldAsync As Func(Of String, CancellationToken, Task(Of IAsyncDisposable))
    Private ReadOnly _onSignInRequired As Action(Of ExchangeKitSignInRequiredReason)
    Private ReadOnly _standbyIntervalMs As Integer

    Private ReadOnly _gate As New SemaphoreSlim(1, 1)
    Private ReadOnly _windowGate As New Object()
    Private ReadOnly _windows As New HashSet(Of Object)()
    Private _standbyTimer As Timer
    Private _standbyTickBusy As Integer

    Private _lockStream As FileStream
    Private _lockDir As String = ""
    Private _hold As IAsyncDisposable
    Private _heldEntryId As String = ""
    Private _holdGeneration As Long
    Private _isOwner As Integer
    Private _disposed As Boolean

    Public Event OwnershipChanged As EventHandler(Of Boolean)
    Public Event ConnectionRestarted As EventHandler
    Public Event HoldChanged As EventHandler(Of ExchangeConnectionHoldState)

    Public Sub New(Optional secretsDirectoryProvider As Func(Of String) = Nothing,
                   Optional entryIdProvider As Func(Of String) = Nothing,
                   Optional acquireHoldAsync As Func(Of String, CancellationToken, Task(Of IAsyncDisposable)) = Nothing,
                   Optional onSignInRequired As Action(Of ExchangeKitSignInRequiredReason) = Nothing,
                   Optional standbyIntervalMs As Integer = DefaultStandbyIntervalMs)
        _secretsDirectoryProvider = If(secretsDirectoryProvider, AddressOf CommanderExchange.SecretsDirectory)
        _entryIdProvider = If(entryIdProvider, AddressOf DefaultEntryId)
        _acquireHoldAsync = If(acquireHoldAsync, AddressOf DefaultAcquireHoldAsync)
        _onSignInRequired = If(onSignInRequired, AddressOf CommanderExchange.NoteAsksAgain)
        _standbyIntervalMs = Math.Max(10, standbyIntervalMs)
    End Sub

    Public ReadOnly Property IsOwner As Boolean
        Get
            Return Volatile.Read(_isOwner) <> 0
        End Get
    End Property

    Public ReadOnly Property HeldEntryId As String
        Get
            Return Volatile.Read(_heldEntryId)
        End Get
    End Property

    Public ReadOnly Property HoldGeneration As Long
        Get
            Return Interlocked.Read(_holdGeneration)
        End Get
    End Property

    Public ReadOnly Property OpenWindowCount As Integer
        Get
            SyncLock _windowGate
                Return _windows.Count
            End SyncLock
        End Get
    End Property

    Private Shared Function DefaultEntryId() As String
        If CommanderExchange.State() <> ExchangeState.SignedIn Then Return ""
        Dim e = CommanderExchange.Entry()
        Return If(e Is Nothing OrElse String.IsNullOrEmpty(e.EntryId), "", e.EntryId)
    End Function

    Private Shared Async Function DefaultAcquireHoldAsync(entryId As String, ct As CancellationToken) As Task(Of IAsyncDisposable)
        Return Await CommanderExchange.Client().HoldConnectionAsync(entryId, ct).ConfigureAwait(False)
    End Function

    Private Function HasOpenWindows() As Boolean
        SyncLock _windowGate
            Return _windows.Count > 0 AndAlso Not _disposed
        End SyncLock
    End Function

    Private Function IsDisposed() As Boolean
        SyncLock _windowGate
            Return _disposed
        End SyncLock
    End Function

    Private Sub StartStandbyTimer()
        SyncLock _windowGate
            If _disposed OrElse _windows.Count = 0 Then Return
            If _standbyTimer Is Nothing Then
                _standbyTimer = New Timer(AddressOf OnStandbyTick, Nothing, _standbyIntervalMs, _standbyIntervalMs)
            End If
        End SyncLock
    End Sub

    Private Sub StopStandbyTimer()
        Dim timer As Timer = Nothing
        SyncLock _windowGate
            timer = _standbyTimer
            _standbyTimer = Nothing
        End SyncLock
        timer?.Dispose()
    End Sub

    Private Sub OnStandbyTick(state As Object)
        If Interlocked.CompareExchange(_standbyTickBusy, 1, 0) <> 0 Then Return
        Task.Run(Async Function()
                     Try
                         If HasOpenWindows() Then Await SyncAsync(False, CancellationToken.None).ConfigureAwait(False)
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                         ' standby retry never ends the program
                     Finally
                         Interlocked.Exchange(_standbyTickBusy, 0)
                     End Try
                 End Function)
    End Sub

    Public Function AttachWindowAsync(windowKey As Object, Optional ct As CancellationToken = Nothing) As Task
        If windowKey Is Nothing Then Throw New ArgumentNullException(NameOf(windowKey))
        SyncLock _windowGate
            If Not _disposed Then _windows.Add(windowKey)
        End SyncLock
        Return SyncAsync(False, ct)
    End Function

    Public Function DetachWindowAsync(windowKey As Object, Optional ct As CancellationToken = Nothing) As Task
        If windowKey IsNot Nothing Then
            SyncLock _windowGate
                _windows.Remove(windowKey)
            End SyncLock
        End If
        Return SyncAsync(False, ct)
    End Function

    Public Function RefreshAsync(Optional ct As CancellationToken = Nothing) As Task
        Return SyncAsync(False, ct)
    End Function

    Public Function RestartAsync(Optional ct As CancellationToken = Nothing) As Task
        Return SyncAsync(True, ct)
    End Function

    Public Async Function StopAsync(Optional timeoutMs As Integer = 2500) As Task
        SyncLock _windowGate
            _disposed = True
            _windows.Clear()
        End SyncLock
        StopStandbyTimer()
        Dim notifyLost = False
        Dim notifyHold As ExchangeConnectionHoldState = Nothing
        Await _gate.WaitAsync().ConfigureAwait(False)
        Try
            Dim beforeGen = HoldGeneration
            Using cts As New CancellationTokenSource(Math.Max(100, timeoutMs))
                notifyLost = Await ReleaseAllLockedAsync(cts.Token).ConfigureAwait(False)
            End Using
            Dim afterGen = HoldGeneration
            If afterGen <> beforeGen OrElse notifyLost Then
                notifyHold = New ExchangeConnectionHoldState With {.IsOwner = False, .EntryId = "", .Generation = afterGen}
            End If
        Finally
            _gate.Release()
        End Try
        If notifyLost Then RaiseOwnershipChanged(False)
        If notifyHold IsNot Nothing Then RaiseHoldChanged(notifyHold)
    End Function

    Private Async Function SyncAsync(forceRestart As Boolean, ct As CancellationToken) As Task
        Dim notifyState As Boolean? = Nothing
        Dim notifyRestarted = False
        Dim notifyHold As ExchangeConnectionHoldState = Nothing
        Await _gate.WaitAsync(ct).ConfigureAwait(False)
        Try
            Dim wasOwner = IsOwner
            Dim beforeGen = HoldGeneration
            Dim beforeEntry = HeldEntryId
            Dim restarted = Await SyncLockedAsync(forceRestart, ct).ConfigureAwait(False)
            Dim nowOwner = IsOwner
            Dim afterGen = HoldGeneration
            Dim afterEntry = HeldEntryId
            If nowOwner <> wasOwner Then notifyState = nowOwner
            notifyRestarted = restarted AndAlso nowOwner
            If afterGen <> beforeGen OrElse nowOwner <> wasOwner OrElse Not String.Equals(afterEntry, beforeEntry, StringComparison.Ordinal) Then
                notifyHold = New ExchangeConnectionHoldState With {.IsOwner = nowOwner, .EntryId = If(nowOwner, afterEntry, ""), .Generation = afterGen}
            End If
        Finally
            _gate.Release()
        End Try
        If notifyState.HasValue Then RaiseOwnershipChanged(notifyState.Value)
        If notifyHold IsNot Nothing Then RaiseHoldChanged(notifyHold)
        If notifyRestarted Then RaiseConnectionRestarted()
    End Function

    Private Async Function SyncLockedAsync(forceRestart As Boolean, ct As CancellationToken) As Task(Of Boolean)
        Dim entryId = ""
        Dim secretsDir = ""
        If HasOpenWindows() AndAlso Not IsDisposed() Then
            Try
                entryId = If(_entryIdProvider.Invoke(), "")
                secretsDir = If(_secretsDirectoryProvider.Invoke(), "")
            Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is Security.SecurityException
                entryId = ""
                secretsDir = ""
            End Try
        End If

        If Not HasOpenWindows() OrElse IsDisposed() OrElse String.IsNullOrEmpty(entryId) OrElse String.IsNullOrEmpty(secretsDir) Then
            StopStandbyTimer()
            Await ReleaseAllLockedAsync(CancellationToken.None).ConfigureAwait(False)
            Return False
        End If

        Dim dirChanged = _lockStream IsNot Nothing AndAlso Not String.Equals(_lockDir, secretsDir, StringComparison.OrdinalIgnoreCase)
        Dim entryChanged = _hold IsNot Nothing AndAlso Not String.Equals(Volatile.Read(_heldEntryId), entryId, StringComparison.Ordinal)
        Dim holdReleased = TypeOf _hold Is ExchangeKitConnectionHold AndAlso Not DirectCast(_hold, ExchangeKitConnectionHold).IsHeld
        Dim restarted = False
        If forceRestart OrElse entryChanged OrElse dirChanged OrElse holdReleased Then
            restarted = forceRestart AndAlso _hold IsNot Nothing
            Await ReleaseHoldLockedAsync(CancellationToken.None).ConfigureAwait(False)
            If dirChanged Then ReleaseLockLocked()
        End If

        If _hold IsNot Nothing AndAlso _lockStream IsNot Nothing Then
            StopStandbyTimer()
            Volatile.Write(_isOwner, 1)
            Return restarted
        End If

        If _lockStream Is Nothing Then
            If Not TryAcquireLockLocked(secretsDir) Then
                Volatile.Write(_isOwner, 0)
                StartStandbyTimer()
                Return False
            End If
        End If

        Dim acquired As IAsyncDisposable = Nothing
        Try
            acquired = Await _acquireHoldAsync.Invoke(entryId, ct).ConfigureAwait(False)
        Catch ex As ExchangeKitSignInRequiredException
            ReleaseLockLocked()
            StopStandbyTimer()
            Volatile.Write(_isOwner, 0)
            _onSignInRequired?.Invoke(ex.Reason)
            Return False
        Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is Security.SecurityException
            ReleaseLockLocked()
            Volatile.Write(_isOwner, 0)
            If HasOpenWindows() AndAlso Not IsDisposed() Then StartStandbyTimer()
            Return False
        End Try

        If acquired Is Nothing OrElse Not HasOpenWindows() OrElse IsDisposed() Then
            If acquired IsNot Nothing Then Await SafeDisposeHoldAsync(acquired, CancellationToken.None).ConfigureAwait(False)
            ReleaseLockLocked()
            StopStandbyTimer()
            Volatile.Write(_isOwner, 0)
            Return False
        End If

        _hold = acquired
        Volatile.Write(_heldEntryId, entryId)
        Interlocked.Increment(_holdGeneration)
        StopStandbyTimer()
        Volatile.Write(_isOwner, 1)
        Return restarted
    End Function

    Private Function TryAcquireLockLocked(secretsDir As String) As Boolean
        Try
            Directory.CreateDirectory(secretsDir)
            Dim lockPath = Path.Combine(secretsDir, LockFileName)
            _lockStream = New FileStream(lockPath, FileMode.OpenOrCreate, FileAccess.ReadWrite, FileShare.None)
            _lockDir = secretsDir
            Return True
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is Security.SecurityException
            Return False
        End Try
    End Function

    Private Async Function ReleaseAllLockedAsync(ct As CancellationToken) As Task(Of Boolean)
        Dim hadOwner = IsOwner
        Await ReleaseHoldLockedAsync(ct).ConfigureAwait(False)
        ReleaseLockLocked()
        Volatile.Write(_isOwner, 0)
        Return hadOwner
    End Function

    Private Async Function ReleaseHoldLockedAsync(ct As CancellationToken) As Task
        Dim hold = _hold
        _hold = Nothing
        Volatile.Write(_heldEntryId, "")
        If hold IsNot Nothing Then
            Interlocked.Increment(_holdGeneration)
            Await SafeDisposeHoldAsync(hold, ct).ConfigureAwait(False)
        End If
    End Function

    Private Sub ReleaseLockLocked()
        Dim stream = _lockStream
        _lockStream = Nothing
        _lockDir = ""
        ' Never delete connection.lock on Windows: deleting a shared lock file causes ERROR_DELETE_PENDING races.
        stream?.Dispose()
    End Sub

    Private Shared Async Function SafeDisposeHoldAsync(hold As IAsyncDisposable, ct As CancellationToken) As Task
        Try
            Dim kitHold = TryCast(hold, ExchangeKitConnectionHold)
            If kitHold IsNot Nothing Then
                Await kitHold.StopAsync(ct).ConfigureAwait(False)
            Else
                Await hold.DisposeAsync().ConfigureAwait(False)
            End If
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            ' shutdown proceeds even when the server is unreachable or times out
        End Try
    End Function

    Private Sub RaiseOwnershipChanged(isOwner As Boolean)
        Try
            RaiseEvent OwnershipChanged(Me, isOwner)
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            ' observer failure never breaks connection ownership transitions
        End Try
    End Sub

    Private Sub RaiseConnectionRestarted()
        Try
            RaiseEvent ConnectionRestarted(Me, EventArgs.Empty)
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            ' observer failure never breaks connection ownership transitions
        End Try
    End Sub

    Private Sub RaiseHoldChanged(state As ExchangeConnectionHoldState)
        Try
            RaiseEvent HoldChanged(Me, state)
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            ' observer failure never breaks connection ownership transitions
        End Try
    End Sub

End Class

Public Module ExchangeConnection

    Private ReadOnly _ownerGate As New Object()
    Private _owner As ExchangeConnectionOwner = CreateOwner()

    Public Event OwnershipChanged As EventHandler(Of Boolean)
    Public Event ConnectionRestarted As EventHandler
    Public Event HoldChanged As EventHandler(Of ExchangeConnectionHoldState)

    Private Function CreateOwner() As ExchangeConnectionOwner
        Dim owner As New ExchangeConnectionOwner()
        AddHandler owner.OwnershipChanged, AddressOf OnOwnerOwnershipChanged
        AddHandler owner.ConnectionRestarted, AddressOf OnOwnerConnectionRestarted
        AddHandler owner.HoldChanged, AddressOf OnOwnerHoldChanged
        Return owner
    End Function

    Private Function CurrentOwner() As ExchangeConnectionOwner
        SyncLock _ownerGate
            Return _owner
        End SyncLock
    End Function

    Private Sub OnOwnerOwnershipChanged(sender As Object, isOwner As Boolean)
        RaiseEvent OwnershipChanged(Nothing, isOwner)
    End Sub

    Private Sub OnOwnerConnectionRestarted(sender As Object, e As EventArgs)
        RaiseEvent ConnectionRestarted(Nothing, e)
    End Sub

    Private Sub OnOwnerHoldChanged(sender As Object, state As ExchangeConnectionHoldState)
        RaiseEvent HoldChanged(Nothing, state)
    End Sub

    Public ReadOnly Property IsOwner As Boolean
        Get
            Return CurrentOwner().IsOwner
        End Get
    End Property

    Public ReadOnly Property HeldEntryId As String
        Get
            Return CurrentOwner().HeldEntryId
        End Get
    End Property

    Public ReadOnly Property HoldGeneration As Long
        Get
            Return CurrentOwner().HoldGeneration
        End Get
    End Property

    Public ReadOnly Property OpenWindowCount As Integer
        Get
            Return CurrentOwner().OpenWindowCount
        End Get
    End Property

    Public Function AttachWindowAsync(windowKey As Object, Optional ct As CancellationToken = Nothing) As Task
        Return CurrentOwner().AttachWindowAsync(windowKey, ct)
    End Function

    Public Function DetachWindowAsync(windowKey As Object, Optional ct As CancellationToken = Nothing) As Task
        Return CurrentOwner().DetachWindowAsync(windowKey, ct)
    End Function

    Public Function RefreshAsync(Optional ct As CancellationToken = Nothing) As Task
        Return CurrentOwner().RefreshAsync(ct)
    End Function

    Public Function RestartAsync(Optional ct As CancellationToken = Nothing) As Task
        Return CurrentOwner().RestartAsync(ct)
    End Function

    Public Function StopAsync(Optional timeoutMs As Integer = 2500) As Task
        Return CurrentOwner().StopAsync(timeoutMs)
    End Function

    Public Sub AttachWindowSoon(windowKey As Object)
        Dim owner = CurrentOwner()
        Task.Run(Async Function()
                     Try
                         Await owner.AttachWindowAsync(windowKey).ConfigureAwait(False)
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                     End Try
                 End Function)
    End Sub

    Public Sub DetachWindowSoon(windowKey As Object)
        Dim owner = CurrentOwner()
        Task.Run(Async Function()
                     Try
                         Await owner.DetachWindowAsync(windowKey).ConfigureAwait(False)
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                     End Try
                 End Function)
    End Sub

    Public Sub RefreshSoon()
        Dim owner = CurrentOwner()
        Task.Run(Async Function()
                     Try
                         Await owner.RefreshAsync().ConfigureAwait(False)
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                     End Try
                 End Function)
    End Sub

    ' Process exit hook: releases the connection hold and connection.lock cleanly off the UI thread.
    Public Sub StopForExit()
        Dim owner = CurrentOwner()
        Try
            Task.Run(Function() owner.StopAsync(2500)).GetAwaiter().GetResult()
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
        End Try
    End Sub

    ' Replaces the process-wide owner between self-test scratch runs.
    Friend Sub ResetForTest()
        Dim oldOwner As ExchangeConnectionOwner
        SyncLock _ownerGate
            oldOwner = _owner
            RemoveHandler oldOwner.OwnershipChanged, AddressOf OnOwnerOwnershipChanged
            RemoveHandler oldOwner.ConnectionRestarted, AddressOf OnOwnerConnectionRestarted
            RemoveHandler oldOwner.HoldChanged, AddressOf OnOwnerHoldChanged
            _owner = CreateOwner()
        End SyncLock
        Try
            Task.Run(Function() oldOwner.StopAsync(500)).GetAwaiter().GetResult()
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
        End Try
    End Sub

End Module
