Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Controls.Primitives
Imports System.Windows.Documents
Imports System.Windows.Input

' Editing the bars on screen (FILEDO-0431, FILEDO-1622). A program, script, shortcut, .bar file, folder
' or FileDO command dropped onto a bar becomes a button at once (with a visual insertion marker); files
' dropped onto a button's center (without Shift) run it on them; the command list pins any action to a
' chosen bar; a button is moved by dragging it or by Ctrl+arrows, and removed by dragging it off the bars
' or by Delete; a right-click opens an in-place context menu for quick edits and top-bar management. A
' button with run mode Background or Queue hands the whole selection to the job host as one job.
Partial Public NotInheritable Class CommanderWindow

    Private Const BarItemFormat As String = "FileDO.Commander.BarItem"
    Private _barDragStart As Point?
    Private _barDragDropped As Boolean
    Private _barDragCancelled As Boolean
    Private _dropAdorner As BarDropMarkerAdorner
    Private _dropMarkerPanel As Panel
    Private _dropMarkerVisible As Boolean
    Private _dropMarkerIndex As Integer = -1

    Private NotInheritable Class BarDropMarkerAdorner
        Inherits Adorner

        Private _slot As BarDropSlot
        Private _vertical As Boolean
        Private _brush As Brush

        Public Sub New(adorned As UIElement, slot As BarDropSlot, vertical As Boolean, brush As Brush)
            MyBase.New(adorned)
            IsHitTestVisible = False
            _slot = slot
            _vertical = vertical
            _brush = brush
        End Sub

        Public Sub Update(slot As BarDropSlot, vertical As Boolean, brush As Brush)
            _slot = slot
            _vertical = vertical
            _brush = brush
            InvalidateVisual()
        End Sub

        Protected Overrides Sub OnRender(dc As DrawingContext)
            MyBase.OnRender(dc)
            If _slot Is Nothing OrElse _brush Is Nothing Then Return
            Dim startCross = _slot.CrossStart
            Dim endCross = Math.Max(startCross + 16.0, _slot.CrossEnd)
            Dim axis = _slot.MarkerAxis
            Dim pen As New Pen(_brush, 3.0)
            Dim tickPen As New Pen(_brush, 2.0)
            If _vertical Then
                dc.DrawLine(pen, New Point(startCross, axis), New Point(endCross, axis))
                dc.DrawLine(tickPen, New Point(startCross, axis - 3.5), New Point(startCross, axis + 3.5))
                dc.DrawLine(tickPen, New Point(endCross, axis - 3.5), New Point(endCross, axis + 3.5))
            Else
                dc.DrawLine(pen, New Point(axis, startCross), New Point(axis, endCross))
                dc.DrawLine(tickPen, New Point(axis - 3.5, startCross), New Point(axis + 3.5, startCross))
                dc.DrawLine(tickPen, New Point(axis - 3.5, endCross), New Point(axis + 3.5, endCross))
            End If
        End Sub
    End Class

    Friend ReadOnly Property DropMarkerVisible As Boolean
        Get
            Return _dropMarkerVisible
        End Get
    End Property

    Friend ReadOnly Property DropMarkerPanel As Panel
        Get
            Return _dropMarkerPanel
        End Get
    End Property

    Friend ReadOnly Property DropMarkerIndex As Integer
        Get
            Return _dropMarkerIndex
        End Get
    End Property

    Friend Sub ShowBarDropMarker(panel As Panel, slot As BarDropSlot, vertical As Boolean)
        If panel Is Nothing OrElse slot Is Nothing Then
            HideBarDropMarker()
            Return
        End If
        _dropMarkerVisible = True
        _dropMarkerPanel = panel
        _dropMarkerIndex = slot.InsertIndex
        Dim accent = If(_look IsNot Nothing, _look.Brush("accent"), Role("Accent"))
        Dim layer = AdornerLayer.GetAdornerLayer(panel)
        If layer Is Nothing Then Return
        If _dropAdorner IsNot Nothing AndAlso _dropAdorner.AdornedElement Is panel Then
            _dropAdorner.Update(slot, vertical, accent)
            Return
        End If
        If _dropAdorner IsNot Nothing Then
            Dim oldLayer = AdornerLayer.GetAdornerLayer(_dropAdorner.AdornedElement)
            oldLayer?.Remove(_dropAdorner)
            _dropAdorner = Nothing
        End If
        _dropAdorner = New BarDropMarkerAdorner(panel, slot, vertical, accent)
        layer.Add(_dropAdorner)
    End Sub

    Friend Sub HideBarDropMarker()
        If _dropAdorner IsNot Nothing Then
            Dim layer = AdornerLayer.GetAdornerLayer(_dropAdorner.AdornedElement)
            layer?.Remove(_dropAdorner)
            _dropAdorner = Nothing
        End If
        _dropMarkerPanel = Nothing
        _dropMarkerVisible = False
        _dropMarkerIndex = -1
    End Sub

    ' Called from BuildBarRow: both bars take drops.
    Private Sub WireBarDrops()
        For Each panel As Panel In {DirectCast(TopBarItems, Panel), CenterBar}
            Dim p = panel
            p.AllowDrop = True
            ' An empty bar still has room to drop on.
            If p.Background Is Nothing Then p.Background = Brushes.Transparent
            AddHandler p.DragOver, Sub(s, e) BarDragOver(p, e)
            AddHandler p.DragLeave, Sub(s, e) BarDragLeave(p, e)
            AddHandler p.Drop, Sub(s, e) BarDropped(p, e)
            AddHandler p.MouseRightButtonUp, Sub(s, e)
                                                 If e.Handled OrElse ButtonUnder(e.OriginalSource) IsNot Nothing Then Return
                                                 e.Handled = True
                                                 ShowBarEmptyMenu(p)
                                             End Sub
        Next
        TopBarItems.MinWidth = 24
        ' FILEDO-0944: the bar names moved to the menu, so an empty bar must hold its own height.
        TopBarItems.MinHeight = 30
    End Sub

    Private Function MakeBarMenuItem(textKey As String, roleKey As String, onClick As Action, Optional enabled As Boolean = True) As MenuItem
        Dim mi As New MenuItem() With {
            .Header = CommanderText.T(textKey, LanguageCode).Replace("_", "__"),
            .Tag = textKey,
            .IsEnabled = enabled}
        SetMenuIcon(mi, MenuGlyphs.ForRole(roleKey))
        AddHandler mi.Click, Sub() onClick.Invoke()
        Return mi
    End Function

    Private Sub AppendBarManagementItems(menu As ContextMenu, bar As CommandBar)
        menu.Items.Add(MakeBarMenuItem("bars.menu.newBar", "bar.newBar", Sub() NewTopBarPrompt(), CanCreateTopBar()))
        menu.Items.Add(MakeBarMenuItem("bars.menu.renameBar", "bar.renameBar", Sub() RenameBarPrompt(bar)))
        menu.Items.Add(MakeBarMenuItem("bars.menu.deleteBar", "bar.deleteBar", Sub() DeleteBarPrompt(bar), CanDeleteBar(bar)))
    End Sub

    ' Right-click on the empty space of a bar: add an application/folder shortcut, edit buttons, manage
    ' top bars, or import from Total Commander (always visible so portable installs can be chosen).
    Friend Function BuildBarEmptyMenu(bar As CommandBar) As ContextMenu
        Dim menu As New ContextMenu()
        menu.Items.Add(MakeBarMenuItem("bars.menu.addApp", "bar.addApp", Sub() AddApplicationToBar(bar)))
        menu.Items.Add(MakeBarMenuItem("bars.menu.addFolder", "bar.addFolder", Sub() AddFolderToBar(bar)))
        menu.Items.Add(New Separator())
        menu.Items.Add(MakeBarMenuItem("bars.menu.editBar", "bar.edit", Sub() OpenSettings("bars")))
        If bar IsNot Nothing AndAlso bar.Place <> BarPlace.Center Then
            menu.Items.Add(New Separator())
            AppendBarManagementItems(menu, bar)
        ElseIf bar IsNot Nothing AndAlso bar.Place = BarPlace.Center Then
            menu.Items.Add(New Separator())
            menu.Items.Add(MakeBarMenuItem("bars.menu.resetCenter", "bar.resetCenter", Sub() ResetCenterBarPrompt()))
        End If
        menu.Items.Add(New Separator())
        menu.Items.Add(MakeBarMenuItem("bars.menu.importTc", "bar.importTc", Sub() OpenSettings("total-commander")))
        Return menu
    End Function

    ' Right-click on a bar button: quick in-place edits and (on top bars) custom bar management.
    Friend Function BuildBarButtonMenu(bar As CommandBar, item As BarItem) As ContextMenu
        Dim menu As New ContextMenu()
        If item Is Nothing Then Return menu
        Dim list As List(Of BarItem) = Nothing
        Dim holding = BarHolding(item, list)
        If holding Is Nothing AndAlso bar IsNot Nothing Then
            holding = bar
            list = FindList(bar.Items, item)
        End If
        If list Is Nothing AndAlso bar IsNot Nothing Then list = bar.Items
        Dim idx = If(list IsNot Nothing, list.IndexOf(item), -1)
        menu.Items.Add(MakeBarMenuItem("bars.btnMenu.edit", "bar.editButton", Sub() EditBarButton(item)))
        menu.Items.Add(New Separator())
        menu.Items.Add(MakeBarMenuItem("bars.btnMenu.moveLeft", "bar.moveLeft", Sub() MoveBarItem(item, -1), idx > 0))
        menu.Items.Add(MakeBarMenuItem("bars.btnMenu.moveRight", "bar.moveRight", Sub() MoveBarItem(item, 1),
                                       idx >= 0 AndAlso list IsNot Nothing AndAlso idx < list.Count - 1))
        menu.Items.Add(MakeBarMenuItem("bars.btnMenu.insertSep", "bar.insertSep", Sub() InsertSeparatorBefore(item)))
        menu.Items.Add(MakeBarMenuItem("bars.btnMenu.duplicate", "bar.duplicate", Sub() DuplicateBarItem(item)))
        menu.Items.Add(MakeBarMenuItem("bars.btnMenu.remove", "bar.remove", Sub() RemoveBarItem(item)))
        Dim effectiveBar = If(holding, bar)
        If effectiveBar IsNot Nothing AndAlso effectiveBar.Place <> BarPlace.Center Then
            menu.Items.Add(New Separator())
            AppendBarManagementItems(menu, effectiveBar)
        ElseIf effectiveBar IsNot Nothing AndAlso effectiveBar.Place = BarPlace.Center Then
            menu.Items.Add(New Separator())
            menu.Items.Add(MakeBarMenuItem("bars.menu.resetCenter", "bar.resetCenter", Sub() ResetCenterBarPrompt()))
        End If
        Return menu
    End Function

    Private Sub ShowBarButtonMenu(anchor As FrameworkElement, item As BarItem)
        Dim list As List(Of BarItem) = Nothing
        Dim bar = BarHolding(item, list)
        If bar Is Nothing Then Return
        Dim menu = BuildBarButtonMenu(bar, item)
        If anchor IsNot Nothing Then
            menu.PlacementTarget = anchor
            menu.Placement = If(TypeOf InputManager.Current.MostRecentInputDevice Is MouseDevice,
                                PlacementMode.MousePoint, PlacementMode.Bottom)
        Else
            menu.Placement = PlacementMode.MousePoint
        End If
        menu.IsOpen = True
    End Sub

    Private Sub ShowBarEmptyMenu(panel As Panel)
        Dim bar = BarOfPanel(panel)
        If bar Is Nothing Then Return
        Dim menu = BuildBarEmptyMenu(bar)
        menu.PlacementTarget = panel
        menu.Placement = PlacementMode.MousePoint
        menu.IsOpen = True
    End Sub

    Private Sub AddApplicationToBar(bar As CommandBar)
        If bar Is Nothing Then Return
        Dim dialog As New Microsoft.Win32.OpenFileDialog() With {
            .Filter = CommanderText.T("bars.browse.filter", LanguageCode),
            .CheckFileExists = True
        }
        If dialog.ShowDialog(Me) <> True Then Return
        Dim item = BarEdits.ButtonFromPath(dialog.FileName)
        If item IsNot Nothing Then AddNewBarItemWithEditor(bar, item)
    End Sub

    Private Sub AddFolderToBar(bar As CommandBar)
        If bar Is Nothing Then Return
        Dim dialog As New Microsoft.Win32.OpenFolderDialog()
        If dialog.ShowDialog(Me) <> True Then Return
        Dim item = BarEdits.ButtonFromPath(dialog.FolderName)
        If item IsNot Nothing Then AddNewBarItemWithEditor(bar, item)
    End Sub

    Friend Function AddNewBarItemWithEditor(bar As CommandBar, item As BarItem) As Boolean
        If bar Is Nothing OrElse item Is Nothing Then Return False
        Dim editor = MakeButtonEditor(item)
        editor.Owner = Me
        If editor.ShowDialog() <> True OrElse editor.RemoveChosen Then Return False
        editor.Apply()
        bar.Items.Add(item)
        SaveEditedBar(bar)
        If editor.EditStepsChosen Then EditChain(item)
        Return True
    End Function

    ' Called from MakeBarButton for every button: the right-click context menu and dragging.
    Private Sub WireBarButton(b As Button, item As BarItem)
        b.AllowDrop = True
        AddHandler b.MouseRightButtonUp, Sub(s, e)
                                             e.Handled = True
                                             ShowBarButtonMenu(b, item)
                                         End Sub
        AddHandler b.PreviewMouseLeftButtonDown, Sub(s, e) _barDragStart = e.GetPosition(Me)
        AddHandler b.PreviewMouseLeftButtonUp, Sub(s, e) _barDragStart = Nothing
        AddHandler b.PreviewMouseMove, Sub(s, e)
                                           If _barDragStart Is Nothing OrElse e.LeftButton <> MouseButtonState.Pressed Then Return
                                           Dim moved = e.GetPosition(Me) - _barDragStart.Value
                                           If Math.Abs(moved.X) < SystemParameters.MinimumHorizontalDragDistance AndAlso
                                              Math.Abs(moved.Y) < SystemParameters.MinimumVerticalDragDistance Then Return
                                           _barDragStart = Nothing
                                           DragBarButton(b, item)
                                       End Sub
        AddHandler b.QueryContinueDrag, Sub(s, e)
                                            If e.EscapePressed Then _barDragCancelled = True
                                        End Sub
    End Sub

    Private Sub DragBarButton(b As Button, item As BarItem)
        _barDragDropped = False
        _barDragCancelled = False
        Dim data As New DataObject(BarItemFormat, item)
        Dim result = DragDrop.DoDragDrop(b, data, DragDropEffects.Move)
        HideBarDropMarker()
        ' Dropped off the bars (not cancelled with Esc): the button goes.
        If result = DragDropEffects.None AndAlso Not _barDragDropped AndAlso Not _barDragCancelled Then RemoveBarItem(item)
    End Sub

    Private Function IsVerticalBar(panel As Panel) As Boolean
        Return panel Is CenterBar AndAlso Not _stacked
    End Function

    Private Function ComputeDropSlot(panel As Panel, bar As CommandBar, pt As Point, vertical As Boolean) As BarDropSlot
        Dim rects As New List(Of Tuple(Of Integer, Rect))()
        If panel IsNot Nothing AndAlso bar IsNot Nothing Then
            For Each child In panel.Children
                Dim btn = TryCast(child, Button)
                If btn Is Nothing OrElse btn.Visibility <> Visibility.Visible Then Continue For
                Dim item = TryCast(btn.Tag, BarItem)
                If item Is Nothing Then Continue For
                Dim idx = bar.Items.IndexOf(item)
                If idx < 0 Then Continue For
                Dim origin = btn.TranslatePoint(New Point(0, 0), panel)
                rects.Add(Tuple.Create(idx, New Rect(origin, New Size(btn.ActualWidth, btn.ActualHeight))))
            Next
        End If
        Dim total = If(bar Is Nothing, 0, bar.Items.Count)
        Return BarEdits.ResolveDropSlot(rects, pt, vertical, total, If(panel?.ActualWidth, 0.0), If(panel?.ActualHeight, 0.0))
    End Function

    Private Sub BarDragLeave(panel As Panel, e As DragEventArgs)
        If panel Is Nothing Then Return
        Dim pt = e.GetPosition(panel)
        If panel.ActualWidth > 0 AndAlso panel.ActualHeight > 0 AndAlso
           pt.X >= 0 AndAlso pt.X <= panel.ActualWidth AndAlso pt.Y >= 0 AndAlso pt.Y <= panel.ActualHeight Then
            Return
        End If
        HideBarDropMarker()
    End Sub

    Private Sub BarDragOver(panel As Panel, e As DragEventArgs)
        Dim bar = BarOfPanel(panel)
        If bar Is Nothing Then
            HideBarDropMarker()
            e.Effects = DragDropEffects.None
            e.Handled = True
            Return
        End If
        Dim vertical = IsVerticalBar(panel)
        Dim slot = ComputeDropSlot(panel, bar, e.GetPosition(panel), vertical)
        If e.Data.GetDataPresent(BarItemFormat) Then
            e.Effects = DragDropEffects.Move
            ShowBarDropMarker(panel, slot, vertical)
        ElseIf e.Data.GetDataPresent(DataFormats.FileDrop) Then
            Dim files = TryCast(e.Data.GetData(DataFormats.FileDrop), String())
            Dim onButton = ButtonUnder(e.OriginalSource)
            Dim onItem = If(onButton Is Nothing, Nothing, DirectCast(onButton.Tag, BarItem))
            Dim shiftHeld = (e.KeyStates And DragDropKeyStates.ShiftKey) <> 0
            Dim accepts = onItem IsNot Nothing AndAlso onItem.Type = BarItemType.Button AndAlso AcceptsFiles(onItem.Run)
            If BarEdits.ShouldInsertDroppedFiles(files, onItem IsNot Nothing, slot.OnEdge, shiftHeld, accepts) Then
                ShowBarDropMarker(panel, slot, vertical)
                e.Effects = DragDropEffects.Copy Or DragDropEffects.Link
            Else
                HideBarDropMarker()
                e.Effects = DragDropEffects.Copy
            End If
        ElseIf e.Data.GetDataPresent(DataFormats.UnicodeText) Then
            ShowBarDropMarker(panel, slot, vertical)
            e.Effects = DragDropEffects.Copy Or DragDropEffects.Link
        Else
            HideBarDropMarker()
            e.Effects = DragDropEffects.None
        End If
        e.Handled = True
    End Sub

    ' The bar a panel on screen shows.
    Friend Function BarOfPanel(panel As Panel) As CommandBar
        If BarSet Is Nothing Then Return Nothing
        Return If(panel Is CenterBar, BarSet.BarAt(BarPlace.Center), CurrentTopBar())
    End Function

    ' The button under a drop point, if any.
    Private Shared Function ButtonUnder(source As Object) As Button
        Dim e = TryCast(source, DependencyObject)
        While e IsNot Nothing
            Dim b = TryCast(e, Button)
            If b IsNot Nothing AndAlso TypeOf b.Tag Is BarItem Then Return b
            e = If(TypeOf e Is Visual, VisualTreeHelper.GetParent(e), LogicalTreeHelper.GetParent(e))
        End While
        Return Nothing
    End Function

    Private Sub BarDropped(panel As Panel, e As DragEventArgs)
        e.Handled = True
        HideBarDropMarker()
        Dim bar = BarOfPanel(panel)
        If bar Is Nothing Then Return
        Dim slot = ComputeDropSlot(panel, bar, e.GetPosition(panel), IsVerticalBar(panel))
        Dim onButton = ButtonUnder(e.OriginalSource)
        Dim onItem = If(onButton Is Nothing, Nothing, DirectCast(onButton.Tag, BarItem))
        If e.Data.GetDataPresent(BarItemFormat) Then
            _barDragDropped = True
            MoveBarItemTo(TryCast(e.Data.GetData(BarItemFormat), BarItem), bar, Nothing, slot.InsertIndex)
            Return
        End If
        Dim files = TryCast(e.Data.GetData(DataFormats.FileDrop), String())
        If files IsNot Nothing Then
            Dim shiftHeld = (e.KeyStates And DragDropKeyStates.ShiftKey) <> 0
            Dim accepts = onItem IsNot Nothing AndAlso onItem.Type = BarItemType.Button AndAlso AcceptsFiles(onItem.Run)
            If Not BarEdits.ShouldInsertDroppedFiles(files, onItem IsNot Nothing, slot.OnEdge, shiftHeld, accepts) Then
                RunBarButtonOn(onItem, files)
                Return
            End If
            AddDroppedToBar(bar, files, Nothing, Nothing, slot.InsertIndex)
            Return
        End If
        Dim text = TryCast(e.Data.GetData(DataFormats.UnicodeText), String)
        AddDroppedToBar(bar, Nothing, text, Nothing, slot.InsertIndex)
    End Sub

    ' Whether files dropped onto a button run it on them.
    Friend Shared Function AcceptsFiles(run As ButtonRun) As Boolean
        Return run IsNot Nothing AndAlso (run.Kind = ButtonKind.Program OrElse run.Kind = ButtonKind.FileDo OrElse run.Kind = ButtonKind.Chain OrElse
                                          run.Kind = ButtonKind.Action OrElse run.Kind = ButtonKind.ProgramFunction)
    End Function

    ' Dropped paths (including .bar files and .lnk shortcuts) or a FileDO command text become buttons
    ' at insertAt, before the item dropped on, or at the end. Returns the number of top-level items added.
    Friend Function AddDroppedToBar(bar As CommandBar, files As IEnumerable(Of String), text As String,
                                    Optional before As BarItem = Nothing, Optional insertAt As Integer = -1) As Integer
        Dim made As New List(Of BarItem)()
        If files IsNot Nothing Then
            For Each f In files
                If BarEdits.IsBarFile(f) AndAlso File.Exists(f) Then
                    Dim problem As String = Nothing
                    Dim imported = TcBarReader.ReadBarItems(f, problem, InstalledExeMap())
                    If imported Is Nothing Then
                        ShowNote(ActiveHost, If(problem, Path.GetFileName(f)))
                        Continue For
                    End If
                    If imported.Count = 0 Then
                        ShowNote(ActiveHost, String.Format(Globalization.CultureInfo.CurrentCulture,
                                                           CommanderText.T("bars.drop.barEmpty", LanguageCode), Path.GetFileName(f)))
                        Continue For
                    End If
                    If bar.Items.Count = 0 AndAlso made.Count = 0 Then
                        made.AddRange(imported)
                    Else
                        Dim subBar As New BarItem() With {
                            .Type = BarItemType.SubBar,
                            .Caption = Path.GetFileNameWithoutExtension(f)}
                        subBar.Items.AddRange(imported)
                        made.Add(subBar)
                    End If
                Else
                    Dim one = BarEdits.ButtonFromPath(f)
                    If one IsNot Nothing Then made.Add(one)
                End If
            Next
        ElseIf text IsNot Nothing Then
            Dim one = BarEdits.ButtonFromText(text)
            If one IsNot Nothing Then made.Add(one)
        End If
        If made.Count = 0 Then Return 0
        If insertAt >= 0 Then
            Dim clamped = Math.Max(0, Math.Min(insertAt, bar.Items.Count))
            bar.Items.InsertRange(clamped, made)
        Else
            Dim at = If(before Is Nothing, -1, bar.Items.IndexOf(before))
            If at < 0 Then bar.Items.AddRange(made) Else bar.Items.InsertRange(at, made)
        End If
        SaveEditedBar(bar)
        Return made.Count
    End Function

    Friend Function InsertSeparatorBefore(item As BarItem) As BarItem
        Dim list As List(Of BarItem) = Nothing
        Dim bar = BarHolding(item, list)
        If bar Is Nothing Then Return Nothing
        Dim at = list.IndexOf(item)
        If at < 0 Then Return Nothing
        Dim sep = BarItem.Separator()
        list.Insert(at, sep)
        SaveEditedBar(bar)
        Return sep
    End Function

    Friend Function DuplicateBarItem(item As BarItem) As BarItem
        Dim list As List(Of BarItem) = Nothing
        Dim bar = BarHolding(item, list)
        If bar Is Nothing Then Return Nothing
        Dim at = list.IndexOf(item)
        If at < 0 Then Return Nothing
        Dim copy = BarEdits.CloneItem(item)
        If copy Is Nothing Then Return Nothing
        list.Insert(at + 1, copy)
        SaveEditedBar(bar)
        Return copy
    End Function

    Private Function TopAreaBarCount() As Integer
        If BarSet Is Nothing Then Return 0
        Return BarSet.Bars.Where(Function(b) b.Place <> BarPlace.Center).Count()
    End Function

    Friend Function CanCreateTopBar() As Boolean
        If BarSet Is Nothing Then Return False
        Dim place As BarPlace = BarPlace.Category
        Dim slot = 0
        Return BarSet.NextFreeTopPlace(place, slot)
    End Function

    Friend Function CanDeleteBar(bar As CommandBar) As Boolean
        Return BarSet IsNot Nothing AndAlso bar IsNot Nothing AndAlso bar.Place <> BarPlace.Center AndAlso TopAreaBarCount() > 1
    End Function

    Friend Function CreateTopBar(caption As String) As CommandBar
        If BarSet Is Nothing Then Return Nothing
        Dim trimmed = If(caption, "").Trim()
        If trimmed.Length = 0 Then Return Nothing
        Dim place As BarPlace = BarPlace.Category
        Dim slot = 0
        If Not BarSet.NextFreeTopPlace(place, slot) Then
            ShowNote(ActiveHost, CommanderText.T("bars.limitReached", LanguageCode))
            Return Nothing
        End If
        Dim bar As New CommandBar() With {
            .FileName = BarSet.MakeUniqueFileName(trimmed),
            .Place = place,
            .Slot = slot,
            .Caption = trimmed}
        Dim problem = BarSet.SaveBar(bar)
        If problem IsNot Nothing Then
            ShowNote(ActiveHost, problem.Message(LanguageCode))
            Return Nothing
        End If
        BarSet.Bars.Add(bar)
        If place = BarPlace.Top Then SelectBar(0) Else ShowCategory(slot)
        Return bar
    End Function

    Friend Function RenameBar(bar As CommandBar, newCaption As String) As Boolean
        If bar Is Nothing Then Return False
        Dim trimmed = If(newCaption, "").Trim()
        If trimmed.Length = 0 Then Return False
        bar.Caption = trimmed
        bar.TextKey = ""
        SaveEditedBar(bar)
        Return True
    End Function

    Friend Function DeleteBar(bar As CommandBar) As Boolean
        If Not CanDeleteBar(bar) Then Return False
        Dim wasActive = (bar Is CurrentTopBar())
        Dim problem = BarSet.DeleteBar(bar)
        If problem IsNot Nothing Then
            ShowNote(ActiveHost, problem.Message(LanguageCode))
            Return False
        End If
        If wasActive Then
            Dim nextCat = BarSet.Bars.Where(Function(b) b.Place = BarPlace.Category).OrderBy(Function(b) b.Slot).FirstOrDefault()
            If nextCat IsNot Nothing Then
                BarCategory = nextCat.Slot
            ElseIf BarSet.BarAt(BarPlace.Top) IsNot Nothing Then
                BarCategory = 0
            Else
                BarCategory = 1
            End If
            _store.SharedPart.SetNumber(BarCategorySetting, BarCategory)
            SaveShared()
        End If
        RefreshBars()
        Return True
    End Function

    Private Sub NewTopBarPrompt()
        If Not CanCreateTopBar() Then
            ShowNote(ActiveHost, CommanderText.T("bars.limitReached", LanguageCode))
            Return
        End If
        Dim answer = TextPrompt.Ask(Me, CommanderText.T("bars.dlg.newBarTitle", LanguageCode),
                                    CommanderText.T("bars.dlg.newBarLabel", LanguageCode), "",
                                    CommanderText.T("bars.edit.ok", LanguageCode), LanguageCode, AddressOf Role)
        If Not String.IsNullOrWhiteSpace(answer) Then CreateTopBar(answer)
    End Sub

    Private Sub RenameBarPrompt(bar As CommandBar)
        If bar Is Nothing Then Return
        Dim answer = TextPrompt.Ask(Me, CommanderText.T("bars.dlg.renameBarTitle", LanguageCode),
                                    CommanderText.T("bars.dlg.newBarLabel", LanguageCode), bar.DisplayName(LanguageCode),
                                    CommanderText.T("bars.edit.ok", LanguageCode), LanguageCode, AddressOf Role)
        If Not String.IsNullOrWhiteSpace(answer) Then RenameBar(bar, answer)
    End Sub

    Private Sub DeleteBarPrompt(bar As CommandBar)
        If Not CanDeleteBar(bar) Then Return
        Dim text = String.Format(Globalization.CultureInfo.CurrentCulture,
                                 CommanderText.T("bars.dlg.deleteBarPrompt", LanguageCode), bar.DisplayName(LanguageCode))
        If ConfirmPrompt.Ask(Me, CommanderText.T("bars.dlg.deleteBarTitle", LanguageCode), text,
                             CommanderText.T("bars.dlg.deleteBarYes", LanguageCode), LanguageCode, AddressOf Role) Then
            DeleteBar(bar)
        End If
    End Sub

    Friend Function ResetCenterBar() As Boolean
        If BarSet Is Nothing Then Return False
        Dim problem = BarSet.ResetCenterBar()
        If problem IsNot Nothing Then
            ShowNote(ActiveHost, problem.Message(LanguageCode))
            Return False
        End If
        RefreshBars()
        ShowNote(ActiveHost, CommanderText.T("bars.centerResetDone", LanguageCode))
        Return True
    End Function

    Friend Sub ResetCenterBarPrompt()
        If ConfirmPrompt.Ask(Me, CommanderText.T("bars.dlg.resetCenterTitle", LanguageCode),
                             CommanderText.T("bars.dlg.resetCenterPrompt", LanguageCode),
                             CommanderText.T("bars.dlg.resetCenterYes", LanguageCode),
                             LanguageCode, AddressOf Role) Then
            ResetCenterBar()
        End If
    End Sub

    Friend Sub SaveEditedBar(bar As CommandBar)
        Dim problem = BarSet.SaveBar(bar)
        If problem IsNot Nothing Then ShowNote(ActiveHost, problem.Message(LanguageCode))
        RefreshBars()
    End Sub

    ' The bar and the list that hold an item (a sub-bar's own list when it sits inside one).
    Friend Function BarHolding(item As BarItem, ByRef list As List(Of BarItem)) As CommandBar
        list = Nothing
        If BarSet Is Nothing OrElse item Is Nothing Then Return Nothing
        For Each bar In BarSet.Bars
            Dim found = FindList(bar.Items, item)
            If found IsNot Nothing Then
                list = found
                Return bar
            End If
        Next
        Return Nothing
    End Function

    Private Shared Function FindList(items As List(Of BarItem), item As BarItem) As List(Of BarItem)
        If items.Contains(item) Then Return items
        For Each i In items.Where(Function(x) x.Type = BarItemType.SubBar)
            Dim found = FindList(i.Items, item)
            If found IsNot Nothing Then Return found
        Next
        Return Nothing
    End Function

    Friend Function RemoveBarItem(item As BarItem) As Boolean
        Dim list As List(Of BarItem) = Nothing
        Dim bar = BarHolding(item, list)
        If bar Is Nothing Then Return False
        list.Remove(item)
        SaveEditedBar(bar)
        Return True
    End Function

    ' Ctrl+arrows on a focused button: one place along its bar; the focus stays on it.
    Friend Function MoveBarItem(item As BarItem, delta As Integer) As Boolean
        Dim list As List(Of BarItem) = Nothing
        Dim bar = BarHolding(item, list)
        If bar Is Nothing OrElse Not BarEdits.MoveItem(list, list.IndexOf(item), delta) Then Return False
        SaveEditedBar(bar)
        Dim again = FindButtons(TopBarRow).Concat(FindButtons(CenterBar)).FirstOrDefault(Function(b) b.Tag Is item)
        again?.Focus()
        Return True
    End Function

    ' A dragged button lands at insertAt or before the button it is dropped on, on that bar.
    Friend Sub MoveBarItemTo(item As BarItem, target As CommandBar, before As BarItem, Optional insertAt As Integer = -1)
        If item Is Nothing OrElse (insertAt < 0 AndAlso item Is before) Then Return
        Dim list As List(Of BarItem) = Nothing
        Dim source = BarHolding(item, list)
        If source Is Nothing Then Return
        Dim oldIndex = If(source Is target, target.Items.IndexOf(item), -1)
        list.Remove(item)
        Dim at As Integer
        If insertAt >= 0 Then
            at = insertAt
            If source Is target AndAlso oldIndex >= 0 AndAlso oldIndex < at Then at -= 1
            at = Math.Max(0, Math.Min(at, target.Items.Count))
            target.Items.Insert(at, item)
        Else
            at = If(before Is Nothing, -1, target.Items.IndexOf(before))
            If at < 0 Then target.Items.Add(item) Else target.Items.Insert(at, item)
        End If
        If source IsNot target Then BarSet.SaveBar(source)
        SaveEditedBar(target)
    End Sub

    ' ---- the editor -------------------------------------------------------------------------------

    Friend Function RunModeOfferedFor(run As ButtonRun) As Boolean
        Return BarEdits.RunModeOffered(run, Function(id) Actions.Find(id))
    End Function

    Friend Function MakeButtonEditor(item As BarItem) As ButtonEditor
        Return New ButtonEditor(item, item.Type = BarItemType.Button AndAlso RunModeOfferedFor(item.Run),
                                JobPlanner.QueueNames(UsedQueues()), LanguageCode, AddressOf Role) With {.FontFamily = FontFamily}
    End Function

    Friend Sub EditBarButton(item As BarItem)
        Dim editor = MakeButtonEditor(item)
        editor.Owner = Me
        If editor.ShowDialog() <> True Then Return
        If editor.RemoveChosen Then
            RemoveBarItem(item)
            Return
        End If
        editor.Apply()
        Dim list As List(Of BarItem) = Nothing
        Dim bar = BarHolding(item, list)
        If bar IsNot Nothing Then SaveEditedBar(bar)
        If editor.EditStepsChosen Then EditChain(item)
    End Sub

    ' ---- pin from the command list ------------------------------------------------------------------

    ' Adds an action to a bar as a button; the note line says where it went.
    Friend Function PinAction(actionId As String, bar As CommandBar) As Boolean
        If bar Is Nothing OrElse Actions.Find(actionId) Is Nothing Then Return False
        Dim item = BarItem.Button(ButtonKind.Action, actionId)
        bar.Items.Add(item)
        SaveEditedBar(bar)
        ShowNote(ActiveHost, String.Format(CommanderText.T("bars.pinned", LanguageCode), item.DisplayName(LanguageCode), bar.DisplayName(LanguageCode)))
        Return True
    End Function

    Friend Function BuildPinTargetMenu(action As CommanderAction) As ContextMenu
        Dim menu As New ContextMenu()
        menu.Items.Add(New MenuItem() With {.Header = CommanderText.T("bars.pin", LanguageCode), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
        If BarSet IsNot Nothing AndAlso action IsNot Nothing Then
            Dim barGlyph = MenuGlyphs.ForRole("bar.entry")
            Dim barItems As New List(Of MenuItem)()
            For Each bar In BarSet.Bars.OrderBy(Function(b) b.Place).ThenBy(Function(b) b.Slot)
                Dim target = bar
                Dim mi As New MenuItem() With {.Header = target.DisplayName(LanguageCode).Replace("_", "__"), .Tag = target}
                SetMenuIcon(mi, barGlyph)
                AddHandler mi.Click, Sub() PinAction(action.Id, target)
                barItems.Add(mi)
            Next
            MenuGrouping.AddPartitioned(menu.Items, barItems, LanguageCode, CommanderText.T("menu.group.bars", LanguageCode), MenuItemBudget(), MenuIconFactory(MenuGlyphs.ForGroup("menu.group.bars")))
        End If
        Return menu
    End Function

    ' The bars an action can be pinned to, as a small menu at the active panel.
    Private Sub AskPinTarget(action As CommanderAction)
        If BarSet Is Nothing OrElse action Is Nothing Then Return
        Dim menu = BuildPinTargetMenu(action)
        menu.PlacementTarget = ActiveHost.View.List
        menu.Placement = PlacementMode.Center
        menu.IsOpen = True
        If menu.Items.Count > 1 Then Dispatcher.BeginInvoke(Sub() TryCast(menu.Items(1), MenuItem)?.Focus(), Threading.DispatcherPriority.Input)
    End Sub

    ' ---- running ------------------------------------------------------------------------------------

    ' A program dropped onto takes the files after its parameters; a FileDO button gets them as its list.
    Friend Sub RunBarButtonOn(item As BarItem, files As IList(Of String))
        Dim run = item.Run
        Dim name = item.DisplayName(LanguageCode)
        Dim missing = MissingPart(run)
        If missing IsNot Nothing Then
            ShowNote(ActiveHost, String.Format(CommanderText.T("bars.missing", LanguageCode), name, missing))
            Return
        End If
        If run.Kind = ButtonKind.Program Then
            StartProgram(run, name, BarEdits.WithFiles(run.Parameters, files))
        ElseIf run.Kind = ButtonKind.Chain Then
            RunChain(run, name, files)
        ElseIf run.Kind = ButtonKind.Action OrElse run.Kind = ButtonKind.ProgramFunction Then
            Dim action = BarResolvedAction(run)
            If action IsNot Nothing AndAlso action.Runs = ActionRuns.OwnerProgram Then
                RunProgramBarButton(action, run, ContextFromPaths(files))
            ElseIf action IsNot Nothing AndAlso RunModeOfferedFor(run) Then
                SubmitBarJob(run, files, If(run.RunMode = ButtonRunMode.Start, CType(JobPlace.Start, JobPlace?), Nothing))
            ElseIf action IsNot Nothing Then
                RunAction(action, ContextFromPaths(files))
            End If
        Else
            SubmitBarJob(run, files, If(run.RunMode = ButtonRunMode.Start, CType(JobPlace.Start, JobPlace?), Nothing))
        End If
    End Sub

    Private Function BarResolvedAction(run As ButtonRun) As CommanderAction
        If run Is Nothing Then Return Nothing
        If run.Kind = ButtonKind.Action Then Return Actions.Find(run.Target)
        If run.Kind = ButtonKind.ProgramFunction Then Return Actions.Find(ProgramFunctionAction(run.Target))
        Return Nothing
    End Function

    Private Function ContextFromPaths(files As IList(Of String)) As ActionContext
        If files Is Nothing OrElse files.Count = 0 Then Return CurrentContext()
        Dim folder = If(Path.GetDirectoryName(files(0)), ActiveHost.View.Folder)
        Dim items As New List(Of PanelItem)()
        For Each f In files
            Dim isDir = Directory.Exists(f)
            items.Add(New PanelItem(Path.GetFileName(f.TrimEnd("\"c)), 0, DateTime.Now, isDir) With {.Marked = True})
        Next
        Return New ActionContext With {.Folder = folder, .Items = items, .CursorItem = items.FirstOrDefault(),
                                       .Host = ActiveHost, .OtherHost = OtherHost}
    End Function

    Private Sub RunProgramBarButton(action As CommanderAction, run As ButtonRun, c As ActionContext)
        If action Is Nothing OrElse c Is Nothing Then Return
        If Not c.Fits(action) Then Return
        If Not action.CanRun Then
            Dim oldOwner = ProgramInstalledForAction(action)
            If oldOwner IsNot Nothing AndAlso Not oldOwner.Offers(action.Id) Then
                ShowNote(If(c.Host, ActiveHost), ProgramFunctions.UpdateNeededLine(oldOwner.Program.Name, LanguageCode))
            End If
            Return
        End If
        Dim owner = ProgramInstalledForAction(action)
        If owner Is Nothing OrElse Not owner.Offers(action.Id) Then Return
        Dim place = If(run.RunMode = ButtonRunMode.Queue, JobPlace.Queue,
                       If(run.RunMode = ButtonRunMode.Background, JobPlace.Background, JobPlace.Start))
        Dim choice As New JobChoice With {.Place = place, .QueueName = If(place = JobPlace.Queue, run.Queue, "")}
        InvokeProgramAction(action.Id, owner, c, If(action.CanRunAsJob, choice, Nothing))
    End Sub

    Friend Sub StartProgram(run As ButtonRun, name As String, arguments As String)
        Dim host = ActiveHost
        Try
            Dim target = Environment.ExpandEnvironmentVariables(If(run.Target, "").Trim().Trim(""""c))
            Dim info As New ProcessStartInfo(ProgramPath(target)) With {
                .UseShellExecute = True, .Arguments = If(arguments, ""),
                .WorkingDirectory = If(run.WorkingFolder.Length > 0, Environment.ExpandEnvironmentVariables(run.WorkingFolder),
                                       If(host.View.Folder, ""))}
            ' The Windows prompt only when clicked: the verb asks at this start, never before.
            If run.RunAsAdmin Then info.Verb = "runas"
            Process.Start(info)?.Dispose()
            RecordProgram(info.FileName, info.Arguments, info.WorkingDirectory, run.RunAsAdmin, name)
        Catch
            ShowNote(host, String.Format(CommanderText.T("bars.failed", LanguageCode), name))
        End Try
    End Sub

    ' The FileDO command a button runs: its own target, or the command of the action it names.
    Private Function BarCommand(run As ButtonRun) As String
        If run.Kind = ButtonKind.Action Then Return If(Actions.Find(run.Target)?.Command, "")
        Return run.Target
    End Function

    ' The pieces of one bar job: the plan the record keeps, the place and queue, the command handed.
    Friend Function BarJob(run As ButtonRun, paths As IList(Of String), Optional place As JobPlace? = Nothing) As Tuple(Of RunPlan, JobChoice, List(Of String))
        Dim command = BarCommand(run)
        Dim listFile = _runStore.PathOf(_runStore.NewId(), ".bar-items.txt")
        Dim handed = BarEdits.QueueCommand(run, command, paths, listFile)
        Dim plan = TypedPlan(String.Join(" ", handed.Select(Function(a) ArgQuoting.EscapeArg(a))))
        If paths IsNot Nothing Then plan.Sources.AddRange(paths)
        Dim mode = If(place, If(run.RunMode = ButtonRunMode.Queue, JobPlace.Queue, If(run.RunMode = ButtonRunMode.Background, JobPlace.Background, JobPlace.Start)))
        Dim choice As New JobChoice() With {.Place = mode, .QueueName = If(mode = JobPlace.Queue, run.Queue, ""), .Way = SavedWay()}
        Return Tuple.Create(plan, choice, handed)
    End Function

    Private Sub SubmitBarJob(run As ButtonRun, paths As IList(Of String), Optional place As JobPlace? = Nothing)
        Dim job = BarJob(run, paths, place)
        Dim folder = ActiveHost.View.Folder
        If job.Item2.Place = JobPlace.Queue Then RememberChoice(job.Item2, False)
        StartJob(Function() job.Item1, job.Item2, handed:=job.Item3, workingDir:=If(run.WorkingFolder.Length > 0, run.WorkingFolder, If(folder, "")))
    End Sub

    ' Background and Queue buttons go to the job host with the selection; True when this took the run.
    Private Function RunAsBarJob(run As ButtonRun) As Boolean
        If run.RunMode = ButtonRunMode.Start OrElse Not RunModeOfferedFor(run) Then Return False
        Dim action = BarResolvedAction(run)
        If action IsNot Nothing AndAlso action.Runs = ActionRuns.OwnerProgram Then
            RunProgramBarButton(action, run, CurrentContext())
            Return True
        End If
        SubmitBarJob(run, CurrentContext().Paths)
        Return True
    End Function
End Class
