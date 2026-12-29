Option Strict On
Option Explicit On
Option Infer On

Imports System.ComponentModel
Imports System.Diagnostics
Imports System.IO
Imports System.Security.Principal
Imports System.Text
Imports System.Text.Json
Imports Microsoft.Win32
Imports Sza.UiKit.Model

' Microsoft Defender exclusion helpers for the main FileDO window Settings page (FILEDO-1872,
' APP-COMMANDS section 22): mirrors filedo_commander/CommanderAntivirus.vb (FILEDO-1871).
' Queries `filedo antivirus status --json` for the current state and exact CLI-chosen targets,
' formats the confirmation text, and runs `filedo antivirus add --yes --json` or
' `filedo antivirus remove --json` (directly when already elevated, or via ShellExecute "runas"
' when running as a standard user). Target selection stays strictly in the CLI.

Friend NotInheritable Class AntivirusExecOutput
    Public Property ExitCode As Integer
    Public Property StdoutText As String = ""
    Public Property Cancelled As Boolean
    Public Property LaunchFailed As Boolean
    Public Property TimedOut As Boolean
End Class

Friend NotInheritable Class AntivirusStatus
    Public Property Available As Boolean
    Public Property DefenderInactive As Boolean
    Public Property State As String = ""
    Public Property Paths As IReadOnlyList(Of String) = Array.Empty(Of String)()
    Public Property Processes As IReadOnlyList(Of String) = Array.Empty(Of String)()
    Public Property ErrorKind As String = ""

    Public ReadOnly Property HasTargets As Boolean
        Get
            Return (Paths IsNot Nothing AndAlso Paths.Count > 0) OrElse (Processes IsNot Nothing AndAlso Processes.Count > 0)
        End Get
    End Property
End Class

Friend Enum AntivirusActionOutcome
    Done = 0
    Cancelled = 1
    DefenderInactive = 2
    NeedsAdmin = 3
    NotVerified = 4
    NoCli = 5
    Failed = 6
End Enum

Friend NotInheritable Class AntivirusActionResult
    Public Property Outcome As AntivirusActionOutcome
    Public Property State As String = ""
    Public Property Paths As IReadOnlyList(Of String) = Array.Empty(Of String)()
    Public Property Processes As IReadOnlyList(Of String) = Array.Empty(Of String)()
End Class

