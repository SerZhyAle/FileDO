Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Security.Cryptography
Imports System.Threading
Imports Renci.SshNet
Imports Renci.SshNet.Common

' The folders other devices of the account publish (FILEDO-0452; DEVICE-EXCHANGE sections 6, 7 and 17,
' SHARE-SESSION 1.4). The exchange kit names the folders, opens a folder's sealed access for this PC and offers a
' tunnel through the server; the SFTP client is Commander's own (FMSWIN-0916): SSH.NET, with the server's key
' pinned to the access's SHA256 fingerprint on every handshake, direct or tunnelled. A protected folder's PIN lives
' in this process's memory only, per sign-in entry and folder, and is forgotten when it is refused, at sign-out and
' at exit; it is never written to the settings, a job, a log or the registry.

' Why a device folder could not be used; Kind picks the plain words (exch.folder.fail.*).
Public Enum DeviceFailureKind
    Offline = 0
    TimedOut = 1
    SignIn = 2
    NoAccess = 3
    Unsupported = 4
    PinNeeded = 5
    WrongPin = 6
    KeyChanged = 7
    Denied = 8
    NotFound = 9
    Dropped = 10
    Exists = 11
    Failed = 12
    NotConnected = 13
    ThisPcNoKey = 14
    PeerNoKey = 15
    ProtectionKeyChanged = 16
    ServerNoE2e = 17
    PasswordRefused = 18
    Refused = 19
End Enum

Public NotInheritable Class DeviceFailure
    Inherits Exception

    Public ReadOnly Property Kind As DeviceFailureKind
    ' The name of the folder's device, "" while it is not known.
    Public Property Device As String = ""
    ' The exchange kit's reason of a refusal that has no words of its own.
    Public Property Reason As String = ""

    Public Sub New(kind As DeviceFailureKind, Optional detail As String = Nothing, Optional inner As Exception = Nothing)
        MyBase.New(If(detail, kind.ToString()), inner)
        Me.Kind = kind
    End Sub

    Public Shared Function TextKey(kind As DeviceFailureKind) As String
        Dim name = kind.ToString()
        Return "exch.folder.fail." & Char.ToLowerInvariant(name(0)) & name.Substring(1)
    End Function

    ' " {0}" is the device's name and leaves with its space when there is none; "{1}" is the reason.
    Public Function Words(lang As String) As String
        Return ExchangeTexts.T(TextKey(Kind), lang).Replace(" {0}", If(Device.Length = 0, "", " " & Device)).Replace("{1}", Reason)
    End Function

    ' A failure of the connection itself: the next request may open it again.
    Public ReadOnly Property IsTransport As Boolean
        Get
            Return Kind = DeviceFailureKind.Offline OrElse Kind = DeviceFailureKind.TimedOut OrElse Kind = DeviceFailureKind.Dropped OrElse
                   Kind = DeviceFailureKind.NotConnected
        End Get
    End Property
End Class

' One published folder of another device, as the account's list names it.
Public NotInheritable Class DeviceFolder
    Public Property ResourceId As String = ""
    Public Property DeviceId As String = ""
    Public Property DeviceName As String = ""
    Public Property Name As String = ""
    Public Property IsOnline As Boolean
    Public Property RequiresPin As Boolean
    ' False when the folder is protected in a way this Commander cannot open: it stays listed, it does not open.
    Public Property CanOpen As Boolean = True
    ' True when the device declares that deleting a file under this root moves it to its Recycle Bin (DEVICE-EXCHANGE 1.49 JI).
    Public Property RecycleBin As Boolean

    Public Shared Function FromKit(r As ExchangeKitResource) As DeviceFolder
        Return New DeviceFolder With {.ResourceId = If(r.ResourceId, ""), .DeviceId = If(r.DeviceId, ""), .DeviceName = If(r.DeviceName, ""),
                                      .Name = If(r.Name, ""), .IsOnline = r.IsOnline, .RequiresPin = r.RequiresPin, .CanOpen = r.CanOpen,
                                      .RecycleBin = r.RecycleBin}
    End Function
End Class

