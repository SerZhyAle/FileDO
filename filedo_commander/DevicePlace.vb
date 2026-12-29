Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading

' A published folder of another device in a panel (FILEDO-0452): "\\filedo.places\exchange\<resource id>\<inside>".
' Tabs, history, the path line and ".." work as for the other places (FILEDO-0444). The folder is read through its
' connection inside the panel's timed read, so a device that sleeps or drops gives a plain line in that panel only.
' An outside program only ever gets a temporary copy (IVirtualSource, FILEDO-0432).
Public NotInheritable Class DevicePlace
    Implements IVirtualSource

    Public Const Root As String = "\\filedo.places\exchange"
    ' The root above a linked device's folders (FILEDO-1652): "\\filedo.places\linked\<device id>" lists what it offers.
    Public Const ListRoot As String = "\\filedo.places\linked"
    Public Shared ReadOnly Current As New DevicePlace()

    Shared Sub New()
        SyncLock VirtualItems.Sources
            VirtualItems.Sources.Add(Current)
        End SyncLock
    End Sub

    Public Shared Function IsDevicePath(folder As String) As Boolean
        Return folder IsNot Nothing AndAlso folder.StartsWith(Root & "\", StringComparison.OrdinalIgnoreCase)
    End Function

    Public Shared Function PathOf(resourceId As String, Optional inner As String = "") As String
        Dim p = Root & "\" & resourceId
        Return If(String.IsNullOrEmpty(inner), p, p & "\" & inner.Replace("/"c, "\"c))
    End Function

    ' The folder's resource id and the path inside it ("/" between names, "" at its top).
    Public Shared Function Split(folder As String, ByRef resourceId As String, ByRef inner As String) As Boolean
        resourceId = Nothing
        inner = ""
        If Not IsDevicePath(folder) Then Return False
        Dim rest = folder.Substring(Root.Length + 1).Trim("\"c)
        If rest.Length = 0 Then Return False
        Dim slash = rest.IndexOf("\"c)
        resourceId = If(slash < 0, rest, rest.Substring(0, slash))
        inner = If(slash < 0, "", rest.Substring(slash + 1).Replace("\"c, "/"c))
        Return True
    End Function

    Public Function Owns(folder As String) As Boolean Implements IVirtualSource.Owns
        Return IsDevicePath(folder) OrElse IsListPath(folder)
    End Function

    ' A list of places, not a folder: nothing is written, made, renamed or deleted in it.
    Public Shared Function IsListPath(folder As String) As Boolean
        Return folder IsNot Nothing AndAlso (folder.StartsWith(ListRoot & "\", StringComparison.OrdinalIgnoreCase) OrElse
                                             String.Equals(folder, ListRoot, StringComparison.OrdinalIgnoreCase))
    End Function

    Public Shared Function ListPath(deviceId As String) As String
        Return ListRoot & "\" & deviceId
    End Function

    Private Shared Function DeviceOfList(folder As String) As String
        If Not IsListPath(folder) OrElse folder.Length <= ListRoot.Length Then Return ""
        Return folder.Substring(ListRoot.Length + 1).Split("\"c)(0)
    End Function

    ' The rows of a device's list: each offered storage under a name that is a plain, unique file name ("C:" is "C").
    Private Shared Function ListRows(deviceId As String) As List(Of Tuple(Of String, DeviceFolder))
        Dim rows As New List(Of Tuple(Of String, DeviceFolder))()
        Dim taken As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each f In DeviceSessions.FoldersOf(deviceId)
            Dim name = String.Join("_", f.Name.TrimEnd("\"c, "/"c, ":"c, " "c, "."c).Split(Path.GetInvalidFileNameChars()))
            If name.Length = 0 Then name = "_"
            name = DeviceTransfer.FreeName(name, Function(x) taken.Contains(x))
            taken.Add(name)
            rows.Add(Tuple.Create(name, f))
        Next
        Return rows
    End Function

    ' A list row's path ("<list>\<row>[\inside]") is the folder behind it; every other path stays as it is.
    Public Shared Function Resolve(folder As String) As String
        If Not IsListPath(folder) OrElse folder.Length <= ListRoot.Length Then Return folder
        Dim parts = folder.Substring(ListRoot.Length + 1).Split({"\"c}, 3, StringSplitOptions.RemoveEmptyEntries)
        If parts.Length < 2 Then Return folder
        Dim row = ListRows(parts(0)).FirstOrDefault(Function(r) String.Equals(r.Item1, parts(1), StringComparison.OrdinalIgnoreCase))
        If row Is Nothing Then Return folder
        Return PathOf(row.Item2.ResourceId, If(parts.Length > 2, parts(2), ""))
    End Function

    ' ".." from the top of a linked device's folder leads back to its list; cursor gets the row left.
    Public Shared Function ListAbove(folder As String, ByRef cursor As String) As String
        cursor = Nothing
        Dim id As String = Nothing, inner As String = Nothing
        If Not Split(folder, id, inner) OrElse inner.Length > 0 Then Return Nothing
        Dim f = DeviceSessions.FolderOf(id)
        If f Is Nothing OrElse LinkedDevices.Find(f.DeviceId) Is Nothing Then Return Nothing
        cursor = ListRows(f.DeviceId).FirstOrDefault(Function(r) r.Item2.ResourceId = id)?.Item1
        Return ListPath(f.DeviceId)
    End Function

    ' The list of what a device offers; no "..", it is a root.
    Private Shared Function ReadList(folder As String, token As CancellationToken) As FolderReader.Result
        Dim watch = Stopwatch.StartNew()
        Dim items As New List(Of PanelItem)()
        Dim deviceId = DeviceOfList(folder)
        If deviceId.Length = 0 Then Return New FolderReader.Result(folder, items, 3, watch.Elapsed)
        Try
            DeviceSessions.ReadFoldersAsync(token).GetAwaiter().GetResult()
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Return Nothing
        Catch ex As DeviceFailure
            If ex.Device.Length = 0 Then ex.Device = If(LinkedDevices.Find(deviceId)?.Name, "")
            Return New FolderReader.Result(folder, items, 2, watch.Elapsed) With {.Problem = ex.Words(Nothing)}
        End Try
        For Each row In ListRows(deviceId)
            items.Add(New PanelItem(row.Item1, 0, DateTime.MinValue, True, FileAttributes.Directory))
        Next
        Return New FolderReader.Result(folder, items, 0, watch.Elapsed)
    End Function

    ' The device's name and the folder's, as every line shows them (FILEDO-1863): never an internal id.
    Public Shared Function Caption(folder As String) As String
        If Not IsListPath(folder) AndAlso Not IsDevicePath(folder) Then Return If(folder, "")
        Return String.Join(" \ ", Parts(folder).Select(Function(p) p.Item1))
    End Function

    ' The path line's parts of a device place: what each shows and where it leads.
    Public Shared Function Parts(folder As String) As List(Of Tuple(Of String, String))
        Dim result As New List(Of Tuple(Of String, String))()
        Dim unknown = ExchangeTexts.T("exch.devices")
        If IsListPath(folder) Then
            Dim deviceId = DeviceOfList(folder)
            result.Add(Tuple.Create(If(LinkedDevices.CaptionOf(deviceId), If(DeviceSessions.FoldersOf(deviceId).FirstOrDefault()?.DeviceName, unknown)), folder))
            Return result
        End If
        Dim id As String = Nothing, inner As String = Nothing
        If Not Split(folder, id, inner) Then Return result
        Dim f = DeviceSessions.FolderOf(id)
        If f Is Nothing Then
            result.Add(Tuple.Create(unknown, PathOf(id)))
        Else
            Dim linked = LinkedDevices.CaptionOf(f.DeviceId)
            result.Add(Tuple.Create(If(linked, f.DeviceName), If(linked Is Nothing, PathOf(id), ListPath(f.DeviceId))))
            result.Add(Tuple.Create(f.Name.TrimEnd("\"c, "/"c), PathOf(id)))
        End If
        Dim at = ""
        For Each segment In inner.Split({"/"c}, StringSplitOptions.RemoveEmptyEntries)
            at = If(at.Length = 0, segment, at & "/" & segment)
            result.Add(Tuple.Create(segment, PathOf(id, at)))
        Next
        Return result
    End Function

    ' The linked device a place belongs to; Nothing when it is no device place or the folder is not known.
    Public Shared Function DeviceIdOf(folder As String) As String
        If IsListPath(folder) Then Return DeviceOfList(folder)
        Dim id As String = Nothing, inner As String = Nothing
        If Not Split(folder, id, inner) Then Return Nothing
        Return DeviceSessions.FolderOf(id)?.DeviceId
    End Function

    Public Shared Function Read(folder As String, token As CancellationToken) As FolderReader.Result
        If IsListPath(folder) Then Return ReadList(folder, token)
        Dim watch = Stopwatch.StartNew()
        Dim items As New List(Of PanelItem)() From {PanelItem.Parent()}
        Dim id As String = Nothing, inner As String = Nothing
        If Not Split(folder, id, inner) Then Return New FolderReader.Result(folder, items, 3, watch.Elapsed)
        Try
            Dim rows = DeviceSessions.Run(id, Function(c) c.List(inner), token)
            For Each r In rows
                items.Add(New PanelItem(r.Name, r.Size, r.Modified, r.IsFolder, If(r.IsFolder, FileAttributes.Directory, FileAttributes.Normal)))
            Next
            Return New FolderReader.Result(folder, items, 0, watch.Elapsed)
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Return Nothing
        Catch ex As DeviceFailure
            Return New FolderReader.Result(folder, items, 2, watch.Elapsed) With {
                .Problem = ex.Words(Nothing),
                .NeedsPin = ex.Kind = DeviceFailureKind.PinNeeded OrElse ex.Kind = DeviceFailureKind.WrongPin
            }
        End Try
    End Function

    ' One item into target (a file, or a folder with what it holds); the copy's path, or Nothing.
    Public Function CopyOut(folder As String, name As String, target As String) As String Implements IVirtualSource.CopyOut
        Dim id As String = Nothing, inner As String = Nothing
        If Not Split(folder, id, inner) Then Return Nothing
        Dim transfer As New DeviceTransfer()
        Dim ok = transfer.CopyOut(id, inner, {name}, target, False, CancellationToken.None)
        Dim local = Path.Combine(target, name)
        If Not ok Then Throw New IOException(String.Join("; ", transfer.Problems))
        Return If(File.Exists(local) OrElse Directory.Exists(local), local, Nothing)
    End Function
End Class

' A copy or a move between a device folder and a folder of this PC, as one job: file by file with byte progress and
' a stop. A file arrives under a temporary name and takes its own only when whole, next to what is there (a clash
' keeps both: "name (2).ext"); a moved item's source goes only after the whole item arrived. A connection that
' drops ends the job: Copied names what came through, Unfinished what did not.
Public NotInheritable Class DeviceTransfer
    Public Const PartSuffix As String = ".filedo-part"

    Public Property Done As Integer
    Public Property Total As Integer
    Public Property BytesDone As Long
    Public Property BytesTotal As Long
    Public ReadOnly Property Problems As New List(Of String)()
    Public ReadOnly Property Copied As New List(Of String)()
    Public ReadOnly Property Unfinished As New List(Of String)()
    ' The connection ended the job (its plain words are the first problem).
    Public Property Broke As DeviceFailure
    Public Event Progressed As EventHandler

    Friend Sub Tick()
        RaiseEvent Progressed(Me, EventArgs.Empty)
    End Sub

    ' "name (2).ext" .. the first name free by exists.
    Public Shared Function FreeName(name As String, exists As Func(Of String, Boolean)) As String
        If Not exists(name) Then Return name
        Dim stem = Path.GetFileNameWithoutExtension(name)
        Dim ext = Path.GetExtension(name)
        For n = 2 To 9999
            Dim candidate = stem & " (" & n & ")" & ext
            If Not exists(candidate) Then Return candidate
        Next
        Return stem & " (" & Guid.NewGuid().ToString("N").Substring(0, 6) & ")" & ext
    End Function

    Private Function Stop_(failure As DeviceFailure, items As IEnumerable(Of String)) As Boolean
        Broke = failure
        Problems.Add(failure.Words(Nothing))
        Unfinished.AddRange(items)
        Return False
    End Function

    ' An SFTP filename must also be a single usable Windows filename before it can become a local path.
    Friend Shared Function LocalName(name As String) As String
        If String.IsNullOrEmpty(name) OrElse name = "." OrElse name = ".." OrElse
           name.IndexOfAny(Path.GetInvalidFileNameChars()) >= 0 OrElse name.EndsWith(".", StringComparison.Ordinal) OrElse
           name.EndsWith(" ", StringComparison.Ordinal) Then Throw New DeviceFailure(DeviceFailureKind.Denied)
        Dim stem = name.Split("."c)(0).TrimEnd().ToUpperInvariant()
        If stem = "CON" OrElse stem = "PRN" OrElse stem = "AUX" OrElse stem = "NUL" OrElse
           (stem.Length = 4 AndAlso (stem.StartsWith("COM", StringComparison.Ordinal) OrElse stem.StartsWith("LPT", StringComparison.Ordinal)) AndAlso
            "123456789¹²³".Contains(stem(3))) Then Throw New DeviceFailure(DeviceFailureKind.Denied)
        Return name
    End Function

    ' Out of the device folder into destination (made when missing).
    Public Function CopyOut(resourceId As String, inner As String, names As IList(Of String), destination As String,
                            move As Boolean, token As CancellationToken, Optional receive As Func(Of String, Boolean) = Nothing) As Boolean
        Dim plans As New List(Of Tuple(Of String, List(Of Tuple(Of String, String, Long)), List(Of String), Boolean))()
        Try
            Directory.CreateDirectory(destination)
            Dim here = DeviceSessions.Run(resourceId, Function(c) c.List(inner), token)
            For Each n In names
                token.ThrowIfCancellationRequested()
                Dim item = here.FirstOrDefault(Function(i) String.Equals(i.Name, n, StringComparison.Ordinal))
                If item Is Nothing Then
                    Problems.Add(n & ": " & ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.NotFound)))
                    Unfinished.Add(n)
                    Continue For
                End If
                LocalName(n)
                Dim files As New List(Of Tuple(Of String, String, Long))()
                Dim folders As New List(Of String)()
                Dim entry = DevicePaths.Join(inner, n)
                If item.IsFolder Then
                    Dim local = Path.Combine(destination, n)
                    folders.Add(local)
                    Walk(resourceId, entry, local, files, folders, token)
                Else
                    files.Add(Tuple.Create(entry, Path.Combine(destination, n), item.Size))
                End If
                plans.Add(Tuple.Create(n, files, folders, item.IsFolder))
            Next
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Unfinished.AddRange(names.Where(Function(n) Not Unfinished.Contains(n)))
            Return False
        Catch ex As DeviceFailure
            Return Stop_(ex, names.Where(Function(n) Not Unfinished.Contains(n)))
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Return Stop_(New DeviceFailure(DeviceFailureKind.Denied), names.Where(Function(n) Not Unfinished.Contains(n)))
        End Try
        Total = plans.Sum(Function(p) p.Item2.Count)
        BytesTotal = plans.Sum(Function(p) p.Item2.Sum(Function(f) f.Item3))
        For i = 0 To plans.Count - 1
            Dim plan = plans(i)
            If token.IsCancellationRequested Then
                Unfinished.AddRange(plans.Skip(i).Select(Function(p) p.Item1))
                Return False
            End If
            Dim whole = True
            Try
                For Each folder In plan.Item3
                    Directory.CreateDirectory(folder)
                    If (File.GetAttributes(folder) And FileAttributes.ReparsePoint) <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied)
                Next
                For Each f In plan.Item2
                    If token.IsCancellationRequested Then Exit For
                    If Not Fetch(resourceId, f.Item1, f.Item2, f.Item3, token) Then whole = False
                Next
                ' A bridge to another virtual place may delete the source only after that place accepted the whole item.
                If whole AndAlso Not token.IsCancellationRequested AndAlso receive IsNot Nothing Then
                    whole = receive(Path.Combine(destination, plan.Item1))
                End If
            Catch ex As DeviceFailure When ex.IsTransport OrElse ex.Kind = DeviceFailureKind.SignIn
                Return Stop_(ex, plans.Skip(i).Select(Function(p) p.Item1))
            Catch ex As DeviceFailure
                Problems.Add(plan.Item1 & ": " & ex.Words(Nothing))
                whole = False
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                Problems.Add(plan.Item1 & ": " & ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Denied)))
                whole = False
            Catch ex As OperationCanceledException When token.IsCancellationRequested
                whole = False
            End Try
            If token.IsCancellationRequested Then
                Unfinished.AddRange(plans.Skip(i).Select(Function(p) p.Item1))
                Return False
            End If
            If Not whole Then
                Unfinished.Add(plan.Item1)
                Continue For
            End If
            If move Then
                Try
                    ' Delete only the entries copied by this job. A newly arrived file keeps its folder from being removed.
                    For Each f In plan.Item2
                        DeleteOne(resourceId, f.Item1, False, token)
                    Next
                    For Each folder In plan.Item3.AsEnumerable().Reverse()
                        DeleteOne(resourceId, DevicePaths.Join(inner, Path.GetRelativePath(destination, folder)), True, token)
                    Next
                Catch ex As DeviceFailure
                    Problems.Add(plan.Item1 & ": " & ex.Words(Nothing))
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                    Problems.Add(plan.Item1 & ": " & ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Denied)))
                End Try
            End If
        Next
        Return Problems.Count = 0 AndAlso Unfinished.Count = 0
    End Function

    Private Sub Walk(resourceId As String, entry As String, local As String, files As List(Of Tuple(Of String, String, Long)),
                     folders As List(Of String), token As CancellationToken)
        For Each r In DeviceSessions.Run(resourceId, Function(c) c.List(entry), token)
            token.ThrowIfCancellationRequested()
            LocalName(r.Name)
            Dim child = DevicePaths.Join(entry, r.Name)
            If r.IsFolder Then
                folders.Add(Path.Combine(local, r.Name))
                Walk(resourceId, child, Path.Combine(local, r.Name), files, folders, token)
            Else
                files.Add(Tuple.Create(child, Path.Combine(local, r.Name), r.Size))
            End If
        Next
    End Sub

    ' One file down: into a uniquely owned temporary file, then under a free name.
    Private Function Fetch(resourceId As String, entry As String, local As String, expectedBytes As Long, token As CancellationToken) As Boolean
        Dim part = Path.Combine(Path.GetDirectoryName(local), Guid.NewGuid().ToString("N") & PartSuffix)
        Dim ownsPart = False
        Dim before = BytesDone
        Try
            Using output = New FileStream(part, FileMode.CreateNew, FileAccess.Write, FileShare.None)
                ownsPart = True
                DeviceSessions.Run(Of Boolean)(resourceId,
                    Function(c)
                        c.Download(entry, output, Sub(n)
                                                      BytesDone = before + n
                                                      Tick()
                                                  End Sub, token)
                        Return True
                    End Function, token, canRepeat:=False)
                If output.Length <> expectedBytes Then Throw New DeviceFailure(DeviceFailureKind.Failed)
            End Using
            token.ThrowIfCancellationRequested()
            Dim folder = Path.GetDirectoryName(local)
            Dim name = FreeName(Path.GetFileName(local), Function(x) File.Exists(Path.Combine(folder, x)) OrElse Directory.Exists(Path.Combine(folder, x)))
            File.Move(part, Path.Combine(folder, name))
            Done += 1
            Copied.Add(entry)
            Tick()
            Return True
        Catch ex As DeviceFailure When Not ex.IsTransport AndAlso ex.Kind <> DeviceFailureKind.SignIn
            Problems.Add(Path.GetFileName(local) & ": " & ex.Words(Nothing))
            Return False
        Catch ex As IOException
            Problems.Add(Path.GetFileName(local) & ": " & ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Failed)))
            Return False
        Catch ex As UnauthorizedAccessException
            Problems.Add(Path.GetFileName(local) & ": " & ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Denied)))
            Return False
        Finally
            BytesDone = Math.Max(BytesDone, before)
            Try
                If ownsPart AndAlso File.Exists(part) Then File.Delete(part)
            Catch
            End Try
        End Try
    End Function

    ' Into the device folder: files, and folders made there with what they hold. A moved item's source on this PC
    ' goes only after all of it arrived.
    Public Function CopyIn(sources As IList(Of String), resourceId As String, inner As String, move As Boolean,
                           token As CancellationToken) As Boolean
        Dim plans As New List(Of Tuple(Of String, List(Of Tuple(Of String, String, Long)), List(Of String)))()
        Try
            For Each src In sources
                Dim name = Path.GetFileName(src.TrimEnd("\"c))
                Dim files As New List(Of Tuple(Of String, String, Long))()
                Dim folders As New List(Of String)()
                Dim entry = DevicePaths.Join(inner, name)
                If Directory.Exists(src) Then
                    PlanLocalFolder(src, entry, files, folders, token)
                ElseIf File.Exists(src) Then
                    If (File.GetAttributes(src) And FileAttributes.ReparsePoint) <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied)
                    files.Add(Tuple.Create(src, entry, New FileInfo(src).Length))
                Else
                    Problems.Add(name & ": " & ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.NotFound)))
                    Unfinished.Add(name)
                    Continue For
                End If
                plans.Add(Tuple.Create(src, files, folders))
            Next
        Catch ex As DeviceFailure
            Return Stop_(ex, sources.Select(Function(p) Path.GetFileName(p.TrimEnd("\"c))))
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Unfinished.AddRange(sources.Select(Function(p) Path.GetFileName(p.TrimEnd("\"c))))
            Return False
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Problems.Add(ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Denied)))
            Return False
        End Try
        Total = plans.Sum(Function(p) p.Item2.Count)
        BytesTotal = plans.Sum(Function(p) p.Item2.Sum(Function(f) f.Item3))
        For i = 0 To plans.Count - 1
            Dim plan = plans(i)
            Dim shown = Path.GetFileName(plan.Item1.TrimEnd("\"c))
            If token.IsCancellationRequested Then
                Unfinished.AddRange(plans.Skip(i).Select(Function(p) Path.GetFileName(p.Item1.TrimEnd("\"c))))
                Return False
            End If
            Dim whole = True
            Try
                For Each folder In plan.Item3
                    Dim there = DeviceSessions.Run(resourceId, Function(c) c.Stat(folder), token)
                    If there Is Nothing Then
                        DeviceSessions.Run(Of Boolean)(resourceId, Function(c)
                                                                         c.MakeFolder(folder)
                                                                         Return True
                                                                     End Function, token)
                    ElseIf Not there.IsFolder Then
                        Throw New DeviceFailure(DeviceFailureKind.Exists, folder)
                    End If
                Next
                For Each f In plan.Item2
                    If token.IsCancellationRequested Then Exit For
                    If Not Put(resourceId, f.Item1, f.Item2, f.Item3, token) Then whole = False
                Next
            Catch ex As DeviceFailure When ex.IsTransport OrElse ex.Kind = DeviceFailureKind.SignIn
                Return Stop_(ex, plans.Skip(i).Select(Function(p) Path.GetFileName(p.Item1.TrimEnd("\"c))))
            Catch ex As DeviceFailure
                Problems.Add(shown & ": " & ex.Words(Nothing))
                whole = False
            Catch ex As OperationCanceledException When token.IsCancellationRequested
                whole = False
            End Try
            If token.IsCancellationRequested Then
                Unfinished.AddRange(plans.Skip(i).Select(Function(p) Path.GetFileName(p.Item1.TrimEnd("\"c))))
                Return False
            End If
            If Not whole Then
                Unfinished.Add(shown)
                Continue For
            End If
            If move Then
                Try
                    For Each f In plan.Item2
                        token.ThrowIfCancellationRequested()
                        File.Delete(f.Item1)
                    Next
                    For Each folder In plan.Item3.AsEnumerable().Reverse()
                        token.ThrowIfCancellationRequested()
                        Dim relative = Path.GetRelativePath(DevicePaths.Join(inner, shown), folder)
                        Directory.Delete(Path.Combine(plan.Item1, relative), False)
                    Next
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                    Problems.Add(shown & ": " & ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Denied)))
                End Try
            End If
        Next
        Return Problems.Count = 0 AndAlso Unfinished.Count = 0
    End Function

    Private Shared Sub PlanLocalFolder(source As String, entry As String, files As List(Of Tuple(Of String, String, Long)),
                                       folders As List(Of String), token As CancellationToken)
        token.ThrowIfCancellationRequested()
        If (File.GetAttributes(source) And FileAttributes.ReparsePoint) <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied)
        folders.Add(entry)
        For Each item In New DirectoryInfo(source).EnumerateFileSystemInfos()
            token.ThrowIfCancellationRequested()
            If (item.Attributes And FileAttributes.ReparsePoint) <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied)
            Dim child = DevicePaths.Join(entry, item.Name)
            If TypeOf item Is DirectoryInfo Then
                PlanLocalFolder(item.FullName, child, files, folders, token)
            Else
                files.Add(Tuple.Create(item.FullName, child, DirectCast(item, FileInfo).Length))
            End If
        Next
    End Sub

    ' One file up: to a unique temporary name there, then renamed to a free name.
    Private Function Put(resourceId As String, source As String, entry As String, expectedBytes As Long, token As CancellationToken) As Boolean
        Dim parent = If(entry.Contains("/"c), entry.Substring(0, entry.LastIndexOf("/"c)), "")
        Dim part = DevicePaths.Join(parent, Guid.NewGuid().ToString("N") & PartSuffix)
        Dim before = BytesDone
        Dim sent = False
        Try
            Using input = New FileStream(source, FileMode.Open, FileAccess.Read, FileShare.Read)
                If input.Length <> expectedBytes Then Throw New DeviceFailure(DeviceFailureKind.Failed)
                DeviceSessions.Run(Of Boolean)(resourceId,
                    Function(c)
                        c.Upload(input, part, Sub(n)
                                                  BytesDone = before + n
                                                  Tick()
                                              End Sub, token)
                        Return True
                    End Function, token, canRepeat:=False)
            End Using
            sent = True
            token.ThrowIfCancellationRequested()
            Dim staged = DeviceSessions.Run(resourceId, Function(c) c.Stat(part), token)
            If staged Is Nothing OrElse staged.IsFolder OrElse staged.Size <> expectedBytes Then Throw New DeviceFailure(DeviceFailureKind.Failed)
            Dim name = FreeName(entry.Substring(entry.LastIndexOf("/"c) + 1),
                                Function(x) DeviceSessions.Run(resourceId, Function(c) c.Stat(DevicePaths.Join(parent, x)), token) IsNot Nothing)
            Dim final = DevicePaths.Join(parent, name)
            DeviceSessions.Run(Of Boolean)(resourceId, Function(c)
                                                             c.Rename(part, final)
                                                             Return True
                                                         End Function, token, canRepeat:=False)
            Done += 1
            Copied.Add(final)
            Tick()
            Return True
        Catch ex As DeviceFailure When Not ex.IsTransport AndAlso ex.Kind <> DeviceFailureKind.SignIn
            Problems.Add(Path.GetFileName(source) & ": " & ex.Words(Nothing))
            If ex.Kind <> DeviceFailureKind.Exists OrElse sent Then DropPart(resourceId, part, token)
            Return False
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            DropPart(resourceId, part, CancellationToken.None)
            Throw
        Catch ex As DeviceFailure
            ' A transport failure can leave an incomplete upload. Try to remove our temporary name on reconnect.
            DropPart(resourceId, part, CancellationToken.None)
            Throw
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Problems.Add(Path.GetFileName(source) & ": " & ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Failed)))
            If sent Then DropPart(resourceId, part, token)
            Return False
        Finally
            BytesDone = Math.Max(BytesDone, before)
        End Try
    End Function

    ' A partial upload is removed where the connection still allows it.
    Private Shared Sub DropPart(resourceId As String, part As String, token As CancellationToken)
        Try
            DeviceSessions.Run(Of Boolean)(resourceId, Function(c)
                                                             If c.Stat(part) IsNot Nothing Then c.Delete(part, False)
                                                             Return True
                                                         End Function, token, canRepeat:=False)
        Catch
        End Try
    End Sub

    ' F8 and a moved folder's source: when the device deletes to its Recycle Bin, try sending a folder as one item first;
    ' if the server refuses a non-empty folder (Failed), or when deletes are permanent, remove children first then the folder.
    Public Shared Sub DeleteTree(resourceId As String, entry As String, isFolder As Boolean, token As CancellationToken)
        If DevicePaths.Clean(entry).Length = 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied, "the folder's top")
        If isFolder Then
            Dim folder = DeviceSessions.FolderOf(resourceId)
            If folder IsNot Nothing AndAlso folder.RecycleBin Then
                Try
                    DeleteOne(resourceId, entry, True, token)
                    Return
                Catch ex As DeviceFailure When ex.Kind = DeviceFailureKind.Failed
                    ' The server cannot remove a non-empty folder as one item; fall back to child-by-child.
                End Try
            End If
            For Each r In DeviceSessions.Run(resourceId, Function(c) c.List(entry), token)
                token.ThrowIfCancellationRequested()
                If r.Name.Contains("\"c) OrElse r.Name.Contains("/"c) Then Throw New DeviceFailure(DeviceFailureKind.Denied)
                DeleteTree(resourceId, DevicePaths.Join(entry, r.Name), r.IsFolder, token)
            Next
        End If
        DeleteOne(resourceId, entry, isFolder, token)
    End Sub

    Private Shared Sub DeleteOne(resourceId As String, entry As String, isFolder As Boolean, token As CancellationToken)
        token.ThrowIfCancellationRequested()
        DeviceSessions.Run(Of Boolean)(resourceId, Function(c)
                                                         c.Delete(entry, isFolder)
                                                         Return True
                                                     End Function, token, canRepeat:=False)
    End Sub

    ' F7: a new folder below the folder's top.
    Public Shared Sub MakeFolder(resourceId As String, entry As String, token As CancellationToken)
        If DeviceSessions.Run(resourceId, Function(c) c.Stat(entry), token) IsNot Nothing Then Throw New DeviceFailure(DeviceFailureKind.Exists)
        DeviceSessions.Run(Of Boolean)(resourceId, Function(c)
                                                         c.MakeFolder(entry)
                                                         Return True
                                                     End Function, token, canRepeat:=False)
    End Sub

    ' Shift+F6 / F2: rename a file or folder in place within the same remote subfolder.
    Public Shared Sub Rename(resourceId As String, fromEntry As String, toEntry As String, token As CancellationToken)
        Dim src = DevicePaths.Clean(fromEntry)
        Dim dst = DevicePaths.Clean(toEntry)
        If src.Length = 0 OrElse dst.Length = 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied, "the folder's top")
        If String.Equals(src, dst, StringComparison.Ordinal) Then Return
        Dim srcSlash = src.LastIndexOf("/"c)
        Dim dstSlash = dst.LastIndexOf("/"c)
        Dim srcParent = If(srcSlash < 0, "", src.Substring(0, srcSlash))
        Dim dstParent = If(dstSlash < 0, "", dst.Substring(0, dstSlash))
        If Not String.Equals(srcParent, dstParent, StringComparison.Ordinal) Then
            Throw New DeviceFailure(DeviceFailureKind.Denied, "rename stays in folder")
        End If
        token.ThrowIfCancellationRequested()
        Dim caseOnly = String.Equals(src, dst, StringComparison.OrdinalIgnoreCase)
        If Not caseOnly AndAlso DeviceSessions.Run(resourceId, Function(c) c.Stat(dst), token) IsNot Nothing Then
            Throw New DeviceFailure(DeviceFailureKind.Exists)
        End If
        DeviceSessions.Run(Of Boolean)(resourceId, Function(c)
                                                         c.Rename(src, dst)
                                                         Return True
                                                     End Function, token, canRepeat:=False)
    End Sub
End Class

' A folder of this PC standing in for a device folder in the self-test (and nothing else): the same interface,
' with a "drop" switch that ends the connection after the given number of bytes, like a device that goes to sleep.
Public NotInheritable Class FolderDeviceClient
    Implements IDeviceFolderClient

    Private ReadOnly _root As String
    Private _connected As Boolean = True
    ' Bytes left before the connection drops; -1 never.
    Public Property DropAfterBytes As Long = -1
    ' True: every change answers "the folder does not allow this".
    Public Property ReadOnlyFolder As Boolean
    ' True: deleting a folder removes it with its contents as one call.
    Public Property DeletesFolderWhole As Boolean
    ' Records each Delete call as "dir:<clean>" or "file:<clean>" for self-test checks.
    Public ReadOnly Property DeleteCalls As New List(Of String)()

    Public Sub New(root As String)
        _root = Path.GetFullPath(root)
    End Sub

    Private Function FullOf(inner As String) As String
        Dim clean = DevicePaths.Clean(inner)
        Return If(clean.Length = 0, _root, Path.Combine(_root, clean.Replace("/"c, "\"c)))
    End Function

    Private Sub Alive()
        If Not _connected Then Throw New DeviceFailure(DeviceFailureKind.Dropped)
    End Sub

    Private Sub Writable()
        Alive()
        If ReadOnlyFolder Then Throw New DeviceFailure(DeviceFailureKind.Denied)
    End Sub

    Public ReadOnly Property IsConnected As Boolean Implements IDeviceFolderClient.IsConnected
        Get
            Return _connected
        End Get
    End Property

    Public Function List(inner As String) As List(Of AddonItem) Implements IDeviceFolderClient.List
        Alive()
        Dim full = FullOf(inner)
        If Not Directory.Exists(full) Then Throw New DeviceFailure(DeviceFailureKind.NotFound)
        Return New DirectoryInfo(full).EnumerateFileSystemInfos().Select(
            Function(d) New AddonItem With {.Name = d.Name, .IsFolder = (d.Attributes And FileAttributes.Directory) <> 0,
                                            .Size = If(TypeOf d Is FileInfo, DirectCast(d, FileInfo).Length, 0L), .Modified = d.LastWriteTime}).ToList()
    End Function

    Public Function Stat(inner As String) As AddonItem Implements IDeviceFolderClient.Stat
        Alive()
        Dim full = FullOf(inner)
        If Directory.Exists(full) Then Return New AddonItem With {.Name = Path.GetFileName(full), .IsFolder = True}
        If File.Exists(full) Then Return New AddonItem With {.Name = Path.GetFileName(full), .Size = New FileInfo(full).Length}
        Return Nothing
    End Function

    Private Sub Pump(source As Stream, target As Stream, progress As Action(Of Long), token As CancellationToken)
        Dim buffer(16 * 1024 - 1) As Byte
        Dim done = 0L
        Do
            token.ThrowIfCancellationRequested()
            If DropAfterBytes >= 0 AndAlso done >= DropAfterBytes Then
                _connected = False
                Throw New DeviceFailure(DeviceFailureKind.Dropped)
            End If
            Dim n = source.Read(buffer, 0, buffer.Length)
            If n <= 0 Then Exit Do
            target.Write(buffer, 0, n)
            done += n
            progress?.Invoke(done)
        Loop
    End Sub

    Public Sub Download(inner As String, target As Stream, progress As Action(Of Long), token As CancellationToken) Implements IDeviceFolderClient.Download
        Alive()
        Dim full = FullOf(inner)
        If Not File.Exists(full) Then Throw New DeviceFailure(DeviceFailureKind.NotFound)
        Using src = File.OpenRead(full)
            Pump(src, target, progress, token)
        End Using
    End Sub

    Public Sub Upload(source As Stream, inner As String, progress As Action(Of Long), token As CancellationToken) Implements IDeviceFolderClient.Upload
        Writable()
        Dim full = FullOf(inner)
        If File.Exists(full) OrElse Directory.Exists(full) Then Throw New DeviceFailure(DeviceFailureKind.Exists)
        Using dst = New FileStream(full, FileMode.CreateNew, FileAccess.Write)
            Pump(source, dst, progress, token)
        End Using
    End Sub

    Public Sub MakeFolder(inner As String) Implements IDeviceFolderClient.MakeFolder
        Writable()
        Directory.CreateDirectory(FullOf(inner))
    End Sub

    Public Sub Delete(inner As String, isFolder As Boolean) Implements IDeviceFolderClient.Delete
        Writable()
        Dim clean = DevicePaths.Clean(inner)
        If clean.Length = 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied)
        DeleteCalls.Add(If(isFolder, "dir:", "file:") & clean)
        Dim full = FullOf(inner)
        If isFolder Then
            If Not DeletesFolderWhole AndAlso Directory.Exists(full) AndAlso Directory.EnumerateFileSystemEntries(full).Any() Then
                Throw New DeviceFailure(DeviceFailureKind.Failed, "folder is not empty")
            End If
            Directory.Delete(full, DeletesFolderWhole)
        Else
            File.Delete(full)
        End If
    End Sub

    Public Sub Rename(fromInner As String, toInner As String) Implements IDeviceFolderClient.Rename
        Writable()
        If DevicePaths.Clean(fromInner).Length = 0 OrElse DevicePaths.Clean(toInner).Length = 0 Then
            Throw New DeviceFailure(DeviceFailureKind.Denied, "the folder's top")
        End If
        Dim source = FullOf(fromInner)
        Dim target = FullOf(toInner)
        Dim caseOnly = String.Equals(source, target, StringComparison.OrdinalIgnoreCase)
        If Not caseOnly AndAlso (File.Exists(target) OrElse Directory.Exists(target)) Then
            Throw New DeviceFailure(DeviceFailureKind.Exists)
        End If
        If Directory.Exists(source) Then
            If caseOnly Then
                Dim tmp = Path.Combine(Path.GetDirectoryName(source), ".ren-" & Guid.NewGuid().ToString("N"))
                Directory.Move(source, tmp)
                Directory.Move(tmp, target)
            Else
                Directory.Move(source, target)
            End If
        ElseIf File.Exists(source) Then
            File.Move(source, target)
        Else
            Throw New DeviceFailure(DeviceFailureKind.NotFound)
        End If
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        _connected = False
    End Sub
End Class
