Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives
Imports System.Windows.Input
Imports System.Windows.Threading

' The two corners of the bottom bar (FILEDO-0974): drawing, the fit beside the F-keys, the menu, dragging,
' the keyboard walk and the once-a-second beat that follows CapsLock, the typing language and the on/off
' buttons. The beat runs only while the window is shown and a corner holds something.
Partial Public NotInheritable Class CommanderWindow

    Private Const CornerFormat As String = "filedo.corner"

    Friend Property Corners As CornerSet = New CornerSet()
    Friend ReadOnly Property BottomRow As DockPanel = New DockPanel() With {.LastChildFill = True}
    Friend ReadOnly Property LeftCorner As StackPanel = New StackPanel() With {.Orientation = Orientation.Horizontal}
    Friend ReadOnly Property RightCorner As StackPanel = New StackPanel() With {.Orientation = Orientation.Horizontal}
    Private _cornerMore As Button
    Private _cornerTimer As DispatcherTimer
    Private ReadOnly _cornerHidden As New List(Of BarItem)()

    ' Test seams: the language this window types in and the CapsLock state.
    Friend CornerLanguage As Func(Of CultureInfo) = Function() InputLanguageManager.Current.CurrentInputLanguage
    Friend CornerCapsLock As Func(Of Boolean) = Function() Keyboard.IsKeyToggled(Key.CapsLock)
    Friend BeatVisibleForTest As Boolean?

    Friend ReadOnly Property CornerTimerRunning As Boolean
        Get
            Return _cornerTimer IsNot Nothing AndAlso _cornerTimer.IsEnabled
        End Get
    End Property

    Private ReadOnly Property BeatWindowShown As Boolean
        Get
            Return If(BeatVisibleForTest.HasValue, BeatVisibleForTest.Value, IsVisible) AndAlso WindowState <> WindowState.Minimized
        End Get
    End Property

    ' Called once from the constructor: the left corner, the right corner, the F-keys between them.
    Private Function BuildBottomRow() As DockPanel
        DockPanel.SetDock(LeftCorner, Dock.Left)
        DockPanel.SetDock(RightCorner, Dock.Right)
        BottomRow.Children.Add(LeftCorner)
        BottomRow.Children.Add(RightCorner)
        BottomRow.Children.Add(FKeyBar)
        AddHandler BottomRow.SizeChanged, Sub(s, e)
                                              If e.WidthChanged Then LayoutCorners()
                                          End Sub
        AddHandler BottomRow.MouseRightButtonUp, Sub(s, e)
                                                     ' A corner button opens its own menu.
                                                     If e.Handled OrElse ButtonUnder(e.OriginalSource)?.ContextMenu IsNot Nothing Then Return
                                                     e.Handled = True
                                                     ShowCornersDialog()
                                                 End Sub
        BottomRow.AllowDrop = True
        AddHandler BottomRow.DragOver, Sub(s, e)
                                           If Not e.Data.GetDataPresent(CornerFormat) Then Return
                                           e.Effects = DragDropEffects.Move
                                           e.Handled = True
                                       End Sub
        ' Dropped on an empty place: to the end of the corner on that half of the bar.
        AddHandler BottomRow.Drop, Sub(s, e)
                                       Dim item = TryCast(e.Data.GetData(CornerFormat), BarItem)
                                       If item Is Nothing Then Return
                                       e.Handled = True
                                       Corners.Move(item, e.GetPosition(BottomRow).X < BottomRow.ActualWidth / 2)
                                       CornersChanged()
                                   End Sub
        Return BottomRow
    End Function

    Private Sub AttachCornerActions()
        Attach("view.corners", Sub(c) ShowCornersDialog())
        Attach(CornerSet.LanguageId, Sub(c) NextTypingLanguage())
    End Sub

    Private Sub LoadCorners()
        Corners = CornerSet.Read(_store.SharedPart.GetNode(CornerSet.Setting))
        _cornerTimer = New DispatcherTimer(DispatcherPriority.Background, Dispatcher) With {.Interval = TimeSpan.FromSeconds(1)}
        AddHandler _cornerTimer.Tick, Sub()
                                          SampleMeters()
                                          UpdateCornerMarks()
                                          UpdateReadouts()
                                      End Sub
        AddHandler IsVisibleChanged, Sub() ArmCornerBeat()
        AddHandler StateChanged, Sub() ArmCornerBeat()
        AddHandler Activated, Sub() UpdateCornerMarks()
        AddHandler PreviewKeyUp, Sub(s, e)
                                     If e.Key = Key.CapsLock Then UpdateCornerMarks()
                                 End Sub
        AddHandler InputLanguageManager.Current.InputLanguageChanged, AddressOf OnTypingLanguageChanged
        Corners.OfferSafetyMarks()
    End Sub

    Private Sub CleanupCornersOnClose()
        _cornerTimer?.Stop()
        CleanupMeters()
        RemoveHandler InputLanguageManager.Current.InputLanguageChanged, AddressOf OnTypingLanguageChanged
    End Sub

    Private Sub OnTypingLanguageChanged(sender As Object, e As InputLanguageEventArgs)
        ' Raised before the change lands on some paths; read it after.
        Dispatcher.BeginInvoke(Sub() UpdateCornerMarks(), DispatcherPriority.Input)
    End Sub

    Friend Sub ArmCornerBeat()
        If _cornerTimer Is Nothing Then Return
        If (Corners.Count > 0 OrElse _options.HasAnyReadout) AndAlso BeatWindowShown Then
            _cornerTimer.Start()
            SampleMeters()
            UpdateCornerMarks()
            UpdateReadouts()
        Else
            _cornerTimer.Stop()
            ' Nothing old is shown when the window comes back.
            _meterReading = New MeterReading()
            UpdateReadouts()
        End If
    End Sub

    ' Saves the list and draws it again.
    Friend Sub CornersChanged()
        Corners.OfferSafetyMarks()
        _store.SharedPart.SetNode(CornerSet.Setting, Corners.ToNode())
        SaveShared()
        RefreshCorners()
    End Sub

    ' ---- the sets (FILEDO-0980) ---------------------------------------------------------------------

    ' The corners as they would be after taking a set now; the current ones are not touched.
    Friend Function CornersWithSet(kind As String) As CornerSet
        Dim result = CornerSet.Read(Corners.ToNode())
        If kind Is Nothing Then Return result
        result.TakeSet(StarterBars.Corners(kind, ClipboardHistoryOffered,
                                           BarActionAvailable(CornerSet.NotesId), AvailabilityLampOffered))
        Return result
    End Function

    Friend Sub TakeCornerSet(kind As String)
        Corners = CornersWithSet(kind)
        CornersChanged()
    End Sub

    ' ---- drawing ------------------------------------------------------------------------------------

    Friend Sub RefreshCorners()
        LeftCorner.Children.Clear()
        RightCorner.Children.Clear()
        FillCorner(LeftCorner, Corners.Left)
        FillCorner(RightCorner, Corners.Right)
        _cornerMore = New Button() With {.Content = ">", .Padding = New Thickness(6, 0, 6, 0), .Margin = New Thickness(1),
                                         .Focusable = False, .ToolTip = CommanderText.T("corner.more", LanguageCode)}
        AutomationProperties.SetName(_cornerMore, CommanderText.T("corner.more", LanguageCode))
        AddHandler _cornerMore.Click, Sub() ShowCornerOverflow()
        PaintCornerButton(_cornerMore, False)
        RightCorner.Children.Add(_cornerMore)
        BottomRow.Background = If(_look IsNot Nothing, _look.Brush("keybar.surface"), Role("SurfaceRaised"))
        ShowBottomRow()
        UpdateCornerMarks()
        LayoutCorners()
        ArmCornerBeat()
    End Sub

    ' A switched-off F-key bar keeps the row only while a corner holds something.
    Private Sub ShowBottomRow()
        BottomRow.Visibility = If(_options.ShowFKeys OrElse Corners.Count > 0, Visibility.Visible, Visibility.Collapsed)
        LayoutCorners()
    End Sub

    Private Sub FillCorner(panel As StackPanel, items As List(Of BarItem))
        For Each entry In items
            Dim item = entry
            Dim b As Button
            If CornerSet.IsLanguage(item) Then
                b = New Button() With {.Tag = item, .Padding = New Thickness(6, 0, 6, 0), .Margin = New Thickness(1)}
                AddHandler b.Click, Sub()
                                        If TypeOf InputManager.Current.MostRecentInputDevice Is MouseDevice Then ActiveHost.View.List.Focus()
                                        NextTypingLanguage()
                                    End Sub
            ElseIf CornerSet.MarkId(item) IsNot Nothing Then
                b = New Button() With {.Tag = item, .Padding = New Thickness(6, 0, 6, 0), .Margin = New Thickness(1)}
                AddHandler b.Click, Sub()
                                        If TypeOf InputManager.Current.MostRecentInputDevice Is MouseDevice Then ActiveHost.View.List.Focus()
                                        RunCornerMark(item)
                                    End Sub
            Else
                ' A function of a program that is not here shows nowhere, as on the other bars.
                If item.Run.Kind = ButtonKind.Action AndAlso Not BarActionAvailable(item.Run.Target) Then Continue For
                b = MakeBarButton(item, False, onBar:=False)
                AddHandler b.Click, Sub() Dispatcher.BeginInvoke(Sub() UpdateCornerMarks(), DispatcherPriority.Background)
            End If
            b.Focusable = False
            WireCornerButton(b, item)
            panel.Children.Add(b)
        Next
    End Sub

    Private Sub PaintCornerButton(b As Button, isOn As Boolean)
        If _look IsNot Nothing Then
            b.Background = _look.Brush(If(isOn, "cursor.bar", "keybar.surface"))
            b.Foreground = _look.Brush(If(isOn, "cursor.text", "keybar.text"))
            b.BorderBrush = _look.Brush("frame")
        Else
            b.Background = Role(If(isOn, "SurfaceSelected", "Control"))
            b.Foreground = Role(If(isOn AndAlso InHighContrast, "AccentInk", "TextPrimary"))
            b.BorderBrush = Role(If(isOn, "Accent", "Border"))
        End If
        b.BorderThickness = New Thickness(If(_options.Flat AndAlso Not isOn, 0, 1))
    End Sub

    ' Every corner button, shown or moved under ">".
    Private Function AllCornerButtons() As IEnumerable(Of Button)
        Return LeftCorner.Children.OfType(Of Button)().Concat(RightCorner.Children.OfType(Of Button)()).
            Where(Function(b) b IsNot _cornerMore)
    End Function

    ' The buttons on screen, left to right, ">" included.
    Friend Function CornerButtons() As List(Of Button)
        Return LeftCorner.Children.OfType(Of Button)().Concat(RightCorner.Children.OfType(Of Button)()).
            Where(Function(b) b.Visibility = Visibility.Visible).ToList()
    End Function

    Friend Sub UpdateCornerMarks()
        Dim resized = False
        For Each b In AllCornerButtons()
            Dim item = TryCast(b.Tag, BarItem)
            If item Is Nothing Then Continue For
            If CornerSet.IsLanguage(item) Then
                Dim culture = CornerLanguage.Invoke()
                Dim caps = CornerCapsLock.Invoke()
                Dim letters = culture.TwoLetterISOLanguageName.ToUpperInvariant() & If(caps, " A", "")
                Dim tip = String.Format(CommanderText.T("corner.lang.tip", LanguageCode), culture.NativeName) &
                          If(caps, " " & CommanderText.T("corner.lang.caps", LanguageCode), "") &
                          " " & CommanderText.T("corner.lang.click", LanguageCode)
                If Not Equals(b.Content, letters) Then
                    resized = resized OrElse b.Content IsNot Nothing
                    b.Content = letters
                End If
                If Not Equals(b.ToolTip, tip) Then
                    b.ToolTip = tip
                    AutomationProperties.SetName(b, tip)
                End If
                PaintCornerButton(b, False)
            ElseIf CornerSet.MarkId(item) IsNot Nothing Then
                resized = UpdateCornerMark(b, item) OrElse resized
            Else
                Dim action = If(item.Run.Kind = ButtonKind.Action, Actions.Find(item.Run.Target), Nothing)
                Dim isOn = action?.IsChecked IsNot Nothing AndAlso action.IsChecked.Invoke()
                PaintCornerButton(b, isOn)
                Dim name = item.DisplayName(LanguageCode)
                AutomationProperties.SetName(b, If(isOn, name & " - " & CommanderText.T("corner.on", LanguageCode), name))
            End If
        Next
        If resized Then LayoutCorners()
    End Sub

    ' ---- the fit ------------------------------------------------------------------------------------

    ' The width at which no caption of the unmodified F-keys is cut (the cells are equal). Held Ctrl,
    ' Alt or Shift does not move the corners.
    Private Function FKeysNeed() As Double
        If FKeyBar.Visibility <> Visibility.Visible Then Return 0
        Dim cells = Bindings.BarCells(ModifierKeys.None)
        Dim widest = 0.0
        For Each cell In cells
            Dim label = If(cell.Action Is Nothing, cell.Chord.Text, cell.Chord.Text & " " & cell.Action.Name(LanguageCode))
            Dim probe As New Button() With {.Content = label, .FontFamily = FontFamily, .FontSize = FontSize}
            Dim style = TryCast(TryFindResource(GetType(Button)), Style)
            If style IsNot Nothing Then probe.Style = style
            probe.Measure(New Size(Double.PositiveInfinity, Double.PositiveInfinity))
            widest = Math.Max(widest, probe.DesiredSize.Width)
        Next
        Return widest * cells.Count
    End Function

    Private Shared Function WidthOf(b As Button) As Double
        b.Visibility = Visibility.Visible
        b.Measure(New Size(Double.PositiveInfinity, Double.PositiveInfinity))
        Return b.DesiredSize.Width
    End Function

    ' Shows what fits beside the keys and puts the rest under ">". width: the self-test's own row width.
    Friend Sub LayoutCorners(Optional width As Double = -1)
        If _cornerMore Is Nothing Then Return
        If width < 0 Then width = BottomRow.ActualWidth
        ' A mark with nothing to say takes no room and is not under ">" either.
        For Each b In AllCornerButtons().Where(AddressOf IsSilentMark)
            b.Visibility = Visibility.Collapsed
        Next
        SetMeterForm(False)
        Dim left = LeftCorner.Children.OfType(Of Button)().Where(Function(b) Not IsSilentMark(b)).ToList()
        Dim right = RightCorner.Children.OfType(Of Button)().Where(Function(b) b IsNot _cornerMore AndAlso Not IsSilentMark(b)).ToList()
        Dim leftWidths = left.Select(AddressOf WidthOf).ToList()
        Dim rightWidths = right.Select(AddressOf WidthOf).ToList()
        Dim room = width - FKeysNeed()
        If width > 0 AndAlso leftWidths.Sum() + rightWidths.Sum() > room Then
            SetMeterForm(True)
            leftWidths = left.Select(AddressOf WidthOf).ToList()
            rightWidths = right.Select(AddressOf WidthOf).ToList()
        End If
        ' Not laid out yet: everything, and SizeChanged comes back.
        Dim fit = (Left:=left.Count, Right:=right.Count)
        If width > 0 Then fit = CornerSet.Fit(leftWidths, rightWidths, room, WidthOf(_cornerMore))
        _cornerHidden.Clear()
        For i = 0 To left.Count - 1
            If i >= fit.Left Then
                left(i).Visibility = Visibility.Collapsed
                _cornerHidden.Add(DirectCast(left(i).Tag, BarItem))
            End If
        Next
        For i = 0 To right.Count - 1
            If i >= fit.Right Then
                right(i).Visibility = Visibility.Collapsed
                _cornerHidden.Add(DirectCast(right(i).Tag, BarItem))
            End If
        Next
        _cornerMore.Visibility = If(_cornerHidden.Count > 0, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Private Sub ShowCornerOverflow()
        Dim menu As New ContextMenu()
        For Each entry In _cornerHidden
            Dim item = entry
            Dim name = CornerName(item)
            Dim mi As New MenuItem() With {.Header = name.Replace("_", "__")}
            AddHandler mi.Click, Sub()
                                     If CornerSet.IsLanguage(item) Then
                                         NextTypingLanguage()
                                     ElseIf CornerSet.MarkId(item) IsNot Nothing Then
                                         RunCornerMark(item)
                                     Else
                                         RunBarButton(item.Run, name)
                                     End If
                                 End Sub
            menu.Items.Add(mi)
        Next
        menu.PlacementTarget = _cornerMore
        menu.Placement = PlacementMode.Top
        menu.IsOpen = True
    End Sub

    ' ---- the language -------------------------------------------------------------------------------

    Private Shared Function TypingLanguages() As List(Of CultureInfo)
        Dim available = InputLanguageManager.Current.AvailableInputLanguages
        If available Is Nothing Then Return New List(Of CultureInfo)()
        Return available.Cast(Of CultureInfo)().ToList()
    End Function

    Friend Sub NextTypingLanguage()
        Dim languages = TypingLanguages()
        If languages.Count < 2 Then Return
        Dim at = languages.FindIndex(Function(c) c.Equals(InputLanguageManager.Current.CurrentInputLanguage))
        SetTypingLanguage(languages((at + 1) Mod languages.Count))
    End Sub

    Private Sub SetTypingLanguage(culture As CultureInfo)
        InputLanguageManager.Current.CurrentInputLanguage = culture
        UpdateCornerMarks()
    End Sub

    ' ---- the menu of a corner item ------------------------------------------------------------------

    ' The item's own lines first, then the same four for every item.
    Friend Function BuildCornerMenu(item As BarItem) As ContextMenu
        Dim menu As New ContextMenu()
        FillCornerMenu(menu, item)
        Return menu
    End Function

    Private Sub FillCornerMenu(menu As ContextMenu, item As BarItem)
        menu.Items.Clear()
        If CornerSet.IsLanguage(item) Then
            For Each entry In TypingLanguages()
                Dim culture = entry
                Dim mi As New MenuItem() With {.Header = culture.NativeName.Replace("_", "__"),
                                               .IsChecked = culture.Equals(CornerLanguage.Invoke())}
                AddHandler mi.Click, Sub() SetTypingLanguage(culture)
                menu.Items.Add(mi)
            Next
            menu.Items.Add(New Separator())
            For Each id In {"typing.scheme", "typing.filter", "typing.jump", "typing.commandline"}
                AddCornerActionLine(menu, id)
            Next
            If Actions.Find("prog.cyrflip.fixLayout")?.CanRun Then
                menu.Items.Add(New Separator())
                AddCornerActionLine(menu, "prog.cyrflip.fixLayout")
            End If
            menu.Items.Add(New Separator())
        End If
        If CornerSet.MarkId(item) = CornerSet.ClockMark Then
            Dim always As New MenuItem() With {.Header = CommanderText.T("corner.clock.always", LanguageCode).Replace("_", "__"),
                                               .IsChecked = Corners.ClockAlways}
            AddHandler always.Click, Sub()
                                         Corners.ClockAlways = Not Corners.ClockAlways
                                         CornersChanged()
                                     End Sub
            menu.Items.Add(always)
            menu.Items.Add(New Separator())
        End If
        If CornerSet.MarkId(item) = CornerSet.AvailabilityMark Then
            AddCornerLine(menu, "corner.avail.checkNow", Sub() CheckFromLamp())
            AddCornerLine(menu, "corner.avail.open", Sub() OpenFromLamp())
            menu.Items.Add(New Separator())
        End If
        If CornerSet.MarkId(item) = CornerSet.ClipMark OrElse CornerSet.MarkId(item) = CornerSet.HistoryMark Then
            Dim before = menu.Items.Count
            If CornerSet.MarkId(item) = CornerSet.ClipMark Then FillClipLines(menu) Else FillHistoryLines(menu)
            If menu.Items.Count > before Then menu.Items.Add(New Separator())
        End If
        AddCornerLine(menu, "corner.toOther", Sub()
                                                  Corners.Move(item, Not Corners.IsLeft(item))
                                                  CornersChanged()
                                              End Sub)
        AddCornerLine(menu, "corner.hide", Sub()
                                               Corners.Remove(item)
                                               CornersChanged()
                                           End Sub)
        AddCornerLine(menu, "corner.settings", Sub() ShowCornersDialog())
        AddCornerLine(menu, "corner.help", Sub() RunAction(Actions.Find("app.help")))
    End Sub

    Private Sub AddCornerLine(menu As ContextMenu, key As String, run As Action)
        Dim mi As New MenuItem() With {.Header = CommanderText.T(key, LanguageCode).Replace("_", "__")}
        AddHandler mi.Click, Sub() run()
        menu.Items.Add(mi)
    End Sub

    Private Sub AddCornerActionLine(menu As ContextMenu, id As String)
        Dim action = Actions.Find(id)
        If action Is Nothing Then Return
        Dim mi As New MenuItem() With {.Header = action.Name(LanguageCode).Replace("_", "__"),
                                       .IsChecked = action.IsChecked IsNot Nothing AndAlso action.IsChecked.Invoke()}
        AddHandler mi.Click, Sub() RunAction(action)
        menu.Items.Add(mi)
    End Sub

    ' Right click, the menu key and Shift+F10 open the menu; dragging changes the order and the corner.
    Private Sub WireCornerButton(b As Button, item As BarItem)
        Dim menu As New ContextMenu()
        b.ContextMenu = menu
        AddHandler b.ContextMenuOpening, Sub() FillCornerMenu(menu, item)
        AddHandler b.LostKeyboardFocus, Sub() Dispatcher.BeginInvoke(Sub() LeaveCorners(menu), DispatcherPriority.Input)
        b.AllowDrop = True
        AddHandler b.PreviewMouseLeftButtonDown, Sub(s, e) _barDragStart = e.GetPosition(Me)
        AddHandler b.PreviewMouseLeftButtonUp, Sub(s, e) _barDragStart = Nothing
        AddHandler b.PreviewMouseMove, Sub(s, e)
                                           If _barDragStart Is Nothing OrElse e.LeftButton <> MouseButtonState.Pressed Then Return
                                           Dim moved = e.GetPosition(Me) - _barDragStart.Value
                                           If Math.Abs(moved.X) < SystemParameters.MinimumHorizontalDragDistance AndAlso
                                              Math.Abs(moved.Y) < SystemParameters.MinimumVerticalDragDistance Then Return
                                           _barDragStart = Nothing
                                           DragDrop.DoDragDrop(b, New DataObject(CornerFormat, item), DragDropEffects.Move)
                                       End Sub
        AddHandler b.Drop, Sub(s, e)
                               Dim dragged = TryCast(e.Data.GetData(CornerFormat), BarItem)
                               If dragged Is Nothing Then Return
                               e.Handled = True
                               Corners.Move(dragged, Corners.IsLeft(item), item)
                               CornersChanged()
                           End Sub
    End Sub

    ' ---- the keyboard -------------------------------------------------------------------------------

    Friend ReadOnly Property CornersFocused As Boolean
        Get
            Dim focused = TryCast(Keyboard.FocusedElement, Button)
            If focused Is Nothing Then Return False
            Return ReferenceEquals(focused.Parent, LeftCorner) OrElse ReferenceEquals(focused.Parent, RightCorner)
        End Get
    End Property

    ' The corners are never a Tab stop: they take the focus only for as long as they are visited.
    Friend Sub FocusCorners()
        Dim buttons = CornerButtons()
        If buttons.Count = 0 Then Return
        For Each b In buttons
            b.Focusable = True
        Next
        Keyboard.Focus(buttons(0))
    End Sub

    Private Sub LeaveCorners(menu As ContextMenu)
        If CornersFocused OrElse menu.IsOpen Then Return
        For Each b In AllCornerButtons()
            b.Focusable = False
        Next
    End Sub

    ' Left and Right walk the corners, Esc returns to the panel, Enter and Space press the button, the
    ' menu keys open its menu; every other key works as in the panel.
    Friend Function CornerKey(key As Key, modifiers As ModifierKeys) As Boolean
        If modifiers = ModifierKeys.Shift AndAlso key = Key.F10 Then Return False
        If modifiers = ModifierKeys.None Then
            Select Case key
                Case Key.Left, Key.Right
                    Dim buttons = CornerButtons()
                    Dim at = buttons.IndexOf(TryCast(Keyboard.FocusedElement, Button))
                    If at >= 0 Then
                        Dim nextButton = buttons((at + If(key = Key.Left, -1, 1) + buttons.Count) Mod buttons.Count)
                        nextButton.Focusable = True
                        Keyboard.Focus(nextButton)
                    End If
                    Return True
                Case Key.Escape
                    ReturnToPanel()
                    Return True
                Case Key.Enter, Key.Space, Key.Apps, Key.Tab
                    Return False
            End Select
        End If
        Return HandleWindowKey(key, modifiers)
    End Function

    ' ---- choosing -----------------------------------------------------------------------------------

    Friend Sub ShowCornersDialog()
        Dim window As New CornersWindow(Me) With {.FontFamily = FontFamily}
        ' Opened from Settings, the settings window is in front.
        Dim front = Application.Current?.Windows.OfType(Of Window)().FirstOrDefault(Function(w) w.IsActive)
        window.Owner = If(front, Me)
        window.ShowDialog()
    End Sub

End Class