' How to reach one folder: the values of the kit's sealed access (in memory only).
Public NotInheritable Class DeviceFolderAccess
    Public Property Hosts As IReadOnlyList(Of String) = Array.Empty(Of String)()
    Public Property Port As Integer
    Public Property Username As String = ""
    Public Property Password As String = ""
    Public Property Fingerprint As String = ""
    Public Property RootPath As String = "/"
    Public Property RequiresPin As Boolean
    Private _kit As ExchangeKitAccess

    Public Shared Function FromKit(a As ExchangeKitAccess) As DeviceFolderAccess
        Return New DeviceFolderAccess With {.Hosts = If(a.Hosts, Array.Empty(Of String)()), .Port = a.Port, .Username = If(a.Username, ""),
                                            .Password = If(a.Password, ""), .Fingerprint = If(a.HostKeyFingerprint, ""),
                                            .RootPath = If(String.IsNullOrEmpty(a.RootPath), "/", a.RootPath), .RequiresPin = a.RequiresPin, ._kit = a}
    End Function

    ' The answers to a protected folder's three prompts (DEVICE-EXCHANGE 17): the kit's rule when the access came from
    ' it, the same rule otherwise. Nothing for any other prompts: no secret goes to an unknown question.
    Public Function AnswerPinPrompts(prompts As IReadOnlyList(Of String), pin As String) As IReadOnlyList(Of String)
        If _kit IsNot Nothing Then Return _kit.AnswerPinPrompts(prompts, pin)
        If Not RequiresPin OrElse String.IsNullOrEmpty(pin) OrElse prompts Is Nothing Then Return Nothing
        If Not prompts.SequenceEqual({"Resource", "Password", "PIN"}, StringComparer.Ordinal) Then Return Nothing
        Return New String() {RootPath.Trim("/"c).Split("/"c)(0), Password, pin}
    End Function

    Public Overrides Function ToString() As String
        Return "DeviceFolderAccess"
    End Function
End Class

' What Commander does in a device folder. Paths are "/"-separated inside the folder, "" at its top; nothing leaves it.
Public Interface IDeviceFolderClient
    Inherits IDisposable
    ReadOnly Property IsConnected As Boolean
    Function List(inner As String) As List(Of AddonItem)
    ' Nothing when there is nothing at that path.
    Function Stat(inner As String) As AddonItem
    Sub Download(inner As String, target As Stream, progress As Action(Of Long), token As CancellationToken)
    ' Creates a new file; refuses (DeviceFailureKind.Exists) when one is there.
    Sub Upload(source As Stream, inner As String, progress As Action(Of Long), token As CancellationToken)
    Sub MakeFolder(inner As String)
    Sub Delete(inner As String, isFolder As Boolean)
    Sub Rename(fromInner As String, toInner As String)
End Interface

