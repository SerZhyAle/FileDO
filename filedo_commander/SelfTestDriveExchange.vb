Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Reflection
Imports System.Text.Json.Nodes

' The Drive channel in filedo_commander.exe --selftest (FILEDO-0571): the contract's Drive packet vectors read through
' the kit's public manifest decode (every "read" case read with its fields, every "skip" case skipped), then fake-Drive
' rows on the kit's in-memory Drive with two channels as two devices of one account: own record written and read
' by the other with expiry on Drive's clock, refreshed, stale own files removed on start, a FILES packet sent and
' received (size + sha256 checked, nothing partial, a suffix on a taken name, the targeted packet deleted), the
' device id kept per PC, and plain words for every outcome.
Friend Module SelfTestDriveExchange

    Public Const VectorsPath As String = "P:/Contracts/device-exchange/vectors/drive-packets-v1.json"

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        RunVectors()
        RunFakeDrive(Path.Combine(root, "gd"))
        RunMerge(Path.Combine(root, "gdm"))
        RunWords()
    End Sub

    Private Sub RunVectors()
        If Not File.Exists(VectorsPath) Then
            Check("gd:vectors", True, "skipped: " & VectorsPath & " is not on this PC")
            Return
        End If
        Dim doc = JsonNode.Parse(File.ReadAllText(VectorsPath))
        Dim bad As New List(Of String)()
        Dim count = 0
        For Each c In doc("cases").AsArray()
            count += 1
            Dim id = c("id").GetValue(Of String)()
            Dim m = c("manifest")
            Dim body = Text.Encoding.UTF8.GetBytes(If(m Is Nothing, "", If(m.GetValueKind() = Text.Json.JsonValueKind.String, m.GetValue(Of String)(), m.ToJsonString())))
            Dim read = ExchangeKitDriveManifest.Decode(body)
            Dim expectRead = c("expect").GetValue(Of String)() = "read"
            If read.IsRead <> expectRead Then
                bad.Add(id & ": " & If(read.IsRead, "read", "skipped " & read.Skip.ToString()))
                Continue For
            End If
            Dim fields = TryCast(c("fields"), JsonObject)
            If Not expectRead OrElse fields Is Nothing Then Continue For
            For Each f In fields
                Dim mismatch = FieldMismatch(read, f.Key, f.Value)
                If mismatch <> "" Then bad.Add(id & "." & f.Key & ": " & mismatch)
            Next
        Next
        Check("gd:vectors", bad.Count = 0 AndAlso count > 0, count & " cases; " & String.Join(" | ", bad))
    End Sub

    ' "" when the decoded manifest carries the field as the vector says.
    Private Function FieldMismatch(read As ExchangeKitDriveManifest, key As String, want As JsonNode) As String
        Dim prop = GetType(ExchangeKitDriveManifest).GetProperty(Char.ToUpperInvariant(key(0)) & key.Substring(1), BindingFlags.Public Or BindingFlags.Instance)
        If prop Is Nothing Then
            ' a request member (action, pathsCount ..) stays in the request body
            Return If(read.RequestJson.Contains("""" & key & """", StringComparison.Ordinal) OrElse key.EndsWith("Count", StringComparison.Ordinal), "", "not in the request")
        End If
        Dim got = prop.GetValue(read)
        ' DEVICE-EXCHANGE README: ttlDays is 7 when absent. The kit keeps ttlDays as written (0 when absent) and applies the
        ' lifetime in LifetimeSeconds, so an absent ttlDays is compared as that lifetime in whole days (FILEDO-0592).
        If key = "ttlDays" AndAlso read.TtlDays = 0 AndAlso read.LifetimeSeconds Mod 86400L = 0 Then got = read.LifetimeSeconds \ 86400L
        Dim wantText = If(want Is Nothing, "", If(want.GetValueKind() = Text.Json.JsonValueKind.String, want.GetValue(Of String)(), want.ToJsonString()))
        Dim gotText = If(got Is Nothing, "", If(TypeOf got Is Boolean, got.ToString().ToLowerInvariant(), Convert.ToString(got, Globalization.CultureInfo.InvariantCulture)))
        Return If(String.Equals(wantText, gotText, StringComparison.Ordinal), "", "expected " & wantText & ", got " & gotText)
    End Function

    Private Sub RunFakeDrive(root As String)
        Directory.CreateDirectory(root)
        Dim store = ExchangeKitDriveStore.CreateInMemory()
        Dim pcFolder = Path.Combine(root, "pc")
        Dim otherFolder = Path.Combine(root, "other")
        Dim pc = CommanderDriveExchange.Open(store, pcFolder)
        Dim other = CommanderDriveExchange.Open(store, otherFolder)
        Dim pcId = CommanderDriveExchange.OwnDeviceId(pcFolder)
        Check("gd:device-id-kept", CommanderDriveExchange.IsDeviceId(pcId) AndAlso CommanderDriveExchange.OwnDeviceId(pcFolder) = pcId AndAlso
              CommanderDriveExchange.OwnDeviceId(otherFolder) <> pcId, pcId)

        ' own record written, read by the other device; expiry on Drive's clock
        CommanderDriveExchange.StartAsync(pc).GetAwaiter().GetResult()
        Dim seen = other.ReadDevicesAsync().GetAwaiter().GetResult().Devices
        Dim mine = seen.FirstOrDefault(Function(d) d.DeviceId = pcId)
        Check("gd:record-written", mine IsNot Nothing AndAlso mine.IsOnline AndAlso mine.Product = CommanderExchange.Product AndAlso
              mine.Name = ExchangeDeviceName.DefaultName() AndAlso pc.ReadDevicesAsync().GetAwaiter().GetResult().Devices.All(Function(d) d.DeviceId <> pcId),
              If(mine Is Nothing, "not seen", mine.Product & "/" & mine.Presence))
        Dim ttl = TimeSpan.FromSeconds(ExchangeKitDriveChannel.DeviceTtlSeconds)
        Check("gd:refresh-every-third", ExchangeKitDriveChannel.RefreshIntervalSeconds * 3 <= ExchangeKitDriveChannel.DeviceTtlSeconds + 2 AndAlso
              pc.RefreshAsync().GetAwaiter().GetResult() = 0, ExchangeKitDriveChannel.RefreshIntervalSeconds & "s of " & ExchangeKitDriveChannel.DeviceTtlSeconds & "s")
        store.AdvanceClock(TimeSpan.FromSeconds(ExchangeKitDriveChannel.RefreshIntervalSeconds + 1))
        Dim rewritten = pc.RefreshAsync().GetAwaiter().GetResult()
        store.AdvanceClock(ttl - TimeSpan.FromSeconds(ExchangeKitDriveChannel.RefreshIntervalSeconds))
        Dim stillOnline = other.ReadDevicesAsync().GetAwaiter().GetResult().Devices.Any(Function(d) d.DeviceId = pcId AndAlso d.IsOnline)
        Check("gd:record-refreshed", rewritten >= 1 AndAlso stillOnline, "rewritten " & rewritten)
        store.AdvanceClock(ttl + ttl)
        Dim expired = other.ReadDevicesAsync().GetAwaiter().GetResult().Devices.All(Function(d) d.DeviceId <> pcId OrElse Not d.IsOnline)
        Check("gd:expiry-on-drive-clock", expired)

        ' a restarted PC removes its stale own files
        Dim filesBefore = store.FileCount
        Dim restarted = CommanderDriveExchange.Open(store, pcFolder)
        Dim stale = restarted.CleanUpOnStartAsync().GetAwaiter().GetResult()
        Check("gd:stale-own-removed", stale >= 1 AndAlso store.FileCount < filesBefore, stale & " removed, files " & filesBefore & "->" & store.FileCount)
        CommanderDriveExchange.StartAsync(restarted).GetAwaiter().GetResult()

        ' a FILES packet from the other device to this PC
        Dim outbox = Path.Combine(root, "outbox")
        Directory.CreateDirectory(outbox)
        Dim a = Path.Combine(outbox, "photo.jpg")
        Dim b = Path.Combine(outbox, "notes.txt")
        Dim bytes = Enumerable.Range(0, 70000).Select(Function(i) CByte(i Mod 251)).ToArray()
        File.WriteAllBytes(a, bytes)
        File.WriteAllText(b, "FILEDO-0571")
        Dim target = other.ReadDevicesAsync().GetAwaiter().GetResult().Devices.First(Function(d) d.DeviceId = pcId)
        Dim sent = CommanderDriveExchange.SendAsync(other, {a, b}, target, Nothing, Nothing).GetAwaiter().GetResult()
        Check("gd:packet-sent", sent.Succeeded AndAlso sent.PacketId <> "", sent.Outcome.ToString())

        Dim inbox = Path.Combine(root, "inbox")
        Directory.CreateDirectory(inbox)
        File.WriteAllText(Path.Combine(inbox, "notes.txt"), "already here")
        Dim report = CommanderDriveExchange.ReceiveAllAsync(restarted, inbox, Nothing, Nothing).GetAwaiter().GetResult()
        Dim got = If(report?.Paths, New List(Of String)())
        Dim photo = got.FirstOrDefault(Function(p) Path.GetFileName(p) = "photo.jpg")
        Dim notes = got.FirstOrDefault(Function(p) Path.GetFileName(p).StartsWith("notes", StringComparison.Ordinal))
        Check("gd:packet-received", report IsNot Nothing AndAlso got.Count = 2 AndAlso photo IsNot Nothing AndAlso File.ReadAllBytes(photo).SequenceEqual(bytes) AndAlso
              report.Damaged = "" AndAlso Not report.Failed, String.Join(",", got.Select(Function(p) Path.GetFileName(p))))
        Check("gd:clash-suffix", notes IsNot Nothing AndAlso Path.GetFileName(notes) <> "notes.txt" AndAlso File.ReadAllText(notes) = "FILEDO-0571" AndAlso
              File.ReadAllText(Path.Combine(inbox, "notes.txt")) = "already here", If(notes, "none"))
        Check("gd:no-partial-file", Directory.GetFiles(inbox).Length = 3, String.Join(",", Directory.GetFiles(inbox).Select(Function(p) Path.GetFileName(p))))
        Dim again = restarted.PollAsync().GetAwaiter().GetResult()
        Check("gd:targeted-deleted", again.Count = 0, again.Count & " waiting")

        ' the Drive device id and the taken-packet memory live beside the protected token, apart from the settings folder
        Check("gd:id-not-in-settings", CommanderExchange.IsApartFrom(SettingsStore.DefaultFolder(AppContext.BaseDirectory), CommanderExchange.DefaultSecretsDirectory()) AndAlso
              File.Exists(Path.Combine(pcFolder, CommanderDriveExchange.DeviceIdFileName)))
    End Sub

    ' FILEDO-0572: the server's rows and the fake Drive's records as one list by device id.
    Private Sub RunMerge(root As String)
        Directory.CreateDirectory(root)
        Dim store = ExchangeKitDriveStore.CreateInMemory()
        Dim pcFolder = Path.Combine(root, "pc")
        Dim phoneFolder = Path.Combine(root, "phone")
        Dim tabletFolder = Path.Combine(root, "tablet")
        Dim serverId = CommanderDriveExchange.NewDeviceId()
        Dim pc = CommanderDriveExchange.Open(store, pcFolder, serverId)
        Check("gdm:server-id-adopted", CommanderDriveExchange.OwnDeviceId(pcFolder) = serverId AndAlso
              CommanderDriveExchange.OwnDeviceId(pcFolder, "") = serverId, CommanderDriveExchange.OwnDeviceId(pcFolder))
        For Each pair In {Tuple.Create("Phone", phoneFolder), Tuple.Create("Tablet", tabletFolder)}
            CommanderDriveExchange.Open(store, pair.Item2).PublishOwnDeviceAsync(New ExchangeKitDriveDeviceRecord() With {
                .DeviceName = pair.Item1, .Product = "fms-android", .Platform = "android", .Roles = CommanderExchange.Roles}).GetAwaiter().GetResult()
        Next
        Dim drive = pc.ReadDevicesAsync().GetAwaiter().GetResult().Devices
        Dim phoneId = CommanderDriveExchange.OwnDeviceId(phoneFolder)
        Dim tabletId = CommanderDriveExchange.OwnDeviceId(tabletFolder)

        Dim phone As New ExchangeDeviceRow With {.DeviceId = phoneId, .Name = "Phone", .Product = "fms-android", .Presence = "online", .CanReceiveFiles = True}
        Dim desk As New ExchangeDeviceRow With {.DeviceId = CommanderDriveExchange.NewDeviceId(), .Name = "Desk", .Presence = "online", .CanReceiveFiles = True}
        Dim here As New ExchangeDeviceRow With {.DeviceId = serverId, .Name = "Here", .Presence = "online", .IsThisDevice = True}
        Dim rows = {phone, desk, here}

        Dim up = DeviceMerge.Merge(rows, drive, True)
        Dim both = up.Where(Function(d) d.DeviceId = phoneId).ToList()
        Dim tablet = up.FirstOrDefault(Function(d) d.DeviceId = tabletId)
        Check("gdm:one-entry-per-device", up.Count = 4 AndAlso both.Count = 1 AndAlso both(0).ServerRow Is phone AndAlso both(0).DriveDevice IsNot Nothing,
              String.Join(",", up.Select(Function(d) d.Name)))
        Check("gdm:server-preferred", both.Count = 1 AndAlso both(0).SendRoute = DeviceSendRoute.Server AndAlso Not both(0).ViaDriveOnly AndAlso
              up.First(Function(d) d.ServerRow Is desk).SendRoute = DeviceSendRoute.Server AndAlso
              up.First(Function(d) d.ServerRow Is here).SendRoute = DeviceSendRoute.None)
        Check("gdm:drive-only", tablet IsNot Nothing AndAlso tablet.ServerRow Is Nothing AndAlso tablet.ViaDriveOnly AndAlso tablet.IsOnline AndAlso
              tablet.SendRoute = DeviceSendRoute.Drive)

        ' the server cannot be reached: Drive carries what it sees, the rest stays as it was
        Dim down = DeviceMerge.Merge(rows, drive, False)
        Dim phoneDown = down.First(Function(d) d.DeviceId = phoneId)
        Check("gdm:server-unreachable", phoneDown.ViaDriveOnly AndAlso phoneDown.SendRoute = DeviceSendRoute.Drive AndAlso
              down.First(Function(d) d.ServerRow Is desk).SendRoute = DeviceSendRoute.Server AndAlso
              Not down.First(Function(d) d.ServerRow Is desk).ViaDriveOnly)

        ' the server lists it but cannot send to it, and reports it off: Drive takes the files and says it is on
        phone.CanReceiveFiles = False
        phone.Presence = "offline"
        Dim rest = DeviceMerge.Merge(rows, drive, True).First(Function(d) d.DeviceId = phoneId)
        Check("gdm:drive-serves-the-rest", rest.IsOnline AndAlso rest.SendRoute = DeviceSendRoute.Drive AndAlso Not rest.ViaDriveOnly)

        Dim badLines As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            Dim label = ExchangeTexts.T("gd.label", lang)
            If Not label.EndsWith("GD", StringComparison.Ordinal) OrElse Not DeviceMerge.Line(tablet, lang).Contains(label) OrElse
               DeviceMerge.Line(both(0), lang).Contains(label) Then badLines.Add(lang)
        Next
        Check("gdm:via-gd-label", badLines.Count = 0, String.Join(",", badLines))
    End Sub

    Private Sub RunWords()
        Dim missing As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            For Each outcome In [Enum].GetValues(Of ExchangeKitDriveSendOutcome)()
                Dim w = CommanderDriveExchange.SendText(SendResult(outcome), 1, lang)
                If w = "" OrElse w.StartsWith("gd.", StringComparison.Ordinal) OrElse w.StartsWith("exch.", StringComparison.Ordinal) Then missing.Add(lang & ":" & outcome.ToString())
            Next
            For Each k In {"gd.sendAll", "gd.sendTo", "gd.send.run", "gd.recv.run", "gd.recv.note", "gd.recv.damaged", "gd.recv.stopped", "gd.failed"}
                Dim t As String = Nothing
                If Not ExchangeTexts.Lookup(k, lang, t) OrElse t = "" Then missing.Add(lang & ":" & k)
            Next
        Next
        Check("gd:outcome-words", missing.Count = 0, String.Join(",", missing))
        Dim network = {"server", "endpoint", "token", "manifest", "packet", "http"}
        Dim keys = {"gd.sendAll", "gd.send.sent", "gd.recv.note", "gd.recv.damaged", "gd.failed"}
        Dim techy = keys.Where(Function(k) network.Any(Function(n) ExchangeTexts.T(k, "en").ToLowerInvariant().Contains(n))).ToList()
        Check("gd:no-network-words", techy.Count = 0, String.Join(",", techy))
    End Sub

    ' A result with the given outcome, built through the kit's own constructor.
    Private Function SendResult(outcome As ExchangeKitDriveSendOutcome) As ExchangeKitDriveSendResult
        Dim ctor = GetType(ExchangeKitDriveSendResult).GetConstructors(BindingFlags.NonPublic Or BindingFlags.Instance).First()
        Return DirectCast(ctor.Invoke(New Object() {outcome, "", 0L, ExchangeKitDriveFailure.None}), ExchangeKitDriveSendResult)
    End Function
End Module
