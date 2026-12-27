Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Threading.Tasks
Imports System.Windows.Automation
Imports Sza.UiKit.Model

' The Bars page of the Keys and bars group (FILEDO-0438): centre bar on/off switch (live), small or
' large bar icons (live), the top bar, five category bars and centre bar with their buttons in order,
' separators and sub-bars (opening the bar's own button editor), and "Read Total Commander bars".
Public NotInheritable Class SettingsPageBars

    Public Const BarsListRowId As String = "bars-list"
    Friend Const BarsUndoFile As String = "tc-bars-undo-bars.json"

    ' The last Total Commander bar read of this run (Nothing = not read yet).
    Private Shared _tcBars As TcBarSet
    Private Shared _tcPreview As List(Of String)

    Friend Shared Sub ResetTcReadForTest()
        _tcBars = Nothing
        _tcPreview = Nothing
    End Sub

    Friend Shared Function ReadTcBars(context As SettingsContext) As List(Of String)
        Dim w = context.Window.Invoke()
        Dim main = SettingsPageAdvanced.TcMainFile(w.Store)
        If main Is Nothing Then
            _tcBars = Nothing
            _tcPreview = New List(Of String) From {CommanderText.T("adv.tc.notFound")}
            Return _tcPreview
        End If
        Dim problem As String = Nothing
        Dim read = TcBarReader.Read(main, problem, w.InstalledExeMap())
        If read Is Nothing Then
            _tcBars = Nothing
            _tcPreview = New List(Of String) From {problem}
            Return _tcPreview
        End If
        _tcBars = read
        _tcPreview = read.PreviewLines()
        Return _tcPreview
    End Function

    Friend Shared Function TakeInTcBars(context As SettingsContext) As String
        Dim w = context.Window.Invoke()
        If _tcBars Is Nothing Then
            ReadTcBars(context)
            If _tcBars Is Nothing Then
                Dim err = If(_tcPreview?.FirstOrDefault(), CommanderText.T("adv.tc.notFound"))
                w.Log.Add(New ActivityEvent() With {.Name = "failed", .Operation = "tc-bars-import", .ErrorText = err})
                Return err
            End If
        End If
        Dim problem = TcBarTakeIn.Apply(w.BarSet, _tcBars, takeBars:=Nothing, takeCommands:=False, undoFileName:=BarsUndoFile)
        If problem Is Nothing Then
            w.LoadBars()
            w.Log.Add(New ActivityEvent() With {.Name = "action", .Operation = "tc-bars-import", .Folder = _tcBars.MainFile, .Items = _tcBars.Buttons, .Result = "ok"})
        Else
            w.Log.Add(New ActivityEvent() With {.Name = "failed", .Operation = "tc-bars-import", .Folder = _tcBars.MainFile, .Items = _tcBars.Buttons, .ErrorText = problem})
        End If
        Return problem
    End Function

    Friend Shared Function UndoTcBars(context As SettingsContext) As Boolean
        Dim w = context.Window.Invoke()
        If w.BarSet Is Nothing OrElse Not TcBarTakeIn.Undo(w.BarSet, BarsUndoFile) Then Return False
        w.LoadBars()
        Return True
    End Function

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        Dim display As New SettingGroup("bars-display", CommanderText.T("grp.bars.display")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("center-bar", CommanderText.T("row.bars.center")) With {
                    .Description = CommanderText.T("row.bars.center.hint"),
                    .Keywords = SettingsTexts.Words("kw.bars"),
                    .HelpAnchor = "center-bar",
                    .Key = CommanderWindow.CenterBarSetting,
                    .Read = Function() context.Window.Invoke().CenterBarShown,
                    .Write = Sub(v) context.Window.Invoke().SetCenterBar(v),
                    .DefaultValue = Function() True
                },
                New ChoiceSetting("bar-icons", CommanderText.T("row.bars.icons")) With {
                    .Description = CommanderText.T("row.bars.icons.hint"),
                    .Keywords = SettingsTexts.Words("kw.bars"),
                    .HelpAnchor = "bar-icons",
                    .Key = CommanderWindow.LargeBarSetting,
                    .Choices = Function() SettingsPageFontList.Items("bars.icons.", "small", "large"),
                    .Read = Function() If(context.Window.Invoke().LargeBarIcons, "large", "small"),
                    .Write = Sub(v) context.Window.Invoke().SetLargeBarIcons(v = "large"),
                    .DefaultValue = Function() "small"
                }
            }
        }

        Dim items As New SettingGroup("bars-items", CommanderText.T("grp.bars.items")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New CustomValueSetting(Of String)("bars-list", CommanderText.T("row.bars.list")) With {
                    .Description = CommanderText.T("row.bars.list.hint"),
                    .Keywords = SettingsTexts.Words("kw.bars"),
                    .HelpAnchor = "bars-list",
                    .Arrangement = CustomRowArrangement.Wide,
                    .Read = Function() BarsFingerprint(context.Window.Invoke()),
                    .Write = Sub(v)
                             End Sub,
                    .DefaultValue = Function() BarsFingerprint(context.Window.Invoke()),
                    .Create = Function(slot) New BarSettingsPane(context) With {.Height = 320}
                }
            }
        }

        Dim tc As New SettingGroup("bars-tc", CommanderText.T("grp.bars.tc")) With {
            .InitiallyOpen = False,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ActionSetting("bars-tc-read", CommanderText.T("row.bars.tcRead")) With {
                    .Description = CommanderText.T("row.bars.tcRead.hint"),
                    .Keywords = SettingsTexts.Words("kw.bars", "kw.tc"),
                    .HelpAnchor = "bars-tc-read",
                    .Commands = {
                        New KitCommand("bars-tc-read", CommanderText.T("row.bars.tcRead"),
                                       Function(ctx)
                                           ReadTcBars(context)
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function),
                        New KitCommand("bars-tc-take", CommanderText.T("row.bars.tcTake"),
                                       Function(ctx)
                                           Dim problem = TakeInTcBars(context)
                                           If problem IsNot Nothing Then ctx.Session?.Notify(problem, Tone.Warning)
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function) With {.CanRun = Function(ctx) _tcBars IsNot Nothing},
                        New KitCommand("bars-tc-undo", CommanderText.T("row.bars.tcUndo"),
                                       Function(ctx)
                                           UndoTcBars(context)
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function) With {.CanRun = Function(ctx)
                                                                         Dim barSet = context.Window.Invoke().BarSet
                                                                         Return barSet IsNot Nothing AndAlso TcBarTakeIn.CanUndo(barSet, BarsUndoFile)
                                                                     End Function}
                    }
                },
                New InfoSetting("bars-tc-preview", CommanderText.T("row.bars.tcPreview")) With {
                    .Keywords = SettingsTexts.Words("kw.bars", "kw.tc"),
                    .HelpAnchor = "bars-tc-preview",
                    .Value = Function() If(_tcPreview Is Nothing, CommanderText.T("bars.tc.none"), String.Join(Environment.NewLine, _tcPreview))
                }
            }
        }

        Return New SettingsPage With {.Groups = {display, items, tc}}
    End Function

    Private Shared Function BarsFingerprint(w As CommanderWindow) As String
        If w?.BarSet Is Nothing Then Return ""
        Return String.Join("|", w.BarSet.Bars.OrderBy(Function(b) b.Place).ThenBy(Function(b) b.Slot).
                                Select(Function(b) b.FileName & ":" & b.Items.Count.ToString(CultureInfo.InvariantCulture)))
    End Function

    ' Readable label of one bar in the chooser: top bar, category bar with Alt+1..Alt+5, or centre bar.
    Public Shared Function BarLabel(bar As CommandBar, lang As String) As String
        Select Case bar.Place
            Case BarPlace.Top
                Dim name = bar.DisplayName(lang)
                Dim topWord = CommanderText.T("bars.place.top", lang)
                Return If(String.Equals(name, topWord, StringComparison.OrdinalIgnoreCase), topWord, topWord & " - " & name)
            Case BarPlace.Category
                Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("bars.place.category", lang),
                                     bar.Slot.ToString(CultureInfo.InvariantCulture), bar.DisplayName(lang))
            Case Else
                Return CommanderText.T("bars.place.center", lang)
        End Select
    End Function

