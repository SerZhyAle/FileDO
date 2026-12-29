Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.IO.Compression
Imports System.Linq
Imports System.Text
Imports Sza.DiagnosticsKit

' FILEDO-1788 / FILEDO-1751: the session log's retention, live-log protection and compaction via
' Sza.DiagnosticsKit.DiagnosticSessionLog (DIAGNOSTIC-REPORT rule 4, section 8).
' No window: the checks run over a scratch data folder.
Friend Module SelfTestSessionLog

    Friend Sub RunChecks(check As Action(Of String, Boolean, String))
        Dim savedEnv = Environment.GetEnvironmentVariable(ShellLog.AppDataDirEnvVar)
        Dim scratch = Path.Combine(Path.GetTempPath(), "FileDO-selftest-sessionlog-" & Guid.NewGuid().ToString("N").Substring(0, 8))
        Try
            Directory.CreateDirectory(scratch)
            Environment.SetEnvironmentVariable(ShellLog.AppDataDirEnvVar, scratch)
            CheckRetention(check, scratch)
            CheckCompaction(check, scratch)
        Finally
            ShellLog.ResetForTest()
            Environment.SetEnvironmentVariable(ShellLog.AppDataDirEnvVar, savedEnv)
            Try
                Directory.Delete(scratch, True)
            Catch
            End Try
        End Try
    End Sub

    Private Sub CheckRetention(check As Action(Of String, Boolean, String), dir As String)
        ' Fourteen closed sessions, the oldest of them held the way a running copy holds its own.
        Dim base = DateTime.UtcNow.AddDays(-1)
        For i = 1 To 14
            Dim p = Path.Combine(dir, "filedo_wpf.session-" & (900000 + i).ToString() & ".log")
            File.WriteAllText(p, "old")
            File.SetLastWriteTimeUtc(p, base.AddMinutes(i))
        Next
        Dim livePath = Path.Combine(dir, "filedo_wpf.session-900001.log")
        Using live As New FileStream(livePath, FileMode.Open, FileAccess.ReadWrite, FileShare.ReadWrite)
            File.SetLastWriteTimeUtc(livePath, base)
            ShellLog.ResetForTest()
            ShellLog.Info("retention check")
            Dim left = Directory.GetFiles(dir, "filedo_wpf.session-*.log")
            Dim liveKept = File.Exists(livePath)
            check("session-log:ten-sessions", left.Length = 11 AndAlso liveKept,
                  "left=" & left.Length.ToString() & " (ten and the live one)")
            check("session-log:live-survives", liveKept, "")
        End Using
    End Sub

    Private Sub CheckCompaction(check As Action(Of String, Boolean, String), dir As String)
        Dim limits As New LogLimits With {.MaxFileBytes = 4096, .HeadBytes = 1024, .TailBytes = 2048}
        Dim logPath As String
        Using log As New DiagnosticSessionLog(dir, "compact-test", FileDoDiagnostics.Redactor, limits, DiagnosticSessionLog.DefaultMaxSessionFiles)
            logPath = log.CurrentLogPath
            log.WriteInfo("first record")
            log.WriteInfo("password=hunter2 at C:\Users\someone\x")
            For i = 1 To 120
                log.WriteInfo("filler record " & i.ToString("D4"))
            Next
            log.WriteInfo("last record")
        End Using

        Dim text = File.ReadAllText(logPath)
        Dim size = New FileInfo(logPath).Length
        Dim markerOk = text.Contains(DiagnosticMarkers.Compacted & " | dropped_middle_bytes=") AndAlso
                       text.Contains(" | kept_head_bytes=") AndAlso text.Contains(" | kept_tail_bytes=")
        check("session-log:compacted",
              markerOk AndAlso size <= 4096 AndAlso text.Contains("first record") AndAlso text.Contains("last record"),
              "bytes=" & size.ToString())

        ' What the Send logs archive makes of it: the tail's records stay readable, the secret does not.
        Dim package = LogReport.ArchivePackageForTest({logPath}, dir)
        Dim logEntry = package.Entries.FirstOrDefault(Function(e) e.InZip AndAlso e.Name.StartsWith("logs/", StringComparison.Ordinal))
        Dim exported = ""
        If logEntry IsNot Nothing Then
            Using fs As New FileStream(package.ArchivePath, FileMode.Open, FileAccess.Read)
                Using zip As New ZipArchive(fs, ZipArchiveMode.Read)
                    Using reader As New StreamReader(zip.GetEntry(logEntry.Name).Open(), Encoding.UTF8)
                        exported = reader.ReadToEnd()
                    End Using
                End Using
            End Using
        End If
        check("session-log:export-keeps-tail",
              exported.Contains("first record") AndAlso exported.Contains("last record") AndAlso
              Not exported.Contains("hunter2") AndAlso Not exported.Contains("someone") AndAlso
              Not text.Contains("hunter2"), "")
    End Sub

End Module
