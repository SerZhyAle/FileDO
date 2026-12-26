Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation
Imports System.Windows.Shapes

' The controls of the Colours page (FILEDO-0466): a small two-panel preview drawn in a scheme's own
' colours, the scheme list whose pointer position the preview follows, and the colour box (a swatch,
' "#RRGGBB" and the 16 classic colours). The first start screen (FILEDO-0804) draws the same preview
' with its own language.
Public NotInheritable Class SchemePreview
    Inherits Border

    ' The scheme the preview shows now.
    Public Property Shown As PanelScheme

    ' The language the sample labels speak; Nothing = the language FileDO speaks now.
    Public Property SampleLanguage As String

    Public Sub New()
        BorderThickness = New Thickness(1)
        BorderBrush = SystemColors.ActiveBorderBrush
        Margin = New Thickness(8, 0, 0, 0)
        Width = 248
        VerticalAlignment = VerticalAlignment.Top
        AutomationProperties.SetName(Me, CommanderText.T("look.preview"))
    End Sub

    ' The name of a user rule by its id (the window sets it from its rule list); the id itself when unset or unknown.
    Public Shared Property RuleName As Func(Of String, String)

    Public Sub Show(scheme As PanelScheme)
        Shown = scheme
        If scheme Is Nothing Then
            Child = Nothing
            Return
        End If
        Dim root As New StackPanel() With {.Background = scheme.Brush("surface")}
        Dim panels As New Grid()
        panels.ColumnDefinitions.Add(New ColumnDefinition())
        panels.ColumnDefinitions.Add(New ColumnDefinition())
        For side = 0 To 1
            Dim panel = MakePanel(scheme, side = 0, SampleLanguage)
            Grid.SetColumn(panel, side)
            panels.Children.Add(panel)
        Next
        root.Children.Add(panels)
        root.Children.Add(Line("C:\>", scheme.Brush("cmdline.text"), scheme.Brush("cmdline.surface")))
        root.Children.Add(Line("F3   F4   F5   F6   F7   F8", scheme.Brush("keybar.text"), scheme.Brush("keybar.surface")))
        Child = root
    End Sub

    Private Shared Function MakePanel(scheme As PanelScheme, active As Boolean, language As String) As FrameworkElement
        Dim cue = If(active, "panel.active", "panel.inactive")
        Dim rows As New StackPanel()
        Dim hasTitle = scheme.Has("title.active.surface") OrElse scheme.Has("title.active.text") OrElse
                       scheme.Has("title.inactive.surface") OrElse scheme.Has("title.inactive.text")
        If hasTitle Then
            Dim titleText = scheme.EffectiveBrush(If(active, "title.active.text", "title.inactive.text"), "header.text")
            Dim titleBack = scheme.EffectiveBrush(If(active, "title.active.surface", "title.inactive.surface"), "header.surface")
            rows.Children.Add(Line("C:\", titleText, titleBack))
        End If
        rows.Children.Add(Line(CommanderText.T("preview.header", language), scheme.Brush("header.text"), scheme.Brush("header.surface")))
        rows.Children.Add(Row(scheme, CommanderText.T("preview.folder", language), "folder", 0, False, False))
        rows.Children.Add(Row(scheme, CommanderText.T("preview.text", language), "text", 1, active, False))
        rows.Children.Add(Row(scheme, CommanderText.T("preview.picture", language), If(scheme.Has("kind.picture"), "kind.picture", "text"), 2, False, False))
        rows.Children.Add(Row(scheme, CommanderText.T("preview.marked", language), "mark.text", 3, False, True))
        rows.Children.Add(Row(scheme, CommanderText.T("preview.archive", language), If(scheme.Has("kind.archive"), "kind.archive", "text"), 4, False, False))
        ' One row per user-created rule the scheme names a colour for, in the rule's own name (FILEDO-1541).
        Dim index = 5
        For Each role In scheme.RuleRoles().Where(AddressOf PanelScheme.IsUserRuleRole)
            rows.Children.Add(Row(scheme, If(RuleName Is Nothing, role, RuleName(role)), role, index, False, False))
            index += 1
        Next
        Return New Border() With {
            .Child = rows, .BorderThickness = New Thickness(2),
            .BorderBrush = If(scheme.Has(cue), scheme.Brush(cue), If(active, SystemColors.HighlightBrush, scheme.Brush("frame")))}
    End Function

    Private Shared Function Row(scheme As PanelScheme, name As String, ink As String, index As Integer, cursor As Boolean, marked As Boolean) As FrameworkElement
        Dim back As Brush = If(index Mod 2 = 1 AndAlso scheme.Has("alternate"), scheme.Brush("alternate"), Brushes.Transparent)
        Dim text As Brush = scheme.Brush(ink)
        Dim frame As Brush = Brushes.Transparent
        If cursor Then
            If scheme.CursorFrame Then
                frame = scheme.Brush("cursor.frame")
            Else
                back = scheme.Brush("cursor.bar")
                text = scheme.Brush("cursor.text")
            End If
        End If
        Dim block As New TextBlock() With {.Text = name, .Foreground = text, .Margin = New Thickness(3, 0, 3, 0),
                                           .FontWeight = If(marked OrElse ink = "folder", FontWeights.Bold, FontWeights.Normal)}
        Return New Border() With {.Child = block, .Background = back, .BorderBrush = frame, .BorderThickness = New Thickness(1)}
    End Function

    Private Shared Function Line(value As String, text As Brush, back As Brush) As FrameworkElement
        Return New Border() With {.Background = back, .Child = New TextBlock() With {.Text = value, .Foreground = text, .Margin = New Thickness(4, 0, 4, 0)}}
    End Function

End Class

' The scheme list beside its preview: the pointer over a row shows that scheme, leaving the list shows
' the chosen one again, choosing a row (mouse or arrows) applies it.
Public NotInheritable Class SchemeChooser
    Inherits DockPanel

    Public ReadOnly Property List As ListBox
    Public ReadOnly Property Preview As SchemePreview
    Private ReadOnly _shownOf As Func(Of String, PanelScheme)
    Private _chosen As String
    Private _filling As Boolean

    ' shownOf: what a scheme draws with; choose: the row the user picked.
    Public Sub New(shownOf As Func(Of String, PanelScheme), choose As Action(Of String))
        _shownOf = shownOf
        Preview = New SchemePreview()
        DockPanel.SetDock(Preview, Dock.Right)
        Children.Add(Preview)
        List = New ListBox() With {.MinWidth = 260, .MaxHeight = 260}
        AutomationProperties.SetName(List, CommanderText.T("look.schemes"))
        AddHandler List.MouseLeave, Sub() Point(Nothing)
        AddHandler List.SelectionChanged, Sub()
                                              Dim item = TryCast(List.SelectedItem, ListBoxItem)
                                              If _filling OrElse item Is Nothing Then Return
                                              _chosen = CStr(item.Tag)
                                              choose(_chosen)
                                              Point(Nothing)
                                          End Sub
        Children.Add(List)
    End Sub

    ' The schemes (id and name) with the chosen one selected; filling never counts as a choice.
    Public Sub Fill(schemes As IEnumerable(Of Tuple(Of String, String)), chosen As String)
        _chosen = chosen
        _filling = True
        Try
            List.Items.Clear()
            For Each pair In schemes
                Dim id = pair.Item1
                Dim item As New ListBoxItem() With {.Content = Strip(_shownOf(id), pair.Item2), .Tag = id}
                AutomationProperties.SetName(item, pair.Item2)
                AddHandler item.MouseEnter, Sub() Point(id)
                List.Items.Add(item)
                If String.Equals(id, chosen, StringComparison.OrdinalIgnoreCase) Then List.SelectedItem = item
            Next
        Finally
            _filling = False
        End Try
        Point(Nothing)
    End Sub

    ' The preview follows the pointer; Nothing = back to the chosen scheme.
    Friend Sub Point(id As String)
        Preview.Show(_shownOf(If(id, _chosen)))
    End Sub

    Friend Shared Function Strip(scheme As PanelScheme, name As String) As Object
        Dim row As New StackPanel() With {.Orientation = Orientation.Horizontal}
        If scheme IsNot Nothing Then
            Dim cells As New StackPanel() With {.Orientation = Orientation.Horizontal, .Background = scheme.Brush("surface")}
            For Each c In scheme.PreviewColors()
                cells.Children.Add(New Rectangle() With {.Width = 8, .Height = 12, .Fill = ThemePalette.FrozenBrush(c), .Margin = New Thickness(1)})
            Next
            row.Children.Add(New Border() With {
                .BorderThickness = New Thickness(1),
                .BorderBrush = SystemColors.ActiveBorderBrush,
                .Margin = New Thickness(0, 0, 8, 0),
                .VerticalAlignment = VerticalAlignment.Center,
                .SnapsToDevicePixels = True,
                .Child = cells
            })
        End If
        row.Children.Add(New TextBlock() With {.Text = name, .VerticalAlignment = VerticalAlignment.Center})
        Return row
    End Function

End Class

' A colour as a swatch and its "#RRGGBB"; the swatch opens the 16 classic colours. commit is called
' with a new "#RRGGBB" only when it differs from the value shown.
Public NotInheritable Class ColorBox
    Inherits StackPanel

    Public Shared ReadOnly Classic As String() = {
        "#000000", "#0000AA", "#00AA00", "#00AAAA", "#AA0000", "#AA00AA", "#AA5500", "#AAAAAA",
        "#555555", "#5555FF", "#55FF55", "#55FFFF", "#FF5555", "#FF55FF", "#FFFF55", "#FFFFFF"}

    Public ReadOnly Property Box As TextBox
    Public ReadOnly Property ContrastLabel As TextBlock
    Friend Property HasLowContrastWarning As Boolean
    Friend ReadOnly Property PaletteMenu As ContextMenu
    Friend ReadOnly Property SwatchFill As Brush
        Get
            Return _swatchFill.Fill
        End Get
    End Property
    Private ReadOnly _swatch As Button
    Private ReadOnly _swatchFill As Rectangle
    Private ReadOnly _commit As Action(Of String)
    Private _value As String = ""

    Public Sub New(name As String, value As String, commit As Action(Of String))
        _commit = commit
        Orientation = Orientation.Horizontal
        _swatchFill = New Rectangle() With {.HorizontalAlignment = HorizontalAlignment.Stretch, .VerticalAlignment = VerticalAlignment.Stretch}
        _swatch = New Button() With {
            .Width = 28, .Height = 20, .Margin = New Thickness(0, 0, 6, 0),
            .Padding = New Thickness(2),
            .HorizontalContentAlignment = HorizontalAlignment.Stretch,
            .VerticalContentAlignment = VerticalAlignment.Stretch,
            .Content = _swatchFill
        }
        AutomationProperties.SetName(_swatch, name)
        Box = New TextBox() With {.Width = 90, .MaxLength = 7}
        AutomationProperties.SetName(Box, name)
        ContrastLabel = New TextBlock() With {
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(8, 0, 0, 0),
            .Visibility = Visibility.Collapsed
        }
        Dim menu As New ContextMenu()
        Dim makeSwatch = Function(hexValue As String) As MenuItem
                             Dim v = hexValue
                             Dim c As Color
                             PanelScheme.TryParseColor(v, c)
                             Dim item As New MenuItem() With {.Header = v, .Tag = v, .Icon = New Rectangle() With {.Width = 14, .Height = 14, .Fill = ThemePalette.FrozenBrush(c)}}
                             AddHandler item.Click, Sub() Take(v)
                             Return item
                         End Function
        Dim standardColors = Classic.Take(8).Select(makeSwatch).Cast(Of Control)().ToList()
        Dim brightColors = Classic.Skip(8).Select(makeSwatch).Cast(Of Control)().ToList()
        menu.Items.Add(MenuGrouping.MakeGroup(CommanderText.T("menu.group.colorsStandard"), standardColors))
        menu.Items.Add(MenuGrouping.MakeGroup(CommanderText.T("menu.group.colorsBright"), brightColors))
        PaletteMenu = menu
        AddHandler _swatch.Click, Sub()
                                      menu.PlacementTarget = _swatch
                                      menu.IsOpen = True
                                  End Sub
        AddHandler Box.LostKeyboardFocus, Sub() Take(Box.Text)
        AddHandler Box.KeyDown, Sub(s, e)
                                    If e.Key <> Key.Enter Then Return
                                    Take(Box.Text)
                                    e.Handled = True
                                End Sub
        Children.Add(_swatch)
        Children.Add(Box)
        Children.Add(ContrastLabel)
        ShowValue(value)
    End Sub

    Public Sub SetContrast(info As PanelScheme.RoleContrast, Optional warningBrush As Brush = Nothing, Optional normalBrush As Brush = Nothing)
        If Not info.HasRatio Then
            HasLowContrastWarning = False
            ContrastLabel.Text = ""
            ContrastLabel.Visibility = Visibility.Collapsed
            Return
        End If
        If info.IsLow Then
            HasLowContrastWarning = True
            ContrastLabel.Text = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("colours.contrastLow"), info.Ratio, info.Floor)
            ContrastLabel.FontWeight = FontWeights.SemiBold
            If warningBrush IsNot Nothing Then ContrastLabel.Foreground = warningBrush
        Else
            HasLowContrastWarning = False
            ContrastLabel.Text = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("colours.contrastOk"), info.Ratio)
            ContrastLabel.FontWeight = FontWeights.Normal
            If normalBrush IsNot Nothing Then ContrastLabel.Foreground = normalBrush
        End If
        ContrastLabel.Visibility = Visibility.Visible
    End Sub

    Public Sub ShowValue(value As String)
        _value = If(value, "")
        Box.Text = _value
        Dim c As Color
        Dim brush As Brush = If(PanelScheme.TryParseColor(_value, c), CType(ThemePalette.FrozenBrush(c), Brush), Brushes.Transparent)
        _swatchFill.Fill = brush
        _swatch.Background = brush
    End Sub

    ' A typed or picked value: a colour is kept, anything else gives the old one back.
    Friend Sub Take(text As String)
        Dim c As Color
        Dim v = If(text, "").Trim().ToUpperInvariant()
        If v = _value OrElse Not v.StartsWith("#", StringComparison.Ordinal) OrElse Not PanelScheme.TryParseColor(v, c) Then
            ShowValue(_value)
            Return
        End If
        ShowValue(v)
        _commit(v)
    End Sub

End Class
