Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Threading

' FILEDO-0715 (M4 P09): Branch view (Ctrl+B / Ctrl+Shift+B) core scanner and state.
' Enumerates nested folders into a flat list of PanelItem rows whose Name is the relative sub-path
' and whose FullPath holds the real path on disk (reusing FILEDO-0711's multi-folder item identity).
' Uses iterative DFS with FindFirstFileExW (no call-stack risk), skips reparse-point directories
' to prevent symlink/junction loops, counts unreadable folders without aborting, supports cooperative
' cancellation, and bounds memory via MaxItems. Plain data with no WPF types.

Public NotInheritable Class BranchViewOptions
    Public Const DefaultMaxItems As Integer = 50000
    Public Const DefaultBatchSize As Integer = 250
    Public Const DefaultBatchIntervalMs As Integer = 150
    Public Const DefaultProgressiveBatchIntervalMs As Integer = 500

    Public Property MaxItems As Integer = DefaultMaxItems
    Public Property BatchSize As Integer = DefaultBatchSize
    Public Property BatchIntervalMs As Integer = DefaultBatchIntervalMs
    Public Property ProgressiveBatching As Boolean = False
    Public Property ProgressiveBatchIntervalMs As Integer = DefaultProgressiveBatchIntervalMs
    Public Property IncludeHidden As Boolean = True

    ' Deterministic test hooks (Nothing in production).
    Public Property BeforeDirectory As Action(Of String)
    Public Property CanEnterDirectory As Func(Of String, Boolean)

    Friend Function Clone() As BranchViewOptions
        Return New BranchViewOptions() With {
            .MaxItems = MaxItems,
            .BatchSize = BatchSize,
            .BatchIntervalMs = BatchIntervalMs,
            .ProgressiveBatching = ProgressiveBatching,
            .ProgressiveBatchIntervalMs = ProgressiveBatchIntervalMs,
            .IncludeHidden = IncludeHidden,
            .BeforeDirectory = BeforeDirectory,
            .CanEnterDirectory = CanEnterDirectory
        }
    End Function
End Class

Public Structure BranchViewProgress
    Public FileCount As Integer
    Public UnreadableCount As Integer
    Public ReparseSkippedCount As Integer
    Public WasTruncated As Boolean
    Public WasCancelled As Boolean
End Structure

Public NotInheritable Class BranchViewResult
    Public ReadOnly Property RootFolder As String
    Public ReadOnly Property Items As List(Of PanelItem)
    Public ReadOnly Property UnreadableCount As Integer
    Public ReadOnly Property ReparseSkippedCount As Integer
    Public ReadOnly Property WasCancelled As Boolean
    Public ReadOnly Property WasTruncated As Boolean
    Public ReadOnly Property MaxItems As Integer
    Public ReadOnly Property Elapsed As TimeSpan

    Public Sub New(rootFolder As String, items As List(Of PanelItem), unreadableCount As Integer,
                   reparseSkippedCount As Integer, wasCancelled As Boolean, wasTruncated As Boolean,
                   maxItems As Integer, elapsed As TimeSpan)
        Me.RootFolder = rootFolder
        Me.Items = If(items, New List(Of PanelItem)())
        Me.UnreadableCount = unreadableCount
        Me.ReparseSkippedCount = reparseSkippedCount
        Me.WasCancelled = wasCancelled
        Me.WasTruncated = wasTruncated
        Me.MaxItems = maxItems
        Me.Elapsed = elapsed
    End Sub
End Class

Public NotInheritable Class BranchViewState
    Public Property IsActive As Boolean
    Public Property RootFolder As String
    Public Property ScopeFolders As List(Of String) = New List(Of String)()
    Public Property IsSelectedScope As Boolean
    Public Property RestoreFolder As String
    Public Property RestoreCursor As String
    Public Property IsScanning As Boolean
    Public Property IsCancelled As Boolean
    Public Property IsTruncated As Boolean
    Public Property MaxItems As Integer = BranchViewOptions.DefaultMaxItems
    Public Property UnreadableCount As Integer
    Public Property ReparseSkippedCount As Integer
    Public Property FileCount As Integer

    Public Sub Reset()
        IsActive = False
        RootFolder = Nothing
        ScopeFolders.Clear()
        IsSelectedScope = False
        RestoreFolder = Nothing
        RestoreCursor = Nothing
        IsScanning = False
        IsCancelled = False
        IsTruncated = False
        MaxItems = BranchViewOptions.DefaultMaxItems
        UnreadableCount = 0
        ReparseSkippedCount = 0
        FileCount = 0
    End Sub

    Public Function SummaryText(lang As String, culture As CultureInfo) As String
        Dim c = If(culture, CultureInfo.InvariantCulture)
        Dim parts As New List(Of String)()
        If IsScanning Then
            parts.Add(String.Format(c, CommanderText.T("branch.scanning", lang), FileCount))
        ElseIf IsCancelled Then
            parts.Add(String.Format(c, CommanderText.T("branch.stopped", lang), FileCount))
        Else
            parts.Add(String.Format(c, CommanderText.T("branch.done", lang), FileCount))
        End If
        If IsTruncated Then
            parts.Add(String.Format(c, CommanderText.T("branch.truncated", lang), MaxItems))
        End If
        If UnreadableCount > 0 Then
            parts.Add(String.Format(c, CommanderText.T("branch.unreadable", lang), UnreadableCount))
        End If
        Return String.Join("  -  ", parts)
    End Function
