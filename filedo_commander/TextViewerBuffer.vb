Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Net
Imports System.Text
Imports System.Text.RegularExpressions
Imports System.Threading

' Manual or automatic text encoding choice for the read-only viewer (FILEDO-0710).
Public Enum ViewerEncoding
    Auto = 0
    Utf8 = 1
    Utf16Le = 2
    Utf16Be = 3
    Windows1251 = 4
    Windows1252 = 5
    Ascii = 6
End Enum

' View modes follow Total Commander Lister digits 1..7 (no destination moves).
Public Enum ViewerMode
    Text = 1
    Binary = 2
    Hex = 3
    ImageInfo = 4
    HtmlPlain = 5
    UnicodeUtf16 = 6
    Utf8Text = 7
End Enum

' Byte-range search match produced by TextViewerBuffer's chunked streaming search.
Public NotInheritable Class ViewerMatch
    Public ReadOnly Property ByteOffset As Long
    Public ReadOnly Property ByteLength As Integer

    Public Sub New(byteOffset As Long, byteLength As Integer)
        Me.ByteOffset = byteOffset
        Me.ByteLength = byteLength
    End Sub
End Class

' Human-readable 1-based line and match position for a search match (FILEDO-0888).
Public NotInheritable Class ViewerMatchPosition
    Public ReadOnly Property LineNumber As Long
    Public ReadOnly Property MatchIndex As Integer
    Public ReadOnly Property TotalMatches As Integer
    Public ReadOnly Property TotalCapped As Boolean

    Public Sub New(lineNumber As Long, matchIndex As Integer, totalMatches As Integer,
                   Optional totalCapped As Boolean = False)
        Me.LineNumber = lineNumber
        Me.MatchIndex = matchIndex
        Me.TotalMatches = totalMatches
        Me.TotalCapped = totalCapped
    End Sub

    Public ReadOnly Property HasLine As Boolean
        Get
            Return LineNumber > 0
        End Get
    End Property

    Public ReadOnly Property HasMatchCounts As Boolean
        Get
            Return MatchIndex > 0 AndAlso TotalMatches >= MatchIndex
        End Get
    End Property
End Class

' One bounded rendered window from the file stream.
Public NotInheritable Class ViewerWindowPage
    Public ReadOnly Property StartOffset As Long
    Public ReadOnly Property EndOffset As Long
    Public ReadOnly Property BytesRead As Integer
    Public ReadOnly Property Text As String
    Public ReadOnly Property HighlightStart As Integer
    Public ReadOnly Property HighlightLength As Integer
    Public ReadOnly Property Mode As ViewerMode
    Public ReadOnly Property EffectiveEncoding As ViewerEncoding
    Public ReadOnly Property EncodingName As String
    ' The line breaks of Text that are not in the file, in order; Nothing when there are none.
    Friend Property AddedBreaks As List(Of Integer)

    ' A part of Text as the file has it, without the breaks added to show it.
    Friend Function WithoutAddedBreaks(start As Integer, length As Integer) As String
        Dim part = Text.Substring(start, length)
        If AddedBreaks Is Nothing OrElse AddedBreaks.Count = 0 Then Return part
        Dim sb As New StringBuilder(part)
        For i = AddedBreaks.Count - 1 To 0 Step -1
            If AddedBreaks(i) >= start AndAlso AddedBreaks(i) < start + length Then sb.Remove(AddedBreaks(i) - start, 1)
        Next
        Return sb.ToString()
    End Function

    Public Sub New(startOffset As Long, endOffset As Long, bytesRead As Integer, text As String,
                   highlightStart As Integer, highlightLength As Integer, mode As ViewerMode,
                   effectiveEncoding As ViewerEncoding, encodingName As String)
        Me.StartOffset = startOffset
        Me.EndOffset = endOffset
        Me.BytesRead = bytesRead
        Me.Text = text
        Me.HighlightStart = highlightStart
        Me.HighlightLength = highlightLength
        Me.Mode = mode
        Me.EffectiveEncoding = effectiveEncoding
        Me.EncodingName = encodingName
    End Sub
End Class

