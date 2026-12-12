Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Automation.Peers
Imports System.Windows.Automation.Provider
Imports System.Windows.Controls
Imports System.Windows.Input
Imports System.Windows.Media
Imports Sza.UiKit.Theme

' Custom accessible WPF control replacing WinForms DiskMapBar (proportionally laid out GPT
' partitions and free extents, keyboard arrow selection, per-segment refusal tooltips, and UIA List/ListItem).
Public NotInheritable Class DiskMapBar
    Inherits FrameworkElement

    Public NotInheritable Class Segment
        Public Property Bounds As Rect
        Public Property IsFree As Boolean
        Public Property Index As Integer
        Public Property Usable As Boolean
    End Class

    Public Const MinSegmentDesign As Double = 14.0

    Public Event SelectionChanged()

    Private ReadOnly _disk As VdDiskInfo
    Private ReadOnly _dict As Dictionary(Of String, String)
    Private _segments As New List(Of Segment)()
    Private _selectedFree As Integer = -1
    Private _hoverIndex As Integer = -1
    Private _shownTip As String = ""
    Private _segmentPeers As List(Of DiskMapSegmentAutomationPeer) = Nothing

    Public ReadOnly Property Disk As VdDiskInfo
        Get
            Return _disk
        End Get
    End Property

    Public Sub New(disk As VdDiskInfo, dictionary As Dictionary(Of String, String))
        _disk = If(disk, New VdDiskInfo())
        _dict = dictionary
        MinHeight = 34.0
        Height = 34.0
        MinWidth = 240.0
        Focusable = _disk.HasUsableFree
        FocusVisualStyle = Nothing
        UseLayoutRounding = True
        SnapsToDevicePixels = True
        Dim accName = Localization.Format(PartitionCommands.T(_dict, "vd_part_map_name_fmt"), _disk.Number)
        AutomationProperties.SetName(Me, accName)
    End Sub

    Public ReadOnly Property SelectedFreeIndex As Integer
        Get
            Return _selectedFree
        End Get
    End Property

    Public ReadOnly Property SelectedExtent As VdExtentInfo
        Get
            If _selectedFree < 0 OrElse _selectedFree >= _disk.Free.Count Then Return Nothing
            Return _disk.Free(_selectedFree)
        End Get
    End Property

    Public Sub ClearSelection()
        If _selectedFree < 0 Then Return
        _selectedFree = -1
        InvalidateVisual()
    End Sub

    Public Function SelectFree(index As Integer) As Boolean
        If index < 0 OrElse index >= _disk.Free.Count OrElse Not _disk.Usable OrElse Not _disk.Free(index).Usable Then
            Return False
        End If
        If _selectedFree <> index Then
            _selectedFree = index
            InvalidateVisual()
            RaiseSelectionEvent(index)
            RaiseEvent SelectionChanged()
        End If
        Return True
    End Function

    Public Function SegmentsSnapshot() As IReadOnlyList(Of Segment)
        EnsureSegments(ActualWidth, ActualHeight)
        Return _segments.AsReadOnly()
    End Function

    Public Shared Function LayoutSegments(d As VdDiskInfo, width As Double, height As Double, minSeg As Double) As List(Of Segment)
        Dim out As New List(Of Segment)()
        If d Is Nothing OrElse width <= 0.0 OrElse height <= 0.0 Then Return out
        Dim items As New List(Of KeyValuePair(Of Long, Segment))()
        Dim lengths As New Dictionary(Of Segment, Long)()
        For i = 0 To d.Partitions.Count - 1
            Dim s As New Segment With {.IsFree = False, .Index = i}
            items.Add(New KeyValuePair(Of Long, Segment)(d.Partitions(i).Offset, s))
            lengths(s) = Math.Max(1L, d.Partitions(i).Length)
        Next
        For i = 0 To d.Free.Count - 1
            Dim s As New Segment With {.IsFree = True, .Index = i, .Usable = d.Usable AndAlso d.Free(i).Usable}
            items.Add(New KeyValuePair(Of Long, Segment)(d.Free(i).Offset, s))
            lengths(s) = Math.Max(1L, d.Free(i).Length)
        Next
        If items.Count = 0 Then Return out
        items.Sort(Function(a, b) a.Key.CompareTo(b.Key))

        Dim n = items.Count
        Dim floor = Math.Max(0.0, Math.Min(minSeg, Math.Floor(width / n)))
        Dim spare = Math.Max(0.0, width - floor * n)
        Dim total As Double = 0.0
        For Each kv In items
            total += lengths(kv.Value)
        Next
        Dim cum As Double = 0.0
        Dim left As Double = 0.0
        For i = 0 To n - 1
            Dim s = items(i).Value
            cum += lengths(s)
            Dim right = If(i = n - 1, width, floor * (i + 1) + Math.Floor(spare * cum / total))
            right = Math.Max(left, Math.Min(right, width))
            s.Bounds = New Rect(left, 0.0, Math.Max(0.0, right - left), height)
            out.Add(s)
            left = right
        Next
        Return out
    End Function

    Public Function TipOf(s As Segment) As String
        If s Is Nothing Then Return ""
        If s.IsFree Then
            Dim f = _disk.Free(s.Index)
            If Not s.Usable Then
                Dim why = If(_disk.Usable, f.Reason, If(_disk.Reason <> "", _disk.Reason, f.Reason))
                Return Localization.Format(PartitionCommands.T(_dict, "vd_part_seg_unusable_fmt"),
                                           DiskStates.SizeText(f.Length),
                                           PartitionCommands.T(_dict, PartitionCommands.ReasonKey(why)))
            End If
            Return Localization.Format(PartitionCommands.T(_dict, "vd_part_seg_free_fmt"),
                                       DiskStates.SizeText(f.Length),
                                       PartitionCommands.Neighbour(_disk, f, True, _dict),
                                       PartitionCommands.Neighbour(_disk, f, False, _dict))
        End If
        Dim p = _disk.Partitions(s.Index)
        Return Localization.Format(PartitionCommands.T(_dict, "vd_part_seg_part_fmt"),
                                   PartitionCommands.PartWord(p, _dict),
                                   PartitionCommands.T(_dict, PartitionCommands.KindKey(p.Kind, p.FileDO)),
                                   DiskStates.SizeText(p.Length))
    End Function

    Private Function ShortCaption(s As Segment) As String
        If s.IsFree Then Return DiskStates.SizeText(_disk.Free(s.Index).Length)
        Return PartitionCommands.PartWord(_disk.Partitions(s.Index), _dict)
    End Function

    Private Sub EnsureSegments(width As Double, height As Double)
        Dim w = If(width > 0.0, width, If(Double.IsNaN(Me.Width) OrElse Me.Width <= 0.0, MinWidth, Me.Width))
        Dim h = If(height > 0.0, height, If(Double.IsNaN(Me.Height) OrElse Me.Height <= 0.0, MinHeight, Me.Height))
        _segments = LayoutSegments(_disk, w, h, MinSegmentDesign)
        _segmentPeers = Nothing
    End Sub

    Protected Overrides Function MeasureOverride(availableSize As Size) As Size
        Dim w = If(Double.IsInfinity(availableSize.Width), 460.0, Math.Max(MinWidth, availableSize.Width))
        Return New Size(w, MinHeight)
    End Function

    Protected Overrides Sub OnRenderSizeChanged(sizeInfo As SizeChangedInfo)
        MyBase.OnRenderSizeChanged(sizeInfo)
        EnsureSegments(sizeInfo.NewSize.Width, sizeInfo.NewSize.Height)
        InvalidateVisual()
    End Sub

    Private Function ThemeBrush(role As String, fallback As Brush) As Brush
        Dim res = TryFindResource(ThemeResources.Key(role))
        Dim b = TryCast(res, Brush)
        Return If(b, fallback)
    End Function

    Protected Overrides Sub OnRender(dc As DrawingContext)
        MyBase.OnRender(dc)
        Dim w = ActualWidth
        Dim h = ActualHeight
        If w <= 0.0 OrElse h <= 0.0 Then Return
        EnsureSegments(w, h)

        Dim surfaceBrush = ThemeBrush("SurfaceRaised", ThemePalette.FallbackBrush("SurfaceRaised"))
        Dim sunkenBrush = ThemeBrush("SurfaceSunken", surfaceBrush)
        Dim windowBrush = ThemeBrush("SurfaceWindow", surfaceBrush)
        Dim hoverBrush = ThemeBrush("ControlHover", surfaceBrush)
        Dim accentBrush = ThemeBrush("Accent", ThemePalette.FallbackBrush("Accent"))
        Dim accentInk = ThemeBrush("AccentInk", ThemePalette.FallbackBrush("AccentInk"))
        Dim textBrush = ThemeBrush("TextPrimary", ThemePalette.FallbackBrush("TextPrimary"))
        Dim disabledBrush = ThemeBrush("TextDisabled", ThemePalette.FallbackBrush("TextDisabled"))
        Dim linkBrush = ThemeBrush("Link", accentBrush)
        Dim borderBrush = ThemeBrush("Border", ThemePalette.FallbackBrush("Border"))
        Dim selectedAltBrush = ThemeBrush("SurfaceSelected", sunkenBrush)

        dc.DrawRectangle(surfaceBrush, Nothing, New Rect(0.0, 0.0, w, h))

        Dim dpi = VisualTreeHelper.GetDpi(Me)
        Dim fontSize = 12.0
        Dim tf As New Typeface(SystemFonts.MessageFontFamily, FontStyles.Normal, FontWeights.Normal, FontStretches.Normal)
        Dim flowDir = If(FlowDirection = FlowDirection.RightToLeft, FlowDirection.RightToLeft, FlowDirection.LeftToRight)

        For i = 0 To _segments.Count - 1
            Dim s = _segments(i)
            Dim r = s.Bounds
            If r.Width <= 0.0 OrElse r.Height <= 0.0 Then Continue For

            Dim fill As Brush
            Dim ink As Brush
            Dim edge As Brush = borderBrush
            If s.IsFree Then
                If Not s.Usable Then
                    fill = windowBrush
                    ink = disabledBrush
                ElseIf s.Index = _selectedFree Then
                    fill = accentBrush
                    ink = accentInk
                    edge = accentBrush
                Else
                    fill = If(i = _hoverIndex, hoverBrush, surfaceBrush)
                    ink = linkBrush
                    edge = accentBrush
                End If
            Else
                fill = If(_disk.Partitions(s.Index).FileDO, selectedAltBrush, sunkenBrush)
                ink = textBrush
            End If

            Dim pen As New Pen(edge, 1.0)
            pen.Freeze()
            Dim drawRect As New Rect(r.X + 0.5, r.Y + 0.5, Math.Max(0.0, r.Width - 1.0), Math.Max(0.0, r.Height - 1.0))
            dc.DrawRectangle(fill, pen, drawRect)

            Dim innerW = r.Width - 6.0
            If innerW > 4.0 Then
                Dim caption = ShortCaption(s)
                Dim ft As New FormattedText(caption, CultureInfo.CurrentUICulture, flowDir, tf, fontSize, ink, Nothing, TextFormattingMode.Display, dpi.PixelsPerDip)
                If ft.Width <= innerW Then
                    Dim tx = r.X + (r.Width - ft.Width) / 2.0
                    Dim ty = r.Y + (r.Height - ft.Height) / 2.0
                    dc.DrawText(ft, New Point(tx, ty))
                End If
            End If
        Next

        If IsKeyboardFocused Then
            Dim selectedSeg = _segments.FirstOrDefault(Function(seg) seg.IsFree AndAlso seg.Index = _selectedFree)
            Dim focusBox = If(selectedSeg Is Nothing, New Rect(0.0, 0.0, w, h), selectedSeg.Bounds)
            If focusBox.Width > 4.0 AndAlso focusBox.Height > 4.0 Then
                Dim focusPen As New Pen(textBrush, 1.0) With {.DashStyle = DashStyles.Dot}
                focusPen.Freeze()
                dc.DrawRectangle(Nothing, focusPen, New Rect(focusBox.X + 2.5, focusBox.Y + 2.5, focusBox.Width - 5.0, focusBox.Height - 5.0))
            End If
        End If
    End Sub

    Private Function HitIndex(pt As Point) As Integer
        For i = 0 To _segments.Count - 1
            If _segments(i).Bounds.Contains(pt) Then Return i
        Next
        Return -1
    End Function

    Protected Overrides Sub OnMouseMove(e As MouseEventArgs)
        MyBase.OnMouseMove(e)
        Dim idx = HitIndex(e.GetPosition(Me))
        If idx <> _hoverIndex Then
            _hoverIndex = idx
            InvalidateVisual()
        End If
        Dim text = If(idx < 0, "", TipOf(_segments(idx)))
        If Not String.Equals(text, _shownTip, StringComparison.Ordinal) Then
            _shownTip = text
            ToolTip = If(text = "", Nothing, text)
        End If
    End Sub

    Protected Overrides Sub OnMouseLeave(e As MouseEventArgs)
        MyBase.OnMouseLeave(e)
        If _hoverIndex >= 0 Then
            _hoverIndex = -1
            InvalidateVisual()
        End If
    End Sub

    Protected Overrides Sub OnMouseLeftButtonDown(e As MouseButtonEventArgs)
        MyBase.OnMouseLeftButtonDown(e)
        Dim idx = HitIndex(e.GetPosition(Me))
        If idx < 0 Then Return
        Dim s = _segments(idx)
        If s.IsFree AndAlso s.Usable Then
            Focus()
            SelectFree(s.Index)
            e.Handled = True
        End If
    End Sub

    Protected Overrides Sub OnGotKeyboardFocus(e As KeyboardFocusChangedEventArgs)
        MyBase.OnGotKeyboardFocus(e)
        InvalidateVisual()
    End Sub

    Protected Overrides Sub OnLostKeyboardFocus(e As KeyboardFocusChangedEventArgs)
        MyBase.OnLostKeyboardFocus(e)
        InvalidateVisual()
    End Sub

    Protected Overrides Sub OnKeyDown(e As KeyEventArgs)
        MyBase.OnKeyDown(e)
        If HandleNavigationKey(e.Key) Then
            e.Handled = True
        End If
    End Sub

    ' Exposed as Friend so Phase2Harness can test exact keyboard arrow/home/end/space behavior directly.
    Public Function HandleNavigationKey(key As Key) As Boolean
        Dim usable = Enumerable.Range(0, _disk.Free.Count).Where(Function(i) _disk.Usable AndAlso _disk.Free(i).Usable).ToList()
        If usable.Count = 0 Then Return False
        Dim at = usable.IndexOf(_selectedFree)
        Select Case key
            Case Key.Right
                SelectFree(usable(If(at < 0, 0, Math.Min(usable.Count - 1, at + 1))))
                Return True
            Case Key.Left
                SelectFree(usable(If(at < 0, 0, Math.Max(0, at - 1))))
                Return True
            Case Key.Home
                SelectFree(usable(0))
                Return True
            Case Key.End
                SelectFree(usable(usable.Count - 1))
                Return True
            Case Key.Space, Key.Return
                If at < 0 Then SelectFree(usable(0))
                Return True
        End Select
        Return False
    End Function

    Friend Function EnsureSegmentPeers() As List(Of DiskMapSegmentAutomationPeer)
        EnsureSegments(ActualWidth, ActualHeight)
        If _segmentPeers Is Nothing Then
            _segmentPeers = New List(Of DiskMapSegmentAutomationPeer)(_segments.Count)
            For i = 0 To _segments.Count - 1
                _segmentPeers.Add(New DiskMapSegmentAutomationPeer(Me, _segments(i), i))
            Next
        End If
        Return _segmentPeers
    End Function

    Private Sub RaiseSelectionEvent(freeIndex As Integer)
        If Not AutomationPeer.ListenerExists(AutomationEvents.SelectionItemPatternOnElementSelected) Then Return
        Dim peers = EnsureSegmentPeers()
        Dim target = peers.FirstOrDefault(Function(p) p.Segment.IsFree AndAlso p.Segment.Index = freeIndex)
        target?.RaiseAutomationEvent(AutomationEvents.SelectionItemPatternOnElementSelected)
    End Sub

    Protected Overrides Function OnCreateAutomationPeer() As AutomationPeer
        Return New DiskMapBarAutomationPeer(Me)
    End Function

