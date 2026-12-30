Option Strict On
Option Explicit On
Option Infer On

Imports System.Buffers.Binary
Imports System.Collections.Concurrent
Imports System.Globalization
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Threading

' Storage media classification for async column-fill worker sizing (FILEDO-2043).
Public Enum ColumnDriveMediaKind
    Unknown = 0
    LocalSsd = 1
    LocalHdd = 2
    Network = 3
    Removable = 4
    Virtual = 5
End Enum

' Zero-access Win32 storage media detector cached per volume root (no admin rights required).
Friend Module ColumnDriveMediaDetector

    Private Const DRIVE_REMOVABLE As UInteger = 2UI
    Private Const DRIVE_FIXED As UInteger = 3UI
    Private Const DRIVE_REMOTE As UInteger = 4UI
    Private Const DRIVE_CDROM As UInteger = 5UI
    Private Const FILE_SHARE_READ As UInteger = 1UI
    Private Const FILE_SHARE_WRITE As UInteger = 2UI
    Private Const FILE_SHARE_DELETE As UInteger = 4UI
    Private Const OPEN_EXISTING As UInteger = 3UI
    Private Const IOCTL_STORAGE_GET_DEVICE_NUMBER As UInteger = &H2D1080UI
    Private Const IOCTL_STORAGE_QUERY_PROPERTY As UInteger = &H2D1400UI
    Private Const StorageDeviceProperty As UInteger = 0UI
    Private Const StorageDeviceSeekPenaltyProperty As UInteger = 7UI
    Private Const BusTypeUsb As UInteger = 7UI
    Private Const BusTypeSd As UInteger = 12UI
    Private Const BusTypeMmc As UInteger = 13UI
    Private Const BusTypeNvme As UInteger = 17UI
    Private Const BusTypeScm As UInteger = 18UI
    Private Const MaxCachedVolumes As Integer = 128

    Private ReadOnly INVALID_HANDLE_VALUE As New IntPtr(-1)
    Private ReadOnly _volumeCache As New ConcurrentDictionary(Of String, ColumnDriveMediaKind)(StringComparer.OrdinalIgnoreCase)

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Function GetVolumePathNameW(lpszFileName As String, lpszVolumePathName As StringBuilder,
                                        cchBufferLength As UInteger) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Function GetVolumeNameForVolumeMountPointW(lpszVolumeMountPoint As String, lpszVolumeName As StringBuilder,
                                                       cchBufferLength As UInteger) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode)>
    Private Function GetDriveTypeW(lpRootPathName As String) As UInteger
    End Function

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Function CreateFileW(lpFileName As String, dwDesiredAccess As UInteger, dwShareMode As UInteger,
                                 lpSecurityAttributes As IntPtr, dwCreationDisposition As UInteger,
                                 dwFlagsAndAttributes As UInteger, hTemplateFile As IntPtr) As IntPtr
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Function DeviceIoControl(hDevice As IntPtr, dwIoControlCode As UInteger,
                                     lpInBuffer As Byte(), nInBufferSize As UInteger,
                                     lpOutBuffer As Byte(), nOutBufferSize As UInteger,
                                     ByRef lpBytesReturned As UInteger, lpOverlapped As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Function CloseHandle(hObject As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    ' Settled worker-count policy: 4 concurrent readers on a local SSD, 1 everywhere else.
    Public Function WorkerCountFor(kind As ColumnDriveMediaKind) As Integer
        Return If(kind = ColumnDriveMediaKind.LocalSsd, 4, 1)
    End Function

    Public Function Detect(path As String) As ColumnDriveMediaKind
        If String.IsNullOrWhiteSpace(path) Then Return ColumnDriveMediaKind.Unknown
        Dim trimmed = path.Trim()
        If QuickViewContent.IsVirtualPath(trimmed) Then Return ColumnDriveMediaKind.Virtual
        If trimmed.StartsWith("\\?\UNC\", StringComparison.OrdinalIgnoreCase) Then Return ColumnDriveMediaKind.Network
        If (trimmed.StartsWith("\\", StringComparison.Ordinal) OrElse trimmed.StartsWith("//", StringComparison.Ordinal)) AndAlso
           Not trimmed.StartsWith("\\?\", StringComparison.Ordinal) AndAlso
           Not trimmed.StartsWith("\\.\", StringComparison.Ordinal) Then
            Return ColumnDriveMediaKind.Network
        End If

        Dim clean = If(trimmed.StartsWith("\\?\", StringComparison.Ordinal), trimmed.Substring(4), trimmed)
        Dim volRoot = ResolveVolumeRoot(clean)
        If String.IsNullOrEmpty(volRoot) Then Return ColumnDriveMediaKind.Unknown
        If volRoot.StartsWith("\\", StringComparison.Ordinal) AndAlso Not volRoot.StartsWith("\\?\", StringComparison.Ordinal) Then
            Return ColumnDriveMediaKind.Network
        End If

        Dim cached As ColumnDriveMediaKind
        If _volumeCache.TryGetValue(volRoot, cached) Then Return cached

        Dim detected = ProbeVolume(volRoot)
        If _volumeCache.Count < MaxCachedVolumes Then
            _volumeCache.TryAdd(volRoot, detected)
        End If
        Return detected
    End Function

    Private Function ResolveVolumeRoot(path As String) As String
        If String.IsNullOrWhiteSpace(path) Then Return ""
        Try
            Dim buf As New StringBuilder(1024)
            If GetVolumePathNameW(path, buf, CUInt(buf.Capacity)) Then
                Dim root = buf.ToString().Trim()
                If root.Length > 0 Then
                    If Not root.EndsWith("\"c) AndAlso Not root.EndsWith("/"c) Then root &= "\"
                    Return root
                End If
            End If
        Catch
        End Try
        Try
            Dim fallback = IO.Path.GetPathRoot(path)
            If Not String.IsNullOrEmpty(fallback) Then
                If Not fallback.EndsWith("\"c) AndAlso Not fallback.EndsWith("/"c) Then fallback &= "\"
                Return fallback
            End If
        Catch
        End Try
        Return ""
    End Function

    Private Function ProbeVolume(volRoot As String) As ColumnDriveMediaKind
        Dim driveType = GetDriveTypeW(volRoot)
        Select Case driveType
            Case DRIVE_REMOTE
                Return ColumnDriveMediaKind.Network
            Case DRIVE_REMOVABLE, DRIVE_CDROM
                Return ColumnDriveMediaKind.Removable
            Case DRIVE_FIXED
                Return ProbeFixedVolume(volRoot)
            Case Else
                Return ColumnDriveMediaKind.Unknown
        End Select
    End Function

    Private Function ProbeFixedVolume(volRoot As String) As ColumnDriveMediaKind
        Dim devPath = BuildVolumeDevicePath(volRoot)
        If String.IsNullOrEmpty(devPath) Then Return ColumnDriveMediaKind.Unknown

        Dim share = FILE_SHARE_READ Or FILE_SHARE_WRITE Or FILE_SHARE_DELETE
        Dim handle = CreateFileW(devPath, 0UI, share, IntPtr.Zero, OPEN_EXISTING, 0UI, IntPtr.Zero)
        If handle = IntPtr.Zero OrElse handle = INVALID_HANDLE_VALUE Then Return ColumnDriveMediaKind.Unknown

        Try
            Dim returned As UInteger = 0UI
            Dim devDesc = QueryStorageProperty(handle, StorageDeviceProperty, 4096, returned)
            If devDesc IsNot Nothing AndAlso returned >= 32UI Then
                Dim removable = devDesc(10) <> 0
                Dim bus = BinaryPrimitives.ReadUInt32LittleEndian(devDesc.AsSpan(28, 4))
                If removable OrElse bus = BusTypeUsb OrElse bus = BusTypeSd OrElse bus = BusTypeMmc Then
                    Return ColumnDriveMediaKind.Removable
                End If
                If bus = BusTypeNvme OrElse bus = BusTypeScm Then
                    Return ColumnDriveMediaKind.LocalSsd
                End If
            End If

            Dim sp = QueryStorageProperty(handle, StorageDeviceSeekPenaltyProperty, 32, returned)
            If sp IsNot Nothing AndAlso returned >= 9UI Then
                Return If(sp(8) <> 0, ColumnDriveMediaKind.LocalHdd, ColumnDriveMediaKind.LocalSsd)
            End If

            Dim numBuf(11) As Byte
            If DeviceIoControl(handle, IOCTL_STORAGE_GET_DEVICE_NUMBER, Nothing, 0UI, numBuf, CUInt(numBuf.Length), returned, IntPtr.Zero) AndAlso returned >= 8UI Then
                Dim diskNum = BinaryPrimitives.ReadUInt32LittleEndian(numBuf.AsSpan(4, 4))
                Dim physPath = "\\.\PhysicalDrive" & diskNum.ToString(CultureInfo.InvariantCulture)
                Dim physHandle = CreateFileW(physPath, 0UI, share, IntPtr.Zero, OPEN_EXISTING, 0UI, IntPtr.Zero)
                If physHandle <> IntPtr.Zero AndAlso physHandle <> INVALID_HANDLE_VALUE Then
                    Try
                        Dim physSp = QueryStorageProperty(physHandle, StorageDeviceSeekPenaltyProperty, 32, returned)
                        If physSp IsNot Nothing AndAlso returned >= 9UI Then
                            Return If(physSp(8) <> 0, ColumnDriveMediaKind.LocalHdd, ColumnDriveMediaKind.LocalSsd)
                        End If
                    Finally
                        CloseHandle(physHandle)
                    End Try
                End If
            End If
            Return ColumnDriveMediaKind.Unknown
        Finally
            CloseHandle(handle)
        End Try
    End Function

    Private Function BuildVolumeDevicePath(volRoot As String) As String
        If volRoot.Length = 3 AndAlso Char.IsLetter(volRoot(0)) AndAlso volRoot(1) = ":"c AndAlso volRoot(2) = "\"c Then
            Return "\\.\" & volRoot.Substring(0, 2)
        End If
        Try
            Dim guidBuf As New StringBuilder(128)
            If GetVolumeNameForVolumeMountPointW(volRoot, guidBuf, CUInt(guidBuf.Capacity)) Then
                Dim volName = guidBuf.ToString().TrimEnd("\"c)
                If volName.Length > 0 Then Return volName
            End If
        Catch
        End Try
        If volRoot.Length >= 2 AndAlso Char.IsLetter(volRoot(0)) AndAlso volRoot(1) = ":"c Then
            Return "\\.\" & volRoot.Substring(0, 2)
        End If
        Return ""
    End Function

    Private Function QueryStorageProperty(handle As IntPtr, propertyId As UInteger, outSize As Integer,
                                          ByRef returned As UInteger) As Byte()
        returned = 0UI
        Dim query(11) As Byte
        BinaryPrimitives.WriteUInt32LittleEndian(query.AsSpan(0, 4), propertyId)
        Dim outBuf(outSize - 1) As Byte
        If Not DeviceIoControl(handle, IOCTL_STORAGE_QUERY_PROPERTY, query, CUInt(query.Length),
                               outBuf, CUInt(outBuf.Length), returned, IntPtr.Zero) Then
            Return Nothing
        End If
        Return outBuf
    End Function

End Module

' Cancellable async background column-value filler (FILEDO-1524, FILEDO-2043).
' Slow providers or network shares run strictly off the UI thread and cancel immediately on
' folder change, view change, or window close. Valid file values survive refreshes by
' (path, size, modifiedTicks, formatKey); local SSD paths read with up to 4 workers.
Public NotInheritable Class ColumnValueFiller
    Implements IDisposable

    Private Const MaxCachedRows As Integer = 10000
    Private Const BatchChunkSize As Integer = 32
    Private Const ParallelChunkCap As Integer = 16
    Private Const NotifyIntervalMs As Integer = 40

    Private NotInheritable Class CachedRowEntry
        Public ReadOnly Size As Long
        Public ReadOnly ModifiedTicks As Long
        Public ReadOnly IsFolder As Boolean
        Public ReadOnly FormatKey As String
        Public ReadOnly Values As New ConcurrentDictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase)
        Public CommentStamp As String = ""
        Public LastAccessSeq As Long

        Public Sub New(size As Long, modifiedTicks As Long, isFolder As Boolean, formatKey As String, accessSeq As Long)
            Me.Size = size
            Me.ModifiedTicks = modifiedTicks
            Me.IsFolder = isFolder
            Me.FormatKey = formatKey
            Me.LastAccessSeq = accessSeq
        End Sub
    End Class

    Private NotInheritable Class FieldGroup
        Public ReadOnly Fields As List(Of ColumnFieldDef)
        Public ReadOnly Items As New List(Of PanelItem)()

        Public Sub New(fields As List(Of ColumnFieldDef))
            Me.Fields = fields
        End Sub
    End Class

    Private NotInheritable Class ProviderFillPlan
        Public ReadOnly Provider As IColumnProvider
        Public ReadOnly Groups As List(Of FieldGroup)

        Public Sub New(provider As IColumnProvider, groups As List(Of FieldGroup))
            Me.Provider = provider
            Me.Groups = groups
        End Sub
    End Class

    Private ReadOnly _registry As ColumnProviderRegistry
    Private ReadOnly _mediaKindResolver As Func(Of String, ColumnDriveMediaKind)
    ' Swapped atomically on cancel so a preempted worker can never write stale results into the new view.
    Private _activeCache As New ConcurrentDictionary(Of String, ConcurrentDictionary(Of String, ColumnValue))(StringComparer.OrdinalIgnoreCase)
    Private ReadOnly _retainedCache As New ConcurrentDictionary(Of String, CachedRowEntry)(StringComparer.OrdinalIgnoreCase)
    Private _accessClock As Long
    Private _evicting As Integer

    Private _cts As CancellationTokenSource
    Private _activeTask As Task = Task.CompletedTask
    Private _generation As Integer
    Private _busy As Integer

    Public Event ValuesReady As EventHandler(Of Integer)
    Public Event FillCompleted As EventHandler(Of Integer)

    Public Sub New(registry As ColumnProviderRegistry,
                   Optional mediaKindResolver As Func(Of String, ColumnDriveMediaKind) = Nothing)
        If registry Is Nothing Then Throw New ArgumentNullException(NameOf(registry))
        _registry = registry
        _mediaKindResolver = If(mediaKindResolver, AddressOf ColumnDriveMediaDetector.Detect)
    End Sub

    Public ReadOnly Property Generation As Integer
        Get
            Return Volatile.Read(_generation)
        End Get
    End Property

    Public ReadOnly Property IsBusy As Boolean
        Get
            Return Volatile.Read(_busy) <> 0
        End Get
    End Property

    Public Function TryGetValue(item As PanelItem, fieldId As String, ByRef value As ColumnValue) As Boolean
        value = Nothing
        If item Is Nothing OrElse String.IsNullOrEmpty(fieldId) Then Return False
        Dim cache = Volatile.Read(_activeCache)
        Dim rowValues As ConcurrentDictionary(Of String, ColumnValue) = Nothing
        If Not cache.TryGetValue(item.IdentityKey, rowValues) Then Return False
        Return rowValues.TryGetValue(fieldId, value)
    End Function

    Public Sub BeginFill(folder As String, items As IReadOnlyList(Of PanelItem), view As ColumnViewDef,
                         topIndex As Integer, visibleCount As Integer,
                         culture As CultureInfo, options As LookOptions,
                         Optional extraFieldIds As IEnumerable(Of String) = Nothing)
        CancelInternal(clearRetained:=False)
        If items Is Nothing OrElse items.Count = 0 Then Return
        Dim hasExtra = extraFieldIds IsNot Nothing AndAlso extraFieldIds.Any(Function(id) Not String.IsNullOrWhiteSpace(id))
        If view Is Nothing AndAlso Not hasExtra Then Return

        Dim byProvider As New Dictionary(Of IColumnProvider, List(Of ColumnFieldDef))()
        Dim addField = Sub(fieldId As String)
                           Dim field = ColumnValueEvaluator.ResolveFieldDef(_registry, fieldId)
                           If field Is Nothing Then Return
                           Dim provider = _registry.FindProviderForField(field.Id)
                           If provider Is Nothing OrElse Not (provider.IsAsync OrElse field.IsAsync) Then Return
                           Dim list As List(Of ColumnFieldDef) = Nothing
                           If Not byProvider.TryGetValue(provider, list) Then
                               list = New List(Of ColumnFieldDef)()
                               byProvider(provider) = list
                           End If
                           If Not list.Any(Function(existing) String.Equals(existing.Id, field.Id, StringComparison.OrdinalIgnoreCase)) Then
                               list.Add(field)
                           End If
                       End Sub
        If view IsNot Nothing Then
            For Each col In view.Columns
                addField(col.FieldId)
            Next
        End If
        If extraFieldIds IsNot Nothing Then
            For Each fid In extraFieldIds
                addField(fid)
            Next
        End If
        If byProvider.Count = 0 Then Return

        Dim ordered = OrderItemsVisibleFirst(items, topIndex, visibleCount)
        If ordered.Count = 0 Then Return

        Dim gen = Volatile.Read(_generation)
        Dim activeCache = Volatile.Read(_activeCache)
        Dim formatKey = BuildFormatKey(culture, options)
        Dim needCommentStamp = byProvider.Values.Any(Function(fl) fl.Any(Function(f) String.Equals(f.Id, "filedo.comment", StringComparison.OrdinalIgnoreCase)))
        Dim descriptIonStamps = If(needCommentStamp, BuildDescriptIonStamps(folder, ordered), Nothing)

        Dim seededAny = False
        Dim plans As New List(Of ProviderFillPlan)()
        For Each pair In byProvider
            Dim fields = pair.Value
            Dim groupsByKey As New Dictionary(Of String, FieldGroup)(StringComparer.OrdinalIgnoreCase)
            Dim groupOrder As New List(Of FieldGroup)()
            For Each item In ordered
                Dim missing As List(Of ColumnFieldDef) = Nothing
                For Each f In fields
                    Dim cached As ColumnValue = Nothing
                    If TryLookupRetained(folder, item, formatKey, f.Id, descriptIonStamps, cached) Then
                        Dim rowDict = activeCache.GetOrAdd(item.IdentityKey, Function(k) New ConcurrentDictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase))
                        rowDict(f.Id) = cached
                        seededAny = True
                    Else
                        If missing Is Nothing Then missing = New List(Of ColumnFieldDef)()
                        missing.Add(f)
                    End If
                Next
                If missing IsNot Nothing AndAlso missing.Count > 0 Then
                    Dim gKey = String.Join("|", missing.Select(Function(f) f.Id).OrderBy(Function(s) s, StringComparer.OrdinalIgnoreCase))
                    Dim grp As FieldGroup = Nothing
                    If Not groupsByKey.TryGetValue(gKey, grp) Then
                        grp = New FieldGroup(missing)
                        groupsByKey(gKey) = grp
                        groupOrder.Add(grp)
                    End If
                    grp.Items.Add(item)
                End If
            Next
            If groupOrder.Count > 0 Then
                plans.Add(New ProviderFillPlan(pair.Key, groupOrder))
            End If
        Next

        If plans.Count = 0 Then
            _activeTask = Task.CompletedTask
            Volatile.Write(_busy, 0)
            If Volatile.Read(_generation) = gen Then
                If seededAny Then RaiseEvent ValuesReady(Me, gen)
                RaiseEvent FillCompleted(Me, gen)
            End If
            Return
        End If

        Dim workerCount = ResolveWorkerCount(folder, ordered)
        Dim cts As New CancellationTokenSource()
        Dim previous = Interlocked.Exchange(_cts, cts)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
        Dim token = cts.Token
        Volatile.Write(_busy, 1)

        If seededAny AndAlso Volatile.Read(_generation) = gen Then
            RaiseEvent ValuesReady(Me, gen)
        End If

        _activeTask = Task.Run(Sub() RunFill(gen, activeCache, folder, plans, formatKey, descriptIonStamps, workerCount, culture, options, token), token)
    End Sub

    Public Sub Cancel()
        CancelInternal(clearRetained:=False)
    End Sub

    Private Sub CancelInternal(clearRetained As Boolean)
        Interlocked.Increment(_generation)
        Dim previous = Interlocked.Exchange(_cts, Nothing)
        If previous IsNot Nothing Then
            Try
                previous.Cancel()
            Catch
            End Try
            previous.Dispose()
        End If
        Volatile.Write(_activeCache, New ConcurrentDictionary(Of String, ConcurrentDictionary(Of String, ColumnValue))(StringComparer.OrdinalIgnoreCase))
        If clearRetained Then
            _retainedCache.Clear()
        End If
        Volatile.Write(_busy, 0)
    End Sub

    Public Async Function WaitForIdleAsync(timeoutMs As Integer) As Task(Of Boolean)
        Dim task = _activeTask
        If task Is Nothing OrElse task.IsCompleted Then Return True
        Dim completed = Await Task.WhenAny(task, Task.Delay(Math.Max(0, timeoutMs))).ConfigureAwait(False)
        Return completed Is task
    End Function

    Private Function ResolveWorkerCount(folder As String, ordered As List(Of PanelItem)) As Integer
        Dim probePath = folder
        If String.IsNullOrWhiteSpace(probePath) OrElse QuickViewContent.IsVirtualPath(probePath) Then
            For Each item In ordered
                If item IsNot Nothing AndAlso Not String.IsNullOrEmpty(item.FullPath) Then
                    probePath = item.FullPath
                    Exit For
                End If
            Next
        End If
        Dim kind = If(_mediaKindResolver IsNot Nothing, _mediaKindResolver.Invoke(probePath), ColumnDriveMediaKind.Unknown)
        Return ColumnDriveMediaDetector.WorkerCountFor(kind)
    End Function

    Private Shared Function BuildFormatKey(culture As CultureInfo, options As LookOptions) As String
        Dim activeCulture = If(culture, CultureInfo.InvariantCulture)
        Dim opts = If(options, New LookOptions())
        Return activeCulture.Name & "|" & CInt(opts.Sizes).ToString(CultureInfo.InvariantCulture) & "|" & If(opts.ShortYear, "1", "0")
    End Function

    Private Shared Function IsCrossRefreshCacheable(fieldId As String, item As PanelItem) As Boolean
        If item Is Nothing OrElse item.IsParent OrElse item.IsMissing Then Return False
        If item.IsFolder AndAlso String.Equals(fieldId, "filedo.folderSize", StringComparison.OrdinalIgnoreCase) Then Return False
        Return True
    End Function

    Private Shared Function IsCacheableOutcome(value As ColumnValue) As Boolean
        If value Is Nothing Then Return False
        Return value.Outcome = ColumnValueOutcome.Available OrElse
               value.Outcome = ColumnValueOutcome.Empty OrElse
               value.Outcome = ColumnValueOutcome.Unsupported
    End Function

    Private Shared Function ResolveCachePath(folder As String, item As PanelItem) As String
        If item Is Nothing Then Return ""
        If Not String.IsNullOrEmpty(item.FullPath) Then Return item.FullPath
        If Not String.IsNullOrEmpty(item.RemoteResourceId) Then Return item.RemoteResourceId
        If String.IsNullOrEmpty(folder) Then Return If(item.Name, "")
        Try
            Return Path.Combine(folder, If(item.Name, ""))
        Catch
            Return folder & "\" & If(item.Name, "")
        End Try
    End Function

    Private Shared Function NormalizeParentKey(parentDir As String) As String
        If String.IsNullOrWhiteSpace(parentDir) Then Return ""
        Dim trimmed = parentDir.Trim().TrimEnd("\"c, "/"c)
        If trimmed.Length = 2 AndAlso trimmed(1) = ":"c Then Return trimmed & "\"
        Return trimmed
    End Function

    Private Shared Function ParentDirOf(folder As String, fullPath As String) As String
        Try
            Dim parent = Path.GetDirectoryName(fullPath)
            If Not String.IsNullOrEmpty(parent) Then Return parent
        Catch
        End Try
        Return If(folder, "")
    End Function

    Private Shared Function BuildDescriptIonStamps(folder As String, ordered As List(Of PanelItem)) As Dictionary(Of String, String)
        Dim stamps As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        For Each item In ordered
            Dim fullPath = ResolveCachePath(folder, item)
            Dim parentDir = ParentDirOf(folder, fullPath)
            Dim key = NormalizeParentKey(parentDir)
            If stamps.ContainsKey(key) Then Continue For
            If String.IsNullOrEmpty(key) OrElse QuickViewContent.IsVirtualPath(key) Then
                stamps(key) = "none"
                Continue For
            End If
            Try
                Dim descPath = Path.Combine(key, "descript.ion")
                Dim info As New FileInfo(descPath)
                If Not info.Exists Then
                    stamps(key) = "none"
                Else
                    stamps(key) = info.Length.ToString(CultureInfo.InvariantCulture) & ":" & info.LastWriteTimeUtc.Ticks.ToString(CultureInfo.InvariantCulture)
                End If
            Catch
                stamps(key) = "err:" & Guid.NewGuid().ToString("N")
            End Try
        Next
        Return stamps
    End Function

    Private Function TryLookupRetained(folder As String, item As PanelItem, formatKey As String,
                                       fieldId As String, descriptIonStamps As Dictionary(Of String, String),
                                       ByRef value As ColumnValue) As Boolean
        value = Nothing
        If Not IsCrossRefreshCacheable(fieldId, item) Then Return False
        Dim cachePath = ResolveCachePath(folder, item)
        If String.IsNullOrEmpty(cachePath) Then Return False
        Dim entry As CachedRowEntry = Nothing
        If Not _retainedCache.TryGetValue(cachePath, entry) Then Return False
        If entry.Size <> item.Size OrElse
           entry.ModifiedTicks <> item.Modified.Ticks OrElse
           entry.IsFolder <> item.IsFolder OrElse
           Not String.Equals(entry.FormatKey, formatKey, StringComparison.Ordinal) Then
            Return False
        End If
        If String.Equals(fieldId, "filedo.comment", StringComparison.OrdinalIgnoreCase) Then
            Dim parentKey = NormalizeParentKey(ParentDirOf(folder, cachePath))
            Dim stamp As String = Nothing
            If descriptIonStamps Is Nothing OrElse Not descriptIonStamps.TryGetValue(parentKey, stamp) Then Return False
            If Not String.Equals(Volatile.Read(entry.CommentStamp), stamp, StringComparison.Ordinal) Then Return False
        End If
        Dim cached As ColumnValue = Nothing
        If Not entry.Values.TryGetValue(fieldId, cached) OrElse cached Is Nothing Then Return False
        Volatile.Write(entry.LastAccessSeq, Interlocked.Increment(_accessClock))
        value = cached
        Return True
    End Function

    Private Sub UpdateRetainedEntry(cachePath As String, item As PanelItem, formatKey As String,
                                    fieldId As String, value As ColumnValue,
                                    isComment As Boolean, commentStamp As String)
        Dim seq = Interlocked.Increment(_accessClock)
        Dim modTicks = item.Modified.Ticks
        While True
            Dim existing As CachedRowEntry = Nothing
            If _retainedCache.TryGetValue(cachePath, existing) AndAlso
               existing.Size = item.Size AndAlso
               existing.ModifiedTicks = modTicks AndAlso
               existing.IsFolder = item.IsFolder AndAlso
               String.Equals(existing.FormatKey, formatKey, StringComparison.Ordinal) Then
                If isComment Then
                    Dim currentStamp = Volatile.Read(existing.CommentStamp)
                    If Not String.Equals(currentStamp, commentStamp, StringComparison.Ordinal) Then
                        ' Publish the new value before updating the stamp so readers never pair a new stamp with a stale value.
                        existing.Values(fieldId) = value
                        Volatile.Write(existing.CommentStamp, commentStamp)
                    Else
                        existing.Values(fieldId) = value
                    End If
                Else
                    existing.Values(fieldId) = value
                End If
                Volatile.Write(existing.LastAccessSeq, seq)
                Exit While
            End If
            Dim fresh As New CachedRowEntry(item.Size, modTicks, item.IsFolder, formatKey, seq)
            fresh.Values(fieldId) = value
            If isComment Then fresh.CommentStamp = If(commentStamp, "")
            If existing Is Nothing Then
                If _retainedCache.TryAdd(cachePath, fresh) Then Exit While
            Else
                If _retainedCache.TryUpdate(cachePath, fresh, existing) Then Exit While
            End If
        End While
        TrimRetainedCacheIfNeeded()
    End Sub

    Private Sub TrimRetainedCacheIfNeeded()
        If _retainedCache.Count <= MaxCachedRows Then Return
        If Interlocked.CompareExchange(_evicting, 1, 0) <> 0 Then Return
        Try
            Dim target = CInt(MaxCachedRows * 0.85)
            Dim excess = _retainedCache.Count - target
            If excess <= 0 Then Return
            Dim victims = _retainedCache.ToArray().
                OrderBy(Function(kv) Volatile.Read(kv.Value.LastAccessSeq)).
                Take(excess)
            Dim unused As CachedRowEntry = Nothing
            For Each v In victims
                _retainedCache.TryRemove(v.Key, unused)
            Next
        Finally
            Volatile.Write(_evicting, 0)
        End Try
    End Sub

    Private Shared Function OrderItemsVisibleFirst(items As IReadOnlyList(Of PanelItem),
                                                   topIndex As Integer,
                                                   visibleCount As Integer) As List(Of PanelItem)
        Dim result As New List(Of PanelItem)(Math.Min(items.Count, MaxCachedRows))
        Dim startIdx = Math.Max(0, Math.Min(topIndex, items.Count))
        Dim endIdx = Math.Min(items.Count - 1, startIdx + Math.Max(1, visibleCount) - 1)
        For i = startIdx To endIdx
            If result.Count >= MaxCachedRows Then Return result
            Dim item = items(i)
            If item IsNot Nothing AndAlso Not item.IsParent Then result.Add(item)
        Next
        For i = 0 To items.Count - 1
            If i >= startIdx AndAlso i <= endIdx Then Continue For
            If result.Count >= MaxCachedRows Then Return result
            Dim item = items(i)
            If item IsNot Nothing AndAlso Not item.IsParent Then result.Add(item)
        Next
        Return result
    End Function

    Private Sub StoreValue(gen As Integer, token As CancellationToken,
                           activeCache As ConcurrentDictionary(Of String, ConcurrentDictionary(Of String, ColumnValue)),
                           item As PanelItem, folder As String, formatKey As String,
                           descriptIonStamps As Dictionary(Of String, String),
                           fieldId As String, value As ColumnValue)
        If token.IsCancellationRequested OrElse Volatile.Read(_generation) <> gen Then Return
        Dim stored = If(value, ColumnValue.EmptyValue())
        Dim rowDict = activeCache.GetOrAdd(item.IdentityKey, Function(k) New ConcurrentDictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase))
        rowDict(fieldId) = stored
        If IsCrossRefreshCacheable(fieldId, item) AndAlso IsCacheableOutcome(stored) Then
            Dim cachePath = ResolveCachePath(folder, item)
            If Not String.IsNullOrEmpty(cachePath) Then
                Dim stamp As String = Nothing
                Dim isComment = String.Equals(fieldId, "filedo.comment", StringComparison.OrdinalIgnoreCase)
                If isComment Then
                    Dim parentKey = NormalizeParentKey(ParentDirOf(folder, cachePath))
                    If descriptIonStamps Is Nothing OrElse Not descriptIonStamps.TryGetValue(parentKey, stamp) Then
                        stamp = ""
                    End If
                End If
                UpdateRetainedEntry(cachePath, item, formatKey, fieldId, stored, isComment, stamp)
            End If
        End If
    End Sub

    Private Sub RunFill(gen As Integer,
                        activeCache As ConcurrentDictionary(Of String, ConcurrentDictionary(Of String, ColumnValue)),
                        folder As String, plans As List(Of ProviderFillPlan),
                        formatKey As String, descriptIonStamps As Dictionary(Of String, String),
                        workerCount As Integer, culture As CultureInfo, options As LookOptions,
                        token As CancellationToken)
        Dim lastNotify = Environment.TickCount64
        Dim dirtyFlag = 0
        Dim maybeNotify = Sub(force As Boolean)
                              If force Then
                                  If Interlocked.Exchange(dirtyFlag, 0) <> 0 AndAlso
                                     Not token.IsCancellationRequested AndAlso
                                     Volatile.Read(_generation) = gen Then
                                      RaiseEvent ValuesReady(Me, gen)
                                  End If
                                  Return
                              End If
                              If Volatile.Read(dirtyFlag) = 0 Then Return
                              Dim nowTick = Environment.TickCount64
                              Dim prev = Volatile.Read(lastNotify)
                              If nowTick - prev >= NotifyIntervalMs AndAlso
                                 Interlocked.CompareExchange(lastNotify, nowTick, prev) = prev Then
                                  If Interlocked.Exchange(dirtyFlag, 0) <> 0 AndAlso
                                     Not token.IsCancellationRequested AndAlso
                                     Volatile.Read(_generation) = gen Then
                                      RaiseEvent ValuesReady(Me, gen)
                                  End If
                              End If
                          End Sub
        Try
            For Each plan In plans
                token.ThrowIfCancellationRequested()
                If Volatile.Read(_generation) <> gen Then Return
                Dim provider = plan.Provider
                ' Keep out-of-process add-on IPC batching sequential; parallelize built-in and custom providers up to workerCount.
                Dim effectiveWorkers = If(TypeOf provider Is AddonColumnProvider, 1, Math.Max(1, workerCount))
                Dim batchProvider = TryCast(provider, IBatchColumnProvider)
                If batchProvider IsNot Nothing Then
                    Dim scopedProvider = TryCast(provider, IFillScopedBatchProvider)
                    Dim fillScope As IDisposable = If(scopedProvider IsNot Nothing, scopedProvider.CreateFillScope(), Nothing)
                    Try
                        For Each grp In plan.Groups
                            token.ThrowIfCancellationRequested()
                            If Volatile.Read(_generation) <> gen Then Return
                            Dim fields = grp.Fields
                            Dim fieldNames = fields.Select(Function(f) f.FieldName).ToList()
                            Dim chunkSize = If(effectiveWorkers > 1,
                                               Math.Max(1, Math.Min(ParallelChunkCap, (grp.Items.Count + effectiveWorkers - 1) \ effectiveWorkers)),
                                               BatchChunkSize)
                            Dim chunks As New List(Of List(Of PanelItem))()
                            Dim offset = 0
                            While offset < grp.Items.Count
                                Dim count = Math.Min(chunkSize, grp.Items.Count - offset)
                                chunks.Add(grp.Items.GetRange(offset, count))
                                offset += count
                            End While
                            Dim processChunk = Sub(chunk As List(Of PanelItem))
                                                   token.ThrowIfCancellationRequested()
                                                   If Volatile.Read(_generation) <> gen Then Return
                                                   Dim batchResult As IReadOnlyDictionary(Of String, Dictionary(Of String, ColumnValue)) = Nothing
                                                   Try
                                                       If scopedProvider IsNot Nothing Then
                                                           batchResult = scopedProvider.ReadBatchScoped(fillScope, folder, chunk, fieldNames, culture, options, token)
                                                       Else
                                                           batchResult = batchProvider.ReadBatch(folder, chunk, fieldNames, culture, options, token)
                                                       End If
                                                   Catch ex As OperationCanceledException
                                                       Throw
                                                   Catch
                                                       batchResult = Nothing
                                                   End Try
                                                   If token.IsCancellationRequested OrElse Volatile.Read(_generation) <> gen Then Return
                                                   For Each item In chunk
                                                       Dim perField As Dictionary(Of String, ColumnValue) = Nothing
                                                       If batchResult IsNot Nothing AndAlso batchResult.TryGetValue(item.IdentityKey, perField) AndAlso perField IsNot Nothing Then
                                                           For Each f In fields
                                                               Dim v As ColumnValue = Nothing
                                                               If perField.TryGetValue(f.FieldName, v) Then
                                                                   StoreValue(gen, token, activeCache, item, folder, formatKey, descriptIonStamps, f.Id, v)
                                                               ElseIf perField.TryGetValue(f.Id, v) Then
                                                                   StoreValue(gen, token, activeCache, item, folder, formatKey, descriptIonStamps, f.Id, v)
                                                               Else
                                                                   StoreValue(gen, token, activeCache, item, folder, formatKey, descriptIonStamps, f.Id, ColumnValue.EmptyValue())
                                                               End If
                                                           Next
                                                       Else
                                                           For Each f In fields
                                                               StoreValue(gen, token, activeCache, item, folder, formatKey, descriptIonStamps, f.Id, ColumnValue.InaccessibleValue())
                                                           Next
                                                       End If
                                                       Volatile.Write(dirtyFlag, 1)
                                                   Next
                                                   maybeNotify(False)
                                               End Sub
                            RunWorkItems(chunks, effectiveWorkers, token, processChunk)
                        Next
                    Finally
                        If fillScope IsNot Nothing Then fillScope.Dispose()
                    End Try
                Else
                    For Each grp In plan.Groups
                        token.ThrowIfCancellationRequested()
                        If Volatile.Read(_generation) <> gen Then Return
                        Dim fields = grp.Fields
                        Dim processItem = Sub(item As PanelItem)
                                              token.ThrowIfCancellationRequested()
                                              If Volatile.Read(_generation) <> gen Then Return
                                              For Each f In fields
                                                  token.ThrowIfCancellationRequested()
                                                  If Volatile.Read(_generation) <> gen Then Return
                                                  Dim v As ColumnValue
                                                  Try
                                                      v = provider.ReadValue(folder, item, f.FieldName, culture, options, token)
                                                  Catch ex As OperationCanceledException
                                                      Throw
                                                  Catch
                                                      v = ColumnValue.InaccessibleValue()
                                                  End Try
                                                  StoreValue(gen, token, activeCache, item, folder, formatKey, descriptIonStamps, f.Id, v)
                                                  Volatile.Write(dirtyFlag, 1)
                                              Next
                                              maybeNotify(False)
                                          End Sub
                        RunWorkItems(grp.Items, effectiveWorkers, token, processItem)
                    Next
                End If
            Next
        Catch ex As OperationCanceledException
            ' Expected when folder/view switches or window closes.
        Finally
            If Volatile.Read(_generation) = gen Then
                Volatile.Write(_busy, 0)
                maybeNotify(True)
                If Not token.IsCancellationRequested AndAlso Volatile.Read(_generation) = gen Then
                    RaiseEvent FillCompleted(Me, gen)
                End If
            End If
        End Try
    End Sub

    Private Shared Sub RunWorkItems(Of T)(items As List(Of T), workerCount As Integer,
                                          token As CancellationToken, work As Action(Of T))
        If items.Count = 0 Then Return
        Dim actualWorkers = Math.Min(Math.Max(1, workerCount), items.Count)
        If actualWorkers = 1 Then
            For Each entry In items
                token.ThrowIfCancellationRequested()
                work(entry)
            Next
            Return
        End If
        Dim nextIndex = -1
        Dim workers(actualWorkers - 1) As Task
        For w = 0 To actualWorkers - 1
            workers(w) = Task.Run(Sub()
                                      While True
                                          token.ThrowIfCancellationRequested()
                                          Dim idx = Interlocked.Increment(nextIndex)
                                          If idx >= items.Count Then Exit While
                                          work(items(idx))
                                      End While
                                  End Sub, token)
        Next
        Try
            Task.WaitAll(workers)
        Catch ex As AggregateException
            For Each inner In ex.Flatten().InnerExceptions
                If TypeOf inner Is OperationCanceledException Then Throw inner
            Next
            If token.IsCancellationRequested Then token.ThrowIfCancellationRequested()
        End Try
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        CancelInternal(clearRetained:=True)
    End Sub
End Class
