Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' The self-test rows of the pages Jobs and queues and History and undo and of the Enter row (FILEDO-0421,
' run from SelfTestSettings.Run): every new row reads and writes its store, the search finds it, its page
' resets it, and each choice reaches the job it changes. Jobs go to the recording sink; FileDO's state
' folder is a scratch one.
Friend Module SelfTestJobsSettings

    Private ReadOnly PageIds As String() = {"jobs-queues", "history-undo", "copy-move-delete"}

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "jobs-settings")
        Dim state = Path.Combine(root, "state")
        Directory.CreateDirectory(state)
        Dim savedState = Environment.GetEnvironmentVariable("FILEDO_STATE_DIR")
        Environment.SetEnvironmentVariable("FILEDO_STATE_DIR", state)
        Dim store As New SettingsStore(Path.Combine(root, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        w.Runs = New RunStore(Path.Combine(root, "store"))
        Try
            Dim sink As New RecordingSink() With {.Folder = root}
            w.JobSink = sink
            w.StripActionsInline = True
            Dim context As New SettingsContext With {.Host = CommanderSettings.KitHost(store), .Window = Function() w}
            CheckRows(context)
            CheckDefaults(context)
            CheckReadWrite(context, store.Folder)
            CheckSearch(context)
            CheckReset(context)
            CheckLines(w, sink, root)
            CheckQueueRule(w, sink, root)
            CheckQueueHold(context, w, sink, root)
            CheckHistoryFile(context)
            CheckWhenCloses(context, w, sink, root)
        Finally
            w.Close()
            Environment.SetEnvironmentVariable("FILEDO_STATE_DIR", savedState)
        End Try
    End Sub

    Private Function Rows(context As SettingsContext, pageId As String) As List(Of SettingBase)
        Return CommanderSettings.AllRows(CommanderSettings.Entry(pageId).Build(context)).ToList()
    End Function

    Private Function Flag(context As SettingsContext, pageId As String, rowId As String) As BoolSetting
        Return Rows(context, pageId).OfType(Of BoolSetting)().First(Function(r) r.Id = rowId)
    End Function

    Private Function Choice(context As SettingsContext, pageId As String, rowId As String) As ChoiceSetting
        Return Rows(context, pageId).OfType(Of ChoiceSetting)().First(Function(r) r.Id = rowId)
    End Function

    Private Function Lines(context As SettingsContext) As NumberSetting
        Return Rows(context, "history-undo").OfType(Of NumberSetting)().First(Function(r) r.Id = "history-lines")
    End Function

    Private Sub CheckRows(context As SettingsContext)
        Dim jobs = Rows(context, "jobs-queues").Select(Function(r) r.Id).ToList()
        Dim history = Rows(context, "history-undo").Select(Function(r) r.Id).ToList()
        ' The queue rows follow the starter queues (JobPlanner.Starters: Queue 1, NAS, USB), so the expected list is built from them.
        Dim queueRows = JobPlanner.Starters.SelectMany(Function(n) {"queue-rule-" & SettingsPageJobs.QueueRowKey(n),
                                                                     "queue-hold-" & SettingsPageJobs.QueueRowKey(n)}).ToArray()
        Dim expected = {"disk-lines", "progress-window", "clash-way", "clash-rule"}.Concat(queueRows).Concat({"queue-add"}).ToArray()
        Check("jobsset:rows", jobs.SequenceEqual(expected) AndAlso
                              history.SequenceEqual({"history-lines", "undo-all", "statistics-open"}), String.Join(",", jobs.Concat(history)))
    End Sub

    ' What the eight values read as, in one line.
    Private Function Values(context As SettingsContext) As String
        Return String.Join("|", Flag(context, "jobs-queues", "disk-lines").Read.Invoke(),
                           Choice(context, "jobs-queues", "clash-way").Read.Invoke(),
                           Choice(context, "jobs-queues", "clash-rule").Read.Invoke(),
                           Choice(context, "jobs-queues", "queue-rule-nas").Read.Invoke(),
                           Flag(context, "jobs-queues", "queue-hold-nas").Read.Invoke(),
                           Choice(context, "copy-move-delete", "enter-does").Read.Invoke(),
                           Lines(context).Read.Invoke(),
                           Flag(context, "history-undo", "undo-all").Read.Invoke())
    End Function

    Private Const Shipped As String = "True|end|keep||False|start|1000|False"
    Private Const Changed As String = "False|first|newer|rename|True|queue|250|True"

    Private Sub WriteChanged(context As SettingsContext)
        Flag(context, "jobs-queues", "disk-lines").Write.Invoke(False)
        Choice(context, "jobs-queues", "clash-way").Write.Invoke("first")
        Choice(context, "jobs-queues", "clash-rule").Write.Invoke("newer")
        Choice(context, "jobs-queues", "queue-rule-nas").Write.Invoke("rename")
        Flag(context, "jobs-queues", "queue-hold-nas").Write.Invoke(True)
        Choice(context, "copy-move-delete", "enter-does").Write.Invoke("queue")
        Lines(context).Write.Invoke(250)
        Flag(context, "history-undo", "undo-all").Write.Invoke(True)
    End Sub

    Private Sub CheckDefaults(context As SettingsContext)
        Dim read = Values(context)
        Check("jobsset:defaults", read = Shipped, read)
    End Sub

    Private Sub CheckReadWrite(context As SettingsContext, settingsFolder As String)
        WriteChanged(context)
        Dim read = Values(context)
        Dim saved As New SettingsStore(settingsFolder, "SELFTEST-PC")
        Dim onDisk = Not saved.SharedPart.GetFlag(JobSettings.DiskLinesSetting, True) AndAlso
                     saved.SharedPart.GetString(ClashPlanner.WaySetting) = "first" AndAlso
                     saved.SharedPart.GetString(JobSettings.EnterSetting) = "queue" AndAlso
                     saved.SharedPart.GetString(JobSettings.QueueRulesSetting) = "NAS=rename" AndAlso
                     saved.SharedPart.GetString(JobSettings.QueueHeldSetting) = "NAS" AndAlso
                     saved.SharedPart.GetFlag(JobSettings.UndoAllSetting, False)
        Check("jobsset:read-write", read = Changed AndAlso onDisk, read)
    End Sub

    Private Sub CheckSearch(context As SettingsContext)
        Dim missed As New List(Of String)()
        For Each pageId In PageIds
            For Each row In Rows(context, pageId)
                If pageId = "copy-move-delete" AndAlso row.Id <> "enter-does" Then Continue For
                If Not CommanderSettings.FindRows(context, row.Caption).Contains(pageId & "/" & row.Id) Then missed.Add(pageId & "/" & row.Id)
            Next
        Next
        Check("jobsset:search", missed.Count = 0, String.Join(",", missed))
    End Sub

    ' The kit's own "Reset this page" on the three pages (the values are the changed ones of CheckReadWrite).
    Private Sub CheckReset(context As SettingsContext)
        Dim parts = CType(context.Host, IKitHost).Parts
        For Each pageId In PageIds
            Dim page = DirectCast(CommanderSettingsTransfer.Prepare(CommanderSettings.Entry(pageId).Build(context)), SettingsPage)
            PageReset.Apply(page, PageReset.Plan(page, parts))
        Next
        Dim read = Values(context)
        Check("jobsset:reset", read = Shipped, read)
    End Sub

    Private Function CopyJob(w As CommanderWindow, sink As RecordingSink, folder As String, choice As JobChoice,
                             Optional move As Boolean = False) As Tuple(Of JobRequest, RunRecord)
        Dim answer As JobAnswer = Nothing
        Dim sources = {Path.Combine(folder, "a.txt")}.ToList()
        Dim destination = Path.Combine(folder, "dst")
        Dim record = w.SubmitJob(If(move, RunPlanner.Move(sources, destination), RunPlanner.Copy(sources, destination)), choice, answer)
        Return Tuple.Create(sink.Requests.Last(), record)
    End Function

    Private Function RuleOf(request As JobRequest) As String
        Dim at = request.Handed.IndexOf("--on-conflict")
        Return If(at < 0 OrElse at + 1 >= request.Handed.Count, "", request.Handed(at + 1))
    End Function

    Private Sub CheckLines(w As CommanderWindow, sink As RecordingSink, folder As String)
        Dim background As New JobChoice() With {.Place = JobPlace.Background}
        Dim lined = CopyJob(w, sink, folder, background)
        w.SetOperationFlag(JobSettings.DiskLinesSetting, False)
        Dim atOnce = CopyJob(w, sink, folder, background)
        w.SetOperationFlag(JobSettings.DiskLinesSetting, True)
        Check("jobsset:lines-off", lined.Item1.PlaceWord = "line" AndAlso atOnce.Item1.PlaceWord = "now" AndAlso atOnce.Item2.Place = "line",
              $"on={lined.Item1.PlaceWord} off={atOnce.Item1.PlaceWord} record={atOnce.Item2.Place}")
    End Sub

    Private Sub CheckQueueRule(w As CommanderWindow, sink As RecordingSink, folder As String)
        Directory.CreateDirectory(Path.Combine(folder, "dst"))
        Dim nas As New JobChoice() With {.Place = JobPlace.Queue, .QueueName = "NAS"}
        w.SetQueueRule("NAS", "newer")
        ' The queue's rule goes before the "fixed rule" way, and is no one else's.
        w.SetOperationText(ClashPlanner.WaySetting, "fixed")
        w.SetOperationText(ClashPlanner.RuleSetting, "replace")
        Dim copied = RuleOf(CopyJob(w, sink, folder, nas).Item1)
        Dim moved = RuleOf(CopyJob(w, sink, folder, nas, move:=True).Item1)
        Dim other = RuleOf(CopyJob(w, sink, folder, New JobChoice() With {.Place = JobPlace.Queue, .QueueName = "USB"}).Item1)
        Dim started = RuleOf(CopyJob(w, sink, folder, New JobChoice()).Item1)
        w.SetQueueRule("NAS", "")
        w.SetOperationText(ClashPlanner.WaySetting, "")
        w.SetOperationText(ClashPlanner.RuleSetting, "")
        Check("jobsset:queue-rule", copied = "newer" AndAlso moved = "newer" AndAlso other = "replace" AndAlso started = "replace",
              $"copy={copied} move={moved} usb={other} start={started}")
    End Sub

    Private Sub CheckQueueHold(context As SettingsContext, w As CommanderWindow, sink As RecordingSink, folder As String)
        sink.Changes.Clear()
        Flag(context, "jobs-queues", "queue-hold-nas").Write.Invoke(True)
        CopyJob(w, sink, folder, New JobChoice() With {.Place = JobPlace.Queue, .QueueName = "NAS"})
        Flag(context, "jobs-queues", "queue-hold-nas").Write.Invoke(False)
        ' The queue window's Hold and Start are the same setting.
        w.HoldQueue("USB", True)
        Dim window = Flag(context, "jobs-queues", "queue-hold-usb").Read.Invoke()
        w.HoldQueue("USB", False)
        Check("jobsset:queue-hold", window AndAlso Not w.QueueStoredHeld("USB") AndAlso
              sink.Changes.SequenceEqual({"hold NAS", "hold NAS", "release NAS", "hold USB", "release USB"}), String.Join(",", sink.Changes))
    End Sub

    Private Sub CheckHistoryFile(context As SettingsContext)
        Dim target = JobSettings.HistoryFile()
        File.WriteAllText(target, "{""other"": ""kept"", ""historyLimit"": 5}")
        Dim floor = Lines(context).Read.Invoke()
        Lines(context).Write.Invoke(300)
        Dim text = File.ReadAllText(target)
        File.WriteAllText(target, "not json")
        Dim refused = Not JobSettings.WriteHistoryLimit(500) AndAlso File.ReadAllText(target) = "not json"
        File.Delete(target)
        Check("jobsset:history-file", floor = JobSettings.HistoryMin AndAlso text.Contains("""other""") AndAlso
              text.Contains("""historyLimit"": 300") AndAlso refused, $"floor={floor} refused={refused} {text}")
    End Sub

    ' FILEDO-0422: the page When Commander closes (its rows, defaults, store, search and reset) and what closing does
    ' with Commander's jobs - keep them, stop them, or stay open. The notice and sound live in SharedPrefs, which the
    ' self-test answers from memory; jobs go to the recording sink.
    Private Sub CheckWhenCloses(context As SettingsContext, w As CommanderWindow, sink As RecordingSink, folder As String)
        Const Page = "when-closes"
        Dim ids = Rows(context, Page).Select(Function(r) r.Id).ToList()
        Dim read = Function() String.Join("|", Choice(context, Page, "on-close").Read.Invoke(), Flag(context, Page, "logon-jobs").Read.Invoke(),
                                          Flag(context, Page, "end-notice").Read.Invoke(), Flag(context, Page, "end-sound").Read.Invoke())
        SharedPrefs.ValuesForTest?.Remove(SharedPrefs.FinishNoticeValueName)
        SharedPrefs.ValuesForTest?.Remove(SharedPrefs.FinishSoundValueName)
        SharedPrefs.ValuesForTest?.Remove(SharedPrefs.ContinueAfterLogonValueName)
        ' FILEDO-0423: a startup entry of the person's own is there, so the row writes none and takes none away.
        Const OwnEntry = """C:\FileDO\filedo_win.exe"" --startup"
        If SharedPrefs.ValuesForTest IsNot Nothing Then SharedPrefs.ValuesForTest(SharedPrefs.RunValueForTest) = OwnEntry
        Dim shipped = read()
        Choice(context, Page, "on-close").Write.Invoke("stop")
        Flag(context, Page, "logon-jobs").Write.Invoke(True)
        Flag(context, Page, "end-notice").Write.Invoke(False)
        Flag(context, Page, "end-sound").Write.Invoke(True)
        Dim changed = read()
        Dim stored = w.SavedOnClose() = "stop" AndAlso Not SharedPrefs.FinishNotice() AndAlso SharedPrefs.FinishSound() AndAlso
                     SharedPrefs.ContinueAfterLogon() AndAlso SharedPrefs.ReadRunEntry() = OwnEntry
        Dim missed = Rows(context, Page).Where(Function(r) Not CommanderSettings.FindRows(context, r.Caption).Contains(Page & "/" & r.Id)).Select(Function(r) r.Id).ToList()
        Dim parts = CType(context.Host, IKitHost).Parts
        Dim prepared = DirectCast(CommanderSettingsTransfer.Prepare(CommanderSettings.Entry(Page).Build(context)), SettingsPage)
        PageReset.Apply(prepared, PageReset.Plan(prepared, parts))
        Dim reset = read()
        Dim entryKept = SharedPrefs.ReadRunEntry() = OwnEntry
        SharedPrefs.ValuesForTest?.Remove(SharedPrefs.RunValueForTest)
        Check("jobsset:close-page", ids.SequenceEqual({"on-close", "logon-jobs", "end-notice", "end-sound"}) AndAlso shipped = "ask|False|True|False" AndAlso
                                    changed = "stop|True|False|True" AndAlso stored AndAlso missed.Count = 0 AndAlso reset = "ask|False|True|False" AndAlso entryKept,
              $"rows={String.Join(",", ids)} shipped={shipped} changed={changed} stored={stored} missed={String.Join(",", missed)} reset={reset} entry kept={entryKept}")

        ' The decision: no jobs closes at once; "stop" never asks; "ask" takes the person's answer.
        Dim asked = 0
        Dim answer = "keep"
        Dim ask = Function()
                      asked += 1
                      Return answer
                  End Function
        Dim table = String.Join(",", CommanderWindow.CloseDecision("ask", 0, ask), CommanderWindow.CloseDecision("stop", 2, ask),
                                CommanderWindow.CloseDecision("", 2, ask))
        answer = "stop"
        table &= "," & CommanderWindow.CloseDecision("ask", 1, ask)
        answer = "x"
        table &= "," & CommanderWindow.CloseDecision("ask", 1, ask)
        Check("jobsset:close-decision", table = "close,stop,keep,stop,cancel" AndAlso asked = 3, $"{table} asked={asked}")

        ' Closing with a job: Keep leaves it to the tray (no stop sent), Stop sends one, Cancel keeps the window open.
        Dim submit = Function()
                         Dim answer0 As JobAnswer = Nothing
                         Dim r = w.SubmitJob(RunPlanner.Copy({Path.Combine(folder, "a.txt")}.ToList(), Path.Combine(folder, "dst")),
                                             New JobChoice() With {.Place = JobPlace.Background}, answer0)
                         w.TrackJob(r, "copy")
                         Return r
                     End Function
        Choice(context, Page, "on-close").Write.Invoke("ask")
        sink.Stops.Clear()
        submit()
        w.CloseAnswerForTest = Function() "cancel"
        Dim e1 As New System.ComponentModel.CancelEventArgs()
        w.OnClosingWithJobs(Nothing, e1)
        w.CloseAnswerForTest = Function() "keep"
        Dim e2 As New System.ComponentModel.CancelEventArgs()
        w.OnClosingWithJobs(Nothing, e2)
        Dim keptNoStop = sink.Stops.Count = 0 AndAlso w.ActiveJobs.Count = 0
        Dim second = submit()
        Choice(context, Page, "on-close").Write.Invoke("stop")
        w.CloseAnswerForTest = Function() "keep"
        Dim e3 As New System.ComponentModel.CancelEventArgs()
        w.OnClosingWithJobs(Nothing, e3)
        Choice(context, Page, "on-close").Write.Invoke("ask")
        w.CloseAnswerForTest = Nothing
        Check("jobsset:close-keep-stop", e1.Cancel AndAlso Not e2.Cancel AndAlso keptNoStop AndAlso Not e3.Cancel AndAlso
                                         sink.Stops.SequenceEqual({second.HostRunId}) AndAlso w.ActiveJobs.Count = 0,
              $"cancel={e1.Cancel} keep={Not e2.Cancel}/{keptNoStop} stop={String.Join(",", sink.Stops)}")
    End Sub

End Module
