Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.IO.Compression
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Nodes
Imports System.Text.RegularExpressions
Imports System.Threading
Imports System.Threading.Tasks

' FILEDO-0716 (M4 P10): Non-blocking search engine for FileDO Commander (Alt+F7 / Alt+Shift+F7).
' Pure WPF-free engine covering:
'   - Name masks (multiple wildcard masks or regex, optional case sensitivity)
'   - Multiple places, recursion depth (Nothing=unlimited, 0=root only, N=root+N), exclusions
'   - Size range, date range, file attributes (Hidden, System, ReadOnly, Archive, Directory)
'   - Text inside files via `filedo find-text ... --events <file> --stop-file <file> --json nohist`
'   - Read-only entry-name search inside `.zip` archives (other archive kinds wait for M5)
'   - Duplicate files via `filedo cd <roots>... --events <file> --stop-file <file> --json nohist`
'   - Reparse-point loop safety, unreadable counting without aborting, cooperative cancellation
'     (managed traversal + child CLI stop-file), and bounded memory cap (default 50,000 results).

Public Enum SearchResultKind
    File = 0
    TextMatch = 1
    ZipEntry = 2
    Duplicate = 3
End Enum

Public Enum AttributeFilterMode
    Ignore = 0
    Require = 1
    Exclude = 2
End Enum

Public NotInheritable Class SearchQuery
    Public Const DefaultMaxResults As Integer = 50000

    ' Canonical encoding names matching cmd/filedo/text_codec.go resolveExplicitEncoding.
    Public Shared ReadOnly SupportedEncodings As String() = {
        "",
        "utf-8",
        "utf-16le",
        "utf-16be",
        "windows-1251",
        "windows-1252",
        "iso-8859-1",
        "cp866",
        "koi8-r"
    }

    Public Property NameMask As String = ""
    Public Property NameIsRegex As Boolean
    Public Property NameCaseSensitive As Boolean
    Public Property Places As String = ""
    ' Nothing = unlimited; 0 = root folder only; N = root + N subfolder levels.
    Public Property MaxDepth As Integer?
    Public Property ExcludeMasks As String = ""
    Public Property MinSizeBytes As Long?
    Public Property MaxSizeBytes As Long?
    Public Property NewerThan As DateTime?
    Public Property OlderThan As DateTime?
    Public Property HiddenMode As AttributeFilterMode = AttributeFilterMode.Ignore
    Public Property SystemMode As AttributeFilterMode = AttributeFilterMode.Ignore
    Public Property ReadOnlyMode As AttributeFilterMode = AttributeFilterMode.Ignore
    Public Property ArchiveMode As AttributeFilterMode = AttributeFilterMode.Ignore
    Public Property DirectoryMode As AttributeFilterMode = AttributeFilterMode.Ignore
    Public Property SearchText As String = ""
    Public Property TextRegex As Boolean
    Public Property TextIgnoreCase As Boolean = True
    Public Property TextEncoding As String = ""
    Public Property TextMaxMatches As Integer
    Public Property SearchZipNames As Boolean
    Public Property FindDuplicates As Boolean
    Public Property MaxResults As Integer = DefaultMaxResults
    Public Property ColumnConditions As New List(Of ColumnValueCondition)()
    Public Property ColumnReadTimeoutMs As Integer = ColumnValueResolver.DefaultTimeoutMs

    Public ReadOnly Property HasColumnConditions As Boolean
        Get
            Return ColumnConditions IsNot Nothing AndAlso ColumnConditions.Any(Function(c) c IsNot Nothing AndAlso c.IsActive)
        End Get
    End Property

    Public Function GetPlaceList() As List(Of String)
        Return SearchEngine.SplitPlaces(Places)
    End Function

    Public Function Clone() As SearchQuery
        Return New SearchQuery() With {
            .NameMask = NameMask,
            .NameIsRegex = NameIsRegex,
            .NameCaseSensitive = NameCaseSensitive,
            .Places = Places,
            .MaxDepth = MaxDepth,
            .ExcludeMasks = ExcludeMasks,
            .MinSizeBytes = MinSizeBytes,
            .MaxSizeBytes = MaxSizeBytes,
            .NewerThan = NewerThan,
            .OlderThan = OlderThan,
            .HiddenMode = HiddenMode,
            .SystemMode = SystemMode,
            .ReadOnlyMode = ReadOnlyMode,
            .ArchiveMode = ArchiveMode,
            .DirectoryMode = DirectoryMode,
            .SearchText = SearchText,
            .TextRegex = TextRegex,
            .TextIgnoreCase = TextIgnoreCase,
            .TextEncoding = TextEncoding,
            .TextMaxMatches = TextMaxMatches,
            .SearchZipNames = SearchZipNames,
            .FindDuplicates = FindDuplicates,
            .MaxResults = MaxResults,
            .ColumnConditions = If(ColumnConditions, New List(Of ColumnValueCondition)()).
                Where(Function(c) c IsNot Nothing).Select(Function(c) c.Clone()).ToList(),
            .ColumnReadTimeoutMs = ColumnReadTimeoutMs
        }
    End Function
End Class

Public NotInheritable Class SearchResultItem
    Public Property Kind As SearchResultKind = SearchResultKind.File
    Public Property FullPath As String = ""
    Public Property ArchiveEntryPath As String = ""
    Public Property Folder As String = ""
    Public Property Name As String = ""
    Public Property SizeBytes As Long
    Public Property Modified As DateTime
    Public Property Attributes As FileAttributes
    Public Property MatchLine As Integer
    Public Property MatchColumn As Integer
    Public Property MatchSnippet As String = ""
    Public Property MatchEncoding As String = ""
    Public Property DuplicateGroupId As Integer
    Public Property IsDuplicateOriginal As Boolean

    Public ReadOnly Property TargetPathForOpen As String
        Get
            Return FullPath
        End Get
    End Property

    Public ReadOnly Property IsDirectory As Boolean
        Get
            Return (Attributes And FileAttributes.Directory) <> 0
        End Get
    End Property
End Class

Public NotInheritable Class SearchSummary
    Public Property ScannedCount As Long
    Public Property MatchedCount As Integer
    Public Property UnreadableCount As Long
    Public Property ZipCorruptCount As Integer
    Public Property Truncated As Boolean
    Public Property Stopped As Boolean
    Public Property ErrorKey As String = ""
    Public Property ErrorDetail As String = ""

    Public Function Clone() As SearchSummary
        Return New SearchSummary() With {
            .ScannedCount = ScannedCount,
            .MatchedCount = MatchedCount,
            .UnreadableCount = UnreadableCount,
            .ZipCorruptCount = ZipCorruptCount,
            .Truncated = Truncated,
            .Stopped = Stopped,
            .ErrorKey = ErrorKey,
            .ErrorDetail = ErrorDetail
        }
    End Function
End Class