Friend NotInheritable Class WindowAntivirus

    Public Const StateExcluded As String = "excluded"
    Public Const StatePartial As String = "partial"
    Public Const StateNotExcluded As String = "not-excluded"
    Public Const StateUnknown As String = "unknown"

    Public Const ExclusionsUri As String = "windowsdefender://threatsettings"

    Private Const StatusTimeoutMs As Integer = 15000
    Private Const ActionTimeoutMs As Integer = 120000
    Private Const ErrorCancelled As Integer = 1223
    Private Const CaptureFolder As String = "C:\Program Files\FileDO"

    ' Test seams: the self-test swaps these so it never touches Defender or raises UAC.
    Friend Shared Property StatusRunnerForTest As Func(Of String, String(), AntivirusExecOutput)
    Friend Shared Property ActionRunnerForTest As Func(Of String, String(), Boolean, AntivirusExecOutput)
    Friend Shared Property IsElevatedOverride As Func(Of Boolean)
    Friend Shared Property FindCliOverride As Func(Of String)

    Public Shared Function IsElevatedNow() As Boolean
        If IsElevatedOverride IsNot Nothing Then Return IsElevatedOverride.Invoke()
        Try
            Using id = WindowsIdentity.GetCurrent()
                Return New WindowsPrincipal(id).IsInRole(WindowsBuiltInRole.Administrator)
            End Using
        Catch
            Return False
        End Try
    End Function

    Public Shared Function ResolveCli() As String
        If FindCliOverride IsNot Nothing Then Return FindCliOverride.Invoke()
        Return FindTrustedCli()
    End Function

    ' Locates filedo.exe from this installation first (including the Store package folder) or the
    ' machine-registered install folder, avoiding untrusted cwd or PATH overrides when elevating.
    Public Shared Function FindTrustedCli() As String
        Dim here = AppContext.BaseDirectory
        Dim candidates As New List(Of String) From {Path.Combine(here, "filedo.exe")}
        Dim installed = InstalledFileDoFolder()
        If Not String.IsNullOrEmpty(installed) Then candidates.Add(Path.Combine(installed, "filedo.exe"))
        candidates.Add(Path.GetFullPath(Path.Combine(here, "..", "bin", "filedo.exe")))
        candidates.Add(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles), "FileDO", "filedo.exe"))
        For Each candidate In candidates
            Try
                If Not String.IsNullOrEmpty(candidate) AndAlso File.Exists(candidate) Then Return candidate
            Catch
            End Try
        Next
        Return Nothing
    End Function

    Private Shared Function InstalledFileDoFolder() As String
        Try
            Using machine = RegistryKey.OpenBaseKey(RegistryHive.LocalMachine, RegistryView.Registry64),
                  key = machine.OpenSubKey("Software\FileDO")
                Dim value = TryCast(key?.GetValue("InstallPath"), String)
                Return If(String.IsNullOrWhiteSpace(value), Nothing, value.Trim())
            End Using
        Catch
            Return Nothing
        End Try
    End Function

    Public Shared Function StatusArguments() As String()
        Return {"antivirus", "status", "--json"}
    End Function

    ' FILEDO-1870: --yes is required for add and refused for remove.
    Public Shared Function ActionArguments(add As Boolean) As String()
        If add Then Return {"antivirus", "add", "--yes", "--json"}
        Return {"antivirus", "remove", "--json"}
    End Function

    Public Shared Function IsKnownState(state As String) As Boolean
        Select Case state
            Case StateExcluded, StatePartial, StateNotExcluded, StateUnknown
                Return True
            Case Else
                Return False
        End Select
    End Function

    Public Shared Function IsCaptureMode() As Boolean
        Return HistoryPageSpec.DemoRowsForCapture IsNot Nothing
    End Function

    Public Shared Function QueryStatus() As AntivirusStatus
        If IsCaptureMode() AndAlso StatusRunnerForTest Is Nothing Then
            Return New AntivirusStatus With {
                .Available = True,
                .State = StateNotExcluded,
                .Paths = {CaptureFolder},
                .Processes = {"filedo.exe", "filedo_win.exe", "filedo_commander.exe"}.Select(Function(n) Path.Combine(CaptureFolder, n)).ToArray()
            }
        End If
        Dim exe = ResolveCli()
        If String.IsNullOrEmpty(exe) Then Return New AntivirusStatus With {.Available = False, .ErrorKind = "noCli"}
        Dim args = StatusArguments()
        Dim exec = If(StatusRunnerForTest IsNot Nothing, StatusRunnerForTest.Invoke(exe, args), RunDirect(exe, args, StatusTimeoutMs))
        If exec Is Nothing OrElse exec.LaunchFailed OrElse exec.TimedOut Then
            Return New AntivirusStatus With {.Available = False, .ErrorKind = "failed"}
        End If
        Return ParseStatusOutput(exec.ExitCode, exec.StdoutText)
    End Function

    Public Shared Function ParseStatusOutput(exitCode As Integer, stdoutText As String) As AntivirusStatus
        Dim respStatus As String = ""
        Dim reason As String = ""
        Dim state As String = ""
        Dim paths As IReadOnlyList(Of String) = Array.Empty(Of String)()
        Dim processes As IReadOnlyList(Of String) = Array.Empty(Of String)()
        Dim parsed = TryParseResponse(stdoutText, respStatus, reason, state, paths, processes)
        If exitCode = 11 OrElse String.Equals(reason, "target-missing", StringComparison.OrdinalIgnoreCase) Then
            Return New AntivirusStatus With {
                .Available = True,
                .DefenderInactive = True,
                .State = StateUnknown,
                .ErrorKind = "inactive",
                .Paths = paths,
                .Processes = processes
            }
        End If
        If parsed AndAlso exitCode = 0 AndAlso String.Equals(respStatus, "done", StringComparison.OrdinalIgnoreCase) AndAlso IsKnownState(state) Then
            Return New AntivirusStatus With {
                .Available = True,
                .State = state,
                .Paths = paths,
                .Processes = processes
            }
        End If
        Return New AntivirusStatus With {
            .Available = False,
            .ErrorKind = "failed",
            .Paths = paths,
            .Processes = processes
        }
    End Function

    Public Shared Function RunAction(add As Boolean, preview As AntivirusStatus) As AntivirusActionResult
        Dim exe = ResolveCli()
        If String.IsNullOrEmpty(exe) Then Return New AntivirusActionResult With {.Outcome = AntivirusActionOutcome.NoCli}
        Dim args = ActionArguments(add)
        Dim elevate = Not IsElevatedNow()
        Dim exec As AntivirusExecOutput
        If ActionRunnerForTest IsNot Nothing Then
            exec = ActionRunnerForTest.Invoke(exe, args, elevate)
        ElseIf elevate Then
            exec = RunElevated(exe, args, ActionTimeoutMs)
        Else
            exec = RunDirect(exe, args, ActionTimeoutMs)
        End If
        Return InterpretActionOutput(add, exec, preview)
    End Function

    Public Shared Function InterpretActionOutput(add As Boolean, exec As AntivirusExecOutput, preview As AntivirusStatus) As AntivirusActionResult
        Dim fallbackPaths = If(preview?.Paths, Array.Empty(Of String)())
        Dim fallbackProcesses = If(preview?.Processes, Array.Empty(Of String)())
        Dim fallbackState = If(preview?.State, "")
        If exec Is Nothing Then
            Return New AntivirusActionResult With {.Outcome = AntivirusActionOutcome.Failed, .State = fallbackState, .Paths = fallbackPaths, .Processes = fallbackProcesses}
        End If
        If exec.Cancelled Then
            Return New AntivirusActionResult With {.Outcome = AntivirusActionOutcome.Cancelled, .State = fallbackState, .Paths = fallbackPaths, .Processes = fallbackProcesses}
        End If
        If exec.LaunchFailed OrElse exec.TimedOut Then
            Return New AntivirusActionResult With {.Outcome = AntivirusActionOutcome.Failed, .State = fallbackState, .Paths = fallbackPaths, .Processes = fallbackProcesses}
        End If
        Dim respStatus As String = ""
        Dim reason As String = ""
        Dim parsedState As String = ""
        Dim parsedPaths As IReadOnlyList(Of String) = Array.Empty(Of String)()
        Dim parsedProcesses As IReadOnlyList(Of String) = Array.Empty(Of String)()
        TryParseResponse(exec.StdoutText, respStatus, reason, parsedState, parsedPaths, parsedProcesses)
        Dim paths = If(parsedPaths.Count > 0, parsedPaths, fallbackPaths)
        Dim processes = If(parsedProcesses.Count > 0, parsedProcesses, fallbackProcesses)
        Select Case exec.ExitCode
            Case 0
                ' filedo antivirus add/remove exits 0 only after reading back Defender's exclusion list.
                Dim verifiedState = If(IsKnownState(parsedState), parsedState, If(add, StateExcluded, StateNotExcluded))
                Return New AntivirusActionResult With {
                    .Outcome = AntivirusActionOutcome.Done,
                    .State = verifiedState,
                    .Paths = paths,
                    .Processes = processes
                }
            Case 11
                Return New AntivirusActionResult With {
                    .Outcome = AntivirusActionOutcome.DefenderInactive,
                    .State = StateUnknown,
                    .Paths = paths,
                    .Processes = processes
                }
            Case 12
                Return New AntivirusActionResult With {
                    .Outcome = AntivirusActionOutcome.NeedsAdmin,
                    .State = If(IsKnownState(parsedState), parsedState, fallbackState),
                    .Paths = paths,
                    .Processes = processes
                }
            Case 1
                Return New AntivirusActionResult With {
                    .Outcome = AntivirusActionOutcome.NotVerified,
                    .State = If(IsKnownState(parsedState), parsedState, fallbackState),
                    .Paths = paths,
                    .Processes = processes
                }
            Case Else
                Return New AntivirusActionResult With {
                    .Outcome = AntivirusActionOutcome.Failed,
                    .State = If(IsKnownState(parsedState), parsedState, fallbackState),
                    .Paths = paths,
                    .Processes = processes
                }
        End Select
    End Function

    Public Shared Function BuildConfirmText(add As Boolean, status As AntivirusStatus, storeBuild As Boolean, elevated As Boolean) As String
        Dim sb As New StringBuilder()
        sb.Append(Localization.T(If(add, "settings_defender_confirm_add", "settings_defender_confirm_remove")))
        If add AndAlso storeBuild Then
            sb.AppendLine().AppendLine().Append(Localization.T("settings_defender_store_note"))
        End If
        If Not add Then
            sb.AppendLine().AppendLine().Append(Localization.T("settings_defender_confirm_remove_stale"))
        End If
        If status IsNot Nothing AndAlso status.Paths IsNot Nothing AndAlso status.Paths.Count > 0 Then
            sb.AppendLine().AppendLine().Append(Localization.T("settings_defender_paths_label"))
            For Each p In status.Paths
                sb.AppendLine().Append("  ").Append(p)
            Next
        End If
        If status IsNot Nothing AndAlso status.Processes IsNot Nothing AndAlso status.Processes.Count > 0 Then
            sb.AppendLine().AppendLine().Append(Localization.T("settings_defender_processes_label"))
            For Each p In status.Processes
                sb.AppendLine().Append("  ").Append(p)
            Next
        End If
        If Not elevated Then
            sb.AppendLine().AppendLine().Append(Localization.T("settings_defender_will_elevate"))
        End If
        Return sb.ToString()
    End Function

    Public Shared Function StateText(status As AntivirusStatus, loading As Boolean) As String
        If loading Then Return Localization.T("settings_defender_state_checking")
        If status Is Nothing Then Return Localization.T("settings_defender_state_failed")
        If status.DefenderInactive Then Return Localization.T("settings_defender_state_inactive")
        If Not status.Available Then
            Return Localization.T(If(status.ErrorKind = "noCli", "settings_defender_state_no_cli", "settings_defender_state_failed"))
        End If
        Select Case status.State
            Case StateExcluded : Return Localization.T("settings_defender_state_excluded")
            Case StatePartial : Return Localization.T("settings_defender_state_partial")
            Case StateNotExcluded : Return Localization.T("settings_defender_state_not_excluded")
            Case StateUnknown : Return Localization.T("settings_defender_state_unknown")
            Case Else : Return Localization.T("settings_defender_state_failed")
        End Select
    End Function

    Public Shared Function StateTone(status As AntivirusStatus, loading As Boolean) As Tone
        If loading OrElse status Is Nothing Then Return Tone.Neutral
        If status.DefenderInactive OrElse Not status.Available Then Return Tone.Warning
        Select Case status.State
            Case StateExcluded : Return Tone.Ok
            Case StatePartial : Return Tone.Warning
            Case StateUnknown : Return Tone.Info
            Case Else : Return Tone.Neutral
        End Select
    End Function

    Public Shared Function ResultNotice(add As Boolean, res As AntivirusActionResult, ByRef tone As Tone) As String
        If res Is Nothing Then
            tone = Tone.Warning
            Return Localization.T("settings_defender_err_failed")
        End If
        Select Case res.Outcome
            Case AntivirusActionOutcome.Done
                tone = Tone.Ok
                Return Localization.T(If(add, "settings_defender_done_add", "settings_defender_done_remove"))
            Case AntivirusActionOutcome.Cancelled
                tone = Tone.Neutral
                Return Localization.T("settings_defender_cancelled")
            Case AntivirusActionOutcome.DefenderInactive
                tone = Tone.Warning
                Return Localization.T("settings_defender_err_inactive")
            Case AntivirusActionOutcome.NeedsAdmin
                tone = Tone.Warning
                Return Localization.T("settings_defender_err_admin")
            Case AntivirusActionOutcome.NotVerified
                tone = Tone.Warning
                Return Localization.T("settings_defender_err_not_verified")
            Case AntivirusActionOutcome.NoCli
                tone = Tone.Warning
                Return Localization.T("settings_defender_err_no_cli")
            Case Else
                tone = Tone.Warning
                Return Localization.T("settings_defender_err_failed")
        End Select
    End Function

    Private Shared Function TryParseResponse(stdoutText As String, ByRef respStatus As String, ByRef reason As String,
                                             ByRef state As String, ByRef paths As IReadOnlyList(Of String),
                                             ByRef processes As IReadOnlyList(Of String)) As Boolean
        respStatus = ""
        reason = ""
        state = ""
        paths = Array.Empty(Of String)()
        processes = Array.Empty(Of String)()
        If String.IsNullOrWhiteSpace(stdoutText) Then Return False
        Dim jsonLine = stdoutText.Split({vbCrLf, vbLf}, StringSplitOptions.RemoveEmptyEntries).
            Select(Function(l) l.Trim()).FirstOrDefault(Function(l) l.StartsWith("{"c))
        If String.IsNullOrEmpty(jsonLine) Then Return False
        Try
            Using doc = JsonDocument.Parse(jsonLine)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object Then Return False
                respStatus = ReadString(root, "status")
                reason = ReadString(root, "reason")
                Dim dataEl As JsonElement
                If root.TryGetProperty("data", dataEl) AndAlso dataEl.ValueKind = JsonValueKind.Object Then
                    state = ReadString(dataEl, "state")
                    paths = ReadStringList(dataEl, "paths")
                    processes = ReadStringList(dataEl, "processes")
                End If
                Return True
            End Using
        Catch
            Return False
        End Try
    End Function

    Private Shared Function ReadString(obj As JsonElement, name As String) As String
        Dim el As JsonElement
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.String Then
            Return If(el.GetString(), "")
        End If
        Return ""
    End Function

    Private Shared Function ReadStringList(obj As JsonElement, name As String) As IReadOnlyList(Of String)
        Dim el As JsonElement
        If Not obj.TryGetProperty(name, el) OrElse el.ValueKind <> JsonValueKind.Array Then Return Array.Empty(Of String)()
        Dim list As New List(Of String)()
        For Each item In el.EnumerateArray()
            If item.ValueKind = JsonValueKind.String Then
                Dim s = item.GetString()
                If Not String.IsNullOrWhiteSpace(s) Then list.Add(s)
            End If
        Next
        Return list.ToArray()
    End Function

    Private Shared Function RunDirect(exe As String, args As String(), timeoutMs As Integer) As AntivirusExecOutput
        Try
            Dim psi As New ProcessStartInfo(exe) With {
                .UseShellExecute = False,
                .CreateNoWindow = True,
                .RedirectStandardOutput = True,
                .RedirectStandardError = True,
                .StandardOutputEncoding = New UTF8Encoding(False),
                .StandardErrorEncoding = New UTF8Encoding(False),
                .Arguments = ArgQuoting.JoinArgs(args),
                .WorkingDirectory = Path.GetDirectoryName(exe)
            }
            Using proc = Process.Start(psi)
                If proc Is Nothing Then Return New AntivirusExecOutput With {.LaunchFailed = True}
                Dim outTask = proc.StandardOutput.ReadToEndAsync()
                Dim errTask = proc.StandardError.ReadToEndAsync()
                If Not proc.WaitForExit(timeoutMs) Then
                    Try
                        proc.Kill(True)
                    Catch
                    End Try
                    Return New AntivirusExecOutput With {.TimedOut = True}
                End If
                Dim stdoutText = ""
                Try
                    If outTask.Wait(2000) Then stdoutText = outTask.Result
                    errTask.Wait(500)
                Catch
                End Try
                Return New AntivirusExecOutput With {.ExitCode = proc.ExitCode, .StdoutText = stdoutText}
            End Using
        Catch
            Return New AntivirusExecOutput With {.LaunchFailed = True}
        End Try
    End Function

    Private Shared Function RunElevated(exe As String, args As String(), timeoutMs As Integer) As AntivirusExecOutput
        Try
            Dim psi As New ProcessStartInfo(exe) With {
                .UseShellExecute = True,
                .Verb = "runas",
                .WindowStyle = ProcessWindowStyle.Hidden,
                .Arguments = ArgQuoting.JoinArgs(args),
                .WorkingDirectory = Path.GetDirectoryName(exe)
            }
            Using proc = Process.Start(psi)
                If proc Is Nothing Then Return New AntivirusExecOutput With {.LaunchFailed = True}
                If Not proc.WaitForExit(timeoutMs) Then Return New AntivirusExecOutput With {.TimedOut = True}
                Return New AntivirusExecOutput With {.ExitCode = proc.ExitCode}
            End Using
        Catch ex As Win32Exception When ex.NativeErrorCode = ErrorCancelled
            Return New AntivirusExecOutput With {.Cancelled = True}
        Catch
            Return New AntivirusExecOutput With {.LaunchFailed = True}
        End Try
    End Function

End Class
