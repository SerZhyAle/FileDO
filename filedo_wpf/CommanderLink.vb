Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' FileDO Commander as FileDO's window sees it (FILEDO-0508): the rail's Commander entry and the About
' line exist only when Commander is installed. The setup records Commander's own folder (the user may
' pick one apart from FileDO's) in HKLM\Software\FileDO, CommanderPath; the ZIP, winget and a build
' keep filedo_commander.exe beside filedo_win.exe. When the setup left Commander out, neither is there
' and FileDO shows no Commander button (owner rule: no dead buttons).
Public Module CommanderLink

    Public Const ExeName As String = "filedo_commander.exe"

    ' The installed filedo_commander.exe, or Nothing.
    Public Function Find() As String
        Dim recorded = RecordedFolder()
        If recorded IsNot Nothing Then
            Dim candidate = Path.Combine(recorded, ExeName)
            If File.Exists(candidate) Then Return candidate
        End If
        Dim beside = Path.Combine(AppContext.BaseDirectory, ExeName)
        Return If(File.Exists(beside), beside, Nothing)
    End Function

    ' The stamp (yyMMddHHmm) of that exe, read back from its PE version yy.M.d.HHmm (build.ps1);
    ' "" when the file carries no such version (a build by hand) or cannot be read.
    Public Function VersionOf(exe As String) As String
        Try
            Dim info = Diagnostics.FileVersionInfo.GetVersionInfo(exe)
            Return StampOf(info.FileMajorPart, info.FileMinorPart, info.FileBuildPart, info.FilePrivatePart)
        Catch
            Return ""
        End Try
    End Function

    Public Function StampOf(year As Integer, month As Integer, day As Integer, time As Integer) As String
        If year < 20 OrElse month < 1 OrElse day < 1 Then Return ""
        Return $"{year:00}{month:00}{day:00}{time:0000}"
    End Function

    Friend Function RecordedFolder() As String
        Try
            Using machine = Microsoft.Win32.RegistryKey.OpenBaseKey(Microsoft.Win32.RegistryHive.LocalMachine, Microsoft.Win32.RegistryView.Registry64),
                  key = machine.OpenSubKey("Software\FileDO")
                Dim value = TryCast(key?.GetValue("CommanderPath"), String)
                Return If(String.IsNullOrWhiteSpace(value), Nothing, value.Trim())
            End Using
        Catch
            Return Nothing
        End Try
    End Function

    ' FILEDO-0512: the Store's Open button starts FileDO, not Commander, so the Store build says once that
    ' Commander is installed (the rail's Commander button stays). Never in the setup, ZIP or winget build.
    Public Function ShouldAnnounce(packaged As Boolean, installed As Boolean, alreadyShown As Boolean) As Boolean
        Return packaged AndAlso installed AndAlso Not alreadyShown
    End Function

    Public Function ShouldAnnounceHere() As Boolean
        Return ShouldAnnounce(PackagingInfo.IsPackaged(), Find() IsNot Nothing, ShellSettings.CommanderNoticeShown())
    End Function

    ' Starts Commander as this user, in its own folder; False when it could not start (it was removed
    ' since the window opened, or Windows refused).
    Public Function Open() As Boolean
        Dim exe = Find()
        If exe Is Nothing Then Return False
        Try
            Using Diagnostics.Process.Start(New Diagnostics.ProcessStartInfo(exe) With {.UseShellExecute = True, .WorkingDirectory = Path.GetDirectoryName(exe)})
            End Using
            Return True
        Catch
            Return False
        End Try
    End Function

End Module
