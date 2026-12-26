Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading

' The network places in filedo_commander.exe --selftest (FILEDO-0448): a scratch copy of an IP Manager
' list, a fake share answer, a device that does not answer, the waking state, and a scratch received
' folder. No device and no program of the owner is asked.
Friend Module SelfTestPlaces

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private Function Names(result As FolderReader.Result) As String
        Return String.Join(",", result.Items.Select(Function(i) i.Name))
    End Function

    Friend Sub Run(root As String)
        Dim folder = Path.Combine(root, "places")
        Dim received = Path.Combine(folder, "received")
        Directory.CreateDirectory(received)
        Dim list = Path.Combine(folder, NetworkDevices.ListFileName)
        File.WriteAllLines(list, {
            "#,MAC Address,IP4,IP6,Name,AutoName,Group,Description",
            "1,AA,192.0.2.10,,NAS,nas-box,Servers,""Music, films""",
            "2,BB,192.0.2.11,,Printer,,,",
            "3,CC,192.0.2.12,,NAS,,Servers,",
            "4,DD,,,,,Servers,",
            "broken"})
        Dim savedList = NetworkDevices.ListFileOverride
        Dim savedShares = NetworkDevices.SharesForTest
        Dim savedReceived = ReceivedPlace.FolderOverride
        Dim savedKind = NetworkPlaces.DriveKindForTest
        Dim savedComputers = NetworkDevices.ComputersForTest
        Try
            NetworkDevices.ComputersForTest = Function() New List(Of String)()
            NetworkDevices.ListFileOverride = list
            NetworkDevices.SharesForTest = Function(host) New ShareAnswer() With {.Shares = New List(Of String) From {"Music", "Films"}}
            ReceivedPlace.FolderOverride = received
            CheckDevices()
            CheckWaking()
            CheckComputers()
            CheckWindow(folder, received)
            Check("places:texts-five-languages", PlacesTexts.Missing().Count = 0, String.Join(", ", PlacesTexts.Missing().Take(5)))
        Finally
            NetworkDevices.ListFileOverride = savedList
            NetworkDevices.SharesForTest = savedShares
            ReceivedPlace.FolderOverride = savedReceived
            NetworkPlaces.DriveKindForTest = savedKind
            NetworkDevices.ComputersForTest = savedComputers
        End Try
    End Sub

    Private Sub CheckDevices()
        Dim top = FolderReader.Read(NetworkDevices.Root, CancellationToken.None)
        Dim servers = Path.Combine(NetworkDevices.Root, "Servers")
        Dim group = FolderReader.Read(servers, CancellationToken.None)
        Check("places:groups-and-devices", Names(top) = "Servers,Printer" AndAlso Names(group) = "..,NAS,NAS (192.0.2.12)",
              Names(top) & " | " & Names(group))
        Dim nas = Path.Combine(servers, "NAS")
        Dim shares = FolderReader.Read(nas, CancellationToken.None)
        Check("places:shares-and-redirect", Names(shares) = "..,Music,Films" AndAlso
              NetworkDevices.Redirect(Path.Combine(nas, "Music")) = "\\192.0.2.10\Music" AndAlso
              NetworkDevices.Redirect(nas) = nas AndAlso Path.GetDirectoryName(nas) = servers,
              Names(shares) & " | " & NetworkDevices.Redirect(Path.Combine(nas, "Music")))

        Dim release As New ManualResetEventSlim(False)
        Dim answering = NetworkDevices.SharesForTest
        NetworkDevices.SharesForTest = Function(host)
                                           release.Wait(5000)
                                           Return New ShareAnswer()
                                       End Function
        Dim outcome = TimedRead.RunAsync(nas, AddressOf FolderReader.Read, CancellationToken.None,
                                         TimeSpan.FromMilliseconds(20), TimeSpan.FromMilliseconds(120),
                                         Sub()
                                         End Sub).GetAwaiter().GetResult()
        release.Set()
        NetworkDevices.SharesForTest = answering
        Check("places:silent-device-times-out", outcome.Outcome = ReadOutcome.NoAnswer, outcome.Outcome.ToString())
    End Sub

    Private Sub CheckWaking()
        NetworkPlaces.DriveKindForTest = Function(r) If(r.StartsWith("Z", StringComparison.OrdinalIgnoreCase), DriveType.Network, DriveType.Fixed)
        Check("places:which-wake", NetworkPlaces.Wakes("\\nas\music") AndAlso NetworkPlaces.Wakes("Z:\films") AndAlso
              Not NetworkPlaces.Wakes("C:\films") AndAlso Not NetworkPlaces.Wakes("\\?\C:\films") AndAlso
              Not NetworkPlaces.Wakes(NetworkDevices.Root) AndAlso
              NetworkPlaces.Wakes(Path.Combine(NetworkDevices.Root, "Printer")))
    End Sub

    ' FILEDO-0582: the computers Windows sees, a typed computer and the way up from its shares.
    Private Sub CheckComputers()
        NetworkDevices.ComputersForTest = Function() New List(Of String) From {"SZAMEDIA", "nas-box", "192.0.2.11"}
        Dim top = Names(FolderReader.Read(NetworkDevices.Root, CancellationToken.None))
        Check("places:computers-listed-once", top = "Servers,Printer,SZAMEDIA,nas-box", top)
        Dim place = NetworkDevices.Root & "\szamedia"
        ' The question asks for a computer, not for a name pattern (FILEDO-1149).
        Dim question As New MaskPrompt("net.connect", "", "en", Function(role) System.Windows.Media.Brushes.Gray, labelKey:="net.connect.title")
        Dim asked = System.Windows.Automation.AutomationProperties.GetName(question.Input)
        Check("places:computer-question", question.Title = "Connect to a computer" AndAlso asked = CommanderText.T("net.connect.title", "en"), question.Title & " | " & asked)
        question.Close()
        Check("places:typed-computer", NetworkDevices.Redirect(CommanderWindow.ComputerPath("//szamedia")) = place AndAlso
              IO.Path.GetFullPath("//szamedia") = "\\szamedia" AndAlso
              Names(FolderReader.Read(place, CancellationToken.None)) = "..,Music,Films" AndAlso
              NetworkDevices.Redirect(place & "\Music") = "\\szamedia\Music", NetworkDevices.Redirect("\\szamedia"))
        Check("places:share-leads-up", NetworkDevices.ServerAbove("\\szamedia\Music") = "\\szamedia" AndAlso
              NetworkDevices.IsShareRoot("\\szamedia\Music\") AndAlso Not NetworkDevices.IsShareRoot("\\szamedia\Music\a") AndAlso
              Not NetworkDevices.IsShareRoot(NetworkDevices.Root) AndAlso NetworkDevices.ServerOf("\\?\C:") Is Nothing AndAlso
              NetworkDevices.ServerOf("\\filedo.places") Is Nothing)
        NetworkDevices.ComputersForTest = Function() New List(Of String)()
    End Sub

    Private Sub CheckWindow(folder As String, received As String)
        Dim store As New SettingsStore(Path.Combine(folder, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Try
            Dim tags = Function() String.Join(",", w.PlaceMenuItems(w.LeftHost).Select(Function(m) CStr(m.Tag)))
            w.FoundPrograms = New List(Of FoundProgram)()
            Check("places:network-without-programs", tags() = "place.devices,place.connect", tags())
            w.FoundPrograms = ProgramFinder.Known().Where(Function(p) p.Key = "ipmanager" OrElse p.Key = "sharemanager").
                Select(Function(p) New FoundProgram With {.Program = p, .Copies = New List(Of ProgramCopy) From {
                    New ProgramCopy With {.Path = Path.Combine(folder, p.ExeNames(0))}}}).ToList()
            Check("places:shown-with-programs", tags() = "place.devices,place.connect,place.received", tags())

            Dim before = w.NewReceived()
            Thread.Sleep(50)
            File.WriteAllText(Path.Combine(received, "photo.jpg"), "x")
            File.WriteAllText(Path.Combine(received, "half.part"), "x")
            Dim arrived = w.NewReceived()
            Thread.Sleep(50)
            w.OpenReceived(w.LeftHost)
            Check("places:counter-resets", before = 0 AndAlso arrived = 1 AndAlso w.NewReceived() = 0,
                  String.Format("{0} {1}", before, arrived))

            ' FILEDO-0453: what Commander received itself is in the same number, and each folder has its entry
            Dim own = ReceivedPlace.OwnFolderPath()
            Directory.CreateDirectory(own)
            Dim mine = Path.Combine(own, "sent-to-commander.txt")
            File.WriteAllText(mine, "x")
            Dim both = w.NewReceived()
            Dim entry = w.PlaceMenuItems(w.LeftHost).Single(Function(m) CStr(m.Tag) = "place.received")
            Dim children = String.Join(",", entry.Items.OfType(Of MenuItem)().Select(Function(m) CStr(m.Tag)))
            w.OpenOwnReceived(w.LeftHost)
            Check("places:own-received-counted", both = 1 AndAlso children = "place.received.own,place.received.phone" AndAlso
                  w.NewReceived() = 0, String.Format("{0} {1}", both, children))
            File.Delete(mine)

            w.LeftHost.View.ShowWaking("\\nas\music")
            Check("places:waking-in-one-panel", w.LeftHost.View.MessageState = "waking" AndAlso w.RightHost.View.MessageState <> "waking")

            Dim c = ActionContext.ForSelection(NetworkDevices.Root, {New PanelItem("NAS", 0, DateTime.MinValue, True)}, Nothing)
            Check("places:list-is-not-changed", w.RefusedOnDevices(w.Actions.Find("files.delete"), c) AndAlso
                  w.RefusedOnDevices(w.Actions.Find("files.copy"), c) AndAlso Not w.RefusedOnDevices(w.Actions.Find("nav.into"), c))
        Finally
            w.Close()
        End Try
    End Sub
End Module
