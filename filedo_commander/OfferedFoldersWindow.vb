Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives
Imports System.Windows.Interop

' The single-instance, non-modal, resizable "What is open to my devices" window (FILEDO-1657,
' REMOTE-CONTROL 0.29 rule 33, WINDOW.md 0.29 sections 3, 4b, and 6).
' Opening it changes nothing. Every change takes effect at once (no Save, Apply, OK, or Refresh).
' With Share Manager present, Open hands over to Share Manager and opens no Commander window.
Friend NotInheritable Class OfferedFoldersWindow
    Inherits Window

    Public Const DefaultWindowWidth As Double = 680
    Public Const DefaultWindowHeight As Double = 500
    Public Const MinWindowWidth As Double = 520
    Public Const MinWindowHeight As Double = 360

    Private Shared _instance As OfferedFoldersWindow

    Private ReadOnly _ops As IOfferedFoldersOperations
    Private ReadOnly _store As SettingsStore
    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _openedEntryId As String
    Private ReadOnly _opsChangedHandler As EventHandler
    Private ReadOnly _cts As New CancellationTokenSource()

    Private ReadOnly _actionsPanel As WrapPanel
    Private ReadOnly _addDriveButton As Button
    Private ReadOnly _addFolderButton As Button
    Private ReadOnly _addAllDrivesButton As Button
    Private ReadOnly _showAllDrivesButton As Button
    Private ReadOnly _stateText As TextBlock
    Private ReadOnly _warningText As TextBlock
    Private ReadOnly _refusalText As TextBlock
    Private ReadOnly _pendingPanel As StackPanel
    Private ReadOnly _emptyText As TextBlock
    Private ReadOnly _listPanel As StackPanel

    Private _closed As Boolean
    Private _rendering As Boolean
    Private _busy As Boolean
    Private _displayedSnapshot As OfferedSnapshot = New OfferedSnapshot()

    Friend Shared ReadOnly Property ActiveInstance As OfferedFoldersWindow
        Get
            Return _instance
        End Get
    End Property

    ' Single-instance entry point; hands over to Share Manager without creating a window when installed.
    Friend Shared Function Open(owner As Window, store As SettingsStore, lang As String,
                                role As Func(Of String, Brush), ops As IOfferedFoldersOperations) As OfferedFoldersWindow
        If ops Is Nothing Then Throw New ArgumentNullException(NameOf(ops))
        If ops.Producer = OfferedProducer.ShareManager OrElse ops.IsShareManagerInstalled() Then
            ops.HandOverToShareManager()
            ops.Dispose()
            Return Nothing
        End If
        Dim ownerHandle = If(owner Is Nothing, IntPtr.Zero, New WindowInteropHelper(owner).Handle)
        Dim headless = CommanderSettings.HeadlessForTest OrElse ownerHandle = IntPtr.Zero
        If _instance IsNot Nothing Then
            If Not headless AndAlso _instance.WindowState = WindowState.Minimized Then _instance.WindowState = WindowState.Normal
            If Not headless Then _instance.Activate()
            _instance.RefreshFromModel()
            ops.Dispose()
            Return _instance
        End If
        Dim win As New OfferedFoldersWindow(store, lang, role, ops)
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

    Friend Sub New(store As SettingsStore, lang As String, role As Func(Of String, Brush), ops As IOfferedFoldersOperations)
        If ops Is Nothing Then Throw New ArgumentNullException(NameOf(ops))
        _store = store
        _lang = lang
        _role = role
        _ops = ops
        _openedEntryId = If(ops.CurrentEntryId(), "").Trim()

        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        Title = PersonalTexts.T("offered-screen", lang)
        AutomationProperties.SetAutomationId(Me, "offered-screen")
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

        ' Header: title and ? / F1 help (no Refresh button).
        Dim header As New DockPanel() With {.Margin = New Thickness(0, 0, 0, 8)}
        Dim helpButton = CommanderHelp.DialogHelp(Me, CommanderHelpContent.ExternalControl, lang, role)
        DockPanel.SetDock(helpButton, Dock.Right)
        header.Children.Add(helpButton)

        Dim titleText As New TextBlock() With {
            .Text = Title,
            .FontWeight = FontWeights.SemiBold,
            .FontSize = 15,
            .VerticalAlignment = VerticalAlignment.Center,
            .Foreground = role("TextPrimary")
        }
        header.Children.Add(titleText)
        DockPanel.SetDock(header, Dock.Top)
        root.Children.Add(header)

        ' Footer: only Close (Escape also closes via IsCancel); no Save, Apply, or OK button.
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

        Dim body As New StackPanel()

        ' Action toolbar: Add drive, Add folder, and conditionally Add all drives / Show all drives again.
        _actionsPanel = New WrapPanel() With {.Margin = New Thickness(0, 0, 0, 8)}
        _addDriveButton = MakeButton(PersonalTexts.T("offered-add-drive", lang), "offered-add-drive")
        _addDriveButton.Margin = New Thickness(0, 0, 6, 4)
        AddHandler _addDriveButton.Click, AddressOf OnAddDriveClicked
        _actionsPanel.Children.Add(_addDriveButton)

        _addFolderButton = MakeButton(PersonalTexts.T("offered-add-folder", lang), "offered-add-folder")
        _addFolderButton.Margin = New Thickness(0, 0, 6, 4)
        AddHandler _addFolderButton.Click, Async Sub() Await OnAddFolderClickedAsync()
        _actionsPanel.Children.Add(_addFolderButton)

        _addAllDrivesButton = MakeButton(PersonalTexts.T("offered-add-all-drives", lang), "offered-add-all-drives")
        _addAllDrivesButton.Margin = New Thickness(0, 0, 6, 4)
        AddHandler _addAllDrivesButton.Click, Async Sub() Await RunAddAllDrivesAsync()

        _showAllDrivesButton = MakeButton(PersonalTexts.T("offered-show-all-drives", lang), "offered-show-all-drives")
        _showAllDrivesButton.Margin = New Thickness(0, 0, 6, 4)
        AddHandler _showAllDrivesButton.Click, Async Sub() Await RunShowAllDrivesAgainAsync()

        body.Children.Add(_actionsPanel)

        _stateText = New TextBlock() With {
            .TextWrapping = TextWrapping.Wrap,
            .Foreground = role("TextMuted"),
            .Margin = New Thickness(0, 0, 0, 8)
        }
        body.Children.Add(_stateText)

        _warningText = New TextBlock() With {
            .TextWrapping = TextWrapping.Wrap,
            .Foreground = role("TextPrimary"),
            .Margin = New Thickness(0, 0, 0, 8),
            .Visibility = Visibility.Collapsed
        }
        AutomationProperties.SetLiveSetting(_warningText, AutomationLiveSetting.Polite)
        body.Children.Add(_warningText)

        _refusalText = New TextBlock() With {
            .TextWrapping = TextWrapping.Wrap,
            .Foreground = role("Danger"),
            .Margin = New Thickness(0, 0, 0, 8),
            .Visibility = Visibility.Collapsed
        }
        AutomationProperties.SetLiveSetting(_refusalText, AutomationLiveSetting.Polite)
        body.Children.Add(_refusalText)

        _pendingPanel = New StackPanel() With {.Margin = New Thickness(0, 0, 0, 4)}
        body.Children.Add(_pendingPanel)

        _emptyText = New TextBlock() With {
            .Text = PersonalTexts.T("offered-empty", lang),
            .TextWrapping = TextWrapping.Wrap,
            .Foreground = role("TextPrimary"),
            .Margin = New Thickness(0, 0, 0, 8),
            .Visibility = Visibility.Collapsed
        }
        AutomationProperties.SetAutomationId(_emptyText, "offered-empty")
        AutomationProperties.SetName(_emptyText, _emptyText.Text)
        body.Children.Add(_emptyText)

        _listPanel = New StackPanel()
        AutomationProperties.SetAutomationId(_listPanel, "offered-list")
        AutomationProperties.SetName(_listPanel, PersonalTexts.T("offered-list", lang))
        body.Children.Add(_listPanel)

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
                                                            RefreshFromModel()
                                                        End Sub)
                             End Sub
        AddHandler _ops.Changed, _opsChangedHandler
        AddHandler Loaded, Sub()
                               If _closed Then Return
                               RefreshFromModel()
                           End Sub
        AddHandler Closed, Sub() Cleanup()

        ' Initial pure read so the window shows current state without writing anything.
        RefreshFromModel()
    End Sub

    Friend ReadOnly Property IsClosed As Boolean
        Get
            Return _closed
        End Get
    End Property

    Friend ReadOnly Property DisplayedSnapshot As OfferedSnapshot
        Get
            Return _displayedSnapshot
        End Get
    End Property

    Friend ReadOnly Property EntryRowCount As Integer
        Get
            Return _listPanel.Children.Count
        End Get
    End Property

    Friend ReadOnly Property RefusalText As String
        Get
            Return _refusalText.Text
        End Get
    End Property

    Friend ReadOnly Property WarningText As String
        Get
            Return _warningText.Text
        End Get
    End Property

    Friend ReadOnly Property AddDriveButton As Button
        Get
            Return _addDriveButton
        End Get
    End Property

    Friend ReadOnly Property AddFolderButton As Button
        Get
            Return _addFolderButton
        End Get
    End Property

    Friend ReadOnly Property AddAllDrivesButton As Button
        Get
            Return _addAllDrivesButton
        End Get
    End Property

    Friend ReadOnly Property ShowAllDrivesButton As Button
        Get
            Return _showAllDrivesButton
        End Get
    End Property

    Friend ReadOnly Property EmptyTextControl As TextBlock
        Get
            Return _emptyText
        End Get
    End Property

    Friend Sub RefreshFromModel()
        If _closed Then Return
        Dim currentEntry = If(_ops.CurrentEntryId(), "").Trim()
        If _ops.Producer = OfferedProducer.ShareManager OrElse _ops.IsShareManagerInstalled() Then
            Close()
            Return
        End If
        If Not _ops.IsPersonalActive() OrElse
           (_openedEntryId.Length > 0 AndAlso Not String.Equals(currentEntry, _openedEntryId, StringComparison.Ordinal)) Then
            Close()
            Return
        End If
        RenderSnapshot(_ops.Snapshot(_lang))
    End Sub

    Friend Function BuildAddDriveMenu() As ContextMenu
        Dim menu As New ContextMenu()
        Dim available = If(_displayedSnapshot?.AvailableDrivesToAdd, Array.Empty(Of OfferedDriveInfo)())
        If available.Count = 0 Then
            menu.Items.Add(New MenuItem() With {
                .Header = ExchangeTexts.T("exch.offered.addDrive.none", _lang),
                .IsEnabled = False
            })
            Return menu
        End If
        For Each drive In available
            Dim captured = drive.RootPath
            Dim mi As New MenuItem() With {.Header = drive.DisplayLabel().Replace("_", "__")}
            AddHandler mi.Click, Async Sub() Await RunAddDriveAsync(captured)
            menu.Items.Add(mi)
        Next
        Return menu
    End Function

    Friend Async Function RunAddDriveAsync(driveRoot As String) As Task(Of OfferedEditResult)
        Return Await ExecuteActionAsync(Function(ct) _ops.AddDriveAsync(driveRoot, _lang, ct))
    End Function

    Friend Async Function RunAddFolderAsync(folderPath As String) As Task(Of OfferedEditResult)
        Return Await ExecuteActionAsync(Function(ct) _ops.AddFolderAsync(folderPath, _lang, ct))
    End Function

    Friend Async Function RunRenameAsync(idOrPath As String, newName As String) As Task(Of OfferedEditResult)
        Return Await ExecuteActionAsync(Function(ct) _ops.RenameAsync(idOrPath, newName, _lang, ct))
    End Function

    Friend Async Function RunSetReadOnlyAsync(idOrPath As String, isReadOnly As Boolean) As Task(Of OfferedEditResult)
        Return Await ExecuteActionAsync(Function(ct) _ops.SetReadOnlyAsync(idOrPath, isReadOnly, _lang, ct))
    End Function

    Friend Async Function RunRemoveAsync(idOrPath As String) As Task(Of OfferedEditResult)
        Return Await ExecuteActionAsync(Function(ct) _ops.RemoveAsync(idOrPath, _lang, ct))
    End Function

    Friend Async Function RunAddAllDrivesAsync() As Task(Of OfferedEditResult)
        Return Await ExecuteActionAsync(Function(ct) _ops.AddAllDrivesAsync(_lang, ct))
    End Function

    Friend Async Function RunShowAllDrivesAgainAsync() As Task(Of OfferedEditResult)
        Return Await ExecuteActionAsync(Function(ct) _ops.ShowAllDrivesAgainAsync(_lang, ct))
    End Function

    Private Async Function ExecuteActionAsync(work As Func(Of CancellationToken, Task(Of OfferedEditResult))) As Task(Of OfferedEditResult)
        If _closed OrElse _busy Then Return Nothing
        _busy = True
        Dim result As OfferedEditResult = Nothing
        Try
            result = Await work(_cts.Token)
            If _closed Then Return result
            If result Is Nothing OrElse Not result.Ok Then
                Dim msg = If(result IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(result.ErrorText),
                             result.ErrorText,
                             ExchangeTexts.T("exch.offered.action.failed", _lang))
                ShowRefusal(msg)
            Else
                ShowRefusal("")
            End If
            RefreshFromModel()
        Catch ex As OperationCanceledException
            Return Nothing
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            If Not _closed Then
                ShowRefusal(ExchangeTexts.T("exch.offered.action.failed", _lang))
                RefreshFromModel()
            End If
        Finally
            _busy = False
        End Try
        Return result
    End Function

    Private Sub OnAddDriveClicked(sender As Object, e As RoutedEventArgs)
        Dim menu = BuildAddDriveMenu()
        _addDriveButton.ContextMenu = menu
        menu.PlacementTarget = _addDriveButton
        menu.Placement = PlacementMode.Bottom
        menu.IsOpen = True
    End Sub

    Private Async Function OnAddFolderClickedAsync() As Task
        If _closed OrElse _busy Then Return
        Dim picked = _ops.PickFolderToAdd(Me, _lang)
        If String.IsNullOrWhiteSpace(picked) Then Return
        Await RunAddFolderAsync(picked)
    End Function

    Private Sub RenderSnapshot(snap As OfferedSnapshot)
        If snap Is Nothing Then Return
        _rendering = True
        Try
            _displayedSnapshot = snap
            Dim available = If(snap.AvailableDrivesToAdd, Array.Empty(Of OfferedDriveInfo)())
            _addDriveButton.IsEnabled = available.Count > 0

            ToggleActionButton(_addAllDrivesButton, snap.CanAddAllDrives, insertBefore:=_showAllDrivesButton)
            ToggleActionButton(_showAllDrivesButton, snap.State = OfferedStateKind.Edited)

            _stateText.Text = OfferedFoldersModel.StateSummaryText(snap, _lang)
            _stateText.Visibility = If(String.IsNullOrEmpty(_stateText.Text), Visibility.Collapsed, Visibility.Visible)

            _warningText.Text = If(snap.WarningText, "")
            _warningText.Visibility = If(String.IsNullOrEmpty(_warningText.Text), Visibility.Collapsed, Visibility.Visible)

            _pendingPanel.Children.Clear()
            If snap.State = OfferedStateKind.Edited AndAlso snap.PendingNewDrives IsNot Nothing Then
                Dim offerIndex = 0
                For Each pendingDrive In snap.PendingNewDrives
                    offerIndex += 1
                    _pendingPanel.Children.Add(BuildPendingOfferButton(pendingDrive, offerIndex))
                Next
            End If

            _emptyText.Visibility = If(snap.IsEmpty, Visibility.Visible, Visibility.Collapsed)

            _listPanel.Children.Clear()
            If snap.Entries IsNot Nothing Then
                Dim rowIndex = 0
                For Each entry In snap.Entries
                    rowIndex += 1
                    _listPanel.Children.Add(BuildEntryRow(entry, rowIndex))
                Next
            End If
        Finally
            _rendering = False
        End Try
    End Sub

    Private Sub ToggleActionButton(button As Button, shouldShow As Boolean, Optional insertBefore As Button = Nothing)
        Dim present = _actionsPanel.Children.Contains(button)
        If shouldShow AndAlso Not present Then
            Dim idx = If(insertBefore IsNot Nothing, _actionsPanel.Children.IndexOf(insertBefore), -1)
            If idx >= 0 Then
                _actionsPanel.Children.Insert(idx, button)
            Else
                _actionsPanel.Children.Add(button)
            End If
        ElseIf Not shouldShow AndAlso present Then
            _actionsPanel.Children.Remove(button)
        End If
    End Sub

    Private Function BuildPendingOfferButton(drive As OfferedDriveInfo, index As Integer) As Button
        Dim caption = PersonalTexts.Format("offered-new-drive-offer", _lang, "{drive}", drive.DisplayLabel())
        Dim b As New Button() With {
            .Content = New TextBlock() With {.Text = caption, .TextWrapping = TextWrapping.Wrap, .Foreground = _role("TextPrimary")},
            .HorizontalContentAlignment = HorizontalAlignment.Left,
            .HorizontalAlignment = HorizontalAlignment.Stretch,
            .Padding = New Thickness(10, 6, 10, 6),
            .Margin = New Thickness(0, 0, 0, 6),
            .Background = _role("SurfaceSelected"),
            .BorderBrush = _role("Border"),
            .BorderThickness = New Thickness(1)
        }
        Dim id = OfferedFoldersModel.PendingOfferId(index)
        AutomationProperties.SetAutomationId(b, id)
        AutomationProperties.SetName(b, caption)
        Dim capturedRoot = drive.RootPath
        AddHandler b.Click, Async Sub() Await RunAddDriveAsync(capturedRoot)
        Return b
    End Function

    Private Function BuildEntryRow(entry As OfferedEntry, index As Integer) As Border
        Dim rowId = OfferedFoldersModel.RowAutomationId(index)
        Dim stack As New StackPanel()

        Dim titleLine As New TextBlock() With {
            .Text = entry.Name,
            .FontWeight = FontWeights.SemiBold,
            .Foreground = _role("TextPrimary"),
            .TextWrapping = TextWrapping.Wrap
        }
        stack.Children.Add(titleLine)

        Dim meta = OfferedFoldersModel.EntryMetaLine(entry, _lang)
        If meta.Length > 0 Then
            stack.Children.Add(New TextBlock() With {
                .Text = meta,
                .Foreground = _role("TextMuted"),
                .TextWrapping = TextWrapping.Wrap,
                .Margin = New Thickness(0, 2, 0, 0)
            })
        End If

        If Not entry.IsOfferedNow AndAlso Not String.IsNullOrWhiteSpace(entry.HoldDetail) Then
            stack.Children.Add(New TextBlock() With {
                .Text = entry.HoldDetail,
                .Foreground = _role("Danger"),
                .TextWrapping = TextWrapping.Wrap,
                .Margin = New Thickness(0, 2, 0, 0)
            })
        End If

        Dim actions As New WrapPanel() With {.Margin = New Thickness(0, 6, 0, 0)}

        Dim roCheck As New CheckBox() With {
            .Content = PersonalTexts.T("offered-read-only", _lang),
            .IsChecked = entry.IsReadOnly,
            .Foreground = _role("TextPrimary"),
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(0, 0, 10, 0)
        }
        AutomationProperties.SetAutomationId(roCheck, OfferedFoldersModel.RowReadOnlyId(index))
        AutomationProperties.SetName(roCheck, entry.Name & " - " & PersonalTexts.T("offered-read-only", _lang))
        Dim capturedId = entry.Id
        AddHandler roCheck.Click, Async Sub()
                                      If _rendering Then Return
                                      Await RunSetReadOnlyAsync(capturedId, roCheck.IsChecked.GetValueOrDefault())
                                  End Sub
        actions.Children.Add(roCheck)

        Dim renameButton = MakeButton(PersonalTexts.T("offered-rename", _lang), OfferedFoldersModel.RowRenameId(index))
        renameButton.Margin = New Thickness(0, 0, 6, 0)
        Dim capturedName = entry.Name
        AddHandler renameButton.Click, Async Sub()
                                           If _closed OrElse _busy Then Return
                                           Dim newName = _ops.PromptRename(Me, capturedName, _lang, _role)
                                           If String.IsNullOrWhiteSpace(newName) Then Return
                                           Await RunRenameAsync(capturedId, newName.Trim())
                                       End Sub
        actions.Children.Add(renameButton)

        Dim removeButton = MakeButton(PersonalTexts.T("offered-remove", _lang), OfferedFoldersModel.RowRemoveId(index))
        AddHandler removeButton.Click, Async Sub() Await RunRemoveAsync(capturedId)
        actions.Children.Add(removeButton)

        stack.Children.Add(actions)

        Dim card As New Border() With {
            .Child = stack,
            .Background = _role("SurfaceRaised"),
            .BorderBrush = _role("Border"),
            .BorderThickness = New Thickness(1),
            .Padding = New Thickness(10, 8, 10, 8),
            .Margin = New Thickness(0, 0, 0, 6)
        }
        AutomationProperties.SetAutomationId(card, rowId)
        AutomationProperties.SetName(card, If(meta.Length > 0, entry.Name & ", " & meta, entry.Name))
        Return card
    End Function

    Private Sub ShowRefusal(message As String)
        _refusalText.Text = If(message, "")
        _refusalText.Visibility = If(String.IsNullOrEmpty(_refusalText.Text), Visibility.Collapsed, Visibility.Visible)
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
        RemoveHandler _ops.Changed, _opsChangedHandler
        Try
            _cts.Cancel()
        Catch ex As ObjectDisposedException
        End Try
        _cts.Dispose()
        _ops.Dispose()
    End Sub

