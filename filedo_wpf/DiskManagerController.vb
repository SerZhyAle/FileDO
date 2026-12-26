Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Controls
Imports System.Windows.Threading
Imports Microsoft.Win32
Imports Sza.UiKit.Lists
Imports Sza.UiKit.Model

' Stateful controller for the WPF Disk Manager window: snapshot probe, 5 s polling,
' StateRoot FileSystemWatcher, serial/parallel DiskOp queue, sharing & partition orchestration,
' status line, close confirmation, and public KitMenus context menu builder.
Public NotInheritable Class DiskManagerController
    Implements IDisposable

    Private Const PollSeconds As Integer = 5
    Private Const SettleMs As Integer = 400

    Public NotInheritable Class DiskOp
        Public Action As DiskAction
        Public Record As DiskRecord
        Public Args As List(Of String)
        Public UnmountFirstArgs As List(Of String)
        Public Env As Dictionary(Of String, String)
        Public Run As CliRunner
        Public Stopped As Boolean
        Public ChangesDisks As Boolean
        Public OnSight As Boolean
        Public SharingSteps As List(Of DiskSharingStep)
        Public CompletedSharing As New List(Of String)()
        Public SharingFailure As String = ""
    End Class

    Public NotInheritable Class DiskInfoRow
        Public ReadOnly Id As String
        Public ReadOnly Label As String
        Public ReadOnly Value As String
        Public ReadOnly Monospace As Boolean

        Public Sub New(id As String, label As String, value As String, Optional monospace As Boolean = False)
            Me.Id = id
            Me.Label = label
            Me.Value = value
            Me.Monospace = monospace
        End Sub
    End Class

    Public Event SnapshotApplied(hasDisks As Boolean)

    Private ReadOnly _host As FileDoKitHost
    Private _onJobRequested As Action(Of String, String, String)
    Private _onShellRequested As Action
    Private ReadOnly _queue As New List(Of DiskOp)()
    Private ReadOnly _running As New List(Of DiskOp)()
    Private ReadOnly _busy As New Dictionary(Of String, String)(StringComparer.Ordinal)
    Private ReadOnly _infoByKey As New Dictionary(Of String, String)(StringComparer.Ordinal)
    Private ReadOnly _verifyByKey As New Dictionary(Of String, String)(StringComparer.Ordinal)
    Private ReadOnly _prevPartState As New Dictionary(Of String, String)(StringComparer.Ordinal)
    Private ReadOnly _reconnectedPartitions As New Dictionary(Of String, DateTimeOffset)(StringComparer.Ordinal)

    Private _snapshot As DiskSnapshot = Nothing
    Private _disksDoc As VdDisksDoc = Nothing
    Private _lastGoodAt As DateTime = DateTime.MinValue
    Private _staleKey As String = ""
    Private _reading As Boolean = False
    Private _readAgain As Boolean = False
    Private _disksReading As Boolean = False
    Private _disksTried As Boolean = False
    Private _disksRefreshPending As Boolean = False
    Private _postJobReads As Integer = 0
    Private _lastOutcome As String = ""
    Private _lastOutcomeWarns As Boolean = False
    Private _lastReport As String = ""
    Private _closeWhenIdle As Boolean = False
    ' FILEDO-1428, repair on sight: each disk is tried once until it is seen clean again, a refused
    ' administrator prompt ends it for this run, and nothing starts while a question is on screen.
    Private ReadOnly _sightTried As New HashSet(Of String)(StringComparer.Ordinal)
    Private ReadOnly _sightResult As New Dictionary(Of String, String)(StringComparer.Ordinal)
    Private _sightRefused As Boolean = False
    Private _asking As Integer = 0
    Private _welcomeOffered As Boolean = False
    Private Shared _closeNoticeSaid As Boolean = False

    Private _pollTimer As DispatcherTimer
    Private _settleTimer As DispatcherTimer
    Private _watcher As FileSystemWatcher
    Private _session As IPageSession
    Private _disposed As Boolean = False

    Public Shared SuppressReadsForTest As Boolean = False
    Public Shared SuppressWelcomeForTest As Boolean = False
    Public Shared SyntheticSnapshotForTest As DiskSnapshot = Nothing
    Public Shared SyntheticDisksForTest As VdDisksDoc = Nothing

    Public Sub New(host As FileDoKitHost,
                   Optional onJobRequested As Action(Of String, String, String) = Nothing,
                   Optional onShellRequested As Action = Nothing)
        _host = host
        _onJobRequested = onJobRequested
        _onShellRequested = onShellRequested
        If SyntheticSnapshotForTest IsNot Nothing Then
            _snapshot = SyntheticSnapshotForTest
            _disksDoc = SyntheticDisksForTest
            If _disksDoc IsNot Nothing Then
                PartitionCommands.Join(_disksDoc, _snapshot.Disks, Localization.GetDict(ShellSettings.Language()))
            End If
            _lastGoodAt = DateTime.Now
        End If
    End Sub

    Public Sub SetCallbacks(onJobRequested As Action(Of String, String, String),
                            onShellRequested As Action)
        _onJobRequested = onJobRequested
        _onShellRequested = onShellRequested
    End Sub

    Public ReadOnly Property Host As FileDoKitHost
        Get
            Return _host
        End Get
    End Property

    Public ReadOnly Property Snapshot As DiskSnapshot
        Get
            Return _snapshot
        End Get
    End Property

    Public ReadOnly Property StaleKey As String
        Get
            Return _staleKey
        End Get
    End Property

    Public ReadOnly Property IsBusy As Boolean
        Get
            Return _running.Count > 0 OrElse _queue.Count > 0
        End Get
    End Property

    Public ReadOnly Property MountedCount As Integer
        Get
            If _snapshot Is Nothing Then Return 0
            Return _snapshot.Disks.Where(Function(r) r.IsMounted AndAlso Not r.IsImage).Count()
        End Get
    End Property

    Public ReadOnly Property HasDisks As Boolean
        Get
            Return _snapshot IsNot Nothing AndAlso _snapshot.Disks IsNot Nothing AndAlso _snapshot.Disks.Count > 0
        End Get
    End Property

    Public ReadOnly Property ClosePending As Boolean
        Get
            Return _closeWhenIdle
        End Get
    End Property

    Public Sub CancelPendingClose()
        _closeWhenIdle = False
    End Sub

    Friend Function Runs() As List(Of RunInfo)
        Dim list As New List(Of RunInfo)()
        For Each op In _running
            list.Add(RunInfoOf(op, RunSnapshot.StateRunning))
        Next
        For Each op In _queue
            list.Add(RunInfoOf(op, RunSnapshot.StateQueued))
        Next
        Return list
    End Function

    Private Shared Function RunInfoOf(op As DiskOp, state As String) As RunInfo
        Dim started = String.Equals(state, RunSnapshot.StateRunning, StringComparison.Ordinal) AndAlso op.Run IsNot Nothing
        Return New RunInfo With {
            .Place = RunSnapshot.WhereManager,
            .Verb = RunSnapshot.SafeToken(DiskStates.VerbOf(op.Action), "job"),
            .State = state,
            .StepName = If(started, RunSnapshot.SafeToken(op.Run.CurrentStep, ""), ""),
            .Percent = If(started, op.Run.CurrentPercent, -1)
        }
    End Function

    Private Function AskStoppable() As Integer
        Dim asked = 0
        For Each op In _running
            If op.Action = DiskAction.Verify AndAlso op.Run IsNot Nothing Then
                op.Stopped = True
                op.Run.RequestStop()
                asked += 1
            End If
        Next
        Return asked
    End Function

    Public Function StopForCommand(ByRef cleared As Integer) As Integer
        Dim asked = AskStoppable()
        cleared = _queue.Count
        If cleared > 0 Then ClearQueue()
        Return asked
    End Function

    Public Shared Function UnmountAllTargets(snap As DiskSnapshot, busyVerbs As IDictionary(Of String, String), ctx As DiskContext) As List(Of DiskRecord)
        Dim out As New List(Of DiskRecord)()
        If snap Is Nothing Then Return out
        For Each r In snap.Disks
            If r.IsImage OrElse Not r.IsMounted Then Continue For
            Dim verb As String = Nothing
            If busyVerbs IsNot Nothing Then busyVerbs.TryGetValue(r.Key, verb)
            If DiskStates.WhyNot(DiskAction.Unmount, r, DiskStates.StateOf(r, verb), ctx) = "" Then out.Add(r)
        Next
        Return out
    End Function

    Public Sub UnmountAllFromTray(ownerHandle As IntPtr)
        If Context().Packaged OrElse _snapshot Is Nothing Then Return
        Dim mounted = UnmountAllTargets(_snapshot, _busy, Context())
        For Each grp In mounted.GroupBy(Function(r) UnmountActionFor(New List(Of DiskRecord) From {r}))
            DoQuick(grp.Key, grp.ToList(), ownerHandle)
        Next
    End Sub

    Public Sub StopAllOnSessionEnd()
        ClearQueue()
        _closeWhenIdle = True
        For Each op In _running
            op.Stopped = True
            op.Run?.RequestStop()
        Next
    End Sub

    Friend Function JobsForTest() As Dictionary(Of String, Object)
        Dim verifyOp As New DiskOp With {.Action = DiskAction.Verify, .Record = New DiskRecord With {.Name = "jobs-verify", .Path = "D:\jobs-verify.fdd"}, .Run = New CliRunner()}
        Dim mountOp As New DiskOp With {.Action = DiskAction.Mount, .Record = New DiskRecord With {.Name = "jobs-mount", .Path = "D:\jobs-mount.fdd"}, .Run = New CliRunner()}
        Dim unmountOp As New DiskOp With {.Action = DiskAction.Unmount, .Record = New DiskRecord With {.Name = "jobs-unmount", .Path = "D:\jobs-unmount.fdd"}}
        Dim saveOp As New DiskOp With {.Action = DiskAction.SaveNow, .Record = New DiskRecord With {.Name = "jobs-save", .Path = "D:\jobs-save.fdd"}}
        _running.AddRange({verifyOp, mountOp})
        _queue.AddRange({unmountOp, saveOp})
        For Each op In _running
            _busy(op.Record.Key) = DiskStates.VerbOf(op.Action)
        Next
        For Each op In _queue
            _busy(op.Record.Key) = "queued"
        Next
        Try
            Dim listed = Runs()
            Dim cleared = 0
            Dim asked = StopForCommand(cleared)
            Return New Dictionary(Of String, Object) From {
                {"listed", listed},
                {"asked", asked},
                {"verifyStopped", verifyOp.Stopped},
                {"mountStopped", mountOp.Stopped},
                {"cleared", cleared},
                {"queueLeft", _queue.Count},
                {"runningLeft", _running.Count}
            }
        Finally
            For Each op In _running
                _busy.Remove(op.Record.Key)
                op.Run?.Dispose()
            Next
            For Each op In _queue
                _busy.Remove(op.Record.Key)
            Next
            _running.Clear()
            _queue.Clear()
        End Try
    End Function

    Public ReadOnly Property HasPendingRefresh As Boolean
        Get
            Return _session IsNot Nothing
        End Get
    End Property

    Public Sub AttachSession(session As IPageSession)
        _session = session
        EnsureTimersAndWatcher()
        If Not SuppressReadsForTest AndAlso _snapshot Is Nothing AndAlso Not _reading Then
            RequestRead()
        End If
    End Sub

    Public Sub RequestShellWindow()
        _onShellRequested?.Invoke()
    End Sub

    Public Function Context() As DiskContext
        If _snapshot Is Nothing Then
            Return New DiskContext With {.Packaged = PackagingInfo.IsPackaged()}
        End If
        Return New DiskContext With {
            .Packaged = _snapshot.Packaged OrElse PackagingInfo.IsPackaged(),
            .TransportReady = _snapshot.TransportReady,
            .TransportReason = _snapshot.TransportReason,
            .FMSAvailability = If(_staleKey = "", _snapshot.FMSAvailability, "unknown")
        }
    End Function

    Public Function BusyVerb(r As DiskRecord) As String
        Dim v As String = Nothing
        If r IsNot Nothing AndAlso _busy.TryGetValue(r.Key, v) Then Return v
        Return ""
    End Function

    Public Function RowState(r As DiskRecord) As DiskRowState
        Return DiskStates.StateOf(r, BusyVerb(r))
    End Function

    Public Function RowStateText(r As DiskRecord) As String
        Dim state = RowState(r)
        Dim key As String = Nothing
        If (state = DiskRowState.NotMounted OrElse state = DiskRowState.Unclean) AndAlso _sightResult.TryGetValue(r.Key, key) Then
            Return Localization.T(key)
        End If
        Return DiskStates.StateText(r, state, BusyVerb(r), Dict())
    End Function

    Public Function DisplayName(r As DiskRecord) As String
        If r.IsImage Then Return Localization.T("vd_mgr_name_image")
        Return r.BaseName
    End Function

    Public Function CarrierText(r As DiskRecord) As String
        If r.IsImage Then Return ""
        Return Localization.T(If(r.IsPartition, "vd_part_carrier_partition", "vd_part_carrier_file"))
    End Function

    Public Function EmptyStateMessage() As String
        If _snapshot Is Nothing Then
            Return If(_staleKey = "", Localization.T("vd_mgr_reading"),
                      Localization.Format(Localization.T("vd_mgr_never_read_fmt"), Localization.T(_staleKey)))
        End If
        If _snapshot.Disks.Count = 0 Then Return Localization.T("vd_mgr_empty")
        Return Localization.T("vd_mgr_filter_empty")
    End Function

    Public Function FilterTextOf(r As DiskRecord) As String
        Return String.Join(" ", {DisplayName(r), r.Path, r.Letter, RowStateText(r), r.Profile, r.PartitionPlace, CarrierText(r)})
    End Function

    Public Function WhyText(a As DiskAction, rows As IList(Of DiskRecord)) As String
        Dim list = If(rows, Array.Empty(Of DiskRecord)())
        Dim states = list.Select(Function(r) RowState(r)).ToList()
        Dim key = DiskStates.WhyNotAll(a, list, states, Context())
        Return If(key = "", "", Localization.T(key))
    End Function

    Public Shared Function UnmountActionFor(rows As IList(Of DiskRecord)) As DiskAction
        If rows IsNot Nothing AndAlso rows.Count > 0 AndAlso rows.All(Function(r) r.IsImage) Then
            Return DiskAction.UnmountImage
        End If
        Return DiskAction.Unmount
    End Function

    Public Function HasRepairableDisk() As Boolean
        If _snapshot Is Nothing Then Return False
        Return _snapshot.Disks.Any(Function(r) WhyText(DiskAction.RepairVolume, {r}) = "")
    End Function

    Public Function Offered(a As DiskAction, rows As IList(Of DiskRecord)) As Boolean
        If rows Is Nothing OrElse rows.Count = 0 Then Return False
        Dim allImages = rows.All(Function(r) r.IsImage)
        Dim anyImage = rows.Any(Function(r) r.IsImage)
        Select Case a
            Case DiskAction.ShareDisk : Return rows.Count = 1 AndAlso Not rows(0).IsShared AndAlso Not rows(0).IsImage
            Case DiskAction.OpenShared, DiskAction.CloseShared, DiskAction.UnshareDisk : Return rows.Count = 1 AndAlso rows(0).IsShared
            Case DiskAction.ShareAutoOn : Return rows.Count = 1 AndAlso rows(0).IsShared AndAlso Not rows(0).Autostart
            Case DiskAction.ShareAutoOff : Return rows.Count = 1 AndAlso rows(0).IsShared AndAlso rows(0).Autostart
            Case DiskAction.ShowInFolder : Return Not rows.Any(Function(r) r.IsPartition)
            Case DiskAction.ImageToFile : Return rows.Count = 1 AndAlso rows(0).IsPartition
            Case DiskAction.UnmountImage, DiskAction.OpenDrive, DiskAction.CopyPath : Return a <> DiskAction.UnmountImage OrElse allImages
            Case DiskAction.AutoOn : Return rows.Count = 1 AndAlso rows(0).Registered AndAlso Not rows(0).AutoMount
            Case DiskAction.AutoOff : Return rows.Count = 1 AndAlso rows(0).Registered AndAlso rows(0).AutoMount
            Case DiskAction.Autostart : Return rows.Count = 1 AndAlso rows(0).Registered AndAlso Not rows(0).IsImage
            Case DiskAction.AddToList : Return rows.Count = 1 AndAlso Not rows(0).Registered AndAlso Not rows(0).IsImage
            Case DiskAction.Forget : Return rows.All(Function(r) r.Registered)
            Case DiskAction.RepairVolume : Return rows.Count = 1 AndAlso Not anyImage AndAlso DiskStates.NeedsRepair(rows(0), RowState(rows(0)))
        End Select
        Return Not anyImage
    End Function

    Public Function DetailSentences(r As DiskRecord) As List(Of String)
        Dim d = Dict()
        Dim out As New List(Of String)()
        If r.IsImage Then
            out.Add(Localization.T("vd_mgr_detail_image"))
            If r.IsMounted Then
                out.Add(Localization.Format(Localization.T("vd_mgr_detail_mounted_fmt"), r.Letter, WhenText(r.MountedAt)))
            End If
            Return out
        End If
        If Not r.Registered Then out.Add(Localization.T("vd_mgr_detail_unregistered"))
        If r.IsPartition Then
            If r.PartitionDetail <> "" Then out.Add(r.PartitionDetail)
            If r.Locator <> "" Then out.Add(Localization.Format(Localization.T("vd_part_detail_locator_fmt"), r.Locator))
            out.Add(Localization.Multiline(Localization.T("vd_part_detail_consent")))
            out.Add(Localization.Multiline(Localization.T("vd_part_detail_refusals")))
        End If
        Select Case r.FileState
            Case "missing" : out.Add(Localization.T(If(r.IsPartition, "vd_part_detail_missing", "vd_mgr_detail_missing")))
            Case "different" : out.Add(Localization.T(If(r.IsPartition, "vd_part_detail_different", "vd_mgr_detail_different")))
            Case "unreadable"
                out.Add(Localization.Format(Localization.T("vd_mgr_detail_unreadable_fmt"), r.FileError))
                out.Add(Localization.T("vd_mgr_detail_unreadable_next"))
        End Select
        out.AddRange(DiskStates.RecoveryDetailSentences(r, d, AddressOf WhenText))
        Select Case r.Protection
            Case DiskProtection.Obfuscated : out.Add(Localization.T("vd_facts_obfuscated"))
            Case DiskProtection.Encrypted
                out.Add(Localization.T("vd_facts_encrypted"))
                If r.IsMounted Then out.Add(Localization.T("vd_mgr_detail_open_while_mounted"))
        End Select
        If r.IsMounted Then
            out.Add(Localization.Format(Localization.T(If(r.ReadOnly, "vd_mgr_detail_mounted_ro_fmt", "vd_mgr_detail_mounted_fmt")),
                                        r.Letter, WhenText(r.MountedAt)))
            out.Add(If(r.ServerAlive, Localization.T("vd_mgr_detail_server_alive"),
                       Localization.Format(Localization.T("vd_mgr_detail_server_gone_fmt"), r.Letter)))
            If r.HasRam AndAlso r.ServerAlive Then
                out.Add(Localization.Format(Localization.T("vd_mgr_detail_ram_fmt"),
                                            DiskStates.SizeText(r.RamDirty), WhenText(r.RamLastGoodSave)))
                If r.RamSaving Then out.Add(Localization.T("vd_mgr_detail_ram_saving"))
                If r.RamSaveError <> "" Then
                    out.Add(Localization.Format(Localization.T("vd_mgr_detail_save_failing_fmt"), r.RamSaveError))
                End If
            End If
        ElseIf r.FileState = "ok" Then
            If r.Clean.HasValue Then out.Add(Localization.T(If(r.Clean.Value, "vd_mgr_detail_clean_yes", "vd_mgr_detail_clean_no")))
            out.Add(Localization.Format(Localization.T("vd_mgr_detail_last_save_fmt"), WhenText(r.LastGoodSave)))
        End If
        If r.Registered Then out.Add(Localization.T(If(r.AutoMount, "vd_mgr_detail_auto_on", "vd_mgr_detail_auto_off")))
        out.AddRange(DiskStates.SharedSentences(r, d))
        If r.IsShared AndAlso _snapshot IsNot Nothing AndAlso _snapshot.FMSAvailability = "ready" AndAlso
           (_snapshot.FMSMode = "session" OrElse _snapshot.FMSMode = "service") Then
            out.Add(Localization.T("vd_share_host_" & _snapshot.FMSMode))
        End If
        Return out
    End Function

    Public Function InfoText(r As DiskRecord) As String
        Dim info As String = Nothing
        If r IsNot Nothing AndAlso _infoByKey.TryGetValue(r.Key, info) AndAlso info <> "" Then Return info
        Return ""
    End Function

    Public Function InfoRows(r As DiskRecord) As List(Of DiskInfoRow)
        Return ParseInfoRows(InfoText(r), Dict())
    End Function

    Public Shared Function ParseInfoRows(rawInfo As String, dict As Dictionary(Of String, String)) As List(Of DiskInfoRow)
        Dim rows As New List(Of DiskInfoRow)()
        If String.IsNullOrWhiteSpace(rawInfo) Then Return rows
        Dim activeDict = If(dict, Localization.GetDict(ShellSettings.Language()))
        Dim extraIdx = 0
        For Each raw In rawInfo.Split(New String() {vbCrLf, vbLf}, StringSplitOptions.RemoveEmptyEntries)
            Dim line = raw.Trim()
            If line = "" Then Continue For
            Dim colon = line.IndexOf(":"c)
            If colon <= 0 Then
                extraIdx += 1
                rows.Add(New DiskInfoRow("disk-info-extra-" & extraIdx.ToString(CultureInfo.InvariantCulture), "", line))
                Continue For
            End If
            Dim key = line.Substring(0, colon).Trim()
            Dim val = line.Substring(colon + 1).Trim()
            Select Case key.ToLowerInvariant()
                Case "container"
                    rows.Add(New DiskInfoRow("disk-info-container", TDict(activeDict, "vd_info_lbl_container"), val))
                Case "format"
                    rows.Add(New DiskInfoRow("disk-info-format", TDict(activeDict, "vd_info_lbl_format"), val))
                Case "profile"
                    rows.Add(New DiskInfoRow("disk-info-profile", TDict(activeDict, "vd_col_profile"),
                                             DiskStates.ProfileText(New DiskRecord With {.Profile = val})))
                Case "protection"
                    Dim lower = val.ToLowerInvariant()
                    Dim protText = val
                    If lower.StartsWith("obfuscated", StringComparison.Ordinal) Then
                        protText = TDict(activeDict, "vd_info_prot_obfuscated")
                    ElseIf lower.StartsWith("encrypted", StringComparison.Ordinal) Then
                        protText = TDict(activeDict, "vd_info_prot_encrypted")
                    End If
                    rows.Add(New DiskInfoRow("disk-info-protection", TDict(activeDict, "vd_mgr_col_protection"), protText))
                Case "volume size"
                    rows.Add(New DiskInfoRow("disk-info-volume-size", TDict(activeDict, "vd_info_lbl_volume_size"), val))
                Case "file size"
                    Dim m = Text.RegularExpressions.Regex.Match(val, "^(\d+)\s+bytes,\s+(\d+)\s+of\s+(\d+)\s+clusters\s+allocated$",
                                                                Text.RegularExpressions.RegexOptions.IgnoreCase)
                    Dim formatted = val
                    Dim nBytes As Long
                    If m.Success AndAlso Long.TryParse(m.Groups(1).Value, NumberStyles.Integer, CultureInfo.InvariantCulture, nBytes) Then
                        formatted = Localization.Format(TDict(activeDict, "vd_info_file_size_fmt"),
                                                        ResultSummaryFormatter.FormatBytes(nBytes),
                                                        m.Groups(2).Value, m.Groups(3).Value)
                    End If
                    rows.Add(New DiskInfoRow("disk-info-file-size", TDict(activeDict, "vd_info_lbl_file_size"), formatted))
                Case "closed clean"
                    Dim cleanText = val
                    If String.Equals(val, "yes", StringComparison.OrdinalIgnoreCase) Then
                        cleanText = TDict(activeDict, "vd_info_clean_yes")
                    ElseIf val.StartsWith("NO", StringComparison.OrdinalIgnoreCase) Then
                        cleanText = TDict(activeDict, "vd_info_clean_no")
                    End If
                    rows.Add(New DiskInfoRow("disk-info-closed-clean", TDict(activeDict, "vd_info_lbl_closed_clean"), cleanText))
                Case "save"
                    Dim ms = Text.RegularExpressions.Regex.Match(val, "^a save was interrupted - it began (.+?); the last complete save was (.+?)\.",
                                                                 Text.RegularExpressions.RegexOptions.IgnoreCase)
                    Dim saveText = If(ms.Success,
                                      Localization.Format(TDict(activeDict, "vd_info_save_interrupted_fmt"),
                                                          FormatInfoTime(ms.Groups(1).Value, activeDict),
                                                          FormatInfoTime(ms.Groups(2).Value, activeDict)),
                                      val)
                    rows.Add(New DiskInfoRow("disk-info-save", TDict(activeDict, "vd_info_lbl_save"), saveText))
                Case "last good save"
                    rows.Add(New DiskInfoRow("disk-info-last-save", TDict(activeDict, "vd_info_lbl_last_save"), FormatInfoTime(val, activeDict)))
                Case "created"
                    Dim mc = Text.RegularExpressions.Regex.Match(val, "^(.+?),\s+mounted\s+(\d+)\s+times?$",
                                                                 Text.RegularExpressions.RegexOptions.IgnoreCase)
                    If mc.Success Then
                        rows.Add(New DiskInfoRow("disk-info-created", TDict(activeDict, "vd_info_lbl_created"),
                                                 FormatInfoTime(mc.Groups(1).Value, activeDict)))
                        rows.Add(New DiskInfoRow("disk-info-mounts", TDict(activeDict, "vd_info_lbl_mounts"), mc.Groups(2).Value))
                    Else
                        rows.Add(New DiskInfoRow("disk-info-created", TDict(activeDict, "vd_info_lbl_created"), FormatInfoTime(val, activeDict)))
                    End If
                Case "container id"
                    rows.Add(New DiskInfoRow("disk-info-id", TDict(activeDict, "vd_info_lbl_id"), val, monospace:=True))
                Case "mounted now"
                    rows.Add(New DiskInfoRow("disk-info-mounted-now", TDict(activeDict, "vd_info_lbl_mounted_now"), val))
                Case Else
                    extraIdx += 1
                    rows.Add(New DiskInfoRow("disk-info-extra-" & extraIdx.ToString(CultureInfo.InvariantCulture), key, val))
            End Select
        Next
        Return rows
    End Function

    Private Shared Function TDict(dict As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(key, v) AndAlso Not String.IsNullOrEmpty(v) Then Return v
        Return Localization.T(key)
    End Function

    Private Shared Function FormatInfoTime(raw As String, dict As Dictionary(Of String, String)) As String
        Dim t = If(raw, "").Trim()
        If String.Equals(t, "never", StringComparison.OrdinalIgnoreCase) Then
            Return TDict(dict, "vd_mgr_detail_never")
        End If
        Return t
    End Function

    Public Function VerifyOutcome(r As DiskRecord) As String
        Dim outcome As String = ""
        If r IsNot Nothing Then _verifyByKey.TryGetValue(r.Key, outcome)
        Return outcome
    End Function

    Public Function VerifyGuidanceLines(r As DiskRecord) As List(Of String)
        Return DiskStates.VerifyGuidance(r, RowState(r), VerifyOutcome(r), Dict())
    End Function

    Public Function GroupedWhySentences(sel As IList(Of DiskRecord)) As List(Of String)
        Dim lines As New List(Of String)()
        If sel Is Nothing OrElse sel.Count = 0 Then Return lines
        Dim byReason As New Dictionary(Of String, List(Of String))(StringComparer.Ordinal)
        Dim order As New List(Of String)()
        For Each a In New DiskAction() {DiskAction.Mount, UnmountActionFor(sel), DiskAction.OpenDrive, DiskAction.SaveNow}
            Dim why = WhyText(a, sel)
            If why = "" Then Continue For
            If Not byReason.ContainsKey(why) Then
                byReason(why) = New List(Of String)()
                order.Add(why)
            End If
            byReason(why).Add(Localization.T(DiskStates.LabelKey(a, Nothing)))
        Next
        For Each why In order
            lines.Add(Localization.Format(Localization.T("vd_mgr_detail_why_fmt"), String.Join(", ", byReason(why).ToArray()), why))
        Next
        Return lines
    End Function

    Public Function BuildStatusLine() As StatusLine
        Dim parts As New List(Of String)()
        If _snapshot Is Nothing Then
            parts.Add(If(_staleKey = "", Localization.T("vd_mgr_reading"),
                         Localization.Format(Localization.T("vd_mgr_never_read_fmt"), Localization.T(_staleKey))))
        Else
            Dim transport As String
            If _snapshot.Packaged Then
                transport = Localization.T("vd_mgr_transport_packaged")
            ElseIf DiskStates.TransportWhy(Context()) <> "" Then
                transport = Localization.T("vd_mgr_transport_not_ready")
            Else
                transport = Localization.T("vd_mgr_transport_ready")
            End If
            Dim summary = Localization.Format(Localization.T("vd_mgr_status_fmt"), _snapshot.MountedCount, transport, AgoText())
            If _snapshot.Guard IsNot Nothing AndAlso _snapshot.Guard.Installed Then
                summary &= "  " & Localization.T(If(_snapshot.Guard.Running, "vd_mgr_strip_guard_running", "vd_mgr_strip_guard_stale"))
            End If
            If _staleKey <> "" Then
                summary = Localization.Format(Localization.T("vd_mgr_stale_fmt"), _lastGoodAt.ToString("t", CultureInfo.CurrentCulture),
                                              Localization.T(_staleKey)) & " | " & summary
            End If
            parts.Add(summary)
        End If

        Dim current = _running.FirstOrDefault()
        Dim statusTone As Tone = Tone.Neutral
        If current IsNot Nothing Then
            Dim runText = Localization.Format(Localization.T("vd_mgr_running_fmt"),
                                              Localization.T(DiskStates.BusyKey(DiskStates.VerbOf(current.Action))),
                                              OpName(current))
            If _queue.Count > 0 Then
                runText &= "  " & Localization.Format(Localization.T("vd_mgr_queue_fmt"), _queue.Count)
            End If
            parts.Add(runText)
            statusTone = Tone.Info
        ElseIf _lastOutcome <> "" Then
            parts.Add(_lastOutcome)
            statusTone = If(_lastOutcomeWarns, Tone.Warning, Tone.Ok)
        End If

        Dim status As New StatusLine With {.Text = String.Join("  -  ", parts), .Tone = statusTone}
        If current Is Nothing AndAlso _lastOutcomeWarns AndAlso _lastReport <> "" Then
            status.Command = New KitCommand("open-last-report", Localization.T("vd_mgr_report_link"),
                                            Function(c)
                                                OpenLastReport()
                                                Return Task.CompletedTask
                                            End Function)
        End If
        Return status
    End Function

    Public Function BuildHelpContextMenu(session As IPageSession) As ContextMenu
        Dim owner = If(session Is Nothing, IntPtr.Zero, session.OwnerHandle)
        Dim cmds As New List(Of KitCommand) From {
            New KitCommand("help-dialog", Localization.T("vd_help_menu_help"),
                           Function(c)
                               DiskPageDialogs.ShowHelpDialog(owner, Dict(), Context().Packaged)
                               Return Task.CompletedTask
                           End Function) With {.Glyph = DiskGlyphs.Help},
            New KitCommand("welcome-dialog", Localization.T("vd_help_menu_first"),
                           Function(c)
                               ShowWelcome(owner)
                               Return Task.CompletedTask
                           End Function) With {.Glyph = DiskGlyphs.Tour}
        }
        For Each kv In DiskHelpLinks.All
            Dim url = kv.Value
            cmds.Add(New KitCommand("link-" & kv.Key, Localization.T(kv.Key),
                                    Function(c)
                                        Links.Open(owner, url)
                                        Return Task.CompletedTask
                                    End Function) With {
                .Glyph = DiskGlyphs.OpenExternal,
                .StartsGroup = (kv.Key = "vd_help_menu_guide")
            })
        Next
        Return KitMenus.Create(cmds, Function() New CommandContext(Array.Empty(Of String)(), Array.Empty(Of Object)(), session), Nothing)
    End Function

    Public Function ConfirmClose() As Boolean
        Dim owner = If(_session Is Nothing, IntPtr.Zero, _session.OwnerHandle)
        If IsBusy Then
            If AppHost.Current IsNot Nothing AndAlso AppHost.Current.IsEndingSession Then
                StopAllOnSessionEnd()
                Return True
            End If
            If _closeWhenIdle Then Return False
            Dim names = String.Join(", ", _running.Concat(_queue).Select(Function(o) Localization.T(DiskStates.LabelKey(o.Action, o.Record)) & " - " & OpName(o)).Distinct())
            Dim bg = _running.Concat(_queue).All(Function(o) Not DiskStates.Elevates(o.Action) AndAlso DiskStates.KindOf(o.Action) <> DiskActionKind.Destructive)
            Dim pick = WpfShellDialogs.Ask(owner, DestructiveDialogs.CloseDiskManagerBusy(Dict(), names, bg))
            If pick = 1 Then
                ClearQueue()
                _closeWhenIdle = True
                For Each op In _running
                    op.Stopped = True
                    op.Run?.RequestStop()
                Next
            ElseIf pick = 2 Then
                ClearQueue()
                _closeWhenIdle = True
                Return True
            End If
            Return False
        End If
        Dim suppressNotice = SuppressWelcomeForTest OrElse (AppHost.Current IsNot Nothing AndAlso (AppHost.Current.IsEndingSession OrElse AppHost.Current.IsCommandExiting))
        Dim mounted = If(_snapshot Is Nothing, 0, _snapshot.MountedCount)
        If Not suppressNotice AndAlso mounted > 0 AndAlso Not _closeNoticeSaid AndAlso Not ShellSettings.DiskManagerCloseNotice() Then
            _closeNoticeSaid = True
            ShellSettings.SetDiskManagerCloseNotice(True)
            WpfShellDialogs.Notice(owner, Localization.T("vd_mgr_title"), Localization.T("vd_mgr_close_mounted"))
        End If
        Return True
    End Function

    Public Async Function LoadRowsAsync() As Task(Of IReadOnlyList(Of DiskRecord))
        If SyntheticSnapshotForTest IsNot Nothing Then
            _snapshot = SyntheticSnapshotForTest
            _disksDoc = SyntheticDisksForTest
            If _disksDoc IsNot Nothing Then PartitionCommands.Join(_disksDoc, _snapshot.Disks, Dict())
            RaiseEvent SnapshotApplied(HasDisks)
            Return _snapshot.Disks.OrderBy(Function(r) r, Comparer(Of DiskRecord).Create(AddressOf DiskStates.DefaultOrder)).ToList()
        End If
        If SuppressReadsForTest Then
            Return If(_snapshot Is Nothing, DirectCast(Array.Empty(Of DiskRecord)(), IReadOnlyList(Of DiskRecord)), _snapshot.Disks)
        End If
        Dim res = Await Task.Run(Function()
                                     Dim prob = ""
                                     Dim snap = DiskStateProbe.Read(prob)
                                     Return Tuple.Create(snap, prob)
                                 End Function)
        ' The kit runs this loader on a worker thread. ApplyRead changes state the window reads and raises events
        ' the window listens to, so it runs on the window thread.
        Dim ui = Application.Current?.Dispatcher
        If ui Is Nothing OrElse ui.CheckAccess() Then
            ApplyRead(res.Item1, res.Item2)
        Else
            Await ui.InvokeAsync(Sub() ApplyRead(res.Item1, res.Item2))
        End If
        If _snapshot Is Nothing Then Return Array.Empty(Of DiskRecord)()
        Return _snapshot.Disks.OrderBy(Function(r) r, Comparer(Of DiskRecord).Create(AddressOf DiskStates.DefaultOrder)).ToList()
    End Function

    Public Async Sub RequestRead()
        If _disposed OrElse SuppressReadsForTest OrElse SyntheticSnapshotForTest IsNot Nothing Then Return
        If _reading Then
            _readAgain = True
            Return
        End If
        _reading = True
        Try
            Do
                _readAgain = False
                Dim res = Await Task.Run(Function()
                                             Dim prob = ""
                                             Dim snap = DiskStateProbe.Read(prob)
                                             Return Tuple.Create(snap, prob)
                                         End Function)
                If _disposed Then Return
                ApplyRead(res.Item1, res.Item2)
                If _session IsNot Nothing Then Await _session.RefreshAsync()
            Loop While _readAgain AndAlso Not _disposed
        Catch ex As Exception
            ShellLog.Write("refresh the disk list", ex)
        Finally
            _reading = False
        End Try
    End Sub

    Public Sub Perform(a As DiskAction, selectedRows As IList(Of DiskRecord), ownerHandle As IntPtr)
        Dim sel = If(selectedRows, New List(Of DiskRecord)()).ToList()
        If WhyText(a, sel) <> "" Then Return
        If DiskStates.IsSharing(a) Then
            PrepareSharing(a, sel(0), ownerHandle)
            Return
        End If
        Select Case a
            Case DiskAction.NewDisk
                ChooseNewDisk(ownerHandle)
                Return
            Case DiskAction.Adopt
                OpenAdopt(ownerHandle)
                Return
            Case DiskAction.Destroy
                If sel.Count = 1 AndAlso sel(0).IsPartition Then
                    DestroyPartition(sel(0), ownerHandle)
                    Return
                End If
        End Select
        Select Case DiskStates.KindOf(a)
            Case DiskActionKind.Local
                DoLocal(a, sel, ownerHandle)
            Case DiskActionKind.Delegated, DiskActionKind.Destructive
                _onJobRequested?.Invoke(DiskStates.JobKeyOf(a), If(sel.Count > 0 AndAlso a <> DiskAction.NewDisk, sel(0).Path, ""), "")
            Case Else
                If a = DiskAction.MountImage Then
                    BrowseAndMountImage(ownerHandle)
                Else
                    DoQuick(a, sel, ownerHandle)
                End If
        End Select
    End Sub

    Private _startResultKey As String = ""

    ' An operation on one container file asked for at start (FILEDO-1395, FILEDO-1396). The file need not be in
    ' the disk list, so the row is made from its header. Information and verification show their result in a
    ' message box; the other operations open their job page, which asks for credentials and confirmation.
    Public Sub RunStartAction(a As DiskAction, facts As ContainerFacts, ownerHandle As IntPtr)
        Dim r As New DiskRecord With {
            .Path = facts.Path, .Letter = facts.MountedLetter, .ServerAlive = facts.IsMounted,
            .Protection = facts.Protection, .Profile = facts.Profile, .Clean = facts.Clean,
            .FileState = If(facts.Read, "ok", "unreadable")
        }
        Dim why = WhyText(a, {r})
        If why <> "" Then
            WpfShellDialogs.Notice(ownerHandle, Localization.T(DiskStates.LabelKey(a, r)), r.Path & Environment.NewLine & why)
            Return
        End If
        _startResultKey = If(a = DiskAction.Info OrElse a = DiskAction.Verify, r.Key, "")
        Perform(a, {r}, ownerHandle)
    End Sub

    Private Sub ShowStartResult(op As DiskOp)
        If _startResultKey = "" OrElse op.Record.Key <> _startResultKey Then Return
        _startResultKey = ""
        If _disposed Then Return
        Dim text = _lastOutcome
        If op.Action = DiskAction.Info AndAlso Not _lastOutcomeWarns Then
            Dim lines = InfoRows(op.Record).Select(Function(x) If(x.Label = "", x.Value, x.Label & ": " & x.Value))
            text = String.Join(Environment.NewLine, lines.ToArray())
        End If
        Dim owner = If(_session Is Nothing, IntPtr.Zero, _session.OwnerHandle)
        WpfShellDialogs.Notice(owner, Localization.T(DiskStates.LabelKey(op.Action, op.Record)), text)
    End Sub

    Public Sub BrowseAndAdd(ownerHandle As IntPtr)
        Dim dlg As New OpenFileDialog() With {
            .Title = Localization.T("vd_mgr_btn_add"),
            .Filter = DiskCommands.FileFilter(Localization.T("vd_filter_fdd"), "*.fdd", Localization.T("vd_filter_all")),
            .Multiselect = True
        }
        If dlg.ShowDialog(WpfUiHelpers.OwnerWindowOf(ownerHandle)) <> True Then Return
        AddFiles(dlg.FileNames, ownerHandle)
    End Sub

    Public Sub AddFiles(paths As IEnumerable(Of String), ownerHandle As IntPtr)
        For Each p In paths
            If Not DiskCommands.IsFddPath(p) Then Continue For
            Dim known = If(_snapshot Is Nothing, Nothing,
                           _snapshot.Disks.FirstOrDefault(Function(d) d.Registered AndAlso String.Equals(d.Path, p, StringComparison.OrdinalIgnoreCase)))
            If known IsNot Nothing Then Continue For
            Dim baseName = IO.Path.GetFileNameWithoutExtension(p)
            Dim chosen = AskName(p, baseName, force:=False, ownerHandle:=ownerHandle)
            If chosen = "" Then Continue For
            Dim r As New DiskRecord With {.Path = p, .Name = chosen}
            Enqueue(New DiskOp With {
                .Action = DiskAction.AddToList,
                .Record = r,
                .Args = DiskCommands.Build("add", p, New DiskOptions With {.Remember = True, .Name = chosen})
            })
        Next
    End Sub

    Public Sub ShowSettings(ownerHandle As IntPtr)
        DiskSettingsWindowSpec.Show(_host, ownerHandle)
    End Sub

    Public Sub OpenHelpPage()
        _host.OpenHelp("disk-manager", "")
    End Sub

    Public Shared Function ShouldOfferWelcome(suppressForTest As Boolean, alreadyWelcomed As Boolean) As Boolean
        Return Not suppressForTest AndAlso Not alreadyWelcomed
    End Function

    Public Function OfferWelcomeIfFirstRun(ownerHandle As IntPtr) As Boolean
        If _disposed OrElse _welcomeOffered Then Return False
        If Not ShouldOfferWelcome(SuppressWelcomeForTest, ShellSettings.DiskManagerWelcomed()) Then Return False
        _welcomeOffered = True
        ShellSettings.SetDiskManagerWelcomed(True)
        ShowWelcome(ownerHandle)
        Return True
    End Function

    Public Sub ShowWelcome(ownerHandle As IntPtr)
        Dim answer = DiskPageDialogs.ShowWelcomeDialog(ownerHandle, Dict(), Context().Packaged)
        Select Case answer
            Case DiskPageDialogs.DiskWelcomeAnswer.CreateDisk : Perform(DiskAction.NewDisk, Array.Empty(Of DiskRecord)(), ownerHandle)
            Case DiskPageDialogs.DiskWelcomeAnswer.AddExisting : BrowseAndAdd(ownerHandle)
            Case DiskPageDialogs.DiskWelcomeAnswer.OpenGuide : Links.Open(ownerHandle, Links.GuideAddress(Links.DiskGuide))
        End Select
    End Sub

    Public Sub StopStoppable()
        For Each op In _running
            If op.Action = DiskAction.Verify AndAlso op.Run IsNot Nothing Then
                op.Stopped = True
                op.Run.RequestStop()
            End If
        Next
    End Sub

    Public Sub ClearQueue()
        For Each op In _queue
            _busy.Remove(op.Record.Key)
            op.Env?.Clear()
        Next
        _queue.Clear()
    End Sub

    Public Function HasStoppableRunning() As Boolean
        Return _running.Any(Function(o) o.Action = DiskAction.Verify)
    End Function

    Public Function HasQueued() As Boolean
        Return _queue.Count > 0
    End Function

    Private Sub DoLocal(a As DiskAction, sel As List(Of DiskRecord), ownerHandle As IntPtr)
        Select Case a
            Case DiskAction.Refresh
                RequestRead()
            Case DiskAction.Autostart
                OpenAutostart(ownerHandle)
            Case DiskAction.OpenDrive
                For Each r In sel
                    OpenFolder(r.Letter & "\", ownerHandle)
                Next
            Case DiskAction.CopyPath
                Try
                    Clipboard.SetText(String.Join(Environment.NewLine, sel.Select(Function(r) If(r.IsPartition, r.Locator, r.Path))))
                Catch ex As Exception
                    ShellLog.Write("copy path", ex)
                End Try
            Case DiskAction.ShowInFolder
                Dim r = sel(0)
                Try
                    Process.Start(New ProcessStartInfo("explorer.exe", "/select,""" & r.Path & """") With {.UseShellExecute = True})
                Catch ex As Exception
                    ShellLog.Write("show container in folder", ex)
                    If WpfShellDialogs.Problem(ownerHandle,
                                               Localization.Format(Localization.T("shell_folder_open_failed"), r.Path, Problems.Cause(ex)),
                                               Localization.T("shell_btn_copy_path"), offerLogs:=True, actionGlyph:="action.copy") Then
                        Try
                            Clipboard.SetText(r.Path)
                        Catch
                        End Try
                    End If
                End Try
        End Select
    End Sub

    Private Sub DoQuick(a As DiskAction, sel As List(Of DiskRecord), ownerHandle As IntPtr)
        _asking += 1
        Try
            DoQuickAsked(a, sel, ownerHandle)
        Finally
            _asking -= 1
        End Try
    End Sub

    Private Sub DoQuickAsked(a As DiskAction, sel As List(Of DiskRecord), ownerHandle As IntPtr)
        If sel.Count = 0 Then Return
        Dim d = Dict()
        If sel.Count > 1 AndAlso DiskStates.Elevates(a) Then
            If WpfShellDialogs.Ask(ownerHandle, "multi-consent", Localization.T("vd_mgr_confirm_multi_title"),
                                   Localization.Format(Localization.Multiline(Localization.T("vd_mgr_confirm_multi_fmt")), sel.Count),
                                   {Localization.T("vd_mgr_btn_continue"), Localization.T("shell_btn_cancel")},
                                   1, 0, -1, {"action.confirm", "action.cancel"}) <> 0 Then Return
        End If

        Dim o As New DiskOptions()
        Select Case a
            Case DiskAction.MountAs
                Dim res = DiskSmallDialogs.ShowMountAsDialog(ownerHandle, d, DisplayName(sel(0)))
                If Not res.Accepted Then Return
                o.Letter = res.Letter
                o.ReadOnly = res.MountReadOnly
            Case DiskAction.AutoOn
                If WpfShellDialogs.Ask(ownerHandle, "auto-on", Localization.T("vd_mgr_confirm_auto_title"),
                                       Localization.Format(Localization.Multiline(Localization.T("vd_mgr_confirm_auto_on_fmt")), DisplayName(sel(0))),
                                       {Localization.T("vd_mgr_btn_turn_on"), Localization.T("shell_btn_cancel")},
                                       1, 0, -1, {DiskGlyphs.AutoMount, "action.cancel"}) <> 0 Then Return
            Case DiskAction.AutoOff
                If WpfShellDialogs.Ask(ownerHandle, "auto-off", Localization.T("vd_mgr_confirm_auto_title"),
                                       Localization.Format(Localization.Multiline(Localization.T("vd_mgr_confirm_auto_off_fmt")), DisplayName(sel(0))),
                                       {Localization.T("vd_mgr_btn_turn_off"), Localization.T("shell_btn_cancel")},
                                       1, 0, -1, {DiskGlyphs.AutoMount, "action.cancel"}) <> 0 Then Return
            Case DiskAction.RepairVolume
                If WpfShellDialogs.Ask(ownerHandle, DestructiveDialogs.RepairVolume(d, DisplayName(sel(0)))) <> 0 Then Return
            Case DiskAction.Forget
                Dim names = String.Join(", ", sel.Select(Function(r) r.Name))
                If WpfShellDialogs.Ask(ownerHandle, DestructiveDialogs.ForgetDisks(d, names)) <> 0 Then Return
            Case DiskAction.AddToList
                Dim chosen = AskName(sel(0).Path, sel(0).BaseName, force:=True, ownerHandle:=ownerHandle)
                If chosen = "" Then Return
                o.Name = chosen
            Case DiskAction.ImageToFile
                Dim dest = AskImageFile(sel(0), ownerHandle)
                If dest = "" Then Return
                o.Dest = dest
        End Select

        For Each r In sel
            Dim st = RowState(r)
            Dim ro As New DiskOptions With {.Letter = o.Letter, .ReadOnly = o.ReadOnly, .Name = o.Name, .Dest = o.Dest}
            If a = DiskAction.Unmount AndAlso st = DiskRowState.Unsaved Then
                If WpfShellDialogs.Ask(ownerHandle, DestructiveDialogs.UnmountDirtyRam(d, DisplayName(r), DiskStates.SizeText(r.RamDirty))) <> 0 Then Continue For
            End If
            If (a = DiskAction.Mount OrElse a = DiskAction.MountReadOnly OrElse a = DiskAction.MountAs) AndAlso
               st = DiskRowState.Unclean AndAlso Not ro.ReadOnly AndAlso a <> DiskAction.MountReadOnly AndAlso
               Not VdAutoRepair.ChecksAtMount(r, VdAutoRepair.Load()) Then
                If WpfShellDialogs.Ask(ownerHandle, DestructiveDialogs.MountUnclean(d, DisplayName(r))) <> 0 Then Continue For
            End If
            Dim env As Dictionary(Of String, String) = Nothing
            If DiskStates.AsksPassword(a, r) Then
                Dim pw = ""
                If Not DiskSmallDialogs.ShowPasswordDialog(ownerHandle, d, DisplayName(r), pw) Then Continue For
                env = New Dictionary(Of String, String) From {{DiskCommands.CredentialEnvName, pw}}
                ro.HasCredential = True
            End If
            Dim args = DiskStates.QuickCommand(a, r, ro)
            If args Is Nothing Then Continue For
            Dim unmountFirst As List(Of String) = Nothing
            If a = DiskAction.RepairVolume AndAlso r.IsMounted AndAlso r.ReadOnly Then
                unmountFirst = DiskStates.QuickCommand(DiskAction.Unmount, r, New DiskOptions())
            End If
            Enqueue(New DiskOp With {.Action = a, .Record = r, .Args = args, .UnmountFirstArgs = unmountFirst, .Env = env})
        Next
    End Sub

    Private Async Sub PrepareSharing(a As DiskAction, selected As DiskRecord, ownerHandle As IntPtr)
        Dim d = Dict()
        Dim op As DiskOp = Nothing
        Dim env As Dictionary(Of String, String) = Nothing
        _busy(selected.Key) = "queued"
        Try
            Dim snap = Await Task.Run(Function()
                                          Dim p = ""
                                          Return Tuple.Create(DiskStateProbe.Read(p), p)
                                      End Function)
            ApplyRead(snap.Item1, snap.Item2)
            Dim s = snap.Item1
            If s Is Nothing OrElse s.FMSAvailability <> "ready" Then
                Dim reason = If(s Is Nothing, "unknown", s.FMSAvailability)
                Dim key = If({"not-capable", "untrusted", "communication"}.Contains(reason), "vd_share_avail_" & reason, "vd_share_avail_unknown")
                Dim ans = WpfShellDialogs.Ask(ownerHandle, "share-unavail", Localization.T("vd_share_register"),
                                              Localization.Multiline(Localization.T(key)),
                                              {Localization.T("vd_share_install"), Localization.T("vd_mgr_act_refresh"), Localization.T("shell_btn_cancel")},
                                              2, 0, -1, {"action.install", "action.refresh", "action.cancel"})
                If ans = 0 Then Links.Open(ownerHandle, Links.FMSInstall)
                If ans = 1 Then RequestRead()
                Return
            End If
            Dim r = s.Disks.FirstOrDefault(Function(x) x.Key = selected.Key)
            If Not DiskSharing.SameTarget(selected, r) Then
                WpfShellDialogs.Notice(ownerHandle, Localization.T("vd_share_register"), Localization.T("vd_share_changed"))
                Return
            End If
            Dim why = DiskStates.WhyNot(a, r, DiskStates.StateOf(r, ""), Context())
            If why <> "" Then
                WpfShellDialogs.Notice(ownerHandle, Localization.T(DiskStates.LabelKey(a, r)), Localization.T(why))
                Return
            End If

            Dim steps As List(Of DiskSharingStep)
            Dim needCred As Boolean
            If a = DiskAction.ShareDisk Then
                Dim res = DiskSmallDialogs.ShowShareDialog(ownerHandle, d, r)
                If Not res.Accepted Then Return
                steps = DiskSharing.Plan(r, res.Options, res.DisableLocalAuto, res.OpenNow)
                needCred = res.OpenNow AndAlso r.Protection = DiskProtection.Encrypted
                Dim confirmation = Localization.Format(Localization.Multiline(Localization.T("vd_share_confirm_fmt")),
                                                       res.Options.Name,
                                                       Localization.T(If(res.Options.ReadOnly, "vd_share_access_ro", "vd_share_access_rw")),
                                                       Localization.Format(Localization.Multiline(Localization.T("vd_share_consent_fmt")), r.BaseName, r.Path))
                If r.IsMounted Then confirmation &= Environment.NewLine & Localization.Format(Localization.T("vd_share_transfer_fmt"), r.Letter)
                If r.AutoMount Then confirmation &= Environment.NewLine & Localization.T("vd_share_disable_auto")
                If res.OpenNow Then confirmation &= Environment.NewLine & Localization.T("vd_share_open_now")
                If WpfShellDialogs.Ask(ownerHandle, "share-confirm", Localization.T("vd_share_register"), confirmation,
                                       {Localization.T("vd_share_register"), Localization.T("shell_btn_cancel")},
                                       1, 0, -1, {DiskGlyphs.For(DiskAction.ShareDisk), "action.cancel"}) <> 0 Then Return
            Else
                If a = DiskAction.ShareAutoOn Then
                    If WpfShellDialogs.Ask(ownerHandle, "share-auto-on", Localization.T("vd_share_auto_on"),
                                           Localization.Multiline(Localization.T("vd_share_auto_consent")),
                                           {Localization.T("vd_mgr_btn_turn_on"), Localization.T("shell_btn_cancel")},
                                           1, 0, -1, {DiskGlyphs.Autostart, "action.cancel"}) <> 0 Then Return
                ElseIf a = DiskAction.UnshareDisk OrElse a = DiskAction.CloseShared Then
                    If WpfShellDialogs.Ask(ownerHandle, "share-close", Localization.T(DiskStates.LabelKey(a, r)),
                                           Localization.Multiline(Localization.T("vd_share_close_consent")),
                                           {Localization.T(DiskStates.LabelKey(a, r)), Localization.T("shell_btn_cancel")},
                                           1, 0, -1, {DiskGlyphs.For(a), "action.cancel"}) <> 0 Then Return
                End If
                steps = New List(Of DiskSharingStep) From {New DiskSharingStep With {.Action = a, .Options = New DiskOptions()}}
                needCred = DiskStates.AsksPassword(a, r)
            End If
            If steps Is Nothing Then Return
            If needCred Then
                Dim pw = ""
                If Not DiskSmallDialogs.ShowPasswordDialog(ownerHandle, d, r.BaseName, pw) Then Return
                env = New Dictionary(Of String, String) From {{DiskCommands.CredentialEnvName, pw}}
                steps.Last().Options.HasCredential = True
            End If
            op = New DiskOp With {.Action = a, .Record = r, .Env = env, .SharingSteps = steps}
            env = Nothing
        Catch ex As Exception
            ShellLog.Write("prepare disk sharing", ex)
            WpfShellDialogs.Problem(ownerHandle, Localization.T("vd_share_unavailable"), Localization.T("vd_mgr_act_refresh"))
        Finally
            env?.Clear()
            _busy.Remove(selected.Key)
        End Try
        If op IsNot Nothing Then Enqueue(op)
    End Sub

    Private Sub ChooseNewDisk(ownerHandle As IntPtr)
        Dim title = Localization.T("vd_part_new_choice_title")
        If Context().Packaged Then
            Dim pick = WpfShellDialogs.Ask(ownerHandle, "new-disk-choice", title,
                                           Localization.Multiline(Localization.T("vd_part_new_choice_store_text")),
                                           {Localization.T("vd_part_btn_file"), Localization.T("shell_btn_cancel")},
                                           1, 0, -1, {DiskGlyphs.CreateDisk, "action.cancel"})
            If pick = 0 Then _onJobRequested?.Invoke(DiskStates.JobKeyOf(DiskAction.NewDisk), "", "")
        Else
            Dim pick = WpfShellDialogs.Ask(ownerHandle, "new-disk-choice", title,
                                           Localization.Multiline(Localization.T("vd_part_new_choice_text")),
                                           {Localization.T("vd_part_btn_file"), Localization.T("vd_part_btn_partition"), Localization.T("shell_btn_cancel")},
                                           2, 0, -1, {DiskGlyphs.CreateDisk, "content.partition-disk", "action.cancel"})
            If pick = 0 Then
                _onJobRequested?.Invoke(DiskStates.JobKeyOf(DiskAction.NewDisk), "", "")
            ElseIf pick = 1 Then
                OpenNewPartition(ownerHandle)
            End If
        End If
    End Sub

    Private Async Sub OpenNewPartition(ownerHandle As IntPtr)
        If Context().Packaged Then Return
        Dim doc = Await Task.Run(Function()
                                     Dim prob = ""
                                     Return PartitionCommands.Read(prob)
                                 End Function)
        If doc Is Nothing Then
            WpfShellDialogs.Notice(ownerHandle, Localization.T("vd_part_title"), Localization.T("vd_part_read_failed"))
            Return
        End If
        If Not doc.Available Then
            WpfShellDialogs.Notice(ownerHandle, Localization.T("vd_part_title"), Localization.T("vd_part_store"))
            Return
        End If
        _disksDoc = doc
        Dim chosenName = ""
        Dim cmdArgs As List(Of String) = Nothing
        Dim cred = ""
        If DiskPartitionDialogs.ShowNewPartitionDialog(ownerHandle, Dict(), doc, TakenNames(), chosenName, cmdArgs, cred) Then
            Dim env As Dictionary(Of String, String) = Nothing
            If cred <> "" Then env = New Dictionary(Of String, String) From {{DiskCommands.CredentialEnvName, cred}}
            Dim r As New DiskRecord With {.Name = chosenName, .Carrier = "partition", .Locator = "new:" & chosenName}
            Enqueue(New DiskOp With {.Action = DiskAction.NewDisk, .Record = r, .Args = cmdArgs, .Env = env, .ChangesDisks = True})
        End If
    End Sub

    Private Async Sub OpenAdopt(ownerHandle As IntPtr)
        If Context().Packaged Then Return
        Dim doc = Await Task.Run(Function()
                                     Dim prob = ""
                                     Return PartitionCommands.Read(prob)
                                 End Function)
        If doc Is Nothing Then
            WpfShellDialogs.Notice(ownerHandle, Localization.T("vd_part_adopt_title"), Localization.T("vd_part_read_failed"))
            Return
        End If
        Dim found = doc.Unregistered()
        If found.Count = 0 Then
            WpfShellDialogs.Notice(ownerHandle, Localization.T("vd_part_adopt_title"), Localization.T("vd_part_adopt_none"))
            Return
        End If
        Dim guid = ""
        Dim chosenName = ""
        If DiskPartitionDialogs.ShowAdoptDialog(ownerHandle, Dict(), found, TakenNames(), guid, chosenName) Then
            Dim r As New DiskRecord With {.Name = chosenName, .Carrier = "partition", .Locator = "fdpart:{" & guid & "}"}
            Enqueue(New DiskOp With {.Action = DiskAction.Adopt, .Record = r, .Args = PartitionCommands.Adopt(guid, chosenName), .ChangesDisks = True})
        End If
    End Sub

    Private Sub DestroyPartition(r As DiskRecord, ownerHandle As IntPtr)
        Dim wipe = False
        If DiskPartitionDialogs.ShowDestroyPartitionDialog(ownerHandle, Dict(), r.Target, r.PartitionPlace, wipe) Then
            Enqueue(New DiskOp With {.Action = DiskAction.Destroy, .Record = r, .Args = PartitionCommands.Destroy(r.Target, wipe), .ChangesDisks = True})
        End If
    End Sub

    Private Sub OpenAutostart(ownerHandle As IntPtr)
        If Context().Packaged Then Return
        DiskPageDialogs.ShowAutostartDialog(
            ownerHandle,
            Dict(),
            Function() If(_snapshot Is Nothing, New List(Of DiskRecord)(), _snapshot.Disks.Where(Function(d) d.Registered AndAlso Not d.IsImage).ToList()),
            Function() If(_snapshot Is Nothing, Nothing, _snapshot.Guard),
            Sub(act, recs) DoQuick(act, recs, ownerHandle),
            Sub(turnOn)
                Enqueue(New DiskOp With {
                    .Action = DiskAction.Autostart,
                    .Record = New DiskRecord With {.Name = Localization.T("vd_auto_name_guard")},
                    .Args = DiskCommands.Build("guard", "", New DiskOptions With {.GuardOn = turnOn})
                })
            End Sub)
    End Sub

    Private Sub BrowseAndMountImage(ownerHandle As IntPtr)
        If Context().Packaged Then Return
        Dim dlg As New OpenFileDialog() With {
            .Title = Localization.T("vd_mgr_act_mount_image"),
            .Filter = DiskCommands.FileFilter(Localization.T("vd_mgr_filter_images"), "*.vhd;*.vhdx;*.iso", Localization.T("vd_filter_all"))
        }
        If dlg.ShowDialog(WpfUiHelpers.OwnerWindowOf(ownerHandle)) <> True Then Return
        Dim r As New DiskRecord With {.Kind = "image", .Path = dlg.FileName}
        Enqueue(New DiskOp With {.Action = DiskAction.MountImage, .Record = r, .Args = DiskCommands.Build("mount", dlg.FileName, Nothing)})
    End Sub

    Private Function AskImageFile(r As DiskRecord, ownerHandle As IntPtr) As String
        Dim dlg As New SaveFileDialog() With {
            .Title = Localization.T("vd_mgr_act_image"),
            .Filter = DiskCommands.FileFilter(Localization.T("vd_filter_fdd"), "*.fdd", Localization.T("vd_filter_all")),
            .DefaultExt = "fdd",
            .AddExtension = True,
            .OverwritePrompt = False,
            .FileName = r.BaseName & ".fdd"
        }
        If dlg.ShowDialog(WpfUiHelpers.OwnerWindowOf(ownerHandle)) <> True Then Return ""
        If File.Exists(dlg.FileName) OrElse Directory.Exists(dlg.FileName) Then
            WpfShellDialogs.Notice(ownerHandle, Localization.T("vd_mgr_act_image"), Localization.T("vd_part_image_exists"))
            Return ""
        End If
        Return dlg.FileName
    End Function

    Private Function AskName(path As String, suggested As String, force As Boolean, ownerHandle As IntPtr) As String
        Dim taken = TakenNames()
        Dim proposal = DiskSmallDialogs.SuggestDiskName(suggested, taken)
        If Not force AndAlso String.Equals(proposal, suggested, StringComparison.Ordinal) Then Return proposal
        Return DiskSmallDialogs.ShowNameDialog(ownerHandle, Dict(), path, proposal, taken)
    End Function

    Private Function TakenNames() As HashSet(Of String)
        Dim taken As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        If _snapshot IsNot Nothing Then
            For Each r In _snapshot.Disks
                If r.Registered AndAlso r.Name <> "" Then taken.Add(r.Name)
            Next
        End If
        Return taken
    End Function

    Private Sub Enqueue(op As DiskOp)
        _busy(op.Record.Key) = "queued"
        _queue.Add(op)
        Pump()
    End Sub

    Private Sub Pump()
        Dim serialRunning = _running.Any(Function(o) DiskStates.Serial(o.Action))
        For Each op In _queue.ToArray()
            If DiskStates.Serial(op.Action) Then
                If serialRunning Then Continue For
                serialRunning = True
            End If
            _queue.Remove(op)
            StartOp(op)
        Next
    End Sub

    Private Async Sub StartOp(op As DiskOp)
        _running.Add(op)
        _busy(op.Record.Key) = DiskStates.VerbOf(op.Action)
        op.Run = New CliRunner()
        Dim res As CliRunResult = Nothing
        Try
            If op.SharingSteps Is Nothing Then
                If op.UnmountFirstArgs IsNot Nothing Then
                    _busy(op.Record.Key) = "unmount"
                    res = Await op.Run.ExecuteAsync(op.UnmountFirstArgs, envVars:=Nothing)
                    If res IsNot Nothing AndAlso res.ExitCode = 0 AndAlso (res.Verdict = "Done" OrElse res.Verdict = "Passed") Then
                        op.Run.Dispose()
                        op.Run = New CliRunner()
                        _busy(op.Record.Key) = DiskStates.VerbOf(op.Action)
                        res = Await op.Run.ExecuteAsync(op.Args, envVars:=op.Env)
                    End If
                Else
                    res = Await op.Run.ExecuteAsync(op.Args, envVars:=op.Env)
                End If
            Else
                res = Await ExecuteSharing(op)
            End If
        Catch ex As Exception
            ShellLog.Write("run a disk operation", ex)
        Finally
            op.Env?.Clear()
            op.Env = Nothing
        End Try
        _running.Remove(op)
        _busy.Remove(op.Record.Key)
        RecordOutcome(op, res)
        If op.OnSight Then
            RecordSight(op, res)
        Else
            _sightResult.Remove(op.Record.Key)
        End If
        op.Run.Dispose()
        If _disposed Then Return
        Pump()
        _postJobReads = 3
        RequestRead()
        If op.ChangesDisks Then RequestDisksRead()
        If _session IsNot Nothing Then Await _session.RefreshAsync()
        ShowStartResult(op)
        If _closeWhenIdle AndAlso _running.Count = 0 AndAlso _queue.Count = 0 Then
            _session?.CloseWindow(Nothing)
        End If
    End Sub

    Private Async Function ExecuteSharing(op As DiskOp) As Task(Of CliRunResult)
        Dim result As CliRunResult = Nothing
        Dim d = Dict()
        Await DiskSharing.RunSteps(op.SharingSteps, Async Function(stepItem)
            op.SharingFailure = DiskStates.LabelKey(stepItem.Action, op.Record)
            Dim snapRes = Await Task.Run(Function()
                                             Dim p = ""
                                             Return Tuple.Create(DiskStateProbe.Read(p), p)
                                         End Function)
            ApplyRead(snapRes.Item1, snapRes.Item2)
            Dim actual = If(snapRes.Item1 Is Nothing, Nothing, snapRes.Item1.Disks.FirstOrDefault(Function(r) r.Key = op.Record.Key))
            Dim why = DiskSharing.BeforeStep(stepItem.Action, op.Record, actual, snapRes.Item1)
            If why <> "" Then
                op.SharingFailure = why
                result = Nothing
                Return False
            End If
            _busy(op.Record.Key) = DiskStates.VerbOf(stepItem.Action)
            op.Run.Dispose()
            op.Run = New CliRunner()
            Dim args = DiskStates.QuickCommand(stepItem.Action, actual, stepItem.Options)
            result = Await op.Run.ExecuteAsync(args, envVars:=If(stepItem.Options.HasCredential, op.Env, Nothing))
            If result Is Nothing OrElse result.ExitCode <> 0 OrElse (result.Verdict <> "Done" AndAlso result.Verdict <> "Passed") Then Return False
            op.CompletedSharing.Add(Localization.T(DiskStates.LabelKey(stepItem.Action, actual)))
            Return True
        End Function)
        Return result
    End Function

    Private Sub RecordOutcome(op As DiskOp, res As CliRunResult)
        _lastReport = If(op.Run IsNot Nothing, op.Run.LastReportPath, "")
        Dim name = OpName(op)
        Dim label = Localization.T(DiskStates.LabelKey(op.Action, op.Record))
        If res Is Nothing Then
            _lastOutcome = Localization.Format(Localization.T("vd_mgr_failed_fmt"), label, name, Localization.T("shell_start_failed"))
            _lastOutcomeWarns = True
        ElseIf res.Verdict = "Done" OrElse res.Verdict = "Passed" Then
            Dim doneKey = "vd_mgr_done_fmt"
            Dim chkExit = 0
            If ChkdskExitOf(res, chkExit) AndAlso DiskStates.ChkdskDoneKey(op.Action, chkExit) <> "" Then
                doneKey = DiskStates.ChkdskDoneKey(op.Action, chkExit)
            End If
            _lastOutcome = Localization.Format(Localization.T(doneKey), label, name)
            _lastOutcomeWarns = False
            If op.Action = DiskAction.Info Then _infoByKey(op.Record.Key) = InfoLines(res.Output)
            If op.Action = DiskAction.Verify AndAlso op.Record IsNot Nothing Then _verifyByKey(op.Record.Key) = "passed"
        ElseIf res.Verdict = "Stopped" AndAlso op.Stopped Then
            _lastOutcome = Localization.Format(Localization.T("vd_mgr_stopped_fmt"), label, name)
            _lastOutcomeWarns = False
            If op.Action = DiskAction.Verify AndAlso op.Record IsNot Nothing Then _verifyByKey(op.Record.Key) = "stopped"
        Else
            Dim why As String
            If If(res.Output, "").Contains("administrator consent was not given") OrElse res.Reason = "shell_elevation_refused" Then
                why = Localization.T("vd_mgr_elevation_refused")
            ElseIf DiskCommands.ExitKeyFor(DiskStates.VerbOf(op.Action), res.ExitCode, res.Output) <> "" Then
                why = Localization.T(DiskCommands.ExitKeyFor(DiskStates.VerbOf(op.Action), res.ExitCode, res.Output))
            ElseIf Not String.IsNullOrEmpty(res.Reason) Then
                why = Localization.T(res.Reason)
            ElseIf res.Verdict = "Not proven" Then
                Dim culture = CultureInfo.GetCultureInfo(ShellSettings.Language())
                Dim said = DiskErrorExplainer.TokenSentence(res.ErrorReason, res.ErrorDetails, Dict(), culture)
                why = If(said <> "", said, Localization.T(If(_lastReport <> "", "vd_why_report", "vd_why_no_report")))
            Else
                why = Localization.T("shell_verdict_" & res.Verdict.ToLowerInvariant().Replace(" ", "_"))
            End If
            _lastOutcome = Localization.Format(Localization.T("vd_mgr_failed_fmt"), label, name, why)
            _lastOutcomeWarns = True
            If op.Action = DiskAction.Verify AndAlso op.Record IsNot Nothing Then _verifyByKey(op.Record.Key) = "failed"
        End If
    End Sub

    Private Shared Function ChkdskExitOf(res As CliRunResult, ByRef code As Integer) As Boolean
        Try
            Dim nums = If(res Is Nothing OrElse res.ResultInfo Is Nothing, Nothing, res.ResultInfo.Numbers)
            Dim v As Object = Nothing
            If nums IsNot Nothing AndAlso nums.TryGetValue("chkdskExit", v) AndAlso v IsNot Nothing Then
                code = Convert.ToInt32(v, CultureInfo.InvariantCulture)
                Return True
            End If
        Catch
        End Try
        Return False
    End Function

    Private Shared Function InfoLines(output As String) As String
        Dim keep As New List(Of String)()
        For Each raw In If(output, "").Split(New String() {vbCrLf, vbLf}, StringSplitOptions.RemoveEmptyEntries)
            Dim t = raw.TrimEnd()
            If t.Trim() = "" Then Continue For
            If Text.RegularExpressions.Regex.IsMatch(t, "^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d ") Then Continue For
            If t.TrimStart().StartsWith("Finish:", StringComparison.Ordinal) Then Continue For
            keep.Add(t)
        Next
        Return String.Join(Environment.NewLine, keep.ToArray())
    End Function

    ' FILEDO-1428: the next eligible disk, only when the manager is idle, so one repair runs at a time.
    Private Sub RepairOnSight()
        For Each r In _snapshot.Disks
            If r.Clean.HasValue AndAlso r.Clean.Value AndAlso Not r.IsMounted Then _sightTried.Remove(r.Key)
            If r.IsMounted Then _sightResult.Remove(r.Key)
        Next
        If _disposed OrElse _closeWhenIdle OrElse _sightRefused OrElse _asking > 0 OrElse SuppressReadsForTest OrElse
           SyntheticSnapshotForTest IsNot Nothing Then Return
        If _running.Count > 0 OrElse _queue.Count > 0 OrElse _busy.Count > 0 Then Return
        If Not VdAutoRepair.Load().RepairOnSight Then Return
        Dim ctx = Context()
        For Each r In _snapshot.Disks
            If _sightTried.Contains(r.Key) Then Continue For
            Dim state = DiskStates.StateOf(r, "")
            If Not VdAutoRepair.EligibleOnSight(r, state) Then Continue For
            If DiskStates.WhyNot(DiskAction.RepairVolume, r, state, ctx) <> "" Then Continue For
            Dim args = DiskStates.QuickCommand(DiskAction.RepairVolume, r, New DiskOptions())
            If args Is Nothing Then Continue For
            _sightTried.Add(r.Key)
            _sightResult.Remove(r.Key)
            ' The mark makes filedo.exe record the outcome, so a failed repair is not run again by itself.
            Dim env As New Dictionary(Of String, String) From {{"FILEDO_VD_ON_SIGHT", "1"}}
            Enqueue(New DiskOp With {.Action = DiskAction.RepairVolume, .Record = r, .Args = args, .Env = env, .OnSight = True})
            Exit For
        Next
    End Sub

    Private Sub RecordSight(op As DiskOp, res As CliRunResult)
        If res IsNot Nothing AndAlso (res.Verdict = "Done" OrElse res.Verdict = "Passed") Then
            Dim code = 0
            Dim repaired = ChkdskExitOf(res, code) AndAlso code = 1
            _sightResult(op.Record.Key) = If(repaired, "vd_mgr_state_sight_repaired", "vd_mgr_state_sight_clean")
        ElseIf res IsNot Nothing AndAlso (If(res.Output, "").Contains("administrator consent was not given") OrElse res.Reason = "shell_elevation_refused") Then
            _sightRefused = True
        Else
            _sightResult(op.Record.Key) = "vd_mgr_state_auto_failed"
        End If
    End Sub

    Private Sub ApplyRead(s As DiskSnapshot, problem As String)
        If s IsNot Nothing Then
            _snapshot = s
            Dim partChanged = False
            Dim liveKeys As New HashSet(Of String)(StringComparer.Ordinal)
            For Each r In s.Disks
                If Not r.IsPartition Then Continue For
                liveKeys.Add(r.Key)
                Dim prev As String = Nothing
                If _prevPartState.TryGetValue(r.Key, prev) AndAlso Not String.Equals(prev, r.FileState, StringComparison.Ordinal) Then
                    partChanged = True
                    If String.Equals(prev, "missing", StringComparison.Ordinal) AndAlso String.Equals(r.FileState, "ok", StringComparison.Ordinal) Then
                        _reconnectedPartitions(r.Key) = DateTimeOffset.Now
                        _lastOutcome = Localization.Format(Localization.T("vd_mgr_part_reconnected_fmt"), DisplayName(r))
                        _lastOutcomeWarns = False
                    End If
                End If
                _prevPartState(r.Key) = r.FileState
                If String.Equals(r.FileState, "missing", StringComparison.Ordinal) OrElse r.IsMounted Then
                    _reconnectedPartitions.Remove(r.Key)
                Else
                    Dim at As DateTimeOffset
                    If _reconnectedPartitions.TryGetValue(r.Key, at) Then
                        r.ReconnectedAt = at
                    End If
                End If
            Next
            For Each k In _prevPartState.Keys.Where(Function(x) Not liveKeys.Contains(x)).ToList()
                _prevPartState.Remove(k)
                _reconnectedPartitions.Remove(k)
            Next
            If s.Disks.Any(Function(d) d.IsPartition) Then
                PartitionCommands.Join(_disksDoc, s.Disks, Dict())
                If partChanged OrElse _disksRefreshPending OrElse (_disksDoc Is Nothing AndAlso Not _disksTried) Then
                    _disksRefreshPending = False
                    RequestDisksRead()
                End If
            Else
                _disksRefreshPending = False
            End If
            _lastGoodAt = DateTime.Now
            _staleKey = ""
            _postJobReads = 0
            EnsureWatcher()
            RaiseEvent SnapshotApplied(HasDisks)
            RepairOnSight()
        Else
            _staleKey = If(problem = "", "vd_mgr_stale_failed", problem)
            If _postJobReads > 0 Then
                _postJobReads -= 1
                _settleTimer?.Start()
            End If
        End If
    End Sub

    Public Sub OnDeviceChanged()
        If _disposed OrElse SuppressReadsForTest OrElse SyntheticSnapshotForTest IsNot Nothing Then Return
        _disksRefreshPending = True
        If _settleTimer IsNot Nothing Then
            _settleTimer.Stop()
            _settleTimer.Start()
        Else
            RequestRead()
        End If
    End Sub

    Private Async Sub RequestDisksRead()
        If _disksReading OrElse _disposed OrElse SuppressReadsForTest OrElse Context().Packaged Then Return
        _disksReading = True
        _disksTried = True
        Try
            Dim doc = Await Task.Run(Function()
                                         Dim prob = ""
                                         Return PartitionCommands.Read(prob)
                                     End Function)
            If doc IsNot Nothing AndAlso Not _disposed Then
                _disksDoc = doc
                If _snapshot IsNot Nothing Then PartitionCommands.Join(_disksDoc, _snapshot.Disks, Dict())
            End If
        Catch ex As Exception
            ShellLog.Write("list the disks", ex)
        Finally
            _disksReading = False
        End Try
    End Sub

    Private Sub EnsureTimersAndWatcher()
        If SuppressReadsForTest OrElse SyntheticSnapshotForTest IsNot Nothing Then Return
        If _pollTimer Is Nothing Then
            _pollTimer = New DispatcherTimer() With {.Interval = TimeSpan.FromSeconds(PollSeconds)}
            AddHandler _pollTimer.Tick, Sub() RequestRead()
            _pollTimer.Start()
        End If
        If _settleTimer Is Nothing Then
            _settleTimer = New DispatcherTimer() With {.Interval = TimeSpan.FromMilliseconds(SettleMs)}
            AddHandler _settleTimer.Tick, Sub()
                                              _settleTimer.Stop()
                                              RequestRead()
                                          End Sub
        End If
        EnsureWatcher()
    End Sub

    Private Sub EnsureWatcher()
        If _watcher IsNot Nothing OrElse _disposed OrElse SuppressReadsForTest OrElse SyntheticSnapshotForTest IsNot Nothing Then Return
        Try
            Dim over = Environment.GetEnvironmentVariable("FILEDO_STATE_DIR")
            Dim dir = If(Not String.IsNullOrEmpty(over), over,
                         Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "FileDO", "state"))
            If Directory.Exists(dir) Then
                _watcher = New FileSystemWatcher(dir, "*.json") With {
                    .NotifyFilter = NotifyFilters.FileName Or NotifyFilters.LastWrite,
                    .IncludeSubdirectories = False
                }
                Dim onChange As FileSystemEventHandler =
                    Sub(s, e)
                        Dim n = If(e.Name, "").ToLowerInvariant()
                        If n = "vdisk-state.json" OrElse n = "vd-registry.json" OrElse
                           (n.StartsWith("vd-", StringComparison.Ordinal) AndAlso
                            (n.EndsWith(".status.json", StringComparison.Ordinal) OrElse
                             n.EndsWith(".recovery.json", StringComparison.Ordinal))) Then
                            Application.Current?.Dispatcher.BeginInvoke(Sub()
                                                                            _settleTimer?.Stop()
                                                                            _settleTimer?.Start()
                                                                        End Sub)
                        End If
                    End Sub
                AddHandler _watcher.Changed, onChange
                AddHandler _watcher.Created, onChange
                AddHandler _watcher.Deleted, onChange
                _watcher.EnableRaisingEvents = True
            End If
        Catch ex As Exception
            ShellLog.Write("watch the disk state folder", ex)
            _watcher?.Dispose()
            _watcher = Nothing
        End Try
    End Sub

    Private Sub OpenFolder(folder As String, ownerHandle As IntPtr)
        Try
            Process.Start(New ProcessStartInfo(folder) With {.UseShellExecute = True})
        Catch ex As Exception
            ShellLog.Write("open folder " & folder, ex)
            WpfShellDialogs.Problem(ownerHandle, Localization.Format(Localization.T("shell_folder_open_failed"), folder, Problems.Cause(ex)))
        End Try
    End Sub

    Private Sub OpenLastReport()
        If _lastReport = "" Then Return
        Try
            Process.Start(New ProcessStartInfo("notepad.exe", """" & _lastReport & """") With {.UseShellExecute = False})
        Catch ex As Exception
            ShellLog.Write("open run report", ex)
        End Try
    End Sub

    Private Function AgoText() As String
        Dim secs = CInt(Math.Max(0, (DateTime.Now - _lastGoodAt).TotalSeconds))
        If secs < 2 Then Return Localization.T("vd_mgr_updated_now")
        If secs < 120 Then Return Localization.Format(Localization.T("vd_mgr_updated_secs_fmt"), secs)
        Return Localization.Format(Localization.T("vd_mgr_updated_at_fmt"), _lastGoodAt.ToString("t", CultureInfo.CurrentCulture))
    End Function

    Private Function OpName(op As DiskOp) As String
        Dim r = op.Record
        Dim name = If(r.IsImage, Path.GetFileName(r.Path), DisplayName(r))
        Return If(r.Letter <> "", name & " (" & r.Letter & ")", name)
    End Function

    Private Function WhenText(t As DateTimeOffset?) As String
        If Not t.HasValue Then Return Localization.T("vd_mgr_detail_never")
        Return t.Value.LocalDateTime.ToString("g", CultureInfo.CurrentCulture)
    End Function

    Private Shared Function Dict() As Dictionary(Of String, String)
        Return Localization.GetDict(ShellSettings.Language())
    End Function

    Public Sub Dispose() Implements IDisposable.Dispose
        If _disposed Then Return
        _disposed = True
        _pollTimer?.Stop()
        _settleTimer?.Stop()
        _watcher?.Dispose()
        _watcher = Nothing
    End Sub

End Class
