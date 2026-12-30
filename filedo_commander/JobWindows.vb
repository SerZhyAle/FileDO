Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Windows.Automation
Imports System.Windows.Threading

' The job details and the queue window of the jobs strip (FILEDO-0418). Both read what the strip reads (run
' cards and events files, JobStrip.vb) and refresh each second while open; the changes go to the host through the
' window's sink. Colours come from the window's palette roles, as the other small windows of Commander.

Public NotInheritable Class JobDetailsWindow

    ' The origin of a run (owner, schedule, agent, script) in the window's language; an unknown value stays as it is.
    Friend Shared Function OriginWord(origin As String, lang As String) As String
        Select Case If(origin, "").ToLowerInvariant()
            Case "owner", "schedule", "agent", "script" : Return CommanderText.T("origin." & origin.ToLowerInvariant(), lang)
            Case Else : Return origin
        End Select
    End Function

    ' The details as label/value rows: the command (redacted by FileDO on the card), state, place, who ran it,
    ' times, progress, result, run id and events file, then the problems the run wrote.
    Friend Shared Function Rows(w As CommanderWindow, job As StripJob) As List(Of KeyValuePair(Of String, String))
        Dim lang = w.LanguageCode
        Dim culture = CommanderWindow.CultureFor(lang)
        Dim T = Function(k As String) CommanderText.T(k, lang)
        Dim list As New List(Of KeyValuePair(Of String, String))()
        Dim add = Sub(k As String, v As String)
                      If Not String.IsNullOrEmpty(v) Then list.Add(New KeyValuePair(Of String, String)(T(k), v))
                  End Sub
        add("details.command", "filedo " & String.Join(" ", job.Args.Select(Function(a) ArgQuoting.EscapeArg(DevicePlace.DisplayPath(a, lang)))))
        add("details.state", w.StateWord(job))
        Dim place As String
        Select Case job.Place
            Case "queue" : place = String.Format(culture, T("strip.inQueue"), job.QueueName)
            Case "line" : place = T("strip.onLine")
            Case "now" : place = T("details.place.now")
            Case Else : place = ""
        End Select
        add("details.place", place)
        add("details.origin", OriginWord(job.Origin, lang))
        If job.StartedAt.HasValue Then add("details.started", job.StartedAt.Value.ToString("g", culture))
        If job.FinishedAt.HasValue Then add("details.ended", job.FinishedAt.Value.ToString("g", culture))
        Dim progress As New List(Of String)()
        If job.Percent >= 0 Then progress.Add(job.Percent.ToString(culture) & "%")
        If job.TotalItems > 0 Then progress.Add(job.DoneItems.ToString("N0", culture) & " / " & job.TotalItems.ToString("N0", culture))
        If job.TotalBytes > 0 Then progress.Add(CommanderWindow.BytePairText(job.DoneBytes, job.TotalBytes, culture, True))
        If job.SpeedBps > 0 Then progress.Add(CommanderWindow.SpeedText(job.SpeedBps, culture))
        If job.SecondsLeft >= 0 AndAlso Not job.Ended Then progress.Add(String.Format(culture, T("strip.left"), CommanderWindow.ClockText(TimeSpan.FromSeconds(job.SecondsLeft))))
        add("details.progress", String.Join("  -  ", progress))
        If job.Ended Then
            Dim result = job.Verdict
            If job.ExitCode.HasValue Then
                Dim exitText = String.Format(culture, T("details.exitCode"), job.ExitCode.Value)
                Dim reason = ReasonText(job.Reason, lang)
                result &= " (" & exitText & If(reason = "", "", ", " & reason) & ")"
            End If
            add("details.result", result.Trim())
        End If
        add("details.run", job.RunId)
        add("details.events", job.EventsPath)
        list.Add(New KeyValuePair(Of String, String)(T("details.problems"), If(job.Problems.Count = 0, T("details.noProblems"), String.Join(Environment.NewLine, job.Problems.Select(Function(p) DevicePlace.SanitizeText(p, lang))))))
        Return list
    End Function

    Private Shared Function ReasonText(reason As String, lang As String) As String
        If String.IsNullOrEmpty(reason) Then Return ""
        Dim key = "details.reason." & reason
        Dim text = CommanderText.T(key, lang)
        Return If(String.Equals(text, key, StringComparison.Ordinal), reason, text)
    End Function

    Public Shared Sub Show(owner As CommanderWindow, job As StripJob)
        Dim lang = owner.LanguageCode
        Dim role As Func(Of String, Brush) = AddressOf owner.Role
        Dim w = MakeWindow(CommanderText.T("details.title", lang), role)
        w.Owner = owner
        w.FontFamily = owner.FontFamily
        w.SizeToContent = SizeToContent.Manual
        w.ResizeMode = ResizeMode.CanResizeWithGrip
        w.Width = Math.Min(820, SystemParameters.WorkArea.Width * 0.6)
        w.Height = Math.Min(520, SystemParameters.WorkArea.Height * 0.6)
        Dim layout As New DockPanel() With {.Margin = New Thickness(10)}
        Dim close = MakeButton(CommanderText.T("info.close", lang), role)
        close.IsCancel = True
        close.IsDefault = True
        Dim stopButton = MakeButton(CommanderText.T("strip.menu.stop", lang), role)
        AddHandler stopButton.Click, Sub() owner.StopStripJob(job)
        Dim retry = MakeButton(CommanderText.T("details.retryFailed", lang), role)
        AddHandler retry.Click, Sub()
                                    owner.RetryFailed(job.Args, job.FailedList)
                                    w.Close()
                                End Sub
        Dim redo = MakeButton(CommanderText.T("details.clashes", lang), role)
        AddHandler redo.Click, Sub()
                                   w.Close()
                                   owner.RedoClashes(job.ClashList, ClashPlanner.DestinationOf(job.Args), ClashPlanner.IsMove(job.Args),
                                                         sourceArgs:=job.Args)
                               End Sub
        AutomationProperties.SetAutomationId(stopButton, "help:job-stop")
        ' FILEDO-1641: the details are modal, so they close before the non-modal progress window opens.
        Dim progressButton = MakeButton(CommanderText.T("details.showProgress", lang), role)
        progressButton.Visibility = If(JobProgressWindow.Offered(job), Visibility.Visible, Visibility.Collapsed)
        AddHandler progressButton.Click, Sub()
                                             w.Close()
                                             owner.ShowJobProgress(job.RunId)
                                         End Sub
        Dim buttons = ButtonRow(retry, redo, progressButton, stopButton, close)
        buttons.Children.Insert(0, CommanderHelp.DialogHelp(w, CommanderHelpContent.JobDetails, lang, role))
        DockPanel.SetDock(buttons, Dock.Bottom)
        layout.Children.Add(buttons)
        Dim box As New TextBox() With {.IsReadOnly = True, .TextWrapping = TextWrapping.Wrap,
                                       .VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
                                       .Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(box, w.Title)
        AutomationProperties.SetAutomationId(box, "help:job-rows")
        layout.Children.Add(box)
        w.Content = layout
        Dim fill = Sub()
                       Dim nextText = String.Join(Environment.NewLine, Rows(owner, job).Select(Function(r) r.Key & ": " & r.Value))
                       If Not String.Equals(box.Text, nextText, StringComparison.Ordinal) Then
                           Dim selStart = box.SelectionStart
                           Dim selLen = box.SelectionLength
                           Dim vOffset = box.VerticalOffset
                           box.Text = nextText
                           Dim maxLen = nextText.Length
                           box.SelectionStart = Math.Min(selStart, maxLen)
                           box.SelectionLength = Math.Min(selLen, Math.Max(0, maxLen - box.SelectionStart))
                           box.ScrollToVerticalOffset(vOffset)
                       End If
                       stopButton.IsEnabled = Not job.Ended
                       retry.Visibility = If(job.Ended AndAlso job.FailedList <> "", Visibility.Visible, Visibility.Collapsed)
                       redo.Visibility = If(job.Ended AndAlso job.ClashList <> "", Visibility.Visible, Visibility.Collapsed)
                   End Sub
        fill()
        Dim timer As New DispatcherTimer(DispatcherPriority.Background, w.Dispatcher) With {.Interval = TimeSpan.FromSeconds(1)}
        AddHandler timer.Tick, Sub()
                                   Dim fresh = owner.Feed.Find(job.RunId)
                                   If fresh IsNot Nothing Then job = fresh
                                   fill()
                               End Sub
        AddHandler w.Loaded, Sub()
                                 timer.Start()
                                 box.Focus()
                             End Sub
        AddHandler w.Closed, Sub() timer.Stop()
        w.ShowDialog()
    End Sub
End Class

' The named queues side by side with their jobs, and the lines of the disks; Hold and Start per queue.
Public NotInheritable Class QueueWindow

    ' The groups the window shows: "" for the disks' lines and the jobs that run now, then each named queue.
    Friend Shared Function Groups(w As CommanderWindow, jobs As IList(Of StripJob)) As List(Of KeyValuePair(Of String, List(Of StripJob)))
        Dim result As New List(Of KeyValuePair(Of String, List(Of StripJob)))()
        result.Add(New KeyValuePair(Of String, List(Of StripJob))("", jobs.Where(Function(j) j.QueueName = "").ToList()))
        Dim names = jobs.Where(Function(j) j.QueueName <> "").Select(Function(j) j.QueueName).ToList()
        names.AddRange(w.QueueNamesForWindow())
        For Each name In names.Distinct(StringComparer.OrdinalIgnoreCase)
            Dim n = name
            result.Add(New KeyValuePair(Of String, List(Of StripJob))(n, jobs.Where(Function(j) String.Equals(j.QueueName, n, StringComparison.OrdinalIgnoreCase)).ToList()))
        Next
        Return result
    End Function

    Public Shared Sub Show(owner As CommanderWindow)
        Dim lang = owner.LanguageCode
        Dim role As Func(Of String, Brush) = AddressOf owner.Role
        Dim w = MakeWindow(CommanderText.T("queues.title", lang), role)
        w.Owner = owner
        w.FontFamily = owner.FontFamily
        w.SizeToContent = SizeToContent.Manual
        w.ResizeMode = ResizeMode.CanResizeWithGrip
        w.Width = Math.Min(900, SystemParameters.WorkArea.Width * 0.6)
        w.Height = Math.Min(600, SystemParameters.WorkArea.Height * 0.7)
        Dim layout As New DockPanel() With {.Margin = New Thickness(10)}
        Dim close = MakeButton(CommanderText.T("info.close", lang), role)
        close.IsCancel = True
        Dim bottom = ButtonRow(close)
        bottom.Children.Insert(0, CommanderHelp.DialogHelp(w, CommanderHelpContent.Queues, lang, role))
        DockPanel.SetDock(bottom, Dock.Bottom)
        layout.Children.Add(bottom)
        Dim body As New StackPanel()
        Dim scroll As New ScrollViewer() With {.Content = body, .VerticalScrollBarVisibility = ScrollBarVisibility.Auto}
        layout.Children.Add(scroll)
        w.Content = layout
        Dim lastSig = ""
        Dim fill = Sub()
                       Dim groupsList = Groups(owner, owner.AllStripJobs())
                       Dim sigParts As New List(Of String)()
                       For Each g In groupsList
                           sigParts.Add(g.Key & ":" & If(g.Key <> "" AndAlso owner.QueueHeld(g.Key), "1", "0"))
                           For Each j In g.Value
                               sigParts.Add(j.RunId & "=" & owner.StripLineText(j))
                           Next
                       Next
                       Dim nextSig = String.Join(vbLf, sigParts)
                       If String.Equals(lastSig, nextSig, StringComparison.Ordinal) Then Return
                       lastSig = nextSig
                       Dim focusKey As String = Nothing
                       Dim focused = TryCast(Keyboard.FocusedElement, DependencyObject)
                       If focused IsNot Nothing AndAlso body.IsAncestorOf(focused) Then
                           Dim fe = TryCast(focused, FrameworkElement)
                           If fe IsNot Nothing AndAlso TypeOf fe.Tag Is String Then focusKey = CStr(fe.Tag)
                       End If
                       Dim vOffset = scroll.VerticalOffset
                       body.Children.Clear()
                       Dim toFocus As UIElement = Nothing
                       Dim named = False
                       For Each group In groupsList
                           Dim head As New DockPanel() With {.Margin = New Thickness(0, 8, 0, 2)}
                           Dim title As New TextBlock() With {.FontWeight = FontWeights.SemiBold, .Foreground = role("TextPrimary"), .VerticalAlignment = VerticalAlignment.Center,
                                                              .Text = If(group.Key = "", CommanderText.T("queues.lines", lang),
                                                                         String.Format(CultureInfo.CurrentCulture,
                                                                                       CommanderText.T(If(owner.QueueHeld(group.Key), "queues.queueHeld", "queues.queue"), lang), group.Key))}
                           If group.Key <> "" Then
                               Dim name = group.Key
                               Dim hold = MakeButton(CommanderText.T("queues.hold", lang), role)
                               hold.Tag = "hold:" & name
                               Dim start = MakeButton(CommanderText.T("queues.start", lang), role)
                               start.Tag = "start:" & name
                               hold.IsEnabled = Not owner.QueueHeld(name)
                               If focusKey = "hold:" & name Then toFocus = hold
                               If focusKey = "start:" & name Then toFocus = start
                               AutomationProperties.SetName(hold, CommanderText.T("queues.hold", lang).Replace("_", "") & " " & name)
                               AutomationProperties.SetName(start, CommanderText.T("queues.start", lang).Replace("_", "") & " " & name)
                               AddHandler hold.Click, Sub() owner.HoldQueue(name, True)
                               AddHandler start.Click, Sub() owner.HoldQueue(name, False)
                               For Each b In {start, hold}
                                   DockPanel.SetDock(b, Dock.Right)
                                   head.Children.Add(b)
                               Next
                           End If
                           ' FILEDO-0425: the first of each is what the help picture names.
                           If body.Children.Count = 0 Then AutomationProperties.SetAutomationId(title, "help:queue-lines")
                           If group.Key <> "" AndAlso Not named Then
                               named = True
                               AutomationProperties.SetAutomationId(title, "help:queue-named")
                               AutomationProperties.SetAutomationId(head.Children(1), "help:queue-hold")
                           End If
                           head.Children.Add(title)
                           body.Children.Add(head)
                           If group.Value.Count = 0 Then
                               body.Children.Add(New TextBlock() With {.Text = CommanderText.T("queues.empty", lang), .Foreground = role("TextSecondary"), .Margin = New Thickness(12, 0, 0, 0)})
                           End If
                           For Each job In group.Value
                               Dim j = job
                               Dim line As New TextBlock() With {.Text = owner.StripLineText(j), .Foreground = role("TextPrimary"), .Margin = New Thickness(12, 0, 0, 0),
                                                                 .TextTrimming = TextTrimming.CharacterEllipsis, .ContextMenu = owner.StripMenu(j)}
                               AutomationProperties.SetName(line, line.Text)
                               AddHandler line.MouseLeftButtonUp, Sub() owner.ShowJobDetails(j.RunId)
                               body.Children.Add(line)
                           Next
                       Next
                       scroll.ScrollToVerticalOffset(vOffset)
                       If toFocus IsNot Nothing Then toFocus.Focus()
                   End Sub
        Dim refill = Sub()
                         If Not body.Children.OfType(Of TextBlock)().Any(Function(t) t.ContextMenu IsNot Nothing AndAlso t.ContextMenu.IsOpen) Then fill()
                     End Sub
        fill()
        owner.ReadHostQueues(refill)
        Dim timer As New DispatcherTimer(DispatcherPriority.Background, w.Dispatcher) With {.Interval = TimeSpan.FromSeconds(2)}
        AddHandler timer.Tick, Sub() owner.ReadHostQueues(refill)
        AddHandler w.Loaded, Sub() timer.Start()
        AddHandler w.Closed, Sub() timer.Stop()
        w.ShowDialog()
    End Sub
End Class
