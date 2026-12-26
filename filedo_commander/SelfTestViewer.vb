Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Threading

' Self-test for TextViewerBuffer and TextViewerWindow (FILEDO-0710, phase P05 of FILEDO-0384).
Friend Module SelfTestViewer

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        Dim folder = Path.Combine(root, "viewer")
        Directory.CreateDirectory(folder)

        CheckBoundedLargeFileOpen(folder)
        CheckEncodingsAndManualSwitch(folder)
        CheckHexFormatterAndWrap()
        CheckChunkedBoundarySearch(folder)
        CheckSiblingSteppingAndModes(folder)
        CheckToolbarModesAndMatchStatus(folder)
    End Sub

    Private Sub CheckBoundedLargeFileOpen(folder As String)
        Dim bigPath = Path.Combine(folder, "large_log.txt")
        Const totalSize As Long = 8L * 1024L * 1024L
        Using fs As New FileStream(bigPath, FileMode.Create, FileAccess.Write, FileShare.Read)
            fs.SetLength(totalSize)
            Dim head = Encoding.UTF8.GetBytes("HEAD_MARKER_LINE" & vbLf)
            fs.Seek(0, SeekOrigin.Begin)
            fs.Write(head, 0, head.Length)
            Dim tail = Encoding.UTF8.GetBytes("TAIL_MARKER_LINE" & vbLf)
            fs.Seek(totalSize - tail.Length, SeekOrigin.Begin)
            fs.Write(tail, 0, tail.Length)
        End Using

        Const winSize As Integer = 16 * 1024
        Using buf As New TextViewerBuffer(bigPath, winSize)
            Dim page = buf.ReadWindow(0)
            Dim readBeforeSeek = buf.TotalBytesRead
            Dim tailPage = buf.ReadWindow(totalSize - winSize)
            Dim ok = buf.FileLength = totalSize AndAlso
                     readBeforeSeek <= 64L * 1024L + winSize AndAlso
                     buf.TotalBytesRead < totalSize \ 4 AndAlso
                     page.Text.StartsWith("HEAD_MARKER_LINE", StringComparison.Ordinal) AndAlso
                     tailPage.Text.Contains("TAIL_MARKER_LINE")
            Check("viewer:large-file-bounded-open", ok,
                  String.Format("len={0}, firstRead={1}, totalRead={2}", totalSize, readBeforeSeek, buf.TotalBytesRead))

            ' Opening a second FileShare.ReadWrite stream proves the viewer does not lock the file.
            Dim unlocked = False
            Try
                Using concurrent As New FileStream(bigPath, FileMode.Open, FileAccess.ReadWrite, FileShare.ReadWrite Or FileShare.Delete)
                    unlocked = concurrent.Length = totalSize
                End Using
            Catch
                unlocked = False
            End Try
            Check("viewer:non-locking-share", unlocked)
        End Using
    End Sub

    Private Sub CheckEncodingsAndManualSwitch(folder As String)
        Encoding.RegisterProvider(CodePagesEncodingProvider.Instance)

        Dim utf8BomPath = Path.Combine(folder, "utf8_bom.txt")
        File.WriteAllText(utf8BomPath, "Привет мир", New UTF8Encoding(True))
        Using buf As New TextViewerBuffer(utf8BomPath)
            Dim page = buf.ReadWindow(0)
            Check("viewer:detect-utf8-bom", buf.DetectedEncoding = ViewerEncoding.Utf8 AndAlso
                                            buf.BomLength = 3 AndAlso page.Text = "Привет мир", page.Text)
        End Using

        Dim utf8PlainPath = Path.Combine(folder, "utf8_plain.txt")
        File.WriteAllText(utf8PlainPath, "Привіт світ ü ß", New UTF8Encoding(False))
        Using buf As New TextViewerBuffer(utf8PlainPath)
            Dim page = buf.ReadWindow(0)
            Check("viewer:detect-utf8-no-bom", buf.DetectedEncoding = ViewerEncoding.Utf8 AndAlso
                                               buf.BomLength = 0 AndAlso page.Text = "Привіт світ ü ß", page.Text)
        End Using

        Dim utf16Path = Path.Combine(folder, "utf16_le.txt")
        File.WriteAllText(utf16Path, "Unicode test Привет", New UnicodeEncoding(False, True))
        Using buf As New TextViewerBuffer(utf16Path)
            Dim page = buf.ReadWindow(0)
            Check("viewer:detect-utf16-le", buf.DetectedEncoding = ViewerEncoding.Utf16Le AndAlso
                                            buf.BomLength = 2 AndAlso page.Text = "Unicode test Привет", page.Text)
        End Using

        Dim win1251Path = Path.Combine(folder, "cp1251.txt")
        Dim cp1251 = Encoding.GetEncoding(1251)
        File.WriteAllBytes(win1251Path, cp1251.GetBytes("Тестовый текст на русском языке для проверки"))
        Using buf As New TextViewerBuffer(win1251Path)
            Dim autoPage = buf.ReadWindow(0)
            buf.SelectedEncoding = ViewerEncoding.Windows1252
            Dim switched = buf.ReadWindow(0)
            buf.SelectedEncoding = ViewerEncoding.Windows1251
            Dim back = buf.ReadWindow(0)
            Check("viewer:detect-win1251-and-switch",
                  buf.DetectedEncoding = ViewerEncoding.Windows1251 AndAlso
                  autoPage.Text = "Тестовый текст на русском языке для проверки" AndAlso
                  switched.Text <> autoPage.Text AndAlso
                  back.Text = autoPage.Text,
                  autoPage.EncodingName & " -> " & switched.EncodingName)
        End Using
    End Sub

    Private Sub CheckHexFormatterAndWrap()
        Dim sample = Encoding.ASCII.GetBytes("Hello, World!0123456789")
        Dim hex16 = TextViewerBuffer.FormatHex(sample, sample.Length, 0, 16)
        Dim hex8 = TextViewerBuffer.FormatHex(sample, sample.Length, 0, 8)
        Check("viewer:hex-configurable-width",
              hex16.Split(ChrW(10)).Length = 2 AndAlso hex16.Contains("Hello, World!012") AndAlso
              hex8.Split(ChrW(10)).Length = 3 AndAlso hex8.Contains("00000008: "),
              "hex16 lines=" & hex16.Split(ChrW(10)).Length & ", hex8 lines=" & hex8.Split(ChrW(10)).Length)

        Dim wrapped = TextViewerBuffer.WrapText("alpha beta gamma delta epsilon", 12)
        Dim wrapLines = wrapped.Split(ChrW(10))
        Check("viewer:word-wrap", wrapLines.Length >= 3 AndAlso wrapLines.All(Function(l) l.Length <= 12),
              String.Join(" | ", wrapLines))
    End Sub

    Private Sub CheckChunkedBoundarySearch(folder As String)
        Dim searchPath = Path.Combine(folder, "boundary_search.txt")
        Const chunkBoundary As Integer = 256 * 1024
        Dim marker = "CROSS_BOUNDARY_NEEDLE"
        Dim prefixLen = chunkBoundary - 8
        Dim content As New StringBuilder(prefixLen + marker.Length + 128)
        content.Append("A"c, prefixLen)
        content.Append(marker)
        content.Append(" middle ")
        content.Append("B"c, 4096)
        content.Append(marker.ToLowerInvariant())
        content.Append(" tail")
        File.WriteAllText(searchPath, content.ToString(), New UTF8Encoding(False))

        Using buf As New TextViewerBuffer(searchPath, 64 * 1024)
            Dim first = buf.FindNext(marker, 0, True)
            Dim secondCI = buf.FindNext(marker, If(first Is Nothing, 0L, first.ByteOffset + 1), False)
            Dim back = buf.FindPrevious(marker, If(secondCI Is Nothing, buf.FileLength, secondCI.ByteOffset), True)
            Dim page = buf.ReadWindow(Math.Max(0L, prefixLen - 1024), first, marker, True)
            Dim ok = first IsNot Nothing AndAlso first.ByteOffset = prefixLen AndAlso first.ByteLength = marker.Length AndAlso
                     secondCI IsNot Nothing AndAlso secondCI.ByteOffset > first.ByteOffset AndAlso
                     back IsNot Nothing AndAlso back.ByteOffset = first.ByteOffset AndAlso
                     page.HighlightStart >= 0 AndAlso page.HighlightLength = marker.Length
            Check("viewer:chunked-boundary-search", ok,
                  If(first Is Nothing, "first=null", "first=" & first.ByteOffset) & ", " &
                  If(secondCI Is Nothing, "second=null", "second=" & secondCI.ByteOffset) & ", " &
                  If(back Is Nothing, "back=null", "back=" & back.ByteOffset))
        End Using
    End Sub

    Private Sub CheckSiblingSteppingAndModes(folder As String)
        Dim stepDir = Path.Combine(folder, "step")
        Directory.CreateDirectory(stepDir)
        Directory.CreateDirectory(Path.Combine(stepDir, "subdir"))
        Dim f1 = Path.Combine(stepDir, "01_alpha.txt")
        Dim f2 = Path.Combine(stepDir, "02_beta.html")
        Dim f3 = Path.Combine(stepDir, "03_gamma.txt")
        File.WriteAllText(f1, "First file", New UTF8Encoding(False))
        File.WriteAllText(f2, "<html><style>p{color:red}</style><body><p>Hello <b>world</b></p></body></html>", New UTF8Encoding(False))
        File.WriteAllText(f3, "Third file", New UTF8Encoding(False))

        Dim siblings = TextViewerBuffer.ListSiblingFiles(f2)
        Dim nextOf1 = TextViewerBuffer.StepSiblingFile(f1, 1)
        Dim prevOf3 = TextViewerBuffer.StepSiblingFile(f3, -1)
        Dim before1 = TextViewerBuffer.StepSiblingFile(f1, -1)
        Check("viewer:sibling-stepping",
              siblings.Count = 3 AndAlso
              String.Equals(nextOf1, f2, StringComparison.OrdinalIgnoreCase) AndAlso
              String.Equals(prevOf3, f2, StringComparison.OrdinalIgnoreCase) AndAlso
              before1 Is Nothing,
              "count=" & siblings.Count)

        Dim win As New TextViewerWindow("en", Function(role) ThemePalette.FallbackBrush(role))
        Try
            Dim loaded = win.LoadFile(f2)
            Dim modesOk = loaded
            Dim keys = {Key.D1, Key.D2, Key.D3, Key.D4, Key.D5, Key.D6, Key.D7}
            For i = 0 To keys.Length - 1
                win.HandleViewerKey(keys(i), ModifierKeys.None, False)
                If win.CurrentMode <> CType(i + 1, ViewerMode) Then modesOk = False
            Next
            win.HandleViewerKey(Key.D5, ModifierKeys.None, False)
            Dim htmlPlain = win.CurrentPage IsNot Nothing AndAlso
                            win.CurrentPage.Text.Contains("Hello world") AndAlso
                            Not win.CurrentPage.Text.Contains("<b>")

            win.HandleViewerKey(Key.W, ModifierKeys.None, False)
            Dim wrappedOn = win.IsWrapped

            win.HandleViewerKey(Key.N, ModifierKeys.None, False)
            Dim steppedNext = String.Equals(win.CurrentFilePath, f3, StringComparison.OrdinalIgnoreCase)

            win.HandleViewerKey(Key.P, ModifierKeys.None, False)
            Dim steppedPrev = String.Equals(win.CurrentFilePath, f2, StringComparison.OrdinalIgnoreCase)

            Check("viewer:window-keys-modes-np",
                  modesOk AndAlso htmlPlain AndAlso wrappedOn AndAlso steppedNext AndAlso steppedPrev,
                  "modesOk=" & modesOk & ", html=" & htmlPlain & ", wrap=" & wrappedOn &
                  ", next=" & steppedNext & ", prev=" & steppedPrev)

            ' FILEDO-0860: Keep search match visibly highlighted when focus remains in the toolbar.
            win.SwitchMode(ViewerMode.Text)
            win.SearchBox.Text = "world"
            Dim match = win.FindNextMatch()
            Dim inactiveBrush = TryCast(win.ContentView.Resources(SystemColors.InactiveSelectionHighlightBrushKey), Brush)
            Dim inactiveTextBrush = TryCast(win.ContentView.Resources(SystemColors.InactiveSelectionHighlightTextBrushKey), Brush)
            Dim expectedSel = ThemePalette.FallbackBrush("Accent")
            Dim expectedSelText = ThemePalette.FallbackBrush("AccentInk")
            Dim highlightOk = match IsNot Nothing AndAlso
                              String.Equals(win.ContentView.SelectedText, "world", StringComparison.OrdinalIgnoreCase) AndAlso
                              win.ContentView.IsInactiveSelectionHighlightEnabled AndAlso
                              Object.ReferenceEquals(win.ContentView.SelectionBrush, expectedSel) AndAlso
                              Object.ReferenceEquals(win.ContentView.SelectionTextBrush, expectedSelText) AndAlso
                              Object.ReferenceEquals(inactiveBrush, expectedSel) AndAlso
                              Object.ReferenceEquals(inactiveTextBrush, expectedSelText) AndAlso
                              win.ContentView.SelectionOpacity > 0.0 AndAlso win.ContentView.SelectionOpacity < 1.0
            Check("viewer:search-match-highlight-unfocused", highlightOk,
                  "sel='" & win.ContentView.SelectedText & "', inactive=" &
                  win.ContentView.IsInactiveSelectionHighlightEnabled & ", op=" & win.ContentView.SelectionOpacity)
        Finally
            win.Close()
        End Try

        ' Also check default system-role fallback maps Accent/AccentInk to system highlight brushes.
        Dim defaultWin As New TextViewerWindow("en")
        Try
            Dim defOk = defaultWin.ContentView.IsInactiveSelectionHighlightEnabled AndAlso
                        Object.ReferenceEquals(defaultWin.ContentView.SelectionBrush, SystemColors.HighlightBrush) AndAlso
                        Object.ReferenceEquals(defaultWin.ContentView.SelectionTextBrush, SystemColors.HighlightTextBrush) AndAlso
                        Object.ReferenceEquals(defaultWin.ContentView.Resources(SystemColors.InactiveSelectionHighlightBrushKey), SystemColors.HighlightBrush) AndAlso
                        Object.ReferenceEquals(defaultWin.ContentView.Resources(SystemColors.InactiveSelectionHighlightTextBrushKey), SystemColors.HighlightTextBrush)
            Check("viewer:search-match-highlight-default-roles", defOk)
        Finally
            defaultWin.Close()
        End Try
    End Sub

    ' FILEDO-0888: Toolbar grouping, hex-only control visibility, plain mode names, and human-readable match status.
    Private Sub CheckToolbarModesAndMatchStatus(folder As String)
        Dim langs = {"en", "ru", "uk", "de", "fr"}
        Dim missingTexts = ViewerTexts.Missing()
        Dim modesPlain = (missingTexts.Count = 0)
        Dim badMode As String = ""
        For Each lang In langs
            For m = 1 To 7
                Dim label = CommanderText.T("viewer.mode." & m.ToString(), lang)
                If String.IsNullOrWhiteSpace(label) OrElse Char.IsDigit(label(0)) Then
                    modesPlain = False
                    badMode = lang & ":" & m & "=" & label
                    Exit For
                End If
            Next
            If Not modesPlain Then Exit For
            For Each key In {"viewer.group.file", "viewer.group.page", "viewer.group.match",
                             "viewer.search.found", "viewer.search.foundCapped",
                             "viewer.search.foundLine", "viewer.search.foundLarge"}
                Dim value = CommanderText.T(key, lang)
                If String.IsNullOrWhiteSpace(value) OrElse value.Contains("...") Then
                    modesPlain = False
                    badMode = lang & ":" & key & "=" & value
                    Exit For
                End If
            Next
            If Not modesPlain Then Exit For
        Next
        Check("viewer:plain-mode-names-all-langs", modesPlain,
              If(modesPlain, "ok", If(missingTexts.Count > 0, String.Join(", ", missingTexts), badMode)))

        Dim sampleDir = Path.Combine(folder, "ux0888")
        Directory.CreateDirectory(sampleDir)
        Dim textPath = Path.Combine(sampleDir, "mixed_lines.txt")
        File.WriteAllText(textPath,
                          "header line" & vbCrLf &
                          "second Alpha target" & vbLf &
                          "third alpha target" & vbCr &
                          "fourth ALPHA target" & vbCrLf &
                          "footer line",
                          New UTF8Encoding(False))

        Dim win As New TextViewerWindow("en", Function(role) ThemePalette.FallbackBrush(role))
        Try
            win.LoadFile(textPath, ViewerMode.Text)

            ' Group labels, short page captions, and combined accessible names.
            Dim groupsOk = win.FileGroupLabel.Text = "File:" AndAlso
                           win.PageGroupLabel.Text = "Page:" AndAlso
                           win.MatchGroupLabel.Text = "Match:" AndAlso
                           CStr(win.PrevPageButton.Content) = "Prev" AndAlso
                           CStr(win.NextPageButton.Content) = "Next" AndAlso
                           System.Windows.Automation.AutomationProperties.GetName(win.PrevFileButton) = "File: Prev (P)" AndAlso
                           System.Windows.Automation.AutomationProperties.GetName(win.NextFileButton) = "File: Next (N)" AndAlso
                           System.Windows.Automation.AutomationProperties.GetName(win.PrevPageButton) = "Page: Prev" AndAlso
                           System.Windows.Automation.AutomationProperties.GetName(win.NextPageButton) = "Page: Next" AndAlso
                           System.Windows.Automation.AutomationProperties.GetName(win.FindPrevButton) = "Match: Prev" AndAlso
                           System.Windows.Automation.AutomationProperties.GetName(win.FindNextButton) = "Match: Next"
            Dim modeTextItem = TryCast(win.ModeCombo.Items(0), ComboBoxItem)
            Dim modeBinItem = TryCast(win.ModeCombo.Items(1), ComboBoxItem)
            Dim modeHexItem = TryCast(win.ModeCombo.Items(2), ComboBoxItem)
            Dim comboOk = modeTextItem IsNot Nothing AndAlso CStr(modeTextItem.Content) = "Text" AndAlso
                          modeBinItem IsNot Nothing AndAlso CStr(modeBinItem.Content) = "Binary" AndAlso
                          modeHexItem IsNot Nothing AndAlso CStr(modeHexItem.Content) = "Hex" AndAlso
                          win.StatusText.Text.Contains("| Text |") AndAlso
                          Not win.StatusText.Text.Contains("| 1 Text |")
            Check("viewer:toolbar-groups-and-labels", groupsOk AndAlso comboOk,
                  "groups=" & groupsOk & ", combo=" & comboOk & ", status=" & win.StatusText.Text)

            ' Hex width group is collapsed and disabled outside Hex mode, visible and enabled in Hex mode.
            Dim hexHiddenInText = (win.HexWidthGroup.Visibility = Visibility.Collapsed AndAlso Not win.HexWidthCombo.IsEnabled)
            win.SwitchMode(ViewerMode.Binary)
            Dim hexHiddenInBinary = (win.HexWidthGroup.Visibility = Visibility.Collapsed AndAlso Not win.HexWidthCombo.IsEnabled)
            win.SwitchMode(ViewerMode.Hex)
            Dim hexShownInHex = (win.HexWidthGroup.Visibility = Visibility.Visible AndAlso win.HexWidthCombo.IsEnabled AndAlso
                                 win.StatusText.Text.Contains("| Hex |"))
            win.SwitchMode(ViewerMode.HtmlPlain)
            Dim hexHiddenInHtml = (win.HexWidthGroup.Visibility = Visibility.Collapsed AndAlso Not win.HexWidthCombo.IsEnabled)
            win.SwitchMode(ViewerMode.Text)
            Check("viewer:hex-width-visibility",
                  hexHiddenInText AndAlso hexHiddenInBinary AndAlso hexShownInHex AndAlso hexHiddenInHtml,
                  "text=" & hexHiddenInText & ", bin=" & hexHiddenInBinary & ", hex=" & hexShownInHex & ", html=" & hexHiddenInHtml)

            ' Match status shows 1-based line number and match index of total across CRLF/LF/CR and wrap-around.
            win.SearchBox.Text = "alpha"
            win.FindNextMatch()
            Dim s1 = win.StatusText.Text
            win.FindNextMatch()
            Dim s2 = win.StatusText.Text
            win.FindNextMatch()
            Dim s3 = win.StatusText.Text
            win.FindNextMatch()
            Dim sWrapNext = win.StatusText.Text
            win.FindPreviousMatch()
            Dim sWrapPrev = win.StatusText.Text

            Dim statusOk = s1.EndsWith("| Line 2, match 1 of 3", StringComparison.Ordinal) AndAlso
                           s2.EndsWith("| Line 3, match 2 of 3", StringComparison.Ordinal) AndAlso
                           s3.EndsWith("| Line 4, match 3 of 3", StringComparison.Ordinal) AndAlso
                           sWrapNext.EndsWith("| Line 2, match 1 of 3", StringComparison.Ordinal) AndAlso
                           sWrapPrev.EndsWith("| Line 4, match 3 of 3", StringComparison.Ordinal) AndAlso
                           Not s1.Contains("Match at") AndAlso Not s1.Contains(" B)")

            ' Hex mode reports row-based line number and refreshes when Hex width changes.
            win.SwitchMode(ViewerMode.Hex)
            Dim hex16Offset = win.LastMatch.ByteOffset
            Dim expectedHex16Line = (hex16Offset \ 16L) + 1L
            Dim sHex16 = win.StatusText.Text
            win.SetHexWidth(8)
            Dim expectedHex8Line = (hex16Offset \ 8L) + 1L
            Dim sHex8 = win.StatusText.Text
            Dim hexStatusOk = sHex16.EndsWith("| Line " & expectedHex16Line & ", match 3 of 3", StringComparison.Ordinal) AndAlso
                              sHex8.EndsWith("| Line " & expectedHex8Line & ", match 3 of 3", StringComparison.Ordinal)

            Check("viewer:search-match-status", statusOk AndAlso hexStatusOk,
                  "s1=" & s1 & " | s2=" & s2 & " | s3=" & s3 & " | hex16=" & sHex16 & " | hex8=" & sHex8)
        Finally
            win.Close()
        End Try

        ' French group label spacing.
        Dim frWin As New TextViewerWindow("fr", Function(role) ThemePalette.FallbackBrush(role))
        Try
            Check("viewer:toolbar-groups-french",
                  frWin.FileGroupLabel.Text = "Fichier :" AndAlso
                  frWin.PageGroupLabel.Text = "Page :" AndAlso
                  frWin.MatchGroupLabel.Text = "Occurrence :" AndAlso
                  CStr(TryCast(frWin.ModeCombo.Items(0), ComboBoxItem)?.Content) = "Texte",
                  frWin.FileGroupLabel.Text & " | " & frWin.MatchGroupLabel.Text)
        Finally
            frWin.Close()
        End Try

        ' UTF-8 multibyte with BOM and UTF-16 LE with BOM.
        Dim utf8Path = Path.Combine(sampleDir, "utf8_matches.txt")
        File.WriteAllText(utf8Path, "Привет" & vbCrLf & "Привет, мир!" & vbCrLf & "Ещё мир", New UTF8Encoding(True))
        Using buf As New TextViewerBuffer(utf8Path)
            Dim m1 = buf.FindNext("мир", 0, False)
            Dim m2 = buf.FindNext("мир", m1.ByteOffset + m1.ByteLength, False)
            Dim p1 = buf.DescribeMatch(m1, "мир", False)
            Dim p2 = buf.DescribeMatch(m2, "мир", False)
            Check("viewer:search-match-status-utf8",
                  p1 IsNot Nothing AndAlso p1.LineNumber = 2 AndAlso p1.MatchIndex = 1 AndAlso p1.TotalMatches = 2 AndAlso
                  p2 IsNot Nothing AndAlso p2.LineNumber = 3 AndAlso p2.MatchIndex = 2 AndAlso p2.TotalMatches = 2,
                  String.Format("p1=({0},{1}/{2}) p2=({3},{4}/{5})",
                                p1?.LineNumber, p1?.MatchIndex, p1?.TotalMatches,
                                p2?.LineNumber, p2?.MatchIndex, p2?.TotalMatches))
        End Using

        Dim utf16Path = Path.Combine(sampleDir, "utf16_matches.txt")
        File.WriteAllText(utf16Path, "a" & vbCrLf & "b" & vbCrLf & "b", New UnicodeEncoding(False, True))
        Using buf As New TextViewerBuffer(utf16Path)
            Dim m1 = buf.FindNext("b", 0, True)
            Dim p1 = buf.DescribeMatch(m1, "b", True)
            Check("viewer:search-match-status-utf16",
                  p1 IsNot Nothing AndAlso p1.LineNumber = 2 AndAlso p1.MatchIndex = 1 AndAlso p1.TotalMatches = 2,
                  String.Format("p1=({0},{1}/{2})", p1?.LineNumber, p1?.MatchIndex, p1?.TotalMatches))
        End Using

        ' Capped count (> MaxMatchStatusCount) and large file (> MaxMatchStatusScanBytes).
        Dim cappedPath = Path.Combine(sampleDir, "capped_matches.txt")
        File.WriteAllText(cappedPath, New String("a"c, TextViewerBuffer.MaxMatchStatusCount + 25), New UTF8Encoding(False))
        Using buf As New TextViewerBuffer(cappedPath)
            Dim m1 = buf.FindNext("a", 0, True)
            Dim p1 = buf.DescribeMatch(m1, "a", True)
            Check("viewer:search-match-status-capped",
                  p1 IsNot Nothing AndAlso p1.LineNumber = 1 AndAlso p1.MatchIndex = 1 AndAlso
                  p1.TotalMatches = TextViewerBuffer.MaxMatchStatusCount AndAlso p1.TotalCapped,
                  String.Format("p1=({0},{1}/{2},cap={3})", p1?.LineNumber, p1?.MatchIndex, p1?.TotalMatches, p1?.TotalCapped))
        End Using

        Dim bigPath = Path.Combine(sampleDir, "large_status.txt")
        Dim bigLen = TextViewerBuffer.MaxMatchStatusScanBytes + 64L
        Using fs As New FileStream(bigPath, FileMode.Create, FileAccess.Write, FileShare.Read)
            fs.SetLength(bigLen)
            Dim head = Encoding.UTF8.GetBytes("HEAD_TOKEN" & vbLf)
            fs.Seek(0, SeekOrigin.Begin)
            fs.Write(head, 0, head.Length)
            Dim tail = Encoding.UTF8.GetBytes("TAIL_TOKEN")
            fs.Seek(bigLen - tail.Length, SeekOrigin.Begin)
            fs.Write(tail, 0, tail.Length)
        End Using
        Dim bigWin As New TextViewerWindow("en", Function(role) ThemePalette.FallbackBrush(role))
        Try
            bigWin.LoadFile(bigPath, ViewerMode.Text)
            bigWin.SearchBox.Text = "HEAD_TOKEN"
            bigWin.FindNextMatch()
            Dim headStatus = bigWin.StatusText.Text
            bigWin.SearchBox.Text = "TAIL_TOKEN"
            bigWin.FindNextMatch()
            Dim tailStatus = bigWin.StatusText.Text
            bigWin.SwitchMode(ViewerMode.Hex)
            Dim tailHexLine = ((bigLen - 10L) \ 16L) + 1L
            Dim tailHexStatus = bigWin.StatusText.Text
            Check("viewer:search-match-status-large-file",
                  headStatus.EndsWith("| Line 1", StringComparison.Ordinal) AndAlso
                  tailStatus.EndsWith("| Match found (large file)", StringComparison.Ordinal) AndAlso
                  tailHexStatus.EndsWith("| Line " & tailHexLine.ToString("N0", System.Globalization.CultureInfo.InvariantCulture), StringComparison.Ordinal),
                  "head=" & headStatus & " | tail=" & tailStatus & " | hex=" & tailHexStatus)
        Finally
            bigWin.Close()
        End Try
    End Sub

End Module
