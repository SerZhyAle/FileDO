Option Strict On
Option Explicit On
Option Infer On

Imports System.ComponentModel
Imports System.Globalization
Imports System.IO
Imports System.Windows.Controls.Primitives
Imports System.Windows.Threading

' Start, Background and Queue on every route of Commander (FILEDO-0417). F5/F6, F8, a drop, the command
' list, a typed FileDO command, a .lst batch and Ctrl+Z hand one FileDO command to the job host of FileDO's
' tray program (JobClient.vb); the selection travels as one list file, so one action is one job with one
' undo. The run line follows the newest job through the events file the host names. With no host at all,
' Start runs the M1 way (its own FileDO process) and Background/Queue say so.
Partial Public NotInheritable Class CommanderWindow

    Private _jobSink As IJobSink
    Private ReadOnly _jobs As New List(Of TrackedJob)()
    Private ReadOnly _recentJobDescribes As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
    Private ReadOnly _pendingUndos As New HashSet(Of Long)()
    Private _jobTimer As DispatcherTimer

    Private NotInheritable Class TrackedJob
        Public Record As RunRecord
        Public Describe As String
        Public After As Action(Of RunRecord)
        ' FILEDO-0590: what the job was asked to work on, and how many beats its card was waited for.
        Public Sources As List(Of String)
        ' FILEDO-1286: what the clash decisions leave behind, and whether the command is more than one copy.
        Public Held As List(Of String)
        Public SeveralSteps As Boolean
        ' FILEDO-1615, FILEDO-1713: the marks a copy or move released when it started.
        Public Released As List(Of String)
        Public CardWaitUntil As Long?
        ' FILEDO-1986: the result already read (its line is read once), and whether the count of kept files is
        ' the engine's because nothing looked at the destination before the job.
        Public Result As Tuple(Of String, Long)
        Public Kept As Long
        Public EngineCounts As Boolean
        ' FILEDO-0434: owning installed program for external program jobs, so switch-off refusals open its settings.
        Public ProgramOwner As FoundProgram
        Public DeclaredAction As DeclaredFileAction
        Public EventsOffset As Long
    End Class

    ' Where the jobs go: FileDO's command pipe; the self-test puts a recording sink here.
    Friend Property JobSink As IJobSink
        Get
            If _jobSink Is Nothing Then _jobSink = New PipeJobSink()
            Return _jobSink
        End Get
        Set(value As IJobSink)
            _jobSink = value
        End Set
    End Property

    ' Commander's jobs that run or wait in the host.
    Friend ReadOnly Property ActiveJobs As List(Of RunRecord)
        Get
            Return _jobs.Select(Function(j) j.Record).ToList()
        End Get
    End Property

    ' ---- one job ----------------------------------------------------------------------------------

    ' Hands one plan to the host and keeps its record: the selection as one list file, the command with the
    ' way of copying, the place and the queue. Nothing when the host did not take it (the answer says why).
    ' Synchronous: the window calls it off its thread, the self-test directly.
    Friend Function SubmitJob(plan As RunPlan, choice As JobChoice, ByRef answer As JobAnswer,
                              Optional handed As List(Of String) = Nothing, Optional workingDir As String = "") As RunRecord
        answer = Nothing
        If choice Is Nothing Then choice = New JobChoice()
        If handed Is Nothing AndAlso NeedsClashCheck(plan, choice) Then RunPlanner.FindClashes(plan)
        Dim id = _runStore.NewId()
        Dim listFile = _runStore.PathOf(id, ".items.txt")
        Dim command = handed
        If command Is Nothing AndAlso plan.Settled IsNot Nothing AndAlso (plan.Kind = RunKind.Copy OrElse plan.Kind = RunKind.Move) Then
            command = CheckedCommand(plan, listFile, choice)
        ElseIf command Is Nothing Then
            If JobPlanner.UsesList(plan.Kind) Then JobPlanner.WriteList(listFile, plan.Sources)
            command = JobPlanner.Command(plan, listFile, choice.Way, choice.CopyVerb)
            If command IsNot Nothing Then
                FinishStep(command, plan.Kind, choice, plan.KeepExisting)
                If (plan.Kind = RunKind.Copy OrElse plan.Kind = RunKind.Move) AndAlso
                   Not String.IsNullOrEmpty(plan.Destination) AndAlso Not Directory.Exists(plan.Destination) Then
                    Dim steps As New List(Of List(Of String)) From {
                        New List(Of String) From {"mkdir", plan.Destination},
                        command
                    }
                    command = ClashPlanner.AsCommand(steps, Path.ChangeExtension(listFile, ".chain.json"))
                End If
            End If
        End If
        If command Is Nothing OrElse command.Count = 0 Then Return Nothing
        ' FILEDO-0421: with the lines per disk off, a background job starts at once; its record keeps the person's word.
        Dim place = If(choice.Place = JobPlace.Background AndAlso Not DiskLinesOn(), JobPlace.Start, choice.Place)
        Dim request As New JobRequest() With {.Place = place, .QueueName = If(choice.QueueName, ""), .WorkingDir = If(workingDir, "")}
        request.Handed.AddRange(command)
        ' A queue held in Settings is held in the host before the job reaches it (the host's queues live in memory).
        Dim hold As JobAnswer = Nothing
        If choice.Place = JobPlace.Queue AndAlso QueueStoredHeld(choice.QueueName) Then hold = JobSink.HoldQueue(choice.QueueName, True)
        answer = If(hold Is Nothing OrElse hold.Accepted, JobSink.Submit(request), hold)
        If answer Is Nothing OrElse Not answer.Accepted Then
            Try
                File.Delete(listFile)
            Catch
            End Try
            Return Nothing
        End If
        Dim record As New RunRecord() With {
            .Id = id, .Kind = plan.Kind, .Started = DateTime.UtcNow, .Items = plan.Sources.Count,
            .FirstItem = plan.Sources.FirstOrDefault(), .Destination = plan.Destination, .UndoOf = plan.UndoRunId,
            .UndoTarget = plan.UndoTarget,
            .KeepTree = plan.KeepTree, .BaseRoot = plan.BaseRoot,
            .ClashCount = plan.Clashes.Count, .ClashesComplete = plan.ClashesComplete, .Clashes = plan.Clashes.Take(200).ToList(),
            .HostRunId = answer.RunId, .EventsPath = answer.EventsPath, .Place = New JobRequest() With {.Place = choice.Place}.PlaceWord,
            .QueueName = If(choice.Place = JobPlace.Queue, choice.QueueName, ""), .LowPriority = request.LowPriority
        }
        _runStore.Save(record)
        Return record
    End Function

    ' Submits one external sibling-program job (FILEDO-0434) through the private authenticated adapter of the host.
    Friend Function SubmitProgramJob(payload As ProgramJobPayload, sources As IList(Of String), choice As JobChoice,
                                     ByRef answer As JobAnswer, Optional workingDir As String = "") As RunRecord
        answer = Nothing
        If payload Is Nothing OrElse payload.Steps.Count = 0 Then Return Nothing
        If choice Is Nothing Then choice = New JobChoice()
        Dim id = _runStore.NewId()
        Dim place = If(choice.Place = JobPlace.Background AndAlso Not DiskLinesOn(), JobPlace.Start, choice.Place)
        Dim request As New JobRequest() With {
            .Place = place,
            .QueueName = If(choice.QueueName, ""),
            .WorkingDir = If(workingDir, ""),
            .External = payload
        }
        Dim hold As JobAnswer = Nothing
        If choice.Place = JobPlace.Queue AndAlso QueueStoredHeld(choice.QueueName) Then hold = JobSink.HoldQueue(choice.QueueName, True)
        answer = If(hold Is Nothing OrElse hold.Accepted, JobSink.Submit(request), hold)
        If answer Is Nothing OrElse Not answer.Accepted Then Return Nothing
        Dim srcList = If(sources, Array.Empty(Of String)()).ToList()
        Dim record As New RunRecord() With {
            .Id = id, .Kind = RunKind.Command, .Started = DateTime.UtcNow, .Items = srcList.Count,
            .FirstItem = srcList.FirstOrDefault(), .Destination = payload.Destination,
            .HostRunId = answer.RunId, .EventsPath = answer.EventsPath,
            .Place = New JobRequest() With {.Place = choice.Place}.PlaceWord,
            .QueueName = If(choice.Place = JobPlace.Queue, choice.QueueName, "")
        }
        _runStore.Save(record)
        Return record
    End Function

    Friend Async Sub StartProgramJob(owner As FoundProgram, payload As ProgramJobPayload, sources As IList(Of String),
                                     choice As JobChoice, Optional workingDir As String = "",
                                     Optional after As Action(Of RunRecord) = Nothing,
                                     Optional declaredAction As DeclaredFileAction = Nothing,
                                     Optional onNotStarted As Action = Nothing)
        If payload Is Nothing Then
            onNotStarted?.Invoke()
            Return
        End If
        If choice IsNot Nothing AndAlso choice.Place = JobPlace.Queue Then RememberChoice(choice, False)
        Dim answer As JobAnswer = Nothing
        Dim record As RunRecord = Nothing
        Try
            If ProgramsInline Then
                record = SubmitProgramJob(payload, sources, choice, answer, workingDir)
            Else
                record = Await Task.Run(Function() SubmitProgramJob(payload, sources, choice, answer, workingDir))
            End If
        Catch
            onNotStarted?.Invoke()
            ShowJobRefusal(JobAnswer.Unreachable(""))
            Return
        End Try
        If record Is Nothing Then
            onNotStarted?.Invoke()
            ShowJobRefusal(answer)
            Return
        End If
        _jobs.Add(New TrackedJob() With {
            .Record = record,
            .Describe = If(String.IsNullOrEmpty(payload.Describe), payload.Verb, payload.Describe),
            .After = after,
            .Sources = If(sources, Array.Empty(Of String)()).ToList(),
            .ProgramOwner = owner,
            .DeclaredAction = declaredAction
        })
        FollowJobs()
        ShowJobLine()
        SyncCyrFlipKeepAwake(True)
    End Sub

    ' The folder dates, low priority and the clash rule of one copy or move step: the queue's own rule first, else
    ' the rule of the "fixed rule" way.
    Private Sub FinishStep(command As List(Of String), kind As RunKind, choice As JobChoice, Optional keepExisting As Boolean = False)
        AddFolderDates(command, kind)
        AddLowPriority(command, kind, choice.Place)
        Dim queueRule = RuleOfChoice(choice)
        If keepExisting Then
            ClashPlanner.ApplyRule(command, kind, ClashDecision.Skip)
        ElseIf queueRule <> "" Then
            ClashPlanner.ApplyRule(command, kind, ClashPlanner.DecisionOf(queueRule))
        ElseIf SavedClashWay() = ClashWay.FixedRule Then
            ClashPlanner.ApplyRule(command, kind, SavedClashRule())
        End If
    End Sub

    ' FILEDO-1986: whether the destination must be looked at before the job. In the "at the end" way with no
    ' queue rule the engine finds the same clashes itself, so the job starts at once.
    Friend Function NeedsClashCheck(plan As RunPlan, choice As JobChoice) As Boolean
        If (plan.Kind <> RunKind.Copy AndAlso plan.Kind <> RunKind.Move) OrElse plan.Settled IsNot Nothing Then Return False
        Return plan.KeepExisting OrElse (choice IsNot Nothing AndAlso RuleOfChoice(choice) <> "") OrElse SavedClashWay() <> ClashWay.AtEnd
    End Function

    Private Function RuleOfChoice(choice As JobChoice) As String
        Return If(choice.Place = JobPlace.Queue, QueueRule(choice.QueueName), "")
    End Function

    ' FILEDO-0419 "check first": the items without a clash as usual (merged folders keep existing files so
    ' non-clashing files inside them still transfer), the settled ones by their decisions - one job.
    Private Function CheckedCommand(plan As RunPlan, listFile As String, choice As JobChoice) As List(Of String)
        Dim settled = New HashSet(Of String)(plan.Settled.Select(Function(s) s.Item), StringComparer.OrdinalIgnoreCase)
        Dim steps As New List(Of List(Of String))()
        If Not String.IsNullOrEmpty(plan.Destination) AndAlso Not Directory.Exists(plan.Destination) Then
            steps.Add(New List(Of String) From {"mkdir", plan.Destination})
        End If
        Dim rest = plan.Sources.Where(Function(s) Not settled.Contains(s)).ToList()
        If rest.Count > 0 Then
            JobPlanner.WriteList(listFile, rest)
            Dim first = JobPlanner.Command(plan, listFile, choice.Way, choice.CopyVerb)
            If first IsNot Nothing Then
                ClashPlanner.ApplyRule(first, plan.Kind, ClashDecision.Skip)
                steps.Add(first)
            End If
        End If
        steps.AddRange(ClashPlanner.SettledSteps(plan.Settled, plan.Destination, plan.Kind = RunKind.Move,
                                                 Path.ChangeExtension(listFile, ".settled"), choice.Way, plan.Sources,
                                                 plan.KeepTree, plan.BaseRoot))
        For Each s In steps
            If s.Count > 0 AndAlso Not String.Equals(s(0), "mkdir", StringComparison.OrdinalIgnoreCase) Then
                AddFolderDates(s, plan.Kind)
                AddLowPriority(s, plan.Kind, choice.Place)
            End If
        Next
        Return ClashPlanner.AsCommand(steps, Path.ChangeExtension(listFile, ".chain.json"))
    End Function

    Friend Function SavedClashWay() As ClashWay
        Return ClashPlanner.WayOf(_store.SharedPart.GetString(ClashPlanner.WaySetting))
    End Function

    Friend Function SavedClashRule() As ClashDecision
        Return ClashPlanner.DecisionOf(_store.SharedPart.GetString(ClashPlanner.RuleSetting))
    End Function

    ' "Check first": the clashing items in the clash list before anything is written. False when cancelled.
    Private Function SettleFirst(plan As RunPlan, choice As JobChoice) As Boolean
        ' A queue with its own rule never asks.
        If plan.KeepExisting OrElse RuleOfChoice(choice) <> "" OrElse SavedClashWay() <> ClashWay.CheckFirst OrElse plan.Settled IsNot Nothing Then Return True
        If plan.Kind <> RunKind.Copy AndAlso plan.Kind <> RunKind.Move Then Return True
        Dim items = ClashPlanner.ClashingItems(plan)
        If items.Count = 0 Then Return True
        Dim settled = ClashListWindow.Ask(Me, items, LanguageCode, AddressOf Role, destination:=plan.Destination)
        If settled Is Nothing Then Return False
        plan.Settled = settled
        Return True
    End Function

    ' "Ask before a clash rule overwrites a file": a fixed or queue rule that replaces, with a clash in sight
    ' (or a clash search that could not finish). A list the user settled by hand is not a rule.
    Friend Function AsksBeforeOverwrite(plan As RunPlan, choice As JobChoice) As Boolean
        If plan.Kind <> RunKind.Copy AndAlso plan.Kind <> RunKind.Move Then Return False
        If plan.KeepExisting OrElse plan.Settled IsNot Nothing OrElse Not Questions.Asks(_store.SharedPart, Questions.Overwrite) Then Return False
        Dim queueRule = RuleOfChoice(choice)
        Dim rule = If(queueRule <> "", ClashPlanner.DecisionOf(queueRule),
                      If(SavedClashWay() = ClashWay.FixedRule, SavedClashRule(), ClashDecision.Skip))
        If rule <> ClashDecision.Replace AndAlso rule <> ClashDecision.Newer Then Return False
        RunPlanner.FindClashes(plan)
        Return plan.Clashes.Count > 0 OrElse Not plan.ClashesComplete
    End Function

    Private Function ConfirmOverwrite(plan As RunPlan) As Boolean
        Return ConfirmPrompt.Ask(Me, TT(If(plan.Kind = RunKind.Move, "fkey.f6", "fkey.f5")), TT("ask.overwrite.rule"),
                                 TT("ask.overwrite.rule.yes"), LanguageCode, AddressOf Role)
    End Function

    ' "Redo these": the clash list of a finished job, settled in the window, runs as one job.
    ' A tree run is redone as a tree: host jobs carry their handed command to
    ' read the flags from, local runs their record's mode.
    Friend Sub RedoClashes(clashList As String, destination As String, move As Boolean,
                           Optional keepTree As Boolean = False, Optional baseRoot As String = "",
                           Optional sourceArgs As IList(Of String) = Nothing)
        Dim items = ClashPlanner.ReadList(clashList)
        If items.Count = 0 OrElse String.IsNullOrEmpty(destination) Then Return
        Dim settled = ClashListWindow.Ask(Me, items, LanguageCode, AddressOf Role, destination:=destination)
        If settled Is Nothing Then Return
        Dim choice As JobChoice = Nothing
        Dim command = BuildRedoCommand(settled, destination, move, choice, keepTree, baseRoot, sourceArgs)
        If command Is Nothing Then Return
        Dim again = settled.Where(Function(i) i.Decision <> ClashDecision.Skip).Select(Function(i) i.Item).ToList()
        StartJob(Function() HandedPlan(move, again, destination), choice, handed:=command)
    End Sub

    ' A ready copy or move command under the words and the record of one: the strip, the run line and Ctrl+Z name
    ' the files and where they go, never the command line (FILEDO-0382).
    Friend Shared Function HandedPlan(move As Boolean, sources As IEnumerable(Of String), destination As String) As RunPlan
        Dim plan As New RunPlan() With {.Kind = If(move, RunKind.Move, RunKind.Copy), .Destination = destination}
        plan.Sources.AddRange(sources)
        Return plan
    End Function

    Friend Function BuildRedoCommand(settled As IEnumerable(Of ClashItem), destination As String, move As Boolean, ByRef choice As JobChoice,
                                       Optional keepTree As Boolean = False, Optional baseRoot As String = "",
                                       Optional sourceArgs As IList(Of String) = Nothing) As List(Of String)
        Dim base = _runStore.PathOf(_runStore.NewId(), ".redo")
        choice = New JobChoice() With {.Way = SavedWay()}
        If sourceArgs IsNot Nothing Then
            Dim tree = ClashPlanner.KeepTreeOfArgs(sourceArgs)
            keepTree = tree.Item1
            baseRoot = tree.Item2
        End If
        Dim kind = If(move, RunKind.Move, RunKind.Copy)
        Dim steps = ClashPlanner.SettledSteps(settled, destination, move, base, choice.Way, Nothing, keepTree, baseRoot)
        For Each s In steps
            FinishStep(s, kind, choice)
        Next
        Return ClashPlanner.AsCommand(steps, base & ".chain.json")
    End Function

    ' "Retry the failed items only": the job's own verb on its failed list.
    Friend Sub RetryFailed(args As IList(Of String), failedList As String)
        Dim choice As JobChoice = Nothing
        Dim command = BuildRetryCommand(args, failedList, choice)
        If command Is Nothing Then Return
        StartJob(Function() HandedPlan(ClashPlanner.IsMove(args), ClashPlanner.ReadList(failedList), ClashPlanner.DestinationOf(args)), choice, handed:=command)
    End Sub

    Friend Function BuildRetryCommand(args As IList(Of String), failedList As String, ByRef choice As JobChoice) As List(Of String)
        Dim command = ClashPlanner.RetryCommand(args, failedList)
        If command Is Nothing Then Return Nothing
        choice = New JobChoice() With {.Way = SavedWay()}
        Dim kind = If(ClashPlanner.IsMove(args), RunKind.Move, RunKind.Copy)
        FinishStep(command, kind, choice)
        Return command
    End Function

    ' True when an undo for this FileDO run number is already submitted and has not finished yet.
    Friend Function IsUndoInFlight(fileDoRun As Long) As Boolean
        Return fileDoRun > 0 AndAlso _pendingUndos.Contains(fileDoRun)
    End Function

    ' Marks every undoable run-store record matching this FileDO run number as undone so Ctrl+Z skips it.
    Friend Sub MarkRunUndone(fileDoRun As Long)
        If fileDoRun <= 0 OrElse _runStore Is Nothing Then Return
        For Each taken In _runStore.FindUndoableByFileDoRun(fileDoRun)
            taken.State = "undone"
            _runStore.Save(taken)
        Next
    End Sub

    ' Starts an undo job for a FileDO run number unless one is already in flight.
    Friend Function TryStartUndo(fileDoRun As Long, Optional after As Action(Of RunRecord) = Nothing,
                                 Optional targetDescription As String = "", Optional sourceRecord As RunRecord = Nothing) As Boolean
        If fileDoRun <= 0 Then Return False
        If _pendingUndos.Contains(fileDoRun) Then
            ShowNote(ActiveHost, TT("run.busy"))
            Return False
        End If
        Dim target = ""
        If sourceRecord IsNot Nothing Then
            target = UndoTargetText(sourceRecord)
        ElseIf _runStore IsNot Nothing Then
            Dim orig = _runStore.FindLastByFileDoRun(fileDoRun)
            If orig IsNot Nothing Then target = UndoTargetText(orig)
        End If
        ' The undo list's own words are a whole phrase ("Copying a to b"): quoted, so "Undid .." stays readable.
        If String.IsNullOrEmpty(target) AndAlso Not String.IsNullOrWhiteSpace(targetDescription) Then target = """" & targetDescription.Trim() & """"
        _pendingUndos.Add(fileDoRun)
        StartJob(Function() RunPlanner.Undo(fileDoRun, target), New JobChoice(),
                 Sub(r)
                     _pendingUndos.Remove(fileDoRun)
                     If r.State = "done" Then MarkRunUndone(fileDoRun)
                     after?.Invoke(r)
                 End Sub,
                 onNotStarted:=Sub() _pendingUndos.Remove(fileDoRun))
        Return True
    End Function

    ' The undo list's Undo: FileDO's run by its number.
    Friend Sub UndoRunNumber(fileDoRun As Long, Optional targetDescription As String = "")
        TryStartUndo(fileDoRun, targetDescription:=targetDescription)
    End Sub

    ' The self-test intercepts opening FileDO's Settings page here instead of starting a live process.
    Friend Property OpenFileDoSettingsForTest As Action

    ' Opens FileDO's Settings page via its safe `settings show` command (falls back to launching filedo_win.exe).
    Friend Sub OpenFileDoSettings()
        If OpenFileDoSettingsForTest IsNot Nothing Then
            OpenFileDoSettingsForTest.Invoke()
            Return
        End If
        Task.Run(Sub()
                     Dim ans = PipeJobSink.OpenSettings()
                     If ans Is Nothing OrElse ans.NoHost Then
                         Dim exe = FindFileDo()
                         If exe IsNot Nothing Then StartFileDo(exe, False)
                     End If
                 End Sub)
    End Sub

    ' Clears a stale completed-run banner when a subsequent job fails or is refused (FILEDO-0773).
    Private Sub ClearStaleRunLine()
        If _run IsNot Nothing Then Return
        OfferAsAdmin(Nothing, Nothing)
        _lastRecord = Nothing
        If _runLine IsNot Nothing Then _runLine.Visibility = Visibility.Collapsed
    End Sub

    ' Reports a refused job cleanly: drops any stale "Done" bar beneath the failure, and on `switch-off`
    ' offers a direct one-click button in the refusal strip to open FileDO Settings (FILEDO-0773).
    Friend Sub ShowJobRefusal(answer As JobAnswer)
        ClearStaleRunLine()
        If answer IsNot Nothing AndAlso answer.NoHost Then
            ShowNote(ActiveHost, TT("job.noHost"))
            Return
        End If
        Dim text = TF("job.refused", If(answer?.Message, ""))
        If answer IsNot Nothing AndAlso String.Equals(answer.Reason, "switch-off", StringComparison.OrdinalIgnoreCase) Then
            Dim btn = String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.sayNo.openSettings", LanguageCode), "FileDO")
            ShowNote(ActiveHost, text, btn, AddressOf OpenFileDoSettings)
            Return
        End If
        ShowNote(ActiveHost, text)
    End Sub

    ' Plans off the window's thread, hands the job over, then follows it on the run line.
    Private Async Sub StartJob(build As Func(Of RunPlan), choice As JobChoice, Optional after As Action(Of RunRecord) = Nothing,
                               Optional handed As List(Of String) = Nothing, Optional workingDir As String = "",
                               Optional onNotStarted As Action = Nothing, Optional onStarted As Action = Nothing)
        Dim plan As RunPlan
        Dim answer As JobAnswer = Nothing
        Dim record As RunRecord
        Try
            plan = If(ProgramsInline, build(), Await Task.Run(build))
            If handed Is Nothing AndAlso NeedsClashCheck(plan, choice) Then
                If ProgramsInline Then RunPlanner.FindClashes(plan) Else Await Task.Run(Sub() RunPlanner.FindClashes(plan))
            End If
            If handed Is Nothing AndAlso Not SettleFirst(plan, choice) Then
                onNotStarted?.Invoke()
                Return
            End If
            If handed Is Nothing AndAlso AsksBeforeOverwrite(plan, choice) AndAlso Not ConfirmOverwrite(plan) Then
                onNotStarted?.Invoke()
                Return
            End If
            If ProgramsInline Then
                record = SubmitJob(plan, choice, answer, handed, workingDir)
            Else
                record = Await Task.Run(Function() SubmitJob(plan, choice, answer, handed, workingDir))
            End If
        Catch ex As Exception
            onNotStarted?.Invoke()
            ClearStaleRunLine()
            ShowNote(ActiveHost, TF("run.failed", "", ex.Message))
            LogNotStarted("failed", "other", ex.Message)
            Return
        End Try
        If record Is Nothing Then
            If answer IsNot Nothing AndAlso answer.NoHost Then
                ' No tray program at all: Start still works, the M1 way; nothing can be put aside.
                If choice.Place = JobPlace.Start AndAlso (plan.SavedChain IsNot Nothing OrElse
                   (handed Is Nothing AndAlso plan.Steps.Count + If(plan.Kind = RunKind.Undo, 1, 0) > 0)) Then
                    ' Without a job host there is no clash list: Commander counts the kept files itself.
                    If handed Is Nothing AndAlso (plan.Kind = RunKind.Copy OrElse plan.Kind = RunKind.Move) Then
                        If ProgramsInline Then RunPlanner.FindClashes(plan) Else Await Task.Run(Sub() RunPlanner.FindClashes(plan))
                    End If
                    If StartRun(plan, after) Then
                        onStarted?.Invoke()
                    Else
                        onNotStarted?.Invoke()
                    End If
                Else
                    onNotStarted?.Invoke()
                    ShowJobRefusal(answer)
                    LogNotStarted("refused", UsageStatistics.OperationKind(plan.Kind.ToString()))
                End If
                Return
            End If
            onNotStarted?.Invoke()
            ShowJobRefusal(answer)
            LogNotStarted("refused", UsageStatistics.OperationKind(plan.Kind.ToString()))
            Return
        End If
        LogRunStart(record, plan.Sources)
        _jobs.Add(New TrackedJob() With {
            .Record = record, .Describe = Describe(plan), .After = after, .Sources = plan.Sources.ToList(),
            .Released = If(plan.Kind = RunKind.Copy OrElse plan.Kind = RunKind.Move, ReleaseSourceMarks(plan.Sources), Nothing),
            .SeveralSteps = handed IsNot Nothing OrElse plan.Settled IsNot Nothing,
            .Held = plan.Settled?.Where(Function(s) s.Decision = ClashDecision.Skip OrElse s.Decision = ClashDecision.Newer).Select(Function(s) s.Item).ToList(),
            .EngineCounts = handed Is Nothing AndAlso plan.Settled Is Nothing AndAlso Not plan.ClashesSearched AndAlso
                            (plan.Kind = RunKind.Copy OrElse plan.Kind = RunKind.Move)
        })
        FollowJobs()
        ShowJobLine()
        SyncCyrFlipKeepAwake(True)
        OpenProgressLater(record, choice.Place, plan.Kind)
        onStarted?.Invoke()
    End Sub

    ' What the run line says of a job: its words, where it went, low priority.
    Friend Function JobLine(record As RunRecord, what As String) As String
        Dim text = what
        If record.Place = "line" Then
            text = TF("job.inBackground", text)
        ElseIf record.Place = "queue" Then
            text = TF("job.inQueue", text, record.QueueName)
        End If
        If record.LowPriority Then text = TF("job.lowPriority", text)
        Return text
    End Function

    ' FILEDO-0418: a job's progress shows on its line of the jobs strip; the run line keeps M1's own runs and a
    ' job's end notice (PollJobs), which opens the job's details when clicked.
    Private Sub ShowJobLine()
        If _run IsNot Nothing OrElse _jobs.Count = 0 Then Return
        If _runStop.Visibility = Visibility.Visible Then _runLine.Visibility = Visibility.Collapsed
        RefreshStrip()
    End Sub

    ' FILEDO-1986: a new job is looked at every 100 ms for its first seconds, so a small one shows its end at once.
    Private Const FastPollMs As Integer = 100
    Private Const SlowPollMs As Integer = 1000
    Private Const FastPollForMs As Integer = 3000
    Private _fastPollUntil As Long
    Private _jobLineAt As Long

    Private Sub FollowJobs()
        If _jobTimer Is Nothing Then
            _jobTimer = New DispatcherTimer(DispatcherPriority.Background, Dispatcher)
            AddHandler _jobTimer.Tick, Sub() PollJobs(ticked:=True)
        End If
        _fastPollUntil = Environment.TickCount64 + FastPollForMs
        _jobTimer.Interval = TimeSpan.FromMilliseconds(FastPollMs)
        _jobTimer.Start()
    End Sub

    ' On each tick: a job whose events file holds its result is settled, shown and taken off the list. A tick that
    ' settles nothing redraws the jobs strip at most once a second.
    Friend Sub PollJobs(Optional ticked As Boolean = False)
        Dim settled = False
        For Each job In _jobs.ToList()
            Dim r = job.Record
            If job.Result Is Nothing Then job.Result = RunStore.ReadResult(r.EventsPath, job.EventsOffset, job.Kept)
            If job.Result Is Nothing Then Continue For
            SettleJob(r, job.Result.Item1, job.Result.Item2)
            ' FILEDO-0590 and 0597: a failed delete or undo takes its exit code from the run card, which is marked just after
            ' the result event; 12 is the refusal that gets the administrator offer. FILEDO-0382: the card of a copy or
            ' move names its clash list and failed list, so that one is waited for too.
            Dim card = Path.Combine(Feed.CardsDir, r.HostRunId & ".json")
            Dim rights = r.Kind = RunKind.Delete OrElse r.Kind = RunKind.DeleteNow OrElse r.Kind = RunKind.Undo
            If r.State = "failed" AndAlso (rights OrElse r.Kind = RunKind.Copy OrElse r.Kind = RunKind.Move) Then
                Dim pending = False
                Dim code = AdminDelete.CardExit(card, pending)
                If job.CardWaitUntil Is Nothing Then job.CardWaitUntil = Environment.TickCount64 + 5000
                If pending AndAlso Environment.TickCount64 < job.CardWaitUntil.Value Then
                    r.State = "running"
                    Continue For
                End If
                If rights AndAlso code = AdminDelete.PermissionExit Then r.ExitCode = code
            End If
            Dim lists As New StripJob() With {.EventsPath = r.EventsPath}
            JobFeed.ReadEvents(lists)
            JobFeed.ReadCardLists(card, lists)
            r.ClashList = lists.ClashList
            If lists.ClashCount > 0 Then
                r.ClashCount = lists.ClashCount
            ElseIf job.EngineCounts AndAlso job.Kept > 0 Then
                r.ClashCount = CInt(Math.Min(job.Kept, Integer.MaxValue))
            End If
            r.FailedList = lists.FailedList
            ' FILEDO-0581: a failed job names its reason (the last finding), not only the verdict word.
            If r.State = "failed" AndAlso String.IsNullOrEmpty(r.Message) AndAlso lists.Problems.Count > 0 Then
                r.Message = lists.Problems(lists.Problems.Count - 1)
            ElseIf job.ProgramOwner IsNot Nothing AndAlso r.State = "done" Then
                If String.Equals(lists.Reason, "stored", StringComparison.OrdinalIgnoreCase) Then
                    r.Message = TT("prog.share.stored")
                ElseIf String.Equals(lists.Reason, "delivered", StringComparison.OrdinalIgnoreCase) Then
                    r.Message = TT("prog.share.delivered")
                End If
            End If
            If Not String.IsNullOrEmpty(r.HostRunId) Then
                Dim stripLabel = If(r.Kind = RunKind.Undo AndAlso r.State = "done",
                                    If(String.IsNullOrEmpty(r.UndoTarget), TT("run.undo.doneGeneric"), TF("run.undo.done", r.UndoTarget)),
                                    job.Describe)
                If Not String.IsNullOrEmpty(stripLabel) Then
                    If _recentJobDescribes.Count >= 200 Then _recentJobDescribes.Clear()
                    _recentJobDescribes(r.HostRunId) = stripLabel
                End If
            End If
            _jobs.Remove(job)
            settled = True
            RunEnded(r)
            Try
                _runStore.Save(r)
            Catch
            End Try
            If _run Is Nothing Then
                _lastRecord = r
                _runText.Text = ResultText(r, job.Describe)
                _runStop.Visibility = Visibility.Collapsed
                _runList.Visibility = If(r.ClashList <> "" OrElse (r.ClashCount > 0 AndAlso Not job.EngineCounts), Visibility.Visible, Visibility.Collapsed)
                _runClose.Visibility = Visibility.Visible
                _runLine.Visibility = Visibility.Visible
            End If
            OfferAsAdmin(r, job.Sources)
            If _lastRecord Is r Then OfferHolders(r, job.Sources, lists.Problems)
            If job.EngineCounts AndAlso r.Kind = RunKind.Move AndAlso r.ClashList = "" AndAlso r.ClashCount > 0 Then ListKeptAfterMove(r, job.Sources)
            SettleSourceMarks(r, job.Released, r.EventsPath, job.Held, job.SeveralSteps)
            If job.DeclaredAction Is Nothing Then
                LeftHost.RereadKeepingMarks()
                RightHost.RereadKeepingMarks()
            End If
            If job.ProgramOwner IsNot Nothing AndAlso r.State = "failed" AndAlso IsExternalSwitchOff(r.HostRunId, r.EventsPath) Then
                If job.DeclaredAction Is Nothing OrElse Not String.Equals(job.DeclaredAction.Forward, "never", StringComparison.OrdinalIgnoreCase) Then
                    ShowProgramSwitchRefusal(job.ProgramOwner, job.DeclaredAction)
                End If
            End If
            Try
                job.After?.Invoke(r)
            Catch
            End Try
        Next
        If _jobs.Count = 0 Then
            _jobTimer?.Stop()
            SyncCyrFlipKeepAwake(False)
        Else
            Dim now = Environment.TickCount64
            Dim wanted = TimeSpan.FromMilliseconds(If(now < _fastPollUntil, FastPollMs, SlowPollMs))
            If _jobTimer IsNot Nothing AndAlso _jobTimer.Interval <> wanted Then _jobTimer.Interval = wanted
            If ticked AndAlso Not settled AndAlso now - _jobLineAt < SlowPollMs Then Return
            _jobLineAt = now
            ShowJobLine()
            SyncCyrFlipKeepAwake(True)
        End If
    End Sub

    ' A move leaves its kept files where they were, so their list is read from what is left of the sources.
    Private Async Sub ListKeptAfterMove(record As RunRecord, sources As List(Of String))
        If sources Is Nothing Then Return
        Dim plan As New RunPlan() With {.Kind = RunKind.Move, .Destination = record.Destination}
        Try
            Await Task.Run(Sub()
                               plan.Sources.AddRange(sources.Where(Function(s) File.Exists(s) OrElse Directory.Exists(s)))
                               RunPlanner.FindClashes(plan)
                           End Sub)
            If plan.Clashes.Count = 0 Then Return
            record.Clashes = plan.Clashes.Take(200).ToList()
            _runStore.Save(record)
        Catch
            Return
        End Try
        If _lastRecord Is record Then _runList.Visibility = Visibility.Visible
    End Sub

    ' The end of a job from its "result" event (CLI-EVENT-STREAM): the verdict word and FileDO's run number.
    Friend Shared Sub SettleJob(r As RunRecord, verdict As String, fileDoRun As Long)
        r.Verdict = verdict
        If r.Kind <> RunKind.Undo Then r.FileDoRun = fileDoRun
        r.State = If(String.Equals(verdict, "Stopped", StringComparison.OrdinalIgnoreCase), "stopped",
                     If(String.Equals(verdict, "Failed", StringComparison.OrdinalIgnoreCase) OrElse
                        String.Equals(verdict, "Not proven", StringComparison.OrdinalIgnoreCase), "failed", "done"))
        r.ExitCode = If(r.State = "done", 0, If(r.State = "stopped", 16, 1))
        r.Finished = DateTime.UtcNow
    End Sub

    ' Stop on the run line: the newest job, through the host (it stops at its next safe point).
    Private Sub StopNewestJob()
        If _jobs.Count = 0 Then Return
        Dim id = _jobs(_jobs.Count - 1).Record.HostRunId
        Dim sink = JobSink
        Task.Run(Sub() sink.StopJob(id))
    End Sub

    ' ---- the routes -------------------------------------------------------------------------------

    Private Sub AttachJobActions()
        Attach("files.copyBackground", Sub(c) CopyOrMoveTo(c, False, JobPlace.Background))
        Attach("files.copyQueue", Sub(c) CopyOrMoveTo(c, False, JobPlace.Queue))
        Attach("files.moveBackground", Sub(c) CopyOrMoveTo(c, True, JobPlace.Background))
        Attach("files.moveQueue", Sub(c) CopyOrMoveTo(c, True, JobPlace.Queue))
        AddHandler Closing, AddressOf OnClosingWithJobs
    End Sub

    Private Function UsedQueues() As List(Of String)
        Dim used As New List(Of String)()
        Dim saved = _store.SharedPart.GetString(JobPlanner.QueuesSetting)
        If Not String.IsNullOrEmpty(saved) Then used.AddRange(saved.Split({"|"c}, StringSplitOptions.RemoveEmptyEntries))
        Return used
    End Function

    Private Sub RememberChoice(choice As JobChoice, isCopy As Boolean)
        If choice.Place = JobPlace.Queue Then
            _store.SharedPart.SetString(JobPlanner.QueuesSetting, String.Join("|", JobPlanner.Remember(UsedQueues(), choice.QueueName)))
        End If
        If isCopy Then _store.SharedPart.SetString(JobPlanner.WaySetting, JobPlanner.WayWord(choice.Way))
        SaveShared()
    End Sub

    Private Function SavedWay() As CopyWay
        Return JobPlanner.WayOf(_store.SharedPart.GetString(JobPlanner.WaySetting))
    End Function

    ' The queue for "into a queue" outside the F5 dialog; Nothing when cancelled.
    Private Function AskQueue() As JobChoice
        Dim name = QueuePrompt.Ask(Me, JobPlanner.QueueNames(UsedQueues()), LanguageCode, AddressOf Role)
        If name Is Nothing Then Return Nothing
        Return New JobChoice() With {.Place = JobPlace.Queue, .QueueName = name, .Way = SavedWay()}
    End Function

    ' The command list's "in the background" and "into a queue": to the other panel's folder, no dialog.
    Private Sub CopyOrMoveTo(c As ActionContext, move As Boolean, place As JobPlace)
        Dim sources = c.Paths
        Dim destination = OtherHost.View.Folder
        If sources.Count = 0 OrElse String.IsNullOrEmpty(c.Folder) OrElse String.IsNullOrEmpty(destination) Then Return
        If CopyWithArchive(c, move, place) Then Return
        If SamePath(destination, c.Folder) Then
            ShowNote(If(c.Host, ActiveHost), TT("run.sameFolder"))
            Return
        End If
        Dim choice = If(place = JobPlace.Queue, AskQueue(), New JobChoice() With {.Place = place, .Way = SavedWay()})
        If choice Is Nothing Then Return
        RememberChoice(choice, Not move)
        StartJob(Function() If(move, RunPlanner.Move(sources, destination), RunPlanner.Copy(sources, destination)), choice)
    End Sub

    ' The small menu of a drop, a typed FileDO command and a .lst file: Start, Background, Queue..
    Friend Function ChoiceMenu(header As String, chosen As Action(Of JobChoice)) As ContextMenu
        Dim menu As New ContextMenu()
        If Not String.IsNullOrEmpty(header) Then menu.Items.Add(New MenuItem() With {.Header = header, .IsEnabled = False})
        Dim add = Sub(text As String, pick As Func(Of JobChoice))
                      Dim item As New MenuItem() With {.Header = text}
                      AddHandler item.Click, Sub()
                                                 Dim choice = pick()
                                                 If choice IsNot Nothing Then chosen(choice)
                                             End Sub
                      menu.Items.Add(item)
                  End Sub
        add("_" & TT("dlg.start"), Function() New JobChoice() With {.Place = JobPlace.Start, .Way = SavedWay()})
        add("_" & TT("job.background"), Function() New JobChoice() With {.Place = JobPlace.Background, .Way = SavedWay()})
        add("_" & TT("job.queue"), Function() AskQueue())
        Return menu
    End Function

    Private Sub ShowChoiceMenu(target As UIElement, header As String, chosen As Action(Of JobChoice))
        Dim menu = ChoiceMenu(header, chosen)
        menu.PlacementTarget = target
        menu.Placement = If(target Is Nothing, PlacementMode.MousePoint, PlacementMode.Bottom)
        menu.IsOpen = True
        If menu.Items.Count > 1 Then
            Dispatcher.BeginInvoke(Sub() TryCast(menu.Items(1), MenuItem)?.Focus(), DispatcherPriority.Input)
        End If
    End Sub

    ' A typed "filedo .." line (Enter): Start keeps M1's console that stays open; Background and Queue hand
    ' the command to the host.
    Private Sub OfferTypedCommand(arguments As String, folder As String)
        ShowChoiceMenu(CommandLine, TT("job.runTitle"),
            Sub(choice)
                If choice.Place = JobPlace.Start Then
                    Try
                        CommandLineRun.Start(New LinePlan() With {.Kind = LineKind.FileDo, .Arguments = arguments}, "filedo " & arguments, folder, True)?.Dispose()
                    Catch
                        ShowNote(ActiveHost, String.Format(CommanderText.T("cmdline.failed", LanguageCode), "filedo"))
                    End Try
                    Return
                End If
                RememberChoice(choice, False)
                Dim handed = JobPlanner.SplitArgs(arguments)
                StartJob(Function() TypedPlan(arguments), choice, handed:=handed, workingDir:=folder)
            End Sub)
    End Sub

    Friend Shared Function TypedPlan(arguments As String) As RunPlan
        Return New RunPlan() With {.Kind = RunKind.Command, .Destination = "filedo " & arguments}
    End Function

    ' Enter on a FileDO batch file (.lst): "filedo from <file>" now, in the background or in a queue.
    Private Sub OfferBatch(listFile As String)
        ShowChoiceMenu(Nothing, TT("job.runTitle") & ": " & Path.GetFileName(listFile),
            Sub(choice)
                RememberChoice(choice, False)
                StartJob(Function() TypedPlan("from " & ArgQuoting.EscapeArg(listFile)), choice,
                         handed:=JobPlanner.BatchCommand(listFile), workingDir:=Path.GetDirectoryName(listFile))
            End Sub)
    End Sub

    ' The self-test puts a submitted job on Commander's list as StartJob does.
    Friend Sub TrackJob(record As RunRecord, describe As String)
        _jobs.Add(New TrackedJob() With {.Record = record, .Describe = describe})
    End Sub

    ' The self-test answers the closing question here instead of a window: "keep", "stop" or "cancel".
    Friend Property CloseAnswerForTest As Func(Of String)

    ' What closing does with Commander's jobs that run or wait (FILEDO-0422, Settings > When Commander closes):
    ' "close" when there are none, else by the setting - "stop" without asking, or the person's answer to the
    ' question ("keep", "stop", "cancel"). Pure, so the self-test reads it.
    Friend Shared Function CloseDecision(setting As String, jobCount As Integer, ask As Func(Of String)) As String
        If jobCount <= 0 Then Return "close"
        If JobSettings.OnCloseOf(setting) = "stop" Then Return "stop"
        Dim answer = If(ask Is Nothing, "cancel", ask())
        Return If(answer = "keep" OrElse answer = "stop", answer, "cancel")
    End Function

    ' Closing with Commander's jobs running or waiting: kept jobs go on in FileDO's tray program, which holds and shows
    ' them, and the next Commander window shows them again on its jobs strip (it reads the run cards); stopped ones end
    ' at a safe point and can be continued.
    Friend Sub OnClosingWithJobs(sender As Object, e As CancelEventArgs)
        If e.Cancel OrElse _jobs.Count = 0 Then Return
        Dim ask = If(CloseAnswerForTest,
                     Function() ClosePrompt.Ask(Me, Title, TF("job.closeAsk", _jobs.Count), LanguageCode, AddressOf Role))
        Dim decision = CloseDecision(SavedOnClose(), _jobs.Count, ask)
        If decision = "cancel" Then
            e.Cancel = True
            Return
        End If
        If decision = "stop" Then
            Dim sink = JobSink
            For Each job In _jobs.ToList()
                Try
                    sink.StopJob(job.Record.HostRunId)
                Catch
                End Try
            Next
        End If
        _jobs.Clear()
        _jobTimer?.Stop()
    End Sub
End Class
