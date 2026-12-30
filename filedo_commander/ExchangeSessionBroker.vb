Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.IO.Pipes
Imports System.Security.Cryptography
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Serialization
Imports System.Threading

' Same-user loopback named-pipe broker allowing a standby Commander process of the same Windows user
' to browse devices, linked computers, published folders, and sealed resource access over the owning
' process's single live control stream without opening a competing stream or triggering session-replaced
' (FILEDO-2029, DEVICE-EXCHANGE 1.41 section 65 items IK-IL).
Public Enum BrokerCallOutcome
    Ok = 0
    SessionReplaced = 1
    SignInRequired = 2
    EntryMismatch = 3
    OwnerUnavailable = 4
    OperationError = 5
    Unreachable = 6
End Enum

Public NotInheritable Class BrokerCallResult(Of T)
    Public Property Outcome As BrokerCallOutcome
    Public Property Value As T
    Public Property SignInReason As ExchangeKitSignInRequiredReason?
    Public Property ErrorMessage As String = ""

    Public Shared Function Succeeded(value As T) As BrokerCallResult(Of T)
        Return New BrokerCallResult(Of T) With {.Outcome = BrokerCallOutcome.Ok, .Value = value}
    End Function

    Public Shared Function Failed(outcome As BrokerCallOutcome, Optional errorMessage As String = "",
                                  Optional signInReason As ExchangeKitSignInRequiredReason? = Nothing) As BrokerCallResult(Of T)
        Return New BrokerCallResult(Of T) With {
            .Outcome = outcome,
            .ErrorMessage = If(errorMessage, ""),
            .SignInReason = signInReason
        }
    End Function
End Class

Public Interface IExchangeSessionBrokerBackend
    Function ActiveEntryId() As String
    Function IsSessionReplaced(entryId As String) As Boolean
    Function ListDevicesAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of BrokerCallResult(Of List(Of ExchangeDeviceRow)))
    Function ListMyDevicesAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of BrokerCallResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)))
    Function GetCircleHealthAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of BrokerCallResult(Of ExchangeCircleHealthInfo))
    Function ListResourcesAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of BrokerCallResult(Of List(Of DeviceFolder)))
    Function GetResourceAccessAsync(entryId As String, resourceId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of BrokerCallResult(Of DeviceFolderAccess))
End Interface

Friend NotInheritable Class BrokerWireRequest
    <JsonPropertyName("op")> Public Property Op As String = ""
    <JsonPropertyName("entryId")> Public Property EntryId As String = ""
    <JsonPropertyName("resourceId")> Public Property ResourceId As String = ""
    <JsonPropertyName("timeoutMs")> Public Property TimeoutMs As Integer
End Class

Friend NotInheritable Class BrokerWireDeviceRow
    <JsonPropertyName("deviceId")> Public Property DeviceId As String = ""
    <JsonPropertyName("name")> Public Property Name As String = ""
    <JsonPropertyName("product")> Public Property Product As String = ""
    <JsonPropertyName("presence")> Public Property Presence As String = ""
    <JsonPropertyName("isThisDevice")> Public Property IsThisDevice As Boolean
    <JsonPropertyName("canReceiveFiles")> Public Property CanReceiveFiles As Boolean
End Class

Friend NotInheritable Class BrokerWireCircleDevice
    <JsonPropertyName("deviceId")> Public Property DeviceId As String = ""
    <JsonPropertyName("name")> Public Property Name As String = ""
    <JsonPropertyName("product")> Public Property Product As String = ""
    <JsonPropertyName("presence")> Public Property Presence As String = ""
    <JsonPropertyName("isThisDevice")> Public Property IsThisDevice As Boolean
    <JsonPropertyName("status")> Public Property Status As Integer
    <JsonPropertyName("isLinked")> Public Property IsLinked As Boolean
    <JsonPropertyName("requiresUpdate")> Public Property RequiresUpdate As Boolean
    <JsonPropertyName("canReceiveFiles")> Public Property CanReceiveFiles As Boolean
    <JsonPropertyName("circleEpoch")> Public Property CircleEpoch As UInteger
End Class

Friend NotInheritable Class BrokerWireCircleHealth
    <JsonPropertyName("entryId")> Public Property EntryId As String = ""
    <JsonPropertyName("isCircleActive")> Public Property IsCircleActive As Boolean
    <JsonPropertyName("isBehind")> Public Property IsBehind As Boolean
    <JsonPropertyName("showRelinkNote")> Public Property ShowRelinkNote As Boolean
    <JsonPropertyName("mayGiveSecret")> Public Property MayGiveSecret As Boolean = True
    <JsonPropertyName("localEpoch")> Public Property LocalEpoch As UInteger
    <JsonPropertyName("highestPeerEpoch")> Public Property HighestPeerEpoch As UInteger
    <JsonPropertyName("verifiedPeersAtLocalEpoch")> Public Property VerifiedPeersAtLocalEpoch As Integer
End Class

Friend NotInheritable Class BrokerWireResourceDrive
    <JsonPropertyName("letter")> Public Property Letter As String = ""
    <JsonPropertyName("volumeLabel")> Public Property VolumeLabel As String = ""
    <JsonPropertyName("driveType")> Public Property DriveType As String = ""
    <JsonPropertyName("freeBytes")> Public Property FreeBytes As Long?
    <JsonPropertyName("totalBytes")> Public Property TotalBytes As Long?
End Class

Friend NotInheritable Class BrokerWireResource
    <JsonPropertyName("resourceId")> Public Property ResourceId As String = ""
    <JsonPropertyName("deviceId")> Public Property DeviceId As String = ""
    <JsonPropertyName("deviceName")> Public Property DeviceName As String = ""
    <JsonPropertyName("name")> Public Property Name As String = ""
    <JsonPropertyName("isOnline")> Public Property IsOnline As Boolean
    <JsonPropertyName("requiresPin")> Public Property RequiresPin As Boolean
    <JsonPropertyName("canOpen")> Public Property CanOpen As Boolean = True
    <JsonPropertyName("recycleBin")> Public Property RecycleBin As Boolean
    <JsonPropertyName("drive")> Public Property Drive As BrokerWireResourceDrive
