Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Security.AccessControl
Imports System.Security.Principal
Imports System.Text
Imports System.Text.Encodings.Web
Imports System.Text.Json
Imports System.Threading
Imports Sza.AtomicFile

' Headless local exchange CLI verbs of filedo_commander.exe (FILEDO-1590, FILEDO-1654, DEVICE-EXCHANGE 1.43
' sections 61 and 67, APP-COMMANDS rules 1, 5, 9, 11, 13, 18, 20, REMOTE-CONTROL 0.25 rules 7 and 29).
' Dispatched in Program.vb before WPF Application creation; opens zero windows.
'
'   filedo_commander.exe exchange status [--json] [--result <path>]
'   filedo_commander.exe exchange sign-in (--server <host:port> | --connection-file <path>) [--login <name>]
'                        --secret-file <path> [--code | --invitation-word-file <path>]
'                        [--fingerprint <SHA256:..>] [--device-name <text>] [--replace] [--json] [--result <path>]
'   filedo_commander.exe exchange sign-out --yes [--json] [--result <path>]
'   filedo_commander.exe exchange link --out <file> [--overwrite] [--json] [--result <path>]
'   filedo_commander.exe exchange link --from <file> [--device-name <text>] [--json] [--result <path>]
'   filedo_commander.exe exchange devices [--json] [--result <path>]
'   filedo_commander.exe exchange device-remove --device <id> --yes [--json] [--result <path>]
'   filedo_commander.exe exchange mode personal|strict [--yes] [--json] [--result <path>]
'
' Local-only: none of these verbs is exposed in commander-commands.json (REMOTE-CONTROL rule 7).
' Secrets are read once from UTF-8 files, cleared in Finally, and never logged, returned, or stored in history.

Friend NotInheritable Class ExchangeCliEntryInfo
    Public Property EntryId As String = ""
    Public Property Server As String = ""
    Public Property Login As String = ""
    Public Property DeviceName As String = ""
    Public Property NeedsSignIn As Boolean
End Class

Friend NotInheritable Class ExchangeCliSignInReply
    Public Property Outcome As ExchangeKitSignInOutcome
    Public Property Failure As ExchangeKitJoinFailure
    Public Property RefusalReason As String = ""
    Public Property SeenFingerprint As String = ""
    Public Property InputRefusal As ExchangeKitInputRefusal
End Class

Friend Interface IExchangeCliPorts
    Function GetEntry() As ExchangeCliEntryInfo
    Function TakesCommands() As Boolean
    Function SignInAsync(input As ExchangeKitSignInInput, login As String, password As String, deviceName As String,
                         confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCliSignInReply)
    Function SignInWithPairingCodeAsync(input As ExchangeKitSignInInput, login As String, pairingCode As String, deviceName As String,
                                        confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCliSignInReply)
    Function RegisterAsync(input As ExchangeKitSignInInput, login As String, password As String, deviceName As String,
                           sharedInvitationWord As String, confirmTrust As Func(Of String, String, Boolean),
                           ct As CancellationToken) As Task(Of ExchangeCliSignInReply)
    Function SignOutAsync(ct As CancellationToken) As Task(Of Boolean)
End Interface

' Optional companion interface so CLI sign-in shares the per-store enrollment lock (FILEDO-1903).
Friend Interface IExchangeCliEnrollLockProvider
    Function EnrollLock() As IExchangeEnrollLock
End Interface

' The circle calls of the link, devices and device-remove verbs (FILEDO-1654), so tests need no server.
Friend Interface IExchangeCliCirclePorts
    ReadOnly Property IsSignedIn As Boolean
    ReadOnly Property IsPersonal As Boolean
    Function StoredDeviceName() As String
    ' True only when this process now owns the account connection; a circle change needs it.
    Function TakeConnectionAsync(ct As CancellationToken) As Task(Of Boolean)
    Function ReleaseConnectionAsync() As Task
    Function GetCircleHealthAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo)
    Function ListMyDevicesAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of MyDevicesReadResult)
    Function EnsureCircleAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleEnsureResult)
    Function CreateCircleLinkAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleLinkInviteResult)
    Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                   confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply)
    Function RemoveCircleMemberAsync(deviceId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleRotationReply)
    Function GetAccessMode() As ExchangeKitAccessMode
    Function SetAccessMode(mode As ExchangeKitAccessMode) As Boolean
    Sub AppendModeLog(mode As ExchangeKitAccessMode, hasYes As Boolean, callerPid As Integer)
    Function CallerPid() As Integer
End Interface

