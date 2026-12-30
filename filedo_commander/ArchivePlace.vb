Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Nodes
Imports System.Threading

' The panel's places beyond plain folders (FILEDO-0444). A place is named by a path, so tabs, history,
' the path line, Back and ".." work unchanged: a plain folder, or a path that runs through a zip file
' ("D:\Mail\2024.zip\letters"). A zip is read through FileDO ("filedo archive list --json") off the screen
' thread with the panel's time limit. Commander never changes an archive itself: copies out and in are
' FileDO jobs, and another program only ever gets a temporary copy. The later places of M5 (the 7-Zip
' kinds, containers, network devices, Received, the phone) answer the same questions: is this path mine,
' list it, copy one item out.
Public Module Places

    ' Which kinds go to 7-Zip and which to FMS_Win without it (settings; their page comes with P17).
    Public Const SevenZipKindsSetting As String = "archives.sevenZipKinds"
    Public Const FmsKindsSetting As String = "archives.fmsKinds"
    Public ReadOnly DefaultSevenZipKinds As String() = {"7z", "rar", "tar", "gz", "iso"}
    Public ReadOnly DefaultFmsKinds As String() = {"7z", "rar", "cbz", "cbr"}
    ' The kinds that can be added to (a zip by FileDO, 7z and tar by 7-Zip); every other kind is read-only.
    Private ReadOnly Updatable As String() = {"zip", "7z", "tar"}

    Public Property SevenZipKinds As String() = DefaultSevenZipKinds
    Public Property FmsKinds As String() = DefaultFmsKinds

    ' A setting's kinds ("7z rar .."); the default when it names none.
    Public Function KindsOf(text As String, fallback As String()) As String()
        Dim kinds = If(text, "").Split({" "c, ","c, ";"c}, StringSplitOptions.RemoveEmptyEntries).
            Select(Function(k) k.TrimStart("."c).ToLowerInvariant()).Where(Function(k) k.Length > 0 AndAlso k <> "zip").Distinct().ToArray()
        Return If(kinds.Length = 0, fallback, kinds)
    End Function

    Private Function KindOf_(name As String) As String
        Return PanelItem.ExtensionOf(If(name, "")).ToLowerInvariant()
    End Function

    ' The kinds a panel opens: zip, and with 7-Zip on this PC its kinds.
    Public ReadOnly Property ArchiveKinds As String()
        Get
            If SevenZip.Found Is Nothing Then Return {"zip"}
            Return {"zip"}.Concat(SevenZipKinds).ToArray()
        End Get
    End Property

    ' 7-Zip is looked for only when a name of one of its kinds is asked about.
    Public Function IsArchiveName(name As String) As Boolean
        Dim kind = KindOf_(name)
        Return kind = "zip" OrElse (SevenZipKinds.Contains(kind) AndAlso SevenZip.Found IsNot Nothing)
    End Function

    Public Function IsZipName(name As String) As Boolean
        Return KindOf_(name) = "zip"
    End Function

    Public Function CanAddTo(archive As String) As Boolean
        Return Updatable.Contains(KindOf_(archive))
    End Function

    ' The archive file a path runs through (the archive itself or a folder inside it); Nothing for a plain folder.
    Public Function ArchiveOf(folder As String) As String
        If String.IsNullOrEmpty(folder) Then Return Nothing
        Dim full As String
        Try
            full = Path.GetFullPath(folder).TrimEnd("\"c)
        Catch
            Return Nothing
        End Try
        Dim at = 0
        Do
            Dim slash = full.IndexOf("\"c, at)
            Dim part = If(slash < 0, full, full.Substring(0, slash))
            If IsArchiveName(part) AndAlso File.Exists(part) Then Return part
            If slash < 0 Then Return Nothing
            at = slash + 1
        Loop
    End Function

    Public Function IsInsideArchive(folder As String) As Boolean
        Return ArchiveOf(folder) IsNot Nothing
    End Function

    ' The folder inside the archive with "/" between names; "" at the archive's top.
    Public Function InnerOf(folder As String, archive As String) As String
        Dim full = Path.GetFullPath(folder).TrimEnd("\"c)
        If full.Length <= archive.Length Then Return ""
        Return full.Substring(archive.Length + 1).Replace("\"c, "/"c)
    End Function

    ' An entry's name in the archive: the inner folder and the name.
    Public Function EntryOf(inner As String, name As String) As String
        Return If(String.IsNullOrEmpty(inner), name, inner & "/" & name)
    End Function

    ' FileDO's command-line program: FILEDO_CLI, beside Commander or installed, else on the PATH.
    Public Function FindCli() As String
        Dim chosen = Environment.GetEnvironmentVariable("FILEDO_CLI")
        If Not String.IsNullOrEmpty(chosen) AndAlso File.Exists(chosen) Then Return chosen
        Dim found = CommandLineRun.FindFileDoCli()
        If found IsNot Nothing Then Return found
        For Each folderOnPath In If(Environment.GetEnvironmentVariable("PATH"), "").Split(";"c)
            Try
                Dim candidate = Path.Combine(folderOnPath.Trim(), "filedo.exe")
                If folderOnPath.Trim().Length > 0 AndAlso File.Exists(candidate) Then Return candidate
            Catch
            End Try
        Next
        Return Nothing
    End Function

    ' A run this window starts itself is the owner's in FileDO's history and run cards; without the mark FileDO
    ' takes it for a script's. Jobs handed to the tray carry the mark in their own arguments (JobClient).
    Friend Sub MarkOwner(info As ProcessStartInfo)
        info.Environment("FILEDO_ORIGIN") = "owner"
    End Sub

    ' Runs FileDO with the arguments and answers raw UTF-8 stdout bytes (exitCode set); Nothing when it could not
    ' start, was cancelled or did not end within the limit (it is stopped then).
    Friend Function RunFileDoBytes(cli As String, args As IEnumerable(Of String), token As CancellationToken, limit As TimeSpan,
                                   ByRef exitCode As Integer) As Byte()
        exitCode = -1
        Dim info As New ProcessStartInfo(cli) With {.UseShellExecute = False, .CreateNoWindow = True, .RedirectStandardOutput = True,
                                                    .RedirectStandardError = True}
        MarkOwner(info)
        For Each a In args
            info.ArgumentList.Add(a)
        Next
        Dim p As Process
        Try
            p = Process.Start(info)
        Catch
            Return Nothing
        End Try
        If p Is Nothing Then Return Nothing
        Using p
            Using ms As New MemoryStream()
                Dim output = p.StandardOutput.BaseStream.CopyToAsync(ms)
                Dim errors = p.StandardError.ReadToEndAsync()
                Dim watch = Stopwatch.StartNew()
                Do Until p.WaitForExit(50)
                    If token.IsCancellationRequested OrElse watch.Elapsed > limit Then
                        Try
                            p.Kill(True)
                        Catch
                        End Try
                        Return Nothing
                    End If
                Loop
                p.WaitForExit()
                output.GetAwaiter().GetResult()
                exitCode = p.ExitCode
                Return ms.ToArray()
            End Using
        End Using
    End Function

    ' Runs FileDO with the arguments and answers its JSON envelope (exitCode set); Nothing when it could not
    ' start, was cancelled or did not end within the limit (it is stopped then).
    Public Function RunFileDo(cli As String, args As IEnumerable(Of String), token As CancellationToken, limit As TimeSpan,
                              ByRef exitCode As Integer) As JsonNode
        exitCode = -1
        Dim info As New ProcessStartInfo(cli) With {.UseShellExecute = False, .CreateNoWindow = True, .RedirectStandardOutput = True,
                                                    .RedirectStandardError = True, .StandardOutputEncoding = New UTF8Encoding(False)}
        MarkOwner(info)
        For Each a In args
            info.ArgumentList.Add(a)
        Next
        Dim p As Process
        Try
            p = Process.Start(info)
        Catch
            Return Nothing
        End Try
        If p Is Nothing Then Return Nothing
        Using p
            Dim output = p.StandardOutput.ReadToEndAsync()
            Dim errors = p.StandardError.ReadToEndAsync()
            Dim watch = Stopwatch.StartNew()
            Do Until p.WaitForExit(50)
                If token.IsCancellationRequested OrElse watch.Elapsed > limit Then
                    Try
                        p.Kill(True)
                    Catch
                    End Try
                    Return Nothing
                End If
            Loop
            p.WaitForExit()
            exitCode = p.ExitCode
            Return RunProcess.ParseAnswer(output.Result)
        End Using
    End Function

    ' The words of a FileDO answer that did not end well.
    Public Function ProblemOf(answer As JsonNode, exitCode As Integer) As String
        Dim text As String = Nothing
        Try
            text = If(answer?("message")?.ToString(), answer?("error")?.ToString())
        Catch
        End Try
        Return If(String.IsNullOrWhiteSpace(text), "exit " & exitCode.ToString(CultureInfo.InvariantCulture), text)
    End Function
End Module

' One entry of a zip as "filedo archive list --json" gives it: "/" between names, no trailing "/".
Public NotInheritable Class ArchiveEntry
    Public Property Path As String
    Public Property IsFolder As Boolean
    Public Property Size As Long
    Public Property Modified As DateTime
End Class

' Zips in a panel: listing (kept while the file's size and time stay the same) and copying one item out.
Public NotInheritable Class ArchivePlace
    Implements IVirtualSource

    Public Shared ReadOnly Property Current As New ArchivePlace()

    ' The read error codes the panel's message knows besides Windows' own (TimedRead.ErrorText).
    Public Const NoFileDo As Integer = -44401
    Public Const Unreadable As Integer = -44402
    Private Const PathNotFound As Integer = 3

    ' FileDO's command-line program; Nothing = Places.FindCli.
    Public Property FileDoCli As String
    ' How long one listing may take before FileDO is stopped (the panel gives up earlier on its own).
    Public Property ListLimit As TimeSpan = TimeSpan.FromSeconds(60)

    Private ReadOnly _cache As New Dictionary(Of String, Tuple(Of Long, DateTime, List(Of ArchiveEntry)))(StringComparer.OrdinalIgnoreCase)

    Private Function Cli() As String
        If Not String.IsNullOrEmpty(FileDoCli) AndAlso File.Exists(FileDoCli) Then Return FileDoCli
        Return Places.FindCli()
    End Function

    ' The entries of one archive; Nothing with errorCode set when they cannot be read.
    Public Function Entries(archive As String, token As CancellationToken, ByRef errorCode As Integer) As List(Of ArchiveEntry)
        errorCode = 0
        Dim info As FileInfo
        Try
            info = New FileInfo(archive)
            If Not info.Exists Then
                errorCode = PathNotFound
                Return Nothing
            End If
        Catch
            errorCode = PathNotFound
            Return Nothing
        End Try
        SyncLock _cache
            Dim kept As Tuple(Of Long, DateTime, List(Of ArchiveEntry)) = Nothing
            If _cache.TryGetValue(archive, kept) AndAlso kept.Item1 = info.Length AndAlso kept.Item2 = info.LastWriteTimeUtc Then Return kept.Item3
        End SyncLock
        Dim list As List(Of ArchiveEntry)
        If Places.IsZipName(archive) Then
            Dim exe = Cli()
            If exe Is Nothing Then
                errorCode = NoFileDo
                Return Nothing
            End If
            Dim code = 0
            Dim raw = Places.RunFileDoBytes(exe, {"archive", "list", archive, "--json", "nohist"}, token, ListLimit, code)
            If token.IsCancellationRequested Then Return Nothing
            If raw Is Nothing OrElse code <> 0 Then
                errorCode = Unreadable
                Return Nothing
            End If
            list = ParseAnswerJson(raw)
            If list Is Nothing Then
                errorCode = Unreadable
                Return Nothing
            End If
        Else
            ' FILEDO-0445: the other kinds are read from 7-Zip's machine-readable listing.
            Dim answer = SevenZip.Run(SevenZip.ListArgs(archive), token, SevenZip.ListLimit)
            If token.IsCancellationRequested Then Return Nothing
            If Not answer.Ok AndAlso Not answer.Warnings Then
                errorCode = Unreadable
                Return Nothing
            End If
            list = SevenZip.ParseListing(answer.Output, archive)
        End If
        SyncLock _cache
            _cache(archive) = Tuple.Create(info.Length, info.LastWriteTimeUtc, list)
        End SyncLock
        Return list
    End Function

    Friend Shared ExtractCallCountForTest As Integer
    Friend Shared LastExtractArgsForTest As String()

    Friend Shared Function ParseAnswerJson(text As String) As List(Of ArchiveEntry)
        If String.IsNullOrEmpty(text) Then Return Nothing
        Return ParseAnswerJson(Encoding.UTF8.GetBytes(text))
    End Function

    Friend Shared Function ParseAnswerJson(utf8 As Byte()) As List(Of ArchiveEntry)
        If utf8 Is Nothing OrElse utf8.Length = 0 Then Return Nothing
        Dim startMin = 0
        If utf8.Length >= 3 AndAlso utf8(0) = &HEF AndAlso utf8(1) = &HBB AndAlso utf8(2) = &HBF Then startMin = 3
        Dim lineEnd = utf8.Length
        While lineEnd > startMin
            Dim nl = Array.LastIndexOf(utf8, CByte(10), lineEnd - 1, lineEnd - startMin)
            Dim lineStart = If(nl < 0, startMin, nl + 1)
            Dim s = lineStart
            Dim e = lineEnd
            While s < e AndAlso utf8(s) <= 32
                s += 1
            End While
            While e > s AndAlso utf8(e - 1) <= 32
                e -= 1
            End While
            lineEnd = If(nl < 0, startMin, nl)
            If s >= e OrElse utf8(s) <> CByte(123) Then Continue While ' "{"
            Try
                Using doc = JsonDocument.Parse(New ReadOnlyMemory(Of Byte)(utf8, s, e - s))
                    Dim root = doc.RootElement
                    If root.ValueKind <> JsonValueKind.Object Then Continue While
                    Dim dataEl As JsonElement
                    If Not root.TryGetProperty("data", dataEl) OrElse dataEl.ValueKind <> JsonValueKind.Object Then Return Nothing
                    Dim entriesEl As JsonElement
                    If Not dataEl.TryGetProperty("entries", entriesEl) OrElse entriesEl.ValueKind <> JsonValueKind.Array Then Return Nothing
                    Dim list As New List(Of ArchiveEntry)(entriesEl.GetArrayLength())
                    For Each row In entriesEl.EnumerateArray()
                        If row.ValueKind <> JsonValueKind.Object Then Continue For
                        Dim name As String = Nothing
                        Dim isDir = False
                        Dim size As Long = 0
                        Dim modified = DateTime.MinValue
                        For Each p In row.EnumerateObject()
                            If p.NameEquals("path") Then
                                If p.Value.ValueKind = JsonValueKind.String Then name = p.Value.GetString()
                            ElseIf p.NameEquals("dir") Then
                                isDir = p.Value.ValueKind = JsonValueKind.True
                            ElseIf p.NameEquals("uncompressedSize") Then
                                If p.Value.ValueKind = JsonValueKind.Number Then
                                    Dim vLong As Long
                                    Dim vDouble As Double
                                    If p.Value.TryGetInt64(vLong) Then
                                        size = vLong
                                    ElseIf p.Value.TryGetDouble(vDouble) Then
                                        size = CLng(vDouble)
                                    End If
                                End If
                            ElseIf p.NameEquals("modified") Then
                                If p.Value.ValueKind = JsonValueKind.String Then
                                    Dim parsed As DateTimeOffset
                                    If p.Value.TryGetDateTimeOffset(parsed) Then
                                        modified = If(parsed.Year <= 1, DateTime.MinValue, parsed.LocalDateTime)
                                    Else
                                        Dim stamp = p.Value.GetString()
                                        If Not String.IsNullOrEmpty(stamp) AndAlso
                                           DateTimeOffset.TryParse(stamp, CultureInfo.InvariantCulture, DateTimeStyles.RoundtripKind, parsed) Then
                                            modified = If(parsed.Year <= 1, DateTime.MinValue, parsed.LocalDateTime)
                                        End If
                                    End If
                                End If
                            End If
                        Next
                        If String.IsNullOrEmpty(name) Then Continue For
                        name = name.Replace("\"c, "/"c).TrimStart("/"c)
                        If name.EndsWith("/", StringComparison.Ordinal) Then isDir = True
                        name = name.TrimEnd("/"c)
                        If name.Length = 0 Then Continue For
                        list.Add(New ArchiveEntry() With {.Path = name, .IsFolder = isDir, .Size = size, .Modified = modified})
                    Next
                    Return list
                End Using
            Catch ex As JsonException
                Continue While
            End Try
        End While
        Return Nothing
    End Function

    ' The rows of one folder inside the archive: the folders it names (also those only implied by a file's
    ' path) and its files. found is False when nothing in the archive lies in that folder.
    Public Shared Function Children(entries As IEnumerable(Of ArchiveEntry), inner As String, ByRef found As Boolean) As List(Of PanelItem)
        Dim prefix = If(String.IsNullOrEmpty(inner), "", inner & "/")
        found = prefix.Length = 0
        Dim folders As New Dictionary(Of String, DateTime)(StringComparer.OrdinalIgnoreCase)
        Dim files As New Dictionary(Of String, PanelItem)(StringComparer.OrdinalIgnoreCase)
        For Each e In entries
            If prefix.Length > 0 Then
                If e.IsFolder AndAlso String.Equals(e.Path, inner, StringComparison.OrdinalIgnoreCase) Then found = True
                If Not e.Path.StartsWith(prefix, StringComparison.OrdinalIgnoreCase) Then Continue For
                found = True
            End If
            Dim rest = e.Path.Substring(prefix.Length)
            If rest.Length = 0 Then Continue For
            Dim slash = rest.IndexOf("/"c)
            If slash >= 0 Then
                Dim name = rest.Substring(0, slash)
                If Not folders.ContainsKey(name) Then folders(name) = DateTime.MinValue
            ElseIf e.IsFolder Then
                folders(rest) = e.Modified
            Else
                files(rest) = New PanelItem(rest, e.Size, e.Modified, False, FileAttributes.Normal)
            End If
        Next
        Dim items As New List(Of PanelItem)(folders.Count + files.Count)
        For Each f In folders
            items.Add(New PanelItem(f.Key, 0, f.Value, True, FileAttributes.Directory))
        Next
        items.AddRange(files.Values)
        Return items
    End Function

    ' The panel's read of a folder inside an archive (FolderReader.Read hands it here).
    Public Function Read(folder As String, token As CancellationToken) As FolderReader.Result
        Dim watch = Stopwatch.StartNew()
        Dim full = Path.GetFullPath(folder).TrimEnd("\"c)
        Dim archive = Places.ArchiveOf(full)
        Dim items As New List(Of PanelItem) From {PanelItem.Parent()}
        If archive Is Nothing Then Return New FolderReader.Result(full, items, PathNotFound, watch.Elapsed)
        Dim code = 0
        Dim list = Entries(archive, token, code)
        If token.IsCancellationRequested Then Return Nothing
        If list Is Nothing Then Return New FolderReader.Result(full, items, code, watch.Elapsed)
        Dim found As Boolean
        items.AddRange(Children(list, Places.InnerOf(full, archive), found))
        Return New FolderReader.Result(full, items, If(found, 0, PathNotFound), watch.Elapsed)
    End Function

    Public Function Owns(folder As String) As Boolean Implements IVirtualSource.Owns
        Return Places.IsInsideArchive(folder)
    End Function

    ' Extracts one item (a file, or a folder with all it holds) as target\name and answers that path. FileDO
    ' keeps an entry's whole path, so it writes into a staging folder first and the item is moved up.
    Public Function CopyOut(folder As String, name As String, target As String) As String Implements IVirtualSource.CopyOut
        Return CopyOut(folder, name, target, CancellationToken.None)
    End Function

    Friend Function CopyOut(folder As String, name As String, target As String, token As CancellationToken) As String
        Dim archive = Places.ArchiveOf(folder)
        If archive Is Nothing Then Throw New IOException(folder)
        Dim zip = Places.IsZipName(archive)
        Dim exe = If(zip, Cli(), Nothing)
        If zip AndAlso exe Is Nothing Then Throw New IOException(CommanderText.T("arc.noFileDo"))
        Dim entry = Places.EntryOf(Places.InnerOf(folder, archive), name)
        Dim staging = Path.Combine(target, ".filedo-copy-" & Guid.NewGuid().ToString("N").Substring(0, 8))
        Try
            If zip Then
                Dim code = 0
                Dim args = {"archive", "extract", archive, "to", staging, "--entry", entry, "--json", "nohist"}
                Interlocked.Increment(ExtractCallCountForTest)
                LastExtractArgsForTest = args
                Dim answer = Places.RunFileDo(exe, args, token, TimeSpan.FromMinutes(30), code)
                If answer Is Nothing OrElse code <> 0 Then Throw New IOException(Places.ProblemOf(answer, code))
            Else
                Interlocked.Increment(ExtractCallCountForTest)
                LastExtractArgsForTest = Nothing
                Dim done = SevenZip.Extract(archive, {entry}, staging, If(token.CanBeCanceled, token, SevenZip.CopyToken), TimeSpan.FromMinutes(30))
                If Not done.Ok Then Throw New IOException(done.Problem)
            End If
            token.ThrowIfCancellationRequested()
            Dim from = Path.Combine(staging, entry.Replace("/"c, "\"c))
            Dim dest = Path.Combine(target, name)
            If Directory.Exists(from) Then
                Directory.Move(from, dest)
            Else
                File.Move(from, dest)
            End If
            Return dest
        Finally
            Try
                If Directory.Exists(staging) Then Directory.Delete(staging, True)
            Catch
            End Try
        End Try
    End Function

    ' Extracts several items of one archive folder in a single engine process and moves them up to target\name.
    Friend Function CopyOutMany(folder As String, names As IList(Of String), target As String, token As CancellationToken) As List(Of String)
        If names Is Nothing OrElse names.Count = 0 Then Return New List(Of String)()
        If names.Count = 1 Then Return New List(Of String) From {CopyOut(folder, names(0), target, token)}
        Dim archive = Places.ArchiveOf(folder)
        If archive Is Nothing Then Throw New IOException(folder)
        Dim zip = Places.IsZipName(archive)
        Dim exe = If(zip, Cli(), Nothing)
        If zip AndAlso exe Is Nothing Then Throw New IOException(CommanderText.T("arc.noFileDo"))
        Dim inner = Places.InnerOf(folder, archive)
        Dim entries As New List(Of String)(names.Count)
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each n In names
            Dim e = Places.EntryOf(inner, n)
            If seen.Add(e) Then entries.Add(e)
        Next
        Dim shortId = Guid.NewGuid().ToString("N").Substring(0, 8)
        Dim staging = Path.Combine(target, ".filedo-copy-" & shortId)
        Dim listFile As String = Nothing
        Try
            If zip Then
                listFile = Path.Combine(target, ".filedo-entries-" & shortId & ".txt")
                JobPlanner.WriteList(listFile, entries)
                Dim code = 0
                Dim args = {"archive", "extract", archive, "to", staging, "--entries-from", listFile, "--json", "nohist"}
                Interlocked.Increment(ExtractCallCountForTest)
                LastExtractArgsForTest = args
                Dim answer = Places.RunFileDo(exe, args, token, TimeSpan.FromMinutes(30), code)
                If answer Is Nothing OrElse code <> 0 Then Throw New IOException(Places.ProblemOf(answer, code))
            Else
                Interlocked.Increment(ExtractCallCountForTest)
                LastExtractArgsForTest = Nothing
                Dim done = SevenZip.Extract(archive, entries, staging, If(token.CanBeCanceled, token, SevenZip.CopyToken), TimeSpan.FromMinutes(30))
                If Not done.Ok Then Throw New IOException(done.Problem)
            End If
            token.ThrowIfCancellationRequested()
            Dim results As New List(Of String)(names.Count)
            For Each n In names
                Dim entry = Places.EntryOf(inner, n)
                Dim from = Path.Combine(staging, entry.Replace("/"c, "\"c))
                Dim dest = Path.Combine(target, n)
                If Directory.Exists(from) Then
                    Directory.Move(from, dest)
                Else
                    File.Move(from, dest)
                End If
                results.Add(dest)
            Next
            Return results
        Finally
            Try
                If listFile IsNot Nothing AndAlso File.Exists(listFile) Then File.Delete(listFile)
            Catch
            End Try
            Try
                If Directory.Exists(staging) Then Directory.Delete(staging, True)
            Catch
            End Try
        End Try
    End Function
End Class

' F3 and Enter on a file inside an archive: one temporary copy per viewing, gone when the program it was
' shown with closes, or when Commander exits (the temporary-copy hook of FILEDO-0432).
Public NotInheritable Class ArchiveViews
    Private _root As String
    Public Property Root As String
        Get
            Return If(_root, CommanderTemp.Root)
        End Get
        Set(value As String)
            _root = value
        End Set
    End Property
    Public Property Source As IVirtualSource = ArchivePlace.Current
    ' A program that ends this soon handed the file to a copy already running: its copy stays until exit.
    Public Property HandOffLimit As TimeSpan = TimeSpan.FromSeconds(3)

    Private ReadOnly _sessions As New List(Of String)()

    Public ReadOnly Property Sessions As List(Of String)
        Get
            SyncLock _sessions
                Return _sessions.ToList()
            End SyncLock
        End Get
    End Property

    ' Copies the named items of an archive folder into a new session folder and answers the copies' paths;
    ' Nothing with problem set when a copy failed (the session is gone then).
    Public Function CopyOut(folder As String, names As IEnumerable(Of String), ByRef session As String, ByRef problem As String) As List(Of String)
        problem = Nothing
        session = Path.Combine(Root, "view-" & Guid.NewGuid().ToString("N").Substring(0, 12))
        Dim copies As New List(Of String)()
        Try
            Directory.CreateDirectory(session)
            SyncLock _sessions
                _sessions.Add(session)
            End SyncLock
            Dim nameList = names.ToList()
            Dim arch = TryCast(Source, ArchivePlace)
            If nameList.Count > 1 AndAlso arch IsNot Nothing Then
                copies.AddRange(arch.CopyOutMany(folder, nameList, session, CancellationToken.None))
            Else
                For Each n In nameList
                    copies.Add(Source.CopyOut(folder, n, session))
                Next
            End If
            Return copies
        Catch ex As Exception
            problem = ex.Message
            Remove(session)
            session = Nothing
            Return Nothing
        End Try
    End Function

    ' The program the copies were shown with: its end removes them. Nothing (the shell handed the file on)
    ' or an early end keeps them until Commander exits.
    Public Sub Follow(session As String, shown As Process)
        If shown Is Nothing OrElse String.IsNullOrEmpty(session) Then Return
        Dim started = DateTime.UtcNow
        Try
            shown.EnableRaisingEvents = True
            AddHandler shown.Exited, Sub()
                                         If DateTime.UtcNow - started >= HandOffLimit Then Release(session)
                                         shown.Dispose()
                                     End Sub
            If shown.HasExited AndAlso DateTime.UtcNow - started >= HandOffLimit Then Release(session)
        Catch
        End Try
    End Sub

    ' The owner may keep the copies until Commander exits (FILEDO-0457).
    Public Property KeepUntilExit As Boolean

    ' A viewer closed: the session's copies go now, unless they are kept until exit.
    Public Sub Release(session As String)
        If Not KeepUntilExit Then Remove(session)
    End Sub

    Public Sub Remove(session As String)
        SyncLock _sessions
            _sessions.Remove(session)
        End SyncLock
        Try
            If Directory.Exists(session) Then Directory.Delete(session, True)
        Catch
            ' A copy still open in a program: CommanderTemp.Sweep takes it after a day.
        End Try
    End Sub

    ' Commander exits: every copy goes.
    Public Sub RemoveAll()
        For Each s In Sessions
            Remove(s)
        Next
    End Sub
End Class

' The FileDO jobs of archives: copies out of and into a zip, pack, unpack and test (FILEDO-0444).
Public Module ArchivePlans

    ' Where entry lists go; CommanderTemp.Sweep takes them after a day.
    Private _listFolder As String
    Public Property ListFolder As String
        Get
            Return If(_listFolder, Path.Combine(CommanderTemp.Root, "lists"))
        End Get
        Set(value As String)
            _listFolder = value
        End Set
    End Property

    Private Function Short_() As String
        Return Guid.NewGuid().ToString("N").Substring(0, 8)
    End Function

    ' F5 out of an archive: the chosen items of one archive folder into a folder, one job. From the
    ' archive's top FileDO writes them straight into the folder; from a folder inside it they go to a
    ' staging folder in the destination first and are moved up (FileDO keeps an entry's whole path).
    Public Function Extract(archive As String, inner As String, names As IList(Of String), destination As String) As RunPlan
        Dim plan As New RunPlan() With {.Kind = RunKind.Extract, .Destination = destination, .StopOnError = True}
        Dim innerFolder = If(String.IsNullOrEmpty(inner), archive, Path.Combine(archive, inner.Replace("/"c, "\"c)))
        plan.Sources.AddRange(names.Select(Function(n) Path.Combine(innerFolder, n)))
        Dim list = Path.Combine(ListFolder, "entries-" & Short_() & ".txt")
        JobPlanner.WriteList(list, names.Select(Function(n) Places.EntryOf(inner, n)))
        If String.IsNullOrEmpty(inner) Then
            plan.Steps.Add({"archive", "extract", archive, "to", destination, "--entries-from", list})
            Return plan
        End If
        Dim staging = Path.Combine(destination, ".filedo-extract-" & Short_())
        plan.Steps.Add({"archive", "extract", archive, "to", staging, "--entries-from", list})
        Dim moveArgs As New List(Of String) From {"move"}
        moveArgs.AddRange(names.Select(Function(n) Path.Combine(staging, inner.Replace("/"c, "\"c), n)))
        moveArgs.AddRange({"to", destination, "--yes", "--on-conflict", "keep"})
        plan.Steps.Add(moveArgs.ToArray())
        plan.Steps.Add({"delete", staging, "--yes", "--permanent"})
        Return plan
    End Function

    ' F5 into an open zip: files and folders are added (a file name already in the zip is kept, FileDO
    ' refuses it); into a folder inside the zip each item is named there.
    Public Function Add(archive As String, inner As String, files As IList(Of String)) As RunPlan
        Dim plan As New RunPlan() With {.Kind = RunKind.AddToArchive, .StopOnError = True,
                                        .Destination = If(String.IsNullOrEmpty(inner), archive, Path.Combine(archive, inner.Replace("/"c, "\"c)))}
        plan.Sources.AddRange(files)
        If String.IsNullOrEmpty(inner) Then
            Dim args As New List(Of String) From {"archive", "add", archive}
            args.AddRange(files)
            plan.Steps.Add(args.ToArray())
        Else
            For Each f In files
                plan.Steps.Add({"archive", "add", archive, f, "--name-in-archive", Places.EntryOf(inner, Path.GetFileName(f))})
            Next
        End If
        Return plan
    End Function

    ' Alt+F5 / Alt+P: a verified zip; move: the sources go to the Recycle Bin only after the verified pack.
    Public Function Pack(sources As IList(Of String), zipPath As String, move As Boolean) As RunPlan
        Dim plan As New RunPlan() With {.Kind = If(move, RunKind.PackMove, RunKind.Pack), .Destination = zipPath}
        plan.Sources.AddRange(sources)
        Dim args As New List(Of String) From {"archive"}
        args.AddRange(sources)
        args.AddRange({"to", zipPath, "verify"})
        If move Then args.AddRange({"del", "--yes"})
        plan.Steps.Add(args.ToArray())
        Return plan
    End Function

    ' Alt+U and the unpack choices: each archive whole into the target, or into a folder named after it;
    ' replace sends a file already there to the Recycle Bin, else it is kept.
    Public Function Unpack(archives As IList(Of String), target As String, intoOwnFolder As Boolean, replace As Boolean) As RunPlan
        Dim plan As New RunPlan() With {.Kind = RunKind.Unpack, .Destination = target}
        plan.Sources.AddRange(archives)
        For Each a In archives
            Dim dest = If(intoOwnFolder, FreeName(target, Path.GetFileNameWithoutExtension(a), ""), target)
            Dim args As New List(Of String) From {"archive", "extract", a, "to", dest}
            If replace Then args.Add("--replace")
            plan.Steps.Add(args.ToArray())
        Next
        Return plan
    End Function

    ' Alt+Shift+F9: every selected archive is read back in full.
    Public Function Test(archives As IList(Of String)) As RunPlan
        Dim plan As New RunPlan() With {.Kind = RunKind.TestArchive}
        plan.Sources.AddRange(archives)
        For Each a In archives
            plan.Steps.Add({"archive", "test", a})
        Next
        Return plan
    End Function

    ' The zip a selection packs into by default: one item's name, else the folder's.
    Public Function PackName(sources As IList(Of String), folder As String) As String
        Dim stem As String
        If sources.Count = 1 Then
            Dim name = Path.GetFileName(sources(0).TrimEnd("\"c))
            stem = If(Directory.Exists(sources(0)), name, Path.GetFileNameWithoutExtension(name))
        Else
            stem = Path.GetFileName(If(folder, "").TrimEnd("\"c))
        End If
        If String.IsNullOrWhiteSpace(stem) Then stem = "archive"
        Return stem & ".zip"
    End Function

    ' A name not taken in the folder: "name", "name (2)", .. with the extension after it.
    Public Function FreeName(folder As String, stem As String, ext As String) As String
        Dim candidate = Path.Combine(folder, stem & ext)
        Dim n = 2
        While File.Exists(candidate) OrElse Directory.Exists(candidate)
            candidate = Path.Combine(folder, stem & " (" & n.ToString(CultureInfo.InvariantCulture) & ")" & ext)
            n += 1
        End While
        Return candidate
    End Function
End Module
