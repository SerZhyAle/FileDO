Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json
Imports System.Xml

' The UI-free model of a structured preview (FILEDO-1335): which `filedo data` line reads a JSON, JSONL,
' XML or INI file, and how the `--json` answer becomes a tree or a table. A refusal is a value; nothing
' here throws for a file or an answer.
Friend Enum PreviewFormat
    Unknown
    Json
    Jsonl
    Xml
    Ini
End Enum

Friend Enum PreviewRefusalKind
    UnknownFormat
    TooLarge
    CommandRefused
    TooDeep
    Unreadable
End Enum

Friend NotInheritable Class PreviewRefusal
    Friend Property Kind As PreviewRefusalKind
    ' The CLI's own reason token, message and exit code; only for CommandRefused.
    Friend Property Reason As String = ""
    Friend Property Message As String = ""
    Friend Property ExitCode As Integer
End Class

Friend Enum PreviewNodeKind
    [Object]
    [Array]
    Text
    Number
    [Boolean]
    Null
    Element
    Attribute
    Section
End Enum

Friend NotInheritable Class PreviewNode
    Friend Property Name As String = ""
    Friend Property Kind As PreviewNodeKind
    ' Numbers, booleans and null as the file spells them; empty for a node that has children only.
    Friend Property Value As String = ""
    Friend ReadOnly Property Children As New List(Of PreviewNode)()
End Class

Friend NotInheritable Class PreviewTable
    Friend ReadOnly Property Columns As New List(Of String)()
    ' One cell per column; Nothing where the record has no such member.
    Friend ReadOnly Property Rows As New List(Of String())()
    ' Records that matched in the whole journal, not only the ones in Rows.
    Friend Property TotalCount As Long
    Friend ReadOnly Property DamagedLines As New List(Of Long)()
    Friend Property DamagedCount As Long
End Class

' What to run for a file, or why not to.
Friend NotInheritable Class PreviewRequest
    Friend Property Format As PreviewFormat
    Friend Property Args As List(Of String)
    Friend Property Refusal As PreviewRefusal
End Class

' What to draw: exactly one of the three is set.
Friend NotInheritable Class PreviewModel
    Friend Property Tree As PreviewNode
    Friend Property Table As PreviewTable
    Friend Property Refusal As PreviewRefusal
End Class

