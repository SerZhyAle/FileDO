Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes
Imports System.Threading

' What a Commander window remembers about its panels (FILEDO-0401): the tabs of each panel (folder,
' locked or not), the folder history, the view (brief or full), the sorting and the column widths,
' and the window's layout (side by side or one above the other, the divider, the active panel).
' Plain data with JSON round-trips and no WPF types, so the self-test proves it without a window.
' Everything here is kept in the per-PC settings file: folders and drive letters belong to one PC.

Public Enum PanelViewMode
    Full = 0
    Brief = 1
    Thumbnails = 2
    CustomColumns = 3
End Enum

' One folder tab. A locked tab keeps its folder: going elsewhere from it opens a new tab.
Public NotInheritable Class PanelTab
    Public Property Folder As String
    Public Property Locked As Boolean
    Public Property CustomCaption As String = ""

    Public Sub New(folder As String, Optional locked As Boolean = False, Optional customCaption As String = Nothing)
        Me.Folder = folder
        Me.Locked = locked
        Me.CustomCaption = If(customCaption, "").Trim()
    End Sub

    ' The tab's caption: the custom caption if set, else the last part of the folder, or the drive ("C:") for a root; at most 32 characters.
    Public Function Caption(Optional max As Integer = MaxCaption, Optional driveLetter As Boolean = False) As String
        Dim text As String
        If Not String.IsNullOrWhiteSpace(CustomCaption) Then
            text = CustomCaption.Trim()
        Else
            text = FolderName(Folder)
            ' FILEDO-0467: "C: name"; a root already shows its drive.
            If driveLetter AndAlso Folder IsNot Nothing AndAlso Not WorkingListStore.IsWorkingListPath(Folder) Then
                If Folder.Length > 3 AndAlso Folder(1) = ":"c Then
                    text = Folder.Substring(0, 2) & " " & text
                Else
                    Dim resId As String = Nothing, inner As String = Nothing
                    If DevicePlace.Split(Folder, resId, inner) AndAlso inner.Length > 0 Then
                        Dim rf = DeviceSessions.FolderOf(resId)
                        If rf IsNot Nothing AndAlso rf.IsDrive AndAlso Not String.IsNullOrEmpty(rf.Drive.Letter) Then
                            text = rf.Drive.Letter & ": " & text
                        End If
                    End If
                End If
            End If
        End If
        If text.Length > max Then text = text.Substring(0, max - 2) & ".."
        Return text
    End Function

    Public Const MaxCaption As Integer = 32

    Public Shared Function FolderName(folder As String) As String
        If String.IsNullOrEmpty(folder) Then Return ""
        If WorkingListStore.IsWorkingListPath(folder) Then Return WorkingListStore.NameOfPlace(folder)
        If String.Equals(folder.TrimEnd("\"c), NetworkDevices.Root, StringComparison.OrdinalIgnoreCase) Then Return CommanderText.T("net.place")
        If DevicePlace.IsListPath(folder) Then Return DevicePlace.Caption(folder)
        ' FILEDO-1863: the top of a device folder is named by the device and the folder, not by its id.
        Dim resourceId As String = Nothing, inner As String = Nothing
        If DevicePlace.Split(folder, resourceId, inner) AndAlso inner.Length = 0 Then Return DevicePlace.Caption(folder)
        Dim trimmed = folder.TrimEnd("\"c)
        If trimmed.Length = 0 Then Return folder
        Dim name = Path.GetFileName(trimmed)
        Return If(String.IsNullOrEmpty(name), trimmed, name)
    End Function

    Public Function ToJson() As JsonObject
        Dim o As New JsonObject()
        ' FILEDO-0446: the names inside a secret container are never written down.
        Dim persisted = SecretPlace.Persisted(Folder)
        o("folder") = persisted
        If Locked Then o("locked") = True
        If Not String.IsNullOrWhiteSpace(CustomCaption) AndAlso persisted = Folder Then o("caption") = CustomCaption.Trim()
        Return o
    End Function

    Public Shared Function FromJson(node As JsonNode) As PanelTab
        Dim o = TryCast(node, JsonObject)
        If o Is Nothing Then Return Nothing
        Dim folder = JsonText(o, "folder")
        If String.IsNullOrWhiteSpace(folder) Then Return Nothing
        Return New PanelTab(folder, JsonFlag(o, "locked"), JsonText(o, "caption"))
    End Function

    Friend Shared Function JsonText(o As JsonObject, name As String) As String
        Dim node As JsonNode = Nothing
        If o Is Nothing OrElse Not o.TryGetPropertyValue(name, node) OrElse node Is Nothing Then Return Nothing
        Try
            Return node.GetValue(Of String)()
        Catch
            Return Nothing
        End Try
    End Function

    Friend Shared Function JsonFlag(o As JsonObject, name As String) As Boolean
        Dim node As JsonNode = Nothing
        If o Is Nothing OrElse Not o.TryGetPropertyValue(name, node) OrElse node Is Nothing Then Return False
        Try
            Return node.GetValue(Of Boolean)()
        Catch
            Return False
        End Try
    End Function

    Friend Shared Function JsonNumber(o As JsonObject, name As String, fallback As Double) As Double
        Dim node As JsonNode = Nothing
        If o Is Nothing OrElse Not o.TryGetPropertyValue(name, node) OrElse node Is Nothing Then Return fallback
        ' A number not written to a file yet keeps the type it was set with: an Integer does not read as a Double.
        Dim value = TryCast(node, JsonValue)
        Dim whole As Integer
        If value IsNot Nothing AndAlso value.TryGetValue(whole) Then Return whole
        Try
            Return node.GetValue(Of Double)()
        Catch
            Return fallback
        End Try
    End Function
End Class

' The folders a panel went to, newest first, each once. Alt+Down shows the first ShownCount.
Public NotInheritable Class FolderHistory
    Public Const DefaultKept As Integer = 200
    Public Const DefaultShown As Integer = 26

    Private ReadOnly _items As New List(Of String)()
    Public Property Kept As Integer = DefaultKept

    Public ReadOnly Property Items As IReadOnlyList(Of String)
        Get
            Return _items
        End Get
    End Property

    ' How often each folder was gone to (FILEDO-0467: frequently used folders).
    Private ReadOnly _uses As New Dictionary(Of String, Integer)(StringComparer.OrdinalIgnoreCase)

    Public Sub Add(folder As String)
        If String.IsNullOrWhiteSpace(folder) OrElse SecretPlace.Persisted(folder) <> folder Then Return
        Dim index = _items.FindIndex(Function(f) String.Equals(f, folder, StringComparison.OrdinalIgnoreCase))
        ' The folder already newest is the same visit (a reread), not one more.
        If index <> 0 Then _uses(folder) = UsesOf(folder) + 1
        If index >= 0 Then _items.RemoveAt(index)
        _items.Insert(0, folder)
        Trim()
    End Sub

    ' Drops what is past the kept length.
    Public Sub Trim()
        While _items.Count > Math.Max(1, Kept)
            _uses.Remove(_items(_items.Count - 1))
            _items.RemoveAt(_items.Count - 1)
        End While
    End Sub

    ' The folders gone to more than once, the most used first.
    Public Function Frequent(Optional count As Integer = 5) As List(Of String)
        Return _items.Where(Function(f) UsesOf(f) > 1).OrderByDescending(Function(f) UsesOf(f)).Take(count).ToList()
    End Function

    Public Function UsesOf(folder As String) As Integer
        Dim count As Integer = 0
        _uses.TryGetValue(folder, count)
        Return count
    End Function

    Public Function UsesToJson() As JsonObject
        Dim o As New JsonObject()
        For Each f In _items
            If UsesOf(f) > 1 Then o(f) = CDbl(UsesOf(f))
        Next
        Return o
    End Function

    Public Sub LoadUses(node As JsonNode)
        _uses.Clear()
        Dim o = TryCast(node, JsonObject)
        For Each f In _items
            _uses(f) = CInt(Math.Max(1, PanelTab.JsonNumber(o, f, 1)))
        Next
    End Sub

    Public Function Shown(Optional count As Integer = DefaultShown) As List(Of String)
        Return _items.Take(Math.Max(0, count)).ToList()
    End Function

    Public Function ToJson() As JsonArray
        Dim a As New JsonArray()
        For Each f In _items
            a.Add(JsonValue.Create(f))
        Next
        Return a
    End Function

    Public Sub Load(node As JsonNode)
        _items.Clear()
        Dim a = TryCast(node, JsonArray)
        If a Is Nothing Then Return
        For Each item In a
            Try
                Dim f = item?.GetValue(Of String)()
                If Not String.IsNullOrWhiteSpace(f) AndAlso _items.Count < Kept Then _items.Add(f)
            Catch
            End Try
        Next
    End Sub
End Class

' One panel: its tabs, the history, the view, the sorting and the column widths.
Public NotInheritable Class PanelState
    Public ReadOnly Property Tabs As New List(Of PanelTab)()
    Public Property ActiveTab As Integer
    Public ReadOnly Property History As New FolderHistory()
    Public Property ViewMode As PanelViewMode = PanelViewMode.Full
    ' FILEDO-1524: active custom column view id when ViewMode = CustomColumns.
    Public Property ColumnViewId As String = ""
    ' FILEDO-0467: settings of the Folders and tabs page, not kept in the panel file.
    Public Property LockedOpensNewTab As Boolean = True
    Public Property NewTabAtEnd As Boolean
    Public Property SortColumn As PanelColumn = PanelColumn.Name
    Public Property SortDescending As Boolean
    ' Widths in DIPs of Ext, Size and Date; NaN = the width that follows the font. Name takes the rest.
    Public ReadOnly Property ColumnWidths As Double() = {Double.NaN, Double.NaN, Double.NaN}

    Public ReadOnly Property Current As PanelTab
        Get
            If Tabs.Count = 0 Then Return Nothing
            Return Tabs(Math.Max(0, Math.Min(Tabs.Count - 1, ActiveTab)))
        End Get
    End Property

    ' Where the panel goes next: the active tab follows, unless it is locked - then a new tab opens
    ' right after it and becomes the active one. Returns True when a new tab was opened.
    Public Function Navigate(folder As String) As Boolean
        If Tabs.Count = 0 Then
            Tabs.Add(New PanelTab(folder))
            ActiveTab = 0
            Return True
        End If
        Dim tab = Current
        If String.Equals(tab.Folder, folder, StringComparison.OrdinalIgnoreCase) Then Return False
        If tab.Locked AndAlso LockedOpensNewTab Then
            Dim at = If(NewTabAtEnd, Tabs.Count, Math.Max(0, Math.Min(Tabs.Count - 1, ActiveTab)) + 1)
            Tabs.Insert(at, New PanelTab(folder))
            ActiveTab = at
            Return True
        End If
        tab.Folder = folder
        Return False
    End Function

    Public Sub NewTab(folder As String)
        Dim at = If(Tabs.Count = 0, 0, If(NewTabAtEnd, Tabs.Count, Math.Max(0, Math.Min(Tabs.Count - 1, ActiveTab)) + 1))
        Tabs.Insert(at, New PanelTab(folder))
        ActiveTab = at
    End Sub

    ' Closes a tab; the last tab never closes. Returns True when a tab was closed.
    Public Function CloseTab(index As Integer) As Boolean
        If Tabs.Count <= 1 OrElse index < 0 OrElse index >= Tabs.Count Then Return False
        Tabs.RemoveAt(index)
        If ActiveTab > index OrElse ActiveTab >= Tabs.Count Then ActiveTab = Math.Max(0, ActiveTab - 1)
        Return True
    End Function

    Public Function ToJson() As JsonObject
        Dim o As New JsonObject()
        Dim tabs As New JsonArray()
        For Each tabItem In Me.Tabs
            tabs.Add(tabItem.ToJson())
        Next
        o("tabs") = tabs
        o("activeTab") = ActiveTab
        o("history") = History.ToJson()
        o("uses") = History.UsesToJson()
        Select Case ViewMode
            Case PanelViewMode.Brief
                o("view") = "brief"
            Case PanelViewMode.Thumbnails
                o("view") = "thumbnails"
            Case PanelViewMode.CustomColumns
                o("view") = "columns"
                If Not String.IsNullOrEmpty(ColumnViewId) Then o("columnViewId") = ColumnViewId
            Case Else
                o("view") = "full"
        End Select
        o("sort") = SortColumn.ToString().ToLowerInvariant()
        o("sortDescending") = SortDescending
        Dim widths As New JsonObject()
        For i = 0 To 2
            If Not Double.IsNaN(ColumnWidths(i)) Then widths(WidthNames(i)) = Math.Round(ColumnWidths(i), 1)
        Next
        o("columnWidths") = widths
        Return o
    End Function

    Private Shared ReadOnly WidthNames As String() = {"ext", "size", "date"}

    Public Shared Function FromJson(node As JsonNode, historyKept As Integer) As PanelState
        Dim s As New PanelState()
        s.History.Kept = historyKept
        Dim o = TryCast(node, JsonObject)
        If o Is Nothing Then Return s
        Dim tabsNode As JsonNode = Nothing
        Dim tabs = If(o.TryGetPropertyValue("tabs", tabsNode), TryCast(tabsNode, JsonArray), Nothing)
        If tabs IsNot Nothing Then
            For Each tabNode In tabs
                Dim tab = PanelTab.FromJson(tabNode)
                If tab IsNot Nothing Then s.Tabs.Add(tab)
            Next
        End If
        s.ActiveTab = CInt(Math.Max(0, Math.Min(Math.Max(0, s.Tabs.Count - 1), PanelTab.JsonNumber(o, "activeTab", 0))))
        Dim historyNode As JsonNode = Nothing
        If o.TryGetPropertyValue("history", historyNode) Then s.History.Load(historyNode)
        Dim usesNode As JsonNode = Nothing
        o.TryGetPropertyValue("uses", usesNode)
        s.History.LoadUses(usesNode)
        Select Case PanelTab.JsonText(o, "view")
            Case "brief"
                s.ViewMode = PanelViewMode.Brief
            Case "thumbnails"
                s.ViewMode = PanelViewMode.Thumbnails
            Case "columns"
                s.ViewMode = PanelViewMode.CustomColumns
            Case Else
                s.ViewMode = PanelViewMode.Full
        End Select
        s.ColumnViewId = If(PanelTab.JsonText(o, "columnViewId"), "")
        Dim column As PanelColumn
        If [Enum].TryParse(PanelTab.JsonText(o, "sort"), True, column) AndAlso [Enum].IsDefined(GetType(PanelColumn), column) Then s.SortColumn = column
        s.SortDescending = PanelTab.JsonFlag(o, "sortDescending")
        Dim widthsNode As JsonNode = Nothing
        Dim widths = If(o.TryGetPropertyValue("columnWidths", widthsNode), TryCast(widthsNode, JsonObject), Nothing)
        For i = 0 To 2
            Dim w = PanelTab.JsonNumber(widths, WidthNames(i), Double.NaN)
            s.ColumnWidths(i) = If(Double.IsNaN(w) OrElse w < 8 OrElse w > 4000, Double.NaN, w)
        Next
        Return s
    End Function
End Class

' The window's panels: the two panel states and how they stand.
Public NotInheritable Class WindowPanels
    Public Property Left As New PanelState()
    Public Property Right As New PanelState()
    ' Panels one above the other instead of side by side.
    Public Property Stacked As Boolean
    ' The left (or top) panel's share of the room, 0.1 .. 0.9.
    Public Property Ratio As Double = 0.5
    Public Property RightActive As Boolean
    ' FILEDO-0583: every folder shown in either panel, newest first.
    Public Property Visited As New FolderHistory()

    Public Function ToJson() As JsonObject
        Dim o As New JsonObject()
        o("left") = Left.ToJson()
        o("right") = Right.ToJson()
        o("stacked") = Stacked
        o("ratio") = Math.Round(ClampRatio(Ratio), 4)
        o("active") = If(RightActive, "right", "left")
        o("visited") = Visited.ToJson()
        Return o
    End Function

    Public Shared Function FromJson(node As JsonNode, historyKept As Integer) As WindowPanels
        Dim w As New WindowPanels()
        Dim o = TryCast(node, JsonObject)
        Dim leftNode As JsonNode = Nothing
        Dim rightNode As JsonNode = Nothing
        If o IsNot Nothing Then
            o.TryGetPropertyValue("left", leftNode)
            o.TryGetPropertyValue("right", rightNode)
        End If
        w.Left = PanelState.FromJson(leftNode, historyKept)
        w.Right = PanelState.FromJson(rightNode, historyKept)
        w.Stacked = PanelTab.JsonFlag(o, "stacked")
        w.Ratio = ClampRatio(PanelTab.JsonNumber(o, "ratio", 0.5))
        w.RightActive = String.Equals(PanelTab.JsonText(o, "active"), "right", StringComparison.Ordinal)
        w.Visited.Kept = historyKept
        Dim visitedNode As JsonNode = Nothing
        If o IsNot Nothing AndAlso o.TryGetPropertyValue("visited", visitedNode) Then
            w.Visited.Load(visitedNode)
        Else
            SeedVisited(w)
        End If
        Return w
    End Function

    ' A file written before the merged list: the two panels' histories, taken in turn.
    Private Shared Sub SeedVisited(w As WindowPanels)
        Dim left = w.Left.History.Items
        Dim right = w.Right.History.Items
        For i = Math.Max(left.Count, right.Count) - 1 To 0 Step -1
            If i < right.Count Then w.Visited.Add(right(i))
            If i < left.Count Then w.Visited.Add(left(i))
        Next
    End Sub

    Public Shared Function ClampRatio(value As Double) As Double
        If Double.IsNaN(value) OrElse Double.IsInfinity(value) Then Return 0.5
        Return Math.Max(0.1, Math.Min(0.9, value))
    End Function

    ' The settings name of a window slot's panels.
    Public Shared Function KeyFor(slot As Integer) As String
        Return "panels.window" & slot.ToString(Globalization.CultureInfo.InvariantCulture)
    End Function

    Public Shared Function Read(file As SettingsStore.SettingsFile, slot As Integer, historyKept As Integer) As WindowPanels
        Return FromJson(file.GetNode(KeyFor(slot)), historyKept)
    End Function

    Public Sub Write(file As SettingsStore.SettingsFile, slot As Integer)
        file.SetNode(KeyFor(slot), ToJson())
    End Sub
End Class

' FILEDO-0583: the folders pinned to the panels, one list for both, in the order shown.
Public NotInheritable Class PinnedFolders
    Public Const Setting As String = "panels.pinned"

    Private ReadOnly _items As New List(Of String)()

    Public ReadOnly Property Items As IReadOnlyList(Of String)
        Get
            Return _items
        End Get
    End Property

    ' Where the folder is pinned, -1 when it is not; case and a closing "\" make no difference.
    Public Function IndexOf(folder As String) As Integer
        If String.IsNullOrWhiteSpace(folder) Then Return -1
        Dim wanted = folder.TrimEnd("\"c)
        Return _items.FindIndex(Function(f) String.Equals(f.TrimEnd("\"c), wanted, StringComparison.OrdinalIgnoreCase))
    End Function

    ' A folder inside a secret container is never written down.
    Public Shared Function CanPin(folder As String) As Boolean
        Return Not String.IsNullOrWhiteSpace(folder) AndAlso SecretPlace.Persisted(folder) = folder
    End Function

    ' Pins the folder, or unpins it when it is pinned. False when nothing changed.
    Public Function Toggle(folder As String) As Boolean
        Dim index = IndexOf(folder)
        If index >= 0 Then
            _items.RemoveAt(index)
            Return True
        End If
        If Not CanPin(folder) Then Return False
        _items.Add(folder)
        Return True
    End Function

    ' One place left (-1) or right (1).
    Public Function Move(folder As String, delta As Integer) As Boolean
        Dim index = IndexOf(folder)
        Dim target = index + delta
        If index < 0 OrElse target < 0 OrElse target >= _items.Count Then Return False
        Dim item = _items(index)
        _items.RemoveAt(index)
        _items.Insert(target, item)
        Return True
    End Function

    Public Function ToJson() As JsonArray
        Dim a As New JsonArray()
        For Each f In _items
            a.Add(JsonValue.Create(f))
        Next
        Return a
    End Function

    Public Shared Function FromJson(node As JsonNode) As PinnedFolders
        Dim p As New PinnedFolders()
        Dim a = TryCast(node, JsonArray)
        If a Is Nothing Then Return p
        For Each item In a
            Try
                Dim f = item?.GetValue(Of String)()
                If CanPin(f) AndAlso p.IndexOf(f) < 0 Then p._items.Add(f)
            Catch
            End Try
        Next
        Return p
    End Function

    Public Shared Function Read(file As SettingsStore.SettingsFile) As PinnedFolders
        Return FromJson(file.GetNode(Setting))
    End Function

    Public Sub Write(file As SettingsStore.SettingsFile)
        file.SetNode(Setting, ToJson())
    End Sub
End Class

' Which saved panel set a window uses. Several windows run at once; each takes the lowest slot no
' other running window holds (a named mutex per slot and settings folder), so the first window
' always reopens slot 0's panels and a second window keeps its own set in slot 1.
Public NotInheritable Class WindowSlot
    Implements IDisposable

    Public Const MaxSlots As Integer = 16
    Public ReadOnly Property Number As Integer
    Private _mutex As Mutex

    Private Sub New(number As Integer, mutex As Mutex)
        Me.Number = number
        _mutex = mutex
    End Sub

    Public Shared Function Claim(settingsFolder As String) As WindowSlot
        Dim tag = StableHash(If(settingsFolder, "").ToUpperInvariant())
        For i = 0 To MaxSlots - 1
            Dim createdNew As Boolean
            Dim m As Mutex = Nothing
            Try
                m = New Mutex(True, "Local\FileDOCommander.Slot." & tag & "." & i.ToString(Globalization.CultureInfo.InvariantCulture), createdNew)
            Catch
                m = Nothing
            End Try
            If m IsNot Nothing AndAlso createdNew Then Return New WindowSlot(i, m)
            m?.Dispose()
        Next
        Return New WindowSlot(MaxSlots - 1, Nothing)
    End Function

    Private Shared Function StableHash(text As String) As String
        Dim h As UInteger = 2166136261UI
        For Each ch In text
            h = CUInt(((CULng(h) Xor CULng(AscW(ch))) * 16777619UL) And &HFFFFFFFFUL)
        Next
        Return h.ToString("x8", Globalization.CultureInfo.InvariantCulture)
    End Function

    Public Sub Dispose() Implements IDisposable.Dispose
        Dim m = Interlocked.Exchange(_mutex, Nothing)
        If m Is Nothing Then Return
        Try
            m.ReleaseMutex()
        Catch
        End Try
        m.Dispose()
    End Sub
End Class

' The panel's bottom line: marked and total size, files and folders. ".." counts as nothing.
Public NotInheritable Class PanelCounts
    Public Property MarkedBytes As Long
    Public Property TotalBytes As Long
    Public Property MarkedFiles As Integer
    Public Property TotalFiles As Integer
    Public Property MarkedFolders As Integer
    Public Property TotalFolders As Integer

    Public Shared Function Tally(items As IEnumerable(Of PanelItem)) As PanelCounts
        Dim c As New PanelCounts()
        For Each item In items
            If item.IsParent Then Continue For
            If item.IsFolder Then
                c.TotalFolders += 1
                If item.Marked Then c.MarkedFolders += 1
            Else
                c.TotalFiles += 1
                c.TotalBytes += item.Size
                If item.Marked Then
                    c.MarkedFiles += 1
                    c.MarkedBytes += item.Size
                End If
            End If
        Next
        Return c
    End Function

    Public Function Text(lang As String, culture As Globalization.CultureInfo) As String
        Dim fileKey = If(CommanderText.PluralForm(TotalFiles, lang) = "one", "status.file.one", "status.file.many")
        Dim folderKey = If(CommanderText.PluralForm(TotalFolders, lang) = "one", "status.folder.one", "status.folder.many")
        Return String.Format(culture, CommanderText.T("status.line", lang),
                             SizeText(MarkedBytes, culture), SizeText(TotalBytes, culture),
                             MarkedFiles, TotalFiles, MarkedFolders, TotalFolders,
                             CommanderText.T(fileKey, lang), CommanderText.T(folderKey, lang))
    End Function

    ' A size "as fits": bytes below 10 KB, then KB, MB, GB, TB with one decimal under 100.
    Public Shared Function SizeText(bytes As Long, culture As Globalization.CultureInfo) As String
        Dim units = SizeUnits(culture)
        Dim value = CDbl(Math.Max(0, bytes))
        Dim u = 0
        If value < 10240 Then Return CLng(value).ToString("N0", culture) & units(0)
        While value >= 1024 AndAlso u < units.Length - 1
            value /= 1024
            u += 1
        End While
        Return If(value < 100, value.ToString("0.0", culture), value.ToString("N0", culture)) & units(u)
    End Function

    Public Shared Function SizeUnits(culture As Globalization.CultureInfo) As String()
        Select Case If(culture?.TwoLetterISOLanguageName, "").ToLowerInvariant()
            Case "ru", "uk"
                Return {" Б", " КБ", " МБ", " ГБ", " ТБ"}
            Case "fr"
                Return {" o", " Ko", " Mo", " Go", " To"}
            Case Else
                Return {" B", " KB", " MB", " GB", " TB"}
        End Select
    End Function
End Class
