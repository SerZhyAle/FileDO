Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json
Imports System.Text.Json.Nodes
Imports System.Threading

' Sample out-of-process add-on for self-tests, release proof, and author reference (FILEDO-1528).
'
'   filedo_commander.exe --addon-sample
'   filedo_commander.exe --addon-sample <folder>
'
' Supports all four open kinds (place, column, viewer, action) over AddonChannel v1.
' Naming a target "hang" (folder, file, column path, view path, or action="hang") sleeps
' forever so the host timeout and kill path can be proven. Naming a target "crash" (or
' action="crash") terminates with exit code 42 so crash reporting and restart can be proven.
Public Module SampleAddon

    Public Const SampleArgument As String = "--addon-sample"
    Public Const SampleId As String = "sample"
    Public Const SampleVersion As String = "1.0.0"

    Public Function IsSample(args As String()) As Boolean
        Return args IsNot Nothing AndAlso args.Length >= 1 AndAlso args.Length <= 2 AndAlso
               String.Equals(args(0), SampleArgument, StringComparison.Ordinal)
    End Function

    Public Function Run(args As String()) As Integer
        Dim backend As IAddonBackend = If(args.Length = 2,
                                          CType(New SampleFolderBackend(args(1)), IAddonBackend),
                                          CType(New SyntheticSampleBackend(), IAddonBackend))
        Return AddonServer.Serve(backend, False, AddressOf HandleExtra)
    End Function

    Private Function HasSegment(value As String, segment As String) As Boolean
        If String.IsNullOrEmpty(value) Then Return False
        Return value.Replace("\"c, "/"c).Split("/"c).Any(Function(p) String.Equals(p.Trim(), segment, StringComparison.OrdinalIgnoreCase))
    End Function

    Private Sub CheckTrigger(pathValue As String, Optional hangFlag As Boolean = False, Optional crashFlag As Boolean = False)
        If crashFlag OrElse HasSegment(pathValue, "crash") Then Environment.Exit(42)
        If hangFlag OrElse HasSegment(pathValue, "hang") Then Thread.Sleep(Timeout.Infinite)
    End Sub

    Private Function HandleExtra(op As String, msg As JsonNode, token As CancellationToken) As JsonObject
        Select Case op
            Case "hello"
                Return New JsonObject() From {
                    {"name", "Sample add-on"},
                    {"version", SampleVersion},
                    {"kinds", New JsonArray(AddonKind.Place, AddonKind.Column, AddonKind.Viewer, AddonKind.Action)}
                }

            Case "columns"
                Dim hangFlag = ReadBool(msg, "hang")
                Dim crashFlag = ReadBool(msg, "crash")
                Dim targets As New List(Of String)()
                Dim pathsArr = TryCast(msg("paths"), JsonArray)
                If pathsArr IsNot Nothing Then
                    For Each entry In pathsArr
                        Dim p = entry?.ToString()
                        If Not String.IsNullOrEmpty(p) Then targets.Add(p)
                    Next
                Else
                    Dim singlePath = msg("path")?.ToString()
                    If Not String.IsNullOrEmpty(singlePath) Then targets.Add(singlePath)
                End If
                CheckTrigger(Nothing, hangFlag, crashFlag)
                Dim values As New JsonObject()
                For Each targetPath In targets
                    CheckTrigger(targetPath)
                    Dim fileName = Path.GetFileName(targetPath.TrimEnd("/"c, "\"c))
                    If String.IsNullOrEmpty(fileName) Then fileName = targetPath
                    values(targetPath) = New JsonObject() From {
                        {"tag", "sample:" & fileName},
                        {"nameLength", fileName.Length}
                    }
                Next
                Return New JsonObject() From {{"values", values}}

            Case "view"
                Dim target = If(msg("path")?.ToString(), "")
                CheckTrigger(target, ReadBool(msg, "hang"), ReadBool(msg, "crash"))
                Dim fileName = Path.GetFileName(target.TrimEnd("/"c, "\"c))
                If String.IsNullOrEmpty(fileName) Then fileName = "item"
                Dim body = "Sample viewer preview for " & fileName
                If File.Exists(target) Then
                    Try
                        Dim snippet = File.ReadAllText(target)
                        If snippet.Length > 256 Then snippet = snippet.Substring(0, 256)
                        body = snippet
                    Catch
                    End Try
                End If
                Return New JsonObject() From {
                    {"format", "text"},
                    {"title", fileName},
                    {"text", body}
                }

            Case "action"
                Dim actionId = If(msg("action")?.ToString(), "ping")
                If String.Equals(actionId, "crash", StringComparison.OrdinalIgnoreCase) Then Environment.Exit(42)
                If String.Equals(actionId, "hang", StringComparison.OrdinalIgnoreCase) Then Thread.Sleep(Timeout.Infinite)
                Dim folder = If(msg("folder")?.ToString(), "")
                CheckTrigger(folder, ReadBool(msg, "hang"), ReadBool(msg, "crash"))
                Dim count = 0
                Dim pathsArr = TryCast(msg("paths"), JsonArray)
                If pathsArr IsNot Nothing Then
                    For Each entry In pathsArr
                        CheckTrigger(entry?.ToString())
                        count += 1
                    Next
                End If
                Return New JsonObject() From {
                    {"message", "Sample action '" & actionId & "' handled " & count & " item(s)."},
                    {"refresh", False}
                }

            Case Else
                Return Nothing
        End Select
    End Function

    Private Function ReadBool(msg As JsonNode, key As String) As Boolean
        Try
            Return msg(key) IsNot Nothing AndAlso msg(key).GetValue(Of Boolean)()
        Catch
            Return False
        End Try
    End Function

    ' Builds a valid addon.json v1 manifest targeting filedo_commander.exe --addon-sample.
    Public Function BuildManifestJson(executablePath As String,
                                      Optional rootFolder As String = Nothing,
                                      Optional id As String = SampleId,
                                      Optional timeoutSeconds As Integer = 15) As String
        Dim args As New JsonArray(SampleArgument)
        If Not String.IsNullOrWhiteSpace(rootFolder) Then args.Add(rootFolder)
        Dim clampedTimeout = Math.Max(AddonManifest.MinTimeoutSeconds, Math.Min(AddonManifest.MaxTimeoutSeconds, timeoutSeconds))
        Dim obj As New JsonObject() From {
            {"manifestVersion", AddonManifest.CurrentManifestVersion},
            {"channelVersion", AddonChannel.Version},
            {"id", id},
            {"name", "Sample add-on"},
            {"version", SampleVersion},
            {"description", "Built-in sample add-on for self-tests and protocol verification."},
            {"kinds", New JsonArray(AddonKind.Place, AddonKind.Column, AddonKind.Viewer, AddonKind.Action)},
            {"executable", executablePath},
            {"arguments", args},
            {"defaultTimeoutSeconds", clampedTimeout},
            {"place", New JsonObject() From {
                {"label", "Sample"},
                {"writable", True}
            }},
            {"columns", New JsonArray(
                New JsonObject() From {
                    {"id", "tag"}, {"name", "Sample tag"}, {"type", "text"}, {"align", "left"}, {"extensions", New JsonArray("*")}
                },
                New JsonObject() From {
                    {"id", "nameLength"}, {"name", "Name length"}, {"type", "number"}, {"align", "right"}, {"extensions", New JsonArray("*")}
                }
            )},
            {"extensions", New JsonArray(".sample", ".txt")},
            {"actions", New JsonArray(
                New JsonObject() From {
                    {"id", "ping"}, {"name", "Sample ping"}, {"scope", "any"}, {"extensions", New JsonArray("*")}
                },
                New JsonObject() From {
                    {"id", "hang"}, {"name", "Sample hang"}, {"scope", "any"}, {"extensions", New JsonArray("*")}
                },
                New JsonObject() From {
                    {"id", "crash"}, {"name", "Sample crash"}, {"scope", "any"}, {"extensions", New JsonArray("*")}
                }
            )}
        }
        Return obj.ToJsonString(New JsonSerializerOptions With {.WriteIndented = True}) & vbLf
    End Function

    ' FolderBackend wrapper that also crashes with exit code 42 on any path segment named "crash".
    Private NotInheritable Class SampleFolderBackend
        Implements IAddonBackend

        Private ReadOnly _inner As FolderBackend

        Public Sub New(root As String)
            _inner = New FolderBackend(root, False)
        End Sub

        Public ReadOnly Property Name As String Implements IAddonBackend.Name
            Get
                Return "Sample add-on"
            End Get
        End Property

        Public Function List(inner As String) As JsonArray Implements IAddonBackend.List
            CheckTrigger(inner)
            Return _inner.List(inner)
        End Function

        Public Function Read(inner As String, target As String, progress As Action(Of Long, Long), token As CancellationToken) As Boolean Implements IAddonBackend.Read
            CheckTrigger(inner)
            Return _inner.Read(inner, target, progress, token)
        End Function

        Public Function Write(source As String, inner As String, progress As Action(Of Long, Long), token As CancellationToken) As Boolean Implements IAddonBackend.Write
            CheckTrigger(inner)
            Return _inner.Write(source, inner, progress, token)
        End Function

        Public Sub MakeFolder(inner As String) Implements IAddonBackend.MakeFolder
            CheckTrigger(inner)
            _inner.MakeFolder(inner)
        End Sub

        Public Sub Delete(inner As String) Implements IAddonBackend.Delete
            CheckTrigger(inner)
            _inner.Delete(inner)
        End Sub
    End Class

    ' In-memory synthetic place backend when --addon-sample runs with no folder argument.
    Private NotInheritable Class SyntheticSampleBackend
        Implements IAddonBackend

        Public ReadOnly Property Name As String Implements IAddonBackend.Name
            Get
                Return "Sample add-on"
            End Get
        End Property

        Public Function List(inner As String) As JsonArray Implements IAddonBackend.List
            CheckTrigger(inner)
            Dim normalized = If(inner, "").Trim("/"c)
            If normalized.Length > 0 Then Throw New AddonFailure("The folder is not there.")
            Return New JsonArray(
                New JsonObject() From {{"name", "hello.txt"}, {"folder", False}, {"size", 12L}, {"modified", DateTime.UtcNow.ToFileTimeUtc()}},
                New JsonObject() From {{"name", "hang"}, {"folder", True}, {"size", 0L}, {"modified", DateTime.UtcNow.ToFileTimeUtc()}},
                New JsonObject() From {{"name", "crash"}, {"folder", True}, {"size", 0L}, {"modified", DateTime.UtcNow.ToFileTimeUtc()}}
            )
        End Function

        Public Function Read(inner As String, target As String, progress As Action(Of Long, Long), token As CancellationToken) As Boolean Implements IAddonBackend.Read
            CheckTrigger(inner)
            If Not String.Equals(inner.Trim("/"c), "hello.txt", StringComparison.OrdinalIgnoreCase) Then
                Throw New AddonFailure("The file is not there.")
            End If
            Dim bytes = System.Text.Encoding.UTF8.GetBytes("hello sample")
            Dim parent = Path.GetDirectoryName(target)
            If Not String.IsNullOrEmpty(parent) Then Directory.CreateDirectory(parent)
            File.WriteAllBytes(target, bytes)
            progress(bytes.Length, bytes.Length)
            Return True
        End Function

        Public Function Write(source As String, inner As String, progress As Action(Of Long, Long), token As CancellationToken) As Boolean Implements IAddonBackend.Write
            CheckTrigger(inner)
            Throw New AddonFailure("The synthetic sample place is read-only.")
        End Function

        Public Sub MakeFolder(inner As String) Implements IAddonBackend.MakeFolder
            CheckTrigger(inner)
            Throw New AddonFailure("The synthetic sample place is read-only.")
        End Sub

        Public Sub Delete(inner As String) Implements IAddonBackend.Delete
            CheckTrigger(inner)
            Throw New AddonFailure("The synthetic sample place is read-only.")
        End Sub
    End Class

End Module
