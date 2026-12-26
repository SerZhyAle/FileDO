Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Reflection
Imports System.Security.Principal
Imports System.Text
Imports System.Text.Encodings.Web
Imports System.Text.Json
Imports System.Text.RegularExpressions
Imports System.Windows.Interop

' Pure .NET 10 WPF port of filedo_win_vb/AppCommands.vb using System.Text.Json (zero WinForms, zero System.Web.Extensions).
' Implements the APP-COMMANDS manifest parser, request validation, risk gate, modal check,
' status/job/window verbs, and redacted log line.

Public NotInheritable Class CommandArgSpec
    Public Name As String = ""
    Public Kind As String = "string"
    Public Required As Boolean
    Public ReadOnly Values As New List(Of String)()
End Class

Public NotInheritable Class CommandAliasSpec
    Public Spelling As String = ""
    Public Exe As String = ""
    Public Legacy As Boolean
    Public Answers As Boolean = True
End Class

Public NotInheritable Class CommandSpec
    Public Name As String = ""
    Public Risk As String = ""
    Public Audience As String = ""
    Public Forward As String = ""
    Public ColdStart As String = ""
    Public TimeoutMs As Integer
    Public ReadOnly Args As New List(Of CommandArgSpec)()
    Public ReadOnly Aliases As New List(Of CommandAliasSpec)()

    Public ReadOnly Property IsForwardNever As Boolean
        Get
            Return String.Equals(Forward, "never", StringComparison.OrdinalIgnoreCase)
        End Get
    End Property

    Public Function HasLegacyAlias() As Boolean
        Return Aliases.Any(Function(a) a.Legacy)
    End Function

    Public ReadOnly Property CompletionMs As Integer
        Get
            If TimeoutMs <= 0 Then Return 10000
            Return Math.Min(TimeoutMs, 600000)
        End Get
    End Property
End Class

Public NotInheritable Class CommandManifest
    Public SchemaVersion As Integer
    Public Product As String = ""
    Public CliVersion As String = ""
    Public ReadOnly Commands As New List(Of CommandSpec)()
    Public Raw As Dictionary(Of String, Object)

    Public Function Find(command As String) As CommandSpec
        If String.IsNullOrEmpty(command) Then Return Nothing
        Return Commands.FirstOrDefault(Function(c) String.Equals(c.Name, command, StringComparison.OrdinalIgnoreCase))
    End Function

    Public Shared Function Parse(json As String) As CommandManifest
        Using doc = JsonDocument.Parse(json)
            If doc.RootElement.ValueKind <> JsonValueKind.Object Then
                Throw New FormatException("Manifest root must be a JSON object.")
            End If
            Dim root = doc.RootElement
            Dim rawObj = TryCast(AppCommands.JsonElementToObject(root), Dictionary(Of String, Object))
            Dim m As New CommandManifest With {
                .Raw = rawObj,
                .SchemaVersion = AppCommands.GetIntProp(root, "schemaVersion"),
                .Product = AppCommands.GetStrProp(root, "product"),
                .CliVersion = AppCommands.GetStrProp(root, "cliVersion")
            }
            Dim productExe = AppCommands.GetStrProp(root, "exe")
            If productExe = "" Then productExe = "filedo.exe"

            Dim commandsEl As JsonElement
            If root.TryGetProperty("commands", commandsEl) AndAlso commandsEl.ValueKind = JsonValueKind.Array Then
                For Each c In commandsEl.EnumerateArray()
                    If c.ValueKind <> JsonValueKind.Object Then Continue For
                    Dim exe = AppCommands.GetStrProp(c, "exe")
                    If exe <> "" AndAlso Not String.Equals(exe, "filedo.exe", StringComparison.OrdinalIgnoreCase) Then Continue For
                    Dim verbExe = If(exe <> "", exe, productExe)
                    Dim spec As New CommandSpec With {
                        .Name = AppCommands.GetStrProp(c, "name"),
                        .Risk = AppCommands.GetStrProp(c, "risk"),
                        .Audience = AppCommands.GetStrProp(c, "audience"),
                        .Forward = AppCommands.GetStrProp(c, "forward"),
                        .ColdStart = AppCommands.GetStrProp(c, "coldStart"),
                        .TimeoutMs = AppCommands.GetIntProp(c, "timeoutMs")
                    }
                    Dim aliasesEl As JsonElement
                    If c.TryGetProperty("aliases", aliasesEl) AndAlso aliasesEl.ValueKind = JsonValueKind.Array Then
                        For Each rawA In aliasesEl.EnumerateArray()
                            If rawA.ValueKind = JsonValueKind.String Then
                                spec.Aliases.Add(New CommandAliasSpec With {.Spelling = If(rawA.GetString(), ""), .Exe = verbExe, .Legacy = False, .Answers = True})
                            ElseIf rawA.ValueKind = JsonValueKind.Object Then
                                Dim aExe = AppCommands.GetStrProp(rawA, "exe")
                                Dim answers = True
                                Dim ansEl As JsonElement
                                If rawA.TryGetProperty("answers", ansEl) AndAlso (ansEl.ValueKind = JsonValueKind.True OrElse ansEl.ValueKind = JsonValueKind.False) Then
                                    answers = ansEl.GetBoolean()
                                End If
                                spec.Aliases.Add(New CommandAliasSpec With {
                                    .Spelling = AppCommands.GetStrProp(rawA, "spelling"),
                                    .Exe = If(aExe <> "", aExe, verbExe),
                                    .Legacy = AppCommands.GetBoolProp(rawA, "legacy"),
                                    .Answers = answers
                                })
                            End If
                        Next
                    End If
                    Dim argsEl As JsonElement
                    If c.TryGetProperty("args", argsEl) AndAlso argsEl.ValueKind = JsonValueKind.Array Then
                        For Each a In argsEl.EnumerateArray()
                            If a.ValueKind <> JsonValueKind.Object Then Continue For
                            Dim arg As New CommandArgSpec With {
                                .Name = AppCommands.GetStrProp(a, "name"),
                                .Kind = AppCommands.GetStrProp(a, "kind"),
                                .Required = AppCommands.GetBoolProp(a, "required")
                            }
                            Dim valsEl As JsonElement
                            If a.TryGetProperty("values", valsEl) AndAlso valsEl.ValueKind = JsonValueKind.Array Then
                                For Each v In valsEl.EnumerateArray()
                                    If v.ValueKind = JsonValueKind.String Then
                                        Dim s = v.GetString()
                                        If s IsNot Nothing Then arg.Values.Add(s)
                                    End If
                                Next
                            End If
                            spec.Args.Add(arg)
                        Next
                    End If
                    m.Commands.Add(spec)
                Next
            End If
            Return m
        End Using
    End Function
