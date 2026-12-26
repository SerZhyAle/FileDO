Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text.Json
Imports System.Threading.Tasks

' The File Info card's own block for a program or an installer (FILEDO-1050):
' version, architecture, signature, download mark, access and who uses the
' file. The event channel carries numbers only, so the window asks filedo.exe
' for the `data` of an `info` answer and of a `holders` answer.
Public NotInheritable Class FileFactLine
    Public ReadOnly Property Text As String
    Public ReadOnly Property Role As String

    Public Sub New(text As String, Optional role As String = "TextPrimary")
        Me.Text = text
        Me.Role = role
    End Sub
End Class

Public NotInheritable Class FileFacts

    Private Const AskTimeoutMs As Integer = 20000
    Private Const HoldersNamed As Integer = 10

    Public Property InfoJson As String = ""
    Public Property HoldersJson As String = ""

    ' Nothing when the target is not one the card has facts for. A failed
    ' holders question leaves HoldersJson empty: "could not verify".
    Public Shared Async Function LoadAsync(target As String) As Task(Of FileFacts)
        If String.IsNullOrWhiteSpace(target) Then Return Nothing
        Return Await Task.Run(
            Function() As FileFacts
                Try
                    Dim path = If(System.IO.Path.IsPathRooted(target), target,
                                  System.IO.Path.Combine(CliRunner.GetAppDataDir(), target))
                    If Not File.Exists(path) Then Return Nothing
                    Dim facts As New FileFacts With {.InfoJson = Ask(New String() {"--no-history", "--json", target, "info"})}
                    If Not facts.HasProgramFacts() Then Return Nothing
                    facts.HoldersJson = Ask(New String() {"--no-history", "--json", "holders", target})
                    Return facts
                Catch ex As Exception
                    ShellLog.Write("read the file facts", ex)
                    Return Nothing
                End Try
            End Function)
    End Function

    ' The answer is the last JSON line on stdout; "" when there is none.
    Private Shared Function Ask(args As String()) As String
        Try
            Using p As New Process With {.StartInfo = CliRunner.NewStartInfo(
                    CliRunner.LocateCLI(), ArgQuoting.JoinArgs(args), CliRunner.GetAppDataDir(), False)}
                p.Start()
                ChildJob.Assign(p)
                p.StandardInput.Close()
                Dim output = p.StandardOutput.ReadToEndAsync()
                Dim errors = p.StandardError.ReadToEndAsync()
                If Not p.WaitForExit(AskTimeoutMs) Then
                    p.Kill()
                    Return ""
                End If
                If Not Task.WaitAll(New Task() {output, errors}, 3000) Then Return ""
                Dim lines = output.Result.Split(ChrW(10))
                For i = lines.Length - 1 To 0 Step -1
                    Dim line = lines(i).Trim()
                    If line.StartsWith("{", StringComparison.Ordinal) Then Return line
                Next
            End Using
        Catch ex As Exception
            ShellLog.Write("ask filedo.exe about a file", ex)
        End Try
        Return ""
    End Function

    Public Function HasProgramFacts() As Boolean
        Try
            Using doc = JsonDocument.Parse(InfoJson)
                Dim data As JsonElement
                Dim binary As JsonElement
                Return TryObject(doc.RootElement, "data", data) AndAlso TryObject(data, "binary", binary)
            End Using
        Catch ex As JsonException
            Return False
        End Try
    End Function

    Public Function Lines(dict As Dictionary(Of String, String)) As List(Of FileFactLine)
        Dim result As New List(Of FileFactLine)()
        If Not HasProgramFacts() Then Return result
        Using doc = JsonDocument.Parse(InfoJson)
            Dim data = doc.RootElement.GetProperty("data")
            AddBinary(result, data.GetProperty("binary"), dict)
            Dim part As JsonElement
            If TryObject(data, "signature", part) Then result.Add(SignatureLine(part, dict))
            If TryObject(data, "downloadMark", part) Then result.Add(MarkLine(part, dict))
            If TryObject(data, "access", part) Then result.Add(AccessLine(part, dict))
        End Using
        result.Add(HoldersLine(dict))
        Return result
    End Function

    Private Shared Sub AddBinary(result As List(Of FileFactLine), binary As JsonElement, dict As Dictionary(Of String, String))
        Dim failed As JsonElement
        Dim hasFailed = TryObject(binary, "couldNotVerify", failed)
        Dim fileVersion = Str(binary, "fileVersion")
        Dim productVersion = Str(binary, "productVersion")
        If fileVersion <> "" Then result.Add(Labelled(dict, "fact_file_version", fileVersion))
        If productVersion <> "" Then result.Add(Labelled(dict, "fact_product_version", productVersion))
        If hasFailed AndAlso Str(failed, "version") <> "" Then
            result.Add(Labelled(dict, "fact_file_version", Unverified(dict, Str(failed, "version"))))
        End If

        Dim architecture = Str(binary, "architecture")
        If architecture = ".NET any processor" Then
            architecture = dict("fact_arch_any")
        ElseIf architecture = ".NET any processor (prefers 32-bit)" Then
            architecture = dict("fact_arch_any32")
        End If
        If architecture <> "" Then result.Add(Labelled(dict, "fact_architecture", architecture))
        If hasFailed Then
            Dim why = Str(failed, "architecture")
            If why = "" Then why = Str(failed, "contents")
            If why <> "" Then result.Add(Labelled(dict, "fact_architecture", Unverified(dict, why)))
        End If
    End Sub

    Private Shared Function SignatureLine(sig As JsonElement, dict As Dictionary(Of String, String)) As FileFactLine
        Dim state = Str(sig, "state")
        Dim why = Str(sig, "reason")
        Dim text As String
        Dim role = "TextPrimary"
        Select Case state
            Case "valid" : text = dict("fact_sig_valid")
            Case "notValid" : text = dict("fact_sig_not_valid") : role = "Warning"
            Case "notSigned" : Return Labelled(dict, "fact_signature", dict("fact_sig_not_signed"))
            Case Else : Return Labelled(dict, "fact_signature", Unverified(dict, why))
        End Select
        Dim signer = Str(sig, "signer")
        If signer <> "" Then text &= ", " & Localization.Format(dict("fact_sig_signer_fmt"), signer)
        If Str(sig, "source") = "catalog" Then text &= ", " & dict("fact_sig_catalog")
        If why <> "" Then text &= ": " & why
        If Str(sig, "revocation") <> "" Then text &= " (" & dict("fact_sig_revocation") & ")"
        Return Labelled(dict, "fact_signature", text, role)
    End Function

    Private Shared Function MarkLine(mark As JsonElement, dict As Dictionary(Of String, String)) As FileFactLine
        Dim why = Str(mark, "couldNotVerify")
        If why <> "" Then Return Labelled(dict, "fact_download", Unverified(dict, why))
        Dim present As JsonElement
        If Not mark.TryGetProperty("present", present) OrElse present.ValueKind <> JsonValueKind.True Then
            Return Labelled(dict, "fact_download", dict("fact_download_none"))
        End If
        Dim id As JsonElement
        Dim zone = -1
        If mark.TryGetProperty("zoneId", id) AndAlso id.ValueKind = JsonValueKind.Number Then id.TryGetInt32(zone)
        Dim word = If(zone >= 0 AndAlso zone <= 4,
                      dict("fact_zone_" & zone.ToString(CultureInfo.InvariantCulture)),
                      Localization.Format(dict("fact_zone_other_fmt"), zone))
        Return Labelled(dict, "fact_download", Localization.Format(dict("fact_download_marked_fmt"), word))
    End Function

    Private Shared Function AccessLine(access As JsonElement, dict As Dictionary(Of String, String)) As FileFactLine
        Dim why = Str(access, "couldNotVerify")
        If why <> "" Then Return Labelled(dict, "fact_access", Unverified(dict, why))
        Return Labelled(dict, "fact_access",
                        Localization.Format(dict("fact_access_fmt"),
                                            Names(access, "read", "readMore", dict),
                                            Names(access, "change", "changeMore", dict)))
    End Function

    Private Shared Function Names(access As JsonElement, listName As String, moreName As String,
                                  dict As Dictionary(Of String, String)) As String
        Dim list As JsonElement
        Dim all As New List(Of String)()
        If access.TryGetProperty(listName, list) AndAlso list.ValueKind = JsonValueKind.Array Then
            For Each item In list.EnumerateArray()
                Dim name = If(item.ValueKind = JsonValueKind.String, item.GetString(), "")
                If name <> "" Then all.Add(If(name = "everyone", dict("fact_access_everyone"), name))
            Next
        End If
        If all.Count = 0 Then Return dict("fact_access_nobody")
        Dim text = String.Join(", ", all)
        Dim moreEl As JsonElement
        Dim more = 0
        If access.TryGetProperty(moreName, moreEl) AndAlso moreEl.ValueKind = JsonValueKind.Number AndAlso
           moreEl.TryGetInt32(more) AndAlso more > 0 Then
            text &= " " & Localization.Format(dict("fact_access_more_fmt"), more)
        End If
        Return text
    End Function

    ' "Nobody" is said only by a complete answer with exit code 0.
    Private Function HoldersLine(dict As Dictionary(Of String, String)) As FileFactLine
        Dim unknown = Labelled(dict, "fact_holders", dict("fact_holders_unknown"))
        Try
            Using doc = JsonDocument.Parse(HoldersJson)
                Dim data As JsonElement
                Dim list As JsonElement
                If Not TryObject(doc.RootElement, "data", data) OrElse
                   Not data.TryGetProperty("holders", list) OrElse list.ValueKind <> JsonValueKind.Array Then Return unknown
                Dim incompleteEl As JsonElement
                Dim incomplete = Not data.TryGetProperty("incomplete", incompleteEl) OrElse incompleteEl.ValueKind <> JsonValueKind.False
                Dim all As New List(Of String)()
                For Each holder In list.EnumerateArray()
                    Dim pid As JsonElement
                    Dim number = If(holder.TryGetProperty("pid", pid), pid.GetRawText(), "?")
                    all.Add(Str(holder, "name") & " (PID " & number & ")")
                Next
                If all.Count = 0 Then
                    Dim code As JsonElement
                    Dim ok = doc.RootElement.TryGetProperty("exitCode", code) AndAlso code.GetRawText() = "0"
                    Return If(ok AndAlso Not incomplete, Labelled(dict, "fact_holders", dict("fact_holders_nobody")), unknown)
                End If
                Dim text = String.Join(", ", all.Take(HoldersNamed))
                If all.Count > HoldersNamed Then text &= " " & Localization.Format(dict("fact_access_more_fmt"), all.Count - HoldersNamed)
                If incomplete Then text &= " (" & dict("fact_holders_partial") & ")"
                Return Labelled(dict, "fact_holders", text)
            End Using
        Catch ex As JsonException
            Return unknown
        End Try
    End Function

    Private Shared Function Labelled(dict As Dictionary(Of String, String), labelKey As String, value As String,
                                     Optional role As String = "TextPrimary") As FileFactLine
        Return New FileFactLine(dict(labelKey) & ": " & value, role)
    End Function

    Private Shared Function Unverified(dict As Dictionary(Of String, String), why As String) As String
        If why = "" Then Return dict("fact_unverified")
        Return dict("fact_unverified") & " (" & why & ")"
    End Function

    Private Shared Function TryObject(parent As JsonElement, name As String, ByRef value As JsonElement) As Boolean
        Return parent.ValueKind = JsonValueKind.Object AndAlso parent.TryGetProperty(name, value) AndAlso
               value.ValueKind = JsonValueKind.Object
    End Function

    Private Shared Function Str(obj As JsonElement, name As String) As String
        Dim el As JsonElement
        If obj.ValueKind = JsonValueKind.Object AndAlso obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.String Then
            Return If(el.GetString(), "")
        End If
        Return ""
    End Function

End Class
