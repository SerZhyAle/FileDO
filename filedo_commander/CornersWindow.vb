Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation
Imports System.Windows.Input

' The list of what the bottom bar's corners hold (FILEDO-0974): the keyboard-and-language tick with its
' side, the buttons of both corners, adding, moving and removing. Every change shows on the bar at once.
Friend NotInheritable Class CornersWindow
    Inherits Window

    Private ReadOnly _window As CommanderWindow
    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Friend ReadOnly LanguageBox As New CheckBox()
    Friend ReadOnly LanguageSide As New ComboBox() With {.MinWidth = 130, .Margin = New Thickness(10, 0, 0, 0)}
    Friend ReadOnly MarkBoxes As New Dictionary(Of String, CheckBox)()
    Friend ReadOnly LeftList As New ListBox() With {.MinHeight = 180}
    Friend ReadOnly RightList As New ListBox() With {.MinHeight = 180}
    Private _filling As Boolean
    Private _dragStart As Point?

    Friend Sub New(window As CommanderWindow)
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New System.Windows.Interop.WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        _window = window
        _lang = window.LanguageCode
        _role = AddressOf window.Role
        Title = T("corner.title")
        Width = 620
        SizeToContent = SizeToContent.Height
        ResizeMode = ResizeMode.NoResize
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        ShowInTaskbar = False
        Background = _role("SurfaceWindow")
        Foreground = _role("TextPrimary")

        Dim layout As New StackPanel() With {.Margin = New Thickness(12)}
        Dim mark As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 0, 8)}
        LanguageBox.Content = T("corner.language")
        LanguageBox.Foreground = _role("TextPrimary")
        LanguageBox.VerticalAlignment = VerticalAlignment.Center
        LanguageSide.Items.Add(T("corner.left"))
        LanguageSide.Items.Add(T("corner.right"))
        AutomationProperties.SetName(LanguageSide, T("corner.language"))
        mark.Children.Add(LanguageBox)
        mark.Children.Add(LanguageSide)
        layout.Children.Add(mark)

        Dim marks As New WrapPanel() With {.Margin = New Thickness(0, 0, 0, 8)}
        For Each entry In CornerSet.Marks
            Dim id = entry
            ' Without CyrFlip the lamp is not in the list (FILEDO-0977).
            If id = CornerSet.AvailabilityMark AndAlso Not _window.AvailabilityLampOffered Then Continue For
            If id = CornerSet.HistoryMark AndAlso Not _window.ClipboardHistoryOffered Then Continue For
            Dim box As New CheckBox() With {.Content = T(id), .Foreground = _role("TextPrimary"), .Margin = New Thickness(0, 0, 14, 4)}
            AddHandler box.Click, Sub()
                                      _window.Corners.SetMark(id, box.IsChecked.GetValueOrDefault())
                                      Changed(_window.Corners.Mark(id))
                                  End Sub
            MarkBoxes.Add(id, box)
            marks.Children.Add(box)
        Next
        layout.Children.Add(marks)

        Dim lists As New Grid()
        lists.ColumnDefinitions.Add(New ColumnDefinition())
        lists.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(8)})
        lists.ColumnDefinitions.Add(New ColumnDefinition())
        AddList(lists, LeftList, True, 0)
        AddList(lists, RightList, False, 2)
        layout.Children.Add(lists)

        Dim buttons As New WrapPanel() With {.Margin = New Thickness(0, 8, 0, 0)}
        Dim add = MakeButton("corner.add", Sub() Return)
        AddHandler add.Click, Sub() ShowAddMenu(add)
        buttons.Children.Add(add)
        For Each entry In {"basic", "full"}
            Dim kind = entry
            buttons.Children.Add(MakeButton("corner.set." & kind & "Button", Sub()
                                                                                _window.TakeCornerSet(kind)
                                                                                Fill(Nothing)
                                                                            End Sub))
        Next
        buttons.Children.Add(MakeButton("corner.up", Sub() ChangeSelected(Sub(i) _window.Corners.Step(i, -1))))
        buttons.Children.Add(MakeButton("corner.down", Sub() ChangeSelected(Sub(i) _window.Corners.Step(i, 1))))
        buttons.Children.Add(MakeButton("corner.toOther", Sub() ChangeSelected(Sub(i) _window.Corners.Move(i, Not _window.Corners.IsLeft(i)))))
        buttons.Children.Add(MakeButton("corner.hide", Sub() ChangeSelected(Sub(i) _window.Corners.Remove(i))))
        Dim close = MakeButton("corner.close", Sub() Me.Close())
        close.IsCancel = True
        buttons.Children.Add(close)
        layout.Children.Add(buttons)
        Content = layout

        AddHandler LanguageBox.Click, Sub() SetLanguage()
        AddHandler LanguageSide.SelectionChanged, Sub()
                                                      If Not _filling AndAlso LanguageBox.IsChecked = True Then SetLanguage()
                                                  End Sub
        Fill(Nothing)
    End Sub

    Private Function T(key As String) As String
        Return CommanderText.T(key, _lang)
    End Function

    Private Function MakeButton(key As String, run As Action) As Button
        Dim b As New Button() With {
            .Content = T(key), .Padding = New Thickness(8, 3, 8, 3), .Margin = New Thickness(0, 0, 6, 4),
            .Background = _role("Control"), .Foreground = _role("TextPrimary"), .BorderBrush = _role("Border")}
        AddHandler b.Click, Sub() run()
        Return b
    End Function

    Private Sub AddList(grid As Grid, list As ListBox, left As Boolean, column As Integer)
        Dim title = T(If(left, "corner.left", "corner.right"))
        Dim side As New DockPanel()
        Dim head As New TextBlock() With {.Text = title, .Foreground = _role("TextMuted")}
        DockPanel.SetDock(head, Dock.Top)
        side.Children.Add(head)
        list.Background = _role("SurfaceSunken")
        list.Foreground = _role("TextPrimary")
        list.BorderBrush = _role("Border")
        AutomationProperties.SetName(list, title)
        side.Children.Add(list)
        System.Windows.Controls.Grid.SetColumn(side, column)
        grid.Children.Add(side)
        ' One list has the selection at a time, so the buttons know which item they act on.
        AddHandler list.SelectionChanged, Sub()
                                              Dim other = If(left, RightList, LeftList)
                                              If list.SelectedIndex >= 0 Then other.SelectedIndex = -1
                                          End Sub
        list.AllowDrop = True
        AddHandler list.PreviewMouseLeftButtonDown, Sub(s, e) _dragStart = e.GetPosition(Me)
        AddHandler list.PreviewMouseLeftButtonUp, Sub(s, e) _dragStart = Nothing
        AddHandler list.PreviewMouseMove, Sub(s, e)
                                              If _dragStart Is Nothing OrElse e.LeftButton <> MouseButtonState.Pressed Then Return
                                              If (e.GetPosition(Me) - _dragStart.Value).Length < SystemParameters.MinimumVerticalDragDistance Then Return
                                              _dragStart = Nothing
                                              Dim item = Selected()
                                              If item IsNot Nothing Then DragDrop.DoDragDrop(list, New DataObject("filedo.corner", item), DragDropEffects.Move)
                                          End Sub
        AddHandler list.Drop, Sub(s, e)
                                  Dim item = TryCast(e.Data.GetData("filedo.corner"), BarItem)
                                  If item Is Nothing Then Return
                                  Dim over = TryCast(ItemsControl.ContainerFromElement(list, DirectCast(e.OriginalSource, DependencyObject)), ListBoxItem)
                                  _window.Corners.Move(item, left, TryCast(over?.Tag, BarItem))
                                  Changed(item)
                              End Sub
    End Sub

    Friend Function Selected() As BarItem
        Return TryCast(TryCast(If(LeftList.SelectedItem, RightList.SelectedItem), ListBoxItem)?.Tag, BarItem)
    End Function

    Friend Sub Fill(keep As BarItem)
        _filling = True
        For Each pair In {(List:=LeftList, Items:=_window.Corners.Left), (List:=RightList, Items:=_window.Corners.Right)}
            pair.List.Items.Clear()
            For Each item In pair.Items
                Dim name = _window.CornerName(item)
                Dim row As New ListBoxItem() With {.Content = name.Replace("_", "__"), .Tag = item}
                pair.List.Items.Add(row)
                If item Is keep Then row.IsSelected = True
            Next
        Next
        Dim mark = _window.Corners.Language()
        LanguageBox.IsChecked = mark IsNot Nothing
        LanguageSide.SelectedIndex = If(mark Is Nothing OrElse _window.Corners.IsLeft(mark), 0, 1)
        For Each pair In MarkBoxes
            pair.Value.IsChecked = _window.Corners.Mark(pair.Key) IsNot Nothing
        Next
        _filling = False
    End Sub

    Private Sub Changed(keep As BarItem)
        _window.CornersChanged()
        Fill(keep)
    End Sub

    Private Sub SetLanguage()
        _window.Corners.SetLanguage(LanguageBox.IsChecked.GetValueOrDefault(), LanguageSide.SelectedIndex <> 1)
        Changed(_window.Corners.Language())
    End Sub

    Private Sub ChangeSelected(change As Action(Of BarItem))
        Dim item = Selected()
        If item Is Nothing Then Return
        change(item)
        Changed(item)
    End Sub

    ' A new button starts in the right corner: the side that calls.
    Friend Sub Add(item As BarItem)
        If item Is Nothing Then Return
        _window.Corners.Right.Add(item)
        Changed(item)
    End Sub

    Private Sub ShowAddMenu(under As Button)
        Dim menu As New ContextMenu()
        AddLine(menu.Items, T("corner.add.command"), Sub() AddCommand())
        AddLine(menu.Items, T("corner.add.program"), Sub()
                                                         Dim dialog As New Microsoft.Win32.OpenFileDialog() With {.Filter = T("bars.browse.filter"), .CheckFileExists = True}
                                                         If dialog.ShowDialog(Me) = True Then Add(BarEdits.ButtonFromPath(dialog.FileName))
                                                     End Sub)
        AddLine(menu.Items, T("corner.add.folder"), Sub()
                                                        Dim dialog As New Microsoft.Win32.OpenFolderDialog()
                                                        If dialog.ShowDialog(Me) = True Then Add(BarEdits.ButtonFromPath(dialog.FolderName))
                                                    End Sub)
        AddLine(menu.Items, T("corner.add.chain"), Sub() AddChain())
        Dim own = _window.BarSet?.UserCommands
        If own IsNot Nothing AndAlso own.Count > 0 Then
            Dim group As New MenuItem() With {.Header = T("corner.add.own")}
            For Each entry In own
                Dim command = entry
                AddLine(group.Items, command.Name, Sub() Add(BarItem.Button(ButtonKind.UserCommand, command.Id, caption:=command.Name)))
            Next
            menu.Items.Add(group)
        End If
        menu.PlacementTarget = under
        menu.IsOpen = True
    End Sub

    Private Shared Sub AddLine(items As ItemCollection, header As String, run As Action)
        Dim mi As New MenuItem() With {.Header = header.Replace("_", "__")}
        AddHandler mi.Click, Sub() run()
        items.Add(mi)
    End Sub

    ' Every command of Commander, FileDO's and the owner's programs' functions included.
    Private Sub AddCommand()
        Dim rows = _window.Actions.All.Where(Function(a) Not a.IsHeld AndAlso a.Id <> CornerSet.LanguageId AndAlso a.CanRun).
            Select(Function(a) Tuple.Create(a, a.Name(_lang), _window.Bindings.KeyText(a.Id))).
            OrderBy(Function(t) t.Item2, StringComparer.CurrentCultureIgnoreCase).ToList()
        Dim list As New CommandListWindow(rows, _lang, _role, classicScheme:=_window.ClassicDialogScheme) With {.Owner = Me, .FontFamily = FontFamily}
        If list.ShowDialog() = True AndAlso list.Chosen IsNot Nothing Then Add(BarItem.Button(ButtonKind.Action, list.Chosen.Id))
    End Sub

    Private Sub AddChain()
        Dim dialog As New Microsoft.Win32.OpenFileDialog() With {
            .Filter = "*" & ChainFiles.Ending & "|*" & ChainFiles.Ending, .CheckFileExists = True,
            .InitialDirectory = Path.Combine(_window.BarSet.Folder, ChainFiles.FolderName)}
        If dialog.ShowDialog(Me) <> True Then Return
        ' A chain in "chains" beside the settings is kept by its bare name, so it travels with them.
        Dim name = Path.GetFileName(dialog.FileName)
        Dim target = If(String.Equals(ChainFiles.Resolve(_window.BarSet.Folder, name), dialog.FileName, StringComparison.OrdinalIgnoreCase), name, dialog.FileName)
        Add(BarItem.Button(ButtonKind.Chain, target, caption:=name.Replace(ChainFiles.Ending, "")))
    End Sub

End Class