End Class

Public NotInheritable Class CommandRequest
    Public Spec As CommandSpec
    Public Command As String = ""
    Public Args As New List(Of String)()
    Public Options As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
    Public RequestId As String = ""
    Public WorkingDir As String = ""
    Public Origin As String = ""
    Public Legacy As Boolean
    ' Set by the listener, never read from the request: the caller is FileDO's own Commander (FILEDO-0486).
    Public ByOwner As Boolean
    ' Private external sibling-program job payload from FileDO's own Commander (FILEDO-0434).
    Public ExternalJob As ExternalProgramJob
End Class

Public NotInheritable Class PendingCommand
    Public Poll As Func(Of Boolean)
    Public Done As Func(Of CommandResponse)
    Public TimedOut As Func(Of CommandResponse)
End Class

Public NotInheritable Class CommandResponse
    Public RequestId As String = ""
    Public Command As String = ""
    Public Status As String = ""
    Public Verdict As String = ""
    Public ExitCode As Integer
    Public Reason As String = ""
    Public Message As String = ""
    Public Data As Dictionary(Of String, Object)
    Public Pending As PendingCommand

    Public Shared Function VerdictFor(status As String, exitCode As Integer) As String
        If String.Equals(status, "done", StringComparison.Ordinal) OrElse String.Equals(status, "accepted", StringComparison.Ordinal) Then
            Return "Done"
        End If
        If exitCode = 16 Then Return "Stopped"
        If String.Equals(status, "failed", StringComparison.Ordinal) AndAlso (exitCode = 1 OrElse exitCode = 20 OrElse exitCode = 21) Then
            Return "Failed"
        End If
        Return "Not proven"
    End Function

    Public Shared Function Done(message As String, Optional data As Dictionary(Of String, Object) = Nothing) As CommandResponse
        Return New CommandResponse With {.Status = "done", .Verdict = "Done", .ExitCode = 0, .Message = message, .Data = data}
    End Function

    Public Shared Function Refused(code As Integer, reason As String, message As String) As CommandResponse
        Return New CommandResponse With {.Status = "refused", .Verdict = VerdictFor("refused", code), .ExitCode = code, .Reason = reason, .Message = message}
    End Function

    Public Shared Function Busy(message As String) As CommandResponse
        Return New CommandResponse With {.Status = "busy", .Verdict = "Not proven", .ExitCode = 11, .Reason = "busy", .Message = message}
    End Function

    Public Shared Function Failed(code As Integer, reason As String, message As String, Optional data As Dictionary(Of String, Object) = Nothing) As CommandResponse
        Return New CommandResponse With {.Status = "failed", .Verdict = VerdictFor("failed", code), .ExitCode = code, .Reason = reason, .Message = message, .Data = data}
    End Function

    Public Function ToLine() As String
        Dim effectiveVerdict = If(Not String.IsNullOrEmpty(Verdict), Verdict, VerdictFor(Status, ExitCode))
        Dim d As New Dictionary(Of String, Object) From {
            {"schemaVersion", 1}, {"requestId", If(RequestId, "")}, {"status", Status}, {"verdict", effectiveVerdict}, {"exitCode", ExitCode}
        }
        If Not String.IsNullOrEmpty(Command) Then d("command") = Command
        If Not String.IsNullOrEmpty(Reason) AndAlso Status <> "done" AndAlso Status <> "accepted" Then d("reason") = Reason
        If Not String.IsNullOrEmpty(Message) Then d("message") = Message
        If Data IsNot Nothing Then d("data") = Data
        Return JsonSerializer.Serialize(d, AppCommands.JsonOptions)
    End Function
End Class

