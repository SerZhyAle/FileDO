Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.IO.Compression
Imports System.Text
Imports System.Windows.Media.Imaging

' filedo_commander.exe --selftest checks for FILEDO-0714 (M4 P07: Ctrl+Q quick view & Ctrl+Shift+Q window).
Friend Module SelfTestQuickView

    Friend Sub Run(scratch As String)
        Dim dir = Path.Combine(scratch, "quickview")
        Directory.CreateDirectory(dir)
        CheckTexts()
        CheckFormatBytesExact()
        CheckTextAndEncoding(dir)
        CheckPictureAndFallbacks(dir)
        CheckZipArchive(dir)
        CheckFolderAndParser(dir)
        CheckUnreadableMissingVirtual(dir)
        CheckWindowToggleAndSync(dir, scratch)
        CheckProgramFacts()
    End Sub

    ' FILEDO-1051: who is asked and how FileDO's answers are worded.
    Private Sub CheckProgramFacts()
        SelfTest.Check("qv:program-args",
                       QuickViewProgramFacts.BuildHoldersArgs("C:\a.exe").SequenceEqual({"holders", "C:\a.exe", "--json", "nohist"}) AndAlso
                       QuickViewProgramFacts.BuildInfoArgs("C:\a.exe").SequenceEqual({"C:\a.exe", "info", "--json", "nohist"}))

        SelfTest.Check("qv:program-local-only",
                       Not QuickViewProgramFacts.IsLocalPath("\\server\share\a.exe") AndAlso
                       Not QuickViewProgramFacts.IsLocalPath("working-list:MyList") AndAlso
                       Not QuickViewProgramFacts.IsAskable(New QuickViewData With {.Kind = QuickViewKind.Folder, .SourcePath = "C:\"}))

        Dim nobody = QuickViewProgramFacts.HoldersFacts("{""data"":{""holders"":[],""incomplete"":false}}", "en")
        Dim unsure = QuickViewProgramFacts.HoldersFacts("{""data"":{""holders"":[],""incomplete"":true}}", "en")
        Dim held = QuickViewProgramFacts.HoldersFacts("{""data"":{""holders"":[{""pid"":7,""name"":""App""}]}}", "en")
        Dim failed = QuickViewProgramFacts.HoldersFacts("", "en")
        SelfTest.Check("qv:program-holders",
                       nobody(0).Value = "Nobody" AndAlso unsure(0).Value = "Could not be read" AndAlso
                       held(0).Value = "App (PID 7)" AndAlso failed(0).Value = "Could not be read",
                       nobody(0).Value & " / " & unsure(0).Value & " / " & held(0).Value)

        Dim json = "{""data"":{""type"":""file"",""binary"":{""kind"":""program"",""architecture"":""x64"",""fileVersion"":""1.2""}," &
                   """signature"":{""state"":""valid"",""signer"":""Acme""},""downloadMark"":{""present"":true,""zoneId"":3}," &
                   """access"":{""read"":[""everyone""],""change"":[]}}}"
        Dim facts = QuickViewProgramFacts.InfoFacts(json, "C:\a.exe", "en")
        Dim values = String.Join("|", facts.Select(Function(f) f.Value))
        SelfTest.Check("qv:program-info", values = "1.2|x64|Valid - Acme|Downloaded from the Internet|everyone|none", values)

        SelfTest.Check("qv:program-info-absent",
                       QuickViewProgramFacts.InfoFacts("{""data"":{""type"":""file""}}", "C:\a.txt", "en").Count = 0 AndAlso
                       QuickViewProgramFacts.InfoFacts("", "C:\a.exe", "en").Count = 1)
    End Sub

    Private Sub CheckTexts()
        Dim missing = QuickViewTexts.Missing()
        SelfTest.Check("qv:texts-five-languages", missing.Count = 0, String.Join("; ", missing))
        Dim badStyle As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            For Each key In QuickViewTexts.Keys
                Dim val = CommanderText.T(key, lang)
                If String.IsNullOrWhiteSpace(val) OrElse val = key Then
                    badStyle.Add(lang & ":" & key)
                ElseIf val.Contains("...") Then
                    badStyle.Add(lang & ":" & key & ":ellipsis")
                End If
            Next
        Next
        SelfTest.Check("qv:texts-house-style", badStyle.Count = 0, String.Join("; ", badStyle))
    End Sub

    Private Sub CheckFormatBytesExact()
        Dim en = CultureInfo.GetCultureInfo("en-US")
        Dim sZero = QuickViewContent.FormatBytesExact(0L, en)
        Dim sSmall = QuickViewContent.FormatBytesExact(512L, en)
        SelfTest.Check("qv:size-under-1kb", sZero = "0 B" AndAlso sSmall = "512 B", sZero & " / " & sSmall)

        Dim s5566 = QuickViewContent.FormatBytesExact(5566L, en)
        Dim s8782 = QuickViewContent.FormatBytesExact(8782L, en)
        Dim s10239 = QuickViewContent.FormatBytesExact(10239L, en)
        SelfTest.Check("qv:size-dedup-small",
                       s5566 = "5,566 B" AndAlso s8782 = "8,782 B" AndAlso s10239 = "10,239 B",
                       s5566 & " / " & s8782 & " / " & s10239)

        Dim s10k = QuickViewContent.FormatBytesExact(10240L, en)
        Dim s2m = QuickViewContent.FormatBytesExact(2L * 1024L * 1024L, en)
        SelfTest.Check("qv:size-large-short-and-exact",
                       s10k = "10.0 KB (10,240 B)" AndAlso s2m = "2.0 MB (2,097,152 B)",
                       s10k & " / " & s2m)

        Dim ru = CultureInfo.GetCultureInfo("ru-RU")
        Dim sRuSmall = QuickViewContent.FormatBytesExact(8782L, ru)
        Dim sRuExpected = 8782L.ToString("N0", ru) & PanelCounts.SizeUnits(ru)(0)
        SelfTest.Check("qv:size-dedup-localized", sRuSmall = sRuExpected AndAlso Not sRuSmall.Contains("("), sRuSmall)
    End Sub

    Private Sub CheckTextAndEncoding(dir As String)
        Dim utf8Path = Path.Combine(dir, "sample.txt")
        File.WriteAllText(utf8Path, "Hello QuickView line 1" & vbLf & "Привет, мир!", New UTF8Encoding(False))
        Dim dUtf8 = QuickViewContent.Load(utf8Path, "en")
        SelfTest.Check("qv:text-utf8", dUtf8 IsNot Nothing AndAlso dUtf8.Kind = QuickViewKind.Text AndAlso
                                      dUtf8.TextContent.Contains("Hello QuickView") AndAlso
                                      dUtf8.TextContent.Contains("Привет, мир!") AndAlso
                                      Not dUtf8.IsTruncated,
                       If(dUtf8 Is Nothing, "null", dUtf8.Kind.ToString() & "/" & dUtf8.EncodingName))

        ' Truncation boundary.
        Dim bigTextPath = Path.Combine(dir, "big.log")
        File.WriteAllText(bigTextPath, New String("A"c, 4096), Encoding.ASCII)
        Dim dTrunc = QuickViewContent.Load(bigTextPath, "en", maxTextBytes:=1024)
        SelfTest.Check("qv:text-bounded-truncation", dTrunc IsNot Nothing AndAlso dTrunc.Kind = QuickViewKind.Text AndAlso
                                                    dTrunc.IsTruncated AndAlso dTrunc.TextContent.Length <= 1024 AndAlso
                                                    Not String.IsNullOrEmpty(dTrunc.Notice),
                       If(dTrunc Is Nothing, "null", dTrunc.TextContent.Length & "/" & dTrunc.IsTruncated))

        ' Windows-1251 detection via TextViewerBuffer.
        Encoding.RegisterProvider(CodePagesEncodingProvider.Instance)
        Dim cp1251Path = Path.Combine(dir, "cyrillic1251.txt")
        File.WriteAllBytes(cp1251Path, Encoding.GetEncoding(1251).GetBytes("Привет из файла журнала без BOM, кодировка Windows-1251."))
        Dim d1251 = QuickViewContent.Load(cp1251Path, "ru")
        SelfTest.Check("qv:text-cp1251", d1251 IsNot Nothing AndAlso d1251.Kind = QuickViewKind.Text AndAlso
                                        d1251.EncodingName = "Windows-1251" AndAlso
                                        d1251.TextContent.Contains("Привет"),
                       If(d1251 Is Nothing, "null", d1251.EncodingName & "/" & d1251.TextContent))
    End Sub

    Private Sub CheckPictureAndFallbacks(dir As String)
        ' Valid PNG created synthetically.
        Dim pngPath = Path.Combine(dir, "valid.png")
        SaveSolidPng(pngPath, 12, 8)
        Dim dPic = QuickViewContent.Load(pngPath, "en")
        SelfTest.Check("qv:picture-valid", dPic IsNot Nothing AndAlso dPic.Kind = QuickViewKind.Picture AndAlso
                                           dPic.Image IsNot Nothing AndAlso dPic.ImageWidth = 12 AndAlso dPic.ImageHeight = 8,
                       If(dPic Is Nothing, "null", dPic.Kind.ToString() & " " & dPic.ImageWidth & "x" & dPic.ImageHeight))

        ' Corrupt .png holding plain text -> graceful fallback to Text with notice.
        Dim fakeTextPng = Path.Combine(dir, "corrupt_text.png")
        File.WriteAllText(fakeTextPng, "not really a png image - plain text fallback", Encoding.UTF8)
        Dim dFbText = QuickViewContent.Load(fakeTextPng, "en")
        SelfTest.Check("qv:fallback-corrupt-png-to-text",
                       dFbText IsNot Nothing AndAlso dFbText.Kind = QuickViewKind.Text AndAlso
                       dFbText.UsedPictureFallback AndAlso dFbText.TextContent.Contains("plain text fallback") AndAlso
                       dFbText.Notice.Contains("Picture preview unavailable"),
                       If(dFbText Is Nothing, "null", dFbText.Kind.ToString() & "/" & dFbText.Notice))

        ' Corrupt .png holding binary bytes -> graceful fallback to Hex with notice.
        Dim fakeBinPng = Path.Combine(dir, "corrupt_bin.png")
        File.WriteAllBytes(fakeBinPng, New Byte() {&HDE, &HAD, &HBE, &HEF, &H0, &H1, &H2, &H3, &H4, &HFF, &HFE, &H0})
        Dim dFbHex = QuickViewContent.Load(fakeBinPng, "en")
        SelfTest.Check("qv:fallback-corrupt-png-to-hex",
                       dFbHex IsNot Nothing AndAlso dFbHex.Kind = QuickViewKind.Hex AndAlso
                       dFbHex.UsedPictureFallback AndAlso dFbHex.TextContent.Contains("DE AD BE EF") AndAlso
                       dFbHex.Notice.Contains("Picture preview unavailable"),
                       If(dFbHex Is Nothing, "null", dFbHex.Kind.ToString() & "/" & dFbHex.Notice))
    End Sub

    Private Sub CheckZipArchive(dir As String)
        Dim zipPath = Path.Combine(dir, "sample.zip")
        If File.Exists(zipPath) Then File.Delete(zipPath)
        Using fs As New FileStream(zipPath, FileMode.CreateNew, FileAccess.ReadWrite, FileShare.None)
            Using arc As New ZipArchive(fs, ZipArchiveMode.Create, False)
                For i = 1 To 5
                    Dim entry = arc.CreateEntry("folder/file_" & i & ".txt")
                    Using sw As New StreamWriter(entry.Open(), Encoding.UTF8)
                        sw.Write("content " & i)
                    End Using
                Next
            End Using
        End Using

        Dim dZip = QuickViewContent.Load(zipPath, "en", maxZipEntries:=3)
        SelfTest.Check("qv:zip-bounded-listing",
                       dZip IsNot Nothing AndAlso dZip.Kind = QuickViewKind.Zip AndAlso
                       dZip.IsTruncated AndAlso dZip.TextContent.Contains("file_1.txt") AndAlso
                       dZip.TextContent.Contains("file_3.txt") AndAlso Not dZip.TextContent.Contains("file_4.txt") AndAlso
                       dZip.Notice.Contains("3") AndAlso dZip.Notice.Contains("5"),
                       If(dZip Is Nothing, "null", dZip.Kind.ToString() & "/" & dZip.Notice))

        ' Corrupt .zip -> graceful fallback (never throws).
        Dim badZip = Path.Combine(dir, "broken.zip")
        File.WriteAllText(badZip, "not a zip file", Encoding.ASCII)
        Dim dBadZip = QuickViewContent.Load(badZip, "en")
        SelfTest.Check("qv:zip-corrupt-fallback",
                       dBadZip IsNot Nothing AndAlso (dBadZip.Kind = QuickViewKind.Text OrElse dBadZip.Kind = QuickViewKind.Hex),
                       If(dBadZip Is Nothing, "null", dBadZip.Kind.ToString()))

        ' Non-zip archive -> facts + localized note.
        Dim sevenZipPath = Path.Combine(dir, "archive.7z")
        File.WriteAllBytes(sevenZipPath, New Byte() {&H37, &H7A, &HBC, &HAF, &H27, &H1C})
        Dim d7z = QuickViewContent.Load(sevenZipPath, "en")
        SelfTest.Check("qv:other-archive-facts",
                       d7z IsNot Nothing AndAlso d7z.Kind = QuickViewKind.Facts AndAlso d7z.Notice.Contains(".zip"),
                       If(d7z Is Nothing, "null", d7z.Kind.ToString() & "/" & d7z.Notice))
    End Sub

    Private Sub CheckFolderAndParser(dir As String)
        Dim subDir = Path.Combine(dir, "subfolder")
        Directory.CreateDirectory(subDir)
        File.WriteAllText(Path.Combine(subDir, "inside.txt"), "abc")

        Dim dFolder = QuickViewContent.Load(subDir, "en")
        SelfTest.Check("qv:folder-facts-on-request",
                       dFolder IsNot Nothing AndAlso dFolder.Kind = QuickViewKind.Folder AndAlso
                       dFolder.CanCountFolderSize AndAlso dFolder.Facts.Count >= 3,
                       If(dFolder Is Nothing, "null", dFolder.Kind.ToString()))

        Dim args = QuickViewContent.BuildFolderSizeArgs(subDir)
        SelfTest.Check("qv:folder-size-args",
                       args.SequenceEqual({"sizes", subDir, "--depth", "1", "--json", "nohist"}),
                       String.Join(" ", args))

        ' Direct JSON result format.
        Dim jsonSingle = "{""status"":""done"",""exitCode"":0,""numbers"":{""totalBytes"":4250,""totalFiles"":6,""totalFolders"":4,""unreadableEntries"":0},""data"":{""incomplete"":false}}"
        Dim parsedSingle = QuickViewContent.ParseFolderSizeOutput(jsonSingle)
        SelfTest.Check("qv:folder-size-parse-single",
                       parsedSingle.Succeeded AndAlso parsedSingle.TotalBytes = 4250 AndAlso
                       parsedSingle.TotalFiles = 6 AndAlso parsedSingle.TotalFolders = 4 AndAlso Not parsedSingle.Incomplete)

        ' JSONL CLI-EVENT-STREAM format with incomplete count.
        Dim jsonStream = "{""kind"":""step"",""data"":{""name"":""scan""}}" & vbLf &
                         "{""kind"":""result"",""data"":{""status"":""error"",""exitCode"":12,""numbers"":{""totalBytes"":1024,""totalFiles"":3,""totalFolders"":1,""unreadableEntries"":2},""data"":{""incomplete"":true}}}"
        Dim parsedStream = QuickViewContent.ParseFolderSizeOutput(jsonStream)
        SelfTest.Check("qv:folder-size-parse-stream-incomplete",
                       parsedStream.Succeeded AndAlso parsedStream.TotalBytes = 1024 AndAlso
                       parsedStream.TotalFiles = 3 AndAlso parsedStream.Incomplete AndAlso parsedStream.UnreadableCount = 2)

        ' Stopped result.
        Dim jsonStopped = "{""status"":""stopped"",""exitCode"":16}"
        Dim parsedStopped = QuickViewContent.ParseFolderSizeOutput(jsonStopped)
        SelfTest.Check("qv:folder-size-parse-stopped", Not parsedStopped.Succeeded AndAlso parsedStopped.ErrorKind = "stopped")

        ' Malformed output.
        Dim parsedBad = QuickViewContent.ParseFolderSizeOutput("not json at all")
        SelfTest.Check("qv:folder-size-parse-bad", Not parsedBad.Succeeded AndAlso parsedBad.ErrorKind = "failed")
    End Sub

    Private Sub CheckUnreadableMissingVirtual(dir As String)
        Dim missingPath = Path.Combine(dir, "does_not_exist.txt")
        Dim dMissing = QuickViewContent.Load(missingPath, "en")
        SelfTest.Check("qv:missing-facts", dMissing IsNot Nothing AndAlso dMissing.Kind = QuickViewKind.Missing AndAlso dMissing.Facts.Count >= 3)

        Dim dVirtual = QuickViewContent.Load("working-list:MyList", "en")
        SelfTest.Check("qv:virtual-facts", dVirtual IsNot Nothing AndAlso dVirtual.Kind = QuickViewKind.VirtualItem)

        ' Locked file (FileShare.None) -> Unreadable without leaking raw exception text.
        Dim lockedPath = Path.Combine(dir, "locked.txt")
        File.WriteAllText(lockedPath, "secret locked bytes", Encoding.UTF8)
        Using lockStream As New FileStream(lockedPath, FileMode.Open, FileAccess.ReadWrite, FileShare.None)
            Dim dLocked = QuickViewContent.Load(lockedPath, "en")
            SelfTest.Check("qv:locked-unreadable-safe",
                           dLocked IsNot Nothing AndAlso dLocked.Kind = QuickViewKind.Unreadable AndAlso
                           Not dLocked.Notice.Contains("IOException") AndAlso
                           Not dLocked.Notice.Contains("UnauthorizedAccessException") AndAlso
                           dLocked.Facts.Count >= 4,
                           If(dLocked Is Nothing, "null", dLocked.Kind.ToString() & "/" & dLocked.Notice))
        End Using
    End Sub

    Private Sub CheckWindowToggleAndSync(dir As String, scratch As String)
        Dim settingsDir = Path.Combine(scratch, "qv-settings")
        Directory.CreateDirectory(settingsDir)
        Dim store As New SettingsStore(settingsDir, "SELFTEST-PC")
        Dim w As New CommanderWindow(store, "light") With {.StartFolder = Nothing}
        Try
            ' FILEDO-0717 (M4 P11) released Quick View: both actions are live and wired.
            Dim aQuick = w.Actions.Find("view.quick")
            Dim aQuickWin = w.Actions.Find("view.quickWindow")
            SelfTest.Check("qv:actions-wired",
                           aQuick IsNot Nothing AndAlso aQuick.Handler IsNot Nothing AndAlso Not aQuick.IsHeld AndAlso
                           aQuickWin IsNot Nothing AndAlso aQuickWin.Handler IsNot Nothing AndAlso Not aQuickWin.IsHeld)

            ' Populate left panel with a text file, a picture, a zip, a folder and a missing entry.
            w.LeftHost.View.Folder = dir
            Dim items As New List(Of PanelItem) From {
                PanelItem.Parent(),
                New PanelItem("sample.txt", 30, DateTime.Now, False, FileAttributes.Normal) With {.FullPath = Path.Combine(dir, "sample.txt")},
                New PanelItem("valid.png", 100, DateTime.Now, False, FileAttributes.Normal) With {.FullPath = Path.Combine(dir, "valid.png")},
                New PanelItem("sample.zip", 200, DateTime.Now, False, FileAttributes.Normal) With {.FullPath = Path.Combine(dir, "sample.zip")},
                New PanelItem("subfolder", 0, DateTime.Now, True, FileAttributes.Directory) With {.FullPath = Path.Combine(dir, "subfolder")}
            }
            w.LeftHost.View.List.SetItems(items, "sample.txt")
            w.SetActive(False)

            ' Toggle Ctrl+Q ON -> right slot replaced by QuickViewPane, RightHost hidden.
            w.ToggleQuickView(immediate:=True)
            Dim openedRight = w.IsQuickViewOpen AndAlso w.QuickViewOnRight.HasValue AndAlso w.QuickViewOnRight.Value AndAlso
                              w.RightHost.Visibility = Visibility.Collapsed AndAlso
                              w.QuickViewPane.Visibility = Visibility.Visible
            SelfTest.Check("qv:toggle-on-opposite-panel", openedRight)

            ' Layout toggle (stacked / side-by-side) keeps QuickViewPane in the right cell.
            w.ToggleStacked()
            Dim stackedOk = w.QuickViewPane.Visibility = Visibility.Visible AndAlso
                            w.RightHost.Visibility = Visibility.Collapsed AndAlso
                            Grid.GetRow(w.QuickViewPane) = 2 AndAlso Grid.GetColumn(w.QuickViewPane) = 0
            w.ToggleStacked()
            SelfTest.Check("qv:layout-stacked-keeps-qv", stackedOk AndAlso Grid.GetColumn(w.QuickViewPane) = 2)

            ' Cursor tracking updates QuickViewPane cleanly for text, image, zip, folder.
            w.QuickViewPane.ApplyData(QuickViewContent.Load(Path.Combine(dir, "valid.png"), w.LanguageCode))
            Dim sawPic = w.QuickViewPane.CurrentData.Kind = QuickViewKind.Picture
            w.QuickViewPane.ApplyData(QuickViewContent.Load(Path.Combine(dir, "sample.zip"), w.LanguageCode))
            Dim sawZip = w.QuickViewPane.CurrentData.Kind = QuickViewKind.Zip
            w.QuickViewPane.ApplyData(QuickViewContent.Load(Path.Combine(dir, "subfolder"), w.LanguageCode))
            Dim sawFolder = w.QuickViewPane.CurrentData.Kind = QuickViewKind.Folder
            SelfTest.Check("qv:cursor-content-kinds", sawPic AndAlso sawZip AndAlso sawFolder)

            ' Toggle Ctrl+Q OFF -> RightHost restored, QuickViewPane collapsed.
            w.ToggleQuickView()
            Dim restored = Not w.IsQuickViewOpen AndAlso
                           w.RightHost.Visibility = Visibility.Visible AndAlso
                           w.QuickViewPane.Visibility = Visibility.Collapsed
            SelfTest.Check("qv:toggle-off-restores-panel", restored)

            ' Separate Ctrl+Shift+Q window lifecycle & cursor sync.
            Dim qWin = w.OpenQuickViewWindow(showWindow:=False, immediate:=True)
            Dim winOk = qWin IsNot Nothing AndAlso Not qWin.IsDetached AndAlso
                        w.ActiveQuickViewWindow Is qWin AndAlso
                        qWin.Title.Contains("sample.txt")
            qWin.ShowItem(Path.Combine(dir, "valid.png"), immediate:=True)
            Dim winSynced = qWin.Title.Contains("valid.png")
            qWin.Close()
            Dim winDetached = qWin.IsDetached
            SelfTest.Check("qv:window-lifecycle-and-sync", winOk AndAlso winSynced AndAlso winDetached,
                           winOk & "/" & winSynced & "/" & winDetached)
        Finally
            w.Close()
        End Try
    End Sub

    Private Sub SaveSolidPng(path As String, width As Integer, height As Integer)
        Dim stride = width * 4
        Dim pixels(height * stride - 1) As Byte
        For i = 0 To pixels.Length - 1 Step 4
            pixels(i) = 40
            pixels(i + 1) = 120
            pixels(i + 2) = 210
            pixels(i + 3) = 255
        Next
        Dim bmp = BitmapSource.Create(width, height, 96, 96, PixelFormats.Bgra32, Nothing, pixels, stride)
        bmp.Freeze()
        Dim encoder As New PngBitmapEncoder()
        encoder.Frames.Add(BitmapFrame.Create(bmp))
        Using fs As New FileStream(path, FileMode.Create, FileAccess.Write, FileShare.None)
            encoder.Save(fs)
        End Using
    End Sub

End Module
