Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes
Imports System.Threading

' Built-in starter out-of-process column add-ons (FILEDO-1534, M7 P09):
'   filedo_commander.exe --addon-image   picture dimensions, bit depth, EXIF extras
'   filedo_commander.exe --addon-video   video resolution, duration, fps, codec summary
'   filedo_commander.exe --addon-doc     PDF, e-book, and Office pages, title, author, subject
'
' Each runs as its own child process over AddonChannel v1, backed by addons\<id>\addon.json beside
' filedo_commander.exe. Marked IsBuiltIn = True and IsStarter = True so they remain usable in Store
' builds and protected from removal while allowing owners to toggle them or adjust their timeout.
Public Module StarterColumnAddons

    Public Const ImageId As String = "image"
    Public Const VideoId As String = "video"
    Public Const DocId As String = "doc"

    Public Const ImageArgument As String = "--addon-image"
    Public Const VideoArgument As String = "--addon-video"
    Public Const DocArgument As String = "--addon-doc"

    Public Const StarterVersion As String = "1.0.0"

    Public ReadOnly StarterIds As String() = {ImageId, VideoId, DocId}

    Public Function IsStarterId(id As String) As Boolean
        If String.IsNullOrWhiteSpace(id) Then Return False
        Return StarterIds.Contains(id.Trim(), StringComparer.OrdinalIgnoreCase)
    End Function

    Public Function TryRun(args As String(), ByRef exitCode As Integer) As Boolean
        exitCode = 0
        If args Is Nothing OrElse args.Length <> 1 Then Return False
        Dim arg = args(0)
        If String.Equals(arg, ImageArgument, StringComparison.Ordinal) Then
            exitCode = AddonServer.Serve(New ColumnOnlyBackend("Picture facts"), False,
                                         Function(op, msg, ct) HandleRequest(ImageId, "Picture facts", op, msg, ct))
            Return True
        End If
        If String.Equals(arg, VideoArgument, StringComparison.Ordinal) Then
            exitCode = AddonServer.Serve(New ColumnOnlyBackend("Video facts"), False,
                                         Function(op, msg, ct) HandleRequest(VideoId, "Video facts", op, msg, ct))
            Return True
        End If
        If String.Equals(arg, DocArgument, StringComparison.Ordinal) Then
            exitCode = AddonServer.Serve(New ColumnOnlyBackend("Document facts"), False,
                                         Function(op, msg, ct) HandleRequest(DocId, "Document facts", op, msg, ct))
            Return True
        End If
        Return False
    End Function

    Private Function HandleRequest(kind As String, displayName As String,
                                   op As String, msg As JsonNode, ct As CancellationToken) As JsonObject
        Select Case op
            Case "hello"
                Return New JsonObject() From {
                    {"name", displayName},
                    {"version", StarterVersion},
                    {"kinds", New JsonArray(AddonKind.Column)}
                }

            Case "columns"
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

                Dim values As New JsonObject()
                For Each targetPath In targets
                    If ct.IsCancellationRequested Then Exit For
                    Dim row As JsonObject = Nothing
                    Try
                        Select Case kind
                            Case ImageId
                                row = StarterImageFacts.ToJsonRow(StarterImageFacts.Read(targetPath))
                            Case VideoId
                                row = StarterVideoFacts.ToJsonRow(StarterVideoFacts.Read(targetPath))
                            Case DocId
                                row = StarterDocumentFacts.ToJsonRow(StarterDocumentFacts.Read(targetPath))
                        End Select
                    Catch
                        row = New JsonObject()
                    End Try
                    values(targetPath) = If(row, New JsonObject())
                Next
                Return New JsonObject() From {{"values", values}}

            Case Else
                Return Nothing
        End Select
    End Function

    Public Function ManifestPathFor(id As String, Optional baseDir As String = Nothing) As String
        Dim candidates As New List(Of String)()
        If Not String.IsNullOrWhiteSpace(baseDir) Then
            candidates.Add(baseDir)
        Else
            If Not String.IsNullOrWhiteSpace(AppContext.BaseDirectory) Then candidates.Add(AppContext.BaseDirectory)
            Dim procDir = Path.GetDirectoryName(If(Environment.ProcessPath, ""))
            If Not String.IsNullOrWhiteSpace(procDir) Then candidates.Add(procDir)
        End If
        For Each candidateDir In candidates
            Try
                Dim p = Path.Combine(candidateDir, "addons", id, AddonManifestLoader.ManifestFileName)
                If File.Exists(p) Then Return Path.GetFullPath(p)
            Catch
            End Try
        Next
        Dim fallbackDir = If(candidates.Count > 0, candidates(0), AppContext.BaseDirectory)
        Return Path.GetFullPath(Path.Combine(fallbackDir, "addons", id, AddonManifestLoader.ManifestFileName))
    End Function

    Public Function LoadDefinitions(Optional baseDir As String = Nothing) As List(Of AddonDefinition)
        Dim list As New List(Of AddonDefinition)(3)
        For Each id In StarterIds
            Dim manifestPath = ManifestPathFor(id, baseDir)
            If File.Exists(manifestPath) Then
                Dim parsed = AddonManifestLoader.LoadFile(manifestPath, checkStorePolicy:=False)
                If parsed.Ok Then
                    Dim def = parsed.Manifest.ToDefinition()
                    def.IsBuiltIn = True
                    def.IsStarter = True
                    list.Add(def)
                    Continue For
                End If
            End If
            list.Add(FallbackDefinition(id, manifestPath))
        Next
        Return list
    End Function

    Private Function FallbackDefinition(id As String, manifestPath As String) As AddonDefinition
        Dim exePath = Environment.ProcessPath
        Select Case id
            Case ImageId
                Dim allExts As New List(Of String) From {".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp", ".tif", ".tiff", ".ico"}
                Dim exifExts As New List(Of String) From {".jpg", ".jpeg", ".png", ".webp", ".tif", ".tiff"}
                Return New AddonDefinition() With {
                    .Id = ImageId, .Name = "Picture facts", .Version = StarterVersion,
                    .Description = "Reports image dimensions, bit depth, and EXIF camera details in a separate process.",
                    .Program = exePath, .Arguments = New List(Of String) From {ImageArgument},
                    .Kinds = New List(Of String) From {AddonKind.Column},
                    .Timeout = TimeSpan.FromSeconds(AddonManifest.DefaultTimeoutSecondsValue),
                    .IsBuiltIn = True, .IsStarter = True, .ManifestPath = manifestPath,
                    .Columns = New List(Of AddonColumnDecl) From {
                        New AddonColumnDecl() With {.Id = "dimensions", .Name = "Dimensions", .Type = "text", .Align = "right", .Extensions = New List(Of String)(allExts)},
                        New AddonColumnDecl() With {.Id = "width", .Name = "Width", .Type = "number", .Align = "right", .Extensions = New List(Of String)(allExts)},
                        New AddonColumnDecl() With {.Id = "height", .Name = "Height", .Type = "number", .Align = "right", .Extensions = New List(Of String)(allExts)},
                        New AddonColumnDecl() With {.Id = "bitDepth", .Name = "Bit depth", .Type = "number", .Align = "right", .Extensions = New List(Of String)(allExts)},
                        New AddonColumnDecl() With {.Id = "camera", .Name = "Camera", .Type = "text", .Align = "left", .Extensions = New List(Of String)(exifExts)},
                        New AddonColumnDecl() With {.Id = "iso", .Name = "ISO", .Type = "number", .Align = "right", .Extensions = New List(Of String)(exifExts)},
                        New AddonColumnDecl() With {.Id = "exposure", .Name = "Exposure", .Type = "text", .Align = "right", .Extensions = New List(Of String)(exifExts)},
                        New AddonColumnDecl() With {.Id = "aperture", .Name = "Aperture", .Type = "text", .Align = "right", .Extensions = New List(Of String)(exifExts)},
                        New AddonColumnDecl() With {.Id = "focalLength", .Name = "Focal length", .Type = "text", .Align = "right", .Extensions = New List(Of String)(exifExts)},
                        New AddonColumnDecl() With {.Id = "orientation", .Name = "Orientation", .Type = "number", .Align = "right", .Extensions = New List(Of String)(exifExts)}
                    }
                }
            Case VideoId
                Dim vidExts As New List(Of String) From {".mp4", ".m4v", ".mov", ".3gp", ".mkv", ".webm", ".avi"}
                Return New AddonDefinition() With {
                    .Id = VideoId, .Name = "Video facts", .Version = StarterVersion,
                    .Description = "Reports video resolution, duration, frame rate, and codec summary in a separate process.",
                    .Program = exePath, .Arguments = New List(Of String) From {VideoArgument},
                    .Kinds = New List(Of String) From {AddonKind.Column},
                    .Timeout = TimeSpan.FromSeconds(AddonManifest.DefaultTimeoutSecondsValue),
                    .IsBuiltIn = True, .IsStarter = True, .ManifestPath = manifestPath,
                    .Columns = New List(Of AddonColumnDecl) From {
                        New AddonColumnDecl() With {.Id = "resolution", .Name = "Resolution", .Type = "text", .Align = "right", .Extensions = New List(Of String)(vidExts)},
                        New AddonColumnDecl() With {.Id = "dimensions", .Name = "Dimensions", .Type = "text", .Align = "right", .Extensions = New List(Of String)(vidExts)},
                        New AddonColumnDecl() With {.Id = "width", .Name = "Width", .Type = "number", .Align = "right", .Extensions = New List(Of String)(vidExts)},
                        New AddonColumnDecl() With {.Id = "height", .Name = "Height", .Type = "number", .Align = "right", .Extensions = New List(Of String)(vidExts)},
                        New AddonColumnDecl() With {.Id = "duration", .Name = "Duration", .Type = "text", .Align = "right", .Extensions = New List(Of String)(vidExts)},
                        New AddonColumnDecl() With {.Id = "durationSeconds", .Name = "Duration (s)", .Type = "number", .Align = "right", .Extensions = New List(Of String)(vidExts)},
                        New AddonColumnDecl() With {.Id = "fps", .Name = "FPS", .Type = "number", .Align = "right", .Extensions = New List(Of String)(vidExts)},
                        New AddonColumnDecl() With {.Id = "codec", .Name = "Codec", .Type = "text", .Align = "left", .Extensions = New List(Of String)(vidExts)}
                    }
                }
            Case Else
                Dim docExts As New List(Of String) From {".pdf", ".epub", ".fb2", ".docx", ".xlsx", ".pptx", ".odt", ".ods", ".odp"}
                Return New AddonDefinition() With {
                    .Id = DocId, .Name = "Document facts", .Version = StarterVersion,
                    .Description = "Reports PDF, e-book, and Office page count, title, author, and subject in a separate process.",
                    .Program = exePath, .Arguments = New List(Of String) From {DocArgument},
                    .Kinds = New List(Of String) From {AddonKind.Column},
                    .Timeout = TimeSpan.FromSeconds(AddonManifest.DefaultTimeoutSecondsValue),
                    .IsBuiltIn = True, .IsStarter = True, .ManifestPath = manifestPath,
                    .Columns = New List(Of AddonColumnDecl) From {
                        New AddonColumnDecl() With {.Id = "pages", .Name = "Pages", .Type = "number", .Align = "right", .Extensions = New List(Of String)(docExts)},
                        New AddonColumnDecl() With {.Id = "title", .Name = "Title", .Type = "text", .Align = "left", .Extensions = New List(Of String)(docExts)},
                        New AddonColumnDecl() With {.Id = "author", .Name = "Author", .Type = "text", .Align = "left", .Extensions = New List(Of String)(docExts)},
                        New AddonColumnDecl() With {.Id = "subject", .Name = "Subject", .Type = "text", .Align = "left", .Extensions = New List(Of String)(docExts)}
                    }
                }
        End Select
    End Function

    Private NotInheritable Class ColumnOnlyBackend
        Implements IAddonBackend

        Private ReadOnly _name As String

        Public Sub New(name As String)
            _name = name
        End Sub

        Public ReadOnly Property Name As String Implements IAddonBackend.Name
            Get
                Return _name
            End Get
        End Property

        Public Function List(inner As String) As JsonArray Implements IAddonBackend.List
            Throw New AddonFailure("This add-on provides columns only.")
        End Function

        Public Function Read(inner As String, target As String, progress As Action(Of Long, Long), token As CancellationToken) As Boolean Implements IAddonBackend.Read
            Throw New AddonFailure("This add-on provides columns only.")
        End Function

        Public Function Write(source As String, inner As String, progress As Action(Of Long, Long), token As CancellationToken) As Boolean Implements IAddonBackend.Write
            Throw New AddonFailure("This add-on provides columns only.")
        End Function

        Public Sub MakeFolder(inner As String) Implements IAddonBackend.MakeFolder
            Throw New AddonFailure("This add-on provides columns only.")
        End Sub

        Public Sub Delete(inner As String) Implements IAddonBackend.Delete
            Throw New AddonFailure("This add-on provides columns only.")
        End Sub
    End Class

End Module
