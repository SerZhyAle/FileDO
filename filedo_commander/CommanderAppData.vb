Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' Shared per-user local app-data root resolution for FileDO Commander (FILEDO-1521).
' Honors FILEDO_APP_DATA_DIR when non-empty (trimmed and normalized via Path.GetFullPath),
' falling back to %LOCALAPPDATA%\FileDO when unset or blank. Zero WPF dependencies so
' standalone vbc checks (tests/check-commander-activity-log.ps1, tests/check-commander-statistics.ps1)
' compile this file alongside ActivityLog.vb and UsageStatistics.vb.
Friend Module CommanderAppData

    Public Const EnvVar As String = "FILEDO_APP_DATA_DIR"

    ' Normalized FILEDO_APP_DATA_DIR when non-empty, else Nothing.
    Public Function OverrideDir() As String
        Dim envDir = Environment.GetEnvironmentVariable(EnvVar)
        If String.IsNullOrWhiteSpace(envDir) Then Return Nothing
        Dim trimmed = envDir.Trim()
        Try
            Return Path.GetFullPath(trimmed)
        Catch
            Return trimmed
        End Try
    End Function

    ' Normalized FILEDO_APP_DATA_DIR when set, else %LOCALAPPDATA%\FileDO.
    Public Function AppDataDir() As String
        Dim chosen = OverrideDir()
        If chosen IsNot Nothing Then Return chosen
        Return Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "FileDO")
    End Function

    ' Commander's per-user root: <AppDataDir>\Commander.
    Public Function CommanderRoot() As String
        Return Path.Combine(AppDataDir(), "Commander")
    End Function

    ' Reveal root when FILEDO_FDSEC_REVEAL_ROOT is unset: <AppDataDir>\reveal.
    Public Function DefaultRevealRoot() As String
        Return Path.Combine(AppDataDir(), "reveal")
    End Function

    ' Test hook invoked by LogSaveFailure so checks can observe absorbed save failures directly.
    Friend SaveFailureSink As Action(Of String, String, Exception)

    ' Records a persistence failure so no failed save is ever swallowed silently.
    ' Zero WPF dependencies so standalone vbc checks continue to compile this file.
    Friend Sub LogSaveFailure(storeName As String, targetPath As String, ex As Exception)
        Dim exType = If(ex Is Nothing, "Exception", ex.GetType().Name)
        Dim exMsg = If(ex Is Nothing, "", ex.Message)
        Dim line = DateTime.Now.ToString("yyyy-MM-dd HH:mm:ss", Globalization.CultureInfo.InvariantCulture) &
                   " [save-failed] " & If(storeName, "") & " " & If(targetPath, "") & ": " & exType & " - " & exMsg
        Try
            Diagnostics.Trace.TraceWarning(line)
        Catch
        End Try
        Dim sink = SaveFailureSink
        If sink IsNot Nothing Then
            Try
                sink(storeName, targetPath, ex)
            Catch
            End Try
        End If
        ' Un-isolated temp runs (no FILEDO_APP_DATA_DIR override) must not pollute the owner's %LOCALAPPDATA%.
        If OverrideDir() Is Nothing AndAlso Not String.IsNullOrEmpty(targetPath) Then
            Try
                Dim full = Path.GetFullPath(targetPath)
                If full.StartsWith(Path.GetFullPath(Path.GetTempPath()), StringComparison.OrdinalIgnoreCase) Then Return
            Catch
            End Try
        End If
        Try
            Dim logFile = Path.Combine(CommanderRoot(), "filedo_commander_errors.log")
            Dim logDir = Path.GetDirectoryName(logFile)
            If Not String.IsNullOrEmpty(logDir) Then Directory.CreateDirectory(logDir)
            File.AppendAllText(logFile, line & Environment.NewLine, New Text.UTF8Encoding(False))
        Catch
        End Try
    End Sub

End Module
