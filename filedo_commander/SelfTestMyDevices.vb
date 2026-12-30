Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Windows.Automation
Imports System.Windows.Threading
Imports Sza.UiKit.Model

' Headless self-tests for the "My devices" window, account-bound removal, and main-window
' join notices (FILEDO-1650): runs via --selftest my-devices and as part of SelfTestExchange.
' Uses a stand-in IMyDevicesOperations and scratch files only: zero network calls, zero real
' registry writes, zero visible windows.
Friend Module SelfTestMyDevices

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private Function TestRole(key As String) As Brush
        Return ThemePalette.FallbackBrush(key)
    End Function

    Private Sub Flush()
        Dispatcher.CurrentDispatcher.Invoke(Sub()
                                            End Sub, DispatcherPriority.ContextIdle)
    End Sub

    Private NotInheritable Class FakeMyDevicesOps
        Implements IMyDevicesOperations

        Public EntryId As String = "e1"
        Public CircleActive As Boolean = True
        Public CircleId As String = "c1"
        Public CircleEpoch As UInteger = 1UI
        Public SignedIn As Boolean = True
        Public ServerLacksCircle As Boolean
        Public Unreachable As Boolean
        Public Health As ExchangeCircleHealthInfo
        Public Devices As List(Of ExchangeCircleDeviceInfo) = New List(Of ExchangeCircleDeviceInfo)()
        Public Folders As List(Of DeviceFolder) = New List(Of DeviceFolder)()
        Public FoldersFail As Boolean
        Public RecentLog As List(Of String) = New List(Of String)()
        Public NowUtc As DateTimeOffset = New DateTimeOffset(2026, 12, 27, 12, 0, 0, TimeSpan.Zero)
        Public SeenMap As New Dictionary(Of String, DateTimeOffset)(StringComparer.Ordinal)

        Public LinkOpens As Integer
        Public LastLinkForceJoinOnly As Boolean
        Public FullLogOpens As Integer
        Public PersonalMode As Boolean
        Public OfferedOpens As Integer
        Public OpenedFilesTarget As String = ""
        Public OpenedFilesDeviceId As String = ""
        Public OpenedControlDeviceId As String = ""
        Public ConfirmCalls As Integer
        Public ConfirmResult As Boolean = True
        Public OnConfirm As Action
        Public RemoveCalls As New List(Of String)()
        Public RemoveReplyFactory As Func(Of String, String, String, ExchangeCircleRotationReply)
        Public Disposed As Integer

        Public Event Changed As EventHandler Implements IMyDevicesOperations.Changed

        Public Sub RaiseChanged()
            RaiseEvent Changed(Me, EventArgs.Empty)
        End Sub

        Public Function CurrentEntryId() As String Implements IMyDevicesOperations.CurrentEntryId
            Return If(SignedIn, EntryId, "")
        End Function

        Public Function GetCircleStatus() As ExchangeCircleStatusInfo Implements IMyDevicesOperations.GetCircleStatus
            If Not SignedIn OrElse Not CircleActive Then Return ExchangeCircleStatusInfo.Inactive(If(SignedIn, EntryId, ""))
            Return New ExchangeCircleStatusInfo With {.EntryId = EntryId, .IsActive = True, .CircleId = CircleId, .Epoch = CircleEpoch}
        End Function

        Public Function ListMyDevicesAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of MyDevicesReadResult) Implements IMyDevicesOperations.ListMyDevicesAsync
            Dim status = GetCircleStatus()
            Dim snap = ExchangeCircle.BuildMyDevicesSnapshot(SignedIn, status, Devices, Not ServerLacksCircle, Unreachable, Health)
            Return Task.FromResult(New MyDevicesReadResult With {.EntryId = CurrentEntryId(), .Snapshot = snap})
        End Function

        Public Function ListOfferedFoldersAsync(reqEntryId As String, ct As CancellationToken) As Task(Of IReadOnlyList(Of DeviceFolder)) Implements IMyDevicesOperations.ListOfferedFoldersAsync
            If FoldersFail Then Return Task.FromResult(Of IReadOnlyList(Of DeviceFolder))(Nothing)
            If Not String.Equals(reqEntryId, CurrentEntryId(), StringComparison.Ordinal) Then Return Task.FromResult(Of IReadOnlyList(Of DeviceFolder))(Nothing)
            Return Task.FromResult(Of IReadOnlyList(Of DeviceFolder))(Folders.ToList())
        End Function

        Public Function RemoveCircleMemberAsync(expectedEntryId As String, expectedCircleId As String, targetDeviceId As String,
                                                timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IMyDevicesOperations.RemoveCircleMemberAsync
            RemoveCalls.Add(expectedEntryId & "|" & expectedCircleId & "|" & targetDeviceId)
            If RemoveReplyFactory IsNot Nothing Then Return Task.FromResult(RemoveReplyFactory(expectedEntryId, expectedCircleId, targetDeviceId))
            If Not String.Equals(expectedEntryId, CurrentEntryId(), StringComparison.Ordinal) Then
                Return Task.FromResult(ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "entry-changed"))
            End If
            If expectedCircleId.Length > 0 AndAlso Not String.Equals(expectedCircleId, CircleId, StringComparison.Ordinal) Then
                Return Task.FromResult(ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "circle-changed"))
            End If
            CircleEpoch += 1UI
            Devices.RemoveAll(Function(d) String.Equals(d.DeviceId, targetDeviceId, StringComparison.Ordinal))
            Return Task.FromResult(New ExchangeCircleRotationReply With {
                .Outcome = ExchangeKitCircleOutcome.Ok,
                .NewEpoch = CircleEpoch,
                .RecipientCount = Devices.Where(Function(d) d.IsLinked AndAlso Not d.IsThisDevice).Count()
            })
        End Function

        Public Function ReadRecentRequests(maxLines As Integer) As List(Of String) Implements IMyDevicesOperations.ReadRecentRequests
            Return RecentLog.Take(Math.Max(0, maxLines)).ToList()
        End Function

        Public Sub OpenFullLog() Implements IMyDevicesOperations.OpenFullLog
            FullLogOpens += 1
        End Sub

        Public Sub OpenLinkScreen(Optional forceJoinOnly As Boolean = False) Implements IMyDevicesOperations.OpenLinkScreen
            LinkOpens += 1
            LastLinkForceJoinOnly = forceJoinOnly
        End Sub

        Public Sub OpenPeerFiles(device As ExchangeCircleDeviceInfo, targetPath As String) Implements IMyDevicesOperations.OpenPeerFiles
            OpenedFilesDeviceId = If(device Is Nothing, "", device.DeviceId)
            OpenedFilesTarget = If(targetPath, "")
        End Sub

        Public Sub OpenPeerControl(device As ExchangeCircleDeviceInfo) Implements IMyDevicesOperations.OpenPeerControl
            OpenedControlDeviceId = If(device Is Nothing, "", device.DeviceId)
        End Sub

        Public Function IsPersonalMode() As Boolean Implements IMyDevicesOperations.IsPersonalMode
            Return PersonalMode
        End Function

        Public Sub OpenOfferedFolders() Implements IMyDevicesOperations.OpenOfferedFolders
            OfferedOpens += 1
        End Sub

        Public Function ConfirmRemove(device As ExchangeCircleDeviceInfo) As Boolean Implements IMyDevicesOperations.ConfirmRemove
            ConfirmCalls += 1
            OnConfirm?.Invoke()
            Return ConfirmResult
        End Function

        Public Function SeenAt(deviceId As String) As DateTimeOffset? Implements IMyDevicesOperations.SeenAt
            Dim v As DateTimeOffset
            If SeenMap.TryGetValue(If(deviceId, ""), v) Then Return v
            Return Nothing
        End Function

        Public Sub NoteSeen(deviceId As String, seenUtc As DateTimeOffset) Implements IMyDevicesOperations.NoteSeen
            SeenMap(If(deviceId, "")) = seenUtc
        End Sub

        Public Function UtcNow() As DateTimeOffset Implements IMyDevicesOperations.UtcNow
            Return NowUtc
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
            Interlocked.Increment(Disposed)
        End Sub
    End Class

    Private NotInheritable Class FakeFacadePorts
        Implements IExchangeCirclePorts

        Public CurrentEntry As String = "e1"
        Public IsOwner As Boolean = True
        Public CircleId As String = "c1"
        Public CircleActive As Boolean = True
        Public RemoveCalls As New List(Of String)()

        Public Event CircleStateChanged As EventHandler(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.CircleStateChanged

        Public Function CurrentEntryId() As String Implements IExchangeCirclePorts.CurrentEntryId
            Return CurrentEntry
        End Function

        Public Function IsConnectionOwner() As Boolean Implements IExchangeCirclePorts.IsConnectionOwner
            Return IsOwner
        End Function

        Public Function HeldEntryId() As String Implements IExchangeCirclePorts.HeldEntryId
            Return CurrentEntry
        End Function

        Public Function GetCircleStatus(entryId As String) As ExchangeCircleStatusInfo Implements IExchangeCirclePorts.GetCircleStatus
            If Not CircleActive OrElse Not String.Equals(entryId, CurrentEntry, StringComparison.Ordinal) Then
                Return ExchangeCircleStatusInfo.Inactive(entryId)
            End If
            Return New ExchangeCircleStatusInfo With {.EntryId = entryId, .IsActive = True, .CircleId = CircleId, .Epoch = 3UI}
        End Function

        Public Health As New ExchangeCircleHealthInfo()

        Public Function GetCircleHealthAsync(entryId As String, timeoutMs As Integer, ct As Threading.CancellationToken) As Task(Of ExchangeCircleHealthInfo) Implements IExchangeCirclePorts.GetCircleHealthAsync
            Return Task.FromResult(Health)
        End Function

        Public Function GetAccessMode(entryId As String) As ExchangeKitAccessMode Implements IExchangeCirclePorts.GetAccessMode
            Return ExchangeKitAccessMode.Personal
        End Function

        Public Function SetAccessMode(entryId As String, mode As ExchangeKitAccessMode) As Boolean Implements IExchangeCirclePorts.SetAccessMode
            Return True
        End Function

        Public Function ListMyDevicesAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IReadOnlyList(Of ExchangeCircleDeviceInfo)) Implements IExchangeCirclePorts.ListMyDevicesAsync
            Return Task.FromResult(Of IReadOnlyList(Of ExchangeCircleDeviceInfo))(Array.Empty(Of ExchangeCircleDeviceInfo)())
        End Function

        Public Function EnsureCircleAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleStatusInfo) Implements IExchangeCirclePorts.EnsureCircleAsync
            Return Task.FromResult(GetCircleStatus(entryId))
        End Function

        Public Function CreateCircleLinkAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleLinkInvite) Implements IExchangeCirclePorts.CreateCircleLinkAsync
            Return Task.FromResult(Of IExchangeCircleLinkInvite)(Nothing)
        End Function

        Public Function JoinCircleByLinkAsync(input As ExchangeKitCircleLinkInput, deviceName As String, timeoutMs As Integer,
                                              confirmTrust As Func(Of String, String, Boolean), ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleByLinkAsync
            Return Task.FromResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused))
        End Function

        Public Function StartCircleSasApproverAsync(entryId As String,
                                                    onPrompt As Func(Of ExchangeCircleSasPromptInfo, CancellationToken, Task(Of Boolean)),
                                                    timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeCircleSasApprover) Implements IExchangeCirclePorts.StartCircleSasApproverAsync
            Return Task.FromResult(Of IExchangeCircleSasApprover)(Nothing)
        End Function

        Public Function StartCircleSasJoinAsync(entryId As String, approverDeviceId As String, timeoutMs As Integer,
                                                ct As CancellationToken) As Task(Of IExchangeCircleSasJoin) Implements IExchangeCirclePorts.StartCircleSasJoinAsync
            Return Task.FromResult(Of IExchangeCircleSasJoin)(Nothing)
        End Function

        Public Function RemoveCircleMemberAsync(entryId As String, targetDeviceId As String, timeoutMs As Integer,
                                                ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.RemoveCircleMemberAsync
            RemoveCalls.Add(entryId & "|" & targetDeviceId)
            Return Task.FromResult(New ExchangeCircleRotationReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .NewEpoch = 4UI, .RecipientCount = 1})
        End Function

        Public Function UndoLocalCircleJoinAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IExchangeCirclePorts.UndoLocalCircleJoinAsync
            Return Task.FromResult(ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Refused))
        End Function

        Public Function JoinCircleLocalAsync(deviceName As String, existingEntryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleJoinReply) Implements IExchangeCirclePorts.JoinCircleLocalAsync
            Return Task.FromResult(ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.NotRunning))
        End Function

        Public Function StartLocalHandoverServerAsync(entryId As String, timeoutMs As Integer, ct As CancellationToken) As Task(Of IExchangeLocalHandoverServer) Implements IExchangeCirclePorts.StartLocalHandoverServerAsync
            Return Task.FromResult(Of IExchangeLocalHandoverServer)(Nothing)
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
        End Sub
    End Class

    Private Function Peer(id As String, name As String, product As String, presence As String,
                          status As ExchangeKitMyDeviceStatus, isLinked As Boolean,
                          Optional requiresUpdate As Boolean = False,
                          Optional canReceiveFiles As Boolean = False) As ExchangeCircleDeviceInfo
        Return New ExchangeCircleDeviceInfo With {
            .DeviceId = id,
            .Name = name,
            .Product = product,
            .Presence = presence,
            .Status = status,
            .IsLinked = isLinked,
            .RequiresUpdate = requiresUpdate,
            .CanReceiveFiles = canReceiveFiles
        }
    End Function

    Private Function Folder(resId As String, deviceId As String, name As String, Optional canOpen As Boolean = True) As DeviceFolder
        Return New DeviceFolder With {
            .ResourceId = resId,
            .DeviceId = deviceId,
            .DeviceName = deviceId,
            .Name = name,
            .IsOnline = True,
            .CanOpen = canOpen
        }
    End Function

    Private Function MakeRead(entryId As String, circleId As String, signedIn As Boolean, personal As Boolean,
                              devices As IEnumerable(Of ExchangeCircleDeviceInfo),
                              Optional unreachable As Boolean = False,
                              Optional stale As Boolean = False) As MyDevicesReadResult
        Dim status = If(personal, New ExchangeCircleStatusInfo With {.EntryId = entryId, .IsActive = True, .CircleId = circleId, .Epoch = 1UI}, ExchangeCircleStatusInfo.Inactive(entryId))
        Dim snap = ExchangeCircle.BuildMyDevicesSnapshot(signedIn, status, devices, True, unreachable)
        Return New MyDevicesReadResult With {.EntryId = entryId, .StaleEntry = stale, .Snapshot = snap}
    End Function

    Friend Sub Run(root As String)
        CheckEntryPointsAndSingleInstance(root)
        CheckEmptyUpgradeOutdatedAndServer(root)
        CheckRowsIdsPresenceAndLiveUpdates(root)
        CheckOpenFilesControlAndRecentLog(root)
        CheckRemoveConfirmRotateAndAccountGuards(root)
        CheckMainWindowJoinNotices(root)
        CheckTextsFiveLanguages()
        CheckBehindRelinkW38AndR53(root)
    End Sub

    Private Sub CheckEntryPointsAndSingleInstance(root As String)
        Dim storeDir = Path.Combine(root, "mydev-entry-settings")
        Directory.CreateDirectory(storeDir)
        Dim store As New SettingsStore(storeDir)
        Dim win As New CommanderWindow(store)
        Dim ops1 As New FakeMyDevicesOps() With {.SignedIn = False, .CircleActive = False}
        Dim ops2 As New FakeMyDevicesOps() With {.SignedIn = False, .CircleActive = False}
        Try
            Dim flat = win.ExchangeMenuItems(win.LeftHost).OfType(Of MenuItem)().Where(Function(m) m.IsEnabled).ToList()
            Dim flatFirstId = If(flat.Count > 0, AutomationProperties.GetAutomationId(flat(0)), "")
            Dim flatHasMyDevices = flat.Any(Function(m) AutomationProperties.GetAutomationId(m) = "my-devices")
            Dim yourDevicesText = ExchangeTexts.T("exch.devices", win.LanguageCode)
            Dim myDevicesText = PersonalTexts.T("my-devices", win.LanguageCode)
            Dim flatNoDup = Not win.ExchangeMenuItems(win.LeftHost).OfType(Of MenuItem)().Any(Function(m) String.Equals(TryCast(m.Header, String), yourDevicesText, StringComparison.Ordinal)) AndAlso
                            win.ExchangeMenuItems(win.LeftHost).OfType(Of MenuItem)().Where(Function(m) String.Equals(TryCast(m.Header, String), myDevicesText, StringComparison.Ordinal)).Count() = 1

            Dim grouped As New ContextMenu()
            win.PopulateExchangeSubmenu(grouped.Items, win.LeftHost, 10)
            Dim subItems = grouped.Items.OfType(Of MenuItem)().Where(Function(m) m.IsEnabled).ToList()
            Dim subFirstId = If(subItems.Count > 0, AutomationProperties.GetAutomationId(subItems(0)), "")
            Dim subHasMyDevices = subItems.Any(Function(m) AutomationProperties.GetAutomationId(m) = "my-devices")
            Dim devMenu = win.DevicesMenu(win.LeftHost)
            Dim devMenuNoDup = Not devMenu.Items.OfType(Of MenuItem)().Any(Function(m) String.Equals(TryCast(m.Header, String), yourDevicesText, StringComparison.Ordinal)) AndAlso
                               devMenu.Items.OfType(Of MenuItem)().Where(Function(m) String.Equals(TryCast(m.Header, String), myDevicesText, StringComparison.Ordinal)).Count() = 1

            Dim ctx As New SettingsContext With {.Host = CommanderSettings.KitHost(store), .Window = Function() win}
            Dim page = SettingsPagePanels.BuildDrivesNetwork(ctx)
            Dim row = CommanderSettings.AllRows(page).FirstOrDefault(Function(r) r.Id = SettingsPagePanels.MyDevicesRowId)
            Dim rowAction = TryCast(row, ActionSetting)
            Dim rowNonShareable = row IsNot Nothing AndAlso Not CommanderSettingsTransfer.IsShareable(row)
            Dim searchHits = CommanderSettings.FindRows(ctx, PersonalTexts.T("my-devices", win.LanguageCode))
            Dim searchable = searchHits.Contains("drives-network/" & SettingsPagePanels.MyDevicesRowId)

            Dim w1 = win.OpenMyDevices(ops1)
            Dim w2 = win.OpenMyDevices(ops2)
            Dim sameInstance = Object.ReferenceEquals(w1, w2) AndAlso Object.ReferenceEquals(MyDevicesWindow.ActiveInstance, w1)
            w1.Close()
            Dim clearedAfterClose = MyDevicesWindow.ActiveInstance Is Nothing

            Check("mydev:entry-points-and-single-instance",
                  flatFirstId = "link-screen" AndAlso flatHasMyDevices AndAlso flatNoDup AndAlso
                  subFirstId = "link-screen" AndAlso subHasMyDevices AndAlso devMenuNoDup AndAlso
                  rowAction IsNot Nothing AndAlso rowAction.EnabledWhen.Invoke() AndAlso
                  rowNonShareable AndAlso searchable AndAlso sameInstance AndAlso clearedAfterClose,
                  $"flat={flatFirstId}/{flatHasMyDevices}/{flatNoDup} sub={subFirstId}/{subHasMyDevices}/{devMenuNoDup} row={rowAction IsNot Nothing} nonShare={rowNonShareable} search={searchable} same={sameInstance} cleared={clearedAfterClose}")
        Finally
            MyDevicesWindow.ActiveInstance?.Close()
            win.Close()
        End Try
    End Sub

    Private Sub CheckEmptyUpgradeOutdatedAndServer(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "mydev-states-settings"))
        ' 1. Signed out -> empty line + Add opens link screen.
        Dim opsEmpty As New FakeMyDevicesOps() With {.SignedIn = False, .CircleActive = False}
        Dim wEmpty As New MyDevicesWindow(store, "en", AddressOf TestRole, opsEmpty)
        wEmpty.RefreshNowAsync().GetAwaiter().GetResult()
        Click(wEmpty.AddButton)
        Dim emptyOk = wEmpty.EmptyTextControl.Visibility = Visibility.Visible AndAlso
                      AutomationProperties.GetAutomationId(wEmpty.EmptyTextControl) = "my-devices-empty" AndAlso
                      wEmpty.UpgradeOfferButton.Visibility = Visibility.Collapsed AndAlso
                      wEmpty.ServerNoticeControl.Visibility = Visibility.Collapsed AndAlso
                      opsEmpty.LinkOpens = 1
        wEmpty.Close()

        ' 2. Signed in & unlinked -> quiet upgrade offer; ignoring leaves strict access intact; clicking opens link screen.
        Dim opsOffer As New FakeMyDevicesOps() With {.SignedIn = True, .CircleActive = False}
        Dim wOffer As New MyDevicesWindow(store, "en", AddressOf TestRole, opsOffer)
        wOffer.RefreshNowAsync().GetAwaiter().GetResult()
        Dim strictUnchanged = opsOffer.LinkOpens = 0 AndAlso opsOffer.RemoveCalls.Count = 0 AndAlso Not opsOffer.CircleActive
        Click(wOffer.UpgradeOfferButton)
        Dim offerOk = wOffer.UpgradeOfferButton.Visibility = Visibility.Visible AndAlso
                      AutomationProperties.GetAutomationId(wOffer.UpgradeOfferButton) = "my-devices-upgrade-offer" AndAlso
                      strictUnchanged AndAlso opsOffer.LinkOpens = 1
        wOffer.Close()

        ' 3. Outdated peer -> inline my-devices-update-device, never my-device.<n>.
        Dim outdated = Peer("d-old", "OldPhone", "fms-android", "online", ExchangeKitMyDeviceStatus.UpdateNeeded, False, True)
        Dim opsOut As New FakeMyDevicesOps() With {.SignedIn = True, .CircleActive = True, .Devices = New List(Of ExchangeCircleDeviceInfo) From {outdated}}
        Dim wOut As New MyDevicesWindow(store, "en", AddressOf TestRole, opsOut)
        wOut.RefreshNowAsync().GetAwaiter().GetResult()
        Dim updateNode = FindByAutomationId(wOut, "my-devices-update-device")
        Dim noRowId = FindByAutomationId(wOut, "my-device.1") Is Nothing
        Dim outdatedOk = updateNode IsNot Nothing AndAlso noRowId AndAlso wOut.LinkedRowCount = 0
        wOut.Close()

        ' 4. Unsupported server -> inline my-devices-server-update.
        Dim opsSrv As New FakeMyDevicesOps() With {.SignedIn = True, .CircleActive = False, .ServerLacksCircle = True}
        Dim wSrv As New MyDevicesWindow(store, "en", AddressOf TestRole, opsSrv)
        wSrv.RefreshNowAsync().GetAwaiter().GetResult()
        Dim serverOk = wSrv.ServerNoticeControl.Visibility = Visibility.Visible AndAlso
                       AutomationProperties.GetAutomationId(wSrv.ServerNoticeControl) = "my-devices-server-update" AndAlso
                       wSrv.UpgradeOfferButton.Visibility = Visibility.Collapsed
        wSrv.Close()

        Check("mydev:empty-upgrade-outdated-and-server",
              emptyOk AndAlso offerOk AndAlso outdatedOk AndAlso serverOk,
              $"empty={emptyOk} offer={offerOk} outdated={outdatedOk} server={serverOk}")
    End Sub

    Private Sub CheckRowsIdsPresenceAndLiveUpdates(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "mydev-rows-settings"))
        Dim seenTime = New DateTimeOffset(2026, 12, 27, 9, 30, 0, TimeSpan.Zero)
        Dim ops As New FakeMyDevicesOps() With {
            .SignedIn = True,
            .CircleActive = True,
            .Devices = New List(Of ExchangeCircleDeviceInfo) From {
                Peer("d-alpha", "AlphaPC", "fms-windows", "online", ExchangeKitMyDeviceStatus.LinkedMember, True, canReceiveFiles:=False),
                Peer("d-beta", "BetaPhone", "fms-android", "offline", ExchangeKitMyDeviceStatus.LinkedMember, True, canReceiveFiles:=True),
                Peer("d-unlinked", "GammaPC", "cyrflip-windows", "online", ExchangeKitMyDeviceStatus.UnlinkedAccountDevice, False)
            },
            .Folders = New List(Of DeviceFolder) From {
                Folder("r-1", "d-alpha", "C")
            }
        }
        ops.SeenMap("d-beta") = seenTime
        Dim w As New MyDevicesWindow(store, "en", AddressOf TestRole, ops)
        w.RefreshNowAsync().GetAwaiter().GetResult()

        Dim row1 = FindByAutomationId(w, "my-device.1")
        Dim row2 = FindByAutomationId(w, "my-device.2")
        Dim row3 = FindByAutomationId(w, "my-device.3")
        Dim r1Name = If(row1 Is Nothing, "", AutomationProperties.GetName(row1))
        Dim r2Name = If(row2 Is Nothing, "", AutomationProperties.GetName(row2))
        Dim idsOk = row1 IsNot Nothing AndAlso row2 IsNot Nothing AndAlso row3 Is Nothing AndAlso
                    FindByAutomationId(w, "my-device.1.open-files") IsNot Nothing AndAlso
                    FindByAutomationId(w, "my-device.1.control") IsNot Nothing AndAlso
                    FindByAutomationId(w, "my-device.1.remove") IsNot Nothing AndAlso
                    FindByAutomationId(w, "my-device.2.open-files") Is Nothing AndAlso
                    FindByAutomationId(w, "my-device.2.control") IsNot Nothing AndAlso
                    FindByAutomationId(w, "my-device.2.remove") IsNot Nothing
        Dim textOk = r1Name.Contains("AlphaPC", StringComparison.Ordinal) AndAlso
                     r1Name.Contains("Fast Media Sorter", StringComparison.Ordinal) AndAlso
                     r1Name.Contains("Online", StringComparison.Ordinal) AndAlso
                     r2Name.Contains("BetaPhone", StringComparison.Ordinal) AndAlso
                     r2Name.Contains("FastMediaSorter", StringComparison.Ordinal) AndAlso
                     r2Name.Contains("Last seen", StringComparison.Ordinal)
        Dim noRefresh = FindDescendants(Of Button)(w).All(Function(b)
                                                              Dim txt = If(TryCast(b.Content, String), "")
                                                              Return txt.IndexOf("Refresh", StringComparison.OrdinalIgnoreCase) < 0
                                                          End Function)

        ' Live update without pressing Refresh: BetaPhone comes online and a third member joins.
        ops.Devices(1) = Peer("d-beta", "BetaPhone", "fms-android", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)
        ops.Devices.Add(Peer("d-gamma", "GammaTab", "streamsplayer-android", "online", ExchangeKitMyDeviceStatus.LinkedMember, True))
        ops.RaiseChanged()
        Flush()
        Dim waited = Stopwatch.StartNew()
        While w.LinkedRowCount < 3 AndAlso waited.ElapsedMilliseconds < 1500
            Flush()
            Thread.Sleep(10)
        End While
        Dim liveOk = w.LinkedRowCount = 3 AndAlso FindByAutomationId(w, "my-device.3") IsNot Nothing
        w.Close()

        ' Multiple programs on one computer group into one card; offline without SeenAt says Offline (never current time).
        Dim opsGrouped As New FakeMyDevicesOps() With {
            .SignedIn = True,
            .CircleActive = True,
            .NowUtc = New DateTimeOffset(2026, 12, 29, 14, 30, 0, TimeSpan.Zero),
            .Devices = New List(Of ExchangeCircleDeviceInfo) From {
                Peer("h-1", "HW11 (CyrFlip)", "cyrflip-windows", "online", ExchangeKitMyDeviceStatus.LinkedMember, True),
                Peer("h-2", "HW11 (STREAMS Player)", "streamsplayer-windows", "online", ExchangeKitMyDeviceStatus.LinkedMember, True),
                Peer("h-3", "HW11 (FMS Viewer)", "fms-windows", "offline", ExchangeKitMyDeviceStatus.LinkedMember, True),
                Peer("m-1", "MARK", "cyrflip-windows", "offline", ExchangeKitMyDeviceStatus.LinkedMember, True)
            }
        }
        Dim wGrp As New MyDevicesWindow(store, "en", AddressOf TestRole, opsGrouped)
        wGrp.RefreshNowAsync().GetAwaiter().GetResult()
        Dim grp1 = FindByAutomationId(wGrp, "my-devices-group.1")
        Dim grp2 = FindByAutomationId(wGrp, "my-devices-group.2")
        Dim offlineRow = FindByAutomationId(wGrp, "my-device.3")
        Dim offlineName = If(offlineRow Is Nothing, "", AutomationProperties.GetName(offlineRow))
        Dim markRow = FindByAutomationId(wGrp, "my-device.4")
        Dim markName = If(markRow Is Nothing, "", AutomationProperties.GetName(markRow))
        Dim groupedOk = wGrp.LinkedGroupCount = 2 AndAlso wGrp.LinkedRowCount = 4 AndAlso
                        grp1 IsNot Nothing AndAlso grp2 IsNot Nothing AndAlso
                        AutomationProperties.GetName(grp1).StartsWith("HW11,", StringComparison.Ordinal) AndAlso
                        AutomationProperties.GetName(grp2).StartsWith("MARK,", StringComparison.Ordinal) AndAlso
                        offlineName.Contains(ExchangeTexts.T("exch.offline", "en"), StringComparison.Ordinal) AndAlso
                        Not offlineName.Contains("Last seen", StringComparison.Ordinal) AndAlso
                        markName.Contains(ExchangeTexts.T("exch.offline", "en"), StringComparison.Ordinal) AndAlso
                        Not markName.Contains("Last seen", StringComparison.Ordinal)
        wGrp.Close()

        Check("mydev:rows-ids-presence-and-live-updates",
              idsOk AndAlso textOk AndAlso noRefresh AndAlso liveOk AndAlso groupedOk,
              $"ids={idsOk} text={textOk} noRefresh={noRefresh} live={liveOk} grouped={groupedOk} rows={w.LinkedRowCount} grps={wGrp.LinkedGroupCount}")
    End Sub

    Private Sub CheckOpenFilesControlAndRecentLog(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "mydev-actions-settings"))
        Dim ops As New FakeMyDevicesOps() With {
            .SignedIn = True,
            .CircleActive = True,
            .Devices = New List(Of ExchangeCircleDeviceInfo) From {
                Peer("d-one", "OneBox", "fms-windows", "online", ExchangeKitMyDeviceStatus.LinkedMember, True, canReceiveFiles:=False),
                Peer("d-two", "TwoBox", "fms-android", "online", ExchangeKitMyDeviceStatus.LinkedMember, True, canReceiveFiles:=True),
                Peer("d-zero", "ZeroBox", "cyrflip-windows", "online", ExchangeKitMyDeviceStatus.LinkedMember, True, canReceiveFiles:=True)
            },
            .Folders = New List(Of DeviceFolder) From {
                Folder("r-single", "d-one", "Photos"),
                Folder("r-a", "d-two", "C"),
                Folder("r-b", "d-two", "D")
            },
            .RecentLog = New List(Of String) From {"2026-12-27 OneBox - status: done", "2026-12-27 TwoBox - version: done"}
        }
        Dim w As New MyDevicesWindow(store, "en", AddressOf TestRole, ops)
        w.RefreshNowAsync().GetAwaiter().GetResult()

        ' Order (online, alphabetical): OneBox (1), TwoBox (2), ZeroBox (3).
        Dim open1 = TryCast(FindByAutomationId(w, "my-device.1.open-files"), Button)
        Dim open2 = TryCast(FindByAutomationId(w, "my-device.2.open-files"), Button)
        Dim open3 = TryCast(FindByAutomationId(w, "my-device.3.open-files"), Button)
        Dim ctrl2 = TryCast(FindByAutomationId(w, "my-device.2.control"), Button)
        If open1 IsNot Nothing Then Click(open1)
        Dim singleOk = ops.OpenedFilesDeviceId = "d-one" AndAlso ops.OpenedFilesTarget = DevicePlace.PathOf("r-single")
        If open2 IsNot Nothing Then Click(open2)
        Dim multiOk = ops.OpenedFilesDeviceId = "d-two" AndAlso ops.OpenedFilesTarget = DevicePlace.ListPath("d-two")
        Dim zeroOmitted = open3 Is Nothing
        If ctrl2 IsNot Nothing Then Click(ctrl2)
        Dim controlOk = ops.OpenedControlDeviceId = "d-two"

        ' Recent requests log toggle (T5 read-only, no Clear button).
        Click(w.LogToggleButton)
        Dim openLogBtn = TryCast(FindByAutomationId(w, "open-log"), Button)
        If openLogBtn IsNot Nothing Then Click(openLogBtn)
        Dim noClear = FindDescendants(Of Button)(w).All(Function(b)
                                                            Dim txt = If(TryCast(b.Content, String), "")
                                                            Return txt.IndexOf("Clear", StringComparison.OrdinalIgnoreCase) < 0
                                                        End Function)
        Dim logOk = w.IsLogVisible AndAlso w.RecentLogLines.Count = 2 AndAlso
                    w.RecentLogLines(0).Contains("OneBox", StringComparison.Ordinal) AndAlso
                    ops.FullLogOpens = 1 AndAlso noClear
        w.Close()

        Check("mydev:open-files-control-and-recent-log",
              singleOk AndAlso multiOk AndAlso zeroOmitted AndAlso controlOk AndAlso logOk,
              $"single={singleOk} multi={multiOk} zero={zeroOmitted} ctrl={controlOk} log={logOk}")
    End Sub

    Private Sub CheckRemoveConfirmRotateAndAccountGuards(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "mydev-remove-settings"))
        Dim target = Peer("d-drop", "DropPhone", "fms-android", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)

        ' 1. Cancel -> 0 facade calls.
        Dim opsCancel As New FakeMyDevicesOps() With {.Devices = New List(Of ExchangeCircleDeviceInfo) From {target}, .ConfirmResult = False}
        Dim wCancel As New MyDevicesWindow(store, "en", AddressOf TestRole, opsCancel)
        wCancel.RefreshNowAsync().GetAwaiter().GetResult()
        Dim cancelled = wCancel.RemoveMemberAsync("e1", "c1", target).GetAwaiter().GetResult()
        Dim cancelOk = Not cancelled AndAlso opsCancel.ConfirmCalls = 1 AndAlso opsCancel.RemoveCalls.Count = 0
        wCancel.Close()

        ' 2. Confirm -> 1 call, rotated, disappeared after refresh.
        Dim opsOk As New FakeMyDevicesOps() With {.Devices = New List(Of ExchangeCircleDeviceInfo) From {target}, .ConfirmResult = True}
        Dim wOk As New MyDevicesWindow(store, "en", AddressOf TestRole, opsOk)
        wOk.RefreshNowAsync().GetAwaiter().GetResult()
        Dim removed = wOk.RemoveMemberAsync("e1", "c1", target).GetAwaiter().GetResult()
        Dim removeOk = removed AndAlso opsOk.ConfirmCalls = 1 AndAlso opsOk.RemoveCalls.Count = 1 AndAlso
                       opsOk.RemoveCalls(0) = "e1|c1|d-drop" AndAlso wOk.LinkedRowCount = 0 AndAlso opsOk.CircleEpoch = 2UI AndAlso
                       wOk.StatusText = "DropPhone was removed from your devices." AndAlso wOk.StatusElementId = "my-devices-removed-done"
        wOk.Close()

        ' 3. Refusal -> localized secret-free failure text, never reports success.
        Dim opsFail As New FakeMyDevicesOps() With {
            .Devices = New List(Of ExchangeCircleDeviceInfo) From {target},
            .ConfirmResult = True,
            .RemoveReplyFactory = Function(e, c, d) ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.RevokeFailed, "TOP-SECRET-TOKEN")
        }
        Dim wFail As New MyDevicesWindow(store, "en", AddressOf TestRole, opsFail)
        wFail.RefreshNowAsync().GetAwaiter().GetResult()
        Dim failed = wFail.RemoveMemberAsync("e1", "c1", target).GetAwaiter().GetResult()
        Dim failOk = Not failed AndAlso wFail.StatusText.Contains("DropPhone", StringComparison.Ordinal) AndAlso
                     Not wFail.StatusText.Contains("TOP-SECRET-TOKEN", StringComparison.Ordinal) AndAlso
                     wFail.LinkedRowCount = 1 AndAlso wFail.StatusElementId = ""
        wFail.Close()

        ' 4. Account change during confirmation -> 0 removal calls on replacement account.
        Dim opsSwap As New FakeMyDevicesOps() With {.Devices = New List(Of ExchangeCircleDeviceInfo) From {target}, .ConfirmResult = True}
        opsSwap.OnConfirm = Sub()
                                opsSwap.EntryId = "e2"
                                opsSwap.CircleId = "c2"
                            End Sub
        Dim wSwap As New MyDevicesWindow(store, "en", AddressOf TestRole, opsSwap)
        wSwap.RefreshNowAsync().GetAwaiter().GetResult()
        Dim swapped = wSwap.RemoveMemberAsync("e1", "c1", target).GetAwaiter().GetResult()
        Dim swapOk = Not swapped AndAlso opsSwap.RemoveCalls.Count = 0 AndAlso
                     wSwap.StatusText.Contains("DropPhone", StringComparison.Ordinal)
        wSwap.Close()

        ' 5. Facade RemoveCircleMemberForEntryAsync refuses mismatched entry or circle id.
        Dim ports As New FakeFacadePorts()
        Using facade As New ExchangeCircleFacade(ports)
            Dim wrongEntry = facade.RemoveCircleMemberForEntryAsync("d-1", "e-old", "c1").GetAwaiter().GetResult()
            Dim wrongCircle = facade.RemoveCircleMemberForEntryAsync("d-1", "e1", "c-old").GetAwaiter().GetResult()
            Dim goodCall = facade.RemoveCircleMemberForEntryAsync("d-1", "e1", "c1").GetAwaiter().GetResult()
            Dim facadeOk = Not wrongEntry.Succeeded AndAlso wrongEntry.RefusalReason = "entry-changed" AndAlso
                           Not wrongCircle.Succeeded AndAlso wrongCircle.RefusalReason = "circle-changed" AndAlso
                           goodCall.Succeeded AndAlso ports.RemoveCalls.Count = 1 AndAlso ports.RemoveCalls(0) = "e1|d-1"

            Check("mydev:remove-confirm-rotate-and-account-guards",
                  cancelOk AndAlso removeOk AndAlso failOk AndAlso swapOk AndAlso facadeOk,
                  $"cancel={cancelOk} ok={removeOk} fail={failOk} swap={swapOk} facade={facadeOk}")
        End Using
    End Sub

    Private Sub CheckMainWindowJoinNotices(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "mydev-notice-settings"))
        Dim win As New CommanderWindow(store)
        Try
            Dim d1 = Peer("d-1", "Desk", "fms-windows", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)
            Dim d2 = Peer("d-2", "Phone", "fms-android", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)
            Dim d3 = Peer("d-3", "Tablet", "fms-android", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)
            Dim d4 = Peer("d-4", "Laptop", "cyrflip-windows", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)

            ' First valid read with existing member -> silence.
            win.ObserveJoinNotice(MakeRead("e1", "c1", True, True, {d1}), "e1")
            Dim firstSilent = win.CircleNoticeBarControl.Visibility = Visibility.Collapsed

            ' One device added -> single notice with Remove.
            win.ObserveJoinNotice(MakeRead("e1", "c1", True, True, {d1, d2}), "e1")
            Dim oneShown = win.CircleNoticeBarControl.Visibility = Visibility.Visible AndAlso
                           AutomationProperties.GetAutomationId(win.CircleNoticeTextControl) = "notice-device-added" AndAlso
                           win.CircleNoticeTextControl.Text.Contains("Phone", StringComparison.Ordinal) AndAlso
                           AutomationProperties.GetAutomationId(win.CircleNoticeRemoveButton) = "notice-device-added-remove"

            ' Failed/unreachable read keeps baseline; reconnect with same members shows no new notice.
            win.ObserveJoinNotice(MakeRead("e1", "c1", True, True, Array.Empty(Of ExchangeCircleDeviceInfo)(), unreachable:=True), "e1")
            win.DismissCircleNotice()
            win.ObserveJoinNotice(MakeRead("e1", "c1", True, True, {d1, d2}), "e1")
            Dim reconnectSilent = win.CircleNoticeBarControl.Visibility = Visibility.Collapsed

            ' Burst of two added together -> one coalesced notice.
            win.ObserveJoinNotice(MakeRead("e1", "c1", True, True, {d1, d2, d3, d4}), "e1")
            Dim burstShown = win.CircleNoticeBarControl.Visibility = Visibility.Visible AndAlso
                             AutomationProperties.GetAutomationId(win.CircleNoticeTextControl) = "notice-devices-added" AndAlso
                             win.CircleNoticeTextControl.Text.Contains("2", StringComparison.Ordinal) AndAlso
                             AutomationProperties.GetAutomationId(win.CircleNoticeRemoveButton) = "notice-devices-added-show" AndAlso
                             AutomationProperties.GetName(win.CircleNoticeRemoveButton) = PersonalTexts.T("notice-devices-added-show", win.LanguageCode)

            ' Late result from old entry ignored.
            win.ObserveJoinNotice(MakeRead("e-old", "c-old", True, True, {d1}, stale:=False), "e1")
            Dim lateIgnored = win.CircleNoticeBarControl.Visibility = Visibility.Visible

            ' Different account first read -> old notice dismissed and silent on new account.
            win.ObserveJoinNotice(MakeRead("e2", "c2", True, True, {d1, d2}), "e2")
            Dim newAccountSilent = win.CircleNoticeBarControl.Visibility = Visibility.Collapsed

            ' Notice Remove clicked after account switch -> 0 removal calls on replacement account.
            win.ObserveJoinNotice(MakeRead("e2", "c2", True, True, {d1, d2, d3}), "e2")
            Dim opsSwapped As New FakeMyDevicesOps() With {.EntryId = "e3", .CircleId = "c3", .ConfirmResult = True}
            Dim blockedOnSwap = Not win.InvokeCircleNoticeRemoveAsync(opsSwapped).GetAwaiter().GetResult() AndAlso
                                opsSwapped.RemoveCalls.Count = 0 AndAlso
                                win.CircleNoticeBarControl.Visibility = Visibility.Collapsed

            ' Valid notice Remove -> confirms once and removes bound to original entry/circle.
            win.ObserveJoinNotice(MakeRead("e4", "c4", True, True, {d1}), "e4")
            win.ObserveJoinNotice(MakeRead("e4", "c4", True, True, {d1, d2}), "e4")
            Dim opsValid As New FakeMyDevicesOps() With {.EntryId = "e4", .CircleId = "c4", .ConfirmResult = True, .Devices = New List(Of ExchangeCircleDeviceInfo) From {d1, d2}}
            Dim validRemoved = win.InvokeCircleNoticeRemoveAsync(opsValid).GetAwaiter().GetResult() AndAlso
                               opsValid.ConfirmCalls = 1 AndAlso opsValid.RemoveCalls.Count = 1 AndAlso
                               opsValid.RemoveCalls(0) = "e4|c4|d-2" AndAlso
                               win.CircleNoticeBarControl.Visibility = Visibility.Collapsed AndAlso
                               win.ActiveHost.InfoText.Text = MyDevicesModel.RemovedDoneText("Phone", win.LanguageCode)

            Check("mydev:main-window-join-notices",
                  firstSilent AndAlso oneShown AndAlso reconnectSilent AndAlso burstShown AndAlso
                  lateIgnored AndAlso newAccountSilent AndAlso blockedOnSwap AndAlso validRemoved,
                  $"first={firstSilent} one={oneShown} reconn={reconnectSilent} burst={burstShown} late={lateIgnored} acct={newAccountSilent} swap={blockedOnSwap} valid={validRemoved}")
        Finally
            MyDevicesWindow.ActiveInstance?.Close()
            win.Close()
        End Try
    End Sub

    Private Sub CheckTextsFiveLanguages()
        Dim keys = {
            "exch.mydev.loading", "exch.mydev.unlinkedHeading", "exch.mydev.unlinkedNote", "exch.mydev.keyChanged",
            "exch.mydev.remove.failed",
            "exch.mydev.remove.accountChanged", "exch.mydev.remove.noRotate", "exch.mydev.removing",
            "exch.mydev.notice.dismiss"
        }
        Dim bad As New List(Of String)()
        For Each key In keys
            For Each lang In SharedPrefs.Languages
                Dim t = ExchangeTexts.T(key, lang)
                If String.IsNullOrWhiteSpace(t) OrElse t = key OrElse
                   t.Contains("...", StringComparison.Ordinal) OrElse
                   t.Contains(ChrW(&H2014)) OrElse t.Contains(ChrW(&H2013)) Then
                    bad.Add(lang & ":" & key)
                End If
            Next
        Next
        Dim personalCount = PersonalTexts.Keys.Count()
        Dim missingAll = ExchangeTexts.Missing().Count
        Check("mydev:texts-five-languages", bad.Count = 0 AndAlso missingAll = 0 AndAlso personalCount = 47,
              $"bad={String.Join(",", bad.Take(5))} missing={missingAll} personal={personalCount}")
    End Sub

    Private Sub CheckBehindRelinkW38AndR53(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "mydev-w38-settings"))
        Dim behindHealth As New ExchangeCircleHealthInfo With {
            .EntryId = "e1", .IsCircleActive = True, .IsBehind = True, .ShowRelinkNote = True,
            .MayGiveSecret = False, .LocalEpoch = 1UI, .HighestPeerEpoch = 2UI, .VerifiedPeersAtLocalEpoch = 0
        }
        Dim aheadHealth As New ExchangeCircleHealthInfo With {
            .EntryId = "e1", .IsCircleActive = True, .IsBehind = False, .ShowRelinkNote = False,
            .MayGiveSecret = True, .LocalEpoch = 2UI, .HighestPeerEpoch = 1UI, .VerifiedPeersAtLocalEpoch = 0
        }

        ' 1. W38 in MyDevicesWindow while behind.
        Dim opsBehind As New FakeMyDevicesOps() With {.SignedIn = True, .CircleActive = True, .Health = behindHealth}
        Dim wBehind As New MyDevicesWindow(store, "en", AddressOf TestRole, opsBehind)
        wBehind.RefreshNowAsync().GetAwaiter().GetResult()
        Click(wBehind.RelinkButton)
        Dim w38WinOk = wBehind.RelinkPanel.Visibility = Visibility.Visible AndAlso
                       AutomationProperties.GetAutomationId(wBehind.RelinkNoteControl) = "my-devices-relink-note" AndAlso
                       wBehind.RelinkNoteControl.Text = PersonalTexts.T("my-devices-relink-note", "en") AndAlso
                       AutomationProperties.GetAutomationId(wBehind.RelinkButton) = "my-devices-relink" AndAlso
                       CStr(wBehind.RelinkButton.Content) = PersonalTexts.T("my-devices-relink", "en") AndAlso
                       wBehind.EmptyTextControl.Visibility = Visibility.Collapsed AndAlso
                       wBehind.AddButton.Visibility = Visibility.Collapsed AndAlso
                       opsBehind.LinkOpens = 1 AndAlso opsBehind.LastLinkForceJoinOnly
        wBehind.Close()

        ' 2. W38 in CommanderWindow Devices menu (flat and submenu).
        Dim win As New CommanderWindow(store)
        Dim menuOk = False
        Try
            win.ExchangeStateForTest = ExchangeState.SignedIn
            win.CircleHealthForTest = behindHealth
            Dim flatBehind = win.ExchangeMenuItems(win.LeftHost).OfType(Of MenuItem)().Select(Function(m) AutomationProperties.GetAutomationId(m)).ToList()
            Dim subBehindMenu As New ContextMenu()
            win.PopulateExchangeSubmenu(subBehindMenu.Items, win.LeftHost, 10)
            Dim subBehind = subBehindMenu.Items.OfType(Of MenuItem)().Select(Function(m) AutomationProperties.GetAutomationId(m)).ToList()
            Dim behindMenusOk = flatBehind.Contains("my-devices-relink-note") AndAlso flatBehind.Contains("my-devices-relink") AndAlso Not flatBehind.Contains("my-devices-add") AndAlso
                                subBehind.Contains("my-devices-relink-note") AndAlso subBehind.Contains("my-devices-relink") AndAlso Not subBehind.Contains("my-devices-add")

            win.CircleHealthForTest = aheadHealth
            Dim flatAhead = win.ExchangeMenuItems(win.LeftHost).OfType(Of MenuItem)().Select(Function(m) AutomationProperties.GetAutomationId(m)).ToList()
            Dim subAheadMenu As New ContextMenu()
            win.PopulateExchangeSubmenu(subAheadMenu.Items, win.LeftHost, 10)
            Dim subAhead = subAheadMenu.Items.OfType(Of MenuItem)().Select(Function(m) AutomationProperties.GetAutomationId(m)).ToList()
            Dim aheadMenusOk = flatAhead.Contains("my-devices-add") AndAlso Not flatAhead.Contains("my-devices-relink-note") AndAlso Not flatAhead.Contains("my-devices-relink") AndAlso
                               subAhead.Contains("my-devices-add") AndAlso Not subAhead.Contains("my-devices-relink-note") AndAlso Not subAhead.Contains("my-devices-relink")
            menuOk = behindMenusOk AndAlso aheadMenusOk
        Finally
            win.CircleHealthForTest = Nothing
            win.ExchangeStateForTest = Nothing
            win.Close()
        End Try

        ' 3. R50 current ahead peer in MyDevicesWindow shows no relink note and keeps Add visible.
        Dim opsAhead As New FakeMyDevicesOps() With {.SignedIn = True, .CircleActive = True, .CircleEpoch = 2UI, .Health = aheadHealth}
        Dim wAhead As New MyDevicesWindow(store, "en", AddressOf TestRole, opsAhead)
        wAhead.RefreshNowAsync().GetAwaiter().GetResult()
        Dim aheadWinOk = wAhead.RelinkPanel.Visibility = Visibility.Collapsed AndAlso wAhead.AddButton.Visibility = Visibility.Visible
        wAhead.Close()

        ' 4. R52 revoke-only removal while behind does not rotate epoch.
        Dim dropTarget = Peer("d-drop", "DropPC", "fms-windows", "online", ExchangeKitMyDeviceStatus.LinkedMember, True)
        Dim opsRevoke As New FakeMyDevicesOps() With {
            .SignedIn = True, .CircleActive = True, .CircleEpoch = 1UI, .Health = behindHealth,
            .Devices = New List(Of ExchangeCircleDeviceInfo) From {dropTarget},
            .ConfirmResult = True
        }
        opsRevoke.RemoveReplyFactory = Function(e, c, d)
                                           opsRevoke.Devices.RemoveAll(Function(x) x.DeviceId = d)
                                           Return New ExchangeCircleRotationReply With {.Outcome = ExchangeKitCircleOutcome.Ok, .NewEpoch = 1UI, .RecipientCount = 0, .Rotated = False}
                                       End Function
        Dim wRevoke As New MyDevicesWindow(store, "en", AddressOf TestRole, opsRevoke)
        wRevoke.RefreshNowAsync().GetAwaiter().GetResult()
        Dim revokeOk = wRevoke.RemoveMemberAsync("e1", "c1", dropTarget).GetAwaiter().GetResult() AndAlso
                       opsRevoke.CircleEpoch = 1UI AndAlso wRevoke.LinkedRowCount = 0
        wRevoke.Close()

        ' 5. R53 consumer leg: UpdateNeeded peer shows my-devices-update-device and no relink note.
        Dim oldPeer = Peer("d-old", "OldPC", "fms-windows", "online", ExchangeKitMyDeviceStatus.UpdateNeeded, False, True)
        Dim opsR53 As New FakeMyDevicesOps() With {
            .SignedIn = True, .CircleActive = True, .CircleEpoch = 1UI, .Health = aheadHealth,
            .Devices = New List(Of ExchangeCircleDeviceInfo) From {oldPeer}
        }
        Dim wR53 As New MyDevicesWindow(store, "en", AddressOf TestRole, opsR53)
        wR53.RefreshNowAsync().GetAwaiter().GetResult()
        Dim updNode = TryCast(FindByAutomationId(wR53, "my-devices-update-device"), TextBlock)
        Dim r53Ok = updNode IsNot Nothing AndAlso updNode.Text = PersonalTexts.T("my-devices-update-device", "en") AndAlso
                    wR53.RelinkPanel.Visibility = Visibility.Collapsed AndAlso wR53.LinkedRowCount = 0 AndAlso
                    FindByAutomationId(wR53, "my-device.1") Is Nothing
        wR53.Close()

        Check("mydev:behind-relink-w38-and-r53", w38WinOk AndAlso menuOk AndAlso aheadWinOk AndAlso revokeOk AndAlso r53Ok,
              $"w38={w38WinOk} menu={menuOk} ahead={aheadWinOk} revoke={revokeOk} r53={r53Ok}")
    End Sub

    Private Sub Click(button As Button)
        button.RaiseEvent(New RoutedEventArgs(Button.ClickEvent))
    End Sub

    Private Function FindByAutomationId(node As DependencyObject, id As String) As FrameworkElement
        If node Is Nothing Then Return Nothing
        Dim fe = TryCast(node, FrameworkElement)
        If fe IsNot Nothing AndAlso String.Equals(AutomationProperties.GetAutomationId(fe), id, StringComparison.Ordinal) Then
            Return fe
        End If
        For Each child In LogicalTreeHelper.GetChildren(node)
            Dim dep = TryCast(child, DependencyObject)
            If dep Is Nothing Then Continue For
            Dim found = FindByAutomationId(dep, id)
            If found IsNot Nothing Then Return found
        Next
        Return Nothing
    End Function

    Private Function FindDescendants(Of T As DependencyObject)(node As DependencyObject) As List(Of T)
        Dim list As New List(Of T)()
        CollectDescendants(node, list)
        Return list
    End Function

    Private Sub CollectDescendants(Of T As DependencyObject)(node As DependencyObject, found As List(Of T))
        If node Is Nothing Then Return
        Dim match = TryCast(node, T)
        If match IsNot Nothing Then found.Add(match)
        For Each child In LogicalTreeHelper.GetChildren(node)
            Dim dep = TryCast(child, DependencyObject)
            If dep IsNot Nothing Then CollectDescendants(dep, found)
        Next
    End Sub

End Module
