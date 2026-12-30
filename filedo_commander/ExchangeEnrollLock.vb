Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Security.Cryptography
Imports System.Text
Imports System.Threading

' Single per-store enrollment lock shared across Commander's window, local handover session,
' and command line (FILEDO-1903). Combines an in-process per-store SemaphoreSlim with a named
' Windows Mutex held on a dedicated background thread so Async/Await callers never violate
' Mutex thread affinity, crashed holders auto-release via AbandonedMutexException, and zero
' files or folders are created inside SecretsDirectory() on an unlinked PC (FILEDO-1651).
Public Interface IExchangeEnrollLock
    Function AcquireAsync(Optional ct As CancellationToken = Nothing) As Task(Of IDisposable)
End Interface

Public NotInheritable Class InProcessExchangeEnrollLock
    Implements IExchangeEnrollLock

    Private ReadOnly _gate As New SemaphoreSlim(1, 1)

    Public Async Function AcquireAsync(Optional ct As CancellationToken = Nothing) As Task(Of IDisposable) Implements IExchangeEnrollLock.AcquireAsync
        Await _gate.WaitAsync(ct).ConfigureAwait(False)
        Return New ExchangeEnrollLock.SemaphoreLease(_gate)
    End Function
End Class

Public NotInheritable Class SecretsDirectoryExchangeEnrollLock
    Implements IExchangeEnrollLock

    Private ReadOnly _secretsDirectoryProvider As Func(Of String)

    Public Sub New(Optional secretsDirectoryProvider As Func(Of String) = Nothing)
        _secretsDirectoryProvider = If(secretsDirectoryProvider, AddressOf CommanderExchange.SecretsDirectory)
    End Sub

    Public Function AcquireAsync(Optional ct As CancellationToken = Nothing) As Task(Of IDisposable) Implements IExchangeEnrollLock.AcquireAsync
        Dim secretsDir = ""
        Try
            secretsDir = _secretsDirectoryProvider.Invoke()
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is Security.SecurityException
            secretsDir = ""
        End Try
        Return ExchangeEnrollLock.AcquireAsync(secretsDir, ct)
    End Function
End Class

