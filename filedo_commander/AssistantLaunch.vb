Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Threading

' Safe folder-handoff launch primitives for the installed assistants (FILEDO-0740,
' upgraded in FILEDO-0680 to SIBLING-INVOCATION 0.6 rule 8, section 7 items A, C, D,
' and section 8 items A, C; CLIPBOARD-GUARD section 7 item B and items E and Q).
' No Commander menus, no Explorer surface, no help or localization strings, nothing under docs/.
'
' The one rule: validation alone starts nothing and writes nothing. Launch entry
' points (LaunchFound, LaunchCustom) are called only from explicit user actions,
' never from discovery or menu rendering. Every refusal happens before any process
' start or clipboard write. Stale pins are authoritative: a pinned target that is
' gone, relative, or carried is refused, never silently replaced by another copy.
' In GuiClipboard mode, launch completes synchronously (including COM AUMID activation)
' before writing plain UTF-16LE CF_UNICODETEXT with bounded 12 x 15 ms OpenClipboard
' retry; a clipboard failure after a successful start returns LaunchOutcome.ClipboardFailed
' carrying the normalized folder path for manual copy.
Public Enum LaunchOutcome
    Launched = 1
    ClipboardCopied = 2
    RefusedStale = 3
    RefusedRelative = 4
    RefusedCarried = 5
    RefusedUnknown = 6
    RefusedNotDirectory = 7
    RefusedStartFailed = 8
    ClipboardFailed = 9
End Enum

Public NotInheritable Class LaunchResult
    Public Sub New(outcome As LaunchOutcome, detail As String)
        Me.Outcome = outcome
        Me.Detail = detail
    End Sub

    Public Property Outcome As LaunchOutcome
    Public Property Detail As String
End Class

' The injectable process-start seam. Production starts the process (or activates a
' Store AUMID synchronously via COM IApplicationActivationManager); the SelfTest
' FakeStarter records the start info without starting anything.
Public Interface IProcessStarter
    Sub Start(info As ProcessStartInfo)
End Interface

Public NotInheritable Class ProductionProcessStarter
    Implements IProcessStarter

    Private Shared ReadOnly ClsidAppActivationManager As New Guid("45BA127D-10A8-46EA-8AB7-56EA9078943C")

    <ComImport, Guid("2E941141-7F97-4756-BA1D-9DECDE894A3D"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)>
    Private Interface IApplicationActivationManager
        <PreserveSig>
        Function ActivateApplication(<[In], MarshalAs(UnmanagedType.LPWStr)> appUserModelId As String,
                                     <[In], MarshalAs(UnmanagedType.LPWStr)> arguments As String,
                                     <[In]> options As UInteger,
                                     <Out> ByRef processId As UInteger) As Integer
    End Interface

    Friend Shared Property AumidActivator As Action(Of String) = AddressOf LiveActivateAumid

    Public Sub Start(info As ProcessStartInfo) Implements IProcessStarter.Start
        Dim aumid As String = Nothing
        If AssistantLauncher.TryParseAumidShellPath(info?.FileName, aumid) Then
            AumidActivator.Invoke(aumid)
            Return
        End If
        Dim proc = Process.Start(info)
        proc?.Dispose()
    End Sub

    Friend Shared Sub LiveActivateAumid(aumid As String)
        Dim trimmed = If(aumid, "").Trim()
        If trimmed.Length = 0 OrElse trimmed.IndexOf("!"c) < 0 Then
            Throw New InvalidOperationException("invalid AUMID")
        End If
        Dim comType = Type.GetTypeFromCLSID(ClsidAppActivationManager, throwOnError:=True)
        Dim instance = Activator.CreateInstance(comType)
        Try
            Dim mgr = DirectCast(instance, IApplicationActivationManager)
            Dim pid As UInteger = 0UI
            Dim hr = mgr.ActivateApplication(trimmed, Nothing, 0UI, pid)
            If hr < 0 Then Marshal.ThrowExceptionForHR(hr)
        Finally
            If instance IsNot Nothing AndAlso Marshal.IsComObject(instance) Then
                Marshal.ReleaseComObject(instance)
            End If
        End Try
    End Sub
End Class

