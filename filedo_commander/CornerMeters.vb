Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Net.NetworkInformation
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Threading

' The numbers behind the corner marks about the computer (FILEDO-0976): network, the disk of the active
' panel, processor, memory and battery, all from Windows itself. No window here. Read is called off the
' window thread, one call at a time; only what the request names is measured.

Friend Structure MeterRequest
    Friend Network As Boolean
    Friend Disk As Boolean
    Friend Load As Boolean
    ' The folder of the active panel.
    Friend Folder As String
End Structure

' A negative number: not measured (no baseline yet, or Windows gives none). It is never shown as zero.
Friend NotInheritable Class MeterReading
    Friend HasNetwork As Boolean = True
    Friend Down As Double = -1
    Friend Up As Double = -1
    Friend Adapters As String = ""
    ' "C:" for a letter, "NET" for a share without one, "" when the panel shows no disk.
    Friend DiskName As String = ""
    Friend DiskDetail As String = ""
    Friend DiskRead As Double = -1
    Friend DiskWrite As Double = -1
    Friend Cpu As Integer = -1
    Friend Memory As Integer = -1
End Class

Friend NotInheritable Class CornerMeters
    Implements IDisposable

    ' A longer pause than this between two readings starts a new baseline.
    Private Const StaleSeconds As Double = 2.5

    Private ReadOnly _gate As New Object()
    Private _disposed As Boolean

    Private _adapters As List(Of (Luid As ULong, Name As String))
    Private _adaptersStale As Integer = 1
    Private _netAt As Long
    Private _netLast As New Dictionary(Of ULong, (Received As Long, Sent As Long))()

    Private _diskKey As String
    Private _diskDetail As String = ""
    Private _diskAt As Long
    Private _diskLast As (Read As Long, Written As Long)?
    Private _query As IntPtr
    Private _readCounter As IntPtr
    Private _writeCounter As IntPtr

    Private _cpuAt As Long
    Private _cpuLast As (Idle As Long, Total As Long)?

    Friend Sub New()
        ' The list of adapters is read again only when Windows says that the network changed.
        AddHandler NetworkChange.NetworkAddressChanged, AddressOf OnAddressChanged
        AddHandler NetworkChange.NetworkAvailabilityChanged, AddressOf OnAvailabilityChanged
    End Sub

    Private Sub OnAddressChanged(sender As Object, e As EventArgs)
        Interlocked.Exchange(_adaptersStale, 1)
    End Sub

    Private Sub OnAvailabilityChanged(sender As Object, e As NetworkAvailabilityEventArgs)
        Interlocked.Exchange(_adaptersStale, 1)
    End Sub

    Friend Function Read(request As MeterRequest) As MeterReading
        Dim result As New MeterReading()
        SyncLock _gate
            If _disposed Then Return result
            If request.Network Then ReadNetwork(result)
            If request.Disk Then ReadDisk(request.Folder, result)
            If request.Load Then ReadLoad(result)
        End SyncLock
        Return result
    End Function

    Public Sub Dispose() Implements IDisposable.Dispose
        RemoveHandler NetworkChange.NetworkAddressChanged, AddressOf OnAddressChanged
        RemoveHandler NetworkChange.NetworkAvailabilityChanged, AddressOf OnAvailabilityChanged
        SyncLock _gate
            _disposed = True
            CloseShareQuery()
        End SyncLock
    End Sub

    ' Bytes a second between two counter values; negative without a usable baseline.
    Friend Shared Function Rate(before As Long, now As Long, seconds As Double) As Double
        If seconds <= 0 OrElse seconds > StaleSeconds OrElse now < before Then Return -1
        Return (now - before) / seconds
    End Function

    Private Shared Function Since(ByRef stamp As Long) As Double
        Dim now = Stopwatch.GetTimestamp()
        Dim seconds = If(stamp = 0, -1, (now - stamp) / CDbl(Stopwatch.Frequency))
        stamp = now
        Return seconds
    End Function

    ' ---- network -------------------------------------------------------------------------------------

    ' MIB_IF_ROW2, read by offset.
    Private Const RowSize As Integer = 1352
    Private Const RowAlias As Integer = 28
    Private Const RowFlags As Integer = 1152
    Private Const RowOperStatus As Integer = 1156
    Private Const RowInOctets As Integer = 1208
    Private Const RowOutOctets As Integer = 1280

    ' The adapters that lead out of the computer: hardware and up, no filter layers. A VPN adapter is
    ' virtual, so its bytes are not counted a second time.
    Private Shared Function HardwareAdapters() As List(Of (Luid As ULong, Name As String))
        Dim result As New List(Of (Luid As ULong, Name As String))()
        Dim table As IntPtr
        If GetIfTable2(table) <> 0 Then Return Nothing
        Try
            For i = 0 To Marshal.ReadInt32(table) - 1
                Dim row = IntPtr.Add(table, 8 + i * RowSize)
                Dim flags = Marshal.ReadByte(row, RowFlags)
                If (flags And 1) = 0 OrElse (flags And 2) <> 0 OrElse Marshal.ReadInt32(row, RowOperStatus) <> 1 Then Continue For
                result.Add((CULng(Marshal.ReadInt64(row)), Marshal.PtrToStringUni(IntPtr.Add(row, RowAlias))))
            Next
        Finally
            FreeMibTable(table)
        End Try
        Return result
    End Function

    Private Sub ReadNetwork(result As MeterReading)
        If Interlocked.Exchange(_adaptersStale, 0) <> 0 OrElse _adapters Is Nothing Then _adapters = HardwareAdapters()
        If _adapters Is Nothing Then Return
        result.HasNetwork = _adapters.Count > 0
        result.Adapters = String.Join(", ", _adapters.Select(Function(a) a.Name))
        Dim seconds = Since(_netAt)
        Dim now As New Dictionary(Of ULong, (Received As Long, Sent As Long))()
        Dim down = 0.0
        Dim up = 0.0
        Dim measured = 0
        Dim row = Marshal.AllocHGlobal(RowSize)
        Try
            For Each adapter In _adapters
                For offset = 0 To RowSize - 8 Step 8
                    Marshal.WriteInt64(row, offset, 0)
                Next
                Marshal.WriteInt64(row, CLng(adapter.Luid))
                If GetIfEntry2(row) <> 0 Then
                    Interlocked.Exchange(_adaptersStale, 1)
                    Continue For
                End If
                ' A pulled cable shows before the change event does.
                If Marshal.ReadInt32(row, RowOperStatus) <> 1 Then
                    Interlocked.Exchange(_adaptersStale, 1)
                    Continue For
                End If
                Dim counters = (Received:=Marshal.ReadInt64(row, RowInOctets), Sent:=Marshal.ReadInt64(row, RowOutOctets))
                now(adapter.Luid) = counters
                Dim before As (Received As Long, Sent As Long) = Nothing
                If Not _netLast.TryGetValue(adapter.Luid, before) Then Continue For
                Dim received = Rate(before.Received, counters.Received, seconds)
                Dim sent = Rate(before.Sent, counters.Sent, seconds)
                If received < 0 OrElse sent < 0 Then Continue For
                down += received
                up += sent
                measured += 1
            Next
        Finally
            Marshal.FreeHGlobal(row)
        End Try
        _netLast = now
        If measured > 0 Then
            result.Down = down
            result.Up = up
        End If
    End Sub

    ' ---- the disk of the panel -----------------------------------------------------------------------

    Private Sub ReadDisk(folder As String, result As MeterReading)
        Dim root As String = Nothing
        Try
            root = Path.GetPathRoot(If(folder, ""))
        Catch ex As ArgumentException
        End Try
        If String.IsNullOrEmpty(root) Then Return
        Dim letter As String = Nothing
        Dim share As String = Nothing
        If root.Length >= 2 AndAlso root(1) = ":"c AndAlso Char.IsLetter(root(0)) Then
            letter = root.Substring(0, 2).ToUpperInvariant()
            share = MappedShare(letter)
        ElseIf root.StartsWith("\\", StringComparison.Ordinal) Then
            Dim parts = root.Split({"\"c}, StringSplitOptions.RemoveEmptyEntries)
            If parts.Length < 2 OrElse parts(0) = "?" OrElse parts(0) = "." Then Return
            share = "\\" & parts(0) & "\" & parts(1)
        Else
            Return
        End If
        Dim key = If(share, letter)
        If Not String.Equals(key, _diskKey, StringComparison.OrdinalIgnoreCase) Then
            CloseShareQuery()
            _diskKey = key
            _diskAt = 0
            _diskLast = Nothing
            _diskDetail = If(share, VolumeDetail(letter))
            If share IsNot Nothing Then OpenShareQuery(share)
        End If
        result.DiskName = If(letter, "NET")
        result.DiskDetail = _diskDetail
        Dim seconds = Since(_diskAt)
        If share IsNot Nothing Then
            ReadShare(result, seconds)
            Return
        End If
        Dim now = DiskCounters(letter)
        If now.HasValue AndAlso _diskLast.HasValue Then
            result.DiskRead = Rate(_diskLast.Value.Read, now.Value.Read, seconds)
            result.DiskWrite = Rate(_diskLast.Value.Written, now.Value.Written, seconds)
        End If
        _diskLast = now
    End Sub

    Private Shared Function VolumeDetail(letter As String) As String
        Try
            Dim label = New DriveInfo(letter).VolumeLabel
            Return If(label.Length = 0, letter, letter & " " & label)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse TypeOf ex Is ArgumentException
            Return letter
        End Try
    End Function

    Private Shared Function MappedShare(letter As String) As String
        Dim name As New StringBuilder(520)
        Dim length = name.Capacity
        Return If(WNetGetConnection(letter, name, length) = 0, name.ToString(), Nothing)
    End Function

    ' The volume's own byte counters; a handle without access rights needs no administrator.
    Private Shared Function DiskCounters(letter As String) As (Read As Long, Written As Long)?
        Using handle = CreateFile("\\.\" & letter, 0, 3, IntPtr.Zero, 3, 0, IntPtr.Zero)
            If handle.IsInvalid Then Return Nothing
            Dim data(127) As Byte
            Dim returned = 0
            If Not DeviceIoControl(handle, &H70020, IntPtr.Zero, 0, data, data.Length, returned, IntPtr.Zero) OrElse returned < 16 Then Return Nothing
            Return (BitConverter.ToInt64(data, 0), BitConverter.ToInt64(data, 8))
        End Using
    End Function

    ' A share: Windows' own "SMB Client Shares" counters; without them the mark shows a dash.
    Private Sub OpenShareQuery(share As String)
        If PdhOpenQuery(Nothing, IntPtr.Zero, _query) <> 0 Then
            _query = IntPtr.Zero
            Return
        End If
        ' The instance is "\server\share"; a drive may be mapped to a folder below it.
        Dim parts = share.Split({"\"c}, StringSplitOptions.RemoveEmptyEntries)
        If parts.Length < 2 Then
            CloseShareQuery()
            Return
        End If
        Dim instance = "\SMB Client Shares(\" & parts(0) & "\" & parts(1) & ")\"
        If PdhAddEnglishCounter(_query, instance & "Read Bytes/sec", IntPtr.Zero, _readCounter) <> 0 OrElse
           PdhAddEnglishCounter(_query, instance & "Write Bytes/sec", IntPtr.Zero, _writeCounter) <> 0 Then CloseShareQuery()
    End Sub

    Private Sub CloseShareQuery()
        If _query <> IntPtr.Zero Then PdhCloseQuery(_query)
        _query = IntPtr.Zero
    End Sub

    Private Sub ReadShare(result As MeterReading, seconds As Double)
        If _query = IntPtr.Zero OrElse PdhCollectQueryData(_query) <> 0 Then Return
        ' A rate counter needs two collections.
        If seconds <= 0 OrElse seconds > StaleSeconds Then Return
        result.DiskRead = CounterValue(_readCounter)
        result.DiskWrite = CounterValue(_writeCounter)
    End Sub

    Private Shared Function CounterValue(counter As IntPtr) As Double
        Dim kind As UInteger = 0
        Dim value As PdhValue = Nothing
        If PdhGetFormattedCounterValue(counter, &H200UI, kind, value) <> 0 OrElse value.Status > 1UI Then Return -1
        Return value.Value
    End Function

    ' ---- processor, memory, battery ------------------------------------------------------------------

    Private Sub ReadLoad(result As MeterReading)
        Dim status As New MemoryStatus() With {.Length = 64}
        If GlobalMemoryStatusEx(status) Then result.Memory = CInt(status.Load)
        Dim idle = 0L
        Dim kernel = 0L
        Dim user = 0L
        If Not GetSystemTimes(idle, kernel, user) Then Return
        Dim seconds = Since(_cpuAt)
        ' Kernel time holds the idle time.
        Dim now = (Idle:=idle, Total:=kernel + user)
        If _cpuLast.HasValue AndAlso seconds > 0 AndAlso seconds <= StaleSeconds AndAlso now.Total > _cpuLast.Value.Total Then
            Dim total = now.Total - _cpuLast.Value.Total
            Dim busy = total - (now.Idle - _cpuLast.Value.Idle)
            result.Cpu = CInt(Math.Max(0, Math.Min(100, busy * 100.0 / total)))
        End If
        _cpuLast = now
    End Sub

    ' The charge in percent; -1 without a battery or when Windows does not know it.
    Friend Shared Function BatteryPercent() As Integer
        Dim status As PowerStatus = Nothing
        If Not GetSystemPowerStatus(status) Then Return -1
        If (status.BatteryFlag And 128) <> 0 OrElse status.BatteryLifePercent > 100 Then Return -1
        Return status.BatteryLifePercent
    End Function

    ' ---- Windows -------------------------------------------------------------------------------------

    <StructLayout(LayoutKind.Sequential)>
    Private Structure MemoryStatus
        Public Length As UInteger
        Public Load As UInteger
        Public TotalPhys, AvailPhys, TotalPage, AvailPage, TotalVirtual, AvailVirtual, AvailExtended As ULong
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure PowerStatus
        Public AcLine As Byte
        Public BatteryFlag As Byte
        Public BatteryLifePercent As Byte
        Public SystemStatusFlag As Byte
        Public BatteryLifeTime As Integer
        Public BatteryFullLifeTime As Integer
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure PdhValue
        Public Status As UInteger
        Public Value As Double
    End Structure

    <DllImport("iphlpapi.dll")>
    Private Shared Function GetIfTable2(ByRef table As IntPtr) As Integer
    End Function

    <DllImport("iphlpapi.dll")>
    Private Shared Function GetIfEntry2(row As IntPtr) As Integer
    End Function

    <DllImport("iphlpapi.dll")>
    Private Shared Sub FreeMibTable(table As IntPtr)
    End Sub

    <DllImport("kernel32.dll")>
    Private Shared Function GlobalMemoryStatusEx(ByRef status As MemoryStatus) As Boolean
    End Function

    <DllImport("kernel32.dll")>
    Private Shared Function GetSystemTimes(ByRef idle As Long, ByRef kernel As Long, ByRef user As Long) As Boolean
    End Function

    <DllImport("kernel32.dll")>
    Private Shared Function GetSystemPowerStatus(ByRef status As PowerStatus) As Boolean
    End Function

    <DllImport("kernel32.dll", EntryPoint:="CreateFileW", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Shared Function CreateFile(name As String, access As UInteger, share As UInteger, security As IntPtr,
                                       disposition As UInteger, flags As UInteger, template As IntPtr) As Microsoft.Win32.SafeHandles.SafeFileHandle
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Shared Function DeviceIoControl(device As Microsoft.Win32.SafeHandles.SafeFileHandle, code As Integer, input As IntPtr, inputSize As Integer,
                                            <Out> output As Byte(), outputSize As Integer, ByRef returned As Integer, overlapped As IntPtr) As Boolean
    End Function

    <DllImport("mpr.dll", EntryPoint:="WNetGetConnectionW", CharSet:=CharSet.Unicode)>
    Private Shared Function WNetGetConnection(localName As String, remoteName As StringBuilder, ByRef length As Integer) As Integer
    End Function

    <DllImport("pdh.dll", EntryPoint:="PdhOpenQueryW", CharSet:=CharSet.Unicode)>
    Private Shared Function PdhOpenQuery(source As String, userData As IntPtr, ByRef query As IntPtr) As Integer
    End Function

    <DllImport("pdh.dll", EntryPoint:="PdhAddEnglishCounterW", CharSet:=CharSet.Unicode)>
    Private Shared Function PdhAddEnglishCounter(query As IntPtr, path As String, userData As IntPtr, ByRef counter As IntPtr) As Integer
    End Function

    <DllImport("pdh.dll")>
    Private Shared Function PdhCollectQueryData(query As IntPtr) As Integer
    End Function

    <DllImport("pdh.dll")>
    Private Shared Function PdhGetFormattedCounterValue(counter As IntPtr, format As UInteger, ByRef kind As UInteger, ByRef value As PdhValue) As Integer
    End Function

    <DllImport("pdh.dll")>
    Private Shared Function PdhCloseQuery(query As IntPtr) As Integer
    End Function

End Class
