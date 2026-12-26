Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Controls.Primitives
Imports System.Windows.Automation

' The account's devices in the window (FILEDO-0451): a "Devices" button at the end of each drive bar and a
' section at the end of the drive menu (Alt+F1 / Alt+F2). Signed out, the section offers the sign-in; signed in,
' it lists the devices (online first, this PC marked), each with its own window and right-click entries, and the
' sign-out; when the sign-in no longer works it says why in plain words and offers to sign in again.
Partial Public NotInheritable Class CommanderWindow

    Private ReadOnly _deviceWindows As New Dictionary(Of String, ExchangeDeviceWindow)(StringComparer.Ordinal)
    Private _exchangeNote As String = ""
    Private _replacedShown As Boolean
    Private _receiveTimer As Threading.DispatcherTimer

    Private Sub AttachExchange()
        ' FILEDO-0457: the button leaves the drive bar when the owner turned it off.
        LeftHost.ExtraDriveButton = Function() If(DriveBarShows(PanelOptions.DriveBarDevicesSetting), DevicesButton(LeftHost), Nothing)
        RightHost.ExtraDriveButton = Function() If(DriveBarShows(PanelOptions.DriveBarDevicesSetting), DevicesButton(RightHost), Nothing)
        AddHandler CommanderExchange.Changed, AddressOf OnExchangeChanged
        Attach("devices.send", Sub(c) SendSelectionToDevice(c))
        Attach("devices.publishFolder", Sub(c) PublishFolder(c))
        AttachDeviceFolders()
        ' FILEDO-0453: files sent to Commander are taken while its window is open.
        AddHandler Loaded, Sub() StartReceiving()
        ' FILEDO-0455: commands from the account's devices, only while the person turned it on.
        AddHandler Loaded, Sub() RestartTakingCommands()
        ' FILEDO-0571: this PC's record on Google Drive, rewritten every ttl/3 while the window is open.
        AddHandler Loaded, Sub() StartDriveRecords()
        AddHandler ExchangePublish.RolesChanged, AddressOf OnPublishRolesChanged
        AddHandler Closed, Sub()
                               _receiveTimer?.Stop()
                               _driveRecordsTimer?.Stop()
                               StopTakingCommands()
                               RemoveHandler ExchangePublish.RolesChanged, AddressOf OnPublishRolesChanged
                               ' a window made anew by a settings change keeps the folders served
                               If Application.Current Is Nothing OrElse Not Application.Current.Windows.OfType(Of CommanderWindow)().Any(Function(other) other IsNot Me) Then ExchangePublish.StopForExit()
                               RemoveHandler CommanderExchange.Changed, AddressOf OnExchangeChanged
                               For Each w In _deviceWindows.Values.ToList()
                                   w.Close()
                               Next
                           End Sub
        ' a signed-in PC reads its device list once at start, off the window's thread
        Task.Run(Sub()
                     Try
                         If CommanderExchange.Entry() IsNot Nothing Then CommanderExchange.RefreshSoon()
                     Catch
                         ' the kit could not read its store: the menu offers the sign-in
                     End Try
                 End Sub)
    End Sub

    Private Sub RestorePublishing()
        Task.Run(Async Function()
                     Try
                         Await ExchangePublish.RestoreAsync()
                     Catch
                         ' the next pass tries again; the window goes on
                     End Try
                 End Function)
    End Sub

    ' A new role reaches the server with a new connection.
    Private Sub OnPublishRolesChanged(sender As Object, e As EventArgs)
        Dispatcher.BeginInvoke(Sub() RestartTakingCommands())
    End Sub

    ' A pass now and then one every half minute; a PC that is not signed in does nothing.
    Private Sub StartReceiving()
        If _receiveTimer IsNot Nothing Then Return
        _receiveTimer = New Threading.DispatcherTimer(Threading.DispatcherPriority.Background, Dispatcher) With {
            .Interval = TimeSpan.FromSeconds(ExchangeReceive.IntervalSeconds)}
        AddHandler _receiveTimer.Tick, Sub() ReceiveFromDevices()
        _receiveTimer.Start()
        ReceiveFromDevices()
    End Sub

    Private Async Sub ReceiveFromDevices()
        ReceiveFromDrive()
        ' FILEDO-1433: published folders are announced again, at start and while the server has not been told.
        RestorePublishing()
        Dim report = Await Task.Run(Function() ExchangeReceive.RunOnceAsync())
        If report Is Nothing OrElse report.Paths.Count = 0 Then Return
        ShowNote(ActiveHost, ExchangeReceive.NoteText(report, LanguageCode))
    End Sub

    Private Sub OnExchangeChanged(sender As Object, e As EventArgs)
        Dispatcher.BeginInvoke(Sub()
                                   Dim reason = CommanderExchange.AsksAgainReason
                                   Dim note = If(reason.HasValue, CommanderExchange.AsksAgainText(reason.Value, LanguageCode), "")
                                   ' the "asks again" words are shown once when they first appear
                                   If note <> "" AndAlso note <> _exchangeNote Then ShowNote(ActiveHost, note)
                                   _exchangeNote = note
                                   Dim replaced = CommanderExchange.SessionReplaced
                                   If replaced AndAlso Not _replacedShown Then ShowNote(ActiveHost, ExchangeTexts.T("exch.session.replaced", LanguageCode))
                                   _replacedShown = replaced
                               End Sub)
    End Sub

    ' The drive bar's "Devices" button: a click or a right-click opens the devices section.
    Private Function DevicesButton(host As PanelHost) As UIElement
        Dim b As New Button() With {
            .Content = ExchangeTexts.T("exch.button", LanguageCode), .Padding = New Thickness(6, 0, 6, 0), .Margin = New Thickness(6, 0, 0, 0),
            .Focusable = False, .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border"),
            .ToolTip = ExchangeTexts.T("exch.devices", LanguageCode)}
        AutomationProperties.SetName(b, ExchangeTexts.T("exch.devices", LanguageCode))
        AddHandler b.Click, Sub()
                                b.ContextMenu = DevicesMenu(host)
                                ShowAt(b.ContextMenu, b, PlacementMode.Bottom)
                            End Sub
        ' the right-click menu is built as it opens, so it shows the list as it is now
        AddHandler b.ContextMenuOpening, Sub(s, e) b.ContextMenu = DevicesMenu(host)
        b.ContextMenu = New ContextMenu()
        Return b
    End Function

    Friend Function DevicesMenu(host As PanelHost) As ContextMenu
        Dim menu As New ContextMenu()
        AutomationProperties.SetName(menu, ExchangeTexts.T("exch.devices", LanguageCode))
        ' FILEDO-0582: the local network is where the owner looks for "devices" too
        Dim networkEntries = NetworkMenuItems(host)
        Dim exchangeEntries = ExchangeMenuItems(host)
        Dim sources = DeviceSourceItems(host)
        For Each source In sources
            menu.Items.Add(source)
        Next
        If sources.Count > 0 Then menu.Items.Add(New Separator())
        If sources.Count + networkEntries.Count + MenuGrouping.CountSelectable(exchangeEntries) <= MenuGrouping.MaxFlatItems Then
            For Each networkEntry In networkEntries
                menu.Items.Add(networkEntry)
            Next
            menu.Items.Add(New Separator())
            For Each sectionEntry In exchangeEntries
                menu.Items.Add(sectionEntry)
            Next
            Return menu
        End If
        If networkEntries.Count > 0 Then
            Dim netTitle = CommanderText.T("menu.group.network", LanguageCode)
            menu.Items.Add(MenuGrouping.MakeGroup(netTitle, MenuGrouping.PartitionItems(networkEntries, LanguageCode, netTitle).Cast(Of Control)()))
        End If
        PopulateExchangeSubmenu(menu.Items, host, MenuGrouping.MaxFlatItems - MenuGrouping.CountSelectable(menu.Items))
        Return menu
    End Function

    ' Populates an exchange section in a grouped menu (DevicesMenu or BuildDriveMenu), keeping every level < 10.
    Friend Sub PopulateExchangeSubmenu(target As ItemCollection, host As PanelHost, Optional maxItems As Integer = MenuGrouping.MaxFlatItems)
        Dim state = CurrentState()
        Dim statusNotices As New List(Of Control)()
        Dim accountActions As New List(Of MenuItem)()
        If state = ExchangeState.SignedOut Then
            accountActions.Add(MenuEntry(ExchangeTexts.T("exch.signIn", LanguageCode), Sub() SignInToDevices("")))
        ElseIf state = ExchangeState.AsksAgain Then
            Dim reason = CommanderExchange.AsksAgainText(If(CommanderExchange.AsksAgainReason, ExchangeKitSignInRequiredReason.TokenNotAccepted), LanguageCode)
            Dim again = MenuEntry(ExchangeTexts.T("exch.signInAgain", LanguageCode), Sub() SignInToDevices(reason))
            again.ToolTip = reason
            accountActions.Add(again)
        Else
            CommanderExchange.RefreshSoon()
            RefreshDeviceFoldersSoon()
            Dim rows = CommanderExchange.Devices()
            If CommanderExchange.SessionReplaced Then statusNotices.Add(ReplacedNotice())
            If CommanderExchange.LastUnreachable Then
                statusNotices.Add(New MenuItem() With {.Header = ExchangeTexts.T("exch.unreachable", LanguageCode), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
            ElseIf rows.Count = 0 AndAlso CommanderDriveExchange.Devices.Count = 0 Then
                statusNotices.Add(New MenuItem() With {.Header = ExchangeTexts.T("exch.loading", LanguageCode), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
            End If
        End If
        Dim deviceItems = AccountDevices(state).Select(Function(d) DeviceItem(d, host)).ToList()
        Dim shareItems = If(state = ExchangeState.SignedIn, ShareMenuItems().OfType(Of MenuItem)().ToList(), New List(Of MenuItem)())
        accountActions.Add(ExternalControlMenuItem())
        If state <> ExchangeState.SignedOut Then
            accountActions.Add(MenuEntry(ExchangeTexts.T("exch.signOut", LanguageCode), Sub() SignOutOfDevices()))
        End If
        Dim driveActions = DriveMenuItems().OfType(Of MenuItem)().ToList()

        For Each notice In statusNotices
            target.Add(notice)
        Next
        Dim total = deviceItems.Count + shareItems.Count + accountActions.Count + driveActions.Count
        If total <= maxItems Then
            For Each mi In deviceItems
                target.Add(mi)
            Next
            For Each mi In shareItems
                target.Add(mi)
            Next
            For Each mi In accountActions
                target.Add(mi)
            Next
            If driveActions.Count > 0 Then
                target.Add(New Separator())
                For Each mi In driveActions
                    target.Add(mi)
                Next
            End If
            Return
        End If

        If deviceItems.Count > 0 Then
            Dim devTitle = ExchangeTexts.T("exch.devices", LanguageCode)
            target.Add(MenuGrouping.MakeGroup(devTitle, MenuGrouping.PartitionItems(deviceItems, LanguageCode, devTitle).Cast(Of Control)()))
        End If
        If shareItems.Count > 0 Then
            Dim shareTitle = CommanderText.T("menu.group.deviceShare", LanguageCode)
            target.Add(MenuGrouping.MakeGroup(shareTitle, MenuGrouping.PartitionItems(shareItems, LanguageCode, shareTitle).Cast(Of Control)()))
        End If
        Dim tailActions = accountActions.Concat(driveActions).ToList()
        If tailActions.Count > 0 Then
            If target.Count > 0 Then target.Add(New Separator())
            MenuGrouping.AddPartitioned(target, tailActions, LanguageCode, CommanderText.T("menu.group.manage", LanguageCode))
        End If
    End Sub

    ' The devices section of a menu, in order: the heading, then the sign-in or the devices and the sign-out, then the
    ' Google Drive sign-in or sign-out when this build carries a Drive client (FILEDO-0570).
    Friend Function ExchangeMenuItems(host As PanelHost) As List(Of Control)
        Dim items = DeviceMenuItems(host)
        items.AddRange(DriveMenuItems())
        Return items
    End Function

    Private Function DriveMenuItems() As List(Of Control)
        Dim items As New List(Of Control)()
        Dim keys = CommanderDrive.MenuKeys(CommanderDrive.IsConfigured, CommanderDrive.IsSignedIn())
        If keys.Length = 0 Then Return items
        items.Add(New Separator())
        For Each key In keys
            Dim k = key
            Dim entry = MenuEntry(ExchangeTexts.T(k, LanguageCode), Sub()
                                                                       If k = "drive.signOut" Then SignOutOfDrive() Else SignInToDrive()
                                                                   End Sub)
            If k = "drive.signIn" AndAlso CommanderDrive.SigningIn Then entry.IsEnabled = False
            items.Add(entry)
        Next
        Return items
    End Function

    Private Async Sub SignInToDrive()
        ShowNote(ActiveHost, ExchangeTexts.T("drive.waiting", LanguageCode))
        Dim lang = LanguageCode
        Dim outcome = Await Task.Run(Function() CommanderDrive.SignInAsync(lang))
        If Not outcome.HasValue Then Return
        ShowNote(ActiveHost, CommanderDrive.OutcomeText(outcome.Value, LanguageCode))
        If outcome.Value = ExchangeKitDriveSignInOutcome.Signed Then
            CommanderDriveExchange.Reset()
            StartDriveChannel()
        End If
    End Sub

    Private Async Sub SignOutOfDrive()
        Await Task.Run(Function() CommanderDrive.SignOutAsync())
        CommanderDriveExchange.Reset()
        ShowNote(ActiveHost, ExchangeTexts.T("drive.signedOut", LanguageCode))
    End Sub

    ' The heading, the server's sign-in or sign-out, and between them one entry per device of either channel.
    Private Function DeviceMenuItems(host As PanelHost) As List(Of Control)
        Dim items As New List(Of Control)()
        items.Add(New MenuItem() With {.Header = ExchangeTexts.T("exch.devices", LanguageCode), .IsEnabled = False, .FontWeight = FontWeights.SemiBold})
        Dim state As ExchangeState
        Try
            state = CommanderExchange.State()
        Catch ex As Exception When TypeOf ex Is IO.IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is InvalidOperationException
            state = ExchangeState.SignedOut
        End Try
        If state = ExchangeState.SignedOut Then
            items.Add(MenuEntry(ExchangeTexts.T("exch.signIn", LanguageCode), Sub() SignInToDevices("")))
        ElseIf state = ExchangeState.AsksAgain Then
            Dim reason = CommanderExchange.AsksAgainText(If(CommanderExchange.AsksAgainReason, ExchangeKitSignInRequiredReason.TokenNotAccepted), LanguageCode)
            Dim again = MenuEntry(ExchangeTexts.T("exch.signInAgain", LanguageCode), Sub() SignInToDevices(reason))
            again.ToolTip = reason
            items.Add(again)
        Else
            CommanderExchange.RefreshSoon()
            RefreshDeviceFoldersSoon()
            Dim rows = CommanderExchange.Devices()
            If CommanderExchange.SessionReplaced Then items.Add(ReplacedNotice())
            If CommanderExchange.LastUnreachable Then
                items.Add(New MenuItem() With {.Header = ExchangeTexts.T("exch.unreachable", LanguageCode), .IsEnabled = False})
            ElseIf rows.Count = 0 AndAlso CommanderDriveExchange.Devices.Count = 0 Then
                items.Add(New MenuItem() With {.Header = ExchangeTexts.T("exch.loading", LanguageCode), .IsEnabled = False})
            End If
        End If
        ' FILEDO-0572: the server's devices and the Google Drive ones, joined by device id.
        For Each d In AccountDevices(state)
            items.Add(DeviceItem(d, host))
        Next
        If state = ExchangeState.SignedIn Then items.AddRange(ShareMenuItems())
        items.Add(ExternalControlMenuItem())
        If state <> ExchangeState.SignedOut Then items.Add(MenuEntry(ExchangeTexts.T("exch.signOut", LanguageCode), Sub() SignOutOfDevices()))
        Return items
    End Function

    Private Function ReplacedNotice() As MenuItem
        Dim text = ExchangeTexts.T("exch.session.replaced", LanguageCode)
        Dim notice As New MenuItem() With {
            .Header = New TextBlock() With {.Text = text, .TextWrapping = TextWrapping.Wrap, .MaxWidth = 360},
            .IsEnabled = False, .Tag = MenuGrouping.HeadingTag}
        AutomationProperties.SetName(notice, text)
        Return notice
    End Function

    ' The server's rows count only while the sign-in works.
    Private Shared Function AccountDevices(state As ExchangeState) As List(Of AccountDevice)
        Dim rows = If(state = ExchangeState.SignedIn, CommanderExchange.Devices(), New List(Of ExchangeDeviceRow)())
        Return DeviceMerge.Merge(rows, CommanderDriveExchange.Devices, Not CommanderExchange.LastUnreachable)
    End Function

    Friend Shared Function CurrentState() As ExchangeState
        Try
            Return CommanderExchange.State()
        Catch ex As Exception When TypeOf ex Is IO.IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is InvalidOperationException
            Return ExchangeState.SignedOut
        End Try
    End Function

    Private Shared Function MenuEntry(header As String, act As Action) As MenuItem
        Dim mi As New MenuItem() With {.Header = header.Replace("_", "__")}
        AddHandler mi.Click, Sub() act()
        Return mi
    End Function

    ' One device: a click opens its window; its sub-menu holds what the channels that reach it offer. A device only
    ' Google Drive knows takes files and nothing else.
    Private Function DeviceItem(d As AccountDevice, host As PanelHost) As MenuItem
        Dim row = d.ServerRow
        Dim line = DeviceMerge.Line(d, LanguageCode)
        Dim tip = CommanderExchange.ProgramName(d.Product, LanguageCode)
        If d.ViaDriveOnly Then tip &= " - " & ExchangeTexts.T("gd.label.full", LanguageCode)
        Dim mi As New MenuItem() With {.Header = line.Replace("_", "__"), .ToolTip = tip}
        AutomationProperties.SetName(mi, line)
        If row IsNot Nothing Then
            mi.Items.Add(MenuEntry(ExchangeTexts.T("exch.open", LanguageCode), Sub() OpenDeviceWindow(row)))
            ' FILEDO-0452: the folders the device publishes open in this panel.
            Dim folderEntries = DeviceFolderEntries(row, host)
            Dim extrasCount = 1 + If(d.SendRoute <> DeviceSendRoute.None, 1, 0) + If(Not row.IsThisDevice, 1, 0)
            If folderEntries.Count + extrasCount <= MenuGrouping.MaxFlatItems Then
                For Each folderEntry In folderEntries
                    mi.Items.Add(folderEntry)
                Next
            Else
                Dim folderTitle = CommanderText.T("menu.group.sharedFolders", LanguageCode)
                mi.Items.Add(MenuGrouping.MakeGroup(folderTitle, MenuGrouping.PartitionItems(folderEntries, LanguageCode, folderTitle).Cast(Of Control)()))
            End If
        End If
        If d.SendRoute <> DeviceSendRoute.None Then
            mi.Items.Add(MenuEntry(ExchangeTexts.T("exch.send.selection", LanguageCode), Sub() SendByRoute(d, CurrentContext())))
        End If
        If row IsNot Nothing AndAlso Not row.IsThisDevice Then mi.Items.Add(MenuEntry(ExchangeTexts.T("exch.cmd.open", LanguageCode), Sub() OpenDeviceCommands(row)))
        mi.IsEnabled = mi.Items.Count > 0
        Return mi
    End Function

    Private Sub SendByRoute(d As AccountDevice, c As ActionContext)
        If d.SendRoute = DeviceSendRoute.Drive Then
            SendThroughDrive(d.DriveDevice, c)
        ElseIf d.SendRoute = DeviceSendRoute.Server Then
            SendToDevice(d.ServerRow, c)
        End If
    End Sub

    Friend Sub OpenDeviceWindow(row As ExchangeDeviceRow)
        Dim open As ExchangeDeviceWindow = Nothing
        If _deviceWindows.TryGetValue(row.DeviceId, open) Then
            open.Activate()
            Return
        End If
        Dim send As Action = Nothing
        Dim merged = DeviceMerge.Merge({row}, CommanderDriveExchange.Devices, Not CommanderExchange.LastUnreachable).First(Function(d) d.ServerRow Is row)
        If merged.SendRoute <> DeviceSendRoute.None Then send = Sub() SendByRoute(merged, CurrentContext())
        Dim folders = DeviceSessions.FoldersOf(row.DeviceId).Select(
            Function(f) Tuple.Create(FolderLine(f), If(f.CanOpen, New Action(Sub() OpenDeviceFolder(ActiveHost, f)), Nothing))).ToList()
        Dim commands As Action = If(row.IsThisDevice, Nothing, New Action(Sub() OpenDeviceCommands(row)))
        Dim publishing = If(row.IsThisDevice, PublishViews.ThisPcSection(LanguageCode, AddressOf Role), Nothing)
        Dim w As New ExchangeDeviceWindow(row, LanguageCode, AddressOf Role, send, folders, commands, ClipboardActions(), publishing) With {.Owner = Me, .FontFamily = FontFamily}
        _deviceWindows(row.DeviceId) = w
        AddHandler w.Closed, Sub() _deviceWindows.Remove(row.DeviceId)
        w.Show()
    End Sub

    ' ---- publishing a folder (FILEDO-1434) --------------------------------------------------------

    ' The one selected folder, else the panel's own folder.
    Private Shared Function PublishTarget(c As ActionContext) As String
        If c Is Nothing Then Return ""
        If c.Items.Count = 1 AndAlso c.Items(0).IsFolder Then Return c.Paths(0)
        Return If(c.Folder, "")
    End Function

    ' The folder's right-click entry: only for a local folder of a signed-in PC.
    Friend Function PublishMenuExtra(c As ActionContext) As Tuple(Of String, Action)
        If c Is Nothing OrElse c.Items.Count <> 1 OrElse Not c.Items(0).IsFolder Then Return Nothing
        If CurrentState() <> ExchangeState.SignedIn Then Return Nothing
        If Not ExchangePublish.IsPublishable(c.Paths(0), CommanderExchange.SecretsDirectory()) Then Return Nothing
        Return Tuple.Create(ActionTexts.ActionName("devices.publishFolder", LanguageCode), New Action(Sub() PublishFolder(c)))
    End Function

    ' Warning first while publishing is off, then the name and PIN; cancelling either leaves everything as it was.
    Private Async Sub PublishFolder(c As ActionContext)
        Dim host = If(c.Host, ActiveHost)
        Dim lang = LanguageCode
        Try
            Dim folder = PublishTarget(c)
            Dim refusal As PublishOutcome? = Nothing
            If CurrentState() <> ExchangeState.SignedIn Then
                refusal = PublishOutcome.NotSignedIn
            ElseIf Not ExchangePublish.IsPublishable(folder, CommanderExchange.SecretsDirectory()) Then
                refusal = PublishOutcome.NotALocalFolder
            End If
            If refusal.HasValue Then
                ShowNote(host, PublishViews.OutcomeText(refusal.Value, "", lang))
                Return
            End If
            Dim wasOn = ExchangePublish.IsOn()
            If Not wasOn AndAlso Not PublishViews.AskTurnOn(Me, lang, AddressOf Role) Then Return
            Dim name = ""
            Dim pin = ""
            If Not PublishViews.AskFolder(Me, folder, lang, AddressOf Role, name, pin) Then Return
            Dim report = Await Task.Run(Async Function()
                                            If Not wasOn Then Await ExchangePublish.SetOnAsync(True)
                                            Return Await ExchangePublish.PublishAsync(folder, pin, displayName:=name)
                                        End Function)
            Dim shown = If(name <> "", name, IO.Path.GetFileName(IO.Path.TrimEndingDirectorySeparator(folder)))
            ShowNote(host, PublishViews.OutcomeText(report.Outcome, shown, lang))
        Catch
            ShowNote(host, ExchangeTexts.T("exch.pub.failed", lang))
        End Try
    End Sub

    ' ---- sending the selection (FILEDO-0453) ------------------------------------------------------

    ' At most this many devices are named in the file's right-click menu; the command list shows them all.
    Private Const MenuTargets As Integer = 10

    ' Why this selection cannot be sent ("" when it can): files and folders of this PC or a share go as they are.
    Friend Shared Function SendRefusal(c As ActionContext) As String
        If c Is Nothing OrElse String.IsNullOrEmpty(c.Folder) OrElse c.Items.All(Function(i) i.IsParent) Then Return "exch.send.nothing"
        If DevicePlace.IsDevicePath(c.Folder) OrElse Places.IsInsideArchive(c.Folder) OrElse SecretPlace.IsInside(c.Folder) OrElse AddonPlace.IsAddonPath(c.Folder) OrElse
           NetworkDevices.IsDevicesPath(c.Folder) Then Return "exch.send.copyFirst"
        Return ""
    End Function

    ' The devices the server carries files to; none while the sign-in does not work. One the server cannot reach
    ' and Google Drive can is offered through Drive instead (DriveSendEntries).
    Private Function SendTargets() As List(Of ExchangeDeviceRow)
        Dim state = CurrentState()
        If state = ExchangeState.SignedIn Then CommanderExchange.RefreshSoon()
        Return CommanderExchange.Ordered(AccountDevices(state).Where(Function(d) d.SendRoute = DeviceSendRoute.Server).Select(Function(d) d.ServerRow))
    End Function

    ' "Send to .." entries of the file's right-click menu.
    Friend Function SendMenuExtras(c As ActionContext) As List(Of Tuple(Of String, Action))
        Dim list As New List(Of Tuple(Of String, Action))()
        If SendRefusal(c) <> "" Then Return list
        For Each target In SendTargets().Take(MenuTargets)
            Dim row = target
            list.Add(Tuple.Create(String.Format(ExchangeTexts.T("exch.send.to", LanguageCode), row.Name),
                                  New Action(Sub() SendToDevice(row, c))))
        Next
        list.AddRange(DriveSendEntries(c))
        Return list
    End Function

    ' The command: asks which device, then sends.
    Private Sub SendSelectionToDevice(c As ActionContext)
        Dim host = If(c.Host, ActiveHost)
        Dim refusal = SendRefusal(c)
        If refusal <> "" Then
            ShowNote(host, ExchangeTexts.T(refusal, LanguageCode))
            Return
        End If
        Dim targets = SendTargets()
        Dim drive = DriveSendEntries(c)
        If targets.Count = 0 AndAlso drive.Count = 0 Then
            ShowNote(host, ExchangeTexts.T("exch.send.noTarget", LanguageCode))
            Return
        End If
        Dim menu = BuildSendTargetMenu(targets, drive, c)
        ShowAt(menu, host.View.List, PlacementMode.Relative)
    End Sub

    Friend Function BuildSendTargetMenu(targets As IList(Of ExchangeDeviceRow),
                                        drive As IList(Of Tuple(Of String, Action)),
                                        c As ActionContext) As ContextMenu
        Dim menu As New ContextMenu()
        AutomationProperties.SetName(menu, ExchangeTexts.T("exch.send.choose", LanguageCode))
        menu.Items.Add(New MenuItem() With {.Header = ExchangeTexts.T("exch.send.choose", LanguageCode), .IsEnabled = False, .FontWeight = FontWeights.SemiBold, .Tag = MenuGrouping.HeadingTag})
        Dim deviceItems As New List(Of MenuItem)()
        For Each target In targets
            Dim row = target
            deviceItems.Add(MenuEntry(CommanderExchange.DeviceLine(row, LanguageCode), Sub() SendToDevice(row, c)))
        Next
        Dim driveItems As New List(Of MenuItem)()
        For Each d In drive
            driveItems.Add(MenuEntry(d.Item1, d.Item2))
        Next
        If deviceItems.Count + driveItems.Count <= MenuGrouping.MaxFlatItems Then
            For Each mi In deviceItems
                menu.Items.Add(mi)
            Next
            For Each mi In driveItems
                menu.Items.Add(mi)
            Next
            Return menu
        End If
        If deviceItems.Count > 0 AndAlso driveItems.Count > 0 Then
            Dim devTitle = ExchangeTexts.T("exch.devices", LanguageCode)
            menu.Items.Add(MenuGrouping.MakeGroup(devTitle, MenuGrouping.PartitionItems(deviceItems, LanguageCode, devTitle).Cast(Of Control)()))
            Dim driveTitle = CommanderText.T("drive.bar", LanguageCode)
            menu.Items.Add(MenuGrouping.MakeGroup(driveTitle, MenuGrouping.PartitionItems(driveItems, LanguageCode, driveTitle).Cast(Of Control)()))
        Else
            Dim all = deviceItems.Concat(driveItems).ToList()
            Dim prefix = If(deviceItems.Count > 0, ExchangeTexts.T("exch.devices", LanguageCode), CommanderText.T("drive.bar", LanguageCode))
            MenuGrouping.AddPartitioned(menu.Items, all, LanguageCode, prefix)
        End If
        Return menu
    End Function

    ' One background job: folders are packed, then everything goes to the device.
    Friend Sub SendToDevice(row As ExchangeDeviceRow, c As ActionContext)
        Dim refusal = SendRefusal(c)
        If refusal <> "" Then
            ShowNote(If(c?.Host, ActiveHost), ExchangeTexts.T(refusal, LanguageCode))
            Return
        End If
        Dim paths = c.Paths
        Dim lang = LanguageCode
        Dim cli = Places.FindCli()
        Dim report As ExchangeSendReport = Nothing
        StartAddonJob(String.Format(ExchangeTexts.T("exch.send.run", lang), ItemsText(paths), row.Name), c.Folder,
            Function(job, token)
                report = ExchangeSend.SendAsync(row, paths, cli, lang, token).GetAwaiter().GetResult()
                Return If(report.Sent OrElse report.Stopped, Nothing, report.Text)
            End Function, Nothing, "exchange", Function() report.Text)
    End Sub

    ' The self-test answers the publishing warning in place of the window.
    Friend Property PublishWarningForTest As Func(Of Boolean)

    ' Settings' publishing switch (FILEDO-0457): turning it on warns first, turning it off stops every folder.
    Friend Sub SetPublishing(isOn As Boolean)
        If isOn = ExchangePublish.IsOn() Then Return
        If isOn Then
            Dim agreed = If(PublishWarningForTest IsNot Nothing, PublishWarningForTest.Invoke(),
                            PublishViews.AskTurnOn(Me, LanguageCode, AddressOf Role))
            If Not agreed Then Return
        End If
        ' the switch is written before the first wait, so the caller reads the new state at once
        ExchangePublish.SetOnAsync(isOn).ContinueWith(
            Sub(t)
                If t.IsFaulted Then Dispatcher.BeginInvoke(Sub() ShowNote(ActiveHost, ExchangeTexts.T("exch.pub.failed", LanguageCode)))
            End Sub)
    End Sub

    Friend Async Sub SignInToDevices(reason As String)
        Dim result = ExchangeSignInWindow.Ask(Me, LanguageCode, AddressOf Role, reason)
        If result Is Nothing Then Return
        _exchangeNote = ""
        _foldersReadAt = DateTime.MinValue
        RefreshDeviceFoldersSoon()
        RenewDriveIdentity()
        ShowNote(ActiveHost, ExchangeTexts.T("exch.signedIn", LanguageCode))
        Dim list = Await CommanderExchange.ReadDevicesAsync()
        If list.Unreachable Then
            ShowNote(ActiveHost, ExchangeTexts.T("exch.unreachable", LanguageCode))
        Else
            ReceiveFromDevices()
        End If
    End Sub

    Friend Async Sub SignOutOfDevices()
        If Not ConfirmPrompt.Ask(Me, ExchangeTexts.T("exch.signOut", LanguageCode), ExchangeTexts.T("exch.signOut.ask", LanguageCode),
                                 ExchangeTexts.T("exch.signOut.yes", LanguageCode), LanguageCode, AddressOf Role) Then Return
        For Each w In _deviceWindows.Values.ToList()
            w.Close()
        Next
        Dim result = Await CommanderExchange.SignOutAsync()
        _exchangeNote = ""
        If result Is Nothing Then Return
        ShowNote(ActiveHost, ExchangeTexts.T(If(result.ServerTold, "exch.signOut.done", "exch.signOut.notTold"), LanguageCode))
    End Sub
End Class
