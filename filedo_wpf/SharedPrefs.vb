Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports Microsoft.Win32

' FileDO's preference storage core, shared as linked source by filedo_win (filedo_wpf) and
' filedo_commander (FILEDO-0399). It depends on nothing else in either program, so both compile it.
' The language and the light/dark choice are kept once, here, so the two windows follow one value.
Public Module SharedPrefs

    Public Const DefaultKeyPath As String = "Software\FileDO"
    Public Const LanguageValueName As String = "GuiLang"
    Public Const ThemeValueName As String = "ShellTheme"

    ' The shipped UI languages, in menu order (portfolio set, FileDO's five).
    Public ReadOnly Languages As String() = {"en", "ru", "uk", "de", "fr"}

    Friend KeyPathOverride As String = Nothing
    Friend ValuesForTest As Dictionary(Of String, Object) = Nothing
    Friend LanguageOverride As String = Nothing

    ' The end of a background or queued job of the tray's job host: a notice (on unless turned off, FileDO's own
    ' switch) and a sound (off until turned on). Commander's page When Commander closes writes the same values
    ' (FILEDO-0422), so both programs follow one setting.
    Public Const FinishNoticeValueName As String = "ShellFinishNotification"
    Public Const FinishSoundValueName As String = "ShellFinishSound"

    Public Function FinishNotice() As Boolean
        Dim v = ReadValue(FinishNoticeValueName)
        Return Not TypeOf v Is Integer OrElse CInt(v) <> 0
    End Function

    Public Function SetFinishNotice(value As Boolean) As Boolean
        Return WriteValue(FinishNoticeValueName, If(value, 1, 0))
    End Function

    Public Function FinishSound() As Boolean
        Dim v = ReadValue(FinishSoundValueName)
        Return TypeOf v Is Integer AndAlso CInt(v) <> 0
    End Function

    Public Function SetFinishSound(value As Boolean) As Boolean
        Return WriteValue(FinishSoundValueName, If(value, 1, 0))
    End Function

    ' Continue waiting jobs after I log in (FILEDO-0423): off until turned on, read by the tray's job host when it
    ' starts. The desktop build needs FileDO after logon: when FileDO has no startup entry of its own, turning it on
    ' writes the tray one (--startup --tray, the entry of FileDO's Settings > Start with Windows) and marks it as the
    ' jobs' own; turning it off takes only that marked entry away. The Store build writes no Run entry (a package
    ' cannot); its startup task FileDOShellStartup is switched in Windows Settings > Apps > Startup.
    Public Const ContinueAfterLogonValueName As String = "ShellContinueAfterLogon"
    Public Const AutostartValueName As String = "ShellAutostart"
    Public Const AutostartByJobsValueName As String = "ShellAutostartByJobs"
    Public Const RunKeyPath As String = "Software\Microsoft\Windows\CurrentVersion\Run"
    Public Const RunValueName As String = "FileDO"
    ' The name the Run entry has among ValuesForTest, so a self-test never touches the person's startup entries.
    Public Const RunValueForTest As String = "Run\FileDO"

    Public Function ContinueAfterLogon() As Boolean
        Dim v = ReadValue(ContinueAfterLogonValueName)
        Return TypeOf v Is Integer AndAlso CInt(v) <> 0
    End Function

    ' Stores the choice and, on the desktop build, the tray's startup entry; False when the registry refused either.
    Public Function SetContinueAfterLogon(value As Boolean, trayProgram As String, packaged As Boolean) As Boolean
        If packaged Then Return WriteValue(ContinueAfterLogonValueName, If(value, 1, 0))
        Try
            Dim present = ReadRunEntry() IsNot Nothing
            Dim marked = ReadValue(AutostartByJobsValueName)
            Dim ours = TypeOf marked Is Integer AndAlso CInt(marked) <> 0
            ' On without a way to start the tray program after logon would promise what cannot happen.
            If value AndAlso Not present AndAlso String.IsNullOrEmpty(trayProgram) Then Return False
            If Not WriteValue(ContinueAfterLogonValueName, If(value, 1, 0)) Then Return False
            If value AndAlso Not present Then
                WriteRunEntry("""" & trayProgram & """ --startup --tray")
                WriteValue(AutostartValueName, "tray")
                WriteValue(AutostartByJobsValueName, 1)
            ElseIf Not value AndAlso ours Then
                WriteRunEntry(Nothing)
                WriteValue(AutostartValueName, "off")
                WriteValue(AutostartByJobsValueName, 0)
            End If
            Return True
        Catch
            ' The entry could not be written: the setting does not stay on with nothing to start the tray.
            If value Then WriteValue(ContinueAfterLogonValueName, 0)
            Return False
        End Try
    End Function

    Public Function ReadRunEntry() As String
        If ValuesForTest IsNot Nothing Then Return TryCast(ReadValue(RunValueForTest), String)
        Using k = Registry.CurrentUser.OpenSubKey(RunKeyPath)
            Return If(k Is Nothing, Nothing, TryCast(k.GetValue(RunValueName), String))
        End Using
    End Function

    ' Nothing removes the entry.
    Private Sub WriteRunEntry(command As String)
        If ValuesForTest IsNot Nothing Then
            If command Is Nothing Then ValuesForTest.Remove(RunValueForTest) Else ValuesForTest(RunValueForTest) = command
            Return
        End If
        Using k = Registry.CurrentUser.CreateSubKey(RunKeyPath)
            If command Is Nothing Then k.DeleteValue(RunValueName, False) Else k.SetValue(RunValueName, command, RegistryValueKind.String)
        End Using
    End Sub

    Private Function ActiveKeyPath() As String
        Return If(String.IsNullOrEmpty(KeyPathOverride), DefaultKeyPath, KeyPathOverride)
    End Function

    Public Function ReadValue(name As String) As Object
        If ValuesForTest IsNot Nothing Then
            Dim value As Object = Nothing
            ValuesForTest.TryGetValue(name, value)
            Return value
        End If
        Try
            Using k = Registry.CurrentUser.OpenSubKey(ActiveKeyPath())
                If k Is Nothing Then Return Nothing
                Return k.GetValue(name)
            End Using
        Catch
            Return Nothing
        End Try
    End Function

    ' True when the value was stored (the caller raises its change event then); False when the
    ' registry refused it.
    Public Function WriteValue(name As String, value As Object) As Boolean
        If ValuesForTest IsNot Nothing Then
            ValuesForTest(name) = value
            Return True
        End If
        Try
            Using k = Registry.CurrentUser.CreateSubKey(ActiveKeyPath())
                If k IsNot Nothing Then k.SetValue(name, value)
            End Using
            Return True
        Catch
            Return False
        End Try
    End Function

    ' "light", "dark" or "auto" (follow Windows).
    Public Function ThemeChoice() As String
        Dim v = TryCast(ReadValue(ThemeValueName), String)
        If v Is Nothing Then Return "auto"
        Select Case v.ToLowerInvariant()
            Case "light", "dark", "auto" : Return v.ToLowerInvariant()
            Case Else : Return "auto"
        End Select
    End Function

    Public Function NormalizeThemeChoice(choice As String) As String
        Dim norm As String = If(choice, "auto").ToLowerInvariant()
        If norm <> "light" AndAlso norm <> "dark" Then norm = "auto"
        Return norm
    End Function

    ' The stored language when it is one of ours, else the Windows UI language when it is, else English.
    Public Function Language() As String
        If LanguageOverride IsNot Nothing Then Return LanguageOverride
        Dim v = TryCast(ReadValue(LanguageValueName), String)
        If v IsNot Nothing AndAlso Languages.Contains(v) Then Return v
        Dim c = CultureInfo.CurrentUICulture.TwoLetterISOLanguageName.ToLowerInvariant()
        If Languages.Contains(c) Then Return c
        Return "en"
    End Function

End Module
