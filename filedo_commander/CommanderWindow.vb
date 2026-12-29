Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives
Imports System.Windows.Interop
Imports System.Windows.Threading
Imports Sza.UiKit.Host

' The Commander window (FILEDO-0399, panels from FILEDO-0401): the menu bar with the FileDO button,
' two panels (each with its drive bar, tabs, path line, list and bottom line) side by side or one
' above the other with a divider between them, the F-key bar row and the command line row. Colours
' come only from ThemePalette roles, sizes only from the work area and the system metrics.
' Each window keeps its own panels on disk (WindowSlot): a restart reopens the same panels.
' FILEDO-0402: keys, typing, the F-key bar and the command line are in CommanderWindow.Keys.vb; the
' actions, menus and command list in CommanderWindow.Actions.vb.
Partial Public NotInheritable Class CommanderWindow
    Inherits Window

    Private ReadOnly _store As SettingsStore
    Private _palette As KitPalette

    Friend ReadOnly Property LanguageCode As String
    Private _isDark As Boolean
    Friend ReadOnly Property IsDark As Boolean
        Get
            Return _isDark
        End Get
    End Property
    Friend ReadOnly Property MenuBar As Menu
    Private ReadOnly _commandRow As DockPanel
    Friend ReadOnly Property CommandHelpButton As Button
    Friend ReadOnly Property FileDoButton As Button
    Friend ReadOnly Property LeftHost As PanelHost
    Friend ReadOnly Property RightHost As PanelHost
    Friend ReadOnly Property PanelsGrid As Grid
    Friend ReadOnly Property Divider As GridSplitter
    Friend ReadOnly Property FKeyBar As UniformGrid
    Friend ReadOnly Property CommandPrompt As TextBlock
    Friend ReadOnly Property CommandLine As TextBox
    ' FILEDO-0805: the faint hint inside the empty command line.
    Friend ReadOnly Property CommandHint As TextBlock
    Friend ReadOnly Property Icons As ShellIcons
    Friend Property Hotlist As Hotlist
    Friend ReadOnly Property Actions As ActionRegistry
    Friend ReadOnly Property Bindings As KeyMap
    Friend ReadOnly Property Commands As CommandHistory
    ' FILEDO-0583: the folders pinned to both panels, and every folder either panel showed.
    Friend ReadOnly Property Pins As PinnedFolders
    Friend ReadOnly Property Visited As New FolderHistory()

    Friend ReadOnly Property LeftPanel As Border
        Get
            Return LeftHost
        End Get
    End Property

    Friend ReadOnly Property RightPanel As Border
        Get
            Return RightHost
        End Get
    End Property

    Friend ReadOnly Property LeftView As PanelView
        Get
            Return LeftHost.View
        End Get
    End Property

    Friend ReadOnly Property RightView As PanelView
        Get
            Return RightHost.View
        End Get
    End Property

    Friend ReadOnly Property ActiveHost As PanelHost
        Get
            Return If(_rightActive, RightHost, LeftHost)
        End Get
    End Property

    Friend ReadOnly Property OtherHost As PanelHost
        Get
            Return If(_rightActive, LeftHost, RightHost)
        End Get
    End Property

    Friend ReadOnly Property Stacked As Boolean
        Get
            Return _stacked
        End Get
    End Property

    Friend ReadOnly Property Slot As WindowSlot
        Get
            Return _slot
        End Get
    End Property

    ' Shared panel settings; the rest of the Panels pages' names are in PanelOptions (FILEDO-0467).
    Public Const IconsSetting As String = "panels.icons"
    Public Const ShowHiddenSetting As String = "panels.showHidden"
    Public Const RightButtonSetting As String = "panels.rightButtonMarks"
    Public Const NetworkWaitSetting As String = "panels.networkWaitSeconds"
    Public Const HistoryKeptSetting As String = "panels.historyKept"

    Private _rightActive As Boolean
    Private _stacked As Boolean
    Private _ratio As Double = 0.5
    Private _slot As WindowSlot
    Private ReadOnly _saveTimer As DispatcherTimer
    Private ReadOnly _driveTimer As DispatcherTimer
    Private ReadOnly _imagePreview As ImageThumbnailPreview
    Private _showHidden As Boolean = False
    Private _restoring As Boolean

    Public Sub New(store As SettingsStore, Optional themeOverride As String = Nothing)
        FlatButtons.Dress(Me)
        _store = store
        _themeOverride = themeOverride
        LanguageCode = SharedPrefs.Language()
        _isDark = ThemePalette.ResolveIsDark(themeOverride)
        _palette = ThemePalette.Build(IsDark, InHighContrast)
        ControlLooks.Use(_palette)
        _imagePreview = New ImageThumbnailPreview(AddressOf Role)

        Title = CommanderText.T("title", LanguageCode)
        Language = Markup.XmlLanguage.GetLanguage(LanguageCode)
        Icon = LoadIcon()
        Background = Role("SurfaceWindow")
        Foreground = Role("TextPrimary")

        Icons = New ShellIcons() With {.Mode = ParseIconMode(store.SharedPart.GetString(IconsSetting))}
        _showHidden = store.SharedPart.GetFlag(ShowHiddenSetting, False)
        Hotlist = Hotlist.Read(store.SharedPart)
        Pins = PinnedFolders.Read(store.SharedPart)
        Actions = ActionRegistry.Create()
        Bindings = New KeyMap(Actions)
        Bindings.Load(store.SharedPart)
        Commands = New CommandHistory()
        Commands.Load(store.SharedPart)

        Dim root As New DockPanel() With {.LastChildFill = True}

        Dim topRow As New DockPanel() With {.Background = Role("SurfaceRaised")}
        FileDoButton = New Button() With {
            .Content = CommanderText.T("fileDo.button", LanguageCode) & " ▾", .Padding = New Thickness(8, 0, 8, 0),
            .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border"), .Focusable = False,
            .ToolTip = CommanderText.T("fileDo.tip", LanguageCode)
        }
        AutomationProperties.SetName(FileDoButton, CommanderText.T("fileDo.tip", LanguageCode))
        AddHandler FileDoButton.Click, Sub() ShowFileDoMenu()
        ' FILEDO-1082: the menu row is the title row too; the window's own buttons stand in its corner.
        TitleRow = topRow
        BuildWindowButtons()
        BuildTitleReadouts()
        DockPanel.SetDock(WindowButtons, Dock.Right)
        topRow.Children.Add(WindowButtons)
        DockPanel.SetDock(FileDoButton, Dock.Right)
        topRow.Children.Add(FileDoButton)
        DockPanel.SetDock(TitleReadouts, Dock.Right)
        topRow.Children.Add(TitleReadouts)
        MenuBar = New Menu() With {.Background = Role("SurfaceRaised"), .Foreground = Role("TextPrimary")}
        StyleMenuBar()
        topRow.Children.Add(MenuBar)
        AddHandler topRow.SizeChanged, Sub() FitMenuBar()
        DockPanel.SetDock(topRow, Dock.Top)
        root.Children.Add(topRow)
        ' FILEDO-0430: the top bar right under the menu.
        Dim barRow = BuildBarRow()
        DockPanel.SetDock(barRow, Dock.Top)
        root.Children.Add(barRow)
        ' FILEDO-0466: one drive bar for both panels, shown when the Layout page asks for it.
        _sharedDrives = New WrapPanel() With {.Background = Role("SurfaceSunken"), .Visibility = Visibility.Collapsed}
        AutomationProperties.SetName(_sharedDrives, CommanderText.T("drive.bar", LanguageCode))
        DockPanel.SetDock(_sharedDrives, Dock.Top)
        root.Children.Add(_sharedDrives)
        ' FILEDO-1650: quiet main-window notice bar for personal-access join notices.
        Dim circleNotice = BuildCircleNoticeBar()
        DockPanel.SetDock(circleNotice, Dock.Top)
        root.Children.Add(circleNotice)

        ' FILEDO-1530: optional slim status-bar readouts strip, collapsed unless selected in Layout.
        root.Children.Add(BuildStatusReadoutsBar())
        FKeyBar = New UniformGrid() With {.Rows = 1, .Background = Role("SurfaceRaised")}
        ' FILEDO-0974: the F-key bar stands between the two corners.
        Dim bottomRow = BuildBottomRow()
        DockPanel.SetDock(bottomRow, Dock.Bottom)
        root.Children.Add(bottomRow)
        ' FILEDO-0698, FILEDO-1149: the Sort to bar stands with the keys, under the panels.
        Dim sortBar = BuildSortBar()
        DockPanel.SetDock(sortBar, Dock.Bottom)
        root.Children.Add(sortBar)
        ' FILEDO-0404: the run line sits right above the F-key bar; FILEDO-0435 adds the immediate recording line.
        root.Children.Add(BuildRunLine())
        root.Children.Add(BuildRecordingLine())

        CommandPrompt = New TextBlock() With {
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(4, 0, 4, 0),
            .Foreground = Role("TextMuted"),
            .TextTrimming = TextTrimming.CharacterEllipsis,
            .Text = ">"
        }
        CommandLine = New TextBox() With {
            .Background = Role("SurfaceSunken"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")
        }
        AutomationProperties.SetName(CommandLine, CommanderText.T("commandline", LanguageCode))
        AutomationProperties.SetAutomationId(CommandLine, "help:line")
        ' FILEDO-0805: a faint localized hint overlays the empty line so it does not read as a blank box.
        CommandHint = New TextBlock() With {
            .Text = CommanderText.T("commandline.hint", LanguageCode),
            .IsHitTestVisible = False,
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(4, 0, 4, 0),
            .Foreground = Role("TextMuted"),
            .Visibility = Visibility.Collapsed
        }
        Dim commandStack As New Grid()
        commandStack.Children.Add(CommandLine)
        commandStack.Children.Add(CommandHint)
        AddHandler CommandLine.PreviewKeyDown, AddressOf OnCommandLineKey
        AddHandler CommandLine.TextChanged, Sub()
                                                If Not _applyingCompletion Then
                                                    _completionItems = Nothing
                                                    _completionIndex = -1
                                                End If
                                                ShowCommandLinePart()
                                            End Sub
        _commandRow = New DockPanel()
        ' A deep folder must not push the typing box out: the prompt takes at most half of the row.
        AddHandler _commandRow.SizeChanged, Sub(s, e) CommandPrompt.MaxWidth = e.NewSize.Width / 2
        CommandHelpButton = CommanderHelp.HelpButton(Me, CommanderHelpContent.CommandLine, LanguageCode, AddressOf Role)
        DockPanel.SetDock(CommandHelpButton, Dock.Right)
        DockPanel.SetDock(CommandPrompt, Dock.Left)
        _commandRow.Children.Add(CommandHelpButton)
        _commandRow.Children.Add(CommandPrompt)
        _commandRow.Children.Add(commandStack)
        DockPanel.SetDock(_commandRow, Dock.Bottom)
        root.Children.Add(_commandRow)
        ' FILEDO-0418: the jobs strip sits right under the panels.
        root.Children.Add(BuildStrip())

        PanelsGrid = New Grid()
        LeftHost = New PanelHost(AddressOf Role, LanguageCode, "panel.left", New PanelState())
        RightHost = New PanelHost(AddressOf Role, LanguageCode, "panel.right", New PanelState())
        Divider = New GridSplitter() With {
            .HorizontalAlignment = HorizontalAlignment.Stretch,
            .VerticalAlignment = VerticalAlignment.Stretch,
            .ResizeBehavior = GridResizeBehavior.PreviousAndNext,
            .Background = Role("Border"),
            .Focusable = False
        }
        AddHandler Divider.DragCompleted, Sub() KeepRatio()
        PanelsGrid.Children.Add(LeftHost)
        PanelsGrid.Children.Add(Divider)
        PanelsGrid.Children.Add(RightHost)
        InitQuickView()
        ApplyLayout(False, 0.5)
        AutomationProperties.SetAutomationId(PanelsGrid, "help:panels")
        Dim contentArea As New Grid()
        contentArea.Children.Add(PanelsGrid)
        _helpCard = BuildHelpCard()
        contentArea.Children.Add(_helpCard)
        root.Children.Add(contentArea)

        InitColumns()
        For Each host In {LeftHost, RightHost}
            Dim h = host
            WirePanel(h)
        Next
        AttachActions()
        AttachColumnActions()
        AttachRunActions()
        AttachArchiveActions()
        AttachToolActions()
        AttachExchange()
        AttachSettingsActions()
        AttachUserCommandActions()
        AttachM3KeyActions()
        AttachBarActions()
        InitAddons()
        BuildMenus()
        UpdateFKeyBar(ModifierKeys.None, True)
        LoadLook()
        ApplyPanelOptions()
        AddHandler SystemParameters.StaticPropertyChanged, AddressOf OnSystemParameterChanged
        AddHandler Microsoft.Win32.SystemEvents.UserPreferenceChanged, AddressOf OnUserPreferenceChanged
        SetActive(False)

        Content = root
        ApplyPlacement(WindowPlacement.Read(_store.PcPart))
        Topmost = _store.PcPart.GetFlag(OnTopSetting, False)
        StyleWindowButtons()

        _saveTimer = New DispatcherTimer(DispatcherPriority.Background, Dispatcher) With {.Interval = TimeSpan.FromSeconds(1)}
        AddHandler _saveTimer.Tick, Sub()
                                        _saveTimer.Stop()
                                        SavePanels()
                                    End Sub
        _driveTimer = New DispatcherTimer(DispatcherPriority.Background, Dispatcher) With {.Interval = TimeSpan.FromSeconds(15)}
        AddHandler _driveTimer.Tick, Sub() RefreshDrives()

        AddHandler SourceInitialized, Sub()
                                          ThemePalette.ApplyTitleBar(New WindowInteropHelper(Me).Handle, IsDark)
                                          TakeTitleRow()
                                      End Sub
        AddHandler Loaded, Sub() OnLoaded()
        AddHandler ContentRendered, Sub()
                                        If FindProgramsOnStart Then StartProgramFinder()
                                        If FirstStartDue Then
                                            FirstStartDue = False
                                            Dispatcher.BeginInvoke(Sub() ShowFirstStart(firstTime:=True))
                                        End If
                                    End Sub
        AddHandler Closing, Sub() SaveOnClose()
        AddHandler Closed, Sub()
                               RemoveHandler SystemParameters.StaticPropertyChanged, AddressOf OnSystemParameterChanged
                               RemoveHandler Microsoft.Win32.SystemEvents.UserPreferenceChanged, AddressOf OnUserPreferenceChanged
                               _saveTimer.Stop()
                               _driveTimer.Stop()
                               CleanupCornersOnClose()
                               CleanupColumnsOnClose()
                               CleanupAddonsOnClose()
                               CleanupProgramsOnClose()
                               CleanupQuickViewOnClose()
                               CleanupSearchOnClose()
                               _imagePreview.Dispose()
                               _slot?.Dispose()
                               _slot = Nothing
                               UnregisterContextMenuFKeySync()
                           End Sub
        AddHandler PreviewKeyDown, AddressOf OnWindowKey
        AddHandler PreviewKeyUp, AddressOf OnWindowKeyUp
        AddHandler PreviewTextInput, AddressOf OnWindowText
        AddHandler Deactivated, Sub() UpdateFKeyBar(ModifierKeys.None)
        AddHandler Activated, Sub() UpdateFKeyBar(FKeyModifiers.Invoke())
        AddHandler GotKeyboardFocus, Sub() SyncFKeyBar()
        MenuBar.AddHandler(MenuItem.SubmenuClosedEvent, New RoutedEventHandler(AddressOf OnFKeyPopupClosed), True)
        RegisterContextMenuFKeySync()
    End Sub

    ' The folder both panels open with when nothing is saved: the user's own folder. The measured
    ' scene sets StartFolder to Nothing and fills the panels itself (no slot, nothing saved).
    Friend Property StartFolder As String = Environment.GetFolderPath(Environment.SpecialFolder.UserProfile)

    ' What closing keeps: the placement, and the panels unless a restart already saved them. Also run
    ' when Windows ends the session or an update closes Commander (Program.OnSessionEnding, FILEDO-0508),
    ' where no Closing event may come before the process ends.
    Friend Sub SaveOnClose()
        If Not _keepSavedPlacement Then SavePlacement()
        If Not _keepSavedPanels Then SavePanels()
        SaveStatistics()
        CloseLog()
    End Sub

    ' The folder named on the command line (Explorer's "Open in FileDO Commander", or left panel when two folders are passed); Nothing = none.
    Friend Property OpenFolder As String
    ' The second folder named on the command line (right panel, FILEDO-0644); Nothing = none.
    Friend Property OpenRightFolder As String
    ' FILEDO-0791: "show --page external-control" opens External control after load without changing settings.
    Friend Property ShowExternalControlOnStart As Boolean

    Private Sub OnLoaded()
        If Not String.IsNullOrEmpty(StartFolder) Then
            _slot = WindowSlot.Claim(_store.Folder)
            Dim choices = PanelOptions.Read(_store.SharedPart)
            Dim saved = WindowPanels.Read(_store.PcPart, _slot.Number, choices.HistoryKept)
            If Not choices.Reopen Then ForgetTabs(saved)
            RestorePanels(saved)
            LeftHost.ShowCurrentTab()
            RightHost.ShowCurrentTab()
            ' FILEDO-0508: "Open in FileDO Commander" on a folder - a new tab there, the saved tabs kept.
            ' FILEDO-0644: two folder arguments open left and right panels respectively.
            If Not String.IsNullOrEmpty(OpenFolder) AndAlso Not String.IsNullOrEmpty(OpenRightFolder) Then
                LeftHost.NewTabAt(OpenFolder, False)
                RightHost.NewTabAt(OpenRightFolder, False)
            ElseIf Not String.IsNullOrEmpty(OpenFolder) Then
                ActiveHost.NewTabAt(OpenFolder, False)
            End If
            RefreshDrives()
            _driveTimer.Start()
            SettleRuns()
            StartStatistics()
            StartLog()
        End If
        Dim refused = BarProblemLines()
        If refused.Count > 0 Then ShowNote(ActiveHost, String.Join(" ", refused))
        ActiveHost.View.List.Focus()
        If ShowExternalControlOnStart Then
            ShowExternalControlOnStart = False
            Dispatcher.BeginInvoke(Sub() OpenExternalControl())
        End If
        ScheduleStartupMemoryTrim()
    End Sub

    <System.Runtime.InteropServices.DllImport("kernel32.dll", SetLastError:=True)>
    Private Shared Function SetProcessWorkingSetSize(hProcess As IntPtr, dwMinimumWorkingSetSize As IntPtr, dwMaximumWorkingSetSize As IntPtr) As Boolean
    End Function

    ' FILEDO-0663 (STG-07): shed startup JIT/WPF temporary allocations and trim Working Set once panels settle.
    Private Sub ScheduleStartupMemoryTrim()
        Dim timer As New DispatcherTimer(DispatcherPriority.Background) With {
            .Interval = TimeSpan.FromMilliseconds(1500)
        }
        AddHandler timer.Tick, Sub()
                                   timer.Stop()
                                   Try
                                       GC.Collect(2, GCCollectionMode.Aggressive, True, True)
                                       GC.WaitForPendingFinalizers()
                                       GC.Collect(2, GCCollectionMode.Aggressive, True, True)
                                       Using proc = System.Diagnostics.Process.GetCurrentProcess()
                                           SetProcessWorkingSetSize(proc.Handle, New IntPtr(-1), New IntPtr(-1))
                                       End Using
                                   Catch
                                   End Try
                               End Sub
        timer.Start()
    End Sub

    ' "Reopen the last folders and tabs" off: the panels start at StartFolder; history and view stay.
    Friend Shared Sub ForgetTabs(saved As WindowPanels)
        For Each s In {saved.Left, saved.Right}
            s.Tabs.Clear()
            s.ActiveTab = 0
        Next
    End Sub

    ' Puts saved panels into the window; empty panels open StartFolder.
    Friend Sub RestorePanels(saved As WindowPanels)
        _restoring = True
        Try
            Visited.Kept = saved.Visited.Kept
            Visited.Load(saved.Visited.ToJson())
            For Each pair In {Tuple.Create(LeftHost, saved.Left), Tuple.Create(RightHost, saved.Right)}
                Dim host = pair.Item1
                Dim s = pair.Item2
                If s.Tabs.Count = 0 AndAlso Not String.IsNullOrEmpty(StartFolder) Then s.Tabs.Add(New PanelTab(StartFolder))
                host.State.Tabs.Clear()
                host.State.Tabs.AddRange(s.Tabs)
                host.State.ActiveTab = s.ActiveTab
                host.State.History.Kept = s.History.Kept
                host.State.History.Load(s.History.ToJson())
                host.State.History.LoadUses(s.History.UsesToJson())
                For i = 0 To 2
                    host.State.ColumnWidths(i) = s.ColumnWidths(i)
                Next
                host.State.SortColumn = s.SortColumn
                host.State.SortDescending = s.SortDescending
                host.View.List.SortBy(s.SortColumn, s.SortDescending)
                host.View.List.SetColumnWidths(s.ColumnWidths)
                If s.ViewMode = PanelViewMode.CustomColumns AndAlso Not String.IsNullOrEmpty(s.ColumnViewId) Then
                    Dim savedView = ColumnViews?.FindById(s.ColumnViewId)
                    If savedView IsNot Nothing Then
                        host.SetCustomColumnView(savedView)
                    Else
                        host.SetViewMode(PanelViewMode.Full)
                    End If
                Else
                    host.SetViewMode(s.ViewMode)
                End If
                host.RefreshTabs()
            Next
            ApplyLayout(saved.Stacked, saved.Ratio)
            SetActive(saved.RightActive)
        Finally
            _restoring = False
        End Try
    End Sub

    ' What the window would keep on disk now.
    Friend Function CurrentPanels() As WindowPanels
        Return New WindowPanels() With {.Left = LeftHost.State, .Right = RightHost.State, .Stacked = _stacked,
                                        .Ratio = _ratio, .RightActive = _rightActive, .Visited = Visited}
    End Function

    Friend Sub SavePanels()
        If _slot Is Nothing Then Return
        Try
            KeepRatio()
            CurrentPanels().Write(_store.PcPart, _slot.Number)
            _store.PcPart.Save()
        Catch
            ' A settings folder that cannot be written loses the panels, never the window.
        End Try
    End Sub

    Private Sub ScheduleSave()
        If _restoring OrElse _slot Is Nothing Then Return
        _saveTimer.Stop()
        _saveTimer.Start()
    End Sub

    Private Sub WirePanel(host As PanelHost)
        host.View.ShowHidden = _showHidden
        WirePanelColumns(host)
        WirePanelChoices(host)
        host.View.List.IconSource = If(Icons.Mode = IconMode.None, Nothing, Function(item As PanelItem) Icons.IconFor(host.View.Folder, item, host.View.List.WantsLargeIcons))
        AddHandler host.View.List.FontStepRequested, Sub(sender, direction) StepPanelFont(direction)
        AddHandler host.StateChanged, Sub() MarkSharedDrive()
        AddHandler host.StateChanged, Sub() ShowCommandPrompt()
        AddHandler Icons.IconArrived, Sub() host.View.List.Redraw()
        AddHandler host.Activated, Sub() SetActive(host Is RightHost)
        AddHandler host.HotlistRequested, Sub()
                                              SetActive(host Is RightHost)
                                              ShowHotlist(host.HotlistButton)
                                          End Sub
        AddHandler host.HistoryRequested, Sub()
                                              SetActive(host Is RightHost)
                                              ShowHistory()
                                          End Sub
        AddHandler host.View.DrivesRequested, Sub()
                                                  SetActive(host Is RightHost)
                                                  ShowAt(BuildDriveMenu(host), host.View.DrivesButton, PlacementMode.Bottom)
                                              End Sub
        AddHandler host.View.HistoryRequested, Sub()
                                                   SetActive(host Is RightHost)
                                                   ShowAt(BuildHistoryMenu(host), host.View.HistoryButton, PlacementMode.Bottom)
                                               End Sub
        AddHandler host.FolderVisited, Sub(folder) Visited.Add(folder)
        AddHandler host.PinToggleRequested, Sub(folder) TogglePin(folder)
        AddHandler host.PinMoveRequested, Sub(folder, delta) MovePin(folder, delta)
        host.ShowPins(Pins)
        AddHandler host.StateChanged, Sub() ScheduleSave()
        AddHandler host.View.List.ContextMenuRequested, Sub(s, p) ShowExplorerMenu(host, p)
        AddHandler host.View.List.ImagePreviewRequested,
            Sub(item, p)
                If _panelOptions Is Nothing OrElse Not _panelOptions.ImagePreview OrElse Not ThumbnailPanelView.IsPictureItem(item) Then
                    _imagePreview.Cancel()
                    Return
                End If
                Dim target = ThumbnailPanelView.ResolveItemPath(host.View.Folder, item)
                If String.IsNullOrEmpty(target) OrElse QuickViewContent.IsVirtualPath(target) Then
                    _imagePreview.Cancel()
                    Return
                End If
                _imagePreview.Show(Me, target, p)
            End Sub
        AddHandler host.View.List.SelectionContextMenuRequested, Sub(s, p) ShowSelectionContextMenu(host, p)
        AddHandler host.View.List.FileOpenRequested, Sub(s, item)
                                                         ' An archiver of the user's own opens an archive on Enter, and so does Windows with
                                                         ' "open like folders" off (FILEDO-0457); Ctrl+PgDn still enters it.
                                                         Dim ownArchiver = Places.IsArchiveName(item.Name) AndAlso Not Places.IsInsideArchive(host.View.Folder) AndAlso
                                                                           (Not ArchivesOpenOnEnter OrElse KindProgram(item.Name) <> "")
                                                         If ownArchiver OrElse Not OpenArchive(host, item) Then RunAction(Actions.Find("file.open"))
                                                     End Sub
        AddHandler host.View.List.ListChanged, Sub()
                                                   If Not _quickViewSide.HasValue OrElse host Is If(_quickViewSide.Value, LeftHost, RightHost) Then
                                                       SyncQuickView()
                                                   End If
                                               End Sub
    End Sub

    ' ---- layout -----------------------------------------------------------------------------------

    Friend Sub SetActive(right As Boolean)
        _rightActive = right
        LeftHost.IsActivePanel = Not right
        RightHost.IsActivePanel = right
        MarkSharedDrive()
        ShowCommandPrompt()
        SyncQuickView()
        ScheduleSave()
    End Sub

    ' FILEDO-0931: the prompt names the active panel's folder. Its UI Automation name is that text,
    ' so no AutomationProperties.Name is set on it.
    Private Sub ShowCommandPrompt()
        Dim folder = If(ActiveHost.View.Folder, "")
        ' FILEDO-1863: a device place is named, not spelled with its internal id.
        If DevicePlace.IsDevicePath(folder) OrElse DevicePlace.IsListPath(folder) Then folder = DevicePlace.Caption(folder)
        Dim text = folder & ">"
        CommandPrompt.Text = text
        CommandPrompt.ToolTip = text
    End Sub

    ' Side by side (columns) or one above the other (rows); the divider between them keeps the share.
    Friend Sub ApplyLayout(stacked As Boolean, ratio As Double)
        _stacked = stacked
        _ratio = WindowPanels.ClampRatio(ratio)
        PanelsGrid.ColumnDefinitions.Clear()
        PanelsGrid.RowDefinitions.Clear()
        Dim first = If(_leftShown, New GridLength(_ratio, GridUnitType.Star), New GridLength(0))
        Dim second = If(_rightShown, New GridLength(1 - _ratio, GridUnitType.Star), New GridLength(0))
        LeftHost.Visibility = If(_leftShown, Visibility.Visible, Visibility.Collapsed)
        RightHost.Visibility = If(_rightShown, Visibility.Visible, Visibility.Collapsed)
        Divider.Visibility = If(_leftShown AndAlso _rightShown, Visibility.Visible, Visibility.Collapsed)
        If stacked Then
            PanelsGrid.RowDefinitions.Add(New RowDefinition() With {.Height = first})
            PanelsGrid.RowDefinitions.Add(New RowDefinition() With {.Height = GridLength.Auto})
            PanelsGrid.RowDefinitions.Add(New RowDefinition() With {.Height = second})
            Divider.Width = Double.NaN
            Divider.Height = SystemParameters.ResizeFrameHorizontalBorderHeight
            Divider.ResizeDirection = GridResizeDirection.Rows
        Else
            PanelsGrid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = first})
            PanelsGrid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
            PanelsGrid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = second})
            Divider.Height = Double.NaN
            Divider.Width = SystemParameters.ResizeFrameVerticalBorderWidth
            Divider.ResizeDirection = GridResizeDirection.Columns
        End If
        Dim i = 0
        For Each element As UIElement In New UIElement() {LeftHost, Divider, RightHost}
            Grid.SetColumn(element, If(stacked, 0, i))
            Grid.SetRow(element, If(stacked, i, 0))
            i += 1
        Next
        ApplyQuickViewLayout(stacked)
        RefreshBars()
        ScheduleSave()
    End Sub

    ' Reads the share back from the grid after the divider was dragged.
    Private Sub KeepRatio()
        Dim a, b As Double
        If Not (_leftShown AndAlso _rightShown) Then Return
        If _stacked AndAlso PanelsGrid.RowDefinitions.Count = 3 Then
            a = PanelsGrid.RowDefinitions(0).ActualHeight
            b = PanelsGrid.RowDefinitions(2).ActualHeight
        ElseIf Not _stacked AndAlso PanelsGrid.ColumnDefinitions.Count = 3 Then
            a = PanelsGrid.ColumnDefinitions(0).ActualWidth
            b = PanelsGrid.ColumnDefinitions(2).ActualWidth
        End If
        If a + b > 0 Then
            _ratio = WindowPanels.ClampRatio(a / (a + b))
            ScheduleSave()
        End If
    End Sub

    Friend Sub ToggleStacked()
        KeepRatio()
        ApplyLayout(Not _stacked, _ratio)
    End Sub

    ' ---- menus ------------------------------------------------------------------------------------

    Private Function Item(key As String, gesture As String, action As Action, Optional glyphId As String = Nothing) As MenuItem
        Dim mi As New MenuItem() With {.Header = CommanderText.T(key, LanguageCode), .InputGestureText = gesture}
        If Not String.IsNullOrWhiteSpace(glyphId) Then SetMenuIcon(mi, glyphId)
        AddHandler mi.Click, Sub() action()
        Return mi
    End Function

    Friend Sub SetShowHidden(value As Boolean)
        _showHidden = value
        LeftHost.View.ShowHidden = value
        RightHost.View.ShowHidden = value
        _store.SharedPart.SetFlag(ShowHiddenSetting, value)
        SaveShared()
    End Sub

    Friend Sub SetIconMode(mode As IconMode)
        Icons.Mode = mode
        For Each host In {LeftHost, RightHost}
            Dim h = host
            h.View.List.IconSource = If(mode = IconMode.None, Nothing, Function(item As PanelItem) Icons.IconFor(h.View.Folder, item, h.View.List.WantsLargeIcons))
            h.View.List.Redraw()
        Next
        _store.SharedPart.SetString(IconsSetting, mode.ToString().ToLowerInvariant())
        SaveShared()
    End Sub

    Private Shared Function ParseIconMode(value As String) As IconMode
        Dim mode As IconMode
        If [Enum].TryParse(value, True, mode) AndAlso [Enum].IsDefined(GetType(IconMode), mode) Then Return mode
        Return IconMode.Own
    End Function

    Private Sub SaveShared()
        Try
            _store.SharedPart.Save()
        Catch
        End Try
    End Sub

    ' ---- hotlist and history ----------------------------------------------------------------------

    Friend Function BuildHotlistMenu(host As PanelHost) As ContextMenu
        Dim menu As New ContextMenu()
        AutomationProperties.SetName(menu, CommanderText.T("cmd.hotlist", LanguageCode))
        Dim budget = MenuItemBudget()
        Dim index = 0
        Dim topControls = BuildHotlistLevel(host, 0, index, budget)
        Dim tail As New List(Of Control)()
        tail.Add(New Separator())
        tail.Add(Item("hotlist.add", "", Sub() AddToHotlist(host.View.Folder), MenuGlyphs.ForRole("hotlist.add")))
        Dim here = host.View.Folder
        Dim pinned = Pins.IndexOf(here) >= 0
        Dim pin = Item(If(pinned, "pin.remove", "pin.this"), "", Sub() TogglePin(here), MenuGlyphs.ForRole("hotlist.pin"))
        pin.IsEnabled = pinned OrElse PinnedFolders.CanPin(here)
        tail.Add(pin)
        tail.Add(Item("hotlist.edit", "", Sub() EditHotlist(host), MenuGlyphs.ForRole("hotlist.edit")))

        If Hotlist.Lines.Count = 0 Then
            menu.Items.Add(New MenuItem() With {.Header = CommanderText.T("hotlist.empty", LanguageCode), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
            For Each c In tail
                menu.Items.Add(c)
            Next
        Else
            For Each c In topControls
                menu.Items.Add(c)
            Next
            For Each c In tail
                menu.Items.Add(c)
            Next
        End If
        AddHandler menu.Closed,
            Sub()
                Dispatcher.BeginInvoke(Sub()
                                           If Not IsTextFieldFocused() Then FocusPanel(host)
                                       End Sub, DispatcherPriority.Input)
            End Sub
        Return menu
    End Function

    Private Function BuildHotlistLevel(host As PanelHost, level As Integer, ByRef index As Integer, budget As Integer) As List(Of Control)
        Dim controls As New List(Of Control)()
        While index < Hotlist.Lines.Count AndAlso Hotlist.Lines(index).Level >= level
            Dim line = Hotlist.Lines(index)
            index += 1
            Select Case line.Kind
                Case HotlistKind.Separator
                    controls.Add(New Separator())
                Case HotlistKind.SubMenu
                    Dim title = Hotlist.MenuHeader(line)
                    Dim subGlyph = MenuGlyphs.ForRole("hotlist.submenu")
                    Dim sub_ As New MenuItem() With {.Header = title}
                    SetMenuIcon(sub_, subGlyph)
                    Dim children = BuildHotlistLevel(host, level + 1, index, budget)
                    For Each c In children
                        sub_.Items.Add(c)
                    Next
                    controls.Add(sub_)
                Case Else
                    Dim target = line.ExpandedFolder()
                    Dim mi As New MenuItem() With {.Header = Hotlist.MenuHeader(line), .ToolTip = target}
                    SetMenuIcon(mi, MenuGlyphs.ForRole("hotlist.folder"))
                    AddHandler mi.Click, Sub()
                                             host.NavigateTo(target)
                                             FocusPanel(host)
                                         End Sub
                    controls.Add(mi)
            End Select
        End While
        Return controls
    End Function

    ' Ctrl+D and the menu open the list over the panel; its button opens it under itself.
    Friend Sub ShowHotlist(Optional anchor As UIElement = Nothing)
        Dim host = ActiveHost
        Dim menu = BuildHotlistMenu(host)
        If anchor Is Nothing Then
            menu.PlacementTarget = host.View.List
            menu.Placement = PlacementMode.Relative
            menu.HorizontalOffset = 8
            menu.VerticalOffset = 8
        Else
            menu.PlacementTarget = anchor
            menu.Placement = PlacementMode.Bottom
        End If
        menu.IsOpen = True
    End Sub

    Friend Sub AddToHotlist(folder As String)
        If String.IsNullOrEmpty(folder) Then Return
        Hotlist.AddFolder(folder)
        SaveHotlist()
    End Sub

    Private Sub SaveHotlist()
        Hotlist.Write(_store.SharedPart)
        SaveShared()
        RaiseEvent HotlistChanged(Me, EventArgs.Empty)
    End Sub

    Private Sub EditHotlist(host As PanelHost)
        Dim editor As New HotlistEditor(Hotlist.Clone(), host.View.Folder, LanguageCode, AddressOf Role) With {.Owner = Me, .FontFamily = FontFamily}
        If editor.ShowDialog() = True Then
            Hotlist = editor.Result
            SaveHotlist()
        End If
        FocusPanel(host)
    End Sub

    Friend Function BuildHistoryMenu(host As PanelHost) As ContextMenu
        Dim menu As New ContextMenu()
        Dim budget = MenuItemBudget()
        AutomationProperties.SetName(menu, CommanderText.T("cmd.history", LanguageCode))
        Dim recentItems As New List(Of MenuItem)()
        For Each folder In host.State.History.Shown(_panelOptions.HistoryShown)
            recentItems.Add(FolderItem(host, folder))
        Next
        Dim tail As New List(Of Control)()
        Dim often = If(_panelOptions.Frequent, host.State.History.Frequent(), New List(Of String)())
        If often.Count > 0 Then
            Dim frequentTitle = CommanderText.T("history.frequent", LanguageCode)
            Dim freqGlyph = MenuGlyphs.ForRole("history.frequent")
            Dim sub_ As New MenuItem() With {.Header = frequentTitle}
            SetMenuIcon(sub_, freqGlyph)
            Dim oftenItems = often.Select(Function(f) FolderItem(host, f)).ToList()
            MenuGrouping.AddPartitioned(sub_.Items, oftenItems, LanguageCode, frequentTitle, budget, MenuIconFactory(freqGlyph))
            tail.Add(New Separator())
            tail.Add(sub_)
        End If
        tail.Add(New Separator())
        Dim all As New MenuItem() With {.Header = CommanderText.T("history.all", LanguageCode)}
        SetMenuIcon(all, MenuGlyphs.ForRole("history.all"))
        AddHandler all.Click, Sub() ShowAllHistory(host)
        tail.Add(all)

        If recentItems.Count = 0 Then
            menu.Items.Add(New MenuItem() With {.Header = CommanderText.T("history.empty", LanguageCode), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
            For Each c In tail
                menu.Items.Add(c)
            Next
        Else
            MenuGrouping.AppendWithTail(menu.Items, recentItems, tail, LanguageCode, CommanderText.T("menu.group.recentFolders", LanguageCode), maxItems:=budget, groupIconFactory:=MenuIconFactory(MenuGlyphs.ForGroup("menu.group.recentFolders")))
        End If
        Return menu
    End Function

    ' ---- the full history and the pinned folders (FILEDO-0583) ------------------------------------

    Friend Function BuildHistoryWindow() As HistoryWindow
        Return New HistoryWindow(Visited.Items.ToList(), Pins, AddressOf TogglePin, LanguageCode, AddressOf Role) With {.FontFamily = FontFamily}
    End Function

    Private Sub ShowAllHistory(host As PanelHost)
        Dim dialog = BuildHistoryWindow()
        dialog.Owner = Me
        If dialog.ShowDialog() <> True Then Return
        If dialog.InNewTab Then host.NewTabAt(dialog.Chosen, False) Else host.NavigateTo(dialog.Chosen)
        host.View.List.Focus()
    End Sub

    Friend Sub TogglePin(folder As String)
        If Pins.Toggle(folder) Then SavePins()
    End Sub

    Friend Sub MovePin(folder As String, delta As Integer)
        If Pins.Move(folder, delta) Then SavePins()
    End Sub

    Private Sub SavePins()
        Pins.Write(_store.SharedPart)
        SaveShared()
        LeftHost.ShowPins(Pins)
        RightHost.ShowPins(Pins)
    End Sub

    Private Function FolderItem(host As PanelHost, folder As String) As MenuItem
        Dim mi As New MenuItem() With {.Header = folder.Replace("_", "__")}
        SetMenuIcon(mi, MenuGlyphs.ForRole("history.folder"))
        AddHandler mi.Click, Sub() host.NavigateTo(folder)
        Return mi
    End Function

    Friend Sub ShowHistory()
        Dim host = ActiveHost
        Dim menu = BuildHistoryMenu(host)
        menu.PlacementTarget = If(_options.ShowPath, CType(host.PathCrumbs, UIElement), host.View.List)
        menu.Placement = PlacementMode.Bottom
        menu.IsOpen = True
    End Sub

    ' ---- Explorer menu, drives, FileDO ------------------------------------------------------------

    Private Sub ShowExplorerMenu(host As PanelHost, screenPoint As Point)
        _imagePreview.Cancel()
        SetActive(host Is RightHost)
        Dim folder = host.View.Folder
        If String.IsNullOrEmpty(folder) OrElse host.View.MessageState IsNot Nothing AndAlso host.View.MessageState <> "empty" Then Return
        ' FILEDO-0466: a coloured file's menu also asks why.
        Dim why = If(PaintingRule() Is Nothing, Nothing, Actions.Find("view.whyColour").Name(LanguageCode))
        Dim context = ActionContext.ForSelection(folder, host.View.List.Items, host.View.List.CursorItem)
        context.Host = host
        context.OtherHost = If(host Is LeftHost, RightHost, LeftHost)
        ' FILEDO-0630: group secondary tools, per-program actions and send-to devices into readable submenus without duplicates.
        Dim extras = BuildExplorerMenuExtras(why, context)
        Try
            ShellMenu.ShowWithItems(Me, folder, host.SelectedNames(), screenPoint, extras, Sub() RunAction(Actions.Find("file.rename")))
        Finally
            SyncFKeyBar()
        End Try
        host.RereadKeepingMarks()
    End Sub

    Friend Function BuildExplorerMenuExtras(why As String, context As ActionContext) As List(Of ShellMenuExtra)
        Dim extras As New List(Of ShellMenuExtra)()
        Dim seenTopCaptions As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim seenActions As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        If Not String.IsNullOrWhiteSpace(why) Then
            Dim whyText = why.Trim()
            If seenTopCaptions.Add(whyText) Then
                extras.Add(New ShellMenuExtra With {.Text = whyText, .ActionId = "view.whyColour", .Run = Sub() ShowWhyColour()})
                seenActions.Add("view.whyColour")
            End If
        End If
        ' FILEDO-0420: FileDO's tools that fit the selection in one submenu.
        Dim toolItems = DeduplicateExtras(
            ToolMenuExtras(context).Select(Function(pair) New ShellMenuExtra With {.Text = pair.Item1, .Run = pair.Item2}),
            seenActions)
        If toolItems.Count > 0 Then
            Dim toolsCaption = CommanderText.T("shiftMenu.tools", LanguageCode)
            If seenTopCaptions.Add(toolsCaption.Trim()) Then
                extras.Add(New ShellMenuExtra With {.Text = toolsCaption, .SubItems = toolItems})
            End If
        End If
        ' FILEDO-0434: functions of installed programs grouped under a Programs submenu, nesting multi-item programs by name.
        Dim rawPrograms = DeduplicateExtras(ProgramMenuItems(context), seenActions)
        If rawPrograms.Count > 0 Then
            Dim programChildren As New List(Of ShellMenuExtra)()
            Dim byProgram As New Dictionary(Of String, List(Of ShellMenuExtra))(StringComparer.OrdinalIgnoreCase)
            Dim programOrder As New List(Of String)()
            For Each entry In rawPrograms
                Dim key = If(entry.ProgramKey, "")
                Dim bucket As List(Of ShellMenuExtra) = Nothing
                If Not byProgram.TryGetValue(key, bucket) Then
                    bucket = New List(Of ShellMenuExtra)()
                    byProgram(key) = bucket
                    programOrder.Add(key)
                End If
                bucket.Add(New ShellMenuExtra With {
                    .Text = entry.Text,
                    .IconPath = entry.IconPath,
                    .ActionId = entry.ActionId,
                    .ProgramKey = entry.ProgramKey,
                    .Run = entry.Run
                })
            Next
            Dim firstGroup = True
            For Each key In programOrder
                Dim bucket = byProgram(key)
                If bucket.Count = 1 Then
                    Dim singleItem = bucket(0)
                    singleItem.SeparatorBefore = Not firstGroup
                    programChildren.Add(singleItem)
                Else
                    Dim found = FoundProgramByKey(key)
                    Dim groupName = If(found IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(found.Program.Name), found.Program.Name, key)
                    Dim groupIcon = If(bucket.FirstOrDefault(Function(x) Not String.IsNullOrEmpty(x.IconPath))?.IconPath, "")
                    programChildren.Add(New ShellMenuExtra With {
                        .Text = groupName,
                        .IconPath = groupIcon,
                        .ProgramKey = key,
                        .SeparatorBefore = Not firstGroup,
                        .SubItems = bucket
                    })
                End If
                firstGroup = False
            Next
            Dim programsCaption = CommanderText.T("shiftMenu.programs", LanguageCode)
            If programChildren.Count > 0 AndAlso seenTopCaptions.Add(programsCaption.Trim()) Then
                extras.Add(New ShellMenuExtra With {.Text = programsCaption, .SubItems = programChildren})
            End If
        End If
        ' FILEDO-0733: folder AI assistant action (direct item when one is installed, submenu when several).
        Dim assistantItems = DeduplicateExtras(AssistantContextMenuItems(context), seenActions)
        If assistantItems.Count = 1 Then
            Dim singleItem = assistantItems(0)
            Dim singleCaption = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("assistant.openSingle", LanguageCode), singleItem.Text).Trim()
            If seenTopCaptions.Add(singleCaption) Then
                singleItem.Text = singleCaption
                singleItem.SeparatorBefore = extras.Count > 0
                extras.Add(singleItem)
            End If
        ElseIf assistantItems.Count > 1 Then
            Dim assistantCaption = CommanderText.T("cmd_menu_assistant", LanguageCode)
            If seenTopCaptions.Add(assistantCaption.Trim()) Then
                extras.Add(New ShellMenuExtra With {.Text = assistantCaption, .SubItems = assistantItems, .SeparatorBefore = extras.Count > 0})
            End If
        End If
        ' FILEDO-0453: "Send to device" submenu for connected devices and removable drives.
        Dim sendItems = DeduplicateExtras(
            SendMenuExtras(context).Select(Function(pair) New ShellMenuExtra With {.Text = pair.Item1, .Run = pair.Item2}),
            seenActions)
        If sendItems.Count > 0 Then
            Dim sendCaption = CommanderText.T("shiftMenu.send", LanguageCode)
            If seenTopCaptions.Add(sendCaption.Trim()) Then
                extras.Add(New ShellMenuExtra With {.Text = sendCaption, .SubItems = sendItems, .SeparatorBefore = extras.Count > 0})
            End If
        End If
        ' FILEDO-1434: publish the selected local folder.
        Dim publish = PublishMenuExtra(context)
        If publish IsNot Nothing AndAlso seenTopCaptions.Add(publish.Item1.Trim()) Then
            extras.Add(New ShellMenuExtra With {.Text = publish.Item1, .ActionId = "devices.publishFolder", .Run = publish.Item2,
                                                .SeparatorBefore = extras.Count > 0})
        End If
        ' FILEDO-1532: enabled open action add-ons matching the selection or folder.
        Dim addonItems = DeduplicateExtras(AddonMenuItems(context), seenActions)
        If addonItems.Count > 0 Then
            Dim addonsCaption = AddonTexts.T("addon.menu", LanguageCode)
            If seenTopCaptions.Add(addonsCaption.Trim()) Then
                extras.Add(New ShellMenuExtra With {.Text = addonsCaption, .SubItems = addonItems, .SeparatorBefore = extras.Count > 0})
            End If
        End If
        Return extras
    End Function

    Private Shared Function DeduplicateExtras(items As IEnumerable(Of ShellMenuExtra),
                                              seenActions As HashSet(Of String)) As List(Of ShellMenuExtra)
        Dim result As New List(Of ShellMenuExtra)()
        Dim seenCaptions As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        If items Is Nothing Then Return result
        For Each entry In items
            If entry Is Nothing Then Continue For
            Dim text = If(entry.Text, "").Trim()
            If text.Length = 0 Then Continue For
            If Not String.IsNullOrEmpty(entry.ActionId) AndAlso Not seenActions.Add(entry.ActionId) Then Continue For
            If Not seenCaptions.Add(text) Then Continue For
            entry.Text = text
            result.Add(entry)
        Next
        Return result
    End Function

    Private Sub ShowExplorerMenuAtCursor()
        Dim host = ActiveHost
        Dim list = host.View.List
        Dim r = list.RowRect(list.CursorIndex)
        Dim p = list.PointToScreen(New Point(r.Left + r.Height, r.Bottom))
        ShowExplorerMenu(host, p)
    End Sub

    Private Sub ShowSelectionContextMenuAtCursor()
        Dim host = ActiveHost
        Dim list = host.View.List
        Dim r = list.RowRect(list.CursorIndex)
        Dim p = If(PresentationSource.FromVisual(list) Is Nothing, New Point(0, 0), list.PointToScreen(New Point(r.Left + r.Height, r.Bottom)))
        ShowSelectionContextMenu(host, p)
    End Sub

    Private Sub RefreshDrives()
        LinkedDevices.RefreshSoon()
        Dim hideEmpty = _panelOptions.HideEmptyDrives
        Dim network = _panelOptions.NetworkDrives
        ' FILEDO-0450: the connected, unlocked phones follow the drives; the add-on is not asked when the
        ' owner took the phone off the drive bar (FILEDO-0457).
        Dim phone = DriveBarShows(PanelOptions.DriveBarPhoneSetting)
        Task.Run(Function() DriveProbe.List(hideEmpty).Where(Function(d) network OrElse d.Kind <> IO.DriveType.Network).
                     Concat(If(phone, PhoneDrives(), New List(Of DriveEntry)())).ToList()).ContinueWith(
            Sub(t)
                If t.Status <> TaskStatus.RanToCompletion Then Return
                Dispatcher.BeginInvoke(Sub()
                                           LeftHost.SetDrives(t.Result)
                                           RightHost.SetDrives(t.Result)
                                           SetSharedDrives(t.Result)
                                       End Sub)
            End Sub)
    End Sub

    ' FileDO's own window, found beside Commander or where FileDO is installed.
    Friend Shared Function FindFileDo() As String
        Dim here = AppContext.BaseDirectory
        Dim candidates As New List(Of String) From {Path.Combine(here, "filedo_win.exe")}
        Dim installed = CommandLineRun.InstalledFileDoFolder()
        If installed IsNot Nothing Then candidates.Add(Path.Combine(installed, "filedo_win.exe"))
        candidates.Add(Path.GetFullPath(Path.Combine(here, "..", "bin", "filedo_win.exe")))
        candidates.Add(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "Programs", "FileDO", "filedo_win.exe"))
        candidates.Add(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles), "FileDO", "filedo_win.exe"))
        Return candidates.FirstOrDefault(Function(c) File.Exists(c))
    End Function

    Private Sub ShowFileDoMenu()
        Dim exe = FindFileDo()
        Dim menu As New ContextMenu() With {.PlacementTarget = FileDoButton, .Placement = PlacementMode.Bottom}
        If exe Is Nothing Then
            menu.Items.Add(New MenuItem() With {.Header = CommanderText.T("fileDo.missing", LanguageCode), .IsEnabled = False})
        Else
            menu.Items.Add(Item("fileDo.window", "", Sub() StartFileDo(exe, False), MenuGlyphs.ForRole("fileDo.window")))
            menu.Items.Add(Item("fileDo.disks", "", Sub() StartFileDo(exe, True), MenuGlyphs.ForRole("fileDo.disks")))
        End If
        menu.IsOpen = True
    End Sub

    Private Shared Sub StartFileDo(exe As String, disks As Boolean)
        Try
            Dim info As New ProcessStartInfo(exe) With {.UseShellExecute = False, .WorkingDirectory = Path.GetDirectoryName(exe)}
            If disks Then info.ArgumentList.Add("--disks")
            Process.Start(info)?.Dispose()
        Catch
            ' A FileDO that cannot start leaves Commander as it was.
        End Try
    End Sub

    ' ---- looks and placement ----------------------------------------------------------------------

    Friend Function Role(name As String) As Brush
        Dim c As Color
        If _palette.TryGetColor(name, c) Then Return ThemePalette.FrozenBrush(c)
        Return ThemePalette.FallbackBrush(name)
    End Function

    Private Shared Function LoadIcon() As ImageSource
        Try
            Dim stream = GetType(CommanderWindow).Assembly.GetManifestResourceStream("FileDOCommander.icon.ico")
            If stream Is Nothing Then Return Nothing
            Return BitmapFrame.Create(stream, BitmapCreateOptions.None, BitmapCacheOption.OnLoad)
        Catch
            Return Nothing
        End Try
    End Function

    ' A saved place is used when it still lies on a screen; otherwise the window takes a share of
    ' the work area, centred.
    Private Sub ApplyPlacement(saved As WindowPlacement)
        If saved IsNot Nothing AndAlso saved.IsOnScreen() Then
            WindowStartupLocation = WindowStartupLocation.Manual
            Left = saved.Left
            Top = saved.Top
            Width = saved.Width
            Height = saved.Height
            If saved.Maximized Then WindowState = WindowState.Maximized
            Return
        End If
        Dim area = SystemParameters.WorkArea
        Width = area.Width * 0.75
        Height = area.Height * 0.75
        WindowStartupLocation = WindowStartupLocation.CenterScreen
    End Sub

    Friend Sub SavePlacement()
        Try
            Dim bounds = If(WindowState = WindowState.Normal, New Rect(Left, Top, ActualWidth, ActualHeight), RestoreBounds)
            If Double.IsNaN(bounds.Left) OrElse bounds.Width <= 0 OrElse bounds.Height <= 0 Then Return
            Dim place As New WindowPlacement(bounds.Left, bounds.Top, bounds.Width, bounds.Height, WindowState = WindowState.Maximized)
            place.Write(_store.PcPart)
            _store.PcPart.Save()
        Catch
            ' A settings folder that cannot be written loses the window place, never the close.
        End Try
    End Sub

