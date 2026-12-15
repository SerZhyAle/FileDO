Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Controls
Imports System.Windows.Controls.Primitives
Imports System.Windows.Media
Imports Sza.UiKit.Controls
Imports Sza.UiKit.Lists
Imports Sza.UiKit.Model

' Operation Guide page & the shared OperationGuide table on Sza.UiKit KitList.
' Ports filedo_win_vb/OperationGuide.vb and filedo_win_vb/OperationGuideView.vb; since FILEDO-0343 every
' row, group, text, object kind, option range and safety badge comes from the command database
' (CommandCatalog), so a command added to catalog/commands.json is listed here on the next build.

Public NotInheritable Class OperationEntry
    Public ReadOnly Command As CatalogCommand

    ' The window's own variant of a command ("backup sec" is backup with sec), "" for the command itself.
    Private ReadOnly _variant As String

    Public Sub New(command As CatalogCommand, Optional variantWord As String = "")
        Me.Command = command
        _variant = variantWord
    End Sub

    Public ReadOnly Property Word As String
        Get
            Return If(_variant = "", Command.Name, _variant)
        End Get
    End Property

    Public ReadOnly Property Group As String
        Get
            Return Command.Group
        End Get
    End Property

    ' A variant's example is the command's with the variant's own word after it.
    Public ReadOnly Property Example As String
        Get
            Dim line = Command.Example()
            If _variant = "" OrElse line = "" Then Return line
            Return line & _variant.Substring(Command.Name.Length)
        End Get
    End Property

    ' The one-line description in the window's language (or the given one). The database describes the
    ' command, so a variant's line is the window's own ("op_backup_sec").
    Public Function ShortText(Optional lang As String = Nothing) As String
        If _variant = "" Then Return CommandCatalog.CommandText(Word, "short", lang)
        Dim want = If(String.IsNullOrEmpty(lang), ShellSettings.Language(), lang)
        If _variantLang <> want Then
            _variantLine = Localization.Multiline(Localization.GetDict(want)("op_" & _variant.Replace(" ", "_")))
            _variantLang = want
        End If
        Return _variantLine
    End Function

    Private _variantLine As String = ""
    Private _variantLang As String = ""

    ' The three paragraphs: what it does, when to use it, what it changes. A variant says its own line first.
    Public Function FullText(Optional lang As String = Nothing) As String
        Dim text = CommandCatalog.FullText(Command.Name, lang)
        If _variant = "" Then Return text
        Return ShortText(lang) & Environment.NewLine & Environment.NewLine & text
    End Function

    ' Everything a search box may match: the name, the aliases, the texts, the objects and the safety.
    ' Kept per language: a search box asks for every row on every key.
    Public Function SearchText(Optional lang As String = Nothing) As String
        Dim want = If(String.IsNullOrEmpty(lang), ShellSettings.Language(), lang)
        If _searchLang <> want Then
            _search = Word & " " & String.Join(" ", Command.Aliases) & " " & ShortText(want) & " " & FullText(want) & " " &
                      Example & " " & CommandCatalog.ObjectsText(Command, want) & " " & CommandCatalog.SafetyText(Command, want)
            _searchLang = want
        End If
        Return _search
    End Function

    Private _search As String = ""
    Private _searchLang As String = ""
End Class

