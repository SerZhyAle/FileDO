Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json
Imports System.Threading
Imports Microsoft.Win32

' Commands between Commander and the account's other devices (FILEDO-0455, DEVICE-EXCHANGE section 22 and
' amendment 42, REMOTE-CONTROL 0.25, FILEDO-0787). Sending: a device's declared commands are read and only those can be
' asked for; the answer is shown in plain words. Taking: off until the person turns it on on this PC (it is remote
' control). When on, Commander declares the base verbs "version", "status" and "exchange status" (run at once, read
' nothing of the person's) and "open-folder" (opens a folder of this PC in the active panel, after asking the person
' here). Sza.ExchangeKit's ExchangeCommandLogFile writes one pipe-delimited line per incoming request (including
' refusals, commands, and sealed-failed, without argument values) to entries\<entryId>\remote-commands.log.

' What one command sent to another device ended with.
Public NotInheritable Class CommandReport
    Public Property Done As Boolean
    Public Property Sent As Boolean
    Public Property Text As String = ""
End Class

Public Module ExchangeCommands

    Public Const TimeoutMs As Integer = 20000
    Public Const SwitchValue As String = "TakeCommands"
    Public Const VerbVersion As String = "version"
    Public Const VerbStatus As String = "status"
    Public Const VerbExchangeStatus As String = "exchange status"
    Public Const VerbOpenFolder As String = "open-folder"
    Public Const LogName As String = "remote-commands.log"

    ' The self-test answers in the kit's place: device id and command name -> the answer.
    Friend Property RunForTest As Func(Of String, String, String, Task(Of ExchangeKitCommandResult))

    ' ---- the switch (per PC, beside the sign-in; a remote-control grant never travels with synced settings) ----

    Public Function TakesCommands() As Boolean
        Using key = Registry.CurrentUser.OpenSubKey(CommanderExchange.RegistryKey())
            Dim v = key?.GetValue(SwitchValue)
            Return TypeOf v Is Integer AndAlso CInt(v) = 1
        End Using
    End Function

    Public Sub SetTakesCommands(isOn As Boolean)
        Using key = Registry.CurrentUser.CreateSubKey(CommanderExchange.RegistryKey())
            key.SetValue(SwitchValue, If(isOn, 1, 0), RegistryValueKind.DWord)
        End Using
    End Sub

    ' ---- sending ---------------------------------------------------------------------------------------------

    ' True only for a name the target declared; nothing else is ever sent.
    Public Function IsDeclared(name As String, declared As IEnumerable(Of String)) As Boolean
        Return Not String.IsNullOrEmpty(name) AndAlso declared IsNot Nothing AndAlso declared.Contains(name, StringComparer.Ordinal)
    End Function

    ' The commands the device declares (the language picks their titles); an empty list when it declares none.
    Public Async Function ListAsync(deviceId As String, lang As String, Optional ct As CancellationToken = Nothing) As Task(Of IReadOnlyList(Of ExchangeKitRemoteCommand))
        Dim entry = CommanderExchange.Entry()
        If entry Is Nothing Then Return Array.Empty(Of ExchangeKitRemoteCommand)()
        Return Await CommanderExchange.Client().GetRemoteCommandsAsync(entry.EntryId, deviceId, TimeoutMs, lang, ct).ConfigureAwait(False)
    End Function

    ' Asks the device to run one of its declared commands. A name not in declared is refused here, unsent.
    Public Async Function RunAsync(deviceId As String, deviceName As String, name As String, argsJson As String,
                                   declared As IReadOnlyList(Of ExchangeKitRemoteCommand), lang As String,
                                   Optional ct As CancellationToken = Nothing) As Task(Of CommandReport)
        Dim command = declared?.FirstOrDefault(Function(c) String.Equals(c.Name, name, StringComparison.Ordinal))
        If command Is Nothing AndAlso RunForTest Is Nothing Then
            Return New CommandReport() With {.Text = String.Format(ExchangeTexts.T("exch.cmd.undeclared", lang), deviceName)}
        End If
        Return Await RunCheckedAsync(deviceId, deviceName, name, argsJson, command, lang, ct).ConfigureAwait(False)
    End Function

    ' The self-test path: declared is a list of names (a fake device's manifest).
    Friend Async Function RunNamedAsync(deviceId As String, deviceName As String, name As String, argsJson As String,
                                        declared As IEnumerable(Of String), lang As String) As Task(Of CommandReport)
        If Not IsDeclared(name, declared) Then
            Return New CommandReport() With {.Text = String.Format(ExchangeTexts.T("exch.cmd.undeclared", lang), deviceName)}
        End If
        Return Await RunCheckedAsync(deviceId, deviceName, name, argsJson, Nothing, lang, CancellationToken.None).ConfigureAwait(False)
    End Function

    Private Async Function RunCheckedAsync(deviceId As String, deviceName As String, name As String, argsJson As String,
                                           command As ExchangeKitRemoteCommand, lang As String, ct As CancellationToken) As Task(Of CommandReport)
        Try
            Dim result As ExchangeKitCommandResult
            If RunForTest IsNot Nothing Then
                result = Await RunForTest(deviceId, name, argsJson).ConfigureAwait(False)
            Else
                Dim entry = CommanderExchange.Entry()
                If entry Is Nothing Then Return New CommandReport() With {.Text = ExchangeTexts.T("exch.clip.signIn", lang)}
                result = Await CommanderExchange.Client().RunCommandAsync(entry.EntryId, deviceId, name, If(argsJson, "{}"), TimeoutMs, command, ct).ConfigureAwait(False)
            End If
            Return New CommandReport() With {.Sent = True, .Done = result IsNot Nothing AndAlso
                                             (result.Status = ExchangeKitCommandStatus.Done OrElse result.Status = ExchangeKitCommandStatus.Accepted),
                                             .Text = AnswerText(result, deviceName, lang)}
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Return New CommandReport() With {.Text = CommanderExchange.AsksAgainText(ex.Reason, lang)}
        Catch ex As Exception When ExchangeClipboard.IsTransient(ex)
            Return New CommandReport() With {.Text = String.Format(ExchangeTexts.T("exch.cmd.failed", lang), deviceName, "").TrimEnd()}
        End Try
    End Function

    ' The device's answer in plain words; the data it returned follows on its own line.
    Public Function AnswerText(result As ExchangeKitCommandResult, deviceName As String, lang As String) As String
        If result Is Nothing Then Return String.Format(ExchangeTexts.T("exch.cmd.failed", lang), deviceName, "").TrimEnd()
        Dim key As String
        Select Case result.Status
            Case ExchangeKitCommandStatus.Done : key = "exch.cmd.done"
            Case ExchangeKitCommandStatus.Accepted : key = "exch.cmd.accepted"
            Case ExchangeKitCommandStatus.Refused : key = "exch.cmd.refused"
            Case ExchangeKitCommandStatus.Busy : key = "exch.cmd.busy"
            Case Else : key = "exch.cmd.failed"
        End Select
        Dim reason = If(String.IsNullOrWhiteSpace(result.Reason), "", "(" & result.Reason.Trim() & ")")
        Dim text = String.Format(ExchangeTexts.T(key, lang), deviceName, reason).TrimEnd()
        If Not String.IsNullOrWhiteSpace(result.DataJson) AndAlso result.DataJson.Trim() <> "{}" Then text &= Environment.NewLine & result.DataJson.Trim()
        Return text
    End Function

    ' ---- taking -----------------------------------------------------------------------------------------------

    ' What Commander declares to the account's other devices. openFolder opens a path in the active panel (window
    ' thread) and says whether it could; confirm asks the person here.
    Public Function Declared(version As String, openFolder As Func(Of String, Boolean)) As List(Of ExchangeKitHostCommand)
        Return New List(Of ExchangeKitHostCommand) From {
            New ExchangeKitHostCommand() With {
                .Name = VerbVersion, .Title = "Version", .Summary = "Reports the FileDO Commander version",
                .Risk = ExchangeKitCommandRisk.Safe, .ConfirmOnDevice = False, .TimeoutMs = 5000,
                .Args = Array.Empty(Of ExchangeKitCommandArg)(),
                .Run = Function(call_, ct) Task.FromResult(Answer(call_, version, openFolder))},
            New ExchangeKitHostCommand() With {
                .Name = VerbStatus, .Title = "Status", .Summary = "Reports whether Commander listens to commands from your other devices",
                .Risk = ExchangeKitCommandRisk.Safe, .ConfirmOnDevice = False, .TimeoutMs = 5000,
                .Args = Array.Empty(Of ExchangeKitCommandArg)(),
                .Run = Function(call_, ct) Task.FromResult(Answer(call_, version, openFolder))},
            New ExchangeKitHostCommand() With {
                .Name = VerbExchangeStatus, .Title = "Exchange status", .Summary = "Reports whether an exchange account is set up and whether it is connected",
                .Risk = ExchangeKitCommandRisk.Safe, .ConfirmOnDevice = False, .TimeoutMs = 5000,
                .Args = Array.Empty(Of ExchangeKitCommandArg)(),
                .Run = Function(call_, ct) Task.FromResult(Answer(call_, version, openFolder))},
            New ExchangeKitHostCommand() With {
                .Name = VerbOpenFolder, .Title = "Open a folder", .Summary = "Opens a folder of this PC in the active panel",
                .Risk = ExchangeKitCommandRisk.ReadsUserData, .ConfirmOnDevice = True, .TimeoutMs = 60000,
                .Args = {New ExchangeKitCommandArg() With {.Name = "path", .Kind = "string", .Required = True, .Title = "Folder"}},
                .Run = Function(call_, ct) Task.FromResult(Answer(call_, version, openFolder))}}
    End Function

    ' One incoming command: refused while taking commands is off (checked on every call, so turning it off acts at
    ' once), else run. Sza.ExchangeKit logs every incoming request to entries\<entryId>\remote-commands.log.
    Public Function Answer(c As ExchangeKitCommandCall, version As String, openFolder As Func(Of String, Boolean)) As ExchangeKitCommandReply
        Return AnswerNamed(c.Command, c.ArgsJson, c.ControllerName, version, openFolder)
    End Function

    Friend Function AnswerNamed(command As String, argsJson As String, controller As String, version As String,
                                openFolder As Func(Of String, Boolean)) As ExchangeKitCommandReply
        If Not TakesCommands() Then
            Return ExchangeKitCommandReply.NotPermitted()
        ElseIf command = VerbVersion Then
            Return ExchangeKitCommandReply.Done(JsonSerializer.Serialize(New Dictionary(Of String, String) From {{"product", "FileDO Commander"}, {"version", version}}))
        ElseIf command = VerbStatus Then
            Return ExchangeKitCommandReply.Done(StatusJson(version))
        ElseIf command = VerbExchangeStatus Then
            Return ExchangeKitCommandReply.Done(ExchangeStatusJson())
        ElseIf command = VerbOpenFolder Then
            Dim folder = PathArg(argsJson)
            If folder = "" OrElse Not Directory.Exists(folder) Then
                Return ExchangeKitCommandReply.Failed("not-found", "No such folder on this PC", 2)
            ElseIf openFolder IsNot Nothing AndAlso openFolder(folder) Then
                Return ExchangeKitCommandReply.Done("{}")
            Else
                Return ExchangeKitCommandReply.Failed("failed", "The folder could not be opened", 1)
            End If
        Else
            Return ExchangeKitCommandReply.NotPermitted()
        End If
    End Function

    ' What status answers: the program, its version, and the rule-8 switch. Runs at once, reads nothing.
    Friend Function StatusJson(version As String) As String
        Return JsonSerializer.Serialize(New Dictionary(Of String, Object) From {
            {"product", "FileDO Commander"}, {"version", If(version, "")}, {"listening", TakesCommands()}})
    End Function

    ' The four rule-29 members of exchange status (FILEDO-0787 baseline mapping): connected is a usable sign-in
    ' (no persistent session is tracked yet); server and since stay empty until session detail is tracked; functions
    ' names what is on - commands while the rule-8 switch is on, clipboard while signed in. Empty values are what
    ' rule 29 reads as "none known", and no member carries an account name, device id, key or token.
    Friend Function ExchangeStatusJson() As String
        Dim signedIn = CommanderExchange.State() = ExchangeState.SignedIn
        Dim functions As New List(Of String)()
        If TakesCommands() Then functions.Add("commands")
        If signedIn Then functions.Add("clipboard")
        Return JsonSerializer.Serialize(New Dictionary(Of String, Object) From {
            {"connected", signedIn}, {"server", ""}, {"since", ""}, {"functions", String.Join(",", functions)}})
    End Function

    Private Function PathArg(argsJson As String) As String
        If String.IsNullOrWhiteSpace(argsJson) Then Return ""
        Try
            Using doc = JsonDocument.Parse(argsJson)
                Dim p As JsonElement
                If doc.RootElement.ValueKind = JsonValueKind.Object AndAlso doc.RootElement.TryGetProperty("path", p) AndAlso
                   p.ValueKind = JsonValueKind.String Then Return If(p.GetString(), "")
            End Using
        Catch ex As JsonException
        End Try
        Return ""
    End Function

    ' The authoritative incoming-command log owned by Sza.ExchangeKit (ExchangeCommandLogFile):
    ' <SecretsDirectory>\entries\<entryId>\remote-commands.log (pipe-delimited RemoteControlLogWriter.Describe
    ' format, covering refusals, commands, sealed-failed, and executed verbs without argument values).
    ' Falls back to <SecretsDirectory>\remote-commands.log via ExternalControlStore.StoreDirectory when signed out.
    Public Function LogPath(Optional entryId As String = Nothing) As String
        Return Path.Combine(ExternalControlStore.StoreDirectory(entryId), LogName)
    End Function

    ' Starts taking commands for the signed-in PC; Nothing when off or signed out. confirm asks the person here.
    ' The persisted grant store follows the live rule-8 switch and migrates to the current catalogue first (FILEDO-0789).
    Public Async Function StartAsync(version As String, openFolder As Func(Of String, Boolean),
                                     confirm As Func(Of ExchangeKitCommandConsent, CancellationToken, Task(Of Boolean)),
                                     Optional ct As CancellationToken = Nothing) As Task(Of ExchangeKitCommandListener)
        ExternalControlStore.EnsureLoaded(ExternalControlModel.DeclaredCatalogue(version))
        If Not TakesCommands() Then Return Nothing
        Dim entry = CommanderExchange.Entry()
        If entry Is Nothing Then Return Nothing
        Dim options As New ExchangeKitListenerOptions() With {.Commands = Declared(version, openFolder), .Confirm = confirm, .Version = version}
        Return Await CommanderExchange.Client().StartListeningAsync(entry.EntryId, options, TimeoutMs, ct).ConfigureAwait(False)
    End Function
End Module
