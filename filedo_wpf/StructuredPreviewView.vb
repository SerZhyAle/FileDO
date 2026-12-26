Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Controls
Imports System.Windows.Data
Imports System.Windows.Input
Imports Sza.UiKit.Theme

' The read-only drawing of a PreviewModel (FILEDO-1336): a tree for a document, a table for a journal,
' one sentence for a refusal. It runs nothing and reads no file; the page that hosts it hands it a model.
Friend NotInheritable Class StructuredPreviewView
    Inherits StackPanel

    ' Children drawn under one node; one more row says how many are left.
    Friend Const LevelLimit As Integer = 500
    ' Characters of one value on screen; Copy always takes the whole value.
    Private Const ShownChars As Integer = 300

    Private NotInheritable Class RecordRow
        Public Property Full As String() = Array.Empty(Of String)()
        Public Property Shown As String() = Array.Empty(Of String)()

        ' The accessible name of the row.
        Public Overrides Function ToString() As String
            Return String.Join(", ", Shown.Where(Function(c) c <> ""))
        End Function
    End Class

    Friend ReadOnly Property Note As TextBlock
    Friend ReadOnly Property Damaged As TextBlock
    Friend ReadOnly Property Tree As TreeView
    Friend ReadOnly Property Table As ListView
    Friend ReadOnly Property CopyButton As Button

    Friend Sub New()
        HorizontalAlignment = HorizontalAlignment.Left
        AutomationProperties.SetAutomationId(Me, "preview:view")

        Note = WpfControlKit.MakeLabel("", "TextPrimary")
        AutomationProperties.SetAutomationId(Note, "preview:note")
        Damaged = WpfControlKit.MakeLabel("", "Warning")
        AutomationProperties.SetAutomationId(Damaged, "preview:damaged")

        Tree = New TreeView() With {.MaxHeight = 420, .MinWidth = 320, .HorizontalAlignment = HorizontalAlignment.Left}
        Table = New ListView() With {.MaxHeight = 420, .SelectionMode = SelectionMode.Single,
                                     .HorizontalAlignment = HorizontalAlignment.Left}
        Dress(Tree, "preview:tree")
        Dress(Table, "preview:table")

        CopyButton = WpfControlKit.MakeGlyphButton(Localization.T("preview_copy"), "action.copy")
        CopyButton.HorizontalAlignment = HorizontalAlignment.Left
        CopyButton.Margin = New Thickness(0, 6, 0, 0)
        CopyButton.IsEnabled = False
        AutomationProperties.SetAutomationId(CopyButton, "preview:copy")
        AddHandler CopyButton.Click, Sub() CopySelection()

        AddHandler Tree.SelectedItemChanged, Sub() CopyButton.IsEnabled = SelectionText() IsNot Nothing
        AddHandler Table.SelectionChanged, Sub() CopyButton.IsEnabled = SelectionText() IsNot Nothing
        CommandBindings.Add(New CommandBinding(ApplicationCommands.Copy,
            Sub(s, e) CopySelection(),
            Sub(s, e) e.CanExecute = SelectionText() IsNot Nothing))

        For Each part As UIElement In New UIElement() {Note, Damaged, Tree, Table, CopyButton}
            part.Visibility = Visibility.Collapsed
            Children.Add(part)
        Next
    End Sub

    Private Shared Sub Dress(box As Control, id As String)
        box.SetResourceReference(Control.BackgroundProperty, ThemeResources.Key("Surface"))
        box.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("TextPrimary"))
        box.SetResourceReference(Control.BorderBrushProperty, ThemeResources.Key("Border"))
        AutomationProperties.SetAutomationId(box, id)
        AutomationProperties.SetName(box, Localization.T("preview_name"))
    End Sub

    ' Nothing clears the view.
    Friend Sub ShowModel(model As PreviewModel)
        Tree.Items.Clear()
        Table.ItemsSource = Nothing
        Table.View = Nothing
        For Each part As UIElement In Children
            part.Visibility = Visibility.Collapsed
        Next
        CopyButton.IsEnabled = False
        If model Is Nothing Then Return

        If model.Refusal IsNot Nothing Then
            Say(Note, RefusalText(model.Refusal))
            Return
        End If
        If model.Tree IsNot Nothing Then
            ShowTree(model.Tree)
        ElseIf model.Table IsNot Nothing Then
            ShowTable(model.Table)
        Else
            Return
        End If
        CopyButton.Visibility = Visibility.Visible
    End Sub

    Private Shared Sub Say(label As TextBlock, text As String)
        label.Text = text
        label.Visibility = Visibility.Visible
    End Sub

    Friend Shared Function RefusalText(refusal As PreviewRefusal) As String
        Select Case refusal.Kind
            Case PreviewRefusalKind.UnknownFormat : Return Localization.T("preview_refusal_unknown")
            Case PreviewRefusalKind.TooLarge : Return Localization.T("preview_refusal_toolarge")
            Case PreviewRefusalKind.TooDeep : Return Localization.T("preview_refusal_toodeep")
            Case PreviewRefusalKind.CommandRefused
                Dim why = If(refusal.Message <> "", refusal.Message, refusal.Reason)
                If why = "" Then why = Localization.Format(Localization.T("preview_refusal_exit_fmt"), refusal.ExitCode)
                Return Localization.Format(Localization.T("preview_refusal_command_fmt"), OneLine(why))
            Case Else : Return Localization.T("preview_refusal_unreadable")
        End Select
    End Function

    ' --- the tree --------------------------------------------------------------------------------

    ' A nameless top object (JSON, INI) shows its members as the first level; anything else is one row.
    Private Sub ShowTree(top As PreviewNode)
        If top.Name = "" AndAlso top.Children.Count > 0 Then
            AddLevel(Tree.Items, top)
        Else
            Dim item = NodeItem(top)
            Tree.Items.Add(item)
            item.IsExpanded = True
        End If
        Tree.Visibility = Visibility.Visible
    End Sub

    Private Sub AddLevel(items As ItemCollection, parent As PreviewNode)
        For Each child In parent.Children.Take(LevelLimit)
            items.Add(NodeItem(child))
        Next
        Dim rest = parent.Children.Count - LevelLimit
        If rest > 0 Then
            items.Add(NewItem(Localization.Format(Localization.T("preview_more_fmt"), rest), Nothing))
        End If
    End Sub

    Private Shared Function NewItem(header As String, node As PreviewNode) As TreeViewItem
        Dim item As New TreeViewItem() With {.Header = header, .Tag = node}
        WpfControlKit.ApplyOwnStyle(item, "FileDo.PreviewTreeItem")
        Return item
    End Function

    ' A level is built when its node is first expanded: an empty item stands in until then.
    Private Function NodeItem(node As PreviewNode) As TreeViewItem
        Dim item = NewItem(NodeText(node), node)
        If node.Children.Count = 0 Then Return item
        Dim standIn As New TreeViewItem()
        item.Items.Add(standIn)
        AddHandler item.Expanded,
            Sub(s, e)
                If item.Items.Count <> 1 OrElse item.Items(0) IsNot standIn Then Return
                item.Items.Clear()
                AddLevel(item.Items, node)
            End Sub
        Return item
    End Function

    Private Shared Function NodeText(node As PreviewNode) As String
        Dim name = OneLine(node.Name)
        Dim count = node.Children.Count.ToString(Globalization.CultureInfo.InvariantCulture)
        Dim rest As String
        Select Case node.Kind
            Case PreviewNodeKind.Object : rest = "{" & count & "}"
            Case PreviewNodeKind.Array : rest = "[" & count & "]"
            Case PreviewNodeKind.Section : rest = "(" & count & ")"
            Case PreviewNodeKind.Element
                rest = OneLine(node.Value)
                If node.Children.Count > 0 Then rest = (rest & " (" & count & ")").TrimStart()
            Case Else : rest = OneLine(node.Value)
        End Select
        If name = "" Then Return rest
        Return If(rest = "", name, name & ": " & rest)
    End Function

    ' --- the table -------------------------------------------------------------------------------

    Private Sub ShowTable(model As PreviewTable)
        Say(Note, Localization.Format(Localization.T("preview_records_fmt"), model.TotalCount, model.Rows.Count))
        If model.DamagedCount > 0 Then
            Dim numbers = String.Join(", ", model.DamagedLines)
            If model.DamagedLines.Count < model.DamagedCount Then numbers &= ".."
            Say(Damaged, Localization.Format(Localization.T("preview_damaged_fmt"), model.DamagedCount, numbers))
        End If
        If model.Columns.Count = 0 Then Return

        Dim view As New GridView() With {.AllowsColumnReorder = False}
        view.ColumnHeaderContainerStyle = WpfControlKit.OwnStyle("FileDo.PreviewColumnHeader")
        For i = 0 To model.Columns.Count - 1
            view.Columns.Add(New GridViewColumn With {
                .Header = OneLine(model.Columns(i)),
                .DisplayMemberBinding = New Binding("Shown[" & i.ToString(Globalization.CultureInfo.InvariantCulture) & "]")})
        Next
        Table.ItemContainerStyle = WpfControlKit.OwnStyle("FileDo.PreviewRow")
        Table.View = view
        Table.ItemsSource = model.Rows.Select(
            Function(cells) New RecordRow With {.Full = cells, .Shown = cells.Select(AddressOf OneLine).ToArray()}).ToList()
        Table.Visibility = Visibility.Visible
    End Sub

    Private Shared Function OneLine(text As String) As String
        If text Is Nothing Then Return ""
        Dim cut = text.Length > ShownChars
        Dim line = If(cut, text.Substring(0, ShownChars), text).Replace(vbCr, " ").Replace(vbLf, " ").Replace(vbTab, " ")
        Return If(cut, line & "..", line)
    End Function

    ' --- copy ------------------------------------------------------------------------------------

    ' The selected value (a node without one gives its name) or row, tab-separated; Nothing without a selection.
    Friend Function SelectionText() As String
        Dim node = TryCast(TryCast(Tree.SelectedItem, TreeViewItem)?.Tag, PreviewNode)
        If node IsNot Nothing Then
            If node.Children.Count = 0 OrElse node.Value <> "" Then Return node.Value
            Return node.Name
        End If
        Dim row = TryCast(Table.SelectedItem, RecordRow)
        If row Is Nothing Then Return Nothing
        Return String.Join(vbTab, row.Full.Select(
            Function(c) If(c, "").Replace(vbCr, " ").Replace(vbLf, " ").Replace(vbTab, " ")))
    End Function

    Private Sub CopySelection()
        Dim text = SelectionText()
        If text Is Nothing Then Return
        Dim window = System.Windows.Window.GetWindow(Me)
        Dim handle = If(window Is Nothing, IntPtr.Zero, New Interop.WindowInteropHelper(window).Handle)
        WpfUiHelpers.CopyText(handle, text)
    End Sub

End Class
