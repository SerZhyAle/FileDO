Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Threading.Tasks

' Outcome of attempting a direct peer-to-peer remote copy before falling back to relayed staging.
Friend Enum PeerCopyOutcomeKind
    Completed = 0
    FallbackFull = 1
    FallbackRemaining = 2
End Enum

Friend NotInheritable Class PeerCopyAttemptResult
    Public Property Kind As PeerCopyOutcomeKind
    Public Property Succeeded As Boolean
    Public Property RemainingNames As IReadOnlyList(Of String) = Array.Empty(Of String)()
    Public Property UsedDirect As Boolean
    Public Property UsedPushFallback As Boolean
    Public Property ExecutorDeviceId As String = ""
    Public Property JobId As String = ""

    Public Shared Function Completed(succeeded As Boolean,
                                     Optional usedDirect As Boolean = True,
                                     Optional usedPush As Boolean = False,
                                     Optional executorDeviceId As String = "",
                                     Optional jobId As String = "") As PeerCopyAttemptResult
        Return New PeerCopyAttemptResult With {
            .Kind = PeerCopyOutcomeKind.Completed,
            .Succeeded = succeeded,
            .RemainingNames = Array.Empty(Of String)(),
            .UsedDirect = usedDirect,
            .UsedPushFallback = usedPush,
            .ExecutorDeviceId = If(executorDeviceId, ""),
            .JobId = If(jobId, "")
        }
    End Function

    Public Shared Function FallbackFull() As PeerCopyAttemptResult
        Return New PeerCopyAttemptResult With {
            .Kind = PeerCopyOutcomeKind.FallbackFull,
            .RemainingNames = Array.Empty(Of String)()
        }
    End Function

    Public Shared Function FallbackRemaining(remainingNames As IReadOnlyList(Of String),
                                             Optional executorDeviceId As String = "",
                                             Optional jobId As String = "") As PeerCopyAttemptResult
        Return New PeerCopyAttemptResult With {
            .Kind = PeerCopyOutcomeKind.FallbackRemaining,
            .RemainingNames = If(remainingNames, Array.Empty(Of String)()),
            .UsedDirect = True,
            .ExecutorDeviceId = If(executorDeviceId, ""),
            .JobId = If(jobId, "")
        }
    End Function
End Class

' Abstraction over Sza.ExchangeKit's typed peer-copy controller calls so deterministic selftests run without a server.
Friend Interface IDevicePeerCopyTransport
    Function GetRemoteCommandsAsync(entryId As String, targetDeviceId As String, timeoutMs As Integer, lang As String,
                                    ct As CancellationToken) As Task(Of IReadOnlyList(Of ExchangeKitRemoteCommand))
    Function StartPeerCopyAsync(entryId As String, destinationDeviceId As String, request As RemoteControlPeerCopyStartRequest,
                                timeoutMs As Integer, sourceDeviceId As String, sourceAdvertisesPush As Boolean,
                                ct As CancellationToken) As Task(Of RemoteControlPeerCopyStartResult)
    Function GetPeerCopyStatusAsync(entryId As String, executorDeviceId As String, request As RemoteControlPeerCopyStatusRequest,
                                    timeoutMs As Integer, ct As CancellationToken) As Task(Of RemoteControlPeerCopyStatusResult)
    Function CollectPeerCopyStatusAsync(entryId As String, executorDeviceId As String, jobId As String, timeoutMs As Integer,
                                        pageLimit As Integer, ct As CancellationToken) As Task(Of RemoteControlPeerCopyStatusResult)
    Function CancelPeerCopyAsync(entryId As String, executorDeviceId As String, jobId As String, timeoutMs As Integer,
                                 ct As CancellationToken) As Task(Of RemoteControlPeerCopyCancelResult)
End Interface

