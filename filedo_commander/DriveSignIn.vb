Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Reflection
Imports System.Text.RegularExpressions
Imports System.Threading

' The Google Drive sign-in of this PC for the exchange's Drive channel (FILEDO-0570, slice P1+P2 of FILEDO-0456;
' DEVICE-EXCHANGE sections 8 and 24). The OAuth work is the exchange kit's (Sza.ExchangeKit, lifted out of FMS_Win):
' the installed-app flow in the system browser with a loopback redirect on 127.0.0.1 and PKCE (S256), the one scope
' drive.appdata and nothing else, and the refresh token DPAPI-protected (current user) in the kit's per-PC folder,
' %LOCALAPPDATA%\FileDO\Commander\exchange - never the settings folder, which may be carried to another PC.
' Commander supplies the Desktop-app client pair, which the build put into the exe's metadata (FileDOCommander.vbproj,
' build.ps1, the release workflow); a build without it hides the Drive channel. Commander's own Drive log line
' passes Redact, so no token, code or client secret reaches it.
Public NotInheritable Class CommanderDrive

    Public Const ClientIdMetadataKey As String = "CommanderDriveClientId"
    Public Const ClientSecretMetadataKey As String = "CommanderDriveClientSecret"
    ' The kit's file name for the protected refresh token in the secrets folder.
    Public Const TokenFileName As String = "drive-token.dat"
    Public Const LogName As String = "drive.log"

    ' The self-test's client pair (a dummy), or Nothing to read the exe's own metadata.
    Friend Shared Property ConfigForTest As Tuple(Of String, String)

    Private Shared _signingIn As Integer

    Private Sub New()
    End Sub

    ' The pair as the build left it in the exe; "" for a value it did not set.
    Public Shared Function BuildPair() As Tuple(Of String, String)
        If ConfigForTest IsNot Nothing Then Return ConfigForTest
        Dim id = "", secret = ""
        For Each a In GetType(CommanderDrive).Assembly.GetCustomAttributes(Of AssemblyMetadataAttribute)()
            If String.Equals(a.Key, ClientIdMetadataKey, StringComparison.Ordinal) Then id = If(a.Value, "")
            If String.Equals(a.Key, ClientSecretMetadataKey, StringComparison.Ordinal) Then secret = If(a.Value, "")
        Next
        Return Tuple.Create(id, secret)
    End Function

    ' The kit's client pair, or Nothing when either half is missing (the channel then stays hidden).
    Public Shared Function ClientConfig() As ExchangeKitDriveConfig
        Dim pair = BuildPair()
        Return FromPair(pair.Item1, pair.Item2)
    End Function

    Public Shared Function FromPair(clientId As String, clientSecret As String) As ExchangeKitDriveConfig
        If String.IsNullOrWhiteSpace(clientId) OrElse String.IsNullOrWhiteSpace(clientSecret) Then Return Nothing
        Return New ExchangeKitDriveConfig(clientId.Trim(), clientSecret.Trim())
    End Function

    ' True when this build carries a client pair: only then does the menu show the Drive entries.
    Public Shared ReadOnly Property IsConfigured As Boolean
        Get
            Return ClientConfig() IsNot Nothing
        End Get
    End Property

    ' Where the kit keeps the protected refresh token of this PC.
    Public Shared Function TokenPath() As String
        Return Path.Combine(CommanderExchange.SecretsDirectory(), TokenFileName)
    End Function

    Public Shared Function LogPath() As String
        Return Path.Combine(CommanderExchange.SecretsDirectory(), LogName)
    End Function

    ' True when this PC holds a Drive sign-in for this build's client. A pure read: it creates nothing.
    Public Shared Function IsSignedIn() As Boolean
        If Not IsConfigured Then Return False
        Try
            Return CommanderExchange.Client().IsDriveSignedIn()
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is Security.Cryptography.CryptographicException OrElse TypeOf ex Is InvalidOperationException
            Return False
        End Try
    End Function

    ' The text keys of the Drive entries in the devices menu, in order: none without a client pair, the sign-in when
    ' this PC is not signed in, the sign-out when it is (pure: the self-test reads it).
    Public Shared Function MenuKeys(configured As Boolean, signedIn As Boolean) As String()
        If Not configured Then Return Array.Empty(Of String)()
        Return If(signedIn, {"drive.signOut"}, {"drive.signIn"})
    End Function

    ' True while a consent flow is open (a second click waits for it instead of opening another browser tab).
    Public Shared ReadOnly Property SigningIn As Boolean
        Get
            Return Volatile.Read(_signingIn) <> 0
        End Get
    End Property

    ' Opens Google's consent page in the system browser and waits for the loopback redirect. Nothing when a sign-in
    ' is already running.
    Public Shared Async Function SignInAsync(lang As String, Optional ct As CancellationToken = Nothing) As Task(Of ExchangeKitDriveSignInOutcome?)
        If Interlocked.Exchange(_signingIn, 1) <> 0 Then Return Nothing
        Try
            Dim outcome = Await CommanderExchange.Client().SignInToDriveAsync(AddressOf OpenBrowser, LandingHtml(lang), ct).ConfigureAwait(False)
            WriteLog("sign-in: " & outcome.ToString())
            Return outcome
        Catch ex As OperationCanceledException
            WriteLog("sign-in: cancelled")
            Return ExchangeKitDriveSignInOutcome.TimedOut
        Finally
            Volatile.Write(_signingIn, 0)
        End Try
    End Function

    ' Ends the Drive sign-in of this PC: the kit revokes the token at Google and removes its file.
    Public Shared Async Function SignOutAsync(Optional ct As CancellationToken = Nothing) As Task(Of Boolean)
        Dim told = Await CommanderExchange.Client().SignOutOfDriveAsync(ct).ConfigureAwait(False)
        WriteLog("sign-out: " & If(told, "revoked", "not confirmed"))
        Return told
    End Function

    Private Shared Function OpenBrowser(url As String) As Boolean
        Try
            Using p = Process.Start(New ProcessStartInfo(url) With {.UseShellExecute = True})
            End Using
            Return True
        Catch ex As Exception When TypeOf ex Is ComponentModel.Win32Exception OrElse TypeOf ex Is InvalidOperationException OrElse
                                   TypeOf ex Is IOException
            Return False
        End Try
    End Function

    ' The page the browser shows after Google sends it back to this PC.
    Public Shared Function LandingHtml(lang As String) As String
        Dim text = Net.WebUtility.HtmlEncode(ExchangeTexts.T("drive.landing", lang))
        Return "<!doctype html><html lang=""" & Net.WebUtility.HtmlEncode(If(lang, "en")) & """><head><meta charset=""utf-8""><title>FileDO Commander</title></head>" &
               "<body style=""font-family:Segoe UI,sans-serif;margin:3em""><p>" & text & "</p></body></html>"
    End Function

    ' The words for how a sign-in ended.
    Public Shared Function OutcomeText(outcome As ExchangeKitDriveSignInOutcome, lang As String) As String
        Select Case outcome
            Case ExchangeKitDriveSignInOutcome.Signed : Return ExchangeTexts.T("drive.signed", lang)
            Case ExchangeKitDriveSignInOutcome.ConsentDenied : Return ExchangeTexts.T("drive.denied", lang)
            Case ExchangeKitDriveSignInOutcome.TimedOut : Return ExchangeTexts.T("drive.timedOut", lang)
            Case ExchangeKitDriveSignInOutcome.NoBrowser : Return ExchangeTexts.T("drive.noBrowser", lang)
            Case ExchangeKitDriveSignInOutcome.Offline : Return ExchangeTexts.T("drive.offline", lang)
            Case ExchangeKitDriveSignInOutcome.AccountRestricted : Return ExchangeTexts.T("drive.restricted", lang)
            Case Else : Return ExchangeTexts.T("drive.failed", lang)
        End Select
    End Function

    ' Tokens, authorization codes and the client secret, wherever they stand in a line.
    Private Shared ReadOnly Secrets As New Regex(
        "(ya29\.[A-Za-z0-9._\-]+)|(1//[A-Za-z0-9._\-]+)|(GOCSPX-[A-Za-z0-9._\-]+)|(4/[0-9A-Za-z][A-Za-z0-9._\-]{10,})" &
        "|((?:access_token|refresh_token|id_token|client_secret|code|code_verifier|token)[""']?\s*[=:]\s*[""']?)[^&\s""',}]+",
        RegexOptions.IgnoreCase Or RegexOptions.CultureInvariant)

    ' The line with every secret replaced by "[redacted]".
    Public Shared Function Redact(line As String) As String
        If String.IsNullOrEmpty(line) Then Return ""
        Return Secrets.Replace(line, Function(m) If(m.Groups(5).Success, m.Groups(5).Value & "[redacted]", "[redacted]"))
    End Function

    Private Shared ReadOnly LogGate As New Object()

    ' One line of this PC's Drive log (time, then the redacted words), beside the protected token.
    Public Shared Sub WriteLog(line As String)
        Try
            SyncLock LogGate
                Directory.CreateDirectory(Path.GetDirectoryName(LogPath()))
                Dim clean = Redact(line).Replace(vbCr, " ").Replace(vbLf, " ")
                File.AppendAllText(LogPath(), DateTimeOffset.Now.ToString("yyyy-MM-ddTHH:mm:sszzz", Globalization.CultureInfo.InvariantCulture) &
                                   vbTab & clean & Environment.NewLine)
            End SyncLock
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            ' a full or locked disk does not stop the sign-in
        End Try
    End Sub
End Class