End Class

Public NotInheritable Class BranchViewScanner

    Private Sub New()
    End Sub

    Public Shared Function CanBranch(folder As String) As Boolean
        If String.IsNullOrWhiteSpace(folder) Then Return False
        If WorkingListStore.IsWorkingListPath(folder) Then Return False
        If AddonPlace.IsAddonPath(folder) Then Return False
        If DevicePlace.IsDevicePath(folder) OrElse DevicePlace.IsListPath(folder) Then Return False
        If SecretPlace.IsInside(folder) Then Return False
        If Places.IsInsideArchive(folder) Then Return False
        If NetworkDevices.IsDevicesPath(folder) Then Return False
        Return True
    End Function

    ' Resolves folders for Ctrl+Shift+B: marked folders, else cursor folder if it is a folder.
    Public Shared Function ResolveSelectedScope(folder As String, items As IEnumerable(Of PanelItem),
                                                cursor As PanelItem, ByRef errorKey As String) As List(Of String)
        errorKey = Nothing
        Dim result As New List(Of String)()
        If Not CanBranch(folder) Then
            errorKey = "branch.unsupported"
            Return result
        End If
        Dim markedFolders = If(items, Enumerable.Empty(Of PanelItem)()).
            Where(Function(i) i.Marked AndAlso i.IsFolder AndAlso Not i.IsParent).
            ToList()
        If markedFolders.Count > 0 Then
            For Each item In markedFolders
                Dim full = FullPathOf(folder, item)
                If Not String.IsNullOrEmpty(full) Then result.Add(full)
            Next
        ElseIf cursor IsNot Nothing AndAlso cursor.IsFolder AndAlso Not cursor.IsParent Then
            Dim full = FullPathOf(folder, cursor)
            If Not String.IsNullOrEmpty(full) Then result.Add(full)
        End If
        If result.Count = 0 Then errorKey = "branch.noFolder"
        Return result
    End Function

    Private Shared Function FullPathOf(folder As String, item As PanelItem) As String
        If item Is Nothing Then Return Nothing
        If Not String.IsNullOrEmpty(item.FullPath) Then Return item.FullPath
        If String.IsNullOrEmpty(folder) Then Return Nothing
        Try
            Return Path.Combine(folder, item.Name)
        Catch
            Return Nothing
        End Try
    End Function

    Public Shared Function StripLongPrefix(path As String) As String
        If String.IsNullOrEmpty(path) Then Return ""
        If path.StartsWith("\\?\UNC\", StringComparison.OrdinalIgnoreCase) Then
            Return "\\" & path.Substring(8)
        End If
        If path.StartsWith("\\?\", StringComparison.Ordinal) Then
            Return path.Substring(4)
        End If
        Return path
    End Function

    Public Shared Function RelativeSubPath(rootFolder As String, fullPath As String) As String
        Dim cleanRoot = StripLongPrefix(If(rootFolder, "")).TrimEnd("\"c, "/"c)
        Dim cleanFull = StripLongPrefix(If(fullPath, ""))
        If cleanRoot.Length = 0 Then Return cleanFull
        Dim prefix = cleanRoot & "\"
        If cleanFull.StartsWith(prefix, StringComparison.OrdinalIgnoreCase) Then
            Return cleanFull.Substring(prefix.Length)
        End If
        If String.Equals(cleanFull.TrimEnd("\"c, "/"c), cleanRoot, StringComparison.OrdinalIgnoreCase) Then
            Return Path.GetFileName(cleanFull)
        End If
        Try
            Return Path.GetRelativePath(cleanRoot, cleanFull)
        Catch
            Return Path.GetFileName(cleanFull)
        End Try
    End Function

    Private Shared Function CanonicalKey(folder As String) As String
        Try
            Dim clean = StripLongPrefix(folder)
            Return Path.GetFullPath(clean).TrimEnd("\"c, "/"c)
        Catch
            Return StripLongPrefix(folder).TrimEnd("\"c, "/"c)
        End Try
    End Function

    ' Doubles the progressive batch threshold up to maxItems without overflowing Integer.
    Friend Shared Function NextProgressiveBatchSize(current As Integer, maxItems As Integer) As Integer
        Dim cap = Math.Max(1, maxItems)
        Dim cur = Math.Max(1, current)
        Return If(cur <= cap \ 2, cur * 2, cap)
    End Function

    ' Iteratively walks scopeFolders under rootFolder, producing flat PanelItem file rows.
    Public Shared Function Scan(rootFolder As String,
                                scopeFolders As IEnumerable(Of String),
                                token As CancellationToken,
                                Optional options As BranchViewOptions = Nothing,
                                Optional onBatch As Action(Of List(Of PanelItem), BranchViewProgress) = Nothing) As BranchViewResult
        Dim opts = If(options, New BranchViewOptions())
        Dim maxItems = Math.Max(1, opts.MaxItems)
        Dim currentBatchSize = Math.Max(1, opts.BatchSize)
        Dim currentBatchIntervalMs = Math.Max(10, opts.BatchIntervalMs)
        Dim progressive = opts.ProgressiveBatching
        Dim progressiveIntervalMs = Math.Max(currentBatchIntervalMs, Math.Max(10, opts.ProgressiveBatchIntervalMs))
        Dim watch = Stopwatch.StartNew()
        Dim cleanRoot = StripLongPrefix(If(rootFolder, ""))
        Dim items As New List(Of PanelItem)(Math.Min(maxItems, 512))
        Dim batch As New List(Of PanelItem)(Math.Min(currentBatchSize, 256))
        Dim visitedDirs As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim stack As New Stack(Of String)()
        Dim unreadable = 0
        Dim reparseSkipped = 0
        Dim cancelled = False
        Dim truncated = False
        Dim lastFlushMs = watch.ElapsedMilliseconds

        If scopeFolders IsNot Nothing Then
            Dim ordered = scopeFolders.Where(Function(f) Not String.IsNullOrWhiteSpace(f)).ToList()
            For i = ordered.Count - 1 To 0 Step -1
                stack.Push(StripLongPrefix(ordered(i)))
            Next
        ElseIf Not String.IsNullOrWhiteSpace(cleanRoot) Then
            stack.Push(cleanRoot)
        End If

        Dim flush = Sub(force As Boolean)
                        If onBatch Is Nothing Then Return
                        If batch.Count = 0 AndAlso Not force Then Return
                        Dim payload = New List(Of PanelItem)(batch)
                        batch.Clear()
                        lastFlushMs = watch.ElapsedMilliseconds
                        If progressive AndAlso Not force Then
                            currentBatchSize = NextProgressiveBatchSize(currentBatchSize, maxItems)
                            currentBatchIntervalMs = progressiveIntervalMs
                        End If
                        Dim progress As New BranchViewProgress With {
                            .FileCount = items.Count,
                            .UnreadableCount = unreadable,
                            .ReparseSkippedCount = reparseSkipped,
                            .WasTruncated = truncated,
                            .WasCancelled = cancelled
                        }
                        onBatch.Invoke(payload, progress)
                    End Sub

        While stack.Count > 0
            If token.IsCancellationRequested Then
                cancelled = True
                Exit While
            End If
            Dim dir = stack.Pop()
            Dim key = CanonicalKey(dir)
            If Not visitedDirs.Add(key) Then Continue While

            opts.BeforeDirectory?.Invoke(dir)
            If token.IsCancellationRequested Then
                cancelled = True
                Exit While
            End If

            If opts.CanEnterDirectory IsNot Nothing AndAlso Not opts.CanEnterDirectory.Invoke(dir) Then
                unreadable += 1
                Continue While
            End If

            Dim pattern As String
            Try
                pattern = Path.Combine(LongPath(dir), "*")
            Catch
                unreadable += 1
                Continue While
            End Try

            Dim data As New WIN32_FIND_DATAW()
            Dim handle = FindFirstFileExW(pattern, FINDEX_INFO_LEVELS.FindExInfoBasic, data,
                                          FINDEX_SEARCH_OPS.FindExSearchNameMatch, IntPtr.Zero, FIND_FIRST_EX_LARGE_FETCH)
            If handle = INVALID_HANDLE_VALUE Then
                Dim code = Marshal.GetLastWin32Error()
                If code <> ERROR_FILE_NOT_FOUND Then unreadable += 1
                Continue While
            End If

            Dim subDirs As New List(Of String)()
            Try
                Dim seenInDir = 0
                Do
                    seenInDir += 1
                    If (seenInDir And &HFF) = 0 AndAlso token.IsCancellationRequested Then
                        cancelled = True
                        Exit Do
                    End If
                    Dim name = data.cFileName
                    If name = "." OrElse name = ".." Then Continue Do
                    Dim attrs = CType(data.dwFileAttributes, FileAttributes)
                    If Not opts.IncludeHidden AndAlso (attrs And (FileAttributes.Hidden Or FileAttributes.System)) <> 0 Then
                        Continue Do
                    End If
                    Dim isDir = (attrs And FileAttributes.Directory) <> 0
                    Dim fullPath = Path.Combine(dir, name)
                    If isDir Then
                        If (attrs And FileAttributes.ReparsePoint) <> 0 Then
                            reparseSkipped += 1
                        Else
                            subDirs.Add(fullPath)
                        End If
                    Else
                        If items.Count >= maxItems Then
                            truncated = True
                            Exit Do
                        End If
                        Dim size = (CLng(data.nFileSizeHigh) << 32) Or CLng(data.nFileSizeLow)
                        Dim ticks = (CLng(data.ftLastWriteTimeHigh) << 32) Or CLng(data.ftLastWriteTimeLow)
                        Dim modified = If(ticks > 0, DateTime.FromFileTime(ticks), DateTime.MinValue)
                        Dim relPath = RelativeSubPath(cleanRoot, fullPath)
                        Dim item As New PanelItem(relPath, size, modified, False, attrs) With {
                            .FullPath = fullPath
                        }
                        items.Add(item)
                        If onBatch IsNot Nothing Then
                            batch.Add(item)
                            If batch.Count >= currentBatchSize OrElse (watch.ElapsedMilliseconds - lastFlushMs) >= currentBatchIntervalMs Then
                                flush(False)
                            End If
                        End If
                    End If
                Loop While FindNextFileW(handle, data)
            Finally
                FindClose(handle)
            End Try

            If cancelled OrElse truncated Then Exit While
            For i = subDirs.Count - 1 To 0 Step -1
                stack.Push(subDirs(i))
            Next
        End While

        watch.Stop()
        flush(True)
        Return New BranchViewResult(cleanRoot, items, unreadable, reparseSkipped, cancelled, truncated, maxItems, watch.Elapsed)
    End Function

    Private Shared Function LongPath(folder As String) As String
        Dim clean = StripLongPrefix(folder)
        Dim full = Path.GetFullPath(clean)
        If full.Length < 240 OrElse full.StartsWith("\\?\", StringComparison.Ordinal) Then Return full
        If full.StartsWith("\\", StringComparison.Ordinal) Then Return "\\?\UNC\" & full.Substring(2)
        Return "\\?\" & full
    End Function

    Private Const FIND_FIRST_EX_LARGE_FETCH As Integer = 2
    Private Const ERROR_FILE_NOT_FOUND As Integer = 2
    Private Shared ReadOnly INVALID_HANDLE_VALUE As New IntPtr(-1)

    Private Enum FINDEX_INFO_LEVELS
        FindExInfoStandard = 0
        FindExInfoBasic = 1
    End Enum

    Private Enum FINDEX_SEARCH_OPS
        FindExSearchNameMatch = 0
    End Enum

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Unicode)>
    Private Structure WIN32_FIND_DATAW
        Public dwFileAttributes As UInteger
        Public ftCreationTimeLow As UInteger
        Public ftCreationTimeHigh As UInteger
        Public ftLastAccessTimeLow As UInteger
        Public ftLastAccessTimeHigh As UInteger
        Public ftLastWriteTimeLow As UInteger
        Public ftLastWriteTimeHigh As UInteger
        Public nFileSizeHigh As UInteger
        Public nFileSizeLow As UInteger
        Public dwReserved0 As UInteger
        Public dwReserved1 As UInteger
        <MarshalAs(UnmanagedType.ByValTStr, SizeConst:=260)>
        Public cFileName As String
        <MarshalAs(UnmanagedType.ByValTStr, SizeConst:=14)>
        Public cAlternateFileName As String
    End Structure

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Shared Function FindFirstFileExW(lpFileName As String, fInfoLevelId As FINDEX_INFO_LEVELS,
                                             <Out> ByRef lpFindFileData As WIN32_FIND_DATAW,
                                             fSearchOp As FINDEX_SEARCH_OPS, lpSearchFilter As IntPtr,
                                             dwAdditionalFlags As Integer) As IntPtr
    End Function

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Shared Function FindNextFileW(hFindFile As IntPtr, <Out> ByRef lpFindFileData As WIN32_FIND_DATAW) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Shared Function FindClose(hFindFile As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function
End Class
