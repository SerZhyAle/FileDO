Option Strict On
Option Explicit On
Option Infer On

Imports System.Buffers.Binary
Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.IO.Compression
Imports System.Runtime.InteropServices
Imports System.Runtime.InteropServices.ComTypes
Imports System.Text
Imports System.Threading
Imports System.Windows.Input
Imports System.Windows.Threading

' Focused behavioral tests for Commander M7 P02 (FILEDO-1531): built-in FileDO fact column providers,
' descript.ion comments wired to Ctrl+Shift+F2, FactReader.vb adapter, cancellation, and zero sync UI I/O.
Friend Module SelfTestFactColumns

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Function CreateHardLinkW(lpFileName As String, lpExistingFileName As String, lpSecurityAttributes As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "fact-cols")
        Directory.CreateDirectory(root)
        CheckRegistrationAndNoSyncIo()
        CheckFolderSizesAndCancel(root)
        CheckFolderSizeSingleQueryPerParent(root)
        CheckChecksumsAndVersion(root)
        CheckCrc32NativeAcceleration(root)
        CheckHardLinksAndReparse(root)
        CheckShortcutTargets(root)
        CheckTextEncodingAndLineEndings(root)
        CheckTimestamps(root)
        CheckDescriptIonAndCommentsView(root)
        CheckFactReaderAdapter(root)
    End Sub

    Private Sub CheckRegistrationAndNoSyncIo()
        Dim reg = ColumnProviderRegistry.CreateDefault(Function() Nothing)
        Dim expectedFileDo = {
            "filedo.folderSize", "filedo.crc32", "filedo.sha256", "filedo.fileVersion",
            "filedo.hardLinks", "filedo.linkType", "filedo.linkTarget",
            "filedo.shortcutTarget", "filedo.shortcutArgs",
            "filedo.encoding", "filedo.lineEnding",
            "filedo.created", "filedo.accessed", "filedo.modified",
            "filedo.comment"
        }
        Dim expectedFact = {
            "fact.dateTaken", "fact.artist", "fact.title", "fact.album", "fact.year", "fact.track", "fact.genre"
        }
        Dim allIds = reg.AllFields().Select(Function(f) f.Id).ToHashSet(StringComparer.OrdinalIgnoreCase)
        Dim missing = expectedFileDo.Concat(expectedFact).Concat({"std.name", "std.ext", "std.size", "std.modified"}).
                      Where(Function(id) Not allIds.Contains(id)).ToList()

        Dim uncItem As New PanelItem("remote.bin", 123, New DateTime(2026, 1, 1), False)
        Dim opts As New LookOptions()
        Dim sw = Stopwatch.StartNew()
        Dim allAsync = True
        Dim allPending = True
        For Each id In expectedFileDo.Concat(expectedFact)
            If Not reg.IsAsyncField(id) Then allAsync = False
            Dim syncVal = reg.ResolveSync(id, "\\nonexistent-host.invalid\share", uncItem, CultureInfo.InvariantCulture, opts)
            If syncVal.Outcome <> ColumnValueOutcome.Pending Then allPending = False
        Next
        sw.Stop()

        Check("factcols:registration-and-no-sync-io",
              missing.Count = 0 AndAlso allAsync AndAlso allPending AndAlso sw.ElapsedMilliseconds < 200,
              $"missing=[{String.Join(",", missing)}] async={allAsync} pending={allPending} elapsed={sw.ElapsedMilliseconds}ms")
    End Sub

    Private Sub CheckFolderSizesAndCancel(root As String)
        Dim dir = Path.Combine(root, "sizes")
        Dim subA = Path.Combine(dir, "SubA")
        Dim nested = Path.Combine(subA, "Nested")
        Dim subEmpty = Path.Combine(dir, "SubEmpty")
        Directory.CreateDirectory(nested)
        Directory.CreateDirectory(subEmpty)
        File.WriteAllBytes(Path.Combine(subA, "a.bin"), New Byte(99) {})
        File.WriteAllBytes(Path.Combine(nested, "b.bin"), New Byte(249) {})

        Dim sampleJson = "{""kind"":""result"",""data"":{""exitCode"":0,""data"":{""folders"":[{""path"":""SubA"",""sizeBytes"":350},{""path"":""SubEmpty"",""sizeBytes"":0}]}}}"
        Dim parsed = FolderSizeFactReader.ParseParentSizesJson(sampleJson)
        Dim jsonOk = parsed IsNot Nothing AndAlso parsed.ContainsKey("SubA") AndAlso parsed("SubA") = 350L AndAlso
                     parsed.ContainsKey("SubEmpty") AndAlso parsed("SubEmpty") = 0L

        Dim provider As New FileDoFactColumnProvider(Function() Nothing)
        Dim items = New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("SubA", 0, DateTime.Now, True),
            New PanelItem("SubEmpty", 0, DateTime.Now, True),
            New PanelItem("MissingDir", 0, DateTime.Now, True),
            New PanelItem("file.txt", 10, DateTime.Now, False)
        }
        Dim batch = provider.ReadBatch(dir, items, {"folderSize"}, CultureInfo.InvariantCulture, New LookOptions(), CancellationToken.None)
        Dim aVal = batch("SubA")("folderSize")
        Dim emptyVal = batch("SubEmpty")("folderSize")
        Dim missVal = batch("MissingDir")("folderSize")
        Dim fileVal = batch("file.txt")("folderSize")

        Dim cancelled = False
        Using cts As New CancellationTokenSource()
            cts.Cancel()
            Try
                provider.ReadBatch(dir, items, {"folderSize"}, CultureInfo.InvariantCulture, New LookOptions(), cts.Token)
            Catch ex As OperationCanceledException
                cancelled = True
            End Try
        End Using

        Check("factcols:folder-sizes-and-cancel",
              jsonOk AndAlso
              aVal.IsAvailable AndAlso aVal.NumericValue.GetValueOrDefault(-1) = 350.0 AndAlso
              emptyVal.IsAvailable AndAlso emptyVal.NumericValue.GetValueOrDefault(-1) = 0.0 AndAlso
              missVal.Outcome = ColumnValueOutcome.Inaccessible AndAlso
              fileVal.Outcome = ColumnValueOutcome.Empty AndAlso
              cancelled,
              $"json={jsonOk} a={aVal.NumericValue} empty={emptyVal.NumericValue} miss={missVal.Outcome} file={fileVal.Outcome} cancel={cancelled}")
    End Sub

    Private Sub CheckFolderSizeSingleQueryPerParent(root As String)
        Dim parentDir = Path.Combine(root, "batch-300")
        Directory.CreateDirectory(parentDir)
        Dim items As New List(Of PanelItem)()
        For i = 0 To 299
            items.Add(New PanelItem($"Sub{i:D3}", 0, New DateTime(2026, 4, 1), True))
        Next
        For i = 0 To 19
            items.Add(New PanelItem($"file{i:D2}.txt", 10 + i, New DateTime(2026, 4, 1), False))
        Next

        Dim queryCount = 0
        Dim multiplier = 1024L
        Dim querier As Func(Of String, String, CancellationToken, Dictionary(Of String, Long)) =
            Function(exe, dir, ct)
                Interlocked.Increment(queryCount)
                Thread.Sleep(25)
                Dim map As New Dictionary(Of String, Long)(StringComparer.OrdinalIgnoreCase)
                Dim mult = Interlocked.Read(multiplier)
                For i = 0 To 299
                    map($"Sub{i:D3}") = CLng(i + 1) * mult
                Next
                Return map
            End Function

        Dim reg As New ColumnProviderRegistry()
        reg.Register(New StandardColumnProvider())
        reg.Register(New FileDoFactColumnProvider(Function() "fake-filedo.exe", querier))
        reg.Register(New FactReaderColumnProvider())

        Dim sizeView As New ColumnViewDef() With {
            .Id = "test-300-sizes",
            .Columns = New List(Of ColumnSpec) From {
                New ColumnSpec(StandardColumnProvider.NameField, "col.name"),
                New ColumnSpec("filedo.folderSize", "col.folderSize", ColumnAlign.Right, 110)
            }
        }

        Dim fill1Ok = False
        Dim fill2Ok = False
        Dim countAfter1 = -1
        Dim countAfter2 = -1
        Using filler As New ColumnValueFiller(reg, Function(p) ColumnDriveMediaKind.LocalSsd)
            filler.BeginFill(parentDir, items, sizeView, 0, 50, CultureInfo.InvariantCulture, New LookOptions())
            Dim fin1 = filler.WaitForIdleAsync(5000).GetAwaiter().GetResult()
            countAfter1 = Volatile.Read(queryCount)
            Dim foldersOk1 = True
            For i = 0 To 299
                Dim v As ColumnValue = Nothing
                If Not filler.TryGetValue(items(i), "filedo.folderSize", v) OrElse Not v.IsAvailable OrElse
                   v.NumericValue.GetValueOrDefault(-1) <> CDbl(i + 1) * 1024.0 Then
                    foldersOk1 = False
                    Exit For
                End If
            Next
            Dim filesEmpty1 = True
            For i = 300 To 319
                Dim v As ColumnValue = Nothing
                If Not filler.TryGetValue(items(i), "filedo.folderSize", v) OrElse v.Outcome <> ColumnValueOutcome.Empty Then
                    filesEmpty1 = False
                    Exit For
                End If
            Next
            fill1Ok = fin1 AndAlso countAfter1 = 1 AndAlso foldersOk1 AndAlso filesEmpty1

            ' Refresh: folder sizes must re-query once per parent and reflect updated values.
            Interlocked.Exchange(multiplier, 2048L)
            filler.BeginFill(parentDir, items, sizeView, 0, 50, CultureInfo.InvariantCulture, New LookOptions())
            Dim fin2 = filler.WaitForIdleAsync(5000).GetAwaiter().GetResult()
            countAfter2 = Volatile.Read(queryCount)
            Dim foldersOk2 = True
            For i = 0 To 299
                Dim v As ColumnValue = Nothing
                If Not filler.TryGetValue(items(i), "filedo.folderSize", v) OrElse Not v.IsAvailable OrElse
                   v.NumericValue.GetValueOrDefault(-1) <> CDbl(i + 1) * 2048.0 Then
                    foldersOk2 = False
                    Exit For
                End If
            Next
            fill2Ok = fin2 AndAlso countAfter2 = 2 AndAlso foldersOk2
        End Using

        ' Verify FactReaderColumnProvider is thread-safe and produces identical results under 4 workers vs 1 worker.
        Dim mediaDir = Path.Combine(root, "fact-parallel")
        Directory.CreateDirectory(mediaDir)
        Dim mediaItems As New List(Of PanelItem)()
        For i = 0 To 5
            Dim jpg = Path.Combine(mediaDir, $"p{i}.jpg")
            WriteSyntheticJpegWithExif(jpg, $"2024:07:15 10:0{i}:00")
            mediaItems.Add(New PanelItem($"p{i}.jpg", New FileInfo(jpg).Length, New DateTime(2026, 4, 2), False))
            Dim mp3 = Path.Combine(mediaDir, $"s{i}.mp3")
            WriteSyntheticMp3Id3v2(mp3, $"Track {i}", $"Artist {i}", $"Album {i}", (2020 + i).ToString(CultureInfo.InvariantCulture), (i + 1).ToString(CultureInfo.InvariantCulture), "Rock")
            mediaItems.Add(New PanelItem($"s{i}.mp3", New FileInfo(mp3).Length, New DateTime(2026, 4, 2), False))
        Next
        Dim mediaView As New ColumnViewDef() With {
            .Id = "test-fact-par",
            .Columns = New List(Of ColumnSpec) From {
                New ColumnSpec(StandardColumnProvider.NameField, "col.name"),
                New ColumnSpec("fact.dateTaken", "", ColumnAlign.Left, 130),
                New ColumnSpec("fact.artist", "", ColumnAlign.Left, 120),
                New ColumnSpec("fact.title", "", ColumnAlign.Left, 140),
                New ColumnSpec("fact.year", "", ColumnAlign.Right, 55)
            }
        }
        Dim mediaFields = {"fact.dateTaken", "fact.artist", "fact.title", "fact.year"}
        Dim seqMedia As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Dim parMedia As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Dim seqFin = False
        Dim parFin = False
        Using seqFiller As New ColumnValueFiller(reg, Function(p) ColumnDriveMediaKind.LocalHdd)
            seqFiller.BeginFill(mediaDir, mediaItems, mediaView, 0, 12, CultureInfo.InvariantCulture, New LookOptions())
            seqFin = seqFiller.WaitForIdleAsync(4000).GetAwaiter().GetResult()
            For Each it In mediaItems
                For Each fid In mediaFields
                    Dim v As ColumnValue = Nothing
                    If seqFiller.TryGetValue(it, fid, v) Then seqMedia(it.Name & "|" & fid) = v.DisplayText
                Next
            Next
        End Using
        Using parFiller As New ColumnValueFiller(reg, Function(p) ColumnDriveMediaKind.LocalSsd)
            parFiller.BeginFill(mediaDir, mediaItems, mediaView, 0, 12, CultureInfo.InvariantCulture, New LookOptions())
            parFin = parFiller.WaitForIdleAsync(4000).GetAwaiter().GetResult()
            For Each it In mediaItems
                For Each fid In mediaFields
                    Dim v As ColumnValue = Nothing
                    If parFiller.TryGetValue(it, fid, v) Then parMedia(it.Name & "|" & fid) = v.DisplayText
                Next
            Next
        End Using
        Dim factParOk = seqFin AndAlso parFin AndAlso seqMedia.Count = mediaItems.Count * mediaFields.Length AndAlso
                        parMedia.Count = seqMedia.Count AndAlso
                        seqMedia.All(Function(kv) parMedia.ContainsKey(kv.Key) AndAlso parMedia(kv.Key) = kv.Value) AndAlso
                        parMedia("p3.jpg|fact.dateTaken").Contains("2024") AndAlso
                        parMedia("s4.mp3|fact.artist") = "Artist 4"

        Check("factcols:folder-size-single-query-per-parent",
              fill1Ok AndAlso fill2Ok AndAlso factParOk,
              $"q1={countAfter1} fill1={fill1Ok} q2={countAfter2} fill2={fill2Ok} factPar={factParOk}")
    End Sub

    Private Sub CheckChecksumsAndVersion(root As String)
        Dim dir = Path.Combine(root, "checksums")
        Directory.CreateDirectory(dir)
        Dim vecPath = Path.Combine(dir, "vec.txt")
        File.WriteAllBytes(vecPath, Encoding.ASCII.GetBytes("123456789"))
        Dim emptyPath = Path.Combine(dir, "empty.bin")
        File.WriteAllBytes(emptyPath, Array.Empty(Of Byte)())
        Dim subDir = Path.Combine(dir, "folder")
        Directory.CreateDirectory(subDir)

        Dim provider As New FileDoFactColumnProvider(Function() Nothing)
        Dim items = New List(Of PanelItem) From {
            New PanelItem("vec.txt", 9, DateTime.Now, False),
            New PanelItem("empty.bin", 0, DateTime.Now, False),
            New PanelItem("missing.bin", 0, DateTime.Now, False),
            New PanelItem("folder", 0, DateTime.Now, True)
        }
        Dim batch = provider.ReadBatch(dir, items, {"crc32", "sha256", "fileVersion"}, CultureInfo.InvariantCulture, New LookOptions(), CancellationToken.None)
        Dim vecOk = batch("vec.txt")("crc32").DisplayText = "CBF43926" AndAlso
                    batch("vec.txt")("sha256").DisplayText = "15e2b0d3c33891ebb0f1ef609ec419420c20e320ce94c65fbc8c3312448eb225" AndAlso
                    batch("vec.txt")("fileVersion").Outcome = ColumnValueOutcome.Empty
        Dim emptyOk = batch("empty.bin")("crc32").DisplayText = "00000000" AndAlso
                      batch("empty.bin")("sha256").DisplayText = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
        Dim missOk = batch("missing.bin")("crc32").Outcome = ColumnValueOutcome.Inaccessible AndAlso
                     batch("missing.bin")("sha256").Outcome = ColumnValueOutcome.Inaccessible
        Dim dirOk = batch("folder")("crc32").Outcome = ColumnValueOutcome.Empty AndAlso
                    batch("folder")("fileVersion").Outcome = ColumnValueOutcome.Empty

        Dim verOk = True
        Dim exePath = Environment.ProcessPath
        If Not String.IsNullOrEmpty(exePath) AndAlso File.Exists(exePath) Then
            Dim exeItem As New PanelItem(Path.GetFileName(exePath), 0, DateTime.Now, False) With {.FullPath = exePath}
            Dim verVal = provider.ReadValue("", exeItem, "fileVersion", CultureInfo.InvariantCulture, New LookOptions(), CancellationToken.None)
            verOk = verVal.IsAvailable AndAlso Not String.IsNullOrWhiteSpace(verVal.DisplayText)
        End If

        Dim cancelled = False
        Using cts As New CancellationTokenSource()
            cts.Cancel()
            Try
                provider.ReadValue(dir, items(0), "sha256", CultureInfo.InvariantCulture, New LookOptions(), cts.Token)
            Catch ex As OperationCanceledException
                cancelled = True
            End Try
        End Using

        Check("factcols:checksums-and-version",
              vecOk AndAlso emptyOk AndAlso missOk AndAlso dirOk AndAlso verOk AndAlso cancelled,
              $"vec={vecOk} empty={emptyOk} miss={missOk} dir={dirOk} ver={verOk} cancel={cancelled}")
    End Sub

    Private Sub CheckCrc32NativeAcceleration(root As String)
        Dim nativeOn = FileChecksumReader.IsNativeCrc32Enabled
        Dim vecBytes = Encoding.ASCII.GetBytes("123456789")
        Dim emptyBytes = Array.Empty(Of Byte)()
        Dim part1 = Encoding.ASCII.GetBytes("1234")
        Dim part2 = Encoding.ASCII.GetBytes("56789")

        Dim vecNative = FileChecksumReader.ComputeCrc32(vecBytes, forceManaged:=False)
        Dim vecManaged = FileChecksumReader.ComputeCrc32(vecBytes, forceManaged:=True)
        Dim vecHexOk = FileChecksumReader.ComputeCrc32Hex(vecBytes, forceManaged:=False) = "CBF43926" AndAlso
                       FileChecksumReader.ComputeCrc32Hex(vecBytes, forceManaged:=True) = "CBF43926"
        Dim emptyOk = FileChecksumReader.ComputeCrc32(emptyBytes, forceManaged:=False) = 0UI AndAlso
                      FileChecksumReader.ComputeCrc32(emptyBytes, forceManaged:=True) = 0UI AndAlso
                      FileChecksumReader.ComputeCrc32Hex(emptyBytes, forceManaged:=False) = "00000000" AndAlso
                      FileChecksumReader.ComputeCrc32Hex(emptyBytes, forceManaged:=True) = "00000000"

        Dim twoChunkNative = FileChecksumReader.UpdateCrc32(
            FileChecksumReader.UpdateCrc32(0UI, part1, 0, part1.Length, forceManaged:=False),
            part2, 0, part2.Length, forceManaged:=False)
        Dim twoChunkManaged = FileChecksumReader.UpdateCrc32(
            FileChecksumReader.UpdateCrc32(0UI, part1, 0, part1.Length, forceManaged:=True),
            part2, 0, part2.Length, forceManaged:=True)
        Dim sliceNative = FileChecksumReader.UpdateCrc32(
            FileChecksumReader.UpdateCrc32(0UI, vecBytes, 0, 4, forceManaged:=False),
            vecBytes, 4, 5, forceManaged:=False)
        Dim sliceManaged = FileChecksumReader.UpdateCrc32(
            FileChecksumReader.UpdateCrc32(0UI, vecBytes, 0, 4, forceManaged:=True),
            vecBytes, 4, 5, forceManaged:=True)

        Dim multiBuf(199999) As Byte
        Dim rng As New Random(2042)
        rng.NextBytes(multiBuf)
        Dim multiSingleNative = FileChecksumReader.ComputeCrc32(multiBuf, forceManaged:=False)
        Dim multiSingleManaged = FileChecksumReader.ComputeCrc32(multiBuf, forceManaged:=True)
        Dim chunkSizes = {1, 7, 13, 65536, 4093, 65536}
        Dim accNative As UInteger = 0UI
        Dim accManaged As UInteger = 0UI
        Dim pos = 0
        Dim idx = 0
        While pos < multiBuf.Length
            Dim take = If(idx < chunkSizes.Length, Math.Min(chunkSizes(idx), multiBuf.Length - pos), multiBuf.Length - pos)
            accNative = FileChecksumReader.UpdateCrc32(accNative, multiBuf, pos, take, forceManaged:=False)
            accManaged = FileChecksumReader.UpdateCrc32(accManaged, multiBuf, pos, take, forceManaged:=True)
            pos += take
            idx += 1
        End While
        Dim streamOk = twoChunkNative = &HCBF43926UI AndAlso twoChunkManaged = &HCBF43926UI AndAlso
                       sliceNative = &HCBF43926UI AndAlso sliceManaged = &HCBF43926UI AndAlso
                       multiSingleNative = multiSingleManaged AndAlso
                       accNative = multiSingleNative AndAlso accManaged = multiSingleManaged

        Dim fallbackDllMissing = Not FileChecksumReader.ProbeCrc32Delegate(
            Function(initVal As UInteger, buf As Byte(), len As Integer) As UInteger
                Throw New DllNotFoundException("simulated missing ntdll")
            End Function)
        Dim fallbackEntryMissing = Not FileChecksumReader.ProbeCrc32Delegate(
            Function(initVal As UInteger, buf As Byte(), len As Integer) As UInteger
                Throw New EntryPointNotFoundException("simulated missing export")
            End Function)
        Dim fallbackWrongConst = Not FileChecksumReader.ProbeCrc32Delegate(
            Function(initVal As UInteger, buf As Byte(), len As Integer) As UInteger
                Return &H12345678UI
            End Function)
        Dim fallbackBrokenStream = Not FileChecksumReader.ProbeCrc32Delegate(
            Function(initVal As UInteger, buf As Byte(), len As Integer) As UInteger
                If initVal = 0UI AndAlso len = 9 Then Return &HCBF43926UI
                Return &H12345678UI
            End Function)
        Dim probeOk = fallbackDllMissing AndAlso fallbackEntryMissing AndAlso fallbackWrongConst AndAlso fallbackBrokenStream

        Dim fileDir = Path.Combine(root, "crc-file-parity")
        Directory.CreateDirectory(fileDir)
        Dim multiPath = Path.Combine(fileDir, "multi.bin")
        File.WriteAllBytes(multiPath, multiBuf)
        Dim crcNat = ""
        Dim shaNat = ""
        Dim crcMan = ""
        Dim shaMan = ""
        Dim okNat = FileChecksumReader.Compute(multiPath, True, True, CancellationToken.None, crcNat, shaNat)
        Dim okMan = FileChecksumReader.ComputeWithFallbackChoice(multiPath, True, True, True, CancellationToken.None, crcMan, shaMan)
        Dim expectedHex = multiSingleNative.ToString("X8", CultureInfo.InvariantCulture)
        Dim fileParityOk = okNat AndAlso okMan AndAlso
                           crcNat = expectedHex AndAlso crcMan = expectedHex AndAlso
                           shaNat = shaMan AndAlso shaNat.Length = 64

        Check("factcols:crc32-vectors-and-fallback",
              nativeOn AndAlso vecNative = &HCBF43926UI AndAlso vecManaged = &HCBF43926UI AndAlso
              vecHexOk AndAlso emptyOk AndAlso streamOk AndAlso probeOk AndAlso fileParityOk,
              $"native={nativeOn} vec={vecHexOk} empty={emptyOk} stream={streamOk} probe={probeOk} file={fileParityOk}")

        ' ZIP archive CRC-32 header parity
        Dim zipDir = Path.Combine(root, "crc-zip")
        Directory.CreateDirectory(zipDir)
        Dim zipPath = Path.Combine(zipDir, "parity.zip")
        Dim zipPayloads = New List(Of KeyValuePair(Of String, Byte())) From {
            New KeyValuePair(Of String, Byte())("empty.bin", emptyBytes),
            New KeyValuePair(Of String, Byte())("vec.txt", vecBytes),
            New KeyValuePair(Of String, Byte())("utf8.txt", Encoding.UTF8.GetBytes("Привет, FileDO Commander CRC-32!")),
            New KeyValuePair(Of String, Byte())("multi.bin", multiBuf)
        }
        Dim diskPaths As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Using zfs As New FileStream(zipPath, FileMode.Create, FileAccess.Write)
            Using archive As New ZipArchive(zfs, ZipArchiveMode.Create)
                For Each kv In zipPayloads
                    Dim diskFile = Path.Combine(zipDir, kv.Key)
                    File.WriteAllBytes(diskFile, kv.Value)
                    diskPaths(kv.Key) = diskFile
                    Dim entry = archive.CreateEntry(kv.Key, CompressionLevel.Optimal)
                    Using es = entry.Open()
                        If kv.Value.Length > 0 Then es.Write(kv.Value, 0, kv.Value.Length)
                    End Using
                Next
            End Using
        End Using
        Dim zipOk = True
        Dim zipDetail As New List(Of String)()
        Using zfs As New FileStream(zipPath, FileMode.Open, FileAccess.Read)
            Using archive As New ZipArchive(zfs, ZipArchiveMode.Read)
                If archive.Entries.Count <> zipPayloads.Count Then zipOk = False
                For Each entry In archive.Entries
                    Dim zipHex = entry.Crc32.ToString("X8", CultureInfo.InvariantCulture)
                    Dim fileNat = ""
                    Dim fileMan = ""
                    Dim unusedSha = ""
                    Dim diskFile = diskPaths(entry.Name)
                    Dim rNat = FileChecksumReader.Compute(diskFile, True, False, CancellationToken.None, fileNat, unusedSha)
                    Dim rMan = FileChecksumReader.ComputeWithFallbackChoice(diskFile, True, False, True, CancellationToken.None, fileMan, unusedSha)
                    Dim entryOk = rNat AndAlso rMan AndAlso fileNat = zipHex AndAlso fileMan = zipHex
                    If Not entryOk Then zipOk = False
                    zipDetail.Add($"{entry.Name}:{zipHex}/{fileNat}/{fileMan}")
                Next
            End Using
        End Using
        Check("factcols:crc32-zip-archive-parity", zipOk, String.Join(" ", zipDetail))

        ' 128 MB in-memory CRC32 benchmark (<= 30 ms) with guaranteed LOH cleanup
        Const TotalSize As Integer = 128 * 1024 * 1024
        Const TileSize As Integer = 65536
        Dim bigBuf As Byte() = Nothing
        Dim bestMs As Double = Double.MaxValue
        Dim chunkedMs As Double = Double.MaxValue
        Dim singleCrc As UInteger = 0UI
        Dim chunkedCrc As UInteger = 0UI
        Try
            bigBuf = New Byte(TotalSize - 1) {}
            Dim tile(TileSize - 1) As Byte
            Dim tileRng As New Random(2042)
            tileRng.NextBytes(tile)
            For off = 0 To TotalSize - 1 Step TileSize
                Dim copyLen = Math.Min(TileSize, TotalSize - off)
                Buffer.BlockCopy(tile, 0, bigBuf, off, copyLen)
                bigBuf(off) = CByte((bigBuf(off) + (off >> 16)) And &HFF)
            Next

            ' Warm up native path once before timing
            FileChecksumReader.ComputeCrc32(bigBuf, 0, TileSize, forceManaged:=False)

            Dim freq = CDbl(Stopwatch.Frequency)
            For runIdx = 0 To 2
                Dim t0 = Stopwatch.GetTimestamp()
                singleCrc = FileChecksumReader.ComputeCrc32(bigBuf, 0, TotalSize, forceManaged:=False)
                Dim elapsedMs = (Stopwatch.GetTimestamp() - t0) * 1000.0 / freq
                If elapsedMs < bestMs Then bestMs = elapsedMs
            Next

            Dim tc0 = Stopwatch.GetTimestamp()
            Dim acc As UInteger = 0UI
            For off = 0 To TotalSize - 1 Step TileSize
                Dim take = Math.Min(TileSize, TotalSize - off)
                acc = FileChecksumReader.UpdateCrc32(acc, bigBuf, off, take, forceManaged:=False)
            Next
            chunkedMs = (Stopwatch.GetTimestamp() - tc0) * 1000.0 / freq
            chunkedCrc = acc
        Finally
            bigBuf = Nothing
            System.Runtime.GCSettings.LargeObjectHeapCompactionMode = System.Runtime.GCLargeObjectHeapCompactionMode.CompactOnce
            GC.Collect()
            GC.WaitForPendingFinalizers()
            GC.Collect()
        End Try

        Check("factcols:crc32-128mb-speed",
              chunkedCrc = singleCrc AndAlso bestMs <= 30.0,
              $"best={bestMs.ToString("F2", CultureInfo.InvariantCulture)}ms chunked={chunkedMs.ToString("F2", CultureInfo.InvariantCulture)}ms match={chunkedCrc = singleCrc} crc={singleCrc.ToString("X8", CultureInfo.InvariantCulture)}")
    End Sub

    Private Sub CheckHardLinksAndReparse(root As String)
        Dim dir = Path.Combine(root, "links")
        Dim targetDir = Path.Combine(dir, "TargetFolder")
        Dim junctionDir = Path.Combine(dir, "JunctionFolder")
        Directory.CreateDirectory(targetDir)
        Dim orig = Path.Combine(dir, "orig.txt")
        Dim hard = Path.Combine(dir, "hard.txt")
        Dim singleFile = Path.Combine(dir, "single.txt")
        File.WriteAllText(orig, "shared data")
        File.WriteAllText(singleFile, "solo")

        Dim hardMade = CreateHardLinkW(hard, orig, IntPtr.Zero)
        Dim juncMade = TryCreateJunction(junctionDir, targetDir)

        Dim provider As New FileDoFactColumnProvider(Function() Nothing)
        Dim items = New List(Of PanelItem) From {
            New PanelItem("orig.txt", 11, DateTime.Now, False),
            New PanelItem("single.txt", 4, DateTime.Now, False),
            New PanelItem("JunctionFolder", 0, DateTime.Now, True, FileAttributes.Directory Or FileAttributes.ReparsePoint)
        }
        Dim batch = provider.ReadBatch(dir, items, {"hardLinks", "linkType", "linkTarget"}, CultureInfo.InvariantCulture, New LookOptions(), CancellationToken.None)

        Dim hardOk = If(hardMade,
                        batch("orig.txt")("hardLinks").NumericValue.GetValueOrDefault(0) = 2.0 AndAlso
                        batch("orig.txt")("linkType").DisplayText = "Hard link",
                        True)
        Dim soloOk = batch("single.txt")("hardLinks").NumericValue.GetValueOrDefault(0) = 1.0 AndAlso
                     batch("single.txt")("linkType").Outcome = ColumnValueOutcome.Empty
        Dim juncOk = If(juncMade,
                        batch("JunctionFolder")("linkType").DisplayText = "Junction" AndAlso
                        batch("JunctionFolder")("linkTarget").IsAvailable AndAlso
                        String.Equals(batch("JunctionFolder")("linkTarget").DisplayText.TrimEnd("\"c),
                                      Path.GetFullPath(targetDir).TrimEnd("\"c), StringComparison.OrdinalIgnoreCase),
                        True)

        Check("factcols:hardlinks-and-reparse", hardOk AndAlso soloOk AndAlso juncOk,
              $"hardMade={hardMade} hardOk={hardOk} soloOk={soloOk} juncMade={juncMade} juncOk={juncOk} jTarget={batch("JunctionFolder")("linkTarget").DisplayText}")
    End Sub

    Private Function TryCreateJunction(junctionPath As String, targetPath As String) As Boolean
        Try
            Dim psi As New ProcessStartInfo("cmd.exe", $"/c mklink /J ""{junctionPath}"" ""{targetPath}""") With {
                .UseShellExecute = False,
                .CreateNoWindow = True,
                .RedirectStandardOutput = True,
                .RedirectStandardError = True
            }
            Using proc = Process.Start(psi)
                If proc Is Nothing Then Return False
                If Not proc.WaitForExit(3000) Then
                    Try : proc.Kill(True) : Catch : End Try
                    Return False
                End If
                Return proc.ExitCode = 0 AndAlso Directory.Exists(junctionPath)
            End Using
        Catch
            Return False
        End Try
    End Function

    Private Sub CheckShortcutTargets(root As String)
        Dim dir = Path.Combine(root, "shortcuts")
        Directory.CreateDirectory(dir)
        Dim target = Path.Combine(dir, "target.txt")
        File.WriteAllText(target, "hello")
        Dim lnk = Path.Combine(dir, "go.lnk")
        ShellShortcut.Create(lnk, target)
        Dim lnkArgs = Path.Combine(dir, "with-args.lnk")
        CreateShortcutWithArgs(lnkArgs, target, "--flag ""val 1""")

        Dim provider As New FileDoFactColumnProvider(Function() Nothing)
        Dim items = New List(Of PanelItem) From {
            New PanelItem("go.lnk", 0, DateTime.Now, False),
            New PanelItem("with-args.lnk", 0, DateTime.Now, False),
            New PanelItem("target.txt", 5, DateTime.Now, False),
            New PanelItem("missing.lnk", 0, DateTime.Now, False)
        }
        Dim batch = provider.ReadBatch(dir, items, {"shortcutTarget", "shortcutArgs"}, CultureInfo.InvariantCulture, New LookOptions(), CancellationToken.None)
        Dim goOk = String.Equals(batch("go.lnk")("shortcutTarget").DisplayText, target, StringComparison.OrdinalIgnoreCase)
        Dim argsOk = String.Equals(batch("with-args.lnk")("shortcutTarget").DisplayText, target, StringComparison.OrdinalIgnoreCase) AndAlso
                     batch("with-args.lnk")("shortcutArgs").DisplayText = "--flag ""val 1"""
        Dim nonLnkOk = batch("target.txt")("shortcutTarget").Outcome = ColumnValueOutcome.Empty
        Dim missOk = batch("missing.lnk")("shortcutTarget").Outcome = ColumnValueOutcome.Inaccessible

        Check("factcols:shortcut-targets", goOk AndAlso argsOk AndAlso nonLnkOk AndAlso missOk,
              $"go={goOk} args={argsOk} ({batch("with-args.lnk")("shortcutArgs").DisplayText}) nonLnk={nonLnkOk} miss={missOk}")
    End Sub

    Private Sub CreateShortcutWithArgs(linkFile As String, target As String, arguments As String)
        Dim made As Object = New TestShellLinkObject()
        Try
            Dim link = DirectCast(made, ITestShellLinkW)
            link.SetPath(target)
            link.SetWorkingDirectory(Path.GetDirectoryName(target))
            link.SetArguments(arguments)
            DirectCast(made, IPersistFile).Save(linkFile, True)
        Finally
            Marshal.FinalReleaseComObject(made)
        End Try
    End Sub

    <ComImport, Guid("00021401-0000-0000-C000-000000000046")>
    Private Class TestShellLinkObject
    End Class

    <ComImport, Guid("000214F9-0000-0000-C000-000000000046"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)>
    Private Interface ITestShellLinkW
        Sub GetPath(<Out, MarshalAs(UnmanagedType.LPWStr)> file As StringBuilder, size As Integer, findData As IntPtr, flags As UInteger)
        Sub GetIDList(ByRef list As IntPtr)
        Sub SetIDList(list As IntPtr)
        Sub GetDescription(<Out, MarshalAs(UnmanagedType.LPWStr)> name As StringBuilder, size As Integer)
        Sub SetDescription(<MarshalAs(UnmanagedType.LPWStr)> name As String)
        Sub GetWorkingDirectory(<Out, MarshalAs(UnmanagedType.LPWStr)> folder As StringBuilder, size As Integer)
        Sub SetWorkingDirectory(<MarshalAs(UnmanagedType.LPWStr)> folder As String)
        Sub GetArguments(<Out, MarshalAs(UnmanagedType.LPWStr)> arguments As StringBuilder, size As Integer)
        Sub SetArguments(<MarshalAs(UnmanagedType.LPWStr)> arguments As String)
        Sub GetHotkey(ByRef hotkey As Short)
        Sub SetHotkey(hotkey As Short)
        Sub GetShowCmd(ByRef show As Integer)
        Sub SetShowCmd(show As Integer)
        Sub GetIconLocation(<Out, MarshalAs(UnmanagedType.LPWStr)> file As StringBuilder, size As Integer, ByRef index As Integer)
        Sub SetIconLocation(<MarshalAs(UnmanagedType.LPWStr)> file As String, index As Integer)
        Sub SetRelativePath(<MarshalAs(UnmanagedType.LPWStr)> file As String, reserved As UInteger)
        Sub Resolve(window As IntPtr, flags As UInteger)
        Sub SetPath(<MarshalAs(UnmanagedType.LPWStr)> file As String)
    End Interface

    Private Sub CheckTextEncodingAndLineEndings(root As String)
        Dim dir = Path.Combine(root, "encoding")
        Directory.CreateDirectory(dir)
        Dim enc1251 = TextViewerBuffer.ResolveEncoding(ViewerEncoding.Windows1251)

        File.WriteAllBytes(Path.Combine(dir, "utf8bom.txt"), New Byte() {&HEF, &HBB, &HBF}.Concat(Encoding.UTF8.GetBytes("Привет" & vbCrLf & "мир")).ToArray())
        File.WriteAllBytes(Path.Combine(dir, "utf8.txt"), Encoding.UTF8.GetBytes("Привет" & vbLf & "мир"))
        File.WriteAllBytes(Path.Combine(dir, "utf16le.txt"), New Byte() {&HFF, &HFE}.Concat(Encoding.Unicode.GetBytes("Hello" & vbCrLf & "world")).ToArray())
        File.WriteAllBytes(Path.Combine(dir, "utf16be.txt"), New Byte() {&HFE, &HFF}.Concat(Encoding.BigEndianUnicode.GetBytes("Hello" & vbLf & "world")).ToArray())
        File.WriteAllBytes(Path.Combine(dir, "ascii.txt"), Encoding.ASCII.GetBytes("line1" & vbCrLf & "line2" & vbLf & "line3"))
        File.WriteAllBytes(Path.Combine(dir, "win1251.txt"), enc1251.GetBytes("Привет мир, проверка кодировки" & vbCrLf))
        File.WriteAllBytes(Path.Combine(dir, "binary.bin"), New Byte() {0, 1, 2, 3, 4, 5, 0, &HFF, &HFE})

        Dim names = {"utf8bom.txt", "utf8.txt", "utf16le.txt", "utf16be.txt", "ascii.txt", "win1251.txt", "binary.bin"}
        Dim items = names.Select(Function(n) New PanelItem(n, 10, DateTime.Now, False)).ToList()
        Dim provider As New FileDoFactColumnProvider(Function() Nothing)
        Dim batch = provider.ReadBatch(dir, items, {"encoding", "lineEnding"}, CultureInfo.InvariantCulture, New LookOptions(), CancellationToken.None)

        Dim ok = batch("utf8bom.txt")("encoding").DisplayText = "UTF-8 BOM" AndAlso batch("utf8bom.txt")("lineEnding").DisplayText = "CRLF" AndAlso
                 batch("utf8.txt")("encoding").DisplayText = "UTF-8" AndAlso batch("utf8.txt")("lineEnding").DisplayText = "LF" AndAlso
                 batch("utf16le.txt")("encoding").DisplayText = "UTF-16 LE BOM" AndAlso batch("utf16le.txt")("lineEnding").DisplayText = "CRLF" AndAlso
                 batch("utf16be.txt")("encoding").DisplayText = "UTF-16 BE BOM" AndAlso batch("utf16be.txt")("lineEnding").DisplayText = "LF" AndAlso
                 batch("ascii.txt")("encoding").DisplayText = "ASCII" AndAlso batch("ascii.txt")("lineEnding").DisplayText = "Mixed" AndAlso
                 batch("win1251.txt")("encoding").DisplayText = "ANSI (Windows-1251)" AndAlso
                 batch("binary.bin")("encoding").Outcome = ColumnValueOutcome.Empty AndAlso
                 batch("binary.bin")("lineEnding").Outcome = ColumnValueOutcome.Empty

        Check("factcols:text-encoding-and-line-endings", ok,
              $"u8b={batch("utf8bom.txt")("encoding").DisplayText}/{batch("utf8bom.txt")("lineEnding").DisplayText} " &
              $"u8={batch("utf8.txt")("encoding").DisplayText} u16l={batch("utf16le.txt")("encoding").DisplayText} " &
              $"u16b={batch("utf16be.txt")("encoding").DisplayText} asc={batch("ascii.txt")("encoding").DisplayText}/{batch("ascii.txt")("lineEnding").DisplayText} " &
              $"1251={batch("win1251.txt")("encoding").DisplayText} bin={batch("binary.bin")("encoding").Outcome}")
    End Sub

    Private Sub CheckTimestamps(root As String)
        Dim dir = Path.Combine(root, "dates")
        Directory.CreateDirectory(dir)
        Dim f = Path.Combine(dir, "stamped.txt")
        File.WriteAllText(f, "time")
        Dim cTime = New DateTime(2024, 5, 10, 8, 15, 0, DateTimeKind.Local)
        Dim aTime = New DateTime(2025, 6, 11, 9, 25, 0, DateTimeKind.Local)
        Dim mTime = New DateTime(2026, 7, 12, 10, 35, 0, DateTimeKind.Local)
        File.SetCreationTime(f, cTime)
        File.SetLastAccessTime(f, aTime)
        File.SetLastWriteTime(f, mTime)

        Dim provider As New FileDoFactColumnProvider(Function() Nothing)
        Dim items = New List(Of PanelItem) From {
            New PanelItem("stamped.txt", 4, mTime, False),
            New PanelItem("gone.txt", 0, DateTime.MinValue, False)
        }
        Dim batch = provider.ReadBatch(dir, items, {"created", "accessed", "modified"}, CultureInfo.InvariantCulture, New LookOptions(), CancellationToken.None)
        Dim r = batch("stamped.txt")
        Dim datesOk = r("created").IsAvailable AndAlso Math.Abs((r("created").DateValue.Value - cTime).TotalSeconds) < 2 AndAlso
                      r("accessed").IsAvailable AndAlso Math.Abs((r("accessed").DateValue.Value - aTime).TotalSeconds) < 2 AndAlso
                      r("modified").IsAvailable AndAlso Math.Abs((r("modified").DateValue.Value - mTime).TotalSeconds) < 2
        Dim missOk = batch("gone.txt")("created").Outcome = ColumnValueOutcome.Inaccessible

        Check("factcols:timestamps", datesOk AndAlso missOk, $"dates={datesOk} miss={missOk}")
    End Sub

    Private Sub CheckDescriptIonAndCommentsView(root As String)
        Dim dir = Path.Combine(root, "comments")
        Directory.CreateDirectory(dir)
        Dim subDir = Path.Combine(dir, "SubDir")
        Directory.CreateDirectory(subDir)
        File.WriteAllText(Path.Combine(dir, "alpha.txt"), "a")
        File.WriteAllText(Path.Combine(dir, "beta file.txt"), "b")
        File.WriteAllText(Path.Combine(dir, "unlisted.txt"), "u")

        Dim descLines = String.Join(vbCrLf, {
            "alpha.txt First note",
            """beta file.txt"" Second note" & ChrW(4) & "C2",
            "SubDir\ Folder comment",
            "alpha.txt Обновлённая заметка"
        })
        File.WriteAllBytes(Path.Combine(dir, "descript.ion"), New Byte() {&HEF, &HBB, &HBF}.Concat(Encoding.UTF8.GetBytes(descLines)).ToArray())

        Dim provider As New FileDoFactColumnProvider(Function() Nothing)
        Dim items = New List(Of PanelItem) From {
            New PanelItem("alpha.txt", 1, DateTime.Now, False),
            New PanelItem("beta file.txt", 1, DateTime.Now, False),
            New PanelItem("unlisted.txt", 1, DateTime.Now, False),
            New PanelItem("SubDir", 0, DateTime.Now, True)
        }
        Dim batch = provider.ReadBatch(dir, items, {"comment"}, CultureInfo.InvariantCulture, New LookOptions(), CancellationToken.None)
        Dim provOk = batch("alpha.txt")("comment").DisplayText = "Обновлённая заметка" AndAlso
                     batch("beta file.txt")("comment").DisplayText = "Second note" AndAlso
                     batch("SubDir")("comment").DisplayText = "Folder comment" AndAlso
                     batch("unlisted.txt")("comment").Outcome = ColumnValueOutcome.Empty

        ' End-to-end check: Ctrl+Shift+F2 comments view loads descript.ion via background filler.
        Dim store As New SettingsStore(Path.Combine(root, "comments-win"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store) With {.AltGrDown = Function() False, .QuickSearchLayoutChar = Function(k) Nothing}
        Dim uiOk = False
        Dim detail = ""
        Try
            w.ActiveHost.NavigateTo(dir)
            SelfTest.PumpUntilListed(w.ActiveHost, dir)
            w.SetScheme(KeyScheme.TotalCommander)
            w.HandleWindowKey(Key.F2, ModifierKeys.Control Or ModifierKeys.Shift)
            Dim active = w.ActiveHost.IsColumnViewActive("comments")
            Dim filler = w.ActiveHost.View.ColumnFiller
            Dim idle = filler IsNot Nothing AndAlso filler.WaitForIdleAsync(3000).GetAwaiter().GetResult()
            PumpDispatcher()
            Dim betaRow = w.ActiveHost.View.List.Items.FirstOrDefault(Function(it) String.Equals(it.Name, "beta file.txt", StringComparison.OrdinalIgnoreCase))
            Dim betaComment = If(betaRow IsNot Nothing, w.ActiveHost.View.List.CustomCellValue(betaRow, "filedo.comment").DisplayText, "")
            uiOk = active AndAlso idle AndAlso betaComment = "Second note"
            detail = $"active={active} idle={idle} beta='{betaComment}'"
        Finally
            w.Close()
        End Try

        Check("factcols:descript-ion-and-comments-view", provOk AndAlso uiOk, $"prov={provOk} ui={uiOk} ({detail})")
    End Sub

    Private Sub PumpDispatcher()
        Dim frame As New DispatcherFrame()
        Dispatcher.CurrentDispatcher.BeginInvoke(DispatcherPriority.Background, Sub() frame.Continue = False)
        Dispatcher.PushFrame(frame)
    End Sub

    Private Sub CheckFactReaderAdapter(root As String)
        Dim dir = Path.Combine(root, "fact-adapter")
        Directory.CreateDirectory(dir)
        Dim jpgPath = Path.Combine(dir, "photo.jpg")
        WriteSyntheticJpegWithExif(jpgPath, "2024:07:15 14:30:45")
        Dim mp3Path = Path.Combine(dir, "song.mp3")
        WriteSyntheticMp3Id3v2(mp3Path, "Sunrise", "Artist A", "Album B", "2023", "4", "Ambient")
        Dim txtPath = Path.Combine(dir, "note.txt")
        File.WriteAllText(txtPath, "plain")

        Dim adapter As New FactReaderColumnProvider()
        Dim fields = {"dateTaken", "artist", "title", "album", "year", "track", "genre"}
        Dim items = New List(Of PanelItem) From {
            New PanelItem("photo.jpg", 100, DateTime.Now, False),
            New PanelItem("song.mp3", 100, DateTime.Now, False),
            New PanelItem("note.txt", 5, DateTime.Now, False),
            New PanelItem("missing.mp3", 0, DateTime.Now, False)
        }
        Dim batch = adapter.ReadBatch(dir, items, fields, CultureInfo.InvariantCulture, New LookOptions(), CancellationToken.None)
        Dim jpgOk = batch("photo.jpg")("dateTaken").IsAvailable AndAlso
                    batch("photo.jpg")("dateTaken").DateValue.Value = New DateTime(2024, 7, 15, 14, 30, 45)
        Dim mp3Ok = batch("song.mp3")("title").DisplayText = "Sunrise" AndAlso
                    batch("song.mp3")("artist").DisplayText = "Artist A" AndAlso
                    batch("song.mp3")("album").DisplayText = "Album B" AndAlso
                    batch("song.mp3")("year").NumericValue.GetValueOrDefault(0) = 2023.0 AndAlso
                    batch("song.mp3")("track").NumericValue.GetValueOrDefault(0) = 4.0 AndAlso
                    batch("song.mp3")("genre").DisplayText = "Ambient"
        Dim unsupOk = batch("note.txt")("artist").Outcome = ColumnValueOutcome.Unsupported
        Dim missOk = batch("missing.mp3")("artist").Outcome = ColumnValueOutcome.Inaccessible

        Dim cancelled = False
        Using cts As New CancellationTokenSource()
            cts.Cancel()
            Try
                adapter.ReadBatch(dir, items, fields, CultureInfo.InvariantCulture, New LookOptions(), cts.Token)
            Catch ex As OperationCanceledException
                cancelled = True
            End Try
        End Using

        Check("factcols:factreader-adapter",
              jpgOk AndAlso mp3Ok AndAlso unsupOk AndAlso missOk AndAlso cancelled,
              $"jpg={jpgOk} mp3={mp3Ok} unsup={unsupOk} miss={missOk} cancel={cancelled}")
    End Sub

    Private Sub WriteSyntheticJpegWithExif(path As String, exifDate As String)
        Dim dateBytes = Encoding.ASCII.GetBytes(exifDate & ChrW(0))
        Dim tiff As New MemoryStream()
        Using bw As New BinaryWriter(tiff, Encoding.ASCII, True)
            bw.Write(Encoding.ASCII.GetBytes("II"))
            bw.Write(CUShort(42))
            bw.Write(CUInt(8))
            bw.Write(CUShort(1))
            bw.Write(CUShort(&H8769))
            bw.Write(CUShort(4))
            bw.Write(CUInt(1))
            bw.Write(CUInt(26))
            bw.Write(CUInt(0))
            bw.Write(CUShort(1))
            bw.Write(CUShort(&H9003))
            bw.Write(CUShort(2))
            bw.Write(CUInt(dateBytes.Length))
            bw.Write(CUInt(44))
            bw.Write(CUInt(0))
            bw.Write(dateBytes)
        End Using
        Dim tiffBytes = tiff.ToArray()
        Dim segLen = CUShort(6 + tiffBytes.Length + 2)
        Using fs As New FileStream(path, FileMode.Create, FileAccess.Write)
            fs.WriteByte(&HFF) : fs.WriteByte(&HD8)
            fs.WriteByte(&HFF) : fs.WriteByte(&HE1)
            Dim lenBuf(1) As Byte
            BinaryPrimitives.WriteUInt16BigEndian(lenBuf, segLen)
            fs.Write(lenBuf, 0, 2)
            fs.Write(Encoding.ASCII.GetBytes("Exif" & ChrW(0) & ChrW(0)), 0, 6)
            fs.Write(tiffBytes, 0, tiffBytes.Length)
            fs.WriteByte(&HFF) : fs.WriteByte(&HD9)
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
        ms.WriteByte(0) : ms.WriteByte(0)
        ms.WriteByte(3)
        ms.Write(textBytes, 0, textBytes.Length)
    End Sub

End Module