End Class

Public NotInheritable Class DiskMapBarAutomationPeer
    Inherits FrameworkElementAutomationPeer
    Implements ISelectionProvider

    Private ReadOnly _bar As DiskMapBar

    Public Sub New(owner As DiskMapBar)
        MyBase.New(owner)
        _bar = owner
    End Sub

    Protected Overrides Function GetClassNameCore() As String
        Return "DiskMapBar"
    End Function

    Protected Overrides Function GetAutomationControlTypeCore() As AutomationControlType
        Return AutomationControlType.List
    End Function

    Protected Overrides Function GetNameCore() As String
        Dim n = AutomationProperties.GetName(_bar)
        If Not String.IsNullOrWhiteSpace(n) Then Return n
        Return "Disk map"
    End Function

    Protected Overrides Function GetChildrenCore() As List(Of AutomationPeer)
        Dim list As New List(Of AutomationPeer)()
        For Each p In _bar.EnsureSegmentPeers()
            list.Add(p)
        Next
        Return list
    End Function

    Public Overrides Function GetPattern(patternInterface As PatternInterface) As Object
        If patternInterface = PatternInterface.Selection Then Return Me
        Return MyBase.GetPattern(patternInterface)
    End Function

    Public ReadOnly Property CanSelectMultiple As Boolean Implements ISelectionProvider.CanSelectMultiple
        Get
            Return False
        End Get
    End Property

    Public ReadOnly Property IsSelectionRequired As Boolean Implements ISelectionProvider.IsSelectionRequired
        Get
            Return False
        End Get
    End Property

    Public Function GetSelection() As IRawElementProviderSimple() Implements ISelectionProvider.GetSelection
        Dim idx = _bar.SelectedFreeIndex
        If idx < 0 Then Return Array.Empty(Of IRawElementProviderSimple)()
        Dim p = _bar.EnsureSegmentPeers().FirstOrDefault(Function(x) x.Segment.IsFree AndAlso x.Segment.Index = idx)
        If p Is Nothing Then Return Array.Empty(Of IRawElementProviderSimple)()
        Return {ProviderFromPeer(p)}
    End Function

