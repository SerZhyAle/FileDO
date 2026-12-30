Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Security.Cryptography
Imports System.Text
Imports System.Threading

' FileDO Commander as a device of its own on the device exchange (FILEDO-0451, DEVICE-EXCHANGE 1.37 section 61).
' The client is the exchange kit lifted out of FMS_Win (Sza.ExchangeKit, vendored and pinned by hash), so no
' FMS_Win is needed on this PC. Commander only signs in to an account that exists (item IC: no registration),
' declares the product "filedo-windows" with the roles of item IB that need no switch (resource-consumer,
' file-inbox, clipboard; resource-producer only while publishing is on, ExchangePublish), and keeps the device id and
' its token in the kit's DPAPI-protected store of this PC: %LOCALAPPDATA%\FileDO\Commander\exchange and the HKCU key
' below - never the settings folder, which may be carried to another PC, and never a log.

' One device of the account as Commander shows it (built from the kit's device, or by the self-test).
Public NotInheritable Class ExchangeDeviceRow
    Public Property DeviceId As String = ""
    Public Property Name As String = ""
    Public Property Product As String = ""
    Public Property Presence As String = ""
    Public Property IsThisDevice As Boolean
    Public Property CanReceiveFiles As Boolean

    Public ReadOnly Property IsOnline As Boolean
        Get
            Return String.Equals(Presence, "online", StringComparison.Ordinal)
        End Get
    End Property
End Class

' Where the account stands on this PC.
Public Enum ExchangeState
    SignedOut = 0
    SignedIn = 1
    ' A call found the sign-in no longer works (revoked, token refused, the server's key changed).
    AsksAgain = 2
End Enum

' The answer of one device-list read.
Public NotInheritable Class ExchangeDeviceList
    Public Property Rows As New List(Of ExchangeDeviceRow)()
    Public Property AsksAgain As ExchangeKitSignInRequiredReason?
    ' True when the list could not be read for another reason (no connection, time-out).
    Public Property Unreachable As Boolean
    ' True when the failure was caused by another copy of the program holding this device's connection.
    Public Property SessionReplaced As Boolean
End Class

' Outcome of a guarded sign-in attempt that may reuse an enrollment completed by a concurrent caller (FILEDO-1903).
Public NotInheritable Class CommanderSignInAttempt
    Public Property Result As ExchangeKitSignInResult
    Public Property ReusedExisting As Boolean

    Public ReadOnly Property Succeeded As Boolean
        Get
            Return ReusedExisting OrElse (Result IsNot Nothing AndAlso Result.Outcome = ExchangeKitSignInOutcome.Added)
        End Get
    End Property
End Class

