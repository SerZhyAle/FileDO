Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.Generic
Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Linq
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Text.Json
Imports System.Threading

' The scan behind the Disk space window (FILEDO-1070): one walk of a folder into a tree of folder
' totals plus the largest files. It lists with FindFirstFileEx only, so no file is opened and no
' cloud placeholder is downloaded. What counts follows "filedo sizes" (inspectrule.Classify): links
' and reparse points with an unknown tag are neither counted nor walked into. No UI here.

Friend NotInheritable Class SpaceFolder
    Public Name As String
    Public Parent As SpaceFolder
    Public ReadOnly Folders As New List(Of SpaceFolder)()
    Public Bytes As Long
    Public Files As Long
    Public CloudBytes As Long
    Public CloudFiles As Long
    ' This folder itself could not be listed.
    Public Unreadable As Boolean
    ' Something below was not read (unreadable, or the scan was cancelled), so the totals are too low.
    Public Incomplete As Boolean

    Public ReadOnly Property FullPath As String
        Get
            If Parent Is Nothing Then Return Name
            Return IO.Path.Combine(Parent.FullPath, Name)
        End Get
    End Property

    ' Path relative to the scanned root with "/", matching `filedo sizes --json`. Empty for the root.
    Public ReadOnly Property RelativePath As String
        Get
            If Parent Is Nothing Then Return ""
            Dim parts As New List(Of String)()
            Dim node = Me
            While node.Parent IsNot Nothing
                parts.Add(node.Name)
                node = node.Parent
            End While
            parts.Reverse()
            Return String.Join("/", parts)
        End Get
    End Property

    Public Function IsInside(other As SpaceFolder) As Boolean
        Dim node = Me
        While node IsNot Nothing
            If node Is other Then Return True
            node = node.Parent
        End While
        Return False
    End Function
End Class

Friend NotInheritable Class SpaceFile
    Public Name As String
    Public Folder As SpaceFolder
    Public Bytes As Long
    Public CloudOnly As Boolean

    Public ReadOnly Property FullPath As String
        Get
            Return IO.Path.Combine(Folder.FullPath, Name)
        End Get
    End Property
End Class

' Read by the window's timer while the walk runs on its own thread.
Friend NotInheritable Class SpaceProgress
    Private _files As Long
    Private _folders As Long
    Private _bytes As Long

    Public ReadOnly Property Files As Long
        Get
            Return Interlocked.Read(_files)
        End Get
    End Property
    Public ReadOnly Property Folders As Long
        Get
            Return Interlocked.Read(_folders)
        End Get
    End Property
    Public ReadOnly Property Bytes As Long
        Get
            Return Interlocked.Read(_bytes)
        End Get
    End Property

    Friend Sub Add(files As Long, bytes As Long)
        Interlocked.Add(_files, files)
        Interlocked.Add(_bytes, bytes)
        Interlocked.Increment(_folders)
    End Sub
End Class

Friend NotInheritable Class SpaceMap
    Public Root As SpaceFolder
    ' Largest first.
    Public ReadOnly Largest As New List(Of SpaceFile)()
    Public Skipped As Long
    Public Cancelled As Boolean

    Public Sub Remove(folder As SpaceFolder)
        If folder Is Nothing OrElse folder.Parent Is Nothing Then Return
        If Not folder.Parent.Folders.Remove(folder) Then Return
        Subtract(folder.Parent, folder.Bytes, folder.Files, folder.CloudBytes, folder.CloudFiles)
        Largest.RemoveAll(Function(f) f.Folder.IsInside(folder))
    End Sub

    Public Sub Remove(file As SpaceFile)
        If file Is Nothing OrElse Not Largest.Remove(file) Then Return
        Subtract(file.Folder, file.Bytes, 1, If(file.CloudOnly, file.Bytes, 0L), If(file.CloudOnly, 1L, 0L))
    End Sub

    Private Shared Sub Subtract(node As SpaceFolder, bytes As Long, files As Long, cloudBytes As Long, cloudFiles As Long)
        While node IsNot Nothing
            node.Bytes -= bytes
            node.Files -= files
            node.CloudBytes -= cloudBytes
            node.CloudFiles -= cloudFiles
            node = node.Parent
        End While
    End Sub
