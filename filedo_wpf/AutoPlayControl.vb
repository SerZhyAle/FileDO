Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports Microsoft.Win32

' Pure .NET 10 port of filedo_win_vb/WindowsAutoPlay.vb.
Public Module AutoPlayControl

    Private Const SettingsPath As String = "Software\Microsoft\Windows\CurrentVersion\Explorer\AutoplayHandlers"
    Public Const SettingsUri As String = "ms-settings:autoplay"

    Friend SettingsPathOverride As String = Nothing

    Public Function Disable(ByRef errorMessage As String) As Boolean
        errorMessage = Nothing
        If PackagingInfo.IsPackaged() Then
            OpenSettings()
            Return False
        End If
        Dim target = If(String.IsNullOrEmpty(SettingsPathOverride), SettingsPath, SettingsPathOverride)
        Try
            Using key = Registry.CurrentUser.CreateSubKey(target)
                If key Is Nothing Then Throw New IOException("AutoPlay registry key could not be opened.")
                key.SetValue("DisableAutoplay", 1, RegistryValueKind.DWord)
                If Not Object.Equals(key.GetValue("DisableAutoplay"), 1) Then
                    Throw New IOException("Windows AutoPlay setting could not be confirmed.")
                End If
            End Using
            Return True
        Catch ex As Exception
            ShellLog.Write("disable Windows AutoPlay", ex)
            errorMessage = Localization.Format(Localization.T("settings_autoplay_failed"), Problems.Cause(ex))
            Return False
        End Try
    End Function

    Public Sub OpenSettings()
        OpenUri(SettingsUri)
    End Sub

    Public Sub OpenUri(uri As String)
        If String.IsNullOrWhiteSpace(uri) Then Return
        Try
            Process.Start(New ProcessStartInfo(uri) With {.UseShellExecute = True})
        Catch ex As Exception
            ShellLog.Write("open uri " & uri, ex)
        End Try
    End Sub

End Module
