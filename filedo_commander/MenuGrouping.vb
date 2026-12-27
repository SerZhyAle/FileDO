Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections
Imports System.Globalization
Imports System.Windows.Automation
Imports System.Windows.Controls

' Shared adaptive menu grouping helpers (FILEDO-0695, FILEDO-1594):
' Any menu (or submenu) exceeding maxItems (default MaxFlatItems = 9) presents those entries in
' grouped levels so each resulting level stays within maxItems; menus within maxItems stay flat.
Friend Module MenuGrouping

    Public Const MaxFlatItems As Integer = 9
    ' Tag on synthetic group submenus so RefreshMenu refreshes children and hides empty groups.
    Public Const GroupTag As String = "menu.group"
    ' Tag on informational disabled headings/placeholders (excluded from selectable count).
    Public Const HeadingTag As String = "menu.heading"

    ' True for actionable entries and submenus; excludes separators, collapsed items, and static
    ' disabled headings/placeholders. Temporarily disabled CommanderActions still count as entries.
    Public Function IsSelectable(item As Object) As Boolean
        Dim mi = TryCast(item, MenuItem)
        If mi Is Nothing Then Return False
        If mi.Visibility = Visibility.Collapsed Then Return False
        If HeadingTag.Equals(mi.Tag) Then Return False
        If Not mi.IsEnabled AndAlso Not TypeOf mi.Tag Is CommanderAction AndAlso Not mi.HasItems Then Return False
        Return True
    End Function

    Public Function CountSelectable(items As IEnumerable) As Integer
        If items Is Nothing Then Return 0
        Dim n = 0
        For Each entry In items
            If IsSelectable(entry) Then n += 1
        Next
        Return n
    End Function

    Public Function MakeGroup(header As String, children As IEnumerable(Of Control), Optional tag As Object = Nothing,
                              Optional iconFactory As Func(Of MenuItem, Object) = Nothing) As MenuItem
        Dim group As New MenuItem() With {
            .Header = header.Replace("_", "__"),
            .Tag = If(tag, CObj(GroupTag))
        }
        If iconFactory IsNot Nothing Then group.Icon = iconFactory(group)
        AutomationProperties.SetName(group, header)
        If children IsNot Nothing Then
            For Each child In children
                group.Items.Add(child)
            Next
        End If
        Return group
    End Function

    Public Function RangeLabel(lang As String, prefix As String, firstIndex As Integer, lastIndex As Integer) As String
        If String.IsNullOrEmpty(prefix) Then
            Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("menu.group.plainRange", lang), firstIndex, lastIndex)
        End If
        Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("menu.group.itemsRange", lang), prefix, firstIndex, lastIndex)
    End Function

    ' Returns items flat in original order; anonymous numbered (1-N) buckets are no longer created.
    ' Signatures stay intact for callers; overflowing menus scroll via ScrollViewer in MenuStyle.
    Public Function PartitionItems(items As IList(Of MenuItem), lang As String,
                                   Optional labelPrefix As String = Nothing,
                                   Optional maxItems As Integer = MaxFlatItems,
                                   Optional groupIconFactory As Func(Of MenuItem, Object) = Nothing) As List(Of MenuItem)
        Dim result As New List(Of MenuItem)()
        If items Is Nothing OrElse items.Count = 0 Then Return result
        result.AddRange(items)
        Return result
    End Function

    Public Sub AddPartitioned(target As ItemCollection, items As IList(Of MenuItem), lang As String,
                              Optional labelPrefix As String = Nothing,
                              Optional maxItems As Integer = MaxFlatItems,
                              Optional groupIconFactory As Func(Of MenuItem, Object) = Nothing)
        For Each entry In PartitionItems(items, lang, labelPrefix, maxItems, groupIconFactory)
            target.Add(entry)
        Next
    End Sub

    ' Appends leading controls, dynamic primary items, and fixed tail controls directly in order
    ' without wrapping them in anonymous numbered range submenus.
    Public Sub AppendWithTail(target As ItemCollection,
                              primary As IList(Of MenuItem),
                              tail As IList(Of Control),
                              lang As String,
                              primaryGroupTitle As String,
                              Optional keepLeadingControls As IList(Of Control) = Nothing,
                              Optional maxItems As Integer = MaxFlatItems,
                              Optional groupIconFactory As Func(Of MenuItem, Object) = Nothing)
        If keepLeadingControls IsNot Nothing Then
            For Each lead In keepLeadingControls
                target.Add(lead)
            Next
        End If
        If primary IsNot Nothing Then
            For Each mi In primary
                target.Add(mi)
            Next
        End If
        If tail IsNot Nothing Then
            For Each c In tail
                target.Add(c)
            Next
        End If
    End Sub

    ' Preserves submenu items and separators verbatim; anonymous numbered (1-N) chunking is disabled.
    Public Sub EnsureSubmenuLimit(owner As MenuItem, lang As String,
                                  Optional labelPrefix As String = Nothing,
                                  Optional maxItems As Integer = MaxFlatItems,
                                  Optional groupIconFactory As Func(Of MenuItem, Object) = Nothing)
        Return
    End Sub

    ' Removes leading, trailing, and consecutive separators inside a menu level.
    Public Sub CleanSeparators(items As ItemCollection)
        Dim lastWasSep = True
        Dim lastSep As Separator = Nothing
        For Each child In items.OfType(Of Control)()
            Dim sep = TryCast(child, Separator)
            If sep IsNot Nothing Then
                sep.Visibility = If(lastWasSep, Visibility.Collapsed, Visibility.Visible)
                If Not lastWasSep Then lastSep = sep
                lastWasSep = True
            ElseIf child.Visibility = Visibility.Visible Then
                lastWasSep = False
            End If
        Next
        If lastWasSep AndAlso lastSep IsNot Nothing Then lastSep.Visibility = Visibility.Collapsed
    End Sub

    ' Collects all selectable leaf MenuItems (depth-first) and records any level that violates <= maxItems.
    Public Sub AuditLevels(items As IEnumerable, path As String,
                           violations As List(Of String), leaves As List(Of MenuItem),
                           Optional maxItems As Integer = MaxFlatItems)
        If items Is Nothing Then Return
        Dim limit = Math.Max(2, maxItems)
        Dim direct = CountSelectable(items)
        If direct > limit Then
            violations.Add(String.Format(CultureInfo.InvariantCulture, "{0}: {1} selectable items (max {2})", path, direct, limit))
        End If
        For Each entry In items
            Dim mi = TryCast(entry, MenuItem)
            If mi Is Nothing OrElse mi.Visibility = Visibility.Collapsed Then Continue For
            If Not IsSelectable(mi) Then Continue For
            If mi.HasItems Then
                Dim name = If(TryCast(mi.Header, String), AutomationProperties.GetName(mi))
                If String.IsNullOrEmpty(name) Then name = If(mi.Tag?.ToString(), "?")
                AuditLevels(mi.Items, path & " > " & name, violations, leaves, limit)
            Else
                leaves.Add(mi)
            End If
        Next
    End Sub

End Module
