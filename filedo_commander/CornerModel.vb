Option Strict On
Option Explicit On
Option Infer On

Imports System.Text.Json
Imports System.Text.Json.Nodes

' The two corners of the bottom bar (FILEDO-0974): what stands in each, in what order, and how much of
' it fits beside the F-keys. An item is a bar button (BarItem) kept in the same JSON form as in the bar
' files; the keyboard-and-language mark is the button of the action "window.nextLanguage". No window here;
' CommanderWindow.Corners.vb draws and saves.
Public NotInheritable Class CornerSet

    Public Const Setting As String = "bars.corners"
    Public Const LanguageId As String = "window.nextLanguage"
    ' FILEDO-0980: the only ordinary button a first-start set holds.
    Public Const NotesId As String = "prog.cyrflip.notes"

    ' FILEDO-0975: the marks of what Commander itself is doing or holding, items like the others.
    Public Const JobsMark As String = "corner.mark.jobs"
    Public Const UndoMark As String = "corner.mark.undo"
    Public Const ListMark As String = "corner.mark.list"
    Public Const DevicesMark As String = "corner.mark.devices"
    Public Const AdminMark As String = "corner.mark.admin"
    ' FILEDO-0976: the marks about the computer.
    Public Const NetworkMark As String = "corner.mark.network"
    Public Const DiskMark As String = "corner.mark.disk"
    Public Const LoadMark As String = "corner.mark.load"
    Public Const ClockMark As String = "corner.mark.clock"
    ' FILEDO-0977: the availability lamp of CyrFlip.
    Public Const AvailabilityMark As String = "corner.mark.availability"
    ' FILEDO-0978: the files waiting on the clipboard and the call of the clipboard history.
    Public Const ClipMark As String = "corner.mark.clip"
    Public Const HistoryMark As String = "corner.mark.history"
    ' FILEDO-0979: the call of the history of started programs.
    Public Const LaunchesMark As String = "corner.mark.launches"
    Public Shared ReadOnly Marks As String() = {JobsMark, UndoMark, ListMark, DevicesMark, AdminMark,
                                                NetworkMark, DiskMark, LoadMark, ClockMark, AvailabilityMark,
                                                ClipMark, HistoryMark, LaunchesMark}

    Public Shared Function IsMeter(mark As String) As Boolean
        Return mark = NetworkMark OrElse mark = DiskMark OrElse mark = LoadMark
    End Function

    ' The clock shows only in full screen unless this is set.
    Public Property ClockAlways As Boolean

    ' True once the two safety marks were put in; a mark hidden afterwards stays hidden.
    Public Property SafetyOffered As Boolean

    Public ReadOnly Property Left As New List(Of BarItem)()
    Public ReadOnly Property Right As New List(Of BarItem)()

    Public ReadOnly Property Count As Integer
        Get
            Return Left.Count + Right.Count
        End Get
    End Property

    Public Function Side(left As Boolean) As List(Of BarItem)
        Return If(left, Me.Left, Me.Right)
    End Function

    Public Function IsLeft(item As BarItem) As Boolean
        Return Left.Contains(item)
    End Function

    Public Shared Function IsLanguage(item As BarItem) As Boolean
        Return item?.Run IsNot Nothing AndAlso item.Run.Kind = ButtonKind.Action AndAlso item.Run.Target = LanguageId
    End Function

    Public Function Language() As BarItem
        Return Left.Concat(Right).FirstOrDefault(AddressOf IsLanguage)
    End Function

    Public Shared Function MarkId(item As BarItem) As String
        If item?.Run Is Nothing OrElse item.Run.Kind <> ButtonKind.Action Then Return Nothing
        Return If(Marks.Contains(item.Run.Target), item.Run.Target, Nothing)
    End Function

    Public Function Mark(id As String) As BarItem
        Return Left.Concat(Right).FirstOrDefault(Function(i) MarkId(i) = id)
    End Function

    ' A mark is put at the end of the left corner, the side that shows; the clipboard's two in the right one.
    Public Sub SetMark(id As String, shown As Boolean)
        Dim item = Mark(id)
        If Not shown Then
            If item IsNot Nothing Then Remove(item)
        ElseIf item Is Nothing Then
            Side(id <> ClipMark AndAlso id <> HistoryMark AndAlso id <> LaunchesMark).Add(BarItem.Button(ButtonKind.Action, id))
        End If
    End Sub

    ' Whoever uses the corners gets the two safety marks once.
    Public Sub OfferSafetyMarks()
        If SafetyOffered OrElse Count = 0 Then Return
        SetMark(DevicesMark, True)
        SetMark(AdminMark, True)
        SafetyOffered = True
    End Sub

    ' The mark stands first in its corner when it is put in; taking it out removes it.
    Public Sub SetLanguage(shown As Boolean, left As Boolean)
        Dim mark = Language()
        If Not shown Then
            If mark IsNot Nothing Then Remove(mark)
        ElseIf mark Is Nothing Then
            Side(left).Insert(0, BarItem.Button(ButtonKind.Action, LanguageId))
        ElseIf IsLeft(mark) <> left Then
            Move(mark, left)
        End If
    End Sub

    ' FILEDO-0980: what a set is made of is replaced by the starter's; the person's own buttons stay,
    ' after the set's. The clock choice stays too.
    Public Sub TakeSet(starter As CornerSet)
        For Each toLeft In {True, False}
            Dim target = Side(toLeft)
            Dim own = target.Where(Function(i) MarkId(i) Is Nothing AndAlso Not IsLanguage(i) AndAlso Not IsNotes(i)).ToList()
            target.Clear()
            target.AddRange(starter.Side(toLeft))
            target.AddRange(own)
        Next
        SafetyOffered = starter.SafetyOffered OrElse Count > 0
    End Sub

    Private Shared Function IsNotes(item As BarItem) As Boolean
        Return item?.Run IsNot Nothing AndAlso item.Run.Kind = ButtonKind.Action AndAlso item.Run.Target = NotesId
    End Function

    Public Function Remove(item As BarItem) As Boolean
        Return Left.Remove(item) OrElse Right.Remove(item)
    End Function

    ' Puts the item into a corner, before another item of it, else at the end.
    Public Sub Move(item As BarItem, toLeft As Boolean, Optional before As BarItem = Nothing)
        If item Is before OrElse Not Remove(item) Then Return
        Dim target = Side(toLeft)
        Dim at = If(before Is Nothing, -1, target.IndexOf(before))
        If at < 0 Then target.Add(item) Else target.Insert(at, item)
    End Sub

    ' One step inside its own corner; False at the end of it.
    Public Function [Step](item As BarItem, delta As Integer) As Boolean
        Dim list = Side(IsLeft(item))
        Return BarEdits.MoveItem(list, list.IndexOf(item), delta)
    End Function

    Public Function ToNode() As JsonObject
        Return New JsonObject() From {{"left", BarLibrary.WriteItems(Left)}, {"right", BarLibrary.WriteItems(Right)},
                                      {"safetyOffered", SafetyOffered}, {"clockAlways", ClockAlways}}
    End Function

    ' A list that cannot be read is an empty corner; the bar then looks as without it.
    Public Shared Function Read(node As JsonNode) As CornerSet
        Dim result As New CornerSet()
        If node Is Nothing Then Return result
        Try
            Using doc = JsonDocument.Parse(node.ToJsonString())
                For Each name In {"left", "right"}
                    Dim array As JsonElement = Nothing
                    If doc.RootElement.TryGetProperty(name, array) Then
                        Dim target = result.Side(name = "left")
                        BarLibrary.ReadItems(array, target, 0)
                        target.RemoveAll(Function(i) i.Type <> BarItemType.Button)
                    End If
                Next
                Dim offered As JsonElement = Nothing
                result.SafetyOffered = doc.RootElement.TryGetProperty("safetyOffered", offered) AndAlso offered.ValueKind = JsonValueKind.True
                Dim always As JsonElement = Nothing
                result.ClockAlways = doc.RootElement.TryGetProperty("clockAlways", always) AndAlso always.ValueKind = JsonValueKind.True
            End Using
        Catch
            result.Left.Clear()
            result.Right.Clear()
        End Try
        Return result
    End Function

    ' How many of each corner's items fit into the room beside the keys. What does not fit is taken from
    ' the end of the whole list (the right corner first, then the left), and the ">" button needs its own room.
    Public Shared Function Fit(leftWidths As IList(Of Double), rightWidths As IList(Of Double), room As Double,
                               moreWidth As Double) As (Left As Integer, Right As Integer)
        Dim total = leftWidths.Sum() + rightWidths.Sum()
        If total <= room Then Return (leftWidths.Count, rightWidths.Count)
        Dim left = leftWidths.Count
        Dim right = rightWidths.Count
        While (left > 0 OrElse right > 0) AndAlso total > room - moreWidth
            If right > 0 Then
                right -= 1
                total -= rightWidths(right)
            Else
                left -= 1
                total -= leftWidths(left)
            End If
        End While
        Return (left, right)
    End Function

End Class