End Class

' Small modal rename dialog for offered-screen entries.
Friend NotInheritable Class OfferedRenameDialog

    Private Sub New()
    End Sub

    Friend Shared Function Ask(owner As Window, currentName As String, lang As String, role As Func(Of String, Brush)) As String
        Dim title = PersonalTexts.T("offered-rename", lang)
        Dim label = ExchangeTexts.T("exch.pub.dlg.name", lang)
        Dim w = RunDialogParts.MakeWindow(title, role)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(New TextBlock() With {.Text = label, .Foreground = role("TextPrimary"), .Margin = New Thickness(0, 0, 0, 4)})
        Dim box As New TextBox() With {
            .Text = If(currentName, ""),
            .MinWidth = 340,
            .Background = role("SurfaceSunken"),
            .Foreground = role("TextPrimary"),
            .BorderBrush = role("Accent")
        }
        AutomationProperties.SetAutomationId(box, "offered-rename-input")
        AutomationProperties.SetName(box, label)
        stack.Children.Add(box)
        Dim ok = RunDialogParts.MakeButton(title, role)
        ok.IsDefault = True
        Dim cancel = RunDialogParts.MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True
        Dim answer As String = Nothing
        AddHandler ok.Click, Sub()
                                 If String.IsNullOrWhiteSpace(box.Text) Then Return
                                 answer = box.Text.Trim()
                                 w.DialogResult = True
                             End Sub
        stack.Children.Add(RunDialogParts.ButtonRow(ok, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub()
                                 box.Focus()
                                 box.SelectAll()
                             End Sub
        Return If(w.ShowDialog() = True, answer, Nothing)
    End Function

End Class
