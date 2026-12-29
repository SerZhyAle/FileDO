Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json
Imports System.Threading

' The shared clipboard and commands in filedo_commander.exe --selftest (FILEDO-0455, FILEDO-0787). Static rows:
' CLIPBOARD-GUARD's order of kinds and its privacy refusal, a text value out and back through the kit's stand-in,
' a file value saved into the panel's folder, the words for every clipboard outcome, a command to a fake device
' answered, a command it did not declare refused unsent, the embedded Commander manifest (parsing, commands --json
' in English and another language), taking commands off by default and refused with the contract's NotPermitted
' while off, and with it on a declared command run without duplicate logging (Sza.ExchangeKit owns the log), beside the
' status and exchange status answers (the four rule-29 members). With the exchange lab's test server a text goes out
' on the account and is read back equal.
Friend Module SelfTestExchangeShare

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub CheckStatic(root As String)
        Dim folder = Path.Combine(root, "exchange-share")
        Directory.CreateDirectory(folder)
        Dim one = Path.Combine(folder, "one.txt")
        File.WriteAllText(one, "one")

        ' CLIPBOARD-GUARD amendment S: one file, then a picture, then text; the first kind present decides.
        Dim fileWins = ExchangeClipboard.Choose({one}, {1, 2}, "text", False)
        Dim pictureWins = ExchangeClipboard.Choose(Nothing, {1, 2}, "text", False)
        Dim textLast = ExchangeClipboard.Choose(Nothing, Nothing, "text", False)
        Dim unreadPicture = ExchangeClipboard.Choose(Nothing, Array.Empty(Of Byte)(), "text", False)
        Check("exch:clip-order", fileWins.Kind = ExchangeKitClipboardKind.File AndAlso pictureWins.Kind = ExchangeKitClipboardKind.Image AndAlso
              textLast.Kind = ExchangeKitClipboardKind.Text AndAlso unreadPicture.Refusal = "exch.clip.pictureUnread",
              fileWins.Kind.ToString() & "," & pictureWins.Kind.ToString() & "," & textLast.Kind.ToString() & "," & unreadPicture.Refusal)
        Dim two = ExchangeClipboard.Choose({one, one}, Nothing, "", False)
        Dim none = ExchangeClipboard.Choose(Nothing, Nothing, "", False)
        Dim secret = ExchangeClipboard.Choose(Nothing, Nothing, "hunter2", True)
        Check("exch:clip-refusals", two.Refusal = "exch.clip.oneFile" AndAlso none.Refusal = "exch.clip.nothing" AndAlso
              secret.Refusal = "exch.clip.private" AndAlso secret.Kind = ExchangeKitClipboardKind.None)

        ' CLIPBOARD-GUARD's read-order vectors (0.13 items S, U, V), where the contracts catalog is on this PC
        If File.Exists(ClipboardVectors.ReadOrderPath) Then
            Dim cases = 0
            Dim wrong = ClipboardVectors.Run(File.ReadAllText(ClipboardVectors.ReadOrderPath), Path.Combine(folder, "read-order"), cases)
            Check("exch:clip-read-order", cases > 0 AndAlso wrong.Count = 0, cases.ToString() & " cases; " & String.Join("; ", wrong))
        Else
            Check("exch:clip-read-order", True, "skipped: " & ClipboardVectors.ReadOrderPath & " is not on this PC")
        End If

        ' a 1x1 24-bit DIB becomes a PNG; a block that is no bitmap does not
        Dim dib(43) As Byte
        dib(0) = 40
        dib(4) = 1
        dib(8) = 1
        dib(12) = 1
        dib(14) = 24
        Check("exch:clip-dib-to-png", ExchangeClipboard.DibAsPng(dib) IsNot Nothing AndAlso ExchangeClipboard.DibAsPng(New Byte(43) {}) Is Nothing)

        ' CLIPBOARD-GUARD item N: the read leaves the calling thread on a dedicated STA reader, and an owner
        ' that does not render within the bound is abandoned with the plain sentence; a quick one is read whole.
        Dim quickClock = Diagnostics.Stopwatch.StartNew()
        Dim quick = ExchangeClipboard.ReadBounded(TimeSpan.FromSeconds(3), Function() New FakeBoundedClipboard(0))
        Dim slowClock = Diagnostics.Stopwatch.StartNew()
        Dim slow = ExchangeClipboard.ReadBounded(TimeSpan.FromMilliseconds(400), Function() New FakeBoundedClipboard(30000))
        Check("exch:clip-read-bound",
              quick.Refusal = "" AndAlso quick.Kind = ExchangeKitClipboardKind.Image AndAlso quick.Source = "PNG" AndAlso quickClock.ElapsedMilliseconds < 3000 AndAlso
              slow.Refusal = "exch.clip.noAnswer" AndAlso slowClock.ElapsedMilliseconds >= 400 AndAlso slowClock.ElapsedMilliseconds < 3000 AndAlso
              ExchangeTexts.T("exch.clip.noAnswer", "en") <> "exch.clip.noAnswer",
              "quick " & quick.Kind.ToString() & "/" & quick.Source & " " & quickClock.ElapsedMilliseconds & " ms; " &
              "slow " & slow.Refusal & " " & slowClock.ElapsedMilliseconds & " ms")

        ' a text goes out and comes back equal through the kit's stand-in; a private value never reaches it
        Dim stored As ClipboardValue = Nothing
        Dim reached = 0
        ExchangeClipboard.SendForTest = Function(v)
                                            reached += 1
                                            stored = v
                                            Return Task.FromResult(ResultOf(ExchangeKitClipboardOutcome.Done, ExchangeKitClipboardKind.Text, v.Text, ""))
                                        End Function
        ExchangeClipboard.TakeForTest = Function(f) Task.FromResult(ResultOf(ExchangeKitClipboardOutcome.Done, stored.Kind, stored.Text, ""))
        Try
            Dim sent = ExchangeClipboard.SendAsync(ExchangeClipboard.Choose(Nothing, Nothing, "línea 1" & vbCrLf & "строка 2", False), "en").GetAwaiter().GetResult()
            Dim back = ExchangeClipboard.TakeAsync(folder, "en").GetAwaiter().GetResult()
            Check("exch:clip-text-round-trip", sent.Done AndAlso back.Done AndAlso back.Received.Text = "línea 1" & vbCrLf & "строка 2", back.Text)
            Dim refused = ExchangeClipboard.SendAsync(secret, "en").GetAwaiter().GetResult()
            Check("exch:clip-private-not-sent", Not refused.Done AndAlso reached = 1, reached.ToString())

            ' a file value lands in the folder handed over (the active panel's), named as sent
            Dim landed = Path.Combine(folder, "from-phone.txt")
            ExchangeClipboard.TakeForTest = Function(f)
                                                File.WriteAllText(Path.Combine(f, "from-phone.txt"), "x")
                                                Return Task.FromResult(ResultOf(ExchangeKitClipboardOutcome.Done, ExchangeKitClipboardKind.File, "", Path.Combine(f, "from-phone.txt")))
                                            End Function
            Dim taken = ExchangeClipboard.TakeAsync(folder, "en").GetAwaiter().GetResult()
            Check("exch:clip-file-into-panel-folder", taken.Done AndAlso File.Exists(landed) AndAlso taken.Text.Contains("from-phone.txt"), taken.Text)
        Finally
            ExchangeClipboard.SendForTest = Nothing
            ExchangeClipboard.TakeForTest = Nothing
        End Try

        Dim outcomes = [Enum].GetValues(Of ExchangeKitClipboardOutcome)().Where(Function(o) o <> ExchangeKitClipboardOutcome.Done)
        Dim unworded = outcomes.Where(Function(o)
                                          Dim w = ExchangeClipboard.OutcomeText(ResultOf(o, ExchangeKitClipboardKind.None, "", ""), "en")
                                          Return w = "" OrElse w.StartsWith("exch.", StringComparison.Ordinal) OrElse w = ExchangeTexts.T("exch.clip.sent", "en")
                                      End Function).ToList()
        Check("exch:clip-outcome-words", unworded.Count = 0, String.Join(",", unworded))

        ' sending a command: a fake device answers; a command it did not declare is never sent
        Dim asked As New List(Of String)()
        ExchangeCommands.RunForTest = Function(d, n, a)
                                          asked.Add(n)
                                          Return Task.FromResult(CommandResultOf(ExchangeKitCommandStatus.Done, "{""version"":""9.9""}"))
                                      End Function
        Try
            Dim answered = ExchangeCommands.RunNamedAsync("dev-1", "Phone", "version", "{}", {"version"}, "en").GetAwaiter().GetResult()
            Check("exch:cmd-fake-device-answers", answered.Sent AndAlso answered.Done AndAlso answered.Text.Contains("9.9"), answered.Text)
            Dim refusedCmd = ExchangeCommands.RunNamedAsync("dev-1", "Phone", "wipe", "{}", {"version"}, "en").GetAwaiter().GetResult()
            Check("exch:cmd-undeclared-not-sent", Not refusedCmd.Sent AndAlso asked.Count = 1 AndAlso
                  refusedCmd.Text = String.Format(ExchangeTexts.T("exch.cmd.undeclared", "en"), "Phone"), refusedCmd.Text)
        Finally
            ExchangeCommands.RunForTest = Nothing
        End Try
        Dim statuses = [Enum].GetValues(Of ExchangeKitCommandStatus)().Select(Function(s) ExchangeCommands.AnswerText(CommandResultOf(s, ""), "Phone", "en")).ToList()
        Check("exch:cmd-answer-words", statuses.Distinct().Count() = statuses.Count AndAlso statuses.All(Function(w) Not w.StartsWith("exch.", StringComparison.Ordinal)),
              String.Join(" | ", statuses))

        ' taking commands: declared verbs, off by default (the scratch HKCU key is fresh), refused while off.
        ' Sza.ExchangeKit.ExchangeCommandLogFile owns entries\<entryId>\remote-commands.log, so AnswerNamed writes no duplicate line.
        Dim verbs = String.Join(",", ExchangeCommands.Declared("1.0", Nothing).Select(Function(c) c.Name & ":" & c.ConfirmOnDevice.ToString()))
        Check("exch:take-declared", verbs = "version:False,status:False,exchange status:False,open-folder:True", verbs)
        Dim log = ExchangeCommands.LogPath()
        Dim entryLog = ExchangeCommands.LogPath("entry-1")
        Dim expectedEntryLog = Path.Combine(CommanderExchange.SecretsDirectory(), ExternalControlStore.EntriesFolderName, "entry-1", ExchangeCommands.LogName)
        If File.Exists(log) Then File.Delete(log)
        If File.Exists(entryLog) Then File.Delete(entryLog)
        Check("exch:take-off-by-default", Not ExchangeCommands.TakesCommands())
        Dim opened As New List(Of String)()
        Dim open = Function(p As String)
                       opened.Add(p)
                       Return True
                   End Function
        Dim offReply = ExchangeCommands.AnswerNamed("version", "{}", "Phone", "1.0", open)
        Check("exch:take-off-refuses", IsNotPermitted(offReply) AndAlso opened.Count = 0, ReplyText(offReply))
        Try
            ExchangeCommands.SetTakesCommands(True)
            Dim onReply = ExchangeCommands.AnswerNamed("open-folder", "{""path"":" & Text.Json.JsonSerializer.Serialize(folder) & "}", "Phone", "1.0", open)
            Dim undeclared = ExchangeCommands.AnswerNamed("wipe", "{}", "Phone", "1.0", open)
            Dim described = RemoteControlLogWriter.Describe(New RemoteControlLogEntry(
                DateTimeOffset.UtcNow, "Phone", "dev-1", True, "open-folder", "reads-user-data",
                New String() {"path"}, 0, 1, "done", "", 0, ""))
            Check("exch:take-on-runs-and-logs", Not IsNotPermitted(onReply) AndAlso opened.SequenceEqual({folder}) AndAlso IsNotPermitted(undeclared) AndAlso
                  Not File.Exists(log) AndAlso Not File.Exists(entryLog) AndAlso
                  String.Equals(entryLog, expectedEntryLog, StringComparison.OrdinalIgnoreCase) AndAlso
                  described.Contains(" | verb=open-folder | ") AndAlso Not described.Contains(folder),
                  "logExists=" & File.Exists(log) & " entryLog=" & entryLog & " described=" & described)
            ' FILEDO-0787: the embedded manifest, commands --json, and the status answers.
            Dim manifestEn = CommanderManifest.ManifestJson("en")
            Dim manifestBad = ManifestProblem(If(manifestEn, ""))
            Check("exch:manifest-verbs", manifestBad = "", If(manifestEn Is Nothing, "(missing)", manifestBad))
            Dim manifestRu = CommanderManifest.ManifestJson("ru")
            Check("exch:manifest-lang-ru", manifestEn IsNot Nothing AndAlso manifestRu IsNot Nothing AndAlso
                  manifestRu <> manifestEn AndAlso TitlesLocalized(manifestEn, manifestRu),
                  "en " & If(manifestEn Is Nothing, -1, manifestEn.Length) & ", ru " & If(manifestRu Is Nothing, -1, manifestRu.Length))
            Dim commandsProblem = CommandsJsonOk(manifestEn)
            Check("exch:commands-json", commandsProblem = "", commandsProblem)
            Dim statusReply = ExchangeCommands.AnswerNamed("status", "{}", "Phone", "1.0", open)
            Dim statusData = ReplyDataJson(statusReply)
            Check("exch:take-status", ReplyStatusName(statusReply) = "Done" AndAlso StatusShapeOk(statusData), If(statusData, "(none)"))
            Dim exchangeReply = ExchangeCommands.AnswerNamed("exchange status", "{}", "Phone", "1.0", open)
            Dim exchangeData = ReplyDataJson(exchangeReply)
            Check("exch:take-exchange-status", ReplyStatusName(exchangeReply) = "Done" AndAlso ExchangeShapeOk(exchangeData), If(exchangeData, "(none)"))
        Finally
            ExchangeCommands.SetTakesCommands(False)
        End Try
        Check("exch:take-texts", ExchangeTexts.Missing().Count = 0 AndAlso
              {"exch.clip.send", "exch.clip.take", "exch.cmd.take", "exch.cmd.open"}.All(Function(k) Not ExchangeTexts.T(k, "en").ToLowerInvariant().Contains("server")))
    End Sub

    ' With the exchange lab's test server, signed in: a text goes out on the account and is read back equal.
    Friend Sub CheckWithServer(folder As String)
        Dim text = "FILEDO-0455 " & Guid.NewGuid().ToString("N")
        Dim sent = ExchangeClipboard.SendAsync(ExchangeClipboard.Choose(Nothing, Nothing, text, False), "en").GetAwaiter().GetResult()
        Dim back = ExchangeClipboard.TakeAsync(folder, "en").GetAwaiter().GetResult()
        Check("exch:server-clip-round-trip", sent.Done AndAlso back.Done AndAlso back.Received IsNot Nothing AndAlso back.Received.Text = text,
              sent.Text & " / " & back.Text)
    End Sub

    Private Function IsNotPermitted(reply As ExchangeKitCommandReply) As Boolean
        Return ReplyText(reply) = ReplyText(ExchangeKitCommandReply.NotPermitted())
    End Function

    ' The reply's answer as JSON (the kit keeps the reply's field internal).
    Private Function ReplyText(reply As ExchangeKitCommandReply) As String
        If reply Is Nothing Then Return "(none)"
        Dim answer = reply.GetType().GetField("Answer", Reflection.BindingFlags.Instance Or Reflection.BindingFlags.Public Or Reflection.BindingFlags.NonPublic)?.GetValue(reply)
        If answer Is Nothing Then Return "(no answer)"
        Return System.Text.Json.JsonSerializer.Serialize(answer, answer.GetType())
    End Function

    ' The reply's status token (the kit keeps the reply's field internal).
    Private Function ReplyStatusName(reply As ExchangeKitCommandReply) As String
        If reply Is Nothing Then Return "(none)"
        Dim answer = reply.GetType().GetField("Answer", Reflection.BindingFlags.Instance Or Reflection.BindingFlags.Public Or Reflection.BindingFlags.NonPublic)?.GetValue(reply)
        If answer Is Nothing Then Return "(no answer)"
        Dim status = answer.GetType().GetProperty("Status")?.GetValue(answer)
        If status Is Nothing Then Return "(no status)"
        Return status.ToString()
    End Function

    ' The reply's data object text, or Nothing.
    Private Function ReplyDataJson(reply As ExchangeKitCommandReply) As String
        If reply Is Nothing Then Return Nothing
        Dim answer = reply.GetType().GetField("Answer", Reflection.BindingFlags.Instance Or Reflection.BindingFlags.Public Or Reflection.BindingFlags.NonPublic)?.GetValue(reply)
        If answer Is Nothing Then Return Nothing
        Return TryCast(answer.GetType().GetProperty("DataJson")?.GetValue(answer), String)
    End Function

    ' "" when the embedded manifest declares the five verbs with their contract members, else the reason.
    Private Function ManifestProblem(json As String) As String
        If String.IsNullOrEmpty(json) Then Return "the embedded manifest is missing"
        Try
            Using doc = JsonDocument.Parse(json)
                Dim list = doc.RootElement.GetProperty("commands")
                Dim names As New List(Of String)()
                For Each cmd In list.EnumerateArray()
                    names.Add(cmd.GetProperty("name").GetString())
                Next
                Dim want As String() = {"commands", "version", "status", "exchange status", "open-folder"}
                If Not names.SequenceEqual(want) Then Return "commands are [" & String.Join(",", names) & "]"
                For Each cmd In list.EnumerateArray()
                    Dim name = cmd.GetProperty("name").GetString()
                    Dim remote = cmd.GetProperty("remote")
                    Dim confirm = remote.GetProperty("confirm").GetString()
                    If String.IsNullOrWhiteSpace(remote.GetProperty("title").GetString()) Then Return name & " has no remote title"
                    If String.IsNullOrWhiteSpace(cmd.GetProperty("titles").GetProperty("en").GetString()) Then Return name & " has no English title"
                    If name = "open-folder" Then
                        If cmd.GetProperty("risk").GetString() <> "reads-user-data" Then Return "open-folder risk is not reads-user-data"
                        If confirm <> "device" Then Return "open-folder confirm is not device"
                        Dim argList = cmd.GetProperty("args")
                        If argList.GetArrayLength() <> 1 Then Return "open-folder args are not one"
                        Dim arg = argList(0)
                        If arg.GetProperty("name").GetString() <> "path" Then Return "open-folder arg is not path"
                        If Not arg.GetProperty("required").GetBoolean() Then Return "open-folder path arg is not required"
                        If String.IsNullOrWhiteSpace(arg.GetProperty("title").GetString()) Then Return "open-folder path arg has no title"
                    Else
                        If confirm <> "grant" Then Return name & " confirm is not grant"
                    End If
                    If name = "commands" Then
                        If Not cmd.GetProperty("args").EnumerateArray().Any(Function(a) a.GetProperty("name").GetString() = "lang") Then Return "commands has no lang arg"
                    End If
                    If name = "exchange status" Then
                        Dim returns As New List(Of String)()
                        For Each r In cmd.GetProperty("returns").EnumerateArray()
                            returns.Add(r.GetProperty("name").GetString() & ":" & r.GetProperty("kind").GetString())
                        Next
                        Dim wantReturns As String() = {"connected:bool", "server:string", "since:string", "functions:string"}
                        If Not returns.SequenceEqual(wantReturns) Then Return "exchange status returns [" & String.Join(",", returns) & "]"
                    End If
                Next
                Return ""
            End Using
        Catch ex As Exception When TypeOf ex Is JsonException OrElse TypeOf ex Is Collections.Generic.KeyNotFoundException OrElse
            TypeOf ex Is InvalidOperationException
            Return "the embedded manifest has an unreadable shape: " & ex.Message
        End Try
    End Function

    ' True when every command's remote title differs between the two manifest texts.
    Private Function TitlesLocalized(enJson As String, ruJson As String) As Boolean
        Try
            Using enDoc = JsonDocument.Parse(enJson)
                Using ruDoc = JsonDocument.Parse(ruJson)
                    Dim enCmds = enDoc.RootElement.GetProperty("commands").EnumerateArray().ToList()
                    Dim ruCmds = ruDoc.RootElement.GetProperty("commands").EnumerateArray().ToList()
                    If enCmds.Count = 0 OrElse enCmds.Count <> ruCmds.Count Then Return False
                    For i = 0 To enCmds.Count - 1
                        If enCmds(i).GetProperty("remote").GetProperty("title").GetString() = ruCmds(i).GetProperty("remote").GetProperty("title").GetString() Then Return False
                    Next
                    Return True
                End Using
            End Using
        Catch ex As JsonException
            Return False
        End Try
    End Function

    ' "" when commands --json prints the embedded copy and --lang ru a localized one, else the reason.
    Private Function CommandsJsonOk(expected As String) As String
        If expected Is Nothing Then Return "no manifest to compare"
        Dim saved = Console.Out
        Dim sw As New IO.StringWriter()
        Dim code = -1
        Try
            Console.SetOut(sw)
            code = CommanderManifest.Run({"commands", "--json"})
        Finally
            Console.SetOut(saved)
        End Try
        If code <> 0 Then Return "exit " & code.ToString()
        If sw.ToString() <> expected Then Return "printed " & sw.ToString().Length & " chars, embedded " & expected.Length
        Dim swRu As New IO.StringWriter()
        Dim codeRu = -1
        Try
            Console.SetOut(swRu)
            codeRu = CommanderManifest.Run({"commands", "--json", "--lang", "ru"})
        Finally
            Console.SetOut(saved)
        End Try
        If codeRu <> 0 Then Return "ru exit " & codeRu.ToString()
        If Not TitlesLocalized(expected, swRu.ToString()) Then Return "ru titles are not localized"
        Return ""
    End Function

    Private Function StatusShapeOk(dataJson As String) As Boolean
        If String.IsNullOrEmpty(dataJson) Then Return False
        Try
            Using doc = JsonDocument.Parse(dataJson)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object Then Return False
                Dim product, version, listening As JsonElement
                Return root.TryGetProperty("product", product) AndAlso product.ValueKind = JsonValueKind.String AndAlso
                    root.TryGetProperty("version", version) AndAlso version.GetString() = "1.0" AndAlso
                    root.TryGetProperty("listening", listening) AndAlso listening.ValueKind = JsonValueKind.True
            End Using
        Catch ex As JsonException
            Return False
        End Try
    End Function

    Private Function ExchangeShapeOk(dataJson As String) As Boolean
        If String.IsNullOrEmpty(dataJson) Then Return False
        Try
            Using doc = JsonDocument.Parse(dataJson)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object Then Return False
                Dim connected, server, since, functions As JsonElement
                Return root.TryGetProperty("connected", connected) AndAlso connected.ValueKind = JsonValueKind.False AndAlso
                    root.TryGetProperty("server", server) AndAlso server.ValueKind = JsonValueKind.String AndAlso
                    root.TryGetProperty("since", since) AndAlso since.ValueKind = JsonValueKind.String AndAlso
                    root.TryGetProperty("functions", functions) AndAlso functions.ValueKind = JsonValueKind.String AndAlso
                    functions.GetString() = "commands"
            End Using
        Catch ex As JsonException
            Return False
        End Try
    End Function

    Private Function ResultOf(outcome As ExchangeKitClipboardOutcome, kind As ExchangeKitClipboardKind, text As String, filePath As String) As ExchangeKitClipboardResult
        Return Build(Of ExchangeKitClipboardResult)(New Dictionary(Of String, Object) From {
            {"Outcome", outcome}, {"Kind", kind}, {"Text", text}, {"FilePath", filePath}, {"SourceDeviceName", "Phone"}})
    End Function

    Private Function CommandResultOf(status As ExchangeKitCommandStatus, data As String) As ExchangeKitCommandResult
        Return Build(Of ExchangeKitCommandResult)(New Dictionary(Of String, Object) From {{"Status", status}, {"DataJson", data}})
    End Function

    ' The kit's result types have no public constructor: the self-test builds one and sets its properties.
    Private Function Build(Of T As Class)(values As Dictionary(Of String, Object)) As T
        Dim made = CType(Runtime.CompilerServices.RuntimeHelpers.GetUninitializedObject(GetType(T)), T)
        For Each pair In values
            Dim p = GetType(T).GetProperty(pair.Key)
            Dim setter = p?.GetSetMethod(True)
            If setter IsNot Nothing Then
                setter.Invoke(made, {pair.Value})
            Else
                Dim field = GetType(T).GetField("_" & pair.Key, Reflection.BindingFlags.Instance Or Reflection.BindingFlags.NonPublic)
                field?.SetValue(made, pair.Value)
            End If
        Next
        Return made
    End Function

    ' A clipboard for the bound row: one whose owner renders at once, and one that never answers within any
    ' bound (Windows releases such an owner after about 30 s, research R1 of CLIPBOARD-GUARD item N).
    Private NotInheritable Class FakeBoundedClipboard
        Implements IClipboardSource

        Private ReadOnly _renderMs As Integer

        Public Sub New(renderMs As Integer)
            _renderMs = renderMs
        End Sub

        Public ReadOnly Property Sensitive As Boolean Implements IClipboardSource.Sensitive
            Get
                Return False
            End Get
        End Property

        Public Function Has(format As String) As Boolean Implements IClipboardSource.Has
            Return format = "PNG"
        End Function

        Public Function FileList() As IList(Of String) Implements IClipboardSource.FileList
            Return Nothing
        End Function

        Public Function Picture(format As String) As Byte() Implements IClipboardSource.Picture
            If _renderMs > 0 Then
                Thread.Sleep(_renderMs)
                Return Nothing
            End If
            Return New Byte() {1}
        End Function

        Public Function Text() As String Implements IClipboardSource.Text
            Return ""
        End Function
    End Class
End Module
