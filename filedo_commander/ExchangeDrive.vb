Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Reflection
Imports System.Threading

' The Drive channel of the exchange in Commander (FILEDO-0571, slice P3+P4+P6+P7 of FILEDO-0456; DEVICE-EXCHANGE
' sections 8 and 24, amendment 54, consumed as written). The Drive work is the exchange kit's public channel
' (Sza.ExchangeKit 0.6.0, ExchangeKitDriveChannel over an ExchangeKitDriveStore): this PC's fmsx-device record
' (stale own files removed on start, rewritten every ttl/3), the account's records with expiry on Drive's clock, and
' FILES packets both ways (manifest last, size + sha256 checked, nothing partial, a suffix on a taken name, a targeted
' packet deleted after receipt). The store is the signed-in Drive or, in the self-test, the kit's in-memory Drive.
' No token crosses the kit's surface; this PC's Drive device id and the taken-packet memory stay in the per-PC
' exchange folder, never in the settings folder.
Public NotInheritable Class ExchangeDriveReport
    Public Property Paths As New List(Of String)()
    Public Property Senders As New List(Of String)()
    ' A packet that could not be taken whole, by its sender; "" when every packet arrived.
    Public Property Damaged As String = ""
    Public Property Stopped As Boolean
    Public Property Failed As Boolean
End Class

