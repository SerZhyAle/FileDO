Option Strict On
Option Explicit On
Option Infer On

Imports System.Buffers.Binary
Imports System.IO
Imports System.Text

' FILEDO-0700: focused behavioral tests for FactReader (batched read-only photo/video/music metadata).
Friend Module SelfTestFactReader

    Friend Sub Run(scratch As String)
        Dim dir = Path.Combine(scratch, "fact-reader")
        Directory.CreateDirectory(dir)

        Dim jpgPath = Path.Combine(dir, "photo.jpg")
        WriteSyntheticJpegWithExif(jpgPath, "2024:07:15 14:30:45")
        Dim jpgBeforeBytes = File.ReadAllBytes(jpgPath)
        Dim jpgBeforeWrite = File.GetLastWriteTimeUtc(jpgPath)

        Dim mp4Path = Path.Combine(dir, "clip.mp4")
        Dim videoUtc = New DateTime(2025, 3, 10, 9, 20, 0, DateTimeKind.Utc)
        WriteSyntheticMp4(mp4Path, videoUtc)

        Dim mp3Path = Path.Combine(dir, "song.mp3")
        WriteSyntheticMp3Id3v2(mp3Path, "Sunrise", "Artist A", "Album B", "2023", "4", "Ambient")

        Dim flacPath = Path.Combine(dir, "track.flac")
        WriteSyntheticFlac(flacPath, "Nightfall", "Band X", "LP 1", "2022", "7")

        Dim txtPath = Path.Combine(dir, "notes.txt")
        File.WriteAllText(txtPath, "hello")

        Dim badJpgPath = Path.Combine(dir, "corrupt.jpg")
        File.WriteAllBytes(badJpgPath, New Byte() {&H1, &H2, &H3, &H4})

        Dim badFlacPath = Path.Combine(dir, "truncated.flac")
        File.WriteAllBytes(badFlacPath, Encoding.ASCII.GetBytes("fLaC" & ChrW(&H84) & ChrW(0) & ChrW(0) & ChrW(50)))

        Dim missingPath = Path.Combine(dir, "missing.jpg")

        Dim lockedPath = Path.Combine(dir, "locked.mp3")
        WriteSyntheticMp3Id3v2(lockedPath, "Locked", "A", "B", "2021", "1", "Pop")

        Using lockStream As New FileStream(lockedPath, FileMode.Open, FileAccess.ReadWrite, FileShare.None)
            Dim inputs = New String() {
                jpgPath,
                mp4Path,
                mp3Path,
                flacPath,
                txtPath,
                badJpgPath,
                badFlacPath,
                missingPath,
                lockedPath
            }

            Dim batch = FileDOCommander.FactReader.ReadBatch(inputs)
            SelfTest.Check("factreader:batch-count", batch.Count = inputs.Length)
            SelfTest.Check("factreader:order-preserved",
                           batch(0).Path = jpgPath AndAlso batch(4).Path = txtPath AndAlso batch(8).Path = lockedPath)

            ' 0: JPEG EXIF
            SelfTest.Check("factreader:jpg-supported", batch(0).Outcome = FileDOCommander.FactOutcome.Supported)
            SelfTest.Check("factreader:jpg-date", batch(0).DateTaken.HasValue AndAlso batch(0).DateTaken.Value = New DateTime(2024, 7, 15, 14, 30, 45))
            SelfTest.Check("factreader:jpg-readonly",
                           File.ReadAllBytes(jpgPath).SequenceEqual(jpgBeforeBytes) AndAlso
                           File.GetLastWriteTimeUtc(jpgPath) = jpgBeforeWrite)

            ' 1: MP4 mvhd
            SelfTest.Check("factreader:mp4-supported", batch(1).Outcome = FileDOCommander.FactOutcome.Supported)
            SelfTest.Check("factreader:mp4-date", batch(1).DateTaken.HasValue AndAlso batch(1).DateTaken.Value = videoUtc.ToLocalTime())

            ' 2: MP3 ID3v2
            SelfTest.Check("factreader:mp3-supported", batch(2).Outcome = FileDOCommander.FactOutcome.Supported)
            SelfTest.Check("factreader:mp3-tags",
                           batch(2).Music IsNot Nothing AndAlso
                           batch(2).Music.Title = "Sunrise" AndAlso
                           batch(2).Music.Artist = "Artist A" AndAlso
                           batch(2).Music.Album = "Album B" AndAlso
                           batch(2).Music.Year.GetValueOrDefault() = 2023 AndAlso
                           batch(2).Music.TrackNumber.GetValueOrDefault() = 4 AndAlso
                           batch(2).Music.Genre = "Ambient")

            ' 3: FLAC VorbisComment
            SelfTest.Check("factreader:flac-supported", batch(3).Outcome = FileDOCommander.FactOutcome.Supported)
            SelfTest.Check("factreader:flac-tags",
                           batch(3).Music IsNot Nothing AndAlso
                           batch(3).Music.Title = "Nightfall" AndAlso
                           batch(3).Music.Artist = "Band X" AndAlso
                           batch(3).Music.Year.GetValueOrDefault() = 2022 AndAlso
                           batch(3).Music.TrackNumber.GetValueOrDefault() = 7)

            ' 4: Unsupported
            SelfTest.Check("factreader:unsupported", batch(4).Outcome = FileDOCommander.FactOutcome.Unsupported)

            ' 5-6: Malformed
            SelfTest.Check("factreader:malformed-jpg", batch(5).Outcome = FileDOCommander.FactOutcome.Malformed)
            SelfTest.Check("factreader:malformed-flac", batch(6).Outcome = FileDOCommander.FactOutcome.Malformed)

            ' 7-8: Inaccessible
            SelfTest.Check("factreader:inaccessible-missing", batch(7).Outcome = FileDOCommander.FactOutcome.Inaccessible)
            SelfTest.Check("factreader:inaccessible-locked", batch(8).Outcome = FileDOCommander.FactOutcome.Inaccessible)

            ' Async batch
            Dim asyncBatch = FileDOCommander.FactReader.ReadBatchAsync(New String() {jpgPath, txtPath, missingPath}).GetAwaiter().GetResult()
            SelfTest.Check("factreader:async-batch",
                           asyncBatch.Count = 3 AndAlso
                           asyncBatch(0).Outcome = FileDOCommander.FactOutcome.Supported AndAlso
                           asyncBatch(1).Outcome = FileDOCommander.FactOutcome.Unsupported AndAlso
                           asyncBatch(2).Outcome = FileDOCommander.FactOutcome.Inaccessible)
        End Using
    End Sub

    Private Sub WriteSyntheticJpegWithExif(path As String, exifDate As String)
        ' Little-endian TIFF with IFD0 -> ExifIFD (0x8769) -> DateTimeOriginal (0x9003)
        Dim dateBytes = Encoding.ASCII.GetBytes(exifDate & ChrW(0)) ' 20 bytes
        Dim tiff As New MemoryStream()
        Using bw As New BinaryWriter(tiff, Encoding.ASCII, True)
            bw.Write(Encoding.ASCII.GetBytes("II"))
            bw.Write(CUShort(42))
            bw.Write(CUInt(8)) ' IFD0 offset
            ' IFD0 at 8: 1 entry (2 + 12 + 4 = 18 bytes -> ends at 26)
            bw.Write(CUShort(1))
            bw.Write(CUShort(&H8769)) ' ExifIFD
            bw.Write(CUShort(4))      ' LONG
            bw.Write(CUInt(1))
            bw.Write(CUInt(26))       ' ExifIFD offset
            bw.Write(CUInt(0))        ' next IFD
            ' ExifIFD at 26: 1 entry (2 + 12 + 4 = 18 bytes -> ends at 44)
            bw.Write(CUShort(1))
            bw.Write(CUShort(&H9003)) ' DateTimeOriginal
            bw.Write(CUShort(2))      ' ASCII
            bw.Write(CUInt(dateBytes.Length))
            bw.Write(CUInt(44))       ' string offset
            bw.Write(CUInt(0))
            bw.Write(dateBytes)
        End Using
        Dim tiffBytes = tiff.ToArray()
        Dim app1PayloadLen = 6 + tiffBytes.Length
        Dim segLen = CUShort(app1PayloadLen + 2)

        Using fs As New FileStream(path, FileMode.Create, FileAccess.Write)
            fs.WriteByte(&HFF) : fs.WriteByte(&HD8) ' SOI
            fs.WriteByte(&HFF) : fs.WriteByte(&HE1) ' APP1
            Dim lenBuf(1) As Byte
            BinaryPrimitives.WriteUInt16BigEndian(lenBuf, segLen)
            fs.Write(lenBuf, 0, 2)
            fs.Write(Encoding.ASCII.GetBytes("Exif" & ChrW(0) & ChrW(0)), 0, 6)
            fs.Write(tiffBytes, 0, tiffBytes.Length)
            fs.WriteByte(&HFF) : fs.WriteByte(&HD9) ' EOI
        End Using
    End Sub

    Private Sub WriteSyntheticMp4(path As String, createdUtc As DateTime)
        Dim epoch As New DateTime(1904, 1, 1, 0, 0, 0, DateTimeKind.Utc)
        Dim secs = CUInt((createdUtc - epoch).TotalSeconds)

        Dim mvhd(15) As Byte
        BinaryPrimitives.WriteUInt32BigEndian(mvhd.AsSpan(0, 4), 16UI)
        Encoding.ASCII.GetBytes("mvhd").CopyTo(mvhd, 4)
        ' version 0 + flags (4 bytes = 0), then creation_time (4 bytes)
        BinaryPrimitives.WriteUInt32BigEndian(mvhd.AsSpan(12, 4), secs)

        Dim moov(8 + mvhd.Length - 1) As Byte
        BinaryPrimitives.WriteUInt32BigEndian(moov.AsSpan(0, 4), CUInt(moov.Length))
        Encoding.ASCII.GetBytes("moov").CopyTo(moov, 4)
        mvhd.CopyTo(moov, 8)

        Dim ftyp(15) As Byte
        BinaryPrimitives.WriteUInt32BigEndian(ftyp.AsSpan(0, 4), 16UI)
        Encoding.ASCII.GetBytes("ftyp").CopyTo(ftyp, 4)
        Encoding.ASCII.GetBytes("isom").CopyTo(ftyp, 8)

        Using fs As New FileStream(path, FileMode.Create, FileAccess.Write)
            fs.Write(ftyp, 0, ftyp.Length)
            fs.Write(moov, 0, moov.Length)
        End Using
    End Sub

    Private Sub WriteSyntheticMp3Id3v2(path As String, title As String, artist As String, album As String, year As String, track As String, genre As String)
        Dim body As New MemoryStream()
        WriteId3v23TextFrame(body, "TIT2", title)
        WriteId3v23TextFrame(body, "TPE1", artist)
        WriteId3v23TextFrame(body, "TALB", album)
        WriteId3v23TextFrame(body, "TYER", year)
        WriteId3v23TextFrame(body, "TRCK", track)
        WriteId3v23TextFrame(body, "TCON", genre)
        Dim bodyBytes = body.ToArray()
        Dim sz = bodyBytes.Length
        Dim hdr(9) As Byte
        hdr(0) = AscW("I"c) : hdr(1) = AscW("D"c) : hdr(2) = AscW("3"c)
        hdr(3) = 3 : hdr(4) = 0 : hdr(5) = 0
        hdr(6) = CByte((sz >> 21) And &H7F)
        hdr(7) = CByte((sz >> 14) And &H7F)
        hdr(8) = CByte((sz >> 7) And &H7F)
        hdr(9) = CByte(sz And &H7F)
        Using fs As New FileStream(path, FileMode.Create, FileAccess.Write)
            fs.Write(hdr, 0, 10)
            fs.Write(bodyBytes, 0, bodyBytes.Length)
        End Using
    End Sub

    Private Sub WriteId3v23TextFrame(ms As MemoryStream, id As String, value As String)
        Dim textBytes = Encoding.UTF8.GetBytes(value)
        Dim frameSize = 1 + textBytes.Length
        ms.Write(Encoding.ASCII.GetBytes(id), 0, 4)
        Dim szBuf(3) As Byte
        BinaryPrimitives.WriteUInt32BigEndian(szBuf, CUInt(frameSize))
        ms.Write(szBuf, 0, 4)
        ms.WriteByte(0) : ms.WriteByte(0) ' flags
        ms.WriteByte(3) ' UTF-8
        ms.Write(textBytes, 0, textBytes.Length)
    End Sub

    Private Sub WriteSyntheticFlac(path As String, title As String, artist As String, album As String, year As String, track As String)
        Dim comments = New String() {
            "TITLE=" & title,
            "ARTIST=" & artist,
            "ALBUM=" & album,
            "DATE=" & year,
            "TRACKNUMBER=" & track
        }
        Dim vc As New MemoryStream()
        Using bw As New BinaryWriter(vc, Encoding.UTF8, True)
            Dim vendor = Encoding.UTF8.GetBytes("FileDO")
            bw.Write(CUInt(vendor.Length))
            bw.Write(vendor)
            bw.Write(CUInt(comments.Length))
            For Each c In comments
                Dim cb = Encoding.UTF8.GetBytes(c)
                bw.Write(CUInt(cb.Length))
                bw.Write(cb)
            Next
        End Using
        Dim vcBytes = vc.ToArray()
        Using fs As New FileStream(path, FileMode.Create, FileAccess.Write)
            fs.Write(Encoding.ASCII.GetBytes("fLaC"), 0, 4)
            fs.WriteByte(&H84) ' last block = 1, type = 4 (VORBIS_COMMENT)
            fs.WriteByte(CByte((vcBytes.Length >> 16) And &HFF))
            fs.WriteByte(CByte((vcBytes.Length >> 8) And &HFF))
            fs.WriteByte(CByte(vcBytes.Length And &HFF))
            fs.Write(vcBytes, 0, vcBytes.Length)
        End Using
    End Sub

End Module
