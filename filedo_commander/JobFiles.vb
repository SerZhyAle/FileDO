Option Strict On
Option Explicit On
Option Infer On

Imports System.Text.Json.Nodes

' The per-file side of a copy or move job (FILEDO-1641): the optional `files` and `filesOmitted` members of
' `progress` (CLI-EVENT-STREAM rule 20). The list keeps the files being copied and a bounded tail of ended ones.
' It is display data only: the job's totals never come from it (rule 20.3). The feed writes it from its own
' thread and the progress window reads snapshots, so both go through the lock.
Public NotInheritable Class JobFileRow
    Public Property Name As String = ""
    Public Property DoneBytes As Long
    ' 0 means unknown.
    Public Property TotalBytes As Long
    ' copying, done, failed or skipped; "" for a word this reader does not know.
    Public Property State As String = ""

    ' -1 when unknown.
    Public ReadOnly Property Percent As Integer
        Get
            If State = "done" Then Return 100
            If TotalBytes <= 0 Then Return -1
            Return CInt(Math.Max(0, Math.Min(100, Math.Floor(DoneBytes * 100.0 / TotalBytes))))
        End Get
    End Property

    Friend Function Copy() As JobFileRow
        Return New JobFileRow() With {.Name = Name, .DoneBytes = DoneBytes, .TotalBytes = TotalBytes, .State = State}
    End Function
End Class

Public NotInheritable Class JobFiles

    Public Const EndedKept As Integer = 200

    Private ReadOnly _gate As New Object()
    ' The files of the last list that had no ending, in the producer's order.
    Private ReadOnly _current As New List(Of JobFileRow)()
    ' The ended files, newest first.
    Private ReadOnly _ended As New LinkedList(Of JobFileRow)()
    Private _trimmed As Long
    Private _omitted As Long
    Private _reported As Boolean

    ' True once any progress event named files or counted omitted ones.
    Public ReadOnly Property Reported As Boolean
        Get
            SyncLock _gate
                Return _reported
            End SyncLock
        End Get
    End Property

    Friend Sub Clear()
        SyncLock _gate
            _current.Clear()
            _ended.Clear()
            _trimmed = 0
            _omitted = 0
            _reported = False
        End SyncLock
    End Sub

    ' Updates the single active file row for an in-process transfer (receiving, sending, copying).
    Friend Sub UpdateCurrent(name As String, doneBytes As Long, totalBytes As Long, state As String)
        If String.IsNullOrEmpty(name) Then Return
        SyncLock _gate
            _reported = True
            _current.Clear()
            _current.Add(New JobFileRow() With {
                .Name = name,
                .DoneBytes = Math.Max(0L, doneBytes),
                .TotalBytes = Math.Max(0L, totalBytes),
                .State = If(state, "")
            })
        End SyncLock
    End Sub

    ' Moves a file into the bounded ended tail for an in-process transfer.
    Friend Sub FinishFile(name As String, totalBytes As Long, state As String)
        If String.IsNullOrEmpty(name) Then Return
        Dim safeTotal = Math.Max(0L, totalBytes)
        SyncLock _gate
            _reported = True
            _current.Clear()
            _ended.AddFirst(New JobFileRow() With {
                .Name = name,
                .DoneBytes = If(String.Equals(state, "done", StringComparison.Ordinal), safeTotal, 0L),
                .TotalBytes = safeTotal,
                .State = If(state, "")
            })
            If _ended.Count > EndedKept Then
                _ended.RemoveLast()
                _trimmed += 1
            End If
        End SyncLock
    End Sub

    ' One progress event's data. An event with neither member says nothing about files and changes nothing.
    Friend Sub Take(data As JsonNode)
        Dim list = TryCast(data("files"), JsonArray)
        Dim omitted = NumberIn(data, "filesOmitted")
        If list Is Nothing AndAlso omitted <= 0 Then Return
        SyncLock _gate
            _reported = True
            _omitted += Math.Max(0L, omitted)
            _current.Clear()
            If list Is Nothing Then Return
            For Each item In list
                Dim entry = TryCast(item, JsonObject)
                If entry Is Nothing Then Continue For
                Dim name = TextIn(entry, "name")
                If name = "" Then Continue For
                Dim state = TextIn(entry, "state")
                If state <> "copying" AndAlso state <> "done" AndAlso state <> "failed" AndAlso state <> "skipped" Then state = ""
                Dim row As New JobFileRow() With {.Name = name, .State = state,
                                                  .DoneBytes = NumberIn(entry, "doneBytes"), .TotalBytes = NumberIn(entry, "totalBytes")}
                If state = "copying" OrElse state = "" Then
                    _current.Add(row)
                Else
                    _ended.AddFirst(row)
                    If _ended.Count > EndedKept Then
                        _ended.RemoveLast()
                        _trimmed += 1
                    End If
                End If
            Next
        End SyncLock
    End Sub

    ' The rows to show: the files being copied, then the ended ones, newest first. An ended job copies nothing.
    Public Function Rows(jobEnded As Boolean) As List(Of JobFileRow)
        SyncLock _gate
            Dim result As New List(Of JobFileRow)()
            If Not jobEnded Then result.AddRange(_current.Select(Function(r) r.Copy()))
            result.AddRange(_ended.Select(Function(r) r.Copy()))
            Return result
        End SyncLock
    End Function

    ' How many files the list leaves out. The producer counts an unnamed file on every event that leaves it out,
    ' so the sum is held to what the job's total leaves unlisted, where the total is known.
    Public Function NotListed(totalItems As Long, listed As Integer) As Long
        SyncLock _gate
            Dim n = _trimmed + _omitted
            If totalItems > 0 Then n = Math.Min(n, Math.Max(0L, totalItems - listed))
            Return n
        End SyncLock
    End Function

    Private Shared Function TextIn(node As JsonNode, name As String) As String
        Dim value = TryCast(node(name), JsonValue)
        Dim text As String = Nothing
        If value IsNot Nothing AndAlso value.TryGetValue(Of String)(text) Then Return If(text, "")
        Return ""
    End Function

    Private Shared Function NumberIn(node As JsonNode, name As String) As Long
        Dim value = TryCast(node(name), JsonValue)
        Dim whole As Long
        If value IsNot Nothing AndAlso value.TryGetValue(Of Long)(whole) Then Return whole
        Return 0
    End Function
End Class
