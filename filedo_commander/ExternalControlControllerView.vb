Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Text.Json
Imports System.Text.Json.Nodes
Imports System.Threading
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives

' One command target listed in C1 (REMOTE-CONTROL 0.25 rule 23, WINDOW.md 0.25 section 4 C1).
Friend NotInheritable Class ControllerTarget
    Public Property DeviceId As String = ""
    Public Property Name As String = ""
    Public Property Product As String = ""
    Public Property Transport As RemoteControlTransportKind = RemoteControlTransportKind.Server
    Public Property IsOnline As Boolean
    Public Property LastSeen As String = ""
    Public Property CanReach As Boolean = True

    Public Shared Function FromKitTarget(t As ExchangeKitCommandTarget) As ControllerTarget
        Return New ControllerTarget() With {
            .DeviceId = If(t.DeviceId, ""),
            .Name = If(t.Name, ""),
            .Product = If(t.Product, ""),
            .Transport = RemoteControlTransportKind.Server,
            .IsOnline = t.IsOnline,
            .LastSeen = If(t.LastSeen, ""),
            .CanReach = t.CanAsk
        }
    End Function

    Public Shared Function FromTargetDevice(d As RemoteControlTargetDevice) As ControllerTarget
        Return New ControllerTarget() With {
            .DeviceId = If(d.DeviceId, ""),
            .Name = If(d.DeviceName, ""),
            .Product = If(d.ProgramName, ""),
            .Transport = d.Transport,
            .IsOnline = d.IsOnline,
            .LastSeen = If(d.LastSeen, ""),
            .CanReach = d.CanSeal
        }
    End Function
End Class

' One argument descriptor of a target's remote verb.
Friend NotInheritable Class ControllerArg
    Public Property Name As String = ""
    Public Property Kind As String = "string"
    Public Property Required As Boolean
    Public Property Title As String = ""
    Public Property Values As IReadOnlyList(Of String) = Array.Empty(Of String)()
    Public Property DefaultValue As String = ""

    Public Shared Function FromKitArg(a As ExchangeKitCommandArg) As ControllerArg
        Return New ControllerArg() With {
            .Name = If(a.Name, ""),
            .Kind = If(String.IsNullOrWhiteSpace(a.Kind), "string", a.Kind),
            .Required = a.Required,
            .Title = If(a.Title, ""),
            .Values = If(a.Values, Array.Empty(Of String)()),
            .DefaultValue = If(a.DefaultValue, "")
        }
    End Function

    Public Shared Function FromOfferedArg(a As RemoteControlOfferedArg) As ControllerArg
        Return New ControllerArg() With {
            .Name = If(a.Name, ""),
            .Kind = If(String.IsNullOrWhiteSpace(a.Kind), "string", a.Kind),
            .Required = a.Required,
            .Title = If(a.Title, ""),
            .Values = If(a.Values, Array.Empty(Of String)()),
            .DefaultValue = If(a.DefaultValue, "")
        }
    End Function
End Class

' One remote verb offered by the selected target. Carries RemoteReturns (rule 22) when available
' from RemoteControlOfferedVerb; left empty for ExchangeKitRemoteCommand (omitted when unknown).
Friend NotInheritable Class ControllerCommand
    Public Property Name As String = ""
    Public Property Title As String = ""
    Public Property Summary As String = ""
    Public Property Risk As ExchangeKitCommandRisk = ExchangeKitCommandRisk.Safe
    Public Property Args As IReadOnlyList(Of ControllerArg) = Array.Empty(Of ControllerArg)()
    Public Property TimeoutMs As Integer = 30000
    Public Property IsAllowed As Boolean = True
    Public Property RemoteReturns As String = ""
    Friend Property KitCommand As ExchangeKitRemoteCommand

    Public Shared Function FromKitCommand(c As ExchangeKitRemoteCommand) As ControllerCommand
        Dim argList = If(c.Args, Array.Empty(Of ExchangeKitCommandArg)()).Select(AddressOf ControllerArg.FromKitArg).ToList()
        Return New ControllerCommand() With {
            .Name = If(c.Name, ""),
            .Title = If(c.Title, ""),
            .Summary = If(c.Summary, ""),
            .Risk = c.Risk,
            .Args = argList,
            .TimeoutMs = If(c.TimeoutMs > 0, c.TimeoutMs, 30000),
            .IsAllowed = c.IsAllowed,
            .KitCommand = c
        }
    End Function

    Public Shared Function FromOfferedVerb(v As RemoteControlOfferedVerb) As ControllerCommand
        Dim argList = If(v.Args, Array.Empty(Of RemoteControlOfferedArg)()).Select(AddressOf ControllerArg.FromOfferedArg).ToList()
        Dim risk = DirectCast([Enum].Parse(GetType(ExchangeKitCommandRisk), v.Risk.ToString()), ExchangeKitCommandRisk)
        Return New ControllerCommand() With {
            .Name = If(v.Name, ""),
            .Title = If(v.RemoteTitle, ""),
            .Summary = If(v.Summary, ""),
            .Risk = risk,
            .Args = argList,
            .TimeoutMs = If(v.TimeoutMs > 0, v.TimeoutMs, 30000),
            .IsAllowed = v.IsAllowedHere,
            .RemoteReturns = If(v.RemoteReturns, "")
        }
    End Function
End Class

' Outcome of one controller command call. Message is never shown to the person (REMOTE-CONTROL rule 5).
Friend NotInheritable Class ControllerCallResult
    Public Property Status As ExchangeKitCommandStatus = ExchangeKitCommandStatus.Failed
    Public Property ExitCode As Integer
    Public Property Reason As String = ""
    Public Property DataJson As String = ""
    Public Property Truncated As Boolean

    Public Shared Function FromKitResult(r As ExchangeKitCommandResult) As ControllerCallResult
        If r Is Nothing Then Return New ControllerCallResult() With {.Status = ExchangeKitCommandStatus.Failed, .ExitCode = 2, .Reason = "failed"}
        Return New ControllerCallResult() With {
            .Status = r.Status,
            .ExitCode = r.ExitCode,
            .Reason = If(r.Reason, ""),
            .DataJson = If(r.DataJson, ""),
            .Truncated = r.Truncated
        }
    End Function
End Class

' One parsed row of broadcast list / share list / schedule list for inline row actions.
Friend NotInheritable Class ControllerListRow
    Public Property Id As String = ""
    Public Property Label As String = ""
End Class

