Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' Thin wrapper around ExchangeKitCommandListener so T3 grant edits route through the kit's
' live controller directory (preserving real KeyId values and synchronizing under the target's
' settings gate) and SelfTest can exercise the same ordering without a live server.
Friend Interface IExternalControlListener
    Function ListControllers() As IReadOnlyList(Of ExchangeKitController)
    Function Allow(deviceId As String) As Boolean
    Function SetAccess(deviceId As String, command As String, access As ExchangeKitCommandAccess) As Boolean
    Function Remove(deviceId As String) As Boolean
    Function GetNewDevicesAccess() As IReadOnlyDictionary(Of String, ExchangeKitCommandAccess)
    Function SetNewDevicesAccess(command As String, access As ExchangeKitCommandAccess) As Boolean
    Function ResetNewDevicesAccess() As Boolean
    Function AllowAllToAll() As Boolean
End Interface

Friend NotInheritable Class ExchangeKitListenerAdapter
    Implements IExternalControlListener

    Private ReadOnly _listener As ExchangeKitCommandListener

    Public Sub New(listener As ExchangeKitCommandListener)
        If listener Is Nothing Then Throw New ArgumentNullException(NameOf(listener))
        _listener = listener
    End Sub

    Public Function ListControllers() As IReadOnlyList(Of ExchangeKitController) Implements IExternalControlListener.ListControllers
        Return _listener.ListControllers()
    End Function

    Public Function Allow(deviceId As String) As Boolean Implements IExternalControlListener.Allow
        Return _listener.Allow(deviceId)
    End Function

    Public Function SetAccess(deviceId As String, command As String, access As ExchangeKitCommandAccess) As Boolean Implements IExternalControlListener.SetAccess
        Return _listener.SetAccess(deviceId, command, access)
    End Function

    Public Function Remove(deviceId As String) As Boolean Implements IExternalControlListener.Remove
        Return _listener.Remove(deviceId)
    End Function

    Public Function GetNewDevicesAccess() As IReadOnlyDictionary(Of String, ExchangeKitCommandAccess) Implements IExternalControlListener.GetNewDevicesAccess
        Return _listener.GetNewDevicesAccess()
    End Function

    Public Function SetNewDevicesAccess(command As String, access As ExchangeKitCommandAccess) As Boolean Implements IExternalControlListener.SetNewDevicesAccess
        Return _listener.SetNewDevicesAccess(command, access)
    End Function

    Public Function ResetNewDevicesAccess() As Boolean Implements IExternalControlListener.ResetNewDevicesAccess
        Return _listener.ResetNewDevicesAccess()
    End Function

    Public Function AllowAllToAll() As Boolean Implements IExternalControlListener.AllowAllToAll
        Return _listener.AllowAllToAll()
    End Function
End Class

