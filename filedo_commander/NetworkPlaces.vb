Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Threading

' Network places of the panels (FILEDO-0448): which folders may need time to wake up, the "Network
' devices" place built from IP Manager's device list, and the "Received" place of the files the phone
' sent through Share Manager. Both private sources are only read, under the exceptions recorded by
' FILEDO-0443, until IP Manager and Share Manager name them by a command.
Public Module NetworkPlaces

    ' The self-test answers a drive's kind here; the default only asks Windows' drive table (no I/O).
    Friend DriveKindForTest As Func(Of String, DriveType) = Nothing

    ' Whether a read of this folder may have to wake a sleeping machine.
    Public Function Wakes(folder As String) As Boolean
        If String.IsNullOrEmpty(folder) Then Return False
        If NetworkDevices.IsDevicesPath(folder) Then Return NetworkDevices.AsksDevice(folder)
        If AddonPlace.IsAddonPath(folder) Then Return False
        ' Another device's folder: its connection may first have to find a sleeping device (FILEDO-0452).
        If DevicePlace.IsDevicePath(folder) OrElse DevicePlace.IsListPath(folder) Then Return True
        If folder.StartsWith("\\?\UNC\", StringComparison.OrdinalIgnoreCase) Then Return True
        If folder.StartsWith("\\?\", StringComparison.Ordinal) OrElse folder.StartsWith("\\.\", StringComparison.Ordinal) Then Return False
        If folder.StartsWith("\\", StringComparison.Ordinal) Then Return True
        If folder.Length < 2 OrElse folder(1) <> ":"c Then Return False
        Try
            Dim root = folder.Substring(0, 2) & "\"
            Dim kind = DriveKindForTest
            Return If(kind Is Nothing, New DriveInfo(root).DriveType, kind(root)) = DriveType.Network
        Catch
            Return False
        End Try
    End Function
End Module

' One device of IP Manager's list: the name the panel shows, its group and the address its shares are at.
Public NotInheritable Class NetworkDevice
    Public Property Name As String
    Public Property Group As String = ""
    Public Property Host As String
End Class

Public NotInheritable Class ShareAnswer
    Public Property ErrorCode As Integer
    Public Property Shares As New List(Of String)()
End Class

' "Network devices": a place named by a path like the archives are. The top holds IP Manager's groups
' (as folders) and the devices without a group; a group holds its devices; a device holds its shares;
' a share is the ordinary network folder "\\host\share".
Public NotInheritable Class NetworkDevices

    Private Sub New()
    End Sub

    Public Const Root As String = "\\filedo.places\devices"
    Public Const ListFileName As String = "ipnew.txt"
    Private Const MaxListBytes As Long = 10 * 1024 * 1024

    ' The copies of IP Manager the program finder found (a private copy keeps its list beside itself).
    Friend Shared Property ProgramPaths As List(Of String) = New List(Of String)()
    Friend Shared ListFileOverride As String = Nothing
    ' The self-test's share answer; the default asks the device.
    Friend Shared SharesForTest As Func(Of String, ShareAnswer) = Nothing

    ' The self-test's computers of the network; the default asks Windows (FILEDO-0582).
    Friend Shared ComputersForTest As Func(Of List(Of String)) = Nothing
    ' Called (off the screen thread) when a search of the network ends.
    Friend Shared ScanDone As Action = Nothing

    Private Shared ReadOnly ScanLock As New Object()
    Private Shared _scan As Threading.Tasks.Task = Nothing
    Private Shared _scannedUtc As DateTime = DateTime.MinValue
    Private Shared _computers As New List(Of String)()

    ' "\\computer" alone, not a share and not one of the program's own places; else Nothing.
    Public Shared Function ServerOf(folder As String) As String
        If folder Is Nothing OrElse Not folder.StartsWith("\\", StringComparison.Ordinal) Then Return Nothing
        Dim host = folder.Substring(2).TrimEnd("\"c)
        If host.Contains("\"c) OrElse Not IsHost(host) OrElse host = "." OrElse
           host.StartsWith("filedo.", StringComparison.OrdinalIgnoreCase) Then Return Nothing
        Return host
    End Function

    ' Whether the folder is the top of a share, "\\computer\share".
    Public Shared Function IsShareRoot(folder As String) As Boolean
        Return ServerAbove(folder) IsNot Nothing
    End Function

    ' The computer above a share's top; Nothing for every other folder.
    Public Shared Function ServerAbove(folder As String) As String
        If folder Is Nothing OrElse Not folder.StartsWith("\\", StringComparison.Ordinal) Then Return Nothing
        Dim parts = folder.Substring(2).TrimEnd("\"c).Split("\"c)
        If parts.Length <> 2 OrElse parts(1).Length = 0 OrElse ServerOf("\\" & parts(0)) Is Nothing Then Return Nothing
        Return "\\" & parts(0)
    End Function

    Public Shared ReadOnly Property Scanning As Boolean
        Get
            SyncLock ScanLock
                Return _scan IsNot Nothing AndAlso Not _scan.IsCompleted
            End SyncLock
        End Get
    End Property

    ' The computers Windows sees. A search takes long (30 s seen), so the caller waits only so long and
    ' gets what is known; ScanDone says when there is more. A result is kept for a minute.
    Friend Shared Function Computers(wait As TimeSpan, token As CancellationToken) As List(Of String)
        Dim test = ComputersForTest
        If test IsNot Nothing Then Return test()
        Dim running As Threading.Tasks.Task
        SyncLock ScanLock
            If _scan Is Nothing OrElse (_scan.IsCompleted AndAlso DateTime.UtcNow - _scannedUtc > TimeSpan.FromMinutes(1)) Then
                _scan = StartScan()
            End If
            running = _scan
            If _scannedUtc <> DateTime.MinValue Then Return _computers
        End SyncLock
        Try
            running.Wait(CInt(wait.TotalMilliseconds), token)
        Catch ex As OperationCanceledException
        End Try
        SyncLock ScanLock
            Return _computers
        End SyncLock
    End Function

    ' The shell's COM objects need a single-threaded apartment of their own.
    Private Shared Function StartScan() As Threading.Tasks.Task
        Dim done As New Threading.Tasks.TaskCompletionSource(Of Boolean)()
        Dim worker As New Thread(
            Sub()
                Dim found As List(Of String) = Nothing
                Try
                    found = AskNetworkFolder()
                Catch ex As Exception
                    ' A network folder that cannot be asked leaves the list and typed names.
                End Try
                SyncLock ScanLock
                    If found IsNot Nothing Then _computers = found
                    _scannedUtc = DateTime.UtcNow
                End SyncLock
                done.SetResult(True)
                ScanDone?.Invoke()
            End Sub) With {.IsBackground = True}
        worker.SetApartmentState(ApartmentState.STA)
        worker.Start()
        Return done.Task
    End Function

    ' The computers of Explorer's "Network" (the other things there have no "\\name" path).
    Friend Shared Function AskNetworkFolder() As List(Of String)
        Const NetworkFolder As Integer = 18
        Dim result As New List(Of String)()
        Dim shellType = Type.GetTypeFromProgID("Shell.Application")
        If shellType Is Nothing Then Return result
        Dim folder = AskShell(Activator.CreateInstance(shellType), "NameSpace", Reflection.BindingFlags.InvokeMethod, NetworkFolder)
        If folder Is Nothing Then Return result
        Dim items = AskShell(folder, "Items", Reflection.BindingFlags.InvokeMethod)
        For i = 0 To CInt(AskShell(items, "Count", Reflection.BindingFlags.GetProperty)) - 1
            Dim item = AskShell(items, "Item", Reflection.BindingFlags.InvokeMethod, i)
            Dim host = ServerOf(TryCast(AskShell(item, "Path", Reflection.BindingFlags.GetProperty), String))
            If host IsNot Nothing Then result.Add(host)
        Next
        result.Sort(StringComparer.OrdinalIgnoreCase)
        Return result
    End Function

    Private Shared Function AskShell(target As Object, member As String, how As Reflection.BindingFlags,
                                     ParamArray args As Object()) As Object
        Return target.GetType().InvokeMember(member, how, Nothing, target, args)
    End Function

    Public Shared Function IsDevicesPath(folder As String) As Boolean
        Return folder IsNot Nothing AndAlso
               (String.Equals(folder.TrimEnd("\"c), Root, StringComparison.OrdinalIgnoreCase) OrElse
                folder.StartsWith(Root & "\", StringComparison.OrdinalIgnoreCase))
    End Function

    Public Shared Function SegmentsOf(folder As String) As String()
        If Not IsDevicesPath(folder) Then Return Array.Empty(Of String)()
        Return folder.Substring(Root.Length).Split({"\"c}, StringSplitOptions.RemoveEmptyEntries)
    End Function

    ' The list IP Manager works with, in its own order: beside the program, else the per-user file.
    Public Shared Function ListFile() As String
        If ListFileOverride IsNot Nothing Then Return If(File.Exists(ListFileOverride), ListFileOverride, Nothing)
        For Each program In ProgramPaths.ToList()
            Try
                Dim link = New FileInfo(program).ResolveLinkTarget(True)
                Dim beside = Path.Combine(Path.GetDirectoryName(If(link Is Nothing, program, link.FullName)), ListFileName)
                If File.Exists(beside) Then Return beside
            Catch
            End Try
        Next
        Dim perUser = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
                                   "internal_IP_manager", ListFileName)
        Return If(File.Exists(perUser), perUser, Nothing)
    End Function

    ' The devices in the list's order; a line without an address or a name is skipped. Nothing when
    ' there is no list or it cannot be read.
    Public Shared Function Load() As List(Of NetworkDevice)
        Dim path = ListFile()
        If path Is Nothing Then Return Nothing
        Dim lines As New List(Of String)()
        Try
            Using stream As New FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                If stream.Length > MaxListBytes Then Return Nothing
                Using reader As New StreamReader(stream, Encoding.UTF8, True)
                    Dim line = reader.ReadLine()
                    Do While line IsNot Nothing
                        lines.Add(line)
                        line = reader.ReadLine()
                    Loop
                End Using
            End Using
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Return Nothing
        End Try
        Return Parse(lines)
    End Function

    Public Shared Function Parse(lines As IList(Of String)) As List(Of NetworkDevice)
        Dim devices As New List(Of NetworkDevice)()
        If lines Is Nothing OrElse lines.Count = 0 Then Return devices
        Dim header = Fields(lines(0))
        Dim column = Function(names As String()) header.FindIndex(Function(h) names.Contains(h.Trim(), StringComparer.OrdinalIgnoreCase))
        Dim ip = column({"IP4", "IP"})
        Dim name = column({"Name"})
        Dim auto = column({"AutoName"})
        Dim group = column({"Group"})
        For i = 1 To lines.Count - 1
            Dim row = Fields(lines(i))
            Dim value = Function(at As Integer) If(at >= 0 AndAlso at < row.Count, row(at).Trim(), "")
            Dim label = Clean(If(value(name).Length > 0, value(name), If(value(auto).Length > 0, value(auto), value(ip))))
            Dim host = {value(ip), value(auto), value(name)}.FirstOrDefault(Function(h) IsHost(h))
            If label.Length = 0 OrElse host Is Nothing Then Continue For
            devices.Add(New NetworkDevice() With {.Name = label, .Host = host, .Group = Clean(value(group))})
        Next
        ' A name names one row of the whole list: a second "NAS" or a device called like a group gets its address.
        Dim used As New HashSet(Of String)(devices.Select(Function(d) d.Group).Where(Function(g) g.Length > 0), StringComparer.OrdinalIgnoreCase)
        For Each d In devices
            Dim unique = d.Name
            If used.Contains(unique) Then unique = d.Name & " (" & Clean(d.Host) & ")"
            Dim n = 2
            Do While used.Contains(unique)
                unique = d.Name & " (" & n.ToString() & ")"
                n += 1
            Loop
            d.Name = unique
            used.Add(unique)
        Next
        Return devices
    End Function

    ' RFC 4180 fields, as IP Manager writes them.
    Private Shared Function Fields(line As String) As List(Of String)
        Dim result As New List(Of String)()
        Dim current As New StringBuilder()
        Dim quoted = False
        Dim i = 0
        Do While i < line.Length
            Dim c = line(i)
            If quoted Then
                If c <> """"c Then
                    current.Append(c)
                ElseIf i + 1 < line.Length AndAlso line(i + 1) = """"c Then
                    current.Append(c)
                    i += 1
                Else
                    quoted = False
                End If
            ElseIf c = """"c AndAlso current.Length = 0 Then
                quoted = True
            ElseIf c = ","c Then
                result.Add(current.ToString())
                current.Clear()
            Else
                current.Append(c)
            End If
            i += 1
        Loop
        result.Add(current.ToString())
        Return result
    End Function

    ' A name usable as one segment of a path.
    Private Shared Function Clean(text As String) As String
        Dim bad = Path.GetInvalidFileNameChars()
        Return New String(If(text, "").Select(Function(c) If(bad.Contains(c), "-"c, c)).ToArray()).Trim().TrimEnd("."c, " "c)
    End Function

    Private Shared Function IsHost(text As String) As Boolean
        Return text.Length > 0 AndAlso Uri.CheckHostName(text) <> UriHostNameType.Unknown AndAlso
               Uri.CheckHostName(text) <> UriHostNameType.IPv6
    End Function

    ' The device a path goes through and how many segments lead to it; Nothing at the top or in a group.
    Private Shared Function DeviceOf(devices As List(Of NetworkDevice), parts As String(), ByRef taken As Integer) As NetworkDevice
        taken = 0
        If parts.Length = 0 Then Return Nothing
        If devices Is Nothing Then devices = New List(Of NetworkDevice)()
        Dim at = 0
        Dim group = ""
        If devices.Any(Function(d) String.Equals(d.Group, parts(0), StringComparison.OrdinalIgnoreCase)) Then
            If parts.Length = 1 Then Return Nothing
            group = parts(0)
            at = 1
        End If
        Dim found = devices.FirstOrDefault(Function(d) String.Equals(d.Group, group, StringComparison.OrdinalIgnoreCase) AndAlso
                                                       String.Equals(d.Name, parts(at), StringComparison.OrdinalIgnoreCase))
        ' FILEDO-0582: a name the list does not know is a computer of the network.
        If found Is Nothing AndAlso at = 0 AndAlso IsHost(parts(0)) Then
            found = New NetworkDevice() With {.Name = parts(0), .Host = parts(0)}
        End If
        If found IsNot Nothing Then taken = at + 1
        Return found
    End Function

    ' Whether reading this path asks a device (and not only the list).
    Public Shared Function AsksDevice(folder As String) As Boolean
        Dim taken = 0
        Return DeviceOf(Load(), SegmentsOf(folder), taken) IsNot Nothing
    End Function

    ' A path through a share is the network folder itself, and a computer alone is its place in the
    ' device list; every other path stays as it is.
    Public Shared Function Redirect(folder As String) As String
        Dim server = ServerOf(folder)
        If server IsNot Nothing Then Return Root & "\" & server
        If Not IsDevicesPath(folder) Then Return folder
        Dim parts = SegmentsOf(folder)
        Dim taken = 0
        Dim device = DeviceOf(Load(), parts, taken)
        If device Is Nothing OrElse parts.Length <= taken Then Return folder
        Return "\\" & device.Host & "\" & String.Join("\", parts.Skip(taken))
    End Function

    ' The listing of a devices path; runs off the screen thread under the panel's time limit.
    Public Shared Function Read(folder As String, token As CancellationToken) As FolderReader.Result
        Dim watch = Stopwatch.StartNew()
        Dim items As New List(Of PanelItem)()
        Dim answer = Function(code As Integer) New FolderReader.Result(folder, items, code, watch.Elapsed)
        Dim devices = If(Load(), New List(Of NetworkDevice)())
        Dim parts = SegmentsOf(folder)
        Dim row = Function(name As String) New PanelItem(name, 0, DateTime.MinValue, True, FileAttributes.Directory)
        If parts.Length = 0 Then
            items.AddRange(devices.Where(Function(d) d.Group.Length > 0).Select(Function(d) d.Group).
                                   Distinct(StringComparer.OrdinalIgnoreCase).Select(row))
            items.AddRange(devices.Where(Function(d) d.Group.Length = 0).Select(Function(d) row(d.Name)))
            Dim seen = Computers(TimeSpan.FromSeconds(If(devices.Count > 0, 1, 8)), token)
            If token.IsCancellationRequested Then Return Nothing
            Dim listed As New HashSet(Of String)(items.Select(Function(i) i.Name), StringComparer.OrdinalIgnoreCase)
            listed.UnionWith(devices.Select(Function(d) d.Host))
            items.AddRange(seen.Where(Function(h) Not listed.Contains(h)).Select(row))
            Return answer(0)
        End If
        items.Add(PanelItem.Parent())
        Dim taken = 0
        Dim device = DeviceOf(devices, parts, taken)
        If device Is Nothing Then
            Dim members = devices.Where(Function(d) String.Equals(d.Group, parts(0), StringComparison.OrdinalIgnoreCase)).ToList()
            If parts.Length <> 1 OrElse members.Count = 0 Then Return answer(2)
            items.AddRange(members.Select(Function(d) row(d.Name)))
            Return answer(0)
        End If
        ' A tab restored on a share goes on to the network folder.
        If parts.Length > taken Then Return FolderReader.Read(Redirect(folder), token)
        Dim ask = SharesForTest
        Dim shares = If(ask Is Nothing, AskShares(device.Host), ask(device.Host))
        If token.IsCancellationRequested Then Return Nothing
        items.AddRange(shares.Shares.Select(row))
        Return answer(shares.ErrorCode)
    End Function

    ' The disk shares a device offers; administrative and hidden ("name$") ones are left out.
    Private Shared Function AskShares(host As String) As ShareAnswer
        Dim result As New ShareAnswer()
        Dim buffer = IntPtr.Zero
        Dim count = 0
        Dim total = 0
        Dim more = 0
        result.ErrorCode = NetShareEnum("\\" & host, 1, buffer, -1, count, total, more)
        Try
            If result.ErrorCode <> 0 Then Return result
            Dim size = Marshal.SizeOf(Of SHARE_INFO_1)()
            For i = 0 To count - 1
                Dim info = Marshal.PtrToStructure(Of SHARE_INFO_1)(IntPtr.Add(buffer, i * size))
                ' 0 in the low word = a disk; the high bit marks an administrative share.
                If (info.shi1_type And &H8000FFFFUI) = 0UI AndAlso Not info.shi1_netname.EndsWith("$", StringComparison.Ordinal) Then
                    result.Shares.Add(info.shi1_netname)
                End If
            Next
        Finally
            If buffer <> IntPtr.Zero Then NetApiBufferFree(buffer)
        End Try
        Return result
    End Function

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Unicode)>
    Private Structure SHARE_INFO_1
        <MarshalAs(UnmanagedType.LPWStr)> Public shi1_netname As String
        Public shi1_type As UInteger
        <MarshalAs(UnmanagedType.LPWStr)> Public shi1_remark As String
    End Structure

    <DllImport("netapi32.dll", CharSet:=CharSet.Unicode)>
    Private Shared Function NetShareEnum(servername As String, level As Integer, ByRef bufptr As IntPtr, prefmaxlen As Integer,
                                  ByRef entriesread As Integer, ByRef totalentries As Integer, ByRef resumeHandle As Integer) As Integer
    End Function

    <DllImport("netapi32.dll")>
    Private Shared Function NetApiBufferFree(buffer As IntPtr) As Integer
    End Function
End Class

' "Received": the folder Share Manager stores the phone's files in and Commander's own folder for what is
' sent to Commander itself (FILEDO-0453), and how many arrived since the owner last opened them. Both are
' ordinary folders.
Public NotInheritable Class ReceivedPlace

    Private Sub New()
    End Sub

    Friend Shared FolderOverride As String = Nothing
    Friend Shared OwnFolderOverride As String = Nothing

    Private Const SettingsKey As String = "HKEY_CURRENT_USER\Software\VB and VBA Program Settings\SZA\FastMediaSorter"
    Private Const ValueName As String = "Share_ClipboardReceivedFolder"

    ' The folder chosen in Share Manager, else Downloads (its own default).
    Public Shared Function FolderPath() As String
        If FolderOverride IsNot Nothing Then Return FolderOverride
        Try
            Dim chosen = If(TryCast(Microsoft.Win32.Registry.GetValue(SettingsKey, ValueName, Nothing), String), "").Trim()
            If chosen.Length > 0 AndAlso Path.IsPathFullyQualified(chosen) Then Return chosen
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is System.Security.SecurityException
        End Try
        Return Downloads()
    End Function

    ' Commander's own received folder: apart from Share Manager's, so it needs no FMS_Win.
    Public Shared Function OwnFolderPath() As String
        If OwnFolderOverride IsNot Nothing Then Return OwnFolderOverride
        Return Path.Combine(Downloads(), "FileDO Commander")
    End Function

    Private Shared Function Downloads() As String
        Dim known = IntPtr.Zero
        Try
            If SHGetKnownFolderPath(New Guid("374DE290-123F-4565-9164-39C4925E467B"), 0UI, IntPtr.Zero, known) = 0 Then
                Return Marshal.PtrToStringUni(known)
            End If
        Finally
            Marshal.FreeCoTaskMem(known)
        End Try
        Return Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), "Downloads")
    End Function

    ' The visible files created after the moment given; a half-written download is not one yet.
    Public Shared Function CountSince(folder As String, sinceUtc As DateTime) As Integer
        Try
            Return New DirectoryInfo(folder).EnumerateFiles().Count(
                Function(f) f.CreationTimeUtc > sinceUtc AndAlso (f.Attributes And (FileAttributes.Hidden Or FileAttributes.System)) = 0 AndAlso
                            Not {".part", ".partial", ".tmp", ".crdownload"}.Contains(f.Extension.ToLowerInvariant()))
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is System.Security.SecurityException
            Return 0
        End Try
    End Function

    <DllImport("shell32.dll")>
    Private Shared Function SHGetKnownFolderPath(<MarshalAs(UnmanagedType.LPStruct)> rfid As Guid, flags As UInteger, token As IntPtr,
                                          ByRef path As IntPtr) As Integer
    End Function
End Class
