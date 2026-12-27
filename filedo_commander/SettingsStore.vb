Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Nodes

' Commander's settings: readable JSON files in one settings folder (FILEDO-0399).
'
'   commander.json        what every device shares (a program folder on a synced drive carries it)
'   pc-<COMPUTERNAME>.json  what belongs to this PC only (window positions, found program copies)
'
' The folder is FILEDO_COMMANDER_SETTINGS when set, else "settings" beside the program when that
' folder can be written, else %LOCALAPPDATA%\FileDO\Commander\settings. Every write goes to a
' temporary file in the same folder, is flushed to the disk, then replaces the target in one move,
' so a sync client never sees half a file. Language and light/dark are not stored here: both
' windows follow FileDO's one value (SharedPrefs).
Public NotInheritable Class SettingsStore

    Public Const FolderVariable As String = "FILEDO_COMMANDER_SETTINGS"
    Public Const SharedFileName As String = "commander.json"
    Public Const SchemaVersion As Integer = 1
    Private Const TempMarker As String = ".writing-"

    Public ReadOnly Property Folder As String
    Public ReadOnly Property PcName As String
    Public ReadOnly Property SharedPart As SettingsFile
    Public ReadOnly Property PcPart As SettingsFile

    Public Sub New(folder As String, Optional pcName As String = Nothing)
        Me.Folder = folder
        Me.PcName = SafePcName(If(pcName, Environment.MachineName))
        SharedPart = New SettingsFile(Path.Combine(folder, SharedFileName), "shared")
        PcPart = New SettingsFile(Path.Combine(folder, "pc-" & Me.PcName & ".json"), "pc")
    End Sub

    Public Shared Function OpenDefault() As SettingsStore
        Return New SettingsStore(ResolveFolder(AppContext.BaseDirectory))
    End Function

    Public Shared Function ResolveFolder(programDir As String) As String
        Dim chosen = Environment.GetEnvironmentVariable(FolderVariable)
        If Not String.IsNullOrWhiteSpace(chosen) Then Return Path.GetFullPath(chosen.Trim())
        ' FILEDO-0470: a folder the user moved the settings to (Settings - Settings file), per PC.
        Dim moved = CommanderPlace.ChosenFolder()
        If moved IsNot Nothing AndAlso CanWriteIn(moved) Then Return moved
        Return DefaultFolder(programDir)
    End Function

    ' The default place: "settings" beside the program when it can be written, else the per-user folder.
    Public Shared Function DefaultFolder(programDir As String) As String
        Dim besideProgram = Path.Combine(programDir, "settings")
        If CanWriteIn(besideProgram) Then Return besideProgram
        Return Path.Combine(CommanderAppData.CommanderRoot(), "settings")
    End Function

    Private Shared Function CanWriteIn(folder As String) As Boolean
        Try
            Directory.CreateDirectory(folder)
            Dim probe = Path.Combine(folder, TempMarker & Guid.NewGuid().ToString("N"))
            File.WriteAllBytes(probe, Array.Empty(Of Byte)())
            File.Delete(probe)
            Return True
        Catch
            Return False
        End Try
    End Function

    ' A computer name as a file name: letters, digits, "-" and "_" only.
    Public Shared Function SafePcName(name As String) As String
        Dim sb As New StringBuilder()
        For Each ch In If(name, "")
            If Char.IsLetterOrDigit(ch) OrElse ch = "-"c OrElse ch = "_"c Then sb.Append(ch)
        Next
        Return If(sb.Length = 0, "this-pc", sb.ToString())
    End Function

    ' True when a temporary file of an atomic write is left in the folder (a crash between write and move).
    Public Function HasLeftoverWrites() As Boolean
        If Not Directory.Exists(Folder) Then Return False
        Return Directory.EnumerateFiles(Folder, "*" & TempMarker & "*").Any()
    End Function

    ' One JSON file of the store: a flat object of named values, loaded on first use.
    Public NotInheritable Class SettingsFile
        Public ReadOnly Property FilePath As String
        Public ReadOnly Property Scope As String
        Private _root As JsonObject

        Friend Sub New(filePath As String, scope As String)
            Me.FilePath = filePath
            Me.Scope = scope
        End Sub

        Private ReadOnly Property Root As JsonObject
            Get
                If _root Is Nothing Then _root = Load()
                Return _root
            End Get
        End Property

        Private Function Load() As JsonObject
            Try
                If File.Exists(FilePath) Then
                    Dim node = JsonNode.Parse(File.ReadAllText(FilePath, Encoding.UTF8))
                    Dim obj = TryCast(node, JsonObject)
                    If obj IsNot Nothing Then Return obj
                End If
            Catch
                ' An unreadable file reads as empty; the next save rewrites it whole.
            End Try
            Return New JsonObject()
        End Function

        ' Drops what is in memory, so the next read comes from the disk.
        Public Sub Reload()
            _root = Nothing
        End Sub

        Public Function GetString(name As String, Optional fallback As String = Nothing) As String
            Dim node As JsonNode = Nothing
            If Not Root.TryGetPropertyValue(name, node) OrElse node Is Nothing Then Return fallback
            Try
                Return node.GetValue(Of String)()
            Catch
                Return fallback
            End Try
        End Function

        Public Function GetNumber(name As String, fallback As Double) As Double
            Dim node As JsonNode = Nothing
            If Not Root.TryGetPropertyValue(name, node) OrElse node Is Nothing Then Return fallback
            Try
                Return node.GetValue(Of Double)()
            Catch
                Return fallback
            End Try
        End Function

        ' A nested value (object or array) as a copy, or Nothing (FILEDO-0401: panels, hotlist).
        Public Function GetNode(name As String) As JsonNode
            Dim node As JsonNode = Nothing
            If Not Root.TryGetPropertyValue(name, node) OrElse node Is Nothing Then Return Nothing
            Return node.DeepClone()
        End Function

        Public Sub SetNode(name As String, value As JsonNode)
            Root(name) = If(value Is Nothing, Nothing, If(value.Parent Is Nothing, value, value.DeepClone()))
        End Sub

        ' True when the key exists in the JSON object (even when its value is JSON null).
        Friend Function HasKey(name As String) As Boolean
            Return Root.ContainsKey(name)
        End Function

        ' Deletes the key from the JSON object so an undone setting is absent rather than null.
        Friend Sub Remove(name As String)
            Root.Remove(name)
        End Sub

        ' Snapshot of the keys currently present in the JSON object.
        Friend Function Keys() As List(Of String)
            Return Root.Select(Function(kv) kv.Key).ToList()
        End Function

        Public Function GetFlag(name As String, fallback As Boolean) As Boolean
            Dim node As JsonNode = Nothing
            If Not Root.TryGetPropertyValue(name, node) OrElse node Is Nothing Then Return fallback
            Try
                Return node.GetValue(Of Boolean)()
            Catch
                Return fallback
            End Try
        End Function

        Public Sub SetFlag(name As String, value As Boolean)
            Root(name) = JsonValue.Create(value)
        End Sub

        Public Sub SetString(name As String, value As String)
            Root(name) = If(value Is Nothing, Nothing, JsonValue.Create(value))
        End Sub

        Public Sub SetNumber(name As String, value As Double)
            Root(name) = JsonValue.Create(value)
        End Sub

        ' Writes the whole file atomically: temp file in the same folder, flushed, then moved over the target.
        Public Sub Save()
            Root("schemaVersion") = JsonValue.Create(SchemaVersion)
            Root("scope") = JsonValue.Create(Scope)
            Dim bytes = Encoding.UTF8.GetBytes(Root.ToJsonString(New JsonSerializerOptions With {.WriteIndented = True}) & vbLf)
            WriteAtomic(FilePath, bytes)
        End Sub
    End Class

    ' A file of the settings folder, written whole or not at all: a temporary file in the same folder,
    ' flushed to the disk, then moved over the target.
    Friend Shared Sub WriteAtomic(filePath As String, bytes As Byte())
        Dim folder = Path.GetDirectoryName(filePath)
        Directory.CreateDirectory(folder)
        Dim temp = Path.Combine(folder, Path.GetFileName(filePath) & TempMarker & Guid.NewGuid().ToString("N"))
        Try
            Using fs As New FileStream(temp, FileMode.CreateNew, FileAccess.Write, FileShare.None)
                fs.Write(bytes, 0, bytes.Length)
                fs.Flush(True)
            End Using
            ReplaceFile(temp, filePath)
        Finally
            If File.Exists(temp) Then
                Try
                    File.Delete(temp)
                Catch
                End Try
            End If
        End Try
    End Sub

    ' A virus scanner, the indexer or a sync client may hold a just written target open without delete
    ' sharing for a moment, and the move over it is then refused (FILEDO-1364). The move is repeated for
    ' about 1.3 s so the write is not lost; a read-only target is the user's choice and fails at once.
    Private Shared Sub ReplaceFile(temp As String, target As String)
        Dim pause = 20
        Do
            Try
                File.Move(temp, target, True)
                Return
            Catch ex As Exception When pause <= 640 AndAlso
                    (TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException) AndAlso
                    Not (File.Exists(target) AndAlso (File.GetAttributes(target) And FileAttributes.ReadOnly) <> 0)
                Threading.Thread.Sleep(pause)
                pause *= 2
            End Try
        Loop
    End Sub

End Class