End Class

' Interactive bar organizer on Settings > Bars: chooses the top bar, one of the five category bars or
' the centre bar, lists its buttons, separators and sub-bars in order, reorders or removes items, adds
' separators and sub-bars, and opens the bar's own ButtonEditor. Every edit writes at once.
Public NotInheritable Class BarSettingsPane
    Inherits DockPanel

    Public NotInheritable Class RowEntry
        Public ReadOnly Property Item As BarItem
        Public ReadOnly Property ParentList As List(Of BarItem)
        Public ReadOnly Property Depth As Integer
        Public ReadOnly Property Text As String

        Public Sub New(item As BarItem, parentList As List(Of BarItem), depth As Integer, text As String)
            Me.Item = item
            Me.ParentList = parentList
            Me.Depth = depth
            Me.Text = text
        End Sub

        Public Overrides Function ToString() As String
            Return Text
        End Function
    End Class

    Public ReadOnly Property BarPicker As New ComboBox()
    Public ReadOnly Property ItemsList As New ListBox()

    Private ReadOnly _context As SettingsContext
    Private ReadOnly _bars As New List(Of CommandBar)()
    Private ReadOnly _entries As New List(Of RowEntry)()
    Private ReadOnly _editButton As Button
    Private ReadOnly _upButton As Button
    Private ReadOnly _downButton As Button
    Private ReadOnly _removeButton As Button
    Private ReadOnly _resetCenterButton As Button
    Private _ownUpdate As Boolean
    Private _followed As CommanderWindow
    Private ReadOnly _onBarsChanged As EventHandler

    Public Sub New(context As SettingsContext)
        _context = context
        Dim w = context.Window.Invoke()
        Dim role As Func(Of String, Brush) = AddressOf w.Role
        Dim lang = w.LanguageCode

        BarPicker.Margin = New Thickness(0, 0, 0, 6)
        BarPicker.Foreground = role("TextPrimary")
        BarPicker.Background = role("SurfaceSunken")
        BarPicker.BorderBrush = role("Border")
        AutomationProperties.SetName(BarPicker, CommanderText.T("bars.choose", lang))
        DockPanel.SetDock(BarPicker, Dock.Top)
        Children.Add(BarPicker)

        Dim buttons As New WrapPanel() With {.Margin = New Thickness(0, 6, 0, 0)}
        _editButton = MakeButton("bars.cmd.edit", lang, role, Sub() EditSelected())
        _upButton = MakeButton("bars.cmd.up", lang, role, Sub() MoveSelected(-1))
        _downButton = MakeButton("bars.cmd.down", lang, role, Sub() MoveSelected(1))
        Dim addSep = MakeButton("bars.cmd.addSep", lang, role, Sub() AddSeparator())
        Dim addSub = MakeButton("bars.cmd.addSub", lang, role, Sub() AddSubBar())
        _removeButton = MakeButton("bars.cmd.remove", lang, role, Sub() RemoveSelected())
        _resetCenterButton = MakeButton("bars.cmd.resetCenter", lang, role, Sub() ResetCenterBarWithPrompt())
        For Each b In {_editButton, _upButton, _downButton, addSep, addSub, _removeButton, _resetCenterButton}
            buttons.Children.Add(b)
        Next
        DockPanel.SetDock(buttons, Dock.Bottom)
        Children.Add(buttons)

        ItemsList.Background = role("SurfaceSunken")
        ItemsList.Foreground = role("TextPrimary")
        ItemsList.BorderBrush = role("Border")
        AutomationProperties.SetName(ItemsList, CommanderText.T("row.bars.list", lang))
        Children.Add(ItemsList)

        AddHandler BarPicker.SelectionChanged, Sub() FillItems()
        AddHandler ItemsList.SelectionChanged, Sub() UpdateButtons()
        AddHandler ItemsList.MouseDoubleClick, Sub() EditSelected()

        _onBarsChanged = Sub(s, e)
                             If Not _ownUpdate Then Reload()
                         End Sub
        AddHandler Loaded, Sub() AttachWindow()
        AddHandler Unloaded, Sub() DetachWindow()

        Reload()
    End Sub

    Private Shared Function MakeButton(key As String, lang As String, role As Func(Of String, Brush), run As Action) As Button
        Dim b As New Button() With {
            .Content = CommanderText.T(key, lang), .Padding = New Thickness(8, 3, 8, 3),
            .Margin = New Thickness(0, 0, 6, 4), .Template = FlatButtons.Template,
            .Background = role("Control"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")
        }
        AddHandler b.Click, Sub() run()
        Return b
    End Function

    Private Sub AttachWindow()
        DetachWindow()
        _followed = _context.Window.Invoke()
        If _followed IsNot Nothing Then AddHandler _followed.BarsChanged, _onBarsChanged
    End Sub

    Private Sub DetachWindow()
        If _followed Is Nothing Then Return
        RemoveHandler _followed.BarsChanged, _onBarsChanged
        _followed = Nothing
    End Sub

    Public ReadOnly Property SelectedBar As CommandBar
        Get
            Dim i = BarPicker.SelectedIndex
            Return If(i >= 0 AndAlso i < _bars.Count, _bars(i), Nothing)
        End Get
    End Property

    Public ReadOnly Property SelectedEntry As RowEntry
        Get
            Dim i = ItemsList.SelectedIndex
            Return If(i >= 0 AndAlso i < _entries.Count, _entries(i), Nothing)
        End Get
    End Property

    Public ReadOnly Property Bars As IReadOnlyList(Of CommandBar)
        Get
            Return _bars
        End Get
    End Property

    Public ReadOnly Property Entries As IReadOnlyList(Of RowEntry)
        Get
            Return _entries
        End Get
    End Property

    Public Function SelectBar(fileName As String) As Boolean
        For i = 0 To _bars.Count - 1
            If String.Equals(_bars(i).FileName, fileName, StringComparison.OrdinalIgnoreCase) Then
                BarPicker.SelectedIndex = i
                Return True
            End If
        Next
        Return False
    End Function

    Public Sub Reload()
        Dim w = _context.Window.Invoke()
        Dim previous = SelectedBar?.FileName
        _bars.Clear()
        BarPicker.Items.Clear()
        If w?.BarSet IsNot Nothing Then
            For Each bar In w.BarSet.Bars.OrderBy(Function(b) b.Place).ThenBy(Function(b) b.Slot)
                _bars.Add(bar)
                BarPicker.Items.Add(SettingsPageBars.BarLabel(bar, w.LanguageCode))
            Next
        End If
        Dim pick = 0
        If Not String.IsNullOrEmpty(previous) Then
            Dim found = _bars.FindIndex(Function(b) String.Equals(b.FileName, previous, StringComparison.OrdinalIgnoreCase))
            If found >= 0 Then pick = found
        End If
        If _bars.Count > 0 Then BarPicker.SelectedIndex = pick Else FillItems()
    End Sub

    Private Sub FillItems(Optional selectItem As BarItem = Nothing)
        Dim w = _context.Window.Invoke()
        Dim lang = If(w?.LanguageCode, SharedPrefs.Language())
        Dim kept = If(selectItem, SelectedEntry?.Item)
        _entries.Clear()
        ItemsList.Items.Clear()
        Dim bar = SelectedBar
        If bar IsNot Nothing Then AppendItems(bar.Items, 0, w, lang)
        For Each entry In _entries
            ItemsList.Items.Add(entry.Text)
        Next
        If kept IsNot Nothing Then
            Dim idx = _entries.FindIndex(Function(e) e.Item Is kept)
            If idx >= 0 Then ItemsList.SelectedIndex = idx
        ElseIf _entries.Count > 0 Then
            ItemsList.SelectedIndex = 0
        End If
        UpdateButtons()
    End Sub

    Private Sub AppendItems(items As List(Of BarItem), depth As Integer, w As CommanderWindow, lang As String)
        Dim indent = New String(" "c, depth * 4)
        For Each item In items
            Dim text As String
            Select Case item.Type
                Case BarItemType.Separator
                    text = indent & CommanderText.T("bars.item.separator", lang)
                Case BarItemType.SubBar
                    text = indent & String.Format(CultureInfo.CurrentCulture, CommanderText.T("bars.item.subbar", lang),
                                                  item.DisplayName(lang), item.Items.Count.ToString(CultureInfo.InvariantCulture))
                Case Else
                    Dim name = item.DisplayName(lang)
                    Dim key = If(w IsNot Nothing, w.BarKeyText(item), item.Key)
                    Dim suffix = If(String.IsNullOrEmpty(key), "", " (" & key & ")")
                    text = indent & name & suffix
            End Select
            _entries.Add(New RowEntry(item, items, depth, text))
            If item.Type = BarItemType.SubBar Then AppendItems(item.Items, depth + 1, w, lang)
        Next
    End Sub

    Private Sub UpdateButtons()
        Dim sel = SelectedEntry
        Dim has = sel IsNot Nothing
        _editButton.IsEnabled = has AndAlso sel.Item.Type <> BarItemType.Separator
        _removeButton.IsEnabled = has
        If has Then
            Dim at = sel.ParentList.IndexOf(sel.Item)
            _upButton.IsEnabled = at > 0
            _downButton.IsEnabled = at >= 0 AndAlso at < sel.ParentList.Count - 1
        Else
            _upButton.IsEnabled = False
            _downButton.IsEnabled = False
        End If
    End Sub

    Private Sub SaveAndRefresh(bar As CommandBar, keep As BarItem)
        _ownUpdate = True
        Try
            _context.Window.Invoke().SaveEditedBar(bar)
        Finally
            _ownUpdate = False
        End Try
        FillItems(keep)
    End Sub

    Public Function MoveSelected(delta As Integer) As Boolean
        Dim bar = SelectedBar
        Dim sel = SelectedEntry
        If bar Is Nothing OrElse sel Is Nothing Then Return False
        Dim at = sel.ParentList.IndexOf(sel.Item)
        If Not BarEdits.MoveItem(sel.ParentList, at, delta) Then Return False
        SaveAndRefresh(bar, sel.Item)
        Return True
    End Function

    Public Function AddSeparator() As BarItem
        Dim bar = SelectedBar
        If bar Is Nothing Then Return Nothing
        Dim sep = BarItem.Separator()
        InsertAfterSelection(bar, sep)
        SaveAndRefresh(bar, sep)
        Return sep
    End Function

    Public Function AddSubBar(Optional caption As String = Nothing) As BarItem
        Dim bar = SelectedBar
        If bar Is Nothing Then Return Nothing
        Dim lang = _context.Window.Invoke().LanguageCode
        Dim sub_ As New BarItem() With {
            .Type = BarItemType.SubBar,
            .Caption = If(String.IsNullOrWhiteSpace(caption), CommanderText.T("bars.item.newSubbar", lang), caption.Trim())
        }
        InsertAfterSelection(bar, sub_)
        SaveAndRefresh(bar, sub_)
        Return sub_
    End Function

    Public Function RemoveSelected() As Boolean
        Dim bar = SelectedBar
        Dim sel = SelectedEntry
        If bar Is Nothing OrElse sel Is Nothing Then Return False
        sel.ParentList.Remove(sel.Item)
        SaveAndRefresh(bar, Nothing)
        Return True
    End Function

    Public Function ResetCenterBar() As Boolean
        Dim ok As Boolean
        _ownUpdate = True
        Try
            ok = _context.Window.Invoke().ResetCenterBar()
        Finally
            _ownUpdate = False
        End Try
        If ok Then
            Reload()
            SelectBar("center")
        End If
        Return ok
    End Function

    Private Sub ResetCenterBarWithPrompt()
        Dim w = _context.Window.Invoke()
        w.ResetCenterBarPrompt()
        If w.BarSet?.BarAt(BarPlace.Center)?.FileName = "center" Then
            Reload()
            SelectBar("center")
        End If
    End Sub

    Public Sub EditSelected()
        Dim sel = SelectedEntry
        If sel Is Nothing OrElse sel.Item.Type = BarItemType.Separator Then Return
        _context.Window.Invoke().EditBarButton(sel.Item)
        FillItems(sel.Item)
    End Sub

    Private Sub InsertAfterSelection(bar As CommandBar, item As BarItem)
        Dim sel = SelectedEntry
        If sel Is Nothing Then
            bar.Items.Add(item)
            Return
        End If
        Dim target = sel.ParentList
        Dim at = target.IndexOf(sel.Item)
        If at < 0 OrElse at >= target.Count - 1 Then target.Add(item) Else target.Insert(at + 1, item)
    End Sub

End Class