Public Module DevicePaths
    ' "a/b" inside the folder; ".." or an empty part refuses (the folder's boundary).
    Public Function Clean(inner As String) As String
        Dim parts = If(inner, "").Replace("\"c, "/"c).Split("/"c, StringSplitOptions.RemoveEmptyEntries)
        If parts.Any(Function(p) p = ".." OrElse p = ".") Then Throw New DeviceFailure(DeviceFailureKind.Denied, "path leaves the folder")
        Return String.Join("/", parts)
    End Function

    Public Function Join(inner As String, name As String) As String
        Dim a = Clean(inner)
        Dim b = Clean(name)
        Return If(a.Length = 0, b, If(b.Length = 0, a, a & "/" & b))
    End Function
End Module

' A stream that reports bytes and stops on the job's token; the transfers run on the caller's thread.
Friend NotInheritable Class CountingStream
    Inherits Stream

    Private ReadOnly _inner As Stream
    Private ReadOnly _progress As Action(Of Long)
    Private ReadOnly _token As CancellationToken
    Private _count As Long

    Public Sub New(inner As Stream, progress As Action(Of Long), token As CancellationToken)
        _inner = inner
        _progress = progress
        _token = token
    End Sub

    Private Sub Moved(n As Integer)
        _token.ThrowIfCancellationRequested()
        If n <= 0 Then Return
        _count += n
        _progress?.Invoke(_count)
    End Sub

    Public Overrides Function Read(buffer() As Byte, offset As Integer, count As Integer) As Integer
        _token.ThrowIfCancellationRequested()
        Dim n = _inner.Read(buffer, offset, count)
        Moved(n)
        Return n
    End Function

    Public Overrides Sub Write(buffer() As Byte, offset As Integer, count As Integer)
        _token.ThrowIfCancellationRequested()
        _inner.Write(buffer, offset, count)
        Moved(count)
    End Sub

    Public Overrides ReadOnly Property CanRead As Boolean
        Get
            Return _inner.CanRead
        End Get
    End Property
    Public Overrides ReadOnly Property CanSeek As Boolean
        Get
            Return False
        End Get
    End Property
    Public Overrides ReadOnly Property CanWrite As Boolean
        Get
            Return _inner.CanWrite
        End Get
    End Property
    Public Overrides ReadOnly Property Length As Long
        Get
            Return _inner.Length
        End Get
    End Property
    Public Overrides Property Position As Long
        Get
            Return _count
        End Get
        Set(value As Long)
            Throw New NotSupportedException()
        End Set
    End Property
    Public Overrides Sub Flush()
        _inner.Flush()
    End Sub
    Public Overrides Function Seek(offset As Long, origin As SeekOrigin) As Long
        Throw New NotSupportedException()
    End Function
    Public Overrides Sub SetLength(value As Long)
        Throw New NotSupportedException()
    End Sub
End Class

' The SFTP client of one folder over one connection (direct or through the kit's tunnel).
Public NotInheritable Class SftpFolderClient
    Implements IDeviceFolderClient

    Public Shared Property OperationLimit As TimeSpan = TimeSpan.FromSeconds(30)

    Private ReadOnly _client As SftpClient
    Private ReadOnly _root As String

    Private Sub New(client As SftpClient, root As String)
        _client = client
        _root = "/" & root.Trim("/"c)
    End Sub

    ' "SHA256:" + the unpadded base64 of the key's SHA-256, the one form the access carries.
    Public Shared Function FingerprintOf(hostKey As Byte()) As String
        Return "SHA256:" & Convert.ToBase64String(SHA256.HashData(hostKey)).TrimEnd("="c)
    End Function

    ' An access without a fingerprint trusts no key.
    Public Shared Function KeyMatches(expected As String, hostKey As Byte()) As Boolean
        If String.IsNullOrEmpty(expected) OrElse hostKey Is Nothing Then Return False
        Return String.Equals(expected, FingerprintOf(hostKey), StringComparison.Ordinal)
    End Function

    ' Opens the folder at host:port; throws DeviceFailure (KeyChanged, WrongPin, PinNeeded, Unsupported, Offline, TimedOut).
    Public Shared Function Connect(access As DeviceFolderAccess, host As String, port As Integer, pin As String,
                                   wait As TimeSpan, token As CancellationToken) As SftpFolderClient
        If access.RequiresPin AndAlso String.IsNullOrEmpty(pin) Then Throw New DeviceFailure(DeviceFailureKind.PinNeeded)
        Dim keyRefused = False
        Dim promptsUnexpected = False
        Dim method As AuthenticationMethod
        If access.RequiresPin Then
            Dim interactive As New KeyboardInteractiveAuthenticationMethod(access.Username)
            ' Never throws here: the library raises it on its own thread. Unanswered prompts end in a refusal.
            AddHandler interactive.AuthenticationPrompt,
                Sub(s, e)
                    Dim prompts = e.Prompts.ToList()
                    Dim answers = If(prompts.Any(Function(p) p.IsEchoed), Nothing,
                                     access.AnswerPinPrompts(prompts.Select(Function(p) p.Request).ToList(), pin))
                    If answers Is Nothing OrElse answers.Count <> prompts.Count Then
                        promptsUnexpected = True
                        Return
                    End If
                    For i = 0 To prompts.Count - 1
                        prompts(i).Response = answers(i)
                    Next
                End Sub
            method = interactive
        Else
            method = New PasswordAuthenticationMethod(access.Username, access.Password)
        End If
        Dim info As New ConnectionInfo(host, port, access.Username, method) With {.Timeout = wait}
        Dim client As New SftpClient(info) With {.OperationTimeout = OperationLimit, .KeepAliveInterval = TimeSpan.FromSeconds(15)}
        AddHandler client.HostKeyReceived,
            Sub(s, e)
                e.CanTrust = KeyMatches(access.Fingerprint, e.HostKey)
                If Not e.CanTrust Then keyRefused = True
            End Sub
        Try
            Using limit = CancellationTokenSource.CreateLinkedTokenSource(token)
                limit.CancelAfter(wait + TimeSpan.FromSeconds(2))
                client.ConnectAsync(limit.Token).GetAwaiter().GetResult()
            End Using
            If Not client.IsConnected Then Throw New DeviceFailure(DeviceFailureKind.Offline)
            Return New SftpFolderClient(client, access.RootPath)
        Catch ex As Exception
            client.Dispose()
            If keyRefused Then Throw New DeviceFailure(DeviceFailureKind.KeyChanged, "host key", ex)
            If TypeOf ex Is SshAuthenticationException Then
                If promptsUnexpected Then Throw New DeviceFailure(DeviceFailureKind.Unsupported, "prompts", ex)
                Throw New DeviceFailure(If(access.RequiresPin, DeviceFailureKind.WrongPin, DeviceFailureKind.PasswordRefused), "auth", ex)
            End If
            If token.IsCancellationRequested Then Throw New OperationCanceledException(token)
            Throw Classify(ex)
        End Try
    End Function

    ' The plain class of a failure during work on an open connection.
    Public Shared Function Classify(ex As Exception) As DeviceFailure
        If TypeOf ex Is DeviceFailure Then Return DirectCast(ex, DeviceFailure)
        If TypeOf ex Is SftpPermissionDeniedException Then Return New DeviceFailure(DeviceFailureKind.Denied, ex.Message, ex)
        If TypeOf ex Is SftpPathNotFoundException Then Return New DeviceFailure(DeviceFailureKind.NotFound, ex.Message, ex)
        If TypeOf ex Is SshOperationTimeoutException OrElse TypeOf ex Is TimeoutException OrElse TypeOf ex Is OperationCanceledException Then
            Return New DeviceFailure(DeviceFailureKind.TimedOut, ex.Message, ex)
        End If
        If TypeOf ex Is SshConnectionException OrElse TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is ObjectDisposedException OrElse
           TypeOf ex Is IOException Then
            Return New DeviceFailure(DeviceFailureKind.Dropped, ex.Message, ex)
        End If
        If TypeOf ex Is SftpException Then Return New DeviceFailure(DeviceFailureKind.Failed, ex.Message, ex)
        If TypeOf ex Is SshException Then Return New DeviceFailure(DeviceFailureKind.Dropped, ex.Message, ex)
        Return New DeviceFailure(DeviceFailureKind.Failed, ex.Message, ex)
    End Function

    Private Function Full(inner As String) As String
        Dim clean = DevicePaths.Clean(inner)
        Return If(clean.Length = 0, _root, _root.TrimEnd("/"c) & "/" & clean)
    End Function

    Public ReadOnly Property IsConnected As Boolean Implements IDeviceFolderClient.IsConnected
        Get
            Return _client.IsConnected
        End Get
    End Property

    Private Shared Function ItemOf(f As Renci.SshNet.Sftp.ISftpFile) As AddonItem
        If f.Name.Contains("\"c) OrElse f.Name.Contains("/"c) Then Throw New DeviceFailure(DeviceFailureKind.Denied)
        Return New AddonItem With {.Name = f.Name, .IsFolder = f.IsDirectory, .Size = If(f.IsDirectory, 0L, f.Length), .Modified = f.LastWriteTime}
    End Function

    Public Function List(inner As String) As List(Of AddonItem) Implements IDeviceFolderClient.List
        Try
            Return _client.ListDirectory(Full(inner)).Where(Function(f) f.Name <> "." AndAlso f.Name <> "..").Select(AddressOf ItemOf).ToList()
        Catch ex As Exception
            Throw Classify(ex)
        End Try
    End Function

    Public Function Stat(inner As String) As AddonItem Implements IDeviceFolderClient.Stat
        Try
            Return ItemOf(_client.Get(Full(inner)))
        Catch ex As SftpPathNotFoundException
            Return Nothing
        Catch ex As Exception
            Throw Classify(ex)
        End Try
    End Function

    Public Sub Download(inner As String, target As Stream, progress As Action(Of Long), token As CancellationToken) Implements IDeviceFolderClient.Download
        Try
            _client.DownloadFile(Full(inner), New CountingStream(target, progress, token))
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Throw
        Catch ex As Exception
            Throw Classify(ex)
        End Try
    End Sub

    Public Sub Upload(source As Stream, inner As String, progress As Action(Of Long), token As CancellationToken) Implements IDeviceFolderClient.Upload
        Try
            If _client.Exists(Full(inner)) Then Throw New DeviceFailure(DeviceFailureKind.Exists)
            _client.UploadFile(New CountingStream(source, progress, token), Full(inner), False)
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Throw
        Catch ex As Exception
            Throw Classify(ex)
        End Try
    End Sub

    Public Sub MakeFolder(inner As String) Implements IDeviceFolderClient.MakeFolder
        Try
            _client.CreateDirectory(Full(inner))
        Catch ex As Exception
            Throw Classify(ex)
        End Try
    End Sub

    Public Sub Delete(inner As String, isFolder As Boolean) Implements IDeviceFolderClient.Delete
        If DevicePaths.Clean(inner).Length = 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied, "the folder's top")
        Try
            If isFolder Then _client.DeleteDirectory(Full(inner)) Else _client.DeleteFile(Full(inner))
        Catch ex As Exception
            Throw Classify(ex)
        End Try
    End Sub

    Public Sub Rename(fromInner As String, toInner As String) Implements IDeviceFolderClient.Rename
        If DevicePaths.Clean(fromInner).Length = 0 OrElse DevicePaths.Clean(toInner).Length = 0 Then
            Throw New DeviceFailure(DeviceFailureKind.Denied, "the folder's top")
        End If
        Try
            Dim src = Full(fromInner)
            Dim dst = Full(toInner)
            If Not String.Equals(src, dst, StringComparison.OrdinalIgnoreCase) AndAlso _client.Exists(dst) Then
                Throw New DeviceFailure(DeviceFailureKind.Exists)
            End If
            _client.RenameFile(src, dst)
        Catch ex As Exception
            Throw Classify(ex)
        End Try
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        Try
            If _client.IsConnected Then _client.Disconnect()
        Catch
        End Try
        _client.Dispose()
    End Sub
