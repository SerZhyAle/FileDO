Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Controls.Primitives

' Column view registry, 14 named owner views, menu, and M7 action wiring for CommanderWindow (FILEDO-1524).
Partial Public NotInheritable Class CommanderWindow

    Friend Property ColumnRegistry As ColumnProviderRegistry
    Friend Property ColumnViews As ColumnViewStore
    ' Test seam for headless Shift+F1 / Alt+K column menu inspection.
    Friend Property OnColumnMenuForTest As Action(Of ContextMenu)

    Private Sub InitColumns()
        ColumnRegistry = ColumnProviderRegistry.CreateDefault(AddressOf FileDoExe)
        ColumnViews = ColumnViewStore.Load(_store.SharedPart)
    End Sub

    Private Sub WirePanelColumns(host As PanelHost)
        host.View.List.ColumnRegistry = ColumnRegistry
        host.View.ColumnFiller = New ColumnValueFiller(ColumnRegistry)
        AddHandler host.CustomColumnViewChanged, AddressOf OnHostCustomColumnViewChanged
    End Sub

    Private Sub OnHostCustomColumnViewChanged(sender As Object, view As ColumnViewDef)
        If view Is Nothing OrElse ColumnViews Is Nothing Then Return
        ColumnViews.UpdateViewPreferences(view.Id, view.Widths, view.SortFieldId, view.SortDescending)
        ColumnViews.Save(_store.SharedPart)
        SaveShared()
    End Sub

    Private Sub AttachColumnActions()
        Attach("view.columns", Sub(c) HandleColumnViewAction(c))
        Attach("view.columnMenu", Sub(c) ShowColumnViewMenu(If(c.Host, ActiveHost)))
        Attach("view.comments", Sub(c) ToggleCommentsView(If(c.Host, ActiveHost)))
        Actions.Find("view.comments").IsChecked = Function() ActiveHost.IsColumnViewActive("comments")
    End Sub

    Friend Sub ApplyColumnView(host As PanelHost, viewId As String)
        If host Is Nothing OrElse ColumnViews Is Nothing Then Return
        Dim view = ColumnViews.FindById(viewId)
        If view Is Nothing Then Return
        host.SetCustomColumnView(view)
    End Sub

    Private Sub HandleColumnViewAction(c As ActionContext)
        Dim host = If(c.Host, ActiveHost)
        If host Is Nothing Then Return
        If c.TriggerChord IsNot Nothing AndAlso ColumnViews IsNot Nothing Then
            Dim view = ColumnViews.FindByShortcut(c.TriggerChord.Text)
            If view IsNot Nothing Then
                host.SetCustomColumnView(view)
                Return
            End If
        End If
        ShowColumnViewMenu(host)
    End Sub

    Friend Sub ToggleCommentsView(host As PanelHost)
        If host Is Nothing Then Return
        If host.IsColumnViewActive("comments") Then
            host.SetViewMode(PanelViewMode.Full)
        Else
            ApplyColumnView(host, "comments")
        End If
    End Sub

    Private Function MakeColumnViewItem(host As PanelHost, view As ColumnViewDef) As MenuItem
        Dim targetView = view
        Dim item As New MenuItem() With {
            .Header = targetView.DisplayName(LanguageCode).Replace("_", "__"),
            .InputGestureText = targetView.Shortcut,
            .IsCheckable = True,
            .IsChecked = host.IsColumnViewActive(targetView.Id),
            .Tag = targetView.Id
        }
        SetMenuIcon(item, MenuGlyphs.ForRole("col.view"))
        AddHandler item.Click, Sub() ApplyColumnView(host, targetView.Id)
        Return item
    End Function

    Friend Function BuildColumnViewMenu(host As PanelHost) As ContextMenu
        Dim menu As New ContextMenu()
        If host Is Nothing Then Return menu

        Dim briefItem As New MenuItem() With {
            .Header = CommanderText.T("view.brief", LanguageCode),
            .InputGestureText = Bindings.KeyText("view.brief"),
            .IsCheckable = True,
            .IsChecked = host.View.List.ViewMode = PanelViewMode.Brief,
            .Tag = "view.brief"
        }
        SetMenuIcon(briefItem, MenuGlyphs.ForAction("view.brief"))
        AddHandler briefItem.Click, Sub() host.SetViewMode(PanelViewMode.Brief)
        menu.Items.Add(briefItem)

        Dim fullItem As New MenuItem() With {
            .Header = CommanderText.T("view.full", LanguageCode),
            .InputGestureText = Bindings.KeyText("view.full"),
            .IsCheckable = True,
            .IsChecked = host.View.List.ViewMode = PanelViewMode.Full,
            .Tag = "view.full"
        }
        SetMenuIcon(fullItem, MenuGlyphs.ForAction("view.full"))
        AddHandler fullItem.Click, Sub() host.SetViewMode(PanelViewMode.Full)
        menu.Items.Add(fullItem)

        Dim thumbItem As New MenuItem() With {
            .Header = CommanderText.T("view.thumbnails", LanguageCode),
            .InputGestureText = Bindings.KeyText("view.thumbnails"),
            .IsCheckable = True,
            .IsChecked = host.View.List.ViewMode = PanelViewMode.Thumbnails,
            .Tag = "view.thumbnails"
        }
        SetMenuIcon(thumbItem, MenuGlyphs.ForAction("view.thumbnails"))
        AddHandler thumbItem.Click, Sub() host.SetViewMode(PanelViewMode.Thumbnails)
        menu.Items.Add(thumbItem)

        If ColumnViews IsNot Nothing Then
            Dim visible = ColumnViews.VisibleViews()
            If visible.Count > 0 Then
                menu.Items.Add(New Separator())
                For Each v In visible
                    menu.Items.Add(MakeColumnViewItem(host, v))
                Next
            End If

            Dim hidden = ColumnViews.HiddenViews()
            If hidden.Count > 0 Then
                menu.Items.Add(New Separator())
                Dim moreTitle = CommanderText.T("colmenu.more", LanguageCode)
                Dim moreGlyph = MenuGlyphs.ForRole("col.more")
                Dim moreItem As New MenuItem() With {.Header = moreTitle, .Tag = "colmenu.more"}
                SetMenuIcon(moreItem, moreGlyph)
                For Each v In hidden
                    moreItem.Items.Add(MakeColumnViewItem(host, v))
                Next
                MenuGrouping.EnsureSubmenuLimit(moreItem, LanguageCode, moreTitle, MenuItemBudget(), MenuIconFactory(moreGlyph))
                menu.Items.Add(moreItem)
            End If

            If host.View.List.IsCustomColumnsActive AndAlso host.View.List.ActiveColumnView IsNot Nothing Then
                menu.Items.Add(New Separator())
                Dim activeId = host.View.List.ActiveColumnView.Id
                Dim resetItem As New MenuItem() With {
                    .Header = CommanderText.T("colmenu.resetWidths", LanguageCode),
                    .Tag = "colmenu.resetWidths"
                }
                SetMenuIcon(resetItem, MenuGlyphs.ForRole("col.reset"))
                AddHandler resetItem.Click, Sub() ResetActiveColumnViewWidths(host, activeId)
                menu.Items.Add(resetItem)
            End If
        End If
        Return menu
    End Function

    Friend Sub SaveColumnViews()
        If ColumnViews Is Nothing Then Return
        ColumnViews.Save(_store.SharedPart)
        SaveShared()
        For Each host In New PanelHost() {LeftHost, RightHost}
            If host IsNot Nothing AndAlso host.View IsNot Nothing AndAlso host.View.List IsNot Nothing AndAlso
               host.View.List.IsCustomColumnsActive AndAlso host.View.List.ActiveColumnView IsNot Nothing Then
                Dim updated = ColumnViews.FindById(host.View.List.ActiveColumnView.Id)
                If updated IsNot Nothing Then host.SetCustomColumnView(updated)
            End If
        Next
    End Sub

    Friend Sub SetColumnViewVisible(viewId As String, visible As Boolean)
        If ColumnViews Is Nothing Then Return
        ColumnViews.SetVisible(viewId, visible)
        SaveColumnViews()
    End Sub

    Friend Sub ResetActiveColumnViewWidths(host As PanelHost, viewId As String)
        Dim view = ColumnViews?.FindById(viewId)
        If view Is Nothing Then Return
        view.Widths.Clear()
        view.SortFieldId = StandardColumnProvider.NameField
        view.SortDescending = False
        ColumnViews.UpdateViewPreferences(view.Id, view.Widths, view.SortFieldId, view.SortDescending)
        SaveColumnViews()
        If host IsNot Nothing AndAlso host IsNot LeftHost AndAlso host IsNot RightHost Then
            host.SetCustomColumnView(view)
        End If
    End Sub

    Friend Sub ShowColumnViewMenu(host As PanelHost)
        Dim targetHost = If(host, ActiveHost)
        If targetHost Is Nothing Then Return
        Dim menu = BuildColumnViewMenu(targetHost)
        If menu.Items.Count = 0 Then Return
        If OnColumnMenuForTest IsNot Nothing Then
            OnColumnMenuForTest.Invoke(menu)
            Return
        End If
        If targetHost.View IsNot Nothing AndAlso targetHost.View.List IsNot Nothing Then
            ShowAt(menu, targetHost.View.List, PlacementMode.Center)
        Else
            menu.IsOpen = True
        End If
    End Sub

    Private Sub CleanupColumnsOnClose()
        LeftHost?.View?.ColumnFiller?.Dispose()
        RightHost?.View?.ColumnFiller?.Dispose()
    End Sub

End Class
