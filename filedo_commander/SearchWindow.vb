Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.ObjectModel
Imports System.ComponentModel
Imports System.Globalization
Imports System.IO
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Automation
Imports System.Windows.Interop
Imports Microsoft.Win32

' FILEDO-0716 (M4 P10): Non-blocking Search window for FileDO Commander (Alt+F7 / Alt+Shift+F7).
' Uses ThemePalette role brushes only, layout panels only (no fixed coordinates), and never displays
' raw exception text. Exposes clean hooks for P11 (FILEDO-0717) Feed-to-list and saved searches.
Public NotInheritable Class SearchWindow
    Inherits Window

    Public NotInheritable Class SearchResultRow
        Public Property Item As SearchResultItem
        Public Property Name As String = ""
        Public Property Folder As String = ""
        Public Property FolderDisplay As String = ""
        Public Property SizeText As String = ""
        Public Property DateText As String = ""
        Public Property Detail As String = ""
        Public Property TargetPath As String = ""

        Public ReadOnly Property NameToolTip As Object
            Get
                Return If(String.IsNullOrEmpty(Name), Nothing, CType(Name, Object))
            End Get
        End Property

        Public ReadOnly Property FolderToolTip As Object
            Get
                Return If(String.IsNullOrEmpty(Folder), Nothing, CType(Folder, Object))
            End Get
        End Property

        Public ReadOnly Property DetailToolTip As Object
            Get
                Return If(String.IsNullOrEmpty(Detail), Nothing, CType(Detail, Object))
            End Get
        End Property
    End Class

    Private _role As Func(Of String, Brush)
    Private ReadOnly _lang As String
    Private ReadOnly _fileDoExeResolver As Func(Of String)
    Private ReadOnly _columnRegistry As ColumnProviderRegistry
    Private ReadOnly _isApart As Boolean

    Private ReadOnly _rows As New ObservableCollection(Of SearchResultRow)()
    Private ReadOnly _pendingItems As New List(Of SearchResultItem)()
    Private ReadOnly _pendingLock As New Object()

    Private _cts As CancellationTokenSource
    Private _isSearching As Boolean
    Private _lastSummary As New SearchSummary()
    Private _flushScheduled As Boolean

    Private ReadOnly _nameBox As TextBox
    Private ReadOnly _nameRegexCheck As CheckBox
    Private ReadOnly _nameCaseCheck As CheckBox
    Private ReadOnly _placesBox As TextBox
    Private ReadOnly _browseBtn As Button
    Private ReadOnly _depthBox As TextBox
    Private ReadOnly _excludeBox As TextBox
    Private ReadOnly _minSizeBox As TextBox
    Private ReadOnly _minSizeUnit As ComboBox
    Private ReadOnly _maxSizeBox As TextBox
    Private ReadOnly _maxSizeUnit As ComboBox
    Private ReadOnly _newerBox As TextBox
    Private ReadOnly _olderBox As TextBox
    Private ReadOnly _attrHidden As CheckBox
    Private ReadOnly _attrSystem As CheckBox
    Private ReadOnly _attrReadOnly As CheckBox
    Private ReadOnly _attrArchive As CheckBox
    Private ReadOnly _attrDir As CheckBox
    Private ReadOnly _textBox As TextBox
    Private ReadOnly _textRegexCheck As CheckBox
    Private ReadOnly _textIgnoreCaseCheck As CheckBox
    Private ReadOnly _encodingBox As ComboBox
    Private ReadOnly _zipCheck As CheckBox
    Private ReadOnly _dupCheck As CheckBox
    Private ReadOnly _everythingCheck As CheckBox
    Private ReadOnly _colFieldBox As ComboBox
    Private ReadOnly _colOpBox As ComboBox
    Private ReadOnly _colValueBox As TextBox
    Private _extraColumnConditions As New List(Of ColumnValueCondition)()
    Private ReadOnly _savedCombo As ComboBox
    Private ReadOnly _saveSearchBtn As Button
    Private ReadOnly _runSavedBtn As Button
    Private ReadOnly _deleteSavedBtn As Button
    Private _savedStore As New SavedSearchStore()

    Private ReadOnly _resultsView As ListView
    Private ReadOnly _colName As GridViewColumn
    Private ReadOnly _colFolder As GridViewColumn
    Private ReadOnly _colSize As GridViewColumn
    Private ReadOnly _colDate As GridViewColumn
    Private ReadOnly _colDetail As GridViewColumn
    Private _updatingDetailWidth As Boolean
    Private _userResizedDetail As Boolean
    Private _activeSearchRoots As New List(Of String)()
    Private ReadOnly _statusText As TextBlock
    Private ReadOnly _startBtn As Button
    Private ReadOnly _stopBtn As Button
    Private ReadOnly _goBtn As Button
    Private ReadOnly _feedBtn As Button
    Private ReadOnly _closeBtn As Button
    Private ReadOnly _criteriaBorder As Border
    Private ReadOnly _statusBorder As Border
    Private ReadOnly _labels As New List(Of TextBlock)()
    Private ReadOnly _checks As New List(Of CheckBox)()
    Private ReadOnly _textBoxes As New List(Of TextBox)()
    Private ReadOnly _combos As New List(Of ComboBox)()
    Private ReadOnly _buttons As New List(Of Button)()

    ' Public hooks consumed by P11 (FILEDO-0717) for Feed to list, saved searches, and Everything handoff.
    Public Event FeedToListRequested(paths As IReadOnlyList(Of String))
    Public Event GoToFolderRequested(targetPath As String)
    Public Event EverythingSearchRequested(folder As String, pattern As String)

    Public Property MaxResultsOverride As Integer = SearchQuery.DefaultMaxResults

    Public ReadOnly Property IsSearching As Boolean
        Get
            Return _isSearching
        End Get
    End Property

    Public ReadOnly Property IsApart As Boolean
        Get
            Return _isApart
        End Get
    End Property

    Public ReadOnly Property StatusMessage As String
        Get
            Return _statusText.Text
        End Get
    End Property

    Public ReadOnly Property ResultCount As Integer
        Get
            Return _rows.Count
        End Get
    End Property

    Public Sub New(role As Func(Of String, Brush),
                   languageCode As String,
                   Optional initialFolder As String = Nothing,
                   Optional fileDoExeResolver As Func(Of String) = Nothing,
                   Optional isApart As Boolean = False,
                   Optional columnRegistry As ColumnProviderRegistry = Nothing)
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())

        _role = If(role, CType(Function(name As String) ThemePalette.FallbackBrush(name), Func(Of String, Brush)))
        _lang = If(String.IsNullOrEmpty(languageCode), SharedPrefs.Language(), languageCode)
        _fileDoExeResolver = fileDoExeResolver
        _columnRegistry = If(columnRegistry, ColumnProviderRegistry.CreateDefault(fileDoExeResolver))
        _isApart = isApart

        Title = T(If(isApart, "search.title.apart", "search.title"))
        Dim workArea = SystemParameters.WorkArea
        Width = Math.Max(680, workArea.Width * 0.62)
        Height = Math.Max(480, workArea.Height * 0.68)
        MinWidth = 560
        MinHeight = 400
        WindowStartupLocation = WindowStartupLocation.CenterOwner

        Dim root As New DockPanel() With {.LastChildFill = True}

        ' Criteria panel (top)
        Dim grid As New Grid() With {.Margin = New Thickness(8)}
        grid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        grid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        grid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        grid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})

        Dim rowIdx = 0
        Dim addRow = Function() As Integer
                         grid.RowDefinitions.Add(New RowDefinition() With {.Height = GridLength.Auto})
                         Dim r = rowIdx
                         rowIdx += 1
                         Return r
                     End Function

        ' Row 0: Name mask + options
        Dim r0 = addRow()
        Dim lblName = MakeLabel("search.lbl.name")
        PlaceInGrid(lblName, r0, 0)
        grid.Children.Add(lblName)
        Dim namePanel As New DockPanel() With {.Margin = New Thickness(0, 2, 0, 2), .LastChildFill = True}
        _nameRegexCheck = MakeCheck("search.opt.regex", False)
        _nameCaseCheck = MakeCheck("search.opt.caseSensitive", False)
        DockPanel.SetDock(_nameCaseCheck, Dock.Right)
        DockPanel.SetDock(_nameRegexCheck, Dock.Right)
        namePanel.Children.Add(_nameCaseCheck)
        namePanel.Children.Add(_nameRegexCheck)
        _nameBox = MakeTextBox()
        AutomationProperties.SetName(_nameBox, T("search.lbl.name"))
        namePanel.Children.Add(_nameBox)
        PlaceInGrid(namePanel, r0, 1, 3)
        grid.Children.Add(namePanel)

        ' Row 1: Places + Browse
        Dim r1 = addRow()
        Dim lblPlaces = MakeLabel("search.lbl.places")
        PlaceInGrid(lblPlaces, r1, 0)
        grid.Children.Add(lblPlaces)
        Dim placesPanel As New DockPanel() With {.Margin = New Thickness(0, 2, 0, 2), .LastChildFill = True}
        _browseBtn = MakeButton("search.btn.browse")
        _browseBtn.Margin = New Thickness(6, 0, 0, 0)
        AddHandler _browseBtn.Click, AddressOf OnBrowseClick
        DockPanel.SetDock(_browseBtn, Dock.Right)
        placesPanel.Children.Add(_browseBtn)
        _placesBox = MakeTextBox()
        _placesBox.Text = If(initialFolder, "")
        _placesBox.ToolTip = T("search.tip.places")
        AutomationProperties.SetName(_placesBox, T("search.lbl.places"))
        placesPanel.Children.Add(_placesBox)
        PlaceInGrid(placesPanel, r1, 1, 3)
        grid.Children.Add(placesPanel)

        ' Row 2: Max depth & Exclude masks
        Dim r2 = addRow()
        Dim lblDepth = MakeLabel("search.lbl.depth")
        PlaceInGrid(lblDepth, r2, 0)
        grid.Children.Add(lblDepth)
        _depthBox = MakeTextBox()
        _depthBox.ToolTip = T("search.depth.unlimited")
        AutomationProperties.SetName(_depthBox, T("search.lbl.depth"))
        PlaceInGrid(_depthBox, r2, 1)
        grid.Children.Add(_depthBox)

        Dim lblExclude = MakeLabel("search.lbl.exclude")
        lblExclude.Margin = New Thickness(12, 2, 6, 2)
        PlaceInGrid(lblExclude, r2, 2)
        grid.Children.Add(lblExclude)
        _excludeBox = MakeTextBox()
        AutomationProperties.SetName(_excludeBox, T("search.lbl.exclude"))
        PlaceInGrid(_excludeBox, r2, 3)
        grid.Children.Add(_excludeBox)

        ' Row 3: Size range & Date range
        Dim r3 = addRow()
        Dim lblSize = MakeLabel("search.lbl.size")
        PlaceInGrid(lblSize, r3, 0)
        grid.Children.Add(lblSize)
        Dim sizePanel As New WrapPanel() With {.VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 2, 0, 2)}
        _minSizeBox = MakeTextBox(68)
        _minSizeUnit = MakeSizeUnitCombo()
        Dim lblSizeTo = MakeLabel("search.lbl.sizeTo")
        lblSizeTo.Margin = New Thickness(6, 0, 4, 0)
        _maxSizeBox = MakeTextBox(68)
        _maxSizeUnit = MakeSizeUnitCombo()
        sizePanel.Children.Add(_minSizeBox)
        sizePanel.Children.Add(_minSizeUnit)
        sizePanel.Children.Add(lblSizeTo)
        sizePanel.Children.Add(_maxSizeBox)
        sizePanel.Children.Add(_maxSizeUnit)
        PlaceInGrid(sizePanel, r3, 1)
        grid.Children.Add(sizePanel)

        Dim lblDate = MakeLabel("search.lbl.date")
        lblDate.Margin = New Thickness(12, 2, 6, 2)
        PlaceInGrid(lblDate, r3, 2)
        grid.Children.Add(lblDate)
        Dim datePanel As New WrapPanel() With {.VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 2, 0, 2)}
        _newerBox = MakeTextBox(96)
        _newerBox.ToolTip = "YYYY-MM-DD"
        Dim lblDateTo = MakeLabel("search.lbl.dateTo")
        lblDateTo.Margin = New Thickness(6, 0, 4, 0)
        _olderBox = MakeTextBox(96)
        _olderBox.ToolTip = "YYYY-MM-DD"
        datePanel.Children.Add(_newerBox)
        datePanel.Children.Add(lblDateTo)
        datePanel.Children.Add(_olderBox)
        PlaceInGrid(datePanel, r3, 3)
        grid.Children.Add(datePanel)

        ' Row 4: Attributes (3-state: Any / On / Off)
        Dim r4 = addRow()
        Dim lblAttrs = MakeLabel("search.lbl.attrs")
        PlaceInGrid(lblAttrs, r4, 0)
        grid.Children.Add(lblAttrs)
        Dim attrPanel As New WrapPanel() With {.VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 2, 0, 2)}
        _attrHidden = MakeThreeStateCheck("search.attr.hidden")
        _attrSystem = MakeThreeStateCheck("search.attr.system")
        _attrReadOnly = MakeThreeStateCheck("search.attr.readOnly")
        _attrArchive = MakeThreeStateCheck("search.attr.archive")
        _attrDir = MakeThreeStateCheck("search.attr.dir")
        Dim lblLegend = MakeLabel("search.lbl.attrsLegend")
        lblLegend.Margin = New Thickness(8, 0, 0, 0)
        attrPanel.Children.Add(_attrHidden)
        attrPanel.Children.Add(_attrSystem)
        attrPanel.Children.Add(_attrReadOnly)
        attrPanel.Children.Add(_attrArchive)
        attrPanel.Children.Add(_attrDir)
        attrPanel.Children.Add(lblLegend)
        PlaceInGrid(attrPanel, r4, 1, 3)
        grid.Children.Add(attrPanel)

        ' Row 5: Find text + options + encoding
        Dim r5 = addRow()
        Dim lblText = MakeLabel("search.lbl.text")
        PlaceInGrid(lblText, r5, 0)
        grid.Children.Add(lblText)
        Dim textPanel As New DockPanel() With {.Margin = New Thickness(0, 2, 0, 2), .LastChildFill = True}
        _encodingBox = New ComboBox() With {.MinWidth = 100, .Margin = New Thickness(6, 0, 0, 0), .VerticalContentAlignment = VerticalAlignment.Center}
        _combos.Add(_encodingBox)
        For Each enc In SearchQuery.SupportedEncodings
            Dim display = If(enc.Length = 0, T("search.enc.auto"), enc)
            _encodingBox.Items.Add(New ComboBoxItem() With {.Content = display, .Tag = enc})
        Next
        _encodingBox.SelectedIndex = 0
        AutomationProperties.SetName(_encodingBox, T("search.lbl.encoding"))
        Dim lblEnc = MakeLabel("search.lbl.encoding")
        lblEnc.Margin = New Thickness(8, 0, 2, 0)
        _textIgnoreCaseCheck = MakeCheck("search.opt.ignoreCase", True)
        _textRegexCheck = MakeCheck("search.opt.regex", False)
        DockPanel.SetDock(_encodingBox, Dock.Right)
        DockPanel.SetDock(lblEnc, Dock.Right)
        DockPanel.SetDock(_textIgnoreCaseCheck, Dock.Right)
        DockPanel.SetDock(_textRegexCheck, Dock.Right)
        textPanel.Children.Add(_encodingBox)
        textPanel.Children.Add(lblEnc)
        textPanel.Children.Add(_textIgnoreCaseCheck)
        textPanel.Children.Add(_textRegexCheck)
        _textBox = MakeTextBox()
        AutomationProperties.SetName(_textBox, T("search.lbl.text"))
        textPanel.Children.Add(_textBox)
        PlaceInGrid(textPanel, r5, 1, 3)
        grid.Children.Add(textPanel)

        ' Row 6: Column value filter
        Dim rCol = addRow()
        Dim lblColumn = MakeLabel("search.lbl.column")
        PlaceInGrid(lblColumn, rCol, 0)
        grid.Children.Add(lblColumn)
        Dim colPanel As New DockPanel() With {.Margin = New Thickness(0, 2, 0, 2), .LastChildFill = True}
        _colFieldBox = New ComboBox() With {.MinWidth = 170, .Margin = New Thickness(0, 0, 6, 0), .VerticalContentAlignment = VerticalAlignment.Center}
        _colOpBox = New ComboBox() With {.MinWidth = 125, .Margin = New Thickness(0, 0, 6, 0), .VerticalContentAlignment = VerticalAlignment.Center}
        _combos.Add(_colFieldBox)
        _combos.Add(_colOpBox)
        For Each op In ColumnValueOperators.All
            _colOpBox.Items.Add(New ComboBoxItem() With {.Content = ColumnValueOperators.DisplayLabel(op, _lang), .Tag = op})
        Next
        _colOpBox.SelectedIndex = 0
        _colValueBox = MakeTextBox(140)
        AutomationProperties.SetName(_colFieldBox, T("search.lbl.column"))
        AutomationProperties.SetName(_colOpBox, T("search.lbl.column"))
        AutomationProperties.SetName(_colValueBox, T("search.lbl.column"))
        AddHandler _colFieldBox.SelectionChanged, AddressOf UpdateColumnInteractions
        AddHandler _colOpBox.SelectionChanged, AddressOf UpdateColumnInteractions
        DockPanel.SetDock(_colFieldBox, Dock.Left)
        DockPanel.SetDock(_colOpBox, Dock.Left)
        colPanel.Children.Add(_colFieldBox)
        colPanel.Children.Add(_colOpBox)
        colPanel.Children.Add(_colValueBox)
        PlaceInGrid(colPanel, rCol, 1, 3)
        grid.Children.Add(colPanel)
        RefreshColumnFields()

        ' Row 7: Zip names, Duplicates & Everything toggles
        Dim r6 = addRow()
        Dim modesPanel As New WrapPanel() With {.VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 2, 0, 2)}
        _zipCheck = MakeCheck("search.opt.zipNames", False)
        _dupCheck = MakeCheck("search.opt.duplicates", False)
        _everythingCheck = MakeCheck("search.opt.everything", False)
        AddHandler _dupCheck.Checked, AddressOf UpdateModeInteractions
        AddHandler _dupCheck.Unchecked, AddressOf UpdateModeInteractions
        modesPanel.Children.Add(_zipCheck)
        modesPanel.Children.Add(_dupCheck)
        modesPanel.Children.Add(_everythingCheck)
        PlaceInGrid(modesPanel, r6, 1, 3)
        grid.Children.Add(modesPanel)

        ' Row 7: Saved searches
        Dim r7 = addRow()
        Dim lblSaved = MakeLabel("search.saved.label")
        PlaceInGrid(lblSaved, r7, 0)
        grid.Children.Add(lblSaved)
        Dim savedPanel As New WrapPanel() With {.VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 2, 0, 2)}
        _savedCombo = New ComboBox() With {.MinWidth = 170, .IsEditable = True, .Margin = New Thickness(0, 0, 6, 0), .VerticalContentAlignment = VerticalAlignment.Center}
        _combos.Add(_savedCombo)
        _saveSearchBtn = MakeButton("search.saved.save")
        _runSavedBtn = MakeButton("search.saved.run")
        _deleteSavedBtn = MakeButton("search.saved.delete")
        For Each sb In {_saveSearchBtn, _runSavedBtn, _deleteSavedBtn}
            sb.Margin = New Thickness(0, 0, 6, 0)
        Next
        AddHandler _saveSearchBtn.Click, Sub()
                                             Dim name = If(_savedCombo.Text, "").Trim()
                                             If name.Length = 0 Then name = _nameBox.Text.Trim()
                                             If name.Length > 0 Then
                                                 SaveCurrentSearchAs(name)
                                                 _statusText.Text = String.Format(Globalization.CultureInfo.CurrentCulture, T("search.saved.savedNote"), name)
                                             End If
                                         End Sub
        AddHandler _runSavedBtn.Click, Sub()
                                           Dim name = If(_savedCombo.Text, "").Trim()
                                           If name.Length > 0 Then RunSavedSearch(name)
                                       End Sub
        AddHandler _deleteSavedBtn.Click, Sub()
                                              Dim name = If(_savedCombo.Text, "").Trim()
                                              If name.Length > 0 Then DeleteSavedSearch(name)
                                          End Sub
        savedPanel.Children.Add(_savedCombo)
        savedPanel.Children.Add(_saveSearchBtn)
        savedPanel.Children.Add(_runSavedBtn)
        savedPanel.Children.Add(_deleteSavedBtn)
        PlaceInGrid(savedPanel, r7, 1, 3)
        grid.Children.Add(savedPanel)
        RefreshSavedSearches()

        _criteriaBorder = New Border() With {
            .Child = grid,
            .BorderThickness = New Thickness(0, 0, 0, 1)
        }
        DockPanel.SetDock(_criteriaBorder, Dock.Top)
        root.Children.Add(_criteriaBorder)

        ' Bottom bar: Status + Action buttons
        Dim bottomDock As New DockPanel() With {.Margin = New Thickness(8, 6, 8, 6), .LastChildFill = True}
        Dim btnPanel As New StackPanel() With {.Orientation = Orientation.Horizontal, .VerticalAlignment = VerticalAlignment.Center}
        _startBtn = MakeButton("search.btn.start")
        _startBtn.IsDefault = True
        _stopBtn = MakeButton("search.btn.stop")
        _stopBtn.IsEnabled = False
        _goBtn = MakeButton("search.btn.goToFolder")
        _goBtn.IsEnabled = False
        _feedBtn = MakeButton("search.feedToList")
        _feedBtn.IsEnabled = False
        _closeBtn = MakeButton("search.btn.close")
        btnPanel.Children.Add(CommanderHelp.DialogHelp(Me, CommanderHelpContent.Search, _lang, _role))
        For Each b In {_startBtn, _stopBtn, _goBtn, _feedBtn, _closeBtn}
            b.Margin = New Thickness(6, 0, 0, 0)
            btnPanel.Children.Add(b)
        Next
        AddHandler _startBtn.Click, Sub() StartSearch()
        AddHandler _stopBtn.Click, Sub() StopSearch()
        AddHandler _goBtn.Click, Sub() GoToSelected()
        AddHandler _feedBtn.Click, Sub()
                                       RequestFeedToList()
                                       If IsVisible Then Close()
                                   End Sub
        AddHandler _closeBtn.Click, Sub() Close()
        DockPanel.SetDock(btnPanel, Dock.Right)
        bottomDock.Children.Add(btnPanel)

        _statusText = New TextBlock() With {
            .Text = T("search.status.idle"),
            .VerticalAlignment = VerticalAlignment.Center,
            .TextTrimming = TextTrimming.CharacterEllipsis
        }
        AutomationProperties.SetLiveSetting(_statusText, AutomationLiveSetting.Polite)
        bottomDock.Children.Add(_statusText)

        _statusBorder = New Border() With {
            .Child = bottomDock,
            .BorderThickness = New Thickness(0, 1, 0, 0)
        }
        DockPanel.SetDock(_statusBorder, Dock.Bottom)
        root.Children.Add(_statusBorder)

        ' Virtualized results ListView
        _activeSearchRoots = SearchEngine.SplitPlaces(initialFolder)
        Dim view As New GridView()
        _colName = MakeEllipsisTextColumn(T("search.col.name"), "Name", "NameToolTip", 185)
        _colFolder = MakeEllipsisTextColumn(T("search.col.folder"), "FolderDisplay", "FolderToolTip", 230)
        _colSize = New GridViewColumn() With {.Header = T("search.col.size"), .DisplayMemberBinding = New Binding("SizeText"), .Width = 85}
        _colDate = New GridViewColumn() With {.Header = T("search.col.date"), .DisplayMemberBinding = New Binding("DateText"), .Width = 135}
        _colDetail = MakeEllipsisTextColumn(T("search.col.detail"), "Detail", "DetailToolTip", 360)
        view.Columns.Add(_colName)
        view.Columns.Add(_colFolder)
        view.Columns.Add(_colSize)
        view.Columns.Add(_colDate)
        view.Columns.Add(_colDetail)
        AddHandler CType(_colDetail, INotifyPropertyChanged).PropertyChanged, AddressOf OnDetailColumnPropertyChanged

        _resultsView = New ListView() With {
            .ItemsSource = _rows,
            .View = view,
            .BorderThickness = New Thickness(0),
            .SelectionMode = SelectionMode.Single
        }
        ScrollViewer.SetHorizontalScrollBarVisibility(_resultsView, ScrollBarVisibility.Auto)
        VirtualizingPanel.SetIsVirtualizing(_resultsView, True)
        VirtualizingPanel.SetVirtualizationMode(_resultsView, VirtualizationMode.Recycling)
        AutomationProperties.SetName(_resultsView, T("search.title"))
        AddHandler _resultsView.SizeChanged, Sub() UpdateDetailColumnWidth()
        AddHandler _resultsView.SelectionChanged, Sub() _goBtn.IsEnabled = (_resultsView.SelectedItem IsNot Nothing)
        AddHandler _resultsView.MouseDoubleClick, Sub(s, e)
                                                      If _resultsView.SelectedItem IsNot Nothing Then GoToSelected()
                                                  End Sub
        AddHandler _resultsView.PreviewKeyDown, Sub(s, e)
                                                    If e.Key = Key.Enter AndAlso Keyboard.Modifiers = ModifierKeys.None AndAlso _resultsView.SelectedItem IsNot Nothing Then
                                                        GoToSelected()
                                                        e.Handled = True
                                                    End If
                                                End Sub
        root.Children.Add(_resultsView)

        Content = root
        ApplyTheme(_role)

        AddHandler PreviewKeyDown, Sub(s, e)
                                       If e.Key = Key.Escape AndAlso Keyboard.Modifiers = ModifierKeys.None Then
                                           If _isSearching Then
                                               StopSearch()
                                           Else
                                               Close()
                                           End If
                                           e.Handled = True
                                       End If
                                   End Sub
        AddHandler Closed, Sub() StopSearch()
        AddHandler Loaded, Sub() _nameBox.Focus()
    End Sub

    ' ---- Public hooks for P11 (FILEDO-0717) --------------------------------------------------------

    Public Function GetCurrentResultPaths() As List(Of String)
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim list As New List(Of String)()
        For Each row In _rows
            Dim target = row.TargetPath
            If Not String.IsNullOrEmpty(target) AndAlso seen.Add(target) Then
                list.Add(target)
            End If
        Next
        Return list
    End Function

    Public Function GetCurrentQuery() As SearchQuery
        Dim errKey = ""
        Dim q = BuildQuery(errKey)
        If q Is Nothing Then q = New SearchQuery() With {.Places = _placesBox.Text, .NameMask = _nameBox.Text, .SearchText = _textBox.Text}
        Return q
    End Function

    Public Sub ApplyQuery(query As SearchQuery)
        If query Is Nothing Then Return
        _nameBox.Text = If(query.NameMask, "")
        _nameRegexCheck.IsChecked = query.NameIsRegex
        _nameCaseCheck.IsChecked = query.NameCaseSensitive
        _placesBox.Text = If(query.Places, "")
        _depthBox.Text = If(query.MaxDepth.HasValue, query.MaxDepth.Value.ToString(CultureInfo.InvariantCulture), "")
        _excludeBox.Text = If(query.ExcludeMasks, "")

        ApplySizeBox(query.MinSizeBytes, _minSizeBox, _minSizeUnit)
        ApplySizeBox(query.MaxSizeBytes, _maxSizeBox, _maxSizeUnit)
        _newerBox.Text = If(query.NewerThan.HasValue, query.NewerThan.Value.ToString("yyyy-MM-dd", CultureInfo.InvariantCulture), "")
        _olderBox.Text = If(query.OlderThan.HasValue, query.OlderThan.Value.ToString("yyyy-MM-dd", CultureInfo.InvariantCulture), "")

        _attrHidden.IsChecked = ModeToCheck(query.HiddenMode)
        _attrSystem.IsChecked = ModeToCheck(query.SystemMode)
        _attrReadOnly.IsChecked = ModeToCheck(query.ReadOnlyMode)
        _attrArchive.IsChecked = ModeToCheck(query.ArchiveMode)
        _attrDir.IsChecked = ModeToCheck(query.DirectoryMode)

        _textBox.Text = If(query.SearchText, "")
        _textRegexCheck.IsChecked = query.TextRegex
        _textIgnoreCaseCheck.IsChecked = query.TextIgnoreCase
        SelectEncoding(query.TextEncoding)
        _zipCheck.IsChecked = query.SearchZipNames
        _dupCheck.IsChecked = query.FindDuplicates
        _extraColumnConditions = New List(Of ColumnValueCondition)()
        Dim firstCol As ColumnValueCondition = Nothing
        If query.ColumnConditions IsNot Nothing Then
            Dim active = query.ColumnConditions.Where(Function(c) c IsNot Nothing AndAlso c.IsActive).ToList()
            If active.Count > 0 Then
                firstCol = active(0)
                For i = 1 To active.Count - 1
                    _extraColumnConditions.Add(active(i).Clone())
                Next
            End If
        End If
        If firstCol IsNot Nothing Then
            RefreshColumnFields(firstCol.FieldId)
            SelectColumnField(firstCol.FieldId)
            SelectColumnOp(firstCol.Op)
            _colValueBox.Text = If(firstCol.Value, "")
        Else
            _colFieldBox.SelectedIndex = 0
            _colOpBox.SelectedIndex = 0
            _colValueBox.Text = ""
        End If
        UpdateColumnInteractions(Nothing, Nothing)
        UpdateModeInteractions(Nothing, Nothing)
    End Sub

    Friend Sub RequestFeedToList()
        RaiseEvent FeedToListRequested(GetCurrentResultPaths())
    End Sub

    Friend ReadOnly Property ResultRowsForTest As IReadOnlyList(Of SearchResultRow)
        Get
            Return _rows
        End Get
    End Property

    Friend ReadOnly Property ColumnsForTest As IReadOnlyList(Of GridViewColumn)
        Get
            Dim gv = TryCast(_resultsView.View, GridView)
            If gv Is Nothing Then Return Array.Empty(Of GridViewColumn)()
            Return gv.Columns
        End Get
    End Property

    Friend ReadOnly Property ResultsListViewForTest As ListView
        Get
            Return _resultsView
        End Get
    End Property

    Friend Sub LoadResultsForTest(items As IEnumerable(Of SearchResultItem))
        _activeSearchRoots = SearchEngine.SplitPlaces(_placesBox.Text)
        _rows.Clear()
        If items IsNot Nothing Then
            For Each item In items
                _rows.Add(CreateRow(item))
            Next
        End If
        If _rows.Count > 0 Then
            _resultsView.SelectedIndex = 0
            _goBtn.IsEnabled = True
            _feedBtn.IsEnabled = True
        Else
            _goBtn.IsEnabled = False
            _feedBtn.IsEnabled = False
        End If
    End Sub

    Friend Sub TriggerGoToSelectedForTest()
        GoToSelected()
    End Sub

    Friend Property UseEverythingForTest As Boolean
        Get
            Return _everythingCheck.IsChecked.GetValueOrDefault()
        End Get
        Set(value As Boolean)
            _everythingCheck.IsChecked = value
        End Set
    End Property

    Friend ReadOnly Property CurrentEncodingForTest As String
        Get
            Return CStr(TryCast(_encodingBox.SelectedItem, ComboBoxItem)?.Tag)
        End Get
    End Property

    Friend Sub TriggerEverythingHandoffForTest()
        Dim places = If(_placesBox.Text, "").Split({";"c}, StringSplitOptions.RemoveEmptyEntries)
        Dim folder = If(places.Length > 0, places(0).Trim(), "")
        Dim pattern = If(_nameBox.Text, "").Trim()
        RaiseEvent EverythingSearchRequested(folder, pattern)
    End Sub

    Private Sub SelectEncoding(name As String)
        Dim target = If(name, "").Trim()
        For i = 0 To _encodingBox.Items.Count - 1
            Dim item = TryCast(_encodingBox.Items(i), ComboBoxItem)
            If item IsNot Nothing AndAlso String.Equals(CStr(item.Tag), target, StringComparison.OrdinalIgnoreCase) Then
                _encodingBox.SelectedIndex = i
                Exit For
            End If
        Next
    End Sub

    ' What Settings > Search says this window starts with.
    Friend Sub UseChoices(saved As SavedSearchStore, everything As Boolean, encoding As String)
        _savedStore = saved
        RefreshSavedSearches()
        _everythingCheck.IsChecked = everything
        SelectEncoding(encoding)
    End Sub

    ' Everything searches by name in one place and knows nothing of the other conditions.
    Friend Shared Function AsksOnlyName(query As SearchQuery) As Boolean
        Dim plain As New SearchQuery()
        Return query.NameMask <> "" AndAlso Not query.NameIsRegex AndAlso String.IsNullOrEmpty(query.SearchText) AndAlso
               Not query.SearchZipNames AndAlso Not query.FindDuplicates AndAlso Not query.HasColumnConditions AndAlso
               Not query.MaxDepth.HasValue AndAlso
               String.IsNullOrEmpty(query.ExcludeMasks) AndAlso
               Not query.MinSizeBytes.HasValue AndAlso Not query.MaxSizeBytes.HasValue AndAlso
               Not query.NewerThan.HasValue AndAlso Not query.OlderThan.HasValue AndAlso
               query.HiddenMode = plain.HiddenMode AndAlso query.SystemMode = plain.SystemMode AndAlso
               query.ReadOnlyMode = plain.ReadOnlyMode AndAlso query.ArchiveMode = plain.ArchiveMode AndAlso
               query.DirectoryMode = plain.DirectoryMode
    End Function

    Friend Sub RefreshColumnFields(Optional preserveFieldId As String = Nothing)
        If _colFieldBox Is Nothing Then Return
        Dim selectedId = If(preserveFieldId, SelectedColumnFieldId())
        _colFieldBox.Items.Clear()
        _colFieldBox.Items.Add(New ComboBoxItem() With {.Content = T("search.col.any"), .Tag = ""})
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        If _columnRegistry IsNot Nothing Then
            For Each f In _columnRegistry.AllFields()
                If seen.Add(f.Id) Then
                    _colFieldBox.Items.Add(New ComboBoxItem() With {.Content = f.DisplayHeader(_lang) & " (" & f.Id & ")", .Tag = f.Id})
                End If
            Next
        End If
        If Not String.IsNullOrWhiteSpace(selectedId) AndAlso seen.Add(selectedId) Then
            _colFieldBox.Items.Add(New ComboBoxItem() With {.Content = selectedId, .Tag = selectedId})
        End If
        SelectColumnField(selectedId)
        UpdateColumnInteractions(Nothing, Nothing)
    End Sub

    Private Function SelectedColumnFieldId() As String
        Dim item = TryCast(_colFieldBox?.SelectedItem, ComboBoxItem)
        Return If(item IsNot Nothing AndAlso item.Tag IsNot Nothing, CStr(item.Tag), "")
    End Function

    Private Function SelectedColumnOp() As String
        Dim item = TryCast(_colOpBox?.SelectedItem, ComboBoxItem)
        Return If(item IsNot Nothing AndAlso item.Tag IsNot Nothing, CStr(item.Tag), ColumnValueOperators.ContainsOp)
    End Function

    Private Sub SelectColumnField(fieldId As String)
        If _colFieldBox Is Nothing Then Return
        Dim target = If(fieldId, "").Trim()
        For i = 0 To _colFieldBox.Items.Count - 1
            Dim item = TryCast(_colFieldBox.Items(i), ComboBoxItem)
            If item IsNot Nothing AndAlso String.Equals(CStr(item.Tag), target, StringComparison.OrdinalIgnoreCase) Then
                _colFieldBox.SelectedIndex = i
                Return
            End If
        Next
        _colFieldBox.SelectedIndex = 0
    End Sub

    Private Sub SelectColumnOp(op As String)
        If _colOpBox Is Nothing Then Return
        Dim norm = ColumnValueOperators.Normalize(op)
        Dim target = If(String.IsNullOrEmpty(norm), ColumnValueOperators.ContainsOp, norm)
        For i = 0 To _colOpBox.Items.Count - 1
            Dim item = TryCast(_colOpBox.Items(i), ComboBoxItem)
            If item IsNot Nothing AndAlso String.Equals(CStr(item.Tag), target, StringComparison.OrdinalIgnoreCase) Then
                _colOpBox.SelectedIndex = i
                Return
            End If
        Next
        _colOpBox.SelectedIndex = 0
    End Sub

    Private Sub UpdateColumnInteractions(sender As Object, e As SelectionChangedEventArgs)
        If _colFieldBox Is Nothing OrElse _colOpBox Is Nothing OrElse _colValueBox Is Nothing Then Return
        Dim hasField = Not String.IsNullOrWhiteSpace(SelectedColumnFieldId())
        _colOpBox.IsEnabled = hasField
        _colValueBox.IsEnabled = hasField AndAlso ColumnValueOperators.RequiresValue(SelectedColumnOp())
    End Sub

    Friend Sub SetSavedStoreForTest(store As SavedSearchStore)
        _savedStore = If(store, New SavedSearchStore())
        RefreshSavedSearches()
    End Sub

    Friend Sub RefreshSavedSearches()
        Dim current = If(_savedCombo.Text, "")
        _savedCombo.Items.Clear()
        For Each entry In _savedStore.LoadAll()
            _savedCombo.Items.Add(entry.Name)
        Next
        _savedCombo.Text = current
    End Sub

    Friend Function SaveCurrentSearchAs(name As String) As Boolean
        If String.IsNullOrWhiteSpace(name) Then Return False
        Dim errKey = ""
        Dim query = BuildQuery(errKey)
        If query Is Nothing Then Return False
        _savedStore.Save(name, query)
        RefreshSavedSearches()
        _savedCombo.Text = name.Trim()
        Return True
    End Function

    Friend Function LoadSavedSearch(name As String) As Boolean
        Dim entry = _savedStore.GetByName(name)
        If entry Is Nothing Then Return False
        ApplyQuery(entry.Query)
        _savedCombo.Text = entry.Name
        Return True
    End Function

    Friend Function RunSavedSearch(name As String) As Boolean
        If Not LoadSavedSearch(name) Then Return False
        StartSearch()
        Return True
    End Function

    Friend Function DeleteSavedSearch(name As String) As Boolean
        Dim removed = _savedStore.Delete(name)
        If removed Then
            _savedCombo.Text = ""
            RefreshSavedSearches()
        End If
        Return removed
    End Function

    ' ---- Execution ---------------------------------------------------------------------------------

    Public Sub StartSearch()
        If _isSearching Then Return
        Dim errKey = ""
        Dim query = BuildQuery(errKey)
        If query Is Nothing Then
            _statusText.Text = T(errKey)
            Return
        End If
        If _everythingCheck.IsChecked = True AndAlso AsksOnlyName(query) Then
            TriggerEverythingHandoffForTest()
            Return
        End If
        Dim detail = ""
        If Not SearchEngine.ValidateQuery(query, errKey, detail) Then
            _statusText.Text = T(errKey)
            Return
        End If

        _activeSearchRoots = query.GetPlaceList()
        _rows.Clear()
        SyncLock _pendingLock
            _pendingItems.Clear()
        End SyncLock
        _lastSummary = New SearchSummary()
        _goBtn.IsEnabled = False

        Dim cts As New CancellationTokenSource()
        _cts = cts
        _isSearching = True
        _startBtn.IsEnabled = False
        _stopBtn.IsEnabled = True
        _statusText.Text = String.Format(CultureInfo.CurrentCulture, T("search.status.running"), 0, 0)

        Dim cli = If(_fileDoExeResolver IsNot Nothing, _fileDoExeResolver.Invoke(), CommandLineRun.FindFileDoCli())
        Task.Run(Function()
                     Return SearchEngine.Run(
                         query,
                         cli,
                         Sub(batch) EnqueueBatch(batch),
                         Sub(prog)
                             If cts.IsCancellationRequested Then Return
                             Dispatcher.BeginInvoke(System.Windows.Threading.DispatcherPriority.Background,
                                                    New Action(Sub()
                                                                   If _cts Is cts AndAlso _isSearching Then
                                                                       _lastSummary = prog
                                                                       _statusText.Text = FormatProgress(prog, running:=True)
                                                                   End If
                                                               End Sub))
                         End Sub,
                         cts.Token,
                         _columnRegistry)
                 End Function).ContinueWith(
            Sub(doneTask As Task(Of SearchSummary))
                Dispatcher.BeginInvoke(System.Windows.Threading.DispatcherPriority.Background,
                                       New Action(Sub()
                                                      If _cts IsNot cts Then Return
                                                      FlushPendingToUi()
                                                      _isSearching = False
                                                      _startBtn.IsEnabled = True
                                                      _stopBtn.IsEnabled = False
                                                      _cts = Nothing
                                                      cts.Dispose()
                                                      If doneTask.Status = TaskStatus.RanToCompletion Then
                                                          _lastSummary = doneTask.Result
                                                          _statusText.Text = FormatProgress(_lastSummary, running:=False)
                                                      Else
                                                          _statusText.Text = T("search.err.failed")
                                                      End If
                                                      _goBtn.IsEnabled = (_resultsView.SelectedItem IsNot Nothing)
                                                      _feedBtn.IsEnabled = (_rows.Count > 0)
                                                  End Sub))
            End Sub)
    End Sub

    Public Sub StopSearch()
        Dim cts = _cts
        If cts IsNot Nothing Then
            Try
                cts.Cancel()
            Catch
            End Try
        End If
        _stopBtn.IsEnabled = False
    End Sub

    Private Sub EnqueueBatch(batch As IReadOnlyList(Of SearchResultItem))
        If batch Is Nothing OrElse batch.Count = 0 Then Return
        Dim needSchedule = False
        SyncLock _pendingLock
            _pendingItems.AddRange(batch)
            If Not _flushScheduled Then
                _flushScheduled = True
                needSchedule = True
            End If
        End SyncLock
        If needSchedule Then
            Dispatcher.BeginInvoke(System.Windows.Threading.DispatcherPriority.Background, Sub() FlushPendingToUi())
        End If
    End Sub

    Private Sub FlushPendingToUi()
        Dim batch As List(Of SearchResultItem) = Nothing
        SyncLock _pendingLock
            _flushScheduled = False
            If _pendingItems.Count = 0 Then Return
            batch = New List(Of SearchResultItem)(_pendingItems)
            _pendingItems.Clear()
        End SyncLock
        For Each item In batch
            _rows.Add(CreateRow(item))
        Next
        If _resultsView.SelectedIndex < 0 AndAlso _rows.Count > 0 Then
            _resultsView.SelectedIndex = 0
        End If
    End Sub

    Private Sub GoToSelected()
        Dim row = TryCast(_resultsView.SelectedItem, SearchResultRow)
        If row Is Nothing OrElse String.IsNullOrEmpty(row.TargetPath) Then Return
        RaiseEvent GoToFolderRequested(row.TargetPath)
    End Sub

    Private Sub OnBrowseClick(sender As Object, e As RoutedEventArgs)
        Dim dlg As New OpenFolderDialog() With {
            .Title = T("search.lbl.places"),
            .Multiselect = False
        }
        Dim existing = SearchEngine.SplitPlaces(_placesBox.Text)
        If existing.Count > 0 AndAlso Directory.Exists(existing(0)) Then
            dlg.InitialDirectory = existing(0)
        End If
        If dlg.ShowDialog(Me) = True Then
            Dim current = If(_placesBox.Text, "").Trim()
            _placesBox.Text = If(current.Length = 0, dlg.FolderName, current & "; " & dlg.FolderName)
        End If
    End Sub

    Private Sub UpdateModeInteractions(sender As Object, e As RoutedEventArgs)
        Dim dup = _dupCheck.IsChecked.GetValueOrDefault()
        _textBox.IsEnabled = Not dup
        _textRegexCheck.IsEnabled = Not dup
        _textIgnoreCaseCheck.IsEnabled = Not dup
        _encodingBox.IsEnabled = Not dup
        _zipCheck.IsEnabled = Not dup
    End Sub

    ' ---- Query parsing & formatting ----------------------------------------------------------------

    Private Function BuildQuery(ByRef errorKey As String) As SearchQuery
        errorKey = ""
        Dim maxDepth As Integer? = Nothing
        Dim depthText = If(_depthBox.Text, "").Trim()
        If depthText.Length > 0 Then
            Dim n As Integer
            If Not Integer.TryParse(depthText, NumberStyles.Integer, CultureInfo.InvariantCulture, n) OrElse n < 0 Then
                errorKey = "search.err.badNumber"
                Return Nothing
            End If
            maxDepth = n
        End If

        Dim minSize = ParseSizeBox(_minSizeBox.Text, _minSizeUnit, errorKey)
        If errorKey.Length > 0 Then Return Nothing
        Dim maxSize = ParseSizeBox(_maxSizeBox.Text, _maxSizeUnit, errorKey)
        If errorKey.Length > 0 Then Return Nothing

        Dim newer = ParseDateBox(_newerBox.Text, endOfDay:=False, errorKey)
        If errorKey.Length > 0 Then Return Nothing
        Dim older = ParseDateBox(_olderBox.Text, endOfDay:=True, errorKey)
        If errorKey.Length > 0 Then Return Nothing

        Dim enc = ""
        Dim selEnc = TryCast(_encodingBox.SelectedItem, ComboBoxItem)
        If selEnc IsNot Nothing Then enc = If(CStr(selEnc.Tag), "")

        Dim colConditions As New List(Of ColumnValueCondition)()
        Dim colField = SelectedColumnFieldId()
        If Not String.IsNullOrWhiteSpace(colField) Then
            colConditions.Add(New ColumnValueCondition(colField, SelectedColumnOp(), If(_colValueBox.Text, "")))
        End If
        If _extraColumnConditions IsNot Nothing Then
            For Each extra In _extraColumnConditions
                If extra IsNot Nothing AndAlso extra.IsActive Then colConditions.Add(extra.Clone())
            Next
        End If

        Return New SearchQuery() With {
            .NameMask = If(_nameBox.Text, "").Trim(),
            .NameIsRegex = _nameRegexCheck.IsChecked.GetValueOrDefault(),
            .NameCaseSensitive = _nameCaseCheck.IsChecked.GetValueOrDefault(),
            .Places = If(_placesBox.Text, "").Trim(),
            .MaxDepth = maxDepth,
            .ExcludeMasks = If(_excludeBox.Text, "").Trim(),
            .MinSizeBytes = minSize,
            .MaxSizeBytes = maxSize,
            .NewerThan = newer,
            .OlderThan = older,
            .HiddenMode = CheckToMode(_attrHidden.IsChecked),
            .SystemMode = CheckToMode(_attrSystem.IsChecked),
            .ReadOnlyMode = CheckToMode(_attrReadOnly.IsChecked),
            .ArchiveMode = CheckToMode(_attrArchive.IsChecked),
            .DirectoryMode = CheckToMode(_attrDir.IsChecked),
            .SearchText = If(_textBox.Text, ""),
            .TextRegex = _textRegexCheck.IsChecked.GetValueOrDefault(),
            .TextIgnoreCase = _textIgnoreCaseCheck.IsChecked.GetValueOrDefault(),
            .TextEncoding = enc,
            .SearchZipNames = _zipCheck.IsChecked.GetValueOrDefault(),
            .FindDuplicates = _dupCheck.IsChecked.GetValueOrDefault(),
            .MaxResults = MaxResultsOverride,
            .ColumnConditions = colConditions
        }
    End Function

    Private Shared Function ParseSizeBox(raw As String, unitCombo As ComboBox, ByRef errorKey As String) As Long?
        Dim t = If(raw, "").Trim()
        If t.Length = 0 Then Return Nothing
        Dim n As Long
        If Not Long.TryParse(t, NumberStyles.Integer, CultureInfo.InvariantCulture, n) OrElse n < 0 Then
            errorKey = "search.err.badNumber"
            Return Nothing
        End If
        Dim mult As Long = 1
        Dim sel = TryCast(unitCombo.SelectedItem, ComboBoxItem)
        If sel IsNot Nothing AndAlso sel.Tag IsNot Nothing Then
            mult = CLng(sel.Tag)
        End If
        If n > Long.MaxValue \ mult Then
            errorKey = "search.err.badNumber"
            Return Nothing
        End If
        Return n * mult
    End Function

    Private Shared Sub ApplySizeBox(value As Long?, box As TextBox, unitCombo As ComboBox)
        If Not value.HasValue Then
            box.Text = ""
            unitCombo.SelectedIndex = 0
            Return
        End If
        Dim v = value.Value
        Dim unitIdx = 0
        If v > 0 AndAlso v Mod (1024L * 1024L * 1024L) = 0 Then
            v \= (1024L * 1024L * 1024L)
            unitIdx = 3
        ElseIf v > 0 AndAlso v Mod (1024L * 1024L) = 0 Then
            v \= (1024L * 1024L)
            unitIdx = 2
        ElseIf v > 0 AndAlso v Mod 1024L = 0 Then
            v \= 1024L
            unitIdx = 1
        End If
        box.Text = v.ToString(CultureInfo.InvariantCulture)
        unitCombo.SelectedIndex = unitIdx
    End Sub

    Private Shared Function ParseDateBox(raw As String, endOfDay As Boolean, ByRef errorKey As String) As DateTime?
        Dim t = If(raw, "").Trim()
        If t.Length = 0 Then Return Nothing
        Dim parsed As DateTime
        If DateTime.TryParseExact(t, "yyyy-MM-dd", CultureInfo.InvariantCulture, DateTimeStyles.AssumeLocal, parsed) Then
            Return If(endOfDay, parsed.Date.AddDays(1).AddTicks(-1), parsed.Date)
        End If
        If DateTime.TryParse(t, CultureInfo.CurrentCulture, DateTimeStyles.AssumeLocal, parsed) Then
            Return If(endOfDay AndAlso parsed.TimeOfDay = TimeSpan.Zero, parsed.Date.AddDays(1).AddTicks(-1), parsed)
        End If
        errorKey = "search.err.badDate"
        Return Nothing
    End Function

    Private Shared Function CheckToMode(state As Boolean?) As AttributeFilterMode
        If Not state.HasValue Then Return AttributeFilterMode.Ignore
        Return If(state.Value, AttributeFilterMode.Require, AttributeFilterMode.Exclude)
    End Function

    Private Shared Function ModeToCheck(mode As AttributeFilterMode) As Boolean?
        Select Case mode
            Case AttributeFilterMode.Require
                Return True
            Case AttributeFilterMode.Exclude
                Return False
            Case Else
                Return Nothing
        End Select
    End Function

    Private Function CreateRow(item As SearchResultItem) As SearchResultRow
        Dim detail = ""
        Select Case item.Kind
            Case SearchResultKind.File
                detail = If(item.MatchSnippet, "")
            Case SearchResultKind.TextMatch
                detail = String.Format(CultureInfo.CurrentCulture, "{0}:{1} {2}", item.MatchLine, item.MatchColumn, item.MatchSnippet).Trim()
            Case SearchResultKind.ZipEntry
                Dim zipPrefix = String.Format(CultureInfo.CurrentCulture, T("search.detail.zip"), item.ArchiveEntryPath)
                If item.MatchLine > 0 Then
                    Dim matchPart = String.Format(CultureInfo.CurrentCulture, "{0}:{1} {2}", item.MatchLine, item.MatchColumn, item.MatchSnippet).Trim()
                    detail = zipPrefix & "  -  " & matchPart
                Else
                    detail = zipPrefix
                End If
            Case SearchResultKind.Duplicate
                Dim key = If(item.IsDuplicateOriginal, "search.detail.dupKeep", "search.detail.dupGroup")
                detail = String.Format(CultureInfo.CurrentCulture, T(key), item.DuplicateGroupId)
        End Select
        Return New SearchResultRow() With {
            .Item = item,
            .Name = item.Name,
            .Folder = item.Folder,
            .FolderDisplay = FormatFolderDisplay(item.Folder, _activeSearchRoots),
            .SizeText = If(item.IsDirectory, "<DIR>", FormatBytes(item.SizeBytes)),
            .DateText = If(item.Modified > DateTime.MinValue, item.Modified.ToString("yyyy-MM-dd HH:mm", CultureInfo.CurrentCulture), ""),
            .Detail = detail,
            .TargetPath = item.TargetPathForOpen
        }
    End Function

    Public Shared Function FormatFolderDisplay(fullFolder As String,
                                               searchRoots As IReadOnlyList(Of String),
                                               Optional maxChars As Integer = 38) As String
        If String.IsNullOrWhiteSpace(fullFolder) Then Return ""
        Dim folderNorm = TrimTrailingSeparator(fullFolder.Trim())
        If searchRoots IsNot Nothing AndAlso searchRoots.Count = 1 AndAlso Not String.IsNullOrWhiteSpace(searchRoots(0)) Then
            Dim rootFull = TryFullPathTrimmed(searchRoots(0).Trim())
            Dim folderFull = TryFullPathTrimmed(folderNorm)
            If String.Equals(folderFull, rootFull, StringComparison.OrdinalIgnoreCase) Then
                Return "."
            End If
            Dim prefix = If(rootFull.EndsWith("\", StringComparison.Ordinal), rootFull, rootFull & "\")
            If folderFull.StartsWith(prefix, StringComparison.OrdinalIgnoreCase) Then
                Dim rel = folderFull.Substring(prefix.Length)
                If rel.Length = 0 Then Return "."
                Return CompactMiddlePath(rel, maxChars)
            End If
        End If
        Return CompactMiddlePath(folderNorm, maxChars)
    End Function

    Public Shared Function CompactMiddlePath(rawPath As String, maxChars As Integer) As String
        If String.IsNullOrEmpty(rawPath) Then Return ""
        Dim limit = Math.Max(12, maxChars)
        Dim normalized = rawPath.Replace("/"c, "\"c)
        If normalized.Length <= limit Then Return normalized

        Dim prefix = ""
        Dim rest = normalized
        If normalized.StartsWith("\\", StringComparison.Ordinal) Then
            Dim idx1 = normalized.IndexOf("\"c, 2)
            If idx1 > 2 Then
                Dim idx2 = normalized.IndexOf("\"c, idx1 + 1)
                If idx2 > idx1 Then
                    prefix = normalized.Substring(0, idx2 + 1)
                    rest = normalized.Substring(idx2 + 1)
                Else
                    prefix = normalized
                    rest = ""
                End If
            End If
        ElseIf normalized.Length >= 3 AndAlso normalized(1) = ":"c AndAlso normalized(2) = "\"c Then
            prefix = normalized.Substring(0, 3)
            rest = normalized.Substring(3)
        End If

        Dim segs = rest.Split({"\"c}, StringSplitOptions.RemoveEmptyEntries)
        If segs.Length = 0 Then
            Return normalized.Substring(0, Math.Max(1, limit - 2)) & ".."
        End If

        If prefix.Length = 0 Then
            ' Relative path: prefer "<first>\..\<trailing segments>"
            If segs.Length >= 2 Then
                Dim head = segs(0) & "\..\"
                Dim tail = CollectTrailingSegments(segs, 1, limit - head.Length)
                If tail IsNot Nothing AndAlso head.Length + tail.Length <= limit Then
                    Return head & tail
                End If
            End If
            Dim shortMarker = "..\"
            Dim lastSeg = segs(segs.Length - 1)
            If shortMarker.Length + lastSeg.Length <= limit Then
                Dim best = CollectTrailingSegments(segs, 0, limit - shortMarker.Length)
                If best IsNot Nothing Then Return shortMarker & best
            End If
            Dim keepTail = Math.Max(4, limit - 2)
            Return ".." & lastSeg.Substring(Math.Max(0, lastSeg.Length - keepTail))
        End If

        Dim marker = prefix & "..\"
        Dim trailing = CollectTrailingSegments(segs, 0, limit - marker.Length)
        If trailing IsNot Nothing AndAlso marker.Length + trailing.Length <= limit Then
            Return marker & trailing
        End If

        Dim leaf = segs(segs.Length - 1)
        If marker.Length + leaf.Length <= limit Then Return marker & leaf
        Dim leafBudget = Math.Max(4, limit - marker.Length - 2)
        If leaf.Length > leafBudget Then
            Return marker & ".." & leaf.Substring(leaf.Length - leafBudget)
        End If
        Return marker & leaf
    End Function

    Private Shared Function CollectTrailingSegments(segs As String(), minStartIdx As Integer, maxLen As Integer) As String
        If segs Is Nothing OrElse segs.Length = 0 OrElse maxLen <= 0 Then Return Nothing
        Dim chosen As New List(Of String)()
        Dim used = 0
        For i = segs.Length - 1 To minStartIdx Step -1
            Dim seg = segs(i)
            Dim addLen = seg.Length + If(chosen.Count > 0, 1, 0)
            If chosen.Count > 0 AndAlso used + addLen > maxLen Then Exit For
            If chosen.Count = 0 AndAlso addLen > maxLen Then Return Nothing
            chosen.Add(seg)
            used += addLen
        Next
        If chosen.Count = 0 Then Return Nothing
        chosen.Reverse()
        Return String.Join("\", chosen)
    End Function

    Private Shared Function TrimTrailingSeparator(pathText As String) As String
        If String.IsNullOrEmpty(pathText) Then Return ""
        Dim s = pathText.Replace("/"c, "\"c)
        If s.Length = 3 AndAlso s(1) = ":"c AndAlso s(2) = "\"c Then Return s
        Dim trimmed = s.TrimEnd("\"c)
        If trimmed.Length = 2 AndAlso trimmed(1) = ":"c Then Return trimmed & "\"
        Return If(trimmed.Length = 0, s, trimmed)
    End Function

    Private Shared Function TryFullPathTrimmed(pathText As String) As String
        Try
            Return TrimTrailingSeparator(IO.Path.GetFullPath(pathText))
        Catch
            Return TrimTrailingSeparator(pathText)
        End Try
    End Function

    Private Shared Function MakeEllipsisTextColumn(header As String,
                                                   textPath As String,
                                                   toolTipPath As String,
                                                   width As Double) As GridViewColumn
        Dim factory As New FrameworkElementFactory(GetType(TextBlock))
        factory.SetBinding(TextBlock.TextProperty, New Binding(textPath))
        factory.SetValue(TextBlock.TextTrimmingProperty, TextTrimming.CharacterEllipsis)
        If Not String.IsNullOrEmpty(toolTipPath) Then
            factory.SetBinding(TextBlock.ToolTipProperty, New Binding(toolTipPath))
        End If
        Return New GridViewColumn() With {
            .Header = header,
            .CellTemplate = New DataTemplate() With {.VisualTree = factory},
            .Width = width
        }
    End Function

    Private Sub OnDetailColumnPropertyChanged(sender As Object, e As PropertyChangedEventArgs)
        If e IsNot Nothing AndAlso String.Equals(e.PropertyName, "Width", StringComparison.Ordinal) AndAlso Not _updatingDetailWidth Then
            _userResizedDetail = True
        End If
    End Sub

    Private Sub UpdateDetailColumnWidth()
        If _userResizedDetail OrElse _resultsView Is Nothing OrElse _colDetail Is Nothing Then Return
        Dim fixedSum = _colName.Width + _colFolder.Width + _colSize.Width + _colDate.Width
        Dim avail = _resultsView.ActualWidth - fixedSum - 28.0
        If Double.IsNaN(avail) OrElse Double.IsInfinity(avail) OrElse avail < 220.0 Then Return
        If Math.Abs(_colDetail.Width - avail) < 2.0 Then Return
        _updatingDetailWidth = True
        Try
            _colDetail.Width = avail
        Finally
            _updatingDetailWidth = False
        End Try
    End Sub

    Private Shared Function FormatBytes(bytes As Long) As String
        If bytes < 0 Then Return ""
        If bytes < 1024 Then Return bytes.ToString(CultureInfo.CurrentCulture) & " B"
        If bytes < 1024L * 1024L Then Return (bytes / 1024.0).ToString("0.#", CultureInfo.CurrentCulture) & " KB"
        If bytes < 1024L * 1024L * 1024L Then Return (bytes / (1024.0 * 1024.0)).ToString("0.#", CultureInfo.CurrentCulture) & " MB"
        Return (bytes / (1024.0 * 1024.0 * 1024.0)).ToString("0.##", CultureInfo.CurrentCulture) & " GB"
    End Function

    Private Function FormatProgress(summary As SearchSummary, running As Boolean) As String
        If summary Is Nothing Then Return T("search.status.idle")
        If Not String.IsNullOrEmpty(summary.ErrorKey) Then Return T(summary.ErrorKey)
        Dim parts As New List(Of String)()
        If running Then
            parts.Add(String.Format(CultureInfo.CurrentCulture, T("search.status.running"), summary.ScannedCount, summary.MatchedCount))
        ElseIf summary.Stopped Then
            parts.Add(String.Format(CultureInfo.CurrentCulture, T("search.status.stopped"), summary.MatchedCount, summary.ScannedCount))
        Else
            parts.Add(String.Format(CultureInfo.CurrentCulture, T("search.status.done"), summary.MatchedCount, summary.ScannedCount))
        End If
        If summary.Truncated Then parts.Add(T("search.status.truncated"))
        If summary.UnreadableCount > 0 Then parts.Add(String.Format(CultureInfo.CurrentCulture, T("search.status.unreadable"), summary.UnreadableCount))
        If summary.ZipCorruptCount > 0 Then parts.Add(String.Format(CultureInfo.CurrentCulture, T("search.status.corruptZip"), summary.ZipCorruptCount))
        Return String.Join("  -  ", parts)
    End Function

    ' ---- Theme & UI helpers ------------------------------------------------------------------------

    Public Sub ApplyTheme(role As Func(Of String, Brush))
        If role Is Nothing Then Return
        _role = role
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")
        _criteriaBorder.Background = role("SurfaceRaised")
        _criteriaBorder.BorderBrush = role("Border")
        _statusBorder.Background = role("SurfaceRaised")
        _statusBorder.BorderBrush = role("Border")
        _statusText.Foreground = role("TextPrimary")
        _resultsView.Background = role("SurfaceSunken")
        _resultsView.Foreground = role("TextPrimary")
        For Each lbl In _labels
            lbl.Foreground = role("TextPrimary")
        Next
        For Each chk In _checks
            chk.Foreground = role("TextPrimary")
        Next
        For Each tb In _textBoxes
            tb.Background = role("SurfaceSunken")
            tb.Foreground = role("TextPrimary")
            tb.BorderBrush = role("Border")
            tb.CaretBrush = role("TextPrimary")
        Next
        For Each cb In _combos
            cb.Background = role("Control")
            cb.Foreground = role("TextPrimary")
            cb.BorderBrush = role("Border")
        Next
        For Each btn In _buttons
            btn.Background = role("Control")
            btn.Foreground = role("TextPrimary")
            btn.BorderBrush = role("Border")
        Next
    End Sub

    Private Function T(key As String) As String
        Return CommanderText.T(key, _lang)
    End Function

    Private Function MakeLabel(key As String) As TextBlock
        Dim tb As New TextBlock() With {
            .Text = T(key),
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(0, 2, 6, 2)
        }
        _labels.Add(tb)
        Return tb
    End Function

    Private Function MakeTextBox(Optional minWidth As Double = 0) As TextBox
        Dim tb As New TextBox() With {
            .Margin = New Thickness(0, 2, 0, 2),
            .Padding = New Thickness(4, 2, 4, 2),
            .VerticalContentAlignment = VerticalAlignment.Center
        }
        If minWidth > 0 Then tb.MinWidth = minWidth
        _textBoxes.Add(tb)
        Return tb
    End Function

    Private Function MakeCheck(key As String, isChecked As Boolean) As CheckBox
        Dim cb As New CheckBox() With {
            .Content = T(key),
            .IsChecked = isChecked,
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(8, 0, 4, 0)
        }
        _checks.Add(cb)
        Return cb
    End Function

    Private Function MakeThreeStateCheck(key As String) As CheckBox
        Dim cb As New CheckBox() With {
            .Content = T(key),
            .IsThreeState = True,
            .IsChecked = Nothing,
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(0, 0, 10, 0)
        }
        _checks.Add(cb)
        Return cb
    End Function

    Private Function MakeSizeUnitCombo() As ComboBox
        Dim cb As New ComboBox() With {
            .MinWidth = 48,
            .Margin = New Thickness(3, 2, 0, 2),
            .VerticalContentAlignment = VerticalAlignment.Center
        }
        cb.Items.Add(New ComboBoxItem() With {.Content = "B", .Tag = 1L})
        cb.Items.Add(New ComboBoxItem() With {.Content = "KB", .Tag = 1024L})
        cb.Items.Add(New ComboBoxItem() With {.Content = "MB", .Tag = 1024L * 1024L})
        cb.Items.Add(New ComboBoxItem() With {.Content = "GB", .Tag = 1024L * 1024L * 1024L})
        cb.SelectedIndex = 0
        _combos.Add(cb)
        Return cb
    End Function

    Private Function MakeButton(key As String) As Button
        Dim btn As New Button() With {
            .Content = T(key),
            .Padding = New Thickness(12, 3, 12, 3),
            .VerticalAlignment = VerticalAlignment.Center
        }
        _buttons.Add(btn)
        Return btn
    End Function

    Private Shared Sub PlaceInGrid(el As UIElement, row As Integer, col As Integer, Optional colSpan As Integer = 1)
        Grid.SetRow(el, row)
        Grid.SetColumn(el, col)
        If colSpan > 1 Then Grid.SetColumnSpan(el, colSpan)
    End Sub

End Class