Public NotInheritable Class SearchEngine

    Private Const BatchSize As Integer = 64
    Private Const BatchIntervalMs As Integer = 100
    Private Const StopWaitMs As Integer = 1500
    Private Const MaxZipTextEntryBytes As Long = 64L * 1024L * 1024L
    Private Const BinaryHeadProbeBytes As Integer = 8192
    Private Const MaxSnippetChars As Integer = 240
    Private Shared _codePagesRegistered As Integer

    Private Sub New()
    End Sub

    Public Shared Function SplitPlaces(raw As String) As List(Of String)
        Dim result As New List(Of String)()
        If String.IsNullOrWhiteSpace(raw) Then Return result
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each part In raw.Split(";"c)
            Dim cleaned = part.Trim().Trim(""""c).Trim()
            If cleaned.Length = 0 Then Continue For
            If seen.Add(cleaned) Then result.Add(cleaned)
        Next
        Return result
    End Function

    Public Shared Function SplitPatterns(raw As String) As List(Of String)
        Dim result As New List(Of String)()
        If String.IsNullOrWhiteSpace(raw) Then Return result
        For Each part In raw.Split({";"c, ","c})
            Dim cleaned = part.Trim()
            If cleaned.Length > 0 Then result.Add(cleaned)
        Next
        Return result
    End Function

    Public Shared Function CompileNameRegex(query As SearchQuery, ByRef errorDetail As String) As Regex
        errorDetail = ""
        If query Is Nothing OrElse Not query.NameIsRegex Then Return Nothing
        Dim pat = If(query.NameMask, "").Trim()
        If pat.Length = 0 Then Return Nothing
        Dim opts = RegexOptions.CultureInvariant
        If Not query.NameCaseSensitive Then opts = opts Or RegexOptions.IgnoreCase
        Try
            Return New Regex(pat, opts, TimeSpan.FromMilliseconds(250))
        Catch ex As ArgumentException
            errorDetail = ex.Message
            Return Nothing
        End Try
    End Function

    Public Shared Function ValidateQuery(query As SearchQuery, ByRef errorKey As String, ByRef errorDetail As String) As Boolean
        errorKey = ""
        errorDetail = ""
        If query Is Nothing OrElse query.GetPlaceList().Count = 0 Then
            errorKey = "search.err.noPlace"
            Return False
        End If
        If query.NameIsRegex AndAlso Not String.IsNullOrWhiteSpace(query.NameMask) Then
            CompileNameRegex(query, errorDetail)
            If errorDetail.Length > 0 Then
                errorKey = "search.err.badRegex"
                Return False
            End If
        End If
        If query.TextRegex AndAlso Not String.IsNullOrWhiteSpace(query.SearchText) Then
            Try
                Dim opts = If(query.TextIgnoreCase, RegexOptions.IgnoreCase, RegexOptions.None) Or RegexOptions.CultureInvariant
                Dim ignored As New Regex(query.SearchText, opts, TimeSpan.FromMilliseconds(250))
                ignored.ToString()
            Catch ex As ArgumentException
                errorKey = "search.err.badRegex"
                errorDetail = ex.Message
                Return False
            End Try
        End If
        If query.MaxDepth.HasValue AndAlso query.MaxDepth.Value < 0 Then
            errorKey = "search.err.badNumber"
            Return False
        End If
        If query.MinSizeBytes.HasValue AndAlso query.MinSizeBytes.Value < 0 Then
            errorKey = "search.err.badNumber"
            Return False
        End If
        If query.MaxSizeBytes.HasValue AndAlso query.MaxSizeBytes.Value < 0 Then
            errorKey = "search.err.badNumber"
            Return False
        End If
        If query.MinSizeBytes.HasValue AndAlso query.MaxSizeBytes.HasValue AndAlso query.MinSizeBytes.Value > query.MaxSizeBytes.Value Then
            errorKey = "search.err.badNumber"
            Return False
        End If
        If query.ColumnConditions IsNot Nothing Then
            For Each cond In query.ColumnConditions
                If cond Is Nothing OrElse Not cond.IsActive Then Continue For
                Dim normOp = ColumnValueOperators.Normalize(cond.Op)
                If String.IsNullOrEmpty(normOp) Then
                    errorKey = "search.err.badColumnCondition"
                    Return False
                End If
                If ColumnValueOperators.RequiresValue(normOp) AndAlso String.IsNullOrWhiteSpace(cond.Value) Then
                    errorKey = "search.err.badColumnValue"
                    Return False
                End If
            Next
        End If
        Return True
    End Function

    ' Matches a filename (or zip entry basename) against wildcard masks or a compiled regex.
    Public Shared Function MatchesName(name As String, query As SearchQuery, nameRegex As Regex) As Boolean
        If query Is Nothing Then Return True
        Dim rawMask = If(query.NameMask, "").Trim()
        If rawMask.Length = 0 Then Return True
        Dim candidate = If(name, "")
        If query.NameIsRegex Then
            If nameRegex Is Nothing Then Return False
            Try
                Return nameRegex.IsMatch(candidate)
            Catch ex As RegexMatchTimeoutException
                Return False
            End Try
        End If
        Dim patterns = SplitPatterns(rawMask)
        If patterns.Count = 0 Then Return True
        Dim comparison = If(query.NameCaseSensitive, StringComparison.Ordinal, StringComparison.OrdinalIgnoreCase)
        For Each pat In patterns
            If pat = "*" OrElse pat = "*.*" Then
                If pat = "*" OrElse candidate.Length > 0 Then Return True
            End If
            If WildcardMatch(candidate, pat, comparison) Then Return True
        Next
        Return False
    End Function

    Public Shared Function WildcardMatch(text As String, pattern As String, comparison As StringComparison) As Boolean
        Dim ignoreCase = (comparison = StringComparison.OrdinalIgnoreCase OrElse comparison = StringComparison.CurrentCultureIgnoreCase OrElse comparison = StringComparison.InvariantCultureIgnoreCase)
        Dim src = If(text, "")
        Dim pat = If(pattern, "")
        If ignoreCase Then
            src = src.ToLowerInvariant()
            pat = pat.ToLowerInvariant()
        End If
        Dim si = 0
        Dim pi = 0
        Dim starIdx = -1
        Dim matchIdx = 0
        While si < src.Length
            If pi < pat.Length AndAlso (pat(pi) = "?"c OrElse pat(pi) = src(si)) Then
                si += 1
                pi += 1
            ElseIf pi < pat.Length AndAlso pat(pi) = "*"c Then
                starIdx = pi
                matchIdx = si
                pi += 1
            ElseIf starIdx >= 0 Then
                pi = starIdx + 1
                matchIdx += 1
                si = matchIdx
            Else
                Return False
            End If
        End While
        While pi < pat.Length AndAlso pat(pi) = "*"c
            pi += 1
        End While
        Return pi = pat.Length
    End Function

    Public Shared Function MatchesExclusions(name As String, relPath As String, excludePatterns As List(Of String)) As Boolean
        If excludePatterns Is Nothing OrElse excludePatterns.Count = 0 Then Return False
        Dim normRel = If(relPath, "").Replace("\"c, "/"c).TrimStart("/"c)
        For Each pat In excludePatterns
            Dim normPat = pat.Replace("\"c, "/"c).TrimStart("/"c)
            If WildcardMatch(name, normPat, StringComparison.OrdinalIgnoreCase) Then Return True
            If normRel.Length > 0 AndAlso WildcardMatch(normRel, normPat, StringComparison.OrdinalIgnoreCase) Then Return True
        Next
        Return False
    End Function

    Public Shared Function MatchesAttributes(attrs As FileAttributes, query As SearchQuery) As Boolean
        If query Is Nothing Then Return True
        If Not CheckAttribute(attrs, FileAttributes.Hidden, query.HiddenMode) Then Return False
        If Not CheckAttribute(attrs, FileAttributes.System, query.SystemMode) Then Return False
        If Not CheckAttribute(attrs, FileAttributes.ReadOnly, query.ReadOnlyMode) Then Return False
        If Not CheckAttribute(attrs, FileAttributes.Archive, query.ArchiveMode) Then Return False
        If Not CheckAttribute(attrs, FileAttributes.Directory, query.DirectoryMode) Then Return False
        Return True
    End Function

    Private Shared Function CheckAttribute(attrs As FileAttributes, flag As FileAttributes, mode As AttributeFilterMode) As Boolean
        Dim hasFlag = (attrs And flag) <> 0
        Select Case mode
            Case AttributeFilterMode.Require
                Return hasFlag
            Case AttributeFilterMode.Exclude
                Return Not hasFlag
            Case Else
                Return True
        End Select
    End Function

    Public Shared Function MatchesMetadata(sizeBytes As Long, modified As DateTime, attrs As FileAttributes, query As SearchQuery) As Boolean
        If query Is Nothing Then Return True
        If Not MatchesAttributes(attrs, query) Then Return False
        Dim isDir = (attrs And FileAttributes.Directory) <> 0
        If Not isDir Then
            If query.MinSizeBytes.HasValue AndAlso sizeBytes < query.MinSizeBytes.Value Then Return False
            If query.MaxSizeBytes.HasValue AndAlso sizeBytes > query.MaxSizeBytes.Value Then Return False
        ElseIf query.MinSizeBytes.HasValue OrElse query.MaxSizeBytes.HasValue Then
            Return False
        End If
        If query.NewerThan.HasValue AndAlso modified < query.NewerThan.Value Then Return False
        If query.OlderThan.HasValue AndAlso modified > query.OlderThan.Value Then Return False
        Return True
    End Function

    ' Evaluates all active registered column-value conditions against one search result item.
    ' Cancels cooperatively and fails softly on slow, unavailable, throwing, or unregistered providers.
    Public Shared Function MatchesColumnConditions(item As SearchResultItem,
                                                   query As SearchQuery,
                                                   registry As ColumnProviderRegistry,
                                                   token As CancellationToken,
                                                   ByRef matchedSummary As String) As Boolean
        matchedSummary = ""
        If query Is Nothing OrElse Not query.HasColumnConditions Then Return True
        If item Is Nothing OrElse registry Is Nothing Then Return False
        If token.IsCancellationRequested Then Return False

        Dim panelItem As New PanelItem(item.Name, item.SizeBytes, item.Modified, item.IsDirectory, item.Attributes) With {
            .FullPath = item.FullPath
        }
        Dim resolved As New Dictionary(Of String, Tuple(Of ColumnFieldDef, ColumnValue))(StringComparer.OrdinalIgnoreCase)
        Dim summaryParts As New List(Of String)()
        Dim culture = CultureInfo.CurrentCulture
        Dim opts As New LookOptions()
        Dim timeoutMs = query.ColumnReadTimeoutMs

        For Each cond In query.ColumnConditions
            If cond Is Nothing OrElse Not cond.IsActive Then Continue For
            If token.IsCancellationRequested Then Return False
            Dim fieldId = cond.FieldId.Trim()
            Dim cached As Tuple(Of ColumnFieldDef, ColumnValue) = Nothing
            If Not resolved.TryGetValue(fieldId, cached) Then
                Dim fieldDef = ColumnValueEvaluator.ResolveFieldDef(registry, fieldId)
                Dim val As ColumnValue
                Try
                    val = ColumnValueResolver.ReadOneSafe(registry, fieldId, item.Folder, panelItem, culture, opts, token, timeoutMs)
                Catch ex As OperationCanceledException
                    Return False
                Catch
                    val = ColumnValue.InaccessibleValue()
                End Try
                cached = Tuple.Create(fieldDef, val)
                resolved(fieldId) = cached
            End If
            Dim kind = If(cached.Item1 IsNot Nothing, cached.Item1.Kind, ColumnValueKind.Text)
            If Not ColumnValueEvaluator.Evaluate(cached.Item2, kind, cond.Op, cond.Value) Then Return False
            If cached.Item2 IsNot Nothing AndAlso cached.Item2.IsAvailable AndAlso Not String.IsNullOrEmpty(cached.Item2.DisplayText) Then
                Dim label = If(cached.Item1 IsNot Nothing, cached.Item1.DisplayHeader(), fieldId)
                summaryParts.Add(label & ": " & cached.Item2.DisplayText)
            End If
        Next
        matchedSummary = String.Join("; ", summaryParts)
        Return True
    End Function

    ' Resolves the folder to navigate to and the item name to highlight when jumping from a search result.
    ' For a `.zip` entry result, returns the `.zip` archive's parent folder and the archive filename.
    Public Shared Function ResolveJumpTarget(item As SearchResultItem) As (Folder As String, ItemName As String)
        If item Is Nothing Then Return (Nothing, Nothing)
        Return ResolveJumpTarget(item.TargetPathForOpen)
    End Function

    Public Shared Function ResolveJumpTarget(rawPath As String) As (Folder As String, ItemName As String)
        If String.IsNullOrWhiteSpace(rawPath) Then Return (Nothing, Nothing)
        Dim trimmed = rawPath.Trim().Trim(""""c).Trim()
        If trimmed.Length = 0 Then Return (Nothing, Nothing)
        Try
            Dim withoutSlash = trimmed.TrimEnd("\"c, "/"c)
            If withoutSlash.Length = 0 Then Return (trimmed, Nothing)
            Dim parent = IO.Path.GetDirectoryName(withoutSlash)
            Dim name = IO.Path.GetFileName(withoutSlash)
            If String.IsNullOrEmpty(parent) Then
                Return (withoutSlash & "\", Nothing)
            End If
            Return (parent, name)
        Catch
            Return (Nothing, Nothing)
        End Try
    End Function

    ' Builds exact `filedo find-text` arguments matching cmd/filedo/find_text_cmd.go and events.go.
    Public Shared Function BuildFindTextArguments(query As SearchQuery, eventsPath As String, stopPath As String) As List(Of String)
        Dim args As New List(Of String)()
        If Not String.IsNullOrEmpty(eventsPath) Then
            args.Add("--events")
            args.Add(eventsPath)
        End If
        If Not String.IsNullOrEmpty(stopPath) Then
            args.Add("--stop-file")
            args.Add(stopPath)
        End If
        args.Add("find-text")
        For Each place In query.GetPlaceList()
            args.Add(place)
        Next
        args.Add("--pattern")
        args.Add(If(query.SearchText, ""))
        If query.TextRegex Then args.Add("--regex")
        If query.TextIgnoreCase Then args.Add("--ignore-case")

        ' Wildcard name masks map directly to repeated --name <glob> flags.
        If Not query.NameIsRegex AndAlso Not String.IsNullOrWhiteSpace(query.NameMask) Then
            For Each pat In SplitPatterns(query.NameMask)
                args.Add("--name")
                args.Add(pat)
            Next
        End If
        If Not String.IsNullOrWhiteSpace(query.ExcludeMasks) Then
            For Each ex In SplitPatterns(query.ExcludeMasks)
                args.Add("--exclude")
                args.Add(ex)
            Next
        End If
        ' In find_text_cmd.go, task.depth starts at 1 for the root folder and 0 means unlimited.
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
            args.Add("--older")
            args.Add(query.OlderThan.Value.ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ", CultureInfo.InvariantCulture))
        End If
        If Not String.IsNullOrWhiteSpace(query.TextEncoding) Then
            args.Add("--encoding")
            args.Add(query.TextEncoding.Trim().ToLowerInvariant())
        End If
        Dim cap = If(query.TextMaxMatches > 0, query.TextMaxMatches, If(query.MaxResults > 0, query.MaxResults, SearchQuery.DefaultMaxResults))
        If cap > 0 Then
            args.Add("--max-matches")
            args.Add(cap.ToString(CultureInfo.InvariantCulture))
        End If
        args.Add("--json")
        args.Add("nohist")
        Return args
    End Function

    ' Builds exact `filedo cd` arguments matching cmd/filedo/main_duplicates_handler.go.
    Public Shared Function BuildDuplicatesArguments(query As SearchQuery, eventsPath As String, stopPath As String) As List(Of String)
        Dim args As New List(Of String)()
        If Not String.IsNullOrEmpty(eventsPath) Then
            args.Add("--events")
            args.Add(eventsPath)
        End If
        If Not String.IsNullOrEmpty(stopPath) Then
            args.Add("--stop-file")
            args.Add(stopPath)
        End If
        args.Add("cd")
        For Each place In query.GetPlaceList()
            args.Add(place)
        Next
        args.Add("--json")
        args.Add("nohist")
        Return args
    End Function

    ' Parses one JSONL line written by FileDO's --events channel for `find-text`.
    ' Returns True when a match SearchResultItem was produced.
    Public Shared Function ParseFindTextEventLine(line As String,
                                                  ByRef item As SearchResultItem,
                                                  ByRef scannedItems As Long,
                                                  ByRef unreadableCount As Long,
                                                  ByRef resultTruncated As Boolean,
                                                  ByRef isResultEvent As Boolean) As Boolean
        item = Nothing
        isResultEvent = False
        If String.IsNullOrWhiteSpace(line) Then Return False
        Dim root As JsonObject = Nothing
        Try
            root = TryCast(JsonNode.Parse(line), JsonObject)
        Catch
            Return False
        End Try
        If root Is Nothing Then Return False
        Dim kind = ReadJsonString(root, "kind")
        Dim data = TryCast(root("data"), JsonObject)
        If data Is Nothing Then Return False

        Select Case kind
            Case "finding"
                Dim fType = ReadJsonString(data, "type")
                If Not String.Equals(fType, "match", StringComparison.OrdinalIgnoreCase) Then Return False
                Dim details = TryCast(data("details"), JsonObject)
                If details Is Nothing Then Return False
                Dim fullPath = ReadJsonString(details, "path")
                If String.IsNullOrEmpty(fullPath) Then Return False
                Dim info = TryStatFile(fullPath)
                item = New SearchResultItem() With {
                    .Kind = SearchResultKind.TextMatch,
                    .FullPath = fullPath,
                    .Folder = SafeParentFolder(fullPath),
                    .Name = SafeFileName(fullPath),
                    .SizeBytes = info.Size,
                    .Modified = info.Modified,
                    .Attributes = info.Attributes,
                    .MatchLine = CInt(Math.Max(0, ReadJsonLong(details, "line"))),
                    .MatchColumn = CInt(Math.Max(0, ReadJsonLong(details, "column"))),
                    .MatchSnippet = ReadJsonString(details, "snippet"),
                    .MatchEncoding = ReadJsonString(details, "encoding")
                }
                Return True

            Case "progress"
                Dim done = ReadJsonLong(data, "doneItems")
                If done > scannedItems Then scannedItems = done
                Return False

            Case "result"
                isResultEvent = True
                Dim numbers = TryCast(data("numbers"), JsonObject)
                If numbers IsNot Nothing Then
                    Dim s = ReadJsonLong(numbers, "scannedFiles")
                    If s > scannedItems Then scannedItems = s
                    Dim u = ReadJsonLong(numbers, "unreadableCount")
                    If u > unreadableCount Then unreadableCount = u
                End If
                If ReadJsonBool(data, "truncated") Then resultTruncated = True
                Return False

            Case Else
                Return False
        End Select
    End Function

    ' Parses the single JSON output object printed by `filedo cd ... --json nohist`.
    Public Shared Function ParseDuplicatesJson(jsonText As String,
                                               query As SearchQuery,
                                               ByRef scannedFiles As Long,
                                               ByRef unreadableCount As Long,
                                               ByRef truncated As Boolean) As List(Of SearchResultItem)
        Dim items As New List(Of SearchResultItem)()
        scannedFiles = 0
        unreadableCount = 0
        truncated = False
        If String.IsNullOrWhiteSpace(jsonText) Then Return items
        Dim line = ExtractLastJsonObject(jsonText)
        If line Is Nothing Then Return items
        Dim root As JsonObject = Nothing
        Try
            root = TryCast(JsonNode.Parse(line), JsonObject)
        Catch
            Return items
        End Try
        If root Is Nothing Then Return items
        Dim numbers = TryCast(root("numbers"), JsonObject)
        If numbers IsNot Nothing Then
            scannedFiles = ReadJsonLong(numbers, "filesScanned")
            unreadableCount = ReadJsonLong(numbers, "unreadable")
        End If
        Dim data = TryCast(root("data"), JsonObject)
        If data Is Nothing Then Return items
        truncated = ReadJsonBool(data, "truncated")
        Dim groups = TryCast(data("groups"), JsonArray)
        If groups Is Nothing Then Return items

        Dim errDetail = ""
        Dim nameRegex = CompileNameRegex(query, errDetail)
        Dim excludePatterns = If(query IsNot Nothing, SplitPatterns(query.ExcludeMasks), New List(Of String)())
        Dim maxResults = If(query IsNot Nothing AndAlso query.MaxResults > 0, query.MaxResults, SearchQuery.DefaultMaxResults)

        Dim groupId = 0
        For Each node In groups
            Dim g = TryCast(node, JsonObject)
            If g Is Nothing Then Continue For
            groupId += 1
            Dim sizeBytes = ReadJsonLong(g, "sizeBytes")
            Dim hash = ReadJsonString(g, "hash")
            Dim keptPath = ReadJsonString(g, "keptPath")
            Dim groupCandidates As New List(Of (Path As String, IsKept As Boolean))()
            If Not String.IsNullOrEmpty(keptPath) Then
                groupCandidates.Add((keptPath, True))
            End If
            Dim dupArr = TryCast(g("duplicatePaths"), JsonArray)
            If dupArr IsNot Nothing Then
                For Each d In dupArr
                    Dim dp = TryGetNodeString(d)
                    If Not String.IsNullOrEmpty(dp) Then groupCandidates.Add((dp, False))
                Next
            End If
            For Each cand In groupCandidates
                If items.Count >= maxResults Then
                    truncated = True
                    Return items
                End If
                Dim fileName = SafeFileName(cand.Path)
                Dim info = TryStatFile(cand.Path)
                Dim effectiveSize = If(info.Size > 0, info.Size, sizeBytes)
                If query IsNot Nothing Then
                    If Not MatchesName(fileName, query, nameRegex) Then Continue For
                    If MatchesExclusions(fileName, cand.Path, excludePatterns) Then Continue For
                    If Not MatchesMetadata(effectiveSize, info.Modified, info.Attributes, query) Then Continue For
                End If
                items.Add(New SearchResultItem() With {
                    .Kind = SearchResultKind.Duplicate,
                    .FullPath = cand.Path,
                    .Folder = SafeParentFolder(cand.Path),
                    .Name = fileName,
                    .SizeBytes = effectiveSize,
                    .Modified = info.Modified,
                    .Attributes = info.Attributes,
                    .DuplicateGroupId = groupId,
                    .IsDuplicateOriginal = cand.IsKept,
                    .MatchSnippet = If(hash.Length > 12, hash.Substring(0, 12), hash)
                })
            Next
        Next
        Return items
    End Function

    ' Scans entries inside a single `.zip` archive in read-only mode.
    ' When query.SearchText is empty, matches entry names (plus size/date/exclusions).
    ' When query.SearchText is non-empty, searches decoded entry text contents and returns only matching entries.
    ' Never throws on corrupt, locked, or missing archives; sets corrupt = True instead.
    Public Shared Function SearchZipEntries(zipPath As String,
                                            query As SearchQuery,
                                            nameRegex As Regex,
                                            excludePatterns As List(Of String),
                                            remainingCapacity As Integer,
                                            token As CancellationToken,
                                            ByRef corrupt As Boolean,
                                            ByRef truncated As Boolean) As List(Of SearchResultItem)
        Dim matches As New List(Of SearchResultItem)()
        corrupt = False
        truncated = False
        If remainingCapacity <= 0 OrElse String.IsNullOrWhiteSpace(zipPath) Then Return matches
        If token.IsCancellationRequested Then Return matches

        Dim hasText = query IsNot Nothing AndAlso Not String.IsNullOrEmpty(query.SearchText)
        Dim textRegex As Regex = Nothing
        If hasText AndAlso query.TextRegex Then
            Try
                Dim opts = If(query.TextIgnoreCase, RegexOptions.IgnoreCase, RegexOptions.None) Or RegexOptions.CultureInvariant
                textRegex = New Regex(query.SearchText, opts, TimeSpan.FromMilliseconds(250))
            Catch ex As ArgumentException
                Return matches
            End Try
        End If

        Try
            Using fs As New FileStream(zipPath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite),
                  archive As New ZipArchive(fs, ZipArchiveMode.Read, leaveOpen:=False)
                Dim archiveFolder = SafeParentFolder(zipPath)
                For Each entry In archive.Entries
                    If token.IsCancellationRequested Then Exit For
                    If String.IsNullOrEmpty(entry.Name) Then Continue For
                    Dim relEntry = entry.FullName.Replace("\"c, "/"c)
                    If MatchesExclusions(entry.Name, relEntry, excludePatterns) Then Continue For
                    If Not MatchesName(entry.Name, query, nameRegex) Then Continue For
                    Dim entryModified = entry.LastWriteTime.LocalDateTime
                    If query IsNot Nothing Then
                        If query.MinSizeBytes.HasValue AndAlso entry.Length < query.MinSizeBytes.Value Then Continue For
                        If query.MaxSizeBytes.HasValue AndAlso entry.Length > query.MaxSizeBytes.Value Then Continue For
                        If query.NewerThan.HasValue AndAlso entryModified < query.NewerThan.Value Then Continue For
                        If query.OlderThan.HasValue AndAlso entryModified > query.OlderThan.Value Then Continue For
                    End If
                    If hasText Then
                        SearchZipEntryText(entry, zipPath, archiveFolder, relEntry, entryModified, query, textRegex, remainingCapacity, token, matches, truncated)
                        If truncated Then Exit For
                    Else
                        If matches.Count >= remainingCapacity Then
                            truncated = True
                            Exit For
                        End If
                        matches.Add(New SearchResultItem() With {
                            .Kind = SearchResultKind.ZipEntry,
                            .FullPath = zipPath,
                            .ArchiveEntryPath = relEntry,
                            .Folder = archiveFolder,
                            .Name = entry.Name,
                            .SizeBytes = entry.Length,
                            .Modified = entryModified,
                            .Attributes = FileAttributes.Archive
                        })
                    End If
                Next
            End Using
        Catch ex As OperationCanceledException
            Return matches
        Catch ex As Exception
            corrupt = True
        End Try
        Return matches
    End Function

    Private Shared Sub EnsureCodePagesRegistered()
        If Interlocked.Exchange(_codePagesRegistered, 1) = 0 Then
            Encoding.RegisterProvider(CodePagesEncodingProvider.Instance)
        End If
    End Sub

    Private Shared Sub SearchZipEntryText(entry As ZipArchiveEntry,
                                          zipPath As String,
                                          archiveFolder As String,
                                          relEntry As String,
                                          entryModified As DateTime,
                                          query As SearchQuery,
                                          textRegex As Regex,
                                          remainingCapacity As Integer,
                                          token As CancellationToken,
                                          matches As List(Of SearchResultItem),
                                          ByRef truncated As Boolean)
        If entry.Length <= 0 OrElse entry.Length > MaxZipTextEntryBytes Then Return
        Dim rawBytes = ReadZipEntryBytes(entry, MaxZipTextEntryBytes, token)
        If rawBytes Is Nothing OrElse rawBytes.Length = 0 Then Return

        Dim decoded As String = Nothing
        Dim encName = ""
        If Not TryDecodeTextBytes(rawBytes, query.TextEncoding, decoded, encName) Then Return
        If String.IsNullOrEmpty(decoded) Then Return

        Dim lines = SplitLinesPreserveOrder(decoded)
        Dim comparison = If(query.TextIgnoreCase, StringComparison.OrdinalIgnoreCase, StringComparison.Ordinal)
        Dim needle = query.SearchText

        For lineIdx = 0 To lines.Count - 1
            If (lineIdx And 255) = 0 AndAlso token.IsCancellationRequested Then Exit For
            Dim line = lines(lineIdx)
            Dim lineNo = lineIdx + 1
            If query.TextRegex Then
                If textRegex Is Nothing Then Return
                Dim mCol As MatchCollection
                Try
                    mCol = textRegex.Matches(line)
                Catch ex As RegexMatchTimeoutException
                    Continue For
                End Try
                For Each m As Match In mCol
                    If Not m.Success Then Continue For
                    If matches.Count >= remainingCapacity Then
                        truncated = True
                        Return
                    End If
                    matches.Add(New SearchResultItem() With {
                        .Kind = SearchResultKind.ZipEntry,
                        .FullPath = zipPath,
                        .ArchiveEntryPath = relEntry,
                        .Folder = archiveFolder,
                        .Name = entry.Name,
                        .SizeBytes = entry.Length,
                        .Modified = entryModified,
                        .Attributes = FileAttributes.Archive,
                        .MatchLine = lineNo,
                        .MatchColumn = m.Index + 1,
                        .MatchSnippet = FormatMatchSnippet(line, m.Index),
                        .MatchEncoding = encName
                    })
                Next
            Else
                Dim offset = 0
                While offset <= line.Length
                    Dim pos = line.IndexOf(needle, offset, comparison)
                    If pos < 0 Then Exit While
                    If matches.Count >= remainingCapacity Then
                        truncated = True
                        Return
                    End If
                    matches.Add(New SearchResultItem() With {
                        .Kind = SearchResultKind.ZipEntry,
                        .FullPath = zipPath,
                        .ArchiveEntryPath = relEntry,
                        .Folder = archiveFolder,
                        .Name = entry.Name,
                        .SizeBytes = entry.Length,
                        .Modified = entryModified,
                        .Attributes = FileAttributes.Archive,
                        .MatchLine = lineNo,
                        .MatchColumn = pos + 1,
                        .MatchSnippet = FormatMatchSnippet(line, pos),
                        .MatchEncoding = encName
                    })
                    offset = pos + Math.Max(1, needle.Length)
                End While
            End If
        Next
    End Sub

    Private Shared Function ReadZipEntryBytes(entry As ZipArchiveEntry, maxBytes As Long, token As CancellationToken) As Byte()
        Try
            Using src = entry.Open()
                Dim initialCap = CInt(Math.Min(Math.Max(entry.Length, 0L), 65536L))
                Using ms As New MemoryStream(initialCap)
                    Dim buf(16383) As Byte
                    Dim total As Long = 0
                    While True
                        If token.IsCancellationRequested Then Return Nothing
                        Dim read = src.Read(buf, 0, buf.Length)
                        If read <= 0 Then Exit While
                        total += read
                        If total > maxBytes Then Return Nothing
                        ms.Write(buf, 0, read)
                    End While
                    Return ms.ToArray()
                End Using
            End Using
        Catch ex As OperationCanceledException
            Return Nothing
        Catch ex As Exception
            ' Encrypted, unsupported-method, or unreadable single entry: skip without failing the archive.
            Return Nothing
        End Try
    End Function

    Private Shared Function TryDecodeTextBytes(bytes As Byte(), explicitEncoding As String, ByRef decoded As String, ByRef encName As String) As Boolean
        decoded = ""
        encName = ""
        If bytes Is Nothing OrElse bytes.Length = 0 Then Return False
        EnsureCodePagesRegistered()

        Dim req = If(explicitEncoding, "").Trim().ToLowerInvariant()
        Dim hasUtf8Bom = bytes.Length >= 3 AndAlso bytes(0) = &HEF AndAlso bytes(1) = &HBB AndAlso bytes(2) = &HBF
        Dim hasUtf16LeBom = bytes.Length >= 2 AndAlso bytes(0) = &HFF AndAlso bytes(1) = &HFE
        Dim hasUtf16BeBom = bytes.Length >= 2 AndAlso bytes(0) = &HFE AndAlso bytes(1) = &HFF

        Dim isUtf16 = (req = "utf-16le" OrElse req = "utf-16be") OrElse (req.Length = 0 AndAlso (hasUtf16LeBom OrElse hasUtf16BeBom))
        If Not isUtf16 Then
            Dim probeLen = Math.Min(bytes.Length, BinaryHeadProbeBytes)
            For i = 0 To probeLen - 1
                If bytes(i) = 0 Then Return False
            Next
        End If

        If req.Length > 0 Then
            Dim enc As Encoding = ResolveExplicitEncoding(req)
            If enc Is Nothing Then Return False
            Dim startOff = 0
            If req = "utf-8" AndAlso hasUtf8Bom Then startOff = 3
            If req = "utf-16le" AndAlso hasUtf16LeBom Then startOff = 2
            If req = "utf-16be" AndAlso hasUtf16BeBom Then startOff = 2
            decoded = enc.GetString(bytes, startOff, bytes.Length - startOff)
            encName = req
            Return True
        End If

        If hasUtf8Bom Then
            decoded = Encoding.UTF8.GetString(bytes, 3, bytes.Length - 3)
            encName = "utf-8"
            Return True
        End If
        If hasUtf16LeBom Then
            decoded = Encoding.Unicode.GetString(bytes, 2, bytes.Length - 2)
            encName = "utf-16le"
            Return True
        End If
        If hasUtf16BeBom Then
            decoded = Encoding.BigEndianUnicode.GetString(bytes, 2, bytes.Length - 2)
            encName = "utf-16be"
            Return True
        End If

        Try
            Dim strictUtf8 As New UTF8Encoding(encoderShouldEmitUTF8Identifier:=False, throwOnInvalidBytes:=True)
            decoded = strictUtf8.GetString(bytes)
            encName = "utf-8"
            Return True
        Catch ex As DecoderFallbackException
            decoded = Encoding.GetEncoding(1252).GetString(bytes)
            encName = "windows-1252"
            Return True
        End Try
    End Function

    Private Shared Function ResolveExplicitEncoding(name As String) As Encoding
        Select Case name
            Case "utf-8"
                Return Encoding.UTF8
            Case "utf-16le"
                Return Encoding.Unicode
            Case "utf-16be"
                Return Encoding.BigEndianUnicode
            Case "windows-1251"
                Return Encoding.GetEncoding(1251)
            Case "windows-1252"
                Return Encoding.GetEncoding(1252)
            Case "iso-8859-1"
                Return Encoding.GetEncoding(28591)
            Case "cp866"
                Return Encoding.GetEncoding(866)
            Case "koi8-r"
                Return Encoding.GetEncoding(20866)
            Case Else
                Return Nothing
        End Select
    End Function

    Private Shared Function SplitLinesPreserveOrder(content As String) As List(Of String)
        Dim lines As New List(Of String)()
        If String.IsNullOrEmpty(content) Then Return lines
        Dim start = 0
        Dim i = 0
        While i < content.Length
            Dim ch = content(i)
            If ch = ChrW(13) OrElse ch = ChrW(10) Then
                lines.Add(content.Substring(start, i - start))
                If ch = ChrW(13) AndAlso i + 1 < content.Length AndAlso content(i + 1) = ChrW(10) Then
                    i += 2
                Else
                    i += 1
                End If
                start = i
            Else
                i += 1
            End If
        End While
        If start < content.Length Then
            lines.Add(content.Substring(start))
        End If
        Return lines
    End Function

    Private Shared Function FormatMatchSnippet(line As String, matchIdx As Integer) As String
        If String.IsNullOrEmpty(line) Then Return ""
        If line.Length <= MaxSnippetChars Then Return line.Trim()
        Dim start = 0
        If matchIdx >= 160 Then
            start = Math.Max(0, Math.Min(matchIdx - 80, line.Length - MaxSnippetChars))
        End If
        Dim len = Math.Min(MaxSnippetChars, line.Length - start)
        Return line.Substring(start, len).Trim()
    End Function

    ' Runs a full search synchronously on the caller's thread (call via Task.Run from UI).
    Public Shared Function Run(query As SearchQuery,
                               fileDoExe As String,
                               onBatch As Action(Of IReadOnlyList(Of SearchResultItem)),
                               onProgress As Action(Of SearchSummary),
                               token As CancellationToken,
                               Optional columnRegistry As ColumnProviderRegistry = Nothing) As SearchSummary
        Dim summary As New SearchSummary()
        Dim errKey = ""
        Dim errDetail = ""
        If Not ValidateQuery(query, errKey, errDetail) Then
            summary.ErrorKey = errKey
            summary.ErrorDetail = errDetail
            Return summary
        End If

        Dim maxResults = If(query.MaxResults > 0, query.MaxResults, SearchQuery.DefaultMaxResults)
        Dim hasText = Not String.IsNullOrEmpty(query.SearchText)
        If hasText AndAlso query.TextMaxMatches > 0 AndAlso query.TextMaxMatches < maxResults Then
            maxResults = query.TextMaxMatches
        End If
        Dim needCli = hasText OrElse query.FindDuplicates
        Dim resolvedCli = fileDoExe
        If needCli AndAlso (String.IsNullOrWhiteSpace(resolvedCli) OrElse Not File.Exists(resolvedCli)) Then
            resolvedCli = CommandLineRun.FindFileDoCli()
        End If
        If needCli AndAlso (String.IsNullOrWhiteSpace(resolvedCli) OrElse Not File.Exists(resolvedCli)) Then
            summary.ErrorKey = "search.err.noFileDo"
            Return summary
        End If

        Dim batch As New List(Of SearchResultItem)(BatchSize)
        Dim lastFlush = Environment.TickCount64
        Dim lastProgress = Environment.TickCount64

        Dim flushBatch = Sub(force As Boolean)
                             If batch.Count = 0 Then Return
                             Dim now = Environment.TickCount64
                             If Not force AndAlso batch.Count < BatchSize AndAlso (now - lastFlush) < BatchIntervalMs Then Return
                             Dim copy = batch.ToList()
                             batch.Clear()
                             lastFlush = now
                             If onBatch IsNot Nothing Then onBatch.Invoke(copy)
                         End Sub

        Dim reportProgress = Sub(force As Boolean)
                                 If onProgress Is Nothing Then Return
                                 Dim now = Environment.TickCount64
                                 If Not force AndAlso (now - lastProgress) < BatchIntervalMs Then Return
                                 lastProgress = now
                                 onProgress.Invoke(summary.Clone())
                             End Sub

        Dim emitItem = Function(item As SearchResultItem) As Boolean
                           If summary.MatchedCount >= maxResults Then
                               summary.Truncated = True
                               Return False
                           End If
                           summary.MatchedCount += 1
                           batch.Add(item)
                           flushBatch(False)
                           reportProgress(False)
                           Return True
                       End Function

        Dim excludePatterns = SplitPatterns(query.ExcludeMasks)
        Dim regexErr = ""
        Dim nameRegex = CompileNameRegex(query, regexErr)
        Dim effectiveColReg = If(query.HasColumnConditions,
                                 If(columnRegistry, ColumnProviderRegistry.CreateDefault(Function() resolvedCli)),
                                 columnRegistry)

        If query.FindDuplicates Then
            RunDuplicatesCli(resolvedCli, query, maxResults, summary, emitItem, reportProgress, token, effectiveColReg)
        ElseIf hasText Then
            RunFindTextCli(resolvedCli, query, nameRegex, excludePatterns, maxResults, summary, emitItem, reportProgress, token, effectiveColReg)
            If query.SearchZipNames AndAlso Not token.IsCancellationRequested AndAlso Not summary.Truncated AndAlso summary.ErrorKey.Length = 0 Then
                RunManagedWalk(query, nameRegex, excludePatterns, maxResults, zipOnly:=True, summary, emitItem, reportProgress, token, effectiveColReg)
            End If
        Else
            RunManagedWalk(query, nameRegex, excludePatterns, maxResults, zipOnly:=False, summary, emitItem, reportProgress, token, effectiveColReg)
        End If

        flushBatch(True)
        If token.IsCancellationRequested Then summary.Stopped = True
        reportProgress(True)
        Return summary
    End Function

    Private Shared Sub RunManagedWalk(query As SearchQuery,
                                      nameRegex As Regex,
                                      excludePatterns As List(Of String),
                                      maxResults As Integer,
                                      zipOnly As Boolean,
                                      summary As SearchSummary,
                                      emitItem As Func(Of SearchResultItem, Boolean),
                                      reportProgress As Action(Of Boolean),
                                      token As CancellationToken,
                                      columnRegistry As ColumnProviderRegistry)
        Dim places = query.GetPlaceList()
        Dim stack As New Stack(Of (Dir As String, Root As String, Depth As Integer))()
        Dim visitedDirs As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)

        For i = places.Count - 1 To 0 Step -1
            Dim raw = places(i)
            Try
                Dim full = IO.Path.GetFullPath(raw)
                If Directory.Exists(full) Then
                    stack.Push((full, full, 0))
                ElseIf File.Exists(full) Then
                    If Not zipOnly Then
                        ProcessSingleFile(full, full, query, nameRegex, excludePatterns, summary, emitItem, token, columnRegistry)
                    ElseIf String.Equals(IO.Path.GetExtension(full), ".zip", StringComparison.OrdinalIgnoreCase) Then
                        ScanZipFile(full, query, nameRegex, excludePatterns, maxResults, summary, emitItem, token)
                    End If
                Else
                    summary.UnreadableCount += 1
                End If
            Catch
                summary.UnreadableCount += 1
            End Try
        Next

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

            Dim entries As IEnumerable(Of String)
            Try
                entries = Directory.EnumerateFileSystemEntries(cur.Dir)
            Catch
                summary.UnreadableCount += 1
                reportProgress(False)
                Continue While
            End Try

            Try
                For Each entryPath In entries
                    If token.IsCancellationRequested Then
                        summary.Stopped = True
                        Exit For
                    End If
                    If summary.MatchedCount >= maxResults Then
                        summary.Truncated = True
                        Exit For
                    End If

                    Dim entryName = SafeFileName(entryPath)
                    Dim relPath = SafeRelativePath(cur.Root, entryPath)
                    Dim info As EntryStat
                    Try
                        info = StatEntry(entryPath)
                    Catch
                        summary.UnreadableCount += 1
                        Continue For
                    End Try

                    summary.ScannedCount += 1
                    If info.IsDirectory Then
                        If MatchesExclusions(entryName, relPath, excludePatterns) Then Continue For
                        ' Skip reparse points (symlinks/junctions) to avoid infinite directory loops.
                        If (info.Attributes And FileAttributes.ReparsePoint) <> 0 Then Continue For
                        If Not zipOnly AndAlso MatchesName(entryName, query, nameRegex) AndAlso MatchesMetadata(0, info.Modified, info.Attributes, query) Then
                            Dim dirItem As New SearchResultItem() With {
                                .Kind = SearchResultKind.File,
                                .FullPath = entryPath,
                                .Folder = cur.Dir,
                                .Name = entryName,
                                .SizeBytes = 0,
                                .Modified = info.Modified,
                                .Attributes = info.Attributes
                            }
                            Dim colSummary = ""
                            If MatchesColumnConditions(dirItem, query, columnRegistry, token, colSummary) Then
                                If String.IsNullOrEmpty(dirItem.MatchSnippet) Then dirItem.MatchSnippet = colSummary
                                If Not emitItem(dirItem) Then Exit For
                            ElseIf token.IsCancellationRequested Then
                                summary.Stopped = True
                                Exit For
                            End If
                        End If
                        If Not query.MaxDepth.HasValue OrElse cur.Depth < query.MaxDepth.Value Then
                            stack.Push((entryPath, cur.Root, cur.Depth + 1))
                        End If
                    Else
                        If MatchesExclusions(entryName, relPath, excludePatterns) Then Continue For
                        If Not zipOnly Then
                            If MatchesName(entryName, query, nameRegex) AndAlso MatchesMetadata(info.Size, info.Modified, info.Attributes, query) Then
                                Dim fileItem As New SearchResultItem() With {
                                    .Kind = SearchResultKind.File,
                                    .FullPath = entryPath,
                                    .Folder = cur.Dir,
                                    .Name = entryName,
                                    .SizeBytes = info.Size,
                                    .Modified = info.Modified,
                                    .Attributes = info.Attributes
                                }
                                Dim colSummary = ""
                                If MatchesColumnConditions(fileItem, query, columnRegistry, token, colSummary) Then
                                    If String.IsNullOrEmpty(fileItem.MatchSnippet) Then fileItem.MatchSnippet = colSummary
                                    If Not emitItem(fileItem) Then Exit For
                                ElseIf token.IsCancellationRequested Then
                                    summary.Stopped = True
                                    Exit For
                                End If
                            End If
                        End If
                        If query.SearchZipNames AndAlso String.Equals(IO.Path.GetExtension(entryName), ".zip", StringComparison.OrdinalIgnoreCase) Then
                            ScanZipFile(entryPath, query, nameRegex, excludePatterns, maxResults, summary, emitItem, token)
                        End If
                    End If
                    If (summary.ScannedCount And 255) = 0 Then reportProgress(False)
                Next
            Catch
                summary.UnreadableCount += 1
            End Try
        End While
    End Sub

    Private Shared Sub ProcessSingleFile(fullPath As String,
                                         root As String,
                                         query As SearchQuery,
                                         nameRegex As Regex,
                                         excludePatterns As List(Of String),
                                         summary As SearchSummary,
                                         emitItem As Func(Of SearchResultItem, Boolean),
                                         token As CancellationToken,
                                         columnRegistry As ColumnProviderRegistry)
        If token.IsCancellationRequested Then
            summary.Stopped = True
            Return
        End If
        Dim entryName = SafeFileName(fullPath)
        Dim relPath = SafeRelativePath(root, fullPath)
        summary.ScannedCount += 1
        Dim info As EntryStat
        Try
            info = StatEntry(fullPath)
        Catch
            summary.UnreadableCount += 1
            Return
        End Try
        If MatchesExclusions(entryName, relPath, excludePatterns) Then Return
        If MatchesName(entryName, query, nameRegex) AndAlso MatchesMetadata(info.Size, info.Modified, info.Attributes, query) Then
            Dim fileItem As New SearchResultItem() With {
                .Kind = SearchResultKind.File,
                .FullPath = fullPath,
                .Folder = SafeParentFolder(fullPath),
                .Name = entryName,
                .SizeBytes = info.Size,
                .Modified = info.Modified,
                .Attributes = info.Attributes
            }
            Dim colSummary = ""
            If MatchesColumnConditions(fileItem, query, columnRegistry, token, colSummary) Then
                If String.IsNullOrEmpty(fileItem.MatchSnippet) Then fileItem.MatchSnippet = colSummary
                emitItem(fileItem)
            ElseIf token.IsCancellationRequested Then
                summary.Stopped = True
            End If
        End If
    End Sub

    Private Shared Sub ScanZipFile(zipPath As String,
                                   query As SearchQuery,
                                   nameRegex As Regex,
                                   excludePatterns As List(Of String),
                                   maxResults As Integer,
                                   summary As SearchSummary,
                                   emitItem As Func(Of SearchResultItem, Boolean),
                                   token As CancellationToken)
        Dim remain = maxResults - summary.MatchedCount
        If remain <= 0 Then
            summary.Truncated = True
            Return
        End If
        Dim corrupt = False
        Dim zipTrunc = False
        Dim hits = SearchZipEntries(zipPath, query, nameRegex, excludePatterns, remain, token, corrupt, zipTrunc)
        If corrupt Then
            summary.ZipCorruptCount += 1
            summary.UnreadableCount += 1
            Return
        End If
        For Each h In hits
            If Not emitItem(h) Then Exit For
        Next
        If zipTrunc Then summary.Truncated = True
    End Sub

    Private Shared Sub RunFindTextCli(fileDoExe As String,
                                      query As SearchQuery,
                                      nameRegex As Regex,
                                      excludePatterns As List(Of String),
                                      maxResults As Integer,
                                      summary As SearchSummary,
                                      emitItem As Func(Of SearchResultItem, Boolean),
                                      reportProgress As Action(Of Boolean),
                                      token As CancellationToken,
                                      columnRegistry As ColumnProviderRegistry)
        Dim tempId = Guid.NewGuid().ToString("N")
        Dim eventsPath = IO.Path.Combine(CommanderTemp.Base, "filedo_search_" & tempId & ".jsonl")
        Dim stopPath = IO.Path.Combine(CommanderTemp.Base, "filedo_search_" & tempId & ".stop")
        Dim args = BuildFindTextArguments(query, eventsPath, stopPath)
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
        Dim stopRequested = False
        Dim fileOffset As Long = 0
        Dim remainder = ""
        Dim resultTrunc = False

        Dim drainEvents = Sub()
                              If Not File.Exists(eventsPath) Then Return
                              Dim chunk As String = Nothing
                              Try
                                  Using fs As New FileStream(eventsPath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                                      If fs.Length <= fileOffset Then Return
                                      fs.Seek(fileOffset, SeekOrigin.Begin)
                                      Using sr As New StreamReader(fs, Encoding.UTF8, detectEncodingFromByteOrderMarks:=False, bufferSize:=8192, leaveOpen:=True)
                                          chunk = sr.ReadToEnd()
                                          fileOffset = fs.Position
                                      End Using
                                  End Using
                              Catch
                                  Return
                              End Try
                              If String.IsNullOrEmpty(chunk) Then Return
                              Dim combined = remainder & chunk
                              Dim lines = combined.Split({vbLf}, StringSplitOptions.None)
                              remainder = lines(lines.Length - 1)
                              For i = 0 To lines.Length - 2
                                  Dim line = lines(i).TrimEnd(vbCr(0))
                                  If line.Length = 0 Then Continue For
                                  Dim item As SearchResultItem = Nothing
                                  Dim scanned = summary.ScannedCount
                                  Dim unread = summary.UnreadableCount
                                  Dim isRes = False
                                  If ParseFindTextEventLine(line, item, scanned, unread, resultTrunc, isRes) Then
                                      If query.NameIsRegex AndAlso Not MatchesName(item.Name, query, nameRegex) Then Continue For
                                      If Not MatchesAttributes(item.Attributes, query) Then Continue For
                                      Dim colSummary = ""
                                      If Not MatchesColumnConditions(item, query, columnRegistry, token, colSummary) Then Continue For
                                      If Not emitItem(item) Then
                                          If Not stopRequested Then
                                              stopRequested = True
                                              WriteStopFile(stopPath)
                                          End If
                                      End If
                                  End If
                                  If scanned > summary.ScannedCount Then summary.ScannedCount = scanned
                                  If unread > summary.UnreadableCount Then summary.UnreadableCount = unread
                              Next
                              If resultTrunc Then summary.Truncated = True
                          End Sub

        Try
            proc = Process.Start(psi)
            If proc Is Nothing Then
                summary.ErrorKey = "search.err.failed"
                Return
            End If
            Dim stdoutTask = proc.StandardOutput.ReadToEndAsync()
            Dim stderrTask = proc.StandardError.ReadToEndAsync()

            While Not proc.HasExited
                drainEvents()
                reportProgress(False)
                If (token.IsCancellationRequested OrElse summary.Truncated) AndAlso Not stopRequested Then
                    stopRequested = True
                    WriteStopFile(stopPath)
                    If token.IsCancellationRequested Then summary.Stopped = True
                    If Not proc.WaitForExit(StopWaitMs) Then
                        Try
                            proc.Kill(entireProcessTree:=True)
                        Catch
                        End Try
                    End If
                    Exit While
                End If
                Thread.Sleep(50)
            End While

            Try
                proc.WaitForExit(StopWaitMs)
            Catch
            End Try
            drainEvents()
            Dim stdoutText = ""
            Try
                If stdoutTask.Wait(1000) Then stdoutText = stdoutTask.Result
            Catch
            End Try
            Try
                stderrTask.Wait(500)
            Catch
            End Try

            ' Merge final numbers/truncated flag from stdout JSON (EmitResultEvent omits data.truncated).
            If Not String.IsNullOrWhiteSpace(stdoutText) Then
                MergeJsonResultCounters(stdoutText, "scannedFiles", "unreadableCount", summary)
            End If
        Catch ex As Exception
            summary.ErrorKey = "search.err.failed"
            summary.ErrorDetail = ex.Message
        Finally
            Try
                proc?.Dispose()
            Catch
            End Try
            TryDeleteFile(eventsPath)
            TryDeleteFile(stopPath)
        End Try
    End Sub

    Private Shared Sub RunDuplicatesCli(fileDoExe As String,
                                        query As SearchQuery,
                                        maxResults As Integer,
                                        summary As SearchSummary,
                                        emitItem As Func(Of SearchResultItem, Boolean),
                                        reportProgress As Action(Of Boolean),
                                        token As CancellationToken,
                                        columnRegistry As ColumnProviderRegistry)
        Dim tempId = Guid.NewGuid().ToString("N")
        Dim eventsPath = IO.Path.Combine(CommanderTemp.Base, "filedo_dup_" & tempId & ".jsonl")
        Dim stopPath = IO.Path.Combine(CommanderTemp.Base, "filedo_dup_" & tempId & ".stop")
        Dim args = BuildDuplicatesArguments(query, eventsPath, stopPath)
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
        Dim stopRequested = False
        Try
            proc = Process.Start(psi)
            If proc Is Nothing Then
                summary.ErrorKey = "search.err.failed"
                Return
            End If
            Dim stdoutTask = proc.StandardOutput.ReadToEndAsync()
            Dim stderrTask = proc.StandardError.ReadToEndAsync()

            While Not proc.HasExited
                If token.IsCancellationRequested AndAlso Not stopRequested Then
                    stopRequested = True
                    summary.Stopped = True
                    WriteStopFile(stopPath)
                    If Not proc.WaitForExit(StopWaitMs) Then
                        Try
                            proc.Kill(entireProcessTree:=True)
                        Catch
                        End Try
                    End If
                    Exit While
                End If
                reportProgress(False)
                Thread.Sleep(60)
            End While

            Try
                proc.WaitForExit(StopWaitMs)
            Catch
            End Try
            Dim stdoutText = ""
            Try
                If stdoutTask.Wait(2000) Then stdoutText = stdoutTask.Result
            Catch
            End Try
            Try
                stderrTask.Wait(500)
            Catch
            End Try

            If Not token.IsCancellationRequested AndAlso Not String.IsNullOrWhiteSpace(stdoutText) Then
                Dim scanned As Long = 0
                Dim unread As Long = 0
                Dim trunc = False
                Dim items = ParseDuplicatesJson(stdoutText, query, scanned, unread, trunc)
                summary.ScannedCount = scanned
                summary.UnreadableCount = unread
                If trunc Then summary.Truncated = True
                For Each item In items
                    If token.IsCancellationRequested Then
                        summary.Stopped = True
                        Exit For
                    End If
                    If summary.MatchedCount >= maxResults Then
                        summary.Truncated = True
                        Exit For
                    End If
                    Dim colSummary = ""
                    If Not MatchesColumnConditions(item, query, columnRegistry, token, colSummary) Then Continue For
                    emitItem(item)
                Next
            End If
        Catch ex As Exception
            summary.ErrorKey = "search.err.failed"
            summary.ErrorDetail = ex.Message
        Finally
            Try
                proc?.Dispose()
            Catch
            End Try
            TryDeleteFile(eventsPath)
            TryDeleteFile(stopPath)
        End Try
    End Sub

    Private Shared Sub MergeJsonResultCounters(stdoutText As String, scannedKey As String, unreadKey As String, summary As SearchSummary)
        Dim line = ExtractLastJsonObject(stdoutText)
        If line Is Nothing Then Return
        Try
            Dim root = TryCast(JsonNode.Parse(line), JsonObject)
            If root Is Nothing Then Return
            Dim numbers = TryCast(root("numbers"), JsonObject)
            If numbers IsNot Nothing Then
                Dim s = ReadJsonLong(numbers, scannedKey)
                If s > summary.ScannedCount Then summary.ScannedCount = s
                Dim u = ReadJsonLong(numbers, unreadKey)
                If u > summary.UnreadableCount Then summary.UnreadableCount = u
            End If
            Dim data = TryCast(root("data"), JsonObject)
            If data IsNot Nothing AndAlso ReadJsonBool(data, "truncated") Then
                summary.Truncated = True
            End If
        Catch
        End Try
    End Sub

    Private Shared Function ExtractLastJsonObject(text As String) As String
        If String.IsNullOrWhiteSpace(text) Then Return Nothing
        Dim lines = text.Split({vbLf, vbCr}, StringSplitOptions.RemoveEmptyEntries)
        For i = lines.Length - 1 To 0 Step -1
            Dim t = lines(i).Trim()
            If t.StartsWith("{", StringComparison.Ordinal) AndAlso t.EndsWith("}", StringComparison.Ordinal) Then
                Return t
            End If
        Next
        Return Nothing
    End Function

    Private Shared Sub WriteStopFile(stopPath As String)
        Try
            File.WriteAllText(stopPath, "stop", Encoding.ASCII)
        Catch
        End Try
    End Sub

    Private Shared Sub TryDeleteFile(path As String)
        Try
            If Not String.IsNullOrEmpty(path) AndAlso File.Exists(path) Then File.Delete(path)
        Catch
        End Try
    End Sub

    Private Structure EntryStat
        Public IsDirectory As Boolean
        Public Size As Long
        Public Modified As DateTime
        Public Attributes As FileAttributes
    End Structure

    Private Shared Function StatEntry(fullPath As String) As EntryStat
        Dim attrs = File.GetAttributes(fullPath)
        If (attrs And FileAttributes.Directory) <> 0 Then
            Dim di As New DirectoryInfo(fullPath)
            Return New EntryStat() With {
                .IsDirectory = True,
                .Size = 0,
                .Modified = di.LastWriteTime,
                .Attributes = attrs
            }
        End If
        Dim fi As New FileInfo(fullPath)
        Return New EntryStat() With {
            .IsDirectory = False,
            .Size = fi.Length,
            .Modified = fi.LastWriteTime,
            .Attributes = attrs
        }
    End Function

    Private Shared Function TryStatFile(fullPath As String) As EntryStat
        Try
            Return StatEntry(fullPath)
        Catch
            Return New EntryStat() With {
                .IsDirectory = False,
                .Size = 0,
                .Modified = DateTime.MinValue,
                .Attributes = FileAttributes.Normal
            }
        End Try
    End Function

    Private Shared Function SafeFileName(fullPath As String) As String
        If String.IsNullOrEmpty(fullPath) Then Return ""
        Try
            Dim trimmed = fullPath.TrimEnd("\"c, "/"c)
            Dim name = IO.Path.GetFileName(trimmed)
            Return If(String.IsNullOrEmpty(name), trimmed, name)
        Catch
            Return fullPath
        End Try
    End Function

    Private Shared Function SafeParentFolder(fullPath As String) As String
        If String.IsNullOrEmpty(fullPath) Then Return ""
        Try
            Dim trimmed = fullPath.TrimEnd("\"c, "/"c)
            Dim parent = IO.Path.GetDirectoryName(trimmed)
            Return If(parent, "")
        Catch
            Return ""
        End Try
    End Function

    Private Shared Function SafeRelativePath(root As String, fullPath As String) As String
        Try
            Return IO.Path.GetRelativePath(root, fullPath).Replace("\"c, "/"c)
        Catch
            Return SafeFileName(fullPath)
        End Try
    End Function

    Private Shared Function ReadJsonString(obj As JsonObject, key As String) As String
        Dim node As JsonNode = Nothing
        If obj Is Nothing OrElse Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return ""
        Return TryGetNodeString(node)
    End Function

    Private Shared Function TryGetNodeString(node As JsonNode) As String
        If node Is Nothing Then Return ""
        Try
            Return If(node.GetValue(Of String)(), "")
        Catch
            Return ""
        End Try
    End Function

    Private Shared Function ReadJsonLong(obj As JsonObject, key As String) As Long
        Dim node As JsonNode = Nothing
        If obj Is Nothing OrElse Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return 0
        Try
            Return node.GetValue(Of Long)()
        Catch
            Try
                Return CLng(node.GetValue(Of Double)())
            Catch
                Return 0
            End Try
        End Try
    End Function

    Private Shared Function ReadJsonBool(obj As JsonObject, key As String) As Boolean
        Dim node As JsonNode = Nothing
        If obj Is Nothing OrElse Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return False
        Try
            Return node.GetValue(Of Boolean)()
        Catch
            Return False
        End Try
    End Function

End Class
