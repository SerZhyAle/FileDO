Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.Concurrent
Imports System.Globalization
Imports System.IO
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Media.Imaging

' Helpers for the thumbnail panel view mode (FILEDO-0712, phase P04 of FILEDO-0384):
'   - Picture classification via FileColorRules (MEDIA-CLASSIFICATION 0.14).
'   - Optional photo-folder auto-switch rule.
'   - Tile grid layout geometry and configurable caption lines.
'   - Non-blocking progressive background ThumbnailLoader backed by ThumbnailCache (FILEDO-0709).
Public NotInheritable Class ThumbnailTileMetrics
    Public Const GapDip As Double = 6.0
    Public Const TilePaddingDip As Double = 6.0
    Public Const CaptionGapDip As Double = 4.0

    Public ReadOnly Property TileSize As Double
    Public ReadOnly Property CaptionLines As Integer
    Public ReadOnly Property LineHeight As Double
    Public ReadOnly Property TileWidth As Double
    Public ReadOnly Property TileHeight As Double
    Public ReadOnly Property ImageEdgePixels As Integer

    Public Sub New(tileSize As Integer, captionLines As Integer, lineHeight As Double, pixelsPerDip As Double)
        Dim clampedTile = Math.Max(PanelOptions.MinThumbnailTileSize, Math.Min(PanelOptions.MaxThumbnailTileSize, tileSize))
        Dim clampedLines = Math.Max(PanelOptions.MinThumbnailCaptionLines, Math.Min(PanelOptions.MaxThumbnailCaptionLines, captionLines))
        Dim ppd = If(pixelsPerDip > 0 AndAlso Not Double.IsNaN(pixelsPerDip), pixelsPerDip, 1.0)
        Me.TileSize = clampedTile
        Me.CaptionLines = clampedLines
        Me.LineHeight = Math.Max(1.0, Math.Ceiling(Math.Max(1.0, lineHeight) * ppd) / ppd)
        Me.TileWidth = Math.Ceiling((clampedTile + 2 * TilePaddingDip) * ppd) / ppd
        Dim captionHeight = If(clampedLines > 0, CaptionGapDip + clampedLines * Me.LineHeight, 0.0)
        Me.TileHeight = Math.Ceiling((TilePaddingDip + clampedTile + captionHeight + TilePaddingDip) * ppd) / ppd
        Me.ImageEdgePixels = Math.Max(PanelOptions.MinThumbnailTileSize, CInt(Math.Ceiling(clampedTile * ppd)))
    End Sub

    Public Function ColumnsFor(width As Double) As Integer
        If width <= 0 Then Return 1
        Return Math.Max(1, CInt(Math.Floor(Math.Max(1.0, width - GapDip) / (TileWidth + GapDip))))
    End Function

    Public Function VisibleRowsFor(height As Double) As Integer
        If height <= 0 Then Return 1
        Return Math.Max(1, CInt(Math.Floor(Math.Max(1.0, height - GapDip) / (TileHeight + GapDip))))
    End Function

    Public Function TileRect(index As Integer, top As Integer, width As Double, ppd As Double) As Rect
        Dim cols = ColumnsFor(width)
        Dim offset = index - top
        Dim row As Integer
        Dim col As Integer
        If offset >= 0 Then
            row = offset \ cols
            col = offset Mod cols
        Else
            row = CInt(Math.Floor(offset / CDbl(cols)))
            col = offset - row * cols
        End If
        Dim x = GapDip + col * (TileWidth + GapDip)
        Dim y = GapDip + row * (TileHeight + GapDip)
        Dim p = If(ppd > 0, ppd, 1.0)
        Return New Rect(Math.Round(x * p) / p, Math.Round(y * p) / p, TileWidth, TileHeight)
    End Function

    Public Function IndexAt(point As Point, top As Integer, width As Double, height As Double, itemCount As Integer) As Integer
        If point.X < GapDip OrElse point.Y < GapDip OrElse point.X > width OrElse point.Y > height OrElse itemCount <= 0 Then Return -1
        Dim stepX = TileWidth + GapDip
        Dim stepY = TileHeight + GapDip
        Dim col = CInt(Math.Floor((point.X - GapDip) / stepX))
        Dim row = CInt(Math.Floor((point.Y - GapDip) / stepY))
        Dim cols = ColumnsFor(width)
        If col < 0 OrElse col >= cols OrElse row < 0 Then Return -1
        ' Reject clicks inside the gap between tiles.
        Dim localX = (point.X - GapDip) - col * stepX
        Dim localY = (point.Y - GapDip) - row * stepY
        If localX > TileWidth OrElse localY > TileHeight Then Return -1
        Dim index = top + row * cols + col
        Return If(index >= 0 AndAlso index < itemCount, index, -1)
    End Function
