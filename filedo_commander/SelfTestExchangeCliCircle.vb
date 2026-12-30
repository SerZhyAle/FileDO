Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Security.AccessControl
Imports System.Security.Principal
Imports System.Text
Imports System.Threading

' The link, devices and device-remove verbs of the headless exchange CLI (FILEDO-1654), run as part of
' --selftest exchange-cli. Uses fake circle ports and scratch files only: no network, no account, no window.
Friend Module SelfTestExchangeCliCircle

    Private Const LinkSecretMarker As String = "selftest-link-secret-marker"

    Private NotInheritable Class FakeInvite
        Implements IExchangeCircleLinkInvite

        Public Target As String = ""
        Public Reply As ExchangeCircleJoinReply
        Public SeenWhileWaiting As Boolean
        Public OnlyOwnerCanRead As Boolean

        Public ReadOnly Property LinkId As String = "selftest" Implements IExchangeCircleLinkInvite.LinkId
        Public ReadOnly Property LinkText As String = LinkSecretMarker Implements IExchangeCircleLinkInvite.LinkText
        Public ReadOnly Property ExpiresAtUnix As Long = 0 Implements IExchangeCircleLinkInvite.ExpiresAtUnix

        Public Function WriteToFile(filePath As String) As Boolean Implements IExchangeCircleLinkInvite.WriteToFile
            File.WriteAllText(filePath, LinkText)
            Return True
        End Function

        Public Function WaitForJoinAsync(timeoutMs As Integer, Optional ct As CancellationToken = Nothing) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCircleLinkInvite.WaitForJoinAsync
            SeenWhileWaiting = File.Exists(Target) AndAlso File.ReadAllText(Target) = LinkText
            If SeenWhileWaiting Then
                Dim security = FileSystemAclExtensions.GetAccessControl(New FileInfo(Target))
                Dim user = WindowsIdentity.GetCurrent().User
                Dim rules = security.GetAccessRules(True, True, GetType(SecurityIdentifier)).Cast(Of FileSystemAccessRule)().ToList()
                OnlyOwnerCanRead = security.AreAccessRulesProtected AndAlso rules.Count > 0 AndAlso
                                   rules.All(Function(r) r.IdentityReference.Equals(user))
            End If
            Return Task.FromResult(Reply)
        End Function

        Public Function DisposeAsync() As ValueTask Implements IAsyncDisposable.DisposeAsync
            Return ValueTask.CompletedTask
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
        End Sub
    End Class

    Private NotInheritable Class FakePorts
        Implements IExchangeCliCirclePorts

        Public Invite As New FakeInvite()
        Public Owner As Boolean = True
        Public Personal As Boolean = True
        Public Mode As ExchangeKitAccessMode = ExchangeKitAccessMode.Personal
        Public ModeLogs As New List(Of String)()
        Public FakeCallerPid As Integer = 4321
        Public Calls As New List(Of String)()
        Public PeerName As String = "Peer"

        Public ReadOnly Property IsSignedIn As Boolean = True Implements IExchangeCliCirclePorts.IsSignedIn

        Public ReadOnly Property IsPersonal As Boolean Implements IExchangeCliCirclePorts.IsPersonal
            Get
                Return Personal
            End Get
        End Property

        Public CircleHealth As New ExchangeCircleHealthInfo()

        Public Function GetCircleHealthAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements IExchangeCliCirclePorts.GetCircleHealthAsync
            Return Task.FromResult(CircleHealth)
        End Function

        Public Function StoredDeviceName() As String Implements IExchangeCliCirclePorts.StoredDeviceName
            Return ""
        End Function

        Public Function TakeConnectionAsync(ct As CancellationToken) As Task(Of Boolean) Implements IExchangeCliCirclePorts.TakeConnectionAsync
            Calls.Add("take")
            Return Task.FromResult(Owner)
        End Function

        Public Function ReleaseConnectionAsync() As Task Implements IExchangeCliCirclePorts.ReleaseConnectionAsync
            Calls.Add("release")
            Return Task.CompletedTask
        End Function

        Public Function ListMyDevicesAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of MyDevicesReadResult) Implements IExchangeCliCirclePorts.ListMyDevicesAsync
            Dim peer As New ExchangeCircleDeviceInfo With {.DeviceId = "peer-1", .Name = PeerName, .Presence = "online", .IsLinked = True}
            Return Task.FromResult(New MyDevicesReadResult With {
                .Snapshot = New MyDevicesSnapshot With {.SignedIn = True, .IsPersonal = True,
                                                        .LinkedMembers = New ExchangeCircleDeviceInfo() {peer}}})
        End Function

        Public Function EnsureCircleAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleEnsureResult) Implements IExchangeCliCirclePorts.EnsureCircleAsync
            Calls.Add("ensure")
            Return Task.FromResult(New ExchangeCircleEnsureResult With {
                .Outcome = ExchangeKitCircleOutcome.Ok, .Status = New ExchangeCircleStatusInfo With {.IsActive = True}})
        End Function

        Public Function CreateCircleLinkAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleLinkInviteResult) Implements IExchangeCliCirclePorts.CreateCircleLinkAsync
            Calls.Add("create")
            Return Task.FromResult(New ExchangeCircleLinkInviteResult With {.Outcome = ExchangeKitCircleOutcome.Ok, .Invite = Invite})
        End Function

        Public Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                              confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCliCirclePorts.JoinCircleByLinkAsync
            Calls.Add("join")
            Return Task.FromResult(New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Ok})
        End Function

        Public Function RemoveCircleMemberAsync(deviceId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCliCirclePorts.RemoveCircleMemberAsync
            Calls.Add("remove " & deviceId)
            Return Task.FromResult(New ExchangeCircleRotationReply With {.Outcome = ExchangeKitCircleOutcome.Ok})
        End Function

        Public Function GetAccessMode() As ExchangeKitAccessMode Implements IExchangeCliCirclePorts.GetAccessMode
            Return Mode
        End Function

        Public Function SetAccessMode(newMode As ExchangeKitAccessMode) As Boolean Implements IExchangeCliCirclePorts.SetAccessMode
            Mode = newMode
            Calls.Add("mode " & newMode.ToString().ToLowerInvariant())
            Return True
        End Function

        Public Sub AppendModeLog(newMode As ExchangeKitAccessMode, hasYes As Boolean, callerPid As Integer) Implements IExchangeCliCirclePorts.AppendModeLog
            ModeLogs.Add($"exchange mode|leaves-machine|{newMode.ToString().ToLowerInvariant()}|yes={hasYes}|pid {callerPid}")
        End Sub

        Public Function CallerPid() As Integer Implements IExchangeCliCirclePorts.CallerPid
            Return FakeCallerPid
        End Function
    End Class

    Private Function Cli(ports As FakePorts, ByRef output As String, ParamArray args As String()) As Integer
        Dim outSw As New StringWriter()
        Dim errSw As New StringWriter()
        Dim code = ExchangeCli.Run(args, Nothing, outSw, errSw, ports)
        output = outSw.ToString() & vbLf & errSw.ToString()
        Return code
    End Function

    ' A well-formed FMSLINK1 text with all-zero secrets that expires in ten minutes.
    Private Function SampleLink() As String
        Dim b64 = Function(n As Integer) Convert.ToBase64String(New Byte(n - 1) {}).TrimEnd("="c).Replace("+"c, "-"c).Replace("/"c, "_"c)
        Dim fp = "SHA256:" & Convert.ToBase64String(New Byte(31) {}).TrimEnd("="c)
        Return "FMSLINK1:x=example.invalid%3A443&fp=" & Uri.EscapeDataString(fp) & "&u=lab&c=ABCDEFGH&lid=" & b64(16) &
               "&ls=" & b64(32) & "&inv=" & b64(16) & "&ik=" & b64(32) &
               "&exp=" & (DateTimeOffset.UtcNow.ToUnixTimeSeconds() + 600).ToString(Globalization.CultureInfo.InvariantCulture)
    End Function

    Friend Sub Run(root As String)
        Dim dir = Path.Combine(root, "exchange-cli-circle")
        Directory.CreateDirectory(dir)
        Dim output = ""

        Dim target = Path.Combine(dir, "out.fmslink")
        Dim ports As New FakePorts With {.Personal = False}
        ports.Invite.Target = target
        ports.Invite.Reply = New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Ok}
        Dim code = Cli(ports, output, "exchange", "link", "--out", target, "--json")
        SelfTest.Check("cli-circle:link-out-private-and-removed",
                       code = 0 AndAlso ports.Invite.SeenWhileWaiting AndAlso ports.Invite.OnlyOwnerCanRead AndAlso
                       Not File.Exists(target) AndAlso Directory.GetFileSystemEntries(dir).Length = 0 AndAlso
                       String.Join(",", ports.Calls) = "take,ensure,create,release" AndAlso
                       Not output.Contains(LinkSecretMarker, StringComparison.Ordinal),
                       "code=" & code.ToString() & " calls=" & String.Join(",", ports.Calls))

        File.WriteAllText(target, "old")
        ports = New FakePorts()
        ports.Invite.Target = target
        ports.Invite.Reply = New ExchangeCircleJoinReply With {.Outcome = ExchangeKitCircleOutcome.Expired}
        code = Cli(ports, output, "exchange", "link", "--out", target, "--overwrite", "--json")
        SelfTest.Check("cli-circle:link-out-overwrite-and-expiry", code = 2 AndAlso ports.Invite.SeenWhileWaiting AndAlso Not File.Exists(target),
                       "code=" & code.ToString())

        ports = New FakePorts With {.Owner = False}
        code = Cli(ports, output, "exchange", "link", "--out", target, "--json")
        SelfTest.Check("cli-circle:busy-connection", code = 11 AndAlso output.Contains("""busy""", StringComparison.Ordinal) AndAlso
                       Not ports.Calls.Contains("create") AndAlso ports.Calls.Contains("release"), "code=" & code.ToString())

        Dim source = Path.Combine(dir, "in.fmslink")
        File.WriteAllText(source, SampleLink(), New UTF8Encoding(False))
        ports = New FakePorts()
        code = Cli(ports, output, "exchange", "link", "--from", source, "--json")
        SelfTest.Check("cli-circle:link-from-joins-and-erases", code = 0 AndAlso ports.Calls.Contains("join") AndAlso
                       Not File.Exists(source) AndAlso Not output.Contains("FMSLINK1", StringComparison.Ordinal),
                       "code=" & code.ToString() & " " & output)

        ports = New FakePorts()
        code = Cli(ports, output, "exchange", "devices", "--json")
        SelfTest.Check("cli-circle:devices-rows", code = 0 AndAlso output.Contains("""deviceId"":""peer-1""", StringComparison.Ordinal) AndAlso
                       output.Contains("""linked"":true", StringComparison.Ordinal), output)

        ' FILEDO-1864: the captured bytes of both forms are UTF-8 and keep a Cyrillic device name.
        Dim cyrillic = ChrW(&H41D) & ChrW(&H43E) & ChrW(&H443) & ChrW(&H442)
        For Each words In {New String() {"exchange", "devices"}, New String() {"exchange", "devices", "--json"}}
            Using captured As New MemoryStream()
                code = ExchangeCli.Run(words, Nothing, ExchangeCli.Utf8Writer(captured), New StringWriter(), New FakePorts With {.PeerName = cyrillic})
                Dim text = New UTF8Encoding(False, True).GetString(captured.ToArray())
                ' The JSON form may escape the letters, so it is read back before the comparison.
                Dim kept = If(words.Length = 3, System.Text.RegularExpressions.Regex.Unescape(text), text).Contains(cyrillic, StringComparison.Ordinal)
                SelfTest.Check("cli-circle:devices-utf8-" & If(words.Length = 3, "json", "text"), code = 0 AndAlso kept, text)
            End Using
        Next

        ports = New FakePorts()
        code = Cli(ports, output, "exchange", "device-remove", "--device", "peer-1", "--yes", "--json")
        SelfTest.Check("cli-circle:device-remove", code = 0 AndAlso String.Join(",", ports.Calls) = "take,remove peer-1,release",
                       "code=" & code.ToString())

        ports = New FakePorts With {.Mode = ExchangeKitAccessMode.Strict}
        code = Cli(ports, output, "exchange", "mode", "personal", "--json")
        SelfTest.Check("cli-circle:mode-personal-needs-yes",
                       code = 10 AndAlso ports.Mode = ExchangeKitAccessMode.Strict AndAlso ports.ModeLogs.Count = 0,
                       "code=" & code.ToString() & " logs=" & ports.ModeLogs.Count.ToString())

        ports = New FakePorts With {.Mode = ExchangeKitAccessMode.Personal, .FakeCallerPid = 9876}
        Dim codeStrict = Cli(ports, output, "exchange", "mode", "strict", "--yes", "--json")
        Dim strictOut = output
        Dim codeStrictAgain = Cli(ports, output, "exchange", "mode", "strict", "--json")
        Dim strictAgainOut = output
        Dim codePersonal = Cli(ports, output, "exchange", "mode", "personal", "--yes", "--json")
        Dim personalOut = output
        Dim codeStrictNoYes = Cli(ports, output, "exchange", "mode", "strict", "--json")
        Dim strictNoYesOut = output
        SelfTest.Check("cli-circle:mode-switch-notice-and-t5",
                       codeStrict = 0 AndAlso strictOut.Contains("""mode"":""strict""", StringComparison.Ordinal) AndAlso
                       strictOut.Contains("""changed"":true", StringComparison.Ordinal) AndAlso strictOut.Contains("Strict", StringComparison.Ordinal) AndAlso
                       codeStrictAgain = 0 AndAlso strictAgainOut.Contains("""changed"":false", StringComparison.Ordinal) AndAlso
                       codePersonal = 0 AndAlso personalOut.Contains("""mode"":""personal""", StringComparison.Ordinal) AndAlso
                       personalOut.Contains("""changed"":true", StringComparison.Ordinal) AndAlso personalOut.Contains("Personal", StringComparison.Ordinal) AndAlso
                       codeStrictNoYes = 0 AndAlso strictNoYesOut.Contains("""mode"":""strict""", StringComparison.Ordinal) AndAlso
                       strictNoYesOut.Contains("""changed"":true", StringComparison.Ordinal) AndAlso
                       ports.ModeLogs.Count = 4 AndAlso ports.ModeLogs.All(Function(l) l.Contains("exchange mode", StringComparison.Ordinal) AndAlso
                                                                                        l.Contains("leaves-machine", StringComparison.Ordinal) AndAlso
                                                                                        l.Contains("pid 9876", StringComparison.Ordinal)),
                       $"codes={codeStrict}/{codeStrictAgain}/{codePersonal}/{codeStrictNoYes} logs={ports.ModeLogs.Count}")

        ports = New FakePorts With {.Personal = False}
        code = Cli(ports, output, "exchange", "mode", "strict", "--yes", "--json")
        SelfTest.Check("cli-circle:mode-unlinked-refused",
                       code = 11 AndAlso output.Contains("target-missing", StringComparison.Ordinal) AndAlso ports.Calls.Count = 0,
                       "code=" & code.ToString())

        ports = New FakePorts()
        code = Cli(ports, output, "exchange", "mode", "invalid", "--yes", "--json")
        SelfTest.Check("cli-circle:mode-bad-arg",
                       code = 10 AndAlso output.Contains("bad-argument", StringComparison.Ordinal) AndAlso ports.ModeLogs.Count = 0,
                       "code=" & code.ToString())

        Dim behindTarget = Path.Combine(dir, "behind.fmslink")
        ports = New FakePorts With {
            .Personal = True,
            .CircleHealth = New ExchangeCircleHealthInfo With {
                .IsCircleActive = True, .IsBehind = True, .ShowRelinkNote = True, .MayGiveSecret = False
            }
        }
        code = Cli(ports, output, "exchange", "link", "--out", behindTarget, "--json")
        SelfTest.Check("cli-circle:link-out-behind-refused",
                       code = 1 AndAlso output.Contains("""status"":""refused""", StringComparison.Ordinal) AndAlso
                       output.Contains("""reason"":""operation-failed""", StringComparison.Ordinal) AndAlso
                       output.Contains("""outcome"":""behind""", StringComparison.Ordinal) AndAlso
                       Not File.Exists(behindTarget) AndAlso Not ports.Calls.Contains("create") AndAlso
                       ports.Calls.Contains("take") AndAlso ports.Calls.Contains("release") AndAlso
                       Not output.Contains(LinkSecretMarker, StringComparison.Ordinal),
                       "code=" & code.ToString() & " calls=" & String.Join(",", ports.Calls))
    End Sub

End Module
