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
    Private _healthEntry As String = ""
    Private _isBehind As Boolean
    Private _showRelinkNote As Boolean
    Private _reading As Integer
    Private _refreshPending As Integer
    Private _readAt As DateTime = DateTime.MinValue
    ' The members known to offer files (FILEDO-1863); Nothing until the account's folders were read once.
    Private _offering As HashSet(Of String)
    ' Test seam so host-independent tests never depend on the build machine's Environment.MachineName.
    Friend Property LocalMachineNameForTest As String = Nothing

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

    ' The members that stand as places (FILEDO-1863): a program that offers no files is not a drive.
    Friend Function Places() As IReadOnlyList(Of ExchangeCircleDeviceInfo)
        Dim offering As HashSet(Of String)
        SyncLock Gate
            offering = _offering
        End SyncLock
        Return PlacesOf(Current(), offering)
    End Function

    ' Without a folder list nothing is known, so nothing is hidden.
    Friend Function PlacesOf(devices As IReadOnlyList(Of ExchangeCircleDeviceInfo), offering As ICollection(Of String)) As IReadOnlyList(Of ExchangeCircleDeviceInfo)
        If offering Is Nothing Then Return devices
        Return devices.Where(Function(d) offering.Contains(d.DeviceId)).ToList()
    End Function

    ' What each place is called: its computer's name, and where two shown places are of one computer, the program too,
    ' then a number (FILEDO-2059).
    Friend Function Captions(devices As IReadOnlyList(Of ExchangeCircleDeviceInfo)) As Dictionary(Of String, String)
        Dim result As New Dictionary(Of String, String)(StringComparer.Ordinal)
        Dim taken As New HashSet(Of String)(StringComparer.CurrentCultureIgnoreCase)
        Dim names = devices.GroupBy(Function(d) ComputerCaption(d), StringComparer.CurrentCultureIgnoreCase).
            ToDictionary(Function(g) g.Key, Function(g) g.Count(), StringComparer.CurrentCultureIgnoreCase)
        For Each d In devices.OrderBy(Function(x) x.DeviceId, StringComparer.Ordinal)
            Dim caption = ComputerCaption(d)
            Dim program = ShortProgram(d.Product)
            If names(caption) > 1 AndAlso program.Length > 0 Then caption &= " (" & program & ")"
            Dim unique = caption
            Dim n = 2
            While Not taken.Add(unique)
                unique = caption & " " & n
                n += 1
            End While
            result(d.DeviceId) = unique
        Next
        Return result
    End Function

    ' The caption of a linked device; Nothing when it is not linked.
    Friend Function CaptionOf(deviceId As String) As String
        Dim d = Find(deviceId)
        If d Is Nothing Then Return Nothing
        Dim shown As String = Nothing
        Return If(Captions(Places()).TryGetValue(deviceId, shown), shown, ComputerCaption(d))
    End Function

    ' The name without the program's suffix.
    Private Function ComputerCaption(d As ExchangeCircleDeviceInfo) As String
        Dim name = If(d.Name, "")
        Dim host = ExchangeDeviceName.HostPart(name).Trim()
        Return If(host.Length > 0, host, name)
    End Function

    ' A program's name short enough for a button of the bar.
    Private Function ShortProgram(product As String) As String
        Select Case If(product, "")
            Case "filedo-windows" : Return "FileDO"
            Case "fms-windows" : Return "FMS Share"
            Case "fms-android" : Return "FMS Android"
            Case "fms-wear" : Return "FMS Watch"
            Case "fms-web" : Return "FMS Web"
            Case "cyrflip-windows" : Return "CyrFlip"
            Case "streamsplayer-windows", "streamsplayer-android", "streamsplayer-wear" : Return "StreamsPlayer"
            Case Else : Return If(product, "")
        End Select
    End Function

    ' True when a record refers to this PC itself (either IsThisDevice or another desktop/Windows program on the same host name).
    Friend Function IsOwnComputer(d As ExchangeCircleDeviceInfo, Optional localMachine As String = Nothing) As Boolean
        If d Is Nothing Then Return False
        If d.IsThisDevice Then Return True
        Dim product = If(d.Product, "")
        For Each mobile In {"android", "phone", "mobile", "wear", "watch", "web"}
            If product.IndexOf(mobile, StringComparison.OrdinalIgnoreCase) >= 0 Then Return False
        Next
        Dim machine = If(localMachine, If(LocalMachineNameForTest, Environment.MachineName))
        If String.IsNullOrWhiteSpace(machine) Then Return False
        Dim host = ExchangeDeviceName.HostPart(If(d.Name, "").Trim()).Trim()
        Return host.Length > 0 AndAlso String.Equals(host, machine.Trim(), StringComparison.OrdinalIgnoreCase)
    End Function

    ' Replaces the list (online first, then by name); Changed only when what is shown differs. offering = the
    ' devices the account's folder list names now; Nothing = that list was not read, what was known stays.
    Friend Sub TakeHealth(entryId As String, isBehind As Boolean, showRelinkNote As Boolean)
        SyncLock Gate
            _healthEntry = If(entryId, "").Trim()
            _isBehind = _healthEntry.Length > 0 AndAlso isBehind
            _showRelinkNote = _healthEntry.Length > 0 AndAlso showRelinkNote
        End SyncLock
    End Sub

    Friend Function IsBehind() As Boolean
        Dim entry As String
        Dim behind As Boolean
        SyncLock Gate
            entry = _healthEntry
            behind = _isBehind
        End SyncLock
        Return behind AndAlso entry.Length > 0 AndAlso String.Equals(entry, DeviceSessions.EntryId(), StringComparison.Ordinal)
    End Function

    Friend Function ShowRelinkNote() As Boolean
        Dim entry As String
        Dim show As Boolean
        SyncLock Gate
            entry = _healthEntry
            show = _showRelinkNote
        End SyncLock
        Return show AndAlso entry.Length > 0 AndAlso String.Equals(entry, DeviceSessions.EntryId(), StringComparison.Ordinal)
    End Function

    Friend Sub Take(entryId As String, members As IEnumerable(Of ExchangeCircleDeviceInfo), Optional offering As IEnumerable(Of String) = Nothing)
        Dim ordered = If(members, Enumerable.Empty(Of ExchangeCircleDeviceInfo)()).
            Where(Function(d) d IsNot Nothing AndAlso Not IsOwnComputer(d) AndAlso Not String.IsNullOrEmpty(d.DeviceId)).
            OrderBy(Function(d) If(d.IsOnline, 0, 1)).
            ThenBy(Function(d) If(d.Name, ""), StringComparer.CurrentCultureIgnoreCase).
            ToList()
        Dim same As Boolean
        SyncLock Gate
            Dim known = If(String.Equals(_entry, If(entryId, ""), StringComparison.Ordinal), _offering, Nothing)
            Dim nowKnown = known
            If offering IsNot Nothing Then
                nowKnown = New HashSet(Of String)(offering, StringComparer.Ordinal)
                ' a sleeping device keeps its place when the list leaves its folders out
                If known IsNot Nothing Then nowKnown.UnionWith(ordered.Where(Function(d) Not d.IsOnline AndAlso known.Contains(d.DeviceId)).Select(Function(d) d.DeviceId))
            End If
            same = Signature(_entry, _devices, _offering) = Signature(If(entryId, ""), ordered, nowKnown)
            _entry = If(entryId, "")
            _devices = ordered
            _offering = nowKnown
            If _entry.Length = 0 OrElse (_healthEntry.Length > 0 AndAlso Not String.Equals(_healthEntry, _entry.Trim(), StringComparison.Ordinal)) Then
                _healthEntry = ""
                _isBehind = False
                _showRelinkNote = False
            End If
        End SyncLock
        If Not same Then RaiseEvent Changed(Nothing, EventArgs.Empty)
    End Sub

    Private Function Signature(entry As String, devices As IReadOnlyList(Of ExchangeCircleDeviceInfo), offering As ICollection(Of String)) As String
        If devices.Count = 0 Then Return ""
        Return entry & "|" & String.Join("|", devices.Select(Function(d) String.Join(vbTab, d.DeviceId, d.Name, d.Product, d.Presence,
            If(offering Is Nothing, "?", If(offering.Contains(d.DeviceId), "+", "-")))))
    End Function

    ' Keeps LinkedDevices and join-notice subscribers aligned with a read performed by MyDevicesWindow.
    Friend Sub NotifySnapshot(read As MyDevicesReadResult)
        If read Is Nothing Then Return
        If Not read.StaleEntry AndAlso read.Snapshot IsNot Nothing AndAlso Not read.Snapshot.Unreachable Then
            If read.Snapshot.IsPersonal Then
                Take(read.EntryId, read.Snapshot.LinkedMembers)
                TakeHealth(read.EntryId, read.Snapshot.IsBehind, read.Snapshot.ShowRelinkNote)
            Else
                Take("", Nothing)
                TakeHealth("", False, False)
            End If
        End If
        RaiseEvent SnapshotRead(Nothing, read)
    End Sub

    ' Reads the circle in the background, at most once in 10 s unless now is asked.
    Friend Sub RefreshSoon(Optional now As Boolean = False)
        If Not now AndAlso DateTime.UtcNow - _readAt < TimeSpan.FromSeconds(10) Then Return
        If Interlocked.Exchange(_reading, 1) = 1 Then
            If now Then Volatile.Write(_refreshPending, 1)
            Return
        End If
        Volatile.Write(_refreshPending, 0)
        _readAt = DateTime.UtcNow
        Task.Run(Async Function()
                     Try
                         Do
                             _readAt = DateTime.UtcNow
                             Try
                                 If Not ExchangeCircle.IsPersonal Then
                                     Take("", Nothing)
                                     TakeHealth("", False, False)
                                     Dim currentEntry = If(DeviceSessions.EntryId(), "")
                                     Dim signedIn = CommanderWindow.CurrentState() = ExchangeState.SignedIn
                                     Dim nonPersonal As New MyDevicesReadResult With {
                                         .EntryId = currentEntry,
                                         .Snapshot = ExchangeCircle.BuildMyDevicesSnapshot(signedIn, ExchangeCircleStatusInfo.Inactive(currentEntry), Nothing)
                                     }
                                     RaiseEvent SnapshotRead(Nothing, nonPersonal)
                                 Else
                                     Dim read = Await ExchangeCircle.ListMyDevicesAsync().ConfigureAwait(False)
                                     ' an unreachable server, empty snapshot, or an entry that changed midway keeps the last list
                                     If read IsNot Nothing AndAlso Not read.StaleEntry AndAlso Not read.Snapshot.Unreachable Then
                                         TakeHealth(read.EntryId, read.Snapshot.IsBehind, read.Snapshot.ShowRelinkNote)
                                     End If
                                     If read IsNot Nothing AndAlso Not read.StaleEntry AndAlso Not read.Snapshot.Unreachable AndAlso read.Snapshot.ThisDevice IsNot Nothing Then
                                         Dim offering As IEnumerable(Of String) = Nothing
                                         Try
                                             Dim folders = Await DeviceSessions.ReadFoldersAsync().ConfigureAwait(False)
                                             offering = folders.Select(Function(f) f.DeviceId).ToList()
                                         Catch ex As DeviceFailure
                                             ' what was known stays
                                         End Try
                                         Take(read.EntryId, read.Snapshot.LinkedMembers, offering)
                                     End If
                                     If read IsNot Nothing Then RaiseEvent SnapshotRead(Nothing, read)
                                 End If
                             Catch
                                 ' the bar keeps the last list; the next pass reads again
                             End Try
                         Loop While Interlocked.Exchange(_refreshPending, 0) = 1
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
            _offering = Nothing
            _healthEntry = ""
            _isBehind = False
            _showRelinkNote = False
        End SyncLock
        _readAt = DateTime.MinValue
        LocalMachineNameForTest = Nothing
        Volatile.Write(_refreshPending, 0)
    End Sub
End Module
