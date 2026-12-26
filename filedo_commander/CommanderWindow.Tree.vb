Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Controls
Imports System.Windows.Controls.Primitives
Imports System.Windows.Input
Imports System.Windows.Media

' Shared folder-tree navigation (Alt+F10 / Ctrl+F8) and M6 bucket drop targets (FILEDO-0699).
Partial Public Class CommanderWindow

    Private _folderTree As Window

    ' Not modal: the panels stay live, so their files can be dragged onto the tree (FILEDO-0915).
    Private Sub ShowFolderTree()
        If _folderTree IsNot Nothing Then
            _folderTree.Activate()
            Return
        End If
        Dim win = RunDialogParts.MakeWindow(CommanderText.T("cmd.view.tree", LanguageCode), AddressOf Role)
        win.SizeToContent = SizeToContent.Manual
        win.ResizeMode = ResizeMode.CanResizeWithGrip
        win.Width = 460
        win.Height = 520
        win.Owner = Me

        Dim rootPanel As New DockPanel() With {.Margin = New Thickness(12)}
        Dim buttons As New StackPanel() With {
            .Orientation = Orientation.Horizontal,
            .HorizontalAlignment = HorizontalAlignment.Right,
            .Margin = New Thickness(0, 10, 0, 0)
        }
        DockPanel.SetDock(buttons, Dock.Bottom)

        Dim okBtn As New Button() With {.Content = CommanderText.T("hed.ok", LanguageCode), .MinWidth = 84, .IsDefault = True, .Margin = New Thickness(0, 0, 8, 0)}
        Dim cancelBtn As New Button() With {.Content = CommanderText.T("hed.cancel", LanguageCode), .MinWidth = 84, .IsCancel = True}
        buttons.Children.Add(okBtn)
        buttons.Children.Add(cancelBtn)
        rootPanel.Children.Add(buttons)

        Dim tree As New TreeView() With {.AllowDrop = True}
        ' The bucket folders are the Sort to destinations that are there now.
        RefreshSortBar()
        Dim buckets = SortSlots.Where(Function(s) s.Available).Select(Function(s) s.Folder).ToList()
        For Each rootNode In FolderTreeModel.BuildRoots(buckets)
            tree.Items.Add(BuildTreeItem(rootNode))
        Next
        AddHandler tree.DragOver, AddressOf OnTreeDragOver
        AddHandler tree.Drop, AddressOf OnTreeDrop
        rootPanel.Children.Add(tree)
        win.Content = rootPanel

        Dim accept = Sub()
                         Dim item = TryCast(tree.SelectedItem, TreeViewItem)
                         Dim node = TryCast(item?.Tag, FolderTreeNode)
                         If node Is Nothing OrElse String.IsNullOrEmpty(node.FullPath) OrElse Not Directory.Exists(node.FullPath) Then Return
                         ActiveHost.NavigateTo(node.FullPath)
                         win.Close()
                     End Sub

        AddHandler okBtn.Click, Sub(s, e) accept()
        AddHandler cancelBtn.Click, Sub(s, e) win.Close()
        AddHandler tree.MouseDoubleClick, Sub(s, e) accept()
        AddHandler tree.PreviewKeyDown, Sub(s, e)
                                            If e.Key = Key.Enter Then
                                                e.Handled = True
                                                accept()
                                            ElseIf e.Key = Key.Escape Then
                                                e.Handled = True
                                                win.Close()
                                            End If
                                        End Sub

        AddHandler win.Closed, Sub(s, e) _folderTree = Nothing
        _folderTree = win
        win.Show()
    End Sub

    Private Function BuildTreeItem(node As FolderTreeNode) As TreeViewItem
        Dim item As New TreeViewItem() With {
            .Header = node.Label,
            .Tag = node,
            .ToolTip = node.FullPath,
            .AllowDrop = True
        }
        item.Items.Add(New TreeViewItem() With {.Header = "..."})

        ' The stock expand arrow is a button without a name; a screen reader gets the folder's.
        AddHandler item.Loaded, Sub()
                                    item.ApplyTemplate()
                                    Dim arrow = TryCast(item.Template?.FindName("Expander", item), ToggleButton)
                                    If arrow IsNot Nothing Then AutomationProperties.SetName(arrow, node.Label)
                                End Sub

        AddHandler item.Expanded, Sub(s, e)
                                      If e.OriginalSource IsNot item Then Return
                                      If item.Items.Count = 1 AndAlso TypeOf item.Items(0) Is TreeViewItem AndAlso
                                         TryCast(DirectCast(item.Items(0), TreeViewItem).Tag, FolderTreeNode) Is Nothing Then
                                          item.Items.Clear()
                                          For Each child In FolderTreeModel.LoadChildren(node)
                                              item.Items.Add(BuildTreeItem(child))
                                          Next
                                      End If
                                  End Sub

        Return item
    End Function

    ' A drag event starts at the text or the icon inside a row, so the row is looked for upwards.
    Friend Shared Function TreeItemAt(source As Object) As TreeViewItem
        Dim e = TryCast(source, DependencyObject)
        While e IsNot Nothing AndAlso TypeOf e IsNot TreeViewItem
            ' Before a row was ever drawn only the logical tree knows its parent.
            e = If(If(TypeOf e Is Visual, VisualTreeHelper.GetParent(e), Nothing), LogicalTreeHelper.GetParent(e))
        End While
        Return TryCast(e, TreeViewItem)
    End Function

    Private Sub OnTreeDragOver(sender As Object, e As DragEventArgs)
        Dim node = TryCast(TreeItemAt(e.OriginalSource)?.Tag, FolderTreeNode)
        Dim ok = node IsNot Nothing AndAlso FolderTreeModel.CanDropTo(DroppedFilesFrom(e.Data), node.FullPath)
        e.Effects = If(ok, DragDropEffects.Move, DragDropEffects.None)
        e.Handled = True
    End Sub

    Private Sub OnTreeDrop(sender As Object, e As DragEventArgs)
        e.Handled = True
        ' The job moves the files itself; the drag source is told to delete nothing.
        e.Effects = DragDropEffects.None
        Dim node = TryCast(TreeItemAt(e.OriginalSource)?.Tag, FolderTreeNode)
        Dim files = DroppedFilesFrom(e.Data)
        If node Is Nothing OrElse Not FolderTreeModel.CanDropTo(files, node.FullPath) Then Return
        Dim target = node.FullPath
        Dispatcher.BeginInvoke(Sub() DropRun(files, target, True))
    End Sub

    Private Shared Function DroppedFilesFrom(data As IDataObject) As List(Of String)
        If data Is Nothing OrElse Not data.GetDataPresent(DataFormats.FileDrop) Then Return Nothing
        Dim arr = TryCast(data.GetData(DataFormats.FileDrop), String())
        If arr Is Nothing OrElse arr.Length = 0 Then Return Nothing
        Return arr.Where(Function(p) Not String.IsNullOrWhiteSpace(p)).ToList()
    End Function
End Class
