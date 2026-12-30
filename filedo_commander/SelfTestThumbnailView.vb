Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Threading
Imports System.Windows.Media.Imaging

' Self-test for thumbnail grid panel view mode (FILEDO-0712, phase P04 of FILEDO-0384).
Friend Module SelfTestThumbnailView

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        Dim folder = Path.Combine(root, "thumbnail-view")
        Directory.CreateDirectory(folder)

        CheckEnumAndJsonRoundTrip()
        CheckSettingsRoundTripAndClamping(folder)
        CheckLocalizationFiveLanguages()
        CheckTileMetricsAndCaptions()
        CheckKeyboardMarkingSortAndFilter(folder)
        CheckProgressiveFillCacheReuseAndCancel(folder)
        CheckWorkerCountAndVisibleFirstAfterJump(folder)
        CheckAutoSwitchRuleAndRestore(folder)
        CheckWindowActionToggle(folder)
    End Sub

    Private Sub CheckEnumAndJsonRoundTrip()
        Dim state As New PanelState() With {.ViewMode = PanelViewMode.Thumbnails}
        state.Tabs.Add(New PanelTab("C:\photos"))
        Dim json = state.ToJson()
        Dim back = PanelState.FromJson(json, 50)
        Check("thumbview:state-roundtrip",
              json("view")?.GetValue(Of String)() = "thumbnails" AndAlso
              back.ViewMode = PanelViewMode.Thumbnails,
              json("view")?.ToString())
    End Sub

    Private Sub CheckSettingsRoundTripAndClamping(folder As String)
        Dim store As New SettingsStore(Path.Combine(folder, "settings"), "THUMB-PC")
        Dim defaults = PanelOptions.Read(store.SharedPart)
        Dim defaultsOk = defaults.ThumbnailTileSize = PanelOptions.DefaultThumbnailTileSize AndAlso
                         defaults.ThumbnailCaptionLines = PanelOptions.DefaultThumbnailCaptionLines AndAlso
                         Not defaults.ThumbnailAutoSwitchEnabled AndAlso
                         defaults.ThumbnailAutoSwitchThresholdPercent = PanelOptions.DefaultThumbnailAutoSwitchPercent

        store.SharedPart.SetNumber(PanelOptions.ThumbnailTileSizeSetting, 192)
        store.SharedPart.SetNumber(PanelOptions.ThumbnailCaptionLinesSetting, 3)
        store.SharedPart.SetFlag(PanelOptions.ThumbnailAutoSwitchSetting, True)
        store.SharedPart.SetNumber(PanelOptions.ThumbnailAutoSwitchThresholdSetting, 75)
        store.SharedPart.Save()

        Dim reopened As New SettingsStore(Path.Combine(folder, "settings"), "THUMB-PC")
        Dim custom = PanelOptions.Read(reopened.SharedPart)
        Dim customOk = custom.ThumbnailTileSize = 192 AndAlso
                       custom.ThumbnailCaptionLines = 3 AndAlso
                       custom.ThumbnailAutoSwitchEnabled AndAlso
                       custom.ThumbnailAutoSwitchThresholdPercent = 75

        store.SharedPart.SetNumber(PanelOptions.ThumbnailTileSizeSetting, 9999)
        store.SharedPart.SetNumber(PanelOptions.ThumbnailCaptionLinesSetting, 99)
        store.SharedPart.SetNumber(PanelOptions.ThumbnailAutoSwitchThresholdSetting, 0)
        Dim clamped = PanelOptions.Read(store.SharedPart)
        Dim clampedOk = clamped.ThumbnailTileSize = PanelOptions.MaxThumbnailTileSize AndAlso
                        clamped.ThumbnailCaptionLines = PanelOptions.MaxThumbnailCaptionLines AndAlso
                        clamped.ThumbnailAutoSwitchThresholdPercent = 1

        Check("thumbview:settings-roundtrip-clamp", defaultsOk AndAlso customOk AndAlso clampedOk)
    End Sub

    Private Sub CheckLocalizationFiveLanguages()
        Dim missing As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            Dim value = CommanderText.T("view.thumbnails", lang)
            If String.IsNullOrWhiteSpace(value) OrElse value = "view.thumbnails" Then
                missing.Add(lang)
            End If
        Next
        Check("thumbview:localized-5-langs", missing.Count = 0, String.Join(",", missing))
    End Sub

    Private Sub CheckTileMetricsAndCaptions()
        Dim m As New ThumbnailTileMetrics(120, 2, 16, 1.0)
        Dim cols = m.ColumnsFor(420)
        Dim r0 = m.TileRect(0, 0, 420, 1.0)
        Dim r1 = m.TileRect(1, 0, 420, 1.0)
        Dim rNextRow = m.TileRect(cols, 0, 420, 1.0)
        Dim hit0 = m.IndexAt(New Point(r0.X + 10, r0.Y + 10), 0, 420, 500, 10)
        Dim hitGap = m.IndexAt(New Point(2, 2), 0, 420, 500, 10)
        Dim item As New PanelItem("photo.jpg", 2048, New DateTime(2026, 6, 1, 12, 0, 0), False)
        Dim cap0 = ThumbnailPanelView.CaptionLinesFor(item, 0, "2,048", "2026-06-01")
        Dim cap1 = ThumbnailPanelView.CaptionLinesFor(item, 1, "2,048", "2026-06-01")
        Dim cap2 = ThumbnailPanelView.CaptionLinesFor(item, 2, "2,048", "2026-06-01")
        Dim cap3 = ThumbnailPanelView.CaptionLinesFor(item, 3, "2,048", "2026-06-01")

        Check("thumbview:metrics-and-captions",
              cols >= 2 AndAlso
              r1.X > r0.X AndAlso r1.Y = r0.Y AndAlso
              rNextRow.X = r0.X AndAlso rNextRow.Y > r0.Y AndAlso
              hit0 = 0 AndAlso hitGap = -1 AndAlso
              cap0.Count = 0 AndAlso cap1.Count = 1 AndAlso cap2.Count = 2 AndAlso cap3.Count = 3,
              "cols=" & cols & " hit0=" & hit0 & " hitGap=" & hitGap)
    End Sub

    Private Sub CheckKeyboardMarkingSortAndFilter(folder As String)
        Dim view As New PanelView(Function(role) ThemePalette.FallbackBrush(role), "en")
        Dim list = view.List
        list.ThumbnailTileSize = 96
        list.ThumbnailCaptionLines = 2
        list.ViewMode = PanelViewMode.Thumbnails
        list.Measure(New Size(460, 420))
        list.Arrange(New Rect(0, 0, 460, 420))

        Dim items As New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("b.jpg", 300, New DateTime(2026, 1, 2), False),
            New PanelItem("a.jpg", 100, New DateTime(2026, 1, 1), False),
            New PanelItem("c.png", 200, New DateTime(2026, 1, 3), False),
            New PanelItem("d.jpg", 400, New DateTime(2026, 1, 4), False),
            New PanelItem("note.txt", 50, New DateTime(2026, 1, 5), False)
        }
        view.Apply(New TimedReadResult(ReadOutcome.Shown, folder, New FolderReader.Result(folder, items, 0, TimeSpan.Zero)), Nothing)

        Dim cols = list.ThumbnailColumns
        list.HandleKey(Key.Right, ModifierKeys.None)
        Dim afterRight = list.CursorIndex
        list.HandleKey(Key.Down, ModifierKeys.None)
        Dim afterDown = list.CursorIndex
        list.HandleKey(Key.Up, ModifierKeys.None)
        Dim afterUp = list.CursorIndex
        list.HandleKey(Key.Left, ModifierKeys.None)
        Dim afterLeft = list.CursorIndex
        list.HandleKey(Key.End, ModifierKeys.None)
        Dim afterEnd = list.CursorIndex
        list.HandleKey(Key.Home, ModifierKeys.None)
        Dim afterHome = list.CursorIndex

        list.MoveCursor(1)
        list.HandleKey(Key.Insert, ModifierKeys.None)
        Dim markedAfterInsert = list.Items(1).Marked AndAlso list.CursorIndex = 2
        list.MoveCursor(1)
        list.HandleKey(Key.Space, ModifierKeys.None)
        Dim unmarkedAfterSpace = Not list.Items(1).Marked

        list.SortBy(PanelColumn.Size, False)
        Dim sortedFirst = list.Items(1).Name = "note.txt"

        view.NameFilter = "a."
        Dim filteredOk = list.Items.Count = 2 AndAlso list.Items(1).Name = "a.jpg"
        view.NameFilter = ""

        Check("thumbview:nav-mark-sort-filter",
              cols >= 2 AndAlso
              afterRight = 1 AndAlso
              afterDown = Math.Min(list.Items.Count - 1, 1 + cols) AndAlso
              afterUp = 1 AndAlso
              afterLeft = 0 AndAlso
              afterEnd = list.Items.Count - 1 AndAlso
              afterHome = 0 AndAlso
              markedAfterInsert AndAlso unmarkedAfterSpace AndAlso
              sortedFirst AndAlso filteredOk,
              "cols=" & cols & " sorted=" & sortedFirst & " filtered=" & filteredOk)
    End Sub

    Private Sub CheckProgressiveFillCacheReuseAndCancel(folder As String)
        Dim cacheDir = Path.Combine(folder, "cache")
        Dim picDir = Path.Combine(folder, "pics")
        Dim otherDir = Path.Combine(folder, "other")
        Directory.CreateDirectory(picDir)
        Directory.CreateDirectory(otherDir)

        Dim p1 = Path.Combine(picDir, "p1.png")
        Dim p2 = Path.Combine(picDir, "p2.png")
        WriteTestPng(p1, 160, 120, 11)
        WriteTestPng(p2, 120, 160, 22)

        Dim info1 = New FileInfo(p1)
        Dim info2 = New FileInfo(p2)
        Dim item1 As New PanelItem("p1.png", info1.Length, info1.LastWriteTime, False)
        Dim item2 As New PanelItem("p2.png", info2.Length, info2.LastWriteTime, False)
        Dim txtItem As New PanelItem("readme.txt", 10, DateTime.Now, False)

        Using cache As New ThumbnailCache(cacheDir, 10L * 1024L * 1024L)
            Using loader As New ThumbnailLoader(cache)
                Dim readyCount = 0
                AddHandler loader.ThumbnailReady, Sub(path, fromCache) Interlocked.Increment(readyCount)

                ' Non-picture item returns Nothing and never queues work.
                Dim txtRes = loader.Request(picDir, txtItem, 96)
                ' First request returns Nothing immediately (non-blocking).
                Dim sw = Stopwatch.StartNew()
                Dim r1 = loader.Request(picDir, item1, 96)
                Dim r2 = loader.Request(picDir, item2, 96)
                sw.Stop()

                Dim deadline = DateTime.UtcNow.AddSeconds(5)
                While Volatile.Read(readyCount) < 2 AndAlso DateTime.UtcNow < deadline
                    Thread.Sleep(10)
                End While

                Dim r1Loaded = loader.Request(picDir, item1, 96)
                Dim r2Loaded = loader.Request(picDir, item2, 96)
                Check("thumbview:progressive-nonblocking-fill",
                      txtRes Is Nothing AndAlso
                      r1 Is Nothing AndAlso r2 Is Nothing AndAlso
                      sw.ElapsedMilliseconds < 200 AndAlso
                      Volatile.Read(readyCount) = 2 AndAlso
                      r1Loaded IsNot Nothing AndAlso r2Loaded IsNot Nothing,
                      "ready=" & readyCount & " elapsed=" & sw.ElapsedMilliseconds & "ms")
            End Using

            ' Second visit with a fresh loader hits the persisted disk cache (FromCache = True).
            Using secondLoader As New ThumbnailLoader(cache)
                Dim ready2 = 0
                AddHandler secondLoader.ThumbnailReady, Sub(path, fromCache) Interlocked.Increment(ready2)
                Dim missMem = secondLoader.Request(picDir, item1, 96)
                Dim deadline = DateTime.UtcNow.AddSeconds(5)
                While Volatile.Read(ready2) < 1 AndAlso DateTime.UtcNow < deadline
                    Thread.Sleep(10)
                End While
                Dim hitMem = secondLoader.Request(picDir, item1, 96)
                Check("thumbview:cache-reuse-second-visit",
                      missMem Is Nothing AndAlso hitMem IsNot Nothing AndAlso secondLoader.CacheHitCount = 1,
                      "cacheHits=" & secondLoader.CacheHitCount)
            End Using

            ' CancelPending / BeginFolder stops queued loads cleanly.
            Using cancelLoader As New ThumbnailLoader(cache)
                For i = 1 To 6
                    Dim fp = Path.Combine(otherDir, "c" & i.ToString() & ".png")
                    WriteTestPng(fp, 240, 240, 100 + i)
                    Dim fi = New FileInfo(fp)
                    cancelLoader.Request(otherDir, New PanelItem("c" & i.ToString() & ".png", fi.Length, fi.LastWriteTime, False), 128)
                Next
                cancelLoader.BeginFolder(picDir)
                Check("thumbview:cancel-on-folder-change", cancelLoader.InFlightCount = 0)
            End Using
        End Using
    End Sub

    Private Sub CheckWorkerCountAndVisibleFirstAfterJump(folder As String)
        Dim cacheDir = Path.Combine(folder, "jump-cache")
        Dim picDir = Path.Combine(folder, "jump-500")
        Directory.CreateDirectory(picDir)

        Dim expectedWorkers = Math.Max(2, Math.Min(8, Environment.ProcessorCount \ 2))
        Using cache As New ThumbnailCache(cacheDir, 64L * 1024L * 1024L)
            cache.IndexSaveDelayMs = 60000
            Using defaultLoader As New ThumbnailLoader(cache)
                Check("thumbview:worker-count-by-cores",
                      ThumbnailLoader.DefaultWorkerCount() = expectedWorkers AndAlso
                      defaultLoader.MaxWorkerCount = expectedWorkers,
                      "actual=" & defaultLoader.MaxWorkerCount & " expected=" & expectedWorkers)
            End Using

            Dim seedPath = Path.Combine(picDir, "p000.png")
            WriteTestPng(seedPath, 16, 16, 901)
            Dim items As New List(Of PanelItem)(500)
            Dim seedInfo = New FileInfo(seedPath)
            items.Add(New PanelItem("p000.png", seedInfo.Length, seedInfo.LastWriteTime, False))
            For i = 1 To 499
                Dim name = "p" & i.ToString("D3") & ".png"
                Dim fp = Path.Combine(picDir, name)
                File.Copy(seedPath, fp, True)
                Dim fi = New FileInfo(fp)
                items.Add(New PanelItem(name, fi.Length, fi.LastWriteTime, False))
            Next

            Dim visible = items.Skip(480).Take(20).ToList()
            Dim visiblePaths As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
            For Each it In visible
                visiblePaths.Add(Path.Combine(picDir, it.Name))
            Next

            Using loader As New ThumbnailLoader(cache, maxWorkers:=1)
                Dim readyGate As New Object()
                Dim visibleReady As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
                Dim offScreenAfterJump = 0
                Dim afterJump = 0
                AddHandler loader.ThumbnailReady,
                    Sub(fullPath, fromCache)
                        If Volatile.Read(afterJump) = 0 Then Return
                        SyncLock readyGate
                            If visiblePaths.Contains(fullPath) Then
                                visibleReady.Add(fullPath)
                            Else
                                offScreenAfterJump += 1
                            End If
                        End SyncLock
                    End Sub

                ' Queue 480 scrolled-past items, then immediately jump to the last 20 visible tiles.
                For i = 0 To 479
                    loader.Request(picDir, items(i), 64)
                Next
                loader.SetVisible(picDir, visible, 64)
                Volatile.Write(afterJump, 1)

                Dim deadline = DateTime.UtcNow.AddSeconds(10)
                While DateTime.UtcNow < deadline
                    Dim done As Integer
                    SyncLock readyGate
                        done = visibleReady.Count
                    End SyncLock
                    If done >= 20 Then Exit While
                    Thread.Sleep(5)
                End While

                Dim allLoaded = visible.All(Function(it) loader.Request(picDir, it, 64) IsNot Nothing)
                Dim visCount As Integer
                Dim badCount As Integer
                SyncLock readyGate
                    visCount = visibleReady.Count
                    badCount = offScreenAfterJump
                End SyncLock
                Check("thumbview:visible-first-after-jump-500",
                      allLoaded AndAlso visCount = 20 AndAlso badCount = 0 AndAlso loader.DroppedCount >= 400,
                      String.Format("allLoaded={0} vis={1} offScreenAfter={2} dropped={3}", allLoaded, visCount, badCount, loader.DroppedCount))
            End Using
        End Using
    End Sub

    Private Sub CheckAutoSwitchRuleAndRestore(folder As String)
        Dim photos As New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("sub", 0, DateTime.Now, True),
            New PanelItem("1.jpg", 100, DateTime.Now, False),
            New PanelItem("2.png", 100, DateTime.Now, False),
            New PanelItem("3.webp", 100, DateTime.Now, False),
            New PanelItem("notes.txt", 100, DateTime.Now, False)
        }
        Dim docs As New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("a.txt", 100, DateTime.Now, False),
            New PanelItem("b.doc", 100, DateTime.Now, False),
            New PanelItem("c.pdf", 100, DateTime.Now, False),
            New PanelItem("one.jpg", 100, DateTime.Now, False)
        }
        Dim foldersOnly As New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("sub1", 0, DateTime.Now, True)
        }

        Dim ruleOk = ThumbnailPanelView.ShouldAutoSwitch(photos, True, 60) AndAlso
                     Not ThumbnailPanelView.ShouldAutoSwitch(photos, False, 60) AndAlso
                     Not ThumbnailPanelView.ShouldAutoSwitch(photos, True, 80) AndAlso
                     Not ThumbnailPanelView.ShouldAutoSwitch(docs, True, 60) AndAlso
                     Not ThumbnailPanelView.ShouldAutoSwitch(foldersOnly, True, 1)

        Dim view As New PanelView(Function(role) ThemePalette.FallbackBrush(role), "en")
        view.SetUserViewMode(PanelViewMode.Full)
        view.ThumbnailAutoSwitchEnabled = True
        view.ThumbnailAutoSwitchThresholdPercent = 60

        view.Apply(New TimedReadResult(ReadOutcome.Shown, Path.Combine(folder, "p"), New FolderReader.Result(Path.Combine(folder, "p"), photos, 0, TimeSpan.Zero)), Nothing)
        Dim switchedOn = view.List.ViewMode = PanelViewMode.Thumbnails AndAlso view.AutoSwitchedToThumbnails

        view.Apply(New TimedReadResult(ReadOutcome.Shown, Path.Combine(folder, "d"), New FolderReader.Result(Path.Combine(folder, "d"), docs, 0, TimeSpan.Zero)), Nothing)
        Dim restoredOff = view.List.ViewMode = PanelViewMode.Full AndAlso Not view.AutoSwitchedToThumbnails

        Check("thumbview:auto-switch-and-restore", ruleOk AndAlso switchedOn AndAlso restoredOff,
              "rule=" & ruleOk & " on=" & switchedOn & " off=" & restoredOff)
    End Sub

    Private Sub CheckWindowActionToggle(folder As String)
        Dim store As New SettingsStore(Path.Combine(folder, "win"), "THUMB-PC")
        Dim win As New CommanderWindow(store)
        Try
            Dim act = win.Actions.Find("view.thumbnails")
            Dim attached = act IsNot Nothing AndAlso act.Handler IsNot Nothing
            Dim before = win.ActiveHost.View.List.ViewMode
            act.Handler.Invoke(win.CurrentContext())
            Dim afterOn = win.ActiveHost.View.List.ViewMode
            act.Handler.Invoke(win.CurrentContext())
            Dim afterOff = win.ActiveHost.View.List.ViewMode
            Check("thumbview:action-handler-toggles",
                  attached AndAlso before = PanelViewMode.Full AndAlso
                  afterOn = PanelViewMode.Thumbnails AndAlso
                  afterOff = PanelViewMode.Full)
        Finally
            win.Close()
        End Try
    End Sub

    Private Sub WriteTestPng(filePath As String, width As Integer, height As Integer, seed As Integer)
        Dim stride = width * 4
        Dim pixels(height * stride - 1) As Byte
        Dim state As ULong = (CULng(Math.Abs(seed)) * 1664525UL + 1013904223UL) And &HFFFFFFFFUL
        For i = 0 To pixels.Length - 1 Step 4
            state = (state * 1664525UL + 1013904223UL) And &HFFFFFFFFUL
            pixels(i) = CByte(state And &HFFUL)
            pixels(i + 1) = CByte((state >> 8) And &HFFUL)
            pixels(i + 2) = CByte((state >> 16) And &HFFUL)
            pixels(i + 3) = 255
        Next
        Dim bmp = BitmapSource.Create(width, height, 96, 96, PixelFormats.Bgra32, Nothing, pixels, stride)
        Dim encoder As New PngBitmapEncoder()
        encoder.Frames.Add(BitmapFrame.Create(bmp))
        Using fs As New FileStream(filePath, FileMode.Create, FileAccess.Write, FileShare.None)
            encoder.Save(fs)
        End Using
    End Sub

End Module
