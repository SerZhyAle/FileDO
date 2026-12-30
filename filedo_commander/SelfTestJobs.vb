Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Threading
Imports System.Windows.Threading

' Start, Background and Queue in filedo_commander.exe --selftest (FILEDO-0417). Static rows: a recording
' sink stands in for FileDO's tray host, so no job reaches a real host and no file outside the scratch
' folder is touched. They prove what each route hands over: the place, the queue, the way of copying, the
' one list file of a big selection, typed commands and .lst batches, low priority, and that Ctrl+Z picks
' Commander's own newest job by its FileDO run number.
Friend Module SelfTestJobs

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private Function Pos(list As IList(Of String), word As String) As Integer
        Return list.IndexOf(word)
    End Function

    ' The value after an option of "job run", "" when absent.
    Private Function OptionOf(args As IList(Of String), name As String) As String
        Dim dash = args.IndexOf("--")
        For i = 0 To If(dash < 0, args.Count, dash) - 2
            If args(i) = name Then Return args(i + 1)
        Next
        Return ""
    End Function

    ' FILEDO-0382: three jobs handed over while the tray program is still starting all reach it in their order, and it
    ' is started once - a second copy would only raise FileDO's window. A tray program that never comes is said so.
    Private Sub CheckColdStart()
        Dim starts = 0
        Dim listening = False
        Dim order As New List(Of Integer)()
        Dim start = Function() As Func(Of Boolean)
                        Threading.Interlocked.Increment(starts)
                        Threading.Tasks.Task.Delay(500).ContinueWith(Sub() listening = True)
                        Return Function() True
                    End Function
        Dim jobs As New List(Of Threading.Tasks.Task(Of JobAnswer))()
        For i = 1 To 3
            Dim number = i
            Dim ask = Function(ms As Integer) As JobAnswer
                          If Not listening Then Return Nothing
                          SyncLock order
                              order.Add(number)
                          End SyncLock
                          Return New JobAnswer() With {.Accepted = True}
                      End Function
            jobs.Add(Threading.Tasks.Task.Run(Function() PipeJobSink.HandInTurn(ask, start, 5000)))
            Threading.Thread.Sleep(60)
        Next
        Threading.Tasks.Task.WaitAll(jobs.ToArray())
        Dim all = jobs.All(Function(t) t.Result.Accepted)
        Dim never = PipeJobSink.HandInTurn(Function(ms) Nothing, Function() Function() True, 450)
        Dim nothingToStart = PipeJobSink.HandInTurn(Function(ms) Nothing, Function() Nothing, 5000)
        Check("jobs:cold-start-once-in-order", all AndAlso starts = 1 AndAlso order.SequenceEqual({1, 2, 3}) AndAlso never.NoHost AndAlso nothingToStart.NoHost,
              $"accepted={jobs.Where(Function(t) t.Result.Accepted).Count()}/3 starts={starts} order={String.Join(",", order)} never={never.NoHost} none={nothingToStart.NoHost}")

        ' FILEDO-1986: a pipe nobody made is told apart at once; a made one is seen without taking its instance.
        Dim pipeName = "FileDO_selftest_" & Guid.NewGuid().ToString("N")
        Dim absent = Not PipeJobSink.PipeListens(pipeName)
        Using server As New IO.Pipes.NamedPipeServerStream(pipeName)
            Dim present = PipeJobSink.PipeListens(pipeName) AndAlso Not server.IsConnected
            Check("jobs:pipe-looked-up", absent AndAlso present, $"absent={absent} present={present}")
        End Using
    End Sub

    Friend Sub Run(root As String)
        Dim folder = Path.Combine(root, "jobs")
        Directory.CreateDirectory(folder)
        Dim store As New SettingsStore(Path.Combine(folder, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Dim sink As New RecordingSink() With {.Folder = folder}
        w.JobSink = sink
        w.Runs = New RunStore(Path.Combine(folder, "store"))
        Try
            CheckPlaces(w, sink, folder)
            CheckQueueNamesAndWays(folder)
        CheckKeepTreeCommand(folder)
            CheckColdStart()
            ' FILEDO-0382: settling clashes and retrying failed items are a copy in the person's words, not a command line.
            Dim againPlan = CommanderWindow.HandedPlan(False, {"C:\src\b.txt", "C:\src\d.txt"}, "D:\dst")
            Dim againWords = w.Describe(againPlan)
            Check("jobs:redo-and-retry-name-the-files", againPlan.Kind = RunKind.Copy AndAlso againPlan.Sources.Count = 2 AndAlso againWords.Contains("D:\dst") AndAlso
                                                        Not againWords.Contains("filedo ") AndAlso Not againWords.Contains("--"), againWords)
            CheckDropMenu(w, sink, folder)
            CheckTypedAndBatch(w, sink, folder)
            CheckBigSelection(w, sink, folder)
            CheckUndo(w, sink, folder)
            CheckUndoGuards(w, sink, folder)
            SelfTestSync.RunSubmit(w, sink, folder)
            CheckChainAndRedo(w, sink, store, folder)
            CheckJobRefusal(w)
            CheckAdminDelete(folder)
            CheckSourceMarks(folder)
            SelfTestClashLists.Run(w, sink, store, folder)
        Finally
            w.Close()
        End Try
        SelfTestJobStrip.Run(root)
    End Sub

    Private Function Sources(folder As String, count As Integer) As List(Of String)
        Return Enumerable.Range(0, count).Select(Function(i) Path.Combine(folder, "src", "f" & i.ToString("D4", Globalization.CultureInfo.InvariantCulture) & ".txt")).ToList()
    End Function

    ' F5 with Start, Background and Queue: one request each, places now, line and queue, origin owner,
    ' the selection as --items-from.
    Private Sub CheckPlaces(w As CommanderWindow, sink As RecordingSink, folder As String)
        Dim dst = Path.Combine(folder, "dst")
        Directory.CreateDirectory(dst)
        Dim before = sink.Requests.Count
        Dim answer As JobAnswer = Nothing
        Dim choices = {New JobChoice() With {.Place = JobPlace.Start},
                       New JobChoice() With {.Place = JobPlace.Background},
                       New JobChoice() With {.Place = JobPlace.Queue, .QueueName = "USB 2"}}
        Dim records = choices.Select(Function(c) w.SubmitJob(RunPlanner.Copy(Sources(folder, 3), dst), c, answer)).ToList()
        Dim got = sink.Requests.Skip(before).ToList()
        Dim args = got.Select(Function(r) r.JobRunArgs()).ToList()
        Dim places = String.Join(",", args.Select(Function(a) OptionOf(a, "--place")))
        Dim ok = got.Count = 3 AndAlso places = "now,line,queue" AndAlso OptionOf(args(2), "--queue") = "USB 2" AndAlso
                 args.All(Function(a) OptionOf(a, "--origin") = "owner" AndAlso a(Pos(a, "--") + 1) = "copy" AndAlso a(Pos(a, "--") + 2) = "--items-from" AndAlso
                                      a(a.Count - 2) = dst AndAlso a(a.Count - 1) = "--keep-folder-dates") AndAlso
                 records.All(Function(r) r IsNot Nothing AndAlso r.HostRunId <> "" AndAlso r.EventsPath <> "") AndAlso
                 records(1).Place = "line" AndAlso records(2).QueueName = "USB 2"
        Check("runs:job-f5-places", ok, places & " | " & String.Join(" ", args(0)))
    End Sub

    Private Sub CheckQueueNamesAndWays(folder As String)
        Dim names = JobPlanner.QueueNames({"Backup", "nas", "-bad"})
        Dim starterFirst = JobPlanner.QueueNames(Nothing).FirstOrDefault()
        Dim remembered = JobPlanner.Remember(New List(Of String) From {"NAS", "USB"}, "USB")
        Check("runs:job-queue-choice", String.Join(",", names) = "Backup,nas,Queue 1,USB" AndAlso starterFirst = "Queue 1" AndAlso
              CommanderText.T("job.queueButton", "en") = "Queue (F2)" AndAlso String.Join(",", remembered) = "USB,NAS" AndAlso
              JobPlanner.ValidQueueName("USB 2") AndAlso Not JobPlanner.ValidQueueName("") AndAlso Not JobPlanner.ValidQueueName("-x") AndAlso
              Not JobPlanner.ValidQueueName(New String("q"c, 33)), String.Join(",", names) & " | " & If(starterFirst, "") & " | " & String.Join(",", remembered))
        Dim plan = RunPlanner.Copy({"C:\a"}, Path.Combine(folder, "dst"))
        Dim smart = JobPlanner.Command(plan, "L", CopyWay.Smart)
        Dim safe = JobPlanner.Command(plan, "L", CopyWay.Safe)
        Dim verified = JobPlanner.Command(plan, "L", CopyWay.Verified)
        Dim move = JobPlanner.Command(RunPlanner.Move({"C:\a"}, "D:\b"), "L", CopyWay.Safe)
        Check("runs:job-way-of-copying", smart(0) = "copy" AndAlso Not smart.Contains("--verified") AndAlso safe(0) = "safecopy" AndAlso
              verified(0) = "copy" AndAlso verified.Contains("--verified") AndAlso move(0) = "move" AndAlso move.Contains("keep") AndAlso
              JobPlanner.WayOf(JobPlanner.WayWord(CopyWay.Verified)) = CopyWay.Verified AndAlso JobPlanner.WayOf("") = CopyWay.Smart,
              String.Join(" ", safe) & " | " & String.Join(" ", verified))
    End Sub

    ' FILEDO-0751: a keep-tree plan hands the host one copy with --keep-tree
    ' and the base; a flat plan carries neither flag.
    Private Sub CheckKeepTreeCommand(folder As String)
        Dim plan = RunPlanner.Copy({"C:\a\f.txt", "C:\a\g\h.txt"}, Path.Combine(folder, "dst"), True, "C:\a")
        Dim cmd = JobPlanner.Command(plan, "L", CopyWay.Smart)
        Dim verified = JobPlanner.Command(plan, "L", CopyWay.Verified)
        Dim flat = JobPlanner.Command(RunPlanner.Copy({"C:\a"}, "D:\b"), "L", CopyWay.Smart)
        Check("jobs:keep-tree-command", cmd.SequenceEqual({"copy", "--items-from", "L", plan.Destination, "--keep-tree", "--base-root", "C:\a"}) AndAlso
              verified.Contains("--keep-tree") AndAlso verified.Contains("--verified") AndAlso
              Not flat.Contains("--keep-tree") AndAlso Not flat.Contains("--base-root"),
              String.Join(" ", cmd))
    End Sub

    ' A drop's menu: a header naming what happens, then Start, Background and Queue..; Start and Background
    ' reach the host with their place (Queue opens the queue choice, proven above).
    Private Sub CheckDropMenu(w As CommanderWindow, sink As RecordingSink, folder As String)
        Dim picked As New List(Of JobChoice)()
        Dim menu = w.ChoiceMenu("Move 2 items to D:\x?", Sub(c) picked.Add(c))
        Dim items = menu.Items.OfType(Of MenuItem)().ToList()
        For Each i In items.Skip(1).Take(2)
            i.RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
        Next
        Dim before = sink.Requests.Count
        Dim answer As JobAnswer = Nothing
        For Each c In picked
            w.SubmitJob(RunPlanner.Move(Sources(folder, 2), Path.Combine(folder, "dst")), c, answer)
        Next
        Dim places = String.Join(",", sink.Requests.Skip(before).Select(Function(r) r.PlaceWord))
        Check("runs:job-drop-menu", items.Count = 4 AndAlso Not items(0).IsEnabled AndAlso picked.Count = 2 AndAlso places = "now,line" AndAlso
              sink.Requests.Skip(before).All(Function(r) r.Handed(0) = "move" AndAlso r.Handed.Contains("--items-from")),
              $"items={items.Count} places={places}")
        menu.IsOpen = False
    End Sub

    ' A typed "filedo .." line and a .lst batch become jobs; --bg reads "low priority".
    Private Sub CheckTypedAndBatch(w As CommanderWindow, sink As RecordingSink, folder As String)
        Dim typed = JobPlanner.SplitArgs("copy ""C:\a b"" D:\x --bg")
        Dim answer As JobAnswer = Nothing
        Dim before = sink.Requests.Count
        Dim r1 = w.SubmitJob(CommanderWindow.TypedPlan("copy ""C:\a b"" D:\x --bg"), New JobChoice() With {.Place = JobPlace.Background}, answer,
                             handed:=typed, workingDir:=folder)
        Dim lst = Path.Combine(folder, "night.LST")
        Dim r2 = w.SubmitJob(CommanderWindow.TypedPlan("from night.LST"), New JobChoice() With {.Place = JobPlace.Queue, .QueueName = "NAS"}, answer,
                             handed:=JobPlanner.BatchCommand(lst), workingDir:=folder)
        Dim got = sink.Requests.Skip(before).ToList()
        Dim lowText = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("job.lowPriority", w.LanguageCode),
                                    String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("job.inBackground", w.LanguageCode), "x"))
        Check("runs:job-typed-and-batch", typed.SequenceEqual({"copy", "C:\a b", "D:\x", "--bg"}) AndAlso got.Count = 2 AndAlso
              got(0).Handed.SequenceEqual(typed) AndAlso got(0).WorkingDir = folder AndAlso got(0).PlaceWord = "line" AndAlso
              got(1).Handed.SequenceEqual({"from", lst}) AndAlso got(1).PlaceWord = "queue" AndAlso JobPlanner.IsBatchFile(lst) AndAlso
              Not JobPlanner.IsBatchFile(Path.Combine(folder, "a.txt")) AndAlso r1 IsNot Nothing AndAlso r1.Kind = RunKind.Command AndAlso
              r2 IsNot Nothing AndAlso r2.QueueName = "NAS",
              String.Join("|", typed))
        Check("runs:job-low-priority", r1 IsNot Nothing AndAlso r1.LowPriority AndAlso got(0).LowPriority AndAlso Not got(1).LowPriority AndAlso
              w.JobLine(r1, "x") = lowText, If(r1 Is Nothing, "none", w.JobLine(r1, "x")))
    End Sub

    ' A 2,000-item selection is one request with one list file of 2,000 lines (FILEDO-0413): one job, one undo.
    Private Sub CheckBigSelection(w As CommanderWindow, sink As RecordingSink, folder As String)
        Dim many = Sources(folder, 2000)
        Dim before = sink.Requests.Count
        Dim answer As JobAnswer = Nothing
        Dim record = w.SubmitJob(RunPlanner.Delete(many, False), New JobChoice(), answer)
        Dim got = sink.Requests.Skip(before).ToList()
        Dim listFile = If(got.Count = 1, got(0).Handed(got(0).Handed.IndexOf("--items-from") + 1), "")
        Dim lines = If(File.Exists(listFile), File.ReadAllLines(listFile), Array.Empty(Of String)())
        Check("runs:job-2000-one-request", got.Count = 1 AndAlso got(0).Handed(0) = "delete" AndAlso Not got(0).Handed.Contains("--permanent") AndAlso
              lines.Length = 2000 AndAlso lines.SequenceEqual(many) AndAlso record IsNot Nothing AndAlso record.Items = 2000,
              $"requests={got.Count} lines={lines.Length}")
    End Sub

    ' FILEDO-0590: who gets "Delete as administrator", what is still there to delete, and the elevated command.
    Private Sub CheckAdminDelete(folder As String)
        Dim system = Environment.SystemDirectory
        Dim offered = Function(kind As RunKind, state As String, exit_ As Integer, exeFolder As String,
                               elevated As Boolean, storeBuild As Boolean, limited As Boolean)
                          Return AdminDelete.Allowed(kind, state, exit_, exeFolder, elevated, storeBuild, limited)
                      End Function
        Dim yes = offered(RunKind.Delete, "failed", 12, system, False, False, True) AndAlso
                  offered(RunKind.DeleteNow, "failed", 12, system, False, False, True)
        yes = yes AndAlso offered(RunKind.Undo, "failed", 12, system, False, False, True)
        Dim no = Not offered(RunKind.Copy, "failed", 12, system, False, False, True) AndAlso
                 Not offered(RunKind.Delete, "failed", 2, system, False, False, True) AndAlso
                 Not offered(RunKind.Delete, "done", 12, system, False, False, True) AndAlso
                 Not offered(RunKind.Delete, "failed", 12, folder, False, False, True) AndAlso
                 Not offered(RunKind.Delete, "failed", 12, system, True, False, True) AndAlso
                 Not offered(RunKind.Delete, "failed", 12, system, False, True, True) AndAlso
                 Not offered(RunKind.Delete, "failed", 12, system, False, False, False)
        Check("runs:admin-delete-offered", yes AndAlso no, $"yes={yes} no={no}")

        Dim left = Path.Combine(folder, "admin")
        Directory.CreateDirectory(left)
        Dim kept = Path.Combine(left, "kept [1].txt")
        Dim changed = Path.Combine(left, "changed.txt")
        File.WriteAllText(kept, "1")
        File.WriteAllText(changed, "1")
        Dim items = AdminDelete.Snapshot({kept, changed, Path.Combine(left, "gone.txt"), "\\server\share\x.txt"})
        File.WriteAllText(changed, "22")
        Dim unchanged = AdminDelete.Unchanged(items)
        Check("runs:admin-delete-what-is-left", items.Count = 2 AndAlso unchanged.SequenceEqual({kept}),
              $"items={items.Count} unchanged={String.Join("|", unchanged)}")

        Dim store As New RunStore(Path.Combine(folder, "admin-store"))
        Dim plan = AdminDelete.Plan({kept}, True, store)
        Dim args = If(plan Is Nothing, New List(Of String)(), plan.Arguments("unused.chain.json", "e", "s"))
        Dim info = AdminDelete.StartInfo(Path.Combine(system, "filedo.exe"), args)
        Dim tooLong = Enumerable.Range(0, 400).Select(Function(i) Path.Combine(left, New String("n"c, 80) & i.ToString(Globalization.CultureInfo.InvariantCulture))).ToList()
        Check("runs:admin-delete-command", args.SequenceEqual({"--events", "e", "--stop-file", "s", "delete", kept, "--yes", "--permanent"}) AndAlso
              info.Verb = "runas" AndAlso info.UseShellExecute AndAlso info.WorkingDirectory = system AndAlso
              AdminDelete.Plan(tooLong, False, store) Is Nothing AndAlso AdminDelete.Plan(New List(Of String)(), False, store) Is Nothing,
              String.Join(" ", args))

        Dim undo = AdminDelete.UndoPlan(7).Arguments("unused.chain.json", "e", "s")
        Dim events = Path.Combine(left, "undo.events.jsonl")
        File.WriteAllText(events, "{""kind"":""result"",""data"":{""numbers"":{""restoredCount"":3}}}")
        Dim count = AdminDelete.Restored(events)
        Check("runs:admin-undo-command", undo.SequenceEqual({"--events", "e", "--stop-file", "s", "undo", "7"}) AndAlso
              count.HasValue AndAlso count.Value = 3, String.Join(" ", undo))

        Dim card = Path.Combine(left, "card.json")
        Dim waiting = False
        Dim absent = AdminDelete.CardExit(card, waiting)
        Dim absentWaits = waiting
        File.WriteAllText(card, "{""state"":""running""}")
        AdminDelete.CardExit(card, waiting)
        Dim runningWaits = waiting
        File.WriteAllText(card, "{""state"":""done"",""exitCode"":12}")
        Dim code = AdminDelete.CardExit(card, waiting)
        Check("runs:admin-delete-card-exit", absent = -1 AndAlso Not absentWaits AndAlso runningWaits AndAlso code = 12 AndAlso Not waiting,
              $"absent={absent} running={runningWaits} code={code}")
    End Sub

    ' Ctrl+Z takes Commander's newest own job by its FileDO run number; a run another program made meanwhile
    ' is never in the store; a host job with no result yet is neither settled nor cut off.
    Private Sub CheckUndo(w As CommanderWindow, sink As RecordingSink, folder As String)
        Dim store As New RunStore(Path.Combine(folder, "undo-store"))
        w.Runs = store
        Dim answer As JobAnswer = Nothing
        Dim older = w.SubmitJob(RunPlanner.Copy({"C:\a"}, Path.Combine(folder, "dst")), New JobChoice(), answer)
        Dim newer = w.SubmitJob(RunPlanner.Copy({"C:\b"}, Path.Combine(folder, "dst")), New JobChoice() With {.Place = JobPlace.Background}, answer)
        Dim waiting = w.SubmitJob(RunPlanner.Copy({"C:\c"}, Path.Combine(folder, "dst")), New JobChoice() With {.Place = JobPlace.Queue, .QueueName = "NAS"}, answer)
        CommanderWindow.SettleJob(older, "Passed", 41)
        store.Save(older)
        newer.Started = older.Started.AddSeconds(1)
        CommanderWindow.SettleJob(newer, "Passed", 42)
        store.Save(newer)
        waiting.Started = older.Started.AddSeconds(2)
        store.Save(waiting)
        Dim cut = store.Settle()
        Dim last = store.LastUndoable()
        Dim before = sink.Requests.Count
        Dim undo = If(last Is Nothing, Nothing, w.SubmitJob(RunPlanner.Undo(last.FileDoRun), New JobChoice(), answer))
        Dim got = sink.Requests.Skip(before).ToList()
        Check("runs:job-ctrl-z-own", last IsNot Nothing AndAlso last.FileDoRun = 42 AndAlso cut.Count = 0 AndAlso
              store.Load(waiting.Id).State = "running" AndAlso got.Count = 1 AndAlso got(0).Handed.SequenceEqual({"undo", "42"}) AndAlso
              got(0).PlaceWord = "now" AndAlso undo IsNot Nothing AndAlso undo.Kind = RunKind.Undo AndAlso Not undo.Undoable,
              $"last={If(last Is Nothing, "none", last.FileDoRun.ToString(Globalization.CultureInfo.InvariantCulture))} cut={cut.Count}")

        ' FILEDO-0836: plain-language undo feedback (no "Taking back FileDO run N" jargon).
        Dim delTarget = w.UndoTargetText(New RunRecord() With {.Kind = RunKind.Delete, .Items = 1, .FirstItem = "C:\SzaStage\Downloads\04_old-draft-to-recycle.txt"})
        Dim movTarget = w.UndoTargetText(New RunRecord() With {.Kind = RunKind.Move, .Items = 2, .FirstItem = "C:\a.txt", .Destination = "C:\dst"})
        Dim doingDel = w.Describe(RunPlanner.Undo(3, delTarget))
        Dim doneDel = w.ResultText(New RunRecord() With {.Kind = RunKind.Undo, .State = "done", .ExitCode = 0, .UndoOf = 3, .UndoTarget = delTarget}, doingDel)
        Dim doneMov = w.ResultText(New RunRecord() With {.Kind = RunKind.Undo, .State = "done", .ExitCode = 0, .UndoOf = 4, .UndoTarget = movTarget}, w.Describe(RunPlanner.Undo(4, movTarget)))
        Dim doingFallback = w.Describe(RunPlanner.Undo(5))
        Dim doneFallback = w.ResultText(New RunRecord() With {.Kind = RunKind.Undo, .State = "done", .ExitCode = 0, .UndoOf = 5}, doingFallback)
        ' The window speaks the host's language, so the expected phrases are built from the same texts.
        Dim phrase = Function(key As String, arg As Object) String.Format(Globalization.CultureInfo.CurrentCulture,
                                                                         CommanderText.T(key, w.LanguageCode), arg)
        Dim deleted = phrase("run.undo.delete", "04_old-draft-to-recycle.txt")
        Dim moved = phrase("run.undo.move", phrase("run.items." & CommanderText.PluralForm(2, w.LanguageCode), 2))
        Check("runs:undo-plain-wording",
              doingDel = phrase("run.undo.doing", deleted) AndAlso
              doneDel = phrase("run.undo.done", deleted) AndAlso
              doneMov = phrase("run.undo.done", moved) AndAlso
              Not doingFallback.Contains("FileDO run", StringComparison.OrdinalIgnoreCase) AndAlso
              Not doneFallback.Contains("FileDO run", StringComparison.OrdinalIgnoreCase),
              $"{doingDel} | {doneDel} | {doneMov} | {doingFallback} | {doneFallback}")
    End Sub

    ' Pumps the WPF dispatcher until condition is true or timeoutMs elapses.
    Private Function WaitDispatcherUntil(condition As Func(Of Boolean), Optional timeoutMs As Integer = 2000) As Boolean
        Dim watch = Diagnostics.Stopwatch.StartNew()
        Do
            Dispatcher.CurrentDispatcher.Invoke(Sub()
                                                End Sub, DispatcherPriority.Background)
            If condition() Then Return True
            Thread.Sleep(15)
        Loop While watch.ElapsedMilliseconds < timeoutMs
        Return condition()
    End Function

    ' FILEDO-0640 (OPS-03): TryStartUndo blocks duplicate in-flight submissions for the same FileDO run,
    ' and UndoRunNumber marks matching undoable run-store records as undone when the undo completes.
    Private Sub CheckUndoGuards(w As CommanderWindow, sink As RecordingSink, folder As String)
        Dim prevStore = w.Runs
        Dim prevCtx = SynchronizationContext.Current
        Dim store As New RunStore(Path.Combine(folder, "undo-guard-store"))
        w.Runs = store
        SynchronizationContext.SetSynchronizationContext(New DispatcherSynchronizationContext(Dispatcher.CurrentDispatcher))
        Try
            ' undo:no-double-submit
            Dim before = sink.Requests.Count
            Dim first = w.TryStartUndo(901L)
            Dim inFlight = w.IsUndoInFlight(901L)
            Dim second = w.TryStartUndo(901L)
            Dim invalidZero = w.TryStartUndo(0L)
            Dim tracked = WaitDispatcherUntil(Function() sink.Requests.Count > before AndAlso
                                                         w.ActiveJobs.Any(Function(j) j.Kind = RunKind.Undo AndAlso j.UndoOf = 901L))
            Dim stillBlocked = w.TryStartUndo(901L)
            Dim countAfter = sink.Requests.Count - before
            Dim handedOk = countAfter = 1 AndAlso sink.Requests(before).Handed.SequenceEqual({"undo", "901"})
            Dim job901 = w.ActiveJobs.FirstOrDefault(Function(j) j.Kind = RunKind.Undo AndAlso j.UndoOf = 901L)
            If job901 IsNot Nothing Then
                File.WriteAllText(job901.EventsPath, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Passed"",""numbers"":{""runId"":0}}}" & vbLf, New UTF8Encoding(False))
                w.PollJobs()
            End If
            Dim clearedAfter = Not w.IsUndoInFlight(901L)
            Check("undo:no-double-submit",
                  first AndAlso inFlight AndAlso Not second AndAlso Not invalidZero AndAlso tracked AndAlso
                  Not stillBlocked AndAlso handedOk AndAlso clearedAfter,
                  $"first={first} inFlight={inFlight} second={second} count={countAfter} cleared={clearedAfter}")

            ' undo:list-marks-undone
            Dim t0 = DateTime.UtcNow.AddMinutes(-5)
            Dim rDone As New RunRecord() With {.Id = "u902a", .Kind = RunKind.Copy, .Started = t0, .State = "done", .FileDoRun = 902L}
            Dim rFailed As New RunRecord() With {.Id = "u902b", .Kind = RunKind.Move, .Started = t0.AddSeconds(1), .State = "failed", .FileDoRun = 902L}
            Dim rOther As New RunRecord() With {.Id = "u903a", .Kind = RunKind.Copy, .Started = t0.AddSeconds(2), .State = "done", .FileDoRun = 903L}
            Dim rUndo As New RunRecord() With {.Id = "u902u", .Kind = RunKind.Undo, .Started = t0.AddSeconds(3), .State = "done", .FileDoRun = 902L}
            For Each r In {rDone, rFailed, rOther, rUndo}
                store.Save(r)
            Next
            w.UndoRunNumber(902L)
            Dim tracked902 = WaitDispatcherUntil(Function() w.ActiveJobs.Any(Function(j) j.Kind = RunKind.Undo AndAlso j.UndoOf = 902L))
            Dim job902 = w.ActiveJobs.FirstOrDefault(Function(j) j.Kind = RunKind.Undo AndAlso j.UndoOf = 902L)
            If job902 IsNot Nothing Then
                File.WriteAllText(job902.EventsPath, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Passed"",""numbers"":{""runId"":0}}}" & vbLf, New UTF8Encoding(False))
                w.PollJobs()
            End If
            Dim sDone = store.Load("u902a")?.State
            Dim sFailed = store.Load("u902b")?.State
            Dim sOther = store.Load("u903a")?.State
            Dim sUndo = store.Load("u902u")?.State
            Dim nextUndo = store.LastUndoable()
            Check("undo:list-marks-undone",
                  tracked902 AndAlso Not w.IsUndoInFlight(902L) AndAlso
                  sDone = "undone" AndAlso sFailed = "undone" AndAlso
                  sOther = "done" AndAlso sUndo = "done" AndAlso
                  nextUndo IsNot Nothing AndAlso nextUndo.FileDoRun = 903L,
                  $"done={sDone} failed={sFailed} other={sOther} undo={sUndo} next={If(nextUndo Is Nothing, "none", nextUndo.FileDoRun.ToString(Globalization.CultureInfo.InvariantCulture))}")

            ' FILEDO-0382 check 8: a job that has just ended and is not settled yet is what Ctrl+Z offers, not the older 903.
            Dim freshEvents = Path.Combine(folder, "undo-fresh.jsonl")
            File.WriteAllText(freshEvents, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Done"",""numbers"":{""runId"":904}}}" & vbLf, New UTF8Encoding(False))
            Dim fresh As New RunRecord() With {.Id = "u904a", .Kind = RunKind.Copy, .Started = DateTime.UtcNow, .State = "running", .HostRunId = "u904", .EventsPath = freshEvents, .Place = "now"}
            store.Save(fresh)
            w.TrackJob(fresh, "Copy a.txt to D:\dst")
            Dim offered = w.NextToUndo()
            Check("undo:just-ended-job-is-offered", offered IsNot Nothing AndAlso offered.FileDoRun = 904L,
                  If(offered Is Nothing, "none", offered.FileDoRun.ToString(Globalization.CultureInfo.InvariantCulture)))
        Finally
            w.Runs = prevStore
            SynchronizationContext.SetSynchronizationContext(prevCtx)
        End Try
    End Sub

    ' FILEDO-1286, FILEDO-1713: which sources lose their mark when a copy or move ends.
    Private Sub CheckSourceMarks(folder As String)
        Dim failedList = Path.Combine(folder, "marks-failed.lst")
        File.WriteAllText(failedList, "C:\m\b.txt" & vbCrLf & "C:\m\dir\inner.txt" & vbCrLf, New UTF8Encoding(False))
        Dim sources = {"C:\m\a.txt", "C:\m\b.txt", "C:\m\dir"}
        Dim done As New RunRecord() With {.Kind = RunKind.Copy, .State = "done", .ExitCode = 0}
        Dim partly As New RunRecord() With {.Kind = RunKind.Copy, .State = "failed", .ExitCode = 1, .FailedList = failedList}
        Dim stopped As New RunRecord() With {.Kind = RunKind.Copy, .State = "stopped", .ExitCode = 16}
        Dim move As New RunRecord() With {.Kind = RunKind.Move, .State = "done", .ExitCode = 0}
        Dim movePartly As New RunRecord() With {.Kind = RunKind.Move, .State = "failed", .ExitCode = 1, .FailedList = failedList}
        Dim moveStopped As New RunRecord() With {.Kind = RunKind.Move, .State = "stopped", .ExitCode = 16}
        Dim deleted As New RunRecord() With {.Kind = RunKind.Delete, .State = "done", .ExitCode = 0}
        Dim olderNode = Text.Json.Nodes.JsonNode.Parse("{""skippedOlderFiles"":1}")
        Dim all = CommanderWindow.CopiedSources(done, sources, Nothing)
        Dim some = CommanderWindow.CopiedSources(partly, sources, Nothing)
        Dim older = CommanderWindow.CopiedSources(done, sources, olderNode)
        Dim moveAll = CommanderWindow.CopiedSources(move, sources, Nothing)
        Dim moveSome = CommanderWindow.CopiedSources(movePartly, sources, Nothing)
        Dim moveOlder = CommanderWindow.CopiedSources(move, sources, olderNode)
        Check("jobs:copy-clears-marks",
              all.Count = 3 AndAlso some.SetEquals({"C:\m\a.txt"}) AndAlso older.Count = 0 AndAlso
              CommanderWindow.CopiedSources(stopped, sources, Nothing).Count = 0 AndAlso
              CommanderWindow.CopiedSources(partly, sources, Nothing, several:=True).Count = 0 AndAlso
              moveAll.Count = 3 AndAlso moveSome.SetEquals({"C:\m\a.txt"}) AndAlso moveOlder.Count = 0 AndAlso
              CommanderWindow.CopiedSources(moveStopped, sources, Nothing).Count = 0 AndAlso
              CommanderWindow.CopiedSources(movePartly, sources, Nothing, several:=True).Count = 0 AndAlso
              CommanderWindow.CopiedSources(deleted, sources, Nothing).Count = 0,
              $"all={all.Count} some={String.Join(";", some)} older={older.Count} moveAll={moveAll.Count} moveSome={String.Join(";", moveSome)} moveOlder={moveOlder.Count}")
    End Sub

    ' FILEDO-0642 (OPS-02, OPS-06): chain destination/verb extraction, redo/retry through FinishStep,
    ' and SubmitJob wrapping missing destinations with mkdir + copy/move chain.
    Private Sub CheckChainAndRedo(w As CommanderWindow, sink As RecordingSink, store As SettingsStore, folder As String)
        Dim prevStore = w.Runs
        Dim prevWay = store.SharedPart.GetString(JobPlanner.WaySetting)
        Dim prevClashWay = store.SharedPart.GetString(ClashPlanner.WaySetting)
        Dim prevClashRule = store.SharedPart.GetString(ClashPlanner.RuleSetting)
        Dim prevFolderDates = store.SharedPart.GetFlag(CommanderWindow.FolderDatesSetting, True)
        w.Runs = New RunStore(Path.Combine(folder, "chain-redo-store"))
        Try
            ' jobs:chain-destination-found
            Dim chainDir = Path.Combine(folder, "chain-test")
            Directory.CreateDirectory(chainDir)
            Dim chainDst = Path.Combine(folder, "chain-dst")
            Dim listFile = Path.Combine(chainDir, "items.txt")
            Dim failedFile = Path.Combine(chainDir, "failed.txt")
            File.WriteAllText(failedFile, Path.Combine(folder, "src", "a.txt") & vbLf, New UTF8Encoding(False))
            Dim copyChain = ClashPlanner.AsCommand(New List(Of List(Of String)) From {
                New List(Of String) From {"mkdir", chainDst},
                New List(Of String) From {"copy", "--items-from", listFile, chainDst}
            }, Path.Combine(chainDir, "copy.chain.json"))
            Dim moveChain = ClashPlanner.AsCommand(New List(Of List(Of String)) From {
                New List(Of String) From {"mkdir", chainDst},
                New List(Of String) From {"move", "--items-from", listFile, "to", chainDst, "--yes", "--on-conflict", "keep"}
            }, Path.Combine(chainDir, "move.chain.json"))
            Dim stripChain As New StripJob() With {.Verb = "chain", .Args = copyChain.ToList()}
            Dim retryCopy = ClashPlanner.RetryCommand(copyChain, failedFile)
            Dim retryMove = ClashPlanner.RetryCommand(moveChain, failedFile)
            Dim missingDest = ClashPlanner.DestinationOf({"chain", "--file", Path.Combine(chainDir, "missing.chain.json")})
            Check("jobs:chain-destination-found",
                  ClashPlanner.DestinationOf(copyChain) = chainDst AndAlso
                  ClashPlanner.DestinationOf(moveChain) = chainDst AndAlso
                  Not ClashPlanner.IsMove(copyChain) AndAlso
                  ClashPlanner.IsMove(moveChain) AndAlso
                  stripChain.Destination = chainDst AndAlso
                  retryCopy IsNot Nothing AndAlso retryCopy.SequenceEqual({"copy", "--items-from", failedFile, chainDst}) AndAlso
                  retryMove IsNot Nothing AndAlso retryMove.SequenceEqual({"move", "--items-from", failedFile, "to", chainDst, "--yes", "--on-conflict", "keep"}) AndAlso
                  missingDest = "",
                  $"copyDst={ClashPlanner.DestinationOf(copyChain)} moveDst={ClashPlanner.DestinationOf(moveChain)} strip={stripChain.Destination}")

            ' jobs:redo-goes-through-finish-step
            store.SharedPart.SetString(JobPlanner.WaySetting, "verified")
            store.SharedPart.SetString(ClashPlanner.WaySetting, "end")
            store.SharedPart.SetFlag(CommanderWindow.FolderDatesSetting, True)
            Dim srcA = Path.Combine(folder, "src", "a.txt")
            Dim srcB = Path.Combine(folder, "src", "b.txt")
            Dim redoChoice As JobChoice = Nothing
            Dim redoOne = w.BuildRedoCommand({New ClashItem() With {.Item = srcA, .Decision = ClashDecision.Replace}}, chainDst, False, redoChoice)
            Dim redoTwoChoice As JobChoice = Nothing
            Dim redoTwo = w.BuildRedoCommand({
                New ClashItem() With {.Item = srcA, .Decision = ClashDecision.Replace},
                New ClashItem() With {.Item = srcB, .Decision = ClashDecision.Rename}
            }, chainDst, False, redoTwoChoice)
            Dim twoStepsOk = False
            If redoTwo IsNot Nothing AndAlso redoTwo.Count = 3 AndAlso redoTwo(0) = "chain" AndAlso File.Exists(redoTwo(2)) Then
                Dim twoSteps = JsonNode.Parse(File.ReadAllText(redoTwo(2)))?("steps")?.AsArray()
                twoStepsOk = twoSteps IsNot Nothing AndAlso twoSteps.Count = 2 AndAlso
                             twoSteps.All(Function(st)
                                              Dim argsArr = st?("args")?.AsArray()
                                              If argsArr Is Nothing Then Return False
                                              Dim vals = argsArr.Select(Function(x) x.GetValue(Of String)()).ToList()
                                              Return vals.Contains("--verified") AndAlso vals.Contains("--keep-folder-dates")
                                          End Function)
            End If
            store.SharedPart.SetString(ClashPlanner.WaySetting, "fixed")
            store.SharedPart.SetString(ClashPlanner.RuleSetting, "newer")
            Dim retryChoice As JobChoice = Nothing
            Dim retryCmd = w.BuildRetryCommand(copyChain, failedFile, retryChoice)
            Dim retryRuleAt = If(retryCmd Is Nothing, -1, retryCmd.IndexOf("--on-conflict"))
            Check("jobs:redo-goes-through-finish-step",
                  redoChoice IsNot Nothing AndAlso redoChoice.Way = CopyWay.Verified AndAlso
                  redoOne IsNot Nothing AndAlso redoOne.Contains("--verified") AndAlso redoOne.Contains("--keep-folder-dates") AndAlso
                  twoStepsOk AndAlso
                  retryChoice IsNot Nothing AndAlso retryChoice.Way = CopyWay.Verified AndAlso
                  retryCmd IsNot Nothing AndAlso retryCmd.Contains("--keep-folder-dates") AndAlso
                  retryRuleAt >= 0 AndAlso retryRuleAt + 1 < retryCmd.Count AndAlso retryCmd(retryRuleAt + 1) = "newer",
                  $"redoOne={If(redoOne Is Nothing, "none", String.Join(" ", redoOne))} twoSteps={twoStepsOk} retry={If(retryCmd Is Nothing, "none", String.Join(" ", retryCmd))}")

            ' jobs:submit-creates-missing-destination
            store.SharedPart.SetString(JobPlanner.WaySetting, "smart")
            store.SharedPart.SetString(ClashPlanner.WaySetting, "end")
            Dim missingCopyDst = Path.Combine(folder, "missing-copy-dst")
            Dim missingMoveDst = Path.Combine(folder, "missing-move-dst")
            Dim existingDst = Path.Combine(folder, "existing-copy-dst")
            Directory.CreateDirectory(existingDst)
            Dim answer As JobAnswer = Nothing
            Dim before = sink.Requests.Count
            w.SubmitJob(RunPlanner.Copy(Sources(folder, 2), missingCopyDst), New JobChoice(), answer)
            w.SubmitJob(RunPlanner.Move(Sources(folder, 2), missingMoveDst), New JobChoice(), answer)
            w.SubmitJob(RunPlanner.Copy(Sources(folder, 2), existingDst), New JobChoice(), answer)
            Dim submitted = sink.Requests.Skip(before).ToList()
            Dim checkTwoStep = Function(cmd As List(Of String), wantVerb As String, wantDst As String) As Boolean
                                   If cmd Is Nothing OrElse cmd.Count <> 3 OrElse cmd(0) <> "chain" OrElse Not File.Exists(cmd(2)) Then Return False
                                   Dim arr = JsonNode.Parse(File.ReadAllText(cmd(2)))?("steps")?.AsArray()
                                   If arr Is Nothing OrElse arr.Count <> 2 Then Return False
                                   Dim s0 = arr(0)?("args")?.AsArray()?.Select(Function(x) x.GetValue(Of String)())?.ToList()
                                   Dim s1 = arr(1)?("args")?.AsArray()?.Select(Function(x) x.GetValue(Of String)())?.ToList()
                                   Return s0 IsNot Nothing AndAlso s0.SequenceEqual({"mkdir", wantDst}) AndAlso
                                          s1 IsNot Nothing AndAlso s1.Count > 0 AndAlso s1(0) = wantVerb AndAlso s1.Contains(wantDst)
                               End Function
            Dim copyWrapped = submitted.Count = 3 AndAlso checkTwoStep(submitted(0).Handed, "copy", missingCopyDst) AndAlso
                              ClashPlanner.DestinationOf(submitted(0).Handed) = missingCopyDst
            Dim moveWrapped = submitted.Count = 3 AndAlso checkTwoStep(submitted(1).Handed, "move", missingMoveDst) AndAlso
                              ClashPlanner.DestinationOf(submitted(1).Handed) = missingMoveDst
            Dim existingDirect = submitted.Count = 3 AndAlso submitted(2).Handed.Count > 0 AndAlso submitted(2).Handed(0) = "copy"
            Check("jobs:submit-creates-missing-destination",
                  copyWrapped AndAlso moveWrapped AndAlso existingDirect,
                  $"count={submitted.Count} copyWrapped={copyWrapped} moveWrapped={moveWrapped} existingDirect={existingDirect}")
        Finally
            w.Runs = prevStore
            store.SharedPart.SetString(JobPlanner.WaySetting, prevWay)
            store.SharedPart.SetString(ClashPlanner.WaySetting, prevClashWay)
            store.SharedPart.SetString(ClashPlanner.RuleSetting, prevClashRule)
            store.SharedPart.SetFlag(CommanderWindow.FolderDatesSetting, prevFolderDates)
        End Try
    End Sub

    ' FILEDO-0773: a refused job clears any stale "Done" run bar beneath it; a `switch-off` refusal shows the
    ' themed "Open FileDO Settings" button in the panel info strip and invokes the settings opener when clicked.
    Friend Sub CheckJobRefusal(w As CommanderWindow)
        Dim prevHook = w.OpenFileDoSettingsForTest
        Dim settingsOpened = 0
        w.OpenFileDoSettingsForTest = Sub() settingsOpened += 1
        Try
            w.RunLine.Visibility = Visibility.Visible
            w.ShowJobRefusal(New JobAnswer() With {.ExitCode = 12, .Reason = "switch-off", .Message = "switch is off"})
            Dim staleCleared = w.RunLine.Visibility = Visibility.Collapsed
            Dim stripShown = w.ActiveHost.InfoStrip.Visibility = Visibility.Visible AndAlso
                             w.ActiveHost.InfoText.Text.Contains("switch is off")
            Dim btnShown = w.ActiveHost.InfoAction.Visibility = Visibility.Visible AndAlso
                           CStr(w.ActiveHost.InfoAction.Content).Contains("FileDO")
            w.ActiveHost.InfoAction.RaiseEvent(New RoutedEventArgs(Button.ClickEvent))
            Dim clicked = settingsOpened = 1

            w.RunLine.Visibility = Visibility.Visible
            w.ShowJobRefusal(New JobAnswer() With {.ExitCode = 11, .Reason = "busy", .Message = "busy now"})
            Dim busyCleared = w.RunLine.Visibility = Visibility.Collapsed AndAlso
                              w.ActiveHost.InfoAction.Visibility = Visibility.Collapsed AndAlso
                              w.ActiveHost.InfoText.Text.Contains("busy now")

            w.ActiveHost.HideInfo()
            Dim hidden = w.ActiveHost.InfoStrip.Visibility = Visibility.Collapsed AndAlso
                         w.ActiveHost.InfoAction.Visibility = Visibility.Collapsed

            Check("runs:job-refusal-clears-stale-line-and-opens-settings",
                  staleCleared AndAlso stripShown AndAlso btnShown AndAlso clicked AndAlso busyCleared AndAlso hidden,
                  $"stale={staleCleared} strip={stripShown} btn={btnShown} click={clicked} busy={busyCleared} hidden={hidden}")
        Finally
            w.OpenFileDoSettingsForTest = prevHook
        End Try
    End Sub
End Module
