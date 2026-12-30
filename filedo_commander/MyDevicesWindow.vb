Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading
Imports System.Windows.Automation
Imports System.Windows.Interop
Imports System.Windows.Threading

' The single-instance, non-modal, resizable "My devices" window (FILEDO-1650,
' DEVICE-EXCHANGE 1.43 section 67, REMOTE-CONTROL 0.29 rules 32 to 36,
' WINDOW.md 0.29 sections 3, 4a, 4b, and 6).
' Changes apply at once (no Save, Apply, OK, or Refresh button). Escape and Close close it.
' Keeps T5 recent requests read-only and reachable directly (no Clear button).
' All removal calls bind to the displayed entry id and circle id; account/circle changes during
' confirmation abort without calling Remove on the replacement account.
Friend NotInheritable Class MyDevicesWindow
    Inherits Window

    Public Const DefaultWindowWidth As Double = 680
    Public Const DefaultWindowHeight As Double = 520
    Public Const MinWindowWidth As Double = 520
    Public Const MinWindowHeight As Double = 380

    Private Shared _instance As MyDevicesWindow

    Private ReadOnly _ops As IMyDevicesOperations
    Private ReadOnly _store As SettingsStore
    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _syncLinkedCache As Boolean

    Private ReadOnly _addButton As Button
    Private ReadOnly _logButton As Button
    Private ReadOnly _offeredRow As WrapPanel
    Private ReadOnly _offeredButton As Button
    Private ReadOnly _serverNoticeText As TextBlock
    Private ReadOnly _upgradeOfferButton As Button
    Private ReadOnly _relinkPanel As Border
    Private ReadOnly _relinkNoteText As TextBlock
    Private ReadOnly _relinkButton As Button
    Private ReadOnly _statusLine As TextBlock
    Private ReadOnly _emptyText As TextBlock
    Private ReadOnly _linkedRowsPanel As StackPanel
    Private ReadOnly _unlinkedSection As StackPanel
    Private ReadOnly _unlinkedRowsPanel As StackPanel
    Private ReadOnly _logPanel As StackPanel
    Private ReadOnly _logLinesPanel As StackPanel
    Private ReadOnly _logEmptyText As TextBlock
    Private ReadOnly _openLogButton As Button
    Private ReadOnly _liveTimer As DispatcherTimer
    Private ReadOnly _opsChangedHandler As EventHandler
    Private ReadOnly _cts As New CancellationTokenSource()

    Private _closed As Boolean
    Private _loadedOnce As Boolean
    Private _refreshGen As Long
    Private _removingDeviceId As String = ""
    Private _displayedEntryId As String = ""
    Private _displayedCircleId As String = ""
    Private _displayedSnapshot As MyDevicesSnapshot = New MyDevicesSnapshot()
    Private _offeredEntryId As String = ""
    Private _offeredFolders As IReadOnlyList(Of DeviceFolder) = Array.Empty(Of DeviceFolder)()
    Private _linkedRowCount As Integer

    Friend Shared ReadOnly Property ActiveInstance As MyDevicesWindow
        Get
            Return _instance
        End Get
    End Property

    ' Single-instance entry point: brings an already-open window to the front instead of creating a second.
    Friend Shared Function Open(owner As Window, store As SettingsStore, lang As String,
                                role As Func(Of String, Brush), ops As IMyDevicesOperations) As MyDevicesWindow
        If ops Is Nothing Then Throw New ArgumentNullException(NameOf(ops))
        Dim ownerHandle = If(owner Is Nothing, IntPtr.Zero, New WindowInteropHelper(owner).Handle)
        Dim headless = CommanderSettings.HeadlessForTest OrElse ownerHandle = IntPtr.Zero
        If _instance IsNot Nothing Then
            If Not headless AndAlso _instance.WindowState = WindowState.Minimized Then _instance.WindowState = WindowState.Normal
            If Not headless Then _instance.Activate()
            Dim unused = _instance.RefreshNowAsync()
            Return _instance
        End If
        Dim win As New MyDevicesWindow(store, lang, role, ops)
        If owner IsNot Nothing Then
            If Not headless Then win.Owner = owner
            win.FontFamily = owner.FontFamily
        End If
        _instance = win
        AddHandler win.Closed, Sub()
                                   If ReferenceEquals(_instance, win) Then _instance = Nothing
                               End Sub
        If Not headless Then win.Show()
        Return win
    End Function

    Friend Sub New(store As SettingsStore, lang As String, role As Func(Of String, Brush), ops As IMyDevicesOperations)
        If ops Is Nothing Then Throw New ArgumentNullException(NameOf(ops))
        _store = store
        _lang = lang
        _role = role
        _ops = ops
        _syncLinkedCache = TypeOf ops Is DefaultMyDevicesOperations

        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        Title = PersonalTexts.T("my-devices", lang)
        AutomationProperties.SetAutomationId(Me, "my-devices")
        AutomationProperties.SetName(Me, Title)
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")
        ResizeMode = ResizeMode.CanResize
        MinWidth = MinWindowWidth
        MinHeight = MinWindowHeight
        Width = DefaultWindowWidth
        Height = DefaultWindowHeight
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        ShowInTaskbar = True

        Dim root As New DockPanel() With {.Margin = New Thickness(12), .LastChildFill = True}

        ' Header: title, Add device, Recent requests, and ? / F1 help (no Refresh button).
        Dim header As New DockPanel() With {.Margin = New Thickness(0, 0, 0, 8)}
        Dim helpButton = CommanderHelp.DialogHelp(Me, CommanderHelpContent.ExternalControl, lang, role)
        DockPanel.SetDock(helpButton, Dock.Right)
        header.Children.Add(helpButton)

        Dim headerActions As New StackPanel() With {.Orientation = Orientation.Horizontal, .VerticalAlignment = VerticalAlignment.Center}
        _addButton = MakeButton(PersonalTexts.T("my-devices-add", lang), "my-devices-add")
        _addButton.Margin = New Thickness(0, 0, 6, 0)
        AddHandler _addButton.Click, Sub() _ops.OpenLinkScreen()
        headerActions.Children.Add(_addButton)

        _logButton = MakeButton(PersonalTexts.T("my-devices-log", lang), "my-devices-log")
        _logButton.Margin = New Thickness(0, 0, 8, 0)
        AddHandler _logButton.Click, Sub() ToggleRecentLog()
        headerActions.Children.Add(_logButton)
        DockPanel.SetDock(headerActions, Dock.Right)
        header.Children.Add(headerActions)

        Dim titleText As New TextBlock() With {
            .Text = Title,
            .FontWeight = FontWeights.SemiBold,
            .FontSize = 15,
            .VerticalAlignment = VerticalAlignment.Center,
            .Foreground = role("TextPrimary"),
            .Margin = New Thickness(0, 0, 12, 0)
        }
        header.Children.Add(titleText)
        DockPanel.SetDock(header, Dock.Top)
        root.Children.Add(header)

        ' Personal-mode entry to "What is open to my devices" (FILEDO-1657); absent in Strict/unlinked.
        _offeredRow = New WrapPanel() With {.Margin = New Thickness(0, 0, 0, 8)}
        _offeredButton = MakeButton(PersonalTexts.T("offered-screen", lang), "offered-screen")
        AddHandler _offeredButton.Click, Sub() _ops.OpenOfferedFolders()
        DockPanel.SetDock(_offeredRow, Dock.Top)
        root.Children.Add(_offeredRow)
        UpdateOfferedButtonVisibility()

        ' Footer: only Close (Escape also closes via IsCancel); no Save/Apply/OK button.
        Dim footer As New DockPanel() With {.Margin = New Thickness(0, 8, 0, 0)}
        Dim closeButton = MakeButton(ExternalControlTexts.T("close", lang), "close")
        closeButton.MinWidth = 84
        closeButton.IsCancel = True
        closeButton.HorizontalAlignment = HorizontalAlignment.Right
        AddHandler closeButton.Click, Sub() Close()
        DockPanel.SetDock(closeButton, Dock.Right)
        footer.Children.Add(closeButton)
        DockPanel.SetDock(footer, Dock.Bottom)
        root.Children.Add(footer)

        ' Scrollable body.
        Dim body As New StackPanel()

        _serverNoticeText = New TextBlock() With {
            .Text = PersonalTexts.T("my-devices-server-update", lang),
            .TextWrapping = TextWrapping.Wrap,
            .Foreground = role("TextPrimary"),
            .Margin = New Thickness(0, 0, 0, 8),
            .Visibility = Visibility.Collapsed
        }
        AutomationProperties.SetAutomationId(_serverNoticeText, "my-devices-server-update")
        AutomationProperties.SetName(_serverNoticeText, _serverNoticeText.Text)
        body.Children.Add(_serverNoticeText)

        Dim offerText = PersonalTexts.T("my-devices-upgrade-offer", lang)
        _upgradeOfferButton = New Button() With {
            .Content = New TextBlock() With {.Text = offerText, .TextWrapping = TextWrapping.Wrap, .Foreground = role("TextPrimary")},
            .HorizontalContentAlignment = HorizontalAlignment.Left,
            .HorizontalAlignment = HorizontalAlignment.Stretch,
            .Padding = New Thickness(10, 6, 10, 6),
            .Margin = New Thickness(0, 0, 0, 8),
            .Background = role("SurfaceSelected"),
            .BorderBrush = role("Border"),
            .BorderThickness = New Thickness(1),
            .Visibility = Visibility.Collapsed
        }
        AutomationProperties.SetAutomationId(_upgradeOfferButton, "my-devices-upgrade-offer")
        AutomationProperties.SetName(_upgradeOfferButton, offerText)
        AddHandler _upgradeOfferButton.Click, Sub() _ops.OpenLinkScreen()
        body.Children.Add(_upgradeOfferButton)

        _relinkPanel = New Border() With {
            .Background = role("SurfaceSelected"),
            .BorderBrush = role("Border"),
            .BorderThickness = New Thickness(1),
            .Padding = New Thickness(10, 8, 10, 8),
            .Margin = New Thickness(0, 0, 0, 8),
            .Visibility = Visibility.Collapsed
        }
        Dim relinkStack As New StackPanel()
        _relinkNoteText = New TextBlock() With {
            .Text = PersonalTexts.T("my-devices-relink-note", lang),
            .TextWrapping = TextWrapping.Wrap,
            .Foreground = role("TextPrimary"),
            .Margin = New Thickness(0, 0, 0, 6)
        }
        AutomationProperties.SetAutomationId(_relinkNoteText, "my-devices-relink-note")
        AutomationProperties.SetName(_relinkNoteText, _relinkNoteText.Text)
        relinkStack.Children.Add(_relinkNoteText)

        _relinkButton = MakeButton(PersonalTexts.T("my-devices-relink", lang), "my-devices-relink")
        _relinkButton.HorizontalAlignment = HorizontalAlignment.Left
        _relinkButton.FontWeight = FontWeights.SemiBold
        _relinkButton.Background = role("Accent")
        _relinkButton.Foreground = role("AccentInk")
        _relinkButton.BorderBrush = role("Accent")
        AddHandler _relinkButton.Click, Sub() _ops.OpenLinkScreen(forceJoinOnly:=True)
        relinkStack.Children.Add(_relinkButton)
        _relinkPanel.Child = relinkStack
        body.Children.Add(_relinkPanel)

        _statusLine = New TextBlock() With {
            .Text = ExchangeTexts.T("exch.mydev.loading", lang),
            .TextWrapping = TextWrapping.Wrap,
            .Foreground = role("TextMuted"),
            .Margin = New Thickness(0, 0, 0, 8)
        }
        AutomationProperties.SetLiveSetting(_statusLine, AutomationLiveSetting.Polite)
        body.Children.Add(_statusLine)

        _emptyText = New TextBlock() With {
            .Text = PersonalTexts.T("my-devices-empty", lang),
            .TextWrapping = TextWrapping.Wrap,
            .Foreground = role("TextPrimary"),
            .Margin = New Thickness(0, 0, 0, 8),
            .Visibility = Visibility.Collapsed
        }
        AutomationProperties.SetAutomationId(_emptyText, "my-devices-empty")
        AutomationProperties.SetName(_emptyText, _emptyText.Text)
        body.Children.Add(_emptyText)

        _linkedRowsPanel = New StackPanel()
        body.Children.Add(_linkedRowsPanel)

        _unlinkedSection = New StackPanel() With {.Margin = New Thickness(0, 12, 0, 0), .Visibility = Visibility.Collapsed}
        AutomationProperties.SetAutomationId(_unlinkedSection, "my-devices-unlinked")
        Dim unlinkedHeading As New TextBlock() With {
            .Text = ExchangeTexts.T("exch.mydev.unlinkedHeading", lang),
            .FontWeight = FontWeights.SemiBold,
            .Foreground = role("TextPrimary"),
            .Margin = New Thickness(0, 0, 0, 6)
        }
        _unlinkedSection.Children.Add(unlinkedHeading)
        _unlinkedRowsPanel = New StackPanel()
        _unlinkedSection.Children.Add(_unlinkedRowsPanel)
        body.Children.Add(_unlinkedSection)

        ' Inline read-only T5 Recent requests panel (no Clear button).
        _logPanel = New StackPanel() With {.Margin = New Thickness(0, 14, 0, 0), .Visibility = Visibility.Collapsed}
        Dim logHeading As New TextBlock() With {
            .Text = PersonalTexts.T("my-devices-log", lang),
            .FontWeight = FontWeights.SemiBold,
            .Foreground = role("TextPrimary"),
            .Margin = New Thickness(0, 0, 0, 6)
        }
        _logPanel.Children.Add(logHeading)
        _logLinesPanel = New StackPanel()
        _logPanel.Children.Add(_logLinesPanel)
        _logEmptyText = New TextBlock() With {
            .Text = ExternalControlTexts.T("t5-empty", lang),
            .TextWrapping = TextWrapping.Wrap,
            .Foreground = role("TextMuted"),
            .Margin = New Thickness(0, 0, 0, 6),
            .Visibility = Visibility.Collapsed
        }
        AutomationProperties.SetAutomationId(_logEmptyText, "t5-empty")
        AutomationProperties.SetName(_logEmptyText, _logEmptyText.Text)
        _logPanel.Children.Add(_logEmptyText)
        _openLogButton = MakeButton(ExternalControlTexts.T("open-log", lang), "open-log")
        _openLogButton.HorizontalAlignment = HorizontalAlignment.Left
        _openLogButton.Margin = New Thickness(0, 4, 0, 0)
        AddHandler _openLogButton.Click, Sub() _ops.OpenFullLog()
        _logPanel.Children.Add(_openLogButton)
        body.Children.Add(_logPanel)

        Dim scroller As New ScrollViewer() With {
            .VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            .HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
            .Background = role("SurfaceWindow"),
            .Content = body
        }
        root.Children.Add(scroller)
        Content = root

        _opsChangedHandler = Sub(s, e)
                                 If _closed Then Return
                                 Dispatcher.BeginInvoke(Sub()
                                                            If _closed Then Return
                                                            Dim unused = RefreshNowAsync()
                                                        End Sub)
                             End Sub
        AddHandler _ops.Changed, _opsChangedHandler

        _liveTimer = New DispatcherTimer(DispatcherPriority.Background, Dispatcher) With {.Interval = TimeSpan.FromSeconds(5)}
        AddHandler _liveTimer.Tick, Sub()
                                        If _closed Then Return
                                        Dim unused = RefreshNowAsync()
                                        If _logPanel.Visibility = Visibility.Visible Then RefreshRecentLog()
                                    End Sub

        AddHandler Loaded, Sub()
                               If _closed Then Return
                               _liveTimer.Start()
                               Dim unused = RefreshNowAsync()
                           End Sub
        AddHandler Closed, Sub() Cleanup()
    End Sub

    Friend ReadOnly Property DisplayedSnapshot As MyDevicesSnapshot
        Get
            Return _displayedSnapshot
        End Get
    End Property

    Friend ReadOnly Property StatusText As String
        Get
            Return _statusLine.Text
        End Get
    End Property

    Friend ReadOnly Property StatusElementId As String
        Get
            Return AutomationProperties.GetAutomationId(_statusLine)
        End Get
    End Property

    Friend ReadOnly Property IsLogVisible As Boolean
        Get
            Return _logPanel.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property RecentLogLines As List(Of String)
        Get
            Return _logLinesPanel.Children.OfType(Of TextBlock)().Select(Function(t) t.Text).ToList()
        End Get
    End Property

    Friend ReadOnly Property LinkedRowCount As Integer
        Get
            Return _linkedRowCount
        End Get
    End Property

    Friend ReadOnly Property LinkedGroupCount As Integer
        Get
            Return _linkedRowsPanel.Children.Count
        End Get
    End Property

    Friend ReadOnly Property AddButton As Button
        Get
            Return _addButton
        End Get
    End Property

    Friend ReadOnly Property UpgradeOfferButton As Button
        Get
            Return _upgradeOfferButton
        End Get
    End Property

    Friend ReadOnly Property ServerNoticeControl As TextBlock
        Get
            Return _serverNoticeText
        End Get
    End Property

    Friend ReadOnly Property RelinkPanel As Border
        Get
            Return _relinkPanel
        End Get
    End Property

    Friend ReadOnly Property RelinkNoteControl As TextBlock
        Get
            Return _relinkNoteText
        End Get
    End Property

    Friend ReadOnly Property RelinkButton As Button
        Get
            Return _relinkButton
        End Get
    End Property

    Friend ReadOnly Property EmptyTextControl As TextBlock
        Get
            Return _emptyText
        End Get
    End Property

    Friend ReadOnly Property LogToggleButton As Button
        Get
            Return _logButton
        End Get
    End Property

    Friend ReadOnly Property OfferedFoldersButton As Button
        Get
            Return _offeredButton
        End Get
    End Property

    Private Sub UpdateOfferedButtonVisibility()
        Dim show = _ops.IsPersonalMode()
        Dim present = _offeredRow.Children.Contains(_offeredButton)
        If show AndAlso Not present Then
            _offeredRow.Children.Add(_offeredButton)
        ElseIf Not show AndAlso present Then
            _offeredRow.Children.Remove(_offeredButton)
        End If
        _offeredRow.Visibility = If(show, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Friend Sub ToggleRecentLog()
        Dim show = _logPanel.Visibility <> Visibility.Visible
        _logPanel.Visibility = If(show, Visibility.Visible, Visibility.Collapsed)
        If show Then RefreshRecentLog()
    End Sub

    Friend Sub RefreshRecentLog()
        Dim lines = If(_ops.ReadRecentRequests(ExternalControlModel.RecentLogMaxLines), New List(Of String)())
        _logLinesPanel.Children.Clear()
        For Each line In lines
            _logLinesPanel.Children.Add(New TextBlock() With {
                .Text = line,
                .TextWrapping = TextWrapping.Wrap,
                .Foreground = _role("TextPrimary"),
                .Margin = New Thickness(0, 0, 0, 2)
            })
        Next
        _logEmptyText.Visibility = If(lines.Count = 0, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Friend Async Function RefreshNowAsync() As Task
        If _closed Then Return
        Dim gen = Interlocked.Increment(_refreshGen)
        Dim entryBefore = If(_ops.CurrentEntryId(), "").Trim()
        If entryBefore.Length = 0 Then
            _loadedOnce = True
            _displayedEntryId = ""
            _displayedCircleId = ""
            _offeredEntryId = ""
            _offeredFolders = Array.Empty(Of DeviceFolder)()
            Dim signedOutSnap = ExchangeCircle.BuildMyDevicesSnapshot(False, Nothing, Nothing, True, False)
            RenderSnapshot(signedOutSnap, "", "")
            Return
        End If

        Dim read As MyDevicesReadResult = Nothing
        Dim folders As IReadOnlyList(Of DeviceFolder) = Nothing
        Try
            Dim readTask = _ops.ListMyDevicesAsync(ExchangeCircleFacade.DefaultTimeoutMs, _cts.Token)
            Dim folderTask = _ops.ListOfferedFoldersAsync(entryBefore, _cts.Token)
            Await Task.WhenAll(readTask, folderTask)
            read = readTask.Result
            folders = folderTask.Result
        Catch ex As OperationCanceledException
            Return
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            If _closed OrElse gen <> Volatile.Read(_refreshGen) Then Return
            SetStatus(ExchangeTexts.T("exch.unreachable", _lang), isError:=True)
            Return
        End Try

        If _closed OrElse gen <> Volatile.Read(_refreshGen) Then Return
        Dim entryAfter = If(_ops.CurrentEntryId(), "").Trim()
        If Not String.Equals(entryBefore, entryAfter, StringComparison.Ordinal) Then Return
        If read Is Nothing OrElse read.StaleEntry OrElse read.Snapshot Is Nothing Then Return
        If _syncLinkedCache Then LinkedDevices.NotifySnapshot(read)

        If Not String.Equals(_offeredEntryId, entryAfter, StringComparison.Ordinal) Then
            _offeredEntryId = entryAfter
            _offeredFolders = If(folders, Array.Empty(Of DeviceFolder)())
        ElseIf folders IsNot Nothing Then
            _offeredFolders = folders
        End If

        _loadedOnce = True
        Dim snap = read.Snapshot
        If snap.Unreachable Then
            SetStatus(ExchangeTexts.T("exch.unreachable", _lang), isError:=True)
            Return
        End If
        If _removingDeviceId.Length = 0 Then ClearStatusIfTransient()
        RenderSnapshot(snap, entryAfter, If(snap.IsPersonal, If(snap.CircleId, "").Trim(), ""))
    End Function

    Friend Async Function RemoveMemberAsync(displayedEntryId As String, displayedCircleId As String,
                                            device As ExchangeCircleDeviceInfo) As Task(Of Boolean)
        If _closed OrElse device Is Nothing OrElse String.IsNullOrWhiteSpace(device.DeviceId) Then Return False
        If _removingDeviceId.Length > 0 Then Return False
        Dim devId = device.DeviceId.Trim()
        Dim devName = MyDevicesModel.DisplayName(device)
        Dim wantEntry = If(displayedEntryId, "").Trim()
        Dim wantCircle = If(displayedCircleId, "").Trim()
        _removingDeviceId = devId
        Try
            If Not _ops.ConfirmRemove(device) Then Return False
            If _closed Then Return False

            ' Re-validate account and circle AFTER confirmation so a switch during the prompt
            ' never removes a member of the replacement account.
            Dim curEntry = If(_ops.CurrentEntryId(), "").Trim()
            Dim curStatus = _ops.GetCircleStatus()
            Dim curCircle = If(curStatus Is Nothing, "", If(curStatus.CircleId, "").Trim())
            If wantEntry.Length = 0 OrElse Not String.Equals(curEntry, wantEntry, StringComparison.Ordinal) OrElse
               curStatus Is Nothing OrElse Not curStatus.IsActive OrElse
               (wantCircle.Length > 0 AndAlso Not String.Equals(curCircle, wantCircle, StringComparison.Ordinal)) Then
                SetStatus(String.Format(Globalization.CultureInfo.CurrentCulture,
                                        ExchangeTexts.T("exch.mydev.remove.accountChanged", _lang), devName), isError:=True)
                Dim unused = RefreshNowAsync()
                Return False
            End If

            SetStatus(String.Format(Globalization.CultureInfo.CurrentCulture,
                                    ExchangeTexts.T("exch.mydev.removing", _lang), devName), isError:=False)
            Dim reply = Await _ops.RemoveCircleMemberAsync(wantEntry, wantCircle, devId, ExchangeCircleFacade.DefaultTimeoutMs, _cts.Token)
            If _closed Then Return False
            If reply IsNot Nothing AndAlso reply.Succeeded Then
                SetStatus(MyDevicesModel.RemovedDoneText(devName, _lang), isError:=False, elementId:="my-devices-removed-done")
                _removingDeviceId = ""
                Await RefreshNowAsync()
                Return True
            End If
            SetStatus(MyDevicesModel.RemoveFailureText(devName, reply, _lang), isError:=True)
            _removingDeviceId = ""
            Await RefreshNowAsync()
            Return False
        Catch ex As OperationCanceledException
            Return False
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            If Not _closed Then
                SetStatus(MyDevicesModel.RemoveFailureText(devName, Nothing, _lang), isError:=True)
            End If
            Return False
        Finally
            _removingDeviceId = ""
        End Try
    End Function

    Private Sub RenderSnapshot(snap As MyDevicesSnapshot, entryId As String, circleId As String)
        _displayedSnapshot = snap
        _displayedEntryId = entryId
        _displayedCircleId = circleId
        UpdateOfferedButtonVisibility()

        _addButton.Visibility = If(snap.IsBehind, Visibility.Collapsed, Visibility.Visible)
        _serverNoticeText.Visibility = If(snap.ServerLacksCircle, Visibility.Visible, Visibility.Collapsed)
        _upgradeOfferButton.Visibility = If(snap.ShowUpgradeOffer AndAlso Not snap.IsBehind, Visibility.Visible, Visibility.Collapsed)
        _relinkPanel.Visibility = If(snap.ShowRelinkNote, Visibility.Visible, Visibility.Collapsed)
        _emptyText.Visibility = If(_loadedOnce AndAlso Not snap.HasLinkedMembers AndAlso Not snap.ServerLacksCircle AndAlso Not snap.ShowRelinkNote AndAlso Not snap.Unreachable,
                                   Visibility.Visible, Visibility.Collapsed)

        _linkedRowsPanel.Children.Clear()
        Dim nowUtc = _ops.UtcNow()
        Dim thisComputer = If(snap.ThisDevice Is Nothing, "", MyDevicesModel.ComputerNameOf(snap.ThisDevice))
        Dim linkedGroups = MyDevicesModel.GroupByComputer(snap.LinkedMembers, thisComputer, _lang)
        Dim groupIndex = 0
        Dim rowIndex = 0
        For Each group In linkedGroups
            groupIndex += 1
            _linkedRowsPanel.Children.Add(BuildLinkedGroupCard(group, groupIndex, rowIndex, entryId, circleId, nowUtc))
        Next
        _linkedRowCount = rowIndex

        _unlinkedRowsPanel.Children.Clear()
        Dim firstUpdateNotice = True
        Dim otherBuckets = {
            Tuple.Create(snap.UpdateNeededDevices, PersonalTexts.T("my-devices-update-device", _lang), True),
            Tuple.Create(snap.UnlinkedDevices, ExchangeTexts.T("exch.mydev.unlinkedNote", _lang), False),
            Tuple.Create(snap.KeyChangedDevices, ExchangeTexts.T("exch.mydev.keyChanged", _lang), False)
        }
        For Each bucket In otherBuckets
            Dim otherGroups = MyDevicesModel.GroupByComputer(bucket.Item1, thisComputer, _lang)
            For Each group In otherGroups
                Dim noteId As String = If(bucket.Item3 AndAlso firstUpdateNotice, "my-devices-update-device", Nothing)
                If noteId IsNot Nothing Then firstUpdateNotice = False
                _unlinkedRowsPanel.Children.Add(BuildOtherGroupCard(group, bucket.Item2, noteId, nowUtc))
            Next
        Next
        _unlinkedSection.Visibility = If(_unlinkedRowsPanel.Children.Count > 0, Visibility.Visible, Visibility.Collapsed)
        If _loadedOnce AndAlso _statusLine.Text = ExchangeTexts.T("exch.mydev.loading", _lang) Then
            SetStatus("", isError:=False)
        End If
    End Sub

    Private Function BuildLinkedGroupCard(group As MyDeviceComputerGroup, groupIndex As Integer, ByRef rowIndex As Integer,
                                          entryId As String, circleId As String, nowUtc As DateTimeOffset) As Border
        Dim groupId = "my-devices-group." & groupIndex.ToString(Globalization.CultureInfo.InvariantCulture)
        Dim cardPanel As New StackPanel()
        Dim groupPresence = MyDevicesModel.GroupPresenceText(group, _lang, Function(id) _ops.SeenAt(id))

        If group.Devices.Count = 1 Then
            rowIndex += 1
            cardPanel.Children.Add(BuildLinkedDeviceEntry(group.Devices(0), rowIndex, entryId, circleId, nowUtc, useProgramOnly:=False))
        Else
            cardPanel.Children.Add(New TextBlock() With {
                .Text = group.ComputerName,
                .FontWeight = FontWeights.SemiBold,
                .Foreground = _role("TextPrimary"),
                .TextWrapping = TextWrapping.Wrap
            })
            cardPanel.Children.Add(New TextBlock() With {
                .Text = groupPresence,
                .Foreground = _role(If(group.IsOnline, "TextPrimary", "TextMuted")),
                .TextWrapping = TextWrapping.Wrap,
                .Margin = New Thickness(0, 2, 0, 6)
            })
            For i = 0 To group.Devices.Count - 1
                rowIndex += 1
                Dim entry = BuildLinkedDeviceEntry(group.Devices(i), rowIndex, entryId, circleId, nowUtc, useProgramOnly:=True)
                If i > 0 Then entry.Margin = New Thickness(0, 6, 0, 0)
                cardPanel.Children.Add(entry)
            Next
        End If

        Dim card As New Border() With {
            .Child = cardPanel,
            .Background = _role("SurfaceRaised"),
            .BorderBrush = _role("Border"),
            .BorderThickness = New Thickness(1),
            .Padding = New Thickness(10, 8, 10, 8),
            .Margin = New Thickness(0, 0, 0, 6)
        }
        AutomationProperties.SetAutomationId(card, groupId)
        AutomationProperties.SetName(card, group.ComputerName & ", " & groupPresence)
        Return card
    End Function

    Private Function BuildLinkedDeviceEntry(device As ExchangeCircleDeviceInfo, index As Integer,
                                            entryId As String, circleId As String, nowUtc As DateTimeOffset,
                                            useProgramOnly As Boolean) As StackPanel
        Dim rowId = "my-device." & index.ToString(Globalization.CultureInfo.InvariantCulture)
        Dim presence = ResolvePresence(device, nowUtc)
        Dim infoLine = MyDevicesModel.ComputerAndProgramLine(device, _lang)
        Dim programLabel = CommanderExchange.ProgramName(If(device Is Nothing, "", device.Product), _lang)
        Dim shownTitle = If(useProgramOnly AndAlso programLabel.Length > 0, programLabel, infoLine)

        Dim rowPanel As New StackPanel()
        Dim topLine As New TextBlock() With {
            .Text = shownTitle,
            .FontWeight = If(useProgramOnly, FontWeights.Normal, FontWeights.SemiBold),
            .Foreground = _role("TextPrimary"),
            .TextWrapping = TextWrapping.Wrap
        }
        rowPanel.Children.Add(topLine)

        Dim presenceLine As New TextBlock() With {
            .Text = presence,
            .Foreground = _role(If(device.IsOnline, "TextPrimary", "TextMuted")),
            .TextWrapping = TextWrapping.Wrap,
            .Margin = New Thickness(0, 1, 0, 4)
        }
        rowPanel.Children.Add(presenceLine)

        Dim actions As New WrapPanel()
        Dim offered = MyDevicesModel.FoldersOf(device.DeviceId, _offeredFolders)
        If offered.Count > 0 Then
            Dim openFiles = MakeButton(PersonalTexts.T("my-devices-open-files", _lang), rowId & ".open-files")
            openFiles.Margin = New Thickness(0, 0, 6, 0)
            Dim capturedTarget = MyDevicesModel.ResolveOpenFilesTarget(device.DeviceId, offered)
            Dim capturedDevice = device
            AddHandler openFiles.Click, Sub() _ops.OpenPeerFiles(capturedDevice, capturedTarget)
            actions.Children.Add(openFiles)
        End If

        Dim control = MakeButton(PersonalTexts.T("my-devices-control", _lang), rowId & ".control")
        control.Margin = New Thickness(0, 0, 6, 0)
        Dim controlDevice = device
        AddHandler control.Click, Sub() _ops.OpenPeerControl(controlDevice)
        actions.Children.Add(control)

        Dim remove = MakeButton(PersonalTexts.T("my-devices-remove", _lang), rowId & ".remove")
        Dim removeDevice = device
        Dim capturedEntry = entryId
        Dim capturedCircle = circleId
        AddHandler remove.Click, Async Sub() Await RemoveMemberAsync(capturedEntry, capturedCircle, removeDevice)
        actions.Children.Add(remove)

        rowPanel.Children.Add(actions)
        AutomationProperties.SetAutomationId(rowPanel, rowId)
        AutomationProperties.SetName(rowPanel, infoLine & ", " & presence)
        Return rowPanel
    End Function

    Private Function BuildOtherGroupCard(group As MyDeviceComputerGroup, noteText As String,
                                         noteAutomationId As String, nowUtc As DateTimeOffset) As Border
        Dim cardPanel As New StackPanel()
        If group.Devices.Count = 1 Then
            Dim device = group.Devices(0)
            Dim presence = ResolvePresence(device, nowUtc)
            Dim infoLine = MyDevicesModel.ComputerAndProgramLine(device, _lang)
            cardPanel.Children.Add(New TextBlock() With {
                .Text = infoLine,
                .FontWeight = FontWeights.SemiBold,
                .Foreground = _role("TextPrimary"),
                .TextWrapping = TextWrapping.Wrap
            })
            cardPanel.Children.Add(New TextBlock() With {
                .Text = presence,
                .Foreground = _role("TextMuted"),
                .TextWrapping = TextWrapping.Wrap,
                .Margin = New Thickness(0, 2, 0, 2)
            })
        Else
            cardPanel.Children.Add(New TextBlock() With {
                .Text = group.ComputerName,
                .FontWeight = FontWeights.SemiBold,
                .Foreground = _role("TextPrimary"),
                .TextWrapping = TextWrapping.Wrap
            })
            For Each device In group.Devices
                Dim presence = ResolvePresence(device, nowUtc)
                Dim programLabel = CommanderExchange.ProgramName(If(device Is Nothing, "", device.Product), _lang)
                Dim label = If(programLabel.Length > 0, programLabel, MyDevicesModel.DisplayName(device))
                cardPanel.Children.Add(New TextBlock() With {
                    .Text = label & "  -  " & presence,
                    .Foreground = _role("TextMuted"),
                    .TextWrapping = TextWrapping.Wrap,
                    .Margin = New Thickness(0, 2, 0, 0)
                })
            Next
        End If
        Dim note As New TextBlock() With {
            .Text = noteText,
            .Foreground = _role("TextMuted"),
            .TextWrapping = TextWrapping.Wrap,
            .Margin = New Thickness(0, 4, 0, 0)
        }
        If Not String.IsNullOrEmpty(noteAutomationId) Then
            AutomationProperties.SetAutomationId(note, noteAutomationId)
            AutomationProperties.SetName(note, noteText)
        End If
        cardPanel.Children.Add(note)

        Return New Border() With {
            .Child = cardPanel,
            .Background = _role("SurfaceRaised"),
            .BorderBrush = _role("Border"),
            .BorderThickness = New Thickness(1),
            .Padding = New Thickness(10, 8, 10, 8),
            .Margin = New Thickness(0, 0, 0, 6)
        }
    End Function

    Private Function ResolvePresence(device As ExchangeCircleDeviceInfo, nowUtc As DateTimeOffset) As String
        If device.IsOnline Then
            _ops.NoteSeen(device.DeviceId, nowUtc)
            Return MyDevicesModel.PresenceText(device, _lang, nowUtc)
        End If
        Return MyDevicesModel.PresenceText(device, _lang, _ops.SeenAt(device.DeviceId))
    End Function

    Private Sub SetStatus(text As String, isError As Boolean, Optional elementId As String = "")
        _statusLine.Text = If(text, "")
        AutomationProperties.SetAutomationId(_statusLine, elementId)
        _statusLine.Foreground = _role(If(isError, "Danger", "TextMuted"))
        _statusLine.Visibility = If(String.IsNullOrEmpty(_statusLine.Text), Visibility.Collapsed, Visibility.Visible)
    End Sub

    Private Sub ClearStatusIfTransient()
        If _statusLine.Text = ExchangeTexts.T("exch.mydev.loading", _lang) OrElse
           _statusLine.Text = ExchangeTexts.T("exch.unreachable", _lang) Then
            SetStatus("", isError:=False)
        End If
    End Sub

    Private Function MakeButton(caption As String, automationId As String) As Button
        Dim b As New Button() With {
            .Content = caption,
            .Padding = New Thickness(10, 3, 10, 3),
            .Background = _role("Control"),
            .Foreground = _role("TextPrimary"),
            .BorderBrush = _role("Border")
        }
        AutomationProperties.SetAutomationId(b, automationId)
        AutomationProperties.SetName(b, caption)
        Return b
    End Function

    Private Sub Cleanup()
        If _closed Then Return
        _closed = True
        _liveTimer.Stop()
        RemoveHandler _ops.Changed, _opsChangedHandler
        Try
            _cts.Cancel()
        Catch ex As ObjectDisposedException
        End Try
        _cts.Dispose()
        _ops.Dispose()
    End Sub

End Class
