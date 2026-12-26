Option Strict On
Option Explicit On
Option Infer On

Imports System.Buffers.Binary
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes

' Parsed video dimensions, duration, frame rate, and codec summary (FILEDO-1534).
Public NotInheritable Class VideoFacts
    Public Property Width As Integer?
    Public Property Height As Integer?
    Public Property DurationSeconds As Double?
    Public Property Fps As Double?
    Public Property VideoCodec As String
    Public Property AudioCodec As String

    Public Function ResolutionText() As String
        If Width.HasValue AndAlso Height.HasValue AndAlso Width.Value > 0 AndAlso Height.Value > 0 Then
            Return Width.Value.ToString(CultureInfo.InvariantCulture) & " x " & Height.Value.ToString(CultureInfo.InvariantCulture)
        End If
        Return Nothing
    End Function

    Public Function DurationText() As String
        If Not DurationSeconds.HasValue OrElse DurationSeconds.Value <= 0 Then Return Nothing
        Dim totalSecs = CLng(Math.Round(DurationSeconds.Value))
        If totalSecs <= 0 Then Return Nothing
        Dim hours = totalSecs \ 3600
        Dim mins = (totalSecs Mod 3600) \ 60
        Dim secs = totalSecs Mod 60
        If hours > 0 Then
            Return String.Format(CultureInfo.InvariantCulture, "{0}:{1:00}:{2:00}", hours, mins, secs)
        End If
        Return String.Format(CultureInfo.InvariantCulture, "{0:00}:{1:00}", mins, secs)
    End Function

    Public Function CodecSummary() As String
        Dim v = If(VideoCodec, "").Trim()
        Dim a = If(AudioCodec, "").Trim()
        If v.Length > 0 AndAlso a.Length > 0 Then Return v & " / " & a
        If v.Length > 0 Then Return v
        If a.Length > 0 Then Return a
        Return Nothing
    End Function
End Class

