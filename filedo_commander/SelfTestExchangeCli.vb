Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Threading

' Headless exchange CLI self-tests (FILEDO-1590): runs via --selftest exchange-cli and as part of
' SelfTestExchange. Uses a mock IExchangeCliPorts and scratch files only: no network call, no real
' credentials, no registry writes outside the self-test scratch key, and zero visible windows.
Friend Module SelfTestExchangeCli

    Private Const ValidFp As String = "SHA256:AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
    Private Const OtherFp As String = "SHA256:Hx4dHBsaGRgXFhUUExIREA8ODQwLCgkIBwYFBAMCAQA"
    Private Const TestSecret As String = "S3cretPass!987654"
    Private Const TestWord As String = "InviteWord!42"
    Private Const TestLogin As String = "testuser-hidden"
    Private Const TestDeviceId As String = "dev-secret-id-999"

    Private NotInheritable Class MockPorts
        Implements IExchangeCliPorts

        Public Entry As ExchangeCliEntryInfo
        Public Listening As Boolean
        Public SignInReply As ExchangeCliSignInReply = New ExchangeCliSignInReply With {.Outcome = ExchangeKitSignInOutcome.Added}
        Public PairReply As ExchangeCliSignInReply = New ExchangeCliSignInReply With {.Outcome = ExchangeKitSignInOutcome.Added}
        Public RegisterReply As ExchangeCliSignInReply = New ExchangeCliSignInReply With {.Outcome = ExchangeKitSignInOutcome.Added}
        Public SignOutServerTold As Boolean = True
        Public ThrowOnSignIn As Exception
        Public ThrowOnSignOut As Exception
        Public TrustPromptFp As String = ""

        Public ReadOnly Calls As New List(Of String)()
        Public LastPassword As String = ""
        Public LastWord As String = ""
        Public LastLogin As String = ""
        Public LastServer As String = ""
        Public LastPinnedFp As String = ""
        Public LastDeviceName As String = ""

        Public Function GetEntry() As ExchangeCliEntryInfo Implements IExchangeCliPorts.GetEntry
            Return Entry
        End Function

        Public Function TakesCommands() As Boolean Implements IExchangeCliPorts.TakesCommands
            Return Listening
        End Function

        Public Function SignInAsync(input As ExchangeKitSignInInput, login As String, password As String, deviceName As String,
                                    confirmTrust As Func(Of String, String, Boolean),
                                    ct As CancellationToken) As Task(Of ExchangeCliSignInReply) Implements IExchangeCliPorts.SignInAsync
            Calls.Add("sign-in")
            LastLogin = login
            LastPassword = password
            LastServer = input.Server
            LastPinnedFp = input.Fingerprint
            LastDeviceName = deviceName
            If ThrowOnSignIn IsNot Nothing Then Throw ThrowOnSignIn
            If Not String.IsNullOrEmpty(TrustPromptFp) AndAlso confirmTrust IsNot Nothing Then
                Dim accepted = confirmTrust(input.Server, TrustPromptFp)
                If Not accepted Then
                    Return Task.FromResult(New ExchangeCliSignInReply With {
                        .Outcome = ExchangeKitSignInOutcome.TrustDeclined,
                        .SeenFingerprint = TrustPromptFp
                    })
                End If
            End If
            Return Task.FromResult(SignInReply)
        End Function

        Public Function SignInWithPairingCodeAsync(input As ExchangeKitSignInInput, login As String, pairingCode As String, deviceName As String,
                                                   confirmTrust As Func(Of String, String, Boolean),
                                                   ct As CancellationToken) As Task(Of ExchangeCliSignInReply) Implements IExchangeCliPorts.SignInWithPairingCodeAsync
            Calls.Add("pair")
            LastLogin = login
            LastPassword = pairingCode
            LastServer = input.Server
            LastPinnedFp = input.Fingerprint
            LastDeviceName = deviceName
            If ThrowOnSignIn IsNot Nothing Then Throw ThrowOnSignIn
            Return Task.FromResult(PairReply)
        End Function

        Public Function RegisterAsync(input As ExchangeKitSignInInput, login As String, password As String, deviceName As String,
                                      sharedInvitationWord As String, confirmTrust As Func(Of String, String, Boolean),
                                      ct As CancellationToken) As Task(Of ExchangeCliSignInReply) Implements IExchangeCliPorts.RegisterAsync
            Calls.Add("register")
            LastLogin = login
            LastPassword = password
            LastWord = sharedInvitationWord
            LastServer = input.Server
            LastPinnedFp = input.Fingerprint
            LastDeviceName = deviceName
            If ThrowOnSignIn IsNot Nothing Then Throw ThrowOnSignIn
            Return Task.FromResult(RegisterReply)
        End Function

        Public Function SignOutAsync(ct As CancellationToken) As Task(Of Boolean) Implements IExchangeCliPorts.SignOutAsync
            Calls.Add("sign-out")
            If ThrowOnSignOut IsNot Nothing Then Throw ThrowOnSignOut
            Entry = Nothing
            Return Task.FromResult(SignOutServerTold)
        End Function
    End Class

    Private NotInheritable Class CliRun
        Public Code As Integer
        Public StdOut As String = ""
        Public StdErr As String = ""

        Public ReadOnly Property Combined As String
            Get
                Return StdOut & vbLf & StdErr
            End Get
        End Property
    End Class

    Private Function RunCli(ports As MockPorts, ParamArray args As String()) As CliRun
        Dim outSw As New StringWriter()
        Dim errSw As New StringWriter()
        Dim code = ExchangeCli.Run(args, ports, outSw, errSw)
        Return New CliRun With {.Code = code, .StdOut = outSw.ToString(), .StdErr = errSw.ToString()}
    End Function

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private Function JsonProp(json As String, ParamArray path As String()) As String
        If String.IsNullOrWhiteSpace(json) Then Return Nothing
        Try
            Using doc = JsonDocument.Parse(json)
                Dim el = doc.RootElement
                For Each key In path
                    If el.ValueKind <> JsonValueKind.Object OrElse Not el.TryGetProperty(key, el) Then Return Nothing
                Next
                If el.ValueKind = JsonValueKind.String Then Return el.GetString()
                Return el.GetRawText()
            End Using
        Catch
            Return Nothing
        End Try
    End Function

    Private Function NoLeaks(text As String) As Boolean
        If String.IsNullOrEmpty(text) Then Return True
        Return Not text.Contains(TestSecret, StringComparison.Ordinal) AndAlso
               Not text.Contains(TestWord, StringComparison.Ordinal) AndAlso
               Not text.Contains(TestLogin, StringComparison.Ordinal) AndAlso
               Not text.Contains(TestDeviceId, StringComparison.Ordinal)
    End Function

    Friend Sub Run(root As String)
        Dim dir = Path.Combine(root, "exchange-cli")
        Directory.CreateDirectory(dir)
        SelfTestExchangeCliCircle.Run(root)
        Dim secretFile = Path.Combine(dir, "secret.txt")
        ' Write UTF-8 with BOM and trailing CRLF to verify single-read stripping.
        File.WriteAllBytes(secretFile, New UTF8Encoding(True).GetBytes(TestSecret & vbCrLf))
        Dim weakFile = Path.Combine(dir, "weak.txt")
        File.WriteAllText(weakFile, "short", New UTF8Encoding(False))
        Dim emptyFile = Path.Combine(dir, "empty.txt")
        File.WriteAllText(emptyFile, "", New UTF8Encoding(False))
        Dim wordFile = Path.Combine(dir, "word.txt")
        File.WriteAllText(wordFile, TestWord & vbLf, New UTF8Encoding(False))
        Dim codeFile = Path.Combine(dir, "code.txt")
        File.WriteAllText(codeFile, "  123456  " & vbCrLf, New UTF8Encoding(False))
        Dim badConnFile = Path.Combine(dir, "bad.fmsexch")
        File.WriteAllText(badConnFile, "not-a-connection-string", New UTF8Encoding(False))

        CheckArgValidation(secretFile, wordFile)
        CheckMissingFiles(dir, badConnFile)
        CheckStatusAndRemoteParity()
        CheckSignInSecretsAndModes(dir, secretFile, weakFile, wordFile, codeFile)
        CheckAlreadyAndReplace(secretFile)
        CheckUntrustedRefusal(secretFile)
        CheckExitCodes(secretFile)
        CheckSignOut()
        CheckResultFileAtomicity(dir, secretFile)
        CheckLocalOnlyManifest()
    End Sub

    Private Sub CheckArgValidation(secretFile As String, wordFile As String)
        Dim p As New MockPorts()
        Dim r1 = RunCli(p, "exchange")
        Dim r2 = RunCli(p, "exchange", "bogus", "--json")
        Dim r3 = RunCli(p, "exchange", "sign-in", "--secret-file", secretFile, "--json")
        Dim r4 = RunCli(p, "exchange", "sign-in", "--server", "bad-addr", "--login", TestLogin, "--secret-file", secretFile, "--json")
        Dim r5 = RunCli(p, "exchange", "sign-in", "--server", "ex.example.org:443", "--secret-file", secretFile, "--json")
        Dim r6 = RunCli(p, "exchange", "sign-in", "--server", "ex.example.org:443", "--connection-file", secretFile, "--login", TestLogin, "--secret-file", secretFile, "--json")
        Dim r7 = RunCli(p, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin, "--secret-file", secretFile, "--fingerprint", "MD5:bad", "--json")
        Dim r8 = RunCli(p, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin, "--secret-file", secretFile, "--code", "--invitation-word-file", wordFile, "--json")
        Dim r9 = RunCli(p, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin, "--unknown", "--secret-file", secretFile, "--json")
        Dim r10 = RunCli(p, "exchange", "status", "--extra", "--json")
        Dim ok = r1.Code = 10 AndAlso r2.Code = 10 AndAlso r3.Code = 10 AndAlso r4.Code = 10 AndAlso r5.Code = 10 AndAlso
                 r6.Code = 10 AndAlso r7.Code = 10 AndAlso r8.Code = 10 AndAlso r9.Code = 10 AndAlso r10.Code = 10 AndAlso
                 p.Calls.Count = 0 AndAlso NoLeaks(r4.Combined & r5.Combined & r6.Combined & r7.Combined & r8.Combined)
        Check("exch-cli:arg-validation", ok,
              $"{r1.Code},{r2.Code},{r3.Code},{r4.Code},{r5.Code},{r6.Code},{r7.Code},{r8.Code},{r9.Code},{r10.Code} calls={p.Calls.Count}")
    End Sub

    Private Sub CheckMissingFiles(dir As String, badConnFile As String)
        Dim p As New MockPorts()
        Dim missing = Path.Combine(dir, "does-not-exist.txt")
        Dim empty = Path.Combine(dir, "empty.txt")
        Dim r1 = RunCli(p, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin, "--secret-file", missing, "--json")
        Dim r2 = RunCli(p, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin, "--secret-file", empty, "--json")
        Dim r3 = RunCli(p, "exchange", "sign-in", "--connection-file", missing, "--login", TestLogin, "--secret-file", badConnFile, "--json")
        Dim r4 = RunCli(p, "exchange", "sign-in", "--connection-file", badConnFile, "--login", TestLogin, "--secret-file", badConnFile, "--json")
        Dim r5 = RunCli(p, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin, "--secret-file", badConnFile, "--invitation-word-file", missing, "--json")
        Dim ok = r1.Code = 11 AndAlso r2.Code = 11 AndAlso r3.Code = 11 AndAlso r4.Code = 10 AndAlso r5.Code = 11 AndAlso p.Calls.Count = 0
        Check("exch-cli:missing-and-unreadable-files", ok, $"{r1.Code},{r2.Code},{r3.Code},{r4.Code},{r5.Code}")
    End Sub

    Private Sub CheckStatusAndRemoteParity()
        Dim p As New MockPorts()
        Dim rOff = RunCli(p, "exchange", "status", "--json")
        Dim offOk = rOff.Code = 0 AndAlso JsonProp(rOff.StdOut, "data", "accountConfigured") = "false" AndAlso
                    JsonProp(rOff.StdOut, "data", "state") = "not-configured" AndAlso
                    JsonProp(rOff.StdOut, "data", "connected") = "false" AndAlso
                    JsonProp(rOff.StdOut, "data", "server") = "" AndAlso
                    JsonProp(rOff.StdOut, "data", "since") = "" AndAlso
                    JsonProp(rOff.StdOut, "data", "functions") = ""

        p.Entry = New ExchangeCliEntryInfo With {.EntryId = "e1", .Server = "media.example.org:443", .Login = TestLogin, .NeedsSignIn = False}
        p.Listening = True
        Dim rOn = RunCli(p, "exchange", "status", "--json")
        Dim onOk = rOn.Code = 0 AndAlso JsonProp(rOn.StdOut, "data", "accountConfigured") = "true" AndAlso
                   JsonProp(rOn.StdOut, "data", "state") = "stopped" AndAlso
                   JsonProp(rOn.StdOut, "data", "connected") = "false" AndAlso
                   JsonProp(rOn.StdOut, "data", "server") = "media.example.org:443" AndAlso
                   JsonProp(rOn.StdOut, "data", "since") = "" AndAlso
                   JsonProp(rOn.StdOut, "data", "functions") = "commands,clipboard" AndAlso
                   NoLeaks(rOn.StdOut) AndAlso Not rOn.StdOut.Contains("fingerprint", StringComparison.OrdinalIgnoreCase) AndAlso
                   Not rOn.StdOut.Contains("deviceId", StringComparison.OrdinalIgnoreCase) AndAlso
                   Not rOn.StdOut.Contains("token", StringComparison.OrdinalIgnoreCase)

        p.Entry.NeedsSignIn = True
        p.Listening = False
        Dim rAgain = RunCli(p, "exchange", "status", "--json")
        Dim againOk = rAgain.Code = 0 AndAlso JsonProp(rAgain.StdOut, "data", "state") = "sign-in-again" AndAlso
                      JsonProp(rAgain.StdOut, "data", "server") = "media.example.org:443" AndAlso
                      JsonProp(rAgain.StdOut, "data", "functions") = "" AndAlso NoLeaks(rAgain.StdOut)

        Dim remote = ExchangeCommands.ExchangeStatusJsonFor("media.example.org:443", True, True)
        Dim remoteOk = JsonProp(remote, "connected") = "true" AndAlso JsonProp(remote, "server") = "media.example.org:443" AndAlso
                       JsonProp(remote, "since") = "" AndAlso JsonProp(remote, "functions") = "commands,clipboard"

        Check("exch-cli:status-and-remote-parity", offOk AndAlso onOk AndAlso againOk AndAlso remoteOk,
              $"off={offOk} on={onOk} again={againOk} remote={remoteOk} remoteJson={remote}")
    End Sub

    Private Sub CheckSignInSecretsAndModes(dir As String, secretFile As String, weakFile As String, wordFile As String, codeFile As String)
        ' 1. Normal sign-in: strips BOM + CRLF, pins --fingerprint, never leaks secret or login.
        Dim p As New MockPorts()
        Dim r = RunCli(p, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin,
                       "--secret-file", secretFile, "--fingerprint", ValidFp, "--device-name", "DeskPC", "--json")
        Dim okNormal = r.Code = 0 AndAlso JsonProp(r.StdOut, "data", "outcome") = "signed-in" AndAlso
                       p.Calls.SequenceEqual({"sign-in"}) AndAlso p.LastPassword = TestSecret AndAlso
                       p.LastPinnedFp = ValidFp AndAlso p.LastDeviceName = "DeskPC" AndAlso NoLeaks(r.Combined)

        ' 2. Pairing code mode (--code).
        Dim pCode As New MockPorts()
        Dim rCode = RunCli(pCode, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin,
                           "--secret-file", codeFile, "--code", "--json")
        Dim okCode = rCode.Code = 0 AndAlso JsonProp(rCode.StdOut, "data", "outcome") = "signed-in" AndAlso
                     pCode.Calls.SequenceEqual({"pair"}) AndAlso pCode.LastPassword = "123456" AndAlso NoLeaks(rCode.Combined)

        ' 3. Shared invitation word registration: weak password refused before network.
        Dim pWeak As New MockPorts()
        Dim rWeak = RunCli(pWeak, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin,
                           "--secret-file", weakFile, "--invitation-word-file", wordFile, "--json")
        Dim okWeak = rWeak.Code = 10 AndAlso pWeak.Calls.Count = 0 AndAlso NoLeaks(rWeak.Combined) AndAlso
                     Not rWeak.Combined.Contains("short", StringComparison.Ordinal)

        ' 4. Shared invitation word registration: valid password succeeds with outcome "registered".
        Dim pReg As New MockPorts()
        Dim rReg = RunCli(pReg, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin,
                          "--secret-file", secretFile, "--invitation-word-file", wordFile, "--json")
        Dim okReg = rReg.Code = 0 AndAlso JsonProp(rReg.StdOut, "data", "outcome") = "registered" AndAlso
                    pReg.Calls.SequenceEqual({"register"}) AndAlso pReg.LastWord = TestWord AndAlso
                    pReg.LastPassword = TestSecret AndAlso NoLeaks(rReg.Combined)

        Check("exch-cli:sign-in-secrets-and-modes", okNormal AndAlso okCode AndAlso okWeak AndAlso okReg,
              $"normal={okNormal} code={okCode} weak={okWeak} reg={okReg}")
    End Sub

    Private Sub CheckAlreadyAndReplace(secretFile As String)
        ' Same server + login without --replace -> exit 0, outcome "already", nothing sent.
        Dim p1 As New MockPorts() With {
            .Entry = New ExchangeCliEntryInfo With {.EntryId = "e1", .Server = "ex.example.org:443", .Login = TestLogin, .NeedsSignIn = False}
        }
        Dim r1 = RunCli(p1, "exchange", "sign-in", "--server", "EX.EXAMPLE.ORG:443", "--login", TestLogin,
                        "--secret-file", secretFile, "--json")
        Dim okAlready = r1.Code = 0 AndAlso JsonProp(r1.StdOut, "data", "outcome") = "already" AndAlso
                        p1.Calls.Count = 0 AndAlso NoLeaks(r1.Combined)

        ' Different server/login without --replace -> exit 10, nothing sent.
        Dim p2 As New MockPorts() With {
            .Entry = New ExchangeCliEntryInfo With {.EntryId = "e1", .Server = "other.example.org:443", .Login = "other", .NeedsSignIn = False}
        }
        Dim r2 = RunCli(p2, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin,
                        "--secret-file", secretFile, "--json")
        Dim okRefused = r2.Code = 10 AndAlso p2.Calls.Count = 0 AndAlso NoLeaks(r2.Combined)

        ' Different server/login with --replace -> sign-out runs BEFORE sign-in.
        Dim p3 As New MockPorts() With {
            .Entry = New ExchangeCliEntryInfo With {.EntryId = "e1", .Server = "other.example.org:443", .Login = "other", .NeedsSignIn = False}
        }
        Dim r3 = RunCli(p3, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin,
                        "--secret-file", secretFile, "--replace", "--json")
        Dim okReplace = r3.Code = 0 AndAlso JsonProp(r3.StdOut, "data", "outcome") = "signed-in" AndAlso
                        p3.Calls.SequenceEqual({"sign-out", "sign-in"}) AndAlso NoLeaks(r3.Combined)

        Check("exch-cli:already-vs-replace", okAlready AndAlso okRefused AndAlso okReplace,
              $"already={okAlready} refused={okRefused} replace={okReplace} calls={String.Join(",", p3.Calls)}")
    End Sub

    Private Sub CheckUntrustedRefusal(secretFile As String)
        ' TrustDeclined via confirmTrust callback returns untrusted + presented fingerprint, exit 10, no secret leak.
        Dim p1 As New MockPorts() With {.TrustPromptFp = OtherFp}
        Dim r1 = RunCli(p1, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin,
                        "--secret-file", secretFile, "--json")
        Dim okTrust = r1.Code = 10 AndAlso JsonProp(r1.StdOut, "data", "outcome") = "untrusted" AndAlso
                      JsonProp(r1.StdOut, "data", "fingerprint") = OtherFp AndAlso NoLeaks(r1.Combined)

        ' PinMismatch returns untrusted + SeenFingerprint, exit 10, no secret leak.
        Dim p2 As New MockPorts() With {
            .SignInReply = New ExchangeCliSignInReply With {
                .Outcome = ExchangeKitSignInOutcome.PinMismatch,
                .SeenFingerprint = OtherFp
            }
        }
        Dim r2 = RunCli(p2, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin,
                        "--secret-file", secretFile, "--fingerprint", ValidFp, "--json")
        Dim okPin = r2.Code = 10 AndAlso JsonProp(r2.StdOut, "data", "outcome") = "untrusted" AndAlso
                    JsonProp(r2.StdOut, "data", "fingerprint") = OtherFp AndAlso NoLeaks(r2.Combined)

        Check("exch-cli:untrusted-refusal", okTrust AndAlso okPin, $"trust={okTrust} pin={okPin}")
    End Sub

    Private Sub CheckExitCodes(secretFile As String)
        Dim pNet As New MockPorts() With {
            .SignInReply = New ExchangeCliSignInReply With {.Outcome = ExchangeKitSignInOutcome.JoinFailed, .Failure = ExchangeKitJoinFailure.Network}
        }
        Dim pTls As New MockPorts() With {
            .SignInReply = New ExchangeCliSignInReply With {.Outcome = ExchangeKitSignInOutcome.JoinFailed, .Failure = ExchangeKitJoinFailure.TlsFailed}
        }
        Dim pTo As New MockPorts() With {
            .SignInReply = New ExchangeCliSignInReply With {.Outcome = ExchangeKitSignInOutcome.JoinFailed, .Failure = ExchangeKitJoinFailure.TimedOut}
        }
        Dim pRef As New MockPorts() With {
            .SignInReply = New ExchangeCliSignInReply With {.Outcome = ExchangeKitSignInOutcome.JoinFailed, .Failure = ExchangeKitJoinFailure.Refused, .RefusalReason = "bad-credentials"}
        }
        Dim pCancel As New MockPorts() With {.ThrowOnSignIn = New OperationCanceledException()}

        Dim rNet = RunCli(pNet, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin, "--secret-file", secretFile, "--json")
        Dim rTls = RunCli(pTls, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin, "--secret-file", secretFile, "--json")
        Dim rTo = RunCli(pTo, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin, "--secret-file", secretFile, "--json")
        Dim rRef = RunCli(pRef, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin, "--secret-file", secretFile, "--json")
        Dim rCancel = RunCli(pCancel, "exchange", "sign-in", "--server", "ex.example.org:443", "--login", TestLogin, "--secret-file", secretFile, "--json")

        Dim ok = rNet.Code = 15 AndAlso rTls.Code = 15 AndAlso rTo.Code = 2 AndAlso rRef.Code = 1 AndAlso rCancel.Code = 2 AndAlso
                 NoLeaks(rNet.Combined & rTls.Combined & rTo.Combined & rRef.Combined & rCancel.Combined)
        Check("exch-cli:exit-codes", ok, $"{rNet.Code},{rTls.Code},{rTo.Code},{rRef.Code},{rCancel.Code}")
    End Sub

    Private Sub CheckSignOut()
        Dim pNoYes As New MockPorts() With {
            .Entry = New ExchangeCliEntryInfo With {.EntryId = "e1", .Server = "ex.example.org:443", .Login = TestLogin}
        }
        Dim rNoYes = RunCli(pNoYes, "exchange", "sign-out", "--json")
        Dim okNoYes = rNoYes.Code = 10 AndAlso pNoYes.Calls.Count = 0

        Dim pNone As New MockPorts()
        Dim rNone = RunCli(pNone, "exchange", "sign-out", "--yes", "--json")
        Dim okNone = rNone.Code = 0 AndAlso JsonProp(rNone.StdOut, "data", "outcome") = "none" AndAlso
                     JsonProp(rNone.StdOut, "data", "serverTold") = "true" AndAlso pNone.Calls.Count = 0

        Dim pTold As New MockPorts() With {
            .Entry = New ExchangeCliEntryInfo With {.EntryId = "e1", .Server = "ex.example.org:443", .Login = TestLogin},
            .SignOutServerTold = True
        }
        Dim rTold = RunCli(pTold, "exchange", "sign-out", "--yes", "--json")
        Dim okTold = rTold.Code = 0 AndAlso JsonProp(rTold.StdOut, "data", "outcome") = "signed-out" AndAlso
                     JsonProp(rTold.StdOut, "data", "serverTold") = "true" AndAlso pTold.Calls.SequenceEqual({"sign-out"})

        Dim pOffline As New MockPorts() With {
            .Entry = New ExchangeCliEntryInfo With {.EntryId = "e1", .Server = "ex.example.org:443", .Login = TestLogin},
            .SignOutServerTold = False
        }
        Dim rOffline = RunCli(pOffline, "exchange", "sign-out", "--yes", "--json")
        Dim okOffline = rOffline.Code = 0 AndAlso JsonProp(rOffline.StdOut, "data", "outcome") = "signed-out" AndAlso
                        JsonProp(rOffline.StdOut, "data", "serverTold") = "false" AndAlso pOffline.Calls.SequenceEqual({"sign-out"})

        Check("exch-cli:sign-out", okNoYes AndAlso okNone AndAlso okTold AndAlso okOffline,
              $"noYes={okNoYes} none={okNone} told={okTold} offline={okOffline}")
    End Sub

    Private Sub CheckResultFileAtomicity(dir As String, secretFile As String)
        Dim outDir = Path.Combine(dir, "results")
        Dim statusFile = Path.Combine(outDir, "status.json")
        Dim untrustedFile = Path.Combine(outDir, "untrusted.json")
        Dim p As New MockPorts() With {
            .Entry = New ExchangeCliEntryInfo With {.EntryId = "e1", .Server = "res.example.org:443", .Login = TestLogin},
            .Listening = True
        }
        Dim r1 = RunCli(p, "exchange", "status", "--result", statusFile)
        Dim statusRaw = If(File.Exists(statusFile), File.ReadAllText(statusFile), "")
        Dim okStatus = r1.Code = 0 AndAlso JsonProp(statusRaw, "server") = "res.example.org:443" AndAlso
                       JsonProp(statusRaw, "state") = "stopped" AndAlso NoLeaks(statusRaw)

        Dim p2 As New MockPorts() With {.TrustPromptFp = OtherFp}
        Dim r2 = RunCli(p2, "exchange", "sign-in", "--server", "res.example.org:443", "--login", TestLogin,
                        "--secret-file", secretFile, "--result", untrustedFile)
        Dim untrustedRaw = If(File.Exists(untrustedFile), File.ReadAllText(untrustedFile), "")
        Dim okUntrusted = r2.Code = 10 AndAlso JsonProp(untrustedRaw, "outcome") = "untrusted" AndAlso
                          JsonProp(untrustedRaw, "fingerprint") = OtherFp AndAlso NoLeaks(untrustedRaw)

        Dim leftovers = Directory.GetFiles(outDir, "*.tmp")
        Check("exch-cli:result-file-atomic", okStatus AndAlso okUntrusted AndAlso leftovers.Length = 0,
              $"status={okStatus} untrusted={okUntrusted} tmp={leftovers.Length}")
    End Sub

    Private Sub CheckLocalOnlyManifest()
        Dim manifest = CommanderManifest.ManifestJson("en")
        Dim ok = Not String.IsNullOrEmpty(manifest) AndAlso
                 manifest.Contains("""exchange status""", StringComparison.Ordinal) AndAlso
                 Not manifest.Contains("""exchange sign-in""", StringComparison.Ordinal) AndAlso
                 Not manifest.Contains("""exchange sign-out""", StringComparison.Ordinal) AndAlso
                 Not manifest.Contains("""exchange link""", StringComparison.Ordinal) AndAlso
                 Not manifest.Contains("""exchange devices""", StringComparison.Ordinal) AndAlso
                 Not manifest.Contains("""exchange device-remove""", StringComparison.Ordinal) AndAlso
                 Not manifest.Contains("""exchange mode""", StringComparison.Ordinal)
        Check("exch-cli:local-only-manifest", ok, If(manifest Is Nothing, "manifest missing", "ok=" & ok))
    End Sub

End Module
