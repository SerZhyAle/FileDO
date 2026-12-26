Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation
Imports System.Windows.Automation.Peers
Imports System.Windows.Automation.Provider

' The hand-drawn list as a screen reader sees it (FILEDO-0400): a data grid with a header, one row
' peer per item, cells under each row, the cursor row as the selection (and keyboard focus), marked
' rows named as marked. Row peers are made for the rows on screen and the cursor row only, so a
' 100,000-item folder does not make 100,000 peers; GetItem reaches any row on demand.
' A peer outside the tree has no provider (the client gets nothing), so the row GetItem asked for
' stays a child until the next request or a change of the item count (FILEDO-0930).
Public NotInheritable Class PanelListAutomationPeer
    Inherits FrameworkElementAutomationPeer
    Implements IGridProvider, ISelectionProvider, IScrollProvider

    Private ReadOnly _rows As New Dictionary(Of Integer, PanelRowAutomationPeer)()

    Public Sub New(owner As PanelList)
        MyBase.New(owner)
        AddHandler owner.ListChanged, Sub() OnListChanged()
    End Sub

    Friend ReadOnly Property List As PanelList
        Get
            Return DirectCast(Owner, PanelList)
        End Get
    End Property

    Private _lastCursor As Integer = -1
    Private _lastCount As Integer = -1
    ' The row GetItem asked for while it was off screen.
    Private _requested As Integer = -1

    Private Sub OnListChanged()
        If List.Items.Count <> _lastCount Then
            _requested = -1
            _rows.Clear()
            _lastCount = List.Items.Count
            ResetChildrenCache()
            Return
        End If
        ResetChildrenCache()
        If List.CursorIndex <> _lastCursor Then
            _lastCursor = List.CursorIndex
            Dim row = RowPeer(List.CursorIndex)
            If row IsNot Nothing AndAlso AutomationPeer.ListenerExists(AutomationEvents.AutomationFocusChanged) Then
                row.RaiseAutomationEvent(AutomationEvents.AutomationFocusChanged)
            End If
            If row IsNot Nothing AndAlso AutomationPeer.ListenerExists(AutomationEvents.SelectionItemPatternOnElementSelected) Then
                row.RaiseAutomationEvent(AutomationEvents.SelectionItemPatternOnElementSelected)
            End If
        End If
    End Sub

    Friend Function RowPeer(index As Integer) As PanelRowAutomationPeer
        If index < 0 OrElse index >= List.Items.Count Then Return Nothing
        Dim peer As PanelRowAutomationPeer = Nothing
        If Not _rows.TryGetValue(index, peer) Then
            If _rows.Count > 2048 Then _rows.Clear()
            peer = New PanelRowAutomationPeer(Me, index)
            _rows(index) = peer
        End If
        Return peer
    End Function

    Protected Overrides Function GetAutomationControlTypeCore() As AutomationControlType
        Return AutomationControlType.DataGrid
    End Function

    Protected Overrides Function GetClassNameCore() As String
        Return "FileDOCommanderPanelList"
    End Function

    Protected Overrides Function IsKeyboardFocusableCore() As Boolean
        Return True
    End Function

    ' The rows on screen, plus the cursor row and the requested row when they are not on screen.
    Protected Overrides Function GetChildrenCore() As List(Of AutomationPeer)
        Dim result As New List(Of AutomationPeer)()
        Dim last = Math.Min(List.Items.Count - 1, List.TopIndex + List.VisibleCount - 1)
        For i = List.TopIndex To last
            result.Add(RowPeer(i))
        Next
        If List.Items.Count > 0 AndAlso Not List.IsRowVisible(List.CursorIndex) Then result.Add(RowPeer(List.CursorIndex))
        If _requested >= 0 AndAlso _requested < List.Items.Count AndAlso _requested <> List.CursorIndex AndAlso
           Not List.IsRowVisible(_requested) Then result.Add(RowPeer(_requested))
        Return result
    End Function

    Public Overrides Function GetPattern(patternInterface As PatternInterface) As Object
        Select Case patternInterface
            Case PatternInterface.Grid, PatternInterface.Selection, PatternInterface.Scroll
                Return Me
        End Select
        Return MyBase.GetPattern(patternInterface)
    End Function

    ' Grid
    Public ReadOnly Property RowCount As Integer Implements IGridProvider.RowCount
        Get
            Return List.Items.Count
        End Get
    End Property

    Public ReadOnly Property ColumnCount As Integer Implements IGridProvider.ColumnCount
        Get
            Return List.ActiveColumnCount
        End Get
    End Property

    Public Function GetItem(row As Integer, column As Integer) As IRawElementProviderSimple Implements IGridProvider.GetItem
        If column < 0 OrElse column >= ColumnCount Then Throw New ArgumentOutOfRangeException(NameOf(column))
        Dim r = RowPeer(row)
        If r Is Nothing Then Throw New ArgumentOutOfRangeException(NameOf(row))
        Connect(r)
        Return ProviderFromPeer(r.Cell(column))
    End Function

    ' Puts a row and its cells into the peer tree; only GetChildren gives a peer its parent.
    Private Sub Connect(row As PanelRowAutomationPeer)
        If row.GetParent() Is Nothing OrElse Not List.IsRowVisible(row.Index) Then
            _requested = row.Index
            ResetChildrenCache()
            GetChildren()
        End If
        row.GetChildren()
    End Sub

    ' Selection: the cursor row (marks are a second state, named on the row).
    Public ReadOnly Property CanSelectMultiple As Boolean Implements ISelectionProvider.CanSelectMultiple
        Get
            Return False
        End Get
    End Property

    Public ReadOnly Property IsSelectionRequired As Boolean Implements ISelectionProvider.IsSelectionRequired
        Get
            Return List.Items.Count > 0
        End Get
    End Property

    Public Function GetSelection() As IRawElementProviderSimple() Implements ISelectionProvider.GetSelection
        Dim r = RowPeer(List.CursorIndex)
        If r Is Nothing Then Return Array.Empty(Of IRawElementProviderSimple)()
        Return {ProviderFromPeer(r)}
    End Function

    ' Scroll (vertical only, in rows).
    Public ReadOnly Property HorizontalScrollPercent As Double Implements IScrollProvider.HorizontalScrollPercent
        Get
            Return ScrollPatternIdentifiers.NoScroll
        End Get
    End Property

    Public ReadOnly Property VerticalScrollPercent As Double Implements IScrollProvider.VerticalScrollPercent
        Get
            Dim range = List.MaxTopIndex
            If range <= 0 Then Return ScrollPatternIdentifiers.NoScroll
            Return Math.Min(100, 100.0 * List.TopIndex / range)
        End Get
    End Property

    Public ReadOnly Property HorizontalViewSize As Double Implements IScrollProvider.HorizontalViewSize
        Get
            Return 100
        End Get
    End Property

    Public ReadOnly Property VerticalViewSize As Double Implements IScrollProvider.VerticalViewSize
        Get
            If List.Items.Count = 0 Then Return 100
            Return Math.Min(100, 100.0 * List.VisibleCount / List.Items.Count)
        End Get
    End Property

    Public ReadOnly Property HorizontallyScrollable As Boolean Implements IScrollProvider.HorizontallyScrollable
        Get
            Return False
        End Get
    End Property

    Public ReadOnly Property VerticallyScrollable As Boolean Implements IScrollProvider.VerticallyScrollable
        Get
            Return List.MaxTopIndex > 0
        End Get
    End Property

    Public Sub Scroll(horizontalAmount As ScrollAmount, verticalAmount As ScrollAmount) Implements IScrollProvider.Scroll
        Dim page = List.VisibleCount
        Select Case verticalAmount
            Case ScrollAmount.SmallIncrement : List.ScrollTo(List.TopIndex + List.ScrollStep)
            Case ScrollAmount.SmallDecrement : List.ScrollTo(List.TopIndex - List.ScrollStep)
            Case ScrollAmount.LargeIncrement : List.ScrollTo(List.TopIndex + page)
            Case ScrollAmount.LargeDecrement : List.ScrollTo(List.TopIndex - page)
        End Select
    End Sub

    Public Sub SetScrollPercent(horizontalPercent As Double, verticalPercent As Double) Implements IScrollProvider.SetScrollPercent
        If verticalPercent = ScrollPatternIdentifiers.NoScroll Then Return
        List.ScrollTo(CInt(Math.Round(List.MaxTopIndex * verticalPercent / 100)))
    End Sub