End Class

Friend NotInheritable Class BrokerWireAccess
    <JsonPropertyName("hosts")> Public Property Hosts As List(Of String) = New List(Of String)()
    <JsonPropertyName("port")> Public Property Port As Integer
    <JsonPropertyName("username")> Public Property Username As String = ""
    <JsonPropertyName("password")> Public Property Password As String = ""
    <JsonPropertyName("fingerprint")> Public Property Fingerprint As String = ""
    <JsonPropertyName("rootPath")> Public Property RootPath As String = "/"
    <JsonPropertyName("requiresPin")> Public Property RequiresPin As Boolean

    Public Overrides Function ToString() As String
        Return "BrokerWireAccess"
    End Function
End Class

Friend NotInheritable Class BrokerWireResponse
    <JsonPropertyName("outcome")> Public Property Outcome As String = ""
    <JsonPropertyName("signInReason")> Public Property SignInReason As String = ""
    <JsonPropertyName("error")> Public Property ErrorMessage As String = ""
    <JsonPropertyName("devices")> Public Property Devices As List(Of BrokerWireDeviceRow)
    <JsonPropertyName("myDevices")> Public Property MyDevices As List(Of BrokerWireCircleDevice)
    <JsonPropertyName("circleHealth")> Public Property CircleHealth As BrokerWireCircleHealth
    <JsonPropertyName("resources")> Public Property Resources As List(Of BrokerWireResource)
    <JsonPropertyName("access")> Public Property Access As BrokerWireAccess

    Public Overrides Function ToString() As String
        Return "BrokerWireResponse(" & Outcome & ")"
    End Function
End Class

Friend Module ExchangeSessionBrokerProtocol
    Public Const MaxMessageBytes As Integer = 1024 * 1024
    Public Const MinTimeoutMs As Integer = 500
    Public Const MaxTimeoutMs As Integer = 30000

    Public Const OpListDevices As String = "listDevices"
    Public Const OpListMyDevices As String = "listMyDevices"
    Public Const OpListResources As String = "listResources"
    Public Const OpGetResourceAccess As String = "getResourceAccess"
    Public Const OpGetCircleHealth As String = "getCircleHealth"

    Public ReadOnly JsonOptions As New JsonSerializerOptions With {
        .PropertyNamingPolicy = JsonNamingPolicy.CamelCase,
        .DefaultIgnoreCondition = JsonIgnoreCondition.WhenWritingNull
    }

    Public Function PipeNameFor(secretsDir As String) As String
        Dim normalized = Path.GetFullPath(secretsDir).TrimEnd("\"c, "/"c).ToUpperInvariant()
        Dim digest = Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes(normalized))).Substring(0, 16)
        Return "filedo-commander-exchange-" & digest
    End Function

    Public Function ClampTimeout(timeoutMs As Integer) As Integer
        If timeoutMs < MinTimeoutMs Then Return MinTimeoutMs
        If timeoutMs > MaxTimeoutMs Then Return MaxTimeoutMs
        Return timeoutMs
    End Function

    Public Function OutcomeToWire(outcome As BrokerCallOutcome) As String
        Select Case outcome
            Case BrokerCallOutcome.Ok : Return "ok"
            Case BrokerCallOutcome.SessionReplaced : Return "sessionReplaced"
            Case BrokerCallOutcome.SignInRequired : Return "signInRequired"
            Case BrokerCallOutcome.EntryMismatch : Return "entryMismatch"
            Case BrokerCallOutcome.OwnerUnavailable : Return "ownerUnavailable"
            Case BrokerCallOutcome.OperationError : Return "operationError"
            Case Else : Return "unreachable"
        End Select
    End Function

    Public Function WireToOutcome(value As String) As BrokerCallOutcome
        Select Case If(value, "").Trim()
            Case "ok" : Return BrokerCallOutcome.Ok
            Case "sessionReplaced" : Return BrokerCallOutcome.SessionReplaced
            Case "signInRequired" : Return BrokerCallOutcome.SignInRequired
            Case "entryMismatch" : Return BrokerCallOutcome.EntryMismatch
            Case "ownerUnavailable" : Return BrokerCallOutcome.OwnerUnavailable
            Case "operationError" : Return BrokerCallOutcome.OperationError
            Case Else : Return BrokerCallOutcome.Unreachable
        End Select
    End Function

    Public Function ParseSignInReason(value As String) As ExchangeKitSignInRequiredReason?
        If String.IsNullOrWhiteSpace(value) Then Return ExchangeKitSignInRequiredReason.TokenNotAccepted
        Dim parsed As ExchangeKitSignInRequiredReason
        If [Enum].TryParse(Of ExchangeKitSignInRequiredReason)(value.Trim(), True, parsed) Then
            Return parsed
        End If
        Return ExchangeKitSignInRequiredReason.TokenNotAccepted
    End Function

    ' Reads one UTF-8 JSON line up to MaxMessageBytes; returns Nothing on EOF or oversized input.
    Public Async Function ReadBoundedLineAsync(stream As Stream, ct As CancellationToken) As Task(Of String)
        Dim buffer As New MemoryStream()
        Dim one(0) As Byte
        While True
            Dim read = Await stream.ReadAsync(one.AsMemory(0, 1), ct).ConfigureAwait(False)
            If read = 0 Then
                If buffer.Length = 0 Then Return Nothing
                Exit While
            End If
            Dim b = one(0)
            If b = 10 Then Exit While ' LF
            If b = 13 Then Continue While ' CR
            If buffer.Length >= MaxMessageBytes Then Return Nothing
            buffer.WriteByte(b)
        End While
        Return Encoding.UTF8.GetString(buffer.ToArray())
    End Function

    Public Async Function WriteLineAsync(stream As Stream, payload As String, ct As CancellationToken) As Task
        Dim bytes = Encoding.UTF8.GetBytes(payload & vbLf)
        If bytes.Length > MaxMessageBytes Then Throw New InvalidOperationException("broker payload too large")
        Await stream.WriteAsync(bytes.AsMemory(0, bytes.Length), ct).ConfigureAwait(False)
        Await stream.FlushAsync(ct).ConfigureAwait(False)
    End Function
