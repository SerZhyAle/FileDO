Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes

' FILEDO-0703: the reviewed duplicate search. FileDO scans and writes a preview plan
' (cd <folders> --plan-out); the person picks the copy to keep in every group; the rewritten
' plan goes back to FileDO (cd from plan .. --require-unchanged) as one undoable job.
Public Class DuplicateMember
    Public Property Path As String = ""
    Public Property Size As Long
    Public Property ModTimeUnixNano As Long
    Friend Snapshot As JsonObject

    Public ReadOnly Property Modified As DateTime
        Get
            Return DateTime.UnixEpoch.AddTicks(ModTimeUnixNano \ 100).ToLocalTime()
        End Get
    End Property
End Class

Public Class DuplicateGroup
    Public ReadOnly Property Members As New List(Of DuplicateMember)()
    ' The member that stays; -1 until the person or a rule has chosen one.
    Public Property Keep As Integer = -1
End Class

Public Class DuplicatePlan
    Private _document As JsonObject

    Public ReadOnly Property Groups As New List(Of DuplicateGroup)()
    Public Property Unreadable As Integer

    Public Shared Function Parse(json As String) As DuplicatePlan
        Dim plan As New DuplicatePlan() With {._document = CType(JsonNode.Parse(json), JsonObject)}
        If plan._document("schemaVersion").GetValue(Of Integer)() <> 1 Then Throw New InvalidDataException("plan schema")
        plan.Unreadable = plan._document("unreadable").GetValue(Of Integer)()
        For Each node In CType(plan._document("groups"), JsonArray)
            Dim group As New DuplicateGroup()
            Dim files = New List(Of JsonNode) From {node("keeper")}
            files.AddRange(CType(node("victims"), JsonArray))
            For Each file In files
                Dim snapshot = CType(file, JsonObject)
                group.Members.Add(New DuplicateMember() With {
                    .Path = snapshot("path").GetValue(Of String)(),
                    .Size = snapshot("size").GetValue(Of Long)(),
                    .ModTimeUnixNano = snapshot("modTimeUnixNano").GetValue(Of Long)(),
                    .Snapshot = snapshot})
            Next
            plan.Groups.Add(group)
        Next
        Return plan
    End Function

    ' Newest or oldest by modification time; equal times go to the first path by name.
    Public Sub KeepByDate(newest As Boolean)
        For Each group In Groups
            group.Keep = BestByDate(group, Enumerable.Range(0, group.Members.Count), newest)
        Next
    End Sub

    ' The copy under the folder, the newest one when there are several. A group with no copy
    ' there keeps the choice it had. Answers how many groups had a copy under the folder.
    Public Function KeepByLocation(folder As String) As Integer
        If String.IsNullOrWhiteSpace(folder) Then Return 0
        Dim prefix = folder.Trim().TrimEnd("\"c, "/"c) & "\"
        Dim matched = 0
        For Each group In Groups
            Dim under = Enumerable.Range(0, group.Members.Count).
                Where(Function(i) group.Members(i).Path.StartsWith(prefix, StringComparison.OrdinalIgnoreCase)).ToList()
            If under.Count = 0 Then Continue For
            group.Keep = BestByDate(group, under, True)
            matched += 1
        Next
        Return matched
    End Function

    Private Shared Function BestByDate(group As DuplicateGroup, indexes As IEnumerable(Of Integer), newest As Boolean) As Integer
        Dim sign = If(newest, -1L, 1L)
        Return indexes.OrderBy(Function(i) sign * group.Members(i).ModTimeUnixNano).
            ThenBy(Function(i) group.Members(i).Path, StringComparer.OrdinalIgnoreCase).First()
    End Function

    ' True only for a complete scan where every group has its kept copy.
    Public ReadOnly Property CanApply As Boolean
        Get
            Return Unreadable = 0 AndAlso Groups.Count > 0 AndAlso
                   Groups.All(Function(g) g.Keep >= 0 AndAlso g.Keep < g.Members.Count)
        End Get
    End Property

    Public ReadOnly Property RemovalCount As Integer
        Get
            Return Groups.Sum(Function(g) g.Members.Count - 1)
        End Get
    End Property

    ' The first file that is no longer what the scan saw, or Nothing. An early, friendly
    ' answer: FileDO verifies the whole plan again before it removes anything.
    Public Function FirstStale() As String
        For Each member In Groups.SelectMany(Function(g) g.Members)
            Dim info As New FileInfo(member.Path)
            If Not info.Exists OrElse info.Length <> member.Size OrElse
               (info.LastWriteTimeUtc.Ticks - DateTime.UnixEpoch.Ticks) * 100 <> member.ModTimeUnixNano Then Return member.Path
        Next
        Return Nothing
    End Function

    Public Function ReviewedJson() As String
        If Not CanApply Then Throw New InvalidOperationException("the review is not complete")
        Dim document = CType(_document.DeepClone(), JsonObject)
        Dim groups As New JsonArray()
        For Each group In Me.Groups
            Dim victims As New JsonArray()
            For i = 0 To group.Members.Count - 1
                If i <> group.Keep Then victims.Add(group.Members(i).Snapshot.DeepClone())
            Next
            groups.Add(New JsonObject() From {
                {"size", JsonValue.Create(group.Members(group.Keep).Size)},
                {"keeper", group.Members(group.Keep).Snapshot.DeepClone()},
                {"victims", victims}})
        Next
        document("groups") = groups
        document("ruleDescription") = "the copy chosen in FileDO Commander stays"
        Return document.ToJsonString()
    End Function

    Public Shared Function ScanArguments(folders As IEnumerable(Of String), planPath As String, stopPath As String) As List(Of String)
        Dim args As New List(Of String) From {"cd"}
        args.AddRange(folders)
        args.AddRange({"--plan-out", planPath, "--stop-file", stopPath, "nohist"})
        Return args
    End Function

    Public Shared Function ApplyArguments(planPath As String) As List(Of String)
        Return New List(Of String) From {"cd", "from", "plan", planPath, "delete", "-y", "--require-unchanged"}
    End Function
End Class