End Class

' A protected folder's PIN: in this process's memory only, per sign-in entry and folder.
Public Module DevicePins
    Private ReadOnly Held As New Dictionary(Of String, String)(StringComparer.Ordinal)

    Private Function KeyOf(entryId As String, resourceId As String) As String
        Return If(entryId, "") & "|" & If(resourceId, "")
    End Function

    Public Function [Get](entryId As String, resourceId As String) As String
        SyncLock Held
            Dim pin As String = Nothing
            Return If(Held.TryGetValue(KeyOf(entryId, resourceId), pin), pin, Nothing)
        End SyncLock
    End Function

    Public Sub Put(entryId As String, resourceId As String, pin As String)
        If String.IsNullOrEmpty(pin) Then Return
        SyncLock Held
            Held(KeyOf(entryId, resourceId)) = pin
        End SyncLock
    End Sub

    Public Sub Forget(entryId As String, resourceId As String)
        SyncLock Held
            Held.Remove(KeyOf(entryId, resourceId))
        End SyncLock
    End Sub

    Public Sub ForgetAll()
        SyncLock Held
            Held.Clear()
        End SyncLock
    End Sub

    Public ReadOnly Property Count As Integer
        Get
            SyncLock Held
                Return Held.Count
            End SyncLock
        End Get
    End Property