End Class

Public Module ThumbnailPanelView

    ' Reuses MEDIA-CLASSIFICATION 0.14 table via FileColorRules.CategoryOf.
    Public Function IsPictureItem(item As PanelItem) As Boolean
        If item Is Nothing OrElse item.IsParent OrElse item.IsFolder Then Return False
        Dim category = FileColorRules.CategoryOf(item.Name)
        Return category.HasValue AndAlso category.Value = MediaCategory.Image
    End Function

    ' True when auto-switch is enabled, at least one real file is present, and the share of
    ' picture files meets or exceeds thresholdPercent (1..100). Folders and ".." are excluded.
    Public Function ShouldAutoSwitch(items As IEnumerable(Of PanelItem), enabled As Boolean, thresholdPercent As Integer) As Boolean
        If Not enabled OrElse items Is Nothing Then Return False
        Dim clamped = Math.Max(1, Math.Min(100, thresholdPercent))
        Dim totalFiles As Long = 0
        Dim pictureFiles As Long = 0
        For Each item In items
            If item Is Nothing OrElse item.IsParent OrElse item.IsFolder Then Continue For
            totalFiles += 1
            If IsPictureItem(item) Then pictureFiles += 1
        Next
        If totalFiles = 0 Then Return False
        Return pictureFiles * 100L >= totalFiles * CLng(clamped)
    End Function

    ' Builds 0..3 caption lines shown under a thumbnail tile.
    Public Function CaptionLinesFor(item As PanelItem, lineCount As Integer, sizeText As String, dateText As String) As List(Of String)
        Dim lines As New List(Of String)()
        If item Is Nothing OrElse lineCount <= 0 Then Return lines
        Dim clamped = Math.Min(PanelOptions.MaxThumbnailCaptionLines, lineCount)
        lines.Add(If(item.IsParent, "..", item.DisplayLabel))
        If clamped >= 2 Then
            lines.Add(If(sizeText, ""))
        End If
        If clamped >= 3 Then
            lines.Add(If(dateText, ""))
        End If
        Return lines
    End Function

    ' Resolves the on-disk path for an item inside folder (handles working-list items with FullPath).
    Public Function ResolveItemPath(folder As String, item As PanelItem) As String
        If item Is Nothing OrElse item.IsParent Then Return Nothing
        If Not String.IsNullOrEmpty(item.FullPath) Then Return item.FullPath
        If String.IsNullOrEmpty(folder) OrElse String.IsNullOrEmpty(item.Name) Then Return Nothing
        Try
            Return Path.Combine(folder, item.Name)
        Catch
            Return Nothing
        End Try
    End Function
End Module