Public Module AppCommands

    Public Const MaxRequestBytes As Integer = 64 * 1024
    Public Const MaxArgBytes As Integer = 32 * 1024

    Private Const ManifestResource As String = "FileDOWpf.cli-commands.json"
    Private manifestValue As CommandManifest
    Private ReadOnly manifestGate As New Object()

    Public ReadOnly JsonOptions As New JsonSerializerOptions() With {
        .WriteIndented = False,
        .Encoder = JavaScriptEncoder.UnsafeRelaxedJsonEscaping
    }

    Friend Function JsonElementToObject(el As JsonElement) As Object
        Select Case el.ValueKind
            Case JsonValueKind.Object
                Dim dict As New Dictionary(Of String, Object)(StringComparer.Ordinal)
                For Each prop In el.EnumerateObject()
                    dict(prop.Name) = JsonElementToObject(prop.Value)
                Next
                Return dict
            Case JsonValueKind.Array
                Dim list As New List(Of Object)()
                For Each item In el.EnumerateArray()
                    list.Add(JsonElementToObject(item))
                Next
                Return list
            Case JsonValueKind.String
                Return el.GetString()
            Case JsonValueKind.Number
                Dim iVal As Integer
                If el.TryGetInt32(iVal) Then Return iVal
                Dim lVal As Long
                If el.TryGetInt64(lVal) Then Return lVal
                Return el.GetDouble()
            Case JsonValueKind.True
                Return True
            Case JsonValueKind.False
                Return False
            Case Else
                Return Nothing
        End Select
    End Function

    Friend Function GetStrProp(obj As JsonElement, name As String) As String
        Dim el As JsonElement
        If obj.ValueKind = JsonValueKind.Object AndAlso obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.String Then
            Return If(el.GetString(), "")
        End If
        Return ""
    End Function

    Friend Function GetIntProp(obj As JsonElement, name As String) As Integer
        Dim el As JsonElement
        Dim v As Integer
        If obj.ValueKind = JsonValueKind.Object AndAlso obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.Number AndAlso el.TryGetInt32(v) Then
            Return v
        End If
        Return 0
    End Function

    Friend Function GetBoolProp(obj As JsonElement, name As String) As Boolean
        Dim el As JsonElement
        If obj.ValueKind = JsonValueKind.Object AndAlso obj.TryGetProperty(name, el) Then
            If el.ValueKind = JsonValueKind.True Then Return True
            If el.ValueKind = JsonValueKind.False Then Return False
        End If
        Return False
    End Function

    Public Function PipeName() As String
        Dim sid = "unknown"
        Try
            Using id = WindowsIdentity.GetCurrent()
                If id.User IsNot Nothing Then sid = id.User.Value
            End Using
        Catch ex As Exception
            ShellLog.Write("read the user for the command pipe", ex)
        End Try
        Dim session = 0
        Try
            Using p = Process.GetCurrentProcess()
                session = p.SessionId
            End Using
        Catch ex As Exception
            ShellLog.Write("read the session for the command pipe", ex)
        End Try
        Return "FileDO_Commands_" & sid & "_" & session.ToString(Globalization.CultureInfo.InvariantCulture)
    End Function

    Public Function ManifestText() As String
        Using s = Assembly.GetExecutingAssembly().GetManifestResourceStream(ManifestResource)
            If s Is Nothing Then Return ""
            Using r As New StreamReader(s, New UTF8Encoding(False))
                Return r.ReadToEnd()
            End Using
        End Using
    End Function

    Public Function Manifest() As CommandManifest
        SyncLock manifestGate
            If manifestValue Is Nothing Then
                Try
                    manifestValue = CommandManifest.Parse(ManifestText())
                Catch ex As Exception
                    ShellLog.Write("read the command manifest", ex)
                    manifestValue = New CommandManifest()
                End Try
            End If
            Return manifestValue
        End SyncLock
    End Function

    Public Function ReadRequest(line As String, m As CommandManifest, ByRef request As CommandRequest) As CommandResponse
        request = Nothing
        If line Is Nothing OrElse line.Trim().Length = 0 Then Return CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed"))
        If Encoding.UTF8.GetByteCount(line) > MaxRequestBytes Then Return CommandResponse.Refused(10, "too-large", Localization.T("appcmd_too_large"))

        Dim doc As JsonDocument = Nothing
        Try
            doc = JsonDocument.Parse(line)
        Catch
            doc = Nothing
        End Try
        If doc Is Nothing Then Return CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed"))

        Using doc
            If doc.RootElement.ValueKind <> JsonValueKind.Object Then
                Return CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed"))
            End If
            Dim root = doc.RootElement

            Dim id = GetStrProp(root, "requestId")
            If String.IsNullOrWhiteSpace(id) Then Return CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed"))
            Dim answer = Function(r As CommandResponse) As CommandResponse
                             r.RequestId = id
                             Return r
                         End Function

            Dim svEl As JsonElement
            Dim sv As Integer
            If Not root.TryGetProperty("schemaVersion", svEl) OrElse svEl.ValueKind <> JsonValueKind.Number OrElse Not svEl.TryGetInt32(sv) Then
                Return answer(CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed")))
            End If
            If sv > 1 Then Return answer(CommandResponse.Refused(2, "schema", Localization.T("appcmd_schema")))
            If sv < 1 Then Return answer(CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed")))

            Dim command = GetStrProp(root, "command")
            Dim spec = m.Find(command)
            If spec Is Nothing Then
                Dim unknownResp = answer(CommandResponse.Refused(10, "unknown-verb", Localization.T("appcmd_unknown_verb")))
                unknownResp.Command = command
                Return unknownResp
            End If

            Dim args As New List(Of String)()
            Dim rawArgsEl As JsonElement
            If root.TryGetProperty("args", rawArgsEl) AndAlso rawArgsEl.ValueKind <> JsonValueKind.Null Then
                If rawArgsEl.ValueKind <> JsonValueKind.Array Then
                    Dim badArgsResp = answer(CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed")))
                    badArgsResp.Command = spec.Name
                    Return badArgsResp
                End If
                For Each a In rawArgsEl.EnumerateArray()
                    If a.ValueKind <> JsonValueKind.String Then
                        Dim badItemResp = answer(CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed")))
                        badItemResp.Command = spec.Name
                        Return badItemResp
                    End If
                    Dim s = a.GetString()
                    If s Is Nothing Then
                        Dim nullItemResp = answer(CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed")))
                        nullItemResp.Command = spec.Name
                        Return nullItemResp
                    End If
                    If Encoding.UTF8.GetByteCount(s) > MaxArgBytes Then
                        Dim tooLargeResp = answer(CommandResponse.Refused(10, "too-large", Localization.T("appcmd_too_large")))
                        tooLargeResp.Command = spec.Name
                        Return tooLargeResp
                    End If
                    args.Add(s)
                Next
            End If

            Dim options As Dictionary(Of String, String) = Nothing
            ' job run (FILEDO-0416): its own options end at "--"; what follows is the command it hands over.
            Dim problem = ParseArgs(spec, If(spec.Name = "job run", BeforeDash(args), args), options)
            If problem IsNot Nothing Then
                Dim parseResp = answer(CommandResponse.Refused(10, "bad-argument", problem))
                parseResp.Command = spec.Name
                Return parseResp
            End If

            request = New CommandRequest With {
                .Spec = spec,
                .Command = spec.Name,
                .Args = args,
                .Options = options,
                .RequestId = id,
                .WorkingDir = GetStrProp(root, "workingDir"),
                .Origin = GetStrProp(root, "origin"),
                .Legacy = GetBoolProp(root, "legacy")
            }
            Return Nothing
        End Using
    End Function

    Public Function ParseArgs(spec As CommandSpec, args As IList(Of String), ByRef options As Dictionary(Of String, String)) As String
        options = New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Dim i = 0
        While i < args.Count
            Dim a = If(args(i), "")
            If a = "--" Then
                If i + 1 < args.Count Then Return Localization.Format(Localization.T("appcmd_arg_value"), spec.Name)
                Exit While
            End If
            If Not a.StartsWith("--", StringComparison.Ordinal) OrElse a.Length = 2 Then
                Return Localization.Format(Localization.T("appcmd_arg_value"), spec.Name)
            End If
            Dim body = a.Substring(2)
            Dim eq = body.IndexOf("="c)
            Dim name = If(eq >= 0, body.Substring(0, eq), body)
            Dim hasValue = eq >= 0
            Dim value = If(hasValue, body.Substring(eq + 1), "")
            Dim arg = spec.Args.FirstOrDefault(Function(x) String.Equals(x.Name, name, StringComparison.OrdinalIgnoreCase))
            If arg Is Nothing Then Return Localization.Format(Localization.T("appcmd_arg_unknown"), SafeWord(name), spec.Name)
            If options.ContainsKey(arg.Name) Then Return Localization.Format(Localization.T("appcmd_arg_twice"), arg.Name)
            If arg.Kind = "bool" Then
                If Not hasValue Then
                    value = "true"
                ElseIf value <> "true" AndAlso value <> "false" Then
                    Return Localization.Format(Localization.T("appcmd_arg_bool"), arg.Name)
                End If
                options(arg.Name) = value
                i += 1
                Continue While
            End If
            If Not hasValue Then
                If i + 1 >= args.Count Then Return Localization.Format(Localization.T("appcmd_arg_needs"), arg.Name)
                i += 1
                value = If(args(i), "")
            End If
            Select Case arg.Kind
                Case "int"
                    Dim n As Integer
                    If Not Integer.TryParse(value, Globalization.NumberStyles.AllowLeadingSign, Globalization.CultureInfo.InvariantCulture, n) Then
                        Return Localization.Format(Localization.T("appcmd_arg_int"), arg.Name)
                    End If
                Case "enum"
                    If Not arg.Values.Contains(value) Then Return Localization.Format(Localization.T("appcmd_arg_enum"), arg.Name, String.Join(", ", arg.Values))
            End Select
            options(arg.Name) = value
            i += 1
        End While
        For Each arg In spec.Args
            If arg.Required AndAlso Not options.ContainsKey(arg.Name) Then Return Localization.Format(Localization.T("appcmd_arg_required"), spec.Name, arg.Name)
        Next
        Return Nothing
    End Function

    Private Function SafeWord(word As String) As String
        If word IsNot Nothing AndAlso Regex.IsMatch(word, "^[A-Za-z][A-Za-z0-9-]{0,31}$") Then Return word
        Return "?"
    End Function

    Public Function Gate(spec As CommandSpec, Optional legacy As Boolean = False, Optional args As IList(Of String) = Nothing) As CommandResponse
        If spec Is Nothing OrElse spec.IsForwardNever OrElse String.Equals(spec.Risk, "safe", StringComparison.Ordinal) Then Return Nothing
        If legacy AndAlso spec.HasLegacyAlias() Then Return Nothing
        ' `job run` (APP-COMMANDS 0.10 item AG.1, Risk): the class is that of the handed verb, so a verb the catalog calls
        ' read-only is safe; every other verb needs the switch, whatever --origin says.
        If args IsNot Nothing AndAlso String.Equals(spec.Name, "job run", StringComparison.Ordinal) Then
            Dim dash = args.IndexOf("--")
            If dash >= 0 AndAlso dash + 1 < args.Count AndAlso JobHost.CatalogReadOnly(args.Skip(dash + 1).ToList()) Then Return Nothing
        End If
        If ShellSettings.AcceptsRestrictedCommands() Then Return Nothing
        Return CommandResponse.Refused(12, "switch-off", Localization.Format(Localization.T("appcmd_switch_off"), Localization.T("settings_commands_restricted")))
    End Function

    Public Function ModalOpen() As Boolean
        If ComponentDispatcher.IsThreadModal Then Return True
        Dim app = System.Windows.Application.Current
        If app IsNot Nothing Then
            For Each w As System.Windows.Window In app.Windows
                Dim kw = TryCast(w, Sza.UiKit.Shell.KitWindow)
                If kw IsNot Nothing AndAlso kw.Spec IsNot Nothing AndAlso kw.Spec.Modal AndAlso kw.IsVisible Then
                    Return True
                End If
            Next
        End If
        Return False
    End Function

    Public Function StatusData(host As AppHost) As Dictionary(Of String, Object)
        Dim pid = 0
        Using p = Process.GetCurrentProcess()
            pid = p.Id
        End Using
        Return New Dictionary(Of String, Object) From {
            {"version", LogReport.BuildStamp()},
            {"pid", pid},
            {"shellOpen", host.ShellOpen},
            {"managerOpen", host.ManagerOpen},
            {"trayHeld", host.TrayHeld},
            {"runningJobs", host.RunningJobs},
            {"acceptsRestrictedCommands", ShellSettings.AcceptsRestrictedCommands()}
        }
    End Function

    Public Function Execute(request As CommandRequest) As CommandResponse
        Dim host = AppHost.Current
        If host Is Nothing OrElse host.IsClosing OrElse ModalOpen() Then Return CommandResponse.Busy(Localization.T("appcmd_busy"))
        Dim m = Manifest()
        Select Case request.Spec.Name
            Case "status"
                Return CommandResponse.Done(Localization.T("appcmd_done_status"), StatusData(host))
            Case "show"
                host.ShowShell()
                Return CommandResponse.Done(Localization.T("appcmd_done_show"))
            Case "disk-manager show"
                host.ShowManager()
                Return CommandResponse.Done(Localization.T("appcmd_done_manager"))
            Case "settings show"
                host.ShowSettings()
                Return CommandResponse.Done(Localization.T("appcmd_done_settings"))
            Case "tray start"
                Return CommandResponse.Done(Localization.T("appcmd_done_tray"))
            Case "job run"
                Return RunJob(request)
            Case JobHost.InternalProgramJobCommand
                Return RunExternalJob(request)
            Case "job list"
                Dim runs = host.Runs()
                Return CommandResponse.Done(JobsMessage(runs), New Dictionary(Of String, Object) From {
                    {"jobs", RunSnapshot.ToData(runs)}, {"queues", QueuesData(JobHost.Current)}})
            Case "job start"
                Return StartOneJob(JobHost.Current, OptionOf(request, "id"), request.ByOwner)
            Case "job continue"
                Return ContinueOneJob(JobHost.Current, OptionOf(request, "id"), request.ByOwner)
            Case "job move"
                Return MoveOneJob(JobHost.Current, OptionOf(request, "id"), OptionOf(request, "queue"))
            Case "job hold"
                Return HoldNamedQueue(JobHost.Current, OptionOf(request, "queue"), OptionOf(request, "off") = "true")
            Case "job stop"
                ' FILEDO-0418: `job stop --id` over the pipe stops that one job of the host, never every run.
                Dim stopId As String = Nothing
                If request.Options.TryGetValue("id", stopId) Then
                    ' FILEDO-0503: a present but empty/blank id is refused like job start/continue/move, never widened to all runs.
                    If String.IsNullOrWhiteSpace(stopId) Then Return CommandResponse.Refused(10, "bad-argument", Localization.Format(Localization.T("appcmd_arg_needs"), "id"))
                    Return StopOneJob(JobHost.Current, stopId)
                End If
                Dim scope As String = Nothing
                If Not request.Options.TryGetValue("where", scope) OrElse String.IsNullOrEmpty(scope) Then scope = "all"
                Dim cleared As Integer
                Dim asked = host.StopRuns(scope, cleared)
                Dim data = StopData(asked, cleared)
                If host.RunsLeft(scope) = 0 Then Return CommandResponse.Done(StopMessage(asked, cleared), data)
                Return AfterRunsEnd(scope,
                                    Function() CommandResponse.Done(StopMessage(asked, cleared), data),
                                    Function() CommandResponse.Failed(2, "timeout", Localization.T("appcmd_stop_timeout"), data))
            Case "quit"
                Dim stopJobs As String = Nothing
                request.Options.TryGetValue("stop-jobs", stopJobs)
                If String.Equals(stopJobs, "true", StringComparison.Ordinal) AndAlso host.RunsLeft("all") > 0 Then
                    Dim cleared As Integer
                    Dim asked = host.StopRuns("all", cleared)
                    Dim data = StopData(asked, cleared)
                    Return AfterRunsEnd("all", AddressOf CloseProgram,
                                        Function() CommandResponse.Failed(2, "timeout", Localization.T("appcmd_quit_stop_timeout"), data))
                End If
                If host.RunningJobs > 0 Then Return CommandResponse.Busy(Localization.T("appcmd_busy_runs"))
                Return CloseProgram()
            Case "version"
                Return CommandResponse.Done(Localization.Format(Localization.T("appcmd_done_version"), m.Product, LogReport.BuildStamp(), m.CliVersion),
                                            New Dictionary(Of String, Object) From {{"product", m.Product}, {"version", LogReport.BuildStamp()}, {"cliVersion", m.CliVersion}})
            Case "commands"
                Return CommandResponse.Done(Localization.T("appcmd_done_commands"), m.Raw)
        End Select
        Return CommandResponse.Refused(10, "unknown-verb", Localization.T("appcmd_unknown_verb"))
    End Function

    ' `job stop --id <runId>` (APP-COMMANDS 0.10 section 14): the answers filedo.exe gives without the window program -
    ' stop-requested, already-finished (with the verdict) or unknown-run - for a job the host holds.
    Friend Function StopOneJob(jobs As JobHost, id As String) As CommandResponse
        Dim data As New Dictionary(Of String, Object) From {{"runId", id}, {"stopped", 0}, {"cleared", 0}}
        Dim job = jobs?.Find(id)
        If job Is Nothing Then Return CommandResponse.Refused(11, "unknown-run", Localization.Format(Localization.T("appcmd_stop_one_unknown"), id))
        If job.State = JobHost.StateDone Then
            data("outcome") = "already-finished"
            If job.Verdict <> "" Then data("verdict") = job.Verdict
            Return CommandResponse.Done(Localization.Format(Localization.T("appcmd_stop_one_finished"), id), data)
        End If
        jobs.StopJob(id)
        data("outcome") = "stop-requested"
        data("stopped") = 1
        Return CommandResponse.Done(Localization.Format(Localization.T("appcmd_stop_one"), id), data)
    End Function

    ' ---- Change of mind (FILEDO-0486): none of these waits for a job's end ---------------------------------------------

    Private Function OptionOf(request As CommandRequest, name As String) As String
        Dim value As String = Nothing
        Return If(request.Options.TryGetValue(name, value), If(value, ""), "")
    End Function

    ' The job of `id`, or the refusal: bad-argument for an empty id, unknown-run for one the host does not hold.
    Private Function FindJob(jobs As JobHost, id As String, ByRef refused As CommandResponse) As HostJob
        refused = Nothing
        If String.IsNullOrWhiteSpace(id) Then
            refused = CommandResponse.Refused(10, "bad-argument", Localization.Format(Localization.T("appcmd_arg_needs"), "id"))
            Return Nothing
        End If
        Dim job = jobs?.Find(id)
        If job Is Nothing Then refused = CommandResponse.Refused(11, "unknown-run", Localization.Format(Localization.T("appcmd_stop_one_unknown"), id))
        Return job
    End Function

    ' `job start --id`: a waiting job starts now; only the owner's start releases a job that waits for the owner.
    Friend Function StartOneJob(jobs As JobHost, id As String, byOwner As Boolean) As CommandResponse
        Dim refused As CommandResponse = Nothing
        Dim job = FindJob(jobs, id, refused)
        If job Is Nothing Then Return refused
        Dim data As New Dictionary(Of String, Object) From {{"runId", id}}
        If job.State = JobHost.StateDone Then
            data("outcome") = "already-finished"
            If job.Verdict <> "" Then data("verdict") = job.Verdict
            Return CommandResponse.Done(Localization.Format(Localization.T("appcmd_stop_one_finished"), id), data)
        End If
        If job.State = JobHost.StateRunning Then
            data("outcome") = "already-running"
            Return CommandResponse.Done(Localization.Format(Localization.T("appcmd_start_running"), id), data)
        End If
        If job.WaitsForOwner AndAlso Not byOwner Then
            Return CommandResponse.Refused(12, "needs-person", Localization.Format(Localization.T("appcmd_start_needs_owner"), id))
        End If
        jobs.StartNow(id, byOwner)
        If job.State = JobHost.StateDone Then
            ' It left at once: Windows' prompt was refused, or the program could not be started.
            data("verdict") = job.Verdict
            Return CommandResponse.Failed(If(job.ExitCode = 0, 2, job.ExitCode), If(job.Reason = "", "start-failed", job.Reason),
                                          Localization.Format(Localization.T("appcmd_start_failed"), id), data)
        End If
        data("outcome") = "started"
        Return CommandResponse.Done(Localization.Format(Localization.T("appcmd_jobrun_started"), id), data)
    End Function

    ' `job continue --id`: a stopped job runs again as a new run; the answer names it as `job run` does.
    Friend Function ContinueOneJob(jobs As JobHost, id As String, byOwner As Boolean) As CommandResponse
        Dim refused As CommandResponse = Nothing
        Dim job = FindJob(jobs, id, refused)
        If job Is Nothing Then Return refused
        Dim again = jobs.ContinueJob(id, byOwner)
        If again Is Nothing Then Return CommandResponse.Refused(10, "bad-argument", Localization.Format(Localization.T("appcmd_continue_not_stopped"), id))
        Dim state = If(again.State = JobHost.StateQueued, "queued", "started")
        Dim data As New Dictionary(Of String, Object) From {
            {"runId", again.RunId}, {"eventsPath", again.EventsPath}, {"state", state}, {"place", again.Place},
            {"origin", again.Origin}, {"continuedRunId", id}}
        If again.Place = JobHost.PlaceQueue Then data("queue") = again.QueueName
        Dim message = Localization.Format(Localization.T(If(state = "queued", "appcmd_jobrun_queued", "appcmd_jobrun_started")), again.RunId)
        Return New CommandResponse With {.Status = "accepted", .Verdict = "Done", .ExitCode = 0, .Message = message, .Data = data}
    End Function

    ' `job move --id --queue`: a waiting job goes into another named queue.
    Friend Function MoveOneJob(jobs As JobHost, id As String, queueName As String) As CommandResponse
        If Not JobHost.ValidQueueName(queueName) Then Return CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_queue_bad"))
        Dim refused As CommandResponse = Nothing
        Dim job = FindJob(jobs, id, refused)
        If job Is Nothing Then Return refused
        If Not jobs.MoveToQueue(id, queueName) Then Return CommandResponse.Refused(10, "bad-argument", Localization.Format(Localization.T("appcmd_move_not_waiting"), id))
        Dim data As New Dictionary(Of String, Object) From {
            {"runId", id}, {"queue", job.QueueName}, {"state", If(job.State = JobHost.StateQueued, "queued", "started")}}
        Return CommandResponse.Done(Localization.Format(Localization.T("appcmd_move_done"), id, job.QueueName), data)
    End Function

    ' `job hold --queue [--off]`: hold a named queue, or let it run again.
    Friend Function HoldNamedQueue(jobs As JobHost, queueName As String, off As Boolean) As CommandResponse
        If Not JobHost.ValidQueueName(queueName) Then Return CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_queue_bad"))
        If jobs Is Nothing Then Return CommandResponse.Refused(10, "place-unsupported", Localization.T("appcmd_jobrun_no_host"))
        jobs.HoldQueue(queueName, Not off)
        Dim q = jobs.Queue(queueName)
        Dim data As New Dictionary(Of String, Object) From {{"queue", q.Name}, {"held", q.Held}}
        Return CommandResponse.Done(Localization.Format(Localization.T(If(off, "appcmd_hold_off", "appcmd_hold_on")), q.Name), data)
    End Function

    ' `data.queues` of `job list`: every named queue of the host, its hold and its fixed clash rule.
    Friend Function QueuesData(jobs As JobHost) As List(Of Dictionary(Of String, Object))
        Dim out As New List(Of Dictionary(Of String, Object))()
        If jobs Is Nothing Then Return out
        For Each q In jobs.Queues()
            out.Add(New Dictionary(Of String, Object) From {{"name", q.Name}, {"held", q.Held}, {"clashRule", q.ClashRule}})
        Next
        Return out
    End Function

    Friend Function BeforeDash(args As IList(Of String)) As List(Of String)
        Dim out As New List(Of String)()
        For Each a In args
            If a = "--" Then Exit For
            out.Add(a)
        Next
        Return out
    End Function

    ' `job run` (APP-COMMANDS 0.10 item AG.1): the command after "--" goes to the job host, and the answer comes at once
    ' with the run id and the events file the host chose. The handed command keeps its own refusals (filedo.exe makes
    ' them when the job runs); the class rule 13 applies is the handed verb's, checked before this by Gate.
    Friend Function RunJob(request As CommandRequest) As CommandResponse
        Dim jobs = JobHost.Current
        If jobs Is Nothing Then Return CommandResponse.Refused(10, "place-unsupported", Localization.T("appcmd_jobrun_no_host"))
        Dim dash = request.Args.IndexOf("--")
        Dim handed = If(dash >= 0, request.Args.Skip(dash + 1).ToList(), New List(Of String)())
        Dim place As String = Nothing, queueName As String = Nothing, origin As String = Nothing
        request.Options.TryGetValue("place", place)
        request.Options.TryGetValue("queue", queueName)
        request.Options.TryGetValue("origin", origin)
        If String.IsNullOrEmpty(place) Then place = JobHost.PlaceNow
        If handed.Count = 0 OrElse (place = JobHost.PlaceQueue AndAlso Not JobHost.ValidQueueName(queueName)) OrElse
           (place <> JobHost.PlaceQueue AndAlso Not String.IsNullOrEmpty(queueName)) Then
            Return CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_jobrun_bad"))
        End If
        Dim refusal As String = Nothing
        Dim job = jobs.Submit(handed, place, queueName, origin, refusal, request.WorkingDir)
        If job Is Nothing Then
            Dim key = If(refusal = "not-queueable", "appcmd_jobrun_not_queueable", If(refusal = "place-unsupported", "appcmd_jobrun_place", "appcmd_jobrun_bad"))
            Return CommandResponse.Refused(10, If(refusal, "bad-argument"), Localization.T(key))
        End If
        Dim state = If(job.State = JobHost.StateQueued, "queued", "started")
        Dim data As New Dictionary(Of String, Object) From {
            {"runId", job.RunId}, {"eventsPath", job.EventsPath}, {"state", state}, {"place", place}, {"origin", job.Origin}}
        If place = JobHost.PlaceQueue Then data("queue") = job.QueueName
        Dim message = Localization.Format(Localization.T(If(state = "queued", "appcmd_jobrun_queued", "appcmd_jobrun_started")), job.RunId)
        Return New CommandResponse With {.Status = "accepted", .Verdict = "Done", .ExitCode = 0, .Message = message, .Data = data}
    End Function

    ' Reads the private `commander.program-job` pipe request (FILEDO-0434). Returns False for every other command so
    ' public manifest parsing stays untouched. Non-Commander callers receive `unknown-verb` (exit 10).
    Public Function TryReadCommanderProgramJob(line As String, callerImage As String, hostDir As String,
                                               ByRef request As CommandRequest, ByRef refusal As CommandResponse,
                                               Optional recordedDir As String = Nothing) As Boolean
        request = Nothing
        refusal = Nothing
        If line Is Nothing OrElse Not line.Contains(JobHost.InternalProgramJobCommand, StringComparison.Ordinal) Then Return False
        If Encoding.UTF8.GetByteCount(line) > MaxRequestBytes Then
            refusal = CommandResponse.Refused(10, "too-large", Localization.T("appcmd_too_large"))
            Return True
        End If
        Dim doc As JsonDocument = Nothing
        Try
            doc = JsonDocument.Parse(line)
        Catch
            Return False
        End Try
        Using doc
            If doc.RootElement.ValueKind <> JsonValueKind.Object Then Return False
            Dim root = doc.RootElement
            Dim command = GetStrProp(root, "command")
            If Not String.Equals(command, JobHost.InternalProgramJobCommand, StringComparison.Ordinal) Then Return False

            Dim id = GetStrProp(root, "requestId")
            If String.IsNullOrWhiteSpace(id) Then
                refusal = CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed"))
                Return True
            End If
            Dim answer = Function(r As CommandResponse) As CommandResponse
                             r.RequestId = id
                             r.Command = JobHost.InternalProgramJobCommand
                             Return r
                         End Function

            Dim svEl As JsonElement
            Dim sv As Integer
            If Not root.TryGetProperty("schemaVersion", svEl) OrElse svEl.ValueKind <> JsonValueKind.Number OrElse Not svEl.TryGetInt32(sv) Then
                refusal = answer(CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed")))
                Return True
            End If
            If sv > 1 Then
                refusal = answer(CommandResponse.Refused(2, "schema", Localization.T("appcmd_schema")))
                Return True
            End If
            If sv < 1 Then
                refusal = answer(CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed")))
                Return True
            End If

            Dim origin = GetStrProp(root, "origin")
            Dim own = If(recordedDir Is Nothing, JobHost.OwnCommander(callerImage, hostDir), JobHost.OwnCommander(callerImage, hostDir, recordedDir))
            If Not own OrElse Not String.Equals(origin, "owner", StringComparison.Ordinal) Then
                refusal = answer(CommandResponse.Refused(10, "unknown-verb", Localization.T("appcmd_unknown_verb")))
                Return True
            End If

            Dim payloadEl As JsonElement
            If Not root.TryGetProperty("programJob", payloadEl) OrElse payloadEl.ValueKind <> JsonValueKind.Object Then
                refusal = answer(CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed")))
                Return True
            End If

            Dim stepsEl As JsonElement
            If Not payloadEl.TryGetProperty("steps", stepsEl) OrElse stepsEl.ValueKind <> JsonValueKind.Array Then
                refusal = answer(CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed")))
                Return True
            End If
            Dim steps As New List(Of List(Of String))()
            For Each stepEl In stepsEl.EnumerateArray()
                If stepEl.ValueKind <> JsonValueKind.Array Then
                    refusal = answer(CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed")))
                    Return True
                End If
                Dim one As New List(Of String)()
                For Each argEl In stepEl.EnumerateArray()
                    If argEl.ValueKind <> JsonValueKind.String Then
                        refusal = answer(CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed")))
                        Return True
                    End If
                    Dim s = argEl.GetString()
                    If s Is Nothing Then
                        refusal = answer(CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_malformed")))
                        Return True
                    End If
                    If Encoding.UTF8.GetByteCount(s) > MaxArgBytes Then
                        refusal = answer(CommandResponse.Refused(10, "too-large", Localization.T("appcmd_too_large")))
                        Return True
                    End If
                    one.Add(s)
                Next
                steps.Add(one)
            Next

            Dim passJson = True
            Dim pjEl As JsonElement
            If payloadEl.TryGetProperty("passJson", pjEl) AndAlso (pjEl.ValueKind = JsonValueKind.True OrElse pjEl.ValueKind = JsonValueKind.False) Then
                passJson = pjEl.GetBoolean()
            End If
            Dim passResult = True
            Dim prEl As JsonElement
            If payloadEl.TryGetProperty("passResult", prEl) AndAlso (prEl.ValueKind = JsonValueKind.True OrElse prEl.ValueKind = JsonValueKind.False) Then
                passResult = prEl.GetBoolean()
            End If
            Dim passEvents = False
            Dim peEl As JsonElement
            If payloadEl.TryGetProperty("passEvents", peEl) AndAlso (peEl.ValueKind = JsonValueKind.True OrElse peEl.ValueKind = JsonValueKind.False) Then
                passEvents = peEl.GetBoolean()
            End If

            Dim ext As New ExternalProgramJob With {
                .ProgramKey = GetStrProp(payloadEl, "programKey"),
                .ProgramName = GetStrProp(payloadEl, "programName"),
                .Executable = GetStrProp(payloadEl, "executable"),
                .Verb = GetStrProp(payloadEl, "verb"),
                .Destination = GetStrProp(payloadEl, "destination"),
                .Describe = GetStrProp(payloadEl, "describe"),
                .PassJsonFlag = passJson,
                .PassResultFlag = passResult,
                .PassEventsFlag = passEvents,
                .Steps = steps
            }
            Dim place = GetStrProp(payloadEl, "place")
            Dim queue = GetStrProp(payloadEl, "queue")
            Dim opts As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase) From {{"origin", "owner"}}
            If place <> "" Then opts("place") = place
            If queue <> "" Then opts("queue") = queue
            Dim summaryArgs As New List(Of String) From {ext.ProgramKey, ext.Verb}
            If ext.Destination <> "" Then summaryArgs.Add(ext.Destination)
            request = New CommandRequest With {
                .Spec = New CommandSpec With {.Name = JobHost.InternalProgramJobCommand, .Risk = "leaves-machine", .TimeoutMs = 10000},
                .Command = JobHost.InternalProgramJobCommand,
                .Args = summaryArgs,
                .Options = opts,
                .RequestId = id,
                .WorkingDir = GetStrProp(root, "workingDir"),
                .Origin = "owner",
                .ByOwner = True,
                .ExternalJob = ext
            }
            Return True
        End Using
    End Function

    Friend Function RunExternalJob(request As CommandRequest) As CommandResponse
        If request Is Nothing OrElse Not request.ByOwner OrElse request.ExternalJob Is Nothing Then
            Return CommandResponse.Refused(10, "unknown-verb", Localization.T("appcmd_unknown_verb"))
        End If
        Dim jobs = JobHost.Current
        If jobs Is Nothing Then Return CommandResponse.Refused(10, "place-unsupported", Localization.T("appcmd_jobrun_no_host"))
        Dim place As String = Nothing, queueName As String = Nothing
        request.Options.TryGetValue("place", place)
        request.Options.TryGetValue("queue", queueName)
        If String.IsNullOrEmpty(place) Then place = JobHost.PlaceNow
        If (place = JobHost.PlaceQueue AndAlso Not JobHost.ValidQueueName(queueName)) OrElse
           (place <> JobHost.PlaceQueue AndAlso Not String.IsNullOrEmpty(queueName)) Then
            Return CommandResponse.Refused(10, "bad-argument", Localization.T("appcmd_jobrun_bad"))
        End If
        Dim refusal As String = Nothing
        Dim job = jobs.SubmitExternal(request.ExternalJob, place, queueName, "owner", refusal, request.WorkingDir)
        If job Is Nothing Then
            Dim code = If(refusal = "target-missing", 11, If(refusal = "needs-person", 12, 10))
            Dim key = If(refusal = "not-queueable", "appcmd_jobrun_not_queueable", If(refusal = "place-unsupported", "appcmd_jobrun_place", "appcmd_jobrun_bad"))
            Return CommandResponse.Refused(code, If(refusal, "bad-argument"), Localization.T(key))
        End If
        Dim state = If(job.State = JobHost.StateQueued, "queued", "started")
        Dim data As New Dictionary(Of String, Object) From {
            {"runId", job.RunId}, {"eventsPath", job.EventsPath}, {"state", state}, {"place", place}, {"origin", job.Origin}}
        If place = JobHost.PlaceQueue Then data("queue") = job.QueueName
        Dim message = Localization.Format(Localization.T(If(state = "queued", "appcmd_jobrun_queued", "appcmd_jobrun_started")), job.RunId)
        Return New CommandResponse With {.Status = "accepted", .Verdict = "Done", .ExitCode = 0, .Message = message, .Data = data}
    End Function

    Private Function JobsMessage(runs As IList(Of RunInfo)) As String
        If runs.Count = 0 Then Return Localization.T("appcmd_done_jobs_none")
        Dim running = RunSnapshot.RunningCount(runs)
        Return Localization.Format(Localization.T("appcmd_done_jobs"), running, runs.Count - running)
    End Function

    Public Function StopData(asked As Integer, cleared As Integer) As Dictionary(Of String, Object)
        Return New Dictionary(Of String, Object) From {{"stopped", asked}, {"cleared", cleared}}
    End Function

    Public Function StopMessage(asked As Integer, cleared As Integer) As String
        If asked = 0 AndAlso cleared = 0 Then Return Localization.T("appcmd_done_stop_none")
        Return Localization.Format(Localization.T("appcmd_done_stop"), asked, cleared)
    End Function

    Private Function AfterRunsEnd(scope As String, done As Func(Of CommandResponse), timedOut As Func(Of CommandResponse)) As CommandResponse
        Dim pending As New PendingCommand With {
            .Poll = Function() AppHost.Current Is Nothing OrElse AppHost.Current.RunsLeft(scope) = 0,
            .Done = done,
            .TimedOut = timedOut
        }
        Return New CommandResponse With {.Pending = pending}
    End Function

    Private Function CloseProgram() As CommandResponse
        Dim host = AppHost.Current
        If host Is Nothing Then Return CommandResponse.Done(Localization.T("appcmd_done_quit"))
        If ModalOpen() Then Return CommandResponse.Busy(Localization.T("appcmd_busy"))
        host.RequestExit(fromCommand:=True)
        If AppHost.Current Is Nothing Then Return CommandResponse.Done(Localization.T("appcmd_done_quit"))
        Return CommandResponse.Failed(1, "not-closed", Localization.T("appcmd_quit_failed"))
    End Function

    Public Function LogLine(request As CommandRequest, callerPid As Integer, response As CommandResponse) As String
        Dim verb = If(request Is Nothing, "(unread)", request.Command)
        Dim origin = If(request Is Nothing OrElse request.Origin = "", "-", SafeWord(request.Origin))
        Dim args = If(request Is Nothing, "", Program.StartLogLine(request.Args.ToArray()))
        If args.Length > 512 Then args = args.Substring(0, 512) & ".."
        Dim b As New StringBuilder("app command ")
        b.Append(verb).Append(" origin=").Append(origin)
        b.Append(" caller=").Append(callerPid.ToString(Globalization.CultureInfo.InvariantCulture))
        b.Append(" outcome=").Append(response.Status).Append(" exit=").Append(response.ExitCode.ToString(Globalization.CultureInfo.InvariantCulture))
        If Not String.IsNullOrEmpty(response.Reason) AndAlso response.Status <> "done" Then b.Append(" reason=").Append(response.Reason)
        If args <> "" Then b.Append(" args=").Append(args)
        Return b.ToString()
    End Function

End Module