Public Module ExchangeCli

    Private NotInheritable Class DefaultExchangeCliCirclePorts
        Implements IExchangeCliCirclePorts

        Private ReadOnly _connectionKey As New Object()

        Public ReadOnly Property IsSignedIn As Boolean Implements IExchangeCliCirclePorts.IsSignedIn
            Get
                Return CommanderExchange.State() = ExchangeState.SignedIn
            End Get
        End Property

        Public ReadOnly Property IsPersonal As Boolean Implements IExchangeCliCirclePorts.IsPersonal
            Get
                Return ExchangeCircle.IsPersonal
            End Get
        End Property

        Public Function StoredDeviceName() As String Implements IExchangeCliCirclePorts.StoredDeviceName
            Return If(CommanderExchange.Entry()?.DeviceName, "")
        End Function

        Public Async Function TakeConnectionAsync(ct As CancellationToken) As Task(Of Boolean) Implements IExchangeCliCirclePorts.TakeConnectionAsync
            Await ExchangeConnection.AttachWindowAsync(_connectionKey, ct).ConfigureAwait(False)
            Return ExchangeConnection.IsOwner
        End Function

        Public Function ReleaseConnectionAsync() As Task Implements IExchangeCliCirclePorts.ReleaseConnectionAsync
            Return ExchangeConnection.StopAsync(2500)
        End Function

        Public Function GetCircleHealthAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements IExchangeCliCirclePorts.GetCircleHealthAsync
            Return ExchangeCircle.GetCircleHealthAsync(timeoutMs, ct)
        End Function

        Public Function ListMyDevicesAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of MyDevicesReadResult) Implements IExchangeCliCirclePorts.ListMyDevicesAsync
            Return ExchangeCircle.ListMyDevicesAsync(timeoutMs, ct)
        End Function

        Public Function EnsureCircleAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleEnsureResult) Implements IExchangeCliCirclePorts.EnsureCircleAsync
            Return ExchangeCircle.EnsureCircleAsync(timeoutMs, ct)
        End Function

        Public Function CreateCircleLinkAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleLinkInviteResult) Implements IExchangeCliCirclePorts.CreateCircleLinkAsync
            Return ExchangeCircle.CreateCircleLinkAsync(timeoutMs, ct)
        End Function

        Public Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                              confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCliCirclePorts.JoinCircleByLinkAsync
            Return ExchangeCircle.JoinCircleByLinkAsync(input, deviceName, timeoutMs, confirmTrust, ct)
        End Function

        Public Function RemoveCircleMemberAsync(deviceId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCliCirclePorts.RemoveCircleMemberAsync
            Return ExchangeCircle.RemoveCircleMemberAsync(deviceId, timeoutMs, ct)
        End Function

        Public Function GetAccessMode() As ExchangeKitAccessMode Implements IExchangeCliCirclePorts.GetAccessMode
            Return ExchangeCircle.GetAccessMode()
        End Function

        Public Function SetAccessMode(mode As ExchangeKitAccessMode) As Boolean Implements IExchangeCliCirclePorts.SetAccessMode
            Return ExchangeCircle.SetAccessMode(mode)
        End Function

        Public Sub AppendModeLog(mode As ExchangeKitAccessMode, hasYes As Boolean, callerPid As Integer) Implements IExchangeCliCirclePorts.AppendModeLog
            ExchangeCommands.AppendLocalModeLog(mode, hasYes, callerPid)
        End Sub

        <StructLayout(LayoutKind.Sequential)>
        Private Structure ProcessBasicInformation
            Public Reserved1 As IntPtr
            Public PebBaseAddress As IntPtr
            Public Reserved2_0 As IntPtr
            Public Reserved2_1 As IntPtr
            Public UniqueProcessId As IntPtr
            Public InheritedFromUniqueProcessId As IntPtr
        End Structure

        <DllImport("ntdll.dll")>
        Private Shared Function NtQueryInformationProcess(hProcess As IntPtr, processInformationClass As Integer,
                                                          ByRef processInformation As ProcessBasicInformation,
                                                          processInformationLength As Integer,
                                                          ByRef returnLength As Integer) As Integer
        End Function

        Public Function CallerPid() As Integer Implements IExchangeCliCirclePorts.CallerPid
            Try
                Dim pbi As New ProcessBasicInformation()
                Dim retLen = 0
                Dim status = NtQueryInformationProcess(Diagnostics.Process.GetCurrentProcess().Handle, 0, pbi, Marshal.SizeOf(pbi), retLen)
                If status = 0 Then
                    Dim parent = pbi.InheritedFromUniqueProcessId.ToInt64()
                    If parent > 0 AndAlso parent <= Integer.MaxValue Then Return CInt(parent)
                End If
            Catch ex As Exception When TypeOf ex Is DllNotFoundException OrElse TypeOf ex Is EntryPointNotFoundException OrElse
                                       TypeOf ex Is InvalidOperationException OrElse TypeOf ex Is ComponentModel.Win32Exception
            End Try
            Return Environment.ProcessId
        End Function
    End Class

    Private Const SchemaVersion As Integer = 1
    Private Const MaxSecretFileBytes As Long = 65536
    Private Const NetworkBoundMs As Integer = 25000

    Private ReadOnly LineJsonOptions As New JsonSerializerOptions With {
        .WriteIndented = False,
        .Encoder = JavaScriptEncoder.UnsafeRelaxedJsonEscaping
    }

    Private ReadOnly FileJsonOptions As New JsonSerializerOptions With {
        .WriteIndented = True,
        .Encoder = JavaScriptEncoder.UnsafeRelaxedJsonEscaping
    }

    Private NotInheritable Class DefaultExchangeCliPorts
        Implements IExchangeCliPorts
        Implements IExchangeCliEnrollLockProvider

        Private ReadOnly _enrollLock As IExchangeEnrollLock =
            New SecretsDirectoryExchangeEnrollLock(AddressOf CommanderExchange.SecretsDirectory)

        Public Function EnrollLock() As IExchangeEnrollLock Implements IExchangeCliEnrollLockProvider.EnrollLock
            Return _enrollLock
        End Function

        Public Function GetEntry() As ExchangeCliEntryInfo Implements IExchangeCliPorts.GetEntry
            Dim e = CommanderExchange.Entry()
            If e Is Nothing Then Return Nothing
            Return New ExchangeCliEntryInfo With {
                .EntryId = If(e.EntryId, ""),
                .Server = If(e.Server, ""),
                .Login = If(e.Login, ""),
                .DeviceName = If(e.DeviceName, ""),
                .NeedsSignIn = e.NeedsSignIn
            }
        End Function

        Public Function TakesCommands() As Boolean Implements IExchangeCliPorts.TakesCommands
            Return ExchangeCommands.ListensNow()
        End Function

        Public Async Function SignInAsync(input As ExchangeKitSignInInput, login As String, password As String, deviceName As String,
                                          confirmTrust As Func(Of String, String, Boolean),
                                          ct As CancellationToken) As Task(Of ExchangeCliSignInReply) Implements IExchangeCliPorts.SignInAsync
            Dim r = Await CommanderExchange.Client().SignInAsync(input, login, password, deviceName, confirmTrust, ct).ConfigureAwait(False)
            Return MapReply(r)
        End Function

        Public Async Function SignInWithPairingCodeAsync(input As ExchangeKitSignInInput, login As String, pairingCode As String, deviceName As String,
                                                         confirmTrust As Func(Of String, String, Boolean),
                                                         ct As CancellationToken) As Task(Of ExchangeCliSignInReply) Implements IExchangeCliPorts.SignInWithPairingCodeAsync
            Dim r = Await CommanderExchange.Client().SignInWithPairingCodeAsync(input, login, pairingCode, deviceName, confirmTrust, ct).ConfigureAwait(False)
            Return MapReply(r)
        End Function

        Public Async Function RegisterAsync(input As ExchangeKitSignInInput, login As String, password As String, deviceName As String,
                                            sharedInvitationWord As String, confirmTrust As Func(Of String, String, Boolean),
                                            ct As CancellationToken) As Task(Of ExchangeCliSignInReply) Implements IExchangeCliPorts.RegisterAsync
            Dim r = Await CommanderExchange.Client().RegisterAsync(input, login, password, deviceName, sharedInvitationWord, confirmTrust, ct).ConfigureAwait(False)
            Return MapReply(r)
        End Function

        Public Async Function SignOutAsync(ct As CancellationToken) As Task(Of Boolean) Implements IExchangeCliPorts.SignOutAsync
            Dim res = Await CommanderExchange.SignOutAsync(ct).ConfigureAwait(False)
            Await ExchangeConnection.StopAsync(2500).ConfigureAwait(False)
            ExchangePublish.StopForExit()
            Return res IsNot Nothing AndAlso res.ServerTold
        End Function

        Private Shared Function MapReply(r As ExchangeKitSignInResult) As ExchangeCliSignInReply
            If r Is Nothing Then
                Return New ExchangeCliSignInReply With {.Outcome = ExchangeKitSignInOutcome.JoinFailed, .Failure = ExchangeKitJoinFailure.None}
            End If
            Return New ExchangeCliSignInReply With {
                .Outcome = r.Outcome,
                .Failure = r.Failure,
                .RefusalReason = If(r.RefusalReason, ""),
                .SeenFingerprint = If(r.SeenFingerprint, ""),
                .InputRefusal = If(r.Input Is Nothing, ExchangeKitInputRefusal.None, r.Input.Refusal)
            }
        End Function
    End Class

    Public Function IsExchangeCommand(args As String()) As Boolean
        Return args IsNot Nothing AndAlso args.Length >= 1 AndAlso String.Equals(args(0), "exchange", StringComparison.OrdinalIgnoreCase)
    End Function

    ' Redirected output is UTF-8 without a BOM, as filedo.exe writes it; Console.Out of a window-subsystem program
    ' takes the system code page, which turned non-Latin device names into replacement characters (FILEDO-1864).
    Friend Function Utf8Writer(stream As Stream) As TextWriter
        Return New StreamWriter(stream, New UTF8Encoding(False)) With {.AutoFlush = True}
    End Function

    Friend Function Run(args As String(),
                        Optional ports As IExchangeCliPorts = Nothing,
                        Optional stdout As TextWriter = Nothing,
                        Optional stderr As TextWriter = Nothing,
                        Optional circlePorts As IExchangeCliCirclePorts = Nothing) As Integer
        Dim outWriter = If(stdout, Utf8Writer(Console.OpenStandardOutput()))
        Dim errWriter = If(stderr, Utf8Writer(Console.OpenStandardError()))
        Dim effectivePorts = If(ports, New DefaultExchangeCliPorts())
        Dim reqId = Guid.NewGuid().ToString("N")

        Dim wantJson = False
        Dim resultPath As String = Nothing
        Dim resultPathError As String = Nothing
        PreScanOutputOptions(args, wantJson, resultPath, resultPathError)

        If args Is Nothing OrElse args.Length < 2 Then
            Return Emit(outWriter, errWriter, wantJson, resultPath, reqId, "exchange",
                        "refused", 10, "bad-argument", "exchange needs a subcommand: status, sign-in, sign-out, link, devices, device-remove, or mode.", Nothing)
        End If

        Dim subcmd = If(args(1), "").Trim().ToLowerInvariant()
        Dim cmdName = "exchange " & subcmd
        If resultPathError IsNot Nothing Then
            Return Emit(outWriter, errWriter, wantJson, Nothing, reqId, cmdName,
                        "refused", 10, "bad-argument", resultPathError, Nothing)
        End If

        Select Case subcmd
            Case "status"
                Return RunStatus(args, effectivePorts, outWriter, errWriter, wantJson, resultPath, reqId)
            Case "sign-in"
                Return RunSignInAsync(args, effectivePorts, reqId).GetAwaiter().GetResult().WriteTo(outWriter, errWriter, wantJson, resultPath)
            Case "sign-out"
                Return RunSignOutAsync(args, effectivePorts, reqId).GetAwaiter().GetResult().WriteTo(outWriter, errWriter, wantJson, resultPath)
            Case "link"
                Return RunLinkAsync(args, If(circlePorts, New DefaultExchangeCliCirclePorts()), errWriter, wantJson, resultPath, reqId).GetAwaiter().GetResult().WriteTo(outWriter, errWriter, wantJson, resultPath)
            Case "devices"
                Return RunDevicesAsync(args, If(circlePorts, New DefaultExchangeCliCirclePorts()), reqId).GetAwaiter().GetResult().WriteTo(outWriter, errWriter, wantJson, resultPath)
            Case "device-remove"
                Return RunDeviceRemoveAsync(args, If(circlePorts, New DefaultExchangeCliCirclePorts()), reqId).GetAwaiter().GetResult().WriteTo(outWriter, errWriter, wantJson, resultPath)
            Case "mode"
                Return RunMode(args, If(circlePorts, New DefaultExchangeCliCirclePorts()), reqId).WriteTo(outWriter, errWriter, wantJson, resultPath)
            Case Else
                Return Emit(outWriter, errWriter, wantJson, resultPath, reqId, "exchange",
                            "refused", 10, "bad-argument", "unknown exchange subcommand: " & subcmd & ". Expected status, sign-in, sign-out, link, devices, device-remove, or mode.", Nothing)
        End Select
    End Function

    ' ---- exchange status -----------------------------------------------------------------------------------------

    Private Function RunStatus(args As String(), ports As IExchangeCliPorts,
                               outWriter As TextWriter, errWriter As TextWriter,
                               wantJson As Boolean, resultPath As String, reqId As String) As Integer
        Dim opts As Dictionary(Of String, String) = Nothing
        Dim bools As HashSet(Of String) = Nothing
        Dim parseErr As String = Nothing
        If Not ParseOptions(args, 2, {"json"}, {"result"}, opts, bools, parseErr) Then
            Return Emit(outWriter, errWriter, wantJson, resultPath, reqId, "exchange status",
                        "refused", 10, "bad-argument", parseErr, Nothing)
        End If

        Dim entry = ports.GetEntry()
        Dim takesCommands = ports.TakesCommands()
        Dim configured = entry IsNot Nothing
        Dim state = If(Not configured, "not-configured", If(entry.NeedsSignIn, "sign-in-again", "stopped"))
        Dim server = If(configured AndAlso Not String.IsNullOrWhiteSpace(entry.Server), entry.Server.Trim(), "")
        Dim functions As New List(Of String)()
        If takesCommands Then functions.Add("commands")
        If configured AndAlso Not entry.NeedsSignIn Then functions.Add("clipboard")
        Dim data As New Dictionary(Of String, Object) From {
            {"accountConfigured", configured},
            {"state", state},
            {"connected", False},
            {"server", server},
            {"since", ""},
            {"functions", String.Join(",", functions)}
        }
        Dim msg = If(configured, "Exchange account state: " & state & ".", "No exchange account is configured.")
        Return Emit(outWriter, errWriter, wantJson, resultPath, reqId, "exchange status",
                    "done", 0, Nothing, msg, data)
    End Function

    ' ---- exchange sign-in ----------------------------------------------------------------------------------------

    Private Function AcquireCliEnrollLockAsync(ports As IExchangeCliPorts, ct As CancellationToken) As Task(Of IDisposable)
        Dim provider = TryCast(ports, IExchangeCliEnrollLockProvider)
        If provider Is Nothing OrElse provider.EnrollLock() Is Nothing Then
            Return Task.FromResult(Of IDisposable)(Nothing)
        End If
        Return provider.EnrollLock().AcquireAsync(ct)
    End Function

    Private Async Function RunSignInAsync(args As String(), ports As IExchangeCliPorts, reqId As String) As Task(Of CliAnswer)
        Const Cmd As String = "exchange sign-in"
        Dim opts As Dictionary(Of String, String) = Nothing
        Dim bools As HashSet(Of String) = Nothing
        Dim parseErr As String = Nothing
        If Not ParseOptions(args, 2, {"code", "replace", "json"},
                            {"server", "connection-file", "login", "secret-file", "invitation-word-file", "fingerprint", "device-name", "result"},
                            opts, bools, parseErr) Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", parseErr)
        End If

        Dim hasServer = opts.ContainsKey("server")
        Dim hasConnFile = opts.ContainsKey("connection-file")
        If hasServer = hasConnFile Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "exchange sign-in needs exactly one of --server or --connection-file.")
        End If

        Dim secretPath = GetOpt(opts, "secret-file")
        If String.IsNullOrWhiteSpace(secretPath) Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "exchange sign-in needs --secret-file <path>.")
        End If

        Dim hasLogin = opts.ContainsKey("login")
        Dim loginArg = GetOpt(opts, "login").Trim()
        If hasLogin AndAlso loginArg.Length = 0 Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--login cannot be empty.")
        End If

        If hasServer Then
            If Not ExchangeKitSignInInput.IsValidServerAddress(opts("server").Trim()) Then
                Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--server must be a valid host:port address.")
            End If
            If Not hasLogin Then
                Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--server requires --login.")
            End If
        ElseIf String.IsNullOrWhiteSpace(opts("connection-file")) Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--connection-file cannot be empty.")
        End If

        Dim hasFp = opts.ContainsKey("fingerprint")
        Dim fpArg = GetOpt(opts, "fingerprint").Trim()
        If hasFp AndAlso Not ExchangeKitSignInInput.IsValidFingerprint(fpArg) Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--fingerprint must be a canonical SHA256: fingerprint.")
        End If

        Dim useCode = bools.Contains("code")
        Dim useSharedWord = opts.ContainsKey("invitation-word-file")
        If useSharedWord AndAlso (useCode OrElse String.IsNullOrWhiteSpace(opts("invitation-word-file"))) Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--invitation-word-file requires a path and cannot be combined with --code.")
        End If

        Dim replace = bools.Contains("replace")
        Dim secretText As String = Nothing
        Dim wordText As String = Nothing
        Try
            If Not TryReadSecretFile(secretPath, secretText) OrElse secretText.Length = 0 OrElse (useCode AndAlso secretText.Trim().Length = 0) Then
                Return CliAnswer.Refused(reqId, Cmd, 11, "target-missing", "--secret-file cannot be read or is empty.")
            End If

            If useSharedWord Then
                If Not TryReadSecretFile(opts("invitation-word-file"), wordText) OrElse wordText.Length = 0 Then
                    Return CliAnswer.Refused(reqId, Cmd, 11, "target-missing", "--invitation-word-file cannot be read or is empty.")
                End If
            End If

            Dim input As ExchangeKitSignInInput
            If hasConnFile Then
                input = ExchangeKitSignInInput.FromFile(opts("connection-file"))
                If input.Refusal = ExchangeKitInputRefusal.FileUnreadable Then
                    Return CliAnswer.Refused(reqId, Cmd, 11, "target-missing", "--connection-file cannot be read.")
                End If
                If Not input.IsUsable Then
                    Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "The connection file was not accepted.")
                End If
            Else
                input = ExchangeKitSignInInput.FromServer(opts("server").Trim())
                If Not input.IsUsable Then
                    Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--server must be a valid host:port address.")
                End If
            End If

            If useCode AndAlso input.HasInvitation Then
                Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--code cannot be combined with an invitation connection string.")
            End If
            If useSharedWord AndAlso input.HasInvitation Then
                Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--invitation-word-file cannot be combined with an invitation connection string.")
            End If

            Dim login = If(hasLogin, loginArg, If(input.Login, "").Trim())
            If login.Length = 0 Then
                Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "exchange sign-in needs --login.")
            End If

            If hasFp Then
                input = input.WithFingerprint(fpArg)
                If Not input.IsUsable Then
                    Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--fingerprint does not match or is invalid.")
                End If
            End If

            Dim registers = input.HasInvitation OrElse useSharedWord

            Using bound As New CancellationTokenSource(NetworkBoundMs)
                Try
                    Using Await AcquireCliEnrollLockAsync(ports, bound.Token).ConfigureAwait(False)
                        Dim existing = ports.GetEntry()
                        Dim sameAccount = existing IsNot Nothing AndAlso
                                          String.Equals(If(existing.Server, "").Trim(), input.Server, StringComparison.OrdinalIgnoreCase) AndAlso
                                          String.Equals(If(existing.Login, "").Trim(), login, StringComparison.OrdinalIgnoreCase)

                        If sameAccount AndAlso Not existing.NeedsSignIn AndAlso Not replace Then
                            Return CliAnswer.Done(reqId, Cmd, "Already signed in to this exchange account.",
                                                  New Dictionary(Of String, Object) From {{"outcome", "already"}})
                        End If
                        If existing IsNot Nothing AndAlso Not sameAccount AndAlso Not replace Then
                            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "Another exchange account is already configured; pass --replace to switch.")
                        End If

                        If registers Then
                            Dim issue = ExchangeKitSignInInput.CheckRegistrationPassword(secretText)
                            If issue <> ExchangeKitPasswordIssue.None Then
                                Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", PasswordIssueMessage(issue))
                            End If
                        End If

                        If existing IsNot Nothing AndAlso Not sameAccount AndAlso replace Then
                            Await ports.SignOutAsync(bound.Token).ConfigureAwait(False)
                        End If

                        Dim seenFp = ""
                        Dim confirmTrust As Func(Of String, String, Boolean) =
                            Function(hostPort As String, fp As String) As Boolean
                                seenFp = If(fp, "")
                                Return False
                            End Function
                        Dim deviceName = ExchangeDeviceName.ForSignIn(GetOpt(opts, "device-name"), If(sameAccount, existing.DeviceName, ""))

                        Dim reply As ExchangeCliSignInReply
                        If registers Then
                            reply = Await ports.RegisterAsync(input, login, secretText, deviceName, If(useSharedWord, wordText, ""), confirmTrust, bound.Token).ConfigureAwait(False)
                        ElseIf useCode Then
                            reply = Await ports.SignInWithPairingCodeAsync(input, login, secretText.Trim(), deviceName, confirmTrust, bound.Token).ConfigureAwait(False)
                        Else
                            reply = Await ports.SignInAsync(input, login, secretText, deviceName, confirmTrust, bound.Token).ConfigureAwait(False)
                        End If

                        Return MapSignInReply(reqId, Cmd, reply, registers, seenFp, bound.IsCancellationRequested)
                    End Using
                Catch ex As OperationCanceledException
                    Return CliAnswer.Failed(reqId, Cmd, 2, "timeout", "The exchange sign-in timed out.", Nothing)
                End Try
            End Using
        Finally
            secretText = Nothing
            wordText = Nothing
        End Try
    End Function

    Private Function MapSignInReply(reqId As String, cmd As String, reply As ExchangeCliSignInReply,
                                    registers As Boolean, seenFp As String, timedOut As Boolean) As CliAnswer
        If reply Is Nothing Then
            Return CliAnswer.Failed(reqId, cmd, 1, "operation-failed", "The exchange sign-in failed.", Nothing)
        End If
        Select Case reply.Outcome
            Case ExchangeKitSignInOutcome.Added
                Dim token = If(registers, "registered", "signed-in")
                Dim msg = If(registers, "Registered and signed in to the exchange account.", "Signed in to the exchange account.")
                Return CliAnswer.Done(reqId, cmd, msg, New Dictionary(Of String, Object) From {{"outcome", token}})
            Case ExchangeKitSignInOutcome.PinMismatch, ExchangeKitSignInOutcome.TrustDeclined
                Dim fpOut = If(Not String.IsNullOrEmpty(reply.SeenFingerprint), reply.SeenFingerprint, seenFp)
                Dim data As New Dictionary(Of String, Object) From {{"outcome", "untrusted"}}
                If Not String.IsNullOrEmpty(fpOut) Then data("fingerprint") = fpOut
                Dim msg = If(reply.Outcome = ExchangeKitSignInOutcome.PinMismatch,
                             "The server certificate did not match --fingerprint; nothing was sent.",
                             "The server certificate is not trusted; pass --fingerprint to trust it before signing in.")
                Return CliAnswer.Refused(reqId, cmd, 10, "bad-argument", msg, data)
            Case ExchangeKitSignInOutcome.InputRefused
                Return CliAnswer.Refused(reqId, cmd, 10, "bad-argument", "The sign-in input was not accepted.")
            Case ExchangeKitSignInOutcome.Cancelled
                If timedOut Then Return CliAnswer.Failed(reqId, cmd, 2, "timeout", "The exchange sign-in timed out.", Nothing)
                Return CliAnswer.Failed(reqId, cmd, 1, "operation-failed", "The exchange sign-in was cancelled.", Nothing)
            Case ExchangeKitSignInOutcome.JoinFailed
                Select Case reply.Failure
                    Case ExchangeKitJoinFailure.TimedOut
                        Return CliAnswer.Failed(reqId, cmd, 2, "timeout", "The exchange sign-in timed out.", Nothing)
                    Case ExchangeKitJoinFailure.Network, ExchangeKitJoinFailure.TlsFailed, ExchangeKitJoinFailure.Unanswered
                        Return CliAnswer.Failed(reqId, cmd, 15, "network", "The exchange server could not be reached.", Nothing)
                    Case ExchangeKitJoinFailure.Untrusted
                        Dim fpOut = If(Not String.IsNullOrEmpty(reply.SeenFingerprint), reply.SeenFingerprint, seenFp)
                        Dim data As New Dictionary(Of String, Object) From {{"outcome", "untrusted"}}
                        If Not String.IsNullOrEmpty(fpOut) Then data("fingerprint") = fpOut
                        Return CliAnswer.Refused(reqId, cmd, 10, "bad-argument", "The server certificate is not trusted.", data)
                    Case ExchangeKitJoinFailure.BadInput
                        Return CliAnswer.Refused(reqId, cmd, 10, "bad-argument", "Missing or invalid sign-in input.")
                    Case Else
                        Dim reason = If(String.IsNullOrWhiteSpace(reply.RefusalReason), "", " (" & reply.RefusalReason.Trim() & ")")
                        Return CliAnswer.Failed(reqId, cmd, 1, "operation-failed", "The exchange server refused the sign-in" & reason & ".", Nothing)
                End Select
            Case Else
                Return CliAnswer.Failed(reqId, cmd, 1, "operation-failed", "The exchange sign-in failed.", Nothing)
        End Select
    End Function

    Private Function PasswordIssueMessage(issue As ExchangeKitPasswordIssue) As String
        Select Case issue
            Case ExchangeKitPasswordIssue.TooShort
                Return "The password must be at least 10 characters long."
            Case ExchangeKitPasswordIssue.MissingUppercase
                Return "The password must contain an uppercase ASCII letter (A-Z)."
            Case ExchangeKitPasswordIssue.MissingLowercase
                Return "The password must contain a lowercase ASCII letter (a-z)."
            Case ExchangeKitPasswordIssue.MissingDigit
                Return "The password must contain an ASCII digit (0-9)."
            Case Else
                Return "The password does not meet the registration policy."
        End Select
    End Function

    ' ---- exchange sign-out ---------------------------------------------------------------------------------------

    Private Async Function RunSignOutAsync(args As String(), ports As IExchangeCliPorts, reqId As String) As Task(Of CliAnswer)
        Const Cmd As String = "exchange sign-out"
        Dim opts As Dictionary(Of String, String) = Nothing
        Dim bools As HashSet(Of String) = Nothing
        Dim parseErr As String = Nothing
        If Not ParseOptions(args, 2, {"yes", "json"}, {"result"}, opts, bools, parseErr) Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", parseErr)
        End If
        If Not bools.Contains("yes") Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "exchange sign-out needs --yes.")
        End If

        Dim existing = ports.GetEntry()
        If existing Is Nothing Then
            Return CliAnswer.Done(reqId, Cmd, "No exchange account is configured.",
                                  New Dictionary(Of String, Object) From {{"outcome", "none"}, {"serverTold", True}})
        End If

        Using bound As New CancellationTokenSource(NetworkBoundMs)
            Try
                Dim serverTold = Await ports.SignOutAsync(bound.Token).ConfigureAwait(False)
                Dim msg = If(serverTold, "Signed out of the exchange account.", "Signed out locally; the server could not be reached.")
                Return CliAnswer.Done(reqId, Cmd, msg,
                                      New Dictionary(Of String, Object) From {{"outcome", "signed-out"}, {"serverTold", serverTold}})
            Catch ex As OperationCanceledException
                Return CliAnswer.Failed(reqId, Cmd, 2, "timeout", "The exchange sign-out timed out.", Nothing)
            End Try
        End Using
    End Function

    ' ---- exchange link -------------------------------------------------------------------------------------------

    Private Async Function RunLinkAsync(args As String(), ports As IExchangeCliCirclePorts, errWriter As TextWriter,
                                        wantJson As Boolean, resultPath As String, reqId As String) As Task(Of CliAnswer)
        Const Cmd As String = "exchange link"
        Dim opts As Dictionary(Of String, String) = Nothing
        Dim bools As HashSet(Of String) = Nothing
        Dim parseErr As String = Nothing
        If Not ParseOptions(args, 2, {"overwrite", "json"}, {"out", "from", "device-name", "result"}, opts, bools, parseErr) Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", parseErr)
        End If
        If opts.ContainsKey("out") = opts.ContainsKey("from") Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "exchange link needs exactly one of --out or --from.")
        End If
        Dim isOut = opts.ContainsKey("out")
        If isOut AndAlso opts.ContainsKey("device-name") Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--device-name goes with --from only.")
        End If
        If Not isOut AndAlso bools.Contains("overwrite") Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--overwrite goes with --out only.")
        End If

        Dim full As String = Nothing
        Try
            Dim given = GetOpt(opts, If(isOut, "out", "from"))
            If Not String.IsNullOrWhiteSpace(given) Then full = Path.GetFullPath(given)
            If full IsNot Nothing AndAlso resultPath IsNot Nothing AndAlso
               String.Equals(full, Path.GetFullPath(resultPath), StringComparison.OrdinalIgnoreCase) Then
                Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--result cannot be the link file.")
            End If
        Catch ex As Exception When TypeOf ex Is ArgumentException OrElse TypeOf ex Is NotSupportedException OrElse
                                   TypeOf ex Is IOException OrElse TypeOf ex Is Security.SecurityException
            full = Nothing
        End Try
        If full Is Nothing Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", If(isOut, "--out", "--from") & " needs a file path.")
        End If

        If isOut Then Return Await RunLinkOutAsync(full, bools.Contains("overwrite"), ports, errWriter, wantJson, reqId).ConfigureAwait(False)
        Return Await RunLinkFromAsync(full, GetOpt(opts, "device-name"), ports, reqId).ConfigureAwait(False)
    End Function

    ' Makes the invitation, writes it for this user only and waits: the invitation lives only as long as this process.
    Private Async Function RunLinkOutAsync(full As String, overwrite As Boolean, ports As IExchangeCliCirclePorts,
                                           errWriter As TextWriter, wantJson As Boolean, reqId As String) As Task(Of CliAnswer)
        Const Cmd As String = "exchange link"
        If Directory.Exists(full) Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "--out names a folder.")
        End If
        If File.Exists(full) AndAlso Not overwrite Then
            Return CliAnswer.Refused(reqId, Cmd, 11, "exists", "--out already exists; pass --overwrite to replace it.")
        End If
        If Not Directory.Exists(Path.GetDirectoryName(full)) Then
            Return CliAnswer.Refused(reqId, Cmd, 11, "target-missing", "The folder of --out does not exist.")
        End If
        If Not ports.IsSignedIn Then
            Return CliAnswer.Refused(reqId, Cmd, 11, "target-missing", "No signed-in exchange account; run exchange sign-in first.")
        End If

        Dim written = False
        Try
            Using bound As New CancellationTokenSource(NetworkBoundMs)
                If Not Await ports.TakeConnectionAsync(bound.Token).ConfigureAwait(False) Then Return ConnectionBusy(reqId, Cmd)
                If Not ports.IsPersonal Then
                    Dim ensured = Await ports.EnsureCircleAsync(ExchangeCircleFacade.DefaultTimeoutMs, bound.Token).ConfigureAwait(False)
                    If Not ensured.Succeeded Then Return CircleRefusal(reqId, Cmd, ensured.Outcome)
                End If
                ' DEVICE-EXCHANGE 1.57 item JX: a computer that is behind makes no link.
                Dim health = Await ports.GetCircleHealthAsync(ExchangeCircleFacade.DefaultTimeoutMs, bound.Token).ConfigureAwait(False)
                If health IsNot Nothing AndAlso Not health.MayGiveSecret Then Return BehindRefusal(reqId, Cmd)
            End Using

            Dim created = Await ports.CreateCircleLinkAsync(ExchangeCircleFacade.DefaultTimeoutMs, CancellationToken.None).ConfigureAwait(False)
            If Not created.Succeeded Then Return CircleRefusal(reqId, Cmd, created.Outcome)

            Dim invite = created.Invite
            Try
                If Not TryWritePrivateLink(invite, full, overwrite) Then
                    Return CliAnswer.Failed(reqId, Cmd, 11, "target-missing", "The link file could not be written for this user only.", Nothing)
                End If
                written = True
                If Not wantJson Then errWriter.WriteLine("The link file is written; waiting for the other device to join..")

                Dim waitMs = ExchangeLink.DefaultInviteWaitMs
                If invite.ExpiresAtUnix > 0 Then
                    Dim left = (invite.ExpiresAtUnix - DateTimeOffset.UtcNow.ToUnixTimeSeconds()) * 1000L
                    waitMs = CInt(Math.Max(1000L, Math.Min(left, CLng(waitMs))))
                End If
                Dim reply = Await invite.WaitForJoinAsync(waitMs, CancellationToken.None).ConfigureAwait(False)
                If reply IsNot Nothing AndAlso reply.Succeeded Then
                    Return CliAnswer.Done(reqId, Cmd, "The other device joined.", New Dictionary(Of String, Object) From {{"outcome", "joined"}})
                End If
                Return CircleRefusal(reqId, Cmd, If(reply Is Nothing, ExchangeKitCircleOutcome.Refused, reply.Outcome))
            Finally
                invite.Dispose()
            End Try
        Catch ex As OperationCanceledException
            Return CliAnswer.Failed(reqId, Cmd, 2, "timeout", "The exchange link timed out.", Nothing)
        Finally
            ' The invitation dies with this process, so the file is useless from here on.
            If written Then TryDelete(full)
            ports.ReleaseConnectionAsync().GetAwaiter().GetResult()
        End Try
    End Function

    Private Async Function RunLinkFromAsync(full As String, typedName As String, ports As IExchangeCliCirclePorts,
                                            reqId As String) As Task(Of CliAnswer)
        Const Cmd As String = "exchange link"
        If Not File.Exists(full) Then
            Return CliAnswer.Refused(reqId, Cmd, 11, "target-missing", "--from cannot be read.")
        End If

        Dim input As ExchangeKitCircleLinkInput = Nothing
        Try
            Try
                If ExchangeLink.IsPictureFile(full) Then
                    If New FileInfo(full).Length <= 16 * 1024 * 1024 Then input = ExchangeKitCircleLinkInput.FromPicture(File.ReadAllBytes(full))
                Else
                    input = ExchangeKitCircleLinkInput.FromFile(full)
                End If
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                Return CliAnswer.Refused(reqId, Cmd, 11, "target-missing", "--from cannot be read.")
            End Try
            If input Is Nothing OrElse Not input.IsUsable Then
                Select Case If(input?.ReasonToken, "").Trim().ToLowerInvariant()
                    Case "file-io-error", "file-unreadable"
                        Return CliAnswer.Refused(reqId, Cmd, 11, "target-missing", "--from cannot be read.")
                    Case "expired"
                        Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "The link has expired; make a new one.",
                                                 New Dictionary(Of String, Object) From {{"outcome", "expired"}})
                    Case Else
                        Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "The file does not hold a usable device link.",
                                                 New Dictionary(Of String, Object) From {{"outcome", "bad-link"}})
                End Select
            End If

            Dim signedIn = ports.IsSignedIn
            Dim seenFp = ""
            Dim confirmTrust As Func(Of String, String, Boolean) =
                Function(hostPort As String, fp As String) As Boolean
                    seenFp = If(fp, "")
                    Return False
                End Function
            Try
                Using bound As New CancellationTokenSource(NetworkBoundMs)
                    If signedIn AndAlso Not Await ports.TakeConnectionAsync(bound.Token).ConfigureAwait(False) Then Return ConnectionBusy(reqId, Cmd)
                    Dim name = ExchangeDeviceName.ForSignIn(typedName, If(signedIn, ports.StoredDeviceName(), ""))
                    Dim reply = Await ports.JoinCircleByLinkAsync(input, name, ExchangeCircleFacade.DefaultTimeoutMs, confirmTrust, bound.Token).ConfigureAwait(False)
                    If reply IsNot Nothing AndAlso reply.Succeeded Then
                        ' The link works once, and a consumed link file is erased (DEVICE-EXCHANGE 1.43 section 67).
                        ' Leave an unspent file untouched when another caller's enrollment was reused (FILEDO-1903).
                        If Not reply.ReusedExisting AndAlso Not ExchangeLink.IsPictureFile(full) Then TryDelete(full)
                        Return CliAnswer.Done(reqId, Cmd, "This device is linked.", New Dictionary(Of String, Object) From {{"outcome", "joined"}})
                    End If
                    If seenFp.Length > 0 Then
                        Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument",
                                                 "The server certificate is not trusted; open the link file in FileDO Commander to confirm it.",
                                                 New Dictionary(Of String, Object) From {{"outcome", "untrusted"}, {"fingerprint", seenFp}})
                    End If
                    If reply IsNot Nothing AndAlso reply.Outcome = ExchangeKitCircleOutcome.Expired Then
                        Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "The link has expired; make a new one.",
                                                 New Dictionary(Of String, Object) From {{"outcome", "expired"}})
                    End If
                    Return CircleRefusal(reqId, Cmd, If(reply Is Nothing, ExchangeKitCircleOutcome.Refused, reply.Outcome))
                End Using
            Catch ex As OperationCanceledException
                Return CliAnswer.Failed(reqId, Cmd, 2, "timeout", "The exchange link timed out.", Nothing)
            Finally
                If signedIn Then ports.ReleaseConnectionAsync().GetAwaiter().GetResult()
            End Try
        Finally
            input?.Dispose()
        End Try
    End Function

    ' ---- exchange devices ----------------------------------------------------------------------------------------

    Private Async Function RunDevicesAsync(args As String(), ports As IExchangeCliCirclePorts, reqId As String) As Task(Of CliAnswer)
        Const Cmd As String = "exchange devices"
        Dim opts As Dictionary(Of String, String) = Nothing
        Dim bools As HashSet(Of String) = Nothing
        Dim parseErr As String = Nothing
        If Not ParseOptions(args, 2, {"json"}, {"result"}, opts, bools, parseErr) Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", parseErr)
        End If

        Dim rows As New List(Of Dictionary(Of String, Object))()
        Dim data As New Dictionary(Of String, Object) From {
            {"state", "signed-out"}, {"streamOnline", False}, {"linked", False}, {"serverSupportsLinking", True}, {"devices", rows}}
        If Not ports.IsSignedIn Then
            Return CliAnswer.Done(reqId, Cmd, "No signed-in exchange account.", data)
        End If

        Dim read = Await ports.ListMyDevicesAsync(ExchangeCircleFacade.DefaultTimeoutMs, CancellationToken.None).ConfigureAwait(False)
        If read Is Nothing OrElse read.Snapshot Is Nothing OrElse read.StaleEntry Then
            Return CliAnswer.Failed(reqId, Cmd, 1, "operation-failed", "The device list could not be read.", Nothing)
        End If
        If read.AsksAgain.HasValue Then
            Return CliAnswer.Refused(reqId, Cmd, 11, "target-missing", "The exchange account asks to sign in again.")
        End If
        Dim snap = read.Snapshot
        If snap.Unreachable Then
            Return CliAnswer.Failed(reqId, Cmd, 15, "network", "The exchange server could not be reached.", Nothing)
        End If

        data("state") = "signed-in"
        data("linked") = snap.IsPersonal
        data("serverSupportsLinking") = Not snap.ServerLacksCircle
        AddDeviceRows(rows, "this-device", snap.IsPersonal, If(snap.ThisDevice Is Nothing, Array.Empty(Of ExchangeCircleDeviceInfo)(), New ExchangeCircleDeviceInfo() {snap.ThisDevice}))
        AddDeviceRows(rows, "linked", snap.IsPersonal, snap.LinkedMembers)
        AddDeviceRows(rows, "unlinked", snap.IsPersonal, snap.UnlinkedDevices)
        AddDeviceRows(rows, "update-needed", snap.IsPersonal, snap.UpdateNeededDevices)
        AddDeviceRows(rows, "key-changed", snap.IsPersonal, snap.KeyChangedDevices)
        Dim lines As New StringBuilder()
        lines.Append(rows.Count.ToString(Globalization.CultureInfo.InvariantCulture)).Append(" device(s).")
        For Each row In rows
            lines.AppendLine().Append(row("deviceId")).Append(ControlChars.Tab).Append(row("category")).Append(ControlChars.Tab).Append(row("name"))
        Next
        Return CliAnswer.Done(reqId, Cmd, lines.ToString(), data)
    End Function

    Private Sub AddDeviceRows(rows As List(Of Dictionary(Of String, Object)), category As String, thisLinked As Boolean,
                              devices As IEnumerable(Of ExchangeCircleDeviceInfo))
        If devices Is Nothing Then Return
        For Each d In devices
            If d Is Nothing OrElse rows.Any(Function(r) String.Equals(CStr(r("deviceId")), d.DeviceId, StringComparison.Ordinal)) Then Continue For
            rows.Add(New Dictionary(Of String, Object) From {
                {"deviceId", d.DeviceId}, {"name", d.Name}, {"product", d.Product}, {"online", d.IsOnline},
                {"thisDevice", d.IsThisDevice}, {"linked", category = "linked" OrElse (category = "this-device" AndAlso thisLinked)},
                {"circleEpoch", d.CircleEpoch}, {"category", category}})
        Next
    End Sub

    ' ---- exchange device-remove ----------------------------------------------------------------------------------

    Private Async Function RunDeviceRemoveAsync(args As String(), ports As IExchangeCliCirclePorts, reqId As String) As Task(Of CliAnswer)
        Const Cmd As String = "exchange device-remove"
        Dim opts As Dictionary(Of String, String) = Nothing
        Dim bools As HashSet(Of String) = Nothing
        Dim parseErr As String = Nothing
        If Not ParseOptions(args, 2, {"yes", "json"}, {"device", "result"}, opts, bools, parseErr) Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", parseErr)
        End If
        Dim deviceId = GetOpt(opts, "device").Trim()
        If deviceId.Length = 0 Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "exchange device-remove needs --device <id>.")
        End If
        If Not bools.Contains("yes") Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "exchange device-remove needs --yes.")
        End If
        If Not ports.IsSignedIn OrElse Not ports.IsPersonal Then
            Return CliAnswer.Refused(reqId, Cmd, 11, "target-missing", "This computer has no linked devices.")
        End If

        Try
            Using bound As New CancellationTokenSource(NetworkBoundMs)
                If Not Await ports.TakeConnectionAsync(bound.Token).ConfigureAwait(False) Then Return ConnectionBusy(reqId, Cmd)
                Dim reply = Await ports.RemoveCircleMemberAsync(deviceId, ExchangeCircleFacade.DefaultTimeoutMs, bound.Token).ConfigureAwait(False)
                If reply IsNot Nothing AndAlso reply.Succeeded Then
                    Return CliAnswer.Done(reqId, Cmd, "The device was removed from the linked devices.",
                                          New Dictionary(Of String, Object) From {{"outcome", "removed"}})
                End If
                Return CircleRefusal(reqId, Cmd, If(reply Is Nothing, ExchangeKitCircleOutcome.Refused, reply.Outcome))
            End Using
        Catch ex As OperationCanceledException
            Return CliAnswer.Failed(reqId, Cmd, 2, "timeout", "The device removal timed out.", Nothing)
        Finally
            ports.ReleaseConnectionAsync().GetAwaiter().GetResult()
        End Try
    End Function

    ' ---- exchange mode -------------------------------------------------------------------------------------------

    Private Function RunMode(args As String(), ports As IExchangeCliCirclePorts, reqId As String) As CliAnswer
        Const Cmd As String = "exchange mode"
        Dim modeToken As String = Nothing
        Dim hasYes = False
        Dim parseErr As String = Nothing
        If Not ParseModeArgs(args, modeToken, hasYes, parseErr) Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", parseErr)
        End If

        Dim wanted As ExchangeKitAccessMode
        If String.Equals(modeToken, "personal", StringComparison.OrdinalIgnoreCase) Then
            wanted = ExchangeKitAccessMode.Personal
        ElseIf String.Equals(modeToken, "strict", StringComparison.OrdinalIgnoreCase) Then
            wanted = ExchangeKitAccessMode.Strict
        Else
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "exchange mode expects personal or strict.")
        End If

        If wanted = ExchangeKitAccessMode.Personal AndAlso Not hasYes Then
            Return CliAnswer.Refused(reqId, Cmd, 10, "bad-argument", "Widening access mode to personal requires --yes.")
        End If

        If Not ports.IsSignedIn Then
            Return CliAnswer.Refused(reqId, Cmd, 11, "target-missing", "No signed-in exchange account; run exchange sign-in first.")
        End If
        If Not ports.IsPersonal Then
            Return CliAnswer.Refused(reqId, Cmd, 11, "target-missing", "This computer has no linked devices.")
        End If

        Dim current = ports.GetAccessMode()
        Dim changed = (current <> wanted)
        If changed Then
            If Not ports.SetAccessMode(wanted) Then
                Return CliAnswer.Failed(reqId, Cmd, 1, "operation-failed", "The access mode could not be saved.", Nothing)
            End If
        End If
        ports.AppendModeLog(wanted, hasYes, ports.CallerPid())

        Dim token = If(wanted = ExchangeKitAccessMode.Personal, "personal", "strict")
        Dim label = If(wanted = ExchangeKitAccessMode.Personal, "Personal", "Strict")
        Dim msg As String
        If Not changed Then
            msg = "Access mode is already " & label & "."
        ElseIf wanted = ExchangeKitAccessMode.Personal Then
            msg = "Access mode changed to Personal. You can change it in Settings > Drives and network."
        Else
            msg = "Access mode changed to Strict. Stored permissions and consent prompts are active again."
        End If
        Dim data As New Dictionary(Of String, Object) From {
            {"mode", token},
            {"changed", changed}
        }
        Return CliAnswer.Done(reqId, Cmd, msg, data)
    End Function

    Private Function ParseModeArgs(args As String(), ByRef modeToken As String, ByRef hasYes As Boolean, ByRef errorText As String) As Boolean
        modeToken = Nothing
        hasYes = False
        errorText = Nothing
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim i = 2
        While i < args.Length
            Dim a = If(args(i), "")
            If a = "--" Then
                If i + 1 < args.Length Then
                    errorText = "unexpected positional argument: " & args(i + 1)
                    Return False
                End If
                Exit While
            End If
            If a.StartsWith("--", StringComparison.Ordinal) AndAlso a.Length > 2 Then
                Dim body = a.Substring(2)
                Dim eq = body.IndexOf("="c)
                Dim name = If(eq >= 0, body.Substring(0, eq), body)
                Dim hasInline = eq >= 0
                Dim inlineVal = If(eq >= 0, body.Substring(eq + 1), Nothing)
                If Not String.Equals(name, "yes", StringComparison.OrdinalIgnoreCase) AndAlso
                   Not String.Equals(name, "json", StringComparison.OrdinalIgnoreCase) AndAlso
                   Not String.Equals(name, "result", StringComparison.OrdinalIgnoreCase) Then
                    errorText = "unknown option: --" & name
                    Return False
                End If
                If Not seen.Add(name) Then
                    errorText = "option given twice: --" & name
                    Return False
                End If
                If String.Equals(name, "result", StringComparison.OrdinalIgnoreCase) Then
                    If hasInline Then
                        If String.IsNullOrWhiteSpace(inlineVal) Then
                            errorText = "--result needs a file path."
                            Return False
                        End If
                    Else
                        If i + 1 >= args.Length Then
                            errorText = "--result needs a value."
                            Return False
                        End If
                        i += 1
                    End If
                Else
                    Dim flagOn = True
                    If hasInline Then
                        If String.Equals(inlineVal, "true", StringComparison.OrdinalIgnoreCase) Then
                            flagOn = True
                        ElseIf String.Equals(inlineVal, "false", StringComparison.OrdinalIgnoreCase) Then
                            flagOn = False
                        Else
                            errorText = "--" & name & " takes true or false."
                            Return False
                        End If
                    End If
                    If String.Equals(name, "yes", StringComparison.OrdinalIgnoreCase) Then hasYes = flagOn
                End If
            ElseIf modeToken Is Nothing Then
                modeToken = a.Trim()
            Else
                errorText = "unexpected argument: " & a
                Return False
            End If
            i += 1
        End While
        If String.IsNullOrWhiteSpace(modeToken) Then
            errorText = "exchange mode needs personal or strict."
            Return False
        End If
        Return True
    End Function

    ' ---- circle helpers ------------------------------------------------------------------------------------------

    Private Function ConnectionBusy(reqId As String, cmd As String) As CliAnswer
        Return New CliAnswer With {.RequestId = reqId, .Command = cmd, .Status = "busy", .ExitCode = 11, .Reason = "busy",
            .Message = "The account connection is not available: close other FileDO Commander windows or check the network, then try again."}
    End Function

    Private Function BehindRefusal(reqId As String, cmd As String) As CliAnswer
        Return CliAnswer.Refused(reqId, cmd, 1, "operation-failed",
            "This computer is behind your other devices, so it cannot make a link now; it catches up when one of them is reachable.",
            New Dictionary(Of String, Object) From {{"outcome", "behind"}})
    End Function

    Private Function CircleRefusal(reqId As String, cmd As String, outcome As ExchangeKitCircleOutcome) As CliAnswer
        Dim data As New Dictionary(Of String, Object) From {{"outcome", outcome.ToString().ToLowerInvariant()}}
        Select Case outcome
            Case ExchangeKitCircleOutcome.Offline
                Return CliAnswer.Failed(reqId, cmd, 15, "network", "The exchange server could not be reached.", data)
            Case ExchangeKitCircleOutcome.TimedOut, ExchangeKitCircleOutcome.Expired
                Return CliAnswer.Failed(reqId, cmd, 2, "timeout", "The link expired or the server did not answer in time.", data)
            Case ExchangeKitCircleOutcome.BadInput
                Return CliAnswer.Refused(reqId, cmd, 10, "bad-argument", "The request was not accepted.", data)
            Case ExchangeKitCircleOutcome.NotOffered
                Return CliAnswer.Failed(reqId, cmd, 1, "operation-failed", "The exchange server does not offer device linking; update it.", data)
            Case ExchangeKitCircleOutcome.NotRunning
                Return ConnectionBusy(reqId, cmd)
            Case Else
                Return CliAnswer.Failed(reqId, cmd, 1, "operation-failed", "The device linking failed (" & outcome.ToString() & ").", data)
        End Select
    End Function

    ' Writes the invitation so that only the current user can read it: staged in a private folder beside the
    ' target, then moved into place, so the file is never visible half-written or with inherited rights.
    Friend Function TryWritePrivateLink(invite As IExchangeCircleLinkInvite, full As String, overwrite As Boolean) As Boolean
        Dim stageDir = Path.Combine(Path.GetDirectoryName(full), ".fdlink-" & Guid.NewGuid().ToString("N"))
        Dim stageFile = Path.Combine(stageDir, "link.fmslink")
        Try
            Dim user = WindowsIdentity.GetCurrent().User
            Dim dirRules As New DirectorySecurity()
            dirRules.SetAccessRuleProtection(True, False)
            dirRules.AddAccessRule(New FileSystemAccessRule(user, FileSystemRights.FullControl,
                                                            InheritanceFlags.ContainerInherit Or InheritanceFlags.ObjectInherit,
                                                            PropagationFlags.None, AccessControlType.Allow))
            FileSystemAclExtensions.Create(New DirectoryInfo(stageDir), dirRules)
            If Not invite.WriteToFile(stageFile) Then Return False
            Dim fileRules As New FileSecurity()
            fileRules.SetAccessRuleProtection(True, False)
            fileRules.AddAccessRule(New FileSystemAccessRule(user, FileSystemRights.FullControl, AccessControlType.Allow))
            FileSystemAclExtensions.SetAccessControl(New FileInfo(stageFile), fileRules)
            File.Move(stageFile, full, overwrite)
            Return True
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is NotSupportedException OrElse
                                   TypeOf ex Is Security.SecurityException OrElse TypeOf ex Is InvalidOperationException
            Return False
        Finally
            TryDelete(stageFile)
            Try
                If Directory.Exists(stageDir) Then Directory.Delete(stageDir)
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            End Try
        End Try
    End Function

    Private Sub TryDelete(filePath As String)
        Try
            If File.Exists(filePath) Then File.Delete(filePath)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
        End Try
    End Sub


    ' ---- helpers -------------------------------------------------------------------------------------------------

    Friend Function TryReadSecretFile(filePath As String, ByRef secret As String) As Boolean
        secret = Nothing
        If String.IsNullOrWhiteSpace(filePath) Then Return False
        Dim bytes As Byte() = Nothing
        Try
            Dim info As New FileInfo(filePath)
            If Not info.Exists OrElse info.Length > MaxSecretFileBytes Then Return False
            bytes = File.ReadAllBytes(filePath)
            Dim text = New UTF8Encoding(False, True).GetString(bytes)
            If text.Length > 0 AndAlso text(0) = ChrW(&HFEFF) Then text = text.Substring(1)
            If text.EndsWith(ControlChars.CrLf, StringComparison.Ordinal) Then
                text = text.Substring(0, text.Length - 2)
            ElseIf text.EndsWith(ControlChars.Lf, StringComparison.Ordinal) Then
                text = text.Substring(0, text.Length - 1)
            End If
            secret = text
            Return True
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is NotSupportedException OrElse
                                   TypeOf ex Is Security.SecurityException
            Return False
        Finally
            If bytes IsNot Nothing Then Array.Clear(bytes, 0, bytes.Length)
        End Try
    End Function

    Private Sub PreScanOutputOptions(args As String(), ByRef wantJson As Boolean, ByRef resultPath As String, ByRef resultError As String)
        wantJson = False
        resultPath = Nothing
        resultError = Nothing
        If args Is Nothing Then Return
        Dim i = 0
        While i < args.Length
            Dim a = If(args(i), "")
            If a = "--" Then Exit While
            If String.Equals(a, "--json", StringComparison.OrdinalIgnoreCase) OrElse
               String.Equals(a, "--json=true", StringComparison.OrdinalIgnoreCase) Then
                wantJson = True
            ElseIf String.Equals(a, "--json=false", StringComparison.OrdinalIgnoreCase) Then
                wantJson = False
            ElseIf String.Equals(a, "--result", StringComparison.OrdinalIgnoreCase) Then
                If i + 1 >= args.Length OrElse String.IsNullOrWhiteSpace(args(i + 1)) Then
                    resultError = "--result needs a file path."
                Else
                    resultPath = args(i + 1)
                    i += 1
                End If
            ElseIf a.StartsWith("--result=", StringComparison.OrdinalIgnoreCase) Then
                Dim v = a.Substring("--result=".Length)
                If String.IsNullOrWhiteSpace(v) Then
                    resultError = "--result needs a file path."
                Else
                    resultPath = v
                End If
            End If
            i += 1
        End While
    End Sub

    Private Function ParseOptions(args As String(), startIndex As Integer,
                                  boolFlags As String(), valueOptions As String(),
                                  ByRef values As Dictionary(Of String, String),
                                  ByRef bools As HashSet(Of String),
                                  ByRef errorText As String) As Boolean
        values = New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        bools = New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        errorText = Nothing
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim boolSet As New HashSet(Of String)(boolFlags, StringComparer.OrdinalIgnoreCase)
        Dim valSet As New HashSet(Of String)(valueOptions, StringComparer.OrdinalIgnoreCase)

        Dim i = startIndex
        While i < args.Length
            Dim a = If(args(i), "")
            If a = "--" Then
                If i + 1 < args.Length Then
                    errorText = "unexpected positional argument: " & args(i + 1)
                    Return False
                End If
                Exit While
            End If
            If Not a.StartsWith("--", StringComparison.Ordinal) OrElse a.Length = 2 Then
                errorText = "unexpected argument: " & a
                Return False
            End If

            Dim body = a.Substring(2)
            Dim eq = body.IndexOf("="c)
            Dim name = If(eq >= 0, body.Substring(0, eq), body)
            Dim hasInline = eq >= 0
            Dim inlineVal = If(eq >= 0, body.Substring(eq + 1), Nothing)

            If Not boolSet.Contains(name) AndAlso Not valSet.Contains(name) Then
                errorText = "unknown option: --" & name
                Return False
            End If
            If Not seen.Add(name) Then
                errorText = "option given twice: --" & name
                Return False
            End If

            If boolSet.Contains(name) Then
                If Not hasInline Then
                    bools.Add(name)
                ElseIf String.Equals(inlineVal, "true", StringComparison.OrdinalIgnoreCase) Then
                    bools.Add(name)
                ElseIf String.Equals(inlineVal, "false", StringComparison.OrdinalIgnoreCase) Then
                    ' explicit false: leave absent from bools
                Else
                    errorText = "--" & name & " takes true or false."
                    Return False
                End If
            Else
                Dim val As String
                If hasInline Then
                    val = inlineVal
                Else
                    If i + 1 >= args.Length Then
                        errorText = "--" & name & " needs a value."
                        Return False
                    End If
                    i += 1
                    val = If(args(i), "")
                End If
                values(name) = val
            End If
            i += 1
        End While
        Return True
    End Function

    Private Function GetOpt(values As Dictionary(Of String, String), name As String) As String
        Dim v As String = Nothing
        If values IsNot Nothing AndAlso values.TryGetValue(name, v) Then Return If(v, "")
        Return ""
    End Function

    Private Function WriteResultFile(targetPath As String, data As Dictionary(Of String, Object), ByRef errorText As String) As Boolean
        errorText = Nothing
        Try
            Dim full = Path.GetFullPath(targetPath)
            Dim dir = Path.GetDirectoryName(full)
            If Not String.IsNullOrEmpty(dir) Then Directory.CreateDirectory(dir)
            Dim payload = JsonSerializer.Serialize(If(data, New Dictionary(Of String, Object)()), FileJsonOptions)
            Dim bytes = New UTF8Encoding(False).GetBytes(payload)
            AtomicFile.WriteAllBytes(full, bytes)
            Return True
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is NotSupportedException OrElse
                                   TypeOf ex Is Security.SecurityException
            CommanderAppData.LogSaveFailure("ExchangeCli", targetPath, ex)
            errorText = "--result file could not be written."
            Return False
        End Try
    End Function

    Private Function VerdictFor(status As String, exitCode As Integer) As String
        If String.Equals(status, "done", StringComparison.Ordinal) OrElse String.Equals(status, "accepted", StringComparison.Ordinal) Then
            Return "Done"
        End If
        If exitCode = 16 Then Return "Stopped"
        If String.Equals(status, "failed", StringComparison.Ordinal) AndAlso (exitCode = 1 OrElse exitCode = 20 OrElse exitCode = 21) Then
            Return "Failed"
        End If
        Return "Not proven"
    End Function

    Private Function Emit(outWriter As TextWriter, errWriter As TextWriter,
                          wantJson As Boolean, resultPath As String,
                          reqId As String, cmdName As String,
                          status As String, exitCode As Integer,
                          reason As String, message As String,
                          data As Dictionary(Of String, Object)) As Integer
        If Not String.IsNullOrWhiteSpace(resultPath) Then
            Dim writeErr As String = Nothing
            If Not WriteResultFile(resultPath, data, writeErr) Then
                status = "failed"
                exitCode = 11
                reason = "target-missing"
                message = writeErr
                data = Nothing
            End If
        End If

        If wantJson Then
            Dim env As New Dictionary(Of String, Object) From {
                {"schemaVersion", SchemaVersion},
                {"requestId", If(reqId, "")},
                {"command", If(cmdName, "")},
                {"status", status},
                {"verdict", VerdictFor(status, exitCode)},
                {"exitCode", exitCode}
            }
            If Not String.IsNullOrEmpty(reason) AndAlso status <> "done" AndAlso status <> "accepted" Then
                env("reason") = reason
            End If
            If Not String.IsNullOrEmpty(message) Then env("message") = message
            If data IsNot Nothing Then env("data") = data
            outWriter.WriteLine(JsonSerializer.Serialize(env, LineJsonOptions))
        Else
            If exitCode = 0 Then
                If Not String.IsNullOrEmpty(message) Then outWriter.WriteLine(message)
            Else
                If Not String.IsNullOrEmpty(message) Then errWriter.WriteLine(message)
            End If
        End If
        Return exitCode
    End Function

    Private NotInheritable Class CliAnswer
        Public Property RequestId As String = ""
        Public Property Command As String = ""
        Public Property Status As String = "done"
        Public Property ExitCode As Integer
        Public Property Reason As String
        Public Property Message As String = ""
        Public Property Data As Dictionary(Of String, Object)

        Public Shared Function Done(reqId As String, cmd As String, msg As String, data As Dictionary(Of String, Object)) As CliAnswer
            Return New CliAnswer With {.RequestId = reqId, .Command = cmd, .Status = "done", .ExitCode = 0, .Message = msg, .Data = data}
        End Function

        Public Shared Function Refused(reqId As String, cmd As String, code As Integer, reason As String, msg As String,
                                       Optional data As Dictionary(Of String, Object) = Nothing) As CliAnswer
            Return New CliAnswer With {.RequestId = reqId, .Command = cmd, .Status = "refused", .ExitCode = code, .Reason = reason, .Message = msg, .Data = data}
        End Function

        Public Shared Function Failed(reqId As String, cmd As String, code As Integer, reason As String, msg As String,
                                      data As Dictionary(Of String, Object)) As CliAnswer
            Return New CliAnswer With {.RequestId = reqId, .Command = cmd, .Status = "failed", .ExitCode = code, .Reason = reason, .Message = msg, .Data = data}
        End Function

        Public Function WriteTo(outWriter As TextWriter, errWriter As TextWriter, wantJson As Boolean, resultPath As String) As Integer
            Return Emit(outWriter, errWriter, wantJson, resultPath, RequestId, Command, Status, ExitCode, Reason, Message, Data)
        End Function
    End Class

End Module
