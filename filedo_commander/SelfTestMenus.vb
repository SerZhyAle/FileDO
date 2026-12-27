Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation
Imports System.Windows.Controls

' Focused self-test coverage for two-level Commander menus (FILEDO-0695):
' verifies < 10 selectable items at every menu level for menus with 10+ entries,
' unchanged flat structure for menus below 10 entries, full command/tag reachability,
' localized labels across all five languages, and preserved action dispatch.
Friend Module SelfTestMenus

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        Dim scratch = Path.Combine(root, "menus")
        Directory.CreateDirectory(scratch)
        Dim store As New SettingsStore(Path.Combine(scratch, "settings"), "SELFTEST-PC")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        SharedPrefs.ValuesForTest(SharedPrefs.ThemeValueName) = "dark"
        Dim w As New CommanderWindow(store)
        Try
            CheckMainMenuBar(w)
            CheckMenuIcons(w)
            CheckMenuItemIcons(w, store)
            CheckDynamicAndContextMenuIcons(w, store, scratch)
            CheckSelectionContextAndClassicParity(w, scratch)
            CheckLocalizationAndRefresh(w)
            CheckAdaptiveMainMenus(w)
            CheckSchemeAndColorMenus(w)
            CheckDynamicMenus(w, scratch)
        Finally
            w.Close()
        End Try
    End Sub

    Private Sub CheckMainMenuBar(w As CommanderWindow)
        ' Verify Total Commander scheme.
        w.SetScheme(KeyScheme.TotalCommander)
        Dim tcViolations As New List(Of String)()
        Dim tcLeafActions As New List(Of String)()
        Dim tcSingleItemTops As New List(Of String)()
        Dim tcHasRanges = False
        For Each top In w.MenuTops()
            w.RefreshMenu(top)
            If HasRangeGroup(top.Items) Then tcHasRanges = True
            Dim leaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(top.Items, CStr(top.Tag), tcViolations, leaves)
            For Each leaf In leaves
                Dim act = TryCast(leaf.Tag, CommanderAction)
                If act IsNot Nothing Then tcLeafActions.Add(act.Id)
            Next
            If MenuGrouping.CountSelectable(top.Items) <= 1 Then tcSingleItemTops.Add(CStr(top.Tag))
        Next
        Dim tcExpected = w.MenuActionIds().Where(Function(id) w.Actions.Find(id).CanRun).ToHashSet(StringComparer.Ordinal)
        Dim tcActual = tcLeafActions.ToHashSet(StringComparer.Ordinal)
        Dim tcNoDups = tcLeafActions.Count = tcActual.Count
        Dim tcParity = tcExpected.SetEquals(tcActual)
        Dim noHelpTop = Not w.MenuBar.Items.OfType(Of MenuItem)().Any(Function(m) "menu.help".Equals(m.Tag))
        Dim cmdTop = w.MenuBar.Items.OfType(Of MenuItem)().First(Function(m) "menu.commands".Equals(m.Tag))
        Dim cmdHasHelp = cmdTop.Items.OfType(Of MenuItem)().Any(Function(m) TryCast(m.Tag, CommanderAction)?.Id = "app.help")
        Dim cfgTop = w.MenuBar.Items.OfType(Of MenuItem)().First(Function(m) "menu.configuration".Equals(m.Tag))
        Dim cfgFirst = TryCast(TryCast(cfgTop.Items(0), MenuItem)?.Tag, CommanderAction)?.Id
        Check("menus:two-level-tc-limits", Not tcHasRanges AndAlso tcParity AndAlso tcNoDups AndAlso noHelpTop AndAlso tcSingleItemTops.Count = 0 AndAlso cmdHasHelp AndAlso cfgFirst = "app.settings",
              $"ranges={tcHasRanges} expected={tcExpected.Count} actual={tcLeafActions.Count} singleTops={String.Join(",", tcSingleItemTops)} cmdHasHelp={cmdHasHelp} first={cfgFirst}")

        ' Verify Norton/DOS scheme.
        w.SetScheme(KeyScheme.NortonDos)
        Dim ncViolations As New List(Of String)()
        Dim ncLeafActions As New List(Of String)()
        Dim ncSingleItemTops As New List(Of String)()
        Dim ncHasRanges = False
        For Each top In w.MenuTops()
            w.RefreshMenu(top)
            If HasRangeGroup(top.Items) Then ncHasRanges = True
            Dim leaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(top.Items, CStr(top.Tag), ncViolations, leaves)
            For Each leaf In leaves
                Dim act = TryCast(leaf.Tag, CommanderAction)
                If act IsNot Nothing Then ncLeafActions.Add(act.Id)
            Next
            If MenuGrouping.CountSelectable(top.Items) <= 1 Then ncSingleItemTops.Add(CStr(top.Tag))
        Next
        Dim ncExpected = w.MenuActionIds().Where(Function(id) w.Actions.Find(id).CanRun).ToHashSet(StringComparer.Ordinal)
        Dim ncActual = ncLeafActions.ToHashSet(StringComparer.Ordinal)
        Dim optTop = w.MenuBar.Items.OfType(Of MenuItem)().First(Function(m) "menu.options".Equals(m.Tag))
        Dim optFirst = TryCast(TryCast(optTop.Items(0), MenuItem)?.Tag, CommanderAction)?.Id
        Check("menus:two-level-nc-limits", Not ncHasRanges AndAlso ncExpected.SetEquals(ncActual) AndAlso ncSingleItemTops.Count = 0 AndAlso optFirst = "app.settings",
              $"ranges={ncHasRanges} expected={ncExpected.Count} actual={ncActual.Count} singleTops={String.Join(",", ncSingleItemTops)} first={optFirst}")

        ' Verify clicking a grouped command in Norton's Right menu activates right panel and runs the action.
        w.SetActive(False)
        Dim rightTop = w.MenuBar.Items.OfType(Of MenuItem)().First(Function(m) "menu.right".Equals(m.Tag))
        Dim rightLeaves As New List(Of MenuItem)()
        MenuGrouping.AuditLevels(rightTop.Items, "menu.right", New List(Of String)(), rightLeaves)
        Dim sortSizeItem = rightLeaves.FirstOrDefault(Function(m) TryCast(m.Tag, CommanderAction)?.Id = "sort.size")
        Dim dispatched = False
        If sortSizeItem IsNot Nothing Then
            sortSizeItem.RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
            dispatched = w.RightHost.IsActivePanel AndAlso w.RightHost.View.List.Sort.Column = PanelColumn.Size
        End If
        Check("menus:two-level-dispatch", dispatched, If(sortSizeItem Is Nothing, "sort.size missing", "rightActive=" & w.RightHost.IsActivePanel))

        w.SetScheme(KeyScheme.TotalCommander)
    End Sub

    ' FILEDO-0944: every menu-bar entry has a picture; a narrow row keeps the pictures and drops the captions.
    Private Sub CheckMenuIcons(w As CommanderWindow)
        Dim entries = w.MenuBar.Items.OfType(Of MenuItem)().ToList()
        ' An item takes its top-level role (and template) only once the menu is laid out.
        Dim content = DirectCast(w.Content, FrameworkElement)
        content.Measure(New Size(1280, 800))
        content.Arrange(New Rect(0, 0, 1280, 800))
        content.UpdateLayout()
        Dim topLevel = entries.All(Function(m) m.Role = MenuItemRole.TopLevelHeader OrElse m.Role = MenuItemRole.TopLevelItem)
        Dim pictured = entries.Count = w.MenuTops().Count + w.BarMenuItems().Count AndAlso entries.All(Function(m) m.Icon IsNot Nothing)
        Dim measure = Function() As Double
                          Dim sum = 0.0
                          For Each m In entries.Where(Function(e) e.Visibility = Visibility.Visible)
                              m.ApplyTemplate()
                              InvalidateTree(m)
                              m.Measure(New Size(Double.PositiveInfinity, Double.PositiveInfinity))
                              sum += m.DesiredSize.Width
                          Next
                          Return sum
                      End Function
        w.FitMenuBar(100000)
        Dim wide = measure()
        Dim estimate = w.MenuFullWidth()
        Dim noneCompact = entries.All(Function(m) m.Uid = "")
        w.FitMenuBar(1)
        Dim narrow = measure()
        Dim allCompact = entries.All(Function(m) m.Uid = "compact" AndAlso m.ToolTip IsNot Nothing)
        w.FitMenuBar(100000)
        Check("menus:icons-and-compact", topLevel AndAlso pictured AndAlso noneCompact AndAlso allCompact AndAlso
                                         narrow <= entries.Count * 31 AndAlso narrow < wide AndAlso wide <= estimate + entries.Count,
              $"topLevel={topLevel} pictured={pictured} wide={wide} estimate={estimate} narrow={narrow} none={noneCompact} all={allCompact}")
    End Sub

    ' FILEDO-1596: every mapped menu glyph resolves in the vendored catalog, TC/NC main menu items
    ' and group submenus have 16x16 icons across tall/medium/short budgets, and checked SubItem hides Icon.
    Private Sub CheckMenuItemIcons(w As CommanderWindow, store As SettingsStore)
        Dim groupKeys = {"look.schemes", "menu.group.openEdit", "menu.group.copyCreate", "menu.group.deleteKeep", "menu.group.archives",
                         "menu.group.propertiesNames", "menu.group.programsSend", "menu.group.select", "menu.group.selectByAttr",
                         "menu.group.clipboard", "menu.group.attrClipboard", "menu.group.placesInfo", "menu.group.navigation",
                         "menu.group.betweenPanels", "menu.group.tools", "menu.group.tabs", "menu.group.terminals", "menu.group.programsSchedules",
                         "menu.group.jobsWindow", "menu.group.viewMode", "menu.group.sort", "menu.group.filterShow",
                         "menu.group.panelsBars", "menu.group.iconsColour", "menu.group.keyScheme", "menu.group.typing",
                         "menu.group.schemesClassic", "menu.group.schemesModern", "menu.group.schemesUser",
                         "menu.group.colorsStandard", "menu.group.colorsBright", "menu.group.driveTools", "menu.group.places",
                         "menu.group.network", "menu.group.deviceShare", "menu.group.sharedFolders",
                         "menu.group.disksMounted", "menu.group.disksUnmounted", "menu.group.userCommands",
                         "menu.group.helperPrograms", "menu.group.recentFolders", "menu.group.savedLists",
                         "menu.group.manage", "menu.group.bars",
                         "menu.group.plainRange", "menu.group.itemsRange",
                         "menu.group.backgroundQueue", "menu.group.programFunctions", "menu.group.fms", "menu.group.streams", "menu.group.doc2html", "menu.group.cyrflipScreen", "menu.group.cyrflipFiles", "menu.group.shareManager"}
        Dim missingVendored = MenuGlyphs.MappedIds().Where(Function(id) BarGlyphs.Find(store, id) Is Nothing).ToList()
        Dim missingGroups = groupKeys.Where(Function(k) String.IsNullOrWhiteSpace(MenuGlyphs.ForGroup(k))).ToList()
        Check("menus:glyph-vendored", missingVendored.Count = 0 AndAlso missingGroups.Count = 0,
              "vendoredMissing=" & String.Join(",", missingVendored) & " groupMissing=" & String.Join(",", missingGroups))

        Dim missingIcons As New List(Of String)()
        Dim checkedCount = 0
        Dim collectMissing As Action(Of System.Collections.IEnumerable, String) = Nothing
        collectMissing = Sub(items As System.Collections.IEnumerable, path As String)
                             For Each obj In items
                                 Dim mi = TryCast(obj, MenuItem)
                                 If mi Is Nothing OrElse mi.Visibility = Visibility.Collapsed Then Continue For
                                 If Not MenuGrouping.IsSelectable(mi) Then Continue For
                                 checkedCount += 1
                                 Dim label = If(TryCast(mi.Tag, CommanderAction)?.Id, If(TryCast(mi.Tag, String), AutomationProperties.GetName(mi)))
                                 Dim full = path & ">" & If(label, "?")
                                 If mi.Icon Is Nothing Then missingIcons.Add(full)
                                 If mi.HasItems AndAlso Not "look.schemes".Equals(mi.Tag) Then
                                     collectMissing(mi.Items, full)
                                 End If
                             Next
                         End Sub
        Try
            Dim heights = {Tuple.Create("tall", 2000.0),
                           Tuple.Create("med", w.MenuItemRowHeight() * 12 + 8),
                           Tuple.Create("short", w.MenuItemRowHeight() * 6 + 8)}
            For Each h In heights
                w.PanelHeightOverrideForTest = h.Item2
                For Each scheme In {KeyScheme.TotalCommander, KeyScheme.NortonDos}
                    w.SetScheme(scheme)
                    For Each top In w.MenuTops()
                        top.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, top))
                        collectMissing(top.Items, $"{h.Item1}:{scheme}:{CStr(top.Tag)}")
                    Next
                Next
            Next
        Finally
            w.PanelHeightOverrideForTest = Nothing
            w.SetScheme(KeyScheme.TotalCommander)
        End Try
        Check("menus:main-menu-icons", checkedCount > 0 AndAlso missingIcons.Count = 0,
              $"checked={checkedCount} missing={missingIcons.Count} {String.Join(",", missingIcons.Take(20))}")

        Dim subItemTemplate = TryCast(w.MenuBar.Resources("SubItem"), ControlTemplate)
        Dim checkVisible = False
        Dim iconHidden = False
        If subItemTemplate IsNot Nothing Then
            For Each trig In subItemTemplate.Triggers.OfType(Of Trigger)()
                If trig.Property Is MenuItem.IsCheckedProperty AndAlso Equals(trig.Value, True) Then
                    For Each s In trig.Setters.OfType(Of Setter)()
                        If s.TargetName = "Check" AndAlso s.Property Is UIElement.VisibilityProperty AndAlso Equals(s.Value, Visibility.Visible) Then checkVisible = True
                        If s.TargetName = "Icon" AndAlso s.Property Is UIElement.VisibilityProperty AndAlso Equals(s.Value, Visibility.Hidden) Then iconHidden = True
                    Next
                End If
            Next
        End If
        Check("menus:check-hides-icon", subItemTemplate IsNot Nothing AndAlso checkVisible AndAlso iconHidden,
              $"template={subItemTemplate IsNot Nothing} checkVisible={checkVisible} iconHidden={iconHidden}")
    End Sub

    ' FILEDO-1597: dynamic and context menus attach 16x16 vendored catalog icons to leaves,
    ' branches, and adaptive range submenus at both tall and short panel-height budgets.
    Private Sub CheckDynamicAndContextMenuIcons(w As CommanderWindow, store As SettingsStore, scratch As String)
        Dim driveGlyphs = {
            MenuGlyphs.ForDriveType(DriveType.Fixed),
            MenuGlyphs.ForDriveType(DriveType.Removable),
            MenuGlyphs.ForDriveType(DriveType.Network),
            MenuGlyphs.ForDriveType(DriveType.CDRom)
        }
        Dim deviceGlyphs = {
            MenuGlyphs.ForDeviceProduct("fms-android"),
            MenuGlyphs.ForDeviceProduct("commander-windows"),
            MenuGlyphs.ForDeviceProduct("unknown-device")
        }
        Dim barSampleGlyphs = {
            MenuGlyphs.ForBarItem(BarItem.Button(ButtonKind.Action, "panel.reread")),
            MenuGlyphs.ForBarItem(BarItem.Button(ButtonKind.Folder, "C:\")),
            MenuGlyphs.ForBarItem(BarItem.Button(ButtonKind.Program, "notepad.exe")),
            MenuGlyphs.ForBarItem(New BarItem() With {.Type = BarItemType.SubBar, .Caption = "Sub"})
        }
        Dim helperIds = driveGlyphs.Concat(deviceGlyphs).Concat(barSampleGlyphs).ToList()
        Dim helpersOk = driveGlyphs.Distinct(StringComparer.Ordinal).Count() = 4 AndAlso
                        deviceGlyphs.Distinct(StringComparer.Ordinal).Count() = 3 AndAlso
                        helperIds.All(Function(id) Not String.IsNullOrWhiteSpace(id) AndAlso BarGlyphs.Find(store, id) IsNot Nothing)

        Dim host = w.LeftHost
        Dim sampleDir = Path.Combine(scratch, "icon-ctx")
        Directory.CreateDirectory(sampleDir)
        Dim sampleFile = Path.Combine(sampleDir, "sample.txt")
        File.WriteAllText(sampleFile, "icons")
        host.NavigateTo(sampleDir)
        SelfTest.PumpUntilListed(host, sampleDir)

        Dim savedHeight = w.PanelHeightOverrideForTest
        Dim savedStore = VirtualDisks.StoreForTest
        Dim savedRunner = VirtualDisks.RunForTest
        Dim savedInline = w.DisksInline
        Dim savedHotlist = w.Hotlist
        Dim savedTabs = host.State.Tabs.ToList()
        Dim savedActiveTab = host.State.ActiveTab
        Dim savedCmds = w.Commands.Lines.ToList()

        Dim missingIcons As New List(Of String)()
        Dim checkedCount = 0
        Dim collectMissing As Action(Of System.Collections.IEnumerable, String) = Nothing
        collectMissing = Sub(items As System.Collections.IEnumerable, path As String)
                             For Each obj In items
                                 Dim mi = TryCast(obj, MenuItem)
                                 If mi Is Nothing OrElse mi.Visibility = Visibility.Collapsed Then Continue For
                                 If Not MenuGrouping.IsSelectable(mi) Then Continue For
                                 checkedCount += 1
                                 Dim label = If(TryCast(mi.Header, String), AutomationProperties.GetName(mi))
                                 Dim full = path & ">" & If(String.IsNullOrEmpty(label), "?", label)
                                 If mi.Icon Is Nothing Then missingIcons.Add(full)
                                 If mi.HasItems Then collectMissing(mi.Items, full)
                             Next
                         End Sub
        Try
            VirtualDisks.StoreForTest = False
            Dim jsonDisks = String.Join(",", Enumerable.Range(1, 10).Select(Function(i)
                                                                                Dim mnt = If(i <= 5, "{""letter"":""" & ChrW(AscW("M"c) + i) & ":""}", "null")
                                                                                Return "{""kind"":""container"",""name"":""vd" & i & """,""path"":""D:\\vd" & i & ".fdd"",""container_id"":""c" & i & """,""registered"":true,""protection"":""obfuscated"",""mount"":" & mnt & "}"
                                                                            End Function))
            VirtualDisks.RunForTest = Function(args, pw) New DiskRun With {.ExitCode = 0, .Output = "{""schema"":""filedo.vd-status"",""version"":1,""disks"":[" & jsonDisks & "]}"}
            w.DisksInline = True

            Dim typedDrives As New List(Of DriveEntry) From {
                New DriveEntry("C:\", DriveType.Fixed) With {.Ready = True, .Label = "Sys", .TotalBytes = 1000, .FreeBytes = 500},
                New DriveEntry("R:\", DriveType.Removable) With {.Ready = True, .Label = "Usb", .TotalBytes = 1000, .FreeBytes = 500},
                New DriveEntry("Z:\", DriveType.Network) With {.Ready = True, .Label = "Net", .TotalBytes = 1000, .FreeBytes = 500},
                New DriveEntry("Q:\", DriveType.CDRom) With {.Ready = True, .Label = "Opt", .TotalBytes = 1000, .FreeBytes = 500}
            }
            For i = 0 To 7
                Dim ch = ChrW(AscW("E"c) + i)
                typedDrives.Add(New DriveEntry(ch & ":\", DriveType.Fixed) With {.Ready = True, .Label = "D" & ch, .TotalBytes = 1000, .FreeBytes = 500})
            Next

            host.State.Tabs.Clear()
            For i = 1 To 12
                host.State.Tabs.Add(New PanelTab("C:\icon-tab" & i))
            Next
            host.State.ActiveTab = 0

            w.Commands.Lines.Clear()
            For i = 1 To 10
                w.Commands.Add("echo icon " & i)
            Next

            Dim hl As New Hotlist()
            For i = 1 To 10
                hl.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.Entry, .Title = "Fav " & i, .Folder = "C:\fav" & i, .Level = 0})
            Next
            hl.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.SubMenu, .Title = "Group", .Level = 0})
            For i = 1 To 10
                hl.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.Entry, .Title = "Sub " & i, .Folder = "C:\sub" & i, .Level = 1})
            Next
            w.Hotlist = hl

            For i = 1 To 10
                host.State.History.Add("C:\icon-hist" & i)
            Next

            Dim ctx As New ActionContext() With {.Folder = sampleDir, .Host = host, .OtherHost = w.RightHost}
            Dim own = Enumerable.Range(1, 5).Select(Function(i) New UserCommand() With {.Id = "em_ic" & i, .Name = "Own " & i, .Program = "cmd.exe"}).ToList()
            Dim helpers = Enumerable.Range(1, 5).Select(Function(i) New UserCommand() With {.Id = "helper.ic" & i, .Name = "Helper " & i, .Program = "cmd.exe"}).ToList()
            Dim wlNames = Enumerable.Range(1, 10).Select(Function(i) "IconList " & i).ToList()

            Dim subBar As New BarItem() With {.Type = BarItemType.SubBar, .Caption = "IconBar"}
            subBar.Items.Add(BarItem.Button(ButtonKind.Action, "panel.reread"))
            subBar.Items.Add(BarItem.Button(ButtonKind.Folder, sampleDir, caption:="Sample"))
            subBar.Items.Add(BarItem.Button(ButtonKind.Program, "notepad.exe", caption:="Notepad"))
            Dim nestedSub As New BarItem() With {.Type = BarItemType.SubBar, .Caption = "Nested"}
            nestedSub.Items.Add(BarItem.Button(ButtonKind.Action, "files.copy"))
            subBar.Items.Add(nestedSub)
            For i = 1 To 8
                subBar.Items.Add(BarItem.Button(ButtonKind.Action, "panel.reread"))
            Next

            Dim sendDevices As New List(Of ExchangeDeviceRow) From {
                New ExchangeDeviceRow() With {.DeviceId = "d1", .Name = "Phone", .Product = "fms-android", .Presence = "online"},
                New ExchangeDeviceRow() With {.DeviceId = "d2", .Name = "PC", .Product = "commander-windows", .Presence = "online"}
            }
            For i = 3 To 8
                sendDevices.Add(New ExchangeDeviceRow() With {.DeviceId = "d" & i, .Name = "Dev" & i, .Product = "other", .Presence = "offline"})
            Next
            Dim sendDrive = Enumerable.Range(1, 4).Select(Function(i) Tuple.Create("DriveTarget " & i, CType(Sub()
                                                                                                             End Sub, Action))).ToList()

            w.Launches.Add(New LaunchEntry() With {.Kind = LaunchKind.ProgramFunction, .Name = "Fn", .Target = "panel.reread", .Folder = sampleDir, .Last = DateTime.UtcNow}, 50)
            w.Launches.Add(New LaunchEntry() With {.Kind = LaunchKind.CommandLine, .Name = "dir", .Arguments = "dir", .Target = "dir", .Folder = sampleDir, .Last = DateTime.UtcNow}, 50)

            Dim sampleBar As New CommandBar() With {.Caption = "SampleBar"}
            Dim heights = {Tuple.Create("tall", w.MenuItemRowHeight() * 30 + 8),
                           Tuple.Create("short", w.MenuItemRowHeight() * 6 + 8)}
            For Each h In heights
                w.PanelHeightOverrideForTest = h.Item2
                Dim tag = h.Item1
                collectMissing(w.BuildSelectionContextMenu(host, New Point(0, 0)).Items, $"{tag}:selctx")
                collectMissing(w.BuildDriveMenu(host, typedDrives).Items, $"{tag}:drives")
                collectMissing(w.BuildTabMenu(host).Items, $"{tag}:tabs")
                collectMissing(w.BuildSortMenu().Items, $"{tag}:sort")
                collectMissing(w.BuildHotlistMenu(host).Items, $"{tag}:hotlist")
                collectMissing(w.BuildHistoryMenu(host).Items, $"{tag}:history")
                Dim schemeMenu = w.SchemeMenu()
                schemeMenu.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, schemeMenu))
                collectMissing(schemeMenu.Items, $"{tag}:schemes")
                collectMissing(w.DevicesMenu(host).Items, $"{tag}:devices")
                collectMissing(w.BuildSendTargetMenu(sendDevices, sendDrive, ctx).Items, $"{tag}:send")
                collectMissing(w.BuildCommandHistoryMenu().Items, $"{tag}:cmdhistory")
                collectMissing(w.BuildUserMenu(ctx, own, helpers).Items, $"{tag}:usermenu")
                collectMissing(w.BuildSavedWorkingListsMenu(host, wlNames).Items, $"{tag}:savedwl")
                collectMissing(w.BuildSubBarMenu(subBar).Items, $"{tag}:subbar")
                collectMissing(w.BuildBarMenu().Items, $"{tag}:barmenu")
                collectMissing(w.BuildBarEmptyMenu(sampleBar).Items, $"{tag}:barempty")
                collectMissing(w.BuildPinTargetMenu(w.Actions.Find("panel.reread")).Items, $"{tag}:pintarget")
                collectMissing(w.BuildColumnViewMenu(host).Items, $"{tag}:columns")
                collectMissing(w.BuildLaunchMenu().Items, $"{tag}:launches")
            Next
        Finally
            w.PanelHeightOverrideForTest = savedHeight
            VirtualDisks.StoreForTest = savedStore
            VirtualDisks.RunForTest = savedRunner
            w.DisksInline = savedInline
            w.Hotlist = savedHotlist
            host.State.Tabs.Clear()
            host.State.Tabs.AddRange(savedTabs)
            host.State.ActiveTab = savedActiveTab
            w.Commands.Lines.Clear()
            w.Commands.Lines.AddRange(savedCmds)
        End Try
        Check("menus:dynamic-context-icons", helpersOk AndAlso checkedCount > 0 AndAlso missingIcons.Count = 0,
              $"helpersOk={helpersOk} checked={checkedCount} missing={missingIcons.Count} {String.Join(",", missingIcons.Take(20))}")
    End Sub

    Private Sub InvalidateTree(node As DependencyObject)
        DirectCast(node, UIElement).InvalidateMeasure()
        For i = 0 To System.Windows.Media.VisualTreeHelper.GetChildrenCount(node) - 1
            If TypeOf System.Windows.Media.VisualTreeHelper.GetChild(node, i) Is UIElement Then InvalidateTree(System.Windows.Media.VisualTreeHelper.GetChild(node, i))
        Next
    End Sub

    Private Sub CheckLocalizationAndRefresh(w As CommanderWindow)
        ' Empty group (no sibling program handlers attached) collapses cleanly on RefreshMenu.
        Dim cmdTop = w.MenuBar.Items.OfType(Of MenuItem)().First(Function(m) "menu.commands".Equals(m.Tag))
        w.RefreshMenu(cmdTop)
        Dim progGroup = cmdTop.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m)
                                                                              Return MenuGrouping.GroupTag.Equals(m.Tag) AndAlso
                                                                                     m.Items.OfType(Of MenuItem)().Any(Function(c) TryCast(c.Tag, CommanderAction)?.Id = "prog.cyrflip.open")
                                                                          End Function)
        Dim emptyCollapsed = progGroup IsNot Nothing AndAlso progGroup.Visibility = Visibility.Collapsed

        ' Every menu.group.* label translates in all 5 shipped languages with no raw key fallback.
        Dim badLabels As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            For Each key In {"menu.group.openEdit", "menu.group.copyCreate", "menu.group.deleteKeep", "menu.group.archives",
                             "menu.group.propertiesNames", "menu.group.programsSend", "menu.group.select", "menu.group.selectByAttr",
                             "menu.group.clipboard", "menu.group.attrClipboard", "menu.group.placesInfo", "menu.group.navigation",
                             "menu.group.betweenPanels", "menu.group.tools", "menu.group.tabs", "menu.group.terminals", "menu.group.programsSchedules",
                             "menu.group.jobsWindow", "menu.group.viewMode", "menu.group.sort", "menu.group.filterShow",
                             "menu.group.panelsBars", "menu.group.iconsColour", "menu.group.keyScheme", "menu.group.typing",
                             "menu.group.schemesClassic", "menu.group.schemesModern", "menu.group.schemesUser",
                             "menu.group.colorsStandard", "menu.group.colorsBright", "menu.group.driveTools", "menu.group.places",
                             "menu.group.network", "menu.group.deviceShare", "menu.group.sharedFolders",
                             "menu.group.disksMounted", "menu.group.disksUnmounted", "menu.group.userCommands",
                             "menu.group.helperPrograms", "menu.group.recentFolders", "menu.group.savedLists",
                             "menu.group.manage", "menu.group.bars",
                             "menu.group.plainRange", "menu.group.itemsRange",
                             "menu.group.backgroundQueue", "menu.group.programFunctions", "menu.group.fms", "menu.group.streams", "menu.group.doc2html", "menu.group.cyrflipScreen", "menu.group.cyrflipFiles", "menu.group.shareManager"}
                Dim value = CommanderText.T(key, lang)
                If String.IsNullOrWhiteSpace(value) OrElse value = key Then badLabels.Add(lang & ":" & key)
            Next
        Next
        Check("menus:two-level-localized-and-refresh", emptyCollapsed AndAlso badLabels.Count = 0,
              "emptyCollapsed=" & emptyCollapsed & " bad=" & String.Join(",", badLabels))
    End Sub

    Private Function IsToolActionId(id As String) As Boolean
        If String.IsNullOrEmpty(id) Then Return False
        Return id.StartsWith("tool.", StringComparison.Ordinal) OrElse
               id.StartsWith("drive.", StringComparison.Ordinal) OrElse
               id = "find.everything"
    End Function

    Private Function FindGroupByLeafId(items As System.Collections.IEnumerable, actionId As String) As MenuItem
        For Each obj In items
            Dim mi = TryCast(obj, MenuItem)
            If mi Is Nothing OrElse mi.Visibility = Visibility.Collapsed Then Continue For
            If MenuGrouping.GroupTag.Equals(mi.Tag) Then
                If mi.Items.OfType(Of MenuItem)().Any(Function(c) TryCast(c.Tag, CommanderAction)?.Id = actionId) Then
                    Return mi
                End If
                Dim directNested = mi.Items.OfType(Of MenuItem)().Where(Function(c) MenuGrouping.GroupTag.Equals(c.Tag)).ToList()
                If directNested.Count > 0 AndAlso directNested.All(Function(c) c.Items.OfType(Of MenuItem)().Any(Function(leaf) IsToolActionId(TryCast(leaf.Tag, CommanderAction)?.Id))) Then
                    If directNested.Any(Function(c) c.Items.OfType(Of MenuItem)().Any(Function(leaf) TryCast(leaf.Tag, CommanderAction)?.Id = actionId)) Then
                        Return mi
                    End If
                End If
                Dim found = FindGroupByLeafId(mi.Items, actionId)
                If found IsNot Nothing Then Return found
            End If
        Next
        Return Nothing
    End Function

    ' FILEDO-1594: adaptive panel-height menu budget for TC and NC main menu bar dropdowns.
    Private Sub CheckAdaptiveMainMenus(w As CommanderWindow)
        Dim origFontSize = w.MenuBar.FontSize
        Try
            ' 1. Budget helper semantics: fallback, floor, monotonicity, font scaling, laid-out height.
            Dim fallback = w.MenuItemBudget(0)
            Dim floorBudget = w.MenuItemBudget(10)
            Dim b200 = w.MenuItemBudget(200)
            Dim b600 = w.MenuItemBudget(600)
            w.MenuBar.FontSize = origFontSize * 1.8
            Dim b600Large = w.MenuItemBudget(600)
            w.MenuBar.FontSize = origFontSize
            Dim liveHeight = w.MenuPanelHeight()
            Dim liveBudget = w.MenuItemBudget()
            Check("menus:adaptive-budget",
                  fallback = MenuGrouping.MaxFlatItems AndAlso
                  floorBudget = CommanderWindow.MinMenuItemBudget AndAlso
                  b600 > b200 AndAlso b600Large < b600 AndAlso
                  liveHeight > 0 AndAlso liveBudget > MenuGrouping.MaxFlatItems,
                  $"fallback={fallback} floor={floorBudget} b200={b200} b600={b600} b600Large={b600Large} liveH={liveHeight} liveB={liveBudget}")

            ' 2. Tall panel: every TC and NC menu flattens on SubmenuOpened with separators, full parity, and dispatch.
            w.PanelHeightOverrideForTest = 2000
            Dim tallOk = True
            Dim tallDetail As New List(Of String)()
            For Each scheme In {KeyScheme.TotalCommander, KeyScheme.NortonDos}
                w.SetScheme(scheme)
                Dim budget = w.MenuItemBudget()
                Dim violations As New List(Of String)()
                Dim leafActions As New List(Of String)()
                Dim anyGroup = False
                Dim multiHasSep = False
                Dim noTopDups = True
                For Each top In w.MenuTops()
                    top.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, top))
                    If top.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag)) Then anyGroup = True
                    If ("menu.files".Equals(top.Tag) OrElse "menu.commands".Equals(top.Tag)) AndAlso
                       top.Items.OfType(Of Separator)().Any(Function(s) s.Visibility = Visibility.Visible) Then
                        multiHasSep = True
                    End If
                    Dim leaves As New List(Of MenuItem)()
                    MenuGrouping.AuditLevels(top.Items, CStr(top.Tag), violations, leaves, budget)
                    Dim topIds As New HashSet(Of String)(StringComparer.Ordinal)
                    For Each leaf In leaves
                        Dim act = TryCast(leaf.Tag, CommanderAction)
                        If act IsNot Nothing Then
                            If Not topIds.Add(act.Id) Then noTopDups = False
                            leafActions.Add(act.Id)
                        End If
                    Next
                Next
                Dim expected = w.MenuActionIds().Where(Function(id) w.Actions.Find(id).CanRun).ToHashSet(StringComparer.Ordinal)
                Dim actual = leafActions.ToHashSet(StringComparer.Ordinal)
                Dim noDups = noTopDups AndAlso (scheme = KeyScheme.NortonDos OrElse leafActions.Count = actual.Count)
                Dim schemeOk = Not anyGroup AndAlso multiHasSep AndAlso violations.Count = 0 AndAlso expected.SetEquals(actual) AndAlso noDups
                If Not schemeOk Then tallOk = False
                tallDetail.Add($"{scheme}:anyGroup={anyGroup},sep={multiHasSep},v={violations.Count},exp={expected.Count},act={actual.Count},leaves={leafActions.Count},noDups={noDups}")
            Next
            w.SetActive(False)
            Dim ncRight = w.MenuBar.Items.OfType(Of MenuItem)().First(Function(m) "menu.right".Equals(m.Tag))
            Dim sortDateItem = ncRight.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) TryCast(m.Tag, CommanderAction)?.Id = "sort.date")
            Dim tallDispatch = False
            If sortDateItem IsNot Nothing Then
                sortDateItem.RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
                tallDispatch = w.RightHost.IsActivePanel AndAlso w.RightHost.View.List.Sort.Column = PanelColumn.Modified
            End If
            Check("menus:adaptive-tall-flat", tallOk AndAlso tallDispatch, String.Join(" | ", tallDetail) & $" dispatch={tallDispatch}")

            ' 3. Medium panel (budget = 24): smaller menus stay flat, large menus use semantic groups with flat 21-item Tools submenu.
            w.PanelHeightOverrideForTest = w.MenuItemRowHeight() * 24 + 8
            Dim medBudget = w.MenuItemBudget()
            w.SetScheme(KeyScheme.TotalCommander)
            Dim tcMedViolations As New List(Of String)()
            Dim tcMedLeaves As New List(Of String)()
            For Each top In w.MenuTops()
                top.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, top))
                Dim leaves As New List(Of MenuItem)()
                MenuGrouping.AuditLevels(top.Items, CStr(top.Tag), tcMedViolations, leaves, medBudget)
                For Each leaf In leaves
                    Dim act = TryCast(leaf.Tag, CommanderAction)
                    If act IsNot Nothing Then tcMedLeaves.Add(act.Id)
                Next
            Next
            Dim tcMark = w.MenuTops().First(Function(m) "menu.mark".Equals(m.Tag))
            Dim tcCfg = w.MenuTops().First(Function(m) "menu.configuration".Equals(m.Tag))
            Dim tcCmd = w.MenuTops().First(Function(m) "menu.commands".Equals(m.Tag))
            Dim markFlat = Not tcMark.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            Dim cfgFlat = Not tcCfg.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            Dim cmdGrouped = tcCmd.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            Dim toolsGroup = FindGroupByLeafId(tcCmd.Items, "tool.duplicates")
            Dim toolsFlat = toolsGroup IsNot Nothing AndAlso
                            MenuGrouping.CountSelectable(toolsGroup.Items) = 21 AndAlso
                            Not toolsGroup.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            Dim tcMedExpected = w.MenuActionIds().Where(Function(id) w.Actions.Find(id).CanRun).ToHashSet(StringComparer.Ordinal)
            Dim tcMedParity = tcMedExpected.SetEquals(tcMedLeaves.ToHashSet(StringComparer.Ordinal))

            w.SetScheme(KeyScheme.NortonDos)
            Dim ncMedViolations As New List(Of String)()
            Dim ncMedLeaves As New List(Of String)()
            For Each top In w.MenuTops()
                top.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, top))
                Dim leaves As New List(Of MenuItem)()
                MenuGrouping.AuditLevels(top.Items, CStr(top.Tag), ncMedViolations, leaves, medBudget)
                For Each leaf In leaves
                    Dim act = TryCast(leaf.Tag, CommanderAction)
                    If act IsNot Nothing Then ncMedLeaves.Add(act.Id)
                Next
            Next
            Dim ncLeftFlat = Not w.MenuTops().First(Function(m) "menu.left".Equals(m.Tag)).Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            Dim ncRightFlat = Not w.MenuTops().First(Function(m) "menu.right".Equals(m.Tag)).Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            Dim ncFilesGrouped = w.MenuTops().First(Function(m) "menu.files".Equals(m.Tag)).Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            Dim ncCmdGrouped = w.MenuTops().First(Function(m) "menu.commands".Equals(m.Tag)).Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            Dim ncMedExpected = w.MenuActionIds().Where(Function(id) w.Actions.Find(id).CanRun).ToHashSet(StringComparer.Ordinal)
            Dim ncMedParity = ncMedExpected.SetEquals(ncMedLeaves.ToHashSet(StringComparer.Ordinal))
            Check("menus:adaptive-medium-groups",
                  medBudget = 24 AndAlso tcMedViolations.Count = 0 AndAlso ncMedViolations.Count = 0 AndAlso
                  tcMedParity AndAlso ncMedParity AndAlso
                  markFlat AndAlso cfgFlat AndAlso cmdGrouped AndAlso toolsFlat AndAlso
                  ncLeftFlat AndAlso ncRightFlat AndAlso ncFilesGrouped AndAlso ncCmdGrouped,
                  $"budget={medBudget} tcV={tcMedViolations.Count} ncV={ncMedViolations.Count} markFlat={markFlat} cfgFlat={cfgFlat} cmdGrp={cmdGrouped} toolsFlat={toolsFlat} toolsN={If(toolsGroup Is Nothing, -1, MenuGrouping.CountSelectable(toolsGroup.Items))} nc={ncLeftFlat}/{ncRightFlat}/{ncFilesGrouped}/{ncCmdGrouped}")

            ' 4. Short panel (budget = 6): semantic groups remain, no anonymous (1-N) range chunks; font-size growth re-adapts flat menu.
            w.PanelHeightOverrideForTest = w.MenuItemRowHeight() * 6 + 8
            Dim shortBudget = w.MenuItemBudget()
            Dim shortOk = shortBudget = 6
            Dim shortDetail As New List(Of String)()
            For Each scheme In {KeyScheme.TotalCommander, KeyScheme.NortonDos}
                w.SetScheme(scheme)
                Dim hasRange = False
                Dim sl As New List(Of String)()
                For Each top In w.MenuTops()
                    top.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, top))
                    If HasRangeGroup(top.Items) Then hasRange = True
                    Dim leaves As New List(Of MenuItem)()
                    MenuGrouping.AuditLevels(top.Items, CStr(top.Tag), New List(Of String)(), leaves, shortBudget)
                    For Each leaf In leaves
                        Dim act = TryCast(leaf.Tag, CommanderAction)
                        If act IsNot Nothing Then sl.Add(act.Id)
                    Next
                Next
                Dim exp = w.MenuActionIds().Where(Function(id) w.Actions.Find(id).CanRun).ToHashSet(StringComparer.Ordinal)
                If hasRange OrElse Not exp.SetEquals(sl.ToHashSet(StringComparer.Ordinal)) Then shortOk = False
                shortDetail.Add($"{scheme}:ranges={hasRange},exp={exp.Count},act={sl.Count}")
            Next

            ' Font-size change re-adaptation on SubmenuOpened (flat at budget=16 -> grouped after font growth).
            w.MenuBar.FontSize = origFontSize
            w.PanelHeightOverrideForTest = w.MenuItemRowHeight() * 16 + 8
            w.SetScheme(KeyScheme.TotalCommander)
            Dim markRe = w.MenuTops().First(Function(m) "menu.mark".Equals(m.Tag))
            markRe.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, markRe))
            Dim beforeFontFlat = Not markRe.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            w.MenuBar.FontSize = origFontSize * 1.8
            Dim afterFontBudget = w.MenuItemBudget()
            markRe.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, markRe))
            Dim afterFontGrouped = markRe.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            Dim fontHasRange = HasRangeGroup(markRe.Items)
            Check("menus:adaptive-short-chunks",
                  shortOk AndAlso beforeFontFlat AndAlso afterFontBudget < 14 AndAlso afterFontGrouped AndAlso Not fontHasRange,
                  $"budget={shortBudget} {String.Join(" | ", shortDetail)} fontFlat={beforeFontFlat} afterB={afterFontBudget} afterGrp={afterFontGrouped} fontRanges={fontHasRange}")
        Finally
            w.PanelHeightOverrideForTest = Nothing
            w.MenuBar.FontSize = origFontSize
            w.SetScheme(KeyScheme.TotalCommander)
        End Try
    End Sub

    Private Function HasRangeGroup(items As System.Collections.IEnumerable) As Boolean
        If items Is Nothing Then Return False
        For Each obj In items
            Dim mi = TryCast(obj, MenuItem)
            If mi Is Nothing Then Continue For
            If MenuGrouping.GroupTag.Equals(mi.Tag) Then
                Dim hdr = If(TryCast(mi.Header, String), AutomationProperties.GetName(mi))
                If Not String.IsNullOrEmpty(hdr) AndAlso
                   System.Text.RegularExpressions.Regex.IsMatch(hdr, "(\(\d+-\d+\)|^\d+-\d+$)") Then
                    Return True
                End If
            End If
            If mi.HasItems AndAlso HasRangeGroup(mi.Items) Then Return True
        Next
        Return False
    End Function

    Private Function ContextMenuHasScrollViewer(w As CommanderWindow) As Boolean
        Dim style = TryCast(w.Resources(GetType(ContextMenu)), Style)
        If style Is Nothing Then Return False
        Dim setter = style.Setters.OfType(Of Setter)().FirstOrDefault(Function(s) s.Property Is Control.TemplateProperty)
        Dim tmpl = TryCast(setter?.Value, ControlTemplate)
        If tmpl Is Nothing Then Return False
        Dim root = TryCast(tmpl.LoadContent(), DependencyObject)
        Return ContainsScrollViewer(root)
    End Function

    Private Function ContainsScrollViewer(node As DependencyObject) As Boolean
        If node Is Nothing Then Return False
        If TypeOf node Is ScrollViewer Then Return True
        Dim border = TryCast(node, Border)
        If border IsNot Nothing Then Return ContainsScrollViewer(border.Child)
        Dim content = TryCast(node, ContentControl)
        If content IsNot Nothing Then Return ContainsScrollViewer(TryCast(content.Content, DependencyObject))
        For i = 0 To System.Windows.Media.VisualTreeHelper.GetChildrenCount(node) - 1
            If ContainsScrollViewer(System.Windows.Media.VisualTreeHelper.GetChild(node, i)) Then Return True
        Next
        Return False
    End Function

    Private Function FindMenuByTag(items As System.Collections.IEnumerable, tag As Object) As MenuItem
        For Each obj In items
            Dim mi = TryCast(obj, MenuItem)
            If mi Is Nothing Then Continue For
            If Equals(mi.Tag, tag) Then Return mi
            Dim found = FindMenuByTag(mi.Items, tag)
            If found IsNot Nothing Then Return found
        Next
        Return Nothing
    End Function

    Private Function FirstGroupChunkSize(items As System.Collections.IEnumerable) As Integer
        For Each obj In items
            Dim mi = TryCast(obj, MenuItem)
            If mi Is Nothing OrElse Not MenuGrouping.GroupTag.Equals(mi.Tag) Then Continue For
            Return MenuGrouping.CountSelectable(mi.Items)
        Next
        Return -1
    End Function

    Private Sub CheckSchemeAndColorMenus(w As CommanderWindow)
        ' Colour scheme submenu adapts to panel height: flat when tall, grouped when short.
        Dim schemeOk = False
        Dim schemeDetail = "missing"
        Try
            w.PanelHeightOverrideForTest = w.MenuItemRowHeight() * 30 + 8
            Dim tallBudget = w.MenuItemBudget()
            Dim cfgTop = w.MenuBar.Items.OfType(Of MenuItem)().First(Function(m) "menu.configuration".Equals(m.Tag))
            cfgTop.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, cfgTop))
            Dim schemeTop = FindMenuByTag(cfgTop.Items, "look.schemes")
            If schemeTop IsNot Nothing Then
                schemeTop.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, schemeTop))
                Dim tallV As New List(Of String)()
                Dim tallLeaves As New List(Of MenuItem)()
                MenuGrouping.AuditLevels(schemeTop.Items, "look.schemes", tallV, tallLeaves, tallBudget)
                Dim tallIds = tallLeaves.Select(Function(m) TryCast(m.Tag, String)).Where(Function(s) Not String.IsNullOrEmpty(s)).ToHashSet(StringComparer.OrdinalIgnoreCase)
                Dim tallFlat = Not schemeTop.Items.OfType(Of MenuItem)().Any(Function(m) m.HasItems)
                Dim tallBuiltins = SchemeLibrary.BuiltinOrder.All(Function(id) tallIds.Contains(id))

                w.PanelHeightOverrideForTest = w.MenuItemRowHeight() * 6 + 8
                Dim shortBudget = w.MenuItemBudget()
                schemeTop.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, schemeTop))
                Dim shortV As New List(Of String)()
                Dim shortLeaves As New List(Of MenuItem)()
                MenuGrouping.AuditLevels(schemeTop.Items, "look.schemes", shortV, shortLeaves, shortBudget)
                Dim shortIds = shortLeaves.Select(Function(m) TryCast(m.Tag, String)).Where(Function(s) Not String.IsNullOrEmpty(s)).ToHashSet(StringComparer.OrdinalIgnoreCase)
                Dim shortGrouped = schemeTop.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
                Dim shortNoRanges = Not HasRangeGroup(schemeTop.Items)
                Dim shortBuiltins = SchemeLibrary.BuiltinOrder.All(Function(id) shortIds.Contains(id))

                schemeOk = tallV.Count = 0 AndAlso tallFlat AndAlso tallBuiltins AndAlso
                           shortBudget = 6 AndAlso shortNoRanges AndAlso shortGrouped AndAlso shortBuiltins
                schemeDetail = $"tallB={tallBudget} tallFlat={tallFlat} tallV={tallV.Count} tallIds={tallIds.Count} | shortB={shortBudget} shortGrp={shortGrouped} shortNoRanges={shortNoRanges} shortIds={shortIds.Count}"
            End If
        Finally
            w.PanelHeightOverrideForTest = Nothing
        End Try
        Check("menus:two-level-schemes", schemeOk, schemeDetail)

        ' ColorBox palette has 16 classic colours -> 2 groups of 8, click updates value.
        Dim picked = ""
        Dim box As New ColorBox("test colour", "#000000", Sub(hex) picked = hex)
        Dim cv As New List(Of String)()
        Dim colorLeaves As New List(Of MenuItem)()
        MenuGrouping.AuditLevels(box.PaletteMenu.Items, "colorbox", cv, colorLeaves)
        Dim targetSwatch = colorLeaves.FirstOrDefault(Function(m) "#55FF55".Equals(m.Tag))
        If targetSwatch IsNot Nothing Then targetSwatch.RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
        Check("menus:two-level-colorbox", cv.Count = 0 AndAlso colorLeaves.Count = ColorBox.Classic.Length AndAlso picked = "#55FF55",
              String.Join("; ", cv) & " | leaves=" & colorLeaves.Count & " picked=" & picked)
    End Sub

    Private Sub CheckDynamicMenus(w As CommanderWindow, scratch As String)
        Dim host = w.LeftHost
        ' The hotlist's pin row is offered only for a real folder.
        host.NavigateTo(scratch)
        SelfTest.PumpUntilListed(host, scratch)

        Dim tallHeight = w.MenuItemRowHeight() * 30 + 8
        Dim shortHeight = w.MenuItemRowHeight() * 6 + 8
        Try
            Dim hasScroll = ContextMenuHasScrollViewer(w)
            Check("menus:context-menu-scrollable", hasScroll, $"hasScroll={hasScroll}")

            ' 1. Tabs: flat with no anonymous (1-N) range groups at both tall and short heights; order & click preserved.
            host.State.Tabs.Clear()
            For i = 1 To 15
                host.State.Tabs.Add(New PanelTab("C:\tab" & i))
            Next
            w.PanelHeightOverrideForTest = tallHeight
            Dim tallBudget = w.MenuItemBudget()
            Dim tallTabs = w.BuildTabMenu(host)
            Dim tallTabsFlat = Not tallTabs.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            Dim tallTabV As New List(Of String)()
            Dim tallTabLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(tallTabs.Items, "tabs", tallTabV, tallTabLeaves, tallBudget)

            w.PanelHeightOverrideForTest = shortHeight
            Dim shortBudget = w.MenuItemBudget()
            Dim shortTabs = w.BuildTabMenu(host)
            Dim tabLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(shortTabs.Items, "tabs", New List(Of String)(), tabLeaves, shortBudget)
            Dim tabNoRanges = Not HasRangeGroup(shortTabs.Items)
            tabLeaves(11).RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
            Check("menus:dynamic-tabs",
                  tallTabsFlat AndAlso tallTabV.Count = 0 AndAlso tallTabLeaves.Count = 15 AndAlso
                  shortBudget = 6 AndAlso tabNoRanges AndAlso tabLeaves.Count = 15 AndAlso host.State.ActiveTab = 11,
                  $"tallFlat={tallTabsFlat} tallV={tallTabV.Count} shortB={shortBudget} noRanges={tabNoRanges} leaves={tabLeaves.Count} active={host.State.ActiveTab}")

            ' 2. Folder history: flat with no anonymous (1-N) range groups.
            w.SetPanelNumber(PanelOptions.HistoryShownSetting, 20)
            For i = 1 To 14
                host.State.History.Add("C:\hist" & i)
            Next
            w.PanelHeightOverrideForTest = tallHeight
            Dim tallHist = w.BuildHistoryMenu(host)
            Dim tallHistFlat = Not tallHist.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            Dim tallHistV As New List(Of String)()
            Dim tallHistLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(tallHist.Items, "history", tallHistV, tallHistLeaves, tallBudget)

            w.PanelHeightOverrideForTest = shortHeight
            Dim shortHist = w.BuildHistoryMenu(host)
            Dim histLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(shortHist.Items, "history", New List(Of String)(), histLeaves, shortBudget)
            Dim histNoRanges = Not HasRangeGroup(shortHist.Items)
            Check("menus:dynamic-history",
                  tallHistFlat AndAlso tallHistV.Count = 0 AndAlso tallHistLeaves.Count >= 15 AndAlso
                  histNoRanges AndAlso histLeaves.Count >= 15,
                  $"tallFlat={tallHistFlat} tallV={tallHistV.Count} noRanges={histNoRanges} leaves={histLeaves.Count}")

            ' 3. Command history: flat with no anonymous (1-N) range groups, click fills CommandLine.
            w.Commands.Lines.Clear()
            For i = 1 To 14
                w.Commands.Add("echo " & i)
            Next
            w.PanelHeightOverrideForTest = tallHeight
            Dim tallCmds = w.BuildCommandHistoryMenu()
            Dim tallCmdsFlat = tallCmds.Items.OfType(Of MenuItem)().Count() = 14 AndAlso tallCmds.Items.OfType(Of MenuItem)().All(Function(m) Not m.HasItems)
            Dim tallCmdV As New List(Of String)()
            Dim tallCmdLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(tallCmds.Items, "cmdhistory", tallCmdV, tallCmdLeaves, tallBudget)

            w.PanelHeightOverrideForTest = shortHeight
            Dim shortCmds = w.BuildCommandHistoryMenu()
            Dim cmdLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(shortCmds.Items, "cmdhistory", New List(Of String)(), cmdLeaves, shortBudget)
            Dim cmdNoRanges = Not HasRangeGroup(shortCmds.Items)
            Dim chosenCmd = CStr(cmdLeaves(10).Tag)
            cmdLeaves(10).RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
            Check("menus:dynamic-command-history",
                  tallCmdsFlat AndAlso tallCmdV.Count = 0 AndAlso tallCmdLeaves.Count = 14 AndAlso
                  cmdNoRanges AndAlso cmdLeaves.Count = 14 AndAlso w.CommandLine.Text = chosenCmd,
                  $"tallFlat={tallCmdsFlat} noRanges={cmdNoRanges} leaves={cmdLeaves.Count} text={w.CommandLine.Text}")

            ' 4. Hotlist: 12 root entries + separator + submenu with 12 entries + 3 tail = 27 leaves, no range groups.
            Dim hl As New Hotlist()
            For i = 1 To 12
                hl.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.Entry, .Title = "Folder " & i, .Folder = "C:\hl" & i, .Level = 0})
            Next
            hl.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.Separator, .Level = 0})
            hl.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.SubMenu, .Title = "Projects", .Level = 0})
            For i = 1 To 6
                hl.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.Entry, .Title = "Proj " & i, .Folder = "C:\proj" & i, .Level = 1})
            Next
            hl.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.Separator, .Level = 1})
            For i = 7 To 12
                hl.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.Entry, .Title = "Proj " & i, .Folder = "C:\proj" & i, .Level = 1})
            Next
            w.Hotlist = hl
            w.PanelHeightOverrideForTest = tallHeight
            Dim tallHl = w.BuildHotlistMenu(host)
            Dim tallHlProj = tallHl.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) "Projects".Equals(TryCast(m.Header, String)))
            Dim tallHlFlat = Not tallHl.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag)) AndAlso
                             tallHlProj IsNot Nothing AndAlso
                             Not tallHlProj.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            Dim tallHlV As New List(Of String)()
            Dim tallHlLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(tallHl.Items, "hotlist", tallHlV, tallHlLeaves, tallBudget)

            w.PanelHeightOverrideForTest = shortHeight
            Dim shortHl = w.BuildHotlistMenu(host)
            Dim hlLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(shortHl.Items, "hotlist", New List(Of String)(), hlLeaves, shortBudget)
            Dim hlNoRanges = Not HasRangeGroup(shortHl.Items)
            Dim shortHlProj = shortHl.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) "Projects".Equals(TryCast(m.Header, String)))
            Dim hlSepKept = shortHl.Items.OfType(Of Separator)().Count() >= 2 AndAlso
                            shortHlProj IsNot Nothing AndAlso shortHlProj.Items.OfType(Of Separator)().Count() = 1
            Check("menus:dynamic-hotlist",
                  tallHlFlat AndAlso tallHlV.Count = 0 AndAlso tallHlLeaves.Count = 27 AndAlso
                  hlNoRanges AndAlso hlSepKept AndAlso hlLeaves.Count = 27,
                  $"tallFlat={tallHlFlat} noRanges={hlNoRanges} sepKept={hlSepKept} leaves={hlLeaves.Count}")

            ' 5. User commands: tall flat, short keeps semantic groups (Own / Helper) with no range chunks.
            Dim ctx As New ActionContext() With {.Folder = scratch, .Host = host}
            Dim own = Enumerable.Range(1, 8).Select(Function(i) New UserCommand() With {.Id = "em_u" & i, .Name = "Own " & i, .Program = "cmd.exe"}).ToList()
            Dim helpers = Enumerable.Range(1, 6).Select(Function(i) New UserCommand() With {.Id = "helper.h" & i, .Name = "Helper " & i, .Program = "cmd.exe"}).ToList()
            w.PanelHeightOverrideForTest = tallHeight
            Dim tallUser = w.BuildUserMenu(ctx, own, helpers)
            Dim tallUserFlat = tallUser.Items.OfType(Of MenuItem)().All(Function(m) Not m.HasItems)
            Dim tallUserV As New List(Of String)()
            Dim tallUserLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(tallUser.Items, "usermenu", tallUserV, tallUserLeaves, tallBudget)
            Dim tallUserTags = tallUserLeaves.Select(Function(m) TryCast(m.Tag, UserCommand)?.Id).Where(Function(id) id IsNot Nothing).Count()

            w.PanelHeightOverrideForTest = shortHeight
            Dim shortUser = w.BuildUserMenu(ctx, own, helpers)
            Dim userLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(shortUser.Items, "usermenu", New List(Of String)(), userLeaves, shortBudget)
            Dim userSemantic = shortUser.Items.OfType(Of MenuItem)().Count(Function(m) MenuGrouping.GroupTag.Equals(m.Tag)) = 2
            Dim userNoRanges = Not HasRangeGroup(shortUser.Items)
            Dim allTags = userLeaves.Select(Function(m) TryCast(m.Tag, UserCommand)?.Id).Where(Function(id) id IsNot Nothing).Count()
            Check("menus:dynamic-user-commands",
                  tallUserFlat AndAlso tallUserV.Count = 0 AndAlso tallUserTags = 14 AndAlso
                  userSemantic AndAlso userNoRanges AndAlso allTags = 14,
                  $"tallFlat={tallUserFlat} semantic={userSemantic} noRanges={userNoRanges} tags={allTags}")

            ' 6. Saved working lists: flat with no anonymous (1-N) range groups.
            Dim wlNames = Enumerable.Range(1, 13).Select(Function(i) "List " & i).ToList()
            w.PanelHeightOverrideForTest = tallHeight
            Dim tallWl = w.BuildSavedWorkingListsMenu(host, wlNames)
            Dim tallWlFlat = tallWl.Items.OfType(Of MenuItem)().All(Function(m) Not m.HasItems)
            Dim tallWlV As New List(Of String)()
            Dim tallWlLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(tallWl.Items, "saved-wl", tallWlV, tallWlLeaves, tallBudget)

            w.PanelHeightOverrideForTest = shortHeight
            Dim shortWl = w.BuildSavedWorkingListsMenu(host, wlNames)
            Dim wlLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(shortWl.Items, "saved-wl", New List(Of String)(), wlLeaves, shortBudget)
            Dim wlNoRanges = Not HasRangeGroup(shortWl.Items)
            Check("menus:dynamic-working-lists",
                  tallWlFlat AndAlso tallWlV.Count = 0 AndAlso tallWlLeaves.Count = 14 AndAlso
                  wlNoRanges AndAlso wlLeaves.Count = 14,
                  $"tallFlat={tallWlFlat} noRanges={wlNoRanges} leaves={wlLeaves.Count}")

            ' 7. Sub-bar menu: 14 items + separator stay flat with separator preserved and no range groups.
            Dim subBar As New BarItem() With {.Type = BarItemType.SubBar, .Caption = "BigBar"}
            For i = 1 To 7
                subBar.Items.Add(BarItem.Button(ButtonKind.Action, "panel.reread"))
            Next
            subBar.Items.Add(BarItem.Separator())
            For i = 8 To 14
                subBar.Items.Add(BarItem.Button(ButtonKind.Action, "panel.reread"))
            Next
            w.PanelHeightOverrideForTest = tallHeight
            Dim tallBar = w.BuildSubBarMenu(subBar)
            Dim tallBarFlat = tallBar.Items.OfType(Of MenuItem)().All(Function(m) Not m.HasItems)
            Dim tallBarV As New List(Of String)()
            Dim tallBarLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(tallBar.Items, "subbar", tallBarV, tallBarLeaves, tallBudget)

            w.PanelHeightOverrideForTest = shortHeight
            Dim shortBar = w.BuildSubBarMenu(subBar)
            Dim barLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(shortBar.Items, "subbar", New List(Of String)(), barLeaves, shortBudget)
            Dim barFlat = shortBar.Items.OfType(Of MenuItem)().All(Function(m) Not m.HasItems)
            Dim barSepKept = shortBar.Items.OfType(Of Separator)().Count() = 1
            Dim barNoRanges = Not HasRangeGroup(shortBar.Items)
            Check("menus:dynamic-subbar",
                  tallBarFlat AndAlso tallBarV.Count = 0 AndAlso tallBarLeaves.Count = 14 AndAlso
                  barFlat AndAlso barSepKept AndAlso barNoRanges AndAlso barLeaves.Count = 14 AndAlso barLeaves.All(Function(m) TypeOf m.Tag Is BarItem),
                  $"tallFlat={tallBarFlat} barFlat={barFlat} sepKept={barSepKept} noRanges={barNoRanges} leaves={barLeaves.Count}")

            ' 8. Drive menu with 12 drives & Virtual disks with 12 disks.
            Dim fakeDrives = Enumerable.Range(0, 12).Select(Function(i)
                                                                Dim ch = ChrW(AscW("C"c) + i)
                                                                Return New DriveEntry(ch & ":\", DriveType.Fixed) With {.Ready = True, .Label = "Disk " & ch, .TotalBytes = 1000, .FreeBytes = 500}
                                                            End Function).ToList()
            ' A bar with an open menu keeps its buttons until the menu closes (FILEDO-1149).
            host.SetDrives(fakeDrives.Take(2).ToList())
            Dim standing = host.DriveButtons.Children.OfType(Of FrameworkElement)().Last()
            Dim openMenu As New ContextMenu()
            standing.ContextMenu = openMenu
            Dim isOpen = host.MenuIsOpen
            host.MenuIsOpen = Function(m) m Is openMenu
            host.SetDrives(fakeDrives.Take(3).ToList())
            host.SetDrives(fakeDrives)
            Dim kept = host.DriveButtons.Children.Contains(standing) AndAlso host.Drives.Count = 2
            host.MenuIsOpen = isOpen
            openMenu.RaiseEvent(New RoutedEventArgs(ContextMenu.ClosedEvent))
            Check("menus:drive-bar-waits-for-menu", kept AndAlso Not host.DriveButtons.Children.Contains(standing) AndAlso host.Drives.Count = 12,
                  "kept=" & kept & " drives=" & host.Drives.Count)
            Dim savedStore = VirtualDisks.StoreForTest
            Dim savedRunner = VirtualDisks.RunForTest
            Try
                VirtualDisks.StoreForTest = False
                Dim jsonDisks = String.Join(",", Enumerable.Range(1, 12).Select(Function(i)
                                                                                    Dim mnt = If(i <= 6, "{""letter"":""" & ChrW(AscW("M"c) + i) & ":""}", "null")
                                                                                    Return "{""kind"":""container"",""name"":""vd" & i & """,""path"":""D:\\vd" & i & ".fdd"",""container_id"":""c" & i & """,""registered"":true,""protection"":""obfuscated"",""mount"":" & mnt & "}"
                                                                                End Function))
                VirtualDisks.RunForTest = Function(args, pw) New DiskRun With {.ExitCode = 0, .Output = "{""schema"":""filedo.vd-status"",""version"":1,""disks"":[" & jsonDisks & "]}"}
                w.DisksInline = True

                w.PanelHeightOverrideForTest = tallHeight
                Dim tallDriveMenu = w.BuildDriveMenu(host)
                Dim tallDrvDisks = FindMenuByTag(tallDriveMenu.Items, "place.disks")
                Dim tallDrvFlat = Not tallDriveMenu.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag)) AndAlso
                                  tallDrvDisks IsNot Nothing AndAlso
                                  Not tallDrvDisks.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag)) AndAlso
                                  tallDrvDisks.Items.OfType(Of MenuItem)().Count(Function(m) TypeOf m.Tag Is VirtualDisk) = 12
                Dim tallDrvV As New List(Of String)()
                Dim tallDrvLeaves As New List(Of MenuItem)()
                MenuGrouping.AuditLevels(tallDriveMenu.Items, "drives", tallDrvV, tallDrvLeaves, tallBudget)

                w.PanelHeightOverrideForTest = shortHeight
                Dim shortDriveMenu = w.BuildDriveMenu(host)
                Dim drvLeaves As New List(Of MenuItem)()
                MenuGrouping.AuditLevels(shortDriveMenu.Items, "drives", New List(Of String)(), drvLeaves, shortBudget)
                Dim drvSemantic = shortDriveMenu.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
                Dim drvNoRanges = Not HasRangeGroup(shortDriveMenu.Items)
                Dim shortDrvDisks = FindMenuByTag(shortDriveMenu.Items, "place.disks")
                Dim shortDisksGrouped = shortDrvDisks IsNot Nothing AndAlso shortDrvDisks.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
                Dim vdTags = drvLeaves.Where(Function(m) TypeOf m.Tag Is VirtualDisk).Count()
                Check("menus:dynamic-drives-and-vdisks",
                      tallDrvFlat AndAlso tallDrvV.Count = 0 AndAlso
                      drvSemantic AndAlso drvNoRanges AndAlso shortDisksGrouped AndAlso vdTags = 12,
                      $"tallFlat={tallDrvFlat} tallV={tallDrvV.Count} semantic={drvSemantic} noRanges={drvNoRanges} disksGrp={shortDisksGrouped} vdTags={vdTags}")
            Finally
                VirtualDisks.StoreForTest = savedStore
                VirtualDisks.RunForTest = savedRunner
            End Try

            ' 9. Send target menu with 12 drives: flat with no anonymous (1-N) range groups.
            Dim sendEntries = Enumerable.Range(1, 12).Select(Function(i) Tuple.Create("Target " & i, CType(Sub()
                                                                                                           End Sub, Action))).ToList()
            w.PanelHeightOverrideForTest = tallHeight
            Dim tallSend = w.BuildSendTargetMenu(New List(Of ExchangeDeviceRow)(), sendEntries, ctx)
            Dim tallSendFlat = Not tallSend.Items.OfType(Of MenuItem)().Any(Function(m) MenuGrouping.GroupTag.Equals(m.Tag))
            Dim tallSendV As New List(Of String)()
            Dim tallSendLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(tallSend.Items, "send", tallSendV, tallSendLeaves, tallBudget)

            w.PanelHeightOverrideForTest = shortHeight
            Dim shortSend = w.BuildSendTargetMenu(New List(Of ExchangeDeviceRow)(), sendEntries, ctx)
            Dim sendLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(shortSend.Items, "send", New List(Of String)(), sendLeaves, shortBudget)
            Dim sendNoRanges = Not HasRangeGroup(shortSend.Items)
            Check("menus:dynamic-send-targets",
                  tallSendFlat AndAlso tallSendV.Count = 0 AndAlso tallSendLeaves.Count = 12 AndAlso
                  sendNoRanges AndAlso sendLeaves.Count = 12,
                  $"tallFlat={tallSendFlat} noRanges={sendNoRanges} leaves={sendLeaves.Count}")
        Finally
            w.PanelHeightOverrideForTest = Nothing
        End Try

        ' FILEDO-0651 (NAV-08): BuildDriveMenu formats drive sizes using UI language culture, not OS CurrentCulture.
        Dim savedCulture = Globalization.CultureInfo.CurrentCulture
        Try
            Globalization.CultureInfo.CurrentCulture = Globalization.CultureInfo.GetCultureInfo("de-DE")
            ' The panel asks its own drive again in the background and writes the answer into the same entry, so that question is answered here.
            DriveProbe.QueryForTest = Function(e) True
            ' The row passes its own drive list: the live host drives (refreshed in the background, or held back while a menu is open) never reach it.
            Dim demoDrive = New DriveEntry("C:\", DriveType.Fixed) With {.Ready = True, .Label = "Sys", .TotalBytes = 1500L * 1024L * 1024L, .FreeBytes = 1536L * 1024L * 1024L}
            Dim dm = w.BuildDriveMenu(host, New List(Of DriveEntry) From {demoDrive})
            Dim firstHeader = dm.Items.OfType(Of MenuItem)().Select(Function(m) If(TryCast(m.Header, String), "")).FirstOrDefault(Function(h) h.StartsWith("_C  ", StringComparison.Ordinal))
            Dim expectedHeader = "_C  " & demoDrive.Describe(w.LanguageCode, CommanderWindow.CultureFor(w.LanguageCode))
            Check("menus:drive-menu-culture", String.Equals(firstHeader, expectedHeader, StringComparison.Ordinal),
                  If(firstHeader, "missing") & " vs " & expectedHeader)
        Finally
            DriveProbe.QueryForTest = Nothing
            Globalization.CultureInfo.CurrentCulture = savedCulture
        End Try
    End Sub

    ' FILEDO-1621: selection context menu uses real ActionRegistry IDs with shortcut hints, and
    ' classic TC/DN/NC commands appear in main menus in both schemes (flat and grouped).
    Private Sub CheckSelectionContextAndClassicParity(w As CommanderWindow, scratch As String)
        Dim allSelIds = CommanderWindow.SelectionContextActionIds()
        Dim missingOrNotRunnable = allSelIds.Where(Function(id)
                                                       Dim act = w.Actions.Find(id)
                                                       Return act Is Nothing OrElse Not act.CanRun
                                                   End Function).ToList()

        Dim sampleDir = Path.Combine(scratch, "sel-parity")
        Directory.CreateDirectory(sampleDir)
        Dim sampleFile = Path.Combine(sampleDir, "sample.txt")
        File.WriteAllText(sampleFile, "parity")
        w.LeftHost.NavigateTo(sampleDir)
        SelfTest.PumpUntilListed(w.LeftHost, sampleDir)
        w.LeftHost.View.List.SetItems(New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("sample.txt", 6, DateTime.Now, False) With {.FullPath = sampleFile}
        }, "sample.txt")

        Dim collectLeaves As Action(Of System.Collections.IEnumerable, List(Of MenuItem)) = Nothing
        collectLeaves = Sub(items As System.Collections.IEnumerable, target As List(Of MenuItem))
                            For Each obj In items
                                Dim mi = TryCast(obj, MenuItem)
                                If mi Is Nothing OrElse mi.Visibility = Visibility.Collapsed Then Continue For
                                If mi.HasItems Then
                                    collectLeaves(mi.Items, target)
                                Else
                                    target.Add(mi)
                                End If
                            Next
                        End Sub

        Dim requiredBound = {"files.copy", "files.move", "folder.new", "files.delete", "mark.all", "mark.invert", "mark.mask"}
        Dim selIssues As New List(Of String)()
        Dim savedHeight = w.PanelHeightOverrideForTest
        Try
            w.PanelHeightOverrideForTest = w.MenuItemRowHeight() * 30 + 8
            For Each scheme In {KeyScheme.TotalCommander, KeyScheme.NortonDos}
                w.SetScheme(scheme)
                Dim selMenu = w.BuildSelectionContextMenu(w.LeftHost, New Point(0, 0))
                Dim fileBranch = selMenu.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) String.Equals(TryCast(m.Tag, String), "ctx.file", StringComparison.Ordinal))
                Dim selectBranch = selMenu.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) String.Equals(TryCast(m.Tag, String), "ctx.select", StringComparison.Ordinal))
                If fileBranch Is Nothing Then
                    selIssues.Add($"{scheme}:ctx.file-missing")
                    Continue For
                End If
                If selectBranch Is Nothing Then
                    selIssues.Add($"{scheme}:ctx.select-missing")
                    Continue For
                End If
                Dim fileLeaves As New List(Of MenuItem)()
                Dim selectLeaves As New List(Of MenuItem)()
                collectLeaves(fileBranch.Items, fileLeaves)
                collectLeaves(selectBranch.Items, selectLeaves)
                Dim fileById = fileLeaves.Where(Function(m) TypeOf m.Tag Is String).ToDictionary(Function(m) CStr(m.Tag), Function(m) m, StringComparer.Ordinal)
                Dim selectById = selectLeaves.Where(Function(m) TypeOf m.Tag Is String).ToDictionary(Function(m) CStr(m.Tag), Function(m) m, StringComparer.Ordinal)
                For Each id In CommanderWindow.SelectionFileActionIds
                    Dim mi As MenuItem = Nothing
                    If Not fileById.TryGetValue(id, mi) Then
                        selIssues.Add($"{scheme}:file-missing:{id}")
                    ElseIf Not String.Equals(mi.InputGestureText, w.Bindings.KeyText(id), StringComparison.Ordinal) Then
                        selIssues.Add($"{scheme}:file-key:{id}")
                    End If
                Next
                For Each id In CommanderWindow.SelectionSelectActionIds
                    Dim mi As MenuItem = Nothing
                    If Not selectById.TryGetValue(id, mi) Then
                        selIssues.Add($"{scheme}:select-missing:{id}")
                    ElseIf Not String.Equals(mi.InputGestureText, w.Bindings.KeyText(id), StringComparison.Ordinal) Then
                        selIssues.Add($"{scheme}:select-key:{id}")
                    End If
                Next
                For Each id In requiredBound
                    Dim mi As MenuItem = Nothing
                    Dim found = fileById.TryGetValue(id, mi) OrElse selectById.TryGetValue(id, mi)
                    If Not found OrElse String.IsNullOrEmpty(mi.InputGestureText) Then
                        selIssues.Add($"{scheme}:empty-key:{id}")
                    End If
                Next
            Next
        Finally
            w.PanelHeightOverrideForTest = savedHeight
            w.SetScheme(KeyScheme.TotalCommander)
        End Try
        Check("menus:selection-context-actions",
              CommanderWindow.SelectionFileActionIds.Length = 11 AndAlso
              CommanderWindow.SelectionSelectActionIds.Length = 4 AndAlso
              missingOrNotRunnable.Count = 0 AndAlso selIssues.Count = 0,
              $"count={allSelIds.Count} badIds={String.Join(",", missingOrNotRunnable)} issues={String.Join(",", selIssues)}")

        Dim parityIssues As New List(Of String)()
        Try
            Dim heights = {Tuple.Create("flat", 2000.0),
                           Tuple.Create("grouped", w.MenuItemRowHeight() * 9 + 8)}
            Dim viewIds = {"view.quick", "view.branch", "view.thumbnails"}
            For Each h In heights
                w.PanelHeightOverrideForTest = h.Item2
                For Each scheme In {KeyScheme.TotalCommander, KeyScheme.NortonDos}
                    w.SetScheme(scheme)
                    Dim tops = w.MenuTops().ToDictionary(Function(m) CStr(m.Tag), Function(m) m, StringComparer.Ordinal)
                    For Each top In tops.Values
                        top.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, top))
                    Next
                    Dim checkAction = Sub(menuTag As String, actionId As String)
                                          Dim top As MenuItem = Nothing
                                          If Not tops.TryGetValue(menuTag, top) Then
                                              parityIssues.Add($"{h.Item1}:{scheme}:{menuTag}:top-missing")
                                              Return
                                          End If
                                          Dim leaves As New List(Of MenuItem)()
                                          collectLeaves(top.Items, leaves)
                                          Dim match = leaves.FirstOrDefault(Function(m) TryCast(m.Tag, CommanderAction)?.Id = actionId)
                                          Dim expectedKey = w.Bindings.KeyText(actionId)
                                          If match Is Nothing Then
                                              parityIssues.Add($"{h.Item1}:{scheme}:{menuTag}:missing:{actionId}")
                                          ElseIf String.IsNullOrEmpty(expectedKey) OrElse Not String.Equals(match.InputGestureText, expectedKey, StringComparison.Ordinal) Then
                                              parityIssues.Add($"{h.Item1}:{scheme}:{menuTag}:key:{actionId}:{match.InputGestureText}!={expectedKey}")
                                          End If
                                      End Sub
                    checkAction("menu.commands", "find.files")
                    Dim findExpected = w.Bindings.KeyText("find.files")
                    If Not String.Equals(findExpected, "Alt+F7", StringComparison.Ordinal) Then
                        parityIssues.Add($"{h.Item1}:{scheme}:find.files-expected:{findExpected}")
                    End If
                    Dim viewMenus = If(scheme = KeyScheme.TotalCommander, New String() {"menu.show"}, New String() {"menu.left", "menu.right"})
                    For Each vm In viewMenus
                        For Each vid In viewIds
                            checkAction(vm, vid)
                        Next
                    Next
                Next
            Next
        Finally
            w.PanelHeightOverrideForTest = savedHeight
            w.SetScheme(KeyScheme.TotalCommander)
        End Try
        Check("menus:classic-parity-main-menus", parityIssues.Count = 0, String.Join(",", parityIssues))
    End Sub

End Module
