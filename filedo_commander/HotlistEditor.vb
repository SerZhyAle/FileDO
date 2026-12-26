Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation

' The hotlist editor (FILEDO-0401, "Edit hotlist.." in the Ctrl+D menu): the pane below with OK and
' Cancel. OK keeps the result; Cancel leaves the hotlist as it was. The settings window's Hotlist
' page (FILEDO-0467) shows the same pane, keeping each change at once.
Public NotInheritable Class HotlistEditor
    Inherits Window

    Private ReadOnly _pane As HotlistPane
    Private ReadOnly _lang As String

    Public Sub New(hotlist As Hotlist, currentFolder As String, lang As String, role As Func(Of String, Brush))
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New System.Windows.Interop.WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        _lang = lang
        Title = CommanderText.T("hed.title", lang)
        Width = SystemParameters.WorkArea.Width * 0.4
        Height = SystemParameters.WorkArea.Height * 0.55
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        ShowInTaskbar = False
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")

        Dim root As New DockPanel() With {.Margin = New Thickness(10)}
        Dim okCancel As New StackPanel() With {.Orientation = Orientation.Horizontal, .HorizontalAlignment = HorizontalAlignment.Right,
                                               .Margin = New Thickness(0, 8, 0, 0)}
        Dim ok As New Button() With {.Content = CommanderText.T("hed.ok", lang), .Margin = New Thickness(0, 0, 4, 4),
                                     .Padding = New Thickness(8, 2, 8, 2), .IsDefault = True}
        AddHandler ok.Click, Sub() DialogResult = True
        Dim cancel As New Button() With {.Content = CommanderText.T("hed.cancel", lang), .Margin = New Thickness(0, 0, 4, 4),
                                         .Padding = New Thickness(8, 2, 8, 2), .IsCancel = True}
        okCancel.Children.Add(ok)
        okCancel.Children.Add(cancel)
        DockPanel.SetDock(okCancel, Dock.Bottom)
        root.Children.Add(okCancel)
        _pane = New HotlistPane(hotlist, Function() currentFolder, lang, role)
        root.Children.Add(_pane)
        Content = root
    End Sub

    Public ReadOnly Property Result As Hotlist
        Get
            Return _pane.Result
        End Get
    End Property

    Public ReadOnly Property Lines As ListBox
        Get
            Return _pane.Lines
        End Get
    End Property

    ' How a line reads in the list: indented by its level, with its key letter and folder.
    Public Shared Function Describe(line As HotlistLine, lang As String) As String
        Return HotlistPane.Describe(line, lang)
    End Function

    Friend Sub Insert(line As HotlistLine)
        _pane.Insert(line)
    End Sub

    Friend Sub MoveSelected(direction As Integer)
        _pane.MoveSelected(direction)
    End Sub

    Friend Sub ShiftSelected(delta As Integer)
        _pane.ShiftSelected(delta)
    End Sub

    Friend Sub RemoveSelected()
        _pane.RemoveSelected()
    End Sub

    Friend Sub SelectLine(index As Integer)
        _pane.SelectLine(index)
    End Sub
End Class