Public NotInheritable Class CommanderDriveExchange

    Public Const DeviceIdFileName As String = "drive-device-id.txt"
    Public Const HandledFileName As String = "drive-handled.json"
    Public Const DeviceNameFileName As String = "drive-device-name.txt"
    Public Const Platform As String = "windows"

    Private Shared ReadOnly Gate As New Object()
    Private Shared _channel As ExchangeKitDriveChannel
    Private Shared _channelId As String = ""
    ' The name each channel was opened under: its record carries the same one as its packets.
    Private Shared ReadOnly ChannelNames As New Runtime.CompilerServices.ConditionalWeakTable(Of ExchangeKitDriveChannel, String)()
    Private Shared _devices As IReadOnlyList(Of ExchangeKitDriveDevice) = Array.Empty(Of ExchangeKitDriveDevice)()
    Private Shared _receiving As Integer

    Private Sub New()
    End Sub

    ' A new device id in the contract's id form: 16 random bytes as 22 characters of base64url.
    Public Shared Function NewDeviceId() As String
        Dim raw = Security.Cryptography.RandomNumberGenerator.GetBytes(16)
        Return Convert.ToBase64String(raw).TrimEnd("="c).Replace("+"c, "-"c).Replace("/"c, "_"c)
    End Function

    Public Shared Function IsDeviceId(s As String) As Boolean
        If s Is Nothing OrElse s.Length <> 22 Then Return False
        For Each c In s
            If Not (Char.IsAsciiLetterOrDigit(c) OrElse c = "-"c OrElse c = "_"c) Then Return False
        Next
        Return True
    End Function

    ' This PC's Drive device id, kept in the given folder: the server sign-in's id when there is one, so that the two
    ' channels name one device (FILEDO-0572, the rule FMS_Win's Drive channel follows), else the kept one, else a new
    ' one. The kept id stays after a sign-out from the server.
    Public Shared Function OwnDeviceId(folder As String, Optional serverId As String = "") As String
        Dim file = Path.Combine(folder, DeviceIdFileName)
        Dim known = KeptDeviceId(folder)
        If IsDeviceId(serverId) Then
            If serverId <> known Then
                Directory.CreateDirectory(folder)
                Sza.AtomicFile.AtomicFile.WriteAllBytes(file, New Text.UTF8Encoding(False).GetBytes(serverId))
            End If
            Return serverId
        End If
        If known <> "" Then Return known
        Dim id = NewDeviceId()
        Directory.CreateDirectory(folder)
        Sza.AtomicFile.AtomicFile.WriteAllBytes(file, New Text.UTF8Encoding(False).GetBytes(id))
        Return id
    End Function

    ' The id kept in folder, "" when there is none.
    Private Shared Function KeptDeviceId(folder As String) As String
        Dim file = Path.Combine(folder, DeviceIdFileName)
        Try
            If IO.File.Exists(file) Then
                Dim known = IO.File.ReadAllText(file).Trim()
                If IsDeviceId(known) Then Return known
            End If
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
        End Try
        Return ""
    End Function

    Private Shared Function ServerDeviceId() As String
        Return If(CommanderExchange.Entry()?.DeviceId, "")
    End Function

    ' This PC's name on Drive (item JA, DN-5 and DN-6): the server entry's when there is one, else the kept one. A PC
    ' that had a Drive id before the rule keeps the machine name it wrote then; a new one gets "<PC> (FileDO)".
    ' Read it before OwnDeviceId, which makes the id file.
    Public Shared Function OwnDeviceName(folder As String, Optional serverName As String = "") As String
        Dim file = Path.Combine(folder, DeviceNameFileName)
        Dim known = ""
        Try
            If IO.File.Exists(file) Then known = ExchangeDeviceName.UserName(IO.File.ReadAllText(file))
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
        End Try
        Dim name = ExchangeDeviceName.UserName(serverName)
        If name = "" Then name = known
        If name = "" Then name = If(KeptDeviceId(folder) <> "", Environment.MachineName, ExchangeDeviceName.DefaultName())
        If name <> known Then
            Directory.CreateDirectory(folder)
            Sza.AtomicFile.AtomicFile.WriteAllBytes(file, New Text.UTF8Encoding(False).GetBytes(name))
        End If
        Return name
    End Function

    ' The record this PC writes: its name, Commander's product value and roles.
    Public Shared Function OwnRecord(deviceName As String) As ExchangeKitDriveDeviceRecord
        Dim version = GetType(CommanderDriveExchange).Assembly.GetCustomAttribute(Of AssemblyInformationalVersionAttribute)()?.InformationalVersion
        Return New ExchangeKitDriveDeviceRecord() With {
            .DeviceName = deviceName, .Product = CommanderExchange.Product, .ProductVersion = If(version, "").Split("+"c)(0),
            .Platform = Platform, .Roles = CommanderExchange.Roles}
    End Function

    ' A channel over a store for the device id kept in folder.
    Public Shared Function Open(store As ExchangeKitDriveStore, folder As String, Optional serverId As String = "",
                                Optional serverName As String = "") As ExchangeKitDriveChannel
        Dim name = OwnDeviceName(folder, serverName)
        Dim ch As New ExchangeKitDriveChannel(store, OwnDeviceId(folder, serverId), name, Path.Combine(folder, HandledFileName))
        ChannelNames.AddOrUpdate(ch, name)
        Return ch
    End Function

    ' The channel of the signed-in Drive, or Nothing when this PC is not signed in to Drive.
    Public Shared Function Channel() As ExchangeKitDriveChannel
        If Not CommanderDrive.IsSignedIn() Then Return Nothing
        SyncLock Gate
            If _channel Is Nothing Then
                Dim folder = CommanderExchange.SecretsDirectory()
                _channel = Open(CommanderExchange.Client().GetDriveStore(), folder, ServerDeviceId(),
                                If(CommanderExchange.Entry()?.DeviceName, ""))
                _channelId = OwnDeviceId(folder)
            End If
            Return _channel
        End SyncLock
    End Function

    ' Drops the channel (after a sign-out or a sign-in).
    Public Shared Sub Reset()
        SyncLock Gate
            _channel = Nothing
            _devices = Array.Empty(Of ExchangeKitDriveDevice)()
        End SyncLock
    End Sub

    ' After a server sign-in: when this PC's id changes with it, the record under the earlier id is withdrawn and the
    ' channel started again under the new one.
    Public Shared Async Function AdoptServerIdAsync(Optional ct As CancellationToken = Nothing) As Task
        Dim serverId = ServerDeviceId()
        If Not IsDeviceId(serverId) Then Return
        Dim old As ExchangeKitDriveChannel
        SyncLock Gate
            If _channel IsNot Nothing AndAlso _channelId = serverId Then Return
            old = _channel
        End SyncLock
        If old IsNot Nothing Then
            Try
                Await old.WithdrawOwnDeviceAsync(ct).ConfigureAwait(False)
            Catch ex As ExchangeKitDriveException
                ' the earlier record lapses with its ttl
            End Try
            Reset()
        End If
        Dim ch = Channel()
        If ch IsNot Nothing Then Await StartAsync(ch, ct).ConfigureAwait(False)
    End Function

    ' The account's Drive devices last read (this PC left out).
    Public Shared ReadOnly Property Devices As IReadOnlyList(Of ExchangeKitDriveDevice)
        Get
            SyncLock Gate
                Return _devices
            End SyncLock
        End Get
    End Property

    ' Start of the channel: stale own files removed, own record written, others read. Returns the stale count.
    Public Shared Async Function StartAsync(ch As ExchangeKitDriveChannel, Optional ct As CancellationToken = Nothing) As Task(Of Integer)
        Dim stale = Await ch.CleanUpOnStartAsync(ct).ConfigureAwait(False)
        Dim name As String = Nothing
        If Not ChannelNames.TryGetValue(ch, name) Then name = ExchangeDeviceName.DefaultName()
        Await ch.PublishOwnDeviceAsync(OwnRecord(name), ct).ConfigureAwait(False)
        Await ReadAsync(ch, ct).ConfigureAwait(False)
        CommanderDrive.WriteLog("records: started, stale own " & stale.ToString(Globalization.CultureInfo.InvariantCulture))
        Return stale
    End Function

    ' One refresh: the own record rewritten when a third of its ttl passed, then the others read.
    Public Shared Async Function RefreshAsync(ch As ExchangeKitDriveChannel, Optional ct As CancellationToken = Nothing) As Task(Of Integer)
        Dim rewritten = Await ch.RefreshAsync(ct).ConfigureAwait(False)
        Await ReadAsync(ch, ct).ConfigureAwait(False)
        Return rewritten
    End Function

    Public Shared Async Function ReadAsync(ch As ExchangeKitDriveChannel, Optional ct As CancellationToken = Nothing) As Task(Of IReadOnlyList(Of ExchangeKitDriveDevice))
        Dim read = Await ch.ReadDevicesAsync(ct).ConfigureAwait(False)
        SyncLock Gate
            If ch Is _channel Then _devices = read.Devices
        End SyncLock
        Return read.Devices
    End Function

    ' The devices a packet can be addressed to: online ones, by name.
    Public Shared Function Targets(devices As IEnumerable(Of ExchangeKitDriveDevice)) As List(Of ExchangeKitDriveDevice)
        Return devices.Where(Function(d) d.IsOnline).OrderBy(Function(d) d.Name, StringComparer.CurrentCultureIgnoreCase).ToList()
    End Function

    ' Sends files as one FILES packet: to one device, or to every device of the account when target is Nothing.
    Public Shared Function SendAsync(ch As ExchangeKitDriveChannel, files As IReadOnlyList(Of String), target As ExchangeKitDriveDevice,
                                     progress As IProgress(Of ExchangeKitDriveProgress), ct As CancellationToken) As Task(Of ExchangeKitDriveSendResult)
        Return ch.SendFilesAsync(files, target?.DeviceId, target?.Name, progress, ct)
    End Function

    ' The words for how a send ended.
    Public Shared Function SendText(result As ExchangeKitDriveSendResult, count As Integer, lang As String) As String
        Dim key As String
        Select Case result.Outcome
            Case ExchangeKitDriveSendOutcome.Sent : key = "gd.send.sent"
            Case ExchangeKitDriveSendOutcome.BadPacket : key = "gd.send.badPacket"
            Case ExchangeKitDriveSendOutcome.TooLarge : key = "gd.send.tooLarge"
            Case ExchangeKitDriveSendOutcome.DriveFull : key = "gd.send.full"
            Case ExchangeKitDriveSendOutcome.FileUnreadable : key = "gd.send.unreadable"
            Case ExchangeKitDriveSendOutcome.Cancelled : key = "exch.send.cancelled"
            Case Else : key = "gd.failed"
        End Select
        Return String.Format(ExchangeTexts.T(key, lang), count)
    End Function

    ' True while packets are waiting for this PC (a quiet poll; a failure counts as none).
    Public Shared Async Function HasWaitingAsync(ch As ExchangeKitDriveChannel, Optional ct As CancellationToken = Nothing) As Task(Of Boolean)
        Try
            Return (Await ch.PollAsync(ct).ConfigureAwait(False)).Count > 0
        Catch ex As ExchangeKitDriveException
            Return False
        End Try
    End Function

    ' Takes every packet waiting for this PC into folder, oldest first. One pass at a time; Nothing when one runs.
    Public Shared Async Function ReceiveAllAsync(ch As ExchangeKitDriveChannel, folder As String, progress As IProgress(Of ExchangeKitDriveProgress),
                                                 ct As CancellationToken) As Task(Of ExchangeDriveReport)
        If Interlocked.Exchange(_receiving, 1) = 1 Then Return Nothing
        Try
            Dim report As New ExchangeDriveReport()
            Dim waiting As IReadOnlyList(Of ExchangeKitDrivePacket)
            Try
                waiting = Await ch.PollAsync(ct).ConfigureAwait(False)
            Catch ex As ExchangeKitDriveException
                report.Failed = True
                Return report
            End Try
            For Each packet In waiting
                If ct.IsCancellationRequested Then report.Stopped = True : Exit For
                Dim got = Await ch.ReceiveAsync(packet.PacketId, folder, progress, ct).ConfigureAwait(False)
                Select Case got.Outcome
                    Case ExchangeKitDriveReceiveOutcome.Received
                        report.Paths.AddRange(got.SavedPaths)
                        If Not report.Senders.Contains(packet.SenderDeviceName) Then report.Senders.Add(packet.SenderDeviceName)
                    Case ExchangeKitDriveReceiveOutcome.Corrupt, ExchangeKitDriveReceiveOutcome.MissingFile
                        If report.Damaged = "" Then report.Damaged = packet.SenderDeviceName
                    Case ExchangeKitDriveReceiveOutcome.Cancelled
                        report.Stopped = True
                        Exit For
                    Case ExchangeKitDriveReceiveOutcome.DriveFailed
                        report.Failed = True
                        Exit For
                End Select
            Next
            CommanderDrive.WriteLog("receive: " & report.Paths.Count.ToString(Globalization.CultureInfo.InvariantCulture) & " file(s)" &
                                    If(report.Damaged <> "", ", damaged packet", "") & If(report.Failed, ", drive failed", ""))
            Return report
        Finally
            Interlocked.Exchange(_receiving, 0)
        End Try
    End Function

    ' The words after a receive pass ("" when there is nothing to say).
    Public Shared Function ReceiveText(report As ExchangeDriveReport, lang As String) As String
        If report Is Nothing Then Return ""
        If report.Stopped Then Return ExchangeTexts.T("gd.recv.stopped", lang)
        If report.Damaged <> "" Then Return String.Format(ExchangeTexts.T("gd.recv.damaged", lang), SenderName(report.Damaged, lang))
        If report.Failed AndAlso report.Paths.Count = 0 Then Return ExchangeTexts.T("gd.failed", lang)
        If report.Paths.Count = 0 Then Return ""
        Dim from = String.Join(", ", report.Senders.Select(Function(s) SenderName(s, lang)).Distinct())
        Dim names = String.Join(", ", report.Paths.Take(3).Select(Function(p) Path.GetFileName(p)))
        If report.Paths.Count > 3 Then names &= " (+" & (report.Paths.Count - 3).ToString(Globalization.CultureInfo.InvariantCulture) & ")"
        Return String.Format(ExchangeTexts.T("gd.recv.note", lang), from, names, CommanderText.T("received.place", lang))
    End Function

    Private Shared Function SenderName(s As String, lang As String) As String
        Return If(String.IsNullOrEmpty(s), ExchangeTexts.T("exch.recv.unknown", lang), s)
    End Function
End Class
