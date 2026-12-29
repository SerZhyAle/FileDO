Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives

' The window's actions (FILEDO-0402): the handlers of the M1 actions this phase brings, the menus of
' each scheme (Total Commander's with Configuration, Norton's with Options - the same actions), the
' command list, panels on and off, swapping, and the scheme and typing switches. File operations,
' hand-offs and help attach their handlers in their own phases (ActionRegistry.Attach).
Partial Public NotInheritable Class CommanderWindow

    Private _leftShown As Boolean = True
    Private _rightShown As Boolean = True
    Private _fullScreen As Boolean
    Private _beforeFullScreen As WindowState

    Private Sub Attach(id As String, handler As Action(Of ActionContext))
        Actions.Attach(id, handler)
    End Sub

    Private Sub AttachPanel(id As String, handler As Action(Of PanelHost))
        Actions.Attach(id, Sub(c) handler(If(c.Host, ActiveHost)))
    End Sub

    Private Sub AttachActions()
        InitWorkingLists()
        Attach("panel.other", Sub(c)
                                  SetActive(Not _rightActive)
                                  ActiveHost.View.List.Focus()
                              End Sub)
        AttachPartActions()
        AttachQuickViewActions()
        AttachBranchViewActions()
        AttachSearchActions()
        Attach("panel.swap", Sub(c) SwapPanels(False))
        Attach("panel.swapTabs", Sub(c) SwapPanels(True))
        AttachTwoPanelActions()
        AttachPanel("nav.parent", Sub(h) h.GoUp())
        AttachPanel("nav.root", Sub(h) h.NavigateTo(DriveProbe.RootOf(If(h.View.Folder, ""))))
        Attach("nav.into", Sub(c) If Not OpenArchive(c.Host, c.CursorItem) Then c.Host?.NavigateTo(c.Paths(0)))
        AttachPanel("nav.back", Sub(h) h.GoBack())
        AttachPanel("nav.forward", Sub(h) h.GoForward())
        Attach("nav.history", Sub(c) ShowHistory())
        Attach("nav.hotlist", Sub(c) ShowHotlist())
        Attach("nav.driveLeft", Sub(c) ShowDriveMenu(LeftHost))
        Attach("nav.driveRight", Sub(c) ShowDriveMenu(RightHost))
        Attach("nav.leftToCursor", Sub(c) LeftHost.NavigateTo(CursorFolder(c)))
        Attach("nav.rightToCursor", Sub(c) RightHost.NavigateTo(CursorFolder(c)))
        For n = 1 To 9
            Dim index = n
            Attach("nav.hotlist." & n.ToString(Globalization.CultureInfo.InvariantCulture), Sub(c) GoToHotlistEntry(index))
        Next
        AttachPanel("tab.new", Sub(h) h.NewTab())
        AttachPanel("tab.newBackground", Sub(h) h.NewTabAt(h.View.Folder, True))
        AttachPanel("tab.close", Sub(h) h.CloseTab(h.State.ActiveTab))
        AttachPanel("tab.closeOthers", Sub(h) h.CloseOtherTabs())
        AttachPanel("tab.next", Sub(h) h.StepTab(1))
        AttachPanel("tab.prev", Sub(h) h.StepTab(-1))
        Attach("tab.cursorFolder", Sub(c) ActiveHost.NewTabAt(c.Paths(0), False))
        Attach("tab.cursorFolderOther", Sub(c) OtherHost.NewTabAt(c.Paths(0), False))
        Attach("tab.list", Sub(c) ShowTabList())
        Attach("workspace.save", Sub(c) SaveWorkspaceAs())
        Attach("workspace.switch", Sub(c) ShowWorkspaceMenu())
        Attach("workspace.previous", Sub(c) PreviousWorkspace())
        Attach("workspace.manage", Sub(c) ManageWorkspaces())
        AttachPanel("panel.reread", Sub(h) h.Reread())
        AttachPanel("nav.first", Sub(h) h.View.List.HandleKey(Key.Home, ModifierKeys.None))
        AttachPanel("path.edit", Sub(h) h.BeginPathEdit())
        AttachPanel("panel.size", Sub(h) h.ShowSelectionSize())
        Attach("panel.explorer", Sub(c) ShowExplorerMenuAtCursor())
        Attach("panel.selectionMenu", Sub(c) ShowSelectionContextMenuAtCursor())
        Attach("panel.leftOnOff", Sub(c) SetPanelShown(False, Not _leftShown))
        Attach("panel.rightOnOff", Sub(c) SetPanelShown(True, Not _rightShown))
        Attach("panel.inactiveOnOff", Sub(c) SetPanelShown(Not _rightActive, If(_rightActive, Not _leftShown, Not _rightShown)))
        AttachPanel("view.brief", Sub(h) h.SetViewMode(PanelViewMode.Brief))
        AttachPanel("view.full", Sub(h) h.SetViewMode(PanelViewMode.Full))
        AttachPanel("view.thumbnails", Sub(h) h.SetViewMode(If(h.View.List.ViewMode = PanelViewMode.Thumbnails, PanelViewMode.Full, PanelViewMode.Thumbnails)))
        Actions.Find("view.thumbnails").IsChecked = Function() ActiveHost.View.List.ViewMode = PanelViewMode.Thumbnails
        AttachPanel("view.toggle", Sub(h) h.SetViewMode(If(h.View.List.ViewMode = PanelViewMode.Brief, PanelViewMode.Full, PanelViewMode.Brief)))
        Attach("view.hidden", Sub(c) SetShowHidden(Not _showHidden))
        Attach("view.whyColour", Sub(c) ShowWhyColour())
        Actions.Find("view.whyColour").IsEnabled = Function() PaintingRule() IsNot Nothing
        Actions.Find("view.hidden").IsChecked = Function() _showHidden
        Attach("view.stacked", Sub(c) ToggleStacked())
        Attach("view.tree", Sub(c) ShowFolderTree())
        Actions.Find("view.stacked").IsChecked = Function() _stacked
        For Each mode In {IconMode.None, IconMode.Standard, IconMode.Own}
            Dim m = mode
            Dim id = "view.icons." & mode.ToString().ToLowerInvariant()
            Attach(id, Sub(c) SetIconMode(m))
            Actions.Find(id).IsChecked = Function() Icons.Mode = m
        Next
        AttachPanel("mark.insert", Sub(h) h.View.List.HandleKey(Key.Insert, ModifierKeys.None))
        AttachPanel("mark.space", Sub(h) h.View.List.HandleKey(Key.Space, ModifierKeys.None))
        AttachPanel("mark.toCursor", Sub(h) h.View.List.MarkToCursor())
        AttachPanel("mark.mask", Sub(h) MarkByMask(h, True))
        AttachPanel("mark.unmask", Sub(h) MarkByMask(h, False))
        AttachPanel("mark.invert", Sub(h) h.View.List.InvertMarks())
        AttachPanel("mark.restore", Sub(h) h.View.List.RestoreMarks())
        AttachPanel("mark.all", Sub(h) h.View.List.SetMarks(Function(i) True, True))
        AttachPanel("mark.none", Sub(h) h.View.List.SetMarks(Function(i) True, False))
        Attach("mark.sameExt", Sub(c) MarkSameExtension(c, True))
        Attach("mark.sameExtOff", Sub(c) MarkSameExtension(c, False))
        Attach("mark.sameColour", Sub(c) MarkSameColour(c, True))
        Attach("mark.sameColourOff", Sub(c) MarkSameColour(c, False))
        Attach("cmdline.name", Sub(c) InsertIntoLine(CursorText(False)))
        Attach("cmdline.path", Sub(c) InsertIntoLine(CursorText(True)))
        Attach("cmdline.leftPath", Sub(c) InsertIntoLine(Quoted(LeftHost.View.Folder)))
        Attach("cmdline.rightPath", Sub(c) InsertIntoLine(Quoted(RightHost.View.Folder)))
        Attach("cmdline.curPath", Sub(c) InsertIntoLine(Quoted(ActiveHost.View.Folder)))
        Attach("cmdline.prev", Sub(c)
                                   Dim line = Commands.Step(True)
                                   If Not String.IsNullOrEmpty(line) Then
                                       CommandLine.Text = line
                                       CommandLine.CaretIndex = line.Length
                                   End If
                               End Sub)
        Attach("cmdline.history", Sub(c) ShowCommandHistory())
        AttachLaunchActions()
        Attach("cmdline.focus", Sub(c)
                                    CommandLineWanted = True
                                    CommandLine.Focus()
                                End Sub)
        Attach("app.commandList", Sub(c) ShowCommandList())
        Attach("app.help", Sub(c) OpenMainHelp())
        Attach("app.menu", Sub(c) OpenMenuBar())
        Attach("app.quit", Sub(c) Close())
        Attach("app.fullScreen", Sub(c) ToggleFullScreen())
        Actions.Find("app.fullScreen").IsChecked = Function() _fullScreen
        Attach("app.onTop", Sub(c) ToggleOnTop())
        Actions.Find("app.onTop").IsChecked = Function() Topmost
        Attach("app.minimize", Sub(c) WindowState = WindowState.Minimized)
        Attach("app.openExplorer", Sub(c) ShowInExplorer(c))
        Attach("app.openTotalCommander", Sub(c) OpenFolderInTotalCommander(c))
        Actions.Find("app.openTotalCommander").IsEnabled = Function() CanOpenInTotalCommander()
        Attach("filter.quick", Sub(c) ArmFilter())
        Attach("filter.last", Sub(c) ApplyLastFilter())
        AttachPanel("sort.name", Sub(h) h.View.List.SortBy(PanelColumn.Name))
        AttachPanel("sort.ext", Sub(h) h.View.List.SortBy(PanelColumn.Ext))
        AttachPanel("sort.date", Sub(h) h.View.List.SortBy(PanelColumn.Modified))
        AttachPanel("sort.size", Sub(h) h.View.List.SortBy(PanelColumn.Size))
        Attach("sort.menu", Sub(c) ShowSortMenu())
        Attach("sort.mode", Sub(c) EnterSortMode())
        AttachPanel("show.all", Sub(h)
                                    h.View.KindFilter = ""
                                    h.UpdateFilterPill()
                                End Sub)
        AttachPanel("show.programs", Sub(h)
                                         h.View.KindFilter = PanelView.ProgramsFilter
                                         h.UpdateFilterPill()
                                     End Sub)
        AttachPanel("show.mask", Sub(h)
                                     Dim mask = MaskPrompt.Ask(Me, "mask.show", If(h.View.KindFilter = PanelView.ProgramsFilter OrElse h.View.KindFilter.Length = 0, "*.*", h.View.KindFilter), LanguageCode, AddressOf Role,
                                                                PanelOptions.OfferedMasks(_store.SharedPart))
                                     If mask IsNot Nothing Then
                                         h.View.KindFilter = If(mask.Trim() = "*.*" OrElse mask.Trim() = "*", "", mask.Trim())
                                         h.UpdateFilterPill()
                                     End If
                                 End Sub)
        Actions.Find("show.all").IsChecked = Function() ActiveHost.View.KindFilter.Length = 0
        Actions.Find("show.programs").IsChecked = Function() ActiveHost.View.KindFilter = PanelView.ProgramsFilter
        Attach("file.open", Sub(c) OpenFiles(c))
        Attach("file.print", Sub(c) ShellVerb(c, "print"))
        Attach("scheme.tc", Sub(c) SetScheme(KeyScheme.TotalCommander))
        Actions.Find("scheme.tc").IsChecked = Function() Bindings.Scheme = KeyScheme.TotalCommander
        Attach("scheme.nc", Sub(c) SetScheme(KeyScheme.NortonDos))
        Actions.Find("scheme.nc").IsChecked = Function() Bindings.Scheme = KeyScheme.NortonDos
        For Each mode In {TypingMode.FollowScheme, TypingMode.Filter, TypingMode.Jump, TypingMode.CommandLine}
            Dim m = mode
            Dim id = If(mode = TypingMode.FollowScheme, "typing.scheme", "typing." & mode.ToString().ToLowerInvariant())
            Attach(id, Sub(c) SetTyping(m))
            Actions.Find(id).IsChecked = Function() Bindings.Typing = m
        Next
        Attach("app.f10quits", Sub(c)
                                   Bindings.F10Quits = Not Bindings.F10Quits
                                   SaveKeys()
                               End Sub)
        Actions.Find("app.f10quits").IsChecked = Function() Bindings.F10Quits
        Actions.Find("app.f10quits").IsEnabled = Function() Bindings.Scheme = KeyScheme.NortonDos
    End Sub

    ' ---- running ----------------------------------------------------------------------------------

    ' What an action works on now: the active panel's marked rows, else its cursor row.
    Friend Function CurrentContext() As ActionContext
        Dim host = ActiveHost
        Dim list = host.View.List
        Dim c = ActionContext.ForSelection(host.View.Folder, list.Items, list.CursorItem)
        c.Host = host
        c.OtherHost = OtherHost
        Return c
    End Function

    ' Runs an action on the current selection; False when it cannot run or does not fit it.
    ' For a previously pinned or key-bound function of an installed copy too old to offer that verb,
    ' shows the "Update <program> to use this." line when the selection fits (FILEDO-0434).
    Friend Function RunAction(action As CommanderAction, Optional context As ActionContext = Nothing, Optional triggerChord As KeyChord = Nothing) As Boolean
        If action Is Nothing OrElse action.IsHeld Then Return False
        Dim c = If(context, CurrentContext())
        If triggerChord IsNot Nothing Then c.TriggerChord = triggerChord
        If Not c.Fits(action) Then Return False
        If Not action.CanRun Then
            LogAction("refused", action.Id, c)
            Dim oldOwner = ProgramInstalledForAction(action)
            If oldOwner IsNot Nothing AndAlso Not oldOwner.Offers(action.Id) Then
                ShowNote(If(c.Host, ActiveHost), ProgramFunctions.UpdateNeededLine(oldOwner.Program.Name, LanguageCode))
            End If
            Return False
        End If
        If action.IsEnabled IsNot Nothing AndAlso Not action.IsEnabled.Invoke() Then
            LogAction("refused", action.Id, c)
            Return False
        End If
        If OnDeviceFolder(action, c) Then
            LogAction(If(IsAllowedOnDevice(action.Id), "action", "refused"), action.Id, c)
            Return True
        End If
        If RefusedInContainer(action, c) Then Return LogRefused(action.Id, c)
        If RefusedOnAddon(action, c) Then Return LogRefused(action.Id, c)
        If RefusedInArchive(action, c) Then Return LogRefused(action.Id, c)
        If RefusedOnDevices(action, c) Then Return LogRefused(action.Id, c)
        Try
            action.Handler.Invoke(c)
        Catch ex As Exception When LogFailure(action.Id, c, ex)
            Throw
        End Try
        Statistics.Add(UsageStatistics.Action(action.Id))
        LogAction("action", action.Id, c)
        Return True
    End Function

    Private Function CursorFolder(c As ActionContext) As String
        Dim item = c.CursorItem
        If item IsNot Nothing AndAlso item.IsFolder AndAlso Not item.IsParent Then Return Path.Combine(If(c.Folder, ""), item.Name)
        Return c.Folder
    End Function

    ' ---- switches ---------------------------------------------------------------------------------

    ' A scheme switch is live: keys, the F-key bar and the menus follow at once; the user's own keys stay.
    Friend Sub SetScheme(scheme As KeyScheme)
        Bindings.Scheme = scheme
        EndTyping()
        BuildMenus()
        UpdateFKeyBar(ModifierKeys.None, True)
        SaveKeys()
    End Sub

    Friend Sub SetTyping(mode As TypingMode)
        Bindings.Typing = mode
        EndTyping()
        SaveKeys()
    End Sub

    Private Sub SaveKeys()
        Bindings.Save(_store.SharedPart)
        SaveShared()
    End Sub

    ' FILEDO-0468: the Keys page changed the key map. reload: the store was written (Total Commander
    ' keys), else the map in memory is what gets written.
    Friend Sub KeysChanged(Optional reload As Boolean = False)
        If reload Then
            Bindings.Load(_store.SharedPart)
        Else
            Bindings.Save(_store.SharedPart)
        End If
        SaveShared()
        EndTyping()
        BuildMenus()
        UpdateFKeyBar(ModifierKeys.None, True)
    End Sub

    ' Norton's Ctrl+F1 / Ctrl+F2 / Ctrl+P: a panel on or off; a hidden panel gives up being active.
    Friend Sub SetPanelShown(right As Boolean, shown As Boolean)
        If right Then _rightShown = shown Else _leftShown = shown
        If Not shown AndAlso _rightActive = right AndAlso (If(right, _leftShown, _rightShown)) Then SetActive(Not right)
        ApplyLayout(_stacked, _ratio)
    End Sub

    Friend ReadOnly Property PanelShown(right As Boolean) As Boolean
        Get
            Return If(right, _rightShown, _leftShown)
        End Get
    End Property

    ' Ctrl+U swaps the two folders; Ctrl+Shift+U swaps the panels with all their tabs.
    Friend Sub SwapPanels(withTabs As Boolean)
        If withTabs Then
            Dim leftLocked = LeftHost.State.Tabs.Where(Function(t) t.Locked).ToList()
            Dim leftUnlocked = LeftHost.State.Tabs.Where(Function(t) Not t.Locked).ToList()
            Dim rightLocked = RightHost.State.Tabs.Where(Function(t) t.Locked).ToList()
            Dim rightUnlocked = RightHost.State.Tabs.Where(Function(t) Not t.Locked).ToList()
            Dim leftActive = LeftHost.State.ActiveTab
            LeftHost.State.Tabs.Clear()
            LeftHost.State.Tabs.AddRange(leftLocked)
            LeftHost.State.Tabs.AddRange(rightUnlocked)
            LeftHost.State.ActiveTab = Math.Min(Math.Max(0, RightHost.State.ActiveTab), Math.Max(0, LeftHost.State.Tabs.Count - 1))
            RightHost.State.Tabs.Clear()
            RightHost.State.Tabs.AddRange(rightLocked)
            RightHost.State.Tabs.AddRange(leftUnlocked)
            RightHost.State.ActiveTab = Math.Min(Math.Max(0, leftActive), Math.Max(0, RightHost.State.Tabs.Count - 1))
            Dim lSort = LeftHost.State.SortColumn
            Dim lDesc = LeftHost.State.SortDescending
            LeftHost.State.SortColumn = RightHost.State.SortColumn
            LeftHost.State.SortDescending = RightHost.State.SortDescending
            RightHost.State.SortColumn = lSort
            RightHost.State.SortDescending = lDesc
            For Each h In {LeftHost, RightHost}
                h.RefreshTabs()
                h.ShowCurrentTab()
            Next
        Else
            Dim a = LeftHost.View.Folder
            Dim b = RightHost.View.Folder
            If Not String.IsNullOrEmpty(b) Then LeftHost.NavigateTo(b)
            If Not String.IsNullOrEmpty(a) Then RightHost.NavigateTo(a)
        End If
        ScheduleSave()
    End Sub

    Private Sub ToggleFullScreen()
        _fullScreen = Not _fullScreen
        If _fullScreen Then
            _beforeFullScreen = WindowState
            WindowStyle = WindowStyle.None
            WindowState = WindowState.Normal
            WindowState = WindowState.Maximized
        Else
            WindowStyle = WindowStyle.SingleBorderWindow
            WindowState = _beforeFullScreen
        End If
        StyleWindowButtons()
        ' FILEDO-0976: the clock comes and goes with full screen.
        UpdateCornerMarks()
    End Sub

    Private Sub OpenMenuBar()
        Dim first = MenuBar.Items.OfType(Of MenuItem)().FirstOrDefault()
        If first Is Nothing Then Return
        ' FILEDO-0466: a hidden menu bar shows for as long as the menu is used.
        If MenuBar.Visibility <> Visibility.Visible Then
            MenuBar.Visibility = Visibility.Visible
            AddHandler MenuBar.LostKeyboardFocus, AddressOf MenuBarLeft
        End If
        first.Focus()
        first.IsSubmenuOpen = True
    End Sub

    Private Sub MenuBarLeft(sender As Object, e As KeyboardFocusChangedEventArgs)
        Dispatcher.BeginInvoke(Sub()
                                   If MenuBar.IsKeyboardFocusWithin OrElse MenuBar.Items.OfType(Of MenuItem)().Any(Function(m) m.IsSubmenuOpen) Then Return
                                   RemoveHandler MenuBar.LostKeyboardFocus, AddressOf MenuBarLeft
                                   If Not _options.ShowMenu Then MenuBar.Visibility = Visibility.Collapsed
                               End Sub)
    End Sub

    ' ---- marks ------------------------------------------------------------------------------------

    Private Sub MarkByMask(host As PanelHost, mark As Boolean)
        Dim mask = MaskPrompt.Ask(Me, If(mark, "mask.mark", "mask.unmark"), "*.*", LanguageCode, AddressOf Role,
                                  PanelOptions.OfferedMasks(_store.SharedPart))
        If mask Is Nothing Then Return
        MarkMask(host, mask, mark)
    End Sub

    ' Gray + / Gray -: files whose names fit the patterns; folders keep their marks.
    Friend Sub MarkMask(host As PanelHost, mask As String, mark As Boolean)
        host.View.List.SetMarks(Function(i) Not i.IsFolder AndAlso PanelView.MaskMatches(i.Name, mask), mark)
    End Sub

    Private Sub MarkSameExtension(c As ActionContext, mark As Boolean)
        Dim ext = c.Items(0).Ext
        If c.Items(0).IsFolder Then Return
        c.Host?.View.List.SetMarks(Function(i) Not i.IsFolder AndAlso String.Equals(i.Ext, ext, StringComparison.OrdinalIgnoreCase), mark)
    End Sub

    ' FILEDO-0533: files the panel colours with the same rule as the cursor file; nothing when that file keeps its plain ink.
    Private Sub MarkSameColour(c As ActionContext, mark As Boolean)
        Dim list = c.Host?.View.List
        Dim item = c.Items(0)
        If list Is Nothing OrElse list.Rules Is Nothing OrElse item.IsFolder Then Return
        Dim now = DateTime.Now
        Dim rule = list.Rules.Classify(item, now, list.Scheme)
        If rule Is Nothing Then Return
        list.SetMarks(Function(i) Not i.IsFolder AndAlso String.Equals(list.Rules.Classify(i, now, list.Scheme), rule, StringComparison.Ordinal), mark)
    End Sub

    ' ---- files and programs -----------------------------------------------------------------------

    Friend Sub OpenFiles(c As ActionContext)
        ' FILEDO-0446: nothing inside a secret container is a path Windows can be handed.
        If OpenInContainer(c, Nothing) Then Return
        ' Enter on a FileDO batch file (.lst): now, in the background or into a queue (FILEDO-0417).
        If c.Paths.Count = 1 AndAlso JobPlanner.IsBatchFile(c.Paths(0)) Then
            OfferBatch(c.Paths(0))
            Return
        End If
        ' FILEDO-1071: a checksum file is checked, not opened as text.
        If OpenAsChecksumList(c) Then Return
        If OpenInArchive(c, SharedKindProgram(c)) Then Return
        If OpenInKindPrograms(c) OrElse TryOpenArchiveInFms(c) OrElse TryOpenInFms(c) Then
            ' FILEDO-0979: opened with Enter by another program - in the history of started programs too.
            For Each p In c.Paths
                RecordOpened(p, If(c.Folder, ""))
            Next
            Return
        End If
        For Each p In c.Paths
            Dim workDir = If(WorkingListStore.IsWorkingListPath(c.Folder) OrElse (c.Host IsNot Nothing AndAlso c.Host.View.IsBranchView), If(WorkingList.ParentFolderOf(p), ""), If(c.Folder, ""))
            If ShellStart(New ProcessStartInfo(p) With {.UseShellExecute = True, .WorkingDirectory = workDir}) Then RecordOpened(p, workDir)
        Next
    End Sub

    Private Sub ShellVerb(c As ActionContext, verb As String)
        For Each p In c.Paths
            Dim workDir = If(WorkingListStore.IsWorkingListPath(c.Folder) OrElse (c.Host IsNot Nothing AndAlso c.Host.View.IsBranchView), If(WorkingList.ParentFolderOf(p), ""), If(c.Folder, ""))
            ShellStart(New ProcessStartInfo(p) With {.UseShellExecute = True, .Verb = verb, .WorkingDirectory = workDir})
        Next
    End Sub

    Friend Property OnOpenInTotalCommanderForTest As Action(Of ProcessStartInfo)

    Friend Function CanOpenInTotalCommander() As Boolean
        Return SettingsPageAdvanced.CanOpenInTotalCommander(_store)
    End Function

    Private Sub OpenFolderInTotalCommander(c As ActionContext)
        If Not CanOpenInTotalCommander() Then Return
        Dim exe = SettingsPageAdvanced.TotalCommanderExe(_store)
        If exe Is Nothing Then Return
        Dim folder = If(c?.Folder, "")
        If String.IsNullOrWhiteSpace(folder) OrElse WorkingListStore.IsWorkingListPath(folder) OrElse
           Places.IsInsideArchive(folder) OrElse AddonPlace.IsAddonPath(folder) OrElse Not Directory.Exists(folder) Then Return
        Dim info As New ProcessStartInfo(exe) With {
            .UseShellExecute = True,
            .WorkingDirectory = folder,
            .Arguments = "/O /T /L=""" & folder & """"}
        If OnOpenInTotalCommanderForTest IsNot Nothing Then
            OnOpenInTotalCommanderForTest.Invoke(info)
        Else
            ShellStart(info)
        End If
    End Sub

    Private Sub ShowInExplorer(c As ActionContext)
        Dim target = If(c.CursorItem Is Nothing OrElse c.CursorItem.IsParent, Nothing, If(Not String.IsNullOrEmpty(c.CursorItem.FullPath), c.CursorItem.FullPath, Path.Combine(If(c.Folder, ""), c.CursorItem.Name)))
        If target Is Nothing AndAlso WorkingListStore.IsWorkingListPath(c.Folder) Then Return
        Dim info As New ProcessStartInfo("explorer.exe") With {.UseShellExecute = True}
        info.Arguments = If(target Is Nothing, """" & c.Folder & """", "/select,""" & target & """")
        ShellStart(info)
    End Sub

    Private Function ShellStart(info As ProcessStartInfo) As Boolean
        Try
            Process.Start(info)?.Dispose()
            Return True
        Catch
            ShowNote(ActiveHost, String.Format(CommanderText.T("cmdline.failed", LanguageCode), Path.GetFileName(info.FileName)))
            Return False
        End Try
    End Function

    Private Sub GoToHotlistEntry(n As Integer)
        Dim folders = Hotlist.Lines.Where(Function(l) l.Kind = HotlistKind.Entry).ToList()
        If n >= 1 AndAlso n <= folders.Count Then
            ActiveHost.NavigateTo(folders(n - 1).ExpandedFolder())
            FocusPanel(ActiveHost)
        End If
    End Sub

    ' ---- FILEDO-0621: long-press right-button tree context menu ------------------------------------

    ' Test seam for headless Shift+F10 / selection context menu inspection (FILEDO-0733).
    Friend Property OnSelectionMenuForTest As Action(Of ContextMenu)

    Friend Sub ShowSelectionContextMenu(host As PanelHost, screenPoint As Point)
        _imagePreview.Cancel()
        SetActive(host Is RightHost)
        Dim folder = host.View.Folder
        If String.IsNullOrEmpty(folder) OrElse (host.View.MessageState IsNot Nothing AndAlso host.View.MessageState <> "empty") Then Return
        Dim menu = BuildSelectionContextMenu(host, screenPoint)
        If menu.Items.Count = 0 Then Return
        If OnSelectionMenuForTest IsNot Nothing Then
            OnSelectionMenuForTest.Invoke(menu)
            Return
        End If
        Dim dipPoint = screenPoint
        Dim src = PresentationSource.FromVisual(Me)
        If src IsNot Nothing AndAlso src.CompositionTarget IsNot Nothing Then
            dipPoint = src.CompositionTarget.TransformFromDevice.Transform(screenPoint)
        End If
        menu.Placement = PlacementMode.AbsolutePoint
        menu.HorizontalOffset = dipPoint.X
        menu.VerticalOffset = dipPoint.Y
        menu.IsOpen = True
    End Sub

    Friend Shared ReadOnly SelectionFileActionIds As String() = {
        "file.open", "file.view", "file.edit", "files.copy", "files.move",
        "file.rename", "folder.new", "files.delete", "tool.wipe",
        "files.attributes", "panel.size"
    }

    Friend Shared ReadOnly SelectionSelectActionIds As String() = {
        "mark.all", "mark.none", "mark.invert", "mark.mask"
    }

    Friend Shared Function SelectionContextActionIds() As IReadOnlyList(Of String)
        Return SelectionFileActionIds.Concat(SelectionSelectActionIds).ToList()
    End Function

    Friend Function BuildSelectionContextMenu(host As PanelHost, screenPoint As Point) As ContextMenu
        Dim menu As New ContextMenu()
        Dim budget = MenuItemBudget()
        Dim folder = host.View.Folder
        Dim context = ActionContext.ForSelection(folder, host.View.List.Items, host.View.List.CursorItem)
        context.Host = host
        context.OtherHost = If(host Is LeftHost, RightHost, LeftHost)

        Dim addActionBranch = Sub(branchTitle As String, branchGlyph As String, branchTag As String, ids As String())
                                  Dim branch As New MenuItem() With {.Header = branchTitle, .Tag = branchTag}
                                  SetMenuIcon(branch, branchGlyph)
                                  For Each id In ids
                                      Dim a = Actions.Find(id)
                                      If a Is Nothing OrElse Not a.CanRun OrElse Not context.Fits(a) Then Continue For
                                      Dim act = a
                                      Dim mi As New MenuItem() With {
                                          .Header = act.Name(LanguageCode).Replace("_", "__"),
                                          .InputGestureText = Bindings.KeyText(act.Id),
                                          .IsEnabled = act.IsEnabled Is Nothing OrElse act.IsEnabled.Invoke(),
                                          .Tag = act.Id
                                      }
                                      SetMenuIcon(mi, If(MenuGlyphs.ForAction(act.Id), branchGlyph))
                                      AddHandler mi.Click, Sub() RunAction(act)
                                      branch.Items.Add(mi)
                                  Next
                                  If branch.Items.Count > 0 Then
                                      MenuGrouping.EnsureSubmenuLimit(branch, LanguageCode, branchTitle, budget, MenuIconFactory(branchGlyph))
                                      menu.Items.Add(branch)
                                  End If
                              End Sub

        addActionBranch(CommanderText.T("cmd_menu_file", LanguageCode), MenuGlyphs.ForRole("ctx.file"), "ctx.file", SelectionFileActionIds)

        addActionBranch(CommanderText.T("cmd_menu_select", LanguageCode), MenuGlyphs.ForRole("ctx.select"), "ctx.select", SelectionSelectActionIds)

        Dim tools = ToolMenuActionExtras(context).ToList()
        If tools.Count > 0 Then
            Dim toolsTitle = CommanderText.T("cmd_menu_tools", LanguageCode)
            Dim toolsGlyph = MenuGlyphs.ForRole("ctx.tools")
            Dim toolsBranch As New MenuItem() With {.Header = toolsTitle}
            SetMenuIcon(toolsBranch, toolsGlyph)
            For Each entry In tools
                Dim run = entry.Item3
                Dim mi As New MenuItem() With {
                    .Header = entry.Item2.Replace("_", "__"),
                    .InputGestureText = Bindings.KeyText(entry.Item1),
                    .Tag = entry.Item1
                }
                SetMenuIcon(mi, If(MenuGlyphs.ForAction(entry.Item1), toolsGlyph))
                AddHandler mi.Click, Sub() run()
                toolsBranch.Items.Add(mi)
            Next
            MenuGrouping.EnsureSubmenuLimit(toolsBranch, LanguageCode, toolsTitle, budget, MenuIconFactory(toolsGlyph))
            menu.Items.Add(toolsBranch)
        End If

        Dim programs = ProgramMenuItems(context).ToList()
        If programs.Count > 0 Then
            Dim progTitle = CommanderText.T("cmd_menu_programs", LanguageCode)
            Dim progGlyph = MenuGlyphs.ForRole("ctx.programs")
            Dim progIconFactory = MenuIconFactory(progGlyph)
            Dim progBranch As New MenuItem() With {.Header = progTitle}
            SetMenuIcon(progBranch, progGlyph)
            If programs.Count <= budget Then
                For Each extra In programs
                    If extra.SeparatorBefore AndAlso progBranch.Items.Count > 0 Then
                        progBranch.Items.Add(New Separator())
                    End If
                    progBranch.Items.Add(MakeProgramContextMenuItem(extra))
                Next
            Else
                Dim byProgram As New Dictionary(Of String, List(Of ShellMenuExtra))(StringComparer.OrdinalIgnoreCase)
                Dim order As New List(Of String)()
                For Each extra In programs
                    Dim key = If(extra.ProgramKey, "")
                    Dim bucket As List(Of ShellMenuExtra) = Nothing
                    If Not byProgram.TryGetValue(key, bucket) Then
                        bucket = New List(Of ShellMenuExtra)()
                        byProgram(key) = bucket
                        order.Add(key)
                    End If
                    bucket.Add(extra)
                Next
                Dim grouped As New List(Of MenuItem)()
                For Each key In order
                    Dim bucket = byProgram(key)
                    If bucket.Count = 1 Then
                        grouped.Add(MakeProgramContextMenuItem(bucket(0)))
                    Else
                        Dim found = FoundProgramByKey(key)
                        Dim groupName = If(found IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(found.Program.Name), found.Program.Name, If(String.IsNullOrWhiteSpace(key), progTitle, key))
                        Dim subItems As New List(Of MenuItem)()
                        For Each extra In bucket
                            subItems.Add(MakeProgramContextMenuItem(extra))
                        Next
                        grouped.Add(MenuGrouping.MakeGroup(groupName, MenuGrouping.PartitionItems(subItems, LanguageCode, groupName, budget, progIconFactory).Cast(Of Control)(), iconFactory:=progIconFactory))
                    End If
                Next
                MenuGrouping.AddPartitioned(progBranch.Items, grouped, LanguageCode, progTitle, budget, progIconFactory)
            End If
            menu.Items.Add(progBranch)
        End If

        Dim assistGlyph = MenuGlyphs.ForRole("ctx.assistant")
        Dim assistants = AssistantContextMenuItems(context)
        If assistants.Count = 1 Then
            Dim singleAssistant = assistants(0)
            Dim run = singleAssistant.Run
            Dim caption = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("assistant.openSingle", LanguageCode), singleAssistant.Text)
            Dim mi As New MenuItem() With {.Header = caption.Replace("_", "__"), .Tag = singleAssistant.ActionId}
            If Not String.IsNullOrWhiteSpace(singleAssistant.IconPath) AndAlso File.Exists(singleAssistant.IconPath) Then
                Dim img = ShellIcons.Load(singleAssistant.IconPath, 0, False)
                If img IsNot Nothing Then mi.Icon = New Image() With {.Source = img, .Width = MenuIconSize, .Height = MenuIconSize}
            End If
            If mi.Icon Is Nothing Then SetMenuIcon(mi, assistGlyph)
            If run IsNot Nothing Then AddHandler mi.Click, Sub() run()
            menu.Items.Add(mi)
        ElseIf assistants.Count > 1 Then
            Dim assistTitle = CommanderText.T("cmd_menu_assistant", LanguageCode)
            Dim assistBranch As New MenuItem() With {.Header = assistTitle, .Tag = "menu.assistant"}
            SetMenuIcon(assistBranch, assistGlyph)
            For Each extra In assistants
                Dim run = extra.Run
                Dim mi As New MenuItem() With {.Header = extra.Text.Replace("_", "__"), .Tag = extra.ActionId}
                If Not String.IsNullOrWhiteSpace(extra.IconPath) AndAlso File.Exists(extra.IconPath) Then
                    Dim img = ShellIcons.Load(extra.IconPath, 0, False)
                    If img IsNot Nothing Then mi.Icon = New Image() With {.Source = img, .Width = MenuIconSize, .Height = MenuIconSize}
                End If
                If mi.Icon Is Nothing Then SetMenuIcon(mi, assistGlyph)
                If run IsNot Nothing Then AddHandler mi.Click, Sub() run()
                assistBranch.Items.Add(mi)
            Next
            MenuGrouping.EnsureSubmenuLimit(assistBranch, LanguageCode, assistTitle, budget, MenuIconFactory(assistGlyph))
            menu.Items.Add(assistBranch)
        End If

        Dim sends = SendMenuExtras(context).ToList()
        If sends.Count > 0 Then
            Dim sendTitle = CommanderText.T("cmd_menu_send", LanguageCode)
            Dim sendGlyph = MenuGlyphs.ForRole("ctx.send")
            Dim sendBranch As New MenuItem() With {.Header = sendTitle}
            SetMenuIcon(sendBranch, sendGlyph)
            For Each pair In sends
                Dim run = pair.Item2
                Dim mi As New MenuItem() With {.Header = pair.Item1.Replace("_", "__")}
                SetMenuIcon(mi, sendGlyph)
                AddHandler mi.Click, Sub() run()
                sendBranch.Items.Add(mi)
            Next
            MenuGrouping.EnsureSubmenuLimit(sendBranch, LanguageCode, sendTitle, budget, MenuIconFactory(sendGlyph))
            menu.Items.Add(sendBranch)
        End If

        ' FILEDO-1434: publish the selected local folder.
        Dim publish = PublishMenuExtra(context)
        If publish IsNot Nothing Then
            Dim publishRun = publish.Item2
            Dim publishItem As New MenuItem() With {
                .Header = publish.Item1.Replace("_", "__"),
                .InputGestureText = Bindings.KeyText("devices.publishFolder"),
                .Tag = "devices.publishFolder"
            }
            SetMenuIcon(publishItem, MenuGlyphs.ForRole("ctx.publish"))
            AddHandler publishItem.Click, Sub() publishRun()
            menu.Items.Add(publishItem)
        End If

        ' FILEDO-1532: enabled open action add-ons matching the selection or folder.
        Dim addonActions = AddonMenuItems(context)
        If addonActions.Count > 0 Then
            Dim addonTitle = AddonTexts.T("addon.menu", LanguageCode)
            Dim addonGlyph = MenuGlyphs.ForRole("ctx.addons")
            Dim addonBranch As New MenuItem() With {.Header = addonTitle, .Tag = "menu.addons"}
            SetMenuIcon(addonBranch, addonGlyph)
            For Each extra In addonActions
                Dim run = extra.Run
                Dim mi As New MenuItem() With {.Header = extra.Text.Replace("_", "__"), .Tag = extra.ActionId}
                SetMenuIcon(mi, addonGlyph)
                If run IsNot Nothing Then AddHandler mi.Click, Sub() run()
                addonBranch.Items.Add(mi)
            Next
            MenuGrouping.EnsureSubmenuLimit(addonBranch, LanguageCode, addonTitle, budget, MenuIconFactory(addonGlyph))
            menu.Items.Add(addonBranch)
        End If

        If WorkingListStore.IsWorkingListPath(folder) Then
            Dim wlItems As New List(Of MenuItem)()
            If context.CursorItem IsNot Nothing AndAlso Not context.CursorItem.IsParent AndAlso Not String.IsNullOrEmpty(WorkingList.ParentFolderOf(context.CursorItem)) Then
                Dim openFolderItem As New MenuItem() With {.Header = CommanderText.T("wl.openFolder", LanguageCode)}
                SetMenuIcon(openFolderItem, MenuGlyphs.ForRole("wl.openFolder"))
                AddHandler openFolderItem.Click, Sub() OpenWorkingListItemFolder(host)
                wlItems.Add(openFolderItem)
            End If
            If context.Items.Count > 0 Then
                Dim removeItem As New MenuItem() With {.Header = CommanderText.T("wl.remove", LanguageCode)}
                SetMenuIcon(removeItem, MenuGlyphs.ForRole("wl.remove"))
                AddHandler removeItem.Click, Sub() RemoveSelectedFromWorkingList(host)
                wlItems.Add(removeItem)
            End If
            Dim saveItem As New MenuItem() With {.Header = CommanderText.T("wl.save", LanguageCode)}
            SetMenuIcon(saveItem, MenuGlyphs.ForRole("wl.save"))
            AddHandler saveItem.Click, Sub() SaveActiveWorkingList(host)
            wlItems.Add(saveItem)
            Dim saveAsItem As New MenuItem() With {.Header = CommanderText.T("wl.saveAs", LanguageCode)}
            SetMenuIcon(saveAsItem, MenuGlyphs.ForRole("wl.saveAs"))
            AddHandler saveAsItem.Click, Sub() SaveActiveWorkingListToFile(host)
            wlItems.Add(saveAsItem)
            Dim loadItem As New MenuItem() With {.Header = CommanderText.T("wl.load", LanguageCode)}
            SetMenuIcon(loadItem, MenuGlyphs.ForRole("wl.load"))
            AddHandler loadItem.Click, Sub() ShowSavedWorkingListsMenu(host)
            wlItems.Add(loadItem)
            Dim clearItem As New MenuItem() With {.Header = CommanderText.T("wl.clear", LanguageCode)}
            SetMenuIcon(clearItem, MenuGlyphs.ForRole("wl.clear"))
            AddHandler clearItem.Click, Sub() ClearWorkingList(host)
            wlItems.Add(clearItem)
            If menu.Items.Count > 0 Then menu.Items.Add(New Separator())
            Dim wlTitle = CommanderText.T("wl.defaultName", LanguageCode)
            Dim wlIconFactory = MenuIconFactory(MenuGlyphs.ForRole("ctx.workingList"))
            If MenuGrouping.CountSelectable(menu.Items) + wlItems.Count + 1 > budget Then
                menu.Items.Add(MenuGrouping.MakeGroup(wlTitle, MenuGrouping.PartitionItems(wlItems, LanguageCode, wlTitle, budget, wlIconFactory).Cast(Of Control)(), iconFactory:=wlIconFactory))
            Else
                For Each mi In wlItems
                    menu.Items.Add(mi)
                Next
            End If
        End If
        If menu.Items.Count > 0 Then menu.Items.Add(New Separator())
        If Not WorkingListStore.IsWorkingListPath(folder) AndAlso
           MenuGrouping.CountSelectable(menu.Items) + 2 <= budget AndAlso WorkingLists.HasSaved() Then
            menu.Items.Add(OpenSavedListItem(host))
        End If
        If CanOpenInTotalCommander() AndAlso Not WorkingListStore.IsWorkingListPath(folder) AndAlso
           Not Places.IsInsideArchive(folder) AndAlso Not AddonPlace.IsAddonPath(folder) AndAlso Directory.Exists(folder) AndAlso
           MenuGrouping.CountSelectable(menu.Items) + 2 <= budget Then
            Dim tcAction = Actions.Find("app.openTotalCommander")
            If tcAction IsNot Nothing Then
                Dim tcItem As New MenuItem() With {
                    .Header = ActionTexts.ActionName("app.openTotalCommander", LanguageCode).Replace("_", "__"),
                    .InputGestureText = Bindings.KeyText("app.openTotalCommander"),
                    .Tag = "app.openTotalCommander"}
                SetMenuIcon(tcItem, MenuGlyphs.ForAction("app.openTotalCommander"))
                AddHandler tcItem.Click, Sub() RunAction(tcAction)
                menu.Items.Add(tcItem)
            End If
        End If
        Dim explorerItem As New MenuItem() With {
            .Header = CommanderText.T("cmd_menu_explorer", LanguageCode),
            .InputGestureText = Bindings.KeyText("panel.explorer"),
            .Tag = "panel.explorer"
        }
        SetMenuIcon(explorerItem, MenuGlyphs.ForRole("ctx.explorer"))
        AddHandler explorerItem.Click, Sub() ShowExplorerMenu(host, screenPoint)
        menu.Items.Add(explorerItem)

        Return menu
    End Function

    ' ---- small menus ------------------------------------------------------------------------------

    Private Sub ShowAt(menu As ContextMenu, target As UIElement, placement As PlacementMode)
        menu.PlacementTarget = target
        menu.Placement = placement
        menu.IsOpen = True
    End Sub

    ' Immediate letter jump and Esc focus return for the Alt+F1 / Alt+F2 drive menu (works in flat and grouped modes).
    Friend Function TryDriveMenuLetterJump(menu As ContextMenu, host As PanelHost, key As Key, modifiers As ModifierKeys,
                                             drives As IReadOnlyList(Of DriveEntry)) As Boolean
        If modifiers <> ModifierKeys.None Then Return False
        If key = Key.Escape Then
            If menu IsNot Nothing Then menu.IsOpen = False
            ReturnToPanel()
            Return True
        End If
        If key < Key.A OrElse key > Key.Z OrElse drives Is Nothing Then Return False
        Dim letter = ChrW(AscW("A"c) + (CInt(key) - CInt(Key.A))) & ":"
        Dim entry = drives.FirstOrDefault(Function(d) String.Equals(d.Letter, letter, StringComparison.OrdinalIgnoreCase))
        If entry Is Nothing Then Return False
        If menu IsNot Nothing Then menu.IsOpen = False
        SetActive(host Is RightHost)
        host.GoToDrive(entry.Root)
        FocusPanel(host)
        Return True
    End Function

    ' drives: the list to show; Nothing = the host's current drives (the self-test passes its own, so the row does not depend on the machine).
    Friend Function BuildDriveMenu(host As PanelHost, Optional drives As IReadOnlyList(Of DriveEntry) = Nothing) As ContextMenu
        Dim menu As New ContextMenu()
        Dim driveItems As New List(Of MenuItem)()
        Dim shownDrives = If(drives, host.Drives)
        For Each d In shownDrives
            Dim entry = d
            Dim mi As New MenuItem() With {.Header = "_" & entry.Letter.TrimEnd(":"c) & "  " & entry.Describe(LanguageCode, CultureFor(LanguageCode)).Replace("_", "__")}
            SetMenuIcon(mi, MenuGlyphs.ForDriveType(entry.Kind))
            AddHandler mi.Click, Sub()
                                     SetActive(host Is RightHost)
                                     host.GoToDrive(entry.Root)
                                     FocusPanel(host)
                                 End Sub
            driveItems.Add(mi)
        Next
        ' FILEDO-1652: the linked devices stand with the drives.
        driveItems.AddRange(LinkedDeviceMenuItems(host))
        AddHandler menu.PreviewKeyDown,
            Sub(s, e)
                Dim k = If(e.Key = Key.System, e.SystemKey, e.Key)
                If TryDriveMenuLetterJump(menu, host, k, Keyboard.Modifiers, shownDrives) Then e.Handled = True
            End Sub
        AddHandler menu.Closed,
            Sub()
                Dispatcher.BeginInvoke(Sub()
                                           If Not IsTextFieldFocused() Then FocusPanel(ActiveHost)
                                       End Sub, System.Windows.Threading.DispatcherPriority.Input)
            End Sub
        ' FILEDO-0420: the real-size test and clean of each removable drive.
        Dim tools = shownDrives.SelectMany(Function(d) DriveToolItems(d)).ToList()
        ' FILEDO-0447: FileDO's registered virtual disks; not in the Store build.
        Dim disks = DiskMenuItem(host)
        ' FILEDO-0448: "Network devices" and "Received", each only with its program.
        Dim placeItems = PlaceMenuItems(host)
        ' FILEDO-0451: the account's devices, or the sign-in; none when they are off the drive bar (FILEDO-0457).
        Dim exchangeControls = If(DriveBarShows(PanelOptions.DriveBarDevicesSetting), ExchangeMenuItems(host), New List(Of Control)())

        Dim budget = MenuItemBudget()
        Dim totalSelectable = driveItems.Count + tools.Count + If(disks IsNot Nothing, 1, 0) +
                              placeItems.Count + MenuGrouping.CountSelectable(exchangeControls)
        If totalSelectable <= budget Then
            For Each mi In driveItems
                menu.Items.Add(mi)
            Next
            If tools.Count > 0 Then menu.Items.Add(New Separator())
            For Each toolItem In tools
                menu.Items.Add(toolItem)
            Next
            If disks IsNot Nothing Then
                menu.Items.Add(New Separator())
                menu.Items.Add(disks)
            End If
            If placeItems.Count > 0 Then menu.Items.Add(New Separator())
            For Each placeItem In placeItems
                menu.Items.Add(placeItem)
            Next
            If exchangeControls.Count > 0 Then menu.Items.Add(New Separator())
            For Each sectionItem In exchangeControls
                menu.Items.Add(sectionItem)
            Next
            Return menu
        End If

        Dim grouped As New List(Of MenuItem)()
        If driveItems.Count > 0 Then
            Dim drivesTitle = CommanderText.T("drive.bar", LanguageCode)
            Dim drivesIcon = MenuIconFactory(MenuGlyphs.ForRole("drive.bar"))
            grouped.Add(MenuGrouping.MakeGroup(drivesTitle, MenuGrouping.PartitionItems(driveItems, LanguageCode, drivesTitle, budget, drivesIcon).Cast(Of Control)(), iconFactory:=drivesIcon))
        End If
        If tools.Count > 0 Then
            Dim toolsTitle = CommanderText.T("menu.group.driveTools", LanguageCode)
            Dim toolsIcon = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.driveTools"))
            grouped.Add(MenuGrouping.MakeGroup(toolsTitle, MenuGrouping.PartitionItems(tools, LanguageCode, toolsTitle, budget, toolsIcon).Cast(Of Control)(), iconFactory:=toolsIcon))
        End If
        If disks IsNot Nothing Then
            grouped.Add(disks)
        End If
        If placeItems.Count > 0 Then
            Dim placesTitle = CommanderText.T("menu.group.places", LanguageCode)
            Dim placesIcon = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.places"))
            grouped.Add(MenuGrouping.MakeGroup(placesTitle, MenuGrouping.PartitionItems(placeItems, LanguageCode, placesTitle, budget, placesIcon).Cast(Of Control)(), iconFactory:=placesIcon))
        End If
        If exchangeControls.Count > 0 Then
            Dim devicesGroup = MenuGrouping.MakeGroup(ExchangeTexts.T("exch.devices", LanguageCode), Nothing, iconFactory:=MenuIconFactory(MenuGlyphs.ForRole("exch.devices")))
            PopulateExchangeSubmenu(devicesGroup.Items, host, budget)
            grouped.Add(devicesGroup)
        End If
        MenuGrouping.AddPartitioned(menu.Items, grouped, LanguageCode, CommanderText.T("drive.bar", LanguageCode), budget, MenuIconFactory(MenuGlyphs.DefaultRangeGlyph))
        Return menu
    End Function

    Private Sub ShowDriveMenu(host As PanelHost)
        If host.DriveButtons.Visibility = Visibility.Visible Then
            ShowAt(BuildDriveMenu(host), host.DriveButtons, PlacementMode.Bottom)
        Else
            ShowAt(BuildDriveMenu(host), host.View.List, PlacementMode.Relative)
        End If
    End Sub

    Friend Function BuildTabMenu(host As PanelHost) As ContextMenu
        Dim menu As New ContextMenu()
        Dim tabItems As New List(Of MenuItem)()
        For i = 0 To host.State.Tabs.Count - 1
            Dim index = i
            Dim mi As New MenuItem() With {.Header = host.State.Tabs(i).Caption().Replace("_", "__"), .IsChecked = i = host.State.ActiveTab,
                                           .ToolTip = host.State.Tabs(i).Folder}
            SetMenuIcon(mi, MenuGlyphs.ForRole("tab.item"))
            AddHandler mi.Click, Sub() host.SwitchTab(index)
            tabItems.Add(mi)
        Next
        Dim budget = MenuItemBudget()
        Dim tabIcon = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.tabs"))
        If WorkingLists.HasSaved() Then
            Dim tail As New List(Of Control) From {New Separator(), OpenSavedListItem(host)}
            MenuGrouping.AppendWithTail(menu.Items, tabItems, tail, LanguageCode, CommanderText.T("menu.group.tabs", LanguageCode), maxItems:=budget, groupIconFactory:=tabIcon)
        Else
            MenuGrouping.AddPartitioned(menu.Items, tabItems, LanguageCode, CommanderText.T("menu.group.tabs", LanguageCode), budget, tabIcon)
        End If
        Return menu
    End Function

    Private Function OpenSavedListItem(host As PanelHost) As MenuItem
        Dim item As New MenuItem() With {.Header = CommanderText.T("wl.load", LanguageCode)}
        SetMenuIcon(item, MenuGlyphs.ForRole("wl.load"))
        AddHandler item.Click, Sub() ShowSavedWorkingListsMenu(host)
        Return item
    End Function

    Private Sub ShowTabList()
        ShowAt(BuildTabMenu(ActiveHost), ActiveHost.TabStrip, PlacementMode.Bottom)
    End Sub

    Friend Function BuildSortMenu() As ContextMenu
        Dim menu As New ContextMenu()
        For Each id In {"sort.name", "sort.ext", "sort.date", "sort.size"}
            menu.Items.Add(ActionItem(Actions.Find(id), Nothing))
        Next
        Return menu
    End Function

    Private Sub ShowSortMenu()
        ShowAt(BuildSortMenu(), ActiveHost.View.List, PlacementMode.Relative)
    End Sub

    Private Function MakeProgramContextMenuItem(extra As ShellMenuExtra) As MenuItem
        Dim run = extra.Run
        Dim mi As New MenuItem() With {.Header = extra.Text.Replace("_", "__"), .Tag = extra.ActionId}
        If Not String.IsNullOrWhiteSpace(extra.GlyphId) Then
            Dim glyph = BarGlyphs.Find(_store, extra.GlyphId)
            If glyph IsNot Nothing Then mi.Icon = DrawGlyph(mi, glyph, MenuIconSize)
        ElseIf Not String.IsNullOrWhiteSpace(extra.IconPath) AndAlso File.Exists(extra.IconPath) Then
            Dim img = ShellIcons.Load(extra.IconPath, 0, False)
            If img IsNot Nothing Then mi.Icon = New Image() With {.Source = img, .Width = MenuIconSize, .Height = MenuIconSize}
        End If
        If mi.Icon Is Nothing AndAlso extra.IsDeclared Then
            Dim fallback = BarGlyphs.Find(_store, "content.apps")
            If fallback IsNot Nothing Then mi.Icon = DrawGlyph(mi, fallback, MenuIconSize)
        End If
        If mi.Icon Is Nothing Then SetMenuIcon(mi, If(MenuGlyphs.ForAction(extra.ActionId), MenuGlyphs.ForRole("ctx.programs")))
        If run IsNot Nothing Then AddHandler mi.Click, Sub() run()
        Return mi
    End Function

    ' ---- the command list -------------------------------------------------------------------------

    ' Every action that fits the selection, with its key, by name.
    ' Runtime declared fileActions are appended without adding static entries to Actions.All (FILEDO-1546).
    Friend Function CommandListRows(context As ActionContext) As List(Of Tuple(Of CommanderAction, String, String))
        Dim rows = Actions.Fitting(context).
            Select(Function(a) Tuple.Create(a, a.Name(LanguageCode), Bindings.KeyText(a.Id))).ToList()
        For Each decl In DeclaredCommandListActions(context)
            rows.Add(Tuple.Create(decl, decl.Name(LanguageCode), ""))
        Next
        Return rows.OrderBy(Function(t) t.Item2, StringComparer.CurrentCultureIgnoreCase).ToList()
    End Function

    Private Sub ShowCommandList()
        Dim context = CurrentContext()
        Dim window As New CommandListWindow(CommandListRows(context), LanguageCode, AddressOf Role, classicScheme:=ClassicDialogScheme) With {.Owner = Me, .FontFamily = FontFamily}
        If window.ShowDialog() <> True OrElse window.Chosen Is Nothing Then Return
        If window.PinChosen Then AskPinTarget(window.Chosen) Else RunAction(window.Chosen, context)
    End Sub

    ' ---- menus ------------------------------------------------------------------------------------

    Friend Const MinMenuItemBudget As Integer = 4
    Friend Property PanelHeightOverrideForTest As Double?

    Private NotInheritable Class MenuTopState
        Public ReadOnly Property Entry As Tuple(Of String, String(), Boolean?)
        Public ReadOnly Property RawTitle As String
        Public ReadOnly Property HasSchemes As Boolean
        Public Property BuiltBudget As Integer
        Public Property BuiltVisibleCount As Integer

        Public Sub New(entry As Tuple(Of String, String(), Boolean?), rawTitle As String, hasSchemes As Boolean)
            Me.Entry = entry
            Me.RawTitle = rawTitle
            Me.HasSchemes = hasSchemes
        End Sub
    End Class

    Private ReadOnly _menuTopMeta As New Dictionary(Of MenuItem, MenuTopState)()

    Friend Function MenuItemRowHeight() As Double
        Dim fontSize = If(MenuBar IsNot Nothing AndAlso Not Double.IsNaN(MenuBar.FontSize) AndAlso MenuBar.FontSize > 0,
                          MenuBar.FontSize, SystemFonts.MessageFontSize)
        Dim lineSpacing = If(MenuBar IsNot Nothing AndAlso MenuBar.FontFamily IsNot Nothing AndAlso MenuBar.FontFamily.LineSpacing > 0,
                             MenuBar.FontFamily.LineSpacing, 1.35)
        Return Math.Ceiling(Math.Max(MenuIconSize, fontSize * lineSpacing) + 8.0)
    End Function

    Friend Function MenuPanelHeight() As Double
        Dim h = If(ActiveHost?.View?.List?.ActualHeight, 0.0)
        If h > 0 AndAlso Not Double.IsNaN(h) AndAlso Not Double.IsInfinity(h) Then Return h
        h = If(LeftHost?.View?.List?.ActualHeight, 0.0)
        If h > 0 AndAlso Not Double.IsNaN(h) AndAlso Not Double.IsInfinity(h) Then Return h
        h = If(PanelsGrid?.ActualHeight, 0.0)
        If h > 0 AndAlso Not Double.IsNaN(h) AndAlso Not Double.IsInfinity(h) Then Return h
        Return 0.0
    End Function

    ' How many dropdown items fit in the current file panel height (FILEDO-1594).
    ' Falls back to MenuGrouping.MaxFlatItems when unlaid out (<= 0) and enforces MinMenuItemBudget.
    Friend Function MenuItemBudget(Optional panelHeight As Double? = Nothing) As Integer
        Dim resolved = If(panelHeight.HasValue, panelHeight.Value,
                          If(PanelHeightOverrideForTest.HasValue, PanelHeightOverrideForTest.Value, MenuPanelHeight()))
        If Double.IsNaN(resolved) OrElse Double.IsInfinity(resolved) OrElse resolved <= 0 Then
            Return MenuGrouping.MaxFlatItems
        End If
        Dim rowHeight = Math.Max(1.0, MenuItemRowHeight())
        Return Math.Max(MinMenuItemBudget, CInt(Math.Floor(Math.Max(0.0, resolved - 6.0) / rowHeight)))
    End Function

    Private Function CountVisibleFlat(ids As String(), hasSchemes As Boolean) As Integer
        Dim n = If(hasSchemes, 1, 0)
        For Each id In ids
            If id = "-" Then Continue For
            Dim a = Actions.Find(id)
            If a IsNot Nothing AndAlso a.CanRun AndAlso Not a.Hidden Then n += 1
        Next
        Return n
    End Function

    ' The menu bars: "-" is a separator. Both hold the same actions; Norton's Left and Right menus act
    ' on that panel.
    Private Shared ReadOnly FileItems As String() = {
        "file.open", "file.view", "file.edit", "file.notepad", "files.copy", "files.move", "files.copyHere", "file.rename", "folder.new", "folder.newFromCursor",
        "files.copyBackground", "files.copyQueue", "files.moveBackground", "files.moveQueue",
        "folder.newInTarget", "files.delete", "files.deleteNow", "files.deleteCursor", "files.bak", "files.multiRename", "files.hiddenToggle", "-",
        "arc.pack", "arc.pack7z", "arc.packMove", "arc.unpack", "arc.unpackHere", "arc.test", "-",
        "files.attributes", "files.dates",
        "file.properties", "file.print", "-", "files.copyNames", "files.copyNamesOnly", "-",
        "prog.fms.open", "prog.fms.folder", "prog.doc2html.open", "-", "devices.send", "devices.publishFolder"}
    Private Shared ReadOnly MarkItems As String() = {
        "mark.mask", "mark.unmask", "mark.all", "mark.none", "mark.invert", "mark.restore", "mark.toCursor", "-",
        "mark.sameExt", "mark.sameExtOff", "mark.sameColour", "mark.sameColourOff", "-", "clip.copy", "clip.cut", "clip.paste"}
    Private Shared ReadOnly CommandItems As String() = {
        "find.files", "nav.hotlist", "nav.history", "panel.size", "panel.explorer", "nav.first", "-", "panel.swap", "panel.swapTabs", "nav.root",
        "nav.back", "nav.forward", "nav.leftToCursor", "nav.rightToCursor", "nav.driveLeft", "nav.driveRight", "view.tree", "-",
        "panel.matchOther", "panel.matchThis", "nav.cursorToOther", "compare.lists", "compare.content",
        "sync.folders", "tool.duplicates","tool.secure", "tool.unsecure", "tool.reveal", "tool.wipe", "tool.backup", "tool.sizes", "tool.spaceMap", "tool.tempdir", "tool.statistics", "tool.hash", "tool.hashCreate", "tool.hashVerify", "tool.hashCompare", "tool.split", "tool.combine", "tool.holders", "tool.unblock", "drive.test", "drive.clean", "find.everything", "-",
        "tab.new", "tab.newBackground", "tab.close", "tab.closeOthers", "tab.list", "workspace.switch", "workspace.previous", "workspace.save", "workspace.manage", "-", "path.edit", "cmdline.focus",
        "cmdline.history", "cmdline.launches", "app.console", "app.powershell", "app.openExplorer", "app.openTotalCommander", "-", "prog.cyrflip.open", "prog.cyrflip.startup",
        "prog.sharemanager.open", "prog.ipmanager.open", "prog.schedule.new", "prog.schedule.monitor", "-", "run.undo", "run.undoList", "bar.newChain", "jobs.queues", "jobs.focus", PartNextId, PartPrevId, "app.commandList", "-",
        "prog.fms.slideshow", "prog.fms.resize", "prog.fms.sheet", "prog.fms.compare", "prog.fms.info",
        "prog.streams.play", "prog.streams.record",
        "prog.doc2html.convert", "prog.doc2html.translate", "prog.doc2html.status", "prog.doc2html.viewer", "prog.doc2html.secret",
        "prog.cyrflip.screenshot", "prog.cyrflip.record", "prog.cyrflip.keepAwake",
        "prog.cyrflip.history", "prog.cyrflip.notes", "prog.cyrflip.symbols",
        "prog.cyrflip.fixLayout", "prog.cyrflip.flipCase", "prog.cyrflip.sheet", "prog.cyrflip.compare", "prog.cyrflip.shrink", "prog.cyrflip.crop", "prog.cyrflip.findText", "prog.cyrflip.sendFile",
        "prog.sharemanager.send", "prog.sharemanager.shareFolder", "prog.sharemanager.nightlyBackup", "prog.sharemanager.broadcast"}
    Private Shared ReadOnly PanelItems As String() = {
        "view.brief", "view.full", "view.thumbnails", "view.quick", "view.branch", "view.toggle", "view.columnMenu", "view.comments", "-", "sort.name", "sort.ext", "sort.date", "sort.size", "-",
        "show.all", "show.programs", "show.mask", "view.selectedOnly", "filter.quick", "filter.last", "-", "panel.reread"}
    Private Shared ReadOnly LookItems As String() = {
        "view.hidden", "view.stacked", "view.centerBar", "view.barLargeIcons", "view.corners", "window.nextLanguage", "panel.leftOnOff", "panel.rightOnOff", "panel.inactiveOnOff", "-",
        "view.icons.none", "view.icons.standard", "view.icons.own", "view.whyColour", "-", "app.fullScreen", "app.onTop"}
    Private Shared ReadOnly SchemeItems As String() = {
        "app.settings", "app.restartAdmin", "-", "scheme.tc", "scheme.nc", "-", "typing.scheme", "typing.filter", "typing.jump", "typing.commandline", "-", "app.f10quits"}

    ' Menu caption key -> items; a panel side for Norton's Left (False) and Right (True) menus.
    Friend Function MenuLayout() As List(Of Tuple(Of String, String(), Boolean?))
        Dim join = Function(parts As String()()) parts.SelectMany(Function(p) p.Concat(New String() {"-"})).Take(parts.Sum(Function(p) p.Length + 1) - 1).ToArray()
        If Bindings.Scheme = KeyScheme.TotalCommander Then
            Return New List(Of Tuple(Of String, String(), Boolean?)) From {
                Tuple.Create("menu.files", join(New String()() {FileItems, New String() {"app.quit"}}), CType(Nothing, Boolean?)),
                Tuple.Create("menu.mark", MarkItems, CType(Nothing, Boolean?)),
                Tuple.Create("menu.commands", join(New String()() {CommandItems, New String() {"app.help"}}), CType(Nothing, Boolean?)),
                Tuple.Create("menu.show", join(New String()() {PanelItems, LookItems}), CType(Nothing, Boolean?)),
                Tuple.Create("menu.configuration", SchemeItems, CType(Nothing, Boolean?))}
        End If
        Return New List(Of Tuple(Of String, String(), Boolean?)) From {
            Tuple.Create("menu.left", PanelItems, CType(False, Boolean?)),
            Tuple.Create("menu.files", join(New String()() {FileItems, MarkItems, New String() {"app.quit"}}), CType(Nothing, Boolean?)),
            Tuple.Create("menu.commands", join(New String()() {CommandItems, New String() {"app.help"}}), CType(Nothing, Boolean?)),
            Tuple.Create("menu.options", join(New String()() {SchemeItems, LookItems}), CType(Nothing, Boolean?)),
            Tuple.Create("menu.right", PanelItems, CType(True, Boolean?))}
    End Function

    Private Function ActionItem(action As CommanderAction, side As Boolean?) As MenuItem
        Dim mi As New MenuItem() With {.Header = action.Name(LanguageCode).Replace("_", "__"), .Tag = action}
        SetMenuIcon(mi, MenuGlyphs.ForAction(action.Id))
        Select Case action.Id
            Case "app.help" : System.Windows.Automation.AutomationProperties.SetAutomationId(mi, "help:help")
            Case "folder.new" : System.Windows.Automation.AutomationProperties.SetAutomationId(mi, "help:new-folder-action")
            Case "files.delete" : System.Windows.Automation.AutomationProperties.SetAutomationId(mi, "help:delete-action")
            Case "app.commandList" : System.Windows.Automation.AutomationProperties.SetAutomationId(mi, "help:command-list-action")
        End Select
        AddHandler mi.Click, Sub()
                                 If side.HasValue Then SetActive(side.Value)
                                 RunAction(action)
                             End Sub
        Return mi
    End Function

    Private NotInheritable Class MenuNode
        Public ReadOnly Property CaptionKey As String
        Public ReadOnly Property ActionId As String
        Public ReadOnly Property Children As String()
        Public ReadOnly Property IsSeparator As Boolean
        Public ReadOnly Property IsSchemes As Boolean
        ' A group that holds commands and further groups.
        Public ReadOnly Property Nodes As MenuNode()

        Private Sub New(captionKey As String, actionId As String, children As String(), isSeparator As Boolean, isSchemes As Boolean,
                        Optional nodes As MenuNode() = Nothing)
            Me.Nodes = nodes
            Me.CaptionKey = captionKey
            Me.ActionId = actionId
            Me.Children = children
            Me.IsSeparator = isSeparator
            Me.IsSchemes = isSchemes
        End Sub

        Public Shared Function Sep() As MenuNode
            Return New MenuNode(Nothing, Nothing, Nothing, True, False)
        End Function

        Public Shared Function Leaf(id As String) As MenuNode
            Return New MenuNode(Nothing, id, Nothing, False, False)
        End Function

        Public Shared Function Group(captionKey As String, ParamArray ids As String()) As MenuNode
            Return New MenuNode(captionKey, Nothing, ids, False, False)
        End Function

        Public Shared Function Nest(captionKey As String, ParamArray nodes As MenuNode()) As MenuNode
            Return New MenuNode(captionKey, Nothing, Nothing, False, False, nodes)
        End Function

        Public Shared Function Schemes() As MenuNode
            Return New MenuNode(Nothing, Nothing, Nothing, False, True)
        End Function
    End Class

    Private Shared Function MenuGroupsFor(menuKey As String, scheme As KeyScheme) As List(Of MenuNode)
        Select Case menuKey
            Case "menu.files"
                Dim nodes As New List(Of MenuNode) From {
                    MenuNode.Group("menu.group.openEdit", "file.open", "file.view", "file.edit", "file.notepad"),
                    MenuNode.Nest("menu.group.copyCreate",
                        MenuNode.Leaf("files.copy"), MenuNode.Leaf("files.move"), MenuNode.Leaf("files.copyHere"), MenuNode.Leaf("file.rename"),
                        MenuNode.Leaf("folder.new"), MenuNode.Leaf("folder.newInTarget"), MenuNode.Leaf("folder.newFromCursor"),
                        MenuNode.Group("menu.group.backgroundQueue", "files.copyBackground", "files.copyQueue", "files.moveBackground", "files.moveQueue")),
                    MenuNode.Group("menu.group.deleteKeep", "files.delete", "files.deleteNow", "files.deleteCursor", "files.bak", "files.multiRename", "files.hiddenToggle"),
                    MenuNode.Group("menu.group.archives", "arc.pack", "arc.pack7z", "arc.packMove", "arc.unpack", "arc.unpackHere", "arc.test"),
                    MenuNode.Group("menu.group.propertiesNames", "files.attributes", "files.dates", "file.properties", "file.print", "-", "files.copyNames", "files.copyNamesOnly"),
                    MenuNode.Group("menu.group.programsSend", "prog.fms.open", "prog.fms.folder", "prog.doc2html.open", "-", "devices.send", "devices.publishFolder")
                }
                If scheme = KeyScheme.NortonDos Then
                    nodes.Add(MenuNode.Sep())
                    nodes.Add(MenuNode.Group("menu.group.select", "mark.mask", "mark.unmask", "mark.all", "mark.none", "mark.invert", "mark.restore", "mark.toCursor"))
                    nodes.Add(MenuNode.Group("menu.group.attrClipboard", "mark.sameExt", "mark.sameExtOff", "mark.sameColour", "mark.sameColourOff", "-", "clip.copy", "clip.cut", "clip.paste"))
                End If
                nodes.Add(MenuNode.Sep())
                nodes.Add(MenuNode.Leaf("app.quit"))
                Return nodes
            Case "menu.mark"
                Return New List(Of MenuNode) From {
                    MenuNode.Group("menu.group.select", "mark.mask", "mark.unmask", "mark.all", "mark.none", "mark.invert", "mark.restore", "mark.toCursor"),
                    MenuNode.Group("menu.group.selectByAttr", "mark.sameExt", "mark.sameExtOff", "mark.sameColour", "mark.sameColourOff"),
                    MenuNode.Group("menu.group.clipboard", "clip.copy", "clip.cut", "clip.paste")
                }
            Case "menu.commands"
                Dim nodes As New List(Of MenuNode) From {
                    MenuNode.Group("menu.group.placesInfo", "find.files", "nav.hotlist", "nav.history", "panel.size", "panel.explorer", "nav.first"),
                    MenuNode.Nest("menu.group.navigation",
                        MenuNode.Group("menu.group.betweenPanels", "panel.swap", "panel.swapTabs", "panel.matchOther", "panel.matchThis", "nav.cursorToOther", "-",
                                       "compare.lists", "compare.content", "sync.folders"),
                        MenuNode.Leaf("nav.root"), MenuNode.Leaf("nav.back"), MenuNode.Leaf("nav.forward"), MenuNode.Leaf("nav.leftToCursor"),
                        MenuNode.Leaf("nav.rightToCursor"), MenuNode.Leaf("nav.driveLeft"), MenuNode.Leaf("nav.driveRight"), MenuNode.Leaf("view.tree")),
                    MenuNode.Group("menu.group.tools", "tool.duplicates","tool.secure", "tool.unsecure", "tool.reveal", "tool.wipe", "tool.backup", "tool.sizes", "tool.spaceMap", "tool.tempdir", "tool.statistics", "tool.hash", "tool.hashCreate", "tool.hashVerify", "tool.hashCompare", "tool.split", "tool.combine", "tool.holders", "tool.unblock", "drive.test", "drive.clean", "find.everything"),
                    MenuNode.Group("menu.group.tabs", "tab.new", "tab.newBackground", "tab.close", "tab.closeOthers", "tab.list", "workspace.switch", "workspace.previous", "workspace.save", "workspace.manage"),
                    MenuNode.Group("menu.group.terminals", "path.edit", "cmdline.focus", "cmdline.history", "cmdline.launches", "app.console", "app.powershell", "app.openExplorer", "app.openTotalCommander"),
                    MenuNode.Group("menu.group.programsSchedules", "prog.cyrflip.open", "prog.cyrflip.startup", "prog.sharemanager.open", "prog.ipmanager.open", "prog.schedule.new", "prog.schedule.monitor"),
                    MenuNode.Group("menu.group.jobsWindow", "run.undo", "run.undoList", "bar.newChain", "jobs.queues", "jobs.focus", PartNextId, PartPrevId, "app.commandList"),
                    MenuNode.Nest("menu.group.programFunctions",
                        MenuNode.Group("menu.group.fms", "prog.fms.slideshow", "prog.fms.resize", "prog.fms.sheet", "prog.fms.compare", "prog.fms.info"),
                        MenuNode.Group("menu.group.streams", "prog.streams.play", "prog.streams.record"),
                        MenuNode.Group("menu.group.doc2html", "prog.doc2html.convert", "prog.doc2html.translate", "prog.doc2html.status", "prog.doc2html.viewer", "prog.doc2html.secret"),
                        MenuNode.Group("menu.group.cyrflipScreen", "prog.cyrflip.screenshot", "prog.cyrflip.record", "prog.cyrflip.keepAwake"),
                        MenuNode.Group("menu.group.cyrflipFiles", "prog.cyrflip.fixLayout", "prog.cyrflip.flipCase", "prog.cyrflip.sheet", "prog.cyrflip.compare", "prog.cyrflip.shrink", "prog.cyrflip.crop", "prog.cyrflip.findText", "prog.cyrflip.sendFile", "prog.cyrflip.history", "prog.cyrflip.notes", "prog.cyrflip.symbols"),
                        MenuNode.Group("menu.group.shareManager", "prog.sharemanager.send", "prog.sharemanager.shareFolder", "prog.sharemanager.nightlyBackup", "prog.sharemanager.broadcast")),
                    MenuNode.Sep(),
                    MenuNode.Leaf("app.help")
                }
                Return nodes
            Case "menu.show"
                Return New List(Of MenuNode) From {
                    MenuNode.Group("menu.group.viewMode", "view.brief", "view.full", "view.thumbnails", "view.quick", "view.branch", "view.toggle", "view.columnMenu", "view.comments"),
                    MenuNode.Group("menu.group.sort", "sort.name", "sort.ext", "sort.date", "sort.size"),
                    MenuNode.Group("menu.group.filterShow", "show.all", "show.programs", "show.mask", "view.selectedOnly", "filter.quick", "filter.last"),
                    MenuNode.Sep(),
                    MenuNode.Group("menu.group.panelsBars", "view.hidden", "view.stacked", "view.centerBar", "view.barLargeIcons", "view.corners", "window.nextLanguage", "panel.leftOnOff", "panel.rightOnOff", "panel.inactiveOnOff"),
                    MenuNode.Group("menu.group.iconsColour", "view.icons.none", "view.icons.standard", "view.icons.own", "view.whyColour"),
                    MenuNode.Sep(),
                    MenuNode.Leaf("panel.reread"),
                    MenuNode.Leaf("app.fullScreen"),
                    MenuNode.Leaf("app.onTop")
                }
            Case "menu.left", "menu.right"
                Return New List(Of MenuNode) From {
                    MenuNode.Group("menu.group.viewMode", "view.brief", "view.full", "view.thumbnails", "view.quick", "view.branch", "view.toggle", "view.columnMenu", "view.comments"),
                    MenuNode.Group("menu.group.sort", "sort.name", "sort.ext", "sort.date", "sort.size"),
                    MenuNode.Group("menu.group.filterShow", "show.all", "show.programs", "show.mask", "view.selectedOnly", "filter.quick", "filter.last"),
                    MenuNode.Sep(),
                    MenuNode.Leaf("panel.reread")
                }
            Case "menu.configuration"
                Return New List(Of MenuNode) From {
                    MenuNode.Leaf("app.settings"),
                    MenuNode.Leaf("app.restartAdmin"),
                    MenuNode.Sep(),
                    MenuNode.Group("menu.group.keyScheme", "scheme.tc", "scheme.nc"),
                    MenuNode.Group("menu.group.typing", "typing.scheme", "typing.filter", "typing.jump", "typing.commandline"),
                    MenuNode.Sep(),
                    MenuNode.Leaf("app.f10quits"),
                    MenuNode.Sep(),
                    MenuNode.Schemes()
                }
            Case "menu.options"
                Return New List(Of MenuNode) From {
                    MenuNode.Leaf("app.settings"),
                    MenuNode.Leaf("app.restartAdmin"),
                    MenuNode.Sep(),
                    MenuNode.Group("menu.group.keyScheme", "scheme.tc", "scheme.nc"),
                    MenuNode.Group("menu.group.typing", "typing.scheme", "typing.filter", "typing.jump", "typing.commandline"),
                    MenuNode.Leaf("app.f10quits"),
                    MenuNode.Sep(),
                    MenuNode.Group("menu.group.panelsBars", "view.hidden", "view.stacked", "view.centerBar", "view.barLargeIcons", "view.corners", "window.nextLanguage", "panel.leftOnOff", "panel.rightOnOff", "panel.inactiveOnOff"),
                    MenuNode.Group("menu.group.iconsColour", "view.icons.none", "view.icons.standard", "view.icons.own", "view.whyColour", "-", "app.fullScreen", "app.onTop"),
                    MenuNode.Sep(),
                    MenuNode.Schemes()
                }
            Case Else
                Return Nothing
        End Select
    End Function

    Private Function GroupMenu(node As MenuNode, side As Boolean?, placed As HashSet(Of String), budget As Integer) As MenuItem
        Dim controls As New List(Of Control)()
        If node.Nodes IsNot Nothing Then
            For Each child In node.Nodes
                If child.ActionId IsNot Nothing Then
                    controls.Add(ActionItem(Actions.Find(child.ActionId), side))
                    placed.Add(child.ActionId)
                Else
                    controls.Add(GroupMenu(child, side, placed, budget))
                End If
            Next
        Else
            For Each id In node.Children
                If id = "-" Then
                    controls.Add(New Separator())
                Else
                    controls.Add(ActionItem(Actions.Find(id), side))
                    placed.Add(id)
                End If
            Next
        End If
        Dim title = CommanderText.T(node.CaptionKey, LanguageCode)
        Dim groupItem = MenuGrouping.MakeGroup(title, controls, iconFactory:=MenuIconFactory(MenuGlyphs.ForGroup(node.CaptionKey)))
        RefreshMenu(groupItem)
        If MenuGrouping.CountSelectable(groupItem.Items) > budget Then
            MenuGrouping.EnsureSubmenuLimit(groupItem, LanguageCode, title, budget, MenuIconFactory(MenuGlyphs.DefaultRangeGlyph))
        End If
        Return groupItem
    End Function

    Private Sub PopulateTopMenu(top As MenuItem, state As MenuTopState, budget As Integer, visibleFlatCount As Integer)
        state.BuiltBudget = budget
        state.BuiltVisibleCount = visibleFlatCount
        top.Items.Clear()
        Dim entry = state.Entry
        Dim side = entry.Item3
        Dim groups = If(visibleFlatCount > budget, MenuGroupsFor(entry.Item1, Bindings.Scheme), Nothing)
        If groups IsNot Nothing Then
            Dim placed As New HashSet(Of String)(StringComparer.Ordinal)
            For Each node In groups
                If node.IsSeparator Then
                    top.Items.Add(New Separator())
                ElseIf node.IsSchemes Then
                    top.Items.Add(SchemeMenu())
                ElseIf node.ActionId IsNot Nothing Then
                    top.Items.Add(ActionItem(Actions.Find(node.ActionId), side))
                    placed.Add(node.ActionId)
                Else
                    top.Items.Add(GroupMenu(node, side, placed, budget))
                End If
            Next
            For Each id In entry.Item2
                If id <> "-" AndAlso Not placed.Contains(id) Then
                    top.Items.Add(ActionItem(Actions.Find(id), side))
                End If
            Next
            RefreshMenu(top)
            If MenuGrouping.CountSelectable(top.Items) > budget Then
                MenuGrouping.EnsureSubmenuLimit(top, LanguageCode, state.RawTitle, budget, MenuIconFactory(MenuGlyphs.DefaultRangeGlyph))
                RefreshMenu(top)
            End If
        Else
            For Each id In entry.Item2
                If id = "-" Then
                    top.Items.Add(New Separator())
                Else
                    top.Items.Add(ActionItem(Actions.Find(id), side))
                End If
            Next
            If state.HasSchemes Then
                top.Items.Add(New Separator())
                top.Items.Add(SchemeMenu())
            End If
            RefreshMenu(top)
        End If
    End Sub

    Private Function EnsureMenuBudget(top As MenuItem) As Boolean
        Dim state As MenuTopState = Nothing
        If Not _menuTopMeta.TryGetValue(top, state) Then Return False
        Dim budget = MenuItemBudget()
        Dim visibleCount = CountVisibleFlat(state.Entry.Item2, state.HasSchemes)
        If state.BuiltBudget <> budget OrElse state.BuiltVisibleCount <> visibleCount Then
            PopulateTopMenu(top, state, budget, visibleCount)
            Return True
        End If
        Return False
    End Function

    Friend Sub BuildMenus()
        MenuBar.Items.Clear()
        _menuTopMeta.Clear()
        Dim budget = MenuItemBudget()
        For Each entry In MenuLayout()
            Dim rawHeader = CommanderText.T(entry.Item1, LanguageCode)
            Dim top As New MenuItem() With {.Header = If(rawHeader.Contains("_"c), rawHeader, "_" & rawHeader), .Tag = entry.Item1}
            SetMenuIcon(top, MenuGlyphs.ForTopMenu(entry.Item1))
            Dim hasSchemes = entry.Item1 = "menu.configuration" OrElse entry.Item1 = "menu.options"
            Dim state As New MenuTopState(entry, rawHeader.Replace("_", ""), hasSchemes)
            _menuTopMeta(top) = state
            PopulateTopMenu(top, state, budget, CountVisibleFlat(entry.Item2, hasSchemes))
            AddHandler top.SubmenuOpened, Sub(s, e)
                                               If e.OriginalSource Is top Then RefreshMenu(top)
                                           End Sub
            MenuBar.Items.Add(top)
        Next
        ' The button bars come after the drop-downs (RefreshBars adds them and fits the captions).
        RefreshBars()
    End Sub

    ' Shows only what can run, with its key and check mark now; no separator at an end or twice.
    Friend Sub RefreshMenu(top As MenuItem)
        ' A button-bar entry has no drop-down; the rule below would hide it as an empty menu.
        If IsBarMenuItem(top) Then Return
        If EnsureMenuBudget(top) Then Return
        Dim lastVisibleWasSeparator = True
        Dim lastSeparator As Separator = Nothing
        For Each child In top.Items.OfType(Of Control)()
            Dim mi = TryCast(child, MenuItem)
            If mi IsNot Nothing AndAlso MenuGrouping.GroupTag.Equals(mi.Tag) Then
                RefreshMenu(mi)
                If mi.Visibility = Visibility.Visible Then lastVisibleWasSeparator = False
            ElseIf mi IsNot Nothing AndAlso Not TypeOf mi.Tag Is CommanderAction Then
                ' A sub-menu of its own (the colour schemes): always shown.
                lastVisibleWasSeparator = False
            ElseIf mi IsNot Nothing Then
                Dim a = DirectCast(mi.Tag, CommanderAction)
                Dim visible = a.CanRun AndAlso Not a.Hidden
                mi.Visibility = If(visible, Visibility.Visible, Visibility.Collapsed)
                mi.InputGestureText = Bindings.KeyText(a.Id)
                mi.IsEnabled = a.IsEnabled Is Nothing OrElse a.IsEnabled.Invoke()
                mi.IsCheckable = a.IsChecked IsNot Nothing
                mi.IsChecked = a.IsChecked IsNot Nothing AndAlso a.IsChecked.Invoke()
                If visible Then lastVisibleWasSeparator = False
            Else
                Dim sep = DirectCast(child, Separator)
                sep.Visibility = If(lastVisibleWasSeparator, Visibility.Collapsed, Visibility.Visible)
                If Not lastVisibleWasSeparator Then lastSeparator = sep
                lastVisibleWasSeparator = True
            End If
        Next
        If lastVisibleWasSeparator AndAlso lastSeparator IsNot Nothing Then lastSeparator.Visibility = Visibility.Collapsed
        top.Visibility = If(top.Items.OfType(Of MenuItem)().Any(Function(m) m.Visibility = Visibility.Visible), Visibility.Visible, Visibility.Collapsed)
    End Sub

    ' The action ids a menu bar holds (the self-test compares the two schemes).
    Friend Function MenuActionIds() As HashSet(Of String)
        Return New HashSet(Of String)(MenuLayout().SelectMany(Function(m) m.Item2).Where(Function(id) id <> "-"), StringComparer.Ordinal)
    End Function
End Class
