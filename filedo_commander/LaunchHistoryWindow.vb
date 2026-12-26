Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Windows.Automation

Public Enum LaunchUse
    Start
    StartAsAdmin
    ShowInPanel
    BarButton
End Enum

' FILEDO-0979: "All started programs.." - filter, start, start as administrator, show, pin, make a bar
' button, remove.
Public NotInheritable Class LaunchHistoryWindow
    Inherits Window

    Public ReadOnly Property Filter As TextBox
    Friend ReadOnly Property ProgramsOnly As CheckBox
    Public ReadOnly Property Entries As ListBox
    Public Property Chosen As LaunchEntry
    Public Property ChosenUse As LaunchUse

    Private ReadOnly _window As CommanderWindow
    Private ReadOnly _history As LaunchHistory
    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _adminButton As Button
    Private ReadOnly _pinButton As Button
    Private ReadOnly _itemButtons As New List(Of Button)()

    Friend Sub New(window As CommanderWindow, history As LaunchHistory, lang As String, role As Func(Of String, Brush))
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New System.Windows.Interop.WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        _window = window
        _history = history
        _lang = lang
        _role = role
        Title = T("launches.title")
        Width = SystemParameters.WorkArea.Width * 0.5
        Height = SystemParameters.WorkArea.Height * 0.6
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        ShowInTaskbar = False
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")

        Dim root As New DockPanel() With {.Margin = New Thickness(10)}
        Dim top As New DockPanel() With {.Margin = New Thickness(0, 0, 0, 8)}
        ProgramsOnly = New CheckBox() With {.Content = T("launches.programsOnly"), .Foreground = role("TextPrimary"),
                                            .VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(8, 0, 0, 0)}
        DockPanel.SetDock(ProgramsOnly, Dock.Right)
        top.Children.Add(ProgramsOnly)
        Filter = New TextBox() With {.Background = role("SurfaceRaised"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(Filter, T("histwin.filter"))
        top.Children.Add(Filter)
        DockPanel.SetDock(top, Dock.Top)
        root.Children.Add(top)

        Dim buttons As New WrapPanel() With {.HorizontalAlignment = HorizontalAlignment.Right, .Margin = New Thickness(0, 8, 0, 0)}
        Dim start = ItemButton("launches.start", Sub() Choose(LaunchUse.Start))
        start.IsDefault = True
        buttons.Children.Add(start)
        _adminButton = ItemButton("launches.admin", Sub() Choose(LaunchUse.StartAsAdmin))
        buttons.Children.Add(_adminButton)
        buttons.Children.Add(ItemButton("launches.show", Sub() Choose(LaunchUse.ShowInPanel)))
        _pinButton = ItemButton("pin.add", Sub()
                                               Dim entry = Selected()
                                               If entry Is Nothing Then Return
                                               _history.SetPinned(entry, Not entry.Pinned)
                                               Fill(entry)
                                           End Sub)
        buttons.Children.Add(_pinButton)
        buttons.Children.Add(ItemButton("launches.barButton", Sub() Choose(LaunchUse.BarButton)))
        buttons.Children.Add(ItemButton("launches.remove", Sub()
                                                               Dim entry = Selected()
                                                               If entry Is Nothing Then Return
                                                               _history.Remove(entry)
                                                               Fill(Nothing)
                                                           End Sub))
        Dim close = NewButton("histwin.close", Sub() DialogResult = False)
        close.IsCancel = True
        buttons.Children.Add(close)
        DockPanel.SetDock(buttons, Dock.Bottom)
        root.Children.Add(buttons)

        Entries = New ListBox() With {.Background = role("SurfaceRaised"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(Entries, Title)
        AddHandler Entries.SelectionChanged, Sub() ShowState()
        AddHandler Entries.MouseDoubleClick, Sub() Choose(LaunchUse.Start)
        root.Children.Add(Entries)
        Content = root

        AddHandler Filter.TextChanged, Sub() Fill(Nothing)
        AddHandler ProgramsOnly.Click, Sub() Fill(Selected())
        AddHandler Filter.PreviewKeyDown, AddressOf OnFilterKey
        AddHandler Loaded, Sub() Filter.Focus()
        Fill(Nothing)
    End Sub

    Private Function T(key As String) As String
        Return CommanderText.T(key, _lang)
    End Function

    Private Function NewButton(key As String, run As Action) As Button
        Dim button As New Button() With {.Content = T(key), .Margin = New Thickness(0, 0, 4, 4), .Padding = New Thickness(8, 2, 8, 2),
                                         .Background = _role("Control"), .Foreground = _role("TextPrimary"), .BorderBrush = _role("Border")}
        AddHandler button.Click, Sub() run()
        Return button
    End Function

    ' A button that acts on the selected entry.
    Private Function ItemButton(key As String, run As Action) As Button
        Dim button = NewButton(key, run)
        _itemButtons.Add(button)
        Return button
    End Function

    ' Every typed word must be in the name, the target, the parameters or the folder. Pinned first.
    Friend Sub Fill(keep As LaunchEntry)
        Dim words = Filter.Text.Split(" "c, StringSplitOptions.RemoveEmptyEntries)
        Dim all = _history.Entries()
        Entries.Items.Clear()
        For Each entry In all.OrderByDescending(Function(e) e.Pinned)
            If ProgramsOnly.IsChecked = True AndAlso Not entry.IsProgram Then Continue For
            Dim searched = String.Join(vbLf, {entry.Name, entry.Target, entry.Arguments, entry.Folder}.Concat(entry.Paths))
            If Not words.All(Function(w) searched.IndexOf(w, StringComparison.CurrentCultureIgnoreCase) >= 0) Then Continue For
            Dim missing = _window.LaunchMissing(entry)
            Dim line = If(entry.Pinned, "📌 ", "") & entry.Name
            Dim facts = String.Join("   ", {CommanderWindow.LaunchFolderText(entry),
                                            entry.Last.ToString("g", CultureInfo.CurrentCulture),
                                            String.Format(T("launches.count"), entry.Count),
                                            If(missing, T("launches.notFound"), "")}.Where(Function(s) s.Length > 0))
            Dim text As New TextBlock()
            text.Inlines.Add(New System.Windows.Documents.Run(line))
            text.Inlines.Add(New System.Windows.Documents.Run("   " & facts) With {.Foreground = _role("TextMuted")})
            If missing Then text.Foreground = _role("TextMuted")
            Dim item As New ListBoxItem() With {.Tag = entry, .Content = text}
            AutomationProperties.SetName(item, line & ", " & facts)
            Entries.Items.Add(item)
            If keep IsNot Nothing AndAlso entry.SameStart(keep) Then Entries.SelectedItem = item
        Next
        If Entries.Items.Count = 0 Then
            Entries.Items.Add(New ListBoxItem() With {.IsEnabled = False, .Content = T(If(all.Count = 0, "launches.empty", "histwin.none"))})
        ElseIf Entries.SelectedItem Is Nothing Then
            Entries.SelectedIndex = 0
        End If
        ShowState()
    End Sub

    Friend Function Selected() As LaunchEntry
        Return TryCast(TryCast(Entries.SelectedItem, ListBoxItem)?.Tag, LaunchEntry)
    End Function

    Private Sub ShowState()
        Dim entry = Selected()
        For Each b In _itemButtons
            b.IsEnabled = entry IsNot Nothing
        Next
        _adminButton.IsEnabled = entry IsNot Nothing AndAlso entry.Kind <> LaunchKind.UserCommand AndAlso entry.Kind <> LaunchKind.ProgramFunction
        _pinButton.Content = T(If(entry IsNot Nothing AndAlso entry.Pinned, "pin.remove", "pin.add"))
    End Sub

    Private Sub OnFilterKey(sender As Object, e As KeyEventArgs)
        Dim delta = If(e.Key = Key.Down, 1, If(e.Key = Key.Up, -1, 0))
        If delta = 0 Then Return
        e.Handled = True
        Dim index = Entries.SelectedIndex + delta
        If index < 0 OrElse index >= Entries.Items.Count Then Return
        Entries.SelectedIndex = index
        Entries.ScrollIntoView(Entries.SelectedItem)
    End Sub

    Private Sub Choose(use As LaunchUse)
        Dim entry = Selected()
        If entry Is Nothing Then Return
        Chosen = entry
        ChosenUse = use
        DialogResult = True
    End Sub
End Class