Public Module OperationGuide

    Public ReadOnly Property Groups As String()
        Get
            Return CommandCatalog.GroupOrder
        End Get
    End Property

    Private _entries As OperationEntry()

    ' Every user command the database marks for the guide, in group order, each followed by the variants
    ' the Command page offers as operations of their own.
    Public ReadOnly Property Entries As OperationEntry()
        Get
            If _entries Is Nothing Then
                _entries = CommandCatalog.GuideCommands().SelectMany(Function(c) RowsOf(c)).ToArray()
            End If
            Return _entries
        End Get
    End Property

    Private Function RowsOf(c As CatalogCommand) As OperationEntry()
        If c.Name = "backup" Then Return New OperationEntry() {New OperationEntry(c), New OperationEntry(c, "backup sec")}
        Return New OperationEntry() {New OperationEntry(c)}
    End Function

    Public Function EntriesOf(group As String) As List(Of OperationEntry)
        Return Entries.Where(Function(e) String.Equals(e.Group, group, StringComparison.Ordinal)).ToList()
    End Function

    ' The entries passing the guide's two filters ("" lets everything through).
    Public Function Filtered(objectFilter As String, safetyFilter As String) As OperationEntry()
        Return Entries.Where(Function(e) CommandCatalog.MatchesObject(e.Command, objectFilter) AndAlso
                                         (safetyFilter = "" OrElse e.Command.SafetyLevel() = safetyFilter)).ToArray()
    End Function

    ' The label of one object filter choice.
    Public Function ObjectFilterLabel(choice As String, Optional lang As String = Nothing) As String
        If choice = "container" Then Return Localization.T("opguide_filter_container")
        Return CommandCatalog.KindLabel(choice, lang)
    End Function

    Public ReadOnly SafetyFilters As String() = {"read-only", "reversible", "permanent"}

End Module

