Option Strict On
Option Explicit On
Option Infer On

Imports System.Text.Json.Nodes

' The hotlist (FILEDO-0401): folders the owner goes to often, opened with Ctrl+D. Entries, sub-menus
' and separators; each entry may carry a key letter. Kept in the shared settings file (the same list on
' every PC of the owner) as a readable tree. The editor works on a flat list where each line has a
' level: a line one level deeper than a sub-menu line above it is inside that sub-menu.
Public Enum HotlistKind
    Entry = 0
    SubMenu = 1
    Separator = 2
End Enum

Public NotInheritable Class HotlistLine
    Public Property Kind As HotlistKind
    Public Property Title As String = ""
    Public Property Folder As String = ""
    ' One letter or digit, or empty.
    Public Property KeyLetter As String = ""
    Public Property Level As Integer
    ' FILEDO-0467: read from Total Commander's directory menu; the lists mark it.
    Public Property FromTc As Boolean

    Public Function Clone() As HotlistLine
        Return New HotlistLine() With {.Kind = Kind, .Title = Title, .Folder = Folder, .KeyLetter = KeyLetter, .Level = Level, .FromTc = FromTc}
    End Function

    ' The folder with environment names (%USERPROFILE%) filled in.
    Public Function ExpandedFolder() As String
        If String.IsNullOrWhiteSpace(Folder) Then Return ""
        Return Environment.ExpandEnvironmentVariables(Folder.Trim())
    End Function

    Public Shared Function CleanKey(value As String) As String
        If String.IsNullOrEmpty(value) Then Return ""
        For Each ch In value
            If Char.IsLetterOrDigit(ch) Then Return Char.ToUpperInvariant(ch).ToString()
        Next
        Return ""
    End Function
End Class

Public NotInheritable Class Hotlist
    Public Const SettingName As String = "hotlist"
    Public Const MaxDepth As Integer = 4

    Public ReadOnly Property Lines As New List(Of HotlistLine)()

    Public Function Clone() As Hotlist
        Dim h As New Hotlist()
        For Each l In Lines
            h.Lines.Add(l.Clone())
        Next
        Return h
    End Function

    ' Adds a folder at the end of the top level, titled by its last part; no duplicate at the top level.
    Public Function AddFolder(folder As String) As HotlistLine
        Dim existing = Lines.FirstOrDefault(Function(l) l.Kind = HotlistKind.Entry AndAlso l.Level = 0 AndAlso
                                                       String.Equals(l.ExpandedFolder(), folder, StringComparison.OrdinalIgnoreCase))
        If existing IsNot Nothing Then Return existing
        Dim line As New HotlistLine() With {.Kind = HotlistKind.Entry, .Title = PanelTab.FolderName(folder), .Folder = folder}
        Lines.Add(line)
        Return line
    End Function

    ' Makes the levels consistent: the first line is at level 0, no line is more than one level below
    ' the line above, and a deeper line needs a sub-menu line above it at the level just above.
    Public Sub Normalize()
        Dim open As New List(Of Integer)() ' levels of the sub-menus that are open
        For Each line In Lines
            Dim allowed = 0
            ' The deepest level allowed is one below the innermost open sub-menu.
            allowed = open.Count
            line.Level = Math.Max(0, Math.Min(Math.Min(line.Level, allowed), MaxDepth))
            While open.Count > line.Level
                open.RemoveAt(open.Count - 1)
            End While
            If line.Kind = HotlistKind.SubMenu Then open.Add(line.Level)
            line.KeyLetter = HotlistLine.CleanKey(line.KeyLetter)
        Next
    End Sub

    ' ---- the tree form kept on disk ---------------------------------------------------------------

    Public Function ToJson() As JsonArray
        Normalize()
        Dim index = 0
        Return TreeAt(0, index)
    End Function

    Private Function TreeAt(level As Integer, ByRef index As Integer) As JsonArray
        Dim result As New JsonArray()
        While index < Lines.Count AndAlso Lines(index).Level >= level
            Dim line = Lines(index)
            index += 1
            Dim o As New JsonObject()
            Select Case line.Kind
                Case HotlistKind.Separator
                    o("separator") = True
                Case HotlistKind.SubMenu
                    o("title") = line.Title
                    If line.KeyLetter.Length > 0 Then o("key") = line.KeyLetter
                    o("items") = TreeAt(level + 1, index)
                Case Else
                    o("title") = line.Title
                    o("folder") = line.Folder
                    If line.KeyLetter.Length > 0 Then o("key") = line.KeyLetter
            End Select
            If line.FromTc AndAlso line.Kind <> HotlistKind.Separator Then o("tc") = True
            result.Add(o)
        End While
        Return result
    End Function

    Public Shared Function FromJson(node As JsonNode) As Hotlist
        Dim h As New Hotlist()
        h.AddTree(TryCast(node, JsonArray), 0)
        h.Normalize()
        Return h
    End Function

    Private Sub AddTree(items As JsonArray, level As Integer)
        If items Is Nothing OrElse level > MaxDepth Then Return
        For Each item In items
            Dim o = TryCast(item, JsonObject)
            If o Is Nothing Then Continue For
            If PanelTab.JsonFlag(o, "separator") Then
                Lines.Add(New HotlistLine() With {.Kind = HotlistKind.Separator, .Level = level})
                Continue For
            End If
            Dim childrenNode As JsonNode = Nothing
            Dim children = If(o.TryGetPropertyValue("items", childrenNode), TryCast(childrenNode, JsonArray), Nothing)
            Dim line As New HotlistLine() With {
                .Title = If(PanelTab.JsonText(o, "title"), ""),
                .Folder = If(PanelTab.JsonText(o, "folder"), ""),
                .KeyLetter = HotlistLine.CleanKey(PanelTab.JsonText(o, "key")),
                .Level = level,
                .FromTc = PanelTab.JsonFlag(o, "tc"),
                .Kind = If(children IsNot Nothing, HotlistKind.SubMenu, HotlistKind.Entry)
            }
            If line.Kind = HotlistKind.Entry AndAlso String.IsNullOrWhiteSpace(line.Folder) Then Continue For
            Lines.Add(line)
            If children IsNot Nothing Then AddTree(children, level + 1)
        Next
    End Sub

    Public Shared Function Read(file As SettingsStore.SettingsFile) As Hotlist
        Return FromJson(file.GetNode(SettingName))
    End Function

    Public Sub Write(file As SettingsStore.SettingsFile)
        file.SetNode(SettingName, ToJson())
    End Sub

    ' The menu caption: the key letter as the access key, then the title; underscores in titles shown as they are.
    Public Shared Function MenuHeader(line As HotlistLine) As String
        Dim title = If(line.Title, "").Replace("_", "__")
        Dim key = HotlistLine.CleanKey(line.KeyLetter)
        If key.Length > 0 Then Return "_" & key & "   " & title
        Return title
    End Function
End Class