' Coordinates direct peer-to-peer SFTP copy between two linked remote computers via Sza.ExchangeKit's
' typed controller helper (DEVICE-EXCHANGE 1.54 item JU, REMOTE-CONTROL 0.38 rule 38).
' Zero file bytes are staged on the controller PC. Move deletes source items ONLY after verified: true
' is reported in a complete terminal status matching the active job id.
Friend Module DevicePeerCopy
    Friend Const CommandTimeoutMs As Integer = 15000
    Friend Const StartTimeoutMs As Integer = 25000
    Friend Const CancelTimeoutMs As Integer = 8000
    Friend Const PollIntervalMs As Integer = 300
    Friend Const MaxConsecutivePollFailures As Integer = 3

    Friend Property TransportForTest As IDevicePeerCopyTransport
    Friend Property PollDelayForTest As Action(Of Integer, CancellationToken)

    Private NotInheritable Class LiveDevicePeerCopyTransport
        Implements IDevicePeerCopyTransport

        Public Function GetRemoteCommandsAsync(entryId As String, targetDeviceId As String, timeoutMs As Integer, lang As String,
                                               ct As CancellationToken) As Task(Of IReadOnlyList(Of ExchangeKitRemoteCommand)) Implements IDevicePeerCopyTransport.GetRemoteCommandsAsync
            Return CommanderExchange.Client().GetRemoteCommandsAsync(entryId, targetDeviceId, timeoutMs, lang, ct)
        End Function

        Public Function StartPeerCopyAsync(entryId As String, destinationDeviceId As String, request As RemoteControlPeerCopyStartRequest,
                                           timeoutMs As Integer, sourceDeviceId As String, sourceAdvertisesPush As Boolean,
                                           ct As CancellationToken) As Task(Of RemoteControlPeerCopyStartResult) Implements IDevicePeerCopyTransport.StartPeerCopyAsync
            Return CommanderExchange.Client().StartPeerCopyAsync(entryId, destinationDeviceId, request, timeoutMs, sourceDeviceId, sourceAdvertisesPush, ct)
        End Function

        Public Function GetPeerCopyStatusAsync(entryId As String, executorDeviceId As String, request As RemoteControlPeerCopyStatusRequest,
                                               timeoutMs As Integer, ct As CancellationToken) As Task(Of RemoteControlPeerCopyStatusResult) Implements IDevicePeerCopyTransport.GetPeerCopyStatusAsync
            Return CommanderExchange.Client().GetPeerCopyStatusAsync(entryId, executorDeviceId, request, timeoutMs, ct)
        End Function

        Public Function CollectPeerCopyStatusAsync(entryId As String, executorDeviceId As String, jobId As String, timeoutMs As Integer,
                                                   pageLimit As Integer, ct As CancellationToken) As Task(Of RemoteControlPeerCopyStatusResult) Implements IDevicePeerCopyTransport.CollectPeerCopyStatusAsync
            Return CommanderExchange.Client().CollectPeerCopyStatusAsync(entryId, executorDeviceId, jobId, timeoutMs, pageLimit, ct)
        End Function

        Public Function CancelPeerCopyAsync(entryId As String, executorDeviceId As String, jobId As String, timeoutMs As Integer,
                                            ct As CancellationToken) As Task(Of RemoteControlPeerCopyCancelResult) Implements IDevicePeerCopyTransport.CancelPeerCopyAsync
            Return CommanderExchange.Client().CancelPeerCopyAsync(entryId, executorDeviceId, jobId, timeoutMs, ct)
        End Function
    End Class

    Private Sub WaitPoll(ms As Integer, token As CancellationToken)
        If PollDelayForTest IsNot Nothing Then
            PollDelayForTest.Invoke(ms, token)
            Return
        End If
        If token.WaitHandle.WaitOne(ms) Then token.ThrowIfCancellationRequested()
    End Sub

    Friend Function TryCopy(sourceId As String, sourceInner As String, targetId As String, targetInner As String,
                            names As IList(Of String), move As Boolean, report As DeviceTransfer,
                            token As CancellationToken) As PeerCopyAttemptResult
        If names Is Nothing OrElse names.Count = 0 OrElse names.Count > RemoteControlPeerCopyLimits.ItemsMaxCount Then
            Return PeerCopyAttemptResult.FallbackFull()
        End If
        If String.Equals(sourceId, targetId, StringComparison.Ordinal) Then
            Return PeerCopyAttemptResult.FallbackFull()
        End If
        ' Keep existing relay selftests isolated from the live exchange client.
        If TransportForTest Is Nothing AndAlso DeviceSessions.ClientForTest IsNot Nothing Then
            Return PeerCopyAttemptResult.FallbackFull()
        End If

        Dim sourceFolder = DeviceSessions.FolderOf(sourceId)
        Dim targetFolder = DeviceSessions.FolderOf(targetId)
        If sourceFolder Is Nothing OrElse targetFolder Is Nothing OrElse
           Not sourceFolder.CanOpen OrElse Not targetFolder.CanOpen OrElse
           String.IsNullOrEmpty(sourceFolder.DeviceId) OrElse String.IsNullOrEmpty(targetFolder.DeviceId) OrElse
           String.Equals(sourceFolder.DeviceId, targetFolder.DeviceId, StringComparison.Ordinal) Then
            Return PeerCopyAttemptResult.FallbackFull()
        End If

        If Not RemoteControlPeerCopyValidation.IsValidResourceId(sourceId) OrElse
           Not RemoteControlPeerCopyValidation.IsValidResourceId(targetId) Then
            Return PeerCopyAttemptResult.FallbackFull()
        End If

        Dim cleanSrcInner As String
        Dim cleanDstInner As String
        Try
            cleanSrcInner = DevicePaths.Clean(sourceInner)
            cleanDstInner = DevicePaths.Clean(targetInner)
        Catch ex As DeviceFailure
            Return PeerCopyAttemptResult.FallbackFull()
        End Try
        If Not RemoteControlPeerCopyValidation.IsValidRelativePath(cleanSrcInner) OrElse
           Not RemoteControlPeerCopyValidation.IsValidRelativePath(cleanDstInner) Then
            Return PeerCopyAttemptResult.FallbackFull()
        End If

        Dim requestedItems As New List(Of String)(names.Count)
        Dim seen As New HashSet(Of String)(StringComparer.Ordinal)
        For Each rawName In names
            If String.IsNullOrEmpty(rawName) OrElse Not RemoteControlPeerCopyValidation.IsValidItemName(rawName) Then
                Return PeerCopyAttemptResult.FallbackFull()
            End If
            If seen.Add(rawName) Then requestedItems.Add(rawName)
        Next
        If requestedItems.Count = 0 OrElse requestedItems.Count > RemoteControlPeerCopyLimits.ItemsMaxCount Then
            Return PeerCopyAttemptResult.FallbackFull()
        End If

        Dim entryId = DeviceSessions.EntryId()
        If String.IsNullOrEmpty(entryId) Then
            Return PeerCopyAttemptResult.FallbackFull()
        End If

        ' Standby processes route over the owner's broker rather than opening a competing control stream.
        If TransportForTest Is Nothing Then
            If ExchangeConnection.OpenWindowCount > 0 Then
                ExchangeConnection.EnsureSyncedAsync(token).GetAwaiter().GetResult()
            End If
            Dim secretsDir = ""
            If ExchangeConnection.ShouldRouteViaBroker(secretsDir) Then
                Return PeerCopyAttemptResult.FallbackFull()
            End If
            If CommanderExchange.IsSessionReplacedFor(entryId) Then
                Return PeerCopyAttemptResult.FallbackFull()
            End If
        End If

        If token.IsCancellationRequested Then
            MarkUnfinished(report, requestedItems)
            report.Progress.Finish(False)
            report.SyncFromProgress()
            report.Tick()
            Return PeerCopyAttemptResult.Completed(False, usedDirect:=False)
        End If

        Dim transport As IDevicePeerCopyTransport = If(TransportForTest, DirectCast(New LiveDevicePeerCopyTransport(), IDevicePeerCopyTransport))

        Dim targetCommands = SafeGetCommands(transport, entryId, targetFolder.DeviceId, token)
        If token.IsCancellationRequested Then
            MarkUnfinished(report, requestedItems)
            report.Progress.Finish(False)
            report.SyncFromProgress()
            report.Tick()
            Return PeerCopyAttemptResult.Completed(False, usedDirect:=False)
        End If
        If Not ExchangeKitPeerCopy.SupportsDirection(targetCommands, RemoteControlPeerCopyLimits.DirectionPull) Then
            Return PeerCopyAttemptResult.FallbackFull()
        End If

        Dim sourceCommands = SafeGetCommands(transport, entryId, sourceFolder.DeviceId, token)
        If token.IsCancellationRequested Then
            MarkUnfinished(report, requestedItems)
            report.Progress.Finish(False)
            report.SyncFromProgress()
            report.Tick()
            Return PeerCopyAttemptResult.Completed(False, usedDirect:=False)
        End If
        Dim sourceAdvertisesPush = ExchangeKitPeerCopy.SupportsDirection(sourceCommands, RemoteControlPeerCopyLimits.DirectionPush)

        Dim jobId = "pc-" & Guid.NewGuid().ToString("N")
        Dim startReq As New RemoteControlPeerCopyStartRequest(
            jobId, sourceId, targetId, requestedItems,
            RemoteControlPeerCopyLimits.DirectionPull,
            cleanSrcInner, cleanDstInner,
            RemoteControlPeerCopyLimits.CollisionRename,
            RemoteControlPeerCopyLimits.ConnectTimeoutDefaultSeconds)
        Dim invalidField As String = Nothing
        If Not startReq.Validate(invalidField) Then
            Return PeerCopyAttemptResult.FallbackFull()
        End If

        Dim startRes As RemoteControlPeerCopyStartResult
        Try
            startRes = transport.StartPeerCopyAsync(entryId, targetFolder.DeviceId, startReq, StartTimeoutMs,
                                                    sourceFolder.DeviceId, sourceAdvertisesPush, token).GetAwaiter().GetResult()
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            MarkUnfinished(report, requestedItems)
            report.Progress.Finish(False)
            report.SyncFromProgress()
            report.Tick()
            Return PeerCopyAttemptResult.Completed(False, usedDirect:=False, jobId:=jobId)
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Return PeerCopyAttemptResult.FallbackFull()
        Catch ex As Exception When IsTransientTransportException(ex)
            Return PeerCopyAttemptResult.FallbackFull()
        End Try

        If startRes Is Nothing Then
            Return PeerCopyAttemptResult.FallbackFull()
        End If

        If Not startRes.Accepted Then
            Dim fb = If(startRes.Fallback,
                        RemoteControlPeerCopyClassifier.Classify(startRes.Status, startRes.Reason,
                                                                 RemoteControlPeerCopyLimits.DirectionPull,
                                                                 sourceAdvertisesPush, 0, False))
            If fb.IsSecurityRefusal Then
                Return SurfaceFatal(report, requestedItems,
                                    MapPeerCopyReason(RemoteControlPeerCopyReasons.HostKeyMismatch,
                                                      targetFolder.DeviceName, sourceFolder.DeviceName,
                                                      RemoteControlPeerCopyLimits.DirectionPull),
                                    usedPush:=startRes.UsedPushFallback,
                                    executorDeviceId:=startRes.ExecutorDeviceId,
                                    jobId:=jobId)
            End If
            If fb.Action = RemoteControlPeerCopyFallbackAction.FallbackToRelayed OrElse
               fb.Action = RemoteControlPeerCopyFallbackAction.TryPushThenFallback Then
                Return PeerCopyAttemptResult.FallbackFull()
            End If
            Dim failReason = If(Not String.IsNullOrEmpty(startRes.Reason), startRes.Reason, fb.Reason)
            Return SurfaceFatal(report, requestedItems,
                                MapPeerCopyReason(failReason, targetFolder.DeviceName, sourceFolder.DeviceName,
                                                  RemoteControlPeerCopyLimits.DirectionPull),
                                usedPush:=startRes.UsedPushFallback,
                                executorDeviceId:=startRes.ExecutorDeviceId,
                                jobId:=jobId)
        End If

        Dim activeJobId = If(Not String.IsNullOrEmpty(startRes.JobId), startRes.JobId, jobId)
        Dim executorDeviceId = If(Not String.IsNullOrEmpty(startRes.ExecutorDeviceId), startRes.ExecutorDeviceId, targetFolder.DeviceId)
        Dim activeDirection = If(Not String.IsNullOrEmpty(startRes.Direction), startRes.Direction, RemoteControlPeerCopyLimits.DirectionPull)
        Dim progressPhase = If(String.Equals(activeDirection, RemoteControlPeerCopyLimits.DirectionPush, StringComparison.Ordinal),
                               TransferPhase.Sending, TransferPhase.Receiving)

        report.Progress.BeginPlan(requestedItems.Count, 0L, 1)
        report.SyncFromProgress()
        report.Tick()

        Dim knownTotalFiles As Integer = requestedItems.Count
        Dim knownTotalBytes As Long = 0L
        Dim reportedBytes As Long = 0L
        Dim reportedFiles As Integer = 0
        Dim consecutiveFailures As Integer = 0
        Dim lastPollReason As String = ""

        ' Poll lightweight status pages until the executor reports a terminal state or user cancels.
        Do
            If token.IsCancellationRequested Then
                SendBestEffortCancel(transport, entryId, executorDeviceId, activeJobId)
                MarkUnfinished(report, requestedItems)
                report.Progress.Finish(False)
                report.SyncFromProgress()
                report.Tick()
                Return PeerCopyAttemptResult.Completed(False, usedDirect:=True, usedPush:=startRes.UsedPushFallback,
                                                       executorDeviceId:=executorDeviceId, jobId:=activeJobId)
            End If

            Dim statusReq As New RemoteControlPeerCopyStatusRequest(activeJobId, 0, 0, 0, 0)
            Dim page = SafeGetStatusPage(transport, entryId, executorDeviceId, statusReq, token)
            If token.IsCancellationRequested Then Continue Do

            If page Is Nothing OrElse Not page.Succeeded Then
                If page IsNot Nothing AndAlso page.Fallback IsNot Nothing AndAlso page.Fallback.IsSecurityRefusal Then
                    Return SurfaceFatal(report, requestedItems,
                                        MapPeerCopyReason(RemoteControlPeerCopyReasons.HostKeyMismatch,
                                                          targetFolder.DeviceName, sourceFolder.DeviceName, activeDirection),
                                        usedPush:=startRes.UsedPushFallback, executorDeviceId:=executorDeviceId, jobId:=activeJobId)
                End If
                If page IsNot Nothing AndAlso String.Equals(page.Reason, RemoteControlPeerCopyReasons.NotFound, StringComparison.Ordinal) Then
                    ' Executor lost job state; do not fall back to relay to avoid duplicate placement.
                    Dim lostFail = New DeviceFailure(DeviceFailureKind.Dropped, "peer copy job not found") With {
                        .Device = DeviceNameForExecutor(activeDirection, targetFolder.DeviceName, sourceFolder.DeviceName),
                        .Reason = RemoteControlPeerCopyReasons.NotFound
                    }
                    Return SurfaceFatal(report, requestedItems, lostFail,
                                        usedPush:=startRes.UsedPushFallback, executorDeviceId:=executorDeviceId, jobId:=activeJobId)
                End If
                consecutiveFailures += 1
                lastPollReason = If(page IsNot Nothing AndAlso Not String.IsNullOrEmpty(page.Reason), page.Reason, "unavailable")
                If consecutiveFailures >= MaxConsecutivePollFailures Then
                    ' Do not relay on lost status: the executor may still be running and writing files.
                    Dim pollKind = If(String.Equals(lastPollReason, "timeout", StringComparison.Ordinal),
                                      DeviceFailureKind.TimedOut, DeviceFailureKind.Dropped)
                    Dim pollFail = New DeviceFailure(pollKind, lastPollReason) With {
                        .Device = DeviceNameForExecutor(activeDirection, targetFolder.DeviceName, sourceFolder.DeviceName),
                        .Reason = lastPollReason
                    }
                    Return SurfaceFatal(report, requestedItems, pollFail,
                                        usedPush:=startRes.UsedPushFallback, executorDeviceId:=executorDeviceId, jobId:=activeJobId)
                End If
                Try
                    WaitPoll(PollIntervalMs, token)
                Catch ex As OperationCanceledException When token.IsCancellationRequested
                End Try
                Continue Do
            End If

            consecutiveFailures = 0
            If Not String.IsNullOrEmpty(page.JobId) AndAlso Not String.Equals(page.JobId, activeJobId, StringComparison.Ordinal) Then
                Dim mismatchFail = New DeviceFailure(DeviceFailureKind.Failed, "peer copy job id mismatch") With {
                    .Device = DeviceNameForExecutor(activeDirection, targetFolder.DeviceName, sourceFolder.DeviceName)
                }
                Return SurfaceFatal(report, requestedItems, mismatchFail,
                                    usedPush:=startRes.UsedPushFallback, executorDeviceId:=executorDeviceId, jobId:=activeJobId)
            End If

            ApplyStatusProgress(report, page, progressPhase, knownTotalFiles, knownTotalBytes, reportedBytes, reportedFiles)
            If page.IsTerminal Then Exit Do

            Try
                WaitPoll(PollIntervalMs, token)
            Catch ex As OperationCanceledException When token.IsCancellationRequested
            End Try
        Loop

        If token.IsCancellationRequested Then
            SendBestEffortCancel(transport, entryId, executorDeviceId, activeJobId)
            MarkUnfinished(report, requestedItems)
            report.Progress.Finish(False)
            report.SyncFromProgress()
            report.Tick()
            Return PeerCopyAttemptResult.Completed(False, usedDirect:=True, usedPush:=startRes.UsedPushFallback,
                                                   executorDeviceId:=executorDeviceId, jobId:=activeJobId)
        End If

        Dim finalStatus = SafeCollectStatus(transport, entryId, executorDeviceId, activeJobId, token)
        If token.IsCancellationRequested Then
            MarkUnfinished(report, requestedItems)
            report.Progress.Finish(False)
            report.SyncFromProgress()
            report.Tick()
            Return PeerCopyAttemptResult.Completed(False, usedDirect:=True, usedPush:=startRes.UsedPushFallback,
                                                   executorDeviceId:=executorDeviceId, jobId:=activeJobId)
        End If

        If finalStatus Is Nothing OrElse Not finalStatus.Succeeded OrElse Not finalStatus.IsTerminal OrElse
           Not String.Equals(finalStatus.JobId, activeJobId, StringComparison.Ordinal) Then
            If finalStatus IsNot Nothing AndAlso finalStatus.Fallback IsNot Nothing AndAlso finalStatus.Fallback.IsSecurityRefusal Then
                Return SurfaceFatal(report, requestedItems,
                                    MapPeerCopyReason(RemoteControlPeerCopyReasons.HostKeyMismatch,
                                                      targetFolder.DeviceName, sourceFolder.DeviceName, activeDirection),
                                    usedPush:=startRes.UsedPushFallback, executorDeviceId:=executorDeviceId, jobId:=activeJobId)
            End If
            Dim reason = If(finalStatus IsNot Nothing AndAlso Not String.IsNullOrEmpty(finalStatus.Reason), finalStatus.Reason, "unavailable")
            Dim kind = If(String.Equals(reason, "timeout", StringComparison.Ordinal), DeviceFailureKind.TimedOut, DeviceFailureKind.Dropped)
            Dim statusFail = New DeviceFailure(kind, reason) With {
                .Device = DeviceNameForExecutor(activeDirection, targetFolder.DeviceName, sourceFolder.DeviceName),
                .Reason = reason
            }
            Return SurfaceFatal(report, requestedItems, statusFail,
                                usedPush:=startRes.UsedPushFallback, executorDeviceId:=executorDeviceId, jobId:=activeJobId)
        End If

        ApplyStatusProgress(report, finalStatus, progressPhase, knownTotalFiles, knownTotalBytes, reportedBytes, reportedFiles)

        Dim finalFallback = If(finalStatus.Fallback,
                               RemoteControlPeerCopyClassifier.ClassifyStatus(finalStatus, activeDirection, False))
        If finalFallback.IsSecurityRefusal Then
            Return SurfaceFatal(report, requestedItems,
                                MapPeerCopyReason(RemoteControlPeerCopyReasons.HostKeyMismatch,
                                                  targetFolder.DeviceName, sourceFolder.DeviceName, activeDirection),
                                usedPush:=startRes.UsedPushFallback, executorDeviceId:=executorDeviceId, jobId:=activeJobId)
        End If

        Dim safeCompleted = VerifiedCompletedSnapshot(requestedItems, finalStatus, activeJobId)
        Dim deletableNames = ExchangeKitPeerCopy.FilterDeletableMoveItems(requestedItems, safeCompleted)
        Dim completedByName As New Dictionary(Of String, RemoteControlPeerCopyCompletedItem)(StringComparer.Ordinal)
        If finalStatus.CompletedItems IsNot Nothing Then
            For Each ci In finalStatus.CompletedItems
                If ci IsNot Nothing AndAlso Not String.IsNullOrEmpty(ci.Name) AndAlso Not completedByName.ContainsKey(ci.Name) Then
                    completedByName(ci.Name) = ci
                End If
            Next
        End If

        For Each verifiedName In deletableNames
            Dim ci As RemoteControlPeerCopyCompletedItem = Nothing
            If completedByName.TryGetValue(verifiedName, ci) AndAlso ci IsNot Nothing Then
                Dim placedName = If(Not String.IsNullOrEmpty(ci.TargetName), ci.TargetName, ci.Name)
                report.Copied.Add(DevicePaths.Join(cleanDstInner, placedName))
                report.FilesTarget?.FinishFile(placedName, Math.Max(0L, ci.Bytes), "done")
            End If
        Next

        ' Before a move deletes the originals: their dates are the only proof.
        NoteLostDates(sourceId, cleanSrcInner, targetId, cleanDstInner,
                      deletableNames.Where(Function(n) completedByName.ContainsKey(n)).Select(Function(n) completedByName(n)), report, token)

        ' Complete clean success.
        If finalStatus.State = RemoteControlPeerCopyState.Done AndAlso
           finalStatus.FailedCount = 0 AndAlso
           (finalStatus.Failures Is Nothing OrElse finalStatus.Failures.Count = 0) Then
            If move AndAlso Not token.IsCancellationRequested AndAlso deletableNames.Count > 0 Then
                DeleteVerifiedMoveSources(sourceId, cleanSrcInner, sourceFolder, requestedItems, safeCompleted, completedByName, report, token)
            End If
            Dim allOk = report.Problems.Count = 0 AndAlso report.Unfinished.Count = 0 AndAlso
                        report.Failures.Count = 0 AndAlso Not token.IsCancellationRequested
            report.Progress.Finish(allOk)
            report.SyncFromProgress()
            report.Tick()
            Return PeerCopyAttemptResult.Completed(allOk, usedDirect:=True, usedPush:=startRes.UsedPushFallback,
                                                   executorDeviceId:=executorDeviceId, jobId:=activeJobId)
        End If

        ' Pre-placement / zero-file terminal failure eligible for full relay fallback.
        If (finalStatus.State = RemoteControlPeerCopyState.Failed OrElse finalStatus.State = RemoteControlPeerCopyState.Cancelled) AndAlso
           finalFallback.Action = RemoteControlPeerCopyFallbackAction.FallbackToRelayed AndAlso
           finalStatus.FilesDone = 0 AndAlso
           deletableNames.Count = 0 Then
            Return PeerCopyAttemptResult.FallbackFull()
        End If

        Dim primaryReason = If(Not String.IsNullOrEmpty(finalStatus.JobReason), finalStatus.JobReason, finalStatus.Reason)

        ' Mid-transfer transport interruption with partial verified items: never re-copy verified items;
        ' delete verified Move sources first, then hand ONLY unverified remaining items to the relay.
        If finalFallback.Action = RemoteControlPeerCopyFallbackAction.FallbackUnverifiedOnly AndAlso
           IsMidTransferRelayReason(primaryReason) AndAlso
           Not finalStatus.MoreCompleted AndAlso
           Not token.IsCancellationRequested Then
            Dim remaining = RemoteControlPeerCopyClassifier.ComputeRemainingUnverifiedItems(requestedItems, safeCompleted)
            If remaining.Count > 0 Then
                If move AndAlso deletableNames.Count > 0 Then
                    DeleteVerifiedMoveSources(sourceId, cleanSrcInner, sourceFolder, requestedItems, safeCompleted, completedByName, report, token)
                End If
                Return PeerCopyAttemptResult.FallbackRemaining(remaining, executorDeviceId:=executorDeviceId, jobId:=activeJobId)
            End If
        End If

        ' Partial failure, permanent error, or external cancel: report failures and never relay.
        Dim verifiedSet As New HashSet(Of String)(deletableNames, StringComparer.Ordinal)
        Dim hasFailures = finalStatus.Failures IsNot Nothing AndAlso finalStatus.Failures.Count > 0
        If hasFailures Then
            For Each f In finalStatus.Failures
                If f Is Nothing Then Continue For
                Dim relPath = If(Not String.IsNullOrEmpty(f.Path), f.Path, f.Item)
                Dim mapped = MapPeerCopyReason(f.Reason, targetFolder.DeviceName, sourceFolder.DeviceName, activeDirection)
                report.RecordFileFailure(relPath, mapped, sourceId, DevicePaths.Join(cleanSrcInner, relPath),
                                         targetId, DevicePaths.Join(cleanDstInner, relPath), move, 0L)
                report.FilesTarget?.FinishFile(Path.GetFileName(relPath.Replace("/"c, "\"c)), 0L, "failed")
            Next
        Else
            Dim topFail = MapPeerCopyReason(primaryReason, targetFolder.DeviceName, sourceFolder.DeviceName, activeDirection)
            report.Broke = topFail
            report.Problems.Add(topFail.Words(Nothing))
        End If

        For Each reqName In requestedItems
            If Not verifiedSet.Contains(reqName) AndAlso Not report.Unfinished.Contains(reqName) Then
                report.Unfinished.Add(reqName)
            End If
        Next

        If move AndAlso Not token.IsCancellationRequested AndAlso
           finalStatus.State <> RemoteControlPeerCopyState.Cancelled AndAlso
           deletableNames.Count > 0 Then
            DeleteVerifiedMoveSources(sourceId, cleanSrcInner, sourceFolder, requestedItems, safeCompleted, completedByName, report, token)
        End If

        report.Progress.Finish(False)
        report.SyncFromProgress()
        report.Tick()
        Return PeerCopyAttemptResult.Completed(False, usedDirect:=True, usedPush:=startRes.UsedPushFallback,
                                               executorDeviceId:=executorDeviceId, jobId:=activeJobId)
    End Function

    ' The computer that runs a direct copy keeps the dates of all files or, before fms-lite:FMSWIN-1562, of none: one copied
    ' file tells. Never fails the copy.
    Private Sub NoteLostDates(sourceId As String, sourceInner As String, targetId As String, targetInner As String,
                              items As IEnumerable(Of RemoteControlPeerCopyCompletedItem), report As DeviceTransfer, token As CancellationToken)
        Const MaxItems = 5, MaxDepth = 8
        Try
            For Each ci In items.Take(MaxItems)
                Dim srcEntry = DevicePaths.Join(sourceInner, ci.Name)
                Dim dstEntry = DevicePaths.Join(targetInner, If(String.IsNullOrEmpty(ci.TargetName), ci.Name, ci.TargetName))
                Dim original = DeviceSessions.Run(sourceId, Function(c) c.Stat(srcEntry), token)
                Dim depth = 0
                While original IsNot Nothing AndAlso original.IsFolder AndAlso depth < MaxDepth
                    Dim children = DeviceSessions.Run(sourceId, Function(c) c.List(srcEntry), token)
                    original = If(children.FirstOrDefault(Function(x) Not x.IsFolder), children.FirstOrDefault())
                    If original Is Nothing Then Exit While
                    srcEntry = DevicePaths.Join(srcEntry, original.Name)
                    dstEntry = DevicePaths.Join(dstEntry, original.Name)
                    depth += 1
                End While
                If original Is Nothing OrElse original.IsFolder Then Continue For
                Dim wanted = original.Modified.ToUniversalTime()
                If Not DeviceTransfer.DateFits(wanted) Then Continue For
                Dim copied = DeviceSessions.Run(targetId, Function(c) c.Stat(dstEntry), token)
                If copied Is Nothing OrElse copied.IsFolder OrElse copied.Size <> original.Size Then Continue For
                If Not DeviceTransfer.SameDate(copied.Modified, wanted) Then report.NoteDatesNotKept(targetId)
                Return
            Next
        Catch ex As OperationCanceledException When token.IsCancellationRequested
        Catch ex As DeviceFailure
        End Try
    End Sub

    ' Builds a verified-only completed item list strictly enforcing complete terminal status, matching job id,
    ' no truncated pages, and zero failure records for any candidate top-level item.
    Private Function VerifiedCompletedSnapshot(requestedItems As IList(Of String),
                                               status As RemoteControlPeerCopyStatusResult,
                                               expectedJobId As String) As List(Of RemoteControlPeerCopyCompletedItem)
        Dim safe As New List(Of RemoteControlPeerCopyCompletedItem)()
        If status Is Nothing OrElse Not status.Succeeded OrElse Not status.IsTerminal OrElse
           status.MoreCompleted OrElse status.MoreFailures OrElse
           String.IsNullOrEmpty(expectedJobId) OrElse
           Not String.Equals(status.JobId, expectedJobId, StringComparison.Ordinal) Then
            Return safe
        End If
        If status.CompletedItems Is Nothing Then Return safe

        Dim failedItems As New HashSet(Of String)(StringComparer.Ordinal)
        If status.Failures IsNot Nothing Then
            For Each f In status.Failures
                If f IsNot Nothing AndAlso Not String.IsNullOrEmpty(f.Item) Then failedItems.Add(f.Item)
            Next
        End If
        Dim unverifiedItems As New HashSet(Of String)(StringComparer.Ordinal)
        For Each ci In status.CompletedItems
            If ci IsNot Nothing AndAlso Not ci.Verified AndAlso Not String.IsNullOrEmpty(ci.Name) Then
                unverifiedItems.Add(ci.Name)
            End If
        Next
        Dim requestedSet As New HashSet(Of String)(requestedItems, StringComparer.Ordinal)
        For Each ci In status.CompletedItems
            If ci Is Nothing OrElse Not ci.Verified OrElse String.IsNullOrEmpty(ci.Name) Then Continue For
            If Not requestedSet.Contains(ci.Name) Then Continue For
            If failedItems.Contains(ci.Name) OrElse unverifiedItems.Contains(ci.Name) Then Continue For
            safe.Add(ci)
        Next
        Return safe
    End Function

    Private Sub DeleteVerifiedMoveSources(sourceId As String, cleanSrcInner As String, sourceFolder As DeviceFolder,
                                          requestedItems As IList(Of String),
                                          safeCompleted As IReadOnlyList(Of RemoteControlPeerCopyCompletedItem),
                                          completedByName As Dictionary(Of String, RemoteControlPeerCopyCompletedItem),
                                          report As DeviceTransfer, token As CancellationToken)
        Dim deleteCallback As Func(Of String, CancellationToken, Task(Of Boolean)) =
            Function(itemName As String, ct As CancellationToken) As Task(Of Boolean)
                ct.ThrowIfCancellationRequested()
                Try
                    Dim srcEntry = DevicePaths.Join(cleanSrcInner, itemName)
                    Dim st = DeviceSessions.Run(sourceId, Function(c) c.Stat(srcEntry), ct)
                    If st Is Nothing Then Return Task.FromResult(True)
                    If Not st.IsFolder Then
                        DeviceTransfer.DeleteEntry(sourceId, srcEntry, False, ct)
                        Return Task.FromResult(True)
                    End If

                    Dim curFiles As New List(Of Tuple(Of String, String, Long, DateTime))()
                    Dim curTargetFolders As New List(Of String)()
                    Dim curSourceFolders As New List(Of String)()
                    curSourceFolders.Add(srcEntry)
                    DeviceTransfer.WalkRemoteEntries(sourceId, srcEntry, srcEntry, curFiles, curTargetFolders, curSourceFolders, ct)

                    ' If a new file arrived inside the folder after remote verification, preserve the source folder.
                    Dim ci As RemoteControlPeerCopyCompletedItem = Nothing
                    If completedByName.TryGetValue(itemName, ci) AndAlso ci IsNot Nothing AndAlso
                       ci.Files > 0 AndAlso curFiles.Count > ci.Files Then
                        report.Problems.Add(itemName & ": " & ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Failed)))
                        Return Task.FromResult(False)
                    End If

                    If sourceFolder IsNot Nothing AndAlso sourceFolder.RecycleBin Then
                        Try
                            DeviceTransfer.DeleteEntry(sourceId, srcEntry, True, ct)
                            Return Task.FromResult(True)
                        Catch ex As DeviceFailure When ex.Kind = DeviceFailureKind.Failed
                            ' Server cannot delete a non-empty folder as one item; delete snapshot entries child-by-child.
                        End Try
                    End If

                    For Each f In curFiles
                        ct.ThrowIfCancellationRequested()
                        DeviceTransfer.DeleteEntry(sourceId, f.Item1, False, ct)
                    Next
                    For i = curSourceFolders.Count - 1 To 0 Step -1
                        ct.ThrowIfCancellationRequested()
                        DeviceTransfer.DeleteEntry(sourceId, curSourceFolders(i), True, ct)
                    Next
                    Return Task.FromResult(True)
                Catch ex As OperationCanceledException
                    Throw
                Catch ex As DeviceFailure
                    report.Problems.Add(itemName & ": " & ex.Words(Nothing))
                    Return Task.FromResult(False)
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                    report.Problems.Add(itemName & ": " & DeviceTransfer.ClassifyLocalIo(ex).Words(Nothing))
                    Return Task.FromResult(False)
                End Try
            End Function

        Try
            ExchangeKitPeerCopy.DeleteVerifiedSourceItemsAsync(requestedItems, safeCompleted, deleteCallback, token).GetAwaiter().GetResult()
        Catch ex As OperationCanceledException When token.IsCancellationRequested
        End Try
    End Sub

    Private Sub ApplyStatusProgress(report As DeviceTransfer, page As RemoteControlPeerCopyStatusResult,
                                    phase As TransferPhase, ByRef knownTotalFiles As Integer,
                                    ByRef knownTotalBytes As Long, ByRef reportedBytes As Long,
                                    ByRef reportedFiles As Integer)
        Dim pageTotalFiles = If(page.FilesTotal > 0, CInt(Math.Min(Integer.MaxValue, page.FilesTotal)), knownTotalFiles)
        Dim pageTotalBytes = Math.Max(0L, page.BytesTotal)
        Dim addFiles = Math.Max(0, pageTotalFiles - knownTotalFiles)
        Dim addBytes = Math.Max(0L, pageTotalBytes - knownTotalBytes)
        If addFiles > 0 OrElse addBytes > 0L Then
            report.Progress.AddPlan(addFiles, addBytes, 1)
            knownTotalFiles += addFiles
            knownTotalBytes += addBytes
        End If

        Dim bytesDone = Math.Max(0L, page.BytesDone)
        If bytesDone > reportedBytes Then
            report.Progress.AddLegBytes(bytesDone - reportedBytes, phase)
            reportedBytes = bytesDone
        ElseIf Not page.IsTerminal Then
            report.Progress.AddLegBytes(0L, phase)
        End If

        Dim filesDone = If(page.FilesDone > 0, CInt(Math.Min(Integer.MaxValue, page.FilesDone)), 0)
        While reportedFiles < filesDone
            report.Progress.CompleteFile()
            reportedFiles += 1
        End While

        If Not String.IsNullOrEmpty(page.CurrentFile) Then
            report.FilesTarget?.UpdateCurrent(page.CurrentFile, reportedBytes, knownTotalBytes, TransferProgressModel.PhaseKeyOf(phase))
        End If
        report.SyncFromProgress()
        report.Tick()
    End Sub

    Private Function IsMidTransferRelayReason(reason As String) As Boolean
        Select Case If(reason, "")
            Case RemoteControlPeerCopyReasons.PeerDisconnected,
                 RemoteControlPeerCopyReasons.ControllerTimeout,
                 RemoteControlPeerCopyReasons.DirectUnreachable,
                 RemoteControlPeerCopyReasons.PinRequired,
                 RemoteControlPeerCopyReasons.ProtectionUnsupported,
                 RemoteControlPeerCopyReasons.ResourceNotFound
                Return True
            Case Else
                Return False
        End Select
    End Function

    Private Function DeviceNameForExecutor(direction As String, targetDeviceName As String, sourceDeviceName As String) As String
        If String.Equals(direction, RemoteControlPeerCopyLimits.DirectionPush, StringComparison.Ordinal) Then
            Return If(sourceDeviceName, "")
        End If
        Return If(targetDeviceName, "")
    End Function

    Private Function MapPeerCopyReason(reason As String, targetDeviceName As String, sourceDeviceName As String,
                                       direction As String) As DeviceFailure
        Dim token = If(reason, "")
        Dim kind As DeviceFailureKind
        Dim device = DeviceNameForExecutor(direction, targetDeviceName, sourceDeviceName)
        Select Case token
            Case RemoteControlPeerCopyReasons.HostKeyMismatch
                kind = DeviceFailureKind.KeyChanged
                device = If(String.Equals(direction, RemoteControlPeerCopyLimits.DirectionPush, StringComparison.Ordinal),
                            If(targetDeviceName, ""), If(sourceDeviceName, ""))
            Case RemoteControlPeerCopyReasons.DiskFull
                kind = DeviceFailureKind.NoSpace
            Case RemoteControlPeerCopyReasons.DestinationDenied
                kind = DeviceFailureKind.Denied
                device = If(targetDeviceName, "")
            Case RemoteControlPeerCopyReasons.SourceDenied
                kind = DeviceFailureKind.Denied
                device = If(sourceDeviceName, "")
            Case RemoteControlPeerCopyReasons.SourceNotFound
                kind = DeviceFailureKind.NotFound
                device = If(sourceDeviceName, "")
            Case RemoteControlPeerCopyReasons.ResourceNotFound
                kind = DeviceFailureKind.NotFound
            Case RemoteControlPeerCopyReasons.PinRequired
                kind = DeviceFailureKind.PinNeeded
            Case RemoteControlPeerCopyReasons.ProtectionUnsupported
                kind = DeviceFailureKind.Unsupported
            Case RemoteControlPeerCopyReasons.PeerDisconnected, RemoteControlPeerCopyReasons.DirectUnreachable
                kind = DeviceFailureKind.Dropped
            Case RemoteControlPeerCopyReasons.ControllerTimeout, "timeout"
                kind = DeviceFailureKind.TimedOut
            Case "busy"
                kind = DeviceFailureKind.Busy
            Case "not-permitted", "declined"
                kind = DeviceFailureKind.Refused
            Case Else
                kind = DeviceFailureKind.Failed
        End Select
        Return New DeviceFailure(kind, token) With {.Device = device, .Reason = token}
    End Function

    Private Function SurfaceFatal(report As DeviceTransfer, requestedItems As IList(Of String), failure As DeviceFailure,
                                  Optional usedPush As Boolean = False, Optional executorDeviceId As String = "",
                                  Optional jobId As String = "") As PeerCopyAttemptResult
        report.Broke = failure
        report.Problems.Add(failure.Words(Nothing))
        MarkUnfinished(report, requestedItems)
        report.Progress.Finish(False)
        report.SyncFromProgress()
        report.Tick()
        Return PeerCopyAttemptResult.Completed(False, usedDirect:=True, usedPush:=usedPush,
                                               executorDeviceId:=executorDeviceId, jobId:=jobId)
    End Function

    Private Sub MarkUnfinished(report As DeviceTransfer, items As IEnumerable(Of String))
        For Each item In items
            If Not report.Unfinished.Contains(item) Then report.Unfinished.Add(item)
        Next
    End Sub

    Private Function SafeGetCommands(transport As IDevicePeerCopyTransport, entryId As String,
                                     deviceId As String, token As CancellationToken) As IReadOnlyList(Of ExchangeKitRemoteCommand)
        Try
            Return transport.GetRemoteCommandsAsync(entryId, deviceId, CommandTimeoutMs, "", token).GetAwaiter().GetResult()
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Return Nothing
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Return Nothing
        Catch ex As Exception When IsTransientTransportException(ex)
            Return Nothing
        End Try
    End Function

    Private Function SafeGetStatusPage(transport As IDevicePeerCopyTransport, entryId As String,
                                       executorDeviceId As String, req As RemoteControlPeerCopyStatusRequest,
                                       token As CancellationToken) As RemoteControlPeerCopyStatusResult
        Try
            Return transport.GetPeerCopyStatusAsync(entryId, executorDeviceId, req, CommandTimeoutMs, token).GetAwaiter().GetResult()
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Return Nothing
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Return Nothing
        Catch ex As Exception When IsTransientTransportException(ex)
            Return Nothing
        End Try
    End Function

    Private Function SafeCollectStatus(transport As IDevicePeerCopyTransport, entryId As String,
                                       executorDeviceId As String, jobId As String,
                                       token As CancellationToken) As RemoteControlPeerCopyStatusResult
        Try
            Return transport.CollectPeerCopyStatusAsync(entryId, executorDeviceId, jobId, CommandTimeoutMs,
                                                        RemoteControlPeerCopyLimits.PageLimitDefault, token).GetAwaiter().GetResult()
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Return Nothing
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Return Nothing
        Catch ex As Exception When IsTransientTransportException(ex)
            Return Nothing
        End Try
    End Function

    Private Sub SendBestEffortCancel(transport As IDevicePeerCopyTransport, entryId As String,
                                     executorDeviceId As String, jobId As String)
        Try
            Using cancelCts As New CancellationTokenSource(CancelTimeoutMs)
                transport.CancelPeerCopyAsync(entryId, executorDeviceId, jobId, CancelTimeoutMs, cancelCts.Token).GetAwaiter().GetResult()
            End Using
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
        End Try
    End Sub

    Private Function IsTransientTransportException(ex As Exception) As Boolean
        Return TypeOf ex Is IOException OrElse TypeOf ex Is InvalidOperationException OrElse
               TypeOf ex Is OperationCanceledException OrElse TypeOf ex Is TimeoutException OrElse
               TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is ArgumentException
    End Function
End Module
