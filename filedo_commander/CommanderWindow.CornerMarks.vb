Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation

' The five marks of what Commander itself is doing or holding (FILEDO-0975): the jobs and their total
' speed, the last step that can be undone, the working list, "other devices may command this PC" and
' "running as administrator". A mark with nothing to say takes no room.
Partial Public NotInheritable Class CommanderWindow

    Private _lastWorkingListPlace As String
    Private _lastRunStamp As (Store As RunStore, Files As Integer, Newest As Long)
    Private _lastRunRecord As RunRecord
    Private _cornerElevated As Boolean?

    ' Test seams.
    Friend CornerElevated As Func(Of Boolean) = Function() CommanderPlace.IsElevated()
    Friend CornerTakesCommands As Func(Of Boolean) = Function() ExchangeCommands.TakesCommands()

    Friend Function CornerName(item As BarItem) As String
        If CornerSet.IsLanguage(item) Then Return CommanderText.T("corner.language", LanguageCode)
        Dim mark = CornerSet.MarkId(item)
        If mark IsNot Nothing Then Return CommanderText.T(mark, LanguageCode)
        Return item.DisplayName(LanguageCode)
    End Function

    Private Shared Function IsSilentMark(b As Button) As Boolean
        Return CornerSet.MarkId(TryCast(b.Tag, BarItem)) IsNot Nothing AndAlso b.Content Is Nothing
    End Function

    ' Writes what the mark says now (Nothing: it has nothing to say); True when its width may have changed.
    Private Function UpdateCornerMark(b As Button, item As BarItem) As Boolean
        Dim said = CornerMarkText(CornerSet.MarkId(item))
        PaintCornerButton(b, False)
        If CornerSet.MarkId(item) = CornerSet.AvailabilityMark Then PaintLamp(b)
        If said.Tip IsNot Nothing AndAlso Not Equals(b.ToolTip, said.Tip) Then
            b.ToolTip = said.Tip
            AutomationProperties.SetName(b, said.Tip)
        End If
        If Equals(b.Content, said.Text) Then Return False
        ' A meter has a fixed width: only its coming or going moves the bar.
        Dim mark = CornerSet.MarkId(item)
        Dim steady = (CornerSet.IsMeter(mark) OrElse mark = CornerSet.ClockMark) AndAlso b.Content IsNot Nothing AndAlso said.Text IsNot Nothing
        b.Content = said.Text
        Return Not steady
    End Function

    Friend Function CornerMarkText(mark As String) As (Text As String, Tip As String)
        Select Case mark
            Case CornerSet.JobsMark
                Return JobsMarkText()
            Case CornerSet.UndoMark
                Dim last = UndoableLastRun()
                If last Is Nothing Then Return Nothing
                Return (ChrW(&H21B6).ToString(), ActionTexts.ActionName("run.undo", LanguageCode) & ": " & DescribeRecord(last))
            Case CornerSet.ListMark
                Dim list = MarkedWorkingList()
                If list Is Nothing Then Return Nothing
                Return (ChrW(&H2630) & " " & list.Count.ToString(), TF("corner.list.tip", list.Name, list.Count))
            Case CornerSet.DevicesMark
                If Not CornerTakesCommands.Invoke() Then Return Nothing
                Return (ChrW(&H21C4).ToString(), TT("corner.devices.tip"))
            Case CornerSet.AdminMark
                If Not _cornerElevated.HasValue Then _cornerElevated = CornerElevated.Invoke()
                If Not _cornerElevated.Value Then Return Nothing
                Return (ChrW(&H26E8).ToString(), TT("corner.admin.tip"))
            Case CornerSet.NetworkMark
                Return NetworkMarkText()
            Case CornerSet.DiskMark
                Return DiskMarkText()
            Case CornerSet.LoadMark
                Return LoadMarkText()
            Case CornerSet.ClockMark
                Return ClockMarkText()
            Case CornerSet.AvailabilityMark
                Return LampMarkText()
            Case CornerSet.ClipMark
                Return ClipMarkText()
            Case CornerSet.HistoryMark
                Return HistoryMarkText()
            Case CornerSet.LaunchesMark
                Return (ChrW(&H25B6).ToString(), TT("corner.launches.tip"))
        End Select
        Return Nothing
    End Function

    ' From the second job on: one job has its own line. The speed is shown only when every running job
    ' reports one.
    Private Function JobsMarkText() As (Text As String, Tip As String)
        Dim lines = _stripLines.Where(Function(j) j.State = StripState.Running OrElse j.State = StripState.Waiting).ToList()
        Dim direct = If(_run IsNot Nothing, 1, 0)
        Dim count = lines.Count + direct
        If count < 2 Then Return Nothing
        Dim running = lines.Where(Function(j) j.State = StripState.Running).ToList()
        Dim text = count.ToString()
        If direct = 0 AndAlso running.Count > 0 AndAlso running.All(Function(j) j.SpeedBps >= 0) Then
            text &= " - " & SpeedText(running.Sum(Function(j) j.SpeedBps), CultureFor(LanguageCode))
        End If
        Dim tip = TF("corner.jobs.tip", count)
        Dim left = running.Select(Function(j) j.SecondsLeft).DefaultIfEmpty(-1).Max()
        If left >= 0 Then tip &= " " & TF("corner.jobs.left", ClockText(TimeSpan.FromSeconds(left)))
        Return (text, tip)
    End Function

    ' The newest run of Commander's own that is not itself an undo, when Ctrl+Z would take back exactly it.
    ' The records are read again only when a file of the store changed.
    Private Function UndoableLastRun() As RunRecord
        If _runStore Is Nothing OrElse _run IsNot Nothing OrElse Not Directory.Exists(_runStore.Folder) Then Return Nothing
        Dim files = 0
        Dim newest = 0L
        Try
            For Each f In New DirectoryInfo(_runStore.Folder).EnumerateFiles("*.json")
                files += 1
                newest = Math.Max(newest, f.LastWriteTimeUtc.Ticks)
            Next
        Catch ex As IOException
            Return Nothing
        End Try
        If _runStore IsNot _lastRunStamp.Store OrElse files <> _lastRunStamp.Files OrElse newest <> _lastRunStamp.Newest Then
            _lastRunStamp = (_runStore, files, newest)
            _lastRunRecord = _runStore.All().LastOrDefault(Function(r) r.Kind <> RunKind.Undo)
        End If
        Dim last = _lastRunRecord
        If last Is Nothing OrElse Not last.Undoable OrElse IsUndoInFlight(last.FileDoRun) Then Return Nothing
        Return last
    End Function

    ' The list opened or fed last, else the one in a tab (the active panel first); Nothing when empty.
    Private Function MarkedWorkingList() As WorkingList
        Dim hosts = {ActiveHost, If(ActiveHost Is LeftHost, RightHost, LeftHost)}
        Dim places = New String() {_lastWorkingListPlace}.Concat(hosts.SelectMany(Function(h) h.State.Tabs.Select(Function(t) t.Folder)))
        For Each place In places.Where(AddressOf WorkingListStore.IsWorkingListPath)
            Dim list = WorkingLists.GetOrCreate(place)
            If list.Count > 0 Then Return list
        Next
        Return Nothing
    End Function

    Friend Sub RunCornerMark(item As BarItem)
        Select Case CornerSet.MarkId(item)
            Case CornerSet.JobsMark
                ShowQueues()
            Case CornerSet.UndoMark
                RunAction(Actions.Find("run.undo"))
            Case CornerSet.ListMark
                ShowMarkedWorkingList()
            Case CornerSet.DevicesMark
                OpenExternalControl()
            Case CornerSet.AdminMark
                ShowNote(ActiveHost, TT("corner.admin.note"))
            Case CornerSet.NetworkMark
                OpenFromCorner("ms-settings:network")
            Case CornerSet.DiskMark, CornerSet.LoadMark
                OpenFromCorner("taskmgr.exe")
            Case CornerSet.ClockMark
                ShowClockNote()
            Case CornerSet.AvailabilityMark
                OpenFromLamp()
            Case CornerSet.ClipMark
                ShowClipMenu()
            Case CornerSet.HistoryMark
                ShowClipboardHistory()
            Case CornerSet.LaunchesMark
                ShowLaunchMenu()
        End Select
        UpdateCornerMarks()
    End Sub

    ' Goes to the tab that already shows the list, else opens one in the active panel.
    Private Sub ShowMarkedWorkingList()
        Dim list = MarkedWorkingList()
        If list Is Nothing Then Return
        For Each host In {ActiveHost, If(ActiveHost Is LeftHost, RightHost, LeftHost)}
            Dim index = host.State.Tabs.FindIndex(Function(t) String.Equals(t.Folder, list.Place, StringComparison.OrdinalIgnoreCase))
            If index < 0 Then Continue For
            SetActive(host Is RightHost)
            host.SwitchTab(index)
            host.View.List.Focus()
            Return
        Next
        OpenWorkingList(ActiveHost, list)
    End Sub

End Class
