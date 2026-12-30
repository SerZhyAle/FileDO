Option Strict On
Option Explicit On
Option Infer On

Imports FileDOCommander.FileDOCommander
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.RegularExpressions
Imports System.Threading

' FILEDO-0701: the multi-rename plan. Pure name computation, full-batch preflight and the ordering of
' the moves; nothing here changes a file. The run is one atomic FileDO chain, so one undo.
Public Enum RenameCase
    Keep = 0
    Lower = 1
    Upper = 2
    Words = 3
    Sentence = 4
End Enum

Public NotInheritable Class RenameOptions
    Public Property NameMask As String = "[N]"
    Public Property ExtMask As String = "[E]"
    Public Property Find As String = ""
    Public Property Replace As String = ""
    Public Property UseRegex As Boolean
    Public Property CaseMode As RenameCase = RenameCase.Keep
    Public Property CounterStart As Integer = 1
    Public Property CounterStep As Integer = 1
    Public Property CounterWidth As Integer = 1
End Class

Public NotInheritable Class RenameItem
    Public Property FullPath As String = ""
    Public Property IsFolder As Boolean
    Public Property Exists As Boolean
    Public Property Modified As DateTime
    Public Property Length As Long
    Public Property Attributes As FileAttributes = FileAttributes.Normal
    Public Property Facts As FactResult
    Public Property ProductName As String = ""
    Public Property ProductVersion As String = ""
    Public Property ColumnValues As New Dictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase)

    Public Function ToPanelItem() As PanelItem
        Dim name = Path.GetFileName(If(FullPath, ""))
        If String.IsNullOrEmpty(name) Then name = If(FullPath, "")
        Return New PanelItem(name, Length, Modified, IsFolder, Attributes) With {
            .FullPath = FullPath,
            .IsMissing = Not Exists
        }
    End Function

    ' The state of the item now; a preview keeps it and Start compares it with a second one.
    Public Shared Function Snapshot(path As String) As RenameItem
        Dim item As New RenameItem() With {.FullPath = path}
        Try
            If Directory.Exists(path) Then
                item.IsFolder = True
                item.Exists = True
                item.Modified = Directory.GetLastWriteTime(path)
                item.Attributes = File.GetAttributes(path)
            ElseIf File.Exists(path) Then
                Dim info As New FileInfo(path)
                item.Exists = True
                item.Modified = info.LastWriteTime
                item.Length = info.Length
                item.Attributes = info.Attributes
            End If
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            item.Exists = False
        End Try
        Return item
    End Function

    Public Function SameAs(other As RenameItem) As Boolean
        Return Exists AndAlso other.Exists AndAlso IsFolder = other.IsFolder AndAlso
               (IsFolder OrElse (Length = other.Length AndAlso Modified = other.Modified))
    End Function
End Class

Public NotInheritable Class RenameRow
    Public Property Item As RenameItem
    Public Property OldName As String = ""
    Public Property NewName As String = ""
    Public Property NewPath As String = ""
    ' ok, same, clash, invalid, missing, stale, nested
    Public Property Status As String = "same"
End Class

Public NotInheritable Class RenameDiskSnapshot
    Private ReadOnly _byFolder As Dictionary(Of String, HashSet(Of String))

    Friend Sub New(byFolder As Dictionary(Of String, HashSet(Of String)))
        _byFolder = byFolder
    End Sub

    Friend Function Exists(fullPath As String) As Boolean
        If String.IsNullOrEmpty(fullPath) Then Return False
        Dim dir = If(Path.GetDirectoryName(fullPath), "")
        Dim names As HashSet(Of String) = Nothing
        If dir.Length > 0 AndAlso _byFolder IsNot Nothing AndAlso _byFolder.TryGetValue(dir, names) Then
            Return names.Contains(Path.GetFileName(fullPath))
        End If
        Return File.Exists(fullPath) OrElse Directory.Exists(fullPath)
    End Function
End Class

