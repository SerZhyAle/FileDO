Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.IO.Pipes
Imports System.Runtime.InteropServices
Imports System.Security.AccessControl
Imports System.Security.Principal
Imports System.Text
Imports System.Threading
Imports System.Windows.Threading

' Pure .NET 10 WPF port of filedo_win_vb/CommandListener.vb using NamedPipeServerStreamAcl.Create
' and WPF Dispatcher invocation (800 ms start bound, elevation check, PendingCommand 2-poll settle).
Public NotInheritable Class CommandListener

    Public Shared Current As CommandListener

    Public Const StartBoundMs As Integer = 800
    Public Const ReadBoundMs As Integer = 2000
    Public Const WaitMarginMs As Integer = 3000
    Public Const SettleMs As Integer = 100

    Private ReadOnly _pipeName As String
    Private ReadOnly _manifest As CommandManifest
    Private ReadOnly _run As Func(Of CommandRequest, CommandResponse)
    Private ReadOnly _dispatcher As Dispatcher
    Private ReadOnly _worker As Thread
    Private ReadOnly _idle As New ManualResetEventSlim(True)
    Private _stopping As Integer
    Private _server As NamedPipeServerStream

    Public Shared Sub Start()
        If Current IsNot Nothing Then Return
        Try
            Current = New CommandListener(AppCommands.PipeName(), AppCommands.Manifest(), AddressOf AppCommands.Execute)
        Catch ex As Exception
            ShellLog.Write("listen for commands", ex)
        End Try
    End Sub

    Public Shared Sub Shutdown(waitMs As Integer)
        Dim l = Current
        Current = Nothing
        If l IsNot Nothing Then l.StopListening(waitMs)
    End Sub

    Public Sub New(name As String, m As CommandManifest, work As Func(Of CommandRequest, CommandResponse),
                   Optional uiDispatcher As Dispatcher = Nothing)
        _pipeName = name
        _manifest = m
        _run = work
        _dispatcher = If(uiDispatcher, Dispatcher.CurrentDispatcher)
        _server = NewServer()
        _worker = New Thread(AddressOf Listen) With {.IsBackground = True, .Name = "FileDO command pipe"}
        _worker.Start()
    End Sub

    Public Sub StopListening(waitMs As Integer)
        _idle.Wait(Math.Max(0, waitMs))
        Interlocked.Exchange(_stopping, 1)
        Try
            Using nudge As New NamedPipeClientStream(".", _pipeName, PipeDirection.InOut)
                nudge.Connect(100)
            End Using
        Catch
        End Try
        _worker.Join(500)
        DropServer()
    End Sub

    Private Function NewServer() As NamedPipeServerStream
        Dim security As New PipeSecurity()
        Using id = WindowsIdentity.GetCurrent()
            security.AddAccessRule(New PipeAccessRule(id.User, PipeAccessRights.FullControl, AccessControlType.Allow))
        End Using
        security.AddAccessRule(New PipeAccessRule(New SecurityIdentifier(WellKnownSidType.NetworkSid, Nothing), PipeAccessRights.FullControl, AccessControlType.Deny))
        Return NamedPipeServerStreamAcl.Create(_pipeName, PipeDirection.InOut, 1, PipeTransmissionMode.Byte,
                                               PipeOptions.Asynchronous, 4096, 4096, security)
    End Function

    Private Sub DropServer()
        Dim s = Interlocked.Exchange(_server, Nothing)
        If s Is Nothing Then Return
        Try
            s.Dispose()
        Catch ex As Exception
            ShellLog.Write("close the command pipe", ex)
        End Try
    End Sub

    Private Sub Listen()
        Dim failures = 0
        While Interlocked.CompareExchange(_stopping, 0, 0) = 0
            Try
                If _server Is Nothing Then _server = NewServer()
                _server.WaitForConnection()
                If Interlocked.CompareExchange(_stopping, 0, 0) <> 0 Then Exit While
                _idle.Reset()
                Dim keep As Boolean
                Try
                    keep = Serve(_server)
                Finally
                    _idle.Set()
                End Try
                If keep Then
                    Try
                        _server.Disconnect()
                    Catch
                        DropServer()
                    End Try
                Else
                    DropServer()
                End If
                failures = 0
            Catch ex As Exception
                If Interlocked.CompareExchange(_stopping, 0, 0) <> 0 Then Exit While
                ShellLog.Write("command pipe", ex)
                DropServer()
                failures += 1
                Thread.Sleep(Math.Min(5000, 100 * failures))
            End Try
        End While
    End Sub

    Private Function Serve(pipe As NamedPipeServerStream) As Boolean
        Dim callerPid = ClientProcessId(pipe)
        Dim line As String = Nothing
        Dim tooLarge = False
        Dim got = ReadLine(pipe, line, tooLarge)
        If got = ReadOutcome.Abandoned Then Return False
        If got = ReadOutcome.Empty Then Return True

        Dim callerImage = JobHost.ImageOf(callerPid)
        Dim request As CommandRequest = Nothing
        Dim response As CommandResponse = Nothing
        If tooLarge Then
            response = CommandResponse.Refused(10, "too-large", Localization.T("appcmd_too_large"))
        ElseIf Not AppCommands.TryReadCommanderProgramJob(line, callerImage, AppContext.BaseDirectory, request, response) Then
            response = AppCommands.ReadRequest(line, _manifest, request)
        End If
        If response Is Nothing AndAlso ElevatedOver(callerPid) Then
            response = CommandResponse.Refused(12, "elevation", Localization.T("appcmd_elevation"))
        End If
        If response Is Nothing Then
            request.ByOwner = JobHost.OwnCommanderJob(request.Command, request.Options, callerImage, AppContext.BaseDirectory)
            If Not request.ByOwner Then response = AppCommands.Gate(request.Spec, request.Legacy, request.Args)
        End If
        If response Is Nothing Then response = RunOnWindowThread(request)
        If request IsNot Nothing Then
            response.RequestId = request.RequestId
            If String.IsNullOrEmpty(response.Command) Then response.Command = request.Command
        End If

        Try
            ShellLog.Info(AppCommands.LogLine(request, callerPid, response))
        Catch ex As Exception
            ShellLog.Write("log a command", ex)
        End Try
        Return WriteAnswer(pipe, response)
    End Function

    Private Enum ReadOutcome
        Line
        Empty
        Abandoned
    End Enum

    Private Function ReadLine(pipe As NamedPipeServerStream, ByRef line As String, ByRef tooLarge As Boolean) As ReadOutcome
        Dim buf(4095) As Byte
        Dim acc As New MemoryStream()
        Dim deadline = Environment.TickCount64 + ReadBoundMs
        Do
            Dim left = CInt(deadline - Environment.TickCount64)
            If left <= 0 Then Return ReadOutcome.Abandoned
            Dim n As Integer
            Try
                Dim t = pipe.ReadAsync(buf, 0, buf.Length)
                If Not t.Wait(left) Then Return ReadOutcome.Abandoned
                n = t.Result
            Catch
                Return ReadOutcome.Abandoned
            End Try
            If n <= 0 Then
                If acc.Length = 0 Then Return ReadOutcome.Empty
                Exit Do
            End If
            Dim nl = Array.IndexOf(buf, CByte(10), 0, n)
            If nl >= 0 Then
                acc.Write(buf, 0, nl)
                Exit Do
            End If
            acc.Write(buf, 0, n)
            If acc.Length > AppCommands.MaxRequestBytes Then
                tooLarge = True
                Return ReadOutcome.Line
            End If
        Loop
        If acc.Length > AppCommands.MaxRequestBytes Then
            tooLarge = True
            Return ReadOutcome.Line
        End If
        line = Encoding.UTF8.GetString(acc.ToArray()).TrimEnd(ChrW(13))
        Return ReadOutcome.Line
    End Function

    Private Function WriteAnswer(pipe As NamedPipeServerStream, response As CommandResponse) As Boolean
        Dim line = response.ToLine()
        If Encoding.UTF8.GetByteCount(line) > AppCommands.MaxRequestBytes Then
            Dim oversized = CommandResponse.Failed(1, "response-too-large", Localization.T("appcmd_response_too_large"))
            oversized.RequestId = response.RequestId
            oversized.Command = response.Command
            line = oversized.ToLine()
        End If
        Dim bytes = Encoding.UTF8.GetBytes(line & vbLf)
        Try
            Dim w = pipe.WriteAsync(bytes, 0, bytes.Length)
            If Not w.Wait(ReadBoundMs) Then Return False
            pipe.Flush()
        Catch
            Return False
        End Try
        Try
            Dim probe(0) As Byte
            Dim r = pipe.ReadAsync(probe, 0, 1)
            If Not r.Wait(ReadBoundMs) Then Return False
        Catch
        End Try
        Return True
    End Function

    Private Enum WindowCall
        Finished
        NotTaken
        NotFinished
        Faulted
    End Enum

    Private Function OnWindowThread(Of T)(work As Func(Of T), label As String, finishBoundMs As Integer, ByRef value As T) As WindowCall
        If _dispatcher Is Nothing OrElse _dispatcher.HasShutdownStarted OrElse _dispatcher.HasShutdownFinished Then
            Return WindowCall.NotTaken
        End If
        Dim started As New ManualResetEventSlim(False)
        Dim finished As New ManualResetEventSlim(False)
        Dim claim = 0
        Dim outcome As T = Nothing
        Dim faulted = False
        Dim job As Action =
            Sub()
                If Interlocked.CompareExchange(claim, 2, 0) <> 0 Then Return
                started.Set()
                Try
                    outcome = work()
                Catch ex As Exception
                    ShellLog.Write("command " & label, ex)
                    faulted = True
                Finally
                    finished.Set()
                End Try
            End Sub
        Try
            _dispatcher.BeginInvoke(DispatcherPriority.Normal, job)
        Catch
            Return WindowCall.NotTaken
        End Try
        If Not started.Wait(StartBoundMs) Then
            If Interlocked.CompareExchange(claim, 1, 0) = 0 Then Return WindowCall.NotTaken
        End If
        If Not finished.Wait(finishBoundMs) Then Return WindowCall.NotFinished
        If faulted Then Return WindowCall.Faulted
        value = outcome
        Return WindowCall.Finished
    End Function

    Private Shared Function Unfinished(state As WindowCall) As CommandResponse
        Select Case state
            Case WindowCall.NotTaken : Return CommandResponse.Busy(Localization.T("appcmd_busy"))
            Case WindowCall.NotFinished : Return CommandResponse.Failed(2, "timeout", Localization.T("appcmd_timeout"))
            Case WindowCall.Faulted : Return CommandResponse.Failed(1, "error", Localization.T("appcmd_failed"))
        End Select
        Return Nothing
    End Function

    Private Function RunOnWindowThread(request As CommandRequest) As CommandResponse
        Dim clock = Stopwatch.StartNew()
        Dim result As CommandResponse = Nothing
        Dim failure = Unfinished(OnWindowThread(Function() _run(request), request.Command, request.Spec.CompletionMs + 1000, result))
        If failure IsNot Nothing Then Return failure
        If result Is Nothing Then Return CommandResponse.Failed(1, "error", Localization.T("appcmd_failed"))
        If result.Pending IsNot Nothing Then result = AwaitPending(request, result.Pending, clock)
        Return result
    End Function

    Private Function AwaitPending(request As CommandRequest, pending As PendingCommand, clock As Stopwatch) As CommandResponse
        Dim bound = Math.Max(1000, request.Spec.CompletionMs - WaitMarginMs)
        Dim held = 0
        Do
            Dim ended = False
            If OnWindowThread(pending.Poll, request.Command, StartBoundMs + 1000, ended) = WindowCall.Finished AndAlso ended Then
                held += 1
                If held >= 2 Then Return Conclude(request, pending.Done)
            Else
                held = 0
            End If
            If clock.ElapsedMilliseconds >= bound Then Exit Do
            Thread.Sleep(SettleMs)
        Loop
        Return Conclude(request, pending.TimedOut)
    End Function

    Private Function Conclude(request As CommandRequest, answer As Func(Of CommandResponse)) As CommandResponse
        Dim result As CommandResponse = Nothing
        Dim failure = Unfinished(OnWindowThread(answer, request.Command, request.Spec.CompletionMs, result))
        If failure IsNot Nothing Then Return failure
        If result Is Nothing Then Return CommandResponse.Failed(1, "error", Localization.T("appcmd_failed"))
        Return result
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Shared Function GetNamedPipeClientProcessId(pipe As IntPtr, ByRef clientProcessId As UInteger) As Boolean
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Shared Function OpenProcess(access As UInteger, inherit As Boolean, pid As UInteger) As IntPtr
    End Function

    <DllImport("advapi32.dll", SetLastError:=True)>
    Private Shared Function OpenProcessToken(process As IntPtr, access As UInteger, ByRef token As IntPtr) As Boolean
    End Function

    <DllImport("advapi32.dll", SetLastError:=True)>
    Private Shared Function GetTokenInformation(token As IntPtr, infoClass As Integer, ByRef info As Integer, length As Integer, ByRef returned As Integer) As Boolean
    End Function

    <DllImport("kernel32.dll")>
    Private Shared Function CloseHandle(handle As IntPtr) As Boolean
    End Function

    Private Const ProcessQueryLimitedInformation As UInteger = &H1000UI
    Private Const TokenQuery As UInteger = &H8UI
    Private Const TokenElevationClass As Integer = 20

    Private Shared Function ClientProcessId(pipe As NamedPipeServerStream) As Integer
        Try
            Dim pid As UInteger
            If GetNamedPipeClientProcessId(pipe.SafePipeHandle.DangerousGetHandle(), pid) Then Return CInt(pid)
        Catch ex As Exception
            ShellLog.Write("read the caller of a command", ex)
        End Try
        Return 0
    End Function

    Public Shared Function ElevatedOver(callerPid As Integer) As Boolean
        Using self = Process.GetCurrentProcess()
            If Not IsElevated(self.Id) Then Return False
        End Using
        Return callerPid = 0 OrElse Not IsElevated(callerPid)
    End Function

    Public Shared Function IsElevated(pid As Integer) As Boolean
        Dim proc = OpenProcess(ProcessQueryLimitedInformation, False, CUInt(pid))
        If proc = IntPtr.Zero Then Return False
        Try
            Dim token As IntPtr = IntPtr.Zero
            If Not OpenProcessToken(proc, TokenQuery, token) Then Return False
            Try
                Dim elevated = 0
                Dim returned = 0
                If Not GetTokenInformation(token, TokenElevationClass, elevated, 4, returned) Then Return False
                Return elevated <> 0
            Finally
                CloseHandle(token)
            End Try
        Finally
            CloseHandle(proc)
        End Try
    End Function

End Class