' The injectable clipboard seam. Production writes exactly the folder path as
' CF_UNICODETEXT (UTF-16LE, NUL-terminated, no trailing newline) in one atomic
' OpenClipboard -> EmptyClipboard -> SetClipboardData -> CloseClipboard pass with
' bounded 12 x 15 ms OpenClipboard retry, a message-only owner window, no backup,
' no restore and no privacy markers (SIBLING-INVOCATION 0.6 section 8 item A.2;
' CLIPBOARD-GUARD section 7 item B and items E and Q).
Public Interface IClipboardWriter
    Sub WriteText(text As String)
End Interface

' Injectable Win32 clipboard sequence seam for deterministic retry/close self-tests.
Friend NotInheritable Class AssistantClipboardOps
    Public Property CreateOwner As Func(Of IntPtr)
    Public Property DestroyOwner As Action(Of IntPtr)
    Public Property Open As Func(Of IntPtr, Boolean)
    Public Property Close As Action
    Public Property Empty As Func(Of Boolean)
    Public Property SetUnicodeText As Func(Of Byte(), Boolean)
    Public Property Sleep As Action(Of Integer)
End Class

Public NotInheritable Class ProductionClipboardWriter
    Implements IClipboardWriter

    Private Const CF_UNICODETEXT As UInteger = 13UI
    Private Const GMEM_MOVEABLE As UInteger = &H2UI
    Private Shared ReadOnly HWND_MESSAGE As New IntPtr(-3)

    <DllImport("user32.dll", EntryPoint:="CreateWindowExW", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Shared Function CreateWindowExW(exStyle As UInteger, className As String, windowName As String,
                                            style As UInteger, x As Integer, y As Integer, width As Integer, height As Integer,
                                            parent As IntPtr, menu As IntPtr, instance As IntPtr, param As IntPtr) As IntPtr
    End Function

    <DllImport("user32.dll", SetLastError:=True)>
    Private Shared Function DestroyWindow(hwnd As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll", SetLastError:=True)>
    Private Shared Function OpenClipboard(hWndNewOwner As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll", SetLastError:=True)>
    Private Shared Function CloseClipboard() As Boolean
    End Function

    <DllImport("user32.dll", SetLastError:=True)>
    Private Shared Function EmptyClipboard() As Boolean
    End Function

    <DllImport("user32.dll", SetLastError:=True)>
    Private Shared Function SetClipboardData(uFormat As UInteger, hMem As IntPtr) As IntPtr
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Shared Function GlobalAlloc(uFlags As UInteger, dwBytes As UIntPtr) As IntPtr
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Shared Function GlobalLock(hMem As IntPtr) As IntPtr
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Shared Function GlobalUnlock(hMem As IntPtr) As Boolean
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Shared Function GlobalFree(hMem As IntPtr) As IntPtr
    End Function

    Public Sub WriteText(text As String) Implements IClipboardWriter.WriteText
        Dim ops As New AssistantClipboardOps With {
            .CreateOwner = Function() CreateWindowExW(0UI, "STATIC", Nothing, 0UI, 0, 0, 0, 0, HWND_MESSAGE, IntPtr.Zero, IntPtr.Zero, IntPtr.Zero),
            .DestroyOwner = Sub(hwnd)
                                If hwnd <> IntPtr.Zero Then DestroyWindow(hwnd)
                            End Sub,
            .Open = Function(hwnd) OpenClipboard(hwnd),
            .Close = Sub() CloseClipboard(),
            .Empty = Function() EmptyClipboard(),
            .SetUnicodeText = AddressOf SetUnicodeTextWin32,
            .Sleep = Sub(ms) Thread.Sleep(ms)
        }
        WriteTextWithOps(text, ops)
    End Sub

    Friend Shared Sub WriteTextWithOps(text As String, ops As AssistantClipboardOps)
        If text Is Nothing Then Throw New ArgumentNullException(NameOf(text))
        If ops Is Nothing Then Throw New ArgumentNullException(NameOf(ops))
        Dim bytes = Encoding.Unicode.GetBytes(text & ControlChars.NullChar)
        Dim hwnd = ops.CreateOwner.Invoke()
        If hwnd = IntPtr.Zero Then Throw New InvalidOperationException("cannot create clipboard owner window")
        Try
            Dim opened = False
            For attempt = 0 To AssistantLauncher.ClipboardOpenAttempts - 1
                If ops.Open.Invoke(hwnd) Then
                    opened = True
                    Exit For
                End If
                If attempt + 1 < AssistantLauncher.ClipboardOpenAttempts AndAlso ops.Sleep IsNot Nothing Then
                    ops.Sleep.Invoke(AssistantLauncher.ClipboardRetryDelayMs)
                End If
            Next
            If Not opened Then Throw New InvalidOperationException("OpenClipboard failed")
            Try
                If Not ops.Empty.Invoke() Then Throw New InvalidOperationException("EmptyClipboard failed")
                If Not ops.SetUnicodeText.Invoke(bytes) Then Throw New InvalidOperationException("SetClipboardData failed")
            Finally
                ops.Close.Invoke()
            End Try
        Finally
            ops.DestroyOwner.Invoke(hwnd)
        End Try
    End Sub

    Private Shared Function SetUnicodeTextWin32(bytes As Byte()) As Boolean
        Dim mem = GlobalAlloc(GMEM_MOVEABLE, New UIntPtr(CUInt(bytes.Length)))
        If mem = IntPtr.Zero Then Return False
        Dim locked = False
        Try
            Dim ptr = GlobalLock(mem)
            If ptr = IntPtr.Zero Then Return False
            locked = True
            Marshal.Copy(bytes, 0, ptr, bytes.Length)
            GlobalUnlock(mem)
            locked = False
            Dim res = SetClipboardData(CF_UNICODETEXT, mem)
            If res = IntPtr.Zero Then Return False
            mem = IntPtr.Zero ' system now owns the global memory block
            Return True
        Finally
            If locked Then GlobalUnlock(mem)
            If mem <> IntPtr.Zero Then GlobalFree(mem)
        End Try
    End Function
End Class

Public NotInheritable Class AssistantLauncher
    Public Const AumidShellPrefix As String = "shell:AppsFolder\"
    Public Const ClipboardOpenAttempts As Integer = 12
    Public Const ClipboardRetryDelayMs As Integer = 15

    Private ReadOnly _starter As IProcessStarter
    Private ReadOnly _clipboard As IClipboardWriter

    Public Sub New(starter As IProcessStarter, clipboard As IClipboardWriter)
        _starter = starter
        _clipboard = clipboard
    End Sub

    Public Shared Function TryParseAumidShellPath(target As String, ByRef aumid As String) As Boolean
        aumid = Nothing
        If String.IsNullOrWhiteSpace(target) Then Return False
        Dim trimmed = target.Trim()
        If Not trimmed.StartsWith(AumidShellPrefix, StringComparison.OrdinalIgnoreCase) Then Return False
        Dim id = trimmed.Substring(AumidShellPrefix.Length).Trim()
        If id.Length = 0 Then Return False
        aumid = id
        Return True
    End Function

    ' Launches the assistant's in-use copy with a folder; Nothing (or an unknown
    ' assistant) is refused with no guessed argument.
    Public Function LaunchFound(found As FoundAssistant, folder As String) As LaunchResult
        If found Is Nothing OrElse found.Assistant Is Nothing Then
            Return New LaunchResult(LaunchOutcome.RefusedUnknown, "unknown assistant")
        End If
        Dim normalized As String = Nothing
        Dim refusal = ValidateFolder(folder, normalized)
        If refusal.HasValue Then Return New LaunchResult(refusal.Value, "folder: " & folder)
        Dim copy = found.InUse
        If copy Is Nothing OrElse found.StalePin OrElse Not copy.Callable Then
            Return New LaunchResult(LaunchOutcome.RefusedStale, "stale pin for " & found.Assistant.Key)
        End If
        Return LaunchCopy(found.Assistant.Kind, copy.Path, copy.Aumid, normalized)
    End Function

    ' Launches an explicitly configured target (executable plus handoff mode);
    ' an unnamed target is refused with no guessed argument.
    Public Function LaunchCustom(target As String, kind As AssistantKind, folder As String, Optional aumid As String = Nothing) As LaunchResult
        If String.IsNullOrWhiteSpace(target) AndAlso String.IsNullOrWhiteSpace(aumid) Then
            Return New LaunchResult(LaunchOutcome.RefusedUnknown, "no target configured")
        End If
        Dim normalized As String = Nothing
        Dim refusal = ValidateFolder(folder, normalized)
        If refusal.HasValue Then Return New LaunchResult(refusal.Value, "folder: " & folder)
        Return LaunchCopy(kind, If(target, "").Trim().Trim(""""c), If(aumid, "").Trim(), normalized)
    End Function

    Private Function LaunchCopy(kind As AssistantKind, target As String, aumid As String, folder As String) As LaunchResult
        Dim startPath As String = Nothing
        Dim startAumid As String = Nothing
        Dim refusal = CheckTarget(target, aumid, kind, startPath, startAumid)
        If refusal.HasValue Then Return New LaunchResult(refusal.Value, "target: " & If(target, aumid))
        Select Case kind
            Case AssistantKind.Terminal
                Try
                    _starter.Start(TerminalStartInfo(startPath, folder))
                Catch ex As Exception
                    Return New LaunchResult(LaunchOutcome.RefusedStartFailed, ex.GetType().Name)
                End Try
                Return New LaunchResult(LaunchOutcome.Launched, folder)
            Case AssistantKind.GuiPathArg
                Try
                    _starter.Start(GuiPathArgStartInfo(startPath, folder))
                Catch ex As Exception
                    Return New LaunchResult(LaunchOutcome.RefusedStartFailed, ex.GetType().Name)
                End Try
                Return New LaunchResult(LaunchOutcome.Launched, folder)
            Case AssistantKind.GuiClipboard
                Try
                    _starter.Start(GuiClipboardStartInfo(startPath, startAumid, folder))
                Catch ex As Exception
                    Return New LaunchResult(LaunchOutcome.RefusedStartFailed, ex.GetType().Name)
                End Try
                Try
                    _clipboard.WriteText(folder)
                    Return New LaunchResult(LaunchOutcome.ClipboardCopied, folder)
                Catch
                    Return New LaunchResult(LaunchOutcome.ClipboardFailed, folder)
                End Try
            Case Else
                Return New LaunchResult(LaunchOutcome.RefusedUnknown, "unknown handoff mode")
        End Select
    End Function

    ' Folder validation without enumeration: normalize to an absolute path and
    ' require an existing directory (Directory.Exists only; contents never read).
    ' Returns Nothing when the folder is valid; otherwise the refusal Launch
    ' would return. Takes no seams, so validation alone starts and writes nothing.
    Public Shared Function ValidateFolder(raw As String, ByRef normalized As String) As LaunchOutcome?
        normalized = Nothing
        If String.IsNullOrWhiteSpace(raw) Then Return LaunchOutcome.RefusedStale
        Dim trimmed = raw.Trim().Trim(""""c)
        Dim absolute As Boolean
        Try
            absolute = Path.IsPathFullyQualified(trimmed)
        Catch
            Return LaunchOutcome.RefusedStale
        End Try
        If Not absolute Then Return LaunchOutcome.RefusedRelative
        Dim full As String
        Try
            full = Path.TrimEndingDirectorySeparator(Path.GetFullPath(trimmed))
        Catch
            Return LaunchOutcome.RefusedStale
        End Try
        Try
            If Not Directory.Exists(full) Then
                If File.Exists(full) Then Return LaunchOutcome.RefusedNotDirectory
                Return LaunchOutcome.RefusedStale
            End If
        Catch
            Return LaunchOutcome.RefusedStale
        End Try
        normalized = full
        Return Nothing
    End Function

    Private Shared Function IsKnownKind(kind As AssistantKind) As Boolean
        Return kind = AssistantKind.Terminal OrElse kind = AssistantKind.GuiPathArg OrElse kind = AssistantKind.GuiClipboard
    End Function

    ' Re-validates the in-use copy immediately before launch: absolute and
    ' present (or a verified AUMID for GuiClipboard), never a carried copy.
    ' Returns Nothing when the target may start; otherwise the refusal.
    Private Shared Function CheckTarget(target As String, aumid As String, kind As AssistantKind, ByRef startPath As String, ByRef startAumid As String) As LaunchOutcome?
        startPath = Nothing
        startAumid = Nothing
        If Not IsKnownKind(kind) Then Return LaunchOutcome.RefusedUnknown
        If Not String.IsNullOrWhiteSpace(aumid) Then
            If kind <> AssistantKind.GuiClipboard OrElse aumid.IndexOf("!"c) < 0 Then Return LaunchOutcome.RefusedStale
            startAumid = aumid
            Return Nothing
        End If
        If String.IsNullOrWhiteSpace(target) Then Return LaunchOutcome.RefusedStale
        Dim absolute As Boolean
        Try
            absolute = Path.IsPathFullyQualified(target)
        Catch
            Return LaunchOutcome.RefusedStale
        End Try
        If Not absolute Then Return LaunchOutcome.RefusedRelative
        Dim full As String
        Try
            full = Path.GetFullPath(target)
        Catch
            Return LaunchOutcome.RefusedStale
        End Try
        If AssistantFinder.IsCarried(full) Then Return LaunchOutcome.RefusedCarried
        Try
            If Not File.Exists(full) Then Return LaunchOutcome.RefusedStale
        Catch
            Return LaunchOutcome.RefusedStale
        End Try
        startPath = full
        Return Nothing
    End Function

    ' Mode 1: the normalized folder is the working directory. Shim scripts go
    ' through their fixed system interpreter, never through a shell, so a folder
    ' or shim path holding spaces or shell-special characters stays verbatim.
    Friend Shared Function TerminalStartInfo(exePath As String, folder As String) As ProcessStartInfo
        Dim ext As String = ""
        Try
            ext = Path.GetExtension(exePath)
        Catch
        End Try
        Dim systemDir = Environment.GetFolderPath(Environment.SpecialFolder.System)
        If String.Equals(ext, ".cmd", StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(ext, ".bat", StringComparison.OrdinalIgnoreCase) Then
            Return New ProcessStartInfo(Path.Combine(systemDir, "cmd.exe")) With {
                .Arguments = "/d /s /c """ & ArgQuoting.EscapeArgForCmd(exePath) & """",
                .WorkingDirectory = folder, .UseShellExecute = False}
        End If
        If String.Equals(ext, ".ps1", StringComparison.OrdinalIgnoreCase) Then
            Return New ProcessStartInfo(Path.Combine(systemDir, "WindowsPowerShell", "v1.0", "powershell.exe")) With {
                .Arguments = ArgQuoting.JoinArgs({"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", exePath}),
                .WorkingDirectory = folder, .UseShellExecute = False}
        End If
        Return New ProcessStartInfo(exePath) With {
            .Arguments = "", .WorkingDirectory = folder, .UseShellExecute = False}
    End Function

    ' Mode 2: the absolute executable starts directly with the normalized folder
    ' as its documented CLI argument, quoted, with no shell interpolation.
    ' Command shims (such as code.cmd on PATH) go through their fixed system
    ' interpreter with cmd-safe quoting and no flashing console window.
    Friend Shared Function GuiPathArgStartInfo(exePath As String, folder As String) As ProcessStartInfo
        Dim ext As String = ""
        Try
            ext = Path.GetExtension(exePath)
        Catch
        End Try
        Dim systemDir = Environment.GetFolderPath(Environment.SpecialFolder.System)
        If String.Equals(ext, ".cmd", StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(ext, ".bat", StringComparison.OrdinalIgnoreCase) Then
            Return New ProcessStartInfo(Path.Combine(systemDir, "cmd.exe")) With {
                .Arguments = "/d /s /c """ & ArgQuoting.JoinArgsForCmd({exePath, folder}) & """",
                .WorkingDirectory = folder, .UseShellExecute = False, .CreateNoWindow = True}
        End If
        If String.Equals(ext, ".ps1", StringComparison.OrdinalIgnoreCase) Then
            Return New ProcessStartInfo(Path.Combine(systemDir, "WindowsPowerShell", "v1.0", "powershell.exe")) With {
                .Arguments = ArgQuoting.JoinArgs({"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", exePath, folder}),
                .WorkingDirectory = folder, .UseShellExecute = False, .CreateNoWindow = True}
        End If
        Return New ProcessStartInfo(exePath) With {
            .Arguments = ArgQuoting.EscapeArg(folder),
            .WorkingDirectory = folder, .UseShellExecute = False}
    End Function

    ' Mode 3: direct start with no CLI argument (absolute executable, verified
    ' WindowsApps alias, or Store AUMID activated synchronously via COM), then
    ' exactly the normalized folder path lands on CF_UNICODETEXT for the caller
    ' to announce.
    Friend Shared Function GuiClipboardStartInfo(exePath As String, aumid As String, folder As String) As ProcessStartInfo
        If Not String.IsNullOrWhiteSpace(aumid) Then
            Dim target = aumid.Trim()
            If Not target.StartsWith(AumidShellPrefix, StringComparison.OrdinalIgnoreCase) Then
                target = AumidShellPrefix & target
            End If
            Return New ProcessStartInfo(target) With {
                .Arguments = "", .WorkingDirectory = folder, .UseShellExecute = False}
        End If
        Return New ProcessStartInfo(exePath) With {
            .Arguments = "", .WorkingDirectory = folder, .UseShellExecute = False}
    End Function
End Class