End Class

Friend NotInheritable Class SpaceScanner

    ' More than the window shows, so that removals leave the list full.
    Friend Const LargestKept As Integer = 500

    Private Const AttrDirectory As UInteger = &H10UI
    Private Const AttrReparsePoint As UInteger = &H400UI
    ' OFFLINE, RECALL_ON_OPEN, RECALL_ON_DATA_ACCESS: the data is not on this disk.
    Private Const AttrCloudOnly As UInteger = &H441000UI

    ' The reparse tags that store the file's own data (inspectrule.DataReparseTag).
    Friend Shared Function IsDataReparseTag(tag As UInteger) As Boolean
        Return (tag And &HFFFF0FFFUI) = &H9000001AUI OrElse tag = &H80000013UI OrElse
               tag = &H80000017UI OrElse tag = &H80000021UI
    End Function

    Public Shared Function Scan(rootPath As String, progress As SpaceProgress, cancel As CancellationToken) As SpaceMap
        Dim map As New SpaceMap() With {.Root = New SpaceFolder() With {.Name = IO.Path.GetFullPath(rootPath)}}
        Dim largest As New PriorityQueue(Of SpaceFile, Long)()
        ' Parents come before their children, so one backwards pass adds the totals up.
        Dim all As New List(Of SpaceFolder)() From {map.Root}
        Dim pending As New Stack(Of SpaceFolder)()
        pending.Push(map.Root)
        While pending.Count > 0
            If cancel.IsCancellationRequested Then Exit While
            Dim folder = pending.Pop()
            ListFolder(folder, map, largest, all, pending, progress, cancel)
        End While
        If cancel.IsCancellationRequested Then
            map.Cancelled = True
            For Each folder In pending
                folder.Incomplete = True
            Next
        End If
        For i = all.Count - 1 To 1 Step -1
            Dim node = all(i)
            node.Parent.Bytes += node.Bytes
            node.Parent.Files += node.Files
            node.Parent.CloudBytes += node.CloudBytes
            node.Parent.CloudFiles += node.CloudFiles
            If node.Incomplete Then node.Parent.Incomplete = True
        Next
        While largest.Count > 0
            map.Largest.Add(largest.Dequeue())
        End While
        map.Largest.Reverse()
        Return map
    End Function

    Private Shared Sub ListFolder(folder As SpaceFolder, map As SpaceMap, largest As PriorityQueue(Of SpaceFile, Long),
                           all As List(Of SpaceFolder), pending As Stack(Of SpaceFolder), progress As SpaceProgress,
                           cancel As CancellationToken)
        Dim data As FindData = Nothing
        Dim handle = FindFirstFileEx(LongPath(IO.Path.Combine(folder.FullPath, "*")), 1, data, 0, IntPtr.Zero, 2)
        If handle = New IntPtr(-1) Then
            Dim failure = Marshal.GetLastWin32Error()
            ' An empty drive root has no "." entry and answers "file not found".
            If failure <> 2 Then
                folder.Unreadable = True
                folder.Incomplete = True
                map.Skipped += 1
            End If
            Return
        End If
        Dim files = 0L
        Dim bytes = 0L
        Try
            Do
                If cancel.IsCancellationRequested Then
                    folder.Incomplete = True
                    Exit Do
                End If
                Dim name = data.FileName
                If name = "." OrElse name = ".." Then Continue Do
                If (data.Attributes And AttrReparsePoint) <> 0UI AndAlso Not IsDataReparseTag(data.Reserved0) Then Continue Do
                If (data.Attributes And AttrDirectory) <> 0UI Then
                    Dim child As New SpaceFolder() With {.Name = name, .Parent = folder}
                    folder.Folders.Add(child)
                    all.Add(child)
                    pending.Push(child)
                    Continue Do
                End If
                Dim size = (CLng(data.SizeHigh) << 32) Or CLng(data.SizeLow)
                Dim cloud = (data.Attributes And AttrCloudOnly) <> 0UI
                files += 1
                bytes += size
                If cloud Then
                    folder.CloudFiles += 1
                    folder.CloudBytes += size
                End If
                Dim smallest As SpaceFile = Nothing
                Dim smallestSize = 0L
                If largest.Count < LargestKept Then
                    largest.Enqueue(New SpaceFile() With {.Name = name, .Folder = folder, .Bytes = size, .CloudOnly = cloud}, size)
                ElseIf largest.TryPeek(smallest, smallestSize) AndAlso size > smallestSize Then
                    largest.DequeueEnqueue(New SpaceFile() With {.Name = name, .Folder = folder, .Bytes = size, .CloudOnly = cloud}, size)
                End If
            Loop While FindNextFile(handle, data)
        Finally
            FindClose(handle)
        End Try
        folder.Files += files
        folder.Bytes += bytes
        progress?.Add(files, bytes)
    End Sub

    Private Shared Function LongPath(path As String) As String
        If path.StartsWith("\\?\", StringComparison.Ordinal) Then Return path
        If path.StartsWith("\\", StringComparison.Ordinal) Then Return "\\?\UNC\" & path.Substring(2)
        Return "\\?\" & path
    End Function

    <StructLayout(LayoutKind.Sequential, Pack:=4, CharSet:=CharSet.Unicode)>
    Private Structure FindData
        Public Attributes As UInteger
        Public Created As Long
        Public Accessed As Long
        Public Written As Long
        Public SizeHigh As UInteger
        Public SizeLow As UInteger
        Public Reserved0 As UInteger
        Public Reserved1 As UInteger
        <MarshalAs(UnmanagedType.ByValTStr, SizeConst:=260)> Public FileName As String
        <MarshalAs(UnmanagedType.ByValTStr, SizeConst:=14)> Public ShortName As String
    End Structure

    ' FILETIME is 4-byte aligned in WIN32_FIND_DATA, so the three times must not be padded to 8.
    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, EntryPoint:="FindFirstFileExW", SetLastError:=True)>
    Private Shared Function FindFirstFileEx(fileName As String, infoLevel As Integer, <Out> ByRef data As FindData,
                                     searchOp As Integer, filter As IntPtr, flags As Integer) As IntPtr
    End Function

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, EntryPoint:="FindNextFileW", SetLastError:=True)>
    Private Shared Function FindNextFile(handle As IntPtr, <Out> ByRef data As FindData) As Boolean
    End Function

    <DllImport("kernel32.dll")>
    Private Shared Function FindClose(handle As IntPtr) As Boolean
    End Function

