Option Strict On
Option Explicit On
Option Infer On

Imports System.Buffers.Binary
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes

' Parsed picture dimensions, colour/bit depth, and EXIF camera details (FILEDO-1534).
Public NotInheritable Class ImageFacts
    Public Property Width As Integer?
    Public Property Height As Integer?
    Public Property BitDepth As Integer?
    Public Property Camera As String
    Public Property Iso As Integer?
    Public Property Exposure As String
    Public Property Aperture As String
    Public Property FocalLength As String
    Public Property Orientation As Integer?

    Public Function DimensionsText() As String
        If Width.HasValue AndAlso Height.HasValue AndAlso Width.Value > 0 AndAlso Height.Value > 0 Then
            Return Width.Value.ToString(CultureInfo.InvariantCulture) & " x " & Height.Value.ToString(CultureInfo.InvariantCulture)
        End If
        Return Nothing
    End Function
End Class

' Pure managed read-only parser for starter picture column add-on (FILEDO-1534).
' Supports JPEG, PNG, GIF, BMP, WebP, TIFF, and ICO with bounded reads and no UI/GDI+ dependencies.
Public Module StarterImageFacts

    Private Const MaxTiffBytes As Integer = 4 * 1024 * 1024
    Private Const MaxSegmentBytes As Integer = 2 * 1024 * 1024
    Private Const MaxScanChunks As Integer = 2048

    Public Function Read(filePath As String) As ImageFacts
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
                    Case ".jpg", ".jpeg"
                        Return ReadJpeg(fs)
                    Case ".png"
                        Return ReadPng(fs)
                    Case ".gif"
                        Return ReadGif(fs)
                    Case ".bmp"
                        Return ReadBmp(fs)
                    Case ".webp"
                        Return ReadWebp(fs)
                    Case ".tif", ".tiff"
                        Return ReadTiff(fs)
                    Case ".ico"
                        Return ReadIco(fs)
                    Case Else
                        Return Nothing
                End Select
            End Using
        Catch
            Return Nothing
        End Try
    End Function

    Public Function ToJsonRow(facts As ImageFacts) As JsonObject
        Dim row As New JsonObject()
        If facts Is Nothing Then Return row
        Dim dims = facts.DimensionsText()
        If Not String.IsNullOrEmpty(dims) Then row("dimensions") = dims
        If facts.Width.HasValue AndAlso facts.Width.Value > 0 Then row("width") = facts.Width.Value
        If facts.Height.HasValue AndAlso facts.Height.Value > 0 Then row("height") = facts.Height.Value
        If facts.BitDepth.HasValue AndAlso facts.BitDepth.Value > 0 Then row("bitDepth") = facts.BitDepth.Value
        If Not String.IsNullOrEmpty(facts.Camera) Then row("camera") = facts.Camera
        If facts.Iso.HasValue AndAlso facts.Iso.Value > 0 Then row("iso") = facts.Iso.Value
        If Not String.IsNullOrEmpty(facts.Exposure) Then row("exposure") = facts.Exposure
        If Not String.IsNullOrEmpty(facts.Aperture) Then row("aperture") = facts.Aperture
        If Not String.IsNullOrEmpty(facts.FocalLength) Then row("focalLength") = facts.FocalLength
        If facts.Orientation.HasValue AndAlso facts.Orientation.Value > 0 Then row("orientation") = facts.Orientation.Value
        Return row
    End Function

    Private Function ReadJpeg(fs As Stream) As ImageFacts
        Dim soi(1) As Byte
        If ReadExact(fs, soi, 0, 2) < 2 OrElse soi(0) <> &HFF OrElse soi(1) <> &HD8 Then Return Nothing
        Dim facts As New ImageFacts()
        Dim marker(1) As Byte
        Dim lenBuf(1) As Byte
        Dim segments = 0
        While segments < MaxScanChunks AndAlso ReadExact(fs, marker, 0, 2) = 2
            segments += 1
            If marker(0) <> &HFF Then Exit While
            Dim code = marker(1)
            While code = &HFF
                Dim nb = fs.ReadByte()
                If nb < 0 Then Return facts
                code = CByte(nb)
            End While
            If code = &HD9 OrElse code = &HDA Then Exit While
            If code = &H0 OrElse (code >= &HD0 AndAlso code <= &HD7) Then Continue While
            If ReadExact(fs, lenBuf, 0, 2) < 2 Then Exit While
            Dim segLen = CInt(BinaryPrimitives.ReadUInt16BigEndian(lenBuf))
            If segLen < 2 Then Exit While
            Dim payloadLen = segLen - 2
            Dim nextPos = fs.Position + payloadLen
            If nextPos > fs.Length Then Exit While

            If IsSofMarker(code) AndAlso payloadLen >= 6 Then
                Dim sof(5) As Byte
                If ReadExact(fs, sof, 0, 6) = 6 Then
                    Dim precision = CInt(sof(0))
                    Dim h = CInt(BinaryPrimitives.ReadUInt16BigEndian(sof.AsSpan(1, 2)))
                    Dim w = CInt(BinaryPrimitives.ReadUInt16BigEndian(sof.AsSpan(3, 2)))
                    Dim components = CInt(sof(5))
                    If w > 0 AndAlso h > 0 Then
                        facts.Width = w
                        facts.Height = h
                    End If
                    If precision > 0 AndAlso components > 0 Then
                        facts.BitDepth = precision * components
                    End If
                End If
            ElseIf code = &HE1 AndAlso payloadLen >= 6 AndAlso payloadLen <= MaxSegmentBytes Then
                Dim payload(payloadLen - 1) As Byte
                If ReadExact(fs, payload, 0, payloadLen) = payloadLen Then
                    If payload(0) = AscW("E"c) AndAlso payload(1) = AscW("x"c) AndAlso
                       payload(2) = AscW("i"c) AndAlso payload(3) = AscW("f"c) AndAlso
                       payload(4) = 0 AndAlso payload(5) = 0 Then
                        ParseTiffIntoFacts(payload, 6, payload.Length - 6, facts, includeDimensions:=False)
                    End If
                End If
            End If

            fs.Position = nextPos
            If facts.Width.HasValue AndAlso Not String.IsNullOrEmpty(facts.Camera) AndAlso facts.Iso.HasValue Then
                Exit While
            End If
        End While
        Return If(HasAnyFact(facts), facts, Nothing)
    End Function

    Private Function IsSofMarker(code As Byte) As Boolean
        Return (code >= &HC0 AndAlso code <= &HC3) OrElse
               (code >= &HC5 AndAlso code <= &HC7) OrElse
               (code >= &HC9 AndAlso code <= &HCB) OrElse
               (code >= &HCD AndAlso code <= &HCF)
    End Function

    Private Function ReadPng(fs As Stream) As ImageFacts
        Dim sig(7) As Byte
        If ReadExact(fs, sig, 0, 8) < 8 OrElse
           sig(0) <> &H89 OrElse sig(1) <> &H50 OrElse sig(2) <> &H4E OrElse sig(3) <> &H47 OrElse
           sig(4) <> &HD OrElse sig(5) <> &HA OrElse sig(6) <> &H1A OrElse sig(7) <> &HA Then
            Return Nothing
        End If
        Dim facts As New ImageFacts()
        Dim hdr(7) As Byte
        Dim chunks = 0
        While chunks < MaxScanChunks AndAlso ReadExact(fs, hdr, 0, 8) = 8
            chunks += 1
            Dim chunkLen = CLng(BinaryPrimitives.ReadUInt32BigEndian(hdr.AsSpan(0, 4)))
            Dim chunkType = Encoding.ASCII.GetString(hdr, 4, 4)
            Dim dataStart = fs.Position
            Dim nextPos = dataStart + chunkLen + 4
            If chunkLen < 0 OrElse nextPos > fs.Length Then Exit While

            If chunkType = "IHDR" AndAlso chunkLen >= 13 Then
                Dim ihdr(12) As Byte
                If ReadExact(fs, ihdr, 0, 13) = 13 Then
                    Dim w = BinaryPrimitives.ReadUInt32BigEndian(ihdr.AsSpan(0, 4))
                    Dim h = BinaryPrimitives.ReadUInt32BigEndian(ihdr.AsSpan(4, 4))
                    Dim bitDepth = CInt(ihdr(8))
                    Dim colorType = CInt(ihdr(9))
                    If w > 0 AndAlso w <= Integer.MaxValue AndAlso h > 0 AndAlso h <= Integer.MaxValue Then
                        facts.Width = CInt(w)
                        facts.Height = CInt(h)
                    End If
                    Dim channels = PngChannels(colorType)
                    If bitDepth > 0 AndAlso channels > 0 Then
                        facts.BitDepth = bitDepth * channels
                    End If
                End If
            ElseIf chunkType = "eXIf" AndAlso chunkLen >= 8 AndAlso chunkLen <= MaxSegmentBytes Then
                Dim data(CInt(chunkLen - 1)) As Byte
                If ReadExact(fs, data, 0, data.Length) = data.Length Then
                    Dim off = 0
                    If data.Length >= 6 AndAlso data(0) = AscW("E"c) AndAlso data(1) = AscW("x"c) AndAlso
                       data(2) = AscW("i"c) AndAlso data(3) = AscW("f"c) AndAlso data(4) = 0 AndAlso data(5) = 0 Then
                        off = 6
                    End If
                    ParseTiffIntoFacts(data, off, data.Length - off, facts, includeDimensions:=False)
                End If
            ElseIf chunkType = "IEND" Then
                Exit While
            End If

            fs.Position = nextPos
        End While
        Return If(HasAnyFact(facts), facts, Nothing)
    End Function

    Private Function PngChannels(colorType As Integer) As Integer
        Select Case colorType
            Case 0 : Return 1 ' Grayscale
            Case 2 : Return 3 ' RGB
            Case 3 : Return 1 ' Indexed
            Case 4 : Return 2 ' Grayscale + Alpha
            Case 6 : Return 4 ' RGBA
            Case Else : Return 0
        End Select
    End Function

    Private Function ReadGif(fs As Stream) As ImageFacts
        Dim hdr(10) As Byte
        If ReadExact(fs, hdr, 0, 11) < 11 Then Return Nothing
        Dim sig = Encoding.ASCII.GetString(hdr, 0, 6)
        If sig <> "GIF87a" AndAlso sig <> "GIF89a" Then Return Nothing
        Dim w = CInt(BinaryPrimitives.ReadUInt16LittleEndian(hdr.AsSpan(6, 2)))
        Dim h = CInt(BinaryPrimitives.ReadUInt16LittleEndian(hdr.AsSpan(8, 2)))
        Dim packed = CInt(hdr(10))
        Dim depth = If((packed And &H80) <> 0, (packed And &H7) + 1, 8)
        If w <= 0 OrElse h <= 0 Then Return Nothing
        Return New ImageFacts() With {.Width = w, .Height = h, .BitDepth = depth}
    End Function

    Private Function ReadBmp(fs As Stream) As ImageFacts
        Dim hdr(31) As Byte
        Dim got = ReadExact(fs, hdr, 0, hdr.Length)
        If got < 26 OrElse hdr(0) <> AscW("B"c) OrElse hdr(1) <> AscW("M"c) Then Return Nothing
        Dim dibSize = BinaryPrimitives.ReadUInt32LittleEndian(hdr.AsSpan(14, 4))
        Dim facts As New ImageFacts()
        If dibSize = 12 Then
            Dim w = CInt(BinaryPrimitives.ReadUInt16LittleEndian(hdr.AsSpan(18, 2)))
            Dim h = CInt(BinaryPrimitives.ReadUInt16LittleEndian(hdr.AsSpan(20, 2)))
            Dim bpp = CInt(BinaryPrimitives.ReadUInt16LittleEndian(hdr.AsSpan(24, 2)))
            If w > 0 AndAlso h > 0 Then
                facts.Width = w
                facts.Height = h
            End If
            If bpp > 0 Then facts.BitDepth = bpp
            Return If(HasAnyFact(facts), facts, Nothing)
        ElseIf dibSize >= 40 AndAlso got >= 30 Then
            Dim w = BinaryPrimitives.ReadInt32LittleEndian(hdr.AsSpan(18, 4))
            Dim h = BinaryPrimitives.ReadInt32LittleEndian(hdr.AsSpan(22, 4))
            Dim bpp = CInt(BinaryPrimitives.ReadUInt16LittleEndian(hdr.AsSpan(28, 2)))
            If w > 0 AndAlso h <> 0 AndAlso h <> Integer.MinValue Then
                facts.Width = w
                facts.Height = Math.Abs(h)
            End If
            If bpp > 0 Then facts.BitDepth = bpp
            Return If(HasAnyFact(facts), facts, Nothing)
        End If
        Return Nothing
    End Function

    Private Function ReadWebp(fs As Stream) As ImageFacts
        Dim hdr(11) As Byte
        If ReadExact(fs, hdr, 0, 12) < 12 Then Return Nothing
        If Encoding.ASCII.GetString(hdr, 0, 4) <> "RIFF" OrElse Encoding.ASCII.GetString(hdr, 8, 4) <> "WEBP" Then
            Return Nothing
        End If
        Dim facts As New ImageFacts()
        Dim chunkHdr(7) As Byte
        Dim chunks = 0
        While chunks < MaxScanChunks AndAlso ReadExact(fs, chunkHdr, 0, 8) = 8
            chunks += 1
            Dim fourCc = Encoding.ASCII.GetString(chunkHdr, 0, 4)
            Dim size = CLng(BinaryPrimitives.ReadUInt32LittleEndian(chunkHdr.AsSpan(4, 4)))
            Dim padded = size + (size And 1L)
            Dim dataStart = fs.Position
            If dataStart + size > fs.Length Then Exit While

            If fourCc = "VP8 " AndAlso size >= 10 AndAlso Not facts.Width.HasValue Then
                Dim buf(9) As Byte
                If ReadExact(fs, buf, 0, 10) = 10 AndAlso buf(3) = &H9D AndAlso buf(4) = &H1 AndAlso buf(5) = &H2A Then
                    Dim w = CInt(BinaryPrimitives.ReadUInt16LittleEndian(buf.AsSpan(6, 2)) And &H3FFFUS)
                    Dim h = CInt(BinaryPrimitives.ReadUInt16LittleEndian(buf.AsSpan(8, 2)) And &H3FFFUS)
                    If w > 0 AndAlso h > 0 Then
                        facts.Width = w
                        facts.Height = h
                        facts.BitDepth = 24
                    End If
                End If
            ElseIf fourCc = "VP8L" AndAlso size >= 5 AndAlso Not facts.Width.HasValue Then
                Dim buf(4) As Byte
                If ReadExact(fs, buf, 0, 5) = 5 AndAlso buf(0) = &H2F Then
                    Dim bits = BinaryPrimitives.ReadUInt32LittleEndian(buf.AsSpan(1, 4))
                    Dim w = CInt((bits And &H3FFFUI) + 1UI)
                    Dim h = CInt(((bits >> 14) And &H3FFFUI) + 1UI)
                    Dim hasAlpha = ((bits >> 28) And 1UI) <> 0UI
                    facts.Width = w
                    facts.Height = h
                    facts.BitDepth = If(hasAlpha, 32, 24)
                End If
            ElseIf fourCc = "VP8X" AndAlso size >= 10 Then
                Dim buf(9) As Byte
                If ReadExact(fs, buf, 0, 10) = 10 Then
                    Dim hasAlpha = (buf(0) And &H10) <> 0
                    Dim w = 1 + CInt(buf(4)) + (CInt(buf(5)) << 8) + (CInt(buf(6)) << 16)
                    Dim h = 1 + CInt(buf(7)) + (CInt(buf(8)) << 8) + (CInt(buf(9)) << 16)
                    If w > 0 AndAlso h > 0 Then
                        facts.Width = w
                        facts.Height = h
                        facts.BitDepth = If(hasAlpha, 32, 24)
                    End If
                End If
            ElseIf fourCc = "EXIF" AndAlso size >= 8 AndAlso size <= MaxSegmentBytes Then
                Dim data(CInt(size - 1)) As Byte
                If ReadExact(fs, data, 0, data.Length) = data.Length Then
                    Dim off = 0
                    If data.Length >= 6 AndAlso data(0) = AscW("E"c) AndAlso data(1) = AscW("x"c) AndAlso
                       data(2) = AscW("i"c) AndAlso data(3) = AscW("f"c) AndAlso data(4) = 0 AndAlso data(5) = 0 Then
                        off = 6
                    End If
                    ParseTiffIntoFacts(data, off, data.Length - off, facts, includeDimensions:=False)
                End If
            End If

            Dim nextPos = dataStart + padded
            If nextPos >= fs.Length Then Exit While
            fs.Position = nextPos
        End While
        Return If(HasAnyFact(facts), facts, Nothing)
    End Function

    Private Function ReadTiff(fs As Stream) As ImageFacts
        If fs.Length < 8 Then Return Nothing
        Dim toRead = CInt(Math.Min(fs.Length, MaxTiffBytes))
        Dim buf(toRead - 1) As Byte
        If ReadExact(fs, buf, 0, toRead) < 8 Then Return Nothing
        Dim facts As New ImageFacts()
        ParseTiffIntoFacts(buf, 0, buf.Length, facts, includeDimensions:=True)
        Return If(HasAnyFact(facts), facts, Nothing)
    End Function

    Private Function ReadIco(fs As Stream) As ImageFacts
        Dim hdr(5) As Byte
        If ReadExact(fs, hdr, 0, 6) < 6 Then Return Nothing
        If hdr(0) <> 0 OrElse hdr(1) <> 0 OrElse hdr(2) <> 1 OrElse hdr(3) <> 0 Then Return Nothing
        Dim count = CInt(BinaryPrimitives.ReadUInt16LittleEndian(hdr.AsSpan(4, 2)))
        If count <= 0 OrElse count > 256 Then Return Nothing
        Dim bestArea = 0L
        Dim bestW = 0
        Dim bestH = 0
        Dim bestBpp = 0
        Dim entry(15) As Byte
        For i = 0 To count - 1
            If ReadExact(fs, entry, 0, 16) < 16 Then Exit For
            Dim w = If(entry(0) = 0, 256, CInt(entry(0)))
            Dim h = If(entry(1) = 0, 256, CInt(entry(1)))
            Dim bpp = CInt(BinaryPrimitives.ReadUInt16LittleEndian(entry.AsSpan(6, 2)))
            Dim area = CLng(w) * CLng(h)
            If area > bestArea OrElse (area = bestArea AndAlso bpp > bestBpp) Then
                bestArea = area
                bestW = w
                bestH = h
                bestBpp = If(bpp > 0, bpp, 32)
            End If
        Next
        If bestW <= 0 OrElse bestH <= 0 Then Return Nothing
        Return New ImageFacts() With {.Width = bestW, .Height = bestH, .BitDepth = bestBpp}
    End Function

    ' ---------------- TIFF / EXIF IFD parsing ----------------

    Private Sub ParseTiffIntoFacts(data As Byte(), baseOff As Integer, length As Integer,
                                   facts As ImageFacts, includeDimensions As Boolean)
        If length < 8 OrElse baseOff < 0 OrElse baseOff + length > data.Length Then Return
        Dim le As Boolean
        If data(baseOff) = AscW("I"c) AndAlso data(baseOff + 1) = AscW("I"c) Then
            le = True
        ElseIf data(baseOff) = AscW("M"c) AndAlso data(baseOff + 1) = AscW("M"c) Then
            le = False
        Else
            Return
        End If
        If ReadU16(data, baseOff + 2, le) <> 42US Then Return
        Dim ifd0 = ReadU32(data, baseOff + 4, le)
        If ifd0 < 8UI OrElse CLng(ifd0) + 2 > length Then Return

        Dim make As String = Nothing
        Dim model As String = Nothing
        Dim exifIfd As Long = -1
        Dim bpsSum = 0
        Dim samplesPerPixel = 0

        ScanIfd(data, baseOff, length, CInt(ifd0), le,
                Sub(tag, typ, cnt, valOff, entryAbs)
                    Select Case tag
                        Case &H100US ' ImageWidth
                            If includeDimensions AndAlso cnt = 1 Then
                                Dim w = ReadIntTag(data, baseOff, length, typ, valOff, entryAbs, le)
                                If w.HasValue AndAlso w.Value > 0 Then facts.Width = w.Value
                            End If
                        Case &H101US ' ImageLength
                            If includeDimensions AndAlso cnt = 1 Then
                                Dim h = ReadIntTag(data, baseOff, length, typ, valOff, entryAbs, le)
                                If h.HasValue AndAlso h.Value > 0 Then facts.Height = h.Value
                            End If
                        Case &H102US ' BitsPerSample
                            If includeDimensions AndAlso cnt >= 1 AndAlso cnt <= 8 Then
                                If typ = 3 Then
                                    If cnt = 1 Then
                                        bpsSum = CInt(ReadU16(data, entryAbs + 8, le))
                                    ElseIf cnt = 2 Then
                                        bpsSum = CInt(ReadU16(data, entryAbs + 8, le)) + CInt(ReadU16(data, entryAbs + 10, le))
                                    ElseIf CLng(valOff) + CLng(cnt) * 2 <= length Then
                                        Dim sum = 0
                                        For k = 0 To CInt(cnt) - 1
                                            sum += CInt(ReadU16(data, baseOff + CInt(valOff) + k * 2, le))
                                        Next
                                        bpsSum = sum
                                    End If
                                End If
                            End If
                        Case &H115US ' SamplesPerPixel
                            If includeDimensions AndAlso cnt = 1 Then
                                Dim spp = ReadIntTag(data, baseOff, length, typ, valOff, entryAbs, le)
                                If spp.HasValue AndAlso spp.Value > 0 Then samplesPerPixel = spp.Value
                            End If
                        Case &H10FUS ' Make
                            make = ReadAsciiTag(data, baseOff, length, typ, cnt, valOff, entryAbs)
                        Case &H110US ' Model
                            model = ReadAsciiTag(data, baseOff, length, typ, cnt, valOff, entryAbs)
                        Case &H112US ' Orientation
                            If cnt = 1 Then
                                Dim ori = ReadIntTag(data, baseOff, length, typ, valOff, entryAbs, le)
                                If ori.HasValue AndAlso ori.Value >= 1 AndAlso ori.Value <= 8 Then facts.Orientation = ori.Value
                            End If
                        Case &H8769US ' ExifIFD
                            If cnt = 1 Then exifIfd = CLng(valOff)
                    End Select
                End Sub)

        If includeDimensions Then
            If bpsSum > 0 Then
                facts.BitDepth = bpsSum
            ElseIf samplesPerPixel > 0 Then
                facts.BitDepth = samplesPerPixel * 8
            End If
        End If

        Dim combinedCamera = CombineCamera(make, model)
        If Not String.IsNullOrEmpty(combinedCamera) Then facts.Camera = combinedCamera

        If exifIfd >= 8 AndAlso exifIfd + 2 <= length Then
            ScanIfd(data, baseOff, length, CInt(exifIfd), le,
                    Sub(tag, typ, cnt, valOff, entryAbs)
                        Select Case tag
                            Case &H829AUS ' ExposureTime
                                Dim num As UInteger, den As UInteger
                                If ReadRational(data, baseOff, length, typ, cnt, valOff, le, num, den) AndAlso den > 0UI AndAlso num > 0UI Then
                                    facts.Exposure = FormatExposure(num, den)
                                End If
                            Case &H829DUS ' FNumber
                                Dim num As UInteger, den As UInteger
                                If ReadRational(data, baseOff, length, typ, cnt, valOff, le, num, den) AndAlso den > 0UI AndAlso num > 0UI Then
                                    Dim f = CDbl(num) / CDbl(den)
                                    facts.Aperture = "f/" & Math.Round(f, 1).ToString("0.#", CultureInfo.InvariantCulture)
                                End If
                            Case &H8827US ' ISOSpeedRatings / PhotographicSensitivity
                                If cnt >= 1 Then
                                    Dim isoVal = ReadIntTag(data, baseOff, length, typ, valOff, entryAbs, le)
                                    If isoVal.HasValue AndAlso isoVal.Value > 0 AndAlso isoVal.Value <= 10000000 Then
                                        facts.Iso = isoVal.Value
                                    End If
                                End If
                            Case &H920AUS ' FocalLength
                                Dim num As UInteger, den As UInteger
                                If ReadRational(data, baseOff, length, typ, cnt, valOff, le, num, den) AndAlso den > 0UI AndAlso num > 0UI Then
                                    Dim mm = CDbl(num) / CDbl(den)
                                    facts.FocalLength = Math.Round(mm, 1).ToString("0.#", CultureInfo.InvariantCulture) & " mm"
                                End If
                        End Select
                    End Sub)
        End If
    End Sub

    Private Sub ScanIfd(data As Byte(), baseOff As Integer, length As Integer, ifdOff As Integer, le As Boolean,
                        visit As Action(Of UShort, UShort, UInteger, UInteger, Integer))
        If ifdOff < 0 OrElse ifdOff + 2 > length Then Return
        Dim count = CInt(ReadU16(data, baseOff + ifdOff, le))
        If count <= 0 OrElse count > 512 Then Return
        If ifdOff + 2 + count * 12 > length Then Return
        For i = 0 To count - 1
            Dim entryAbs = baseOff + ifdOff + 2 + i * 12
            Dim tag = ReadU16(data, entryAbs, le)
            Dim typ = ReadU16(data, entryAbs + 2, le)
            Dim cnt = ReadU32(data, entryAbs + 4, le)
            Dim valOff = ReadU32(data, entryAbs + 8, le)
            visit(tag, typ, cnt, valOff, entryAbs)
        Next
    End Sub

    Private Function ReadIntTag(data As Byte(), baseOff As Integer, length As Integer,
                                typ As UShort, valOff As UInteger, entryAbs As Integer, le As Boolean) As Integer?
        If typ = 3 Then ' SHORT
            Return CInt(ReadU16(data, entryAbs + 8, le))
        ElseIf typ = 4 Then ' LONG
            If valOff <= Integer.MaxValue Then Return CInt(valOff)
        End If
        Return Nothing
    End Function

    Private Function ReadAsciiTag(data As Byte(), baseOff As Integer, length As Integer,
                                  typ As UShort, cnt As UInteger, valOff As UInteger, entryAbs As Integer) As String
        If typ <> 2 OrElse cnt = 0UI OrElse cnt > 512UI Then Return Nothing
        Dim raw As String
        If cnt <= 4UI Then
            raw = Encoding.UTF8.GetString(data, entryAbs + 8, CInt(cnt))
        Else
            If CLng(valOff) + CLng(cnt) > length Then Return Nothing
            raw = Encoding.UTF8.GetString(data, baseOff + CInt(valOff), CInt(cnt))
        End If
        Dim cleaned = raw.TrimEnd(ChrW(0), " "c, ChrW(9), ChrW(10), ChrW(13)).Trim()
        Return If(cleaned.Length = 0, Nothing, cleaned)
    End Function

    Private Function ReadRational(data As Byte(), baseOff As Integer, length As Integer,
                                  typ As UShort, cnt As UInteger, valOff As UInteger, le As Boolean,
                                  ByRef num As UInteger, ByRef den As UInteger) As Boolean
        num = 0UI
        den = 0UI
        If typ <> 5 OrElse cnt < 1UI Then Return False
        If CLng(valOff) + 8 > length Then Return False
        num = ReadU32(data, baseOff + CInt(valOff), le)
        den = ReadU32(data, baseOff + CInt(valOff) + 4, le)
        Return True
    End Function

    Private Function CombineCamera(make As String, model As String) As String
        Dim m1 = If(make, "").Trim()
        Dim m2 = If(model, "").Trim()
        If m1.Length = 0 AndAlso m2.Length = 0 Then Return Nothing
        If m1.Length = 0 Then Return m2
        If m2.Length = 0 Then Return m1
        If m2.StartsWith(m1, StringComparison.OrdinalIgnoreCase) Then Return m2
        Return m1 & " " & m2
    End Function

    Private Function FormatExposure(num As UInteger, den As UInteger) As String
        If num >= den Then
            Dim secs = CDbl(num) / CDbl(den)
            Return Math.Round(secs, 1).ToString("0.#", CultureInfo.InvariantCulture) & " s"
        End If
        Dim denom = Math.Max(1L, CLng(Math.Round(CDbl(den) / CDbl(num))))
        Return "1/" & denom.ToString(CultureInfo.InvariantCulture) & " s"
    End Function

    Private Function HasAnyFact(f As ImageFacts) As Boolean
        Return f IsNot Nothing AndAlso
               (f.Width.HasValue OrElse f.Height.HasValue OrElse f.BitDepth.HasValue OrElse
                Not String.IsNullOrEmpty(f.Camera) OrElse f.Iso.HasValue OrElse
                Not String.IsNullOrEmpty(f.Exposure) OrElse Not String.IsNullOrEmpty(f.Aperture) OrElse
                Not String.IsNullOrEmpty(f.FocalLength) OrElse f.Orientation.HasValue)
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

    Private Function ReadU16(buf As Byte(), offset As Integer, le As Boolean) As UShort
        If le Then Return BinaryPrimitives.ReadUInt16LittleEndian(buf.AsSpan(offset, 2))
        Return BinaryPrimitives.ReadUInt16BigEndian(buf.AsSpan(offset, 2))
    End Function

    Private Function ReadU32(buf As Byte(), offset As Integer, le As Boolean) As UInteger
        If le Then Return BinaryPrimitives.ReadUInt32LittleEndian(buf.AsSpan(offset, 4))
        Return BinaryPrimitives.ReadUInt32BigEndian(buf.AsSpan(offset, 4))
    End Function

End Module
