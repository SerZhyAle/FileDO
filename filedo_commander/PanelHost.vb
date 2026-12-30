Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Threading
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives

' A panel's inline notice bar tone; Error/Warning tint the bar via theme roles instead of neutral SurfaceSelected.
Public Enum PanelInfoTone
    Normal = 0
    Warning = 1
    [Error] = 2
End Enum

' A panel's list with its scroll bar and its in-panel messages (FILEDO-0400, grown in FILEDO-0401).
' A read that takes long says "waiting"; one that does not answer in time, or fails, shows a plain
' message with Retry and Go up inside this panel only - the window and the other panel never wait.
Public NotInheritable Class PanelView
    Inherits Grid

    Public ReadOnly Property List As PanelList
    Public ReadOnly Property ScrollBar As ScrollBar
    Public Property Folder As String
    ' The folder the last read went to (the one a message speaks of).
    Public ReadOnly Property PendingFolder As String
        Get
            Return _pending
        End Get
    End Property

    ' The read itself; the self-test swaps in a read that never answers.
    Public Property ReadFunc As Func(Of String, CancellationToken, FolderReader.Result) = AddressOf FolderReader.Read
    ' FILEDO-0711: store used to read virtual working-list: tabs.
    Public Property WorkingLists As WorkingListStore
    ' FILEDO-0715: branch view (Ctrl+B / Ctrl+Shift+B) state and active cancellation.
    Public ReadOnly Property Branch As New BranchViewState()
    Public ReadOnly Property IsBranchView As Boolean
        Get
            Return Branch.IsActive
        End Get
    End Property
    Private _branchCts As CancellationTokenSource
    Private _branchGeneration As Integer
    ' Injectable branch scanner for deterministic self-tests without 50k real disk files.
    Friend Property BranchScanFunc As Func(Of String, IEnumerable(Of String), CancellationToken, BranchViewOptions, Action(Of List(Of PanelItem), BranchViewProgress), BranchViewResult) = AddressOf BranchViewScanner.Scan
    Public Event BranchChanged As EventHandler
    ' FILEDO-0712: progressive background thumbnail loader for PanelViewMode.Thumbnails.
    Public Property ThumbnailAutoSwitchEnabled As Boolean
    Public Property ThumbnailAutoSwitchThresholdPercent As Integer = PanelOptions.DefaultThumbnailAutoSwitchPercent
    Private _thumbnails As ThumbnailLoader
    Private _columnFiller As ColumnValueFiller
    Private _userViewMode As PanelViewMode = PanelViewMode.Full
    Private _autoSwitchedThumbnails As Boolean
    Private Const ColumnSortThrottleMs As Long = 500
    Private _lastColumnSortTick As Long
    Private _columnValuesDirtySinceSort As Boolean
    Private _columnNotifyCount As Integer
    Private _columnMidFillSortCount As Integer
    Private _columnCompletionSortCount As Integer

    Friend ReadOnly Property ColumnNotifyCount As Integer
        Get
            Return _columnNotifyCount
        End Get
    End Property

    Friend ReadOnly Property ColumnMidFillSortCount As Integer
        Get
            Return _columnMidFillSortCount
        End Get
    End Property

    Friend ReadOnly Property ColumnCompletionSortCount As Integer
        Get
            Return _columnCompletionSortCount
        End Get
    End Property

    Friend Sub ResetColumnSortThrottle()
        _lastColumnSortTick = Environment.TickCount64
        _columnValuesDirtySinceSort = False
    End Sub

    Friend Sub ResetColumnSortStats()
        _columnNotifyCount = 0
        _columnMidFillSortCount = 0
        _columnCompletionSortCount = 0
    End Sub

    Public Property ColumnFiller As ColumnValueFiller
        Get
            Return _columnFiller
        End Get
        Set(value As ColumnValueFiller)
            If _columnFiller Is value Then Return
            If _columnFiller IsNot Nothing Then
                RemoveHandler _columnFiller.ValuesReady, AddressOf OnColumnValuesReady
                RemoveHandler _columnFiller.FillCompleted, AddressOf OnColumnFillCompleted
            End If
            _columnFiller = value
            ResetColumnSortThrottle()
            If _columnFiller IsNot Nothing Then
                AddHandler _columnFiller.ValuesReady, AddressOf OnColumnValuesReady
                AddHandler _columnFiller.FillCompleted, AddressOf OnColumnFillCompleted
                List.CustomColumnValueLookup = Function(item, fieldId)
                                                   Dim found As ColumnValue = Nothing
                                                   Return If(_columnFiller.TryGetValue(item, fieldId, found), found, Nothing)
                                               End Function
            Else
                List.CustomColumnValueLookup = Nothing
            End If
        End Set
    End Property

    Private Sub OnColumnValuesReady(sender As Object, generation As Integer)
        Dispatcher.BeginInvoke(System.Windows.Threading.DispatcherPriority.Background,
                               Sub() ApplyColumnValuesReady(generation, completed:=False))
    End Sub

    Private Sub OnColumnFillCompleted(sender As Object, generation As Integer)
        Dispatcher.BeginInvoke(System.Windows.Threading.DispatcherPriority.Background,
                               Sub() ApplyColumnValuesReady(generation, completed:=True))
    End Sub

    Private Sub ApplyColumnValuesReady(generation As Integer, completed As Boolean)
        If _columnFiller Is Nothing OrElse _columnFiller.Generation <> generation Then Return
        If Not List.IsCustomColumnsActive Then
            If Not completed Then List.Redraw()
            Return
        End If
        If Not completed Then
            _columnNotifyCount += 1
            _columnValuesDirtySinceSort = True
            Dim nowTick = Environment.TickCount64
            If nowTick - _lastColumnSortTick >= ColumnSortThrottleMs Then
                _lastColumnSortTick = nowTick
                _columnValuesDirtySinceSort = False
                _columnMidFillSortCount += 1
                List.NotifyCustomValuesUpdated(resort:=True)
            Else
                List.NotifyCustomValuesUpdated(resort:=False)
            End If
        ElseIf _columnValuesDirtySinceSort Then
            _lastColumnSortTick = Environment.TickCount64
            _columnValuesDirtySinceSort = False
            _columnCompletionSortCount += 1
            List.NotifyCustomValuesUpdated(resort:=True)
        End If
    End Sub

    Friend Sub TriggerColumnFill()
        ResetColumnSortThrottle()
        If _columnFiller Is Nothing Then Return
        Dim ruleFields = List.Rules?.RequiredColumnFieldIds(List.Scheme)
        Dim hasRuleFields = ruleFields IsNot Nothing AndAlso ruleFields.Count > 0
        If List.IsCustomColumnsActive OrElse hasRuleFields Then
            Dim view = If(List.IsCustomColumnsActive, List.ActiveColumnView, Nothing)
            _columnFiller.BeginFill(Folder, List.Items, view, List.TopIndex, List.VisibleCount, List.Culture, List.Options, ruleFields)
        Else
            _columnFiller.Cancel()
        End If
    End Sub

    Public Property Thumbnails As ThumbnailLoader
        Get
            Return _thumbnails
        End Get
        Set(value As ThumbnailLoader)
            If _thumbnails Is value Then Return
            If _thumbnails IsNot Nothing Then RemoveHandler _thumbnails.ThumbnailReady, AddressOf OnThumbnailReady
            _thumbnails = value
            If _thumbnails IsNot Nothing Then AddHandler _thumbnails.ThumbnailReady, AddressOf OnThumbnailReady
        End Set
    End Property

    Private _thumbRepaintQueued As Integer

    Private Sub OnThumbnailReady(fullPath As String, fromCache As Boolean)
        If List.ViewMode <> PanelViewMode.Thumbnails Then Return
        If Threading.Interlocked.Exchange(_thumbRepaintQueued, 1) <> 0 Then Return
        Dispatcher.BeginInvoke(System.Windows.Threading.DispatcherPriority.Background,
                               Sub()
                                   Threading.Interlocked.Exchange(_thumbRepaintQueued, 0)
                                   If List.ViewMode = PanelViewMode.Thumbnails Then List.InvalidateVisual()
                               End Sub)
    End Sub

    Public ReadOnly Property AutoSwitchedToThumbnails As Boolean
        Get
            Return _autoSwitchedThumbnails
        End Get
    End Property

    ' Records the user's explicit view mode (leaving a photo folder restores it after auto-switch).
    Public Sub SetUserViewMode(mode As PanelViewMode)
        _userViewMode = mode
        _autoSwitchedThumbnails = False
        If mode <> PanelViewMode.Thumbnails Then _thumbnails?.CancelPending()
        List.ViewMode = mode
        TriggerColumnFill()
    End Sub
    Public Property WaitingAfter As TimeSpan = TimeSpan.FromMilliseconds(400)
    Public Property GiveUpAfter As TimeSpan = TimeSpan.FromSeconds(10)
    ' FILEDO-0448: a network folder may have to wake a machine: it says so and is waited for longer.
    Public Property WakingAfter As TimeSpan = TimeSpan.FromSeconds(2)
    Public Property WakeExtra As TimeSpan = TimeSpan.FromSeconds(35)
    ' Where Enter on a folder row goes; Nothing = straight to ShowFolder (the host routes it through its tabs).
    Public Property Navigator As Action(Of String, String)

    ' Hook called off the UI thread before Retry rereads a device place (FILEDO-2029).
    Friend Shared Property BeforeDeviceRetryAsync As Func(Of String, CancellationToken, Task) = AddressOf ExchangeConnection.PrepareDeviceRetryAsync

    ' What the panel shows instead of (or over) the list: Nothing, or the message state.
    Public ReadOnly Property MessageState As String
        Get
            Return _messageState
        End Get
    End Property

    Friend ReadOnly Property PendingPath As String
        Get
            Return _pending
        End Get
    End Property

    Public ReadOnly Property MessagePanel As Border
    Public ReadOnly Property MessageText As TextBlock
    Public ReadOnly Property RetryButton As Button
    Public ReadOnly Property UpButton As Button
    Public ReadOnly Property DrivesButton As Button
    Public ReadOnly Property HistoryButton As Button
    Public ReadOnly Property PinRow As StackPanel
    Public ReadOnly Property PinBox As PasswordBox
    Public ReadOnly Property PinOpenButton As Button

    Private ReadOnly _lang As String
    Private _syncing As Boolean
    Private _pending As String
    Private _messageState As String
    Private _cts As CancellationTokenSource
    Private _connectingCts As CancellationTokenSource
    Private _connectingDeviceId As String = ""
    Private _connectingLabel As String = ""
    Private _raw As List(Of PanelItem) = New List(Of PanelItem)()
    Private _rawSortedBy As PanelSort
    Private _listMatchesRaw As Boolean
    Private _lastListItems As IReadOnlyList(Of PanelItem)
    Private _inPanelViewSetItems As Boolean
    Private _showHidden As Boolean = False
    Private _dotsInRoots As Boolean

    Public ReadOnly Property IsConnecting As Boolean
        Get
            Return _connectingDeviceId.Length > 0 OrElse _messageState = "connecting"
        End Get
    End Property

    Public ReadOnly Property ConnectingDeviceId As String
        Get
            Return _connectingDeviceId
        End Get
    End Property

    Public Function IsConnectingDevice(deviceId As String) As Boolean
        Return Not String.IsNullOrEmpty(deviceId) AndAlso String.Equals(_connectingDeviceId, deviceId, StringComparison.Ordinal)
    End Function

    Friend Function IsConnectingToken(token As CancellationToken) As Boolean
        Return _connectingCts IsNot Nothing AndAlso _connectingCts.Token.Equals(token)
    End Function

    Friend ReadOnly Property IsDefaultReader As Boolean
        Get
            Return ReadFunc IsNot Nothing AndAlso ReadFunc.Target Is Nothing AndAlso
                   ReadFunc.Method.DeclaringType Is GetType(FolderReader) AndAlso
                   ReadFunc.Method.Name = NameOf(FolderReader.Read)
        End Get
    End Property

    Private Function ConnectingMessageText(label As String) As String
        Return String.Format(ExchangeTexts.T("exch.connecting", _lang), label) & Environment.NewLine &
               ExchangeTexts.T("exch.connecting.esc", _lang)
    End Function

    Private Sub ClearConnectingCts(Optional cancel As Boolean = True)
        Dim prev = Interlocked.Exchange(_connectingCts, Nothing)
        If prev IsNot Nothing Then
            If cancel Then prev.Cancel()
            prev.Dispose()
        End If
    End Sub

    Public Function BeginDeviceConnect(deviceId As String, deviceLabel As String) As CancellationToken
        CancelBranchScanInternal()
        Dim previous = Interlocked.Exchange(_cts, Nothing)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
        ClearConnectingCts(cancel:=True)
        Dim cts As New CancellationTokenSource()
        _connectingCts = cts
        _connectingDeviceId = If(deviceId, "")
        _connectingLabel = If(deviceLabel, "")
        _pending = DevicePlace.ListPath(_connectingDeviceId)
        SetMessage("connecting", ConnectingMessageText(_connectingLabel), False)
        Return cts.Token
    End Function

    Public Function CancelConnecting() As Boolean
        If Not IsConnecting AndAlso _messageState <> "waiting" AndAlso _messageState <> "waking" Then Return False
        ClearConnectingCts(cancel:=True)
        Dim previous = Interlocked.Exchange(_cts, Nothing)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
        _connectingDeviceId = ""
        _connectingLabel = ""
        _pending = Folder
        If Not String.IsNullOrEmpty(Folder) AndAlso List.Items.All(Function(i) i.IsParent) Then
            Dim emptyKey = If(WorkingListStore.IsWorkingListPath(Folder), "wl.empty", "msg.empty")
            SetMessage("empty", CommanderText.T(emptyKey, _lang), False)
        Else
            SetMessage(Nothing, Nothing, False)
        End If
        Return True
    End Function

    Public Sub FailDeviceConnect(targetPath As String, deviceLabel As String, plainError As String)
        ClearConnectingCts(cancel:=False)
        _connectingDeviceId = ""
        _connectingLabel = ""
        _pending = targetPath
        SetMessage("unreadable", deviceLabel & Environment.NewLine & plainError, True)
    End Sub

    Friend Sub ApplyPreloaded(targetPath As String, result As FolderReader.Result)
        Dim previous = Interlocked.Exchange(_cts, Nothing)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
        ClearConnectingCts(cancel:=False)
        _connectingDeviceId = ""
        _connectingLabel = ""
        Apply(New TimedReadResult(ReadOutcome.Shown, targetPath, result), Nothing)
    End Sub

    ' Raised when a folder read is shown, with the read time and the time until the rows were set.
    Public Event FolderShown As EventHandler(Of FolderReader.Result)
    ' Raised when the message over the list changes (waiting, no answer, unreadable, empty, none).
    Public Event MessageChanged As EventHandler
    Public Event DrivesRequested As EventHandler
    Public Event HistoryRequested As EventHandler

    Public Sub New(role As Func(Of String, Brush), languageCode As String)
        _lang = languageCode
        ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        List = New PanelList(role, languageCode)
        ScrollBar = New ScrollBar() With {.Orientation = Orientation.Vertical, .SmallChange = 1, .Focusable = False,
                                          .Template = DarkScrollBarTemplate()}
        Grid.SetColumn(List, 0)
        Grid.SetColumn(ScrollBar, 1)
        Children.Add(List)
        Children.Add(ScrollBar)

        MessageText = New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Foreground = role("TextPrimary"),
                                            .HorizontalAlignment = HorizontalAlignment.Center, .TextAlignment = TextAlignment.Center}
        RetryButton = New Button() With {.Content = CommanderText.T("btn.retry", languageCode), .Margin = New Thickness(4),
                                         .Padding = New Thickness(10, 2, 10, 2), .Background = role("Control"), .Foreground = role("TextPrimary")}
        UpButton = New Button() With {.Content = CommanderText.T("btn.up", languageCode), .Margin = New Thickness(4),
                                      .Padding = New Thickness(10, 2, 10, 2), .Background = role("Control"), .Foreground = role("TextPrimary")}
        DrivesButton = New Button() With {.Content = CommanderText.T("drive.bar", languageCode), .Margin = New Thickness(4),
                                          .Padding = New Thickness(10, 2, 10, 2), .Background = role("Control"), .Foreground = role("TextPrimary")}
        HistoryButton = New Button() With {.Content = CommanderText.T("cmd.history", languageCode), .Margin = New Thickness(4),
                                           .Padding = New Thickness(10, 2, 10, 2), .Background = role("Control"), .Foreground = role("TextPrimary")}
        AddHandler RetryButton.Click, Sub() Retry()
        AddHandler UpButton.Click, Sub() GoUp()
        AddHandler DrivesButton.Click, Sub() RaiseEvent DrivesRequested(Me, EventArgs.Empty)
        AddHandler HistoryButton.Click, Sub() RaiseEvent HistoryRequested(Me, EventArgs.Empty)
        Dim buttons As New StackPanel() With {.Orientation = Orientation.Horizontal, .HorizontalAlignment = HorizontalAlignment.Center}
        buttons.Children.Add(RetryButton)
        buttons.Children.Add(UpButton)
        buttons.Children.Add(DrivesButton)
        buttons.Children.Add(HistoryButton)
        PinBox = New PasswordBox() With {
            .MinWidth = 180, .Margin = New Thickness(4), .Padding = New Thickness(6, 2, 6, 2),
            .Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"),
            .CaretBrush = role("TextPrimary"), .BorderBrush = role("Accent"),
            .VerticalContentAlignment = VerticalAlignment.Center
        }
        AutomationProperties.SetName(PinBox, ExchangeTexts.T("exch.folder.pin.title", languageCode))
        PinOpenButton = New Button() With {
            .Content = ExchangeTexts.T("exch.folder.pin.open", languageCode), .Margin = New Thickness(4),
            .Padding = New Thickness(10, 2, 10, 2), .Background = role("Control"), .Foreground = role("TextPrimary"),
            .IsEnabled = False
        }
        AddHandler PinBox.PasswordChanged, Sub() PinOpenButton.IsEnabled = PinBox.SecurePassword.Length > 0
        AddHandler PinBox.KeyDown,
            Sub(s, e)
                If e.Key = Key.Enter Then
                    If PinBox.SecurePassword.Length > 0 Then SubmitPin()
                    e.Handled = True
                ElseIf e.Key = Key.Escape Then
                    PinBox.Clear()
                    List.Focus()
                    e.Handled = True
                End If
            End Sub
        AddHandler PinOpenButton.Click, Sub() SubmitPin()
        PinRow = New StackPanel() With {
            .Orientation = Orientation.Horizontal, .HorizontalAlignment = HorizontalAlignment.Center,
            .Margin = New Thickness(0, 6, 0, 2), .Visibility = Visibility.Collapsed
        }
        PinRow.Children.Add(PinBox)
        PinRow.Children.Add(PinOpenButton)
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(MessageText)
        stack.Children.Add(PinRow)
        stack.Children.Add(buttons)
        MessagePanel = New Border() With {
            .Child = stack, .Visibility = Visibility.Collapsed,
            .HorizontalAlignment = HorizontalAlignment.Center, .VerticalAlignment = VerticalAlignment.Center,
            .Background = role("SurfaceRaised"), .BorderBrush = role("Border"), .BorderThickness = New Thickness(1),
            .MaxWidth = 520
        }
        AutomationProperties.SetLiveSetting(MessageText, AutomationLiveSetting.Polite)
        Grid.SetColumn(MessagePanel, 0)
        Children.Add(MessagePanel)

        AddHandler List.ListChanged,
            Sub()
                If Not _inPanelViewSetItems AndAlso Not ReferenceEquals(List.Items, _lastListItems) Then
                    _listMatchesRaw = False
                End If
                SyncScrollBar()
            End Sub
        AddHandler List.SortChanged, AddressOf OnListSortChanged
        AddHandler List.CustomSortChanged, AddressOf OnListCustomSortChanged
        AddHandler ScrollBar.ValueChanged,
            Sub(s, e)
                If Not _syncing Then List.ScrollTo(CInt(Math.Round(e.NewValue)))
            End Sub
        AddHandler List.OpenRequested, AddressOf OnOpen
        List.ThumbnailSource = Function(item As PanelItem, maxEdge As Integer) If(_thumbnails Is Nothing, Nothing, _thumbnails.Request(Folder, item, maxEdge))
        List.ThumbnailViewportChanged = Sub(items As IReadOnlyList(Of PanelItem), maxEdge As Integer) _thumbnails?.SetVisible(Folder, items, maxEdge)
    End Sub

    Private Sub OnListCustomSortChanged(sender As Object, e As EventArgs)
        ResetColumnSortThrottle()
    End Sub

    Private Sub OnListSortChanged(sender As Object, e As EventArgs)
        ResetColumnSortThrottle()
        Dim current = List.Sort
        If _raw.Count = 0 Then
            _rawSortedBy = current
            Return
        End If
        If _rawSortedBy IsNot Nothing AndAlso _rawSortedBy.SameOrder(current) Then Return
        If _listMatchesRaw AndAlso Not List.IsCustomColumnsActive AndAlso List.Items.Count = _raw.Count Then
            _raw = New List(Of PanelItem)(List.Items)
            _lastListItems = List.Items
            _rawSortedBy = current
            Return
        End If
        _raw = PanelSort.SortList(_raw, current)
        _rawSortedBy = current
    End Sub

    Private Sub SetListFromRaw(Optional cursorName As String = Nothing)
        Dim alreadySorted = False
        If Not List.IsCustomColumnsActive Then
            If _rawSortedBy Is Nothing OrElse Not _rawSortedBy.SameOrder(List.Sort) Then
                _raw = PanelSort.SortList(_raw, List.Sort)
                _rawSortedBy = List.Sort
            End If
            alreadySorted = True
        End If
        Dim keptAllRaw = False
        Dim shown = FilteredInternal(_raw, Nothing, keptAllRaw)
        _inPanelViewSetItems = True
        Try
            List.SetItems(shown, cursorName, alreadySorted:=alreadySorted)
        Finally
            _inPanelViewSetItems = False
        End Try
        _lastListItems = List.Items
        _listMatchesRaw = keptAllRaw
    End Sub

    ' Hidden and system files shown or left out; a change re-shows the folder from what was read.
    Public Property ShowHidden As Boolean
        Get
            Return _showHidden
        End Get
        Set(value As Boolean)
            If value = _showHidden Then Return
            _showHidden = value
            Dim keep = List.CursorItem?.Name
            SetListFromRaw(keep)
        End Set
    End Property

    ' FILEDO-0467: the type-ahead filter and jump match any part of a name.
    Public Property MatchAnyPart As Boolean
        Get
            Return List.MatchAnyPart
        End Get
        Set(value As Boolean)
            List.MatchAnyPart = value
        End Set
    End Property

    ' The folder changed on disk (FILEDO-0467, FILEDO-1614): read it again with the marks, the cursor and
    ' the scroll kept. Nothing happens while another read is on the way or the panel shows a message.
    Public Async Function Refresh(Optional skipIfBusy As Boolean = False) As Task
        ' One read at a time: watcher changes seen during a read ask for one more; periodic polls skip when busy.
        If Interlocked.Exchange(_refreshing, 1) = 1 Then
            If Not skipIfBusy Then _stale = True
            Return
        End If
        Try
            Do
                _stale = False
                Await RefreshOnce().ConfigureAwait(False)
            Loop While _stale
        Finally
            Interlocked.Exchange(_refreshing, 0)
        End Try
    End Function

    Private _refreshing As Integer
    Private _stale As Boolean

    Friend Function RefreshNow() As Task
        Return RefreshOnce()
    End Function

    Private Async Function RefreshOnce() As Task
        If Branch.IsActive Then Return
        Dim shown = Folder
        If String.IsNullOrEmpty(shown) OrElse Not String.Equals(shown, _pending, StringComparison.OrdinalIgnoreCase) OrElse
           (_messageState IsNot Nothing AndAlso _messageState <> "empty") Then Return
        Dim before = _raw
        Dim sortSnapshot = List.Sort
        Dim customColsSnapshot = List.IsCustomColumnsActive
        Dim reader = EffectiveReadFunc(shown)
        Dim outcome = Await TimedRead.RunAsync(shown, reader, CancellationToken.None, GiveUpAfter, GiveUpAfter + TimeSpan.FromSeconds(1),
                                               Sub()
                                               End Sub).ConfigureAwait(False)
        If outcome.Outcome <> ReadOutcome.Shown Then Return
        If SameItems(before, outcome.Result.Items) Then Return
        Dim sortedItems = outcome.Result.Items
        Dim sortedBy As PanelSort = Nothing
        If Not customColsSnapshot AndAlso sortedItems IsNot Nothing Then
            sortedItems = PanelSort.SortList(sortedItems, sortSnapshot)
            sortedBy = sortSnapshot
        End If
        _thumbnails?.CancelPending()
        Await Dispatcher.InvokeAsync(Sub()
                                         If before Is _raw AndAlso String.Equals(Folder, shown, StringComparison.OrdinalIgnoreCase) AndAlso
                                            String.Equals(_pending, shown, StringComparison.OrdinalIgnoreCase) Then ShowAgain(sortedItems, sortedBy)
                                     End Sub).Task.ConfigureAwait(False)
    End Function

    ' True when two reads returned the same entries (ignoring enumeration order) so a quiet network poll
    ' does not redraw the list or cancel pending thumbnails.
    Friend Shared Function SameItems(before As IReadOnlyList(Of PanelItem), after As IReadOnlyList(Of PanelItem)) As Boolean
        If before Is Nothing OrElse after Is Nothing Then Return False
        If before.Count <> after.Count Then Return False
        Dim inOrder = True
        For i = 0 To before.Count - 1
            If Not ItemsMatch(before(i), after(i)) Then
                inOrder = False
                Exit For
            End If
        Next
        If inOrder Then Return True
        Dim map As New Dictionary(Of String, PanelItem)(before.Count, StringComparer.OrdinalIgnoreCase)
        For Each item In before
            If Not map.TryAdd(item.IdentityKey, item) Then Return False
        Next
        For Each item In after
            Dim existing As PanelItem = Nothing
            If Not map.TryGetValue(item.IdentityKey, existing) OrElse Not ItemsMatch(existing, item) Then Return False
            map.Remove(item.IdentityKey)
        Next
        Return True
    End Function

    Private Shared Function ItemsMatch(a As PanelItem, b As PanelItem) As Boolean
        Return a.IsParent = b.IsParent AndAlso
               a.IsFolder = b.IsFolder AndAlso
               a.Size = b.Size AndAlso
               a.Modified = b.Modified AndAlso
               a.Attributes = b.Attributes AndAlso
               a.IsMissing = b.IsMissing AndAlso
               a.RemoteDriveType.Equals(b.RemoteDriveType) AndAlso
               String.Equals(a.Name, b.Name, StringComparison.Ordinal) AndAlso
               String.Equals(a.DisplayName, b.DisplayName, StringComparison.Ordinal) AndAlso
               String.Equals(a.IdentityKey, b.IdentityKey, StringComparison.OrdinalIgnoreCase)
    End Function

    Private Function EffectiveReadFunc(path As String) As Func(Of String, CancellationToken, FolderReader.Result)
        If WorkingListStore.IsWorkingListPath(path) Then
            Dim store = If(WorkingLists, WorkingListStore.ActiveStore)
            Return Function(p, t) If(store IsNot Nothing, store.ReadAsFolder(p), New FolderReader.Result(p, New List(Of PanelItem)(), 0, TimeSpan.Zero))
        End If
        Return ReadFunc
    End Function

    ' Friend so the self-test refreshes without a dispatcher.
    Friend Sub ShowAgain(items As List(Of PanelItem), Optional sortedBy As PanelSort = Nothing)
        _thumbnails?.CancelPending()
        Dim marked As New HashSet(Of String)(_raw.Where(Function(i) i.Marked).Select(Function(i) i.IdentityKey), StringComparer.OrdinalIgnoreCase)
        Dim cursor = List.CursorItem?.IdentityKey
        Dim at = List.CursorIndex
        Dim top = List.TopIndex
        _raw = If(items, New List(Of PanelItem)())
        For Each item In _raw
            item.Marked = marked.Contains(item.IdentityKey)
        Next
        _rawSortedBy = sortedBy
        SetListFromRaw(cursor)
        If cursor IsNot Nothing AndAlso Not String.Equals(List.CursorItem?.IdentityKey, cursor, StringComparison.OrdinalIgnoreCase) Then List.MoveCursor(at)
        List.ScrollTo(top)
        List.EnsureCursorVisible()
        TriggerColumnFill()
        If List.Items.All(Function(i) i.IsParent) Then
            Dim emptyKey = If(WorkingListStore.IsWorkingListPath(Folder), "wl.empty", "msg.empty")
            SetMessage("empty", CommanderText.T(emptyKey, _lang), False)
        ElseIf _messageState IsNot Nothing Then
            SetMessage(Nothing, Nothing, False)
        End If
    End Sub

    ' FILEDO-0466: ".." also in a drive root (it stays where it is).
    Public Property DotsInRoots As Boolean
        Get
            Return _dotsInRoots
        End Get
        Set(value As Boolean)
            If value = _dotsInRoots Then Return
            _dotsInRoots = value
            If String.IsNullOrEmpty(Folder) Then Return
            SetListFromRaw(List.CursorItem?.Name)
        End Set
    End Property

    Private Shared ReadOnly PathSeparators As Char() = {"\"c, "/"c}

    Private Shared Function CanUseAsciiFastPath(needle As String) As Boolean
        If String.IsNullOrEmpty(needle) Then Return False
        If Not System.Text.Ascii.IsValid(needle) Then Return False
        Dim lang = CultureInfo.CurrentCulture.TwoLetterISOLanguageName
        Return Not String.Equals(lang, "tr", StringComparison.OrdinalIgnoreCase) AndAlso
               Not String.Equals(lang, "az", StringComparison.OrdinalIgnoreCase) AndAlso
               Not String.Equals(lang, "cs", StringComparison.OrdinalIgnoreCase) AndAlso
               Not String.Equals(lang, "hu", StringComparison.OrdinalIgnoreCase) AndAlso
               Not String.Equals(lang, "da", StringComparison.OrdinalIgnoreCase) AndAlso
               Not String.Equals(lang, "nb", StringComparison.OrdinalIgnoreCase) AndAlso
               Not String.Equals(lang, "nn", StringComparison.OrdinalIgnoreCase) AndAlso
               Not String.Equals(lang, "sk", StringComparison.OrdinalIgnoreCase)
    End Function

    Private Shared Function ItemNameMatches(name As String, needle As String, containsMode As Boolean,
                                            asciiFastPath As Boolean, checkPathLeaf As Boolean) As Boolean
        If String.IsNullOrEmpty(needle) Then Return True
        If String.IsNullOrEmpty(name) Then Return False
        If asciiFastPath AndAlso System.Text.Ascii.IsValid(name) Then
            If containsMode Then Return name.IndexOf(needle, StringComparison.OrdinalIgnoreCase) >= 0
            If name.Length >= needle.Length AndAlso System.Text.Ascii.EqualsIgnoreCase(name.AsSpan(0, needle.Length), needle.AsSpan()) Then Return True
            If checkPathLeaf Then
                Dim lastSep = name.LastIndexOfAny(PathSeparators)
                If lastSep >= 0 AndAlso name.Length - (lastSep + 1) >= needle.Length Then
                    Return System.Text.Ascii.EqualsIgnoreCase(name.AsSpan(lastSep + 1, needle.Length), needle.AsSpan())
                End If
            End If
            Return False
        End If
        If containsMode Then Return name.IndexOf(needle, StringComparison.CurrentCultureIgnoreCase) >= 0
        If name.StartsWith(needle, StringComparison.CurrentCultureIgnoreCase) Then Return True
        If checkPathLeaf Then
            Dim lastSep = name.LastIndexOfAny(PathSeparators)
            If lastSep >= 0 AndAlso lastSep < name.Length - 1 Then
                Return name.AsSpan(lastSep + 1).StartsWith(needle.AsSpan(), StringComparison.CurrentCultureIgnoreCase)
            End If
        End If
        Return False
    End Function

    ' What the list shows of a read: hidden and system files when they are on, the kind filter
    ' (Ctrl+F10 .. Ctrl+F12) and the type-ahead filter; ".." and folders pass the kind filter, ".."
    ' passes the type-ahead filter.
    Public Function Filtered(items As List(Of PanelItem), Optional typed As String = Nothing) As List(Of PanelItem)
        Dim keptAllRaw = False
        Return FilteredInternal(items, typed, keptAllRaw)
    End Function

    Private Function FilteredInternal(items As List(Of PanelItem), typed As String, ByRef keptAllRaw As Boolean) As List(Of PanelItem)
        Dim source = If(items, New List(Of PanelItem)())
        Dim text = If(typed, _nameFilter)
        Dim hasText = text.Length > 0
        Dim startsStar = hasText AndAlso text.StartsWith("*", StringComparison.Ordinal)
        Dim containsMode = hasText AndAlso (MatchAnyPart OrElse startsStar)
        Dim needle = If(startsStar, text.Substring(1), text)
        Dim showHidden = _showHidden
        Dim hasKind = _kindFilter.Length > 0
        Dim onlyNames = _onlyNames
        Dim asciiFast = hasText AndAlso CanUseAsciiFastPath(needle)
        Dim checkPathLeaf = Branch.IsActive
        Dim addSyntheticParent = False
        If _dotsInRoots AndAlso Not String.IsNullOrEmpty(Folder) AndAlso FolderReader.IsRoot(Folder) Then
            Dim hasParent = False
            For idx = 0 To source.Count - 1
                If source(idx).IsParent Then
                    hasParent = True
                    Exit For
                End If
            Next
            addSyntheticParent = Not hasParent
        End If
        Dim initialCap = If(hasText OrElse hasKind OrElse onlyNames IsNot Nothing,
                            If(source.Count >= 4096, source.Count \ 4, Math.Min(source.Count, 256)),
                            source.Count + If(addSyntheticParent, 1, 0))
        Dim result As New List(Of PanelItem)(initialCap)
        If addSyntheticParent Then result.Add(PanelItem.Parent())
        Dim keptCount = 0
        For idx = 0 To source.Count - 1
            Dim i = source(idx)
            If i.IsParent Then
                result.Add(i)
                keptCount += 1
                Continue For
            End If
            If Not showHidden AndAlso (i.Attributes And (FileAttributes.Hidden Or FileAttributes.System)) <> 0 Then Continue For
            If hasKind AndAlso Not KindAllows(i) Then Continue For
            If onlyNames IsNot Nothing AndAlso Not onlyNames.Contains(i.Name) Then Continue For
            If hasText Then
                Dim matched = ItemNameMatches(i.Name, needle, containsMode, asciiFast, checkPathLeaf)
                If Not matched Then
                    Dim disp = i.DisplayName
                    If Not String.IsNullOrEmpty(disp) Then
                        matched = ItemNameMatches(disp, needle, containsMode, asciiFast, checkPathLeaf)
                    End If
                End If
                If Not matched Then Continue For
            End If
            result.Add(i)
            keptCount += 1
        Next
        keptAllRaw = Not addSyntheticParent AndAlso keptCount = source.Count
        Return result
    End Function

    ' ---- typing and kind filters (FILEDO-0402) -----------------------------------------------------

    Public Const ProgramsFilter As String = "programs"
    Private Shared ReadOnly ProgramExtensions As String() = {"exe", "com", "bat", "cmd", "ps1", "msi", "lnk", "pif"}
    Private _nameFilter As String = ""
    Private _kindFilter As String = ""
    Private _jumpText As String = ""

    ' Raised when the type-ahead filter, the jump text or the kind filter changed.
    Public Event TypingChanged As EventHandler

    ' A typed name matches by its start; a leading "*" matches anywhere; case does not count.
    ' For relative sub-paths (branch view), also checks the leaf file name so typing "alpha" matches "sub\alpha.txt".
    Public Shared Function NameMatches(name As String, typed As String, Optional anyPart As Boolean = False) As Boolean
        If String.IsNullOrEmpty(typed) Then Return True
        Dim startsStar = typed.StartsWith("*", StringComparison.Ordinal)
        Dim needle = If(startsStar, typed.Substring(1), typed)
        Return ItemNameMatches(name, needle, anyPart OrElse startsStar, CanUseAsciiFastPath(needle), True)
    End Function

    ' Whether a name fits one of the patterns ("*.jpg *.png" or "*.jpg;*.png").
    Public Shared Function MaskMatches(name As String, mask As String) As Boolean
        For Each pattern In If(mask, "").Split({" "c, ";"c}, StringSplitOptions.RemoveEmptyEntries)
            If IO.Enumeration.FileSystemName.MatchesSimpleExpression(pattern, name, True) Then Return True
        Next
        Return False
    End Function

    Private Function KindAllows(i As PanelItem) As Boolean
        If _kindFilter.Length = 0 OrElse i.IsParent OrElse i.IsFolder Then Return True
        If _kindFilter = ProgramsFilter Then Return ProgramExtensions.Contains(i.Ext.ToLowerInvariant())
        Return MaskMatches(i.Name, _kindFilter)
    End Function

    ' The type-ahead filter: the list shows ".." and the names that match; the cursor goes to the
    ' first match. The list keeps the focus - it is a state of the list, not a text field.
    Public Property NameFilter As String
        Get
            Return _nameFilter
        End Get
        Set(value As String)
            Dim v = If(value, "")
            If v = _nameFilter Then Return
            _nameFilter = v
            Refilter()
            RaiseEvent TypingChanged(Me, EventArgs.Empty)
        End Set
    End Property

    ' The jump text: the cursor goes to the first name that matches; the list is not filtered.
    Public Property JumpText As String
        Get
            Return _jumpText
        End Get
        Set(value As String)
            _jumpText = If(value, "")
            If _jumpText.Length > 0 Then
                Dim at = List.FindTyped(_jumpText)
                If at >= 0 Then List.MoveCursor(at)
            End If
            RaiseEvent TypingChanged(Me, EventArgs.Empty)
        End Set
    End Property

    ' "" = all files; ProgramsFilter = programs only; otherwise a name pattern.
    Public Property KindFilter As String
        Get
            Return _kindFilter
        End Get
        Set(value As String)
            Dim v = If(value, "")
            If v = _kindFilter Then Return
            _kindFilter = v
            Refilter()
            RaiseEvent TypingChanged(Me, EventArgs.Empty)
        End Set
    End Property

    ' "Show only the selected" (FILEDO-0430): the names the list keeps; Nothing = every name. A new
    ' folder clears it.
    Private _onlyNames As HashSet(Of String)

    Public Property OnlyNames As HashSet(Of String)
        Get
            Return _onlyNames
        End Get
        Set(value As HashSet(Of String))
            If value Is Nothing AndAlso _onlyNames Is Nothing Then Return
            _onlyNames = value
            Refilter()
        End Set
    End Property

    ' Every row of the folder as read, the filtered-out ones too.
    Friend ReadOnly Property Raw As IReadOnlyList(Of PanelItem)
        Get
            Return _raw
        End Get
    End Property

    ' How many rows typed text would leave (".." not counted) - a key that leaves none is not taken.
    Public Function MatchCount(typed As String) As Integer
        Dim matched = Filtered(_raw, typed)
        Dim count = 0
        For idx = 0 To matched.Count - 1
            If Not matched(idx).IsParent Then count += 1
        Next
        Return count
    End Function

    Private Sub Refilter()
        Dim keep = List.CursorItem?.Name
        SetListFromRaw(keep)
        If _nameFilter.Length > 0 AndAlso (List.CursorItem Is Nothing OrElse List.CursorItem.IsParent) Then
            Dim at = List.FindTyped(_nameFilter)
            If at >= 0 Then List.MoveCursor(at)
        End If
    End Sub

    Private Shared Function DarkScrollBarTemplate() As ControlTemplate
        Const xaml = "<ControlTemplate xmlns='http://schemas.microsoft.com/winfx/2006/xaml/presentation' " &
                     "xmlns:x='http://schemas.microsoft.com/winfx/2006/xaml' TargetType='ScrollBar'>" &
                     "<Grid Background='{TemplateBinding Background}' Width='{TemplateBinding Width}'>" &
                     "<Track x:Name='PART_Track' IsDirectionReversed='True'>" &
                     "<Track.Thumb><Thumb Margin='2' Background='{TemplateBinding BorderBrush}'/></Track.Thumb>" &
                     "</Track></Grid></ControlTemplate>"
        Return DirectCast(System.Windows.Markup.XamlReader.Parse(xaml), ControlTemplate)
    End Function

    Private Sub SyncScrollBar()
        _syncing = True
        Try
            Dim rows = List.VisibleRows
            If List.ViewMode = PanelViewMode.Thumbnails Then
                Dim cols = List.ThumbnailColumns
                Dim totalRows = If(List.Items.Count = 0, 0, (List.Items.Count - 1) \ cols + 1)
                ScrollBar.Maximum = Math.Max(0, (totalRows - rows) * cols)
                ScrollBar.ViewportSize = rows * cols
                ScrollBar.LargeChange = Math.Max(cols, rows * cols)
                ScrollBar.SmallChange = cols
            ElseIf List.ViewMode = PanelViewMode.Brief Then
                Dim lastStart = If(List.Items.Count = 0, 0, Math.Max(0, ((List.Items.Count - 1) \ rows - List.BriefColumns + 1) * rows))
                ScrollBar.Maximum = lastStart
                ScrollBar.ViewportSize = List.VisibleCount
                ScrollBar.LargeChange = Math.Max(1, List.VisibleCount - 1)
                ScrollBar.SmallChange = rows
            Else
                ScrollBar.Maximum = Math.Max(0, List.Items.Count - rows)
                ScrollBar.ViewportSize = List.VisibleCount
                ScrollBar.LargeChange = Math.Max(1, List.VisibleCount - 1)
                ScrollBar.SmallChange = 1
            End If
            ScrollBar.Value = List.TopIndex
        Finally
            _syncing = False
        End Try
    End Sub

    Private Sub OnOpen(sender As Object, item As PanelItem)
        If String.IsNullOrEmpty(Folder) Then Return
        If Branch.IsActive Then
            If item.IsParent Then ExitBranchView(True)
            Return
        End If
        If WorkingListStore.IsWorkingListPath(Folder) Then
            If Not item.IsParent AndAlso Not String.IsNullOrEmpty(item.FullPath) Then Go(item.FullPath, Nothing)
            Return
        End If
        If item.IsParent Then
            GoUp()
        ElseIf Not String.IsNullOrEmpty(item.RemoteResourceId) AndAlso DevicePlace.IsListPath(Folder) Then
            Go(DevicePlace.PathOf(item.RemoteResourceId), Nothing)
        Else
            Go(Path.Combine(Folder, item.Name), Nothing)
        End If
    End Sub

    Private Sub Go(folder As String, cursorName As String)
        folder = DevicePlace.Resolve(NetworkDevices.Redirect(folder))
        Dim nav = Navigator
        If nav IsNot Nothing Then
            nav(folder, cursorName)
        Else
            Dim pending = ShowFolder(folder, cursorName)
        End If
    End Sub

    ' The folder above the one shown (or the one a message speaks of), with the cursor on the folder left.
    Public Sub GoUp()
        If Branch.IsActive Then
            ExitBranchView(True)
            Return
        End If
        If _messageState = "invalid" Then
            If Not String.IsNullOrEmpty(Folder) Then Go(Folder, Nothing)
            Return
        End If
        Dim from = If(_messageState IsNot Nothing AndAlso Not String.IsNullOrEmpty(_pending), _pending, Folder)
        If String.IsNullOrEmpty(from) OrElse WorkingListStore.IsWorkingListPath(from) Then Return
        Dim full As String
        Try
            full = Path.GetFullPath(from).TrimEnd("\"c)
        Catch
            Return
        End Try
        Dim addonId As String = Nothing, addonInner As String = Nothing
        If AddonPlace.Split(full, addonId, addonInner) AndAlso addonInner.Length = 0 Then Return
        ' FILEDO-1652: a linked device's list is a root; its folders' tops lead back to it.
        If DevicePlace.IsListPath(full) Then
            If _messageState IsNot Nothing AndAlso Not String.IsNullOrEmpty(Folder) AndAlso Not DevicePlace.IsListPath(Folder) Then Go(Folder, Nothing)
            Return
        End If
        Dim cursor As String = Nothing
        Dim list = DevicePlace.ListAbove(full, cursor)
        If list IsNot Nothing Then
            Go(list, cursor)
            Return
        End If
        Dim parent = Path.GetDirectoryName(full)
        If String.IsNullOrEmpty(parent) Then parent = NetworkDevices.ServerAbove(full)
        If String.IsNullOrEmpty(parent) Then Return
        Go(parent, Path.GetFileName(full))
    End Sub

    Public Sub Retry()
        If _messageState = "invalid" Then Return
        Dim target = If(String.IsNullOrEmpty(_pending), Folder, _pending)
        If String.IsNullOrEmpty(target) Then Return
        Dim pending = ShowFolder(target, List.CursorItem?.Name, keepMarks:=True, isRetry:=True)
    End Sub

    ' Stores the typed PIN in session memory, clears the box and returns the target folder to reread (Nothing when empty or not a device folder).
    Friend Function StoreTypedPin() As String
        If _messageState <> "pin" Then Return Nothing
        Dim pin = PinBox.Password
        If String.IsNullOrEmpty(pin) Then Return Nothing
        PinBox.Clear()
        Dim target = If(String.IsNullOrEmpty(_pending), Folder, _pending)
        Dim resourceId As String = Nothing, inner As String = Nothing
        If Not DevicePlace.Split(target, resourceId, inner) Then Return Nothing
        Dim entry = DeviceSessions.EntryId()
        If entry IsNot Nothing Then
            DevicePins.Put(entry, resourceId, pin)
            DeviceSessions.Drop(resourceId)
        End If
        Return target
    End Function

    ' Submits the typed PIN for the pending device folder, keeping it in session memory only, and rereads.
    Public Sub SubmitPin()
        Dim target = StoreTypedPin()
        If String.IsNullOrEmpty(target) Then Return
        Dim pending = ShowFolder(target, List.CursorItem?.Name, keepMarks:=True)
    End Sub

    Private Sub CancelBranchScanInternal()
        Dim prev = Interlocked.Exchange(_branchCts, Nothing)
        If prev IsNot Nothing Then
            prev.Cancel()
            prev.Dispose()
        End If
    End Sub

    ' Stops an active branch scan, keeping whatever items were already collected.
    Public Sub StopBranchScan()
        CancelBranchScanInternal()
        If Not Branch.IsActive OrElse Not Branch.IsScanning Then Return
        Branch.IsScanning = False
        Branch.IsCancelled = True
        RaiseEvent BranchChanged(Me, EventArgs.Empty)
    End Sub

    ' Leaves branch view and optionally reloads the saved normal folder with its prior cursor.
    Public Sub ExitBranchView(Optional reloadFolder As Boolean = True)
        Interlocked.Increment(_branchGeneration)
        CancelBranchScanInternal()
        If Not Branch.IsActive Then Return
        Dim restoreFolder = If(Not String.IsNullOrEmpty(Branch.RestoreFolder), Branch.RestoreFolder, Folder)
        Dim restoreCursor = Branch.RestoreCursor
        Branch.Reset()
        ClearTyping()
        RaiseEvent BranchChanged(Me, EventArgs.Empty)
        If reloadFolder AndAlso Not String.IsNullOrEmpty(restoreFolder) Then
            Dim pending = ShowFolder(restoreFolder, restoreCursor)
        End If
    End Sub

    ' Applies a completed BranchViewResult synchronously (used by BeginBranchView and self-tests without a dispatcher).
    Friend Sub ApplyBranchResult(result As BranchViewResult, rootFolder As String, isSelectedScope As Boolean,
                                 Optional restoreFolder As String = Nothing, Optional restoreCursor As String = Nothing,
                                 Optional scopeFolders As IEnumerable(Of String) = Nothing,
                                 Optional sortedBy As PanelSort = Nothing,
                                 Optional preserveUiState As Boolean = False)
        CancelBranchScanInternal()
        Dim keepCursor As String = Nothing
        Dim top = 0
        Dim marked As HashSet(Of String) = Nothing
        If preserveUiState Then
            keepCursor = List.CursorItem?.IdentityKey
            top = List.TopIndex
            For idx = 0 To _raw.Count - 1
                Dim existing = _raw(idx)
                If existing.Marked Then
                    If marked Is Nothing Then marked = New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
                    marked.Add(existing.IdentityKey)
                End If
            Next
        End If
        If Not Branch.IsActive Then
            Branch.RestoreFolder = If(Not String.IsNullOrEmpty(restoreFolder), restoreFolder, If(Not String.IsNullOrEmpty(Folder), Folder, rootFolder))
            Branch.RestoreCursor = restoreCursor
        End If
        Branch.IsActive = True
        Branch.RootFolder = rootFolder
        Branch.IsSelectedScope = isSelectedScope
        Branch.ScopeFolders = If(scopeFolders, {rootFolder}).Where(Function(f) Not String.IsNullOrWhiteSpace(f)).ToList()
        Branch.IsScanning = False
        Branch.IsCancelled = result.WasCancelled
        Branch.IsTruncated = result.WasTruncated
        Branch.MaxItems = result.MaxItems
        Branch.UnreadableCount = result.UnreadableCount
        Branch.ReparseSkippedCount = result.ReparseSkippedCount
        Branch.FileCount = result.Items.Count
        Folder = rootFolder
        _pending = rootFolder
        _raw = New List(Of PanelItem)(result.Items.Count + 1)
        _raw.Add(PanelItem.Parent())
        _raw.AddRange(result.Items)
        If marked IsNot Nothing Then
            For idx = 1 To _raw.Count - 1
                Dim item = _raw(idx)
                If marked.Contains(item.IdentityKey) Then item.Marked = True
            Next
        End If
        _rawSortedBy = sortedBy
        SetListFromRaw(keepCursor)
        If preserveUiState Then List.ScrollTo(top)
        If List.Items.All(Function(i) i.IsParent) AndAlso Not result.WasCancelled Then
            SetMessage("empty", CommanderText.T("branch.empty", _lang), False)
        Else
            SetMessage(Nothing, Nothing, False)
        End If
        RaiseEvent BranchChanged(Me, EventArgs.Empty)
    End Sub

    ' Starts background recursive enumeration into flat branch view with bounded memory and cooperative stop.
    Public Async Function BeginBranchView(rootFolder As String,
                                          scopeFolders As IEnumerable(Of String),
                                          isSelectedScope As Boolean,
                                          Optional options As BranchViewOptions = Nothing,
                                          Optional cursorToRestore As String = Nothing) As Task(Of BranchViewResult)
        Dim prevRead = Interlocked.Exchange(_cts, Nothing)
        If prevRead IsNot Nothing Then
            prevRead.Cancel()
            prevRead.Dispose()
        End If
        ClearConnectingCts(cancel:=True)
        _connectingDeviceId = ""
        _connectingLabel = ""
        CancelBranchScanInternal()
        _thumbnails?.CancelPending()

        Dim scanOpts As BranchViewOptions
        If options Is Nothing Then
            scanOpts = New BranchViewOptions() With {
                .IncludeHidden = _showHidden,
                .ProgressiveBatching = True
            }
        Else
            scanOpts = options.Clone()
            scanOpts.ProgressiveBatching = options.ProgressiveBatching OrElse (options.BatchSize >= BranchViewOptions.DefaultBatchSize)
        End If
        Dim scopes = If(scopeFolders, {rootFolder}).Where(Function(f) Not String.IsNullOrWhiteSpace(f)).ToList()
        If scopes.Count = 0 AndAlso Not String.IsNullOrWhiteSpace(rootFolder) Then scopes.Add(rootFolder)

        Dim generation = Interlocked.Increment(_branchGeneration)
        Dim cts As New CancellationTokenSource()
        _branchCts = cts
        Dim token = cts.Token

        Dim priorFolder = If(Branch.IsActive AndAlso Not String.IsNullOrEmpty(Branch.RestoreFolder), Branch.RestoreFolder, If(Not String.IsNullOrEmpty(Folder), Folder, rootFolder))
        Dim priorCursor = If(Branch.IsActive, Branch.RestoreCursor, cursorToRestore)

        ClearTyping()
        Branch.IsActive = True
        Branch.RootFolder = rootFolder
        Branch.ScopeFolders = scopes
        Branch.IsSelectedScope = isSelectedScope
        Branch.RestoreFolder = priorFolder
        Branch.RestoreCursor = priorCursor
        Branch.IsScanning = True
        Branch.IsCancelled = False
        Branch.IsTruncated = False
        Branch.MaxItems = Math.Max(1, scanOpts.MaxItems)
        Branch.UnreadableCount = 0
        Branch.ReparseSkippedCount = 0
        Branch.FileCount = 0

        Folder = rootFolder
        _pending = rootFolder
        _raw = New List(Of PanelItem) From {PanelItem.Parent()}
        _rawSortedBy = List.Sort
        SetListFromRaw()
        SetMessage(Nothing, Nothing, False)
        RaiseEvent BranchChanged(Me, EventArgs.Empty)

        Dim sortSnapshot = List.Sort
        Dim customColsSnapshot = List.IsCustomColumnsActive
        Dim scanner = If(BranchScanFunc, AddressOf BranchViewScanner.Scan)

        Dim batchGate As New Object()
        Dim pendingBatches As New List(Of List(Of PanelItem))()
        Dim latestProgress As New BranchViewProgress()
        Dim hasPendingProgress = False
        Dim dispatchScheduled = False

        Dim onBatch As Action(Of List(Of PanelItem), BranchViewProgress) =
            Sub(batch, progress)
                If token.IsCancellationRequested OrElse Volatile.Read(_branchGeneration) <> generation Then Return
                Dim shouldDispatch = False
                SyncLock batchGate
                    If batch IsNot Nothing AndAlso batch.Count > 0 Then
                        pendingBatches.Add(batch)
                    End If
                    latestProgress = progress
                    hasPendingProgress = True
                    If Not dispatchScheduled Then
                        dispatchScheduled = True
                        shouldDispatch = True
                    End If
                End SyncLock
                If Not shouldDispatch Then Return
                Dispatcher.BeginInvoke(System.Windows.Threading.DispatcherPriority.Background,
                                       Sub()
                                           Dim drained As List(Of List(Of PanelItem)) = Nothing
                                           Dim progressSnapshot As New BranchViewProgress()
                                           Dim haveProgress = False
                                           SyncLock batchGate
                                               dispatchScheduled = False
                                               If pendingBatches.Count > 0 Then
                                                   drained = pendingBatches
                                                   pendingBatches = New List(Of List(Of PanelItem))()
                                               End If
                                               progressSnapshot = latestProgress
                                               haveProgress = hasPendingProgress
                                               hasPendingProgress = False
                                           End SyncLock
                                           If token.IsCancellationRequested OrElse Volatile.Read(_branchGeneration) <> generation OrElse Not Branch.IsActive OrElse Not Branch.IsScanning Then Return
                                           If Not haveProgress Then Return
                                           Branch.FileCount = progressSnapshot.FileCount
                                           Branch.UnreadableCount = progressSnapshot.UnreadableCount
                                           Branch.ReparseSkippedCount = progressSnapshot.ReparseSkippedCount
                                           Branch.IsTruncated = progressSnapshot.WasTruncated
                                           If drained IsNot Nothing Then
                                               Dim keepCursor = List.CursorItem?.IdentityKey
                                               Dim top = List.TopIndex
                                               For Each b In drained
                                                   _raw.AddRange(b)
                                               Next
                                               _rawSortedBy = Nothing
                                               Dim keptAllRaw = False
                                               Dim shown = FilteredInternal(_raw, Nothing, keptAllRaw)
                                               _inPanelViewSetItems = True
                                               Try
                                                   List.SetItems(shown, keepCursor, alreadySorted:=True)
                                               Finally
                                                   _inPanelViewSetItems = False
                                               End Try
                                               _lastListItems = List.Items
                                               _listMatchesRaw = keptAllRaw
                                               List.ScrollTo(top)
                                           End If
                                           RaiseEvent BranchChanged(Me, EventArgs.Empty)
                                       End Sub)
            End Sub

        Dim outcome = Await Task.Run(Function() As (Result As BranchViewResult, SortedBy As PanelSort)
                                         Dim scanRes = scanner(rootFolder, scopes, token, scanOpts, onBatch)
                                         If Volatile.Read(_branchGeneration) = generation AndAlso Not customColsSnapshot AndAlso
                                            scanRes IsNot Nothing AndAlso scanRes.Items IsNot Nothing Then
                                             Dim sortedItems = PanelSort.SortList(scanRes.Items, sortSnapshot)
                                             If Not ReferenceEquals(sortedItems, scanRes.Items) Then
                                                 scanRes = New BranchViewResult(scanRes.RootFolder, sortedItems, scanRes.UnreadableCount,
                                                                                scanRes.ReparseSkippedCount, scanRes.WasCancelled,
                                                                                scanRes.WasTruncated, scanRes.MaxItems, scanRes.Elapsed)
                                             End If
                                             Return (scanRes, sortSnapshot)
                                         End If
                                         Return (scanRes, CType(Nothing, PanelSort))
                                     End Function).ConfigureAwait(False)
        Dim result = outcome.Result
        Dim sortedBy = outcome.SortedBy
        Await Dispatcher.InvokeAsync(Sub()
                                         If Volatile.Read(_branchGeneration) <> generation OrElse Not Branch.IsActive Then Return
                                         ApplyBranchResult(result, rootFolder, isSelectedScope, priorFolder, priorCursor, scopes,
                                                           sortedBy:=sortedBy, preserveUiState:=True)
                                     End Sub).Task.ConfigureAwait(False)
        Return result
    End Function

    ' Reads a folder off the screen thread and shows it; a later call cancels an earlier read. The
    ' rows reach the screen thread through its queue (never a blocking Invoke). The result is the
    ' read (its ErrorCode says why it failed), or Nothing when it was replaced or did not answer.
    Public Async Function ShowFolder(path As String, Optional cursorName As String = Nothing,
                                     Optional keepMarks As Boolean = False,
                                     Optional isRetry As Boolean = False,
                                     Optional connectingDeviceId As String = Nothing,
                                     Optional connectingLabel As String = Nothing) As Task(Of FolderReader.Result)
        If Branch.IsActive Then
            Interlocked.Increment(_branchGeneration)
            CancelBranchScanInternal()
            Branch.Reset()
            RaiseEvent BranchChanged(Me, EventArgs.Empty)
        End If
        If Not String.IsNullOrEmpty(connectingDeviceId) Then
            ClearConnectingCts(cancel:=False)
        Else
            ClearConnectingCts(cancel:=True)
            _connectingDeviceId = ""
            _connectingLabel = ""
        End If
        Dim cts As New CancellationTokenSource()
        Dim previous = Interlocked.Exchange(_cts, cts)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
        _thumbnails?.CancelPending()
        _columnFiller?.Cancel()
        PinBox.Clear()
        _pending = path
        Dim token = cts.Token
        Dim isDevice = DevicePlace.IsListPath(path) OrElse DevicePlace.IsDevicePath(path)
        Dim wakes = Not WorkingListStore.IsWorkingListPath(path) AndAlso NetworkPlaces.Wakes(path)
        Dim giveUp = If(wakes, GiveUpAfter + WakeExtra, GiveUpAfter)
        If isDevice Then
            Dim minDeviceGiveUp = TimeSpan.FromMilliseconds(CommanderExchange.ListTimeoutMs) + TimeSpan.FromSeconds(10)
            If minDeviceGiveUp > giveUp Then giveUp = minDeviceGiveUp
            _connectingDeviceId = If(Not String.IsNullOrEmpty(connectingDeviceId), connectingDeviceId, If(DevicePlace.DeviceIdOf(path), ""))
            _connectingLabel = If(Not String.IsNullOrEmpty(connectingLabel), connectingLabel, DevicePlace.DisplayPath(path, _lang))
            SetMessage("connecting", ConnectingMessageText(_connectingLabel), False)
        End If
        If AddonPlace.IsAddonPath(path) Then
            Dim addonId As String = Nothing, addonInner As String = Nothing
            If AddonPlace.Split(path, addonId, addonInner) Then
                Dim addonHost = AddonRegistry.HostOf(addonId)
                If addonHost IsNot Nothing Then
                    Dim addonGiveUp = addonHost.EffectiveLimit() + TimeSpan.FromSeconds(2)
                    If addonGiveUp > giveUp Then giveUp = addonGiveUp
                End If
            End If
        End If
        Dim baseReader = EffectiveReadFunc(path)
        Dim reader = baseReader
        If isRetry AndAlso (DevicePlace.IsDevicePath(path) OrElse DevicePlace.IsListPath(path)) Then
            Dim prepare = BeforeDeviceRetryAsync
            If prepare IsNot Nothing Then
                reader = Function(p As String, t As CancellationToken) As FolderReader.Result
                             Try
                                 prepare.Invoke(p, t).GetAwaiter().GetResult()
                             Catch ex As OperationCanceledException When t.IsCancellationRequested
                                 Return Nothing
                             Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                                 ' proceed to read so the panel shows the real failure
                             End Try
                             Return baseReader(p, t)
                         End Function
            End If
        End If
        Dim sortSnapshot = List.Sort
        Dim customColsSnapshot = List.IsCustomColumnsActive
        Dim outcome = Await TimedRead.RunAsync(path, reader, token, WaitingAfter, giveUp,
            Sub() Dispatcher.BeginInvoke(Sub()
                                             If token.IsCancellationRequested OrElse isDevice Then Return
                                             SetMessage("waiting", String.Format(CommanderText.T("msg.waiting", _lang), DevicePlace.DisplayPath(path, _lang)), False)
                                             If wakes Then WakeLater(path, token)
                                         End Sub)).ConfigureAwait(False)
        If outcome.Outcome = ReadOutcome.Superseded OrElse token.IsCancellationRequested Then Return Nothing
        Dim sortedBy As PanelSort = Nothing
        If outcome.Outcome = ReadOutcome.Shown AndAlso Not customColsSnapshot AndAlso
           outcome.Result IsNot Nothing AndAlso outcome.Result.Items IsNot Nothing Then
            Dim r = outcome.Result
            Dim sortedItems = PanelSort.SortList(r.Items, sortSnapshot)
            If Not ReferenceEquals(sortedItems, r.Items) Then
                Dim sortedResult As New FolderReader.Result(r.Folder, sortedItems, r.ErrorCode, r.Elapsed) With {
                    .Problem = r.Problem,
                    .NeedsPin = r.NeedsPin
                }
                outcome = New TimedReadResult(outcome.Outcome, outcome.Folder, sortedResult)
            End If
            sortedBy = sortSnapshot
        End If
        If token.IsCancellationRequested Then Return Nothing
        Await Dispatcher.InvokeAsync(Sub() Apply(outcome, cursorName, keepMarks, sortedBy)).Task.ConfigureAwait(False)
        Return outcome.Result
    End Function

    ' A network folder still not read after a while is taken to be waking up.
    Private Async Sub WakeLater(path As String, token As CancellationToken)
        Dim wait = WakingAfter - WaitingAfter
        If wait > TimeSpan.Zero Then Await Task.Delay(wait)
        If Not token.IsCancellationRequested AndAlso _messageState = "waiting" Then ShowWaking(path)
    End Sub

    Friend Sub ShowWaking(path As String)
        SetMessage("waking", String.Format(CommanderText.T("msg.waking", _lang), path), False)
    End Sub

    ' Shows what a timed read came to. Public so the self-test applies an outcome without a dispatcher.
    Public Sub Apply(outcome As TimedReadResult, cursorName As String, Optional keepMarks As Boolean = False, Optional sortedBy As PanelSort = Nothing)
        ClearConnectingCts(cancel:=False)
        _connectingDeviceId = ""
        _connectingLabel = ""
        _pending = outcome.Folder
        Select Case outcome.Outcome
            Case ReadOutcome.Shown
                Dim result = outcome.Result
                If Not String.Equals(Folder, result.Folder, StringComparison.OrdinalIgnoreCase) Then
                    ClearTyping()
                ElseIf keepMarks Then
                    ' A reread of the shown folder (Ctrl+R) brings fresh rows: carry the marks over.
                    Dim marked As New HashSet(Of String)(_raw.Where(Function(i) i.Marked).Select(Function(i) i.IdentityKey), StringComparer.OrdinalIgnoreCase)
                    For Each item In result.Items
                        item.Marked = marked.Contains(item.IdentityKey)
                    Next
                End If
                Folder = result.Folder
                _raw = result.Items
                _rawSortedBy = sortedBy
                _thumbnails?.BeginFolder(result.Folder)
                If ThumbnailPanelView.ShouldAutoSwitch(result.Items, ThumbnailAutoSwitchEnabled, ThumbnailAutoSwitchThresholdPercent) Then
                    If List.ViewMode <> PanelViewMode.Thumbnails Then
                        _autoSwitchedThumbnails = True
                        List.ViewMode = PanelViewMode.Thumbnails
                    End If
                ElseIf _autoSwitchedThumbnails Then
                    _autoSwitchedThumbnails = False
                    List.ViewMode = _userViewMode
                End If
                SetListFromRaw(cursorName)
                TriggerColumnFill()
                If List.Items.All(Function(i) i.IsParent) Then
                    Dim emptyKey = If(WorkingListStore.IsWorkingListPath(result.Folder), "wl.empty", "msg.empty")
                    SetMessage("empty", CommanderText.T(emptyKey, _lang), False)
                Else
                    SetMessage(Nothing, Nothing, False)
                End If
                RaiseEvent FolderShown(Me, result)
            Case ReadOutcome.NoAnswer
                ResetColumnSortThrottle()
                Folder = outcome.Folder
                _raw = New List(Of PanelItem)()
                _rawSortedBy = List.Sort
                List.SetItems(New List(Of PanelItem)())
                _lastListItems = List.Items
                _listMatchesRaw = True
                SetMessage("noanswer", String.Format(CommanderText.T("msg.noanswer", _lang), DevicePlace.DisplayPath(outcome.Folder, _lang)), True)
            Case ReadOutcome.Unreadable
                ResetColumnSortThrottle()
                Folder = outcome.Folder
                _raw = New List(Of PanelItem)()
                _rawSortedBy = List.Sort
                List.SetItems(New List(Of PanelItem)())
                _lastListItems = List.Items
                _listMatchesRaw = True
                Dim code = If(outcome.Result Is Nothing, 0, outcome.Result.ErrorCode)
                Dim words = If(outcome.Result?.Problem, TimedRead.ErrorText(code, _lang))
                ' A device's folder is named by its device, not spelled as its inner path.
                Dim shown = If(DevicePlace.IsDevicePath(outcome.Folder) OrElse DevicePlace.IsListPath(outcome.Folder), DevicePlace.Caption(outcome.Folder), outcome.Folder)
                Dim state = If(outcome.Result IsNot Nothing AndAlso outcome.Result.NeedsPin, "pin", "unreadable")
                SetMessage(state, shown & Environment.NewLine & words, True)
        End Select
    End Sub

    ' Shows an invalid-path message without overwriting Folder or prepending the installation directory.
    Public Sub ShowInvalidPath(rawPath As String)
        Dim previous = Interlocked.Exchange(_cts, Nothing)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
        ClearConnectingCts(cancel:=True)
        _connectingDeviceId = ""
        _connectingLabel = ""
        _thumbnails?.CancelPending()
        _columnFiller?.Cancel()
        PinBox.Clear()
        _pending = rawPath
        _raw = New List(Of PanelItem)()
        _rawSortedBy = List.Sort
        List.SetItems(New List(Of PanelItem)())
        _lastListItems = List.Items
        _listMatchesRaw = True
        SetMessage("invalid", rawPath & Environment.NewLine & CommanderText.T("msg.invalid", _lang), True)
    End Sub

    ' A new folder starts with no type-ahead filter and no jump text (the kind filter stays).
    Public Sub ClearTyping()
        If _nameFilter.Length = 0 AndAlso _jumpText.Length = 0 Then Return
        _nameFilter = ""
        _jumpText = ""
        RaiseEvent TypingChanged(Me, EventArgs.Empty)
    End Sub

    Private Sub SetMessage(state As String, text As String, withButtons As Boolean)
        Dim hadFocus = MessagePanel.IsKeyboardFocusWithin
        _messageState = state
        PinBox.Clear()
        If state Is Nothing Then
            PinRow.Visibility = Visibility.Collapsed
            MessagePanel.Visibility = Visibility.Collapsed
            If hadFocus Then List.Focus()
        Else
            Dim askPin = (state = "pin")
            MessageText.Text = text
            PinRow.Visibility = If(askPin, Visibility.Visible, Visibility.Collapsed)
            If askPin Then PinOpenButton.IsEnabled = False
            RetryButton.Visibility = If(withButtons AndAlso state <> "invalid" AndAlso Not askPin, Visibility.Visible, Visibility.Collapsed)
            UpButton.Visibility = If(withButtons, Visibility.Visible, Visibility.Collapsed)
            DrivesButton.Visibility = If(withButtons, Visibility.Visible, Visibility.Collapsed)
            HistoryButton.Visibility = If(withButtons, Visibility.Visible, Visibility.Collapsed)
            ' "Empty" is a quiet note under the ".." row; it takes no clicks.
            MessagePanel.IsHitTestVisible = withButtons
            MessagePanel.BorderThickness = New Thickness(If(state = "empty", 0, 1))
            MessagePanel.Visibility = Visibility.Visible
            If hadFocus AndAlso Not withButtons Then List.Focus()
        End If
        RaiseEvent MessageChanged(Me, EventArgs.Empty)
    End Sub
End Class

' One panel with everything above and below its list (FILEDO-0401): the drive bar, the folder tabs,
' the path line, the list with its messages, the Ctrl+L info strip and the bottom line. The border
' shows which panel is active.
Public NotInheritable Class PanelHost
    Inherits Border

    Public ReadOnly Property View As PanelView
    Public ReadOnly Property State As PanelState
    Public ReadOnly Property DriveButtons As WrapPanel
    Public ReadOnly Property DriveText As TextBlock
    Public ReadOnly Property TabStrip As StackPanel
    Friend ReadOnly Property AddTabButton As Button
    Public ReadOnly Property PathCrumbs As StackPanel
    Public ReadOnly Property PathEditor As TextBox
    Public ReadOnly Property InfoStrip As Border
    Public ReadOnly Property InfoText As TextBlock
    Public ReadOnly Property InfoAction As Button
    Public ReadOnly Property InfoSecondaryAction As Button
    Public ReadOnly Property StatusLine As TextBlock
    Public ReadOnly Property TypingStrip As Border
    Public ReadOnly Property TypingText As TextBlock

    ' Raised when the user works in this panel (it becomes the active one).
    Public Event Activated As EventHandler
    ' Raised when anything worth keeping changed (tabs, folder, view, sorting, widths).
    Public Event StateChanged As EventHandler
    ' The hotlist button of the path line was pressed.
    Public Event HotlistRequested As EventHandler
    Public ReadOnly Property HotlistButton As Button
    ' FILEDO-0583: the history button of the path line, and the pinned folders' row under the tabs.
    Public Event HistoryRequested As EventHandler
    Public ReadOnly Property HistoryButton As Button
    Public Event FolderVisited(folder As String)
    Public Event PinToggleRequested(folder As String)
    Public Event PinMoveRequested(folder As String, delta As Integer)
    Public ReadOnly Property PinStrip As WrapPanel
    Private _pins As PinnedFolders

    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _lang As String
    Private ReadOnly _culture As CultureInfo
    Private _tallyVersion As Long = -1
    Private _tallyText As String
    Private _drives As List(Of DriveEntry) = New List(Of DriveEntry)()
    Private _isActive As Boolean
    Private _infoCts As CancellationTokenSource
    Private _infoActionHandler As Action
    Private _infoSecondaryActionHandler As Action
    Private _infoTone As PanelInfoTone = PanelInfoTone.Normal
    Private _options As New LookOptions()
    Private _activeCue As Brush
    Private _inactiveCue As Brush
    Private ReadOnly _driveRow As DockPanel
    Private ReadOnly _tabRow As DockPanel
    Private ReadOnly _crumbScroll As ScrollViewer
    Private ReadOnly _filterPill As Border
    Private ReadOnly _filterPillText As TextBlock
    Friend ReadOnly Property FilterPill As Border
        Get
            Return _filterPill
        End Get
    End Property
    Friend ReadOnly Property FilterPillText As TextBlock
        Get
            Return _filterPillText
        End Get
    End Property
    Private ReadOnly _pathRow As Grid
    Private ReadOnly _statusRow As Border

    Private _scheme As PanelScheme

    Private Sub ApplyTitleLook()
        If _scheme IsNot Nothing Then
            _pathRow.Background = _scheme.EffectiveBrush(If(_isActive, "title.active.surface", "title.inactive.surface"), "header.surface")
        Else
            _pathRow.Background = _role("SurfaceRaised")
        End If
    End Sub

    ' FILEDO-0466: which parts of the panel show, the flat look and the active-panel cue of the scheme.
    Public Sub ApplyLook(options As LookOptions, scheme As PanelScheme)
        _options = If(options, New LookOptions())
        _scheme = scheme
        View.List.Options = _options
        View.DotsInRoots = _options.DotsInRoots
        Background = If(scheme IsNot Nothing, scheme.Brush("surface"), _role("SurfaceRaised"))
        _activeCue = If(scheme IsNot Nothing AndAlso scheme.Has("panel.active"), scheme.Brush("panel.active"), If(scheme IsNot Nothing, scheme.Brush("frame"), Nothing))
        _inactiveCue = If(scheme IsNot Nothing AndAlso scheme.Has("panel.inactive"), scheme.Brush("panel.inactive"), If(scheme IsNot Nothing, scheme.Brush("surface"), Nothing))
        IsActivePanel = _isActive
        _driveRow.Visibility = If(_options.DriveBar = "none", Visibility.Collapsed, Visibility.Visible)
        _driveRow.Background = If(scheme IsNot Nothing, scheme.Brush("surface"), _role("SurfaceSunken"))
        DriveText.Foreground = If(scheme IsNot Nothing, scheme.Brush("text"), _role("TextMuted"))
        DriveButtons.Visibility = If(_options.DriveBar = "panel", Visibility.Visible, Visibility.Collapsed)
        _tabRow.Visibility = If(_options.ShowTabs, Visibility.Visible, Visibility.Collapsed)
        _tabRow.Background = If(scheme IsNot Nothing, scheme.Brush("surface"), _role("SurfaceRaised"))
        PinStrip.Background = If(scheme IsNot Nothing, scheme.Brush("surface"), _role("SurfaceSunken"))
        _pathRow.Visibility = If(_options.ShowPath, Visibility.Visible, Visibility.Collapsed)
        ApplyTitleLook()
        If scheme IsNot Nothing Then
            PathEditor.Background = scheme.Brush("cmdline.surface")
            PathEditor.Foreground = scheme.Brush("cmdline.text")
            PathEditor.CaretBrush = scheme.Brush("cmdline.text")
            PathEditor.BorderBrush = scheme.Brush("frame")
        Else
            PathEditor.Background = _role("SurfaceRaised")
            PathEditor.Foreground = _role("TextPrimary")
            PathEditor.CaretBrush = _role("TextPrimary")
            PathEditor.BorderBrush = _role("Accent")
        End If
        _statusRow.Visibility = If(_options.ShowStatus, Visibility.Visible, Visibility.Collapsed)
        _statusRow.Background = If(scheme IsNot Nothing, scheme.Brush("keybar.surface"), _role("SurfaceRaised"))
        _statusRow.BorderBrush = If(scheme IsNot Nothing, scheme.Brush("frame"), _role("Border"))
        View.ScrollBar.Background = If(scheme IsNot Nothing, scheme.Brush("surface"), _role("SurfaceSunken"))
        View.ScrollBar.BorderBrush = If(scheme IsNot Nothing, scheme.Brush("frame"), _role("Border"))
        StatusLine.Foreground = If(scheme IsNot Nothing, scheme.Brush("keybar.text"), _role("TextPrimary"))
        For Each b In {AddTabButton, HistoryButton, HotlistButton}
            b.BorderThickness = New Thickness(If(_options.Flat, 0, 1))
            If scheme IsNot Nothing Then
                b.Background = scheme.Brush("keybar.surface")
                b.Foreground = scheme.Brush("keybar.text")
                b.BorderBrush = scheme.Brush("frame")
            Else
                b.Background = _role("Control")
                b.Foreground = _role("TextPrimary")
                b.BorderBrush = _role("Border")
            End If
        Next
        RebuildTabs()
        UpdatePath()
        For Each b In DriveButtons.Children.OfType(Of Button)()
            b.BorderThickness = New Thickness(If(_options.Flat, 0, 1))
        Next
        MarkDriveButtons()
        SetInfoTone(_infoTone)
    End Sub

    Public Sub New(role As Func(Of String, Brush), languageCode As String, nameKey As String, state As PanelState)
        _role = role
        _lang = languageCode
        _culture = SafeCulture(languageCode)
        Me.State = If(state, New PanelState())
        Background = role("SurfaceRaised")
        BorderBrush = role("Border")
        BorderThickness = New Thickness(2)
        AutomationProperties.SetName(Me, CommanderText.T(nameKey, languageCode))

        Dim layout As New DockPanel() With {.LastChildFill = True}

        ' Drive bar: a button per drive, then the current drive's kind, label and space.
        Dim driveRow As New DockPanel() With {.Background = role("SurfaceSunken")}
        ' FILEDO-1863: a wrapped bar keeps clear of the tabs below it.
        DriveButtons = New WrapPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 0, 2)}
        DriveText = New TextBlock() With {.Foreground = role("TextMuted"), .VerticalAlignment = VerticalAlignment.Center,
                                          .Margin = New Thickness(6, 0, 4, 0), .TextTrimming = TextTrimming.CharacterEllipsis}
        AutomationProperties.SetName(DriveButtons, CommanderText.T("drive.bar", languageCode))
        DockPanel.SetDock(DriveButtons, Dock.Left)
        driveRow.Children.Add(DriveButtons)
        driveRow.Children.Add(DriveText)
        DockPanel.SetDock(driveRow, Dock.Top)
        layout.Children.Add(driveRow)
        _driveRow = driveRow

        ' Tabs.
        Dim tabRow As New DockPanel()
        AddTabButton = New Button() With {.Content = "+", .Padding = New Thickness(8, 0, 8, 0), .Focusable = False,
                                          .Background = role("Control"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border"),
                                          .ToolTip = CommanderText.T("tab.new", languageCode)}
        AutomationProperties.SetName(AddTabButton, CommanderText.T("tab.new", languageCode))
        AddHandler AddTabButton.Click, Sub() NewTab()
        DockPanel.SetDock(AddTabButton, Dock.Right)
        tabRow.Children.Add(AddTabButton)
        TabStrip = New StackPanel() With {.Orientation = Orientation.Horizontal}
        Dim tabScroll As New ScrollViewer() With {.Content = TabStrip, .HorizontalScrollBarVisibility = ScrollBarVisibility.Hidden,
                                                  .VerticalScrollBarVisibility = ScrollBarVisibility.Disabled, .Focusable = False}
        AddHandler tabScroll.PreviewMouseWheel,
            Sub(s, e)
                tabScroll.ScrollToHorizontalOffset(tabScroll.HorizontalOffset - Math.Sign(e.Delta) * 48)
                e.Handled = True
            End Sub
        tabRow.Children.Add(tabScroll)
        DockPanel.SetDock(tabRow, Dock.Top)
        layout.Children.Add(tabRow)
        _tabRow = tabRow

        ' FILEDO-0583: the pinned folders, hidden while there are none.
        PinStrip = New WrapPanel() With {.Orientation = Orientation.Horizontal, .Visibility = Visibility.Collapsed,
                                         .Background = role("SurfaceSunken")}
        DockPanel.SetDock(PinStrip, Dock.Top)
        layout.Children.Add(PinStrip)

        ' Path line: a button per part; a click on the free space (or Ctrl+click) types a path.
        Dim pathGrid As New Grid() With {.Background = role("SurfaceSunken")}
        PathCrumbs = New StackPanel() With {.Orientation = Orientation.Horizontal}
        Dim crumbScroll As New ScrollViewer() With {
            .Content = PathCrumbs,
            .HorizontalScrollBarVisibility = ScrollBarVisibility.Hidden,
            .VerticalScrollBarVisibility = ScrollBarVisibility.Disabled,
            .Focusable = False
        }
        AddHandler crumbScroll.PreviewMouseWheel,
            Sub(s, e)
                crumbScroll.ScrollToHorizontalOffset(crumbScroll.HorizontalOffset - Math.Sign(e.Delta) * 48)
                e.Handled = True
            End Sub
        _crumbScroll = crumbScroll
        Dim crumbHost As New Border() With {.Child = crumbScroll, .Background = Brushes.Transparent, .Cursor = Cursors.IBeam,
                                            .ToolTip = CommanderText.T("path.edit", languageCode)}
        AddHandler crumbHost.MouseLeftButtonDown,
            Sub(s, e)
                If e.OriginalSource Is crumbHost OrElse e.OriginalSource Is crumbScroll OrElse e.OriginalSource Is PathCrumbs Then
                    BeginPathEdit()
                    e.Handled = True
                End If
            End Sub
        PathEditor = New TextBox() With {.Visibility = Visibility.Collapsed, .Background = role("SurfaceRaised"),
                                         .Foreground = role("TextPrimary"), .BorderBrush = role("Accent")}
        AutomationProperties.SetName(PathEditor, CommanderText.T("path.edit", languageCode))
        AddHandler PathEditor.KeyDown, AddressOf OnPathKey
        AddHandler PathEditor.LostKeyboardFocus, Sub() EndPathEdit(False)
        pathGrid.Children.Add(crumbHost)
        pathGrid.Children.Add(PathEditor)
        pathGrid.ColumnDefinitions.Add(New ColumnDefinition())
        pathGrid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        HotlistButton = New Button() With {.Content = "★", .Padding = New Thickness(6, 0, 6, 0), .Focusable = False,
                                           .Background = role("Control"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border"),
                                           .ToolTip = CommanderText.T("cmd.hotlist", languageCode)}
        AutomationProperties.SetName(HotlistButton, CommanderText.T("cmd.hotlist", languageCode))
        AddHandler HotlistButton.Click, Sub() RaiseEvent HotlistRequested(Me, EventArgs.Empty)
        Grid.SetColumn(HotlistButton, 2)
        pathGrid.Children.Add(HotlistButton)
        pathGrid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        HistoryButton = New Button() With {.Content = "▾", .Padding = New Thickness(6, 0, 6, 0), .Focusable = False,
                                           .Background = role("Control"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border"),
                                           .ToolTip = CommanderText.T("cmd.history", languageCode)}
        AutomationProperties.SetName(HistoryButton, CommanderText.T("cmd.history", languageCode))
        AddHandler HistoryButton.Click, Sub() RaiseEvent HistoryRequested(Me, EventArgs.Empty)
        Grid.SetColumn(HistoryButton, 1)
        pathGrid.Children.Add(HistoryButton)
        DockPanel.SetDock(pathGrid, Dock.Top)
        layout.Children.Add(pathGrid)
        _pathRow = pathGrid

        ' Bottom line and the Ctrl+L strip above it.
        StatusLine = New TextBlock() With {.Foreground = role("TextMuted"), .Margin = New Thickness(6, 1, 6, 1),
                                           .TextTrimming = TextTrimming.CharacterEllipsis}
        AutomationProperties.SetName(StatusLine, CommanderText.T("status.name", languageCode))
        _filterPillText = New TextBlock() With {.Foreground = role("TextPrimary"), .FontSize = 11, .VerticalAlignment = VerticalAlignment.Center}
        _filterPill = New Border() With {
            .Child = _filterPillText,
            .Background = role("SurfaceSelected"),
            .BorderBrush = role("Accent"),
            .BorderThickness = New Thickness(1),
            .CornerRadius = New CornerRadius(3),
            .Padding = New Thickness(5, 0, 5, 0),
            .Margin = New Thickness(0, 1, 6, 1),
            .Visibility = Visibility.Collapsed
        }
        Dim statusDock As New DockPanel()
        DockPanel.SetDock(_filterPill, Dock.Right)
        statusDock.Children.Add(_filterPill)
        statusDock.Children.Add(StatusLine)
        Dim statusBorder As New Border() With {.Child = statusDock, .Background = role("SurfaceSunken")}
        DockPanel.SetDock(statusBorder, Dock.Bottom)
        layout.Children.Add(statusBorder)
        _statusRow = statusBorder

        InfoText = New TextBlock() With {.Foreground = role("TextPrimary"), .TextWrapping = TextWrapping.Wrap,
                                         .VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(6, 2, 6, 2)}
        AutomationProperties.SetLiveSetting(InfoText, AutomationLiveSetting.Polite)
        Dim infoClose As New Button() With {.Content = "×", .Padding = New Thickness(6, 0, 6, 0), .Focusable = False,
                                            .Background = role("Control"), .Foreground = role("TextPrimary"),
                                            .ToolTip = CommanderText.T("info.close", languageCode)}
        AutomationProperties.SetName(infoClose, CommanderText.T("info.close", languageCode))
        AddHandler infoClose.Click, Sub() HideInfo()
        InfoAction = New Button() With {.Padding = New Thickness(8, 0, 8, 0), .Margin = New Thickness(4, 1, 4, 1),
                                        .Focusable = False, .Visibility = Visibility.Collapsed,
                                        .Background = role("Control"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AddHandler InfoAction.Click, Sub() _infoActionHandler?.Invoke()
        InfoSecondaryAction = New Button() With {.Padding = New Thickness(8, 0, 8, 0), .Margin = New Thickness(4, 1, 4, 1),
                                                 .Focusable = False, .Visibility = Visibility.Collapsed,
                                                 .Background = role("Control"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AddHandler InfoSecondaryAction.Click, Sub() _infoSecondaryActionHandler?.Invoke()
        Dim infoDock As New DockPanel()
        DockPanel.SetDock(infoClose, Dock.Right)
        infoDock.Children.Add(infoClose)
        DockPanel.SetDock(InfoAction, Dock.Right)
        infoDock.Children.Add(InfoAction)
        DockPanel.SetDock(InfoSecondaryAction, Dock.Right)
        infoDock.Children.Add(InfoSecondaryAction)
        infoDock.Children.Add(InfoText)
        InfoStrip = New Border() With {.Child = infoDock, .Visibility = Visibility.Collapsed, .Background = role("SurfaceSelected"),
                                       .BorderBrush = role("Border"), .BorderThickness = New Thickness(0, 1, 0, 0)}
        DockPanel.SetDock(InfoStrip, Dock.Bottom)
        layout.Children.Add(InfoStrip)

        ' The type-ahead line (FILEDO-0402): what is typed into the list, shown while it holds text.
        TypingText = New TextBlock() With {.Foreground = role("TextPrimary"), .Margin = New Thickness(6, 1, 6, 1),
                                           .TextTrimming = TextTrimming.CharacterEllipsis}
        AutomationProperties.SetLiveSetting(TypingText, AutomationLiveSetting.Polite)
        TypingStrip = New Border() With {.Child = TypingText, .Visibility = Visibility.Collapsed, .Background = role("SurfaceSelected"),
                                         .BorderBrush = role("Accent"), .BorderThickness = New Thickness(0, 1, 0, 0)}
        DockPanel.SetDock(TypingStrip, Dock.Bottom)
        layout.Children.Add(TypingStrip)

        View = New PanelView(role, languageCode)
        View.Navigator = Sub(folder, cursorName) NavigateTo(folder, cursorName)
        layout.Children.Add(View)
        Child = layout

        View.List.ViewMode = Me.State.ViewMode
        View.List.SortBy(Me.State.SortColumn, Me.State.SortDescending)
        View.List.SetColumnWidths(Me.State.ColumnWidths)

        AddHandler View.FolderShown, AddressOf OnFolderShown
        AddHandler View.MessageChanged, Sub()
                                           UpdatePath()
                                           If _isActive AndAlso View.MessageState = "pin" AndAlso
                                              Not (TypeOf Keyboard.FocusedElement Is TextBox) Then
                                               Dispatcher.BeginInvoke(Threading.DispatcherPriority.Input,
                                                                      Sub()
                                                                          If _isActive AndAlso View.MessageState = "pin" AndAlso
                                                                             Not (TypeOf Keyboard.FocusedElement Is TextBox) Then
                                                                              View.PinBox.Focus()
                                                                          End If
                                                                      End Sub)
                                           End If
                                       End Sub
        AddHandler View.BranchChanged, Sub()
                                           UpdatePath()
                                           UpdateStatus()
                                           UpdateDriveText()
                                       End Sub
        AddHandler View.TypingChanged, Sub() UpdateTyping()
        AddHandler View.List.ListChanged, Sub() UpdateStatus()
        AddHandler View.List.ColumnsChanged, Sub() KeepView()
        AddHandler View.List.CustomViewChanged, AddressOf OnCustomViewChanged
        AddHandler View.List.GotKeyboardFocus, Sub() RaiseEvent Activated(Me, EventArgs.Empty)
        AddHandler View.PinBox.GotKeyboardFocus, Sub() RaiseEvent Activated(Me, EventArgs.Empty)
        AddHandler PreviewMouseDown, Sub() RaiseEvent Activated(Me, EventArgs.Empty)
        RebuildTabs()
        UpdatePath()
        UpdateStatus()
    End Sub

    Private Shared Function SafeCulture(code As String) As CultureInfo
        Try
            Return CultureInfo.GetCultureInfo(code)
        Catch
            Return CultureInfo.InvariantCulture
        End Try
    End Function

    Public Property IsActivePanel As Boolean
        Get
            Return _isActive
        End Get
        Set(value As Boolean)
            _isActive = value
            BorderBrush = If(value, If(_activeCue, _role("Accent")), If(_inactiveCue, _role("Border")))
            If _scheme IsNot Nothing Then
                ApplyTitleLook()
                UpdatePath()
            End If
            AutomationProperties.SetItemStatus(Me, If(value, CommanderText.T("panel.active", _lang), ""))
        End Set
    End Property

    ' ---- moving around ----------------------------------------------------------------------------

    ' Goes to a folder through the tabs: a locked tab keeps its folder and a new tab opens instead.
    Public Sub NavigateTo(folder As String, Optional cursorName As String = Nothing)
        If String.IsNullOrWhiteSpace(folder) Then Return
        If View.IsBranchView Then View.ExitBranchView(False)
        Dim trimmed = folder.Trim().Trim(""""c)
        If WorkingListStore.IsWorkingListPath(trimmed) Then
            Dim place = WorkingListStore.NormalizePlace(trimmed)
            If Not _walking AndAlso Not String.IsNullOrEmpty(View.Folder) AndAlso
               Not String.Equals(View.Folder, place, StringComparison.OrdinalIgnoreCase) Then
                _back.Add(View.Folder)
                _forward.Clear()
            End If
            If State.Navigate(place) Then RebuildTabs() Else UpdateTabCaptions()
            View.OnlyNames = Nothing
            Dim pendingWl = View.ShowFolder(place, cursorName)
            RaiseEvent StateChanged(Me, EventArgs.Empty)
            Return
        End If
        Dim expanded = Environment.ExpandEnvironmentVariables(trimmed)
        Dim full As String = Nothing
        Dim parsedPlace As String = Nothing
        If DevicePlace.TryParseDisplay(expanded, parsedPlace, _lang) Then
            full = parsedPlace
        ElseIf Not PanelPath.TryNormalize(expanded, full) Then
            View.ShowInvalidPath(trimmed)
            Return
        End If
        full = DevicePlace.Resolve(NetworkDevices.Redirect(full))
        If Not _walking AndAlso Not String.IsNullOrEmpty(View.Folder) AndAlso
           Not String.Equals(View.Folder, full, StringComparison.OrdinalIgnoreCase) Then
            _back.Add(View.Folder)
            _forward.Clear()
        End If
        If State.Navigate(full) Then RebuildTabs() Else UpdateTabCaptions()
        View.OnlyNames = Nothing
        Dim pending = View.ShowFolder(full, cursorName)
        RaiseEvent StateChanged(Me, EventArgs.Empty)
    End Sub

    Friend Sub NavigateToPreloaded(folder As String, preloaded As FolderReader.Result)
        If String.IsNullOrWhiteSpace(folder) OrElse preloaded Is Nothing Then Return
        If View.IsBranchView Then View.ExitBranchView(False)
        If Not _walking AndAlso Not String.IsNullOrEmpty(View.Folder) AndAlso
           Not String.Equals(View.Folder, folder, StringComparison.OrdinalIgnoreCase) Then
            _back.Add(View.Folder)
            _forward.Clear()
        End If
        If State.Navigate(folder) Then RebuildTabs() Else UpdateTabCaptions()
        View.OnlyNames = Nothing
        View.ApplyPreloaded(folder, preloaded)
        RaiseEvent StateChanged(Me, EventArgs.Empty)
    End Sub

    Friend Async Function NavigateToConnectingAsync(folder As String, deviceId As String, deviceLabel As String) As Task(Of FolderReader.Result)
        If String.IsNullOrWhiteSpace(folder) Then Return Nothing
        If View.IsBranchView Then View.ExitBranchView(False)
        Dim full = DevicePlace.Resolve(NetworkDevices.Redirect(folder))
        Dim previousFolder = View.Folder
        View.OnlyNames = Nothing
        Dim result = Await View.ShowFolder(full, cursorName:=Nothing, keepMarks:=False, isRetry:=False,
                                           connectingDeviceId:=deviceId, connectingLabel:=deviceLabel)
        If result Is Nothing OrElse result.ErrorCode <> 0 Then Return result
        If Not _walking AndAlso Not String.IsNullOrEmpty(previousFolder) AndAlso
           Not String.Equals(previousFolder, full, StringComparison.OrdinalIgnoreCase) Then
            _back.Add(previousFolder)
            _forward.Clear()
        End If
        If State.Navigate(full) Then RebuildTabs() Else UpdateTabCaptions()
        UpdatePath()
        UpdateDriveText()
        RaiseEvent StateChanged(Me, EventArgs.Empty)
        Return result
    End Function

    ' ---- back and forward (Alt+Left / Alt+Right, FILEDO-0402) ---------------------------------------

    Private ReadOnly _back As New List(Of String)()
    Private ReadOnly _forward As New List(Of String)()
    Private _walking As Boolean

    Public ReadOnly Property BackFolders As IReadOnlyList(Of String)
        Get
            Return _back
        End Get
    End Property

    Public ReadOnly Property ForwardFolders As IReadOnlyList(Of String)
        Get
            Return _forward
        End Get
    End Property

    Public Sub GoBack()
        Walk(_back, _forward)
    End Sub

    Public Sub GoForward()
        Walk(_forward, _back)
    End Sub

    Private Sub Walk(source As List(Of String), target As List(Of String))
        If source.Count = 0 Then Return
        Dim folder = source(source.Count - 1)
        source.RemoveAt(source.Count - 1)
        If Not String.IsNullOrEmpty(View.Folder) Then target.Add(View.Folder)
        _walking = True
        Try
            NavigateTo(folder)
        Finally
            _walking = False
        End Try
    End Sub

    ' ---- the type-ahead line ----------------------------------------------------------------------

    ' armed: Ctrl+F asked for a filter before anything was typed - the line shows, empty.
    Public Sub UpdateTyping(Optional armed As Boolean = False)
        Dim text As String = Nothing
        If View.NameFilter.Length > 0 OrElse (armed AndAlso View.JumpText.Length = 0) Then
            text = String.Format(CommanderText.T("typing.filter.label", _lang), View.NameFilter)
        ElseIf View.JumpText.Length > 0 Then
            text = String.Format(CommanderText.T("typing.jump.label", _lang), View.JumpText)
        End If
        TypingText.Text = If(text, "")
        TypingStrip.Visibility = If(text Is Nothing, Visibility.Collapsed, Visibility.Visible)
    End Sub

    Public Sub GoUp()
        View.GoUp()
    End Sub

    ' Reads the shown folder again (Ctrl+R).
    Public Sub Reread()
        View.Retry()
    End Sub

    ' Refreshes the shown folder in place while keeping marks (after Explorer menu, jobs, or runs).
    Public Sub RereadKeepingMarks()
        Dim pending = View.RefreshNow()
    End Sub

    ' Opens the active tab's folder (at start and after a tab switch).
    Public Sub ShowCurrentTab()
        Dim tab = State.Current
        If tab Is Nothing Then Return
        Dim pending = View.ShowFolder(tab.Folder)
    End Sub

    Private Sub OnFolderShown(sender As Object, result As FolderReader.Result)
        ' FILEDO-0583: a reread of the folder this panel showed last is not one more visit, so it does not
        ' move the folder above what the other panel opened since.
        If Not WorkingListStore.IsWorkingListPath(result.Folder) Then
            Dim reread = State.History.Items.Count > 0 AndAlso
                         String.Equals(State.History.Items(0), result.Folder, StringComparison.OrdinalIgnoreCase)
            State.History.Add(result.Folder)
            If Not reread Then RaiseEvent FolderVisited(result.Folder)
        End If
        If State.Current IsNot Nothing AndAlso Not String.Equals(State.Current.Folder, result.Folder, StringComparison.OrdinalIgnoreCase) AndAlso
           Not (State.Current.Locked AndAlso State.LockedOpensNewTab) Then
            State.Current.Folder = result.Folder
        End If
        UpdateTabCaptions()
        UpdatePath()
        UpdateDriveText()
        HideInfo()
        RaiseEvent StateChanged(Me, EventArgs.Empty)
    End Sub

    ' ---- tabs -------------------------------------------------------------------------------------

    Public Sub NewTab()
        State.NewTab(If(View.Folder, State.Current?.Folder))
        RebuildTabs()
        ShowCurrentTab()
        RaiseEvent StateChanged(Me, EventArgs.Empty)
    End Sub

    Public Sub CloseTab(index As Integer)
        If Not State.CloseTab(index) Then Return
        RebuildTabs()
        ShowCurrentTab()
        RaiseEvent StateChanged(Me, EventArgs.Empty)
    End Sub

    Public Sub SwitchTab(index As Integer)
        If index < 0 OrElse index >= State.Tabs.Count OrElse index = State.ActiveTab Then Return
        State.ActiveTab = index
        RebuildTabs()
        ShowCurrentTab()
        RaiseEvent StateChanged(Me, EventArgs.Empty)
    End Sub

    ' A new tab on a folder; in the background the active tab stays (Ctrl+Shift+T, Ctrl+Up).
    Public Sub NewTabAt(folder As String, background As Boolean)
        If String.IsNullOrEmpty(folder) Then Return
        Dim was = State.ActiveTab
        State.NewTab(folder)
        If background Then State.ActiveTab = was
        RebuildTabs()
        If Not background Then ShowCurrentTab()
        RaiseEvent StateChanged(Me, EventArgs.Empty)
    End Sub

    ' Closes every tab but the active one; a locked tab stays.
    Public Sub CloseOtherTabs()
        Dim keep = State.Current
        State.Tabs.RemoveAll(Function(t) t IsNot keep AndAlso Not t.Locked)
        State.ActiveTab = Math.Max(0, State.Tabs.IndexOf(keep))
        RebuildTabs()
        RaiseEvent StateChanged(Me, EventArgs.Empty)
    End Sub

    ' The next (+1) or previous (-1) tab, round.
    Public Sub StepTab(delta As Integer)
        Dim n = State.Tabs.Count
        If n < 2 Then Return
        SwitchTab(((State.ActiveTab + delta) Mod n + n) Mod n)
    End Sub

    Public Sub ToggleLock(index As Integer)
        If index < 0 OrElse index >= State.Tabs.Count Then Return
        State.Tabs(index).Locked = Not State.Tabs(index).Locked
        RebuildTabs()
        RaiseEvent StateChanged(Me, EventArgs.Empty)
    End Sub

    ' Draws the tabs and the path line again from the state (after saved panels were put in).
    Public Sub RefreshTabs()
        RebuildTabs()
        UpdatePath()
    End Sub

    Private Sub RebuildTabs()
        TabStrip.Children.Clear()
        For i = 0 To State.Tabs.Count - 1
            Dim index = i
            Dim tab = State.Tabs(i)
            Dim active = i = State.ActiveTab
            Dim tabBack = If(_scheme IsNot Nothing, _scheme.EffectiveBrush(If(active, "tab.active.surface", "tab.inactive.surface"), If(active, "cursor.bar", "keybar.surface")), If(active, _role("SurfaceSelected"), _role("Control")))
            Dim tabFore = If(_scheme IsNot Nothing, _scheme.EffectiveBrush(If(active, "tab.active.text", "tab.inactive.text"), If(active, "cursor.text", "keybar.text")), _role("TextPrimary"))
            Dim tabBorder = If(_scheme IsNot Nothing, _scheme.Brush("frame"), If(active, _role("Accent"), _role("Border")))
            Dim button As New PanelTabButton(active) With {
                .Padding = New Thickness(8, 1, 8, 1), .Focusable = False, .Margin = New Thickness(0, 0, 1, 0),
                .Background = tabBack,
                .Foreground = tabFore, .BorderBrush = tabBorder,
                .ToolTip = tab.Folder, .Tag = index
            }
            If _options.Flat Then button.BorderThickness = New Thickness(0)
            If active Then
                Dim activeBtn = button
                Dispatcher.BeginInvoke(Threading.DispatcherPriority.Loaded, Sub() activeBtn.BringIntoView())
            End If
            AddHandler button.Click, Sub() SwitchTab(index)
            AddHandler button.MouseUp,
                Sub(s, e)
                    If e.ChangedButton = MouseButton.Middle Then
                        CloseTab(index)
                        e.Handled = True
                    End If
                End Sub
            Dim menu As New ContextMenu()
            Dim lockItem As New MenuItem() With {.Header = CommanderText.T(If(tab.Locked, "tab.unlock", "tab.lock"), _lang)}
            AddHandler lockItem.Click, Sub() ToggleLock(index)
            Dim closeItem As New MenuItem() With {.Header = CommanderText.T("tab.close", _lang), .IsEnabled = State.Tabs.Count > 1}
            AddHandler closeItem.Click, Sub() CloseTab(index)
            Dim newItem As New MenuItem() With {.Header = CommanderText.T("tab.new", _lang)}
            AddHandler newItem.Click, Sub() NewTab()
            menu.Items.Add(lockItem)
            menu.Items.Add(closeItem)
            menu.Items.Add(newItem)
            If _pins IsNot Nothing Then
                Dim pinItem As New MenuItem()
                ' The tab may have gone elsewhere since it was drawn: the words are set as the menu opens.
                Dim words As Action = Sub()
                                          Dim pinned = _pins.IndexOf(tab.Folder) >= 0
                                          pinItem.Header = CommanderText.T(If(pinned, "pin.remove", "pin.tab"), _lang)
                                          pinItem.IsEnabled = pinned OrElse PinnedFolders.CanPin(tab.Folder)
                                      End Sub
                words()
                AddHandler menu.Opened, Sub() words()
                AddHandler pinItem.Click, Sub() RaiseEvent PinToggleRequested(tab.Folder)
                menu.Items.Add(pinItem)
            End If
            button.ContextMenu = menu
            OpensWindowsMenu(button, Function() tab.Folder)
            TabStrip.Children.Add(button)
        Next
        UpdateTabCaptions()
        RebuildPins()
    End Sub

    ' FILEDO-0583: puts the pinned folders on the panel (and their state into the tab menus).
    Public Sub ShowPins(pins As PinnedFolders)
        _pins = pins
        RebuildTabs()
    End Sub

    Private Sub RebuildPins()
        PinStrip.Children.Clear()
        If _pins Is Nothing OrElse _pins.Items.Count = 0 Then
            PinStrip.Visibility = Visibility.Collapsed
            Return
        End If
        PinStrip.Visibility = Visibility.Visible
        PinStrip.Children.Add(New TextBlock() With {.Text = "📌", .Foreground = If(_scheme IsNot Nothing, _scheme.Brush("text"), _role("TextMuted")), .Margin = New Thickness(4, 0, 4, 0),
                                                    .VerticalAlignment = VerticalAlignment.Center})
        For i = 0 To _pins.Items.Count - 1
            Dim folder = _pins.Items(i)
            Dim name = New PanelTab(folder).Caption(_choices.TabWidth, _choices.TabDrive)
            Dim pinBack = If(_scheme IsNot Nothing, _scheme.Brush("keybar.surface"), _role("Control"))
            Dim pinFore = If(_scheme IsNot Nothing, _scheme.Brush("keybar.text"), _role("TextPrimary"))
            Dim pinBorder = If(_scheme IsNot Nothing, _scheme.Brush("frame"), _role("Border"))
            Dim button As New Button() With {
                .Content = New TextBlock() With {.Text = name}, .Padding = New Thickness(8, 1, 8, 1), .Focusable = False,
                .Margin = New Thickness(0, 0, 1, 0), .Background = pinBack, .Foreground = pinFore,
                .BorderBrush = pinBorder, .ToolTip = folder, .Tag = folder
            }
            If _options.Flat Then button.BorderThickness = New Thickness(0)
            AutomationProperties.SetName(button, name & ", " & CommanderText.T("pin.name", _lang))
            AddHandler button.Click, Sub() NavigateTo(folder)
            AddHandler button.MouseUp,
                Sub(s, e)
                    If e.ChangedButton = MouseButton.Middle Then
                        NewTabAt(folder, False)
                        e.Handled = True
                    End If
                End Sub
            Dim menu As New ContextMenu()
            menu.Items.Add(PinMenuItem("pin.newTab", True, Sub() NewTabAt(folder, False)))
            menu.Items.Add(PinMenuItem("pin.left", i > 0, Sub() RaiseEvent PinMoveRequested(folder, -1)))
            menu.Items.Add(PinMenuItem("pin.right", i < _pins.Items.Count - 1, Sub() RaiseEvent PinMoveRequested(folder, 1)))
            menu.Items.Add(PinMenuItem("pin.remove", True, Sub() RaiseEvent PinToggleRequested(folder)))
            button.ContextMenu = menu
            OpensWindowsMenu(button, Function() folder)
            PinStrip.Children.Add(button)
        Next
    End Sub

    Private Function PinMenuItem(key As String, enabled As Boolean, run As Action) As MenuItem
        Dim item As New MenuItem() With {.Header = CommanderText.T(key, _lang), .IsEnabled = enabled}
        AddHandler item.Click, Sub() run()
        Return item
    End Function

    Private Sub UpdateTabCaptions()
        For i = 0 To Math.Min(TabStrip.Children.Count, State.Tabs.Count) - 1
            Dim button = DirectCast(TabStrip.Children(i), Button)
            Dim tab = State.Tabs(i)
            Dim name = tab.Caption(_choices.TabWidth, _choices.TabDrive)
            Dim caption = If(tab.Locked, "🔒 ", "") & name
            button.Content = If(_choices.TabClose AndAlso State.Tabs.Count > 1, WithCloseMark(caption, i, i = State.ActiveTab), CObj(New TextBlock() With {.Text = caption, .VerticalAlignment = VerticalAlignment.Center}))
            button.ToolTip = If(DevicePlace.IsDevicePath(tab.Folder) OrElse DevicePlace.IsListPath(tab.Folder), DevicePlace.Caption(tab.Folder, _lang), tab.Folder)
            AutomationProperties.SetName(button, name & If(tab.Locked, ", " & CommanderText.T("tab.locked", _lang), ""))
        Next
    End Sub

    ' The tab's caption with its close button.
    Private Function WithCloseMark(caption As String, index As Integer, active As Boolean) As Object
        Dim row As New StackPanel() With {.Orientation = Orientation.Horizontal}
        row.Children.Add(New TextBlock() With {.Text = caption, .VerticalAlignment = VerticalAlignment.Center})
        Dim closeFore = If(_scheme IsNot Nothing, _scheme.EffectiveBrush(If(active, "tab.active.text", "tab.inactive.text"), If(active, "cursor.text", "keybar.text")), _role("TextMuted"))
        Dim close As New Button() With {.Content = "×", .Focusable = False, .Padding = New Thickness(3, 0, 3, 0),
                                        .Margin = New Thickness(6, 0, -4, 0), .Background = Brushes.Transparent,
                                        .BorderThickness = New Thickness(0), .Foreground = closeFore,
                                        .ToolTip = CommanderText.T("tab.close", _lang)}
        AutomationProperties.SetName(close, CommanderText.T("tab.close", _lang))
        AddHandler close.Click, Sub(s, e)
                                    e.Handled = True
                                    CloseTab(index)
                                End Sub
        row.Children.Add(close)
        Return row
    End Function

    ' ---- path line --------------------------------------------------------------------------------

    Private Sub UpdatePath()
        PathCrumbs.Children.Clear()
        Dim folder = If(View.MessageState IsNot Nothing AndAlso View.MessageState <> "empty", View.PendingFolder, View.Folder)
        If String.IsNullOrEmpty(folder) Then Return
        Dim crumbFore = If(_scheme IsNot Nothing, _scheme.EffectiveBrush(If(_isActive, "title.active.text", "title.inactive.text"), "header.text"), _role("TextPrimary"))
        Dim sepFore = If(_scheme IsNot Nothing, _scheme.EffectiveBrush(If(_isActive, "title.active.text", "title.inactive.text"), "header.text"), _role("TextMuted"))
        For Each part In PathParts(folder, _lang)
            Dim target = part.Item2
            Dim crumb As New Button() With {
                .Content = New TextBlock() With {.Text = part.Item1, .VerticalAlignment = VerticalAlignment.Center}, .Padding = New Thickness(3, 0, 3, 0), .Focusable = False,
                .Background = Brushes.Transparent, .BorderThickness = New Thickness(0), .Foreground = crumbFore,
                .ToolTip = If(DevicePlace.IsDevicePath(target) OrElse DevicePlace.IsListPath(target), DevicePlace.Caption(target, _lang), target)
            }
            AddHandler crumb.Click, Sub() NavigateTo(target)
            OpensWindowsMenu(crumb, Function() target)
            PathCrumbs.Children.Add(crumb)
            PathCrumbs.Children.Add(New TextBlock() With {.Text = "\", .Foreground = sepFore, .VerticalAlignment = VerticalAlignment.Center})
        Next
        If View.Branch.IsActive Then
            Dim label = If(View.Branch.IsSelectedScope AndAlso View.Branch.ScopeFolders.Count > 1,
                           String.Format(_culture, CommanderText.T("branch.selectedRoot", _lang), View.Branch.ScopeFolders.Count),
                           CommanderText.T("branch.label", _lang))
            Dim badge As New Button() With {
                .Content = New TextBlock() With {.Text = label, .VerticalAlignment = VerticalAlignment.Center},
                .Padding = New Thickness(6, 0, 6, 0), .Margin = New Thickness(4, 0, 2, 0), .Focusable = False,
                .Background = If(_scheme IsNot Nothing, _scheme.Brush("cursor.bar"), _role("SurfaceSelected")),
                .BorderBrush = If(_scheme IsNot Nothing, _scheme.Brush("frame"), _role("Accent")), .BorderThickness = New Thickness(1),
                .Foreground = If(_scheme IsNot Nothing, _scheme.Brush("cursor.text"), _role("TextPrimary")), .ToolTip = CommanderText.T("branch.exitTip", _lang)
            }
            AddHandler badge.Click, Sub() View.ExitBranchView(True)
            PathCrumbs.Children.Add(badge)
            If View.Branch.IsScanning Then
                Dim stopBtn As New Button() With {
                    .Content = New TextBlock() With {.Text = CommanderText.T("branch.stop", _lang), .VerticalAlignment = VerticalAlignment.Center},
                    .Padding = New Thickness(6, 0, 6, 0), .Margin = New Thickness(2, 0, 2, 0), .Focusable = False,
                    .Background = If(_scheme IsNot Nothing, _scheme.Brush("keybar.surface"), _role("Control")),
                    .BorderBrush = If(_scheme IsNot Nothing, _scheme.Brush("frame"), _role("Border")), .BorderThickness = New Thickness(1),
                    .Foreground = If(_scheme IsNot Nothing, _scheme.Brush("keybar.text"), _role("TextPrimary"))
                }
                AddHandler stopBtn.Click, Sub() View.StopBranchScan()
                PathCrumbs.Children.Add(stopBtn)
            End If
        End If
        Dispatcher.BeginInvoke(Threading.DispatcherPriority.Loaded, Sub() _crumbScroll?.ScrollToRightEnd())
    End Sub

    ' "C:\a\b" -> ("C:", "C:\"), ("a", "C:\a"), ("b", "C:\a\b"); a share keeps "\\server\share" as one part.
    Public Shared Function PathParts(folder As String, Optional lang As String = Nothing) As List(Of Tuple(Of String, String))
        Dim parts As New List(Of Tuple(Of String, String))()
        If String.IsNullOrEmpty(folder) Then Return parts
        If WorkingListStore.IsWorkingListPath(folder) Then
            parts.Add(Tuple.Create(WorkingListStore.NameOfPlace(folder), WorkingListStore.NormalizePlace(folder)))
            Return parts
        End If
        If DevicePlace.IsListPath(folder) OrElse DevicePlace.IsDevicePath(folder) Then Return DevicePlace.Parts(folder, lang)
        ' FILEDO-0448: the device list is named, not spelled as its path.
        If NetworkDevices.IsDevicesPath(folder) Then
            parts.Add(Tuple.Create(CommanderText.T("net.place"), NetworkDevices.Root))
            Dim at = NetworkDevices.Root
            For Each segment In NetworkDevices.SegmentsOf(folder)
                at &= "\" & segment
                parts.Add(Tuple.Create(segment, at))
            Next
            Return parts
        End If
        Dim root = DriveProbe.RootOf(folder)
        If String.IsNullOrEmpty(root) Then
            parts.Add(Tuple.Create(folder, folder))
            Return parts
        End If
        parts.Add(Tuple.Create(root.TrimEnd("\"c), root))
        Dim rest = folder.Substring(Math.Min(folder.Length, root.TrimEnd("\"c).Length)).Trim("\"c)
        Dim current = root.TrimEnd("\"c)
        If rest.Length = 0 Then Return parts
        For Each segment In rest.Split("\"c)
            If segment.Length = 0 Then Continue For
            current &= "\" & segment
            parts.Add(Tuple.Create(segment, current))
        Next
        Return parts
    End Function

    Public Sub BeginPathEdit()
        Dim raw = If(View.MessageState = "invalid", If(View.PendingFolder, ""), If(View.Folder, ""))
        PathEditor.Text = DevicePlace.DisplayPath(raw, _lang)
        _pathRow.Visibility = Visibility.Visible
        PathEditor.Visibility = Visibility.Visible
        PathEditor.Focus()
        PathEditor.SelectAll()
    End Sub

    Private Sub EndPathEdit(go As Boolean)
        If PathEditor.Visibility <> Visibility.Visible Then Return
        Dim text = PathEditor.Text
        PathEditor.Visibility = Visibility.Collapsed
        If Not _options.ShowPath Then _pathRow.Visibility = Visibility.Collapsed
        If go Then NavigateTo(text)
        View.List.Focus()
    End Sub

    Private Sub OnPathKey(sender As Object, e As KeyEventArgs)
        If e.Key = Key.Enter Then
            EndPathEdit(True)
            e.Handled = True
        ElseIf e.Key = Key.Escape Then
            EndPathEdit(False)
            e.Handled = True
        End If
    End Sub

    ' ---- drive bar --------------------------------------------------------------------------------

    ' A menu open under one of the bar's buttons stands on that button: a bar rebuilt below it (every 15 s, and when
    ' the window comes to the front) would throw the menu into the screen's corner without its look. The new drives
    ' wait until it closes (FILEDO-1149).
    Private _waitingDrives As List(Of DriveEntry)
    Private _waitingPressedButton As ButtonBase

    ' The self-test's seam: a menu cannot open there.
    Friend Property MenuIsOpen As Func(Of ContextMenu, Boolean) = Function(m) m.IsOpen
    Friend Property ButtonIsPressed As Func(Of ButtonBase, Boolean) = Function(b) b.IsPressed OrElse b.IsMouseCaptured

    Private Function WaitForOpenMenu(drives As List(Of DriveEntry)) As Boolean
        Dim open = DriveButtons.Children.OfType(Of FrameworkElement)().Select(Function(b) b.ContextMenu).
            FirstOrDefault(Function(m) m IsNot Nothing AndAlso MenuIsOpen(m))
        If open Is Nothing Then Return False
        If _waitingDrives Is Nothing Then AddHandler open.Closed, AddressOf ShowWaitingDrives
        _waitingDrives = drives
        Return True
    End Function

    Private Function WaitForPressedDriveButton(drives As List(Of DriveEntry)) As Boolean
        Dim pressed = DriveButtons.Children.OfType(Of ButtonBase)().FirstOrDefault(Function(b) ButtonIsPressed(b))
        If pressed Is Nothing Then Return False
        _waitingDrives = drives
        If _waitingPressedButton IsNot pressed Then
            If _waitingPressedButton IsNot Nothing Then
                RemoveHandler _waitingPressedButton.LostMouseCapture, AddressOf OnPressedDriveButtonReleased
                RemoveHandler _waitingPressedButton.Click, AddressOf OnPressedDriveButtonReleased
                RemoveHandler _waitingPressedButton.Unloaded, AddressOf OnPressedDriveButtonReleased
            End If
            _waitingPressedButton = pressed
            AddHandler _waitingPressedButton.LostMouseCapture, AddressOf OnPressedDriveButtonReleased
            AddHandler _waitingPressedButton.Click, AddressOf OnPressedDriveButtonReleased
            AddHandler _waitingPressedButton.Unloaded, AddressOf OnPressedDriveButtonReleased
        End If
        Return True
    End Function

    Private Sub OnPressedDriveButtonReleased(sender As Object, e As RoutedEventArgs)
        Dim btn = _waitingPressedButton
        _waitingPressedButton = Nothing
        If btn IsNot Nothing Then
            RemoveHandler btn.LostMouseCapture, AddressOf OnPressedDriveButtonReleased
            RemoveHandler btn.Click, AddressOf OnPressedDriveButtonReleased
            RemoveHandler btn.Unloaded, AddressOf OnPressedDriveButtonReleased
        End If
        Dispatcher.BeginInvoke(Sub()
                                   Dim drives = _waitingDrives
                                   _waitingDrives = Nothing
                                   If drives IsNot Nothing Then SetDrives(drives)
                               End Sub)
    End Sub

    Private Sub ShowWaitingDrives(sender As Object, e As RoutedEventArgs)
        RemoveHandler DirectCast(sender, ContextMenu).Closed, AddressOf ShowWaitingDrives
        Dim drives = _waitingDrives
        _waitingDrives = Nothing
        If drives IsNot Nothing Then SetDrives(drives)
    End Sub

    Friend Shared Function DriveButtonName(entry As DriveEntry, lang As String) As String
        If entry Is Nothing Then Return ""
        If Not String.IsNullOrEmpty(entry.Caption) Then
            If String.Equals(entry.KindText, "phone.drive", StringComparison.Ordinal) Then
                Return String.Format(CommanderText.T("drive.phoneButton", lang), entry.Caption)
            End If
            Return entry.Caption
        End If
        Return String.Format(CommanderText.T("drive.button", lang), entry.Letter.TrimEnd(":"c))
    End Function

    Public Sub SetDrives(drives As List(Of DriveEntry))
        Dim list = If(drives, New List(Of DriveEntry)())
        If WaitForOpenMenu(list) OrElse WaitForPressedDriveButton(list) Then Return
        Dim focusedName As String = Nothing
        If DriveButtons.IsKeyboardFocusWithin Then
            Dim focused = TryCast(Keyboard.FocusedElement, Button)
            If focused IsNot Nothing AndAlso ReferenceEquals(focused.Parent, DriveButtons) Then
                focusedName = AutomationProperties.GetName(focused)
            End If
        End If
        _drives = If(drives, New List(Of DriveEntry)())
        DriveButtons.Children.Clear()
        For Each d In _drives
            Dim entry = d
            Dim description = entry.Describe(_lang, _culture)
            Dim b As New PanelDriveButton(selectable:=True) With {
                .DriveRoot = entry.Root,
                .Content = New TextBlock() With {.Text = If(entry.Caption, entry.Letter.TrimEnd(":"c)), .VerticalAlignment = VerticalAlignment.Center},
                .Padding = New Thickness(4, 0, 4, 0), .Focusable = False,
                .Background = _role("Control"), .Foreground = If(entry.Ready, _role("TextPrimary"), _role("TextMuted")),
                .BorderBrush = _role("Border"), .ToolTip = description
            }
            AutomationProperties.SetName(b, DriveButtonName(entry, _lang))
            AutomationProperties.SetHelpText(b, description)
            If _options.Flat Then b.BorderThickness = New Thickness(0)
            AddHandler b.Click, Sub()
                                    RaiseEvent Activated(Me, EventArgs.Empty)
                                    GoToDrive(entry.Root)
                                    View.List.Focus()
                                End Sub
            ' FILEDO-0420: a removable drive's right-click menu holds FileDO's drive tools.
            Dim tools = DriveToolItems?.Invoke(entry)
            Dim space = DriveSpaceItem?.Invoke(entry)
            If (tools IsNot Nothing AndAlso tools.Count > 0) OrElse space IsNot Nothing Then
                Dim menu As New ContextMenu()
                If tools IsNot Nothing Then
                    For Each toolItem In tools
                        menu.Items.Add(toolItem)
                    Next
                End If
                If space IsNot Nothing Then menu.Items.Add(space)
                b.ContextMenu = menu
            End If
            OpensWindowsMenu(b, Function() entry.Root)
            DriveButtons.Children.Add(b)
        Next
        ' FILEDO-1652: each linked device after the drives.
        For Each deviceButton In If(LinkedDeviceButtons?.Invoke(), Enumerable.Empty(Of Button)())
            If _options.Flat Then deviceButton.BorderThickness = New Thickness(0)
            DriveButtons.Children.Add(deviceButton)
        Next
        ' FILEDO-0451: the account's devices after the drives.
        Dim extra = ExtraDriveButton?.Invoke()
        If extra IsNot Nothing Then DriveButtons.Children.Add(extra)
        UpdateDriveText()
        If focusedName IsNot Nothing Then
            Dim all = DriveButtons.Children.OfType(Of PanelDriveButton)().ToList()
            Dim restore = all.FirstOrDefault(Function(btn) String.Equals(AutomationProperties.GetName(btn), focusedName, StringComparison.Ordinal))
            If restore Is Nothing Then restore = all.FirstOrDefault()
            restore?.FocusTemporarily()
        End If
    End Sub

    ' Shows Windows' own menu of a folder or drive, the button's items after it; False = this place has none, and the
    ' button's own menu opens (FILEDO-1084).
    Public Property WindowsMenu As Func(Of String, ContextMenu, Boolean)

    Private Sub OpensWindowsMenu(button As FrameworkElement, folder As Func(Of String))
        AddHandler button.ContextMenuOpening, Sub(s, e)
                                                  If WindowsMenu IsNot Nothing AndAlso WindowsMenu(folder(), button.ContextMenu) Then e.Handled = True
                                              End Sub
    End Sub

    ' The window's drive tools for one drive (FILEDO-0420); Nothing = none.
    Public Property DriveToolItems As Func(Of DriveEntry, List(Of MenuItem))

    ' FILEDO-1070: "Analyze disk space" of any drive's right-click menu.
    Public Property DriveSpaceItem As Func(Of DriveEntry, MenuItem)

    ' A button the window puts after the drives (FILEDO-0451: "Devices"); Nothing = none.
    Public Property ExtraDriveButton As Func(Of UIElement)

    ' FILEDO-1652: the window's buttons of the linked devices; Nothing or none on an unlinked PC.
    Public Property LinkedDeviceButtons As Func(Of IEnumerable(Of Button))

    Public ReadOnly Property Drives As IReadOnlyList(Of DriveEntry)
        Get
            Return _drives
        End Get
    End Property

    ' ---- the choices of the Panels pages (FILEDO-0467) ----

    Private _choices As New PanelOptions()

    ' FILEDO-1863: the account's device and folder names arrived or changed; tabs and the path line say them.
    Friend Sub RefreshPlaceNames()
        RebuildTabs()
        UpdatePath()
        UpdateDriveText()
    End Sub

    Public Sub ApplyPanelOptions(choices As PanelOptions)
        _choices = choices
        RebuildTabs()
    End Sub

    ' A drive chosen: its root, or the folder last shown on it.
    Public Sub GoToDrive(root As String)
        NavigateTo(DriveTarget(root))
    End Sub

    Friend Function DriveTarget(root As String) As String
        If Not _choices.DriveToLastFolder Then Return root
        Dim last = State.History.Items.FirstOrDefault(Function(f) String.Equals(DriveProbe.RootOf(f), root, StringComparison.OrdinalIgnoreCase))
        Return If(last, root)
    End Function

    Private Sub MarkDriveButtons()
        Dim root = DriveProbe.RootOf(If(View.Folder, ""))
        Dim entry = _drives.FirstOrDefault(Function(d) String.Equals(d.Root, root, StringComparison.OrdinalIgnoreCase))
        ' FILEDO-1863: a linked device's button carries its id and is marked the same way.
        Dim deviceId = DevicePlace.DeviceIdOf(View.Folder)
        For Each driveButton In DriveButtons.Children.OfType(Of Button)()
            Dim panelBtn = TryCast(driveButton, PanelDriveButton)
            Dim isCurrent As Boolean
            If panelBtn IsNot Nothing Then
                If Not panelBtn.IsSelectable Then
                    isCurrent = False
                ElseIf panelBtn.LinkedDeviceId IsNot Nothing Then
                    isCurrent = String.Equals(panelBtn.LinkedDeviceId, deviceId, StringComparison.Ordinal)
                ElseIf panelBtn.DriveRoot IsNot Nothing Then
                    isCurrent = If(entry IsNot Nothing,
                                   String.Equals(panelBtn.DriveRoot, entry.Root, StringComparison.OrdinalIgnoreCase),
                                   Not String.IsNullOrEmpty(View.Folder) AndAlso View.Folder.StartsWith(panelBtn.DriveRoot, StringComparison.OrdinalIgnoreCase))
                Else
                    isCurrent = False
                End If
                panelBtn.IsSelected = isCurrent
            Else
                Dim linkedId = TryCast(driveButton.Tag, String)
                Dim captionBlock = TryCast(driveButton.Content, TextBlock)
                Dim label = If(captionBlock IsNot Nothing, captionBlock.Text, TryCast(driveButton.Content, String))
                isCurrent = If(linkedId IsNot Nothing, String.Equals(linkedId, deviceId, StringComparison.Ordinal),
                               entry IsNot Nothing AndAlso label IsNot Nothing AndAlso String.Equals(label & ":", entry.Letter, StringComparison.OrdinalIgnoreCase))
            End If
            If _scheme IsNot Nothing Then
                driveButton.Background = _scheme.Brush(If(isCurrent, "cursor.bar", "keybar.surface"))
                driveButton.Foreground = _scheme.Brush(If(isCurrent, "cursor.text", "keybar.text"))
                driveButton.BorderBrush = _scheme.Brush("frame")
            Else
                driveButton.Background = If(isCurrent, _role("SurfaceSelected"), _role("Control"))
                driveButton.Foreground = _role("TextPrimary")
                driveButton.BorderBrush = If(isCurrent, _role("Accent"), _role("Border"))
            End If
        Next
    End Sub

    Private Sub UpdateDriveText()
        MarkDriveButtons()
        If WorkingListStore.IsWorkingListPath(View.Folder) Then
            Dim missingCount = View.List.Items.Where(Function(i) i.IsMissing).Count()
            Dim countText = String.Format(_culture, CommanderText.T("wl.status.count", _lang), View.List.Items.Count)
            If missingCount > 0 Then countText &= "  -  " & String.Format(_culture, CommanderText.T("wl.status.missing", _lang), missingCount)
            DriveText.Text = countText
            Return
        End If
        Dim root = DriveProbe.RootOf(If(View.Folder, ""))
        Dim entry = _drives.FirstOrDefault(Function(d) String.Equals(d.Root, root, StringComparison.OrdinalIgnoreCase))
        If DevicePlace.IsListPath(View.Folder) OrElse DevicePlace.IsDevicePath(View.Folder) Then
            DriveText.Text = DevicePlace.DriveBarText(View.Folder, _lang)
            Return
        End If
        If NetworkDevices.IsDevicesPath(View.Folder) Then
            DriveText.Text = CommanderText.T("net.place", _lang)
            Return
        End If
        If entry Is Nothing Then
            DriveText.Text = If(root.StartsWith("\\", StringComparison.Ordinal), root.TrimEnd("\"c) & "  " & CommanderText.T("drive.network", _lang), root)
            Return
        End If
        DriveText.Text = entry.Describe(_lang, _culture)
        ' The free space changes as files come and go; ask the drive again off the screen thread.
        Task.Run(Function() DriveProbe.Query(entry)).ContinueWith(
            Sub(t)
                If t.Status = TaskStatus.RanToCompletion AndAlso t.Result Then
                    Dispatcher.BeginInvoke(Sub()
                                               entry.Ready = True
                                               If String.Equals(DriveProbe.RootOf(If(View.Folder, "")), entry.Root, StringComparison.OrdinalIgnoreCase) Then
                                                   DriveText.Text = entry.Describe(_lang, _culture)
                                               End If
                                           End Sub)
                End If
            End Sub)
    End Sub

    ' ---- views, counts, info ----------------------------------------------------------------------

    Public Event CustomColumnViewChanged As EventHandler(Of ColumnViewDef)

    Private Sub OnCustomViewChanged(sender As Object, e As EventArgs)
        Dim active = View.List.ActiveColumnView
        If active Is Nothing Then Return
        active.Widths.Clear()
        For Each pair In View.List.CustomColumnWidths
            active.Widths(pair.Key) = pair.Value
        Next
        active.SortFieldId = View.List.CustomSortFieldId
        active.SortDescending = View.List.CustomSortDescending
        RaiseEvent CustomColumnViewChanged(Me, active)
    End Sub

    Public Function IsColumnViewActive(viewId As String) As Boolean
        Return View.List.IsCustomColumnsActive AndAlso
               View.List.ActiveColumnView IsNot Nothing AndAlso
               String.Equals(View.List.ActiveColumnView.Id, viewId, StringComparison.OrdinalIgnoreCase)
    End Function

    Public Sub SetCustomColumnView(columnView As ColumnViewDef)
        If columnView Is Nothing Then
            SetViewMode(PanelViewMode.Full)
            Return
        End If
        State.ViewMode = PanelViewMode.CustomColumns
        State.ColumnViewId = columnView.Id
        View.List.SetCustomColumnView(columnView)
        View.SetUserViewMode(PanelViewMode.CustomColumns)
        RaiseEvent StateChanged(Me, EventArgs.Empty)
    End Sub

    Public Sub SetViewMode(mode As PanelViewMode)
        State.ViewMode = mode
        If mode <> PanelViewMode.CustomColumns Then
            State.ColumnViewId = ""
            View.List.ActiveColumnView = Nothing
        End If
        View.SetUserViewMode(mode)
        RaiseEvent StateChanged(Me, EventArgs.Empty)
    End Sub

    ' Keeps sorting and widths in the state after the list changed them.
    Private Sub KeepView()
        Dim widths = View.List.GetColumnWidths()
        For i = 0 To 2
            State.ColumnWidths(i) = widths(i)
        Next
        RaiseEvent StateChanged(Me, EventArgs.Empty)
    End Sub

    Public Sub UpdateFilterPill()
        If _filterPill Is Nothing Then Return
        Dim parts As New List(Of String)()
        If View.KindFilter.Length > 0 Then parts.Add(View.KindFilter)
        If View.NameFilter.Length > 0 Then parts.Add(View.NameFilter)
        If parts.Count = 0 Then
            _filterPill.Visibility = Visibility.Collapsed
        Else
            _filterPillText.Text = String.Join(" · ", parts)
            _filterPill.Visibility = Visibility.Visible
        End If
    End Sub

    Private Sub UpdateStatus()
        UpdateFilterPill()
        Dim sort = View.List.Sort
        If sort.Column <> State.SortColumn OrElse sort.Descending <> State.SortDescending Then
            State.SortColumn = sort.Column
            State.SortDescending = sort.Descending
            RaiseEvent StateChanged(Me, EventArgs.Empty)
        End If
        ' Language and culture are fixed for the lifetime of this host.
        If _tallyVersion <> View.List.ContentVersion Then
            _tallyText = PanelCounts.Tally(View.List.Items).Text(_lang, _culture)
            _tallyVersion = View.List.ContentVersion
        End If
        Dim statusText = _tallyText
        If View.Branch.IsActive Then
            statusText = View.Branch.SummaryText(_lang, _culture) & "  |  " & statusText
        ElseIf WorkingListStore.IsWorkingListPath(View.Folder) Then
            Dim cur = View.List.CursorItem
            If cur IsNot Nothing AndAlso Not cur.IsParent Then
                Dim ctx = If(cur.IsMissing, CommanderText.T("wl.missing", _lang) & " - " & cur.FullPath, cur.ParentFolder)
                If Not String.IsNullOrEmpty(ctx) Then statusText &= "  |  " & ctx
            End If
        End If
        StatusLine.Text = statusText
    End Sub

    ' The names an action works on: the marked rows, else the row under the cursor ("..": none).
    Public Function SelectedNames() As List(Of String)
        Dim marked = View.List.Items.Where(Function(i) i.Marked).Select(Function(i) i.Name).ToList()
        If marked.Count > 0 Then Return marked
        Dim item = View.List.CursorItem
        If item Is Nothing OrElse item.IsParent Then Return New List(Of String)()
        Return New List(Of String) From {item.Name}
    End Function

    ' Ctrl+L: counts the selection with everything inside its folders, off the screen thread.
    Public Sub ShowSelectionSize()
        Dim folder = View.Folder
        If String.IsNullOrEmpty(folder) Then Return
        Dim items = View.List.Items.Where(Function(i) i.Marked).ToList()
        If items.Count = 0 Then
            Dim current = View.List.CursorItem
            If current IsNot Nothing AndAlso Not current.IsParent Then items.Add(current)
        End If
        If items.Count = 0 Then items = View.List.Items.Where(Function(i) Not i.IsParent).ToList()
        ShowSizeOf(items)
    End Sub

    ' The size of the named rows of the shown folder, in the strip under the list.
    Friend Sub ShowSizeOf(names As List(Of String))
        Dim wanted As New HashSet(Of String)(names, StringComparer.Ordinal)
        ShowSizeOf(View.List.Items.Where(Function(i) Not i.IsParent AndAlso wanted.Contains(i.Name)).ToList())
    End Sub

    Friend Sub ShowSizeOf(items As List(Of PanelItem))
        Dim folder = View.Folder
        If String.IsNullOrEmpty(folder) OrElse items.Count = 0 Then Return
        Dim cts As New CancellationTokenSource()
        Dim previous = Interlocked.Exchange(_infoCts, cts)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
        SetInfoTone(PanelInfoTone.Normal)
        SetInfoAction(Nothing, Nothing)
        SetInfoSecondaryAction(Nothing, Nothing)
        InfoText.Text = CommanderText.T("info.counting", _lang)
        InfoStrip.Visibility = Visibility.Visible
        Dim token = cts.Token
        ' The index's numbers of a tree with links, shown while the walk makes them exact.
        Dim early As Action(Of SelectionSize) =
            Sub(size) Dispatcher.BeginInvoke(Sub()
                                                 If Not token.IsCancellationRequested Then InfoText.Text = size.Text(_lang, _culture) & "  " & CommanderText.T("info.counting", _lang)
                                             End Sub)
        Task.Run(Function() SelectionSize.Count(folder, items, token, early:=early), token).ContinueWith(
            Sub(t)
                If t.Status <> TaskStatus.RanToCompletion OrElse t.Result Is Nothing OrElse token.IsCancellationRequested Then Return
                Dispatcher.BeginInvoke(Sub()
                                           If Not token.IsCancellationRequested Then InfoText.Text = t.Result.Text(_lang, _culture)
                                       End Sub)
            End Sub)
    End Sub

    ' Optional one-click action button inside the panel info strip (FILEDO-0773).
    Public Sub SetInfoAction(label As String, action As Action)
        If Not String.IsNullOrEmpty(label) AndAlso action IsNot Nothing Then
            _infoActionHandler = action
            InfoAction.Content = label
            AutomationProperties.SetName(InfoAction, label)
            InfoAction.Visibility = Visibility.Visible
        Else
            _infoActionHandler = Nothing
            InfoAction.Content = ""
            InfoAction.Visibility = Visibility.Collapsed
        End If
    End Sub

    ' Optional secondary action button inside the panel info strip (placed left of InfoAction).
    Public Sub SetInfoSecondaryAction(label As String, action As Action)
        If Not String.IsNullOrEmpty(label) AndAlso action IsNot Nothing Then
            _infoSecondaryActionHandler = action
            InfoSecondaryAction.Content = label
            AutomationProperties.SetName(InfoSecondaryAction, label)
            InfoSecondaryAction.Visibility = Visibility.Visible
        Else
            _infoSecondaryActionHandler = Nothing
            InfoSecondaryAction.Content = ""
            InfoSecondaryAction.Visibility = Visibility.Collapsed
        End If
    End Sub

    Public ReadOnly Property InfoTone As PanelInfoTone
        Get
            Return _infoTone
        End Get
    End Property

    ' Applies theme role brushes for the panel's inline notice bar.
    Public Sub SetInfoTone(tone As PanelInfoTone)
        _infoTone = tone
        Select Case tone
            Case PanelInfoTone.Warning
                InfoStrip.Background = _role("WarningTint")
                InfoStrip.BorderBrush = _role("Warning")
                InfoStrip.BorderThickness = New Thickness(0, 2, 0, 0)
                InfoText.Foreground = _role("TextPrimary")
            Case PanelInfoTone.[Error]
                InfoStrip.Background = _role("DangerTint")
                InfoStrip.BorderBrush = _role("Danger")
                InfoStrip.BorderThickness = New Thickness(0, 2, 0, 0)
                InfoText.Foreground = _role("TextPrimary")
            Case Else
                InfoStrip.Background = _role("SurfaceSelected")
                InfoStrip.BorderBrush = _role("Border")
                InfoStrip.BorderThickness = New Thickness(0, 1, 0, 0)
                InfoText.Foreground = _role("TextPrimary")
        End Select
    End Sub

    Public Sub HideInfo()
        Dim previous = Interlocked.Exchange(_infoCts, Nothing)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
        SetInfoAction(Nothing, Nothing)
        SetInfoSecondaryAction(Nothing, Nothing)
        SetInfoTone(PanelInfoTone.Normal)
        InfoStrip.Visibility = Visibility.Collapsed
    End Sub
End Class
