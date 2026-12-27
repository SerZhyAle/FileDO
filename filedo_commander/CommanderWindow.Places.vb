Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization

' The "Network devices" and "Received" places in the window (FILEDO-0448): their drive menu entries,
' each shown only with its program, and the actions the device list does not take.
Partial Public Class CommanderWindow

    Private Const ReceivedSeenSetting As String = "receivedSeenUtc"
    Private Const OwnReceivedSeenSetting As String = "receivedOwnSeenUtc"
    ' How long the menu waits for the counter; a folder that is slower shows no number.
    Private Const CountWaitMs As Integer = 500

    Private Function ProgramCopies(key As String) As List(Of ProgramCopy)
        Dim found = FoundPrograms.FirstOrDefault(Function(f) f.Program IsNot Nothing AndAlso f.Program.Key = key)
        Return If(found Is Nothing, New List(Of ProgramCopy)(), found.Copies)
    End Function

    ' The entries of the two places for one panel's drive menu; empty without their programs.
    Friend Function PlaceMenuItems(host As PanelHost) As List(Of MenuItem)
        Dim items As New List(Of MenuItem)()
        Dim ipManager = ProgramCopies("ipmanager")
        NetworkDevices.ProgramPaths = ipManager.Select(Function(c) c.Path).ToList()
        items.AddRange(NetworkMenuItems(host))
        ' One "Received" entry and one number over Share Manager's folder and Commander's own (FILEDO-0453).
        Dim phone = ProgramCopies("sharemanager").Count > 0
        Dim own = HasOwnReceived()
        If (phone OrElse own) AndAlso DriveBarShows(PanelOptions.DriveBarReceivedSetting) Then
            ' each folder is read once: the menu waits for a slow one only once
            Dim phoneCount = If(phone, NewPhoneReceived(), 0)
            Dim ownCount = If(own, NewOwnReceived(), 0)
            Dim received As New MenuItem() With {
                .Header = CountedHeader(CommanderText.T("received.place", LanguageCode), phoneCount + ownCount), .Tag = "place.received"}
            SetMenuIcon(received, MenuGlyphs.ForRole("place.received"))
            If phone AndAlso own Then
                ' two folders: each is named by the program that fills it
                Dim mine As New MenuItem() With {.Header = CountedHeader("FileDO Commander", ownCount), .Tag = "place.received.own"}
                SetMenuIcon(mine, MenuGlyphs.ForRole("place.received"))
                AddHandler mine.Click, Sub() OpenOwnReceived(host)
                received.Items.Add(mine)
                Dim fromPhone As New MenuItem() With {.Header = CountedHeader("Share Manager", phoneCount), .Tag = "place.received.phone"}
                SetMenuIcon(fromPhone, MenuGlyphs.ForDeviceProduct("phone"))
                AddHandler fromPhone.Click, Sub() OpenReceived(host)
                received.Items.Add(fromPhone)
            ElseIf own Then
                AddHandler received.Click, Sub() OpenOwnReceived(host)
            Else
                AddHandler received.Click, Sub() OpenReceived(host)
            End If
            items.Add(received)
        End If
        ' FILEDO-1532: enabled open place add-ons (built-in phone stays on the drive bar via PhoneDrives).
        For Each def In AddonRegistry.ByKind(AddonKind.Place).
            Where(Function(d) Not d.IsBuiltIn AndAlso Not String.Equals(d.Id, PhoneAddon.AddonId, StringComparison.OrdinalIgnoreCase)).
            OrderBy(Function(d) If(String.IsNullOrWhiteSpace(d.PlaceLabel), d.Name, d.PlaceLabel), StringComparer.CurrentCultureIgnoreCase).
            ThenBy(Function(d) d.Id, StringComparer.OrdinalIgnoreCase)
            Dim addonDef = def
            Dim label = If(String.IsNullOrWhiteSpace(addonDef.PlaceLabel), addonDef.Name, addonDef.PlaceLabel)
            Dim mi As New MenuItem() With {
                .Header = label.Replace("_", "__"),
                .Tag = "place.addon." & addonDef.Id
            }
            SetMenuIcon(mi, MenuGlyphs.ForRole("place.addon"))
            AddHandler mi.Click, Sub() OpenPlace(host, AddonPlace.PathOf(addonDef.Id))
            items.Add(mi)
        Next
        Return items
    End Function

    ' The local network (FILEDO-0582): the device list and a computer by its name. Needs no other program.
    Private Function NetworkMenuItems(host As PanelHost) As List(Of MenuItem)
        ' a search that ends later adds its computers to the panels still showing the list
        NetworkDevices.ScanDone = Sub() Dispatcher.BeginInvoke(
            Sub()
                For Each shown In {LeftHost, RightHost}
                    If String.Equals(shown.View.Folder, NetworkDevices.Root, StringComparison.OrdinalIgnoreCase) Then shown.View.Retry()
                Next
            End Sub)
        Dim devices As New MenuItem() With {.Header = CommanderText.T("net.place", LanguageCode), .Tag = "place.devices"}
        SetMenuIcon(devices, MenuGlyphs.ForRole("place.devices"))
        AddHandler devices.Click, Sub() OpenNetworkDevices(host)
        Dim connect As New MenuItem() With {.Header = CommanderText.T("net.connect", LanguageCode), .Tag = "place.connect"}
        SetMenuIcon(connect, MenuGlyphs.ForRole("place.connect"))
        AddHandler connect.Click, Sub() AskForComputer(host)
        ' FILEDO-0457: the device list can leave the drive bar; asking for a computer by name stays.
        If Not DriveBarShows(PanelOptions.DriveBarNetworkSetting) Then Return New List(Of MenuItem) From {connect}
        Return New List(Of MenuItem) From {devices, connect}
    End Function

    Private Sub OpenNetworkDevices(host As PanelHost)
        OpenPlace(host, NetworkDevices.Root)
        NetworkDevices.Computers(TimeSpan.Zero, Threading.CancellationToken.None)
        If NetworkDevices.Scanning Then ShowNote(host, CommanderText.T("net.searching", LanguageCode))
    End Sub

    Private Sub AskForComputer(host As PanelHost)
        Dim path = ComputerPath(MaskPrompt.Ask(Me, "net.connect", "", LanguageCode, AddressOf Role, labelKey:="net.connect.title"))
        If path IsNot Nothing Then OpenPlace(host, path)
    End Sub

    ' "szamedia", "//szamedia" or "\\szamedia\films" as a network path; Nothing for an empty answer.
    Friend Shared Function ComputerPath(typed As String) As String
        Dim name = If(typed, "").Trim().Replace("/"c, "\"c).Trim("\"c)
        Return If(name.Length = 0, Nothing, "\\" & name)
    End Function

    Private Shared Function CountedHeader(name As String, count As Integer) As String
        Return If(count > 0, name & " (" & count.ToString(CultureInfo.CurrentCulture) & ")", name)
    End Function

    ' Commander's own folder has a place once this PC is signed in, or once something is in it.
    Private Shared Function HasOwnReceived() As Boolean
        Try
            Dim folder = ReceivedPlace.OwnFolderPath()
            If IO.Directory.Exists(folder) AndAlso IO.Directory.EnumerateFiles(folder).Any() Then Return True
            Return CommanderExchange.State() <> ExchangeState.SignedOut
        Catch ex As Exception When TypeOf ex Is IO.IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is InvalidOperationException
            Return False
        End Try
    End Function

    Private Sub OpenPlace(host As PanelHost, folder As String)
        SetActive(host Is RightHost)
        host.NavigateTo(folder)
    End Sub

    Friend Sub OpenReceived(host As PanelHost)
        MarkReceivedSeen()
        OpenPlace(host, ReceivedPlace.FolderPath())
    End Sub

    Friend Sub OpenOwnReceived(host As PanelHost)
        Dim folder = ReceivedPlace.OwnFolderPath()
        Try
            IO.Directory.CreateDirectory(folder)
        Catch ex As Exception When TypeOf ex Is IO.IOException OrElse TypeOf ex Is UnauthorizedAccessException
            ' the panel says why the folder cannot be read
        End Try
        MarkSeen(OwnReceivedSeenSetting)
        OpenPlace(host, folder)
    End Sub

    ' The one counter of the "Received" place: Share Manager's folder (only with the program) and Commander's own.
    Friend Function NewReceived() As Integer
        Return If(ProgramCopies("sharemanager").Count > 0, NewPhoneReceived(), 0) + NewOwnReceived()
    End Function

    ' Everything in Commander's own folder was sent to it, so before the first look all of it is new.
    Private Function NewOwnReceived() As Integer
        Dim seen As DateTime
        If Not DateTime.TryParse(_store.PcPart.GetString(OwnReceivedSeenSetting, ""), CultureInfo.InvariantCulture,
                                 DateTimeStyles.RoundtripKind, seen) Then seen = DateTime.MinValue
        Return CountWithin(ReceivedPlace.OwnFolderPath(), seen)
    End Function

    Private Shared Function CountWithin(folder As String, seen As DateTime) As Integer
        Dim count = Task.Run(Function() ReceivedPlace.CountSince(folder, seen))
        Return If(count.Wait(CountWaitMs), count.Result, 0)
    End Function

    ' The files that arrived since the place was last opened; the first look only sets that moment.
    Private Function NewPhoneReceived() As Integer
        Dim seen As DateTime
        If Not DateTime.TryParse(_store.PcPart.GetString(ReceivedSeenSetting, ""), CultureInfo.InvariantCulture,
                                 DateTimeStyles.RoundtripKind, seen) Then
            MarkReceivedSeen()
            Return 0
        End If
        Return CountWithin(ReceivedPlace.FolderPath(), seen)
    End Function

    Private Sub MarkReceivedSeen()
        MarkSeen(ReceivedSeenSetting)
    End Sub

    Private Sub MarkSeen(setting As String)
        _store.PcPart.SetString(setting, DateTime.UtcNow.ToString("o", CultureInfo.InvariantCulture))
        Try
            _store.PcPart.Save()
        Catch
            ' A settings folder that cannot be written only means the counter starts again next time.
        End Try
    End Sub

    ' What works on a row's file or writes into the panel: the device list has only places to open.
    Private Shared ReadOnly NotOnDevices As String() = {
        "files.copy", "files.copyBackground", "files.copyQueue", "file.view", "file.print", "file.properties",
        "folder.newFromCursor", "clip.copy", "app.console", "app.powershell", "menu.user", "panel.explorer", "app.openExplorer", "app.openTotalCommander"}
    ' What writes into the other panel's folder.
    Private Shared ReadOnly IntoOtherPanel As String() = {
        "files.copy", "files.copyBackground", "files.copyQueue", "files.move", "files.moveBackground", "files.moveQueue",
        "folder.newInTarget", "arc.pack", "arc.packMove", "arc.unpack", "tool.backup", "files.offload", "file.shortcut"}

    ' FILEDO-1652: the same rule for the list of what a linked device offers.
    Friend Shared Function LinkedListRefuses(actionId As String, folder As String, otherFolder As String) As Boolean
        Return (DevicePlace.IsListPath(folder) AndAlso (ChangesInPlace.Contains(actionId) OrElse NotOnDevices.Contains(actionId))) OrElse
               (DevicePlace.IsListPath(otherFolder) AndAlso IntoOtherPanel.Contains(actionId))
    End Function

    Friend Function RefusedOnDevices(action As CommanderAction, c As ActionContext) As Boolean
        If action Is Nothing Then Return False
        If LinkedListRefuses(action.Id, c.Folder, c.OtherHost?.View.Folder) Then
            ShowNote(If(c.Host, ActiveHost), ExchangeTexts.T("exch.linked.onlyOpened", LanguageCode))
            Return True
        End If
        Dim here = NetworkDevices.IsDevicesPath(c.Folder) AndAlso
                   (ChangesInPlace.Contains(action.Id) OrElse NotOnDevices.Contains(action.Id))
        Dim there = c.OtherHost IsNot Nothing AndAlso IntoOtherPanel.Contains(action.Id) AndAlso
                    NetworkDevices.IsDevicesPath(c.OtherHost.View.Folder)
        If Not here AndAlso Not there Then Return False
        ShowNote(If(c.Host, ActiveHost), CommanderText.T("net.onlyOpened", LanguageCode))
        Return True
    End Function
End Class
