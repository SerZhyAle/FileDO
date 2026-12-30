Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives
Imports System.Windows.Threading

' The jobs strip (FILEDO-0418, FILEDO-0382 section 3 items 2, 7, 9 and 14): a thin strip under the panels, one
' line per job - never per file - with what it does, from where to where, its percent, speed and time left, or the
' time since its start when its program reports no progress, coloured by its state. It reads FileDO's run cards
' and events files each second (JobStrip.vb), so jobs of another Commander window and of scripts show too. It
' never takes the focus by itself and hides when empty; Ctrl+J (jobs.focus) moves the focus in and back.
Partial Public NotInheritable Class CommanderWindow

    Public Const StripMaxLines As Integer = 6

    Private _feed As JobFeed
    Private _strip As Border
    Private _stripRows As StackPanel
    Private _stripClear As Button
    Private _stripLines As New List(Of StripJob)()
    Private _stripShownCount As Integer
    Private _stripHasMoreRow As Boolean
    Private _stripIndex As Integer = -1
    Private _stripTimer As DispatcherTimer
    Private _stripMenuOpen As Boolean

    ' The run cards the strip reads; the self-test points it at a scratch folder.
    Friend Property Feed As JobFeed
        Get
            If _feed Is Nothing Then _feed = New JobFeed()
            Return _feed
        End Get
        Set(value As JobFeed)
            _feed = value
        End Set
    End Property

    Friend ReadOnly Property Strip As Border
        Get
            Return _strip
        End Get
    End Property

    Friend ReadOnly Property StripRows As StackPanel
        Get
            Return _stripRows
        End Get
    End Property

    Friend ReadOnly Property StripClearButton As Button
        Get
            Return _stripClear
        End Get
    End Property

    Friend ReadOnly Property StripLines As List(Of StripJob)
        Get
            Return _stripLines
        End Get
    End Property

    Friend ReadOnly Property StripFocused As Boolean
        Get
            Return _stripIndex >= 0
        End Get
    End Property

    ' The self-test runs the menu's host calls in place instead of off the window's thread.
    Friend Property StripActionsInline As Boolean

    Friend Function StripPinnedLines() As Integer
        Return If(_options Is Nothing, 0, Math.Clamp(_options.JobsStripLines, 0, StripMaxLines))
    End Function

    Private Function BuildStrip() As UIElement
        _stripRows = New StackPanel()
        _stripClear = RunButton("strip.clearDone")
        _stripClear.VerticalAlignment = VerticalAlignment.Top
        _stripClear.Margin = New Thickness(2, 0, 2, 0)
        _stripClear.Padding = New Thickness(8, 0, 8, 0)
        _stripClear.MinHeight = 0
        _stripClear.BorderThickness = New Thickness(1)
        _stripClear.Visibility = Visibility.Collapsed
        AddHandler _stripClear.Click, Sub()
                                          Feed.ClearDone()
                                          RefreshStrip()
                                      End Sub
        Dim stripLayout As New DockPanel() With {.LastChildFill = True}
        DockPanel.SetDock(_stripClear, Dock.Right)
        stripLayout.Children.Add(_stripClear)
        stripLayout.Children.Add(_stripRows)
        _strip = New Border() With {.Child = stripLayout, .Visibility = Visibility.Collapsed, .Focusable = False,
                                    .BorderThickness = New Thickness(0, 1, 0, 0), .BorderBrush = Role("Border")}
        AutomationProperties.SetName(_strip, TT("strip.name"))
        AddHandler _strip.MouseRightButtonUp, Sub(s, e)
                                                  If Not e.Handled Then
                                                      e.Handled = True
                                                      OpenEmptyStripMenu(_strip)
                                                  End If
                                              End Sub
        AddHandler _strip.LostKeyboardFocus, Sub()
                                                 If Not _strip.IsKeyboardFocusWithin AndAlso Not _stripMenuOpen AndAlso _stripIndex >= 0 Then LeaveStrip(False)
                                             End Sub
        DockPanel.SetDock(_strip, Dock.Bottom)
        ' Clicking Commander's own end notice of a job (its result on the run line) opens the job's details.
        AddHandler _runText.MouseLeftButtonUp, Sub()
                                                   Dim id = If(_run Is Nothing, _lastRecord?.HostRunId, Nothing)
                                                   If Not String.IsNullOrEmpty(id) Then ShowJobDetails(id)
                                               End Sub
        _stripTimer = New DispatcherTimer(DispatcherPriority.Background, Dispatcher) With {.Interval = TimeSpan.FromSeconds(1)}
        AddHandler _stripTimer.Tick, Sub() RefreshStripInBackground()
        AddHandler Loaded, Sub() _stripTimer.Start()
        AddHandler Closed, Sub() _stripTimer.Stop()
        Attach("jobs.focus", Sub(c) ToggleStripFocus())
        Attach("jobs.queues", Sub(c) ShowQueues())
        Return _strip
    End Function

    ' One beat: the cards and events read on, Commander's own words put on its own jobs, the lines painted.
    Friend Sub RefreshStrip()
        If _stripMenuOpen Then Return
        _stripReads += 1
        ShowStripLines(Feed.Read())
    End Sub

    ' The timer's beat reads the files off the window's thread (a long history of cards is parsed once, at the
    ' first beat) and paints on it; a beat still reading skips the next.
    Private _stripReading As Boolean
    ' Counts the direct reads: a beat that began before one of them read older cards and is not painted.
    Private _stripReads As Integer

    Friend ReadOnly Property StripReads As Integer
        Get
            Return _stripReads
        End Get
    End Property

    Private Sub RefreshStripInBackground()
        If _stripReading OrElse _stripMenuOpen Then Return
        _stripReading = True
        Dim feed0 = Feed
        Dim began = _stripReads
        Task.Run(Function() feed0.Read()).ContinueWith(
            Sub(t) Dispatcher.BeginInvoke(Sub()
                                              _stripReading = False
                                              If Not t.IsFaulted Then PaintStripBeat(t.Result, began)
                                          End Sub))
    End Sub

    Friend Sub PaintStripBeat(lines As List(Of StripJob), began As Integer)
        If began <> _stripReads OrElse _stripMenuOpen Then Return
        ShowStripLines(lines)
    End Sub

    ' Direct RunProcess runs (F7, Shift+F6, CopyAs, Attributes, Dates, ..) run filedo.exe outside the job
    ' host with their events file under Commander's run store and an empty host place; they already show on
    ' the run line, so showing their run card on the jobs strip duplicates it and leaks .chain.json.
    Friend Function IsOwnDirectRun(job As StripJob) As Boolean
        If job Is Nothing OrElse Not String.IsNullOrEmpty(job.Place) Then Return False
        If String.IsNullOrEmpty(job.EventsPath) Then Return False
        If _run IsNot Nothing Then
            Try
                Dim activeEvents = Path.GetFullPath(_run.Store.PathOf(_run.Record.Id, ".events.jsonl"))
                If String.Equals(Path.GetFullPath(job.EventsPath), activeEvents, StringComparison.OrdinalIgnoreCase) Then Return True
            Catch
            End Try
        End If
        If _runStore Is Nothing OrElse String.IsNullOrEmpty(_runStore.Folder) Then Return False
        If Not job.EventsPath.EndsWith(".events.jsonl", StringComparison.OrdinalIgnoreCase) Then Return False
        Try
            Dim runsRoot = Path.TrimEndingDirectorySeparator(Path.GetFullPath(_runStore.Folder)) & Path.DirectorySeparatorChar
            Dim ev = Path.GetFullPath(job.EventsPath)
            Return ev.StartsWith(runsRoot, StringComparison.OrdinalIgnoreCase)
        Catch
            Return False
        End Try
    End Function

    Private Function IsShownOnRunLine(job As StripJob) As Boolean
        Return job IsNot Nothing AndAlso job.State = StripState.Done AndAlso
               _run Is Nothing AndAlso _runLine IsNot Nothing AndAlso _runLine.Visibility = Visibility.Visible AndAlso
               _lastRecord IsNot Nothing AndAlso Not String.IsNullOrEmpty(_lastRecord.HostRunId) AndAlso
               String.Equals(_lastRecord.HostRunId, job.RunId, StringComparison.OrdinalIgnoreCase)
    End Function

    ' Jobs outlive the window: a job an earlier Commander started keeps the words of its run record. Cached
    ' per store and language (misses included, bounded) so strip repaints never scan the folder.
    Private _storedWords As Dictionary(Of String, String)
    Private _storedUndoTargets As Dictionary(Of Long, String)
    Private _storedWordsOf As RunStore
    Private _storedWordsLang As String

    Private Sub EnsureStripRecordCache()
        If _storedWords IsNot Nothing AndAlso _storedWordsOf Is _runStore AndAlso
           String.Equals(_storedWordsLang, LanguageCode, StringComparison.Ordinal) Then Return
        _storedWords = New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        _storedUndoTargets = New Dictionary(Of Long, String)()
        _storedWordsOf = _runStore
        _storedWordsLang = LanguageCode
    End Sub

    Private Function StoredWords(runId As String) As String
        If _runStore Is Nothing OrElse String.IsNullOrEmpty(runId) Then Return ""
        EnsureStripRecordCache()
        Dim words As String = Nothing
        If _storedWords.TryGetValue(runId, words) Then Return words
        words = ""
        Dim r = _runStore.FindLastByHostRunId(runId)
        If r IsNot Nothing Then
            ' The line of a running job names the item without its folder; so does this one.
            Dim name = Path.GetFileName(If(r.FirstItem, ""))
            If name <> "" Then r.FirstItem = name
            words = DescribeRecord(r)
        End If
        If _storedWords.Count >= 200 Then _storedWords.Clear()
        _storedWords(runId) = words
        Return words
    End Function

    Friend Sub ShowStripLines(lines As List(Of StripJob))
        Dim kept As New List(Of StripJob)()
        For Each line In lines
            If IsOwnDirectRun(line) Then Continue For
            Dim own = _jobs.FirstOrDefault(Function(t) String.Equals(t.Record.HostRunId, line.RunId, StringComparison.OrdinalIgnoreCase))
            ' FILEDO-0836: the settled words win over the running ones the line still carries from an earlier beat.
            Dim recent As String = Nothing
            If own IsNot Nothing Then
                line.Describe = own.Describe
            ElseIf Not String.IsNullOrEmpty(line.RunId) AndAlso _recentJobDescribes.TryGetValue(line.RunId, recent) Then
                line.Describe = recent
            Else
                ' A job of Commander's own (protecting, unpacking, 7-Zip, a phone) has no run record: it keeps the
                ' words it started with instead of a verb and a path.
                Dim stored = StoredWords(line.RunId)
                If stored <> "" Then line.Describe = stored
            End If
            If IsShownOnRunLine(line) Then Continue For
            kept.Add(line)
        Next
        _stripLines = kept
        PaintStrip()
    End Sub

    Private Function StripBrush(roleName As String, fallback As String) As Brush
        If _look IsNot Nothing Then Return _look.Brush(roleName)
        Return Role(fallback)
    End Function

    Friend Function StripInk(state As StripState) As Brush
        If _look Is Nothing Then Return Role("TextPrimary")
        Return ThemePalette.FrozenBrush(JobFeed.StateInk(_look, state))
    End Function

    Private Sub PaintStrip()
        Dim pinned = StripPinnedLines()
        If _stripLines.Count = 0 AndAlso pinned = 0 Then
            _strip.Visibility = Visibility.Collapsed
            _stripClear.Visibility = Visibility.Collapsed
            _stripRows.Children.Clear()
            _stripShownCount = 0
            _stripHasMoreRow = False
            If _stripIndex >= 0 Then LeaveStrip(True)
            Return
        End If
        _strip.Visibility = Visibility.Visible
        _strip.Background = StripBrush("jobs.surface", "SurfaceRaised")
        _stripClear.Content = TT("strip.clearDone")
        _stripClear.Background = Role("Control")
        _stripClear.Foreground = Role("TextPrimary")
        _stripClear.BorderBrush = Role("Border")
        _stripClear.Visibility = If(_stripLines.Any(Function(j) j.State = StripState.Done), Visibility.Visible, Visibility.Collapsed)
        Dim shown As List(Of StripJob)
        Dim more As Integer
        Dim hasMoreRow As Boolean
        Dim want As Integer
        If pinned = 0 Then
            shown = _stripLines.Take(StripMaxLines).ToList()
            more = _stripLines.Count - shown.Count
            hasMoreRow = more > 0
            want = shown.Count + If(hasMoreRow, 1, 0)
        Else
            want = pinned
            If _stripLines.Count <= pinned Then
                shown = _stripLines.ToList()
                more = 0
                hasMoreRow = False
            ElseIf pinned = 1 Then
                shown = _stripLines.Take(1).ToList()
                more = _stripLines.Count - 1
                hasMoreRow = False
            Else
                shown = _stripLines.Take(pinned - 1).ToList()
                more = _stripLines.Count - shown.Count
                hasMoreRow = True
            End If
        End If
        _stripShownCount = shown.Count
        _stripHasMoreRow = hasMoreRow
        While _stripRows.Children.Count > want
            _stripRows.Children.RemoveAt(_stripRows.Children.Count - 1)
        End While
        While _stripRows.Children.Count < want
            Dim row As New TextBlock() With {.Padding = New Thickness(6, 2, 6, 2), .TextTrimming = TextTrimming.CharacterEllipsis}
            Dim index = _stripRows.Children.Count
            AddHandler row.MouseLeftButtonUp, Sub(s, e)
                                                  e.Handled = True
                                                  If index < _stripShownCount Then
                                                      ShowJobDetails(_stripLines(index).RunId)
                                                  ElseIf _stripHasMoreRow AndAlso index = _stripShownCount Then
                                                      ShowQueues()
                                                  End If
                                              End Sub
            AddHandler row.MouseRightButtonUp, Sub(s, e)
                                                   e.Handled = True
                                                   If index < _stripShownCount Then
                                                       OpenStripMenu(_stripLines(index), DirectCast(s, UIElement))
                                                   Else
                                                       OpenEmptyStripMenu(DirectCast(s, UIElement))
                                                   End If
                                               End Sub
            _stripRows.Children.Add(row)
        End While
        If shown.Count = 0 AndAlso _stripIndex >= 0 Then
            LeaveStrip(True)
        ElseIf _stripIndex >= shown.Count Then
            _stripIndex = shown.Count - 1
        End If
        For i = 0 To shown.Count - 1
            Dim row = DirectCast(_stripRows.Children(i), TextBlock)
            Dim text = StripLineText(shown(i))
            If pinned = 1 AndAlso more > 0 Then text &= "  (+" & more.ToString(CultureFor(LanguageCode)) & ")"
            row.Text = text
            AutomationProperties.SetName(row, row.Text)
            If i = 0 Then AutomationProperties.SetAutomationId(row, "help:jobs-line")
            If i = _stripIndex Then
                row.Background = StripBrush("cursor.bar", "Accent")
                row.Foreground = StripBrush("cursor.text", "TextOnAccent")
            Else
                row.Background = Brushes.Transparent
                row.Foreground = StripInk(shown(i).State)
            End If
        Next
        Dim nextRow = shown.Count
        If hasMoreRow Then
            Dim last = DirectCast(_stripRows.Children(nextRow), TextBlock)
            last.Text = TF("strip.more", more)
            AutomationProperties.SetName(last, last.Text)
            last.Background = Brushes.Transparent
            last.Foreground = StripBrush("jobs.text", "TextPrimary")
            nextRow += 1
        End If
        For i = nextRow To want - 1
            Dim blank = DirectCast(_stripRows.Children(i), TextBlock)
            blank.Text = " "
            AutomationProperties.SetName(blank, "")
            blank.Background = Brushes.Transparent
            blank.Foreground = StripBrush("jobs.text", "TextPrimary")
        Next
    End Sub

    ' ---- the words of a line ----------------------------------------------------------------------

    Friend Shared Function ClockText(span As TimeSpan) As String
        If span < TimeSpan.Zero Then span = TimeSpan.Zero
        Return If(span.TotalHours >= 1, span.ToString("h\:mm\:ss", CultureInfo.InvariantCulture), span.ToString("m\:ss", CultureInfo.InvariantCulture))
    End Function

    Friend Shared Function CultureFor(code As String) As CultureInfo
        Try
            Return CultureInfo.GetCultureInfo(code)
        Catch
            Return CultureInfo.InvariantCulture
        End Try
    End Function

    Friend Shared Function SpeedText(bytesPerSecond As Double, Optional culture As CultureInfo = Nothing) As String
        Dim units = {"B/s", "KB/s", "MB/s", "GB/s"}
        Dim v = bytesPerSecond
        Dim u = 0
        While v >= 1024 AndAlso u < units.Length - 1
            v /= 1024
            u += 1
        End While
        Return v.ToString(If(u = 0, "0", "0.0"), If(culture, CultureInfo.CurrentCulture)) & " " & units(u)
    End Function

    ' What a job does: Commander's own words for its own job, else the verb with from and to.
    Friend Function StripWhat(job As StripJob) As String
        If job.Describe <> "" Then Return DevicePlace.SanitizeText(job.Describe, LanguageCode)
        If String.Equals(job.Verb, "undo", StringComparison.OrdinalIgnoreCase) Then
            Dim undoNum As Long
            If job.Args.Count >= 2 AndAlso Long.TryParse(job.Args(1), NumberStyles.Integer, CultureInfo.InvariantCulture, undoNum) AndAlso
               undoNum > 0 AndAlso _runStore IsNot Nothing Then
                EnsureStripRecordCache()
                Dim target As String = Nothing
                If Not _storedUndoTargets.TryGetValue(undoNum, target) Then
                    Dim orig = _runStore.FindLastByFileDoRun(undoNum)
                    target = If(orig IsNot Nothing, UndoTargetText(orig), "")
                    If _storedUndoTargets.Count >= 200 Then _storedUndoTargets.Clear()
                    _storedUndoTargets(undoNum) = target
                End If
                If target <> "" Then Return If(job.State = StripState.Done, TF("run.undo.done", target), TF("run.undo.doing", target))
            End If
            Return If(job.State = StripState.Done, TT("run.undo.doneGeneric"), TT("run.undo"))
        End If
        Dim from As String
        If job.ItemsFrom <> "" Then
            If job.TotalItems > 0 Then
                from = TF("strip.items." & CommanderText.PluralForm(job.TotalItems, LanguageCode), job.TotalItems)
            Else
                from = Path.GetFileName(job.ItemsFrom)
            End If
        Else
            from = job.PathArgs().FirstOrDefault()
        End If
        If String.Equals(job.Verb, "chain", StringComparison.OrdinalIgnoreCase) Then
            Dim chainDest = DevicePlace.DisplayPath(job.Destination, LanguageCode)
            Dim label = TT("chain.title")
            If Not String.IsNullOrEmpty(from) AndAlso from.EndsWith(ChainFiles.Ending, StringComparison.OrdinalIgnoreCase) Then
                Return If(chainDest <> "", label & " -> " & chainDest, label)
            End If
            Dim shownFrom = DevicePlace.DisplayPath(from, LanguageCode)
            If Not String.IsNullOrEmpty(shownFrom) Then label &= " " & shownFrom
            Return If(chainDest <> "" AndAlso Not String.Equals(job.Destination, from, StringComparison.OrdinalIgnoreCase), label & " -> " & chainDest, label)
        End If
        Dim text = If(job.Verb = "", job.RunId, job.Verb)
        If Not String.IsNullOrEmpty(from) Then text &= " " & DevicePlace.DisplayPath(from, LanguageCode)
        Dim dest = job.Destination
        If dest <> "" AndAlso Not String.Equals(dest, from, StringComparison.OrdinalIgnoreCase) Then text &= " -> " & DevicePlace.DisplayPath(dest, LanguageCode)
        Return DevicePlace.SanitizeText(text, LanguageCode)
    End Function

    ' FileDO's "Step i of N: verb" in the window's language.
    Private Function ChainStepWords(text As String) As String
        Dim m = System.Text.RegularExpressions.Regex.Match(text, "^Step (\d+) of (\d+): (.+)$")
        Return If(m.Success, TF("chain.stepNow", m.Groups(1).Value, m.Groups(2).Value, m.Groups(3).Value), text)
    End Function

    Friend Shared Function BytePairText(doneBytes As Long, totalBytes As Long, culture As CultureInfo, spaced As Boolean) As String
        Dim sep = If(spaced, " / ", "/")
        If totalBytes >= 1048576L Then
            Return (doneBytes / 1048576.0).ToString("0.#", culture) & sep & (totalBytes / 1048576.0).ToString("0.#", culture) & " MB"
        End If
        If totalBytes >= 1024L Then
            Return (doneBytes / 1024.0).ToString("0.#", culture) & sep & (totalBytes / 1024.0).ToString("0.#", culture) & " KB"
        End If
        Return doneBytes.ToString("0", culture) & sep & totalBytes.ToString("0", culture) & " B"
    End Function

    Friend Function StateWord(job As StripJob) As String
        ' The tray marks a cut-off job that cannot continue (FILEDO-0423): it waits for the owner to run it again.
        If job.Interrupted OrElse job.Reason = "interrupted" Then Return TT("strip.state.interrupted")
        Select Case job.State
            Case StripState.Running
                If String.Equals(job.TransferPhase, "receiving", StringComparison.Ordinal) Then Return TT("strip.phase.receiving")
                If String.Equals(job.TransferPhase, "sending", StringComparison.Ordinal) Then Return TT("strip.phase.sending")
                Return TT("strip.state.running")
            Case StripState.Waiting : Return TT("strip.state.waiting")
            Case StripState.Done
                If String.Equals(job.Reason, "stored", StringComparison.OrdinalIgnoreCase) Then Return TT("prog.share.stored")
                If String.Equals(job.Reason, "delivered", StringComparison.OrdinalIgnoreCase) Then Return TT("prog.share.delivered")
                Return TT("strip.state.done")
            Case StripState.Stopped : Return TT("strip.state.stopped")
            Case Else : Return TT("strip.state.problems")
        End Select
    End Function

    ' One line: what, the state word (colour is never the only cue), then percent, files, bytes, speed and time left - or the
    ' time since the start when the job reports no progress - or where a waiting job waits.
    Friend Function StripLineText(job As StripJob) As String
        If job.State = StripState.Problems AndAlso job.ClashCount > 0 AndAlso job.FailedList = "" Then
            Return TF("run.kept", StripWhat(job), job.ClashCount.ToString(CultureFor(LanguageCode)))
        End If
        Dim parts As New List(Of String) From {StripWhat(job), StateWord(job)}
        If job.State = StripState.Running AndAlso job.ChainStep <> "" Then parts.Add(ChainStepWords(job.ChainStep))
        Select Case job.State
            Case StripState.Waiting
                If job.Reason = "waiting-for-disk" Then
                    parts.Add(TT("strip.forDisk"))
                ElseIf String.Equals(job.Place, "queue", StringComparison.OrdinalIgnoreCase) AndAlso job.QueueName <> "" Then
                    parts.Add(TF("strip.inQueue", job.QueueName))
                ElseIf String.Equals(job.Place, "line", StringComparison.OrdinalIgnoreCase) Then
                    parts.Add(TT("strip.onLine"))
                End If
            Case StripState.Running
                Dim culture = CultureFor(LanguageCode)
                If job.Percent >= 0 Then parts.Add(job.Percent.ToString(culture) & "%")
                If job.TotalItems > 0 Then parts.Add(String.Format(culture, TT("jobprog.files"), job.DoneItems, job.TotalItems))
                If job.TotalBytes > 0 Then parts.Add(BytePairText(job.DoneBytes, job.TotalBytes, culture, False))
                If job.SpeedBps > 0 Then parts.Add(SpeedText(job.SpeedBps, culture))
                If job.SecondsLeft >= 0 Then
                    parts.Add(TF("strip.left", ClockText(TimeSpan.FromSeconds(job.SecondsLeft))))
                ElseIf job.Percent < 0 AndAlso job.StartedAt.HasValue Then
                    parts.Add(TF("strip.since", ClockText(Feed.Clock.Invoke() - job.StartedAt.Value)))
                End If
            Case StripState.Problems
                ' FILEDO-0581: an ended job with problems says why; a 0% that never moved says nothing.
                If job.Percent > 0 Then parts.Add(job.Percent.ToString(CultureFor(LanguageCode)) & "%")
                Dim why = job.Problems.LastOrDefault(Function(p) Not String.IsNullOrWhiteSpace(p))
                If why IsNot Nothing Then parts.Add(DevicePlace.SanitizeText(why, LanguageCode))
            Case Else
                If job.Percent >= 0 Then parts.Add(job.Percent.ToString(CultureFor(LanguageCode)) & "%")
        End Select
        Return String.Join("  -  ", parts)
    End Function

    ' ---- the focus key ----------------------------------------------------------------------------

    Friend Sub ToggleStripFocus()
        If _stripIndex >= 0 Then
            LeaveStrip(True)
            Return
        End If
        If _stripLines.Count = 0 Then RefreshStrip()
        If _stripLines.Count = 0 Then Return
        _stripIndex = 0
        _strip.Focusable = True
        PaintStrip()
        Keyboard.Focus(_strip)
    End Sub

    Private Sub LeaveStrip(toPanel As Boolean)
        _stripIndex = -1
        _strip.Focusable = False
        If _stripLines.Count > 0 Then PaintStrip()
        If toPanel Then ReturnToPanel()
    End Sub

    ' The keys while the strip has the focus: Up and Down pick a line, Enter its details, the menu key or
    ' Shift+F10 its menu, Delete stops it, Esc and Tab go back; chords still reach the window (Ctrl+J returns).
    Friend Function StripKey(key As Key, modifiers As ModifierKeys) As Boolean
        Dim count = _stripShownCount
        If count = 0 Then
            LeaveStrip(True)
            Return True
        End If
        Dim current = _stripLines(Math.Min(Math.Max(_stripIndex, 0), count - 1))
        If modifiers = ModifierKeys.Shift AndAlso key = Key.F10 Then
            OpenStripMenu(current, _stripRows.Children(_stripIndex))
            Return True
        End If
        If modifiers <> ModifierKeys.None Then Return HandleWindowKey(key, modifiers)
        Select Case key
            Case Key.Up
                _stripIndex = Math.Max(0, _stripIndex - 1)
                PaintStrip()
            Case Key.Down
                _stripIndex = Math.Min(count - 1, _stripIndex + 1)
                PaintStrip()
            Case Key.Home
                _stripIndex = 0
                PaintStrip()
            Case Key.End
                _stripIndex = count - 1
                PaintStrip()
            Case Key.Enter
                ShowJobDetails(current.RunId)
            Case Key.Apps
                OpenStripMenu(current, _stripRows.Children(_stripIndex))
            Case Key.Delete
                StopStripJob(current)
            Case Key.Escape, Key.Tab
                LeaveStrip(True)
        End Select
        Return True
    End Function

    ' ---- the line menu ----------------------------------------------------------------------------

    Private Sub OpenStripMenu(job As StripJob, target As UIElement)
        Dim menu = StripMenu(job)
        menu.PlacementTarget = target
        menu.Placement = PlacementMode.Top
        _stripMenuOpen = True
        AddHandler menu.Closed, Sub()
                                    _stripMenuOpen = False
                                    If _stripIndex >= 0 Then Keyboard.Focus(_strip)
                                End Sub
        menu.IsOpen = True
    End Sub

    Private Function StripHeightMenu() As MenuItem
        Dim heightItem As New MenuItem() With {.Header = TT("strip.menu.height"), .Tag = "strip.menu.height"}
        Dim current = StripPinnedLines()
        For n = 0 To StripMaxLines
            Dim count = n
            Dim key = "layout.jobsStripLines." & count.ToString(CultureInfo.InvariantCulture)
            Dim choice As New MenuItem() With {
                .Header = TT(key),
                .IsCheckable = True,
                .IsChecked = (current = count),
                .Tag = key
            }
            AddHandler choice.Click, Sub() SetLookNumber(LookOptions.JobsStripLinesSetting, count)
            heightItem.Items.Add(choice)
        Next
        Return heightItem
    End Function

    Friend Function StripEmptyMenu() As ContextMenu
        Dim menu As New ContextMenu()
        AutomationProperties.SetName(menu, TT("strip.name"))
        menu.Items.Add(StripHeightMenu())
        menu.Items.Add(New Separator())
        Dim queues As New MenuItem() With {.Header = TT("strip.menu.queues"), .Tag = "strip.menu.queues"}
        AddHandler queues.Click, Sub() ShowQueues()
        menu.Items.Add(queues)
        Return menu
    End Function

    Private Sub OpenEmptyStripMenu(target As UIElement)
        Dim menu = StripEmptyMenu()
        menu.PlacementTarget = target
        menu.Placement = PlacementMode.Top
        _stripMenuOpen = True
        AddHandler menu.Closed, Sub() _stripMenuOpen = False
        menu.IsOpen = True
    End Sub

    ' The menu of one line; only what fits the job's state is offered.
    Friend Function StripMenu(job As StripJob) As ContextMenu
        Dim menu As New ContextMenu()
        AutomationProperties.SetName(menu, StripWhat(job))
        Dim add = Sub(key As String, run As Action)
                      Dim item As New MenuItem() With {.Header = TT(key), .Tag = key}
                      AddHandler item.Click, Sub() run()
                      menu.Items.Add(item)
                  End Sub
        Dim state = job.State
        If state = StripState.Running OrElse state = StripState.Waiting Then add("strip.menu.stop", Sub() StopStripJob(job))
        If job.Cancel Is Nothing AndAlso (state = StripState.Stopped OrElse (job.Interrupted AndAlso job.StopPath <> "")) Then
            add("strip.menu.continue", Sub() HostChange(Function(s) s.ContinueJob(job.RunId),
                                                        Sub(a) ShowNote(ActiveHost, TF("strip.continued", a.RunId))))
        End If
        If state = StripState.Waiting Then
            add("strip.menu.startNow", Sub() HostChange(Function(s) s.StartNow(job.RunId), Nothing))
            add("strip.menu.move", Sub()
                                       Dim choice = AskQueue()
                                       If choice Is Nothing Then Return
                                       HostChange(Function(s) s.MoveJob(job.RunId, choice.QueueName), Nothing)
                                   End Sub)
        End If
        If state = StripState.Problems Then add("strip.menu.problems", Sub() ShowJobDetails(job.RunId))
        If job.Ended AndAlso job.FailedList <> "" Then add("details.retryFailed", Sub() RetryFailed(job.Args, job.FailedList))
        If job.Ended AndAlso job.ClashList <> "" Then
            add("details.clashes", Sub() RedoClashes(job.ClashList, ClashPlanner.DestinationOf(job.Args), ClashPlanner.IsMove(job.Args),
                                                      sourceArgs:=job.Args))
        End If
        If JobProgressWindow.Offered(job) Then add("strip.menu.progress", Sub() ShowJobProgress(job.RunId))
        add("strip.menu.details", Sub() ShowJobDetails(job.RunId))
        Dim dest = job.Destination
        If dest <> "" Then
            add("strip.menu.destination", Sub()
                                              Dim folder = If(Directory.Exists(dest), dest, Path.GetDirectoryName(dest))
                                              If Not String.IsNullOrEmpty(folder) AndAlso Directory.Exists(folder) Then ActiveHost.NavigateTo(folder)
                                          End Sub)
        End If
        If job.Ended Then
            add("strip.menu.remove", Sub()
                                         Feed.Remove(job.RunId)
                                         RefreshStrip()
                                     End Sub)
        End If
        menu.Items.Add(New Separator())
        menu.Items.Add(StripHeightMenu())
        add("strip.menu.queues", Sub() ShowQueues())
        Return menu
    End Function

    ' Stop through the host; a job the host does not hold (a script's own run) gets its stop file directly
    ' (CLI-EVENT-STREAM rules 14 and 15), as `filedo job stop --id` does.
    Friend Sub StopStripJob(job As StripJob)
        If job.Cancel IsNot Nothing Then
            job.Cancel.Cancel()
            Return
        End If
        HostChange(Function(s) s.StopJob(job.RunId), Nothing,
                   Function(a)
                       If a IsNot Nothing AndAlso (a.NoHost OrElse a.Reason = "unknown-run") AndAlso job.StopPath <> "" Then
                           Try
                               File.WriteAllText(job.StopPath, "stop")
                               Return True
                           Catch
                           End Try
                       End If
                       Return False
                   End Function)
    End Sub

    ' One call to the host off the window's thread; a refusal is said in the panel's info line.
    Private Sub HostChange(call0 As Func(Of IJobSink, JobAnswer), done As Action(Of JobAnswer),
                           Optional fallback As Func(Of JobAnswer, Boolean) = Nothing)
        Dim sink = JobSink
        Dim finish = Sub(a As JobAnswer)
                         If a IsNot Nothing AndAlso a.Accepted Then
                             done?.Invoke(a)
                         ElseIf fallback Is Nothing OrElse Not fallback(a) Then
                             ShowNote(ActiveHost, TF("strip.hostSaid", If(a?.Message, If(a?.Reason, ""))))
                         End If
                         RefreshStrip()
                     End Sub
        If StripActionsInline Then
            finish(call0(sink))
            Return
        End If
        Task.Run(Function() call0(sink)).ContinueWith(Sub(t) Dispatcher.BeginInvoke(Sub() finish(If(t.IsFaulted, Nothing, t.Result))))
    End Sub

    Friend Sub ShowJobDetails(runId As String)
        Dim job = Feed.Find(runId)
        If job Is Nothing Then
            RefreshStrip()
            job = Feed.Find(runId)
        End If
        If job Is Nothing Then Return
        JobDetailsWindow.Show(Me, job)
    End Sub

    ' FILEDO-1641: the non-modal progress window of one copy or move job.
    Friend Sub ShowJobProgress(runId As String)
        Dim job = Feed.Find(runId)
        If job Is Nothing Then
            RefreshStrip()
            job = Feed.Find(runId)
        End If
        If job Is Nothing Then Return
        JobProgressWindow.Show(Me, job)
    End Sub

    ' FILEDO-1642: looks once, a second after the start, so that a small copy flashes nothing.
    Private Sub OpenProgressLater(record As RunRecord, place As JobPlace, kind As RunKind)
        If Not JobProgressWindow.OpensByItself(ProgressWindowOn(), place, kind, True) Then Return
        Dim runId = record.HostRunId
        If String.IsNullOrEmpty(runId) Then Return
        Dim timer As New DispatcherTimer(DispatcherPriority.Background, Dispatcher) With {.Interval = JobProgressWindow.OpenAfter}
        AddHandler timer.Tick, Sub()
                                   timer.Stop()
                                   If Not IsLoaded OrElse Not _jobs.Any(Function(j) j.Record Is record) Then Return
                                   Feed.Read()
                                   Dim job = Feed.Find(runId)
                                   If job Is Nothing OrElse
                                      Not JobProgressWindow.OpensByItself(ProgressWindowOn(), place, kind, Not job.Ended) Then Return
                                   JobProgressWindow.Show(Me, job, byItself:=True)
                               End Sub
        timer.Start()
    End Sub

    ' Opens the progress window after the same 1-second delay for an in-process remote copy or move.
    Private Sub OpenLocalProgressLater(job As StripJob, place As JobPlace, kind As RunKind)
        If job Is Nothing OrElse CommanderSettings.HeadlessForTest OrElse
           Not JobProgressWindow.OpensByItself(ProgressWindowOn(), place, kind, True) Then Return
        Dim timer As New DispatcherTimer(DispatcherPriority.Background, Dispatcher) With {.Interval = JobProgressWindow.OpenAfter}
        AddHandler timer.Tick, Sub()
                                   timer.Stop()
                                   If Not IsLoaded OrElse job.Ended OrElse
                                      Not JobProgressWindow.OpensByItself(ProgressWindowOn(), place, kind, True) Then Return
                                   JobProgressWindow.Show(Me, job, byItself:=True)
                               End Sub
        timer.Start()
    End Sub

    Friend Sub ShowQueues()
        Feed.Read()
        QueueWindow.Show(Me)
    End Sub

    ' Every job the feed knows, for the queue window: running, waiting and the ended lines still shown.
    Friend Function AllStripJobs() As List(Of StripJob)
        Return Feed.Read()
    End Function

    Friend Sub HoldQueue(name As String, held As Boolean)
        ' FILEDO-0421: the hold is the owner's setting; releasing with no host running has nothing to release.
        StoreQueueHeld(name, held)
        HostChange(Function(s) s.HoldQueue(name, held), Sub(a) ReadHostQueues(Nothing),
                   Function(a) Not held AndAlso a IsNot Nothing AndAlso a.NoHost)
    End Sub

    ' The host's named queues as last read (`data.queues` of `job list`, FILEDO-0486); empty until read.
    Private _hostQueues As New List(Of HostQueue)()

    Friend ReadOnly Property HostQueuesShown As List(Of HostQueue)
        Get
            Return _hostQueues
        End Get
    End Property

    ' Reads the host's queues off the window's thread, then calls done on it; a host that does not answer keeps the
    ' last list.
    Friend Sub ReadHostQueues(done As Action)
        Dim sink = JobSink
        Dim store = Sub(list As List(Of HostQueue))
                        If list IsNot Nothing Then _hostQueues = list
                        done?.Invoke()
                    End Sub
        If StripActionsInline Then
            store(sink.Queues())
            Return
        End If
        Task.Run(Function() sink.Queues()).ContinueWith(Sub(t) Dispatcher.BeginInvoke(Sub() store(If(t.IsFaulted, Nothing, t.Result))))
    End Sub

    Friend Function QueueHeld(name As String) As Boolean
        Return _hostQueues.Any(Function(q) q.Held AndAlso String.Equals(q.Name, name, StringComparison.OrdinalIgnoreCase))
    End Function

    Friend Function QueueNamesForWindow() As List(Of String)
        Dim names = _stripLines.Where(Function(j) j.QueueName <> "").Select(Function(j) j.QueueName).ToList()
        names.AddRange(_hostQueues.Select(Function(q) q.Name))
        names.AddRange(UsedQueues())
        Return names.Distinct(StringComparer.OrdinalIgnoreCase).ToList()
    End Function
End Class