' The lines of the hotlist with their level, and fields for the selected line - name, folder and key
' letter. Lines are added as entries, sub-menus or separators, moved up and down, and moved into or
' out of the sub-menu above. Changed follows every edit.
Public NotInheritable Class HotlistPane
    Inherits DockPanel

    Public Property Result As Hotlist
    Public ReadOnly Property Lines As ListBox

    Public Event Changed As EventHandler

    Private ReadOnly _lang As String
    Private ReadOnly _currentFolder As Func(Of String)
    Private ReadOnly _titleBox As TextBox
    Private ReadOnly _folderBox As TextBox
    Private ReadOnly _keyBox As TextBox
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _ink As Brush
    Private _loading As Boolean

    Public Sub New(hotlist As Hotlist, currentFolder As Func(Of String), lang As String, role As Func(Of String, Brush))
        Result = hotlist
        _lang = lang
        _currentFolder = currentFolder
        _role = role
        _ink = role("TextPrimary")

        Dim fields As New Grid() With {.Margin = New Thickness(0, 8, 0, 0)}
        fields.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        fields.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        fields.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        _titleBox = AddField(fields, 0, "hed.name")
        _folderBox = AddField(fields, 1, "hed.folder")
        _keyBox = AddField(fields, 2, "hed.key")
        _keyBox.MaxLength = 1
        _keyBox.HorizontalAlignment = HorizontalAlignment.Left
        _keyBox.Width = 40
        Dim current = NewButton("hed.current", Sub() _folderBox.Text = If(_currentFolder(), ""))
        current.Margin = New Thickness(4, 2, 0, 2)
        Grid.SetRow(current, 1)
        Grid.SetColumn(current, 2)
        fields.Children.Add(current)
        AddHandler _titleBox.TextChanged, Sub() FieldsChanged()
        AddHandler _folderBox.TextChanged, Sub() FieldsChanged()
        AddHandler _keyBox.TextChanged, Sub() FieldsChanged()
        DockPanel.SetDock(fields, Dock.Bottom)
        Children.Add(fields)

        Dim actions As New StackPanel() With {.Margin = New Thickness(8, 0, 0, 0)}
        actions.Children.Add(NewButton("hed.addentry", Sub() Insert(New HotlistLine() With {.Kind = HotlistKind.Entry,
            .Title = PanelTab.FolderName(_currentFolder()), .Folder = If(_currentFolder(), "")})))
        actions.Children.Add(NewButton("hed.addsub", Sub() Insert(New HotlistLine() With {.Kind = HotlistKind.SubMenu,
            .Title = CommanderText.T("hed.newsub", _lang)})))
        actions.Children.Add(NewButton("hed.addsep", Sub() Insert(New HotlistLine() With {.Kind = HotlistKind.Separator})))
        actions.Children.Add(NewButton("hed.up", Sub() MoveSelected(-1)))
        actions.Children.Add(NewButton("hed.down", Sub() MoveSelected(1)))
        actions.Children.Add(NewButton("hed.in", Sub() ShiftSelected(1)))
        actions.Children.Add(NewButton("hed.out", Sub() ShiftSelected(-1)))
        actions.Children.Add(NewButton("hed.remove", Sub() RemoveSelected()))
        DockPanel.SetDock(actions, Dock.Right)
        Children.Add(actions)

        Lines = New ListBox()
        Lines.Background = role("SurfaceRaised")
        Lines.Foreground = _ink
        AutomationProperties.SetName(Lines, CommanderText.T("hed.title", lang))
        AddHandler Lines.SelectionChanged, Sub() LoadFields()
        Children.Add(Lines)
        Refill(0)
    End Sub

    Private Function NewButton(key As String, action As Action) As Button
        Dim b As New Button() With {
            .Content = CommanderText.T(key, _lang),
            .Margin = New Thickness(0, 0, 4, 4),
            .Padding = New Thickness(10, 4, 10, 4),
            .Background = _role("Control"),
            .Foreground = _ink,
            .BorderBrush = _role("Border"),
            .BorderThickness = New Thickness(1),
            .HorizontalContentAlignment = HorizontalAlignment.Center,
            .VerticalContentAlignment = VerticalAlignment.Center,
            .Template = FlatButtons.Template
        }
        AddHandler b.Click, Sub() action()
        Return b
    End Function

    Private Function AddField(grid As Grid, row As Integer, key As String) As TextBox
        grid.RowDefinitions.Add(New RowDefinition() With {.Height = GridLength.Auto})
        Dim label As New Label() With {.Content = CommanderText.T(key, _lang), .Foreground = _ink}
        Dim box As New TextBox() With {.Margin = New Thickness(0, 2, 4, 2)}
        label.Target = box
        AutomationProperties.SetName(box, CommanderText.T(key, _lang))
        Grid.SetRow(label, row)
        Grid.SetRow(box, row)
        Grid.SetColumn(box, 1)
        grid.Children.Add(label)
        grid.Children.Add(box)
        Return box
    End Function

    Private ReadOnly Property Selected As Integer
        Get
            Return Lines.SelectedIndex
        End Get
    End Property

    ' How a line reads in the list: indented by its level, with its key letter and folder.
    Public Shared Function Describe(line As HotlistLine, lang As String) As String
        Dim indent = New String(" "c, line.Level * 4)
        Select Case line.Kind
            Case HotlistKind.Separator
                Return indent & "———— " & CommanderText.T("hed.separator", lang)
            Case HotlistKind.SubMenu
                Return indent & "▸ " & line.Title & If(line.KeyLetter.Length > 0, "   [" & line.KeyLetter & "]", "")
            Case Else
                Return indent & line.Title & If(line.KeyLetter.Length > 0, "   [" & line.KeyLetter & "]", "") & "   -   " & line.Folder &
                    If(line.FromTc, "   " & CommanderText.T("hed.fromTc", lang), "")
        End Select
    End Function

    Private Sub Refill(select_ As Integer)
        Result.Normalize()
        _loading = True
        Try
            Lines.Items.Clear()
            For Each line In Result.Lines
                Lines.Items.Add(Describe(line, _lang))
            Next
            If Result.Lines.Count > 0 Then Lines.SelectedIndex = Math.Max(0, Math.Min(Result.Lines.Count - 1, select_))
        Finally
            _loading = False
        End Try
        LoadFields()
    End Sub

    Private Sub LoadFields()
        If _loading Then Return
        _loading = True
        Try
            Dim i = Selected
            Dim line = If(i >= 0 AndAlso i < Result.Lines.Count, Result.Lines(i), Nothing)
            Dim isEntry = line IsNot Nothing AndAlso line.Kind = HotlistKind.Entry
            Dim hasTitle = line IsNot Nothing AndAlso line.Kind <> HotlistKind.Separator
            _titleBox.Text = If(hasTitle, line.Title, "")
            _folderBox.Text = If(isEntry, line.Folder, "")
            _keyBox.Text = If(hasTitle, line.KeyLetter, "")
            _titleBox.IsEnabled = hasTitle
            _keyBox.IsEnabled = hasTitle
            _folderBox.IsEnabled = isEntry
        Finally
            _loading = False
        End Try
    End Sub

    Private Sub FieldsChanged()
        If _loading Then Return
        Dim i = Selected
        If i < 0 OrElse i >= Result.Lines.Count Then Return
        Dim line = Result.Lines(i)
        If line.Kind = HotlistKind.Separator Then Return
        line.Title = _titleBox.Text
        line.KeyLetter = HotlistLine.CleanKey(_keyBox.Text)
        If line.Kind = HotlistKind.Entry Then line.Folder = _folderBox.Text
        _loading = True
        Try
            Lines.Items(i) = Describe(line, _lang)
            Lines.SelectedIndex = i
        Finally
            _loading = False
        End Try
        RaiseEvent Changed(Me, EventArgs.Empty)
    End Sub

    ' A new line goes after the selected one, at its level (inside a sub-menu when the selection is one).
    Friend Sub Insert(line As HotlistLine)
        Dim i = Selected
        If i >= 0 AndAlso i < Result.Lines.Count Then
            Dim at = Result.Lines(i)
            line.Level = at.Level + If(at.Kind = HotlistKind.SubMenu, 1, 0)
            Result.Lines.Insert(i + 1, line)
            Refill(i + 1)
        Else
            line.Level = 0
            Result.Lines.Add(line)
            Refill(Result.Lines.Count - 1)
        End If
        RaiseEvent Changed(Me, EventArgs.Empty)
    End Sub

    ' Moves the selected line (with a sub-menu's lines) one place up or down among its neighbours.
    Friend Sub MoveSelected(direction As Integer)
        Dim i = Selected
        If i < 0 Then Return
        Dim block = BlockLength(i)
        If direction < 0 Then
            If i = 0 Then Return
            Dim moved = Result.Lines.GetRange(i, block)
            Result.Lines.RemoveRange(i, block)
            Result.Lines.InsertRange(i - 1, moved)
            Refill(i - 1)
            RaiseEvent Changed(Me, EventArgs.Empty)
        Else
            Dim after = i + block
            If after >= Result.Lines.Count Then Return
            Dim nextBlock = BlockLength(after)
            Dim moved = Result.Lines.GetRange(i, block)
            Result.Lines.RemoveRange(i, block)
            Result.Lines.InsertRange(i + nextBlock, moved)
            Refill(i + nextBlock)
            RaiseEvent Changed(Me, EventArgs.Empty)
        End If
    End Sub

    ' Into (+1) or out of (-1) the sub-menu above; a sub-menu takes its lines along.
    Friend Sub ShiftSelected(delta As Integer)
        Dim i = Selected
        If i < 0 Then Return
        Dim block = BlockLength(i)
        For k = i To i + block - 1
            Result.Lines(k).Level = Math.Max(0, Result.Lines(k).Level + delta)
        Next
        Refill(i)
        RaiseEvent Changed(Me, EventArgs.Empty)
    End Sub

    Friend Sub RemoveSelected()
        Dim i = Selected
        If i < 0 Then Return
        Result.Lines.RemoveRange(i, BlockLength(i))
        Refill(i)
        RaiseEvent Changed(Me, EventArgs.Empty)
    End Sub

    ' A line and, for a sub-menu, every deeper line after it.
    Private Function BlockLength(i As Integer) As Integer
        Dim level = Result.Lines(i).Level
        Dim n = 1
        If Result.Lines(i).Kind = HotlistKind.SubMenu Then
            While i + n < Result.Lines.Count AndAlso Result.Lines(i + n).Level > level
                n += 1
            End While
        End If
        Return n
    End Function

    Friend Sub SelectLine(index As Integer)
        Lines.SelectedIndex = index
    End Sub

    ' The list as it now stands elsewhere; the selection stays where it was.
    Public Sub Load(hotlist As Hotlist)
        Dim was = Selected
        Result = hotlist
        Refill(Math.Max(0, was))
    End Sub
End Class
