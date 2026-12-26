Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation

' The full folder history (FILEDO-0583, "All history.." in the history menu): every folder either panel
' showed, newest first, filtered as one types. Enter or a double click opens the folder in the active
' panel; it can also go to a new tab, or be pinned and unpinned here.
Public NotInheritable Class HistoryWindow
    Inherits Window

    Public ReadOnly Property Filter As TextBox
    Friend ReadOnly Property FilterHint As TextBlock
    Friend ReadOnly Property OpenButton As Button
    Friend ReadOnly Property HelpButton As Button
    Public ReadOnly Property Entries As ListBox
    Public Property Chosen As String
    Public Property InNewTab As Boolean

    Private ReadOnly _folders As List(Of String)
    Private ReadOnly _pins As PinnedFolders
    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _pinButton As Button

    Public Sub New(folders As List(Of String), pins As PinnedFolders, togglePin As Action(Of String), lang As String,
                   role As Func(Of String, Brush))
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New System.Windows.Interop.WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        _folders = folders
        _pins = pins
        _lang = lang
        _role = role
        Title = CommanderText.T("histwin.title", lang)
        Width = SystemParameters.WorkArea.Width * 0.4
        Height = SystemParameters.WorkArea.Height * 0.6
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        ShowInTaskbar = False
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")

        Dim root As New DockPanel() With {.Margin = New Thickness(10)}
        Dim filterBox As New Grid() With {.Margin = New Thickness(0, 0, 0, 8)}
        Filter = New TextBox() With {.Background = role("SurfaceRaised"),
                                     .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(Filter, CommanderText.T("histwin.filter", lang))
        FilterHint = New TextBlock() With {
            .Text = CommanderText.T("histwin.filterHint", lang),
            .IsHitTestVisible = False,
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(6, 0, 6, 0),
            .Foreground = role("TextMuted"),
            .Visibility = Visibility.Visible
        }
        filterBox.Children.Add(Filter)
        filterBox.Children.Add(FilterHint)
        DockPanel.SetDock(filterBox, Dock.Top)
        root.Children.Add(filterBox)

        Dim buttons As New WrapPanel() With {.HorizontalAlignment = HorizontalAlignment.Right, .Margin = New Thickness(0, 8, 0, 0)}
        OpenButton = NewButton("histwin.go", Sub() Choose(False))
        OpenButton.IsDefault = True
        buttons.Children.Add(OpenButton)
        buttons.Children.Add(NewButton("pin.newTab", Sub() Choose(True)))
        _pinButton = NewButton("pin.add", Sub()
                                              Dim folder = Selected()
                                              If folder Is Nothing Then Return
                                              togglePin(folder)
                                              Fill(folder)
                                          End Sub)
        buttons.Children.Add(_pinButton)
        Dim close = NewButton("histwin.close", Sub() DialogResult = False)
        close.IsCancel = True
        buttons.Children.Add(close)
        HelpButton = CommanderHelp.DialogHelp(Me, CommanderHelpContent.FolderHistory, lang, role)
        HelpButton.Margin = New Thickness(0, 0, 0, 4)
        HelpButton.Padding = New Thickness(8, 2, 8, 2)
        buttons.Children.Add(HelpButton)
        DockPanel.SetDock(buttons, Dock.Bottom)
        root.Children.Add(buttons)

        Entries = New ListBox() With {.Background = role("SurfaceRaised"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(Entries, Title)
        AddHandler Entries.SelectionChanged, Sub() ShowPinState()
        AddHandler Entries.MouseDoubleClick, Sub() Choose(False)
        root.Children.Add(Entries)
        Content = root

        AddHandler Filter.TextChanged, Sub()
                                           FilterHint.Visibility = If(String.IsNullOrEmpty(Filter.Text), Visibility.Visible, Visibility.Collapsed)
                                           Fill(Nothing)
                                       End Sub
        AddHandler Filter.PreviewKeyDown, AddressOf OnFilterKey
        AddHandler Loaded, Sub() Filter.Focus()
        Fill(Nothing)
    End Sub

    Private Function NewButton(key As String, run As Action) As Button
        Dim button As New Button() With {.Content = CommanderText.T(key, _lang), .Margin = New Thickness(0, 0, 4, 4),
                                         .Padding = New Thickness(8, 2, 8, 2),
                                         .Background = _role("Control"), .Foreground = _role("TextPrimary"), .BorderBrush = _role("Border")}
        AddHandler button.Click, Sub() run()
        Return button
    End Function

    ' Every typed word must be somewhere in the folder's path.
    Private Sub Fill(keep As String)
        Dim words = Filter.Text.Split(" "c, StringSplitOptions.RemoveEmptyEntries)
        Entries.Items.Clear()
        For Each folder In _folders
            If Not words.All(Function(w) folder.IndexOf(w, StringComparison.CurrentCultureIgnoreCase) >= 0) Then Continue For
            Dim pinned = _pins.IndexOf(folder) >= 0
            Dim item As New ListBoxItem() With {.Tag = folder,
                .Content = New TextBlock() With {.Text = If(pinned, "📌 ", "") & folder}}
            AutomationProperties.SetName(item, If(pinned, folder & ", " & CommanderText.T("pin.name", _lang), folder))
            Entries.Items.Add(item)
            If folder = keep Then Entries.SelectedItem = item
        Next
        If Entries.Items.Count = 0 Then
            Entries.Items.Add(New ListBoxItem() With {.IsEnabled = False,
                .Content = CommanderText.T(If(_folders.Count = 0, "history.empty", "histwin.none"), _lang)})
        ElseIf Entries.SelectedItem Is Nothing Then
            Entries.SelectedIndex = 0
        End If
        ShowPinState()
    End Sub

    Private Function Selected() As String
        Return TryCast(TryCast(Entries.SelectedItem, ListBoxItem)?.Tag, String)
    End Function

    Private Sub ShowPinState()
        Dim folder = Selected()
        Dim pinned = folder IsNot Nothing AndAlso _pins.IndexOf(folder) >= 0
        _pinButton.Content = CommanderText.T(If(pinned, "pin.remove", "pin.add"), _lang)
        _pinButton.IsEnabled = folder IsNot Nothing
    End Sub

    ' The arrows move in the list while the typing stays in the filter.
    Private Sub OnFilterKey(sender As Object, e As KeyEventArgs)
        Dim delta = If(e.Key = Key.Down, 1, If(e.Key = Key.Up, -1, 0))
        If delta = 0 Then Return
        e.Handled = True
        Dim index = Entries.SelectedIndex + delta
        If index < 0 OrElse index >= Entries.Items.Count Then Return
        Entries.SelectedIndex = index
        Entries.ScrollIntoView(Entries.SelectedItem)
    End Sub

    Private Sub Choose(newTab As Boolean)
        Dim folder = Selected()
        If folder Is Nothing Then Return
        Chosen = folder
        InNewTab = newTab
        DialogResult = True
    End Sub
End Class
