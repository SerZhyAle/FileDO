Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes

' FILEDO-1615, FILEDO-1713: a copy or move releases the marks of its sources as soon as it starts, so they need no
' unmarking by hand. FILEDO-1286: when it ends, a skipped or failed source gets its mark back (a moved item leaves
' the panel on reread). Whenever the answer does not say which item was left behind, every released mark comes back.
Partial Public NotInheritable Class CommanderWindow

    ' Counts of items left behind that neither the clash list nor the failed list names.
    Private Shared ReadOnly UnnamedLeftovers As String() = {"itemsRefused", "skippedOlderFiles", "skippedTieFiles"}

    ' The sources whose mark stays off. held: the items the person's own clash decisions leave behind. several: the
    ' job may run more than one copy or move step, and then its card names the lists of the last step only.
    Friend Shared Function CopiedSources(record As RunRecord, sources As IEnumerable(Of String), numbers As JsonNode,
                                         Optional held As IEnumerable(Of String) = Nothing,
                                         Optional several As Boolean = False) As HashSet(Of String)
        Dim cleared As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        If record Is Nothing OrElse sources Is Nothing OrElse (record.Kind <> RunKind.Copy AndAlso record.Kind <> RunKind.Move) Then Return cleared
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

    ' Takes the mark off every marked source in both panels; returns the paths that had one.
    Friend Function ReleaseSourceMarks(sources As IEnumerable(Of String)) As List(Of String)
        Return SetSourceMarks(sources, False)
    End Function

    ' A copy or move ended: what it did not finish is marked again, before the panels are read again.
    Private Sub SettleSourceMarks(record As RunRecord, released As List(Of String), eventsFile As String,
                                  Optional held As IEnumerable(Of String) = Nothing, Optional several As Boolean = False)
        If released Is Nothing OrElse released.Count = 0 Then Return
        Dim copied = CopiedSources(record, released, ResultNumbers(eventsFile), held, several)
        SetSourceMarks(released.Where(Function(s) Not copied.Contains(s)), True)
    End Sub

    Private Function SetSourceMarks(sources As IEnumerable(Of String), value As Boolean) As List(Of String)
        Dim wanted As New HashSet(Of String)(sources, StringComparer.OrdinalIgnoreCase)
        Dim changed As New List(Of String)()
        If wanted.Count = 0 Then Return changed
        For Each host In {LeftHost, RightHost}
            Dim folder = host.View.Folder
            Dim pathOf As Func(Of PanelItem, String) =
                Function(i) If(Not String.IsNullOrEmpty(i.FullPath), i.FullPath, Path.Combine(If(folder, ""), i.Name))
            Dim due As Func(Of PanelItem, Boolean) =
                Function(i) Not i.IsParent AndAlso i.Marked <> value AndAlso wanted.Contains(pathOf(i))
            Dim found = host.View.List.Items.Where(due).Select(pathOf).ToList()
            ' An untouched panel keeps its "restore the last marks".
            If found.Count = 0 Then Continue For
            host.View.List.SetMarks(due, value)
            changed.AddRange(found)
        Next
        Return changed
    End Function
End Class