Public NotInheritable Class CommanderExchange

    ' Item IA: the product value; item IB: the roles that need no switch.
    Public Const Product As String = "filedo-windows"
    Public Shared ReadOnly Roles As String() = {"resource-consumer", "file-inbox", "clipboard"}
    Public Const RegistryKeyPath As String = "Software\FileDO\Commander\Exchange"
    Public Const ListTimeoutMs As Integer = 15000

    ' The self-test points the kit at a scratch registry key and folder before the first use.
    Friend Shared Property PlacesForTest As Tuple(Of String, String)

    Private Shared _client As ExchangeKitClient
    Private Shared _host As ExchangeKitHost
    Private Shared ReadOnly _gate As New Object()
    Private Shared _lastRows As New List(Of ExchangeDeviceRow)()
    Private Shared _asksAgain As ExchangeKitSignInRequiredReason?
    Private Shared _lastRead As DateTime = DateTime.MinValue
    Private Shared _reading As Boolean
    Private Shared _unreachable As Boolean
    Private Shared _replaced As Boolean
    Private Shared _replacedEntryId As String = ""
    Private Shared _lastConnectionState As ExchangeKitConnectionState = ExchangeKitConnectionState.Stopped
    Private Shared _refreshPending As Boolean

    ' True when the last read could not reach the devices (the menu says so instead of "reading").
    Public Shared ReadOnly Property LastUnreachable As Boolean
        Get
            Return _unreachable
        End Get
    End Property

    ' Raised (on any thread) when the device list or the sign-in changed.
    Public Shared Event Changed As EventHandler

    ' Raised (on any thread) when the control stream becomes Online (including recovery from session-replaced).
    Public Shared Event ConnectionOnline As EventHandler

    ' Raised (off the UI thread) when the server announces arriving files on the live connection.
    Public Shared Event FilesArriving As EventHandler(Of ExchangeKitFilesArrivingEventArgs)

    ' The kit's protected per-PC folder for the device key and the token.
    Public Shared Function SecretsDirectory() As String
        If PlacesForTest IsNot Nothing Then Return PlacesForTest.Item2
        Dim appData = CommanderAppData.OverrideDir()
        If appData IsNot Nothing Then Return Path.Combine(appData, "Commander", "exchange")
        Return DefaultSecretsDirectory()
    End Function

    Public Shared Function DefaultSecretsDirectory() As String
        Return Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "FileDO", "Commander", "exchange")
    End Function

    Private Const AppDataRegistryKeyPrefix As String = "Software\FileDO\Commander\ExchangeAppData-"

    Public Shared Function RegistryKey() As String
        If PlacesForTest IsNot Nothing Then Return PlacesForTest.Item1
        Dim appData = CommanderAppData.OverrideDir()
        If appData IsNot Nothing Then Return AppDataRegistryKey(appData)
        Return RegistryKeyPath
    End Function

    ' Deterministic sibling HKCU subkey (never under Exchange\) so redirected runs never create or mutate the live key.
    Private Shared Function AppDataRegistryKey(appDataDir As String) As String
        Dim normalized = appDataDir.TrimEnd("\"c, "/"c).ToUpperInvariant()
        Dim digest = Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes(normalized))).Substring(0, 16)
        Return AppDataRegistryKeyPrefix & digest
    End Function

    ' The host values handed to the kit (pure: the self-test reads them). DriveConfig is the build's Google Drive
    ' client pair (FILEDO-0570), Nothing in a build without one. offering replaces the question whether folders are open.
    Public Shared Function HostValues(Optional offering As Boolean? = Nothing) As ExchangeKitHost
        Return New ExchangeKitHost With {.Product = Product, .Roles = ExchangePublish.RolesFor(ExchangePublish.IsOn() OrElse If(offering, ExchangeOffered.IsOfferingNow())), .RegistryKeyPath = RegistryKey(),
                                         .SecretsDirectory = SecretsDirectory(), .DriveConfig = CommanderDrive.ClientConfig()}
    End Function

    ' True when the secret store lies outside the settings folder (item IC).
    Public Shared Function IsApartFrom(settingsFolder As String, secretsFolder As String) As Boolean
        If String.IsNullOrEmpty(settingsFolder) OrElse String.IsNullOrEmpty(secretsFolder) Then Return False
        Dim a = Path.GetFullPath(settingsFolder).TrimEnd("\"c) & "\"
        Dim b = Path.GetFullPath(secretsFolder).TrimEnd("\"c) & "\"
        Return Not b.StartsWith(a, StringComparison.OrdinalIgnoreCase) AndAlso Not a.StartsWith(b, StringComparison.OrdinalIgnoreCase)
    End Function

    ' The process-wide kit client, made on first use (the kit keeps one host per process).
    Public Shared Function Client() As ExchangeKitClient
        SyncLock _gate
            If _client Is Nothing Then
                ' Whether folders are open depends on the sign-in, which this client answers: asked before the client
                ' stands, it would call this function again without end (FILEDO-2063).
                _host = HostValues(offering:=False)
                _client = New ExchangeKitClient(_host)
                AddHandler _client.ConnectionStateChanged, AddressOf OnConnectionState
                AddHandler _client.FilesArriving, AddressOf OnFilesArriving
                RefreshRoles()
            End If
            Return _client
        End SyncLock
    End Function

    ' The kit reads the host's roles at each hello: the publishing switch changes them in place.
    Friend Shared Sub RefreshRoles()
        SyncLock _gate
            If _host IsNot Nothing Then _host.Roles = ExchangePublish.RolesFor(ExchangePublish.IsOn() OrElse ExchangeOffered.IsOfferingNow())
        End SyncLock
    End Sub

    ' True while another copy of the program holds this device's connection (DEVICE-EXCHANGE item IK).
    Public Shared ReadOnly Property SessionReplaced As Boolean
        Get
            Return _replaced
        End Get
    End Property

    ' True when the active signed-in entry is currently replaced by another copy.
    Public Shared Function IsSessionReplacedFor(entryId As String) As Boolean
        If String.IsNullOrEmpty(entryId) Then Return False
        If State() <> ExchangeState.SignedIn Then Return False
        Dim current = Entry()
        If current Is Nothing OrElse Not String.Equals(current.EntryId, entryId, StringComparison.Ordinal) Then Return False
        Dim client As ExchangeKitClient = Nothing
        SyncLock _gate
            If _replaced AndAlso (String.IsNullOrEmpty(_replacedEntryId) OrElse String.Equals(_replacedEntryId, entryId, StringComparison.Ordinal)) Then
                Return True
            End If
            client = _client
        End SyncLock
        If client IsNot Nothing Then
            Dim st = client.GetConnectionState(entryId)
            If st IsNot Nothing AndAlso String.Equals(st.ReasonCode, "session-replaced", StringComparison.Ordinal) Then
                Return True
            End If
        End If
        Return False
    End Function

    Friend Shared Sub ClearSessionReplacedForRestart()
        Dim changed = False
        SyncLock _gate
            If _replaced OrElse _replacedEntryId.Length > 0 Then
                _replaced = False
                _replacedEntryId = ""
                changed = True
            End If
        End SyncLock
        If changed Then RaiseEvent Changed(Nothing, EventArgs.Empty)
    End Sub

    ' The retry after a replaced session passes through Connecting, so that state keeps the answer it found (pure:
    ' the self-test reads it).
    Friend Shared Function ReplacedAfter(wasReplaced As Boolean, state As ExchangeKitConnectionState, reasonCode As String) As Boolean
        If String.Equals(reasonCode, "session-replaced", StringComparison.Ordinal) Then Return True
        Return wasReplaced AndAlso state = ExchangeKitConnectionState.Connecting
    End Function

    Private Shared Sub OnConnectionState(sender As Object, e As ExchangeKitConnectionStateChangedEventArgs)
        If e Is Nothing OrElse e.Status Is Nothing Then Return
        Dim currentEntry = If(Entry()?.EntryId, "")
        Dim notifyChanged = False
        Dim notifyOnline = False
        SyncLock _gate
            If String.IsNullOrEmpty(currentEntry) Then
                notifyChanged = _replaced
                _replaced = False
                _replacedEntryId = ""
                _lastConnectionState = ExchangeKitConnectionState.Stopped
            ElseIf Not String.IsNullOrEmpty(e.Status.EntryId) AndAlso Not String.Equals(e.Status.EntryId, currentEntry, StringComparison.Ordinal) Then
                Return
            Else
                Dim wasReplaced = _replaced
                Dim prevState = _lastConnectionState
                Dim now = ReplacedAfter(wasReplaced, e.Status.State, e.Status.ReasonCode)
                _replaced = now
                _replacedEntryId = If(now, currentEntry, "")
                _lastConnectionState = e.Status.State
                notifyChanged = (now <> wasReplaced)
                notifyOnline = (e.Status.State = ExchangeKitConnectionState.Online) AndAlso (prevState <> ExchangeKitConnectionState.Online OrElse wasReplaced)
            End If
        End SyncLock
        If notifyChanged Then RaiseEvent Changed(Nothing, EventArgs.Empty)
        If notifyOnline Then RaiseEvent ConnectionOnline(Nothing, EventArgs.Empty)
    End Sub

    Private Shared Sub OnFilesArriving(sender As Object, e As ExchangeKitFilesArrivingEventArgs)
        RaiseEvent FilesArriving(Nothing, e)
    End Sub

    Friend Shared Sub RaiseFilesArrivingForTest(entryId As String)
        Dim args = CType(Activator.CreateInstance(
            GetType(ExchangeKitFilesArrivingEventArgs),
            Reflection.BindingFlags.Instance Or Reflection.BindingFlags.NonPublic Or Reflection.BindingFlags.Public,
            Nothing,
            New Object() {If(entryId, "")},
            Nothing), ExchangeKitFilesArrivingEventArgs)
        RaiseEvent FilesArriving(Nothing, args)
    End Sub

    ' Forgets the client and the cached list (the self-test, between its scratch places).
    Friend Shared Sub ResetForTest()
        ExchangeOffered.ResetForTest()
        ExchangeLocalHandover.ResetForTest()
        ExchangeCircle.ResetForTest()
        ExchangeConnection.ResetForTest()
        SyncLock _gate
            _client = Nothing
            _host = Nothing
            _lastRows = New List(Of ExchangeDeviceRow)()
            _unreachable = False
            _replaced = False
            _replacedEntryId = ""
            _lastConnectionState = ExchangeKitConnectionState.Stopped
            _refreshPending = False
            _asksAgain = Nothing
            _lastRead = DateTime.MinValue
        End SyncLock
    End Sub

    ' Commander's one sign-in: the oldest entry the kit holds, or Nothing.
    Public Shared Function Entry() As ExchangeKitEntry
        Try
            Return Client().ListEntries().FirstOrDefault()
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is Security.SecurityException
            Return Nothing
        End Try
    End Function

    Public Shared Function State() As ExchangeState
        Dim e = Entry()
        If e Is Nothing Then Return ExchangeState.SignedOut
        If e.NeedsSignIn OrElse _asksAgain.HasValue Then Return ExchangeState.AsksAgain
        Return ExchangeState.SignedIn
    End Function

    Public Shared ReadOnly Property AsksAgainReason As ExchangeKitSignInRequiredReason?
        Get
            Dim e = Entry()
            If _asksAgain.HasValue Then Return _asksAgain
            If e IsNot Nothing AndAlso e.NeedsSignIn Then Return ExchangeKitSignInRequiredReason.TokenNotAccepted
            Return Nothing
        End Get
    End Property

    ' The last list read, in menu order.
    Public Shared Function Devices() As List(Of ExchangeDeviceRow)
        SyncLock _gate
            Return _lastRows.ToList()
        End SyncLock
    End Function

    ' Online devices first, this PC first among them, then by name.
    Public Shared Function Ordered(rows As IEnumerable(Of ExchangeDeviceRow)) As List(Of ExchangeDeviceRow)
        Return rows.OrderBy(Function(r) If(r.IsOnline, 0, 1)).ThenBy(Function(r) If(r.IsThisDevice, 0, 1)).
                    ThenBy(Function(r) r.Name, StringComparer.CurrentCultureIgnoreCase).ToList()
    End Function

    Public Shared Function RowOf(d As ExchangeKitDevice) As ExchangeDeviceRow
        Return New ExchangeDeviceRow With {.DeviceId = If(d.DeviceId, ""), .Name = If(d.Name, ""), .Product = If(d.Product, ""),
                                           .Presence = If(d.Presence, ""), .IsThisDevice = d.IsThisDevice, .CanReceiveFiles = d.CanReceiveFiles}
    End Function

    ' True when the kept entry is this login at this server.
    Public Shared Function IsAccount(e As ExchangeKitEntry, server As String, login As String) As Boolean
        Return e IsNot Nothing AndAlso String.Equals(If(e.Server, "").Trim(), server, StringComparison.OrdinalIgnoreCase) AndAlso
               String.Equals(If(e.Login, "").Trim(), login, StringComparison.OrdinalIgnoreCase)
    End Function

    ' Signs in with what the person gave (item IC), guarded by the shared per-store enrollment lock (FILEDO-1903).
    ' When a signed-out caller waits and another caller already enrolled this same account, reuses that result.
    Public Shared Async Function SignInOrReuseAsync(input As ExchangeKitSignInInput, login As String, password As String,
                                                    confirmTrust As Func(Of String, String, Boolean),
                                                    Optional ct As CancellationToken = Nothing,
                                                    Optional deviceName As String = "") As Task(Of CommanderSignInAttempt)
        Dim beforeKept = Entry()
        Using Await ExchangeEnrollLock.AcquireAsync(SecretsDirectory(), ct).ConfigureAwait(False)
            Dim kept = Entry()
            If beforeKept Is Nothing AndAlso kept IsNot Nothing AndAlso IsAccount(kept, input.Server, login) AndAlso Not kept.NeedsSignIn Then
                DeviceSessions.CloseAll()
                SyncLock _gate
                    _asksAgain = Nothing
                    _replaced = False
                    _replacedEntryId = ""
                    _lastConnectionState = ExchangeKitConnectionState.Stopped
                    _lastRead = DateTime.MinValue
                End SyncLock
                RaiseEvent Changed(Nothing, EventArgs.Empty)
                Return New CommanderSignInAttempt With {.ReusedExisting = True}
            End If
            Dim name = ExchangeDeviceName.ForSignIn(deviceName, If(IsAccount(kept, input.Server, login), kept.DeviceName, ""))
            Dim result = Await Client().SignInAsync(input, login, password, name, confirmTrust, ct).ConfigureAwait(False)
            If result.Outcome = ExchangeKitSignInOutcome.Added Then
                DeviceSessions.CloseAll()
                SyncLock _gate
                    _asksAgain = Nothing
                    _replaced = False
                    _replacedEntryId = ""
                    _lastConnectionState = ExchangeKitConnectionState.Stopped
                    _lastRead = DateTime.MinValue
                End SyncLock
                RaiseEvent Changed(Nothing, EventArgs.Empty)
            End If
            Return New CommanderSignInAttempt With {.Result = result}
        End Using
    End Function

    ' Signs in with what the person gave (item IC). The device's name: the typed one, else the one this account already
    ' has for this PC, else "<PC> (FileDO)" (item JA).
    Public Shared Async Function SignInAsync(input As ExchangeKitSignInInput, login As String, password As String,
                                      confirmTrust As Func(Of String, String, Boolean),
                                      Optional ct As CancellationToken = Nothing,
                                      Optional deviceName As String = "") As Task(Of ExchangeKitSignInResult)
        Using Await ExchangeEnrollLock.AcquireAsync(SecretsDirectory(), ct).ConfigureAwait(False)
            Dim kept = Entry()
            Dim name = ExchangeDeviceName.ForSignIn(deviceName, If(IsAccount(kept, input.Server, login), kept.DeviceName, ""))
            Dim result = Await Client().SignInAsync(input, login, password, name, confirmTrust, ct).ConfigureAwait(False)
            If result.Outcome = ExchangeKitSignInOutcome.Added Then
                DeviceSessions.CloseAll()
                SyncLock _gate
                    _asksAgain = Nothing
                    _replaced = False
                    _replacedEntryId = ""
                    _lastConnectionState = ExchangeKitConnectionState.Stopped
                    _lastRead = DateTime.MinValue
                End SyncLock
                RaiseEvent Changed(Nothing, EventArgs.Empty)
            End If
            Return result
        End Using
    End Function

    ' Signs out: the device leaves the account where the server is reachable; the entry, its token and key go in every case.
    Public Shared Async Function SignOutAsync(Optional ct As CancellationToken = Nothing) As Task(Of ExchangeKitSignOutResult)
        Dim e = Entry()
        If e Is Nothing Then Return Nothing
        ' FILEDO-1433: published folders belong to the account that leaves
        Await ExchangePublish.UnpublishAllAsync(ct).ConfigureAwait(False)
        Dim result = Await Client().SignOutAsync(e.EntryId, ListTimeoutMs, ct).ConfigureAwait(False)
        ExternalControlStore.ClearCarrierGrants(e.EntryId)
        DeviceSessions.CloseAll()
        SyncLock _gate
            _lastRows = New List(Of ExchangeDeviceRow)()
            _unreachable = False
            _replaced = False
            _replacedEntryId = ""
            _lastConnectionState = ExchangeKitConnectionState.Stopped
            _asksAgain = Nothing
            _lastRead = DateTime.MinValue
        End SyncLock
        RaiseEvent Changed(Nothing, EventArgs.Empty)
        Return result
    End Function

    ' Reads the account's devices and keeps them for the menus.
    Public Shared Async Function ReadDevicesAsync(Optional ct As CancellationToken = Nothing) As Task(Of ExchangeDeviceList)
        Dim answer As New ExchangeDeviceList()
        Dim e = Entry()
        If e Is Nothing Then Return answer
        If ExchangeConnection.OpenWindowCount > 0 Then
            Await ExchangeConnection.EnsureSyncedAsync(ct).ConfigureAwait(False)
        End If
        Dim useDirect = True
        Dim secretsDir = ""
        If ExchangeConnection.ShouldRouteViaBroker(secretsDir) Then
            useDirect = False
            Dim brokerRes = Await ExchangeSessionBrokerClient.ListDevicesAsync(secretsDir, e.EntryId, ListTimeoutMs, ct).ConfigureAwait(False)
            Select Case brokerRes.Outcome
                Case BrokerCallOutcome.Ok
                    answer.Rows = Ordered(If(brokerRes.Value, New List(Of ExchangeDeviceRow)()))
                Case BrokerCallOutcome.OwnerUnavailable
                    If Await ExchangeConnection.TryTakeOverAfterBrokerDropAsync(ct).ConfigureAwait(False) Then
                        useDirect = True
                    Else
                        answer.Unreachable = True
                        answer.SessionReplaced = True
                    End If
                Case BrokerCallOutcome.SessionReplaced
                    answer.Unreachable = True
                    answer.SessionReplaced = True
                Case BrokerCallOutcome.SignInRequired
                    answer.AsksAgain = If(brokerRes.SignInReason, ExchangeKitSignInRequiredReason.TokenNotAccepted)
                Case Else
                    answer.Unreachable = True
            End Select
        End If
        If useDirect Then
            If IsSessionReplacedFor(e.EntryId) Then
                answer.Unreachable = True
                answer.SessionReplaced = True
            Else
                Try
                    Dim devices = Await Client().ListDevicesAsync(e.EntryId, ListTimeoutMs, ct).ConfigureAwait(False)
                    answer.Rows = Ordered(devices.Select(AddressOf RowOf))
                Catch ex As ExchangeKitSignInRequiredException
                    answer.AsksAgain = ex.Reason
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is InvalidOperationException OrElse
                                           TypeOf ex Is OperationCanceledException OrElse TypeOf ex Is TimeoutException OrElse
                                           TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is ArgumentException
                    answer.Unreachable = True
                    answer.SessionReplaced = IsSessionReplacedFor(e.EntryId)
                End Try
            End If
        End If
        Dim afterEntry = Entry()
        If afterEntry Is Nothing OrElse Not String.Equals(afterEntry.EntryId, e.EntryId, StringComparison.Ordinal) Then
            Return answer
        End If
        SyncLock _gate
            If Not answer.Unreachable Then _lastRows = answer.Rows
            _unreachable = answer.Unreachable
            _asksAgain = answer.AsksAgain
            _lastRead = DateTime.UtcNow
        End SyncLock
        If answer.AsksAgain.HasValue Then DeviceSessions.CloseAll()
        RaiseEvent Changed(Nothing, EventArgs.Empty)
        Return answer
    End Function

    ' A call other than the list read found the sign-in no longer works.
    Public Shared Sub NoteAsksAgain(reason As ExchangeKitSignInRequiredReason)
        DeviceSessions.CloseAll()
        SyncLock _gate
            _asksAgain = reason
            _replaced = False
            _replacedEntryId = ""
        End SyncLock
        RaiseEvent Changed(Nothing, EventArgs.Empty)
    End Sub

    ' Starts a read in the background unless one runs or the last is fresh (menus call it as they open).
    Public Shared Sub RefreshSoon(Optional minimumAge As TimeSpan = Nothing, Optional force As Boolean = False)
        If minimumAge = TimeSpan.Zero Then minimumAge = TimeSpan.FromSeconds(10)
        SyncLock _gate
            If _reading Then
                If force Then _refreshPending = True
                Return
            End If
            If Not force AndAlso DateTime.UtcNow - _lastRead < minimumAge Then Return
            _reading = True
            _refreshPending = False
        End SyncLock
        Task.Run(Async Function()
                     Dim rerun = True
                     While rerun
                         Try
                             If Entry() IsNot Nothing Then Await ReadDevicesAsync().ConfigureAwait(False)
                         Catch
                             ' a background read never ends the program; the menu keeps the last list
                         End Try
                         SyncLock _gate
                             If _refreshPending Then
                                 _refreshPending = False
                                 rerun = True
                             Else
                                 _reading = False
                                 rerun = False
                             End If
                         End SyncLock
                     End While
                 End Function)
    End Sub

    ' ---- words for people (DEVICE-EXCHANGE item CX: program names as the family map writes them) ----

    Public Shared Function ProgramName(productValue As String, lang As String) As String
        Select Case productValue
            Case "filedo-windows" : Return "FileDO Commander"
            Case "fms-windows" : Return "Fast Media Sorter & Sharing for Windows"
            Case "fms-android" : Return String.Format(ExchangeTexts.T("exch.prog.phone", lang), "FastMediaSorter")
            Case "fms-wear" : Return String.Format(ExchangeTexts.T("exch.prog.watch", lang), "FastMediaSorter")
            Case "streamsplayer-windows" : Return "StreamsPlayer"
            Case "streamsplayer-android" : Return String.Format(ExchangeTexts.T("exch.prog.phone", lang), "StreamsPlayer")
            Case "streamsplayer-wear" : Return String.Format(ExchangeTexts.T("exch.prog.watch", lang), "StreamsPlayer")
            Case "cyrflip-windows" : Return "CyrFlip"
            Case Else : Return If(productValue, "")
        End Select
    End Function

    ' A device as every list names it: its name and its program (item JA, DN-3).
    Public Shared Function NameWithProgram(name As String, productValue As String, lang As String) As String
        Dim program = ProgramName(productValue, lang)
        Return If(program.Length = 0, name, name & "  -  " & program)
    End Function

    ' One device's menu line: its name and program, whether it is on, and the mark of this PC.
    Public Shared Function DeviceLine(row As ExchangeDeviceRow, lang As String) As String
        Dim line = NameWithProgram(row.Name, row.Product, lang) & "  -  " & ExchangeTexts.T(If(row.IsOnline, "exch.online", "exch.offline"), lang)
        If row.IsThisDevice Then line &= "  (" & ExchangeTexts.T("exch.thisPc", lang) & ")"
        Return line
    End Function

    Public Shared Function AsksAgainText(reason As ExchangeKitSignInRequiredReason, lang As String) As String
        Select Case reason
            Case ExchangeKitSignInRequiredReason.DeviceRevoked : Return ExchangeTexts.T("exch.again.revoked", lang)
            Case ExchangeKitSignInRequiredReason.ServerKeyChanged : Return ExchangeTexts.T("exch.again.key", lang)
            Case Else : Return ExchangeTexts.T("exch.again.token", lang)
        End Select
    End Function

    ' Why an input was not taken, in plain words.
    Public Shared Function InputText(input As ExchangeKitSignInInput, lang As String) As String
        If input Is Nothing Then Return ExchangeTexts.T("exch.in.empty", lang)
        Select Case input.Refusal
            Case ExchangeKitInputRefusal.None : Return ""
            Case ExchangeKitInputRefusal.Empty : Return ExchangeTexts.T("exch.in.empty", lang)
            Case ExchangeKitInputRefusal.NoQrCode : Return ExchangeTexts.T("exch.in.noQr", lang)
            Case ExchangeKitInputRefusal.FileUnreadable : Return ExchangeTexts.T("exch.in.unreadable", lang)
            Case Else
                If input.Looks = "share-code" Then Return ExchangeTexts.T("exch.in.shareCode", lang)
                If input.Looks = "url" Then Return ExchangeTexts.T("exch.in.url", lang)
                If input.ReasonToken = "newer-major" Then Return ExchangeTexts.T("exch.in.newer", lang)
                Return ExchangeTexts.T("exch.in.notAccepted", lang)
        End Select
    End Function

    ' How a sign-in ended, in plain words ("" when it worked).
    Public Shared Function OutcomeText(result As ExchangeKitSignInResult, lang As String) As String
        Select Case result.Outcome
            Case ExchangeKitSignInOutcome.Added : Return ""
            Case ExchangeKitSignInOutcome.InputRefused : Return InputText(result.Input, lang)
            Case ExchangeKitSignInOutcome.PinMismatch : Return ExchangeTexts.T("exch.out.keyMismatch", lang)
            Case ExchangeKitSignInOutcome.TrustDeclined : Return ExchangeTexts.T("exch.out.notTrusted", lang)
            Case ExchangeKitSignInOutcome.Cancelled : Return ExchangeTexts.T("exch.out.cancelled", lang)
        End Select
        Select Case result.Failure
            Case ExchangeKitJoinFailure.Refused
                Select Case result.RefusalReason
                    Case "bad-credentials" : Return ExchangeTexts.T("exch.out.badLogin", lang)
                    Case "device-revoked" : Return ExchangeTexts.T("exch.again.revoked", lang)
                    Case Else : Return String.Format(ExchangeTexts.T("exch.out.refused", lang), result.RefusalReason)
                End Select
            Case ExchangeKitJoinFailure.BadInput : Return ExchangeTexts.T("exch.out.noLogin", lang)
            Case ExchangeKitJoinFailure.Network, ExchangeKitJoinFailure.TimedOut, ExchangeKitJoinFailure.Unanswered,
                 ExchangeKitJoinFailure.TlsFailed
                Return ExchangeTexts.T("exch.out.unreachable", lang)
            Case ExchangeKitJoinFailure.StoreFailed : Return ExchangeTexts.T("exch.out.storeFailed", lang)
            Case Else : Return String.Format(ExchangeTexts.T("exch.out.failed", lang), result.Failure.ToString())
        End Select
    End Function

End Class
