Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.IO.Compression
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Media.Imaging

' Preview kind displayed in the Quick View pane or window (FILEDO-0714, phase P07 of FILEDO-0384).
Public Enum QuickViewKind
    Empty = 0
    Text = 1
    Hex = 2
    Picture = 3
    Zip = 4
    Folder = 5
    Facts = 6
    Unreadable = 7
    Missing = 8
    VirtualItem = 9
End Enum

' One localized label/value metadata row shown in Quick View.
Public NotInheritable Class QuickViewFact
    Public ReadOnly Property Label As String
    Public ReadOnly Property Value As String

    Public Sub New(label As String, value As String)
        Me.Label = If(label, "")
        Me.Value = If(value, "")
    End Sub
End Class

' Parsed result of FileDO's read-only `sizes <folder> --depth 1 --json nohist` command.
Public NotInheritable Class QuickViewFolderSize
    Public Property Succeeded As Boolean
    Public Property TotalBytes As Long
    Public Property TotalFiles As Long
    Public Property TotalFolders As Long
    Public Property Incomplete As Boolean
    Public Property UnreadableCount As Long
    Public Property ErrorKind As String = ""
End Class

' Bounded preview payload produced off the UI thread by QuickViewContent.Load.
Public NotInheritable Class QuickViewData
    Public Property Kind As QuickViewKind = QuickViewKind.Empty
    Public Property SourcePath As String = ""
    Public Property DisplayName As String = ""
    Public Property TextContent As String = ""
    Public Property EncodingName As String = ""
    Public Property Image As BitmapSource
    Public Property ImageWidth As Integer
    Public Property ImageHeight As Integer
    Public Property IsTruncated As Boolean
    Public Property Notice As String = ""
    Public Property UsedPictureFallback As Boolean
    Public Property Facts As List(Of QuickViewFact) = New List(Of QuickViewFact)()
    Public Property CanCountFolderSize As Boolean
End Class