End Class

' One row of the panel list.
Public NotInheritable Class PanelRowAutomationPeer
    Inherits AutomationPeer
    Implements ISelectionItemProvider, IScrollItemProvider, IInvokeProvider

    Private ReadOnly _list As PanelListAutomationPeer
    Friend ReadOnly Property Index As Integer
    Private ReadOnly _cells As New List(Of PanelCellAutomationPeer)()

    Public Sub New(list As PanelListAutomationPeer, index As Integer)
        _list = list
        Me.Index = index
    End Sub

    Private ReadOnly Property Panel As PanelList
        Get
            Return _list.List
        End Get
    End Property

    Friend Function Cell(column As Integer) As PanelCellAutomationPeer
        ' A custom column view may show more columns than the four standard headers.
        While _cells.Count <= column
            _cells.Add(New PanelCellAutomationPeer(Me, _cells.Count))
        End While
        Return _cells(column)
    End Function

    Friend ReadOnly Property ListPeer As PanelListAutomationPeer
        Get
            Return _list
        End Get
    End Property

    Public Overrides Function GetPattern(patternInterface As PatternInterface) As Object
        Select Case patternInterface
            Case PatternInterface.SelectionItem, PatternInterface.ScrollItem
                Return Me
            Case PatternInterface.Invoke
                If Index < Panel.Items.Count AndAlso Panel.Items(Index).IsFolder Then Return Me
        End Select
        Return Nothing
    End Function

    Protected Overrides Function GetNameCore() As String
        Dim name = Panel.RowAccessibleName(Index)
        If Index < Panel.Items.Count AndAlso Panel.Items(Index).Marked Then
            name &= ", " & CommanderText.T("row.marked", Panel.LanguageCode)
        End If
        Return name
    End Function

    Protected Overrides Function GetItemStatusCore() As String
        If Index < Panel.Items.Count AndAlso Panel.Items(Index).Marked Then Return CommanderText.T("row.marked", Panel.LanguageCode)
        Return ""
    End Function

    Protected Overrides Function GetAutomationControlTypeCore() As AutomationControlType
        Return AutomationControlType.DataItem
    End Function

    Protected Overrides Function GetChildrenCore() As List(Of AutomationPeer)
        Dim result As New List(Of AutomationPeer)()
        For c = 0 To Panel.ActiveColumnCount - 1
            result.Add(Cell(c))
        Next
        Return result
    End Function

    Protected Overrides Function GetBoundingRectangleCore() As Rect
        If Not Panel.IsRowVisible(Index) OrElse PresentationSource.FromVisual(Panel) Is Nothing Then Return Rect.Empty
        Dim r = Panel.RowRect(Index)
        Dim tl = Panel.PointToScreen(r.TopLeft)
        Dim br = Panel.PointToScreen(r.BottomRight)
        Return New Rect(tl, br)
    End Function

    Protected Overrides Function IsOffscreenCore() As Boolean
        Return Not Panel.IsRowVisible(Index)
    End Function

    Protected Overrides Function GetClickablePointCore() As Point
        Dim r = GetBoundingRectangleCore()
        If r.IsEmpty Then Return New Point(Double.NaN, Double.NaN)
        Return New Point(r.Left + r.Width / 2, r.Top + r.Height / 2)
    End Function

    Protected Overrides Function HasKeyboardFocusCore() As Boolean
        Return Panel.IsKeyboardFocused AndAlso Panel.CursorIndex = Index
    End Function

    Protected Overrides Function IsKeyboardFocusableCore() As Boolean
        Return True
    End Function

    Protected Overrides Sub SetFocusCore()
        Panel.Focus()
        Panel.MoveCursor(Index)
    End Sub

    Protected Overrides Function GetClassNameCore() As String
        Return "FileDOCommanderPanelRow"
    End Function

    Protected Overrides Function GetAcceleratorKeyCore() As String
        Return ""
    End Function

    Protected Overrides Function GetAccessKeyCore() As String
        Return ""
    End Function

    Protected Overrides Function GetAutomationIdCore() As String
        Return "row-" & Index.ToString(Globalization.CultureInfo.InvariantCulture)
    End Function

    Protected Overrides Function GetHelpTextCore() As String
        Return ""
    End Function

    Protected Overrides Function GetLabeledByCore() As AutomationPeer
        Return Nothing
    End Function

    Protected Overrides Function GetOrientationCore() As AutomationOrientation
        Return AutomationOrientation.None
    End Function

    Protected Overrides Function IsContentElementCore() As Boolean
        Return True
    End Function

    Protected Overrides Function IsControlElementCore() As Boolean
        Return True
    End Function

    Protected Overrides Function IsEnabledCore() As Boolean
        Return Panel.IsEnabled
    End Function

    Protected Overrides Function IsPasswordCore() As Boolean
        Return False
    End Function

    Protected Overrides Function IsRequiredForFormCore() As Boolean
        Return False
    End Function

    Protected Overrides Function GetItemTypeCore() As String
        If Index >= Panel.Items.Count Then Return ""
        Dim item = Panel.Items(Index)
        Return CommanderText.T(If(item.IsParent, "row.parent", If(item.IsFolder, "row.folder", "row.file")), Panel.LanguageCode)
    End Function

    Protected Overrides Function GetLocalizedControlTypeCore() As String
        Return CommanderText.T("row.kind", Panel.LanguageCode)
    End Function

    ' SelectionItem: the cursor row is the selected one.
    Public ReadOnly Property IsSelected As Boolean Implements ISelectionItemProvider.IsSelected
        Get
            Return Panel.CursorIndex = Index
        End Get
    End Property

    Public ReadOnly Property SelectionContainer As IRawElementProviderSimple Implements ISelectionItemProvider.SelectionContainer
        Get
            Return ProviderFromPeer(_list)
        End Get
    End Property

    Public Sub [Select]() Implements ISelectionItemProvider.Select
        Panel.MoveCursor(Index)
    End Sub

    Public Sub AddToSelection() Implements ISelectionItemProvider.AddToSelection
        Panel.MoveCursor(Index)
    End Sub

    Public Sub RemoveFromSelection() Implements ISelectionItemProvider.RemoveFromSelection
        Throw New InvalidOperationException("The cursor row cannot be unselected.")
    End Sub

    Public Sub ScrollIntoView() Implements IScrollItemProvider.ScrollIntoView
        Panel.MoveCursor(Index)
    End Sub

    Public Sub Invoke() Implements IInvokeProvider.Invoke
        Panel.MoveCursor(Index)
        Panel.HandleKey(Key.Enter, ModifierKeys.None)
    End Sub

