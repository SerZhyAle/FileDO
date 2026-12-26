Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Xml
Imports System.Xml.Linq

' Reads Far Manager colour files (.farconfig XML and legacy .reg Registry exports) into validated
' Commander user colour schemes (FILEDO-1526). The source file is strictly read-only; malformed or
' unrecognized files are refused with plain reasons and leave existing user schemes untouched.
Public NotInheritable Class FarColorReader

    ' Legacy 16-colour Windows console palette (08-themes.md section 2).
    Private Shared ReadOnly ConsolePaletteHex As String() = {
        "#000000", "#000080", "#008000", "#008080",
        "#800000", "#800080", "#808000", "#C0C0C0",
        "#808080", "#0000FF", "#00FF00", "#00FFFF",
        "#FF0000", "#FF00FF", "#FFFF00", "#FFFFFF"
    }

    ' Standard farcolor.hpp palette byte indices for legacy Far 1.x / 2.x CurrentPalette blobs.
    Private Shared ReadOnly PaletteIndexRoles As New Dictionary(Of Integer, String()) From {
        {15, {"surface", "text"}},
        {16, {"", "mark.text"}},
        {17, {"", "folder"}},
        {19, {"cursor.bar", "cursor.text"}},
        {20, {"", "mark.cursor"}},
        {21, {"title.inactive.surface", "title.inactive.text"}},
        {22, {"title.active.surface", "title.active.text"}},
        {23, {"header.surface", "header.text"}},
        {67, {"", "frame"}},
        {100, {"keybar.surface", "keybar.text"}},
        {102, {"cmdline.surface", "cmdline.text"}}
    }

    Private Shared ReadOnly NamedDwordRoles As New Dictionary(Of String, String())(StringComparer.OrdinalIgnoreCase) From {
        {"Panel.Text", {"surface", "text"}},
        {"Col_PanelText", {"surface", "text"}},
        {"Panel.SelectedText", {"", "mark.text"}},
        {"Col_PanelSelectedText", {"", "mark.text"}},
        {"Panel.HighlightText", {"", "folder"}},
        {"Col_PanelHighlightText", {"", "folder"}},
        {"Panel.Cursor", {"cursor.bar", "cursor.text"}},
        {"Col_PanelCursor", {"cursor.bar", "cursor.text"}},
        {"Panel.SelectedCursor", {"", "mark.cursor"}},
        {"Col_PanelSelectedCursor", {"", "mark.cursor"}},
        {"Panel.Title", {"title.inactive.surface", "title.inactive.text"}},
        {"Col_PanelTitle", {"title.inactive.surface", "title.inactive.text"}},
        {"Panel.SelectedTitle", {"title.active.surface", "title.active.text"}},
        {"Col_PanelSelectedTitle", {"title.active.surface", "title.active.text"}},
        {"Panel.ColumnTitle", {"header.surface", "header.text"}},
        {"Col_PanelColumnTitle", {"header.surface", "header.text"}},
        {"Panel.Box", {"", "frame"}},
        {"Col_PanelBox", {"", "frame"}},
        {"KeyBar.Text", {"keybar.surface", "keybar.text"}},
        {"Col_KeyBarText", {"keybar.surface", "keybar.text"}},
        {"CommandLine", {"cmdline.surface", "cmdline.text"}},
        {"Col_CommandLine", {"cmdline.surface", "cmdline.text"}}
    }

    Public Shared Function ReadFile(path As String, userFolder As String, defaultName As String, ByRef problem As String) As String
        problem = Nothing
        Dim bytes As Byte()
        Try
            Dim info As New FileInfo(path)
            If info.Length > PanelScheme.MaxFileBytes Then
                problem = String.Format(CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.tooLarge"), PanelScheme.MaxFileBytes \ 1024)
                Return Nothing
            End If
            bytes = File.ReadAllBytes(path)
        Catch ex As Exception
            problem = String.Format(CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.cannotRead"), ex.Message)
            Return Nothing
        End Try

        Dim text = TcIni.Decode(bytes)
        If text.Any(Function(ch) Char.IsControl(ch) AndAlso ch <> vbCr(0) AndAlso ch <> vbLf(0) AndAlso ch <> ChrW(9)) Then
            problem = CommanderText.T("far.scheme.notFarFile")
            Return Nothing
        End If

        Dim ext = IO.Path.GetExtension(path).ToLowerInvariant()
        Dim trimmed = text.TrimStart()
        Dim extracted As New Dictionary(Of String, Color)(StringComparer.Ordinal)

        Dim ok As Boolean
        If ext = ".farconfig" OrElse ext = ".xml" OrElse trimmed.StartsWith("<", StringComparison.Ordinal) Then
            ok = ParseFarConfig(text, extracted, problem)
        ElseIf ext = ".reg" OrElse IsRegHeader(FirstNonEmptyLine(text)) Then
            ok = ParseReg(text, extracted, problem)
        Else
            problem = CommanderText.T("far.scheme.notFarFile")
            Return Nothing
        End If

        If Not ok Then Return Nothing
        If extracted.Count = 0 Then
            problem = CommanderText.T("far.scheme.noColors")
            Return Nothing
        End If

        Dim root = LoadBaseScheme(problem)
        If root Is Nothing Then Return Nothing
        root.Remove("lifted")

        Dim colors = TryCast(root("colors"), JsonObject)
        If colors Is Nothing Then
            colors = New JsonObject()
            root("colors") = colors
        End If
        For Each pair In extracted
            colors(pair.Key) = SchemeEditor.Hex(pair.Value)
        Next
        If extracted.ContainsKey("cmdline.surface") Then colors("jobs.surface") = SchemeEditor.Hex(extracted("cmdline.surface"))
        If extracted.ContainsKey("cmdline.text") Then colors("jobs.text") = SchemeEditor.Hex(extracted("cmdline.text"))
        If extracted.ContainsKey("title.active.surface") AndAlso Not extracted.ContainsKey("panel.active") Then
            colors("panel.active") = SchemeEditor.Hex(extracted("title.active.surface"))
        End If
        If extracted.ContainsKey("title.inactive.text") AndAlso Not extracted.ContainsKey("panel.inactive") Then
            colors("panel.inactive") = SchemeEditor.Hex(extracted("title.inactive.text"))
        End If

        Dim surface As Color
        Dim isDark = Not extracted.TryGetValue("surface", surface) OrElse RelativeLightness(surface) < 0.4
        root("dark") = isDark
        root(SchemeEditor.BaseProperty) = "far-manager"

        Dim stem = IO.Path.GetFileNameWithoutExtension(path).Trim()
        Dim name = If(String.IsNullOrWhiteSpace(stem), defaultName, stem)
        Dim slug = "far-" & SchemeEditor.SanitizeSlug(stem, "colours")
        Return SchemeEditor.WriteNewUserScheme(userFolder, slug, name, root, problem)
    End Function

    Private Shared Function LoadBaseScheme(ByRef problem As String) As JsonObject
        Dim basePath = IO.Path.Combine(SchemeLibrary.BuiltinFolder, "far-manager.json")
        Try
            Return CType(JsonNode.Parse(File.ReadAllText(basePath)), JsonObject)
        Catch ex As Exception
            problem = String.Format(CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.baseUnreadable"), ex.GetType().Name)
            Return Nothing
        End Try
    End Function

    Private Shared Function ParseFarConfig(text As String, extracted As Dictionary(Of String, Color), ByRef problem As String) As Boolean
        Dim doc As XDocument
        Try
            Dim settings As New XmlReaderSettings() With {
                .DtdProcessing = DtdProcessing.Prohibit,
                .XmlResolver = Nothing
            }
            Using sr As New StringReader(text)
                Using xr = XmlReader.Create(sr, settings)
                    doc = XDocument.Load(xr)
                End Using
            End Using
        Catch
            problem = CommanderText.T("far.scheme.invalidXml")
            Return False
        End Try

        If doc.Root Is Nothing OrElse Not String.Equals(doc.Root.Name.LocalName, "farconfig", StringComparison.OrdinalIgnoreCase) Then
            problem = CommanderText.T("far.scheme.invalidXml")
            Return False
        End If

        Dim colorSections = doc.Root.Descendants().Where(Function(el) String.Equals(el.Name.LocalName, "colors", StringComparison.OrdinalIgnoreCase)).ToList()
        If colorSections.Count = 0 Then
            problem = CommanderText.T("far.scheme.noColors")
            Return False
        End If

        For Each section In colorSections
            For Each obj In section.Descendants().Where(Function(el) String.Equals(el.Name.LocalName, "object", StringComparison.OrdinalIgnoreCase))
                Dim name = AttrValue(obj, "name")
                If String.IsNullOrEmpty(name) Then Continue For
                Dim mapping As String() = Nothing
                If Not NamedDwordRoles.TryGetValue(name.Trim(), mapping) Then Continue For
                Dim flags = If(AttrValue(obj, "flags"), "")
                Dim bgRaw = AttrValue(obj, "background")
                Dim fgRaw = AttrValue(obj, "foreground")

                If mapping(0).Length > 0 AndAlso Not String.IsNullOrWhiteSpace(bgRaw) Then
                    Dim c As Color
                    If Not TryParseFarConfigColor(bgRaw, HasFlag(flags, "bg4bit") OrElse HasFlag(flags, "bgindex"), c) Then
                        problem = CommanderText.T("far.scheme.invalidXml")
                        Return False
                    End If
                    extracted(mapping(0)) = c
                End If
                If mapping(1).Length > 0 AndAlso Not String.IsNullOrWhiteSpace(fgRaw) Then
                    Dim c As Color
                    If Not TryParseFarConfigColor(fgRaw, HasFlag(flags, "fg4bit") OrElse HasFlag(flags, "fgindex"), c) Then
                        problem = CommanderText.T("far.scheme.invalidXml")
                        Return False
                    End If
                    extracted(mapping(1)) = c
                End If
            Next
        Next
        Return True
    End Function

    Private Shared Function AttrValue(el As XElement, name As String) As String
        Dim attr = el.Attributes().FirstOrDefault(Function(a) String.Equals(a.Name.LocalName, name, StringComparison.OrdinalIgnoreCase))
        Return attr?.Value
    End Function

    Private Shared Function HasFlag(flags As String, token As String) As Boolean
        If String.IsNullOrWhiteSpace(flags) Then Return False
        For Each part In flags.Split({" "c, ","c, ";"c, "|"c, ChrW(9)}, StringSplitOptions.RemoveEmptyEntries)
            If String.Equals(part.Trim(), token, StringComparison.OrdinalIgnoreCase) Then Return True
        Next
        Return False
    End Function

    Private Shared Function TryParseFarConfigColor(raw As String, is4Bit As Boolean, ByRef c As Color) As Boolean
        Dim value = raw.Trim()
        If value.StartsWith("#", StringComparison.Ordinal) Then Return PanelScheme.TryParseColor(value, c)
        If value.StartsWith("0x", StringComparison.OrdinalIgnoreCase) Then value = value.Substring(2)
        If value.Length = 0 OrElse value.Length > 8 Then Return False
        Dim num As UInteger
        If Not UInteger.TryParse(value, NumberStyles.HexNumber, CultureInfo.InvariantCulture, num) Then Return False
        If is4Bit Then
            Return PanelScheme.TryParseColor(ConsolePaletteHex(CInt(num And &HFUI)), c)
        End If
        ' Far stores 24-bit TrueColor values as 0xAABBGGRR (COLORREF order).
        c = Color.FromRgb(CByte(num And &HFFUI), CByte((num >> 8) And &HFFUI), CByte((num >> 16) And &HFFUI))
        Return True
    End Function

    Private Shared Function ParseReg(text As String, extracted As Dictionary(Of String, Color), ByRef problem As String) As Boolean
        Dim first = FirstNonEmptyLine(text)
        If Not IsRegHeader(first) Then
            problem = CommanderText.T("far.scheme.invalidReg")
            Return False
        End If

        Dim lines = UnfoldRegLines(text)
        Dim inFarColors = False
        For Each raw In lines
            Dim line = raw.Trim()
            If line.Length = 0 OrElse line.StartsWith(";", StringComparison.Ordinal) Then Continue For
            If line.StartsWith("[", StringComparison.Ordinal) AndAlso line.EndsWith("]", StringComparison.Ordinal) Then
                Dim section = line.Substring(1, line.Length - 2).Trim()
                inFarColors = section.IndexOf("\Far\Colors", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
                              section.IndexOf("\Far2\Colors", StringComparison.OrdinalIgnoreCase) >= 0
                Continue For
            End If
            If Not inFarColors Then Continue For
            Dim eq = line.IndexOf("="c)
            If eq <= 0 Then Continue For
            Dim key = line.Substring(0, eq).Trim().Trim(""""c)
            Dim val = line.Substring(eq + 1).Trim()

            If String.Equals(key, "CurrentPalette", StringComparison.OrdinalIgnoreCase) Then
                If Not val.StartsWith("hex:", StringComparison.OrdinalIgnoreCase) Then
                    problem = CommanderText.T("far.scheme.invalidReg")
                    Return False
                End If
                Dim bytes = ParseRegHexBytes(val.Substring(4), problem)
                If bytes Is Nothing Then Return False
                For Each entry In PaletteIndexRoles
                    If entry.Key < bytes.Length Then ApplyAttributeByte(bytes(entry.Key), entry.Value, extracted)
                Next
            Else
                Dim mapping As String() = Nothing
                If Not NamedDwordRoles.TryGetValue(key, mapping) Then Continue For
                If Not val.StartsWith("dword:", StringComparison.OrdinalIgnoreCase) Then
                    problem = CommanderText.T("far.scheme.invalidReg")
                    Return False
                End If
                Dim num As UInteger
                If Not UInteger.TryParse(val.Substring(6).Trim(), NumberStyles.HexNumber, CultureInfo.InvariantCulture, num) Then
                    problem = CommanderText.T("far.scheme.invalidReg")
                    Return False
                End If
                ApplyAttributeByte(CByte(num And &HFFUI), mapping, extracted)
            End If
        Next
        Return True
    End Function

    Private Shared Sub ApplyAttributeByte(attr As Byte, mapping As String(), extracted As Dictionary(Of String, Color))
        Dim bg = (attr >> 4) And &HF
        Dim fg = attr And &HF
        Dim c As Color
        If mapping(0).Length > 0 AndAlso PanelScheme.TryParseColor(ConsolePaletteHex(bg), c) Then extracted(mapping(0)) = c
        If mapping(1).Length > 0 AndAlso PanelScheme.TryParseColor(ConsolePaletteHex(fg), c) Then extracted(mapping(1)) = c
    End Sub

    Private Shared Function ParseRegHexBytes(hexList As String, ByRef problem As String) As Byte()
        Dim parts = hexList.Split({","c}, StringSplitOptions.RemoveEmptyEntries)
        If parts.Length = 0 Then
            problem = CommanderText.T("far.scheme.invalidReg")
            Return Nothing
        End If
        Dim result As New List(Of Byte)(parts.Length)
        For Each part In parts
            Dim token = part.Trim()
            Dim b As Byte
            If token.Length = 0 OrElse token.Length > 2 OrElse Not Byte.TryParse(token, NumberStyles.HexNumber, CultureInfo.InvariantCulture, b) Then
                problem = CommanderText.T("far.scheme.invalidReg")
                Return Nothing
            End If
            result.Add(b)
        Next
        Return result.ToArray()
    End Function

    Private Shared Function UnfoldRegLines(text As String) As List(Of String)
        Dim result As New List(Of String)()
        Dim current As New StringBuilder()
        For Each raw In text.Split({vbCrLf, vbLf, vbCr}, StringSplitOptions.None)
            Dim line = raw.TrimEnd()
            If line.EndsWith("\", StringComparison.Ordinal) Then
                current.Append(line.Substring(0, line.Length - 1).TrimEnd())
            Else
                current.Append(line)
                result.Add(current.ToString())
                current.Clear()
            End If
        Next
        If current.Length > 0 Then result.Add(current.ToString())
        Return result
    End Function

    Private Shared Function FirstNonEmptyLine(text As String) As String
        For Each raw In text.Split({vbCrLf, vbLf, vbCr}, StringSplitOptions.None)
            Dim line = raw.Trim()
            If line.Length > 0 Then Return line
        Next
        Return ""
    End Function

    Private Shared Function IsRegHeader(firstLine As String) As Boolean
        Return String.Equals(firstLine, "REGEDIT4", StringComparison.OrdinalIgnoreCase) OrElse
               firstLine.StartsWith("Windows Registry Editor Version", StringComparison.OrdinalIgnoreCase)
    End Function

    Private Shared Function RelativeLightness(c As Color) As Double
        Return (0.2126 * c.R + 0.7152 * c.G + 0.0722 * c.B) / 255.0
    End Function

End Class
