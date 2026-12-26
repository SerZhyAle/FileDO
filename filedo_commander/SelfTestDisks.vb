Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Controls

' FileDO's virtual disks on the drive bar (FILEDO-0447) with recorded "vd" answers; no disk is touched.
Friend Module SelfTestDisks

    Private Const Recorded As String = "{""schema"":""filedo.vd-status"",""version"":1,""disks"":[" &
        "{""kind"":""container"",""name"":""work"",""path"":""D:\\work.fdd"",""container_id"":""a1"",""registered"":true,""protection"":""encrypted"",""mount"":null}," &
        "{""kind"":""container"",""name"":""scratch"",""path"":""D:\\scratch.fdd"",""container_id"":""b2"",""registered"":true,""protection"":""obfuscated"",""mount"":{""letter"":""Q:""}}," &
        "{""kind"":""image"",""path"":""D:\\x.iso"",""letter"":""R:""}]}"

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        Dim calls As New List(Of String)()
        Dim secrets As New List(Of String)()
        Dim failMount = False
        Dim answer = Recorded
        Dim w As CommanderWindow = Nothing
        Try
            VirtualDisks.StoreForTest = False
            VirtualDisks.RunForTest = Function(args, password)
                                          calls.Add(String.Join(" ", args))
                                          If password IsNot Nothing Then secrets.Add(password)
                                          If args(1) = "status" Then Return New DiskRun With {.ExitCode = 0, .Output = answer}
                                          If failMount Then Return New DiskRun With {.ExitCode = 1, .Output = "{""exitCode"":1,""message"":""the file is in use""}"}
                                          Return New DiskRun With {.ExitCode = 0}
                                      End Function
            w = New CommanderWindow(New SettingsStore(Path.Combine(root, "disks", "settings"), "SELFTEST-PC"))
            w.DisksInline = True
            w.DiskPasswordForTest = Function(name) "pw-1"

            Dim items = w.DiskMenuItem(w.LeftHost).Items.OfType(Of MenuItem)().ToList()
            Dim disks = items.Select(Function(m) TryCast(m.Tag, VirtualDisk)).Where(Function(d) d IsNot Nothing).ToList()
            Check("disks:mounted-and-unmounted-listed", disks.Count = 2 AndAlso Not disks(0).Mounted AndAlso
                  disks(1).Mounted AndAlso disks(1).Letter = "Q:", disks.Count.ToString())

            ' In the Devices menu a mounted disk opens in the panel and is not unmounted (FILEDO-1149).
            calls.Clear()
            Dim letter = Path.GetPathRoot(root).Substring(0, 2)
            answer = Recorded.Replace("Q:", letter)
            Dim listed = w.DevicesMenu(w.LeftHost).Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) "place.disks".Equals(m.Tag))
            Dim opening = listed?.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) If(TryCast(m.Tag, VirtualDisk)?.Mounted, False))
            opening?.RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
            Check("disks:devices-menu-opens", opening IsNot Nothing AndAlso opening.Header.ToString().Contains(letter) AndAlso
                  String.Equals(w.LeftHost.State.Current.Folder, letter & "\", StringComparison.OrdinalIgnoreCase) AndAlso
                  Not calls.Any(Function(c) c.StartsWith("vd unmount", StringComparison.Ordinal)), If(opening?.Header, "no entry").ToString() & " | " & w.LeftHost.State.Current.Folder & " | " & String.Join(" | ", calls))
            answer = Recorded

            calls.Clear()
            failMount = True
            w.MountDisk(w.LeftHost, disks(0))
            Check("disks:mount-arguments", calls.FirstOrDefault() = "vd mount work pe:FILEDO_SHELL_CRED --json" AndAlso
                  String.Join(",", secrets) = "pw-1", String.Join(" | ", calls))
            Check("disks:plain-reason", VirtualDisks.ReasonOf(New DiskRun With {.Output = "{""message"":""the file is in use""}"}) = "the file is in use")

            calls.Clear()
            failMount = False
            w.UnmountDisk(w.LeftHost, disks(1))
            Check("disks:unmount-arguments", calls.FirstOrDefault() = "vd unmount Q: --json", String.Join(" | ", calls))

            VirtualDisks.StoreForTest = True
            calls.Clear()
            Check("disks:store-build-hides", w.DiskMenuItem(w.LeftHost) Is Nothing AndAlso
                  Not w.BuildDriveMenu(w.LeftHost).Items.OfType(Of MenuItem)().Any(Function(m) "place.disks".Equals(m.Tag)) AndAlso
                  calls.Count = 0)
        Finally
            VirtualDisks.StoreForTest = Nothing
            VirtualDisks.RunForTest = Nothing
            w?.Close()
        End Try
    End Sub
End Module
