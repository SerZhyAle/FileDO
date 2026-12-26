Option Strict On
Option Explicit On
Option Infer On

Imports System.Buffers.Binary
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Threading

Namespace FileDOCommander

    Public Enum FactOutcome
        Supported = 0
        Unsupported = 1
        Malformed = 2
        Inaccessible = 3
    End Enum

    Public NotInheritable Class MusicTags
        Public Property Title As String
        Public Property Artist As String
        Public Property Album As String
        Public Property Year As Integer?
        Public Property TrackNumber As Integer?
        Public Property Genre As String
    End Class

    Public NotInheritable Class FactResult
        Public Sub New(path As String, outcome As FactOutcome, Optional dateTaken As DateTime? = Nothing, Optional music As MusicTags = Nothing, Optional detail As String = Nothing)
            Me.Path = path
            Me.Outcome = outcome
            Me.DateTaken = dateTaken
            Me.Music = music
            Me.Detail = detail
        End Sub

        Public ReadOnly Property Path As String
        Public ReadOnly Property Outcome As FactOutcome
        Public ReadOnly Property DateTaken As DateTime?
        Public ReadOnly Property Music As MusicTags
        Public ReadOnly Property Detail As String
    End Class

    ' Read-only batched metadata reader for photo/video date-taken and music tags.
    ' Reusable by multi-rename (FILEDO-0701) and future Commander columns (M7).
    Public NotInheritable Class FactReader
        Private Sub New()
        End Sub

        Public Shared Function ReadBatch(paths As IEnumerable(Of String)) As IReadOnlyList(Of FactResult)
            If paths Is Nothing Then Return Array.Empty(Of FactResult)()
            Dim list As New List(Of FactResult)()
            For Each p In paths
                list.Add(ReadSingle(p))
            Next
            Return list
        End Function

        Public Shared Async Function ReadBatchAsync(paths As IEnumerable(Of String), Optional cancellationToken As CancellationToken = Nothing) As Task(Of IReadOnlyList(Of FactResult))
            If paths Is Nothing Then Return Array.Empty(Of FactResult)()
            Dim input = paths.ToList()
            Return Await Task.Run(Function() As IReadOnlyList(Of FactResult)
                                      Dim results(input.Count - 1) As FactResult
                                      For i = 0 To input.Count - 1
                                          cancellationToken.ThrowIfCancellationRequested()
                                          results(i) = ReadSingle(input(i))
                                      Next
                                      Return results
                                  End Function, cancellationToken).ConfigureAwait(False)
        End Function

        Public Shared Function ReadSingle(path As String) As FactResult
            If String.IsNullOrWhiteSpace(path) Then
                Return New FactResult(If(path, ""), FactOutcome.Inaccessible, detail:="empty-path")
            End If

            Dim ext As String
            Try
                ext = IO.Path.GetExtension(path).ToLowerInvariant()
            Catch ex As ArgumentException
                Return New FactResult(path, FactOutcome.Inaccessible, detail:="invalid-path")
            End Try

            If Not IsSupportedExtension(ext) Then
                If Not FileExistsSafe(path) Then
                    Return New FactResult(path, FactOutcome.Inaccessible, detail:="not-found")
                End If
                Return New FactResult(path, FactOutcome.Unsupported, detail:="unsupported-extension")
            End If

            Try
                Using fs As New FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                    Select Case ext
                        Case ".jpg", ".jpeg"
                            Return ReadJpeg(path, fs)
                        Case ".tif", ".tiff"
                            Return ReadTiffStream(path, fs)
                        Case ".png"
                            Return ReadPng(path, fs)
                        Case ".webp"
                            Return ReadWebp(path, fs)
                        Case ".mp4", ".mov", ".m4v", ".3gp"
                            Return ReadIsoBmffVideo(path, fs)
                        Case ".mp3"
                            Return ReadMp3(path, fs)
                        Case ".flac"
                            Return ReadFlac(path, fs)
                        Case ".ogg", ".oga", ".opus"
                            Return ReadOgg(path, fs)
                        Case ".m4a"
                            Return ReadM4a(path, fs)
                        Case Else
                            Return New FactResult(path, FactOutcome.Unsupported, detail:="unsupported-extension")
                    End Select
                End Using
            Catch ex As UnauthorizedAccessException
                Return New FactResult(path, FactOutcome.Inaccessible, detail:="unauthorized")
            Catch ex As IOException
                Return New FactResult(path, FactOutcome.Inaccessible, detail:="io-error")
            Catch ex As ArgumentException
                Return New FactResult(path, FactOutcome.Inaccessible, detail:="invalid-path")
            End Try
        End Function

        Private Shared Function FileExistsSafe(path As String) As Boolean
            Try
                Return File.Exists(path)
            Catch
                Return False
            End Try
        End Function

        Private Shared Function IsSupportedExtension(ext As String) As Boolean
            Select Case ext
                Case ".jpg", ".jpeg", ".tif", ".tiff", ".png", ".webp",
                     ".mp4", ".mov", ".m4v", ".3gp",
                     ".mp3", ".flac", ".ogg", ".oga", ".opus", ".m4a"
                    Return True
                Case Else
                    Return False
            End Select
        End Function

        ' ---------------- Photo EXIF ----------------

        Private Shared Function ReadJpeg(path As String, fs As Stream) As FactResult
            Dim hdr(1) As Byte
            If fs.Read(hdr, 0, 2) < 2 OrElse hdr(0) <> &HFF OrElse hdr(1) <> &HD8 Then
                Return New FactResult(path, FactOutcome.Malformed, detail:="invalid-jpeg-soi")
            End If

            Dim marker(1) As Byte
            Dim lenBuf(1) As Byte
            While fs.Read(marker, 0, 2) = 2
                If marker(0) <> &HFF Then
                    Return New FactResult(path, FactOutcome.Malformed, detail:="invalid-jpeg-marker")
                End If
                While marker(1) = &HFF
                    Dim nextB = fs.ReadByte()
                    If nextB < 0 Then Return New FactResult(path, FactOutcome.Supported)
                    marker(1) = CByte(nextB)
                End While
                If marker(1) = &HD9 OrElse marker(1) = &HDA Then
                    Exit While
                End If
                If marker(1) = &H0 OrElse (marker(1) >= &HD0 AndAlso marker(1) <= &HD7) Then
                    Continue While
                End If
                If fs.Read(lenBuf, 0, 2) < 2 Then
                    Return New FactResult(path, FactOutcome.Malformed, detail:="truncated-jpeg-segment")
                End If
                Dim segLen = BinaryPrimitives.ReadUInt16BigEndian(lenBuf)
                If segLen < 2 Then
                    Return New FactResult(path, FactOutcome.Malformed, detail:="invalid-jpeg-segment-length")
                End If
                Dim payloadLen = CInt(segLen) - 2
                If marker(1) = &HE1 AndAlso payloadLen >= 6 Then
                    Dim payload(payloadLen - 1) As Byte
                    If ReadExact(fs, payload, 0, payloadLen) < payloadLen Then
                        Return New FactResult(path, FactOutcome.Malformed, detail:="truncated-exif-segment")
                    End If
                    If payload(0) = AscW("E"c) AndAlso payload(1) = AscW("x"c) AndAlso payload(2) = AscW("i"c) AndAlso payload(3) = AscW("f"c) AndAlso payload(4) = 0 AndAlso payload(5) = 0 Then
                        Dim dt As DateTime? = Nothing
                        If Not TryParseTiffDateTaken(payload, 6, payload.Length - 6, dt) Then
                            Return New FactResult(path, FactOutcome.Malformed, detail:="malformed-exif-tiff")
                        End If
                        Return New FactResult(path, FactOutcome.Supported, dateTaken:=dt)
                    End If
                Else
                    If fs.Position + payloadLen > fs.Length Then
                        Return New FactResult(path, FactOutcome.Malformed, detail:="truncated-jpeg-segment")
                    End If
                    fs.Seek(payloadLen, SeekOrigin.Current)
                End If
            End While
            Return New FactResult(path, FactOutcome.Supported)
        End Function

        Private Shared Function ReadTiffStream(path As String, fs As Stream) As FactResult
            If fs.Length < 8 OrElse fs.Length > 64 * 1024 * 1024 Then
                Return New FactResult(path, FactOutcome.Malformed, detail:="invalid-tiff-size")
            End If
            Dim buf(CInt(fs.Length - 1)) As Byte
            If ReadExact(fs, buf, 0, buf.Length) < buf.Length Then
                Return New FactResult(path, FactOutcome.Malformed, detail:="truncated-tiff")
            End If
            Dim dt As DateTime? = Nothing
            If Not TryParseTiffDateTaken(buf, 0, buf.Length, dt) Then
                Return New FactResult(path, FactOutcome.Malformed, detail:="malformed-tiff")
            End If
            Return New FactResult(path, FactOutcome.Supported, dateTaken:=dt)
        End Function

        Private Shared Function ReadPng(path As String, fs As Stream) As FactResult
            Dim sig(7) As Byte
            If ReadExact(fs, sig, 0, 8) < 8 OrElse sig(0) <> &H89 OrElse sig(1) <> &H50 OrElse sig(2) <> &H4E OrElse sig(3) <> &H47 Then
                Return New FactResult(path, FactOutcome.Malformed, detail:="invalid-png-signature")
            End If
            Dim hdr(7) As Byte
            While ReadExact(fs, hdr, 0, 8) = 8
                Dim chunkLen = BinaryPrimitives.ReadUInt32BigEndian(hdr.AsSpan(0, 4))
                Dim chunkType = Encoding.ASCII.GetString(hdr, 4, 4)
                If chunkLen > 16 * 1024 * 1024 OrElse fs.Position + chunkLen + 4 > fs.Length Then
                    Return New FactResult(path, FactOutcome.Malformed, detail:="truncated-png-chunk")
                End If
                If chunkType = "eXIf" Then
                    Dim data(CInt(chunkLen - 1)) As Byte
                    If ReadExact(fs, data, 0, data.Length) < data.Length Then
                        Return New FactResult(path, FactOutcome.Malformed, detail:="truncated-png-exif")
                    End If
                    Dim dt As DateTime? = Nothing
                    If Not TryParseTiffDateTaken(data, 0, data.Length, dt) Then
                        Return New FactResult(path, FactOutcome.Malformed, detail:="malformed-png-exif")
                    End If
                    Return New FactResult(path, FactOutcome.Supported, dateTaken:=dt)
                End If
                fs.Seek(CLng(chunkLen) + 4, SeekOrigin.Current)
                If chunkType = "IEND" Then Exit While
            End While
            Return New FactResult(path, FactOutcome.Supported)
        End Function

        Private Shared Function ReadWebp(path As String, fs As Stream) As FactResult
            Dim hdr(11) As Byte
            If ReadExact(fs, hdr, 0, 12) < 12 OrElse Encoding.ASCII.GetString(hdr, 0, 4) <> "RIFF" OrElse Encoding.ASCII.GetString(hdr, 8, 4) <> "WEBP" Then
                Return New FactResult(path, FactOutcome.Malformed, detail:="invalid-webp-header")
            End If
            Dim chunkHdr(7) As Byte
            While ReadExact(fs, chunkHdr, 0, 8) = 8
                Dim fourCc = Encoding.ASCII.GetString(chunkHdr, 0, 4)
                Dim size = BinaryPrimitives.ReadUInt32LittleEndian(chunkHdr.AsSpan(4, 4))
                Dim paddedSize = CLng(size) + (CLng(size) And 1L)
                If fs.Position + size > fs.Length Then
                    Return New FactResult(path, FactOutcome.Malformed, detail:="truncated-webp-chunk")
                End If
                If fourCc = "EXIF" Then
                    Dim data(CInt(size - 1)) As Byte
                    If ReadExact(fs, data, 0, data.Length) < data.Length Then
                        Return New FactResult(path, FactOutcome.Malformed, detail:="truncated-webp-exif")
                    End If
                    Dim exifOffset = 0
                    If data.Length >= 6 AndAlso data(0) = AscW("E"c) AndAlso data(1) = AscW("x"c) AndAlso data(2) = AscW("i"c) AndAlso data(3) = AscW("f"c) AndAlso data(4) = 0 AndAlso data(5) = 0 Then
                        exifOffset = 6
                    End If
                    Dim dt As DateTime? = Nothing
                    If Not TryParseTiffDateTaken(data, exifOffset, data.Length - exifOffset, dt) Then
                        Return New FactResult(path, FactOutcome.Malformed, detail:="malformed-webp-exif")
                    End If
                    Return New FactResult(path, FactOutcome.Supported, dateTaken:=dt)
                End If
                fs.Seek(Math.Min(paddedSize, fs.Length - fs.Position), SeekOrigin.Current)
            End While
            Return New FactResult(path, FactOutcome.Supported)
        End Function

        Private Shared Function TryParseTiffDateTaken(tiff As Byte(), tiffOffset As Integer, tiffLength As Integer, ByRef dateTaken As DateTime?) As Boolean
            dateTaken = Nothing
            If tiffLength < 8 Then Return False
            Dim le As Boolean
            If tiff(tiffOffset) = AscW("I"c) AndAlso tiff(tiffOffset + 1) = AscW("I"c) Then
                le = True
            ElseIf tiff(tiffOffset) = AscW("M"c) AndAlso tiff(tiffOffset + 1) = AscW("M"c) Then
                le = False
            Else
                Return False
            End If

            Dim magic = ReadU16(tiff, tiffOffset + 2, le)
            If magic <> 42 Then Return False
            Dim ifd0Offset = CInt(ReadU32(tiff, tiffOffset + 4, le))
            If ifd0Offset < 8 OrElse ifd0Offset + 2 > tiffLength Then Return False

            Dim exifIfdOffset As Integer = -1
            Dim ifd0Date As DateTime? = Nothing
            If Not TryScanIfd(tiff, tiffOffset, tiffLength, ifd0Offset, le, exifIfdOffset, ifd0Date) Then Return False

            If exifIfdOffset > 0 Then
                Dim dummy As Integer = -1
                Dim exifDate As DateTime? = Nothing
                If Not TryScanIfd(tiff, tiffOffset, tiffLength, exifIfdOffset, le, dummy, exifDate) Then Return False
                If exifDate.HasValue Then
                    dateTaken = exifDate
                    Return True
                End If
            End If

            dateTaken = ifd0Date
            Return True
        End Function

        Private Shared Function TryScanIfd(tiff As Byte(), tiffOffset As Integer, tiffLength As Integer, offset As Integer, le As Boolean, ByRef exifIfdOffset As Integer, ByRef bestDate As DateTime?) As Boolean
            If offset < 0 OrElse offset + 2 > tiffLength Then Return False
            Dim count = CInt(ReadU16(tiff, tiffOffset + offset, le))
            Dim tableEnd = offset + 2 + count * 12
            If tableEnd > tiffLength Then Return False

            Dim dtOrig As DateTime? = Nothing
            Dim dtDig As DateTime? = Nothing
            Dim dtModify As DateTime? = Nothing

            For i = 0 To count - 1
                Dim entryAbs = tiffOffset + offset + 2 + i * 12
                Dim tag = ReadU16(tiff, entryAbs, le)
                Dim typ = ReadU16(tiff, entryAbs + 2, le)
                Dim cnt = ReadU32(tiff, entryAbs + 4, le)
                Dim valOrOff = ReadU32(tiff, entryAbs + 8, le)

                If tag = &H8769 AndAlso cnt = 1 Then
                    exifIfdOffset = CInt(valOrOff)
                ElseIf (tag = &H9003 OrElse tag = &H9004 OrElse tag = &H132) AndAlso typ = 2 AndAlso cnt >= 19 AndAlso cnt <= 64 Then
                    Dim strOff = CInt(valOrOff)
                    If strOff >= 0 AndAlso strOff + CInt(cnt) <= tiffLength Then
                        Dim raw = Encoding.ASCII.GetString(tiff, tiffOffset + strOff, CInt(cnt)).TrimEnd(ChrW(0), " "c)
                        Dim parsed As DateTime
                        If DateTime.TryParseExact(raw, "yyyy:MM:dd HH:mm:ss", CultureInfo.InvariantCulture, DateTimeStyles.None, parsed) Then
                            If tag = &H9003 Then
                                dtOrig = parsed
                            ElseIf tag = &H9004 Then
                                dtDig = parsed
                            Else
                                dtModify = parsed
                            End If
                        End If
                    End If
                End If
            Next

            bestDate = If(dtOrig, If(dtDig, dtModify))
            Return True
        End Function

        ' ---------------- Video (ISO BMFF: MP4/MOV/M4V/3GP) ----------------

        Private Shared Function ReadIsoBmffVideo(path As String, fs As Stream) As FactResult
            Dim dt As DateTime? = Nothing
            Dim ok = TryReadMoovCreationTime(fs, 0, fs.Length, dt)
            If Not ok Then
                Return New FactResult(path, FactOutcome.Malformed, detail:="malformed-isobmff")
            End If
            Return New FactResult(path, FactOutcome.Supported, dateTaken:=dt)
        End Function

        Private Shared Function TryReadMoovCreationTime(fs As Stream, startPos As Long, endPos As Long, ByRef dateTaken As DateTime?) As Boolean
            dateTaken = Nothing
            fs.Position = startPos
            Dim hdr(7) As Byte
            Dim sawFtyp = False
            While fs.Position + 8 <= endPos
                Dim boxStart = fs.Position
                If ReadExact(fs, hdr, 0, 8) < 8 Then Return False
                Dim size32 = BinaryPrimitives.ReadUInt32BigEndian(hdr.AsSpan(0, 4))
                Dim boxType = Encoding.ASCII.GetString(hdr, 4, 4)
                Dim boxSize As Long
                Dim headerLen As Long = 8
                If size32 = 1 Then
                    Dim ext(7) As Byte
                    If ReadExact(fs, ext, 0, 8) < 8 Then Return False
                    boxSize = CLng(BinaryPrimitives.ReadUInt64BigEndian(ext))
                    headerLen = 16
                ElseIf size32 = 0 Then
                    boxSize = endPos - boxStart
                Else
                    boxSize = CLng(size32)
                End If
                If boxSize < headerLen OrElse boxStart + boxSize > endPos Then Return False

                If boxType = "ftyp" Then
                    sawFtyp = True
                ElseIf boxType = "moov" Then
                    Return TryReadMvhdInMoov(fs, boxStart + headerLen, boxStart + boxSize, dateTaken)
                End If
                fs.Position = boxStart + boxSize
            End While
            Return sawFtyp
        End Function

        Private Shared Function TryReadMvhdInMoov(fs As Stream, startPos As Long, endPos As Long, ByRef dateTaken As DateTime?) As Boolean
            fs.Position = startPos
            Dim hdr(7) As Byte
            While fs.Position + 8 <= endPos
                Dim boxStart = fs.Position
                If ReadExact(fs, hdr, 0, 8) < 8 Then Return False
                Dim size32 = BinaryPrimitives.ReadUInt32BigEndian(hdr.AsSpan(0, 4))
                Dim boxType = Encoding.ASCII.GetString(hdr, 4, 4)
                Dim boxSize = If(size32 = 0, endPos - boxStart, CLng(size32))
                If boxSize < 8 OrElse boxStart + boxSize > endPos Then Return False
                If boxType = "mvhd" Then
                    Dim verFlags(3) As Byte
                    If ReadExact(fs, verFlags, 0, 4) < 4 Then Return False
                    Dim version = verFlags(0)
                    Dim secs As ULong
                    If version = 0 Then
                        Dim b(3) As Byte
                        If ReadExact(fs, b, 0, 4) < 4 Then Return False
                        secs = BinaryPrimitives.ReadUInt32BigEndian(b)
                    ElseIf version = 1 Then
                        Dim b(7) As Byte
                        If ReadExact(fs, b, 0, 8) < 8 Then Return False
                        secs = BinaryPrimitives.ReadUInt64BigEndian(b)
                    Else
                        Return False
                    End If
                    If secs > 0 AndAlso secs < 10000000000UL Then
                        Dim epoch As New DateTime(1904, 1, 1, 0, 0, 0, DateTimeKind.Utc)
                        dateTaken = epoch.AddSeconds(CDbl(secs)).ToLocalTime()
                    End If
                    Return True
                End If
                fs.Position = boxStart + boxSize
            End While
            Return True
        End Function

        ' ---------------- Music Tags ----------------

        Private Shared Function ReadMp3(path As String, fs As Stream) As FactResult
            Dim tags As New MusicTags()
            Dim hdr(9) As Byte
            If fs.Length >= 10 AndAlso ReadExact(fs, hdr, 0, 10) = 10 AndAlso hdr(0) = AscW("I"c) AndAlso hdr(1) = AscW("D"c) AndAlso hdr(2) = AscW("3"c) Then
                Dim verMajor = hdr(3)
                Dim tagSize = ((CInt(hdr(6)) And &H7F) << 21) Or ((CInt(hdr(7)) And &H7F) << 14) Or ((CInt(hdr(8)) And &H7F) << 7) Or (CInt(hdr(9)) And &H7F)
                If tagSize < 0 OrElse 10L + tagSize > fs.Length Then
                    Return New FactResult(path, FactOutcome.Malformed, detail:="truncated-id3v2")
                End If
                Dim buf(tagSize - 1) As Byte
                If ReadExact(fs, buf, 0, tagSize) < tagSize Then
                    Return New FactResult(path, FactOutcome.Malformed, detail:="truncated-id3v2-body")
                End If
                ParseId3v2Frames(buf, verMajor, tags)
                Return New FactResult(path, FactOutcome.Supported, music:=tags)
            End If

            If fs.Length >= 128 Then
                fs.Position = fs.Length - 128
                Dim v1(127) As Byte
                If ReadExact(fs, v1, 0, 128) = 128 AndAlso v1(0) = AscW("T"c) AndAlso v1(1) = AscW("A"c) AndAlso v1(2) = AscW("G"c) Then
                    tags.Title = NullIfEmpty(Encoding.Latin1.GetString(v1, 3, 30).TrimEnd(ChrW(0), " "c))
                    tags.Artist = NullIfEmpty(Encoding.Latin1.GetString(v1, 33, 30).TrimEnd(ChrW(0), " "c))
                    tags.Album = NullIfEmpty(Encoding.Latin1.GetString(v1, 63, 30).TrimEnd(ChrW(0), " "c))
                    Dim yr As Integer
                    If Integer.TryParse(Encoding.Latin1.GetString(v1, 93, 4).TrimEnd(ChrW(0), " "c), yr) Then tags.Year = yr
                    Return New FactResult(path, FactOutcome.Supported, music:=tags)
                End If
            End If

            Return New FactResult(path, FactOutcome.Malformed, detail:="missing-id3-or-audio")
        End Function

        Private Shared Sub ParseId3v2Frames(buf As Byte(), verMajor As Byte, tags As MusicTags)
            Dim pos = 0
            Dim isV22 = (verMajor = 2)
            Dim frameHdrLen = If(isV22, 6, 10)
            While pos + frameHdrLen <= buf.Length
                If buf(pos) = 0 Then Exit While
                Dim frameId = Encoding.ASCII.GetString(buf, pos, If(isV22, 3, 4))
                Dim frameSize As Integer
                If isV22 Then
                    frameSize = (CInt(buf(pos + 3)) << 16) Or (CInt(buf(pos + 4)) << 8) Or CInt(buf(pos + 5))
                ElseIf verMajor = 4 Then
                    frameSize = ((CInt(buf(pos + 4)) And &H7F) << 21) Or ((CInt(buf(pos + 5)) And &H7F) << 14) Or ((CInt(buf(pos + 6)) And &H7F) << 7) Or (CInt(buf(pos + 7)) And &H7F)
                Else
                    frameSize = (CInt(buf(pos + 4)) << 24) Or (CInt(buf(pos + 5)) << 16) Or (CInt(buf(pos + 6)) << 8) Or CInt(buf(pos + 7))
                End If
                pos += frameHdrLen
                If frameSize <= 0 OrElse pos + frameSize > buf.Length Then Exit While
                Dim text = DecodeId3Text(buf, pos, frameSize)
                Select Case frameId
                    Case "TIT2", "TT2" : tags.Title = NullIfEmpty(text)
                    Case "TPE1", "TP1" : tags.Artist = NullIfEmpty(text)
                    Case "TALB", "TAL" : tags.Album = NullIfEmpty(text)
                    Case "TYER", "TDRC", "TYE" : tags.Year = ParseLeadingInt(text)
                    Case "TRCK", "TRK" : tags.TrackNumber = ParseLeadingInt(text)
                    Case "TCON", "TCO" : tags.Genre = NullIfEmpty(text)
                End Select
                pos += frameSize
            End While
        End Sub

        Private Shared Function DecodeId3Text(buf As Byte(), offset As Integer, count As Integer) As String
            If count < 2 Then Return ""
            Dim enc = buf(offset)
            Dim s As String
            Select Case enc
                Case 0 : s = Encoding.Latin1.GetString(buf, offset + 1, count - 1)
                Case 1 : s = Encoding.Unicode.GetString(buf, offset + 1, count - 1).TrimStart(ChrW(&HFEFF))
                Case 2 : s = Encoding.BigEndianUnicode.GetString(buf, offset + 1, count - 1)
                Case 3 : s = Encoding.UTF8.GetString(buf, offset + 1, count - 1)
                Case Else : s = Encoding.UTF8.GetString(buf, offset + 1, count - 1)
            End Select
            Return s.TrimEnd(ChrW(0), " "c)
        End Function

        Private Shared Function ReadFlac(path As String, fs As Stream) As FactResult
            Dim sig(3) As Byte
            If ReadExact(fs, sig, 0, 4) < 4 OrElse Encoding.ASCII.GetString(sig) <> "fLaC" Then
                Return New FactResult(path, FactOutcome.Malformed, detail:="invalid-flac-signature")
            End If
            Dim tags As New MusicTags()
            Dim hdr(3) As Byte
            Dim isLast = False
            While Not isLast AndAlso ReadExact(fs, hdr, 0, 4) = 4
                isLast = (hdr(0) And &H80) <> 0
                Dim blockType = hdr(0) And &H7F
                Dim blockLen = (CInt(hdr(1)) << 16) Or (CInt(hdr(2)) << 8) Or CInt(hdr(3))
                If fs.Position + blockLen > fs.Length Then
                    Return New FactResult(path, FactOutcome.Malformed, detail:="truncated-flac-block")
                End If
                If blockType = 4 Then
                    Dim data(blockLen - 1) As Byte
                    If ReadExact(fs, data, 0, blockLen) < blockLen Then
                        Return New FactResult(path, FactOutcome.Malformed, detail:="truncated-flac-vorbis-comment")
                    End If
                    If Not TryParseVorbisComment(data, 0, data.Length, tags) Then
                        Return New FactResult(path, FactOutcome.Malformed, detail:="malformed-flac-vorbis-comment")
                    End If
                    Return New FactResult(path, FactOutcome.Supported, music:=tags)
                End If
                fs.Seek(blockLen, SeekOrigin.Current)
            End While
            Return New FactResult(path, FactOutcome.Supported, music:=tags)
        End Function

        Private Shared Function ReadOgg(path As String, fs As Stream) As FactResult
            Dim hdr(26) As Byte
            If ReadExact(fs, hdr, 0, 27) < 27 OrElse Encoding.ASCII.GetString(hdr, 0, 4) <> "OggS" Then
                Return New FactResult(path, FactOutcome.Malformed, detail:="invalid-ogg-signature")
            End If
            fs.Position = 0
            Dim scanLen = CInt(Math.Min(fs.Length, 256 * 1024))
            Dim buf(scanLen - 1) As Byte
            If ReadExact(fs, buf, 0, scanLen) < scanLen Then
                Return New FactResult(path, FactOutcome.Malformed, detail:="truncated-ogg")
            End If
            Dim tags As New MusicTags()
            Dim idx = IndexOfAscii(buf, ChrW(3) & "vorbis")
            If idx >= 0 Then
                If Not TryParseVorbisComment(buf, idx + 7, buf.Length - (idx + 7), tags) Then
                    Return New FactResult(path, FactOutcome.Malformed, detail:="malformed-ogg-vorbis-comment")
                End If
                Return New FactResult(path, FactOutcome.Supported, music:=tags)
            End If
            idx = IndexOfAscii(buf, "OpusTags")
            If idx >= 0 Then
                If Not TryParseVorbisComment(buf, idx + 8, buf.Length - (idx + 8), tags) Then
                    Return New FactResult(path, FactOutcome.Malformed, detail:="malformed-opus-tags")
                End If
                Return New FactResult(path, FactOutcome.Supported, music:=tags)
            End If
            Return New FactResult(path, FactOutcome.Supported, music:=tags)
        End Function

        Private Shared Function TryParseVorbisComment(data As Byte(), dataOffset As Integer, dataLength As Integer, tags As MusicTags) As Boolean
            If dataLength < 8 Then Return False
            Dim vendorLen = ReadU32(data, dataOffset, True)
            Dim pos As Long = 4L + CLng(vendorLen)
            If pos + 4 > dataLength Then Return False
            Dim count = ReadU32(data, dataOffset + CInt(pos), True)
            pos += 4
            For i As UInteger = 0 To If(count = 0UI, 0UI, count - 1UI)
                If count = 0UI Then Exit For
                If pos + 4 > dataLength Then Return False
                Dim itemLen = ReadU32(data, dataOffset + CInt(pos), True)
                pos += 4
                If pos + CLng(itemLen) > dataLength Then Return False
                Dim kv = Encoding.UTF8.GetString(data, dataOffset + CInt(pos), CInt(itemLen))
                pos += CLng(itemLen)
                Dim eq = kv.IndexOf("="c)
                If eq > 0 Then
                    Dim k = kv.Substring(0, eq).ToUpperInvariant()
                    Dim v = kv.Substring(eq + 1).Trim()
                    Select Case k
                        Case "TITLE" : tags.Title = NullIfEmpty(v)
                        Case "ARTIST" : tags.Artist = NullIfEmpty(v)
                        Case "ALBUM" : tags.Album = NullIfEmpty(v)
                        Case "DATE", "YEAR" : tags.Year = ParseLeadingInt(v)
                        Case "TRACKNUMBER" : tags.TrackNumber = ParseLeadingInt(v)
                        Case "GENRE" : tags.Genre = NullIfEmpty(v)
                    End Select
                End If
            Next
            Return True
        End Function

        Private Shared Function ReadM4a(path As String, fs As Stream) As FactResult
            Dim dt As DateTime? = Nothing
            If Not TryReadMoovCreationTime(fs, 0, fs.Length, dt) Then
                Return New FactResult(path, FactOutcome.Malformed, detail:="malformed-m4a")
            End If
            Return New FactResult(path, FactOutcome.Supported, dateTaken:=dt, music:=New MusicTags())
        End Function

        ' ---------------- Helpers ----------------

        Private Shared Function ReadExact(fs As Stream, buf As Byte(), offset As Integer, count As Integer) As Integer
            Dim total = 0
            While total < count
                Dim n = fs.Read(buf, offset + total, count - total)
                If n <= 0 Then Exit While
                total += n
            End While
            Return total
        End Function

        Private Shared Function ReadU16(buf As Byte(), offset As Integer, le As Boolean) As UShort
            If le Then
                Return CUShort(CInt(buf(offset)) Or (CInt(buf(offset + 1)) << 8))
            End If
            Return CUShort((CInt(buf(offset)) << 8) Or CInt(buf(offset + 1)))
        End Function

        Private Shared Function ReadU32(buf As Byte(), offset As Integer, le As Boolean) As UInteger
            If le Then
                Return CUInt(CULng(buf(offset)) Or (CULng(buf(offset + 1)) << 8) Or (CULng(buf(offset + 2)) << 16) Or (CULng(buf(offset + 3)) << 24))
            End If
            Return CUInt((CULng(buf(offset)) << 24) Or (CULng(buf(offset + 1)) << 16) Or (CULng(buf(offset + 2)) << 8) Or CULng(buf(offset + 3)))
        End Function

        Private Shared Function NullIfEmpty(s As String) As String
            Return If(String.IsNullOrWhiteSpace(s), Nothing, s)
        End Function

        Private Shared Function ParseLeadingInt(s As String) As Integer?
            If String.IsNullOrWhiteSpace(s) Then Return Nothing
            Dim digits As New StringBuilder()
            For Each ch In s.Trim()
                If Char.IsDigit(ch) Then
                    digits.Append(ch)
                ElseIf digits.Length > 0 Then
                    Exit For
                End If
            Next
            Dim n As Integer
            If digits.Length > 0 AndAlso Integer.TryParse(digits.ToString(), n) Then Return n
            Return Nothing
        End Function

        Private Shared Function IndexOfAscii(buf As Byte(), needle As String) As Integer
            Dim nBytes = Encoding.Latin1.GetBytes(needle)
            For i = 0 To buf.Length - nBytes.Length
                Dim match = True
                For j = 0 To nBytes.Length - 1
                    If buf(i + j) <> nBytes(j) Then
                        match = False
                        Exit For
                    End If
                Next
                If match Then Return i
            Next
            Return -1
        End Function
    End Class

End Namespace
