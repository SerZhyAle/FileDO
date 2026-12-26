Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Nodes
Imports System.Windows.Automation

' FILEDO-1072: saving, switching and managing named panel workspaces.
Partial Public Class CommanderWindow

    ' The tabs as they stood before the last switch; kept for this window only.
    Private _previousWorkspace As Workspace

    Friend Function ReadWorkspaces() As WorkspaceList
        Return WorkspaceList.Read(_store.SharedPart)
    End Function

    Private Sub WriteWorkspaces(list As WorkspaceList)
        Try
            list.Write(_store.SharedPart)
            _store.SharedPart.Save()
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            ShowNote(ActiveHost, CommanderText.T("workspace.notKept", LanguageCode))
        End Try
    End Sub

    Private Function AskWorkspaceName(owner As Window, initial As String) As String
        Dim name = MaskPrompt.Ask(owner, "workspace.name", initial, LanguageCode, AddressOf Role, Nothing, "workspace.name")
        Return If(String.IsNullOrWhiteSpace(name), Nothing, name.Trim())
    End Function

    Private Function ConfirmWorkspace(owner As Window, key As String, name As String, yesKey As String) As Boolean
        Return ConfirmPrompt.Ask(owner, "FileDO Commander", String.Format(CommanderText.T(key, LanguageCode), name),
                                 CommanderText.T(yesKey, LanguageCode), LanguageCode, AddressOf Role)
    End Function

    ' A themed question with two real answers (yes is the default), or a notice with OK alone when noKey is
    ' empty. Nothing when the window was closed with Esc or its close box without an answer.
    Private Function AskWorkspaceChoice(owner As Window, text As String, yesKey As String, Optional noKey As String = "") As Boolean?
        Dim w = MakeWindow("FileDO Commander", AddressOf Role)
        w.Owner = owner
        w.FontFamily = owner.FontFamily
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(New TextBlock() With {.Text = text, .MaxWidth = 560, .TextWrapping = TextWrapping.Wrap})
        Dim answer As Boolean? = Nothing
        Dim yes = MakeButton(CommanderText.T(yesKey, LanguageCode), AddressOf Role)
        yes.IsDefault = True
        AddHandler yes.Click, Sub()
                                  answer = True
                                  w.DialogResult = True
                              End Sub
        Dim buttons = ButtonRow(yes)
        If noKey <> "" Then
            Dim no = MakeButton(CommanderText.T(noKey, LanguageCode), AddressOf Role)
            AddHandler no.Click, Sub()
                                     answer = False
                                     w.DialogResult = True
                                 End Sub
            buttons.Children.Add(no)
        End If
        stack.Children.Add(buttons)
        w.Content = stack
        AddHandler w.PreviewKeyDown, Sub(s, e)
                                         If e.Key = System.Windows.Input.Key.Escape Then w.Close()
                                     End Sub
        AddHandler w.Loaded, Sub() yes.Focus()
        w.ShowDialog()
        Return answer
    End Function

    Private Sub SaveWorkspaceAs()
        Dim name = AskWorkspaceName(Me, "")
        If name Is Nothing Then Return
        Dim list = ReadWorkspaces()
        If list.IndexOf(name) >= 0 AndAlso Not ConfirmWorkspace(Me, "workspace.replace", name, "workspace.replace.yes") Then Return
        Dim withView = AskWorkspaceChoice(Me, CommanderText.T("workspace.keepView", LanguageCode),
                                          "workspace.keepView.yes", "workspace.keepView.no")
        If Not withView.HasValue Then Return
        list.Put(Workspace.Capture(name, LeftHost.State, RightHost.State, withView.Value))
        WriteWorkspaces(list)
    End Sub

    ' Puts a workspace's tabs into both panels: in place of the open ones, or added after them.
    Friend Sub ApplyWorkspace(workspace As Workspace, append As Boolean)
        Dim before = Workspace.Capture("previous", LeftHost.State, RightHost.State, True)
        ApplyWorkspaceSide(LeftHost, workspace.Left, append)
        ApplyWorkspaceSide(RightHost, workspace.Right, append)
        _previousWorkspace = before
        SavePanels()
    End Sub

    Private Sub ApplyWorkspaceSide(host As PanelHost, side As JsonObject, append As Boolean)
        Dim saved = PanelState.FromJson(side, host.State.History.Kept)
        ' A side with no tabs leaves its panel as it is.
        If saved.Tabs.Count = 0 Then Return
        If host.View.IsBranchView Then host.View.ExitBranchView(False)
        host.View.OnlyNames = Nothing
        If append Then
            host.State.Tabs.AddRange(saved.Tabs)
            host.RefreshTabs()
            Return
        End If
        host.State.Tabs.Clear()
        host.State.Tabs.AddRange(saved.Tabs)
        host.State.ActiveTab = saved.ActiveTab
        If Workspace.HasView(side) Then
            host.State.SortColumn = saved.SortColumn
            host.State.SortDescending = saved.SortDescending
            host.View.List.SortBy(saved.SortColumn, saved.SortDescending)
            host.SetViewMode(saved.ViewMode)
        End If
        host.RefreshTabs()
        ' A folder that is not there stays in its tab, with the panel's own notice and Retry.
        host.ShowCurrentTab()
    End Sub

    Friend Sub PreviousWorkspace()
        If _previousWorkspace Is Nothing Then
            ShowNote(ActiveHost, CommanderText.T("workspace.noPrevious", LanguageCode))
            Return
        End If
        ApplyWorkspace(_previousWorkspace, False)
    End Sub

    Friend Function BuildWorkspaceMenu() As ContextMenu
        Dim menu As New ContextMenu()
        AutomationProperties.SetName(menu, CommanderText.T("act.workspace.switch", LanguageCode))
        Dim list = ReadWorkspaces()
        If list.Items.Count = 0 Then
            menu.Items.Add(New MenuItem() With {.Header = CommanderText.T("workspace.empty", LanguageCode), .IsEnabled = False,
                                                .Tag = MenuGrouping.HeadingTag})
        Else
            For Each c In WorkspaceItems(list, False)
                menu.Items.Add(c)
            Next
        End If
        menu.Items.Add(New Separator())
        If list.Items.Count > 0 Then
            Dim alongside As New MenuItem() With {.Header = CommanderText.T("workspace.append", LanguageCode)}
            For Each c In WorkspaceItems(list, True)
                alongside.Items.Add(c)
            Next
            menu.Items.Add(alongside)
        End If
        For Each id In {"workspace.previous", "workspace.save", "workspace.manage"}
            menu.Items.Add(ActionItem(Actions.Find(id), Nothing))
        Next
        Return menu
    End Function

    ' The first nine carry their number as the access key: the menu's key, then the digit.
    Private Function WorkspaceItems(list As WorkspaceList, append As Boolean) As List(Of MenuItem)
        Dim items As New List(Of MenuItem)()
        For i = 0 To list.Items.Count - 1
            Dim workspace = list.Items(i)
            Dim title = workspace.Name.Replace("_", "__")
            Dim mi As New MenuItem() With {.Header = If(i < 9, "_" & (i + 1).ToString(Globalization.CultureInfo.InvariantCulture) & "   " & title, title)}
            AddHandler mi.Click, Sub() ApplyWorkspace(workspace, append)
            items.Add(mi)
        Next
        Return items
    End Function

    Private Sub ShowWorkspaceMenu()
        ShowAt(BuildWorkspaceMenu(), ActiveHost.TabStrip, System.Windows.Controls.Primitives.PlacementMode.Bottom)
    End Sub

    ' ---- the manager ------------------------------------------------------------------------------

    Friend Sub ManageWorkspaces()
        Dim dialog As New Window() With {
            .Title = CommanderText.T("act.workspace.manage", LanguageCode), .Owner = Me, .FontFamily = FontFamily,
            .Width = 520, .Height = 380, .WindowStartupLocation = WindowStartupLocation.CenterOwner, .ShowInTaskbar = False,
            .Background = Role("Surface"), .Foreground = Role("TextPrimary")}
        AddHandler dialog.SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New System.Windows.Interop.WindowInteropHelper(dialog).Handle, ThemePalette.ResolveIsDark())
        Dim box As New ListBox() With {.Margin = New Thickness(8), .Background = Role("Surface"), .Foreground = Role("TextPrimary")}
        AutomationProperties.SetName(box, dialog.Title)
        Dim list = ReadWorkspaces()
        Dim fill = Sub(selected As Integer)
                       box.Items.Clear()
                       For Each w In list.Items
                           box.Items.Add(w.Name)
                       Next
                       box.SelectedIndex = Math.Min(selected, box.Items.Count - 1)
                   End Sub
        Dim buttons As New StackPanel() With {.Margin = New Thickness(0, 8, 8, 8)}
        Dim add = Sub(key As String, work As Action)
                      Dim b As New Button() With {.Content = CommanderText.T(key, LanguageCode), .Margin = New Thickness(0, 0, 0, 4),
                                                  .Padding = New Thickness(8, 2, 8, 2)}
                      AddHandler b.Click, Sub() work()
                      buttons.Children.Add(b)
                  End Sub
        add("workspace.rename", Sub()
                                    Dim i = box.SelectedIndex
                                    If i < 0 Then Return
                                    Dim name = AskWorkspaceName(dialog, list.Items(i).Name)
                                    If name Is Nothing OrElse Not list.Rename(i, name) Then Return
                                    WriteWorkspaces(list)
                                    fill(i)
                                End Sub)
        For Each delta In {-1, 1}
            Dim step_ = delta
            add(If(delta < 0, "workspace.up", "workspace.down"), Sub()
                                                                    Dim i = box.SelectedIndex
                                                                    If Not list.Move(i, step_) Then Return
                                                                    WriteWorkspaces(list)
                                                                    fill(i + step_)
                                                                End Sub)
        Next
        add("workspace.delete", Sub()
                                    Dim i = box.SelectedIndex
                                    If i < 0 OrElse Not ConfirmWorkspace(dialog, "workspace.deleteAsk", list.Items(i).Name, "workspace.delete") Then Return
                                    list.Items.RemoveAt(i)
                                    WriteWorkspaces(list)
                                    fill(i)
                                End Sub)
        add("workspace.export", Sub() ExportWorkspaces(dialog, list))
        add("workspace.import", Sub()
                                    If ImportWorkspaces(dialog, list) Then
                                        WriteWorkspaces(list)
                                        fill(list.Items.Count - 1)
                                    End If
                                End Sub)
        Dim grid As New Grid()
        grid.ColumnDefinitions.Add(New ColumnDefinition())
        grid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        Grid.SetColumn(buttons, 1)
        grid.Children.Add(box)
        grid.Children.Add(buttons)
        dialog.Content = grid
        AddHandler dialog.PreviewKeyDown, Sub(s, e)
                                              If e.Key = System.Windows.Input.Key.Escape Then dialog.Close()
                                          End Sub
        fill(0)
        dialog.ShowDialog()
    End Sub

    Private Sub ExportWorkspaces(owner As Window, list As WorkspaceList)
        Dim dlg As New Microsoft.Win32.SaveFileDialog() With {.Filter = "JSON (*.json)|*.json", .FileName = "workspaces.json"}
        If dlg.ShowDialog(owner) <> True Then Return
        Try
            File.WriteAllText(dlg.FileName, list.ToJson().ToJsonString(New JsonSerializerOptions() With {.WriteIndented = True}), New UTF8Encoding(False))
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            AskWorkspaceChoice(owner, ex.Message, "hed.ok")
        End Try
    End Sub

    ' A file this window exported, or a Total Commander saved tab file (.tab).
    Private Function ImportWorkspaces(owner As Window, list As WorkspaceList) As Boolean
        Dim dlg As New Microsoft.Win32.OpenFileDialog() With {.Filter = "*.json;*.tab|*.json;*.tab", .CheckFileExists = True}
        If dlg.ShowDialog(owner) <> True Then Return False
        Dim incoming As New List(Of Workspace)()
        Try
            If String.Equals(Path.GetExtension(dlg.FileName), ".tab", StringComparison.OrdinalIgnoreCase) Then
                Dim problem As String = Nothing
                Dim read = WorkspaceList.FromTcTabs(TcIni.Load(dlg.FileName, problem), Path.GetFileNameWithoutExtension(dlg.FileName))
                If read IsNot Nothing Then incoming.Add(read)
            Else
                incoming.AddRange(WorkspaceList.FromJson(JsonNode.Parse(File.ReadAllText(dlg.FileName, Encoding.UTF8))).Items)
            End If
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse TypeOf ex Is JsonException
            incoming.Clear()
        End Try
        If incoming.Count = 0 Then
            AskWorkspaceChoice(owner, CommanderText.T("workspace.nothing", LanguageCode), "hed.ok")
            Return False
        End If
        Dim importTitle = CommanderText.T("workspace.import", LanguageCode).TrimEnd("."c)
        If Not ConfirmPrompt.Ask(owner, importTitle, WorkspacePreview(incoming), CommanderText.T("hed.ok", LanguageCode),
                                 LanguageCode, AddressOf Role) Then Return False
        Dim added = False
        For Each w In incoming
            ' A name already taken is asked about: replace it, or give the new one another name.
            Dim skip = False
            While Not skip AndAlso list.IndexOf(w.Name) >= 0 AndAlso Not ConfirmWorkspace(owner, "workspace.replace", w.Name, "workspace.replace.yes")
                Dim name = AskWorkspaceName(owner, w.Name)
                If name Is Nothing Then skip = True Else w.Name = name
            End While
            If skip Then Continue For
            list.Put(w)
            added = True
        Next
        Return added
    End Function

    Private Function WorkspacePreview(incoming As List(Of Workspace)) As String
        Dim text As New StringBuilder()
        For Each w In incoming.Take(5)
            text.AppendLine(w.Name)
            For Each pair In {Tuple.Create("menu.left", w.Left), Tuple.Create("menu.right", w.Right)}
                text.AppendLine("  " & CommanderText.T(pair.Item1, LanguageCode).Replace("_", "") & ":")
                For Each entry As PanelTab In PanelState.FromJson(pair.Item2, 0).Tabs.Take(10)
                    text.AppendLine("    " & entry.Folder)
                Next
            Next
        Next
        If incoming.Count > 5 Then text.AppendLine("..")
        Return text.ToString()
    End Function

End Class
