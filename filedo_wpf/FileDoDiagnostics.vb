Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.RegularExpressions
Imports Sza.DiagnosticsKit

' Shared configuration of Sza.DiagnosticsKit for filedo_win.exe (DIAGNOSTIC-REPORT 0.17).
' Keeps FileDO's strict whole-line removal of credential, URL, CLI-password and absolute-path lines
' via RedactionOptions rather than carrying a second redactor beside the library.
Friend Module FileDoDiagnostics

    Friend Const SessionLogPrefix As String = "filedo_wpf.session"

    Private ReadOnly StrictRiskPattern As New Regex(
        "(?i)(?:\b[\w-]*(?:password|passwd|passphrase|token|auth|credential|secret|salt)[\w-]*\b|\b(?:pass|pwd|pin|api[_-]?key|private[_ -]?key|x-amz-[\w-]+|wmsAuthSign|hdnts|hdnea|policy|key-pair-id)\b|(?:^|[\s""'])[pP]:|\b[a-z][a-z0-9+.-]*://|-----BEGIN)",
        RegexOptions.CultureInvariant, TimeSpan.FromMilliseconds(100))

    Private ReadOnly StrictPathPattern As New Regex(
        "(?i)(?:[a-z]:[\\/]|\\\\|/data/user/|/home/|/Users/)",
        RegexOptions.CultureInvariant, TimeSpan.FromMilliseconds(100))

    Friend ReadOnly Redactor As DiagnosticRedactor = BuildRedactor()

    Private ReadOnly CrashGate As New Object()
    Private _crashLog As CrashLog = Nothing
    Private _crashLogDir As String = ""

    Private Function BuildRedactor() As DiagnosticRedactor
        Dim opts As New RedactionOptions() With {
            .DropWholeLine = True,
            .LineTimeout = TimeSpan.FromMilliseconds(500)
        }
        opts.AddLineRule(AddressOf StrictLineRule)
        Return New DiagnosticRedactor(opts)
    End Function

    Private Function StrictLineRule(line As String) As String
        If line.Length > 65536 Then Throw New TimeoutException("Line exceeded redaction length bound.")
        If StrictRiskPattern.IsMatch(line) OrElse StrictPathPattern.IsMatch(line) Then
            Return DiagnosticRedactor.RedactedToken
        End If
        Return line
    End Function

    Friend Function CrashLog() As CrashLog
        Dim dir = ShellLog.GetAppDataDir()
        SyncLock CrashGate
            If _crashLog Is Nothing OrElse Not String.Equals(_crashLogDir, dir, StringComparison.OrdinalIgnoreCase) Then
                _crashLogDir = dir
                _crashLog = New CrashLog(dir, Redactor)
            End If
            Return _crashLog
        End SyncLock
    End Function

    Friend Function CurrentCrashLogPath() As String
        Return Path.Combine(ShellLog.ResolveAppDataDir(), Sza.DiagnosticsKit.CrashLog.FileName)
    End Function

    Friend Function InstallCrashCapture() As IDisposable
        Try
            Return CrashCapture.Install(CrashLog())
        Catch
            Return Nothing
        End Try
    End Function

End Module
