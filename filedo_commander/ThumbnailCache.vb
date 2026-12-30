Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Security.Cryptography
Imports System.Text
Imports System.Text.Json
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Media.Imaging
Imports Sza.AtomicFile

Public Enum ThumbnailStatus
    Ok = 0
    Failed = 1
    Cancelled = 2
End Enum

Public NotInheritable Class ThumbnailResult
    Public ReadOnly Property Status As ThumbnailStatus
    Public ReadOnly Property Image As BitmapSource
    Public ReadOnly Property FromCache As Boolean
    Public ReadOnly Property CacheKey As String
    Public ReadOnly Property ErrorReason As String
    ' The picture's own size, upright; 0 when the result came from the cache.
    Public Property SourceWidth As Integer
    Public Property SourceHeight As Integer

    Private Sub New(status As ThumbnailStatus, image As BitmapSource, fromCache As Boolean, cacheKey As String, errorReason As String)
        Me.Status = status
        Me.Image = image
        Me.FromCache = fromCache
        Me.CacheKey = cacheKey
        Me.ErrorReason = errorReason
    End Sub

    Friend Shared Function Succeeded(image As BitmapSource, fromCache As Boolean, cacheKey As String) As ThumbnailResult
        Return New ThumbnailResult(ThumbnailStatus.Ok, image, fromCache, cacheKey, Nothing)
    End Function

    Friend Shared Function Fail(reason As String, Optional cacheKey As String = Nothing) As ThumbnailResult
        Return New ThumbnailResult(ThumbnailStatus.Failed, Nothing, False, cacheKey, reason)
    End Function

    Friend Shared Function Cancel(Optional cacheKey As String = Nothing) As ThumbnailResult
        Return New ThumbnailResult(ThumbnailStatus.Cancelled, Nothing, False, cacheKey, "cancelled")
    End Function
End Class

