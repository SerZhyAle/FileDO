Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json
Imports System.Threading
Imports System.Windows.Media
Imports Sza.UiKit.Model

' Commands from circle members with no question (FILEDO-1653): runs inside --selftest exchange-circle. The circle is
' a double, the registry and secrets are scratch ones, and no window is made.
Friend Module SelfTestPersonalCommands

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        CommanderExchange.PlacesForTest = SelfTestExchange.ScratchPlaces(root)
        CommanderExchange.ResetForTest()
        Dim savedSwitch = ExchangeCommands.TakesCommands()
        Try
            ExchangeCommands.SetTakesCommands(False)
            ExchangeCommands.MemberForTest = Function(id) id = "member-1"
            CheckListensAndReports()
            CheckAdmission(root)
            CheckUnlinkedPeerWithGrant(root)
            CheckWindowAndStoredSettings(root)
            CheckGrantSurvivesRoundTrip(root)
            CheckSettingsChoiceAndImportRefused(root)
            CheckRemoteModeRefused()
            CheckManifestVerbs()
        Finally
            ExchangeCircle.ResetForTest()
            ExchangeCommands.PersonalForTest = Nothing
            ExchangeCommands.LinkedForTest = Nothing
            ExchangeCommands.AccessModeForTest = Nothing
            ExchangeCommands.MemberForTest = Nothing
            ExchangeCommands.SetTakesCommands(savedSwitch)
        End Try
    End Sub

    Private Sub Link(isLinked As Boolean)
        ExchangeCommands.PersonalForTest = Function() isLinked
    End Sub

    Private Sub CheckListensAndReports()
        Dim seen As New List(Of String)()
        Dim ok = True
        For Each switchOn In {False, True}
            ExchangeCommands.SetTakesCommands(switchOn)
            For Each linked In {False, True}
                Link(linked)
                Dim wanted = switchOn OrElse linked
                Dim status = ExchangeCommands.StatusJson("1.0")
                Dim exchange = ExchangeCommands.ExchangeStatusJson()
                ok = ok AndAlso ExchangeCommands.ListensNow() = wanted AndAlso
                     status.Contains("""listening"":" & If(wanted, "true", "false")) AndAlso exchange.Contains("commands") = wanted
                seen.Add($"switch={switchOn} linked={linked} listens={ExchangeCommands.ListensNow()}")
            Next
        Next
        ExchangeCommands.SetTakesCommands(False)
        Check("personal:listens-and-reports", ok, String.Join("; ", seen))
    End Sub

    Private Function Ask(deviceId As String, open As Func(Of String, Boolean)) As Boolean
        Dim reply = ExchangeCommands.AdmitAndAnswerAsync("version", "{}", deviceId, "Phone", "1.0", open).GetAwaiter().GetResult()
        Return AnswerOf(reply) <> AnswerOf(ExchangeKitCommandReply.NotPermitted())
    End Function

    ' The kit keeps the reply's answer internal.
    Private Function AnswerOf(reply As ExchangeKitCommandReply) As String
        Dim answer = reply.GetType().GetField("Answer", Reflection.BindingFlags.Instance Or Reflection.BindingFlags.Public Or Reflection.BindingFlags.NonPublic)?.GetValue(reply)
        Return If(answer Is Nothing, "(no answer)", JsonSerializer.Serialize(answer, answer.GetType()))
    End Function

    Private Sub CheckAdmission(root As String)
        Dim open = Function(p As String) True
        Link(True)
        Dim member = Ask("member-1", open)
        Dim stranger = Ask("stranger-1", open)
        Dim asked = 0
        Dim gate = ExchangeCommands.ConfirmGate(Function(c, ct)
                                                    asked += 1
                                                    Return Task.FromResult(True)
                                                End Function)
        Dim offAnswer = gate(Nothing, CancellationToken.None).GetAwaiter().GetResult()
        Dim offAsked = asked
        ExchangeCommands.SetTakesCommands(True)
        Dim onAnswer = gate(Nothing, CancellationToken.None).GetAwaiter().GetResult()
        ExchangeCommands.SetTakesCommands(False)
        Link(False)
        Dim unlinked = Ask("member-1", open)
        Check("personal:member-runs-stranger-refused", member AndAlso Not stranger AndAlso Not unlinked,
              $"member={member} stranger={stranger} unlinked={unlinked}")
        Check("personal:no-question-while-off", Not offAnswer AndAlso offAsked = 0 AndAlso onAnswer AndAlso asked = 1,
              $"off={offAnswer}/{offAsked} on={onAnswer}/{asked}")
    End Sub

    ' A device outside the circle that still has a stored grant (FILEDO-1764): the kit is given the live rule-8
    ' switch, and with it off Commander's own handlers answer not permitted too. The kit's judge itself (the
    ' "commands" answer, exit 12, the mixed-account targets) is internal to Sza.ExchangeKit and tested there.
    Private Sub CheckUnlinkedPeerWithGrant(root As String)
        Dim grants = ExternalControlStore.SettingsPath("")
        Try
            Dim cat = ExternalControlModel.DeclaredCatalogue("1.0")
            Dim verb = cat.First(Function(v) String.Equals(v.Name, "open-folder", StringComparison.Ordinal))
            Dim grant = RemoteControlGrant.NewController("stranger-1", "key-old", "Old phone", cat).
                WithVerb(verb, RemoteControlGrantLevel.Ask, cat)
            Dim saved = ExternalControlStore.TrySaveSettings(RemoteControlSettings.Off.WithController("", grant), "")

            Link(True)
            ExchangeCommands.SetTakesCommands(False)
            Dim strict = ExchangeCommands.ListenerOptions("1.0", Nothing, Nothing).StrictListeningOn
            Dim offGiven = strict.Invoke()
            Dim opened = 0
            Dim reply = ExchangeCommands.AdmitAndAnswerAsync(
                "open-folder", "{""path"":" & JsonSerializer.Serialize(root) & "}", "stranger-1", "Old phone", "1.0",
                Function(p)
                    opened += 1
                    Return True
                End Function).GetAwaiter().GetResult()
            Dim refused = AnswerOf(reply) = AnswerOf(ExchangeKitCommandReply.NotPermitted())
            ExchangeCommands.SetTakesCommands(True)
            Dim onGiven = strict.Invoke()

            Check("personal:unlinked-grant-holder-not-permitted",
                  saved AndAlso Not offGiven AndAlso onGiven AndAlso refused AndAlso opened = 0,
                  $"saved={saved} strict={offGiven}/{onGiven} refused={refused} opened={opened}")
        Finally
            ExchangeCommands.SetTakesCommands(False)
            If File.Exists(grants) Then File.Delete(grants)
        End Try
    End Sub

    Private Function Bytes(path As String) As String
        Return If(File.Exists(path), Convert.ToHexString(File.ReadAllBytes(path)), "(none)")
    End Function

    Private Sub CheckWindowAndStoredSettings(root As String)
        Dim storeDir = Path.Combine(root, "personal-commands")
        Directory.CreateDirectory(storeDir)
        Dim role As Func(Of String, Brush) = Function(name) Brushes.Black
        Link(False)
        Dim view As New ExternalControlTargetView("en", role, New SettingsStore(storeDir, "SELFTEST-PC"), "1.0",
                                                  Sub()
                                                  End Sub,
                                                  Sub()
                                                  End Sub,
                                                  Sub()
                                                  End Sub,
                                                  Sub(isOn)
                                                  End Sub)
        Dim grants = ExternalControlStore.SettingsPath("")
        Dim before = Bytes(grants)
        Dim shown = Function() String.Join(",", view.Panel.Children.Cast(Of System.Windows.UIElement)().
                                               Select(Function(c) If(c.Visibility = System.Windows.Visibility.Visible, "1", "0")))
        Dim unlinkedShown = shown()
        Dim unlinkedText = view.StateText

        Link(True)
        view.RefreshIfChanged()
        Dim linkedShown = shown()
        Dim linkedState = view.StateKey
        Dim linkedText = view.StateText
        ExchangeCommands.StartAsync("1.0", Nothing, Nothing).GetAwaiter().GetResult()
        Dim linkedSwitch = ExchangeCommands.TakesCommands()
        Dim linkedGrants = Bytes(grants)

        Link(False)
        view.RefreshIfChanged()
        Dim mode = CommanderText.T("access-mode.personal", "en")
        Check("personal:sections-and-state-line",
              unlinkedShown = "1,1,1,1" AndAlso linkedShown = "1,0,1,1" AndAlso shown() = "1,1,1,1" AndAlso
              linkedState <> "state-off" AndAlso linkedText.Contains(mode) AndAlso Not unlinkedText.Contains(mode) AndAlso
              view.StateKey = "state-off",
              $"unlinked={unlinkedShown} linked={linkedShown} state={linkedState} text={linkedText}")
        Check("personal:stored-settings-unchanged",
              Not linkedSwitch AndAlso Not ExchangeCommands.TakesCommands() AndAlso linkedGrants = before AndAlso Bytes(grants) = before,
              $"switch={linkedSwitch} grantsSame={linkedGrants = before AndAlso Bytes(grants) = before}")
    End Sub

    ' No command of the manifest changes the mode, adds a member, edits what is offered or reads a secret.
    Private Sub CheckManifestVerbs()
        Dim names As New List(Of String)()
        Using doc = JsonDocument.Parse(CommanderManifest.ManifestJson("en"))
            For Each c In doc.RootElement.GetProperty("commands").EnumerateArray()
                names.Add(c.GetProperty("name").GetString())
            Next
        End Using
        Dim allowed = {"commands", "version", "status", "exchange status", "open-folder"}
        Dim declared = ExchangeCommands.Declared("1.0", Nothing).Select(Function(c) c.Name)
        Dim extra = names.Concat(declared).Except(allowed, StringComparer.Ordinal).ToList()
        Check("personal:no-mode-member-offer-or-secret-verb", names.Count = allowed.Length AndAlso extra.Count = 0,
              String.Join(",", names) & " extra=" & String.Join(",", extra))
    End Sub

    Private NotInheritable Class TestAccessModePorts
        Implements IExchangeCirclePorts

        Public EntryId As String = "e-mode"
        Public Active As Boolean = True
        Public ModeFile As String = ""
        Public Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.CircleStateChanged

        Public Function CurrentEntryId() As String Implements IExchangeCirclePorts.CurrentEntryId
            Return EntryId
        End Function

        Public Function IsConnectionOwner() As Boolean Implements IExchangeCirclePorts.IsConnectionOwner
            Return False
        End Function

        Public Function HeldEntryId() As String Implements IExchangeCirclePorts.HeldEntryId
            Return ""
        End Function

        Public Function GetCircleStatus(entryId As String) As ExchangeCircleStatusInfo Implements IExchangeCirclePorts.GetCircleStatus
            Return New ExchangeCircleStatusInfo With {.EntryId = entryId, .IsActive = Active, .CircleId = "c-1", .Epoch = 1UI}
        End Function

        Public Health As New ExchangeCircleHealthInfo()

        Public Function GetCircleHealthAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements IExchangeCirclePorts.GetCircleHealthAsync
            Return Task.FromResult(Health)
        End Function

        Public Function GetAccessMode(entryId As String) As ExchangeKitAccessMode Implements IExchangeCirclePorts.GetAccessMode
            If String.IsNullOrEmpty(ModeFile) OrElse Not File.Exists(ModeFile) Then Return ExchangeKitAccessMode.Strict
            Return If(String.Equals(File.ReadAllText(ModeFile).Trim(), "personal", StringComparison.Ordinal),
                      ExchangeKitAccessMode.Personal, ExchangeKitAccessMode.Strict)
        End Function

        Public Function SetAccessMode(entryId As String, mode As ExchangeKitAccessMode) As Boolean Implements IExchangeCirclePorts.SetAccessMode
            If String.IsNullOrEmpty(ModeFile) Then Return False
            Directory.CreateDirectory(Path.GetDirectoryName(ModeFile))
            File.WriteAllText(ModeFile, If(mode = ExchangeKitAccessMode.Personal, "personal", "strict"))
            Return True
        End Function

        Public Function ListMyDevicesAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)) Implements IExchangeCirclePorts.ListMyDevicesAsync
            Return Task.FromResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo))(Array.Empty(Of ExchangeCircleDeviceInfo)())
        End Function

        Public Function EnsureCircleAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.EnsureCircleAsync
            Return Task.FromResult(GetCircleStatus(entryId))
        End Function

        Public Function CreateCircleLinkAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleLinkInvite) Implements IExchangeCirclePorts.CreateCircleLinkAsync
            Return Task.FromResult(Of IExchangeCircleLinkInvite)(Nothing)
        End Function

        Public Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                              confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleByLinkAsync
            Return Task.FromResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused))
        End Function

        Public Function StartCircleSasApproverAsync(entryId As String,
                                                    onPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)),
                                                    timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleSasApprover) Implements IExchangeCirclePorts.StartCircleSasApproverAsync
            Return Task.FromResult(Of IExchangeCircleSasApprover)(Nothing)
        End Function

        Public Function StartCircleSasJoinAsync(entryId As String, approverDeviceId As String, timeoutMs As Integer,
                                                ct As CancellationToken) As Task(Of IExchangeCircleSasJoin) Implements IExchangeCirclePorts.StartCircleSasJoinAsync
            Return Task.FromResult(Of IExchangeCircleSasJoin)(Nothing)
        End Function

        Public Function RemoveCircleMemberAsync(entryId As String, targetDeviceId As String, timeoutMs As Integer,
                                                ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.RemoveCircleMemberAsync
            Return Task.FromResult(ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused))
        End Function

        Public Function UndoLocalCircleJoinAsync(entryId As String, timeoutMs As Integer,
                                                 ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.UndoLocalCircleJoinAsync
            Return Task.FromResult(ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused))
        End Function

        Public Function JoinCircleLocalAsync(deviceName As String, existingEntryId As String, timeoutMs As Integer,
                                             ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleLocalAsync
            Return Task.FromResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused))
        End Function

        Public Function StartLocalHandoverServerAsync(entryId As String, timeoutMs As Integer,
                                                      ct As CancellationToken) As Task(Of IExchangeLocalHandoverServer) Implements IExchangeCirclePorts.StartLocalHandoverServerAsync
            Return Task.FromResult(Of IExchangeLocalHandoverServer)(Nothing)
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
        End Sub
    End Class

    Private Sub CheckGrantSurvivesRoundTrip(root As String)
        Dim entryId = "e-mode"
        Dim modePorts As New TestAccessModePorts With {
            .EntryId = entryId,
            .Active = True,
            .ModeFile = ExchangeCommands.AccessModePath(entryId)
        }
        ExchangeCommands.PersonalForTest = Nothing
        ExchangeCommands.LinkedForTest = Nothing
        ExchangeCommands.AccessModeForTest = Nothing
        ExchangeCircle.UsePortsForTest(modePorts)
        Dim storeDir = Path.Combine(root, "mode-round-trip")
        Directory.CreateDirectory(storeDir)
        Dim savedGrantPath = ExternalControlStore.SettingsPath("")
        Try
            Dim cat = ExternalControlModel.DeclaredCatalogue("1.0")
            Dim statusVerb = cat.First(Function(v) String.Equals(v.Name, "status", StringComparison.Ordinal))
            Dim grant = RemoteControlGrant.NewController("dev-strict-1", "key-abc", "Laptop", cat).
                WithVerb(statusVerb, RemoteControlGrantLevel.Always, cat)
            Dim initial = RemoteControlSettings.Off.WithController("", grant)
            Dim savedOk = ExternalControlStore.TrySaveSettings(initial, "")
            Dim beforeBytes = Bytes(savedGrantPath)

            ExchangeCommands.SetTakesCommands(False)
            Dim setPersonal1 = ExchangeCircle.SetAccessMode(ExchangeKitAccessMode.Personal)
            Dim p1Listens = ExchangeCommands.IsPersonalNow() AndAlso ExchangeCommands.ListensNow()

            Dim role As Func(Of String, Brush) = Function(name) Brushes.Black
            Dim view As New ExternalControlTargetView("en", role, New SettingsStore(storeDir, "SELFTEST-PC"), "1.0",
                                                      Sub()
                                                      End Sub, Sub()
                                                               End Sub, Sub()
                                                                        End Sub, Sub(isOn)
                                                                                 End Sub)
            Dim t3HiddenPersonal = view.Panel.Children.Cast(Of System.Windows.UIElement)().ElementAt(1).Visibility = System.Windows.Visibility.Collapsed

            Dim setStrict1 = ExchangeCircle.SetAccessMode(ExchangeKitAccessMode.Strict)
            view.RefreshIfChanged()
            Dim s1Off = Not ExchangeCommands.IsPersonalNow() AndAlso Not ExchangeCommands.ListensNow()
            Dim t3ShownStrict = view.Panel.Children.Cast(Of System.Windows.UIElement)().ElementAt(1).Visibility = System.Windows.Visibility.Visible
            ExchangeCommands.SetTakesCommands(True)
            Dim s1On = Not ExchangeCommands.IsPersonalNow() AndAlso ExchangeCommands.ListensNow()
            ExchangeCommands.SetTakesCommands(False)

            Dim setPersonal2 = ExchangeCircle.SetAccessMode(ExchangeKitAccessMode.Personal)
            Dim setStrict2 = ExchangeCircle.SetAccessMode(ExchangeKitAccessMode.Strict)
            Dim afterBytes = Bytes(savedGrantPath)
            Dim loaded = ExternalControlStore.LoadSettings("").Controller("", "dev-strict-1")
            Dim grantKept = loaded IsNot Nothing AndAlso loaded.KeyId = "key-abc" AndAlso
                            loaded.VerbLevels.ContainsKey("status") AndAlso
                            loaded.VerbLevels("status") = RemoteControlGrantLevel.Always

            Check("personal:grant-survives-round-trip",
                  savedOk AndAlso setPersonal1 AndAlso p1Listens AndAlso t3HiddenPersonal AndAlso
                  setStrict1 AndAlso s1Off AndAlso t3ShownStrict AndAlso s1On AndAlso
                  setPersonal2 AndAlso setStrict2 AndAlso
                  beforeBytes = afterBytes AndAlso grantKept,
                  $"saved={savedOk} p1={p1Listens}/{t3HiddenPersonal} s1={s1Off}/{t3ShownStrict}/{s1On} sameBytes={beforeBytes = afterBytes} grantKept={grantKept}")
        Finally
            ExchangeCommands.SetTakesCommands(False)
            ExchangeCircle.ResetForTest()
            If File.Exists(savedGrantPath) Then File.Delete(savedGrantPath)
        End Try
    End Sub

    Private Sub CheckSettingsChoiceAndImportRefused(root As String)
        Dim entryId = "e-mode-ui"
        Dim modePorts As New TestAccessModePorts With {
            .EntryId = entryId,
            .Active = False,
            .ModeFile = ExchangeCommands.AccessModePath(entryId)
        }
        ExchangeCommands.PersonalForTest = Nothing
        ExchangeCommands.LinkedForTest = Nothing
        ExchangeCommands.AccessModeForTest = Nothing
        ExchangeCircle.UsePortsForTest(modePorts)
        Dim storeDir = Path.Combine(root, "mode-settings")
        Directory.CreateDirectory(storeDir)
        Dim store As New SettingsStore(storeDir, "SELFTEST-PC")
        Dim w As New CommanderWindow(store) With {.ProgramsInline = True}
        Dim host = CommanderSettings.KitHost(store)
        Dim context As New SettingsContext With {.Host = host, .Window = Function() w}
        Dim savedLanguage = SharedPrefs.LanguageOverride
        Try
            SharedPrefs.LanguageOverride = "en"
            Dim page = SettingsPagePanels.BuildDrivesNetwork(context)
            Dim grp = page.Groups.FirstOrDefault(Function(g) g.Id = SettingsPagePanels.AccessModeGroupId)
            Dim row = If(grp IsNot Nothing AndAlso grp.Rows.Length = 1, TryCast(grp.Rows(0), ChoiceSetting), Nothing)
            Dim hiddenUnlinked = grp IsNot Nothing AndAlso row IsNot Nothing AndAlso
                                 Not grp.VisibleWhen.Invoke() AndAlso Not row.VisibleWhen.Invoke() AndAlso
                                 Not grp.InitiallyOpen AndAlso Not CommanderSettingsTransfer.IsShareable(row)

            modePorts.Active = True
            modePorts.SetAccessMode(entryId, ExchangeKitAccessMode.Personal)
            Dim shownLinked = grp.VisibleWhen.Invoke() AndAlso row.VisibleWhen.Invoke() AndAlso
                              row.Caption = PersonalTexts.T("access-mode", "en") AndAlso
                              row.Description = PersonalTexts.T("access-mode-note", "en") AndAlso
                              row.Read.Invoke() = "personal"

            row.Write.Invoke("strict")
            ExchangeCommands.SetTakesCommands(False)
            Dim wroteStrict = modePorts.GetAccessMode(entryId) = ExchangeKitAccessMode.Strict AndAlso Not ExchangeCommands.IsPersonalNow() AndAlso Not ExchangeCommands.ListensNow()

            ExchangeCommands.SetTakesCommands(True)
            Dim strictSwitchOn = Not ExchangeCommands.IsPersonalNow() AndAlso ExchangeCommands.ListensNow()
            ExchangeCommands.SetTakesCommands(False)

            ' Import refusal: exported JSON lacks access-mode and crafted import JSON cannot change it.
            Dim exported = CommanderSettingsTransfer.ExportText(context)
            Dim exportClean = Not exported.Contains("""access-mode""", StringComparison.OrdinalIgnoreCase)
            Dim crafted = exported.Replace("""drives-network"": {", """drives-network"": { ""access-mode"": ""personal"", ", StringComparison.Ordinal)
            If crafted = exported Then crafted = exported
            Try
                CommanderSettingsTransfer.ImportText(context, crafted)
            Catch
            End Try
            Dim stillStrict = modePorts.GetAccessMode(entryId) = ExchangeKitAccessMode.Strict

            row.Write.Invoke("personal")
            Dim craftedStrict = exported.Replace("""drives-network"": {", """drives-network"": { ""access-mode"": ""strict"", ", StringComparison.Ordinal)
            Try
                CommanderSettingsTransfer.ImportText(context, craftedStrict)
            Catch
            End Try
            Dim stillPersonal = modePorts.GetAccessMode(entryId) = ExchangeKitAccessMode.Personal

            Check("personal:settings-advanced-choice-and-import-refused",
                  hiddenUnlinked AndAlso shownLinked AndAlso wroteStrict AndAlso strictSwitchOn AndAlso
                  exportClean AndAlso stillStrict AndAlso stillPersonal,
                  $"hidden={hiddenUnlinked} shown={shownLinked} strict={wroteStrict}/{strictSwitchOn} exportClean={exportClean} importBlocked={stillStrict}/{stillPersonal}")
        Finally
            ExchangeCommands.SetTakesCommands(False)
            SharedPrefs.LanguageOverride = savedLanguage
            ExchangeCircle.ResetForTest()
            w.Close()
        End Try
    End Sub

    Private Sub CheckRemoteModeRefused()
        Dim manifest = CommanderManifest.ManifestJson("en")
        Dim notInManifest = Not manifest.Contains("""exchange mode""", StringComparison.Ordinal)
        Dim notDeclared = Not ExchangeCommands.Declared("1.0", Nothing).Any(Function(c) String.Equals(c.Name, "exchange mode", StringComparison.Ordinal))
        Dim r1 = AnswerOf(ExchangeCommands.AnswerNamed("exchange mode", "{""mode"":""personal""}", "Phone", "1.0", Nothing, member:=True))
        Dim r2 = AnswerOf(ExchangeCommands.AnswerNamed("exchange mode", "{""mode"":""strict""}", "Phone", "1.0", Nothing, member:=True))
        Dim denied = AnswerOf(ExchangeKitCommandReply.NotPermitted())
        Check("personal:remote-mode-refused", notInManifest AndAlso notDeclared AndAlso r1 = denied AndAlso r2 = denied,
              $"manifest={Not notInManifest} declared={Not notDeclared} refused={r1 = denied AndAlso r2 = denied}")
    End Sub
End Module
