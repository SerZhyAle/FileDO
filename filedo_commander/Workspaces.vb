Option Strict On
Option Explicit On
Option Infer On

Imports System.Text.Json.Nodes

' FILEDO-1072: named panel workspaces - both panels' tabs under a task name. Kept in the shared
' settings file (the same names on every PC of the owner). Each side is stored in the panel file's
' own shape (tabs, activeTab and, when the view is kept, view and sort), so PanelState reads it.
Public NotInheritable Class Workspace
    Public Property Name As String = ""
    Public Property Left As New JsonObject()
    Public Property Right As New JsonObject()

    Private Shared ReadOnly TabKeys As String() = {"tabs", "activeTab"}
    Private Shared ReadOnly ViewKeys As String() = {"view", "sort", "sortDescending"}

    Private Shared Function Side(source As JsonObject, withView As Boolean) As JsonObject
        Dim o As New JsonObject()
        If source Is Nothing Then Return o
        For Each key In If(withView, TabKeys.Concat(ViewKeys), TabKeys)
            Dim node As JsonNode = Nothing
            If source.TryGetPropertyValue(key, node) AndAlso node IsNot Nothing Then o(key) = node.DeepClone()
        Next
        Return o
    End Function

    Public Shared Function Capture(name As String, left As PanelState, right As PanelState, withView As Boolean) As Workspace
        Return New Workspace() With {.Name = If(name, "").Trim(), .Left = Side(left.ToJson(), withView), .Right = Side(right.ToJson(), withView)}
    End Function

    Public Shared Function HasView(side_ As JsonObject) As Boolean
        Return side_ IsNot Nothing AndAlso side_.ContainsKey("view")
    End Function

    Public Function ToJson() As JsonObject
        Return New JsonObject() From {{"name", Name}, {"left", Left.DeepClone()}, {"right", Right.DeepClone()}}
    End Function

    Public Shared Function FromJson(node As JsonNode) As Workspace
        Dim o = TryCast(node, JsonObject)
        Dim name = PanelTab.JsonText(o, "name")
        If String.IsNullOrWhiteSpace(name) Then Return Nothing
        Dim leftNode As JsonNode = Nothing
        Dim rightNode As JsonNode = Nothing
        o.TryGetPropertyValue("left", leftNode)
        o.TryGetPropertyValue("right", rightNode)
        Return New Workspace() With {.Name = name.Trim(), .Left = Side(TryCast(leftNode, JsonObject), True),
                                     .Right = Side(TryCast(rightNode, JsonObject), True)}
    End Function
End Class