' The controller view (view-control) of the External control window (FILEDO-0791, WINDOW.md 0.25
' section 4 C1-C3, REMOTE-CONTROL 0.25 rules 5, 7, 13, 14, 22-24, 29, DEVICE-EXCHANGE item GE).
' Uses ThemePalette roles only, no fixed coordinates, no Refresh/Save/Apply/OK buttons, and keeps
' Sza.ExchangeKit as the single exchange client.
Friend NotInheritable Class ExternalControlControllerView

    Public Const GroupProgram As String = "__program__"
    Public Const GroupNotAllowed As String = "not-allowed-there"
    Public Const LastTargetKey As String = "extctl.c1.last"
    Public Const SentHistoryKey As String = "extctl.c3"
    Public Const MaxSentHistory As Integer = 50
    Public Const DriveWaitMinutes As Integer = 15

    Public Shared ReadOnly GroupOrder As String() = {
        "g-sound", "g-screen", "g-power", "g-find",
        GroupProgram,
        "g-broadcasts", "g-shares", "g-schedule", "g-terminal"
    }

    Private Shared ReadOnly OmittedVerbs As New HashSet(Of String)(
        "commands|version|status|exchange status|device status|device volume-get".Split("|"c),
        StringComparer.Ordinal)

    Private Shared ReadOnly RowActionVerbs As New HashSet(Of String)(StringComparer.Ordinal) From {
        "broadcast stop", "share remove", "schedule run", "schedule remove"
    }

    Private Shared ReadOnly MediaControlValues As String() = {"previous", "play-pause", "next", "stop"}

    Private Shared ReadOnly LangOrder As String() = {"en", "ru", "uk", "de", "fr"}

    ' DEVICE-EXCHANGE 1.18 item GE refusal rows (en/ru/uk verbatim; de/fr translated). Kept private
    ' so ExternalControlTexts.vb remains locked to the 152 WINDOW.md section 6 keys.
    Private Shared ReadOnly RefusalWords As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"unavailable", {
            "The other device is not available right now. A program can be asked only while it is running and online.",
            "Другое устройство сейчас недоступно. Программу можно попросить, только пока она запущена и в сети.",
            "Інший пристрій зараз недоступний. Програму можна попросити, лише поки вона запущена й у мережі.",
            "Das andere Gerät ist gerade nicht verfügbar. Ein Programm kann nur gefragt werden, solange es läuft und online ist.",
            "L'autre appareil n'est pas disponible pour le moment. Un programme ne peut être sollicité que lorsqu'il fonctionne et est en ligne."}},
        {"unsupported", {
            "This program does not take commands from other devices.",
            "Эта программа не принимает команды с других устройств.",
            "Ця програма не приймає команди з інших пристроїв.",
            "Dieses Programm nimmt keine Befehle von anderen Geräten an.",
            "Ce programme n'accepte pas les commandes d'autres appareils."}},
        {"not-permitted", {
            "This program does not accept this command from this device. Turn on listening and allow this device in that program's settings.",
            "Эта программа не принимает эту команду с этого устройства. Включите приём команд и разрешите это устройство в настройках той программы.",
            "Ця програма не приймає цю команду з цього пристрою. Увімкніть приймання команд і дозвольте цей пристрій у налаштуваннях тієї програми.",
            "Dieses Programm nimmt diesen Befehl von diesem Gerät nicht an. Schalten Sie das Annehmen ein und lassen Sie dieses Gerät in den Einstellungen des Programms zu.",
            "Ce programme n'accepte pas cette commande depuis cet appareil. Activez l'écoute et autorisez cet appareil dans les paramètres de ce programme."}},
        {"declined", {
            "The other device did not accept this command.",
            "Другое устройство не приняло эту команду.",
            "Інший пристрій не прийняв цю команду.",
            "Das andere Gerät hat diesen Befehl nicht angenommen.",
            "L'autre appareil n'a pas accepté cette commande."}},
        {"expired", {
            "The command arrived too late and was not run. Check the clock on both devices and send it again.",
            "Команда пришла слишком поздно и не выполнена. Проверьте часы на обоих устройствах и отправьте её снова.",
            "Команда надійшла надто пізно й не виконана. Перевірте годинник на обох пристроях і надішліть її знову.",
            "Der Befehl kam zu spät an und wurde nicht ausgeführt. Prüfen Sie die Uhrzeit auf beiden Geräten und senden Sie ihn erneut.",
            "La commande est arrivée trop tard et n'a pas été exécutée. Vérifiez l'horloge des deux appareils et renvoyez-la."}},
        {"timeout", {
            "The other device did not answer in time. If it is waiting for a confirmation, confirm it on that device.",
            "Другое устройство не ответило вовремя. Если оно ждёт подтверждения, подтвердите на том устройстве.",
            "Інший пристрій не відповів вчасно. Якщо він чекає підтвердження, підтвердіть на тому пристрої.",
            "Das andere Gerät hat nicht rechtzeitig geantwortet. Wenn es auf eine Bestätigung wartet, bestätigen Sie dort.",
            "L'autre appareil n'a pas répondu à temps. S'il attend une confirmation, confirmez sur cet appareil."}}
    }

    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _store As SettingsStore
    Private ReadOnly _panel As New StackPanel()

    Private ReadOnly _openExchange As Action
    Private ReadOnly _hasAccount As Func(Of Boolean)
    Private _c1Empty As TextBlock
    Private _c1NoAccount As StackPanel
    Private _accountShown As Boolean
    Private _pickerRow As StackPanel
    Private _picker As ComboBox
    Private _stateLine As TextBlock
    Private _c2Body As StackPanel
    Private _c2Note As TextBlock
    Private _c3Lines As StackPanel
    Private _c3Empty As TextBlock

    Private _targets As New List(Of ControllerTarget)()
    Private _selectedTarget As ControllerTarget
    Private _commands As New List(Of ControllerCommand)()
    Private _sentHistory As New List(Of String)()
    Private _groupAnswers As New Dictionary(Of String, Dictionary(Of String, TextBlock))(StringComparer.Ordinal)
    Private _groupListPanels As New Dictionary(Of String, StackPanel)(StringComparer.Ordinal)
    Private _groupFormSlots As New Dictionary(Of String, ContentControl)(StringComparer.Ordinal)
    Private _openFormVerb As String = ""
    Private _volumeLevel As Double = 50
    Private _volumeMuted As Boolean
    Private _brightnessLevel As Double = 50
    Private _powerCountdownActive As Boolean
    Private _askWaitingActive As Boolean
    Private _building As Boolean
    Private _pendingPreselectId As String = ""
    Private _refreshing As Boolean
    Private _commandGeneration As Integer

    Friend Property ListTargetsForTest As Func(Of Task(Of List(Of ControllerTarget)))
    Friend Property ListCommandsForTest As Func(Of String, String, Task(Of List(Of ControllerCommand)))
    Friend Property SendForTest As Func(Of ControllerTarget, ControllerCommand, String, Task(Of ControllerCallResult))
    Friend Property ConfirmSendForTest As Func(Of ControllerCommand, String, Boolean)

    Public Sub New(lang As String, role As Func(Of String, Brush), store As SettingsStore,
                   Optional openExchange As Action = Nothing, Optional hasAccount As Func(Of Boolean) = Nothing)
        _openExchange = openExchange
        _hasAccount = If(hasAccount, Function() CommanderExchange.Entry() IsNot Nothing)
        _lang = lang
        _role = role
        _store = store
        LoadSentHistory()

        _panel.Children.Add(BuildC1())
        _panel.Children.Add(BuildC2())
        _panel.Children.Add(BuildC3())
        RenderTargets()
        RenderCommands()
        RenderSentHistory()
    End Sub

    Public ReadOnly Property Panel As StackPanel
        Get
            Return _panel
        End Get
    End Property

    Friend ReadOnly Property Targets As IReadOnlyList(Of ControllerTarget)
        Get
            Return _targets
        End Get
    End Property

    Friend ReadOnly Property SelectedTarget As ControllerTarget
        Get
            Return _selectedTarget
        End Get
    End Property

    Friend ReadOnly Property SentHistory As IReadOnlyList(Of String)
        Get
            Return _sentHistory
        End Get
    End Property

    Friend Property PowerCountdownActive As Boolean
        Get
            Return _powerCountdownActive
        End Get
        Set(value As Boolean)
            If _powerCountdownActive = value Then Return
            _powerCountdownActive = value
            RenderCommands()
        End Set
    End Property

    Friend Property AskWaitingActive As Boolean
        Get
            Return _askWaitingActive
        End Get
        Set(value As Boolean)
            If _askWaitingActive = value Then Return
            _askWaitingActive = value
            RenderCommands()
        End Set
    End Property

    Friend ReadOnly Property StateLineText As String
        Get
            Return _stateLine.Text
        End Get
    End Property

    ' ---- Pure helpers (tested directly by SelfTest) ------------------------------------------------

    Friend Shared Function VerbId(verb As String) As String
        Return If(verb, "").Trim().Replace(" "c, "-"c)
    End Function

    ' REMOTE-CONTROL rule 29 / WINDOW.md C1: host without port, IPv6 without square brackets.
    Friend Shared Function ExtractServerHost(server As String) As String
        Dim raw = If(server, "").Trim()
        If raw.Length = 0 Then Return ""
        If raw.StartsWith("["c) Then
            Dim closeIdx = raw.IndexOf("]"c)
            If closeIdx > 1 Then Return raw.Substring(1, closeIdx - 1).Trim()
            Return raw.Trim("["c, "]"c)
        End If
        Dim firstColon = raw.IndexOf(":"c)
        If firstColon < 0 Then Return raw
        Dim lastColon = raw.LastIndexOf(":"c)
        If firstColon = lastColon Then
            ' Single colon: host:port (DNS or IPv4).
            Return raw.Substring(0, firstColon).Trim()
        End If
        ' Multiple colons without brackets: bare IPv6 address.
        Return raw
    End Function

    ' Formats "connected to {server}" only when exchange status explicitly sets connected = true
    ' and carries a non-empty server host (rule 29: never guess from other members).
    Friend Shared Function FormatConnectedTo(exchangeStatusJson As String, lang As String,
                                             Optional capitalizeFirst As Boolean = False) As String
        If String.IsNullOrWhiteSpace(exchangeStatusJson) Then Return ""
        Try
            Using doc = JsonDocument.Parse(exchangeStatusJson)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object Then Return ""
                Dim connectedEl As JsonElement
                If Not root.TryGetProperty("connected", connectedEl) OrElse connectedEl.ValueKind <> JsonValueKind.True Then
                    Return ""
                End If
                Dim serverEl As JsonElement
                If Not root.TryGetProperty("server", serverEl) OrElse serverEl.ValueKind <> JsonValueKind.String Then
                    Return ""
                End If
                Dim host = ExtractServerHost(serverEl.GetString())
                If host.Length = 0 Then Return ""
                Dim text = ExternalControlTexts.T("connected-to", lang).Replace("{server}", host)
                If capitalizeFirst AndAlso text.Length > 0 Then
                    text = Char.ToUpper(text(0), CultureInfo.CurrentCulture) & text.Substring(1)
                End If
                Return text
            End Using
        Catch ex As JsonException
            Return ""
        End Try
    End Function

    ' Auto-filled C1 state line combining status, exchange status (rule 29 connected-to) and device
    ' status. Any refused or unreadable answer simply leaves its part out.
    Friend Shared Function BuildStateLine(statusJson As String, exchangeStatusJson As String,
                                          deviceStatusJson As String, lang As String) As String
        Dim parts As New List(Of String)()
        Dim connected = FormatConnectedTo(exchangeStatusJson, lang, capitalizeFirst:=True)
        If connected.Length > 0 Then parts.Add(connected)
        Dim ver = ReadJsonString(statusJson, "version")
        If ver.Length > 0 Then parts.Add("v" & ver)
        If Not String.IsNullOrWhiteSpace(deviceStatusJson) Then
            Try
                Using doc = JsonDocument.Parse(deviceStatusJson)
                    Dim root = doc.RootElement
                    If root.ValueKind = JsonValueKind.Object Then
                        Dim battery As JsonElement
                        If root.TryGetProperty("battery", battery) AndAlso battery.ValueKind = JsonValueKind.Number Then
                            parts.Add(battery.ToString() & "%")
                        End If
                        Dim vol As JsonElement
                        If root.TryGetProperty("volume", vol) AndAlso vol.ValueKind = JsonValueKind.Number Then
                            parts.Add(vol.ToString() & "/100")
                        End If
                    End If
                End Using
            Catch ex As JsonException
            End Try
        End If
        Return String.Join(" - ", parts)
    End Function

    Friend Shared Function OrderTargets(targets As IEnumerable(Of ControllerTarget)) As List(Of ControllerTarget)
        If targets Is Nothing Then Return New List(Of ControllerTarget)()
        Return targets.
            OrderBy(Function(t) If(t.CanReach, 0, 1)).
            ThenBy(Function(t) If(t.IsOnline, 0, 1)).
            ThenBy(Function(t) If(t.Name, ""), StringComparer.CurrentCultureIgnoreCase).
            ThenBy(Function(t) If(t.Transport = RemoteControlTransportKind.Server, 0, 1)).
            ThenBy(Function(t) If(t.DeviceId, ""), StringComparer.Ordinal).
            ToList()
    End Function

    Friend Shared Function GroupOfVerb(verb As String) As String
        Select Case If(verb, "").Trim()
            Case "device media-control", "device volume-set"
                Return "g-sound"
            Case "device brightness-set", "device screen-off", "device keep-awake", "device flashlight"
                Return "g-screen"
            Case "device power-cancel", "device lock", "device sleep", "device hibernate", "device restart", "device shutdown"
                Return "g-power"
            Case "device ring", "device notify", "device ask", "device ask-cancel", "device screenshot", "device dnd-set"
                Return "g-find"
            Case "broadcast list", "broadcast stop"
                Return "g-broadcasts"
            Case "share list", "share add", "share remove"
                Return "g-shares"
            Case "schedule list", "schedule history", "schedule add", "schedule run", "schedule remove"
                Return "g-schedule"
            Case "device exec"
                Return "g-terminal"
            Case Else
                Return GroupProgram
        End Select
    End Function

    ' Fixed group order of WINDOW.md 0.25 C2, omitting base/reading verbs and inactive conditional
    ' verbs, keeping row-action verbs off standalone buttons, placing summary-only fallback verbs
    ' last in the target program group, and collecting disallowed verbs in a trailing group.
    Friend Shared Function GroupCommands(commands As IEnumerable(Of ControllerCommand),
                                         Optional showPowerCancel As Boolean = False,
                                         Optional showAskCancel As Boolean = False) As List(Of Tuple(Of String, List(Of ControllerCommand)))
        Dim buckets As New Dictionary(Of String, List(Of ControllerCommand))(StringComparer.Ordinal)
        For Each g In GroupOrder
            buckets(g) = New List(Of ControllerCommand)()
        Next
        Dim disallowed As New List(Of ControllerCommand)()

        For Each cmd In If(commands, Array.Empty(Of ControllerCommand)())
            If cmd Is Nothing OrElse String.IsNullOrWhiteSpace(cmd.Name) Then Continue For
            If OmittedVerbs.Contains(cmd.Name) Then Continue For
            If Not cmd.IsAllowed Then
                disallowed.Add(cmd)
                Continue For
            End If
            If String.Equals(cmd.Name, "device power-cancel", StringComparison.Ordinal) AndAlso Not showPowerCancel Then Continue For
            If String.Equals(cmd.Name, "device ask-cancel", StringComparison.Ordinal) AndAlso Not showAskCancel Then Continue For
            If RowActionVerbs.Contains(cmd.Name) Then Continue For
            Dim groupKey = GroupOfVerb(cmd.Name)
            buckets(groupKey).Add(cmd)
        Next

        Dim result As New List(Of Tuple(Of String, List(Of ControllerCommand)))()
        For Each g In GroupOrder
            Dim list = buckets(g)
            If list.Count = 0 Then Continue For
            If String.Equals(g, "g-power", StringComparison.Ordinal) Then
                list = list.OrderBy(Function(c) If(String.Equals(c.Name, "device power-cancel", StringComparison.Ordinal), 0, 1)).ToList()
            ElseIf String.Equals(g, GroupProgram, StringComparison.Ordinal) Then
                ' Fallback-only verbs (neither section 6 caption nor remote.title) stand last.
                list = list.OrderBy(Function(c) If(IsFallbackOnly(c), 1, 0)).ToList()
            End If
            result.Add(Tuple.Create(g, list))
        Next
        If disallowed.Count > 0 Then
            result.Add(Tuple.Create(GroupNotAllowed, disallowed))
        End If
        Return result
    End Function

    Friend Shared Function HasStandardCaption(verbName As String) As Boolean
        Dim key = StandardCaptionKey(verbName)
        Dim dummy As String = Nothing
        Return key <> "" AndAlso ExternalControlTexts.Lookup(key, "en", dummy)
    End Function

    Private Shared Function IsFallbackOnly(cmd As ControllerCommand) As Boolean
        Return Not HasStandardCaption(cmd.Name) AndAlso String.IsNullOrWhiteSpace(cmd.Title)
    End Function

    Private Shared Function StandardCaptionKey(verbName As String) As String
        Select Case If(verbName, "").Trim()
            Case "broadcast list", "share list", "schedule list"
                Return "verb.broadcast-list-share-list-schedule-list"
            Case Else
                Return "verb." & VerbId(verbName)
        End Select
    End Function

    Friend Shared Function VerbCaption(cmd As ControllerCommand, lang As String) As String
        Dim key = StandardCaptionKey(cmd.Name)
        Dim text As String = Nothing
        If ExternalControlTexts.Lookup(key, lang, text) Then Return text
        If Not String.IsNullOrWhiteSpace(cmd.Title) Then Return cmd.Title.Trim()
        Dim fallback = FirstSentenceOneLine(cmd.Summary)
        Return If(fallback.Length > 0, fallback, cmd.Name)
    End Function

    Friend Shared Function FirstSentenceOneLine(summary As String) As String
        Dim clean = If(summary, "").Replace(vbCr, " ").Replace(vbLf, " ").Trim()
        If clean.Length = 0 Then Return ""
        Dim dot = clean.IndexOf(". ", StringComparison.Ordinal)
        If dot > 0 Then
            clean = clean.Substring(0, dot)
        ElseIf clean.EndsWith("."c) Then
            clean = clean.Substring(0, clean.Length - 1)
        End If
        If clean.Length > 60 Then clean = clean.Substring(0, 60).TrimEnd()
        Return clean
    End Function

    Friend Shared Function ArgLabel(arg As ControllerArg, lang As String) As String
        Dim text As String = Nothing
        If ExternalControlTexts.Lookup(arg.Name, lang, text) Then Return text
        If Not String.IsNullOrWhiteSpace(arg.Title) Then Return arg.Title.Trim()
        Dim plain = arg.Name.TrimStart("-"c).Replace("-"c, " "c).Trim()
        If plain.Length = 0 Then Return arg.Name
        Return Char.ToUpper(plain(0), CultureInfo.CurrentCulture) & plain.Substring(1)
    End Function

    Friend Shared Function NeedsSendConfirm(risk As ExchangeKitCommandRisk) As Boolean
        Return risk = ExchangeKitCommandRisk.WritesUserData OrElse
               risk = ExchangeKitCommandRisk.LeavesMachine OrElse
               risk = ExchangeKitCommandRisk.DevicePower OrElse
               risk = ExchangeKitCommandRisk.RunsCode
    End Function

    ' WINDOW.md 0.25 C2 controller-side class key (omits "this device").
    Friend Shared Function SendConfirmClassKey(risk As ExchangeKitCommandRisk) As String
        Select Case risk
            Case ExchangeKitCommandRisk.WritesUserData : Return "class-writes-user-data"
            Case ExchangeKitCommandRisk.LeavesMachine : Return "send-class-leaves-machine"
            Case ExchangeKitCommandRisk.DevicePower : Return "send-class-device-power"
            Case ExchangeKitCommandRisk.RunsCode : Return "send-class-runs-code"
            Case Else : Return "class-safe"
        End Select
    End Function

    Friend Shared Function RefusalText(reason As String, lang As String) As String
        Dim values As String() = Nothing
        If reason Is Nothing OrElse Not RefusalWords.TryGetValue(reason, values) Then Return ""
        Dim idx = Array.IndexOf(LangOrder, lang)
        Return values(If(idx < 0 OrElse idx >= values.Length, 0, idx))
    End Function

    Friend Shared Function OutcomeToken(result As ControllerCallResult) As String
        If result Is Nothing Then Return "failed"
        If Not String.IsNullOrWhiteSpace(result.Reason) Then
            Select Case result.Reason
                Case "not-permitted", "declined", "expired", "unknown-verb", "bad-argument",
                     "sealed-failed", "power-cancelled", "timeout", "no-reply", "ask-withdrawn", "busy"
                    Return result.Reason
            End Select
        End If
        Select Case result.Status
            Case ExchangeKitCommandStatus.Done : Return "done"
            Case ExchangeKitCommandStatus.Accepted : Return "accepted"
            Case ExchangeKitCommandStatus.Busy : Return "busy"
            Case ExchangeKitCommandStatus.Refused : Return "not-permitted"
            Case Else : Return "failed"
        End Select
    End Function

    ' Parses list rows returned by broadcast list / share list / schedule list.
    Friend Shared Function ParseListRows(dataJson As String) As List(Of ControllerListRow)
        Dim rows As New List(Of ControllerListRow)()
        If String.IsNullOrWhiteSpace(dataJson) Then Return rows
        Try
            Using doc = JsonDocument.Parse(dataJson)
                Dim arr As JsonElement
                If doc.RootElement.ValueKind = JsonValueKind.Array Then
                    arr = doc.RootElement
                ElseIf doc.RootElement.ValueKind = JsonValueKind.Object Then
                    Dim found = False
                    For Each key In {"items", "broadcasts", "shares", "schedules", "entries", "rows", "list"}
                        If doc.RootElement.TryGetProperty(key, arr) AndAlso arr.ValueKind = JsonValueKind.Array Then
                            found = True
                            Exit For
                        End If
                    Next
                    If Not found Then Return rows
                Else
                    Return rows
                End If
                For Each el In arr.EnumerateArray()
                    If el.ValueKind = JsonValueKind.String Then
                        Dim s = el.GetString()
                        If Not String.IsNullOrWhiteSpace(s) Then rows.Add(New ControllerListRow() With {.Id = s, .Label = s})
                    ElseIf el.ValueKind = JsonValueKind.Object Then
                        Dim id = FirstString(el, {"id", "broadcastId", "shareId", "scheduleId", "name", "folder"})
                        Dim label = FirstString(el, {"title", "label", "name", "folder", "id"})
                        If id.Length > 0 Then
                            rows.Add(New ControllerListRow() With {.Id = id, .Label = If(label.Length > 0, label, id)})
                        End If
                    End If
                Next
            End Using
        Catch ex As JsonException
        End Try
        Return rows
    End Function

    Private Shared Function FirstString(obj As JsonElement, keys As String()) As String
        For Each key In keys
            Dim p As JsonElement
            If obj.TryGetProperty(key, p) AndAlso p.ValueKind = JsonValueKind.String Then
                Dim s = p.GetString()
                If Not String.IsNullOrWhiteSpace(s) Then Return s
            End If
        Next
        Return ""
    End Function

    Private Shared Function ReadJsonString(json As String, propName As String) As String
        If String.IsNullOrWhiteSpace(json) Then Return ""
        Try
            Using doc = JsonDocument.Parse(json)
                If doc.RootElement.ValueKind <> JsonValueKind.Object Then Return ""
                Dim p As JsonElement
                If doc.RootElement.TryGetProperty(propName, p) AndAlso p.ValueKind = JsonValueKind.String Then
                    Return If(p.GetString(), "")
                End If
            End Using
        Catch ex As JsonException
        End Try
        Return ""
    End Function

    ' ---- Helpers -----------------------------------------------------------------------------------

    Private Function T(key As String) As String
        Return ExternalControlTexts.T(key, _lang)
    End Function

    Private Function Role(name As String) As Brush
        Return _role(name)
    End Function

    Private Function Section(id As String, expanded As Boolean, body As FrameworkElement) As Expander
        Dim header As New TextBlock() With {.Text = T(id), .FontWeight = FontWeights.SemiBold, .Foreground = Role("TextPrimary")}
        AutomationProperties.SetAutomationId(header, id)
        AutomationProperties.SetName(header, T(id))
        Return New Expander() With {.Header = header, .IsExpanded = expanded, .Foreground = Role("TextPrimary"), .Content = body}
    End Function

    Private Function TargetDisplayLine(target As ControllerTarget) As String
        Dim parts As New List(Of String) From {target.Name}
        Dim prog = CommanderExchange.ProgramName(target.Product, _lang)
        If prog.Length > 0 AndAlso Not String.Equals(prog, target.Name, StringComparison.Ordinal) Then
            parts.Add(prog)
        End If
        If target.IsOnline Then
            parts.Add(T("online"))
        Else
            Dim whenText = If(String.IsNullOrWhiteSpace(target.LastSeen), "-", target.LastSeen)
            parts.Add(T("offline-since").Replace("{time}", whenText))
        End If
        parts.Add(T(If(target.Transport = RemoteControlTransportKind.Drive, "transport-via-gd", "transport-server")))
        Return String.Join(" - ", parts)
    End Function

    Private Function TargetProgramHeading(target As ControllerTarget) As String
        If target Is Nothing Then Return T("c2")
        Dim prog = CommanderExchange.ProgramName(target.Product, _lang)
        Return If(prog.Length > 0, prog, If(target.Name.Length > 0, target.Name, T("c2")))
    End Function

    Private Shared Function IsSpecialControlVerb(verbName As String) As Boolean
        Return String.Equals(verbName, "device media-control", StringComparison.Ordinal) OrElse
               String.Equals(verbName, "device volume-set", StringComparison.Ordinal) OrElse
               String.Equals(verbName, "device brightness-set", StringComparison.Ordinal)
    End Function

    Private Shared Function RowActionVerbsFor(listVerb As String) As String()
        Select Case listVerb
            Case "broadcast list" : Return {"broadcast stop"}
            Case "share list" : Return {"share remove"}
            Case "schedule list" : Return {"schedule run", "schedule remove"}
            Case Else : Return Array.Empty(Of String)()
        End Select
    End Function

    ' ---- C1 - Devices you can control --------------------------------------------------------------

    Private Function BuildC1() As Expander
        Dim body As New StackPanel() With {.Margin = New Thickness(0, 4, 0, 8)}

        _c1Empty = New TextBlock() With {.Text = T("c1-empty"), .TextWrapping = TextWrapping.Wrap,
                                         .Foreground = Role("TextMuted")}
        AutomationProperties.SetAutomationId(_c1Empty, "c1-empty")
        AutomationProperties.SetName(_c1Empty, T("c1-empty"))
        body.Children.Add(_c1Empty)

        ' WINDOW.md 0.27 C1: with no exchange account this line and its action replace c1-empty.
        _c1NoAccount = New StackPanel()
        Dim noAccount As New TextBlock() With {.Text = T("c1-no-account"), .TextWrapping = TextWrapping.Wrap,
                                               .Foreground = Role("TextMuted")}
        AutomationProperties.SetAutomationId(noAccount, "c1-no-account")
        AutomationProperties.SetName(noAccount, T("c1-no-account"))
        _c1NoAccount.Children.Add(noAccount)
        Dim openButton = MakeActionButton(T("open-exchange"))
        openButton.HorizontalAlignment = HorizontalAlignment.Left
        openButton.Margin = New Thickness(0, 6, 0, 0)
        AutomationProperties.SetAutomationId(openButton, "c1-open-exchange")
        AutomationProperties.SetName(openButton, T("open-exchange"))
        AddHandler openButton.Click, Sub() _openExchange?.Invoke()
        _c1NoAccount.Children.Add(openButton)
        body.Children.Add(_c1NoAccount)

        _pickerRow = New StackPanel() With {.Orientation = Orientation.Vertical}
        _picker = New ComboBox() With {.MinWidth = 240, .Background = Role("SurfaceSunken"),
                                       .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border"),
                                       .Margin = New Thickness(0, 0, 0, 4)}
        AutomationProperties.SetAutomationId(_picker, "c1-picker")
        AutomationProperties.SetName(_picker, T("c1"))
        AddHandler _picker.SelectionChanged, AddressOf OnTargetSelectionChanged
        _pickerRow.Children.Add(_picker)

        _stateLine = New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Foreground = Role("TextMuted")}
        AutomationProperties.SetName(_stateLine, T("c1"))
        AutomationProperties.SetLiveSetting(_stateLine, AutomationLiveSetting.Polite)
        _pickerRow.Children.Add(_stateLine)
        body.Children.Add(_pickerRow)

        Return Section("c1", True, body)
    End Function

    Private Sub OnTargetSelectionChanged(sender As Object, e As SelectionChangedEventArgs)
        If _building Then Return
        Dim item = TryCast(_picker.SelectedItem, ComboBoxItem)
        If item Is Nothing OrElse Not item.IsEnabled Then Return
        Dim target = TryCast(item.Tag, ControllerTarget)
        If target Is Nothing Then Return
        PickTarget(target, persist:=True, loadCommands:=True)
    End Sub

    Friend Sub ApplyTargetsForTest(targets As IEnumerable(Of ControllerTarget))
        _targets = OrderTargets(targets)
        RenderTargets()
        If _selectedTarget IsNot Nothing Then RenderCommands()
    End Sub

    Friend Sub ApplyCommandsForTest(commands As IEnumerable(Of ControllerCommand))
        _commandGeneration += 1
        _commands = If(commands, Array.Empty(Of ControllerCommand)()).ToList()
        _openFormVerb = ""
        RenderCommands()
    End Sub

    Friend Sub ApplyStateLineForTest(statusJson As String, exchangeStatusJson As String, deviceStatusJson As String)
        _stateLine.Text = BuildStateLine(statusJson, exchangeStatusJson, deviceStatusJson, _lang)
    End Sub

    ' Pre-selects a target by device id (from "Commands.." or remembered pick). If targets are not
    ' loaded yet, remembers the id until ApplyTargets finishes.
    Friend Sub SelectDevice(deviceId As String)
        If String.IsNullOrEmpty(deviceId) Then Return
        Dim match = _targets.FirstOrDefault(Function(t) t.CanReach AndAlso String.Equals(t.DeviceId, deviceId, StringComparison.Ordinal))
        If match Is Nothing Then
            _pendingPreselectId = deviceId
            Return
        End If
        _pendingPreselectId = ""
        PickTarget(match, persist:=True, loadCommands:=True)
        SelectPickerItemFor(match)
    End Sub

    Private Sub PickTarget(target As ControllerTarget, persist As Boolean, loadCommands As Boolean)
        _selectedTarget = target
        _openFormVerb = ""
        _stateLine.Text = ""
        If persist AndAlso target IsNot Nothing AndAlso Not String.IsNullOrEmpty(target.DeviceId) Then
            _store.PcPart.SetString(LastTargetKey, target.DeviceId)
            Try
                _store.PcPart.Save()
            Catch ex As Exception When TypeOf ex Is IO.IOException OrElse TypeOf ex Is UnauthorizedAccessException
            End Try
        End If
        If loadCommands AndAlso target IsNot Nothing Then
            LoadTargetCommandsAndStateAsync(target)
        End If
    End Sub

    ' Re-renders C1 and C2 when the account appeared or went while the window is open.
    Friend Sub AccountChanged()
        If _hasAccount() = _accountShown Then Return
        RenderTargets()
        RenderCommands()
    End Sub

    Private Sub RenderTargets()
        _building = True
        _picker.Items.Clear()
        _accountShown = _hasAccount()
        If Not _accountShown Then _targets.Clear()
        Dim hasTargets = _targets.Count > 0
        _c1NoAccount.Visibility = If(_accountShown, Visibility.Collapsed, Visibility.Visible)
        _c1Empty.Visibility = If(hasTargets OrElse Not _accountShown, Visibility.Collapsed, Visibility.Visible)
        _pickerRow.Visibility = If(hasTargets, Visibility.Visible, Visibility.Collapsed)
        If Not hasTargets Then
            _selectedTarget = Nothing
            _commands.Clear()
            _stateLine.Text = ""
            _building = False
            Return
        End If

        Dim n = 0
        For Each target In _targets
            n += 1
            Dim label = TargetDisplayLine(target)
            Dim item As New ComboBoxItem() With {
                .Tag = target,
                .IsEnabled = target.CanReach,
                .Content = New TextBlock() With {.Text = label, .TextTrimming = TextTrimming.CharacterEllipsis,
                                                 .Foreground = Role(If(target.CanReach, "TextPrimary", "TextDisabled"))}
            }
            AutomationProperties.SetAutomationId(item, "device." & n.ToString(CultureInfo.InvariantCulture))
            AutomationProperties.SetName(item, label)
            _picker.Items.Add(item)
        Next

        Dim wantedId = If(Not String.IsNullOrEmpty(_pendingPreselectId), _pendingPreselectId,
                          If(_selectedTarget IsNot Nothing, _selectedTarget.DeviceId, _store.PcPart.GetString(LastTargetKey, "")))
        Dim chosen = _targets.FirstOrDefault(Function(t) t.CanReach AndAlso String.Equals(t.DeviceId, wantedId, StringComparison.Ordinal))
        If chosen Is Nothing Then chosen = _targets.FirstOrDefault(Function(t) t.CanReach)
        _selectedTarget = chosen
        If chosen IsNot Nothing Then
            _pendingPreselectId = ""
            SelectPickerItemFor(chosen)
        End If
        _building = False
    End Sub

    Private Sub SelectPickerItemFor(target As ControllerTarget)
        Dim wasBuilding = _building
        _building = True
        For Each item In _picker.Items.OfType(Of ComboBoxItem)()
            Dim t = TryCast(item.Tag, ControllerTarget)
            If t IsNot Nothing AndAlso String.Equals(t.DeviceId, target.DeviceId, StringComparison.Ordinal) AndAlso t.Transport = target.Transport Then
                _picker.SelectedItem = item
                Exit For
            End If
        Next
        _building = wasBuilding
    End Sub

    ' ---- C2 - Commands -----------------------------------------------------------------------------

    Private Function BuildC2() As Expander
        Dim body As New StackPanel() With {.Margin = New Thickness(0, 4, 0, 8)}
        _c2Note = New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Foreground = Role("TextMuted"),
                                        .Margin = New Thickness(0, 0, 0, 4), .Visibility = Visibility.Collapsed}
        body.Children.Add(_c2Note)
        _c2Body = New StackPanel()
        body.Children.Add(_c2Body)
        Return Section("c2", True, body)
    End Function

    Private Sub RenderCommands()
        _c2Body.Children.Clear()
        _groupAnswers.Clear()
        _groupListPanels.Clear()
        _groupFormSlots.Clear()
        If _selectedTarget Is Nothing OrElse _commands.Count = 0 Then Return

        Dim groups = GroupCommands(_commands, _powerCountdownActive, _askWaitingActive)
        For Each pair In groups
            Dim groupKey = pair.Item1
            Dim verbs = pair.Item2
            If String.Equals(groupKey, GroupNotAllowed, StringComparison.Ordinal) Then
                _c2Body.Children.Add(BuildNotAllowedGroup(verbs))
            Else
                _c2Body.Children.Add(BuildCommandGroup(groupKey, verbs))
            End If
        Next
    End Sub

    Private Function BuildCommandGroup(groupKey As String, verbs As List(Of ControllerCommand)) As FrameworkElement
        Dim box As New Border() With {.Margin = New Thickness(0, 0, 0, 8), .Padding = New Thickness(0, 4, 0, 0),
                                      .BorderThickness = New Thickness(0, 1, 0, 0), .BorderBrush = Role("Border")}
        Dim stack As New StackPanel()
        Dim headingText = If(String.Equals(groupKey, GroupProgram, StringComparison.Ordinal),
                             TargetProgramHeading(_selectedTarget), T(groupKey))
        Dim heading As New TextBlock() With {.Text = headingText, .FontWeight = FontWeights.SemiBold,
                                             .Foreground = Role("TextPrimary"), .Margin = New Thickness(0, 0, 0, 4)}
        If Not String.Equals(groupKey, GroupProgram, StringComparison.Ordinal) Then
            AutomationProperties.SetAutomationId(heading, groupKey)
        End If
        AutomationProperties.SetName(heading, headingText)
        stack.Children.Add(heading)

        Dim controls As New WrapPanel() With {.Orientation = Orientation.Horizontal}
        For Each cmd In verbs
            If String.Equals(cmd.Name, "device media-control", StringComparison.Ordinal) Then
                AddMediaControlButtons(controls, cmd)
            ElseIf String.Equals(cmd.Name, "device volume-set", StringComparison.Ordinal) Then
                AddVolumeControl(controls, cmd)
            ElseIf String.Equals(cmd.Name, "device brightness-set", StringComparison.Ordinal) Then
                AddBrightnessControl(controls, cmd)
            Else
                AddCommandButton(controls, cmd, groupKey)
            End If
        Next
        stack.Children.Add(controls)

        Dim formSlot As New ContentControl() With {.HorizontalContentAlignment = HorizontalAlignment.Stretch,
                                                   .Margin = New Thickness(0, 4, 0, 0)}
        _groupFormSlots(groupKey) = formSlot
        stack.Children.Add(formSlot)

        Dim listPanel As New StackPanel() With {.Margin = New Thickness(0, 4, 0, 0)}
        _groupListPanels(groupKey) = listPanel
        stack.Children.Add(listPanel)

        Dim answers As New Dictionary(Of String, TextBlock)(StringComparer.Ordinal)
        For Each cmd In verbs
            Dim ans = MakeAnswerLine(cmd.Name)
            answers(cmd.Name) = ans
            stack.Children.Add(ans)
        Next
        ' Also hold answer lines for row-action verbs belonging to this group.
        For Each listCmd In verbs
            For Each rowVerbName In RowActionVerbsFor(listCmd.Name)
                If Not answers.ContainsKey(rowVerbName) Then
                    Dim ans = MakeAnswerLine(rowVerbName)
                    answers(rowVerbName) = ans
                    stack.Children.Add(ans)
                End If
            Next
        Next
        _groupAnswers(groupKey) = answers

        box.Child = stack
        Return box
    End Function

    Private Function MakeAnswerLine(verbName As String) As TextBlock
        Dim tb As New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Foreground = Role("TextMuted"),
                                        .Margin = New Thickness(0, 4, 0, 0), .Visibility = Visibility.Collapsed}
        AutomationProperties.SetAutomationId(tb, "answer." & VerbId(verbName))
        AutomationProperties.SetLiveSetting(tb, AutomationLiveSetting.Polite)
        Return tb
    End Function

    Private Function BuildNotAllowedGroup(disallowed As List(Of ControllerCommand)) As Expander
        Dim label = T("not-allowed-there").Replace("{n}", disallowed.Count.ToString(Globalization.CultureInfo.CurrentCulture))
        Dim header As New TextBlock() With {.Text = label, .FontWeight = FontWeights.SemiBold,
                                            .Foreground = Role("TextMuted")}
        AutomationProperties.SetAutomationId(header, GroupNotAllowed)
        AutomationProperties.SetName(header, label)
        Dim row As New WrapPanel() With {.Margin = New Thickness(0, 4, 0, 0)}
        For Each cmd In disallowed
            Dim b = MakeActionButton(VerbCaption(cmd, _lang))
            b.IsEnabled = False
            AutomationProperties.SetAutomationId(b, "do." & VerbId(cmd.Name))
            AutomationProperties.SetName(b, VerbCaption(cmd, _lang))
            row.Children.Add(b)
        Next
        Return New Expander() With {.Header = header, .IsExpanded = False, .Foreground = Role("TextMuted"), .Content = row}
    End Function

    Private Function MakeActionButton(caption As String) As Button
        Return New Button() With {
            .Content = caption, .Padding = New Thickness(10, 3, 10, 3), .Margin = New Thickness(0, 0, 6, 4),
            .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")
        }
    End Function

    Private Sub AddCommandButton(panel As WrapPanel, cmd As ControllerCommand, groupKey As String)
        Dim hasArgs = cmd.Args.Count > 0 AndAlso Not IsSpecialControlVerb(cmd.Name)
        Dim caption = VerbCaption(cmd, _lang)
        If hasArgs AndAlso Not caption.EndsWith("..", StringComparison.Ordinal) Then caption &= ".."
        Dim btn = MakeActionButton(caption)
        AutomationProperties.SetAutomationId(btn, "do." & VerbId(cmd.Name))
        AutomationProperties.SetName(btn, caption)
        Dim captured = cmd
        AddHandler btn.Click, Sub()
                                  If hasArgs Then
                                      ToggleInlineForm(captured, groupKey)
                                  Else
                                      ExecuteCommandAsync(captured, "{}", groupKey)
                                  End If
                              End Sub
        panel.Children.Add(btn)
    End Sub

    Private Sub AddMediaControlButtons(panel As WrapPanel, cmd As ControllerCommand)
        Dim labels = VerbCaption(cmd, _lang).Split(","c).Select(Function(s) s.Trim()).ToArray()
        For i = 0 To MediaControlValues.Length - 1
            Dim value = MediaControlValues(i)
            Dim label = If(i < labels.Length AndAlso labels(i).Length > 0, labels(i), value)
            Dim btn = MakeActionButton(label)
            AutomationProperties.SetAutomationId(btn, "do." & VerbId(cmd.Name) & "." & value)
            AutomationProperties.SetName(btn, label)
            Dim captured = cmd
            Dim capturedValue = value
            AddHandler btn.Click, Sub()
                                      Dim args = JsonSerializer.Serialize(New Dictionary(Of String, String) From {{"action", capturedValue}})
                                      ExecuteCommandAsync(captured, args, "g-sound")
                                  End Sub
            panel.Children.Add(btn)
        Next
    End Sub

    Private Sub AddVolumeControl(panel As WrapPanel, cmd As ControllerCommand)
        Dim caption = VerbCaption(cmd, _lang)
        Dim labelParts = caption.Split(","c).Select(Function(s) s.Trim()).ToArray()
        Dim volWord = If(labelParts.Length > 0 AndAlso labelParts(0).Length > 0, labelParts(0), caption)
        Dim muteWord = If(labelParts.Length > 1 AndAlso labelParts(1).Length > 0, labelParts(1), "Mute")

        Dim holder As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 8, 4),
                                             .VerticalAlignment = VerticalAlignment.Center}
        Dim label As New TextBlock() With {.Text = volWord, .Foreground = Role("TextPrimary"),
                                           .VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 0, 6, 0)}
        holder.Children.Add(label)
        Dim slider As New Slider() With {.Minimum = 0, .Maximum = 100, .Value = _volumeLevel, .MinWidth = 110,
                                         .TickFrequency = 5, .VerticalAlignment = VerticalAlignment.Center}
        AutomationProperties.SetAutomationId(slider, "do." & VerbId(cmd.Name))
        AutomationProperties.SetName(slider, volWord)
        Dim captured = cmd
        slider.AddHandler(Thumb.DragCompletedEvent, New DragCompletedEventHandler(Sub(s, e)
                                                                                      _volumeLevel = Math.Round(slider.Value)
                                                                                      Dim args = JsonSerializer.Serialize(New Dictionary(Of String, Object) From {{"level", CInt(_volumeLevel)}})
                                                                                      ExecuteCommandAsync(captured, args, "g-sound")
                                                                                  End Sub))
        AddHandler slider.KeyUp, Sub(s, e)
                                     If e.Key = Key.Left OrElse e.Key = Key.Right OrElse e.Key = Key.Up OrElse e.Key = Key.Down OrElse
                                        e.Key = Key.Home OrElse e.Key = Key.End OrElse e.Key = Key.PageUp OrElse e.Key = Key.PageDown Then
                                         _volumeLevel = Math.Round(slider.Value)
                                         Dim args = JsonSerializer.Serialize(New Dictionary(Of String, Object) From {{"level", CInt(_volumeLevel)}})
                                         ExecuteCommandAsync(captured, args, "g-sound")
                                     End If
                                 End Sub
        holder.Children.Add(slider)
        Dim muteBtn = MakeActionButton(muteWord)
        muteBtn.Margin = New Thickness(6, 0, 0, 0)
        AutomationProperties.SetAutomationId(muteBtn, "do." & VerbId(cmd.Name) & ".mute")
        AutomationProperties.SetName(muteBtn, muteWord)
        AddHandler muteBtn.Click, Sub()
                                      _volumeMuted = Not _volumeMuted
                                      Dim args = JsonSerializer.Serialize(New Dictionary(Of String, Object) From {{"mute", _volumeMuted}})
                                      ExecuteCommandAsync(captured, args, "g-sound")
                                  End Sub
        holder.Children.Add(muteBtn)
        panel.Children.Add(holder)
    End Sub

    Private Sub AddBrightnessControl(panel As WrapPanel, cmd As ControllerCommand)
        Dim word = VerbCaption(cmd, _lang)
        Dim holder As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 8, 4),
                                             .VerticalAlignment = VerticalAlignment.Center}
        holder.Children.Add(New TextBlock() With {.Text = word, .Foreground = Role("TextPrimary"),
                                                  .VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 0, 6, 0)})
        Dim slider As New Slider() With {.Minimum = 0, .Maximum = 100, .Value = _brightnessLevel, .MinWidth = 110,
                                         .TickFrequency = 5, .VerticalAlignment = VerticalAlignment.Center}
        AutomationProperties.SetAutomationId(slider, "do." & VerbId(cmd.Name))
        AutomationProperties.SetName(slider, word)
        Dim captured = cmd
        slider.AddHandler(Thumb.DragCompletedEvent, New DragCompletedEventHandler(Sub(s, e)
                                                                                      _brightnessLevel = Math.Round(slider.Value)
                                                                                      Dim args = JsonSerializer.Serialize(New Dictionary(Of String, Object) From {{"level", CInt(_brightnessLevel)}})
                                                                                      ExecuteCommandAsync(captured, args, "g-screen")
                                                                                  End Sub))
        AddHandler slider.KeyUp, Sub(s, e)
                                     If e.Key = Key.Left OrElse e.Key = Key.Right OrElse e.Key = Key.Up OrElse e.Key = Key.Down OrElse
                                        e.Key = Key.Home OrElse e.Key = Key.End OrElse e.Key = Key.PageUp OrElse e.Key = Key.PageDown Then
                                         _brightnessLevel = Math.Round(slider.Value)
                                         Dim args = JsonSerializer.Serialize(New Dictionary(Of String, Object) From {{"level", CInt(_brightnessLevel)}})
                                         ExecuteCommandAsync(captured, args, "g-screen")
                                     End If
                                 End Sub
        holder.Children.Add(slider)
        panel.Children.Add(holder)
    End Sub

    ' Inline argument form: only one command open at a time; required fields visible, optional
    ' fields behind "more"; plain-word field labels (never --name).
    Private Sub ToggleInlineForm(cmd As ControllerCommand, groupKey As String)
        Dim wasSame = String.Equals(_openFormVerb, cmd.Name, StringComparison.Ordinal)
        For Each slot In _groupFormSlots.Values
            slot.Content = Nothing
        Next
        If wasSame Then
            _openFormVerb = ""
            Return
        End If
        _openFormVerb = cmd.Name
        Dim slotTarget As ContentControl = Nothing
        If Not _groupFormSlots.TryGetValue(groupKey, slotTarget) Then Return

        Dim form As New StackPanel() With {.Margin = New Thickness(8, 4, 0, 4)}
        Dim inputs As New Dictionary(Of String, Func(Of Object))(StringComparer.Ordinal)
        Dim requiredArgs = cmd.Args.Where(Function(a) a.Required).ToList()
        Dim optionalArgs = cmd.Args.Where(Function(a) Not a.Required).ToList()

        For Each arg In requiredArgs
            AddArgField(form, cmd.Name, arg, inputs)
        Next
        If optionalArgs.Count > 0 Then
            Dim optPanel As New StackPanel() With {.Visibility = Visibility.Collapsed, .Margin = New Thickness(0, 2, 0, 0)}
            For Each arg In optionalArgs
                AddArgField(optPanel, cmd.Name, arg, inputs)
            Next
            Dim moreBtn = MakeActionButton(T("more"))
            moreBtn.HorizontalAlignment = HorizontalAlignment.Left
            AutomationProperties.SetAutomationId(moreBtn, "more")
            AutomationProperties.SetName(moreBtn, T("more"))
            AddHandler moreBtn.Click, Sub()
                                          optPanel.Visibility = If(optPanel.Visibility = Visibility.Visible, Visibility.Collapsed, Visibility.Visible)
                                      End Sub
            form.Children.Add(moreBtn)
            form.Children.Add(optPanel)
        End If

        Dim sendBtn = MakeActionButton(T("send"))
        sendBtn.HorizontalAlignment = HorizontalAlignment.Left
        sendBtn.Margin = New Thickness(0, 4, 0, 0)
        AutomationProperties.SetAutomationId(sendBtn, "send")
        AutomationProperties.SetName(sendBtn, T("send"))
        Dim captured = cmd
        AddHandler sendBtn.Click, Sub()
                                      Dim values As New Dictionary(Of String, Object)(StringComparer.Ordinal)
                                      For Each pair In inputs
                                          Dim val As Object = pair.Value.Invoke()
                                          If val Is Nothing Then Continue For
                                          Dim s = TryCast(val, String)
                                          If s IsNot Nothing AndAlso s.Length = 0 AndAlso Not requiredArgs.Any(Function(a) a.Name = pair.Key) Then Continue For
                                          values(pair.Key) = val
                                      Next
                                      ExecuteCommandAsync(captured, JsonSerializer.Serialize(values), groupKey)
                                  End Sub
        form.Children.Add(sendBtn)
        slotTarget.Content = form
    End Sub

    Private Sub AddArgField(parent As StackPanel, verbName As String, arg As ControllerArg,
                            inputs As Dictionary(Of String, Func(Of Object)))
        Dim labelText = ArgLabel(arg, _lang)
        Dim argId = "arg." & VerbId(verbName) & "." & arg.Name
        If String.Equals(arg.Kind, "bool", StringComparison.OrdinalIgnoreCase) Then
            Dim cb As New CheckBox() With {.Content = labelText, .Foreground = Role("TextPrimary"),
                                           .IsChecked = String.Equals(arg.DefaultValue, "true", StringComparison.OrdinalIgnoreCase),
                                           .Margin = New Thickness(0, 2, 0, 4)}
            AutomationProperties.SetAutomationId(cb, argId)
            AutomationProperties.SetName(cb, labelText)
            parent.Children.Add(cb)
            inputs(arg.Name) = Function() CBool(cb.IsChecked)
            Return
        End If
        parent.Children.Add(New TextBlock() With {.Text = labelText, .Foreground = Role("TextPrimary"),
                                                  .Margin = New Thickness(0, 2, 0, 1)})
        If arg.Values IsNot Nothing AndAlso arg.Values.Count > 0 Then
            Dim combo As New ComboBox() With {.Background = Role("SurfaceSunken"), .Foreground = Role("TextPrimary"),
                                              .BorderBrush = Role("Border"), .Margin = New Thickness(0, 0, 0, 4)}
            For Each v In arg.Values
                combo.Items.Add(v)
            Next
            If Not String.IsNullOrEmpty(arg.DefaultValue) AndAlso arg.Values.Contains(arg.DefaultValue) Then
                combo.SelectedItem = arg.DefaultValue
            ElseIf combo.Items.Count > 0 Then
                combo.SelectedIndex = 0
            End If
            AutomationProperties.SetAutomationId(combo, argId)
            AutomationProperties.SetName(combo, labelText)
            parent.Children.Add(combo)
            inputs(arg.Name) = Function() If(combo.SelectedItem, "").ToString()
            Return
        End If
        Dim tb As New TextBox() With {.Text = arg.DefaultValue, .Background = Role("SurfaceSunken"),
                                      .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border"),
                                      .Margin = New Thickness(0, 0, 0, 4)}
        AutomationProperties.SetAutomationId(tb, argId)
        AutomationProperties.SetName(tb, labelText)
        parent.Children.Add(tb)
        inputs(arg.Name) = Function()
                               If String.Equals(arg.Kind, "int", StringComparison.OrdinalIgnoreCase) Then
                                   Dim parsed As Integer
                                   If Integer.TryParse(tb.Text.Trim(), NumberStyles.Integer, CultureInfo.InvariantCulture, parsed) Then Return parsed
                                   If tb.Text.Trim().Length = 0 Then Return Nothing
                               End If
                               Return tb.Text
                           End Function
    End Sub

    Private Sub ShowGroupAnswer(groupKey As String, verbName As String, text As String, isError As Boolean)
        Dim answers As Dictionary(Of String, TextBlock) = Nothing
        If Not _groupAnswers.TryGetValue(groupKey, answers) Then Return
        For Each pair In answers
            If String.Equals(pair.Key, verbName, StringComparison.Ordinal) Then
                pair.Value.Text = text
                pair.Value.Foreground = Role(If(isError, "Danger", "TextMuted"))
                pair.Value.Visibility = If(String.IsNullOrEmpty(text), Visibility.Collapsed, Visibility.Visible)
            Else
                pair.Value.Visibility = Visibility.Collapsed
            End If
        Next
    End Sub

    Private Sub ShowListRows(groupKey As String, listVerb As String, dataJson As String)
        Dim listPanel As StackPanel = Nothing
        If Not _groupListPanels.TryGetValue(groupKey, listPanel) Then Return
        listPanel.Children.Clear()
        Dim rows = ParseListRows(dataJson)
        Dim rowVerbNames = RowActionVerbsFor(listVerb)
        Dim rowVerbs = rowVerbNames.Select(Function(rowVerb) _commands.FirstOrDefault(Function(c) c.IsAllowed AndAlso String.Equals(c.Name, rowVerb, StringComparison.Ordinal))).
            Where(Function(c) c IsNot Nothing).ToList()
        Dim n = 0
        For Each row In rows
            n += 1
            Dim line As New WrapPanel() With {.Margin = New Thickness(0, 2, 0, 2)}
            line.Children.Add(New TextBlock() With {.Text = row.Label, .Foreground = Role("TextPrimary"),
                                                    .VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 0, 8, 0)})
            For Each actionCmd In rowVerbs
                Dim btn = MakeActionButton(VerbCaption(actionCmd, _lang))
                AutomationProperties.SetAutomationId(btn, "do." & VerbId(actionCmd.Name) & "." & n.ToString(CultureInfo.InvariantCulture))
                AutomationProperties.SetName(btn, VerbCaption(actionCmd, _lang) & " " & row.Label)
                Dim capturedCmd = actionCmd
                Dim capturedRow = row
                AddHandler btn.Click, Sub()
                                          Dim argName = If(capturedCmd.Args.Count > 0, capturedCmd.Args(0).Name, "id")
                                          Dim args = JsonSerializer.Serialize(New Dictionary(Of String, String) From {{argName, capturedRow.Id}})
                                          ExecuteCommandAsync(capturedCmd, args, groupKey)
                                      End Sub
                line.Children.Add(btn)
            Next
            listPanel.Children.Add(line)
        Next
    End Sub

    ' ---- High-risk confirmation dialog (WINDOW.md 0.25 C2, rule 14 & rule 22) ----------------------

    Friend Function BuildSendConfirmDialog(cmd As ControllerCommand, targetName As String) As Window
        Dim action = VerbCaption(cmd, _lang)
        Dim title = T("send-title-named").Replace("{action}", action).Replace("{deviceName}", targetName)
        Dim w = RunDialogParts.MakeWindow(title, _role)
        AutomationProperties.SetAutomationId(w, "send-title-named")
        AutomationProperties.SetName(w, title)

        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim classKey = SendConfirmClassKey(cmd.Risk)
        Dim classLine As New TextBlock() With {.Text = T(classKey), .MaxWidth = 480, .TextWrapping = TextWrapping.Wrap,
                                               .Foreground = Role("TextPrimary")}
        AutomationProperties.SetAutomationId(classLine, classKey)
        AutomationProperties.SetName(classLine, T(classKey))
        stack.Children.Add(classLine)

        If String.Equals(cmd.Name, "device restart", StringComparison.Ordinal) AndAlso
           String.Equals(cmd.RemoteReturns, "after-sign-in", StringComparison.Ordinal) Then
            Dim caution As New TextBlock() With {.Text = T("send-restart-after-sign-in"), .MaxWidth = 480,
                                                 .TextWrapping = TextWrapping.Wrap, .Foreground = Role("TextMuted"),
                                                 .Margin = New Thickness(0, 6, 0, 0)}
            AutomationProperties.SetAutomationId(caution, "send-restart-after-sign-in")
            AutomationProperties.SetName(caution, T("send-restart-after-sign-in"))
            stack.Children.Add(caution)
        End If

        Dim sendBtn = New Button() With {.Content = T("send"), .Padding = New Thickness(10, 2, 10, 2),
                                         .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")}
        AutomationProperties.SetAutomationId(sendBtn, "send")
        AutomationProperties.SetName(sendBtn, T("send"))
        Dim cancelBtn = New Button() With {.Content = T("cancel"), .Padding = New Thickness(10, 2, 10, 2),
                                           .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border"),
                                           .IsDefault = True, .IsCancel = True}
        AutomationProperties.SetAutomationId(cancelBtn, "cancel")
        AutomationProperties.SetName(cancelBtn, T("cancel"))
        AddHandler sendBtn.Click, Sub() w.DialogResult = True
        stack.Children.Add(RunDialogParts.ButtonRow(sendBtn, cancelBtn))
        w.Content = stack
        AddHandler w.Loaded, Sub() cancelBtn.Focus()
        Return w
    End Function

    Private Function ConfirmSend(cmd As ControllerCommand, targetName As String) As Boolean
        If ConfirmSendForTest IsNot Nothing Then Return ConfirmSendForTest(cmd, targetName)
        Dim dlg = BuildSendConfirmDialog(cmd, targetName)
        dlg.Owner = Window.GetWindow(_panel)
        Return dlg.ShowDialog().GetValueOrDefault()
    End Function

    ' ---- C3 - Sent commands ------------------------------------------------------------------------

    Private Function BuildC3() As Expander
        Dim body As New StackPanel() With {.Margin = New Thickness(0, 4, 0, 0)}
        _c3Lines = New StackPanel()
        body.Children.Add(_c3Lines)
        _c3Empty = New TextBlock() With {.Text = T("c3-empty"), .TextWrapping = TextWrapping.Wrap,
                                         .Foreground = Role("TextMuted")}
        AutomationProperties.SetAutomationId(_c3Empty, "c3-empty")
        AutomationProperties.SetName(_c3Empty, T("c3-empty"))
        body.Children.Add(_c3Empty)
        Return Section("c3", False, body)
    End Function

    ' Records one sent command newest-first without argument values (rule 11 privacy discipline).
    Private Sub RecordSent(targetName As String, cmd As ControllerCommand, outcome As String)
        Dim stamp = DateTimeOffset.Now.ToString("g", CultureInfo.CurrentCulture)
        Dim outcomeWord = T(outcome)
        Dim line = stamp & " " & targetName & " - " & VerbCaption(cmd, _lang) & ": " & outcomeWord
        _sentHistory.Insert(0, line)
        If _sentHistory.Count > MaxSentHistory Then
            _sentHistory.RemoveRange(MaxSentHistory, _sentHistory.Count - MaxSentHistory)
        End If
        SaveSentHistory()
        RenderSentHistory()
    End Sub

    Private Sub RenderSentHistory()
        _c3Lines.Children.Clear()
        For Each line In _sentHistory
            _c3Lines.Children.Add(New TextBlock() With {.Text = line, .TextWrapping = TextWrapping.Wrap,
                                                        .Foreground = Role("TextPrimary"), .Margin = New Thickness(0, 0, 0, 2)})
        Next
        _c3Empty.Visibility = If(_sentHistory.Count = 0, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Private Sub LoadSentHistory()
        _sentHistory.Clear()
        If _store Is Nothing Then Return
        Dim node = TryCast(_store.PcPart.GetNode(SentHistoryKey), JsonArray)
        If node Is Nothing Then Return
        For Each item In node
            Dim s = item?.ToString()
            If Not String.IsNullOrWhiteSpace(s) Then _sentHistory.Add(s)
            If _sentHistory.Count >= MaxSentHistory Then Exit For
        Next
    End Sub

    Private Sub SaveSentHistory()
        If _store Is Nothing Then Return
        Dim arr As New JsonArray()
        For Each line In _sentHistory
            arr.Add(line)
        Next
        _store.PcPart.SetNode(SentHistoryKey, arr)
        Try
            _store.PcPart.Save()
        Catch ex As Exception When TypeOf ex Is IO.IOException OrElse TypeOf ex Is UnauthorizedAccessException
        End Try
    End Sub

    ' ---- Async calls over Sza.ExchangeKit ----------------------------------------------------------

    Friend Async Function RefreshTargetsAsync() As Task
        If _refreshing Then Return
        _refreshing = True
        Try
            Dim loaded As List(Of ControllerTarget)
            If ListTargetsForTest IsNot Nothing Then
                loaded = Await ListTargetsForTest.Invoke()
            Else
                Dim entry = CommanderExchange.Entry()
                If entry Is Nothing OrElse CommanderExchange.State() <> ExchangeState.SignedIn Then
                    loaded = New List(Of ControllerTarget)()
                Else
                    Dim kitTargets = Await CommanderExchange.Client().ListCommandTargetsAsync(entry.EntryId, ExchangeCommands.TimeoutMs)
                    loaded = kitTargets.Select(AddressOf ControllerTarget.FromKitTarget).ToList()
                End If
            End If
            Dim previousId = If(_selectedTarget?.DeviceId, "")
            Dim previousTransport = If(_selectedTarget IsNot Nothing, _selectedTarget.Transport, RemoteControlTransportKind.Server)
            _targets = OrderTargets(loaded)
            RenderTargets()
            Dim targetChanged = _selectedTarget IsNot Nothing AndAlso
                                (Not String.Equals(previousId, _selectedTarget.DeviceId, StringComparison.Ordinal) OrElse previousTransport <> _selectedTarget.Transport)
            If _selectedTarget IsNot Nothing AndAlso (targetChanged OrElse _commands.Count = 0) Then
                LoadTargetCommandsAndStateAsync(_selectedTarget)
            ElseIf _selectedTarget Is Nothing Then
                RenderCommands()
            End If
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            _c2Note.Text = CommanderExchange.AsksAgainText(ex.Reason, _lang)
            _c2Note.Visibility = Visibility.Visible
        Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is IO.IOException OrElse
                                   TypeOf ex Is TimeoutException OrElse TypeOf ex Is InvalidOperationException
            _c2Note.Text = RefusalText("unavailable", _lang)
            _c2Note.Visibility = Visibility.Visible
        Finally
            _refreshing = False
        End Try
    End Function

    Private Async Sub LoadTargetCommandsAndStateAsync(target As ControllerTarget)
        If target Is Nothing Then Return
        _commandGeneration += 1
        Dim gen = _commandGeneration
        _c2Note.Visibility = Visibility.Collapsed
        Try
            Dim loaded As List(Of ControllerCommand)
            If ListCommandsForTest IsNot Nothing Then
                loaded = Await ListCommandsForTest(target.DeviceId, _lang)
            Else
                Dim kitCommands = Await ExchangeCommands.ListAsync(target.DeviceId, _lang)
                loaded = kitCommands.Select(AddressOf ControllerCommand.FromKitCommand).ToList()
            End If
            If gen <> _commandGeneration Then Return
            _commands = loaded
            RenderCommands()
            Await QueryStateLineAsync(target, gen)
        Catch ex As ExchangeKitSignInRequiredException
            If gen <> _commandGeneration Then Return
            CommanderExchange.NoteAsksAgain(ex.Reason)
            _c2Note.Text = CommanderExchange.AsksAgainText(ex.Reason, _lang)
            _c2Note.Visibility = Visibility.Visible
        Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is IO.IOException OrElse
                                   TypeOf ex Is TimeoutException OrElse TypeOf ex Is InvalidOperationException
            If gen <> _commandGeneration Then Return
            _commands.Clear()
            RenderCommands()
            _c2Note.Text = RefusalText("unavailable", _lang)
            _c2Note.Visibility = Visibility.Visible
        End Try
    End Sub

    Private Async Function QueryStateLineAsync(target As ControllerTarget, gen As Integer) As Task
        Dim statusJson = Await TryRunQuietAsync(target, "status")
        Dim exchangeJson = Await TryRunQuietAsync(target, "exchange status")
        Dim deviceJson = Await TryRunQuietAsync(target, "device status")
        If gen <> _commandGeneration Then Return
        ApplyReadingsFromDeviceStatus(deviceJson)
        _stateLine.Text = BuildStateLine(statusJson, exchangeJson, deviceJson, _lang)
    End Function

    Private Sub ApplyReadingsFromDeviceStatus(deviceStatusJson As String)
        If String.IsNullOrWhiteSpace(deviceStatusJson) Then Return
        Try
            Using doc = JsonDocument.Parse(deviceStatusJson)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object Then Return
                Dim changed = False
                Dim vol As JsonElement
                If root.TryGetProperty("volume", vol) AndAlso vol.ValueKind = JsonValueKind.Number Then
                    Dim v As Double
                    If vol.TryGetDouble(v) Then
                        _volumeLevel = Math.Max(0, Math.Min(100, v))
                        changed = True
                    End If
                End If
                Dim muted As JsonElement
                If root.TryGetProperty("muted", muted) AndAlso (muted.ValueKind = JsonValueKind.True OrElse muted.ValueKind = JsonValueKind.False) Then
                    _volumeMuted = muted.GetBoolean()
                End If
                Dim bright As JsonElement
                If root.TryGetProperty("brightness", bright) AndAlso bright.ValueKind = JsonValueKind.Number Then
                    Dim b As Double
                    If bright.TryGetDouble(b) Then
                        _brightnessLevel = Math.Max(0, Math.Min(100, b))
                        changed = True
                    End If
                End If
                If changed Then RenderCommands()
            End Using
        Catch ex As JsonException
        End Try
    End Sub

    Private Async Function TryRunQuietAsync(target As ControllerTarget, verbName As String) As Task(Of String)
        If SendForTest Is Nothing AndAlso CommanderExchange.Entry() Is Nothing Then Return ""
        Dim cmd = _commands.FirstOrDefault(Function(c) c.IsAllowed AndAlso String.Equals(c.Name, verbName, StringComparison.Ordinal))
        If cmd Is Nothing Then Return ""
        Try
            Dim res = Await DispatchSendAsync(target, cmd, "{}")
            If res.Status = ExchangeKitCommandStatus.Done Then Return res.DataJson
        Catch
        End Try
        Return ""
    End Function

    Friend Async Sub ExecuteCommandAsync(cmd As ControllerCommand, argsJson As String, groupKey As String)
        Dim target = _selectedTarget
        If target Is Nothing OrElse cmd Is Nothing Then Return
        If NeedsSendConfirm(cmd.Risk) AndAlso Not ConfirmSend(cmd, target.Name) Then Return

        Dim isPower = cmd.Risk = ExchangeKitCommandRisk.DevicePower
        Dim isAsk = String.Equals(cmd.Name, "device ask", StringComparison.Ordinal)
        If isPower Then PowerCountdownActive = True
        If isAsk Then AskWaitingActive = True

        Dim waitText = If(target.Transport = RemoteControlTransportKind.Drive,
                          T("waiting-gd").Replace("{n}", DriveWaitMinutes.ToString(Globalization.CultureInfo.CurrentCulture)),
                          T("waiting"))
        ShowGroupAnswer(groupKey, cmd.Name, waitText, isError:=False)

        Dim result As ControllerCallResult
        Dim signInEx As ExchangeKitSignInRequiredException = Nothing
        Try
            result = Await DispatchSendAsync(target, cmd, argsJson)
        Catch ex As ExchangeKitSignInRequiredException
            signInEx = ex
            result = Nothing
        Catch ex As TimeoutException
            result = New ControllerCallResult() With {.Status = ExchangeKitCommandStatus.Failed, .ExitCode = 2, .Reason = "timeout"}
        Catch ex As Exception When ExchangeClipboard.IsTransient(ex) OrElse TypeOf ex Is IO.IOException OrElse TypeOf ex Is InvalidOperationException
            result = New ControllerCallResult() With {.Status = ExchangeKitCommandStatus.Failed, .ExitCode = 2, .Reason = "unavailable"}
        Finally
            If isPower Then PowerCountdownActive = False
            If isAsk Then AskWaitingActive = False
        End Try

        If signInEx IsNot Nothing Then
            CommanderExchange.NoteAsksAgain(signInEx.Reason)
            ShowGroupAnswer(groupKey, cmd.Name, CommanderExchange.AsksAgainText(signInEx.Reason, _lang), isError:=True)
            Return
        End If

        Dim token = OutcomeToken(result)
        RecordSent(target.Name, cmd, token)

        If String.Equals(token, "done", StringComparison.Ordinal) AndAlso RowActionVerbsFor(cmd.Name).Length > 0 Then
            ShowListRows(groupKey, cmd.Name, result.DataJson)
        End If

        Dim geText = RefusalText(token, _lang)
        If geText.Length > 0 Then
            ShowGroupAnswer(groupKey, cmd.Name, geText, isError:=True)
            If String.Equals(token, "not-permitted", StringComparison.Ordinal) Then
                LoadTargetCommandsAndStateAsync(target)
            End If
        ElseIf result.Status = ExchangeKitCommandStatus.Done OrElse result.Status = ExchangeKitCommandStatus.Accepted Then
            Dim display = T(token)
            If Not String.IsNullOrWhiteSpace(result.DataJson) AndAlso result.DataJson.Trim() <> "{}" AndAlso
               RowActionVerbsFor(cmd.Name).Length = 0 Then
                display &= " - " & result.DataJson.Trim()
            End If
            ShowGroupAnswer(groupKey, cmd.Name, display, isError:=False)
        Else
            ShowGroupAnswer(groupKey, cmd.Name, T(token), isError:=True)
        End If
    End Sub

    Private Async Function DispatchSendAsync(target As ControllerTarget, cmd As ControllerCommand, argsJson As String) As Task(Of ControllerCallResult)
        If SendForTest IsNot Nothing Then Return Await SendForTest(target, cmd, argsJson)
        Dim entry = CommanderExchange.Entry()
        If entry Is Nothing Then
            Return New ControllerCallResult() With {.Status = ExchangeKitCommandStatus.Failed, .ExitCode = 2, .Reason = "unavailable"}
        End If
        Dim isPower = cmd.Risk = ExchangeKitCommandRisk.DevicePower
        Dim delaySeconds = ReadDelaySeconds(argsJson)
        Dim timeoutMs = RemoteControlWaits.WaitMs(target.Transport, cmd.TimeoutMs, 120, isPower, RemoteControlWaits.EffectiveWaitSeconds(delaySeconds))
        Dim kitResult = Await CommanderExchange.Client().RunCommandAsync(entry.EntryId, target.DeviceId, cmd.Name, If(argsJson, "{}"), timeoutMs, cmd.KitCommand, CancellationToken.None)
        Return ControllerCallResult.FromKitResult(kitResult)
    End Function

    Private Shared Function ReadDelaySeconds(argsJson As String) As Integer
        If String.IsNullOrWhiteSpace(argsJson) Then Return 0
        Try
            Using doc = JsonDocument.Parse(argsJson)
                If doc.RootElement.ValueKind <> JsonValueKind.Object Then Return 0
                Dim p As JsonElement
                If doc.RootElement.TryGetProperty("delay-seconds", p) AndAlso p.ValueKind = JsonValueKind.Number Then
                    Dim value As Integer
                    If p.TryGetInt32(value) AndAlso value >= 0 Then Return Math.Min(value, 600)
                End If
            End Using
        Catch ex As JsonException
        End Try
        Return 0
    End Function

End Class