' Pure managed read-only parser for starter video column add-on (FILEDO-1534).
' Supports ISO BMFF (MP4/M4V/MOV/3GP), Matroska/WebM (MKV/WebM), and AVI with bounded reads.
Public Module StarterVideoFacts

    Private Const MaxEbmlScanBytes As Long = 4 * 1024 * 1024
    Private Const MaxBoxes As Integer = 4096

    Public Function Read(filePath As String) As VideoFacts
        If String.IsNullOrWhiteSpace(filePath) Then Return Nothing
        Dim ext As String
        Try
            ext = Path.GetExtension(filePath).ToLowerInvariant()
        Catch
            Return Nothing
        End Try
        Try
            Using fs As New FileStream(filePath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Select Case ext
                    Case ".mp4", ".m4v", ".mov", ".3gp"
                        Return ReadIsoBmff(fs)
                    Case ".mkv", ".webm"
                        Return ReadMatroska(fs)
                    Case ".avi"
                        Return ReadAvi(fs)
                    Case Else
                        Return Nothing
                End Select
            End Using
        Catch
            Return Nothing
        End Try
    End Function

    Public Function ToJsonRow(facts As VideoFacts) As JsonObject
        Dim row As New JsonObject()
        If facts Is Nothing Then Return row
        Dim res = facts.ResolutionText()
        If Not String.IsNullOrEmpty(res) Then
            row("resolution") = res
            row("dimensions") = res
        End If
        If facts.Width.HasValue AndAlso facts.Width.Value > 0 Then row("width") = facts.Width.Value
        If facts.Height.HasValue AndAlso facts.Height.Value > 0 Then row("height") = facts.Height.Value
        Dim durText = facts.DurationText()
        If Not String.IsNullOrEmpty(durText) Then row("duration") = durText
        If facts.DurationSeconds.HasValue AndAlso facts.DurationSeconds.Value > 0 Then
            row("durationSeconds") = Math.Round(facts.DurationSeconds.Value, 2)
        End If
        If facts.Fps.HasValue AndAlso facts.Fps.Value > 0 Then
            row("fps") = Math.Round(facts.Fps.Value, 2)
        End If
        Dim codec = facts.CodecSummary()
        If Not String.IsNullOrEmpty(codec) Then row("codec") = codec
        Return row
    End Function

    ' ---------------- ISO BMFF (MP4 / M4V / MOV / 3GP) ----------------

    Private Function ReadIsoBmff(fs As Stream) As VideoFacts
        Dim facts As New VideoFacts()
        Dim sawFtyp = False
        Dim endPos = fs.Length
        Dim pos = 0L
        Dim boxes = 0
        While boxes < MaxBoxes AndAlso pos + 8 <= endPos
            boxes += 1
            Dim boxType As String = Nothing
            Dim payloadStart = 0L
            Dim boxEnd = 0L
            If Not ReadBoxHeader(fs, pos, endPos, boxType, payloadStart, boxEnd) Then Exit While
            If boxType = "ftyp" Then
                sawFtyp = True
            ElseIf boxType = "moov" Then
                ParseMoov(fs, payloadStart, boxEnd, facts)
                Exit While
            End If
            pos = boxEnd
        End While
        If Not sawFtyp AndAlso Not HasAnyFact(facts) Then Return Nothing
        Return If(HasAnyFact(facts), facts, Nothing)
    End Function

    Private Sub ParseMoov(fs As Stream, startPos As Long, endPos As Long, facts As VideoFacts)
        Dim pos = startPos
        Dim boxes = 0
        While boxes < MaxBoxes AndAlso pos + 8 <= endPos
            boxes += 1
            Dim boxType As String = Nothing
            Dim payloadStart = 0L
            Dim boxEnd = 0L
            If Not ReadBoxHeader(fs, pos, endPos, boxType, payloadStart, boxEnd) Then Exit While
            If boxType = "mvhd" Then
                ParseMvhd(fs, payloadStart, boxEnd, facts)
            ElseIf boxType = "trak" Then
                ParseTrak(fs, payloadStart, boxEnd, facts)
            End If
            pos = boxEnd
        End While
    End Sub

    Private Sub ParseMvhd(fs As Stream, startPos As Long, endPos As Long, facts As VideoFacts)
        Dim len = endPos - startPos
        If len < 20 Then Return
        fs.Position = startPos
        Dim ver = fs.ReadByte()
        If ver = 0 AndAlso len >= 20 Then
            Dim buf(19) As Byte
            fs.Position = startPos
            If ReadExact(fs, buf, 0, 20) < 20 Then Return
            Dim timescale = BinaryPrimitives.ReadUInt32BigEndian(buf.AsSpan(12, 4))
            Dim duration = BinaryPrimitives.ReadUInt32BigEndian(buf.AsSpan(16, 4))
            If timescale > 0UI AndAlso duration > 0UI Then
                facts.DurationSeconds = CDbl(duration) / CDbl(timescale)
            End If
        ElseIf ver = 1 AndAlso len >= 32 Then
            Dim buf(31) As Byte
            fs.Position = startPos
            If ReadExact(fs, buf, 0, 32) < 32 Then Return
            Dim timescale = BinaryPrimitives.ReadUInt32BigEndian(buf.AsSpan(20, 4))
            Dim duration = BinaryPrimitives.ReadUInt64BigEndian(buf.AsSpan(24, 8))
            If timescale > 0UI AndAlso duration > 0UL Then
                facts.DurationSeconds = CDbl(duration) / CDbl(timescale)
            End If
        End If
    End Sub

    Private Sub ParseTrak(fs As Stream, startPos As Long, endPos As Long, facts As VideoFacts)
        Dim tkhdW = 0
        Dim tkhdH = 0
        Dim handler = ""
        Dim mdhdScale = 0UI
        Dim mdhdDur = 0UL
        Dim stsdCodec As String = Nothing
        Dim stsdW = 0
        Dim stsdH = 0
        Dim sttsSamples = 0UL
        Dim sttsDeltaSum = 0UL

        Dim pos = startPos
        Dim boxes = 0
        While boxes < MaxBoxes AndAlso pos + 8 <= endPos
            boxes += 1
            Dim boxType As String = Nothing
            Dim payloadStart = 0L
            Dim boxEnd = 0L
            If Not ReadBoxHeader(fs, pos, endPos, boxType, payloadStart, boxEnd) Then Exit While
            If boxType = "tkhd" Then
                ParseTkhd(fs, payloadStart, boxEnd, tkhdW, tkhdH)
            ElseIf boxType = "mdia" Then
                ParseMdia(fs, payloadStart, boxEnd, handler, mdhdScale, mdhdDur, stsdCodec, stsdW, stsdH, sttsSamples, sttsDeltaSum)
            End If
            pos = boxEnd
        End While

        If handler = "vide" Then
            If Not facts.Width.HasValue OrElse Not facts.Height.HasValue Then
                If tkhdW > 0 AndAlso tkhdH > 0 Then
                    facts.Width = tkhdW
                    facts.Height = tkhdH
                ElseIf stsdW > 0 AndAlso stsdH > 0 Then
                    facts.Width = stsdW
                    facts.Height = stsdH
                End If
            End If
            If String.IsNullOrEmpty(facts.VideoCodec) AndAlso Not String.IsNullOrEmpty(stsdCodec) Then
                facts.VideoCodec = stsdCodec
            End If
            If Not facts.Fps.HasValue AndAlso mdhdScale > 0UI AndAlso sttsSamples > 0UL AndAlso sttsDeltaSum > 0UL Then
                Dim fps = CDbl(mdhdScale) * CDbl(sttsSamples) / CDbl(sttsDeltaSum)
                If fps >= 0.1 AndAlso fps <= 1000.0 Then
                    facts.Fps = Math.Round(fps, 2)
                End If
            End If
            If Not facts.DurationSeconds.HasValue AndAlso mdhdScale > 0UI AndAlso mdhdDur > 0UL Then
                facts.DurationSeconds = CDbl(mdhdDur) / CDbl(mdhdScale)
            End If
        ElseIf handler = "soun" Then
            If String.IsNullOrEmpty(facts.AudioCodec) AndAlso Not String.IsNullOrEmpty(stsdCodec) Then
                facts.AudioCodec = stsdCodec
            End If
        End If
    End Sub

    Private Sub ParseTkhd(fs As Stream, startPos As Long, endPos As Long, ByRef width As Integer, ByRef height As Integer)
        Dim len = endPos - startPos
        If len < 84 Then Return
        fs.Position = startPos
        Dim ver = fs.ReadByte()
        Dim wOff = If(ver = 1, 88, 76)
        If len < wOff + 8 Then Return
        fs.Position = startPos + wOff
        Dim buf(7) As Byte
        If ReadExact(fs, buf, 0, 8) < 8 Then Return
        Dim wFixed = BinaryPrimitives.ReadUInt32BigEndian(buf.AsSpan(0, 4))
        Dim hFixed = BinaryPrimitives.ReadUInt32BigEndian(buf.AsSpan(4, 4))
        Dim w = CInt(wFixed >> 16)
        Dim h = CInt(hFixed >> 16)
        If w > 0 AndAlso h > 0 Then
            width = w
            height = h
        End If
    End Sub

    Private Sub ParseMdia(fs As Stream, startPos As Long, endPos As Long,
                          ByRef handler As String, ByRef timescale As UInteger, ByRef duration As ULong,
                          ByRef codec As String, ByRef stsdW As Integer, ByRef stsdH As Integer,
                          ByRef totalSamples As ULong, ByRef totalDelta As ULong)
        Dim pos = startPos
        Dim boxes = 0
        While boxes < MaxBoxes AndAlso pos + 8 <= endPos
            boxes += 1
            Dim boxType As String = Nothing
            Dim payloadStart = 0L
            Dim boxEnd = 0L
            If Not ReadBoxHeader(fs, pos, endPos, boxType, payloadStart, boxEnd) Then Exit While
            Select Case boxType
                Case "mdhd"
                    Dim len = boxEnd - payloadStart
                    If len >= 20 Then
                        fs.Position = payloadStart
                        Dim ver = fs.ReadByte()
                        If ver = 0 Then
                            Dim buf(19) As Byte
                            fs.Position = payloadStart
                            If ReadExact(fs, buf, 0, 20) = 20 Then
                                timescale = BinaryPrimitives.ReadUInt32BigEndian(buf.AsSpan(12, 4))
                                duration = BinaryPrimitives.ReadUInt32BigEndian(buf.AsSpan(16, 4))
                            End If
                        ElseIf ver = 1 AndAlso len >= 32 Then
                            Dim buf(31) As Byte
                            fs.Position = payloadStart
                            If ReadExact(fs, buf, 0, 32) = 32 Then
                                timescale = BinaryPrimitives.ReadUInt32BigEndian(buf.AsSpan(20, 4))
                                duration = BinaryPrimitives.ReadUInt64BigEndian(buf.AsSpan(24, 8))
                            End If
                        End If
                    End If
                Case "hdlr"
                    If boxEnd - payloadStart >= 12 Then
                        fs.Position = payloadStart + 8
                        Dim hBuf(3) As Byte
                        If ReadExact(fs, hBuf, 0, 4) = 4 Then
                            handler = Encoding.ASCII.GetString(hBuf)
                        End If
                    End If
                Case "minf"
                    ParseContainerForStbl(fs, payloadStart, boxEnd, codec, stsdW, stsdH, totalSamples, totalDelta)
            End Select
            pos = boxEnd
        End While
    End Sub

    Private Sub ParseContainerForStbl(fs As Stream, startPos As Long, endPos As Long,
                                      ByRef codec As String, ByRef stsdW As Integer, ByRef stsdH As Integer,
                                      ByRef totalSamples As ULong, ByRef totalDelta As ULong)
        Dim pos = startPos
        Dim boxes = 0
        While boxes < MaxBoxes AndAlso pos + 8 <= endPos
            boxes += 1
            Dim boxType As String = Nothing
            Dim payloadStart = 0L
            Dim boxEnd = 0L
            If Not ReadBoxHeader(fs, pos, endPos, boxType, payloadStart, boxEnd) Then Exit While
            If boxType = "stbl" Then
                ParseStbl(fs, payloadStart, boxEnd, codec, stsdW, stsdH, totalSamples, totalDelta)
                Return
            End If
            pos = boxEnd
        End While
    End Sub

    Private Sub ParseStbl(fs As Stream, startPos As Long, endPos As Long,
                          ByRef codec As String, ByRef stsdW As Integer, ByRef stsdH As Integer,
                          ByRef totalSamples As ULong, ByRef totalDelta As ULong)
        Dim pos = startPos
        Dim boxes = 0
        While boxes < MaxBoxes AndAlso pos + 8 <= endPos
            boxes += 1
            Dim boxType As String = Nothing
            Dim payloadStart = 0L
            Dim boxEnd = 0L
            If Not ReadBoxHeader(fs, pos, endPos, boxType, payloadStart, boxEnd) Then Exit While
            If boxType = "stsd" Then
                Dim len = boxEnd - payloadStart
                If len >= 16 Then
                    fs.Position = payloadStart
                    Dim hdr(15) As Byte
                    If ReadExact(fs, hdr, 0, 16) = 16 Then
                        Dim entryCount = BinaryPrimitives.ReadUInt32BigEndian(hdr.AsSpan(4, 4))
                        If entryCount >= 1UI Then
                            Dim fourCc = Encoding.ASCII.GetString(hdr, 12, 4)
                            codec = MapIsoCodec(fourCc)
                            Dim entrySize = CLng(BinaryPrimitives.ReadUInt32BigEndian(hdr.AsSpan(8, 4)))
                            If entrySize >= 36 AndAlso payloadStart + 8 + 36 <= boxEnd Then
                                fs.Position = payloadStart + 8 + 32
                                Dim dimBuf(3) As Byte
                                If ReadExact(fs, dimBuf, 0, 4) = 4 Then
                                    Dim w = CInt(BinaryPrimitives.ReadUInt16BigEndian(dimBuf.AsSpan(0, 2)))
                                    Dim h = CInt(BinaryPrimitives.ReadUInt16BigEndian(dimBuf.AsSpan(2, 2)))
                                    If w > 0 AndAlso h > 0 Then
                                        stsdW = w
                                        stsdH = h
                                    End If
                                End If
                            End If
                        End If
                    End If
                End If
            ElseIf boxType = "stts" Then
                Dim len = boxEnd - payloadStart
                If len >= 8 Then
                    fs.Position = payloadStart
                    Dim hdr(7) As Byte
                    If ReadExact(fs, hdr, 0, 8) = 8 Then
                        Dim entryCount = BinaryPrimitives.ReadUInt32BigEndian(hdr.AsSpan(4, 4))
                        Dim toScan = CInt(Math.Min(entryCount, 4096UI))
                        Dim pairBuf(7) As Byte
                        For i = 0 To toScan - 1
                            If fs.Position + 8 > boxEnd Then Exit For
                            If ReadExact(fs, pairBuf, 0, 8) < 8 Then Exit For
                            Dim sc = CULng(BinaryPrimitives.ReadUInt32BigEndian(pairBuf.AsSpan(0, 4)))
                            Dim sd = CULng(BinaryPrimitives.ReadUInt32BigEndian(pairBuf.AsSpan(4, 4)))
                            If sd > 0UL AndAlso sc > 0UL Then
                                totalSamples += sc
                                totalDelta += sc * sd
                            End If
                        Next
                    End If
                End If
            End If
            pos = boxEnd
        End While
    End Sub

    Private Function ReadBoxHeader(fs As Stream, pos As Long, endPos As Long,
                                   ByRef boxType As String, ByRef payloadStart As Long, ByRef boxEnd As Long) As Boolean
        boxType = Nothing
        payloadStart = 0
        boxEnd = 0
        If pos < 0 OrElse pos + 8 > endPos Then Return False
        fs.Position = pos
        Dim hdr(7) As Byte
        If ReadExact(fs, hdr, 0, 8) < 8 Then Return False
        Dim size32 = BinaryPrimitives.ReadUInt32BigEndian(hdr.AsSpan(0, 4))
        boxType = Encoding.ASCII.GetString(hdr, 4, 4)
        Dim hdrLen = 8L
        Dim boxSize As Long
        If size32 = 1UI Then
            If pos + 16 > endPos Then Return False
            Dim ext(7) As Byte
            If ReadExact(fs, ext, 0, 8) < 8 Then Return False
            Dim big = BinaryPrimitives.ReadUInt64BigEndian(ext)
            If big < 16UL OrElse big > CULng(Long.MaxValue) Then Return False
            boxSize = CLng(big)
            hdrLen = 16L
        ElseIf size32 = 0UI Then
            boxSize = endPos - pos
        Else
            boxSize = CLng(size32)
        End If
        If boxSize < hdrLen OrElse pos + boxSize > endPos Then Return False
        payloadStart = pos + hdrLen
        boxEnd = pos + boxSize
        Return True
    End Function

    Private Function MapIsoCodec(fourCc As String) As String
        Dim trimmed = If(fourCc, "").Trim()
        If trimmed.Length = 0 Then Return Nothing
        Select Case trimmed.ToLowerInvariant()
            Case "avc1", "avc3" : Return "H.264"
            Case "hvc1", "hev1" : Return "H.265"
            Case "av01" : Return "AV1"
            Case "vp09" : Return "VP9"
            Case "vp08" : Return "VP8"
            Case "mp4v" : Return "MPEG-4"
            Case "mp4a" : Return "AAC"
            Case "ac-3" : Return "AC-3"
            Case "ec-3" : Return "E-AC-3"
            Case "opus" : Return "Opus"
            Case "flac" : Return "FLAC"
            Case "alac" : Return "ALAC"
            Case ".mp3" : Return "MP3"
            Case Else : Return trimmed.ToUpperInvariant()
        End Select
    End Function

    ' ---------------- Matroska / WebM (EBML) ----------------

    Private Function ReadMatroska(fs As Stream) As VideoFacts
        Dim scanLimit = Math.Min(fs.Length, MaxEbmlScanBytes)
        If scanLimit < 8 Then Return Nothing
        Dim buf(CInt(scanLimit - 1)) As Byte
        If ReadExact(fs, buf, 0, buf.Length) < 8 Then Return Nothing

        Dim pos = 0
        Dim ebmlId = 0UL
        Dim ebmlSize = 0UL
        Dim ebmlUnknown = False
        If Not ReadEbmlElement(buf, pos, buf.Length, ebmlId, ebmlSize, ebmlUnknown) Then Return Nothing
        If ebmlId <> &H1A45DFA3UL Then Return Nothing
        If ebmlUnknown OrElse CLng(ebmlSize) + pos > buf.Length Then Return Nothing
        pos += CInt(ebmlSize)

        Dim segId = 0UL
        Dim segSize = 0UL
        Dim segUnknown = False
        If Not ReadEbmlElement(buf, pos, buf.Length, segId, segSize, segUnknown) Then Return Nothing
        If segId <> &H18538067UL Then Return Nothing
        Dim segEnd = If(segUnknown, buf.Length, CInt(Math.Min(CLng(buf.Length), CLng(pos) + CLng(segSize))))

        Dim facts As New VideoFacts()
        Dim sawInfo = False
        Dim sawTracks = False
        Dim elements = 0
        While elements < MaxBoxes AndAlso pos < segEnd
            elements += 1
            Dim id = 0UL
            Dim size = 0UL
            Dim unknown = False
            If Not ReadEbmlElement(buf, pos, segEnd, id, size, unknown) Then Exit While
            Dim dataStart = pos
            Dim dataEnd = If(unknown, segEnd, CInt(Math.Min(CLng(segEnd), CLng(dataStart) + CLng(size))))
            If id = &H1549A966UL Then ' Info
                ParseMkvInfo(buf, dataStart, dataEnd, facts)
                sawInfo = True
            ElseIf id = &H1654AE6BUL Then ' Tracks
                ParseMkvTracks(buf, dataStart, dataEnd, facts)
                sawTracks = True
            End If
            If sawInfo AndAlso sawTracks Then Exit While
            If unknown Then Exit While
            pos = dataEnd
        End While
        Return If(HasAnyFact(facts), facts, Nothing)
    End Function

    Private Sub ParseMkvInfo(buf As Byte(), startPos As Integer, endPos As Integer, facts As VideoFacts)
        Dim tsScale = 1000000UL
        Dim durRaw As Double? = Nothing
        Dim pos = startPos
        While pos < endPos
            Dim id = 0UL
            Dim size = 0UL
            Dim unknown = False
            If Not ReadEbmlElement(buf, pos, endPos, id, size, unknown) OrElse unknown Then Exit While
            Dim dataEnd = CInt(Math.Min(CLng(endPos), CLng(pos) + CLng(size)))
            Dim dataLen = dataEnd - pos
            If id = &H2AD7B1UL AndAlso dataLen >= 1 AndAlso dataLen <= 8 Then ' TimestampScale
                tsScale = ReadUIntBe(buf, pos, dataLen)
            ElseIf id = &H4489UL Then ' Duration (float 4 or 8 bytes)
                If dataLen = 4 Then
                    durRaw = CDbl(BinaryPrimitives.ReadSingleBigEndian(buf.AsSpan(pos, 4)))
                ElseIf dataLen = 8 Then
                    durRaw = BinaryPrimitives.ReadDoubleBigEndian(buf.AsSpan(pos, 8))
                End If
            End If
            pos = dataEnd
        End While
        If durRaw.HasValue AndAlso durRaw.Value > 0 AndAlso tsScale > 0UL Then
            facts.DurationSeconds = durRaw.Value * CDbl(tsScale) / 1000000000.0
        End If
    End Sub

    Private Sub ParseMkvTracks(buf As Byte(), startPos As Integer, endPos As Integer, facts As VideoFacts)
        Dim pos = startPos
        While pos < endPos
            Dim id = 0UL
            Dim size = 0UL
            Dim unknown = False
            If Not ReadEbmlElement(buf, pos, endPos, id, size, unknown) OrElse unknown Then Exit While
            Dim dataEnd = CInt(Math.Min(CLng(endPos), CLng(pos) + CLng(size)))
            If id = &HAEUL Then ' TrackEntry
                ParseMkvTrackEntry(buf, pos, dataEnd, facts)
            End If
            pos = dataEnd
        End While
    End Sub

    Private Sub ParseMkvTrackEntry(buf As Byte(), startPos As Integer, endPos As Integer, facts As VideoFacts)
        Dim trackType = 0UL
        Dim codecId As String = Nothing
        Dim defaultDuration = 0UL
        Dim w = 0
        Dim h = 0

        Dim pos = startPos
        While pos < endPos
            Dim id = 0UL
            Dim size = 0UL
            Dim unknown = False
            If Not ReadEbmlElement(buf, pos, endPos, id, size, unknown) OrElse unknown Then Exit While
            Dim dataEnd = CInt(Math.Min(CLng(endPos), CLng(pos) + CLng(size)))
            Dim dataLen = dataEnd - pos
            Select Case id
                Case &H83UL ' TrackType
                    If dataLen >= 1 AndAlso dataLen <= 8 Then trackType = ReadUIntBe(buf, pos, dataLen)
                Case &H86UL ' CodecID
                    If dataLen > 0 AndAlso dataLen <= 128 Then codecId = Encoding.ASCII.GetString(buf, pos, dataLen).TrimEnd(ChrW(0))
                Case &H23E383UL ' DefaultDuration (ns)
                    If dataLen >= 1 AndAlso dataLen <= 8 Then defaultDuration = ReadUIntBe(buf, pos, dataLen)
                Case &HE0UL ' Video
                    Dim vp = pos
                    While vp < dataEnd
                        Dim vid = 0UL
                        Dim vsize = 0UL
                        Dim vunk = False
                        If Not ReadEbmlElement(buf, vp, dataEnd, vid, vsize, vunk) OrElse vunk Then Exit While
                        Dim vEnd = CInt(Math.Min(CLng(dataEnd), CLng(vp) + CLng(vsize)))
                        Dim vLen = vEnd - vp
                        If vid = &HB0UL AndAlso vLen >= 1 AndAlso vLen <= 4 Then
                            w = CInt(ReadUIntBe(buf, vp, vLen))
                        ElseIf vid = &HBAUL AndAlso vLen >= 1 AndAlso vLen <= 4 Then
                            h = CInt(ReadUIntBe(buf, vp, vLen))
                        End If
                        vp = vEnd
                    End While
            End Select
            pos = dataEnd
        End While

        If trackType = 1UL Then ' Video
            If Not facts.Width.HasValue AndAlso w > 0 AndAlso h > 0 Then
                facts.Width = w
                facts.Height = h
            End If
            If String.IsNullOrEmpty(facts.VideoCodec) AndAlso Not String.IsNullOrEmpty(codecId) Then
                facts.VideoCodec = MapMkvCodec(codecId)
            End If
            If Not facts.Fps.HasValue AndAlso defaultDuration > 0UL Then
                Dim fps = 1000000000.0 / CDbl(defaultDuration)
                If fps >= 0.1 AndAlso fps <= 1000.0 Then facts.Fps = Math.Round(fps, 2)
            End If
        ElseIf trackType = 2UL Then ' Audio
            If String.IsNullOrEmpty(facts.AudioCodec) AndAlso Not String.IsNullOrEmpty(codecId) Then
                facts.AudioCodec = MapMkvCodec(codecId)
            End If
        End If
    End Sub

    Private Function MapMkvCodec(codecId As String) As String
        Dim c = If(codecId, "").Trim().ToUpperInvariant()
        If c = "V_MPEG4/ISO/AVC" Then Return "H.264"
        If c = "V_MPEGH/ISO/HEVC" Then Return "H.265"
        If c = "V_VP9" Then Return "VP9"
        If c = "V_VP8" Then Return "VP8"
        If c = "V_AV1" Then Return "AV1"
        If c = "A_OPUS" Then Return "Opus"
        If c.StartsWith("A_AAC", StringComparison.Ordinal) Then Return "AAC"
        If c = "A_VORBIS" Then Return "Vorbis"
        If c = "A_AC3" Then Return "AC-3"
        If c = "A_EAC3" Then Return "E-AC-3"
        If c = "A_FLAC" Then Return "FLAC"
        If c = "A_MPEG/L3" Then Return "MP3"
        Return If(c.Length = 0, Nothing, c)
    End Function

    Private Function ReadEbmlElement(buf As Byte(), ByRef pos As Integer, endPos As Integer,
                                     ByRef id As ULong, ByRef size As ULong, ByRef unknownSize As Boolean) As Boolean
        id = 0UL
        size = 0UL
        unknownSize = False
        If Not ReadEbmlVint(buf, pos, endPos, keepMarker:=True, id, unknownSize) Then Return False
        unknownSize = False
        Return ReadEbmlVint(buf, pos, endPos, keepMarker:=False, size, unknownSize)
    End Function

    Private Function ReadEbmlVint(buf As Byte(), ByRef pos As Integer, endPos As Integer, keepMarker As Boolean,
                                  ByRef value As ULong, ByRef allOnes As Boolean) As Boolean
        value = 0UL
        allOnes = False
        If pos >= endPos Then Return False
        Dim first = buf(pos)
        If first = 0 Then Return False
        Dim mask = &H80
        Dim width = 1
        While width <= 8 AndAlso (first And mask) = 0
            mask >>= 1
            width += 1
        End While
        If width > 8 OrElse pos + width > endPos Then Return False
        Dim v = CULng(If(keepMarker, CInt(first), CInt(first) And (mask - 1)))
        Dim maxVal = CULng(mask - 1)
        For i = 1 To width - 1
            v = (v << 8) Or CULng(buf(pos + i))
            maxVal = (maxVal << 8) Or &HFFUL
        Next
        pos += width
        value = v
        allOnes = (Not keepMarker) AndAlso (v = maxVal)
        Return True
    End Function

    Private Function ReadUIntBe(buf As Byte(), offset As Integer, length As Integer) As ULong
        Dim v = 0UL
        For i = 0 To length - 1
            v = (v << 8) Or CULng(buf(offset + i))
        Next
        Return v
    End Function

    ' ---------------- AVI (RIFF) ----------------

    Private Function ReadAvi(fs As Stream) As VideoFacts
        Dim hdr(11) As Byte
        If ReadExact(fs, hdr, 0, 12) < 12 Then Return Nothing
        If Encoding.ASCII.GetString(hdr, 0, 4) <> "RIFF" OrElse Encoding.ASCII.GetString(hdr, 8, 4) <> "AVI " Then
            Return Nothing
        End If
        Dim facts As New VideoFacts()
        Dim avihMicroSec = 0UI
        Dim avihTotalFrames = 0UI
        ParseRiffList(fs, 12, fs.Length, facts, avihMicroSec, avihTotalFrames, depth:=0)
        If Not facts.DurationSeconds.HasValue AndAlso avihMicroSec > 0UI AndAlso avihTotalFrames > 0UI Then
            facts.DurationSeconds = CDbl(avihTotalFrames) * CDbl(avihMicroSec) / 1000000.0
        End If
        If Not facts.Fps.HasValue AndAlso avihMicroSec > 0UI Then
            Dim fps = 1000000.0 / CDbl(avihMicroSec)
            If fps >= 0.1 AndAlso fps <= 1000.0 Then facts.Fps = Math.Round(fps, 2)
        End If
        Return If(HasAnyFact(facts), facts, Nothing)
    End Function

    Private Sub ParseRiffList(fs As Stream, startPos As Long, endPos As Long, facts As VideoFacts,
                              ByRef avihMicroSec As UInteger, ByRef avihTotalFrames As UInteger, depth As Integer)
        If depth > 4 Then Return
        Dim pos = startPos
        Dim chHdr(7) As Byte
        Dim chunks = 0
        Dim activeStreamType = ""
        While chunks < MaxBoxes AndAlso pos + 8 <= endPos
            chunks += 1
            fs.Position = pos
            If ReadExact(fs, chHdr, 0, 8) < 8 Then Exit While
            Dim fourCc = Encoding.ASCII.GetString(chHdr, 0, 4)
            Dim size = CLng(BinaryPrimitives.ReadUInt32LittleEndian(chHdr.AsSpan(4, 4)))
            Dim padded = size + (size And 1L)
            Dim dataStart = pos + 8
            Dim dataEnd = dataStart + size
            If dataEnd > endPos Then Exit While

            If fourCc = "LIST" AndAlso size >= 4 Then
                fs.Position = dataStart
                Dim lt(3) As Byte
                If ReadExact(fs, lt, 0, 4) = 4 Then
                    Dim listType = Encoding.ASCII.GetString(lt)
                    If listType = "hdrl" OrElse listType = "strl" Then
                        ParseRiffList(fs, dataStart + 4, dataEnd, facts, avihMicroSec, avihTotalFrames, depth + 1)
                    End If
                End If
            ElseIf fourCc = "avih" AndAlso size >= 40 Then
                fs.Position = dataStart
                Dim buf(39) As Byte
                If ReadExact(fs, buf, 0, 40) = 40 Then
                    avihMicroSec = BinaryPrimitives.ReadUInt32LittleEndian(buf.AsSpan(0, 4))
                    avihTotalFrames = BinaryPrimitives.ReadUInt32LittleEndian(buf.AsSpan(16, 4))
                    Dim w = BinaryPrimitives.ReadUInt32LittleEndian(buf.AsSpan(32, 4))
                    Dim h = BinaryPrimitives.ReadUInt32LittleEndian(buf.AsSpan(36, 4))
                    If w > 0UI AndAlso w <= Integer.MaxValue AndAlso h > 0UI AndAlso h <= Integer.MaxValue Then
                        facts.Width = CInt(w)
                        facts.Height = CInt(h)
                    End If
                End If
            ElseIf fourCc = "strh" AndAlso size >= 36 Then
                fs.Position = dataStart
                Dim buf(35) As Byte
                If ReadExact(fs, buf, 0, 36) = 36 Then
                    activeStreamType = Encoding.ASCII.GetString(buf, 0, 4)
                    Dim handler = Encoding.ASCII.GetString(buf, 4, 4)
                    Dim scale = BinaryPrimitives.ReadUInt32LittleEndian(buf.AsSpan(20, 4))
                    Dim rate = BinaryPrimitives.ReadUInt32LittleEndian(buf.AsSpan(24, 4))
                    Dim length = BinaryPrimitives.ReadUInt32LittleEndian(buf.AsSpan(32, 4))
                    If activeStreamType = "vids" Then
                        If String.IsNullOrEmpty(facts.VideoCodec) Then facts.VideoCodec = MapAviCodec(handler)
                        If scale > 0UI AndAlso rate > 0UI Then
                            Dim fps = CDbl(rate) / CDbl(scale)
                            If fps >= 0.1 AndAlso fps <= 1000.0 Then
                                facts.Fps = Math.Round(fps, 2)
                                If length > 0UI Then
                                    facts.DurationSeconds = CDbl(length) / fps
                                End If
                            End If
                        End If
                    End If
                End If
            ElseIf fourCc = "strf" AndAlso activeStreamType = "auds" AndAlso size >= 2 Then
                fs.Position = dataStart
                Dim tagBuf(1) As Byte
                If ReadExact(fs, tagBuf, 0, 2) = 2 AndAlso String.IsNullOrEmpty(facts.AudioCodec) Then
                    Dim fmt = BinaryPrimitives.ReadUInt16LittleEndian(tagBuf)
                    Select Case fmt
                        Case &H1US : facts.AudioCodec = "PCM"
                        Case &H55US : facts.AudioCodec = "MP3"
                        Case &H2000US : facts.AudioCodec = "AC-3"
                        Case &HFFUS : facts.AudioCodec = "AAC"
                    End Select
                End If
            End If

            pos = dataStart + padded
        End While
    End Sub

    Private Function MapAviCodec(handler As String) As String
        Dim h = If(handler, "").Trim(ChrW(0), " "c).ToUpperInvariant()
        If h.Length = 0 Then Return Nothing
        Select Case h
            Case "H264", "AVC1", "X264" : Return "H.264"
            Case "HEVC", "H265" : Return "H.265"
            Case "XVID", "DIVX", "DX50", "FMP4" : Return "MPEG-4"
            Case "MJPG" : Return "MJPEG"
            Case Else : Return h
        End Select
    End Function

    Private Function HasAnyFact(f As VideoFacts) As Boolean
        Return f IsNot Nothing AndAlso
               (f.Width.HasValue OrElse f.Height.HasValue OrElse f.DurationSeconds.HasValue OrElse
                f.Fps.HasValue OrElse Not String.IsNullOrEmpty(f.VideoCodec) OrElse Not String.IsNullOrEmpty(f.AudioCodec))
    End Function

    Private Function ReadExact(fs As Stream, buf As Byte(), offset As Integer, count As Integer) As Integer
        Dim total = 0
        While total < count
            Dim n = fs.Read(buf, offset + total, count - total)
            If n <= 0 Then Exit While
            total += n
        End While
        Return total
    End Function

End Module
