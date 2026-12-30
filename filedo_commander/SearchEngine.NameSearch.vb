Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Text.Json
Imports System.Text.RegularExpressions
Imports System.Threading

' FILEDO-1978: Engine-backed name search (`filedo list --json`) and fast Win32
' FindFirstFileExW fallback walk for FileDO Commander's SearchEngine.
Public NotInheritable Partial Class SearchEngine

    ' Test/benchmark seam: forces `--full-walk` when calling `filedo list`.
    Friend Shared ForceFullWalkForTest As Boolean = False

    Private Const ListPollIntervalMs As Integer = 20
    Private Const ListStopWaitMs As Integer = 120
    Private Const FIND_FIRST_EX_LARGE_FETCH As Integer = 2
    Private Const ERROR_FILE_NOT_FOUND As Integer = 2
    Private Const ERROR_NO_MORE_FILES As Integer = 18
    Private Const MaxValidFileTime As Long = 2650467743999999999L
    Private Shared ReadOnly INVALID_HANDLE_VALUE As New IntPtr(-1)

    Private Shared ReadOnly UnsupportedNameMaskChars As Char() = {"{"c, "}"c, "["c, "]"c, "/"c, "\"c}
    Private Shared ReadOnly UnsupportedExcludeChars As Char() = {"/"c, "\"c, "["c, "]"c}

    Private Enum FINDEX_INFO_LEVELS
        FindExInfoStandard = 0
        FindExInfoBasic = 1
    End Enum

    Private Enum FINDEX_SEARCH_OPS
        FindExSearchNameMatch = 0
    End Enum

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Unicode)>
    Private Structure WIN32_FIND_DATAW
        Public dwFileAttributes As UInteger
        Public ftCreationTimeLow As UInteger
        Public ftCreationTimeHigh As UInteger
        Public ftLastAccessTimeLow As UInteger
        Public ftLastAccessTimeHigh As UInteger
        Public ftLastWriteTimeLow As UInteger
        Public ftLastWriteTimeHigh As UInteger
        Public nFileSizeHigh As UInteger
        Public nFileSizeLow As UInteger
        Public dwReserved0 As UInteger
        Public dwReserved1 As UInteger
        <MarshalAs(UnmanagedType.ByValTStr, SizeConst:=260)>
        Public cFileName As String
        <MarshalAs(UnmanagedType.ByValTStr, SizeConst:=14)>
        Public cAlternateFileName As String
    End Structure

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Shared Function FindFirstFileExW(lpFileName As String,
                                             fInfoLevelId As FINDEX_INFO_LEVELS,
                                             <Out> ByRef lpFindFileData As WIN32_FIND_DATAW,
                                             fSearchOp As FINDEX_SEARCH_OPS,
                                             lpSearchFilter As IntPtr,
                                             dwAdditionalFlags As Integer) As IntPtr
    End Function

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Shared Function FindNextFileW(hFindFile As IntPtr,
                                          <Out> ByRef lpFindFileData As WIN32_FIND_DATAW) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Shared Function FindClose(hFindFile As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    ' Returns True when a pure name search can be answered identically by `filedo list`.
    Public Shared Function CanUseEngineList(query As SearchQuery, dirPlaces As IReadOnlyList(Of String)) As Boolean
        If query Is Nothing OrElse dirPlaces Is Nothing OrElse dirPlaces.Count = 0 Then Return False
        If query.SearchZipNames OrElse query.NameIsRegex Then Return False
        If query.HiddenMode <> AttributeFilterMode.Ignore OrElse
           query.SystemMode <> AttributeFilterMode.Ignore OrElse
           query.ReadOnlyMode <> AttributeFilterMode.Ignore OrElse
           query.ArchiveMode <> AttributeFilterMode.Ignore Then
            Return False
        End If
        ' In Commander, directories never match MinSizeBytes/MaxSizeBytes; `filedo list --type dir` ignores size bounds.
        If query.DirectoryMode = AttributeFilterMode.Require AndAlso
           (query.MinSizeBytes.HasValue OrElse query.MaxSizeBytes.HasValue) Then
            Return False
        End If

        For Each pat In SplitPatterns(query.NameMask)
            If pat = "*" OrElse pat = "*.*" Then Continue For
            If pat.IndexOfAny(UnsupportedNameMaskChars) >= 0 Then Return False
        Next

        For Each ex In SplitPatterns(query.ExcludeMasks)
            If ex = "." OrElse
               ex.IndexOfAny(UnsupportedExcludeChars) >= 0 OrElse
               ex.Contains("**", StringComparison.Ordinal) Then
                Return False
            End If
        Next

        If HasOverlappingRoots(dirPlaces) Then Return False
        Return True
    End Function

    Private Shared Function HasOverlappingRoots(dirPlaces As IReadOnlyList(Of String)) As Boolean
        If dirPlaces.Count <= 1 Then Return False
        Dim normalized As New List(Of String)(dirPlaces.Count)
        For Each raw In dirPlaces
            If String.IsNullOrWhiteSpace(raw) Then Continue For
            Try
                Dim norm = IO.Path.GetFullPath(raw).TrimEnd("\"c)
                normalized.Add(norm)
            Catch
                Return True
            End Try
        Next
        For i = 0 To normalized.Count - 1
            Dim a = normalized(i)
            Dim aPrefix = a & "\"
            For j = i + 1 To normalized.Count - 1
                Dim b = normalized(j)
                If String.Equals(a, b, StringComparison.OrdinalIgnoreCase) Then Return True
                If b.StartsWith(aPrefix, StringComparison.OrdinalIgnoreCase) Then Return True
                If a.StartsWith(b & "\", StringComparison.OrdinalIgnoreCase) Then Return True
            Next
        Next
        Return False
    End Function

    ' Builds `filedo list` arguments matching cmd/filedo/list_cmd.go.
    Public Shared Function BuildListArguments(query As SearchQuery,
                                              dirPlaces As IReadOnlyList(Of String),
                                              stopPath As String,
                                              maxResults As Integer,
                                              Optional forceFullWalk As Boolean = False) As List(Of String)
        Dim args As New List(Of String)()
        If Not String.IsNullOrEmpty(stopPath) Then
            args.Add("--stop-file")
            args.Add(stopPath)
        End If
        args.Add("list")

        Dim listType = "all"
        If query.DirectoryMode = AttributeFilterMode.Require Then
            listType = "dir"
        ElseIf query.DirectoryMode = AttributeFilterMode.Exclude OrElse
               query.MinSizeBytes.HasValue OrElse
               query.MaxSizeBytes.HasValue Then
            listType = "file"
        End If
        args.Add("--type")
        args.Add(listType)

        ' Omit --name when any wildcard matches everything (Commander treats *.* as matching extensionless names too).
        Dim patterns = SplitPatterns(query.NameMask)
        If patterns.Count > 0 AndAlso Not patterns.Any(Function(p) p = "*" OrElse p = "*.*") Then
            For Each pat In patterns
                args.Add("--name")
                args.Add(pat)
            Next
        End If

        ' In list_cmd.go, depth starts at 1 for the root folder and 0 means unlimited.
        If query.MaxDepth.HasValue AndAlso query.MaxDepth.Value >= 0 Then
            args.Add("--depth")
            args.Add((query.MaxDepth.Value + 1).ToString(CultureInfo.InvariantCulture))
        End If
        If query.MinSizeBytes.HasValue AndAlso query.MinSizeBytes.Value >= 0 Then
            args.Add("--min-size")
            args.Add(query.MinSizeBytes.Value.ToString(CultureInfo.InvariantCulture) & "B")
        End If
        If query.MaxSizeBytes.HasValue AndAlso query.MaxSizeBytes.Value >= 0 Then
            args.Add("--max-size")
            args.Add(query.MaxSizeBytes.Value.ToString(CultureInfo.InvariantCulture) & "B")
        End If
        If query.NewerThan.HasValue Then
            args.Add("--newer")
            args.Add(query.NewerThan.Value.ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ", CultureInfo.InvariantCulture))
        End If
        If query.OlderThan.HasValue Then
            Dim olderUtc = query.OlderThan.Value.ToUniversalTime()
            If (olderUtc.Ticks Mod TimeSpan.TicksPerSecond) <> 0 Then
                olderUtc = olderUtc.AddSeconds(1)
            End If
            args.Add("--older")
            args.Add(olderUtc.ToString("yyyy-MM-ddTHH:mm:ssZ", CultureInfo.InvariantCulture))
        End If
        For Each ex In SplitPatterns(query.ExcludeMasks)
            args.Add("--exclude-dir")
            args.Add(ex)
            args.Add("--exclude-file")
            args.Add(ex)
        Next

        Dim hasPostFilter = query.NameCaseSensitive OrElse
                            query.HasColumnConditions OrElse
                            HasSubSecond(query.NewerThan) OrElse
                            HasSubSecond(query.OlderThan)
        If Not hasPostFilter AndAlso maxResults > 0 Then
            args.Add("--limit")
            args.Add(maxResults.ToString(CultureInfo.InvariantCulture))
        End If
        If forceFullWalk Then
            args.Add("--full-walk")
        End If
        args.Add("--json")
        args.Add("nohist")
        args.Add("--")
        For Each dirPath In dirPlaces
            args.Add(dirPath)
        Next
        Return args
    End Function

    Private Shared Function HasSubSecond(dt As DateTime?) As Boolean
        Return dt.HasValue AndAlso (dt.Value.Ticks Mod TimeSpan.TicksPerSecond) <> 0
    End Function

    ' Parses a single `filedo list --json` object and emits matching SearchResultItems.
    ' Returns False if jsonText is not a valid `list` JSON response.
    Friend Shared Function ParseListJsonAndEmit(jsonText As String,
                                                query As SearchQuery,
                                                excludePatterns As List(Of String),
                                                summary As SearchSummary,
                                                emitItem As Func(Of SearchResultItem, Boolean),
                                                reportProgress As Action(Of Boolean),
                                                token As CancellationToken,
                                                columnRegistry As ColumnProviderRegistry) As Boolean
        Dim line = ExtractLastJsonObject(jsonText)
        If line Is Nothing Then Return False

        Try
            Using doc = JsonDocument.Parse(line)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object Then Return False
                If Not String.Equals(ReadElemString(root, "command"), "list", StringComparison.OrdinalIgnoreCase) Then
                    Return False
                End If

                Dim data As JsonElement
                If Not root.TryGetProperty("data", data) OrElse data.ValueKind <> JsonValueKind.Object Then
                    Return False
                End If

                Dim rowsElem As JsonElement
                If Not data.TryGetProperty("entries", rowsElem) Then
                    If Not data.TryGetProperty("files", rowsElem) Then
                        Return False
                    End If
                End If
                If rowsElem.ValueKind <> JsonValueKind.Array Then Return False

                Dim numbers As JsonElement
                If root.TryGetProperty("numbers", numbers) AndAlso numbers.ValueKind = JsonValueKind.Object Then
                    summary.ScannedCount += ReadElemLong(numbers, "scannedFiles") + ReadElemLong(numbers, "scannedFolders")
                    summary.UnreadableCount += ReadElemLong(numbers, "unreadableEntries")
                Else
                    Dim unrElem As JsonElement
                    If data.TryGetProperty("unreadable", unrElem) AndAlso unrElem.ValueKind = JsonValueKind.Array Then
                        summary.UnreadableCount += unrElem.GetArrayLength()
                    End If
                End If

                Dim defaultRoot = ReadElemString(data, "root")
                Dim listType = ReadElemString(data, "type")
                Dim listTruncated = ReadElemBool(data, "truncated")
                Dim isDirOnly = String.Equals(listType, "dir", StringComparison.OrdinalIgnoreCase)
                Dim wildcardPatterns = If(query IsNot Nothing, SplitPatterns(query.NameMask), New List(Of String)())
                Dim checkCase = query IsNot Nothing AndAlso query.NameCaseSensitive
                Dim hasExcludes = excludePatterns IsNot Nothing AndAlso excludePatterns.Count > 0
                Dim hasCols = query IsNot Nothing AndAlso query.HasColumnConditions

                For Each row In rowsElem.EnumerateArray()
                    If token.IsCancellationRequested Then
                        summary.Stopped = True
                        Return True
                    End If
                    If row.ValueKind <> JsonValueKind.Object Then Continue For

                    Dim relPath = ReadElemString(row, "path")
                    If relPath.Length = 0 Then Continue For
                    Dim rowRoot = ReadElemString(row, "root")
                    If rowRoot.Length = 0 Then rowRoot = defaultRoot
                    Dim fullPath = CombineRootAndRelative(rowRoot, relPath)
                    Dim isDir = isDirOnly OrElse ReadElemBool(row, "isDir")
                    Dim entryName = ReadElemString(row, "name")
                    If entryName.Length = 0 Then entryName = SafeFileName(fullPath)
                    Dim sizeBytes = If(isDir, 0L, ReadElemLong(row, "sizeBytes"))
                    Dim modified = ParseListModTime(ReadElemString(row, "modTime"))
                    Dim attrs = If(isDir, FileAttributes.Directory, FileAttributes.Normal)

                    If query IsNot Nothing Then
                        If checkCase AndAlso Not MatchesNamePrepared(entryName, query, Nothing, wildcardPatterns) Then Continue For
                        If hasExcludes AndAlso MatchesExclusions(entryName, relPath, excludePatterns) Then Continue For
                        If Not MatchesMetadata(sizeBytes, modified, attrs, query) Then Continue For
                    End If

                    Dim item As New SearchResultItem() With {
                        .Kind = SearchResultKind.File,
                        .FullPath = fullPath,
                        .Folder = SafeParentFolder(fullPath),
                        .Name = entryName,
                        .SizeBytes = sizeBytes,
                        .Modified = modified,
                        .Attributes = attrs
                    }
                    If hasCols Then
                        Dim colSummary = ""
                        If Not MatchesColumnConditions(item, query, columnRegistry, token, colSummary) Then
                            If token.IsCancellationRequested Then
                                summary.Stopped = True
                                Return True
                            End If
                            Continue For
                        End If
                        If String.IsNullOrEmpty(item.MatchSnippet) Then item.MatchSnippet = colSummary
                    End If
                    If Not emitItem(item) Then Exit For
                Next

                If listTruncated AndAlso Not summary.Stopped Then
                    summary.Truncated = True
                End If
                If reportProgress IsNot Nothing Then reportProgress(False)
                Return True
            End Using
        Catch
            Return False
        End Try
    End Function

    Private Shared Sub RunNameSearch(fileDoExe As String,
                                     query As SearchQuery,
                                     nameRegex As Regex,
                                     excludePatterns As List(Of String),
                                     maxResults As Integer,
                                     summary As SearchSummary,
                                     emitItem As Func(Of SearchResultItem, Boolean),
                                     reportProgress As Action(Of Boolean),
                                     token As CancellationToken,
                                     columnRegistry As ColumnProviderRegistry)
        Dim places = query.GetPlaceList()
        Dim dirPlaces As New List(Of String)()
        Dim seenDirs As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)

        For Each raw In places
            If token.IsCancellationRequested Then
                summary.Stopped = True
                Return
            End If
            If summary.MatchedCount >= maxResults Then
                summary.Truncated = True
                Return
            End If
            Try
                Dim full = IO.Path.GetFullPath(raw)
                If Directory.Exists(full) Then
                    If seenDirs.Add(full) Then dirPlaces.Add(full)
                ElseIf File.Exists(full) Then
                    ProcessSingleFile(full, full, query, nameRegex, excludePatterns, summary, emitItem, token, columnRegistry)
                Else
                    summary.UnreadableCount += 1
                End If
            Catch
                summary.UnreadableCount += 1
            End Try
        Next

        If token.IsCancellationRequested Then
            summary.Stopped = True
            Return
        End If
        If summary.MatchedCount >= maxResults Then
            summary.Truncated = True
            Return
        End If
        If dirPlaces.Count = 0 Then Return

        If Not String.IsNullOrWhiteSpace(fileDoExe) AndAlso
           File.Exists(fileDoExe) AndAlso
           CanUseEngineList(query, dirPlaces) Then
            If RunListCli(fileDoExe, query, dirPlaces, excludePatterns, maxResults, summary, emitItem, reportProgress, token, columnRegistry) Then
                Return
            End If
            If summary.Stopped OrElse token.IsCancellationRequested Then
                summary.Stopped = True
                Return
            End If
        End If

        RunManagedWalkDirs(dirPlaces, query, nameRegex, excludePatterns, maxResults, zipOnly:=False, summary, emitItem, reportProgress, token, columnRegistry)
    End Sub

    Private Shared Function RunListCli(fileDoExe As String,
                                       query As SearchQuery,
                                       dirPlaces As IReadOnlyList(Of String),
                                       excludePatterns As List(Of String),
                                       maxResults As Integer,
                                       summary As SearchSummary,
                                       emitItem As Func(Of SearchResultItem, Boolean),
                                       reportProgress As Action(Of Boolean),
                                       token As CancellationToken,
                                       columnRegistry As ColumnProviderRegistry) As Boolean
        Dim stopPath = IO.Path.Combine(CommanderTemp.Base, "filedo_list_" & Guid.NewGuid().ToString("N") & ".stop")
        Dim remainingCap = Math.Max(0, maxResults - summary.MatchedCount)
        Dim args = BuildListArguments(query, dirPlaces, stopPath, remainingCap, ForceFullWalkForTest)
        Dim psi As New ProcessStartInfo(fileDoExe) With {
            .UseShellExecute = False,
            .CreateNoWindow = True,
            .RedirectStandardOutput = True,
            .RedirectStandardError = True,
            .StandardOutputEncoding = Encoding.UTF8,
            .StandardErrorEncoding = Encoding.UTF8
        }
        For Each a In args
            psi.ArgumentList.Add(a)
        Next

        Dim proc As Process = Nothing
        Try
            proc = Process.Start(psi)
            If proc Is Nothing Then Return False
            Dim stdoutTask = proc.StandardOutput.ReadToEndAsync()
            Dim stderrTask = proc.StandardError.ReadToEndAsync()

            While Not proc.WaitForExit(ListPollIntervalMs)
                If token.IsCancellationRequested Then
                    summary.Stopped = True
                    WriteStopFile(stopPath)
                    If Not proc.WaitForExit(ListStopWaitMs) Then
                        Try
                            proc.Kill(entireProcessTree:=True)
                        Catch
                        End Try
                        Try
                            proc.WaitForExit(80)
                        Catch
                        End Try
                    End If
                    Return True
                End If
                If reportProgress IsNot Nothing Then reportProgress(False)
            End While

            If token.IsCancellationRequested Then
                summary.Stopped = True
                Return True
            End If

            Dim stdoutText = ""
            Try
                If stdoutTask.Wait(2000) Then stdoutText = stdoutTask.Result
            Catch
            End Try
            Try
                stderrTask.Wait(200)
            Catch
            End Try

            ' Note: exit code 12 (unreadable subfolder) still prints complete valid JSON on stdout.
            Return ParseListJsonAndEmit(stdoutText, query, excludePatterns, summary, emitItem, reportProgress, token, columnRegistry)
        Catch
            Return False
        Finally
            Try
                proc?.Dispose()
            Catch
            End Try
            TryDeleteFile(stopPath)
        End Try
    End Function

    ' Fast single-thread Win32 directory walk reading size, mtime, and attributes directly from WIN32_FIND_DATAW.
    Private Shared Sub RunManagedWalkDirs(dirPlaces As IReadOnlyList(Of String),
                                          query As SearchQuery,
                                          nameRegex As Regex,
                                          excludePatterns As List(Of String),
                                          maxResults As Integer,
                                          zipOnly As Boolean,
                                          summary As SearchSummary,
                                          emitItem As Func(Of SearchResultItem, Boolean),
                                          reportProgress As Action(Of Boolean),
                                          token As CancellationToken,
                                          columnRegistry As ColumnProviderRegistry)
        If dirPlaces Is Nothing OrElse dirPlaces.Count = 0 Then Return
        Dim stack As New Stack(Of (Dir As String, Rel As String, Depth As Integer))()
        Dim visitedDirs As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For i = dirPlaces.Count - 1 To 0 Step -1
            stack.Push((dirPlaces(i), "", 0))
        Next

        Dim wildcardPatterns = If(query IsNot Nothing AndAlso Not query.NameIsRegex,
                                  SplitPatterns(query.NameMask),
                                  New List(Of String)())
        Dim hasExcludes = excludePatterns IsNot Nothing AndAlso excludePatterns.Count > 0
        Dim hasCols = query IsNot Nothing AndAlso query.HasColumnConditions
        Dim maxDepthHas = query IsNot Nothing AndAlso query.MaxDepth.HasValue
        Dim maxDepthVal = If(maxDepthHas, query.MaxDepth.Value, 0)
        Dim searchZips = query IsNot Nothing AndAlso query.SearchZipNames
        Dim data As New WIN32_FIND_DATAW()

        While stack.Count > 0
            If token.IsCancellationRequested Then
                summary.Stopped = True
                Exit While
            End If
            If summary.MatchedCount >= maxResults Then
                summary.Truncated = True
                Exit While
            End If

            Dim cur = stack.Pop()
            If Not visitedDirs.Add(cur.Dir) Then Continue While

            Dim pattern = LongSearchPath(cur.Dir)
            Dim handle = FindFirstFileExW(pattern,
                                          FINDEX_INFO_LEVELS.FindExInfoBasic,
                                          data,
                                          FINDEX_SEARCH_OPS.FindExSearchNameMatch,
                                          IntPtr.Zero,
                                          FIND_FIRST_EX_LARGE_FETCH)
            If handle = INVALID_HANDLE_VALUE Then
                Dim errCode = Marshal.GetLastWin32Error()
                If errCode <> ERROR_FILE_NOT_FOUND AndAlso errCode <> ERROR_NO_MORE_FILES Then
                    summary.UnreadableCount += 1
                    If reportProgress IsNot Nothing Then reportProgress(False)
                End If
                Continue While
            End If

            Try
                Do
                    If token.IsCancellationRequested Then
                        summary.Stopped = True
                        Exit Do
                    End If
                    If summary.MatchedCount >= maxResults Then
                        summary.Truncated = True
                        Exit Do
                    End If

                    Dim entryName = data.cFileName
                    If entryName = "." OrElse entryName = ".." Then Continue Do

                    summary.ScannedCount += 1
                    Dim attrs = CType(data.dwFileAttributes, FileAttributes)
                    Dim isDir = (attrs And FileAttributes.Directory) <> 0
                    Dim relPath = If(hasExcludes,
                                     If(cur.Rel.Length = 0, entryName, cur.Rel & "/" & entryName),
                                     "")

                    If isDir Then
                        If hasExcludes AndAlso MatchesExclusions(entryName, relPath, excludePatterns) Then Continue Do
                        ' Skip reparse points (symlinks/junctions) to avoid infinite directory loops.
                        If (attrs And FileAttributes.ReparsePoint) <> 0 Then Continue Do
                        Dim entryPath = CombineChildPath(cur.Dir, entryName)
                        If Not zipOnly AndAlso MatchesNamePrepared(entryName, query, nameRegex, wildcardPatterns) Then
                            Dim modified = SafeFromFileTime(data.ftLastWriteTimeHigh, data.ftLastWriteTimeLow)
                            If MatchesMetadata(0, modified, attrs, query) Then
                                Dim dirItem As New SearchResultItem() With {
                                    .Kind = SearchResultKind.File,
                                    .FullPath = entryPath,
                                    .Folder = cur.Dir,
                                    .Name = entryName,
                                    .SizeBytes = 0,
                                    .Modified = modified,
                                    .Attributes = attrs
                                }
                                If hasCols Then
                                    Dim colSummary = ""
                                    If Not MatchesColumnConditions(dirItem, query, columnRegistry, token, colSummary) Then
                                        If token.IsCancellationRequested Then
                                            summary.Stopped = True
                                            Exit Do
                                        End If
                                    Else
                                        If String.IsNullOrEmpty(dirItem.MatchSnippet) Then dirItem.MatchSnippet = colSummary
                                        If Not emitItem(dirItem) Then Exit Do
                                    End If
                                Else
                                    If Not emitItem(dirItem) Then Exit Do
                                End If
                            End If
                        End If
                        If Not maxDepthHas OrElse cur.Depth < maxDepthVal Then
                            stack.Push((entryPath, relPath, cur.Depth + 1))
                        End If
                    Else
                        If hasExcludes AndAlso MatchesExclusions(entryName, relPath, excludePatterns) Then Continue Do
                        If Not zipOnly AndAlso MatchesNamePrepared(entryName, query, nameRegex, wildcardPatterns) Then
                            Dim sizeBytes = (CLng(data.nFileSizeHigh) << 32) Or CLng(data.nFileSizeLow)
                            Dim modified = SafeFromFileTime(data.ftLastWriteTimeHigh, data.ftLastWriteTimeLow)
                            If MatchesMetadata(sizeBytes, modified, attrs, query) Then
                                Dim entryPath = CombineChildPath(cur.Dir, entryName)
                                Dim fileItem As New SearchResultItem() With {
                                    .Kind = SearchResultKind.File,
                                    .FullPath = entryPath,
                                    .Folder = cur.Dir,
                                    .Name = entryName,
                                    .SizeBytes = sizeBytes,
                                    .Modified = modified,
                                    .Attributes = attrs
                                }
                                If hasCols Then
                                    Dim colSummary = ""
                                    If Not MatchesColumnConditions(fileItem, query, columnRegistry, token, colSummary) Then
                                        If token.IsCancellationRequested Then
                                            summary.Stopped = True
                                            Exit Do
                                        End If
                                    Else
                                        If String.IsNullOrEmpty(fileItem.MatchSnippet) Then fileItem.MatchSnippet = colSummary
                                        If Not emitItem(fileItem) Then Exit Do
                                    End If
                                Else
                                    If Not emitItem(fileItem) Then Exit Do
                                End If
                            End If
                        End If
                        If searchZips AndAlso entryName.EndsWith(".zip", StringComparison.OrdinalIgnoreCase) Then
                            Dim entryPath = CombineChildPath(cur.Dir, entryName)
                            ScanZipFile(entryPath, query, nameRegex, excludePatterns, maxResults, summary, emitItem, token)
                        End If
                    End If
                    If (summary.ScannedCount And 255) = 0 AndAlso reportProgress IsNot Nothing Then reportProgress(False)
                Loop While FindNextFileW(handle, data)

                If Not summary.Stopped AndAlso summary.MatchedCount < maxResults Then
                    Dim endErr = Marshal.GetLastWin32Error()
                    If endErr <> 0 AndAlso endErr <> ERROR_NO_MORE_FILES AndAlso endErr <> ERROR_FILE_NOT_FOUND Then
                        summary.UnreadableCount += 1
                    End If
                End If
            Finally
                FindClose(handle)
            End Try
        End While
    End Sub

    ' Variant of MatchesName taking pre-split wildcard patterns to avoid per-entry allocations.
    Private Shared Function MatchesNamePrepared(name As String,
                                                query As SearchQuery,
                                                nameRegex As Regex,
                                                wildcardPatterns As List(Of String)) As Boolean
        If query Is Nothing Then Return True
        Dim candidate = If(name, "")
        If query.NameIsRegex Then
            If nameRegex Is Nothing Then Return False
            Try
                Return nameRegex.IsMatch(candidate)
            Catch ex As RegexMatchTimeoutException
                Return False
            End Try
        End If
        If wildcardPatterns Is Nothing OrElse wildcardPatterns.Count = 0 Then Return True
        Dim comparison = If(query.NameCaseSensitive, StringComparison.Ordinal, StringComparison.OrdinalIgnoreCase)
        For i = 0 To wildcardPatterns.Count - 1
            Dim pat = wildcardPatterns(i)
            If pat = "*" OrElse pat = "*.*" Then
                If pat = "*" OrElse candidate.Length > 0 Then Return True
            End If
            If WildcardMatch(candidate, pat, comparison) Then Return True
        Next
        Return False
    End Function

    Private Shared Function LongSearchPath(dir As String) As String
        If dir.StartsWith("\\?\", StringComparison.Ordinal) Then
            Return If(dir.EndsWith("\", StringComparison.Ordinal), dir & "*", dir & "\*")
        End If
        If dir.Length >= 240 Then
            Dim prefixed = If(dir.StartsWith("\\", StringComparison.Ordinal), "\\?\UNC\" & dir.Substring(2), "\\?\" & dir)
            Return If(prefixed.EndsWith("\", StringComparison.Ordinal), prefixed & "*", prefixed & "\*")
        End If
        Return If(dir.EndsWith("\", StringComparison.Ordinal), dir & "*", dir & "\*")
    End Function

    Private Shared Function CombineChildPath(dir As String, name As String) As String
        If dir.EndsWith("\", StringComparison.Ordinal) Then Return dir & name
        Return dir & "\" & name
    End Function

    Private Shared Function CombineRootAndRelative(root As String, relPath As String) As String
        Dim relWin = relPath.Replace("/"c, "\"c).TrimStart("\"c)
        If String.IsNullOrEmpty(root) Then Return relWin
        Dim normalizedRoot = If(root.Length = 2 AndAlso root(1) = ":"c, root & "\", root)
        Try
            Return IO.Path.Combine(normalizedRoot, relWin)
        Catch
            Return CombineChildPath(normalizedRoot, relWin)
        End Try
    End Function

    Private Shared Function SafeFromFileTime(high As UInteger, low As UInteger) As DateTime
        Dim ticks = (CLng(high) << 32) Or CLng(low)
        If ticks <= 0 OrElse ticks > MaxValidFileTime Then Return DateTime.MinValue
        Try
            Return DateTime.FromFileTime(ticks)
        Catch
            Return DateTime.MinValue
        End Try
    End Function

    Private Shared Function ParseListModTime(raw As String) As DateTime
        If String.IsNullOrEmpty(raw) Then Return DateTime.MinValue
        Dim dto As DateTimeOffset
        If DateTimeOffset.TryParse(raw, CultureInfo.InvariantCulture, DateTimeStyles.RoundtripKind, dto) Then
            Return dto.LocalDateTime
        End If
        Return DateTime.MinValue
    End Function

    Private Shared Function ReadElemString(obj As JsonElement, key As String) As String
        Dim prop As JsonElement
        If obj.ValueKind <> JsonValueKind.Object OrElse Not obj.TryGetProperty(key, prop) Then Return ""
        If prop.ValueKind = JsonValueKind.String Then Return If(prop.GetString(), "")
        Return ""
    End Function

    Private Shared Function ReadElemLong(obj As JsonElement, key As String) As Long
        Dim prop As JsonElement
        If obj.ValueKind <> JsonValueKind.Object OrElse Not obj.TryGetProperty(key, prop) Then Return 0
        If prop.ValueKind = JsonValueKind.Number Then
            Dim l As Long
            If prop.TryGetInt64(l) Then Return l
            Dim d As Double
            If prop.TryGetDouble(d) Then Return CLng(d)
        End If
        Return 0
    End Function

    Private Shared Function ReadElemBool(obj As JsonElement, key As String) As Boolean
        Dim prop As JsonElement
        If obj.ValueKind <> JsonValueKind.Object OrElse Not obj.TryGetProperty(key, prop) Then Return False
        Return prop.ValueKind = JsonValueKind.True
    End Function

End Class
