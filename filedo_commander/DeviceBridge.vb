Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.Concurrent
Imports System.IO
Imports System.Runtime.ExceptionServices
Imports System.Threading
Imports System.Threading.Tasks

' A device folder can exchange items with the existing virtual providers using one stoppable job. Each item
' is staged independently, so a failed second leg never removes the source or publishes a partial item.
Friend Module DeviceBridge
    Friend Const StagingBudgetBytes As Long = 64L * 1024L * 1024L
    Friend Const StagingSafetyMarginBytes As Long = 16L * 1024L * 1024L
    Friend Const SmallFileThresholdBytes As Long = 4L * 1024L * 1024L
    Friend Const SmallFileMaxLanes As Integer = DeviceTransferPool.DefaultMaxSlots
    Friend Property FreeSpaceProbe As Func(Of String, Long) = AddressOf DefaultAvailableFreeSpace
    Friend Property StagingBudgetOverride As Long? = Nothing
    Friend Property SmallFileThresholdOverride As Long? = Nothing

    Private Function EffectiveStagingBudgetBytes() As Long
        If StagingBudgetOverride.HasValue AndAlso StagingBudgetOverride.Value > 0L Then
            Return StagingBudgetOverride.Value
        End If
        Return StagingBudgetBytes
    End Function

    Private Function EffectiveSmallFileThresholdBytes() As Long
        If SmallFileThresholdOverride.HasValue AndAlso SmallFileThresholdOverride.Value >= 0L Then
            Return SmallFileThresholdOverride.Value
        End If
        Return SmallFileThresholdBytes
    End Function

    Friend Function DefaultAvailableFreeSpace(folder As String) As Long
        Try
            If String.IsNullOrWhiteSpace(folder) OrElse folder.StartsWith("\\", StringComparison.Ordinal) Then Return -1L
            Dim root = Path.GetPathRoot(Path.GetFullPath(folder))
            If String.IsNullOrEmpty(root) Then Return -1L
            Dim drive As New DriveInfo(root)
            If Not drive.IsReady OrElse drive.DriveType = DriveType.Network Then Return -1L
            Return drive.AvailableFreeSpace
        Catch
            Return -1L
        End Try
    End Function

    Friend Function RequiredStagingBytes(largestFileSize As Long, totalSourceBytes As Long,
                                          Optional stagingBudgetBytes As Long = StagingBudgetBytes,
                                          Optional safetyMargin As Long = StagingSafetyMarginBytes) As Long
        Dim largest = Math.Max(0L, largestFileSize)
        Dim total = Math.Max(0L, totalSourceBytes)
        Dim budget = Math.Max(0L, stagingBudgetBytes)
        Dim margin = Math.Max(0L, safetyMargin)
        Dim core = Math.Max(largest, Math.Min(total, budget))
        If core > Long.MaxValue - margin Then Return Long.MaxValue
        Return core + margin
    End Function

    Private Function OpenStagingLock(staging As String) As FileStream
        Dim lockPath = Path.Combine(staging, CommanderTemp.DeviceCopyLockFileName)
        Return New FileStream(lockPath, FileMode.CreateNew, FileAccess.ReadWrite, FileShare.None, 1, FileOptions.DeleteOnClose)
    End Function

    Private Sub CloseStagingLock(ByRef lockStream As FileStream)
        If lockStream Is Nothing Then Return
        Try
            lockStream.Dispose()
        Catch
        Finally
            lockStream = Nothing
        End Try
    End Sub

    Private Sub DeleteFileWithRetry(filePath As String, Optional maxAttempts As Integer = 5)
        If String.IsNullOrEmpty(filePath) Then Return
        For attempt = 1 To maxAttempts
            Try
                If File.Exists(filePath) Then File.Delete(filePath)
                Return
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                If attempt >= maxAttempts Then Return
                Thread.Sleep(attempt * 25)
            End Try
        Next
    End Sub

    Private Sub DeleteDirectoryWithRetry(dirPath As String, Optional maxAttempts As Integer = 5)
        If String.IsNullOrEmpty(dirPath) Then Return
        For attempt = 1 To maxAttempts
            Try
                If Not Directory.Exists(dirPath) Then Return
                Directory.Delete(dirPath, True)
                Return
            Catch ex As DirectoryNotFoundException
                Return
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                If attempt >= maxAttempts Then Throw
                Thread.Sleep(attempt * 25)
            End Try
        Next
    End Sub

    Friend Function IsVirtual(folder As String) As Boolean
        Return DevicePlace.IsDevicePath(folder) OrElse AddonPlace.IsAddonPath(folder) OrElse
               Places.IsInsideArchive(folder) OrElse SecretPlace.IsInside(folder) OrElse NetworkDevices.IsDevicesPath(folder)
    End Function

    Friend Function Refusal(source As String, target As String, move As Boolean) As String
        If String.IsNullOrEmpty(target) OrElse NetworkDevices.IsDevicesPath(source) OrElse NetworkDevices.IsDevicesPath(target) OrElse
           DevicePlace.IsListPath(source) OrElse DevicePlace.IsListPath(target) Then Return "exch.folder.copyFirst"
        If SecretPlace.IsInside(target) OrElse (move AndAlso SecretPlace.IsInside(source)) Then Return "sec.sealed"
        Dim archive = Places.ArchiveOf(target)
        If archive IsNot Nothing AndAlso Not Places.CanAddTo(archive) Then Return "arc.readOnly"
        If move AndAlso Places.IsInsideArchive(source) Then Return "arc.onlyAdded"
        If move AndAlso AddonPlace.IsAddonPath(source) Then Return "phone.copyOnly"
        Dim id As String = Nothing, inner As String = Nothing
        If AddonPlace.Split(target, id, inner) AndAlso Not inner.Contains("/"c) Then Return "phone.top"
        Return ""
    End Function

    Friend Function Copy(source As String, target As String, names As IList(Of String), move As Boolean,
                         openedContainer As SecretSession, report As DeviceTransfer, token As CancellationToken) As Boolean
        Dim sourceId As String = Nothing, sourceInner As String = Nothing
        Dim targetId As String = Nothing, targetInner As String = Nothing
        Dim fromDevice = DevicePlace.Split(source, sourceId, sourceInner)
        Dim toDevice = DevicePlace.Split(target, targetId, targetInner)
        If fromDevice AndAlso toDevice Then
            Return CopyDeviceToDevice(sourceId, sourceInner, targetId, targetInner, names, move, report, token)
        End If
        report.Progress.BeginPlan(names.Count, 0L, 1)
        report.SyncFromProgress()
        report.Tick()
        For i = 0 To names.Count - 1
            Dim name = names(i)
            If token.IsCancellationRequested Then
                report.Unfinished.AddRange(names.Skip(i))
                report.Progress.Finish(False)
                report.SyncFromProgress()
                report.Tick()
                Return False
            End If
            Dim staging = Path.Combine(CommanderTemp.Root, CommanderTemp.DeviceCopyPrefix & Guid.NewGuid().ToString("N"))
            Dim lockStream As FileStream = Nothing
            Dim holder As SecretHolder = Nothing
            Try
                DeviceTransfer.LocalName(name)
                Directory.CreateDirectory(staging)
                lockStream = OpenStagingLock(staging)
                Dim accepted As Boolean
                Dim received As Boolean = False
                If fromDevice Then
                    Dim download As New DeviceTransfer()
                    Follow(download, report, TransferPhase.Receiving)
                    accepted = download.CopyOut(sourceId, sourceInner, {name}, staging, move, token,
                        Function(local)
                            received = Receive(local, target, report, token)
                            Return received
                        End Function)
                    report.Problems.AddRange(download.Problems)
                    report.Failures.AddRange(download.Failures)
                    If download.Broke IsNot Nothing Then Throw download.Broke
                Else
                    Dim local As String
                    Dim addonId As String = Nothing, addonInner As String = Nothing
                    If AddonPlace.Split(source, addonId, addonInner) Then
                        Dim transfer As New AddonTransfer()
                        Follow(transfer, report, TransferPhase.Receiving)
                        If Not transfer.CopyOut(addonId, addonInner, {name}, staging, token) Then Throw New DeviceFailure(DeviceFailureKind.Failed)
                        local = Path.Combine(staging, name)
                    ElseIf openedContainer IsNot Nothing Then
                        Dim entry = Places.EntryOf(Places.InnerOf(source, openedContainer.Container), name)
                        Dim problem As String = Nothing
                        holder = SecretPlace.Current.CopyOut(openedContainer, {entry}, problem, token)
                        token.ThrowIfCancellationRequested()
                        If holder Is Nothing Then Throw New DeviceFailure(DeviceFailureKind.Failed)
                        local = Path.Combine(holder.Directory, entry.Replace("/"c, "\"c))
                    Else
                        local = ArchivePlace.Current.CopyOut(source, name, staging, token)
                    End If
                    token.ThrowIfCancellationRequested()
                    accepted = Receive(local, target, report, token)
                    received = accepted
                End If
                If received Then
                    report.Progress.CompleteFile()
                    report.Copied.Add(name)
                End If
                If Not accepted Then
                    report.Unfinished.Add(name)
                End If
            Catch ex As OperationCanceledException When token.IsCancellationRequested
                report.Unfinished.AddRange(names.Skip(i))
                report.Progress.Finish(False)
                report.SyncFromProgress()
                report.Tick()
                Return False
            Catch ex As DeviceFailure
                report.Problems.Add(name & ": " & ex.Words(Nothing))
                If ex.IsTransport OrElse ex.Kind = DeviceFailureKind.SignIn Then
                    report.Broke = ex
                    report.Unfinished.AddRange(names.Skip(i))
                    report.Progress.Finish(False)
                    report.SyncFromProgress()
                    report.Tick()
                    Return False
                End If
                report.Unfinished.Add(name)
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                report.Problems.Add(name & ": " & ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Failed)))
                report.Unfinished.Add(name)
            Finally
                holder?.Signal()
                CloseStagingLock(lockStream)
                Try
                    If Directory.Exists(staging) Then DeleteDirectoryWithRetry(staging)
                Catch ex As IOException
                    report.Problems.Add(ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Failed)))
                Catch ex As UnauthorizedAccessException
                    report.Problems.Add(ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Denied)))
                End Try
            End Try
            report.SyncFromProgress()
            report.Tick()
        Next
        Dim allOk = report.Problems.Count = 0 AndAlso report.Unfinished.Count = 0
        report.Progress.Finish(allOk)
        report.SyncFromProgress()
        report.Tick()
        Return allOk
    End Function

    Private NotInheritable Class TwoLegPlan
        Public TopName As String = ""
        Public ReadOnly Files As New List(Of Tuple(Of String, String, Long, DateTime))()
        Public ReadOnly SourceFolders As New List(Of String)()
        Public ReadOnly TargetFolders As New List(Of String)()
    End Class

    Private Enum FileOutcome
        Pending = 0
        Succeeded = 1
        FailedNonFatal = 2
    End Enum

    Private NotInheritable Class PlanTracker
        Public ReadOnly Plan As TwoLegPlan
        Public ReadOnly Index As Integer
        Public ReadOnly ExpectedFiles As Integer
        Public ReadOnly Gate As New Object()
        Public ReadOnly CopiedSourceEntries As New List(Of String)()
        Public FolderFailed As Boolean
        Public FailedFile As Boolean
        Public CompletedFiles As Integer

        Public Sub New(plan As TwoLegPlan, index As Integer)
            Me.Plan = plan
            Me.Index = index
            Me.ExpectedFiles = plan.Files.Count
        End Sub
    End Class

    Private NotInheritable Class FileWorkItem
        Public ReadOnly Tracker As PlanTracker
        Public ReadOnly SourceEntry As String
        Public ReadOnly TargetEntry As String
        Public ReadOnly FileSize As Long
        Public ReadOnly Modified As DateTime
        Public ReadOnly DisplayName As String
        Public ReadOnly RelativePath As String
        Public Outcome As Integer

        Public Sub New(tracker As PlanTracker, sourceEntry As String, targetEntry As String, fileSize As Long,
                       modified As DateTime, displayName As String, relativePath As String)
            Me.Tracker = tracker
            Me.SourceEntry = sourceEntry
            Me.TargetEntry = targetEntry
            Me.FileSize = fileSize
            Me.Modified = modified
            Me.DisplayName = displayName
            Me.RelativePath = relativePath
        End Sub
    End Class

    Private NotInheritable Class StagedWorkItem
        Public ReadOnly Work As FileWorkItem
        Public ReadOnly StagedPart As String
        Public ReadOnly ReservedBytes As Long

        Public Sub New(work As FileWorkItem, stagedPart As String, reservedBytes As Long)
            Me.Work = work
            Me.StagedPart = stagedPart
            Me.ReservedBytes = reservedBytes
        End Sub
    End Class

    ' Thread-safe in-flight staging byte budget that allows a single oversized file through when idle
    ' and wakes immediately on cancellation.
    Private NotInheritable Class StagingByteBudget
        Private ReadOnly _gate As New Object()
        Private ReadOnly _limitBytes As Long
        Private _inFlightBytes As Long

        Public Sub New(limitBytes As Long)
            _limitBytes = Math.Max(0L, limitBytes)
        End Sub

        Public Sub Acquire(bytes As Long, token As CancellationToken)
            Dim needed = Math.Max(0L, bytes)
            If needed <= 0L Then
                token.ThrowIfCancellationRequested()
                Return
            End If
            Using reg = token.Register(Sub()
                                           SyncLock _gate
                                               Monitor.PulseAll(_gate)
                                           End SyncLock
                                       End Sub)
                SyncLock _gate
                    Do
                        token.ThrowIfCancellationRequested()
                        If _inFlightBytes = 0L OrElse (_inFlightBytes <= Long.MaxValue - needed AndAlso _inFlightBytes + needed <= _limitBytes) Then
                            _inFlightBytes = If(_inFlightBytes > Long.MaxValue - needed, Long.MaxValue, _inFlightBytes + needed)
                            Return
                        End If
                        Monitor.Wait(_gate)
                    Loop
                End SyncLock
            End Using
        End Sub

        Public Sub Release(bytes As Long)
            Dim released = Math.Max(0L, bytes)
            If released <= 0L Then Return
            SyncLock _gate
                _inFlightBytes = Math.Max(0L, _inFlightBytes - released)
                Monitor.PulseAll(_gate)
            End SyncLock
        End Sub
    End Class

    ' Pre-plans all source files in one walk, overlaps Leg 1 (receive to staging) and Leg 2 (send from staging)
    ' for small files across bounded worker lanes within the staging byte budget, then serializes large files.
    ' Both legs count as 2 * sourceBytes so progress moves immediately and monotonically.
    Private Function CopyDeviceToDevice(sourceId As String, sourceInner As String, targetId As String, targetInner As String,
                                          names As IList(Of String), move As Boolean, report As DeviceTransfer,
                                          token As CancellationToken) As Boolean
        Dim peerResult = DevicePeerCopy.TryCopy(sourceId, sourceInner, targetId, targetInner, names, move, report, token)
        If peerResult.Kind = PeerCopyOutcomeKind.Completed Then
            Return peerResult.Succeeded
        End If
        Dim isContinuation = (peerResult.Kind = PeerCopyOutcomeKind.FallbackRemaining)
        Dim effectiveNames As IList(Of String) = If(isContinuation AndAlso peerResult.RemainingNames IsNot Nothing AndAlso peerResult.RemainingNames.Count > 0,
                                                    DirectCast(peerResult.RemainingNames.ToList(), IList(Of String)),
                                                    names)

        Dim plans As New List(Of TwoLegPlan)()
        Dim missingCount = 0
        Try
            Dim here = DeviceSessions.Run(sourceId, Function(c) c.List(sourceInner), token)
            For i = 0 To effectiveNames.Count - 1
                token.ThrowIfCancellationRequested()
                Dim name = effectiveNames(i)
                DeviceTransfer.LocalName(name)
                If sourceId = targetId Then
                    Dim itemPath = DevicePaths.Join(sourceInner, name)
                    If String.Equals(targetInner, sourceInner, StringComparison.OrdinalIgnoreCase) OrElse
                       String.Equals(targetInner, itemPath, StringComparison.OrdinalIgnoreCase) OrElse
                       targetInner.StartsWith(itemPath & "/", StringComparison.OrdinalIgnoreCase) Then
                        Throw New DeviceFailure(DeviceFailureKind.Denied)
                    End If
                End If
                Dim item = here.FirstOrDefault(Function(x) String.Equals(x.Name, name, StringComparison.Ordinal))
                If item Is Nothing Then
                    missingCount += 1
                    report.RecordFileFailure(name, New DeviceFailure(DeviceFailureKind.NotFound),
                                             sourceId, DevicePaths.Join(sourceInner, name),
                                             targetId, DevicePaths.Join(targetInner, name), move, 0)
                    Continue For
                End If
                Dim plan As New TwoLegPlan() With {.TopName = name}
                Dim srcEntry = DevicePaths.Join(sourceInner, name)
                Dim dstEntry = DevicePaths.Join(targetInner, name)
                If item.IsFolder Then
                    plan.SourceFolders.Add(srcEntry)
                    plan.TargetFolders.Add(dstEntry)
                    DeviceTransfer.WalkRemoteEntries(sourceId, srcEntry, dstEntry, plan.Files, plan.TargetFolders, plan.SourceFolders, token)
                Else
                    plan.Files.Add(Tuple.Create(srcEntry, dstEntry, item.Size, item.Modified))
                End If
                plans.Add(plan)
            Next
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            report.Unfinished.AddRange(effectiveNames.Where(Function(n) Not report.Unfinished.Contains(n)))
            report.Progress.Finish(False)
            report.SyncFromProgress()
            report.Tick()
            Return False
        Catch ex As DeviceFailure
            report.Broke = ex
            report.Problems.Add(ex.Words(Nothing))
            report.Unfinished.AddRange(effectiveNames.Where(Function(n) Not report.Unfinished.Contains(n)))
            report.Progress.Finish(False)
            report.SyncFromProgress()
            report.Tick()
            Return False
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            report.Problems.Add(DeviceTransfer.ClassifyLocalIo(ex).Words(Nothing))
            report.Unfinished.AddRange(effectiveNames.Where(Function(n) Not report.Unfinished.Contains(n)))
            report.Progress.Finish(False)
            report.SyncFromProgress()
            report.Tick()
            Return False
        End Try

        Dim plannedFiles = plans.Sum(Function(p) p.Files.Count)
        Dim totalFiles = plannedFiles + missingCount
        Dim totalSourceBytes = plans.Sum(Function(p) p.Files.Sum(Function(f) Math.Max(0L, f.Item3)))
        Dim largestFileSize = plans.SelectMany(Function(p) p.Files).Aggregate(0L, Function(acc, f) Math.Max(acc, Math.Max(0L, f.Item3)))
        If isContinuation Then
            report.Progress.BeginContinuation(totalFiles, totalSourceBytes, 2)
        Else
            report.Progress.BeginPlan(totalFiles, totalSourceBytes, 2)
        End If
        report.SyncFromProgress()
        report.Tick()

        Dim effectiveBudget = EffectiveStagingBudgetBytes()
        Dim effectiveThreshold = EffectiveSmallFileThresholdBytes()

        If plannedFiles > 0 Then
            Dim requiredBytes = RequiredStagingBytes(largestFileSize, totalSourceBytes, effectiveBudget)
            Dim probe = If(FreeSpaceProbe, AddressOf DefaultAvailableFreeSpace)
            Dim freeBytes = probe(CommanderTemp.Root)
            If freeBytes >= 0 AndAlso freeBytes < requiredBytes Then
                Dim spaceFail As New DeviceFailure(DeviceFailureKind.LocalTempNoSpace)
                report.Broke = spaceFail
                report.Problems.Add(spaceFail.Words(Nothing))
                report.Unfinished.AddRange(plans.Select(Function(p) p.TopName).Where(Function(n) Not report.Unfinished.Contains(n)))
                report.Progress.Finish(False)
                report.SyncFromProgress()
                report.Tick()
                Return False
            End If
        End If

        Dim staging As String = Nothing
        Dim lockStream As FileStream = Nothing
        Dim sourcePool As DeviceTransferPool = Nothing
        Dim targetPool As DeviceTransferPool = Nothing
        Dim reportGate As New Object()

        Try
            If plannedFiles > 0 Then
                staging = Path.Combine(CommanderTemp.Root, CommanderTemp.DeviceCopyPrefix & Guid.NewGuid().ToString("N"))
                Directory.CreateDirectory(staging)
                lockStream = OpenStagingLock(staging)
            End If

            Dim trackers As New List(Of PlanTracker)(plans.Count)
            For i = 0 To plans.Count - 1
                trackers.Add(New PlanTracker(plans(i), i))
            Next

            ' Create target folders for every top-level plan before starting worker lanes.
            For i = 0 To trackers.Count - 1
                Dim tracker = trackers(i)
                Dim plan = tracker.Plan
                If token.IsCancellationRequested Then
                    report.Unfinished.AddRange(plans.Skip(i).Select(Function(p) p.TopName).Where(Function(n) Not report.Unfinished.Contains(n)))
                    report.Progress.Finish(False)
                    report.SyncFromProgress()
                    report.Tick()
                    Return False
                End If
                Try
                    For Each folder In plan.TargetFolders
                        DeviceTransfer.EnsureRemoteFolder(targetId, folder, token)
                    Next
                Catch ex As OperationCanceledException When token.IsCancellationRequested
                    report.Unfinished.AddRange(plans.Skip(i).Select(Function(p) p.TopName).Where(Function(n) Not report.Unfinished.Contains(n)))
                    report.Progress.Finish(False)
                    report.SyncFromProgress()
                    report.Tick()
                    Return False
                Catch ex As DeviceFailure When ex.IsSessionFatal
                    For pIdx = i To plans.Count - 1
                        For Each rf In plans(pIdx).Files
                            report.RecordFileFailure(DeviceTransfer.RelativeDisplayPath(sourceInner, rf.Item1), ex,
                                                     sourceId, rf.Item1, targetId, rf.Item2, move, rf.Item3, addProblemAndUnfinished:=False)
                        Next
                    Next
                    report.Broke = ex
                    report.Problems.Add(ex.Words(Nothing))
                    report.Unfinished.AddRange(plans.Skip(i).Select(Function(p) p.TopName).Where(Function(n) Not report.Unfinished.Contains(n)))
                    report.Progress.Finish(False)
                    report.SyncFromProgress()
                    report.Tick()
                    Return False
                Catch ex As DeviceFailure
                    tracker.FolderFailed = True
                    If plan.Files.Count = 0 Then
                        report.RecordFileFailure(plan.TopName, ex, sourceId, DevicePaths.Join(sourceInner, plan.TopName),
                                                 targetId, DevicePaths.Join(targetInner, plan.TopName), move, 0, addProblemAndUnfinished:=False)
                    Else
                        For Each rf In plan.Files
                            report.RecordFileFailure(DeviceTransfer.RelativeDisplayPath(sourceInner, rf.Item1), ex,
                                                     sourceId, rf.Item1, targetId, rf.Item2, move, rf.Item3, addProblemAndUnfinished:=False)
                        Next
                    End If
                    report.Problems.Add(plan.TopName & ": " & ex.Words(Nothing))
                    Dim skippedBytes = plan.Files.Sum(Function(f) Math.Max(0L, f.Item3)) * 2L
                    report.Progress.SkipRemainingBytes(skippedBytes, plan.Files.Count * 2)
                    report.SyncFromProgress()
                    report.Tick()
                    If Not report.Unfinished.Contains(plan.TopName) Then report.Unfinished.Add(plan.TopName)
                End Try
            Next

            Dim smallItems As New List(Of FileWorkItem)()
            Dim largeItems As New List(Of FileWorkItem)()
            Dim allWorkItems As New List(Of FileWorkItem)()
            For Each tracker In trackers
                If tracker.FolderFailed Then Continue For
                For Each f In tracker.Plan.Files
                    Dim srcEntry = f.Item1
                    Dim dstEntry = f.Item2
                    Dim fileSize = Math.Max(0L, f.Item3)
                    Dim displayName = Path.GetFileName(dstEntry.Replace("/"c, "\"c))
                    Dim relativePath = DeviceTransfer.RelativeDisplayPath(sourceInner, srcEntry)
                    Dim work As New FileWorkItem(tracker, srcEntry, dstEntry, fileSize, f.Item4, displayName, relativePath)
                    allWorkItems.Add(work)
                    If fileSize <= effectiveThreshold Then
                        smallItems.Add(work)
                    Else
                        largeItems.Add(work)
                    End If
                Next
            Next

            If smallItems.Count > 0 OrElse largeItems.Count > 0 Then
                Dim maxSmallLanes = If(String.Equals(sourceId, targetId, StringComparison.Ordinal),
                                       Math.Max(1, SmallFileMaxLanes \ 2),
                                       SmallFileMaxLanes)
                Dim smallLanes = If(smallItems.Count > 0, Math.Min(maxSmallLanes, smallItems.Count), 1)
                sourcePool = New DeviceTransferPool(sourceId, smallLanes)
                targetPool = New DeviceTransferPool(targetId, smallLanes)
                Dim budget As New StagingByteBudget(effectiveBudget)
                Dim fatalFailure As DeviceFailure = Nothing
                Dim unexpectedError As Exception = Nothing
                Using linkedCts = CancellationTokenSource.CreateLinkedTokenSource(token)
                    Dim linkedToken = linkedCts.Token
                    Dim recordFatal = Sub(ex As DeviceFailure)
                                          If Interlocked.CompareExchange(fatalFailure, ex, Nothing) Is Nothing Then
                                              linkedCts.Cancel()
                                          End If
                                      End Sub
                    Dim recordUnexpected = Sub(ex As Exception)
                                               If Interlocked.CompareExchange(unexpectedError, ex, Nothing) Is Nothing Then
                                                   linkedCts.Cancel()
                                               End If
                                           End Sub

                    ' Phase A: Small-file overlapping producer-consumer pipeline (drained before large files start).
                    If smallItems.Count > 0 Then
                        Dim queueCap = Math.Max(2, smallLanes * 2)
                        Using uploadQueue = New BlockingCollection(Of StagedWorkItem)(queueCap)
                            Dim nextSmallIndex = -1
                            Dim dlTasks(smallLanes - 1) As Task
                            Dim ulTasks(smallLanes - 1) As Task

                            For lane = 0 To smallLanes - 1
                                dlTasks(lane) = Task.Run(
                                    Sub()
                                        Do
                                            If linkedToken.IsCancellationRequested Then Exit Do
                                            Dim idx = Interlocked.Increment(nextSmallIndex)
                                            If idx >= smallItems.Count Then Exit Do
                                            Dim work = smallItems(idx)
                                            Dim reserveBytes = work.FileSize
                                            Dim reserved = False
                                            Dim stagedPart As String = Nothing
                                            Dim handoff = False
                                            Dim leg1Max As Long = 0
                                            Try
                                                budget.Acquire(reserveBytes, linkedToken)
                                                reserved = True
                                                SyncLock reportGate
                                                    report.Progress.AddLegBytes(0L, TransferPhase.Receiving)
                                                    report.SyncFromProgress()
                                                    report.FilesTarget?.UpdateCurrent(work.DisplayName, 0L, work.FileSize, "receiving")
                                                    report.Tick()
                                                End SyncLock
                                                stagedPart = DeviceTransfer.DownloadWithRetry(sourcePool, work.SourceEntry, staging, work.FileSize,
                                                    Sub(n)
                                                        Dim clamped = If(work.FileSize > 0, Math.Min(work.FileSize, Math.Max(0L, n)), Math.Max(0L, n))
                                                        Dim delta = clamped - leg1Max
                                                        If delta > 0L Then leg1Max = clamped Else delta = 0L
                                                        SyncLock reportGate
                                                            report.Progress.AddLegBytes(delta, TransferPhase.Receiving)
                                                            report.SyncFromProgress()
                                                            report.FilesTarget?.UpdateCurrent(work.DisplayName, clamped, work.FileSize, "receiving")
                                                            report.Tick()
                                                        End SyncLock
                                                    End Sub, linkedToken)
                                                DeviceTransfer.StampLocal(stagedPart, work.Modified)
                                                Dim tail = Math.Max(0L, work.FileSize - leg1Max)
                                                leg1Max = work.FileSize
                                                SyncLock reportGate
                                                    report.Progress.CompleteLegStep(tail, TransferPhase.Receiving)
                                                    report.SyncFromProgress()
                                                    report.Tick()
                                                End SyncLock
                                                uploadQueue.Add(New StagedWorkItem(work, stagedPart, reserveBytes), linkedToken)
                                                handoff = True
                                            Catch ex As OperationCanceledException When linkedToken.IsCancellationRequested
                                                Exit Do
                                            Catch ex As DeviceFailure When ex.IsSessionFatal
                                                recordFatal(ex)
                                                Exit Do
                                            Catch ex As DeviceFailure
                                                Volatile.Write(work.Outcome, CInt(FileOutcome.FailedNonFatal))
                                                SyncLock work.Tracker.Gate
                                                    work.Tracker.FailedFile = True
                                                End SyncLock
                                                Dim skippedBytes = Math.Max(0L, work.FileSize - leg1Max) + work.FileSize
                                                SyncLock reportGate
                                                    report.RecordFileFailure(work.RelativePath, ex, sourceId, work.SourceEntry,
                                                                             targetId, work.TargetEntry, move, work.FileSize)
                                                    report.Progress.SkipRemainingBytes(skippedBytes, 2)
                                                    report.SyncFromProgress()
                                                    report.FilesTarget?.FinishFile(work.DisplayName, work.FileSize, "failed")
                                                    report.Tick()
                                                End SyncLock
                                            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                                                Volatile.Write(work.Outcome, CInt(FileOutcome.FailedNonFatal))
                                                SyncLock work.Tracker.Gate
                                                    work.Tracker.FailedFile = True
                                                End SyncLock
                                                Dim localFail = DeviceTransfer.ClassifyLocalIo(ex)
                                                Dim skippedBytes = Math.Max(0L, work.FileSize - leg1Max) + work.FileSize
                                                SyncLock reportGate
                                                    report.RecordFileFailure(work.RelativePath, localFail, sourceId, work.SourceEntry,
                                                                             targetId, work.TargetEntry, move, work.FileSize)
                                                    report.Progress.SkipRemainingBytes(skippedBytes, 2)
                                                    report.SyncFromProgress()
                                                    report.FilesTarget?.FinishFile(work.DisplayName, work.FileSize, "failed")
                                                    report.Tick()
                                                End SyncLock
                                            Catch ex As Exception
                                                recordUnexpected(ex)
                                                Exit Do
                                            Finally
                                                If Not handoff Then
                                                    DeleteFileWithRetry(stagedPart)
                                                    If reserved Then budget.Release(reserveBytes)
                                                End If
                                            End Try
                                        Loop
                                    End Sub)

                                ulTasks(lane) = Task.Run(
                                    Sub()
                                        Try
                                            For Each staged In uploadQueue.GetConsumingEnumerable(linkedToken)
                                                Dim work = staged.Work
                                                Dim leg2Max As Long = 0
                                                Try
                                                    If linkedToken.IsCancellationRequested Then Exit For
                                                    SyncLock reportGate
                                                        report.Progress.AddLegBytes(0L, TransferPhase.Sending)
                                                        report.SyncFromProgress()
                                                        report.FilesTarget?.UpdateCurrent(work.DisplayName, 0L, work.FileSize, "sending")
                                                        report.Tick()
                                                    End SyncLock
                                                    Dim finalEntry = DeviceTransfer.UploadWithRetry(targetPool, staged.StagedPart, work.TargetEntry, work.FileSize,
                                                        Sub(n)
                                                            Dim clamped = If(work.FileSize > 0, Math.Min(work.FileSize, Math.Max(0L, n)), Math.Max(0L, n))
                                                            Dim delta = clamped - leg2Max
                                                            If delta > 0L Then leg2Max = clamped Else delta = 0L
                                                            SyncLock reportGate
                                                                report.Progress.AddLegBytes(delta, TransferPhase.Sending)
                                                                report.SyncFromProgress()
                                                                report.FilesTarget?.UpdateCurrent(work.DisplayName, clamped, work.FileSize, "sending")
                                                                report.Tick()
                                                            End SyncLock
                                                        End Sub, linkedToken, onDatesLost:=Sub() report.NoteDatesNotKept(targetId))
                                                    Dim tail = Math.Max(0L, work.FileSize - leg2Max)
                                                    leg2Max = work.FileSize
                                                    Volatile.Write(work.Outcome, CInt(FileOutcome.Succeeded))
                                                    SyncLock work.Tracker.Gate
                                                        work.Tracker.CompletedFiles += 1
                                                        work.Tracker.CopiedSourceEntries.Add(work.SourceEntry)
                                                    End SyncLock
                                                    SyncLock reportGate
                                                        report.Progress.CompleteLegStep(tail, TransferPhase.Sending)
                                                        report.Progress.CompleteFile()
                                                        report.Copied.Add(finalEntry)
                                                        report.SyncFromProgress()
                                                        report.FilesTarget?.FinishFile(work.DisplayName, work.FileSize, "done")
                                                        report.Tick()
                                                    End SyncLock
                                                Catch ex As OperationCanceledException When linkedToken.IsCancellationRequested
                                                    Exit For
                                                Catch ex As DeviceFailure When ex.IsSessionFatal
                                                    recordFatal(ex)
                                                    Exit For
                                                Catch ex As DeviceFailure
                                                    Volatile.Write(work.Outcome, CInt(FileOutcome.FailedNonFatal))
                                                    SyncLock work.Tracker.Gate
                                                        work.Tracker.FailedFile = True
                                                    End SyncLock
                                                    Dim skippedBytes = Math.Max(0L, work.FileSize - leg2Max)
                                                    SyncLock reportGate
                                                        report.RecordFileFailure(work.RelativePath, ex, sourceId, work.SourceEntry,
                                                                                 targetId, work.TargetEntry, move, work.FileSize)
                                                        report.Progress.SkipRemainingBytes(skippedBytes, 1)
                                                        report.SyncFromProgress()
                                                        report.FilesTarget?.FinishFile(work.DisplayName, work.FileSize, "failed")
                                                        report.Tick()
                                                    End SyncLock
                                                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                                                    Volatile.Write(work.Outcome, CInt(FileOutcome.FailedNonFatal))
                                                    SyncLock work.Tracker.Gate
                                                        work.Tracker.FailedFile = True
                                                    End SyncLock
                                                    Dim localFail = DeviceTransfer.ClassifyLocalIo(ex)
                                                    Dim skippedBytes = Math.Max(0L, work.FileSize - leg2Max)
                                                    SyncLock reportGate
                                                        report.RecordFileFailure(work.RelativePath, localFail, sourceId, work.SourceEntry,
                                                                                 targetId, work.TargetEntry, move, work.FileSize)
                                                        report.Progress.SkipRemainingBytes(skippedBytes, 1)
                                                        report.SyncFromProgress()
                                                        report.FilesTarget?.FinishFile(work.DisplayName, work.FileSize, "failed")
                                                        report.Tick()
                                                    End SyncLock
                                                Catch ex As Exception
                                                    recordUnexpected(ex)
                                                    Exit For
                                                Finally
                                                    DeleteFileWithRetry(staged.StagedPart)
                                                    budget.Release(staged.ReservedBytes)
                                                End Try
                                            Next
                                        Catch ex As OperationCanceledException When linkedToken.IsCancellationRequested
                                        Catch ex As Exception
                                            recordUnexpected(ex)
                                        End Try
                                    End Sub)
                            Next

                            Try
                                Task.WaitAll(dlTasks)
                            Finally
                                uploadQueue.CompleteAdding()
                            End Try
                            Task.WaitAll(ulTasks)

                            Dim leftover As StagedWorkItem = Nothing
                            While uploadQueue.TryTake(leftover)
                                DeleteFileWithRetry(leftover.StagedPart)
                                budget.Release(leftover.ReservedBytes)
                            End While
                        End Using
                    End If

                    ' Phase B: Large files (> threshold) run serially after all small files finish draining.
                    If largeItems.Count > 0 AndAlso Not linkedToken.IsCancellationRequested AndAlso
                       fatalFailure Is Nothing AndAlso unexpectedError Is Nothing Then
                        For Each work In largeItems
                            If linkedToken.IsCancellationRequested Then Exit For
                            Dim reserveBytes = work.FileSize
                            Dim reserved = False
                            Dim stagedPart As String = Nothing
                            Dim leg1Max As Long = 0
                            Dim leg2Max As Long = 0
                            Dim leg1Completed = False
                            Try
                                budget.Acquire(reserveBytes, linkedToken)
                                reserved = True
                                SyncLock reportGate
                                    report.Progress.AddLegBytes(0L, TransferPhase.Receiving)
                                    report.SyncFromProgress()
                                    report.FilesTarget?.UpdateCurrent(work.DisplayName, 0L, work.FileSize, "receiving")
                                    report.Tick()
                                End SyncLock
                                stagedPart = DeviceTransfer.DownloadWithRetry(sourcePool, work.SourceEntry, staging, work.FileSize,
                                    Sub(n)
                                        Dim clamped = If(work.FileSize > 0, Math.Min(work.FileSize, Math.Max(0L, n)), Math.Max(0L, n))
                                        Dim delta = clamped - leg1Max
                                        If delta > 0L Then leg1Max = clamped Else delta = 0L
                                        SyncLock reportGate
                                            report.Progress.AddLegBytes(delta, TransferPhase.Receiving)
                                            report.SyncFromProgress()
                                            report.FilesTarget?.UpdateCurrent(work.DisplayName, clamped, work.FileSize, "receiving")
                                            report.Tick()
                                        End SyncLock
                                    End Sub, linkedToken)
                                DeviceTransfer.StampLocal(stagedPart, work.Modified)
                                Dim leg1Tail = Math.Max(0L, work.FileSize - leg1Max)
                                leg1Max = work.FileSize
                                leg1Completed = True
                                SyncLock reportGate
                                    report.Progress.CompleteLegStep(leg1Tail, TransferPhase.Receiving)
                                    report.SyncFromProgress()
                                    report.Tick()
                                End SyncLock

                                SyncLock reportGate
                                    report.Progress.AddLegBytes(0L, TransferPhase.Sending)
                                    report.SyncFromProgress()
                                    report.FilesTarget?.UpdateCurrent(work.DisplayName, 0L, work.FileSize, "sending")
                                    report.Tick()
                                End SyncLock
                                Dim finalEntry = DeviceTransfer.UploadWithRetry(targetPool, stagedPart, work.TargetEntry, work.FileSize,
                                    Sub(n)
                                        Dim clamped = If(work.FileSize > 0, Math.Min(work.FileSize, Math.Max(0L, n)), Math.Max(0L, n))
                                        Dim delta = clamped - leg2Max
                                        If delta > 0L Then leg2Max = clamped Else delta = 0L
                                        SyncLock reportGate
                                            report.Progress.AddLegBytes(delta, TransferPhase.Sending)
                                            report.SyncFromProgress()
                                            report.FilesTarget?.UpdateCurrent(work.DisplayName, clamped, work.FileSize, "sending")
                                            report.Tick()
                                        End SyncLock
                                    End Sub, linkedToken, onDatesLost:=Sub() report.NoteDatesNotKept(targetId))
                                Dim leg2Tail = Math.Max(0L, work.FileSize - leg2Max)
                                leg2Max = work.FileSize
                                Volatile.Write(work.Outcome, CInt(FileOutcome.Succeeded))
                                SyncLock work.Tracker.Gate
                                    work.Tracker.CompletedFiles += 1
                                    work.Tracker.CopiedSourceEntries.Add(work.SourceEntry)
                                End SyncLock
                                SyncLock reportGate
                                    report.Progress.CompleteLegStep(leg2Tail, TransferPhase.Sending)
                                    report.Progress.CompleteFile()
                                    report.Copied.Add(finalEntry)
                                    report.SyncFromProgress()
                                    report.FilesTarget?.FinishFile(work.DisplayName, work.FileSize, "done")
                                    report.Tick()
                                End SyncLock
                            Catch ex As OperationCanceledException When linkedToken.IsCancellationRequested
                                Exit For
                            Catch ex As DeviceFailure When ex.IsSessionFatal
                                recordFatal(ex)
                                Exit For
                            Catch ex As DeviceFailure
                                Volatile.Write(work.Outcome, CInt(FileOutcome.FailedNonFatal))
                                SyncLock work.Tracker.Gate
                                    work.Tracker.FailedFile = True
                                End SyncLock
                                Dim skippedBytes = If(leg1Completed, Math.Max(0L, work.FileSize - leg2Max), Math.Max(0L, work.FileSize - leg1Max) + work.FileSize)
                                Dim skippedSteps = If(leg1Completed, 1, 2)
                                SyncLock reportGate
                                    report.RecordFileFailure(work.RelativePath, ex, sourceId, work.SourceEntry,
                                                             targetId, work.TargetEntry, move, work.FileSize)
                                    report.Progress.SkipRemainingBytes(skippedBytes, skippedSteps)
                                    report.SyncFromProgress()
                                    report.FilesTarget?.FinishFile(work.DisplayName, work.FileSize, "failed")
                                    report.Tick()
                                End SyncLock
                            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                                Volatile.Write(work.Outcome, CInt(FileOutcome.FailedNonFatal))
                                SyncLock work.Tracker.Gate
                                    work.Tracker.FailedFile = True
                                End SyncLock
                                Dim localFail = DeviceTransfer.ClassifyLocalIo(ex)
                                Dim skippedBytes = If(leg1Completed, Math.Max(0L, work.FileSize - leg2Max), Math.Max(0L, work.FileSize - leg1Max) + work.FileSize)
                                Dim skippedSteps = If(leg1Completed, 1, 2)
                                SyncLock reportGate
                                    report.RecordFileFailure(work.RelativePath, localFail, sourceId, work.SourceEntry,
                                                             targetId, work.TargetEntry, move, work.FileSize)
                                    report.Progress.SkipRemainingBytes(skippedBytes, skippedSteps)
                                    report.SyncFromProgress()
                                    report.FilesTarget?.FinishFile(work.DisplayName, work.FileSize, "failed")
                                    report.Tick()
                                End SyncLock
                            Finally
                                DeleteFileWithRetry(stagedPart)
                                If reserved Then budget.Release(reserveBytes)
                            End Try
                        Next
                    End If
                End Using

                sourcePool.Dispose()
                sourcePool = Nothing
                targetPool.Dispose()
                targetPool = Nothing

                If unexpectedError IsNot Nothing Then
                    ExceptionDispatchInfo.Capture(unexpectedError).Throw()
                End If
                If token.IsCancellationRequested Then
                    SyncLock reportGate
                        For Each tracker In trackers
                            If tracker.FolderFailed Then Continue For
                            If tracker.CompletedFiles < tracker.ExpectedFiles OrElse tracker.FailedFile Then
                                If Not report.Unfinished.Contains(tracker.Plan.TopName) Then report.Unfinished.Add(tracker.Plan.TopName)
                            End If
                        Next
                        report.Progress.Finish(False)
                        report.SyncFromProgress()
                        report.Tick()
                    End SyncLock
                    Return False
                End If
                If fatalFailure IsNot Nothing Then
                    SyncLock reportGate
                        For Each work In allWorkItems
                            If Volatile.Read(work.Outcome) = CInt(FileOutcome.Pending) Then
                                report.RecordFileFailure(work.RelativePath, fatalFailure, sourceId, work.SourceEntry,
                                                         targetId, work.TargetEntry, move, work.FileSize, addProblemAndUnfinished:=False)
                            End If
                        Next
                        report.Broke = fatalFailure
                        report.Problems.Add(fatalFailure.Words(Nothing))
                        For Each tracker In trackers
                            If tracker.FolderFailed Then Continue For
                            If tracker.CompletedFiles < tracker.ExpectedFiles OrElse tracker.FailedFile Then
                                If Not report.Unfinished.Contains(tracker.Plan.TopName) Then report.Unfinished.Add(tracker.Plan.TopName)
                            End If
                        Next
                        report.Progress.Finish(False)
                        report.SyncFromProgress()
                        report.Tick()
                    End SyncLock
                    Return False
                End If
            End If

            ' Post-transfer per-plan move semantics: delete source entries and folders only after every file
            ' in that top-level item succeeded.
            For Each tracker In trackers
                If tracker.FolderFailed Then Continue For
                If token.IsCancellationRequested Then
                    SyncLock reportGate
                        If Not report.Unfinished.Contains(tracker.Plan.TopName) Then report.Unfinished.Add(tracker.Plan.TopName)
                        report.Progress.Finish(False)
                        report.SyncFromProgress()
                        report.Tick()
                    End SyncLock
                    Return False
                End If
                If tracker.CompletedFiles < tracker.ExpectedFiles OrElse tracker.FailedFile Then
                    SyncLock reportGate
                        If Not tracker.FailedFile AndAlso Not report.Unfinished.Contains(tracker.Plan.TopName) Then
                            report.Unfinished.Add(tracker.Plan.TopName)
                        End If
                    End SyncLock
                    Continue For
                End If
                If move Then
                    Try
                        For Each srcEntry In tracker.CopiedSourceEntries
                            DeviceTransfer.DeleteEntry(sourceId, srcEntry, False, token)
                        Next
                        For Each folder In tracker.Plan.SourceFolders.AsEnumerable().Reverse()
                            DeviceTransfer.DeleteEntry(sourceId, folder, True, token)
                        Next
                    Catch ex As DeviceFailure
                        SyncLock reportGate
                            report.Problems.Add(tracker.Plan.TopName & ": " & ex.Words(Nothing))
                        End SyncLock
                    Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                        SyncLock reportGate
                            report.Problems.Add(tracker.Plan.TopName & ": " & DeviceTransfer.ClassifyLocalIo(ex).Words(Nothing))
                        End SyncLock
                    End Try
                End If
            Next
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            SyncLock reportGate
                report.Problems.Add(DeviceTransfer.ClassifyLocalIo(ex).Words(Nothing))
                report.Unfinished.AddRange(plans.Where(Function(p) Not report.Unfinished.Contains(p.TopName)).Select(Function(p) p.TopName))
            End SyncLock
        Finally
            sourcePool?.Dispose()
            targetPool?.Dispose()
            CloseStagingLock(lockStream)
            If Not String.IsNullOrEmpty(staging) Then
                Try
                    If Directory.Exists(staging) Then DeleteDirectoryWithRetry(staging)
                Catch ex As IOException
                    SyncLock reportGate
                        report.Problems.Add(ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Failed)))
                    End SyncLock
                Catch ex As UnauthorizedAccessException
                    SyncLock reportGate
                        report.Problems.Add(ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Denied)))
                    End SyncLock
                End Try
            End If
        End Try
        Dim allOk = report.Problems.Count = 0 AndAlso report.Unfinished.Count = 0 AndAlso report.Failures.Count = 0
        report.Progress.Finish(allOk)
        report.SyncFromProgress()
        report.Tick()
        Return allOk
    End Function

    Private Sub Follow(transfer As DeviceTransfer, report As DeviceTransfer, phase As TransferPhase)
        Dim addedBytes As Long = 0
        Dim legStarted = False
        AddHandler transfer.Progressed,
            Sub()
                If transfer.BytesTotal > addedBytes Then
                    report.Progress.AddPlan(0, transfer.BytesTotal - addedBytes, 1)
                    addedBytes = transfer.BytesTotal
                End If
                If Not legStarted Then
                    report.Progress.BeginLeg(phase)
                    legStarted = True
                End If
                report.Progress.ReportLegBytes(transfer.BytesDone)
                report.SyncFromProgress()
                report.Tick()
            End Sub
    End Sub

    Private Sub Follow(transfer As AddonTransfer, report As DeviceTransfer, phase As TransferPhase)
        Dim addedBytes As Long = 0
        Dim legStarted = False
        AddHandler transfer.Progressed,
            Sub()
                If transfer.BytesTotal > addedBytes Then
                    report.Progress.AddPlan(0, transfer.BytesTotal - addedBytes, 1)
                    addedBytes = transfer.BytesTotal
                End If
                If Not legStarted Then
                    report.Progress.BeginLeg(phase)
                    legStarted = True
                End If
                report.Progress.ReportLegBytes(transfer.BytesDone)
                report.SyncFromProgress()
                report.Tick()
            End Sub
    End Sub

    Private Function Receive(local As String, target As String, report As DeviceTransfer, token As CancellationToken) As Boolean
        token.ThrowIfCancellationRequested()
        Dim id As String = Nothing, inner As String = Nothing
        If DevicePlace.Split(target, id, inner) Then
            Dim transfer As New DeviceTransfer()
            Follow(transfer, report, TransferPhase.Sending)
            Dim ok = transfer.CopyIn({local}, id, inner, False, token)
            If transfer.DatesNotKept Then report.NoteDatesNotKept(id)
            report.Problems.AddRange(transfer.Problems)
            report.Failures.AddRange(transfer.Failures)
            If Not ok Then report.Copied.AddRange(transfer.Copied)
            If transfer.Broke IsNot Nothing Then Throw transfer.Broke
            Return ok
        End If
        Dim archive = Places.ArchiveOf(target)
        Dim listed = If(archive IsNot Nothing, ArchivePlace.Current.Read(target, token), AddonPlace.Read(target, token))
        If listed Is Nothing OrElse listed.ErrorCode <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Failed)
        Dim name = DeviceTransfer.FreeName(Path.GetFileName(local), Function(n) listed.Items.Any(Function(r) String.Equals(r.Name, n, StringComparison.OrdinalIgnoreCase)))
        If name <> Path.GetFileName(local) Then
            Dim renamed = Path.Combine(Path.GetDirectoryName(local), name)
            If Directory.Exists(local) Then Directory.Move(local, renamed) Else File.Move(local, renamed)
            local = renamed
        End If
        If archive Is Nothing Then
            If Not AddonPlace.Split(target, id, inner) Then Throw New DeviceFailure(DeviceFailureKind.Denied)
            Dim transfer As New AddonTransfer()
            Follow(transfer, report, TransferPhase.Sending)
            Dim ok = transfer.CopyIn({local}, id, inner, token)
            report.Problems.AddRange(transfer.Problems)
            If Not ok Then report.Copied.AddRange(transfer.Copied)
            Return ok
        End If
        inner = Places.InnerOf(target, archive)
        If Places.IsZipName(archive) Then
            Dim cli = Places.FindCli()
            If cli Is Nothing Then Throw New DeviceFailure(DeviceFailureKind.Failed)
            Dim plan = ArchivePlans.Add(archive, inner, {local})
            For Each step_ In plan.Steps
                Dim code = 0
                Dim answer = Places.RunFileDo(cli, step_.Concat({"--json", "nohist"}), token, TimeSpan.FromHours(12), code)
                If answer Is Nothing OrElse code <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Failed)
            Next
            Return True
        End If
        If Directory.Exists(local) Then
            report.Problems.Add(CommanderText.T("arc.filesOnly"))
            Return False
        End If
        ' 7-Zip adds relative paths from a staging directory. Its own test checks the result before a move can delete anything.
        Dim work = Path.Combine(Path.GetDirectoryName(local), "archive-add-" & Guid.NewGuid().ToString("N"))
        Dim relative = Places.EntryOf(inner, name).Replace("/"c, "\"c)
        Dim placed = Path.Combine(work, relative)
        Directory.CreateDirectory(Path.GetDirectoryName(placed))
        If Directory.Exists(local) Then Directory.Move(local, placed) Else File.Move(local, placed)
        Dim add = SevenZip.Run(SevenZip.AddArgs(archive, SevenZip.NewList({relative})), token, SevenZip.JobLimit, work)
        Return add.Ok AndAlso SevenZip.Run(SevenZip.TestArgs(archive), token, SevenZip.JobLimit).Ok
    End Function
End Module
