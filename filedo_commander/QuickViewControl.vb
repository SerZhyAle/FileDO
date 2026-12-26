Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Automation
Imports System.Windows.Threading

' Theme-styled, debounced, cancellable quick-view pane (FILEDO-0714, phase P07 of FILEDO-0384).
' Hosted either in the opposite panel slot (Ctrl+Q) or inside QuickViewWindow (Ctrl+Shift+Q).
' Colours come exclusively from the supplied role resolver; no raw exception text is shown.
Public NotInheritable Class QuickViewControl
    Inherits Border
    Implements IDisposable

    Public Const DefaultDebounceMs As Integer = 80

    Private ReadOnly _lang As String
    Private ReadOnly _culture As CultureInfo
    Private ReadOnly _fileDoExeResolver As Func(Of String)
    Private ReadOnly _debounceTimer As DispatcherTimer
    Private ReadOnly _headerBar As DockPanel
    Private ReadOnly _kindBadge As Border
    Private ReadOnly _kindText As TextBlock
    Private ReadOnly _titleText As TextBlock
    Private ReadOnly _closeButton As Button
    Private ReadOnly _noticeBar As Border
    Private ReadOnly _noticeText As TextBlock
    Private ReadOnly _folderBar As DockPanel
    Private ReadOnly _emptyText As TextBlock
    Private ReadOnly _imageScroll As ScrollViewer
    Private ReadOnly _imageView As Image
    Private ReadOnly _textView As TextBox
    Private ReadOnly _factsBorder As Border
    Private ReadOnly _factsGrid As Grid

    Private _role As Func(Of String, Brush)
    Private _pendingPath As String = ""
    Private _loadedPath As String = ""
    Private _loadCts As CancellationTokenSource
    Private _folderCts As CancellationTokenSource
    Private _programCts As CancellationTokenSource
    ' Rows FileDO answered for the shown file (FILEDO-1051); emptied with every new payload.
    Private _programFacts As List(Of QuickViewFact)
    Private _disposed As Boolean
    Private _currentData As QuickViewData
    Private _currentFolderSize As QuickViewFolderSize
    Private _isCountingFolder As Boolean

    Public Property DebounceMs As Integer = DefaultDebounceMs
    Public Property ShowCloseButton As Boolean
        Get
            Return _closeButton.Visibility = Visibility.Visible
        End Get
        Set(value As Boolean)
            _closeButton.Visibility = If(value, Visibility.Visible, Visibility.Collapsed)
        End Set
    End Property

    Public Event CloseRequested As EventHandler

    Public ReadOnly Property CurrentPath As String
        Get
            Return _pendingPath
        End Get
    End Property

    Public ReadOnly Property CurrentData As QuickViewData
        Get
            Return _currentData
        End Get
    End Property

    Public ReadOnly Property CurrentFolderSize As QuickViewFolderSize
        Get
            Return _currentFolderSize
        End Get
    End Property

    Public ReadOnly Property IsCountingFolder As Boolean
        Get
            Return _isCountingFolder
        End Get
    End Property

    Public ReadOnly Property HeaderTitle As String
        Get
            Return _titleText.Text
        End Get
    End Property

    Public ReadOnly Property LastText As String
        Get
            Return _textView.Text
        End Get
    End Property

    Public ReadOnly Property LastNotice As String
        Get
            Return _noticeText.Text
        End Get
    End Property

    Public ReadOnly Property CountFolderButton As Button
    Public ReadOnly Property StopFolderButton As Button
    Public ReadOnly Property FolderResultText As TextBlock

    Public Sub New(role As Func(Of String, Brush), languageCode As String,
                   Optional fileDoExeResolver As Func(Of String) = Nothing,
                   Optional showClose As Boolean = False)
        _role = role
        _lang = If(String.IsNullOrEmpty(languageCode), SharedPrefs.Language(), languageCode)
        _culture = SafeCulture(_lang)
        _fileDoExeResolver = If(fileDoExeResolver, AddressOf CommandLineRun.FindFileDoCli)

        BorderThickness = New Thickness(2)
        AutomationProperties.SetName(Me, CommanderText.T("qv.title", _lang))

        Dim root As New DockPanel() With {.LastChildFill = True}

        ' Header bar.
        _headerBar = New DockPanel() With {.Margin = New Thickness(0)}
        _closeButton = New Button() With {
            .Content = "×",
            .Padding = New Thickness(8, 2, 8, 2),
            .Margin = New Thickness(4, 2, 4, 2),
            .Focusable = False,
            .ToolTip = CommanderText.T("qv.close", _lang),
            .Visibility = If(showClose, Visibility.Visible, Visibility.Collapsed)
        }
        AutomationProperties.SetName(_closeButton, CommanderText.T("qv.close", _lang))
        AddHandler _closeButton.Click, Sub() RaiseEvent CloseRequested(Me, EventArgs.Empty)
        DockPanel.SetDock(_closeButton, Dock.Right)
        _headerBar.Children.Add(_closeButton)

        _kindText = New TextBlock() With {
            .FontSize = 11,
            .VerticalAlignment = VerticalAlignment.Center
        }
        _kindBadge = New Border() With {
            .Child = _kindText,
            .CornerRadius = New CornerRadius(3),
            .Padding = New Thickness(6, 1, 6, 1),
            .Margin = New Thickness(6, 4, 6, 4),
            .BorderThickness = New Thickness(1),
            .VerticalAlignment = VerticalAlignment.Center,
            .Visibility = Visibility.Collapsed
        }
        DockPanel.SetDock(_kindBadge, Dock.Left)
        _headerBar.Children.Add(_kindBadge)

        _titleText = New TextBlock() With {
            .Text = CommanderText.T("qv.title", _lang),
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(4, 4, 6, 4),
            .TextTrimming = TextTrimming.CharacterEllipsis
        }
        _headerBar.Children.Add(_titleText)
        DockPanel.SetDock(_headerBar, Dock.Top)
        root.Children.Add(_headerBar)

        ' Optional notice strip (truncation, picture fallback, unreadable note).
        _noticeText = New TextBlock() With {
            .TextWrapping = TextWrapping.Wrap,
            .Margin = New Thickness(8, 3, 8, 3),
            .FontSize = 11.5
        }
        _noticeBar = New Border() With {
            .Child = _noticeText,
            .BorderThickness = New Thickness(0, 1, 0, 1),
            .Visibility = Visibility.Collapsed
        }
        DockPanel.SetDock(_noticeBar, Dock.Top)
        root.Children.Add(_noticeBar)

        ' Bottom facts panel.
        _factsGrid = New Grid() With {.Margin = New Thickness(8, 4, 8, 6)}
        _factsGrid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        _factsGrid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        Dim factsScroll As New ScrollViewer() With {
            .Content = _factsGrid,
            .VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            .HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
            .MaxHeight = 260
        }
        _factsBorder = New Border() With {
            .Child = factsScroll,
            .BorderThickness = New Thickness(0, 1, 0, 0),
            .Visibility = Visibility.Collapsed
        }
        DockPanel.SetDock(_factsBorder, Dock.Bottom)
        root.Children.Add(_factsBorder)

        ' Folder action bar (on-request FileDO count and size).
        _folderBar = New DockPanel() With {
            .Margin = New Thickness(8, 6, 8, 6),
            .Visibility = Visibility.Collapsed
        }
        CountFolderButton = New Button() With {
            .Content = CommanderText.T("qv.folder.calc", _lang),
            .Padding = New Thickness(10, 3, 10, 3),
            .Margin = New Thickness(0, 0, 6, 0),
            .Focusable = False
        }
        AddHandler CountFolderButton.Click, AddressOf OnCountFolderClick
        StopFolderButton = New Button() With {
            .Content = CommanderText.T("qv.folder.stop", _lang),
            .Padding = New Thickness(10, 3, 10, 3),
            .Margin = New Thickness(0, 0, 6, 0),
            .Focusable = False,
            .Visibility = Visibility.Collapsed
        }
        AddHandler StopFolderButton.Click, Sub() CancelFolderCount()
        FolderResultText = New TextBlock() With {
            .VerticalAlignment = VerticalAlignment.Center,
            .TextWrapping = TextWrapping.Wrap
        }
        DockPanel.SetDock(CountFolderButton, Dock.Left)
        DockPanel.SetDock(StopFolderButton, Dock.Left)
        _folderBar.Children.Add(CountFolderButton)
        _folderBar.Children.Add(StopFolderButton)
        _folderBar.Children.Add(FolderResultText)
        DockPanel.SetDock(_folderBar, Dock.Top)
        root.Children.Add(_folderBar)

        ' Main preview area.
        Dim body As New Grid()
        _emptyText = New TextBlock() With {
            .Text = CommanderText.T("qv.empty", _lang),
            .TextWrapping = TextWrapping.Wrap,
            .HorizontalAlignment = HorizontalAlignment.Center,
            .VerticalAlignment = VerticalAlignment.Center,
            .TextAlignment = TextAlignment.Center,
            .Margin = New Thickness(16)
        }
        _imageView = New Image() With {
            .Stretch = Stretch.Uniform,
            .StretchDirection = StretchDirection.DownOnly,
            .HorizontalAlignment = HorizontalAlignment.Center,
            .VerticalAlignment = VerticalAlignment.Center
        }
        RenderOptions.SetBitmapScalingMode(_imageView, BitmapScalingMode.HighQuality)
        _imageScroll = New ScrollViewer() With {
            .Content = _imageView,
            .HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
            .VerticalScrollBarVisibility = ScrollBarVisibility.Disabled,
            .Visibility = Visibility.Collapsed
        }
        _textView = New TextBox() With {
            .IsReadOnly = True,
            .IsReadOnlyCaretVisible = False,
            .AcceptsReturn = True,
            .BorderThickness = New Thickness(0),
            .FontFamily = New FontFamily("Consolas, Cascadia Mono, Courier New"),
            .FontSize = 12,
            .Padding = New Thickness(8, 6, 8, 6),
            .VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            .HorizontalScrollBarVisibility = ScrollBarVisibility.Auto,
            .TextWrapping = TextWrapping.NoWrap,
            .Visibility = Visibility.Collapsed
        }
        body.Children.Add(_emptyText)
        body.Children.Add(_imageScroll)
        body.Children.Add(_textView)
        root.Children.Add(body)

        Child = root

        _debounceTimer = New DispatcherTimer(DispatcherPriority.Background, Dispatcher) With {
            .Interval = TimeSpan.FromMilliseconds(DefaultDebounceMs)
        }
        AddHandler _debounceTimer.Tick, Sub()
                                            _debounceTimer.Stop()
                                            StartLoad(_pendingPath)
                                        End Sub

        ApplyTheme(role)
    End Sub

    Public Sub ApplyTheme(role As Func(Of String, Brush))
        If role Is Nothing Then Return
        _role = role
        Background = _role("SurfaceWindow")
        BorderBrush = _role("Border")
        _headerBar.Background = _role("SurfaceRaised")
        _titleText.Foreground = _role("TextPrimary")
        _kindBadge.Background = _role("SurfaceSelected")
        _kindBadge.BorderBrush = _role("Accent")
        _kindText.Foreground = _role("TextPrimary")
        _closeButton.Background = _role("Control")
        _closeButton.Foreground = _role("TextPrimary")
        _closeButton.BorderBrush = _role("Border")
        _noticeBar.Background = _role("SurfaceSelected")
        _noticeBar.BorderBrush = _role("Border")
        _noticeText.Foreground = _role("TextPrimary")
        _factsBorder.Background = _role("SurfaceRaised")
        _factsBorder.BorderBrush = _role("Border")
        _emptyText.Foreground = _role("TextMuted")
        _textView.Background = _role("SurfaceSunken")
        _textView.Foreground = _role("TextPrimary")
        CountFolderButton.Background = _role("Control")
        CountFolderButton.Foreground = _role("TextPrimary")
        CountFolderButton.BorderBrush = _role("Border")
        StopFolderButton.Background = _role("Control")
        StopFolderButton.Foreground = _role("TextPrimary")
        StopFolderButton.BorderBrush = _role("Border")
        FolderResultText.Foreground = _role("TextPrimary")
        If _currentData IsNot Nothing Then RenderFacts(_currentData.Facts)
    End Sub

    Public Sub ShowPath(path As String, Optional immediate As Boolean = False, Optional force As Boolean = False)
        If _disposed Then Return
        Dim normalized = If(path, "").Trim()
        If Not force AndAlso String.Equals(normalized, _pendingPath, StringComparison.OrdinalIgnoreCase) AndAlso
           String.Equals(normalized, _loadedPath, StringComparison.OrdinalIgnoreCase) Then
            Return
        End If
        _pendingPath = normalized
        _debounceTimer.Stop()
        CancelLoad()
        CancelFolderCount()
        CancelProgramFacts()
        If immediate OrElse normalized.Length = 0 OrElse DebounceMs <= 0 Then
            StartLoad(normalized)
        Else
            _debounceTimer.Interval = TimeSpan.FromMilliseconds(Math.Max(10, DebounceMs))
            _debounceTimer.Start()
        End If
    End Sub

    Public Sub Clear()
        _debounceTimer.Stop()
        CancelLoad()
        CancelFolderCount()
        CancelProgramFacts()
        _pendingPath = ""
        _loadedPath = ""
        ApplyData(New QuickViewData With {.Kind = QuickViewKind.Empty})
    End Sub

    Public Sub CancelPending()
        _debounceTimer.Stop()
        CancelLoad()
        CancelFolderCount()
        CancelProgramFacts()
    End Sub

    ' Settings > Viewer > "What quick view shows" (auto, text or hex), asked at each file (FILEDO-0384).
    Friend Property PreviewMode As Func(Of String)

    Private Sub StartLoad(path As String)
        If _disposed Then Return
        If String.IsNullOrEmpty(path) Then
            _loadedPath = ""
            ApplyData(New QuickViewData With {.Kind = QuickViewKind.Empty})
            Return
        End If

        Dim cts As New CancellationTokenSource()
        Dim previous = Interlocked.Exchange(_loadCts, cts)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
        Dim token = cts.Token

        Dim shownAs = If(PreviewMode Is Nothing, "", PreviewMode.Invoke())
        Dim loadTask = Task.Run(Function() QuickViewContent.Load(path, _lang, token, mode:=shownAs), token)
        If loadTask.IsCompleted Then
            ' Fast path (never happens for big files, keeps synchronous immediate checks snappy).
            If Not token.IsCancellationRequested AndAlso loadTask.Status = TaskStatus.RanToCompletion AndAlso loadTask.Result IsNot Nothing Then
                _loadedPath = path
                ApplyData(loadTask.Result)
                StartProgramFacts(loadTask.Result)
            End If
            Return
        End If

        _titleText.Text = CommanderText.T("qv.loading", _lang)
        loadTask.ContinueWith(
            Sub(t)
                If token.IsCancellationRequested OrElse _disposed Then Return
                If t.Status <> TaskStatus.RanToCompletion OrElse t.Result Is Nothing Then Return
                Dim data = t.Result
                Dispatcher.BeginInvoke(DispatcherPriority.Background,
                                       Sub()
                                           If token.IsCancellationRequested OrElse _disposed Then Return
                                           If Not String.Equals(_pendingPath, path, StringComparison.OrdinalIgnoreCase) Then Return
                                           _loadedPath = path
                                           ApplyData(data)
                                           StartProgramFacts(data)
                                       End Sub)
            End Sub)
    End Sub

    ' Public so selftests can apply deterministic payloads without waiting for Task.Run.
    Friend Sub ApplyData(data As QuickViewData)
        CancelProgramFacts()
        _programFacts = Nothing
        _currentData = data
        _currentFolderSize = Nothing
        FolderResultText.Text = ""
        StopFolderButton.Visibility = Visibility.Collapsed
        CountFolderButton.IsEnabled = True

        If data Is Nothing OrElse data.Kind = QuickViewKind.Empty Then
            _kindBadge.Visibility = Visibility.Collapsed
            _titleText.Text = CommanderText.T("qv.title", _lang)
            _noticeBar.Visibility = Visibility.Collapsed
            _noticeText.Text = ""
            _folderBar.Visibility = Visibility.Collapsed
            _imageScroll.Visibility = Visibility.Collapsed
            _imageView.Source = Nothing
            _textView.Visibility = Visibility.Collapsed
            _textView.Text = ""
            _emptyText.Text = CommanderText.T("qv.empty", _lang)
            _emptyText.Visibility = Visibility.Visible
            _factsBorder.Visibility = Visibility.Collapsed
            _factsGrid.Children.Clear()
            _factsGrid.RowDefinitions.Clear()
            Return
        End If

        _kindText.Text = CommanderText.T(QuickViewContent.KindLabelKey(data.Kind), _lang)
        _kindBadge.Visibility = Visibility.Visible
        _titleText.Text = If(String.IsNullOrEmpty(data.DisplayName), CommanderText.T("qv.title", _lang), data.DisplayName)

        If String.IsNullOrEmpty(data.Notice) Then
            _noticeText.Text = ""
            _noticeBar.Visibility = Visibility.Collapsed
        Else
            _noticeText.Text = data.Notice
            _noticeBar.Visibility = Visibility.Visible
        End If

        _folderBar.Visibility = If(data.CanCountFolderSize, Visibility.Visible, Visibility.Collapsed)
        _emptyText.Visibility = Visibility.Collapsed
        _imageScroll.Visibility = Visibility.Collapsed
        _textView.Visibility = Visibility.Collapsed
        _imageView.Source = Nothing

        Select Case data.Kind
            Case QuickViewKind.Picture
                _imageView.Source = data.Image
                _imageScroll.Visibility = Visibility.Visible
            Case QuickViewKind.Text, QuickViewKind.Hex, QuickViewKind.Zip
                _textView.Text = If(data.TextContent, "")
                _textView.ScrollToHome()
                _textView.Visibility = Visibility.Visible
            Case QuickViewKind.Folder
                _emptyText.Text = CommanderText.T("qv.folder.calc", _lang)
                _emptyText.Visibility = Visibility.Collapsed
            Case Else
                _emptyText.Text = If(String.IsNullOrEmpty(data.Notice), CommanderText.T(QuickViewContent.KindLabelKey(data.Kind), _lang), data.Notice)
                _emptyText.Visibility = Visibility.Visible
        End Select

        RenderFacts(data.Facts)
    End Sub

    ' The panel is already drawn; FileDO is asked afterwards and only the same payload takes the answer.
    Private Async Sub StartProgramFacts(data As QuickViewData)
        If _disposed OrElse _currentData IsNot data OrElse Not QuickViewProgramFacts.IsAskable(data) Then Return
        Dim cts As New CancellationTokenSource()
        _programCts = cts
        Dim token = cts.Token
        _programFacts = QuickViewProgramFacts.ReadingFacts(_lang)
        RenderFacts(data.Facts)
        Try
            ' A cursor held on an arrow key starts no process for the files it only passes.
            Await Task.Delay(DefaultDebounceMs * 3, token)
            Dim exe = _fileDoExeResolver.Invoke()
            Dim answer = Await QuickViewProgramFacts.LoadAsync(exe, data.SourcePath, _lang, token)
            If answer Is Nothing OrElse token.IsCancellationRequested OrElse _disposed OrElse _currentData IsNot data Then Return
            _programFacts = answer
            RenderFacts(data.Facts)
        Catch ex As OperationCanceledException
        End Try
    End Sub

    Private Sub CancelProgramFacts()
        Dim previous = Interlocked.Exchange(_programCts, Nothing)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
    End Sub

    Private Sub RenderFacts(facts As List(Of QuickViewFact))
        _factsGrid.Children.Clear()
        _factsGrid.RowDefinitions.Clear()
        If facts IsNot Nothing AndAlso _programFacts IsNot Nothing Then facts = facts.Concat(_programFacts).ToList()
        If facts Is Nothing OrElse facts.Count = 0 Then
            _factsBorder.Visibility = Visibility.Collapsed
            Return
        End If
        For i = 0 To facts.Count - 1
            _factsGrid.RowDefinitions.Add(New RowDefinition() With {.Height = GridLength.Auto})
            Dim labelBlock As New TextBlock() With {
                .Text = facts(i).Label & ":",
                .Foreground = _role("TextMuted"),
                .Margin = New Thickness(0, 1, 10, 1),
                .FontSize = 11.5
            }
            Dim valueBlock As New TextBlock() With {
                .Text = facts(i).Value,
                .Foreground = _role("TextPrimary"),
                .TextWrapping = TextWrapping.Wrap,
                .Margin = New Thickness(0, 1, 0, 1),
                .FontSize = 11.5
            }
            Grid.SetRow(labelBlock, i)
            Grid.SetColumn(labelBlock, 0)
            Grid.SetRow(valueBlock, i)
            Grid.SetColumn(valueBlock, 1)
            _factsGrid.Children.Add(labelBlock)
            _factsGrid.Children.Add(valueBlock)
        Next
        _factsBorder.Visibility = Visibility.Visible
    End Sub

    Private Async Sub OnCountFolderClick(sender As Object, e As RoutedEventArgs)
        Await TriggerFolderSizeCountAsync()
    End Sub

    ' Starts an asynchronous FileDO `sizes` calculation for the currently displayed folder.
    Public Async Function TriggerFolderSizeCountAsync() As Task(Of QuickViewFolderSize)
        Dim data = _currentData
        If data Is Nothing OrElse Not data.CanCountFolderSize OrElse String.IsNullOrEmpty(data.SourcePath) Then
            Return Nothing
        End If
        Dim folder = data.SourcePath
        Dim cts As New CancellationTokenSource()
        Dim previous = Interlocked.Exchange(_folderCts, cts)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
        Dim token = cts.Token
        _isCountingFolder = True
        CountFolderButton.IsEnabled = False
        StopFolderButton.Visibility = Visibility.Visible
        FolderResultText.Text = CommanderText.T("qv.folder.counting", _lang)

        Dim exe = If(_fileDoExeResolver IsNot Nothing, _fileDoExeResolver.Invoke(), CommandLineRun.FindFileDoCli())
        Dim res = Await QuickViewContent.CountFolderSizeAsync(exe, folder, token)
        If token.IsCancellationRequested OrElse _disposed Then
            Return res
        End If
        If _currentData IsNot data Then
            Return res
        End If
        ApplyFolderSizeResult(res)
        Return res
    End Function

    Friend Sub ApplyFolderSizeResult(res As QuickViewFolderSize)
        _isCountingFolder = False
        _currentFolderSize = res
        CountFolderButton.IsEnabled = True
        StopFolderButton.Visibility = Visibility.Collapsed
        If res Is Nothing Then
            FolderResultText.Text = CommanderText.T("qv.folder.failed", _lang)
            Return
        End If
        If res.Succeeded Then
            Dim line = String.Format(_culture, CommanderText.T("qv.folder.result", _lang),
                                     res.TotalFiles.ToString("N0", _culture),
                                     res.TotalFolders.ToString("N0", _culture),
                                     QuickViewContent.FormatBytesExact(res.TotalBytes, _culture))
            If res.Incomplete Then
                line &= " - " & String.Format(_culture, CommanderText.T("qv.folder.incomplete", _lang), res.UnreadableCount.ToString("N0", _culture))
            End If
            FolderResultText.Text = line
        Else
            Select Case res.ErrorKind
                Case "no-filedo"
                    FolderResultText.Text = CommanderText.T("qv.folder.noFileDo", _lang)
                Case "stopped"
                    FolderResultText.Text = CommanderText.T("qv.folder.stopped", _lang)
                Case Else
                    FolderResultText.Text = CommanderText.T("qv.folder.failed", _lang)
            End Select
        End If
    End Sub

    Public Sub CancelFolderCount()
        Dim previous = Interlocked.Exchange(_folderCts, Nothing)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
        If _isCountingFolder Then
            _isCountingFolder = False
            CountFolderButton.IsEnabled = True
            StopFolderButton.Visibility = Visibility.Collapsed
            FolderResultText.Text = CommanderText.T("qv.folder.stopped", _lang)
        End If
    End Sub

    Private Sub CancelLoad()
        Dim previous = Interlocked.Exchange(_loadCts, Nothing)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        If _disposed Then Return
        _disposed = True
        _debounceTimer.Stop()
        CancelLoad()
        CancelFolderCount()
        CancelProgramFacts()
    End Sub

    Private Shared Function SafeCulture(code As String) As CultureInfo
        Try
            Return CultureInfo.GetCultureInfo(code)
        Catch
            Return CultureInfo.InvariantCulture
        End Try
    End Function

End Class