' The persistent per-PC grant store for REMOTE-CONTROL 0.25 (FILEDO-0789, FILEDO-0800, rules 8-11).
' Shares Sza.ExchangeKit's authoritative grant path (<SecretsDirectory>\entries\<entryId>\remote-command-grants.json,
' matching ExchangeCommandSettingsStore) and ring path (remote-command-ring.dat, owned and DPAPI-protected
' by ExchangeCommandRingFile). The live rule-8 switch stays ExchangeCommands.TakesCommands(); the file
' always persists listening=false, matching ExchangeCommandSettingsStore (rule 8).
' All exchange wire and ring encryption stay in Sza.ExchangeKit (DEVICE-EXCHANGE "One client").
Public Module ExternalControlStore

    Public Const SettingsFileName As String = "remote-command-grants.json"
    Public Const RingFileName As String = "remote-command-ring.dat"
    Public Const EntriesFolderName As String = "entries"

    Private Function ResolveEntryId(entryId As String) As String
        If entryId IsNot Nothing Then Return entryId
        Return If(CommanderExchange.Entry()?.EntryId, "")
    End Function

    Public Function StoreDirectory(Optional entryId As String = Nothing) As String
        Dim root = CommanderExchange.SecretsDirectory()
        Dim id = ResolveEntryId(entryId)
        If String.IsNullOrEmpty(id) Then Return root
        Return Path.Combine(root, EntriesFolderName, id)
    End Function

    Public Function SettingsPath(Optional entryId As String = Nothing) As String
        Return Path.Combine(StoreDirectory(entryId), SettingsFileName)
    End Function

    Public Function RingPath(Optional entryId As String = Nothing) As String
        Return Path.Combine(StoreDirectory(entryId), RingFileName)
    End Function

    Private NotInheritable Class FileSettingsStore
        Implements IRemoteControlStore

        Private ReadOnly _path As String

        Public Sub New(path As String)
            _path = path
        End Sub

        Public Function Load() As RemoteControlSettings Implements IRemoteControlStore.Load
            Try
                If Not File.Exists(_path) Then Return RemoteControlSettings.Off
                Dim parsed As RemoteControlSettings = Nothing
                If RemoteControlSettingsJson.TryParse(File.ReadAllText(_path), parsed) AndAlso parsed IsNot Nothing Then
                    ' Match ExchangeCommandSettingsStore: the HKCU rule-8 switch is the single source of truth.
                    Return parsed.WithListening(False)
                End If
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            End Try
            Return RemoteControlSettings.Off
        End Function

        Public Sub Save(settings As RemoteControlSettings) Implements IRemoteControlStore.Save
            If settings Is Nothing Then Throw New ArgumentNullException(NameOf(settings))
            ' Match ExchangeCommandSettingsStore: never persist listening=true to disk.
            WriteFileAtomically(_path, RemoteControlSettingsJson.Serialize(settings.WithListening(False)))
        End Sub
    End Class

    Private NotInheritable Class ProtectedRingStorage
        Implements IRemoteControlRingStorage

        Public Function Read() As String Implements IRemoteControlRingStorage.Read
            ' remote-command-ring.dat is DPAPI-encrypted by Sza.ExchangeKit's internal cipher.
            Return ""
        End Function

        Public Sub Write(snapshot As String) Implements IRemoteControlRingStorage.Write
            Throw New NotSupportedException("remote-command-ring.dat is managed exclusively by Sza.ExchangeKit.")
        End Sub
    End Class

    Private Sub WriteFileAtomically(path As String, text As String)
        ' IO.Path, not Path: the parameter shadows the System.IO.Path type (VB is case-insensitive).
        Dim folder = IO.Path.GetDirectoryName(path)
        Directory.CreateDirectory(folder)
        Dim tmp = path & "." & Guid.NewGuid().ToString("N") & ".tmp"
        Try
            File.WriteAllText(tmp, text)
            File.Move(tmp, path, True)
        Finally
            Try
                If File.Exists(tmp) Then File.Delete(tmp)
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            End Try
        End Try
    End Sub

    Public Function OpenSettingsStore(Optional entryId As String = Nothing) As IRemoteControlStore
        Return New FileSettingsStore(SettingsPath(entryId))
    End Function

    Public Function OpenRingStorage() As IRemoteControlRingStorage
        Return New ProtectedRingStorage()
    End Function

    ' Loads the persisted settings: OFF when nothing was stored yet or the file is
    ' unreadable, so install and reset both start OFF (rule 8).
    Public Function LoadSettings(Optional entryId As String = Nothing) As RemoteControlSettings
        Return OpenSettingsStore(entryId).Load()
    End Function

    ' Persists the candidate; on failure the caller's in-memory copy is untouched
    ' (save-failed rollback) and the result is False.
    Public Function TrySaveSettings(candidate As RemoteControlSettings) As Boolean
        Return TrySaveSettings(candidate, OpenSettingsStore())
    End Function

    Public Function TrySaveSettings(candidate As RemoteControlSettings, entryId As String) As Boolean
        Return TrySaveSettings(candidate, OpenSettingsStore(entryId))
    End Function

    ' The same save through an explicit store (the SelfTest failure double).
    Public Function TrySaveSettings(candidate As RemoteControlSettings, store As IRemoteControlStore) As Boolean
        Try
            store.Save(candidate)
            Return True
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
            TypeOf ex Is ArgumentException
            Return False
        End Try
    End Function

    ' Keeps the grant file aligned with the rule-8 switch (file stores listening=false per
    ' ExchangeCommandSettingsStore; HKCU TakeCommands stays the live switch).
    Public Function SyncFromSwitch(Optional entryId As String = Nothing) As Boolean
        Dim stored = LoadSettings(entryId)
        Dim live = ExchangeCommands.TakesCommands()
        If stored.ListeningOn = live Then Return True
        Return TrySaveSettings(stored.WithListening(live), entryId)
    End Function

    ' Reset (rule 8): drops the persisted grant and replay-ring files and the live switch together,
    ' so a later load cannot resurrect an older ON.
    Public Sub ResetStore(Optional entryId As String = Nothing)
        Try
            Dim settingsFile = SettingsPath(entryId)
            Dim ringFile = RingPath(entryId)
            If File.Exists(settingsFile) Then File.Delete(settingsFile)
            If File.Exists(ringFile) Then File.Delete(ringFile)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
        End Try
        ExchangeCommands.SetTakesCommands(False)
    End Sub

    ' Carrier sign-out (REMOTE-CONTROL 0.26 rules 8-9): drops this entry's persisted grant file
    ' (including its new-devices template) and replay ring without touching TakeCommands or other entries.
    Public Sub ClearCarrierGrants(entryId As String)
        If String.IsNullOrEmpty(entryId) Then Return
        Try
            Dim settingsFile = SettingsPath(entryId)
            Dim ringFile = RingPath(entryId)
            If File.Exists(settingsFile) Then File.Delete(settingsFile)
            If File.Exists(ringFile) Then File.Delete(ringFile)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
        End Try
    End Sub

    ' Entry point for the taking path: loads, migrates to the current catalogue, follows
    ' the live switch in memory, and persists migrated grants once (listening=false on disk).
    ' A failed save returns the stored copy, so the turn runs on what is on disk (save-failed rollback).
    Public Function EnsureLoaded(catalogue As IEnumerable(Of RemoteControlVerbInfo), Optional entryId As String = Nothing) As RemoteControlSettings
        Dim stored = LoadSettings(entryId)
        Dim candidate = stored.MigrateForCatalogue(catalogue).WithListening(ExchangeCommands.TakesCommands())
        If TrySaveSettings(candidate, entryId) Then Return candidate
        Return stored
    End Function

    ' Returns an in-memory replay ring handle; Sza.ExchangeKit owns the on-disk DPAPI ring file.
    Public Function OpenRing() As RemoteControlRing
        Return OpenRing(OpenRingStorage())
    End Function

    Public Function OpenRing(storage As IRemoteControlRingStorage) As RemoteControlRing
        Dim ring As New RemoteControlRing(storage, RemoteControlLimits.DefaultRingCapacity)
        ring.Load(DateTimeOffset.Now)
        Return ring
    End Function

    ' Refuses to overwrite Sza.ExchangeKit's DPAPI-encrypted remote-command-ring.dat with plaintext.
    Public Function SaveRing(ring As RemoteControlRing) As Boolean
        Return False
    End Function

    Public Function SaveRing(ring As RemoteControlRing, storage As IRemoteControlRingStorage) As Boolean
        If ring Is Nothing OrElse storage Is Nothing Then Return False
        Try
            storage.Write(ring.ToJson())
            Return True
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
            TypeOf ex Is ArgumentException OrElse TypeOf ex Is NotSupportedException
            Return False
        End Try
    End Function

    Friend Function ToKitAccess(level As RemoteControlGrantLevel) As ExchangeKitCommandAccess
        Select Case level
            Case RemoteControlGrantLevel.Always : Return ExchangeKitCommandAccess.Always
            Case RemoteControlGrantLevel.Ask : Return ExchangeKitCommandAccess.Ask
            Case Else : Return ExchangeKitCommandAccess.NoAccess
        End Select
    End Function

    ' Lists every device whose presence or verb levels differ between before and after for entryId.
    Friend Function ChangedDeviceIds(entryId As String, before As RemoteControlSettings, after As RemoteControlSettings,
                                     catalogue As IReadOnlyList(Of RemoteControlVerbInfo)) As List(Of String)
        Dim allIds As New HashSet(Of String)(StringComparer.Ordinal)
        For Each g In before.Controllers(entryId)
            If Not String.IsNullOrEmpty(g.DeviceId) Then allIds.Add(g.DeviceId)
        Next
        For Each g In after.Controllers(entryId)
            If Not String.IsNullOrEmpty(g.DeviceId) Then allIds.Add(g.DeviceId)
        Next
        Dim changed As New List(Of String)()
        For Each deviceId In allIds.OrderBy(Function(id) id, StringComparer.Ordinal)
            Dim b = before.Controller(entryId, deviceId)
            Dim a = after.Controller(entryId, deviceId)
            If b Is Nothing AndAlso a Is Nothing Then Continue For
            If b Is Nothing OrElse a Is Nothing Then
                changed.Add(deviceId)
                Continue For
            End If
            Dim differs = False
            For Each v In catalogue
                If b.LevelFor(v, catalogue) <> a.LevelFor(v, catalogue) Then
                    differs = True
                    Exit For
                End If
            Next
            If differs Then changed.Add(deviceId)
        Next
        Return changed
    End Function

    ' Routes grant mutations through ExchangeKitCommandListener so new controllers receive real
    ' KeyId values from the live directory. Raises run before lowers so SetAccess's WithControllerOrDrop
    ' never prematurely drops a controller while switching from one non-NoAccess verb to another.
    Friend Function ApplyGrantDelta(listener As IExternalControlListener, entryId As String,
                                    deviceIds As IEnumerable(Of String), before As RemoteControlSettings,
                                    after As RemoteControlSettings, catalogue As IReadOnlyList(Of RemoteControlVerbInfo)) As Boolean
        If listener Is Nothing Then Return False
        For Each deviceId In deviceIds.Where(Function(id) Not String.IsNullOrEmpty(id)).Distinct(StringComparer.Ordinal)
            Dim desired = after.Controller(entryId, deviceId)
            Dim current = before.Controller(entryId, deviceId)
            If desired Is Nothing OrElse Not desired.HasAnyGrant() Then
                If current IsNot Nothing Then
                    If Not listener.Remove(deviceId) Then Return False
                End If
                Continue For
            End If

            Dim haveLevels As New Dictionary(Of String, RemoteControlGrantLevel)(StringComparer.Ordinal)
            If current Is Nothing OrElse String.IsNullOrEmpty(current.KeyId) Then
                If Not listener.Allow(deviceId) Then Return False
                ' RemoteControlGrant.NewController defaults Safe verbs to clamped Always, others to NoAccess.
                For Each v In catalogue
                    Dim initial = If(v.Risk = RemoteControlRisk.Safe, RemoteControlGrantLevel.Always, RemoteControlGrantLevel.NoAccess)
                    haveLevels(v.Name) = RemoteControlGrantLevels.ClampFor(v.Confirm, initial)
                Next
            Else
                For Each v In catalogue
                    haveLevels(v.Name) = current.LevelFor(v, catalogue)
                Next
            End If

            ' Pass 1: apply non-NoAccess levels first so the controller stays alive during verb swaps.
            For Each v In catalogue
                Dim want = RemoteControlGrantLevels.ClampFor(v.Confirm, desired.LevelFor(v, catalogue))
                If want <> RemoteControlGrantLevel.NoAccess AndAlso haveLevels(v.Name) <> want Then
                    If Not listener.SetAccess(deviceId, v.Name, ToKitAccess(want)) Then Return False
                End If
            Next
            ' Pass 2: apply NoAccess levels once all desired grants are already in place.
            For Each v In catalogue
                Dim want = RemoteControlGrantLevels.ClampFor(v.Confirm, desired.LevelFor(v, catalogue))
                If want = RemoteControlGrantLevel.NoAccess AndAlso haveLevels(v.Name) <> RemoteControlGrantLevel.NoAccess Then
                    If Not listener.SetAccess(deviceId, v.Name, ExchangeKitCommandAccess.NoAccess) Then Return False
                End If
            Next
        Next
        Return True
    End Function

    ' True when the local new-devices default template differs between before and after for entryId.
    Friend Function NewDeviceTemplateChanged(entryId As String, before As RemoteControlSettings, after As RemoteControlSettings,
                                             catalogue As IReadOnlyList(Of RemoteControlVerbInfo)) As Boolean
        Dim b = If(before, RemoteControlSettings.Off).NewDeviceTemplate(entryId)
        Dim a = If(after, RemoteControlSettings.Off).NewDeviceTemplate(entryId)
        If b Is Nothing AndAlso a Is Nothing Then Return False
        For Each v In catalogue
            Dim bl = If(b Is Nothing, RemoteControlGrantLevel.NoAccess, b.LevelFor(v, catalogue))
            Dim al = If(a Is Nothing, RemoteControlGrantLevel.NoAccess, a.LevelFor(v, catalogue))
            If bl <> al Then Return True
        Next
        Return False
    End Function

    ' Applies local new-devices template changes through ExchangeKitCommandListener (two-pass:
    ' raises before lowers; ResetNewDevicesAccess when cleared back to all no-access).
    Friend Function ApplyNewDeviceTemplateDelta(listener As IExternalControlListener, entryId As String,
                                                before As RemoteControlSettings, after As RemoteControlSettings,
                                                catalogue As IReadOnlyList(Of RemoteControlVerbInfo)) As Boolean
        If listener Is Nothing Then Return False
        Dim current = If(before, RemoteControlSettings.Off).NewDeviceTemplate(entryId)
        Dim desired = If(after, RemoteControlSettings.Off).NewDeviceTemplate(entryId)
        If desired Is Nothing OrElse Not desired.HasAnyGrant() Then
            If current IsNot Nothing AndAlso current.HasAnyGrant() Then
                Return listener.ResetNewDevicesAccess()
            End If
            Return True
        End If
        ' Pass 1: apply non-NoAccess levels first.
        For Each v In catalogue
            Dim have = If(current Is Nothing, RemoteControlGrantLevel.NoAccess, current.LevelFor(v, catalogue))
            Dim want = RemoteControlGrantLevels.ClampFor(v.Confirm, desired.LevelFor(v, catalogue))
            If want <> RemoteControlGrantLevel.NoAccess AndAlso have <> want Then
                If Not listener.SetNewDevicesAccess(v.Name, ToKitAccess(want)) Then Return False
            End If
        Next
        ' Pass 2: apply NoAccess levels afterwards.
        For Each v In catalogue
            Dim have = If(current Is Nothing, RemoteControlGrantLevel.NoAccess, current.LevelFor(v, catalogue))
            Dim want = RemoteControlGrantLevels.ClampFor(v.Confirm, desired.LevelFor(v, catalogue))
            If want = RemoteControlGrantLevel.NoAccess AndAlso have <> RemoteControlGrantLevel.NoAccess Then
                If Not listener.SetNewDevicesAccess(v.Name, ExchangeKitCommandAccess.NoAccess) Then Return False
            End If
        Next
        Return True
    End Function

    ' Validates an offline edit (no live listener): removals and edits to existing grants with a
    ' real KeyId succeed (preserving the real KeyId); adding a grant for a device with no KeyId
    ' returns Nothing so an empty KeyId is never written into remote-command-grants.json.
    Friend Function SanitizeOfflineUpdate(entryId As String, deviceIds As IEnumerable(Of String),
                                          before As RemoteControlSettings, after As RemoteControlSettings) As RemoteControlSettings
        Dim result = after.WithListening(False)
        For Each deviceId In deviceIds.Where(Function(id) Not String.IsNullOrEmpty(id)).Distinct(StringComparer.Ordinal)
            Dim desired = after.Controller(entryId, deviceId)
            Dim current = before.Controller(entryId, deviceId)
            If desired Is Nothing OrElse Not desired.HasAnyGrant() Then
                result = result.WithoutController(entryId, deviceId)
            ElseIf current Is Nothing OrElse String.IsNullOrEmpty(current.KeyId) Then
                Return Nothing
            ElseIf String.IsNullOrEmpty(desired.KeyId) Then
                Dim preserved = RemoteControlGrant.WithVerbLevels(deviceId, current.KeyId, desired.DeviceName, desired.VerbLevels, desired.Classes)
                result = result.WithController(entryId, preserved)
            End If
        Next
        Return result
    End Function

End Module
