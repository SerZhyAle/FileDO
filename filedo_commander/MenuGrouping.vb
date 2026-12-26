Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections
Imports System.Globalization
Imports System.Windows.Automation
Imports System.Windows.Controls

' Shared two-level menu grouping helpers (FILEDO-0695):
' Any menu (or submenu) with 10 or more selectable entries presents those entries in
' first-level groups and second-level commands so each resulting level has fewer than
' 10 selectable entries; menus with fewer than 10 selectable entries retain their flat structure.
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

    Public Function MakeGroup(header As String, children As IEnumerable(Of Control), Optional tag As Object = Nothing) As MenuItem
        Dim group As New MenuItem() With {
            .Header = header.Replace("_", "__"),
            .Tag = If(tag, CObj(GroupTag))
        }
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

    ' Stably partitions an ordered list of MenuItems into groups of at most maxPerGroup entries
    ' whenever items.Count > maxPerGroup. Preserves original item order, tags, and Click handlers.
    Public Function PartitionItems(items As IList(Of MenuItem), lang As String,
                                   Optional labelPrefix As String = Nothing,
                                   Optional maxPerGroup As Integer = MaxFlatItems) As List(Of MenuItem)
        Dim result As New List(Of MenuItem)()
        If items Is Nothing OrElse items.Count = 0 Then Return result
        Dim limit = Math.Max(2, maxPerGroup)
        If items.Count <= limit Then
            result.AddRange(items)
            Return result
        End If
        Dim groups As New List(Of MenuItem)()
        Dim start = 0
        While start < items.Count
            Dim count = Math.Min(limit, items.Count - start)
            Dim slice As New List(Of Control)(count)
            For i = start To start + count - 1
                slice.Add(items(i))
            Next
            Dim label = RangeLabel(lang, labelPrefix, start + 1, start + count)
            groups.Add(MakeGroup(label, slice))
            start += count
        End While
        If groups.Count > limit Then
            Return PartitionItems(groups, lang, labelPrefix, limit)
        End If
        Return groups
    End Function

    Public Sub AddPartitioned(target As ItemCollection, items As IList(Of MenuItem), lang As String,
                              Optional labelPrefix As String = Nothing,
                              Optional maxPerGroup As Integer = MaxFlatItems)
        For Each entry In PartitionItems(items, lang, labelPrefix, maxPerGroup)
            target.Add(entry)
        Next
    End Sub

    ' Appends dynamic primary items followed by fixed tail controls (separators + fixed actions).
    ' When total selectable entries <= MaxFlatItems, appends primary and tail flat unchanged.
    ' When total >= 10, groups/partitions primary so both root and child levels stay < 10.
    Public Sub AppendWithTail(target As ItemCollection,
                              primary As IList(Of MenuItem),
                              tail As IList(Of Control),
                              lang As String,
                              primaryGroupTitle As String,
                              Optional keepLeadingControls As IList(Of Control) = Nothing)
        If keepLeadingControls IsNot Nothing Then
            For Each lead In keepLeadingControls
                target.Add(lead)
            Next
        End If
        Dim leadCount = CountSelectable(keepLeadingControls)
        Dim tailCount = CountSelectable(tail)
        Dim primaryCount = CountSelectable(primary)
        Dim total = leadCount + primaryCount + tailCount

        If total <= MaxFlatItems Then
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
            Return
        End If

        Dim budget = MaxFlatItems - leadCount - tailCount
        If primary IsNot Nothing AndAlso primary.Count > 0 Then
            If primary.Count <= MaxFlatItems AndAlso budget >= 1 Then
                target.Add(MakeGroup(primaryGroupTitle, primary.Cast(Of Control)()))
            Else
                Dim buckets = PartitionItems(primary, lang, primaryGroupTitle, MaxFlatItems)
                If buckets.Count <= budget Then
                    For Each b In buckets
                        target.Add(b)
                    Next
                Else
                    target.Add(MakeGroup(primaryGroupTitle, PartitionItems(buckets, lang, primaryGroupTitle, MaxFlatItems).Cast(Of Control)()))
                End If
            End If
        End If
        If tail IsNot Nothing Then
            For Each c In tail
                target.Add(c)
            Next
        End If
    End Sub

    ' Ensures a single MenuItem's direct children stay below 10 selectable items.
    ' Leaves menus with < 10 selectable items completely untouched (preserving separators/order).
    Public Sub EnsureSubmenuLimit(owner As MenuItem, lang As String, Optional labelPrefix As String = Nothing)
        If owner Is Nothing OrElse CountSelectable(owner.Items) <= MaxFlatItems Then Return
        Dim leading As New List(Of Control)()
        Dim selectable As New List(Of MenuItem)()
        For Each obj In owner.Items
            Dim ctrl = TryCast(obj, Control)
            If ctrl Is Nothing Then Continue For
            If TypeOf ctrl Is Separator Then Continue For
            If IsSelectable(ctrl) Then
                selectable.Add(DirectCast(ctrl, MenuItem))
            ElseIf selectable.Count = 0 Then
                leading.Add(ctrl)
            End If
        Next
        owner.Items.Clear()
        For Each lead In leading
            owner.Items.Add(lead)
        Next
        AddPartitioned(owner.Items, selectable, lang, labelPrefix, MaxFlatItems)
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

    ' Collects all selectable leaf MenuItems (depth-first) and records any level that violates <= MaxFlatItems.
    Public Sub AuditLevels(items As IEnumerable, path As String,
                           violations As List(Of String), leaves As List(Of MenuItem))
        If items Is Nothing Then Return
        Dim direct = CountSelectable(items)
        If direct > MaxFlatItems Then
            violations.Add(String.Format(CultureInfo.InvariantCulture, "{0}: {1} selectable items (max {2})", path, direct, MaxFlatItems))
        End If
        For Each entry In items
            Dim mi = TryCast(entry, MenuItem)
            If mi Is Nothing OrElse mi.Visibility = Visibility.Collapsed Then Continue For
            If Not IsSelectable(mi) Then Continue For
            If mi.HasItems Then
                Dim name = If(TryCast(mi.Header, String), AutomationProperties.GetName(mi))
                If String.IsNullOrEmpty(name) Then name = If(mi.Tag?.ToString(), "?")
                AuditLevels(mi.Items, path & " > " & name, violations, leaves)
            Else
                leaves.Add(mi)
            End If
        Next
    End Sub

End Module
