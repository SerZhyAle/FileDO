Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Windows.Controls.Primitives
Imports System.Windows.Shapes

' Parts of the window the colour lab tells apart.
Partial Public NotInheritable Class CommanderWindow

    Friend ReadOnly Property LabStrip As FrameworkElement
        Get
            Return _strip
        End Get
    End Property

    Friend ReadOnly Property LabRunLine As FrameworkElement
        Get
            Return _runLine
        End Get
    End Property

    Friend ReadOnly Property LabRunText As TextBlock
        Get
            Return _runText
        End Get
    End Property

    Friend ReadOnly Property LabHelpCard As FrameworkElement
        Get
            Return _helpCard
        End Get
    End Property

    Friend ReadOnly Property LabCommandRow As FrameworkElement
        Get
            Return _commandRow
        End Get
    End Property

End Class

Partial Public NotInheritable Class PanelHost

    Friend ReadOnly Property LabTabRow As FrameworkElement
        Get
            Return _tabRow
        End Get
    End Property

    Friend ReadOnly Property LabPathRow As FrameworkElement
        Get
            Return _pathRow
        End Get
    End Property

End Class

' The colour lab of the Commander (FILEDO-0586; run from SelfTest.Run, or alone with
' "--selftest colour-lab"). Every built-in scheme x light, dark and Windows high contrast: the window,
' its menus, two dialogs and a tooltip are laid out without being shown, and each rendered text and
' glyph is measured against the surface painted under it. Rows are
' colour-lab:commander:<scheme>:<mode>:<element>; an element with no row in ColourElement.Commander
' fails "unlisted", a listed element that was not rendered fails "coverage". High contrast is measured
' with the system colours Windows answers on this PC. No window is shown, no registry value written.
Friend Module SelfTestColourLab

    Private Const Prefix As String = "colour-lab:commander:"

    Private NotInheritable Class Measured
        Public Ratio As Double
        Public Floor As Double
        Public Detail As String
    End Class

    ' The worst pair of each element; the elements nobody listed.
    Private NotInheritable Class Sheet
        Public ReadOnly Worst As New Dictionary(Of String, Measured)(StringComparer.Ordinal)
        Public ReadOnly Unlisted As New SortedSet(Of String)(StringComparer.Ordinal)
        Public ReadOnly Tiles As New List(Of ContactSheet.Tile)()
        ' FILEDO-0591: the worst pair under the pointer and while pressed; buttons not on FlatButtons.
        Public ReadOnly States As New Dictionary(Of String, Measured)(StringComparer.Ordinal)
        Public ReadOnly Stock As New SortedSet(Of String)(StringComparer.Ordinal)

        Public Sub New(Optional start As Sheet = Nothing)
            If start Is Nothing Then Return
            For Each pair In start.Worst
                Worst(pair.Key) = pair.Value
            Next
            Unlisted.UnionWith(start.Unlisted)
            Tiles.AddRange(start.Tiles)
            For Each pair In start.States
                States(pair.Key) = pair.Value
            Next
            Stock.UnionWith(start.Stock)
        End Sub

        Public Sub Add(element As String, ink As Color, surface As Color, disabled As Boolean, sample As String)
            Dim def = ColourElement.Commander.FirstOrDefault(Function(e) e.Id = element)
            If def Is Nothing Then
                Unlisted.Add(element & " '" & sample & "'")
                Return
            End If
            Dim floor = If(disabled, ColourElement.DisabledFloor, def.Floor)
            Dim ratio = ThemePalette.ContrastRatio(ink, surface)
            Dim old As Measured = Nothing
            If Worst.TryGetValue(element, old) AndAlso old.Ratio / old.Floor <= ratio / floor Then Return
            Worst(element) = New Measured() With {
                .Ratio = ratio, .Floor = floor,
                .Detail = String.Format(CultureInfo.InvariantCulture, "ratio {0:0.00}:1, floor {1}, ink {2} on {3}, '{4}'",
                                        ratio, floor, Hex(ink), Hex(surface), sample)}
        End Sub

        ' A button's words and glyphs under its veil; the floor is the element's own.
        Public Sub AddState(state As String, element As String, ink As Color, surface As Color, sample As String)
            Dim def = ColourElement.Commander.FirstOrDefault(Function(e) e.Id = element)
            If def Is Nothing Then Return
            Dim ratio = ThemePalette.ContrastRatio(ink, surface)
            Dim old As Measured = Nothing
            If States.TryGetValue(state, old) AndAlso old.Ratio / old.Floor <= ratio / def.Floor Then Return
            States(state) = New Measured() With {
                .Ratio = ratio, .Floor = def.Floor,
                .Detail = String.Format(CultureInfo.InvariantCulture, "{0} ratio {1:0.00}:1, floor {2}, ink {3} on {4}, '{5}'",
                                        element, ratio, def.Floor, Hex(ink), Hex(surface), sample)}
        End Sub

        Public Function Failing() As List(Of String)
            Return Worst.Where(Function(p) p.Value.Ratio + 0.0001 < p.Value.Floor).
                         Select(Function(p) p.Key & " " & p.Value.Detail).ToList()
        End Function
    End Class

    Private Function Hex(c As Color) As String
        Return String.Format("#{0:X2}{1:X2}{2:X2}", c.R, c.G, c.B)
    End Function

    Public Sub Run(scratch As String)
        Dim rows = 0
        Try
            CheckStockMenuIsCaught(scratch)
            For Each mode In {"light", "dark", "high-contrast"}
                CommanderWindow.HighContrastForTest = mode = "high-contrast"
                Dim w = Build(scratch, mode)
                ' Menus, dialogs and the tooltip take the window theme, not the panel scheme: measured once a mode.
                Dim themed As New Sheet()
                MeasureMenus(w, themed)
                MeasureContextMenus(w, themed)
                MeasureDialogs(w, themed)
                For Each id In SchemeLibrary.BuiltinOrder
                    w.ChooseScheme(id)
                    Dim sheet As New Sheet(themed)
                    MeasureWindow(w, sheet)
                    MeasureList(w, sheet)
                    rows += Report(sheet, id, mode)
                    ContactSheet.Save("commander-" & id & "-" & mode, sheet.Tiles)
                Next
                w.Close()
            Next
        Finally
            CommanderWindow.HighContrastForTest = False
        End Try
        SelfTest.Check(Prefix & "rows", rows > 0, rows & " rows run")
        CheckClassicHierarchyAndCursor(scratch)
    End Sub

    ' FILEDO-1625: verify populated active/inactive PathCrumbs meet >= 4.5:1 at rest and under
    ' FlatButtons hover/pressed veils, and focused vs unfocused PanelList cursor drawing differs.
    Private Sub CheckClassicHierarchyAndCursor(scratch As String)
        Dim classic = {"total-commander-light", "total-commander-dark", "dos-navigator-light", "dos-navigator-dark", "norton-commander"}
        Dim w = Build(scratch, "light")
        Try
            w.LeftHost.View.Folder = scratch
            w.RightHost.View.Folder = scratch
            w.LeftHost.IsActivePanel = True
            w.RightHost.IsActivePanel = False
            Dim list = w.LeftView.List
            list.SetItems(SampleRows())
            Dim issues As New List(Of String)()
            For Each id In classic
                w.ChooseScheme(id)
                Dim scheme = w.Look
                Layout(DirectCast(w.Content, FrameworkElement), 1280, 800)
                For Each side In {Tuple.Create("active", w.LeftHost), Tuple.Create("inactive", w.RightHost)}
                    Dim bgBrush = TryCast(DirectCast(side.Item2.LabPathRow, Grid).Background, SolidColorBrush)
                    Dim crumb = side.Item2.PathCrumbs.Children.OfType(Of Button)().FirstOrDefault()
                    Dim fgBrush = TryCast(crumb?.Foreground, SolidColorBrush)
                    If bgBrush Is Nothing OrElse fgBrush Is Nothing Then
                        issues.Add($"{id}:{side.Item1}:missing-path-brush")
                    Else
                        For Each veil In {0.0, FlatButtons.HoverVeil, FlatButtons.PressedVeil}
                            Dim surf = Mix(fgBrush.Color, bgBrush.Color, veil)
                            Dim ratio = ThemePalette.ContrastRatio(fgBrush.Color, surf)
                            If ratio + 0.0001 < ColourElement.TextFloor Then
                                issues.Add($"{id}:{side.Item1}:veil={veil:0.00}:ratio={ratio:0.00}")
                            End If
                        Next
                    End If
                Next

                list.MoveCursor(Math.Min(1, list.Items.Count - 1))
                Dim hasSolidBar As Boolean = False
                Dim hasSolidFrame As Boolean = False
                Dim hasDottedFrame As Boolean = False
                Dim frameContrastOk As Boolean = True
                Dim scanDraw As Action(Of Drawing, Boolean) = Nothing
                scanDraw = Sub(d As Drawing, focused As Boolean)
                               Dim grp = TryCast(d, DrawingGroup)
                               If grp IsNot Nothing Then
                                   For Each ch In grp.Children
                                       scanDraw(ch, focused)
                                   Next
                                   Return
                               End If
                               Dim gd = TryCast(d, GeometryDrawing)
                               If gd Is Nothing Then Return
                               Dim area = gd.Geometry.Bounds
                               Dim fill = TryCast(gd.Brush, SolidColorBrush)
                               If focused AndAlso fill IsNot Nothing AndAlso area.Width > 50 AndAlso area.Height > 8 AndAlso area.Height <= list.RowHeight + 1 AndAlso fill.Color = scheme.ColorOf("cursor.bar") Then
                                   hasSolidBar = True
                               End If
                               If gd.Pen IsNot Nothing AndAlso area.Width > 50 AndAlso area.Height > 8 AndAlso area.Height <= list.RowHeight + 1 Then
                                   Dim penBrush = TryCast(gd.Pen.Brush, SolidColorBrush)
                                   Dim isDot = gd.Pen.DashStyle IsNot Nothing AndAlso gd.Pen.DashStyle.Dashes.Count > 0
                                   If focused AndAlso Not isDot Then hasSolidFrame = True
                                   If Not focused AndAlso isDot Then
                                       hasDottedFrame = True
                                       If penBrush IsNot Nothing AndAlso ThemePalette.ContrastRatio(penBrush.Color, scheme.ColorOf("surface")) + 0.0001 < ColourElement.MarkFloor Then
                                           frameContrastOk = False
                                       End If
                                   End If
                               End If
                           End Sub

                list.DrawFocusedForTest = True
                list.InvalidateVisual()
                Layout(DirectCast(w.Content, FrameworkElement), 1280, 800)
                Dim drawnFocused = VisualTreeHelper.GetDrawing(list)
                If drawnFocused IsNot Nothing Then scanDraw(drawnFocused, True)

                list.DrawFocusedForTest = False
                list.InvalidateVisual()
                Layout(DirectCast(w.Content, FrameworkElement), 1280, 800)
                Dim drawnUnfocused = VisualTreeHelper.GetDrawing(list)
                If drawnUnfocused IsNot Nothing Then scanDraw(drawnUnfocused, False)

                If scheme.CursorFrame Then
                    If Not hasSolidFrame Then issues.Add(id & ":missing-solid-frame")
                Else
                    If Not hasSolidBar Then issues.Add(id & ":missing-solid-bar")
                End If
                If Not hasDottedFrame Then issues.Add(id & ":missing-dotted-unfocused-frame")
                If Not frameContrastOk Then issues.Add(id & ":low-unfocused-frame-contrast")
            Next
            SelfTest.Check(Prefix & "classic-hierarchy-and-cursor", issues.Count = 0, String.Join(", ", issues))
        Finally
            w.LeftView.List.DrawFocusedForTest = False
            w.Close()
        End Try
    End Sub

    Private Function Report(sheet As Sheet, scheme As String, mode As String) As Integer
        Dim head = Prefix & scheme & ":" & mode & ":"
        Dim missing As New List(Of String)()
        For Each element In ColourElement.Commander
            Dim m As Measured = Nothing
            If sheet.Worst.TryGetValue(element.Id, m) Then
                SelfTest.Check(head & element.Id, m.Ratio + 0.0001 >= m.Floor, m.Detail)
            Else
                missing.Add(element.Id)
            End If
        Next
        For Each state In {"hover", "pressed"}
            Dim m As Measured = Nothing
            sheet.States.TryGetValue(state, m)
            SelfTest.Check(head & "button-" & state, m IsNot Nothing AndAlso m.Ratio + 0.0001 >= m.Floor,
                           If(m Is Nothing, "not measured", m.Detail))
        Next
        SelfTest.Check(head & "button-chrome", sheet.Stock.Count = 0, String.Join("; ", sheet.Stock))
        SelfTest.Check(head & "coverage", missing.Count = 0, String.Join(", ", missing))
        SelfTest.Check(head & "unlisted", sheet.Unlisted.Count = 0, String.Join("; ", sheet.Unlisted))
        Return sheet.Worst.Count + 5
    End Function

    ' The FILEDO-0579 case: WPF's own drop-down under a dark window paints a light surface under light
    ' text. The lab has to fail it, and pass the same menus with the window's menu style back.
    Private Sub CheckStockMenuIsCaught(scratch As String)
        Dim w = Build(scratch, "dark")
        w.MenuBar.Resources = New ResourceDictionary()
        w.Resources.Remove(GetType(MenuItem))
        Dim stock As New Sheet()
        MeasureMenus(w, stock)
        w.Close()
        Dim styled = Build(scratch, "dark")
        Dim ours As New Sheet()
        MeasureMenus(styled, ours)
        styled.Close()
        Dim caught = stock.Failing().Where(Function(f) f.StartsWith("menu-item ") OrElse f.StartsWith("menu-shortcut ")).ToList()
        SelfTest.Check(Prefix & "control:stock-menu-fails-under-dark", caught.Count = 2 AndAlso
                       Not ours.Failing().Any(Function(f) f.StartsWith("menu-")),
                       "stock: " & String.Join("; ", stock.Failing()) & " / ours: " & String.Join("; ", ours.Failing()))
    End Sub

    Private Function Build(scratch As String, mode As String) As CommanderWindow
        Dim store As New SettingsStore(IO.Path.Combine(scratch, "colour-lab-" & mode), "SELFTEST-PC")
        Dim w As New CommanderWindow(store, If(mode = "light", "light", "dark"))
        ' An active and an inactive tab on each side.
        For Each host In {w.LeftHost, w.RightHost}
            host.State.NewTab(scratch)
            host.State.NewTab(scratch)
        Next
        Return w
    End Function

    ' ---- the window ---------------------------------------------------------------------------------

    ' The parts that show only now and then are shown with sample words, then the window is laid out.
    Private Sub Prepare(w As CommanderWindow)
        For Each host In {w.LeftHost, w.RightHost}
            host.InfoStrip.Visibility = Visibility.Visible
            host.InfoText.Text = "info"
            host.TypingStrip.Visibility = Visibility.Visible
            host.TypingText.Text = "typing"
            host.StatusLine.Text = "12 files"
            host.DriveText.Text = "C: local disk"
            host.PathEditor.Visibility = Visibility.Visible
            host.PathEditor.Text = "C:\folder"
        Next
        Dim message = w.LeftView.MessageText
        message.Text = "message"
        DirectCast(DirectCast(message.Parent, FrameworkElement).Parent, UIElement).Visibility = Visibility.Visible
        w.LabRunLine.Visibility = Visibility.Visible
        w.LabRunText.Text = "running"
        w.LabHelpCard.Visibility = Visibility.Visible
        w.CommandLine.Text = "dir"
        w.ShowStripLines(New List(Of StripJob) From {
            New StripJob() With {.RunId = "lab", .Verb = "copy", .Describe = "copy one to two", .CardState = "running"}})
    End Sub

    Private Function Layout(element As FrameworkElement, width As Double, height As Double) As FrameworkElement
        element.Measure(New Size(width, height))
        element.Arrange(New Rect(0, 0, If(Double.IsInfinity(width), element.DesiredSize.Width, width),
                                 If(Double.IsInfinity(height), element.DesiredSize.Height, height)))
        element.UpdateLayout()
        Return element
    End Function

    Private Sub MeasureWindow(w As CommanderWindow, sheet As Sheet)
        Prepare(w)
        Dim root = Layout(DirectCast(w.Content, FrameworkElement), 1280, 800)
        Walk(root, Function(e) WindowPart(w, e), DirectCast(w.Background, SolidColorBrush).Color, sheet)
        ContactSheet.Shot(sheet.Tiles, "window", root, DirectCast(w.Background, SolidColorBrush).Color)
    End Sub

    Private Function WindowPart(w As CommanderWindow, e As DependencyObject) As String
        Dim cur = e
        While cur IsNot Nothing
            If cur Is w.MenuBar Then Return "menu-bar"
            If cur Is w.WindowButtons Then Return "window-buttons"
            If cur Is w.FKeyBar Then Return "key-bar"
            If cur Is w.CommandLine Then Return "command-line"
            If cur Is w.LabCommandRow Then Return "help-button"
            If cur Is w.TopBarRow OrElse cur Is w.CenterBar OrElse cur Is w.SortBarPanel OrElse cur Is w.FileDoButton Then Return "toolbar"
            If cur Is w.SharedDriveBar Then Return "drive-bar"
            If cur Is w.LabStrip Then Return "jobs-bar"
            If cur Is w.LabRunLine Then Return "run-line"
            If cur Is w.LabHelpCard Then Return "help-card"
            If TypeOf cur Is ScrollBar Then Return "scroll-bar"
            For Each host In {w.LeftHost, w.RightHost}
                If cur Is host.DriveText OrElse cur Is host.DriveButtons Then Return "drive-bar"
                If cur Is host.LabTabRow Then Return "tabs"
                If cur Is host.LabPathRow Then Return "path"
                If cur Is host.InfoStrip Then Return "info-strip"
                If cur Is host.TypingStrip Then Return "typing-strip"
                If cur Is host.StatusLine Then Return "status-line"
                If cur Is DirectCast(host.View.MessageText.Parent, FrameworkElement).Parent Then Return "panel-message"
            Next
            cur = VisualTreeHelper.GetParent(cur)
        End While
        Return Nothing
    End Function

    ' ---- the visual tree ----------------------------------------------------------------------------

    ' Every visible text, edit and glyph under node. PanelList draws itself and is read by MeasureList.
    Private Sub Walk(node As DependencyObject, part As Func(Of DependencyObject, String), fallback As Color, sheet As Sheet)
        Dim element = TryCast(node, UIElement)
        If element IsNot Nothing AndAlso element.Visibility <> Visibility.Visible Then Return
        If TypeOf node Is PanelList Then Return
        ' Buttons inside a control's own template (scroll bar, combo box) are Windows' own.
        Dim button = TryCast(node, ButtonBase)
        If button IsNot Nothing AndAlso button.IsEnabled AndAlso button.TemplatedParent Is Nothing AndAlso
           (TypeOf button Is Button OrElse TypeOf button Is ToggleButton) AndAlso Not TypeOf button Is CheckBox AndAlso button.Template IsNot FlatButtons.Template Then
            sheet.Stock.Add(Ancestry(button))
        End If
        If TypeOf node Is TextBlock Then
            Dim t = DirectCast(node, TextBlock)
            Dim words = New TextRange(t.ContentStart, t.ContentEnd).Text.Trim()
            If words.Length > 0 Then Add(t, t.Foreground, words, part, fallback, sheet)
        ElseIf TypeOf node Is TextBox Then
            Dim box = DirectCast(node, TextBox)
            Add(box, box.Foreground, box.Text, part, fallback, sheet)
        ElseIf TypeOf node Is System.Windows.Shapes.Path Then
            Dim glyph = DirectCast(node, System.Windows.Shapes.Path)
            ' The arrow of a scroll bar with nothing to scroll tells nothing: not measured.
            If Not InIdleScrollBar(glyph) Then
                Add(glyph, If(Visible(glyph.Fill), glyph.Fill, glyph.Stroke), "glyph", part, fallback, sheet)
            End If
        ElseIf TypeOf node Is Image Then
            Dim picture = TryCast(DirectCast(node, Image).Source, DrawingImage)
            If picture IsNot Nothing Then
                For Each brush In BrushesOf(picture.Drawing)
                    Add(DirectCast(node, Image), brush, "picture", part, fallback, sheet)
                Next
            End If
        End If
        For i = 0 To VisualTreeHelper.GetChildrenCount(node) - 1
            Walk(VisualTreeHelper.GetChild(node, i), part, fallback, sheet)
        Next
    End Sub

    Private Function InIdleScrollBar(e As DependencyObject) As Boolean
        Dim cur = e
        While cur IsNot Nothing AndAlso Not TypeOf cur Is ScrollBar
            cur = VisualTreeHelper.GetParent(cur)
        End While
        Return cur IsNot Nothing AndAlso Not DirectCast(cur, ScrollBar).IsEnabled
    End Function

    Private Function Visible(brush As Brush) As Boolean
        Dim solid = TryCast(brush, SolidColorBrush)
        Return brush IsNot Nothing AndAlso (solid Is Nothing OrElse solid.Color.A > 0)
    End Function

    Private Iterator Function BrushesOf(drawing As Drawing) As IEnumerable(Of Brush)
        Dim group = TryCast(drawing, DrawingGroup)
        If group IsNot Nothing Then
            For Each child In group.Children
                For Each brush In BrushesOf(child)
                    Yield brush
                Next
            Next
        End If
        Dim shape = TryCast(drawing, GeometryDrawing)
        If shape IsNot Nothing Then
            If Visible(shape.Brush) Then
                Yield shape.Brush
            ElseIf shape.Pen IsNot Nothing AndAlso Visible(shape.Pen.Brush) Then
                Yield shape.Pen.Brush
            End If
        End If
    End Function

    Private Sub Add(e As UIElement, brush As Brush, sample As String, part As Func(Of DependencyObject, String),
                    fallback As Color, sheet As Sheet)
        If Not Visible(brush) Then Return
        Dim inks As New List(Of Color)()
        If TypeOf brush Is SolidColorBrush Then
            inks.Add(DirectCast(brush, SolidColorBrush).Color)
        ElseIf TypeOf brush Is GradientBrush Then
            inks.AddRange(DirectCast(brush, GradientBrush).GradientStops.Select(Function(s) s.Color))
        End If
        Dim opacity = 1.0
        Dim cur As DependencyObject = e
        While cur IsNot Nothing
            If TypeOf cur Is UIElement Then opacity *= DirectCast(cur, UIElement).Opacity
            ' The stock scroll bar dims its arrows while the pointer is away (2.32:1 on a light track under
            ' every theme). It is Windows' unchanged control at rest, so the arrow is taken at full strength.
            If TypeOf cur Is ScrollBar Then opacity = 1
            cur = VisualTreeHelper.GetParent(cur)
        End While
        Dim name = part(e)
        If name Is Nothing Then name = "unlisted:" & e.GetType().Name & " in " & Ancestry(e)
        For Each tone In inks
            Dim surface = SurfaceOf(e, tone, fallback)
            Dim shown = Mix(tone, surface, tone.A / 255.0 * opacity)
            sheet.Add(name, shown, surface, Not e.IsEnabled, If(sample.Length > 30, sample.Substring(0, 30), sample))
            AddStates(e, tone, surface, opacity, name, sample, sheet)
        Next
    End Sub

    ' The pointer cannot be put over an unshown button: the veil FlatButtons lays on hover and press is
    ' mixed into the surface here, with the same strengths the template uses.
    Private Sub AddStates(e As UIElement, tone As Color, surface As Color, opacity As Double, name As String,
                          sample As String, sheet As Sheet)
        Dim cur As DependencyObject = e
        While cur IsNot Nothing AndAlso Not TypeOf cur Is ButtonBase
            cur = VisualTreeHelper.GetParent(cur)
        End While
        Dim button = TryCast(cur, ButtonBase)
        If button Is Nothing OrElse Not button.IsEnabled OrElse button.Template IsNot FlatButtons.Template Then Return
        Dim veil = TryCast(button.Foreground, SolidColorBrush)
        If veil Is Nothing Then Return
        Dim veiled = Not CommanderWindow.InHighContrast
        For Each state In {(Name:="hover", Share:=If(veiled, FlatButtons.HoverVeil, 0.0)),
                           (Name:="pressed", Share:=If(veiled, FlatButtons.PressedVeil, 0.0))}
            Dim under = Mix(veil.Color, surface, state.Share)
            sheet.AddState(state.Name, name, Mix(tone, under, tone.A / 255.0 * opacity), under, sample)
        Next
    End Sub

    Private Function Ancestry(e As DependencyObject) As String
        Dim names As New List(Of String)()
        Dim cur = VisualTreeHelper.GetParent(e)
        While cur IsNot Nothing AndAlso names.Count < 6
            names.Add(cur.GetType().Name)
            cur = VisualTreeHelper.GetParent(cur)
        End While
        Return String.Join("<", names)
    End Function

    Private Function Mix(top As Color, under As Color, share As Double) As Color
        Dim channel = Function(a As Byte, b As Byte) CByte(Math.Round(a * share + b * (1 - share)))
        Return Color.FromRgb(channel(top.R, under.R), channel(top.G, under.G), channel(top.B, under.B))
    End Function

    ' The colour painted under e: the first opaque background up the visual tree, with the see-through
    ' ones below it laid over; of a gradient, the stop nearest to the ink.
    Private Function SurfaceOf(e As DependencyObject, ink As Color, fallback As Color) As Color
        Dim layers As New List(Of Color)()
        Dim found = fallback
        Dim cur = e
        While cur IsNot Nothing
            Dim brush As Brush = Nothing
            If TypeOf cur Is TextBox Then brush = DirectCast(cur, TextBox).Background
            If TypeOf cur Is TextBlock Then brush = DirectCast(cur, TextBlock).Background
            If TypeOf cur Is Border Then brush = DirectCast(cur, Border).Background
            If TypeOf cur Is Panel Then brush = DirectCast(cur, Panel).Background
            Dim solid = TryCast(brush, SolidColorBrush)
            If solid IsNot Nothing AndAlso solid.Color.A = 255 Then
                found = solid.Color
                Exit While
            End If
            If solid IsNot Nothing AndAlso solid.Color.A > 0 Then layers.Add(solid.Color)
            Dim gradient = TryCast(brush, GradientBrush)
            If gradient IsNot Nothing Then
                found = gradient.GradientStops.Select(Function(s) s.Color).OrderBy(Function(c) ThemePalette.ContrastRatio(ink, c)).First()
                Exit While
            End If
            cur = VisualTreeHelper.GetParent(cur)
        End While
        For i = layers.Count - 1 To 0 Step -1
            found = Mix(layers(i), found, layers(i).A / 255.0)
        Next
        Return found
    End Function

    ' ---- menus, dialogs, tooltip ----------------------------------------------------------------------

    Private Function MenuPart(e As DependencyObject, kind As String) As String
        Dim cur = e
        While cur IsNot Nothing AndAlso Not TypeOf cur Is MenuItem
            If TypeOf cur Is ScrollBar Then Return "scroll-bar"
            cur = VisualTreeHelper.GetParent(cur)
        End While
        Dim item = TryCast(cur, MenuItem)
        If item Is Nothing Then Return Nothing
        Dim words = TryCast(e, TextBlock)
        If words IsNot Nothing AndAlso words.Name = "Check" Then Return kind & "-check"
        If words IsNot Nothing AndAlso words.Name = "Arrow" Then Return kind & "-arrow"
        If TypeOf e Is System.Windows.Shapes.Path Then Return kind & "-check"
        If Not item.IsEnabled Then Return kind & "-item-disabled"
        If item.IsHighlighted Then Return kind & "-item-highlighted"
        If words IsNot Nothing AndAlso item.InputGestureText <> "" AndAlso words.Text = item.InputGestureText Then Return kind & "-shortcut"
        Return kind & "-item"
    End Function

    Private Sub Highlight(item As MenuItem, value As Boolean)
        GetType(MenuItem).GetProperty("IsHighlighted", Reflection.BindingFlags.Instance Or Reflection.BindingFlags.Public Or
                                      Reflection.BindingFlags.NonPublic).SetValue(item, value)
    End Sub

    ' A checked, shortcut-bearing item and a disabled one, so the lab does not hang on what is on offer.
    ' No context menu of the Commander has a disabled item with a shortcut text, so their probe has none.
    Private Sub AddProbes(items As ItemCollection, Optional offGesture As String = "Ctrl+O")
        items.Add(New MenuItem() With {.Header = "probe", .InputGestureText = "Ctrl+P", .IsCheckable = True, .IsChecked = True})
        items.Add(New MenuItem() With {.Header = "probe off", .InputGestureText = offGesture, .IsEnabled = False})
    End Sub

    Private Sub MeasureMenus(w As CommanderWindow, sheet As Sheet)
        Dim window = DirectCast(w.Background, SolidColorBrush).Color
        Layout(DirectCast(w.Content, FrameworkElement), 1280, 800)
        Dim tops = w.MenuBar.Items.OfType(Of MenuItem)().ToList()
        AddProbes(tops(0).Items)
        For Each top In tops
            MeasureDropDown(top, window, sheet)
        Next
    End Sub

    ' The drop-down of one item: its popup's content, laid out without opening the popup.
    Private Sub MeasureDropDown(owner As MenuItem, window As Color, sheet As Sheet)
        owner.RaiseEvent(New RoutedEventArgs(MenuItem.SubmenuOpenedEvent, owner))
        owner.ApplyTemplate()
        Dim popup = TryCast(owner.Template?.FindName("PART_Popup", owner), Popup)
        Dim child = TryCast(popup?.Child, FrameworkElement)
        If child Is Nothing Then
            sheet.Unlisted.Add("unlisted:menu without a drop-down '" & owner.Header?.ToString() & "'")
            Return
        End If
        Dim part = Function(e As DependencyObject) MenuPart(e, "menu")
        Layout(child, Double.PositiveInfinity, Double.PositiveInfinity)
        Walk(child, part, window, sheet)
        Dim first = owner.Items.OfType(Of MenuItem)().FirstOrDefault(Function(i) i.IsEnabled)
        If first IsNot Nothing Then
            Highlight(first, True)
            Layout(child, Double.PositiveInfinity, Double.PositiveInfinity)
            Walk(child, part, window, sheet)
            ContactSheet.Shot(sheet.Tiles, "menu " & owner.Header?.ToString(), child, window)
            Highlight(first, False)
        End If
        For Each inner In owner.Items.OfType(Of MenuItem)().Where(Function(i) i.HasItems AndAlso i.IsEnabled).ToList()
            MeasureDropDown(inner, window, sheet)
        Next
    End Sub

    Private Sub MeasureContextMenus(w As CommanderWindow, sheet As Sheet)
        Dim window = DirectCast(w.Background, SolidColorBrush).Color
        Dim part = Function(e As DependencyObject) MenuPart(e, "context")
        For Each menu In {w.BuildTabMenu(w.LeftHost), w.BuildDriveMenu(w.LeftHost)}
            AddProbes(menu.Items, "")
            menu.ApplyTemplate()
            Layout(menu, Double.PositiveInfinity, Double.PositiveInfinity)
            Walk(menu, part, window, sheet)
            Dim probe = menu.Items.OfType(Of MenuItem)().Last(Function(i) i.IsEnabled)
            Highlight(probe, True)
            Layout(menu, Double.PositiveInfinity, Double.PositiveInfinity)
            Walk(menu, part, window, sheet)
            ContactSheet.Shot(sheet.Tiles, "context menu", menu, window)
            Highlight(probe, False)
        Next
    End Sub

    Private Sub MeasureDialogs(w As CommanderWindow, sheet As Sheet)
        Dim list As New CommandListWindow(New List(Of Tuple(Of CommanderAction, String, String))(), w.LanguageCode, AddressOf w.Role)
        list.Entries.Items.Clear()
        For i = 1 To 40
            list.Entries.Items.Add("row " & i)
        Next
        list.Entries.Items.Add(New ListBoxItem() With {.Content = "off", .IsEnabled = False})
        list.Entries.SelectedIndex = 0
        Dim mask As New MaskPrompt("mask.prompt", "*.txt", w.LanguageCode, AddressOf w.Role,
                                   Enumerable.Range(1, 40).Select(Function(i) "*." & i).ToList())
        For Each dialog In New Window() {list, mask}
            Dim content = Layout(DirectCast(dialog.Content, FrameworkElement), 560, 420)
            Walk(content, AddressOf DialogPart, DirectCast(dialog.Background, SolidColorBrush).Color, sheet)
            ContactSheet.Shot(sheet.Tiles, "dialog", content, DirectCast(dialog.Background, SolidColorBrush).Color)
            dialog.Close()
        Next
        MeasureControls(w, sheet)

        Dim tip As New ToolTip() With {.Content = w.FileDoButton.ToolTip}
        tip.ApplyTemplate()
        Layout(tip, Double.PositiveInfinity, Double.PositiveInfinity)
        Walk(tip, Function(e) "tooltip", Colors.White, sheet)
        ContactSheet.Shot(sheet.Tiles, "tooltip", tip, Colors.White)
    End Sub

    ' FILEDO-0907: drop-down lists, check boxes, list headers and a scroll bar with room to scroll
    ' both ways, in a window dressed like every dialog.
    Private Sub MeasureControls(w As CommanderWindow, sheet As Sheet)
        Dim probe = RunDialogParts.MakeWindow("probe", AddressOf w.Role)
        Dim stack As New StackPanel()
        Dim plain As New ComboBox() With {.ItemsSource = {"one", "two"}, .SelectedIndex = 0}
        stack.Children.Add(plain)
        stack.Children.Add(New ComboBox() With {.IsEditable = True, .Text = "typed"})
        stack.Children.Add(New ComboBox() With {.ItemsSource = {"off"}, .SelectedIndex = 0, .IsEnabled = False})
        stack.Children.Add(New CheckBox() With {.Content = "check", .IsChecked = True})
        stack.Children.Add(New CheckBox() With {.Content = "check off", .IsChecked = True, .IsEnabled = False})
        Dim view As New GridView()
        view.Columns.Add(New GridViewColumn() With {.Header = "column", .Width = 120})
        stack.Children.Add(New ListView() With {.View = view, .Height = 60, .Background = w.Role("SurfaceSunken"),
                                                .Foreground = w.Role("TextPrimary")})
        stack.Children.Add(New ScrollBar() With {.Maximum = 100, .ViewportSize = 10, .Value = 50, .Height = 200,
                                                 .HorizontalAlignment = HorizontalAlignment.Left})
        probe.Content = stack
        Dim window = DirectCast(probe.Background, SolidColorBrush).Color
        Layout(stack, 400, 500)
        Walk(stack, AddressOf DialogPart, window, sheet)
        ContactSheet.Shot(sheet.Tiles, "controls", stack, window)

        plain.ApplyTemplate()
        Dim list = DirectCast(DirectCast(plain.Template.FindName("PART_Popup", plain), Popup).Child, FrameworkElement)
        Dim part = Function(e As DependencyObject) "dialog-combo-list"
        Layout(list, Double.PositiveInfinity, Double.PositiveInfinity)
        Walk(list, part, window, sheet)
        Dim first = TryCast(plain.ItemContainerGenerator.ContainerFromIndex(0), ComboBoxItem)
        If first IsNot Nothing Then
            GetType(ComboBoxItem).GetProperty("IsHighlighted").GetSetMethod(True).Invoke(first, New Object() {True})
            Layout(list, Double.PositiveInfinity, Double.PositiveInfinity)
            Walk(list, part, window, sheet)
        End If
        ContactSheet.Shot(sheet.Tiles, "drop-down", list, window)
        probe.Close()
    End Sub

    Private Function DialogPart(e As DependencyObject) As String
        Dim cur = e
        While cur IsNot Nothing
            If TypeOf cur Is ScrollBar Then Return "scroll-bar"
            If TypeOf cur Is ComboBox Then Return "dialog-combo"
            If TypeOf cur Is CheckBox Then Return "dialog-check"
            If TypeOf cur Is GridViewColumnHeader Then Return "dialog-header"
            If TypeOf cur Is ListBox Then Return "dialog-list"
            If TypeOf cur Is TextBox Then Return "dialog-edit"
            If TypeOf cur Is Button Then Return "dialog-button"
            cur = VisualTreeHelper.GetParent(cur)
        End While
        Return "dialog-text"
    End Function

    ' ---- the file list's own drawing ----------------------------------------------------------------

    Private ReadOnly RowElements As New Dictionary(Of String, String)(StringComparer.Ordinal) From {
        {"..", "parent"}, {"docs", "folder"}, {"hidden.txt", "hidden"},
        {"photo.jpg", "kind-picture"}, {"film.mkv", "kind-video"}, {"song.flac", "kind-audio"}, {"report.pdf", "kind-book"},
        {"list.m3u8", "kind-stream"}, {"backup.7z", "kind-archive"}, {"letter.docx", "kind-document"},
        {"new.bin", "age-minutes"}, {"hour.bin", "age-hour"}, {"day.bin", "age-day"},
        {"plain.xyz", ""}, {"marked.xyz", "marked"}, {"cursor.xyz", ""}}

    Private Function SampleRows() As List(Of PanelItem)
        Dim now = DateTime.Now
        Dim old = now.AddDays(-30)
        Dim items = RowElements.Keys.Select(
            Function(name)
                If name = ".." Then Return PanelItem.Parent()
                Dim stamp = If(name = "new.bin", now.AddMinutes(-3), If(name = "hour.bin", now.AddMinutes(-40),
                            If(name = "day.bin", now.AddHours(-5), old)))
                Return New PanelItem(name, 12345, stamp, name = "docs",
                                     If(name = "hidden.txt", FileAttributes.Hidden, FileAttributes.Normal))
            End Function).ToList()
        items.Single(Function(i) i.Name = "marked.xyz").Marked = True
        Return items
    End Function

    Private Sub MeasureList(w As CommanderWindow, sheet As Sheet)
        Dim list = w.LeftView.List
        list.SetItems(SampleRows())
        For Each pass In {(Cursor:="cursor.xyz", Focused:=True), (Cursor:="marked.xyz", Focused:=True), (Cursor:="plain.xyz", Focused:=False)}
            Dim at = Enumerable.Range(0, list.Items.Count).First(Function(i) list.Items(i).Name = pass.Cursor)
            list.DrawFocusedForTest = pass.Focused
            list.MoveCursor(at)
            list.InvalidateVisual()
            Layout(DirectCast(w.Content, FrameworkElement), 1280, 800)
            ReadDrawing(list, pass.Focused, sheet)
            ContactSheet.Shot(sheet.Tiles, "list, cursor on " & pass.Cursor & If(pass.Focused, "", ", unfocused"),
                              list, DirectCast(w.Background, SolidColorBrush).Color)
        Next
        list.DrawFocusedForTest = False
    End Sub

    ' The fills in paint order; each glyph run is measured against the last fill under it.
    Private Sub ReadDrawing(list As PanelList, focused As Boolean, sheet As Sheet)
        Dim fills As New List(Of (Area As Rect, Colour As Color))()
        Dim read As Action(Of Drawing, Matrix) = Nothing
        read = Sub(d As Drawing, at As Matrix)
                   Dim group = TryCast(d, DrawingGroup)
                   If group IsNot Nothing Then
                       Dim inner = If(group.Transform Is Nothing, at, Matrix.Multiply(group.Transform.Value, at))
                       For Each child In group.Children
                           read(child, inner)
                       Next
                       Return
                   End If
                   Dim shape = TryCast(d, GeometryDrawing)
                   If shape IsNot Nothing Then
                       Dim area = Rect.Transform(shape.Geometry.Bounds, at)
                       Dim middle = New Point(area.X + area.Width / 2, area.Y + area.Height / 2)
                       Dim fill = TryCast(shape.Brush, SolidColorBrush)
                       If fill IsNot Nothing Then
                           ' The mark bar: a narrow fill at the left edge of a row.
                           If area.X < 1.5 AndAlso area.Width >= 2 AndAlso area.Width <= 6 AndAlso area.Height > 8 AndAlso
                              area.Height <= list.RowHeight + 1 Then
                               sheet.Add("panel-mark-bar", fill.Color, Under(fills, middle), False, "mark bar")
                           End If
                           ' 1px hairline dividers (column/header grid lines) are borders, not background surfaces under text or the cursor frame.
                           If area.Width > 1.5 AndAlso area.Height > 1.5 Then fills.Add((area, fill.Color))
                       ElseIf shape.Pen IsNot Nothing AndAlso area.Height > 8 AndAlso area.Height <= list.RowHeight + 1 Then
                           Dim pen = TryCast(shape.Pen.Brush, SolidColorBrush)
                           If pen IsNot Nothing Then sheet.Add("panel-cursor-frame", pen.Color, Under(fills, middle), False, "cursor frame")
                       End If
                       Return
                   End If
                   Dim glyphs = TryCast(d, GlyphRunDrawing)
                   If glyphs Is Nothing Then Return
                   Dim words = New String(glyphs.GlyphRun.Characters.ToArray()).Trim()
                   Dim paint = TryCast(glyphs.ForegroundBrush, SolidColorBrush)
                   If words.Length = 0 OrElse paint Is Nothing Then Return
                   Dim origin = at.Transform(glyphs.GlyphRun.BaselineOrigin)
                   Dim element = "panel-header"
                   If origin.Y > list.HeaderHeight Then
                       Dim index = list.TopIndex + CInt(Math.Floor((origin.Y - 3 - list.HeaderHeight) / list.RowHeight))
                       If index < 0 OrElse index >= list.Items.Count Then Return
                       Dim kind As String = Nothing
                       RowElements.TryGetValue(list.Items(index).Name, kind)
                       If focused AndAlso index = list.CursorIndex Then
                           element = If(list.Items(index).Marked, "panel-row-cursor-marked", "panel-row-cursor")
                       Else
                           element = If(String.IsNullOrEmpty(kind), "panel-row", "panel-row-" & kind)
                       End If
                   End If
                   sheet.Add(element, paint.Color, Under(fills, New Point(origin.X + 1, origin.Y - 3)), False, words)
               End Sub
        Dim drawn = VisualTreeHelper.GetDrawing(list)
        If drawn IsNot Nothing Then read(drawn, Matrix.Identity)
    End Sub

    Private Function Under(fills As List(Of (Area As Rect, Colour As Color)), p As Point) As Color
        Dim colour = Colors.White
        For Each fill In fills
            If Not fill.Area.Contains(p) Then Continue For
            colour = Mix(fill.Colour, colour, fill.Colour.A / 255.0)
        Next
        Return colour
    End Function

End Module
