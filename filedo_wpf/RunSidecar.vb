Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json

' What the History page needs beside a run report (FILEDO-1069): the job page and its non-sensitive form, and the
' number of the run's undo record. Kept as report_<id>.run.json next to the report and swept with it.
Public NotInheritable Class RunSidecarData
    Public Property Version As Integer = 1
    Public Property JobId As String = ""
    Public Property Setup As KeptJobInput = Nothing
    Public Property UndoRunId As Long = 0
    Public Property Undone As Boolean = False
End Class

Public Module RunSidecar

    Public Function PathFor(reportPath As String) As String
        Return Path.ChangeExtension(reportPath, ".run.json")
    End Function

    Public Function Read(reportPath As String) As RunSidecarData
        Try
            Dim file_ = PathFor(reportPath)
            If Not File.Exists(file_) Then Return Nothing
            Dim data = JsonSerializer.Deserialize(Of RunSidecarData)(File.ReadAllText(file_))
            Return If(data IsNot Nothing AndAlso data.Version = 1, data, Nothing)
        Catch ex As Exception
            ShellLog.Write("read a run sidecar", ex)
            Return Nothing
        End Try
    End Function

    Public Sub Change(reportPath As String, edit As Action(Of RunSidecarData))
        If String.IsNullOrEmpty(reportPath) Then Return
        Try
            Dim data = If(Read(reportPath), New RunSidecarData())
            edit(data)
            AtomicJson.Write(PathFor(reportPath), JsonSerializer.Serialize(data))
        Catch ex As Exception
            ShellLog.Write("keep a run sidecar", ex)
        End Try
    End Sub

    ' filedo.exe writes the run's history line, with its undo record, before it exits.
    Public Sub RecordUndo(reportPath As String, shownArgs As IList(Of String), startedAt As DateTime)
        Try
            Dim history = Path.Combine(JobHost.StateDir(), "history.json")
            If Not File.Exists(history) Then Return
            Dim id = FindUndoRunId(File.ReadAllText(history, Encoding.UTF8), shownArgs, startedAt, DateTime.Now)
            If id > 0 Then Change(reportPath, Sub(d) d.UndoRunId = id)
        Catch ex As Exception
            ShellLog.Write("find the run's undo record", ex)
        End Try
    End Sub

    ' The one undoable history line that started inside the run and names every argument of its command; 0 when there
    ' is none or more than one, so that Undo is never offered for another run.
    Public Function FindUndoRunId(historyJson As String, shownArgs As IList(Of String), startedAt As DateTime,
                                  endedAt As DateTime) As Long
        Dim wanted As New List(Of String)()
        Dim i = 0
        While i < shownArgs.Count
            Dim a = If(shownArgs(i), "")
            If a = "--events" OrElse a = "--stop-file" Then
                i += 2
                Continue While
            End If
            If a <> "" AndAlso Not a.Contains("***") Then wanted.Add(a)
            i += 1
        End While
        If wanted.Count = 0 Then Return 0

        Dim found As Long = 0
        Using doc = JsonDocument.Parse(historyJson)
            If doc.RootElement.ValueKind <> JsonValueKind.Array Then Return 0
            For Each entry In doc.RootElement.EnumerateArray()
                Dim undo As JsonElement
                Dim available As JsonElement
                Dim runId As JsonElement
                Dim stamp As JsonElement
                Dim command As JsonElement
                Dim id As Long = 0
                Dim at As DateTimeOffset
                If Not entry.TryGetProperty("undo", undo) OrElse undo.ValueKind <> JsonValueKind.Object Then Continue For
                If Not undo.TryGetProperty("available", available) OrElse available.ValueKind <> JsonValueKind.True Then Continue For
                If Not undo.TryGetProperty("runId", runId) OrElse Not runId.TryGetInt64(id) OrElse id <= 0 Then Continue For
                If Not entry.TryGetProperty("timestamp", stamp) OrElse
                   Not DateTimeOffset.TryParse(stamp.GetString(), CultureInfo.InvariantCulture, DateTimeStyles.None, at) Then Continue For
                If at.LocalDateTime < startedAt.AddSeconds(-1) OrElse at.LocalDateTime > endedAt.AddSeconds(1) Then Continue For
                If Not entry.TryGetProperty("fullCommand", command) Then Continue For
                Dim line = If(command.GetString(), "")
                If Not wanted.All(Function(w) line.IndexOf(w, StringComparison.OrdinalIgnoreCase) >= 0) Then Continue For
                If found <> 0 AndAlso found <> id Then Return 0
                found = id
            Next
        End Using
        Return found
    End Function

    ' One filedo.exe run that leaves no report of its own (the undo list, its preview and the undo itself).
    Friend Function RunCli(ParamArray args As String()) As JsonDocument
        Dim psi As New ProcessStartInfo(CliRunner.LocateCLI(), ArgQuoting.JoinArgs(args)) With {
            .UseShellExecute = False,
            .CreateNoWindow = True,
            .RedirectStandardOutput = True,
            .StandardOutputEncoding = Encoding.UTF8,
            .WorkingDirectory = CliRunner.GetAppDataDir()
        }
        Using p = Process.Start(psi)
            Dim text = p.StandardOutput.ReadToEnd()
            p.WaitForExit()
            Return JsonDocument.Parse(text.Substring(Math.Max(0, text.IndexOf("{"c))))
        End Using
    End Function

End Module
