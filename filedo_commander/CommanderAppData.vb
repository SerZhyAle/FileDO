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

End Module
