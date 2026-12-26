Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes

' FILEDO-1286: a finished copy takes the mark off every source it copied, as Total Commander does; a skipped or
' failed one keeps it. A move needs nothing here: what moved leaves the panel, what stayed keeps its mark.
' Whenever the answer does not say which item was left behind, every mark stays.
Partial Public NotInheritable Class CommanderWindow

    ' Counts of items left behind that neither the clash list nor the failed list names.
    Private Shared ReadOnly UnnamedLeftovers As String() = {"itemsRefused", "skippedOlderFiles", "skippedTieFiles"}

    ' The sources whose mark goes. held: the items the person's own clash decisions leave behind. several: the
    ' job may run more than one copy step, and then its card names the lists of the last step only.
    Friend Shared Function CopiedSources(record As RunRecord, sources As IEnumerable(Of String), numbers As JsonNode,
                                         Optional held As IEnumerable(Of String) = Nothing,
                                         Optional several As Boolean = False) As HashSet(Of String)
        Dim cleared As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        If record Is Nothing OrElse sources Is Nothing OrElse record.Kind <> RunKind.Copy Then Return cleared
        Dim clean = record.State = "done" AndAlso record.ExitCode.GetValueOrDefault(-1) = 0
        If Not clean AndAlso (record.State <> "failed" OrElse several) Then Return cleared
        Dim clashes = ClashPlanner.ReadList(record.ClashList)
        Dim failed = ClashPlanner.ReadList(record.FailedList)
        If Not clean AndAlso clashes.Count = 0 AndAlso failed.Count = 0 Then Return cleared
        If UnnamedLeftovers.Any(Function(n) CountOf(numbers, n) > 0) Then Return cleared
        If clashes.Count = 0 AndAlso CountOf(numbers, "keptFiles") > 0 Then Return cleared
        Dim left = clashes.Concat(failed).Concat(If(held, Enumerable.Empty(Of String)())).ToList()
        ' A folder keeps its mark when anything inside it was left behind.
        Dim holding As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each path_ In left
            Dim p = path_.TrimEnd("\"c, "/"c)
            While Not String.IsNullOrEmpty(p) AndAlso holding.Add(p)
                p = If(Path.GetDirectoryName(p), "").TrimEnd("\"c, "/"c)
            End While
        Next
        For Each s In sources
            If Not holding.Contains(s.TrimEnd("\"c, "/"c)) Then cleared.Add(s)
        Next
        Return cleared
    End Function

    Private Shared Function CountOf(numbers As JsonNode, name As String) As Long
        Try
            Dim v = numbers?(name)
            Return If(v Is Nothing, 0L, CLng(v.GetValue(Of Double)()))
        Catch
            Return 0
        End Try
    End Function

    ' The numbers of the last "result" event, or Nothing.
    Private Shared Function ResultNumbers(eventsFile As String) As JsonNode
        Dim found As JsonNode = Nothing
        Try
            If String.IsNullOrEmpty(eventsFile) OrElse Not File.Exists(eventsFile) Then Return Nothing
            Using stream As New FileStream(eventsFile, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Using reader As New StreamReader(stream)
                    Dim line = reader.ReadLine()
                    While line IsNot Nothing
                        If line.Contains("""result""") Then
                            Try
                                Dim node = JsonNode.Parse(line)
                                If String.Equals(CStr(node?("kind")), "result", StringComparison.Ordinal) Then found = node("data")?("numbers")
                            Catch
                            End Try
                        End If
                        line = reader.ReadLine()
                    End While
                End Using
            End Using
        Catch
        End Try
        Return found
    End Function

    ' Both panels, before they are read again: the reread keeps the marks that are left.
    Private Sub ClearCopiedMarks(record As RunRecord, sources As IEnumerable(Of String), eventsFile As String,
                                 Optional held As IEnumerable(Of String) = Nothing, Optional several As Boolean = False)
        If record.Kind <> RunKind.Copy Then Return
        Dim cleared = CopiedSources(record, sources, ResultNumbers(eventsFile), held, several)
        If cleared.Count = 0 Then Return
        For Each host In {LeftHost, RightHost}
            Dim folder = host.View.Folder
            Dim copied As Func(Of PanelItem, Boolean) =
                Function(i) i.Marked AndAlso cleared.Contains(If(Not String.IsNullOrEmpty(i.FullPath), i.FullPath, Path.Combine(If(folder, ""), i.Name)))
            ' An untouched panel keeps its "restore the last marks".
            If host.View.List.Items.Any(copied) Then host.View.List.SetMarks(copied, False)
        Next
    End Sub
End Class
