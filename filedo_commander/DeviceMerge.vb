Option Strict On
Option Explicit On
Option Infer On

' The account's devices as the drive bar menu shows them (FILEDO-0572, slice P5 of FILEDO-0456): the server's
' directory and the Drive device records joined by deviceId (DEVICE-EXCHANGE section 4, "a reader merges by
' deviceId"), one entry per device. While the device is online on a reachable server the server's record names it
' (item BP). Each operation goes through the server where the server can carry it; Drive serves only the rest.
Public Enum DeviceSendRoute
    None = 0
    Server = 1
    Drive = 2
End Enum

Public NotInheritable Class AccountDevice
    Public Property DeviceId As String = ""
    Public Property Name As String = ""
    Public Property Product As String = ""
    Public Property IsOnline As Boolean
    Public Property IsThisDevice As Boolean
    ' Drive sees the device and the server does not reach it: the entry is marked "via GD".
    Public Property ViaDriveOnly As Boolean
    Public Property SendRoute As DeviceSendRoute
    ' Nothing for a device the server does not list.
    Public Property ServerRow As ExchangeDeviceRow
    ' Nothing for a device without a Drive record.
    Public Property DriveDevice As ExchangeKitDriveDevice
End Class

Friend NotInheritable Class DeviceMerge

    Private Sub New()
    End Sub

    ' serverRows: the directory last read (empty while signed out or asked to sign in again); serverUp: that read
    ' reached the server. driveDevices: the account's Drive records last read (this PC is not among them).
    Friend Shared Function Merge(serverRows As IEnumerable(Of ExchangeDeviceRow), driveDevices As IEnumerable(Of ExchangeKitDriveDevice),
                          serverUp As Boolean) As List(Of AccountDevice)
        Dim drive As New Dictionary(Of String, ExchangeKitDriveDevice)(StringComparer.Ordinal)
        For Each d In driveDevices
            If d.DeviceId <> "" Then drive.TryAdd(d.DeviceId, d)
        Next
        Dim list As New List(Of AccountDevice)()
        Dim joined As New HashSet(Of String)(StringComparer.Ordinal)
        For Each row In serverRows
            Dim record As ExchangeKitDriveDevice = Nothing
            If row.DeviceId <> "" Then
                If Not joined.Add(row.DeviceId) Then Continue For
                drive.TryGetValue(row.DeviceId, record)
            End If
            list.Add(Entry(row, record, serverUp))
        Next
        For Each pair In drive
            If Not joined.Contains(pair.Key) Then list.Add(Entry(Nothing, pair.Value, serverUp))
        Next
        Return list.OrderBy(Function(e) If(e.IsOnline, 0, 1)).ThenBy(Function(e) If(e.IsThisDevice, 0, 1)).
                    ThenBy(Function(e) e.Name, StringComparer.CurrentCultureIgnoreCase).ToList()
    End Function

    Private Shared Function Entry(row As ExchangeDeviceRow, record As ExchangeKitDriveDevice, serverUp As Boolean) As AccountDevice
        Dim onServer = row IsNot Nothing AndAlso serverUp AndAlso row.IsOnline
        Dim fromRow = row IsNot Nothing AndAlso (record Is Nothing OrElse onServer OrElse Not record.IsOnline)
        Dim e As New AccountDevice With {
            .DeviceId = If(row IsNot Nothing, row.DeviceId, record.DeviceId),
            .Name = If(fromRow, row.Name, record.Name),
            .Product = If(fromRow, row.Product, record.Product),
            .IsOnline = onServer OrElse If(record IsNot Nothing, record.IsOnline, row.IsOnline),
            .IsThisDevice = row IsNot Nothing AndAlso row.IsThisDevice,
            .ViaDriveOnly = record IsNot Nothing AndAlso (row Is Nothing OrElse Not serverUp),
            .ServerRow = row, .DriveDevice = record}
        Dim serverTakes = row IsNot Nothing AndAlso ExchangeSend.Targets({row}).Count = 1
        If serverTakes AndAlso serverUp Then
            e.SendRoute = DeviceSendRoute.Server
        ElseIf Not e.IsThisDevice AndAlso record IsNot Nothing AndAlso record.IsOnline Then
            e.SendRoute = DeviceSendRoute.Drive
        ElseIf serverTakes Then
            e.SendRoute = DeviceSendRoute.Server
        End If
        Return e
    End Function

    ' One device's menu line: the server's line, with "via GD" for a device only Drive reaches.
    Friend Shared Function Line(e As AccountDevice, lang As String) As String
        Dim text = CommanderExchange.DeviceLine(New ExchangeDeviceRow With {
            .Name = e.Name, .Product = e.Product, .Presence = If(e.IsOnline, "online", "offline"), .IsThisDevice = e.IsThisDevice}, lang)
        If e.ViaDriveOnly Then text &= "  (" & ExchangeTexts.T("gd.label", lang) & ")"
        Return text
    End Function
End Class
