Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Media.Imaging

' Self-test for ThumbnailCache and DecodeNonLocking (FILEDO-0709, phase P03 of FILEDO-0384).
Friend Module SelfTestThumbnailCache

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        Dim folder = Path.Combine(root, "thumbnail-cache")
        Directory.CreateDirectory(folder)
        Dim cacheDir = Path.Combine(folder, "cache")
        Dim srcDir = Path.Combine(folder, "src")
        Directory.CreateDirectory(srcDir)

        CheckDefaultLocationApartFromSettings()
        CheckMissThenHitAndSize(cacheDir, srcDir)
        CheckInvalidationOnModtimeAndSize(cacheDir, srcDir)
        CheckLruEviction(folder, srcDir)
        CheckClearCache(folder, srcDir)
        CheckNonLockingMoveAndDelete(folder, srcDir)
        CheckFallbackAndCorruptRecovery(folder, srcDir)
        CheckCancellation(folder, srcDir)
        CheckConcurrency(folder, srcDir)
    End Sub

    Private Sub CheckDefaultLocationApartFromSettings()
        Dim thumbDir = ThumbnailCache.DefaultCacheFolder()
        Dim settingsDir = SettingsStore.DefaultFolder(AppContext.BaseDirectory)
        Dim expectedSuffix = If(CommanderAppData.OverrideDir() Is Nothing,
                                Path.Combine("FileDO", "Commander", "thumbnails"),
                                Path.Combine("Commander", "thumbnails"))
        Dim ok = thumbDir.IndexOf(expectedSuffix, StringComparison.OrdinalIgnoreCase) >= 0 AndAlso
                 Not thumbDir.StartsWith(settingsDir, StringComparison.OrdinalIgnoreCase) AndAlso
                 Not settingsDir.StartsWith(thumbDir, StringComparison.OrdinalIgnoreCase)
        Check("thumb:default-folder-local", ok, thumbDir)
    End Sub

    Private Sub CheckMissThenHitAndSize(cacheDir As String, srcDir As String)
        Dim imgPath = Path.Combine(srcDir, "sample.png")
        WriteTestPng(imgPath, 160, 80, 1)
        Dim cache As New ThumbnailCache(cacheDir, 10L * 1024L * 1024L)

        Dim miss = cache.GetThumbnail(imgPath, 64, CancellationToken.None)
        Dim hit = cache.GetThumbnail(imgPath, 64, CancellationToken.None)
        Dim aspectOk = miss.Image IsNot Nothing AndAlso miss.Image.PixelWidth <= 64 AndAlso miss.Image.PixelHeight <= 64 AndAlso
                       miss.Image.PixelWidth > miss.Image.PixelHeight
        Dim diskPngSize = New FileInfo(Path.Combine(cacheDir, miss.CacheKey & ".png")).Length
        Dim reported = cache.GetCacheSizeBytes()
        Check("thumb:miss-then-hit", miss.Status = ThumbnailStatus.Ok AndAlso Not miss.FromCache AndAlso
                                     hit.Status = ThumbnailStatus.Ok AndAlso hit.FromCache AndAlso
                                     hit.Image IsNot Nothing AndAlso aspectOk AndAlso
                                     miss.CacheKey = hit.CacheKey,
              If(miss.Image Is Nothing, "null", miss.Image.PixelWidth & "x" & miss.Image.PixelHeight))
        Check("thumb:size-bytes-accurate", reported = diskPngSize AndAlso reported > 0,
              reported & " vs " & diskPngSize)

        ' Reopening a fresh cache instance reads the persisted index and hits disk.
        Dim reopened As New ThumbnailCache(cacheDir, 10L * 1024L * 1024L)
        Dim hit2 = reopened.GetThumbnail(imgPath, 64, CancellationToken.None)
        Check("thumb:persisted-across-restart", hit2.Status = ThumbnailStatus.Ok AndAlso hit2.FromCache AndAlso
                                                reopened.GetCacheSizeBytes() = diskPngSize)
    End Sub

    Private Sub CheckInvalidationOnModtimeAndSize(cacheDir As String, srcDir As String)
        Dim imgPath = Path.Combine(srcDir, "changing.png")
        WriteTestPng(imgPath, 96, 96, 10)
        Dim cache As New ThumbnailCache(cacheDir, 10L * 1024L * 1024L)

        Dim first = cache.GetThumbnail(imgPath, 64, CancellationToken.None)
        Dim oldUtc = File.GetLastWriteTimeUtc(imgPath)

        ' Same content/size, changed modtime -> must miss with a new key.
        File.SetLastWriteTimeUtc(imgPath, oldUtc.AddSeconds(5))
        Dim modtimeMiss = cache.GetThumbnail(imgPath, 64, CancellationToken.None)
        Check("thumb:invalidate-on-modtime", modtimeMiss.Status = ThumbnailStatus.Ok AndAlso Not modtimeMiss.FromCache AndAlso
                                             modtimeMiss.CacheKey <> first.CacheKey)

        ' Different size -> must miss with a new key.
        WriteTestPng(imgPath, 128, 128, 20)
        File.SetLastWriteTimeUtc(imgPath, oldUtc.AddSeconds(10))
        Dim sizeMiss = cache.GetThumbnail(imgPath, 64, CancellationToken.None)
        Check("thumb:invalidate-on-size", sizeMiss.Status = ThumbnailStatus.Ok AndAlso Not sizeMiss.FromCache AndAlso
                                          sizeMiss.CacheKey <> modtimeMiss.CacheKey)
    End Sub

    Private Sub CheckLruEviction(folder As String, srcDir As String)
        Dim lruDir = Path.Combine(folder, "lru-cache")
        Dim p1 = Path.Combine(srcDir, "lru1.png")
        Dim p2 = Path.Combine(srcDir, "lru2.png")
        Dim p3 = Path.Combine(srcDir, "lru3.png")
        WriteTestPng(p1, 96, 96, 101)
        WriteTestPng(p2, 96, 96, 202)
        WriteTestPng(p3, 96, 96, 303)

        Dim measure As New ThumbnailCache(lruDir, 10L * 1024L * 1024L)
        Dim r1 = measure.GetThumbnail(p1, 64, CancellationToken.None)
        Dim s1 = New FileInfo(Path.Combine(lruDir, r1.CacheKey & ".png")).Length
        Dim r2 = measure.GetThumbnail(p2, 64, CancellationToken.None)
        Dim s2 = New FileInfo(Path.Combine(lruDir, r2.CacheKey & ".png")).Length
        Dim r3 = measure.GetThumbnail(p3, 64, CancellationToken.None)
        Dim s3 = New FileInfo(Path.Combine(lruDir, r3.CacheKey & ".png")).Length
        measure.ClearCache()

        ' Cap holds exactly two items (plus small slack below three items).
        Dim cap = Math.Max(s1 + s2, s1 + s3)
        Dim smallest = Math.Min(s1, Math.Min(s2, s3))
        If cap >= s1 + s2 + s3 Then cap = s1 + s2 + s3 - Math.Max(1L, smallest \ 2L)

        Dim cache As New ThumbnailCache(lruDir, cap)
        Dim a1 = cache.GetThumbnail(p1, 64, CancellationToken.None)
        Dim a2 = cache.GetThumbnail(p2, 64, CancellationToken.None)
        ' Touch p1 so p2 becomes least-recently-used.
        Dim touch1 = cache.GetThumbnail(p1, 64, CancellationToken.None)
        Dim a3 = cache.GetThumbnail(p3, 64, CancellationToken.None)

        Dim p1Exists = File.Exists(Path.Combine(lruDir, a1.CacheKey & ".png"))
        Dim p2Exists = File.Exists(Path.Combine(lruDir, a2.CacheKey & ".png"))
        Dim p3Exists = File.Exists(Path.Combine(lruDir, a3.CacheKey & ".png"))
        Dim sizeAfter = cache.GetCacheSizeBytes()
        Check("thumb:lru-evicts-oldest", touch1.FromCache AndAlso sizeAfter <= cap AndAlso
                                         p1Exists AndAlso Not p2Exists AndAlso p3Exists,
              String.Format("cap={0} size={1} p1={2} p2={3} p3={4}", cap, sizeAfter, p1Exists, p2Exists, p3Exists))
    End Sub

    Private Sub CheckClearCache(folder As String, srcDir As String)
        Dim clearDir = Path.Combine(folder, "clear-cache")
        Dim p1 = Path.Combine(srcDir, "clear1.png")
        WriteTestPng(p1, 64, 64, 77)
        Dim cache As New ThumbnailCache(clearDir, 10L * 1024L * 1024L)
        cache.GetThumbnail(p1, 64, CancellationToken.None)
        Dim beforeBytes = cache.GetCacheSizeBytes()
        Dim freed = cache.ClearCache()
        Dim afterBytes = cache.GetCacheSizeBytes()
        Dim filesLeft = If(Directory.Exists(clearDir), Directory.GetFiles(clearDir).Length, 0)
        Check("thumb:clear-cache", beforeBytes > 0 AndAlso freed >= beforeBytes AndAlso
                                   afterBytes = 0 AndAlso filesLeft = 0,
              String.Format("before={0} freed={1} after={2} files={3}", beforeBytes, freed, afterBytes, filesLeft))
    End Sub

    Private Sub CheckNonLockingMoveAndDelete(folder As String, srcDir As String)
        Dim nlDir = Path.Combine(folder, "nonlock-cache")
        Dim cache As New ThumbnailCache(nlDir, 10L * 1024L * 1024L)
        Dim srcPath = Path.Combine(srcDir, "locktest.png")
        Dim movedPath = Path.Combine(srcDir, "locktest-moved.png")
        WriteTestPng(srcPath, 80, 60, 55)

        Dim res = cache.GetThumbnail(srcPath, 64, CancellationToken.None)
        Dim moveOk = False
        Try
            File.Move(srcPath, movedPath)
            moveOk = File.Exists(movedPath)
        Catch
            moveOk = False
        End Try

        Dim direct = ThumbnailCache.DecodeNonLocking(movedPath, 64, CancellationToken.None)
        Dim deleteOk = False
        Try
            File.Delete(movedPath)
            deleteOk = Not File.Exists(movedPath)
        Catch
            deleteOk = False
        End Try
        Check("thumb:non-locking-move-delete", res.Status = ThumbnailStatus.Ok AndAlso direct IsNot Nothing AndAlso
                                               moveOk AndAlso deleteOk)
    End Sub

    Private Sub CheckFallbackAndCorruptRecovery(folder As String, srcDir As String)
        Dim fbDir = Path.Combine(folder, "fallback-cache")
        Dim cache As New ThumbnailCache(fbDir, 10L * 1024L * 1024L)
        Dim badFile = Path.Combine(srcDir, "not-an-image.txt")
        File.WriteAllText(badFile, "plain text, not an image")
        Dim missingFile = Path.Combine(srcDir, "does-not-exist.png")

        Dim badRes = cache.GetThumbnail(badFile, 64, CancellationToken.None)
        Dim badRes2 = cache.GetThumbnail(badFile, 64, CancellationToken.None)
        Dim missRes = cache.GetThumbnail(missingFile, 64, CancellationToken.None)
        Check("thumb:fallback-non-image-missing", badRes.Status = ThumbnailStatus.Failed AndAlso badRes.Image Is Nothing AndAlso
                                                  badRes2.Status = ThumbnailStatus.Failed AndAlso badRes2.ErrorReason = "cached-failure" AndAlso
                                                  missRes.Status = ThumbnailStatus.Failed AndAlso missRes.Image Is Nothing)

        ' Overwrite a cached thumbnail with corrupt bytes; next lookup must self-heal from source.
        Dim goodFile = Path.Combine(srcDir, "heal.png")
        WriteTestPng(goodFile, 64, 64, 33)
        Dim initial = cache.GetThumbnail(goodFile, 64, CancellationToken.None)
        Dim cachedFile = Path.Combine(fbDir, initial.CacheKey & ".png")
        File.WriteAllBytes(cachedFile, New Byte() {1, 2, 3, 4, 5})
        Dim healed = cache.GetThumbnail(goodFile, 64, CancellationToken.None)
        Check("thumb:corrupt-cache-self-heals", initial.Status = ThumbnailStatus.Ok AndAlso
                                                healed.Status = ThumbnailStatus.Ok AndAlso Not healed.FromCache AndAlso
                                                healed.Image IsNot Nothing)
    End Sub

    Private Sub CheckCancellation(folder As String, srcDir As String)
        Dim cDir = Path.Combine(folder, "cancel-cache")
        Dim cache As New ThumbnailCache(cDir, 10L * 1024L * 1024L)
        Dim imgPath = Path.Combine(srcDir, "cancel.png")
        WriteTestPng(imgPath, 64, 64, 88)
        Using cts As New CancellationTokenSource()
            cts.Cancel()
            Dim syncRes = cache.GetThumbnail(imgPath, 64, cts.Token)
            Dim asyncRes = cache.GetThumbnailAsync(imgPath, 64, cts.Token).GetAwaiter().GetResult()
            Dim direct = ThumbnailCache.DecodeNonLocking(imgPath, 64, cts.Token)
            Check("thumb:honors-cancellation", syncRes.Status = ThumbnailStatus.Cancelled AndAlso
                                               asyncRes.Status = ThumbnailStatus.Cancelled AndAlso
                                               direct Is Nothing AndAlso cache.GetCacheSizeBytes() = 0)
        End Using
    End Sub

    Private Sub CheckConcurrency(folder As String, srcDir As String)
        Dim concDir = Path.Combine(folder, "conc-cache")
        Dim cache As New ThumbnailCache(concDir, 10L * 1024L * 1024L)
        Dim paths(3) As String
        For i = 0 To paths.Length - 1
            paths(i) = Path.Combine(srcDir, "conc-" & i.ToString() & ".png")
            WriteTestPng(paths(i), 64, 64, 400 + i)
        Next
        Dim tasks = Enumerable.Range(0, 12).Select(Function(i) cache.GetThumbnailAsync(paths(i Mod paths.Length), 64, CancellationToken.None)).ToArray()
        Task.WaitAll(tasks)
        Dim allOk = tasks.All(Function(t) t.Result.Status = ThumbnailStatus.Ok AndAlso t.Result.Image IsNot Nothing)
        Check("thumb:concurrent-access", allOk AndAlso cache.GetCacheSizeBytes() > 0)
    End Sub

    Private Sub WriteTestPng(filePath As String, width As Integer, height As Integer, seed As Integer)
        Dim stride = width * 4
        Dim pixels(height * stride - 1) As Byte
        Dim state As ULong = (CULng(Math.Abs(seed)) * 1664525UL + 1013904223UL) And &HFFFFFFFFUL
        For i = 0 To pixels.Length - 1 Step 4
            state = (state * 1664525UL + 1013904223UL) And &HFFFFFFFFUL
            pixels(i) = CByte(state And &HFFUL)
            pixels(i + 1) = CByte((state >> 8) And &HFFUL)
            pixels(i + 2) = CByte((state >> 16) And &HFFUL)
            pixels(i + 3) = 255
        Next
        Dim bmp = BitmapSource.Create(width, height, 96, 96, PixelFormats.Bgra32, Nothing, pixels, stride)
        Dim encoder As New PngBitmapEncoder()
        encoder.Frames.Add(BitmapFrame.Create(bmp))
        Using fs As New FileStream(filePath, FileMode.Create, FileAccess.Write, FileShare.None)
            encoder.Save(fs)
        End Using
    End Sub

End Module
