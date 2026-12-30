Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Threading

' Pure read model, operations interface, default adapter, and account-scoped join-notice
' state machine for the "My devices" window (FILEDO-1650, DEVICE-EXCHANGE 1.43 section 67,
' REMOTE-CONTROL 0.29 rules 32 to 36, WINDOW.md 0.29 sections 3, 4a, 4b, and 6).
' Adds no exchange wire of its own; every circle call goes through ExchangeCircle.
' No secret (link text, circle secret, pairing/SAS code, token) enters logs, settings, or UI text.

Friend Interface IMyDevicesOperations
    Inherits IDisposable

    Event Changed As EventHandler

    Function CurrentEntryId() As String
    Function GetCircleStatus() As ExchangeCircleStatusInfo
    Function ListMyDevicesAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of MyDevicesReadResult)
    ' Returns Nothing on transient failure or entry mismatch so the caller keeps last known offers
    ' for the same entry without erasing them.
    Function ListOfferedFoldersAsync(entryId As String, ct As CancellationToken) As Task(Of IReadOnlyList(Of DeviceFolder))
    Function RemoveCircleMemberAsync(expectedEntryId As String, expectedCircleId As String, targetDeviceId As String,
                                     timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleRotationReply)
    Function ReadRecentRequests(maxLines As Integer) As List(Of String)
    Sub OpenFullLog()
    Sub OpenLinkScreen(Optional forceJoinOnly As Boolean = False)
    Sub OpenPeerFiles(device As ExchangeCircleDeviceInfo, targetPath As String)
    Sub OpenPeerControl(device As ExchangeCircleDeviceInfo)
    Function IsPersonalMode() As Boolean
    Sub OpenOfferedFolders()
    Function ConfirmRemove(device As ExchangeCircleDeviceInfo) As Boolean
    Function SeenAt(deviceId As String) As DateTimeOffset?
    Sub NoteSeen(deviceId As String, seenUtc As DateTimeOffset)
    Function UtcNow() As DateTimeOffset
End Interface