Public NotInheritable Class MultiRename

    Private Sub New()
    End Sub

    Private Shared ReadOnly InvalidFileNameChars As Char() = Path.GetInvalidFileNameChars()

    Public Shared Function SnapshotDisk(items As IEnumerable(Of RenameItem)) As RenameDiskSnapshot
        Dim folders As New List(Of String)()
        If items IsNot Nothing Then
            For Each item In items
                If item Is Nothing OrElse String.IsNullOrEmpty(item.FullPath) Then Continue For
                Dim dir = ""
                Try
                    dir = If(Path.GetDirectoryName(item.FullPath), "")
                Catch
                    dir = ""
                End Try
                If dir.Length > 0 Then folders.Add(dir)
            Next
        End If
        Return SnapshotFolders(folders)
    End Function

    Private Shared Function SnapshotFolders(folders As IEnumerable(Of String)) As RenameDiskSnapshot
        Dim byFolder As New Dictionary(Of String, HashSet(Of String))(StringComparer.OrdinalIgnoreCase)
        If folders Is Nothing Then Return New RenameDiskSnapshot(byFolder)
        For Each raw In folders
            If String.IsNullOrEmpty(raw) OrElse byFolder.ContainsKey(raw) Then Continue For
            Dim names As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
            Try
                If Directory.Exists(raw) Then
                    For Each entry In Directory.EnumerateFileSystemEntries(raw)
                        Dim entryName = Path.GetFileName(entry)
                        If entryName.Length > 0 Then names.Add(entryName)
                    Next
                End If
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            End Try
            byFolder(raw) = names
        Next
        Return New RenameDiskSnapshot(byFolder)
    End Function

    Public Shared ReadOnly PresetIds As String() = {"music", "dateTaken", "underscores", "lower", "parent", "product"}

    Public Shared Function Preset(id As String) As RenameOptions
        Dim o As New RenameOptions()
        Select Case id
            Case "music" : o.NameMask = "[A] - [I]"
            Case "dateTaken" : o.NameMask = "[N] [T]"
            Case "underscores" : o.Find = "_" : o.Replace = " "
            Case "lower" : o.CaseMode = RenameCase.Lower
            Case "parent" : o.NameMask = "[P] [C]" : o.CounterWidth = 2
            Case "product" : o.NameMask = "[PN] [V]"
        End Select
        Return o
    End Function

    ' Reads what the masks may ask for; slow, so call it off the UI thread.
    Public Shared Function ReadItems(paths As IEnumerable(Of String)) As List(Of RenameItem)
        Dim list As New List(Of RenameItem)()
        For Each p In paths
            Dim item = RenameItem.Snapshot(p)
            If item.Exists AndAlso Not item.IsFolder Then
                item.Facts = FactReader.ReadSingle(p)
                Try
                    Dim info = FileVersionInfo.GetVersionInfo(p)
                    item.ProductName = If(info.ProductName, "").Trim()
                    item.ProductVersion = If(info.ProductVersion, "").Trim()
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                End Try
            End If
            list.Add(item)
        Next
        Return list
    End Function

    Private Shared ReadOnly Token As New Regex("\[(=[^\[\]]*|[A-Za-z]+)\]", RegexOptions.CultureInvariant)
    Private Shared ReadOnly ColumnSpecPattern As New Regex("^[A-Za-z0-9_.\-]+$", RegexOptions.CultureInvariant)

    Public Shared Function IsValidColumnSpec(spec As String) As Boolean
        If String.IsNullOrWhiteSpace(spec) Then Return False
        Dim trimmed = spec.Trim()
        If Not trimmed.Contains("."c) Then Return False
        If trimmed.StartsWith("."c) OrElse trimmed.EndsWith("."c) Then Return False
        If trimmed.Contains("..") Then Return False
        Return ColumnSpecPattern.IsMatch(trimmed)
    End Function

    Public Shared Function ExtractColumnFields(mask As String) As List(Of String)
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim result As New List(Of String)()
        If String.IsNullOrEmpty(mask) Then Return result
        For Each m As Match In Token.Matches(mask)
            Dim raw = m.Groups(1).Value
            If Not raw.StartsWith("=", StringComparison.Ordinal) Then Continue For
            Dim spec = raw.Substring(1).Trim()
            If IsValidColumnSpec(spec) AndAlso seen.Add(spec) Then
                result.Add(spec)
            End If
        Next
        Return result
    End Function

    Public Shared Function ExtractColumnFields(o As RenameOptions) As List(Of String)
        If o Is Nothing Then Return New List(Of String)()
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim result As New List(Of String)()
        For Each spec In ExtractColumnFields(o.NameMask).Concat(ExtractColumnFields(o.ExtMask))
            If seen.Add(spec) Then result.Add(spec)
        Next
        Return result
    End Function

    ' Resolves registered column values for multi-rename placeholders off the UI thread with timeout and soft errors.
    Public Shared Sub ResolveColumnValues(items As IList(Of RenameItem),
                                          fieldIds As IEnumerable(Of String),
                                          registry As ColumnProviderRegistry,
                                          Optional culture As CultureInfo = Nothing,
                                          Optional options As LookOptions = Nothing,
                                          Optional ct As CancellationToken = Nothing,
                                          Optional timeoutMs As Integer = ColumnValueResolver.DefaultTimeoutMs)
        If items Is Nothing OrElse items.Count = 0 OrElse fieldIds Is Nothing Then Return
        Dim needed = fieldIds.Where(Function(f) IsValidColumnSpec(f)).
                              Select(Function(f) f.Trim()).
                              Distinct(StringComparer.OrdinalIgnoreCase).ToList()
        If needed.Count = 0 Then Return

        Dim byFolder As New Dictionary(Of String, List(Of RenameItem))(StringComparer.OrdinalIgnoreCase)
        For Each item In items
            If item Is Nothing OrElse Not item.Exists Then Continue For
            If item.ColumnValues Is Nothing Then item.ColumnValues = New Dictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase)
            Dim missingAny = False
            For Each spec In needed
                If Not item.ColumnValues.ContainsKey(spec) Then
                    missingAny = True
                    Exit For
                End If
            Next
            If Not missingAny Then Continue For
            Dim folder = ""
            Try
                folder = If(Path.GetDirectoryName(item.FullPath), "")
            Catch
                folder = ""
            End Try
            Dim group As List(Of RenameItem) = Nothing
            If Not byFolder.TryGetValue(folder, group) Then
                group = New List(Of RenameItem)()
                byFolder(folder) = group
            End If
            group.Add(item)
        Next

        For Each pair In byFolder
            ct.ThrowIfCancellationRequested()
            Dim folder = pair.Key
            Dim group = pair.Value
            If registry Is Nothing Then
                For Each item In group
                    For Each spec In needed
                        If Not item.ColumnValues.ContainsKey(spec) Then item.ColumnValues(spec) = ColumnValue.UnsupportedValue()
                    Next
                Next
                Continue For
            End If
            Dim panelItems = group.Select(Function(it) it.ToPanelItem()).ToList()
            Dim resolvedMap As Dictionary(Of String, Dictionary(Of String, ColumnValue)) = Nothing
            Try
                resolvedMap = ColumnValueResolver.ReadBatchSafe(registry, needed, folder, panelItems, culture, options, ct, timeoutMs)
            Catch ex As OperationCanceledException
                Throw
            Catch
                resolvedMap = Nothing
            End Try
            For i = 0 To group.Count - 1
                Dim item = group(i)
                Dim key = panelItems(i).IdentityKey
                Dim perField As Dictionary(Of String, ColumnValue) = Nothing
                If resolvedMap IsNot Nothing Then resolvedMap.TryGetValue(key, perField)
                For Each spec In needed
                    Dim fieldDef = ColumnValueEvaluator.ResolveFieldDef(registry, spec)
                    Dim val As ColumnValue = Nothing
                    If perField IsNot Nothing Then
                        If Not perField.TryGetValue(spec, val) AndAlso fieldDef IsNot Nothing Then
                            perField.TryGetValue(fieldDef.Id, val)
                        End If
                    End If
                    If val Is Nothing Then val = ColumnValue.InaccessibleValue()
                    item.ColumnValues(spec) = val
                    If fieldDef IsNot Nothing Then item.ColumnValues(fieldDef.Id) = val
                Next
            Next
        Next
    End Sub

    Private Shared Function FailureRank(kind As String) As Integer
        Select Case kind
            Case "invalid" : Return 3
            Case "missing" : Return 2
            Case "pending" : Return 1
            Case Else : Return 0
        End Select
    End Function

    Private Shared Function IsAsciiLetter(c As Char) As Boolean
        Return (c >= "A"c AndAlso c <= "Z"c) OrElse (c >= "a"c AndAlso c <= "z"c)
    End Function

    Private Shared Function ResolveToken(rawToken As String, literal As String, item As RenameItem, stem As String,
                                         ext As String, counter As String, registry As ColumnProviderRegistry,
                                         inv As CultureInfo, setFail As Action(Of String)) As String
        If rawToken.StartsWith("=", StringComparison.Ordinal) Then
            Dim spec = rawToken.Substring(1).Trim()
            If Not IsValidColumnSpec(spec) Then
                setFail("invalid")
                Return literal
            End If
            Dim colVal As ColumnValue = Nothing
            Dim fieldDef = ColumnValueEvaluator.ResolveFieldDef(registry, spec)
            Dim canonicalId = If(fieldDef IsNot Nothing, fieldDef.Id, spec)
            If item.ColumnValues IsNot Nothing Then
                If Not item.ColumnValues.TryGetValue(spec, colVal) AndAlso
                   Not String.Equals(canonicalId, spec, StringComparison.OrdinalIgnoreCase) Then
                    item.ColumnValues.TryGetValue(canonicalId, colVal)
                End If
            End If
            If colVal Is Nothing AndAlso registry IsNot Nothing Then
                If fieldDef Is Nothing Then
                    colVal = ColumnValue.UnsupportedValue()
                ElseIf Not registry.IsAsyncField(fieldDef.Id) Then
                    Dim folder = If(Path.GetDirectoryName(item.FullPath), "")
                    colVal = registry.ResolveSync(fieldDef.Id, folder, item.ToPanelItem(), CultureInfo.CurrentCulture, New LookOptions())
                Else
                    colVal = ColumnValue.PendingValue()
                End If
            End If
            If colVal Is Nothing Then
                setFail(If(registry IsNot Nothing, "pending", "missing"))
                Return ""
            End If
            Select Case colVal.Outcome
                Case ColumnValueOutcome.Available
                    Dim safeVal = Safe(colVal.DisplayText)
                    If safeVal.Length = 0 Then setFail("missing")
                    Return safeVal
                Case ColumnValueOutcome.Pending
                    setFail("pending")
                    Return ""
                Case Else
                    setFail("missing")
                    Return ""
            End Select
        End If
        Dim value As String
        Select Case rawToken
            Case "N" : Return stem
            Case "E" : Return ext
            Case "C" : Return counter
            Case "Y" : Return item.Modified.ToString("yyyy", inv)
            Case "M" : Return item.Modified.ToString("MM", inv)
            Case "D" : Return item.Modified.ToString("dd", inv)
            Case "h" : Return item.Modified.ToString("HH", inv)
            Case "m" : Return item.Modified.ToString("mm", inv)
            Case "s" : Return item.Modified.ToString("ss", inv)
            Case "T"
                value = If(item.Facts?.DateTaken.HasValue, item.Facts.DateTaken.Value.ToString("yyyy-MM-dd", inv), "")
            Case "A" : value = Safe(item.Facts?.Music?.Artist)
            Case "I" : value = Safe(item.Facts?.Music?.Title)
            Case "P" : value = Path.GetFileName(If(Path.GetDirectoryName(item.FullPath), ""))
            Case "PN" : value = Safe(item.ProductName)
            Case "V" : value = Safe(item.ProductVersion)
            Case Else
                setFail("invalid")
                Return literal
        End Select
        If value.Length = 0 Then setFail("missing")
        Return value
    End Function

    ' Fills one mask; status is set when a token is unknown ("invalid"), unavailable ("missing"), or loading ("pending").
    Private Shared Function Fill(mask As String, item As RenameItem, stem As String, ext As String, counter As String,
                                 registry As ColumnProviderRegistry, ByRef status As String) As String
        If String.IsNullOrEmpty(mask) Then Return ""
        If String.Equals(mask, "[N]", StringComparison.Ordinal) Then Return stem
        If String.Equals(mask, "[E]", StringComparison.Ordinal) Then Return ext
        If mask.IndexOf("["c) < 0 Then Return mask
        Dim failed = ""
        Dim setFail = Sub(kind As String)
                          If FailureRank(kind) > FailureRank(failed) Then failed = kind
                      End Sub
        Dim inv = CultureInfo.InvariantCulture
        Dim sb As StringBuilder = Nothing
        Dim pos = 0
        Dim len = mask.Length
        While pos < len
            Dim open = mask.IndexOf("["c, pos)
            If open < 0 Then
                If sb Is Nothing Then Return mask
                sb.Append(mask, pos, len - pos)
                Exit While
            End If
            Dim close = mask.IndexOf("]"c, open + 1)
            If close < 0 Then
                If sb Is Nothing Then Return mask
                sb.Append(mask, pos, len - pos)
                Exit While
            End If
            Dim nextOpen = mask.IndexOf("["c, open + 1, close - open - 1)
            If nextOpen >= 0 Then
                If sb Is Nothing Then sb = New StringBuilder(len)
                sb.Append(mask, pos, nextOpen - pos)
                pos = nextOpen
                Continue While
            End If
            Dim rawLen = close - open - 1
            Dim isValid = False
            If rawLen >= 1 Then
                If mask(open + 1) = "="c Then
                    isValid = True
                Else
                    isValid = True
                    For k = open + 1 To close - 1
                        If Not IsAsciiLetter(mask(k)) Then
                            isValid = False
                            Exit For
                        End If
                    Next
                End If
            End If
            If Not isValid Then
                If sb Is Nothing Then sb = New StringBuilder(len)
                sb.Append(mask, pos, close - pos + 1)
                pos = close + 1
                Continue While
            End If
            If sb Is Nothing Then sb = New StringBuilder(len + 16)
            If open > pos Then sb.Append(mask, pos, open - pos)
            Dim rawToken = mask.Substring(open + 1, rawLen)
            sb.Append(ResolveToken(rawToken, mask.Substring(open, rawLen + 2), item, stem, ext, counter, registry, inv, setFail))
            pos = close + 1
        End While
        If failed.Length > 0 AndAlso FailureRank(failed) > FailureRank(status) Then status = failed
        Return If(sb IsNot Nothing, sb.ToString(), mask)
    End Function

    ' A tag is data, not a path: characters a name cannot hold become "-".
    Private Shared Function Safe(value As String) As String
        If String.IsNullOrWhiteSpace(value) Then Return ""
        Dim b As New StringBuilder(value.Trim())
        For Each c In InvalidFileNameChars
            b.Replace(c, "-"c)
        Next
        Return b.ToString()
    End Function

    Private Shared Function Cased(name As String, mode As RenameCase) As String
        Select Case mode
            Case RenameCase.Lower : Return name.ToLower(CultureInfo.CurrentCulture)
            Case RenameCase.Upper : Return name.ToUpper(CultureInfo.CurrentCulture)
            Case RenameCase.Words, RenameCase.Sentence
                Dim chars = name.ToLower(CultureInfo.CurrentCulture).ToCharArray()
                Dim start = True
                For i = 0 To chars.Length - 1
                    If Char.IsLetter(chars(i)) Then
                        If start Then chars(i) = Char.ToUpper(chars(i), CultureInfo.CurrentCulture)
                        start = False
                    ElseIf mode = RenameCase.Words AndAlso (Char.IsWhiteSpace(chars(i)) OrElse chars(i) = "_"c OrElse chars(i) = "-"c) Then
                        start = True
                    End If
                Next
                Return New String(chars)
        End Select
        Return name
    End Function

    Public Shared Function ValidName(name As String) As Boolean
        If String.IsNullOrWhiteSpace(name) OrElse name.Length > 255 Then Return False
        If name.IndexOfAny(InvalidFileNameChars) >= 0 Then Return False
        If name.EndsWith("."c) OrElse name.EndsWith(" "c) Then Return False
        Dim dot = name.IndexOf("."c)
        Dim device = If(dot >= 0, name.Substring(0, dot), name).TrimEnd()
        If device.Length = 3 Then
            Return Not (String.Equals(device, "CON", StringComparison.OrdinalIgnoreCase) OrElse
                        String.Equals(device, "PRN", StringComparison.OrdinalIgnoreCase) OrElse
                        String.Equals(device, "AUX", StringComparison.OrdinalIgnoreCase) OrElse
                        String.Equals(device, "NUL", StringComparison.OrdinalIgnoreCase))
        End If
        If device.Length = 4 Then
            Dim ch = device(3)
            If (device.StartsWith("COM", StringComparison.OrdinalIgnoreCase) OrElse
                device.StartsWith("LPT", StringComparison.OrdinalIgnoreCase)) AndAlso
               Char.IsDigit(ch) AndAlso ch <> "0"c Then
                Return False
            End If
        End If
        Return True
    End Function

    ' The name without its extension; a folder, and a name that is only an extension, have none.
    Public Shared Function StemOf(item As RenameItem) As String
        Dim name = Path.GetFileName(item.FullPath)
        If item.IsFolder Then Return name
        Dim stem = Path.GetFileNameWithoutExtension(name)
        Return If(stem.Length = 0, name, stem)
    End Function

    ' The preview. "correction" maps a computed name (without extension) to its CyrFlip correction.
    Public Shared Function Preview(items As IList(Of RenameItem), o As RenameOptions,
                                   Optional correction As IDictionary(Of String, String) = Nothing,
                                   Optional registry As ColumnProviderRegistry = Nothing,
                                   Optional diskSnapshot As RenameDiskSnapshot = Nothing) As List(Of RenameRow)
        Dim rows As New List(Of RenameRow)(items.Count)
        Dim width = Math.Max(1, Math.Min(o.CounterWidth, 12))
        Dim replaceText = If(o.Replace, "")
        Dim hasFind = Not String.IsNullOrEmpty(o.Find)
        Dim findRegex As Regex = Nothing
        Dim invalidRegex = False
        If hasFind AndAlso o.UseRegex Then
            Try
                findRegex = New Regex(o.Find, RegexOptions.CultureInvariant, TimeSpan.FromMilliseconds(200))
            Catch ex As ArgumentException
                invalidRegex = True
            End Try
        End If
        Dim inv = CultureInfo.InvariantCulture
        For i = 0 To items.Count - 1
            Dim item = items(i)
            Dim oldName = Path.GetFileName(item.FullPath)
            Dim stem As String
            If item.IsFolder Then
                stem = oldName
            Else
                Dim s = Path.GetFileNameWithoutExtension(oldName)
                stem = If(s.Length = 0, oldName, s)
            End If
            Dim ext = If(item.IsFolder OrElse stem.Length = oldName.Length, "", Path.GetExtension(oldName).TrimStart("."c))
            Dim counter = (CLng(o.CounterStart) + CLng(i) * o.CounterStep).ToString(inv).PadLeft(width, "0"c)
            Dim status = ""
            Dim name = Fill(o.NameMask, item, stem, ext, counter, registry, status)
            Dim newExt = If(item.IsFolder, "", Fill(o.ExtMask, item, stem, ext, counter, registry, status))
            If hasFind Then
                If o.UseRegex Then
                    If invalidRegex Then
                        status = "invalid"
                    Else
                        Try
                            name = findRegex.Replace(name, replaceText)
                        Catch ex As RegexMatchTimeoutException
                            status = "invalid"
                        End Try
                    End If
                Else
                    name = name.Replace(o.Find, replaceText, StringComparison.OrdinalIgnoreCase)
                End If
            End If
            Dim corrected As String = Nothing
            If correction IsNot Nothing AndAlso correction.TryGetValue(name, corrected) Then name = corrected
            Dim newName = Cased(If(newExt.Length > 0, name & "." & newExt, name), o.CaseMode)
            If status.Length = 0 AndAlso Not ValidName(newName) Then status = "invalid"
            If Not item.Exists Then status = "stale"
            If status.Length = 0 Then status = If(String.Equals(newName, oldName, StringComparison.Ordinal), "same", "ok")
            Dim folder = If(Path.GetDirectoryName(item.FullPath), "")
            rows.Add(New RenameRow() With {.Item = item, .OldName = oldName, .NewName = newName, .Status = status,
                     .NewPath = If(status = "ok" OrElse status = "same", Path.Combine(folder, newName), item.FullPath)})
        Next
        MarkClashes(rows, diskSnapshot)
        Return rows
    End Function

    Private Shared Sub MarkClashes(rows As List(Of RenameRow), Optional diskSnapshot As RenameDiskSnapshot = Nothing)
        Dim taken As New Dictionary(Of String, Integer)(rows.Count, StringComparer.OrdinalIgnoreCase)
        Dim leaving As New HashSet(Of String)(rows.Count, StringComparer.OrdinalIgnoreCase)
        Dim okRows As New List(Of RenameRow)(rows.Count)
        Dim folderPaths As HashSet(Of String) = Nothing
        For i = 0 To rows.Count - 1
            Dim r = rows(i)
            Dim n = 0
            taken.TryGetValue(r.NewPath, n)
            taken(r.NewPath) = n + 1
            If r.Status = "ok" Then
                leaving.Add(r.Item.FullPath)
                okRows.Add(r)
            End If
            If r.Item.IsFolder Then
                If folderPaths Is Nothing Then folderPaths = New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
                folderPaths.Add(r.Item.FullPath.TrimEnd("\"c))
            End If
        Next
        If okRows.Count > 0 Then
            Dim disk = diskSnapshot
            If disk Is Nothing Then
                Dim dirs As New List(Of String)()
                For i = 0 To okRows.Count - 1
                    Dim d = ""
                    Try
                        d = If(Path.GetDirectoryName(okRows(i).NewPath), "")
                    Catch
                        d = ""
                    End Try
                    If d.Length > 0 Then dirs.Add(d)
                Next
                disk = SnapshotFolders(dirs)
            End If
            For i = 0 To okRows.Count - 1
                Dim r = okRows(i)
                If taken(r.NewPath) > 1 OrElse (disk.Exists(r.NewPath) AndAlso Not leaving.Contains(r.NewPath)) Then
                    r.Status = "clash"
                End If
            Next
        End If
        ' Renaming a folder moves what is inside it, so both cannot be in one batch.
        If folderPaths IsNot Nothing Then
            Dim parentNested As New Dictionary(Of String, Boolean)(StringComparer.OrdinalIgnoreCase)
            For i = 0 To rows.Count - 1
                Dim r = rows(i)
                Dim p = r.Item.FullPath
                Dim lastSlash = p.LastIndexOf("\"c)
                If lastSlash < 0 Then Continue For
                Dim parent = p.Substring(0, lastSlash)
                Dim isNested = False
                If Not parentNested.TryGetValue(parent, isNested) Then
                    Dim cur = parent
                    While True
                        If folderPaths.Contains(cur) Then
                            isNested = True
                            Exit While
                        End If
                        Dim slash = cur.LastIndexOf("\"c)
                        If slash < 0 Then Exit While
                        cur = cur.Substring(0, slash)
                    End While
                    parentNested(parent) = isNested
                End If
                If isNested Then r.Status = "nested"
            Next
        End If
    End Sub

    Public Shared Function CanStart(rows As IList(Of RenameRow)) As Boolean
        Return rows.Any(Function(r) r.Status = "ok") AndAlso rows.All(Function(r) r.Status = "ok" OrElse r.Status = "same")
    End Function

    ' Right before Start: an item changed since the preview is "stale", a name taken since then "clash".
    Public Shared Function Recheck(rows As List(Of RenameRow)) As Boolean
        For Each r In rows
            If Not r.Item.SameAs(RenameItem.Snapshot(r.Item.FullPath)) Then r.Status = "stale"
        Next
        MarkClashes(rows, Nothing)
        Return CanStart(rows)
    End Function

    ' The moves in an order that never meets an occupied name. A cycle is opened by parking one item under
    ' a free temporary name beside it. Throws when no free temporary name is found.
    Public Shared Function Moves(rows As IList(Of RenameRow), Optional newToken As Func(Of String) = Nothing) As List(Of Tuple(Of String, String))
        Dim token = If(newToken, Function() Guid.NewGuid().ToString("N").Substring(0, 8))
        Dim okCount = 0
        For i = 0 To rows.Count - 1
            If rows(i).Status = "ok" Then okCount += 1
        Next
        Dim result As New List(Of Tuple(Of String, String))(okCount + 1)
        If okCount = 0 Then Return result

        Dim sources(okCount - 1) As String
        Dim dests(okCount - 1) As String
        Dim done(okCount - 1) As Boolean
        Dim queued(okCount - 1) As Boolean
        Dim srcCount As New Dictionary(Of String, Integer)(okCount, StringComparer.OrdinalIgnoreCase)
        Dim waiters As New Dictionary(Of String, List(Of Integer))(okCount, StringComparer.OrdinalIgnoreCase)

        Dim idx = 0
        For i = 0 To rows.Count - 1
            Dim r = rows(i)
            If r.Status <> "ok" Then Continue For
            Dim s = r.Item.FullPath
            Dim d = r.NewPath
            sources(idx) = s
            dests(idx) = d
            Dim c = 0
            srcCount.TryGetValue(s, c)
            srcCount(s) = c + 1
            If Not String.Equals(s, d, StringComparison.OrdinalIgnoreCase) Then
                Dim list As List(Of Integer) = Nothing
                If Not waiters.TryGetValue(d, list) Then
                    list = New List(Of Integer)(1)
                    waiters(d) = list
                End If
                list.Add(idx)
            End If
            idx += 1
        Next

        Dim currentWave As New List(Of Integer)()
        Dim nextWave As New List(Of Integer)()
        Dim freedSources As New List(Of String)()
        For i = 0 To okCount - 1
            If String.Equals(sources(i), dests(i), StringComparison.OrdinalIgnoreCase) OrElse Not srcCount.ContainsKey(dests(i)) Then
                queued(i) = True
                currentWave.Add(i)
            End If
        Next

        Dim remaining = okCount
        Dim firstAlive = 0
        While remaining > 0
            If currentWave.Count > 0 Then
                freedSources.Clear()
                nextWave.Clear()
                For k = 0 To currentWave.Count - 1
                    Dim i = currentWave(k)
                    If done(i) Then Continue For
                    Dim s = sources(i)
                    result.Add(Tuple.Create(s, dests(i)))
                    done(i) = True
                    remaining -= 1
                    Dim c = 0
                    If srcCount.TryGetValue(s, c) Then
                        If c <= 1 Then
                            srcCount.Remove(s)
                            freedSources.Add(s)
                        Else
                            srcCount(s) = c - 1
                        End If
                    End If
                Next
                For k = 0 To freedSources.Count - 1
                    Dim list As List(Of Integer) = Nothing
                    If waiters.TryGetValue(freedSources(k), list) Then
                        For j = 0 To list.Count - 1
                            Dim w = list(j)
                            If Not done(w) AndAlso Not queued(w) Then
                                queued(w) = True
                                nextWave.Add(w)
                            End If
                        Next
                    End If
                Next
                If nextWave.Count > 1 Then nextWave.Sort()
                Dim swap = currentWave
                currentWave = nextWave
                nextWave = swap
            Else
                While firstAlive < okCount AndAlso done(firstAlive)
                    firstAlive += 1
                End While
                Dim pick = firstAlive
                Dim pickList As List(Of Integer) = Nothing
                Dim hasAliveWaiter = False
                If waiters.TryGetValue(sources(pick), pickList) Then
                    For j = 0 To pickList.Count - 1
                        If Not done(pickList(j)) Then
                            hasAliveWaiter = True
                            Exit For
                        End If
                    Next
                End If
                If Not hasAliveWaiter Then
                    For j = firstAlive + 1 To okCount - 1
                        If done(j) Then Continue For
                        Dim candList As List(Of Integer) = Nothing
                        If waiters.TryGetValue(sources(j), candList) Then
                            For m = 0 To candList.Count - 1
                                If Not done(candList(m)) Then
                                    pick = j
                                    hasAliveWaiter = True
                                    Exit For
                                End If
                            Next
                            If hasAliveWaiter Then Exit For
                        End If
                    Next
                End If
                Dim oldSrc = sources(pick)
                Dim parked = ""
                Dim dir = If(Path.GetDirectoryName(oldSrc), "")
                For attempt = 1 To 20
                    Dim candidate = Path.Combine(dir, "rename-" & token() & ".tmp")
                    If Not File.Exists(candidate) AndAlso Not Directory.Exists(candidate) Then
                        parked = candidate
                        Exit For
                    End If
                Next
                If parked.Length = 0 Then Throw New IOException("no free temporary name beside " & oldSrc)
                result.Add(Tuple.Create(oldSrc, parked))
                sources(pick) = parked
                Dim oldCount = 0
                If srcCount.TryGetValue(oldSrc, oldCount) Then
                    If oldCount <= 1 Then
                        srcCount.Remove(oldSrc)
                        Dim wakeList As List(Of Integer) = Nothing
                        If waiters.TryGetValue(oldSrc, wakeList) Then
                            For j = 0 To wakeList.Count - 1
                                Dim w = wakeList(j)
                                If Not done(w) AndAlso Not queued(w) Then
                                    queued(w) = True
                                    currentWave.Add(w)
                                End If
                            Next
                        End If
                    Else
                        srcCount(oldSrc) = oldCount - 1
                    End If
                End If
                Dim parkedCount = 0
                srcCount.TryGetValue(parked, parkedCount)
                srcCount(parked) = parkedCount + 1
                If Not queued(pick) AndAlso (String.Equals(parked, dests(pick), StringComparison.OrdinalIgnoreCase) OrElse Not srcCount.ContainsKey(dests(pick))) Then
                    queued(pick) = True
                    currentWave.Add(pick)
                End If
                If currentWave.Count > 1 Then currentWave.Sort()
            End If
        End While
        Return result
    End Function

    ' One chain: stops at the first failure or a cancel and rolls back what it did.
    Public Shared Function Plan(rows As IList(Of RenameRow), folder As String) As RunPlan
        Dim result = RunPlanner.RenameBatch(Moves(rows), folder)
        result.StopOnError = True
        result.Atomic = True
        Dim changed = rows.Where(Function(r) r.Status = "ok").ToList()
        result.Sources.Clear()
        result.Sources.AddRange(changed.Select(Function(r) r.Item.FullPath))
        result.Destination = If(changed.Count = 1, changed(0).NewPath, If(folder, ""))
        Return result
    End Function

End Class
