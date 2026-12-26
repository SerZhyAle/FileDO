Option Strict On
Option Explicit On
Option Infer On

Imports System.Text.Json.Nodes

' FILEDO-0911: the two-folder comparison as FileDO wrote it (compare --sync-plan). Commander
' scans and compares nothing: it shows the rows and records the direction the person picks.
Public NotInheritable Class SyncRow
    Public Property RelPath As String = ""
    Public Property Result As String = ""
    Public Property Action As String = SyncPlan.Unresolved
    Public Property Problem As String = ""
    ' Nothing = that side has no such file.
    Public Property LeftSize As Long?
    Public Property LeftModified As DateTime?
    Public Property RightSize As Long?
    Public Property RightModified As DateTime?

    ' The directions this row can take; FileDO's apply refuses anything else.
    Public ReadOnly Property Choices As String()
        Get
            Select Case Result
                Case "same" : Return {SyncPlan.Equal, SyncPlan.DeleteLeft, SyncPlan.DeleteRight}
                Case "different" : Return {SyncPlan.Unresolved, SyncPlan.CopyRight, SyncPlan.CopyLeft, SyncPlan.DeleteLeft, SyncPlan.DeleteRight}
                Case "onlyLeft" : Return {SyncPlan.CopyRight, SyncPlan.DeleteLeft, SyncPlan.Unresolved}
                Case "onlyRight" : Return {SyncPlan.CopyLeft, SyncPlan.DeleteRight, SyncPlan.Unresolved}
                Case Else : Return {SyncPlan.Unresolved}
            End Select
        End Get
    End Property

    ' The next direction in Choices, around.
    Public Sub NextChoice()
        Dim all = Choices
        Action = all((Array.IndexOf(all, Action) + 1) Mod all.Length)
    End Sub
End Class

Public Enum SyncFilter
    All
    Differences
    Unresolved
    Deletions
End Enum

Public NotInheritable Class SyncPlan
    Public Const CopyLeft As String = "copy-left"
    Public Const CopyRight As String = "copy-right"
    Public Const DeleteLeft As String = "delete-left"
    Public Const DeleteRight As String = "delete-right"
    Public Const Equal As String = "equal"
    Public Const Unresolved As String = "unresolved"

    Public ReadOnly Property Rows As New List(Of SyncRow)()
    Private _document As JsonObject

    ' Something to copy or delete: a plan of only equal and unchosen rows has nothing to run.
    Public ReadOnly Property HasWork As Boolean
        Get
            Return Rows.Any(Function(r) r.Action <> Equal AndAlso r.Action <> Unresolved)
        End Get
    End Property

    ' FILEDO-0912: the plan as FileDO wrote it, with the direction chosen for each row. Snapshots
    ' are kept as they are, so apply still refuses a folder that changed since the comparison.
    Public Function Chosen() As String
        Dim items = TryCast(_document("items"), JsonArray)
        For i = 0 To Rows.Count - 1
            items(i)("action") = JsonValue.Create(Rows(i).Action)
        Next
        Return _document.ToJsonString()
    End Function

    Public Shared Function Parse(json As String) As SyncPlan
        Dim document = CType(JsonNode.Parse(json), JsonObject)
        If document("schemaVersion").GetValue(Of Integer)() <> 1 OrElse
           document("operation").GetValue(Of String)() <> "sync" Then Throw New IO.InvalidDataException("not a sync plan")
        Dim plan As New SyncPlan()
        plan._document = document
        ' Two empty folders make a plan with no items at all.
        Dim items = TryCast(document("items"), JsonArray)
        If items Is Nothing Then Return plan
        For Each node In items
            Dim row As New SyncRow() With {
                .RelPath = node("relPath").GetValue(Of String)(),
                .Result = node("result").GetValue(Of String)(),
                .Action = node("action").GetValue(Of String)(),
                .Problem = If(node("error")?.GetValue(Of String)(), "")}
            Dim size As Long? = Nothing
            Dim modified As DateTime? = Nothing
            Side(node("source"), size, modified)
            row.LeftSize = size
            row.LeftModified = modified
            Side(node("destination"), size, modified)
            row.RightSize = size
            row.RightModified = modified
            ' A direction this row cannot take is never carried: it starts unchosen.
            If Not row.Choices.Contains(row.Action) Then row.Action = Unresolved
            plan.Rows.Add(row)
        Next
        Return plan
    End Function

    Private Shared Sub Side(node As JsonNode, ByRef size As Long?, ByRef modified As DateTime?)
        size = Nothing
        modified = Nothing
        If node Is Nothing OrElse Not node("exists").GetValue(Of Boolean)() Then Return
        size = node("size").GetValue(Of Long)()
        modified = DateTime.UnixEpoch.AddTicks(node("modTimeUnixNano").GetValue(Of Long)() \ 100).ToLocalTime()
    End Sub

    Public Function Count(action As String) As Integer
        Return Rows.Where(Function(r) r.Action = action).Count()
    End Function

    Public Function Shown(filter As SyncFilter) As List(Of SyncRow)
        Select Case filter
            Case SyncFilter.Differences : Return Rows.Where(Function(r) r.Result <> "same").ToList()
            Case SyncFilter.Unresolved : Return Rows.Where(Function(r) r.Action = Unresolved).ToList()
            Case SyncFilter.Deletions : Return Rows.Where(Function(r) r.Action = DeleteLeft OrElse r.Action = DeleteRight).ToList()
            Case Else : Return Rows.ToList()
        End Select
    End Function

    ' The same folder, or one inside the other: FileDO refuses such a pair.
    Public Shared Function Overlapping(left As String, right As String) As Boolean
        Dim a = IO.Path.GetFullPath(left).TrimEnd("\"c) & "\"
        Dim b = IO.Path.GetFullPath(right).TrimEnd("\"c) & "\"
        Return a.StartsWith(b, StringComparison.OrdinalIgnoreCase) OrElse b.StartsWith(a, StringComparison.OrdinalIgnoreCase)
    End Function

    Public Shared Function ScanArguments(left As String, right As String, quick As Boolean, recurse As Boolean,
                                         planPath As String, stopPath As String) As List(Of String)
        ' --stop-file is a global option: compare --sync-plan takes no other words after the folders.
        Dim args As New List(Of String) From {"--stop-file", stopPath, "compare", left, right, "--sync-plan"}
        If quick Then args.Add("--quick")
        If recurse Then args.Add("--recurse")
        args.AddRange({"--plan-out", planPath, "nohist"})
        Return args
    End Function
End Class