End Class

' One cell of a row: its column's text, with its grid position.
Public NotInheritable Class PanelCellAutomationPeer
    Inherits AutomationPeer
    Implements IGridItemProvider

    Private ReadOnly _row As PanelRowAutomationPeer
    Private ReadOnly _column As Integer

    Public Sub New(row As PanelRowAutomationPeer, column As Integer)
        _row = row
        _column = column
    End Sub

    Private ReadOnly Property Panel As PanelList
        Get
            Return _row.ListPeer.List
        End Get
    End Property

    Public Overrides Function GetPattern(patternInterface As PatternInterface) As Object
        If patternInterface = PatternInterface.GridItem Then Return Me
        Return Nothing
    End Function

    Protected Overrides Function GetNameCore() As String
        Return Panel.CellText(_row.Index, _column)
    End Function

    Protected Overrides Function GetAutomationControlTypeCore() As AutomationControlType
        Return AutomationControlType.Text
    End Function

    Protected Overrides Function GetChildrenCore() As List(Of AutomationPeer)
        Return Nothing
    End Function

    Protected Overrides Function GetBoundingRectangleCore() As Rect
        If Not Panel.IsRowVisible(_row.Index) OrElse PresentationSource.FromVisual(Panel) Is Nothing Then Return Rect.Empty
        Dim rowRect = Panel.RowRect(_row.Index)
        If rowRect.IsEmpty Then Return Rect.Empty
        Dim cellRect As Rect
        If Panel.ViewMode = PanelViewMode.Brief OrElse Panel.ViewMode = PanelViewMode.Thumbnails Then
            cellRect = rowRect
        Else
            Dim cols = Panel.ColumnRects()
            If _column < 0 OrElse _column >= cols.Length Then Return Rect.Empty
            cellRect = New Rect(cols(_column).X, rowRect.Y, cols(_column).Width, rowRect.Height)
        End If
        Dim tl = Panel.PointToScreen(cellRect.TopLeft)
        Dim br = Panel.PointToScreen(cellRect.BottomRight)
        Return New Rect(tl, br)
    End Function

    Protected Overrides Function IsOffscreenCore() As Boolean
        Return Not Panel.IsRowVisible(_row.Index)
    End Function

    Protected Overrides Function GetClickablePointCore() As Point
        Return New Point(Double.NaN, Double.NaN)
    End Function

    Protected Overrides Function HasKeyboardFocusCore() As Boolean
        Return False
    End Function

    Protected Overrides Function IsKeyboardFocusableCore() As Boolean
        Return False
    End Function

    Protected Overrides Sub SetFocusCore()
    End Sub

    Protected Overrides Function GetClassNameCore() As String
        Return "FileDOCommanderPanelCell"
    End Function

    Protected Overrides Function GetAcceleratorKeyCore() As String
        Return ""
    End Function

    Protected Overrides Function GetAccessKeyCore() As String
        Return ""
    End Function

    Protected Overrides Function GetAutomationIdCore() As String
        Return "cell-" & _row.Index.ToString(Globalization.CultureInfo.InvariantCulture) & "-" & _column.ToString(Globalization.CultureInfo.InvariantCulture)
    End Function

    Protected Overrides Function GetHelpTextCore() As String
        Return ""
    End Function

    Protected Overrides Function GetItemStatusCore() As String
        Return ""
    End Function

    Protected Overrides Function GetItemTypeCore() As String
        Return Panel.ColumnHeaderText(_column)
    End Function

    Protected Overrides Function GetLabeledByCore() As AutomationPeer
        Return Nothing
    End Function

    Protected Overrides Function GetOrientationCore() As AutomationOrientation
        Return AutomationOrientation.None
    End Function

    Protected Overrides Function IsContentElementCore() As Boolean
        Return True
    End Function

    Protected Overrides Function IsControlElementCore() As Boolean
        Return True
    End Function

    Protected Overrides Function IsEnabledCore() As Boolean
        Return True
    End Function

    Protected Overrides Function IsPasswordCore() As Boolean
        Return False
    End Function

    Protected Overrides Function IsRequiredForFormCore() As Boolean
        Return False
    End Function

    Protected Overrides Function GetLocalizedControlTypeCore() As String
        Return ""
    End Function

    Public ReadOnly Property Row As Integer Implements IGridItemProvider.Row
        Get
            Return _row.Index
        End Get
    End Property

    Public ReadOnly Property Column As Integer Implements IGridItemProvider.Column
        Get
            Return _column
        End Get
    End Property

    Public ReadOnly Property RowSpan As Integer Implements IGridItemProvider.RowSpan
        Get
            Return 1
        End Get
    End Property

    Public ReadOnly Property ColumnSpan As Integer Implements IGridItemProvider.ColumnSpan
        Get
            Return 1
        End Get
    End Property

    Public ReadOnly Property ContainingGrid As IRawElementProviderSimple Implements IGridItemProvider.ContainingGrid
        Get
            Return ProviderFromPeer(_row.ListPeer)
        End Get
    End Property

End Class