End Class

Public NotInheritable Class DiskMapSegmentAutomationPeer
    Inherits AutomationPeer
    Implements ISelectionItemProvider

    Private ReadOnly _bar As DiskMapBar
    Private ReadOnly _segment As DiskMapBar.Segment
    Private ReadOnly _orderIndex As Integer

    Public Sub New(bar As DiskMapBar, segment As DiskMapBar.Segment, orderIndex As Integer)
        _bar = bar
        _segment = segment
        _orderIndex = orderIndex
    End Sub

    Public ReadOnly Property Segment As DiskMapBar.Segment
        Get
            Return _segment
        End Get
    End Property

    Protected Overrides Function GetClassNameCore() As String
        Return "DiskMapSegment"
    End Function

    Protected Overrides Function GetAutomationControlTypeCore() As AutomationControlType
        Return AutomationControlType.ListItem
    End Function

    Protected Overrides Function GetNameCore() As String
        Return _bar.TipOf(_segment)
    End Function

    Protected Overrides Function GetAutomationIdCore() As String
        Return If(_segment.IsFree, "free-" & _segment.Index.ToString(CultureInfo.InvariantCulture), "part-" & _segment.Index.ToString(CultureInfo.InvariantCulture))
    End Function

    Protected Overrides Function IsEnabledCore() As Boolean
        Return _segment.IsFree AndAlso _segment.Usable
    End Function

    Protected Overrides Function IsKeyboardFocusableCore() As Boolean
        Return _segment.IsFree AndAlso _segment.Usable
    End Function

    Protected Overrides Function HasKeyboardFocusCore() As Boolean
        Return _bar.IsKeyboardFocused AndAlso _segment.IsFree AndAlso _segment.Index = _bar.SelectedFreeIndex
    End Function

    Protected Overrides Function IsOffscreenCore() As Boolean
        Return _segment.Bounds.Width <= 0.0 OrElse _segment.Bounds.Height <= 0.0
    End Function

    Protected Overrides Function GetBoundingRectangleCore() As Rect
        Try
            If PresentationSource.FromVisual(_bar) IsNot Nothing Then
                Dim tl = _bar.PointToScreen(New Point(_segment.Bounds.Left, _segment.Bounds.Top))
                Dim br = _bar.PointToScreen(New Point(_segment.Bounds.Right, _segment.Bounds.Bottom))
                Return New Rect(tl, br)
            End If
        Catch
        End Try
        Return _segment.Bounds
    End Function

    Protected Overrides Function GetClickablePointCore() As Point
        Dim r = GetBoundingRectangleCore()
        Return New Point(r.Left + r.Width / 2.0, r.Top + r.Height / 2.0)
    End Function

    Protected Overrides Function GetChildrenCore() As List(Of AutomationPeer)
        Return New List(Of AutomationPeer)()
    End Function

    Protected Overrides Function GetAcceleratorKeyCore() As String
        Return ""
    End Function

    Protected Overrides Function GetAccessKeyCore() As String
        Return ""
    End Function

    Protected Overrides Function GetLabeledByCore() As AutomationPeer
        Return Nothing
    End Function

    Protected Overrides Function IsPasswordCore() As Boolean
        Return False
    End Function

    Protected Overrides Function IsRequiredForFormCore() As Boolean
        Return False
    End Function

    Protected Overrides Function IsContentElementCore() As Boolean
        Return True
    End Function

    Protected Overrides Function IsControlElementCore() As Boolean
        Return True
    End Function

    Protected Overrides Function GetItemStatusCore() As String
        Return If(_segment.IsFree, If(_segment.Usable, "usable-free", "unusable-free"), "partition")
    End Function

    Protected Overrides Function GetItemTypeCore() As String
        Return If(_segment.IsFree, "FreeExtent", "Partition")
    End Function

    Protected Overrides Function GetOrientationCore() As AutomationOrientation
        Return AutomationOrientation.Horizontal
    End Function

    Protected Overrides Function GetPositionInSetCore() As Integer
        Return _orderIndex + 1
    End Function

    Protected Overrides Function GetSizeOfSetCore() As Integer
        Return _bar.EnsureSegmentPeers().Count
    End Function

    Protected Overrides Function GetHelpTextCore() As String
        Return _bar.TipOf(_segment)
    End Function

    Protected Overrides Sub SetFocusCore()
        If _segment.IsFree AndAlso _segment.Usable Then
            _bar.Focus()
            _bar.SelectFree(_segment.Index)
        End If
    End Sub

    Public Overrides Function GetPattern(patternInterface As PatternInterface) As Object
        If patternInterface = PatternInterface.SelectionItem Then Return Me
        Return Nothing
    End Function

    Public ReadOnly Property IsSelected As Boolean Implements ISelectionItemProvider.IsSelected
        Get
            Return _segment.IsFree AndAlso _segment.Index = _bar.SelectedFreeIndex
        End Get
    End Property

    Public ReadOnly Property SelectionContainer As IRawElementProviderSimple Implements ISelectionItemProvider.SelectionContainer
        Get
            Dim parent = UIElementAutomationPeer.FromElement(_bar)
            Return If(parent Is Nothing, Nothing, ProviderFromPeer(parent))
        End Get
    End Property

    Public Sub AddToSelection() Implements ISelectionItemProvider.AddToSelection
        [Select]()
    End Sub

    Public Sub RemoveFromSelection() Implements ISelectionItemProvider.RemoveFromSelection
        If IsSelected Then _bar.ClearSelection()
    End Sub

    Public Sub [Select]() Implements ISelectionItemProvider.Select
        If Not (_segment.IsFree AndAlso _segment.Usable) Then
            Throw New ElementNotEnabledException()
        End If
        _bar.SelectFree(_segment.Index)
    End Sub

End Class
