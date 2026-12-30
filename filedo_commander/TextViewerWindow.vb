Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Automation
Imports System.Windows.Interop

' Read-only gigabyte-capable text, log and hex viewer window (FILEDO-0710, phase P05 of FILEDO-0384).
' Uses TextViewerBuffer for bounded windowed random-access reads with FileShare.ReadWrite Or FileShare.Delete.
' Styled exclusively with theme role brushes (falls back safely to SystemColors when no role resolver is supplied).
' Reusable by P06 (F3 routing) and P07 (Ctrl+Q quick view).
Public NotInheritable Class TextViewerWindow
    Inherits Window

    Private Shared ReadOnly HexWidths As Integer() = {8, 16, 24, 32}
    Private Shared ReadOnly AllEncodings As ViewerEncoding() = {
        ViewerEncoding.Auto, ViewerEncoding.Utf8, ViewerEncoding.Utf16Le,
        ViewerEncoding.Utf16Be, ViewerEncoding.Windows1251, ViewerEncoding.Windows1252, ViewerEncoding.Ascii
    }

    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _fileGroupLabel As TextBlock
    Private ReadOnly _prevFileBtn As Button
    Private ReadOnly _nextFileBtn As Button
    Private ReadOnly _pageGroupLabel As TextBlock
    Private ReadOnly _prevChunkBtn As Button
    Private ReadOnly _nextChunkBtn As Button
    Private ReadOnly _modeCombo As ComboBox
    Private ReadOnly _encodingCombo As ComboBox
    Private ReadOnly _wrapBtn As Button
    Private ReadOnly _hexWidthGroup As Border
    Private ReadOnly _hexWidthCombo As ComboBox
    Private ReadOnly _caseCheck As CheckBox
    Private ReadOnly _matchGroupLabel As TextBlock
    Private ReadOnly _findPrevBtn As Button
    Private ReadOnly _findNextBtn As Button

    Private _buffer As TextViewerBuffer
    Private _siblings As List(Of String) = New List(Of String)()
    Private _siblingIndex As Integer = -1
    Private _searchCts As CancellationTokenSource
    Private _searchGeneration As Long
    Private _activeSearchTask As Task = Task.CompletedTask
    Private _lastSearchWorkerThreadId As Integer
    Private _isClosed As Boolean
    Private _lastMatch As ViewerMatch
    Private _lastSearchQuery As String = ""
    Private _lastSearchCase As Boolean
    Private _lastSearchNote As String = ""
    Private _updatingControls As Boolean
    Private _wrapped As Boolean
    Private _options As ViewerOptions
    ' Bytes above a match, and in the whole page, of wrapped text of wide characters. Marking the match makes WPF lay
    ' out the whole page at about 0.1 ms a character: a usual page kept the window from answering for 14 s (FILEDO-0384).
    Friend Const WideTextAboveMatch As Integer = 3000
    Friend Const WideTextPage As Integer = 12000

    Public ReadOnly Property ContentView As TextBox
    Public ReadOnly Property SearchBox As TextBox
    Public ReadOnly Property StatusText As TextBlock

    Friend ReadOnly Property FileGroupLabel As TextBlock
        Get
            Return _fileGroupLabel
        End Get
    End Property

    Friend ReadOnly Property PageGroupLabel As TextBlock
        Get
            Return _pageGroupLabel
        End Get
    End Property

    Friend ReadOnly Property MatchGroupLabel As TextBlock
        Get
            Return _matchGroupLabel
        End Get
    End Property

    Friend ReadOnly Property PrevFileButton As Button
        Get
            Return _prevFileBtn
        End Get
    End Property

    Friend ReadOnly Property NextFileButton As Button
        Get
            Return _nextFileBtn
        End Get
    End Property

    Friend ReadOnly Property PrevPageButton As Button
        Get
            Return _prevChunkBtn
        End Get
    End Property

    Friend ReadOnly Property NextPageButton As Button
        Get
            Return _nextChunkBtn
        End Get
    End Property

    Friend ReadOnly Property FindPrevButton As Button
        Get
            Return _findPrevBtn
        End Get
    End Property

    Friend ReadOnly Property FindNextButton As Button
        Get
            Return _findNextBtn
        End Get
    End Property

    Friend ReadOnly Property ModeCombo As ComboBox
        Get
            Return _modeCombo
        End Get
    End Property

    Friend ReadOnly Property HexWidthGroup As Border
        Get
            Return _hexWidthGroup
        End Get
    End Property

    Friend ReadOnly Property HexWidthCombo As ComboBox
        Get
            Return _hexWidthCombo
        End Get
    End Property

    Public ReadOnly Property Buffer As TextViewerBuffer
        Get
            Return _buffer
        End Get
    End Property

    Public Property CurrentPage As ViewerWindowPage

    Public ReadOnly Property CurrentFilePath As String
        Get
            Return _buffer?.FilePath
        End Get
    End Property

    Public ReadOnly Property LastMatch As ViewerMatch
        Get
            Return _lastMatch
        End Get
    End Property

    Public ReadOnly Property IsWrapped As Boolean
        Get
            Return _wrapped
        End Get
    End Property

    Public ReadOnly Property CurrentMode As ViewerMode
        Get
            Return If(_buffer Is Nothing, ViewerMode.Text, _buffer.Mode)
        End Get
    End Property

    Public ReadOnly Property CurrentEncoding As ViewerEncoding
        Get
            Return If(_buffer Is Nothing, ViewerEncoding.Auto, _buffer.SelectedEncoding)
        End Get
    End Property

    Friend ReadOnly Property ActiveSearchTask As Task
        Get
            Return _activeSearchTask
        End Get
    End Property

    Friend ReadOnly Property LastSearchWorkerThreadId As Integer
        Get
            Return Volatile.Read(_lastSearchWorkerThreadId)
        End Get
    End Property

    Friend Property BeforeBackgroundSearchForTest As Action(Of CancellationToken)

    Public Shared Function OpenFile(owner As Window, filePath As String,
                                    Optional lang As String = Nothing,
                                    Optional role As Func(Of String, Brush) = Nothing,
                                    Optional initialMode As ViewerMode = ViewerMode.Text) As TextViewerWindow
        Dim effectiveLang = If(String.IsNullOrEmpty(lang), SharedPrefs.Language(), lang)
        ' A dialog of Commander (the logs list) takes the viewer's options from Commander too.
        Dim commander = If(TryCast(owner, CommanderWindow), TryCast(owner?.Owner, CommanderWindow))
        Dim effectiveRole As Func(Of String, Brush) = role
        If effectiveRole Is Nothing AndAlso commander IsNot Nothing Then effectiveRole = AddressOf commander.Role
        Dim win As New TextViewerWindow(effectiveLang, effectiveRole)
        If owner IsNot Nothing Then
            win.Owner = owner
            win.FontFamily = owner.FontFamily
        End If
        If commander IsNot Nothing Then win.UseOptions(ViewerOptions.Read(commander.Store.SharedPart))
        win.LoadFile(filePath, initialMode)
        win.Show()
        Return win
    End Function

    Public Shared Function OpenText(owner As Window, displayTitle As String, text As String, sourceName As String,
                                    Optional lang As String = Nothing,
                                    Optional role As Func(Of String, Brush) = Nothing) As TextViewerWindow
        Dim effectiveLang = If(String.IsNullOrEmpty(lang), SharedPrefs.Language(), lang)
        Dim commander = If(TryCast(owner, CommanderWindow), TryCast(owner?.Owner, CommanderWindow))
        Dim effectiveRole As Func(Of String, Brush) = role
        If effectiveRole Is Nothing AndAlso commander IsNot Nothing Then effectiveRole = AddressOf commander.Role
        Dim win As New TextViewerWindow(effectiveLang, effectiveRole)
        If owner IsNot Nothing Then
            win.Owner = owner
            win.FontFamily = owner.FontFamily
        End If
        win.LoadText(displayTitle, text, sourceName)
        win.Show()
        Return win
    End Function

    Public Sub New(Optional lang As String = Nothing, Optional role As Func(Of String, Brush) = Nothing)
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        AddHandler Closed, Sub()
                               _isClosed = True
                               CancelPendingSearch()
                               DisposeBuffer()
                           End Sub

        _lang = If(String.IsNullOrEmpty(lang), SharedPrefs.Language(), lang)
        _role = If(role, AddressOf DefaultSystemRole)

        Title = String.Format(CommanderText.T("viewer.title", _lang), "")
        Width = Math.Max(640, SystemParameters.WorkArea.Width * 0.72)
        Height = Math.Max(420, SystemParameters.WorkArea.Height * 0.72)
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        Background = _role("SurfaceWindow")
        Foreground = _role("TextPrimary")

        Dim root As New DockPanel() With {.LastChildFill = True}

        ' Top toolbar.
        Dim toolbar As New WrapPanel() With {
            .Background = _role("SurfaceRaised"),
            .Margin = New Thickness(4, 4, 4, 4)
        }
        Dim fileGroupText = CommanderText.T("viewer.group.file", _lang)
        _fileGroupLabel = MakeGroupLabel(fileGroupText)
        _prevFileBtn = MakeButton(CommanderText.T("viewer.prevFile", _lang), Sub() StepFile(-1))
        _nextFileBtn = MakeButton(CommanderText.T("viewer.nextFile", _lang), Sub() StepFile(1))
        AutomationProperties.SetName(_prevFileBtn, FormatGroupLabel(fileGroupText) & " " & CommanderText.T("viewer.prevFile", _lang))
        AutomationProperties.SetName(_nextFileBtn, FormatGroupLabel(fileGroupText) & " " & CommanderText.T("viewer.nextFile", _lang))
        toolbar.Children.Add(MakeToolbarGroup(_fileGroupLabel, _prevFileBtn, _nextFileBtn))

        Dim pageGroupText = CommanderText.T("viewer.group.page", _lang)
        _pageGroupLabel = MakeGroupLabel(pageGroupText)
        _prevChunkBtn = MakeButton(CommanderText.T("viewer.prevChunk", _lang), Sub() NavigateChunk(-1))
        _nextChunkBtn = MakeButton(CommanderText.T("viewer.nextChunk", _lang), Sub() NavigateChunk(1))
        AutomationProperties.SetName(_prevChunkBtn, FormatGroupLabel(pageGroupText) & " " & CommanderText.T("viewer.prevChunk", _lang))
        AutomationProperties.SetName(_nextChunkBtn, FormatGroupLabel(pageGroupText) & " " & CommanderText.T("viewer.nextChunk", _lang))
        toolbar.Children.Add(MakeToolbarGroup(_pageGroupLabel, _prevChunkBtn, _nextChunkBtn))

        _modeCombo = MakeCombo(CommanderText.T("viewer.mode.label", _lang))
        For m = 1 To 7
            Dim mode = CType(m, ViewerMode)
            _modeCombo.Items.Add(New ComboBoxItem() With {.Tag = mode, .Content = CommanderText.T("viewer.mode." & m.ToString(CultureInfo.InvariantCulture), _lang)})
        Next
        _modeCombo.SelectedIndex = 0
        AddHandler _modeCombo.SelectionChanged, Sub()
                                                    If _updatingControls Then Return
                                                    Dim item = TryCast(_modeCombo.SelectedItem, ComboBoxItem)
                                                    If item IsNot Nothing AndAlso TypeOf item.Tag Is ViewerMode Then
                                                        SwitchMode(DirectCast(item.Tag, ViewerMode))
                                                    End If
                                                End Sub
        toolbar.Children.Add(_modeCombo)

        _encodingCombo = MakeCombo(CommanderText.T("viewer.encoding.label", _lang))
        For Each enc In AllEncodings
            Dim label = If(enc = ViewerEncoding.Auto,
                           String.Format(CommanderText.T("viewer.encoding.auto", _lang), "UTF-8"),
                           TextViewerBuffer.EncodingDisplayName(enc))
            _encodingCombo.Items.Add(New ComboBoxItem() With {.Tag = enc, .Content = label})
        Next
        _encodingCombo.SelectedIndex = 0
        AddHandler _encodingCombo.SelectionChanged, Sub()
                                                        If _updatingControls Then Return
                                                        Dim item = TryCast(_encodingCombo.SelectedItem, ComboBoxItem)
                                                        If item IsNot Nothing AndAlso TypeOf item.Tag Is ViewerEncoding Then
                                                            SetEncoding(DirectCast(item.Tag, ViewerEncoding))
                                                        End If
                                                    End Sub
        toolbar.Children.Add(_encodingCombo)

        _wrapBtn = MakeButton(CommanderText.T("viewer.wrap", _lang), Sub() ToggleWrap())
        toolbar.Children.Add(_wrapBtn)

        Dim hexWidthLabel = MakeGroupLabel(CommanderText.T("viewer.hexWidth", _lang))
        _hexWidthCombo = MakeCombo(CommanderText.T("viewer.hexWidth", _lang))
        For Each w In HexWidths
            _hexWidthCombo.Items.Add(New ComboBoxItem() With {.Tag = w, .Content = w.ToString(CultureInfo.InvariantCulture) & " B"})
        Next
        _hexWidthCombo.SelectedIndex = 1
        AddHandler _hexWidthCombo.SelectionChanged, Sub()
                                                        If _updatingControls OrElse _buffer Is Nothing Then Return
                                                        Dim item = TryCast(_hexWidthCombo.SelectedItem, ComboBoxItem)
                                                        If item IsNot Nothing AndAlso TypeOf item.Tag Is Integer Then
                                                            _buffer.HexBytesPerLine = DirectCast(item.Tag, Integer)
                                                            RefreshLastSearchNote()
                                                            RenderCurrentWindow()
                                                        End If
                                                    End Sub
        _hexWidthGroup = MakeToolbarGroup(hexWidthLabel, _hexWidthCombo)
        toolbar.Children.Add(_hexWidthGroup)

        Dim searchLabel = MakeGroupLabel(CommanderText.T("viewer.search.label", _lang))

        SearchBox = New TextBox() With {
            .MinWidth = 150,
            .MaxWidth = 260,
            .Margin = New Thickness(0, 2, 4, 2),
            .Padding = New Thickness(4, 1, 4, 1),
            .VerticalAlignment = VerticalAlignment.Center,
            .Background = _role("SurfaceSunken"),
            .Foreground = _role("TextPrimary"),
            .BorderBrush = _role("Border"),
            .CaretBrush = _role("TextPrimary")
        }
        AutomationProperties.SetName(SearchBox, CommanderText.T("viewer.search.label", _lang))

        _caseCheck = New CheckBox() With {
            .Content = CommanderText.T("viewer.search.case", _lang),
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(2, 0, 6, 0),
            .Foreground = _role("TextPrimary")
        }

        Dim matchGroupText = CommanderText.T("viewer.group.match", _lang)
        _matchGroupLabel = MakeGroupLabel(matchGroupText, leftMargin:=6)
        _findPrevBtn = MakeButton(CommanderText.T("viewer.search.prev", _lang), Sub() StartFindPreviousAsync())
        _findNextBtn = MakeButton(CommanderText.T("viewer.search.next", _lang), Sub() StartFindNextAsync())
        AutomationProperties.SetName(_findPrevBtn, FormatGroupLabel(matchGroupText) & " " & CommanderText.T("viewer.search.prev", _lang))
        AutomationProperties.SetName(_findNextBtn, FormatGroupLabel(matchGroupText) & " " & CommanderText.T("viewer.search.next", _lang))
        toolbar.Children.Add(MakeToolbarGroup(searchLabel, SearchBox, _caseCheck, _matchGroupLabel, _findPrevBtn, _findNextBtn))

        Dim copyBtn = MakeButton(CommanderText.T("viewer.copy", _lang), Sub() ContentView.Copy())
        toolbar.Children.Add(copyBtn)
        Dim helpBtn = CommanderHelp.DialogHelp(Me, CommanderHelpContent.Viewer, _lang, _role)
        helpBtn.Margin = New Thickness(4, 2, 2, 2)
        toolbar.Children.Add(helpBtn)

        Dim topBorder As New Border() With {
            .Background = _role("SurfaceRaised"),
            .BorderBrush = _role("Border"),
            .BorderThickness = New Thickness(0, 0, 0, 1),
            .Child = toolbar
        }
        DockPanel.SetDock(topBorder, Dock.Top)
        root.Children.Add(topBorder)

        ' Bottom status bar.
        StatusText = New TextBlock() With {
            .Margin = New Thickness(8, 3, 8, 3),
            .Foreground = _role("TextMuted"),
            .TextTrimming = TextTrimming.CharacterEllipsis
        }
        AutomationProperties.SetLiveSetting(StatusText, AutomationLiveSetting.Polite)
        Dim bottomBorder As New Border() With {
            .Background = _role("SurfaceSunken"),
            .BorderBrush = _role("Border"),
            .BorderThickness = New Thickness(0, 1, 0, 0),
            .Child = StatusText
        }
        DockPanel.SetDock(bottomBorder, Dock.Bottom)
        root.Children.Add(bottomBorder)

        ' Main read-only content view.
        Dim mono = SchemeFonts.Pick(SystemFonts.MessageFontFamily, Nothing, Nothing, "Consolas")
        Dim selectionBrush = _role("Accent")
        Dim selectionTextBrush = _role("AccentInk")
        ContentView = New TextBox() With {
            .IsReadOnly = True,
            .IsReadOnlyCaretVisible = True,
            .AcceptsReturn = True,
            .FontFamily = mono,
            .FontSize = 13,
            .Padding = New Thickness(6),
            .BorderThickness = New Thickness(0),
            .Background = _role("SurfaceWindow"),
            .Foreground = _role("TextPrimary"),
            .CaretBrush = _role("TextPrimary"),
            .SelectionBrush = selectionBrush,
            .SelectionTextBrush = selectionTextBrush,
            .SelectionOpacity = 0.4,
            .IsInactiveSelectionHighlightEnabled = True,
            .HorizontalScrollBarVisibility = ScrollBarVisibility.Auto,
            .VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            .TextWrapping = TextWrapping.NoWrap
        }
        ' Keep WPF's inactive-selection resource keys aligned with theme roles when focus stays in SearchBox.
        DataObject.AddCopyingHandler(ContentView, AddressOf OnCopying)
        ContentView.Resources(SystemColors.InactiveSelectionHighlightBrushKey) = selectionBrush
        ContentView.Resources(SystemColors.InactiveSelectionHighlightTextBrushKey) = selectionTextBrush
        AutomationProperties.SetName(ContentView, Title)
        root.Children.Add(ContentView)
        Content = root

        AddHandler PreviewKeyDown, AddressOf OnViewerPreviewKeyDown
        AddHandler Loaded, Sub() ContentView.Focus()
        SyncToolbar()
    End Sub

    ' The choices of Settings > Viewer, taken when the window opens; its toolbar changes them for this window only.
    Friend Sub UseOptions(options As ViewerOptions)
        _options = options
        _caseCheck.IsChecked = options.CaseSensitive
        SetWrapped(options.Wrap)
    End Sub

    Public Function LoadFile(filePath As String, Optional initialMode As ViewerMode? = Nothing) As Boolean
        CancelPendingSearch()
        Try
            Dim newBuffer As New TextViewerBuffer(filePath)
            If _options IsNot Nothing Then
                newBuffer.FallbackEncoding = _options.FallbackEncoding
                newBuffer.WholeWord = _options.WholeWord
                newBuffer.HexBytesPerLine = _options.HexBytesPerLine
                newBuffer.WrapWidth = If(_wrapped, _options.WrapWidth, 0)
            End If
            If initialMode.HasValue Then
                newBuffer.Mode = initialMode.Value
            ElseIf _buffer IsNot Nothing Then
                newBuffer.Mode = _buffer.Mode
                newBuffer.HexBytesPerLine = _buffer.HexBytesPerLine
                newBuffer.WrapWidth = _buffer.WrapWidth
            End If
            DisposeBuffer()
            _buffer = newBuffer
            CacheSiblings(_buffer.FilePath)
            _lastMatch = Nothing
            _lastSearchQuery = ""
            _lastSearchCase = False
            _lastSearchNote = ""
            Title = String.Format(CommanderText.T("viewer.title", _lang), Path.GetFileName(_buffer.FilePath))
            AutomationProperties.SetName(ContentView, Title)
            RenderCurrentWindow()
            SyncToolbar()
            Return True
        Catch ex As Exception
            Title = String.Format(CommanderText.T("viewer.title", _lang), Path.GetFileName(If(filePath, "")))
            ContentView.Text = String.Format(CommanderText.T("viewer.openError", _lang), ex.Message)
            StatusText.Text = ContentView.Text
            SyncToolbar()
            Return False
        End Try
    End Function

    Public Sub LoadText(displayTitle As String, text As String, Optional sourceName As String = Nothing)
        DisposeBuffer()
        _lastMatch = Nothing
        _lastSearchQuery = ""
        _lastSearchCase = False
        _lastSearchNote = ""
        Dim shownTitle = If(displayTitle, "")
        Title = String.Format(CommanderText.T("viewer.title", _lang), shownTitle)
        AutomationProperties.SetName(ContentView, Title)
        ContentView.Text = If(text, "")
        StatusText.Text = If(String.IsNullOrWhiteSpace(sourceName), shownTitle, shownTitle & " | " & sourceName)
        SyncToolbar()
    End Sub

    Public Function SwitchMode(mode As ViewerMode) As Boolean
        If _buffer Is Nothing Then Return False
        CancelPendingSearch()
        _buffer.Mode = mode
        RefreshLastSearchNote()
        RenderCurrentWindow()
        SyncToolbar()
        Return True
    End Function

    Public Function SetEncoding(enc As ViewerEncoding) As Boolean
        If _buffer Is Nothing Then Return False
        CancelPendingSearch()
        _buffer.SelectedEncoding = enc
        RenderCurrentWindow()
        SyncToolbar()
        Return True
    End Function

    Public Function CycleEncoding() As ViewerEncoding
        If _buffer Is Nothing Then Return ViewerEncoding.Auto
        Dim idx = Array.IndexOf(AllEncodings, _buffer.SelectedEncoding)
        Dim nextEnc = AllEncodings((idx + 1) Mod AllEncodings.Length)
        SetEncoding(nextEnc)
        Return nextEnc
    End Function

    Public Function ToggleWrap() As Boolean
        SetWrapped(Not _wrapped)
        If _options IsNot Nothing AndAlso _options.WrapWidth > 0 Then SetWrapWidth(If(_wrapped, _options.WrapWidth, 0))
        SyncToolbar()
        UpdateStatus()
        Return _wrapped
    End Function

    Private Sub SetWrapped(wrapped As Boolean)
        _wrapped = wrapped
        ContentView.TextWrapping = If(wrapped, TextWrapping.Wrap, TextWrapping.NoWrap)
        ContentView.HorizontalScrollBarVisibility = If(wrapped, ScrollBarVisibility.Disabled, ScrollBarVisibility.Auto)
    End Sub

    Public Sub SetWrapWidth(width As Integer)
        If _buffer Is Nothing Then Return
        _buffer.WrapWidth = Math.Max(0, width)
        RenderCurrentWindow()
    End Sub

    Public Sub SetHexWidth(bytesPerLine As Integer)
        If _buffer Is Nothing Then Return
        _buffer.HexBytesPerLine = TextViewerBuffer.ClampHexWidth(bytesPerLine)
        RefreshLastSearchNote()
        RenderCurrentWindow()
        SyncToolbar()
    End Sub

    Public Function NavigateChunk(direction As Integer) As Boolean
        If _buffer Is Nothing OrElse direction = 0 Then Return False
        Dim target = If(direction > 0, _buffer.NextPageOffset(), _buffer.PreviousPageOffset())
        If target = _buffer.CurrentOffset Then Return False
        _buffer.CurrentOffset = target
        RenderCurrentWindow()
        SyncToolbar()
        Return True
    End Function

    Public Function StepFile(direction As Integer) As Boolean
        If _buffer Is Nothing OrElse direction = 0 OrElse _siblingIndex < 0 OrElse _siblings.Count <= 1 Then Return False
        Dim nextIdx = _siblingIndex + Math.Sign(direction)
        If nextIdx < 0 OrElse nextIdx >= _siblings.Count Then Return False
        Return LoadFile(_siblings(nextIdx))
    End Function

    Public Function FindNextMatch(Optional query As String = Nothing) As ViewerMatch
        CancelPendingSearch()
        If _buffer Is Nothing Then Return Nothing
        Dim needle = If(query Is Nothing, SearchBox.Text, query)
        If String.IsNullOrEmpty(needle) Then
            _lastSearchNote = CommanderText.T("viewer.search.empty", _lang)
            UpdateStatus()
            Return Nothing
        End If
        Dim startFrom = If(_lastMatch IsNot Nothing, _lastMatch.ByteOffset + Math.Max(1, _lastMatch.ByteLength), _buffer.CurrentOffset)
        Dim caseSens = _caseCheck.IsChecked.GetValueOrDefault(False)
        Dim match = _buffer.FindNext(needle, startFrom, caseSens)
        If match Is Nothing AndAlso startFrom > 0 Then
            ' Wrap around once from the start of the file.
            match = _buffer.FindNext(needle, 0, caseSens)
        End If
        ApplyMatch(match, needle, caseSens)
        Return match
    End Function

    Public Function FindPreviousMatch(Optional query As String = Nothing) As ViewerMatch
        CancelPendingSearch()
        If _buffer Is Nothing Then Return Nothing
        Dim needle = If(query Is Nothing, SearchBox.Text, query)
        If String.IsNullOrEmpty(needle) Then
            _lastSearchNote = CommanderText.T("viewer.search.empty", _lang)
            UpdateStatus()
            Return Nothing
        End If
        Dim before = If(_lastMatch IsNot Nothing, _lastMatch.ByteOffset, _buffer.CurrentOffset)
        Dim caseSens = _caseCheck.IsChecked.GetValueOrDefault(False)
        Dim match = _buffer.FindPrevious(needle, before, caseSens)
        If match Is Nothing AndAlso before < _buffer.FileLength Then
            ' Wrap around once from the end of the file.
            match = _buffer.FindPrevious(needle, _buffer.FileLength, caseSens)
        End If
        ApplyMatch(match, needle, caseSens)
        Return match
    End Function

    Private Sub StartFindNextAsync()
        StartInteractiveSearch(True)
    End Sub

    Private Sub StartFindPreviousAsync()
        StartInteractiveSearch(False)
    End Sub

    Private Sub StartInteractiveSearch(forward As Boolean, Optional query As String = Nothing)
        CancelPendingSearch()
        If _buffer Is Nothing OrElse _isClosed Then
            _activeSearchTask = Task.CompletedTask
            Return
        End If
        Dim needle = If(query Is Nothing, SearchBox.Text, query)
        If String.IsNullOrEmpty(needle) Then
            _lastSearchNote = CommanderText.T("viewer.search.empty", _lang)
            UpdateStatus()
            _activeSearchTask = Task.CompletedTask
            Return
        End If

        Dim buf = _buffer
        Dim gen = _searchGeneration
        Dim caseSens = _caseCheck.IsChecked.GetValueOrDefault(False)
        Dim startFrom = If(_lastMatch IsNot Nothing, _lastMatch.ByteOffset + Math.Max(1, _lastMatch.ByteLength), buf.CurrentOffset)
        Dim before = If(_lastMatch IsNot Nothing, _lastMatch.ByteOffset, buf.CurrentOffset)
        Dim hook = BeforeBackgroundSearchForTest

        Dim cts As New CancellationTokenSource()
        Interlocked.Exchange(_searchCts, cts)
        Dim token = cts.Token

        Dim tcs As New TaskCompletionSource(Of ViewerMatch)(TaskCreationOptions.RunContinuationsAsynchronously)
        _activeSearchTask = tcs.Task

        Task.Run(Sub()
                     Volatile.Write(_lastSearchWorkerThreadId, Thread.CurrentThread.ManagedThreadId)
                     Dim match As ViewerMatch = Nothing
                     Dim pos As ViewerMatchPosition = Nothing
                     Dim cancelled = False
                     Try
                         If hook IsNot Nothing Then hook.Invoke(token)
                         token.ThrowIfCancellationRequested()
                         If forward Then
                             match = buf.FindNext(needle, startFrom, caseSens, token)
                             If match Is Nothing AndAlso startFrom > 0 Then
                                 match = buf.FindNext(needle, 0, caseSens, token)
                             End If
                         Else
                             match = buf.FindPrevious(needle, before, caseSens, token)
                             If match Is Nothing AndAlso before < buf.FileLength Then
                                 match = buf.FindPrevious(needle, buf.FileLength, caseSens, token)
                             End If
                         End If
                         token.ThrowIfCancellationRequested()
                         If match IsNot Nothing Then
                             pos = buf.DescribeMatch(match, needle, caseSens, token)
                         End If
                     Catch ex As OperationCanceledException
                         cancelled = True
                     Catch ex As ObjectDisposedException
                         cancelled = True
                     Catch
                         cancelled = True
                     End Try

                     If cancelled OrElse token.IsCancellationRequested Then
                         Interlocked.CompareExchange(_searchCts, Nothing, cts)
                         cts.Dispose()
                         tcs.TrySetResult(Nothing)
                         Return
                     End If

                     Try
                         Dispatcher.BeginInvoke(Sub()
                                                    Try
                                                        Interlocked.CompareExchange(_searchCts, Nothing, cts)
                                                        If _isClosed OrElse gen <> _searchGeneration OrElse token.IsCancellationRequested OrElse Not Object.ReferenceEquals(_buffer, buf) Then
                                                            tcs.TrySetResult(Nothing)
                                                            Return
                                                        End If
                                                        ApplyMatch(match, needle, caseSens, pos, hasPrecomputedPos:=True)
                                                        tcs.TrySetResult(match)
                                                    Finally
                                                        cts.Dispose()
                                                    End Try
                                                End Sub)
                     Catch
                         Interlocked.CompareExchange(_searchCts, Nothing, cts)
                         cts.Dispose()
                         tcs.TrySetResult(Nothing)
                     End Try
                 End Sub)
    End Sub

    Private Sub CancelPendingSearch()
        _searchGeneration += 1
        Dim prev = Interlocked.Exchange(_searchCts, Nothing)
        If prev IsNot Nothing Then
            Try
                prev.Cancel()
            Catch
            End Try
        End If
    End Sub

    Private Sub ApplyMatch(match As ViewerMatch, needle As String, caseSens As Boolean,
                           Optional precomputedPos As ViewerMatchPosition = Nothing,
                           Optional hasPrecomputedPos As Boolean = False)
        _lastMatch = match
        _lastSearchQuery = If(needle, "")
        _lastSearchCase = caseSens
        If match Is Nothing Then
            _lastSearchNote = CommanderText.T("viewer.search.notFound", _lang)
            UpdateStatus()
            Return
        End If
        ' Keep the match inside the visible window.
        Dim halfWin = _buffer.WindowSize \ 2
        If match.ByteOffset < _buffer.CurrentOffset OrElse match.ByteOffset >= _buffer.CurrentOffset + _buffer.WindowSize Then
            _buffer.CurrentOffset = Math.Max(0L, match.ByteOffset - halfWin)
        End If
        _lastSearchNote = If(hasPrecomputedPos, FormatMatchPosition(precomputedPos), FormatMatchNote(match, needle, caseSens))
        RenderCurrentWindow(match, needle, caseSens)
    End Sub

    Private Sub RefreshLastSearchNote()
        If _buffer Is Nothing OrElse _lastMatch Is Nothing OrElse String.IsNullOrEmpty(_lastSearchQuery) Then Return
        _lastSearchNote = FormatMatchNote(_lastMatch, _lastSearchQuery, _lastSearchCase)
    End Sub

    Private Function FormatMatchNote(match As ViewerMatch, needle As String, caseSens As Boolean) As String
        Return FormatMatchPosition(_buffer.DescribeMatch(match, needle, caseSens))
    End Function

    Private Function FormatMatchPosition(pos As ViewerMatchPosition) As String
        If pos IsNot Nothing AndAlso pos.HasLine Then
            Dim lineText = pos.LineNumber.ToString("N0", CultureInfo.InvariantCulture)
            If pos.HasMatchCounts Then
                Dim key = If(pos.TotalCapped, "viewer.search.foundCapped", "viewer.search.found")
                Return String.Format(CommanderText.T(key, _lang),
                                     lineText,
                                     pos.MatchIndex.ToString("N0", CultureInfo.InvariantCulture),
                                     pos.TotalMatches.ToString("N0", CultureInfo.InvariantCulture))
            End If
            Return String.Format(CommanderText.T("viewer.search.foundLine", _lang), lineText)
        End If
        Return CommanderText.T("viewer.search.foundLarge", _lang)
    End Function

    Public Sub RenderCurrentWindow(Optional highlight As ViewerMatch = Nothing,
                                   Optional query As String = Nothing,
                                   Optional caseSensitive As Boolean = False)
        If _buffer Is Nothing Then Return
        Dim effMatch = If(highlight, _lastMatch)
        Dim effQuery = If(query, SearchBox.Text)
        Dim effCase = If(query Is Nothing, _caseCheck.IsChecked.GetValueOrDefault(False), caseSensitive)
        Dim page = _buffer.ReadWindow(_buffer.CurrentOffset, effMatch, effQuery, effCase, _lang)
        If _wrapped AndAlso page.HighlightStart >= 0 AndAlso effMatch IsNot Nothing AndAlso page.BytesRead > WideTextPage AndAlso
           TextViewerBuffer.IsMostlyWide(page.Text) Then
            page = _buffer.ReadWindow(Math.Max(0L, effMatch.ByteOffset - WideTextAboveMatch), effMatch, effQuery, effCase, _lang, WideTextPage)
        End If
        CurrentPage = page
        ContentView.Text = page.Text
        If page.HighlightStart >= 0 AndAlso page.HighlightLength > 0 AndAlso
           page.HighlightStart + page.HighlightLength <= ContentView.Text.Length Then
            ContentView.Select(page.HighlightStart, page.HighlightLength)
            ' WPF paints a selection made without the focus only once the focus has been there (FILEDO-0384).
            If SearchBox.IsKeyboardFocused Then
                ContentView.Focus()
                SearchBox.Focus()
            End If
            Dim lineIdx = ContentView.GetLineIndexFromCharacterIndex(page.HighlightStart)
            If lineIdx >= 0 Then ContentView.ScrollToLine(lineIdx)
        End If
        UpdateStatus()
    End Sub

    ' Central key handler; also callable directly by selftest without Win32 input injection.
    Public Function HandleViewerKey(key As Key, modifiers As ModifierKeys, searchFocused As Boolean) As Boolean
        If searchFocused Then
            If modifiers = ModifierKeys.None AndAlso key = Key.Escape Then
                ContentView.Focus()
                Return True
            End If
            If key = Key.Enter OrElse (modifiers = ModifierKeys.None AndAlso key = Key.F3) Then
                StartFindNextAsync()
                Return True
            End If
            If modifiers = ModifierKeys.Shift AndAlso key = Key.F3 Then
                StartFindPreviousAsync()
                Return True
            End If
            Return False
        End If

        If modifiers = ModifierKeys.None Then
            Select Case key
                Case Key.Escape
                    Close()
                    Return True
                Case Key.D1, Key.NumPad1
                    Return SwitchMode(ViewerMode.Text)
                Case Key.D2, Key.NumPad2
                    Return SwitchMode(ViewerMode.Binary)
                Case Key.D3, Key.NumPad3
                    Return SwitchMode(ViewerMode.Hex)
                Case Key.D4, Key.NumPad4
                    Return SwitchMode(ViewerMode.ImageInfo)
                Case Key.D5, Key.NumPad5
                    Return SwitchMode(ViewerMode.HtmlPlain)
                Case Key.D6, Key.NumPad6
                    Return SwitchMode(ViewerMode.UnicodeUtf16)
                Case Key.D7, Key.NumPad7
                    Return SwitchMode(ViewerMode.Utf8Text)
                Case Key.W
                    ToggleWrap()
                    Return True
                Case Key.E
                    CycleEncoding()
                    Return True
                Case Key.F
                    FocusSearch()
                    Return True
                Case Key.F3, Key.Enter
                    StartFindNextAsync()
                    Return True
                Case Key.N
                    Return StepFile(1)
                Case Key.P
                    Return StepFile(-1)
            End Select
        ElseIf modifiers = ModifierKeys.Control Then
            Select Case key
                Case Key.F
                    FocusSearch()
                    Return True
                Case Key.PageDown
                    Return NavigateChunk(1)
                Case Key.PageUp
                    Return NavigateChunk(-1)
                Case Key.Home
                    If _buffer IsNot Nothing Then
                        _buffer.CurrentOffset = 0
                        RenderCurrentWindow()
                        Return True
                    End If
                Case Key.End
                    If _buffer IsNot Nothing Then
                        _buffer.CurrentOffset = Math.Max(0L, _buffer.FileLength - _buffer.WindowSize)
                        RenderCurrentWindow()
                        Return True
                    End If
            End Select
        ElseIf modifiers = ModifierKeys.Shift AndAlso key = Key.F3 Then
            StartFindPreviousAsync()
            Return True
        End If
        Return False
    End Function

    Private Sub OnViewerPreviewKeyDown(sender As Object, e As KeyEventArgs)
        If HandleViewerKey(e.Key, Keyboard.Modifiers, SearchBox.IsKeyboardFocusWithin) Then
            e.Handled = True
        End If
    End Sub

    Private Sub FocusSearch()
        SearchBox.Focus()
        SearchBox.SelectAll()
    End Sub

    ' What is copied is the file's own text: the breaks that only fit a long line into the window stay out.
    Private Sub OnCopying(sender As Object, e As DataObjectCopyingEventArgs)
        Dim breaks = CurrentPage?.AddedBreaks
        If breaks Is Nothing OrElse breaks.Count = 0 OrElse ContentView.SelectionLength = 0 OrElse
           ContentView.SelectionStart + ContentView.SelectionLength > CurrentPage.Text.Length Then Return
        Dim text = CurrentPage.WithoutAddedBreaks(ContentView.SelectionStart, ContentView.SelectionLength)
        e.DataObject.SetData(DataFormats.UnicodeText, text)
        e.DataObject.SetData(DataFormats.Text, text)
    End Sub

    Private Sub SyncToolbar()
        _updatingControls = True
        Try
            Dim hasFile = (_buffer IsNot Nothing)
            _prevFileBtn.IsEnabled = hasFile AndAlso _siblingIndex > 0
            _nextFileBtn.IsEnabled = hasFile AndAlso _siblingIndex >= 0 AndAlso _siblingIndex < _siblings.Count - 1
            _prevChunkBtn.IsEnabled = hasFile AndAlso _buffer.CurrentOffset > 0
            _nextChunkBtn.IsEnabled = hasFile AndAlso _buffer.CurrentOffset + _buffer.PageSize < _buffer.FileLength

            If hasFile Then
                For i = 0 To _modeCombo.Items.Count - 1
                    Dim item = TryCast(_modeCombo.Items(i), ComboBoxItem)
                    If item IsNot Nothing AndAlso TypeOf item.Tag Is ViewerMode AndAlso DirectCast(item.Tag, ViewerMode) = _buffer.Mode Then
                        _modeCombo.SelectedIndex = i
                        Exit For
                    End If
                Next
                Dim autoItem = TryCast(_encodingCombo.Items(0), ComboBoxItem)
                If autoItem IsNot Nothing Then
                    autoItem.Content = String.Format(CommanderText.T("viewer.encoding.auto", _lang),
                                                     TextViewerBuffer.EncodingDisplayName(_buffer.DetectedEncoding))
                End If
                For i = 0 To _encodingCombo.Items.Count - 1
                    Dim item = TryCast(_encodingCombo.Items(i), ComboBoxItem)
                    If item IsNot Nothing AndAlso TypeOf item.Tag Is ViewerEncoding AndAlso DirectCast(item.Tag, ViewerEncoding) = _buffer.SelectedEncoding Then
                        _encodingCombo.SelectedIndex = i
                        Exit For
                    End If
                Next
                For i = 0 To _hexWidthCombo.Items.Count - 1
                    Dim item = TryCast(_hexWidthCombo.Items(i), ComboBoxItem)
                    If item IsNot Nothing AndAlso TypeOf item.Tag Is Integer AndAlso DirectCast(item.Tag, Integer) = _buffer.HexBytesPerLine Then
                        _hexWidthCombo.SelectedIndex = i
                        Exit For
                    End If
                Next
            End If
            Dim isHex = hasFile AndAlso (_buffer.Mode = ViewerMode.Hex)
            _hexWidthGroup.Visibility = If(isHex, Visibility.Visible, Visibility.Collapsed)
            _hexWidthCombo.IsEnabled = isHex
            _wrapBtn.BorderThickness = New Thickness(If(_wrapped, 2, 1))
        Finally
            _updatingControls = False
        End Try
    End Sub

    Private Sub UpdateStatus()
        If _buffer Is Nothing OrElse CurrentPage Is Nothing Then
            StatusText.Text = ""
            Return
        End If
        Dim modeText = CommanderText.T("viewer.mode." & CInt(_buffer.Mode).ToString(CultureInfo.InvariantCulture), _lang)
        Dim wrapText = CommanderText.T(If(_wrapped, "viewer.wrap.on", "viewer.wrap.off"), _lang)
        Dim status = String.Format(CommanderText.T("viewer.status", _lang),
                                   Path.GetFileName(_buffer.FilePath),
                                   CurrentPage.StartOffset.ToString("N0", CultureInfo.InvariantCulture),
                                   CurrentPage.EndOffset.ToString("N0", CultureInfo.InvariantCulture),
                                   _buffer.FileLength.ToString("N0", CultureInfo.InvariantCulture),
                                   CurrentPage.EncodingName,
                                   modeText,
                                   wrapText)
        If Not String.IsNullOrEmpty(_lastSearchNote) Then
            status &= " | " & _lastSearchNote
        End If
        StatusText.Text = status
    End Sub

    Private Function FormatGroupLabel(label As String) As String
        If String.Equals(_lang, "fr", StringComparison.OrdinalIgnoreCase) Then
            Return label & " :"
        End If
        Return label & ":"
    End Function

    Private Function MakeGroupLabel(text As String, Optional leftMargin As Double = 2) As TextBlock
        Return New TextBlock() With {
            .Text = FormatGroupLabel(text),
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(leftMargin, 0, 4, 0),
            .Foreground = _role("TextMuted")
        }
    End Function

    Private Function MakeToolbarGroup(ParamArray children As UIElement()) As Border
        Dim panel As New StackPanel() With {
            .Orientation = Orientation.Horizontal,
            .VerticalAlignment = VerticalAlignment.Center
        }
        For Each child In children
            If child IsNot Nothing Then panel.Children.Add(child)
        Next
        Return New Border() With {
            .BorderBrush = _role("Border"),
            .BorderThickness = New Thickness(1),
            .CornerRadius = New CornerRadius(3),
            .Margin = New Thickness(2, 1, 4, 1),
            .Padding = New Thickness(4, 1, 2, 1),
            .VerticalAlignment = VerticalAlignment.Center,
            .Child = panel
        }
    End Function

    Private Function MakeButton(label As String, action As Action) As Button
        Dim btn As New Button() With {
            .Content = label,
            .Margin = New Thickness(2, 2, 2, 2),
            .Padding = New Thickness(7, 2, 7, 2),
            .Background = _role("Control"),
            .Foreground = _role("TextPrimary"),
            .BorderBrush = _role("Border"),
            .BorderThickness = New Thickness(1),
            .Focusable = False
        }
        AddHandler btn.Click, Sub() action()
        Return btn
    End Function

    Private Function MakeCombo(accessibleName As String) As ComboBox
        Dim combo As New ComboBox() With {
            .Margin = New Thickness(4, 2, 2, 2),
            .Padding = New Thickness(4, 1, 4, 1),
            .MinWidth = 90,
            .VerticalAlignment = VerticalAlignment.Center,
            .Background = _role("Control"),
            .Foreground = _role("TextPrimary"),
            .BorderBrush = _role("Border")
        }
        AutomationProperties.SetName(combo, accessibleName)
        Return combo
    End Function

    Private Sub ResetSiblings()
        _siblings = New List(Of String)()
        _siblingIndex = -1
    End Sub

    Private Sub CacheSiblings(filePath As String)
        _siblings = TextViewerBuffer.ListSiblingFiles(filePath)
        _siblingIndex = -1
        If String.IsNullOrWhiteSpace(filePath) OrElse _siblings.Count = 0 Then Return
        Dim full = Path.GetFullPath(filePath)
        For i = 0 To _siblings.Count - 1
            If String.Equals(Path.GetFullPath(_siblings(i)), full, StringComparison.OrdinalIgnoreCase) Then
                _siblingIndex = i
                Exit For
            End If
        Next
    End Sub

    Private Sub DisposeBuffer()
        CancelPendingSearch()
        ResetSiblings()
        If _buffer IsNot Nothing Then
            _buffer.Dispose()
            _buffer = Nothing
        End If
    End Sub

    ' Safe SystemColors fallback when opened outside a CommanderWindow role resolver.
    Private Shared Function DefaultSystemRole(name As String) As Brush
        Select Case name
            Case "SurfaceWindow" : Return SystemColors.WindowBrush
            Case "SurfaceRaised" : Return SystemColors.ControlBrush
            Case "SurfaceSunken" : Return SystemColors.ControlLightBrush
            Case "SurfaceSelected" : Return SystemColors.HighlightBrush
            Case "Accent" : Return SystemColors.HighlightBrush
            Case "AccentInk" : Return SystemColors.HighlightTextBrush
            Case "Control" : Return SystemColors.ControlBrush
            Case "Border" : Return SystemColors.ActiveBorderBrush
            Case "TextMuted" : Return SystemColors.GrayTextBrush
            Case Else : Return SystemColors.WindowTextBrush
        End Select
    End Function

End Class