End Module

Public NotInheritable Class ExchangeSessionBrokerServer
    Implements IDisposable

    Private ReadOnly _pipeName As String
    Private ReadOnly _backend As IExchangeSessionBrokerBackend
    Private ReadOnly _cts As New CancellationTokenSource()
    Private ReadOnly _serverGate As New Object()
    Private _waitingServer As NamedPipeServerStream
    Private _acceptTask As Task
    Private _disposed As Integer

    Public Shared Function PipeNameFor(secretsDir As String) As String
        Return ExchangeSessionBrokerProtocol.PipeNameFor(secretsDir)
    End Function

    Public Sub New(secretsDir As String, backend As IExchangeSessionBrokerBackend)
        If String.IsNullOrWhiteSpace(secretsDir) Then Throw New ArgumentException("secretsDir is required", NameOf(secretsDir))
        If backend Is Nothing Then Throw New ArgumentNullException(NameOf(backend))
        _pipeName = ExchangeSessionBrokerProtocol.PipeNameFor(secretsDir)
        _backend = backend
        _acceptTask = Task.Run(AddressOf AcceptLoopAsync)
    End Sub

    Public ReadOnly Property PipeName As String
        Get
            Return _pipeName
        End Get
    End Property

    Private Async Function AcceptLoopAsync() As Task
        Dim ct = _cts.Token
        While Not ct.IsCancellationRequested AndAlso Volatile.Read(_disposed) = 0
            Dim server As NamedPipeServerStream = Nothing
            Dim delayAfterError = False
            Try
                server = New NamedPipeServerStream(
                    _pipeName,
                    PipeDirection.InOut,
                    NamedPipeServerStream.MaxAllowedServerInstances,
                    PipeTransmissionMode.Byte,
                    PipeOptions.Asynchronous Or PipeOptions.CurrentUserOnly)
                SyncLock _serverGate
                    If Volatile.Read(_disposed) <> 0 Then
                        server.Dispose()
                        Return
                    End If
                    _waitingServer = server
                End SyncLock
                Await server.WaitForConnectionAsync(ct).ConfigureAwait(False)
                SyncLock _serverGate
                    If Object.ReferenceEquals(_waitingServer, server) Then _waitingServer = Nothing
                End SyncLock
                Dim clientPipe = server
                server = Nothing
                Dim unused = Task.Run(Function() HandleClientAsync(clientPipe, ct))
            Catch ex As OperationCanceledException
                server?.Dispose()
                Return
            Catch ex As ObjectDisposedException
                server?.Dispose()
                If ct.IsCancellationRequested OrElse Volatile.Read(_disposed) <> 0 Then Return
            Catch ex As IOException
                server?.Dispose()
                If ct.IsCancellationRequested OrElse Volatile.Read(_disposed) <> 0 Then Return
                delayAfterError = True
            Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                server?.Dispose()
                If ct.IsCancellationRequested OrElse Volatile.Read(_disposed) <> 0 Then Return
                delayAfterError = True
            End Try
            If delayAfterError Then
                Try
                    Await Task.Delay(50, ct).ConfigureAwait(False)
                Catch
                    Return
                End Try
            End If
        End While
    End Function

    Private Async Function HandleClientAsync(pipe As NamedPipeServerStream, ct As CancellationToken) As Task
        Using pipe
            Try
                Dim line = Await ExchangeSessionBrokerProtocol.ReadBoundedLineAsync(pipe, ct).ConfigureAwait(False)
                If String.IsNullOrWhiteSpace(line) Then Return
                Dim req As BrokerWireRequest = Nothing
                Try
                    req = JsonSerializer.Deserialize(Of BrokerWireRequest)(line, ExchangeSessionBrokerProtocol.JsonOptions)
                Catch
                    req = Nothing
                End Try
                If req Is Nothing OrElse String.IsNullOrWhiteSpace(req.Op) Then
                    Await SendResponseAsync(pipe, ErrorResponse(BrokerCallOutcome.OperationError, "bad-request"), ct).ConfigureAwait(False)
                    Return
                End If
                Dim resp = Await DispatchAsync(req, ct).ConfigureAwait(False)
                Await SendResponseAsync(pipe, resp, ct).ConfigureAwait(False)
            Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                ' client disconnected, cancelled, or owner shutting down
            End Try
        End Using
    End Function

    Private Async Function DispatchAsync(req As BrokerWireRequest, ct As CancellationToken) As Task(Of BrokerWireResponse)
        Dim entryId = If(req.EntryId, "").Trim()
        Dim activeEntry = If(_backend.ActiveEntryId(), "").Trim()
        If entryId.Length = 0 OrElse activeEntry.Length = 0 OrElse Not String.Equals(entryId, activeEntry, StringComparison.Ordinal) Then
            Return ErrorResponse(BrokerCallOutcome.EntryMismatch, "entry-mismatch")
        End If
        If _backend.IsSessionReplaced(entryId) Then
            Return ErrorResponse(BrokerCallOutcome.SessionReplaced, "session-replaced")
        End If
        Dim timeoutMs = ExchangeSessionBrokerProtocol.ClampTimeout(req.TimeoutMs)
        Using callCts = CancellationTokenSource.CreateLinkedTokenSource(ct)
            callCts.CancelAfter(timeoutMs + 1000)
            Select Case req.Op
                Case ExchangeSessionBrokerProtocol.OpListDevices
                    Dim res = Await _backend.ListDevicesAsync(entryId, timeoutMs, callCts.Token).ConfigureAwait(False)
                    If res.Outcome <> BrokerCallOutcome.Ok Then
                        Return ErrorResponse(res.Outcome, res.ErrorMessage, res.SignInReason)
                    End If
                    Return New BrokerWireResponse With {
                        .Outcome = ExchangeSessionBrokerProtocol.OutcomeToWire(BrokerCallOutcome.Ok),
                        .Devices = If(res.Value, New List(Of ExchangeDeviceRow)()).Select(Function(r) New BrokerWireDeviceRow With {
                            .DeviceId = If(r.DeviceId, ""),
                            .Name = If(r.Name, ""),
                            .Product = If(r.Product, ""),
                            .Presence = If(r.Presence, ""),
                            .IsThisDevice = r.IsThisDevice,
                            .CanReceiveFiles = r.CanReceiveFiles
                        }).ToList()
                    }
                Case ExchangeSessionBrokerProtocol.OpListMyDevices
                    Dim res = Await _backend.ListMyDevicesAsync(entryId, timeoutMs, callCts.Token).ConfigureAwait(False)
                    If res.Outcome <> BrokerCallOutcome.Ok Then
                        Return ErrorResponse(res.Outcome, res.ErrorMessage, res.SignInReason)
                    End If
                    Return New BrokerWireResponse With {
                        .Outcome = ExchangeSessionBrokerProtocol.OutcomeToWire(BrokerCallOutcome.Ok),
                        .MyDevices = If(res.Value, Array.Empty(Of ExchangeCircleDeviceInfo)()).Select(Function(d) New BrokerWireCircleDevice With {
                            .DeviceId = If(d.DeviceId, ""),
                            .Name = If(d.Name, ""),
                            .Product = If(d.Product, ""),
                            .Presence = If(d.Presence, ""),
                            .IsThisDevice = d.IsThisDevice,
                            .Status = CInt(d.Status),
                            .IsLinked = d.IsLinked,
                            .RequiresUpdate = d.RequiresUpdate,
                            .CanReceiveFiles = d.CanReceiveFiles,
                            .CircleEpoch = d.CircleEpoch
                        }).ToList()
                    }
                Case ExchangeSessionBrokerProtocol.OpGetCircleHealth
                    Dim res = Await _backend.GetCircleHealthAsync(entryId, timeoutMs, callCts.Token).ConfigureAwait(False)
                    If res.Outcome <> BrokerCallOutcome.Ok OrElse res.Value Is Nothing Then
                        Return ErrorResponse(If(res.Outcome = BrokerCallOutcome.Ok, BrokerCallOutcome.Unreachable, res.Outcome), res.ErrorMessage, res.SignInReason)
                    End If
                    Dim h = res.Value
                    Return New BrokerWireResponse With {
                        .Outcome = ExchangeSessionBrokerProtocol.OutcomeToWire(BrokerCallOutcome.Ok),
                        .CircleHealth = New BrokerWireCircleHealth With {
                            .EntryId = If(h.EntryId, ""),
                            .IsCircleActive = h.IsCircleActive,
                            .IsBehind = h.IsBehind,
                            .ShowRelinkNote = h.ShowRelinkNote,
                            .MayGiveSecret = h.MayGiveSecret,
                            .LocalEpoch = h.LocalEpoch,
                            .HighestPeerEpoch = h.HighestPeerEpoch,
                            .VerifiedPeersAtLocalEpoch = h.VerifiedPeersAtLocalEpoch
                        }
                    }
                Case ExchangeSessionBrokerProtocol.OpListResources
                    Dim res = Await _backend.ListResourcesAsync(entryId, timeoutMs, callCts.Token).ConfigureAwait(False)
                    If res.Outcome <> BrokerCallOutcome.Ok Then
                        Return ErrorResponse(res.Outcome, res.ErrorMessage, res.SignInReason)
                    End If
                    Return New BrokerWireResponse With {
                        .Outcome = ExchangeSessionBrokerProtocol.OutcomeToWire(BrokerCallOutcome.Ok),
                        .Resources = If(res.Value, New List(Of DeviceFolder)()).Select(Function(f) New BrokerWireResource With {
                            .ResourceId = If(f.ResourceId, ""),
                            .DeviceId = If(f.DeviceId, ""),
                            .DeviceName = If(f.DeviceName, ""),
                            .Name = If(f.Name, ""),
                            .IsOnline = f.IsOnline,
                            .RequiresPin = f.RequiresPin,
                            .CanOpen = f.CanOpen,
                            .RecycleBin = f.RecycleBin,
                            .Drive = If(f.Drive Is Nothing, Nothing, New BrokerWireResourceDrive With {
                                .Letter = If(f.Drive.Letter, ""),
                                .VolumeLabel = If(f.Drive.VolumeLabel, ""),
                                .DriveType = If(f.Drive.DriveType, ""),
                                .FreeBytes = f.Drive.FreeBytes,
                                .TotalBytes = f.Drive.TotalBytes
                            })
                        }).ToList()
                    }
                Case ExchangeSessionBrokerProtocol.OpGetResourceAccess
                    Dim resourceId = If(req.ResourceId, "").Trim()
                    If resourceId.Length = 0 Then Return ErrorResponse(BrokerCallOutcome.OperationError, "missing-resource")
                    Dim res = Await _backend.GetResourceAccessAsync(entryId, resourceId, timeoutMs, callCts.Token).ConfigureAwait(False)
                    If res.Outcome <> BrokerCallOutcome.Ok OrElse res.Value Is Nothing Then
                        Return ErrorResponse(If(res.Outcome = BrokerCallOutcome.Ok, BrokerCallOutcome.Unreachable, res.Outcome), res.ErrorMessage, res.SignInReason)
                    End If
                    Dim a = res.Value
                    Return New BrokerWireResponse With {
                        .Outcome = ExchangeSessionBrokerProtocol.OutcomeToWire(BrokerCallOutcome.Ok),
                        .Access = New BrokerWireAccess With {
                            .Hosts = If(a.Hosts, Array.Empty(Of String)()).ToList(),
                            .Port = a.Port,
                            .Username = If(a.Username, ""),
                            .Password = If(a.Password, ""),
                            .Fingerprint = If(a.Fingerprint, ""),
                            .RootPath = If(String.IsNullOrEmpty(a.RootPath), "/", a.RootPath),
                            .RequiresPin = a.RequiresPin
                        }
                    }
                Case Else
                    Return ErrorResponse(BrokerCallOutcome.OperationError, "unknown-op")
            End Select
        End Using
    End Function

    Private Shared Function ErrorResponse(outcome As BrokerCallOutcome, errorMessage As String,
                                          Optional signInReason As ExchangeKitSignInRequiredReason? = Nothing) As BrokerWireResponse
        Return New BrokerWireResponse With {
            .Outcome = ExchangeSessionBrokerProtocol.OutcomeToWire(outcome),
            .ErrorMessage = If(errorMessage, ""),
            .SignInReason = If(signInReason.HasValue, signInReason.Value.ToString(), "")
        }
    End Function

    Private Shared Function SendResponseAsync(pipe As NamedPipeServerStream, response As BrokerWireResponse, ct As CancellationToken) As Task
        Dim json = JsonSerializer.Serialize(response, ExchangeSessionBrokerProtocol.JsonOptions)
        Return ExchangeSessionBrokerProtocol.WriteLineAsync(pipe, json, ct)
    End Function

    Public Overrides Function ToString() As String
        Return "ExchangeSessionBrokerServer"
    End Function

    Public Sub Dispose() Implements IDisposable.Dispose
        If Interlocked.Exchange(_disposed, 1) <> 0 Then Return
        Try
            _cts.Cancel()
        Catch
        End Try
        Dim waiting As NamedPipeServerStream = Nothing
        SyncLock _serverGate
            waiting = _waitingServer
            _waitingServer = Nothing
        End SyncLock
        Try
            waiting?.Dispose()
        Catch
        End Try
        Try
            If _acceptTask IsNot Nothing Then _acceptTask.Wait(300)
        Catch
        End Try
        _cts.Dispose()
    End Sub