Friend NotInheritable Class DefaultMyDevicesOperations
    Implements IMyDevicesOperations

    Private ReadOnly _owner As CommanderWindow
    Private ReadOnly _store As SettingsStore
    Private _disposed As Boolean

    Public Event Changed As EventHandler Implements IMyDevicesOperations.Changed

    Public Sub New(owner As CommanderWindow, store As SettingsStore)
        If owner Is Nothing Then Throw New ArgumentNullException(NameOf(owner))
        _owner = owner
        _store = store
        AddHandler ExchangeCircle.CircleStateChanged, AddressOf OnCircleStateChanged
        AddHandler ExchangeCircle.AccessModeChanged, AddressOf OnAccessModeChanged
        AddHandler CommanderExchange.Changed, AddressOf OnAnyChanged
        AddHandler LinkedDevices.Changed, AddressOf OnAnyChanged
    End Sub

    Private Sub OnCircleStateChanged(sender As Object, status As ExchangeCircleStatusInfo)
        RaiseEvent Changed(Me, EventArgs.Empty)
    End Sub

    Private Sub OnAccessModeChanged(sender As Object, mode As ExchangeKitAccessMode)
        RaiseEvent Changed(Me, EventArgs.Empty)
    End Sub

    Private Sub OnAnyChanged(sender As Object, e As EventArgs)
        RaiseEvent Changed(Me, EventArgs.Empty)
    End Sub

    Public Function CurrentEntryId() As String Implements IMyDevicesOperations.CurrentEntryId
        If CommanderWindow.CurrentState() <> ExchangeState.SignedIn Then Return ""
        Dim e = CommanderExchange.Entry()
        Return If(e Is Nothing OrElse String.IsNullOrEmpty(e.EntryId), "", e.EntryId.Trim())
    End Function

    Public Function GetCircleStatus() As ExchangeCircleStatusInfo Implements IMyDevicesOperations.GetCircleStatus
        Return ExchangeCircle.GetCircleStatus()
    End Function

    Public Function ListMyDevicesAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of MyDevicesReadResult) Implements IMyDevicesOperations.ListMyDevicesAsync
        Return ExchangeCircle.ListMyDevicesAsync(timeoutMs, ct)
    End Function

    Public Async Function ListOfferedFoldersAsync(entryId As String, ct As CancellationToken) As Task(Of IReadOnlyList(Of DeviceFolder)) Implements IMyDevicesOperations.ListOfferedFoldersAsync
        Dim want = If(entryId, "").Trim()
        If want.Length = 0 OrElse Not String.Equals(CurrentEntryId(), want, StringComparison.Ordinal) Then Return Nothing
        Try
            Await DeviceSessions.ReadFoldersAsync(ct).ConfigureAwait(False)
            If Not String.Equals(CurrentEntryId(), want, StringComparison.Ordinal) Then Return Nothing
            Return DeviceSessions.Folders()
        Catch ex As DeviceFailure
            Return Nothing
        Catch ex As OperationCanceledException
            Return Nothing
        Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is InvalidOperationException
            Return Nothing
        End Try
    End Function

    Public Async Function RemoveCircleMemberAsync(expectedEntryId As String, expectedCircleId As String, targetDeviceId As String,
                                                  timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IMyDevicesOperations.RemoveCircleMemberAsync
        Dim reply = Await ExchangeCircle.RemoveCircleMemberForEntryAsync(targetDeviceId, expectedEntryId, expectedCircleId, timeoutMs, ct)
        If reply IsNot Nothing AndAlso reply.Succeeded Then _owner.ForgetRemovedDevice(expectedEntryId, expectedCircleId, targetDeviceId)
        Return reply
    End Function

    Public Function ReadRecentRequests(maxLines As Integer) As List(Of String) Implements IMyDevicesOperations.ReadRecentRequests
        Return ExternalControlModel.ReadRecentRequests(ExternalControlModel.RecentLogPath(), maxLines)
    End Function

    Public Sub OpenFullLog() Implements IMyDevicesOperations.OpenFullLog
        ExternalControlWindow.OpenLogFile()
    End Sub

    Public Sub OpenLinkScreen(Optional forceJoinOnly As Boolean = False) Implements IMyDevicesOperations.OpenLinkScreen
        _owner.OpenLinkScreen(forceJoinOnly)
    End Sub

    Public Sub OpenPeerFiles(device As ExchangeCircleDeviceInfo, targetPath As String) Implements IMyDevicesOperations.OpenPeerFiles
        _owner.OpenLinkedDeviceFiles(device, targetPath)
    End Sub

    Public Sub OpenPeerControl(device As ExchangeCircleDeviceInfo) Implements IMyDevicesOperations.OpenPeerControl
        If device Is Nothing Then Return
        _owner.OpenExternalControl(ExternalControlWindow.ViewControl, device.DeviceId)
    End Sub

    Public Function IsPersonalMode() As Boolean Implements IMyDevicesOperations.IsPersonalMode
        Return CommanderWindow.CurrentState() = ExchangeState.SignedIn AndAlso ExchangeCommands.IsPersonalNow()
    End Function

    Public Sub OpenOfferedFolders() Implements IMyDevicesOperations.OpenOfferedFolders
        _owner.OpenOfferedFolders()
    End Sub

    Public Function ConfirmRemove(device As ExchangeCircleDeviceInfo) As Boolean Implements IMyDevicesOperations.ConfirmRemove
        Dim lang = _owner.LanguageCode
        Dim shownName = MyDevicesModel.DisplayName(device)
        Dim title = PersonalTexts.Format("my-devices-remove-title", lang, "{deviceName}", shownName)
        Dim body = PersonalTexts.T("my-devices-remove-body", lang)
        Dim yesText = PersonalTexts.T("my-devices-remove", lang)
        Return ConfirmPrompt.Ask(_owner, title, body, yesText, lang, AddressOf _owner.Role, confirmIsDefault:=False, elementId:="my-devices-remove")
    End Function

    Public Function SeenAt(deviceId As String) As DateTimeOffset? Implements IMyDevicesOperations.SeenAt
        If _store Is Nothing OrElse String.IsNullOrEmpty(deviceId) Then Return Nothing
        Dim raw = _store.PcPart.GetString("extctl.seen." & deviceId)
        If String.IsNullOrEmpty(raw) Then Return Nothing
        Dim parsed As DateTimeOffset
        If RemoteControlTime.TryParse(raw, parsed) Then Return parsed
        Return Nothing
    End Function

    Public Sub NoteSeen(deviceId As String, seenUtc As DateTimeOffset) Implements IMyDevicesOperations.NoteSeen
        If _store Is Nothing OrElse String.IsNullOrEmpty(deviceId) Then Return
        Dim prev = SeenAt(deviceId)
        If prev.HasValue AndAlso prev.Value >= seenUtc.AddMinutes(-1) Then Return
        _store.PcPart.SetString("extctl.seen." & deviceId, RemoteControlTime.Format(seenUtc))
        Try
            _store.PcPart.Save()
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
        End Try
    End Sub

    Public Function UtcNow() As DateTimeOffset Implements IMyDevicesOperations.UtcNow
        Return DateTimeOffset.UtcNow
    End Function

    Public Sub Dispose() Implements IDisposable.Dispose
        If _disposed Then Return
        _disposed = True
        RemoveHandler ExchangeCircle.CircleStateChanged, AddressOf OnCircleStateChanged
        RemoveHandler ExchangeCircle.AccessModeChanged, AddressOf OnAccessModeChanged
        RemoveHandler CommanderExchange.Changed, AddressOf OnAnyChanged
        RemoveHandler LinkedDevices.Changed, AddressOf OnAnyChanged
    End Sub
End Class

Public NotInheritable Class MyDeviceComputerGroup
    Public Property ComputerName As String = ""
    Public Property IsThisComputer As Boolean
    Public Property Devices As New List(Of ExchangeCircleDeviceInfo)()

    Public ReadOnly Property IsOnline As Boolean
        Get
            Return Devices.Any(Function(d) d IsNot Nothing AndAlso d.IsOnline)
        End Get
    End Property
End Class

Public Module MyDevicesModel

    Public Function DisplayName(device As ExchangeCircleDeviceInfo) As String
        If device Is Nothing Then Return ""
        If Not String.IsNullOrWhiteSpace(device.Name) Then Return device.Name.Trim()
        Return If(device.DeviceId, "").Trim()
    End Function

    Public Function ComputerNameOf(device As ExchangeCircleDeviceInfo) As String
        Dim display = DisplayName(device)
        Dim host = ExchangeDeviceName.HostPart(display).Trim()
        Return If(host.Length > 0, host, display)
    End Function

    ' Groups device rows into one card per computer (WINDOW.md 0.35 section 4a): this computer first,
    ' then online groups, then by computer name; inside a group online first, then by program name.
    Public Function GroupByComputer(devices As IEnumerable(Of ExchangeCircleDeviceInfo),
                                    Optional thisComputer As String = "",
                                    Optional lang As String = Nothing) As List(Of MyDeviceComputerGroup)
        Dim groups As New Dictionary(Of String, MyDeviceComputerGroup)(StringComparer.CurrentCultureIgnoreCase)
        Dim thisHost = If(thisComputer, "").Trim()
        If devices IsNot Nothing Then
            For Each d In devices
                If d Is Nothing Then Continue For
                Dim comp = ComputerNameOf(d)
                Dim key = If(comp.Length > 0, comp, If(d.DeviceId, "").Trim())
                Dim group As MyDeviceComputerGroup = Nothing
                If Not groups.TryGetValue(key, group) Then
                    group = New MyDeviceComputerGroup With {
                        .ComputerName = comp,
                        .IsThisComputer = thisHost.Length > 0 AndAlso String.Equals(comp, thisHost, StringComparison.OrdinalIgnoreCase)
                    }
                    groups(key) = group
                End If
                group.Devices.Add(d)
            Next
        End If
        Dim ordered = groups.Values.
            OrderBy(Function(g) If(g.IsThisComputer, 0, 1)).
            ThenBy(Function(g) If(g.IsOnline, 0, 1)).
            ThenBy(Function(g) g.ComputerName, StringComparer.CurrentCultureIgnoreCase).
            ToList()
        For Each g In ordered
            g.Devices = g.Devices.
                OrderBy(Function(d) If(d.IsOnline, 0, 1)).
                ThenBy(Function(d) CommanderExchange.ProgramName(If(d.Product, ""), lang), StringComparer.CurrentCultureIgnoreCase).
                ThenBy(Function(d) If(d.DeviceId, ""), StringComparer.Ordinal).
                ToList()
        Next
        Return ordered
    End Function

    ' Offered storage is read independently of CanReceiveFiles.
    Public Function FoldersOf(deviceId As String, allFolders As IEnumerable(Of DeviceFolder)) As List(Of DeviceFolder)
        Dim cleanId = If(deviceId, "").Trim()
        If cleanId.Length = 0 OrElse allFolders Is Nothing Then Return New List(Of DeviceFolder)()
        Return allFolders.
            Where(Function(f) f IsNot Nothing AndAlso String.Equals(f.DeviceId, cleanId, StringComparison.Ordinal)).
            OrderBy(Function(f) If(f.Name, ""), StringComparer.CurrentCultureIgnoreCase).
            ToList()
    End Function

    Public Function HasOfferedStorage(deviceId As String, allFolders As IEnumerable(Of DeviceFolder)) As Boolean
        Return FoldersOf(deviceId, allFolders).Count > 0
    End Function

    ' 0 folders -> ""; 1 openable folder -> direct DevicePlace.PathOf; otherwise -> DevicePlace.ListPath.
    Public Function ResolveOpenFilesTarget(deviceId As String, offered As IEnumerable(Of DeviceFolder)) As String
        Dim list = If(offered, Enumerable.Empty(Of DeviceFolder)()).Where(Function(f) f IsNot Nothing).ToList()
        If list.Count = 0 Then Return ""
        If list.Count = 1 AndAlso list(0).CanOpen Then Return DevicePlace.PathOf(list(0).ResourceId)
        Return DevicePlace.ListPath(deviceId)
    End Function

    Public Function PresenceText(device As ExchangeCircleDeviceInfo, lang As String,
                                 seenAt As DateTimeOffset?, Optional fallbackSeen As DateTimeOffset? = Nothing) As String
        If device IsNot Nothing AndAlso device.IsOnline Then Return ExternalControlTexts.T("online", lang)
        Dim ts = If(seenAt, fallbackSeen)
        If ts.HasValue Then
            Return ExternalControlTexts.T("last-seen", lang).Replace("{time}", ts.Value.ToLocalTime().ToString("g", CultureInfo.CurrentCulture))
        End If
        Return ExchangeTexts.T("exch.offline", lang)
    End Function

    Public Function GroupPresenceText(group As MyDeviceComputerGroup, lang As String,
                                      seenAt As Func(Of String, DateTimeOffset?)) As String
        If group IsNot Nothing AndAlso group.IsOnline Then Return ExternalControlTexts.T("online", lang)
        Dim latest As DateTimeOffset? = Nothing
        If group IsNot Nothing AndAlso seenAt IsNot Nothing Then
            For Each d In group.Devices
                If d Is Nothing Then Continue For
                Dim ts = seenAt(d.DeviceId)
                If ts.HasValue AndAlso (Not latest.HasValue OrElse ts.Value > latest.Value) Then latest = ts
            Next
        End If
        If latest.HasValue Then
            Return ExternalControlTexts.T("last-seen", lang).Replace("{time}", latest.Value.ToLocalTime().ToString("g", CultureInfo.CurrentCulture))
        End If
        Return ExchangeTexts.T("exch.offline", lang)
    End Function

    ' Shows both device/computer name and program identity (DEVICE-EXCHANGE item JA DN-3).
    Public Function ComputerAndProgramLine(device As ExchangeCircleDeviceInfo, lang As String) As String
        Dim name = DisplayName(device)
        Dim program = CommanderExchange.ProgramName(If(device Is Nothing, "", device.Product), lang)
        If program.Length = 0 Then Return name
        If name.Length = 0 Then Return program
        Return name & "  -  " & program
    End Function

    ' The quiet line after a confirmed removal (REMOTE-CONTROL WINDOW.md section 4a).
    Public Function RemovedDoneText(deviceName As String, lang As String) As String
        Return PersonalTexts.Format("my-devices-removed-done", lang, "{deviceName}", If(deviceName, "").Trim())
    End Function

    ' Localized, secret-free failure wording for removal errors. Never echoes raw RefusalReason or exception text.
    Public Function RemoveFailureText(deviceName As String, reply As ExchangeCircleRotationReply, lang As String) As String
        Dim shown = If(String.IsNullOrWhiteSpace(deviceName), "", deviceName.Trim())
        If reply IsNot Nothing AndAlso
           (String.Equals(reply.RefusalReason, "entry-changed", StringComparison.Ordinal) OrElse
            String.Equals(reply.RefusalReason, "circle-changed", StringComparison.Ordinal)) Then
            Return String.Format(CultureInfo.CurrentCulture, ExchangeTexts.T("exch.mydev.remove.accountChanged", lang), shown)
        End If
        Dim detail = If(reply Is Nothing, "", ExchangeLink.OutcomeText(reply.Outcome, lang))
        If Not String.IsNullOrWhiteSpace(detail) Then
            Return String.Format(CultureInfo.CurrentCulture, ExchangeTexts.T("exch.mydev.remove.failed", lang), shown, detail)
        End If
        Return String.Format(CultureInfo.CurrentCulture, ExchangeTexts.T("exch.mydev.remove.noRotate", lang), shown)
    End Function

End Module

Public Enum CircleNoticeChangeKind
    NoChange = 0
    ShowNotice = 1
    DismissNotice = 2
End Enum

Public NotInheritable Class CircleNoticeDecision
    Public Property Kind As CircleNoticeChangeKind = CircleNoticeChangeKind.NoChange
    Public Property Notice As CircleAddedNotice
    Public Property EntryId As String = ""
    Public Property CircleId As String = ""
    Public Property Generation As Long

    Public Shared Function None(Optional generation As Long = 0) As CircleNoticeDecision
        Return New CircleNoticeDecision With {.Kind = CircleNoticeChangeKind.NoChange, .Generation = generation}
    End Function

    Public Shared Function Dismiss(generation As Long) As CircleNoticeDecision
        Return New CircleNoticeDecision With {.Kind = CircleNoticeChangeKind.DismissNotice, .Generation = generation}
    End Function

    Public Shared Function Show(notice As CircleAddedNotice, entryId As String, circleId As String, generation As Long) As CircleNoticeDecision
        Return New CircleNoticeDecision With {
            .Kind = CircleNoticeChangeKind.ShowNotice,
            .Notice = notice,
            .EntryId = If(entryId, ""),
            .CircleId = If(circleId, ""),
            .Generation = generation
        }
    End Function
End Class

' Account- and circle-scoped join-notice state machine.
' - Silence on the first valid read for an account/circle.
' - A program seen before, or another program of this computer, is no addition (FILEDO-2059).
' - A device the person removed is forgotten, so linking it again is an addition (FILEDO-2063).
' - Failed/unreachable reads never clear the baseline (prevents announcing everyone on reconnect).
' - Late/stale results from a replaced entry are dropped without mutating state.
' - Burst additions coalesce into one notice; sign-out or account change dismisses old notices.
Public NotInheritable Class CircleJoinNoticeMonitor

    Private ReadOnly _gate As New Object()
    Private _baselineEntryId As String = ""
    Private _baselineCircleId As String = ""
    Private _knownLinkedIds As HashSet(Of String)
    Private _memory As New CircleKnownMembers()
    Private ReadOnly _removed As New List(Of (EntryId As String, CircleId As String, DeviceId As String))()
    Private _activeNotice As CircleAddedNotice
    Private _activeEntryId As String = ""
    Private _activeCircleId As String = ""
    Private _generation As Long

    Private Shared Function Normalize(value As String) As String
        Return If(value, "").Trim()
    End Function

    ' Where the members seen are kept between sessions.
    Public Sub UseMemory(memory As CircleKnownMembers)
        SyncLock _gate
            _memory = memory
        End SyncLock
    End Sub

    ' Called after a confirmed removal. The device is dropped from the memory by the first list that comes without it, so
    ' a late list that still holds it does not announce it.
    Public Sub ForgetRemoved(entryId As String, circleId As String, deviceId As String)
        Dim id = Normalize(deviceId)
        If id.Length = 0 Then Return
        SyncLock _gate
            _removed.Add((Normalize(entryId), Normalize(circleId), id))
        End SyncLock
    End Sub

    Private Sub DropRemoved(entryId As String, circleId As String, currentIds As HashSet(Of String))
        For Each r In _removed.Where(Function(x) x.EntryId = entryId AndAlso x.CircleId = circleId AndAlso Not currentIds.Contains(x.DeviceId)).ToList()
            _knownLinkedIds?.Remove(r.DeviceId)
            _memory.Forget(entryId, circleId, r.DeviceId)
            _removed.Remove(r)
        Next
    End Sub

    Public ReadOnly Property ActiveNotice As CircleAddedNotice
        Get
            SyncLock _gate
                Return _activeNotice
            End SyncLock
        End Get
    End Property

    Public ReadOnly Property Generation As Long
        Get
            SyncLock _gate
                Return _generation
            End SyncLock
        End Get
    End Property

    Public Function Observe(read As MyDevicesReadResult, currentEntryId As String, lang As String) As CircleNoticeDecision
        If read Is Nothing OrElse read.StaleEntry Then Return CircleNoticeDecision.None(Generation)
        Dim resEntry = Normalize(read.EntryId)
        Dim curEntry = Normalize(currentEntryId)
        If Not String.Equals(resEntry, curEntry, StringComparison.Ordinal) Then Return CircleNoticeDecision.None(Generation)

        Dim snap = read.Snapshot
        If snap Is Nothing OrElse snap.Unreachable Then Return CircleNoticeDecision.None(Generation)

        SyncLock _gate
            If Not snap.SignedIn OrElse Not snap.IsPersonal OrElse resEntry.Length = 0 OrElse read.AsksAgain.HasValue Then
                _baselineEntryId = ""
                _baselineCircleId = ""
                _knownLinkedIds = Nothing
                If _activeNotice IsNot Nothing Then
                    _activeNotice = Nothing
                    _activeEntryId = ""
                    _activeCircleId = ""
                    _generation += 1
                    Return CircleNoticeDecision.Dismiss(_generation)
                End If
                Return CircleNoticeDecision.None(_generation)
            End If

            Dim resCircle = Normalize(snap.CircleId)
            Dim currentIds = LinkedIdSet(snap.LinkedMembers)
            DropRemoved(resEntry, resCircle, currentIds)

            If _knownLinkedIds Is Nothing OrElse
               Not String.Equals(resEntry, _baselineEntryId, StringComparison.Ordinal) OrElse
               Not String.Equals(resCircle, _baselineCircleId, StringComparison.Ordinal) Then
                _baselineEntryId = resEntry
                _baselineCircleId = resCircle
                ' A member that is behind today has no proof yet; it is no news when it catches up.
                Dim behind = snap.UnlinkedDevices.Where(Function(d) d IsNot Nothing AndAlso d.Status = ExchangeKitMyDeviceStatus.PendingSecretUpdate).ToList()
                _knownLinkedIds = currentIds
                _knownLinkedIds.UnionWith(LinkedIdSet(behind))
                _knownLinkedIds.UnionWith(_memory.Ids(resEntry, resCircle))
                _memory.Remember(resEntry, resCircle, OtherComputers(snap.LinkedMembers.Concat(behind)), currentIds)
                If _activeNotice IsNot Nothing Then
                    _activeNotice = Nothing
                    _activeEntryId = ""
                    _activeCircleId = ""
                    _generation += 1
                    Return CircleNoticeDecision.Dismiss(_generation)
                End If
                Return CircleNoticeDecision.None(_generation)
            End If

            Dim added = ExchangeCircle.DetectAddedLinkedMembers(_knownLinkedIds, snap).
                Where(Function(d) Not LinkedDevices.IsOwnComputer(d) AndAlso Not _memory.Knows(resEntry, resCircle, d, currentIds)).ToList()
            _memory.Remember(resEntry, resCircle, OtherComputers(snap.LinkedMembers), currentIds)
            _knownLinkedIds.UnionWith(currentIds)

            If added.Count > 0 Then
                Dim nextNotice = If(_activeNotice IsNot Nothing AndAlso
                                    String.Equals(_activeEntryId, resEntry, StringComparison.Ordinal) AndAlso
                                    String.Equals(_activeCircleId, resCircle, StringComparison.Ordinal),
                                    ExchangeCircle.MergeAddedNotice(_activeNotice, added, lang),
                                    ExchangeCircle.JoinAddedNotices(added, lang))
                If nextNotice Is Nothing Then Return CircleNoticeDecision.None(_generation)
                _activeNotice = nextNotice
                _activeEntryId = resEntry
                _activeCircleId = resCircle
                _generation += 1
                Return CircleNoticeDecision.Show(nextNotice, resEntry, resCircle, _generation)
            End If

            If _activeNotice IsNot Nothing AndAlso _activeNotice.Devices IsNot Nothing Then
                Dim anyLeft = _activeNotice.Devices.Any(Function(d) d IsNot Nothing AndAlso currentIds.Contains(Normalize(d.DeviceId)))
                If Not anyLeft Then
                    _activeNotice = Nothing
                    _activeEntryId = ""
                    _activeCircleId = ""
                    _generation += 1
                    Return CircleNoticeDecision.Dismiss(_generation)
                End If
            End If

            Return CircleNoticeDecision.None(_generation)
        End SyncLock
    End Function

    Public Function NotifyAccountChanged(currentEntryId As String, Optional isPersonal As Boolean = True) As CircleNoticeDecision
        Dim curEntry = Normalize(currentEntryId)
        SyncLock _gate
            If curEntry.Length = 0 OrElse Not isPersonal OrElse Not String.Equals(curEntry, _baselineEntryId, StringComparison.Ordinal) Then
                _baselineEntryId = ""
                _baselineCircleId = ""
                _knownLinkedIds = Nothing
                If _activeNotice IsNot Nothing Then
                    _activeNotice = Nothing
                    _activeEntryId = ""
                    _activeCircleId = ""
                    _generation += 1
                    Return CircleNoticeDecision.Dismiss(_generation)
                End If
            End If
            Return CircleNoticeDecision.None(_generation)
        End SyncLock
    End Function

    Public Function Dismiss(Optional expectedGeneration As Long = -1) As Boolean
        SyncLock _gate
            If _activeNotice Is Nothing Then Return False
            If expectedGeneration >= 0 AndAlso expectedGeneration <> _generation Then Return False
            _activeNotice = Nothing
            _activeEntryId = ""
            _activeCircleId = ""
            _generation += 1
            Return True
        End SyncLock
    End Function

    Public Function IsActionValid(generation As Long, expectedEntryId As String, expectedCircleId As String,
                                  currentEntryId As String, currentStatus As ExchangeCircleStatusInfo) As Boolean
        Dim wantEntry = Normalize(expectedEntryId)
        Dim wantCircle = Normalize(expectedCircleId)
        Dim curEntry = Normalize(currentEntryId)
        Dim curCircle = If(currentStatus Is Nothing, "", Normalize(currentStatus.CircleId))
        SyncLock _gate
            If _activeNotice Is Nothing OrElse generation <> _generation Then Return False
            If wantEntry.Length = 0 OrElse Not String.Equals(wantEntry, _activeEntryId, StringComparison.Ordinal) Then Return False
            If Not String.Equals(curEntry, _activeEntryId, StringComparison.Ordinal) Then Return False
            If currentStatus Is Nothing OrElse Not currentStatus.IsActive Then Return False
            If wantCircle.Length > 0 AndAlso Not String.Equals(wantCircle, _activeCircleId, StringComparison.Ordinal) Then Return False
            If _activeCircleId.Length > 0 AndAlso Not String.Equals(curCircle, _activeCircleId, StringComparison.Ordinal) Then Return False
            Return True
        End SyncLock
    End Function

    ' The members the memory holds: this computer's own programs are never news here.
    Private Shared Function OtherComputers(members As IEnumerable(Of ExchangeCircleDeviceInfo)) As IEnumerable(Of ExchangeCircleDeviceInfo)
        Return members.Where(Function(d) d IsNot Nothing AndAlso Not LinkedDevices.IsOwnComputer(d))
    End Function

    Private Shared Function LinkedIdSet(members As IReadOnlyList(Of ExchangeCircleDeviceInfo)) As HashSet(Of String)
        Dim ids As New HashSet(Of String)(StringComparer.Ordinal)
        If members IsNot Nothing Then
            For Each d In members
                If d Is Nothing Then Continue For
                Dim id = Normalize(d.DeviceId)
                If id.Length > 0 Then ids.Add(id)
            Next
        End If
        Return ids
    End Function

End Class