End Class

' Where a window stood on this PC; kept in the per-PC settings file.
Public NotInheritable Class WindowPlacement
    Public ReadOnly Property Left As Double
    Public ReadOnly Property Top As Double
    Public ReadOnly Property Width As Double
    Public ReadOnly Property Height As Double
    Public ReadOnly Property Maximized As Boolean

    Public Sub New(left As Double, top As Double, width As Double, height As Double, maximized As Boolean)
        Me.Left = left
        Me.Top = top
        Me.Width = width
        Me.Height = height
        Me.Maximized = maximized
    End Sub

    Public Shared Function Read(file As SettingsStore.SettingsFile) As WindowPlacement
        Dim w = file.GetNumber("window.width", Double.NaN)
        Dim h = file.GetNumber("window.height", Double.NaN)
        If Double.IsNaN(w) OrElse Double.IsNaN(h) OrElse w <= 0 OrElse h <= 0 Then Return Nothing
        Return New WindowPlacement(file.GetNumber("window.left", 0), file.GetNumber("window.top", 0), w, h,
                                   String.Equals(file.GetString("window.state"), "maximized", StringComparison.Ordinal))
    End Function

    Public Sub Write(file As SettingsStore.SettingsFile)
        file.SetNumber("window.left", Math.Round(Left, 1))
        file.SetNumber("window.top", Math.Round(Top, 1))
        file.SetNumber("window.width", Math.Round(Width, 1))
        file.SetNumber("window.height", Math.Round(Height, 1))
        file.SetString("window.state", If(Maximized, "maximized", "normal"))
    End Sub

    Public Function IsOnScreen() As Boolean
        Dim screen As New Rect(SystemParameters.VirtualScreenLeft, SystemParameters.VirtualScreenTop,
                               SystemParameters.VirtualScreenWidth, SystemParameters.VirtualScreenHeight)
        Return screen.IntersectsWith(New Rect(Left, Top, Width, Height))
    End Function

    Public Overrides Function ToString() As String
        Return String.Format(CultureInfo.InvariantCulture, "{0},{1} {2}x{3}{4}", Left, Top, Width, Height, If(Maximized, " maximized", ""))
    End Function
End Class