End Class

Public NotInheritable Class ExchangeSessionBrokerClient
    Public Const DefaultConnectTimeoutMs As Integer = 350

    Public Shared Async Function ListDevicesAsync(secretsDir As String, entryId As String, timeoutMs As Integer,
                                                  Optional ct As CancellationToken = Nothing) As Task(Of BrokerCallResult(Of List(Of ExchangeDeviceRow)))
        Dim resp = Await SendAsync(secretsDir, New BrokerWireRequest With {
            .Op = ExchangeSessionBrokerProtocol.OpListDevices,
            .EntryId = If(entryId, ""),
            .TimeoutMs = ExchangeSessionBrokerProtocol.ClampTimeout(timeoutMs)
        }, timeoutMs, ct).ConfigureAwait(False)
        Dim outcome = ExchangeSessionBrokerProtocol.WireToOutcome(resp.Outcome)
        If outcome <> BrokerCallOutcome.Ok Then
            Return BrokerCallResult(Of List(Of ExchangeDeviceRow)).Failed(
                outcome, resp.ErrorMessage, If(outcome = BrokerCallOutcome.SignInRequired, ExchangeSessionBrokerProtocol.ParseSignInReason(resp.SignInReason), Nothing))
        End If
        Dim rows = If(resp.Devices, New List(Of BrokerWireDeviceRow)()).Select(Function(r) New ExchangeDeviceRow With {
            .DeviceId = If(r.DeviceId, ""),
            .Name = If(r.Name, ""),
            .Product = If(r.Product, ""),
            .Presence = If(r.Presence, ""),
            .IsThisDevice = r.IsThisDevice,
            .CanReceiveFiles = r.CanReceiveFiles
        }).ToList()
        Return BrokerCallResult(Of List(Of ExchangeDeviceRow)).Succeeded(rows)
    End Function

    Public Shared Async Function ListMyDevicesAsync(secretsDir As String, entryId As String, timeoutMs As Integer,
                                                    Optional ct As CancellationToken = Nothing) As Task(Of BrokerCallResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)))
        Dim resp = Await SendAsync(secretsDir, New BrokerWireRequest With {
            .Op = ExchangeSessionBrokerProtocol.OpListMyDevices,
            .EntryId = If(entryId, ""),
            .TimeoutMs = ExchangeSessionBrokerProtocol.ClampTimeout(timeoutMs)
        }, timeoutMs, ct).ConfigureAwait(False)
        Dim outcome = ExchangeSessionBrokerProtocol.WireToOutcome(resp.Outcome)
        If outcome <> BrokerCallOutcome.Ok Then
            Return BrokerCallResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)).Failed(
                outcome, resp.ErrorMessage, If(outcome = BrokerCallOutcome.SignInRequired, ExchangeSessionBrokerProtocol.ParseSignInReason(resp.SignInReason), Nothing))
        End If
        Dim rows As IReadOnlyList(Of ExchangeCircleDeviceInfo) = If(resp.MyDevices, New List(Of BrokerWireCircleDevice)()).Select(Function(d) New ExchangeCircleDeviceInfo With {
            .DeviceId = If(d.DeviceId, ""),
            .Name = If(d.Name, ""),
            .Product = If(d.Product, ""),
            .Presence = If(d.Presence, ""),
            .IsThisDevice = d.IsThisDevice,
            .Status = CType(d.Status, ExchangeKitMyDeviceStatus),
            .IsLinked = d.IsLinked,
            .RequiresUpdate = d.RequiresUpdate,
            .CanReceiveFiles = d.CanReceiveFiles,
            .CircleEpoch = d.CircleEpoch
        }).ToList()
        Return BrokerCallResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)).Succeeded(rows)
    End Function

    Public Shared Async Function GetCircleHealthAsync(secretsDir As String, entryId As String, timeoutMs As Integer,
                                                      Optional ct As CancellationToken = Nothing) As Task(Of BrokerCallResult(Of ExchangeCircleHealthInfo))
        Dim resp = Await SendAsync(secretsDir, New BrokerWireRequest With {
            .Op = ExchangeSessionBrokerProtocol.OpGetCircleHealth,
            .EntryId = If(entryId, ""),
            .TimeoutMs = ExchangeSessionBrokerProtocol.ClampTimeout(timeoutMs)
        }, timeoutMs, ct).ConfigureAwait(False)
        Dim outcome = ExchangeSessionBrokerProtocol.WireToOutcome(resp.Outcome)
        If outcome <> BrokerCallOutcome.Ok Then
            Return BrokerCallResult(Of ExchangeCircleHealthInfo).Failed(
                outcome, resp.ErrorMessage, If(outcome = BrokerCallOutcome.SignInRequired, ExchangeSessionBrokerProtocol.ParseSignInReason(resp.SignInReason), Nothing))
        End If
        Dim h = resp.CircleHealth
        If h Is Nothing Then
            Return BrokerCallResult(Of ExchangeCircleHealthInfo).Failed(BrokerCallOutcome.Unreachable, "missing-health")
        End If
        Return BrokerCallResult(Of ExchangeCircleHealthInfo).Succeeded(New ExchangeCircleHealthInfo With {
            .EntryId = If(h.EntryId, ""),
            .IsCircleActive = h.IsCircleActive,
            .IsBehind = h.IsBehind,
            .ShowRelinkNote = h.ShowRelinkNote,
            .MayGiveSecret = h.MayGiveSecret,
            .LocalEpoch = h.LocalEpoch,
            .HighestPeerEpoch = h.HighestPeerEpoch,
            .VerifiedPeersAtLocalEpoch = h.VerifiedPeersAtLocalEpoch
        })
    End Function

    Public Shared Async Function ListResourcesAsync(secretsDir As String, entryId As String, timeoutMs As Integer,
                                                    Optional ct As CancellationToken = Nothing) As Task(Of BrokerCallResult(Of List(Of DeviceFolder)))
        Dim resp = Await SendAsync(secretsDir, New BrokerWireRequest With {
            .Op = ExchangeSessionBrokerProtocol.OpListResources,
            .EntryId = If(entryId, ""),
            .TimeoutMs = ExchangeSessionBrokerProtocol.ClampTimeout(timeoutMs)
        }, timeoutMs, ct).ConfigureAwait(False)
        Dim outcome = ExchangeSessionBrokerProtocol.WireToOutcome(resp.Outcome)
        If outcome <> BrokerCallOutcome.Ok Then
            Return BrokerCallResult(Of List(Of DeviceFolder)).Failed(
                outcome, resp.ErrorMessage, If(outcome = BrokerCallOutcome.SignInRequired, ExchangeSessionBrokerProtocol.ParseSignInReason(resp.SignInReason), Nothing))
        End If
        Dim rows = If(resp.Resources, New List(Of BrokerWireResource)()).Select(Function(f) New DeviceFolder With {
            .ResourceId = If(f.ResourceId, ""),
            .DeviceId = If(f.DeviceId, ""),
            .DeviceName = If(f.DeviceName, ""),
            .Name = If(f.Name, ""),
            .IsOnline = f.IsOnline,
            .RequiresPin = f.RequiresPin,
            .CanOpen = f.CanOpen,
            .RecycleBin = f.RecycleBin,
            .Drive = If(f.Drive Is Nothing, Nothing, New ExchangeKitResourceDrive(
                If(f.Drive.Letter, ""),
                If(f.Drive.VolumeLabel, ""),
                If(f.Drive.DriveType, ""),
                f.Drive.FreeBytes,
                f.Drive.TotalBytes))
        }).ToList()
        Return BrokerCallResult(Of List(Of DeviceFolder)).Succeeded(rows)
    End Function

    Public Shared Async Function GetResourceAccessAsync(secretsDir As String, entryId As String, resourceId As String, timeoutMs As Integer,
                                                        Optional ct As CancellationToken = Nothing) As Task(Of BrokerCallResult(Of DeviceFolderAccess))
        Dim resp = Await SendAsync(secretsDir, New BrokerWireRequest With {
            .Op = ExchangeSessionBrokerProtocol.OpGetResourceAccess,
            .EntryId = If(entryId, ""),
            .ResourceId = If(resourceId, ""),
            .TimeoutMs = ExchangeSessionBrokerProtocol.ClampTimeout(timeoutMs)
        }, timeoutMs, ct).ConfigureAwait(False)
        Dim outcome = ExchangeSessionBrokerProtocol.WireToOutcome(resp.Outcome)
        If outcome <> BrokerCallOutcome.Ok Then
            Return BrokerCallResult(Of DeviceFolderAccess).Failed(
                outcome, resp.ErrorMessage, If(outcome = BrokerCallOutcome.SignInRequired, ExchangeSessionBrokerProtocol.ParseSignInReason(resp.SignInReason), Nothing))
        End If
        If resp.Access Is Nothing Then
            Return BrokerCallResult(Of DeviceFolderAccess).Failed(BrokerCallOutcome.Unreachable, "missing-access")
        End If
        Dim access As New DeviceFolderAccess With {
            .Hosts = If(resp.Access.Hosts, New List(Of String)()),
            .Port = resp.Access.Port,
            .Username = If(resp.Access.Username, ""),
            .Password = If(resp.Access.Password, ""),
            .Fingerprint = If(resp.Access.Fingerprint, ""),
            .RootPath = If(String.IsNullOrEmpty(resp.Access.RootPath), "/", resp.Access.RootPath),
            .RequiresPin = resp.Access.RequiresPin
        }
        Return BrokerCallResult(Of DeviceFolderAccess).Succeeded(access)
    End Function

    Private Shared Async Function SendAsync(secretsDir As String, req As BrokerWireRequest, timeoutMs As Integer,
                                            ct As CancellationToken) As Task(Of BrokerWireResponse)
        If String.IsNullOrWhiteSpace(secretsDir) Then
            Return New BrokerWireResponse With {.Outcome = ExchangeSessionBrokerProtocol.OutcomeToWire(BrokerCallOutcome.OwnerUnavailable)}
        End If
        Dim pipeName = ExchangeSessionBrokerProtocol.PipeNameFor(secretsDir)
        Using pipe As New NamedPipeClientStream(".", pipeName, PipeDirection.InOut, PipeOptions.Asynchronous Or PipeOptions.CurrentUserOnly)
            Try
                Using connectCts = CancellationTokenSource.CreateLinkedTokenSource(ct)
                    connectCts.CancelAfter(DefaultConnectTimeoutMs)
                    Await pipe.ConnectAsync(connectCts.Token).ConfigureAwait(False)
                End Using
            Catch ex As OperationCanceledException When ct.IsCancellationRequested
                Throw
            Catch ex As Exception When TypeOf ex Is TimeoutException OrElse TypeOf ex Is IOException OrElse
                                       TypeOf ex Is UnauthorizedAccessException OrElse TypeOf ex Is OperationCanceledException
                Return New BrokerWireResponse With {.Outcome = ExchangeSessionBrokerProtocol.OutcomeToWire(BrokerCallOutcome.OwnerUnavailable)}
            End Try
            Try
                Using readCts = CancellationTokenSource.CreateLinkedTokenSource(ct)
                    readCts.CancelAfter(ExchangeSessionBrokerProtocol.ClampTimeout(timeoutMs) + 2000)
                    Dim payload = JsonSerializer.Serialize(req, ExchangeSessionBrokerProtocol.JsonOptions)
                    Await ExchangeSessionBrokerProtocol.WriteLineAsync(pipe, payload, readCts.Token).ConfigureAwait(False)
                    Dim line = Await ExchangeSessionBrokerProtocol.ReadBoundedLineAsync(pipe, readCts.Token).ConfigureAwait(False)
                    If String.IsNullOrWhiteSpace(line) Then
                        Return New BrokerWireResponse With {.Outcome = ExchangeSessionBrokerProtocol.OutcomeToWire(BrokerCallOutcome.OwnerUnavailable)}
                    End If
                    Dim parsed = JsonSerializer.Deserialize(Of BrokerWireResponse)(line, ExchangeSessionBrokerProtocol.JsonOptions)
                    If parsed Is Nothing Then
                        Return New BrokerWireResponse With {.Outcome = ExchangeSessionBrokerProtocol.OutcomeToWire(BrokerCallOutcome.OwnerUnavailable)}
                    End If
                    Return parsed
                End Using
            Catch ex As OperationCanceledException When ct.IsCancellationRequested
                Throw
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is EndOfStreamException OrElse
                                       TypeOf ex Is ObjectDisposedException
                Return New BrokerWireResponse With {.Outcome = ExchangeSessionBrokerProtocol.OutcomeToWire(BrokerCallOutcome.OwnerUnavailable)}
            Catch ex As OperationCanceledException
                Return New BrokerWireResponse With {.Outcome = ExchangeSessionBrokerProtocol.OutcomeToWire(BrokerCallOutcome.Unreachable), .ErrorMessage = "timeout"}
            Catch ex As JsonException
                Return New BrokerWireResponse With {.Outcome = ExchangeSessionBrokerProtocol.OutcomeToWire(BrokerCallOutcome.Unreachable), .ErrorMessage = "bad-response"}
            End Try
        End Using
    End Function
