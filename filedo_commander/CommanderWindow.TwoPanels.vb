Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes

' What works between the two panels: the same folder on both sides, the cursor folder opened across,
' the differences of the two lists marked, and two files compared byte by byte (FileDO's "compare").
' Swapping is in CommanderWindow.Actions, the folder comparison window in CommanderWindow.Sync.
Partial Public NotInheritable Class CommanderWindow

    ' FAT keeps times in 2-second steps: closer than that is the same time.
    Private Const SameTimeSeconds As Double = 2

    Private Sub AttachTwoPanelActions()
        Attach("panel.matchOther", Sub(c) ShowSameFolder(If(c.Host, ActiveHost), If(c.OtherHost, OtherHost)))
        Attach("panel.matchThis", Sub(c) ShowSameFolder(If(c.OtherHost, OtherHost), If(c.Host, ActiveHost)))
        Attach("nav.cursorToOther", Sub(c) OtherOf(c).NavigateTo(CursorFolder(c)))
        Attach("compare.lists", Sub(c) MarkDifferences())
        Attach("compare.content", Sub(c) CompareByContent(c))
    End Sub

    Private Function OtherOf(c As ActionContext) As PanelHost
        Return If(c.OtherHost, OtherHost)
    End Function

    Private Sub ShowSameFolder(source As PanelHost, target As PanelHost)
        If Not String.IsNullOrEmpty(source.View.Folder) Then target.NavigateTo(source.View.Folder)
        ScheduleSave()
    End Sub

    ' ---- the two lists ----------------------------------------------------------------------------

    ' Marks in both panels what the other side lacks and the files that are newer here; two files of one
    ' time and different sizes are marked on both sides. A name a filter hides still counts as there.
    Private Sub MarkDifferences()
        Dim left = EntriesOf(LeftHost)
        Dim right = EntriesOf(RightHost)
        Dim onLeft = LeftHost.View.List.MarkOnly(Function(i) DiffersFrom(i, right))
        Dim onRight = RightHost.View.List.MarkOnly(Function(i) DiffersFrom(i, left))
        ShowNote(ActiveHost, If(onLeft + onRight = 0, TT("two.noDifference"), TF("two.marked", onLeft, onRight)))
    End Sub

    Private Shared Function EntriesOf(host As PanelHost) As Dictionary(Of String, PanelItem)
        Dim found As New Dictionary(Of String, PanelItem)(StringComparer.OrdinalIgnoreCase)
        ' "row": the window has a method named Item.
        For Each row In host.View.Raw.Concat(host.View.List.Items)
            If Not row.IsParent Then found.TryAdd(row.Name, row)
        Next
        Return found
    End Function

    Friend Shared Function DiffersFrom(item As PanelItem, other As Dictionary(Of String, PanelItem)) As Boolean
        Dim there As PanelItem = Nothing
        If Not other.TryGetValue(item.Name, there) OrElse there.IsFolder <> item.IsFolder Then Return True
        If item.IsFolder Then Return False
        Dim ahead = (item.Modified - there.Modified).TotalSeconds
        If ahead > SameTimeSeconds Then Return True
        Return Math.Abs(ahead) <= SameTimeSeconds AndAlso item.Size <> there.Size
    End Function

    ' ---- by content -------------------------------------------------------------------------------

    ' Two selected items of this panel; else the one selected here and its counterpart in the other
    ' panel. Two folders open the folder comparison with the content check on.
    Private Sub CompareByContent(c As ActionContext)
        Dim host = If(c.Host, ActiveHost)
        Dim other = If(c.OtherHost, OtherHost)
        Dim paths = c.Paths
        Dim first As String = Nothing
        Dim second As String = Nothing
        If paths.Count = 2 Then
            first = paths(0)
            second = paths(1)
        ElseIf paths.Count = 1 Then
            first = paths(0)
            second = CounterpartOf(c.Items(0), other)
            ' The left panel's item is always named first.
            If second IsNot Nothing AndAlso host Is RightHost Then
                Dim held = first
                first = second
                second = held
            End If
        End If
        If first Is Nothing OrElse second Is Nothing Then
            ShowNote(host, TT("two.pickTwo"))
            Return
        End If
        If String.Equals(first, second, StringComparison.OrdinalIgnoreCase) Then
            ShowNote(host, TT("two.samePlace"))
            Return
        End If
        If Directory.Exists(first) AndAlso Directory.Exists(second) Then
            OpenComparison(first, second, False)
            Return
        End If
        If Not File.Exists(first) OrElse Not File.Exists(second) Then
            ShowNote(host, TT("two.diskOnly"))
            Return
        End If
        CompareFiles(host, first, second)
    End Sub

    ' The other panel's one marked row, else its row of the same name, else the row under its cursor.
    Private Shared Function CounterpartOf(item As PanelItem, other As PanelHost) As String
        Dim rows = other.View.List.Items
        Dim marked = rows.Where(Function(i) i.Marked AndAlso Not i.IsParent).ToList()
        Dim found As PanelItem = Nothing
        If marked.Count = 1 Then
            found = marked(0)
        Else
            found = rows.FirstOrDefault(Function(i) Not i.IsParent AndAlso i.IsFolder = item.IsFolder AndAlso
                                            String.Equals(i.Name, item.Name, StringComparison.OrdinalIgnoreCase))
            Dim cursor = other.View.List.CursorItem
            If found Is Nothing AndAlso cursor IsNot Nothing AndAlso Not cursor.IsParent AndAlso cursor.IsFolder = item.IsFolder Then found = cursor
        End If
        If found Is Nothing Then Return Nothing
        Return If(Not String.IsNullOrEmpty(found.FullPath), found.FullPath, Path.Combine(If(other.View.Folder, ""), found.Name))
    End Function

    Private Sub CompareFiles(host As PanelHost, first As String, second As String)
        Dim exe = FileDoExe()
        If String.IsNullOrEmpty(exe) Then
            ShowNote(host, TT("two.noFileDo"), tone:=PanelInfoTone.[Error])
            Return
        End If
        Dim command As New List(Of String) From {"compare", first, second, "--no-report", "--json"}
        Dim name = Path.GetFileName(first)
        Dim otherName = Path.GetFileName(second)
        ' One name on both sides says nothing: the two full paths are shown then.
        If String.Equals(name, otherName, StringComparison.OrdinalIgnoreCase) Then
            name = first
            otherName = second
        End If
        StartSevenZipJob(TF("two.run", Path.GetFileName(first)), first, True,
            Function(token)
                Dim code = 0
                Dim answer = Places.RunFileDo(exe, command, token, TimeSpan.FromDays(7), code)
                If token.IsCancellationRequested Then Return New SevenZipOutcome() With {.Stopped = True}
                Dim same = SameBytes(answer)
                If Not same.HasValue Then Return New SevenZipOutcome() With {.Problem = TF("two.failed", Places.ProblemOf(answer, code))}
                Dim said = TF(If(same.Value, "two.same", "two.differ"), name, otherName)
                Dim tone = If(same.Value, PanelInfoTone.Normal, PanelInfoTone.Warning)
                Return New SevenZipOutcome() With {.Done = Sub() ShowNote(ActiveHost, said, tone:=tone)}
            End Function, "compare")
    End Sub

    ' FileDO's answer for two files; Nothing = it did not judge them (stopped, unreadable, an old copy).
    Friend Shared Function SameBytes(answer As JsonNode) As Boolean?
        Dim numbers = TryCast(TryCast(answer, JsonObject)?("numbers"), JsonObject)
        If numbers Is Nothing Then Return Nothing
        If numbers("sameFiles")?.ToString() = "1" Then Return True
        If numbers("differentFiles")?.ToString() = "1" Then Return False
        Return Nothing
    End Function

End Class
