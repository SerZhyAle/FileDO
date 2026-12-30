Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Nodes

' The linked members this PC has seen, per sign-in and circle (FILEDO-2059): a program that was in the list before is
' not a new device when it comes back. The memory only silences the join notice, it never raises one, so a missing or
' unreadable file costs one notice at most. With no file path it lives for the session only.
Public NotInheritable Class CircleKnownMembers

    Private Const Root As String = "circles"

    Private ReadOnly _path As String
    Private _circles As JsonObject

    Public Sub New(Optional path As String = Nothing)
        _path = path
    End Sub

    ' The ids remembered for this sign-in and circle.
    Public Function Ids(entryId As String, circleId As String) As HashSet(Of String)
        Return New HashSet(Of String)(Members(entryId, circleId).Select(Function(kv) kv.Key), StringComparer.Ordinal)
    End Function

    ' True when d is a program seen before: by its id, or as the same program of the same computer whose earlier
    ' record is gone (a new record replaced it). A second one standing beside the first is not.
    Public Function Knows(entryId As String, circleId As String, d As ExchangeCircleDeviceInfo, currentIds As ICollection(Of String)) As Boolean
        Dim members = Me.Members(entryId, circleId)
        Return members.ContainsKey(IdOf(d)) OrElse ReplacedBy(members, d, currentIds) IsNot Nothing
    End Function

    Public Sub Remember(entryId As String, circleId As String, seen As IEnumerable(Of ExchangeCircleDeviceInfo), currentIds As ICollection(Of String))
        Dim members = Me.Members(entryId, circleId)
        Dim changed = False
        For Each d In seen
            Dim id = IdOf(d)
            If id.Length = 0 Then Continue For
            Dim computer = MyDevicesModel.ComputerNameOf(d)
            Dim product = If(d.Product, "")
            Dim before As JsonNode = Nothing
            If members.TryGetPropertyValue(id, before) Then
                If Text(before, "computer") = computer AndAlso Text(before, "product") = product Then Continue For
            Else
                Dim old = ReplacedBy(members, d, currentIds)
                If old IsNot Nothing Then members.Remove(old)
            End If
            members(id) = New JsonObject From {{"computer", computer}, {"product", product}}
            changed = True
        Next
        If changed Then Save()
    End Sub

    Public Sub Forget(entryId As String, circleId As String, deviceId As String)
        If Members(entryId, circleId).Remove(deviceId) Then Save()
    End Sub

    Private Shared Function IdOf(d As ExchangeCircleDeviceInfo) As String
        Return If(d?.DeviceId, "").Trim()
    End Function

    Private Shared Function Text(node As JsonNode, name As String) As String
        Try
            Return If(node?(name)?.GetValue(Of String)(), "")
        Catch
            Return ""
        End Try
    End Function

    ' The remembered id that d stands in for, or Nothing.
    Private Shared Function ReplacedBy(members As JsonObject, d As ExchangeCircleDeviceInfo, currentIds As ICollection(Of String)) As String
        Dim computer = MyDevicesModel.ComputerNameOf(d)
        Dim product = If(d.Product, "")
        If computer.Length = 0 OrElse product.Length = 0 Then Return Nothing
        Return members.Where(Function(kv) Not currentIds.Contains(kv.Key) AndAlso
                                 String.Equals(Text(kv.Value, "computer"), computer, StringComparison.CurrentCultureIgnoreCase) AndAlso
                                 Text(kv.Value, "product") = product).
                       Select(Function(kv) kv.Key).FirstOrDefault()
    End Function

    Private Function Members(entryId As String, circleId As String) As JsonObject
        If _circles Is Nothing Then _circles = Load()
        Dim key = entryId & "/" & circleId
        Dim found = TryCast(_circles(key), JsonObject)
        If found Is Nothing Then
            found = New JsonObject()
            _circles(key) = found
        End If
        Return found
    End Function

    Private Function Load() As JsonObject
        Try
            If _path IsNot Nothing AndAlso File.Exists(_path) Then
                Dim circles = TryCast(JsonNode.Parse(File.ReadAllText(_path, Encoding.UTF8))?(Root), JsonObject)
                If circles IsNot Nothing Then Return DirectCast(circles.DeepClone(), JsonObject)
            End If
        Catch
            ' an unreadable file reads as empty; the next save rewrites it whole
        End Try
        Return New JsonObject()
    End Function

    Private Sub Save()
        If _path Is Nothing Then Return
        Try
            Dim whole As New JsonObject From {{"schemaVersion", 1}, {Root, _circles.DeepClone()}}
            SettingsStore.WriteAtomic(_path, Encoding.UTF8.GetBytes(whole.ToJsonString(New JsonSerializerOptions With {.WriteIndented = True}) & vbLf))
        Catch
            ' kept for this session; the next change writes again
        End Try
    End Sub

End Class