Public NotInheritable Class WorkspaceList
    Public Const Setting As String = "workspaces"

    Public ReadOnly Property Items As New List(Of Workspace)()

    Public Function IndexOf(name As String) As Integer
        Dim wanted = If(name, "").Trim()
        Return Items.FindIndex(Function(w) String.Equals(w.Name, wanted, StringComparison.CurrentCultureIgnoreCase))
    End Function

    ' Adds the workspace, or puts it in place of the one with the same name.
    Public Sub Put(workspace As Workspace)
        Dim index = IndexOf(workspace.Name)
        If index < 0 Then Items.Add(workspace) Else Items(index) = workspace
    End Sub

    ' False for an empty name or a name another workspace has.
    Public Function Rename(index As Integer, name As String) As Boolean
        If index < 0 OrElse index >= Items.Count OrElse String.IsNullOrWhiteSpace(name) Then Return False
        Dim other = IndexOf(name)
        If other >= 0 AndAlso other <> index Then Return False
        Items(index).Name = name.Trim()
        Return True
    End Function

    Public Function Move(index As Integer, delta As Integer) As Boolean
        Dim target = index + delta
        If index < 0 OrElse index >= Items.Count OrElse target < 0 OrElse target >= Items.Count Then Return False
        Dim item = Items(index)
        Items.RemoveAt(index)
        Items.Insert(target, item)
        Return True
    End Function

    Public Function ToJson() As JsonArray
        Dim a As New JsonArray()
        For Each w In Items
            a.Add(w.ToJson())
        Next
        Return a
    End Function

    Public Shared Function FromJson(node As JsonNode) As WorkspaceList
        Dim list As New WorkspaceList()
        Dim a = TryCast(node, JsonArray)
        If a Is Nothing Then Return list
        For Each item In a
            Dim w = Workspace.FromJson(item)
            If w IsNot Nothing Then list.Put(w)
        Next
        Return list
    End Function

    Public Shared Function Read(file As SettingsStore.SettingsFile) As WorkspaceList
        Return FromJson(file.GetNode(Setting))
    End Function

    Public Sub Write(file As SettingsStore.SettingsFile)
        file.SetNode(Setting, ToJson())
    End Sub

    ' A Total Commander saved tab file: [activetabs] goes to the left panel, [inactivetabs] to the
    ' right one. Preserves locked tab flags, custom captions, and view/sort state when present.
    ' The file is only read. Nothing when it holds no tabs.
    Public Shared Function FromTcTabs(ini As TcIni, name As String) As Workspace
        If ini Is Nothing Then Return Nothing
        Dim leftHasView = False
        Dim rightHasView = False
        Dim left = TcSide(ini.Lines("activetabs"), leftHasView)
        Dim right = TcSide(ini.Lines("inactivetabs"), rightHasView)
        If left.Tabs.Count = 0 AndAlso right.Tabs.Count = 0 Then Return Nothing
        Return Workspace.Capture(name, left, right, leftHasView OrElse rightHasView)
    End Function

    Private Shared Function TcSide(lines As List(Of KeyValuePair(Of String, String)), ByRef hasViewOrSort As Boolean) As PanelState
        hasViewOrSort = False
        Dim paths As New SortedDictionary(Of Integer, String)()
        Dim captions As New Dictionary(Of Integer, String)()
        Dim options As New Dictionary(Of Integer, String)()
        Dim active = 0
        Dim activeLocked = False
        Dim activeCaption = ""
        For Each p In lines
            Dim n As Integer
            If p.Key.EndsWith("_path", StringComparison.OrdinalIgnoreCase) AndAlso
               Integer.TryParse(p.Key.Substring(0, p.Key.Length - 5), n) Then
                Dim folder = p.Value.Trim()
                If folder.EndsWith("*.*", StringComparison.Ordinal) Then folder = folder.Substring(0, folder.Length - 3)
                Dim full As String = Nothing
                If folder.Length > 0 Then paths(n) = If(PanelPath.TryNormalize(folder, full), full, folder)
            ElseIf p.Key.EndsWith("_caption", StringComparison.OrdinalIgnoreCase) AndAlso
                   Integer.TryParse(p.Key.Substring(0, p.Key.Length - 8), n) Then
                captions(n) = p.Value.Trim()
            ElseIf p.Key.EndsWith("_options", StringComparison.OrdinalIgnoreCase) AndAlso
                   Integer.TryParse(p.Key.Substring(0, p.Key.Length - 8), n) Then
                options(n) = p.Value.Trim()
            ElseIf String.Equals(p.Key, "activetab", StringComparison.OrdinalIgnoreCase) AndAlso Integer.TryParse(p.Value, n) Then
                active = n
            ElseIf String.Equals(p.Key, "activelocked", StringComparison.OrdinalIgnoreCase) AndAlso Integer.TryParse(p.Value, n) Then
                activeLocked = (n > 0)
            ElseIf String.Equals(p.Key, "activecaption", StringComparison.OrdinalIgnoreCase) Then
                activeCaption = p.Value.Trim()
            End If
        Next
        Dim state As New PanelState()
        Dim idx = 0
        For Each kv In paths
            Dim opt As String = Nothing
            options.TryGetValue(kv.Key, opt)
            Dim locked = False
            Dim vm As PanelViewMode? = Nothing
            Dim sortCol As PanelColumn? = Nothing
            Dim sortDesc As Boolean? = Nothing
            TcReader.ParseTabOptions(opt, locked, vm, sortCol, sortDesc)
            Dim cap As String = Nothing
            captions.TryGetValue(kv.Key, cap)
            If idx = active Then
                If activeLocked Then locked = True
                If activeCaption.Length > 0 Then cap = activeCaption
            End If
            state.Tabs.Add(New PanelTab(kv.Value, locked, cap))
            idx += 1
        Next
        state.ActiveTab = Math.Max(0, Math.Min(state.Tabs.Count - 1, active))
        If state.Tabs.Count > 0 Then
            Dim keys = paths.Keys.ToList()
            Dim activeKey = keys(state.ActiveTab)
            Dim activeOpt As String = Nothing
            If options.TryGetValue(activeKey, activeOpt) Then
                Dim ignoredLocked = False
                Dim vm As PanelViewMode? = Nothing
                Dim sortCol As PanelColumn? = Nothing
                Dim sortDesc As Boolean? = Nothing
                TcReader.ParseTabOptions(activeOpt, ignoredLocked, vm, sortCol, sortDesc)
                If vm.HasValue Then
                    state.ViewMode = vm.Value
                    hasViewOrSort = True
                End If
                If sortCol.HasValue Then
                    state.SortColumn = sortCol.Value
                    hasViewOrSort = True
                End If
                If sortDesc.HasValue Then
                    state.SortDescending = sortDesc.Value
                    hasViewOrSort = True
                End If
            End If
        End If
        Return state
    End Function
End Class
