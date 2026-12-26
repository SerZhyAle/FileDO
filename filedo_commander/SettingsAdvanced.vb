Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Security.AccessControl
Imports System.Security.Principal

' The working half of the Advanced pages (FILEDO-0470): whether Restart as administrator is offered,
' the restart itself, the "one window or several" choice, and moving the settings folder.
'
' Restart as administrator is offered only when Commander runs from a folder standard users cannot
' write (judged by permissions); from a synced or user folder it is not offered, with the
' reason. A settings folder chosen by the user is remembered per PC in
' %LOCALAPPDATA%\FileDO\Commander\settings-folder.txt; with no such file the default place applies.
Public NotInheritable Class CommanderPlace

    Public Const WindowsSetting As String = "startup.windows"
    Public Const SettingsArgument As String = "--settings"

    ' ---- Store build and rights ----

    ' True in the Microsoft Store (packaged) build - the probe FileDO's window uses too (FILEDO-0512).
    Public Shared Function IsStoreBuild() As Boolean
        Return PackagingInfo.IsPackaged()
    End Function

    ' The help capture names the folder of a usual installation, so no path of this PC gets into a picture.
    Friend Shared Property InstallFolderForCapture As String

    ' FileDO's own programs that are on this PC: Commander, filedo.exe, the window and the service.
    Public Shared Function OwnPrograms() As List(Of String)
        If InstallFolderForCapture IsNot Nothing Then
            Return {"filedo.exe", "filedo_commander.exe", "filedo_win.exe"}.Select(Function(n) Path.Combine(InstallFolderForCapture, n)).ToList()
        End If
        Dim found As New List(Of String) From {
            CommandLineRun.FindFileDoCli(), Environment.ProcessPath, ServiceProgram(), CommanderWindow.FindFileDo()}
        Return found.Where(Function(p) Not String.IsNullOrEmpty(p) AndAlso File.Exists(p)).
                     Distinct(StringComparer.OrdinalIgnoreCase).ToList()
    End Function

    Private Shared Function ServiceProgram() As String
        Try
            Using key = Microsoft.Win32.Registry.LocalMachine.OpenSubKey("SYSTEM\CurrentControlSet\Services\filedoserv")
                Dim line = Environment.ExpandEnvironmentVariables(If(TryCast(key?.GetValue("ImagePath"), String), "")).Trim()
                If line.StartsWith(""""c) Then Return line.Substring(1).Split(""""c)(0)
                Dim ending = line.IndexOf(".exe", StringComparison.OrdinalIgnoreCase)
                Return If(ending < 0, line, line.Substring(0, ending + 4))
            End Using
        Catch
            Return Nothing
        End Try
    End Function

    Public Shared Function IsElevated() As Boolean
        Try
            Using id = WindowsIdentity.GetCurrent()
                Return New WindowsPrincipal(id).IsInRole(WindowsBuiltInRole.Administrator)
            End Using
        Catch
            Return False
        End Try
    End Function

    ' SYSTEM, Administrators, TrustedInstaller; CREATOR OWNER and OWNER RIGHTS follow the owner,
    ' which is tested on its own.
    Private Shared ReadOnly TrustedSids As String() = {
        "S-1-5-18", "S-1-5-32-544", "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464",
        "S-1-3-0", "S-1-3-4"}

    ' Rights that let the holder put other code in the folder. The two high numbers are GENERIC_WRITE
    ' and GENERIC_ALL, which some entries carry unmapped.
    Private Const ChangeRights As Integer =
        FileSystemRights.CreateFiles Or FileSystemRights.CreateDirectories Or FileSystemRights.Delete Or
        FileSystemRights.DeleteSubdirectoriesAndFiles Or FileSystemRights.ChangePermissions Or
        FileSystemRights.TakeOwnership Or &H40000000 Or &H10000000

    ' Rights on a parent that let the holder move the folder away and put another in its place.
    Private Const ReplaceRights As Integer =
        FileSystemRights.DeleteSubdirectoriesAndFiles Or FileSystemRights.ChangePermissions Or
        FileSystemRights.TakeOwnership Or &H10000000

    ' True when standard users cannot write the folder, judged by its permissions and its parents'.
    ' A network folder, or one whose permissions cannot be read, is not protected.
    Public Shared Function IsProtectedFolder(folder As String) As Boolean
        If String.IsNullOrWhiteSpace(folder) Then Return False
        Try
            Dim dir As New DirectoryInfo(Path.TrimEndingDirectorySeparator(Path.GetFullPath(folder)))
            If dir.FullName.StartsWith("\\", StringComparison.Ordinal) Then Return False
            If New DriveInfo(dir.Root.FullName).DriveType <> DriveType.Fixed Then Return False
            If GrantsUntrusted(dir, ChangeRights) Then Return False
            Dim parent = dir.Parent
            While parent IsNot Nothing
                ' A drive root cannot be moved, so Delete on it does not count.
                Dim rights = If(parent.Parent Is Nothing, ReplaceRights, ReplaceRights Or FileSystemRights.Delete)
                If GrantsUntrusted(parent, rights) Then Return False
                parent = parent.Parent
            End While
            Return True
        Catch
            Return False
        End Try
    End Function

    ' Deny entries are not weighed: an allow entry for anyone untrusted is enough to refuse.
    Private Shared Function GrantsUntrusted(dir As DirectoryInfo, rights As Integer) As Boolean
        Dim security = dir.GetAccessControl()
        Dim owner = security.GetOwner(GetType(SecurityIdentifier))
        If owner Is Nothing OrElse Not TrustedSids.Contains(owner.Value) Then Return True
        For Each rule As FileSystemAccessRule In security.GetAccessRules(True, True, GetType(SecurityIdentifier))
            If rule.AccessControlType <> AccessControlType.Allow Then Continue For
            If (rule.PropagationFlags And PropagationFlags.InheritOnly) <> 0 Then Continue For
            If TrustedSids.Contains(rule.IdentityReference.Value) Then Continue For
            If (CInt(rule.FileSystemRights) And rights) <> 0 Then Return True
        Next
        Return False
    End Function

    ' Nothing when Restart as administrator is offered, else the reason it is not.
    Public Shared Function AdminRefusal(programDir As String, elevated As Boolean, storeBuild As Boolean) As String
        If storeBuild Then Return CommanderText.T("adv.admin.store")
        If elevated Then Return CommanderText.T("adv.admin.already")
        If Not IsProtectedFolder(programDir) Then Return CommanderText.T("adv.admin.userFolder")
        Return Nothing
    End Function

    Public Shared Function AdminRefusalHere() As String
        If InstallFolderForCapture IsNot Nothing Then Return Nothing
        Return AdminRefusal(AppContext.BaseDirectory, IsElevated(), IsStoreBuild())
    End Function

    ' Starts Commander again as administrator over the same settings folder. False when Windows (or
    ' the user at the UAC prompt) did not start it; the running window stays then.
    Public Shared Function RestartElevated(settingsFolder As String) As Boolean
        Try
            Dim exe = Environment.ProcessPath
            If String.IsNullOrEmpty(exe) Then Return False
            Dim info As New Diagnostics.ProcessStartInfo(exe) With {
                .UseShellExecute = True,
                .Verb = "runas",
                .Arguments = SettingsArgument & " """ & settingsFolder.TrimEnd("\"c) & """"
            }
            Return Diagnostics.Process.Start(info) IsNot Nothing
        Catch
            Return False
        End Try
    End Function

    ' ---- one window or several ----

    Public Shared Function OneWindow(store As SettingsStore) As Boolean
        Return store.SharedPart.GetString(WindowsSetting, "several") = "one"
    End Function

    <DllImport("user32.dll")>
    Private Shared Function SetForegroundWindow(hwnd As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Shared Function ShowWindow(hwnd As IntPtr, cmd As Integer) As Boolean
    End Function

    ' With "one window", brings a running Commander window forward. True when one was found.
    Public Shared Function ForwardToRunning() As Boolean
        Try
            Dim self = Diagnostics.Process.GetCurrentProcess()
            For Each p In Diagnostics.Process.GetProcessesByName(self.ProcessName)
                If p.Id = self.Id OrElse p.MainWindowHandle = IntPtr.Zero Then Continue For
                Const restore As Integer = 9
                ShowWindow(p.MainWindowHandle, restore)
                SetForegroundWindow(p.MainWindowHandle)
                Return True
            Next
        Catch
        End Try
        Return False
    End Function

    ' ---- the settings folder ----

    ' The self-test points this elsewhere, so it never touches the real pointer.
    Friend Shared Property PointerFileOverride As String

    Public Shared ReadOnly Property PointerFile As String
        Get
            If Not String.IsNullOrEmpty(PointerFileOverride) Then Return PointerFileOverride
            Return Path.Combine(CommanderAppData.CommanderRoot(), "settings-folder.txt")
        End Get
    End Property

    ' The folder the user chose, or Nothing for the default place.
    Public Shared Function ChosenFolder() As String
        Try
            If Not File.Exists(PointerFile) Then Return Nothing
            Dim text = File.ReadAllText(PointerFile).Trim()
            Return If(text.Length = 0, Nothing, text)
        Catch
            Return Nothing
        End Try
    End Function

    ' Copies every settings file to the target, checks each copy byte for byte, then remembers the
    ' target (an empty target: the default place). The old files stay where they were. Nothing on
    ' success, else the reason (the pointer is left as it was then).
    Public Shared Function MoveSettings(store As SettingsStore, target As String, defaultFolder As String) As String
        Dim toDefault = String.IsNullOrWhiteSpace(target)
        Dim dest As String
        Try
            dest = Path.GetFullPath(If(toDefault, defaultFolder, target.Trim()))
        Catch ex As Exception
            Return CommanderText.T("adv.place.bad")
        End Try
        If String.Equals(dest.TrimEnd("\"c), store.Folder.TrimEnd("\"c), StringComparison.OrdinalIgnoreCase) Then
            Return CommanderText.T("adv.place.same")
        End If
        If File.Exists(Path.Combine(dest, SettingsStore.SharedFileName)) Then Return CommanderText.T("adv.place.occupied")
        Try
            store.SharedPart.Save()
            store.PcPart.Save()
            Directory.CreateDirectory(dest)
            For Each source In Directory.EnumerateFiles(store.Folder, "*", SearchOption.AllDirectories)
                If Path.GetFileName(source).Contains(".writing-") Then Continue For
                Dim relative = Path.GetRelativePath(store.Folder, source)
                Dim copy = Path.Combine(dest, relative)
                Directory.CreateDirectory(Path.GetDirectoryName(copy))
                File.Copy(source, copy, False)
                If Not File.ReadAllBytes(source).AsSpan().SequenceEqual(File.ReadAllBytes(copy)) Then
                    Return CommanderText.T("adv.place.copyFailed")
                End If
            Next
            Directory.CreateDirectory(Path.GetDirectoryName(PointerFile))
            If toDefault Then
                If File.Exists(PointerFile) Then File.Delete(PointerFile)
            Else
                File.WriteAllText(PointerFile, dest)
            End If
        Catch ex As Exception
            Return CommanderText.T("adv.place.copyFailed") & " " & ex.Message
        End Try
        Return Nothing
    End Function

    Public Shared Sub OpenFolder(folder As String)
        Try
            Directory.CreateDirectory(folder)
            Diagnostics.Process.Start(New Diagnostics.ProcessStartInfo("explorer.exe", """" & folder & """") With {.UseShellExecute = True})
        Catch
        End Try
    End Sub

    ' Starts Commander again (it opens over the folder now remembered) and ends this one.
    Public Shared Sub RestartHere()
        Try
            Dim exe = Environment.ProcessPath
            If Not String.IsNullOrEmpty(exe) Then Diagnostics.Process.Start(New Diagnostics.ProcessStartInfo(exe) With {.UseShellExecute = True})
        Catch
        End Try
        Application.Current?.Shutdown(0)
    End Sub

End Class
