Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading

' The linked devices of the personal mode as places in the panels (FILEDO-1652, WINDOW.md 0.29 section 4b): the
' last snapshot of the circle's other members, online first, held in memory only. A PC that is not linked holds
' none, so its drive bar and drive menu are what they were.
Friend Module LinkedDevices

    Private ReadOnly Gate As New Object()
    Private _entry As String = ""
    Private _devices As IReadOnlyList(Of ExchangeCircleDeviceInfo) = Array.Empty(Of ExchangeCircleDeviceInfo)()
    Private _reading As Integer
    Private _readAt As DateTime = DateTime.MinValue

    ' Raised off the screen thread when a device joined, left or changed.
    Friend Event Changed As EventHandler
    ' Raised off the screen thread when a snapshot read completed (including unreachable/non-personal states).
    Friend Event SnapshotRead As EventHandler(Of MyDevicesReadResult)

    ' The members to show now; empty when unlinked, signed out or the list belongs to another sign-in.
    Friend Function Current() As IReadOnlyList(Of ExchangeCircleDeviceInfo)
        Dim entry As String
        Dim devices As IReadOnlyList(Of ExchangeCircleDeviceInfo)
        SyncLock Gate
            entry = _entry
            devices = _devices
        End SyncLock
        If devices.Count = 0 OrElse Not String.Equals(entry, DeviceSessions.EntryId(), StringComparison.Ordinal) Then Return Array.Empty(Of ExchangeCircleDeviceInfo)()
        Return devices
    End Function

    Friend Function Find(deviceId As String) As ExchangeCircleDeviceInfo
        Return Current().FirstOrDefault(Function(d) String.Equals(d.DeviceId, deviceId, StringComparison.Ordinal))
    End Function

    ' Replaces the list (online first, then by name); Changed only when what is shown differs.
    Friend Sub Take(entryId As String, members As IEnumerable(Of ExchangeCircleDeviceInfo))
        Dim ordered = If(members, Enumerable.Empty(Of ExchangeCircleDeviceInfo)()).
            Where(Function(d) d IsNot Nothing AndAlso Not d.IsThisDevice AndAlso Not String.IsNullOrEmpty(d.DeviceId)).
            OrderBy(Function(d) If(d.IsOnline, 0, 1)).
            ThenBy(Function(d) If(d.Name, ""), StringComparer.CurrentCultureIgnoreCase).
            ToList()
        Dim same As Boolean
        SyncLock Gate
            same = Signature(_entry, _devices) = Signature(If(entryId, ""), ordered)
            _entry = If(entryId, "")
            _devices = ordered
        End SyncLock
        If Not same Then RaiseEvent Changed(Nothing, EventArgs.Empty)
    End Sub

    Private Function Signature(entry As String, devices As IReadOnlyList(Of ExchangeCircleDeviceInfo)) As String
        If devices.Count = 0 Then Return ""
        Return entry & "|" & String.Join("|", devices.Select(Function(d) String.Join(vbTab, d.DeviceId, d.Name, d.Product, d.Presence)))
    End Function

    ' Keeps LinkedDevices and join-notice subscribers aligned with a read performed by MyDevicesWindow.
    Friend Sub NotifySnapshot(read As MyDevicesReadResult)
        If read Is Nothing Then Return
        If Not read.StaleEntry AndAlso read.Snapshot IsNot Nothing AndAlso Not read.Snapshot.Unreachable Then
            If read.Snapshot.IsPersonal Then
                Take(read.EntryId, read.Snapshot.LinkedMembers)
            Else
                Take("", Nothing)
            End If
        End If
        RaiseEvent SnapshotRead(Nothing, read)
    End Sub

    ' Reads the circle in the background, at most once in 10 s unless now is asked.
    Friend Sub RefreshSoon(Optional now As Boolean = False)
        If Not now AndAlso DateTime.UtcNow - _readAt < TimeSpan.FromSeconds(10) Then Return
        If Interlocked.Exchange(_reading, 1) = 1 Then Return
        _readAt = DateTime.UtcNow
        Task.Run(Async Function()
                     Try
                         If Not ExchangeCircle.IsPersonal Then
                             Take("", Nothing)
                             Dim currentEntry = If(DeviceSessions.EntryId(), "")
                             Dim signedIn = CommanderWindow.CurrentState() = ExchangeState.SignedIn
                             Dim nonPersonal As New MyDevicesReadResult With {
                                 .EntryId = currentEntry,
                                 .Snapshot = ExchangeCircle.BuildMyDevicesSnapshot(signedIn, ExchangeCircleStatusInfo.Inactive(currentEntry), Nothing)
                             }
                             RaiseEvent SnapshotRead(Nothing, nonPersonal)
                         Else
                             Dim read = Await ExchangeCircle.ListMyDevicesAsync().ConfigureAwait(False)
                             ' an unreachable server or an entry that changed midway keeps the last list
                             If read IsNot Nothing AndAlso Not read.StaleEntry AndAlso Not read.Snapshot.Unreachable Then
                                 Take(read.EntryId, read.Snapshot.LinkedMembers)
                             End If
                             If read IsNot Nothing Then RaiseEvent SnapshotRead(Nothing, read)
                         End If
                     Catch
                         ' the bar keeps the last list; the next pass reads again
                     Finally
                         Interlocked.Exchange(_reading, 0)
                     End Try
                 End Function)
    End Sub

    ' Where a click on a device leads: its one offered storage at once, else the list of what it offers.
    ' Blocks on the account's folder list; call off the screen thread.
    Friend Function TargetOf(deviceId As String, Optional token As CancellationToken = Nothing) As String
        Try
            DeviceSessions.ReadFoldersAsync(token).GetAwaiter().GetResult()
        Catch ex As DeviceFailure
            ' the list place reads again and says why
            Return DevicePlace.ListPath(deviceId)
        End Try
        Dim offered = DeviceSessions.FoldersOf(deviceId)
        If offered.Count = 1 AndAlso offered(0).CanOpen Then Return DevicePlace.PathOf(offered(0).ResourceId)
        Return DevicePlace.ListPath(deviceId)
    End Function

    Friend Sub ResetForTest()
        SyncLock Gate
            _entry = ""
            _devices = Array.Empty(Of ExchangeCircleDeviceInfo)()
        End SyncLock
        _readAt = DateTime.MinValue
    End Sub
End Module
