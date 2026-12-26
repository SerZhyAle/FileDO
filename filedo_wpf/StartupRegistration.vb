Option Strict On
Option Explicit On
Option Infer On

Imports Microsoft.Win32

' Pure .NET 10 port of filedo_win_vb/StartupLaunch.vb (identical HKCU Run path, value name, and switch format).
Public Module StartupRegistration

    Public Const RunPath As String = "Software\Microsoft\Windows\CurrentVersion\Run"
    Public Const ValueName As String = "FileDO"
    Public ReadOnly Choices As String() = {"off", "shell", "manager", "tray"}

    Friend RunPathOverride As String = Nothing

    Public Function Normalize(choice As String) As String
        If choice IsNot Nothing AndAlso Choices.Contains(choice) Then Return choice
        Return "off"
    End Function

    Public Function Command(executable As String, choice As String) As String
        Select Case Normalize(choice)
            Case "shell" : Return """" & executable & """ --startup"
            Case "manager" : Return """" & executable & """ --startup --disks"
            Case "tray" : Return """" & executable & """ --startup --tray"
            Case Else : Return Nothing
        End Select
    End Function

    Public Function SetChoice(choice As String, ByRef errorMessage As String) As Boolean
        errorMessage = Nothing
        If PackagingInfo.IsPackaged() Then
            errorMessage = Localization.T("settings_startup_packaged")
            Return False
        End If
        Dim targetPath = If(String.IsNullOrEmpty(RunPathOverride), RunPath, RunPathOverride)
        Dim exePath = If(Environment.ProcessPath, "")
        Try
            Using key = Registry.CurrentUser.CreateSubKey(targetPath)
                If key Is Nothing Then Throw New IO.IOException("Could not open startup registry key.")
                Dim data = Command(exePath, choice)
                If data Is Nothing Then
                    key.DeleteValue(ValueName, False)
                Else
                    key.SetValue(ValueName, data, RegistryValueKind.String)
                End If
            End Using
            ShellSettings.SetAutostart(choice)
            ' The person's own choice now: "Continue waiting jobs after I log in" no longer owns the entry (FILEDO-0423).
            SharedPrefs.WriteValue(SharedPrefs.AutostartByJobsValueName, 0)
            Return True
        Catch ex As Exception
            ShellLog.Write("change application startup", ex)
            errorMessage = Localization.Format(Localization.T("settings_startup_failed"), Problems.Cause(ex))
            Return False
        End Try
    End Function

    Public Function HiddenStart(args As String()) As Boolean
        Return args IsNot Nothing AndAlso
               args.Any(Function(a) String.Equals(a, "--startup", StringComparison.OrdinalIgnoreCase)) AndAlso
               args.Any(Function(a) String.Equals(a, "--tray", StringComparison.OrdinalIgnoreCase))
    End Function

End Module