' Progressive background thumbnail loader backed by ThumbnailCache.
' Calls to Request() never block the UI thread: they return a cached BitmapSource immediately when
' present in memory, or enqueue a background decode and return Nothing. When each thumbnail arrives,
' ThumbnailReady fires so the view can repaint progressively.
Public NotInheritable Class ThumbnailLoader
    Implements IDisposable

    Private Const MaxMemoryEntries As Integer = 512

    Public Shared Function DefaultWorkerCount() As Integer
        Return Math.Max(2, Math.Min(8, Environment.ProcessorCount \ 2))
    End Function

    Private Structure LoadRequest
        Public ReadOnly RequestId As Long
        Public ReadOnly CacheKey As String
        Public ReadOnly FullPath As String
        Public ReadOnly MaxEdge As Integer
        Public ReadOnly Generation As Integer
        Public ReadOnly Token As CancellationToken

        Public Sub New(requestId As Long, cacheKey As String, fullPath As String, maxEdge As Integer, generation As Integer, token As CancellationToken)
            Me.RequestId = requestId
            Me.CacheKey = cacheKey
            Me.FullPath = fullPath
            Me.MaxEdge = maxEdge
            Me.Generation = generation
            Me.Token = token
        End Sub
    End Structure

    Private NotInheritable Class ActiveWork
        Public ReadOnly RequestId As Long
        Public ReadOnly CacheKey As String
        Public ReadOnly Cts As CancellationTokenSource
        Public Superseded As Boolean

        Public Sub New(requestId As Long, cacheKey As String, cts As CancellationTokenSource)
            Me.RequestId = requestId
            Me.CacheKey = cacheKey
            Me.Cts = cts
        End Sub
    End Class

    Private _cache As ThumbnailCache
    Private ReadOnly _maxWorkers As Integer
    Private ReadOnly _gate As New Object()
    Private ReadOnly _memory As New Dictionary(Of String, BitmapSource)(StringComparer.Ordinal)
    Private ReadOnly _memoryOrder As New Queue(Of String)()
    Private ReadOnly _failed As New HashSet(Of String)(StringComparer.Ordinal)
    Private ReadOnly _pending As New LinkedList(Of LoadRequest)()
    Private ReadOnly _pendingMap As New Dictionary(Of String, LinkedListNode(Of LoadRequest))(StringComparer.Ordinal)
    Private ReadOnly _activeMap As New Dictionary(Of Long, ActiveWork)()
    Private ReadOnly _activeKeys As New HashSet(Of String)(StringComparer.Ordinal)
    Private _visibleKeys As HashSet(Of String)
    Private _hasVisibleWindow As Boolean
    Private _nextRequestId As Long

    Private _cts As New CancellationTokenSource()
    Private _generation As Integer
    Private _activeWorkers As Integer
    Private _disposed As Boolean

    Private _completedCount As Integer
    Private _cacheHitCount As Integer
    Private _cancelledCount As Integer
    Private _droppedCount As Integer
    Private _failedCount As Integer

    Public Event ThumbnailReady(fullPath As String, fromCache As Boolean)

    ' Pictures already in memory stay; the next ones are read from and kept in the new cache.
    Friend Sub UseCache(cache As ThumbnailCache)
        Volatile.Write(_cache, cache)
    End Sub

    Public ReadOnly Property Cache As ThumbnailCache
        Get
            Return _cache
        End Get
    End Property

    Public ReadOnly Property MaxWorkerCount As Integer
        Get
            Return _maxWorkers
        End Get
    End Property

    Public ReadOnly Property CompletedCount As Integer
        Get
            Return Volatile.Read(_completedCount)
        End Get
    End Property

    Public ReadOnly Property CacheHitCount As Integer
        Get
            Return Volatile.Read(_cacheHitCount)
        End Get
    End Property

    Public ReadOnly Property CancelledCount As Integer
        Get
            Return Volatile.Read(_cancelledCount)
        End Get
    End Property

    Public ReadOnly Property DroppedCount As Integer
        Get
            Return Volatile.Read(_droppedCount)
        End Get
    End Property

    Public ReadOnly Property FailedCount As Integer
        Get
            Return Volatile.Read(_failedCount)
        End Get
    End Property

    Public ReadOnly Property InFlightCount As Integer
        Get
            SyncLock _gate
                Return _pendingMap.Count + _activeKeys.Count
            End SyncLock
        End Get
    End Property

    Public ReadOnly Property MemoryEntryCount As Integer
        Get
            SyncLock _gate
                Return _memory.Count
            End SyncLock
        End Get
    End Property

    Public Sub New(cache As ThumbnailCache, Optional maxWorkers As Integer = 0)
        If cache Is Nothing Then Throw New ArgumentNullException(NameOf(cache))
        _cache = cache
        _maxWorkers = If(maxWorkers > 0, Math.Max(1, Math.Min(16, maxWorkers)), DefaultWorkerCount())
    End Sub

    ' Cancels all pending background work from the previous folder/view and advances the generation.
    Public Sub BeginFolder(folder As String)
        CancelPending()
    End Sub

    ' Cancels all pending background thumbnail decodes without clearing cached images.
    Public Sub CancelPending()
        Dim oldCts As CancellationTokenSource = Nothing
        Dim toCancel As New List(Of CancellationTokenSource)()
        SyncLock _gate
            If _disposed Then Return
            _generation += 1
            oldCts = _cts
            _cts = New CancellationTokenSource()
            _pending.Clear()
            _pendingMap.Clear()
            _activeKeys.Clear()
            _hasVisibleWindow = False
            _visibleKeys = Nothing
            For Each work In _activeMap.Values
                work.Superseded = True
                toCancel.Add(work.Cts)
            Next
        End SyncLock
        For Each cts In toCancel
            Try
                cts.Cancel()
            Catch
            End Try
        Next
        If oldCts IsNot Nothing Then
            Try
                oldCts.Cancel()
            Catch
            End Try
            Try
                oldCts.Dispose()
            Catch
            End Try
        End If
    End Sub

    ' Clears the in-memory image map and failure cache (does not clear the disk ThumbnailCache).
    Public Sub ClearMemory()
        SyncLock _gate
            _memory.Clear()
            _memoryOrder.Clear()
            _failed.Clear()
        End SyncLock
    End Sub

    ' Replaces the visible thumbnail viewport: drops queued and cancels active requests no longer
    ' visible, and places currently visible uncached items at the front of the queue in screen order.
    Public Sub SetVisible(folder As String, items As IEnumerable(Of PanelItem), maxEdge As Integer)
        Dim edge = Math.Max(PanelOptions.MinThumbnailTileSize, maxEdge)
        Dim visibleSet As New HashSet(Of String)(StringComparer.Ordinal)
        Dim ordered As New List(Of KeyValuePair(Of String, String))()
        If items IsNot Nothing Then
            For Each item In items
                If Not ThumbnailPanelView.IsPictureItem(item) Then Continue For
                Dim fullPath = ThumbnailPanelView.ResolveItemPath(folder, item)
                If String.IsNullOrEmpty(fullPath) Then Continue For
                Dim key = ThumbnailCache.ComputeKey(fullPath, item.Size, item.Modified.ToUniversalTime().Ticks, edge)
                If visibleSet.Add(key) Then
                    ordered.Add(New KeyValuePair(Of String, String)(key, fullPath))
                End If
            Next
        End If

        Dim toCancel As New List(Of CancellationTokenSource)()
        Dim shouldStart = False
        SyncLock _gate
            If _disposed Then Return
            _visibleKeys = visibleSet
            _hasVisibleWindow = True

            Dim node = _pending.First
            While node IsNot Nothing
                Dim nextNode = node.Next
                If Not visibleSet.Contains(node.Value.CacheKey) Then
                    _pendingMap.Remove(node.Value.CacheKey)
                    _pending.Remove(node)
                    Interlocked.Increment(_droppedCount)
                    Interlocked.Increment(_cancelledCount)
                End If
                node = nextNode
            End While

            For Each work In _activeMap.Values
                If Not work.Superseded AndAlso Not visibleSet.Contains(work.CacheKey) Then
                    work.Superseded = True
                    _activeKeys.Remove(work.CacheKey)
                    toCancel.Add(work.Cts)
                End If
            Next

            For i = ordered.Count - 1 To 0 Step -1
                Dim kvp = ordered(i)
                Dim key = kvp.Key
                If _memory.ContainsKey(key) OrElse _failed.Contains(key) OrElse _pendingMap.ContainsKey(key) OrElse _activeKeys.Contains(key) Then
                    Continue For
                End If
                _nextRequestId += 1
                Dim req As New LoadRequest(_nextRequestId, key, kvp.Value, edge, _generation, _cts.Token)
                _pending.AddFirst(req)
                _pendingMap(key) = _pending.First
            Next

            shouldStart = _pending.Count > 0
        End SyncLock

        For Each cts In toCancel
            Try
                cts.Cancel()
            Catch
            End Try
        Next
        If shouldStart Then EnsureWorkers()
    End Sub

    ' Non-blocking lookup: returns the BitmapSource immediately when already decoded in memory,
    ' otherwise queues a background decode via ThumbnailCache and returns Nothing.
    Public Function Request(folder As String, item As PanelItem, maxEdge As Integer) As BitmapSource
        If Not ThumbnailPanelView.IsPictureItem(item) Then Return Nothing
        Dim fullPath = ThumbnailPanelView.ResolveItemPath(folder, item)
        If String.IsNullOrEmpty(fullPath) Then Return Nothing
        Dim edge = Math.Max(PanelOptions.MinThumbnailTileSize, maxEdge)
        Dim key = ThumbnailCache.ComputeKey(fullPath, item.Size, item.Modified.ToUniversalTime().Ticks, edge)
        Return RequestKeyed(key, fullPath, edge)
    End Function

    Private Function RequestKeyed(key As String, fullPath As String, maxEdge As Integer) As BitmapSource
        SyncLock _gate
            If _disposed Then Return Nothing
            Dim existing As BitmapSource = Nothing
            If _memory.TryGetValue(key, existing) Then Return existing
            If _failed.Contains(key) Then Return Nothing
            If _pendingMap.ContainsKey(key) OrElse _activeKeys.Contains(key) Then Return Nothing
            If _hasVisibleWindow AndAlso _visibleKeys IsNot Nothing AndAlso Not _visibleKeys.Contains(key) Then Return Nothing
            _nextRequestId += 1
            Dim req As New LoadRequest(_nextRequestId, key, fullPath, maxEdge, _generation, _cts.Token)
            _pending.AddFirst(req)
            _pendingMap(key) = _pending.First
        End SyncLock
        EnsureWorkers()
        Return Nothing
    End Function

    Private Sub EnsureWorkers()
        While True
            Dim current = Volatile.Read(_activeWorkers)
            If current >= _maxWorkers Then Return
            Dim target As Integer
            SyncLock _gate
                If _disposed Then Return
                target = Math.Min(_maxWorkers, _pending.Count + _activeMap.Count)
            End SyncLock
            If current >= target Then Return
            If Interlocked.CompareExchange(_activeWorkers, current + 1, current) = current Then
                Task.Run(AddressOf WorkerLoop)
            End If
        End While
    End Sub

    Private Sub WorkerLoop()
        Try
            While True
                Dim req As LoadRequest = Nothing
                Dim work As ActiveWork = Nothing
                Dim reqCts As CancellationTokenSource = Nothing
                Dim hasWork = False

                SyncLock _gate
                    While _pending.Count > 0
                        Dim first = _pending.First
                        _pending.RemoveFirst()
                        _pendingMap.Remove(first.Value.CacheKey)
                        Dim candidate = first.Value
                        If _disposed OrElse candidate.Generation <> _generation OrElse candidate.Token.IsCancellationRequested Then
                            Interlocked.Increment(_cancelledCount)
                            Continue While
                        End If
                        If _hasVisibleWindow AndAlso _visibleKeys IsNot Nothing AndAlso Not _visibleKeys.Contains(candidate.CacheKey) Then
                            Interlocked.Increment(_droppedCount)
                            Interlocked.Increment(_cancelledCount)
                            Continue While
                        End If
                        req = candidate
                        reqCts = CancellationTokenSource.CreateLinkedTokenSource(_cts.Token)
                        work = New ActiveWork(req.RequestId, req.CacheKey, reqCts)
                        _activeMap(req.RequestId) = work
                        _activeKeys.Add(req.CacheKey)
                        hasWork = True
                        Exit While
                    End While
                End SyncLock

                If Not hasWork Then Exit While

                Dim result As ThumbnailResult
                Try
                    result = _cache.GetThumbnail(req.FullPath, req.MaxEdge, reqCts.Token)
                Catch ex As Exception
                    result = ThumbnailResult.Fail("loader-exception:" & ex.GetType().Name, req.CacheKey)
                End Try

                Dim notify = False
                Dim fromCache = False
                SyncLock _gate
                    _activeMap.Remove(req.RequestId)
                    If Not work.Superseded Then _activeKeys.Remove(req.CacheKey)
                    Dim isCurrent = Not _disposed AndAlso req.Generation = _generation AndAlso Not req.Token.IsCancellationRequested
                    If result.Status = ThumbnailStatus.Ok AndAlso result.Image IsNot Nothing Then
                        If result.FromCache Then Interlocked.Increment(_cacheHitCount)
                        Interlocked.Increment(_completedCount)
                        If isCurrent Then
                            StoreMemoryLocked(req.CacheKey, result.Image)
                            notify = Not work.Superseded AndAlso (Not _hasVisibleWindow OrElse _visibleKeys Is Nothing OrElse _visibleKeys.Contains(req.CacheKey))
                            fromCache = result.FromCache
                        End If
                    ElseIf result.Status = ThumbnailStatus.Cancelled Then
                        Interlocked.Increment(_cancelledCount)
                    Else
                        Interlocked.Increment(_failedCount)
                        If isCurrent AndAlso Not work.Superseded Then _failed.Add(req.CacheKey)
                    End If
                End SyncLock

                Try
                    reqCts.Dispose()
                Catch
                End Try

                If notify Then
                    RaiseEvent ThumbnailReady(req.FullPath, fromCache)
                End If
            End While
        Finally
            Interlocked.Decrement(_activeWorkers)
            Dim restart = False
            SyncLock _gate
                restart = Not _disposed AndAlso _pending.Count > 0
            End SyncLock
            If restart Then EnsureWorkers()
        End Try
    End Sub

    Private Sub StoreMemoryLocked(key As String, image As BitmapSource)
        If _memory.ContainsKey(key) Then
            _memory(key) = image
            Return
        End If
        While _memory.Count >= MaxMemoryEntries AndAlso _memoryOrder.Count > 0
            Dim oldest = _memoryOrder.Dequeue()
            _memory.Remove(oldest)
        End While
        _memory(key) = image
        _memoryOrder.Enqueue(key)
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        Dim oldCts As CancellationTokenSource = Nothing
        Dim toCancel As New List(Of CancellationTokenSource)()
        SyncLock _gate
            If _disposed Then Return
            _disposed = True
            _generation += 1
            oldCts = _cts
            _cts = Nothing
            _pending.Clear()
            _pendingMap.Clear()
            _activeKeys.Clear()
            _hasVisibleWindow = False
            _visibleKeys = Nothing
            For Each work In _activeMap.Values
                work.Superseded = True
                toCancel.Add(work.Cts)
            Next
            _memory.Clear()
            _memoryOrder.Clear()
            _failed.Clear()
        End SyncLock
        For Each cts In toCancel
            Try
                cts.Cancel()
            Catch
            End Try
        Next
        If oldCts IsNot Nothing Then
            Try
                oldCts.Cancel()
            Catch
            End Try
            Try
                oldCts.Dispose()
            Catch
            End Try
        End If
    End Sub
End Class
