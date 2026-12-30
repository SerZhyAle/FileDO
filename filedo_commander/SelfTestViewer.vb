Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Text
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Threading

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
        CheckSiblingCacheCallCounts(folder)
        CheckSpanByteSearchParityAndSpeed(folder)
        CheckAsyncInteractiveSearchAndCancel(folder)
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

    Private Function PumpUntilTask(t As Task, Optional timeoutMs As Integer = 3000) As Boolean
        If t Is Nothing OrElse t.IsCompleted Then Return True
        Dim sw = Stopwatch.StartNew()
        While Not t.IsCompleted AndAlso sw.ElapsedMilliseconds < timeoutMs
            Dim frame As New DispatcherFrame()
            Dispatcher.CurrentDispatcher.BeginInvoke(
                DispatcherPriority.Background, Sub() frame.Continue = False)
            Dispatcher.PushFrame(frame)
            If Not t.IsCompleted Then Thread.Sleep(5)
        End While
        Return t.IsCompleted
    End Function

    Private Sub CheckSiblingCacheCallCounts(folder As String)
        Dim cacheDir = Path.Combine(folder, "sibling_cache")
        Directory.CreateDirectory(cacheDir)
        Dim f1 = Path.Combine(cacheDir, "01_a.txt")
        Dim f2 = Path.Combine(cacheDir, "02_b.txt")
        Dim f3 = Path.Combine(cacheDir, "03_c.txt")
        File.WriteAllText(f1, "alpha", New UTF8Encoding(False))
        File.WriteAllText(f2, New String("B"c, 300 * 1024), New UTF8Encoding(False))
        File.WriteAllText(f3, "gamma", New UTF8Encoding(False))

        TextViewerBuffer.ResetListSiblingFilesCallCountForTest()
        Dim win As New TextViewerWindow("en", Function(role) ThemePalette.FallbackBrush(role))
        Try
            Dim loaded = win.LoadFile(f2)
            Dim afterLoad = TextViewerBuffer.ListSiblingFilesCallCount
            Dim buttonsMid = win.PrevFileButton.IsEnabled AndAlso win.NextFileButton.IsEnabled

            win.SwitchMode(ViewerMode.Hex)
            win.SetHexWidth(8)
            win.SwitchMode(ViewerMode.Binary)
            win.SwitchMode(ViewerMode.Text)
            win.SetEncoding(ViewerEncoding.Utf8)
            win.CycleEncoding()
            win.ToggleWrap()
            win.ToggleWrap()
            win.NavigateChunk(1)
            win.NavigateChunk(-1)
            Dim afterSyncs = TextViewerBuffer.ListSiblingFilesCallCount

            Dim steppedForward = win.StepFile(1)
            Dim afterStep1 = TextViewerBuffer.ListSiblingFilesCallCount
            Dim buttonsEnd = win.PrevFileButton.IsEnabled AndAlso Not win.NextFileButton.IsEnabled
            Dim blockedAtEnd = Not win.StepFile(1)
            Dim afterBlocked = TextViewerBuffer.ListSiblingFilesCallCount

            Dim steppedBack = win.StepFile(-1)
            Dim afterStep2 = TextViewerBuffer.ListSiblingFilesCallCount

            win.LoadText("mem", "hello", "src")
            Dim buttonsAfterText = Not win.PrevFileButton.IsEnabled AndAlso Not win.NextFileButton.IsEnabled
            Dim afterLoadText = TextViewerBuffer.ListSiblingFilesCallCount

            Dim ok = loaded AndAlso
                     afterLoad = 1 AndAlso buttonsMid AndAlso
                     afterSyncs = 1 AndAlso
                     steppedForward AndAlso afterStep1 = 2 AndAlso buttonsEnd AndAlso
                     blockedAtEnd AndAlso afterBlocked = 2 AndAlso
                     steppedBack AndAlso afterStep2 = 3 AndAlso
                     buttonsAfterText AndAlso afterLoadText = 3
            Check("viewer:sibling-cache-single-list", ok,
                  String.Format("load={0}, sync={1}, step1={2}, blocked={3}, step2={4}, text={5}, mid={6}, end={7}, textBtns={8}",
                                afterLoad, afterSyncs, afterStep1, afterBlocked, afterStep2, afterLoadText,
                                buttonsMid, buttonsEnd, buttonsAfterText))
        Finally
            win.Close()
        End Try
    End Sub

    Private Sub CheckSpanByteSearchParityAndSpeed(folder As String)
        Dim hay = Encoding.ASCII.GetBytes("start_mid_end")
        Dim pStart = TextViewerBuffer.IndexOfBytes(hay, Encoding.ASCII.GetBytes("start"), 0) = 0
        Dim pEnd = TextViewerBuffer.IndexOfBytes(hay, Encoding.ASCII.GetBytes("end"), 0) = hay.Length - 3
        Dim pSingle = TextViewerBuffer.IndexOfBytes(hay, Encoding.ASCII.GetBytes("_"), 0) = 5 AndAlso
                      TextViewerBuffer.LastIndexOfBytes(hay, Encoding.ASCII.GetBytes("_"), hay.Length) = 9
        Dim pMiss = TextViewerBuffer.IndexOfBytes(hay, Encoding.ASCII.GetBytes("xyz"), 0) = -1 AndAlso
                    TextViewerBuffer.LastIndexOfBytes(hay, Encoding.ASCII.GetBytes("xyz"), hay.Length) = -1
        Dim pEmpty = TextViewerBuffer.IndexOfBytes(hay, Array.Empty(Of Byte)(), 0) = -1 AndAlso
                     TextViewerBuffer.LastIndexOfBytes(hay, Array.Empty(Of Byte)(), hay.Length) = -1
        Dim pLonger = TextViewerBuffer.IndexOfBytes(hay, Encoding.ASCII.GetBytes("longer_than_haystack_text"), 0) = -1 AndAlso
                      TextViewerBuffer.LastIndexOfBytes(hay, Encoding.ASCII.GetBytes("longer_than_haystack_text"), hay.Length) = -1
        Dim pOobStart = TextViewerBuffer.IndexOfBytes(hay, Encoding.ASCII.GetBytes("end"), -1) = -1 AndAlso
                        TextViewerBuffer.IndexOfBytes(hay, Encoding.ASCII.GetBytes("end"), hay.Length - 2) = -1 AndAlso
                        TextViewerBuffer.IndexOfBytes(hay, Encoding.ASCII.GetBytes("end"), hay.Length + 5) = -1
        Dim pOobMax = TextViewerBuffer.LastIndexOfBytes(hay, Encoding.ASCII.GetBytes("start"), -1) = -1 AndAlso
                      TextViewerBuffer.LastIndexOfBytes(hay, Encoding.ASCII.GetBytes("end"), hay.Length + 5) = hay.Length - 3
        Dim overlap = Encoding.ASCII.GetBytes("aaaa")
        Dim aa = Encoding.ASCII.GetBytes("aa")
        Dim pOverlap = TextViewerBuffer.IndexOfBytes(overlap, aa, 0) = 0 AndAlso
                       TextViewerBuffer.IndexOfBytes(overlap, aa, 1) = 1 AndAlso
                       TextViewerBuffer.LastIndexOfBytes(overlap, aa, 1) = 1 AndAlso
                       TextViewerBuffer.LastIndexOfBytes(overlap, aa, 2) = 2

        Dim wordFile = Path.Combine(folder, "span_word_boundary.txt")
        Const chunkBoundary As Integer = 256 * 1024
        Dim crossNeedle = "CROSS_SPAN_KEY"
        Dim prefixLen = chunkBoundary - 4
        Dim sb As New StringBuilder(prefixLen + 128)
        sb.Append("Z"c, prefixLen)
        sb.Append(crossNeedle)
        sb.Append(" category cat concat cat")
        File.WriteAllText(wordFile, sb.ToString(), New UTF8Encoding(False))
        Dim crossOk = False
        Using buf As New TextViewerBuffer(wordFile, 64 * 1024)
            Dim mCross = buf.FindNext(crossNeedle, 0, True)
            buf.WholeWord = True
            Dim mWordFirst = buf.FindNext("cat", 0, True)
            Dim mWordLast = buf.FindPrevious("cat", buf.FileLength, True)
            Dim mWordBack = buf.FindPrevious("cat", If(mWordLast Is Nothing, 0L, mWordLast.ByteOffset), True)
            buf.WholeWord = False
            Dim mSubFirst = buf.FindNext("cat", 0, True)
            Dim firstCatPos = CLng(prefixLen + crossNeedle.Length + " category ".Length)
            Dim lastCatPos = CLng(prefixLen + crossNeedle.Length + " category cat concat ".Length)
            Dim categoryPos = CLng(prefixLen + crossNeedle.Length + " ".Length)
            crossOk = mCross IsNot Nothing AndAlso mCross.ByteOffset = prefixLen AndAlso
                      mWordFirst IsNot Nothing AndAlso mWordFirst.ByteOffset = firstCatPos AndAlso
                      mWordLast IsNot Nothing AndAlso mWordLast.ByteOffset = lastCatPos AndAlso
                      mWordBack IsNot Nothing AndAlso mWordBack.ByteOffset = firstCatPos AndAlso
                      mSubFirst IsNot Nothing AndAlso mSubFirst.ByteOffset = categoryPos
        End Using

        Check("viewer:span-byte-search-parity",
              pStart AndAlso pEnd AndAlso pSingle AndAlso pMiss AndAlso pEmpty AndAlso
              pLonger AndAlso pOobStart AndAlso pOobMax AndAlso pOverlap AndAlso crossOk,
              String.Format("s={0} e={1} 1={2} m={3} emp={4} lng={5} oobS={6} oobM={7} ov={8} cross={9}",
                            pStart, pEnd, pSingle, pMiss, pEmpty, pLonger, pOobStart, pOobMax, pOverlap, crossOk))

        ' 4 MB scan speed (median of 5 runs after warm-up).
        Const size4Mb As Integer = 4 * 1024 * 1024
        Dim fwdBuf(size4Mb - 1) As Byte
        Dim revBuf(size4Mb - 1) As Byte
        Array.Fill(fwdBuf, CByte(AscW("A"c)))
        Array.Fill(revBuf, CByte(AscW("A"c)))
        Dim needle4 = Encoding.ASCII.GetBytes("NEEDLE_4MB_X")
        Dim fwdExpected = size4Mb - needle4.Length
        Array.Copy(needle4, 0, fwdBuf, fwdExpected, needle4.Length)
        Array.Copy(needle4, 0, revBuf, 0, needle4.Length)

        Dim warmFwd = TextViewerBuffer.IndexOfBytes(fwdBuf, needle4, 0)
        Dim warmRev = TextViewerBuffer.LastIndexOfBytes(revBuf, needle4, size4Mb - 1)
        Dim fwdTimes(4) As Double
        Dim revTimes(4) As Double
        Dim sw As New Stopwatch()
        Dim fwdOk = (warmFwd = fwdExpected)
        Dim revOk = (warmRev = 0)
        For i = 0 To 4
            sw.Restart()
            Dim idxF = TextViewerBuffer.IndexOfBytes(fwdBuf, needle4, 0)
            sw.Stop()
            fwdTimes(i) = sw.Elapsed.TotalMilliseconds
            If idxF <> fwdExpected Then fwdOk = False

            sw.Restart()
            Dim idxR = TextViewerBuffer.LastIndexOfBytes(revBuf, needle4, size4Mb - 1)
            sw.Stop()
            revTimes(i) = sw.Elapsed.TotalMilliseconds
            If idxR <> 0 Then revOk = False
        Next
        Array.Sort(fwdTimes)
        Array.Sort(revTimes)
        Dim fwdMed = fwdTimes(2)
        Dim revMed = revTimes(2)
        Check("viewer:span-byte-search-4mb-speed",
              fwdOk AndAlso revOk AndAlso fwdMed < 1.0 AndAlso revMed < 1.0,
              String.Format("fwdMed={0:F3}ms revMed={1:F3}ms fwdOk={2} revOk={3}", fwdMed, revMed, fwdOk, revOk))
    End Sub

    Private Sub CheckAsyncInteractiveSearchAndCancel(folder As String)
        Dim asyncDir = Path.Combine(folder, "async_search")
        Directory.CreateDirectory(asyncDir)
        Dim fileA = Path.Combine(asyncDir, "async_a.txt")
        Dim fileB = Path.Combine(asyncDir, "async_b.txt")
        File.WriteAllText(fileA,
                          "alpha line" & vbLf &
                          "FIRST_TOKEN here" & vbLf &
                          "middle line" & vbLf &
                          "FIRST_TOKEN again" & vbLf &
                          "SECOND_TOKEN tail",
                          New UTF8Encoding(False))
        File.WriteAllText(fileB, "OTHER_FILE_TEXT", New UTF8Encoding(False))

        Dim uiThreadId = Thread.CurrentThread.ManagedThreadId
        Dim win As New TextViewerWindow("en", Function(role) ThemePalette.FallbackBrush(role))
        Try
            win.LoadFile(fileA)
            win.SearchBox.Text = "FIRST_TOKEN"

            Dim h1 = win.HandleViewerKey(Key.Enter, ModifierKeys.None, True)
            Dim t1Done = PumpUntilTask(win.ActiveSearchTask)
            Dim ok1 = h1 AndAlso t1Done AndAlso win.LastMatch IsNot Nothing AndAlso
                      win.ContentView.SelectedText = "FIRST_TOKEN" AndAlso
                      win.StatusText.Text.Contains("Line 2") AndAlso
                      win.LastSearchWorkerThreadId > 0 AndAlso win.LastSearchWorkerThreadId <> uiThreadId

            Dim h2 = win.HandleViewerKey(Key.F3, ModifierKeys.None, False)
            Dim t2Done = PumpUntilTask(win.ActiveSearchTask)
            Dim ok2 = h2 AndAlso t2Done AndAlso win.LastMatch IsNot Nothing AndAlso
                      win.StatusText.Text.Contains("Line 4") AndAlso
                      win.LastSearchWorkerThreadId <> uiThreadId

            Dim h3 = win.HandleViewerKey(Key.F3, ModifierKeys.Shift, False)
            Dim t3Done = PumpUntilTask(win.ActiveSearchTask)
            Dim ok3 = h3 AndAlso t3Done AndAlso win.LastMatch IsNot Nothing AndAlso
                      win.StatusText.Text.Contains("Line 2") AndAlso
                      win.LastSearchWorkerThreadId <> uiThreadId

            win.FindNextButton.RaiseEvent(New RoutedEventArgs(Button.ClickEvent))
            Dim t4Done = PumpUntilTask(win.ActiveSearchTask)
            Dim ok4 = t4Done AndAlso win.LastMatch IsNot Nothing AndAlso
                      win.StatusText.Text.Contains("Line 4") AndAlso
                      win.LastSearchWorkerThreadId <> uiThreadId

            Check("viewer:async-search-off-ui", ok1 AndAlso ok2 AndAlso ok3 AndAlso ok4,
                  String.Format("ok1={0} ok2={1} ok3={2} ok4={3} uiTid={4} workerTid={5}",
                                ok1, ok2, ok3, ok4, uiThreadId, win.LastSearchWorkerThreadId))

            ' Cancellation on LoadFile switch.
            Dim entered1 As New ManualResetEventSlim(False)
            win.BeforeBackgroundSearchForTest = Sub(tok)
                                                    entered1.Set()
                                                    tok.WaitHandle.WaitOne(2000)
                                                End Sub
            win.HandleViewerKey(Key.F3, ModifierKeys.None, False)
            Dim oldTask1 = win.ActiveSearchTask
            Dim started1 = entered1.Wait(2000)
            win.LoadFile(fileB)
            Dim done1 = PumpUntilTask(oldTask1)
            Dim cancelLoadOk = started1 AndAlso done1 AndAlso
                               String.Equals(win.CurrentFilePath, fileB, StringComparison.OrdinalIgnoreCase) AndAlso
                               win.LastMatch Is Nothing

            ' Cancellation on LoadText.
            Dim entered2 As New ManualResetEventSlim(False)
            win.BeforeBackgroundSearchForTest = Sub(tok)
                                                    entered2.Set()
                                                    tok.WaitHandle.WaitOne(2000)
                                                End Sub
            win.HandleViewerKey(Key.F3, ModifierKeys.None, False)
            Dim oldTask2 = win.ActiveSearchTask
            Dim started2 = entered2.Wait(2000)
            win.LoadText("Inline", "plain")
            Dim done2 = PumpUntilTask(oldTask2)
            Dim cancelTextOk = started2 AndAlso done2 AndAlso win.LastMatch Is Nothing

            ' Cancellation on Close.
            win.BeforeBackgroundSearchForTest = Nothing
            win.LoadFile(fileA)
            Dim entered3 As New ManualResetEventSlim(False)
            win.BeforeBackgroundSearchForTest = Sub(tok)
                                                    entered3.Set()
                                                    tok.WaitHandle.WaitOne(2000)
                                                End Sub
            win.HandleViewerKey(Key.F3, ModifierKeys.None, False)
            Dim oldTask3 = win.ActiveSearchTask
            Dim started3 = entered3.Wait(2000)
            win.Close()
            Dim done3 = PumpUntilTask(oldTask3)
            Dim cancelCloseOk = started3 AndAlso done3 AndAlso win.Buffer Is Nothing

            Check("viewer:async-search-cancel", cancelLoadOk AndAlso cancelTextOk AndAlso cancelCloseOk,
                  String.Format("load={0} text={1} close={2}", cancelLoadOk, cancelTextOk, cancelCloseOk))
        Finally
            win.BeforeBackgroundSearchForTest = Nothing
            win.Close()
        End Try

        ' Stream lock safety under concurrent ReadWindow + FindNext + Dispose.
        Dim lockFile = Path.Combine(asyncDir, "stream_lock.txt")
        Const lockSize As Integer = 1024 * 1024
        Dim lockBytes(lockSize - 1) As Byte
        Array.Fill(lockBytes, CByte(AscW("X"c)))
        Dim lockNeedle = Encoding.ASCII.GetBytes("NEEDLE_LOCK")
        Array.Copy(lockNeedle, 0, lockBytes, lockSize - lockNeedle.Length - 1, lockNeedle.Length)
        File.WriteAllBytes(lockFile, lockBytes)

        Dim badEx As Exception = Nothing
        Dim foundCount = 0
        Using buf As New TextViewerBuffer(lockFile, 16 * 1024)
            Dim stopSearch = False
            Dim searchTask = Task.Run(Sub()
                                          Try
                                              While Not Volatile.Read(stopSearch)
                                                  Dim m = buf.FindNext("NEEDLE_LOCK", 0, True)
                                                  If m IsNot Nothing AndAlso m.ByteOffset = lockSize - lockNeedle.Length - 1 Then
                                                      Interlocked.Increment(foundCount)
                                                  End If
                                              End While
                                          Catch ex As Exception
                                              Interlocked.CompareExchange(badEx, ex, Nothing)
                                          End Try
                                      End Sub)
            For i = 0 To 19
                Dim offset = If((i Mod 2) = 0, 0L, CLng(lockSize \ 2))
                Dim page = buf.ReadWindow(offset)
                If page.BytesRead <= 0 Then badEx = New InvalidOperationException("Empty ReadWindow during concurrent search.")
            Next
            Volatile.Write(stopSearch, True)
            searchTask.Wait(3000)
            buf.Dispose()
        End Using

        ' Dispose race: only clean return or ObjectDisposedException is allowed.
        Dim disposeBadEx As Exception = Nothing
        Dim raceBuf As New TextViewerBuffer(lockFile, 16 * 1024)
        Dim raceTask = Task.Run(Sub()
                                    For i = 0 To 19
                                        Try
                                            raceBuf.FindNext("NEEDLE_LOCK", 0, True)
                                        Catch ex As ObjectDisposedException
                                            Exit For
                                        Catch ex As Exception
                                            Interlocked.CompareExchange(disposeBadEx, ex, Nothing)
                                            Exit For
                                        End Try
                                    Next
                                End Sub)
        Thread.Sleep(5)
        raceBuf.Dispose()
        Dim raceFinished = raceTask.Wait(3000)
        Check("viewer:stream-lock-concurrent",
              badEx Is Nothing AndAlso disposeBadEx Is Nothing AndAlso foundCount > 0 AndAlso raceFinished,
              String.Format("found={0} bad={1} disposeBad={2} finished={3}",
                            foundCount, If(badEx?.GetType().Name, "none"),
                            If(disposeBadEx?.GetType().Name, "none"), raceFinished))
    End Sub

End Module
