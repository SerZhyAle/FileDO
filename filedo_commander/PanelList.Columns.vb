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

    ' Raised after custom column width or sort order changes so the owning view persists them.
    Public Event CustomViewChanged As EventHandler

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
            Return _viewMode = PanelViewMode.CustomColumns AndAlso
                   _activeColumnView IsNot Nothing AndAlso
                   _activeColumnView.Columns.Count > 0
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
        Changed()
    End Sub

    Private Sub SortItemsForCurrentMode()
        If IsCustomColumnsActive Then
            _items.Sort(CreateCustomComparer())
        Else
            _items.Sort(_sort)
        End If
    End Sub

    Private Function CreateCustomComparer() As IComparer(Of PanelItem)
        Dim field = _columnRegistry?.FindField(_customSortFieldId)
        Dim kind = If(field IsNot Nothing, field.Kind, ColumnValueKind.Text)
        Return New CustomColumnComparer(Me, _customSortFieldId, kind, _customSortDescending)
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
        _textCache.Clear()
        If resort AndAlso IsCustomColumnsActive AndAlso
           Not _customSortFieldId.StartsWith("std.", StringComparison.OrdinalIgnoreCase) Then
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
            Return ColumnValue.FromText(If(item.IsParent, "..", ShownName(item, item.Name)), item.Name)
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
            Return If(item.IsParent, "..", If(hasExtCol, item.BaseName, item.Name))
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
                        Dim nameText = If(item.IsParent, "..", ShownName(item, If(hasExtCol, item.BaseName, item.Name)))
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

        Private ReadOnly _list As PanelList
        Private ReadOnly _fieldId As String
        Private ReadOnly _kind As ColumnValueKind
        Private ReadOnly _descending As Boolean

        Public Sub New(list As PanelList, fieldId As String, kind As ColumnValueKind, descending As Boolean)
            _list = list
            _fieldId = fieldId
            _kind = kind
            _descending = descending
        End Sub

        Public Function Compare(a As PanelItem, b As PanelItem) As Integer Implements IComparer(Of PanelItem).Compare
            If ReferenceEquals(a, b) Then Return 0
            If a.IsParent Then Return -1
            If b.IsParent Then Return 1
            If a.IsFolder <> b.IsFolder Then Return If(a.IsFolder, -1, 1)
            Dim folderByName = a.IsFolder AndAlso (String.Equals(_fieldId, StandardColumnProvider.ExtField, StringComparison.OrdinalIgnoreCase) OrElse
                                                   String.Equals(_fieldId, StandardColumnProvider.SizeField, StringComparison.OrdinalIgnoreCase))
            Dim result = 0
            If Not folderByName AndAlso Not String.Equals(_fieldId, StandardColumnProvider.NameField, StringComparison.OrdinalIgnoreCase) Then
                result = ColumnValue.Compare(_list.CustomCellValue(a, _fieldId), _list.CustomCellValue(b, _fieldId), _kind)
            End If
            If result = 0 Then result = StrCmpLogicalW(a.Name, b.Name)
            If result = 0 Then result = String.CompareOrdinal(a.Name, b.Name)
            Return If(_descending AndAlso Not folderByName, -result, result)
        End Function

        <DllImport("shlwapi.dll", CharSet:=CharSet.Unicode)>
        Private Shared Function StrCmpLogicalW(psz1 As String, psz2 As String) As Integer
        End Function
    End Class

End Class