' Fast windowed random-access read-only file buffer (FILEDO-0710, phase P05 of FILEDO-0384).
' Opens with FileShare.ReadWrite Or FileShare.Delete so open files never block FileDO jobs
' or external editors. Keeps memory bounded to a single window chunk even on gigabyte files.
Public NotInheritable Class TextViewerBuffer
    Implements IDisposable

    Public Const DefaultWindowSize As Integer = 256 * 1024
    Public Const MinWindowSize As Integer = 1024
    Public Const DefaultHexBytesPerLine As Integer = 16
    Public Const DefaultBinaryWidth As Integer = 80
    ' WPF lays out one line of a hundred thousand characters for many seconds with the window not answering
    ' (a file on one line, or bytes read as UTF-16), so a longer line is shown in pieces of this length.
    Public Const MaxShownLine As Integer = 4000
    Public Const MaxMatchStatusScanBytes As Long = 8L * 1024L * 1024L
    Public Const MaxMatchStatusCount As Integer = 10000
    Private Const SearchChunkSize As Integer = 256 * 1024

    Private Shared _codePagesRegistered As Boolean
    Private Shared ReadOnly CodePagesLock As New Object()

    Private ReadOnly _stream As FileStream
    Private ReadOnly _streamLock As New Object()
    Private _disposed As Boolean
    Private _cacheOffset As Long = -1
    Private _cacheData As Byte() = Array.Empty(Of Byte)()
    Private _cacheLength As Integer
    Private _totalBytesRead As Long
    Private Shared _listSiblingCalls As Integer

    Public ReadOnly Property FilePath As String
    Public ReadOnly Property FileLength As Long
    Public ReadOnly Property WindowSize As Integer
    Public ReadOnly Property DetectedEncoding As ViewerEncoding
    Public ReadOnly Property BomLength As Integer

    Public Property CurrentOffset As Long
    Public Property SelectedEncoding As ViewerEncoding = ViewerEncoding.Auto
    Public Property Mode As ViewerMode = ViewerMode.Text
    Public Property HexBytesPerLine As Integer = DefaultHexBytesPerLine
    Public Property WrapWidth As Integer
    ' Settings > Viewer (FILEDO-0384): the encoding of a file whose own cannot be told, and whole-word search.
    Public Property FallbackEncoding As ViewerEncoding = ViewerEncoding.Auto
    Public Property WholeWord As Boolean

    Private ReadOnly _encodingIsGuess As Boolean
    ' The size of a page read shorter than the window; 0 for a usual one.
    Private _pageBytes As Integer

    Public ReadOnly Property PageSize As Integer
        Get
            Return If(_pageBytes > 0, _pageBytes, WindowSize)
        End Get
    End Property

    Public ReadOnly Property TotalBytesRead As Long
        Get
            SyncLock _streamLock
                Return _totalBytesRead
            End SyncLock
        End Get
    End Property

    Friend Shared ReadOnly Property ListSiblingFilesCallCount As Integer
        Get
            Return Volatile.Read(_listSiblingCalls)
        End Get
    End Property

    Friend Shared Sub ResetListSiblingFilesCallCountForTest()
        Volatile.Write(_listSiblingCalls, 0)
    End Sub

    Shared Sub New()
        EnsureCodePages()
    End Sub

    Private Shared Sub EnsureCodePages()
        If _codePagesRegistered Then Return
        SyncLock CodePagesLock
            If _codePagesRegistered Then Return
            Try
                Encoding.RegisterProvider(CodePagesEncodingProvider.Instance)
            Catch
                ' Keep running with UTF-8 / UTF-16 / Latin1 if code pages provider is unavailable.
            End Try
            _codePagesRegistered = True
        End SyncLock
    End Sub

    Public Sub New(filePath As String, Optional windowSize As Integer = DefaultWindowSize)
        If String.IsNullOrWhiteSpace(filePath) Then Throw New ArgumentException("File path is required.", NameOf(filePath))
        EnsureCodePages()
        Me.FilePath = Path.GetFullPath(filePath)
        Me.WindowSize = Math.Max(MinWindowSize, windowSize)
        _stream = New FileStream(Me.FilePath, FileMode.Open, FileAccess.Read,
                                 FileShare.ReadWrite Or FileShare.Delete, 4096, FileOptions.RandomAccess)
        FileLength = _stream.Length

        Dim sampleSize = CInt(Math.Min(FileLength, CLng(Math.Min(Me.WindowSize, 64 * 1024))))
        Dim sample = ReadFromStream(0, sampleSize)
        Dim bom As Integer = 0
        DetectedEncoding = DetectEncoding(sample, sample.Length, bom)
        BomLength = bom
        _encodingIsGuess = bom = 0 AndAlso sample.Length > 0 AndAlso
            (DetectedEncoding = ViewerEncoding.Windows1251 OrElse DetectedEncoding = ViewerEncoding.Windows1252 OrElse
             Not QuickViewContent.IsLikelyTextSample(sample, sample.Length, DetectedEncoding))
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        SyncLock _streamLock
            If _disposed Then Return
            _disposed = True
            _stream.Dispose()
        End SyncLock
    End Sub

    Public Function EffectiveEncoding() As ViewerEncoding
        If Mode = ViewerMode.UnicodeUtf16 Then Return ViewerEncoding.Utf16Le
        If Mode = ViewerMode.Utf8Text Then Return ViewerEncoding.Utf8
        If SelectedEncoding = ViewerEncoding.Auto Then
            Return If(_encodingIsGuess AndAlso FallbackEncoding <> ViewerEncoding.Auto, FallbackEncoding, DetectedEncoding)
        End If
        Return SelectedEncoding
    End Function

    Public Shared Function EncodingDisplayName(enc As ViewerEncoding) As String
        Select Case enc
            Case ViewerEncoding.Auto : Return "Auto"
            Case ViewerEncoding.Utf8 : Return "UTF-8"
            Case ViewerEncoding.Utf16Le : Return "UTF-16 LE"
            Case ViewerEncoding.Utf16Be : Return "UTF-16 BE"
            Case ViewerEncoding.Windows1251 : Return "Windows-1251"
            Case ViewerEncoding.Windows1252 : Return "Windows-1252"
            Case ViewerEncoding.Ascii : Return "ASCII"
            Case Else : Return enc.ToString()
        End Select
    End Function

    Public Shared Function ResolveEncoding(enc As ViewerEncoding) As Encoding
        EnsureCodePages()
        Select Case enc
            Case ViewerEncoding.Utf8 : Return New UTF8Encoding(False, False)
            Case ViewerEncoding.Utf16Le : Return New UnicodeEncoding(False, False, False)
            Case ViewerEncoding.Utf16Be : Return New UnicodeEncoding(True, False, False)
            Case ViewerEncoding.Windows1251 : Return GetCodePageEncoding(1251)
            Case ViewerEncoding.Windows1252 : Return GetCodePageEncoding(1252)
            Case ViewerEncoding.Ascii : Return Encoding.ASCII
            Case Else : Return New UTF8Encoding(False, False)
        End Select
    End Function

    Private Shared Function GetCodePageEncoding(codePage As Integer) As Encoding
        Try
            Return Encoding.GetEncoding(codePage)
        Catch
            Return Encoding.Latin1
        End Try
    End Function

    ' Detects BOM, UTF-16 null-byte pattern, valid UTF-8, pure ASCII, Windows-1251 vs Windows-1252.
    Public Shared Function DetectEncoding(sample As Byte(), length As Integer, ByRef bomLength As Integer) As ViewerEncoding
        bomLength = 0
        If sample Is Nothing OrElse length <= 0 Then Return ViewerEncoding.Utf8
        Dim n = Math.Min(sample.Length, length)

        If n >= 3 AndAlso sample(0) = &HEF AndAlso sample(1) = &HBB AndAlso sample(2) = &HBF Then
            bomLength = 3
            Return ViewerEncoding.Utf8
        End If
        If n >= 2 AndAlso sample(0) = &HFF AndAlso sample(1) = &HFE Then
            bomLength = 2
            Return ViewerEncoding.Utf16Le
        End If
        If n >= 2 AndAlso sample(0) = &HFE AndAlso sample(1) = &HFF Then
            bomLength = 2
            Return ViewerEncoding.Utf16Be
        End If

        ' Check UTF-16 without BOM using even/odd zero-byte imbalance.
        If n >= 4 Then
            Dim evenZero As Integer = 0
            Dim oddZero As Integer = 0
            Dim pairs = n \ 2
            For i = 0 To pairs * 2 - 1 Step 2
                If sample(i) = 0 Then evenZero += 1
                If sample(i + 1) = 0 Then oddZero += 1
            Next
            If oddZero > pairs * 0.3 AndAlso evenZero < pairs * 0.05 Then Return ViewerEncoding.Utf16Le
            If evenZero > pairs * 0.3 AndAlso oddZero < pairs * 0.05 Then Return ViewerEncoding.Utf16Be
        End If

        ' Check strict UTF-8 validity and presence of high bytes.
        Dim hasHigh As Boolean = False
        Dim hasMultiByteUtf8 As Boolean = False
        Dim validUtf8 As Boolean = True
        Dim idx As Integer = 0
        While idx < n
            Dim b = sample(idx)
            If b < &H80 Then
                idx += 1
            Else
                hasHigh = True
                Dim need As Integer
                If (b And &HE0) = &HC0 AndAlso b >= &HC2 Then
                    need = 1
                ElseIf (b And &HF0) = &HE0 Then
                    need = 2
                ElseIf (b And &HF8) = &HF0 AndAlso b <= &HF4 Then
                    need = 3
                Else
                    validUtf8 = False
                    Exit While
                End If
                If idx + need >= n Then
                    ' Truncated multi-byte sequence at sample end does not disqualify UTF-8.
                    For k = 1 To n - 1 - idx
                        If (sample(idx + k) And &HC0) <> &H80 Then
                            validUtf8 = False
                            Exit For
                        End If
                    Next
                    Exit While
                End If
                For k = 1 To need
                    If (sample(idx + k) And &HC0) <> &H80 Then
                        validUtf8 = False
                        Exit While
                    End If
                Next
                hasMultiByteUtf8 = True
                idx += need + 1
            End If
        End While

        If Not hasHigh Then Return ViewerEncoding.Ascii
        If validUtf8 AndAlso hasMultiByteUtf8 Then Return ViewerEncoding.Utf8

        ' Distinguish Windows-1251 (runs of Cyrillic letters in 0xC0..0xFF) from Windows-1252.
        Dim highCount As Integer = 0
        Dim highPairs As Integer = 0
        Dim isolatedHigh As Integer = 0
        Dim cyrillicMarkers As Integer = 0
        For i = 0 To n - 1
            Dim b = sample(i)
            If b >= &HC0 Then
                highCount += 1
                Dim prevHigh = (i > 0 AndAlso sample(i - 1) >= &HC0)
                Dim nextHigh = (i + 1 < n AndAlso sample(i + 1) >= &HC0)
                If nextHigh Then highPairs += 1
                If Not prevHigh AndAlso Not nextHigh Then isolatedHigh += 1
            ElseIf b = &HA8 OrElse b = &HB8 OrElse b = &HAF OrElse b = &HBF OrElse b = &HB2 OrElse b = &HB3 OrElse b = &HAA OrElse b = &HBA Then
                Dim nearHigh = (i > 0 AndAlso sample(i - 1) >= &HC0) OrElse (i + 1 < n AndAlso sample(i + 1) >= &HC0)
                If nearHigh Then cyrillicMarkers += 1
            End If
        Next
        If cyrillicMarkers > 0 OrElse (highPairs >= 2 AndAlso highPairs >= isolatedHigh) Then
            Return ViewerEncoding.Windows1251
        End If
        Return ViewerEncoding.Windows1252
    End Function

    Public Function ReadWindow(offset As Long, Optional highlightMatch As ViewerMatch = Nothing,
                               Optional highlightQuery As String = Nothing,
                               Optional caseSensitive As Boolean = False,
                               Optional lang As String = "en",
                               Optional maxBytes As Integer = Integer.MaxValue) As ViewerWindowPage
        ThrowIfDisposed()
        Dim clamped As Long = If(FileLength <= 0, 0L, Math.Max(0L, Math.Min(offset, FileLength - 1L)))
        Dim effEnc = EffectiveEncoding()
        If (effEnc = ViewerEncoding.Utf16Le OrElse effEnc = ViewerEncoding.Utf16Be) AndAlso
           Mode <> ViewerMode.Hex AndAlso Mode <> ViewerMode.Binary AndAlso Mode <> ViewerMode.ImageInfo AndAlso
           clamped > 0 AndAlso (clamped Mod 2L) = 1L Then
            clamped -= 1L
        ElseIf maxBytes < WindowSize AndAlso effEnc = ViewerEncoding.Utf8 AndAlso clamped > 0 Then
            clamped += ReadFromStream(clamped, 3).TakeWhile(Function(b) (b And &HC0) = &H80).Count()
        End If
        CurrentOffset = clamped

        Dim wantLen = CInt(Math.Min(CLng(Math.Min(WindowSize, maxBytes)), Math.Max(0L, FileLength - clamped)))
        Dim data = ReadRangeCached(clamped, wantLen)
        Dim bytesRead = data.Length
        If maxBytes < WindowSize AndAlso effEnc = ViewerEncoding.Utf8 Then bytesRead = WholeUtf8Length(data)
        _pageBytes = If(maxBytes < WindowSize, bytesRead, 0)
        Dim endOffset = clamped + bytesRead
        Dim encName = EncodingDisplayName(effEnc)

        If Mode = ViewerMode.Hex Then
            Dim hexWidth = ClampHexWidth(HexBytesPerLine)
            Dim hexText = FormatHex(data, bytesRead, clamped, hexWidth)
            Dim hiStart = -1
            Dim hiLen = 0
            If highlightMatch IsNot Nothing Then
                ComputeHexHighlight(highlightMatch, clamped, bytesRead, hexWidth, clamped + bytesRead > &HFFFFFFFFL, hiStart, hiLen)
            End If
            Return New ViewerWindowPage(clamped, endOffset, bytesRead, hexText, hiStart, hiLen, Mode, effEnc, encName)
        End If

        If Mode = ViewerMode.Binary Then
            Dim binWidth = If(WrapWidth > 0, WrapWidth, DefaultBinaryWidth)
            Dim binText = FormatBinary(data, bytesRead, binWidth)
            Dim hiStart = -1
            Dim hiLen = 0
            If highlightMatch IsNot Nothing Then
                ComputeBinaryHighlight(highlightMatch, clamped, bytesRead, binWidth, hiStart, hiLen)
            End If
            Return New ViewerWindowPage(clamped, endOffset, bytesRead, binText, hiStart, hiLen, Mode, effEnc, encName)
        End If

        If Mode = ViewerMode.ImageInfo Then
            Dim previewLen = Math.Min(bytesRead, 64)
            Dim formatName = DetectImageSignature(data, bytesRead, lang)
            Dim hexHead = FormatHex(data, previewLen, clamped, 16)
            Dim info = String.Format(CommanderText.T("viewer.image.header", lang),
                                     Path.GetFileName(FilePath),
                                     FileLength.ToString("N0", CultureInfo.InvariantCulture),
                                     formatName,
                                     previewLen,
                                     hexHead)
            Return New ViewerWindowPage(clamped, endOffset, bytesRead, info, -1, 0, Mode, effEnc, encName)
        End If

        Dim skipBom = 0
        If clamped = 0 AndAlso BomLength > 0 AndAlso effEnc = DetectedEncoding AndAlso bytesRead >= BomLength Then
            skipBom = BomLength
        End If
        Dim enc = ResolveEncoding(effEnc)
        Dim decodeLen = bytesRead - skipBom
        Dim rawText = If(decodeLen <= 0, "", SanitizeControlNulls(enc.GetString(data, skipBom, decodeLen)))

        Dim rendered As String
        If Mode = ViewerMode.HtmlPlain Then
            rendered = StripHtml(rawText)
        Else
            rendered = rawText
        End If

        Dim hiStartText = -1
        Dim hiLenText = 0
        If highlightMatch IsNot Nothing AndAlso Mode <> ViewerMode.HtmlPlain Then
            Dim relStart = highlightMatch.ByteOffset - (clamped + skipBom)
            If relStart >= 0 AndAlso relStart < decodeLen Then
                Dim safeLen = CInt(Math.Min(CLng(highlightMatch.ByteLength), decodeLen - relStart))
                hiStartText = enc.GetCharCount(data, skipBom, CInt(relStart))
                hiLenText = enc.GetCharCount(data, skipBom + CInt(relStart), safeLen)
            End If
        End If

        If hiStartText < 0 AndAlso Not String.IsNullOrEmpty(highlightQuery) AndAlso Mode = ViewerMode.HtmlPlain Then
            Dim comp = If(caseSensitive, StringComparison.Ordinal, StringComparison.OrdinalIgnoreCase)
            Dim found = rendered.IndexOf(highlightQuery, comp)
            If found >= 0 Then
                hiStartText = found
                hiLenText = highlightQuery.Length
            End If
        End If

        Dim added As List(Of Integer) = Nothing
        Dim wrapAt = If(WrapWidth > 0, WrapWidth, If(HasLongerLine(rendered, MaxShownLine), MaxShownLine, 0))
        If wrapAt > 0 Then
            Dim beforeWrap = rendered
            rendered = WrapText(beforeWrap, wrapAt)
            added = AddedBreaks(beforeWrap, rendered)
            If hiStartText >= 0 AndAlso hiLenText > 0 Then
                Dim lastChar = WrappedIndex(beforeWrap, added, hiStartText + hiLenText - 1)
                hiStartText = WrappedIndex(beforeWrap, added, hiStartText)
                hiLenText = lastChar - hiStartText + 1
            End If
        End If

        Return New ViewerWindowPage(clamped, endOffset, bytesRead, rendered, hiStartText, hiLenText, Mode, effEnc, encName) With {.AddedBreaks = added}
    End Function

    ' Chinese, Japanese or Korean text - or bytes that only look like it, read as UTF-16.
    Friend Shared Function IsMostlyWide(text As String) As Boolean
        Dim sample = Math.Min(text.Length, MaxShownLine)
        Dim wide = 0
        For i = 0 To sample - 1
            If AscW(text(i)) >= &H2E80 Then wide += 1
        Next
        Return wide * 4 > sample
    End Function

    Private Shared Function HasLongerLine(text As String, limit As Integer) As Boolean
        Dim start = 0
        While text.Length - start > limit
            Dim lineEnd = text.IndexOfAny({ControlChars.Lf, ControlChars.Cr}, start, limit + 1)
            If lineEnd < 0 Then Return True
            start = lineEnd + 1
        End While
        Return False
    End Function

    ' Where WrapText put line breaks of its own, as places in the wrapped text, in order.
    Private Shared Function AddedBreaks(input As String, wrapped As String) As List(Of Integer)
        Dim added As New List(Of Integer)()
        Dim source = 0
        For target = 0 To wrapped.Length - 1
            If source + 1 < input.Length AndAlso input(source) = ControlChars.Cr AndAlso input(source + 1) = ControlChars.Lf Then source += 1
            If wrapped(target) = ControlChars.Lf AndAlso
               (source >= input.Length OrElse (input(source) <> ControlChars.Lf AndAlso input(source) <> ControlChars.Cr)) Then
                added.Add(target)
            Else
                source += 1
            End If
        Next
        Return added
    End Function

    ' The place of a character of the text after WrapText: CR LF became LF, and breaks were added.
    Private Shared Function WrappedIndex(input As String, added As List(Of Integer), index As Integer) As Integer
        Dim place = index
        For i = 0 To Math.Min(index, input.Length - 1) - 1
            If input(i) = ControlChars.Cr AndAlso input(i + 1) = ControlChars.Lf Then place -= 1
        Next
        For Each b In added
            If b > place Then Exit For
            place += 1
        Next
        Return place
    End Function

    ' The bytes up to the last whole character, so the next page starts with a whole one.
    Private Shared Function WholeUtf8Length(data As Byte()) As Integer
        For i = data.Length - 1 To Math.Max(0, data.Length - 4) Step -1
            Dim b = data(i)
            If (b And &HC0) = &H80 Then Continue For
            Dim need = If(b >= &HF0, 4, If(b >= &HE0, 3, If(b >= &HC0, 2, 1)))
            Return If(i + need > data.Length, i, data.Length)
        Next
        Return data.Length
    End Function

    Public Function NextPageOffset() As Long
        If _pageBytes > 0 Then Return If(CurrentOffset + _pageBytes < FileLength, CurrentOffset + _pageBytes, CurrentOffset)
        If FileLength <= WindowSize Then Return 0L
        Dim candidate = CurrentOffset + WindowSize
        Dim maxStart = Math.Max(0L, FileLength - WindowSize)
        Return Math.Min(candidate, maxStart)
    End Function

    Public Function PreviousPageOffset() As Long
        Return Math.Max(0L, CurrentOffset - WindowSize)
    End Function

    Public Shared Function ClampHexWidth(bytesPerLine As Integer) As Integer
        If bytesPerLine < 4 Then Return 4
        If bytesPerLine > 64 Then Return 64
        Return bytesPerLine
    End Function

    ' Formats raw bytes as offset + hex bytes + printable ASCII column.
    Public Shared Function FormatHex(data As Byte(), length As Integer, baseOffset As Long,
                                     Optional bytesPerLine As Integer = DefaultHexBytesPerLine) As String
        If data Is Nothing OrElse length <= 0 Then Return ""
        Dim n = Math.Min(data.Length, length)
        Dim width = ClampHexWidth(bytesPerLine)
        Dim wideOffset = (baseOffset + n > &HFFFFFFFFL)
        Dim sb As New StringBuilder((n \ width + 1) * (width * 4 + 24))
        Dim half = width \ 2
        For row = 0 To n - 1 Step width
            If row > 0 Then sb.Append(vbLf)
            sb.Append((baseOffset + row).ToString(If(wideOffset, "X12", "X8"), CultureInfo.InvariantCulture))
            sb.Append(": ")
            Dim rowLen = Math.Min(width, n - row)
            For col = 0 To width - 1
                If col = half AndAlso width >= 8 Then sb.Append(" "c)
                If col < rowLen Then
                    sb.Append(data(row + col).ToString("X2", CultureInfo.InvariantCulture))
                    sb.Append(" "c)
                Else
                    sb.Append("   ")
                End If
            Next
            sb.Append(" "c)
            For col = 0 To rowLen - 1
                Dim b = data(row + col)
                sb.Append(If(b >= 32 AndAlso b < 127, ChrW(b), "."c))
            Next
        Next
        Return sb.ToString()
    End Function

    Private Shared Function FormatBinary(data As Byte(), length As Integer, width As Integer) As String
        If data Is Nothing OrElse length <= 0 Then Return ""
        Dim n = Math.Min(data.Length, length)
        Dim lineWidth = Math.Max(16, width)
        Dim sb As New StringBuilder(n + (n \ lineWidth) + 8)
        For i = 0 To n - 1
            If i > 0 AndAlso (i Mod lineWidth) = 0 Then sb.Append(vbLf)
            Dim b = data(i)
            sb.Append(If(b >= 32 AndAlso b < 127, ChrW(b), "."c))
        Next
        Return sb.ToString()
    End Function

    Private Shared Function SanitizeControlNulls(text As String) As String
        If String.IsNullOrEmpty(text) OrElse text.IndexOf(ChrW(0)) < 0 Then Return text
        Return text.Replace(ChrW(0), "."c)
    End Function

    Private Shared Function StripHtml(html As String) As String
        If String.IsNullOrEmpty(html) Then Return ""
        Dim text = Regex.Replace(html, "<(script|style)\b[^>]*>.*?</\1>", "",
                                 RegexOptions.IgnoreCase Or RegexOptions.Singleline)
        text = Regex.Replace(text, "<(br|/p|/div|/li|/tr|/h[1-6])\b[^>]*>", vbLf, RegexOptions.IgnoreCase)
        text = Regex.Replace(text, "<[^>]+>", "")
        text = WebUtility.HtmlDecode(text)
        Return text
    End Function

    ' Wraps lines longer than width characters, preferring whitespace breaks.
    Public Shared Function WrapText(input As String, width As Integer) As String
        If width <= 0 OrElse String.IsNullOrEmpty(input) Then Return If(input, "")
        Dim normalized = input.Replace(vbCrLf, vbLf).Replace(vbCr, vbLf)
        Dim lines = normalized.Split(ChrW(10))
        Dim sb As New StringBuilder(normalized.Length + lines.Length * 2)
        For li = 0 To lines.Length - 1
            If li > 0 Then sb.Append(vbLf)
            Dim line = lines(li)
            If line.Length <= width Then
                sb.Append(line)
                Continue For
            End If
            Dim pos = 0
            While pos < line.Length
                If pos > 0 Then sb.Append(vbLf)
                Dim remaining = line.Length - pos
                If remaining <= width Then
                    sb.Append(line, pos, remaining)
                    Exit While
                End If
                Dim breakAt = -1
                For scan = pos + width To pos + 1 Step -1
                    Dim ch = line(scan - 1)
                    If ch = " "c OrElse ch = ControlChars.Tab Then
                        breakAt = scan
                        Exit For
                    End If
                Next
                If breakAt > pos Then
                    sb.Append(line, pos, breakAt - pos)
                    pos = breakAt
                Else
                    sb.Append(line, pos, width)
                    pos += width
                End If
            End While
        Next
        Return sb.ToString()
    End Function

    ' Bounded streaming forward search across arbitrary file sizes, handling matches that cross chunk boundaries.
    Public Function FindNext(query As String, fromByteOffset As Long, caseSensitive As Boolean,
                             Optional token As CancellationToken = Nothing) As ViewerMatch
        ThrowIfDisposed()
        If String.IsNullOrEmpty(query) OrElse FileLength <= 0 Then Return Nothing
        Dim startPos = Math.Max(0L, fromByteOffset)
        If startPos >= FileLength Then Return Nothing

        Dim effEnc = EffectiveEncoding()
        Dim enc = ResolveEncoding(effEnc)
        Dim needleBytes = enc.GetBytes(query)
        If needleBytes.Length = 0 Then Return Nothing
        Dim overlap = Math.Max(needleBytes.Length + 16, 64)

        Dim pos = startPos
        While pos < FileLength
            token.ThrowIfCancellationRequested()
            Dim want = CInt(Math.Min(CLng(SearchChunkSize + overlap), FileLength - pos))
            Dim chunk = ReadFromStream(pos, want)
            If chunk.Length = 0 Then Return Nothing

            Dim match As ViewerMatch = Nothing
            If caseSensitive Then
                Dim idx = IndexOfBytes(chunk, needleBytes, 0)
                While idx >= 0 AndAlso Not StandsAlone(pos + idx, needleBytes.Length, effEnc, enc, chunk, pos)
                    idx = IndexOfBytes(chunk, needleBytes, idx + 1)
                End While
                If idx >= 0 Then match = New ViewerMatch(pos + idx, needleBytes.Length)
            Else
                match = FindInChunkCaseInsensitive(chunk, pos, effEnc, enc, query, False, startPos, Long.MaxValue)
            End If

            If match IsNot Nothing AndAlso match.ByteOffset >= startPos Then Return match
            If pos + chunk.Length >= FileLength Then Return Nothing
            pos += SearchChunkSize
        End While
        Return Nothing
    End Function

    ' Bounded streaming backward search across arbitrary file sizes, handling matches that cross chunk boundaries.
    Public Function FindPrevious(query As String, beforeByteOffset As Long, caseSensitive As Boolean,
                                 Optional token As CancellationToken = Nothing) As ViewerMatch
        ThrowIfDisposed()
        If String.IsNullOrEmpty(query) OrElse FileLength <= 0 Then Return Nothing
        Dim limit = Math.Min(FileLength, Math.Max(0L, beforeByteOffset))
        If limit <= 0 Then Return Nothing

        Dim effEnc = EffectiveEncoding()
        Dim enc = ResolveEncoding(effEnc)
        Dim needleBytes = enc.GetBytes(query)
        If needleBytes.Length = 0 Then Return Nothing
        Dim overlap = Math.Max(needleBytes.Length + 16, 64)

        Dim chunkEnd = limit
        While chunkEnd > 0
            token.ThrowIfCancellationRequested()
            Dim chunkStart = Math.Max(0L, chunkEnd - SearchChunkSize - overlap)
            Dim want = CInt(Math.Min(CLng(SearchChunkSize + overlap), FileLength - chunkStart))
            Dim chunk = ReadFromStream(chunkStart, want)
            If chunk.Length = 0 Then Return Nothing

            Dim match As ViewerMatch = Nothing
            If caseSensitive Then
                Dim maxIdx = CInt(Math.Min(CLng(chunk.Length - needleBytes.Length), limit - 1L - chunkStart))
                If maxIdx >= 0 Then
                    Dim idx = LastIndexOfBytes(chunk, needleBytes, maxIdx)
                    While idx >= 0 AndAlso Not StandsAlone(chunkStart + idx, needleBytes.Length, effEnc, enc, chunk, chunkStart)
                        idx = If(idx = 0, -1, LastIndexOfBytes(chunk, needleBytes, idx - 1))
                    End While
                    If idx >= 0 Then match = New ViewerMatch(chunkStart + idx, needleBytes.Length)
                End If
            Else
                match = FindInChunkCaseInsensitive(chunk, chunkStart, effEnc, enc, query, True, 0L, limit)
            End If

            If match IsNot Nothing AndAlso match.ByteOffset < limit Then Return match
            If chunkStart = 0 Then Return Nothing
            chunkEnd = Math.Max(0L, chunkEnd - SearchChunkSize)
        End While
        Return Nothing
    End Function

    ' Computes a 1-based line number and match position in one bounded streaming pass (FILEDO-0888).
    ' Hex and Binary modes report display row numbers; text modes count LF/CRLF/CR line breaks.
    Public Function DescribeMatch(match As ViewerMatch, query As String, caseSensitive As Boolean,
                                  Optional token As CancellationToken = Nothing) As ViewerMatchPosition
        ThrowIfDisposed()
        If match Is Nothing OrElse match.ByteOffset < 0 Then Return Nothing

        Dim fixedRowWidth As Integer = 0
        If Mode = ViewerMode.Hex Then
            fixedRowWidth = ClampHexWidth(HexBytesPerLine)
        ElseIf Mode = ViewerMode.Binary Then
            fixedRowWidth = Math.Max(16, If(WrapWidth > 0, WrapWidth, DefaultBinaryWidth))
        End If

        Dim effEnc = EffectiveEncoding()
        Dim isUtf16 = (effEnc = ViewerEncoding.Utf16Le OrElse effEnc = ViewerEncoding.Utf16Be)
        Dim isUtf16Be = (effEnc = ViewerEncoding.Utf16Be)
        Dim countTextLines = (fixedRowWidth = 0)
        Dim lineNum As Long = If(countTextLines, 1L, (match.ByteOffset \ CLng(fixedRowWidth)) + 1L)

        If FileLength <= 0 OrElse String.IsNullOrEmpty(query) Then
            If countTextLines Then
                If match.ByteOffset <= MaxMatchStatusScanBytes Then
                    Return New ViewerMatchPosition(CountLineNumber(match.ByteOffset, isUtf16, isUtf16Be, effEnc, token), 0, 0)
                End If
                Return New ViewerMatchPosition(0, 0, 0)
            End If
            Return New ViewerMatchPosition(lineNum, 0, 0)
        End If

        If FileLength > MaxMatchStatusScanBytes Then
            If countTextLines Then
                If match.ByteOffset <= MaxMatchStatusScanBytes Then
                    Return New ViewerMatchPosition(CountLineNumber(match.ByteOffset, isUtf16, isUtf16Be, effEnc, token), 0, 0)
                End If
                Return New ViewerMatchPosition(0, 0, 0)
            End If
            Return New ViewerMatchPosition(lineNum, 0, 0)
        End If

        Dim enc = ResolveEncoding(effEnc)
        Dim needleBytes = enc.GetBytes(query)
        If needleBytes.Length = 0 Then
            If countTextLines Then
                Return New ViewerMatchPosition(CountLineNumber(match.ByteOffset, isUtf16, isUtf16Be, effEnc, token), 0, 0)
            End If
            Return New ViewerMatchPosition(lineNum, 0, 0)
        End If

        Dim overlap = Math.Max(needleBytes.Length + 16, 64)
        Dim prevWasCr As Boolean = False
        Dim totalMatches As Integer = 0
        Dim matchIndex As Integer = 0
        Dim totalCapped As Boolean = False
        Dim nextMatchStart As Long = 0
        Dim pos As Long = 0

        While pos < FileLength
            token.ThrowIfCancellationRequested()
            If totalCapped AndAlso (Not countTextLines OrElse pos >= match.ByteOffset) Then Exit While

            Dim want = CInt(Math.Min(CLng(SearchChunkSize + overlap), FileLength - pos))
            Dim chunk = ReadFromStream(pos, want)
            If chunk.Length = 0 Then Exit While

            Dim primaryEnd = Math.Min(FileLength, pos + CLng(SearchChunkSize))
            Dim primaryLen = CInt(Math.Min(CLng(chunk.Length), primaryEnd - pos))
            Dim skipBom = If(pos = 0 AndAlso countTextLines AndAlso BomLength > 0 AndAlso effEnc = DetectedEncoding,
                             Math.Min(BomLength, chunk.Length), 0)

            If countTextLines AndAlso pos < match.ByteOffset Then
                Dim lineLimit = CInt(Math.Min(CLng(primaryLen), match.ByteOffset - pos))
                ScanNewlines(chunk, skipBom, lineLimit, isUtf16, isUtf16Be, lineNum, prevWasCr)
            End If

            If Not totalCapped Then
                If caseSensitive Then
                    Dim searchStart = CInt(Math.Max(0L, nextMatchStart - pos))
                    If pos = 0 AndAlso skipBom > searchStart Then searchStart = skipBom
                    While searchStart < primaryLen
                        Dim idx = IndexOfBytes(chunk, needleBytes, searchStart)
                        If idx < 0 OrElse idx >= primaryLen Then Exit While
                        Dim absOffset = pos + idx
                        If absOffset < nextMatchStart Then
                            searchStart = CInt(Math.Min(CLng(primaryLen), nextMatchStart - pos))
                            Continue While
                        End If
                        If Not StandsAlone(absOffset, needleBytes.Length, effEnc, enc, chunk, pos) Then
                            searchStart = idx + 1
                            Continue While
                        End If
                        totalMatches += 1
                        If matchIndex = 0 AndAlso
                           (absOffset = match.ByteOffset OrElse
                            (match.ByteOffset >= absOffset AndAlso match.ByteOffset < absOffset + needleBytes.Length)) Then
                            matchIndex = totalMatches
                        End If
                        If totalMatches >= MaxMatchStatusCount Then
                            totalCapped = True
                            Exit While
                        End If
                        Dim stepLen = Math.Max(1, needleBytes.Length)
                        nextMatchStart = absOffset + stepLen
                        searchStart = idx + stepLen
                    End While
                Else
                    Dim skip = skipBom
                    If pos > 0 Then
                        If effEnc = ViewerEncoding.Utf8 Then
                            While skip < chunk.Length AndAlso (chunk(skip) And &HC0) = &H80
                                skip += 1
                            End While
                        ElseIf isUtf16 AndAlso (pos Mod 2L) = 1L Then
                            skip = 1
                        End If
                    End If
                    Dim decodeLen = chunk.Length - skip
                    If decodeLen > 0 Then
                        Dim text = enc.GetString(chunk, skip, decodeLen)
                        Dim chars = text.ToCharArray()
                        Dim fromChar = 0
                        Dim prevCharIdx = 0
                        Dim prevByteCount = skip
                        While fromChar < text.Length
                            Dim hit = text.IndexOf(query, fromChar, StringComparison.OrdinalIgnoreCase)
                            If hit < 0 Then Exit While
                            prevByteCount += enc.GetByteCount(chars, prevCharIdx, hit - prevCharIdx)
                            prevCharIdx = hit
                            Dim absOffset = pos + prevByteCount
                            If absOffset >= primaryEnd Then Exit While
                            Dim charLen = Math.Min(query.Length, chars.Length - hit)
                            Dim byteLen = enc.GetByteCount(chars, hit, charLen)
                            If absOffset >= nextMatchStart AndAlso StandsAlone(absOffset, byteLen, effEnc, enc, chunk, pos) Then
                                totalMatches += 1
                                If matchIndex = 0 AndAlso
                                   (absOffset = match.ByteOffset OrElse
                                    (match.ByteOffset >= absOffset AndAlso match.ByteOffset < absOffset + byteLen)) Then
                                    matchIndex = totalMatches
                                End If
                                If totalMatches >= MaxMatchStatusCount Then
                                    totalCapped = True
                                    Exit While
                                End If
                                nextMatchStart = absOffset + Math.Max(1, byteLen)
                            End If
                            fromChar = hit + 1
                        End While
                    End If
                End If
            End If

            If pos + chunk.Length >= FileLength AndAlso primaryEnd >= FileLength Then Exit While
            pos += SearchChunkSize
        End While

        Return New ViewerMatchPosition(lineNum, matchIndex, totalMatches, totalCapped)
    End Function

    Private Function CountLineNumber(targetOffset As Long, isUtf16 As Boolean, isUtf16Be As Boolean,
                                     effEnc As ViewerEncoding, token As CancellationToken) As Long
        Dim lineNum As Long = 1
        Dim prevWasCr As Boolean = False
        Dim pos As Long = 0
        Dim limit = Math.Min(targetOffset, FileLength)
        While pos < limit
            token.ThrowIfCancellationRequested()
            Dim want = CInt(Math.Min(CLng(SearchChunkSize), limit - pos))
            Dim chunk = ReadFromStream(pos, want)
            If chunk.Length = 0 Then Exit While
            Dim skipBom = If(pos = 0 AndAlso BomLength > 0 AndAlso effEnc = DetectedEncoding,
                             Math.Min(BomLength, chunk.Length), 0)
            ScanNewlines(chunk, skipBom, chunk.Length, isUtf16, isUtf16Be, lineNum, prevWasCr)
            pos += chunk.Length
        End While
        Return lineNum
    End Function

    Private Shared Sub ScanNewlines(data As Byte(), startIdx As Integer, endIdx As Integer,
                                    isUtf16 As Boolean, isUtf16Be As Boolean,
                                    ByRef lineNum As Long, ByRef prevWasCr As Boolean)
        Dim clampedStart = Math.Max(0, startIdx)
        Dim clampedEnd = Math.Min(data.Length, endIdx)
        If clampedStart >= clampedEnd Then Return
        If isUtf16 Then
            Dim i = clampedStart
            While i + 1 < clampedEnd
                Dim code As Integer = If(isUtf16Be,
                                         (CInt(data(i)) << 8) Or CInt(data(i + 1)),
                                         CInt(data(i)) Or (CInt(data(i + 1)) << 8))
                If code = 13 Then
                    lineNum += 1
                    prevWasCr = True
                ElseIf code = 10 Then
                    If Not prevWasCr Then lineNum += 1
                    prevWasCr = False
                Else
                    prevWasCr = False
                End If
                i += 2
            End While
        Else
            For i = clampedStart To clampedEnd - 1
                Dim b = data(i)
                If b = 13 Then
                    lineNum += 1
                    prevWasCr = True
                ElseIf b = 10 Then
                    If Not prevWasCr Then lineNum += 1
                    prevWasCr = False
                Else
                    prevWasCr = False
                End If
            Next
        End If
    End Sub

    ' Whole words only: no letter, digit or "_" right before or after the match. True when the choice is off.
    Private Function StandsAlone(absOffset As Long, byteLength As Integer, effEnc As ViewerEncoding, enc As Encoding,
                                 chunk As Byte(), chunkStart As Long) As Boolean
        If Not WholeWord Then Return True
        Dim before = NeighbourText(absOffset - Math.Min(4L, absOffset), CInt(Math.Min(4L, absOffset)), enc, chunk, chunkStart)
        If before.Length > 0 AndAlso IsWordChar(before(before.Length - 1)) Then Return False
        Dim after = absOffset + byteLength
        Dim follows = NeighbourText(after, CInt(Math.Max(0L, Math.Min(4L, FileLength - after))), enc, chunk, chunkStart)
        Return follows.Length = 0 OrElse Not IsWordChar(follows(0))
    End Function

    Private Function NeighbourText(offset As Long, length As Integer, enc As Encoding, chunk As Byte(), chunkStart As Long) As String
        If length <= 0 Then Return ""
        If offset >= chunkStart AndAlso offset + length <= chunkStart + chunk.Length Then
            Return enc.GetString(chunk, CInt(offset - chunkStart), length)
        End If
        Return enc.GetString(ReadFromStream(offset, length))
    End Function

    Private Shared Function IsWordChar(c As Char) As Boolean
        Return Char.IsLetterOrDigit(c) OrElse c = "_"c
    End Function

    Private Function FindInChunkCaseInsensitive(chunk As Byte(), chunkStart As Long,
                                                effEnc As ViewerEncoding, enc As Encoding,
                                                query As String, searchLast As Boolean,
                                                minOffset As Long, maxExclusiveOffset As Long) As ViewerMatch
        Dim skip As Integer = 0
        If chunkStart > 0 Then
            If effEnc = ViewerEncoding.Utf8 Then
                While skip < chunk.Length AndAlso (chunk(skip) And &HC0) = &H80
                    skip += 1
                End While
            ElseIf (effEnc = ViewerEncoding.Utf16Le OrElse effEnc = ViewerEncoding.Utf16Be) AndAlso (chunkStart Mod 2L) = 1L Then
                skip = 1
            End If
        End If
        Dim decodeLen = chunk.Length - skip
        If decodeLen <= 0 Then Return Nothing
        Dim text = enc.GetString(chunk, skip, decodeLen)
        If text.Length = 0 Then Return Nothing

        Dim fromChar = If(searchLast, text.Length - 1, 0)
        While True
            Dim hit = If(searchLast,
                         text.LastIndexOf(query, fromChar, StringComparison.OrdinalIgnoreCase),
                         text.IndexOf(query, fromChar, StringComparison.OrdinalIgnoreCase))
            If hit < 0 Then Return Nothing
            Dim insideWord = WholeWord AndAlso
                ((hit > 0 AndAlso IsWordChar(text(hit - 1))) OrElse
                 (hit + query.Length < text.Length AndAlso IsWordChar(text(hit + query.Length))))
            If Not insideWord Then
                Dim byteRel = enc.GetByteCount(text.Substring(0, hit))
                Dim byteLen = enc.GetByteCount(text.Substring(hit, query.Length))
                Dim absOffset = chunkStart + skip + byteRel
                If absOffset >= minOffset AndAlso absOffset < maxExclusiveOffset AndAlso
                   StandsAlone(absOffset, byteLen, effEnc, enc, chunk, chunkStart) Then
                    Return New ViewerMatch(absOffset, byteLen)
                End If
            End If
            If searchLast Then
                If hit = 0 Then Return Nothing
                fromChar = hit - 1
            Else
                If hit + 1 >= text.Length Then Return Nothing
                fromChar = hit + 1
            End If
        End While
        Return Nothing
    End Function

    Friend Shared Function IndexOfBytes(haystack As Byte(), needle As Byte(), startIndex As Integer) As Integer
        If haystack Is Nothing OrElse needle Is Nothing OrElse needle.Length = 0 Then Return -1
        If startIndex < 0 OrElse startIndex > haystack.Length - needle.Length Then Return -1
        Dim found = MemoryExtensions.IndexOf(Of Byte)(
            haystack.AsSpan(startIndex, haystack.Length - startIndex),
            needle.AsSpan())
        Return If(found < 0, -1, startIndex + found)
    End Function

    Friend Shared Function LastIndexOfBytes(haystack As Byte(), needle As Byte(), maxStartIndex As Integer) As Integer
        If haystack Is Nothing OrElse needle Is Nothing OrElse needle.Length = 0 Then Return -1
        Dim upper = Math.Min(maxStartIndex, haystack.Length - needle.Length)
        If upper < 0 Then Return -1
        Return MemoryExtensions.LastIndexOf(Of Byte)(
            haystack.AsSpan(0, upper + needle.Length),
            needle.AsSpan())
    End Function

    Private Shared Sub ComputeHexHighlight(match As ViewerMatch, winStart As Long, winLen As Integer,
                                           bytesPerLine As Integer, wideOffset As Boolean,
                                           ByRef hiStart As Integer, ByRef hiLen As Integer)
        hiStart = -1
        hiLen = 0
        If match.ByteOffset < winStart OrElse match.ByteOffset >= winStart + winLen Then Return
        Dim relStart = CInt(match.ByteOffset - winStart)
        Dim relEnd = CInt(Math.Min(CLng(winLen - 1), relStart + match.ByteLength - 1))
        If relEnd < relStart Then Return

        Dim half = bytesPerLine \ 2
        Dim extraGap = If(bytesPerLine >= 8, 1, 0)
        Dim prefixLen = If(wideOffset, 14, 10)
        Dim lineLen = prefixLen + bytesPerLine * 3 + extraGap + 1 + bytesPerLine + 1

        Dim startRow = relStart \ bytesPerLine
        Dim startCol = relStart Mod bytesPerLine
        Dim endRow = relEnd \ bytesPerLine
        Dim endCol = relEnd Mod bytesPerLine

        Dim startGap = If(bytesPerLine >= 8 AndAlso startCol >= half, 1, 0)
        Dim endGap = If(bytesPerLine >= 8 AndAlso endCol >= half, 1, 0)

        hiStart = startRow * lineLen + prefixLen + startGap + startCol * 3
        Dim lastPos = endRow * lineLen + prefixLen + endGap + endCol * 3 + 2
        hiLen = Math.Max(0, lastPos - hiStart)
    End Sub

    Private Shared Sub ComputeBinaryHighlight(match As ViewerMatch, winStart As Long, winLen As Integer,
                                              binWidth As Integer, ByRef hiStart As Integer, ByRef hiLen As Integer)
        hiStart = -1
        hiLen = 0
        If match.ByteOffset < winStart OrElse match.ByteOffset >= winStart + winLen Then Return
        Dim w = Math.Max(16, binWidth)
        Dim relStart = CInt(match.ByteOffset - winStart)
        Dim relEnd = CInt(Math.Min(CLng(winLen - 1), relStart + match.ByteLength - 1))
        hiStart = relStart + (relStart \ w)
        Dim endPos = relEnd + (relEnd \ w) + 1
        hiLen = Math.Max(0, endPos - hiStart)
    End Sub

    Private Shared Function DetectImageSignature(data As Byte(), length As Integer, lang As String) As String
        If data Is Nothing OrElse length < 4 Then Return CommanderText.T("viewer.image.notImage", lang)
        If length >= 8 AndAlso data(0) = &H89 AndAlso data(1) = &H50 AndAlso data(2) = &H4E AndAlso data(3) = &H47 Then
            Return "PNG"
        End If
        If data(0) = &HFF AndAlso data(1) = &HD8 AndAlso data(2) = &HFF Then Return "JPEG"
        If data(0) = &H47 AndAlso data(1) = &H49 AndAlso data(2) = &H46 AndAlso data(3) = &H38 Then Return "GIF"
        If data(0) = &H42 AndAlso data(1) = &H4D Then Return "BMP"
        If length >= 12 AndAlso data(0) = &H52 AndAlso data(1) = &H49 AndAlso data(2) = &H46 AndAlso data(3) = &H46 AndAlso
           data(8) = &H57 AndAlso data(9) = &H45 AndAlso data(10) = &H42 AndAlso data(11) = &H50 Then
            Return "WebP"
        End If
        Return CommanderText.T("viewer.image.notImage", lang)
    End Function

    ' Lists sibling files in the same folder (skipping subdirectories), sorted ordinally (case-insensitive).
    Public Shared Function ListSiblingFiles(filePath As String) As List(Of String)
        Dim result As New List(Of String)()
        If String.IsNullOrWhiteSpace(filePath) Then Return result
        Interlocked.Increment(_listSiblingCalls)
        Try
            Dim dir = Path.GetDirectoryName(Path.GetFullPath(filePath))
            If String.IsNullOrEmpty(dir) OrElse Not Directory.Exists(dir) Then Return result
            For Each entry In Directory.EnumerateFiles(dir)
                result.Add(entry)
            Next
            result.Sort(Function(a, b) CompareNatural(Path.GetFileName(a), Path.GetFileName(b)))
        Catch
            ' Inaccessible folder yields an empty list instead of crashing the viewer.
        End Try
        Return result
    End Function

    ' Steps to the next (+1) or previous (-1) sibling file in the folder; returns Nothing when at boundary.
    Public Shared Function StepSiblingFile(currentPath As String, direction As Integer) As String
        If direction = 0 OrElse String.IsNullOrWhiteSpace(currentPath) Then Return Nothing
        Dim siblings = ListSiblingFiles(currentPath)
        If siblings.Count <= 1 Then Return Nothing
        Dim full = Path.GetFullPath(currentPath)
        Dim idx = -1
        For i = 0 To siblings.Count - 1
            If String.Equals(Path.GetFullPath(siblings(i)), full, StringComparison.OrdinalIgnoreCase) Then
                idx = i
                Exit For
            End If
        Next
        If idx < 0 Then Return Nothing
        Dim nextIdx = idx + Math.Sign(direction)
        If nextIdx < 0 OrElse nextIdx >= siblings.Count Then Return Nothing
        Return siblings(nextIdx)
    End Function

    Private Shared Function CompareNatural(a As String, b As String) As Integer
        Dim cmp = StringComparer.OrdinalIgnoreCase.Compare(a, b)
        If cmp = 0 Then Return StringComparer.Ordinal.Compare(a, b)
        Return cmp
    End Function

    Private Function ReadRangeCached(offset As Long, length As Integer) As Byte()
        If length <= 0 Then Return Array.Empty(Of Byte)()
        If _cacheOffset = offset AndAlso _cacheLength = length AndAlso _cacheData.Length = length Then
            Return _cacheData
        End If
        Dim data = ReadFromStream(offset, length)
        _cacheOffset = offset
        _cacheData = data
        _cacheLength = data.Length
        Return data
    End Function

    Private Function ReadFromStream(offset As Long, length As Integer) As Byte()
        If length <= 0 OrElse offset >= FileLength Then Return Array.Empty(Of Byte)()
        Dim want = CInt(Math.Min(CLng(length), FileLength - offset))
        Dim buf(want - 1) As Byte
        Dim total As Integer = 0
        SyncLock _streamLock
            If _disposed Then Throw New ObjectDisposedException(NameOf(TextViewerBuffer))
            _stream.Seek(offset, SeekOrigin.Begin)
            While total < want
                Dim got = _stream.Read(buf, total, want - total)
                If got <= 0 Then Exit While
                total += got
            End While
            _totalBytesRead += total
        End SyncLock
        If total = want Then Return buf
        Dim trimmed(total - 1) As Byte
        Array.Copy(buf, trimmed, total)
        Return trimmed
    End Function

    Private Sub ThrowIfDisposed()
        SyncLock _streamLock
            If _disposed Then Throw New ObjectDisposedException(NameOf(TextViewerBuffer))
        End SyncLock
    End Sub

End Class
