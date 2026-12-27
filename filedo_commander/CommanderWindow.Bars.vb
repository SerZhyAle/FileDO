Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives
Imports System.Windows.Input

' The bars on screen (FILEDO-0430): under the menu the top bar - the bar with the top place, else one of
' the five category bars (Alt+1..Alt+5 in the Total Commander scheme, or a click on its name) - and
' between the panels a slim bar of frequent actions, switched off in the View menu. A sub-bar opens
' as a menu. Alt+Shift+F11 and Alt+Shift+F12 put the focus on the bars; Esc gives it back to the panel.
' A button whose program or file is missing stays, says so in its tooltip and in one plain line when
' clicked. What a FileDO button runs on the panels is left to FILEDO-0431: it types its command into the
' command line.
Partial Public NotInheritable Class CommanderWindow

    Public Const BarCategorySetting As String = "bars.category"
    Public Const CenterBarSetting As String = "bars.center"
    Public Const LargeBarSetting As String = "bars.large"

    Friend Property BarSet As BarLibrary
    Friend ReadOnly Property TopBarRow As DockPanel = New DockPanel() With {.LastChildFill = True}
    Friend ReadOnly Property TopBarItems As WrapPanel = New WrapPanel()
    ' A wrap panel: in a window too short for every button the bar takes a second column.
    Friend ReadOnly Property CenterBar As WrapPanel = New WrapPanel() With {.Orientation = Orientation.Vertical}

    Friend Event BarsChanged As EventHandler

    ' 0 = the bar with the top place; 1..5 = a category bar.
    Friend Property BarCategory As Integer
    Private _centerShown As Boolean = True
    Private _largeBars As Boolean

    Friend ReadOnly Property CenterBarShown As Boolean
        Get
            Return _centerShown
        End Get
    End Property

    Friend ReadOnly Property LargeBarIcons As Boolean
        Get
            Return _largeBars
        End Get
    End Property

    Friend Sub SetLargeBarIcons(large As Boolean)
        _largeBars = large
        _store.SharedPart.SetFlag(LargeBarSetting, _largeBars)
        SaveShared()
        RefreshBars()
    End Sub

    ' Called once from the constructor, before the panels: the top row goes under the menu.
    Private Function BuildBarRow() As DockPanel
        TopBarRow.Background = Role("SurfaceRaised")
        AutomationProperties.SetName(TopBarRow, CommanderText.T("bars.top", LanguageCode))
        KeyboardNavigation.SetTabNavigation(TopBarRow, KeyboardNavigationMode.Cycle)
        KeyboardNavigation.SetDirectionalNavigation(TopBarRow, KeyboardNavigationMode.Cycle)
        TopBarRow.Children.Add(TopBarItems)
        CenterBar.Background = Role("SurfaceRaised")
        AutomationProperties.SetName(CenterBar, CommanderText.T("bars.name.center", LanguageCode))
        KeyboardNavigation.SetTabNavigation(CenterBar, KeyboardNavigationMode.Cycle)
        KeyboardNavigation.SetDirectionalNavigation(CenterBar, KeyboardNavigationMode.Cycle)
        WireBarDrops()
        Return TopBarRow
    End Function

    Private Sub AttachBarActions()
        _centerShown = _store.SharedPart.GetFlag(CenterBarSetting, True)
        _largeBars = _store.SharedPart.GetFlag(LargeBarSetting, False)
        For s = 1 To BarLibrary.CategoryCount
            Dim n = s
            Attach("bar.category." & n, Sub(c) ShowCategory(n))
            Actions.Find("bar.category." & n).IsChecked = Function() BarCategory = n
        Next
        Attach("bar.focusTop", Sub(c) FocusBar(TopBarRow))
        Attach("bar.focusSide", Sub(c) FocusBar(CenterBar))
        Attach("view.centerBar", Sub(c) SetCenterBar(Not _centerShown))
        Actions.Find("view.centerBar").IsChecked = Function() _centerShown
        Attach("view.barLargeIcons", Sub(c) SetLargeBarIcons(Not _largeBars))
        Actions.Find("view.barLargeIcons").IsChecked = Function() _largeBars
        AttachCornerActions()
        AttachPanel("view.selectedOnly", Sub(h) ToggleSelectedOnly(h))
        Actions.Find("view.selectedOnly").IsChecked = Function() WorkingListStore.IsWorkingListPath(ActiveHost.View.Folder) OrElse ActiveHost.View.OnlyNames IsNot Nothing
        Attach("folder.newFromCursor", Sub(c) NewFolderIn(If(c.Host, ActiveHost), c.Folder, DatedName(c.CursorItem)))
        Attach("bar.newChain", Sub(c) NewChain())
        LoadCorners()
        LoadBars()
    End Sub

    ' The starter bars on a first start, then the files; a refused file is named on the panel's note line.
    Friend Sub LoadBars()
        BarSet = New BarLibrary(_store.Folder)
        Try
            BarSet.SeedStarters()
            BarSet.Load()
            BarSet.UpgradeStarters()
        Catch
            ' A settings folder that cannot be read leaves the bars empty, never the window.
        End Try
        Dim saved = CInt(_store.SharedPart.GetNumber(BarCategorySetting, -1))
        If saved >= 1 AndAlso saved <= BarLibrary.CategoryCount AndAlso BarSet.BarAt(BarPlace.Category, saved) IsNot Nothing Then
            BarCategory = saved
        ElseIf BarSet.BarAt(BarPlace.Top) IsNot Nothing Then
            BarCategory = 0
        Else
            BarCategory = 1
        End If
        RefreshBars()
    End Sub

    ' The refusals of the bar files, one line each.
    Friend Function BarProblemLines() As List(Of String)
        If BarSet Is Nothing Then Return New List(Of String)()
        Return BarSet.Problems.Select(Function(p) p.Message(LanguageCode)).ToList()
    End Function

    Friend Function CurrentTopBar() As CommandBar
        If BarSet Is Nothing Then Return Nothing
        If BarCategory = 0 Then Return BarSet.BarAt(BarPlace.Top)
        Return BarSet.BarAt(BarPlace.Category, BarCategory)
    End Function

    Friend Sub ShowCategory(slot As Integer)
        If BarSet Is Nothing OrElse BarSet.BarAt(BarPlace.Category, slot) Is Nothing Then Return
        BarCategory = slot
        _store.SharedPart.SetNumber(BarCategorySetting, slot)
        SaveShared()
        RefreshBars()
    End Sub

    ' A click on a bar's name in the menu bar; 0 = the bar with the top place.
    Friend Sub SelectBar(slot As Integer)
        If slot <> 0 Then
            ShowCategory(slot)
            Return
        End If
        BarCategory = 0
        _store.SharedPart.SetNumber(BarCategorySetting, 0)
        SaveShared()
        RefreshBars()
    End Sub

    Friend Sub SetCenterBar(shown As Boolean)
        _centerShown = shown
        _store.SharedPart.SetFlag(CenterBarSetting, shown)
        SaveShared()
        RefreshBars()
    End Sub

    ' An action shows on the starter programs bar only when it can run now; on user-edited bars a pinned
    ' action of an installed program stays visible even on an older copy so clicking it gives the update message,
    ' while a missing program vanishes from every bar (FILEDO-0434).
    Friend Function BarActionAvailable(id As String) As Boolean
        Dim a = Actions.Find(id)
        Return a IsNot Nothing AndAlso a.CanRun
    End Function

    Friend Function BarActionAvailableForBar(bar As CommandBar, id As String) As Boolean
        Dim a = Actions.Find(id)
        If a Is Nothing Then Return False
        If a.CanRun Then Return True
        If bar IsNot Nothing AndAlso Not String.Equals(bar.FileName, "my-programs", StringComparison.OrdinalIgnoreCase) AndAlso
           a.Runs = ActionRuns.OwnerProgram Then
            Return ProgramInstalledForAction(a) IsNot Nothing
        End If
        Return False
    End Function

    Friend Sub RefreshBars()
        HideBarDropMarker()
        If BarSet Is Nothing Then Return
        RegisterBarKeys()
        If TopBarRow IsNot Nothing Then
            TopBarRow.Background = If(_look IsNot Nothing, _look.Brush("header.surface"), Role("SurfaceRaised"))
        End If
        If CenterBar IsNot Nothing Then
            CenterBar.Background = If(_look IsNot Nothing, _look.Brush("header.surface"), Role("SurfaceRaised"))
        End If
        Dim choices As New List(Of Tuple(Of Integer, CommandBar))()
        Dim top = BarSet.BarAt(BarPlace.Top)
        If top IsNot Nothing Then choices.Add(Tuple.Create(0, top))
        For s = 1 To BarLibrary.CategoryCount
            Dim bar = BarSet.BarAt(BarPlace.Category, s)
            If bar IsNot Nothing Then choices.Add(Tuple.Create(s, bar))
        Next
        RefreshBarMenu(choices)
        FillBar(TopBarItems, CurrentTopBar(), False)
        FillBar(CenterBar, BarSet.BarAt(BarPlace.Center), Not _stacked)
        PlaceCenterBar()
        RefreshCorners()
        RaiseEvent BarsChanged(Me, EventArgs.Empty)
    End Sub

    Private Shared Function WithKey(name As String, key As String) As String
        Return If(String.IsNullOrEmpty(key), name, name & " (" & key & ")")
    End Function

    ' A thin line across the bar: upright in a row, flat in the upright centre bar.
    Private Function BarSeparator(vertical As Boolean) As Border
        Return New Border() With {.Background = If(_look IsNot Nothing, _look.Brush("frame"), Role("Border")), .Focusable = False,
                                  .Width = If(vertical, Double.NaN, 1.0), .Height = If(vertical, 1.0, Double.NaN),
                                  .Margin = If(vertical, New Thickness(2, 3, 2, 3), New Thickness(3, 2, 3, 2))}
    End Function

    Private Sub FillBar(panel As Panel, bar As CommandBar, vertical As Boolean)
        panel.Children.Clear()
        If bar Is Nothing Then Return
        For Each entry In CommandBar.Visible(bar.Items, Function(id) BarActionAvailableForBar(bar, id))
            If entry.Type = BarItemType.Separator Then
                panel.Children.Add(BarSeparator(vertical))
            Else
                panel.Children.Add(MakeBarButton(entry, vertical))
            End If
        Next
        ' FILEDO-0435: runtime Scenarios sub-bar on the My programs bar when saved scenarios are loaded.
        If String.Equals(bar.FileName, "my-programs", StringComparison.OrdinalIgnoreCase) Then
            Dim scenarios = BuildScenariosSubBar()
            If scenarios IsNot Nothing Then
                If panel.Children.Count > 0 Then panel.Children.Add(BarSeparator(vertical))
                panel.Children.Add(MakeBarButton(scenarios, vertical))
            End If
        End If
    End Sub

    ' The key a button answers to, as the menus write it; "" = none.
    Friend Function BarKeyText(item As BarItem) As String
        Dim chord = item.Chord
        If chord IsNot Nothing Then Return chord.ToString()
        If item.Type = BarItemType.Button AndAlso item.Run IsNot Nothing AndAlso item.Run.Kind = ButtonKind.Action Then
            Return Bindings.KeyText(item.Run.Target)
        End If
        Return ""
    End Function

    Private Shared Function SplitIconSpec(icon As String, ByRef iconIndex As Integer) As String
        iconIndex = -1
        Dim trimmed = If(icon, "").Trim()
        If trimmed.Length = 0 Then Return ""
        Dim comma = trimmed.LastIndexOf(","c)
        If comma > 0 Then
            Dim rawIdx = trimmed.Substring(comma + 1).Trim()
            Dim idx As Integer
            If Integer.TryParse(rawIdx, Globalization.NumberStyles.Integer, Globalization.CultureInfo.InvariantCulture, idx) Then
                iconIndex = idx
                Return trimmed.Substring(0, comma).Trim().Trim(""""c)
            End If
        End If
        Return trimmed.Trim(""""c)
    End Function

    Private Function FallbackProgramForIcon(item As BarItem) As String
        If item Is Nothing OrElse item.Type <> BarItemType.Button OrElse item.Run Is Nothing Then Return Nothing
        If item.Run.Kind = ButtonKind.Program Then Return item.Run.Target
        If item.Run.Kind = ButtonKind.UserCommand Then Return BarSet?.FindCommand(item.Run.Target)?.Program
        Return Nothing
    End Function

    Private Shared Function IsActionOrSubBar(item As BarItem) As Boolean
        If item Is Nothing Then Return False
        If item.Type = BarItemType.SubBar Then Return True
        If item.Run Is Nothing Then Return False
        Return item.Run.Kind = ButtonKind.Action OrElse item.Run.Kind = ButtonKind.FileDo OrElse
               item.Run.Kind = ButtonKind.Folder OrElse item.Run.Kind = ButtonKind.ProgramFunction
    End Function

    Private Shared Function TooltipLines(name As String, key As String) As List(Of String)
        Dim parts = If(name, "").Split("|"c).Select(Function(s) s.Trim()).Where(Function(s) s.Length > 0).ToList()
        If parts.Count = 0 Then parts.Add("")
        If key.Length > 0 Then parts(0) = parts(0) & " (" & key & ")"
        Return parts
    End Function

    Private Shared Sub ApplyBarMenuText(mi As MenuItem, rawName As String)
        If mi Is Nothing Then Return
        Dim text = If(rawName, "")
        If text.Contains("|"c) Then
            Dim parts = text.Split("|"c).Select(Function(s) s.Trim()).Where(Function(s) s.Length > 0).ToList()
            If parts.Count > 0 Then
                mi.Header = parts(0).Replace("_", "__")
                mi.ToolTip = String.Join(Environment.NewLine, parts)
                Return
            End If
        End If
        mi.Header = text.Replace("_", "__")
    End Sub

    Friend Function MakeBarButton(item As BarItem, vertical As Boolean, Optional onBar As Boolean = True) As Button
        Dim name = item.DisplayName(LanguageCode)
        Dim key = BarKeyText(item)
        Dim size = If(_largeBars, 32.0, 16.0)
        Dim b As New Button() With {
            .Tag = item, .Padding = If(_largeBars, New Thickness(6, 4, 6, 4), New Thickness(3, 1, 3, 1)),
            .Background = If(_look IsNot Nothing, _look.Brush("keybar.surface"), Role("Control")),
            .Foreground = If(_look IsNot Nothing, _look.Brush("keybar.text"), Role("TextPrimary")),
            .BorderBrush = If(_look IsNot Nothing, _look.Brush("frame"), Role("Border")),
            .Margin = New Thickness(1)}
        ' FILEDO-0576: toolbar buttons are always icons with full name in tooltip. Icon file wins
        ' (with ,index extraction for DLL/ICL/EXE); then a fallback program shell icon; then a catalog
        ' glyph (owner id, built-in table, or MenuGlyphs fallback).
        Dim icon = BarIcon(item.Icon, size, FallbackProgramForIcon(item), preferGlyphOverBareDll:=IsActionOrSubBar(item))
        Dim glyph As Geometry = Nothing
        If icon Is Nothing Then
            glyph = BarGlyphs.Find(_store, BarGlyphs.OwnGlyphId(item))
            If glyph Is Nothing Then glyph = BarGlyphs.Find(_store, BarGlyphs.BuiltInGlyphId(item))
            If glyph Is Nothing Then glyph = BarGlyphs.Find(_store, MenuGlyphs.ForBarItem(item))
        End If
        If icon IsNot Nothing Then
            Dim img As New Image() With {.Source = icon, .Width = size, .Height = size}
            If item.Type = BarItemType.SubBar Then
                Dim stack As New StackPanel() With {.Orientation = Orientation.Horizontal}
                stack.Children.Add(img)
                Dim arrow = BarGlyphs.Find(_store, BarGlyphs.DropDownGlyph)
                If arrow IsNot Nothing Then
                    Dim small = DrawGlyph(b, arrow, Math.Round(size * 0.6))
                    small.Margin = New Thickness(1, 0, 0, 0)
                    stack.Children.Add(small)
                End If
                b.Content = stack
            Else
                b.Content = img
            End If
        ElseIf glyph IsNot Nothing Then
            b.Padding = If(_largeBars, New Thickness(6, 4, 6, 4), New Thickness(6))
            b.Content = GlyphContent(b, glyph, size, item.Type = BarItemType.SubBar)
        Else
            Dim text = If(item.Type = BarItemType.SubBar, name & " ▾", name)
            b.Content = New TextBlock() With {.Text = text, .FontSize = If(_largeBars, FontSize * 1.25, FontSize),
                                              .TextTrimming = TextTrimming.CharacterEllipsis,
                                              .MaxWidth = 36.0}
        End If
        Dim missing = If(item.Type = BarItemType.Button, MissingPart(item.Run), Nothing)
        Dim tipLines = TooltipLines(name, key)
        Dim tip As New StackPanel()
        For Each line In tipLines
            tip.Children.Add(New TextBlock() With {.Text = line})
        Next
        If missing IsNot Nothing Then tip.Children.Add(New TextBlock() With {.Text = CommanderText.T("bars.tipMissing", LanguageCode),
                                                                             .Foreground = Role("TextDisabled")})
        b.ToolTip = tip
        Dim accessibleName = TooltipLines(name, "")(0)
        AutomationProperties.SetName(b, accessibleName)
        If key.Length > 0 Then AutomationProperties.SetAcceleratorKey(b, key)
        If missing IsNot Nothing Then AutomationProperties.SetHelpText(b, CommanderText.T("bars.tipMissing", LanguageCode))
        AddHandler b.Click, Sub() BarButtonClicked(b, item, vertical)
        ' FILEDO-0974: a corner button has its own menu and dragging.
        If onBar Then WireBarButton(b, item)
        Return b
    End Function

    ' A catalog glyph in the button's ink, at the bar's size; a sub-bar button adds the drop-down glyph.
    Private Function GlyphContent(owner As Button, geometry As Geometry, size As Double, dropDown As Boolean) As UIElement
        Dim picture = DrawGlyph(owner, geometry, size)
        If Not dropDown Then Return picture
        Dim stack As New StackPanel() With {.Orientation = Orientation.Horizontal}
        stack.Children.Add(picture)
        Dim arrow = BarGlyphs.Find(_store, BarGlyphs.DropDownGlyph)
        If arrow IsNot Nothing Then
            Dim small = DrawGlyph(owner, arrow, Math.Round(size * 0.6))
            small.Margin = New Thickness(1, 0, 0, 0)
            stack.Children.Add(small)
        End If
        Return stack
    End Function

    Private Shared Function DrawGlyph(owner As Control,geometry As Geometry, size As Double) As System.Windows.Shapes.Path
        Dim picture As New System.Windows.Shapes.Path() With {
            .Data = geometry, .Stretch = Stretch.Uniform, .Width = size, .Height = size,
            .VerticalAlignment = VerticalAlignment.Center, .IsHitTestVisible = False}
        picture.SetBinding(System.Windows.Shapes.Shape.FillProperty,
                           New System.Windows.Data.Binding("Foreground") With {.Source = owner})
        Return picture
    End Function

    Private Shared Function LoadIconSpec(spec As String, size As Double, allowBareDll As Boolean) As ImageSource
        If String.IsNullOrWhiteSpace(spec) Then Return Nothing
        Try
            Dim iconIndex = -1
            Dim rawPath = SplitIconSpec(spec, iconIndex)
            If rawPath.Length = 0 Then Return Nothing
            Dim file = Environment.ExpandEnvironmentVariables(rawPath)
            If Not Path.IsPathRooted(file) AndAlso file.IndexOfAny({"\"c, "/"c}) < 0 Then
                Dim sysCandidate = Path.Combine(Environment.SystemDirectory, file)
                If IO.File.Exists(sysCandidate) Then file = sysCandidate
            End If
            If Not Path.IsPathRooted(file) OrElse Not IO.File.Exists(file) Then Return Nothing
            Dim ext = Path.GetExtension(file).ToLowerInvariant()
            If {".png", ".jpg", ".jpeg", ".bmp", ".gif", ".tif", ".tiff"}.Contains(ext) Then
                Dim image As New BitmapImage()
                image.BeginInit()
                image.UriSource = New Uri(file)
                image.DecodePixelWidth = CInt(size * 2)
                image.CacheOption = BitmapCacheOption.OnLoad
                image.EndInit()
                image.Freeze()
                Return image
            End If
            Dim isLib = (ext = ".dll" OrElse ext = ".icl")
            If iconIndex >= 0 Then Return ShellIcons.LoadFromIndex(file, iconIndex, size >= 24.0)
            If isLib Then
                If Not allowBareDll Then Return Nothing
                Return ShellIcons.LoadFromIndex(file, 0, size >= 24.0)
            End If
            If size >= 24.0 Then
                Dim big = ShellIcons.LoadFromIndex(file, 0, True)
                If big IsNot Nothing Then Return big
            End If
            Return ShellIcons.Load(file, 0, False)
        Catch
            Return Nothing
        End Try
    End Function

    ' An icon file that loads, at the bar's size; Nothing = fall back to a catalog glyph.
    Private Shared Function BarIcon(icon As String, size As Double,
                                    Optional fallbackProgram As String = Nothing,
                                    Optional preferGlyphOverBareDll As Boolean = False) As ImageSource
        Dim loaded = LoadIconSpec(icon, size, allowBareDll:=Not preferGlyphOverBareDll)
        If loaded IsNot Nothing Then Return loaded
        If Not String.IsNullOrWhiteSpace(fallbackProgram) Then
            Dim resolved = ProgramPath(Environment.ExpandEnvironmentVariables(fallbackProgram.Trim().Trim(""""c)))
            If resolved IsNot Nothing Then Return LoadIconSpec(resolved, size, allowBareDll:=False)
        End If
        Return Nothing
    End Function

    Private Sub BarButtonClicked(b As Button, item As BarItem, vertical As Boolean)
        If item.Type = BarItemType.SubBar Then
            Dim menu = BuildSubBarMenu(item)
            menu.PlacementTarget = b
            menu.Placement = If(vertical, PlacementMode.Right, PlacementMode.Bottom)
            menu.IsOpen = True
            Dispatcher.BeginInvoke(Sub() TryCast(menu.Items.OfType(Of MenuItem)().FirstOrDefault(), MenuItem)?.Focus(),
                                   System.Windows.Threading.DispatcherPriority.Input)
            Return
        End If
        ' A mouse click leaves the keys with the panel; a button pressed from the keyboard keeps them.
        If TypeOf InputManager.Current.MostRecentInputDevice Is MouseDevice Then ActiveHost.View.List.Focus()
        Dim run = item.Run
        Dim mods = Keyboard.Modifiers
        If (mods And ModifierKeys.Shift) <> 0 AndAlso item.ShiftClick IsNot Nothing Then run = item.ShiftClick
        If (mods And ModifierKeys.Control) <> 0 AndAlso item.CtrlClick IsNot Nothing Then run = item.CtrlClick
        RunBarButton(run, item.DisplayName(LanguageCode))
    End Sub

    Friend Function BuildSubBarMenu(subBar As BarItem) As ContextMenu
        Dim menu As New ContextMenu()
        Dim title = subBar.DisplayName(LanguageCode)
        AutomationProperties.SetName(menu, title)
        AddSubBarItems(menu.Items, subBar.Items, title)
        Return menu
    End Function

    Private Sub SetBarMenuIcon(mi As MenuItem, item As BarItem)
        If mi Is Nothing OrElse item Is Nothing Then Return
        Dim img = BarIcon(item.Icon, MenuIconSize, FallbackProgramForIcon(item), preferGlyphOverBareDll:=IsActionOrSubBar(item))
        If img IsNot Nothing Then
            mi.Icon = New Image() With {.Source = img, .Width = MenuIconSize, .Height = MenuIconSize}
            Return
        End If
        Dim ownId = BarGlyphs.OwnGlyphId(item)
        If ownId.Length > 0 AndAlso BarGlyphs.Find(_store, ownId) IsNot Nothing Then
            SetMenuIcon(mi, ownId)
            Return
        End If
        SetMenuIcon(mi, MenuGlyphs.ForBarItem(item))
    End Sub

    Private Sub AddSubBarItems(items As ItemCollection, source As IEnumerable(Of BarItem), Optional groupTitle As String = Nothing)
        Dim built As New List(Of Control)()
        For Each entry In CommandBar.Visible(source, AddressOf BarActionAvailable)
            Dim e = entry
            Select Case e.Type
                Case BarItemType.Separator
                    built.Add(New Separator())
                Case BarItemType.SubBar
                    Dim subTitle = e.DisplayName(LanguageCode)
                    Dim sub_ As New MenuItem() With {.Tag = e}
                    ApplyBarMenuText(sub_, subTitle)
                    SetBarMenuIcon(sub_, e)
                    AddSubBarItems(sub_.Items, e.Items, subTitle)
                    built.Add(sub_)
                Case Else
                    Dim mi As New MenuItem() With {.Tag = e, .InputGestureText = BarKeyText(e)}
                    ApplyBarMenuText(mi, e.DisplayName(LanguageCode))
                    SetBarMenuIcon(mi, e)
                    AddHandler mi.Click, Sub() RunBarButton(e.Run, e.DisplayName(LanguageCode))
                    built.Add(mi)
            End Select
        Next
        For Each c In built
            items.Add(c)
        Next
    End Sub

    ' Test seam: intercepts launching FileDO Disk Manager from a toolbar button.
    Friend Property DiskManagerLaunchOverride As Action

    Private Shared ReadOnly CopyWayVerbs As String() = {
        "copy", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy"}

    Private Shared ReadOnly FileDoActionMap As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase) From {
        {"archive", "arc.pack"},
        {"backup", "tool.backup"},
        {"check-duplicates", "tool.duplicates"},
        {"secure", "tool.secure"},
        {"test", "drive.test"},
        {"wipe", "tool.wipe"},
        {"hash", "tool.hash"},
        {"compare", "compare.lists"}}

    Private Shared Function IsDiskManagerTarget(target As String) As Boolean
        Dim t = If(target, "").Trim()
        Return String.Equals(t, "app.disk-manager_show", StringComparison.OrdinalIgnoreCase) OrElse
               String.Equals(t, "disk-manager", StringComparison.OrdinalIgnoreCase) OrElse
               String.Equals(t, "disk-manager show", StringComparison.OrdinalIgnoreCase)
    End Function

    ' What a run needs that this PC lacks, named for the user; Nothing = all there.
    Friend Function MissingPart(run As ButtonRun) As String
        If run Is Nothing Then Return Nothing
        Dim target = Environment.ExpandEnvironmentVariables(If(run.Target, "").Trim().Trim(""""c))
        Select Case run.Kind
            Case ButtonKind.FileDo
                If IsDiskManagerTarget(target) Then
                    If DiskManagerLaunchOverride IsNot Nothing Then Return Nothing
                    Return If(FindFileDo() Is Nothing, "filedo_win.exe", Nothing)
                End If
                Return If(CommandLineRun.FindFileDoCli() Is Nothing, "filedo.exe", Nothing)
            Case ButtonKind.Chain
                If CommandLineRun.FindFileDoCli() Is Nothing Then Return "filedo.exe"
                Dim chain = ChainFiles.Resolve(_store.Folder, run.Target)
                Return If(IO.File.Exists(chain), Nothing, chain)
            Case ButtonKind.Folder
                Return If(Directory.Exists(target), Nothing, target)
            Case ButtonKind.Program
                Return If(ProgramPath(target) Is Nothing, target, Nothing)
            Case ButtonKind.UserCommand
                Dim command = BarSet?.FindCommand(run.Target)
                If command Is Nothing Then Return run.Target
                Dim program = Environment.ExpandEnvironmentVariables(command.Program.Trim().Trim(""""c))
                Return If(ProgramPath(program) Is Nothing, program, Nothing)
            Case ButtonKind.ProgramFunction
                Dim act = Actions.Find(ProgramFunctionAction(run.Target))
                If act IsNot Nothing AndAlso (act.CanRun OrElse ProgramInstalledForAction(act) IsNot Nothing) Then Return Nothing
                Return run.Target.Split(":"c)(0)
        End Select
        Return Nothing
    End Function

    ' "<program key>:<verb>" names the hand-off action "prog.<key>.<verb>".
    Friend Shared Function ProgramFunctionAction(target As String) As String
        Dim parts = If(target, "").Split(":"c)
        If parts.Length <> 2 Then Return ""
        Dim prog = parts(0).Trim()
        Dim verb = parts(1).Trim()
        If prog.Length = 0 OrElse verb.Length = 0 Then Return ""
        If verb.StartsWith("picture ", StringComparison.OrdinalIgnoreCase) Then verb = verb.Substring("picture ".Length).Trim()
        If String.Equals(verb, "find-text", StringComparison.OrdinalIgnoreCase) Then verb = "findText"
        If String.Equals(verb, "slideshow start", StringComparison.OrdinalIgnoreCase) Then verb = "slideshow"
        If String.Equals(verb, "record start", StringComparison.OrdinalIgnoreCase) Then verb = "record"
        If String.Equals(verb, "output status", StringComparison.OrdinalIgnoreCase) Then verb = "status"
        If String.Equals(verb, "text convert", StringComparison.OrdinalIgnoreCase) Then verb = "fixLayout"
        If String.Equals(verb, "text flip-case", StringComparison.OrdinalIgnoreCase) Then verb = "flipCase"
        If String.Equals(verb, "screenshot full", StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(verb, "screenshot window", StringComparison.OrdinalIgnoreCase) Then verb = "screenshot"
        If String.Equals(verb, "clipboard send", StringComparison.OrdinalIgnoreCase) Then verb = "sendFile"
        If String.Equals(verb, "keepawake set", StringComparison.OrdinalIgnoreCase) Then verb = "keepAwake"
        If String.Equals(verb, "file send", StringComparison.OrdinalIgnoreCase) Then verb = "send"
        If String.Equals(verb, "share add", StringComparison.OrdinalIgnoreCase) Then verb = "shareFolder"
        If String.Equals(verb, "schedule add", StringComparison.OrdinalIgnoreCase) Then verb = "nightlyBackup"
        If String.Equals(verb, "broadcast open", StringComparison.OrdinalIgnoreCase) Then verb = "broadcast"
        Return "prog." & prog & "." & verb
    End Function

    ' A program by its full path, or found on the PATH (with the PATHEXT endings); Nothing = not found.
    Friend Shared Function ProgramPath(program As String) As String
        If String.IsNullOrWhiteSpace(program) Then Return Nothing
        Try
            If Path.IsPathRooted(program) Then Return If(IO.File.Exists(program), program, Nothing)
            Dim endings = {""}.Concat(If(Environment.GetEnvironmentVariable("PATHEXT"), ".EXE;.CMD;.BAT").Split(";"c)).ToList()
            Dim folders = {AppContext.BaseDirectory}.Concat(If(Environment.GetEnvironmentVariable("PATH"), "").Split(";"c))
            For Each folder In folders.Where(Function(f) f.Trim().Length > 0)
                For Each ending In endings
                    Dim candidate = Path.Combine(folder.Trim().Trim(""""c), program & ending)
                    If IO.File.Exists(candidate) Then Return candidate
                Next
            Next
        Catch
        End Try
        Return Nothing
    End Function

    ' Runs one button run; a missing part or a failed start is one plain line on the panel's note line.
    Friend Sub RunBarButton(run As ButtonRun, name As String)
        If run Is Nothing Then Return
        Dim host = ActiveHost
        Dim missing = MissingPart(run)
        If missing IsNot Nothing Then
            ShowNote(host, String.Format(CommanderText.T("bars.missing", LanguageCode), name, missing))
            Return
        End If
        If run.Kind = ButtonKind.Chain Then
            RunChain(run, name, CurrentContext().Paths)
            Return
        End If
        If RunAsBarJob(run) Then Return
        Dim target = Environment.ExpandEnvironmentVariables(If(run.Target, "").Trim().Trim(""""c))
        Select Case run.Kind
            Case ButtonKind.Action
                RunBarAction(Actions.Find(run.Target), name)
            Case ButtonKind.ProgramFunction
                RunBarAction(Actions.Find(ProgramFunctionAction(run.Target)), name)
            Case ButtonKind.Folder
                host.NavigateTo(target)
                host.View.List.Focus()
            Case ButtonKind.UserCommand
                RunUserCommand(BarSet.FindCommand(run.Target), CurrentContext())
            Case ButtonKind.FileDo
                If Not TryRunFileDoButton(run, name) Then
                    TypeIntoCommandLine("filedo " & run.Target & If(run.Parameters.Length > 0, " " & run.Parameters, ""),
                                        CommandLineHint(run, name))
                End If
            Case ButtonKind.Program
                StartProgram(run, name, If(run.Parameters, ""))
        End Select
    End Sub

    ' Runs an action from a toolbar button; when the current selection does not match its target, shows
    ' a plain-language hint in the panel info strip instead of failing silently (FILEDO-0777).
    Private Sub RunBarAction(action As CommanderAction, name As String)
        If action Is Nothing Then Return
        Dim c = CurrentContext()
        If RunAction(action, c) Then Return
        If action.CanRun AndAlso Not c.Fits(action) Then
            ShowNote(If(c.Host, ActiveHost), BarSelectionHint(action, name))
        End If
    End Sub

    Friend Function BarSelectionHint(action As CommanderAction, name As String) As String
        Dim culture = Globalization.CultureInfo.GetCultureInfo(LanguageCode)
        Dim title = If(String.IsNullOrWhiteSpace(name), action.Name(LanguageCode), name)
        Select Case action.Target
            Case ActionTarget.Folder
                Return String.Format(culture, CommanderText.T("bars.needFolder", LanguageCode), title)
            Case ActionTarget.Item
                Return String.Format(culture, CommanderText.T("bars.needItem", LanguageCode), title)
            Case ActionTarget.File
                If action.FileKinds IsNot Nothing AndAlso action.FileKinds.Length > 0 Then
                    Dim kinds = String.Join(", ", action.FileKinds.Take(6))
                    If action.FileKinds.Length > 6 Then kinds &= ".."
                    Return String.Format(culture, CommanderText.T("bars.needFileKind", LanguageCode), title, kinds)
                End If
                Return String.Format(culture, CommanderText.T("bars.needFile", LanguageCode), title)
            Case Else
                Return String.Format(culture, CommanderText.T("bars.needSelection", LanguageCode), title)
        End Select
    End Function

    ' Routes built-in FileDO toolbar buttons to a direct launch or guided dialog instead of silently
    ' placing raw CLI text into the command bar (FILEDO-0777). True when handled.
    Private Function TryRunFileDoButton(run As ButtonRun, name As String) As Boolean
        Dim target = If(run.Target, "").Trim()
        Dim parameters = If(run.Parameters, "").Trim()
        If IsDiskManagerTarget(target) AndAlso (parameters.Length = 0 OrElse String.Equals(parameters, "show", StringComparison.OrdinalIgnoreCase)) Then
            If DiskManagerLaunchOverride IsNot Nothing Then
                DiskManagerLaunchOverride.Invoke()
                Return True
            End If
            Dim exe = FindFileDo()
            If exe Is Nothing Then
                ShowNote(ActiveHost, TT("fileDo.missing"))
            Else
                StartFileDo(exe, True)
            End If
            Return True
        End If
        If parameters.Length = 0 AndAlso CopyWayVerbs.Contains(target, StringComparer.OrdinalIgnoreCase) Then
            Dim c = CurrentContext()
            If c.Paths.Count = 0 OrElse String.IsNullOrEmpty(c.Folder) Then
                Dim culture = Globalization.CultureInfo.GetCultureInfo(LanguageCode)
                ShowNote(If(c.Host, ActiveHost), String.Format(culture, CommanderText.T("bars.needSelection", LanguageCode), name))
                Return True
            End If
            Dim title = If(String.Equals(target, "copy", StringComparison.OrdinalIgnoreCase),
                           TT("fkey.f5"), TT("fkey.f5") & " (" & target.ToLowerInvariant() & ")")
            CopyOrMove(c, False, target, title)
            Return True
        End If
        Dim mappedActionId As String = Nothing
        Dim noCustomParams = parameters.Length = 0 OrElse
                             (String.Equals(target, "test", StringComparison.OrdinalIgnoreCase) AndAlso
                              String.Equals(parameters, "del", StringComparison.OrdinalIgnoreCase))
        If noCustomParams AndAlso FileDoActionMap.TryGetValue(target, mappedActionId) Then
            Dim mapped = Actions.Find(mappedActionId)
            If mapped IsNot Nothing AndAlso mapped.CanRun Then
                RunBarAction(mapped, name)
                Return True
            End If
        End If
        Return False
    End Function

    Friend Function CommandLineHint(run As ButtonRun, name As String) As String
        Dim culture = Globalization.CultureInfo.GetCultureInfo(LanguageCode)
        Dim target = If(run?.Target, "").Trim()
        Dim title = If(String.IsNullOrWhiteSpace(name), If(target.Length > 0, target, "FileDO"), name)
        Dim key = If(String.Equals(target, "compare", StringComparison.OrdinalIgnoreCase), "bars.cmdHint.compare", "bars.cmdHint")
        Return String.Format(culture, CommanderText.T(key, LanguageCode), title)
    End Function

    Private Sub TypeIntoCommandLine(text As String, Optional hint As String = Nothing)
        CommandLine.Text = text & " "
        CommandLine.CaretIndex = CommandLine.Text.Length
        CommandLineWanted = True
        CommandLine.Focus()
        If Not String.IsNullOrWhiteSpace(hint) Then ShowNote(ActiveHost, hint)
    End Sub

    ' ---- focus and keys -------------------------------------------------------------------------

    Friend Function FocusBar(bar As Panel) As Boolean
        If bar.Visibility <> Visibility.Visible Then Return False
        Dim first = FindButtons(bar).FirstOrDefault(Function(x) x.IsVisible OrElse Not IsLoaded)
        If first Is Nothing Then Return False
        first.Focus()
        Keyboard.Focus(first)
        Return True
    End Function


    Private Shared Function FindButtons(root As DependencyObject) As IEnumerable(Of ButtonBase)
        Dim found As New List(Of ButtonBase)()
        For i = 0 To VisualTreeHelper.GetChildrenCount(root) - 1
            Dim child = VisualTreeHelper.GetChild(root, i)
            Dim button = TryCast(child, ButtonBase)
            If button IsNot Nothing Then found.Add(button) Else found.AddRange(FindButtons(child))
        Next
        If found.Count = 0 AndAlso TypeOf root Is Panel Then
            ' Not drawn yet (the self-test): the panel's own children.
            For Each child In DirectCast(root, Panel).Children
                Dim button = TryCast(child, ButtonBase)
                If button IsNot Nothing Then found.Add(button)
                Dim inner = TryCast(child, Panel)
                If inner IsNot Nothing Then found.AddRange(FindButtons(inner))
            Next
        End If
        Return found
    End Function

    ' Whether the keyboard focus is on a bar button.
    Friend ReadOnly Property BarFocused As Boolean
        Get
            Dim focused = TryCast(Keyboard.FocusedElement, DependencyObject)
            If focused Is Nothing Then Return False
            Return IsInside(focused, TopBarRow) OrElse IsInside(focused, CenterBar)
        End Get
    End Property

    Private Shared Function IsInside(element As DependencyObject, root As DependencyObject) As Boolean
        Dim e = element
        While e IsNot Nothing
            If e Is root Then Return True
            e = If(TryCast(e, Visual) IsNot Nothing, VisualTreeHelper.GetParent(e), LogicalTreeHelper.GetParent(e))
        End While
        Return False
    End Function

    ' A key while a bar button has the focus: Esc returns to the panel; moving, Tab, Enter and Space
    ' stay with the bar; every other key works as in the panel.
    Friend Function BarKey(key As Key, modifiers As ModifierKeys) As Boolean
        If key = Key.Escape AndAlso modifiers = ModifierKeys.None Then
            ReturnToPanel()
            Return True
        End If
        ' FILEDO-0431: Ctrl+arrows move the focused button along its bar, Delete removes it, the menu key edits it.
        Dim focusedItem = TryCast(TryCast(Keyboard.FocusedElement, FrameworkElement)?.Tag, BarItem)
        If focusedItem IsNot Nothing Then
            If modifiers = ModifierKeys.Control AndAlso (key = Key.Left OrElse key = Key.Up) Then
                MoveBarItem(focusedItem, -1)
                Return True
            End If
            If modifiers = ModifierKeys.Control AndAlso (key = Key.Right OrElse key = Key.Down) Then
                MoveBarItem(focusedItem, 1)
                Return True
            End If
            If modifiers = ModifierKeys.None AndAlso key = Key.Delete Then
                RemoveBarItem(focusedItem)
                ReturnToPanel()
                Return True
            End If
            If (modifiers = ModifierKeys.Shift AndAlso key = Key.F10) OrElse (modifiers = ModifierKeys.None AndAlso key = Key.Apps) Then
                ShowBarButtonMenu(TryCast(Keyboard.FocusedElement, Button), focusedItem)
                Return True
            End If
        End If
        If modifiers = ModifierKeys.None OrElse modifiers = ModifierKeys.Shift Then
            Select Case key
                Case Key.Left, Key.Right, Key.Up, Key.Down, Key.Tab, Key.Enter, Key.Space, Key.Home, Key.End
                    Return False
            End Select
        End If
        Return HandleWindowKey(key, modifiers)
    End Function

    ' ---- actions of the centre bar ---------------------------------------------------------------

    Private Sub ToggleSelectedOnly(host As PanelHost)
        If WorkingListStore.IsWorkingListPath(host.View.Folder) Then
            host.CloseTab(host.State.ActiveTab)
            Return
        End If
        OpenSelectionAsWorkingList(host)
    End Sub

    ' "2026-12-17 <name under the cursor without its extension>".
    Friend Shared Function DatedName(cursor As PanelItem, Optional today As Date? = Nothing) As String
        Dim day = If(today, Date.Today).ToString("yyyy-MM-dd", Globalization.CultureInfo.InvariantCulture)
        If cursor Is Nothing OrElse cursor.IsParent Then Return day
        Dim stem = If(cursor.IsFolder, cursor.Name, Path.GetFileNameWithoutExtension(cursor.Name))
        Return day & " " & stem
    End Function

    ' The centre bar shares the divider's cell: beside it side by side, under it stacked.
    Private Sub PlaceCenterBar()
        CenterBar.Visibility = If(_centerShown AndAlso CenterBar.Children.Count > 0 AndAlso _leftShown AndAlso _rightShown,
                                  Visibility.Visible, Visibility.Collapsed)
        If CenterBar.Parent Is Nothing Then PanelsGrid.Children.Add(CenterBar)
        If _stacked Then
            CenterBar.Orientation = Orientation.Horizontal
            Grid.SetColumn(CenterBar, 0)
            Grid.SetRow(CenterBar, 1)
            CenterBar.HorizontalAlignment = HorizontalAlignment.Center
            CenterBar.VerticalAlignment = VerticalAlignment.Top
            CenterBar.Margin = New Thickness(0, Divider.Height, 0, 0)
            Divider.VerticalAlignment = VerticalAlignment.Top
            Divider.HorizontalAlignment = HorizontalAlignment.Stretch
        Else
            CenterBar.Orientation = Orientation.Vertical
            Grid.SetColumn(CenterBar, 1)
            Grid.SetRow(CenterBar, 0)
            CenterBar.HorizontalAlignment = HorizontalAlignment.Left
            CenterBar.VerticalAlignment = VerticalAlignment.Center
            CenterBar.Margin = New Thickness(Divider.Width, 0, 0, 0)
            Divider.HorizontalAlignment = HorizontalAlignment.Left
            Divider.VerticalAlignment = VerticalAlignment.Stretch
        End If
    End Sub
End Class