' Persistent, size-limited per-PC thumbnail disk cache with a non-locking background image decoder
' (FILEDO-0709, phase P03 of FILEDO-0384).
'
' Stored under %LOCALAPPDATA%\FileDO\Commander\thumbnails by default - never in the synced settings
' folder. Source files are opened with FileShare.ReadWrite Or FileShare.Delete, copied into memory,
' and closed before WPF decoding begins so NAS/share files are never held locked against FileDO jobs
' or FMS_Win. Cache files and index.json are written atomically via SettingsStore.WriteAtomic.
Public NotInheritable Class ThumbnailCache
    Implements IDisposable

    Public Const DefaultMaxCacheBytes As Long = 256L * 1024L * 1024L
    Public Const DefaultMaxDecodeFileBytes As Long = 64L * 1024L * 1024L
    Public Const DefaultMaxNegativeEntries As Integer = 2048
    Public Const DefaultIndexSaveDelayMs As Integer = 3000
    Public Const IndexFileName As String = "index.json"
    Private Const CacheExtension As String = ".png"
    Private Const TempMarker As String = ".writing-"
    Private Const OwnFolderName As String = "FileDO thumbnails"
    Private Const KeyLength As Integer = 64
    Private Const CopyBufferBytes As Integer = 65536
    Private Const IndexVersion As Integer = 1

    Private ReadOnly _gate As New Object()
    Private ReadOnly _index As New Dictionary(Of String, CacheEntry)(StringComparer.Ordinal)
    Private ReadOnly _negativeKeys As New HashSet(Of String)(StringComparer.Ordinal)
    Private ReadOnly _negativeOrder As New Queue(Of String)()
    Private _indexLoaded As Boolean
    Private _sessionReconciled As Boolean
    Private _indexDirty As Boolean
    Private _disposed As Boolean
    Private _saveTimer As Timer
    Private _indexSaveDelayMs As Integer = DefaultIndexSaveDelayMs
    Private _indexWriteCount As Integer
    Private _totalBytes As Long
    Private _lastAccessTicks As Long
    Private _maxCacheBytes As Long
    Private _maxDecodeFileBytes As Long

    Public ReadOnly Property CacheFolder As String

    Friend Property IndexSaveDelayMs As Integer
        Get
            SyncLock _gate
                Return _indexSaveDelayMs
            End SyncLock
        End Get
        Set(value As Integer)
            SyncLock _gate
                _indexSaveDelayMs = Math.Max(0, value)
            End SyncLock
        End Set
    End Property

    Public ReadOnly Property IndexWriteCount As Integer
        Get
            Return Volatile.Read(_indexWriteCount)
        End Get
    End Property

    Public Property MaxCacheBytes As Long
        Get
            SyncLock _gate
                Return _maxCacheBytes
            End SyncLock
        End Get
        Set(value As Long)
            SyncLock _gate
                _maxCacheBytes = Math.Max(0L, value)
            End SyncLock
        End Set
    End Property

    Public Property MaxDecodeFileBytes As Long
        Get
            SyncLock _gate
                Return _maxDecodeFileBytes
            End SyncLock
        End Get
        Set(value As Long)
            SyncLock _gate
                _maxDecodeFileBytes = Math.Max(1L, value)
            End SyncLock
        End Set
    End Property

    Public Sub New(Optional cacheFolder As String = Nothing, Optional maxCacheBytes As Long = DefaultMaxCacheBytes)
        Me.CacheFolder = If(String.IsNullOrWhiteSpace(cacheFolder), DefaultCacheFolder(), Path.GetFullPath(cacheFolder.Trim()))
        _maxCacheBytes = Math.Max(0L, maxCacheBytes)
        _maxDecodeFileBytes = DefaultMaxDecodeFileBytes
    End Sub

    Public Shared Function DefaultCacheFolder() As String
        Return Path.Combine(CommanderAppData.CommanderRoot(), "thumbnails")
    End Function

    ' The folder the cache lives in for the folder chosen in Settings: the default one, or a folder of its own
    ' inside the chosen one, so the user's files never lie among the cached pictures (FILEDO-0384).
    Friend Shared Function ResolveFolder(chosen As String) As String
        If String.IsNullOrWhiteSpace(chosen) Then Return DefaultCacheFolder()
        Dim full As String
        Try
            full = Path.TrimEndingDirectorySeparator(Path.GetFullPath(chosen.Trim()))
        Catch
            Return DefaultCacheFolder()
        End Try
        If String.Equals(full, DefaultCacheFolder(), StringComparison.OrdinalIgnoreCase) Then Return DefaultCacheFolder()
        If String.Equals(Path.GetFileName(full), OwnFolderName, StringComparison.OrdinalIgnoreCase) Then Return full
        Return Path.Combine(full, OwnFolderName)
    End Function

    ' Only what this class writes: <64 hex digits>.png, index.json, and their unfinished copies
    ' (legacy .writing-* and Sza.AtomicFile's .<32 hex>.tmp).
    Friend Shared Function IsOwnFileName(name As String) As Boolean
        If String.IsNullOrEmpty(name) Then Return False
        Dim marker = name.IndexOf(TempMarker, StringComparison.OrdinalIgnoreCase)
        Dim stem As String
        If marker > 0 Then
            stem = name.Substring(0, marker)
        ElseIf name.EndsWith(AtomicFile.TemporaryExtension, StringComparison.OrdinalIgnoreCase) AndAlso
               name.Length > 33 + AtomicFile.TemporaryExtension.Length Then
            Dim suffixStart = name.Length - AtomicFile.TemporaryExtension.Length - 32
            If suffixStart > 1 AndAlso name(suffixStart - 1) = "."c AndAlso
               name.AsSpan(suffixStart, 32).ToString().All(AddressOf Char.IsAsciiHexDigit) Then
                stem = name.Substring(0, suffixStart - 1)
            Else
                Return False
            End If
        Else
            stem = name
        End If
        If String.Equals(stem, IndexFileName, StringComparison.OrdinalIgnoreCase) Then Return True
        Return stem.Length = KeyLength + CacheExtension.Length AndAlso
               stem.EndsWith(CacheExtension, StringComparison.OrdinalIgnoreCase) AndAlso
               stem.Take(KeyLength).All(AddressOf Char.IsAsciiHexDigit)
    End Function

    Public Shared Function ComputeKey(filePath As String, fileSize As Long, lastWriteUtcTicks As Long, maxEdge As Integer) As String
        Dim normalized As String
        Try
            normalized = Path.GetFullPath(filePath).ToUpperInvariant()
        Catch
            normalized = If(filePath, "").Trim().ToUpperInvariant()
        End Try
        Dim raw = String.Concat(
            normalized, "|",
            fileSize.ToString(CultureInfo.InvariantCulture), "|",
            lastWriteUtcTicks.ToString(CultureInfo.InvariantCulture), "|",
            Math.Max(0, maxEdge).ToString(CultureInfo.InvariantCulture))
        Dim hash = SHA256.HashData(Encoding.UTF8.GetBytes(raw))
        Return Convert.ToHexString(hash).ToLowerInvariant()
    End Function

    ' Total bytes of tracked cached thumbnail files currently stored on disk.
    Public Function GetCacheSizeBytes() As Long
        SyncLock _gate
            EnsureIndexLoadedLocked()
            Return _totalBytes
        End SyncLock
    End Function

    ' Evicts least-recently-used thumbnails until total tracked bytes fit within MaxCacheBytes.
    ' Returns bytes freed from disk.
    Public Function EvictIfNeeded() As Long
        SyncLock _gate
            EnsureIndexLoadedLocked()
            Dim freed = EvictLocked(0L)
            If freed > 0L Then MarkIndexDirtyLocked()
            Return freed
        End SyncLock
    End Function

    ' Deletes all cached thumbnails, index.json, and leftover temp files in CacheFolder; any other file stays.
    ' Returns total bytes freed from disk.
    Public Function ClearCache() As Long
        Dim freed As Long = 0
        SyncLock _gate
            CancelSaveTimerLocked()
            _index.Clear()
            _negativeKeys.Clear()
            _negativeOrder.Clear()
            _totalBytes = 0
            _indexDirty = False
            _lastAccessTicks = 0
            _indexLoaded = True
            _sessionReconciled = True
            If Directory.Exists(CacheFolder) Then
                Dim files As String()
                Try
                    files = Directory.GetFiles(CacheFolder)
                Catch
                    files = Array.Empty(Of String)()
                End Try
                For Each f In files
                    If Not IsOwnFileName(Path.GetFileName(f)) Then Continue For
                    Dim size As Long = 0
                    Try
                        size = New FileInfo(f).Length
                    Catch
                    End Try
                    Try
                        File.Delete(f)
                        freed += size
                    Catch
                    End Try
                Next
            End If
        End SyncLock
        Return freed
    End Function

    Public Function GetThumbnailAsync(filePath As String, maxEdge As Integer, Optional cancel As CancellationToken = Nothing) As Task(Of ThumbnailResult)
        If cancel.IsCancellationRequested Then
            Return Task.FromResult(ThumbnailResult.Cancel())
        End If
        Return Task.Run(Function() GetThumbnail(filePath, maxEdge, cancel))
    End Function

    Public Function GetThumbnail(filePath As String, maxEdge As Integer, Optional cancel As CancellationToken = Nothing) As ThumbnailResult
        If cancel.IsCancellationRequested Then Return ThumbnailResult.Cancel()
        If String.IsNullOrWhiteSpace(filePath) Then Return ThumbnailResult.Fail("empty-path")

        Dim fileSize As Long
        Dim lastWriteTicks As Long
        Try
            Dim info As New FileInfo(filePath)
            If Not info.Exists Then Return ThumbnailResult.Fail("missing")
            fileSize = info.Length
            lastWriteTicks = info.LastWriteTimeUtc.Ticks
        Catch ex As Exception
            Return ThumbnailResult.Fail("stat-failed:" & ex.GetType().Name)
        End Try

        Dim effectiveMaxEdge = Math.Max(0, maxEdge)
        Dim key = ComputeKey(filePath, fileSize, lastWriteTicks, effectiveMaxEdge)
        Dim cachedFileName As String = Nothing

        SyncLock _gate
            EnsureIndexLoadedLocked()
            If _negativeKeys.Contains(key) Then
                Return ThumbnailResult.Fail("cached-failure", key)
            End If
            Dim entry As CacheEntry = Nothing
            If _index.TryGetValue(key, entry) Then
                cachedFileName = entry.FileName
            End If
        End SyncLock

        If cachedFileName IsNot Nothing Then
            Dim cachedPath = Path.Combine(CacheFolder, cachedFileName)
            Dim cachedRes = ReadAndDecodeCached(cachedPath, cancel, key)
            If cachedRes.Status = ThumbnailStatus.Cancelled Then
                Return cachedRes
            End If
            If cachedRes.Status = ThumbnailStatus.Ok Then
                SyncLock _gate
                    EnsureIndexLoadedLocked()
                    Dim entry As CacheEntry = Nothing
                    If _index.TryGetValue(key, entry) Then
                        entry.LastAccessUtcTicks = NextAccessTicksLocked()
                        MarkIndexDirtyLocked()
                    End If
                End SyncLock
                Return cachedRes
            End If
            ' Missing or corrupted cached thumbnail: drop it and regenerate from source.
            SyncLock _gate
                EnsureIndexLoadedLocked()
                Dim prev As CacheEntry = Nothing
                If _index.TryGetValue(key, prev) Then
                    _index.Remove(key)
                    _totalBytes = Math.Max(0L, _totalBytes - Math.Max(0L, prev.SizeBytes))
                    DeleteQuietly(cachedPath)
                    MarkIndexDirtyLocked()
                End If
            End SyncLock
        End If

        If cancel.IsCancellationRequested Then Return ThumbnailResult.Cancel(key)

        Dim maxDecode = MaxDecodeFileBytes
        Dim decoded = DecodeNonLockingWithStatus(filePath, effectiveMaxEdge, cancel, maxDecode)
        If decoded.Status = ThumbnailStatus.Cancelled Then
            Return ThumbnailResult.Cancel(key)
        End If
        If decoded.Status <> ThumbnailStatus.Ok OrElse decoded.Image Is Nothing Then
            SyncLock _gate
                RecordNegativeLocked(key)
            End SyncLock
            Return ThumbnailResult.Fail(If(decoded.ErrorReason, "decode-failed"), key)
        End If

        Dim pngBytes = EncodePng(decoded.Image)
        If pngBytes IsNot Nothing AndAlso pngBytes.Length > 0 Then
            Dim fileName = key & CacheExtension
            Dim targetPath = Path.Combine(CacheFolder, fileName)
            SyncLock _gate
                EnsureIndexLoadedLocked()
                _negativeKeys.Remove(key)
                Dim cap = _maxCacheBytes
                If pngBytes.Length <= cap Then
                    Try
                        Dim prev As CacheEntry = Nothing
                        Dim prevBytes As Long = 0L
                        If _index.TryGetValue(key, prev) Then
                            prevBytes = Math.Max(0L, prev.SizeBytes)
                        End If
                        EvictLocked(Math.Max(0L, pngBytes.LongLength - prevBytes))
                        SettingsStore.WriteAtomic(targetPath, pngBytes)
                        Dim newEntry As New CacheEntry With {
                            .Key = key,
                            .FileName = fileName,
                            .SizeBytes = pngBytes.LongLength,
                            .LastAccessUtcTicks = NextAccessTicksLocked()
                        }
                        prev = Nothing
                        If _index.TryGetValue(key, prev) Then
                            _totalBytes = Math.Max(0L, _totalBytes - Math.Max(0L, prev.SizeBytes))
                        End If
                        _index(key) = newEntry
                        _totalBytes += newEntry.SizeBytes
                        MarkIndexDirtyLocked()
                    Catch ex As Exception
                        ' Cache persistence failure must not break returning the decoded thumbnail.
                        CommanderAppData.LogSaveFailure("ThumbnailCache", targetPath, ex)
                    End Try
                Else
                    If EvictLocked(0L) > 0L Then MarkIndexDirtyLocked()
                End If
            End SyncLock
        End If

        Return ThumbnailResult.Succeeded(decoded.Image, False, key)
    End Function

    ' Reads a source image into memory with FileShare.ReadWrite Or FileShare.Delete and closes the
    ' FileStream immediately before WPF decodes it. Never throws; returns Nothing on failure or cancel.
    Public Shared Function DecodeNonLocking(filePath As String, maxEdge As Integer, Optional cancel As CancellationToken = Nothing, Optional maxFileBytes As Long = DefaultMaxDecodeFileBytes) As BitmapSource
        Dim res = DecodeNonLockingWithStatus(filePath, maxEdge, cancel, maxFileBytes)
        Return If(res.Status = ThumbnailStatus.Ok, res.Image, Nothing)
    End Function

    Friend Shared Function DecodeNonLockingWithStatus(filePath As String, maxEdge As Integer, cancel As CancellationToken, maxFileBytes As Long) As ThumbnailResult
        If cancel.IsCancellationRequested Then Return ThumbnailResult.Cancel()
        If String.IsNullOrWhiteSpace(filePath) Then Return ThumbnailResult.Fail("empty-path")
        If maxFileBytes <= 0 Then Return ThumbnailResult.Fail("invalid-max-size")

        Dim bytes As Byte() = Nothing
        Dim readErr As String = Nothing
        Dim readCancelled = False

        Try
            Using fs As New FileStream(filePath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Dim length As Long = -1
                Try
                    length = fs.Length
                Catch
                End Try
                If length = 0 Then
                    Return ThumbnailResult.Fail("empty-file")
                End If
                If length > maxFileBytes Then
                    Return ThumbnailResult.Fail("file-too-large")
                End If

                Dim initialCap = If(length > 0 AndAlso length <= Integer.MaxValue, CInt(length), CopyBufferBytes)
                Using ms As New MemoryStream(initialCap)
                    Dim buffer(CopyBufferBytes - 1) As Byte
                    Dim totalRead As Long = 0
                    While True
                        If cancel.IsCancellationRequested Then
                            readCancelled = True
                            Exit While
                        End If
                        Dim read = fs.Read(buffer, 0, buffer.Length)
                        If read <= 0 Then Exit While
                        totalRead += read
                        If totalRead > maxFileBytes Then
                            Return ThumbnailResult.Fail("file-too-large")
                        End If
                        ms.Write(buffer, 0, read)
                    End While
                    If Not readCancelled Then
                        If totalRead = 0 Then
                            readErr = "empty-file"
                        Else
                            bytes = ms.ToArray()
                        End If
                    End If
                End Using
            End Using
        Catch ex As FileNotFoundException
            Return ThumbnailResult.Fail("missing")
        Catch ex As DirectoryNotFoundException
            Return ThumbnailResult.Fail("missing")
        Catch ex As Exception
            Return ThumbnailResult.Fail("read-failed:" & ex.GetType().Name)
        End Try

        ' FileStream is closed before decoding begins.
        If readCancelled OrElse cancel.IsCancellationRequested Then Return ThumbnailResult.Cancel()
        If readErr IsNot Nothing Then Return ThumbnailResult.Fail(readErr)
        If bytes Is Nothing OrElse bytes.Length = 0 Then Return ThumbnailResult.Fail("empty-file")

        Return DecodeFromMemoryBytes(bytes, maxEdge, cancel)
    End Function

    Private Shared Function ReadAndDecodeCached(cachedPath As String, cancel As CancellationToken, key As String) As ThumbnailResult
        If cancel.IsCancellationRequested Then Return ThumbnailResult.Cancel(key)
        Dim bytes As Byte() = Nothing
        Try
            Using fs As New FileStream(cachedPath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                If fs.Length <= 0 OrElse fs.Length > DefaultMaxDecodeFileBytes Then
                    Return ThumbnailResult.Fail("corrupt-cache-size", key)
                End If
                Using ms As New MemoryStream(CInt(fs.Length))
                    Dim buffer(CopyBufferBytes - 1) As Byte
                    While True
                        If cancel.IsCancellationRequested Then Return ThumbnailResult.Cancel(key)
                        Dim read = fs.Read(buffer, 0, buffer.Length)
                        If read <= 0 Then Exit While
                        ms.Write(buffer, 0, read)
                    End While
                    bytes = ms.ToArray()
                End Using
            End Using
        Catch ex As FileNotFoundException
            Return ThumbnailResult.Fail("cache-file-missing", key)
        Catch ex As DirectoryNotFoundException
            Return ThumbnailResult.Fail("cache-file-missing", key)
        Catch ex As Exception
            Return ThumbnailResult.Fail("cache-read-failed:" & ex.GetType().Name, key)
        End Try

        Dim res = DecodeFromMemoryBytes(bytes, 0, cancel)
        If res.Status = ThumbnailStatus.Cancelled Then Return ThumbnailResult.Cancel(key)
        If res.Status <> ThumbnailStatus.Ok OrElse res.Image Is Nothing Then
            Return ThumbnailResult.Fail(If(res.ErrorReason, "cache-decode-failed"), key)
        End If
        Return ThumbnailResult.Succeeded(res.Image, True, key)
    End Function

    Private Shared Function DecodeFromMemoryBytes(bytes As Byte(), maxEdge As Integer, cancel As CancellationToken) As ThumbnailResult
        If cancel.IsCancellationRequested Then Return ThumbnailResult.Cancel()
        Try
            Dim decodeWidth = 0
            Dim decodeHeight = 0
            Dim turn = Rotation.Rotate0
            Dim sourceWidth As Integer
            Dim sourceHeight As Integer

            Using probeStream As New MemoryStream(bytes, False)
                Dim decoder = BitmapDecoder.Create(
                    probeStream,
                    BitmapCreateOptions.DelayCreation Or BitmapCreateOptions.IgnoreColorProfile,
                    BitmapCacheOption.None)
                If decoder.Frames Is Nothing OrElse decoder.Frames.Count = 0 Then
                    Return ThumbnailResult.Fail("no-frames")
                End If
                Dim frame = decoder.Frames(0)
                Dim pw = frame.PixelWidth
                Dim ph = frame.PixelHeight
                If pw <= 0 OrElse ph <= 0 Then Return ThumbnailResult.Fail("invalid-dimensions")
                turn = TurnOf(frame)
                Dim onItsSide = turn = Rotation.Rotate90 OrElse turn = Rotation.Rotate270
                sourceWidth = If(onItsSide, ph, pw)
                sourceHeight = If(onItsSide, pw, ph)
                If maxEdge > 0 AndAlso (pw > maxEdge OrElse ph > maxEdge) Then
                    If pw >= ph Then
                        decodeWidth = maxEdge
                    Else
                        decodeHeight = maxEdge
                    End If
                End If
            End Using

            If cancel.IsCancellationRequested Then Return ThumbnailResult.Cancel()

            Dim bmp As New BitmapImage()
            Using ms As New MemoryStream(bytes, False)
                bmp.BeginInit()
                bmp.CacheOption = BitmapCacheOption.OnLoad
                bmp.CreateOptions = BitmapCreateOptions.IgnoreColorProfile
                If decodeWidth > 0 Then
                    bmp.DecodePixelWidth = decodeWidth
                ElseIf decodeHeight > 0 Then
                    bmp.DecodePixelHeight = decodeHeight
                End If
                bmp.Rotation = turn
                bmp.StreamSource = ms
                bmp.EndInit()
                bmp.Freeze()
            End Using

            If cancel.IsCancellationRequested Then Return ThumbnailResult.Cancel()
            Dim result = ThumbnailResult.Succeeded(bmp, False, Nothing)
            result.SourceWidth = sourceWidth
            result.SourceHeight = sourceHeight
            Return result
        Catch ex As Exception
            Return ThumbnailResult.Fail("decode-failed:" & ex.GetType().Name)
        End Try
    End Function

    ' How a camera or phone says the picture must be turned to stand upright (EXIF orientation 3, 6, 8).
    Private Shared Function TurnOf(frame As BitmapFrame) As Rotation
        Try
            Dim value = TryCast(frame.Metadata, BitmapMetadata)?.GetQuery("System.Photo.Orientation")
            If value Is Nothing Then Return Rotation.Rotate0
            Select Case Convert.ToInt32(value, CultureInfo.InvariantCulture)
                Case 3 : Return Rotation.Rotate180
                Case 6 : Return Rotation.Rotate90
                Case 8 : Return Rotation.Rotate270
            End Select
        Catch
            ' A format without this metadata, or a damaged block: shown as stored.
        End Try
        Return Rotation.Rotate0
    End Function

    Private Shared Function EncodePng(image As BitmapSource) As Byte()
        Try
            Dim encoder As New PngBitmapEncoder()
            encoder.Frames.Add(BitmapFrame.Create(image))
            Using ms As New MemoryStream()
                encoder.Save(ms)
                Return ms.ToArray()
            End Using
        Catch
            Return Nothing
        End Try
    End Function

    Private Shared Function IsCacheImageFileName(name As String) As Boolean
        Return name.Length = KeyLength + CacheExtension.Length AndAlso
               name.EndsWith(CacheExtension, StringComparison.OrdinalIgnoreCase) AndAlso
               name.Take(KeyLength).All(AddressOf Char.IsAsciiHexDigit)
    End Function

    Private Sub EnsureIndexLoadedLocked()
        If _indexLoaded Then Return
        _indexLoaded = True
        _index.Clear()
        _totalBytes = 0
        _indexDirty = False
        _lastAccessTicks = 0
        Dim indexPath = Path.Combine(CacheFolder, IndexFileName)
        If File.Exists(indexPath) Then
            Try
                Dim json = File.ReadAllText(indexPath, Encoding.UTF8)
                Dim doc = JsonSerializer.Deserialize(Of IndexDocument)(json)
                If doc IsNot Nothing AndAlso doc.Entries IsNot Nothing Then
                    For Each entry In doc.Entries
                        If entry Is Nothing OrElse String.IsNullOrWhiteSpace(entry.Key) OrElse String.IsNullOrWhiteSpace(entry.FileName) Then Continue For
                        If entry.SizeBytes < 0 Then Continue For
                        If entry.FileName.Contains(Path.DirectorySeparatorChar) OrElse entry.FileName.Contains(Path.AltDirectorySeparatorChar) Then Continue For
                        Dim prev As CacheEntry = Nothing
                        If _index.TryGetValue(entry.Key, prev) Then
                            _totalBytes = Math.Max(0L, _totalBytes - Math.Max(0L, prev.SizeBytes))
                        End If
                        _index(entry.Key) = entry
                        _totalBytes += entry.SizeBytes
                        If entry.LastAccessUtcTicks > _lastAccessTicks Then
                            _lastAccessTicks = entry.LastAccessUtcTicks
                        End If
                    Next
                End If
            Catch
                ' Corrupted index recovers cleanly as empty.
                _index.Clear()
                _totalBytes = 0
                _lastAccessTicks = 0
            End Try
        End If
        If Not _sessionReconciled Then
            ReconcileDiskOnceLocked()
        End If
    End Sub

    Private Sub ReconcileDiskOnceLocked()
        _sessionReconciled = True
        Dim reconciledDirty = False
        If Not Directory.Exists(CacheFolder) Then
            If _index.Count > 0 Then
                _index.Clear()
                _totalBytes = 0
                MarkIndexDirtyLocked()
            End If
            Return
        End If

        Dim diskKeys As New HashSet(Of String)(StringComparer.Ordinal)
        Dim enumeratedOk = False
        Try
            Dim dirInfo As New DirectoryInfo(CacheFolder)
            For Each fi In dirInfo.EnumerateFiles()
                Dim name = fi.Name
                If Not IsOwnFileName(name) Then Continue For
                If String.Equals(name, IndexFileName, StringComparison.OrdinalIgnoreCase) Then Continue For
                If IsCacheImageFileName(name) Then
                    Dim key = name.Substring(0, KeyLength).ToLowerInvariant()
                    Dim len As Long = 0
                    Dim mtimeTicks As Long = 0
                    Try
                        len = fi.Length
                        mtimeTicks = fi.LastWriteTimeUtc.Ticks
                    Catch
                        Continue For
                    End Try
                    If len <= 0L OrElse len > DefaultMaxDecodeFileBytes Then
                        DeleteQuietly(fi.FullName)
                    Else
                        diskKeys.Add(key)
                        If Not _index.ContainsKey(key) Then
                            _index(key) = New CacheEntry With {
                                .Key = key,
                                .FileName = name,
                                .SizeBytes = len,
                                .LastAccessUtcTicks = mtimeTicks
                            }
                            _totalBytes += len
                            If mtimeTicks > _lastAccessTicks Then _lastAccessTicks = mtimeTicks
                            reconciledDirty = True
                        End If
                    End If
                Else
                    DeleteQuietly(fi.FullName)
                End If
            Next
            enumeratedOk = True
        Catch
            ' Leave existing index intact on transient directory enumeration failures.
        End Try

        If Not enumeratedOk Then Return

        Dim toRemove As List(Of String) = Nothing
        For Each kvp In _index
            If Not diskKeys.Contains(kvp.Key) Then
                If toRemove Is Nothing Then toRemove = New List(Of String)()
                toRemove.Add(kvp.Key)
            End If
        Next
        If toRemove IsNot Nothing Then
            For Each k In toRemove
                Dim removed = _index(k)
                _index.Remove(k)
                _totalBytes = Math.Max(0L, _totalBytes - Math.Max(0L, removed.SizeBytes))
            Next
            reconciledDirty = True
        End If

        _totalBytes = Math.Max(0L, _totalBytes)
        If _totalBytes > _maxCacheBytes Then
            If EvictLocked(0L) > 0L Then reconciledDirty = True
        End If
        If reconciledDirty Then MarkIndexDirtyLocked()
    End Sub

    Private Sub MarkIndexDirtyLocked()
        _indexDirty = True
        If _disposed Then Return
        Try
            If _saveTimer Is Nothing Then
                _saveTimer = New Timer(AddressOf OnSaveTimer, Nothing, _indexSaveDelayMs, Timeout.Infinite)
            Else
                _saveTimer.Change(_indexSaveDelayMs, Timeout.Infinite)
            End If
        Catch ex As ObjectDisposedException
        End Try
    End Sub

    Private Sub CancelSaveTimerLocked()
        If _saveTimer Is Nothing Then Return
        Try
            _saveTimer.Change(Timeout.Infinite, Timeout.Infinite)
        Catch ex As ObjectDisposedException
        End Try
    End Sub

    Private Sub OnSaveTimer(state As Object)
        FlushIndex()
    End Sub

    Public Sub FlushIndex()
        SyncLock _gate
            CancelSaveTimerLocked()
            If Not _indexDirty Then Return
            If Not Directory.Exists(CacheFolder) Then
                _indexDirty = False
                Return
            End If
            SaveIndexLocked()
            _indexDirty = False
        End SyncLock
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        SyncLock _gate
            If _disposed Then Return
            _disposed = True
            If _saveTimer IsNot Nothing Then
                Try
                    _saveTimer.Dispose()
                Catch
                End Try
                _saveTimer = Nothing
            End If
            If _indexDirty AndAlso Directory.Exists(CacheFolder) Then
                SaveIndexLocked()
            End If
            _indexDirty = False
        End SyncLock
    End Sub

    Private Sub SaveIndexLocked()
        Try
            Dim doc As New IndexDocument With {
                .Version = IndexVersion,
                .Entries = _index.Values.OrderBy(Function(e) e.LastAccessUtcTicks).ThenBy(Function(e) e.Key, StringComparer.Ordinal).ToList()
            }
            Dim bytes = Encoding.UTF8.GetBytes(JsonSerializer.Serialize(doc))
            SettingsStore.WriteAtomic(Path.Combine(CacheFolder, IndexFileName), bytes)
            Interlocked.Increment(_indexWriteCount)
        Catch ex As Exception
            CommanderAppData.LogSaveFailure("ThumbnailCache.Index", Path.Combine(CacheFolder, IndexFileName), ex)
        End Try
    End Sub

    Private Function EvictLocked(bytesToMakeRoomFor As Long) As Long
        Dim target = Math.Max(0L, _maxCacheBytes - Math.Max(0L, bytesToMakeRoomFor))
        If _totalBytes <= target Then Return 0L

        Dim freed As Long = 0
        Dim ordered = _index.Values.OrderBy(Function(e) e.LastAccessUtcTicks).ThenBy(Function(e) e.Key, StringComparer.Ordinal).ToList()
        For Each entry In ordered
            If _totalBytes <= target Then Exit For
            _index.Remove(entry.Key)
            Dim pathOnDisk = Path.Combine(CacheFolder, entry.FileName)
            DeleteQuietly(pathOnDisk)
            Dim sz = Math.Max(0L, entry.SizeBytes)
            _totalBytes = Math.Max(0L, _totalBytes - sz)
            freed += sz
        Next
        Return freed
    End Function

    Private Function NextAccessTicksLocked() As Long
        Dim nowTicks = DateTime.UtcNow.Ticks
        _lastAccessTicks = If(nowTicks > _lastAccessTicks, nowTicks, _lastAccessTicks + 1L)
        Return _lastAccessTicks
    End Function

    Private Sub RecordNegativeLocked(key As String)
        If _negativeKeys.Contains(key) Then Return
        _negativeKeys.Add(key)
        _negativeOrder.Enqueue(key)
        While _negativeOrder.Count > DefaultMaxNegativeEntries
            Dim old = _negativeOrder.Dequeue()
            _negativeKeys.Remove(old)
        End While
    End Sub

    Private Shared Sub DeleteQuietly(filePath As String)
        Try
            If File.Exists(filePath) Then File.Delete(filePath)
        Catch
        End Try
    End Sub

    Private NotInheritable Class IndexDocument
        Public Property Version As Integer
        Public Property Entries As List(Of CacheEntry)
    End Class

    Private NotInheritable Class CacheEntry
        Public Property Key As String
        Public Property FileName As String
        Public Property SizeBytes As Long
        Public Property LastAccessUtcTicks As Long
    End Class

End Class
