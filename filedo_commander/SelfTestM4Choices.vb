Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Threading
Imports System.Windows.Media.Imaging
Imports Sza.UiKit.Model

' FILEDO-0384: the choices of the milestone 4 settings pages reach what they are about - the thumbnail cache, the F3
' viewer, quick view, the search window and Enter by file kind - and emptying the cache spares every foreign file.
Friend Module SelfTestM4Choices

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(w As CommanderWindow, context As SettingsContext, root As String)
        Dim folder = Path.Combine(root, "choices")
        Directory.CreateDirectory(folder)
        CheckThumbnailChoices(w, context, folder)
        CheckViewerChoices(w, folder)
        CheckWholeWords(folder)
        CheckLongLines(folder)
        CheckWideTextAboveMatch(folder)
        CheckQuickViewChoices(folder)
        CheckTurnedPhoto(folder)
        CheckSearchChoices(w, context)
        CheckKindPrograms(w, folder)
        CheckEndedBetweenLooks(folder)
        CheckSavedListsWithoutAList(w, folder)
    End Sub

    Private Function Row(Of T As SettingBase)(page As SettingsPage, id As String) As T
        Return page.Groups.SelectMany(Function(g) g.Rows).Where(Function(r) r.Id = id).OfType(Of T)().Single()
    End Function

    Private Sub CheckThumbnailChoices(w As CommanderWindow, context As SettingsContext, folder As String)
        Dim page = SettingsPageThumbnails.Build(context)
        Dim captions = Row(Of BoolSetting)(page, "thumb-captions")
        Dim limit = Row(Of NumberSetting)(page, "thumb-cache-limit")
        Dim place = Row(Of PathSetting)(page, "thumb-cache-folder")
        Dim autoSwitch = Row(Of BoolSetting)(page, "thumb-auto-switch")

        captions.Write.Invoke(False)
        Dim hidden = w.LeftHost.View.List.ThumbnailCaptionLines = 0
        captions.Write.Invoke(True)
        Dim shown = w.LeftHost.View.List.ThumbnailCaptionLines = PanelOptions.DefaultThumbnailCaptionLines
        autoSwitch.Write.Invoke(True)
        Dim switched = w.LeftHost.View.ThumbnailAutoSwitchEnabled
        autoSwitch.Write.Invoke(autoSwitch.DefaultValue.Invoke())
        limit.Write.Invoke(512)
        Dim limited = w.ThumbnailsCache.MaxCacheBytes = 512L * 1024L * 1024L
        limit.Write.Invoke(limit.DefaultValue.Invoke())
        Check("m4-choices:thumbnails-live", hidden AndAlso shown AndAlso switched AndAlso limited AndAlso
              Not w.LeftHost.View.ThumbnailAutoSwitchEnabled, $"hidden={hidden} shown={shown} auto={switched} limit={limited}")

        ' A folder full of the user's own files is chosen for the cache, then the cache is emptied.
        Dim photos = Path.Combine(folder, "my photos")
        Dim nested = Path.Combine(photos, "2026")
        Directory.CreateDirectory(nested)
        Dim own = {Path.Combine(photos, "holiday.png"), Path.Combine(photos, "index.json"), Path.Combine(nested, "beach.png")}
        For Each f In own
            File.WriteAllText(f, "mine")
        Next
        place.Write.Invoke(photos)
        Dim cache = w.ThumbnailsCache
        Dim inside = String.Equals(Path.GetDirectoryName(cache.CacheFolder), photos, StringComparison.OrdinalIgnoreCase)
        Directory.CreateDirectory(cache.CacheFolder)
        Dim key = New String("a"c, 64)
        Dim foreign = Path.Combine(cache.CacheFolder, "note.png")
        File.WriteAllText(foreign, "mine")
        File.WriteAllText(Path.Combine(cache.CacheFolder, key & ".png"), "cached")
        File.WriteAllText(Path.Combine(cache.CacheFolder, key & ".png.writing-1"), "cached")
        File.WriteAllText(Path.Combine(cache.CacheFolder, ThumbnailCache.IndexFileName), "{}")
        Dim freed = cache.ClearCache()
        Dim left = Directory.GetFiles(cache.CacheFolder)
        Check("m4-choices:empty-cache-spares-files", inside AndAlso freed = 14 AndAlso own.All(AddressOf File.Exists) AndAlso
              left.Length = 1 AndAlso left(0) = foreign, $"inside={inside} freed={freed} left={left.Length}")
        place.Write.Invoke("")
        Check("m4-choices:cache-folder-back", String.Equals(w.ThumbnailsCache.CacheFolder, ThumbnailCache.DefaultCacheFolder(), StringComparison.OrdinalIgnoreCase),
              w.ThumbnailsCache.CacheFolder)
    End Sub

    Private Sub CheckViewerChoices(w As CommanderWindow, folder As String)
        Dim file = Path.Combine(folder, "latin.txt")
        IO.File.WriteAllBytes(file, {&H63, &H61, &H66, &HE9, &HA, &H63, &H61, &H66, &HE9})
        Dim part = w.Store.SharedPart
        Dim defaults = ViewerOptions.Read(part)
        part.SetFlag(SettingsPageViewer.KeyWrap, False)
        part.SetNumber(SettingsPageViewer.KeyWidth, 80)
        part.SetString(SettingsPageViewer.KeyEncoding, "windows-1251")
        part.SetString(SettingsPageViewer.KeyHexWidth, "32")
        part.SetFlag(SettingsPageViewer.KeyCaseSensitive, True)
        part.SetFlag(SettingsPageViewer.KeyWholeWord, True)
        Dim viewer As New TextViewerWindow("en")
        Try
            viewer.UseOptions(ViewerOptions.Read(part))
            viewer.LoadFile(file)
            Dim first = Not viewer.IsWrapped AndAlso viewer.Buffer.WrapWidth = 0 AndAlso viewer.Buffer.HexBytesPerLine = 32 AndAlso
                        viewer.Buffer.WholeWord AndAlso viewer.Buffer.EffectiveEncoding() = ViewerEncoding.Windows1251
            viewer.ToggleWrap()
            Dim wrapped = viewer.IsWrapped AndAlso viewer.Buffer.WrapWidth = 80
            ' The next file of the folder keeps them.
            viewer.LoadFile(file)
            Dim kept = viewer.Buffer.WrapWidth = 80 AndAlso viewer.Buffer.HexBytesPerLine = 32 AndAlso viewer.Buffer.WholeWord
            Check("m4-choices:viewer", defaults.Wrap AndAlso defaults.FallbackEncoding = ViewerEncoding.Auto AndAlso first AndAlso wrapped AndAlso kept,
                  $"first={first} wrapped={wrapped} kept={kept}")
        Finally
            viewer.Close()
            part.SetFlag(SettingsPageViewer.KeyWrap, True)
            part.SetNumber(SettingsPageViewer.KeyWidth, 0)
            part.SetString(SettingsPageViewer.KeyEncoding, "utf-8")
            part.SetString(SettingsPageViewer.KeyHexWidth, "16")
            part.SetFlag(SettingsPageViewer.KeyCaseSensitive, False)
            part.SetFlag(SettingsPageViewer.KeyWholeWord, False)
        End Try

        ' A file that is plainly UTF-8 stays UTF-8 whatever the fallback is.
        Dim utf = Path.Combine(folder, "utf8.txt")
        IO.File.WriteAllText(utf, "Привет, мир", New UTF8Encoding(False))
        Using buffer As New TextViewerBuffer(utf) With {.FallbackEncoding = ViewerEncoding.Windows1251}
            Check("m4-choices:viewer-utf8-stays", buffer.EffectiveEncoding() = ViewerEncoding.Utf8, buffer.EffectiveEncoding().ToString())
        End Using
    End Sub

    Private Sub CheckWholeWords(folder As String)
        Dim file = Path.Combine(folder, "words.txt")
        Dim text = "category cat Cat concat кот котёл cat_1 cat"
        For Each enc In {CType(New UTF8Encoding(False), Encoding), New UnicodeEncoding(False, True)}
            IO.File.WriteAllText(file, text, enc)
            Dim bom = enc.GetPreamble().Length
            Dim at = Function(i As Integer) CLng(bom + enc.GetByteCount(text.Substring(0, i)))
            Using buffer As New TextViewerBuffer(file) With {.WholeWord = True}
                Dim first = buffer.FindNext("cat", 0, True)
                Dim second = buffer.FindNext("CAT", first.ByteOffset + 1, False)
                Dim last = buffer.FindPrevious("cat", buffer.FileLength, True)
                Dim lastAny = buffer.FindPrevious("CAT", last.ByteOffset, False)
                Dim cyrillic = buffer.FindNext("КОТ", 0, False)
                Dim nextCyrillic = buffer.FindNext("КОТ", cyrillic.ByteOffset + 1, False)
                Dim any = buffer.DescribeMatch(second, "cat", False)
                Dim exact = buffer.DescribeMatch(last, "cat", True)
                Check("m4-choices:whole-word-" & enc.WebName,
                      first.ByteOffset = at(9) AndAlso second.ByteOffset = at(13) AndAlso last.ByteOffset = at(text.Length - 3) AndAlso
                      lastAny.ByteOffset = at(13) AndAlso cyrillic.ByteOffset = at(text.IndexOf("кот", StringComparison.Ordinal)) AndAlso
                      nextCyrillic Is Nothing AndAlso any.TotalMatches = 3 AndAlso any.MatchIndex = 2 AndAlso
                      exact.TotalMatches = 2 AndAlso exact.MatchIndex = 2,
                      $"{first.ByteOffset} {second.ByteOffset} {last.ByteOffset} any={any.MatchIndex}/{any.TotalMatches} exact={exact.MatchIndex}/{exact.TotalMatches}")
            End Using
        Next
    End Sub

    ' A file on one line is shown in pieces; the match keeps its place and a copy keeps the file's own text.
    Private Sub CheckLongLines(folder As String)
        Dim file = Path.Combine(folder, "one-line.txt")
        Dim text = "head" & vbCrLf & New String("x"c, 9998) & "needle" & New String("y"c, 7000) & vbCrLf & "tail"
        IO.File.WriteAllText(file, text, New UTF8Encoding(False))
        For Each width In {0, 100}
            Using buffer As New TextViewerBuffer(file) With {.WrapWidth = width}
                Dim match = buffer.FindNext("needle", 0, True)
                Dim page = buffer.ReadWindow(0, match, "needle", True)
                Dim longest = page.Text.Split(ControlChars.Lf).Max(Function(l) l.Length)
                Dim limit = If(width > 0, width, TextViewerBuffer.MaxShownLine)
                Dim marked = page.WithoutAddedBreaks(page.HighlightStart, page.HighlightLength)
                Dim whole = page.WithoutAddedBreaks(0, page.Text.Length)
                Check("m4-choices:long-line-" & width, longest <= limit AndAlso marked = "needle" AndAlso whole = text.Replace(vbCrLf, vbLf),
                      $"longest={longest} marked={marked} whole={whole.Length}/{text.Length - 2}")
            End Using
        Next
    End Sub

    Private Sub CheckWideTextAboveMatch(folder As String)
        Dim file = Path.Combine(folder, "wide.txt")
        Dim row = New String(ChrW(&H6F22), 60) & vbLf
        IO.File.WriteAllText(file, String.Concat(Enumerable.Repeat(row, 1000)) & "needle" & vbLf & String.Concat(Enumerable.Repeat(row, 200)), New UTF8Encoding(False))
        Dim viewer As New TextViewerWindow("en")
        Try
            viewer.LoadFile(file)
            viewer.ToggleWrap()
            Dim match = viewer.FindNextMatch("needle")
            Dim page = viewer.CurrentPage
            Dim near = match IsNot Nothing AndAlso page.HighlightStart >= 0 AndAlso page.BytesRead <= TextViewerWindow.WideTextPage AndAlso page.BytesRead > TextViewerWindow.WideTextPage - 4 AndAlso Not page.Text.Contains(ChrW(&HFFFD)) AndAlso
                       page.HighlightStart <= TextViewerWindow.WideTextAboveMatch AndAlso page.Text.Substring(page.HighlightStart, page.HighlightLength) = "needle"
            ' The next page goes on where the short one ended.
            Dim went = viewer.NavigateChunk(1) AndAlso viewer.CurrentPage.StartOffset = page.EndOffset
            Check("m4-choices:wide-text-above-match", near AndAlso went, $"at {page.HighlightStart} of {page.Text.Length}, next {viewer.CurrentPage.StartOffset} after {page.EndOffset}")
        Finally
            viewer.Close()
        End Try
    End Sub

    Private Function Picture(width As Integer, height As Integer) As BitmapSource
        Dim pixels(width * height * 3 - 1) As Byte
        Return BitmapSource.Create(width, height, 96, 96, Media.PixelFormats.Bgr24, Nothing, pixels, width * 3)
    End Function

    Private Sub CheckQuickViewChoices(folder As String)
        Dim file = Path.Combine(folder, "wide.png")
        Dim encoder As New PngBitmapEncoder()
        encoder.Frames.Add(BitmapFrame.Create(Picture(1500, 1000)))
        Using stream = IO.File.Create(file)
            encoder.Save(stream)
        End Using
        Dim auto = QuickViewContent.Load(file, "en")
        Dim hex = QuickViewContent.Load(file, "en", mode:="hex")
        Dim text = QuickViewContent.Load(file, "en", mode:="text")
        Check("m4-choices:quick-view-mode", auto.Kind = QuickViewKind.Picture AndAlso hex.Kind = QuickViewKind.Hex AndAlso text.Kind = QuickViewKind.Text,
              $"{auto.Kind} {hex.Kind} {text.Kind}")
        Check("m4-choices:quick-view-own-size", auto.Image.PixelWidth = QuickViewContent.DefaultMaxImageEdge AndAlso
              auto.Facts.Any(Function(f) f.Value = "1500 x 1000"), String.Join(" | ", auto.Facts.Select(Function(f) f.Value)))
    End Sub

    ' A phone writes the picture as the sensor saw it and says how to turn it (EXIF orientation 6).
    Private Sub CheckTurnedPhoto(folder As String)
        Dim file = Path.Combine(folder, "phone.jpg")
        Dim meta As New BitmapMetadata("jpg")
        meta.SetQuery("/app1/ifd/{ushort=274}", 6US)
        Dim encoder As New JpegBitmapEncoder()
        encoder.Frames.Add(BitmapFrame.Create(Picture(400, 200), Nothing, meta, Nothing))
        Using stream = IO.File.Create(file)
            encoder.Save(stream)
        End Using
        Dim result = ThumbnailCache.DecodeNonLockingWithStatus(file, 100, CancellationToken.None, ThumbnailCache.DefaultMaxDecodeFileBytes)
        Check("m4-choices:turned-photo", result.Status = ThumbnailStatus.Ok AndAlso result.Image.PixelWidth = 50 AndAlso result.Image.PixelHeight = 100 AndAlso
              result.SourceWidth = 200 AndAlso result.SourceHeight = 400,
              If(result.Image Is Nothing, result.ErrorReason, $"{result.Image.PixelWidth}x{result.Image.PixelHeight} of {result.SourceWidth}x{result.SourceHeight}"))
    End Sub

    Private Sub CheckSearchChoices(w As CommanderWindow, context As SettingsContext)
        Dim page = SettingsPageSearch.Build(context)
        Dim everything = Row(Of BoolSetting)(page, "search-everything")
        Dim encoding = Row(Of ChoiceSetting)(page, "search-encodings")
        Dim saved = Row(Of InfoSetting)(page, "search-saved-list")
        Dim win = w.OpenSearchWindow(showWindow:=False)
        Try
            Dim offFirst = Not win.UseEverythingForTest
            everything.Write.Invoke(True)
            encoding.Write.Invoke("windows-1251")
            Dim taken = win.UseEverythingForTest AndAlso win.CurrentEncodingForTest = "windows-1251"
            win.ApplyQuery(New SearchQuery() With {.NameMask = "*.log", .Places = "C:\Temp"})
            win.SaveCurrentSearchAs("logs")
            Dim listed = saved.Value.Invoke() = "logs" AndAlso
                         File.Exists(Path.Combine(w.Store.Folder, SavedSearchStore.FileName))
            w.SavedSearches.Clear()
            w.SearchChoicesChanged()
            Dim cleared = Not win.LoadSavedSearch("logs")
            Check("m4-choices:search-window", offFirst AndAlso taken AndAlso listed AndAlso cleared,
                  $"off={offFirst} taken={taken} listed={listed} cleared={cleared}")

            Dim plain = SearchWindow.AsksOnlyName(New SearchQuery() With {.NameMask = "*.log", .Places = "C:\"})
            Dim withText = SearchWindow.AsksOnlyName(New SearchQuery() With {.NameMask = "*.log", .SearchText = "x"})
            Dim withSize = SearchWindow.AsksOnlyName(New SearchQuery() With {.NameMask = "*.log", .MinSizeBytes = 1})
            Check("m4-choices:everything-only-names", plain AndAlso Not withText AndAlso Not withSize)
        Finally
            everything.Write.Invoke(everything.DefaultValue.Invoke())
            encoding.Write.Invoke(encoding.DefaultValue.Invoke())
            win.Close()
        End Try
    End Sub

    Private Sub CheckKindPrograms(w As CommanderWindow, folder As String)
        Dim part = w.Store.SharedPart
        Dim started As New List(Of String)()
        Dim real = w.HandOffStart
        w.HandOffStart = Sub(info) started.Add(Path.GetFileName(info.FileName) & ">" & String.Join(",", info.ArgumentList.Select(Function(a) Path.GetFileName(a))))
        Try
            part.SetString("openwith.pictures", "C:\Tools\pic.exe")
            part.SetString("openwith.archives", "C:\Tools\arc.exe")
            Dim kinds = w.KindProgram("a.jpg") = "C:\Tools\pic.exe" AndAlso w.KindProgram("a.zip") = "C:\Tools\arc.exe" AndAlso
                        w.KindProgram("a.mp4") = "" AndAlso w.KindProgram("a.bin") = ""
            Dim items = {New PanelItem("a.jpg", 1, DateTime.UtcNow, False) With {.Marked = True},
                         New PanelItem("b.xyz", 1, DateTime.UtcNow, False) With {.Marked = True}}
            w.OpenFiles(ActionContext.ForSelection(folder, items, items(0)))
            Check("m4-choices:enter-by-kind", kinds AndAlso started.Count = 2 AndAlso started(0) = "pic.exe>a.jpg" AndAlso started(1) = "b.xyz>",
                  String.Join(" | ", started))
        Finally
            w.HandOffStart = real
            part.SetString("openwith.pictures", "")
            part.SetString("openwith.archives", "")
        End Try
    End Sub

    ' The run writes its last word and ends between the strip's reading of its card and the look at its process.
    Private Sub CheckEndedBetweenLooks(folder As String)
        Dim cards = Path.Combine(folder, "cards")
        Directory.CreateDirectory(cards)
        Dim card = Path.Combine(cards, "r1.json")
        Dim write = Sub(state As String, extra As String)
                        File.WriteAllText(card, "{""verb"":""find-text"",""state"":""" & state & """,""pid"":4242,""pidStart"":1,""startedAt"":""" &
                                          DateTime.UtcNow.ToString("o", CultureInfo.InvariantCulture) & """" & extra & "}")
                    End Sub
        write("running", "")
        Dim feed As New JobFeed(cards) With {
            .Since = DateTime.Now.AddMinutes(-1),
            .IsAlive = Function(p, s)
                           write("done", ",""exitCode"":0,""verdict"":""Done""")
                           Return False
                       End Function}
        Dim job = feed.Read().SingleOrDefault()
        Check("m4-choices:ended-is-not-interrupted", job IsNot Nothing AndAlso Not job.Interrupted AndAlso job.State = StripState.Done,
              If(job Is Nothing, "no job", job.State.ToString() & " " & job.Reason))
    End Sub

    Private Sub CheckSavedListsWithoutAList(w As CommanderWindow, folder As String)
        Dim label = CommanderText.T("wl.load", w.LanguageCode)
        Dim offered = Function() w.BuildTabMenu(w.LeftHost).Items.OfType(Of MenuItem)().Any(Function(i) TryCast(i.Header, String) = label)
        Dim before = offered() = w.WorkingLists.HasSaved()
        w.WorkingLists.CreateFromPaths({Path.Combine(folder, "words.txt")}, "Reports", persist:=True)
        Check("m4-choices:saved-list-from-tab-menu", before AndAlso offered() AndAlso Not WorkingListStore.IsWorkingListPath(w.LeftHost.View.Folder))
        w.WorkingLists.DeleteSaved("Reports")
        Check("m4-choices:selected-only-key", w.Bindings.KeyText("view.selectedOnly").Contains("Shift+A"), w.Bindings.KeyText("view.selectedOnly"))
    End Sub

End Module
