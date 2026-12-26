Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.IO.Compression
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Text.RegularExpressions
Imports System.Xml
Imports System.Xml.Linq

' Parsed document page count, title, author, and subject (FILEDO-1534).
Public NotInheritable Class DocumentFacts
    Public Property Pages As Integer?
    Public Property Title As String
    Public Property Author As String
    Public Property Subject As String
End Class

' Pure managed read-only parser for starter document column add-on (FILEDO-1534).
' Supports PDF, OOXML (DOCX/XLSX/PPTX), OpenDocument (ODT/ODS/ODP), EPUB, and FB2.
' Uses DTD-disabled XML readers and bounded reads so malformed or hostile files cannot hang or crash.
Public Module StarterDocumentFacts

    Private Const PdfWindowBytes As Integer = 2 * 1024 * 1024
    Private Const MaxXmlBytes As Long = 8 * 1024 * 1024

    Private ReadOnly PdfPagesBlockPattern As New Regex("/Type\s*/Pages\b", RegexOptions.Compiled)
    Private ReadOnly PdfCountPattern As New Regex("/Count\s+(\d+)", RegexOptions.Compiled)
    Private ReadOnly PdfPageLeafPattern As New Regex("/Type\s*/Page\b(?!s)", RegexOptions.Compiled)
    Private ReadOnly PdfXmpPattern As New Regex("<x:xmpmeta\b.*?</x:xmpmeta>", RegexOptions.Compiled Or RegexOptions.Singleline Or RegexOptions.IgnoreCase)

    Public Function Read(filePath As String) As DocumentFacts
        If String.IsNullOrWhiteSpace(filePath) Then Return Nothing
        Dim ext As String
        Try
            ext = Path.GetExtension(filePath).ToLowerInvariant()
        Catch
            Return Nothing
        End Try
        Try
            Select Case ext
                Case ".pdf"
                    Return ReadPdf(filePath)
                Case ".docx", ".xlsx", ".pptx"
                    Return ReadOoxml(filePath, ext)
                Case ".odt", ".ods", ".odp"
                    Return ReadOpenDocument(filePath)
                Case ".epub"
                    Return ReadEpub(filePath)
                Case ".fb2"
                    Return ReadFb2(filePath)
                Case Else
                    Return Nothing
            End Select
        Catch
            Return Nothing
        End Try
    End Function

    Public Function ToJsonRow(facts As DocumentFacts) As JsonObject
        Dim row As New JsonObject()
        If facts Is Nothing Then Return row
        If facts.Pages.HasValue AndAlso facts.Pages.Value > 0 Then row("pages") = facts.Pages.Value
        If Not String.IsNullOrEmpty(facts.Title) Then row("title") = facts.Title
        If Not String.IsNullOrEmpty(facts.Author) Then row("author") = facts.Author
        If Not String.IsNullOrEmpty(facts.Subject) Then row("subject") = facts.Subject
        Return row
    End Function

    ' ---------------- Safe XML loading ----------------

    Private Function LoadSafeXml(stream As Stream) As XDocument
        Dim settings As New XmlReaderSettings() With {
            .DtdProcessing = DtdProcessing.Prohibit,
            .XmlResolver = Nothing,
            .MaxCharactersFromEntities = 1024,
            .MaxCharactersInDocument = 4 * 1024 * 1024,
            .IgnoreComments = True
        }
        Using reader = XmlReader.Create(stream, settings)
            Return XDocument.Load(reader)
        End Using
    End Function

    Private Function LoadSafeXmlString(xmlText As String) As XDocument
        If String.IsNullOrWhiteSpace(xmlText) Then Return Nothing
        Try
            Using sr As New StringReader(xmlText)
                Dim settings As New XmlReaderSettings() With {
                    .DtdProcessing = DtdProcessing.Prohibit,
                    .XmlResolver = Nothing,
                    .MaxCharactersFromEntities = 1024,
                    .MaxCharactersInDocument = 2 * 1024 * 1024
                }
                Using reader = XmlReader.Create(sr, settings)
                    Return XDocument.Load(reader)
                End Using
            End Using
        Catch
            Return Nothing
        End Try
    End Function

    Private Function LoadZipXml(zip As ZipArchive, entryPath As String) As XDocument
        Dim norm = entryPath.Replace("\"c, "/"c).TrimStart("/"c)
        Dim entry = zip.Entries.FirstOrDefault(Function(e) String.Equals(e.FullName.Replace("\"c, "/"c), norm, StringComparison.OrdinalIgnoreCase))
        If entry Is Nothing OrElse entry.Length > MaxXmlBytes Then Return Nothing
        Try
            Using s = entry.Open()
                Return LoadSafeXml(s)
            End Using
        Catch
            Return Nothing
        End Try
    End Function

    Private Function Clean(value As String) As String
        If String.IsNullOrWhiteSpace(value) Then Return Nothing
        Dim trimmed = value.Trim()
        Return If(trimmed.Length = 0, Nothing, trimmed)
    End Function

    ' ---------------- PDF ----------------

    Private Function ReadPdf(filePath As String) As DocumentFacts
        Dim text As String
        Using fs As New FileStream(filePath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
            If fs.Length < 8 Then Return Nothing
            Dim sig(4) As Byte
            If ReadExact(fs, sig, 0, 5) < 5 OrElse Encoding.ASCII.GetString(sig) <> "%PDF-" Then Return Nothing
            fs.Position = 0
            If fs.Length <= CLng(PdfWindowBytes) * 2L Then
                Dim buf(CInt(fs.Length - 1)) As Byte
                Dim got = ReadExact(fs, buf, 0, buf.Length)
                text = Encoding.Latin1.GetString(buf, 0, got)
            Else
                Dim head(PdfWindowBytes - 1) As Byte
                Dim gotHead = ReadExact(fs, head, 0, head.Length)
                fs.Position = fs.Length - PdfWindowBytes
                Dim tail(PdfWindowBytes - 1) As Byte
                Dim gotTail = ReadExact(fs, tail, 0, tail.Length)
                text = Encoding.Latin1.GetString(head, 0, gotHead) & vbLf & Encoding.Latin1.GetString(tail, 0, gotTail)
            End If
        End Using

        Dim facts As New DocumentFacts()

        ' Page count from /Type /Pages dictionaries (take maximum /Count, which is the root Pages node).
        Dim maxCount = 0
        For Each m As Match In PdfPagesBlockPattern.Matches(text)
            Dim winStart = Math.Max(0, m.Index - 256)
            Dim winEnd = Math.Min(text.Length, m.Index + m.Length + 256)
            Dim dictStart = text.LastIndexOf("<<", m.Index, m.Index - winStart, StringComparison.Ordinal)
            Dim dictEnd = text.IndexOf(">>", m.Index, winEnd - m.Index, StringComparison.Ordinal)
            Dim sliceStart = If(dictStart >= 0, dictStart, winStart)
            Dim sliceEnd = If(dictEnd >= 0, dictEnd + 2, winEnd)
            Dim slice = text.Substring(sliceStart, sliceEnd - sliceStart)
            For Each cm As Match In PdfCountPattern.Matches(slice)
                Dim c As Integer
                If Integer.TryParse(cm.Groups(1).Value, NumberStyles.Integer, CultureInfo.InvariantCulture, c) AndAlso c > maxCount Then
                    maxCount = c
                End If
            Next
        Next
        If maxCount > 0 Then
            facts.Pages = maxCount
        Else
            Dim leafCount = PdfPageLeafPattern.Matches(text).Count
            If leafCount > 0 Then facts.Pages = leafCount
        End If

        ' Info dictionary fields.
        facts.Title = ReadPdfInfoField(text, "/Title")
        facts.Author = ReadPdfInfoField(text, "/Author")
        facts.Subject = ReadPdfInfoField(text, "/Subject")

        ' XMP fallback for any missing metadata fields.
        If String.IsNullOrEmpty(facts.Title) OrElse String.IsNullOrEmpty(facts.Author) OrElse String.IsNullOrEmpty(facts.Subject) Then
            Dim xmpMatch = PdfXmpPattern.Match(text)
            If xmpMatch.Success Then
                Dim doc = LoadSafeXmlString(xmpMatch.Value)
                If doc IsNot Nothing Then
                    If String.IsNullOrEmpty(facts.Title) Then facts.Title = FirstDcValue(doc, "title")
                    If String.IsNullOrEmpty(facts.Author) Then facts.Author = JoinDcValues(doc, "creator")
                    If String.IsNullOrEmpty(facts.Subject) Then
                        facts.Subject = FirstDcValue(doc, "description")
                        If String.IsNullOrEmpty(facts.Subject) Then facts.Subject = JoinDcValues(doc, "subject")
                    End If
                End If
            End If
        End If

        Return If(HasAnyFact(facts), facts, Nothing)
    End Function

    Private Function ReadPdfInfoField(text As String, key As String) As String
        Dim searchPos = 0
        While searchPos < text.Length
            Dim idx = text.IndexOf(key, searchPos, StringComparison.Ordinal)
            If idx < 0 Then Return Nothing
            Dim after = idx + key.Length
            If after >= text.Length Then Return Nothing
            Dim nextCh = text(after)
            If Not (nextCh = " "c OrElse nextCh = vbTab OrElse nextCh = vbCr OrElse nextCh = vbLf OrElse nextCh = "("c OrElse nextCh = "<"c) Then
                searchPos = after
                Continue While
            End If
            While after < text.Length AndAlso (text(after) = " "c OrElse text(after) = vbTab OrElse text(after) = vbCr OrElse text(after) = vbLf)
                after += 1
            End While
            If after >= text.Length Then Return Nothing
            If text(after) = "("c Then
                Dim parsed = DecodePdfLiteralString(text, after)
                If Not String.IsNullOrEmpty(parsed) Then Return parsed
            ElseIf text(after) = "<"c Then
                Dim parsed = DecodePdfHexString(text, after)
                If Not String.IsNullOrEmpty(parsed) Then Return parsed
            End If
            searchPos = after + 1
        End While
        Return Nothing
    End Function

    Private Function DecodePdfLiteralString(text As String, startIdx As Integer) As String
        Dim i = startIdx + 1
        Dim depth = 1
        Dim bytes As New List(Of Byte)()
        While i < text.Length AndAlso depth > 0 AndAlso bytes.Count < 4096
            Dim ch = text(i)
            If ch = "\"c AndAlso i + 1 < text.Length Then
                i += 1
                Dim esc = text(i)
                Select Case esc
                    Case "n"c : bytes.Add(10)
                    Case "r"c : bytes.Add(13)
                    Case "t"c : bytes.Add(9)
                    Case "b"c : bytes.Add(8)
                    Case "f"c : bytes.Add(12)
                    Case "("c, ")"c, "\"c : bytes.Add(CByte(AscW(esc)))
                    Case CChar(vbCr), CChar(vbLf)
                        If esc = CChar(vbCr) AndAlso i + 1 < text.Length AndAlso text(i + 1) = CChar(vbLf) Then i += 1
                    Case Else
                        If esc >= "0"c AndAlso esc <= "7"c Then
                            Dim oct = AscW(esc) - AscW("0"c)
                            Dim count = 1
                            While count < 3 AndAlso i + 1 < text.Length AndAlso text(i + 1) >= "0"c AndAlso text(i + 1) <= "7"c
                                i += 1
                                oct = (oct << 3) + (AscW(text(i)) - AscW("0"c))
                                count += 1
                            End While
                            bytes.Add(CByte(oct And &HFF))
                        Else
                            bytes.Add(CByte(AscW(esc) And &HFF))
                        End If
                End Select
            ElseIf ch = "("c Then
                depth += 1
                bytes.Add(CByte(AscW(ch)))
            ElseIf ch = ")"c Then
                depth -= 1
                If depth > 0 Then bytes.Add(CByte(AscW(ch)))
            Else
                bytes.Add(CByte(AscW(ch) And &HFF))
            End If
            i += 1
        End While
        Return DecodePdfStringBytes(bytes.ToArray())
    End Function

    Private Function DecodePdfHexString(text As String, startIdx As Integer) As String
        Dim endIdx = text.IndexOf(">"c, startIdx + 1)
        If endIdx < 0 OrElse endIdx - startIdx > 8192 Then Return Nothing
        Dim hexBuilder As New StringBuilder()
        For i = startIdx + 1 To endIdx - 1
            Dim ch = text(i)
            If Not Char.IsWhiteSpace(ch) Then hexBuilder.Append(ch)
        Next
        If hexBuilder.Length = 0 Then Return Nothing
        If hexBuilder.Length Mod 2 = 1 Then hexBuilder.Append("0"c)
        Dim raw(hexBuilder.Length \ 2 - 1) As Byte
        For i = 0 To raw.Length - 1
            Dim b As Byte
            If Not Byte.TryParse(hexBuilder.ToString(i * 2, 2), NumberStyles.HexNumber, CultureInfo.InvariantCulture, b) Then
                Return Nothing
            End If
            raw(i) = b
        Next
        Return DecodePdfStringBytes(raw)
    End Function

    Private Function DecodePdfStringBytes(raw As Byte()) As String
        If raw Is Nothing OrElse raw.Length = 0 Then Return Nothing
        Dim s As String
        If raw.Length >= 2 AndAlso raw(0) = &HFE AndAlso raw(1) = &HFF Then
            s = Encoding.BigEndianUnicode.GetString(raw, 2, raw.Length - 2)
        ElseIf raw.Length >= 3 AndAlso raw(0) = &HEF AndAlso raw(1) = &HBB AndAlso raw(2) = &HBF Then
            s = Encoding.UTF8.GetString(raw, 3, raw.Length - 3)
        Else
            s = Encoding.Latin1.GetString(raw)
        End If
        Return Clean(s)
    End Function

    ' ---------------- OOXML (DOCX / XLSX / PPTX) ----------------

    Private Function ReadOoxml(filePath As String, ext As String) As DocumentFacts
        Dim facts As New DocumentFacts()
        Using fs As New FileStream(filePath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
            Using zip As New ZipArchive(fs, ZipArchiveMode.Read, leaveOpen:=False)
                Dim core = LoadZipXml(zip, "docProps/core.xml")
                If core IsNot Nothing Then
                    facts.Title = FirstElementValue(core, "title")
                    facts.Author = FirstElementValue(core, "creator")
                    facts.Subject = FirstElementValue(core, "subject")
                End If
                Dim app = LoadZipXml(zip, "docProps/app.xml")
                If app IsNot Nothing Then
                    Dim p = FirstIntElement(app, "Pages")
                    If Not p.HasValue Then p = FirstIntElement(app, "Slides")
                    If p.HasValue AndAlso p.Value > 0 Then facts.Pages = p.Value
                End If
                If Not facts.Pages.HasValue AndAlso ext = ".xlsx" Then
                    Dim wb = LoadZipXml(zip, "xl/workbook.xml")
                    If wb IsNot Nothing Then
                        Dim sheets = wb.Descendants().Count(Function(e) String.Equals(e.Name.LocalName, "sheet", StringComparison.OrdinalIgnoreCase))
                        If sheets > 0 Then facts.Pages = sheets
                    End If
                End If
            End Using
        End Using
        Return If(HasAnyFact(facts), facts, Nothing)
    End Function

    ' ---------------- OpenDocument (ODT / ODS / ODP) ----------------

    Private Function ReadOpenDocument(filePath As String) As DocumentFacts
        Dim facts As New DocumentFacts()
        Using fs As New FileStream(filePath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
            Using zip As New ZipArchive(fs, ZipArchiveMode.Read, leaveOpen:=False)
                Dim meta = LoadZipXml(zip, "meta.xml")
                If meta IsNot Nothing Then
                    facts.Title = FirstElementValue(meta, "title")
                    facts.Author = FirstElementValue(meta, "creator")
                    If String.IsNullOrEmpty(facts.Author) Then facts.Author = FirstElementValue(meta, "initial-creator")
                    facts.Subject = FirstElementValue(meta, "subject")
                    Dim stat = meta.Descendants().FirstOrDefault(Function(e) String.Equals(e.Name.LocalName, "document-statistic", StringComparison.OrdinalIgnoreCase))
                    If stat IsNot Nothing Then
                        Dim pc = AttrInt(stat, "page-count")
                        If pc.HasValue AndAlso pc.Value > 0 Then facts.Pages = pc.Value
                    End If
                End If
            End Using
        End Using
        Return If(HasAnyFact(facts), facts, Nothing)
    End Function

    ' ---------------- EPUB ----------------

    Private Function ReadEpub(filePath As String) As DocumentFacts
        Dim facts As New DocumentFacts()
        Using fs As New FileStream(filePath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
            Using zip As New ZipArchive(fs, ZipArchiveMode.Read, leaveOpen:=False)
                Dim container = LoadZipXml(zip, "META-INF/container.xml")
                If container Is Nothing Then Return Nothing
                Dim rootfile = container.Descendants().FirstOrDefault(Function(e) String.Equals(e.Name.LocalName, "rootfile", StringComparison.OrdinalIgnoreCase))
                Dim opfPath = rootfile?.Attributes().FirstOrDefault(Function(a) String.Equals(a.Name.LocalName, "full-path", StringComparison.OrdinalIgnoreCase))?.Value
                If String.IsNullOrWhiteSpace(opfPath) Then Return Nothing
                Dim opf = LoadZipXml(zip, opfPath)
                If opf Is Nothing Then Return Nothing

                facts.Title = FirstElementValue(opf, "title")
                facts.Author = JoinElementValues(opf, "creator")
                facts.Subject = JoinElementValues(opf, "subject")

                Dim metaPages As Integer? = Nothing
                For Each metaEl In opf.Descendants().Where(Function(e) String.Equals(e.Name.LocalName, "meta", StringComparison.OrdinalIgnoreCase))
                    Dim prop = metaEl.Attributes().FirstOrDefault(Function(a) String.Equals(a.Name.LocalName, "property", StringComparison.OrdinalIgnoreCase))?.Value
                    Dim nm = metaEl.Attributes().FirstOrDefault(Function(a) String.Equals(a.Name.LocalName, "name", StringComparison.OrdinalIgnoreCase))?.Value
                    If String.Equals(prop, "schema:numberOfPages", StringComparison.OrdinalIgnoreCase) Then
                        Dim parsed As Integer
                        If Integer.TryParse(If(metaEl.Value, "").Trim(), NumberStyles.Integer, CultureInfo.InvariantCulture, parsed) AndAlso parsed > 0 Then
                            metaPages = parsed
                            Exit For
                        End If
                    ElseIf String.Equals(nm, "calibre:pages", StringComparison.OrdinalIgnoreCase) Then
                        Dim contentAttr = metaEl.Attributes().FirstOrDefault(Function(a) String.Equals(a.Name.LocalName, "content", StringComparison.OrdinalIgnoreCase))?.Value
                        Dim parsed As Integer
                        If Integer.TryParse(If(contentAttr, "").Trim(), NumberStyles.Integer, CultureInfo.InvariantCulture, parsed) AndAlso parsed > 0 Then
                            metaPages = parsed
                            Exit For
                        End If
                    End If
                Next
                If metaPages.HasValue Then
                    facts.Pages = metaPages.Value
                Else
                    Dim spine = opf.Descendants().FirstOrDefault(Function(e) String.Equals(e.Name.LocalName, "spine", StringComparison.OrdinalIgnoreCase))
                    If spine IsNot Nothing Then
                        Dim itemRefs = spine.Elements().Count(Function(e) String.Equals(e.Name.LocalName, "itemref", StringComparison.OrdinalIgnoreCase))
                        If itemRefs > 0 Then facts.Pages = itemRefs
                    End If
                End If
            End Using
        End Using
        Return If(HasAnyFact(facts), facts, Nothing)
    End Function

    ' ---------------- FB2 ----------------

    Private Function ReadFb2(filePath As String) As DocumentFacts
        Dim doc As XDocument
        Using fs As New FileStream(filePath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
            If fs.Length = 0 OrElse fs.Length > MaxXmlBytes Then Return Nothing
            doc = LoadSafeXml(fs)
        End Using
        If doc Is Nothing Then Return Nothing
        Dim titleInfo = doc.Descendants().FirstOrDefault(Function(e) String.Equals(e.Name.LocalName, "title-info", StringComparison.OrdinalIgnoreCase))
        If titleInfo Is Nothing Then Return Nothing

        Dim facts As New DocumentFacts()
        facts.Title = Clean(titleInfo.Elements().FirstOrDefault(Function(e) String.Equals(e.Name.LocalName, "book-title", StringComparison.OrdinalIgnoreCase))?.Value)

        Dim authors As New List(Of String)()
        For Each aEl In titleInfo.Elements().Where(Function(e) String.Equals(e.Name.LocalName, "author", StringComparison.OrdinalIgnoreCase))
            Dim first = Clean(aEl.Elements().FirstOrDefault(Function(e) String.Equals(e.Name.LocalName, "first-name", StringComparison.OrdinalIgnoreCase))?.Value)
            Dim mid = Clean(aEl.Elements().FirstOrDefault(Function(e) String.Equals(e.Name.LocalName, "middle-name", StringComparison.OrdinalIgnoreCase))?.Value)
            Dim last = Clean(aEl.Elements().FirstOrDefault(Function(e) String.Equals(e.Name.LocalName, "last-name", StringComparison.OrdinalIgnoreCase))?.Value)
            Dim parts = {first, mid, last}.Where(Function(p) Not String.IsNullOrEmpty(p)).ToArray()
            Dim fullName = If(parts.Length > 0, String.Join(" ", parts),
                              Clean(aEl.Elements().FirstOrDefault(Function(e) String.Equals(e.Name.LocalName, "nickname", StringComparison.OrdinalIgnoreCase))?.Value))
            If Not String.IsNullOrEmpty(fullName) Then authors.Add(fullName)
        Next
        If authors.Count > 0 Then facts.Author = String.Join(", ", authors)

        Dim genres = titleInfo.Elements().Where(Function(e) String.Equals(e.Name.LocalName, "genre", StringComparison.OrdinalIgnoreCase)).
                               Select(Function(e) Clean(e.Value)).Where(Function(g) Not String.IsNullOrEmpty(g)).ToList()
        If genres.Count > 0 Then facts.Subject = String.Join(", ", genres)

        Return If(HasAnyFact(facts), facts, Nothing)
    End Function

    ' ---------------- XML Helpers ----------------

    Private Function FirstElementValue(doc As XDocument, localName As String) As String
        Dim el = doc.Descendants().FirstOrDefault(Function(e) String.Equals(e.Name.LocalName, localName, StringComparison.OrdinalIgnoreCase))
        Return Clean(el?.Value)
    End Function

    Private Function JoinElementValues(doc As XDocument, localName As String) As String
        Dim vals = doc.Descendants().Where(Function(e) String.Equals(e.Name.LocalName, localName, StringComparison.OrdinalIgnoreCase)).
                       Select(Function(e) Clean(e.Value)).Where(Function(s) Not String.IsNullOrEmpty(s)).Distinct(StringComparer.OrdinalIgnoreCase).ToList()
        Return If(vals.Count > 0, String.Join(", ", vals), Nothing)
    End Function

    Private Function FirstIntElement(doc As XDocument, localName As String) As Integer?
        Dim raw = FirstElementValue(doc, localName)
        Dim n As Integer
        If raw IsNot Nothing AndAlso Integer.TryParse(raw, NumberStyles.Integer, CultureInfo.InvariantCulture, n) Then Return n
        Return Nothing
    End Function

    Private Function AttrInt(el As XElement, localName As String) As Integer?
        Dim raw = el.Attributes().FirstOrDefault(Function(a) String.Equals(a.Name.LocalName, localName, StringComparison.OrdinalIgnoreCase))?.Value
        Dim n As Integer
        If raw IsNot Nothing AndAlso Integer.TryParse(raw.Trim(), NumberStyles.Integer, CultureInfo.InvariantCulture, n) Then Return n
        Return Nothing
    End Function

    Private Function FirstDcValue(doc As XDocument, localName As String) As String
        Dim el = doc.Descendants().FirstOrDefault(Function(e) String.Equals(e.Name.LocalName, localName, StringComparison.OrdinalIgnoreCase))
        If el Is Nothing Then Return Nothing
        Dim li = el.Descendants().FirstOrDefault(Function(c) String.Equals(c.Name.LocalName, "li", StringComparison.OrdinalIgnoreCase))
        Return Clean(If(li IsNot Nothing, li.Value, el.Value))
    End Function

    Private Function JoinDcValues(doc As XDocument, localName As String) As String
        Dim el = doc.Descendants().FirstOrDefault(Function(e) String.Equals(e.Name.LocalName, localName, StringComparison.OrdinalIgnoreCase))
        If el Is Nothing Then Return Nothing
        Dim lis = el.Descendants().Where(Function(c) String.Equals(c.Name.LocalName, "li", StringComparison.OrdinalIgnoreCase)).
                     Select(Function(c) Clean(c.Value)).Where(Function(s) Not String.IsNullOrEmpty(s)).ToList()
        If lis.Count > 0 Then Return String.Join(", ", lis)
        Return Clean(el.Value)
    End Function

    Private Function HasAnyFact(f As DocumentFacts) As Boolean
        Return f IsNot Nothing AndAlso
               (f.Pages.HasValue OrElse Not String.IsNullOrEmpty(f.Title) OrElse
                Not String.IsNullOrEmpty(f.Author) OrElse Not String.IsNullOrEmpty(f.Subject))
    End Function

    Private Function ReadExact(fs As Stream, buf As Byte(), offset As Integer, count As Integer) As Integer
        Dim total = 0
        While total < count
            Dim n = fs.Read(buf, offset + total, count - total)
            If n <= 0 Then Exit While
            total += n
        End While
        Return total
    End Function

End Module
