Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Threading
Imports System.Threading.Tasks

' The self-test rows of FILEDO-0401 (run from SelfTest.Run): the drive bar data and a drive that does
' not answer, tabs and hotlist round-trips, the folder history, the bottom-line counts, the time-out of
' a share that does not answer (simulated), the in-panel messages, the saved panel state and window
' slots, the brief view, hidden files, shell icons and the Explorer menu being built for a file and a
' folder. No window is shown, no registry value is written.
Friend Module SelfTestPanels

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Public Sub Run(scratch As String)
        CheckPanelTexts()
        CheckImagePreview(scratch)
        CheckDrives()
        CheckTabs()
        CheckWorkspaces()
        CheckHotlist()
        CheckHistory()
        CheckCounts()
        CheckTimedRead(scratch)
        CheckSavedPanels(scratch)
        CheckBriefAndWidths()
        CheckUiaScrollRanges()
        CheckRereadKeepsMarks()
        CheckIconsAndMenu(scratch)
        CheckPanelWindow(scratch)
        CheckRegressionPanelRows(scratch)
    End Sub

    Private Sub CheckImagePreview(scratch As String)
        Dim store As New SettingsStore(Path.Combine(scratch, "image-preview-settings"), "SELFTEST-PC")
        Dim fresh = PanelOptions.Read(store.SharedPart)
        Check("panel-image-preview:default-on", fresh.ImagePreview)
        store.SharedPart.SetFlag(PanelOptions.ImagePreviewSetting, False)
        store.SharedPart.Save()
        Dim reopenedOff As New SettingsStore(store.Folder, "SELFTEST-PC")
        Check("panel-image-preview:persist-off", Not PanelOptions.Read(reopenedOff.SharedPart).ImagePreview)
        reopenedOff.SharedPart.SetFlag(PanelOptions.ImagePreviewSetting, True)
        reopenedOff.SharedPart.Save()
        Dim reopenedOn As New SettingsStore(store.Folder, "SELFTEST-PC")
        Check("panel-image-preview:persist-on", PanelOptions.Read(reopenedOn.SharedPart).ImagePreview)

        Check("panel-image-preview:fit-landscape", ImageThumbnailPreview.FitSize(640, 480) = New Size(320, 240))
        Check("panel-image-preview:fit-wide-landscape", ImageThumbnailPreview.FitSize(1000, 200) = New Size(320, 64))
        Check("panel-image-preview:fit-portrait", ImageThumbnailPreview.FitSize(240, 480) = New Size(120, 240))
        Check("panel-image-preview:fit-tall-portrait", ImageThumbnailPreview.FitSize(200, 1000) = New Size(48, 240))
        Check("panel-image-preview:small-kept", ImageThumbnailPreview.FitSize(80, 60) = New Size(80, 60))
        Check("panel-image-preview:invalid-size", ImageThumbnailPreview.FitSize(0, 60) = New Size(0, 0) AndAlso ImageThumbnailPreview.FitSize(60, -1) = New Size(0, 0))

        Dim work As New Rect(0, 0, 1000, 600)
        Check("panel-image-preview:place-beside", ImageThumbnailPreview.ClampPlacement(New Point(100, 100), New Size(80, 60), work, 1.0, 1.0) = New Point(116, 116))
        Dim clamped = ImageThumbnailPreview.ClampPlacement(New Point(990, 590), New Size(320, 240), work, 1.0, 1.0)
        Check("panel-image-preview:place-clamped", clamped = New Point(1000 - 320 - ImageThumbnailPreview.ChromeDip, 600 - 240 - ImageThumbnailPreview.ChromeDip))
        Dim scaled = ImageThumbnailPreview.ClampPlacement(New Point(300, 150), New Size(80, 60), work, 1.5, 1.5)
        Check("panel-image-preview:place-dpi-scaled", scaled = New Point(216, 116))
        Dim tinyWork As New Rect(10, 20, 100, 80)
        Check("panel-image-preview:place-tiny-workarea", ImageThumbnailPreview.ClampPlacement(New Point(90, 90), New Size(320, 240), tinyWork, 1.0, 1.0) = New Point(10, 20))

        Check("panel-image-preview:decode-max-edge",
              ImageThumbnailPreview.DecodeMaxEdge(New DpiScale(1.0, 1.0)) = 320 AndAlso
              ImageThumbnailPreview.DecodeMaxEdge(New DpiScale(1.5, 1.5)) = 480 AndAlso
              ImageThumbnailPreview.DecodeMaxEdge(New DpiScale(2.0, 2.0)) = 640 AndAlso
              ImageThumbnailPreview.DecodeMaxEdge(New DpiScale(5.0, 5.0)) = 1280)

        Check("panel-image-preview:eligibility",
              ThumbnailPanelView.IsPictureItem(New PanelItem("a.png", 10, DateTime.Now, False)) AndAlso
              ThumbnailPanelView.IsPictureItem(New PanelItem("b.JPG", 10, DateTime.Now, False)) AndAlso
              Not ThumbnailPanelView.IsPictureItem(New PanelItem("note.txt", 10, DateTime.Now, False)) AndAlso
              Not ThumbnailPanelView.IsPictureItem(New PanelItem("pics", 0, DateTime.Now, True)) AndAlso
              Not ThumbnailPanelView.IsPictureItem(PanelItem.Parent()))

        Dim dir = Path.Combine(scratch, "image-preview-files")
        Directory.CreateDirectory(dir)
        Dim landPath = Path.Combine(dir, "land.png")
        Dim portPath = Path.Combine(dir, "port.png")
        Dim smallPath = Path.Combine(dir, "small.png")
        Dim badPath = Path.Combine(dir, "corrupt.jpg")
        WriteSolidPng(landPath, 640, 480)
        WriteSolidPng(portPath, 240, 480)
        WriteSolidPng(smallPath, 80, 60)
        File.WriteAllBytes(badPath, New Byte() {1, 2, 3, 4, 5, 6})
        Dim landPic = ThumbnailCache.DecodeNonLocking(landPath, 320)
        Dim portPic = ThumbnailCache.DecodeNonLocking(portPath, 320)
        Dim smallPic = ThumbnailCache.DecodeNonLocking(smallPath, 320)
        Dim badPic = ThumbnailCache.DecodeNonLocking(badPath, 320)
        Check("panel-image-preview:decode-landscape-fit", landPic IsNot Nothing AndAlso ImageThumbnailPreview.FitSize(landPic.PixelWidth, landPic.PixelHeight) = New Size(320, 240))
        Check("panel-image-preview:decode-portrait-fit", portPic IsNot Nothing AndAlso ImageThumbnailPreview.FitSize(portPic.PixelWidth, portPic.PixelHeight) = New Size(120, 240))
        Check("panel-image-preview:decode-small-not-upscaled", smallPic IsNot Nothing AndAlso smallPic.PixelWidth = 80 AndAlso smallPic.PixelHeight = 60 AndAlso ImageThumbnailPreview.FitSize(smallPic.PixelWidth, smallPic.PixelHeight) = New Size(80, 60))
        Check("panel-image-preview:decode-corrupt-null", badPic Is Nothing)
    End Sub

    Private Sub WriteSolidPng(path As String, width As Integer, height As Integer)
        Dim stride = width * 4
        Dim pixels(stride * height - 1) As Byte
        Dim bmp = BitmapSource.Create(width, height, 96, 96, PixelFormats.Bgra32, Nothing, pixels, stride)
        Dim encoder As New PngBitmapEncoder()
        encoder.Frames.Add(BitmapFrame.Create(bmp))
        Using fs = File.Create(path)
            encoder.Save(fs)
        End Using
    End Sub

    Private Sub CheckPanelTexts()
        Dim bad As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            Try
                Dim t = PanelCounts.Tally(New List(Of PanelItem)()).Text(lang, CultureInfo.GetCultureInfo(lang))
                Dim entry As New DriveEntry("C:\", DriveType.Fixed) With {.Ready = True, .FreeBytes = 1, .TotalBytes = 2}
                Dim d = entry.Describe(lang, CultureInfo.InvariantCulture)
                Dim size As New SelectionSize() With {.Unreadable = 1}
                Dim s = size.Text(lang, CultureInfo.InvariantCulture)
                Dim w = String.Format(CommanderText.T("msg.waiting", lang), "x") & String.Format(CommanderText.T("msg.noanswer", lang), "x")
            Catch ex As FormatException
                bad.Add(lang & ": " & ex.Message)
            End Try
        Next
        Check("panel-texts:formats-in-five-languages", bad.Count = 0, String.Join("; ", bad))
    End Sub

    Private Sub CheckDrives()
        Dim systemRoot = Path.GetPathRoot(Environment.SystemDirectory)
        Dim drives = DriveProbe.List(False)
        Dim sys = drives.FirstOrDefault(Function(d) String.Equals(d.Root, systemRoot, StringComparison.OrdinalIgnoreCase))
        Check("drivebar:system-drive", sys IsNot Nothing AndAlso sys.Ready AndAlso sys.Kind = DriveType.Fixed AndAlso
                                       sys.TotalBytes > 0 AndAlso sys.FreeBytes >= 0 AndAlso sys.FreeBytes <= sys.TotalBytes,
              If(sys Is Nothing, "no " & systemRoot, sys.Describe("en", CultureInfo.InvariantCulture)))
        Check("drivebar:letter-order", drives.Select(Function(d) d.Root).SequenceEqual(drives.Select(Function(d) d.Root).OrderBy(Function(r) r, StringComparer.OrdinalIgnoreCase)))
        If sys IsNot Nothing Then
            Dim text = sys.Describe("en", CultureInfo.InvariantCulture)
            Check("drivebar:describe", text.StartsWith(sys.Letter, StringComparison.Ordinal) AndAlso text.Contains("local disk") AndAlso text.Contains(" free of "), text)
        End If

        ' A drive that does not answer (a sleeping NAS): the list comes back in time, the drive marked.
        Dim savedWait = DriveProbe.DriveWait
        DriveProbe.DriveWait = TimeSpan.FromMilliseconds(200)
        DriveProbe.QueryForTest = Function(e)
                                      Thread.Sleep(3000)
                                      Return True
                                  End Function
        Dim watch = Stopwatch.StartNew()
        Dim slow = DriveProbe.List(False)
        watch.Stop()
        DriveProbe.QueryForTest = Nothing
        DriveProbe.DriveWait = savedWait
        Check("drivebar:no-answer-does-not-wait", watch.ElapsedMilliseconds < 1500 AndAlso slow.Count > 0 AndAlso slow.All(Function(d) Not d.Ready),
              watch.ElapsedMilliseconds & " ms, " & slow.Count & " drives")
        Check("drivebar:no-answer-text", New DriveEntry("Z:\", DriveType.Network).Describe("en", CultureInfo.InvariantCulture) = "Z:  network drive - not answering")
        Check("drivebar:root-of", DriveProbe.RootOf("C:\a\b") = "C:\" AndAlso DriveProbe.RootOf("\\nas\photo\2026") = "\\nas\photo\")
    End Sub

    Private Sub CheckTabs()
        Dim s As New PanelState()
        s.Navigate("C:\one")
        Check("tabs:first-navigate-opens-tab", s.Tabs.Count = 1 AndAlso s.Current.Folder = "C:\one")
        s.Navigate("C:\two")
        Check("tabs:navigate-follows-active", s.Tabs.Count = 1 AndAlso s.Current.Folder = "C:\two")
        s.Current.Locked = True
        Dim opened = s.Navigate("C:\three")
        Check("tabs:locked-opens-new-tab", opened AndAlso s.Tabs.Count = 2 AndAlso s.Tabs(0).Folder = "C:\two" AndAlso
                                           s.ActiveTab = 1 AndAlso s.Current.Folder = "C:\three")
        s.NewTab("D:\")
        Check("tabs:new-tab-after-active", s.Tabs.Count = 3 AndAlso s.ActiveTab = 2 AndAlso s.Current.Folder = "D:\")
        Check("tabs:caption", s.Current.Caption() = "D:" AndAlso New PanelTab("C:\" & New String("x"c, 40)).Caption().Length = PanelTab.MaxCaption)
        Dim json = s.ToJson()
        Dim back = PanelState.FromJson(Text.Json.Nodes.JsonNode.Parse(json.ToJsonString()), 200)
        Check("tabs:roundtrip", back.Tabs.Count = 3 AndAlso back.Tabs(0).Locked AndAlso Not back.Tabs(1).Locked AndAlso
                                back.ActiveTab = 2 AndAlso back.Tabs(1).Folder = "C:\three", json.ToJsonString())
        Check("tabs:close", s.CloseTab(2) AndAlso s.Tabs.Count = 2 AndAlso s.ActiveTab = 1)
        s.CloseTab(0)
        Check("tabs:last-never-closes", Not s.CloseTab(0) AndAlso s.Tabs.Count = 1)
    End Sub

    ' FILEDO-1072: named workspaces - the stored form and the Total Commander tab file.
    Private Sub CheckWorkspaces()
        Dim left As New PanelState() With {.ViewMode = PanelViewMode.Brief}
        left.NewTab("C:\one")
        left.NewTab("C:\two")
        Dim right As New PanelState()
        right.NewTab("D:\")
        Dim list As New WorkspaceList()
        list.Put(Workspace.Capture("Cleanup", left, right, True))
        list.Put(Workspace.Capture("cleanup", left, right, False))
        Dim back = WorkspaceList.FromJson(list.ToJson())
        Dim side = If(back.Items.Count = 1, PanelState.FromJson(back.Items(0).Left, 5), New PanelState())
        Check("workspaces:roundtrip", back.Items.Count = 1 AndAlso side.Tabs.Count = 2 AndAlso side.ActiveTab = 1 AndAlso
                                      Not Workspace.HasView(back.Items(0).Left))
        Dim problem As String = Nothing
        Dim ini = TcIni.Parse("[activetabs]" & vbLf & "0_path=C:\a\*.*" & vbLf & "1_path=C:\b\" & vbLf & "activetab=1" & vbLf &
                              "[inactivetabs]" & vbLf & "0_path=D:\", "x.tab", problem)
        Dim read = WorkspaceList.FromTcTabs(ini, "tc")
        Dim tcLeft = If(read Is Nothing, New PanelState(), PanelState.FromJson(read.Left, 5))
        Check("workspaces:tc-tabs", tcLeft.Tabs.Count = 2 AndAlso tcLeft.ActiveTab = 1 AndAlso
                                    PanelState.FromJson(read.Right, 5).Tabs.Count = 1)
    End Sub

    Private Function SampleHotlist() As Hotlist
        Dim h As New Hotlist()
        h.Lines.Add(New HotlistLine() With {.Title = "Downloads", .Folder = "%USERPROFILE%\Downloads", .KeyLetter = "d"})
        h.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.Separator})
        h.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.SubMenu, .Title = "NAS", .KeyLetter = "N"})
        h.Lines.Add(New HotlistLine() With {.Title = "photo", .Folder = "\\nas\photo", .Level = 1, .KeyLetter = "p"})
        h.Lines.Add(New HotlistLine() With {.Title = "to_load", .Folder = "\\nas\torrent\to load", .Level = 1})
        h.Lines.Add(New HotlistLine() With {.Title = "dev", .Folder = "P:\", .Level = 0})
        Return h
    End Function

    Private Function Shape(h As Hotlist) As String
        Return String.Join("|", h.Lines.Select(Function(l) CInt(l.Kind) & ":" & l.Level & ":" & l.Title & ":" & l.Folder & ":" & l.KeyLetter))
    End Function

    Private Sub CheckHotlist()
        Dim h = SampleHotlist()
        Dim json = h.ToJson().ToJsonString()
        Dim back = Hotlist.FromJson(Text.Json.Nodes.JsonNode.Parse(json))
        Check("hotlist:roundtrip", Shape(back) = Shape(h), json)
        Check("hotlist:tree-on-disk", json.Contains("""items""") AndAlso json.Contains("""separator"":true") AndAlso json.Contains("""key"":""D"""), json)
        Check("hotlist:expands-names", back.Lines(0).ExpandedFolder() = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), "Downloads"))
        Check("hotlist:menu-header", Hotlist.MenuHeader(back.Lines(0)) = "_D   Downloads" AndAlso Hotlist.MenuHeader(back.Lines(4)) = "to__load")

        ' Levels that make no sense are pulled back: no sub-menu above -> top level.
        Dim odd As New Hotlist()
        odd.Lines.Add(New HotlistLine() With {.Title = "a", .Folder = "C:\a", .Level = 3})
        odd.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.SubMenu, .Title = "s"})
        odd.Lines.Add(New HotlistLine() With {.Title = "b", .Folder = "C:\b", .Level = 5})
        odd.Normalize()
        Check("hotlist:normalize-levels", odd.Lines(0).Level = 0 AndAlso odd.Lines(2).Level = 1)

        Dim before = h.Lines.Count
        h.AddFolder("P:\")
        h.AddFolder("C:\Work\Camera")
        Check("hotlist:add-current-folder", h.Lines.Count = before + 1 AndAlso h.Lines.Last().Title = "Camera" AndAlso h.Lines.Last().Level = 0)

        ' The editor's line moves.
        Dim editor As New HotlistEditor(SampleHotlist(), "C:\Here", "en", Function(r) ThemePalette.FallbackBrush(r))
        editor.SelectLine(2)
        editor.MoveSelected(-1)
        Check("hotlist-editor:move-submenu-with-lines", editor.Result.Lines(1).Title = "NAS" AndAlso editor.Result.Lines(2).Title = "photo" AndAlso
                                                        editor.Result.Lines(4).Kind = HotlistKind.Separator, Shape(editor.Result))
        editor.SelectLine(5)
        editor.ShiftSelected(1)
        Check("hotlist-editor:into-submenu-needs-one-above", editor.Result.Lines(5).Level = 0, Shape(editor.Result))
        editor.SelectLine(0)
        editor.Insert(New HotlistLine() With {.Kind = HotlistKind.Entry, .Title = "Here", .Folder = "C:\Here"})
        Check("hotlist-editor:insert-after", editor.Result.Lines(1).Title = "Here" AndAlso editor.Result.Lines.Count = 7)
        editor.SelectLine(2)
        editor.RemoveSelected()
        Check("hotlist-editor:remove-submenu-with-lines", editor.Result.Lines.Count = 4 AndAlso Not editor.Result.Lines.Any(Function(l) l.Title = "photo"), Shape(editor.Result))
        editor.Close()
    End Sub

    Private Sub CheckHistory()
        Dim h As New FolderHistory() With {.Kept = 5}
        For Each f In {"C:\1", "C:\2", "C:\3", "c:\1"}
            h.Add(f)
        Next
        Check("history:newest-first-once", String.Join("|", h.Items) = "c:\1|C:\3|C:\2", String.Join("|", h.Items))
        For i = 4 To 9
            h.Add("C:\" & i.ToString(CultureInfo.InvariantCulture))
        Next
        Check("history:kept-limit", h.Items.Count = 5 AndAlso h.Items(0) = "C:\9")
        Check("history:shown", h.Shown(3).Count = 3)
        Dim back As New FolderHistory()
        back.Load(h.ToJson())
        Check("history:roundtrip", String.Join("|", back.Items) = String.Join("|", h.Items))
    End Sub

    Private Sub CheckCounts()
        Dim items = New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("a", 0, DateTime.Now, True),
            New PanelItem("b", 0, DateTime.Now, True),
            New PanelItem("x.txt", 1000, DateTime.Now, False),
            New PanelItem("y.bin", 20480, DateTime.Now, False),
            New PanelItem("z.doc", 5, DateTime.Now, False)
        }
        items(1).Marked = True
        items(4).Marked = True
        Dim c = PanelCounts.Tally(items)
        Check("counts:tally", c.TotalFiles = 3 AndAlso c.MarkedFiles = 1 AndAlso c.TotalFolders = 2 AndAlso c.MarkedFolders = 1 AndAlso
                              c.TotalBytes = 21485 AndAlso c.MarkedBytes = 20480)
        Dim text = c.Text("en", CultureInfo.InvariantCulture)
        Check("counts:bottom-line", text = "20.0 KB of 21.0 KB in 1 of 3 files, 1 of 2 folders", text)
        Check("counts:size-as-fits", PanelCounts.SizeText(500, CultureInfo.InvariantCulture) = "500 B" AndAlso
                                     PanelCounts.SizeText(5L * 1024 * 1024 * 1024, CultureInfo.InvariantCulture) = "5.0 GB")
        ' FILEDO-0796: per-locale size units across all 5 Commander UI languages.
        Dim ru = CultureInfo.GetCultureInfo("ru")
        Dim uk = CultureInfo.GetCultureInfo("uk")
        Dim de = CultureInfo.GetCultureInfo("de")
        Dim fr = CultureInfo.GetCultureInfo("fr")
        Dim en = CultureInfo.GetCultureInfo("en")
        Check("counts:size-units-locales",
              PanelCounts.SizeText(500, ru) = "500 Б" AndAlso
              PanelCounts.SizeText(5L * 1024 * 1024 * 1024, ru) = "5,0 ГБ" AndAlso
              PanelCounts.SizeText(500, uk) = "500 Б" AndAlso
              PanelCounts.SizeText(5L * 1024 * 1024, uk) = "5,0 МБ" AndAlso
              PanelCounts.SizeText(500, en) = "500 B" AndAlso
              PanelCounts.SizeText(5L * 1024 * 1024, en) = "5.0 MB" AndAlso
              PanelCounts.SizeText(500, de) = "500 B" AndAlso
              PanelCounts.SizeText(5L * 1024 * 1024 * 1024, de) = "5,0 GB" AndAlso
              PanelCounts.SizeText(500, fr) = "500 o" AndAlso
              PanelCounts.SizeText(5L * 1024 * 1024, fr) = "5,0 Mo" AndAlso
              String.Join("|", PanelCounts.SizeUnits(ru)) = " Б| КБ| МБ| ГБ| ТБ" AndAlso
              String.Join("|", PanelCounts.SizeUnits(fr)) = " o| Ko| Mo| Go| To" AndAlso
              String.Join("|", PanelCounts.SizeUnits(en)) = " B| KB| MB| GB| TB")
        ' FILEDO-0831: singular/plural nouns in en, de, fr; ru and uk keep neutral count wording.
        Dim singleFile = PanelCounts.Tally(New List(Of PanelItem) From {New PanelItem("old_log.txt", 21, DateTime.Now, False)})
        Dim singleBoth = PanelCounts.Tally(New List(Of PanelItem) From {
            New PanelItem("sub", 0, DateTime.Now, True) With {.Marked = True},
            New PanelItem("old_log.txt", 21, DateTime.Now, False) With {.Marked = True}
        })
        Dim singleFolder = PanelCounts.Tally(New List(Of PanelItem) From {New PanelItem("sub", 0, DateTime.Now, True)})
        Dim twoBoth = PanelCounts.Tally(New List(Of PanelItem) From {
            New PanelItem("a", 0, DateTime.Now, True),
            New PanelItem("b", 0, DateTime.Now, True),
            New PanelItem("x.txt", 21, DateTime.Now, False),
            New PanelItem("y.txt", 21, DateTime.Now, False)
        })
        Check("counts:singular-plural",
              singleFile.Text("en", en) = "0 B of 21 B in 0 of 1 file, 0 of 0 folders" AndAlso
              singleBoth.Text("en", en) = "21 B of 21 B in 1 of 1 file, 1 of 1 folder" AndAlso
              singleFolder.Text("en", en) = "0 B of 0 B in 0 of 0 files, 0 of 1 folder" AndAlso
              twoBoth.Text("en", en) = "0 B of 42 B in 0 of 2 files, 0 of 2 folders" AndAlso
              singleFile.Text("de", de) = "0 B von 21 B in 0 von 1 Datei, 0 von 0 Ordnern" AndAlso
              singleBoth.Text("de", de) = "21 B von 21 B in 1 von 1 Datei, 1 von 1 Ordner" AndAlso
              singleBoth.Text("fr", fr) = "21 o sur 21 o dans 1 sur 1 fichier, 1 sur 1 dossier" AndAlso
              twoBoth.Text("fr", fr) = "0 o sur 42 o dans 0 sur 2 fichiers, 0 sur 2 dossiers" AndAlso
              singleBoth.Text("ru", ru) = "21 Б из 21 Б, файлов: 1 из 1, папок: 1 из 1" AndAlso
              singleBoth.Text("uk", uk) = "21 Б з 21 Б, файлів: 1 з 1, тек: 1 з 1",
              singleFile.Text("en", en) & " | " & singleBoth.Text("de", de) & " | " & singleBoth.Text("fr", fr))
        ' FILEDO-0796: plural forms for run.items.* and strip.items.* (1/2/4/5/11/12/14/21/111).
        Dim fmtItems = Function(prefix As String, count As Integer, lang As String) As String
                           Return String.Format(CultureInfo.InvariantCulture, CommanderText.T(prefix & "." & CommanderText.PluralForm(count, lang), lang), count)
                       End Function
        Dim ruOk = fmtItems("run.items", 1, "ru") = "1 объект" AndAlso
                   fmtItems("run.items", 2, "ru") = "2 объекта" AndAlso
                   fmtItems("run.items", 4, "ru") = "4 объекта" AndAlso
                   fmtItems("run.items", 5, "ru") = "5 объектов" AndAlso
                   fmtItems("run.items", 11, "ru") = "11 объектов" AndAlso
                   fmtItems("run.items", 12, "ru") = "12 объектов" AndAlso
                   fmtItems("run.items", 14, "ru") = "14 объектов" AndAlso
                   fmtItems("run.items", 21, "ru") = "21 объект" AndAlso
                   fmtItems("run.items", 111, "ru") = "111 объектов" AndAlso
                   fmtItems("strip.items", 1, "ru") = "1 объект" AndAlso
                   fmtItems("strip.items", 3, "ru") = "3 объекта" AndAlso
                   fmtItems("strip.items", 11, "ru") = "11 объектов" AndAlso
                   fmtItems("strip.items", 21, "ru") = "21 объект"
        Dim ukOk = fmtItems("run.items", 1, "uk") = "1 об'єкт" AndAlso
                   fmtItems("run.items", 2, "uk") = "2 об'єкти" AndAlso
                   fmtItems("run.items", 5, "uk") = "5 об'єктів" AndAlso
                   fmtItems("run.items", 11, "uk") = "11 об'єктів" AndAlso
                   fmtItems("run.items", 21, "uk") = "21 об'єкт" AndAlso
                   fmtItems("strip.items", 3, "uk") = "3 об'єкти"
        Dim otherOk = fmtItems("run.items", 1, "en") = "1 item" AndAlso
                      fmtItems("run.items", 2, "en") = "2 items" AndAlso
                      fmtItems("run.items", 5, "en") = "5 items" AndAlso
                      fmtItems("run.items", 11, "en") = "11 items" AndAlso
                      fmtItems("run.items", 21, "en") = "21 items" AndAlso
                      fmtItems("run.items", 1, "de") = "1 Element" AndAlso
                      fmtItems("run.items", 2, "de") = "2 Elemente" AndAlso
                      fmtItems("run.items", 21, "de") = "21 Elemente" AndAlso
                      fmtItems("run.items", 1, "fr") = "1 élément" AndAlso
                      fmtItems("run.items", 2, "fr") = "2 éléments" AndAlso
                      fmtItems("run.items", 21, "fr") = "21 éléments" AndAlso
                      fmtItems("strip.items", 1, "en") = "1 item" AndAlso
                      fmtItems("strip.items", 2, "en") = "2 items" AndAlso
                      fmtItems("strip.items", 1, "de") = "1 Element" AndAlso
                      fmtItems("strip.items", 2, "de") = "2 Elemente" AndAlso
                      fmtItems("strip.items", 1, "fr") = "1 élément" AndAlso
                      fmtItems("strip.items", 2, "fr") = "2 éléments"
        Check("counts:item-plurals", ruOk AndAlso ukOk AndAlso otherOk,
              "ru=" & ruOk & " uk=" & ukOk & " other=" & otherOk)
    End Sub

    Private Sub CheckTimedRead(scratch As String)
        Dim folder = Path.Combine(scratch, "timed")
        Directory.CreateDirectory(folder)
        File.WriteAllText(Path.Combine(folder, "a.txt"), "1")

        ' A share that does not answer: "waiting" first, then "no answer"; the read is never waited for.
        Dim gate As New ManualResetEventSlim(False)
        Dim waited = False
        Dim hang As Func(Of String, CancellationToken, FolderReader.Result) =
            Function(f, t)
                gate.Wait(TimeSpan.FromSeconds(10))
                Return FolderReader.Read(f, t)
            End Function
        Dim watch = Stopwatch.StartNew()
        Dim outcome = TimedRead.RunAsync("\\sleeping-nas\photo", hang, CancellationToken.None,
                                         TimeSpan.FromMilliseconds(50), TimeSpan.FromMilliseconds(300), Sub() waited = True).Result
        watch.Stop()
        gate.Set()
        Check("network:no-answer-gives-up", outcome.Outcome = ReadOutcome.NoAnswer AndAlso waited AndAlso watch.ElapsedMilliseconds < 2000,
              outcome.Outcome.ToString() & ", waited " & waited & ", " & watch.ElapsedMilliseconds & " ms")

        Dim quick = TimedRead.RunAsync(folder, AddressOf FolderReader.Read, CancellationToken.None,
                                       TimeSpan.FromSeconds(2), TimeSpan.FromSeconds(5), Nothing).Result
        Check("network:quick-read-shown", quick.Outcome = ReadOutcome.Shown AndAlso quick.Result.Items.Any(Function(i) i.Name = "a.txt"))
        Dim missing = TimedRead.RunAsync(Path.Combine(folder, "nope"), AddressOf FolderReader.Read, CancellationToken.None,
                                         TimeSpan.FromSeconds(2), TimeSpan.FromSeconds(5), Nothing).Result
        Check("network:missing-unreadable", missing.Outcome = ReadOutcome.Unreadable AndAlso missing.Result.ErrorCode <> 0 AndAlso
                                            TimedRead.ErrorText(missing.Result.ErrorCode, "en") = "This folder is not there any more.",
              missing.Outcome.ToString())
        Check("path:error-text-invalid-vs-gone",
              TimedRead.ErrorText(123, "en") = "This path is not valid." AndAlso
              TimedRead.ErrorText(161, "en") = "This path is not valid." AndAlso
              TimedRead.ErrorText(2, "en") = "This folder is not there any more." AndAlso
              TimedRead.ErrorText(3, "en") = "This folder is not there any more." AndAlso
              SharedPrefs.Languages.All(Function(l) Not String.IsNullOrWhiteSpace(CommanderText.T("msg.invalid", l)) AndAlso CommanderText.T("msg.invalid", l) <> "msg.invalid"))

        Dim norm As String = Nothing
        Dim badInputs = {"aC:\SzaStage\scen_files\Work", "C::\Work", "C:Work", "1:\Work", ChrW(&H421) & ":\Work",
                         "C:\Work:stream", "http://example.com", ":\Work", "C:\Work*bad", "C:\Work?bad",
                         "C:\Work|bad", "C:\Work<bad>", "C:\Work""bad", "\\", "\\?\", "\\?\UNC\", "\\?\aC:\Work",
                         "\\nas\C:\dir", "C:\Work" & ChrW(0) & "bad"}
        Dim rejectedAll = badInputs.All(Function(p) Not PanelPath.TryNormalize(p, norm))
        Dim goodInputs = {"C:\", "C:\Work", "C:/Work", "C:", "\\nas\share", "\\nas\share\dir", "//szamedia",
                          "\\?\C:\Work", "\\?\UNC\nas\share", "\\.\C:\Work", "\\filedo.places\devices"}
        Dim acceptedAll = goodInputs.All(Function(p) PanelPath.TryNormalize(p, norm) AndAlso Not String.IsNullOrEmpty(norm))
        Check("path:try-normalize", rejectedAll AndAlso acceptedAll,
              "rejectedAll=" & rejectedAll.ToString() & " acceptedAll=" & acceptedAll.ToString())
        Dim cts As New CancellationTokenSource()
        cts.Cancel()
        Dim superseded = TimedRead.RunAsync(folder, AddressOf FolderReader.Read, cts.Token,
                                            TimeSpan.FromSeconds(2), TimeSpan.FromSeconds(5), Nothing).Result
        Check("network:superseded", superseded.Outcome = ReadOutcome.Superseded)
    End Sub

    Private Sub CheckSavedPanels(scratch As String)
        Dim store As New SettingsStore(Path.Combine(scratch, "panels"), "SELFTEST-PC")
        Dim w As New WindowPanels() With {.Stacked = True, .Ratio = 0.3, .RightActive = True}
        w.Left.Navigate("C:\left")
        w.Left.Current.Locked = True
        w.Left.Navigate("C:\left\inner")
        w.Left.ViewMode = PanelViewMode.Brief
        w.Left.SortColumn = PanelColumn.Size
        w.Left.SortDescending = True
        w.Left.ColumnWidths(1) = 120
        w.Left.History.Add("C:\left")
        w.Right.Navigate("\\nas\photo")
        w.Write(store.PcPart, 0)
        Dim other As New WindowPanels()
        other.Left.Navigate("D:\second-window")
        other.Write(store.PcPart, 1)
        store.PcPart.Save()

        Dim again As New SettingsStore(Path.Combine(scratch, "panels"), "SELFTEST-PC")
        Dim back = WindowPanels.Read(again.PcPart, 0, 200)
        Check("saved-panels:roundtrip", back.Stacked AndAlso Math.Abs(back.Ratio - 0.3) < 0.0001 AndAlso back.RightActive AndAlso
                                        back.Left.Tabs.Count = 2 AndAlso back.Left.Tabs(0).Locked AndAlso back.Left.ActiveTab = 1 AndAlso
                                        back.Left.ViewMode = PanelViewMode.Brief AndAlso back.Left.SortColumn = PanelColumn.Size AndAlso
                                        back.Left.SortDescending AndAlso back.Left.ColumnWidths(1) = 120 AndAlso Double.IsNaN(back.Left.ColumnWidths(0)) AndAlso
                                        back.Left.History.Items.Count = 1 AndAlso back.Right.Current.Folder = "\\nas\photo",
              again.PcPart.GetNode(WindowPanels.KeyFor(0))?.ToJsonString())
        Dim second = WindowPanels.Read(again.PcPart, 1, 200)
        Check("saved-panels:windows-kept-apart", second.Left.Current.Folder = "D:\second-window" AndAlso Not second.Stacked)
        Dim empty = WindowPanels.Read(again.PcPart, 7, 200)
        Check("saved-panels:nothing-saved", empty.Left.Tabs.Count = 0 AndAlso empty.Ratio = 0.5)
        Check("saved-panels:ratio-clamped", WindowPanels.ClampRatio(5) = 0.9 AndAlso WindowPanels.ClampRatio(Double.NaN) = 0.5)

        ' Window slots: a second window takes the next slot; a closed window's slot is free again.
        Dim folder = Path.Combine(scratch, "slots-" & Guid.NewGuid().ToString("N"))
        Dim a = WindowSlot.Claim(folder)
        Dim b = WindowSlot.Claim(folder)
        Check("slots:second-window-own-slot", a.Number = 0 AndAlso b.Number = 1, a.Number & "/" & b.Number)
        a.Dispose()
        Dim c = WindowSlot.Claim(folder)
        Check("slots:freed-slot-reused", c.Number = 0, c.Number.ToString(CultureInfo.InvariantCulture))
        b.Dispose()
        c.Dispose()
    End Sub

    Private Function NewList() As PanelList
        Dim list As New PanelList(Function(role) ThemePalette.FallbackBrush(role), "en")
        list.Measure(New Size(640, 400))
        list.Arrange(New Rect(0, 0, 640, 400))
        Return list
    End Function

    ' FILEDO-0966: the UIA scroll ranges follow the columns and tiles on screen, not the rows.
    Private Sub CheckUiaScrollRanges()
        For Each mode In {PanelViewMode.Brief, PanelViewMode.Thumbnails}
            Dim name = "uia:scroll-" & mode.ToString().ToLowerInvariant()
            Dim list = NewList()
            list.SetItems(MeasureScene.Synthetic(1000, "en"))
            list.ViewMode = mode
            list.ScrollTo(0)
            Dim scroll = DirectCast(New PanelListAutomationPeer(list), System.Windows.Automation.Provider.IScrollProvider)
            Check(name & "-view-size", list.VisibleCount > list.VisibleRows AndAlso
                  Math.Abs(scroll.VerticalViewSize - 100.0 * list.VisibleCount / list.Items.Count) < 0.001, scroll.VerticalViewSize.ToString("F2", CultureInfo.InvariantCulture))
            scroll.Scroll(System.Windows.Automation.ScrollAmount.NoAmount, System.Windows.Automation.ScrollAmount.SmallIncrement)
            Check(name & "-small-step", list.TopIndex > 0, list.TopIndex.ToString(CultureInfo.InvariantCulture))
            scroll.SetScrollPercent(System.Windows.Automation.ScrollPatternIdentifiers.NoScroll, 100)
            Check(name & "-end", list.IsRowVisible(999) AndAlso scroll.VerticalScrollPercent = 100,
                  list.TopIndex & " " & scroll.VerticalScrollPercent.ToString("F2", CultureInfo.InvariantCulture))
            list.SetItems(MeasureScene.Synthetic(list.VisibleRows + 1, "en"))
            Check(name & "-fits", Not scroll.VerticallyScrollable AndAlso scroll.VerticalViewSize = 100 AndAlso
                  scroll.VerticalScrollPercent = System.Windows.Automation.ScrollPatternIdentifiers.NoScroll)
        Next
    End Sub

    Private Sub CheckBriefAndWidths()
        Dim list = NewList()
        list.SetItems(MeasureScene.Synthetic(1000, "en"))
        list.ViewMode = PanelViewMode.Brief
        Dim rows = list.VisibleRows
        Check("brief:several-columns", list.BriefColumns >= 2 AndAlso list.HeaderHeight = 0 AndAlso list.VisibleCount = rows * list.BriefColumns,
              list.BriefColumns & " columns x " & rows)
        list.HandleKey(Key.Right, ModifierKeys.None)
        Check("brief:right-moves-a-column", list.CursorIndex = rows)
        list.HandleKey(Key.Left, ModifierKeys.None)
        Check("brief:left-moves-back", list.CursorIndex = 0)
        Dim r = list.RowRect(rows + 1)
        Check("brief:hit-test", list.IndexAt(New Point(r.Left + 4, r.Top + 2)) = rows + 1)
        Check("panel:brief-hit-negative-x", list.IndexAt(New Point(-10, r.Top + 2)) = -1)
        Dim briefView As New PanelView(Function(role) ThemePalette.FallbackBrush(role), "en")
        briefView.Width = 500 : briefView.Height = 300
        briefView.Measure(New Size(500, 300))
        briefView.Arrange(New Rect(0, 0, 500, 300))
        briefView.List.SetItems(MeasureScene.Synthetic(1000, "en"))
        briefView.List.ViewMode = PanelViewMode.Brief
        Dim bRows = briefView.List.VisibleRows
        Dim expectedMax = Math.Max(0, ((briefView.List.Items.Count - 1) \ bRows - briefView.List.BriefColumns + 1) * bRows)
        Check("panel:brief-scroll-maximum", briefView.ScrollBar.Maximum = expectedMax, briefView.ScrollBar.Maximum & " vs " & expectedMax)
        list.HandleKey(Key.End, ModifierKeys.None)
        Check("brief:end-visible", list.IsRowVisible(1000) AndAlso list.TopIndex Mod rows = 0)
        list.ViewMode = PanelViewMode.Full
        Check("full:left-right-not-taken", Not list.HandleKey(Key.Right, ModifierKeys.None) AndAlso list.HeaderHeight > 0)

        list.SetColumnWidths(New Double() {Double.NaN, 150, 90})
        Dim widths = list.GetColumnWidths()
        Check("columns:widths-kept", Double.IsNaN(widths(0)) AndAlso widths(1) = 150 AndAlso widths(2) = 90)
        list.Options.ExtColumn = False
        Dim noExtCols = list.ColumnRects()
        Check("panel:size-column-resizes-without-ext", list.BorderAt(noExtCols(2).Left) = 2)
        list.Options.ExtColumn = True
        ' FILEDO-0651 (NAV-08): default size column width fits >= 1 GB byte sizes (widened from em * 7.5 to em * 9.5).
        Dim defaultList = NewList()
        Dim defaultCols = defaultList.ColumnRects()
        Dim expectedEm = LookOptions.FontDips(defaultList.Options.FontSize)
        Check("panel:size-column-fits-gb", defaultCols(2).Width >= Math.Round(expectedEm * 9.0),
              "sizeW=" & defaultCols(2).Width.ToString(Globalization.CultureInfo.InvariantCulture) & " em=" & expectedEm.ToString(Globalization.CultureInfo.InvariantCulture))
        ' FILEDO-0831: default date column width fits 12-hour EN two-digit-hour timestamps without ellipsis.
        Dim datePad = Math.Round(expectedEm * 0.4)
        Dim datePpd = VisualTreeHelper.GetDpi(defaultList).PixelsPerDip
        Dim dateFace As New Typeface(SystemFonts.MessageFontFamily, FontStyles.Normal, FontWeights.Normal, FontStretches.Normal)
        Dim datePm = New FormattedText(New DateTime(2026, 12, 21, 23, 55, 0).ToString("g", defaultList.Culture), defaultList.Culture, FlowDirection.LeftToRight, dateFace, expectedEm, Brushes.Black, Nothing, TextFormattingMode.Display, datePpd)
        Dim dateAm = New FormattedText(New DateTime(2026, 12, 22, 0, 13, 0).ToString("g", defaultList.Culture), defaultList.Culture, FlowDirection.LeftToRight, dateFace, expectedEm, Brushes.Black, Nothing, TextFormattingMode.Display, datePpd)
        Dim dateInner = defaultCols(3).Width - 2 * datePad
        Dim dateNeed = Math.Max(datePm.WidthIncludingTrailingWhitespace, dateAm.WidthIncludingTrailingWhitespace)
        Check("panel:date-column-fits-12h", defaultCols(3).Width >= Math.Round(expectedEm * 9.5) AndAlso dateInner >= dateNeed,
              "dateW=" & defaultCols(3).Width.ToString(Globalization.CultureInfo.InvariantCulture) & " inner=" & dateInner.ToString(Globalization.CultureInfo.InvariantCulture) & " need=" & dateNeed.ToString("F1", Globalization.CultureInfo.InvariantCulture))
        list.SetColumnWidths(New Double() {300, 300, 300})
        Dim cappedCols = list.ColumnRects()
        Dim totalW = cappedCols(0).Width + cappedCols(1).Width + cappedCols(2).Width + cappedCols(3).Width
        Check("panel:column-drag-capped-total", totalW <= list.ActualWidth + 0.5, totalW & " <= " & list.ActualWidth)

        ' FILEDO-1893: at a large panel font in a narrow (640 DIP) panel, Name keeps icon + padding + ~6 em
        ' (capped at 45% of width) while Ext, Size and Date scale down within the panel width.
        Dim largeList = NewList()
        largeList.IconSource = Function(item) DirectCast(Nothing, ImageSource)
        largeList.Options = New LookOptions() With {.FontSize = 20}
        Dim largeCols = largeList.ColumnRects()
        Dim largeEm = LookOptions.FontDips(20)
        Dim largeOh = largeList.NameColumnOverhead()
        Dim largeTotal = largeCols(0).Width + largeCols(1).Width + largeCols(2).Width + largeCols(3).Width
        Dim expectedMin = Math.Min(largeOh + largeEm * 6, Math.Round(largeList.ActualWidth * 0.45))
        Check("panel:large-font-keeps-name-room",
              largeCols(0).Width >= expectedMin - 0.5 AndAlso
              largeCols(1).Width > 0 AndAlso largeCols(2).Width > 0 AndAlso largeCols(3).Width > 0 AndAlso
              largeTotal <= largeList.ActualWidth + 0.5,
              String.Format(Globalization.CultureInfo.InvariantCulture,
                            "name={0:F0} oh={1:F0} em={2:F1} ext={3:F0} size={4:F0} date={5:F0}",
                            largeCols(0).Width, largeOh, largeEm, largeCols(1).Width, largeCols(2).Width, largeCols(3).Width))

        ' FILEDO-0803: hidden and system files are left out by default; ".." always stays, and a legacy
        ' junction folder (Hidden + System + ReparsePoint, "Application Data" style) goes out with them.
        Dim view As New PanelView(Function(role) ThemePalette.FallbackBrush(role), "en")
        Dim items = New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("seen.txt", 1, DateTime.Now, False),
            New PanelItem("hidden.txt", 1, DateTime.Now, False, FileAttributes.Hidden),
            New PanelItem("$sys", 0, DateTime.Now, True, FileAttributes.Directory Or FileAttributes.System),
            New PanelItem("Application Data", 0, DateTime.Now, True,
                          FileAttributes.Directory Or FileAttributes.Hidden Or FileAttributes.System Or FileAttributes.ReparsePoint)
        }
        Check("hidden:default-left-out", String.Join("|", view.Filtered(items).Select(Function(i) i.Name)) = "..|seen.txt")
        view.ShowHidden = True
        Check("hidden:shown-when-asked", view.Filtered(items).Count = 5)
        view.ShowHidden = False
        Check("hidden:left-out", String.Join("|", view.Filtered(items).Select(Function(i) i.Name)) = "..|seen.txt")
    End Sub

    Private Sub CheckIconsAndMenu(scratch As String)
        Dim icons As New ShellIcons() With {.Mode = IconMode.Standard}
        Dim fileItem = New PanelItem("a.txt", 1, DateTime.Now, False)
        Dim folderItem = New PanelItem("sub", 0, DateTime.Now, True)
        Check("icons:standard-file-and-folder", icons.IconFor("C:\", fileItem) IsNot Nothing AndAlso icons.IconFor("C:\", folderItem) IsNot Nothing)
        Check("icons:cached-by-kind", ReferenceEquals(icons.KindIcon("txt", False), icons.KindIcon("TXT", False)))
        icons.Mode = IconMode.None
        Check("icons:none", icons.IconFor("C:\", fileItem) Is Nothing)
        Dim own = ShellIcons.Load(Path.Combine(Environment.SystemDirectory, "notepad.exe"), 0, False)
        Check("icons:own-icon-of-a-program", own IsNot Nothing)

        ' A customised folder (ReadOnly + desktop.ini) gets its own icon, a plain one the kind's (FILEDO-0584).
        Dim marked = Path.Combine(scratch, "icons", "marked")
        Directory.CreateDirectory(marked)
        File.WriteAllText(Path.Combine(marked, "desktop.ini"),
                          "[.ShellClassInfo]" & vbCrLf & "IconResource=%SystemRoot%\System32\notepad.exe,0" & vbCrLf, Text.Encoding.Unicode)
        File.SetAttributes(marked, FileAttributes.Directory Or FileAttributes.ReadOnly)
        Dim markedItem = New PanelItem("marked", 0, DateTime.Now, True, FileAttributes.Directory Or FileAttributes.ReadOnly)
        Dim parent = Path.GetDirectoryName(marked)
        Dim arrived = False
        AddHandler icons.IconArrived, Sub() arrived = True
        icons.Mode = IconMode.Standard
        Check("icons:standard-reads-no-folder", ReferenceEquals(icons.IconFor(parent, markedItem), icons.KindIcon("", True)))
        icons.Mode = IconMode.Own
        Check("icons:plain-folder-by-kind", ReferenceEquals(icons.IconFor(parent, New PanelItem("plain", 0, DateTime.Now, True, FileAttributes.Directory)), icons.KindIcon("", True)))
        icons.IconFor(parent, markedItem)
        Dim waited = Diagnostics.Stopwatch.StartNew()
        While Not arrived AndAlso waited.ElapsedMilliseconds < 2000
            Dim frame As New Threading.DispatcherFrame()
            Threading.Dispatcher.CurrentDispatcher.BeginInvoke(Threading.DispatcherPriority.Background, Sub() frame.Continue = False)
            Threading.Dispatcher.PushFrame(frame)
            Threading.Thread.Sleep(10)
        End While
        Dim ownFolder = icons.IconFor(parent, markedItem)
        Check("icons:own-folder-icon", arrived AndAlso ownFolder IsNot Nothing AndAlso Not ReferenceEquals(ownFolder, icons.KindIcon("", True)))
        File.SetAttributes(marked, FileAttributes.Directory)

        Dim folder = Path.Combine(scratch, "menu")
        Directory.CreateDirectory(Path.Combine(folder, "sub"))
        File.WriteAllText(Path.Combine(folder, "a.txt"), "menu")
        Dim onFile = ShellMenu.CountItems(folder, New List(Of String) From {"a.txt"})
        Dim onFolder = ShellMenu.CountItems(folder, New List(Of String) From {"sub"})
        Dim onTwo = ShellMenu.CountItems(folder, New List(Of String) From {"a.txt", "sub"})
        Check("explorer-menu:built-for-file-and-folder", onFile > 0 AndAlso onFolder > 0 AndAlso onTwo > 0,
              onFile & " / " & onFolder & " / " & onTwo & " items")
        Dim onDrive = ShellMenu.CountItems(Path.GetPathRoot(folder), Nothing)
        Check("explorer-menu:drive-and-folder-itself", onDrive > 0 AndAlso ShellMenu.CountItems(folder, Nothing) > 0, onDrive & " items")
        Check("explorer-menu:missing-file-no-menu", ShellMenu.CountItems(folder, New List(Of String) From {"gone.txt"}) = 0)
    End Sub

    Private Sub CheckPanelWindow(scratch As String)
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim store As New SettingsStore(Path.Combine(scratch, "panel-window"), "SELFTEST-PC")
        Dim window As New CommanderWindow(store)
        Dim left = window.LeftHost
        Dim right = window.RightHost
        ' FILEDO-1084: a drive, tab or pinned folder opens Windows' own menu, with the entries of the button after it.
        Dim menuFolder = ""
        Dim menuExtras As List(Of ShellMenuExtra) = Nothing
        window.OnFolderMenuForTest = Sub(f, x)
                                         menuFolder = f
                                         menuExtras = x
                                     End Sub
        Dim ran = 0
        Dim own As New ContextMenu()
        Dim ownItem As New MenuItem() With {.Header = "a__b"}
        AddHandler ownItem.Click, Sub() ran += 1
        own.Items.Add(ownItem)
        own.Items.Add(New MenuItem() With {.Header = "off", .IsEnabled = False})
        Dim asked = left.WindowsMenu(scratch, own)
        If menuExtras IsNot Nothing AndAlso menuExtras.Count > 0 Then menuExtras(0).Run.Invoke()
        Check("explorer-menu:button-entries-follow", asked AndAlso menuFolder = scratch AndAlso menuExtras.Count = 1 AndAlso menuExtras(0).Text = "a_b" AndAlso ran = 1)
        Check("explorer-menu:not-for-commanders-own-places", Not left.WindowsMenu(NetworkDevices.Root, own) AndAlso
              Not left.WindowsMenu(Path.Combine(scratch, "gone"), own) AndAlso Not left.WindowsMenu("", own))
        window.OnFolderMenuForTest = Nothing
        Check("panels:parts", left.DriveButtons IsNot Nothing AndAlso left.TabStrip IsNot Nothing AndAlso left.PathCrumbs IsNot Nothing AndAlso
                              left.StatusLine IsNot Nothing AndAlso right.View IsNot Nothing AndAlso window.FileDoButton IsNot Nothing)
        ' FILEDO-1082: the menu row is the title row; the window's own buttons stand at its right edge.
        Dim cornerNames = window.WindowButtons.Children.OfType(Of Primitives.ButtonBase)().Select(Function(b) System.Windows.Automation.AutomationProperties.GetName(b)).ToList()
        Check("title-row:own-buttons", window.TitleRow.Children.IndexOf(window.WindowButtons) < window.TitleRow.Children.IndexOf(window.FileDoButton) AndAlso
              cornerNames.Count = 5 AndAlso cornerNames.Distinct().Count() = 5 AndAlso Not cornerNames.Any(Function(n) n = "" OrElse n.Contains("."c)) AndAlso
              window.WindowButtons.Children.OfType(Of Primitives.ButtonBase)().All(Function(b) DirectCast(b.Content, Shapes.Path).Data IsNot Nothing),
              String.Join(" / ", cornerNames))
        Check("title-row:answers-windows", window.PartOf(window.MaximizeButton) = CommanderWindow.TitlePart.Maximize AndAlso
              window.PartOf(window.CloseButton) = CommanderWindow.TitlePart.Control AndAlso window.PartOf(window.FileDoButton) = CommanderWindow.TitlePart.Control AndAlso
              window.PartOf(window.MenuBar.Items.OfType(Of MenuItem)().First()) = CommanderWindow.TitlePart.Control AndAlso
              window.PartOf(window.MenuBar) = CommanderWindow.TitlePart.Caption AndAlso window.PartOf(window.TitleRow) = CommanderWindow.TitlePart.Caption)
        Dim letters As New Documents.Run("FileDO")
        Dim lettered As New Button() With {.Content = New TextBlock(letters)}
        Check("title-row:letters-of-a-button", window.PartOf(letters) = CommanderWindow.TitlePart.Control AndAlso lettered.Content IsNot Nothing)
        window.RunAction(window.Actions.Find("app.onTop"))
        Dim keptOnTop = window.Topmost AndAlso window.OnTopButton.IsChecked.GetValueOrDefault() AndAlso
                        New SettingsStore(Path.Combine(scratch, "panel-window"), "SELFTEST-PC").PcPart.GetFlag(CommanderWindow.OnTopSetting, False)
        window.ToggleOnTop()
        Check("title-row:always-on-top-is-kept", keptOnTop AndAlso Not window.Topmost AndAlso Not window.OnTopButton.IsChecked.GetValueOrDefault())
        Check("panels:left-active-first", left.IsActivePanel AndAlso Not right.IsActivePanel)
        window.HandleWindowKey(Key.Tab, ModifierKeys.None)
        Check("panels:tab-switches-active", right.IsActivePanel AndAlso Not left.IsActivePanel)
        window.HandleWindowKey(Key.F1, ModifierKeys.Control)
        Check("panels:ctrl-f1-brief-on-active", right.View.List.ViewMode = PanelViewMode.Brief AndAlso left.View.List.ViewMode = PanelViewMode.Full)
        window.HandleWindowKey(Key.F2, ModifierKeys.Control)
        Check("panels:ctrl-f2-full", right.View.List.ViewMode = PanelViewMode.Full)

        window.ApplyLayout(True, 0.4)
        Check("layout:one-above-the-other", Grid.GetRow(right) = 2 AndAlso Grid.GetColumn(right) = 0 AndAlso window.PanelsGrid.RowDefinitions.Count = 3)
        window.ApplyLayout(False, 0.4)
        Check("layout:side-by-side", Grid.GetColumn(right) = 2 AndAlso Grid.GetRow(right) = 0 AndAlso window.PanelsGrid.ColumnDefinitions.Count = 3)

        ' Saved panels come back into the window as they were kept.
        Dim saved As New WindowPanels() With {.Stacked = True, .Ratio = 0.35, .RightActive = False}
        saved.Left.Navigate("C:\one")
        saved.Left.NewTab("C:\two")
        saved.Left.Tabs(0).Locked = True
        saved.Right.Navigate("C:\three")
        saved.Right.ViewMode = PanelViewMode.Brief
        window.RestorePanels(saved)
        Dim now = window.CurrentPanels()
        Check("saved-panels:restored-into-window", now.Stacked AndAlso Math.Abs(now.Ratio - 0.35) < 0.0001 AndAlso Not now.RightActive AndAlso
                                                   now.Left.Tabs.Count = 2 AndAlso now.Left.Tabs(0).Locked AndAlso left.TabStrip.Children.Count = 2 AndAlso
                                                   right.View.List.ViewMode = PanelViewMode.Brief AndAlso left.IsActivePanel)

        ' The other panel keeps working while one panel's share does not answer.
        Dim folder = Path.Combine(scratch, "other-panel")
        Directory.CreateDirectory(folder)
        For i = 1 To 5
            File.WriteAllText(Path.Combine(folder, "f" & i.ToString(CultureInfo.InvariantCulture) & ".txt"), "")
        Next
        left.View.Apply(New TimedReadResult(ReadOutcome.NoAnswer, "\\sleeping-nas\photo", Nothing), Nothing)
        right.View.Apply(New TimedReadResult(ReadOutcome.Shown, folder, FolderReader.Read(folder, CancellationToken.None)), Nothing)
        right.View.List.HandleKey(Key.Down, ModifierKeys.None)
        Check("network:message-in-that-panel-only", left.View.MessageState = "noanswer" AndAlso left.View.RetryButton.Visibility = Visibility.Visible AndAlso
                                                    left.View.MessageText.Text.Contains("\\sleeping-nas\photo") AndAlso
                                                    right.View.MessageState Is Nothing AndAlso right.View.List.CursorIndex = 1,
              left.View.MessageState & " / " & If(right.View.MessageState, "none"))
        Check("panels:bottom-line", right.StatusLine.Text = "0 B of 0 B in 0 of 5 files, 0 of 0 folders", right.StatusLine.Text)
        Check("panels:path-line", left.PathCrumbs.Children.Count > 0)
        Dim empty = Path.Combine(folder, "empty")
        Directory.CreateDirectory(empty)
        right.View.Apply(New TimedReadResult(ReadOutcome.Shown, empty, FolderReader.Read(empty, CancellationToken.None)), Nothing)
        Check("panels:empty-folder-says-so", right.View.MessageState = "empty" AndAlso right.View.RetryButton.Visibility = Visibility.Collapsed)
        Dim missing = FolderReader.Read(Path.Combine(folder, "gone"), CancellationToken.None)
        right.View.Apply(New TimedReadResult(ReadOutcome.Unreadable, Path.Combine(folder, "gone"), missing), Nothing)
        Check("panels:unreadable-folder-says-so", right.View.MessageState = "unreadable" AndAlso right.View.MessageText.Text.Contains("not there any more"))
        right.View.Apply(New TimedReadResult(ReadOutcome.Shown, empty, FolderReader.Read(empty, CancellationToken.None)), Nothing)
        right.NavigateTo("aC:\SzaStage\scen_files\Work")
        Check("panels:invalid-path-rejected",
              right.View.MessageState = "invalid" AndAlso
              right.View.Folder = empty AndAlso
              right.State.Current.Folder = empty AndAlso
              right.View.PendingFolder = "aC:\SzaStage\scen_files\Work" AndAlso
              right.View.RetryButton.Visibility = Visibility.Collapsed AndAlso
              right.View.MessageText.Text.StartsWith("aC:\SzaStage\scen_files\Work", StringComparison.Ordinal) AndAlso
              right.View.MessageText.Text.Contains("This path is not valid.") AndAlso
              Not right.View.MessageText.Text.Contains(Environment.CurrentDirectory.TrimEnd("\"c)),
              right.View.MessageText.Text)
        Dim seenNav As String = Nothing
        Dim savedNav = right.View.Navigator
        right.View.Navigator = Sub(target, cur) seenNav = target
        right.View.GoUp()
        right.View.Navigator = savedNav
        Check("panels:invalid-path-goup-returns-to-valid", seenNav = empty, If(seenNav, "<null>"))

        Check("path:parts", PanelHost.PathParts("C:\a\b").Select(Function(p) p.Item2).SequenceEqual({"C:\", "C:\a", "C:\a\b"}) AndAlso
                            PanelHost.PathParts("\\nas\photo\2026").Select(Function(p) p.Item1).SequenceEqual({"\\nas\photo", "2026"}))

        ' FILEDO-0583: rereading a panel's folder does not move it above what was opened since.
        window.Visited.Add("C:\since")
        right.View.Apply(New TimedReadResult(ReadOutcome.Shown, empty, FolderReader.Read(empty, CancellationToken.None)), Nothing)
        Check("history:reread-is-not-a-visit", window.Visited.Items(0) = "C:\since" AndAlso right.State.History.Items(0) = empty,
              String.Join(",", window.Visited.Items))

        Check("hotlist:button-above-panel", left.HotlistButton IsNot Nothing AndAlso right.HotlistButton IsNot Nothing AndAlso
                                            System.Windows.Automation.AutomationProperties.GetName(left.HotlistButton) = CommanderText.T("cmd.hotlist", window.LanguageCode))

        ' The hotlist and history menus.
        window.Hotlist = SampleHotlist()
        Dim menu = window.BuildHotlistMenu(left)
        Dim headers = menu.Items.OfType(Of MenuItem)().Select(Function(m) CStr(m.Header)).ToList()
        Check("hotlist:menu", headers.Contains("_D   Downloads") AndAlso headers.Contains("_N   NAS") AndAlso headers.Contains("Add this folder") AndAlso
                              menu.Items.OfType(Of Separator)().Count() = 2 AndAlso
                              menu.Items.OfType(Of MenuItem)().First(Function(m) CStr(m.Header) = "_N   NAS").Items.Count = 2,
              String.Join(", ", headers))
        left.State.History.Add("C:\h1")
        left.State.History.Add("C:\h2")
        Dim history = window.BuildHistoryMenu(left)
        Check("history:menu", history.Items.Count = 4 AndAlso CStr(DirectCast(history.Items(0), MenuItem).Header) = "C:\h2" AndAlso
                              CStr(DirectCast(history.Items(3), MenuItem).Header) = CommanderText.T("history.all", window.LanguageCode))
        Check("history:button-above-panel", left.HistoryButton IsNot Nothing AndAlso right.HistoryButton IsNot Nothing)

        ' FILEDO-0583: the merged list and the pinned folders.
        window.TogglePin("C:\pinA")
        window.TogglePin("D:\pinB")
        window.MovePin("D:\pinB", -1)
        Check("pins:on-both-panels", window.Pins.Items.SequenceEqual({"D:\pinB", "C:\pinA"}) AndAlso
                                     left.PinStrip.Children.OfType(Of Button)().Count() = 2 AndAlso
                                     right.PinStrip.Children.OfType(Of Button)().Count() = 2)
        Check("pins:saved", PinnedFolders.FromJson(window.Pins.ToJson()).Items.SequenceEqual(window.Pins.Items))
        window.TogglePin("c:\PINA\")
        window.TogglePin("D:\pinB")
        Check("pins:row-hidden-when-empty", window.Pins.Items.Count = 0 AndAlso left.PinStrip.Visibility = Visibility.Collapsed)

        window.Visited.Add("C:\seen\one")
        window.Visited.Add("D:\seen\two")
        Dim all = window.BuildHistoryWindow()
        Dim histHintTextsOk = SharedPrefs.Languages.All(Function(lang)
                                                            Dim h = CommanderText.T("histwin.filterHint", lang)
                                                            Return Not String.IsNullOrWhiteSpace(h) AndAlso h <> "histwin.filterHint"
                                                        End Function)
        Dim histHintShown = histHintTextsOk AndAlso Not all.FilterHint.IsHitTestVisible AndAlso
                            all.FilterHint.Text = CommanderText.T("histwin.filterHint", "en") AndAlso
                            all.FilterHint.Visibility = Visibility.Visible
        Dim helpMatches = all.HelpButton.Padding = all.OpenButton.Padding AndAlso
                          all.HelpButton.Margin.Bottom = all.OpenButton.Margin.Bottom AndAlso
                          String.Equals(all.HelpButton.Background?.ToString(), all.OpenButton.Background?.ToString()) AndAlso
                          String.Equals(all.HelpButton.Foreground?.ToString(), all.OpenButton.Foreground?.ToString()) AndAlso
                          String.Equals(all.HelpButton.BorderBrush?.ToString(), all.OpenButton.BorderBrush?.ToString())
        all.Filter.Text = "seen one"
        Dim histHintHidden = all.FilterHint.Visibility = Visibility.Collapsed
        Check("history:window-filters", all.Entries.Items.Count = 1 AndAlso CStr(DirectCast(all.Entries.Items(0), ListBoxItem).Tag) = "C:\seen\one")
        Check("history:window-filter-hint", histHintShown AndAlso histHintHidden,
              $"texts={histHintTextsOk} shown={histHintShown} hidden={histHintHidden}")
        Check("history:window-help-button-parity", helpMatches)
        Dim kept = WindowPanels.FromJson(window.CurrentPanels().ToJson(), 200)
        Check("history:merged-list-saved", kept.Visited.Items.SequenceEqual(window.Visited.Items))
        Dim older As New WindowPanels()
        older.Left.History.Add("C:\l")
        older.Right.History.Add("C:\r")
        Dim olderJson = older.ToJson()
        olderJson.Remove("visited")
        Check("history:older-file-seeds", WindowPanels.FromJson(olderJson, 200).Visited.Items.SequenceEqual({"C:\l", "C:\r"}))
        window.Close()
    End Sub

    Private Sub CheckRereadKeepsMarks()
        Dim host As New PanelHost(Function(role) ThemePalette.FallbackBrush(role), "en", "panel.left", New PanelState())
        Dim first = New PanelItem("alpha.txt", 1, DateTime.Now, False)
        Dim second = New PanelItem("beta.txt", 1, DateTime.Now, False)
        host.View.ShowAgain(New List(Of PanelItem) From {first, second})
        first.Marked = True
        host.View.NameFilter = "beta"
        host.View.ShowAgain(New List(Of PanelItem) From {
            New PanelItem("alpha.txt", 1, DateTime.Now, False),
            New PanelItem("beta.txt", 1, DateTime.Now, False)
        })
        host.View.NameFilter = ""
        Dim kept = host.View.List.Items.Any(Function(i) i.Name = "alpha.txt" AndAlso i.Marked)
        ' FILEDO-0928: Ctrl+R applies a whole new read, not ShowAgain.
        Dim read = Function() New TimedReadResult(ReadOutcome.Shown, "C:\marks", New FolderReader.Result("C:\marks",
            New List(Of PanelItem) From {New PanelItem("alpha.txt", 1, DateTime.Now, False)}, 0, TimeSpan.Zero))
        host.View.Apply(read(), Nothing)
        host.View.List.Items(0).Marked = True
        host.View.Apply(read(), Nothing, keepMarks:=True)
        kept = kept AndAlso host.View.List.Items.Any(Function(i) i.Name = "alpha.txt" AndAlso i.Marked)
        Check("panel:reread-keeps-marks", kept)
    End Sub

    Private Sub CheckRegressionPanelRows(scratch As String)
        ' PNL-12: Ctrl+Click toggles individual marks; Shift+Click marks a range without touching "..".
        Dim clickList = NewList()
        clickList.SetItems(New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("a.txt", 1, DateTime.Now, False),
            New PanelItem("b.txt", 2, DateTime.Now, False),
            New PanelItem("c.txt", 3, DateTime.Now, False),
            New PanelItem("d.txt", 4, DateTime.Now, False)
        })
        Dim c1 = clickList.HandleLeftModifierClick(1, ModifierKeys.Control)
        Dim c2 = clickList.HandleLeftModifierClick(3, ModifierKeys.Control)
        Dim ctrlKept = c1 AndAlso c2 AndAlso clickList.Items(1).Marked AndAlso clickList.Items(3).Marked AndAlso
                       Not clickList.Items(2).Marked AndAlso clickList.CursorIndex = 3
        Dim c3 = clickList.HandleLeftModifierClick(1, ModifierKeys.Control)
        Dim ctrlUnmarked = c3 AndAlso Not clickList.Items(1).Marked AndAlso clickList.CursorIndex = 1
        Dim s1 = clickList.HandleLeftModifierClick(4, ModifierKeys.Shift)
        Dim shiftRange = s1 AndAlso Not clickList.Items(0).Marked AndAlso
                         clickList.Items(1).Marked AndAlso clickList.Items(2).Marked AndAlso
                         clickList.Items(3).Marked AndAlso clickList.Items(4).Marked AndAlso
                         clickList.CursorIndex = 4
        Dim plainIgnored = Not clickList.HandleLeftModifierClick(2, ModifierKeys.None)
        Check("panel:ctrl-click-marks", ctrlKept AndAlso ctrlUnmarked AndAlso shiftRange AndAlso plainIgnored,
              "ctrl=" & ctrlKept.ToString() & " unmark=" & ctrlUnmarked.ToString() & " shift=" & shiftRange.ToString())

        ' PNL-12: Shift+Down and Shift+Up both toggle the current row and step.
        Dim shiftList = NewList()
        shiftList.SetItems(New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("a.txt", 1, DateTime.Now, False),
            New PanelItem("b.txt", 2, DateTime.Now, False),
            New PanelItem("c.txt", 3, DateTime.Now, False),
            New PanelItem("d.txt", 4, DateTime.Now, False)
        })
        shiftList.MoveCursor(1)
        shiftList.HandleKey(Key.Down, ModifierKeys.Shift)
        shiftList.HandleKey(Key.Down, ModifierKeys.Shift)
        shiftList.HandleKey(Key.Up, ModifierKeys.Shift)
        shiftList.HandleKey(Key.Up, ModifierKeys.Shift)
        Dim bothWays = shiftList.Items(1).Marked AndAlso Not shiftList.Items(2).Marked AndAlso
                       shiftList.Items(3).Marked AndAlso Not shiftList.Items(4).Marked AndAlso
                       shiftList.CursorIndex = 1
        Check("panel:shift-arrow-both-ways", bothWays,
              "cursor=" & shiftList.CursorIndex.ToString(CultureInfo.InvariantCulture) & " marked=" & shiftList.MarkedCount.ToString(CultureInfo.InvariantCulture))

        ' PNL-13: Active drive highlight survives ApplyLook with a panel scheme, in the scheme's colours.
        Dim driveHost As New PanelHost(Function(role) ThemePalette.FallbackBrush(role), "en", "panel.left", New PanelState())
        driveHost.View.Folder = "C:\work"
        driveHost.SetDrives(New List(Of DriveEntry) From {
            New DriveEntry("C:\", DriveType.Fixed) With {.Ready = True},
            New DriveEntry("D:\", DriveType.Fixed) With {.Ready = True}
        })
        Dim tcDark = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, Nothing).Find("total-commander-dark")
        driveHost.ApplyLook(New LookOptions(), tcDark)
        Dim driveBtns = driveHost.DriveButtons.Children.OfType(Of Button)().ToList()
        Dim activeKept = driveBtns.Count = 2 AndAlso
                         ReferenceEquals(driveBtns(0).Background, tcDark.Brush("cursor.bar")) AndAlso
                         ReferenceEquals(driveBtns(0).BorderBrush, tcDark.Brush("frame")) AndAlso
                         ReferenceEquals(driveBtns(1).Background, tcDark.Brush("keybar.surface")) AndAlso
                         ReferenceEquals(driveBtns(1).BorderBrush, tcDark.Brush("frame"))
        Check("drives:active-highlight-kept", activeKept,
              "count=" & driveBtns.Count.ToString(CultureInfo.InvariantCulture))

        ' PNL-16: Filter pill is shown whenever KindFilter or NameFilter is active, and hidden once cleared.
        Dim filterHost As New PanelHost(Function(role) ThemePalette.FallbackBrush(role), "en", "panel.left", New PanelState())
        filterHost.UpdateFilterPill()
        Dim hiddenInitially = filterHost.FilterPill.Visibility = Visibility.Collapsed
        filterHost.View.KindFilter = "picture"
        filterHost.UpdateFilterPill()
        Dim showsKind = filterHost.FilterPill.Visibility = Visibility.Visible AndAlso filterHost.FilterPillText.Text.Contains("picture")
        filterHost.View.NameFilter = "*.jpg"
        filterHost.UpdateFilterPill()
        Dim showsBoth = filterHost.FilterPill.Visibility = Visibility.Visible AndAlso
                        filterHost.FilterPillText.Text.Contains("picture") AndAlso
                        filterHost.FilterPillText.Text.Contains("*.jpg")
        filterHost.View.KindFilter = ""
        filterHost.View.NameFilter = ""
        filterHost.UpdateFilterPill()
        Dim hiddenAfterClear = filterHost.FilterPill.Visibility = Visibility.Collapsed
        Check("panel:filter-indicator-shown", hiddenInitially AndAlso showsKind AndAlso showsBoth AndAlso hiddenAfterClear,
              "init=" & hiddenInitially.ToString() & " kind=" & showsKind.ToString() & " both=" & showsBoth.ToString() & " clear=" & hiddenAfterClear.ToString())

        ' PNL-18: AutoFitColumn widens narrow Ext, Size, and Date columns and raises ColumnsChanged.
        Dim fitList = NewList()
        fitList.SetItems(New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("archive.longextension", 9876543210L, New DateTime(2026, 12, 21, 14, 30, 0), False)
        })
        fitList.SetColumnWidths(New Double() {20, 20, 20})
        Dim fitEvents = 0
        AddHandler fitList.ColumnsChanged, Sub() fitEvents += 1
        fitList.AutoFitColumn(1)
        fitList.AutoFitColumn(2)
        fitList.AutoFitColumn(3)
        Dim fitted = fitList.GetColumnWidths()
        Check("panel:auto-fit-column", fitEvents = 3 AndAlso fitted(0) > 20 AndAlso fitted(1) > 20 AndAlso fitted(2) > 20,
              String.Format(CultureInfo.InvariantCulture, "events={0} widths={1},{2},{3}", fitEvents, fitted(0), fitted(1), fitted(2)))

        ' PNL-18: SwapPanels(True) keeps locked tabs on their own side and swaps unlocked tabs.
        Dim store As New SettingsStore(Path.Combine(scratch, "swap-locked"), "SELFTEST-PC")
        Dim win As New CommanderWindow(store)
        Try
            Dim leftLocked As New PanelTab("C:\L_locked") With {.Locked = True}
            Dim leftFree As New PanelTab("C:\L_free")
            Dim rightLocked As New PanelTab("D:\R_locked") With {.Locked = True}
            Dim rightFree1 As New PanelTab("D:\R_free1")
            Dim rightFree2 As New PanelTab("D:\R_free2")
            win.LeftHost.State.Tabs.Clear()
            win.LeftHost.State.Tabs.AddRange({leftLocked, leftFree})
            win.LeftHost.State.ActiveTab = 0
            win.RightHost.State.Tabs.Clear()
            win.RightHost.State.Tabs.AddRange({rightLocked, rightFree1, rightFree2})
            win.RightHost.State.ActiveTab = 0
            win.SwapPanels(True)
            Dim leftFolders = String.Join("|", win.LeftHost.State.Tabs.Select(Function(t) t.Folder))
            Dim rightFolders = String.Join("|", win.RightHost.State.Tabs.Select(Function(t) t.Folder))
            Dim lockedOk = leftFolders = "C:\L_locked|D:\R_free1|D:\R_free2" AndAlso
                           rightFolders = "D:\R_locked|C:\L_free" AndAlso
                           win.LeftHost.State.Tabs(0).Locked AndAlso Not win.LeftHost.State.Tabs(1).Locked AndAlso
                           win.RightHost.State.Tabs(0).Locked AndAlso Not win.RightHost.State.Tabs(1).Locked
            Check("panel:swap-keeps-locked-tabs", lockedOk, leftFolders & " || " & rightFolders)
        Finally
            win.Close()
        End Try
    End Sub
End Module
