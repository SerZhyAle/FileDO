Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.Generic
Imports System.Linq
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Controls
Imports System.Windows.Input
Imports System.Windows.Interop
Imports System.Windows.Media
Imports System.Windows.Threading
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' What the program that opens the window can do with a line of it.
Friend NotInheritable Class DiskSpaceHost
    ' The window's brush of a theme role.
    Public Role As Func(Of String, Brush)
    Public Language As String = "en"
    ' FileDO's command-line program; Nothing or "" hides "Move to Recycle Bin" and skips growth comparison.
    Public Engine As Func(Of String)
    ' False passes nohist to `filedo sizes --json`, so no look is saved when history is off.
    Public KeepLook As Boolean = True
    ' Start of the finished "sizes" run the window was opened from; Nothing otherwise.
    Public CompareBefore As DateTime?
    ' Shows a folder, with the cursor on a name in it (Nothing = none).
    Public OpenPlace As Action(Of String, String)
    ' The text key of that button.
    Public OpenKey As String = "open.panel"
    ' Starts the verified move of one item to the other panel; False = it could not start. Nothing = no button.
    Public Offload As Func(Of String, Boolean)
    ' Writes a failure to the program's log; the window itself never shows an exception's text.
    Public Report As Action(Of String, Exception)
End Class

' Disk space (FILEDO-1070): the folders of one scan ranked by size with share bars, expanded without a
' second scan, and the largest files anywhere under it. The only change it makes to the disk is
' "filedo delete" without --permanent: the item goes to the Recycle Bin or nothing happens. Shared by
' FileDO Commander and FileDO's window.
Friend NotInheritable Class DiskSpaceWindow
    Inherits Window

    ' Rows shown under one folder, and rows of the largest-files tab.
    Private Const FoldersShown As Integer = 500
    Private Const FilesShown As Integer = 200
    Private Const BarWidth As Double = 160
    Private Const GrowthTimeFormat As String = "yyyy-MM-dd HH:mm"

    Private ReadOnly _host As DiskSpaceHost
    Private ReadOnly _root As String
    Private ReadOnly _tree As TreeView
    Private ReadOnly _files As ListBox
    Private ReadOnly _tabs As TabControl
    Private ReadOnly _summary As TextBlock
    Private ReadOnly _growthNote As TextBlock
    Private ReadOnly _sortSizeButton As Button
    Private ReadOnly _sortGrowthButton As Button
    Private ReadOnly _note As TextBlock
    Private ReadOnly _openButton As Button
    Private ReadOnly _recycleButton As Button
    Private ReadOnly _offloadButton As Button
    Private ReadOnly _excludeButton As Button
    Private ReadOnly _scanButton As Button
    Private ReadOnly _timer As DispatcherTimer
    Private ReadOnly _expanded As New HashSet(Of SpaceFolder)()
    Private _cancel As CancellationTokenSource
    Private _progress As SpaceProgress
    Private _map As SpaceMap
    Private _growth As SpaceGrowth
    Private _growthLoading As Boolean
    Private _sortBy As SpaceSort = SpaceSort.Size
    Private _sortDesc As Boolean = True
    Private _scanGen As Integer
    Private _busy As Boolean

    Public Sub New(root As String, host As DiskSpaceHost)
        _root = root
        _host = host
        Title = DiskSpaceTexts.T("title", host.Language) & " - " & root
        Width = Math.Min(980, SystemParameters.WorkArea.Width * 0.9)
        Height = SystemParameters.WorkArea.Height * 0.7
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        Background = Role("SurfaceWindow")
        Foreground = Role("TextPrimary")

        Dim panel As New DockPanel() With {.Margin = New Thickness(10)}
        _summary = New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 0, 0, 4)}
        AutomationProperties.SetAutomationId(_summary, "space:summary")
        DockPanel.SetDock(_summary, Dock.Top)
        panel.Children.Add(_summary)

        _growthNote = New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 0, 0, 6),
                                            .Foreground = SafeRole("TextMuted", "TextPrimary")}
        AutomationProperties.SetAutomationId(_growthNote, "space:growth")
        DockPanel.SetDock(_growthNote, Dock.Top)
        panel.Children.Add(_growthNote)

        Dim buttons As New WrapPanel() With {.Margin = New Thickness(0, 8, 0, 0)}
        _openButton = NewButton(host.OpenKey, "space:open", AddressOf OpenSelected)
        _recycleButton = NewButton("recycle", "space:recycle", AddressOf RecycleSelected)
        _offloadButton = NewButton("offload", "space:offload", AddressOf OffloadSelected)
        _excludeButton = NewButton("exclude", "space:exclude", AddressOf ExcludeSelected)
        _scanButton = NewButton("cancel", "space:scan", AddressOf ScanOrCancel)
        Dim closeButton = NewButton("close", "space:close", Sub() Close())
        closeButton.IsCancel = True
        For Each b In {_openButton, _recycleButton, _offloadButton, _excludeButton, _scanButton, closeButton}
            buttons.Children.Add(b)
        Next
        If host.Offload Is Nothing Then _offloadButton.Visibility = Visibility.Collapsed
        If host.Engine Is Nothing OrElse String.IsNullOrEmpty(host.Engine()) Then _recycleButton.Visibility = Visibility.Collapsed
        DockPanel.SetDock(buttons, Dock.Bottom)
        panel.Children.Add(buttons)

        _note = New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 6, 0, 0),
                                      .Foreground = Role("TextMuted")}
        AutomationProperties.SetAutomationId(_note, "space:note")
        DockPanel.SetDock(_note, Dock.Bottom)
        panel.Children.Add(_note)

        _tree = New TreeView() With {.Background = Role("SurfaceRaised"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")}
        AutomationProperties.SetName(_tree, DiskSpaceTexts.T("tab.folders", host.Language))
        Dim foldersPane As New DockPanel()
        Dim sortBar As New WrapPanel() With {.Margin = New Thickness(4, 4, 4, 4)}
        sortBar.Children.Add(New TextBlock() With {.Text = T("sortBy"), .Foreground = SafeRole("TextMuted", "TextPrimary"),
                                                    .VerticalAlignment = VerticalAlignment.Center,
                                                    .Margin = New Thickness(0, 0, 6, 4)})
        _sortSizeButton = NewButton("col.size", "space:sortSize", Sub() SetSort(SpaceSort.Size))
        _sortGrowthButton = NewButton("col.growth", "space:sortGrowth", Sub() SetSort(SpaceSort.Growth))
        sortBar.Children.Add(_sortSizeButton)
        sortBar.Children.Add(_sortGrowthButton)
        UpdateSortButtons()
        DockPanel.SetDock(sortBar, Dock.Top)
        foldersPane.Children.Add(sortBar)
        foldersPane.Children.Add(_tree)
        _files = New ListBox() With {.Background = Role("SurfaceRaised"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")}
        AutomationProperties.SetName(_files, DiskSpaceTexts.T("tab.files", host.Language))
        _tabs = New TabControl() With {.Background = Role("SurfaceWindow"), .BorderBrush = Role("Border")}
        _tabs.Items.Add(New TabItem() With {.Header = DiskSpaceTexts.T("tab.folders", host.Language), .Content = foldersPane})
        _tabs.Items.Add(New TabItem() With {.Header = DiskSpaceTexts.T("tab.files", host.Language), .Content = _files})
        panel.Children.Add(_tabs)
        Content = panel

        AddHandler _tree.SelectedItemChanged, Sub() ShowButtons()
        AddHandler _files.SelectionChanged, Sub() ShowButtons()
        AddHandler _tabs.SelectionChanged, Sub() ShowButtons()
        AddHandler _files.MouseDoubleClick, Sub() OpenSelected()
        AddHandler PreviewKeyDown, AddressOf OnKey

        _timer = New DispatcherTimer() With {.Interval = TimeSpan.FromMilliseconds(300)}
        AddHandler _timer.Tick, Sub() ShowProgress()
        AddHandler Loaded, Sub() StartScan()
        AddHandler Closed, Sub()
                               _scanGen += 1
                               _timer.Stop()
                               _cancel?.Cancel()
                           End Sub
    End Sub

    Private Function Role(name As String) As Brush
        Return _host.Role(name)
    End Function

    Private Function SafeRole(name As String, fallback As String) As Brush
        Dim brush = _host.Role(name)
        If brush IsNot Nothing Then Return brush
        Return _host.Role(fallback)
    End Function

    Private Function T(key As String) As String
        Return DiskSpaceTexts.T(key, _host.Language)
    End Function

    Private Function NewButton(key As String, id As String, run As Action) As Button
        Dim button As New Button() With {.Content = T(key), .Margin = New Thickness(0, 0, 4, 4),
                                         .Padding = New Thickness(8, 2, 8, 2)}
        AutomationProperties.SetAutomationId(button, id)
        AddHandler button.Click, Sub() run()
        Return button
    End Function

    ' ---- scan --------------------------------------------------------------------------------------

    Private Async Sub StartScan()
        If _cancel IsNot Nothing Then Return
        _scanGen += 1
        Dim gen = _scanGen
        Dim cancel As New CancellationTokenSource()
        Dim progress As New SpaceProgress()
        Dim exe = If(_host.Engine IsNot Nothing, _host.Engine(), "")
        Dim hasEngine = Not String.IsNullOrWhiteSpace(exe)
        _cancel = cancel
        _progress = progress
        _map = Nothing
        _growth = Nothing
        _growthLoading = hasEngine
        _expanded.Clear()
        _tree.Items.Clear()
        _files.Items.Clear()
        _note.Text = ""
        _scanButton.Content = T("cancel")
        _summary.Foreground = Role("TextPrimary")
        ShowProgress()
        ShowGrowthSummary()
        ShowButtons()
        _timer.Start()

        Dim growthTask As Task(Of SpaceGrowth) = Nothing
        If hasEngine Then
            Dim keepLook = _host.KeepLook
            Dim compareBefore = _host.CompareBefore
            growthTask = Task.Run(Function() SpaceGrowth.Query(exe, _root, keepLook, cancel.Token, _host.Report, compareBefore))
        End If

        Dim map As SpaceMap = Nothing
        Try
            Try
                map = Await Task.Run(Function() SpaceScanner.Scan(_root, progress, cancel.Token))
            Catch ex As Exception
                If _host.Report IsNot Nothing Then _host.Report("scan a folder for the disk space window", ex)
            End Try
            _timer.Stop()
            If gen <> _scanGen Then
                cancel.Cancel()
                If growthTask IsNot Nothing Then
                    Try
                        Await growthTask
                    Catch
                    End Try
                End If
                Return
            End If
            If map Is Nothing OrElse map.Root.Unreadable Then
                _summary.Text = T("rootUnreadable")
                _growthLoading = False
                _growthNote.Text = ""
                cancel.Cancel()
                If growthTask IsNot Nothing Then
                    Try
                        Await growthTask
                    Catch
                    End Try
                End If
                Return
            End If
            If map.Cancelled Then cancel.Cancel()
            _map = map
            Fill()

            If growthTask IsNot Nothing Then
                Dim growth As SpaceGrowth = Nothing
                Try
                    growth = Await growthTask
                Catch ex As Exception
                    If _host.Report IsNot Nothing Then _host.Report("compare folder sizes with the previous look", ex)
                    growth = New SpaceGrowth() With {.Failed = True}
                End Try
                If gen = _scanGen Then
                    _growthLoading = False
                    If Not map.Cancelled AndAlso growth IsNot Nothing AndAlso Not growth.Cancelled Then
                        _growth = growth
                    End If
                    ShowGrowthSummary()
                    FillTree()
                End If
            Else
                _growthLoading = False
                ShowGrowthSummary()
            End If
        Finally
            If gen = _scanGen Then
                _timer.Stop()
                _cancel = Nothing
                _scanButton.Content = T("rescan")
            End If
            cancel.Dispose()
        End Try
    End Sub

    Private Sub ScanOrCancel()
        If _cancel Is Nothing Then
            StartScan()
        Else
            _cancel.Cancel()
        End If
    End Sub

    Private Sub ShowProgress()
        If _progress Is Nothing Then Return
        _summary.Text = String.Format(T("scanning"), _progress.Folders, _progress.Files, SizeText(_progress.Bytes))
    End Sub

    ' ---- views -------------------------------------------------------------------------------------

    Private Sub SetSort(target As SpaceSort)
        If _sortBy = target Then
            _sortDesc = Not _sortDesc
        Else
            _sortBy = target
            _sortDesc = True
        End If
        UpdateSortButtons()
        If _map IsNot Nothing Then FillTree()
    End Sub

    Private Sub UpdateSortButtons()
        Dim arrow = If(_sortDesc, " ▼", " ▲")
        _sortSizeButton.Content = T("col.size") & If(_sortBy = SpaceSort.Size, arrow, "")
        _sortGrowthButton.Content = T("col.growth") & If(_sortBy = SpaceSort.Growth, arrow, "")
    End Sub

    Private Sub Fill()
        ShowSummary()
        ShowGrowthSummary()
        FillTree()
        FillFiles()
        ShowButtons()
    End Sub

    Private Sub FillTree()
        Dim selectedFolder = TryCast(TryCast(_tree.SelectedItem, TreeViewItem)?.Tag, SpaceFolder)
        _tree.Items.Clear()
        If _map Is Nothing Then Return
        AddChildren(_tree.Items, _map.Root)
        If _tree.Items.Count = 0 Then
            _tree.Items.Add(New TreeViewItem() With {.Header = T("noFolders"), .IsEnabled = False})
        ElseIf selectedFolder IsNot Nothing Then
            SelectFolder(_tree.Items, selectedFolder)
        End If
        ShowButtons()
    End Sub

    Private Shared Function SelectFolder(items As ItemCollection, target As SpaceFolder) As Boolean
        For Each obj In items
            Dim item = TryCast(obj, TreeViewItem)
            If item Is Nothing Then Continue For
            If item.Tag Is target Then
                item.IsSelected = True
                Return True
            End If
            If item.IsExpanded AndAlso SelectFolder(item.Items, target) Then Return True
        Next
        Return False
    End Function

    Private Sub ShowGrowthSummary()
        _growthNote.Foreground = SafeRole("TextMuted", "TextPrimary")
        If _growthLoading Then
            _growthNote.Text = T("growthLoading")
            Return
        End If
        If _growth Is Nothing Then
            _growthNote.Text = ""
            Return
        End If
        If _growth.Failed Then
            _growthNote.Text = T("growthUnavailable")
            Return
        End If
        If _growth.FirstLookKept AndAlso _growth.KeptAt.HasValue Then
            _growthNote.Text = String.Format(T("growthFirst"), _growth.KeptAt.Value.LocalDateTime.ToString(GrowthTimeFormat))
            Return
        End If
        If Not _growth.Available Then
            _growthNote.Text = If(Not _host.KeepLook, T("growthNoHistory"), "")
            Return
        End If
        Dim parts As New List(Of String)()
        If _growth.Since.HasValue Then
            parts.Add(String.Format(T("growthSince"), _growth.Since.Value.LocalDateTime.ToString(GrowthTimeFormat)))
        End If
        If String.Equals(_growth.TotalChange, "unreadable", StringComparison.OrdinalIgnoreCase) Then
            parts.Add(String.Format(T("growthWhole"), T("notComparedMark")))
        ElseIf _growth.TotalChangeBytes.HasValue Then
            Dim totalDelta = _growth.TotalChangeBytes.Value
            If totalDelta = 0L AndAlso _growth.GrownCount = 0 AndAlso _growth.ShrunkCount = 0 AndAlso _growth.NotCompared.Count = 0 Then
                parts.Add(T("growthNothing"))
            ElseIf totalDelta <> 0L Then
                parts.Add(String.Format(T("growthWhole"), SignedSizeText(totalDelta)))
            End If
        End If
        If _growth.NotCompared.Count > 0 Then
            parts.Add(String.Format(T("growthNotComparedCount"), _growth.NotCompared.Count))
        End If
        _growthNote.Text = String.Join("  ", parts)
    End Sub

    Private Sub ShowSummary()
        Dim root = _map.Root
        Dim text = String.Format(T("total"), SizeText(root.Bytes), root.Files)
        If root.CloudFiles > 0 Then text &= "  " & String.Format(T("cloudTotal"), SizeText(root.CloudBytes), root.CloudFiles)
        If _map.Skipped > 0 Then text &= "  " & String.Format(T("skipped"), _map.Skipped)
        If _map.Cancelled Then text = T("partial") & "  " & text
        _summary.Text = text
        _summary.Foreground = Role(If(_map.Cancelled, "Warning", "TextPrimary"))
    End Sub

    Private Sub FillFiles()
        _files.Items.Clear()
        For Each file In _map.Largest.Take(FilesShown)
            Dim path = file.FullPath
            Dim row As New StackPanel() With {.Orientation = Orientation.Horizontal}
            row.Children.Add(Cell(SizeText(file.Bytes), 100, TextAlignment.Right))
            If file.CloudOnly Then row.Children.Add(Muted("  " & T("cloudMark")))
            row.Children.Add(New TextBlock() With {.Text = "  " & path})
            Dim item As New ListBoxItem() With {.Content = row, .Tag = file}
            AutomationProperties.SetName(item, path & ", " & SizeText(file.Bytes) & If(file.CloudOnly, ", " & T("cloudMark"), ""))
            _files.Items.Add(item)
        Next
    End Sub

    Private Sub AddChildren(items As ItemCollection, folder As SpaceFolder)
        Dim ordered = SpaceGrowth.SortFolders(folder.Folders, _growth, _sortBy, _sortDesc)
        For Each child In ordered.Take(FoldersShown)
            items.Add(FolderItem(child))
        Next
        If ordered.Count > FoldersShown Then
            items.Add(New TreeViewItem() With {.Header = String.Format(T("more"), ordered.Count - FoldersShown), .IsEnabled = False})
        End If
    End Sub

    Private Function FolderItem(folder As SpaceFolder) As TreeViewItem
        ' The share is of the scanned root, so bars of different levels compare.
        Dim share = If(_map.Root.Bytes > 0, folder.Bytes / CDbl(_map.Root.Bytes), 0.0R)
        Dim growthEntry = If(_growth, Nothing)?.Lookup(folder)
        Dim growthText = GrowthCellText(folder, growthEntry)
        Dim growthBrush = GrowthCellBrush(folder, growthEntry)
        Dim marks As New List(Of String)()
        If folder.Unreadable Then
            marks.Add(T("unreadableMark"))
        ElseIf folder.Incomplete Then
            marks.Add(T("incompleteMark"))
        End If
        If growthEntry IsNot Nothing AndAlso String.Equals(growthEntry.Change, "new", StringComparison.OrdinalIgnoreCase) Then
            marks.Add(T("newMark"))
        End If
        If folder.CloudFiles > 0 Then
            marks.Add(If(folder.CloudFiles = folder.Files, T("cloudMark"), String.Format(T("cloudPart"), SizeText(folder.CloudBytes))))
        End If
        Dim row As New StackPanel() With {.Orientation = Orientation.Horizontal}
        Dim track As New Border() With {.Width = BarWidth, .Height = 10, .Background = Role("Control"),
                                        .VerticalAlignment = VerticalAlignment.Center,
                                        .Child = New Border() With {.Width = BarWidth * Math.Max(0, Math.Min(1, share)),
                                                                    .Background = Role("Accent"),
                                                                    .HorizontalAlignment = HorizontalAlignment.Left}}
        row.Children.Add(track)
        row.Children.Add(Cell(share.ToString("P1"), 60, TextAlignment.Right))
        row.Children.Add(Cell(SizeText(folder.Bytes), 90, TextAlignment.Right))
        Dim growthCell = Cell(growthText, 110, TextAlignment.Right)
        growthCell.Margin = New Thickness(8, 0, 0, 0)
        growthCell.Foreground = growthBrush
        row.Children.Add(growthCell)
        Dim countCell = Cell(String.Format(T("fileCount"), folder.Files), 100, TextAlignment.Right)
        countCell.Margin = New Thickness(8, 0, 0, 0)
        row.Children.Add(countCell)
        row.Children.Add(New TextBlock() With {.Text = "  " & folder.Name})
        If marks.Count > 0 Then row.Children.Add(Muted("  " & String.Join(", ", marks)))
        Dim item As New TreeViewItem() With {.Header = row, .Tag = folder, .Foreground = Role("TextPrimary")}
        Dim spoken = New List(Of String) From {folder.Name, SizeText(folder.Bytes)}
        If growthEntry IsNot Nothing AndAlso growthEntry.IsUnreadable Then
            spoken.Add(T("notComparedMark"))
        ElseIf growthEntry IsNot Nothing AndAlso growthEntry.HasNumber Then
            spoken.Add(growthText)
        End If
        spoken.Add(share.ToString("P1"))
        spoken.AddRange(marks)
        AutomationProperties.SetName(item, String.Join(", ", spoken))
        If folder.Folders.Count > 0 Then
            item.Items.Add(New TreeViewItem())
            AddHandler item.Expanded,
                Sub(sender, e)
                    If e.OriginalSource IsNot item Then Return
                    _expanded.Add(folder)
                    If item.Items.Count = 1 AndAlso DirectCast(item.Items(0), TreeViewItem).Tag Is Nothing Then
                        item.Items.Clear()
                        AddChildren(item.Items, folder)
                    End If
                End Sub
            AddHandler item.Collapsed,
                Sub(sender, e)
                    If e.OriginalSource Is item Then _expanded.Remove(folder)
                End Sub
            item.IsExpanded = _expanded.Contains(folder)
        End If
        Return item
    End Function

    Private Shared Function Cell(text As String, width As Double, align As TextAlignment) As TextBlock
        Return New TextBlock() With {.Text = text, .MinWidth = width, .TextAlignment = align}
    End Function

    Private Function Muted(text As String) As TextBlock
        Return New TextBlock() With {.Text = text, .Foreground = Role("TextMuted")}
    End Function

    Friend Shared Function GrowthCellText(folder As SpaceFolder, entry As SpaceFolderGrowth, lang As String) As String
        If folder IsNot Nothing AndAlso folder.Unreadable Then Return DiskSpaceTexts.T("notComparedMark", lang)
        If entry Is Nothing Then Return "-"
        If entry.IsUnreadable OrElse Not entry.HasNumber Then Return DiskSpaceTexts.T("notComparedMark", lang)
        Dim signed = SignedSizeText(entry.ChangeBytes.Value)
        If entry.AtLeast Then Return String.Format(DiskSpaceTexts.T("atLeast", lang), signed)
        Return signed
    End Function

    Private Function GrowthCellText(folder As SpaceFolder, entry As SpaceFolderGrowth) As String
        Return GrowthCellText(folder, entry, _host.Language)
    End Function

    Private Function GrowthCellBrush(folder As SpaceFolder, entry As SpaceFolderGrowth) As Brush
        If (folder IsNot Nothing AndAlso folder.Unreadable) OrElse entry Is Nothing OrElse Not entry.HasNumber Then
            Return SafeRole("TextMuted", "TextPrimary")
        End If
        Dim delta = entry.ChangeBytes.Value
        If delta > 0L Then Return SafeRole("WarningInk", "TextPrimary")
        If delta < 0L Then Return SafeRole("SuccessInk", "TextPrimary")
        Return SafeRole("TextMuted", "TextPrimary")
    End Function

    Friend Shared Function SignedSizeText(delta As Long) As String
        If delta > 0L Then Return "+" & SizeText(delta)
        If delta < 0L Then
            Dim mag = If(delta = Long.MinValue, Long.MaxValue, -delta)
            Return "-" & SizeText(mag)
        End If
        Return SizeText(0L)
    End Function

    Friend Shared Function SizeText(bytes As Long) As String
        If bytes < 1024 Then Return bytes.ToString() & " B"
        Dim value = CDbl(bytes)
        Dim units = {"KB", "MB", "GB", "TB", "PB"}
        Dim index = -1
        While value >= 1024 AndAlso index < units.Length - 1
            value /= 1024
            index += 1
        End While
        Return value.ToString(If(value < 100, "0.0", "0")) & " " & units(index)
    End Function

    ' ---- actions -----------------------------------------------------------------------------------

    ' The folder or file of the shown tab's selected line; Nothing = none.
    Private Function Selected() As Object
        If _map Is Nothing Then Return Nothing
        If _tabs.SelectedIndex = 1 Then Return TryCast(_files.SelectedItem, ListBoxItem)?.Tag
        Return TryCast(_tree.SelectedItem, TreeViewItem)?.Tag
    End Function

    Private Shared Function PathOf(item As Object) As String
        Dim folder = TryCast(item, SpaceFolder)
        If folder IsNot Nothing Then Return folder.FullPath
        Return TryCast(item, SpaceFile)?.FullPath
    End Function

    Private Sub ShowButtons()
        Dim has = Selected() IsNot Nothing AndAlso Not _busy
        _openButton.IsEnabled = has
        _recycleButton.IsEnabled = has
        _offloadButton.IsEnabled = has
        _excludeButton.IsEnabled = has
    End Sub

    Private Sub OnKey(sender As Object, e As KeyEventArgs)
        If e.Key = Key.Delete AndAlso _recycleButton.IsVisible AndAlso _recycleButton.IsEnabled Then
            e.Handled = True
            RecycleSelected()
        ElseIf e.Key = Key.Enter AndAlso Not TypeOf Keyboard.FocusedElement Is Button AndAlso _openButton.IsEnabled Then
            e.Handled = True
            OpenSelected()
        End If
    End Sub

    Private Sub OpenSelected()
        Dim item = Selected()
        Dim file = TryCast(item, SpaceFile)
        If file IsNot Nothing Then
            _host.OpenPlace(file.Folder.FullPath, file.Name)
        ElseIf TypeOf item Is SpaceFolder Then
            _host.OpenPlace(DirectCast(item, SpaceFolder).FullPath, Nothing)
        End If
    End Sub

    Private Sub OffloadSelected()
        Dim path = PathOf(Selected())
        If path Is Nothing OrElse _host.Offload Is Nothing Then Return
        _note.Text = String.Format(T(If(_host.Offload(path), "offloadStarted", "offloadRefused")), path)
    End Sub

    Private Sub ExcludeSelected()
        Dim item = Selected()
        Dim path = PathOf(item)
        If path Is Nothing Then Return
        TakeOut(item)
        _note.Text = String.Format(T("excluded"), path)
    End Sub

    ' Takes the line out of the view and its size out of every folder above it; only open branches are redrawn.
    Private Sub TakeOut(item As Object)
        If TypeOf item Is SpaceFolder Then
            _map.Remove(DirectCast(item, SpaceFolder))
        Else
            _map.Remove(TryCast(item, SpaceFile))
        End If
        Fill()
    End Sub

    Private Async Sub RecycleSelected()
        Dim item = Selected()
        Dim path = PathOf(item)
        If path Is Nothing OrElse _busy Then Return
        Dim exe = _host.Engine()
        If String.IsNullOrEmpty(exe) Then Return
        If Not ConfirmRecycle(path) Then Return
        _busy = True
        _scanButton.IsEnabled = False
        ShowButtons()
        _note.Text = String.Format(T("recycling"), path)
        Dim map = _map
        Dim done = Await Task.Run(Function() Recycle(exe, path))
        _busy = False
        _scanButton.IsEnabled = True
        If done AndAlso map Is _map Then
            TakeOut(item)
            _note.Text = String.Format(T("recycled"), path)
        Else
            _note.Text = String.Format(T("recycleFailed"), path)
            ShowButtons()
        End If
    End Sub

    Private Function ConfirmRecycle(path As String) As Boolean
        Dim spec As New QuestionDialog("disk-space-recycle", T("recycle"), String.Format(T("recycleAsk"), path)) With {
            .Answers = {
                New DialogAnswer("recycle", T("recycle"), AnswerRole.Affirmative),
                New DialogAnswer("cancel", T("keep"), AnswerRole.Cancel) With {.IsDefault = True}}
        }
        Return KitDialogs.Show(New WindowInteropHelper(Me).Handle, spec).IsAffirmative
    End Function

    ' FileDO's own delete: to the Recycle Bin, refused where the drive keeps none. --yes skips the prompt
    ' only (the window has just asked). True when FileDO said done and the item is gone.
    Friend Shared Function Recycle(exe As String, path As String) As Boolean
        Try
            Dim info As New System.Diagnostics.ProcessStartInfo(exe) With {.UseShellExecute = False, .CreateNoWindow = True,
                .RedirectStandardInput = True, .WorkingDirectory = IO.Path.GetTempPath()}
            For Each a In New String() {"delete", "--yes", "--", path}
                info.ArgumentList.Add(a)
            Next
            Using process = System.Diagnostics.Process.Start(info)
                process.StandardInput.Close()
                process.WaitForExit()
                Return process.ExitCode = 0 AndAlso Not IO.File.Exists(path) AndAlso Not IO.Directory.Exists(path)
            End Using
        Catch
            Return False
        End Try
    End Function

End Class

' The window's words in the five languages of FileDO.
Friend NotInheritable Class DiskSpaceTexts

    Private Shared ReadOnly Languages As String() = {"en", "ru", "uk", "de", "fr"}

    Private Shared ReadOnly Table As New Dictionary(Of String, String()) From {
        {"interactive", {"Open interactive view", "Открыть интерактивный вид", "Відкрити інтерактивний вигляд", "Interaktive Ansicht öffnen", "Ouvrir la vue interactive"}},
        {"title", {"Disk space", "Место на диске", "Місце на диску", "Speicherplatz", "Espace disque"}},
        {"tab.folders", {"Folders", "Папки", "Теки", "Ordner", "Dossiers"}},
        {"tab.files", {"Largest files", "Самые большие файлы", "Найбільші файли", "Größte Dateien", "Plus gros fichiers"}},
        {"open.panel", {"Open in active panel", "Открыть в активной панели", "Відкрити в активній панелі", "Im aktiven Fenster öffnen", "Ouvrir dans le panneau actif"}},
        {"open.explorer", {"Show in Explorer", "Показать в Проводнике", "Показати в Провіднику", "Im Explorer zeigen", "Afficher dans l'Explorateur"}},
        {"recycle", {"Move to Recycle Bin", "Переместить в корзину", "Перемістити в кошик", "In den Papierkorb", "Mettre à la corbeille"}},
        {"offload", {"Offload to other panel", "Выгрузить в другую панель", "Вивантажити в іншу панель", "In das andere Fenster auslagern", "Décharger vers l'autre panneau"}},
        {"exclude", {"Exclude from this view", "Убрать из этого вида", "Прибрати з цього вигляду", "Aus dieser Ansicht ausschließen", "Exclure de cette vue"}},
        {"cancel", {"Cancel scan", "Отменить сканирование", "Скасувати сканування", "Suche abbrechen", "Annuler l'analyse"}},
        {"rescan", {"Scan again", "Сканировать снова", "Сканувати знову", "Erneut einlesen", "Analyser à nouveau"}},
        {"keep", {"Cancel", "Отмена", "Скасувати", "Abbrechen", "Annuler"}},
        {"close", {"Close", "Закрыть", "Закрити", "Schließen", "Fermer"}},
        {"scanning", {"Scanning.. folders: {0:N0}, files: {1:N0}, {2}", "Сканирование.. папок: {0:N0}, файлов: {1:N0}, {2}", "Сканування.. тек: {0:N0}, файлів: {1:N0}, {2}", "Wird eingelesen.. Ordner: {0:N0}, Dateien: {1:N0}, {2}", "Analyse.. dossiers : {0:N0}, fichiers : {1:N0}, {2}"}},
        {"total", {"Total: {0}, files: {1:N0}", "Всего: {0}, файлов: {1:N0}", "Усього: {0}, файлів: {1:N0}", "Gesamt: {0}, Dateien: {1:N0}", "Total : {0}, fichiers : {1:N0}"}},
        {"cloudTotal", {"Cloud-only, not on this disk: {0} in {1:N0} files.", "Только в облаке, не на этом диске: {0}, файлов: {1:N0}.", "Лише в хмарі, не на цьому диску: {0}, файлів: {1:N0}.", "Nur in der Cloud, nicht auf diesem Laufwerk: {0}, Dateien: {1:N0}.", "En ligne seulement, pas sur ce disque : {0}, fichiers : {1:N0}."}},
        {"skipped", {"Folders skipped as unreadable: {0:N0}.", "Пропущено нечитаемых папок: {0:N0}.", "Пропущено нечитаних тек: {0:N0}.", "Übersprungene unlesbare Ordner: {0:N0}.", "Dossiers illisibles ignorés : {0:N0}."}},
        {"partial", {"INCOMPLETE: the scan was cancelled, sizes are too low.", "НЕПОЛНЫЙ РЕЗУЛЬТАТ: сканирование отменено, размеры занижены.", "НЕПОВНИЙ РЕЗУЛЬТАТ: сканування скасовано, розміри занижені.", "UNVOLLSTÄNDIG: Die Suche wurde abgebrochen, die Größen sind zu klein.", "INCOMPLET : analyse annulée, les tailles sont sous-estimées."}},
        {"rootUnreadable", {"This folder could not be read.", "Эту папку не удалось прочитать.", "Цю теку не вдалося прочитати.", "Dieser Ordner konnte nicht gelesen werden.", "Impossible de lire ce dossier."}},
        {"noFolders", {"No subfolders here - see Largest files.", "Здесь нет вложенных папок - смотрите «Самые большие файлы».", "Тут немає вкладених тек - дивіться «Найбільші файли».", "Keine Unterordner - siehe „Größte Dateien““.", "Aucun sous-dossier - voir « Plus gros fichiers »."}},
        {"more", {"{0:N0} more smaller folders", "Ещё меньших папок: {0:N0}", "Ще менших тек: {0:N0}", "Weitere kleinere Ordner: {0:N0}", "Autres dossiers plus petits : {0:N0}"}},
        {"fileCount", {"files: {0:N0}", "файлов: {0:N0}", "файлів: {0:N0}", "Dateien: {0:N0}", "fichiers : {0:N0}"}},
        {"cloudMark", {"cloud-only", "только в облаке", "лише в хмарі", "nur in der Cloud", "en ligne seulement"}},
        {"cloudPart", {"cloud-only: {0}", "в облаке: {0}", "у хмарі: {0}", "in der Cloud: {0}", "en ligne : {0}"}},
        {"unreadableMark", {"unreadable", "не читается", "не читається", "unlesbar", "illisible"}},
        {"incompleteMark", {"incomplete", "неполный", "неповний", "unvollständig", "incomplet"}},
        {"recycleAsk", {"Move to the Recycle Bin?" & vbLf & vbLf & "{0}", "Переместить в корзину?" & vbLf & vbLf & "{0}", "Перемістити в кошик?" & vbLf & vbLf & "{0}", "In den Papierkorb verschieben?" & vbLf & vbLf & "{0}", "Mettre à la corbeille ?" & vbLf & vbLf & "{0}"}},
        {"recycling", {"Moving to the Recycle Bin: {0}", "Перемещается в корзину: {0}", "Переміщується в кошик: {0}", "Wird in den Papierkorb verschoben: {0}", "Mise à la corbeille : {0}"}},
        {"recycled", {"Moved to the Recycle Bin: {0}", "Перемещено в корзину: {0}", "Переміщено в кошик: {0}", "In den Papierkorb verschoben: {0}", "Mis à la corbeille : {0}"}},
        {"recycleFailed", {"Not moved (in use, protected, or the drive has no Recycle Bin): {0}", "Не перемещено (занято, защищено или на диске нет корзины): {0}", "Не переміщено (зайнято, захищено або на диску немає кошика): {0}", "Nicht verschoben (in Benutzung, geschützt oder ohne Papierkorb): {0}", "Non déplacé (utilisé, protégé ou disque sans corbeille) : {0}"}},
        {"excluded", {"Left out of this view (nothing changed on disk): {0}", "Убрано из этого вида (на диске ничего не изменилось): {0}", "Прибрано з цього вигляду (на диску нічого не змінилося): {0}", "Aus der Ansicht genommen (auf dem Laufwerk unverändert): {0}", "Retiré de cette vue (rien n'a changé sur le disque) : {0}"}},
        {"offloadStarted", {"Offload started; its result is on the jobs strip. Scan again to see the change: {0}", "Выгрузка запущена, результат - на полосе заданий. Чтобы увидеть изменение, сканируйте снова: {0}", "Вивантаження запущено, результат - на смузі завдань. Щоб побачити зміну, скануйте знову: {0}", "Auslagern gestartet; das Ergebnis steht in der Auftragsleiste. Zum Aktualisieren erneut einlesen: {0}", "Déchargement lancé ; résultat dans la barre des tâches. Relancez l'analyse pour voir le changement : {0}"}},
        {"offloadRefused", {"Choose another folder in the other panel, then try again: {0}", "Откройте в другой панели другую папку и повторите: {0}", "Відкрийте в іншій панелі іншу теку та повторіть: {0}", "Im anderen Fenster einen anderen Ordner öffnen und erneut versuchen: {0}", "Ouvrez un autre dossier dans l'autre panneau, puis réessayez : {0}"}},
        {"sortBy", {"Sort:", "Сортировка:", "Сортування:", "Sortierung:", "Tri :"}},
        {"col.size", {"Size", "Размер", "Розмір", "Größe", "Taille"}},
        {"col.growth", {"Growth", "Рост", "Зростання", "Wachstum", "Évolution"}},
        {"growthLoading", {"Comparing with last look..", "Сравнение с прошлым замером..", "Порівняння з попереднім заміром..", "Vergleich mit der letzten Messung..", "Comparaison avec la dernière analyse.."}},
        {"growthSince", {"Changed since {0}", "Изменилось с {0}", "Змінилося з {0}", "Geändert seit {0}", "Modifié depuis le {0}"}},
        {"growthWhole", {"Whole folder: {0}", "Вся папка: {0}", "Уся тека: {0}", "Gesamter Ordner: {0}", "Dossier entier : {0}"}},
        {"growthNothing", {"nothing changed", "ничего не изменилось", "нічого не змінилося", "keine Änderung", "aucun changement"}},
        {"growthNotComparedCount", {"Not compared: {0:N0}.", "Не сравнено: {0:N0}.", "Не порівняно: {0:N0}.", "Nicht verglichen: {0:N0}.", "Non comparés : {0:N0}."}},
        {"growthFirst", {"Nothing to compare with yet: this is the first look kept for this folder. The next look will show what changed since {0}.", "Сравнивать пока не с чем: это первый сохранённый замер этой папки. Следующий замер покажет, что изменилось с {0}.", "Порівнювати поки нема з чим: це перший збережений замір цієї теки. Наступний замір покаже, що змінилося з {0}.", "Noch nichts zum Vergleichen: Dies ist die erste gespeicherte Messung dieses Ordners. Die nächste Messung zeigt die Änderungen seit {0}.", "Rien à comparer pour l'instant : c'est la première analyse conservée pour ce dossier. La prochaine montrera ce qui a changé depuis le {0}."}},
        {"growthNoHistory", {"Nothing to compare with yet; history is off, so this look was not kept.", "Сравнивать пока не с чем; история выключена, поэтому этот замер не сохранён.", "Порівнювати поки нема з чим; історія вимкнена, тому цей замір не збережено.", "Noch nichts zum Vergleichen; der Verlauf ist aus, daher wurde diese Messung nicht gespeichert.", "Rien à comparer pour l'instant ; l'historique est désactivé, cette analyse n'a donc pas été conservée."}},
        {"growthUnavailable", {"Growth comparison could not be read.", "Не удалось прочитать сравнение роста.", "Не вдалося прочитати порівняння зростання.", "Der Wachstumsvergleich konnte nicht gelesen werden.", "Impossible de lire la comparaison d'évolution."}},
        {"notComparedMark", {"not compared", "не сравнено", "не порівняно", "nicht verglichen", "non comparé"}},
        {"newMark", {"new", "новая", "нова", "neu", "nouveau"}},
        {"atLeast", {"at least {0}", "не менее {0}", "не менше {0}", "mindestens {0}", "au moins {0}"}}}

    Friend Shared Function T(key As String, lang As String) As String
        Dim row As String() = Nothing
        If Not Table.TryGetValue(key, row) Then Return key
        Dim index = Array.IndexOf(Languages, lang)
        Return row(If(index < 0, 0, index))
    End Function

End Class
