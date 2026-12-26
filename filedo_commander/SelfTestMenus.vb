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
            CheckLocalizationAndRefresh(w)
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
        For Each top In w.MenuTops()
            w.RefreshMenu(top)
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
        Check("menus:two-level-tc-limits", tcViolations.Count = 0 AndAlso tcParity AndAlso tcNoDups AndAlso noHelpTop AndAlso tcSingleItemTops.Count = 0 AndAlso cmdHasHelp AndAlso cfgFirst = "app.settings",
              String.Join("; ", tcViolations) & " | expected=" & tcExpected.Count & " actual=" & tcLeafActions.Count & " singleTops=" & String.Join(",", tcSingleItemTops) & " cmdHasHelp=" & cmdHasHelp & " first=" & cfgFirst)

        ' Verify Norton/DOS scheme.
        w.SetScheme(KeyScheme.NortonDos)
        Dim ncViolations As New List(Of String)()
        Dim ncLeafActions As New List(Of String)()
        Dim ncSingleItemTops As New List(Of String)()
        For Each top In w.MenuTops()
            w.RefreshMenu(top)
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
        Check("menus:two-level-nc-limits", ncViolations.Count = 0 AndAlso ncExpected.SetEquals(ncActual) AndAlso ncSingleItemTops.Count = 0 AndAlso optFirst = "app.settings",
              String.Join("; ", ncViolations) & " | expected=" & ncExpected.Count & " actual=" & ncActual.Count & " singleTops=" & String.Join(",", ncSingleItemTops) & " first=" & optFirst)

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
                             "menu.group.backgroundQueue", "menu.group.programFunctions", "menu.group.fms", "menu.group.streams", "menu.group.doc2html", "menu.group.cyrflipScreen", "menu.group.cyrflipFiles", "menu.group.shareManager"}
                Dim value = CommanderText.T(key, lang)
                If String.IsNullOrWhiteSpace(value) OrElse value = key Then badLabels.Add(lang & ":" & key)
            Next
        Next
        Check("menus:two-level-localized-and-refresh", emptyCollapsed AndAlso badLabels.Count = 0,
              "emptyCollapsed=" & emptyCollapsed & " bad=" & String.Join(",", badLabels))
    End Sub

    Private Sub CheckSchemeAndColorMenus(w As CommanderWindow)
        ' Colour scheme submenu has 10 built-ins + 2 management items = 12 -> grouped into Classic/Modern + tail.
        Dim cfgTop = w.MenuBar.Items.OfType(Of MenuItem)().First(Function(m) "menu.configuration".Equals(m.Tag))
        Dim schemeTop = cfgTop.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) "look.schemes".Equals(m.Tag))
        Dim schemeOk = False
        Dim schemeDetail = "missing"
        If schemeTop IsNot Nothing Then
            schemeTop.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, schemeTop))
            Dim v As New List(Of String)()
            Dim leaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(schemeTop.Items, "look.schemes", v, leaves)
            Dim ids = leaves.Select(Function(m) TryCast(m.Tag, String)).Where(Function(s) Not String.IsNullOrEmpty(s)).ToHashSet(StringComparer.OrdinalIgnoreCase)
            Dim allBuiltins = SchemeLibrary.BuiltinOrder.All(Function(id) ids.Contains(id))
            schemeOk = v.Count = 0 AndAlso allBuiltins AndAlso schemeTop.Items.OfType(Of MenuItem)().Any(Function(m) m.HasItems)
            schemeDetail = String.Join("; ", v) & " | ids=" & ids.Count
        End If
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

        ' 1. Tabs: <10 flat, >=10 grouped, order & click preserved.
        host.State.Tabs.Clear()
        For i = 1 To 5
            host.State.Tabs.Add(New PanelTab("C:\tab" & i))
        Next
        Dim smallTabs = w.BuildTabMenu(host)
        Dim smallTabsFlat = smallTabs.Items.OfType(Of MenuItem)().Count() = 5 AndAlso smallTabs.Items.OfType(Of MenuItem)().All(Function(m) Not m.HasItems)
        For i = 6 To 15
            host.State.Tabs.Add(New PanelTab("C:\tab" & i))
        Next
        Dim bigTabs = w.BuildTabMenu(host)
        Dim tabViolations As New List(Of String)()
        Dim tabLeaves As New List(Of MenuItem)()
        MenuGrouping.AuditLevels(bigTabs.Items, "tabs", tabViolations, tabLeaves)
        tabLeaves(11).RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
        Check("menus:dynamic-tabs", smallTabsFlat AndAlso tabViolations.Count = 0 AndAlso tabLeaves.Count = 15 AndAlso host.State.ActiveTab = 11,
              String.Join("; ", tabViolations) & " | leaves=" & tabLeaves.Count & " active=" & host.State.ActiveTab)

        ' 2. Folder history: <10 flat, >=10 grouped.
        w.SetPanelNumber(PanelOptions.HistoryShownSetting, 20)
        For i = 1 To 4
            host.State.History.Add("C:\hist" & i)
        Next
        Dim smallHist = w.BuildHistoryMenu(host)
        Dim smallHistFlat = smallHist.Items.OfType(Of MenuItem)().All(Function(m) Not m.HasItems)
        For i = 5 To 14
            host.State.History.Add("C:\hist" & i)
        Next
        Dim bigHist = w.BuildHistoryMenu(host)
        Dim histViolations As New List(Of String)()
        Dim histLeaves As New List(Of MenuItem)()
        MenuGrouping.AuditLevels(bigHist.Items, "history", histViolations, histLeaves)
        Check("menus:dynamic-history", smallHistFlat AndAlso histViolations.Count = 0 AndAlso histLeaves.Count >= 15,
              String.Join("; ", histViolations) & " | leaves=" & histLeaves.Count)

        ' 3. Command history: <10 flat, >=10 grouped, click fills CommandLine.
        w.Commands.Lines.Clear()
        For i = 1 To 3
            w.Commands.Add("echo " & i)
        Next
        Dim smallCmds = w.BuildCommandHistoryMenu()
        Dim smallCmdsFlat = smallCmds.Items.OfType(Of MenuItem)().Count() = 3 AndAlso smallCmds.Items.OfType(Of MenuItem)().All(Function(m) Not m.HasItems)
        For i = 4 To 14
            w.Commands.Add("echo " & i)
        Next
        Dim bigCmds = w.BuildCommandHistoryMenu()
        Dim cmdViolations As New List(Of String)()
        Dim cmdLeaves As New List(Of MenuItem)()
        MenuGrouping.AuditLevels(bigCmds.Items, "cmdhistory", cmdViolations, cmdLeaves)
        Dim chosenCmd = CStr(cmdLeaves(10).Tag)
        cmdLeaves(10).RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
        Check("menus:dynamic-command-history", smallCmdsFlat AndAlso cmdViolations.Count = 0 AndAlso cmdLeaves.Count = 14 AndAlso w.CommandLine.Text = chosenCmd,
              String.Join("; ", cmdViolations) & " | leaves=" & cmdLeaves.Count & " text=" & w.CommandLine.Text)

        ' 4. Hotlist: 12 root entries + submenu with 12 entries -> every level < 10.
        Dim hl As New Hotlist()
        For i = 1 To 12
            hl.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.Entry, .Title = "Folder " & i, .Folder = "C:\hl" & i, .Level = 0})
        Next
        hl.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.SubMenu, .Title = "Projects", .Level = 0})
        For i = 1 To 12
            hl.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.Entry, .Title = "Proj " & i, .Folder = "C:\proj" & i, .Level = 1})
        Next
        w.Hotlist = hl
        Dim hlMenu = w.BuildHotlistMenu(host)
        Dim hlViolations As New List(Of String)()
        Dim hlLeaves As New List(Of MenuItem)()
        MenuGrouping.AuditLevels(hlMenu.Items, "hotlist", hlViolations, hlLeaves)
        ' 12 root + 12 nested + 3 tail actions (add, pin, edit) = 27 leaves.
        Check("menus:dynamic-hotlist", hlViolations.Count = 0 AndAlso hlLeaves.Count = 27,
              String.Join("; ", hlViolations) & " | leaves=" & hlLeaves.Count)

        ' 5. User commands: <10 flat, >=10 grouped into User commands / Helper programs.
        Dim ctx As New ActionContext() With {.Folder = scratch, .Host = host}
        Dim own = Enumerable.Range(1, 8).Select(Function(i) New UserCommand() With {.Id = "em_u" & i, .Name = "Own " & i, .Program = "cmd.exe"}).ToList()
        Dim helpers = Enumerable.Range(1, 6).Select(Function(i) New UserCommand() With {.Id = "helper.h" & i, .Name = "Helper " & i, .Program = "cmd.exe"}).ToList()
        Dim smallUser = w.BuildUserMenu(ctx, own.Take(3), helpers.Take(2))
        Dim smallUserFlat = smallUser.Items.OfType(Of MenuItem)().All(Function(m) Not m.HasItems)
        Dim bigUser = w.BuildUserMenu(ctx, own, helpers)
        Dim userViolations As New List(Of String)()
        Dim userLeaves As New List(Of MenuItem)()
        MenuGrouping.AuditLevels(bigUser.Items, "usermenu", userViolations, userLeaves)
        Dim allTags = userLeaves.Select(Function(m) TryCast(m.Tag, UserCommand)?.Id).Where(Function(id) id IsNot Nothing).Count()
        Check("menus:dynamic-user-commands", smallUserFlat AndAlso userViolations.Count = 0 AndAlso allTags = 14,
              String.Join("; ", userViolations) & " | tags=" & allTags)

        ' 6. Saved working lists: <10 flat, >=10 grouped.
        Dim smallWl = w.BuildSavedWorkingListsMenu(host, {"A", "B", "C"})
        Dim smallWlFlat = smallWl.Items.OfType(Of MenuItem)().All(Function(m) Not m.HasItems)
        Dim bigWl = w.BuildSavedWorkingListsMenu(host, Enumerable.Range(1, 13).Select(Function(i) "List " & i).ToList())
        Dim wlViolations As New List(Of String)()
        Dim wlLeaves As New List(Of MenuItem)()
        MenuGrouping.AuditLevels(bigWl.Items, "saved-wl", wlViolations, wlLeaves)
        Check("menus:dynamic-working-lists", smallWlFlat AndAlso wlViolations.Count = 0 AndAlso wlLeaves.Count = 14,
              String.Join("; ", wlViolations) & " | leaves=" & wlLeaves.Count)

        ' 7. Sub-bar menu & Bar menu: >=10 partitioned preserving Tags.
        Dim subBar As New BarItem() With {.Type = BarItemType.SubBar, .Caption = "BigBar"}
        For i = 1 To 14
            subBar.Items.Add(BarItem.Button(ButtonKind.Action, "panel.reread"))
        Next
        Dim barMenu = w.BuildSubBarMenu(subBar)
        Dim barViolations As New List(Of String)()
        Dim barLeaves As New List(Of MenuItem)()
        MenuGrouping.AuditLevels(barMenu.Items, "subbar", barViolations, barLeaves)
        Check("menus:dynamic-subbar", barViolations.Count = 0 AndAlso barLeaves.Count = 14 AndAlso barLeaves.All(Function(m) TypeOf m.Tag Is BarItem),
              String.Join("; ", barViolations) & " | leaves=" & barLeaves.Count)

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
            Dim driveMenu = w.BuildDriveMenu(host)
            Dim drvViolations As New List(Of String)()
            Dim drvLeaves As New List(Of MenuItem)()
            MenuGrouping.AuditLevels(driveMenu.Items, "drives", drvViolations, drvLeaves)
            Dim vdTags = drvLeaves.Where(Function(m) TypeOf m.Tag Is VirtualDisk).Count()
            Check("menus:dynamic-drives-and-vdisks", drvViolations.Count = 0 AndAlso vdTags = 12,
                  String.Join("; ", drvViolations) & " | vdTags=" & vdTags & " totalLeaves=" & drvLeaves.Count)
        Finally
            VirtualDisks.StoreForTest = savedStore
            VirtualDisks.RunForTest = savedRunner
        End Try

        ' 9. Send target menu with 12 drives -> partitioned < 10.
        Dim sendEntries = Enumerable.Range(1, 12).Select(Function(i) Tuple.Create("Target " & i, CType(Sub()
                                                                                                       End Sub, Action))).ToList()
        Dim sendMenu = w.BuildSendTargetMenu(New List(Of ExchangeDeviceRow)(), sendEntries, ctx)
        Dim sendViolations As New List(Of String)()
        Dim sendLeaves As New List(Of MenuItem)()
        MenuGrouping.AuditLevels(sendMenu.Items, "send", sendViolations, sendLeaves)
        Check("menus:dynamic-send-targets", sendViolations.Count = 0 AndAlso sendLeaves.Count = 12,
              String.Join("; ", sendViolations) & " | leaves=" & sendLeaves.Count)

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

End Module
