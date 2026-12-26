Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation

' The command list (Ctrl+Shift+P, FILEDO-0402): every action that fits the current selection, with
' its key; typing narrows the list by name or key, Enter runs the chosen one, Esc closes. The search
' box takes every key it can use (INPUT-CHORD item M); Up, Down and Enter move and choose.
Public NotInheritable Class CommandListWindow
    Inherits Window

    Public ReadOnly Property Search As TextBox
    Public ReadOnly Property Entries As ListBox
    Public Property Chosen As CommanderAction
    ' The chosen action is to be pinned to a bar, not run.
    Public Property PinChosen As Boolean

    Private ReadOnly _all As List(Of Tuple(Of CommanderAction, String, String))
    Private ReadOnly _lang As String

    ' rows: action, its name, its key text.
    Public Sub New(rows As List(Of Tuple(Of CommanderAction, String, String)), lang As String, role As Func(Of String, Brush),
                   Optional classicScheme As PanelScheme = Nothing)
        Dim pal = DialogPalette.Resolve(Nothing, role, classicScheme)
        FlatButtons.Dress(Me)
        RunDialogParts.ApplyControlResources(Me, pal)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New System.Windows.Interop.WindowInteropHelper(Me).Handle, pal.IsDarkTitleBar)
        _all = rows
        _lang = lang
        Title = CommanderText.T("act.app.commandList", lang)
        Width = 560
        Height = 420
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        ShowInTaskbar = False
        ResizeMode = ResizeMode.CanResizeWithGrip
        Background = pal.WindowSurface
        Foreground = pal.TextPrimary
        Dim layout As New DockPanel() With {.Margin = New Thickness(8)}
        Dim helpControl = CommanderHelp.DialogHelp(Me, CommanderHelpContent.CommandList, lang, pal.HelpRole)
        DockPanel.SetDock(helpControl, Dock.Top)
        helpControl.HorizontalAlignment = HorizontalAlignment.Right
        layout.Children.Add(helpControl)
        Search = New TextBox() With {.Margin = New Thickness(0, 0, 0, 6), .Background = pal.EditSurface, .Foreground = pal.EditText,
                                     .CaretBrush = pal.EditText, .BorderBrush = pal.Accent, .ToolTip = CommanderText.T("cmdlist.search", lang)}
        AutomationProperties.SetName(Search, CommanderText.T("cmdlist.search", lang))
        DockPanel.SetDock(Search, Dock.Top)
        layout.Children.Add(Search)
        ' FILEDO-0431: "Pin to a bar" puts the chosen action on a bar instead of running it.
        Dim pin As New Button() With {.Content = CommanderText.T("bars.pin", lang), .HorizontalAlignment = HorizontalAlignment.Right,
                                      .Padding = New Thickness(10, 2, 10, 2), .Margin = New Thickness(0, 6, 0, 0),
                                      .Background = pal.ButtonSurface, .Foreground = pal.ButtonText, .BorderBrush = pal.Border}
        AutomationProperties.SetName(pin, CommanderText.T("bars.pin", lang))
        AddHandler pin.Click, Sub()
                                  PinChosen = True
                                  Choose()
                              End Sub
        DockPanel.SetDock(pin, Dock.Bottom)
        layout.Children.Add(pin)
        Entries = New ListBox() With {.Background = pal.RaisedSurface, .Foreground = pal.TextPrimary, .BorderBrush = pal.Border}
        AutomationProperties.SetName(Entries, Title)
        layout.Children.Add(Entries)
        Content = layout
        AddHandler Search.TextChanged, Sub() Refill()
        AddHandler PreviewKeyDown, AddressOf OnKey
        AddHandler Entries.MouseDoubleClick, Sub() Choose()
        AddHandler Loaded, Sub() Search.Focus()
        Refill()
    End Sub

    ' The rows whose name or key holds every word typed.
    Public Sub Refill()
        Dim words = Search.Text.Split({" "c}, StringSplitOptions.RemoveEmptyEntries)
        Entries.Items.Clear()
        For Each row In _all
            Dim hay = row.Item2 & " " & row.Item3
            If words.All(Function(w) hay.IndexOf(w, StringComparison.CurrentCultureIgnoreCase) >= 0) Then
                Dim item As New ListBoxItem() With {.Tag = row.Item1,
                    .Content = If(row.Item3.Length = 0, row.Item2, row.Item2 & "    " & row.Item3)}
                AutomationProperties.SetName(item, If(row.Item3.Length = 0, row.Item2, row.Item2 & ", " & row.Item3))
                Entries.Items.Add(item)
            End If
        Next
        If Entries.Items.Count = 0 Then
            Entries.Items.Add(New ListBoxItem() With {.Content = CommanderText.T("cmdlist.none", _lang), .IsEnabled = False})
        Else
            Entries.SelectedIndex = 0
        End If
    End Sub

    Private Sub OnKey(sender As Object, e As KeyEventArgs)
        Select Case e.Key
            Case Key.Down
                If Entries.SelectedIndex < Entries.Items.Count - 1 Then Entries.SelectedIndex += 1
                Entries.ScrollIntoView(Entries.SelectedItem)
                e.Handled = True
            Case Key.Up
                If Entries.SelectedIndex > 0 Then Entries.SelectedIndex -= 1
                Entries.ScrollIntoView(Entries.SelectedItem)
                e.Handled = True
            Case Key.Enter
                Choose()
                e.Handled = True
            Case Key.Escape
                DialogResult = False
                e.Handled = True
        End Select
    End Sub

    Private Sub Choose()
        Dim item = TryCast(Entries.SelectedItem, ListBoxItem)
        Dim action = If(item Is Nothing, Nothing, TryCast(item.Tag, CommanderAction))
        If action Is Nothing Then Return
        Chosen = action
        DialogResult = True
    End Sub
