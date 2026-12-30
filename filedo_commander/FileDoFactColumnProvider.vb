Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.Concurrent
Imports System.Globalization
Imports System.IO
Imports System.Threading

' Internal interface for async batch providers that share bounded per-fill state across chunks and workers.
Friend Interface IFillScopedBatchProvider
    Inherits IBatchColumnProvider
    Function CreateFillScope() As IDisposable
    Function ReadBatchScoped(scope As IDisposable, folder As String, items As IReadOnlyList(Of PanelItem),
                             fieldNames As IReadOnlyList(Of String), culture As CultureInfo,
                             options As LookOptions, ct As CancellationToken) As IReadOnlyDictionary(Of String, Dictionary(Of String, ColumnValue))
End Interface

' Built-in async batch column provider exposing all 15 FileDO fact columns (FILEDO-1531).
' Every field declares IsAsync=True so ColumnProviderRegistry.ResolveSync never performs disk/network I/O on the UI thread.
Public NotInheritable Class FileDoFactColumnProvider
    Implements IFillScopedBatchProvider

    Public Const Id As String = "filedo"

    Private Shared ReadOnly _fields As ColumnFieldDef() = {
        New ColumnFieldDef(Id, "folderSize", "col.folderSize", "Folder size", ColumnValueKind.Size, ColumnAlign.Right, 110, True),
        New ColumnFieldDef(Id, "crc32", "col.crc32", "CRC32", ColumnValueKind.Text, ColumnAlign.Left, 90, True),
        New ColumnFieldDef(Id, "sha256", "col.sha256", "SHA-256", ColumnValueKind.Text, ColumnAlign.Left, 140, True),
        New ColumnFieldDef(Id, "fileVersion", "col.fileVersion", "Version", ColumnValueKind.Text, ColumnAlign.Left, 100, True),
        New ColumnFieldDef(Id, "hardLinks", "col.hardLinks", "Hard links", ColumnValueKind.Number, ColumnAlign.Right, 80, True),
        New ColumnFieldDef(Id, "linkType", "col.linkType", "Link type", ColumnValueKind.Text, ColumnAlign.Left, 90, True),
        New ColumnFieldDef(Id, "linkTarget", "col.linkTarget", "Target", ColumnValueKind.Text, ColumnAlign.Left, 180, True),
        New ColumnFieldDef(Id, "shortcutTarget", "col.shortcutTarget", "Shortcut target", ColumnValueKind.Text, ColumnAlign.Left, 200, True),
        New ColumnFieldDef(Id, "shortcutArgs", "col.shortcutArgs", "Arguments", ColumnValueKind.Text, ColumnAlign.Left, 120, True),
        New ColumnFieldDef(Id, "encoding", "col.encoding", "Encoding", ColumnValueKind.Text, ColumnAlign.Left, 110, True),
        New ColumnFieldDef(Id, "lineEnding", "col.lineEnding", "Line end", ColumnValueKind.Text, ColumnAlign.Left, 75, True),
        New ColumnFieldDef(Id, "created", "col.created", "Created", ColumnValueKind.DateTime, ColumnAlign.Left, 130, True),
        New ColumnFieldDef(Id, "accessed", "col.accessed", "Accessed", ColumnValueKind.DateTime, ColumnAlign.Left, 130, True),
        New ColumnFieldDef(Id, "modified", "col.date", "Date", ColumnValueKind.DateTime, ColumnAlign.Left, 130, True),
        New ColumnFieldDef(Id, "comment", "col.comment", "Comment", ColumnValueKind.Text, ColumnAlign.Left, 240, True)
    }

    Private NotInheritable Class SingleFlightSlot(Of T)
        Private ReadOnly _gate As New Object()
        Private _hasValue As Boolean
        Private _value As T

        Public Function GetOrLoad(ct As CancellationToken, loader As Func(Of T)) As T
            ct.ThrowIfCancellationRequested()
            If Volatile.Read(_hasValue) Then Return _value
            SyncLock _gate
                ct.ThrowIfCancellationRequested()
                If _hasValue Then Return _value
                Dim loaded = loader()
                _value = loaded
                Volatile.Write(_hasValue, True)
                Return loaded
            End SyncLock
        End Function
    End Class

    Private NotInheritable Class FillScope
        Implements IDisposable

        Private Const MaxCachedParents As Integer = 2048
        Private ReadOnly _folderSizes As New ConcurrentDictionary(Of String, SingleFlightSlot(Of Dictionary(Of String, Long)))(StringComparer.OrdinalIgnoreCase)
        Private ReadOnly _descriptIons As New ConcurrentDictionary(Of String, SingleFlightSlot(Of DescriptIonTable))(StringComparer.OrdinalIgnoreCase)

        Private Shared Function NormalizeParentKey(parentDir As String) As String
            If String.IsNullOrWhiteSpace(parentDir) Then Return ""
            Dim trimmed = parentDir.Trim().TrimEnd("\"c, "/"c)
            If trimmed.Length = 2 AndAlso trimmed(1) = ":"c Then Return trimmed & "\"
            Return trimmed
        End Function

        Public Function GetOrQueryFolderSizes(parentDir As String, ct As CancellationToken,
                                              loader As Func(Of Dictionary(Of String, Long))) As Dictionary(Of String, Long)
            ct.ThrowIfCancellationRequested()
            Dim key = NormalizeParentKey(parentDir)
            If String.IsNullOrEmpty(key) Then Return Nothing
            Dim slot As SingleFlightSlot(Of Dictionary(Of String, Long)) = Nothing
            If Not _folderSizes.TryGetValue(key, slot) Then
                If _folderSizes.Count >= MaxCachedParents Then Return loader()
                slot = _folderSizes.GetOrAdd(key, Function(k) New SingleFlightSlot(Of Dictionary(Of String, Long))())
            End If
            Return slot.GetOrLoad(ct, loader)
        End Function

        Public Function GetOrLoadDescriptIon(parentDir As String, ct As CancellationToken,
                                             loader As Func(Of DescriptIonTable)) As DescriptIonTable
            ct.ThrowIfCancellationRequested()
            Dim key = NormalizeParentKey(parentDir)
            If String.IsNullOrEmpty(key) Then Return loader()
            Dim slot As SingleFlightSlot(Of DescriptIonTable) = Nothing
            If Not _descriptIons.TryGetValue(key, slot) Then
                If _descriptIons.Count >= MaxCachedParents Then Return loader()
                slot = _descriptIons.GetOrAdd(key, Function(k) New SingleFlightSlot(Of DescriptIonTable)())
            End If
            Return slot.GetOrLoad(ct, loader)
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            _folderSizes.Clear()
            _descriptIons.Clear()
        End Sub
    End Class

    Private ReadOnly _fileDoExeResolver As Func(Of String)
    Private ReadOnly _parentFolderSizesQuerier As Func(Of String, String, CancellationToken, Dictionary(Of String, Long))

    Public Sub New(Optional fileDoExeResolver As Func(Of String) = Nothing,
                   Optional parentFolderSizesQuerier As Func(Of String, String, CancellationToken, Dictionary(Of String, Long)) = Nothing)
        _fileDoExeResolver = If(fileDoExeResolver, AddressOf CommandLineRun.FindFileDoCli)
        _parentFolderSizesQuerier = If(parentFolderSizesQuerier, AddressOf FolderSizeFactReader.QueryParentFolderSizes)
    End Sub

    Public Function CreateFillScope() As IDisposable Implements IFillScopedBatchProvider.CreateFillScope
        Return New FillScope()
    End Function

    Public ReadOnly Property ProviderId As String Implements IColumnProvider.ProviderId
        Get
            Return Id
        End Get
    End Property

    Public ReadOnly Property IsAsync As Boolean Implements IColumnProvider.IsAsync
        Get
            Return True
        End Get
    End Property

    Public Function Fields() As IReadOnlyList(Of ColumnFieldDef) Implements IColumnProvider.Fields
        Return _fields
    End Function

    Public Function ReadValue(folder As String, item As PanelItem, fieldName As String,
                              culture As CultureInfo, options As LookOptions,
                              ct As CancellationToken) As ColumnValue Implements IColumnProvider.ReadValue
        If item Is Nothing OrElse String.IsNullOrWhiteSpace(fieldName) Then Return ColumnValue.EmptyValue()
        Dim batch = ReadBatch(folder, {item}, {fieldName}, culture, options, ct)
        Dim perField As Dictionary(Of String, ColumnValue) = Nothing
        If batch.TryGetValue(item.IdentityKey, perField) AndAlso perField IsNot Nothing Then
            Dim val As ColumnValue = Nothing
            If perField.TryGetValue(fieldName, val) Then Return val
        End If
        Return ColumnValue.EmptyValue()
    End Function

    Public Function ReadBatch(folder As String, items As IReadOnlyList(Of PanelItem),
                              fieldNames As IReadOnlyList(Of String), culture As CultureInfo,
                              options As LookOptions,
                              ct As CancellationToken) As IReadOnlyDictionary(Of String, Dictionary(Of String, ColumnValue)) Implements IBatchColumnProvider.ReadBatch
        Using scope As New FillScope()
            Return ReadBatchScopedCore(scope, folder, items, fieldNames, culture, options, ct)
        End Using
    End Function

    Public Function ReadBatchScoped(scope As IDisposable, folder As String, items As IReadOnlyList(Of PanelItem),
                                    fieldNames As IReadOnlyList(Of String), culture As CultureInfo,
                                    options As LookOptions,
                                    ct As CancellationToken) As IReadOnlyDictionary(Of String, Dictionary(Of String, ColumnValue)) Implements IFillScopedBatchProvider.ReadBatchScoped
        Dim fillScope = TryCast(scope, FillScope)
        If fillScope Is Nothing Then
            Using localScope As New FillScope()
                Return ReadBatchScopedCore(localScope, folder, items, fieldNames, culture, options, ct)
            End Using
        End If
        Return ReadBatchScopedCore(fillScope, folder, items, fieldNames, culture, options, ct)
    End Function

    Private Function ReadBatchScopedCore(fillScope As FillScope, folder As String, items As IReadOnlyList(Of PanelItem),
                                         fieldNames As IReadOnlyList(Of String), culture As CultureInfo,
                                         options As LookOptions,
                                         ct As CancellationToken) As IReadOnlyDictionary(Of String, Dictionary(Of String, ColumnValue))
        Dim results As New Dictionary(Of String, Dictionary(Of String, ColumnValue))(StringComparer.OrdinalIgnoreCase)
        If items Is Nothing OrElse items.Count = 0 OrElse fieldNames Is Nothing OrElse fieldNames.Count = 0 Then
            Return results
        End If

        Dim activeCulture = If(culture, CultureInfo.InvariantCulture)
        Dim opts = If(options, New LookOptions())
        Dim dateCulture = LookOptions.DateCulture(activeCulture, opts.ShortYear)
        Dim wanted As New HashSet(Of String)(fieldNames, StringComparer.OrdinalIgnoreCase)

        Dim needFolderSize = wanted.Contains("folderSize")
        Dim needCrc32 = wanted.Contains("crc32")
        Dim needSha256 = wanted.Contains("sha256")
        Dim needFileVersion = wanted.Contains("fileVersion")
        Dim needLinkInfo = wanted.Contains("hardLinks") OrElse wanted.Contains("linkType") OrElse wanted.Contains("linkTarget")
        Dim needShortcut = wanted.Contains("shortcutTarget") OrElse wanted.Contains("shortcutArgs")
        Dim needEncoding = wanted.Contains("encoding") OrElse wanted.Contains("lineEnding")
        Dim needDates = wanted.Contains("created") OrElse wanted.Contains("accessed") OrElse wanted.Contains("modified")
        Dim needComment = wanted.Contains("comment")

        For Each item In items
            ct.ThrowIfCancellationRequested()
            If item Is Nothing Then Continue For
            Dim row As New Dictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase)
            results(item.IdentityKey) = row

            If item.IsParent Then
                FillAll(row, wanted, ColumnValue.EmptyValue())
                Continue For
            End If
            If item.IsMissing Then
                FillAll(row, wanted, ColumnValue.InaccessibleValue())
                Continue For
            End If

            Dim fullPath = FactPathHelper.ResolveItemPath(folder, item)
            If String.IsNullOrEmpty(fullPath) Then
                FillAll(row, wanted, ColumnValue.UnsupportedValue())
                Continue For
            End If

            Dim parentDir = ""
            Dim leafName = ""
            Try
                parentDir = Path.GetDirectoryName(fullPath)
                leafName = Path.GetFileName(fullPath)
            Catch
            End Try
            If String.IsNullOrEmpty(parentDir) Then parentDir = If(folder, "")
            If String.IsNullOrEmpty(leafName) Then leafName = item.Name

            ' Group: folder size
            If needFolderSize Then
                If Not item.IsFolder Then
                    row("folderSize") = ColumnValue.EmptyValue()
                Else
                    Dim sizesMap As Dictionary(Of String, Long) = Nothing
                    If Not String.IsNullOrEmpty(parentDir) Then
                        sizesMap = fillScope.GetOrQueryFolderSizes(
                            parentDir, ct,
                            Function()
                                Dim exe = If(_fileDoExeResolver IsNot Nothing, _fileDoExeResolver.Invoke(), Nothing)
                                Return _parentFolderSizesQuerier.Invoke(exe, parentDir, ct)
                            End Function)
                    End If
                    Dim bytes As Long? = Nothing
                    Dim cachedBytes As Long = 0
                    If sizesMap IsNot Nothing AndAlso sizesMap.TryGetValue(leafName, cachedBytes) Then
                        bytes = cachedBytes
                    Else
                        bytes = FolderSizeFactReader.CountFolderBytesFallback(fullPath, ct)
                    End If
                    If bytes.HasValue Then
                        row("folderSize") = ColumnValue.FromSize(bytes.Value, LookOptions.SizeText(bytes.Value, opts.Sizes, activeCulture))
                    Else
                        row("folderSize") = ColumnValue.InaccessibleValue()
                    End If
                End If
            End If

            ' Group: checksums (single pass)
            If needCrc32 OrElse needSha256 Then
                If item.IsFolder Then
                    If needCrc32 Then row("crc32") = ColumnValue.EmptyValue()
                    If needSha256 Then row("sha256") = ColumnValue.EmptyValue()
                Else
                    Dim crcHex = ""
                    Dim shaHex = ""
                    Dim ok = FileChecksumReader.Compute(fullPath, needCrc32, needSha256, ct, crcHex, shaHex)
                    If needCrc32 Then row("crc32") = If(ok, ColumnValue.FromText(crcHex), ColumnValue.InaccessibleValue())
                    If needSha256 Then row("sha256") = If(ok, ColumnValue.FromText(shaHex), ColumnValue.InaccessibleValue())
                End If
            End If

            ' Group: file version
            If needFileVersion Then
                If item.IsFolder Then
                    row("fileVersion") = ColumnValue.EmptyValue()
                Else
                    Dim accessible = True
                    Dim ver = FileVersionFactReader.ReadVersion(fullPath, accessible)
                    If Not accessible Then
                        row("fileVersion") = ColumnValue.InaccessibleValue()
                    Else
                        row("fileVersion") = ColumnValue.FromText(ver)
                    End If
                End If
            End If

            ' Group: hard links / reparse target
            If needLinkInfo Then
                Dim linkInfo = FileLinkReader.Read(fullPath, item.IsFolder)
                If Not linkInfo.Accessible Then
                    If wanted.Contains("hardLinks") Then row("hardLinks") = ColumnValue.InaccessibleValue()
                    If wanted.Contains("linkType") Then row("linkType") = ColumnValue.InaccessibleValue()
                    If wanted.Contains("linkTarget") Then row("linkTarget") = ColumnValue.InaccessibleValue()
                Else
                    If wanted.Contains("hardLinks") Then
                        row("hardLinks") = If(item.IsFolder,
                                              ColumnValue.EmptyValue(),
                                              ColumnValue.FromNumber(linkInfo.HardLinkCount, linkInfo.HardLinkCount.ToString(activeCulture)))
                    End If
                    If wanted.Contains("linkType") Then row("linkType") = ColumnValue.FromText(linkInfo.LinkType)
                    If wanted.Contains("linkTarget") Then row("linkTarget") = ColumnValue.FromText(linkInfo.LinkTarget)
                End If
            End If

            ' Group: .lnk shortcut
            If needShortcut Then
                Dim isLnk = Not item.IsFolder AndAlso String.Equals(Path.GetExtension(fullPath), ".lnk", StringComparison.OrdinalIgnoreCase)
                If Not isLnk Then
                    If wanted.Contains("shortcutTarget") Then row("shortcutTarget") = ColumnValue.EmptyValue()
                    If wanted.Contains("shortcutArgs") Then row("shortcutArgs") = ColumnValue.EmptyValue()
                Else
                    Dim lnk = ShortcutFactReader.Read(fullPath)
                    If Not lnk.Accessible Then
                        If wanted.Contains("shortcutTarget") Then row("shortcutTarget") = ColumnValue.InaccessibleValue()
                        If wanted.Contains("shortcutArgs") Then row("shortcutArgs") = ColumnValue.InaccessibleValue()
                    Else
                        If wanted.Contains("shortcutTarget") Then row("shortcutTarget") = ColumnValue.FromText(lnk.Target)
                        If wanted.Contains("shortcutArgs") Then row("shortcutArgs") = ColumnValue.FromText(lnk.Arguments)
                    End If
                End If
            End If

            ' Group: text encoding and line endings
            If needEncoding Then
                If item.IsFolder Then
                    If wanted.Contains("encoding") Then row("encoding") = ColumnValue.EmptyValue()
                    If wanted.Contains("lineEnding") Then row("lineEnding") = ColumnValue.EmptyValue()
                Else
                    Dim enc = TextEncodingFactReader.Read(fullPath)
                    If Not enc.Accessible Then
                        If wanted.Contains("encoding") Then row("encoding") = ColumnValue.InaccessibleValue()
                        If wanted.Contains("lineEnding") Then row("lineEnding") = ColumnValue.InaccessibleValue()
                    Else
                        If wanted.Contains("encoding") Then row("encoding") = ColumnValue.FromText(enc.EncodingLabel)
                        If wanted.Contains("lineEnding") Then row("lineEnding") = ColumnValue.FromText(enc.LineEnding)
                    End If
                End If
            End If

            ' Group: created / accessed / modified timestamps
            If needDates Then
                Dim created As DateTime? = Nothing
                Dim accessed As DateTime? = Nothing
                Dim modified As DateTime? = Nothing
                If Not FileTimestampReader.TryRead(fullPath, created, accessed, modified) Then
                    If wanted.Contains("created") Then row("created") = ColumnValue.InaccessibleValue()
                    If wanted.Contains("accessed") Then row("accessed") = ColumnValue.InaccessibleValue()
                    If wanted.Contains("modified") Then row("modified") = ColumnValue.InaccessibleValue()
                Else
                    If wanted.Contains("created") Then row("created") = FormatDateValue(created, dateCulture)
                    If wanted.Contains("accessed") Then row("accessed") = FormatDateValue(accessed, dateCulture)
                    If wanted.Contains("modified") Then row("modified") = FormatDateValue(modified, dateCulture)
                End If
            End If

            ' Group: descript.ion comment
            If needComment Then
                Dim table = fillScope.GetOrLoadDescriptIon(parentDir, ct, Function() DescriptIonReader.LoadFolder(parentDir))
                If Not table.Accessible Then
                    row("comment") = ColumnValue.InaccessibleValue()
                Else
                    Dim comment = ""
                    If table.Entries IsNot Nothing AndAlso table.Entries.TryGetValue(leafName, comment) Then
                        row("comment") = ColumnValue.FromText(comment)
                    Else
                        row("comment") = ColumnValue.EmptyValue()
                    End If
                End If
            End If

            ' Any unknown requested field returns Unsupported.
            For Each f In wanted
                If Not row.ContainsKey(f) Then
                    row(f) = ColumnValue.UnsupportedValue()
                End If
            Next
        Next
        Return results
    End Function

    Private Shared Sub FillAll(row As Dictionary(Of String, ColumnValue), wanted As HashSet(Of String), val As ColumnValue)
        For Each f In wanted
            row(f) = val
        Next
    End Sub

    Private Shared Function FormatDateValue(dt As DateTime?, culture As CultureInfo) As ColumnValue
        If Not dt.HasValue Then Return ColumnValue.EmptyValue()
        Return ColumnValue.FromDate(dt.Value, dt.Value.ToString("g", culture))
    End Function

End Class
