Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.Concurrent
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Threading

' What an add-on serves, behind the channel (FILEDO-0449/0450). Paths are "/"-separated inside the add-on's
' place, "" at its top. A failure throws AddonFailure (plain words and an optional text key the window
' shows in its own language).
Public Interface IAddonBackend
    ReadOnly Property Name As String
    Function List(inner As String) As JsonArray
    ' Copies one file out to a local path, calling progress per chunk; False when stopped.
    Function Read(inner As String, target As String, progress As Action(Of Long, Long), token As CancellationToken) As Boolean
    ' Takes one local file in.
    Function Write(source As String, inner As String, progress As Action(Of Long, Long), token As CancellationToken) As Boolean
    Sub MakeFolder(inner As String)
    Sub Delete(inner As String)
End Interface

Public NotInheritable Class AddonFailure
    Inherits Exception
    Public ReadOnly Property Code As String
    Public Sub New(words As String, Optional code As String = Nothing)
        MyBase.New(words)
        Me.Code = code
    End Sub
End Class

' The add-on side of the channel: one JSON message per line on standard input and output. Each request
' runs on its own thread, so "stop" reaches a running copy. "filedo_commander.exe --addon-fake <folder>"
' is the self-test's fake add-on (FILEDO-0449); "--addon-phone" is the phone add-on (FILEDO-0450).
Public Module AddonServer

    Public Const FakeArgument As String = "--addon-fake"

    Private _backend As IAddonBackend
    Private _sta As Boolean
    Private ReadOnly _output As New Object()
    Private ReadOnly _stops As New ConcurrentDictionary(Of Long, CancellationTokenSource)()

    Public Function IsFake(args As String()) As Boolean
        Return args IsNot Nothing AndAlso args.Length = 2 AndAlso String.Equals(args(0), FakeArgument, StringComparison.Ordinal)
    End Function

    Public Function Run(args As String()) As Integer
        Return Serve(New FolderBackend(args(1), False), False)
    End Function

    ' sta: each request on a single-threaded apartment thread (the Windows shell's device folders need one).
    Public Function Serve(backend As IAddonBackend, sta As Boolean,
                          Optional extra As Func(Of String, JsonNode, CancellationToken, JsonObject) = Nothing) As Integer
        _backend = backend
        _sta = sta
        ' FILEDO-1431: lets an update close this windowless process.
        AddonCloseWindow.Start()
        Dim input As New StreamReader(Console.OpenStandardInput(), New UTF8Encoding(False))
        Do
            Dim line = input.ReadLine()
            If line Is Nothing Then Return 0
            Dim msg As JsonNode
            Try
                msg = JsonNode.Parse(line)
            Catch
                Continue Do
            End Try
            Dim id = msg("id").GetValue(Of Long)()
            Dim op = msg("op").ToString()
            If AddonChannel.VersionOf(msg) <> AddonChannel.Version Then
                Answer(id, False, "This add-on speaks channel version " & AddonChannel.Version & ".")
                Continue Do
            End If
            If op = "stop" Then
                Dim cts As CancellationTokenSource = Nothing
                If _stops.TryGetValue(msg("target").GetValue(Of Long)(), cts) Then cts.Cancel()
                Continue Do
            End If
            Dim stopper As New CancellationTokenSource()
            _stops(id) = stopper
            Dim worker As New Thread(Sub()
                                         Try
                                             Handle(id, op, msg, stopper.Token, extra)
                                         Catch ex As AddonFailure
                                             Answer(id, False, ex.Message, ex.Code)
                                         Catch ex As Exception
                                             Answer(id, False, ex.Message)
                                         Finally
                                             _stops.TryRemove(id, Nothing)
                                         End Try
                                     End Sub) With {.IsBackground = True}
            If _sta Then worker.SetApartmentState(ApartmentState.STA)
            worker.Start()
        Loop
    End Function

    Private Sub Handle(id As Long, op As String, msg As JsonNode, token As CancellationToken,
                       Optional extra As Func(Of String, JsonNode, CancellationToken, JsonObject) = Nothing)
        Dim inner = If(msg("path")?.ToString(), "").Trim("/"c)
        Dim progress = Sub(done As Long, total As Long)
                           Send(New JsonObject() From {{"v", AddonChannel.Version}, {"id", id},
                                {"progress", New JsonObject() From {{"done", done}, {"total", total}}}})
                       End Sub
        Select Case op
            Case "hello"
                Dim hello = New JsonObject() From {{"name", _backend.Name}}
                If extra IsNot Nothing Then
                    Dim more = extra("hello", msg, token)
                    If more IsNot Nothing Then
                        For Each kv In more.ToList()
                            more.Remove(kv.Key)
                            hello(kv.Key) = kv.Value
                        Next
                    End If
                End If
                Answer(id, True, Nothing, hello)
            Case "list"
                Answer(id, True, Nothing, New JsonObject() From {{"items", _backend.List(inner)}})
            Case "read"
                Answer(id, _backend.Read(inner, msg("file").ToString(), progress, token), "Stopped.")
            Case "write"
                Answer(id, _backend.Write(msg("file").ToString(), inner, progress, token), "Stopped.")
            Case "mkdir"
                _backend.MakeFolder(inner)
                Answer(id, True, Nothing)
            Case "delete"
                _backend.Delete(inner)
                Answer(id, True, Nothing)
            Case Else
                If extra IsNot Nothing Then
                    Dim result = extra(op, msg, token)
                    If result IsNot Nothing Then
                        Answer(id, True, Nothing, result)
                        Return
                    End If
                End If
                Answer(id, False, "Unknown request: " & op)
        End Select
    End Sub

    Private Sub Answer(id As Long, ok As Boolean, problem As String, Optional code As String = Nothing,
                       Optional extra As JsonObject = Nothing)
        Dim msg As New JsonObject() From {{"v", AddonChannel.Version}, {"id", id}, {"ok", ok}}
        If Not ok Then msg("error") = problem
        If Not ok AndAlso code IsNot Nothing Then msg("code") = code
        If extra IsNot Nothing Then
            For Each kv In extra.ToList()
                extra.Remove(kv.Key)
                msg(kv.Key) = kv.Value
            Next
        End If
        Send(msg)
    End Sub

    Private Sub Answer(id As Long, ok As Boolean, problem As String, extra As JsonObject)
        Answer(id, ok, problem, Nothing, extra)
    End Sub

    Private Sub Send(msg As JsonObject)
        SyncLock _output
            Dim bytes = Encoding.UTF8.GetBytes(msg.ToJsonString() & vbLf)
            Dim stdout = Console.OpenStandardOutput()
            stdout.Write(bytes, 0, bytes.Length)
            stdout.Flush()
        End SyncLock
    End Sub
