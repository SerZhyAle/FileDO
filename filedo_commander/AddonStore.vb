Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Nodes

' One owner-installed add-on record tracked by AddonStore (FILEDO-1528).
Public NotInheritable Class InstalledAddon
    Public Property Id As String = ""
    Public Property ManifestPath As String = ""
    Public Property Enabled As Boolean = True
    Public Property TimeoutSeconds As Integer = AddonManifest.DefaultTimeoutSecondsValue
    Public Property InstalledAt As String = ""
    Public Property Manifest As AddonManifest
    Public Property LoadProblem As String
    Public Property StoreBlocked As Boolean

    Public ReadOnly Property DisplayName As String
        Get
            If Manifest IsNot Nothing AndAlso Not String.IsNullOrEmpty(Manifest.Name) Then Return Manifest.Name
            Return Id
        End Get
    End Property

    Public ReadOnly Property IsUsable As Boolean
        Get
            Return Not StoreBlocked AndAlso Manifest IsNot Nothing AndAlso LoadProblem Is Nothing
        End Get
    End Property

    Public Function ToDefinition() As AddonDefinition
        If Not IsUsable Then Return Nothing
        Return Manifest.ToDefinition(TimeoutSeconds)
    End Function
End Class

' Optional enable/disable and timeout override for a built-in starter column add-on (FILEDO-1534).
Public NotInheritable Class StarterAddonOverride
    Public Property Enabled As Boolean = True
    Public Property TimeoutSeconds As Integer = 0
End Class

