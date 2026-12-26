Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Threading
Imports System.Threading.Tasks

' FILEDO-1051: the facts of a local file that only FileDO knows (who holds it; for a program or
' installer its version, architecture, signature, download mark and access). Commander only asks
' `filedo holders` and `filedo <file> info` and words the answers.
Public Module QuickViewProgramFacts

    Private Const MaxNames As Integer = 5

    Private ReadOnly ProgramExtensions As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase) From {
        ".exe", ".dll", ".sys", ".msi", ".msp", ".msix", ".appx", ".ocx", ".scr", ".cpl"
    }

    ' Only a file that exists on a local drive is asked: no folder, archive, network or virtual entry.
    Public Function IsAskable(data As QuickViewData) As Boolean
        If data Is Nothing Then Return False
        Select Case data.Kind
            Case QuickViewKind.Text, QuickViewKind.Hex, QuickViewKind.Picture, QuickViewKind.Zip,
                 QuickViewKind.Facts, QuickViewKind.Unreadable
            Case Else
                Return False
        End Select
        Return IsLocalPath(data.SourcePath)
    End Function

    Public Function IsLocalPath(filePath As String) As Boolean
        If String.IsNullOrWhiteSpace(filePath) OrElse QuickViewContent.IsVirtualPath(filePath) Then Return False
        If filePath.StartsWith("\\", StringComparison.Ordinal) Then Return False
        Try
            Dim root = Path.GetPathRoot(filePath)
            Return Not String.IsNullOrEmpty(root) AndAlso New DriveInfo(root).DriveType <> DriveType.Network
        Catch
            Return False
        End Try
    End Function

    Public Function BuildHoldersArgs(filePath As String) As String()
        Return New String() {"holders", filePath, "--json", "nohist"}
    End Function

    Public Function BuildInfoArgs(filePath As String) As String()
        Return New String() {filePath, "info", "--json", "nohist"}
    End Function

    ' The run's `data` object, from one result object or the last `result` line of an event stream.
    Private Function RunData(stdout As String) As JsonObject
        If String.IsNullOrWhiteSpace(stdout) Then Return Nothing
        Dim lines = stdout.Split({vbCrLf, vbLf, vbCr}, StringSplitOptions.RemoveEmptyEntries)
        For i = lines.Length - 1 To 0 Step -1
            Dim line = lines(i).Trim()
            If Not line.StartsWith("{", StringComparison.Ordinal) Then Continue For
            Try
                Dim obj = TryCast(JsonNode.Parse(line), JsonObject)
                If obj Is Nothing Then Continue For
                Dim kind = obj("kind")
                If kind IsNot Nothing Then
                    If kind.ToString() <> "result" Then Continue For
                    obj = TryCast(obj("data"), JsonObject)
                End If
                Return TryCast(obj?("data"), JsonObject)
            Catch
            End Try
        Next
        Return Nothing
    End Function

    Private Function Text(node As JsonNode) As String
        Return If(node Is Nothing, "", node.ToString())
    End Function

    Private Function Word(key As String, lang As String) As String
        Return CommanderText.T(key, lang)
    End Function

    Private Function Fact(labelKey As String, value As String, lang As String) As QuickViewFact
        Return New QuickViewFact(Word(labelKey, lang), value)
    End Function

    ' The "held by" row. An answer that did not arrive, or a partial one with no holder, is never "nobody".
    Public Function HoldersFacts(stdout As String, lang As String) As List(Of QuickViewFact)
        Dim value = Word("qv.prog.unknown", lang)
        Try
            Dim data = RunData(stdout)
            Dim list = TryCast(data?("holders"), JsonArray)
            If list IsNot Nothing Then
                Dim incomplete = Text(data("incomplete")).Equals("true", StringComparison.OrdinalIgnoreCase)
                Dim names = list.OfType(Of JsonObject)().
                    Select(Function(h) Text(h("name")) & " (PID " & Text(h("pid")) & ")").ToList()
                If names.Count > 0 Then
                    value = String.Join(", ", names.Take(MaxNames))
                    If names.Count > MaxNames Then value = String.Format(Word("qv.prog.more", lang), value, names.Count - MaxNames)
                    If incomplete Then value = String.Format(Word("qv.prog.partial", lang), value)
                ElseIf Not incomplete Then
                    value = Word("qv.prog.nobody", lang)
                End If
            End If
        Catch
        End Try
        Return New List(Of QuickViewFact) From {Fact("qv.facts.heldBy", value, lang)}
    End Function

    ' The program rows. Empty for a file FileDO does not see as a program or installer.
    Public Function InfoFacts(stdout As String, filePath As String, lang As String) As List(Of QuickViewFact)
        Dim facts As New List(Of QuickViewFact)()
        Try
            Dim data = RunData(stdout)
            If data Is Nothing OrElse data("type") Is Nothing Then
                If ProgramExtensions.Contains(Path.GetExtension(filePath)) Then
                    facts.Add(Fact("qv.facts.program", Word("qv.prog.unknown", lang), lang))
                End If
                Return facts
            End If
            Dim binary = TryCast(data("binary"), JsonObject)
            If binary Is Nothing Then Return facts

            Dim unread = binary("couldNotVerify") IsNot Nothing
            Dim missing = Word(If(unread, "qv.prog.unknown", "qv.prog.none"), lang)
            Dim version = Text(binary("fileVersion"))
            If version.Length = 0 Then version = Text(binary("productVersion"))
            facts.Add(Fact("qv.facts.version", If(version.Length > 0, version, missing), lang))
            Dim arch = Text(binary("architecture"))
            facts.Add(Fact("qv.facts.arch", If(arch.Length > 0, arch, missing), lang))

            Dim sig = TryCast(data("signature"), JsonObject)
            Dim state = Text(sig?("state"))
            Dim sigText = Word(If(state = "valid" OrElse state = "notValid" OrElse state = "notSigned",
                                  "qv.sig." & state, "qv.prog.unknown"), lang)
            Dim signer = Text(sig?("signer"))
            If signer.Length > 0 Then sigText &= " - " & signer
            facts.Add(Fact("qv.facts.signature", sigText, lang))

            facts.Add(Fact("qv.facts.mark", MarkText(TryCast(data("downloadMark"), JsonObject), lang), lang))

            Dim access = TryCast(data("access"), JsonObject)
            facts.Add(Fact("qv.facts.canRead", AccountsText(access, "read", "readMore", lang), lang))
            facts.Add(Fact("qv.facts.canChange", AccountsText(access, "change", "changeMore", lang), lang))
        Catch
            facts.Add(Fact("qv.facts.program", Word("qv.prog.unknown", lang), lang))
        End Try
        Return facts
    End Function

    Private Function MarkText(mark As JsonObject, lang As String) As String
        If mark Is Nothing OrElse mark("couldNotVerify") IsNot Nothing Then Return Word("qv.prog.unknown", lang)
        If Not Text(mark("present")).Equals("true", StringComparison.OrdinalIgnoreCase) Then Return Word("qv.mark.no", lang)
        Dim zone As Integer
        If Integer.TryParse(Text(mark("zoneId")), zone) AndAlso zone >= 0 AndAlso zone <= 4 Then
            Return Word("qv.mark.zone" & zone.ToString(Globalization.CultureInfo.InvariantCulture), lang)
        End If
        Return Word("qv.mark.yes", lang)
    End Function

    Private Function AccountsText(access As JsonObject, key As String, moreKey As String, lang As String) As String
        Dim list = TryCast(access?(key), JsonArray)
        If list Is Nothing OrElse access("couldNotVerify") IsNot Nothing Then Return Word("qv.prog.unknown", lang)
        If list.Count = 0 Then Return Word("qv.prog.none", lang)
        Dim value = String.Join(", ", list.Select(Function(n) Text(n)))
        Dim more As Integer
        If Integer.TryParse(Text(access(moreKey)), more) AndAlso more > 0 Then
            value = String.Format(Word("qv.prog.more", lang), value, more)
        End If
        Return value
    End Function

    Public Function ReadingFacts(lang As String) As List(Of QuickViewFact)
        Return New List(Of QuickViewFact) From {Fact("qv.facts.heldBy", Word("qv.prog.reading", lang), lang)}
    End Function

    ' Asks FileDO off the UI thread; Nothing when cancelled. The two runs are one after the other,
    ' so `holders` never names the `info` run as a holder.
    Public Async Function LoadAsync(fileDoExe As String, filePath As String, lang As String,
                                    cancel As CancellationToken) As Task(Of List(Of QuickViewFact))
        Dim holders = Await RunAsync(fileDoExe, BuildHoldersArgs(filePath), cancel).ConfigureAwait(False)
        If cancel.IsCancellationRequested Then Return Nothing
        Dim info = Await RunAsync(fileDoExe, BuildInfoArgs(filePath), cancel).ConfigureAwait(False)
        If cancel.IsCancellationRequested Then Return Nothing
        Dim facts = HoldersFacts(holders, lang)
        facts.AddRange(InfoFacts(info, filePath, lang))
        Return facts
    End Function

    ' Standard output of one FileDO run, "" when it could not run or was cancelled. A non-zero exit
    ' still carries an answer (holders: "could not verify").
    Private Async Function RunAsync(fileDoExe As String, args As String(), cancel As CancellationToken) As Task(Of String)
        If cancel.IsCancellationRequested OrElse String.IsNullOrWhiteSpace(fileDoExe) OrElse Not File.Exists(fileDoExe) Then Return ""
        Dim psi As New ProcessStartInfo With {
            .FileName = fileDoExe,
            .UseShellExecute = False,
            .CreateNoWindow = True,
            .RedirectStandardOutput = True,
            .RedirectStandardError = True,
            .StandardOutputEncoding = Encoding.UTF8,
            .StandardErrorEncoding = Encoding.UTF8
        }
        For Each arg In args
            psi.ArgumentList.Add(arg)
        Next
        Try
            Using proc = Process.Start(psi)
                If proc Is Nothing Then Return ""
                Using reg = cancel.Register(Sub()
                                                Try
                                                    If Not proc.HasExited Then proc.Kill(True)
                                                Catch
                                                End Try
                                            End Sub)
                    Dim stdoutTask = proc.StandardOutput.ReadToEndAsync()
                    Dim stderrTask = proc.StandardError.ReadToEndAsync()
                    Await proc.WaitForExitAsync(cancel).ConfigureAwait(False)
                    Dim stdout = Await stdoutTask.ConfigureAwait(False)
                    Dim unusedErr = Await stderrTask.ConfigureAwait(False)
                    Return stdout
                End Using
            End Using
        Catch
            Return ""
        End Try
    End Function

End Module
