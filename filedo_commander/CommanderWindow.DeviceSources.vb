Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation

' What the "Devices" button shows besides the network and the account's own devices (FILEDO-1149): FileDO's virtual
' disks, and the devices Share Manager knows. Both lists are asked for when the menu is built and fill in behind it,
' so the menu never waits.
Partial Public Class CommanderWindow

    ' The two entries, each only where it has something to offer.
    Private Function DeviceSourceItems(host As PanelHost) As List(Of MenuItem)
        Dim items As New List(Of MenuItem)()
        Dim disks = DiskMenuItem(host, opens:=True)
        If disks IsNot Nothing Then items.Add(disks)
        ' Signed in, the account's devices are in this menu already.
        If CurrentState() <> ExchangeState.SignedIn Then
            Dim manager = ShareManagerMenuItem(host)
            If manager IsNot Nothing Then items.Add(manager)
        End If
        Return items
    End Function

    ' The devices of the account Share Manager is signed in to; Nothing without the program.
    Friend Function ShareManagerMenuItem(host As PanelHost) As MenuItem
        Dim owner = FoundProgramByKey("sharemanager")
        Dim exe = owner?.ExeForVerb("exchange devices")
        If String.IsNullOrEmpty(exe) OrElse Not IsProgramShown(owner.Program.Key) Then Return Nothing
        Dim top As New MenuItem() With {.Header = owner.Program.Name, .Tag = "place.sharemanager"}
        SetMenuIcon(top, MenuGlyphs.ForRole("place.sharemanager"))
        top.Items.Add(New MenuItem() With {.Header = TT("vd.reading"), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("exchange devices")
        Dim passResult = owner.Probe.ResultVerbs.Contains("exchange devices")
        RunProgramWork(
            Function() If(CheckRestrictedSwitchStatus(owner, "exchange devices", ""),
                          CallProgramVerb(owner, "exchange devices", exe, New List(Of String) From {"exchange", "devices"}, passJson, passResult, "")),
            Sub(reply) FillShareManagerMenu(top, host, owner, reply))
        Return top
    End Function

    Private Sub FillShareManagerMenu(top As MenuItem, host As PanelHost, owner As FoundProgram, reply As ProgramCallReply)
        top.Items.Clear()
        Dim devices = If(reply.Ok, ProgramFunctionsExtra.ParseShareDevices(reply.Data), New List(Of ShareDeviceInfo)())
        If devices.Count = 0 Then
            Dim why = If(reply.Ok, TT("prog.share.noDevices"),
                         If(reply.Refusal = ProgramRefusalKind.SwitchOff, ProgramFunctions.SwitchRefusalLine(owner, LanguageCode), reply.Message))
            If why.Length > 0 Then top.Items.Add(New MenuItem() With {.Header = why.Replace("_", "__"), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
            top.Items.Add(MenuEntry(ActionTexts.ActionName("prog.sharemanager.open", LanguageCode),
                                    Sub() RunAction(Actions.Find("prog.sharemanager.open"), CurrentContext()),
                                    MenuGlyphs.ForAction("prog.sharemanager.open")))
            Return
        End If
        Dim entries = devices.Select(Function(d) ShareManagerDevice(d, host, owner)).ToList()
        MenuGrouping.AddPartitioned(top.Items, entries, LanguageCode, owner.Program.Name, MenuItemBudget(), MenuIconFactory(MenuGlyphs.ForRole("place.sharemanager")))
    End Sub

    Private Function ShareManagerDevice(device As ShareDeviceInfo, host As PanelHost, owner As FoundProgram) As MenuItem
        Dim program = CommanderExchange.ProgramName(device.Product, LanguageCode)
        Dim line = CommanderExchange.DeviceLine(New ExchangeDeviceRow With {
            .Name = device.Name, .Product = device.Product, .Presence = If(device.Online, "online", "offline")}, LanguageCode)
        Dim item As New MenuItem() With {.Header = line.Replace("_", "__"), .ToolTip = program, .Tag = device}
        SetMenuIcon(item, MenuGlyphs.ForDeviceProduct(device.Product))
        AutomationProperties.SetName(item, line)
        ' A Windows PC goes by the same name on the local network; a default name carries the program after it.
        Dim computer = ExchangeDeviceName.HostPart(device.Name)
        Dim place = If(device.Product.EndsWith("-windows", StringComparison.OrdinalIgnoreCase) AndAlso IsComputerName(computer),
                       ComputerPath(computer), Nothing)
        If place IsNot Nothing Then item.Items.Add(MenuEntry(TF("net.openComputer", place), Sub() OpenPlace(host, place), MenuGlyphs.ForRole("exch.folder")))
        If owner.Offers("prog.sharemanager.send") Then
            item.Items.Add(MenuEntry(ExchangeTexts.T("exch.send.selection", LanguageCode), Sub() SendThroughShareManager(owner, device), MenuGlyphs.ForRole("exch.send")))
        End If
        item.IsEnabled = item.Items.Count > 0
        Return item
    End Function

    Friend Shared Function IsComputerName(name As String) As Boolean
        Return name.Length > 0 AndAlso name.Length <= 63 AndAlso name.All(Function(c) Char.IsLetterOrDigit(c) OrElse c = "-"c OrElse c = "_"c)
    End Function

    Private Sub SendThroughShareManager(owner As FoundProgram, device As ShareDeviceInfo)
        Dim c = CurrentContext()
        Dim refusal = SendRefusal(c)
        If refusal <> "" Then
            ShowNote(ActiveHost, ExchangeTexts.T(refusal, LanguageCode))
            Return
        End If
        If c.Paths.Count > ProgramFunctionsExtra.MaxShareSendFiles OrElse c.Paths.Any(AddressOf IO.Directory.Exists) Then
            ShowNote(ActiveHost, String.Format(Globalization.CultureInfo.CurrentCulture, TT("prog.share.filesOnly"), ProgramFunctionsExtra.MaxShareSendFiles))
            Return
        End If
        Dim payload = ProgramFunctionsExtra.BuildShareSendJob(owner, device, c.Paths, LanguageCode)
        If payload IsNot Nothing Then StartProgramJob(owner, payload, c.Paths, JobChoice.Now_(), c.Folder)
    End Sub
End Class
