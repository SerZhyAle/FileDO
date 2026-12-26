Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Nodes

' FILEDO-0711 (M4 P08): Working list virtual panel tab.
' Holds full paths from multiple folders, drives and shares without moving them.
' Persists as readable JSON files under <settings>\working-lists\<safe-name>.json
' or at a user-chosen file path, written atomically via SettingsStore.WriteAtomic.
' Plain data with no WPF types, so SelfTestWorkingList proves everything without a window.

Public NotInheritable Class WorkingList
    Public Const SchemaVersion As Integer = 1

    Private ReadOnly _paths As New List(Of String)()
    Private ReadOnly _seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)

    Public Property Name As String
    Public Property SavedPath As String
    Public Property CreatedUtc As DateTime
    Public Property UpdatedUtc As DateTime

    Public Sub New(Optional name As String = Nothing)
        Me.Name = WorkingListStore.CleanName(name)
        Dim now = DateTime.UtcNow
        CreatedUtc = now
        UpdatedUtc = now
    End Sub

    Public ReadOnly Property Place As String
        Get
            Return WorkingListStore.PlaceFor(Name)
        End Get
    End Property

    Public ReadOnly Property Paths As IReadOnlyList(Of String)
        Get
            Return _paths
        End Get
    End Property

    Public ReadOnly Property Count As Integer
        Get
            Return _paths.Count
        End Get
    End Property

    ' Normalizes a file or folder path for case-insensitive deduplication on Windows.
    ' Returns Nothing for empty, virtual working-list places, or paths inside a secret container.
    Public Shared Function NormalizePath(rawPath As String) As String
        If String.IsNullOrWhiteSpace(rawPath) Then Return Nothing
        Dim trimmed = rawPath.Trim().Trim(""""c).Trim()
        If trimmed.Length = 0 Then Return Nothing
        If WorkingListStore.IsWorkingListPath(trimmed) Then Return Nothing
        ' Inner paths of secret containers are never persisted or held in working lists.
        If SecretPlace.Persisted(trimmed) <> trimmed Then Return Nothing
        Try
            Dim full = Path.GetFullPath(trimmed)
            Dim root = Path.GetPathRoot(full)
            If Not String.IsNullOrEmpty(root) AndAlso String.Equals(full.TrimEnd("\"c, "/"c), root.TrimEnd("\"c, "/"c), StringComparison.OrdinalIgnoreCase) Then
                Return root
            End If
            Return full.TrimEnd("\"c, "/"c)
        Catch
            Return Nothing
        End Try
    End Function

    Public Function ContainsPath(path As String) As Boolean
        Dim normalized = NormalizePath(path)
        If normalized Is Nothing Then Return False
        Return _seen.Contains(normalized)
    End Function

    Public Function AddPath(path As String) As Boolean
        Dim normalized = NormalizePath(path)
        If normalized Is Nothing Then Return False
        If Not _seen.Add(normalized) Then Return False
        _paths.Add(normalized)
        UpdatedUtc = DateTime.UtcNow
        Return True
    End Function

    Public Function AddPaths(paths As IEnumerable(Of String)) As Integer
        If paths Is Nothing Then Return 0
        Dim added = 0
        For Each p In paths
            If AddPath(p) Then added += 1
        Next
        Return added
    End Function

    Public Function RemovePath(path As String) As Boolean
        Dim normalized = NormalizePath(path)
        If normalized Is Nothing Then
            If String.IsNullOrWhiteSpace(path) Then Return False
            Dim idx = _paths.FindIndex(Function(existing) String.Equals(existing, path.Trim(), StringComparison.OrdinalIgnoreCase))
            If idx < 0 Then Return False
            _seen.Remove(_paths(idx))
            _paths.RemoveAt(idx)
            UpdatedUtc = DateTime.UtcNow
            Return True
        End If
        If Not _seen.Remove(normalized) Then Return False
        Dim index = _paths.FindIndex(Function(existing) String.Equals(existing, normalized, StringComparison.OrdinalIgnoreCase))
        If index >= 0 Then _paths.RemoveAt(index)
        UpdatedUtc = DateTime.UtcNow
        Return True
    End Function

    Public Function RemovePaths(paths As IEnumerable(Of String)) As Integer
        If paths Is Nothing Then Return 0
        Dim removed = 0
        For Each p In paths
            If RemovePath(p) Then removed += 1
        Next
        Return removed
    End Function

    Public Sub Clear()
        _paths.Clear()
        _seen.Clear()
        UpdatedUtc = DateTime.UtcNow
    End Sub

    ' Builds PanelItem rows from the held paths using non-throwing stat calls.
    ' Missing or inaccessible items are marked IsMissing = True rather than throwing.
    Public Function BuildItems() As List(Of PanelItem)
        Dim items As New List(Of PanelItem)(_paths.Count)
        For Each fullPath In _paths
            items.Add(StatItem(fullPath))
        Next
        Return items
    End Function

    Public Shared Function StatItem(fullPath As String) As PanelItem
        Dim name = DisplayNameOf(fullPath)
        Try
            If File.Exists(fullPath) Then
                Dim fi As New FileInfo(fullPath)
                Dim size As Long = 0
                Dim modified = DateTime.MinValue
                Dim attrs = FileAttributes.Normal
                Try
                    size = fi.Length
                Catch
                End Try
                Try
                    modified = fi.LastWriteTime
                Catch
                End Try
                Try
                    attrs = fi.Attributes
                Catch
                End Try
                Return New PanelItem(name, size, modified, False, attrs) With {
                    .FullPath = fullPath,
                    .IsMissing = False
                }
            End If
            If Directory.Exists(fullPath) Then
                Dim di As New DirectoryInfo(fullPath)
                Dim modified = DateTime.MinValue
                Dim attrs = FileAttributes.Directory
                Try
                    modified = di.LastWriteTime
                Catch
                End Try
                Try
                    attrs = di.Attributes
                Catch
                End Try
                Return New PanelItem(name, 0, modified, True, attrs) With {
                    .FullPath = fullPath,
                    .IsMissing = False
                }
            End If
        Catch
            ' Network error, bad permission, offline drive: fall through to missing marker.
        End Try
        Return New PanelItem(name, 0, DateTime.MinValue, False, FileAttributes.Normal) With {
            .FullPath = fullPath,
            .IsMissing = True
        }
    End Function

    Private Shared Function DisplayNameOf(fullPath As String) As String
        If String.IsNullOrEmpty(fullPath) Then Return ""
        Dim trimmed = fullPath.TrimEnd("\"c, "/"c)
        If trimmed.Length = 0 Then Return fullPath
        Try
            Dim name = Path.GetFileName(trimmed)
            Return If(String.IsNullOrEmpty(name), trimmed, name)
        Catch
            Return fullPath
        End Try
    End Function

    ' Returns the real parent folder of a working list item (or Nothing if unavailable/root).
    Public Shared Function ParentFolderOf(item As PanelItem) As String
        If item Is Nothing OrElse item.IsParent Then Return Nothing
        Return ParentFolderOf(item.FullPath)
    End Function

    Public Shared Function ParentFolderOf(fullPath As String) As String
        If String.IsNullOrWhiteSpace(fullPath) Then Return Nothing
        If WorkingListStore.IsWorkingListPath(fullPath) Then Return Nothing
        Try
            Dim trimmed = fullPath.Trim().TrimEnd("\"c, "/"c)
            If trimmed.Length = 0 Then Return Nothing
            Dim parent = Path.GetDirectoryName(trimmed)
            If String.IsNullOrEmpty(parent) Then Return Nothing
            Return parent
        Catch
            Return Nothing
        End Try
    End Function

    Public Function ToJson() As JsonObject
        Dim arr As New JsonArray()
        For Each p In _paths
            arr.Add(JsonValue.Create(p))
        Next
        Dim o As New JsonObject()
        o("schemaVersion") = JsonValue.Create(SchemaVersion)
        o("name") = JsonValue.Create(Name)
        o("createdUtc") = JsonValue.Create(CreatedUtc.ToString("o", CultureInfo.InvariantCulture))
        o("updatedUtc") = JsonValue.Create(UpdatedUtc.ToString("o", CultureInfo.InvariantCulture))
        o("paths") = arr
        Return o
    End Function

    Public Shared Function FromJson(node As JsonNode, Optional fallbackName As String = Nothing) As WorkingList
        Dim o = TryCast(node, JsonObject)
        If o Is Nothing Then Return Nothing
        Dim rawName = PanelTab.JsonText(o, "name")
        Dim list As New WorkingList(If(String.IsNullOrWhiteSpace(rawName), fallbackName, rawName))
        Dim created As DateTime
        If DateTime.TryParse(PanelTab.JsonText(o, "createdUtc"), CultureInfo.InvariantCulture, DateTimeStyles.RoundtripKind, created) Then
            list.CreatedUtc = created
        End If
        Dim updated As DateTime
        If DateTime.TryParse(PanelTab.JsonText(o, "updatedUtc"), CultureInfo.InvariantCulture, DateTimeStyles.RoundtripKind, updated) Then
            list.UpdatedUtc = updated
        End If
        Dim pathsNode As JsonNode = Nothing
        Dim arr = If(o.TryGetPropertyValue("paths", pathsNode), TryCast(pathsNode, JsonArray), Nothing)
        If arr IsNot Nothing Then
            For Each entry In arr
                Try
                    Dim p = entry?.GetValue(Of String)()
                    If Not String.IsNullOrWhiteSpace(p) Then list.AddPath(p)
                Catch
                End Try
            Next
        End If
        ' Preserve parsed updatedUtc if present after loading paths.
        If DateTime.TryParse(PanelTab.JsonText(o, "updatedUtc"), CultureInfo.InvariantCulture, DateTimeStyles.RoundtripKind, updated) Then
            list.UpdatedUtc = updated
        End If
        Return list
    End Function

    Public Sub SaveToFile(filePath As String)
        If String.IsNullOrWhiteSpace(filePath) Then Throw New ArgumentException("Working list file path is empty.", NameOf(filePath))
        Dim full = Path.GetFullPath(filePath)
        Dim json = ToJson().ToJsonString(New JsonSerializerOptions With {.WriteIndented = True}) & vbLf
        SettingsStore.WriteAtomic(full, New UTF8Encoding(False).GetBytes(json))
        SavedPath = full
    End Sub

    Public Shared Function LoadFromFile(filePath As String) As WorkingList
        If String.IsNullOrWhiteSpace(filePath) Then Return Nothing
        Try
            Dim full = Path.GetFullPath(filePath)
            If Not File.Exists(full) Then Return Nothing
            Dim text = File.ReadAllText(full, Encoding.UTF8)
            Dim node = JsonNode.Parse(text)
            Dim list = FromJson(node, Path.GetFileNameWithoutExtension(full))
            If list IsNot Nothing Then list.SavedPath = full
            Return list
        Catch
            Return Nothing
        End Try
    End Function
End Class

' Manages working list virtual places, in-memory tabs and JSON persistence under <settings>\working-lists\.
Public NotInheritable Class WorkingListStore
    Public Const SchemePrefix As String = "working-list:"
    Public Const FolderName As String = "working-lists"
    Public Const DefaultListName As String = "Working list"
    Public Const FileExtension As String = ".json"

    Private ReadOnly _gate As New Object()
    Private ReadOnly _lists As New Dictionary(Of String, WorkingList)(StringComparer.OrdinalIgnoreCase)

    Public ReadOnly Property SettingsFolder As String
    Public ReadOnly Property ListsFolder As String

    ' Optional active store wired by CommanderWindow so PanelView can read working-list places cleanly.
    Public Shared Property ActiveStore As WorkingListStore

    Public Sub New(settingsFolder As String)
        Me.SettingsFolder = settingsFolder
        Me.ListsFolder = Path.Combine(settingsFolder, FolderName)
    End Sub

    Public Shared Function IsWorkingListPath(path As String) As Boolean
        Return Not String.IsNullOrEmpty(path) AndAlso path.Trim().StartsWith(SchemePrefix, StringComparison.OrdinalIgnoreCase)
    End Function

    Public Shared Function CleanName(rawName As String) As String
        Dim name = If(rawName, "").Trim()
        If name.StartsWith(SchemePrefix, StringComparison.OrdinalIgnoreCase) Then name = name.Substring(SchemePrefix.Length).Trim()
        If name.Length = 0 Then Return DefaultListName
        Return If(name.Length > 64, name.Substring(0, 64).Trim(), name)
    End Function

    Public Shared Function NameOfPlace(placeOrName As String) As String
        Return CleanName(placeOrName)
    End Function

    Public Shared Function PlaceFor(name As String) As String
        Return SchemePrefix & CleanName(name)
    End Function

    Public Shared Function NormalizePlace(place As String) As String
        Return PlaceFor(NameOfPlace(place))
    End Function

    Public Shared Function SafeFileName(name As String) As String
        Dim cleaned = CleanName(name)
        Dim invalid = Path.GetInvalidFileNameChars()
        Dim sb As New StringBuilder(cleaned.Length)
        For Each ch In cleaned
            If invalid.Contains(ch) OrElse ch = ":"c Then
                sb.Append("-"c)
            Else
                sb.Append(ch)
            End If
        Next
        Dim result = sb.ToString().Trim("."c, " "c)
        If result.Length = 0 Then Return "working-list"
        Return If(result.Length > 80, result.Substring(0, 80).Trim("."c, " "c), result)
    End Function

    Public Shared Function FilePathFor(settingsFolder As String, name As String) As String
        Return Path.Combine(settingsFolder, FolderName, SafeFileName(name) & FileExtension)
    End Function

    Public Function FilePathFor(name As String) As String
        Return Path.Combine(ListsFolder, SafeFileName(name) & FileExtension)
    End Function

    Public Shared Function UniqueName(baseName As String, existing As IEnumerable(Of String)) As String
        Dim stem = CleanName(baseName)
        Dim taken As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        If existing IsNot Nothing Then
            For Each n In existing
                taken.Add(CleanName(n))
            Next
        End If
        If Not taken.Contains(stem) Then Return stem
        Dim i = 2
        While taken.Contains(stem & " " & i.ToString(CultureInfo.InvariantCulture))
            i += 1
        End While
        Return stem & " " & i.ToString(CultureInfo.InvariantCulture)
    End Function

    Public Function KnownNames() As List(Of String)
        Dim result As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        SyncLock _gate
            For Each item In _lists.Values
                result.Add(item.Name)
            Next
        End SyncLock
        For Each saved In ListSaved()
            result.Add(saved)
        Next
        Return result.OrderBy(Function(n) n, StringComparer.CurrentCultureIgnoreCase).ToList()
    End Function

    Public Function GetList(placeOrName As String) As WorkingList
        Dim key = NameOfPlace(placeOrName)
        SyncLock _gate
            Dim found As WorkingList = Nothing
            If _lists.TryGetValue(key, found) Then Return found
        End SyncLock
        Return Nothing
    End Function

    ' Returns the in-memory list, or loads it from <settings>\working-lists\ if saved, else creates a new empty list.
    Public Function GetOrCreate(placeOrName As String) As WorkingList
        Dim key = NameOfPlace(placeOrName)
        SyncLock _gate
            Dim existing As WorkingList = Nothing
            If _lists.TryGetValue(key, existing) Then Return existing
        End SyncLock
        Dim loaded = LoadNamed(key)
        If loaded IsNot Nothing Then Return loaded
        Dim created As New WorkingList(key)
        SyncLock _gate
            _lists(key) = created
        End SyncLock
        Return created
    End Function

    ' Registers or replaces an in-memory working list.
    Public Sub Put(list As WorkingList)
        If list Is Nothing Then Return
        SyncLock _gate
            _lists(CleanName(list.Name)) = list
        End SyncLock
    End Sub

    ' Creates a new named working list populated with the given paths and saves it so it survives restarts.
    Public Function CreateFromPaths(paths As IEnumerable(Of String), Optional baseName As String = Nothing, Optional persist As Boolean = True) As WorkingList
        Dim name = UniqueName(If(String.IsNullOrWhiteSpace(baseName), DefaultListName, baseName), KnownNames())
        Dim list As New WorkingList(name)
        list.AddPaths(paths)
        Put(list)
        If persist Then Save(list)
        Return list
    End Function

    ' Saves a working list atomically to <settings>\working-lists\<safe>.json or to customFilePath.
    Public Function Save(list As WorkingList, Optional customFilePath As String = Nothing) As String
        If list Is Nothing Then Throw New ArgumentNullException(NameOf(list))
        Dim target = If(String.IsNullOrWhiteSpace(customFilePath), FilePathFor(list.Name), Path.GetFullPath(customFilePath))
        list.SaveToFile(target)
        Put(list)
        Return target
    End Function

    ' Saves a working list under a new name (renaming its place key if different).
    Public Function SaveAsName(list As WorkingList, newName As String) As String
        If list Is Nothing Then Throw New ArgumentNullException(NameOf(list))
        Dim clean = CleanName(newName)
        Dim copy As New WorkingList(clean)
        copy.AddPaths(list.Paths)
        Dim path = Save(copy)
        Return path
    End Function

    Public Function LoadNamed(name As String) As WorkingList
        Dim path = FilePathFor(name)
        Dim loaded = WorkingList.LoadFromFile(path)
        If loaded Is Nothing Then Return Nothing
        loaded.Name = NameOfPlace(If(String.IsNullOrWhiteSpace(loaded.Name), name, loaded.Name))
        Put(loaded)
        Return loaded
    End Function

    Public Function LoadFrom(filePath As String) As WorkingList
        Dim loaded = WorkingList.LoadFromFile(filePath)
        If loaded Is Nothing Then Return Nothing
        Put(loaded)
        Return loaded
    End Function

    ' Lists names of saved working lists in <settings>\working-lists\, sorted.
    Public Function ListSaved() As List(Of String)
        Dim names As New List(Of String)()
        Try
            If Not Directory.Exists(ListsFolder) Then Return names
            For Each file In Directory.EnumerateFiles(ListsFolder, "*" & FileExtension)
                Dim loaded = WorkingList.LoadFromFile(file)
                If loaded IsNot Nothing Then
                    names.Add(loaded.Name)
                Else
                    names.Add(Path.GetFileNameWithoutExtension(file))
                End If
            Next
        Catch
        End Try
        Return names.Distinct(StringComparer.OrdinalIgnoreCase).OrderBy(Function(n) n, StringComparer.CurrentCultureIgnoreCase).ToList()
    End Function

    Public Function HasSaved() As Boolean
        Try
            Return Directory.Exists(ListsFolder) AndAlso Directory.EnumerateFiles(ListsFolder, "*" & FileExtension).Any()
        Catch
            Return False
        End Try
    End Function

    Public Function DeleteSaved(name As String) As Boolean
        Dim path = FilePathFor(name)
        Try
            If Not File.Exists(path) Then Return False
            File.Delete(path)
            Return True
        Catch
            Return False
        End Try
    End Function

    ' Reads a working list place as a FolderReader.Result (never throws; marks missing items).
    Public Function ReadAsFolder(place As String) As FolderReader.Result
        Dim watch = Stopwatch.StartNew()
        Dim list = GetOrCreate(place)
        Dim items = list.BuildItems()
        watch.Stop()
        Return New FolderReader.Result(list.Place, items, 0, watch.Elapsed)
    End Function
End Class

' Pure helpers to build single-job FileDO RunPlans / commands over cross-folder working list items.
Public Module WorkingListJobs

    Public Function NormalizeSources(paths As IEnumerable(Of String)) As List(Of String)
        Dim result As New List(Of String)()
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        If paths Is Nothing Then Return result
        For Each p In paths
            Dim n = WorkingList.NormalizePath(p)
            If n IsNot Nothing AndAlso seen.Add(n) Then result.Add(n)
        Next
        Return result
    End Function

    Public Function CopyPlan(paths As IEnumerable(Of String), destination As String,
                             Optional keepTree As Boolean = False, Optional baseRoot As String = "") As RunPlan
        Return RunPlanner.Copy(NormalizeSources(paths), destination, keepTree, baseRoot)
    End Function

    Public Function MovePlan(paths As IEnumerable(Of String), destination As String) As RunPlan
        Return RunPlanner.Move(NormalizeSources(paths), destination)
    End Function

    Public Function DeletePlan(paths As IEnumerable(Of String), permanently As Boolean) As RunPlan
        Return RunPlanner.Delete(NormalizeSources(paths), permanently)
    End Function

    Public Function PackPlan(paths As IEnumerable(Of String), zipPath As String, Optional move As Boolean = False) As RunPlan
        Return ArchivePlans.Pack(NormalizeSources(paths), zipPath, move)
    End Function

    Public Function HashCommand(paths As IEnumerable(Of String), listFile As String) As List(Of String)
        Return ToolCommands.Hash(NormalizeSources(paths), listFile)
    End Function

    Public Function SecureCommand(paths As IEnumerable(Of String), listFile As String) As List(Of String)
        Return ToolCommands.Secure(NormalizeSources(paths), listFile)
    End Function
End Module
