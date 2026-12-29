Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports Sza.AtomicFile

' FILEDO-0717 (M4 P11): Saved search presets persisted as readable JSON in Commander's settings folder.
Public NotInheritable Class SavedSearchEntry
    Public Property Name As String = ""
    Public Property Query As New SearchQuery()
End Class

Public NotInheritable Class SavedSearchStore

    Friend Const FileName As String = "saved-searches.json"

    Public Shared Function DefaultFilePath() As String
        Dim dir = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), "FileDO", "Commander")
        Return Path.Combine(dir, FileName)
    End Function

    Private ReadOnly _filePath As String

    Public Sub New(Optional filePath As String = Nothing)
        _filePath = If(String.IsNullOrWhiteSpace(filePath), DefaultFilePath(), filePath)
    End Sub

    Public ReadOnly Property FilePath As String
        Get
            Return _filePath
        End Get
    End Property

    Public Function LoadAll() As List(Of SavedSearchEntry)
        If Not File.Exists(_filePath) Then Return New List(Of SavedSearchEntry)()
        Try
            Dim json = File.ReadAllText(_filePath, Encoding.UTF8)
            If String.IsNullOrWhiteSpace(json) Then Return New List(Of SavedSearchEntry)()
            Dim list = JsonSerializer.Deserialize(Of List(Of SavedSearchEntry))(json)
            If list Is Nothing Then Return New List(Of SavedSearchEntry)()
            Return list.Where(Function(e) e IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(e.Name) AndAlso e.Query IsNot Nothing).ToList()
        Catch
            Return New List(Of SavedSearchEntry)()
        End Try
    End Function

    Public Function GetByName(name As String) As SavedSearchEntry
        If String.IsNullOrWhiteSpace(name) Then Return Nothing
        Return LoadAll().FirstOrDefault(Function(e) String.Equals(e.Name, name.Trim(), StringComparison.OrdinalIgnoreCase))
    End Function

    Public Sub Save(name As String, query As SearchQuery)
        If String.IsNullOrWhiteSpace(name) OrElse query Is Nothing Then Return
        Dim cleanName = name.Trim()
        Dim all = LoadAll()
        Dim idx = all.FindIndex(Function(e) String.Equals(e.Name, cleanName, StringComparison.OrdinalIgnoreCase))
        Dim entry As New SavedSearchEntry With {.Name = cleanName, .Query = query}
        If idx >= 0 Then
            all(idx) = entry
        Else
            all.Add(entry)
        End If
        WriteAll(all)
    End Sub

    Public Function Delete(name As String) As Boolean
        If String.IsNullOrWhiteSpace(name) Then Return False
        Dim cleanName = name.Trim()
        Dim all = LoadAll()
        Dim removed = all.RemoveAll(Function(e) String.Equals(e.Name, cleanName, StringComparison.OrdinalIgnoreCase)) > 0
        If removed Then WriteAll(all)
        Return removed
    End Function

    Public Sub Clear()
        If LoadAll().Count > 0 Then WriteAll(New List(Of SavedSearchEntry)())
    End Sub

    Private Sub WriteAll(entries As List(Of SavedSearchEntry))
        Dim dir = Path.GetDirectoryName(_filePath)
        If Not String.IsNullOrEmpty(dir) Then Directory.CreateDirectory(dir)
        Dim opts As New JsonSerializerOptions With {.WriteIndented = True}
        Dim json = JsonSerializer.Serialize(entries, opts) & vbLf
        Try
            AtomicFile.Replace(_filePath,
                Sub(stream)
                    Using writer As New StreamWriter(stream, Encoding.UTF8, 1024, leaveOpen:=True)
                        writer.Write(json)
                    End Using
                End Sub)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            CommanderAppData.LogSaveFailure("SavedSearches", _filePath, ex)
            Throw
        End Try
    End Sub

End Class
