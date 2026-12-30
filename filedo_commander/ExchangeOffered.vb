Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Security.Cryptography
Imports System.Text
Imports System.Text.Json
Imports System.Threading

' Personal-mode offered-storage model without Share Manager (FILEDO-1656, REMOTE-CONTROL 0.29 rule 33,
' DEVICE-EXCHANGE 1.43 section 67, WORKER-IPC 0.21, WINDOW.md 0.29 section 4b).
'
' Built on top of ExchangePublish.vb (same worker binary, DataDir, PipeName, and pre-link published.json
' records). Kept per PC in offered.json beside published.json inside CommanderExchange.SecretsDirectory(),
' written atomically via SettingsStore.WriteAtomic, never inside synced settings and never mutated remotely.
'
' Rules:
' - One producer per PC: when Share Manager (key "sharemanager") is installed, Commander offers nothing by
'   itself and withdraws any active Personal offer if Share Manager appears.
' - Nothing is offered, no worker is started, no resource-producer role is declared for Personal offering,
'   and no port is opened before linking, after unlinking/sign-out, or in Strict mode.
' - Before the first local edit (and with no pre-link published.json records), every ready fixed and
'   removable drive is offered read/write under this user's rights; newly connected drives appear automatically.
' - From the first local edit (or pre-link published.json records, preserving WorkerName, ResourceId, and
'   PinProtected with AccessPin = Nothing so the worker keeps its lock), the list is the person's own:
'   drives and folders may be added, renamed, set read-only, or removed; newly connected drives appear only
'   in PendingNewDrives; "Show all drives again" returns to Untouched; an empty edited list opens nothing.
' - Always blocked: Commander's and FileDO's state and secret folders, Share Manager's folders, and Windows
'   DPAPI Protect key stores (modeled on PersonalOfferedPathGuard). Rejects ".." traversal and symlinks or
'   junctions resolved segment-by-segment into any blocked folder.
' - Worker capability gate: if the worker reports BlockedPathsSupported = False, Commander offers no drive
'   or folder containing a protected secret store, refuses adding one, and reports why.

Public Enum OfferedStateKind
    Untouched = 0
    Edited = 1
End Enum

Public Enum OfferedProducer
    Commander = 0
    ShareManager = 1
End Enum

Public Enum OfferedPathRefusal
    None = 0
    InvalidPath = 1
    Traversal = 2
    SecretStore = 3
    NotFound = 4
    WorkerLacksBlockedPaths = 5
    ShareManagerInstalled = 6
    SaveFailed = 7
End Enum

Public Enum OfferedHoldReason
    None = 0
    NotLinked = 1
    StrictMode = 2
    ShareManagerInstalled = 3
    WorkerLacksBlockedPaths = 4
    BlockedPath = 5
    Missing = 6
    WorkerFailed = 7
    NotOwner = 8
End Enum

Public NotInheritable Class OfferedDriveInfo
    Public ReadOnly Property RootPath As String
    Public ReadOnly Property VolumeLabel As String
    Public ReadOnly Property DriveType As DriveType
    Public ReadOnly Property FreeBytes As Long?
    Public ReadOnly Property TotalBytes As Long?

    Public Sub New(rootPath As String, volumeLabel As String, driveType As DriveType,
                   Optional freeBytes As Long? = Nothing, Optional totalBytes As Long? = Nothing)
        Me.RootPath = OfferedPathGuard.NormalizePath(rootPath)
        Me.VolumeLabel = If(volumeLabel, "").Trim()
        Me.DriveType = driveType
        Me.FreeBytes = If(freeBytes.HasValue AndAlso freeBytes.Value >= 0L, freeBytes, Nothing)
        Me.TotalBytes = If(totalBytes.HasValue AndAlso totalBytes.Value > 0L, totalBytes, Nothing)
    End Sub

    Public Function ToKitDrive() As ExchangeKitResourceDrive
        If Not OfferedPathGuard.IsDriveRoot(RootPath) Then Return Nothing
        Return New ExchangeKitResourceDrive(RootPath.Substring(0, 1), VolumeLabel,
                                          ExchangeKitResourceDrive.FromSystemDriveType(DriveType),
                                          FreeBytes, TotalBytes)
    End Function

    ' Non-blocking OS probe of optional non-secret drive metadata for offered whole drives (DEVICE-EXCHANGE 1.55 item JV).
    ' Returns Nothing immediately for single shared folders; skips readiness/space I/O for network, optical, or unknown drives.
    Public Shared Function ProbeDriveMetadata(hostPath As String) As ExchangeKitResourceDrive
        Dim norm = OfferedPathGuard.NormalizePath(hostPath)
        If Not OfferedPathGuard.IsDriveRoot(norm) Then Return Nothing
        Dim letter = norm.Substring(0, 1)
        Dim dt = DriveType.Unknown
        Dim info As DriveInfo = Nothing
        Try
            info = New DriveInfo(norm)
            dt = info.DriveType
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is NotSupportedException
            Return New ExchangeKitResourceDrive(letter, "", ExchangeKitResourceDrive.DriveTypeOther)
        End Try
        Dim token = ExchangeKitResourceDrive.FromSystemDriveType(dt)
        If dt <> DriveType.Fixed AndAlso dt <> DriveType.Removable AndAlso dt <> DriveType.Ram Then
            Return New ExchangeKitResourceDrive(letter, "", token)
        End If
        Dim isReady = False
        Try
            isReady = info.IsReady
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            isReady = False
        End Try
        If Not isReady Then Return New ExchangeKitResourceDrive(letter, "", token)
        Dim label = ""
        Try
            label = If(info.VolumeLabel, "")
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is InvalidOperationException
            label = ""
        End Try
        Dim free As Long? = Nothing
        Try
            Dim f = info.AvailableFreeSpace
            If f >= 0L Then free = f
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is InvalidOperationException
            free = Nothing
        End Try
        Dim total As Long? = Nothing
        Try
            Dim t = info.TotalSize
            If t > 0L Then total = t
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is InvalidOperationException
            total = Nothing
        End Try
        Return New ExchangeKitResourceDrive(letter, label, token, free, total)
    End Function

    Public Function DisplayLabel() As String
        If VolumeLabel.Length > 0 Then Return RootPath & " (" & VolumeLabel & ")"
        Return RootPath
    End Function

    ' Ready fixed and removable drives visible under the signed-in user's rights (no elevation).
    Public Shared Function EnumerateReadyDrives() As IReadOnlyList(Of OfferedDriveInfo)
        Dim list As New List(Of OfferedDriveInfo)()
        Try
            For Each drive In DriveInfo.GetDrives()
                If drive Is Nothing OrElse Not drive.IsReady Then Continue For
                If drive.DriveType <> DriveType.Fixed AndAlso drive.DriveType <> DriveType.Removable Then Continue For
                Dim label = ""
                Try
                    label = If(drive.VolumeLabel, "")
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                           TypeOf ex Is InvalidOperationException
                    label = ""
                End Try
                Dim freeBytes As Long? = Nothing
                Try
                    Dim f = drive.AvailableFreeSpace
                    If f >= 0L Then freeBytes = f
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                           TypeOf ex Is InvalidOperationException
                    freeBytes = Nothing
                End Try
                Dim totalBytes As Long? = Nothing
                Try
                    Dim t = drive.TotalSize
                    If t > 0L Then totalBytes = t
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                           TypeOf ex Is InvalidOperationException
                    totalBytes = Nothing
                End Try
                Dim root = OfferedPathGuard.NormalizePath(drive.Name)
                If root.Length = 0 Then Continue For
                list.Add(New OfferedDriveInfo(root, label, drive.DriveType, freeBytes, totalBytes))
            Next
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
        End Try
        Return list.OrderBy(Function(d) d.RootPath, StringComparer.OrdinalIgnoreCase).ToArray()
    End Function
End Class

Public NotInheritable Class OfferedEntry
    Public Property Id As String = ""
    Public Property Name As String = ""
    Public Property HostPath As String = ""
    Public Property IsDrive As Boolean
    Public Property IsReadOnly As Boolean
    Public Property PinProtected As Boolean
    Public Property ResourceId As String = ""
    Public Property IsOfferedNow As Boolean
    Public Property HoldReason As OfferedHoldReason = OfferedHoldReason.None
    Public Property HoldDetail As String = ""
End Class

Public NotInheritable Class OfferedSnapshot
    Public Property State As OfferedStateKind = OfferedStateKind.Untouched
    Public Property Producer As OfferedProducer = OfferedProducer.Commander
    Public Property StartedFromPreLink As Boolean
    Public Property IsPersonalActive As Boolean
    Public Property IsEmpty As Boolean
    Public Property WorkerBlockedPathsSupported As Boolean?
    Public Property WorkerRecycleDeleteSupported As Boolean?
    Public Property Entries As IReadOnlyList(Of OfferedEntry) = Array.Empty(Of OfferedEntry)()
    Public Property PendingNewDrives As IReadOnlyList(Of OfferedDriveInfo) = Array.Empty(Of OfferedDriveInfo)()
    Public Property AvailableDrivesToAdd As IReadOnlyList(Of OfferedDriveInfo) = Array.Empty(Of OfferedDriveInfo)()
    Public Property CanAddAllDrives As Boolean
    Public Property WarningText As String = ""
End Class

Public NotInheritable Class OfferedEditResult
    Public Property Ok As Boolean
    Public Property Refusal As OfferedPathRefusal = OfferedPathRefusal.None
    Public Property EntryId As String = ""
    Public Property ErrorText As String = ""

    Friend Shared Function Success(Optional entryId As String = "") As OfferedEditResult
        Return New OfferedEditResult With {.Ok = True, .EntryId = If(entryId, "")}
    End Function

    Friend Shared Function Failed(refusal As OfferedPathRefusal, errorText As String) As OfferedEditResult
        Return New OfferedEditResult With {.Ok = False, .Refusal = refusal, .ErrorText = If(errorText, "")}
    End Function
End Class

Public Interface IExchangeOfferedWorker
    Function EnsureRunning() As ExchangeKitWorkerAnswer
    Function TryStatus(timeoutMs As Integer) As ExchangeKitWorkerAnswer
    Function SetSharedFolders(folders As IEnumerable(Of ExchangeKitSharedFolder), blockedPaths As IEnumerable(Of String)) As ExchangeKitWorkerAnswer
    Function StartSharing() As ExchangeKitWorkerAnswer
    Function StopSharing(Optional timeoutMs As Integer = 10000) As ExchangeKitWorkerAnswer
    Function InvalidatePinSessions() As ExchangeKitWorkerAnswer
End Interface

Friend NotInheritable Class RealExchangeOfferedWorker
    Implements IExchangeOfferedWorker

    Friend ReadOnly Property Inner As ExchangeKitShareWorker

    Friend Sub New(inner As ExchangeKitShareWorker)
        If inner Is Nothing Then Throw New ArgumentNullException(NameOf(inner))
        Me.Inner = inner
    End Sub

    Public Function EnsureRunning() As ExchangeKitWorkerAnswer Implements IExchangeOfferedWorker.EnsureRunning
        Return Inner.EnsureRunning()
    End Function

    Public Function TryStatus(timeoutMs As Integer) As ExchangeKitWorkerAnswer Implements IExchangeOfferedWorker.TryStatus
        Return Inner.TryStatus(timeoutMs)
    End Function

    Public Function SetSharedFolders(folders As IEnumerable(Of ExchangeKitSharedFolder), blockedPaths As IEnumerable(Of String)) As ExchangeKitWorkerAnswer Implements IExchangeOfferedWorker.SetSharedFolders
        Return Inner.SetSharedFolders(folders, blockedPaths)
    End Function

    Public Function StartSharing() As ExchangeKitWorkerAnswer Implements IExchangeOfferedWorker.StartSharing
        Return Inner.StartSharing()
    End Function

    Public Function StopSharing(Optional timeoutMs As Integer = 10000) As ExchangeKitWorkerAnswer Implements IExchangeOfferedWorker.StopSharing
        Return Inner.StopSharing(timeoutMs)
    End Function

    Public Function InvalidatePinSessions() As ExchangeKitWorkerAnswer Implements IExchangeOfferedWorker.InvalidatePinSessions
        Return Inner.InvalidatePinSessions()
    End Function
End Class

Public NotInheritable Class OfferedPublishReply
    Public Property Outcome As ExchangeKitPublishOutcome
    Public Property ResourceId As String = ""

    Public Shared Function FromKit(result As ExchangeKitPublishResult) As OfferedPublishReply
        If result Is Nothing Then Return New OfferedPublishReply With {.Outcome = ExchangeKitPublishOutcome.Refused}
        Return New OfferedPublishReply With {.Outcome = result.Outcome, .ResourceId = If(result.ResourceId, "")}
    End Function
End Class