End Class

' A one-line question for a name pattern (Gray + and -, "Show by pattern"). OK is the default answer;
' Esc and Cancel change nothing.
Public NotInheritable Class MaskPrompt
    Inherits Window

    Public ReadOnly Property Input As TextBox

    ' The saved masks (FILEDO-0467); Nothing when there are none.
    Public ReadOnly Property Saved As ListBox

    Public Sub New(titleKey As String, initial As String, lang As String, role As Func(Of String, Brush),
                   Optional masks As List(Of String) = Nothing, Optional labelKey As String = "mask.prompt",
                   Optional classicScheme As PanelScheme = Nothing)
        Dim pal = DialogPalette.Resolve(Nothing, role, classicScheme)
        FlatButtons.Dress(Me)
        RunDialogParts.ApplyControlResources(Me, pal)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New System.Windows.Interop.WindowInteropHelper(Me).Handle, pal.IsDarkTitleBar)
        Title = CommanderText.T(titleKey, lang).TrimEnd("."c)
        SizeToContent = SizeToContent.WidthAndHeight
        ResizeMode = ResizeMode.NoResize
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        ShowInTaskbar = False
        Background = pal.WindowSurface
        Foreground = pal.TextPrimary
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(New TextBlock() With {.Text = CommanderText.T(labelKey, lang), .Margin = New Thickness(0, 0, 0, 6)})
        Input = New TextBox() With {.Text = initial, .MinWidth = 320, .Background = pal.EditSurface, .Foreground = pal.EditText,
                                    .CaretBrush = pal.EditText, .BorderBrush = pal.Accent}
        AutomationProperties.SetName(Input, CommanderText.T(labelKey, lang))
        stack.Children.Add(Input)
        If masks IsNot Nothing AndAlso masks.Count > 0 Then
            Saved = New ListBox() With {.ItemsSource = masks, .MaxHeight = 160, .Margin = New Thickness(0, 6, 0, 0),
                                        .Background = If(pal.IsClassic, pal.WindowSurface, pal.EditSurface), .Foreground = pal.TextPrimary}
            If pal.IsClassic Then Saved.BorderBrush = pal.Border
            AutomationProperties.SetName(Saved, CommanderText.T("mask.saved", lang))
            AddHandler Saved.SelectionChanged, Sub() Input.Text = If(TryCast(Saved.SelectedItem, String), Input.Text)
            stack.Children.Add(Saved)
        End If
        Dim buttons As New StackPanel() With {.Orientation = Orientation.Horizontal, .HorizontalAlignment = HorizontalAlignment.Right,
                                              .Margin = New Thickness(0, 10, 0, 0)}
        Dim ok As New Button() With {.Content = CommanderText.T("hed.ok", lang), .IsDefault = True, .MinWidth = 80, .Margin = New Thickness(0, 0, 6, 0),
                                     .Background = pal.ButtonSurface, .Foreground = pal.ButtonText}
        Dim cancel As New Button() With {.Content = CommanderText.T("hed.cancel", lang), .IsCancel = True, .MinWidth = 80,
                                         .Background = pal.ButtonSurface, .Foreground = pal.ButtonText}
        If pal.IsClassic Then
            ok.BorderBrush = pal.Border
            cancel.BorderBrush = pal.Border
        End If
        AddHandler ok.Click, Sub() DialogResult = True
        buttons.Children.Add(ok)
        buttons.Children.Add(cancel)
        stack.Children.Add(buttons)
        Content = stack
        AddHandler Loaded, Sub()
                               Input.Focus()
                               Input.SelectAll()
                           End Sub
    End Sub

    ' The pattern typed, or Nothing when the question was cancelled.
    Public Shared Function Ask(owner As Window, titleKey As String, initial As String, lang As String, role As Func(Of String, Brush),
                               Optional masks As List(Of String) = Nothing, Optional labelKey As String = "mask.prompt") As String
        Dim prompt As New MaskPrompt(titleKey, initial, lang, role, masks, labelKey, classicScheme:=RunDialogParts.ClassicSchemeOf(owner)) With {.Owner = owner, .FontFamily = owner.FontFamily}
        Return If(prompt.ShowDialog() = True, prompt.Input.Text, Nothing)
    End Function
End Class
