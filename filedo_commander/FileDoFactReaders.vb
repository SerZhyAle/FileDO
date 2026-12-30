Option Strict On
Option Explicit On
Option Infer On

Imports System.Buffers.Binary
Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Runtime.InteropServices.ComTypes
Imports System.Security.Cryptography
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Threading

' Pure backend readers for Commander's built-in FileDO fact columns (FILEDO-1531).
' No WPF or UI types; every reader is read-only and designed to run off the UI thread.

Friend Module FactPathHelper

    Public Function ResolveItemPath(folder As String, item As PanelItem) As String
        If item Is Nothing OrElse item.IsParent OrElse item.IsMissing Then Return Nothing
        Dim candidate As String
        If Not String.IsNullOrEmpty(item.FullPath) Then
            candidate = item.FullPath
        Else
            If String.IsNullOrWhiteSpace(folder) OrElse QuickViewContent.IsVirtualPath(folder) Then Return Nothing
            Try
                candidate = Path.Combine(folder, item.Name)
            Catch
                Return Nothing
            End Try
        End If
        If String.IsNullOrWhiteSpace(candidate) OrElse QuickViewContent.IsVirtualPath(candidate) Then Return Nothing
        Return candidate
    End Function

    Public Function ToExtendedPath(path As String) As String
        If String.IsNullOrEmpty(path) Then Return path
        If path.StartsWith("\\?\", StringComparison.Ordinal) Then Return path
        If path.Length < 248 Then Return path
        If path.StartsWith("\\", StringComparison.Ordinal) Then
            Return "\\?\UNC\" & path.Substring(2)
        End If
        Return "\\?\" & path
    End Function

End Module

Friend Module FileTimestampReader

    <StructLayout(LayoutKind.Sequential)>
    Private Structure FILETIME_WIN32
        Public dwLowDateTime As UInteger
        Public dwHighDateTime As UInteger
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure WIN32_FILE_ATTRIBUTE_DATA
        Public dwFileAttributes As UInteger
        Public ftCreationTime As FILETIME_WIN32
        Public ftLastAccessTime As FILETIME_WIN32
        Public ftLastWriteTime As FILETIME_WIN32
        Public nFileSizeHigh As UInteger
        Public nFileSizeLow As UInteger
    End Structure

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Function GetFileAttributesExW(lpFileName As String, fInfoLevelId As Integer,
                                          ByRef lpFileInformation As WIN32_FILE_ATTRIBUTE_DATA) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    Private Function ToLocalDateTime(ft As FILETIME_WIN32) As DateTime?
        Dim ticks = (CLng(ft.dwHighDateTime) << 32) Or CLng(ft.dwLowDateTime)
        If ticks <= 0 Then Return Nothing
        Try
            Return DateTime.FromFileTime(ticks)
        Catch
            Return Nothing
        End Try
    End Function

    Public Function TryRead(fullPath As String, ByRef created As DateTime?, ByRef accessed As DateTime?,
                            ByRef modified As DateTime?) As Boolean
        created = Nothing
        accessed = Nothing
        modified = Nothing
        If String.IsNullOrWhiteSpace(fullPath) Then Return False
        Dim data As New WIN32_FILE_ATTRIBUTE_DATA()
        If Not GetFileAttributesExW(FactPathHelper.ToExtendedPath(fullPath), 0, data) Then Return False
        created = ToLocalDateTime(data.ftCreationTime)
        accessed = ToLocalDateTime(data.ftLastAccessTime)
        modified = ToLocalDateTime(data.ftLastWriteTime)
        Return True
    End Function

End Module

Friend Module FileChecksumReader

    Private Const BufferSize As Integer = 65536
    Private Const Crc32CheckVectorExpected As UInteger = &HCBF43926UI
    Private ReadOnly CrcTable As UInteger() = BuildCrcTable()
    Private ReadOnly NativeCrc32Available As New Lazy(Of Boolean)(AddressOf ProbeNativeCrc32, LazyThreadSafetyMode.ExecutionAndPublication)

    <DllImport("ntdll.dll", ExactSpelling:=True)>
    Private Function RtlComputeCrc32(dwInitial As UInteger, pData As Byte(), iLen As Integer) As UInteger
    End Function

    <DllImport("ntdll.dll", ExactSpelling:=True, EntryPoint:="RtlComputeCrc32")>
    Private Function RtlComputeCrc32At(dwInitial As UInteger, ByRef pData As Byte, iLen As Integer) As UInteger
    End Function

    Friend ReadOnly Property IsNativeCrc32Enabled As Boolean
        Get
            Return NativeCrc32Available.Value
        End Get
    End Property

    Friend Function ProbeCrc32Delegate(nativeCall As Func(Of UInteger, Byte(), Integer, UInteger)) As Boolean
        If nativeCall Is Nothing Then Return False
        Try
            Dim full = Encoding.ASCII.GetBytes("123456789")
            If nativeCall(0UI, full, full.Length) <> Crc32CheckVectorExpected Then Return False
            Dim part1 = Encoding.ASCII.GetBytes("1234")
            Dim part2 = Encoding.ASCII.GetBytes("56789")
            Dim acc = nativeCall(0UI, part1, part1.Length)
            Return nativeCall(acc, part2, part2.Length) = Crc32CheckVectorExpected
        Catch ex As DllNotFoundException
            Return False
        Catch ex As EntryPointNotFoundException
            Return False
        Catch ex As Exception
            Return False
        End Try
    End Function

    Private Function ProbeNativeCrc32() As Boolean
        Try
            If Not ProbeCrc32Delegate(AddressOf RtlComputeCrc32) Then Return False
            Dim full = Encoding.ASCII.GetBytes("123456789")
            Dim first = RtlComputeCrc32(0UI, full, 4)
            Dim second = RtlComputeCrc32At(first, full(4), 5)
            Return second = Crc32CheckVectorExpected
        Catch ex As DllNotFoundException
            Return False
        Catch ex As EntryPointNotFoundException
            Return False
        Catch ex As Exception
            Return False
        End Try
    End Function

    Private Function BuildCrcTable() As UInteger()
        Dim tbl(255) As UInteger
        For i = 0 To 255
            Dim c = CUInt(i)
            For j = 0 To 7
                If (c And 1UI) <> 0UI Then
                    c = &HEDB88320UI Xor (c >> 1)
                Else
                    c >>= 1
                End If
            Next
            tbl(i) = c
        Next
        Return tbl
    End Function

    Friend Function UpdateCrc32Managed(crc As UInteger, buffer As Byte(), offset As Integer, count As Integer) As UInteger
        If buffer Is Nothing Then
            If offset = 0 AndAlso count = 0 Then Return crc
            Throw New ArgumentNullException(NameOf(buffer))
        End If
        If offset < 0 OrElse count < 0 OrElse offset > buffer.Length OrElse count > buffer.Length - offset Then
            Throw New ArgumentOutOfRangeException(If(offset < 0 OrElse offset > buffer.Length, NameOf(offset), NameOf(count)))
        End If
        If count = 0 Then Return crc
        Dim c = crc Xor &HFFFFFFFFUI
        Dim endExclusive = offset + count
        For i = offset To endExclusive - 1
            c = CrcTable(CInt((c Xor buffer(i)) And &HFFUI)) Xor (c >> 8)
        Next
        Return c Xor &HFFFFFFFFUI
    End Function

    Friend Function UpdateCrc32(crc As UInteger, buffer As Byte(), offset As Integer, count As Integer,
                                Optional forceManaged As Boolean = False) As UInteger
        If buffer Is Nothing Then
            If offset = 0 AndAlso count = 0 Then Return crc
            Throw New ArgumentNullException(NameOf(buffer))
        End If
        If offset < 0 OrElse count < 0 OrElse offset > buffer.Length OrElse count > buffer.Length - offset Then
            Throw New ArgumentOutOfRangeException(If(offset < 0 OrElse offset > buffer.Length, NameOf(offset), NameOf(count)))
        End If
        If count = 0 Then Return crc
        If Not forceManaged AndAlso NativeCrc32Available.Value Then
            If offset = 0 Then
                Return RtlComputeCrc32(crc, buffer, count)
            End If
            Return RtlComputeCrc32At(crc, buffer(offset), count)
        End If
        Return UpdateCrc32Managed(crc, buffer, offset, count)
    End Function

    Friend Function ComputeCrc32(data As Byte(), Optional offset As Integer = 0, Optional count As Integer = -1,
                                 Optional forceManaged As Boolean = False) As UInteger
        If data Is Nothing Then
            If offset = 0 AndAlso count <= 0 Then Return 0UI
            Throw New ArgumentNullException(NameOf(data))
        End If
        Dim len = If(count < 0, data.Length - offset, count)
        Return UpdateCrc32(0UI, data, offset, len, forceManaged)
    End Function

    Friend Function ComputeCrc32Hex(data As Byte(), Optional forceManaged As Boolean = False) As String
        Return ComputeCrc32(data, 0, If(data Is Nothing, 0, data.Length), forceManaged).ToString("X8", CultureInfo.InvariantCulture)
    End Function

    Public Function Compute(fullPath As String, needCrc32 As Boolean, needSha256 As Boolean,
                            ct As CancellationToken, ByRef crc32Hex As String, ByRef sha256Hex As String) As Boolean
        Return ComputeWithFallbackChoice(fullPath, needCrc32, needSha256, False, ct, crc32Hex, sha256Hex)
    End Function

    Friend Function ComputeWithFallbackChoice(fullPath As String, needCrc32 As Boolean, needSha256 As Boolean,
                                              forceManagedCrc32 As Boolean, ct As CancellationToken,
                                              ByRef crc32Hex As String, ByRef sha256Hex As String) As Boolean
        crc32Hex = ""
        sha256Hex = ""
        If Not needCrc32 AndAlso Not needSha256 Then Return True
        If String.IsNullOrWhiteSpace(fullPath) Then Return False
        ct.ThrowIfCancellationRequested()

        Try
            Dim useNative = needCrc32 AndAlso Not forceManagedCrc32 AndAlso NativeCrc32Available.Value
            Dim crc As UInteger = 0UI
            Using sha = If(needSha256, IncrementalHash.CreateHash(HashAlgorithmName.SHA256), Nothing)
                Using fs As New FileStream(FactPathHelper.ToExtendedPath(fullPath), FileMode.Open, FileAccess.Read,
                                           FileShare.ReadWrite Or FileShare.Delete, BufferSize, FileOptions.SequentialScan)
                    Dim buf(BufferSize - 1) As Byte
                    While True
                        ct.ThrowIfCancellationRequested()
                        Dim read = fs.Read(buf, 0, buf.Length)
                        If read <= 0 Then Exit While
                        If needCrc32 Then
                            If useNative Then
                                crc = RtlComputeCrc32(crc, buf, read)
                            Else
                                crc = UpdateCrc32Managed(crc, buf, 0, read)
                            End If
                        End If
                        If sha IsNot Nothing Then
                            sha.AppendData(buf, 0, read)
                        End If
                    End While
                End Using
                If needCrc32 Then
                    crc32Hex = crc.ToString("X8", CultureInfo.InvariantCulture)
                End If
                If sha IsNot Nothing Then
                    sha256Hex = Convert.ToHexString(sha.GetHashAndReset()).ToLowerInvariant()
                End If
            End Using
            Return True
        Catch ex As OperationCanceledException
            Throw
        Catch ex As IOException
            Return False
        Catch ex As UnauthorizedAccessException
            Return False
        Catch ex As ArgumentException
            Return False
        End Try
    End Function

End Module

Friend Structure LinkFactInfo
    Public Accessible As Boolean
    Public HardLinkCount As Integer
    Public LinkType As String
    Public LinkTarget As String
End Structure

Friend Module FileLinkReader

    Private Const FILE_READ_ATTRIBUTES As UInteger = &H80UI
    Private Const FILE_SHARE_READ As UInteger = 1UI
    Private Const FILE_SHARE_WRITE As UInteger = 2UI
    Private Const FILE_SHARE_DELETE As UInteger = 4UI
    Private Const OPEN_EXISTING As UInteger = 3UI
    Private Const FILE_FLAG_BACKUP_SEMANTICS As UInteger = &H2000000UI
    Private Const FILE_FLAG_OPEN_REPARSE_POINT As UInteger = &H200000UI
    Private Const FILE_ATTRIBUTE_REPARSE_POINT As UInteger = &H400UI
    Private Const FSCTL_GET_REPARSE_POINT As UInteger = &H900A8UI
    Private Const IO_REPARSE_TAG_SYMLINK As UInteger = &HA000000CUI
    Private Const IO_REPARSE_TAG_MOUNT_POINT As UInteger = &HA0000003UI
    Private Const IO_REPARSE_TAG_APPEXECLINK As UInteger = &H8000001BUI
    Private Const ERROR_ACCESS_DENIED As Integer = 5
    Private Const MAX_REPARSE_BUFFER As Integer = 16384
    Private ReadOnly INVALID_HANDLE_VALUE As New IntPtr(-1)

    <StructLayout(LayoutKind.Sequential)>
    Private Structure FILETIME_WIN32
        Public dwLowDateTime As UInteger
        Public dwHighDateTime As UInteger
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure BY_HANDLE_FILE_INFORMATION
        Public dwFileAttributes As UInteger
        Public ftCreationTime As FILETIME_WIN32
        Public ftLastAccessTime As FILETIME_WIN32
        Public ftLastWriteTime As FILETIME_WIN32
        Public dwVolumeSerialNumber As UInteger
        Public nFileSizeHigh As UInteger
        Public nFileSizeLow As UInteger
        Public nNumberOfLinks As UInteger
        Public nFileIndexHigh As UInteger
        Public nFileIndexLow As UInteger
    End Structure

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Function CreateFileW(lpFileName As String, dwDesiredAccess As UInteger, dwShareMode As UInteger,
                                 lpSecurityAttributes As IntPtr, dwCreationDisposition As UInteger,
                                 dwFlagsAndAttributes As UInteger, hTemplateFile As IntPtr) As IntPtr
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Function GetFileInformationByHandle(hFile As IntPtr,
                                                ByRef lpFileInformation As BY_HANDLE_FILE_INFORMATION) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Function DeviceIoControl(hDevice As IntPtr, dwIoControlCode As UInteger,
                                     lpInBuffer As IntPtr, nInBufferSize As UInteger,
                                     lpOutBuffer As Byte(), nOutBufferSize As UInteger,
                                     ByRef lpBytesReturned As UInteger, lpOverlapped As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Function CloseHandle(hObject As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    Public Function Read(fullPath As String, isFolder As Boolean) As LinkFactInfo
        Dim result As New LinkFactInfo With {.Accessible = False, .HardLinkCount = 0, .LinkType = "", .LinkTarget = ""}
        If String.IsNullOrWhiteSpace(fullPath) Then Return result

        Dim extPath = FactPathHelper.ToExtendedPath(fullPath)
        Dim share = FILE_SHARE_READ Or FILE_SHARE_WRITE Or FILE_SHARE_DELETE
        Dim flags = FILE_FLAG_BACKUP_SEMANTICS Or FILE_FLAG_OPEN_REPARSE_POINT
        Dim handle = CreateFileW(extPath, FILE_READ_ATTRIBUTES, share, IntPtr.Zero, OPEN_EXISTING, flags, IntPtr.Zero)
        If handle = INVALID_HANDLE_VALUE AndAlso Marshal.GetLastWin32Error() = ERROR_ACCESS_DENIED Then
            handle = CreateFileW(extPath, 0UI, share, IntPtr.Zero, OPEN_EXISTING, flags, IntPtr.Zero)
        End If
        If handle = INVALID_HANDLE_VALUE Then Return result

        Try
            Dim info As New BY_HANDLE_FILE_INFORMATION()
            If Not GetFileInformationByHandle(handle, info) Then Return result
            result.Accessible = True
            If Not isFolder Then
                result.HardLinkCount = CInt(Math.Min(info.nNumberOfLinks, CType(Integer.MaxValue, UInteger)))
            End If
            Dim isReparse = (info.dwFileAttributes And FILE_ATTRIBUTE_REPARSE_POINT) <> 0UI
            If isReparse Then
                ReadReparseInfo(handle, fullPath, isFolder, result)
            ElseIf Not isFolder AndAlso result.HardLinkCount > 1 Then
                result.LinkType = "Hard link"
            End If
            Return result
        Finally
            CloseHandle(handle)
        End Try
    End Function

    Private Sub ReadReparseInfo(handle As IntPtr, fullPath As String, isFolder As Boolean, ByRef info As LinkFactInfo)
        Dim buf(MAX_REPARSE_BUFFER - 1) As Byte
        Dim returned As UInteger = 0UI
        If DeviceIoControl(handle, FSCTL_GET_REPARSE_POINT, IntPtr.Zero, 0UI, buf, CUInt(buf.Length), returned, IntPtr.Zero) AndAlso returned >= 8UI Then
            Dim tag = BitConverter.ToUInt32(buf, 0)
            Select Case tag
                Case IO_REPARSE_TAG_SYMLINK
                    info.LinkType = "Symlink"
                    info.LinkTarget = ParseReparseTarget(buf, CInt(returned), 20)
                Case IO_REPARSE_TAG_MOUNT_POINT
                    info.LinkType = "Junction"
                    info.LinkTarget = ParseReparseTarget(buf, CInt(returned), 16)
                Case IO_REPARSE_TAG_APPEXECLINK
                    info.LinkType = "App link"
                Case Else
                    info.LinkType = "Reparse"
            End Select
        Else
            info.LinkType = "Reparse"
        End If

        If String.IsNullOrEmpty(info.LinkTarget) Then
            Try
                Dim fallback = If(isFolder, New DirectoryInfo(fullPath).LinkTarget, New FileInfo(fullPath).LinkTarget)
                If Not String.IsNullOrEmpty(fallback) Then info.LinkTarget = CleanReparseTarget(fallback)
            Catch
            End Try
        End If
    End Sub

    Private Function ParseReparseTarget(buf As Byte(), totalLen As Integer, pathBufferOffset As Integer) As String
        If totalLen < 16 OrElse pathBufferOffset >= totalLen Then Return ""
        Dim subOff = CInt(BitConverter.ToUInt16(buf, 8))
        Dim subLen = CInt(BitConverter.ToUInt16(buf, 10))
        Dim printOff = CInt(BitConverter.ToUInt16(buf, 12))
        Dim printLen = CInt(BitConverter.ToUInt16(buf, 14))

        Dim printName = DecodeSlice(buf, pathBufferOffset + printOff, printLen, totalLen)
        If Not String.IsNullOrWhiteSpace(printName) Then Return CleanReparseTarget(printName)
        Dim subName = DecodeSlice(buf, pathBufferOffset + subOff, subLen, totalLen)
        Return CleanReparseTarget(subName)
    End Function

    Private Function DecodeSlice(buf As Byte(), offset As Integer, byteLen As Integer, totalLen As Integer) As String
        If byteLen <= 0 OrElse offset < 0 OrElse offset + byteLen > totalLen Then Return ""
        Return Encoding.Unicode.GetString(buf, offset, byteLen)
    End Function

    Private Function CleanReparseTarget(raw As String) As String
        If String.IsNullOrEmpty(raw) Then Return ""
        If raw.StartsWith("\??\UNC\", StringComparison.OrdinalIgnoreCase) Then
            Return "\\" & raw.Substring(8)
        End If
        If raw.StartsWith("\??\", StringComparison.Ordinal) Then
            Return raw.Substring(4)
        End If
        Return raw
    End Function

End Module

Friend Structure ShortcutFactInfo
    Public Accessible As Boolean
    Public Target As String
    Public Arguments As String
End Structure

Friend Module ShortcutFactReader

    Private Const MaxLnkBytes As Integer = 256 * 1024
    Private Const HeaderSizeExpected As UInteger = &H4CUI
    Private Const FlagHasLinkTargetIdList As UInteger = &H1UI
    Private Const FlagHasLinkInfo As UInteger = &H2UI
    Private Const FlagHasName As UInteger = &H4UI
    Private Const FlagHasRelativePath As UInteger = &H8UI
    Private Const FlagHasWorkingDir As UInteger = &H10UI
    Private Const FlagHasArguments As UInteger = &H20UI
    Private Const FlagHasIconLocation As UInteger = &H40UI
    Private Const FlagIsUnicode As UInteger = &H80UI
    Private Const LinkInfoFlagVolumeIdAndLocalBasePath As UInteger = &H1UI
    Private Const LinkInfoFlagCommonNetworkRelativeLink As UInteger = &H2UI
    Private Const ExtraDataEnvVarSig As UInteger = &HA0000001UI
    Private Const SLGP_RAWPATH As UInteger = 4UI

    Private ReadOnly ShellLinkClsidBytes As Byte() = New Guid("00021401-0000-0000-C000-000000000046").ToByteArray()

    Public Function Read(fullPath As String) As ShortcutFactInfo
        Dim result As New ShortcutFactInfo With {.Accessible = False, .Target = "", .Arguments = ""}
        If String.IsNullOrWhiteSpace(fullPath) Then Return result
        Dim bytes As Byte()
        Try
            Using fs As New FileStream(FactPathHelper.ToExtendedPath(fullPath), FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Dim toRead = CInt(Math.Min(fs.Length, MaxLnkBytes))
                ReDim bytes(toRead - 1)
                Dim offset = 0
                While offset < toRead
                    Dim got = fs.Read(bytes, offset, toRead - offset)
                    If got <= 0 Then Exit While
                    offset += got
                End While
                If offset < toRead Then Array.Resize(bytes, offset)
            End Using
        Catch ex As IOException
            Return result
        Catch ex As UnauthorizedAccessException
            Return result
        Catch ex As ArgumentException
            Return result
        End Try

        result.Accessible = True
        Dim parsed = ParseManaged(bytes, Path.GetDirectoryName(fullPath))
        result.Target = If(parsed.Target, "")
        result.Arguments = If(parsed.Arguments, "")

        ' Fallback to COM IShellLinkW (never Invoke Resolve) only for pure Shell IDList links or missing target.
        If String.IsNullOrEmpty(result.Target) Then
            TryReadComFallback(fullPath, result.Target, result.Arguments)
        End If
        Return result
    End Function

    Friend Function ParseManaged(bytes As Byte(), shortcutDir As String) As ShortcutFactInfo
        Dim info As New ShortcutFactInfo With {.Accessible = True, .Target = "", .Arguments = ""}
        If bytes Is Nothing OrElse bytes.Length < 76 Then Return info
        Dim headerSize = BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(0, 4))
        If headerSize <> HeaderSizeExpected Then Return info
        For i = 0 To 15
            If bytes(4 + i) <> ShellLinkClsidBytes(i) Then Return info
        Next

        Dim linkFlags = BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(20, 4))
        Dim isUnicode = (linkFlags And FlagIsUnicode) <> 0UI
        Dim pos = 76

        ' Skip LinkTargetIDList.
        If (linkFlags And FlagHasLinkTargetIdList) <> 0UI Then
            If pos + 2 > bytes.Length Then Return info
            Dim idListSize = CInt(BinaryPrimitives.ReadUInt16LittleEndian(bytes.AsSpan(pos, 2)))
            pos += 2 + idListSize
            If pos > bytes.Length Then Return info
        End If

        ' Parse LinkInfo.
        Dim target = ""
        If (linkFlags And FlagHasLinkInfo) <> 0UI Then
            If pos + 4 > bytes.Length Then Return info
            Dim liStart = pos
            Dim liSize = CInt(BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(liStart, 4)))
            If liSize < 28 OrElse liStart + liSize > bytes.Length Then Return info
            Dim liHeaderSize = CInt(BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(liStart + 4, 4)))
            Dim liFlags = BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(liStart + 8, 4))
            Dim liEnd = liStart + liSize

            Dim suffix = ""
            Dim suffixOff = CInt(BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(liStart + 24, 4)))
            If liHeaderSize >= &H24 AndAlso liStart + 36 <= liEnd Then
                Dim suffixOffUni = CInt(BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(liStart + 32, 4)))
                If suffixOffUni > 0 Then suffix = ReadNullTermUnicode(bytes, liStart + suffixOffUni, liEnd)
            End If
            If String.IsNullOrEmpty(suffix) AndAlso suffixOff > 0 Then
                suffix = ReadNullTermAnsi(bytes, liStart + suffixOff, liEnd)
            End If

            If (liFlags And LinkInfoFlagVolumeIdAndLocalBasePath) <> 0UI Then
                Dim localBase = ""
                If liHeaderSize >= &H24 AndAlso liStart + 32 <= liEnd Then
                    Dim localOffUni = CInt(BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(liStart + 28, 4)))
                    If localOffUni > 0 Then localBase = ReadNullTermUnicode(bytes, liStart + localOffUni, liEnd)
                End If
                If String.IsNullOrEmpty(localBase) Then
                    Dim localOff = CInt(BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(liStart + 16, 4)))
                    If localOff > 0 Then localBase = ReadNullTermAnsi(bytes, liStart + localOff, liEnd)
                End If
                If Not String.IsNullOrEmpty(localBase) Then
                    target = localBase & suffix
                End If
            ElseIf (liFlags And LinkInfoFlagCommonNetworkRelativeLink) <> 0UI Then
                Dim netOff = CInt(BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(liStart + 20, 4)))
                If netOff > 0 AndAlso liStart + netOff + 20 <= liEnd Then
                    Dim nStart = liStart + netOff
                    Dim netNameOff = CInt(BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(nStart + 8, 4)))
                    Dim netName = ""
                    If netNameOff > &H14 AndAlso nStart + 24 <= liEnd Then
                        Dim netNameOffUni = CInt(BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(nStart + 20, 4)))
                        If netNameOffUni > 0 Then netName = ReadNullTermUnicode(bytes, nStart + netNameOffUni, liEnd)
                    End If
                    If String.IsNullOrEmpty(netName) AndAlso netNameOff > 0 Then
                        netName = ReadNullTermAnsi(bytes, nStart + netNameOff, liEnd)
                    End If
                    If Not String.IsNullOrEmpty(netName) Then
                        target = If(String.IsNullOrEmpty(suffix), netName, netName.TrimEnd("\"c) & "\" & suffix.TrimStart("\"c))
                    End If
                End If
            End If
            pos = liEnd
        End If

        ' Parse StringData in spec order.
        Dim relativePath = ""
        Dim arguments = ""
        If (linkFlags And FlagHasName) <> 0UI Then ReadStringData(bytes, pos, isUnicode)
        If (linkFlags And FlagHasRelativePath) <> 0UI Then relativePath = ReadStringData(bytes, pos, isUnicode)
        If (linkFlags And FlagHasWorkingDir) <> 0UI Then ReadStringData(bytes, pos, isUnicode)
        If (linkFlags And FlagHasArguments) <> 0UI Then arguments = ReadStringData(bytes, pos, isUnicode)
        If (linkFlags And FlagHasIconLocation) <> 0UI Then ReadStringData(bytes, pos, isUnicode)

        ' ExtraData blocks: look for EnvironmentVariableDataBlock when target is still empty.
        If String.IsNullOrEmpty(target) Then
            While pos + 4 <= bytes.Length
                Dim blockSize = BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(pos, 4))
                If blockSize < 4UI Then Exit While
                Dim nextPos = pos + CLng(blockSize)
                If nextPos > bytes.Length Then Exit While
                If blockSize >= 788UI Then
                    Dim blockSig = BinaryPrimitives.ReadUInt32LittleEndian(bytes.AsSpan(pos + 4, 4))
                    If blockSig = ExtraDataEnvVarSig Then
                        Dim envTarget = ReadNullTermUnicode(bytes, pos + 268, pos + 788)
                        If String.IsNullOrEmpty(envTarget) Then envTarget = ReadNullTermAnsi(bytes, pos + 8, pos + 268)
                        If Not String.IsNullOrEmpty(envTarget) Then
                            target = envTarget
                            Exit While
                        End If
                    End If
                End If
                pos = CInt(nextPos)
            End While
        End If

        If String.IsNullOrEmpty(target) AndAlso Not String.IsNullOrEmpty(relativePath) AndAlso Not String.IsNullOrEmpty(shortcutDir) Then
            Try
                target = Path.GetFullPath(Path.Combine(shortcutDir, relativePath))
            Catch
                target = relativePath
            End Try
        End If

        info.Target = target
        info.Arguments = arguments
        Return info
    End Function

    Private Function ReadStringData(bytes As Byte(), ByRef pos As Integer, isUnicode As Boolean) As String
        If pos + 2 > bytes.Length Then
            pos = bytes.Length
            Return ""
        End If
        Dim charCount = CInt(BinaryPrimitives.ReadUInt16LittleEndian(bytes.AsSpan(pos, 2)))
        pos += 2
        Dim byteCount = If(isUnicode, charCount * 2, charCount)
        If byteCount <= 0 OrElse pos + byteCount > bytes.Length Then
            pos = Math.Min(bytes.Length, pos + Math.Max(0, byteCount))
            Return ""
        End If
        Dim s = If(isUnicode,
                   Encoding.Unicode.GetString(bytes, pos, byteCount),
                   TextViewerBuffer.ResolveEncoding(ViewerEncoding.Windows1252).GetString(bytes, pos, byteCount))
        pos += byteCount
        Return s
    End Function

    Private Function ReadNullTermAnsi(bytes As Byte(), start As Integer, limit As Integer) As String
        If start < 0 OrElse start >= limit OrElse limit > bytes.Length Then Return ""
        Dim i = start
        While i < limit AndAlso bytes(i) <> 0
            i += 1
        End While
        If i <= start Then Return ""
        Return TextViewerBuffer.ResolveEncoding(ViewerEncoding.Windows1252).GetString(bytes, start, i - start)
    End Function

    Private Function ReadNullTermUnicode(bytes As Byte(), start As Integer, limit As Integer) As String
        If start < 0 OrElse start + 1 >= limit OrElse limit > bytes.Length Then Return ""
        Dim i = start
        While i + 1 < limit AndAlso Not (bytes(i) = 0 AndAlso bytes(i + 1) = 0)
            i += 2
        End While
        If i <= start Then Return ""
        Return Encoding.Unicode.GetString(bytes, start, i - start)
    End Function

    Private Sub TryReadComFallback(fullPath As String, ByRef target As String, ByRef arguments As String)
        Dim made As Object = Nothing
        Try
            made = New ShellLinkFactObject()
            DirectCast(made, IPersistFile).Load(fullPath, 0)
            Dim link = DirectCast(made, IShellLinkW)
            If String.IsNullOrEmpty(target) Then
                Dim buf As New StringBuilder(1024)
                link.GetPath(buf, buf.Capacity, IntPtr.Zero, SLGP_RAWPATH)
                target = buf.ToString()
            End If
            If String.IsNullOrEmpty(arguments) Then
                Dim argBuf As New StringBuilder(1024)
                link.GetArguments(argBuf, argBuf.Capacity)
                arguments = argBuf.ToString()
            End If
        Catch
        Finally
            If made IsNot Nothing Then
                Try
                    Marshal.FinalReleaseComObject(made)
                Catch
                End Try
            End If
        End Try
    End Sub

    <ComImport, Guid("00021401-0000-0000-C000-000000000046")>
    Private Class ShellLinkFactObject
    End Class

    <ComImport, Guid("000214F9-0000-0000-C000-000000000046"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)>
    Private Interface IShellLinkW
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

End Module

Friend Structure TextEncodingInfo
    Public Accessible As Boolean
    Public EncodingLabel As String
    Public LineEnding As String
End Structure

Friend Module TextEncodingFactReader

    Private Const SampleBytes As Integer = 65536

    Public Function Read(fullPath As String) As TextEncodingInfo
        Dim result As New TextEncodingInfo With {.Accessible = False, .EncodingLabel = "", .LineEnding = ""}
        If String.IsNullOrWhiteSpace(fullPath) Then Return result
        Dim sample(SampleBytes - 1) As Byte
        Dim n = 0
        Try
            Using fs As New FileStream(FactPathHelper.ToExtendedPath(fullPath), FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                While n < sample.Length
                    Dim got = fs.Read(sample, n, sample.Length - n)
                    If got <= 0 Then Exit While
                    n += got
                End While
            End Using
        Catch ex As IOException
            Return result
        Catch ex As UnauthorizedAccessException
            Return result
        Catch ex As ArgumentException
            Return result
        End Try

        result.Accessible = True
        If n = 0 Then Return result

        ' Check UTF-32 BOM before DetectEncoding so FF FE 00 00 is not misidentified as UTF-16 LE.
        If n >= 4 AndAlso sample(0) = &HFF AndAlso sample(1) = &HFE AndAlso sample(2) = 0 AndAlso sample(3) = 0 Then
            result.EncodingLabel = "UTF-32 LE BOM"
            result.LineEnding = DetectLineEnding32(sample, 4, n, littleEndian:=True)
            Return result
        End If
        If n >= 4 AndAlso sample(0) = 0 AndAlso sample(1) = 0 AndAlso sample(2) = &HFE AndAlso sample(3) = &HFF Then
            result.EncodingLabel = "UTF-32 BE BOM"
            result.LineEnding = DetectLineEnding32(sample, 4, n, littleEndian:=False)
            Return result
        End If

        Dim bomLen = 0
        Dim detected = TextViewerBuffer.DetectEncoding(sample, n, bomLen)
        If bomLen = 0 Then
            Dim wide = detected = ViewerEncoding.Utf16Le OrElse detected = ViewerEncoding.Utf16Be
            Dim isText = If(wide, LooksUtf16Text(sample, n, detected = ViewerEncoding.Utf16Le),
                            QuickViewContent.IsLikelyTextSample(sample, n, detected))
            If Not isText Then Return result
        End If

        Select Case detected
            Case ViewerEncoding.Utf8
                result.EncodingLabel = If(bomLen > 0, "UTF-8 BOM", "UTF-8")
                result.LineEnding = DetectLineEnding8(sample, bomLen, n)
            Case ViewerEncoding.Utf16Le
                result.EncodingLabel = If(bomLen > 0, "UTF-16 LE BOM", "UTF-16 LE")
                result.LineEnding = DetectLineEnding16(sample, bomLen, n, littleEndian:=True)
            Case ViewerEncoding.Utf16Be
                result.EncodingLabel = If(bomLen > 0, "UTF-16 BE BOM", "UTF-16 BE")
                result.LineEnding = DetectLineEnding16(sample, bomLen, n, littleEndian:=False)
            Case ViewerEncoding.Ascii
                result.EncodingLabel = "ASCII"
                result.LineEnding = DetectLineEnding8(sample, 0, n)
            Case ViewerEncoding.Windows1251
                result.EncodingLabel = "ANSI (Windows-1251)"
                result.LineEnding = DetectLineEnding8(sample, 0, n)
            Case ViewerEncoding.Windows1252
                result.EncodingLabel = "ANSI (Windows-1252)"
                result.LineEnding = DetectLineEnding8(sample, 0, n)
            Case Else
                result.EncodingLabel = TextViewerBuffer.EncodingDisplayName(detected)
                result.LineEnding = DetectLineEnding8(sample, bomLen, n)
        End Select
        Return result
    End Function

    ' Without a BOM, UTF-16 is only a guess from where the zero bytes stand, and a small binary file can match it.
    ' Text has no zero character and few control characters.
    Private Function LooksUtf16Text(sample As Byte(), n As Integer, littleEndian As Boolean) As Boolean
        Dim units = n \ 2
        Dim control = 0
        For i = 0 To units * 2 - 1 Step 2
            Dim unit = If(littleEndian, sample(i) Or (CInt(sample(i + 1)) << 8), (CInt(sample(i)) << 8) Or sample(i + 1))
            If unit = 0 Then Return False
            If unit < &H20 AndAlso unit <> 9 AndAlso unit <> 10 AndAlso unit <> 13 AndAlso unit <> 12 Then control += 1
        Next
        Return control * 100L <= units * 15L
    End Function

    Private Function FormatLineEnding(hasCrlf As Boolean, hasLf As Boolean, hasCr As Boolean) As String
        Dim kinds = If(hasCrlf, 1, 0) + If(hasLf, 1, 0) + If(hasCr, 1, 0)
        If kinds = 0 Then Return ""
        If kinds > 1 Then Return "Mixed"
        If hasCrlf Then Return "CRLF"
        If hasLf Then Return "LF"
        Return "CR"
    End Function

    Private Function DetectLineEnding8(sample As Byte(), start As Integer, length As Integer) As String
        Dim hasCrlf = False
        Dim hasLf = False
        Dim hasCr = False
        Dim i = start
        While i < length
            Dim b = sample(i)
            If b = 13 Then
                If i + 1 < length AndAlso sample(i + 1) = 10 Then
                    hasCrlf = True
                    i += 2
                    Continue While
                Else
                    hasCr = True
                End If
            ElseIf b = 10 Then
                hasLf = True
            End If
            i += 1
        End While
        Return FormatLineEnding(hasCrlf, hasLf, hasCr)
    End Function

    Private Function DetectLineEnding16(sample As Byte(), start As Integer, length As Integer, littleEndian As Boolean) As String
        Dim hasCrlf = False
        Dim hasLf = False
        Dim hasCr = False
        Dim i = start
        While i + 1 < length
            Dim code = If(littleEndian,
                          BinaryPrimitives.ReadUInt16LittleEndian(sample.AsSpan(i, 2)),
                          BinaryPrimitives.ReadUInt16BigEndian(sample.AsSpan(i, 2)))
            If code = 13US Then
                If i + 3 < length Then
                    Dim nxt = If(littleEndian,
                                 BinaryPrimitives.ReadUInt16LittleEndian(sample.AsSpan(i + 2, 2)),
                                 BinaryPrimitives.ReadUInt16BigEndian(sample.AsSpan(i + 2, 2)))
                    If nxt = 10US Then
                        hasCrlf = True
                        i += 4
                        Continue While
                    End If
                End If
                hasCr = True
            ElseIf code = 10US Then
                hasLf = True
            End If
            i += 2
        End While
        Return FormatLineEnding(hasCrlf, hasLf, hasCr)
    End Function

    Private Function DetectLineEnding32(sample As Byte(), start As Integer, length As Integer, littleEndian As Boolean) As String
        Dim hasCrlf = False
        Dim hasLf = False
        Dim hasCr = False
        Dim i = start
        While i + 3 < length
            Dim code = If(littleEndian,
                          BinaryPrimitives.ReadUInt32LittleEndian(sample.AsSpan(i, 4)),
                          BinaryPrimitives.ReadUInt32BigEndian(sample.AsSpan(i, 4)))
            If code = 13UI Then
                If i + 7 < length Then
                    Dim nxt = If(littleEndian,
                                 BinaryPrimitives.ReadUInt32LittleEndian(sample.AsSpan(i + 4, 4)),
                                 BinaryPrimitives.ReadUInt32BigEndian(sample.AsSpan(i + 4, 4)))
                    If nxt = 10UI Then
                        hasCrlf = True
                        i += 8
                        Continue While
                    End If
                End If
                hasCr = True
            ElseIf code = 10UI Then
                hasLf = True
            End If
            i += 4
        End While
        Return FormatLineEnding(hasCrlf, hasLf, hasCr)
    End Function

End Module

Friend Structure DescriptIonTable
    Public Accessible As Boolean
    Public Entries As Dictionary(Of String, String)
End Structure

Friend Module DescriptIonReader

    Private Const MaxBytes As Integer = 8 * 1024 * 1024

    Public Function LoadFolder(folderPath As String) As DescriptIonTable
        Dim empty As New DescriptIonTable With {
            .Accessible = True,
            .Entries = New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        }
        If String.IsNullOrWhiteSpace(folderPath) Then Return empty

        Dim filePath As String
        Try
            filePath = Path.Combine(folderPath, "descript.ion")
        Catch
            Return empty
        End Try

        Dim extPath = FactPathHelper.ToExtendedPath(filePath)
        If Not File.Exists(extPath) Then Return empty

        Dim bytes As Byte()
        Try
            Using fs As New FileStream(extPath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Dim toRead = CInt(Math.Min(fs.Length, MaxBytes))
                ReDim bytes(toRead - 1)
                Dim offset = 0
                While offset < toRead
                    Dim got = fs.Read(bytes, offset, toRead - offset)
                    If got <= 0 Then Exit While
                    offset += got
                End While
                If offset < toRead Then Array.Resize(bytes, offset)
            End Using
        Catch ex As IOException
            Return New DescriptIonTable With {.Accessible = False, .Entries = empty.Entries}
        Catch ex As UnauthorizedAccessException
            Return New DescriptIonTable With {.Accessible = False, .Entries = empty.Entries}
        Catch ex As ArgumentException
            Return New DescriptIonTable With {.Accessible = False, .Entries = empty.Entries}
        End Try

        If bytes.Length = 0 Then Return empty
        Dim bomLen = 0
        Dim detected = TextViewerBuffer.DetectEncoding(bytes, Math.Min(bytes.Length, 65536), bomLen)
        Dim enc = TextViewerBuffer.ResolveEncoding(detected)
        Dim text = enc.GetString(bytes, bomLen, bytes.Length - bomLen)
        Return New DescriptIonTable With {.Accessible = True, .Entries = ParseText(text)}
    End Function

    Friend Function ParseText(text As String) As Dictionary(Of String, String)
        Dim dict As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        If String.IsNullOrEmpty(text) Then Return dict
        Dim lines = text.Split({vbCrLf, vbLf, vbCr}, StringSplitOptions.None)
        For Each rawLine In lines
            If String.IsNullOrWhiteSpace(rawLine) Then Continue For
            Dim namePart As String
            Dim rest As String
            If rawLine(0) = """"c Then
                Dim closeQuote = rawLine.IndexOf(""""c, 1)
                If closeQuote <= 1 Then Continue For
                namePart = rawLine.Substring(1, closeQuote - 1)
                rest = If(closeQuote + 1 < rawLine.Length, rawLine.Substring(closeQuote + 1), "")
            Else
                Dim sep = rawLine.IndexOfAny({" "c, vbTab(0)})
                If sep <= 0 Then Continue For
                namePart = rawLine.Substring(0, sep)
                rest = rawLine.Substring(sep + 1)
            End If
            Dim key = namePart.TrimEnd("\"c, "/"c)
            If String.IsNullOrEmpty(key) Then Continue For
            Dim ctrl4 = rest.IndexOf(ChrW(4))
            If ctrl4 >= 0 Then rest = rest.Substring(0, ctrl4)
            Dim comment = rest.TrimStart(" "c, vbTab(0)).Replace("\n", " ").Replace(vbTab, " ").Trim()
            If comment.Length > 0 Then dict(key) = comment
        Next
        Return dict
    End Function

End Module

' What "filedo sizes" says about one folder: FolderCount is the folders under it, itself not counted.
Friend NotInheritable Class FolderSizeEntry
    Public Property SizeBytes As Long
    Public Property FileCount As Long
    Public Property FolderCount As Long
    Public Property Incomplete As Boolean
End Class

' One "filedo sizes <folder> --depth 1" answer: the folder's own totals and a row per subfolder.
Friend NotInheritable Class FolderSizeReport
    Public Property Total As FolderSizeEntry
    ' Links the engine neither counted nor entered; -1 when the answer does not say.
    Public Property SkippedLinks As Long = -1
    Public Property FromIndex As Boolean
    Public ReadOnly Property Folders As New Dictionary(Of String, FolderSizeEntry)(StringComparer.OrdinalIgnoreCase)
End Class

Friend Module FolderSizeFactReader

    Public Function QueryParentFolderSizes(fileDoExe As String, parentFolder As String,
                                           ct As CancellationToken) As Dictionary(Of String, Long)
        Return ParseParentSizesJson(RunSizes(fileDoExe, parentFolder, ct))
    End Function

    ' Nothing when filedo is missing, fails, or could not read something.
    Public Function QueryParentFolderDetails(fileDoExe As String, parentFolder As String,
                                             ct As CancellationToken) As FolderSizeReport
        Return ParseSizesReport(RunSizes(fileDoExe, parentFolder, ct))
    End Function

    Friend Function ParseSizesReport(stdout As String) As FolderSizeReport
        If String.IsNullOrWhiteSpace(stdout) Then Return Nothing
        Dim lines = stdout.Split({vbCrLf, vbLf, vbCr}, StringSplitOptions.RemoveEmptyEntries)
        For i = lines.Length - 1 To 0 Step -1
            Dim line = lines(i).Trim()
            If Not line.StartsWith("{", StringComparison.Ordinal) Then Continue For
            Try
                Dim target = TryCast(JsonNode.Parse(line), JsonObject)
                If target Is Nothing Then Continue For
                If target("kind") IsNot Nothing Then
                    If Not String.Equals(target("kind").ToString(), "result", StringComparison.OrdinalIgnoreCase) Then Continue For
                    target = TryCast(target("data"), JsonObject)
                End If
                Dim dataObj = TryCast(target?("data"), JsonObject)
                Dim folders = TryCast(dataObj?("folders"), JsonArray)
                Dim numbers = TryCast(target?("numbers"), JsonObject)
                If folders Is Nothing OrElse numbers Is Nothing Then Continue For
                If IsTrue(dataObj("incomplete")) Then Return Nothing

                Dim total As New FolderSizeEntry()
                If Not TryNumber(numbers("totalBytes"), total.SizeBytes) OrElse
                   Not TryNumber(numbers("totalFiles"), total.FileCount) OrElse
                   Not TryNumber(numbers("totalFolders"), total.FolderCount) Then Return Nothing
                Dim report As New FolderSizeReport() With {
                    .Total = total,
                    .FromIndex = String.Equals(dataObj("answeredBy")?.ToString(), "index", StringComparison.Ordinal)
                }
                Dim links As Long = 0
                If TryNumber(numbers("skippedLinks"), links) Then report.SkippedLinks = links

                For Each node In folders
                    Dim fo = TryCast(node, JsonObject)
                    Dim relPath = fo?("path")?.ToString()
                    If String.IsNullOrWhiteSpace(relPath) Then Continue For
                    Dim entry As New FolderSizeEntry() With {.Incomplete = IsTrue(fo("incomplete"))}
                    If Not TryNumber(fo("sizeBytes"), entry.SizeBytes) OrElse
                       Not TryNumber(fo("fileCount"), entry.FileCount) OrElse
                       Not TryNumber(fo("folderCount"), entry.FolderCount) Then Continue For
                    ' A folder of Windows marks its own row only; the totals are short with it.
                    If entry.Incomplete Then total.Incomplete = True
                    Dim leaf = Path.GetFileName(relPath.TrimEnd("\"c, "/"c))
                    If Not String.IsNullOrEmpty(leaf) Then report.Folders(leaf) = entry
                Next
                Return report
            Catch
                Continue For
            End Try
        Next
        Return Nothing
    End Function

    Private Function IsTrue(node As JsonNode) As Boolean
        Return node IsNot Nothing AndAlso String.Equals(node.ToString(), "true", StringComparison.OrdinalIgnoreCase)
    End Function

    Private Function TryNumber(node As JsonNode, ByRef value As Long) As Boolean
        Return node IsNot Nothing AndAlso Long.TryParse(node.ToString(), NumberStyles.Integer, CultureInfo.InvariantCulture, value)
    End Function

    ' The answer of "filedo sizes", or Nothing.
    Private Function RunSizes(fileDoExe As String, parentFolder As String, ct As CancellationToken) As String
        ct.ThrowIfCancellationRequested()
        If String.IsNullOrWhiteSpace(fileDoExe) OrElse Not File.Exists(fileDoExe) Then Return Nothing
        If String.IsNullOrWhiteSpace(parentFolder) OrElse QuickViewContent.IsVirtualPath(parentFolder) Then Return Nothing
        If Not Directory.Exists(FactPathHelper.ToExtendedPath(parentFolder)) Then Return Nothing

        Dim psi As New ProcessStartInfo With {
            .FileName = fileDoExe,
            .UseShellExecute = False,
            .CreateNoWindow = True,
            .RedirectStandardOutput = True,
            .RedirectStandardError = True,
            .StandardOutputEncoding = Encoding.UTF8,
            .StandardErrorEncoding = Encoding.UTF8
        }
        psi.ArgumentList.Add("sizes")
        psi.ArgumentList.Add(parentFolder)
        psi.ArgumentList.Add("--depth")
        psi.ArgumentList.Add("1")
        psi.ArgumentList.Add("--limit")
        psi.ArgumentList.Add("0")
        psi.ArgumentList.Add("--json")
        psi.ArgumentList.Add("nohist")

        Try
            Using proc = Process.Start(psi)
                If proc Is Nothing Then Return Nothing
                Using reg = ct.Register(Sub()
                                            Try
                                                If Not proc.HasExited Then proc.Kill(True)
                                            Catch
                                            End Try
                                        End Sub)
                    Dim stdoutTask = proc.StandardOutput.ReadToEndAsync()
                    Dim stderrTask = proc.StandardError.ReadToEndAsync()
                    proc.WaitForExitAsync(ct).GetAwaiter().GetResult()
                    ct.ThrowIfCancellationRequested()
                    Dim stdout = stdoutTask.GetAwaiter().GetResult()
                    Dim unusedErr = stderrTask.GetAwaiter().GetResult()
                    If proc.ExitCode <> 0 Then Return Nothing
                    Return stdout
                End Using
            End Using
        Catch ex As OperationCanceledException
            Throw
        Catch
            Return Nothing
        End Try
    End Function

    Friend Function ParseParentSizesJson(stdout As String) As Dictionary(Of String, Long)
        If String.IsNullOrWhiteSpace(stdout) Then Return Nothing
        Dim lines = stdout.Split({vbCrLf, vbLf, vbCr}, StringSplitOptions.RemoveEmptyEntries)
        For i = lines.Length - 1 To 0 Step -1
            Dim line = lines(i).Trim()
            If Not line.StartsWith("{", StringComparison.Ordinal) Then Continue For
            Dim node As JsonNode = Nothing
            Try
                node = JsonNode.Parse(line)
            Catch
                Continue For
            End Try
            Dim obj = TryCast(node, JsonObject)
            If obj Is Nothing Then Continue For

            Dim target = obj
            Dim kindNode = obj("kind")
            If kindNode IsNot Nothing Then
                If Not String.Equals(kindNode.ToString(), "result", StringComparison.OrdinalIgnoreCase) Then Continue For
                Dim inner = TryCast(obj("data"), JsonObject)
                If inner Is Nothing Then Continue For
                target = inner
            End If

            Dim dataObj = TryCast(target("data"), JsonObject)
            Dim folders = TryCast(dataObj?("folders"), JsonArray)
            If folders Is Nothing Then Continue For

            Dim map As New Dictionary(Of String, Long)(StringComparer.OrdinalIgnoreCase)
            For Each entry In folders
                Dim fo = TryCast(entry, JsonObject)
                If fo Is Nothing Then Continue For
                Dim relPath = fo("path")?.ToString()
                Dim sizeNode = fo("sizeBytes")
                If String.IsNullOrWhiteSpace(relPath) OrElse sizeNode Is Nothing Then Continue For
                Dim bytes As Long = 0
                If Not Long.TryParse(sizeNode.ToString(), NumberStyles.Integer, CultureInfo.InvariantCulture, bytes) Then Continue For
                Dim trimmed = relPath.TrimEnd("\"c, "/"c)
                Dim leaf = Path.GetFileName(trimmed)
                If Not String.IsNullOrEmpty(leaf) Then map(leaf) = bytes
            Next
            Return map
        Next
        Return Nothing
    End Function

    Public Function CountFolderBytesFallback(dirPath As String, ct As CancellationToken) As Long?
        ct.ThrowIfCancellationRequested()
        If String.IsNullOrWhiteSpace(dirPath) OrElse QuickViewContent.IsVirtualPath(dirPath) Then Return Nothing

        Dim total As Long = 0
        Dim pending As New Stack(Of String)()
        pending.Push(dirPath)
        Dim isFirst = True

        While pending.Count > 0
            ct.ThrowIfCancellationRequested()
            Dim current = pending.Pop()
            Dim r = FolderReader.Read(current, ct)
            If r Is Nothing Then
                ct.ThrowIfCancellationRequested()
                Return Nothing
            End If
            If r.ErrorCode <> 0 Then
                If isFirst Then Return Nothing
                isFirst = False
                Continue While
            End If
            isFirst = False
            For Each item In r.Items
                ct.ThrowIfCancellationRequested()
                If item.IsParent Then Continue For
                If item.IsFolder Then
                    If (item.Attributes And FileAttributes.ReparsePoint) = 0 Then
                        pending.Push(Path.Combine(current, item.Name))
                    End If
                Else
                    total += item.Size
                End If
            Next
        End While
        Return total
    End Function

End Module

Friend Module FileVersionFactReader

    Private ReadOnly VersionExtensions As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase) From {
        ".exe", ".dll", ".sys", ".ocx", ".scr", ".cpl", ".drv", ".mui", ".mun", ".ax", ".efi"
    }

    Public Function ReadVersion(fullPath As String, ByRef accessible As Boolean) As String
        accessible = True
        If String.IsNullOrWhiteSpace(fullPath) Then
            accessible = False
            Return ""
        End If
        Dim ext As String
        Try
            ext = Path.GetExtension(fullPath)
        Catch
            accessible = False
            Return ""
        End Try
        If Not VersionExtensions.Contains(ext) Then Return ""
        Dim extPath = FactPathHelper.ToExtendedPath(fullPath)
        If Not File.Exists(extPath) Then
            accessible = False
            Return ""
        End If
        Try
            Dim info = FileVersionInfo.GetVersionInfo(fullPath)
            Dim fv = If(info.FileVersion, "").Trim()
            If fv.Length > 0 Then Return fv
            Dim pv = If(info.ProductVersion, "").Trim()
            Return pv
        Catch ex As IOException
            accessible = False
            Return ""
        Catch ex As UnauthorizedAccessException
            accessible = False
            Return ""
        Catch ex As ArgumentException
            accessible = False
            Return ""
        End Try
    End Function

End Module
