Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text.Json.Nodes

' CLIPBOARD-GUARD's vectors/read-order.json over a fake clipboard, against ExchangeClipboard.ReadFrom (FILEDO-1873).
' The reasons the file names are for the vectors only; Wanted maps them to this program's text keys. The size cap
' comes from the server and Sza.ExchangeKit enforces it, so an "overCap" case proves here that the oversized value
' is still the chosen one and nothing smaller is sent in its place.
Friend Module ClipboardVectors

    Public Const ReadOrderPath As String = "P:/Contracts/clipboard-guard/vectors/read-order.json"

    Private NotInheritable Class FakeClipboard
        Implements IClipboardSource

        Private ReadOnly _formats As New Dictionary(Of String, JsonNode)()
        Private ReadOnly _files As New List(Of String)()

        Friend Sub New(formats As JsonArray, folder As String)
            For Each f In formats
                _formats(f("format").GetValue(Of String)()) = f
                Dim entries = f("entries")
                If entries Is Nothing Then Continue For
                For Each e In entries.AsArray()
                    Dim path = System.IO.Path.Combine(folder, "entry" & _files.Count.ToString())
                    If e("kind").GetValue(Of String)() = "folder" Then
                        Directory.CreateDirectory(path)
                    Else
                        File.WriteAllBytes(path, New Byte(e("bytes").GetValue(Of Integer)() - 1) {})
                    End If
                    _files.Add(path)
                Next
            Next
        End Sub

        ' Rendered and, where the case says so, readable.
        Private Function Readable(format As String) As Boolean
            Dim f As JsonNode = Nothing
            If Not _formats.TryGetValue(format, f) Then Return False
            If f("state").GetValue(Of String)() <> "ok" Then Return False
            Return f("content") Is Nothing OrElse f("content").GetValue(Of String)() <> "invalid"
        End Function

        Public ReadOnly Property Sensitive As Boolean Implements IClipboardSource.Sensitive
            Get
                Return False
            End Get
        End Property

        Public Function Has(format As String) As Boolean Implements IClipboardSource.Has
            Return _formats.ContainsKey(format)
        End Function

        Public Function FileList() As IList(Of String) Implements IClipboardSource.FileList
            Return If(Readable("CF_HDROP"), _files, Nothing)
        End Function

        Public Function Picture(format As String) As Byte() Implements IClipboardSource.Picture
            Return If(Readable(format), New Byte() {1}, Nothing)
        End Function

        Public Function Text() As String Implements IClipboardSource.Text
            Return If(Readable("CF_UNICODETEXT"), "text", "")
        End Function
    End Class

    ' The names of the cases answered otherwise than the file expects; count is the number of cases run.
    Friend Function Run(json As String, folder As String, ByRef count As Integer) As List(Of String)
        Dim bad As New List(Of String)()
        count = 0
        For Each c In JsonNode.Parse(json)("cases").AsArray()
            count += 1
            Dim caseFolder = Path.Combine(folder, count.ToString())
            Directory.CreateDirectory(caseFolder)
            Dim formats = c("formats").AsArray()
            Dim locked = c("locked").GetValue(Of Boolean)()
            Dim value = ExchangeClipboard.ReadFrom(Function() As IClipboardSource
                                                       If locked Then Throw New ExternalException("locked")
                                                       Return New FakeClipboard(formats, caseFolder)
                                                   End Function)
            If Not Wanted(value, c("expect"), formats, c("capBytes").GetValue(Of Long)()) Then
                bad.Add(c("name").GetValue(Of String)() & " -> " & value.Kind.ToString() & "/" & value.Source & "/" & value.Refusal)
            End If
        Next
        Return bad
    End Function

    Private Function Wanted(value As ClipboardValue, expect As JsonNode, formats As JsonArray, cap As Long) As Boolean
        Dim kind = expect("kind").GetValue(Of String)()
        If kind <> "refused" Then
            Return value.Refusal = "" AndAlso String.Equals(value.Kind.ToString(), kind, StringComparison.OrdinalIgnoreCase) AndAlso
                   value.Source = expect("source").GetValue(Of String)()
        End If
        Dim hasList = formats.Any(Function(f) f("format").GetValue(Of String)() = "CF_HDROP")
        Select Case expect("reason").GetValue(Of String)()
            Case "severalObjects" : Return value.Refusal = "exch.clip.oneFile"
            Case "nothingToSend" : Return value.Refusal = "exch.clip.nothing"
            Case "busy" : Return value.Refusal = "exch.clip.busy"
            Case "unreadableFileList" : Return value.Refusal = "exch.clip.filesUnread"
            Case "unconvertible" : Return value.Refusal = "exch.clip.pictureUnread"
            Case "ownerDidNotRender" : Return value.Refusal = If(hasList, "exch.clip.filesUnread", "exch.clip.pictureUnread")
            Case "overCap"
                Return value.Refusal = "" AndAlso formats.Any(Function(f) f("format").GetValue(Of String)() = value.Source AndAlso
                                                                          f("size").GetValue(Of Long)() > cap)
            Case Else : Return False
        End Select
    End Function
End Module
