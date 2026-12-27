Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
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

    ' ---- the personal mode (FILEDO-1653, FILEDO-1655, REMOTE-CONTROL rule 32) ------------------------------

    ' The self-test answers for the circle: whether this PC is linked, the access mode, and whether a device is a member.
    Friend Property PersonalForTest As Func(Of Boolean)
    Friend Property LinkedForTest As Func(Of Boolean)
    Friend Property AccessModeForTest As Func(Of ExchangeKitAccessMode)
    Friend Property MemberForTest As Func(Of String, Boolean)

    ' True while this PC is linked into a circle (membership stays separate from Strict/Personal choice).
    Public Function IsLinkedNow() As Boolean
        Return If(LinkedForTest IsNot Nothing, LinkedForTest.Invoke(), ExchangeCircle.IsPersonal)
    End Function

    ' The effective host-set target access mode (Strict whenever unlinked or unset).
    Public Function CurrentAccessMode() As ExchangeKitAccessMode
        If Not IsLinkedNow() Then Return ExchangeKitAccessMode.Strict
        If AccessModeForTest IsNot Nothing Then Return AccessModeForTest.Invoke()
        Return ExchangeCircle.GetAccessMode()
    End Function

    ' True while this PC is linked and in Personal access mode. A pure read: it never makes a circle.
    Public Function IsPersonalNow() As Boolean
        If PersonalForTest IsNot Nothing Then Return PersonalForTest.Invoke()
        Return IsLinkedNow() AndAlso CurrentAccessMode() = ExchangeKitAccessMode.Personal
    End Function

    Public Function AccessModePath(Optional entryId As String = Nothing) As String
        Return Path.Combine(ExternalControlStore.StoreDirectory(entryId), "access-mode")
    End Function

    ' Writes one local-change audit line to the T5 log with the caller PID (REMOTE-CONTROL rule 36).
    Public Sub AppendLocalModeLog(mode As ExchangeKitAccessMode, hasYes As Boolean, callerPid As Integer,
                                  Optional entryId As String = Nothing)
        Dim argNames As String() = If(hasYes, New String() {"mode", "yes"}, New String() {"mode"})
        Dim valueCount = If(hasYes, 2, 1)
        Dim pidText = "pid " & callerPid.ToString(CultureInfo.InvariantCulture)
        Dim line = RemoteControlLogWriter.Describe(New RemoteControlLogEntry(
            DateTimeOffset.UtcNow, Environment.MachineName, pidText, True, "exchange mode", "leaves-machine",
            argNames, 0, valueCount, "done", Nothing, 0))
        Dim path = LogPath(entryId)
        Try
            Dim folder = IO.Path.GetDirectoryName(path)
            If Not String.IsNullOrEmpty(folder) Then Directory.CreateDirectory(folder)
            File.AppendAllText(path, line & Environment.NewLine, New UTF8Encoding(False))
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is Security.SecurityException OrElse TypeOf ex Is ArgumentException
        End Try
    End Sub

    ' Whether Commander listens: the rule-8 switch, or a link. The stored switch is only read.
    Public Function ListensNow() As Boolean
        Return TakesCommands() OrElse IsPersonalNow()
    End Function

    ' Whether the caller is a verified member of the circle. The list kept for the drive bar answers when
    ' the server cannot be read.
    Friend Async Function IsMemberAsync(deviceId As String) As Task(Of Boolean)
        If String.IsNullOrEmpty(deviceId) OrElse Not IsPersonalNow() Then Return False
        If MemberForTest IsNot Nothing Then Return MemberForTest.Invoke(deviceId)
        Dim read = Await ExchangeCircle.ListMyDevicesAsync().ConfigureAwait(False)
        If read IsNot Nothing AndAlso Not read.StaleEntry AndAlso Not read.Snapshot.Unreachable Then
            Return read.Snapshot.LinkedMembers.Any(Function(d) String.Equals(d.DeviceId, deviceId, StringComparison.Ordinal))
        End If
        Return LinkedDevices.Find(deviceId) IsNot Nothing
    End Function

    ' The kit judges a device outside the circle by the rule-8 switch (ListenerOptions.StrictListeningOn). This
    ' gate and AnswerNamed hold the same rule once more here: with the switch off, no question and no run.
    Friend Function ConfirmGate(confirm As Func(Of ExchangeKitCommandConsent, CancellationToken, Task(Of Boolean))) As Func(Of ExchangeKitCommandConsent, CancellationToken, Task(Of Boolean))
        If confirm Is Nothing Then Return Nothing
        Return Function(consent, ct) If(TakesCommands(), confirm(consent, ct), Task.FromResult(False))
    End Function

    Friend Async Function AdmitAndAnswerAsync(command As String, argsJson As String, deviceId As String, controller As String,
                                              version As String, openFolder As Func(Of String, Boolean)) As Task(Of ExchangeKitCommandReply)
        Dim member = False
        If Not TakesCommands() Then member = Await IsMemberAsync(deviceId).ConfigureAwait(False)
        Return AnswerNamed(command, argsJson, controller, version, openFolder, member)
    End Function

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
                .Run = Function(call_, ct) Answer(call_, version, openFolder)},
            New ExchangeKitHostCommand() With {
                .Name = VerbStatus, .Title = "Status", .Summary = "Reports whether Commander listens to commands from your other devices",
                .Risk = ExchangeKitCommandRisk.Safe, .ConfirmOnDevice = False, .TimeoutMs = 5000,
                .Args = Array.Empty(Of ExchangeKitCommandArg)(),
                .Run = Function(call_, ct) Answer(call_, version, openFolder)},
            New ExchangeKitHostCommand() With {
                .Name = VerbExchangeStatus, .Title = "Exchange status", .Summary = "Reports whether an exchange account is set up and whether it is connected",
                .Risk = ExchangeKitCommandRisk.Safe, .ConfirmOnDevice = False, .TimeoutMs = 5000,
                .Args = Array.Empty(Of ExchangeKitCommandArg)(),
                .Run = Function(call_, ct) Answer(call_, version, openFolder)},
            New ExchangeKitHostCommand() With {
                .Name = VerbOpenFolder, .Title = "Open a folder", .Summary = "Opens a folder of this PC in the active panel",
                .Risk = ExchangeKitCommandRisk.ReadsUserData, .ConfirmOnDevice = True, .TimeoutMs = 60000,
                .Args = {New ExchangeKitCommandArg() With {.Name = "path", .Kind = "string", .Required = True, .Title = "Folder"}},
                .Run = Function(call_, ct) Answer(call_, version, openFolder)}}
    End Function

    ' One incoming command: refused while taking commands is off and the caller is no member of the circle
    ' (checked on every call, so turning it off acts at once), else run. Sza.ExchangeKit logs every incoming
    ' request to entries\<entryId>\remote-commands.log.
    Public Function Answer(c As ExchangeKitCommandCall, version As String, openFolder As Func(Of String, Boolean)) As Task(Of ExchangeKitCommandReply)
        Return AdmitAndAnswerAsync(c.Command, c.ArgsJson, c.ControllerDeviceId, c.ControllerName, version, openFolder)
    End Function

    Friend Function AnswerNamed(command As String, argsJson As String, controller As String, version As String,
                                openFolder As Func(Of String, Boolean), Optional member As Boolean = False) As ExchangeKitCommandReply
        If Not member AndAlso Not TakesCommands() Then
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
            {"product", "FileDO Commander"}, {"version", If(version, "")}, {"listening", ListensNow()}})
    End Function

    ' The four rule-29 members of exchange status (FILEDO-0787, FILEDO-1590): connected is a usable sign-in;
    ' server carries the configured <host>:<port> endpoint (empty when none); since stays empty until session detail
    ' is tracked; functions names what is on - commands while the rule-8 switch is on, clipboard while signed in.
    ' Empty values are what rule 29 reads as "none known", and no member carries an account name, device id, key or token.
    Friend Function ExchangeStatusJson() As String
        Dim entry = CommanderExchange.Entry()
        Dim signedIn = CommanderExchange.State() = ExchangeState.SignedIn
        Dim server = If(entry Is Nothing OrElse String.IsNullOrWhiteSpace(entry.Server), "", entry.Server.Trim())
        Return ExchangeStatusJsonFor(server, signedIn, ListensNow())
    End Function

    Friend Function ExchangeStatusJsonFor(server As String, signedIn As Boolean, takesCommands As Boolean) As String
        Dim functions As New List(Of String)()
        If takesCommands Then functions.Add("commands")
        If signedIn Then functions.Add("clipboard")
        Dim normalizedServer = If(String.IsNullOrWhiteSpace(server), "", server.Trim())
        Return JsonSerializer.Serialize(New Dictionary(Of String, Object) From {
            {"connected", signedIn}, {"server", normalizedServer}, {"since", ""}, {"functions", String.Join(",", functions)}})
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

    ' Starts taking commands for the signed-in PC; Nothing when off and unlinked, or signed out. confirm asks the
    ' person here. With the switch on the persisted grant store follows it and migrates to the current catalogue
    ' first (FILEDO-0789); a link alone writes nothing there.
    Public Async Function StartAsync(version As String, openFolder As Func(Of String, Boolean),
                                     confirm As Func(Of ExchangeKitCommandConsent, CancellationToken, Task(Of Boolean)),
                                     Optional ct As CancellationToken = Nothing) As Task(Of ExchangeKitCommandListener)
        If TakesCommands() Then ExternalControlStore.EnsureLoaded(ExternalControlModel.DeclaredCatalogue(version))
        If Not ListensNow() Then Return Nothing
        Dim entry = CommanderExchange.Entry()
        If entry Is Nothing Then Return Nothing
        Return Await CommanderExchange.Client().StartListeningAsync(entry.EntryId, ListenerOptions(version, openFolder, confirm), TimeoutMs, ct).ConfigureAwait(False)
    End Function

    ' What the kit's listener is started with. The strict switch is read live, so turning it off acts at once.
    Friend Function ListenerOptions(version As String, openFolder As Func(Of String, Boolean),
                                    confirm As Func(Of ExchangeKitCommandConsent, CancellationToken, Task(Of Boolean))) As ExchangeKitListenerOptions
        Return New ExchangeKitListenerOptions() With {.Commands = Declared(version, openFolder), .Confirm = ConfirmGate(confirm), .Version = version,
                                                      .StrictListeningOn = AddressOf TakesCommands}
    End Function
End Module
