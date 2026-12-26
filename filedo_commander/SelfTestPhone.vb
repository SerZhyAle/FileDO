Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading

' The phone add-on in filedo_commander.exe --selftest (FILEDO-0450), with its fake device (a folder whose
' subfolders stand in for phones): the phones list (a locked one stays off the drive bar), a folder browses,
' a camera folder copies to the PC and a file and a folder copy to the phone as one job each with progress,
' a cable dropped mid-copy ends the job naming what was copied, a locked or asking phone gives its plain
' message, and delete removes only the selected item.
Friend Module SelfTestPhone

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        Check("phone:texts-five-languages", PhoneTexts.Missing().Count = 0, String.Join(", ", PhoneTexts.Missing().Take(5)))
        Check("phone:shipped", AddonRegistry.All().Any(Function(d) d.Id = PhoneAddon.AddonId AndAlso d.Arguments.Contains(PhoneAddon.PhoneArgument)))

        Dim fake = Path.Combine(root, "phone", "fake")
        Dim local = Path.Combine(root, "phone", "pc")
        Dim storage = Path.Combine(fake, "Pixel", "Internal storage")
        Dim camera = Path.Combine(storage, "DCIM", "Camera")
        Directory.CreateDirectory(camera)
        Directory.CreateDirectory(Path.Combine(storage, "Download", "keep"))
        Directory.CreateDirectory(Path.Combine(storage, "Mixed"))
        Directory.CreateDirectory(local)
        Dim photo(200 * 1024 - 1) As Byte
        For i = 0 To photo.Length - 1
            photo(i) = CByte(i Mod 249)
        Next
        File.WriteAllBytes(Path.Combine(camera, "IMG_1.jpg"), photo)
        File.WriteAllBytes(Path.Combine(camera, "IMG_2.jpg"), photo.Take(1000).ToArray())
        File.WriteAllText(Path.Combine(storage, "Mixed", "a.txt"), "first")
        File.WriteAllBytes(Path.Combine(storage, "Mixed", "drop.bin"), photo)
        File.WriteAllText(Path.Combine(storage, "Download", "old.txt"), "old")
        Directory.CreateDirectory(Path.Combine(fake, "Locked", "Internal storage"))
        File.WriteAllText(Path.Combine(fake, "Locked", ".locked"), "")
        Directory.CreateDirectory(Path.Combine(fake, "Asking"))
        File.WriteAllText(Path.Combine(fake, "Asking", ".refuses"), "")

        AddonRegistry.AddForTest(New AddonDefinition() With {
            .Id = PhoneAddon.AddonId, .Name = "Phone", .Program = If(SelfTestAddons.FakeProgram, Environment.ProcessPath),
            .Arguments = New List(Of String)(SelfTestAddons.FakePrefix).Concat({PhoneAddon.PhoneArgument, PhoneAddon.FakeDeviceArgument, fake}).ToList()})
        Try
            Dim devices = PhoneAddon.Devices(TimeSpan.FromSeconds(10))
            Check("phone:devices-list", devices IsNot Nothing AndAlso devices.Contains("Pixel") AndAlso Not devices.Contains("Locked"),
                  If(devices Is Nothing, "no answer", String.Join(",", devices)))
            Dim drives = CommanderWindow.PhoneDrives()
            Dim pixel = drives.FirstOrDefault(Function(d) d.Caption = "Pixel")
            Check("phone:drive-bar-entry", pixel IsNot Nothing AndAlso pixel.Root = AddonPlace.PathOf(PhoneAddon.AddonId, "Pixel") AndAlso
                  Not drives.Any(Function(d) d.Caption = "Locked"), String.Join(",", drives.Select(Function(d) d.Root)))

            Dim dcim = FolderReader.Read(AddonPlace.PathOf(PhoneAddon.AddonId, "Pixel/Internal storage/DCIM"), CancellationToken.None)
            Check("phone:browse", dcim IsNot Nothing AndAlso dcim.ErrorCode = 0 AndAlso dcim.Items.Any(Function(i) i.Name = "Camera" AndAlso i.IsFolder))

            ' The camera folder to the PC: one job, every file, byte progress.
            Dim outJob As New AddonTransfer()
            Dim ticks = 0
            AddHandler outJob.Progressed, Sub() Interlocked.Increment(ticks)
            Dim outOk = outJob.CopyOut(PhoneAddon.AddonId, "Pixel/Internal storage/DCIM", {"Camera"}, local, CancellationToken.None)
            Dim got = Path.Combine(local, "Camera", "IMG_1.jpg")
            Check("phone:camera-folder-to-pc", outOk AndAlso outJob.Done = 2 AndAlso outJob.Total = 2 AndAlso File.Exists(got) AndAlso
                  File.ReadAllBytes(got).SequenceEqual(photo) AndAlso File.Exists(Path.Combine(local, "Camera", "IMG_2.jpg")),
                  String.Join("; ", outJob.Problems))
            Check("phone:copy-progress", ticks >= 4, "ticks=" & ticks)

            ' A file and a folder to the phone, one job.
            Dim upFile = Path.Combine(local, "up.txt")
            File.WriteAllText(upFile, "to the phone")
            Dim upFolder = Path.Combine(local, "Album")
            Directory.CreateDirectory(Path.Combine(upFolder, "inner"))
            File.WriteAllText(Path.Combine(upFolder, "inner", "b.txt"), "deep")
            Dim inJob As New AddonTransfer()
            Dim inOk = inJob.CopyIn({upFile, upFolder}, PhoneAddon.AddonId, "Pixel/Internal storage/Download", CancellationToken.None)
            Dim download = Path.Combine(storage, "Download")
            Check("phone:pc-to-phone", inOk AndAlso inJob.Done = 2 AndAlso File.ReadAllText(Path.Combine(download, "up.txt")) = "to the phone" AndAlso
                  File.ReadAllText(Path.Combine(download, "Album", "inner", "b.txt")) = "deep", String.Join("; ", inJob.Problems))

            ' The cable drops in the middle: the job ends, naming what was copied and what was not.
            Dim dropJob As New AddonTransfer()
            Dim dropOk = dropJob.CopyOut(PhoneAddon.AddonId, "Pixel/Internal storage", {"Mixed"}, local, CancellationToken.None)
            Dim dropped = CommanderText.T(PhoneTexts.Dropped)
            Check("phone:dropped-mid-copy", Not dropOk AndAlso dropJob.Done = 1 AndAlso dropJob.Copied.Contains("Pixel/Internal storage/Mixed/a.txt") AndAlso
                  dropJob.Problems.Count = 1 AndAlso dropJob.Problems(0).Contains(dropped) AndAlso
                  Not File.Exists(Path.Combine(local, "Mixed", "drop.bin")), String.Join("; ", dropJob.Problems))

            ' A locked phone and one asking to allow access: the plain words, in that panel's read only.
            Dim locked = FolderReader.Read(AddonPlace.PathOf(PhoneAddon.AddonId, "Locked/Internal storage"), CancellationToken.None)
            Dim asking = FolderReader.Read(AddonPlace.PathOf(PhoneAddon.AddonId, "Asking"), CancellationToken.None)
            Check("phone:locked-message", locked IsNot Nothing AndAlso locked.ErrorCode <> 0 AndAlso locked.Problem = CommanderText.T(PhoneTexts.Locked) AndAlso
                  asking IsNot Nothing AndAlso asking.ErrorCode <> 0 AndAlso asking.Problem = CommanderText.T(PhoneTexts.Access),
                  If(locked?.Problem, "") & " | " & If(asking?.Problem, ""))

            ' Delete removes the selected item only.
            Dim host = AddonRegistry.HostOf(PhoneAddon.AddonId)
            Dim del = host.Request("delete", New Dictionary(Of String, String) From {{"path", "Pixel/Internal storage/Download/old.txt"}}, AddonHost.DefaultLimit)
            Check("phone:delete-selected-only", del.Ok AndAlso Not File.Exists(Path.Combine(download, "old.txt")) AndAlso
                  File.Exists(Path.Combine(download, "up.txt")) AndAlso Directory.Exists(Path.Combine(download, "keep")), del.Problem)
        Finally
            AddonRegistry.RemoveForTest(PhoneAddon.AddonId)
            AddonRegistry.AddForTest(PhoneAddon.Definition())
        End Try
    End Sub
End Module