Friend Module StructuredPreview

    ' A document is read whole into the window; a journal is read by its tail and has no limit.
    Friend Const MaxDocumentBytes As Long = 4L * 1024 * 1024
    ' Nesting levels of a tree; the default of the .NET JSON reader.
    Friend Const MaxDepth As Integer = 64
    Friend Const TailRows As Integer = 100
    ' The column of a journal record that is not an object.
    Friend Const ScalarColumn As String = "value"

    ' The envelope is parsed far deeper than a tree may be, so that depth is judged while building.
    Private Const ParserDepth As Integer = 20000

    ' Mirrors structdata.DetectFormat for the four formats; CSV is not offered.
    Private ReadOnly ByExtension As New Dictionary(Of String, PreviewFormat)(StringComparer.OrdinalIgnoreCase) From {
        {".json", PreviewFormat.Json},
        {".jsonl", PreviewFormat.Jsonl}, {".ndjson", PreviewFormat.Jsonl},
        {".xml", PreviewFormat.Xml}, {".xaml", PreviewFormat.Xml}, {".wxs", PreviewFormat.Xml},
        {".wxl", PreviewFormat.Xml}, {".config", PreviewFormat.Xml}, {".csproj", PreviewFormat.Xml},
        {".vbproj", PreviewFormat.Xml}, {".svg", PreviewFormat.Xml}, {".plist", PreviewFormat.Xml},
        {".ini", PreviewFormat.Ini}, {".cfg", PreviewFormat.Ini}, {".conf", PreviewFormat.Ini},
        {".inf", PreviewFormat.Ini}}

    ' The chosen name (json, jsonl, xml, ini) wins over the extension.
    Friend Function DetectFormat(path As String, chosen As String) As PreviewFormat
        Select Case If(chosen, "").Trim().ToLowerInvariant()
            Case "json" : Return PreviewFormat.Json
            Case "jsonl" : Return PreviewFormat.Jsonl
            Case "xml" : Return PreviewFormat.Xml
            Case "ini" : Return PreviewFormat.Ini
            Case ""
                Dim found As PreviewFormat
                If ByExtension.TryGetValue(IO.Path.GetExtension(If(path, "")), found) Then Return found
        End Select
        Return PreviewFormat.Unknown
    End Function

    Friend Function Request(path As String, fileLength As Long,
                            Optional chosenFormat As String = "",
                            Optional chosenEncoding As String = "") As PreviewRequest
        Dim format = DetectFormat(path, chosenFormat)
        Dim result As New PreviewRequest With {.Format = format}
        If format = PreviewFormat.Unknown Then
            result.Refusal = Refuse(PreviewRefusalKind.UnknownFormat)
            Return result
        End If
        If format <> PreviewFormat.Jsonl AndAlso fileLength > MaxDocumentBytes Then
            result.Refusal = Refuse(PreviewRefusalKind.TooLarge)
            Return result
        End If

        Dim args As New List(Of String) From {"data"}
        If format = PreviewFormat.Jsonl Then
            args.AddRange({"query", path, "--tail", TailRows.ToString(Globalization.CultureInfo.InvariantCulture)})
        Else
            args.AddRange({"get", path, ""})
        End If
        args.Add("--json")
        If Not String.IsNullOrWhiteSpace(chosenFormat) Then args.AddRange({"--format", chosenFormat.Trim().ToLowerInvariant()})
        If Not String.IsNullOrWhiteSpace(chosenEncoding) Then args.AddRange({"--encoding", chosenEncoding.Trim()})
        result.Args = args
        Return result
    End Function

    ' The format is read from the answer itself, so a page rebuilt after the run needs nothing kept.
    ' Nothing for a line that is no `filedo data` answer.
    Friend Function ReadAnswer(answerLine As String) As PreviewModel
        If String.IsNullOrWhiteSpace(answerLine) Then Return Nothing
        Dim format = PreviewFormat.Unknown
        Try
            Using doc = Parse(answerLine)
                Dim command As JsonElement = Nothing
                If Not doc.RootElement.TryGetProperty("command", command) OrElse
                   Not If(command.GetString(), "").StartsWith("data ", StringComparison.Ordinal) Then Return Nothing
                Dim data As JsonElement = Nothing
                If doc.RootElement.TryGetProperty("data", data) AndAlso data.ValueKind = JsonValueKind.Object Then
                    format = DetectFormat("", TextOf(data, "format"))
                End If
            End Using
        Catch ex As Exception When TypeOf ex Is JsonException OrElse TypeOf ex Is InvalidOperationException
            Return Refused(PreviewRefusalKind.Unreadable)
        End Try
        Return Read(format, answerLine)
    End Function

    ' answerLine is CliRunResult.AnswerLine of the run Request asked for.
    Friend Function Read(format As PreviewFormat, answerLine As String) As PreviewModel
        If String.IsNullOrWhiteSpace(answerLine) Then Return Refused(PreviewRefusalKind.Unreadable)
        Try
            Using doc = Parse(answerLine)
                Dim root = doc.RootElement
                Dim code = root.GetProperty("exitCode").GetInt32()
                If code <> 0 Then
                    Return New PreviewModel With {.Refusal = New PreviewRefusal With {
                        .Kind = PreviewRefusalKind.CommandRefused, .ExitCode = code,
                        .Reason = TextOf(root, "reason"), .Message = TextOf(root, "message")}}
                End If
                Dim data = root.GetProperty("data")
                Select Case format
                    Case PreviewFormat.Json
                        Return ReadJson(data.GetProperty("raw").GetString())
                    Case PreviewFormat.Xml
                        Return ReadXml(data.GetProperty("raw").GetString())
                    Case PreviewFormat.Ini
                        Return ReadIni(data.GetProperty("value"))
                    Case PreviewFormat.Jsonl
                        Return ReadJournal(data)
                End Select
                Return Refused(PreviewRefusalKind.UnknownFormat)
            End Using
        Catch ex As Exception When TypeOf ex Is JsonException OrElse TypeOf ex Is XmlException OrElse
                                   TypeOf ex Is InvalidOperationException OrElse TypeOf ex Is FormatException OrElse
                                   TypeOf ex Is KeyNotFoundException OrElse TypeOf ex Is ArgumentException
            ShellLog.Info("data answer not read: " & ex.GetType().Name)
            Return Refused(PreviewRefusalKind.Unreadable)
        End Try
    End Function

    Private Function Parse(text As String) As JsonDocument
        Return JsonDocument.Parse(text, New JsonDocumentOptions With {.MaxDepth = ParserDepth})
    End Function

    Private Function ReadJson(source As String) As PreviewModel
        Using doc = Parse(source)
            Dim tree = JsonNodeOf("", doc.RootElement, 1)
            If tree Is Nothing Then Return Refused(PreviewRefusalKind.TooDeep)
            Return New PreviewModel With {.Tree = tree}
        End Using
    End Function

    ' Nothing when a container lies below the depth limit.
    Private Function JsonNodeOf(name As String, value As JsonElement, depth As Integer) As PreviewNode
        Dim node As New PreviewNode With {.Name = name}
        Select Case value.ValueKind
            Case JsonValueKind.Object
                If depth > MaxDepth Then Return Nothing
                node.Kind = PreviewNodeKind.Object
                For Each member In value.EnumerateObject()
                    Dim child = JsonNodeOf(member.Name, member.Value, depth + 1)
                    If child Is Nothing Then Return Nothing
                    node.Children.Add(child)
                Next
            Case JsonValueKind.Array
                If depth > MaxDepth Then Return Nothing
                node.Kind = PreviewNodeKind.Array
                Dim index = 0
                For Each item In value.EnumerateArray()
                    Dim child = JsonNodeOf("[" & index.ToString(Globalization.CultureInfo.InvariantCulture) & "]", item, depth + 1)
                    If child Is Nothing Then Return Nothing
                    node.Children.Add(child)
                    index += 1
                Next
            Case JsonValueKind.String
                node.Kind = PreviewNodeKind.Text
                node.Value = value.GetString()
            Case JsonValueKind.Number
                node.Kind = PreviewNodeKind.Number
                node.Value = value.GetRawText()
            Case JsonValueKind.True, JsonValueKind.False
                node.Kind = PreviewNodeKind.Boolean
                node.Value = value.GetRawText()
            Case Else
                node.Kind = PreviewNodeKind.Null
                node.Value = value.GetRawText()
        End Select
        Return node
    End Function

    Private Function ReadXml(source As String) As PreviewModel
        Dim settings As New XmlReaderSettings With {
            .DtdProcessing = DtdProcessing.Prohibit,
            .XmlResolver = Nothing,
            .IgnoreComments = True,
            .IgnoreProcessingInstructions = True,
            .IgnoreWhitespace = True}
        Dim top As PreviewNode = Nothing
        Dim open As New Stack(Of PreviewNode)()
        Using reader = XmlReader.Create(New StringReader(source), settings)
            While reader.Read()
                Select Case reader.NodeType
                    Case XmlNodeType.Element
                        If open.Count >= MaxDepth Then Return Refused(PreviewRefusalKind.TooDeep)
                        Dim node As New PreviewNode With {.Name = reader.Name, .Kind = PreviewNodeKind.Element}
                        Dim empty = reader.IsEmptyElement
                        While reader.MoveToNextAttribute()
                            node.Children.Add(New PreviewNode With {
                                .Name = "@" & reader.Name, .Kind = PreviewNodeKind.Attribute, .Value = reader.Value})
                        End While
                        If open.Count = 0 Then top = node Else open.Peek().Children.Add(node)
                        If Not empty Then open.Push(node)
                    Case XmlNodeType.EndElement
                        FoldText(open.Pop())
                    Case XmlNodeType.Text, XmlNodeType.CDATA, XmlNodeType.SignificantWhitespace
                        open.Peek().Children.Add(New PreviewNode With {
                            .Name = "#text", .Kind = PreviewNodeKind.Text, .Value = reader.Value})
                End Select
            End While
        End Using
        If top Is Nothing Then Return Refused(PreviewRefusalKind.Unreadable)
        Return New PreviewModel With {.Tree = top}
    End Function

    ' An element with no child elements shows its text as its own value; mixed content keeps the #text rows.
    Private Sub FoldText(node As PreviewNode)
        If node.Children.Any(Function(c) c.Kind = PreviewNodeKind.Element) Then Return
        node.Value = String.Concat(node.Children.Where(Function(c) c.Kind = PreviewNodeKind.Text).Select(Function(c) c.Value))
        node.Children.RemoveAll(Function(c) c.Kind = PreviewNodeKind.Text)
    End Sub

    ' The root answer of an INI file is a list of {section, key, value}. Keys before the first section
    ' stand at the top; a section written twice is one node.
    Private Function ReadIni(pairs As JsonElement) As PreviewModel
        Dim top As New PreviewNode With {.Kind = PreviewNodeKind.Object}
        Dim sections As New Dictionary(Of String, PreviewNode)(StringComparer.Ordinal)
        For Each pair In pairs.EnumerateArray()
            Dim section = TextOf(pair, "section")
            Dim owner = top
            If section <> "" AndAlso Not sections.TryGetValue(section, owner) Then
                owner = New PreviewNode With {.Name = section, .Kind = PreviewNodeKind.Section}
                sections(section) = owner
                top.Children.Add(owner)
            End If
            owner.Children.Add(New PreviewNode With {
                .Name = TextOf(pair, "key"), .Kind = PreviewNodeKind.Text, .Value = TextOf(pair, "value")})
        Next
        Return New PreviewModel With {.Tree = top}
    End Function

    Private Function ReadJournal(data As JsonElement) As PreviewModel
        Dim table As New PreviewTable With {
            .TotalCount = data.GetProperty("totalMatched").GetInt64(),
            .DamagedCount = data.GetProperty("damagedCount").GetInt64()}
        Dim damaged As JsonElement
        If data.TryGetProperty("damagedLines", damaged) Then
            For Each line In damaged.EnumerateArray()
                table.DamagedLines.Add(line.GetInt64())
            Next
        End If

        Dim columnOf As New Dictionary(Of String, Integer)(StringComparer.Ordinal)
        Dim records As New List(Of Dictionary(Of Integer, String))()
        For Each row In data.GetProperty("rows").EnumerateArray()
            Dim cells As New Dictionary(Of Integer, String)()
            Dim put = Sub(name As String, value As JsonElement)
                          Dim at As Integer
                          If Not columnOf.TryGetValue(name, at) Then
                              at = table.Columns.Count
                              columnOf(name) = at
                              table.Columns.Add(name)
                          End If
                          cells(at) = If(value.ValueKind = JsonValueKind.String, value.GetString(), value.GetRawText())
                      End Sub
            If row.ValueKind = JsonValueKind.Object Then
                For Each member In row.EnumerateObject()
                    put(member.Name, member.Value)
                Next
            Else
                put(ScalarColumn, row)
            End If
            records.Add(cells)
        Next

        For Each cells In records
            Dim full(table.Columns.Count - 1) As String
            For Each cell In cells
                full(cell.Key) = cell.Value
            Next
            table.Rows.Add(full)
        Next
        Return New PreviewModel With {.Table = table}
    End Function

    Private Function TextOf(obj As JsonElement, name As String) As String
        Dim found As JsonElement
        If obj.TryGetProperty(name, found) AndAlso found.ValueKind = JsonValueKind.String Then Return If(found.GetString(), "")
        Return ""
    End Function

    Private Function Refuse(kind As PreviewRefusalKind) As PreviewRefusal
        Return New PreviewRefusal With {.Kind = kind}
    End Function

    Private Function Refused(kind As PreviewRefusalKind) As PreviewModel
        Return New PreviewModel With {.Refusal = Refuse(kind)}
    End Function

End Module
