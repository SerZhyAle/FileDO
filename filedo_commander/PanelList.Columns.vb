Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Runtime.InteropServices
Imports System.Threading

' Custom column-view rendering, sorting, resizing, and auto-fit for PanelList (FILEDO-1524).
Partial Public NotInheritable Class PanelList

    Private _activeColumnView As ColumnViewDef
    Private _columnRegistry As ColumnProviderRegistry = ColumnProviderRegistry.CreateDefault()
    Private _customWidths As New Dictionary(Of String, Double)(StringComparer.OrdinalIgnoreCase)
    Private _customSortFieldId As String = StandardColumnProvider.NameField
    Private _customSortDescending As Boolean
    Private _customValuesNotifyCount As Integer
    Private _customValuesResortCount As Integer

    ' Raised after custom column width or sort order changes so the owning view persists them.
    Public Event CustomViewChanged As EventHandler
    Friend Event CustomSortChanged As EventHandler

    Friend ReadOnly Property CustomValuesNotifyCount As Integer
        Get
            Return _customValuesNotifyCount
        End Get
    End Property

    Friend ReadOnly Property CustomValuesResortCount As Integer
        Get
            Return _customValuesResortCount
        End Get
    End Property

    Friend Sub ResetCustomValuesStats()
        _customValuesNotifyCount = 0
        _customValuesResortCount = 0
    End Sub

    ' Lock-free async value lookup supplied by PanelView.ColumnFiller.
    Public Property CustomColumnValueLookup As Func(Of PanelItem, String, ColumnValue)

    Public Property ColumnRegistry As ColumnProviderRegistry
        Get
            Return _columnRegistry
        End Get
        Set(value As ColumnProviderRegistry)
            _columnRegistry = If(value, ColumnProviderRegistry.CreateDefault())
            _textCache.Clear()
            InvalidateVisual()
        End Set
    End Property

    Public Property ActiveColumnView As ColumnViewDef
        Get
            Return _activeColumnView
        End Get
        Set(value As ColumnViewDef)
            _activeColumnView = value
            _customWidths.Clear()
            If value IsNot Nothing Then
                For Each pair In value.Widths
                    If Not Double.IsNaN(pair.Value) AndAlso pair.Value >= 8 AndAlso pair.Value <= 4000 Then
                        _customWidths(pair.Key) = pair.Value
                    End If
                Next
                _customSortFieldId = If(String.IsNullOrEmpty(value.SortFieldId), StandardColumnProvider.NameField, value.SortFieldId)
                _customSortDescending = value.SortDescending
            End If
            _textCache.Clear()
            InvalidateVisual()
        End Set
    End Property

    Public Property CustomSortFieldId As String
        Get
            Return _customSortFieldId
        End Get
        Set(value As String)
            _customSortFieldId = If(String.IsNullOrEmpty(value), StandardColumnProvider.NameField, value)
        End Set
    End Property

    Public Property CustomSortDescending As Boolean
        Get
            Return _customSortDescending
        End Get
        Set(value As Boolean)
            _customSortDescending = value
        End Set
    End Property

    Public ReadOnly Property CustomColumnWidths As Dictionary(Of String, Double)
        Get
            Return New Dictionary(Of String, Double)(_customWidths, StringComparer.OrdinalIgnoreCase)
        End Get
    End Property

    Friend ReadOnly Property IsCustomColumnsActive As Boolean
        Get
            Dim view = _activeColumnView
            Return _viewMode = PanelViewMode.CustomColumns AndAlso
                   view IsNot Nothing AndAlso
                   view.Columns.Count > 0
        End Get
    End Property

    Friend ReadOnly Property ActiveColumnCount As Integer
        Get
            If _viewMode = PanelViewMode.Brief OrElse _viewMode = PanelViewMode.Thumbnails Then Return 1
            If IsCustomColumnsActive Then Return _activeColumnView.Columns.Count
            Return If(_options.ExtColumn, HeaderKeys.Length, HeaderKeys.Length - 1)
        End Get
    End Property

    Friend Function ColumnHeaderText(column As Integer) As String
        If IsCustomColumnsActive Then
            If column < 0 OrElse column >= _activeColumnView.Columns.Count Then Return ""
            Return _activeColumnView.Columns(column).DisplayHeader(_columnRegistry, LanguageCode)
        End If
        If column < 0 OrElse column >= HeaderKeys.Length Then Return ""
        Return CommanderText.T(HeaderKeys(column), LanguageCode)
    End Function

    Public Sub SetCustomColumnView(view As ColumnViewDef)
        If view Is Nothing OrElse view.Columns.Count = 0 Then
            _activeColumnView = Nothing
            _customWidths.Clear()
            _viewMode = PanelViewMode.Full
            SortItemsForCurrentMode()
            _textCache.Clear()
            EnsureCursorVisible()
            RaiseEvent CustomSortChanged(Me, EventArgs.Empty)
            Changed()
            Return
        End If
        _activeColumnView = view
        _customWidths.Clear()
        For Each pair In view.Widths
            If Not Double.IsNaN(pair.Value) AndAlso pair.Value >= 8 AndAlso pair.Value <= 4000 Then
                _customWidths(pair.Key) = pair.Value
            End If
        Next
        _customSortFieldId = If(String.IsNullOrEmpty(view.SortFieldId), StandardColumnProvider.NameField, view.SortFieldId)
        _customSortDescending = view.SortDescending
        _viewMode = PanelViewMode.CustomColumns
        Dim keep = CursorItem
        SortItemsForCurrentMode()
        If keep IsNot Nothing Then _cursor = Math.Max(0, _items.IndexOf(keep))
        _textCache.Clear()
        EnsureCursorVisible()
        RaiseEvent CustomSortChanged(Me, EventArgs.Empty)
        Changed()
    End Sub

    Private Sub SortItemsForCurrentMode()
        If IsCustomColumnsActive Then
            _items.Sort(CreateCustomComparer())
        Else
            _items = PanelSort.SortList(_items, _sort)
        End If
    End Sub

    Private Function CreateCustomComparer() As IComparer(Of PanelItem)
        Return New CustomColumnComparer(Me, _customSortFieldId, _customSortDescending)
    End Function

    Public Sub SortByCustomField(fieldId As String, Optional descending As Boolean? = Nothing)
        If String.IsNullOrEmpty(fieldId) Then Return
        Dim desc = If(descending, String.Equals(fieldId, _customSortFieldId, StringComparison.OrdinalIgnoreCase) AndAlso Not _customSortDescending)
        Dim keep = CursorItem
        _customSortFieldId = fieldId
        _customSortDescending = desc
        If _activeColumnView IsNot Nothing Then
            _activeColumnView.SortFieldId = _customSortFieldId
            _activeColumnView.SortDescending = _customSortDescending
        End If
        SortItemsForCurrentMode()
        _textCache.Clear()
        If keep IsNot Nothing Then _cursor = Math.Max(0, _items.IndexOf(keep))
        EnsureCursorVisible()
        RaiseEvent CustomSortChanged(Me, EventArgs.Empty)
        RaiseEvent CustomViewChanged(Me, EventArgs.Empty)
        Changed()
    End Sub

    Private Sub SortByCustomColumnAt(x As Double)
        If Not IsCustomColumnsActive Then Return
        Dim cols = CustomColumnRects()
        Dim idx = 0
        For i = cols.Length - 1 To 0 Step -1
            If x >= cols(i).Left Then
                idx = i
                Exit For
            End If
        Next
        If idx >= 0 AndAlso idx < _activeColumnView.Columns.Count Then
            SortByCustomField(_activeColumnView.Columns(idx).FieldId)
        End If
    End Sub

    Public Sub NotifyCustomValuesUpdated(Optional resort As Boolean = False)
        _customValuesNotifyCount += 1
        _textCache.Clear()
        If resort AndAlso IsCustomColumnsActive AndAlso
           Not _customSortFieldId.StartsWith("std.", StringComparison.OrdinalIgnoreCase) Then
            _customValuesResortCount += 1
            Dim keep = CursorItem
            SortItemsForCurrentMode()
            If keep IsNot Nothing Then _cursor = Math.Max(0, _items.IndexOf(keep))
            EnsureCursorVisible()
        End If
        InvalidateVisual()
    End Sub

    Friend Function CustomColumnRects() As Rect()
        Dim cols = _activeColumnView.Columns
        Dim count = cols.Count
        Dim result(count - 1) As Rect
        Dim w = ActualWidth
        Dim em = _fontSize
        Dim widths(count - 1) As Double
        Dim nonName = 0.0
        For i = 1 To count - 1
            Dim cw = DefaultCustomColumnWidth(cols(i), em)
            widths(i) = cw
            nonName += cw
        Next
        Dim minName = MinNameWidth(w)
        Dim avail = Math.Max(0.0, w - minName)
        If nonName > avail AndAlso nonName > 0 Then
            Dim scale = avail / nonName
            Dim scaledSum = 0.0
            For i = 1 To count - 1
                widths(i) = Math.Floor(widths(i) * scale)
                scaledSum += widths(i)
            Next
            nonName = scaledSum
        End If
        widths(0) = Math.Max(0.0, w - nonName)
        Dim x = 0.0
        For i = 0 To count - 1
            result(i) = New Rect(x, 0, widths(i), 0)
            x += widths(i)
        Next
        Return result
    End Function

    Private Function DefaultCustomColumnWidth(spec As ColumnSpec, em As Double) As Double
        Dim saved As Double
        If _customWidths.TryGetValue(spec.FieldId, saved) AndAlso Not Double.IsNaN(saved) AndAlso saved >= 8 Then Return saved
        If Not Double.IsNaN(spec.WidthDips) AndAlso spec.WidthDips >= 8 Then Return spec.WidthDips
        Select Case spec.FieldId.ToLowerInvariant()
            Case StandardColumnProvider.ExtField
                Return Math.Round(em * 4.5)
            Case StandardColumnProvider.SizeField
                Return Math.Round(em * 9.5)
            Case StandardColumnProvider.ModifiedField
                Return DefaultDateColumnWidth()
            Case Else
                Return Math.Round(em * 10)
        End Select
    End Function

    Private Function CustomDragStartWidth(border As Integer) As Double
        Dim cols = CustomColumnRects()
        Dim target = If(border = 1, 1, border - 1)
        If target < 0 OrElse target >= cols.Length Then Return Math.Round(_fontSize * 8)
        Return cols(target).Width
    End Function

    Private Sub DragCustomColumn(mouseX As Double)
        If Not IsCustomColumnsActive Then Return
        Dim count = _activeColumnView.Columns.Count
        If _dragColumn <= 0 OrElse _dragColumn >= count Then Return
        Dim dx = mouseX - _dragStartX
        Dim leftResize = (_dragColumn = 1)
        Dim target = If(leftResize, 1, _dragColumn - 1)
        Dim rawWidth = If(leftResize, _dragStartWidth - dx, _dragStartWidth + dx)
        Dim cols = CustomColumnRects()
        Dim otherW = 0.0
        For i = 1 To count - 1
            If i <> target Then otherW += cols(i).Width
        Next
        Dim maxW = Math.Max(_fontSize * 2, Math.Min(ActualWidth * 0.6, ActualWidth - MinNameWidth(ActualWidth) - otherW))
        Dim fieldId = _activeColumnView.Columns(target).FieldId
        _customWidths(fieldId) = Math.Round(Math.Max(_fontSize * 2, Math.Min(maxW, rawWidth)))
        If _activeColumnView IsNot Nothing Then _activeColumnView.Widths(fieldId) = _customWidths(fieldId)
        _textCache.Clear()
        InvalidateVisual()
    End Sub

    Private Sub AutoFitCustomColumn(border As Integer)
        If Not IsCustomColumnsActive Then Return
        Dim count = _activeColumnView.Columns.Count
        If border <= 0 OrElse border >= count Then Return
        Dim target = If(border = 1, 1, border - 1)
        Dim pad = Math.Round(_fontSize * 0.4)
        Dim ppd = PixelsPerDip
        Dim maxW = Math.Round(_fontSize * 4)
        Dim headerFt = MakeText(ColumnHeaderText(target), _heavy, Brushes.Black, 0, ppd)
        maxW = Math.Max(maxW, Math.Ceiling(headerFt.WidthIncludingTrailingWhitespace) + 2 * pad + 14)
        Dim last = Math.Min(_items.Count - 1, _top + VisibleRows - 1)
        For i = _top To last
            Dim txt = CustomCellText(i, target)
            If String.IsNullOrEmpty(txt) Then Continue For
            Dim ft = MakeText(txt, _regular, Brushes.Black, 0, ppd)
            maxW = Math.Max(maxW, Math.Ceiling(ft.WidthIncludingTrailingWhitespace) + 2 * pad)
        Next
        Dim fieldId = _activeColumnView.Columns(target).FieldId
        _customWidths(fieldId) = maxW
        If _activeColumnView IsNot Nothing Then _activeColumnView.Widths(fieldId) = maxW
        _textCache.Clear()
        InvalidateVisual()
        RaiseEvent CustomViewChanged(Me, EventArgs.Empty)
        RaiseEvent ColumnsChanged(Me, EventArgs.Empty)
    End Sub

    Friend Function CustomCellValue(item As PanelItem, fieldId As String) As ColumnValue
        If item Is Nothing OrElse String.IsNullOrEmpty(fieldId) Then Return ColumnValue.EmptyValue()
        If String.Equals(fieldId, StandardColumnProvider.NameField, StringComparison.OrdinalIgnoreCase) Then
            Return ColumnValue.FromText(If(item.IsParent, "..", ShownName(item, item.DisplayLabel)), item.DisplayLabel)
        End If
        If String.Equals(fieldId, StandardColumnProvider.ExtField, StringComparison.OrdinalIgnoreCase) Then
            If item.IsParent OrElse item.IsFolder OrElse String.IsNullOrEmpty(item.Ext) Then Return ColumnValue.EmptyValue()
            Return ColumnValue.FromText(item.Ext)
        End If
        If String.Equals(fieldId, StandardColumnProvider.SizeField, StringComparison.OrdinalIgnoreCase) Then
            If item.IsParent Then Return ColumnValue.EmptyValue()
            If item.IsFolder Then Return ColumnValue.FromText(item.SizeText(Culture), "")
            Return ColumnValue.FromSize(item.Size, SizeShown(item))
        End If
        If String.Equals(fieldId, StandardColumnProvider.ModifiedField, StringComparison.OrdinalIgnoreCase) Then
            If item.IsParent OrElse item.Modified = DateTime.MinValue Then Return ColumnValue.EmptyValue()
            Return ColumnValue.FromDate(item.Modified, DateShown(item))
        End If
        Dim fieldDef = ColumnValueEvaluator.ResolveFieldDef(_columnRegistry, fieldId)
        Dim canonicalId = If(fieldDef IsNot Nothing, fieldDef.Id, fieldId)
        Dim lookup = CustomColumnValueLookup
        If lookup IsNot Nothing Then
            Dim found = lookup(item, canonicalId)
            If found Is Nothing AndAlso Not String.Equals(canonicalId, fieldId, StringComparison.OrdinalIgnoreCase) Then
                found = lookup(item, fieldId)
            End If
            If found IsNot Nothing Then Return found
        End If
        If _columnRegistry IsNot Nothing Then
            Return _columnRegistry.ResolveSync(canonicalId, "", item, Culture, _options)
        End If
        Return ColumnValue.EmptyValue()
    End Function

    Friend Function CustomCellText(index As Integer, column As Integer) As String
        If Not IsCustomColumnsActive OrElse index < 0 OrElse index >= _items.Count Then Return ""
        If column < 0 OrElse column >= _activeColumnView.Columns.Count Then Return ""
        Dim item = _items(index)
        Dim spec = _activeColumnView.Columns(column)
        If column = 0 AndAlso String.Equals(spec.FieldId, StandardColumnProvider.NameField, StringComparison.OrdinalIgnoreCase) Then
            Dim hasExtCol = _activeColumnView.Columns.Any(Function(c) String.Equals(c.FieldId, StandardColumnProvider.ExtField, StringComparison.OrdinalIgnoreCase))
            Return If(item.IsParent, "..", If(hasExtCol, item.BaseName, item.DisplayLabel))
        End If
        Dim val = CustomCellValue(item, spec.FieldId)
        Return If(val IsNot Nothing AndAlso val.IsAvailable, val.DisplayText, "")
    End Function

    Private Sub RenderCustomColumns(dc As DrawingContext, pad As Double, rowH As Double, headH As Double, ppd As Double, px As Double)
        Dim w = ActualWidth
        Dim h = ActualHeight
        Dim colDefs = _activeColumnView.Columns
        Dim cols = CustomColumnRects()
        Dim headerInk = Paint("header.text", "TextMuted")
        If headH > 0 Then dc.DrawRectangle(Paint("header.surface", "SurfaceSunken"), Nothing, New Rect(0, 0, w, headH))
        For i = 0 To cols.Length - 1
            If headH <= 0 Then
                If i > 0 Then dc.DrawRectangle(Paint("frame", "Border"), Nothing, New Rect(Snap(cols(i).Left, ppd), 0, px, h))
                Continue For
            End If
            Dim label = colDefs(i).DisplayHeader(_columnRegistry, LanguageCode)
            If String.Equals(_customSortFieldId, colDefs(i).FieldId, StringComparison.OrdinalIgnoreCase) Then
                label &= If(_customSortDescending, " ▼", " ▲")
            End If
            Dim ft = MakeText(label, _heavy, headerInk, Math.Max(0, cols(i).Width - 2 * pad), ppd)
            Dim x = If(colDefs(i).Align = ColumnAlign.Right, cols(i).Right - pad - ft.WidthIncludingTrailingWhitespace, cols(i).Left + pad)
            dc.DrawText(ft, New Point(Snap(x, ppd), Snap((headH - ft.Height) / 2, ppd)))
            If i > 0 Then dc.DrawRectangle(Paint("frame", "Border"), Nothing, New Rect(Snap(cols(i).Left, ppd), 0, px, h))
        Next
        If headH > 0 Then dc.DrawRectangle(Paint("frame", "Border"), Nothing, New Rect(0, headH - px, w, px))

        Dim hasExtCol = colDefs.Any(Function(c) String.Equals(c.FieldId, StandardColumnProvider.ExtField, StringComparison.OrdinalIgnoreCase))
        Dim rows = VisibleRows + 1
        Dim last = Math.Min(_items.Count - 1, _top + rows - 1)
        Dim keep As New HashSet(Of PanelItem)()
        Dim barW = Math.Max(2 * px, Math.Round(3 * ppd) / ppd)
        Dim now = DateTime.UtcNow
        For index = _top To last
            Dim item = _items(index)
            keep.Add(item)
            Dim y = headH + (index - _top) * rowH
            Dim onCursor = (index = _cursor AndAlso HasCursorFocus)
            DrawRowBack(dc, New Rect(0, y, w, rowH), index, item, px, barW)

            Dim cached As RowText = Nothing
            If Not (_textCache.TryGetValue(item, cached) AndAlso cached.CustomCells IsNot Nothing AndAlso
                    cached.CustomCells.Length = colDefs.Count AndAlso cached.Marked = item.Marked AndAlso
                    cached.Width = w AndAlso cached.OnCursor = onCursor AndAlso
                    (now - cached.BuiltAtUtc).TotalSeconds < 30) Then
                Dim ink As Brush
                Dim muted As Brush
                If _scheme Is Nothing Then
                    ink = If(item.Marked, _role("Accent"), _role("TextPrimary"))
                    muted = If(item.Marked, _role("Accent"), _role("TextMuted"))
                Else
                    ink = InkBrush(InkRole(item, onCursor))
                    muted = ink
                End If
                Dim face = If(item.IsFolder OrElse (item.Marked AndAlso _scheme IsNot Nothing), _heavy, _regular)
                Dim iconRoom = If(IconSource Is Nothing, 0, IconSize + Math.Round(_fontSize * 0.4)) + Math.Round(3 * ppd) / ppd
                Dim nameInk = If(MarkPlate(item, onCursor), _scheme.Brush("mark.text"), ink)
                Dim cells(colDefs.Count - 1) As FormattedText
                For c = 0 To colDefs.Count - 1
                    Dim spec = colDefs(c)
                    Dim maxW = Math.Max(0, cols(c).Width - 2 * pad - If(c = 0, iconRoom, 0))
                    If c = 0 AndAlso String.Equals(spec.FieldId, StandardColumnProvider.NameField, StringComparison.OrdinalIgnoreCase) Then
                        Dim nameText = If(item.IsParent, "..", ShownName(item, If(hasExtCol, item.BaseName, item.DisplayLabel)))
                        cells(c) = MakeText(nameText, face, nameInk, maxW, ppd)
                    Else
                        Dim val = CustomCellValue(item, spec.FieldId)
                        Dim cellText = If(val IsNot Nothing AndAlso val.IsAvailable, val.DisplayText, "")
                        Dim cellFace = If(String.Equals(spec.FieldId, StandardColumnProvider.SizeField, StringComparison.OrdinalIgnoreCase), face, _regular)
                        Dim cellInk = If(String.Equals(spec.FieldId, StandardColumnProvider.SizeField, StringComparison.OrdinalIgnoreCase), ink, muted)
                        cells(c) = MakeText(cellText, cellFace, cellInk, maxW, ppd)
                    End If
                Next
                cached = New RowText() With {
                    .Name = cells(0),
                    .CustomCells = cells,
                    .Marked = item.Marked,
                    .Width = w,
                    .OnCursor = onCursor,
                    .BuiltAtUtc = now
                }
                _textCache(item) = cached
            End If

            Dim ty = Snap(y + (rowH - cached.CustomCells(0).Height) / 2, ppd)
            Dim nameX = cols(0).Left + pad + barW
            nameX += DrawIcon(dc, item, nameX, y, rowH, ppd)
            If MarkPlate(item, onCursor) Then DrawMarkPlate(dc, Snap(nameX, ppd), y, cached.CustomCells(0).Width, rowH, px)
            dc.DrawText(cached.CustomCells(0), New Point(Snap(nameX, ppd), ty))
            For c = 1 To colDefs.Count - 1
                Dim ft = cached.CustomCells(c)
                If ft Is Nothing OrElse String.IsNullOrEmpty(ft.Text) Then Continue For
                Dim cx = If(colDefs(c).Align = ColumnAlign.Right, cols(c).Right - pad - ft.WidthIncludingTrailingWhitespace, cols(c).Left + pad)
                dc.DrawText(ft, New Point(Snap(cx, ppd), ty))
            Next
        Next
        If _textCache.Count > keep.Count * 3 + 64 Then
            For Each stale In _textCache.Keys.Where(Function(k) Not keep.Contains(k)).ToList()
                _textCache.Remove(stale)
            Next
        End If
    End Sub

    Private NotInheritable Class CustomColumnComparer
        Implements IComparer(Of PanelItem)

        Private Enum SortFieldMode
            Name = 0
            Ext = 1
            Size = 2
            Modified = 3
            Custom = 4
        End Enum

        Private ReadOnly _mode As SortFieldMode
        Private ReadOnly _canonicalFieldId As String
        Private ReadOnly _rawFieldId As String
        Private ReadOnly _hasAliasId As Boolean
        Private ReadOnly _kind As ColumnValueKind
        Private ReadOnly _descending As Boolean
        Private ReadOnly _lookup As Func(Of PanelItem, String, ColumnValue)
        Private ReadOnly _syncProvider As IColumnProvider
        Private ReadOnly _syncFieldName As String
        Private ReadOnly _culture As CultureInfo
        Private ReadOnly _options As LookOptions

        Public Sub New(list As PanelList, fieldId As String, descending As Boolean)
            Dim rawId = If(fieldId, "")
            Dim registry = list.ColumnRegistry
            Dim fieldDef = ColumnValueEvaluator.ResolveFieldDef(registry, rawId)
            _canonicalFieldId = If(fieldDef IsNot Nothing, fieldDef.Id, rawId)
            _rawFieldId = rawId
            _hasAliasId = Not String.Equals(_canonicalFieldId, _rawFieldId, StringComparison.OrdinalIgnoreCase)
            _kind = If(fieldDef IsNot Nothing, fieldDef.Kind, ColumnValueKind.Text)
            _descending = descending

            If String.Equals(_canonicalFieldId, StandardColumnProvider.NameField, StringComparison.OrdinalIgnoreCase) Then
                _mode = SortFieldMode.Name
            ElseIf String.Equals(_canonicalFieldId, StandardColumnProvider.ExtField, StringComparison.OrdinalIgnoreCase) Then
                _mode = SortFieldMode.Ext
            ElseIf String.Equals(_canonicalFieldId, StandardColumnProvider.SizeField, StringComparison.OrdinalIgnoreCase) Then
                _mode = SortFieldMode.Size
            ElseIf String.Equals(_canonicalFieldId, StandardColumnProvider.ModifiedField, StringComparison.OrdinalIgnoreCase) Then
                _mode = SortFieldMode.Modified
            Else
                _mode = SortFieldMode.Custom
                _lookup = list.CustomColumnValueLookup
                _culture = list.Culture
                _options = list.Options
                If registry IsNot Nothing AndAlso fieldDef IsNot Nothing Then
                    Dim provider = registry.FindProviderForField(fieldDef.Id)
                    If provider IsNot Nothing AndAlso Not (provider.IsAsync OrElse fieldDef.IsAsync) Then
                        _syncProvider = provider
                        _syncFieldName = fieldDef.FieldName
                    End If
                End If
            End If
        End Sub

        Public Function Compare(a As PanelItem, b As PanelItem) As Integer Implements IComparer(Of PanelItem).Compare
            If ReferenceEquals(a, b) Then Return 0
            If a.IsParent Then Return -1
            If b.IsParent Then Return 1
            If a.IsFolder <> b.IsFolder Then Return If(a.IsFolder, -1, 1)
            If a.SortGroup <> b.SortGroup Then Return a.SortGroup.CompareTo(b.SortGroup)
            If Not String.IsNullOrEmpty(a.SortKey) OrElse Not String.IsNullOrEmpty(b.SortKey) Then
                Dim keyCmp = StringComparer.OrdinalIgnoreCase.Compare(If(a.SortKey, ""), If(b.SortKey, ""))
                If keyCmp <> 0 Then Return If(_descending AndAlso _mode = SortFieldMode.Name, -keyCmp, keyCmp)
            End If
            Dim folderByName = a.IsFolder AndAlso (_mode = SortFieldMode.Ext OrElse _mode = SortFieldMode.Size)
            Dim result = 0
            If Not folderByName Then
                Select Case _mode
                    Case SortFieldMode.Name
                        ' Ordered by DisplayLabel tie-breakers below.
                    Case SortFieldMode.Size
                        result = a.Size.CompareTo(b.Size)
                    Case SortFieldMode.Modified
                        Dim aMissing = (a.Modified = DateTime.MinValue)
                        Dim bMissing = (b.Modified = DateTime.MinValue)
                        If aMissing OrElse bMissing Then
                            result = If(aMissing AndAlso bMissing, 0, If(aMissing, 1, -1))
                        Else
                            result = a.Modified.CompareTo(b.Modified)
                        End If
                    Case SortFieldMode.Ext
                        Dim aEmpty = String.IsNullOrEmpty(a.Ext)
                        Dim bEmpty = String.IsNullOrEmpty(b.Ext)
                        If aEmpty OrElse bEmpty Then
                            result = If(aEmpty AndAlso bEmpty, 0, If(aEmpty, 1, -1))
                        Else
                            result = StrCmpLogicalW(a.Ext, b.Ext)
                        End If
                    Case SortFieldMode.Custom
                        result = ColumnValue.Compare(ResolveCustomValue(a), ResolveCustomValue(b), _kind)
                End Select
            End If
            If result = 0 Then result = StrCmpLogicalW(a.DisplayLabel, b.DisplayLabel)
            If result = 0 Then result = String.CompareOrdinal(a.DisplayLabel, b.DisplayLabel)
            If result = 0 Then result = String.CompareOrdinal(If(a.RemoteResourceId, ""), If(b.RemoteResourceId, ""))
            If result = 0 Then result = String.CompareOrdinal(a.Name, b.Name)
            Return If(_descending AndAlso Not folderByName, -result, result)
        End Function

        Private Function ResolveCustomValue(item As PanelItem) As ColumnValue
            If _lookup IsNot Nothing Then
                Dim found = _lookup(item, _canonicalFieldId)
                If found Is Nothing AndAlso _hasAliasId Then
                    found = _lookup(item, _rawFieldId)
                End If
                If found IsNot Nothing Then Return found
            End If
            If _syncProvider IsNot Nothing Then
                Try
                    Return If(_syncProvider.ReadValue("", item, _syncFieldName, _culture, _options, CancellationToken.None), ColumnValue.EmptyValue())
                Catch
                    Return ColumnValue.InaccessibleValue()
                End Try
            End If
            Return Nothing
        End Function

        <DllImport("shlwapi.dll", CharSet:=CharSet.Unicode)>
        Private Shared Function StrCmpLogicalW(psz1 As String, psz2 As String) As Integer
        End Function
    End Class

End Class
