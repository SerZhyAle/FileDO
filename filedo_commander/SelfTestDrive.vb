Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' The Google Drive sign-in in filedo_commander.exe --selftest (FILEDO-0570): the client pair the build left in the exe
' (only whether it is there - never a value), the channel hidden without one, the sign-in state of a fresh PC (signed
' out, and asking creates nothing), the protected token kept per PC apart from the settings folder, the log redaction,
' and the plain words of every way a sign-in ends. Runs in the exchange self-test's scratch places.
Friend Module SelfTestDrive

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        Check("drive:pair-needs-both", CommanderDrive.FromPair("", "s") Is Nothing AndAlso CommanderDrive.FromPair("id", " ") Is Nothing AndAlso
              CommanderDrive.FromPair(Nothing, Nothing) Is Nothing AndAlso CommanderDrive.FromPair("id", "s") IsNot Nothing)
        Dim pair = CommanderDrive.BuildPair()
        Dim both = pair.Item1 <> "" AndAlso pair.Item2 <> ""
        Check("drive:client-in-build", CommanderDrive.IsConfigured = both AndAlso (both OrElse (pair.Item1 = "" AndAlso pair.Item2 = "")),
              If(both, "set", "none: the Drive channel is hidden"))
        Check("drive:hidden-without-client", CommanderDrive.MenuKeys(False, False).Length = 0 AndAlso CommanderDrive.MenuKeys(False, True).Length = 0)
        Check("drive:menu-by-state", String.Join(",", CommanderDrive.MenuKeys(True, False)) = "drive.signIn" AndAlso
              String.Join(",", CommanderDrive.MenuKeys(True, True)) = "drive.signOut")

        ' the sign-in state of a fresh PC, with a dummy pair in the scratch places
        Dim prior = CommanderDrive.ConfigForTest
        CommanderExchange.PlacesForTest = SelfTestExchange.ScratchPlaces(root)
        CommanderDrive.ConfigForTest = Tuple.Create("selftest-client.apps.googleusercontent.com", "selftest-secret")
        CommanderExchange.ResetForTest()
        Try
            Dim secrets = CommanderExchange.SecretsDirectory()
            Dim filesBefore = If(Directory.Exists(secrets), Directory.GetFiles(secrets).Length, 0)
            Dim signed = CommanderDrive.IsSignedIn()
            Dim filesAfter = If(Directory.Exists(secrets), Directory.GetFiles(secrets).Length, 0)
            Check("drive:fresh-pc-signed-out", CommanderExchange.HostValues().DriveConfig IsNot Nothing AndAlso Not signed AndAlso
                  Not File.Exists(CommanderDrive.TokenPath()) AndAlso filesBefore = filesAfter,
                  "signed=" & signed.ToString() & ", files " & filesBefore & "->" & filesAfter)
            Check("drive:token-in-scratch", Path.GetDirectoryName(CommanderDrive.TokenPath()) = secrets AndAlso
                  Path.GetDirectoryName(CommanderDrive.LogPath()) = secrets, CommanderDrive.TokenPath())
        Finally
            CommanderDrive.ConfigForTest = prior
            CommanderExchange.ResetForTest()
        End Try

        Dim local = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "FileDO", "Commander")
        Dim defaultSecrets = CommanderExchange.DefaultSecretsDirectory()
        Check("drive:token-per-pc", defaultSecrets.StartsWith(local & "\", StringComparison.OrdinalIgnoreCase) AndAlso
              CommanderExchange.IsApartFrom(SettingsStore.DefaultFolder(AppContext.BaseDirectory), defaultSecrets) AndAlso
              CommanderExchange.IsApartFrom(SettingsStore.ResolveFolder(AppContext.BaseDirectory), defaultSecrets), defaultSecrets)

        Dim samples = {
            "refresh_token=1//0gAbC-dEf_123 ok", "Bearer ya29.a0AfB_byC-xyz.123", "client_secret=GOCSPX-AbCdEf_123",
            "{""access_token"": ""opaque-value-1"", ""expires_in"": 3599}", "code=4/0AeanS0abcdefghijk&scope=x", "code_verifier=abcDEF123-_~xyz"}
        Dim leaks = {"1//0gAbC-dEf_123", "ya29.a0AfB_byC-xyz.123", "GOCSPX-AbCdEf_123", "opaque-value-1", "4/0AeanS0abcdefghijk", "abcDEF123"}
        Dim leaked As New List(Of String)()
        For i = 0 To samples.Length - 1
            Dim r = CommanderDrive.Redact(samples(i))
            If r.Contains(leaks(i)) OrElse Not r.Contains("[redacted]") Then leaked.Add(r)
        Next
        Check("drive:log-redacts-secrets", leaked.Count = 0 AndAlso CommanderDrive.Redact("sign-in: Signed") = "sign-in: Signed" AndAlso
              CommanderDrive.Redact("refresh_token=1//x").StartsWith("refresh_token=[redacted]", StringComparison.Ordinal), String.Join(" | ", leaked))

        Dim badWords As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            For Each outcome In [Enum].GetValues(Of ExchangeKitDriveSignInOutcome)()
                Dim w = CommanderDrive.OutcomeText(outcome, lang)
                If w = "" OrElse w.StartsWith("drive.", StringComparison.Ordinal) Then badWords.Add(lang & ":" & outcome.ToString())
            Next
            Dim html = CommanderDrive.LandingHtml(lang)
            If Not html.Contains(Net.WebUtility.HtmlEncode(ExchangeTexts.T("drive.landing", lang))) OrElse html.Contains("<script") Then badWords.Add(lang & ":landing")
        Next
        Check("drive:outcome-words", badWords.Count = 0 AndAlso
              CommanderDrive.OutcomeText(ExchangeKitDriveSignInOutcome.Signed, "en") <> CommanderDrive.OutcomeText(ExchangeKitDriveSignInOutcome.ConsentDenied, "en"),
              String.Join(",", badWords))
        Dim network = {"server", "endpoint", "port", "token", "oauth", "scope", "loopback"}
        Dim happy = {"drive.signIn", "drive.signOut", "drive.waiting", "drive.landing", "drive.signed", "drive.signedOut"}
        Dim networky = happy.Where(Function(k) network.Any(Function(n) ExchangeTexts.T(k, "en").ToLowerInvariant().Contains(n))).ToList()
        Check("drive:no-network-words", networky.Count = 0, String.Join(",", networky))
    End Sub
End Module