Public Interface IExchangeOfferedPorts
    Function CurrentEntryId() As String
    Function IsPersonalActive() As Boolean
    Function IsConnectionOwner() As Boolean
    Function IsShareManagerInstalled() As Boolean
    Function EnumerateReadyDrives() As IReadOnlyList(Of OfferedDriveInfo)
    Function ReadPreLinkRecords(entryId As String) As IReadOnlyList(Of PublishedFolderRecord)
    Function ProtectedSecretRoots() As IReadOnlyList(Of String)
    Function ResolveLink(path As String) As String
    Function FolderExists(path As String) As Boolean
    Function IsNetworkDrive(rootPath As String) As Boolean
    Function CreateWorker() As IExchangeOfferedWorker
    Function PublishFolderAsync(entryId As String, worker As IExchangeOfferedWorker, request As ExchangeKitPublishRequest,
                                ct As CancellationToken) As Task(Of OfferedPublishReply)
    Function UnpublishAsync(entryId As String, resourceId As String, ct As CancellationToken) As Task
    Sub RefreshRoles()
End Interface

' Strict path confinement and secret-store guard modeled on Share Manager's PersonalOfferedPathGuard.
Public NotInheritable Class OfferedPathGuard

    Private Const MaxLinkHops As Integer = 32

    Private Sub New()
    End Sub

    ' Canonical roots always blocked in personal mode: Share Manager's five model roots (Share Manager,
    ' Viewer, Server edition, Windows DPAPI stores) plus FileDO's and Commander's own state, reveal,
    ' settings, and exchange secret folders. Passing explicit base directories selects deterministic mode
    ' for tests (including extraRoots only).
    Public Shared Function ProtectedSecretStoreRoots(Optional localAppData As String = Nothing,
                                                     Optional programData As String = Nothing,
                                                     Optional roamingAppData As String = Nothing,
                                                     Optional extraRoots As IEnumerable(Of String) = Nothing) As IReadOnlyList(Of String)
        Dim explicitMode = localAppData IsNot Nothing OrElse programData IsNot Nothing OrElse roamingAppData IsNot Nothing
        Dim localDir = If(localAppData, Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData))
        Dim commonDir = If(programData, Environment.GetFolderPath(Environment.SpecialFolder.CommonApplicationData))
        Dim roamingDir = If(roamingAppData, Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData))

        Dim list As New List(Of String)(12)
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)

        ' Model list from Share Manager's PersonalOfferedPathGuard.
        AddNormalized(list, seen, CombineIfPresent(localDir, "FastMediaSorterCompanion"))
        AddNormalized(list, seen, CombineIfPresent(localDir, "SZA", "FastMediaSorter"))
        AddNormalized(list, seen, CombineIfPresent(commonDir, "FastMediaSorterCompanion"))
        AddNormalized(list, seen, CombineIfPresent(roamingDir, "Microsoft", "Protect"))
        AddNormalized(list, seen, CombineIfPresent(localDir, "Microsoft", "Protect"))

        ' FileDO's and Commander's own state, reveal, settings, and secret folders.
        AddNormalized(list, seen, CombineIfPresent(localDir, "FileDO"))
        AddNormalized(list, seen, CombineIfPresent(roamingDir, "FileDO"))

        If Not explicitMode Then
            AddNormalized(list, seen, CommanderAppData.OverrideDir())
            AddNormalized(list, seen, Environment.GetEnvironmentVariable("FILEDO_STATE_DIR"))
            AddNormalized(list, seen, Environment.GetEnvironmentVariable("FILEDO_FDSEC_REVEAL_ROOT"))
            AddNormalized(list, seen, CommanderExchange.SecretsDirectory())
            Dim settingsEnv = Environment.GetEnvironmentVariable(SettingsStore.FolderVariable)
            If Not String.IsNullOrWhiteSpace(settingsEnv) Then AddNormalized(list, seen, settingsEnv)
            Dim chosenSettings = CommanderPlace.ChosenFolder()
            If Not String.IsNullOrWhiteSpace(chosenSettings) Then AddNormalized(list, seen, chosenSettings)
            Dim portableSettings = IO.Path.Combine(AppContext.BaseDirectory, "settings")
            If Directory.Exists(portableSettings) Then AddNormalized(list, seen, portableSettings)
        End If

        If extraRoots IsNot Nothing Then
            For Each raw In extraRoots
                AddNormalized(list, seen, raw)
            Next
        End If
        Return list.AsReadOnly()
    End Function

    Public Shared Function NormalizePath(rawPath As String) As String
        If String.IsNullOrWhiteSpace(rawPath) Then Return ""
        Dim cleaned = rawPath.Trim().Trim(""""c)
        If cleaned.Length = 0 OrElse cleaned.IndexOf(ChrW(0)) >= 0 Then Return ""
        cleaned = StripExtendedPrefix(cleaned).Replace("/"c, "\"c)
        If cleaned.Length = 0 Then Return ""
        If cleaned.Length = 2 AndAlso IsDriveLetter(cleaned(0)) AndAlso cleaned(1) = ":"c Then cleaned &= "\"
        If Not IO.Path.IsPathRooted(cleaned) Then Return ""
        Dim full As String
        Try
            full = IO.Path.GetFullPath(cleaned)
        Catch ex As Exception When TypeOf ex Is ArgumentException OrElse TypeOf ex Is NotSupportedException OrElse TypeOf ex Is PathTooLongException
            Return ""
        End Try
        full = StripExtendedPrefix(full).Replace("/"c, "\"c)
        If full.Length = 0 OrElse full.IndexOf(ChrW(0)) >= 0 Then Return ""
        If IsDriveRoot(full) Then Return Char.ToUpperInvariant(full(0)) & ":\"
        Return full.TrimEnd("\"c)
    End Function

    Public Shared Function HasTraversalSegment(rawPath As String) As Boolean
        If String.IsNullOrEmpty(rawPath) Then Return False
        Dim parts = rawPath.Split({"\"c, "/"c}, StringSplitOptions.RemoveEmptyEntries)
        For Each segment In parts
            If String.Equals(segment, "..", StringComparison.Ordinal) Then Return True
        Next
        Return False
    End Function

    Public Shared Function ContainsParentTraversalSegment(relativePath As String) As Boolean
        If String.IsNullOrEmpty(relativePath) Then Return False
        If relativePath.IndexOf(ChrW(0)) >= 0 Then Return True
        If IO.Path.IsPathRooted(relativePath) Then Return True
        If relativePath.StartsWith("\", StringComparison.Ordinal) OrElse relativePath.StartsWith("/", StringComparison.Ordinal) Then Return True
        If relativePath.Length >= 2 AndAlso IsDriveLetter(relativePath(0)) AndAlso relativePath(1) = ":"c Then Return True
        Return HasTraversalSegment(relativePath)
    End Function

    Public Shared Function TryResolveCanonicalPath(rawPath As String, ByRef canonicalPath As String,
                                                   Optional resolveLink As Func(Of String, String) = Nothing) As Boolean
        canonicalPath = ""
        Dim start = NormalizePath(rawPath)
        If start.Length = 0 Then Return False
        Dim resolver = If(resolveLink, AddressOf ResolveFileSystemLink)
        Dim current = start
        Dim visited As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)

        For hop = 0 To MaxLinkHops
            Dim normalized = NormalizePath(current)
            If normalized.Length = 0 Then Return False
            If Not visited.Add(normalized) Then Return False

            Dim root = ""
            Try
                root = IO.Path.GetPathRoot(normalized)
            Catch
                Return False
            End Try
            If String.IsNullOrEmpty(root) Then Return False

            Dim rest = normalized.Substring(root.Length)
            If rest.Length = 0 Then
                canonicalPath = normalized
                Return True
            End If

            Dim segments = rest.Split({"\"c}, StringSplitOptions.RemoveEmptyEntries)
            Dim prefix = root
            Dim redirected = False

            For i = 0 To segments.Length - 1
                prefix = IO.Path.Combine(prefix, segments(i))
                Dim target = SafeResolveLink(resolver, prefix)
                If Not String.IsNullOrEmpty(target) Then
                    Dim resolvedTarget = target
                    If Not IO.Path.IsPathRooted(resolvedTarget) Then
                        Dim parentDir = IO.Path.GetDirectoryName(prefix)
                        If String.IsNullOrEmpty(parentDir) Then Return False
                        resolvedTarget = IO.Path.Combine(parentDir, resolvedTarget)
                    End If
                    Dim rebuilt = resolvedTarget
                    For j = i + 1 To segments.Length - 1
                        rebuilt = IO.Path.Combine(rebuilt, segments(j))
                    Next
                    current = rebuilt
                    redirected = True
                    Exit For
                End If
            Next

            If Not redirected Then
                canonicalPath = normalized
                Return True
            End If
        Next

        Return False
    End Function

    Public Shared Function IsSameOrDescendant(candidate As String, ancestor As String) As Boolean
        Dim normCandidate = NormalizePath(candidate)
        Dim normAncestor = NormalizePath(ancestor)
        If normCandidate.Length = 0 OrElse normAncestor.Length = 0 Then Return False
        If String.Equals(normCandidate, normAncestor, StringComparison.OrdinalIgnoreCase) Then Return True
        If normAncestor.EndsWith("\", StringComparison.Ordinal) Then
            Return normCandidate.StartsWith(normAncestor, StringComparison.OrdinalIgnoreCase)
        End If
        Return normCandidate.StartsWith(normAncestor & "\", StringComparison.OrdinalIgnoreCase)
    End Function

    Public Shared Function IsSecretStorePath(rawPath As String,
                                             Optional secretRoots As IEnumerable(Of String) = Nothing,
                                             Optional resolveLink As Func(Of String, String) = Nothing) As Boolean
        Dim roots = If(secretRoots, ProtectedSecretStoreRoots())
        Dim rawNorm = NormalizePath(rawPath)
        If rawNorm.Length > 0 Then
            For Each secretRoot As String In roots
                If IsSameOrDescendant(rawNorm, secretRoot) Then Return True
            Next
        End If
        Dim canonical = ""
        If Not TryResolveCanonicalPath(rawPath, canonical, resolveLink) Then Return False
        For Each secretRoot As String In roots
            If IsSameOrDescendant(canonical, secretRoot) Then Return True
        Next
        Return False
    End Function

    ' True when rawPath (or its canonical target) is equal to or an ancestor of any protected secret store.
    Public Shared Function ContainsSecretStore(rawPath As String,
                                                 Optional secretRoots As IEnumerable(Of String) = Nothing,
                                                 Optional resolveLink As Func(Of String, String) = Nothing) As Boolean
        Dim roots = If(secretRoots, ProtectedSecretStoreRoots())
        Dim rawNorm = NormalizePath(rawPath)
        If rawNorm.Length > 0 Then
            For Each secretRoot As String In roots
                If IsSameOrDescendant(secretRoot, rawNorm) Then Return True
            Next
        End If
        Dim canonical = ""
        If Not TryResolveCanonicalPath(rawPath, canonical, resolveLink) Then Return False
        For Each secretRoot As String In roots
            If IsSameOrDescendant(secretRoot, canonical) Then Return True
        Next
        Return False
    End Function

    Public Shared Function ValidateOfferedRoot(rawPath As String,
                                               ByRef canonicalPath As String,
                                               ByRef refusalKind As OfferedPathRefusal,
                                               Optional secretRoots As IEnumerable(Of String) = Nothing,
                                               Optional resolveLink As Func(Of String, String) = Nothing) As Boolean
        canonicalPath = ""
        refusalKind = OfferedPathRefusal.None
        If String.IsNullOrWhiteSpace(rawPath) Then
            refusalKind = OfferedPathRefusal.InvalidPath
            Return False
        End If
        Dim cleaned = rawPath.Trim().Trim(""""c)
        If cleaned.Length = 0 OrElse cleaned.IndexOf(ChrW(0)) >= 0 Then
            refusalKind = OfferedPathRefusal.InvalidPath
            Return False
        End If
        If cleaned.StartsWith("\\", StringComparison.Ordinal) AndAlso Not cleaned.StartsWith("\\?\", StringComparison.Ordinal) Then
            refusalKind = OfferedPathRefusal.InvalidPath
            Return False
        End If
        If HasTraversalSegment(cleaned) Then
            refusalKind = OfferedPathRefusal.Traversal
            Return False
        End If
        Dim stripped = StripExtendedPrefix(cleaned).Replace("/"c, "\"c)
        If stripped.StartsWith("\\", StringComparison.Ordinal) OrElse IsVirtualOrSpecialPath(stripped) Then
            refusalKind = OfferedPathRefusal.InvalidPath
            Return False
        End If
        Dim resolved = ""
        If Not TryResolveCanonicalPath(cleaned, resolved, resolveLink) Then
            refusalKind = OfferedPathRefusal.InvalidPath
            Return False
        End If
        If resolved.StartsWith("\\", StringComparison.Ordinal) OrElse IsVirtualOrSpecialPath(resolved) Then
            refusalKind = OfferedPathRefusal.InvalidPath
            Return False
        End If
        If IsSecretStorePath(cleaned, secretRoots, resolveLink) OrElse IsSecretStorePath(resolved, secretRoots, Nothing) Then
            refusalKind = OfferedPathRefusal.SecretStore
            Return False
        End If
        canonicalPath = resolved
        Return True
    End Function

    Public Shared Function IsPathAllowed(offeredRoots As IEnumerable(Of String),
                                         candidatePath As String,
                                         Optional secretRoots As IEnumerable(Of String) = Nothing,
                                         Optional resolveLink As Func(Of String, String) = Nothing) As Boolean
        If offeredRoots Is Nothing OrElse String.IsNullOrWhiteSpace(candidatePath) Then Return False
        Dim cleaned = candidatePath.Trim().Trim(""""c)
        If cleaned.Length = 0 OrElse cleaned.IndexOf(ChrW(0)) >= 0 Then Return False
        If HasTraversalSegment(cleaned) Then Return False

        Dim canonicalCandidate = ""
        If Not TryResolveCanonicalPath(cleaned, canonicalCandidate, resolveLink) Then Return False

        Dim effectiveSecrets = If(secretRoots, ProtectedSecretStoreRoots())
        If IsSecretStorePath(cleaned, effectiveSecrets, resolveLink) Then Return False
        If IsSecretStorePath(canonicalCandidate, effectiveSecrets, Nothing) Then Return False

        For Each offeredRoot As String In offeredRoots
            Dim canonicalRoot = ""
            Dim refusal = OfferedPathRefusal.None
            If Not ValidateOfferedRoot(offeredRoot, canonicalRoot, refusal, effectiveSecrets, resolveLink) Then Continue For
            If IsSameOrDescendant(canonicalCandidate, canonicalRoot) Then Return True
        Next
        Return False
    End Function

    Public Shared Function IsRelativePathAllowed(offeredRoots As IEnumerable(Of String),
                                                 rootPath As String,
                                                 relativeSubPath As String,
                                                 Optional secretRoots As IEnumerable(Of String) = Nothing,
                                                 Optional resolveLink As Func(Of String, String) = Nothing) As Boolean
        If offeredRoots Is Nothing OrElse String.IsNullOrWhiteSpace(rootPath) Then Return False
        If ContainsParentTraversalSegment(relativeSubPath) Then Return False
        Dim normalizedRoot = NormalizePath(rootPath)
        If normalizedRoot.Length = 0 Then Return False
        Dim combined = If(String.IsNullOrEmpty(relativeSubPath),
                          normalizedRoot,
                          IO.Path.Combine(normalizedRoot, relativeSubPath.Replace("/"c, "\"c)))
        Return IsPathAllowed(offeredRoots, combined, secretRoots, resolveLink)
    End Function

    Public Shared Function IsDriveRoot(candidate As String) As Boolean
        If String.IsNullOrEmpty(candidate) Then Return False
        Dim norm = candidate.Replace("/"c, "\"c)
        Return norm.Length = 3 AndAlso IsDriveLetter(norm(0)) AndAlso norm(1) = ":"c AndAlso norm(2) = "\"c
    End Function

    Public Shared Function StableEntryId(hostPath As String) As String
        Dim norm = NormalizePath(hostPath).ToUpperInvariant()
        If norm.Length = 0 Then Return ""
        Return Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes(norm)), 0, 8).ToLowerInvariant()
    End Function

    Private Shared Function IsVirtualOrSpecialPath(candidate As String) As Boolean
        If QuickViewContent.IsVirtualPath(candidate) OrElse DevicePlace.IsDevicePath(candidate) OrElse
           DevicePlace.IsListPath(candidate) OrElse AddonPlace.IsAddonPath(candidate) OrElse
           NetworkDevices.IsDevicesPath(candidate) Then Return True
        Try
            If Places.IsInsideArchive(candidate) OrElse SecretPlace.IsInside(candidate) Then Return True
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is NotSupportedException
            Return True
        End Try
        Return False
    End Function

    Private Shared Function CombineIfPresent(baseDir As String, ParamArray parts As String()) As String
        If String.IsNullOrWhiteSpace(baseDir) Then Return ""
        Dim current = baseDir
        For Each part In parts
            current = IO.Path.Combine(current, part)
        Next
        Return current
    End Function

    Private Shared Sub AddNormalized(list As List(Of String), seen As HashSet(Of String), raw As String)
        Dim norm = NormalizePath(raw)
        If norm.Length > 0 AndAlso seen.Add(norm) Then list.Add(norm)
    End Sub

    Private Shared Function IsDriveLetter(ch As Char) As Boolean
        Return (ch >= "A"c AndAlso ch <= "Z"c) OrElse (ch >= "a"c AndAlso ch <= "z"c)
    End Function

    Private Shared Function StripExtendedPrefix(candidate As String) As String
        If candidate.StartsWith("\\?\UNC\", StringComparison.OrdinalIgnoreCase) Then
            Return "\\" & candidate.Substring(8)
        End If
        If candidate.StartsWith("\\?\", StringComparison.Ordinal) Then
            Return candidate.Substring(4)
        End If
        Return candidate
    End Function

    Private Shared Function SafeResolveLink(resolver As Func(Of String, String), segmentPath As String) As String
        Try
            Return If(resolver(segmentPath), "")
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is NotSupportedException
            Return ""
        End Try
    End Function

    Friend Shared Function ResolveFileSystemLink(segmentPath As String) As String
        If Directory.Exists(segmentPath) Then
            Dim dirInfo As New DirectoryInfo(segmentPath)
            Dim target = dirInfo.ResolveLinkTarget(returnFinalTarget:=True)
            If target IsNot Nothing Then Return target.FullName
        ElseIf File.Exists(segmentPath) Then
            Dim fileInfo As New FileInfo(segmentPath)
            Dim target = fileInfo.ResolveLinkTarget(returnFinalTarget:=True)
            If target IsNot Nothing Then Return target.FullName
        End If
        Return ""
    End Function

End Class

' Stored entry inside offered.json beside published.json.
Public NotInheritable Class OfferedStoredEntry
    Public Property HostPath As String = ""
    Public Property WorkerName As String = ""
    Public Property Name As String = ""
    Public Property IsReadOnly As Boolean
    Public Property IsDrive As Boolean
    Public Property PinProtected As Boolean
    Public Property ResourceId As String = ""

    Friend Function Clone() As OfferedStoredEntry
        Return New OfferedStoredEntry With {
            .HostPath = If(HostPath, ""),
            .WorkerName = If(WorkerName, ""),
            .Name = If(Name, ""),
            .IsReadOnly = IsReadOnly,
            .IsDrive = IsDrive,
            .PinProtected = PinProtected,
            .ResourceId = If(ResourceId, "")}
    End Function
End Class

Friend NotInheritable Class OfferedStoredState
    Public Property StateKind As OfferedStateKind = OfferedStateKind.Untouched
    Public Property StartedFromPreLink As Boolean
    Public Property HasPersistedState As Boolean
    Public Property Entries As New List(Of OfferedStoredEntry)()
End Class

' Local-only per-PC store for offered.json beside ExchangePublish's published.json.
Public NotInheritable Class OfferedStore

    Public Const RecordsFileName As String = "offered.json"

    Private NotInheritable Class PersistedDto
        Public Property v As Integer = 1
        Public Property mode As String = "untouched"
        Public Property startedFromPreLink As Boolean
        Public Property entries As List(Of OfferedStoredEntry) = New List(Of OfferedStoredEntry)()
    End Class

    Private Shared ReadOnly JsonOpts As New JsonSerializerOptions With {
        .PropertyNameCaseInsensitive = True
    }

    Private ReadOnly _secretsDirectoryProvider As Func(Of String)

    Public Sub New(Optional secretsDirectoryProvider As Func(Of String) = Nothing)
        _secretsDirectoryProvider = If(secretsDirectoryProvider, AddressOf CommanderExchange.SecretsDirectory)
    End Sub

    Public Function FilePath() As String
        Dim dir = _secretsDirectoryProvider.Invoke()
        If String.IsNullOrWhiteSpace(dir) Then Return ""
        Return IO.Path.Combine(dir, RecordsFileName)
    End Function

    ' Pure dormant read: never creates folders or writes files.
    Friend Function Load() As OfferedStoredState
        Dim target = FilePath()
        If target.Length = 0 OrElse Not File.Exists(target) Then Return New OfferedStoredState()
        Try
            Dim dto = JsonSerializer.Deserialize(Of PersistedDto)(File.ReadAllText(target, Encoding.UTF8), JsonOpts)
            If dto Is Nothing Then Return New OfferedStoredState()
            Dim isEdited = String.Equals(dto.mode, "edited", StringComparison.OrdinalIgnoreCase)
            Dim entries As New List(Of OfferedStoredEntry)()
            If dto.entries IsNot Nothing Then
                For Each item In dto.entries
                    If item Is Nothing OrElse String.IsNullOrWhiteSpace(item.HostPath) Then Continue For
                    entries.Add(item.Clone())
                Next
            End If
            Return New OfferedStoredState With {
                .StateKind = If(isEdited, OfferedStateKind.Edited, OfferedStateKind.Untouched),
                .StartedFromPreLink = dto.startedFromPreLink,
                .HasPersistedState = True,
                .Entries = entries}
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is JsonException OrElse TypeOf ex Is Security.SecurityException
            Return New OfferedStoredState()
        End Try
    End Function

    Friend Function Save(state As OfferedStoredState) As Boolean
        If state Is Nothing Then Return False
        Dim target = FilePath()
        If target.Length = 0 Then Return False
        Try
            Dim dto As New PersistedDto With {
                .v = 1,
                .mode = If(state.StateKind = OfferedStateKind.Edited, "edited", "untouched"),
                .startedFromPreLink = state.StartedFromPreLink,
                .entries = If(state.Entries, New List(Of OfferedStoredEntry)()).Select(Function(e) e.Clone()).ToList()}
            SettingsStore.WriteAtomic(target, New UTF8Encoding(False).GetBytes(JsonSerializer.Serialize(dto, JsonOpts) & vbLf))
            Return True
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is Security.SecurityException
            CommanderAppData.LogSaveFailure("ExchangeOffered", target, ex)
            Return False
        End Try
    End Function

    Friend Function ResetToUntouched() As Boolean
        Return Save(New OfferedStoredState With {
            .StateKind = OfferedStateKind.Untouched,
            .StartedFromPreLink = False,
            .HasPersistedState = True,
            .Entries = New List(Of OfferedStoredEntry)()})
    End Function
End Class

Friend NotInheritable Class DefaultExchangeOfferedPorts
    Implements IExchangeOfferedPorts

    Private Const PublishTimeoutMs As Integer = 15000
    Private ReadOnly _shareManagerProvider As Func(Of Boolean)

    Friend Sub New(shareManagerProvider As Func(Of Boolean))
        _shareManagerProvider = shareManagerProvider
    End Sub

    Public Function CurrentEntryId() As String Implements IExchangeOfferedPorts.CurrentEntryId
        If CommanderExchange.State() <> ExchangeState.SignedIn Then Return ""
        Return If(CommanderExchange.Entry()?.EntryId, "")
    End Function

    Public Function IsPersonalActive() As Boolean Implements IExchangeOfferedPorts.IsPersonalActive
        If CommanderExchange.State() <> ExchangeState.SignedIn Then Return False
        Return ExchangeCommands.IsPersonalNow()
    End Function

    Public Function IsConnectionOwner() As Boolean Implements IExchangeOfferedPorts.IsConnectionOwner
        Return ExchangeConnection.IsOwner
    End Function

    Public Function IsShareManagerInstalled() As Boolean Implements IExchangeOfferedPorts.IsShareManagerInstalled
        Return _shareManagerProvider.Invoke()
    End Function

    Public Function EnumerateReadyDrives() As IReadOnlyList(Of OfferedDriveInfo) Implements IExchangeOfferedPorts.EnumerateReadyDrives
        Return OfferedDriveInfo.EnumerateReadyDrives()
    End Function

    Public Function ReadPreLinkRecords(entryId As String) As IReadOnlyList(Of PublishedFolderRecord) Implements IExchangeOfferedPorts.ReadPreLinkRecords
        Return ExchangePublish.ReadRecordsFor(entryId)
    End Function

    Public Function ProtectedSecretRoots() As IReadOnlyList(Of String) Implements IExchangeOfferedPorts.ProtectedSecretRoots
        Return OfferedPathGuard.ProtectedSecretStoreRoots()
    End Function

    Public Function ResolveLink(path As String) As String Implements IExchangeOfferedPorts.ResolveLink
        Return OfferedPathGuard.ResolveFileSystemLink(path)
    End Function

    Public Function FolderExists(path As String) As Boolean Implements IExchangeOfferedPorts.FolderExists
        Return Directory.Exists(path)
    End Function

    Public Function IsNetworkDrive(rootPath As String) As Boolean Implements IExchangeOfferedPorts.IsNetworkDrive
        If String.IsNullOrEmpty(rootPath) Then Return False
        Try
            Return New DriveInfo(rootPath).DriveType = DriveType.Network
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is NotSupportedException
            Return False
        End Try
    End Function

    Public Function CreateWorker() As IExchangeOfferedWorker Implements IExchangeOfferedPorts.CreateWorker
        Return New RealExchangeOfferedWorker(ExchangePublish.NewWorker())
    End Function

    Public Async Function PublishFolderAsync(entryId As String, worker As IExchangeOfferedWorker,
                                             request As ExchangeKitPublishRequest, ct As CancellationToken) As Task(Of OfferedPublishReply) Implements IExchangeOfferedPorts.PublishFolderAsync
        Dim real = TryCast(worker, RealExchangeOfferedWorker)
        If real Is Nothing Then Return Nothing
        Return OfferedPublishReply.FromKit(Await CommanderExchange.Client().PublishFolderAsync(entryId, real.Inner, request, PublishTimeoutMs, ct).ConfigureAwait(False))
    End Function

    Public Async Function UnpublishAsync(entryId As String, resourceId As String, ct As CancellationToken) As Task Implements IExchangeOfferedPorts.UnpublishAsync
        If String.IsNullOrEmpty(entryId) OrElse String.IsNullOrEmpty(resourceId) Then Return
        Try
            Await CommanderExchange.Client().UnpublishAsync(entryId, resourceId, PublishTimeoutMs, ct).ConfigureAwait(False)
        Catch ex As Exception When TypeOf ex Is ExchangeKitSignInRequiredException OrElse TypeOf ex Is OperationCanceledException OrElse
                                   TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is IOException OrElse
                                   TypeOf ex Is TimeoutException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is InvalidOperationException
        End Try
    End Function

    Public Sub RefreshRoles() Implements IExchangeOfferedPorts.RefreshRoles
        CommanderExchange.RefreshRoles()
    End Sub
End Class

' Thread-safe coordinator over OfferedStore, OfferedPathGuard, and ExchangePublish's worker/records.
Public NotInheritable Class ExchangeOfferedCoordinator

    Private ReadOnly _store As OfferedStore
    Private ReadOnly _ports As IExchangeOfferedPorts
    Private ReadOnly _stateGate As New Object()
    Private ReadOnly _applyGate As New SemaphoreSlim(1, 1)

    Private NotInheritable Class PublishedDriveState
        Public EntryId As String = ""
        Public ResourceId As String = ""
        Public WorkerName As String = ""
        Public DisplayName As String = ""
        Public PinProtected As Boolean
        Public Drive As ExchangeKitResourceDrive
        Public PublishedAtUtc As DateTime
    End Class

    Private _knownDrivesInitialized As Boolean
    Private ReadOnly _knownDriveRoots As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
    Private ReadOnly _pendingNewDrives As New List(Of OfferedDriveInfo)()
    Private ReadOnly _announcedByPath As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
    Private ReadOnly _publishedStateByPath As New Dictionary(Of String, PublishedDriveState)(StringComparer.OrdinalIgnoreCase)
    Private _announcedEntryId As String = ""
    Private _lastBlockedPathsSupported As Boolean?
    Private _lastRecycleDeleteSupported As Boolean?
    Private _lastWorkerFailed As Boolean
    Private _serving As Boolean
    Private _lastIsOffering As Boolean

    Friend Property Clock As Func(Of DateTime) = Function() DateTime.UtcNow

    Public Event Changed As EventHandler
    Public Event RolesChanged As EventHandler

    Public Sub New(store As OfferedStore, ports As IExchangeOfferedPorts)
        If store Is Nothing Then Throw New ArgumentNullException(NameOf(store))
        If ports Is Nothing Then Throw New ArgumentNullException(NameOf(ports))
        _store = store
        _ports = ports
    End Sub

    Public ReadOnly Property Producer As OfferedProducer
        Get
            Return If(_ports.IsShareManagerInstalled(), OfferedProducer.ShareManager, OfferedProducer.Commander)
        End Get
    End Property

    ' True while Commander should declare resource-producer for Personal-mode offering.
    Public Function IsOfferingNow() As Boolean
        If Not _ports.IsPersonalActive() OrElse _ports.IsShareManagerInstalled() Then Return False
        SyncLock _stateGate
            If _serving Then Return True
        End SyncLock
        Dim entryId = _ports.CurrentEntryId()
        Dim secrets = _ports.ProtectedSecretRoots()
        Dim blockedSupported As Boolean?
        SyncLock _stateGate
            blockedSupported = _lastBlockedPathsSupported
        End SyncLock
        Dim resolved = ResolveEffectiveEntries(entryId, secrets, blockedSupported)
        Return resolved.Entries.Any(Function(e) e.IsOfferedNow)
    End Function

    ' Pure read for UI and tests: never writes offered.json and never starts a worker.
    Public Function Snapshot(Optional lang As String = Nothing) As OfferedSnapshot
        Dim effectiveLang = If(String.IsNullOrWhiteSpace(lang), SharedPrefs.Language(), lang)
        Dim entryId = _ports.CurrentEntryId()
        Dim isLinkedAndPersonal = _ports.IsPersonalActive()
        Dim shareInstalled = _ports.IsShareManagerInstalled()
        Dim isOwner = _ports.IsConnectionOwner()
        Dim secrets = _ports.ProtectedSecretRoots()

        Dim blockedSupported As Boolean?
        Dim recycleSupported As Boolean?
        Dim workerFailed As Boolean
        Dim pending As IReadOnlyList(Of OfferedDriveInfo)
        SyncLock _stateGate
            blockedSupported = _lastBlockedPathsSupported
            recycleSupported = _lastRecycleDeleteSupported
            workerFailed = _lastWorkerFailed
            pending = _pendingNewDrives.ToArray()
        End SyncLock

        Dim effective = ResolveEffectiveEntries(entryId, secrets, blockedSupported)
        Dim heldByWorker = False
        Dim entriesOut As New List(Of OfferedEntry)(effective.Entries.Count)
        For Each item In effective.Entries
            Dim clone As New OfferedEntry With {
                .Id = item.Id,
                .Name = item.Name,
                .HostPath = item.HostPath,
                .IsDrive = item.IsDrive,
                .IsReadOnly = item.IsReadOnly,
                .PinProtected = item.PinProtected,
                .ResourceId = item.ResourceId,
                .IsOfferedNow = item.IsOfferedNow,
                .HoldReason = item.HoldReason}
            If clone.HoldReason = OfferedHoldReason.WorkerLacksBlockedPaths Then heldByWorker = True
            If shareInstalled Then
                clone.IsOfferedNow = False
                clone.HoldReason = OfferedHoldReason.ShareManagerInstalled
            ElseIf Not isLinkedAndPersonal Then
                clone.IsOfferedNow = False
                clone.HoldReason = If(String.IsNullOrEmpty(entryId), OfferedHoldReason.NotLinked, OfferedHoldReason.StrictMode)
            ElseIf workerFailed AndAlso clone.IsOfferedNow Then
                clone.IsOfferedNow = False
                clone.HoldReason = OfferedHoldReason.WorkerFailed
            ElseIf Not isOwner AndAlso clone.IsOfferedNow Then
                clone.IsOfferedNow = False
                clone.HoldReason = OfferedHoldReason.NotOwner
            End If
            clone.HoldDetail = HoldReasonText(clone.HoldReason, effectiveLang)
            entriesOut.Add(clone)
        Next

        Dim existingPaths As New HashSet(Of String)(entriesOut.Select(Function(e) e.HostPath), StringComparer.OrdinalIgnoreCase)
        Dim available As New List(Of OfferedDriveInfo)()
        For Each drive In SafeDrives()
            Dim canonical = ""
            Dim refusal = OfferedPathRefusal.None
            If Not OfferedPathGuard.ValidateOfferedRoot(drive.RootPath, canonical, refusal, secrets, AddressOf _ports.ResolveLink) Then Continue For
            If Not _ports.FolderExists(canonical) OrElse _ports.IsNetworkDrive(canonical) Then Continue For
            If Not existingPaths.Contains(canonical) Then available.Add(New OfferedDriveInfo(canonical, drive.VolumeLabel, drive.DriveType, drive.FreeBytes, drive.TotalBytes))
        Next

        Dim pendingFiltered = pending.Where(Function(d) Not existingPaths.Contains(d.RootPath)).ToArray()
        Dim warning = ""
        If heldByWorker OrElse (blockedSupported.HasValue AndAlso Not blockedSupported.Value AndAlso isLinkedAndPersonal AndAlso Not shareInstalled) Then
            warning = ExchangeTexts.T("exch.offered.warn.workerNoBlocked", effectiveLang)
        End If

        Return New OfferedSnapshot With {
            .State = effective.StateKind,
            .Producer = If(shareInstalled, OfferedProducer.ShareManager, OfferedProducer.Commander),
            .StartedFromPreLink = effective.StartedFromPreLink,
            .IsPersonalActive = isLinkedAndPersonal,
            .IsEmpty = entriesOut.Count = 0,
            .WorkerBlockedPathsSupported = blockedSupported,
            .WorkerRecycleDeleteSupported = recycleSupported,
            .Entries = entriesOut.AsReadOnly(),
            .PendingNewDrives = pendingFiltered,
            .AvailableDrivesToAdd = available.AsReadOnly(),
            .CanAddAllDrives = effective.StateKind = OfferedStateKind.Edited AndAlso available.Count > 0,
            .WarningText = warning}
    End Function

    Public Function IsTargetPathAllowed(candidatePath As String) As Boolean
        Dim allowed = CurrentlyOfferedRoots()
        If allowed.Count = 0 Then Return False
        Return OfferedPathGuard.IsPathAllowed(allowed, candidatePath, _ports.ProtectedSecretRoots(), AddressOf _ports.ResolveLink)
    End Function

    Public Function IsRelativeTargetPathAllowed(rootPath As String, relativeSubPath As String) As Boolean
        Dim allowed = CurrentlyOfferedRoots()
        If allowed.Count = 0 Then Return False
        Return OfferedPathGuard.IsRelativePathAllowed(allowed, rootPath, relativeSubPath, _ports.ProtectedSecretRoots(), AddressOf _ports.ResolveLink)
    End Function

    ' --- hot-plug drives ------------------------------------------------------------------------------------

    Public Function RefreshDrives() As Boolean
        Dim currentDrives = SafeDrives()
        Dim currentMap As New Dictionary(Of String, OfferedDriveInfo)(StringComparer.OrdinalIgnoreCase)
        For Each d In currentDrives
            If d.RootPath.Length > 0 AndAlso Not currentMap.ContainsKey(d.RootPath) Then currentMap(d.RootPath) = d
        Next

        Dim entryId = _ports.CurrentEntryId()
        Dim secrets = _ports.ProtectedSecretRoots()
        Dim stateKind = EffectiveStateKind(entryId, secrets)
        Dim existingRoots As New HashSet(Of String)(
            ResolveEffectiveEntries(entryId, secrets, CachedBlockedSupported()).Entries.Select(Function(e) e.HostPath),
            StringComparer.OrdinalIgnoreCase)

        Dim changedFlag = False
        SyncLock _stateGate
            If Not _knownDrivesInitialized Then
                _knownDriveRoots.Clear()
                For Each key In currentMap.Keys
                    _knownDriveRoots.Add(key)
                Next
                _knownDrivesInitialized = True
                Return False
            End If

            Dim added As New List(Of OfferedDriveInfo)()
            Dim removed As New List(Of String)()
            For Each kv In currentMap
                If Not _knownDriveRoots.Contains(kv.Key) Then added.Add(kv.Value)
            Next
            For Each known In _knownDriveRoots
                If Not currentMap.ContainsKey(known) Then removed.Add(known)
            Next
            If added.Count = 0 AndAlso removed.Count = 0 Then Return False

            For Each remRoot In removed
                _knownDriveRoots.Remove(remRoot)
                If _pendingNewDrives.RemoveAll(Function(d) String.Equals(d.RootPath, remRoot, StringComparison.OrdinalIgnoreCase)) > 0 Then
                    changedFlag = True
                End If
            Next
            For Each addedDrive As OfferedDriveInfo In added
                _knownDriveRoots.Add(addedDrive.RootPath)
            Next

            If stateKind = OfferedStateKind.Untouched Then
                changedFlag = True
            Else
                For Each addedDrive As OfferedDriveInfo In added
                    Dim canonical = ""
                    Dim refusal = OfferedPathRefusal.None
                    If Not OfferedPathGuard.ValidateOfferedRoot(addedDrive.RootPath, canonical, refusal, secrets, AddressOf _ports.ResolveLink) Then Continue For
                    If existingRoots.Contains(canonical) Then Continue For
                    If Not _pendingNewDrives.Any(Function(p) String.Equals(p.RootPath, canonical, StringComparison.OrdinalIgnoreCase)) Then
                        _pendingNewDrives.Add(New OfferedDriveInfo(canonical, addedDrive.VolumeLabel, addedDrive.DriveType, addedDrive.FreeBytes, addedDrive.TotalBytes))
                        changedFlag = True
                    End If
                Next
            End If
        End SyncLock

        If changedFlag Then RaiseChanged()
        Return changedFlag
    End Function

    Public Async Function RefreshDrivesAsync(Optional ct As CancellationToken = Nothing) As Task(Of Boolean)
        Dim changedFlag = RefreshDrives()
        If changedFlag AndAlso _ports.IsPersonalActive() AndAlso Not _ports.IsShareManagerInstalled() AndAlso
           EffectiveStateKind(_ports.CurrentEntryId(), _ports.ProtectedSecretRoots()) = OfferedStateKind.Untouched Then
            Await ApplyNowAsync(ct).ConfigureAwait(False)
        End If
        Return changedFlag
    End Function

    ' --- local edit calls -----------------------------------------------------------------------------------

    Public Function AddDrive(driveRoot As String, Optional lang As String = Nothing) As OfferedEditResult
        Return AddPathCore(driveRoot, isDriveHint:=True, lang:=lang)
    End Function

    Public Async Function AddDriveAsync(driveRoot As String, Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Await ProbeBlockedSupportIfNeededAsync(driveRoot).ConfigureAwait(False)
        Dim res = AddDrive(driveRoot, lang)
        If res.Ok Then Await ApplyNowAsync(ct).ConfigureAwait(False)
        Return res
    End Function

    Public Function AddFolder(folderPath As String, Optional lang As String = Nothing) As OfferedEditResult
        Return AddPathCore(folderPath, isDriveHint:=False, lang:=lang)
    End Function

    Public Async Function AddFolderAsync(folderPath As String, Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Await ProbeBlockedSupportIfNeededAsync(folderPath).ConfigureAwait(False)
        Dim res = AddFolder(folderPath, lang)
        If res.Ok Then Await ApplyNowAsync(ct).ConfigureAwait(False)
        Return res
    End Function

    Public Function Rename(idOrPath As String, newName As String, Optional lang As String = Nothing) As OfferedEditResult
        Dim effectiveLang = If(String.IsNullOrWhiteSpace(lang), SharedPrefs.Language(), lang)
        If _ports.IsShareManagerInstalled() Then Return RefusedResult(OfferedPathRefusal.ShareManagerInstalled, effectiveLang)
        Dim entryId = _ports.CurrentEntryId()
        Dim secrets = _ports.ProtectedSecretRoots()
        Dim state = MaterializeForEdit(entryId, secrets)
        Dim entry = FindEntry(state.Entries, idOrPath)
        If entry Is Nothing Then Return RefusedResult(OfferedPathRefusal.NotFound, effectiveLang)
        Dim cleaned = CleanDisplayName(newName, entry.HostPath)
        entry.Name = cleaned
        If Not _store.Save(state) Then Return RefusedResult(OfferedPathRefusal.SaveFailed, effectiveLang)
        RaiseChanged()
        Return OfferedEditResult.Success(OfferedPathGuard.StableEntryId(entry.HostPath))
    End Function

    Public Async Function RenameAsync(idOrPath As String, newName As String, Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Dim res = Rename(idOrPath, newName, lang)
        If res.Ok Then Await ApplyNowAsync(ct).ConfigureAwait(False)
        Return res
    End Function

    Public Function SetReadOnly(idOrPath As String, isReadOnly As Boolean, Optional lang As String = Nothing) As OfferedEditResult
        Dim effectiveLang = If(String.IsNullOrWhiteSpace(lang), SharedPrefs.Language(), lang)
        If _ports.IsShareManagerInstalled() Then Return RefusedResult(OfferedPathRefusal.ShareManagerInstalled, effectiveLang)
        Dim entryId = _ports.CurrentEntryId()
        Dim secrets = _ports.ProtectedSecretRoots()
        Dim state = MaterializeForEdit(entryId, secrets)
        Dim entry = FindEntry(state.Entries, idOrPath)
        If entry Is Nothing Then Return RefusedResult(OfferedPathRefusal.NotFound, effectiveLang)
        entry.IsReadOnly = isReadOnly
        If Not _store.Save(state) Then Return RefusedResult(OfferedPathRefusal.SaveFailed, effectiveLang)
        RaiseChanged()
        Return OfferedEditResult.Success(OfferedPathGuard.StableEntryId(entry.HostPath))
    End Function

    Public Async Function SetReadOnlyAsync(idOrPath As String, isReadOnly As Boolean, Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Dim res = SetReadOnly(idOrPath, isReadOnly, lang)
        If res.Ok Then Await ApplyNowAsync(ct).ConfigureAwait(False)
        Return res
    End Function

    ' Removes an entry from offered.json only (published.json is kept intact for Strict mode and PIN preservation).
    Public Function Remove(idOrPath As String, Optional lang As String = Nothing) As OfferedEditResult
        Dim effectiveLang = If(String.IsNullOrWhiteSpace(lang), SharedPrefs.Language(), lang)
        If _ports.IsShareManagerInstalled() Then Return RefusedResult(OfferedPathRefusal.ShareManagerInstalled, effectiveLang)
        Dim entryId = _ports.CurrentEntryId()
        Dim secrets = _ports.ProtectedSecretRoots()
        Dim state = MaterializeForEdit(entryId, secrets)
        Dim entry = FindEntry(state.Entries, idOrPath)
        If entry Is Nothing Then Return RefusedResult(OfferedPathRefusal.NotFound, effectiveLang)
        state.Entries.Remove(entry)
        If Not _store.Save(state) Then Return RefusedResult(OfferedPathRefusal.SaveFailed, effectiveLang)
        RaiseChanged()
        NotifyRoleTransition()
        Return OfferedEditResult.Success(OfferedPathGuard.StableEntryId(entry.HostPath))
    End Function

    Public Async Function RemoveAsync(idOrPath As String, Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Dim res = Remove(idOrPath, lang)
        If res.Ok Then Await ApplyNowAsync(ct).ConfigureAwait(False)
        Return res
    End Function

    Public Function AddAllDrives(Optional lang As String = Nothing) As OfferedEditResult
        Dim effectiveLang = If(String.IsNullOrWhiteSpace(lang), SharedPrefs.Language(), lang)
        If _ports.IsShareManagerInstalled() Then Return RefusedResult(OfferedPathRefusal.ShareManagerInstalled, effectiveLang)
        Dim entryId = _ports.CurrentEntryId()
        Dim secrets = _ports.ProtectedSecretRoots()
        Dim blockedSupported = CachedBlockedSupported()
        Dim state = MaterializeForEdit(entryId, secrets)
        Dim existing As New HashSet(Of String)(state.Entries.Select(Function(e) e.HostPath), StringComparer.OrdinalIgnoreCase)
        Dim takenNames As New List(Of String)(state.Entries.Select(Function(e) e.WorkerName))
        For Each drive In SafeDrives()
            Dim canonical = ""
            Dim refusal = OfferedPathRefusal.None
            If Not OfferedPathGuard.ValidateOfferedRoot(drive.RootPath, canonical, refusal, secrets, AddressOf _ports.ResolveLink) Then Continue For
            If Not _ports.FolderExists(canonical) OrElse _ports.IsNetworkDrive(canonical) Then Continue For
            If blockedSupported.HasValue AndAlso Not blockedSupported.Value AndAlso
               OfferedPathGuard.ContainsSecretStore(canonical, secrets, AddressOf _ports.ResolveLink) Then Continue For
            If existing.Add(canonical) Then
                Dim workerName = ExchangePublish.RootName(canonical, takenNames)
                takenNames.Add(workerName)
                state.Entries.Add(New OfferedStoredEntry With {
                    .HostPath = canonical,
                    .WorkerName = workerName,
                    .Name = DriveDisplayName(canonical, drive.VolumeLabel),
                    .IsReadOnly = False,
                    .IsDrive = True})
            End If
        Next
        If Not _store.Save(state) Then Return RefusedResult(OfferedPathRefusal.SaveFailed, effectiveLang)
        SyncLock _stateGate
            _pendingNewDrives.Clear()
        End SyncLock
        RaiseChanged()
        NotifyRoleTransition()
        Return OfferedEditResult.Success()
    End Function

    Public Async Function AddAllDrivesAsync(Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Dim res = AddAllDrives(lang)
        If res.Ok Then Await ApplyNowAsync(ct).ConfigureAwait(False)
        Return res
    End Function

    Public Function ShowAllDrivesAgain(Optional lang As String = Nothing) As OfferedEditResult
        Dim effectiveLang = If(String.IsNullOrWhiteSpace(lang), SharedPrefs.Language(), lang)
        If _ports.IsShareManagerInstalled() Then Return RefusedResult(OfferedPathRefusal.ShareManagerInstalled, effectiveLang)
        If Not _store.ResetToUntouched() Then Return RefusedResult(OfferedPathRefusal.SaveFailed, effectiveLang)
        SyncLock _stateGate
            _pendingNewDrives.Clear()
        End SyncLock
        RaiseChanged()
        NotifyRoleTransition()
        Return OfferedEditResult.Success()
    End Function

    Public Async Function ShowAllDrivesAgainAsync(Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Dim res = ShowAllDrivesAgain(lang)
        If res.Ok Then Await ApplyNowAsync(ct).ConfigureAwait(False)
        Return res
    End Function

    ' --- applying to the worker & exchange server -----------------------------------------------------------

    Public Async Function ApplyNowAsync(Optional ct As CancellationToken = Nothing) As Task
        Await _applyGate.WaitAsync(ct).ConfigureAwait(False)
        Try
            Await ApplyLockedAsync(ct).ConfigureAwait(False)
        Finally
            _applyGate.Release()
        End Try
        NotifyRoleTransition()
        RaiseChanged()
    End Function

    Public Sub StopForExit()
        Dim shouldStop As Boolean
        SyncLock _stateGate
            shouldStop = _serving
            _serving = False
        End SyncLock
        If Not shouldStop Then Return
        Try
            Dim w = _ports.CreateWorker()
            If w.TryStatus(400) IsNot Nothing Then w.StopSharing(3000)
        Catch ex As Exception When IsWorkerFailure(ex)
        End Try
    End Sub

    Private Async Function ApplyLockedAsync(ct As CancellationToken) As Task
        Dim entryId = _ports.CurrentEntryId()
        Dim canOffer = _ports.IsPersonalActive() AndAlso Not _ports.IsShareManagerInstalled() AndAlso _ports.IsConnectionOwner() AndAlso entryId.Length > 0
        Dim secrets = _ports.ProtectedSecretRoots()

        If Not canOffer Then
            Await WithdrawLockedAsync(secrets, ct).ConfigureAwait(False)
            SyncLock _stateGate
                _lastWorkerFailed = False
            End SyncLock
            Return
        End If

        Dim effective = ResolveEffectiveEntries(entryId, secrets, Nothing)
        Dim candidates = effective.Entries.Where(Function(e) e.HoldReason = OfferedHoldReason.None).ToList()
        If candidates.Count = 0 Then
            Await WithdrawLockedAsync(secrets, ct).ConfigureAwait(False)
            SyncLock _stateGate
                _lastWorkerFailed = False
            End SyncLock
            Return
        End If

        Dim worker As IExchangeOfferedWorker = Nothing
        Dim statusAnswer As ExchangeKitWorkerAnswer = Nothing
        Try
            worker = _ports.CreateWorker()
            statusAnswer = worker.EnsureRunning()
        Catch ex As Exception When IsWorkerFailure(ex)
            statusAnswer = Nothing
        End Try

        If statusAnswer Is Nothing OrElse Not statusAnswer.Ok OrElse statusAnswer.Status Is Nothing Then
            SyncLock _stateGate
                _serving = False
                _lastWorkerFailed = True
            End SyncLock
            Return
        End If

        Dim blockedOk = statusAnswer.Status.BlockedPathsSupported
        Dim recycleOk = statusAnswer.Status.RecycleDeleteSupported
        SyncLock _stateGate
            _lastBlockedPathsSupported = blockedOk
            _lastRecycleDeleteSupported = recycleOk
        End SyncLock

        Dim allowed = If(blockedOk,
                         candidates,
                         candidates.Where(Function(e) Not OfferedPathGuard.ContainsSecretStore(e.HostPath, secrets, AddressOf _ports.ResolveLink)).ToList())

        If allowed.Count = 0 Then
            Await WithdrawLockedAsync(secrets, ct, worker, blockedOk).ConfigureAwait(False)
            SyncLock _stateGate
                _lastWorkerFailed = False
            End SyncLock
            Return
        End If

        ' AccessPin is always Nothing so pre-link folders keep the lock the worker already holds.
        Dim folders = allowed.Select(Function(e) New ExchangeKitSharedFolder With {
            .Name = e.WorkerName,
            .HostPath = e.HostPath,
            .[ReadOnly] = e.IsReadOnly,
            .AccessPin = Nothing}).ToList()

        Dim setOk = False
        Dim startOk = False
        Try
            Dim setAnswer = worker.SetSharedFolders(folders, secrets)
            setOk = setAnswer IsNot Nothing AndAlso setAnswer.Ok
            If setOk Then
                Dim startAnswer = worker.StartSharing()
                startOk = startAnswer IsNot Nothing AndAlso startAnswer.Ok AndAlso startAnswer.Status IsNot Nothing AndAlso startAnswer.Status.Running
            Else
                worker.StopSharing()
            End If
        Catch ex As Exception When IsWorkerFailure(ex)
            setOk = False
            startOk = False
        End Try

        If Not setOk OrElse Not startOk Then
            SyncLock _stateGate
                _serving = False
                _lastWorkerFailed = True
            End SyncLock
            Return
        End If

        SyncLock _stateGate
            _serving = True
            _lastWorkerFailed = False
        End SyncLock

        Dim desiredByPath As New Dictionary(Of String, EffectiveEntry)(StringComparer.OrdinalIgnoreCase)
        For Each e In allowed
            desiredByPath(e.HostPath) = e
        Next

        Dim staleToWithdraw As New List(Of Tuple(Of String, String))()
        Dim previousByPath As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        SyncLock _stateGate
            Dim oldEntry = _announcedEntryId
            For Each kv In _announcedByPath
                previousByPath(kv.Key) = kv.Value
                Dim wanted As EffectiveEntry = Nothing
                If Not String.Equals(oldEntry, entryId, StringComparison.Ordinal) OrElse Not desiredByPath.TryGetValue(kv.Key, wanted) OrElse
                   (wanted.ResourceId.Length > 0 AndAlso Not String.Equals(wanted.ResourceId, kv.Value, StringComparison.Ordinal)) Then
                    staleToWithdraw.Add(Tuple.Create(oldEntry, kv.Value))
                End If
            Next
        End SyncLock

        For Each stale In staleToWithdraw
            Await _ports.UnpublishAsync(stale.Item1, stale.Item2, ct).ConfigureAwait(False)
            SyncLock _stateGate
                Dim keys = _announcedByPath.Where(Function(kv) String.Equals(kv.Value, stale.Item2, StringComparison.Ordinal)).Select(Function(kv) kv.Key).ToList()
                For Each k In keys
                    _announcedByPath.Remove(k)
                    _publishedStateByPath.Remove(k)
                Next
            End SyncLock
        Next

        Dim drivesByRoot As New Dictionary(Of String, OfferedDriveInfo)(StringComparer.OrdinalIgnoreCase)
        For Each d In SafeDrives()
            If d.RootPath.Length > 0 AndAlso Not drivesByRoot.ContainsKey(d.RootPath) Then drivesByRoot(d.RootPath) = d
        Next
        Dim nowUtc = Clock.Invoke()
        Dim newResourceIds As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        For Each e In allowed
            Dim existingId = e.ResourceId
            If existingId.Length = 0 Then previousByPath.TryGetValue(e.HostPath, existingId)
            If existingId Is Nothing Then existingId = ""
            Dim driveMeta As ExchangeKitResourceDrive = Nothing
            If e.IsDrive AndAlso OfferedPathGuard.IsDriveRoot(e.HostPath) Then
                Dim info As OfferedDriveInfo = Nothing
                If drivesByRoot.TryGetValue(e.HostPath, info) Then
                    driveMeta = info.ToKitDrive()
                Else
                    driveMeta = New ExchangeKitResourceDrive(e.HostPath.Substring(0, 1), "", ExchangeKitResourceDrive.DriveTypeOther)
                End If
            End If
            Dim prevState As PublishedDriveState = Nothing
            SyncLock _stateGate
                _publishedStateByPath.TryGetValue(e.HostPath, prevState)
            End SyncLock
            If prevState IsNot Nothing AndAlso
               String.Equals(prevState.EntryId, entryId, StringComparison.Ordinal) AndAlso
               String.Equals(prevState.ResourceId, existingId, StringComparison.Ordinal) AndAlso
               String.Equals(prevState.WorkerName, e.WorkerName, StringComparison.Ordinal) AndAlso
               String.Equals(prevState.DisplayName, e.Name, StringComparison.Ordinal) AndAlso
               prevState.PinProtected = e.PinProtected AndAlso
               ExchangeKitResourceDrive.NonSpaceEquals(prevState.Drive, driveMeta) Then
                If driveMeta Is Nothing OrElse Not ExchangeKitResourceDrive.ShouldRepublishSpaceOnly(prevState.Drive, driveMeta, nowUtc - prevState.PublishedAtUtc) Then
                    Continue For
                End If
            End If
            Try
                Dim result = Await _ports.PublishFolderAsync(
                    entryId,
                    worker,
                    New ExchangeKitPublishRequest With {
                        .FolderName = e.WorkerName,
                        .DisplayName = e.Name,
                        .ResourceId = existingId,
                        .RequirePin = e.PinProtected,
                        .Drive = driveMeta},
                    ct).ConfigureAwait(False)
                If result IsNot Nothing AndAlso result.Outcome = ExchangeKitPublishOutcome.Published AndAlso Not String.IsNullOrEmpty(result.ResourceId) Then
                    SyncLock _stateGate
                        _announcedEntryId = entryId
                        _announcedByPath(e.HostPath) = result.ResourceId
                        _publishedStateByPath(e.HostPath) = New PublishedDriveState With {
                            .EntryId = entryId,
                            .ResourceId = result.ResourceId,
                            .WorkerName = e.WorkerName,
                            .DisplayName = e.Name,
                            .PinProtected = e.PinProtected,
                            .Drive = driveMeta,
                            .PublishedAtUtc = nowUtc}
                    End SyncLock
                    If effective.StateKind = OfferedStateKind.Edited AndAlso e.ResourceId.Length = 0 Then
                        newResourceIds(e.HostPath) = result.ResourceId
                    End If
                End If
            Catch ex As Exception When TypeOf ex Is ExchangeKitSignInRequiredException OrElse TypeOf ex Is OperationCanceledException OrElse
                                       TypeOf ex Is Net.Sockets.SocketException OrElse IsWorkerFailure(ex)
            End Try
        Next

        If newResourceIds.Count > 0 Then PersistAssignedResourceIds(newResourceIds)
    End Function

    Private Async Function WithdrawLockedAsync(secrets As IReadOnlyList(Of String), ct As CancellationToken,
                                               Optional existingWorker As IExchangeOfferedWorker = Nothing,
                                               Optional blockedSupportedOverride As Boolean? = Nothing) As Task
        Dim toUnpublish As New List(Of Tuple(Of String, String))()
        Dim wasServing As Boolean
        Dim cachedBlocked As Boolean?
        SyncLock _stateGate
            wasServing = _serving
            cachedBlocked = _lastBlockedPathsSupported
            For Each kv In _announcedByPath
                If Not String.IsNullOrEmpty(_announcedEntryId) AndAlso Not String.IsNullOrEmpty(kv.Value) Then
                    toUnpublish.Add(Tuple.Create(_announcedEntryId, kv.Value))
                End If
            Next
            _announcedByPath.Clear()
            _publishedStateByPath.Clear()
            _announcedEntryId = ""
            _serving = False
        End SyncLock

        For Each pair In toUnpublish
            Await _ports.UnpublishAsync(pair.Item1, pair.Item2, ct).ConfigureAwait(False)
        Next

        If Not wasServing AndAlso existingWorker Is Nothing Then Return
        Try
            Dim w = If(existingWorker, _ports.CreateWorker())
            Dim status = If(existingWorker IsNot Nothing, Nothing, w.TryStatus(400))
            If existingWorker IsNot Nothing OrElse status IsNot Nothing Then
                Dim blockedOk = If(blockedSupportedOverride, If(status?.Status IsNot Nothing, status.Status.BlockedPathsSupported, If(cachedBlocked, False)))
                If blockedOk Then w.SetSharedFolders(Array.Empty(Of ExchangeKitSharedFolder)(), secrets)
                w.StopSharing()
            End If
        Catch ex As Exception When IsWorkerFailure(ex)
        End Try
    End Function

    ' --- helpers --------------------------------------------------------------------------------------------

    Private NotInheritable Class EffectiveEntry
        Public Id As String = ""
        Public HostPath As String = ""
        Public WorkerName As String = ""
        Public Name As String = ""
        Public IsDrive As Boolean
        Public IsReadOnly As Boolean
        Public PinProtected As Boolean
        Public ResourceId As String = ""
        Public IsOfferedNow As Boolean
        Public HoldReason As OfferedHoldReason = OfferedHoldReason.None
    End Class

    Private NotInheritable Class EffectiveList
        Public StateKind As OfferedStateKind
        Public StartedFromPreLink As Boolean
        Public Entries As New List(Of EffectiveEntry)()
    End Class

    Private Function AddPathCore(rawPath As String, isDriveHint As Boolean, lang As String) As OfferedEditResult
        Dim effectiveLang = If(String.IsNullOrWhiteSpace(lang), SharedPrefs.Language(), lang)
        If _ports.IsShareManagerInstalled() Then Return RefusedResult(OfferedPathRefusal.ShareManagerInstalled, effectiveLang)
        Dim secrets = _ports.ProtectedSecretRoots()
        Dim canonical = ""
        Dim refusal = OfferedPathRefusal.None
        If Not OfferedPathGuard.ValidateOfferedRoot(rawPath, canonical, refusal, secrets, AddressOf _ports.ResolveLink) Then
            Return RefusedResult(refusal, effectiveLang)
        End If
        If Not _ports.FolderExists(canonical) Then Return RefusedResult(OfferedPathRefusal.NotFound, effectiveLang)
        Dim root = IO.Path.GetPathRoot(canonical)
        If _ports.IsNetworkDrive(root) Then Return RefusedResult(OfferedPathRefusal.InvalidPath, effectiveLang)

        Dim blockedSupported = CachedBlockedSupported()
        If blockedSupported.HasValue AndAlso Not blockedSupported.Value AndAlso
           OfferedPathGuard.ContainsSecretStore(canonical, secrets, AddressOf _ports.ResolveLink) Then
            Return RefusedResult(OfferedPathRefusal.WorkerLacksBlockedPaths, effectiveLang)
        End If

        Dim entryId = _ports.CurrentEntryId()
        Dim state = MaterializeForEdit(entryId, secrets)
        Dim existing = state.Entries.FirstOrDefault(Function(e) String.Equals(e.HostPath, canonical, StringComparison.OrdinalIgnoreCase))
        If existing IsNot Nothing Then
            RemovePending(canonical)
            Return OfferedEditResult.Success(OfferedPathGuard.StableEntryId(canonical))
        End If

        Dim isDrive = isDriveHint OrElse OfferedPathGuard.IsDriveRoot(canonical)
        Dim preLink = SafePreLinkRecords(entryId).FirstOrDefault(
            Function(r) String.Equals(OfferedPathGuard.NormalizePath(r.HostPath), canonical, StringComparison.OrdinalIgnoreCase))
        Dim takenNames = state.Entries.Select(Function(e) e.WorkerName).ToList()
        Dim workerName = If(preLink IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(preLink.Name),
                            preLink.Name,
                            ExchangePublish.RootName(canonical, takenNames))
        Dim displayName As String
        Dim isReadOnly As Boolean
        Dim pinProtected = False
        Dim resourceId = ""

        If preLink IsNot Nothing Then
            displayName = If(Not String.IsNullOrWhiteSpace(preLink.DisplayName), preLink.DisplayName.Trim(), workerName)
            isReadOnly = preLink.ReadOnly
            pinProtected = preLink.PinProtected
            resourceId = If(preLink.ResourceId, "")
        ElseIf isDrive Then
            Dim info = SafeDrives().FirstOrDefault(Function(d) String.Equals(d.RootPath, canonical, StringComparison.OrdinalIgnoreCase))
            displayName = DriveDisplayName(canonical, If(info?.VolumeLabel, ""))
            isReadOnly = False
        Else
            displayName = ExchangePublish.RootName(canonical, Array.Empty(Of String)())
            isReadOnly = False
        End If

        state.Entries.Add(New OfferedStoredEntry With {
            .HostPath = canonical,
            .WorkerName = workerName,
            .Name = displayName,
            .IsReadOnly = isReadOnly,
            .IsDrive = isDrive,
            .PinProtected = pinProtected,
            .ResourceId = resourceId})
        If Not _store.Save(state) Then Return RefusedResult(OfferedPathRefusal.SaveFailed, effectiveLang)
        RemovePending(canonical)
        RaiseChanged()
        NotifyRoleTransition()
        Return OfferedEditResult.Success(OfferedPathGuard.StableEntryId(canonical))
    End Function

    Private Async Function ProbeBlockedSupportIfNeededAsync(rawPath As String) As Task
        If CachedBlockedSupported().HasValue Then Return
        If Not _ports.IsPersonalActive() OrElse _ports.IsShareManagerInstalled() OrElse Not _ports.IsConnectionOwner() Then Return
        Dim secrets = _ports.ProtectedSecretRoots()
        Dim canonical = ""
        Dim refusal = OfferedPathRefusal.None
        If Not OfferedPathGuard.ValidateOfferedRoot(rawPath, canonical, refusal, secrets, AddressOf _ports.ResolveLink) Then Return
        If Not OfferedPathGuard.ContainsSecretStore(canonical, secrets, AddressOf _ports.ResolveLink) Then Return
        Await _applyGate.WaitAsync().ConfigureAwait(False)
        Try
            If CachedBlockedSupported().HasValue Then Return
            Dim w = _ports.CreateWorker()
            Dim status = w.EnsureRunning()
            If status IsNot Nothing AndAlso status.Ok AndAlso status.Status IsNot Nothing Then
                SyncLock _stateGate
                    _lastBlockedPathsSupported = status.Status.BlockedPathsSupported
                    _lastRecycleDeleteSupported = status.Status.RecycleDeleteSupported
                End SyncLock
            End If
        Catch ex As Exception When IsWorkerFailure(ex)
        Finally
            _applyGate.Release()
        End Try
    End Function

    Private Function ResolveEffectiveEntries(entryId As String, secrets As IReadOnlyList(Of String),
                                             blockedSupported As Boolean?) As EffectiveList
        Dim stored = _store.Load()
        If stored.HasPersistedState Then
            If stored.StateKind = OfferedStateKind.Untouched Then
                Return BuildUntouchedEffective(secrets, blockedSupported)
            End If
            Return BuildEditedEffective(stored.Entries, stored.StartedFromPreLink, secrets, blockedSupported)
        End If
        Dim preLink = BuildPreLinkEntries(entryId, secrets)
        If preLink.Count > 0 Then
            Return BuildEditedEffective(preLink, True, secrets, blockedSupported)
        End If
        Return BuildUntouchedEffective(secrets, blockedSupported)
    End Function

    Private Function BuildUntouchedEffective(secrets As IReadOnlyList(Of String), blockedSupported As Boolean?) As EffectiveList
        Dim res As New EffectiveList With {.StateKind = OfferedStateKind.Untouched, .StartedFromPreLink = False}
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim takenNames As New List(Of String)()
        For Each drive In SafeDrives()
            Dim canonical = ""
            Dim refusal = OfferedPathRefusal.None
            If Not OfferedPathGuard.ValidateOfferedRoot(drive.RootPath, canonical, refusal, secrets, AddressOf _ports.ResolveLink) Then Continue For
            If Not _ports.FolderExists(canonical) OrElse _ports.IsNetworkDrive(canonical) Then Continue For
            If Not seen.Add(canonical) Then Continue For
            Dim workerName = ExchangePublish.RootName(canonical, takenNames)
            takenNames.Add(workerName)
            Dim hold = OfferedHoldReason.None
            If blockedSupported.HasValue AndAlso Not blockedSupported.Value AndAlso
               OfferedPathGuard.ContainsSecretStore(canonical, secrets, AddressOf _ports.ResolveLink) Then
                hold = OfferedHoldReason.WorkerLacksBlockedPaths
            End If
            res.Entries.Add(New EffectiveEntry With {
                .Id = OfferedPathGuard.StableEntryId(canonical),
                .HostPath = canonical,
                .WorkerName = workerName,
                .Name = DriveDisplayName(canonical, drive.VolumeLabel),
                .IsDrive = True,
                .IsReadOnly = False,
                .IsOfferedNow = hold = OfferedHoldReason.None,
                .HoldReason = hold})
        Next
        Return res
    End Function

    Private Function BuildEditedEffective(entries As IEnumerable(Of OfferedStoredEntry), startedFromPreLink As Boolean,
                                          secrets As IReadOnlyList(Of String), blockedSupported As Boolean?) As EffectiveList
        Dim res As New EffectiveList With {.StateKind = OfferedStateKind.Edited, .StartedFromPreLink = startedFromPreLink}
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim takenNames As New List(Of String)()
        For Each item In entries
            If item Is Nothing Then Continue For
            Dim canonical = ""
            Dim refusal = OfferedPathRefusal.None
            Dim valid = OfferedPathGuard.ValidateOfferedRoot(item.HostPath, canonical, refusal, secrets, AddressOf _ports.ResolveLink)
            If Not valid Then
                Dim norm = OfferedPathGuard.NormalizePath(item.HostPath)
                If norm.Length = 0 OrElse Not seen.Add(norm) Then Continue For
                res.Entries.Add(New EffectiveEntry With {
                    .Id = OfferedPathGuard.StableEntryId(norm),
                    .HostPath = norm,
                    .WorkerName = If(item.WorkerName, ""),
                    .Name = CleanDisplayName(item.Name, norm),
                    .IsDrive = item.IsDrive OrElse OfferedPathGuard.IsDriveRoot(norm),
                    .IsReadOnly = item.IsReadOnly,
                    .PinProtected = item.PinProtected,
                    .ResourceId = If(item.ResourceId, ""),
                    .IsOfferedNow = False,
                    .HoldReason = OfferedHoldReason.BlockedPath})
                Continue For
            End If
            If Not seen.Add(canonical) Then Continue For
            Dim workerName = If(String.IsNullOrWhiteSpace(item.WorkerName), ExchangePublish.RootName(canonical, takenNames), item.WorkerName)
            takenNames.Add(workerName)
            Dim hold = OfferedHoldReason.None
            If Not _ports.FolderExists(canonical) Then
                hold = OfferedHoldReason.Missing
            ElseIf _ports.IsNetworkDrive(IO.Path.GetPathRoot(canonical)) Then
                hold = OfferedHoldReason.BlockedPath
            ElseIf blockedSupported.HasValue AndAlso Not blockedSupported.Value AndAlso
                   OfferedPathGuard.ContainsSecretStore(canonical, secrets, AddressOf _ports.ResolveLink) Then
                hold = OfferedHoldReason.WorkerLacksBlockedPaths
            End If
            res.Entries.Add(New EffectiveEntry With {
                .Id = OfferedPathGuard.StableEntryId(canonical),
                .HostPath = canonical,
                .WorkerName = workerName,
                .Name = CleanDisplayName(item.Name, canonical),
                .IsDrive = item.IsDrive OrElse OfferedPathGuard.IsDriveRoot(canonical),
                .IsReadOnly = item.IsReadOnly,
                .PinProtected = item.PinProtected,
                .ResourceId = If(item.ResourceId, ""),
                .IsOfferedNow = hold = OfferedHoldReason.None,
                .HoldReason = hold})
        Next
        Return res
    End Function

    Private Function MaterializeForEdit(entryId As String, secrets As IReadOnlyList(Of String)) As OfferedStoredState
        Dim stored = _store.Load()
        If stored.HasPersistedState AndAlso stored.StateKind = OfferedStateKind.Edited Then
            Dim cleaned As New List(Of OfferedStoredEntry)()
            Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
            For Each item In stored.Entries
                Dim canonical = ""
                Dim refusal = OfferedPathRefusal.None
                If Not OfferedPathGuard.ValidateOfferedRoot(item.HostPath, canonical, refusal, secrets, AddressOf _ports.ResolveLink) Then Continue For
                If Not seen.Add(canonical) Then Continue For
                Dim clone = item.Clone()
                clone.HostPath = canonical
                cleaned.Add(clone)
            Next
            stored.Entries = cleaned
            Return stored
        End If
        Dim preLink = If(stored.HasPersistedState, New List(Of OfferedStoredEntry)(), BuildPreLinkEntries(entryId, secrets))
        If preLink.Count > 0 Then
            Return New OfferedStoredState With {
                .StateKind = OfferedStateKind.Edited,
                .StartedFromPreLink = True,
                .HasPersistedState = True,
                .Entries = preLink}
        End If
        Dim untouched = BuildUntouchedEffective(secrets, Nothing)
        Return New OfferedStoredState With {
            .StateKind = OfferedStateKind.Edited,
            .StartedFromPreLink = False,
            .HasPersistedState = True,
            .Entries = untouched.Entries.Select(Function(e) New OfferedStoredEntry With {
                .HostPath = e.HostPath,
                .WorkerName = e.WorkerName,
                .Name = e.Name,
                .IsDrive = e.IsDrive,
                .IsReadOnly = e.IsReadOnly}).ToList()}
    End Function

    Private Function BuildPreLinkEntries(entryId As String, secrets As IReadOnlyList(Of String)) As List(Of OfferedStoredEntry)
        Dim list As New List(Of OfferedStoredEntry)()
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim takenNames As New List(Of String)()
        For Each r In SafePreLinkRecords(entryId)
            If r Is Nothing OrElse String.IsNullOrWhiteSpace(r.HostPath) Then Continue For
            Dim canonical = ""
            Dim refusal = OfferedPathRefusal.None
            If Not OfferedPathGuard.ValidateOfferedRoot(r.HostPath, canonical, refusal, secrets, AddressOf _ports.ResolveLink) Then Continue For
            If Not seen.Add(canonical) Then Continue For
            Dim workerName = If(String.IsNullOrWhiteSpace(r.Name), ExchangePublish.RootName(canonical, takenNames), r.Name)
            takenNames.Add(workerName)
            Dim display = If(Not String.IsNullOrWhiteSpace(r.DisplayName), r.DisplayName.Trim(), workerName)
            list.Add(New OfferedStoredEntry With {
                .HostPath = canonical,
                .WorkerName = workerName,
                .Name = display,
                .IsReadOnly = r.ReadOnly,
                .IsDrive = OfferedPathGuard.IsDriveRoot(canonical),
                .PinProtected = r.PinProtected,
                .ResourceId = If(r.ResourceId, "")})
        Next
        Return list
    End Function

    Private Sub PersistAssignedResourceIds(newIds As Dictionary(Of String, String))
        Dim stored = _store.Load()
        If Not stored.HasPersistedState OrElse stored.StateKind <> OfferedStateKind.Edited Then Return
        Dim changed = False
        For Each item In stored.Entries
            Dim norm = OfferedPathGuard.NormalizePath(item.HostPath)
            Dim id = ""
            If String.IsNullOrEmpty(item.ResourceId) AndAlso newIds.TryGetValue(norm, id) AndAlso id.Length > 0 Then
                item.ResourceId = id
                changed = True
            End If
        Next
        If changed Then _store.Save(stored)
    End Sub

    Private Function EffectiveStateKind(entryId As String, secrets As IReadOnlyList(Of String)) As OfferedStateKind
        Dim stored = _store.Load()
        If stored.HasPersistedState Then Return stored.StateKind
        Return If(BuildPreLinkEntries(entryId, secrets).Count > 0, OfferedStateKind.Edited, OfferedStateKind.Untouched)
    End Function

    Private Function CurrentlyOfferedRoots() As IReadOnlyList(Of String)
        If Not _ports.IsPersonalActive() OrElse _ports.IsShareManagerInstalled() Then Return Array.Empty(Of String)()
        Dim effective = ResolveEffectiveEntries(_ports.CurrentEntryId(), _ports.ProtectedSecretRoots(), CachedBlockedSupported())
        Return effective.Entries.Where(Function(e) e.IsOfferedNow).Select(Function(e) e.HostPath).ToArray()
    End Function

    Private Function CachedBlockedSupported() As Boolean?
        SyncLock _stateGate
            Return _lastBlockedPathsSupported
        End SyncLock
    End Function

    Private Shared Function FindEntry(entries As List(Of OfferedStoredEntry), idOrPath As String) As OfferedStoredEntry
        If String.IsNullOrWhiteSpace(idOrPath) Then Return Nothing
        Dim trimmed = idOrPath.Trim()
        Dim byId = entries.FirstOrDefault(Function(e) String.Equals(OfferedPathGuard.StableEntryId(e.HostPath), trimmed, StringComparison.OrdinalIgnoreCase))
        If byId IsNot Nothing Then Return byId
        Dim norm = OfferedPathGuard.NormalizePath(trimmed)
        If norm.Length = 0 Then Return Nothing
        Return entries.FirstOrDefault(Function(e) String.Equals(OfferedPathGuard.NormalizePath(e.HostPath), norm, StringComparison.OrdinalIgnoreCase))
    End Function

    Private Shared Function CleanDisplayName(newName As String, hostPath As String) As String
        Dim trimmed = If(newName, "").Trim()
        If trimmed.Length > 0 Then Return trimmed
        If OfferedPathGuard.IsDriveRoot(hostPath) Then Return DriveDisplayName(hostPath, "")
        Return ExchangePublish.RootName(hostPath, Array.Empty(Of String)())
    End Function

    Private Shared Function DriveDisplayName(rootPath As String, volumeLabel As String) As String
        Dim label = If(volumeLabel, "").Trim()
        If label.Length > 0 Then Return label & " (" & rootPath.TrimEnd("\"c) & ")"
        Return rootPath
    End Function

    Private Function SafeDrives() As IReadOnlyList(Of OfferedDriveInfo)
        Try
            Dim drives = _ports.EnumerateReadyDrives()
            Return If(drives, Array.Empty(Of OfferedDriveInfo)())
        Catch
            Return Array.Empty(Of OfferedDriveInfo)()
        End Try
    End Function

    Private Function SafePreLinkRecords(entryId As String) As IReadOnlyList(Of PublishedFolderRecord)
        Try
            Dim records = _ports.ReadPreLinkRecords(entryId)
            Return If(records, Array.Empty(Of PublishedFolderRecord)())
        Catch
            Return Array.Empty(Of PublishedFolderRecord)()
        End Try
    End Function

    Private Sub RemovePending(canonical As String)
        SyncLock _stateGate
            _pendingNewDrives.RemoveAll(Function(d) String.Equals(d.RootPath, canonical, StringComparison.OrdinalIgnoreCase))
        End SyncLock
    End Sub

    Private Sub NotifyRoleTransition()
        Dim nowOffering = IsOfferingNow()
        Dim changed = False
        SyncLock _stateGate
            If nowOffering <> _lastIsOffering Then
                _lastIsOffering = nowOffering
                changed = True
            End If
        End SyncLock
        If changed Then
            _ports.RefreshRoles()
            Try
                RaiseEvent RolesChanged(Me, EventArgs.Empty)
            Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            End Try
        End If
    End Sub

    Private Sub RaiseChanged()
        Try
            RaiseEvent Changed(Me, EventArgs.Empty)
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
        End Try
    End Sub

    Private Shared Function IsWorkerFailure(ex As Exception) As Boolean
        Return TypeOf ex Is IOException OrElse TypeOf ex Is TimeoutException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
               TypeOf ex Is ComponentModel.Win32Exception OrElse TypeOf ex Is ArgumentException OrElse
               TypeOf ex Is InvalidOperationException OrElse TypeOf ex Is JsonException
    End Function

    Private Shared Function RefusedResult(refusal As OfferedPathRefusal, lang As String) As OfferedEditResult
        Return OfferedEditResult.Failed(refusal, RefusalText(refusal, lang))
    End Function

    Public Shared Function RefusalText(refusal As OfferedPathRefusal, Optional lang As String = Nothing) As String
        Dim effectiveLang = If(String.IsNullOrWhiteSpace(lang), SharedPrefs.Language(), lang)
        Select Case refusal
            Case OfferedPathRefusal.None : Return ""
            Case OfferedPathRefusal.SecretStore : Return ExchangeTexts.T("exch.offered.refused.secretStore", effectiveLang)
            Case OfferedPathRefusal.Traversal : Return ExchangeTexts.T("exch.offered.refused.traversal", effectiveLang)
            Case OfferedPathRefusal.NotFound : Return ExchangeTexts.T("exch.offered.refused.notFound", effectiveLang)
            Case OfferedPathRefusal.WorkerLacksBlockedPaths : Return ExchangeTexts.T("exch.offered.refused.workerNoBlocked", effectiveLang)
            Case OfferedPathRefusal.ShareManagerInstalled : Return ExchangeTexts.T("exch.offered.refused.shareManager", effectiveLang)
            Case OfferedPathRefusal.SaveFailed : Return ExchangeTexts.T("exch.offered.refused.saveFailed", effectiveLang)
            Case Else : Return ExchangeTexts.T("exch.offered.refused.invalidPath", effectiveLang)
        End Select
    End Function

    Public Shared Function HoldReasonText(reason As OfferedHoldReason, Optional lang As String = Nothing) As String
        Dim effectiveLang = If(String.IsNullOrWhiteSpace(lang), SharedPrefs.Language(), lang)
        Select Case reason
            Case OfferedHoldReason.None : Return ""
            Case OfferedHoldReason.NotLinked : Return ExchangeTexts.T("exch.offered.hold.notLinked", effectiveLang)
            Case OfferedHoldReason.StrictMode : Return ExchangeTexts.T("exch.offered.hold.strict", effectiveLang)
            Case OfferedHoldReason.ShareManagerInstalled : Return ExchangeTexts.T("exch.offered.refused.shareManager", effectiveLang)
            Case OfferedHoldReason.WorkerLacksBlockedPaths : Return ExchangeTexts.T("exch.offered.refused.workerNoBlocked", effectiveLang)
            Case OfferedHoldReason.BlockedPath : Return ExchangeTexts.T("exch.offered.refused.secretStore", effectiveLang)
            Case OfferedHoldReason.Missing : Return ExchangeTexts.T("exch.offered.refused.notFound", effectiveLang)
            Case OfferedHoldReason.WorkerFailed : Return ExchangeTexts.T("exch.offered.hold.workerFailed", effectiveLang)
            Case OfferedHoldReason.NotOwner : Return ExchangeTexts.T("exch.offered.hold.notOwner", effectiveLang)
            Case Else : Return ""
        End Select
    End Function
End Class

Public Module ExchangeOffered

    Private ReadOnly _gate As New Object()
    Private _shareManagerInstalled As Boolean
    Private _coordinator As ExchangeOfferedCoordinator

    Public Event Changed As EventHandler
    Public Event RolesChanged As EventHandler

    Private Function CurrentCoordinator() As ExchangeOfferedCoordinator
        SyncLock _gate
            If _coordinator Is Nothing Then
                _coordinator = CreateCoordinator(New OfferedStore(), New DefaultExchangeOfferedPorts(Function() Volatile.Read(_shareManagerInstalled)))
            End If
            Return _coordinator
        End SyncLock
    End Function

    Private Function CreateCoordinator(store As OfferedStore, ports As IExchangeOfferedPorts) As ExchangeOfferedCoordinator
        Dim coord As New ExchangeOfferedCoordinator(store, ports)
        AddHandler coord.Changed, AddressOf OnCoordinatorChanged
        AddHandler coord.RolesChanged, AddressOf OnCoordinatorRolesChanged
        Return coord
    End Function

    Private Sub OnCoordinatorChanged(sender As Object, e As EventArgs)
        RaiseEvent Changed(Nothing, EventArgs.Empty)
    End Sub

    Private Sub OnCoordinatorRolesChanged(sender As Object, e As EventArgs)
        RaiseEvent RolesChanged(Nothing, EventArgs.Empty)
    End Sub

    Public ReadOnly Property Producer As OfferedProducer
        Get
            Return CurrentCoordinator().Producer
        End Get
    End Property

    ' Asked outside the lock: the answer takes CommanderExchange's lock, whose holder may be asking here.
    Public Function IsOfferingNow() As Boolean
        Dim coordinator As ExchangeOfferedCoordinator
        SyncLock _gate
            coordinator = _coordinator
        End SyncLock
        Return coordinator IsNot Nothing AndAlso coordinator.IsOfferingNow()
    End Function

    Public Function Snapshot(Optional lang As String = Nothing) As OfferedSnapshot
        Return CurrentCoordinator().Snapshot(lang)
    End Function

    Public Function AddDrive(driveRoot As String, Optional lang As String = Nothing) As OfferedEditResult
        Return CurrentCoordinator().AddDrive(driveRoot, lang)
    End Function

    Public Function AddDriveAsync(driveRoot As String, Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Return CurrentCoordinator().AddDriveAsync(driveRoot, lang, ct)
    End Function

    Public Function AddFolder(folderPath As String, Optional lang As String = Nothing) As OfferedEditResult
        Return CurrentCoordinator().AddFolder(folderPath, lang)
    End Function

    Public Function AddFolderAsync(folderPath As String, Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Return CurrentCoordinator().AddFolderAsync(folderPath, lang, ct)
    End Function

    Public Function Rename(idOrPath As String, newName As String, Optional lang As String = Nothing) As OfferedEditResult
        Return CurrentCoordinator().Rename(idOrPath, newName, lang)
    End Function

    Public Function RenameAsync(idOrPath As String, newName As String, Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Return CurrentCoordinator().RenameAsync(idOrPath, newName, lang, ct)
    End Function

    Public Function SetReadOnly(idOrPath As String, isReadOnly As Boolean, Optional lang As String = Nothing) As OfferedEditResult
        Return CurrentCoordinator().SetReadOnly(idOrPath, isReadOnly, lang)
    End Function

    Public Function SetReadOnlyAsync(idOrPath As String, isReadOnly As Boolean, Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Return CurrentCoordinator().SetReadOnlyAsync(idOrPath, isReadOnly, lang, ct)
    End Function

    Public Function Remove(idOrPath As String, Optional lang As String = Nothing) As OfferedEditResult
        Return CurrentCoordinator().Remove(idOrPath, lang)
    End Function

    Public Function RemoveAsync(idOrPath As String, Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Return CurrentCoordinator().RemoveAsync(idOrPath, lang, ct)
    End Function

    Public Function AddAllDrives(Optional lang As String = Nothing) As OfferedEditResult
        Return CurrentCoordinator().AddAllDrives(lang)
    End Function

    Public Function AddAllDrivesAsync(Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Return CurrentCoordinator().AddAllDrivesAsync(lang, ct)
    End Function

    Public Function ShowAllDrivesAgain(Optional lang As String = Nothing) As OfferedEditResult
        Return CurrentCoordinator().ShowAllDrivesAgain(lang)
    End Function

    Public Function ShowAllDrivesAgainAsync(Optional lang As String = Nothing, Optional ct As CancellationToken = Nothing) As Task(Of OfferedEditResult)
        Return CurrentCoordinator().ShowAllDrivesAgainAsync(lang, ct)
    End Function

    Public Function RefreshDrives() As Boolean
        Return CurrentCoordinator().RefreshDrives()
    End Function

    Public Function RefreshDrivesAsync(Optional ct As CancellationToken = Nothing) As Task(Of Boolean)
        Return CurrentCoordinator().RefreshDrivesAsync(ct)
    End Function

    Public Function ApplyNowAsync(Optional ct As CancellationToken = Nothing) As Task
        Return CurrentCoordinator().ApplyNowAsync(ct)
    End Function

    Public Sub SetShareManagerInstalled(installed As Boolean)
        Volatile.Write(_shareManagerInstalled, installed)
    End Sub

    Public Async Function SetShareManagerInstalledAsync(installed As Boolean, Optional ct As CancellationToken = Nothing) As Task
        Dim changed = Volatile.Read(_shareManagerInstalled) <> installed
        Volatile.Write(_shareManagerInstalled, installed)
        If changed OrElse installed Then Await CurrentCoordinator().ApplyNowAsync(ct).ConfigureAwait(False)
    End Function

    Public Sub SetShareManagerInstalledSoon(installed As Boolean)
        Dim changed = Volatile.Read(_shareManagerInstalled) <> installed
        Volatile.Write(_shareManagerInstalled, installed)
        If Not changed AndAlso Not installed Then Return
        SyncSoon()
    End Sub

    Public Sub SyncSoon()
        Dim coord = CurrentCoordinator()
        Task.Run(Async Function()
                     Try
                         Await coord.ApplyNowAsync().ConfigureAwait(False)
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                     End Try
                 End Function)
    End Sub

    Public Sub RefreshDrivesSoon()
        Dim coord = CurrentCoordinator()
        Task.Run(Async Function()
                     Try
                         Await coord.RefreshDrivesAsync().ConfigureAwait(False)
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                     End Try
                 End Function)
    End Sub

    Public Function IsTargetPathAllowed(candidatePath As String) As Boolean
        Return CurrentCoordinator().IsTargetPathAllowed(candidatePath)
    End Function

    Public Function IsRelativeTargetPathAllowed(rootPath As String, relativeSubPath As String) As Boolean
        Return CurrentCoordinator().IsRelativeTargetPathAllowed(rootPath, relativeSubPath)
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

    Public Sub StopForExit()
        Dim coord As ExchangeOfferedCoordinator
        SyncLock _gate
            coord = _coordinator
        End SyncLock
        coord?.StopForExit()
    End Sub

    Friend Sub ResetForTest()
        Volatile.Write(_shareManagerInstalled, False)
        Dim oldCoord As ExchangeOfferedCoordinator
        SyncLock _gate
            oldCoord = _coordinator
            _coordinator = Nothing
        End SyncLock
        If oldCoord IsNot Nothing Then
            RemoveHandler oldCoord.Changed, AddressOf OnCoordinatorChanged
            RemoveHandler oldCoord.RolesChanged, AddressOf OnCoordinatorRolesChanged
            oldCoord.StopForExit()
        End If
    End Sub

    Friend Sub UseCoordinatorForTest(coordinator As ExchangeOfferedCoordinator)
        ResetForTest()
        If coordinator Is Nothing Then Return
        AddHandler coordinator.Changed, AddressOf OnCoordinatorChanged
        AddHandler coordinator.RolesChanged, AddressOf OnCoordinatorRolesChanged
        SyncLock _gate
            _coordinator = coordinator
        End SyncLock
    End Sub

End Module
