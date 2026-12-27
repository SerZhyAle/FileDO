Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text

' The jobs strip in filedo_commander.exe --selftest (FILEDO-0418). Static rows on the scratch folder: a run card
' and an events file stand in for a Background copy the host runs, a recording sink for the host itself, so no
' job reaches a real host. They prove the line (percent and time left reaching 100 and the done colour), that a
' second window shows the same line, Stop and Continue later from the line's menu, that the strip hides when
' empty, the focus key in and back, the time since the start of a job without progress, an interrupted run,
' and that every state ink keeps 4.5:1 in every built-in scheme and in high contrast.
Friend Module SelfTestJobStrip

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private Sub WriteCard(dir As String, id As String, state As String, events As String, Optional verdict As String = "",
                          Optional place As String = "line", Optional queue As String = "", Optional pid As Integer = 0,
                          Optional verb As String = "copy", Optional args As String() = Nothing, Optional clashList As String = "")
        Directory.CreateDirectory(dir)
        Dim argList = If(args, {"copy", "C:\src\a.txt", "D:\dst"})
        Dim b As New StringBuilder()
        b.Append("{""schemaVersion"":1,""runId"":""").Append(id).Append(""",""verb"":""").Append(verb).Append(""",""state"":""").Append(state)
        b.Append(""",""startedAt"":""").Append(DateTimeOffset.Now.AddSeconds(-30).ToString("yyyy-MM-ddTHH:mm:sszzz", Globalization.CultureInfo.InvariantCulture))
        b.Append(""",""pid"":").Append(pid).Append(",""eventsPath"":").Append(Json(events)).Append(",""stopPath"":").Append(Json(events & ".stop"))
        b.Append(",""origin"":""owner"",""place"":""").Append(place).Append(""",""queue"":""").Append(queue).Append(""",""args"":[")
        b.Append(String.Join(",", argList.Select(Function(a) Json(a)))).Append("]")
        If state = "done" Then
            b.Append(",""finishedAt"":""").Append(DateTimeOffset.Now.ToString("yyyy-MM-ddTHH:mm:sszzz", Globalization.CultureInfo.InvariantCulture))
            b.Append(""",""verdict"":""").Append(verdict).Append(""",""exitCode"":").Append(If(verdict = "Passed", 0, 16))
        End If
        If clashList <> "" Then b.Append(",""clashList"":").Append(Json(clashList))
        b.Append("}")
        Dim card = Path.Combine(dir, id & ".json")
        File.WriteAllText(card, b.ToString(), New UTF8Encoding(False))
        ' The feed re-reads a card when its time or length changes; a rewrite within one tick must still count.
        File.SetLastWriteTimeUtc(card, DateTime.UtcNow.AddSeconds(Directory.GetFiles(dir).Length))
    End Sub

    Private Function Json(s As String) As String
        Return """" & s.Replace("\", "\\").Replace("""", "\""") & """"
    End Function

    Private Sub Progress(events As String, done As Long, total As Long, left As Double)
        File.AppendAllText(events, "{""schemaVersion"":1,""kind"":""progress"",""data"":{""doneBytes"":" & done & ",""totalBytes"":" & total &
                                   ",""doneItems"":1,""totalItems"":1,""speedBps"":1048576,""secondsLeft"":" & left.ToString(Globalization.CultureInfo.InvariantCulture) & "}}" & vbLf)
    End Sub

    ' FILEDO-1641: recorded event lines of a copy, read by the feed: the rows of the files and the job's total.
    Friend Sub ProgressFiles()
        Dim job As New StripJob() With {.RunId = "files", .Verb = "copy", .CardState = "running"}
        Dim head = "{""schemaVersion"":1,""kind"":""progress"",""data"":{""doneItems"":"
        JobFeed.ReadEvent(job, head & "0,""totalItems"":5,""doneBytes"":10,""totalBytes"":500}}")
        Dim silent = Not job.Files.Reported AndAlso job.Files.Rows(False).Count = 0
        JobFeed.ReadEvent(job, head & "0,""totalItems"":5,""doneBytes"":60,""totalBytes"":500,""files"":[" &
                               "{""name"":""a.bin"",""doneBytes"":50,""totalBytes"":100,""state"":""copying""}," &
                               "{""name"":""b.bin"",""doneBytes"":10,""totalBytes"":100,""state"":""copying""},{""state"":""done""}]}}")
        Dim copying = String.Join(";", job.Files.Rows(False).Select(Function(r) r.Name & " " & r.State & " " & r.Percent))
        JobFeed.ReadEvent(job, head & "3,""totalItems"":5,""doneBytes"":320,""totalBytes"":500,""filesOmitted"":1,""files"":[" &
                               "{""name"":""b.bin"",""doneBytes"":20,""totalBytes"":100,""state"":""copying""}," &
                               "{""name"":""a.bin"",""doneBytes"":100,""totalBytes"":100,""state"":""done""}," &
                               "{""name"":""c.bin"",""doneBytes"":0,""totalBytes"":100,""state"":""failed""}," &
                               "{""name"":""d.bin"",""totalBytes"":100,""state"":""skipped""}]}}")
        ' An event without the members says nothing about files.
        JobFeed.ReadEvent(job, head & "3,""totalItems"":5,""doneBytes"":330,""totalBytes"":500}}")
        Dim rows = job.Files.Rows(False)
        Dim after = String.Join(";", rows.Select(Function(r) r.Name & " " & r.State & " " & r.Percent))
        Check("jobs:progress-file-rows", silent AndAlso job.Files.Reported AndAlso copying = "a.bin copying 50;b.bin copying 10" AndAlso
                                         after = "b.bin copying 20;d.bin skipped 0;c.bin failed 0;a.bin done 100" AndAlso
                                         job.Files.NotListed(job.TotalItems, rows.Count) = 1, copying & " | " & after)
        Dim total = JobProgressWindow.TotalText(job, "en")
        Check("jobs:progress-total", job.Percent = 66 AndAlso job.DoneItems = 3 AndAlso job.TotalItems = 5 AndAlso job.DoneBytes = 330 AndAlso
                                     total = "66%  -  Files: 3 of 5  -  330 B / 500 B", total)
        For i = 1 To JobFiles.EndedKept + 5
            JobFeed.ReadEvent(job, head & "3,""totalItems"":1000,""files"":[{""name"":""n" & i & """,""state"":""done""}]}}")
        Next
        Dim tail = job.Files.Rows(True)
        Check("jobs:progress-tail-bounded", tail.Count = JobFiles.EndedKept AndAlso tail(0).Name = "n" & (JobFiles.EndedKept + 5) AndAlso
                                            job.Files.NotListed(job.TotalItems, tail.Count) = 9, tail.Count.ToString())
    End Sub

    Friend Sub Run(root As String)
        ProgressFiles()
        ProgressAutoOpen(root)
        Dim folder = Path.Combine(root, "strip")
        Dim cards = Path.Combine(folder, "cards")
        Directory.CreateDirectory(cards)
        Dim store As New SettingsStore(Path.Combine(folder, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Dim w2 As New CommanderWindow(store)
        Dim sink As New RecordingSink() With {.Folder = folder}
        w.JobSink = sink
        w.StripActionsInline = True
        w.Feed = New JobFeed(cards) With {.Since = DateTime.Now.AddMinutes(-1), .IsAlive = Function(p, s) p <> 99999}
        w2.Feed = New JobFeed(cards) With {.Since = DateTime.Now.AddMinutes(-1), .IsAlive = Function(p, s) p <> 99999}
        Try
            ' Empty: the strip is hidden.
            w.RefreshStrip()
            Dim hiddenEmpty = w.Strip.Visibility = Visibility.Collapsed AndAlso w.StripLines.Count = 0

            ' A Background copy running at 40% with 12 s left, then its end at 100%.
            Dim events = Path.Combine(folder, "j1.jsonl")
            WriteCard(cards, "j1", "running", events)
            Progress(events, 40, 100, 12)
            w.RefreshStrip()
            Dim first = If(w.StripLines.Count = 1, w.StripLineText(w.StripLines(0)), "")
            Dim running = w.StripLines.Count = 1 AndAlso w.StripLines(0).State = StripState.Running AndAlso first.Contains("40%") AndAlso
                          first.Contains("0:12") AndAlso first.Contains("C:\src\a.txt -> D:\dst") AndAlso w.Strip.Visibility = Visibility.Visible
            w2.RefreshStrip()
            Dim second = If(w2.StripLines.Count = 1, w2.StripLineText(w2.StripLines(0)), "")
            Progress(events, 100, 100, 0)
            File.AppendAllText(events, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Passed""}}" & vbLf)
            WriteCard(cards, "j1", "done", events, "Passed")
            w.RefreshStrip()
            Dim ended = If(w.StripLines.Count = 1, w.StripLines(0), Nothing)
            Dim endText = If(ended Is Nothing, "", w.StripLineText(ended))
            Dim doneInk = TryCast(w.StripRows?.Children.OfType(Of TextBlock)().FirstOrDefault()?.Foreground, SolidColorBrush)
            Dim wantInk = TryCast(w.StripInk(StripState.Done), SolidColorBrush)
            Dim reached = ended IsNot Nothing AndAlso ended.State = StripState.Done AndAlso ended.Percent = 100 AndAlso endText.Contains("100%") AndAlso
                          doneInk IsNot Nothing AndAlso wantInk IsNot Nothing AndAlso doneInk.Color = wantInk.Color
            Check("jobs:strip-line-to-done", hiddenEmpty AndAlso running AndAlso reached, first & " | " & endText)
            Check("jobs:strip-second-window", second <> "" AndAlso second = first, second)

            ' A beat that began before a direct read holds older cards and does not paint over it.
            Dim began = w.StripReads
            w.RefreshStrip()
            w.PaintStripBeat(New List(Of StripJob)(), began)
            Dim keptLines = w.StripLines.Count
            w.PaintStripBeat(New List(Of StripJob)(), w.StripReads)
            Check("jobs:strip-old-beat-not-painted", keptLines = 1 AndAlso w.StripLines.Count = 0, keptLines & " lines")

            ' Stop from the menu of a running line; Continue later from a stopped line.
            Dim ev2 = Path.Combine(folder, "j2.jsonl")
            WriteCard(cards, "j2", "running", ev2)
            Dim ev3 = Path.Combine(folder, "j3.jsonl")
            WriteCard(cards, "j3", "done", ev3, "Stopped")
            w.RefreshStrip()
            Dim j2 = w.StripLines.FirstOrDefault(Function(j) j.RunId = "j2")
            Dim j3 = w.StripLines.FirstOrDefault(Function(j) j.RunId = "j3")
            If j2 IsNot Nothing Then Click(w.StripMenu(j2), "strip.menu.stop")
            If j3 IsNot Nothing Then Click(w.StripMenu(j3), "strip.menu.continue")
            Dim stopMissing = j3 IsNot Nothing AndAlso Not HasItem(w.StripMenu(j3), "strip.menu.stop")
            Check("jobs:strip-menu-stop-continue", sink.Stops.Contains("j2") AndAlso sink.Changes.Contains("continue j3") AndAlso stopMissing AndAlso
                                                   j3 IsNot Nothing AndAlso j3.State = StripState.Stopped,
                  String.Join(",", sink.Stops) & " | " & String.Join(",", sink.Changes))

            ' Waiting in a queue: Start now; the line says where it waits.
            WriteCard(cards, "j4", "queued", Path.Combine(folder, "j4.jsonl"), place:="queue", queue:="NAS")
            w.RefreshStrip()
            Dim j4 = w.StripLines.FirstOrDefault(Function(j) j.RunId = "j4")
            If j4 IsNot Nothing Then Click(w.StripMenu(j4), "strip.menu.startNow")
            Dim j4Text = If(j4 Is Nothing, "", w.StripLineText(j4))
            Check("jobs:strip-waiting-start-now", j4 IsNot Nothing AndAlso j4.State = StripState.Waiting AndAlso j4Text.Contains("NAS") AndAlso
                                                  sink.Changes.Contains("start j4"), j4Text)

            ' A program without progress shows the time since its start; a running card whose process is gone is
            ' interrupted (done with problems).
            WriteCard(cards, "j5", "running", Path.Combine(folder, "j5.jsonl"), verb:="wait", args:={"wait", "5m"})
            WriteCard(cards, "j6", "running", Path.Combine(folder, "j6.jsonl"), pid:=99999)
            ' A run cut off before this window opened stays out of the strip.
            WriteCard(cards, "j7", "running", Path.Combine(folder, "j7.jsonl"), pid:=99999)
            File.SetLastWriteTimeUtc(Path.Combine(cards, "j7.json"), DateTime.UtcNow.AddHours(-2))
            w.RefreshStrip()
            Dim oldOut = Not w.StripLines.Any(Function(j) j.RunId = "j7")
            Dim j5 = w.StripLines.FirstOrDefault(Function(j) j.RunId = "j5")
            Dim j6 = w.StripLines.FirstOrDefault(Function(j) j.RunId = "j6")
            Dim j5Text = If(j5 Is Nothing, "", w.StripLineText(j5))
            Check("jobs:strip-since-start-and-interrupted", j5Text.Contains(CommanderText.T("strip.since", w.LanguageCode).Replace("{0}", "0:3").Substring(0, 3)) AndAlso
                                                            j6 IsNot Nothing AndAlso j6.Interrupted AndAlso j6.State = StripState.Problems AndAlso oldOut,
                  j5Text & " | " & If(j6 Is Nothing, "none", w.StripLineText(j6)))

            ' The focus key: into the strip and back; Esc returns too.
            Dim jobsFocus = w.Actions.Find("jobs.focus")
            Dim chord = w.Bindings.KeysFor("jobs.focus").FirstOrDefault()
            w.ToggleStripFocus()
            Dim inStrip = w.StripFocused
            w.RouteKey(Key.Down, ModifierKeys.None, False)
            w.RouteKey(Key.Escape, ModifierKeys.None, False)
            Dim outAgain = Not w.StripFocused
            w.ToggleStripFocus()
            w.ToggleStripFocus()
            Check("jobs:strip-focus-key", jobsFocus IsNot Nothing AndAlso jobsFocus.CanRun AndAlso chord IsNot Nothing AndAlso chord.ToString() = "Ctrl+J" AndAlso
                                          inStrip AndAlso outAgain AndAlso Not w.StripFocused AndAlso w.Strip.Focusable = False,
                  If(chord?.ToString(), "no key"))

            ' The queue window: a host queue with no job is listed; Hold marks it held and Start releases it.
            sink.HostQueues.Add(New HostQueue() With {.Name = "Archive"})
            w.ReadHostQueues(Nothing)
            Dim groups = QueueWindow.Groups(w, w.AllStripJobs())
            Dim archive = groups.FirstOrDefault(Function(g) g.Key = "Archive")
            Dim listed = archive.Key = "Archive" AndAlso archive.Value.Count = 0 AndAlso groups.Any(Function(g) g.Key = "NAS" AndAlso g.Value.Count = 1)
            w.HoldQueue("Archive", True)
            Dim heldNow = w.QueueHeld("Archive")
            w.HoldQueue("Archive", False)
            Dim parsed = JobAnswer.Parse("{""status"":""done"",""exitCode"":0,""data"":{""jobs"":[],""queues"":[{""name"":""NAS"",""held"":true,""clashRule"":""one-at-a-time""},{""name"":""Archive"",""held"":false}]}}")
            Dim parsedOk = parsed.Accepted AndAlso parsed.Queues.Count = 2 AndAlso parsed.Queues(0).Held AndAlso Not parsed.Queues(1).Held AndAlso parsed.Queues(1).Name = "Archive"
            Check("jobs:queue-window-host-queues", parsedOk AndAlso listed AndAlso heldNow AndAlso Not w.QueueHeld("Archive") AndAlso
                                                   sink.Changes.Contains("hold Archive") AndAlso sink.Changes.Contains("release Archive"),
                  String.Join(",", groups.Select(Function(g) g.Key & ":" & g.Value.Count)) & " | " & String.Join(",", sink.Changes))

            ' Removing every card empties and hides the strip again.
            For Each f In Directory.GetFiles(cards)
                File.Delete(f)
            Next
            w.RefreshStrip()
            Check("jobs:strip-hides-when-empty", w.Strip.Visibility = Visibility.Collapsed AndAlso w.StripLines.Count = 0)

            ' Every state ink keeps 4.5:1 on the strip in every built-in scheme and in high contrast.
            Dim lib0 = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, Nothing)
            Dim schemes As New List(Of PanelScheme)()
            For Each s In lib0.Schemes
                If s.FollowsWindows Then
                    schemes.Add(SchemeLibrary.Effective(s, True, False))
                    schemes.Add(SchemeLibrary.Effective(s, False, False))
                Else
                    schemes.Add(s)
                End If
            Next
            schemes.Add(PanelScheme.HighContrast())
            Dim weak As New List(Of String)()
            For Each s In schemes
                For Each st In [Enum].GetValues(GetType(StripState)).Cast(Of StripState)()
                    Dim ratio = ThemePalette.ContrastRatio(JobFeed.StateInk(s, st), s.ColorOf("jobs.surface"))
                    If ratio + 0.0001 < PanelScheme.TextFloor Then weak.Add(s.Id & "/" & st.ToString() & " " & ratio.ToString("0.00", Globalization.CultureInfo.InvariantCulture))
                Next
            Next
            Check("jobs:strip-inks-contrast", schemes.Count >= 2 AndAlso weak.Count = 0, schemes.Count & " schemes; " & String.Join(", ", weak))

            ' FILEDO-0651 (OPS-09): JobDetailsWindow translates exit code and reason tokens in non-English UI.
            Dim savedLang = If(SharedPrefs.ValuesForTest.ContainsKey(SharedPrefs.LanguageValueName), SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName), Nothing)
            Dim wRu As CommanderWindow = Nothing
            Try
                SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "ru"
                wRu = New CommanderWindow(store)
                Dim endedJob As New StripJob() With {.RunId = "det1", .CardState = "failed", .ExitCode = 2, .Reason = "interrupted", .Verdict = "Failed"}
                endedJob.Args.AddRange({"copy", "C:\a", "D:\b"})
                Dim detRows = JobDetailsWindow.Rows(wRu, endedJob)
                Dim resRow = detRows.FirstOrDefault(Function(kv) kv.Key = CommanderText.T("details.result", "ru")).Value
                Dim expectedExit = String.Format(CommanderWindow.CultureFor("ru"), CommanderText.T("details.exitCode", "ru"), 2)
                Dim expectedReason = CommanderText.T("details.reason.interrupted", "ru")
                Check("jobs:details-texts-translated", Not String.IsNullOrEmpty(resRow) AndAlso
                      resRow.Contains(expectedExit) AndAlso resRow.Contains(expectedReason) AndAlso
                      Not resRow.Contains("exit ") AndAlso Not resRow.Contains("interrupted"),
                      If(resRow, "missing"))
            Finally
                wRu?.Close()
                If savedLang Is Nothing Then
                    SharedPrefs.ValuesForTest.Remove(SharedPrefs.LanguageValueName)
                Else
                    SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = savedLang
                End If
            End Try

            ' FILEDO-0651 (OPS-11): JobDetailsWindow and StripLineText show DoneBytes/TotalBytes and ETA.
            Dim runJob As New StripJob() With {.RunId = "prog1", .CardState = "running", .Percent = 50,
                                               .DoneItems = 5, .TotalItems = 10,
                                               .DoneBytes = 5L * 1048576L, .TotalBytes = 10L * 1048576L,
                                               .SpeedBps = 1048576.0, .SecondsLeft = 5}
            runJob.Args.AddRange({"copy", "C:\a", "D:\b"})
            Dim progRow = JobDetailsWindow.Rows(w, runJob).FirstOrDefault(Function(kv) kv.Key = CommanderText.T("details.progress", w.LanguageCode)).Value
            Dim stripLine = w.StripLineText(runJob)
            Check("jobs:progress-bytes-eta", Not String.IsNullOrEmpty(progRow) AndAlso
                  progRow.Contains("5 / 10 MB") AndAlso progRow.Contains("0:05") AndAlso
                  stripLine.Contains("5/10 MB") AndAlso stripLine.Contains("0:05"),
                  progRow & " | " & stripLine)

            ' FILEDO-0382: the engine's own card of a plain copy says "auto-copy"; the line still tells where to, its
            ' menu opens the destination, and a Commander opened again keeps the words of the job it once started.
            Dim listFile = Path.Combine(folder, "items.txt")
            WriteCard(cards, "auto1", "running", Path.Combine(folder, "auto1.jsonl"), verb:="auto-copy", args:={"copy", "--items-from", listFile, "D:\dst"})
            w.RefreshStrip()
            Dim autoLine = w.StripLines.FirstOrDefault(Function(j) j.RunId = "auto1")
            Dim autoText = If(autoLine Is Nothing, "", w.StripLineText(autoLine))
            Dim autoMenu = autoLine IsNot Nothing AndAlso HasItem(w.StripMenu(autoLine), "strip.menu.destination")
            Dim keptRuns = w.Runs
            Dim earlier As New RunStore(Path.Combine(folder, "earlier-runs"))
            Directory.CreateDirectory(earlier.Folder)
            Dim earlierRecord As New RunRecord() With {.Id = "e1", .Kind = RunKind.Copy, .State = "running", .HostRunId = "auto1", .Items = 7, .Destination = "D:\dst"}
            earlier.Save(earlierRecord)
            w.Runs = earlier
            w.RefreshStrip()
            Dim againLine = w.StripLines.FirstOrDefault(Function(j) j.RunId = "auto1")
            Dim againText = If(againLine Is Nothing, "", w.StripLineText(againLine))
            Dim earlierWords = w.DescribeRecord(earlierRecord)
            w.Runs = keptRuns
            Check("jobs:strip-plain-copy-destination-and-reopened-words",
                  autoText.Contains("D:\dst") AndAlso Not autoText.Contains("auto-copy") AndAlso autoMenu AndAlso
                  earlierWords <> "" AndAlso againText.Contains(earlierWords),
                  $"line={autoText} menu={autoMenu} reopened={againText}")
            File.Delete(Path.Combine(cards, "auto1.json"))
            w.RefreshStrip()

            ' A job of Commander's own has no run record: its line keeps its plain words, never the verb and the path.
            Dim ownJob As New StripJob() With {.RunId = "own-fdsec", .Verb = "fdsec", .CardState = "done", .Verdict = "Done", .ExitCode = 0,
                                               .StartedAt = w.Feed.Clock.Invoke(), .FinishedAt = w.Feed.Clock.Invoke(), .Describe = "Protecting a.txt",
                                               .Cancel = New Threading.CancellationTokenSource()}
            ownJob.Args.Add("C:\src\a.txt")
            w.Feed.AddLocal(ownJob)
            w.RefreshStrip()
            w.RefreshStrip()
            Dim ownLine = w.StripLines.FirstOrDefault(Function(j) j.RunId = "own-fdsec")
            Dim ownText = If(ownLine Is Nothing, "", w.StripLineText(ownLine))
            Check("jobs:strip-own-job-keeps-its-words", ownText.StartsWith("Protecting a.txt", StringComparison.Ordinal) AndAlso Not ownText.Contains("fdsec"), ownText)
            w.Feed.Remove("own-fdsec")
            w.RefreshStrip()

            ' FILEDO-0794: own direct RunProcess cards are hidden from the jobs strip, completed host jobs keep
            ' their description after PollJobs (and are not duplicated while shown on the run line), foreign
            ' chain cards never leak raw ".chain.json" paths, and foreign non-chain cards remain visible.
            Dim ownRuns = Path.Combine(folder, "own-runs")
            Directory.CreateDirectory(ownRuns)
            Dim prevRuns = w.Runs
            w.Runs = New RunStore(ownRuns)
            Try
                Dim directEvents = Path.Combine(ownRuns, "20261221-1.events.jsonl")
                Dim directChain = Path.Combine(ownRuns, "20261221-1.chain.json")
                File.WriteAllText(directEvents, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Passed""}}" & vbLf, New UTF8Encoding(False))
                WriteCard(cards, "direct1", "done", directEvents, "Passed", place:="", verb:="chain", args:={"chain", "--file", directChain, "--json"})
                w.RefreshStrip()
                Dim directHidden = w.StripLines.Count = 0 AndAlso w.Strip.Visibility = Visibility.Collapsed

                ' Completed host job: PollJobs shows it on RunLine, removes it from _jobs, and remembers its Describe.
                Dim hostEvents = Path.Combine(folder, "hostchain.jsonl")
                Dim hostChain = Path.Combine(ownRuns, "20261221-2.chain.json")
                File.WriteAllText(hostEvents, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Passed"",""numbers"":{""runId"":0}}}" & vbLf, New UTF8Encoding(False))
                WriteCard(cards, "hostchain1", "done", hostEvents, "Passed", place:="now", verb:="chain", args:={"chain", "--file", hostChain, "--json"})
                w.TrackJob(New RunRecord() With {.Id = "h1", .Kind = RunKind.Copy, .HostRunId = "hostchain1", .EventsPath = hostEvents, .Place = "now"}, "Copy 3 items to D:\dst")
                w.PollJobs()
                w.RefreshStrip()
                Dim hostDedupedOnRunLine = w.RunLine.Visibility = Visibility.Visible AndAlso w.StripLines.Count = 0
                w.RunLine.Visibility = Visibility.Collapsed
                w.RefreshStrip()
                Dim hostText = If(w.StripLines.Count = 1, w.StripLineText(w.StripLines(0)), "")
                Dim hostKeptDescribe = w.StripLines.Count = 1 AndAlso hostText.Contains("Copy 3 items to D:\dst") AndAlso
                                       Not hostText.Contains(".chain.json", StringComparison.OrdinalIgnoreCase)

                ' FILEDO-0382: files that were already there are kept; the card names the clash list, so the end line says
                ' "kept", its List.. button and the line's menu open the clash list.
                Dim keptEvents = Path.Combine(folder, "kept1.jsonl")
                Dim keptList = Path.Combine(folder, "kept1.lst")
                File.WriteAllLines(keptList, {"C:\src\b.txt", "C:\src\d.txt"})
                File.WriteAllText(keptEvents, "{""schemaVersion"":1,""kind"":""finding"",""data"":{""type"":""incomplete"",""message"":""2 of 5 item(s) were not copied""}}" & vbLf &
                                              "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Not proven"",""numbers"":{""runId"":7}}}" & vbLf, New UTF8Encoding(False))
                WriteCard(cards, "kept1", "done", keptEvents, "Not proven", place:="now", verb:="auto-copy", args:={"copy", "--items-from", keptList, "D:\dst"}, clashList:=keptList)
                Dim keptRecord As New RunRecord() With {.Id = "k1", .Kind = RunKind.Copy, .HostRunId = "kept1", .EventsPath = keptEvents, .Place = "now", .Destination = "D:\dst"}
                w.TrackJob(keptRecord, "Copy 5 items to D:\dst")
                w.PollJobs()
                w.RefreshStrip()
                Dim keptText = w.ResultText(keptRecord, "Copy 5 items to D:\dst")
                Dim keptLine = w.StripLines.FirstOrDefault(Function(j) j.RunId = "kept1")
                Dim keptStrip = If(keptLine Is Nothing, "", w.StripLineText(keptLine))
                Dim keptWant = CommanderText.T("run.kept", w.LanguageCode).Replace("{0}", "Copy 5 items to D:\dst").Replace("{1}", "2")
                Check("jobs:kept-files-open-the-clash-list",
                      keptRecord.ClashList = keptList AndAlso keptText = keptWant AndAlso keptStrip = keptWant AndAlso HasItem(w.StripMenu(keptLine), "details.clashes"),
                      $"list={keptRecord.ClashList} end={keptText} strip={keptStrip}")
                File.Delete(Path.Combine(cards, "kept1.json"))
                w.RunLine.Visibility = Visibility.Collapsed
                w.RefreshStrip()

                ' Foreign chain card with no description never leaks "chain " or ".chain.json".
                Dim foreignChainEvents = Path.Combine(folder, "fchain.jsonl")
                Dim foreignChainFile = Path.Combine(folder, "20261221-3.chain.json")
                File.WriteAllText(foreignChainEvents, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Passed""}}" & vbLf, New UTF8Encoding(False))
                WriteCard(cards, "fchain1", "done", foreignChainEvents, "Passed", place:="line", verb:="chain", args:={"chain", "--file", foreignChainFile, "--json"})

                ' Foreign non-Commander copy card stays visible.
                Dim foreignCopyEvents = Path.Combine(folder, "fcopy.jsonl")
                File.WriteAllText(foreignCopyEvents, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Passed""}}" & vbLf, New UTF8Encoding(False))
                WriteCard(cards, "fcopy1", "done", foreignCopyEvents, "Passed", place:="", verb:="copy", args:={"copy", "C:\src\b.txt", "D:\dst"})

                w.RefreshStrip()
                Dim fChainLine = w.StripLines.FirstOrDefault(Function(j) j.RunId = "fchain1")
                Dim fChainText = If(fChainLine Is Nothing, "", w.StripLineText(fChainLine))
                Dim fCopyVisible = w.StripLines.Any(Function(j) j.RunId = "fcopy1")
                ' The title is taken out first: the English one, "Chain of steps", itself starts with "chain ".
                Dim chainTitle = CommanderText.T("chain.title", w.LanguageCode)
                Dim fChainClean = fChainLine IsNot Nothing AndAlso
                                  fChainText.Contains(chainTitle) AndAlso
                                  Not fChainText.Contains(".chain.json", StringComparison.OrdinalIgnoreCase) AndAlso
                                  Not fChainText.Replace(chainTitle, "").Contains("chain ", StringComparison.OrdinalIgnoreCase)

                Check("jobs:strip-hides-own-direct-run-and-chain-path",
                      directHidden AndAlso hostDedupedOnRunLine AndAlso hostKeptDescribe AndAlso fChainClean AndAlso fCopyVisible,
                      $"direct={directHidden} dedup={hostDedupedOnRunLine} kept={hostKeptDescribe} ({hostText}) fchain={fChainClean} ({fChainText}) fcopy={fCopyVisible}")

                ' FILEDO-0836: ClearDone removes only StripState.Done rows, Clear button tracks Done presence,
                ' DoneLingers is 15 s, and foreign undo cards never leak raw run-number jargon.
                Dim runKeepEv = Path.Combine(folder, "runkeep.jsonl")
                WriteCard(cards, "runkeep1", "running", runKeepEv, place:="line", verb:="copy", args:={"copy", "C:\src\r.txt", "D:\dst"})
                Dim undoCardEv = Path.Combine(folder, "undocard.jsonl")
                File.WriteAllText(undoCardEv, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Passed""}}" & vbLf, New UTF8Encoding(False))
                WriteCard(cards, "undocard1", "done", undoCardEv, "Passed", place:="now", verb:="undo", args:={"undo", "99"})
                w.RefreshStrip()
                Dim clearShownWithDone = w.StripClearButton.Visibility = Visibility.Visible
                Dim undoCardLine = w.StripLines.FirstOrDefault(Function(j) j.RunId = "undocard1")
                Dim undoCardText = If(undoCardLine Is Nothing, "", w.StripLineText(undoCardLine))
                Dim undoCardPlain = undoCardLine IsNot Nothing AndAlso
                                    Not undoCardText.Contains("FileDO run", StringComparison.OrdinalIgnoreCase) AndAlso
                                    Not undoCardText.Contains("undo 99", StringComparison.OrdinalIgnoreCase)
                w.Feed.ClearDone()
                w.RefreshStrip()
                Dim runningKept = w.StripLines.Any(Function(j) j.RunId = "runkeep1")
                Dim doneGone = Not w.StripLines.Any(Function(j) j.State = StripState.Done)
                Dim clearHiddenWithoutDone = w.StripClearButton.Visibility = Visibility.Collapsed
                Check("jobs:strip-clear-done-and-undo-wording",
                      JobFeed.DoneLingers = TimeSpan.FromSeconds(15) AndAlso clearShownWithDone AndAlso undoCardPlain AndAlso
                      runningKept AndAlso doneGone AndAlso clearHiddenWithoutDone,
                      $"linger={JobFeed.DoneLingers.TotalSeconds}s clearShown={clearShownWithDone} undoText={undoCardText} kept={runningKept} doneGone={doneGone} clearHidden={clearHiddenWithoutDone}")

                ' Pinned strip height: 0 = auto, 1..6 = fixed number of lines without jumping.
                For Each f In Directory.GetFiles(cards)
                    File.Delete(f)
                Next
                w.SetLookNumber(LookOptions.JobsStripLinesSetting, 3)
                w.RefreshStrip()
                Dim pin3Empty = w.Strip.Visibility = Visibility.Visible AndAlso w.StripRows.Children.Count = 3 AndAlso
                                w.StripEmptyMenu().Items.OfType(Of MenuItem)().Any(Function(m) String.Equals(TryCast(m.Tag, String), "strip.menu.height", StringComparison.Ordinal))
                WriteCard(cards, "pin1", "running", Path.Combine(folder, "pin1.jsonl"), place:="line", verb:="copy", args:={"copy", "C:\src\1.txt", "D:\dst"})
                w.RefreshStrip()
                Dim pin3OneJob = w.StripRows.Children.Count = 3 AndAlso
                                 w.StripMenu(w.StripLines(0)).Items.OfType(Of MenuItem)().Any(Function(m) String.Equals(TryCast(m.Tag, String), "strip.menu.height", StringComparison.Ordinal))
                For n = 2 To 5
                    WriteCard(cards, "pin" & n, "running", Path.Combine(folder, "pin" & n & ".jsonl"), place:="line", verb:="copy", args:={"copy", "C:\src\" & n & ".txt", "D:\dst"})
                Next
                w.RefreshStrip()
                Dim pin3Overflow = w.StripRows.Children.Count = 3 AndAlso
                                   DirectCast(w.StripRows.Children(2), TextBlock).Text = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("strip.more", w.LanguageCode), 3)
                w.SetLookNumber(LookOptions.JobsStripLinesSetting, 1)
                w.RefreshStrip()
                Dim pin1Overflow = w.StripRows.Children.Count = 1 AndAlso
                                   DirectCast(w.StripRows.Children(0), TextBlock).Text.Contains("(+4)")
                w.Strip.Measure(New Size(800, 200))
                Dim hNoClear = w.Strip.DesiredSize.Height
                Dim doneEv = Path.Combine(folder, "pindone.jsonl")
                File.WriteAllText(doneEv, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Passed""}}" & vbLf, New UTF8Encoding(False))
                WriteCard(cards, "pindone1", "done", doneEv, "Passed", place:="line", verb:="copy", args:={"copy", "C:\src\d.txt", "D:\dst"})
                w.RefreshStrip()
                w.Strip.Measure(New Size(800, 200))
                Dim hWithClear = w.Strip.DesiredSize.Height
                For Each f In Directory.GetFiles(cards)
                    File.Delete(f)
                Next
                w.SetLookNumber(LookOptions.JobsStripLinesSetting, 0)
                w.RefreshStrip()
                Dim autoCollapsed = w.Strip.Visibility = Visibility.Collapsed
                Check("jobs:strip-pinned-lines",
                      pin3Empty AndAlso pin3OneJob AndAlso pin3Overflow AndAlso pin1Overflow AndAlso
                      Math.Abs(hWithClear - hNoClear) < 0.01 AndAlso autoCollapsed,
                      $"p3e={pin3Empty} p3_1={pin3OneJob} p3o={pin3Overflow} p1o={pin1Overflow} hNo={hNoClear:0.##} hWith={hWithClear:0.##} auto={autoCollapsed}")
            Finally
                w.Runs = prevRuns
                w.RunLine.Visibility = Visibility.Collapsed
            End Try
        Finally
            w.Close()
            w2.Close()
        End Try
    End Sub

    ' FILEDO-1642: the setting's default and the rules by which the progress window opens and closes itself.
    ' Needs no window, so it runs by a direct call.
    Friend Sub ProgressAutoOpen(scratch As String)
        Dim store As New SettingsStore(Path.Combine(scratch, "progress-auto"), "SELFTEST-PC")
        Dim byDefault = JobSettings.ProgressWindowIn(store)
        store.SharedPart.SetFlag(JobSettings.ProgressWindowSetting, False)
        Check("jobs:progress-auto-setting", byDefault AndAlso Not JobSettings.ProgressWindowIn(store))
        Dim opens = Function(place As JobPlace, kind As RunKind) JobProgressWindow.OpensByItself(True, place, kind, True)
        Check("jobs:progress-auto-open",
              opens(JobPlace.Start, RunKind.Copy) AndAlso opens(JobPlace.Start, RunKind.Move) AndAlso
              Not opens(JobPlace.Background, RunKind.Copy) AndAlso Not opens(JobPlace.Queue, RunKind.Move) AndAlso
              Not opens(JobPlace.Start, RunKind.Delete) AndAlso
              Not JobProgressWindow.OpensByItself(False, JobPlace.Start, RunKind.Copy, True) AndAlso
              Not JobProgressWindow.OpensByItself(True, JobPlace.Start, RunKind.Copy, False) AndAlso
              JobProgressWindow.OpenAfter = TimeSpan.FromSeconds(1))
        Dim clean As New StripJob() With {.CardState = "done", .Verdict = "Done", .ExitCode = 0}
        Dim running As New StripJob() With {.CardState = "running"}
        Dim failed As New StripJob() With {.CardState = "done", .Verdict = "Failed", .ExitCode = 1}
        Dim stopped As New StripJob() With {.CardState = "done", .Verdict = "Stopped", .ExitCode = 16}
        Dim noted As New StripJob() With {.CardState = "done", .Verdict = "Done", .ExitCode = 0}
        noted.Problems.Add("x")
        Dim clashed As New StripJob() With {.CardState = "done", .Verdict = "Done", .ExitCode = 0, .ClashList = "c.lst"}
        Check("jobs:progress-auto-close",
              JobProgressWindow.ClosesByItself(clean) AndAlso
              Not {running, failed, stopped, noted, clashed}.Any(Function(j) JobProgressWindow.ClosesByItself(j)) AndAlso
              JobProgressWindow.CloseAfter = TimeSpan.FromSeconds(2))
    End Sub

    Private Function HasItem(menu As ContextMenu, key As String) As Boolean
        Return menu.Items.OfType(Of MenuItem)().Any(Function(m) String.Equals(TryCast(m.Tag, String), key, StringComparison.Ordinal))
    End Function

    Private Sub Click(menu As ContextMenu, key As String)
        Dim item = menu.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) String.Equals(TryCast(m.Tag, String), key, StringComparison.Ordinal))
        item?.RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
    End Sub
End Module