' Pure content classifier, bounded preview loader, zip reader, graceful fallback chain,
' and FileDO `sizes` CLI command builder/parser (FILEDO-0714, phase P07 of FILEDO-0384).
Public Module QuickViewContent

    Public Const DefaultMaxTextPreviewBytes As Integer = 64 * 1024
    Public Const DefaultMaxHexPreviewBytes As Integer = 16 * 1024
    Public Const DefaultMaxZipEntries As Integer = 200
    Public Const DefaultMaxImageEdge As Integer = 1024

    Private ReadOnly PictureExtensions As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase) From {
        ".jpg", ".jpeg", ".png", ".bmp", ".gif", ".tif", ".tiff", ".webp", ".ico"
    }

    Private ReadOnly TextExtensions As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase) From {
        ".txt", ".log", ".md", ".json", ".jsonl", ".xml", ".yaml", ".yml", ".ini", ".cfg", ".conf",
        ".csv", ".tsv", ".vb", ".cs", ".go", ".ps1", ".psm1", ".bat", ".cmd", ".sh", ".py", ".js",
        ".mjs", ".cjs", ".ts", ".tsx", ".jsx", ".css", ".html", ".htm", ".svg", ".sql", ".toml",
        ".wxs", ".wxl", ".props", ".targets", ".vbproj", ".csproj", ".sln", ".slnx", ".gitignore",
        ".editorconfig", ".env", ".lst"
    }

    Private ReadOnly OtherArchiveExtensions As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase) From {
        ".7z", ".rar", ".tar", ".gz", ".bz2", ".xz", ".tgz", ".tbz2", ".txz", ".cab", ".iso"
    }

    Public Function ClassifyExtension(filePath As String) As QuickViewKind
        If String.IsNullOrWhiteSpace(filePath) Then Return QuickViewKind.Empty
        Dim ext = ""
        Try
            ext = Path.GetExtension(filePath)
        Catch
            Return QuickViewKind.Facts
        End Try
        If String.Equals(ext, ".zip", StringComparison.OrdinalIgnoreCase) Then Return QuickViewKind.Zip
        If PictureExtensions.Contains(ext) Then Return QuickViewKind.Picture
        If TextExtensions.Contains(ext) Then Return QuickViewKind.Text
        Return QuickViewKind.Facts
    End Function

    Public Function IsOtherArchiveExtension(filePath As String) As Boolean
        If String.IsNullOrWhiteSpace(filePath) Then Return False
        Try
            Return OtherArchiveExtensions.Contains(Path.GetExtension(filePath))
        Catch
            Return False
        End Try
    End Function

    Public Function KindLabelKey(kind As QuickViewKind) As String
        Select Case kind
            Case QuickViewKind.Text : Return "qv.kind.text"
            Case QuickViewKind.Hex : Return "qv.kind.hex"
            Case QuickViewKind.Picture : Return "qv.kind.picture"
            Case QuickViewKind.Zip : Return "qv.kind.zip"
            Case QuickViewKind.Folder : Return "qv.kind.folder"
            Case QuickViewKind.Unreadable : Return "qv.kind.unreadable"
            Case QuickViewKind.Missing : Return "qv.kind.missing"
            Case QuickViewKind.VirtualItem : Return "qv.kind.virtual"
            Case Else : Return "qv.kind.facts"
        End Select
    End Function

    Public Function IsVirtualPath(path As String) As Boolean
        If String.IsNullOrWhiteSpace(path) Then Return False
        Dim trimmed = path.Trim()
        If WorkingListStore.IsWorkingListPath(trimmed) Then Return True
        ' Reject non-drive pseudo-URI schemes like archive:, fdsec:, device:.
        Dim colon = trimmed.IndexOf(":"c)
        If colon > 1 AndAlso Not trimmed.StartsWith("\\", StringComparison.Ordinal) Then
            Dim scheme = trimmed.Substring(0, colon)
            If scheme.All(Function(c) Char.IsLetterOrDigit(c) OrElse c = "-"c OrElse c = "_"c) Then
                Return True
            End If
        End If
        Return False
    End Function

    ' Checks whether a raw byte sample looks like human-readable text.
    Public Function IsLikelyTextSample(bytes As Byte(), length As Integer, detected As ViewerEncoding) As Boolean
        If bytes Is Nothing OrElse length <= 0 Then Return True
        Dim n = Math.Min(bytes.Length, length)
        If detected = ViewerEncoding.Utf16Le OrElse detected = ViewerEncoding.Utf16Be Then
            Return True
        End If
        Dim suspiciousControl As Integer = 0
        For i = 0 To n - 1
            Dim b = bytes(i)
            If b = 0 Then Return False
            If b < &H20 AndAlso b <> 9 AndAlso b <> 10 AndAlso b <> 13 AndAlso b <> 12 Then
                suspiciousControl += 1
            End If
        Next
        Return (suspiciousControl * 100L) <= (n * 15L)
    End Function

    ' Loads a bounded preview for a file or folder. Returns Nothing when cancelled.
    ' Never throws and never leaks raw exception text into user-visible strings.
    Public Function Load(filePath As String, lang As String,
                         Optional cancel As CancellationToken = Nothing,
                         Optional maxTextBytes As Integer = DefaultMaxTextPreviewBytes,
                         Optional maxHexBytes As Integer = DefaultMaxHexPreviewBytes,
                         Optional maxZipEntries As Integer = DefaultMaxZipEntries,
                         Optional maxImageEdge As Integer = DefaultMaxImageEdge,
                         Optional mode As String = "") As QuickViewData
        If cancel.IsCancellationRequested Then Return Nothing
        Dim effectiveLang = If(String.IsNullOrEmpty(lang), SharedPrefs.Language(), lang)
        Dim culture = SafeCulture(effectiveLang)

        If String.IsNullOrWhiteSpace(filePath) Then
            Return New QuickViewData With {.Kind = QuickViewKind.Empty}
        End If

        Dim trimmed = filePath.Trim()
        If IsVirtualPath(trimmed) Then
            Return New QuickViewData With {
                .Kind = QuickViewKind.VirtualItem,
                .SourcePath = trimmed,
                .DisplayName = trimmed,
                .Notice = CommanderText.T("qv.facts.virtual", effectiveLang),
                .Facts = New List(Of QuickViewFact) From {
                    New QuickViewFact(CommanderText.T("qv.facts.path", effectiveLang), trimmed),
                    New QuickViewFact(CommanderText.T("qv.facts.kind", effectiveLang), CommanderText.T("qv.kind.virtual", effectiveLang)),
                    New QuickViewFact(CommanderText.T("qv.facts.note", effectiveLang), CommanderText.T("qv.facts.virtual", effectiveLang))
                }
            }
        End If

        Dim fullPath As String
        Try
            fullPath = Path.GetFullPath(trimmed)
        Catch
            Return BuildMissing(trimmed, effectiveLang)
        End Try

        If cancel.IsCancellationRequested Then Return Nothing

        ' Check folder first.
        Try
            If Directory.Exists(fullPath) Then
                Return LoadFolder(fullPath, effectiveLang, culture)
            End If
        Catch
        End Try

        Dim info As FileInfo
        Try
            info = New FileInfo(fullPath)
            If Not info.Exists Then
                Return BuildMissing(fullPath, effectiveLang)
            End If
        Catch
            Return BuildMissing(fullPath, effectiveLang)
        End Try

        If cancel.IsCancellationRequested Then Return Nothing

        ' Settings > Viewer > "What quick view shows": every file as text or as hex, whatever its kind.
        If mode = ViewerOptions.QuickViewText OrElse mode = ViewerOptions.QuickViewHex Then
            Return LoadTextOrHexOrFacts(info, effectiveLang, culture, cancel, maxTextBytes, maxHexBytes,
                                        forceTextCheck:=mode = ViewerOptions.QuickViewText, fallbackFromPicture:=False,
                                        hexOnly:=mode = ViewerOptions.QuickViewHex)
        End If

        Dim viewerAddon = AddonViewerWiring.FindViewerFor(fullPath)
        If viewerAddon IsNot Nothing Then
            Return LoadFromViewerAddon(viewerAddon, info, effectiveLang, culture, cancel, maxTextBytes)
        End If

        Dim classified = ClassifyExtension(fullPath)
        Select Case classified
            Case QuickViewKind.Picture
                Dim picRes = ThumbnailCache.DecodeNonLockingWithStatus(fullPath, Math.Max(64, maxImageEdge), cancel, ThumbnailCache.DefaultMaxDecodeFileBytes)
                If picRes.Status = ThumbnailStatus.Cancelled OrElse cancel.IsCancellationRequested Then
                    Return Nothing
                End If
                If picRes.Status = ThumbnailStatus.Ok AndAlso picRes.Image IsNot Nothing Then
                    Dim facts = BuildFileFacts(info, QuickViewKind.Picture, effectiveLang, culture)
                    ' The preview is decoded smaller, so the facts name the file's own size.
                    Dim ownWidth = If(picRes.SourceWidth > 0, picRes.SourceWidth, picRes.Image.PixelWidth)
                    Dim ownHeight = If(picRes.SourceHeight > 0, picRes.SourceHeight, picRes.Image.PixelHeight)
                    facts.Add(New QuickViewFact(CommanderText.T("qv.facts.dimensions", effectiveLang),
                                                ownWidth.ToString(CultureInfo.InvariantCulture) & " x " &
                                                ownHeight.ToString(CultureInfo.InvariantCulture)))
                    Return New QuickViewData With {
                        .Kind = QuickViewKind.Picture,
                        .SourcePath = fullPath,
                        .DisplayName = info.Name,
                        .Image = picRes.Image,
                        .ImageWidth = ownWidth,
                        .ImageHeight = ownHeight,
                        .Facts = facts
                    }
                End If
                ' Picture decode failed -> graceful fallback chain: text -> hex -> facts.
                Return LoadTextOrHexOrFacts(info, effectiveLang, culture, cancel, maxTextBytes, maxHexBytes, forceTextCheck:=False, fallbackFromPicture:=True)

            Case QuickViewKind.Zip
                Dim zipData = LoadZip(info, effectiveLang, culture, cancel, Math.Max(1, maxZipEntries))
                If cancel.IsCancellationRequested Then Return Nothing
                If zipData IsNot Nothing Then Return zipData
                ' Corrupt or unreadable zip -> fall back cleanly to text/hex/facts.
                Return LoadTextOrHexOrFacts(info, effectiveLang, culture, cancel, maxTextBytes, maxHexBytes, forceTextCheck:=False, fallbackFromPicture:=False)

            Case QuickViewKind.Text
                Return LoadTextOrHexOrFacts(info, effectiveLang, culture, cancel, maxTextBytes, maxHexBytes, forceTextCheck:=True, fallbackFromPicture:=False)

            Case Else
                If IsOtherArchiveExtension(fullPath) Then
                    Dim facts = BuildFileFacts(info, QuickViewKind.Facts, effectiveLang, culture)
                    Dim note = CommanderText.T("qv.facts.otherArchive", effectiveLang)
                    facts.Add(New QuickViewFact(CommanderText.T("qv.facts.note", effectiveLang), note))
                    Return New QuickViewData With {
                        .Kind = QuickViewKind.Facts,
                        .SourcePath = fullPath,
                        .DisplayName = info.Name,
                        .Notice = note,
                        .Facts = facts
                    }
                End If
                Return LoadTextOrHexOrFacts(info, effectiveLang, culture, cancel, maxTextBytes, maxHexBytes, forceTextCheck:=False, fallbackFromPicture:=False)
        End Select
    End Function

    Private Function LoadFromViewerAddon(addon As AddonDefinition, info As FileInfo, lang As String, culture As CultureInfo,
                                         cancel As CancellationToken, maxTextBytes As Integer) As QuickViewData
        Dim res = AddonViewerWiring.RequestView(addon.Id, info.FullName, cancel, lang)
        If cancel.IsCancellationRequested Then Return Nothing
        If Not res.Ok Then
            Dim failFacts = BuildFileFacts(info, QuickViewKind.Unreadable, lang, culture)
            failFacts.Add(New QuickViewFact(AddonTexts.T("addon.viewer.source", lang), addon.Name))
            failFacts.Add(New QuickViewFact(CommanderText.T("qv.facts.note", lang), res.Problem))
            Return New QuickViewData With {
                .Kind = QuickViewKind.Unreadable,
                .SourcePath = info.FullName,
                .DisplayName = info.Name,
                .Notice = res.Problem,
                .Facts = failFacts
            }
        End If
        Dim cap = Math.Max(TextViewerBuffer.MinWindowSize, maxTextBytes)
        Dim body = If(res.Text, "")
        Dim truncated = body.Length > cap
        Dim notice = ""
        If truncated Then
            body = body.Substring(0, cap)
            notice = String.Format(culture, CommanderText.T("qv.truncated.text", lang), FormatBytesExact(cap, culture))
        End If
        Dim facts = BuildFileFacts(info, QuickViewKind.Text, lang, culture)
        facts.Add(New QuickViewFact(AddonTexts.T("addon.viewer.source", lang), addon.Name))
        Return New QuickViewData With {
            .Kind = QuickViewKind.Text,
            .SourcePath = info.FullName,
            .DisplayName = If(String.IsNullOrWhiteSpace(res.Title), info.Name, res.Title),
            .TextContent = body,
            .IsTruncated = truncated,
            .Notice = notice,
            .Facts = facts
        }
    End Function

    Private Function LoadFolder(fullPath As String, lang As String, culture As CultureInfo) As QuickViewData
        Dim dirInfo As New DirectoryInfo(fullPath)
        Dim facts As New List(Of QuickViewFact) From {
            New QuickViewFact(CommanderText.T("qv.facts.name", lang), If(String.IsNullOrEmpty(dirInfo.Name), fullPath, dirInfo.Name)),
            New QuickViewFact(CommanderText.T("qv.facts.path", lang), fullPath),
            New QuickViewFact(CommanderText.T("qv.facts.kind", lang), CommanderText.T("qv.kind.folder", lang))
        }
        Try
            facts.Add(New QuickViewFact(CommanderText.T("qv.facts.modified", lang), FormatDate(dirInfo.LastWriteTime, culture)))
            facts.Add(New QuickViewFact(CommanderText.T("qv.facts.created", lang), FormatDate(dirInfo.CreationTime, culture)))
            facts.Add(New QuickViewFact(CommanderText.T("qv.facts.attributes", lang), FormatAttributes(dirInfo.Attributes, lang)))
        Catch
        End Try
        Return New QuickViewData With {
            .Kind = QuickViewKind.Folder,
            .SourcePath = fullPath,
            .DisplayName = If(String.IsNullOrEmpty(dirInfo.Name), fullPath, dirInfo.Name),
            .Facts = facts,
            .CanCountFolderSize = True
        }
    End Function

    Private Function LoadZip(info As FileInfo, lang As String, culture As CultureInfo,
                             cancel As CancellationToken, maxEntries As Integer) As QuickViewData
        Dim sb As New StringBuilder()
        Dim totalFiles As Integer = 0
        Dim totalFolders As Integer = 0
        Dim totalUncompressed As Long = 0
        Dim shown As Integer = 0
        Dim totalEntries As Integer = 0
        Try
            Using fs As New FileStream(info.FullName, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Using archive As New ZipArchive(fs, ZipArchiveMode.Read, leaveOpen:=False)
                    For Each entry In archive.Entries
                        If cancel.IsCancellationRequested Then Return Nothing
                        totalEntries += 1
                        Dim isDir = entry.FullName.EndsWith("/", StringComparison.Ordinal) OrElse entry.FullName.EndsWith("\", StringComparison.Ordinal)
                        If isDir Then
                            totalFolders += 1
                        Else
                            totalFiles += 1
                            totalUncompressed += entry.Length
                        End If
                        If shown < maxEntries Then
                            If shown > 0 Then sb.Append(vbLf)
                            If isDir Then
                                sb.Append("[DIR]  ").Append(entry.FullName)
                            Else
                                sb.Append(PanelCounts.SizeText(entry.Length, culture).PadLeft(8)).Append("  ").Append(entry.FullName)
                            End If
                            shown += 1
                        End If
                    Next
                End Using
            End Using
        Catch
            Return Nothing
        End Try

        Dim truncated = totalEntries > maxEntries
        Dim summary = String.Format(culture, CommanderText.T("qv.zip.summary", lang),
                                    totalFiles.ToString("N0", culture),
                                    totalFolders.ToString("N0", culture),
                                    FormatBytesExact(totalUncompressed, culture))
        Dim notice = ""
        If totalEntries = 0 Then
            sb.Append(CommanderText.T("qv.zip.empty", lang))
        ElseIf truncated Then
            notice = String.Format(culture, CommanderText.T("qv.truncated.zip", lang), maxEntries.ToString("N0", culture), totalEntries.ToString("N0", culture))
        End If
        Dim facts = BuildFileFacts(info, QuickViewKind.Zip, lang, culture)
        facts.Add(New QuickViewFact(CommanderText.T("qv.facts.note", lang), summary))
        Return New QuickViewData With {
            .Kind = QuickViewKind.Zip,
            .SourcePath = info.FullName,
            .DisplayName = info.Name,
            .TextContent = sb.ToString(),
            .IsTruncated = truncated,
            .Notice = notice,
            .Facts = facts
        }
    End Function

    ' Fallback chain: try Text (via TextViewerBuffer) -> else Hex (via TextViewerBuffer) -> else Facts/Unreadable.
    Private Function LoadTextOrHexOrFacts(info As FileInfo, lang As String, culture As CultureInfo,
                                          cancel As CancellationToken, maxTextBytes As Integer, maxHexBytes As Integer,
                                          forceTextCheck As Boolean, fallbackFromPicture As Boolean,
                                          Optional hexOnly As Boolean = False) As QuickViewData
        If cancel.IsCancellationRequested Then Return Nothing
        Dim textCap = Math.Max(TextViewerBuffer.MinWindowSize, maxTextBytes)
        Dim hexCap = Math.Max(TextViewerBuffer.MinWindowSize, maxHexBytes)
        Try
            ' Probe a small head sample without holding any write lock.
            Dim sampleSize As Integer = 0
            Dim sample As Byte()
            Using fs As New FileStream(info.FullName, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Dim want = CInt(Math.Min(fs.Length, 4096L))
                sample = New Byte(Math.Max(0, want - 1)) {}
                If want > 0 Then
                    sampleSize = fs.Read(sample, 0, want)
                End If
            End Using

            If cancel.IsCancellationRequested Then Return Nothing

            Dim bomLen As Integer = 0
            Dim detected = TextViewerBuffer.DetectEncoding(sample, sampleSize, bomLen)
            Dim looksText = IsLikelyTextSample(sample, sampleSize, detected)

            If Not hexOnly AndAlso (forceTextCheck OrElse looksText) Then
                Using buf As New TextViewerBuffer(info.FullName, textCap)
                    buf.Mode = ViewerMode.Text
                    Dim page = buf.ReadWindow(0, lang:=lang)
                    Dim truncated = buf.FileLength > textCap
                    Dim facts = BuildFileFacts(info, QuickViewKind.Text, lang, culture)
                    facts.Add(New QuickViewFact(CommanderText.T("qv.facts.encoding", lang), page.EncodingName))
                    Dim notices As New List(Of String)()
                    If fallbackFromPicture Then
                        notices.Add(String.Format(culture, CommanderText.T("qv.fallback.picture", lang), CommanderText.T("qv.kind.text", lang)))
                    End If
                    If truncated Then
                        notices.Add(String.Format(culture, CommanderText.T("qv.truncated.text", lang), FormatBytesExact(textCap, culture)))
                    End If
                    Return New QuickViewData With {
                        .Kind = QuickViewKind.Text,
                        .SourcePath = info.FullName,
                        .DisplayName = info.Name,
                        .TextContent = page.Text,
                        .EncodingName = page.EncodingName,
                        .IsTruncated = truncated,
                        .Notice = String.Join(" ", notices),
                        .UsedPictureFallback = fallbackFromPicture,
                        .Facts = facts
                    }
                End Using
            End If

            ' Empty files were already caught as text; non-text binary files show bounded hex preview.
            Using buf As New TextViewerBuffer(info.FullName, hexCap)
                buf.Mode = ViewerMode.Hex
                buf.HexBytesPerLine = 16
                Dim page = buf.ReadWindow(0, lang:=lang)
                Dim truncated = buf.FileLength > hexCap
                Dim facts = BuildFileFacts(info, QuickViewKind.Hex, lang, culture)
                Dim notices As New List(Of String)()
                If fallbackFromPicture Then
                    notices.Add(String.Format(culture, CommanderText.T("qv.fallback.picture", lang), CommanderText.T("qv.kind.hex", lang)))
                End If
                If truncated Then
                    notices.Add(String.Format(culture, CommanderText.T("qv.truncated.text", lang), FormatBytesExact(hexCap, culture)))
                End If
                Return New QuickViewData With {
                    .Kind = QuickViewKind.Hex,
                    .SourcePath = info.FullName,
                    .DisplayName = info.Name,
                    .TextContent = page.Text,
                    .IsTruncated = truncated,
                    .Notice = String.Join(" ", notices),
                    .UsedPictureFallback = fallbackFromPicture,
                    .Facts = facts
                }
            End Using
        Catch
            Dim facts = BuildFileFacts(info, QuickViewKind.Unreadable, lang, culture)
            Dim note = CommanderText.T("qv.facts.unreadable", lang)
            If fallbackFromPicture Then
                note = String.Format(culture, CommanderText.T("qv.fallback.picture", lang), CommanderText.T("qv.kind.facts", lang)) & " " & note
            End If
            facts.Add(New QuickViewFact(CommanderText.T("qv.facts.note", lang), note))
            Return New QuickViewData With {
                .Kind = QuickViewKind.Unreadable,
                .SourcePath = info.FullName,
                .DisplayName = info.Name,
                .Notice = note,
                .UsedPictureFallback = fallbackFromPicture,
                .Facts = facts
            }
        End Try
    End Function

    Private Function BuildMissing(path As String, lang As String) As QuickViewData
        Dim name = path
        Try
            Dim n = IO.Path.GetFileName(path.TrimEnd("\"c, "/"c))
            If Not String.IsNullOrEmpty(n) Then name = n
        Catch
        End Try
        Dim note = CommanderText.T("qv.facts.missing", lang)
        Return New QuickViewData With {
            .Kind = QuickViewKind.Missing,
            .SourcePath = path,
            .DisplayName = name,
            .Notice = note,
            .Facts = New List(Of QuickViewFact) From {
                New QuickViewFact(CommanderText.T("qv.facts.name", lang), name),
                New QuickViewFact(CommanderText.T("qv.facts.path", lang), path),
                New QuickViewFact(CommanderText.T("qv.facts.kind", lang), CommanderText.T("qv.kind.missing", lang)),
                New QuickViewFact(CommanderText.T("qv.facts.note", lang), note)
            }
        }
    End Function

    Private Function BuildFileFacts(info As FileInfo, kind As QuickViewKind, lang As String, culture As CultureInfo) As List(Of QuickViewFact)
        Dim facts As New List(Of QuickViewFact) From {
            New QuickViewFact(CommanderText.T("qv.facts.name", lang), info.Name),
            New QuickViewFact(CommanderText.T("qv.facts.path", lang), info.FullName),
            New QuickViewFact(CommanderText.T("qv.facts.kind", lang), CommanderText.T(KindLabelKey(kind), lang))
        }
        Try
            facts.Add(New QuickViewFact(CommanderText.T("qv.facts.size", lang), FormatBytesExact(info.Length, culture)))
            facts.Add(New QuickViewFact(CommanderText.T("qv.facts.modified", lang), FormatDate(info.LastWriteTime, culture)))
            facts.Add(New QuickViewFact(CommanderText.T("qv.facts.created", lang), FormatDate(info.CreationTime, culture)))
            facts.Add(New QuickViewFact(CommanderText.T("qv.facts.attributes", lang), FormatAttributes(info.Attributes, lang)))
        Catch
        End Try
        Return facts
    End Function

    Public Function FormatAttributes(attrs As FileAttributes, lang As String) As String
        Dim parts As New List(Of String)()
        If (attrs And FileAttributes.Directory) <> 0 Then parts.Add(CommanderText.T("qv.facts.directory", lang))
        If (attrs And FileAttributes.ReadOnly) <> 0 Then parts.Add(CommanderText.T("qv.facts.readonly", lang))
        If (attrs And FileAttributes.Hidden) <> 0 Then parts.Add(CommanderText.T("qv.facts.hidden", lang))
        If (attrs And FileAttributes.System) <> 0 Then parts.Add(CommanderText.T("qv.facts.system", lang))
        If (attrs And FileAttributes.Archive) <> 0 Then parts.Add(CommanderText.T("qv.facts.archive", lang))
        If parts.Count = 0 Then Return CommanderText.T("qv.attr.none", lang)
        Return String.Join(", ", parts)
    End Function

    Public Function FormatBytesExact(bytes As Long, culture As CultureInfo) As String
        Dim safe = Math.Max(0L, bytes)
        Dim exactText = safe.ToString("N0", culture) & PanelCounts.SizeUnits(culture)(0)
        Dim shortText = PanelCounts.SizeText(safe, culture)
        If String.Equals(shortText, exactText, StringComparison.Ordinal) Then
            Return exactText
        End If
        Return shortText & " (" & exactText & ")"
    End Function

    Private Function FormatDate(dt As DateTime, culture As CultureInfo) As String
        Return dt.ToString("yyyy-MM-dd HH:mm:ss", culture)
    End Function

    Private Function SafeCulture(code As String) As CultureInfo
        Try
            Return CultureInfo.GetCultureInfo(code)
        Catch
            Return CultureInfo.InvariantCulture
        End Try
    End Function

    ' ---- FileDO folder item count & total size -------------------------------------------------------

    ' Builds arguments for FileDO's read-only `sizes` verb (advertises --depth, --json, nohist).
    Public Function BuildFolderSizeArgs(folderPath As String) As String()
        Return New String() {"sizes", folderPath, "--depth", "1", "--json", "nohist"}
    End Function

    ' Parses stdout from `filedo sizes <path> --depth 1 --json nohist` (handles both single JSON
    ' result object and CLI-EVENT-STREAM JSONL output).
    Public Function ParseFolderSizeOutput(stdout As String) As QuickViewFolderSize
        If String.IsNullOrWhiteSpace(stdout) Then
            Return New QuickViewFolderSize With {.Succeeded = False, .ErrorKind = "failed"}
        End If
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

            Dim target As JsonObject = obj
            Dim kindNode = obj("kind")
            If kindNode IsNot Nothing Then
                Dim kindStr = kindNode.ToString()
                If String.Equals(kindStr, "result", StringComparison.OrdinalIgnoreCase) Then
                    Dim dataObj = TryCast(obj("data"), JsonObject)
                    If dataObj IsNot Nothing Then target = dataObj
                Else
                    Continue For
                End If
            End If

            Dim numbers = TryCast(target("numbers"), JsonObject)
            Dim statusStr = If(target("status")?.ToString(), "")
            Dim exitCode As Integer = -1
            If target("exitCode") IsNot Nothing Then
                Integer.TryParse(target("exitCode").ToString(), NumberStyles.Integer, CultureInfo.InvariantCulture, exitCode)
            End If
            If String.Equals(statusStr, "stopped", StringComparison.OrdinalIgnoreCase) OrElse exitCode = 16 Then
                Return New QuickViewFolderSize With {.Succeeded = False, .ErrorKind = "stopped"}
            End If

            If numbers IsNot Nothing AndAlso numbers("totalBytes") IsNot Nothing Then
                Dim innerData = TryCast(target("data"), JsonObject)
                Dim incomplete = False
                If innerData IsNot Nothing AndAlso innerData("incomplete") IsNot Nothing Then
                    Boolean.TryParse(innerData("incomplete").ToString(), incomplete)
                End If
                Dim unrCount As Long = 0
                If numbers("unreadableEntries") IsNot Nothing Then
                    Long.TryParse(numbers("unreadableEntries").ToString(), NumberStyles.Integer, CultureInfo.InvariantCulture, unrCount)
                End If
                If unrCount > 0 Then incomplete = True
                Return New QuickViewFolderSize With {
                    .Succeeded = True,
                    .TotalBytes = ParseLong(numbers("totalBytes")),
                    .TotalFiles = ParseLong(numbers("totalFiles")),
                    .TotalFolders = ParseLong(numbers("totalFolders")),
                    .Incomplete = incomplete,
                    .UnreadableCount = unrCount
                }
            End If
        Next
        Return New QuickViewFolderSize With {.Succeeded = False, .ErrorKind = "failed"}
    End Function

    Private Function ParseLong(node As JsonNode) As Long
        If node Is Nothing Then Return 0L
        Dim v As Long = 0
        If Long.TryParse(node.ToString(), NumberStyles.Integer, CultureInfo.InvariantCulture, v) Then Return v
        Dim d As Double = 0
        If Double.TryParse(node.ToString(), NumberStyles.Float, CultureInfo.InvariantCulture, d) Then Return CLng(Math.Round(d))
        Return 0L
    End Function

    ' Runs `filedo.exe sizes <folderPath> --depth 1 --json nohist` off the UI thread with cooperative kill on cancel.
    Public Async Function CountFolderSizeAsync(fileDoExe As String, folderPath As String, cancel As CancellationToken) As Task(Of QuickViewFolderSize)
        If cancel.IsCancellationRequested Then
            Return New QuickViewFolderSize With {.Succeeded = False, .ErrorKind = "stopped"}
        End If
        If String.IsNullOrWhiteSpace(fileDoExe) OrElse Not File.Exists(fileDoExe) Then
            Return New QuickViewFolderSize With {.Succeeded = False, .ErrorKind = "no-filedo"}
        End If
        If String.IsNullOrWhiteSpace(folderPath) OrElse Not Directory.Exists(folderPath) Then
            Return New QuickViewFolderSize With {.Succeeded = False, .ErrorKind = "failed"}
        End If

        Dim psi As New ProcessStartInfo With {
            .FileName = fileDoExe,
            .UseShellExecute = False,
            .CreateNoWindow = True,
            .RedirectStandardOutput = True,
            .RedirectStandardError = True,
            .StandardOutputEncoding = Encoding.UTF8,
            .StandardErrorEncoding = Encoding.UTF8
        }
        For Each arg In BuildFolderSizeArgs(folderPath)
            psi.ArgumentList.Add(arg)
        Next

        Try
            Using proc = Process.Start(psi)
                If proc Is Nothing Then
                    Return New QuickViewFolderSize With {.Succeeded = False, .ErrorKind = "failed"}
                End If
                Using reg = cancel.Register(Sub()
                                                Try
                                                    If Not proc.HasExited Then proc.Kill(True)
                                                Catch
                                                End Try
                                            End Sub)
                    Dim stdoutTask = proc.StandardOutput.ReadToEndAsync()
                    Dim stderrTask = proc.StandardError.ReadToEndAsync()
                    Await proc.WaitForExitAsync(cancel).ConfigureAwait(False)
                    If cancel.IsCancellationRequested Then
                        Return New QuickViewFolderSize With {.Succeeded = False, .ErrorKind = "stopped"}
                    End If
                    Dim stdout = Await stdoutTask.ConfigureAwait(False)
                    Dim unusedErr = Await stderrTask.ConfigureAwait(False)
                    Return ParseFolderSizeOutput(stdout)
                End Using
            End Using
        Catch ex As OperationCanceledException
            Return New QuickViewFolderSize With {.Succeeded = False, .ErrorKind = "stopped"}
        Catch
            Return New QuickViewFolderSize With {.Succeeded = False, .ErrorKind = "failed"}
        End Try
    End Function

End Module
