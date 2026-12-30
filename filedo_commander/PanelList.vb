Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Windows.Automation
Imports System.Windows.Automation.Peers
Imports System.Windows.Controls.Primitives
Imports Sza.UiKit.Host

' The panel's file list (FILEDO-0400): drawn by hand and virtualized - only the rows on screen are
' turned into text, so 100,000 items cost what 40 do. Columns Name, Ext, Size, Date; ".." first;
' folders in a heavier face with <DIR>; the cursor row; marked rows carry a bar at the left edge and a
' different text colour (a cue besides colour); a header that sorts on click. Text is laid out with
' TextFormattingMode.Display at the window's own pixels-per-dip, row heights land on whole device
' pixels, so dense text stays crisp at every display scale. Screen readers get PanelListAutomationPeer.
Partial Public NotInheritable Class PanelList
    Inherits FrameworkElement

    Private _items As List(Of PanelItem) = New List(Of PanelItem)()
    Private _sort As New PanelSort(PanelColumn.Name, False)
    Private _cursor As Integer
    Private _top As Integer
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _textCache As New Dictionary(Of PanelItem, RowText)()
    Private _cachePpd As Double = -1

    Private _regular As Typeface
    Private _heavy As Typeface
    Private _fontSize As Double
    Private _bold As Boolean
    ' FILEDO-0466: the choices of the Look pages; the values here are the shipped ones.
    Private _options As New LookOptions()
    Private _dateCulture As CultureInfo

    Public Property LanguageCode As String
    Public ReadOnly Property Culture As CultureInfo

    ' Raised when Enter (or a double click) opens a folder row, ".." included.
    Public Event OpenRequested As EventHandler(Of PanelItem)
    ' Raised when Enter (or a double click) opens a file row (FILEDO-0402: the window opens it).
    Public Event FileOpenRequested As EventHandler(Of PanelItem)
    ' Raised after the cursor, the marks, the order or the rows change.
    Public Event ListChanged As EventHandler
    ' Raised after standard column sort order changes (SortBy), so PanelView keeps its raw list in sync.
    Public Event SortChanged As EventHandler
    ' Raised after each OnRender with the time it took, for the measured scene.
    Public Event Rendered As EventHandler(Of Double)
    ' Raised when the right mouse button asks for the Explorer menu (FILEDO-0401), with the screen point.
    Public Event ContextMenuRequested As EventHandler(Of Point)
    ' Raised on a long right-button press when RightButtonMarks is enabled (FILEDO-0621), with the screen point.
    Public Event SelectionContextMenuRequested As EventHandler(Of Point)
    Public Event ImagePreviewRequested As Action(Of PanelItem, Point)
    ' Raised after a column border was dragged to a new width (FILEDO-0401).
    Public Event ColumnsChanged As EventHandler

    ' FILEDO-0401: brief view (names only, in several columns) or full view (Name, Ext, Size, Date).
    ' FILEDO-0712: thumbnails view (picture grid with adjustable tile size and caption lines).
    Private _viewMode As PanelViewMode = PanelViewMode.Full
    Private _thumbnailTileSize As Integer = PanelOptions.DefaultThumbnailTileSize
    Private _thumbnailCaptionLines As Integer = PanelOptions.DefaultThumbnailCaptionLines
    ' Widths in DIPs of Ext, Size and Date; NaN = the width that follows the font.
    Private ReadOnly _widths As Double() = {Double.NaN, Double.NaN, Double.NaN}
    ' The icon of a row, or Nothing for no icons (ShellIcons.IconFor through the panel).
    Public Property IconSource As Func(Of PanelItem, ImageSource)
    ' Non-blocking thumbnail lookup for PanelViewMode.Thumbnails (FILEDO-0712).
    Public Property ThumbnailSource As Func(Of PanelItem, Integer, BitmapSource)
    ' Notified when the visible thumbnail slice or target edge changes so off-screen requests drop.
    Public Property ThumbnailViewportChanged As Action(Of IReadOnlyList(Of PanelItem), Integer)
    Private _lastThumbViewportTop As Integer = -1
    Private _lastThumbViewportLast As Integer = -1
    Private _lastThumbViewportEdge As Integer = -1
    Private _lastThumbViewportItems As List(Of PanelItem)
    Private _lastThumbViewportCount As Integer = -1
    ' True: the right mouse button marks (Norton habit); False: it opens the Explorer menu.
    Public Property RightButtonMarks As Boolean = True
    Private _dragColumn As Integer = -1
    Private _dragStartX As Double
    Private _dragStartWidth As Double
    Private _rightLongPressTimer As System.Windows.Threading.DispatcherTimer
    Private _rightLongPressIndex As Integer = -1
    Private _rightLongPressPoint As Point

    Public Sub New(role As Func(Of String, Brush), languageCode As String)
        _role = role
        Me.LanguageCode = languageCode
        Culture = SafeCulture(languageCode)
        Dim family = SystemFonts.MessageFontFamily
        _regular = New Typeface(family, FontStyles.Normal, FontWeights.Normal, FontStretches.Normal)
        _heavy = New Typeface(family, FontStyles.Normal, FontWeights.SemiBold, FontStretches.Normal)
        _fontSize = SystemFonts.MessageFontSize
        _dateCulture = LookOptions.DateCulture(Culture, False)
        Focusable = True
        FocusVisualStyle = Nothing
        ClipToBounds = True
        SnapsToDevicePixels = True
        UseLayoutRounding = True
        TextOptions.SetTextFormattingMode(Me, TextFormattingMode.Display)
        TextOptions.SetTextRenderingMode(Me, TextRenderingMode.ClearType)
        RenderOptions.SetClearTypeHint(Me, ClearTypeHint.Enabled)
        AutomationProperties.SetName(Me, CommanderText.T("list.name", languageCode))
    End Sub

    Private Shared Function SafeCulture(code As String) As CultureInfo
        Try
            Return CultureInfo.GetCultureInfo(code)
        Catch
            Return CultureInfo.InvariantCulture
        End Try
    End Function

    ' ---- data -------------------------------------------------------------------------------------

    ' The status tally depends on membership and marks, independent of order and cursor.
    Private _contentVersion As Long
    Friend ReadOnly Property ContentVersion As Long
        Get
            Return _contentVersion
        End Get
    End Property

    Private Sub ContentChanged()
        _contentVersion += 1
    End Sub

    Public ReadOnly Property Items As IReadOnlyList(Of PanelItem)
        Get
            Return _items
        End Get
    End Property

    Public ReadOnly Property Sort As PanelSort
        Get
            Return _sort
        End Get
    End Property

    Public ReadOnly Property CursorIndex As Integer
        Get
            Return _cursor
        End Get
    End Property

    Public ReadOnly Property TopIndex As Integer
        Get
            Return _top
        End Get
    End Property

    Public ReadOnly Property CursorItem As PanelItem
        Get
            Return If(_cursor >= 0 AndAlso _cursor < _items.Count, _items(_cursor), Nothing)
        End Get
    End Property

    Public ReadOnly Property MarkedCount As Integer
        Get
            Dim n = 0
            For Each item In _items
                If item.Marked Then n += 1
            Next
            Return n
        End Get
    End Property

    ' Shows new rows, sorted by the current order; the cursor goes to the item named cursorName when
    ' given (the folder just left, after ".."), else to the first row.
    Private Sub ResetThumbViewport()
        _lastThumbViewportTop = -1
        _lastThumbViewportLast = -1
        _lastThumbViewportEdge = -1
        _lastThumbViewportItems = Nothing
        _lastThumbViewportCount = -1
    End Sub

    Public Sub SetItems(items As List(Of PanelItem), Optional cursorName As String = Nothing, Optional alreadySorted As Boolean = False)
        _items = If(items, New List(Of PanelItem)())
        ResetThumbViewport()
        If Not alreadySorted OrElse IsCustomColumnsActive Then SortItemsForCurrentMode()
        _textCache.Clear()
        _top = 0
        _cursor = 0
        If cursorName IsNot Nothing Then
            For idx = 0 To _items.Count - 1
                Dim item = _items(idx)
                If String.Equals(item.Name, cursorName, StringComparison.OrdinalIgnoreCase) OrElse
                   ((Not String.IsNullOrEmpty(item.FullPath) OrElse Not String.IsNullOrEmpty(item.RemoteResourceId)) AndAlso
                    String.Equals(item.IdentityKey, cursorName, StringComparison.OrdinalIgnoreCase)) Then
                    _cursor = idx
                    Exit For
                End If
            Next
        End If
        EnsureCursorVisible()
        ContentChanged()
        Changed()
    End Sub

    ' Sorts by a column; the same column again turns the direction. The cursor stays on its item.
    Public Sub SortBy(column As PanelColumn, Optional descending As Boolean? = Nothing)
        Dim desc = If(descending, column = _sort.Column AndAlso Not _sort.Descending)
        Dim keep = CursorItem
        _sort = New PanelSort(column, desc)
        _items = PanelSort.SortList(_items, _sort)
        ResetThumbViewport()
        _textCache.Clear()
        If keep IsNot Nothing Then _cursor = Math.Max(0, _items.IndexOf(keep))
        EnsureCursorVisible()
        RaiseEvent SortChanged(Me, EventArgs.Empty)
        Changed()
    End Sub

    Public Sub ToggleMark(index As Integer)
        If index < 0 OrElse index >= _items.Count Then Return
        Dim item = _items(index)
        If item.IsParent Then Return
        item.Marked = Not item.Marked
        ContentChanged()
        Changed()
    End Sub

    ' ---- group marks (FILEDO-0402) ------------------------------------------------------------------

    Private _lastMarks As HashSet(Of String)

    ' Remembers the marks before a group change, for "restore the last marks" (Gray /).
    Private Sub KeepMarks()
        _lastMarks = New HashSet(Of String)(_items.Where(Function(i) i.Marked).Select(Function(i) i.Name), StringComparer.OrdinalIgnoreCase)
    End Sub

    ' Marks (or unmarks) every row the test accepts; ".." never.
    Public Sub SetMarks(test As Func(Of PanelItem, Boolean), value As Boolean)
        KeepMarks()
        For Each item In _items
            If Not item.IsParent AndAlso test(item) Then item.Marked = value
        Next
        ContentChanged()
        Changed()
    End Sub

    ' Marks exactly the rows the test accepts and unmarks the rest; returns how many are marked.
    Public Function MarkOnly(test As Func(Of PanelItem, Boolean)) As Integer
        KeepMarks()
        For Each item In _items
            item.Marked = Not item.IsParent AndAlso test(item)
        Next
        ContentChanged()
        Changed()
        Return MarkedCount
    End Function

    ' Gray *: files change their mark; folders keep theirs (Total Commander's default).
    Public Sub InvertMarks()
        KeepMarks()
        For Each item In _items
            If Not item.IsParent AndAlso Not item.IsFolder Then item.Marked = Not item.Marked
        Next
        ContentChanged()
        Changed()
    End Sub

    ' Gray /: the marks before the last group change come back.
    Public Sub RestoreMarks()
        If _lastMarks Is Nothing Then Return
        Dim keep = _lastMarks
        KeepMarks()
        For Each item In _items
            item.Marked = Not item.IsParent AndAlso keep.Contains(item.Name)
        Next
        ContentChanged()
        Changed()
    End Sub

    ' Shift+Space (DOS Navigator): marks every row from the nearest marked row above the cursor (or
    ' below it, or the first row) up to the cursor.
    Public Sub MarkToCursor()
        If _cursor < 0 OrElse _cursor >= _items.Count Then Return
        Dim from = -1
        For i = _cursor - 1 To 0 Step -1
            If _items(i).Marked Then
                from = i
                Exit For
            End If
        Next
        If from < 0 Then
            For i = _cursor + 1 To _items.Count - 1
                If _items(i).Marked Then
                    from = i
                    Exit For
                End If
            Next
        End If
        If from < 0 Then from = 0
        KeepMarks()
        For i = Math.Min(from, _cursor) To Math.Max(from, _cursor)
            If Not _items(i).IsParent Then _items(i).Marked = True
        Next
        ContentChanged()
        Changed()
    End Sub

    ' Marks the rows between two indexes, both included (Shift with the page keys).
    Private Sub MarkRange(a As Integer, b As Integer)
        For i = Math.Max(0, Math.Min(a, b)) To Math.Min(_items.Count - 1, Math.Max(a, b))
            If Not _items(i).IsParent Then _items(i).Marked = True
        Next
        ContentChanged()
    End Sub

    ' The first row at or after start whose name matches typed text (PanelView.NameMatches), or -1.
    ' FILEDO-0467: typed text matches any part of a name, not only its start.
    Public Property MatchAnyPart As Boolean

    Public Function FindTyped(text As String, Optional start As Integer = 0) As Integer
        For i = Math.Max(0, start) To _items.Count - 1
            If Not _items(i).IsParent AndAlso (PanelView.NameMatches(_items(i).DisplayLabel, text, MatchAnyPart) OrElse PanelView.NameMatches(_items(i).Name, text, MatchAnyPart)) Then Return i
        Next
        Return -1
    End Function

    Public Property ViewMode As PanelViewMode
        Get
            Return _viewMode
        End Get
        Set(value As PanelViewMode)
            If value = _viewMode Then Return
            _viewMode = value
            ResetThumbViewport()
            _textCache.Clear()
            EnsureCursorVisible()
            Changed()
        End Set
    End Property

    ' Cached default width for the Date column so 12-hour AM/PM and 24-hour stamps fit unclipped
    ' for the active font, weight, culture and DPI (FILEDO-0831).
    Private _defaultDateWidth As Double = Double.NaN
    Private _defaultDatePpd As Double = -1

    Private Shared ReadOnly DateWidthSamples As DateTime() = {
        New DateTime(2028, 12, 28, 0, 58, 0),
        New DateTime(2028, 12, 28, 12, 58, 0),
        New DateTime(2028, 12, 28, 22, 58, 0)
    }

    ' Rebuilds row text and widths when the panel appearance changes.
    Public Sub Redraw()
        _defaultDateWidth = Double.NaN
        _textCache.Clear()
        InvalidateVisual()
    End Sub

    ' ---- look (FILEDO-0403) ------------------------------------------------------------------------

    Private _scheme As PanelScheme
    Private _rules As FileColorRules

    ' The panel scheme the list draws with; Nothing = the window theme's roles (the look before 0403).
    Public Property Scheme As PanelScheme
        Get
            Return _scheme
        End Get
        Set(value As PanelScheme)
            _scheme = value
            Redraw()
        End Set
    End Property

    ' The file colour rules by age and kind; Nothing = no file colours.
    Public Property Rules As FileColorRules
        Get
            Return _rules
        End Get
        Set(value As FileColorRules)
            _rules = value
            Redraw()
        End Set
    End Property

    ' Font size and weight, row height, zebra, folder mark, columns, sizes, dates and the header.
    Public Property Options As LookOptions
        Get
            Return _options
        End Get
        Set(value As LookOptions)
            _options = If(value, New LookOptions())
            _fontSize = LookOptions.FontDips(_options.FontSize)
            _bold = _options.FontBold
            _dateCulture = LookOptions.DateCulture(Culture, _options.ShortYear)
            Dim family = _regular.FontFamily
            _regular = New Typeface(family, FontStyles.Normal, If(_bold, FontWeights.Bold, FontWeights.Normal), FontStretches.Normal)
            _heavy = New Typeface(family, FontStyles.Normal, If(_bold, FontWeights.Bold, FontWeights.SemiBold), FontStretches.Normal)
            ' Large icons are drawn scaled down; at the small size nothing is scaled.
            RenderOptions.SetBitmapScalingMode(Me, If(WantsLargeIcons, BitmapScalingMode.HighQuality, BitmapScalingMode.Unspecified))
            Redraw()
            InvalidateMeasure()
            EnsureCursorVisible()
            Changed()
        End Set
    End Property

    Friend Function SizeShown(item As PanelItem) As String
        If item.IsParent OrElse item.IsFolder Then Return item.SizeText(Culture)
        Return LookOptions.SizeText(item.Size, _options.Sizes, Culture)
    End Function

    Friend Function DateShown(item As PanelItem) As String
        Return item.DateText(_dateCulture)
    End Function

    ' True when the list draws every second row with a second background.
    Friend ReadOnly Property ZebraShown As Boolean
        Get
            If _scheme Is Nothing OrElse _scheme.Id = "high-contrast" Then Return False
            If _options.Zebra = "off" Then Return False
            Return _options.Zebra = "on" OrElse _scheme.Has("alternate")
        End Get
    End Property

    Private Function ZebraBrush() As Brush
        If _scheme.Has("alternate") Then Return _scheme.Brush("alternate")
        Return ThemePalette.FrozenBrush(KitPalette.Blend(_scheme.ColorOf("text"), _scheme.ColorOf("surface"), 0.07))
    End Function

    ' The panel font; its size stays the Windows text size, so it grows with the Windows scale.
    Public Sub SetFontFamily(family As FontFamily)
        If family Is Nothing Then family = SystemFonts.MessageFontFamily
        If _regular.FontFamily Is family Then Return
        _regular = New Typeface(family, FontStyles.Normal, If(_bold, FontWeights.Bold, FontWeights.Normal), FontStretches.Normal)
        _heavy = New Typeface(family, FontStyles.Normal, If(_bold, FontWeights.Bold, FontWeights.SemiBold), FontStretches.Normal)
        Redraw()
        InvalidateMeasure()
        Changed()
    End Sub

    Public ReadOnly Property FontFamilyName As String
        Get
            Return _regular.FontFamily.Source
        End Get
    End Property

    ' A scheme role, or the window theme's role when no scheme is set.
    Private Function Paint(schemeRole As String, themeRole As String) As Brush
        If _scheme IsNot Nothing Then Return _scheme.Brush(schemeRole)
        Return _role(themeRole)
    End Function

    ' The ink role a row's text takes under the scheme (the self-test reads it).
    Friend Function InkRole(item As PanelItem, onCursor As Boolean) As String
        If _scheme Is Nothing Then Return If(item.Marked, "Accent", "TextPrimary")
        Dim bar = onCursor AndAlso Not _scheme.CursorFrame
        If item.Marked Then Return If(onCursor, "mark.cursor", "mark.text")
        If bar Then Return "cursor.text"
        If _rules IsNot Nothing Then
            Dim rule = _rules.Classify(item, DateTime.Now, _scheme, AddressOf CustomCellValue, _columnRegistry)
            If rule IsNot Nothing Then Return rule
        End If
        If (item.Attributes And IO.FileAttributes.Hidden) <> 0 Then Return "hidden"
        Return If(item.IsFolder, "folder", "text")
    End Function

    ' Whether the row's name takes the mark plate (FILEDO-0938); onCursor means the focused cursor.
    Friend Function MarkPlate(item As PanelItem, onCursor As Boolean) As Boolean
        Return _scheme IsNot Nothing AndAlso onCursor AndAlso item.Marked AndAlso _scheme.NeedsMarkPlate
    End Function

    Private Sub DrawMarkPlate(dc As DrawingContext, left As Double, top As Double, textWidth As Double, height As Double, px As Double)
        dc.DrawRectangle(_scheme.Brush("surface"), Nothing, New Rect(left - 2 * px, top + px, textWidth + 4 * px, Math.Max(0, height - 2 * px)))
    End Sub

    ' A scheme role's brush, or the colour a taken-over rule carries in its role.
    Private Function InkBrush(role As String) As Brush
        If Not role.StartsWith(TcColorRules.RolePrefix, StringComparison.Ordinal) Then Return _scheme.Brush(role)
        Dim brush As New SolidColorBrush(CType(ColorConverter.ConvertFromString(role.Substring(TcColorRules.RolePrefix.Length)), Color))
        brush.Freeze()
        Return brush
    End Function

    ' The name a row shows: folder names in capitals or in brackets when the scheme asks.
    Private Function ShownName(item As PanelItem, name As String) As String
        If item.IsParent OrElse Not item.IsFolder OrElse item.IsRemoteDrive Then Return name
        If _scheme IsNot Nothing AndAlso _scheme.FolderCapitals Then name = name.ToUpper(Culture)
        Dim brackets = If(_options.FolderMark = "scheme", _scheme IsNot Nothing AndAlso _scheme.FolderBrackets, _options.FolderMark = "brackets")
        If brackets Then name = "[" & name & "]"
        Return name
    End Function

    ' The remembered widths of Ext, Size and Date (NaN = follows the font).
    Public Function GetColumnWidths() As Double()
        Return CType(_widths.Clone(), Double())
    End Function

    Public Sub SetColumnWidths(widths As Double())
        For i = 0 To 2
            _widths(i) = If(widths Is Nothing OrElse i >= widths.Length, Double.NaN, widths(i))
        Next
        _textCache.Clear()
        Changed()
    End Sub

    ' ---- geometry ---------------------------------------------------------------------------------

    Private ReadOnly Property PixelsPerDip As Double
        Get
            Return VisualTreeHelper.GetDpi(Me).PixelsPerDip
        End Get
    End Property

    ' Row height in DIPs that is a whole number of device pixels at the current scale.
    Public ReadOnly Property RowHeight As Double
        Get
            Dim ppd = PixelsPerDip
            Dim lineDip = _fontSize * _regular.FontFamily.LineSpacing + If(_options.Dense, 0, 2)
            Return Math.Ceiling(lineDip * ppd) / ppd
        End Get
    End Property

    Public Property ThumbnailTileSize As Integer
        Get
            Return _thumbnailTileSize
        End Get
        Set(value As Integer)
            Dim clamped = Math.Max(PanelOptions.MinThumbnailTileSize, Math.Min(PanelOptions.MaxThumbnailTileSize, value))
            If clamped = _thumbnailTileSize Then Return
            _thumbnailTileSize = clamped
            If _viewMode = PanelViewMode.Thumbnails Then
                ResetThumbViewport()
                _textCache.Clear()
                EnsureCursorVisible()
                Changed()
            End If
        End Set
    End Property

    Public Property ThumbnailCaptionLines As Integer
        Get
            Return _thumbnailCaptionLines
        End Get
        Set(value As Integer)
            Dim clamped = Math.Max(PanelOptions.MinThumbnailCaptionLines, Math.Min(PanelOptions.MaxThumbnailCaptionLines, value))
            If clamped = _thumbnailCaptionLines Then Return
            _thumbnailCaptionLines = clamped
            If _viewMode = PanelViewMode.Thumbnails Then
                _textCache.Clear()
                EnsureCursorVisible()
                Changed()
            End If
        End Set
    End Property

    Friend Function ThumbnailMetrics() As ThumbnailTileMetrics
        Dim lineDip = _fontSize * _regular.FontFamily.LineSpacing
        Return New ThumbnailTileMetrics(_thumbnailTileSize, _thumbnailCaptionLines, lineDip, PixelsPerDip)
    End Function

    Public ReadOnly Property ThumbnailColumns As Integer
        Get
            If _viewMode <> PanelViewMode.Thumbnails Then Return 1
            Return ThumbnailMetrics().ColumnsFor(ActualWidth)
        End Get
    End Property

    Public ReadOnly Property HeaderHeight As Double
        Get
            If _viewMode = PanelViewMode.Brief OrElse _viewMode = PanelViewMode.Thumbnails OrElse Not _options.ShowHeader Then Return 0
            Return RowHeight + Math.Ceiling(2 * PixelsPerDip) / PixelsPerDip
        End Get
    End Property

    ' Brief view: how many name columns fit side by side (1 in the full view).
    Public ReadOnly Property BriefColumns As Integer
        Get
            If _viewMode <> PanelViewMode.Brief Then Return 1
            Return Math.Max(1, CInt(Math.Floor(ActualWidth / BriefColumnWidth)))
        End Get
    End Property

    Private ReadOnly Property BriefColumnWidth As Double
        Get
            Dim minW = Math.Round(_fontSize * 15)
            If ActualWidth <= minW Then Return minW
            Dim cols = Math.Max(1, CInt(Math.Floor(ActualWidth / minW)))
            Return Math.Floor(ActualWidth / cols)
        End Get
    End Property

    ' How many rows the panel shows at once (rows times columns in brief and thumbnail views).
    Public ReadOnly Property VisibleCount As Integer
        Get
            If _viewMode = PanelViewMode.Thumbnails Then Return VisibleRows * ThumbnailColumns
            Return VisibleRows * BriefColumns
        End Get
    End Property

    ' 16 up to the Windows text size, then in proportion to the panel font, never above the row (FILEDO-1887).
    Public ReadOnly Property IconSize As Double
        Get
            Dim ppd = PixelsPerDip
            Dim wanted = Math.Max(16.0, 16.0 * _fontSize / SystemFonts.MessageFontSize)
            Return Math.Min(RowHeight - 2 / ppd, Math.Round(wanted * ppd) / ppd)
        End Get
    End Property

    ' True when the rows draw icons above the small size, so the icon source is asked for large ones.
    Friend ReadOnly Property WantsLargeIcons As Boolean
        Get
            Dim ppd = PixelsPerDip
            Return IconSize > Math.Round(16 * ppd) / ppd
        End Get
    End Property

    Public ReadOnly Property VisibleRows As Integer
        Get
            If _viewMode = PanelViewMode.Thumbnails Then
                Return ThumbnailMetrics().VisibleRowsFor(ActualHeight)
            End If
            Dim h = ActualHeight - HeaderHeight
            If h <= 0 Then Return 1
            Return Math.Max(1, CInt(Math.Floor(h / RowHeight)))
        End Get
    End Property

    Friend Function DefaultDateColumnWidth() As Double
        Dim ppd = PixelsPerDip
        If Not Double.IsNaN(_defaultDateWidth) AndAlso _defaultDatePpd = ppd Then Return _defaultDateWidth
        Dim pad = Math.Round(_fontSize * 0.4)
        Dim width = Math.Round(_fontSize * 9.5)
        For Each sample In DateWidthSamples
            Dim ft = MakeText(sample.ToString("g", _dateCulture), _regular, Brushes.Black, 0, ppd)
            width = Math.Max(width, Math.Ceiling(ft.WidthIncludingTrailingWhitespace) + 2 * pad + 2)
        Next
        _defaultDateWidth = width
        _defaultDatePpd = ppd
        Return width
    End Function

    ' Horizontal room inside the Name column used by padding, the mark bar and the icon (matches TextFor).
    Friend Function NameColumnOverhead() As Double
        Dim ppd = PixelsPerDip
        Dim pad = Math.Round(_fontSize * 0.4)
        Dim barW = Math.Max(2 / ppd, Math.Round(3 * ppd) / ppd)
        Dim iconRoom = If(IconSource Is Nothing, 0.0, IconSize + pad)
        Return 2 * pad + barW + iconRoom
    End Function

    ' Minimum Name column width when the panel is tight: room for the icon, padding and ~6 em of text,
    ' capped at 45% of the panel so very narrow views keep the other columns visible (FILEDO-1893).
    Private Function MinNameWidth(panelWidth As Double) As Double
        Return Math.Min(NameColumnOverhead() + _fontSize * 6, Math.Round(panelWidth * 0.45))
    End Function

    ' Column edges: Name takes what the other three leave.
    Friend Function ColumnRects() As Rect()
        If IsCustomColumnsActive Then Return CustomColumnRects()
        Dim w = ActualWidth
        Dim em = _fontSize
        Dim extW = If(Not _options.ExtColumn, 0.0, If(Double.IsNaN(_widths(0)), Math.Round(em * 4.5), _widths(0)))
        Dim sizeW = If(Double.IsNaN(_widths(1)), Math.Round(em * 9.5), _widths(1))
        Dim dateW = If(Double.IsNaN(_widths(2)), DefaultDateColumnWidth(), _widths(2))
        Dim minName = MinNameWidth(w)
        Dim avail = Math.Max(0.0, w - minName)
        Dim nonName = extW + sizeW + dateW
        If nonName > avail AndAlso nonName > 0 Then
            Dim scale = avail / nonName
            extW = Math.Floor(extW * scale)
            sizeW = Math.Floor(sizeW * scale)
            dateW = Math.Floor(dateW * scale)
        End If
        Dim nameW = Math.Max(0.0, w - dateW - sizeW - extW)
        Dim x = 0.0
        Dim result(3) As Rect
        result(0) = New Rect(x, 0, nameW, 0) : x += nameW
        result(1) = New Rect(x, 0, extW, 0) : x += extW
        result(2) = New Rect(x, 0, sizeW, 0) : x += sizeW
        result(3) = New Rect(x, 0, dateW, 0)
        Return result
    End Function

    Public Function ColumnAt(x As Double) As PanelColumn
        Dim cols = ColumnRects()
        For i = cols.Length - 1 To 0 Step -1
            If x >= cols(i).Left Then Return CType(i, PanelColumn)
        Next
        Return PanelColumn.Name
    End Function

    Public Function RowRect(index As Integer) As Rect
        If _viewMode = PanelViewMode.Thumbnails Then
            Return ThumbnailMetrics().TileRect(index, _top, ActualWidth, PixelsPerDip)
        End If
        If _viewMode = PanelViewMode.Brief Then
            Dim rows = VisibleRows
            Dim offset = index - _top
            Dim col = If(offset >= 0, offset \ rows, -1)
            Dim row = If(offset >= 0, offset Mod rows, offset)
            Return New Rect(col * BriefColumnWidth, row * RowHeight, BriefColumnWidth, RowHeight)
        End If
        Return New Rect(0, HeaderHeight + (index - _top) * RowHeight, ActualWidth, RowHeight)
    End Function

    Public Function IsRowVisible(index As Integer) As Boolean
        Return index >= _top AndAlso index < _top + VisibleCount
    End Function

    ' The row under a point of the list, or -1.
    Public Function IndexAt(p As Point) As Integer
        If _viewMode = PanelViewMode.Thumbnails Then
            Return ThumbnailMetrics().IndexAt(p, _top, ActualWidth, ActualHeight, _items.Count)
        End If
        If p.Y < HeaderHeight OrElse p.Y < 0 OrElse p.X < 0 Then Return -1
        Dim row = CInt(Math.Floor((p.Y - HeaderHeight) / RowHeight))
        If row >= VisibleRows Then Return -1
        Dim index = _top + row
        If _viewMode = PanelViewMode.Brief Then
            Dim col = CInt(Math.Floor(p.X / BriefColumnWidth))
            If col >= BriefColumns Then Return -1
            index = _top + col * VisibleRows + row
        End If
        Return If(index < _items.Count, index, -1)
    End Function

    ' ---- movement ---------------------------------------------------------------------------------

    Public Sub MoveCursor(index As Integer)
        If _items.Count = 0 Then Return
        _cursor = Math.Max(0, Math.Min(_items.Count - 1, index))
        EnsureCursorVisible()
        Changed()
    End Sub

    ' The last top index ScrollTo accepts: the view ends on a whole column (brief) or tile row (thumbnails).
    Public ReadOnly Property MaxTopIndex As Integer
        Get
            If _items.Count = 0 Then Return 0
            Dim rows = VisibleRows
            If _viewMode = PanelViewMode.Thumbnails Then
                Dim cols = ThumbnailColumns
                Return Math.Max(0, ((_items.Count - 1) \ cols + 1 - rows) * cols)
            End If
            If _viewMode = PanelViewMode.Brief Then Return Math.Max(0, ((_items.Count - 1) \ rows - BriefColumns + 1) * rows)
            Return Math.Max(0, _items.Count - rows)
        End Get
    End Property

    ' The smallest step ScrollTo can move by: a column (brief), a tile row (thumbnails) or one row.
    Friend ReadOnly Property ScrollStep As Integer
        Get
            If _viewMode = PanelViewMode.Thumbnails Then Return ThumbnailColumns
            If _viewMode = PanelViewMode.Brief Then Return VisibleRows
            Return 1
        End Get
    End Property

    ' Scrolls the view by rows without moving the cursor (wheel, scroll bar, measured scene).
    Public Sub ScrollTo(top As Integer)
        Dim value = Math.Max(0, Math.Min(MaxTopIndex, top))
        value = (value \ ScrollStep) * ScrollStep
        If value = _top Then Return
        _top = value
        Changed()
    End Sub

    Public Sub PageDown()
        MoveCursor(_cursor + VisibleCount - 1)
    End Sub

    Public Sub PageUp()
        MoveCursor(_cursor - (VisibleCount - 1))
    End Sub

    Friend Sub EnsureCursorVisible()
        Dim rows = VisibleRows
        If _viewMode = PanelViewMode.Thumbnails Then
            Dim cols = ThumbnailColumns
            If _items.Count = 0 Then
                _top = 0
                Return
            End If
            Dim cursorRow = _cursor \ cols
            Dim topRow = _top \ cols
            If cursorRow < topRow Then
                topRow = cursorRow
            ElseIf cursorRow >= topRow + rows Then
                topRow = cursorRow - rows + 1
            End If
            Dim totalRows = (_items.Count - 1) \ cols + 1
            Dim lastRow = Math.Max(0, totalRows - rows)
            _top = Math.Max(0, Math.Min(topRow, lastRow)) * cols
            Return
        End If
        If _viewMode = PanelViewMode.Brief Then
            Dim cols = BriefColumns
            Dim cursorCol = _cursor \ rows
            Dim topCol = _top \ rows
            If cursorCol < topCol Then
                topCol = cursorCol
            ElseIf cursorCol >= topCol + cols Then
                topCol = cursorCol - cols + 1
            End If
            Dim lastCol = Math.Max(0, (_items.Count - 1) \ rows - cols + 1)
            _top = Math.Max(0, Math.Min(topCol, lastCol)) * rows
            Return
        End If
        If _cursor < _top Then
            _top = _cursor
        ElseIf _cursor >= _top + rows Then
            _top = _cursor - rows + 1
        End If
        _top = Math.Max(0, Math.Min(_top, Math.Max(0, _items.Count - rows)))
    End Sub

    Private Sub Changed()
        InvalidateVisual()
        RaiseEvent ListChanged(Me, EventArgs.Empty)
    End Sub

    ' The key handling; returns True when the key was used. Public so the self-test drives it.
    Public Function HandleKey(key As Key, modifiers As ModifierKeys) As Boolean
        If modifiers = ModifierKeys.Shift Then Return HandleShiftKey(key)
        If modifiers <> ModifierKeys.None Then Return False
        Select Case key
            Case Key.Up
                MoveCursor(_cursor - If(_viewMode = PanelViewMode.Thumbnails, ThumbnailColumns, 1))
            Case Key.Down
                MoveCursor(_cursor + If(_viewMode = PanelViewMode.Thumbnails, ThumbnailColumns, 1))
            Case Key.Left
                If _viewMode = PanelViewMode.Thumbnails Then
                    MoveCursor(_cursor - 1)
                ElseIf _viewMode = PanelViewMode.Brief Then
                    MoveCursor(_cursor - VisibleRows)
                Else
                    Return False
                End If
            Case Key.Right
                If _viewMode = PanelViewMode.Thumbnails Then
                    MoveCursor(_cursor + 1)
                ElseIf _viewMode = PanelViewMode.Brief Then
                    MoveCursor(_cursor + VisibleRows)
                Else
                    Return False
                End If
            Case Key.PageDown : PageDown()
            Case Key.PageUp : PageUp()
            Case Key.Home : MoveCursor(0)
            Case Key.End : MoveCursor(_items.Count - 1)
            Case Key.Enter
                Dim item = CursorItem
                If item Is Nothing Then Return False
                If item.IsFolder Then
                    RaiseEvent OpenRequested(Me, item)
                Else
                    RaiseEvent FileOpenRequested(Me, item)
                End If
            Case Key.Insert
                ToggleMark(_cursor)
                MoveCursor(_cursor + 1)
            Case Key.Space
                Dim spaced = CursorItem
                ToggleMark(_cursor)
                If SpaceMovesDown Then MoveCursor(_cursor + 1)
                If spaced IsNot Nothing AndAlso spaced.IsFolder AndAlso Not spaced.IsParent Then RaiseEvent FolderSizeRequested(Me, spaced)
            Case Else
                Return False
        End Select
        Return True
    End Function

    ' Shift with a moving key marks what the cursor passes (Total Commander): Shift+Up and Shift+Down
    ' mark the row and move; Shift with the page keys, Home and End mark every row on the way.
    Private Function HandleShiftKey(key As Key) As Boolean
        Dim from = _cursor
        Select Case key
            Case Key.Down, Key.Up
                If _viewMode = PanelViewMode.Thumbnails Then
                    Dim stepCount = If(key = Key.Down, ThumbnailColumns, -ThumbnailColumns)
                    MarkRange(from, from + stepCount)
                    MoveCursor(_cursor + stepCount)
                Else
                    ToggleMark(from)
                    MoveCursor(_cursor + If(key = Key.Down, 1, -1))
                End If
            Case Key.Left, Key.Right
                If _viewMode <> PanelViewMode.Thumbnails Then Return False
                ToggleMark(from)
                MoveCursor(_cursor + If(key = Key.Right, 1, -1))
            Case Key.PageDown : MarkRange(from, from + VisibleCount - 1) : PageDown()
            Case Key.PageUp : MarkRange(from, from - (VisibleCount - 1)) : PageUp()
            Case Key.Home : MarkRange(from, 0) : MoveCursor(0)
            Case Key.End : MarkRange(from, _items.Count - 1) : MoveCursor(_items.Count - 1)
            Case Else
                Return False
        End Select
        Return True
    End Function

    Protected Overrides Sub OnKeyDown(e As KeyEventArgs)
        MyBase.OnKeyDown(e)
        If Not e.Handled AndAlso HandleKey(If(e.Key = Key.System, e.SystemKey, e.Key), Keyboard.Modifiers) Then e.Handled = True
    End Sub

    Protected Overrides Sub OnMouseDown(e As MouseButtonEventArgs)
        MyBase.OnMouseDown(e)
        Focus()
        Dim p = e.GetPosition(Me)
        If p.Y < HeaderHeight Then
            If e.ChangedButton = MouseButton.Left Then
                Dim border = BorderAt(p.X)
                If border >= 0 Then
                    If e.ClickCount = 2 Then
                        AutoFitColumn(border)
                        e.Handled = True
                        Return
                    End If
                    _dragColumn = border
                    _dragStartX = p.X
                    If IsCustomColumnsActive Then
                        _dragStartWidth = CustomDragStartWidth(border)
                    Else
                        Dim leftResize = (border = 1) OrElse (border = 2 AndAlso Not _options.ExtColumn)
                        _dragStartWidth = ColumnRects()(If(leftResize, border, border - 1)).Width
                    End If
                    CaptureMouse()
                ElseIf IsCustomColumnsActive Then
                    SortByCustomColumnAt(p.X)
                Else
                    SortBy(ColumnAt(p.X))
                End If
            End If
            e.Handled = True
            Return
        End If
        Dim index = IndexAt(p)
        If index < 0 Then
            If e.ChangedButton = MouseButton.Right Then
                If Not RightButtonMarks Then
                    If (Keyboard.Modifiers And ModifierKeys.Shift) <> 0 Then
                        RaiseEvent SelectionContextMenuRequested(Me, PointToScreen(p))
                    Else
                        RaiseEvent ContextMenuRequested(Me, PointToScreen(p))
                    End If
                    e.Handled = True
                Else
                    StartRightLongPress(-1, p)
                End If
            End If
            Return
        End If
        If e.ChangedButton = MouseButton.Left AndAlso LeftPress(index, OnIcon(p, index), e.ClickCount) Then
            e.Handled = True
            Return
        End If
        If e.ChangedButton = MouseButton.Left AndAlso HandleLeftModifierClick(index, Keyboard.Modifiers) Then
            e.Handled = True
        ElseIf e.ChangedButton = MouseButton.Left AndAlso e.ClickCount = 2 AndAlso Not SingleClickOpens Then
            MoveCursor(index)
            HandleKey(Key.Enter, ModifierKeys.None)
        ElseIf e.ChangedButton = MouseButton.Right Then
            If RightButtonMarks Then
                ToggleMark(index)
                MoveCursor(index)
                StartRightLongPress(index, p)
                ' FILEDO-0577: holding the button and sweeping over rows gives them the state the first row got.
                If Not _items(index).IsParent Then
                    _rightDragIndex = index
                    _rightDragMark = _items(index).Marked
                    CaptureMouse()
                End If
                If ThumbnailPanelView.IsPictureItem(_items(index)) Then
                    RaiseEvent ImagePreviewRequested(_items(index), PointToScreen(p))
                End If
            Else
                ' The Explorer menu acts on the marked rows, or on the row under the mouse when none is marked.
                If Not _items(index).Marked Then MoveCursor(index)
                If (Keyboard.Modifiers And ModifierKeys.Shift) <> 0 Then
                    RaiseEvent SelectionContextMenuRequested(Me, PointToScreen(p))
                Else
                    RaiseEvent ContextMenuRequested(Me, PointToScreen(p))
                End If
            End If
        Else
            MoveCursor(index)
            If e.ChangedButton = MouseButton.Left AndAlso Not _items(index).IsParent Then
                _pressIndex = index
                _pressPoint = p
            End If
        End If
        e.Handled = True
    End Sub

    ' ---- the mouse choices of the Selection and mouse page (FILEDO-0467) ----

    Public Property SpaceMovesDown As Boolean = True
    Public Property IconClickSelects As Boolean = True
    Public Property SingleClickOpens As Boolean
    ' A folder was marked with Space: the window counts its size.
    Public Event FolderSizeRequested As EventHandler(Of PanelItem)
    Private _clickIndex As Integer = -1

    ' Whether a point is on a row's icon.
    Friend Function OnIcon(p As Point, index As Integer) As Boolean
        If _viewMode = PanelViewMode.Thumbnails OrElse IconSource Is Nothing OrElse index < 0 OrElse index >= _items.Count Then Return False
        Dim x = If(_viewMode = PanelViewMode.Brief, Math.Floor(p.X / BriefColumnWidth) * BriefColumnWidth, 0.0)
        ' A large icon starts further in (its row padding grows with the font): the zone reaches its far edge.
        Dim reach = If(WantsLargeIcons, Math.Round(_fontSize * 0.4) + 3 + IconSize, IconSize + 4)
        Return p.X >= x AndAlso p.X <= x + reach
    End Function

    ' A left press on a row; True when the press marked the row and nothing else is to happen.
    Friend Function LeftPress(index As Integer, onTheIcon As Boolean, clicks As Integer) As Boolean
        _clickIndex = -1
        If index < 0 OrElse index >= _items.Count Then Return False
        If onTheIcon AndAlso IconClickSelects AndAlso Not _items(index).IsParent Then
            MoveCursor(index)
            ToggleMark(index)
            Return True
        End If
        If SingleClickOpens AndAlso clicks = 1 Then _clickIndex = index
        Return False
    End Function

    ' Ctrl+Click toggles the clicked row; Shift+Click marks the range from the cursor to the clicked row.
    Friend Function HandleLeftModifierClick(index As Integer, modifiers As ModifierKeys) As Boolean
        If index < 0 OrElse index >= _items.Count Then Return False
        If (modifiers And ModifierKeys.Control) <> 0 Then
            ToggleMark(index)
            MoveCursor(index)
            Return True
        End If
        If (modifiers And ModifierKeys.Shift) <> 0 Then
            MarkRange(_cursor, index)
            MoveCursor(index)
            Return True
        End If
        Return False
    End Function

    ' With one click to open, the release on the pressed row opens it (a drag does not).
    Friend Sub LeftRelease(index As Integer, modifiers As ModifierKeys)
        Dim pressed = _clickIndex
        _clickIndex = -1
        If pressed < 0 OrElse pressed <> index OrElse modifiers <> ModifierKeys.None Then Return
        MoveCursor(index)
        HandleKey(Key.Enter, ModifierKeys.None)
    End Sub

    ' A row pressed with the left button and dragged past the system distance starts a drag (FILEDO-0404).
    Public Event DragRequested As EventHandler(Of PanelItem)
    Private _pressIndex As Integer = -1
    Private _pressPoint As Point
    ' FILEDO-0577: the row last marked by a right-button sweep (-1: none) and the state the sweep applies.
    Private _rightDragIndex As Integer = -1
    Private _rightDragMark As Boolean

    ' Gives the row under p the sweep's mark state; the row the sweep already handled is left alone.
    Private Sub RightSweep(p As Point)
        Dim index = IndexAt(p)
        If index < 0 OrElse index = _rightDragIndex OrElse index >= _items.Count Then Return
        _rightDragIndex = index
        If Not _items(index).IsParent Then _items(index).Marked = _rightDragMark
        ContentChanged()
        MoveCursor(index)
    End Sub

    ' Ctrl + wheel asks for the next or the previous panel font size (+1 or -1); the window keeps it.
    Public Event FontStepRequested As EventHandler(Of Integer)
    Private _fontWheel As Integer

    ' True when the turn was taken as a font size step: Ctrl held, outside the thumbnail view. A touchpad's
    ' small deltas add up to one step per notch.
    Friend Function WheelTurned(delta As Integer, modifiers As ModifierKeys) As Boolean
        If (modifiers And ModifierKeys.Control) = 0 OrElse _viewMode = PanelViewMode.Thumbnails Then
            _fontWheel = 0
            Return False
        End If
        _fontWheel += delta
        While Math.Abs(_fontWheel) >= Mouse.MouseWheelDeltaForOneLine
            Dim direction = Math.Sign(_fontWheel)
            _fontWheel -= direction * Mouse.MouseWheelDeltaForOneLine
            RaiseEvent FontStepRequested(Me, direction)
        End While
        Return True
    End Function

    Protected Overrides Sub OnMouseWheel(e As MouseWheelEventArgs)
        MyBase.OnMouseWheel(e)
        If WheelTurned(e.Delta, Keyboard.Modifiers) Then
            e.Handled = True
            Return
        End If
        Dim lines = Math.Max(1, SystemParameters.WheelScrollLines)
        If _viewMode = PanelViewMode.Thumbnails Then
            lines = ThumbnailColumns
        ElseIf _viewMode = PanelViewMode.Brief Then
            lines = VisibleRows
        End If
        ScrollTo(_top - Math.Sign(e.Delta) * lines * Math.Max(1, Math.Abs(e.Delta) \ 120))
        e.Handled = True
    End Sub

    ' The header border under x that can be dragged (1 = Name|Ext .. 3 = Size|Date), or -1.
    ' Border 1 widens Ext when dragged left; borders 2 and 3 widen the column on their left.
    Friend Function BorderAt(x As Double) As Integer
        If _viewMode = PanelViewMode.Brief OrElse _viewMode = PanelViewMode.Thumbnails Then Return -1
        Dim cols = ColumnRects()
        Dim grip = Math.Max(3, SystemParameters.ResizeFrameVerticalBorderWidth)
        Dim startBorder = If(IsCustomColumnsActive, 1, If(_options.ExtColumn, 1, 2))
        For i = startBorder To cols.Length - 1
            If Math.Abs(x - cols(i).Left) <= grip Then Return i
        Next
        Return -1
    End Function

    Protected Overrides Sub OnMouseMove(e As MouseEventArgs)
        MyBase.OnMouseMove(e)
        Dim p = e.GetPosition(Me)
        If _dragColumn > 0 AndAlso IsMouseCaptured Then
            If IsCustomColumnsActive Then
                DragCustomColumn(p.X)
                Return
            End If
            Dim dx = p.X - _dragStartX
            Dim leftResize = (_dragColumn = 1) OrElse (_dragColumn = 2 AndAlso Not _options.ExtColumn)
            Dim target = If(leftResize, _dragColumn, _dragColumn - 1)
            Dim width = If(leftResize, _dragStartWidth - dx, _dragStartWidth + dx)
            Dim cols = ColumnRects()
            Dim otherW = cols(1).Width + cols(2).Width + cols(3).Width - cols(target).Width
            Dim maxW = Math.Max(_fontSize * 2, Math.Min(ActualWidth * 0.6, ActualWidth - MinNameWidth(ActualWidth) - otherW))
            _widths(target - 1) = Math.Round(Math.Max(_fontSize * 2, Math.Min(maxW, width)))
            _textCache.Clear()
            InvalidateVisual()
            Return
        End If
        If _rightLongPressTimer IsNot Nothing AndAlso _rightLongPressTimer.IsEnabled Then
            If Math.Abs(p.X - _rightLongPressPoint.X) >= 6 OrElse Math.Abs(p.Y - _rightLongPressPoint.Y) >= 6 Then
                CancelRightLongPress()
            End If
        End If
        If _rightDragIndex >= 0 Then
            If e.RightButton <> MouseButtonState.Pressed Then
                _rightDragIndex = -1
                If _dragColumn <= 0 Then ReleaseMouseCapture()
            Else
                RightSweep(p)
                Return
            End If
        End If
        If _pressIndex >= 0 Then
            If e.LeftButton <> MouseButtonState.Pressed Then
                _pressIndex = -1
            ElseIf Math.Abs(p.X - _pressPoint.X) >= SystemParameters.MinimumHorizontalDragDistance OrElse
                   Math.Abs(p.Y - _pressPoint.Y) >= SystemParameters.MinimumVerticalDragDistance Then
                Dim index = _pressIndex
                _pressIndex = -1
                _clickIndex = -1
                If index < _items.Count Then RaiseEvent DragRequested(Me, _items(index))
                Return
            End If
        End If
        Cursor = If(p.Y < HeaderHeight AndAlso BorderAt(p.X) >= 0, Cursors.SizeWE, Nothing)
    End Sub

    Friend Sub AutoFitColumn(border As Integer)
        If IsCustomColumnsActive Then
            AutoFitCustomColumn(border)
            Return
        End If
        Dim pad = Math.Round(_fontSize * 0.4)
        Dim ppd = PixelsPerDip
        Dim maxW = Math.Round(_fontSize * 4)
        Dim last = Math.Min(_items.Count - 1, _top + VisibleRows - 1)
        For i = _top To last
            Dim item = _items(i)
            Dim txt As String = ""
            If border = 1 AndAlso _options.ExtColumn Then
                txt = item.Ext
            ElseIf border = 2 OrElse (border = 1 AndAlso Not _options.ExtColumn) Then
                txt = SizeShown(item)
            ElseIf border = 3 Then
                txt = DateShown(item)
            End If
            Dim ft = MakeText(txt, _regular, Brushes.Black, 0, ppd)
            maxW = Math.Max(maxW, Math.Ceiling(ft.WidthIncludingTrailingWhitespace) + 2 * pad)
        Next
        If border = 1 AndAlso _options.ExtColumn Then
            _widths(0) = maxW
        ElseIf border = 2 OrElse (border = 1 AndAlso Not _options.ExtColumn) Then
            _widths(1) = maxW
        ElseIf border = 3 Then
            _widths(2) = maxW
        End If
        _textCache.Clear()
        InvalidateVisual()
        RaiseEvent ColumnsChanged(Me, EventArgs.Empty)
    End Sub

    Protected Overrides Sub OnMouseUp(e As MouseButtonEventArgs)
        MyBase.OnMouseUp(e)
        _pressIndex = -1
        If e.ChangedButton = MouseButton.Right Then
            CancelRightLongPress()
            If _rightDragIndex >= 0 Then
                _rightDragIndex = -1
                ReleaseMouseCapture()
            End If
        End If
        If e.ChangedButton = MouseButton.Left Then LeftRelease(IndexAt(e.GetPosition(Me)), Keyboard.Modifiers)
        If _dragColumn > 0 Then
            _dragColumn = -1
            ReleaseMouseCapture()
            If IsCustomColumnsActive Then RaiseEvent CustomViewChanged(Me, EventArgs.Empty)
            RaiseEvent ColumnsChanged(Me, EventArgs.Empty)
            e.Handled = True
        End If
    End Sub

    Private Sub CancelRightLongPress()
        If _rightLongPressTimer IsNot Nothing Then _rightLongPressTimer.Stop()
        _rightLongPressIndex = -1
    End Sub

    Private Sub StartRightLongPress(index As Integer, p As Point)
        CancelRightLongPress()
        _rightLongPressIndex = index
        _rightLongPressPoint = p
        If _rightLongPressTimer Is Nothing Then
            _rightLongPressTimer = New System.Windows.Threading.DispatcherTimer() With {.Interval = TimeSpan.FromMilliseconds(500)}
            AddHandler _rightLongPressTimer.Tick, Sub()
                                                      Dim lpIndex = _rightLongPressIndex
                                                      Dim lpPoint = _rightLongPressPoint
                                                      CancelRightLongPress()
                                                      If _rightDragIndex >= 0 Then
                                                          _rightDragIndex = -1
                                                          ReleaseMouseCapture()
                                                      End If
                                                      If PresentationSource.FromVisual(Me) Is Nothing Then Return
                                                      RaiseEvent SelectionContextMenuRequested(Me, PointToScreen(lpPoint))
                                                  End Sub
        End If
        _rightLongPressTimer.Start()
    End Sub

    Protected Overrides Sub OnRenderSizeChanged(info As SizeChangedInfo)
        MyBase.OnRenderSizeChanged(info)
        EnsureCursorVisible()
        Changed()
    End Sub

    Protected Overrides Sub OnDpiChanged(oldDpi As DpiScale, newDpi As DpiScale)
        MyBase.OnDpiChanged(oldDpi, newDpi)
        _textCache.Clear()
        Changed()
    End Sub

    ' ---- drawing ----------------------------------------------------------------------------------

    Private NotInheritable Class RowText
        Public Name As FormattedText
        Public Ext As FormattedText
        Public Size As FormattedText
        Public [Date] As FormattedText
        Public CustomCells As FormattedText()
        Public BriefName As FormattedText
        Public BriefWidth As Double
        Public Marked As Boolean
        Public OnCursor As Boolean
        Public Width As Double
        Public BuiltAtUtc As DateTime
    End Class

    Private Function MakeText(text As String, face As Typeface, brush As Brush, maxWidth As Double, ppd As Double) As FormattedText
        Dim ft As New FormattedText(If(text, ""), Culture, FlowDirection.LeftToRight, face, _fontSize, brush,
                                    Nothing, TextFormattingMode.Display, ppd)
        ft.MaxLineCount = 1
        ft.Trimming = TextTrimming.CharacterEllipsis
        If maxWidth > 1 Then ft.MaxTextWidth = maxWidth
        Return ft
    End Function

    Private Function TextFor(item As PanelItem, cols As Rect(), pad As Double, ppd As Double, onCursor As Boolean) As RowText
        Dim cached As RowText = Nothing
        Dim now = DateTime.UtcNow
        If _textCache.TryGetValue(item, cached) AndAlso cached.Name IsNot Nothing AndAlso cached.Marked = item.Marked AndAlso cached.Width = ActualWidth AndAlso cached.OnCursor = onCursor AndAlso (now - cached.BuiltAtUtc).TotalSeconds < 30 Then Return cached
        Dim ink As Brush
        Dim muted As Brush
        If _scheme Is Nothing Then
            ink = If(item.Marked, _role("Accent"), _role("TextPrimary"))
            muted = If(item.Marked, _role("Accent"), _role("TextMuted"))
        Else
            ink = InkBrush(InkRole(item, onCursor))
            muted = ink
        End If
        ' Marked rows carry a cue besides colour: the bar at the left edge and, under a scheme, bold text.
        Dim face = If(item.IsFolder OrElse (item.Marked AndAlso _scheme IsNot Nothing), _heavy, _regular)
        Dim row As New RowText() With {.Marked = item.Marked, .Width = ActualWidth, .OnCursor = onCursor, .BuiltAtUtc = now}
        Dim iconRoom = If(IconSource Is Nothing, 0, IconSize + Math.Round(_fontSize * 0.4)) + Math.Round(3 * ppd) / ppd
        Dim nameInk = If(MarkPlate(item, onCursor), _scheme.Brush("mark.text"), ink)
        row.Name = MakeText(If(item.IsParent, "..", ShownName(item, If(_options.ExtColumn, item.BaseName, item.DisplayLabel))), face, nameInk, cols(0).Width - 2 * pad - iconRoom, ppd)
        If _options.ExtColumn Then row.Ext = MakeText(item.Ext, _regular, muted, cols(1).Width - 2 * pad, ppd)
        row.Size = MakeText(SizeShown(item), face, ink, cols(2).Width - 2 * pad, ppd)
        row.Date = MakeText(DateShown(item), _regular, muted, cols(3).Width - 2 * pad, ppd)
        _textCache(item) = row
        Return row
    End Function

    Friend Function CachedRowForTest(item As PanelItem) As Object
        Dim row As RowText = Nothing
        _textCache.TryGetValue(item, row)
        Return row
    End Function

    Friend ReadOnly Property HasCachedDateWidthForTest As Boolean
        Get
            Return Not Double.IsNaN(_defaultDateWidth)
        End Get
    End Property

    Friend Sub RenderForTest()
        Dim dv As New DrawingVisual()
        Using dc = dv.RenderOpen()
            OnRender(dc)
        End Using
    End Sub

    ' FILEDO-0586: the colour lab draws the focused cursor without a shown window.
    Friend Property DrawFocusedForTest As Boolean

    Private ReadOnly Property HasCursorFocus As Boolean
        Get
            Return IsKeyboardFocused OrElse DrawFocusedForTest
        End Get
    End Property

    Protected Overrides Sub OnRender(dc As DrawingContext)
        Dim watch = Stopwatch.StartNew()
        Dim ppd = PixelsPerDip
        If ppd <> _cachePpd Then
            _textCache.Clear()
            _cachePpd = ppd
        End If
        Dim w = ActualWidth
        Dim h = ActualHeight
        dc.DrawRectangle(Paint("surface", "SurfaceRaised"), Nothing, New Rect(0, 0, w, h))

        Dim cols = ColumnRects()
        Dim pad = Math.Round(_fontSize * 0.4)
        Dim rowH = RowHeight
        Dim headH = HeaderHeight
        Dim px = 1 / ppd

        If _viewMode = PanelViewMode.Thumbnails Then
            RenderThumbnails(dc, ppd, px)
            watch.Stop()
            RaiseEvent Rendered(Me, watch.Elapsed.TotalMilliseconds)
            Return
        End If

        If _viewMode = PanelViewMode.Brief Then
            RenderBrief(dc, pad, rowH, ppd, px)
            watch.Stop()
            RaiseEvent Rendered(Me, watch.Elapsed.TotalMilliseconds)
            Return
        End If

        If IsCustomColumnsActive Then
            RenderCustomColumns(dc, pad, rowH, headH, ppd, px)
            watch.Stop()
            RaiseEvent Rendered(Me, watch.Elapsed.TotalMilliseconds)
            Return
        End If

        ' Header with the sort mark on the sorted column.
        If headH > 0 Then dc.DrawRectangle(Paint("header.surface", "SurfaceSunken"), Nothing, New Rect(0, 0, w, headH))
        Dim headerInk = Paint("header.text", "TextMuted")
        For i = 0 To cols.Length - 1
            If i = 1 AndAlso Not _options.ExtColumn Then Continue For
            If headH <= 0 Then
                If i > 0 Then dc.DrawRectangle(Paint("frame", "Border"), Nothing, New Rect(Snap(cols(i).Left, ppd), 0, px, h))
                Continue For
            End If
            Dim label = CommanderText.T(HeaderKeys(i), LanguageCode)
            If CInt(_sort.Column) = i Then label &= If(_sort.Descending, " ▼", " ▲")
            Dim ft = MakeText(label, _heavy, headerInk, cols(i).Width - 2 * pad, ppd)
            Dim x = If(i = 2, cols(i).Right - pad - ft.WidthIncludingTrailingWhitespace, cols(i).Left + pad)
            dc.DrawText(ft, New Point(Snap(x, ppd), Snap((headH - ft.Height) / 2, ppd)))
            If i > 0 Then dc.DrawRectangle(Paint("frame", "Border"), Nothing, New Rect(Snap(cols(i).Left, ppd), 0, px, h))
        Next
        If headH > 0 Then dc.DrawRectangle(Paint("frame", "Border"), Nothing, New Rect(0, headH - px, w, px))

        ' Rows on screen only; the text cache keeps just what was drawn last.
        Dim rows = VisibleRows + 1
        Dim last = Math.Min(_items.Count - 1, _top + rows - 1)
        Dim keep As New HashSet(Of PanelItem)()
        Dim barW = Math.Max(2 * px, Math.Round(3 * ppd) / ppd)
        For index = _top To last
            Dim item = _items(index)
            keep.Add(item)
            Dim y = headH + (index - _top) * rowH
            DrawRowBack(dc, New Rect(0, y, w, rowH), index, item, px, barW)
            Dim t = TextFor(item, cols, pad, ppd, index = _cursor AndAlso HasCursorFocus)
            Dim ty = Snap(y + (rowH - t.Name.Height) / 2, ppd)
            Dim nameX = cols(0).Left + pad + barW
            nameX += DrawIcon(dc, item, nameX, y, rowH, ppd)
            If MarkPlate(item, index = _cursor AndAlso HasCursorFocus) Then DrawMarkPlate(dc, Snap(nameX, ppd), y, t.Name.Width, rowH, px)
            dc.DrawText(t.Name, New Point(Snap(nameX, ppd), ty))
            If _options.ExtColumn AndAlso t.Ext IsNot Nothing Then dc.DrawText(t.Ext, New Point(Snap(cols(1).Left + pad, ppd), ty))
            dc.DrawText(t.Size, New Point(Snap(cols(2).Right - pad - t.Size.WidthIncludingTrailingWhitespace, ppd), ty))
            dc.DrawText(t.Date, New Point(Snap(cols(3).Left + pad, ppd), ty))
        Next
        If _textCache.Count > keep.Count * 3 + 64 Then
            For Each stale In _textCache.Keys.Where(Function(k) Not keep.Contains(k)).ToList()
                _textCache.Remove(stale)
            Next
        End If
        watch.Stop()
        RaiseEvent Rendered(Me, watch.Elapsed.TotalMilliseconds)
    End Sub

    Private _cursorPen As Pen
    Private _cursorPenPx As Double

    Private Function CursorPen(px As Double) As Pen
        Dim accent = _role("Accent")
        If _cursorPen Is Nothing OrElse _cursorPenPx <> px OrElse Not Object.Equals(_cursorPen.Brush, accent) Then
            Dim p As New Pen(accent, px)
            p.Freeze()
            _cursorPen = p
            _cursorPenPx = px
        End If
        Return _cursorPen
    End Function

    ' A row's background: the zebra surface, the cursor (a bar, or a frame under a frame scheme; dotted
    ' when the list is not focused) and the mark bar at the left edge.
    Private Sub DrawRowBack(dc As DrawingContext, r As Rect, index As Integer, item As PanelItem, px As Double, barW As Double)
        If _scheme Is Nothing Then
            If index = _cursor Then
                dc.DrawRectangle(_role("SurfaceSelected"), Nothing, r)
                If HasCursorFocus Then dc.DrawRectangle(Nothing, CursorPen(px), New Rect(r.X + px / 2, r.Y + px / 2, r.Width - px, r.Height - px))
            End If
            If item.Marked Then dc.DrawRectangle(_role("Accent"), Nothing, New Rect(r.X, r.Y, barW, r.Height))
            Return
        End If
        If index Mod 2 = 1 AndAlso ZebraShown Then dc.DrawRectangle(ZebraBrush(), Nothing, r)
        If index = _cursor Then
            Dim frame = New Rect(r.X + px, r.Y + px, Math.Max(0, r.Width - 2 * px), Math.Max(0, r.Height - 2 * px))
            If _scheme.CursorFrame Then
                Dim pen As New Pen(_scheme.Brush("cursor.frame"), 2 * px)
                If Not HasCursorFocus Then pen.DashStyle = DashStyles.Dot
                dc.DrawRectangle(Nothing, pen, frame)
            ElseIf HasCursorFocus Then
                dc.DrawRectangle(_scheme.Brush("cursor.bar"), Nothing, r)
            Else
                ' The other panel keeps a quieter cursor: a dotted frame, the row keeps its own ink.
                dc.DrawRectangle(Nothing, New Pen(_scheme.Brush("cursor.frame"), px) With {.DashStyle = DashStyles.Dot}, frame)
            End If
        End If
        If item.Marked Then dc.DrawRectangle(_scheme.Brush(If(index = _cursor AndAlso HasCursorFocus AndAlso Not _scheme.CursorFrame, "mark.cursor", "mark.text")), Nothing, New Rect(r.X, r.Y, barW, r.Height))
    End Sub

    Protected Overrides Sub OnIsKeyboardFocusedChanged(e As DependencyPropertyChangedEventArgs)
        MyBase.OnIsKeyboardFocusedChanged(e)
        InvalidateVisual()
    End Sub

    ' Draws the row's icon at x when icons are on; returns the room it took (0 without icons).
    Private Function DrawIcon(dc As DrawingContext, item As PanelItem, x As Double, y As Double, rowH As Double, ppd As Double) As Double
        Dim source = IconSource
        If source Is Nothing Then Return 0
        Dim size = IconSize
        Dim icon As ImageSource = Nothing
        Try
            icon = source(item)
        Catch
            icon = Nothing
        End Try
        If icon IsNot Nothing Then
            dc.DrawImage(icon, New Rect(Snap(x, ppd), Snap(y + (rowH - size) / 2, ppd), size, size))
        End If
        Return size + Math.Round(_fontSize * 0.4)
    End Function

    ' Brief view: names only, in as many columns as fit, filled top to bottom then left to right.
    Private Sub RenderBrief(dc As DrawingContext, pad As Double, rowH As Double, ppd As Double, px As Double)
        Dim rows = VisibleRows
        Dim cols = BriefColumns
        Dim colW = BriefColumnWidth
        Dim h = ActualHeight
        Dim last = Math.Min(_items.Count - 1, _top + rows * cols - 1)
        Dim barW = Math.Max(2 * px, Math.Round(3 * ppd) / ppd)
        For c = 1 To cols - 1
            dc.DrawRectangle(Paint("frame", "Border"), Nothing, New Rect(Snap(c * colW, ppd), 0, px, h))
        Next
        Dim now = DateTime.UtcNow
        For index = _top To last
            Dim item = _items(index)
            Dim r = RowRect(index)
            DrawRowBack(dc, r, index, item, px, barW)
            Dim x = r.X + pad + barW
            x += DrawIcon(dc, item, x, r.Y, rowH, ppd)
            Dim maxW = r.Right - x - pad
            Dim onCursor = (index = _cursor AndAlso HasCursorFocus)
            Dim cached As RowText = Nothing
            Dim ft As FormattedText = Nothing
            If _textCache.TryGetValue(item, cached) AndAlso cached.BriefName IsNot Nothing AndAlso cached.BriefWidth = maxW AndAlso cached.Marked = item.Marked AndAlso cached.OnCursor = onCursor AndAlso (now - cached.BuiltAtUtc).TotalSeconds < 30 Then
                ft = cached.BriefName
            Else
                Dim ink = If(_scheme Is Nothing, If(item.Marked, _role("Accent"), _role("TextPrimary")), InkBrush(If(MarkPlate(item, onCursor), "mark.text", InkRole(item, onCursor))))
                Dim face = If(item.IsFolder OrElse (item.Marked AndAlso _scheme IsNot Nothing), _heavy, _regular)
                ft = MakeText(If(item.IsParent, "..", ShownName(item, item.DisplayLabel)), face, ink, maxW, ppd)
                If cached Is Nothing Then cached = New RowText()
                cached.BriefName = ft
                cached.BriefWidth = maxW
                cached.Marked = item.Marked
                cached.OnCursor = onCursor
                cached.BuiltAtUtc = now
                _textCache(item) = cached
            End If
            If MarkPlate(item, onCursor) Then DrawMarkPlate(dc, Snap(x, ppd), r.Y, ft.Width, rowH, px)
            dc.DrawText(ft, New Point(Snap(x, ppd), Snap(r.Y + (rowH - ft.Height) / 2, ppd)))
        Next
    End Sub

    ' Thumbnail grid view (FILEDO-0712): tiles in row-major order, painted with theme role brushes only.
    Private Sub RenderThumbnails(dc As DrawingContext, ppd As Double, px As Double)
        Dim metrics = ThumbnailMetrics()
        Dim cols = metrics.ColumnsFor(ActualWidth)
        Dim visRows = metrics.VisibleRowsFor(ActualHeight) + 1
        Dim last = Math.Min(_items.Count - 1, _top + visRows * cols - 1)
        Dim barW = Math.Max(2 * px, Math.Round(3 * ppd) / ppd)
        Dim borderBrush = Paint("frame", "Border")
        Dim borderPen As New Pen(borderBrush, px)
        borderPen.Freeze()
        Dim imgBoxBack = Paint("header.surface", "SurfaceSunken")
        Dim tileBack = Paint("surface", "SurfaceRaised")
        Dim markBrush = If(_scheme IsNot Nothing, _scheme.Brush("mark.text"), _role("Accent"))
        Dim markCursorBrush = If(_scheme IsNot Nothing, _scheme.Brush("mark.cursor"), _role("Accent"))
        Dim pad = ThumbnailTileMetrics.TilePaddingDip
        Dim thumbSource = ThumbnailSource
        Dim iconSrc = IconSource
        Dim viewportChanged = ThumbnailViewportChanged
        If viewportChanged IsNot Nothing AndAlso
           (_lastThumbViewportTop <> _top OrElse
            _lastThumbViewportLast <> last OrElse
            _lastThumbViewportEdge <> metrics.ImageEdgePixels OrElse
            _lastThumbViewportItems IsNot _items OrElse
            _lastThumbViewportCount <> _items.Count) Then
            _lastThumbViewportTop = _top
            _lastThumbViewportLast = last
            _lastThumbViewportEdge = metrics.ImageEdgePixels
            _lastThumbViewportItems = _items
            _lastThumbViewportCount = _items.Count
            Dim visible As New List(Of PanelItem)(Math.Max(0, last - _top + 1))
            For vIdx = _top To last
                visible.Add(_items(vIdx))
            Next
            viewportChanged(visible, metrics.ImageEdgePixels)
        End If

        For index = _top To last
            Dim item = _items(index)
            Dim r = metrics.TileRect(index, _top, ActualWidth, ppd)
            Dim onCursor = (index = _cursor)
            Dim focusedCursor = onCursor AndAlso HasCursorFocus

            ' Tile background and border.
            Dim back = tileBack
            If onCursor Then
                If _scheme Is Nothing Then
                    back = _role("SurfaceSelected")
                ElseIf Not _scheme.CursorFrame AndAlso focusedCursor Then
                    back = _scheme.Brush("cursor.bar")
                End If
            End If
            dc.DrawRectangle(back, borderPen, r)

            ' Image box inside the tile.
            Dim imgBox As New Rect(Snap(r.X + pad, ppd), Snap(r.Y + pad, ppd), metrics.TileSize, metrics.TileSize)
            dc.DrawRectangle(imgBoxBack, Nothing, imgBox)

            Dim picture As BitmapSource = Nothing
            If thumbSource IsNot Nothing Then
                Try
                    picture = thumbSource(item, metrics.ImageEdgePixels)
                Catch
                    picture = Nothing
                End Try
            End If

            If picture IsNot Nothing AndAlso picture.PixelWidth > 0 AndAlso picture.PixelHeight > 0 Then
                Dim scale = Math.Min(imgBox.Width / picture.PixelWidth, imgBox.Height / picture.PixelHeight)
                Dim drawW = Math.Max(1.0, picture.PixelWidth * scale)
                Dim drawH = Math.Max(1.0, picture.PixelHeight * scale)
                Dim drawX = Snap(imgBox.X + (imgBox.Width - drawW) / 2.0, ppd)
                Dim drawY = Snap(imgBox.Y + (imgBox.Height - drawH) / 2.0, ppd)
                dc.DrawImage(picture, New Rect(drawX, drawY, drawW, drawH))
            Else
                Dim drawnIcon = False
                If iconSrc IsNot Nothing Then
                    Dim icon As ImageSource = Nothing
                    Try
                        icon = iconSrc(item)
                    Catch
                        icon = Nothing
                    End Try
                    If icon IsNot Nothing Then
                        Dim iSize = Math.Min(imgBox.Width * 0.5, 48.0)
                        dc.DrawImage(icon, New Rect(Snap(imgBox.X + (imgBox.Width - iSize) / 2.0, ppd),
                                                    Snap(imgBox.Y + (imgBox.Height - iSize) / 2.0, ppd), iSize, iSize))
                        drawnIcon = True
                    End If
                End If
                If Not drawnIcon Then
                    Dim inset = Math.Max(8.0, imgBox.Width * 0.25)
                    Dim ph As New Rect(Snap(imgBox.X + inset, ppd), Snap(imgBox.Y + inset, ppd),
                                       Math.Max(2.0, imgBox.Width - 2 * inset), Math.Max(2.0, imgBox.Height - 2 * inset))
                    dc.DrawRectangle(Nothing, borderPen, ph)
                End If
            End If

            ' Mark indicator bar (cue besides colour).
            If item.Marked Then
                Dim mb = If(focusedCursor AndAlso _scheme IsNot Nothing AndAlso Not _scheme.CursorFrame, markCursorBrush, markBrush)
                dc.DrawRectangle(mb, Nothing, New Rect(r.X, r.Y, r.Width, barW))
            End If

            ' Cursor frame.
            If onCursor Then
                Dim frameRect = New Rect(r.X + px, r.Y + px, Math.Max(0, r.Width - 2 * px), Math.Max(0, r.Height - 2 * px))
                If _scheme Is Nothing Then
                    If focusedCursor Then dc.DrawRectangle(Nothing, CursorPen(px), frameRect)
                ElseIf _scheme.CursorFrame Then
                    Dim pen As New Pen(_scheme.Brush("cursor.frame"), 2 * px)
                    If Not focusedCursor Then pen.DashStyle = DashStyles.Dot
                    dc.DrawRectangle(Nothing, pen, frameRect)
                ElseIf Not focusedCursor Then
                    dc.DrawRectangle(Nothing, New Pen(_scheme.Brush("cursor.frame"), px) With {.DashStyle = DashStyles.Dot}, frameRect)
                End If
            End If

            ' Configurable caption lines under the image.
            If metrics.CaptionLines > 0 Then
                Dim captions = ThumbnailPanelView.CaptionLinesFor(item, metrics.CaptionLines, SizeShown(item), DateShown(item))
                Dim primaryInk = If(_scheme Is Nothing, If(item.Marked, _role("Accent"), _role("TextPrimary")), InkBrush(InkRole(item, focusedCursor)))
                Dim secondaryInk = If(_scheme Is Nothing, If(item.Marked, _role("Accent"), _role("TextMuted")), primaryInk)
                Dim capX = Snap(r.X + pad, ppd)
                Dim capW = Math.Max(1.0, r.Width - 2 * pad)
                Dim capY = r.Y + pad + metrics.TileSize + ThumbnailTileMetrics.CaptionGapDip
                For lineIdx = 0 To captions.Count - 1
                    Dim face = If(lineIdx = 0 AndAlso (item.IsFolder OrElse (item.Marked AndAlso _scheme IsNot Nothing)), _heavy, _regular)
                    Dim ink = If(lineIdx = 0, primaryInk, secondaryInk)
                    Dim plate = lineIdx = 0 AndAlso MarkPlate(item, focusedCursor)
                    If plate Then ink = _scheme.Brush("mark.text")
                    Dim ft = MakeText(captions(lineIdx), face, ink, capW, ppd)
                    ft.TextAlignment = TextAlignment.Center
                    If plate Then DrawMarkPlate(dc, capX + (capW - ft.Width) / 2, Snap(capY, ppd), ft.Width, metrics.LineHeight, px)
                    dc.DrawText(ft, New Point(capX, Snap(capY + lineIdx * metrics.LineHeight, ppd)))
                Next
            End If
        Next
    End Sub

    Private Shared Function Snap(v As Double, ppd As Double) As Double
        Return Math.Round(v * ppd) / ppd
    End Function

    Friend Shared ReadOnly HeaderKeys As String() = {"col.name", "col.ext", "col.size", "col.date"}

    ' The accessible text of a row: the name, then the other columns, then the marked state.
    Friend Function RowAccessibleName(index As Integer) As String
        If index < 0 OrElse index >= _items.Count Then Return ""
        Dim item = _items(index)
        If item.IsParent Then Return CommanderText.T("row.parent", LanguageCode)
        If item.IsRemoteDrive Then Return item.DisplayLabel & ", " & CommanderText.T(DriveEntry.KindKey(item.RemoteDriveType.Value), LanguageCode)
        Dim kind = CommanderText.T(If(item.IsFolder, "row.folder", "row.file"), LanguageCode)
        Return item.Name & ", " & kind
    End Function

    Friend Function CellText(index As Integer, column As Integer) As String
        If IsCustomColumnsActive Then Return CustomCellText(index, column)
        If index < 0 OrElse index >= _items.Count Then Return ""
        Dim item = _items(index)
        Select Case column
            Case 0 : Return If(item.IsParent, "..", If(_options.ExtColumn, item.BaseName, item.DisplayLabel))
            Case 1 : Return item.Ext
            Case 2 : Return SizeShown(item)
            Case Else : Return DateShown(item)
        End Select
    End Function

    Protected Overrides Function OnCreateAutomationPeer() As AutomationPeer
        Return New PanelListAutomationPeer(Me)
    End Function

End Class
