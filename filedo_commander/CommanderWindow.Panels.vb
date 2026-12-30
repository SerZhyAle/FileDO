Option Strict On
Option Explicit On
Option Infer On

' The panel choices of the Settings window's Panels pages (FILEDO-0467), applied at once.
Partial Public Class CommanderWindow

    Private _panelOptions As New PanelOptions()
    Private _leftWatch As FolderWatch
    Private _rightWatch As FolderWatch
    Private _workingLists As WorkingListStore
    Private _thumbnailCache As ThumbnailCache

    ' FILEDO-0712 (M4 P04): shared local thumbnail cache for both panels (never in synced settings).
    Friend ReadOnly Property ThumbnailsCache As ThumbnailCache
        Get
            If _thumbnailCache Is Nothing Then
                _thumbnailCache = New ThumbnailCache(
                    ThumbnailCache.ResolveFolder(_store.PcPart.GetString(SettingsPageThumbnails.KeyCacheFolder, "")),
                    ThumbnailCacheLimit())
            End If
            Return _thumbnailCache
        End Get
    End Property

    Private Function ThumbnailCacheLimit() As Long
        Return CLng(Math.Clamp(_store.PcPart.GetNumber(SettingsPageThumbnails.KeyCacheLimitMb, SettingsPageThumbnails.DefaultLimitMb),
                               SettingsPageThumbnails.MinLimitMb, SettingsPageThumbnails.MaxLimitMb)) * 1024L * 1024L
    End Function

    ' The cache's place or limit was changed in Settings (FILEDO-0384): used from now on, without a restart.
    ' Pictures left in the former place are removed; only files the cache itself wrote are touched.
    Friend Function ApplyThumbnailCacheSettings() As Task
        Dim folder = ThumbnailCache.ResolveFolder(_store.PcPart.GetString(SettingsPageThumbnails.KeyCacheFolder, ""))
        Dim former = ThumbnailsCache
        If String.Equals(former.CacheFolder, folder, StringComparison.OrdinalIgnoreCase) Then
            former.MaxCacheBytes = ThumbnailCacheLimit()
            Return Task.Run(Sub() former.EvictIfNeeded())
        End If
        _thumbnailCache = New ThumbnailCache(folder, ThumbnailCacheLimit())
        For Each host In {LeftHost, RightHost}
            host?.View.Thumbnails?.UseCache(_thumbnailCache)
        Next
        Return Task.Run(Sub()
                            former.ClearCache()
                            former.Dispose()
                        End Sub)
    End Function

    Private Sub CleanupThumbnailsOnClose()
        LeftHost?.View.Thumbnails?.Dispose()
        RightHost?.View.Thumbnails?.Dispose()
        _thumbnailCache?.Dispose()
        _thumbnailCache = Nothing
    End Sub

    ' FILEDO-0711: working list store rooted at Commander's settings folder (<settings>\working-lists\).
    Friend ReadOnly Property WorkingLists As WorkingListStore
        Get
            If _workingLists Is Nothing Then
                _workingLists = New WorkingListStore(_store.Folder)
                WorkingListStore.ActiveStore = _workingLists
            End If
            Return _workingLists
        End Get
    End Property

    ' Wires the working list store to both panels so virtual tabs load/reload consistently.
    Private Sub InitWorkingLists()
        Dim store = WorkingLists
        WorkingListStore.ActiveStore = store
        For Each host In {LeftHost, RightHost}
            If host IsNot Nothing Then host.View.WorkingLists = store
        Next
    End Sub

    ' Opens a working list as a virtual tab in the given panel (reused by P09 branch view and P11 search Feed to list).
    Friend Function OpenWorkingList(host As PanelHost, list As WorkingList, Optional newTab As Boolean = True) As PanelTab
        If host Is Nothing OrElse list Is Nothing Then Return Nothing
        InitWorkingLists()
        WorkingLists.Put(list)
        _lastWorkingListPlace = list.Place
        Dim place = list.Place
        If newTab Then
            host.NewTabAt(place, False)
        Else
            host.NavigateTo(place)
        End If
        Return host.State.Current
    End Function

    ' Opens the current panel selection (marked rows, or cursor item) as a working list tab (Ctrl+Shift+A).
    Friend Function OpenSelectionAsWorkingList(host As PanelHost) As WorkingList
        If host Is Nothing Then Return Nothing
        InitWorkingLists()
        Dim folder = host.View.Folder
        Dim items = host.View.List.Items
        Dim marked = items.Where(Function(i) i.Marked AndAlso Not i.IsParent).ToList()
        Dim chosen As List(Of PanelItem)
        If marked.Count > 0 Then
            chosen = marked
        ElseIf host.View.List.CursorItem IsNot Nothing AndAlso Not host.View.List.CursorItem.IsParent Then
            chosen = New List(Of PanelItem) From {host.View.List.CursorItem}
        Else
            Return Nothing
        End If
        Dim paths = chosen.Select(Function(i) If(Not String.IsNullOrEmpty(i.FullPath), i.FullPath, If(String.IsNullOrEmpty(folder), i.Name, IO.Path.Combine(folder, i.Name)))).ToList()
        Dim baseName = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("wl.fromSelection", LanguageCode), paths.Count)
        Dim list = WorkingLists.CreateFromPaths(paths, baseName, persist:=True)
        OpenWorkingList(host, list, newTab:=True)
        ScheduleSave()
        Return list
    End Function

    ' Creates or replaces a named working list tab with the given paths (for P09 branch view and P11 search Feed to list).
    Friend Function FeedToWorkingList(host As PanelHost, name As String, paths As IEnumerable(Of String), Optional persist As Boolean = True,
                                      Optional newTab As Boolean = True) As WorkingList
        If host Is Nothing Then Return Nothing
        InitWorkingLists()
        Dim list = WorkingLists.CreateFromPaths(paths, name, persist:=persist)
        OpenWorkingList(host, list, newTab)
        ScheduleSave()
        Return list
    End Function

    ' Adds paths into the panel's active working list tab without moving files on disk.
    Friend Function AddPathsToWorkingList(host As PanelHost, paths As IEnumerable(Of String)) As Integer
        If host Is Nothing OrElse Not WorkingListStore.IsWorkingListPath(host.View.Folder) Then Return 0
        InitWorkingLists()
        Dim list = WorkingLists.GetOrCreate(host.View.Folder)
        Dim added = list.AddPaths(paths)
        _lastWorkingListPlace = list.Place
        If added > 0 Then
            WorkingLists.Save(list)
            host.Reread()
            ShowNote(host, String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("wl.drop.added", LanguageCode), added, list.Name))
        End If
        Return added
    End Function

    ' Removes the selected item(s) from the active working list without deleting anything on disk.
    Friend Function RemoveSelectedFromWorkingList(host As PanelHost) As Integer
        If host Is Nothing OrElse Not WorkingListStore.IsWorkingListPath(host.View.Folder) Then Return 0
        InitWorkingLists()
        Dim list = WorkingLists.GetOrCreate(host.View.Folder)
        Dim items = host.View.List.Items
        Dim marked = items.Where(Function(i) i.Marked AndAlso Not i.IsParent).ToList()
        Dim chosen = If(marked.Count > 0, marked, If(host.View.List.CursorItem IsNot Nothing AndAlso Not host.View.List.CursorItem.IsParent, New List(Of PanelItem) From {host.View.List.CursorItem}, New List(Of PanelItem)()))
        Dim removed = list.RemovePaths(chosen.Select(Function(i) i.FullPath))
        If removed > 0 Then
            WorkingLists.Save(list)
            host.Reread()
        End If
        Return removed
    End Function

    ' Clears all entries from the active working list tab without touching files on disk.
    Friend Sub ClearWorkingList(host As PanelHost)
        If host Is Nothing OrElse Not WorkingListStore.IsWorkingListPath(host.View.Folder) Then Return
        InitWorkingLists()
        Dim list = WorkingLists.GetOrCreate(host.View.Folder)
        list.Clear()
        WorkingLists.Save(list)
        host.Reread()
    End Sub

    ' Opens the cursor item's real parent folder in the panel and highlights the item.
    Friend Sub OpenWorkingListItemFolder(host As PanelHost)
        If host Is Nothing Then Return
        Dim item = host.View.List.CursorItem
        Dim parent = WorkingList.ParentFolderOf(item)
        If String.IsNullOrEmpty(parent) Then Return
        host.NavigateTo(parent, item.Name)
    End Sub

    ' Saves the active working list under a user-chosen name in Commander's settings folder.
    Friend Sub SaveActiveWorkingList(host As PanelHost)
        If host Is Nothing OrElse Not WorkingListStore.IsWorkingListPath(host.View.Folder) Then Return
        InitWorkingLists()
        Dim list = WorkingLists.GetOrCreate(host.View.Folder)
        Dim answer = TextPrompt.Ask(Me, CommanderText.T("wl.save", LanguageCode), CommanderText.T("wl.prompt.name", LanguageCode), list.Name, CommanderText.T("hed.ok", LanguageCode), LanguageCode, AddressOf Role)
        If String.IsNullOrWhiteSpace(answer) Then Return
        Dim target = WorkingLists.SaveAsName(list, answer.Trim())
        If Not String.Equals(WorkingListStore.CleanName(answer.Trim()), list.Name, StringComparison.OrdinalIgnoreCase) Then
            host.NavigateTo(WorkingListStore.PlaceFor(answer.Trim()))
        End If
        ShowNote(host, String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("wl.saved", LanguageCode), IO.Path.GetFileName(target)))
    End Sub

    ' Saves the active working list to a user-chosen JSON file path.
    Friend Sub SaveActiveWorkingListToFile(host As PanelHost)
        If host Is Nothing OrElse Not WorkingListStore.IsWorkingListPath(host.View.Folder) Then Return
        InitWorkingLists()
        Dim list = WorkingLists.GetOrCreate(host.View.Folder)
        Dim dlg As New Microsoft.Win32.SaveFileDialog() With {
            .FileName = WorkingListStore.SafeFileName(list.Name) & WorkingListStore.FileExtension,
            .DefaultExt = WorkingListStore.FileExtension,
            .Filter = "JSON (*.json)|*.json"
        }
        If dlg.ShowDialog(Me) <> True Then Return
        WorkingLists.Save(list, dlg.FileName)
        ShowNote(host, String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("wl.saved", LanguageCode), IO.Path.GetFileName(dlg.FileName)))
    End Sub

    Friend Function BuildSavedWorkingListsMenu(host As PanelHost, Optional savedNames As IList(Of String) = Nothing) As ContextMenu
        InitWorkingLists()
        Dim menu As New ContextMenu()
        Dim saved = If(savedNames, WorkingLists.ListSaved())
        Dim savedItems As New List(Of MenuItem)()
        For Each entryName In saved
            Dim listName = entryName
            Dim mi As New MenuItem() With {.Header = listName.Replace("_", "__"), .Tag = listName}
            SetMenuIcon(mi, MenuGlyphs.ForRole("wl.savedItem"))
            AddHandler mi.Click, Sub()
                                     Dim loaded = WorkingLists.LoadNamed(listName)
                                     If loaded IsNot Nothing Then
                                         OpenWorkingList(host, loaded, newTab:=True)
                                         ShowNote(host, String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("wl.loaded", LanguageCode), loaded.Name))
                                     End If
                                 End Sub
            savedItems.Add(mi)
        Next
        Dim openFile As New MenuItem() With {.Header = CommanderText.T("wl.load", LanguageCode)}
        SetMenuIcon(openFile, MenuGlyphs.ForRole("wl.load"))
        AddHandler openFile.Click, Sub()
                                       Dim dlg As New Microsoft.Win32.OpenFileDialog() With {.Filter = "JSON (*.json)|*.json"}
                                       If dlg.ShowDialog(Me) <> True Then Return
                                       Dim loaded = WorkingLists.LoadFrom(dlg.FileName)
                                       If loaded IsNot Nothing Then
                                           OpenWorkingList(host, loaded, newTab:=True)
                                           ShowNote(host, String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("wl.loaded", LanguageCode), loaded.Name))
                                       End If
                                   End Sub
        Dim tail As New List(Of Control) From {New Separator(), openFile}
        If savedItems.Count = 0 Then
            menu.Items.Add(New MenuItem() With {.Header = CommanderText.T("wl.noSaved", LanguageCode), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
            For Each c In tail
                menu.Items.Add(c)
            Next
        Else
            MenuGrouping.AppendWithTail(menu.Items, savedItems, tail, LanguageCode, CommanderText.T("menu.group.savedLists", LanguageCode), maxItems:=MenuItemBudget(), groupIconFactory:=MenuIconFactory(MenuGlyphs.ForGroup("menu.group.savedLists")))
        End If
        Return menu
    End Function

    ' Opens a saved working list menu (settings folder lists + browse for a custom JSON file).
    Friend Sub ShowSavedWorkingListsMenu(host As PanelHost)
        If host Is Nothing Then Return
        Dim menu = BuildSavedWorkingListsMenu(host)
        menu.PlacementTarget = host.TabStrip
        menu.Placement = Controls.Primitives.PlacementMode.Bottom
        menu.IsOpen = True
    End Sub

    ' Raised when the hotlist changed here (Add this folder, the editor); the settings page reloads.
    Friend Event HotlistChanged As EventHandler

    Friend ReadOnly Property PanelChoices As PanelOptions
        Get
            Return _panelOptions
        End Get
    End Property

    Friend Function WatchedFolder(right As Boolean) As String
        Return If(right, _rightWatch, _leftWatch)?.Folder
    End Function

    ' Reads the choices and hands them to both panels; called for each new panel and after a change.
    Friend Sub ApplyPanelOptions()
        _panelOptions = PanelOptions.Read(_store.SharedPart)
        If Not _panelOptions.ImagePreview Then _imagePreview?.Cancel()
        Visited.Kept = _panelOptions.HistoryKept
        Visited.Trim()
        For Each host In {LeftHost, RightHost}
            If host Is Nothing Then Continue For
            host.State.LockedOpensNewTab = _panelOptions.LockedOpensNewTab
            host.State.NewTabAtEnd = _panelOptions.NewTabAtEnd
            host.State.History.Kept = _panelOptions.HistoryKept
            host.State.History.Trim()
            host.ApplyPanelOptions(_panelOptions)
            host.View.WaitingAfter = TimeSpan.FromSeconds(_panelOptions.WaitingAfterSeconds)
            host.View.GiveUpAfter = TimeSpan.FromSeconds(_panelOptions.GiveUpSeconds)
            host.View.MatchAnyPart = _panelOptions.MatchAnyPart
            host.View.ThumbnailAutoSwitchEnabled = _panelOptions.ThumbnailAutoSwitchEnabled
            host.View.ThumbnailAutoSwitchThresholdPercent = _panelOptions.ThumbnailAutoSwitchThresholdPercent
            Dim list = host.View.List
            list.RightButtonMarks = _panelOptions.RightButtonMarks
            list.SpaceMovesDown = _panelOptions.SpaceMovesDown
            list.IconClickSelects = _panelOptions.IconClickSelects
            list.SingleClickOpens = _panelOptions.SingleClickOpens
            list.ThumbnailTileSize = _panelOptions.ThumbnailTileSize
            list.ThumbnailCaptionLines = _panelOptions.ThumbnailCaptionLines
        Next
        UpdateWatches()
    End Sub

    ' The panel wiring the choices need, once per panel.
    Private Sub WirePanelChoices(host As PanelHost)
        Dim watch As New FolderWatch(Dispatcher)
        If _leftWatch Is Nothing Then
            _leftWatch = watch
        Else
            _rightWatch = watch
        End If
        AddHandler watch.Changed, Sub()
                                      Dim refreshed = host.View.Refresh()
                                  End Sub
        AddHandler watch.PollTick, Sub()
                                       Dim refreshed = host.View.Refresh(skipIfBusy:=True)
                                   End Sub
        AddHandler host.StateChanged, Sub() UpdateWatch(host, watch)
        ' A folder that did not answer or cannot be read replaces the one watched before.
        AddHandler host.View.MessageChanged, Sub() UpdateWatch(host, watch)
        Dim loader As New ThumbnailLoader(ThumbnailsCache)
        host.View.Thumbnails = loader
        AddHandler Closed, Sub()
                               watch.Dispose()
                               loader.Dispose()
                           End Sub
        AddHandler host.View.List.FolderSizeRequested,
            Sub(s, item)
                If _panelOptions.SpaceCountsFolder Then host.ShowSizeOf(New List(Of PanelItem) From {item})
            End Sub
    End Sub

    Private Sub UpdateWatches()
        UpdateWatch(LeftHost, _leftWatch)
        UpdateWatch(RightHost, _rightWatch)
    End Sub

    Private Sub UpdateWatch(host As PanelHost, watch As FolderWatch)
        If host Is Nothing OrElse watch Is Nothing Then Return
        Dim folder = host.View.Folder
        watch.Watch(If(FolderWatch.ShouldWatch(folder, _panelOptions.Watch, _panelOptions.NeverWatched), folder, Nothing))
    End Sub

    ' One choice written by a settings page: saved, applied to both panels.
    Friend Sub SetPanelFlag(name As String, value As Boolean)
        _store.SharedPart.SetFlag(name, value)
        PanelChoiceChanged(name)
    End Sub

    Friend Sub SetPanelText(name As String, value As String)
        _store.SharedPart.SetString(name, value)
        PanelChoiceChanged(name)
    End Sub

    Friend Sub SetPanelNumber(name As String, value As Double)
        _store.SharedPart.SetNumber(name, value)
        PanelChoiceChanged(name)
    End Sub

    Friend Sub SetSelectionMasks(text As String)
        PanelOptions.WriteMasks(_store.SharedPart, text)
        SaveShared()
    End Sub

    ' Whether a place stands on the drive bar (FILEDO-0457).
    Friend Function DriveBarShows(setting As String) As Boolean
        Return _store.SharedPart.GetFlag(setting, True)
    End Function

    Private Sub PanelChoiceChanged(name As String)
        SaveShared()
        ApplyPanelOptions()
        Select Case name
            Case PanelOptions.HideEmptyDrivesSetting, PanelOptions.NetworkDrivesSetting,
                 PanelOptions.DriveBarPhoneSetting, PanelOptions.DriveBarDevicesSetting
                RefreshDrives()
            Case PanelOptions.QuickKeysSetting, PanelOptions.QuickMatchSetting
                EndTyping()
        End Select
    End Sub

    ' The settings page's copy of the hotlist, kept at once.
    Friend Sub SetHotlist(edited As Hotlist)
        Hotlist = edited
        SaveHotlist()
    End Sub

End Class
