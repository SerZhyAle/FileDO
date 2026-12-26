Option Strict On
Option Explicit On
Option Infer On

Imports System.Text.Json
Imports System.Text.Json.Nodes

' FileDO Commander's remote verb manifest (FILEDO-0787, REMOTE-CONTROL 0.25): the embedded
' commander-commands.json and the local read-only "commands --json [--lang <tag>]" listing. Read-only:
' no settings are written, no window opens. Unknown JSON members (such as titles) are ignored by a reader
' that does not know them.
Friend Module CommanderManifest

    Public Const ResourceName As String = "FileDOCommander.commander-commands.json"

    Private ReadOnly Langs As String() = {"en", "ru", "uk", "de", "fr"}

    ' args(0) is "commands". Prints the manifest (or the readable list) and answers the exit code:
    ' 0 printed, 10 unknown option or a --lang without its tag, 1 the embedded copy is missing.
    Public Function Run(args As String()) As Integer
        Dim wantJson = False
        Dim lang = "en"
        Dim i = 1
        While i < args.Length
            Dim a = If(args(i), "")
            If String.Equals(a, "--json", StringComparison.OrdinalIgnoreCase) Then
                wantJson = True
            ElseIf String.Equals(a, "--lang", StringComparison.OrdinalIgnoreCase) Then
                i += 1
                If i >= args.Length OrElse String.IsNullOrWhiteSpace(args(i)) Then
                    Console.Error.WriteLine("commands: --lang needs a language tag (such as en, ru, uk).")
                    Return 10
                End If
                lang = args(i)
            Else
                Console.Error.WriteLine("commands: unknown option " & a & ".")
                Return 10
            End If
            i += 1
        End While
        If Not wantJson Then
            PrintReadable(lang)
            Return 0
        End If
        Dim json = ManifestJson(lang)
        If json Is Nothing Then
            Console.Error.WriteLine("commands: the embedded manifest is missing or unreadable.")
            Return 1
        End If
        Console.Write(json)
        Return 0
    End Function

    ' The embedded manifest text with remote.title and argument titles in lang (English fallback).
    ' Nothing when the resource is missing or unreadable. English is the embedded copy itself.
    Public Function ManifestJson(lang As String) As String
        Dim raw = ReadEmbedded()
        If raw Is Nothing Then Return Nothing
        Dim tag = NormalizeLang(lang)
        If tag = "en" Then Return raw
        Try
            Dim root = TryCast(JsonNode.Parse(raw), JsonObject)
            Dim list = TryCast(If(root Is Nothing, Nothing, root("commands")), JsonArray)
            If root Is Nothing OrElse list Is Nothing Then Return Nothing
            For Each item In list
                Dim cmd = TryCast(item, JsonObject)
                If cmd Is Nothing Then Continue For
                Dim titles = TryCast(cmd("titles"), JsonObject)
                Dim remote = TryCast(cmd("remote"), JsonObject)
                Dim picked = PickTitle(titles, tag)
                If picked IsNot Nothing AndAlso remote IsNot Nothing Then remote("title") = JsonValue.Create(picked)
                Dim argList = TryCast(cmd("args"), JsonArray)
                If argList IsNot Nothing Then
                    For Each argItem In argList
                        Dim arg = TryCast(argItem, JsonObject)
                        If arg Is Nothing Then Continue For
                        Dim argPicked = PickTitle(TryCast(arg("titles"), JsonObject), tag)
                        If argPicked IsNot Nothing Then arg("title") = JsonValue.Create(argPicked)
                    Next
                End If
            Next
            Return root.ToJsonString(New JsonSerializerOptions With {.Encoder = System.Text.Encodings.Web.JavaScriptEncoder.UnsafeRelaxedJsonEscaping})
        Catch ex As JsonException
            Return Nothing
        End Try
    End Function

    ' A language tag to one of the five (ru-RU to ru); anything else is English.
    Public Function NormalizeLang(lang As String) As String
        Dim tag = If(lang, "").Trim().ToLowerInvariant().Replace("_"c, "-"c)
        Dim dash = tag.IndexOf("-"c)
        If dash >= 0 Then tag = tag.Substring(0, dash)
        If Langs.Contains(tag) Then Return tag
        Return "en"
    End Function

    Private Function PickTitle(titles As JsonObject, tag As String) As String
        If titles Is Nothing Then Return Nothing
        For Each candidate In {tag, "en"}
            Dim value = TryCast(titles(candidate), JsonValue)
            If value Is Nothing Then Continue For
            Try
                Dim s = value.GetValue(Of String)()
                If Not String.IsNullOrWhiteSpace(s) Then Return s
            Catch ex As InvalidOperationException
            End Try
        Next
        Return Nothing
    End Function

    Private Function ReadEmbedded() As String
        Try
            Using stream = GetType(CommanderManifest).Assembly.GetManifestResourceStream(ResourceName)
                If stream Is Nothing Then Return Nothing
                Using reader As New IO.StreamReader(stream, Text.Encoding.UTF8)
                    Return reader.ReadToEnd()
                End Using
            End Using
        Catch ex As IO.IOException
            Return Nothing
        End Try
    End Function

    Private Sub PrintReadable(lang As String)
        Dim json = ManifestJson(lang)
        If json Is Nothing Then
            Console.WriteLine("commands: the embedded manifest is missing or unreadable.")
            Return
        End If
        Try
            Using doc = JsonDocument.Parse(json)
                For Each cmd In doc.RootElement.GetProperty("commands").EnumerateArray()
                    Console.WriteLine(cmd.GetProperty("name").GetString() & " - " &
                                      cmd.GetProperty("remote").GetProperty("title").GetString())
                Next
            End Using
        Catch ex As JsonException
            Console.WriteLine("commands: the embedded manifest is unreadable.")
        End Try
    End Sub

End Module
