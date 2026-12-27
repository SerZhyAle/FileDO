Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Text.RegularExpressions

' Read-only Total Commander [CustomFields], [ViewModes], and panel sort migration helper (FILEDO-0690).
' Maps Total Commander tc.* fields and well-known WDX plugin fields onto Commander built-in (std.*,
' filedo.*, fact.*) and installed extension (addon.*) fields without loading TC binary DLLs or writing
' to any Total Commander file.
Public Module TcCustomColumns

    Friend Const MaxColumnViews As Integer = 32

    ' Built-in Total Commander tc.<field> names mapped to Commander field ids.
    ' Format or unit suffixes after the field name (e.g. tc.size.bytes, tc.writedate.yMD) are ignored.
    Private ReadOnly TcFields As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase) From {
        {"name", StandardColumnProvider.NameField},
        {"extension", StandardColumnProvider.ExtField},
        {"ext", StandardColumnProvider.ExtField},
        {"size", StandardColumnProvider.SizeField},
        {"writedate", StandardColumnProvider.ModifiedField},
        {"writetime", StandardColumnProvider.ModifiedField},
        {"writedatetime", StandardColumnProvider.ModifiedField},
        {"creationdate", "filedo.created"},
        {"creationtime", "filedo.created"},
        {"creationdatetime", "filedo.created"},
        {"accessdate", "filedo.accessed"},
        {"accesstime", "filedo.accessed"},
        {"accessdatetime", "filedo.accessed"},
        {"comment", "filedo.comment"},
        {"versionstring", "filedo.fileVersion"},
        {"versionnr", "filedo.fileVersion"}
    }

    Private ReadOnly PluginFieldMap As Dictionary(Of String, String) = BuildPluginFieldMap()

    Private ReadOnly FieldToken As New Regex("\[=([^\]]*)\]", RegexOptions.Compiled)
    Private ReadOnly ViewKeyCommand As New Regex("^cm_SrcCustomView(\d+)$", RegexOptions.IgnoreCase Or RegexOptions.Compiled)
    Private ReadOnly ViewModeOptionsKey As New Regex("^(\d+)_options$", RegexOptions.IgnoreCase Or RegexOptions.Compiled)

    Private Function BuildPluginFieldMap() As Dictionary(Of String, String)
        Dim m As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)

        ' Built-in filedo.* fact fields.
        m("dirsizecalc.size") = "filedo.folderSize"
        m("dirsizecalc.size (on demand)") = "filedo.folderSize"
        m("dirsizecalc.size (background)") = "filedo.folderSize"
        m("ntlinks.hlcnt") = "filedo.hardLinks"
        m("ntlinks.hardlinkcount") = "filedo.hardLinks"
        m("ntlinks.hard links") = "filedo.hardLinks"
        m("ntlinks.hardlink count") = "filedo.hardLinks"
        m("ntlinks.objtype") = "filedo.linkType"
        m("ntlinks.type") = "filedo.linkType"
        m("ntlinks.link type") = "filedo.linkType"
        m("ntlinks.linktype") = "filedo.linkType"
        m("ntlinks.rp_target") = "filedo.linkTarget"
        m("ntlinks.target") = "filedo.linkTarget"
        m("ntlinks.link target") = "filedo.linkTarget"
        m("ntlinks.linktarget") = "filedo.linkTarget"
        m("crc32tag.crc32") = "filedo.crc32"
        m("crc32tag.crc") = "filedo.crc32"
        m("crc32tag.crc-32") = "filedo.crc32"
        m("hash.crc32") = "filedo.crc32"
        m("hash.crc-32") = "filedo.crc32"
        m("checksum.crc32") = "filedo.crc32"
        m("checksum.crc-32") = "filedo.crc32"
        m("hash.sha256") = "filedo.sha256"
        m("hash.sha-256") = "filedo.sha256"
        m("checksum.sha256") = "filedo.sha256"
        m("checksum.sha-256") = "filedo.sha256"
        m("lnk.target") = "filedo.shortcutTarget"
        m("lnk.path") = "filedo.shortcutTarget"
        m("shortcut.target") = "filedo.shortcutTarget"
        m("shortcut.path") = "filedo.shortcutTarget"
        m("lnk.arguments") = "filedo.shortcutArgs"
        m("lnk.args") = "filedo.shortcutArgs"
        m("lnk.parameters") = "filedo.shortcutArgs"
        m("shortcut.arguments") = "filedo.shortcutArgs"
        m("shortcut.args") = "filedo.shortcutArgs"
        m("shortcut.parameters") = "filedo.shortcutArgs"
        m("encoding.encoding") = "filedo.encoding"
        m("encoding.codepage") = "filedo.encoding"
        m("textline.encoding") = "filedo.encoding"
        m("trid.encoding") = "filedo.encoding"
        m("encoding.lineending") = "filedo.lineEnding"
        m("encoding.line ending") = "filedo.lineEnding"
        m("encoding.eol") = "filedo.lineEnding"
        m("textline.lineending") = "filedo.lineEnding"
        m("textline.line ending") = "filedo.lineEnding"
        m("textline.eol") = "filedo.lineEnding"

        ' Built-in fact.* fields (M6 FactReader).
        m("exif.dateoriginal") = "fact.dateTaken"
        m("exif.datetimeoriginal") = "fact.dateTaken"
        m("exif.date") = "fact.dateTaken"
        m("exif.datetaken") = "fact.dateTaken"
        m("exif.date taken") = "fact.dateTaken"
        m("exif.digitizeddate") = "fact.dateTaken"
        For Each audioPlugin In {"id3", "audioinfo", "anytag", "taglib", "mediainfo", "mediainfowdx"}
            m(audioPlugin & ".artist") = "fact.artist"
            m(audioPlugin & ".title") = "fact.title"
            m(audioPlugin & ".album") = "fact.album"
            m(audioPlugin & ".year") = "fact.year"
            m(audioPlugin & ".track") = "fact.track"
            m(audioPlugin & ".tracknumber") = "fact.track"
            m(audioPlugin & ".genre") = "fact.genre"
        Next

        ' Extension addon.image.* fields.
        For Each imagePlugin In {"exif", "imgsize", "images"}
            m(imagePlugin & ".width") = "addon.image.width"
            m(imagePlugin & ".image width") = "addon.image.width"
            m(imagePlugin & ".imagewidth") = "addon.image.width"
            m(imagePlugin & ".height") = "addon.image.height"
            m(imagePlugin & ".image height") = "addon.image.height"
            m(imagePlugin & ".imageheight") = "addon.image.height"
            m(imagePlugin & ".dimensions") = "addon.image.dimensions"
            m(imagePlugin & ".resolution") = "addon.image.dimensions"
            m(imagePlugin & ".bpp") = "addon.image.bitDepth"
            m(imagePlugin & ".bitdepth") = "addon.image.bitDepth"
            m(imagePlugin & ".bit depth") = "addon.image.bitDepth"
            m(imagePlugin & ".bits per pixel") = "addon.image.bitDepth"
            m(imagePlugin & ".model") = "addon.image.camera"
            m(imagePlugin & ".camera") = "addon.image.camera"
            m(imagePlugin & ".camera model") = "addon.image.camera"
            m(imagePlugin & ".make") = "addon.image.camera"
            m(imagePlugin & ".iso") = "addon.image.iso"
            m(imagePlugin & ".isospeedratings") = "addon.image.iso"
            m(imagePlugin & ".exposuretime") = "addon.image.exposure"
            m(imagePlugin & ".exposure") = "addon.image.exposure"
            m(imagePlugin & ".exposure time") = "addon.image.exposure"
            m(imagePlugin & ".fnumber") = "addon.image.aperture"
            m(imagePlugin & ".aperture") = "addon.image.aperture"
            m(imagePlugin & ".focallength") = "addon.image.focalLength"
            m(imagePlugin & ".focal length") = "addon.image.focalLength"
            m(imagePlugin & ".orientation") = "addon.image.orientation"
        Next
        m("imgsize.size") = "addon.image.dimensions"
        m("images.size") = "addon.image.dimensions"

        ' Extension addon.video.* fields.
        For Each videoPlugin In {"mediainfo", "mediainfowdx"}
            m(videoPlugin & ".frame size") = "addon.video.resolution"
            m(videoPlugin & ".framesize") = "addon.video.resolution"
            m(videoPlugin & ".resolution") = "addon.video.resolution"
            m(videoPlugin & ".dimensions") = "addon.video.resolution"
            m(videoPlugin & ".width") = "addon.video.width"
            m(videoPlugin & ".video width") = "addon.video.width"
            m(videoPlugin & ".height") = "addon.video.height"
            m(videoPlugin & ".video height") = "addon.video.height"
            m(videoPlugin & ".duration") = "addon.video.duration"
            m(videoPlugin & ".length") = "addon.video.duration"
            m(videoPlugin & ".durationseconds") = "addon.video.durationSeconds"
            m(videoPlugin & ".duration (s)") = "addon.video.durationSeconds"
            m(videoPlugin & ".framerate") = "addon.video.fps"
            m(videoPlugin & ".frame rate") = "addon.video.fps"
            m(videoPlugin & ".fps") = "addon.video.fps"
            m(videoPlugin & ".codec") = "addon.video.codec"
            m(videoPlugin & ".video codec") = "addon.video.codec"
            m(videoPlugin & ".videocodec") = "addon.video.codec"
            m(videoPlugin & ".format") = "addon.video.codec"
        Next

        ' Extension addon.doc.* fields.
        For Each docPlugin In {"xpdfsearch", "pdf", "pdfinfo", "ebookinfo"}
            m(docPlugin & ".number of pages") = "addon.doc.pages"
            m(docPlugin & ".pages") = "addon.doc.pages"
            m(docPlugin & ".page count") = "addon.doc.pages"
            m(docPlugin & ".pagecount") = "addon.doc.pages"
            m(docPlugin & ".title") = "addon.doc.title"
            m(docPlugin & ".author") = "addon.doc.author"
            m(docPlugin & ".subject") = "addon.doc.subject"
        Next

        Return m
    End Function

    Friend Function DefaultColumnRegistry() As ColumnProviderRegistry
        Dim reg = ColumnProviderRegistry.CreateDefault()
        AddonColumnSync.SyncRegistry(reg)
        Return reg
    End Function

    ' Maps one item of a view's Contents line to a Commander built-in or installed extension field,
    ' or returns False with the localization key explaining why it was skipped.
    Friend Function MapColumn(item As String, colReg As ColumnProviderRegistry,
                              ByRef fieldId As String, ByRef reasonKey As String) As Boolean
        fieldId = Nothing
        reasonKey = Nothing
        Dim found = FieldToken.Matches(If(item, ""))
        If found.Count = 0 Then
            reasonKey = "tc.column.notField"
            Return False
        End If
        If found.Count > 1 OrElse FieldToken.Replace(item, "").Trim().Length > 0 Then
            reasonKey = "tc.column.combined"
            Return False
        End If
        Dim token = found(0).Groups(1).Value.Trim()
        Dim colon = token.IndexOf(":"c)
        If colon >= 0 Then token = token.Substring(0, colon)
        Dim parts = token.Split("."c)
        If parts.Length < 2 Then
            reasonKey = "tc.column.noEquivalent"
            Return False
        End If
        Dim plugin = parts(0).Trim()
        Dim field = parts(1).Trim()
        If plugin.Length = 0 OrElse field.Length = 0 Then
            reasonKey = "tc.column.noEquivalent"
            Return False
        End If

        ' Case 1: built-in Total Commander tc.* fields.
        If String.Equals(plugin, "tc", StringComparison.OrdinalIgnoreCase) Then
            Dim candidate As String = Nothing
            If TcFields.TryGetValue(field, candidate) AndAlso
               (colReg Is Nothing OrElse colReg.FindField(candidate) IsNot Nothing) Then
                fieldId = candidate
                Return True
            End If
            reasonKey = "tc.column.noEquivalent"
            Return False
        End If

        ' Case 2: direct Commander extension namespace [=<addon>.<addonId>.<fieldId>].
        If parts.Length >= 3 AndAlso String.Equals(plugin, "addon", StringComparison.OrdinalIgnoreCase) Then
            Dim extField = parts(2).Trim()
            If extField.Length > 0 Then
                Dim candidate = AddonColumnProvider.Prefix & field & "." & extField
                If colReg IsNot Nothing AndAlso colReg.FindField(candidate) IsNot Nothing Then
                    fieldId = candidate
                    Return True
                End If
            End If
            reasonKey = "tc.column.extensionNotInstalled"
            Return False
        End If

        ' Case 3: known WDX plugin field mapping (built-in or starter extension).
        Dim mapped As String = Nothing
        If PluginFieldMap.TryGetValue(plugin & "." & field, mapped) Then
            If mapped.StartsWith(AddonColumnProvider.Prefix, StringComparison.OrdinalIgnoreCase) Then
                If colReg IsNot Nothing AndAlso colReg.FindField(mapped) IsNot Nothing Then
                    fieldId = mapped
                    Return True
                End If
                reasonKey = "tc.column.extensionNotInstalled"
                Return False
            End If
            If colReg Is Nothing OrElse colReg.FindField(mapped) IsNot Nothing Then
                fieldId = mapped
                Return True
            End If
            reasonKey = "tc.column.noEquivalent"
            Return False
        End If

        ' Case 4: direct match against an installed extension field [=<addonId>.<fieldId>].
        Dim directAddonId = AddonColumnProvider.Prefix & plugin & "." & field
        If colReg IsNot Nothing AndAlso colReg.FindField(directAddonId) IsNot Nothing Then
            fieldId = directAddonId
            Return True
        End If

        reasonKey = "tc.column.plugin"
        Return False
    End Function

    ' Parses Total Commander's WidthsN line. Standard TC files prepend Name and Ext widths (itemCount + 2);
    ' itemCount + 1 (single leading Name width) and itemCount are also accepted. Negative widths encode
    ' right-aligned columns (-W -> width W, ColumnAlign.Right).
    Friend Function ParseWidths(raw As String, itemCount As Integer, ByRef aligns As ColumnAlign?()) As Double()
        Dim result = Enumerable.Repeat(Double.NaN, Math.Max(0, itemCount)).ToArray()
        aligns = New ColumnAlign?(Math.Max(0, itemCount) - 1) {}
        If itemCount <= 0 OrElse String.IsNullOrWhiteSpace(raw) Then Return result
        Dim parts = raw.Split(","c)
        Dim offset As Integer
        If parts.Length = itemCount + 2 Then
            offset = 2
        ElseIf parts.Length = itemCount + 1 Then
            offset = 1
        ElseIf parts.Length = itemCount Then
            offset = 0
        Else
            Return result
        End If
        For i = 0 To itemCount - 1
            Dim w As Integer
            If Integer.TryParse(parts(i + offset).Trim(), NumberStyles.Integer, CultureInfo.InvariantCulture, w) Then
                If w < 0 Then
                    Dim absW = -CLng(w)
                    If absW >= 8 AndAlso absW <= 4000 Then
                        result(i) = CDbl(absW)
                        aligns(i) = ColumnAlign.Right
                    End If
                ElseIf w >= 8 AndAlso w <= 4000 Then
                    result(i) = CDbl(w)
                    aligns(i) = Nothing
                End If
            End If
        Next
        Return result
    End Function

    ' Reads [CustomFields] views, optional sort settings from [ViewModes] and [left]/[right], and
    ' key assignments from Shortcuts (cm_SrcCustomViewN) with collision checks against live non-TC views.
    Friend Sub ReadColumnViews(customFieldsLines As List(Of KeyValuePair(Of String, String)),
                               viewModesLines As List(Of KeyValuePair(Of String, String)),
                               leftLines As List(Of KeyValuePair(Of String, String)),
                               rightLines As List(Of KeyValuePair(Of String, String)),
                               s As TcSettings,
                               Optional columnRegistry As ColumnProviderRegistry = Nothing,
                               Optional existingViews As ColumnViewStore = Nothing)
        If customFieldsLines Is Nothing OrElse customFieldsLines.Count = 0 Then Return
        Dim colReg = If(columnRegistry, DefaultColumnRegistry())
        Dim find = Function(k As String) customFieldsLines.LastOrDefault(Function(p) String.Equals(p.Key, k, StringComparison.OrdinalIgnoreCase)).Value
        Dim inv = CultureInfo.InvariantCulture
        Dim separator = New String() {"\n"}
        Dim titles = If(find("Titles"), "").Split("|"c)
        Dim sourceFieldByView As New Dictionary(Of Integer, Dictionary(Of Integer, String))()

        For n = 1 To MaxColumnViews
            Dim number = n.ToString(inv)
            Dim contents = find("Contents" & number)
            If contents Is Nothing Then Continue For
            Dim view As New TcColumnView() With {.Number = n}
            view.Title = If(n <= titles.Length AndAlso titles(n - 1).Trim().Length > 0, titles(n - 1).Trim(), "Total Commander " & number)
            Dim items = contents.Split(separator, StringSplitOptions.None)
            Dim headers = If(find("Headers" & number), "").Split(separator, StringSplitOptions.None)
            Dim aligns As ColumnAlign?() = Nothing
            Dim widths = ParseWidths(find("Widths" & number), items.Length, aligns)
            Dim colMap As New Dictionary(Of Integer, String)()
            sourceFieldByView(n) = colMap

            view.Columns.Add(New ColumnSpec(StandardColumnProvider.NameField, "col.name"))
            For i = 0 To items.Length - 1
                Dim item = items(i).Trim()
                If item.Length = 0 Then Continue For
                Dim fieldId As String = Nothing
                Dim reason As String = Nothing
                If Not MapColumn(item, colReg, fieldId, reason) Then
                    view.Skipped.Add(New TcSkippedColumn() With {.Source = item, .ReasonKey = reason})
                    Continue For
                End If
                ' Record original 0-based ContentsN index before duplicate compaction so ViewModes sort indices stay aligned.
                colMap(i) = fieldId
                Dim mapped = fieldId
                If view.Columns.Any(Function(c) String.Equals(c.FieldId, mapped, StringComparison.OrdinalIgnoreCase)) Then Continue For
                Dim header = If(i < headers.Length, headers(i).Trim(), "")
                Dim fieldDef = colReg?.FindField(mapped)
                Dim align = If(aligns(i).HasValue, aligns(i).Value, If(fieldDef IsNot Nothing, fieldDef.Align, ColumnAlign.Left))
                view.Columns.Add(New ColumnSpec(mapped, "", align, widths(i), header))
            Next
            s.ColumnViews.Add(view)
        Next

        ApplySortSettings(viewModesLines, leftLines, rightLines, s, sourceFieldByView)

        Dim baseViews As IReadOnlyList(Of ColumnViewDef)
        If existingViews IsNot Nothing Then
            baseViews = existingViews.Views.Where(Function(v) Not v.Id.StartsWith(TcColumnView.IdPrefix, StringComparison.OrdinalIgnoreCase)).ToList()
        Else
            baseViews = ColumnViewStore.DefaultViews()
        End If

        For Each row In s.Keys
            Dim m = ViewKeyCommand.Match(row.TcCommand)
            If Not m.Success OrElse row.Chord Is Nothing Then Continue For
            If row.Verdict > TcKeyVerdict.Held Then Continue For
            Dim canonical = KeyChord.Canonical(row.Chord)
            If canonical Is Nothing Then Continue For
            Dim number As Integer
            If Not Integer.TryParse(m.Groups(1).Value, NumberStyles.Integer, inv, number) Then Continue For
            Dim view = s.ColumnViews.FirstOrDefault(Function(v) v.Number = number)
            If view Is Nothing OrElse Not view.Taken OrElse view.Shortcut.Length > 0 OrElse view.RefusedChord.Length > 0 Then Continue For
            Dim owner = baseViews.Any(Function(d) String.Equals(KeyChord.Canonical(d.Shortcut), canonical, StringComparison.OrdinalIgnoreCase)) OrElse
                        s.ColumnViews.Any(Function(v) v IsNot view AndAlso String.Equals(v.Shortcut, canonical, StringComparison.OrdinalIgnoreCase))
            If owner Then
                view.RefusedChord = canonical
                view.RefusedKey = "tc.view.keyTaken"
            Else
                view.Shortcut = canonical
            End If
        Next
    End Sub

    Private Sub ApplySortSettings(viewModesLines As List(Of KeyValuePair(Of String, String)),
                                  leftLines As List(Of KeyValuePair(Of String, String)),
                                  rightLines As List(Of KeyValuePair(Of String, String)),
                                  s As TcSettings,
                                  sourceFieldByView As Dictionary(Of Integer, Dictionary(Of Integer, String)))
        Dim assigned As New HashSet(Of Integer)()
        Dim inv = CultureInfo.InvariantCulture

        ' 1. [ViewModes] entries sorted by numeric mode index ascending.
        If viewModesLines IsNot Nothing AndAlso viewModesLines.Count > 0 Then
            Dim modes As New SortedDictionary(Of Integer, String)()
            For Each p In TcReader.EffectiveLines(viewModesLines)
                Dim m = ViewModeOptionsKey.Match(p.Key)
                If Not m.Success Then Continue For
                Dim modeNum As Integer
                If Integer.TryParse(m.Groups(1).Value, NumberStyles.Integer, inv, modeNum) Then
                    modes(modeNum) = p.Value
                End If
            Next
            For Each pair In modes
                Dim opts = If(pair.Value, "").Split("|"c)
                If opts.Length < 2 Then Continue For
                Dim colView As Integer
                Dim sortOrder As Integer
                If Not Integer.TryParse(opts(0).Trim(), NumberStyles.Integer, inv, colView) Then Continue For
                If colView < 100 Then Continue For
                If Not Integer.TryParse(opts(1).Trim(), NumberStyles.Integer, inv, sortOrder) Then Continue For
                If sortOrder < 0 Then Continue For
                Dim viewNum = colView - 99
                If assigned.Contains(viewNum) Then Continue For
                Dim view = s.ColumnViews.FirstOrDefault(Function(v) v.Number = viewNum)
                If view Is Nothing OrElse Not view.Taken Then Continue For
                Dim desc = False
                If opts.Length >= 3 Then
                    Dim descNum As Integer
                    If Integer.TryParse(opts(2).Trim(), NumberStyles.Integer, inv, descNum) Then desc = (descNum = 1)
                End If
                ApplySortSpec(view, sortOrder, desc, sourceFieldByView)
                assigned.Add(viewNum)
            Next
        End If

        ' 2. Active panel fallback: [left] then [right].
        ApplyPanelSortFallback(leftLines, s, sourceFieldByView, assigned)
        ApplyPanelSortFallback(rightLines, s, sourceFieldByView, assigned)
    End Sub

    Private Sub ApplyPanelSortFallback(panelLines As List(Of KeyValuePair(Of String, String)),
                                       s As TcSettings,
                                       sourceFieldByView As Dictionary(Of Integer, Dictionary(Of Integer, String)),
                                       assigned As HashSet(Of Integer))
        If panelLines Is Nothing OrElse panelLines.Count = 0 Then Return
        Dim inv = CultureInfo.InvariantCulture
        Dim eff = TcReader.EffectiveLines(panelLines)
        Dim find = Function(k As String) eff.LastOrDefault(Function(p) String.Equals(p.Key, k, StringComparison.OrdinalIgnoreCase)).Value
        Dim vm As Integer
        If Not Integer.TryParse(If(find("viewmode"), "").Trim(), NumberStyles.Integer, inv, vm) OrElse vm < 100 Then Return
        Dim viewNum = vm - 99
        If assigned.Contains(viewNum) Then Return
        Dim view = s.ColumnViews.FirstOrDefault(Function(v) v.Number = viewNum)
        If view Is Nothing OrElse Not view.Taken Then Return
        Dim sortOrder As Integer
        Dim rawSort = find("sortorder")
        If Not Integer.TryParse(If(rawSort, "").Trim(), NumberStyles.Integer, inv, sortOrder) Then
            Dim rawCustomSort = find("customsortorder")
            If Not Integer.TryParse(If(rawCustomSort, "").Trim(), NumberStyles.Integer, inv, sortOrder) Then Return
        End If
        If sortOrder < 0 Then Return
        Dim neg As Integer
        Dim desc = Integer.TryParse(If(find("negative sortorder"), "").Trim(), NumberStyles.Integer, inv, neg) AndAlso neg = 1
        ApplySortSpec(view, sortOrder, desc, sourceFieldByView)
        assigned.Add(viewNum)
    End Sub

    Private Sub ApplySortSpec(view As TcColumnView, sortOrder As Integer, descending As Boolean,
                              sourceFieldByView As Dictionary(Of Integer, Dictionary(Of Integer, String)))
        Select Case sortOrder
            Case 0
                view.SortFieldId = StandardColumnProvider.NameField
                view.SortDescending = descending
                view.SortNotTakenKey = ""
            Case 1
                view.SortFieldId = StandardColumnProvider.ExtField
                view.SortDescending = descending
                view.SortNotTakenKey = ""
            Case 2
                view.SortFieldId = StandardColumnProvider.SizeField
                view.SortDescending = descending
                view.SortNotTakenKey = ""
            Case 3
                view.SortFieldId = StandardColumnProvider.ModifiedField
                view.SortDescending = descending
                view.SortNotTakenKey = ""
            Case Is >= 100
                Dim colIndex = sortOrder - 100
                Dim colMap As Dictionary(Of Integer, String) = Nothing
                Dim fieldId As String = Nothing
                If sourceFieldByView.TryGetValue(view.Number, colMap) AndAlso colMap.TryGetValue(colIndex, fieldId) AndAlso Not String.IsNullOrEmpty(fieldId) Then
                    view.SortFieldId = fieldId
                    view.SortDescending = descending
                    view.SortNotTakenKey = ""
                Else
                    view.SortFieldId = StandardColumnProvider.NameField
                    view.SortDescending = False
                    view.SortNotTakenKey = "tc.view.sortColumnSkipped"
                End If
            Case Else
                ' Unsorted (4) or unknown sort id falls back to Name ascending with an explicit preview note.
                view.SortFieldId = StandardColumnProvider.NameField
                view.SortDescending = False
                view.SortNotTakenKey = "tc.view.sortUnsupported"
        End Select
    End Sub

End Module
