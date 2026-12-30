Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Security.Cryptography
Imports System.Text
Imports System.Text.Json
Imports System.Threading
Imports Microsoft.Win32
Imports Sza.AtomicFile

' Publishing folders of this PC to the account's other devices (FILEDO-1433, DEVICE-EXCHANGE items IB and ID,
' WORKER-IPC, WORKER-LAUNCH). Off until the person turns it on on this PC; while off the role resource-producer is
' not declared and the share worker is never started. The kit seals and publishes the record, the packaged
' fms-share-worker serves the folder. A PIN goes to the worker once and is kept by it: it is never written here,
' never logged and never put into the settings. What this PC publishes is kept per PC beside the sign-in.

' One folder this PC was told to publish.
Public NotInheritable Class PublishedFolderRecord
    Public Property EntryId As String = ""
    Public Property ResourceId As String = ""
    ' The root's name in the share worker.
    Public Property Name As String = ""
    Public Property DisplayName As String = ""
    Public Property HostPath As String = ""
    Public Property PinProtected As Boolean
    Public Property [ReadOnly] As Boolean = True
End Class

' One published folder as it is listed: the record, and the server's state (Nothing while not announced).
Public NotInheritable Class PublishedFolderRow
    Public Property Folder As PublishedFolderRecord
    Public Property State As ExchangeKitPublishedState?
End Class

Public Enum PublishOutcome
    Done = 0
    PublishingOff = 2
    NotALocalFolder = 3
    NotSignedIn = 4
    ' The packaged worker is missing, did not start or did not take the folders.
    WorkerFailed = 5
    ' The kit's answer says why (Detail).
    Refused = 6
    Unreachable = 7
End Enum

Public NotInheritable Class PublishReport
    Public Property Outcome As PublishOutcome
    Public Property Detail As ExchangeKitPublishOutcome?
    Public Property RefusalReason As String = ""
    Public Property ResourceId As String = ""

    Friend Shared Function Plain(outcome As PublishOutcome) As PublishReport
        Return New PublishReport() With {.Outcome = outcome}
    End Function
End Class

Public Module ExchangePublish

    Public Const SwitchValue As String = "PublishFolders"
    Public Const ProducerRole As String = "resource-producer"
    Public Const RecordsFileName As String = "published.json"
    Public Const WorkerFolderName As String = "share-worker"
    Private Const TimeoutMs As Integer = 15000
    Private Const ExitTimeoutMs As Integer = 3000

    ' The self-test points at a stand-in worker exe.
    Friend Property WorkerPathForTest As String

    Private ReadOnly _gate As New SemaphoreSlim(1, 1)
    ' True once this process made the worker serve.
    Private _serving As Boolean

    ' Raised when the switch changed, so a live connection is made again with the new roles.
    Public Event RolesChanged As EventHandler

    ' Raised after the published folder list or a folder's server state may have changed.
    Public Event Changed As EventHandler

    ' ---- the switch (per PC; never in the settings folder) ---------------------------------------------------

    Public Function IsOn() As Boolean
        Try
            Using key = Registry.CurrentUser.OpenSubKey(CommanderExchange.RegistryKey())
                Dim v = key?.GetValue(SwitchValue)
                Return TypeOf v Is Integer AndAlso CInt(v) = 1
            End Using
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is Security.SecurityException
            Return False
        End Try
    End Function

    ' resource-producer only while publishing is on (pure: the self-test reads it).
    Friend Function RolesFor(publishing As Boolean) As String()
        If publishing Then Return CommanderExchange.Roles.Concat({ProducerRole}).ToArray()
        Return CommanderExchange.Roles
    End Function

    ' Turning on only allows publishing; turning off unpublishes everything at once (item ID).
    Public Async Function SetOnAsync(isOn As Boolean, Optional ct As CancellationToken = Nothing) As Task(Of PublishOutcome)
        Using key = Registry.CurrentUser.CreateSubKey(CommanderExchange.RegistryKey())
            key.SetValue(SwitchValue, If(isOn, 1, 0), RegistryValueKind.DWord)
        End Using
        If Not isOn Then Await UnpublishAllAsync(ct).ConfigureAwait(False)
        CommanderExchange.RefreshRoles()
        RaiseEvent RolesChanged(Nothing, EventArgs.Empty)
        Return PublishOutcome.Done
    End Function

    ' ---- pure helpers ------------------------------------------------------------------------------------------

    ' A real folder on this PC: no virtual, device, archive, secret or addon place, no network folder, and nothing
    ' that holds or lies in the sign-in's own store.
    Friend Function IsPublishable(folder As String, secretsFolder As String) As Boolean
        If String.IsNullOrWhiteSpace(folder) Then Return False
        If folder.StartsWith("\\", StringComparison.Ordinal) OrElse Not Path.IsPathFullyQualified(folder) Then Return False
        If QuickViewContent.IsVirtualPath(folder) OrElse DevicePlace.IsDevicePath(folder) OrElse DevicePlace.IsListPath(folder) OrElse AddonPlace.IsAddonPath(folder) OrElse
           NetworkDevices.IsDevicesPath(folder) Then Return False
        Try
            If Places.IsInsideArchive(folder) OrElse SecretPlace.IsInside(folder) Then Return False
            If Not Directory.Exists(folder) Then Return False
            If New DriveInfo(Path.GetPathRoot(folder)).DriveType = DriveType.Network Then Return False
            Return CommanderExchange.IsApartFrom(folder, secretsFolder)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is NotSupportedException
            Return False
        End Try
    End Function

    ' The root's name in the worker: the folder's own name, made unique among the published ones.
    Friend Function RootName(folder As String, taken As IEnumerable(Of String)) As String
        Dim leaf = Path.GetFileName(Path.TrimEndingDirectorySeparator(folder))
        If String.IsNullOrEmpty(leaf) Then leaf = folder
        Dim clean = New String(leaf.Where(Function(c) Char.IsLetterOrDigit(c) OrElse " -_.".Contains(c)).ToArray()).Trim(" "c, "."c)
        If clean = "" Then clean = "folder"
        Dim used As New HashSet(Of String)(taken, StringComparer.OrdinalIgnoreCase)
        Dim name = clean
        Dim n = 2
        While used.Contains(name)
            name = clean & " " & n.ToString(Globalization.CultureInfo.InvariantCulture)
            n += 1
        End While
        Return name
    End Function

    ' The worker's own pipe: one per secrets folder, so two users and a scratch run never meet.
    Friend Function PipeName(secretsFolder As String) As String
        Dim hash = SHA256.HashData(Encoding.UTF8.GetBytes(secretsFolder.ToUpperInvariant()))
        Return "filedo-commander-share-" & Convert.ToHexString(hash, 0, 8).ToLowerInvariant()
    End Function

    ' ---- the per-PC records ------------------------------------------------------------------------------------

    Private Function RecordsPath() As String
        Return Path.Combine(CommanderExchange.SecretsDirectory(), RecordsFileName)
    End Function

    Friend Function ReadRecords() As List(Of PublishedFolderRecord)
        Try
            If Not File.Exists(RecordsPath()) Then Return New List(Of PublishedFolderRecord)()
            Dim list = JsonSerializer.Deserialize(Of List(Of PublishedFolderRecord))(File.ReadAllText(RecordsPath()))
            Return If(list, New List(Of PublishedFolderRecord)())
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse TypeOf ex Is JsonException
            Return New List(Of PublishedFolderRecord)()
        End Try
    End Function

    Friend Function ReadRecordsFor(entryId As String) As List(Of PublishedFolderRecord)
        Return ReadRecords().Where(Function(r) r IsNot Nothing AndAlso
                                               (String.IsNullOrEmpty(r.EntryId) OrElse
                                                (Not String.IsNullOrEmpty(entryId) AndAlso String.Equals(r.EntryId, entryId, StringComparison.Ordinal)))).ToList()
    End Function

    Friend Sub SaveRecords(records As List(Of PublishedFolderRecord))
        Dim target = RecordsPath()
        If records.Count = 0 Then
            If File.Exists(target) Then File.Delete(target)
            Return
        End If
        Directory.CreateDirectory(CommanderExchange.SecretsDirectory())
        Try
            AtomicFile.WriteAllBytes(target, New UTF8Encoding(False).GetBytes(JsonSerializer.Serialize(records)))
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            CommanderAppData.LogSaveFailure("ExchangePublish", target, ex)
            Throw
        End Try
    End Sub

    ' ---- the worker ------------------------------------------------------------------------------------------

    Friend Function NewWorker() As ExchangeKitShareWorker
        Return Worker()
    End Function

    Private Function Worker() As ExchangeKitShareWorker
        Dim secrets = CommanderExchange.SecretsDirectory()
        Return New ExchangeKitShareWorker(New ExchangeKitShareWorkerOptions With {
            .WorkerPath = If(WorkerPathForTest, ExchangeKitShareWorker.PackagedWorkerPath(AppContext.BaseDirectory)),
            .DataDir = Path.Combine(secrets, WorkerFolderName), .PipeName = PipeName(secrets)})
    End Function

    ' The worker's whole folder list; a folder that is gone is left out. pin belongs to the root pinFor only:
    ' every other root keeps the lock the worker already has.
    Private Function Roots(records As IEnumerable(Of PublishedFolderRecord), Optional pinFor As PublishedFolderRecord = Nothing,
                           Optional pin As String = Nothing) As List(Of ExchangeKitSharedFolder)
        Return records.Where(Function(r) Directory.Exists(r.HostPath)).
            Select(Function(r) New ExchangeKitSharedFolder With {.Name = r.Name, .HostPath = r.HostPath, .[ReadOnly] = r.ReadOnly,
                                                                 .AccessPin = If(r Is pinFor, pin, Nothing)}).ToList()
    End Function

    ' Starts the worker, gives it the folders and starts serving. Only called while publishing is on.
    Private Function Serve(w As ExchangeKitShareWorker, folders As List(Of ExchangeKitSharedFolder)) As Boolean
        If w.EnsureRunning() Is Nothing Then Return False
        If Not w.SetSharedFolders(folders).Ok Then Return False
        Dim started = w.StartSharing()
        _serving = True
        Return started.Ok AndAlso started.Status IsNot Nothing AndAlso started.Status.Running
    End Function

    ' Takes the folders that are no longer published away from a running worker; never starts one.
    Private Sub ApplyRoots(records As List(Of PublishedFolderRecord), dropPinSessions As Boolean)
        Try
            Dim w = Worker()
            If w.TryStatus(400) Is Nothing Then Return
            If dropPinSessions Then w.InvalidatePinSessions()
            ' a list the worker did not take would leave the folder served: stop serving instead
            If Not w.SetSharedFolders(Roots(records)).Ok OrElse records.Count = 0 Then
                w.StopSharing()
                _serving = False
            End If
        Catch ex As Exception When IsWorkerFailure(ex)
            ' the worker is gone or does not answer: it serves nothing we can change
        End Try
    End Sub

    Private Function IsWorkerFailure(ex As Exception) As Boolean
        Return TypeOf ex Is IOException OrElse TypeOf ex Is TimeoutException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
               TypeOf ex Is ComponentModel.Win32Exception OrElse TypeOf ex Is ArgumentException OrElse
               TypeOf ex Is InvalidOperationException OrElse TypeOf ex Is JsonException
    End Function

    ' ---- publish, list, stop ---------------------------------------------------------------------------------

    ' Publishes one folder, with a PIN when one is given. Publishing the same folder again replaces its PIN.
    Public Async Function PublishAsync(folder As String, Optional pin As String = "", Optional [readOnly] As Boolean = True,
                                       Optional ct As CancellationToken = Nothing, Optional displayName As String = "") As Task(Of PublishReport)
        If Not IsOn() Then Return PublishReport.Plain(PublishOutcome.PublishingOff)
        If Not IsPublishable(folder, CommanderExchange.SecretsDirectory()) Then Return PublishReport.Plain(PublishOutcome.NotALocalFolder)
        Dim entry = CommanderExchange.Entry()
        If entry Is Nothing Then Return PublishReport.Plain(PublishOutcome.NotSignedIn)
        Dim report As PublishReport = Nothing
        Dim changed = False
        Await _gate.WaitAsync(ct).ConfigureAwait(False)
        Try
            ' the switch may have been turned off while this call waited
            If Not IsOn() Then Return PublishReport.Plain(PublishOutcome.PublishingOff)
            Dim full = Path.TrimEndingDirectorySeparator(Path.GetFullPath(folder))
            Dim records = ReadRecords()
            Dim record = records.FirstOrDefault(Function(r) String.Equals(r.HostPath, full, StringComparison.OrdinalIgnoreCase))
            Dim isNew = record Is Nothing
            If isNew Then
                record = New PublishedFolderRecord With {.HostPath = full, .Name = RootName(full, records.Select(Function(r) r.Name))}
                records.Add(record)
            End If
            Dim hadPin = record.PinProtected
            record.EntryId = entry.EntryId
            record.DisplayName = If(String.IsNullOrWhiteSpace(displayName), record.Name, displayName.Trim())
            record.ReadOnly = [readOnly]
            record.PinProtected = Not String.IsNullOrEmpty(pin)
            Try
                Dim w = Worker()
                Dim served = Await Task.Run(Function()
                                                If hadPin AndAlso w.EnsureRunning() IsNot Nothing Then w.InvalidatePinSessions()
                                                Return Serve(w, Roots(records, record, If(pin, "")))
                                            End Function, ct).ConfigureAwait(False)
                If Not served Then
                    report = PublishReport.Plain(PublishOutcome.WorkerFailed)
                Else
                    Dim result = Await CommanderExchange.Client().PublishFolderAsync(entry.EntryId, w,
                        New ExchangeKitPublishRequest With {.FolderName = record.Name, .DisplayName = record.DisplayName,
                                                            .ResourceId = record.ResourceId, .RequirePin = record.PinProtected,
                                                            .Drive = OfferedDriveInfo.ProbeDriveMetadata(record.HostPath)},
                        TimeoutMs, ct).ConfigureAwait(False)
                    report = ReportOf(result)
                    If report.Outcome = PublishOutcome.Done Then record.ResourceId = result.ResourceId
                End If
            Catch ex As ExchangeKitSignInRequiredException
                CommanderExchange.NoteAsksAgain(ex.Reason)
                report = PublishReport.Plain(PublishOutcome.NotSignedIn)
            Catch ex As Exception When TypeOf ex Is OperationCanceledException OrElse TypeOf ex Is Net.Sockets.SocketException
                report = PublishReport.Plain(PublishOutcome.Unreachable)
            Catch ex As Exception When IsWorkerFailure(ex)
                report = PublishReport.Plain(PublishOutcome.WorkerFailed)
            End Try
            ' never show a lock the worker may not hold
            If report.Outcome = PublishOutcome.WorkerFailed Then record.PinProtected = hadPin AndAlso record.PinProtected
            ' a new folder that was not announced is served no longer; a known one stays, with the lock it now has
            If isNew AndAlso report.Outcome <> PublishOutcome.Done Then
                records.Remove(record)
                ApplyRoots(records, False)
            End If
            SaveRecords(records)
            changed = True
        Finally
            _gate.Release()
        End Try
        If changed Then RaiseEvent Changed(Nothing, EventArgs.Empty)
        Return report
    End Function

    Private Function ReportOf(result As ExchangeKitPublishResult) As PublishReport
        Dim outcome = PublishOutcome.Refused
        Select Case result.Outcome
            Case ExchangeKitPublishOutcome.Published : outcome = PublishOutcome.Done
            Case ExchangeKitPublishOutcome.SignInAgain : outcome = PublishOutcome.NotSignedIn
            Case ExchangeKitPublishOutcome.Offline : outcome = PublishOutcome.Unreachable
            Case ExchangeKitPublishOutcome.WorkerNotReady : outcome = PublishOutcome.WorkerFailed
        End Select
        Return New PublishReport With {.Outcome = outcome, .Detail = result.Outcome, .RefusalReason = result.RefusalReason,
                                       .ResourceId = result.ResourceId}
    End Function

    ' This PC's published folders.
    Public Function List() As List(Of PublishedFolderRow)
        Dim records = ReadRecords()
        Dim entry = CommanderExchange.Entry()
        Dim announced As IReadOnlyList(Of ExchangeKitPublishedResource) = Array.Empty(Of ExchangeKitPublishedResource)()
        If records.Count > 0 AndAlso entry IsNot Nothing Then announced = CommanderExchange.Client().ListPublished(entry.EntryId)
        Return records.Select(Function(r) New PublishedFolderRow With {
            .Folder = r,
            .State = announced.Where(Function(a) a.ResourceId = r.ResourceId).Select(Function(a) CType(a.State, ExchangeKitPublishedState?)).FirstOrDefault()}).ToList()
    End Function

    ' Stops publishing one folder.
    Public Async Function UnpublishAsync(resourceId As String, Optional ct As CancellationToken = Nothing) As Task
        Dim changed = False
        Await _gate.WaitAsync(ct).ConfigureAwait(False)
        Try
            Dim records = ReadRecords()
            Dim record = records.FirstOrDefault(Function(r) r.ResourceId = resourceId)
            If record Is Nothing Then Return
            records.Remove(record)
            Try
                Await CommanderExchange.Client().UnpublishAsync(record.EntryId, resourceId, TimeoutMs, ct).ConfigureAwait(False)
            Catch ex As Exception When IsServerFailure(ex)
                ' not told: the folder is still taken away from the worker below
            End Try
            ApplyRoots(records, record.PinProtected)
            SaveRecords(records)
            changed = True
        Finally
            _gate.Release()
        End Try
        If changed Then RaiseEvent Changed(Nothing, EventArgs.Empty)
    End Function

    ' Stops publishing every folder and stops serving. Does nothing on a PC that publishes nothing.
    Public Async Function UnpublishAllAsync(Optional ct As CancellationToken = Nothing) As Task
        Dim changed = False
        Await _gate.WaitAsync(ct).ConfigureAwait(False)
        Try
            Dim records = ReadRecords()
            If records.Count = 0 AndAlso Not _serving Then Return
            For Each account In records.Select(Function(r) r.EntryId).Distinct().ToList()
                Try
                    Await CommanderExchange.Client().UnpublishAllAsync(account, TimeoutMs, ct).ConfigureAwait(False)
                Catch ex As Exception When IsServerFailure(ex)
                    ' not told: serving still stops below
                End Try
            Next
            Dim pins = records.Any(Function(r) r.PinProtected)
            records.Clear()
            ApplyRoots(records, pins)
            SaveRecords(records)
            changed = True
        Finally
            _gate.Release()
        End Try
        If changed Then RaiseEvent Changed(Nothing, EventArgs.Empty)
    End Function

    Private Function IsServerFailure(ex As Exception) As Boolean
        Return TypeOf ex Is ExchangeKitSignInRequiredException OrElse TypeOf ex Is OperationCanceledException OrElse
               TypeOf ex Is Net.Sockets.SocketException OrElse IsWorkerFailure(ex)
    End Function

    ' ---- the window's life -----------------------------------------------------------------------------------

    ' Publishes again what is not announced, under the same ids and with the worker's locks: what was published
    ' before Commander closed, and on a later pass what the server could not be told then.
    Public Async Function RestoreAsync(Optional ct As CancellationToken = Nothing) As Task
        If Not IsOn() Then Return
        ' a pass that finds another change running leaves it to the next pass
        If Not Await _gate.WaitAsync(0, ct).ConfigureAwait(False) Then Return
        Dim changed = False
        Try
            If Not IsOn() Then Return
            Dim entry = CommanderExchange.Entry()
            If entry Is Nothing OrElse entry.NeedsSignIn Then Return
            Dim records = ReadRecords().Where(Function(r) r.EntryId = entry.EntryId AndAlso Directory.Exists(r.HostPath)).ToList()
            If records.Count = 0 Then Return
            Try
                Dim announced = CommanderExchange.Client().ListPublished(entry.EntryId).Select(Function(a) a.ResourceId).ToHashSet()
                Dim pending = records.Where(Function(r) Not announced.Contains(r.ResourceId)).ToList()
                If pending.Count = 0 Then Return
                Dim w = Worker()
                If Not Await Task.Run(Function() Serve(w, Roots(records)), ct).ConfigureAwait(False) Then Return
                For Each r In pending
                    Dim result = Await CommanderExchange.Client().PublishFolderAsync(r.EntryId, w,
                        New ExchangeKitPublishRequest With {.FolderName = r.Name, .DisplayName = r.DisplayName,
                                                            .ResourceId = r.ResourceId, .RequirePin = r.PinProtected,
                                                            .Drive = OfferedDriveInfo.ProbeDriveMetadata(r.HostPath)},
                        TimeoutMs, ct).ConfigureAwait(False)
                    changed = True
                    If result.Outcome = ExchangeKitPublishOutcome.Offline OrElse
                       result.Outcome = ExchangeKitPublishOutcome.SignInAgain Then Exit For
                Next
            Catch ex As ExchangeKitSignInRequiredException
                CommanderExchange.NoteAsksAgain(ex.Reason)
            Catch ex As Exception When IsServerFailure(ex)
                ' the next pass tries again
            End Try
        Finally
            _gate.Release()
        End Try
        If changed Then RaiseEvent Changed(Nothing, EventArgs.Empty)
    End Function

    Friend Async Function SuspendForSessionRestartAsync(Optional ct As CancellationToken = Nothing) As Task
        Try
            Dim entry = CommanderExchange.Entry()
            If entry Is Nothing OrElse String.IsNullOrEmpty(entry.EntryId) Then Return
            If CommanderExchange.Client().ListPublished(entry.EntryId).Count = 0 Then Return
            Using localCts = CancellationTokenSource.CreateLinkedTokenSource(ct)
                localCts.CancelAfter(150)
                Await CommanderExchange.Client().UnpublishAllAsync(entry.EntryId, 150, localCts.Token).ConfigureAwait(False)
            End Using
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
        End Try
    End Function

    ' Commander is closing: serving stops, the records stay for the next start.
    Public Sub StopForExit()
        If Not _serving Then Return
        Try
            Dim w = Worker()
            If w.TryStatus(400) IsNot Nothing Then w.StopSharing(ExitTimeoutMs)
            _serving = False
        Catch ex As Exception When IsWorkerFailure(ex)
            ' closing goes on
        End Try
    End Sub

End Module