Public Module ExchangeEnrollLock

    Public Const MutexNamePrefix As String = "Local\FileDOCommander.ExchangeEnroll."

    Private ReadOnly _gatesLock As New Object()
    Private ReadOnly _localGates As New Dictionary(Of String, SemaphoreSlim)(StringComparer.OrdinalIgnoreCase)

    Friend NotInheritable Class SemaphoreLease
        Implements IDisposable

        Private _gate As SemaphoreSlim

        Public Sub New(gate As SemaphoreSlim)
            _gate = gate
        End Sub

        Public Sub Dispose() Implements IDisposable.Dispose
            Dim gate = Interlocked.Exchange(_gate, Nothing)
            If gate IsNot Nothing Then gate.Release()
        End Sub
    End Class

    Private NotInheritable Class MutexLease
        Implements IDisposable

        Private _gate As SemaphoreSlim
        Private _releaseSignal As ManualResetEventSlim
        Private _releasedSignal As ManualResetEventSlim
        Private _ownerThread As Thread

        Public Sub New(gate As SemaphoreSlim,
                       releaseSignal As ManualResetEventSlim,
                       releasedSignal As ManualResetEventSlim,
                       ownerThread As Thread)
            _gate = gate
            _releaseSignal = releaseSignal
            _releasedSignal = releasedSignal
            _ownerThread = ownerThread
        End Sub

        Public Sub Dispose() Implements IDisposable.Dispose
            Dim gate = Interlocked.Exchange(_gate, Nothing)
            If gate Is Nothing Then Return
            Dim releaseSignal = Interlocked.Exchange(_releaseSignal, Nothing)
            Dim releasedSignal = Interlocked.Exchange(_releasedSignal, Nothing)
            Dim ownerThread = Interlocked.Exchange(_ownerThread, Nothing)
            Dim joined = True
            Try
                If releaseSignal IsNot Nothing Then releaseSignal.Set()
                If releasedSignal IsNot Nothing Then releasedSignal.Wait(2000)
                If ownerThread IsNot Nothing Then joined = ownerThread.Join(2000)
            Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                joined = False
            Finally
                ' Dispose the signals only after the owner thread has finished using them.
                If joined Then
                    releaseSignal?.Dispose()
                    releasedSignal?.Dispose()
                End If
                gate.Release()
            End Try
        End Sub
    End Class

    Public Function NormalizeScopeKey(secretsDir As String) As String
        If String.IsNullOrWhiteSpace(secretsDir) Then Return ""
        Try
            Return Path.GetFullPath(secretsDir).TrimEnd("\"c, "/"c).ToUpperInvariant()
        Catch ex As Exception When TypeOf ex Is ArgumentException OrElse TypeOf ex Is IOException OrElse
                                   TypeOf ex Is Security.SecurityException OrElse TypeOf ex Is NotSupportedException
            Return secretsDir.Trim().ToUpperInvariant()
        End Try
    End Function

    Public Function MutexNameFor(secretsDir As String) As String
        Dim key = NormalizeScopeKey(secretsDir)
        If key.Length = 0 Then Return ""
        Dim digest = Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes(key))).Substring(0, 16)
        Return MutexNamePrefix & digest
    End Function

    Private Function GetLocalGate(gateKey As String) As SemaphoreSlim
        SyncLock _gatesLock
            Dim existing As SemaphoreSlim = Nothing
            If _localGates.TryGetValue(gateKey, existing) Then Return existing
            Dim created As New SemaphoreSlim(1, 1)
            _localGates(gateKey) = created
            Return created
        End SyncLock
    End Function

    Public Async Function AcquireAsync(secretsDir As String,
                                         Optional ct As CancellationToken = Nothing) As Task(Of IDisposable)
        Dim key = NormalizeScopeKey(secretsDir)
        Dim gateKey = If(key.Length = 0, "<default>", key)
        Dim localGate = GetLocalGate(gateKey)
        Await localGate.WaitAsync(ct).ConfigureAwait(False)

        Dim mutexName = MutexNameFor(secretsDir)
        If mutexName.Length = 0 Then Return New SemaphoreLease(localGate)

        Dim acquiredTcs As New TaskCompletionSource(Of IDisposable)(TaskCreationOptions.RunContinuationsAsynchronously)
        Dim worker As New Thread(
            Sub()
                Dim releaseSignal As New ManualResetEventSlim(False)
                Dim releasedSignal As New ManualResetEventSlim(False)
                Dim osMutex As Mutex = Nothing
                Dim ownsMutex = False
                Try
                    Try
                        osMutex = New Mutex(False, mutexName)
                    Catch ex As Exception When TypeOf ex Is UnauthorizedAccessException OrElse
                                               TypeOf ex Is IOException OrElse
                                               TypeOf ex Is WaitHandleCannotBeOpenedException
                        acquiredTcs.TrySetResult(New SemaphoreLease(localGate))
                        releaseSignal.Dispose()
                        releasedSignal.Dispose()
                        Return
                    End Try

                    Try
                        If ct.CanBeCanceled Then
                            Dim idx = WaitHandle.WaitAny({osMutex, ct.WaitHandle})
                            If idx = 0 Then
                                ownsMutex = True
                            Else
                                acquiredTcs.TrySetCanceled(ct)
                            End If
                        Else
                            osMutex.WaitOne()
                            ownsMutex = True
                        End If
                    Catch ex As AbandonedMutexException
                        ownsMutex = True
                    Catch ex As ObjectDisposedException
                        acquiredTcs.TrySetCanceled(ct)
                    Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                        acquiredTcs.TrySetException(ex)
                    End Try

                    If ownsMutex Then
                        Dim lease As New MutexLease(localGate, releaseSignal, releasedSignal, Thread.CurrentThread)
                        acquiredTcs.TrySetResult(lease)
                        releaseSignal.Wait()
                    End If
                Finally
                    If ownsMutex AndAlso osMutex IsNot Nothing Then
                        Try
                            osMutex.ReleaseMutex()
                        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                        End Try
                    End If
                    osMutex?.Dispose()
                    If ownsMutex Then
                        Try
                            releasedSignal.Set()
                        Catch ex As ObjectDisposedException
                        End Try
                    Else
                        releaseSignal.Dispose()
                        releasedSignal.Dispose()
                    End If
                End Try
            End Sub) With {
            .IsBackground = True,
            .Name = "ExchangeEnrollLock"
        }
        worker.Start()

        Try
            Return Await acquiredTcs.Task.ConfigureAwait(False)
        Catch
            localGate.Release()
            Throw
        End Try
    End Function

End Module
