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
            Dim problem = ParseArgs(spec, args, options)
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

    Public Function Gate(spec As CommandSpec, Optional legacy As Boolean = False) As CommandResponse
        If spec Is Nothing OrElse spec.IsForwardNever OrElse String.Equals(spec.Risk, "safe", StringComparison.Ordinal) Then Return Nothing
        If legacy AndAlso spec.HasLegacyAlias() Then Return Nothing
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
            Case "job list"
                Dim runs = host.Runs()
                Return CommandResponse.Done(JobsMessage(runs), New Dictionary(Of String, Object) From {{"jobs", RunSnapshot.ToData(runs)}})
            Case "job stop"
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