End Module

' The account's published folders and the open connections to them.
Public Module DeviceSessions
    ' Each direct address of the access gets this long, then the server's tunnel this long (SHARE-SESSION bounds).
    Public Property DirectWait As TimeSpan = TimeSpan.FromSeconds(4)
    Public Property TunnelWait As TimeSpan = TimeSpan.FromSeconds(10)
    Public Const AccessWaitMs As Integer = 15000

    Private ReadOnly Gate As New Object()
    Private _folders As New List(Of DeviceFolder)()
    Private _generation As Long
    Private ReadOnly Open As New Dictionary(Of String, OpenFolder)(StringComparer.Ordinal)

    Private NotInheritable Class OpenFolder
        Public Client As IDeviceFolderClient
        Public Tunnel As IDisposable
    End Class

    ' The self-test's stand-ins: the account's folders and the connection to one of them (folder, pin -> client).
    Friend Property ClientForTest As Func(Of DeviceFolder, String, IDeviceFolderClient)
    Friend Property EntryIdForTest As String

    Friend Sub SetFoldersForTest(folders As List(Of DeviceFolder))
        SyncLock Gate
            _folders = folders
        End SyncLock
    End Sub

    Public Function EntryId() As String
        If EntryIdForTest IsNot Nothing Then Return EntryIdForTest
        Dim entry = CommanderExchange.Entry()
        Return If(entry Is Nothing OrElse entry.NeedsSignIn, Nothing, entry.EntryId)
    End Function

    ' The folders of the last read.
    Public Function Folders() As List(Of DeviceFolder)
        SyncLock Gate
            Return _folders.ToList()
        End SyncLock
    End Function

    Public Function FolderOf(resourceId As String) As DeviceFolder
        Return Folders().FirstOrDefault(Function(f) String.Equals(f.ResourceId, resourceId, StringComparison.Ordinal))
    End Function

    Public Function FoldersOf(deviceId As String) As List(Of DeviceFolder)
        Return Folders().Where(Function(f) String.Equals(f.DeviceId, deviceId, StringComparison.Ordinal)).
                         OrderBy(Function(f) f.Name, StringComparer.CurrentCultureIgnoreCase).ToList()
    End Function

    ' Reads the account's published folders (the kit's directory); throws DeviceFailure.
    Public Async Function ReadFoldersAsync(Optional ct As CancellationToken = Nothing) As Task(Of List(Of DeviceFolder))
        If ClientForTest IsNot Nothing Then Return Folders()
        Dim entry = CommanderExchange.Entry()
        If entry Is Nothing OrElse entry.NeedsSignIn Then Throw New DeviceFailure(DeviceFailureKind.SignIn)
        Dim generation As Long
        SyncLock Gate
            generation = _generation
        End SyncLock
        Dim list As List(Of DeviceFolder)
        Try
            Dim rows = Await CommanderExchange.Client().ListResourcesAsync(entry.EntryId, CommanderExchange.ListTimeoutMs, ct).ConfigureAwait(False)
            list = rows.Where(Function(r) r.DeviceId <> entry.DeviceId).Select(AddressOf DeviceFolder.FromKit).ToList()
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Throw New DeviceFailure(DeviceFailureKind.SignIn, ex.Reason.ToString(), ex)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is InvalidOperationException OrElse
                                   TypeOf ex Is OperationCanceledException OrElse TypeOf ex Is TimeoutException OrElse
                                   TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is ArgumentException
            Throw New DeviceFailure(DeviceFailureKind.NotConnected, ex.Message, ex)
        End Try
        If EntryId() <> entry.EntryId Then Throw New DeviceFailure(DeviceFailureKind.SignIn)
        Dim retired As List(Of String)
        SyncLock Gate
            If generation <> _generation Then Throw New DeviceFailure(DeviceFailureKind.SignIn)
            retired = _folders.Where(Function(old) Not list.Any(Function(f) f.ResourceId = old.ResourceId AndAlso f.CanOpen AndAlso
                                                                     f.RequiresPin = old.RequiresPin)).Select(Function(f) f.ResourceId).ToList()
            _folders = list
            For Each id In retired
                DevicePins.Forget(entry.EntryId, id)
            Next
        End SyncLock
        For Each id In retired
            Drop(id)
        Next
        Return list
    End Function

    ' The open connection to a folder, opened when needed; throws DeviceFailure.
    Public Function ClientOf(resourceId As String, token As CancellationToken) As IDeviceFolderClient
        Dim entry = EntryId()
        If entry Is Nothing Then Throw New DeviceFailure(DeviceFailureKind.SignIn)
        Dim generation As Long
        SyncLock Gate
            generation = _generation
            Dim held As OpenFolder = Nothing
            If Open.TryGetValue(resourceId, held) AndAlso held.Client.IsConnected Then Return held.Client
        End SyncLock
        Drop(resourceId)
        Dim folder = FolderOf(resourceId)
        If folder Is Nothing AndAlso ClientForTest Is Nothing Then
            ReadFoldersAsync(token).GetAwaiter().GetResult()
            folder = FolderOf(resourceId)
        End If
        If folder Is Nothing Then Throw New DeviceFailure(DeviceFailureKind.NotFound, "no such folder")
        If Not folder.CanOpen Then Throw New DeviceFailure(DeviceFailureKind.Unsupported)
        Dim pin = If(folder.RequiresPin, DevicePins.Get(entry, resourceId), Nothing)
        If folder.RequiresPin AndAlso pin Is Nothing Then Throw New DeviceFailure(DeviceFailureKind.PinNeeded)
        Dim opened As OpenFolder
        Try
            opened = If(ClientForTest IsNot Nothing,
                        New OpenFolder With {.Client = ClientForTest.Invoke(folder, pin)},
                        Connect(entry, folder, pin, token))
        Catch ex As DeviceFailure When ex.Kind = DeviceFailureKind.WrongPin
            DevicePins.Forget(entry, resourceId)
            Throw
        End Try
        ' Two requests may have opened it at once: the first one kept wins, the other closes.
        Dim kept As OpenFolder = Nothing
        SyncLock Gate
            If generation <> _generation Then
                opened.Client.Dispose()
                opened.Tunnel?.Dispose()
                Throw New DeviceFailure(DeviceFailureKind.SignIn)
            End If
            If Open.TryGetValue(resourceId, kept) AndAlso kept.Client.IsConnected Then
                opened.Client.Dispose()
                opened.Tunnel?.Dispose()
                Return kept.Client
            End If
            Open(resourceId) = opened
        End SyncLock
        Return opened.Client
    End Function

    ' The kit's access, then each direct address within its bound, then the server's tunnel.
    Private Function Connect(entry As String, folder As DeviceFolder, pin As String, token As CancellationToken) As OpenFolder
        Dim kit = CommanderExchange.Client()
        Dim access As DeviceFolderAccess
        Try
            access = DeviceFolderAccess.FromKit(kit.GetResourceAccessAsync(entry, folder.ResourceId, AccessWaitMs, token).GetAwaiter().GetResult())
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Throw New DeviceFailure(DeviceFailureKind.SignIn, ex.Reason.ToString(), ex)
        Catch ex As InvalidOperationException
            Dim failure = AccessFailure(ex.Message, ex)
            ' A device the list shows as away sends no access at all: that is its absence, not its refusal.
            If failure.Kind = DeviceFailureKind.NoAccess AndAlso Not folder.IsOnline Then
                Throw New DeviceFailure(DeviceFailureKind.Offline, failure.Message, ex)
            End If
            Throw failure
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is OperationCanceledException OrElse
                                   TypeOf ex Is TimeoutException OrElse TypeOf ex Is Net.Sockets.SocketException
            If token.IsCancellationRequested Then Throw New OperationCanceledException(token)
            Throw New DeviceFailure(DeviceFailureKind.Offline, ex.Message, ex)
        End Try
        For Each host In access.Hosts
            Try
                Return New OpenFolder With {.Client = SftpFolderClient.Connect(access, host, access.Port, pin, DirectWait, token)}
            Catch ex As DeviceFailure When ex.IsTransport
                ' A direct endpoint that cannot be reached leaves the next endpoint or tunnel available.
            End Try
        Next
        Dim tunnel As ExchangeKitTunnel = Nothing
        Try
            tunnel = kit.OpenTunnel(entry, folder.ResourceId)
            Return New OpenFolder With {.Client = SftpFolderClient.Connect(access, tunnel.Host, tunnel.Port, pin, TunnelWait, token), .Tunnel = tunnel}
        Catch ex As ExchangeKitSignInRequiredException
            tunnel?.Dispose()
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Throw New DeviceFailure(DeviceFailureKind.SignIn)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is InvalidOperationException OrElse TypeOf ex Is Net.Sockets.SocketException
            tunnel?.Dispose()
            Throw New DeviceFailure(DeviceFailureKind.Offline)
        Catch
            tunnel?.Dispose()
            Throw
        End Try
    End Function

    ' The kit's refusal in classes (DEVICE-EXCHANGE 17): "no access: <reply kind> <reason token>", or one of its
    ' own sentences.
    Friend Function AccessFailure(message As String, Optional inner As Exception = Nothing) As DeviceFailure
        Dim m = If(message, "")
        If m.Contains("cannot open the resource", StringComparison.Ordinal) Then Return New DeviceFailure(DeviceFailureKind.Unsupported, m, inner)
        If m.Contains("no such resource", StringComparison.Ordinal) Then Return New DeviceFailure(DeviceFailureKind.NotFound, m, inner)
        If m.StartsWith("no resource list", StringComparison.Ordinal) Then Return New DeviceFailure(DeviceFailureKind.NotConnected, m, inner)
        Dim words = m.Split(":"c).Last().Split(" "c, StringSplitOptions.RemoveEmptyEntries)
        Dim reply = If(words.Length > 0, words(0), "")
        Dim reason = If(words.Length > 1, words(1), "")
        Dim kind = DeviceFailureKind.Refused
        If reply = "NotRunning" Then
            kind = DeviceFailureKind.NotConnected
        ElseIf reply = "TimedOut" Then
            kind = DeviceFailureKind.TimedOut
        Else
            Select Case reason
                ' "sealed-failed" is also what a box without this PC's key gives: the device has not sealed to it yet.
                Case "no-access", "sealed-failed" : kind = DeviceFailureKind.NoAccess
                Case "e2e-missing" : kind = DeviceFailureKind.ThisPcNoKey
                Case "e2e-missing-peer" : kind = DeviceFailureKind.PeerNoKey
                Case "key-changed" : kind = DeviceFailureKind.ProtectionKeyChanged
                Case "server-no-e2e" : kind = DeviceFailureKind.ServerNoE2e
                Case "unknown-resource" : kind = DeviceFailureKind.NotFound
            End Select
        End If
        Return New DeviceFailure(kind, m, inner) With {.Reason = If(reason.Length > 0, reason, reply)}
    End Function

    ' Runs one request; a failure leaves with the name of the folder's device.
    Public Function Run(Of T)(resourceId As String, work As Func(Of IDeviceFolderClient, T), token As CancellationToken,
                              Optional canRepeat As Boolean = True) As T
        Try
            Return Attempt(resourceId, work, token, canRepeat)
        Catch ex As DeviceFailure
            If ex.Device.Length = 0 Then ex.Device = If(FolderOf(resourceId)?.DeviceName, "")
            Throw
        End Try
    End Function

    ' A connection that dropped is opened again once (SHARE-SESSION) for requests that can repeat.
    Private Function Attempt(Of T)(resourceId As String, work As Func(Of IDeviceFolderClient, T), token As CancellationToken,
                                   canRepeat As Boolean) As T
        token.ThrowIfCancellationRequested()
        Dim client = ClientOf(resourceId, token)
        Try
            Return work(client)
        Catch ex As DeviceFailure When ex.IsTransport
            Drop(resourceId)
            If Not canRepeat OrElse token.IsCancellationRequested Then Throw
        End Try
        Try
            Return work(ClientOf(resourceId, token))
        Catch ex As DeviceFailure When ex.IsTransport
            Drop(resourceId)
            Throw
        End Try
    End Function

    Public Sub Drop(resourceId As String)
        Dim held As OpenFolder = Nothing
        SyncLock Gate
            If Not Open.TryGetValue(resourceId, held) Then Return
            Open.Remove(resourceId)
        End SyncLock
        Try
            held.Client?.Dispose()
        Catch
        End Try
        Try
            held.Tunnel?.Dispose()
        Catch
        End Try
    End Sub

    ' Sign-out, a new sign-in or exit: every connection closes and every PIN is forgotten.
    Public Sub CloseAll()
        Dim sessions As List(Of OpenFolder)
        SyncLock Gate
            _generation += 1
            sessions = Open.Values.ToList()
            Open.Clear()
            _folders.Clear()
            DevicePins.ForgetAll()
        End SyncLock
        For Each held In sessions
            Try
                held.Client?.Dispose()
            Catch
            End Try
            Try
                held.Tunnel?.Dispose()
            Catch
            End Try
        Next
    End Sub

    Friend Sub ResetForTest()
        CloseAll()
        SyncLock Gate
            _folders = New List(Of DeviceFolder)()
        End SyncLock
        ClientForTest = Nothing
        EntryIdForTest = Nothing
    End Sub
End Module