End Class

Friend NotInheritable Class DefaultExchangeSessionBrokerBackend
    Implements IExchangeSessionBrokerBackend

    Public Function ActiveEntryId() As String Implements IExchangeSessionBrokerBackend.ActiveEntryId
        If CommanderExchange.State() <> ExchangeState.SignedIn Then Return ""
        Dim e = CommanderExchange.Entry()
        Return If(e Is Nothing OrElse String.IsNullOrEmpty(e.EntryId), "", e.EntryId)
    End Function

    Public Function IsSessionReplaced(entryId As String) As Boolean Implements IExchangeSessionBrokerBackend.IsSessionReplaced
        Return CommanderExchange.IsSessionReplacedFor(entryId)
    End Function

    Public Async Function ListDevicesAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of BrokerCallResult(Of List(Of ExchangeDeviceRow))) Implements IExchangeSessionBrokerBackend.ListDevicesAsync
        Try
            Dim rows = Await CommanderExchange.Client().ListDevicesAsync(entryId, timeoutMs, ct).ConfigureAwait(False)
            Return BrokerCallResult(Of List(Of ExchangeDeviceRow)).Succeeded(CommanderExchange.Ordered(rows.Select(AddressOf CommanderExchange.RowOf)))
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Return BrokerCallResult(Of List(Of ExchangeDeviceRow)).Failed(BrokerCallOutcome.SignInRequired, ex.Reason.ToString(), ex.Reason)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is InvalidOperationException OrElse
                                   TypeOf ex Is OperationCanceledException OrElse TypeOf ex Is TimeoutException OrElse
                                   TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is ArgumentException
            If CommanderExchange.IsSessionReplacedFor(entryId) Then
                Return BrokerCallResult(Of List(Of ExchangeDeviceRow)).Failed(BrokerCallOutcome.SessionReplaced, "session-replaced")
            End If
            Return BrokerCallResult(Of List(Of ExchangeDeviceRow)).Failed(BrokerCallOutcome.Unreachable, ex.Message)
        End Try
    End Function

    Public Async Function ListMyDevicesAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of BrokerCallResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo))) Implements IExchangeSessionBrokerBackend.ListMyDevicesAsync
        Try
            Dim rows = Await CommanderExchange.Client().ListMyDevicesAsync(entryId, timeoutMs, ct).ConfigureAwait(False)
            If rows Is Nothing OrElse rows.Count = 0 Then
                If CommanderExchange.IsSessionReplacedFor(entryId) Then
                    Return BrokerCallResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)).Failed(BrokerCallOutcome.SessionReplaced, "session-replaced")
                End If
                Return BrokerCallResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)).Failed(BrokerCallOutcome.Unreachable, "empty-device-list")
            End If
            Dim mapped As New List(Of ExchangeCircleDeviceInfo)(rows.Count)
            For Each item In rows
                Dim info = ExchangeCircleDeviceInfo.FromKit(item)
                If info IsNot Nothing Then mapped.Add(info)
            Next
            Return BrokerCallResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)).Succeeded(mapped)
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Return BrokerCallResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)).Failed(BrokerCallOutcome.SignInRequired, ex.Reason.ToString(), ex.Reason)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is InvalidOperationException OrElse
                                   TypeOf ex Is OperationCanceledException OrElse TypeOf ex Is TimeoutException OrElse
                                   TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is ArgumentException
            If CommanderExchange.IsSessionReplacedFor(entryId) Then
                Return BrokerCallResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)).Failed(BrokerCallOutcome.SessionReplaced, "session-replaced")
            End If
            Return BrokerCallResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)).Failed(BrokerCallOutcome.Unreachable, ex.Message)
        End Try
    End Function

    Public Async Function GetCircleHealthAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of BrokerCallResult(Of ExchangeCircleHealthInfo)) Implements IExchangeSessionBrokerBackend.GetCircleHealthAsync
        Try
            Dim health = Await CommanderExchange.Client().GetCircleHealthAsync(entryId, timeoutMs, ct).ConfigureAwait(False)
            Return BrokerCallResult(Of ExchangeCircleHealthInfo).Succeeded(ExchangeCircleHealthInfo.FromKit(health))
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Return BrokerCallResult(Of ExchangeCircleHealthInfo).Failed(BrokerCallOutcome.SignInRequired, ex.Reason.ToString(), ex.Reason)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is InvalidOperationException OrElse
                                   TypeOf ex Is OperationCanceledException OrElse TypeOf ex Is TimeoutException OrElse
                                   TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is ArgumentException
            If CommanderExchange.IsSessionReplacedFor(entryId) Then
                Return BrokerCallResult(Of ExchangeCircleHealthInfo).Failed(BrokerCallOutcome.SessionReplaced, "session-replaced")
            End If
            Return BrokerCallResult(Of ExchangeCircleHealthInfo).Failed(BrokerCallOutcome.Unreachable, ex.Message)
        End Try
    End Function

    Public Async Function ListResourcesAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of BrokerCallResult(Of List(Of DeviceFolder))) Implements IExchangeSessionBrokerBackend.ListResourcesAsync
        Dim e = CommanderExchange.Entry()
        If e Is Nothing OrElse e.NeedsSignIn OrElse Not String.Equals(e.EntryId, entryId, StringComparison.Ordinal) Then
            Return BrokerCallResult(Of List(Of DeviceFolder)).Failed(BrokerCallOutcome.EntryMismatch, "entry-mismatch")
        End If
        Try
            Dim rows = Await CommanderExchange.Client().ListResourcesAsync(entryId, timeoutMs, ct).ConfigureAwait(False)
            Dim list = rows.Where(Function(r) r.DeviceId <> e.DeviceId).Select(AddressOf DeviceFolder.FromKit).ToList()
            Return BrokerCallResult(Of List(Of DeviceFolder)).Succeeded(list)
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Return BrokerCallResult(Of List(Of DeviceFolder)).Failed(BrokerCallOutcome.SignInRequired, ex.Reason.ToString(), ex.Reason)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is InvalidOperationException OrElse
                                   TypeOf ex Is OperationCanceledException OrElse TypeOf ex Is TimeoutException OrElse
                                   TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is ArgumentException
            If CommanderExchange.IsSessionReplacedFor(entryId) Then
                Return BrokerCallResult(Of List(Of DeviceFolder)).Failed(BrokerCallOutcome.SessionReplaced, "session-replaced")
            End If
            Return BrokerCallResult(Of List(Of DeviceFolder)).Failed(BrokerCallOutcome.Unreachable, ex.Message)
        End Try
    End Function

    Public Async Function GetResourceAccessAsync(entryId As String, resourceId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of BrokerCallResult(Of DeviceFolderAccess)) Implements IExchangeSessionBrokerBackend.GetResourceAccessAsync
        Try
            Dim access = Await CommanderExchange.Client().GetResourceAccessAsync(entryId, resourceId, timeoutMs, ct).ConfigureAwait(False)
            Return BrokerCallResult(Of DeviceFolderAccess).Succeeded(DeviceFolderAccess.FromKit(access))
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Return BrokerCallResult(Of DeviceFolderAccess).Failed(BrokerCallOutcome.SignInRequired, ex.Reason.ToString(), ex.Reason)
        Catch ex As InvalidOperationException
            If CommanderExchange.IsSessionReplacedFor(entryId) Then
                Return BrokerCallResult(Of DeviceFolderAccess).Failed(BrokerCallOutcome.SessionReplaced, "session-replaced")
            End If
            Return BrokerCallResult(Of DeviceFolderAccess).Failed(BrokerCallOutcome.OperationError, ex.Message)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is OperationCanceledException OrElse
                                   TypeOf ex Is TimeoutException OrElse TypeOf ex Is Net.Sockets.SocketException
            If CommanderExchange.IsSessionReplacedFor(entryId) Then
                Return BrokerCallResult(Of DeviceFolderAccess).Failed(BrokerCallOutcome.SessionReplaced, "session-replaced")
            End If
            Return BrokerCallResult(Of DeviceFolderAccess).Failed(BrokerCallOutcome.Unreachable, ex.Message)
        End Try
    End Function
End Class
