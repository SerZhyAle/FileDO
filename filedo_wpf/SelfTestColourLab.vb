Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Reflection
Imports System.Windows
Imports System.Windows.Controls
Imports System.Windows.Controls.Primitives
Imports System.Windows.Documents
Imports System.Windows.Media
Imports System.Windows.Shapes
Imports System.Windows.Threading
Imports Sza.UiKit.Controls
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Glyphs
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell
Imports Sza.UiKit.Theme

' The colour lab of the GUI shell (FILEDO-0587; run from SelfTest.Run, or alone with "--selftest colour-lab").
' Light, dark and Windows high contrast: every page of the shell window, a destructive dialog and a bench of the
' controls in their rarer states are laid out without being shown, and each rendered text and glyph is measured
' against the surface painted under it. Rows are colour-lab:gui:shell:<mode>:<element>; the inventory and floors
' are ColourElement.Shell. An element with no row there fails "unlisted", a listed one that was not rendered
' fails "coverage". High contrast is measured with the system colours Windows answers on this PC.
Friend Module SelfTestColourLab

    Private Const Prefix As String = "colour-lab:gui:shell:"
    Private Const TagPrefix As String = "lab:"

    Private NotInheritable Class Measured
        Public Ratio As Double
        Public Floor As Double
        Public Detail As String
    End Class

    ' The worst pair of each element; the elements nobody listed.
    Private NotInheritable Class Sheet
        Public ReadOnly Worst As New Dictionary(Of String, Measured)(StringComparer.Ordinal)
        Public ReadOnly Unlisted As New SortedSet(Of String)(StringComparer.Ordinal)
        Public Page As String = ""
        Public ReadOnly Tiles As New List(Of ContactSheet.Tile)()

        Public Sub Add(element As String, ink As Color, surface As Color, disabled As Boolean, sample As String)
            Dim def = ColourElement.Shell.FirstOrDefault(Function(e) e.Id = element)
            If def Is Nothing Then
                Unlisted.Add(element & " '" & sample & "' on " & Page)
                Return
            End If
            Dim floor = If(disabled, ColourElement.DisabledFloor, def.Floor)
            Dim ratio = ThemePalette.ContrastRatio(ink, surface)
            Dim old As Measured = Nothing
            If Worst.TryGetValue(element, old) AndAlso old.Ratio / old.Floor <= ratio / floor Then Return
            Worst(element) = New Measured() With {
                .Ratio = ratio, .Floor = floor,
                .Detail = String.Format(CultureInfo.InvariantCulture, "ratio {0:0.00}:1, floor {1}, ink {2} on {3}, '{4}' on {5}",
                                        ratio, floor, Hex(ink), Hex(surface), sample, Page)}
        End Sub
    End Class

    Private Function Hex(c As Color) As String
        Return String.Format("#{0:X2}{1:X2}{2:X2}", c.R, c.G, c.B)
    End Function

    Public Sub Run(check As Action(Of String, Boolean, String))
        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Dim catalog = FileDoKitHost.EnsureKitSession(host, ownsHost)
        Dim savedTheme = host.ThemeOverride
        Dim savedContrast = host.HighContrastOverride
        Dim savedDemo = HistoryPageSpec.DemoRowsForCapture
        Dim rows = 0
        Try
            HistoryPageSpec.DemoRowsForCapture = HistoryPageSpec.SyntheticDemoRows()
            CheckWrongInkIsCaught(check, host)
            For Each mode In {"light", "dark", "hc"}
                host.ThemeOverride = If(mode = "dark", "dark", "light")
                host.HighContrastOverride = mode = "hc"
                ' The application's own dictionaries are rebuilt only on this signal.
                host.NotifyThemeChanged()
                Dim sheet As New Sheet()
                MeasureShell(check, mode, host, catalog, sheet)
                MeasureBench(host, sheet)
                MeasureDialog(host, sheet)
                rows += Report(check, mode, sheet)
                ContactSheet.Save("gui-" & If(mode = "hc", "high-contrast", mode), sheet.Tiles)
                SelfTest.DrainIdleForProbe(collect:=True)
            Next
        Finally
            KitApp.CloseAll()
            HistoryPageSpec.DemoRowsForCapture = savedDemo
            host.ThemeOverride = savedTheme
            host.HighContrastOverride = savedContrast
            host.NotifyThemeChanged()
            If ownsHost Then host.Dispose()
        End Try
        check(Prefix & "rows", rows > 0, rows.ToString(CultureInfo.InvariantCulture) & " rows run")
    End Sub

    Private Function Report(check As Action(Of String, Boolean, String), mode As String, sheet As Sheet) As Integer
        Dim head = Prefix & mode & ":"
        Dim missing As New List(Of String)()
        For Each element In ColourElement.Shell
            Dim m As Measured = Nothing
            If sheet.Worst.TryGetValue(element.Id, m) Then
                check(head & element.Id, m.Ratio + 0.0001 >= m.Floor, m.Detail)
            Else
                missing.Add(element.Id)
            End If
        Next
        check(head & "coverage", missing.Count = 0, String.Join(", ", missing))
        check(head & "unlisted", sheet.Unlisted.Count = 0, String.Join("; ", sheet.Unlisted))
        Return sheet.Worst.Count + 2
    End Function

    ' The control: light words on a light box under the dark palette have to fail.
    Private Sub CheckWrongInkIsCaught(check As Action(Of String, Boolean, String), host As FileDoKitHost)
        host.ThemeOverride = "dark"
        host.HighContrastOverride = False
        Dim words As New TextBlock() With {.Text = "wrong", .Tag = TagPrefix & "label"}
        words.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key("TextPrimary"))
        Dim sheet As New Sheet()
        Measure(host, New Border() With {.Background = Brushes.White, .Child = words}, sheet)
        Dim m As Measured = Nothing
        check(Prefix & "control:light-text-on-light-fails", sheet.Worst.TryGetValue("label", m) AndAlso m.Ratio < m.Floor,
              If(m Is Nothing, "not measured", m.Detail))
    End Sub

    ' ---- the shell window ----------------------------------------------------------------------------

    Private Sub MeasureShell(check As Action(Of String, Boolean, String), mode As String, host As FileDoKitHost,
                             catalog As KitCatalog, sheet As Sheet)
        Dim window As New KitWindow(catalog.Windows(0), host)
        Try
            Dim failed As New List(Of String)()
            Dim painted = TryCast(window.Background, SolidColorBrush)
            Dim wanted = host.Palette().ColorOf("SurfaceWindow")
            check(Prefix & mode & ":palette-applied", painted IsNot Nothing AndAlso painted.Color = wanted,
                  "window " & If(painted Is Nothing, "none", Hex(painted.Color)) & ", palette " & Hex(wanted))
            For Each id In {"rail_job_capacity", "rail_job_copy", "rail_job_history", "rail_job_command",
                            "rail_job_commands", "rail_job_settings", "rail_job_about"}
                window.Navigate(id, Nothing)
                If window.CurrentPageId <> id Then failed.Add(id)
                Dim root = DirectCast(window.Content, FrameworkElement)
                Layout(root, 1200, 900)
                sheet.Page = id
                Dim back = TryCast(window.Background, SolidColorBrush)
                Walk(root, If(back Is Nothing, host.Palette().ColorOf("SurfaceWindow"), back.Color), sheet)
                ContactSheet.Shot(sheet.Tiles, id, root, If(back Is Nothing, host.Palette().ColorOf("SurfaceWindow"), back.Color))
            Next
            check(Prefix & mode & ":pages", failed.Count = 0, String.Join(", ", failed))
        Finally
            window.Close()
            SelfTest.DrainIdleForProbe()
        End Try
    End Sub

    Private Sub Layout(element As FrameworkElement, width As Double, height As Double)
        element.Measure(New Size(width, height))
        element.Arrange(New Rect(0, 0, If(Double.IsInfinity(width), element.DesiredSize.Width, width),
                                 If(Double.IsInfinity(height), element.DesiredSize.Height, height)))
        element.UpdateLayout()
        ' Kit lists and pages apply their rows on the dispatcher.
        element.Dispatcher.Invoke(Sub()
                                  End Sub, DispatcherPriority.ContextIdle)
        element.UpdateLayout()
    End Sub

    ' ---- the bench and the dialog --------------------------------------------------------------------

    ' A panel on the palette's card surface, carrying the same dictionaries a kit window carries.
    Private Sub Measure(host As FileDoKitHost, content As FrameworkElement, sheet As Sheet)
        Dim holder As New Border() With {.Child = content, .Width = 640}
        KitApp.MergeBaseDictionaries(holder.Resources, host)
        holder.SetResourceReference(Border.BackgroundProperty, ThemeResources.Key("SurfaceRaised"))
        TextElement.SetForeground(holder, ThemePalette.FrozenBrush(host.Palette().ColorOf("TextPrimary")))
        Layout(holder, 640, Double.PositiveInfinity)
        Walk(holder, host.Palette().ColorOf("SurfaceRaised"), sheet)
        ContactSheet.Shot(sheet.Tiles, "controls", holder, host.Palette().ColorOf("SurfaceRaised"))
    End Sub

    Private Function Named(Of T As FrameworkElement)(element As T, id As String) As T
        element.Tag = TagPrefix & id
        Return element
    End Function

    Private Sub MeasureBench(host As FileDoKitHost, sheet As Sheet)
        sheet.Page = "bench"
        Dim bench As New StackPanel()
        bench.Children.Add(Named(WpfControlKit.MakeLabel("label"), "label"))
        bench.Children.Add(Named(WpfControlKit.MakeLabel("muted", "TextMuted"), "label-muted"))
        For Each role In {"Success", "Info", "Warning", "Danger"}
            bench.Children.Add(Named(WpfControlKit.MakeLabel(role, role), "label-status"))
            bench.Children.Add(Named(WpfControlKit.MakeBadge(role, role & "Tint", role), "badge"))
        Next
        bench.Children.Add(Named(WpfControlKit.MakeBadge("plain", "Control", "TextPrimary"), "badge"))
        bench.Children.Add(Named(WpfControlKit.MakeStepHeader("step"), "step-header"))

        For Each isOn In {True, False}
            Dim tail = If(isOn, "", "-disabled")
            For Each tone In {Nothing, "Accent", "Danger"}
                Dim button = WpfControlKit.MakeGlyphButton("run", "action.run", tone)
                button.IsEnabled = isOn
                bench.Children.Add(Named(button, "button" & If(isOn, If(tone Is Nothing, "", "-" & tone.ToLowerInvariant()), tail)))
            Next
            Dim box = WpfControlKit.MakeCheckBox("check")
            box.IsChecked = True
            Dim radio = WpfControlKit.MakeRadioButton("radio", "lab" & tail)
            radio.IsChecked = True
            Dim field = WpfControlKit.MakeTextBox("field")
            field.Text = "text"
            Dim combo = WpfControlKit.MakeComboBox("combo")
            combo.Items.Add("choice")
            combo.SelectedIndex = 0
            Dim typed = WpfControlKit.MakeComboBox("typed", editable:=True)
            typed.Text = "typed"
            Dim secret As New SecretPairControl("secret")
            secret.PasswordBox.Password = "secret"
            For Each pair In New(Element As Control, Id As String)() {
                (box, "checkbox"), (radio, "radio"), (field, "text-box"), (combo, "combo-box"),
                (typed, "combo-box"), (secret.PasswordBox, "password-box")}
                pair.Element.IsEnabled = isOn
                Named(pair.Element, pair.Id & tail)
            Next
            For Each child In New UIElement() {box, radio, field, combo, typed, secret.Host}
                bench.Children.Add(child)
            Next
        Next

        Dim progress = WpfControlKit.MakeProgressBar()
        progress.Value = 50
        bench.Children.Add(Named(progress, "progress-bar"))
        Dim log As New KitLogView("output") With {.Height = 120, .CopyCaption = "copy", .CopyAllCaption = "copy all"}
        bench.Children.Add(Named(New ScrollBar() With {.Maximum = 100, .ViewportSize = 10, .Value = 50, .Height = 120}, "scroll-bar"))
        Measure(host, bench, sheet)
        For Each combo In bench.Children.OfType(Of ComboBox)().Where(Function(c) c.IsEnabled)
            MeasureDropDown(host, combo, sheet)
        Next
        MeasureLog(host, log, sheet)

        ' The recent-commands menu of the Command page and a tooltip: each in its own tree, as a popup is.
        Dim menu As New ContextMenu()
        menu.Items.Add(New MenuItem() With {.Header = "recent"})
        menu.Items.Add(New MenuItem() With {.Header = "none", .IsEnabled = False})
        MeasurePopup(menu, sheet)
        MeasurePopup(New ToolTip() With {.Content = "tip"}, sheet)
    End Sub

    ' The log view hands its lines to the list only once it is loaded, on a timer of its own.
    Private Sub MeasureLog(host As FileDoKitHost, log As KitLogView, sheet As Sheet)
        Dim holder As New Border() With {.Child = log, .Width = 640}
        KitApp.MergeBaseDictionaries(holder.Resources, host)
        Layout(holder, 640, 160)
        log.RaiseEvent(New RoutedEventArgs(FrameworkElement.LoadedEvent))
        log.Append("a line of output")
        Dim frame As New DispatcherFrame()
        Dim timer As New DispatcherTimer() With {.Interval = TimeSpan.FromMilliseconds(150)}
        AddHandler timer.Tick, Sub()
                                   timer.Stop()
                                   frame.Continue = False
                               End Sub
        timer.Start()
        Dispatcher.PushFrame(frame)
        Layout(holder, 640, 160)
        ' The list paints its own surface; the window colour stands behind it.
        Walk(holder, host.Palette().ColorOf("SurfaceWindow"), sheet)
        ContactSheet.Shot(sheet.Tiles, "log", holder, host.Palette().ColorOf("SurfaceWindow"))
        log.RaiseEvent(New RoutedEventArgs(FrameworkElement.UnloadedEvent))
    End Sub

    ' Nothing is handed to the popup: like one in the running shell, it has only the application's dictionaries.
    ' The list of a combo box: its popup's content, laid out without opening the popup.
    Private Sub MeasureDropDown(host As FileDoKitHost, combo As ComboBox, sheet As Sheet)
        Dim popup = TryCast(combo.Template?.FindName("PART_Popup", combo), Popup)
        Dim list = TryCast(popup?.Child, FrameworkElement)
        If list Is Nothing Then
            sheet.Unlisted.Add("combo box without a list")
            Return
        End If
        Layout(list, 300, Double.PositiveInfinity)
        Walk(list, host.Palette().ColorOf("SurfaceRaised"), sheet)
        ContactSheet.Shot(sheet.Tiles, "combo list", list, host.Palette().ColorOf("SurfaceRaised"))
    End Sub

    Private Sub MeasurePopup(popup As Control, sheet As Sheet)
        popup.ApplyTemplate()
        Layout(popup, Double.PositiveInfinity, Double.PositiveInfinity)
        Walk(popup, SystemColors.MenuColor, sheet)
        ContactSheet.Shot(sheet.Tiles, popup.GetType().Name, popup, SystemColors.MenuColor)
    End Sub

    Private Sub MeasureDialog(host As FileDoKitHost, sheet As Sheet)
        sheet.Page = "dialog"
        Dim spec = DestructiveDialogs.CleanTestFiles(Localization.GetDict("en"), "D:\Test")
        Dim holder As New Border() With {.Child = DialogRoot(spec, host), .Tag = TagPrefix & "dialog"}
        KitApp.MergeBaseDictionaries(holder.Resources, host)
        WpfControlKit.ApplyDialogStyleOverrides(holder.Resources)
        holder.SetResourceReference(Border.BackgroundProperty, ThemeResources.Key("SurfaceWindow"))
        Layout(holder, 560, 420)
        Walk(holder, host.Palette().ColorOf("SurfaceWindow"), sheet)
        ContactSheet.Shot(sheet.Tiles, "dialog", holder, host.Palette().ColorOf("SurfaceWindow"))
    End Sub

    ' The dialog's client area without its window: the kit builds it, but offers no public door to it.
    Private Function DialogRoot(spec As DialogSpec, host As FileDoKitHost) As FrameworkElement
        Const AnyStatic As BindingFlags = BindingFlags.Static Or BindingFlags.Public Or BindingFlags.NonPublic
        Dim view = GetType(KitDialogs).GetMethod("CreateView", AnyStatic).Invoke(Nothing, New Object() {spec, host})
        Dim parts = GetType(KitDialogs).GetMethod("BuildClient", AnyStatic).Invoke(Nothing, New Object() {spec, view, host})
        Dim root = parts.GetType().GetProperty("Root", BindingFlags.Instance Or BindingFlags.Public Or BindingFlags.NonPublic)
        Return DirectCast(root.GetValue(parts), FrameworkElement)
    End Function

    ' ---- the visual tree -----------------------------------------------------------------------------

    ' Every visible text, edit and glyph under node.
    Private Sub Walk(node As DependencyObject, fallback As Color, sheet As Sheet)
        Dim element = TryCast(node, UIElement)
        If element IsNot Nothing AndAlso (element.Visibility <> Visibility.Visible OrElse element.Opacity = 0) Then Return

        If TypeOf node Is TextBlock Then
            Dim t = DirectCast(node, TextBlock)
            Dim words = New TextRange(t.ContentStart, t.ContentEnd).Text.Trim()
            If words.Length > 0 Then Add(t, t.Foreground, words, False, fallback, sheet)
        ElseIf TypeOf node Is TextBox Then
            Dim box = DirectCast(node, TextBox)
            If box.Text.Length > 0 Then Add(box, box.Foreground, box.Text, False, fallback, sheet)
        ElseIf TypeOf node Is PasswordBox Then
            Dim secret = DirectCast(node, PasswordBox)
            If secret.Password.Length > 0 Then Add(secret, secret.Foreground, "password dots", False, fallback, sheet)
        ElseIf TypeOf node Is KitGlyph Then
            Dim glyph = DirectCast(node, KitGlyph)
            If glyph.ActualWidth > 0 Then Add(glyph, GlyphInk(glyph), "glyph " & glyph.GlyphId, True, fallback, sheet)
        ElseIf TypeOf node Is System.Windows.Shapes.Path Then
            Dim shape = DirectCast(node, System.Windows.Shapes.Path)
            ' The arrow of a scroll bar with nothing to scroll tells nothing: not measured.
            If Not InIdleScrollBar(shape) Then
                Add(shape, If(Visible(shape.Fill), shape.Fill, shape.Stroke), "path", True, fallback, sheet)
            End If
        ElseIf TypeOf node Is Ellipse Then
            ' The dot of a chosen radio button.
            Dim dot = DirectCast(node, Ellipse)
            If dot.Name = "Dot" Then Add(dot, dot.Fill, "radio dot", True, fallback, sheet)
        ElseIf TypeOf node Is ProgressBar Then
            Dim bar = DirectCast(node, ProgressBar)
            Dim filled = TryCast(bar.Template?.FindName("PART_Indicator", bar), FrameworkElement)
            Dim ink As Brush = Nothing
            If TypeOf filled Is Border Then ink = DirectCast(filled, Border).Background
            If TypeOf filled Is Panel Then ink = DirectCast(filled, Panel).Background
            If ink Is Nothing Then ink = bar.Foreground
            ' The fill is read against the bar's own track, not the card around it.
            Dim track = TryCast(bar.Background, SolidColorBrush)
            Add(bar, ink, "indicator", True, If(track Is Nothing, fallback, track.Color), sheet, track IsNot Nothing)
        End If

        For i = 0 To VisualTreeHelper.GetChildrenCount(node) - 1
            Walk(VisualTreeHelper.GetChild(node, i), fallback, sheet)
        Next
    End Sub

    ' A glyph with no ink of its own takes the text colour it inherits.
    Private Function GlyphInk(glyph As KitGlyph) As Brush
        Return If(glyph.Ink, TextElement.GetForeground(glyph))
    End Function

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

    Private Sub Add(e As FrameworkElement, brush As Brush, sample As String, mark As Boolean, fallback As Color, sheet As Sheet,
                    Optional onFallback As Boolean = False)
        If Not Visible(brush) Then Return
        Dim tone As Color
        Dim solid = TryCast(brush, SolidColorBrush)
        If solid IsNot Nothing Then
            tone = solid.Color
        Else
            Dim gradient = TryCast(brush, GradientBrush)
            If gradient Is Nothing Then Return
            tone = gradient.GradientStops(0).Color
        End If
        Dim opacity = 1.0
        Dim cur As DependencyObject = e
        While cur IsNot Nothing
            If TypeOf cur Is UIElement Then opacity *= DirectCast(cur, UIElement).Opacity
            ' Windows' stock scroll bar dims its arrows at rest under every theme: taken at full strength.
            If TypeOf cur Is ScrollBar Then opacity = 1
            cur = VisualTreeHelper.GetParent(cur)
        End While
        If opacity = 0 Then Return
        Dim surface = If(onFallback, fallback, SurfaceOf(e, fallback))
        Dim shown = Mix(tone, surface, tone.A / 255.0 * opacity)
        sheet.Add(Part(e, mark), shown, surface, Not e.IsEnabled, If(sample.Length > 30, sample.Substring(0, 30), sample))
    End Sub

    ' The inventory element e belongs to: the bench's own tag, else what kind of control holds it.
    Private Function Part(e As DependencyObject, mark As Boolean) As String
        Dim cur = e
        Dim inBody = False
        While cur IsNot Nothing
            Dim element = TryCast(cur, FrameworkElement)
            Dim tag = TryCast(element?.Tag, String)
            If tag IsNot Nothing AndAlso tag.StartsWith(TagPrefix, StringComparison.Ordinal) Then
                Dim id = tag.Substring(TagPrefix.Length)
                If id = "dialog" Then Return If(mark, "dialog-glyph", "dialog-text")
                Return If(mark AndAlso id <> "scroll-bar" AndAlso id <> "progress-bar", id & "-mark", id)
            End If
            If TypeOf cur Is ScrollBar Then Return "scroll-bar"
            If TypeOf cur Is ToolTip Then Return "tooltip"
            If TypeOf cur Is ComboBoxItem Then Return "combo-list"
            If TypeOf cur Is MenuItem Then Return If(DirectCast(cur, MenuItem).IsEnabled, "context-item", "context-item-disabled")
            Dim type = cur.GetType().Name
            If type = "NavRailItem" Then
                Dim item = AutomationId(element)
                If item.StartsWith("rail_group_", StringComparison.Ordinal) Then Return If(mark, "rail-group-mark", "rail-group")
                Return If(mark, "rail-item-mark", "rail-item")
            End If
            If type = "SearchBox" Then Return If(mark, "search-mark", "search-box")
            If type = "PageHeader" Then Return If(mark, "page-header-mark", "page-header")
            If type = "KitLogView" Then Return "log-view"
            If TypeOf cur Is Button OrElse TypeOf cur Is ToggleButton AndAlso Not TypeOf cur Is CheckBox AndAlso Not TypeOf cur Is RadioButton Then
                ' The arrow of a combo box is a toggle button: it belongs to the combo box around it.
                If Not TypeOf cur Is Button AndAlso VisualTreeHelper.GetParent(cur) IsNot Nothing AndAlso Inside(Of ComboBox)(cur) Then
                    Return "combo-box-mark"
                End If
                Return If(mark, "button-mark", "button")
            End If
            If TypeOf cur Is CheckBox Then Return If(mark, "checkbox-mark", "checkbox")
            If TypeOf cur Is RadioButton Then Return If(mark, "radio-mark", "radio")
            If TypeOf cur Is ComboBox Then Return If(mark, "combo-box-mark", "combo-box")
            If TypeOf cur Is TextBox Then Return "text-box"
            If TypeOf cur Is PasswordBox Then Return "password-box"
            If element IsNot Nothing AndAlso (element.Name = "PART_Body" OrElse element.Name = "PART_ContentPane") Then inBody = True
            cur = VisualTreeHelper.GetParent(cur)
        End While
        If inBody Then Return If(mark, "page-glyph", "page-text")
        Return "unlisted:" & e.GetType().Name & " in " & Ancestry(e)
    End Function

    Private Function Inside(Of T As DependencyObject)(e As DependencyObject) As Boolean
        Dim cur = VisualTreeHelper.GetParent(e)
        While cur IsNot Nothing
            If TypeOf cur Is T Then Return True
            cur = VisualTreeHelper.GetParent(cur)
        End While
        Return False
    End Function

    Private Function AutomationId(element As FrameworkElement) As String
        Return If(element Is Nothing, "", System.Windows.Automation.AutomationProperties.GetAutomationId(element))
    End Function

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

    ' The colour painted under e: going up the tree, the backgrounds of the ancestors and of the boxes drawn
    ' before e's branch in the same panel (a row's selection fill is such a sibling), see-through ones laid over.
    Private Function SurfaceOf(e As FrameworkElement, fallback As Color) As Color
        Dim layers As New List(Of Color)()
        Dim found = fallback
        Dim middle = New Point(e.ActualWidth / 2, e.ActualHeight / 2)
        Dim cur As DependencyObject = e
        Dim below As DependencyObject = Nothing
        While cur IsNot Nothing
            Dim brushes As New List(Of (Brush As Brush, Opacity As Double))()
            If below IsNot Nothing AndAlso TypeOf cur Is Panel Then
                Dim at = -1
                For i = 0 To VisualTreeHelper.GetChildrenCount(cur) - 1
                    If VisualTreeHelper.GetChild(cur, i) Is below Then at = i
                Next
                For i = at - 1 To 0 Step -1
                    Dim side = TryCast(VisualTreeHelper.GetChild(cur, i), FrameworkElement)
                    If side Is Nothing OrElse side.Visibility <> Visibility.Visible OrElse Not Covers(side, e, middle) Then Continue For
                    If TypeOf side Is Border Then brushes.Add((DirectCast(side, Border).Background, side.Opacity))
                    If TypeOf side Is Shape Then brushes.Add((DirectCast(side, Shape).Fill, side.Opacity))
                Next
            End If
            If TypeOf cur Is TextBlock Then brushes.Add((DirectCast(cur, TextBlock).Background, 1.0))
            If TypeOf cur Is Border Then brushes.Add((DirectCast(cur, Border).Background, 1.0))
            If TypeOf cur Is Panel Then brushes.Add((DirectCast(cur, Panel).Background, 1.0))
            Dim solidUnder = False
            For Each entry In brushes
                Dim solid = TryCast(entry.Brush, SolidColorBrush)
                If solid Is Nothing Then Continue For
                Dim alpha = solid.Color.A / 255.0 * entry.Opacity
                If alpha >= 1 Then
                    found = solid.Color
                    solidUnder = True
                    Exit For
                End If
                If alpha > 0 Then layers.Add(Color.FromArgb(CByte(Math.Round(alpha * 255)), solid.Color.R, solid.Color.G, solid.Color.B))
            Next
            If solidUnder Then Exit While
            below = cur
            cur = VisualTreeHelper.GetParent(cur)
        End While
        For i = layers.Count - 1 To 0 Step -1
            found = Mix(layers(i), found, layers(i).A / 255.0)
        Next
        Return found
    End Function

    Private Function Covers(box As FrameworkElement, e As FrameworkElement, middle As Point) As Boolean
        If box.ActualWidth <= 0 OrElse box.ActualHeight <= 0 Then Return False
        Dim common = TryCast(VisualTreeHelper.GetParent(box), Visual)
        If common Is Nothing Then Return False
        Dim point = e.TransformToAncestor(common).Transform(middle)
        Return box.TransformToAncestor(common).TransformBounds(New Rect(0, 0, box.ActualWidth, box.ActualHeight)).Contains(point)
    End Function

End Module