End Module

' A folder served as an add-on's place. A folder or file named "hang" never answers (the host's time limit
' must end it). As the phone add-on's fake device (phone = True) the folder's subfolders are the phones:
' one holding a file ".locked" is locked (hidden at the top, its folders answer "unlock"), one holding
' ".refuses" has not allowed access yet, and a file whose name starts with "drop" loses the cable after
' its first chunk.
Public NotInheritable Class FolderBackend
    Implements IAddonBackend

    Private Const HangName As String = "hang"
    Private Const Chunk As Integer = 64 * 1024
    Private ReadOnly _root As String
    Private ReadOnly _phone As Boolean

    Public Sub New(root As String, phone As Boolean)
        _root = Path.GetFullPath(root)
        _phone = phone
    End Sub

    Public ReadOnly Property Name As String Implements IAddonBackend.Name
        Get
            Return If(_phone, "Fake phone", "Fake add-on")
        End Get
    End Property

    Private Function FullOf(inner As String) As String
        If inner.Split("/"c).Any(Function(p) String.Equals(p, HangName, StringComparison.OrdinalIgnoreCase)) Then
            Thread.Sleep(Timeout.Infinite)
        End If
        Dim full = Path.GetFullPath(Path.Combine(_root, inner.Replace("/"c, "\"c)))
        If Not full.StartsWith(_root, StringComparison.OrdinalIgnoreCase) Then Throw New AddonFailure("The path leaves the add-on's place.")
        If _phone AndAlso inner.Length > 0 Then
            Dim device = Path.Combine(_root, inner.Split("/"c)(0))
            If File.Exists(Path.Combine(device, ".locked")) Then Throw New AddonFailure("The phone is locked.", PhoneTexts.Locked)
            If File.Exists(Path.Combine(device, ".refuses")) Then Throw New AddonFailure("The phone has not allowed access.", PhoneTexts.Access)
        End If
        Return full
    End Function

    Public Function List(inner As String) As JsonArray Implements IAddonBackend.List
        Dim full = FullOf(inner)
        If Not Directory.Exists(full) Then Throw New AddonFailure("The folder is not there.", If(_phone, PhoneTexts.Gone, Nothing))
        Dim items As New JsonArray()
        For Each d In New DirectoryInfo(full).EnumerateFileSystemInfos()
            If _phone AndAlso (d.Name = ".locked" OrElse d.Name = ".refuses") Then Continue For
            Dim isFolder = (d.Attributes And FileAttributes.Directory) <> 0
            If _phone AndAlso inner.Length = 0 AndAlso isFolder AndAlso File.Exists(Path.Combine(d.FullName, ".locked")) Then Continue For
            items.Add(New JsonObject() From {{"name", d.Name}, {"folder", isFolder},
                      {"size", If(isFolder, 0L, CType(d, FileInfo).Length)}, {"modified", d.LastWriteTimeUtc.ToFileTimeUtc()}})
        Next
        Return items
    End Function

    Public Function Read(inner As String, target As String, progress As Action(Of Long, Long), token As CancellationToken) As Boolean Implements IAddonBackend.Read
        Dim full = FullOf(inner)
        Return CopyFile(full, target, progress, token, _phone AndAlso Path.GetFileName(full).StartsWith("drop", StringComparison.OrdinalIgnoreCase))
    End Function

    Public Function Write(source As String, inner As String, progress As Action(Of Long, Long), token As CancellationToken) As Boolean Implements IAddonBackend.Write
        Return CopyFile(source, FullOf(inner), progress, token, False)
    End Function

    Public Sub MakeFolder(inner As String) Implements IAddonBackend.MakeFolder
        Directory.CreateDirectory(FullOf(inner))
    End Sub

    Public Sub Delete(inner As String) Implements IAddonBackend.Delete
        Dim full = FullOf(inner)
        If Directory.Exists(full) Then Directory.Delete(full, True) Else File.Delete(full)
    End Sub

    ' Copies in chunks with a progress call per chunk; False when stopped (the partial copy is removed).
    Private Shared Function CopyFile(source As String, target As String, progress As Action(Of Long, Long),
                                     token As CancellationToken, dropAfterFirst As Boolean) As Boolean
        Dim total = New FileInfo(source).Length
        Dim parent = Path.GetDirectoryName(target)
        If Not String.IsNullOrEmpty(parent) Then Directory.CreateDirectory(parent)
        Dim ended = False
        Try
            Using src = File.OpenRead(source), dst = File.Create(target)
                Dim buffer(Chunk - 1) As Byte
                Dim done = 0L
                Do
                    If token.IsCancellationRequested Then Return False
                    If dropAfterFirst AndAlso done > 0 Then Throw New AddonFailure("The phone was disconnected.", PhoneTexts.Dropped)
                    Dim n = src.Read(buffer, 0, buffer.Length)
                    If n <= 0 Then Exit Do
                    dst.Write(buffer, 0, n)
                    done += n
                    progress(done, total)
                Loop
            End Using
            ended = True
            Return True
        Finally
            If Not ended Then
                Try
                    File.Delete(target)
                Catch
                End Try
            End If
        End Try
    End Function
End Class