' A CustomPage, not a ListPage: the kit fixes the width of a ListPage details pane, and here the reader
' sets both the columns and the border between the list and the text.
Public Module OperationGuidePageSpec

    Private _pendingWord As String = ""
    Private _applyPending As Action

    ' Opens the guide on one word. A custom page has no row anchor of its own.
    Public Sub ShowWord(session As IPageSession, word As String)
        _pendingWord = RowWordFor(word)
        session?.Navigate("rail_job_commands")
        _applyPending?.Invoke()
    End Sub

    ' The guide row of a word: the row of that word, else the row of the command the word means.
    Friend Function RowWordFor(word As String) As String
        If OperationGuide.Entries.Any(Function(e) String.Equals(e.Word, word, StringComparison.Ordinal)) Then Return word
        Dim cmd = CommandCatalog.Resolve(word)
        Return If(cmd IsNot Nothing, cmd.Name, word)
    End Function

    Public Function Build(host As FileDoKitHost,
                          Optional onUse As Action(Of String, IPageSession) = Nothing) As CustomPage
        Return New CustomPage With {
            .Create = Function(session) CreateView(session, onUse)
        }
    End Function

    Private Function CreateView(session As IPageSession, onUse As Action(Of String, IPageSession)) As FrameworkElement
        Dim objectCombo = WpfControlKit.MakeComboBox(Localization.T("opguide_filter_object"))
        objectCombo.MinWidth = 140
        objectCombo.Margin = New Thickness(0, 2, 16, 2)
        objectCombo.Items.Add(Localization.T("opguide_filter_all"))
        For Each choice In CommandCatalog.ObjectFilters
            objectCombo.Items.Add(OperationGuide.ObjectFilterLabel(choice))
        Next
        objectCombo.SelectedIndex = 0
        AutomationProperties.SetAutomationId(objectCombo, "opguide-filter-object")

        Dim safetyCombo = WpfControlKit.MakeComboBox(Localization.T("opguide_filter_safety"))
        safetyCombo.MinWidth = 140
        safetyCombo.Margin = New Thickness(0, 2, 0, 2)
        safetyCombo.Items.Add(Localization.T("opguide_filter_all"))
        For Each choice In OperationGuide.SafetyFilters
            safetyCombo.Items.Add(CommandCatalog.SafetyBadge(choice))
        Next
        safetyCombo.SelectedIndex = 0
        AutomationProperties.SetAutomationId(safetyCombo, "opguide-filter-safety")

        ' The kit runs the loader off the UI thread and a combo box belongs to the UI thread, so the loader
        ' never touches one (it threw "a different thread owns it" and the list showed "Could not load the
        ' list"): it reads these two words, which the selection handler keeps on the UI thread.
        Dim objectFilter = ""
        Dim safetyFilter = ""
        Dim syncFilters As Action =
            Sub()
                objectFilter = If(objectCombo.SelectedIndex > 0, CommandCatalog.ObjectFilters(objectCombo.SelectedIndex - 1), "")
                safetyFilter = If(safetyCombo.SelectedIndex > 0, OperationGuide.SafetyFilters(safetyCombo.SelectedIndex - 1), "")
            End Sub

        Dim currentRows As Func(Of OperationEntry()) =
            Function() OperationGuide.Filtered(objectFilter, safetyFilter)

        Dim listSpec As New ListSpec(Of OperationEntry)(
            "operation-guide-list",
            Function(e) e.Word,
            Function(ct) Task.FromResult(Of IReadOnlyList(Of OperationEntry))(currentRows())) With {
            .Filter = True,
            .Sizing = ColumnSizing.User,
            .GroupKey = Function(e) e.Group,
            .GroupCaption = Function(g) CommandCatalog.GroupLabel(g),
            .GroupOrder = Function() OperationGuide.Groups,
            .FilterText = Function(e) e.SearchText(),
            .Empty = Function() New EmptyState(Localization.T("opguide_search_none")) With {
                .Glyph = "action.search"
            },
            .Columns = {
                New ListColumn(Of OperationEntry)("word", Localization.T("opguide_col_word"), Function(e) e.Word) With {
                    .MinWidth = 110,
                    .Weight = 0,
                    .Required = True,
                    .LtrValue = True
                },
                New ListColumn(Of OperationEntry)("brief", Localization.T("opguide_col_brief"), Function(e) e.ShortText()) With {
                    .MinWidth = 160
                }
            },
            .Commands = {
                New KitCommand("use-operation", Localization.T("opguide_use"),
                               Function(ctx)
                                   Dim entry = TryCast(ctx.SelectedRows.FirstOrDefault(), OperationEntry)
                                   If entry IsNot Nothing AndAlso OnCommandPage(entry) Then
                                       InvokeUse(entry.Word, ctx.Session, onUse)
                                   End If
                                   Return Task.CompletedTask
                               End Function) With {
                    .Glyph = "app.command-line",
                    .NeedsSelection = True,
                    .SingleSelection = True,
                    .Place = CommandPlace.RowMenu
                }
            },
            .DefaultCommand = "use-operation"
        }

        Dim list As New KitList(listSpec, session, "filedo.shell")
        AutomationProperties.SetName(list, Localization.T("rail_job_commands"))

        Dim filters As New WrapPanel With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 0, 6)}
        Dim objectLabel = WpfControlKit.MakeLabel(Localization.T("opguide_filter_object"))
        objectLabel.VerticalAlignment = VerticalAlignment.Center
        objectLabel.Margin = New Thickness(0, 0, 6, 0)
        Dim safetyLabel = WpfControlKit.MakeLabel(Localization.T("opguide_filter_safety"))
        safetyLabel.VerticalAlignment = VerticalAlignment.Center
        safetyLabel.Margin = New Thickness(0, 0, 6, 0)
        filters.Children.Add(objectLabel)
        filters.Children.Add(objectCombo)
        filters.Children.Add(safetyLabel)
        filters.Children.Add(safetyCombo)

        Dim left As New Grid()
        left.RowDefinitions.Add(New RowDefinition With {.Height = GridLength.Auto})
        left.RowDefinitions.Add(New RowDefinition With {.Height = New GridLength(1, GridUnitType.Star)})
        Grid.SetRow(filters, 0)
        Grid.SetRow(list, 1)
        left.Children.Add(filters)
        left.Children.Add(list)

        Dim details As New StackPanel With {.Margin = New Thickness(12, 8, 12, 12)}
        Dim scroll As New ScrollViewer With {
            .Content = details,
            .VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            .HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled
        }
        Dim split As New KitSplit With {.First = left, .Second = scroll, .Ratio = ShellSettings.GuideSplit()}

        AddHandler list.Selection.Changed,
            Sub()
                Dim key = If(list.Selection.CursorKey, list.Selection.Keys.FirstOrDefault())
                Dim entry = OperationGuide.Entries.FirstOrDefault(Function(e) String.Equals(e.Word, key, StringComparison.Ordinal))
                If entry IsNot Nothing Then ShowDetails(details, entry, session, onUse)
            End Sub

        Dim refilter As SelectionChangedEventHandler =
            Async Sub(s, a)
                syncFilters()
                Await list.RefreshAsync()
            End Sub
        AddHandler objectCombo.SelectionChanged, refilter
        AddHandler safetyCombo.SelectionChanged, refilter

        Dim showWord As Action =
            Sub()
                If OperationGuide.Entries.Length = 0 Then Return
                Dim word = If(_pendingWord <> "", _pendingWord, OperationGuide.Entries(0).Word)
                _pendingWord = ""
                list.Selection.Select(New String() {word})
                list.ScrollTo(word)
            End Sub

        Dim loaded = False
        AddHandler split.Loaded,
            Async Sub()
                _applyPending = Sub()
                                    If loaded AndAlso _pendingWord <> "" Then
                                        objectCombo.SelectedIndex = 0
                                        safetyCombo.SelectedIndex = 0
                                        showWord()
                                    End If
                                End Sub
                If loaded Then
                    _applyPending()
                    Return
                End If
                Await list.RefreshAsync()
                loaded = True
                showWord()
            End Sub

        ' A drag or an arrow key on the divider: the width is kept for the next start.
        Dim keep As Action = Sub() ShellSettings.SetGuideSplit(split.Ratio)
        split.AddHandler(Thumb.DragCompletedEvent, New DragCompletedEventHandler(Sub(s, a) keep()))
        AddHandler split.KeyUp, Sub() keep()
        AddHandler split.Unloaded, Sub() keep()

        Return split
    End Function

    ' True when the Command page builds this command (the Disk Manager's verbs and the app's own
    ' commands are listed here, set up elsewhere).
    Public Function OnCommandPage(entry As OperationEntry) As Boolean
        Return WpfCommandPageView.GuiWordFor(entry.Word) <> ""
    End Function

    Private Sub ShowDetails(panel As StackPanel, entry As OperationEntry, session As IPageSession,
                            onUse As Action(Of String, IPageSession))
        Dim cmd = entry.Command
        panel.Children.Clear()
        panel.Children.Add(WpfControlKit.MakeStepHeader(entry.Word))

        Dim badges As New WrapPanel With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 0, 4)}
        Dim levelRole = If(cmd.SafetyLevel() = "permanent", "Danger", If(cmd.SafetyLevel() = "read-only", "Success", "Info"))
        badges.Children.Add(WpfControlKit.MakeBadge(CommandCatalog.SafetyBadge(cmd.SafetyLevel()), levelRole & "Tint", levelRole))
        If cmd.NeedsElevation Then badges.Children.Add(WpfControlKit.MakeBadge(CommandCatalog.SafetyBadge("needs-elevation"), "WarningTint", "Warning"))
        If cmd.ConfirmationWord <> "" Then
            badges.Children.Add(WpfControlKit.MakeBadge(CommandCatalog.SafetyBadge("destructive") & " (" & cmd.ConfirmationWord & ")", "DangerTint", "Danger"))
        End If
        panel.Children.Add(badges)

        panel.Children.Add(WpfControlKit.MakeLabel(Localization.Format(Localization.T("opguide_works_on_fmt"), CommandCatalog.ObjectsText(cmd)), "TextMuted"))
        Dim full = WpfControlKit.MakeLabel(entry.FullText())
        full.Margin = New Thickness(0, 6, 0, 0)
        panel.Children.Add(full)

        Dim options = OptionRows(cmd)
        If options.Count > 0 Then
            Dim head = WpfControlKit.MakeLabel(Localization.T("opguide_options"), bold:=True)
            head.Margin = New Thickness(0, 8, 0, 2)
            panel.Children.Add(head)
            panel.Children.Add(OptionTable(options))
        End If

        If entry.Example <> "" Then
            Dim example = WpfControlKit.MakeLabel(Localization.Format(Localization.T("opguide_example_fmt"), entry.Example))
            example.FontFamily = New FontFamily("Consolas")
            example.FlowDirection = FlowDirection.LeftToRight
            example.Margin = New Thickness(0, 8, 0, 0)
            panel.Children.Add(example)
        End If

        If OnCommandPage(entry) Then
            Dim use = WpfControlKit.MakeGlyphButton(Localization.T("opguide_use"), "app.command-line", "Accent",
                                                    New Thickness(0, 8, 0, 0))
            use.HorizontalAlignment = HorizontalAlignment.Left
            AutomationProperties.SetAutomationId(use, "use-this-op")
            AddHandler use.Click, Sub() InvokeUse(entry.Word, session, onUse)
            panel.Children.Add(use)
        Else
            Dim elsewhere = WpfControlKit.MakeLabel(Localization.T("opguide_not_on_page"), "TextMuted")
            elsewhere.Margin = New Thickness(0, 8, 0, 0)
            panel.Children.Add(elsewhere)
        End If
    End Sub

    ' One row per option of the command: its own parameters first, then the shared modifiers it takes.
    Friend Function OptionRows(cmd As CatalogCommand) As List(Of Tuple(Of String, String, String))
        Dim rows As New List(Of Tuple(Of String, String, String))()
        Dim all = cmd.Parameters.Concat(cmd.SharedOptionRefs.Select(Function(id) CommandCatalog.SharedOption(id)).
                                                              Where(Function(p) p IsNot Nothing))
        For Each p In all
            Dim name = p.Spelling
            Dim meaning = CommandCatalog.ParamText(cmd, p, "tooltip")
            If meaning = "" Then meaning = CommandCatalog.ParamText(cmd, p, "label")
            Dim range = p.RangeHint()
            If range = "" AndAlso p.Kind <> "bool" Then range = p.Kind
            If p.DefaultValue <> "" AndAlso p.DefaultValue <> "false" Then range = (range & " (" & p.DefaultValue & ")").Trim()
            rows.Add(Tuple.Create(name, range, meaning))
        Next
        Return rows
    End Function

    Private Function OptionTable(rows As List(Of Tuple(Of String, String, String))) As Grid
        Dim g As New Grid With {.Margin = New Thickness(0, 0, 0, 4)}
        g.ColumnDefinitions.Add(New ColumnDefinition With {.Width = GridLength.Auto})
        g.ColumnDefinitions.Add(New ColumnDefinition With {.Width = GridLength.Auto})
        g.ColumnDefinitions.Add(New ColumnDefinition With {.Width = New GridLength(1, GridUnitType.Star)})
        Dim heads = {Localization.T("opguide_col_option"), Localization.T("opguide_col_values"), Localization.T("opguide_col_meaning")}
        g.RowDefinitions.Add(New RowDefinition With {.Height = GridLength.Auto})
        For c = 0 To 2
            Dim h = WpfControlKit.MakeLabel(heads(c), "TextMuted", bold:=True)
            h.Margin = New Thickness(0, 0, 12, 2)
            Grid.SetColumn(h, c)
            g.Children.Add(h)
        Next
        For r = 0 To rows.Count - 1
            g.RowDefinitions.Add(New RowDefinition With {.Height = GridLength.Auto})
            Dim cells = {rows(r).Item1, rows(r).Item2, rows(r).Item3}
            For c = 0 To 2
                Dim t = WpfControlKit.MakeLabel(cells(c))
                t.Margin = New Thickness(0, 1, 12, 1)
                If c < 2 Then
                    t.FontFamily = New FontFamily("Consolas")
                    t.FlowDirection = FlowDirection.LeftToRight
                    t.TextWrapping = TextWrapping.NoWrap
                End If
                Grid.SetRow(t, r + 1)
                Grid.SetColumn(t, c)
                g.Children.Add(t)
            Next
        Next
        Return g
    End Function

    Private Sub InvokeUse(word As String, session As IPageSession, onUse As Action(Of String, IPageSession))
        Dim gui = WpfCommandPageView.GuiWordFor(word)
        If gui = "" Then Return
        If onUse IsNot Nothing Then
            onUse(gui, session)
            Return
        End If
        session?.Navigate("rail_job_command", gui)
    End Sub

End Module