' Persistent owner-only add-on store (addons.json). Never auto-scans or auto-installs manifests
' dropped into the folder; only explicit Install calls record an add-on. External files on disk
' are never deleted by Remove, and built-in add-ons (PhoneAddon) are never stored or altered here.
Public NotInheritable Class AddonStore
    Public Const StateFileName As String = "addons.json"
    Public Const StateSchemaVersion As Integer = 1

    Friend Shared Property DefaultFolderOverride As String

    Private ReadOnly _gate As New Object()
    Private ReadOnly _records As New List(Of InstalledAddon)()
    Private ReadOnly _starterOverrides As New Dictionary(Of String, StarterAddonOverride)(StringComparer.OrdinalIgnoreCase)
    Private _loaded As Boolean

    Public ReadOnly Property Folder As String
    Public ReadOnly Property StateFilePath As String

    Public Sub New(folder As String)
        Me.Folder = folder
        StateFilePath = Path.Combine(folder, StateFileName)
    End Sub

    Public Shared Function DefaultFolder() As String
        If Not String.IsNullOrWhiteSpace(DefaultFolderOverride) Then Return Path.GetFullPath(DefaultFolderOverride.Trim())
        Return Path.Combine(CommanderAppData.CommanderRoot(), "addons")
    End Function

    Public Shared Function OpenDefault() As AddonStore
        Return New AddonStore(DefaultFolder())
    End Function

    Private Sub EnsureLoadedLocked()
        If _loaded Then Return
        ReloadLocked()
    End Sub

    Public Sub Reload()
        SyncLock _gate
            ReloadLocked()
        End SyncLock
    End Sub

    Private Sub ReloadLocked()
        _records.Clear()
        _starterOverrides.Clear()
        _loaded = True
        Dim storeBlocked = Not AddonPolicy.IsExternalAddonsAllowed()
        If Not File.Exists(StateFilePath) Then Return
        Dim root As JsonObject
        Try
            root = TryCast(JsonNode.Parse(File.ReadAllText(StateFilePath, Encoding.UTF8)), JsonObject)
        Catch
            Return
        End Try
        If root Is Nothing Then Return
        Dim starterObj = TryCast(root("starterOverrides"), JsonObject)
        If starterObj IsNot Nothing Then
            For Each kv In starterObj
                If Not StarterColumnAddons.IsStarterId(kv.Key) Then Continue For
                Dim entryObj = TryCast(kv.Value, JsonObject)
                If entryObj Is Nothing Then Continue For
                Dim ov As New StarterAddonOverride() With {
                    .Enabled = GetFlag(entryObj, "enabled", True),
                    .TimeoutSeconds = GetInt(entryObj, "timeoutSeconds", 0)
                }
                If ov.TimeoutSeconds > 0 Then
                    ov.TimeoutSeconds = Math.Max(AddonManifest.MinTimeoutSeconds, Math.Min(AddonManifest.MaxTimeoutSeconds, ov.TimeoutSeconds))
                End If
                _starterOverrides(kv.Key.Trim()) = ov
            Next
        End If
        Dim arr = TryCast(root("addons"), JsonArray)
        If arr Is Nothing Then Return
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each entry In arr
            Dim obj = TryCast(entry, JsonObject)
            If obj Is Nothing Then Continue For
            Dim id = GetString(obj, "id").Trim()
            Dim manifestPath = GetString(obj, "manifestPath").Trim()
            If id.Length = 0 OrElse manifestPath.Length = 0 Then Continue For
            If String.Equals(id, PhoneAddon.AddonId, StringComparison.OrdinalIgnoreCase) Then Continue For
            If Not seen.Add(id) Then Continue For
            Dim enabled = GetFlag(obj, "enabled", True)
            Dim timeoutSeconds = GetInt(obj, "timeoutSeconds", AddonManifest.DefaultTimeoutSecondsValue)
            timeoutSeconds = Math.Max(AddonManifest.MinTimeoutSeconds, Math.Min(AddonManifest.MaxTimeoutSeconds, timeoutSeconds))
            Dim installedAt = GetString(obj, "installedAt").Trim()

            Dim rec As New InstalledAddon() With {
                .Id = id,
                .ManifestPath = manifestPath,
                .Enabled = enabled,
                .TimeoutSeconds = timeoutSeconds,
                .InstalledAt = installedAt,
                .StoreBlocked = storeBlocked
            }
            Dim parsed = AddonManifestLoader.LoadFile(manifestPath, checkStorePolicy:=False)
            If parsed.Ok Then
                rec.Manifest = parsed.Manifest
                If Not String.Equals(parsed.Manifest.Id, id, StringComparison.OrdinalIgnoreCase) Then
                    rec.LoadProblem = "Manifest id '" & parsed.Manifest.Id & "' does not match installed id '" & id & "'."
                End If
            Else
                rec.LoadProblem = parsed.Problem
            End If
            If storeBlocked Then
                rec.LoadProblem = AddonPolicy.ExternalAddonsBlockedReason()
            End If
            _records.Add(rec)
        Next
    End Sub

    Public Function Records() As IReadOnlyList(Of InstalledAddon)
        SyncLock _gate
            EnsureLoadedLocked()
            Dim storeBlocked = Not AddonPolicy.IsExternalAddonsAllowed()
            Return _records.Select(Function(r) CopyRecord(r, storeBlocked)).ToList().AsReadOnly()
        End SyncLock
    End Function

    Public Function Find(id As String) As InstalledAddon
        If String.IsNullOrWhiteSpace(id) Then Return Nothing
        SyncLock _gate
            EnsureLoadedLocked()
            Dim found = _records.FirstOrDefault(Function(r) String.Equals(r.Id, id.Trim(), StringComparison.OrdinalIgnoreCase))
            If found Is Nothing Then Return Nothing
            Return CopyRecord(found, Not AddonPolicy.IsExternalAddonsAllowed())
        End SyncLock
    End Function

    Public Function Install(manifestPathOrFolder As String, ByRef problem As String, Optional replace As Boolean = False) As InstalledAddon
        problem = Nothing
        If Not AddonPolicy.IsExternalAddonsAllowed() Then
            problem = AddonPolicy.ExternalAddonsBlockedReason()
            Return Nothing
        End If
        Dim parsed = AddonManifestLoader.LoadFile(manifestPathOrFolder, checkStorePolicy:=True)
        If Not parsed.Ok Then
            problem = parsed.Problem
            Return Nothing
        End If
        Dim m = parsed.Manifest
        If String.Equals(m.Id, PhoneAddon.AddonId, StringComparison.OrdinalIgnoreCase) Then
            problem = AddonTexts.T("addon.builtInProtected", "en")
            Return Nothing
        End If
        SyncLock _gate
            EnsureLoadedLocked()
            Dim existing = _records.FirstOrDefault(Function(r) String.Equals(r.Id, m.Id, StringComparison.OrdinalIgnoreCase))
            If existing IsNot Nothing AndAlso Not replace Then
                problem = "An add-on with id '" & m.Id & "' is already installed."
                Return Nothing
            End If
            Dim enabled = If(existing IsNot Nothing, existing.Enabled, True)
            Dim timeoutSeconds = If(existing IsNot Nothing, existing.TimeoutSeconds, m.DefaultTimeoutSeconds)
            Dim rec As New InstalledAddon() With {
                .Id = m.Id,
                .ManifestPath = m.ManifestPath,
                .Enabled = enabled,
                .TimeoutSeconds = timeoutSeconds,
                .InstalledAt = DateTime.UtcNow.ToString("yyyy-MM-ddTHH:mm:ssZ"),
                .Manifest = m,
                .StoreBlocked = False
            }
            If existing IsNot Nothing Then _records.Remove(existing)
            _records.Add(rec)
            If Not SaveLocked(problem) Then Return Nothing
            Return CopyRecord(rec, False)
        End SyncLock
    End Function

    Public Function SetEnabled(id As String, enabled As Boolean, ByRef problem As String) As Boolean
        problem = Nothing
        If String.IsNullOrWhiteSpace(id) Then
            problem = "Add-on id must not be empty."
            Return False
        End If
        If String.Equals(id.Trim(), PhoneAddon.AddonId, StringComparison.OrdinalIgnoreCase) Then
            problem = AddonTexts.T("addon.builtInProtected", "en")
            Return False
        End If
        If enabled AndAlso Not AddonPolicy.IsExternalAddonsAllowed() Then
            problem = AddonPolicy.ExternalAddonsBlockedReason()
            Return False
        End If
        SyncLock _gate
            EnsureLoadedLocked()
            Dim rec = _records.FirstOrDefault(Function(r) String.Equals(r.Id, id.Trim(), StringComparison.OrdinalIgnoreCase))
            If rec Is Nothing Then
                problem = "Add-on '" & id & "' is not installed."
                Return False
            End If
            rec.Enabled = enabled
            Return SaveLocked(problem)
        End SyncLock
    End Function

    Public Function SetTimeout(id As String, timeoutSeconds As Integer, ByRef problem As String) As Boolean
        problem = Nothing
        If String.IsNullOrWhiteSpace(id) Then
            problem = "Add-on id must not be empty."
            Return False
        End If
        If String.Equals(id.Trim(), PhoneAddon.AddonId, StringComparison.OrdinalIgnoreCase) Then
            problem = AddonTexts.T("addon.builtInProtected", "en")
            Return False
        End If
        If timeoutSeconds < AddonManifest.MinTimeoutSeconds OrElse timeoutSeconds > AddonManifest.MaxTimeoutSeconds Then
            problem = "Timeout must be between " & AddonManifest.MinTimeoutSeconds & " and " & AddonManifest.MaxTimeoutSeconds & " seconds."
            Return False
        End If
        SyncLock _gate
            EnsureLoadedLocked()
            Dim rec = _records.FirstOrDefault(Function(r) String.Equals(r.Id, id.Trim(), StringComparison.OrdinalIgnoreCase))
            If rec Is Nothing Then
                problem = "Add-on '" & id & "' is not installed."
                Return False
            End If
            rec.TimeoutSeconds = timeoutSeconds
            Return SaveLocked(problem)
        End SyncLock
    End Function

    Public Function Remove(id As String, ByRef problem As String) As Boolean
        problem = Nothing
        If String.IsNullOrWhiteSpace(id) Then
            problem = "Add-on id must not be empty."
            Return False
        End If
        If String.Equals(id.Trim(), PhoneAddon.AddonId, StringComparison.OrdinalIgnoreCase) Then
            problem = AddonTexts.T("addon.builtInProtected", "en")
            Return False
        End If
        SyncLock _gate
            EnsureLoadedLocked()
            Dim removed = _records.RemoveAll(Function(r) String.Equals(r.Id, id.Trim(), StringComparison.OrdinalIgnoreCase))
            If removed = 0 Then
                problem = "Add-on '" & id & "' is not installed."
                Return False
            End If
            Return SaveLocked(problem)
        End SyncLock
    End Function

    Public Function GetStarterOverride(id As String) As StarterAddonOverride
        If String.IsNullOrWhiteSpace(id) Then Return Nothing
        SyncLock _gate
            EnsureLoadedLocked()
            Dim ov As StarterAddonOverride = Nothing
            If _starterOverrides.TryGetValue(id.Trim(), ov) Then
                Return New StarterAddonOverride() With {.Enabled = ov.Enabled, .TimeoutSeconds = ov.TimeoutSeconds}
            End If
            Return Nothing
        End SyncLock
    End Function

    Public Function SetStarterEnabled(id As String, enabled As Boolean, ByRef problem As String) As Boolean
        problem = Nothing
        If Not StarterColumnAddons.IsStarterId(id) Then
            problem = "Unknown starter add-on id: " & id
            Return False
        End If
        SyncLock _gate
            EnsureLoadedLocked()
            Dim key = id.Trim().ToLowerInvariant()
            Dim ov As StarterAddonOverride = Nothing
            If Not _starterOverrides.TryGetValue(key, ov) Then
                ov = New StarterAddonOverride()
                _starterOverrides(key) = ov
            End If
            ov.Enabled = enabled
            Return SaveLocked(problem)
        End SyncLock
    End Function

    Public Function SetStarterTimeout(id As String, timeoutSeconds As Integer, ByRef problem As String) As Boolean
        problem = Nothing
        If Not StarterColumnAddons.IsStarterId(id) Then
            problem = "Unknown starter add-on id: " & id
            Return False
        End If
        If timeoutSeconds < AddonManifest.MinTimeoutSeconds OrElse timeoutSeconds > AddonManifest.MaxTimeoutSeconds Then
            problem = "Timeout must be between " & AddonManifest.MinTimeoutSeconds & " and " & AddonManifest.MaxTimeoutSeconds & " seconds."
            Return False
        End If
        SyncLock _gate
            EnsureLoadedLocked()
            Dim key = id.Trim().ToLowerInvariant()
            Dim ov As StarterAddonOverride = Nothing
            If Not _starterOverrides.TryGetValue(key, ov) Then
                ov = New StarterAddonOverride()
                _starterOverrides(key) = ov
            End If
            ov.TimeoutSeconds = timeoutSeconds
            Return SaveLocked(problem)
        End SyncLock
    End Function

    Private Function SaveLocked(ByRef problem As String) As Boolean
        Try
            Dim arr As New JsonArray()
            For Each r In _records.OrderBy(Function(x) x.Id, StringComparer.OrdinalIgnoreCase)
                arr.Add(New JsonObject() From {
                    {"id", r.Id},
                    {"manifestPath", r.ManifestPath},
                    {"enabled", r.Enabled},
                    {"timeoutSeconds", r.TimeoutSeconds},
                    {"installedAt", r.InstalledAt}
                })
            Next
            Dim root As New JsonObject() From {
                {"schemaVersion", StateSchemaVersion},
                {"addons", arr}
            }
            If _starterOverrides.Count > 0 Then
                Dim starters As New JsonObject()
                For Each kv In _starterOverrides.OrderBy(Function(p) p.Key, StringComparer.OrdinalIgnoreCase)
                    Dim o As New JsonObject() From {{"enabled", kv.Value.Enabled}}
                    If kv.Value.TimeoutSeconds > 0 Then o("timeoutSeconds") = kv.Value.TimeoutSeconds
                    starters(kv.Key) = o
                Next
                root("starterOverrides") = starters
            End If
            Dim bytes = Encoding.UTF8.GetBytes(root.ToJsonString(New JsonSerializerOptions With {.WriteIndented = True}) & vbLf)
            SettingsStore.WriteAtomic(StateFilePath, bytes)
            Return True
        Catch
            problem = "The add-on list could not be saved."
            Return False
        End Try
    End Function

    Private Shared Function CopyRecord(src As InstalledAddon, storeBlocked As Boolean) As InstalledAddon
        Return New InstalledAddon() With {
            .Id = src.Id,
            .ManifestPath = src.ManifestPath,
            .Enabled = src.Enabled,
            .TimeoutSeconds = src.TimeoutSeconds,
            .InstalledAt = src.InstalledAt,
            .Manifest = src.Manifest,
            .StoreBlocked = storeBlocked,
            .LoadProblem = If(storeBlocked, AddonPolicy.ExternalAddonsBlockedReason(), src.LoadProblem)
        }
    End Function

    Private Shared Function GetString(obj As JsonObject, key As String) As String
        Dim node As JsonNode = Nothing
        If Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return ""
        Try
            Return node.GetValue(Of String)()
        Catch
            Return ""
        End Try
    End Function

    Private Shared Function GetFlag(obj As JsonObject, key As String, fallback As Boolean) As Boolean
        Dim node As JsonNode = Nothing
        If Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return fallback
        Try
            Return node.GetValue(Of Boolean)()
        Catch
            Return fallback
        End Try
    End Function

    Private Shared Function GetInt(obj As JsonObject, key As String, fallback As Integer) As Integer
        Dim node As JsonNode = Nothing
        If Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return fallback
        Try
            Return node.GetValue(Of Integer)()
        Catch
            Return fallback
        End Try
    End Function
End Class
