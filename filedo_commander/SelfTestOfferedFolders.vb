Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives
Imports System.Windows.Threading
Imports Sza.UiKit.Model

' Headless self-test suite for FILEDO-1657: "What is open to my devices" window (offered-screen),
' My devices & Settings entries, Share Manager hand-over, and Personal-mode publish redirect.
' Runs via --selftest offered-folders and as part of SelfTestExchange. Zero real workers, zero
' network calls, zero real registry writes, zero visible windows.
Friend Module SelfTestOfferedFolders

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

    Private NotInheritable Class FakeOfferedOps
        Implements IOfferedFoldersOperations

        Public EntryId As String = "e1"
        Public PersonalActive As Boolean = True
        Public ShareManagerInstalled As Boolean
        Public StateKind As OfferedStateKind = OfferedStateKind.Untouched
        Public StartedFromPreLink As Boolean
        Public Warning As String = ""
        Public Entries As New List(Of OfferedEntry)()
        Public PendingDrives As New List(Of OfferedDriveInfo)()
        Public AvailableDrives As New List(Of OfferedDriveInfo)()

        Public WriteCalls As Integer
        Public AddDriveCalls As New List(Of String)()
        Public AddFolderCalls As New List(Of String)()
        Public RenameCalls As New List(Of String)()
        Public ReadOnlyCalls As New List(Of String)()
        Public RemoveCalls As New List(Of String)()
        Public AddAllDrivesCalls As Integer
        Public ShowAllDrivesCalls As Integer
        Public HandOverCalls As Integer
        Public Disposed As Integer
        Public FolderPickAnswer As String = ""
        Public RenameAnswer As String = ""
        Public NextRefusal As OfferedEditResult

        Public Event Changed As EventHandler Implements IOfferedFoldersOperations.Changed

        Public Sub RaiseChanged()
            RaiseEvent Changed(Me, EventArgs.Empty)
        End Sub

        Public ReadOnly Property Producer As OfferedProducer Implements IOfferedFoldersOperations.Producer
            Get
                Return If(ShareManagerInstalled, OfferedProducer.ShareManager, OfferedProducer.Commander)
            End Get
        End Property

        Public Function CurrentEntryId() As String Implements IOfferedFoldersOperations.CurrentEntryId
            Return EntryId
        End Function

        Public Function IsPersonalActive() As Boolean Implements IOfferedFoldersOperations.IsPersonalActive
            Return PersonalActive
        End Function

        Public Function IsShareManagerInstalled() As Boolean Implements IOfferedFoldersOperations.IsShareManagerInstalled
            Return ShareManagerInstalled
        End Function

        Public Function Snapshot(lang As String) As OfferedSnapshot Implements IOfferedFoldersOperations.Snapshot
            Return New OfferedSnapshot With {
                .State = StateKind,
                .Producer = Producer,
                .StartedFromPreLink = StartedFromPreLink,
                .IsPersonalActive = PersonalActive,
                .IsEmpty = Entries.Count = 0,
                .Entries = Entries.Select(Function(e) CloneEntry(e)).ToArray(),
                .PendingNewDrives = PendingDrives.ToArray(),
                .AvailableDrivesToAdd = AvailableDrives.ToArray(),
                .CanAddAllDrives = StateKind = OfferedStateKind.Edited AndAlso AvailableDrives.Count > 0,
                .WarningText = Warning
            }
        End Function

        Public Function AddDriveAsync(driveRoot As String, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.AddDriveAsync
            WriteCalls += 1
            AddDriveCalls.Add(driveRoot)
            If NextRefusal IsNot Nothing Then
                Dim r = NextRefusal
                NextRefusal = Nothing
                Return Task.FromResult(r)
            End If
            StateKind = OfferedStateKind.Edited
            Dim norm = OfferedPathGuard.NormalizePath(driveRoot)
            Entries.Add(New OfferedEntry With {
                .Id = "id-" & norm,
                .Name = norm,
                .HostPath = norm,
                .IsDrive = True,
                .IsOfferedNow = True
            })
            PendingDrives.RemoveAll(Function(d) String.Equals(d.RootPath, norm, StringComparison.OrdinalIgnoreCase))
            AvailableDrives.RemoveAll(Function(d) String.Equals(d.RootPath, norm, StringComparison.OrdinalIgnoreCase))
            Return Task.FromResult(OfferedEditResult.Success("id-" & norm))
        End Function

        Public Function AddFolderAsync(folderPath As String, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.AddFolderAsync
            WriteCalls += 1
            AddFolderCalls.Add(folderPath)
            If NextRefusal IsNot Nothing Then
                Dim r = NextRefusal
                NextRefusal = Nothing
                Return Task.FromResult(r)
            End If
            StateKind = OfferedStateKind.Edited
            Dim name = OfferedFoldersModel.FolderDisplayName(folderPath)
            Entries.Add(New OfferedEntry With {
                .Id = "id-" & name,
                .Name = name,
                .HostPath = folderPath,
                .IsDrive = OfferedPathGuard.IsDriveRoot(folderPath),
                .IsOfferedNow = True
            })
            Return Task.FromResult(OfferedEditResult.Success("id-" & name))
        End Function

        Public Function RenameAsync(idOrPath As String, newName As String, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.RenameAsync
            WriteCalls += 1
            RenameCalls.Add(idOrPath & "=" & newName)
            StateKind = OfferedStateKind.Edited
            Dim entry = Entries.FirstOrDefault(Function(e) String.Equals(e.Id, idOrPath, StringComparison.Ordinal))
            If entry Is Nothing Then Return Task.FromResult(OfferedEditResult.Failed(OfferedPathRefusal.NotFound, "not found"))
            entry.Name = newName
            Return Task.FromResult(OfferedEditResult.Success(entry.Id))
        End Function

        Public Function SetReadOnlyAsync(idOrPath As String, isReadOnly As Boolean, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.SetReadOnlyAsync
            WriteCalls += 1
            ReadOnlyCalls.Add(idOrPath & "=" & isReadOnly.ToString())
            StateKind = OfferedStateKind.Edited
            Dim entry = Entries.FirstOrDefault(Function(e) String.Equals(e.Id, idOrPath, StringComparison.Ordinal))
            If entry Is Nothing Then Return Task.FromResult(OfferedEditResult.Failed(OfferedPathRefusal.NotFound, "not found"))
            entry.IsReadOnly = isReadOnly
            Return Task.FromResult(OfferedEditResult.Success(entry.Id))
        End Function

        Public Function RemoveAsync(idOrPath As String, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.RemoveAsync
            WriteCalls += 1
            RemoveCalls.Add(idOrPath)
            StateKind = OfferedStateKind.Edited
            Dim entry = Entries.FirstOrDefault(Function(e) String.Equals(e.Id, idOrPath, StringComparison.Ordinal))
            If entry IsNot Nothing Then
                Entries.Remove(entry)
                If entry.IsDrive Then AvailableDrives.Add(New OfferedDriveInfo(entry.HostPath, "", DriveType.Fixed))
            End If
            Return Task.FromResult(OfferedEditResult.Success(idOrPath))
        End Function

        Public Function AddAllDrivesAsync(lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.AddAllDrivesAsync
            WriteCalls += 1
            AddAllDrivesCalls += 1
            StateKind = OfferedStateKind.Edited
            For Each d In AvailableDrives.ToArray()
                Entries.Add(New OfferedEntry With {.Id = "id-" & d.RootPath, .Name = d.RootPath, .HostPath = d.RootPath, .IsDrive = True, .IsOfferedNow = True})
            Next
            AvailableDrives.Clear()
            PendingDrives.Clear()
            Return Task.FromResult(OfferedEditResult.Success())
        End Function

        Public Function ShowAllDrivesAgainAsync(lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.ShowAllDrivesAgainAsync
            WriteCalls += 1
            ShowAllDrivesCalls += 1
            StateKind = OfferedStateKind.Untouched
            StartedFromPreLink = False
            PendingDrives.Clear()
            AvailableDrives.Clear()
            Entries = New List(Of OfferedEntry) From {
                New OfferedEntry With {.Id = "drv-c", .Name = "C:\", .HostPath = "C:\", .IsDrive = True, .IsOfferedNow = True},
                New OfferedEntry With {.Id = "drv-d", .Name = "D:\", .HostPath = "D:\", .IsDrive = True, .IsOfferedNow = True}
            }
            Return Task.FromResult(OfferedEditResult.Success())
        End Function

        Public Function PickFolderToAdd(owner As Window, lang As String) As String Implements IOfferedFoldersOperations.PickFolderToAdd
            Return FolderPickAnswer
        End Function

        Public Function PromptRename(owner As Window, currentName As String, lang As String, role As Func(Of String, Brush)) As String Implements IOfferedFoldersOperations.PromptRename
            Return RenameAnswer
        End Function

        Public Sub HandOverToShareManager() Implements IOfferedFoldersOperations.HandOverToShareManager
            HandOverCalls += 1
        End Sub

        Public Sub Dispose() Implements IDisposable.Dispose
            Interlocked.Increment(Disposed)
        End Sub

        Private Shared Function CloneEntry(e As OfferedEntry) As OfferedEntry
            Return New OfferedEntry With {
                .Id = e.Id,
                .Name = e.Name,
                .HostPath = e.HostPath,
                .IsDrive = e.IsDrive,
                .IsReadOnly = e.IsReadOnly,
                .PinProtected = e.PinProtected,
                .ResourceId = e.ResourceId,
                .IsOfferedNow = e.IsOfferedNow,
                .HoldReason = e.HoldReason,
                .HoldDetail = e.HoldDetail
            }
        End Function
    End Class

    Private NotInheritable Class StubMyDevicesOps
        Implements IMyDevicesOperations

        Public PersonalMode As Boolean
        Public OfferedOpens As Integer

        Public Event Changed As EventHandler Implements IMyDevicesOperations.Changed

        Public Function CurrentEntryId() As String Implements IMyDevicesOperations.CurrentEntryId
            Return "e1"
        End Function

        Public Function GetCircleStatus() As ExchangeCircleStatusInfo Implements IMyDevicesOperations.GetCircleStatus
            Return New ExchangeCircleStatusInfo With {.EntryId = "e1", .IsActive = True, .CircleId = "c1", .Epoch = 1UI}
        End Function

        Public Function ListMyDevicesAsync(timeoutMs As Integer, ct As CancellationToken) As Task(Of MyDevicesReadResult) Implements IMyDevicesOperations.ListMyDevicesAsync
            Dim snap = ExchangeCircle.BuildMyDevicesSnapshot(True, GetCircleStatus(), Array.Empty(Of ExchangeCircleDeviceInfo)(), True, False)
            Return Task.FromResult(New MyDevicesReadResult With {.EntryId = "e1", .Snapshot = snap})
        End Function

        Public Function ListOfferedFoldersAsync(entryId As String, ct As CancellationToken) As Task(Of IReadOnlyList(Of DeviceFolder)) Implements IMyDevicesOperations.ListOfferedFoldersAsync
            Return Task.FromResult(Of IReadOnlyList(Of DeviceFolder))(Array.Empty(Of DeviceFolder)())
        End Function

        Public Function RemoveCircleMemberAsync(expectedEntryId As String, expectedCircleId As String, targetDeviceId As String,
                                                timeoutMs As Integer, ct As CancellationToken) As Task(Of ExchangeCircleRotationReply) Implements IMyDevicesOperations.RemoveCircleMemberAsync
            Return Task.FromResult(ExchangeCircleRotationReply.Failed(ExchangeKitCircleOutcome.Cancelled, "unused"))
        End Function

        Public Function ReadRecentRequests(maxLines As Integer) As List(Of String) Implements IMyDevicesOperations.ReadRecentRequests
            Return New List(Of String)()
        End Function

        Public Sub OpenFullLog() Implements IMyDevicesOperations.OpenFullLog
        End Sub

        Public Sub OpenLinkScreen(Optional forceJoinOnly As Boolean = False) Implements IMyDevicesOperations.OpenLinkScreen
        End Sub

        Public Sub OpenPeerFiles(device As ExchangeCircleDeviceInfo, targetPath As String) Implements IMyDevicesOperations.OpenPeerFiles
        End Sub

        Public Sub OpenPeerControl(device As ExchangeCircleDeviceInfo) Implements IMyDevicesOperations.OpenPeerControl
        End Sub

        Public Function IsPersonalMode() As Boolean Implements IMyDevicesOperations.IsPersonalMode
            Return PersonalMode
        End Function

        Public Sub OpenOfferedFolders() Implements IMyDevicesOperations.OpenOfferedFolders
            OfferedOpens += 1
        End Sub

        Public Function ConfirmRemove(device As ExchangeCircleDeviceInfo) As Boolean Implements IMyDevicesOperations.ConfirmRemove
            Return False
        End Function

        Public Function SeenAt(deviceId As String) As DateTimeOffset? Implements IMyDevicesOperations.SeenAt
            Return Nothing
        End Function

        Public Sub NoteSeen(deviceId As String, seenUtc As DateTimeOffset) Implements IMyDevicesOperations.NoteSeen
        End Sub

        Public Function UtcNow() As DateTimeOffset Implements IMyDevicesOperations.UtcNow
            Return DateTimeOffset.UtcNow
        End Function

        Public Sub Dispose() Implements IDisposable.Dispose
        End Sub
    End Class

    Friend Sub Run(root As String)
        Dim savedPersonal = ExchangeCommands.PersonalForTest
        Dim savedLinked = ExchangeCommands.LinkedForTest
        Dim savedMode = ExchangeCommands.AccessModeForTest
        Dim savedLang = SharedPrefs.LanguageOverride
        Try
            SharedPrefs.LanguageOverride = "en"
            CheckEntriesAndSingleInstance(root)
            CheckUntouchedLiveAndNoReset(root)
            CheckSevenSingleCalls(root)
            CheckEditedPendingPreLinkAndEmpty(root)
            CheckRefusalAndWorkerWarning(root)
            CheckShareManagerHandOver(root)
            CheckPublishRedirectAndStrict(root)
            CheckAutoCloseAndTexts(root)
        Finally
            OfferedFoldersWindow.ActiveInstance?.Close()
            MyDevicesWindow.ActiveInstance?.Close()
            ExchangeCommands.PersonalForTest = savedPersonal
            ExchangeCommands.LinkedForTest = savedLinked
            ExchangeCommands.AccessModeForTest = savedMode
            SharedPrefs.LanguageOverride = savedLang
            Flush()
        End Try
    End Sub

    Private Sub CheckEntriesAndSingleInstance(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "offered-entries"))
        Dim w As New CommanderWindow(store) With {.ProgramsInline = True}
        Try
            ExchangeCommands.PersonalForTest = Function() True
            Dim context As New SettingsContext With {.Host = CommanderSettings.KitHost(store), .Window = Function() w}
            Dim page = SettingsPagePanels.BuildDrivesNetwork(context)
            Dim acct = page.Groups.FirstOrDefault(Function(g) g.Id = "panels-account")
            Dim idxMy = If(acct Is Nothing, -1, Array.FindIndex(acct.Rows, Function(r) r.Id = SettingsPagePanels.MyDevicesRowId))
            Dim idxOff = If(acct Is Nothing, -1, Array.FindIndex(acct.Rows, Function(r) r.Id = SettingsPagePanels.OfferedFoldersRowId))
            Dim idxPub = If(acct Is Nothing, -1, Array.FindIndex(acct.Rows, Function(r) r.Id = SettingsPagePanels.PublishRowId))
            Dim offRow = If(idxOff >= 0, acct.Rows(idxOff), Nothing)
            Dim pubRow = If(idxPub >= 0, acct.Rows(idxPub), Nothing)
            Dim settingsOk = idxMy >= 0 AndAlso idxOff = idxMy + 1 AndAlso offRow IsNot Nothing AndAlso
                             offRow.VisibleWhen IsNot Nothing AndAlso offRow.VisibleWhen.Invoke() AndAlso
                             Not CommanderSettingsTransfer.IsShareable(offRow) AndAlso
                             pubRow IsNot Nothing AndAlso pubRow.VisibleWhen IsNot Nothing AndAlso Not pubRow.VisibleWhen.Invoke()

            Dim myOps As New StubMyDevicesOps() With {.PersonalMode = True}
            Dim myWin = MyDevicesWindow.Open(w, store, "en", AddressOf TestRole, myOps)
            myWin.RefreshNowAsync().GetAwaiter().GetResult()
            Dim myBtn = TryCast(FindByAutomationId(myWin, "offered-screen"), Button)
            If myBtn IsNot Nothing Then Click(myBtn)
            Dim myOk = myBtn IsNot Nothing AndAlso myOps.OfferedOpens = 1
            myWin.Close()

            Dim ops1 As New FakeOfferedOps() With {
                .Entries = New List(Of OfferedEntry) From {New OfferedEntry With {.Id = "c", .Name = "C:\", .HostPath = "C:\", .IsDrive = True, .IsOfferedNow = True}}
            }
            Dim ops2 As New FakeOfferedOps()
            Dim win1 = w.OpenOfferedFolders(ops1)
            Dim win2 = w.OpenOfferedFolders(ops2)
            Dim singleOk = win1 IsNot Nothing AndAlso ReferenceEquals(win1, win2) AndAlso
                           AutomationProperties.GetAutomationId(win1) = "offered-screen" AndAlso
                           ops2.Disposed = 1
            win1?.Close()
            Dim zeroWrites = ops1.WriteCalls = 0 AndAlso ops2.WriteCalls = 0

            Check("offered:win-entries-and-single-instance",
                  settingsOk AndAlso myOk AndAlso singleOk AndAlso zeroWrites,
                  $"settings={settingsOk} my={myOk} single={singleOk} zeroWrites={zeroWrites}")
        Finally
            OfferedFoldersWindow.ActiveInstance?.Close()
            MyDevicesWindow.ActiveInstance?.Close()
            w.Close()
        End Try
    End Sub

    Private Sub CheckUntouchedLiveAndNoReset(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "offered-untouched"))
        Dim ops As New FakeOfferedOps() With {
            .StateKind = OfferedStateKind.Untouched,
            .Entries = New List(Of OfferedEntry) From {
                New OfferedEntry With {.Id = "c", .Name = "C:\", .HostPath = "C:\", .IsDrive = True, .IsOfferedNow = True},
                New OfferedEntry With {.Id = "d", .Name = "D:\", .HostPath = "D:\", .IsDrive = True, .IsOfferedNow = True}
            }
        }
        Dim win As New OfferedFoldersWindow(store, "en", AddressOf TestRole, ops)
        Try
            Dim listOk = FindByAutomationId(win, "offered-list") IsNot Nothing AndAlso
                         FindByAutomationId(win, "offered-entry.1") IsNot Nothing AndAlso
                         FindByAutomationId(win, "offered-entry.2") IsNot Nothing AndAlso
                         FindByAutomationId(win, "offered-entry.3") Is Nothing
            Dim noReset = FindByAutomationId(win, "offered-show-all-drives") Is Nothing
            Dim noSaveRefresh = FindDescendants(Of Button)(win).All(
                Function(b)
                    Dim txt = If(TryCast(b.Content, String), "")
                    Return txt <> "Save" AndAlso txt <> "OK" AndAlso txt <> "Apply" AndAlso txt.IndexOf("Refresh", StringComparison.OrdinalIgnoreCase) < 0
                End Function)

            ' Drive plugged in while open -> appears automatically with zero clicks.
            ops.Entries.Add(New OfferedEntry With {.Id = "e", .Name = "E:\ (USB)", .HostPath = "E:\", .IsDrive = True, .IsOfferedNow = True})
            ops.RaiseChanged()
            Flush()
            Dim waited = Stopwatch.StartNew()
            While win.EntryRowCount < 3 AndAlso waited.ElapsedMilliseconds < 1500
                Flush()
                Thread.Sleep(10)
            End While
            Dim liveOk = win.EntryRowCount = 3 AndAlso FindByAutomationId(win, "offered-entry.3") IsNot Nothing AndAlso ops.WriteCalls = 0

            Check("offered:win-untouched-live-and-no-reset",
                  listOk AndAlso noReset AndAlso noSaveRefresh AndAlso liveOk,
                  $"list={listOk} noReset={noReset} noButtons={noSaveRefresh} live={liveOk} rows={win.EntryRowCount}")
        Finally
            win.Close()
        End Try
    End Sub

    Private Sub CheckSevenSingleCalls(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "offered-actions"))
        Dim ops As New FakeOfferedOps() With {
            .StateKind = OfferedStateKind.Edited,
            .Entries = New List(Of OfferedEntry) From {
                New OfferedEntry With {.Id = "id-c", .Name = "System", .HostPath = "C:\", .IsDrive = True, .IsReadOnly = False, .IsOfferedNow = True}
            },
            .AvailableDrives = New List(Of OfferedDriveInfo) From {
                New OfferedDriveInfo("D:\", "Data", DriveType.Fixed),
                New OfferedDriveInfo("E:\", "Backup", DriveType.Fixed)
            },
            .FolderPickAnswer = "D:\Photos",
            .RenameAnswer = "Main System"
        }
        Dim win As New OfferedFoldersWindow(store, "en", AddressOf TestRole, ops)
        Try
            ' 1. Add drive via menu.
            Dim menu = win.BuildAddDriveMenu()
            Dim firstDrive = menu.Items.OfType(Of MenuItem)().FirstOrDefault()
            If firstDrive IsNot Nothing Then firstDrive.RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
            WaitUntil(Function() ops.AddDriveCalls.Count = 1)
            Dim addDriveOk = ops.AddDriveCalls.Count = 1 AndAlso win.EntryRowCount = 2

            ' 2. Add folder via button + picker.
            Click(win.AddFolderButton)
            WaitUntil(Function() ops.AddFolderCalls.Count = 1)
            Dim addFolderOk = ops.AddFolderCalls.Count = 1 AndAlso ops.AddFolderCalls(0) = "D:\Photos" AndAlso win.EntryRowCount = 3

            ' 3. Read only checkbox.
            Dim roBox = TryCast(FindByAutomationId(win, "offered-entry.1.read-only"), CheckBox)
            If roBox IsNot Nothing Then
                roBox.IsChecked = True
                Click(roBox)
            End If
            WaitUntil(Function() ops.ReadOnlyCalls.Count = 1)
            Dim roOk = roBox IsNot Nothing AndAlso ops.ReadOnlyCalls.Count = 1 AndAlso ops.ReadOnlyCalls(0) = "id-c=True"

            ' 4. Rename button.
            Dim renBtn = TryCast(FindByAutomationId(win, "offered-entry.1.rename"), Button)
            If renBtn IsNot Nothing Then Click(renBtn)
            WaitUntil(Function() ops.RenameCalls.Count = 1)
            Dim renamedName = If(FindByAutomationId(win, "offered-entry.1") Is Nothing, "", AutomationProperties.GetName(FindByAutomationId(win, "offered-entry.1")))
            Dim renOk = renBtn IsNot Nothing AndAlso ops.RenameCalls.Count = 1 AndAlso renamedName.Contains("Main System", StringComparison.Ordinal)

            ' 5. Remove button (immediate, no confirmation).
            Dim remBtn = TryCast(FindByAutomationId(win, "offered-entry.2.remove"), Button)
            If remBtn IsNot Nothing Then Click(remBtn)
            WaitUntil(Function() ops.RemoveCalls.Count = 1)
            Dim remOk = remBtn IsNot Nothing AndAlso ops.RemoveCalls.Count = 1 AndAlso win.EntryRowCount = 2

            ' 6. Add all drives.
            Dim addAllBtn = TryCast(FindByAutomationId(win, "offered-add-all-drives"), Button)
            If addAllBtn IsNot Nothing Then Click(addAllBtn)
            WaitUntil(Function() ops.AddAllDrivesCalls = 1)
            Dim addAllOk = addAllBtn IsNot Nothing AndAlso ops.AddAllDrivesCalls = 1 AndAlso win.EntryRowCount = 4

            ' 7. Show all drives again -> returns to Untouched and hides reset button.
            Dim resetBtn = TryCast(FindByAutomationId(win, "offered-show-all-drives"), Button)
            If resetBtn IsNot Nothing Then Click(resetBtn)
            WaitUntil(Function() ops.ShowAllDrivesCalls = 1)
            Dim resetOk = resetBtn IsNot Nothing AndAlso ops.ShowAllDrivesCalls = 1 AndAlso
                          FindByAutomationId(win, "offered-show-all-drives") Is Nothing AndAlso win.EntryRowCount = 2

            Check("offered:win-seven-single-calls",
                  addDriveOk AndAlso addFolderOk AndAlso roOk AndAlso renOk AndAlso remOk AndAlso addAllOk AndAlso resetOk,
                  $"drv={addDriveOk} fld={addFolderOk} ro={roOk} ren={renOk} rem={remOk} all={addAllOk} reset={resetOk}")
        Finally
            win.Close()
        End Try
    End Sub

    Private Sub CheckEditedPendingPreLinkAndEmpty(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "offered-edited"))

        ' Pre-link folder with pending new drive offer.
        Dim ops As New FakeOfferedOps() With {
            .StateKind = OfferedStateKind.Edited,
            .StartedFromPreLink = True,
            .Entries = New List(Of OfferedEntry) From {
                New OfferedEntry With {.Id = "pre-1", .Name = "Photos", .HostPath = "D:\Photos", .IsDrive = False, .PinProtected = True, .IsOfferedNow = True}
            },
            .PendingDrives = New List(Of OfferedDriveInfo) From {
                New OfferedDriveInfo("F:\", "PocketUSB", DriveType.Removable)
            },
            .AvailableDrives = New List(Of OfferedDriveInfo) From {
                New OfferedDriveInfo("C:\", "System", DriveType.Fixed)
            }
        }
        Dim win As New OfferedFoldersWindow(store, "en", AddressOf TestRole, ops)
        Try
            Dim offerBtn = TryCast(FindByAutomationId(win, "offered-new-drive-offer"), Button)
            Dim offerText = TryCast(offerBtn?.Content, TextBlock)?.Text
            Dim preOk = win.EntryRowCount = 1 AndAlso
                        FindByAutomationId(win, "offered-add-all-drives") IsNot Nothing AndAlso
                        offerBtn IsNot Nothing AndAlso
                        Not String.IsNullOrEmpty(offerText) AndAlso
                        offerText.Contains("PocketUSB", StringComparison.Ordinal) AndAlso
                        AutomationProperties.GetName(FindByAutomationId(win, "offered-entry.1")).Contains("PIN kept", StringComparison.Ordinal)
            If offerBtn IsNot Nothing Then Click(offerBtn)
            WaitUntil(Function() ops.AddDriveCalls.Count = 1)
            Dim addedOk = ops.AddDriveCalls.Count = 1 AndAlso ops.AddDriveCalls(0) = "F:\" AndAlso
                          win.EntryRowCount = 2 AndAlso FindByAutomationId(win, "offered-new-drive-offer") Is Nothing

            ' Empty edited list -> shows offered-empty.
            ops.Entries.Clear()
            ops.RaiseChanged()
            WaitUntil(Function() win.EntryRowCount = 0)
            Dim emptyOk = win.EmptyTextControl.Visibility = Visibility.Visible AndAlso
                          AutomationProperties.GetAutomationId(win.EmptyTextControl) = "offered-empty"

            Check("offered:win-edited-pending-prelink-empty",
                  preOk AndAlso addedOk AndAlso emptyOk,
                  $"pre={preOk} added={addedOk} empty={emptyOk}")
        Finally
            win.Close()
        End Try
    End Sub

    Private Sub CheckRefusalAndWorkerWarning(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "offered-refusal"))
        Dim ops As New FakeOfferedOps() With {
            .StateKind = OfferedStateKind.Edited,
            .Warning = ExchangeTexts.T("exch.offered.warn.workerNoBlocked", "en"),
            .Entries = New List(Of OfferedEntry) From {
                New OfferedEntry With {
                    .Id = "held-c", .Name = "C:\", .HostPath = "C:\", .IsDrive = True,
                    .IsOfferedNow = False, .HoldReason = OfferedHoldReason.WorkerLacksBlockedPaths,
                    .HoldDetail = ExchangeTexts.T("exch.offered.refused.workerNoBlocked", "en")
                }
            }
        }
        Dim win As New OfferedFoldersWindow(store, "en", AddressOf TestRole, ops)
        Try
            Dim warnOk = win.WarningText = ExchangeTexts.T("exch.offered.warn.workerNoBlocked", "en")
            Dim refusedMsg = ExchangeTexts.T("exch.offered.refused.secretStore", "en")
            ops.NextRefusal = OfferedEditResult.Failed(OfferedPathRefusal.SecretStore, refusedMsg)
            Dim res = win.RunAddFolderAsync("C:\Secret").GetAwaiter().GetResult()
            Dim refusalOk = res IsNot Nothing AndAlso Not res.Ok AndAlso win.RefusalText = refusedMsg AndAlso win.EntryRowCount = 1

            Dim workerRefusalMsg = ExchangeTexts.T("exch.offered.refused.workerNoBlocked", "en")
            ops.NextRefusal = OfferedEditResult.Failed(OfferedPathRefusal.WorkerLacksBlockedPaths, workerRefusalMsg)
            Dim res2 = win.RunAddDriveAsync("C:\").GetAwaiter().GetResult()
            Dim workerRefusalOk = res2 IsNot Nothing AndAlso Not res2.Ok AndAlso win.RefusalText = workerRefusalMsg AndAlso win.EntryRowCount = 1

            Check("offered:win-refusal-and-worker-warning",
                  warnOk AndAlso refusalOk AndAlso workerRefusalOk,
                  $"warn={warnOk} refusal={refusalOk} worker={workerRefusalOk}")
        Finally
            win.Close()
        End Try
    End Sub

    Private Sub CheckShareManagerHandOver(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "offered-sharemgr"))
        Dim w As New CommanderWindow(store) With {.ProgramsInline = True}
        Dim realHandOff = w.HandOffStart
        Try
            Dim shareProg = ProgramFinder.Known().First(Function(p) p.Key = "sharemanager")
            w.FoundPrograms = New List(Of FoundProgram) From {
                New FoundProgram With {
                    .Program = shareProg,
                    .InUse = New ProgramCopy With {.Path = "C:\Fake\FastMediaSorterCompanion.exe", .Source = CopySource.PathDir, .Callable = True}
                }
            }
            ExchangeCommands.PersonalForTest = Function() True

            Dim launchedMain As New List(Of String)()
            Dim triedArgs As New List(Of String)()
            w.HandOffStart = Sub(info) launchedMain.Add(Path.GetFileName(info.FileName) & "|" & String.Join(" ", info.ArgumentList))

            ' Newer Share Manager accepts show --page offered-folders (returns Nothing = stayed running).
            w.ShareManagerPageLauncherForTest = Function(exe, args)
                                                    triedArgs.Add(String.Join(" ", args))
                                                    Return Nothing
                                                End Function
            Dim resAccepted = w.OpenOfferedFolders()
            Dim acceptedOk = resAccepted Is Nothing AndAlso OfferedFoldersWindow.ActiveInstance Is Nothing AndAlso
                             triedArgs.Count = 1 AndAlso triedArgs(0) = "show --page offered-folders" AndAlso
                             launchedMain.Count = 0

            ' Older Share Manager refuses page (exit 10) -> falls back to main window.
            w.ShareManagerPageLauncherForTest = Function(exe, args)
                                                    triedArgs.Add(String.Join(" ", args))
                                                    Return 10
                                                End Function
            Dim resFallback = w.OpenOfferedFolders()
            Dim fallbackOk = resFallback Is Nothing AndAlso OfferedFoldersWindow.ActiveInstance Is Nothing AndAlso
                             triedArgs.Count = 2 AndAlso launchedMain.Count = 1 AndAlso
                             launchedMain(0) = "FastMediaSorterCompanion.exe|"

            ' Publish action in Personal mode with Share Manager present hands over without adding or opening a window.
            Dim fakeOps As New FakeOfferedOps() With {.PersonalActive = True, .ShareManagerInstalled = True}
            w.OfferedOpsForTest = fakeOps
            Dim folder = Path.Combine(root, "sm-pub")
            Directory.CreateDirectory(folder)
            w.PublishFolderAsync(FolderContext(w, folder)).GetAwaiter().GetResult()
            Dim publishHandOverOk = fakeOps.HandOverCalls = 1 AndAlso fakeOps.AddFolderCalls.Count = 0 AndAlso OfferedFoldersWindow.ActiveInstance Is Nothing

            Check("offered:win-share-manager-handover",
                  acceptedOk AndAlso fallbackOk AndAlso publishHandOverOk,
                  $"accepted={acceptedOk} fallback={fallbackOk} publish={publishHandOverOk}")
        Finally
            w.OfferedOpsForTest = Nothing
            w.ShareManagerPageLauncherForTest = Nothing
            w.HandOffStart = realHandOff
            w.Close()
        End Try
    End Sub

    Private Sub CheckPublishRedirectAndStrict(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "offered-publish"))
        Dim w As New CommanderWindow(store) With {.ProgramsInline = True}
        Try
            Dim folder = Path.Combine(root, "MyPhotos")
            Directory.CreateDirectory(folder)
            Dim warningAsked = 0
            w.PublishWarningForTest = Function()
                                          warningAsked += 1
                                          Return False
                                      End Function

            ' Personal mode without Share Manager: adds folder directly, no warning, no PIN, shows note.
            Dim ops As New FakeOfferedOps() With {.PersonalActive = True, .ShareManagerInstalled = False}
            w.OfferedOpsForTest = ops
            ExchangeCommands.PersonalForTest = Function() True
            w.PublishFolderAsync(FolderContext(w, folder)).GetAwaiter().GetResult()
            Dim noteShown = If(w.ActiveHost?.InfoText?.Text, "")
            Dim redirectOk = ops.AddFolderCalls.Count = 1 AndAlso ops.AddFolderCalls(0) = folder AndAlso
                             warningAsked = 0 AndAlso noteShown.Contains("MyPhotos", StringComparison.Ordinal)

            ' Refused addition shows refusal note without adding.
            Dim refusedMsg = ExchangeTexts.T("exch.offered.refused.secretStore", "en")
            ops.NextRefusal = OfferedEditResult.Failed(OfferedPathRefusal.SecretStore, refusedMsg)
            w.PublishFolderAsync(FolderContext(w, folder)).GetAwaiter().GetResult()
            Dim refusalNoteOk = If(w.ActiveHost?.InfoText?.Text, "") = refusedMsg

            ' Strict mode on a linked PC (CircleActive = True, PersonalMode = False): no offered-screen anywhere.
            w.OfferedOpsForTest = Nothing
            ExchangeCommands.PersonalForTest = Nothing
            ExchangeCommands.LinkedForTest = Function() True
            ExchangeCommands.AccessModeForTest = Function() ExchangeKitAccessMode.Strict
            Dim context As New SettingsContext With {.Host = CommanderSettings.KitHost(store), .Window = Function() w}
            Dim page = SettingsPagePanels.BuildDrivesNetwork(context)
            Dim acct = page.Groups.FirstOrDefault(Function(g) g.Id = "panels-account")
            Dim offRow = acct?.Rows.FirstOrDefault(Function(r) r.Id = SettingsPagePanels.OfferedFoldersRowId)
            Dim pubRow = acct?.Rows.FirstOrDefault(Function(r) r.Id = SettingsPagePanels.PublishRowId)
            Dim strictSettingsOk = offRow IsNot Nothing AndAlso Not offRow.VisibleWhen.Invoke() AndAlso
                                   pubRow IsNot Nothing AndAlso pubRow.VisibleWhen.Invoke()
            Dim myOpsStrict As New StubMyDevicesOps() With {.PersonalMode = False}
            Dim myWinStrict = MyDevicesWindow.Open(w, store, "en", AddressOf TestRole, myOpsStrict)
            myWinStrict.RefreshNowAsync().GetAwaiter().GetResult()
            Dim strictMyOk = FindByAutomationId(myWinStrict, "offered-screen") Is Nothing
            myWinStrict.Close()
            Dim strictOpenBlocked = w.OpenOfferedFolders() Is Nothing AndAlso OfferedFoldersWindow.ActiveInstance Is Nothing

            Check("offered:win-publish-redirect-and-strict",
                  redirectOk AndAlso refusalNoteOk AndAlso strictSettingsOk AndAlso strictMyOk AndAlso strictOpenBlocked,
                  $"redirect={redirectOk} refusal={refusalNoteOk} settings={strictSettingsOk} my={strictMyOk} blocked={strictOpenBlocked}")
        Finally
            w.OfferedOpsForTest = Nothing
            w.PublishWarningForTest = Nothing
            OfferedFoldersWindow.ActiveInstance?.Close()
            MyDevicesWindow.ActiveInstance?.Close()
            w.Close()
        End Try
    End Sub

    Private Sub CheckAutoCloseAndTexts(root As String)
        Dim store As New SettingsStore(Path.Combine(root, "offered-close"))

        Dim opsStrict As New FakeOfferedOps() With {.EntryId = "e1", .PersonalActive = True}
        Dim w1 As New OfferedFoldersWindow(store, "en", AddressOf TestRole, opsStrict)
        opsStrict.PersonalActive = False
        opsStrict.RaiseChanged()
        WaitUntil(Function() w1.IsClosed)
        Dim closedStrict = w1.IsClosed

        Dim opsAcct As New FakeOfferedOps() With {.EntryId = "e1", .PersonalActive = True}
        Dim w2 As New OfferedFoldersWindow(store, "en", AddressOf TestRole, opsAcct)
        opsAcct.EntryId = "e2"
        opsAcct.RaiseChanged()
        WaitUntil(Function() w2.IsClosed)
        Dim closedAcct = w2.IsClosed

        Dim opsSm As New FakeOfferedOps() With {.EntryId = "e1", .PersonalActive = True}
        Dim w3 As New OfferedFoldersWindow(store, "en", AddressOf TestRole, opsSm)
        opsSm.ShareManagerInstalled = True
        opsSm.RaiseChanged()
        WaitUntil(Function() w3.IsClosed)
        Dim closedSm = w3.IsClosed

        Dim offeredKeys = ExchangeTexts.Keys.Where(Function(k) k.StartsWith("exch.offered.", StringComparison.Ordinal)).ToList()
        Dim bad As New List(Of String)()
        For Each key In offeredKeys
            For Each lang In SharedPrefs.Languages
                Dim t = ExchangeTexts.T(key, lang)
                If String.IsNullOrWhiteSpace(t) OrElse t = key OrElse
                   t.Contains("...", StringComparison.Ordinal) OrElse
                   t.Contains(ChrW(&H2014)) OrElse t.Contains(ChrW(&H2013)) OrElse
                   t.IndexOf("paranoid", StringComparison.OrdinalIgnoreCase) >= 0 Then
                    bad.Add(lang & ":" & key)
                End If
            Next
        Next
        Dim textsOk = offeredKeys.Count >= 22 AndAlso bad.Count = 0 AndAlso ExchangeTexts.Missing().Count = 0 AndAlso PersonalTexts.Keys.Count() = 47

        Check("offered:win-auto-close-and-texts",
              closedStrict AndAlso closedAcct AndAlso closedSm AndAlso textsOk,
              $"strict={closedStrict} acct={closedAcct} sm={closedSm} texts={textsOk} keys={offeredKeys.Count} bad={String.Join(",", bad.Take(4))}")
    End Sub

    Private Function FolderContext(w As CommanderWindow, folder As String) As ActionContext
        Dim info As New DirectoryInfo(folder)
        Dim item As New PanelItem(info.Name, 0, info.LastWriteTime, True)
        Return New ActionContext With {
            .Host = w.ActiveHost,
            .Folder = If(info.Parent?.FullName, folder),
            .Items = New List(Of PanelItem) From {item}
        }
    End Function

    Private Sub WaitUntil(cond As Func(Of Boolean))
        Flush()
        Dim sw = Stopwatch.StartNew()
        While Not cond() AndAlso sw.ElapsedMilliseconds < 1500
            Flush()
            Thread.Sleep(10)
        End While
    End Sub

    Private Sub Click(button As ButtonBase)
        button.RaiseEvent(New RoutedEventArgs(ButtonBase.ClickEvent))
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