End Class

' Sort order for folders inside the Disk space window (FILEDO-1221).
Friend Enum SpaceSort
    Size = 0
    Growth = 1
End Enum

' Comparison of one folder against the previous kept look from `filedo sizes --json` (FILEDO-0954, FILEDO-1221).
Friend NotInheritable Class SpaceFolderGrowth
    Public Change As String = ""
    Public PreviousBytes As Long?
    Public ChangeBytes As Long?
    Public AtLeast As Boolean

    Public ReadOnly Property IsUnreadable As Boolean
        Get
            Return String.Equals(Change, "unreadable", StringComparison.OrdinalIgnoreCase)
        End Get
    End Property

    Public ReadOnly Property HasNumber As Boolean
        Get
            Return Not IsUnreadable AndAlso ChangeBytes.HasValue
        End Get
    End Property
End Class

' Growth summary and per-folder deltas returned by `filedo sizes --depth 3 --json`.
Friend NotInheritable Class SpaceGrowth
    Public Const DefaultDepth As Integer = 3

    Public Available As Boolean
    Public FirstLookKept As Boolean
    Public KeptAt As DateTimeOffset?
    Public Since As DateTimeOffset?
    Public ComparedDepth As Integer
    Public GrownCount As Integer
    Public ShrunkCount As Integer
    Public TotalChange As String = ""
    Public TotalChangeBytes As Long?
    Public Failed As Boolean
    Public Cancelled As Boolean
    Public ReadOnly NotCompared As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
    Public ReadOnly Folders As New Dictionary(Of String, SpaceFolderGrowth)(StringComparer.OrdinalIgnoreCase)

    Public Shared Function NormalizeRelPath(raw As String) As String
        If String.IsNullOrWhiteSpace(raw) Then Return ""
        Return raw.Replace("\"c, "/"c).Trim("/"c)
    End Function

    Public Function Lookup(folder As SpaceFolder) As SpaceFolderGrowth
        If folder Is Nothing OrElse folder.Parent Is Nothing Then Return Nothing
        ' A folder the scan could not read must never show a growth number.
        If folder.Unreadable Then Return New SpaceFolderGrowth() With {.Change = "unreadable"}
        Dim rel = NormalizeRelPath(folder.RelativePath)
        If NotCompared.Contains(rel) Then Return New SpaceFolderGrowth() With {.Change = "unreadable"}
        Dim entry As SpaceFolderGrowth = Nothing
        If Folders.TryGetValue(rel, entry) Then
            If entry.IsUnreadable Then Return New SpaceFolderGrowth() With {.Change = "unreadable"}
            Return entry
        End If
        Return Nothing
    End Function

    Public Shared Function BuildArgs(root As String, keepLook As Boolean, Optional depth As Integer = DefaultDepth) As String()
        Dim args As New List(Of String) From {
            "sizes",
            "--depth",
            Math.Max(1, depth).ToString(CultureInfo.InvariantCulture),
            "--json"
        }
        If Not keepLook Then args.Add("nohist")
        args.Add("--")
        args.Add(root)
        Return args.ToArray()
    End Function

    Public Shared Function SortFolders(folders As IEnumerable(Of SpaceFolder), growth As SpaceGrowth,
                                       sortBy As SpaceSort, descending As Boolean) As List(Of SpaceFolder)
        Dim list = If(folders Is Nothing, New List(Of SpaceFolder)(), folders.ToList())
        If sortBy = SpaceSort.Growth Then
            list.Sort(Function(a, b) CompareByGrowth(a, b, growth, descending))
        Else
            list.Sort(Function(a, b) CompareBySize(a, b, descending))
        End If
        Return list
    End Function

    Private Shared Function CompareBySize(a As SpaceFolder, b As SpaceFolder, descending As Boolean) As Integer
        Dim cmp = If(descending, b.Bytes.CompareTo(a.Bytes), a.Bytes.CompareTo(b.Bytes))
        If cmp <> 0 Then Return cmp
        Return StringComparer.OrdinalIgnoreCase.Compare(a.Name, b.Name)
    End Function

    Private Shared Function CompareByGrowth(a As SpaceFolder, b As SpaceFolder, growth As SpaceGrowth,
                                            descending As Boolean) As Integer
        Dim ga = If(growth, Nothing)?.Lookup(a)
        Dim gb = If(growth, Nothing)?.Lookup(b)
        Dim hasA = ga IsNot Nothing AndAlso ga.HasNumber
        Dim hasB = gb IsNot Nothing AndAlso gb.HasNumber
        ' Folders without a comparable growth number stay at the bottom in either direction.
        If hasA <> hasB Then Return If(hasA, -1, 1)
        If hasA Then
            Dim da = ga.ChangeBytes.Value
            Dim db = gb.ChangeBytes.Value
            Dim cmp = If(descending, db.CompareTo(da), da.CompareTo(db))
            If cmp <> 0 Then Return cmp
        End If
        Return CompareBySize(a, b, True)
    End Function

    Public Shared Function ParseJson(jsonText As String) As SpaceGrowth
        If String.IsNullOrWhiteSpace(jsonText) Then Return New SpaceGrowth() With {.Failed = True}
        Dim payload = ExtractJsonLine(jsonText)
        If payload Is Nothing Then Return New SpaceGrowth() With {.Failed = True}
        Try
            Using doc = JsonDocument.Parse(payload)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object Then Return New SpaceGrowth() With {.Failed = True}
                Dim status = JsonString(root, "status")
                Dim exitCode = JsonInt(root, "exitCode", 0)
                If String.Equals(status, "stopped", StringComparison.OrdinalIgnoreCase) OrElse exitCode = 16 Then
                    Return New SpaceGrowth() With {.Cancelled = True}
                End If
                Dim data As JsonElement
                If Not root.TryGetProperty("data", data) OrElse data.ValueKind <> JsonValueKind.Object Then
                    Return New SpaceGrowth() With {.Failed = True}
                End If

                Dim result As New SpaceGrowth()
                Dim atLeast As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
                Dim growthEl As JsonElement
                If data.TryGetProperty("growth", growthEl) AndAlso growthEl.ValueKind = JsonValueKind.Object Then
                    Dim available = JsonBool(growthEl, "available")
                    If Not available Then
                        Dim kept = JsonTime(growthEl, "keptAt")
                        If kept.HasValue Then
                            result.FirstLookKept = True
                            result.KeptAt = kept
                        End If
                        Return result
                    End If

                    result.Available = True
                    result.Since = JsonTime(growthEl, "since")
                    result.ComparedDepth = JsonInt(growthEl, "comparedDepth", DefaultDepth)
                    result.GrownCount = JsonInt(growthEl, "grownCount", 0)
                    result.ShrunkCount = JsonInt(growthEl, "shrunkCount", 0)
                    result.TotalChange = JsonString(growthEl, "totalChange").ToLowerInvariant()
                    If Not String.Equals(result.TotalChange, "unreadable", StringComparison.OrdinalIgnoreCase) Then
                        result.TotalChangeBytes = JsonNullableLong(growthEl, "totalChangeBytes")
                    End If

                    Dim skippedEl As JsonElement
                    If growthEl.TryGetProperty("notCompared", skippedEl) AndAlso skippedEl.ValueKind = JsonValueKind.Array Then
                        For Each item In skippedEl.EnumerateArray()
                            If item.ValueKind <> JsonValueKind.String Then Continue For
                            Dim norm = NormalizeRelPath(item.GetString())
                            If norm.Length > 0 Then result.NotCompared.Add(norm)
                        Next
                    End If

                    CollectAtLeast(growthEl, "grown", atLeast)
                    CollectAtLeast(growthEl, "shrunk", atLeast)
                End If

                If result.Available Then
                    Dim foldersEl As JsonElement
                    If data.TryGetProperty("folders", foldersEl) AndAlso foldersEl.ValueKind = JsonValueKind.Array Then
                        For Each item In foldersEl.EnumerateArray()
                            If item.ValueKind <> JsonValueKind.Object Then Continue For
                            Dim norm = NormalizeRelPath(JsonString(item, "path"))
                            If norm.Length = 0 Then Continue For
                            Dim change = JsonString(item, "change").Trim().ToLowerInvariant()
                            If change.Length = 0 Then Continue For
                            If String.Equals(change, "unreadable", StringComparison.OrdinalIgnoreCase) OrElse
                               result.NotCompared.Contains(norm) Then
                                result.Folders(norm) = New SpaceFolderGrowth() With {.Change = "unreadable"}
                            Else
                                result.Folders(norm) = New SpaceFolderGrowth() With {
                                    .Change = change,
                                    .PreviousBytes = JsonNullableLong(item, "previousBytes"),
                                    .ChangeBytes = JsonNullableLong(item, "changeBytes"),
                                    .AtLeast = atLeast.Contains(norm)
                                }
                            End If
                        Next
                    End If
                End If
                Return result
            End Using
        Catch
            Return New SpaceGrowth() With {.Failed = True}
        End Try
    End Function

    ' compareBefore is the start of the run the window was opened from, so that run
    ' is not compared with its own look (FILEDO-0954).
    Public Shared Function Query(exe As String, root As String, keepLook As Boolean, cancel As CancellationToken,
                                 Optional report As Action(Of String, Exception) = Nothing,
                                 Optional compareBefore As DateTime? = Nothing) As SpaceGrowth
        If cancel.IsCancellationRequested Then Return New SpaceGrowth() With {.Cancelled = True}
        If String.IsNullOrWhiteSpace(exe) Then Return New SpaceGrowth() With {.Failed = True}
        Try
            Dim info As New ProcessStartInfo(exe) With {
                .UseShellExecute = False,
                .CreateNoWindow = True,
                .RedirectStandardInput = True,
                .RedirectStandardOutput = True,
                .RedirectStandardError = True,
                .StandardOutputEncoding = New UTF8Encoding(False),
                .StandardErrorEncoding = New UTF8Encoding(False),
                .WorkingDirectory = Path.GetTempPath()
            }
            For Each a In BuildArgs(root, keepLook, DefaultDepth)
                info.ArgumentList.Add(a)
            Next
            If compareBefore.HasValue Then
                info.Environment("FILEDO_SIZES_BEFORE") = compareBefore.Value.ToString("o", CultureInfo.InvariantCulture)
            End If
            Using process = System.Diagnostics.Process.Start(info)
                If process Is Nothing Then Return New SpaceGrowth() With {.Failed = True}
                process.StandardInput.Close()
                Using cancel.Register(Sub() TryKill(process))
                    Dim stderrTask = process.StandardError.ReadToEndAsync()
                    Dim stdout = process.StandardOutput.ReadToEnd()
                    Try
                        stderrTask.GetAwaiter().GetResult()
                    Catch
                    End Try
                    process.WaitForExit()
                    If cancel.IsCancellationRequested Then Return New SpaceGrowth() With {.Cancelled = True}
                    ' Do not require ExitCode 0: unreadable subfolders exit non-zero while still emitting valid JSON.
                    Return ParseJson(stdout)
                End Using
            End Using
        Catch ex As Exception
            If cancel.IsCancellationRequested Then Return New SpaceGrowth() With {.Cancelled = True}
            report?.Invoke("compare folder sizes with the previous look", ex)
            Return New SpaceGrowth() With {.Failed = True}
        End Try
    End Function

    Private Shared Sub TryKill(process As Process)
        Try
            If Not process.HasExited Then process.Kill(True)
        Catch
        End Try
    End Sub

    Private Shared Function ExtractJsonLine(text As String) As String
        Dim trimmed = text.Trim()
        If trimmed.StartsWith("{"c) AndAlso trimmed.EndsWith("}"c) Then Return trimmed
        Dim lines = trimmed.Split({vbCrLf, vbLf, vbCr}, StringSplitOptions.RemoveEmptyEntries)
        For i = lines.Length - 1 To 0 Step -1
            Dim candidate = lines(i).Trim()
            If candidate.StartsWith("{"c) AndAlso candidate.EndsWith("}"c) Then Return candidate
        Next
        Return Nothing
    End Function

    Private Shared Sub CollectAtLeast(growthEl As JsonElement, propertyName As String, target As HashSet(Of String))
        Dim listEl As JsonElement
        If Not growthEl.TryGetProperty(propertyName, listEl) OrElse listEl.ValueKind <> JsonValueKind.Array Then Return
        For Each item In listEl.EnumerateArray()
            If item.ValueKind <> JsonValueKind.Object Then Continue For
            If Not JsonBool(item, "atLeast") Then Continue For
            Dim norm = NormalizeRelPath(JsonString(item, "path"))
            If norm.Length > 0 Then target.Add(norm)
        Next
    End Sub

    Private Shared Function JsonString(obj As JsonElement, name As String) As String
        Dim el As JsonElement
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.String Then
            Return If(el.GetString(), "")
        End If
        Return ""
    End Function

    Private Shared Function JsonBool(obj As JsonElement, name As String) As Boolean
        Dim el As JsonElement
        If obj.TryGetProperty(name, el) Then
            If el.ValueKind = JsonValueKind.True Then Return True
            If el.ValueKind = JsonValueKind.False Then Return False
        End If
        Return False
    End Function

    Private Shared Function JsonInt(obj As JsonElement, name As String, fallback As Integer) As Integer
        Dim el As JsonElement
        Dim v As Integer
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.Number AndAlso el.TryGetInt32(v) Then
            Return v
        End If
        Return fallback
    End Function

    Private Shared Function JsonNullableLong(obj As JsonElement, name As String) As Long?
        Dim el As JsonElement
        Dim v As Long
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.Number AndAlso el.TryGetInt64(v) Then
            Return v
        End If
        Return Nothing
    End Function

    Private Shared Function JsonTime(obj As JsonElement, name As String) As DateTimeOffset?
        Dim raw = JsonString(obj, name)
        Dim parsed As DateTimeOffset
        If raw.Length > 0 AndAlso DateTimeOffset.TryParse(raw, CultureInfo.InvariantCulture, DateTimeStyles.RoundtripKind, parsed) Then
            Return parsed
        End If
        Return Nothing
    End Function

End Class
