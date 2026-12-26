Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Threading
Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' Settings > Look > Columns (FILEDO-1535): lists all named column views and their keys, toggles
' visibility of the 14 built-in views (folder sizes+dates and photo date-taken+size first), edits
' a view's name and columns, and resets remembered widths and sorting per view or for all views.
Public NotInheritable Class SettingsPageColumns

    Public Const PageId As String = "columns"

    ' All 14 built-in views in exact order 1..14 (folder sizes+dates and photo views first).
    Public Shared ReadOnly BuiltInViewIds As String() = {
        "folder-sizes", "photo-date-size", "music-tags", "video-info", "photo-exif",
        "pdf-info", "text-encoding", "ebooks", "crc-version", "hard-links",
        "dates", "links", "shortcut-targets", "comments"
    }

    Private Shared ReadOnly ColumnDelimiters As Char() = {","c, ";"c, " "c, ControlChars.Tab, ControlChars.Cr, ControlChars.Lf}

    Public Shared Function Build(context As SettingsContext) As PageContent
        Dim visibleRows As New List(Of SettingBase)()
        For Each viewId In BuiltInViewIds
            visibleRows.Add(VisibilityRow(context, viewId))
        Next
        Dim visibleGroup As New SettingGroup("columns-visible", CommanderText.T("grp.columns.visible")) With {
            .Description = CommanderText.T("grp.columns.visible.hint"),
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = visibleRows.ToArray()
        }
        Dim actionsGroup As New SettingGroup("columns-actions", CommanderText.T("grp.columns.actions")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ActionSetting("columns-reset-all", CommanderText.T("row.columns.resetAll")) With {
                    .Description = CommanderText.T("row.columns.resetAll.hint"),
                    .HelpAnchor = "columns-reset-all",
                    .Keywords = SettingsTexts.Words("kw.columnViews", "kw.columns"),
                    .Commands = {
                        New KitCommand("columns-reset-all", CommanderText.T("columns.cmd.resetAll"),
                                       Function(ctx)
                                           ResetAllWidthsAndSort(context.Window.Invoke())
                                           ctx.Session?.Notify(CommanderText.T("columns.resetAll.done"), Tone.Ok)
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function)
                    }
                }
            }
        }
        Return New ListPage With {.List = ViewList(context), .Above = {visibleGroup, actionsGroup}}
    End Function

    Private Shared Function VisibilityRow(context As SettingsContext, viewId As String) As SettingBase
        Dim targetId = viewId
        Dim w = context.Window.Invoke()
        Dim view = w.ColumnViews?.FindById(targetId)
        Dim shortcut = If(view?.Shortcut, "")
        Dim summary = ColumnsSummary(view, w.ColumnRegistry)
        Return New BoolSetting("colview-" & targetId, ViewDisplayName(w, targetId)) With {
            .Description = String.Format(CultureInfo.CurrentCulture, CommanderText.T("row.columns.view.hint"), shortcut, summary),
            .HelpAnchor = "colview-" & targetId,
            .Keywords = SettingsTexts.Words("kw.columnViews", "kw.columns"),
            .Read = Function() IsViewVisible(context.Window.Invoke(), targetId),
            .Write = Sub(v) SetViewVisible(context.Window.Invoke(), targetId, v),
            .DefaultValue = Function() DefaultVisibility(targetId)
        }
    End Function

    Private Shared Function ViewList(context As SettingsContext) As ListSpec(Of ColumnViewDef)
        Dim load As Func(Of CancellationToken, Task(Of IReadOnlyList(Of ColumnViewDef))) =
            Function(ct)
                Dim w = context.Window.Invoke()
                Dim list As IReadOnlyList(Of ColumnViewDef) =
                    If(w.ColumnViews Is Nothing, New List(Of ColumnViewDef)(), w.ColumnViews.Views.ToList())
                Return Task.FromResult(list)
            End Function
        Dim editCmd As New KitCommand("edit", CommanderText.T("columns.cmd.edit"),
                                      Async Function(ctx)
                                          If ctx.Session Is Nothing OrElse ctx.SelectedKeys.Count <> 1 Then Return
                                          Dim w = context.Window.Invoke()
                                          Dim current = w.ColumnViews?.FindById(ctx.SelectedKeys(0))
                                          If current Is Nothing Then Return
                                          Dim outcome = Await ctx.Session.ShowAsync(EditViewDialog(w, current, New DraftValues()))
                                          If outcome.IsAffirmative Then Await ctx.Session.RefreshAsync()
                                      End Function) With {.NeedsSelection = True, .SingleSelection = True}
        Dim resetWidthsCmd As New KitCommand("reset-widths", CommanderText.T("columns.cmd.resetView"),
                                             Function(ctx)
                                                 If ctx.SelectedKeys.Count <> 1 Then Return Task.CompletedTask
                                                 Dim w = context.Window.Invoke()
                                                 Dim id = ctx.SelectedKeys(0)
                                                 Dim name = ViewDisplayName(w, id)
                                                 If ResetViewWidthsAndSort(w, id) Then
                                                     ctx.Session?.Notify(String.Format(CultureInfo.CurrentCulture, CommanderText.T("columns.note.resetView"), name), Tone.Ok)
                                                 End If
                                                 Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                             End Function) With {.NeedsSelection = True, .SingleSelection = True}
        Dim resetDefaultCmd As New KitCommand("reset-default", CommanderText.T("columns.cmd.resetDefaults"),
                                              Function(ctx)
                                                  If ctx.SelectedKeys.Count <> 1 Then Return Task.CompletedTask
                                                  Dim w = context.Window.Invoke()
                                                  Dim id = ctx.SelectedKeys(0)
                                                  Dim name = ViewDisplayName(w, id)
                                                  If ResetViewToDefault(w, id) Then
                                                      ctx.Session?.Notify(String.Format(CultureInfo.CurrentCulture, CommanderText.T("columns.note.resetDefaults"), name), Tone.Ok)
                                                  End If
                                                  Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                              End Function) With {.NeedsSelection = True, .SingleSelection = True}
        Return New ListSpec(Of ColumnViewDef)("column-views", Function(v) v.Id, load) With {
            .Columns = {
                New ListColumn(Of ColumnViewDef)("view", CommanderText.T("columns.col.view"), Function(v) v.DisplayName()) With {.Required = True, .Weight = 2, .MinWidth = 140},
                New ListColumn(Of ColumnViewDef)("key", CommanderText.T("columns.col.key"), Function(v) v.Shortcut) With {.Required = True, .Weight = 1, .MinWidth = 80, .LtrValue = True},
                New ListColumn(Of ColumnViewDef)("columns", CommanderText.T("columns.col.columns"), Function(v) ColumnsSummary(v, context.Window.Invoke().ColumnRegistry)) With {.Required = True, .Weight = 3, .MinWidth = 180}
            },
            .Checked = Function(v) v.Visible,
            .SetChecked = Sub(v, shown) SetViewVisible(context.Window.Invoke(), v.Id, shown),
            .CheckCaption = CommanderText.T("columns.col.shown"),
            .Unsorted = Sub()
                        End Sub,
            .FilterText = Function(v) v.DisplayName() & " " & v.Shortcut & " " & ColumnsSummary(v, context.Window.Invoke().ColumnRegistry),
            .Filter = True,
            .Commands = {editCmd, resetWidthsCmd, resetDefaultCmd},
            .DefaultCommand = "edit"
        }
    End Function

    Friend Shared Function EditViewDialog(window As CommanderWindow, view As ColumnViewDef, draft As DraftValues) As EditorDialog
        Dim rows As New List(Of SettingBase) From {
            New TextSetting("name", CommanderText.T("columns.field.name")) With {
                .HelpAnchor = "columns-edit",
                .Read = Function() view.DisplayName(),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() DefaultViewName(view)
            },
            New TextSetting("columns", CommanderText.T("columns.field.columns")) With {
                .Description = CommanderText.T("columns.field.columns.hint"),
                .HelpAnchor = "columns-edit",
                .Read = Function() FieldIdsText(view),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() DefaultFieldIdsText(view)
            },
            New InfoSetting("available", CommanderText.T("columns.field.available")) With {
                .HelpAnchor = "columns-edit",
                .Value = Function() AvailableFieldsText(window.ColumnRegistry)
            },
            New BoolSetting("visible", CommanderText.T("columns.field.visible")) With {
                .HelpAnchor = "columns-edit",
                .Read = Function() view.Visible,
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() DefaultVisibility(view.Id)
            }
        }
        Dim save As Func(Of DraftValues, CancellationToken, Task(Of DraftResult)) =
            Function(values, ct)
                Dim problemField As String = Nothing
                Dim problem = SaveViewColumns(window, view.Id, values.Get(Of String)("name"),
                                              values.Get(Of String)("columns"), values.Get(Of Boolean)("visible"),
                                              problemField)
                If problem IsNot Nothing Then Return Task.FromResult(DraftResult.Refused(problemField, problem))
                Return Task.FromResult(DraftResult.Applied)
            End Function
        Dim title = String.Format(CultureInfo.CurrentCulture, CommanderText.T("columns.dlg.title"), view.DisplayName())
        Dim body As New SettingGroup("body", "") With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = rows.ToArray()
        }
        Return New EditorDialog("column-view-edit", title, {body}, save) With {
            .SaveCaption = CommanderText.T("ucmd.dlg.save"),
            .Draft = draft
        }
    End Function

    Friend Shared Function DefaultVisibility(viewId As String) As Boolean
        Return String.Equals(viewId, "folder-sizes", StringComparison.OrdinalIgnoreCase) OrElse
               String.Equals(viewId, "photo-date-size", StringComparison.OrdinalIgnoreCase)
    End Function

    Friend Shared Function IsViewVisible(window As CommanderWindow, viewId As String) As Boolean
        Dim view = window?.ColumnViews?.FindById(viewId)
        Return If(view IsNot Nothing, view.Visible, DefaultVisibility(viewId))
    End Function

    Friend Shared Sub SetViewVisible(window As CommanderWindow, viewId As String, visible As Boolean)
        If window Is Nothing Then Return
        window.SetColumnViewVisible(viewId, visible)
    End Sub

    Friend Shared Function ViewDisplayName(window As CommanderWindow, viewId As String) As String
        Dim view = window?.ColumnViews?.FindById(viewId)
        If view IsNot Nothing Then Return view.DisplayName()
        Dim def = ColumnViewStore.DefaultViews().FirstOrDefault(Function(d) String.Equals(d.Id, viewId, StringComparison.OrdinalIgnoreCase))
        Return If(def IsNot Nothing, def.DisplayName(), viewId)
    End Function

    Friend Shared Function ColumnsSummary(view As ColumnViewDef, registry As ColumnProviderRegistry) As String
        If view Is Nothing OrElse view.Columns.Count = 0 Then Return ""
        Return String.Join(", ", view.Columns.Select(Function(c) c.DisplayHeader(registry)))
    End Function

    Friend Shared Function FieldIdsText(view As ColumnViewDef) As String
        If view Is Nothing OrElse view.Columns.Count = 0 Then Return ""
        Return String.Join(" ", view.Columns.Select(Function(c) c.FieldId))
    End Function

    Private Shared Function DefaultViewName(view As ColumnViewDef) As String
        Dim def = ColumnViewStore.DefaultViews().FirstOrDefault(Function(d) String.Equals(d.Id, view.Id, StringComparison.OrdinalIgnoreCase))
        If def IsNot Nothing Then Return def.DisplayName()
        Return view.DisplayName()
    End Function

    Private Shared Function DefaultFieldIdsText(view As ColumnViewDef) As String
        Dim def = ColumnViewStore.DefaultViews().FirstOrDefault(Function(d) String.Equals(d.Id, view.Id, StringComparison.OrdinalIgnoreCase))
        If def IsNot Nothing Then Return FieldIdsText(def)
        Return FieldIdsText(view)
    End Function

    Friend Shared Function AvailableFieldsText(registry As ColumnProviderRegistry) As String
        Dim ids As New List(Of String)()
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        If registry IsNot Nothing Then
            For Each f In registry.AllFields()
                If seen.Add(f.Id) Then ids.Add(f.Id)
            Next
        End If
        For Each def In ColumnViewStore.DefaultViews()
            For Each c In def.Columns
                If seen.Add(c.FieldId) Then ids.Add(c.FieldId)
            Next
        Next
        ids.Sort(StringComparer.OrdinalIgnoreCase)
        Return String.Join(", ", ids)
    End Function

    Friend Shared Function SaveViewColumns(window As CommanderWindow, viewId As String, nameText As String,
                                           columnsText As String, visible As Boolean, ByRef field As String) As String
        field = Nothing
        Dim view = window?.ColumnViews?.FindById(viewId)
        If view Is Nothing Then Return CommanderText.T("columns.err.empty")
        Dim rawTokens = If(columnsText, "").Split(ColumnDelimiters, StringSplitOptions.RemoveEmptyEntries)
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim orderedIds As New List(Of String)()
        For Each tok In rawTokens
            Dim id = tok.Trim()
            If id.Length > 0 AndAlso seen.Add(id) Then orderedIds.Add(id)
        Next
        If orderedIds.Count = 0 Then
            field = "columns"
            Return CommanderText.T("columns.err.empty")
        End If

        ' Accept active registry fields, current view fields, and fields declared in built-in defaults
        ' so editing a view while a starter add-on is temporarily disabled does not fail validation.
        Dim existingSpecs As New Dictionary(Of String, ColumnSpec)(StringComparer.OrdinalIgnoreCase)
        For Each c In view.Columns
            If Not existingSpecs.ContainsKey(c.FieldId) Then existingSpecs(c.FieldId) = c
        Next
        Dim defaultSpecs As New Dictionary(Of String, ColumnSpec)(StringComparer.OrdinalIgnoreCase)
        For Each def In ColumnViewStore.DefaultViews()
            For Each c In def.Columns
                If Not defaultSpecs.ContainsKey(c.FieldId) Then defaultSpecs(c.FieldId) = c
            Next
        Next

        Dim newColumns As New List(Of ColumnSpec)(orderedIds.Count)
        For Each id In orderedIds
            Dim existingSpec As ColumnSpec = Nothing
            Dim defaultSpec As ColumnSpec = Nothing
            Dim regField = window.ColumnRegistry?.FindField(id)
            existingSpecs.TryGetValue(id, existingSpec)
            defaultSpecs.TryGetValue(id, defaultSpec)
            If regField Is Nothing AndAlso existingSpec Is Nothing AndAlso defaultSpec Is Nothing Then
                field = "columns"
                Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("columns.err.unknown"), id)
            End If
            If existingSpec IsNot Nothing Then
                newColumns.Add(existingSpec.Clone())
            ElseIf defaultSpec IsNot Nothing Then
                newColumns.Add(defaultSpec.Clone())
            Else
                newColumns.Add(New ColumnSpec(regField.Id, regField.HeaderKey, regField.Align, regField.DefaultWidthDips, regField.HeaderText))
            End If
        Next

        Dim cleanName = If(nameText, "").Trim()
        Dim builtInName = ""
        If view.IsBuiltIn AndAlso Not String.IsNullOrEmpty(view.NameKey) Then
            Dim translated = CommanderText.T(view.NameKey)
            If translated <> view.NameKey Then builtInName = translated
        End If
        If cleanName.Length = 0 OrElse (builtInName.Length > 0 AndAlso String.Equals(cleanName, builtInName, StringComparison.Ordinal)) Then
            view.CustomName = ""
        Else
            view.CustomName = cleanName
        End If
        view.Columns = newColumns
        view.Visible = visible
        window.SaveColumnViews()
        Return Nothing
    End Function

    Friend Shared Function ResetViewWidthsAndSort(window As CommanderWindow, viewId As String) As Boolean
        Dim view = window?.ColumnViews?.FindById(viewId)
        If view Is Nothing Then Return False
        view.Widths.Clear()
        view.SortFieldId = StandardColumnProvider.NameField
        view.SortDescending = False
        window.ColumnViews.UpdateViewPreferences(view.Id, view.Widths, view.SortFieldId, view.SortDescending)
        window.SaveColumnViews()
        Return True
    End Function

    Friend Shared Function ResetAllWidthsAndSort(window As CommanderWindow) As Integer
        If window?.ColumnViews Is Nothing Then Return 0
        Dim count = 0
        For Each view In window.ColumnViews.Views
            view.Widths.Clear()
            view.SortFieldId = StandardColumnProvider.NameField
            view.SortDescending = False
            count += 1
        Next
        window.SaveColumnViews()
        Return count
    End Function

    Friend Shared Function ResetViewToDefault(window As CommanderWindow, viewId As String) As Boolean
        Dim view = window?.ColumnViews?.FindById(viewId)
        If view Is Nothing OrElse Not view.IsBuiltIn Then Return False
        window.ColumnViews.ResetView(viewId)
        window.SaveColumnViews()
        Return True
    End Function

End Class
