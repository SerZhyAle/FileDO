Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Security.Cryptography
Imports System.Text
Imports System.Text.Json

' FILEDO-0979: what was started from Commander. A file of this computer only: it is not one of the
' settings, so no export and no copied settings folder carries it to another PC.

Public Enum LaunchKind
    Opened          ' Target: the file; Folder: its working folder
    Program         ' Target, Arguments, Folder, Admin
    CommandLine     ' Arguments: the typed line; Target: what it named; Folder
    UserCommand     ' Target: the command id; Paths, Folder
    ProgramFunction ' Target: the action id; Paths, Folder
End Enum

Public NotInheritable Class LaunchEntry
    Public Property Kind As LaunchKind
    Public Property Name As String = ""
    Public Property Target As String = ""
    Public Property Arguments As String = ""
    Public Property Folder As String = ""
    Public Property Paths As New List(Of String)()
    Public Property Admin As Boolean
    Public Property KeepConsole As Boolean
    Public Property Pinned As Boolean
    Public Property Count As Integer = 1
    Public Property Last As DateTime

    Private Shared ReadOnly ProgramEndings As String() = {".exe", ".com", ".bat", ".cmd", ".ps1", ".vbs", ".js", ".msi", ".lnk", ".scr"}

    Public Function SameStart(other As LaunchEntry) As Boolean
        Return Kind = other.Kind AndAlso
            String.Equals(Target, other.Target, StringComparison.OrdinalIgnoreCase) AndAlso
            String.Equals(Arguments, other.Arguments, StringComparison.Ordinal) AndAlso
            String.Equals(Folder, other.Folder, StringComparison.OrdinalIgnoreCase) AndAlso
            Paths.SequenceEqual(other.Paths, StringComparer.OrdinalIgnoreCase) AndAlso
            KeepConsole = other.KeepConsole
    End Function

    ' False for a document: what "programs only" leaves out.
    Public ReadOnly Property IsProgram As Boolean
        Get
            If Kind = LaunchKind.Opened Then Return ProgramEndings.Contains(Path.GetExtension(Target).ToLowerInvariant())
            If Kind <> LaunchKind.CommandLine OrElse Not Path.IsPathRooted(Target) Then Return True
            Dim ending = Path.GetExtension(Target).ToLowerInvariant()
            Return ending.Length = 0 OrElse ProgramEndings.Contains(ending)
        End Get
    End Property
End Class

Public NotInheritable Class LaunchHistory
    Public Const OffSetting As String = "launches.off"
    Public Const KeptSetting As String = "launches.kept"
    Public Const DefaultKept As Integer = 200
    Public Const MenuShown As Integer = 15

    Private ReadOnly _file As String

    Public Sub New(file As String)
        _file = file
    End Sub

    Public ReadOnly Property FilePath As String
        Get
            Return _file
        End Get
    End Property

    ' One list per settings folder under this user's local data. A settings folder inside TEMP (the
    ' self-test's) keeps its list beside itself and leaves nothing behind.
    Public Shared Function FileFor(settingsFolder As String) As String
        Dim full = Path.GetFullPath(settingsFolder).TrimEnd("\"c)
        If full.StartsWith(Path.GetTempPath(), StringComparison.OrdinalIgnoreCase) Then Return Path.Combine(full, "launches.local")
        Dim key = Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes(full.ToUpperInvariant()))).Substring(0, 16)
        Return Path.Combine(CommanderAppData.CommanderRoot(), "launches-" & key & ".json")
    End Function

    ' Read each time: a second Commander window writes the same file. A broken file reads as empty.
    Public Function Entries() As List(Of LaunchEntry)
        Try
            If Not IO.File.Exists(_file) Then Return New List(Of LaunchEntry)()
            Dim read = JsonSerializer.Deserialize(Of List(Of LaunchEntry))(IO.File.ReadAllBytes(_file))
            Return If(read Is Nothing, New List(Of LaunchEntry)(),
                      read.Where(Function(e) e IsNot Nothing AndAlso e.Target IsNot Nothing AndAlso e.Paths IsNot Nothing).ToList())
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse TypeOf ex Is JsonException
            Return New List(Of LaunchEntry)()
        End Try
    End Function

    Private Sub Write(list As List(Of LaunchEntry))
        Try
            Directory.CreateDirectory(Path.GetDirectoryName(_file))
            SettingsStore.WriteAtomic(_file, JsonSerializer.SerializeToUtf8Bytes(list))
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            CommanderAppData.LogSaveFailure("LaunchHistory", _file, ex)
        End Try
    End Sub

    ' The same start is one entry: newest first, its pin kept, its number of starts one more.
    ' A line or parameters with a password are never kept, by the rule of the bar buttons.
    Public Function Add(entry As LaunchEntry, kept As Integer) As Boolean
        Dim program = If(entry.Kind = LaunchKind.CommandLine, entry.Target, If(entry.Kind = LaunchKind.Program, entry.Target, Nothing))
        If BarSecrets.HasPassword(entry.Arguments, program) Then Return False
        Dim list = Entries()
        Dim old = list.FirstOrDefault(Function(e) e.SameStart(entry))
        If old IsNot Nothing Then
            entry.Pinned = old.Pinned
            entry.Count = old.Count + 1
            list.Remove(old)
        End If
        entry.Last = DateTime.Now
        list.Insert(0, entry)
        Dim unpinned = 0
        list.RemoveAll(Function(e)
                           If e.Pinned Then Return False
                           unpinned += 1
                           Return unpinned > kept
                       End Function)
        Write(list)
        Return True
    End Function

    Public Sub Remove(entry As LaunchEntry)
        Dim list = Entries()
        list.RemoveAll(Function(e) e.SameStart(entry))
        Write(list)
    End Sub

    Public Sub SetPinned(entry As LaunchEntry, pinned As Boolean)
        Dim list = Entries()
        For Each e In list.Where(Function(x) x.SameStart(entry))
            e.Pinned = pinned
        Next
        Write(list)
    End Sub

    Public Sub Clear()
        Try
            IO.File.Delete(_file)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Write(New List(Of LaunchEntry)())
        End Try
    End Sub
End Class
