Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json

' Named job setups (FILEDO-1069): a job page's non-sensitive form, kept under a name. KeptJobInput never holds a
' credential, a typed confirmation word or a delete disposition, so a setup cannot hold one either.
Public NotInheritable Class SavedSetup
    Public Property Name As String = ""
    Public Property Input As KeptJobInput = Nothing
End Class

Friend Module SavedSetupStore

    Private NotInheritable Class SetupFile
        Public Property Version As Integer = 1
        Public Property Jobs As Dictionary(Of String, List(Of SavedSetup)) = New Dictionary(Of String, List(Of SavedSetup))()
    End Class

    ' The self-test points the store at a scratch file.
    Friend Property PathOverride As String = Nothing

    Friend ReadOnly Property FilePath As String
        Get
            If Not String.IsNullOrEmpty(PathOverride) Then Return PathOverride
            Return Path.Combine(CliRunner.GetAppDataDir(), "saved-setups.json")
        End Get
    End Property

    ' A missing file is empty. A file that cannot be read, or a newer one, throws: it is never written over.
    Private Function ReadAll() As SetupFile
        If Not File.Exists(FilePath) Then Return New SetupFile()
        Dim data = JsonSerializer.Deserialize(Of SetupFile)(File.ReadAllText(FilePath))
        If data Is Nothing OrElse data.Jobs Is Nothing OrElse data.Version <> 1 Then Throw New InvalidDataException(FilePath)
        Return data
    End Function

    Friend Function Load(jobId As String) As List(Of SavedSetup)
        Dim found As List(Of SavedSetup) = Nothing
        If Not ReadAll().Jobs.TryGetValue(jobId, found) OrElse found Is Nothing Then Return New List(Of SavedSetup)()
        Return found.Where(Function(s) s IsNot Nothing AndAlso s.Input IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(s.Name)).ToList()
    End Function

    Friend Sub Save(jobId As String, name As String, input As KeptJobInput)
        Dim kept = Clone(input)
        ' A consent is given again each time, never remembered.
        kept.BackupRootConsent = False
        Change(jobId, Sub(list)
                          Dim item As New SavedSetup With {.Name = name, .Input = kept}
                          Dim at = list.FindIndex(Function(s) SameName(s.Name, name))
                          If at >= 0 Then list(at) = item Else list.Add(item)
                      End Sub)
    End Sub

    Friend Sub Rename(jobId As String, oldName As String, newName As String)
        Change(jobId, Sub(list)
                          Dim item = list.Find(Function(s) SameName(s.Name, oldName))
                          If item IsNot Nothing Then item.Name = newName
                      End Sub)
    End Sub

    Friend Sub Delete(jobId As String, name As String)
        Change(jobId, Sub(list) list.RemoveAll(Function(s) SameName(s.Name, name)))
    End Sub

    Friend Function SameName(a As String, b As String) As Boolean
        Return String.Equals(a, b, StringComparison.CurrentCultureIgnoreCase)
    End Function

    Friend Function Clone(input As KeptJobInput) As KeptJobInput
        Return JsonSerializer.Deserialize(Of KeptJobInput)(JsonSerializer.Serialize(input))
    End Function

    Private Sub Change(jobId As String, edit As Action(Of List(Of SavedSetup)))
        Dim data = ReadAll()
        Dim list As List(Of SavedSetup) = Nothing
        If Not data.Jobs.TryGetValue(jobId, list) OrElse list Is Nothing Then
            list = New List(Of SavedSetup)()
            data.Jobs(jobId) = list
        End If
        edit(list)
        AtomicJson.Write(FilePath, JsonSerializer.Serialize(data, New JsonSerializerOptions With {.WriteIndented = True}))
    End Sub

End Module

Friend Module AtomicJson

    Friend Sub Write(target As String, text As String)
        Directory.CreateDirectory(Path.GetDirectoryName(target))
        Dim tmp = target & "." & Guid.NewGuid().ToString("N") & ".tmp"
        Try
            File.WriteAllText(tmp, text)
            File.Move(tmp, target, True)
        Finally
            If File.Exists(tmp) Then File.Delete(tmp)
        End Try
    End Sub

End Module
