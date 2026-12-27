Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Threading
Imports System.Threading.Tasks

' Reads a folder for a panel off the screen thread (FILEDO-0400). FindFirstFileEx with the basic
' information level (no 8.3 names) and the large-fetch flag: one call returns many entries, which is
' what makes a 100,000-file folder quick. A read is cancelled when the panel moves to another folder;
' a cancelled read returns Nothing and never touches the panel.
Public NotInheritable Class FolderReader

    Public NotInheritable Class Result
        Public ReadOnly Property Folder As String
        Public ReadOnly Property Items As List(Of PanelItem)
        Public ReadOnly Property ErrorCode As Integer
        Public ReadOnly Property Elapsed As TimeSpan
        ' Plain words of a place that could not be read (an add-on's message, FILEDO-0450); Nothing for the rest.
        Public Property Problem As String
        ' True when a device folder cannot be read until its PIN is typed (PinNeeded or WrongPin).
        Public Property NeedsPin As Boolean

        Public Sub New(folder As String, items As List(Of PanelItem), errorCode As Integer, elapsed As TimeSpan)
            Me.Folder = folder
            Me.Items = items
            Me.ErrorCode = errorCode
            Me.Elapsed = elapsed
        End Sub
    End Class

    ' The synchronous read; Nothing when cancelled. ".." comes first unless the folder is a drive
    ' root. PanelView runs it off the screen thread through
    ' TimedRead (FILEDO-0401), which cancels an earlier read and gives up on one that does not answer. ".." comes first unless the folder is a drive root.
    Public Shared Function Read(folder As String, token As CancellationToken) As Result
        ' An add-on's place, read in the add-on's own process with its time limit (FILEDO-0449).
        If AddonPlace.IsAddonPath(folder) Then Return AddonPlace.Read(folder, token)
        ' A folder another device of the account publishes, over its own connection (FILEDO-0452).
        If DevicePlace.IsDevicePath(folder) OrElse DevicePlace.IsListPath(folder) Then Return DevicePlace.Read(folder, token)
        ' A folder inside an open secret container (FILEDO-0446).
        If SecretPlace.IsInside(folder) Then Return SecretPlace.Current.Read(folder)
        ' A place beyond plain folders (FILEDO-0444): a folder inside a zip.
        If Places.IsInsideArchive(folder) Then Return ArchivePlace.Current.Read(folder, token)
        ' The "Network devices" list, its groups and a device's shares (FILEDO-0448).
        If NetworkDevices.IsDevicesPath(folder) Then Return NetworkDevices.Read(folder, token)
        Dim watch = Stopwatch.StartNew()
        Dim items As New List(Of PanelItem)(256)
        ' A share's top leads back to its computer's shares (FILEDO-0582).
        If Not IsRoot(folder) OrElse NetworkDevices.IsShareRoot(folder) Then items.Add(PanelItem.Parent())
        Dim pattern = Path.Combine(LongPath(folder), "*")
        Dim data As New WIN32_FIND_DATAW()
        Dim handle = FindFirstFileExW(pattern, FINDEX_INFO_LEVELS.FindExInfoBasic, data,
                                      FINDEX_SEARCH_OPS.FindExSearchNameMatch, IntPtr.Zero, FIND_FIRST_EX_LARGE_FETCH)
        If handle = INVALID_HANDLE_VALUE Then
            Dim code = Marshal.GetLastWin32Error()
            ' An empty folder answers "file not found": that is an empty list, not an error.
            Return New Result(folder, items, If(code = ERROR_FILE_NOT_FOUND, 0, code), watch.Elapsed)
        End If
        Try
            Dim count = 0
            Do
                count += 1
                If (count And &HFFF) = 0 AndAlso token.IsCancellationRequested Then Return Nothing
                Dim name = data.cFileName
                If name <> "." AndAlso name <> ".." Then
                    Dim attrs = CType(data.dwFileAttributes, FileAttributes)
                    Dim isFolder = (attrs And FileAttributes.Directory) <> 0
                    Dim size = (CLng(data.nFileSizeHigh) << 32) Or CLng(data.nFileSizeLow)
                    Dim ticks = (CLng(data.ftLastWriteTimeHigh) << 32) Or CLng(data.ftLastWriteTimeLow)
                    Dim modified = If(ticks > 0, DateTime.FromFileTime(ticks), DateTime.MinValue)
                    items.Add(New PanelItem(name, If(isFolder, 0, size), modified, isFolder, attrs))
                End If
            Loop While FindNextFileW(handle, data)
        Finally
            FindClose(handle)
        End Try
        If token.IsCancellationRequested Then Return Nothing
        Return New Result(folder, items, 0, watch.Elapsed)
    End Function

    Public Shared Function IsRoot(folder As String) As Boolean
        If String.IsNullOrEmpty(folder) Then Return True
        Dim full = Path.GetFullPath(folder)
        Return String.Equals(Path.GetPathRoot(full)?.TrimEnd("\"c), full.TrimEnd("\"c), StringComparison.OrdinalIgnoreCase)
    End Function

    ' Paths past MAX_PATH need the \\?\ prefix for FindFirstFileEx.
    Private Shared Function LongPath(folder As String) As String
        Dim full = Path.GetFullPath(folder)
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
