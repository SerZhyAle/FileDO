Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.Specialized
Imports System.Globalization
Imports System.IO
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Automation
Imports System.Windows.Threading

' The file operations of the window (FILEDO-0404): F5 and F6 with their destination dialog, F7, F8 and
' Delete, permanent delete after one question, rename, copy under a new name, Ctrl+Z, the clipboard,
' drag and drop, attributes and dates - each one FileDO run (FileRuns.vb). The run line above the F-key
' bar shows what runs and the time since its start, with Stop; the panels stay usable meanwhile.
' F3, F4, names, console, PowerShell and Properties change no file and run here directly.
Partial Public NotInheritable Class CommanderWindow

    Private _runStore As RunStore
    Private _run As RunProcess
    Private _runLine As DockPanel
    Private _runText As TextBlock
    Private _runStop As Button
    Private _runList As Button
    Private _runClose As Button
    Private _runTimer As DispatcherTimer
    Private _runDescribe As String
    Private _runStarted As DateTime
    Private _lastRecord As RunRecord

    ' Commander's run store (the self-test points it at a scratch folder).
    Friend Property Runs As RunStore
        Get
            Return _runStore
        End Get
        Set(value As RunStore)
            _runStore = value
        End Set
    End Property

    ' The filedo.exe the runs use; Nothing = found beside Commander or where FileDO is installed.
    Friend Property FileDoCli As String = Environment.GetEnvironmentVariable("FILEDO_CLI")

    Friend ReadOnly Property RunLine As DockPanel
        Get
            Return _runLine
        End Get
    End Property

    Friend ReadOnly Property RunLineText As String
        Get
            Return _runText.Text
        End Get
    End Property

    Friend ReadOnly Property RunGoing As Boolean
        Get
            Return _run IsNot Nothing
        End Get
    End Property

    Private Function TT(key As String) As String
        Return CommanderText.T(key, LanguageCode)
    End Function

    Private Function TF(key As String, ParamArray args As Object()) As String
        Return String.Format(CultureInfo.CurrentCulture, CommanderText.T(key, LanguageCode), args)
    End Function

    ' ---- the run line -----------------------------------------------------------------------------

    Private Function BuildRunLine() As UIElement
        _runStore = RunStore.OpenDefault()
        _runText = New TextBlock() With {.VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(6, 2, 6, 2),
                                         .TextTrimming = TextTrimming.CharacterEllipsis, .Foreground = Role("TextPrimary")}
        AutomationProperties.SetLiveSetting(_runText, AutomationLiveSetting.Polite)
        _runStop = RunButton("run.stop")
        AddHandler _runStop.Click, Sub()
                                       If _run IsNot Nothing Then _run.Stop() Else StopNewestJob()
                                   End Sub
        _runList = RunButton("run.list")
        AddHandler _runList.Click, Sub()
                                       If _lastRecord Is Nothing Then Return
                                       ' FILEDO-0419 "at the end": a job's clash list opens the clash list window.
                                       If Not String.IsNullOrEmpty(_lastRecord.ClashList) Then
                                           RedoClashes(_lastRecord.ClashList, _lastRecord.Destination, _lastRecord.Kind = RunKind.Move,
                                                      _lastRecord.KeepTree, _lastRecord.BaseRoot)
                                       Else
                                           KeptListWindow.Show(Me, _lastRecord, LanguageCode, AddressOf Role)
                                       End If
                                   End Sub
        _runClose = RunButton("info.close")
        AddHandler _runClose.Click, Sub()
                                        Dim doneHostId = If(_lastRecord IsNot Nothing AndAlso _lastRecord.State = "done", _lastRecord.HostRunId, "")
                                        OfferAsAdmin(Nothing, Nothing)
                                        _runLine.Visibility = Visibility.Collapsed
                                        If Not String.IsNullOrEmpty(doneHostId) Then
                                            Feed.Remove(doneHostId)
                                            RefreshStrip()
                                        End If
                                    End Sub
        _runAdmin = RunButton("run.asAdmin")
        _runAdmin.Visibility = Visibility.Collapsed
        AddHandler _runAdmin.Click, Sub() RunAsAdmin()
        BuildHolderButtons()
        _runLine = New DockPanel() With {.Background = Role("SurfaceRaised"), .Visibility = Visibility.Collapsed, .LastChildFill = True}
        For Each b In {_runClose, _runList, _runAdmin, _runRetry, _runHolders, _runStop}
            DockPanel.SetDock(b, Dock.Right)
            _runLine.Children.Add(b)
        Next
        _runLine.Children.Add(_runText)
        DockPanel.SetDock(_runLine, Dock.Bottom)
        _runTimer = New DispatcherTimer(DispatcherPriority.Background, Dispatcher) With {.Interval = TimeSpan.FromSeconds(1)}
        AddHandler _runTimer.Tick, Sub() ShowRunning()
        Return _runLine
    End Function

    Private Function RunButton(key As String) As Button
        Return New Button() With {.Content = TT(key), .Padding = New Thickness(10, 0, 10, 0), .Margin = New Thickness(2),
                                  .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border"),
                                  .Focusable = False}
    End Function

    Private Sub ShowRunning()
        Dim span = DateTime.UtcNow - _runStarted
        Dim clock = If(span.TotalHours >= 1, span.ToString("h\:mm\:ss", CultureInfo.InvariantCulture), span.ToString("m\:ss", CultureInfo.InvariantCulture))
        Dim extra = ""
        If _run IsNot Nothing AndAlso Not String.IsNullOrEmpty(_run.Record.EventsPath) Then
            Dim snap As New StripJob() With {.EventsPath = _run.Record.EventsPath}
            JobFeed.ReadEvents(snap)
            Dim parts As New List(Of String)()
            If snap.Percent >= 0 Then parts.Add(snap.Percent.ToString(CultureInfo.InvariantCulture) & "%")
            If snap.SecondsLeft >= 0 Then parts.Add(TF("strip.left", ClockText(TimeSpan.FromSeconds(snap.SecondsLeft))))
            If parts.Count > 0 Then extra = "  -  " & String.Join("  -  ", parts)
        End If
        _runText.Text = _runDescribe & extra & "  -  " & clock
    End Sub

    Friend Function ItemsText(paths As IList(Of String)) As String
        If paths.Count = 1 Then
            Dim name = Path.GetFileName(paths(0).TrimEnd("\"c, "/"c))
            Return If(String.IsNullOrEmpty(name), paths(0), name)
        End If
        Return TF("run.items." & CommanderText.PluralForm(paths.Count, LanguageCode), paths.Count)
    End Function

    ' One line saying what a plan does.
    Friend Function Describe(plan As RunPlan) As String
        Dim items = ItemsText(plan.Sources)
        Dim dest = DevicePlace.DisplayPath(If(plan.Destination, ""), LanguageCode)
        Select Case plan.Kind
            Case RunKind.Copy
                Return TF("run.copy", items, dest)
            Case RunKind.Move
                Return TF("run.move", items, dest)
            Case RunKind.Delete
                Return TF("run.delete", items)
            Case RunKind.DeleteNow
                Return TF("run.deleteNow", items)
            Case RunKind.NewFolder
                Return TF("run.newFolder", dest)
            Case RunKind.Rename
                Return TF("run.rename", items, Path.GetFileName(plan.Destination))
            Case RunKind.CopyAs
                Return TF("run.copyAs", items, Path.GetFileName(plan.Destination))
            Case RunKind.Attributes
                Return TF("run.attributes", items)
            Case RunKind.Bak
                Return TF("run.bak", items)
            Case RunKind.Dates
                Return TF("run.dates", items)
            Case RunKind.Command
                Return DevicePlace.SanitizeText(plan.Destination, LanguageCode)
            Case RunKind.Extract
                Return TF("arc.run.extract", items, dest)
            Case RunKind.AddToArchive
                Return TF("arc.run.add", items, dest)
            Case RunKind.Pack, RunKind.PackMove
                Return TF(If(plan.Kind = RunKind.PackMove, "arc.run.packMove", "arc.run.pack"), items, Path.GetFileName(plan.Destination))
            Case RunKind.Unpack
                Return TF("arc.run.unpack", items, dest)
            Case RunKind.TestArchive
                Return TF("arc.run.test", items)
            Case Else
                If Not String.IsNullOrEmpty(plan.UndoTarget) Then Return TF("run.undo.doing", DevicePlace.SanitizeText(plan.UndoTarget, LanguageCode))
                Return TT("run.undo")
        End Select
    End Function

    ' The end of a run in one line.
    Friend Function ResultText(record As RunRecord, what As String) As String
        Dim shownWhat = DevicePlace.SanitizeText(what, LanguageCode)
        Dim shownMsg = DevicePlace.SanitizeText(record.Message, LanguageCode)
        Select Case record.State
            Case "done"
                If record.Restored.HasValue Then Return TF("run.asAdmin.restored", shownWhat, record.Restored.Value)
                If record.ClashCount > 0 Then
                    Return TF("run.kept", shownWhat, record.ClashCount.ToString(CultureInfo.CurrentCulture) & If(record.ClashesComplete, "", "+"))
                End If
                If record.Kind = RunKind.Undo AndAlso record.ExitCode.GetValueOrDefault() = 0 Then
                    Dim undid = If(String.IsNullOrEmpty(record.UndoTarget), TT("run.undo.doneGeneric"), TF("run.undo.done", DevicePlace.SanitizeText(record.UndoTarget, LanguageCode)))
                    Return If(String.IsNullOrEmpty(shownMsg), undid, undid & " - " & shownMsg)
                End If
                If record.ExitCode.GetValueOrDefault() <> 0 AndAlso Not String.IsNullOrEmpty(shownMsg) Then
                    Return TF("run.done", shownWhat) & " - " & shownMsg
                End If
                If Not String.IsNullOrEmpty(record.Message) AndAlso
                   (String.Equals(record.Message, TT("prog.share.stored"), StringComparison.Ordinal) OrElse
                    String.Equals(record.Message, TT("prog.share.delivered"), StringComparison.Ordinal)) Then
                    Return shownWhat & " - " & shownMsg
                End If
                Return TF("run.done", shownWhat)
            Case "stopped"
                Return TF("run.stopped", shownWhat)
            Case Else
                ' Only files that were already there are left: everything else went through (FILEDO-0382).
                If record.ClashList <> "" AndAlso String.IsNullOrEmpty(record.FailedList) AndAlso record.ClashCount > 0 Then
                    Return TF("run.kept", shownWhat, record.ClashCount.ToString(CultureInfo.CurrentCulture))
                End If
                Return TF("run.failed", shownWhat, If(shownMsg, If(record.Verdict, TF("details.exitCode", record.ExitCode.GetValueOrDefault()))))
        End Select
    End Function

    ' ---- starting and ending a run ----------------------------------------------------------------

    Private Function FileDoExe() As String
        Return If(String.IsNullOrEmpty(FileDoCli), CommandLineRun.FindFileDoCli(), FileDoCli)
    End Function

    ' Starts one FileDO run; False when one is going on already or FileDO cannot start.
    Friend Function StartRun(plan As RunPlan, Optional after As Action(Of RunRecord) = Nothing) As Boolean
        If _run IsNot Nothing Then
            ShowNote(ActiveHost, TT("run.busy"))
            LogNotStarted("refused", UsageStatistics.OperationKind(plan.Kind.ToString()))
            Return False
        End If
        Dim exe = FileDoExe()
        If String.IsNullOrEmpty(exe) OrElse Not File.Exists(exe) Then
            ShowNote(ActiveHost, TT("run.noFileDo"))
            LogNotStarted("failed", UsageStatistics.OperationKind(plan.Kind.ToString()))
            Return False
        End If
        Dim describe = Me.Describe(plan)
        Dim run As RunProcess
        Try
            run = RunProcess.Start(plan, _runStore, exe)
        Catch ex As Exception
            run = Nothing
            LogNotStarted("failed", UsageStatistics.OperationKind(plan.Kind.ToString()), ex.Message)
        End Try
        If run Is Nothing Then
            ' A refused Windows prompt leaves the offer where it was, so it can be pressed again.
            ShowNote(ActiveHost, If(plan.AsAdministrator, TF("run.asAdmin.refused", describe), TF("run.failed", describe, TT("run.noFileDo"))))
            Return False
        End If
        _run = run
        LogRunStart(run.Record, plan.Sources)
        _runDescribe = describe
        _runStarted = DateTime.UtcNow
        OfferAsAdmin(Nothing, Nothing)
        _runStop.Visibility = Visibility.Visible
        _runList.Visibility = Visibility.Collapsed
        _runClose.Visibility = Visibility.Collapsed
        _runLine.Visibility = Visibility.Visible
        ShowRunning()
        _runTimer.Start()
        FinishRun(run, after, If(plan.Kind = RunKind.Copy OrElse plan.Kind = RunKind.Move, ReleaseSourceMarks(plan.Sources), Nothing))
        Return True
    End Function

    Private Async Sub FinishRun(run As RunProcess, after As Action(Of RunRecord), released As List(Of String))
        Dim record As RunRecord
        Try
            record = Await run.WaitAsync()
        Catch ex As Exception
            record = run.Record
            record.State = "failed"
            record.Message = ex.Message
        End Try
        _runTimer.Stop()
        _run = Nothing
        _lastRecord = record
        RunEnded(record)
        _runText.Text = ResultText(record, _runDescribe)
        _runStop.Visibility = Visibility.Collapsed
        _runList.Visibility = If(record.ClashCount > 0, Visibility.Visible, Visibility.Collapsed)
        _runClose.Visibility = Visibility.Visible
        ' An elevated run that failed is not offered again: it had the rights.
        OfferAsAdmin(If(run.Plan.AsAdministrator, Nothing, record), run.Plan.Sources)
        Dim said As New StripJob() With {.EventsPath = run.Store.PathOf(record.Id, ".events.jsonl")}
        JobFeed.ReadEvents(said)
        OfferHolders(record, run.Plan.Sources, said.Problems)
        SettleSourceMarks(record, released, said.EventsPath,
                          run.Plan.Settled?.Where(Function(s) s.Decision = ClashDecision.Skip OrElse s.Decision = ClashDecision.Newer).Select(Function(s) s.Item),
                         several:=True)
        LeftHost.RereadKeepingMarks()
        RightHost.RereadKeepingMarks()
        Try
            after?.Invoke(record)
        Catch
            ' What follows a run (the cursor on a new name) never takes the window down.
        End Try
    End Sub

    ' Plans off the window's thread (the clash walk reads the disk), then starts the run.
    Private Async Sub RunPlanned(build As Func(Of RunPlan), Optional after As Action(Of RunRecord) = Nothing)
        If _run IsNot Nothing Then
            ShowNote(ActiveHost, TT("run.busy"))
            Return
        End If
        Dim plan As RunPlan
        Try
            plan = Await Task.Run(build)
        Catch ex As Exception
            ShowNote(ActiveHost, TF("run.failed", "", ex.Message))
            Return
        End Try
        StartRun(plan, after)
    End Sub

    ' Runs left "running" by a Commander that closed are settled; cut-off ones are named once.
    Private Sub SettleRuns()
        Dim store = _runStore
        Task.Run(Function()
                     Dim cut = store.Settle()
                     Dim now = store.Clock.Invoke()
                     store.Prune()
                     Return cut.Where(Function(r) (now - r.Started) <= RunStore.StaleHostedAge).ToList()
                 End Function).ContinueWith(
            Sub(t)
                If t.Status <> TaskStatus.RanToCompletion OrElse t.Result.Count = 0 Then Return
                Dim names = String.Join(", ", t.Result.Select(Function(r) If(r.FirstItem, r.Id)))
                Dispatcher.BeginInvoke(Sub()
                                           If _run IsNot Nothing Then Return
                                           OfferAsAdmin(Nothing, Nothing)
                                           _runText.Text = TF("run.cutoff", names)
                                           _runStop.Visibility = Visibility.Collapsed
                                           _runList.Visibility = Visibility.Collapsed
                                           _runClose.Visibility = Visibility.Visible
                                           _runLine.Visibility = Visibility.Visible
                                       End Sub)
            End Sub)
    End Sub

    ' ---- the actions ------------------------------------------------------------------------------

    Private Sub AttachRunActions()
        Attach("files.copy", Sub(c) CopyOrMove(c, False))
        Attach("files.move", Sub(c) CopyOrMove(c, True))
        Attach("files.delete", Sub(c) DeleteItems(c, c.Paths, False))
        Attach("files.deleteNow", Sub(c) DeleteItems(c, c.Paths, True))
        Attach("files.deleteCursor", Sub(c)
                                         If c.CursorItem Is Nothing OrElse c.CursorItem.IsParent Then Return
                                         Dim target = If(Not String.IsNullOrEmpty(c.CursorItem.FullPath), c.CursorItem.FullPath, Path.Combine(c.Folder, c.CursorItem.Name))
                                         DeleteItems(c, New List(Of String) From {target}, False)
                                     End Sub)
        Attach("folder.new", Sub(c) NewFolderIn(If(c.Host, ActiveHost), c.Folder))
        Attach("folder.newInTarget", Sub(c) NewFolderIn(OtherHost, OtherHost.View.Folder))
        Attach("file.rename", Sub(c) RenameOrCopyAs(c, False))
        Attach("files.copyHere", Sub(c) RenameOrCopyAs(c, True))
        Attach("run.undo", Sub(c) UndoLastRun())
        Attach("run.undoList", Sub(c) UndoListWindow.Show(Me))
        Attach("file.view", Sub(c) ViewFiles(c))
        Attach("file.viewByName", Sub(c) ViewFilesByName(c))
        Attach("file.viewAlt", Sub(c) ViewFilesAlt(c))
        Attach("file.newText", Sub(c) NewTextFile(c))
        Attach("file.edit", Sub(c) EditFiles(c))
        Attach("file.editAlt", Sub(c) EditFilesAlt(c))
        Attach("files.copyNames", Sub(c) CopyNames(c, True))
        Attach("files.copyNamesOnly", Sub(c) CopyNames(c, False))
        Attach("app.console", Sub(c) StartConsole(c.Folder, False))
        Attach("app.powershell", Sub(c) StartConsole(c.Folder, True))
        Attach("file.properties", Sub(c) ShellMenu.InvokeVerb(Me, c.Folder, c.Items.Select(Function(i) i.Name).ToList(), "properties"))
        Attach("files.attributes", Sub(c) ChangeAttributes(c))
        Attach("files.dates", Sub(c) ChangeDates(c))
        Attach("clip.copy", Sub(c) PutOnClipboard(c, False))
        Attach("clip.cut", Sub(c) PutOnClipboard(c, True))
        Attach("clip.paste", Sub(c) PasteFiles(c))
        AttachJobActions()
        For Each host In {LeftHost, RightHost}
            WireDrops(host)
        Next
    End Sub

    ' Test seam: intercepts CopyMovePrompt.Ask for deterministic self-tests without showing a modal window.
    Friend Property CopyPromptForTest As Func(Of String, String, String, Boolean, CopyWay, Tuple(Of String, JobChoice))
    Friend Property NewFolderPromptForTest As Func(Of String, String)
    Friend Property DeleteConfirmForTest As Func(Of String, Boolean)

    ' F5 / F6: the destination dialog holds the other panel's folder; Enter starts at once (Start), the
    ' dialog also offers Background and Queue, F2 in it picks the queue, and a copy has the way-of-copying
    ' line (FILEDO-0417). The job goes to FileDO's tray host as one list file.
    Private Sub CopyOrMove(c As ActionContext, move As Boolean, Optional copyVerb As String = "", Optional dialogTitle As String = "")
        Dim sources = c.Paths
        If sources.Count = 0 OrElse String.IsNullOrEmpty(c.Folder) Then Return
        If CopyWithArchive(c, move, Nothing) Then Return
        Dim choice As JobChoice = Nothing
        ' FILEDO-0751: the tree mode is per-run opt-in. The base starts at the
        ' common parent of the selection (the single-root view's own folder);
        ' a mixed-origin selection with no common parent leaves it empty, and
        ' starting then is refused below instead of guessing.
        Dim basePrefill = RunPlanner.CommonRoot(sources)
        Dim verb = If(copyVerb, "").Trim().ToLowerInvariant()
        Dim initialWay = SavedWay()
        Dim explicitVerb = ""
        Dim showWay = Not move
        If Not move AndAlso verb.Length > 0 Then
            If verb = "safecopy" Then
                initialWay = CopyWay.Safe
            ElseIf verb = "smartcopy" Then
                initialWay = CopyWay.Smart
                explicitVerb = "smartcopy"
                showWay = False
            ElseIf verb <> "copy" Then
                explicitVerb = verb
                showWay = False
            End If
        End If
        Dim title = If(Not String.IsNullOrEmpty(dialogTitle), dialogTitle, TT(If(move, "fkey.f6", "fkey.f5")))
        Dim promptLabel = TF(If(move, "dlg.moveTo", "dlg.copyTo"), ItemsText(sources))
        Dim otherRaw = If(OtherHost.View.Folder, "")
        Dim initialDest = DevicePlace.DisplayPath(otherRaw, LanguageCode)
        Dim sourceHost = If(c.Host, ActiveHost)
        Dim answer As String
        If CopyPromptForTest IsNot Nothing Then
            Dim mocked = CopyPromptForTest.Invoke(title, promptLabel, initialDest, showWay, initialWay)
            answer = mocked?.Item1
            choice = mocked?.Item2
        Else
            answer = CopyMovePrompt.Ask(Me, title, promptLabel, otherRaw, Not move, initialWay, JobPlanner.QueueNames(UsedQueues()),
                                        LanguageCode, AddressOf Role, choice, SavedEnter(),
                                        showTree:=Not move, treeBase:=basePrefill, showWay:=showWay)
        End If
        Dim destination = DevicePlace.ResolveDestination(c.Folder, answer, otherRaw, LanguageCode)
        If destination Is Nothing OrElse choice Is Nothing Then
            If choice IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(answer) Then
                ShowNote(sourceHost, ExchangeTexts.T("exch.folder.copyFirst", LanguageCode))
            End If
            FocusPanel(sourceHost)
            Return
        End If
        If DevicePlace.IsDevicePath(destination) OrElse DevicePlace.IsListPath(destination) Then
            StartDeviceTransfer(c, destination, move)
            FocusPanel(sourceHost)
            Return
        End If
        If explicitVerb.Length > 0 Then choice.CopyVerb = explicitVerb
        If choice.KeepTree AndAlso String.IsNullOrEmpty(choice.BaseRoot) AndAlso
           String.IsNullOrEmpty(RunPlanner.CommonRoot(sources)) Then
            ShowNote(sourceHost, TT("run.noCommonBase"))
            FocusPanel(sourceHost)
            Return
        End If
        If SamePath(destination, c.Folder) OrElse sources.Any(Function(s) IsSameOrInside(s, destination)) Then
            ShowNote(sourceHost, TT("run.sameFolder"))
            FocusPanel(sourceHost)
            Return
        End If
        RememberChoice(choice, Not move AndAlso explicitVerb.Length = 0)
        StartJob(Function() If(move, RunPlanner.Move(sources, destination), RunPlanner.Copy(sources, destination, choice.KeepTree, choice.BaseRoot)), choice)
        FocusPanel(sourceHost)
    End Sub

    ' A typed destination: relative to the panel's folder, quotes and spaces trimmed; Nothing when empty.
    Friend Shared Function ResolveFolder(folder As String, typed As String) As String
        If typed Is Nothing Then Return Nothing
        Dim t = typed.Trim().Trim(""""c).Trim()
        If t.Length = 0 Then Return Nothing
        Try
            If WorkingListStore.IsWorkingListPath(folder) Then
                Return If(Path.IsPathRooted(t), Path.GetFullPath(t), Nothing)
            End If
            Return Path.GetFullPath(Path.Combine(If(folder, ""), t))
        Catch
            Return Nothing
        End Try
    End Function

    ' F8 and Delete: the Recycle Bin, asking only for a folder with contents; Shift+Delete: permanently,
    ' after one question. In both questions Enter confirms (FILEDO-1619). Each one can be turned off (Questions).
    ' UNC/network paths cannot go to the Recycle Bin, so they always delete permanently with confirmation.
    Private Async Sub DeleteItems(c As ActionContext, paths As List(Of String), permanently As Boolean)
        If paths.Count = 0 Then Return
        Dim sourceHost = If(c.Host, ActiveHost)
        ' With the Recycle Bin turned off, or on UNC paths, F8 and Delete delete for good, with that question.
        permanently = permanently OrElse Not _store.SharedPart.GetFlag(RecycleSetting, True) OrElse HasUncPath(paths)
        Dim what = ItemsText(paths)
        If permanently Then
            If Questions.Asks(_store.SharedPart, Questions.DeleteForGood) Then
                Dim confirmed = If(DeleteConfirmForTest IsNot Nothing,
                                   DeleteConfirmForTest.Invoke(TF("ask.deleteNow", what)),
                                   ConfirmPrompt.Ask(Me, ActionTexts.ActionName("files.deleteNow", LanguageCode), TF("ask.deleteNow", what),
                                                     ActionTexts.ActionName("files.deleteNow", LanguageCode), LanguageCode, AddressOf Role,
                                                     helpSurface:=CommanderHelpContent.Delete, confirmIsDefault:=True))
                If Not confirmed Then
                    FocusPanel(sourceHost)
                    Return
                End If
            End If
        ElseIf Questions.Asks(_store.SharedPart, Questions.DeleteFolder) Then
            Dim full = Await AnyFolderHasContentAsync(paths)
            If full Then
                Dim confirmed = If(DeleteConfirmForTest IsNot Nothing,
                                   DeleteConfirmForTest.Invoke(TF("ask.deleteFolder", what)),
                                   ConfirmPrompt.Ask(Me, TT("fkey.f8"), TF("ask.deleteFolder", what), TT("ask.deleteFolder.yes"), LanguageCode, AddressOf Role,
                                                     helpSurface:=CommanderHelpContent.Delete, confirmIsDefault:=True))
                If Not confirmed Then
                    FocusPanel(sourceHost)
                    Return
                End If
            End If
        End If
        StartJob(Function() RunPlanner.Delete(paths, permanently), New JobChoice())
        FocusPanel(sourceHost)
    End Sub

    Friend Shared Function HasUncPath(paths As IEnumerable(Of String)) As Boolean
        If paths Is Nothing Then Return False
        For Each p In paths
            If Not String.IsNullOrEmpty(p) AndAlso
               (p.StartsWith("\\", StringComparison.Ordinal) OrElse p.StartsWith("//", StringComparison.Ordinal)) Then
                Return True
            End If
        Next
        Return False
    End Function

    Friend Shared Async Function AnyFolderHasContentAsync(paths As IEnumerable(Of String), Optional timeoutMs As Integer = 2000) As Task(Of Boolean)
        If paths Is Nothing Then Return False
        Dim list = paths.ToList()
        If list.Count = 0 Then Return False
        Using cts As New CancellationTokenSource(timeoutMs)
            Dim probeTask = Task.Run(Function()
                                         For Each p In list
                                             If cts.IsCancellationRequested Then Return True
                                             If FolderHasContent(p) Then Return True
                                         Next
                                         Return False
                                     End Function, cts.Token)
            Dim done = Await Task.WhenAny(probeTask, Task.Delay(timeoutMs))
            If done Is probeTask Then
                Return Await probeTask
            End If
            cts.Cancel()
            Return True
        End Using
    End Function

    Private Shared Function FolderHasContent(p As String) As Boolean
        Try
            Return Directory.Exists(p) AndAlso Directory.EnumerateFileSystemEntries(p).Any()
        Catch
            Return True
        End Try
    End Function

    ' F7 (here) and Shift+F7 (in the other panel); the cursor lands on the new folder.
    Private Sub NewFolderIn(host As PanelHost, folder As String, Optional initial As String = "")
        If String.IsNullOrEmpty(folder) Then Return
        Dim answer = If(NewFolderPromptForTest IsNot Nothing,
                        NewFolderPromptForTest.Invoke(initial),
                        TextPrompt.Ask(Me, TT("fkey.f7"), TT("dlg.name"), initial, TT("dlg.create"), LanguageCode, AddressOf Role,
                                       helpSurface:=CommanderHelpContent.NewFolder,
                                       offered:=TcTakeover.ReadList(_store.SharedPart, TcTakeover.NewFolderSetting)))
        If answer Is Nothing Then
            FocusPanel(ActiveHost)
            Return
        End If
        Dim name = answer.Trim()
        If name.Length = 0 Then
            FocusPanel(ActiveHost)
            Return
        End If
        If Not ValidName(name, True) Then
            ShowNote(host, TT("run.badName"))
            FocusPanel(ActiveHost)
            Return
        End If
        Dim target = Path.Combine(folder, name)
        If Directory.Exists(target) OrElse File.Exists(target) Then
            ShowNote(host, TF("run.exists", name))
            FocusPanel(ActiveHost)
            Return
        End If
        Dim first = name.Split({"\"c, "/"c})(0)
        RunPlanned(Function() RunPlanner.NewFolder(target),
                   Sub(r)
                       If r.State = "done" Then host.NavigateTo(folder, first)
                       FocusPanel(ActiveHost)
                   End Sub)
        FocusPanel(ActiveHost)
    End Sub

    ' F2 / Shift+F6 rename the item under the cursor; Shift+F5 copies it beside itself under a new name.
    Private Sub RenameOrCopyAs(c As ActionContext, copy As Boolean)
        Dim item = If(c.CursorItem IsNot Nothing AndAlso Not c.CursorItem.IsParent, c.CursorItem, c.Items.FirstOrDefault())
        If item Is Nothing OrElse String.IsNullOrEmpty(c.Folder) Then Return
        Dim name = item.Name
        Dim stem = If(item.IsFolder, name.Length, Path.GetFileNameWithoutExtension(name).Length)
        Dim title = ActionTexts.ActionName(If(copy, "files.copyHere", "file.rename"), LanguageCode)
        Dim answer = TextPrompt.Ask(Me, title, TF("dlg.newName", name), name, TT("hed.ok"), LanguageCode, AddressOf Role, stem)
        If answer Is Nothing Then Return
        Dim newName = answer.Trim()
        If newName.Length = 0 OrElse String.Equals(newName, name, StringComparison.Ordinal) Then Return
        Dim host = If(c.Host, ActiveHost)
        If Not ValidName(newName, False) Then
            ShowNote(host, TT("run.badName"))
            Return
        End If
        Dim folder = c.Folder
        Dim source = Path.Combine(folder, name)
        Dim target = Path.Combine(folder, newName)
        Dim caseOnly = Not copy AndAlso String.Equals(newName, name, StringComparison.OrdinalIgnoreCase)
        If Not caseOnly AndAlso (File.Exists(target) OrElse Directory.Exists(target)) Then
            ShowNote(host, TF("run.exists", newName))
            Return
        End If
        RunPlanned(Function() If(copy, RunPlanner.CopyAs(source, target), RunPlanner.Rename(source, target)),
                   Sub(r)
                       If r.State = "done" Then host.NavigateTo(folder, newName)
                   End Sub)
    End Sub

    ' One line naming what a saved run record did, for the undo confirmation dialog.
    Friend Function DescribeRecord(record As RunRecord) As String
        Dim itemCount = Math.Max(record.Items, 1)
        Dim items = If(record.Items <= 1 AndAlso Not String.IsNullOrEmpty(record.FirstItem),
                       record.FirstItem,
                       TF("run.items." & CommanderText.PluralForm(itemCount, LanguageCode), itemCount))
        Dim dest = DevicePlace.DisplayPath(If(record.Destination, ""), LanguageCode)
        Select Case record.Kind
            Case RunKind.Copy
                Return TF("run.copy", items, dest)
            Case RunKind.Move
                Return TF("run.move", items, dest)
            Case RunKind.Delete
                Return TF("run.delete", items)
            Case RunKind.DeleteNow
                Return TF("run.deleteNow", items)
            Case RunKind.NewFolder
                Return TF("run.newFolder", dest)
            Case RunKind.Rename
                Return TF("run.rename", items, Path.GetFileName(record.Destination))
            Case RunKind.CopyAs
                Return TF("run.copyAs", items, Path.GetFileName(record.Destination))
            Case RunKind.Attributes
                Return TF("run.attributes", items)
            Case RunKind.Bak
                Return TF("run.bak", items)
            Case RunKind.Dates
                Return TF("run.dates", items)
            Case RunKind.Command
                Return If(dest.Length > 0, dest, items)
            Case RunKind.Extract
                Return TF("arc.run.extract", items, dest)
            Case RunKind.AddToArchive
                Return TF("arc.run.add", items, dest)
            Case RunKind.Pack, RunKind.PackMove
                Return TF(If(record.Kind = RunKind.PackMove, "arc.run.packMove", "arc.run.pack"), items, Path.GetFileName(record.Destination))
            Case RunKind.Unpack
                Return TF("arc.run.unpack", items, dest)
            Case RunKind.TestArchive
                Return TF("arc.run.test", items)
            Case Else
                Return If(dest.Length > 0, dest, items)
        End Select
    End Function

    ' Plain-language phrase for what a saved run did, used in undo status and job strip lines
    ' (e.g. "Recycle Bin delete of 04_old-draft-to-recycle.txt" or "moving 2 items").
    Friend Function UndoTargetText(record As RunRecord) As String
        If record Is Nothing Then Return ""
        Dim itemCount = Math.Max(record.Items, 1)
        Dim items As String
        If record.Items <= 1 AndAlso Not String.IsNullOrEmpty(record.FirstItem) Then
            Dim leaf = Path.GetFileName(record.FirstItem.TrimEnd("\"c, "/"c))
            items = If(String.IsNullOrEmpty(leaf), record.FirstItem, leaf)
        Else
            items = TF("run.items." & CommanderText.PluralForm(itemCount, LanguageCode), itemCount)
        End If
        Dim dest = If(record.Destination, "")
        Dim destLeaf = If(String.IsNullOrEmpty(dest), "", Path.GetFileName(dest.TrimEnd("\"c, "/"c)))
        If String.IsNullOrEmpty(destLeaf) Then destLeaf = dest
        Select Case record.Kind
            Case RunKind.Copy
                Return TF("run.undo.copy", items)
            Case RunKind.Move
                Return TF("run.undo.move", items)
            Case RunKind.Delete
                Return TF("run.undo.delete", items)
            Case RunKind.NewFolder
                Return TF("run.undo.newFolder", destLeaf)
            Case RunKind.Rename
                Return TF("run.undo.rename", items)
            Case RunKind.CopyAs
                Return TF("run.undo.copyAs", items, destLeaf)
            Case RunKind.Attributes
                Return TF("run.undo.attributes", items)
            Case RunKind.Bak
                Return TF("run.undo.bak", items)
            Case RunKind.Dates
                Return TF("run.undo.dates", items)
            Case Else
                Return ""
        End Select
    End Function

    ' The run Ctrl+Z offers. Ended jobs are settled once a second (PollJobs); they are settled here first, so that
    ' Ctrl+Z right after a job offers that job, not an older one and not "nothing to take back".
    Friend Function NextToUndo() As RunRecord
        If _jobs.Count > 0 Then PollJobs()
        Return _runStore.LastUndoable()
    End Function

    ' Ctrl+Z: the newest run or job of Commander's own store that is not taken back yet, by its FileDO run
    ' number, handed to the host as "undo <n>" (it never waits). Runs that other programs, scripts or
    ' agents made are never in this store, so Ctrl+Z never takes them back.
    Private Sub UndoLastRun()
        If _run IsNot Nothing Then
            ShowNote(ActiveHost, TT("run.busy"))
            Return
        End If
        Dim last = NextToUndo()
        If last Is Nothing Then
            ShowNote(ActiveHost, TT(If(_jobs.Count > 0, "run.busy", "run.nothingToUndo")))
            Return
        End If
        If IsUndoInFlight(last.FileDoRun) Then
            ShowNote(ActiveHost, TT("run.busy"))
            Return
        End If
        Dim key = If(last.State = "stopped", "ask.undo.stopped", If(last.State = "failed", "ask.undo.failed", "ask.undo"))
        Dim prompt = TF(key, last.FileDoRun, DescribeRecord(last))
        If Not ConfirmPrompt.Ask(Me, ActionTexts.ActionName("run.undo", LanguageCode), prompt, TT("ask.undo.yes"), LanguageCode, AddressOf Role) Then
            Return
        End If
        TryStartUndo(last.FileDoRun, targetDescription:=UndoTargetText(last), sourceRecord:=last)
    End Sub

    ' F4: the editor set under Open with, Notepad when none is set.
    Private Sub EditFiles(c As ActionContext)
        Dim editor = _store.SharedPart.GetString(Questions.EditorSetting)
        For Each p In c.Paths
            Dim workDir = EffectiveWorkingDir(c, p)
            Dim plan = ViewerRouter.PlanPrimaryEdit(p, editor, workDir)
            LaunchViewerPlan(plan, Nothing, Nothing)
        Next
        FocusPanel(If(c.Host, ActiveHost))
    End Sub

    Private Sub CopyNames(c As ActionContext, full As Boolean)
        If c.Items.Count = 0 Then Return
        Dim lines = If(full, c.Paths, c.Items.Select(Function(i) i.Name).ToList())
        Try
            Clipboard.SetText(String.Join(Environment.NewLine, lines))
        Catch
            ' A clipboard held by another program leaves it as it was.
        End Try
    End Sub

    Friend Shared Function ConsoleChoice(store As SettingsStore, isPowerShell As Boolean) As String
        Dim key = If(isPowerShell, PowerShellHelperSetting, ConsoleHelperSetting)
        Dim fallback = If(isPowerShell, "powershell", "cmd")
        Dim value = If(store?.SharedPart?.GetString(key, fallback), fallback).Trim().ToLowerInvariant()
        If isPowerShell Then
            Return If({"powershell", "pwsh", "wt"}.Contains(value), value, "powershell")
        End If
        Return If({"cmd", "wt", "powershell", "pwsh"}.Contains(value), value, "cmd")
    End Function

    Friend Shared Function ConsoleStartInfo(choice As String, isPowerShell As Boolean, folder As String) As ProcessStartInfo
        Dim kind = If(choice, "").Trim().ToLowerInvariant()
        Dim exe As String
        Dim args = ""
        Select Case kind
            Case "wt"
                exe = "wt.exe"
                args = If(isPowerShell, "-d " & ArgQuoting.EscapeArg(folder) & " powershell.exe", "-d " & ArgQuoting.EscapeArg(folder))
            Case "pwsh"
                exe = "pwsh.exe"
            Case "powershell"
                exe = "powershell.exe"
            Case Else
                exe = If(isPowerShell, "powershell.exe", "cmd.exe")
        End Select
        Return New ProcessStartInfo(exe) With {.UseShellExecute = True, .Arguments = args, .WorkingDirectory = folder}
    End Function

    Private Sub StartConsole(folder As String, isPowerShell As Boolean)
        If String.IsNullOrEmpty(folder) Then Return
        ShellStart(ConsoleStartInfo(ConsoleChoice(_store, isPowerShell), isPowerShell, folder))
    End Sub

    ' Alt+A: FileDO's attrib on the selection.
    Private Sub ChangeAttributes(c As ActionContext)
        If c.Items.Count = 0 Then Return
        Dim recurse As Boolean
        Dim changes = AttributesPrompt.Ask(Me, c.Items, LanguageCode, AddressOf Role, recurse)
        If changes Is Nothing Then Return
        Dim paths = c.Paths
        RunPlanned(Function() RunPlanner.Attributes(paths, changes, recurse))
    End Sub

    ' Change dates: FileDO's touch on the selection; the dialog starts at the cursor item's date.
    Private Sub ChangeDates(c As ActionContext)
        If c.Items.Count = 0 Then Return
        Dim initial = If(c.CursorItem IsNot Nothing AndAlso Not c.CursorItem.IsParent, c.CursorItem.Modified, c.Items(0).Modified)
        If initial = DateTime.MinValue Then initial = DateTime.Now
        Dim stamp As DateTime
        Dim modified, created, accessed, recurse As Boolean
        If Not DatesPrompt.Ask(Me, initial, c.Items.Any(Function(i) i.IsFolder), LanguageCode, AddressOf Role,
                               stamp, modified, created, accessed, recurse) Then Return
        Dim paths = c.Paths
        RunPlanned(Function() RunPlanner.Dates(paths, stamp, modified, created, accessed, recurse))
    End Sub

    ' ---- clipboard --------------------------------------------------------------------------------

    ' Ctrl+C / Ctrl+X: the files on the clipboard the Windows way (Explorer can paste them too).
    Private Sub PutOnClipboard(c As ActionContext, cut As Boolean)
        If c.Paths.Count = 0 Then Return
        Dim list As New StringCollection()
        list.AddRange(c.Paths.ToArray())
        Dim data As New DataObject()
        data.SetFileDropList(list)
        data.SetData("Preferred DropEffect", New MemoryStream(BitConverter.GetBytes(If(cut, 2, 5))))
        Try
            Clipboard.SetDataObject(data, True)
        Catch
        End Try
    End Sub

    ' Ctrl+V: a FileDO copy (or move, after Ctrl+X) into the active panel's folder.
    Private Sub PasteFiles(c As ActionContext)
        If String.IsNullOrEmpty(c.Folder) Then Return
        Dim files As List(Of String) = Nothing
        Dim move = False
        Try
            If Clipboard.ContainsFileDropList() Then
                files = Clipboard.GetFileDropList().Cast(Of String)().ToList()
                Dim effect = TryCast(Clipboard.GetData("Preferred DropEffect"), MemoryStream)
                If effect IsNot Nothing AndAlso effect.Length >= 4 Then
                    Dim bytes(3) As Byte
                    effect.Position = 0
                    effect.Read(bytes, 0, 4)
                    Dim value = BitConverter.ToInt32(bytes, 0)
                    move = (value And 2) <> 0 AndAlso (value And 1) = 0
                End If
            End If
        Catch
            files = Nothing
        End Try
        Dim host = If(c.Host, ActiveHost)
        If files Is Nothing OrElse files.Count = 0 Then
            ShowNote(host, TT("run.noFiles"))
            Return
        End If
        Dim destination = c.Folder
        If files.Any(Function(f) IsSameOrInside(f, destination)) OrElse
           (move AndAlso files.All(Function(f) SamePath(Path.GetDirectoryName(f), destination))) Then
            ShowNote(host, TT("run.sameFolder"))
            Return
        End If
        If move Then _clipPasted = True
        StartJob(Function() If(move, RunPlanner.Move(files, destination), RunPlanner.Copy(files, destination)),
                 New JobChoice With {.Way = SavedWay()})
    End Sub

    ' ---- drag and drop ----------------------------------------------------------------------------

    Private Sub WireDrops(host As PanelHost)
        Dim list = host.View.List
        list.AllowDrop = True
        AddHandler list.DragRequested, Sub(s, item) StartDrag(host, item)
        AddHandler list.DragEnter, Sub(s, e) OnPanelDragOver(host, e)
        AddHandler list.DragOver, Sub(s, e) OnPanelDragOver(host, e)
        AddHandler list.Drop, Sub(s, e) OnPanelDrop(host, e)
    End Sub

    ' A drag of the marked rows (or the pressed row): the files the Windows way, so Explorer and the
    ' other panel can take them.
    Private Sub StartDrag(host As PanelHost, item As PanelItem)
        Dim folder = host.View.Folder
        If String.IsNullOrEmpty(folder) OrElse item Is Nothing OrElse item.IsParent Then Return
        ' FILEDO-0448: the rows of the device list are places, not files.
        If NetworkDevices.IsDevicesPath(folder) OrElse DevicePlace.IsListPath(folder) Then Return
        ' FILEDO-0446: nothing inside a secret container is a file another program can be handed.
        If SecretPlace.IsInside(folder) Then Return
        Dim list As New StringCollection()
        If WorkingListStore.IsWorkingListPath(folder) OrElse host.View.IsBranchView Then
            Dim chosen = If(item.Marked, host.View.List.Items.Where(Function(i) i.Marked AndAlso Not i.IsParent).ToList(), New List(Of PanelItem) From {item})
            For Each entry In chosen
                Dim entryPath = If(Not String.IsNullOrEmpty(entry.FullPath), entry.FullPath, Path.Combine(folder, entry.Name))
                If Not String.IsNullOrEmpty(entryPath) Then list.Add(entryPath)
            Next
            If list.Count = 0 Then Return
        Else
            Dim names = If(item.Marked, host.View.List.Items.Where(Function(i) i.Marked AndAlso Not i.IsParent).Select(Function(i) i.Name).ToList(),
                           New List(Of String) From {item.Name})
            For Each n In names
                list.Add(Path.Combine(folder, n))
            Next
        End If
        Dim data As New DataObject()
        data.SetFileDropList(list)
        Try
            DragDrop.DoDragDrop(host.View.List, data, DragDropEffects.Copy Or DragDropEffects.Move)
        Catch
            ' A drag the system could not start leaves the panel as it was.
        End Try
    End Sub

    ' Ctrl copies, Shift moves; with no key a drop on the same drive moves and on another drive copies.
    Friend Shared Function DropEffectFor(sources As IList(Of String), target As String, keys As DragDropKeyStates, allowed As DragDropEffects) As DragDropEffects
        Dim want As DragDropEffects
        If (keys And DragDropKeyStates.ControlKey) <> 0 Then
            want = DragDropEffects.Copy
        ElseIf (keys And DragDropKeyStates.ShiftKey) <> 0 Then
            want = DragDropEffects.Move
        Else
            want = If(sources.Count > 0 AndAlso SameRoot(sources(0), target), DragDropEffects.Move, DragDropEffects.Copy)
        End If
        If (allowed And want) = 0 Then want = If((allowed And DragDropEffects.Copy) <> 0, DragDropEffects.Copy, DragDropEffects.None)
        Return want
    End Function

    Private Shared Function DroppedFiles(e As DragEventArgs) As List(Of String)
        Try
            If Not e.Data.GetDataPresent(DataFormats.FileDrop) Then Return Nothing
            Dim files = TryCast(e.Data.GetData(DataFormats.FileDrop), String())
            Return If(files Is Nothing, Nothing, files.ToList())
        Catch
            Return Nothing
        End Try
    End Function

    ' Onto a folder row: into that folder; anywhere else in the list: the panel's folder.
    Private Shared Function DropFolder(host As PanelHost, e As DragEventArgs) As String
        Dim list = host.View.List
        Dim folder = host.View.Folder
        If String.IsNullOrEmpty(folder) OrElse NetworkDevices.IsDevicesPath(folder) OrElse DevicePlace.IsListPath(folder) OrElse SecretPlace.IsInside(folder) Then Return Nothing
        If host.View.IsBranchView Then Return folder
        Dim index = list.IndexAt(e.GetPosition(list))
        If index >= 0 AndAlso index < list.Items.Count Then
            Dim item = list.Items(index)
            If item.IsFolder AndAlso Not item.IsParent Then Return Path.Combine(folder, item.Name)
        End If
        Return folder
    End Function

    Private Sub OnPanelDragOver(host As PanelHost, e As DragEventArgs)
        Dim files = DroppedFiles(e)
        If WorkingListStore.IsWorkingListPath(host.View.Folder) Then
            If files Is Nothing OrElse files.Count = 0 Then
                e.Effects = DragDropEffects.None
            ElseIf (e.AllowedEffects And DragDropEffects.Link) <> 0 Then
                e.Effects = DragDropEffects.Link
            ElseIf (e.AllowedEffects And DragDropEffects.Copy) <> 0 Then
                e.Effects = DragDropEffects.Copy
            Else
                e.Effects = DragDropEffects.None
            End If
            e.Handled = True
            Return
        End If
        Dim target = DropFolder(host, e)
        If files Is Nothing OrElse files.Count = 0 OrElse target Is Nothing OrElse
           files.Any(Function(f) IsSameOrInside(f, target)) OrElse files.All(Function(f) SamePath(Path.GetDirectoryName(f), target)) Then
            e.Effects = DragDropEffects.None
        Else
            e.Effects = DropEffectFor(files, target, e.KeyStates, e.AllowedEffects)
        End If
        e.Handled = True
    End Sub

    ' The drop runs a FileDO copy or move after the drag has ended. The source is told "copy" or "none",
    ' never "move", so Explorer never deletes anything itself: the move is FileDO's.
    Private Sub OnPanelDrop(host As PanelHost, e As DragEventArgs)
        e.Handled = True
        Dim files = DroppedFiles(e)
        ' FILEDO-0711: dropping onto a working list adds paths without moving or copying files on disk.
        If WorkingListStore.IsWorkingListPath(host.View.Folder) Then
            If files Is Nothing OrElse files.Count = 0 Then
                e.Effects = DragDropEffects.None
                Return
            End If
            e.Effects = If((e.AllowedEffects And DragDropEffects.Link) <> 0, DragDropEffects.Link, DragDropEffects.Copy)
            SetActive(host Is RightHost)
            Dispatcher.BeginInvoke(Sub() AddPathsToWorkingList(host, files))
            Return
        End If
        Dim target = DropFolder(host, e)
        If files Is Nothing OrElse files.Count = 0 OrElse target Is Nothing OrElse
           files.Any(Function(f) IsSameOrInside(f, target)) OrElse files.All(Function(f) SamePath(Path.GetDirectoryName(f), target)) Then
            e.Effects = DragDropEffects.None
            Return
        End If
        Dim effect = DropEffectFor(files, target, e.KeyStates, e.AllowedEffects)
        If effect = DragDropEffects.None Then
            e.Effects = DragDropEffects.None
            Return
        End If
        Dim move = effect = DragDropEffects.Move
        e.Effects = If(move, DragDropEffects.None, DragDropEffects.Copy)
        SetActive(host Is RightHost)
        Dispatcher.BeginInvoke(Sub() DropRun(files, target, move))
    End Sub

    ' A drop offers Start, Background and Queue in a small menu that names what happens (FILEDO-0417); the
    ' menu is the question of a drag move, so a move whose question is turned off starts at once.
    Private Sub DropRun(files As List(Of String), target As String, move As Boolean)
        Dim build = Function() If(move, RunPlanner.Move(files, target), RunPlanner.Copy(files, target))
        If move AndAlso Not Questions.Asks(_store.SharedPart, Questions.DragMove) Then
            StartJob(build, New JobChoice With {.Way = SavedWay()})
            Return
        End If
        Dim shownTarget = DevicePlace.DisplayPath(target, LanguageCode)
        Dim header = If(move, TF("ask.dragMove", ItemsText(files), shownTarget), TF("run.copy", ItemsText(files), shownTarget))
        ShowChoiceMenu(Nothing, header,
                       Sub(choice)
                           RememberChoice(choice, Not move)
                           StartJob(build, choice)
                       End Sub)
    End Sub

    ' ---- names and paths --------------------------------------------------------------------------

    Friend Shared Function SamePath(a As String, b As String) As Boolean
        If String.IsNullOrEmpty(a) OrElse String.IsNullOrEmpty(b) Then Return False
        Try
            Return String.Equals(Path.TrimEndingDirectorySeparator(Path.GetFullPath(a)),
                                 Path.TrimEndingDirectorySeparator(Path.GetFullPath(b)), StringComparison.OrdinalIgnoreCase)
        Catch
            Return False
        End Try
    End Function

    Friend Shared Function IsSameOrInside(source As String, destination As String) As Boolean
        If String.IsNullOrEmpty(source) OrElse String.IsNullOrEmpty(destination) Then Return False
        Try
            Dim src = Path.TrimEndingDirectorySeparator(Path.GetFullPath(source))
            Dim dst = Path.TrimEndingDirectorySeparator(Path.GetFullPath(destination))
            If String.Equals(src, dst, StringComparison.OrdinalIgnoreCase) Then Return True
            Dim prefix = If(src.EndsWith(Path.DirectorySeparatorChar), src, src & Path.DirectorySeparatorChar)
            Return dst.StartsWith(prefix, StringComparison.OrdinalIgnoreCase)
        Catch
            Return False
        End Try
    End Function

    Friend Shared Function SameRoot(a As String, b As String) As Boolean
        Try
            Return String.Equals(Path.GetPathRoot(Path.GetFullPath(a)), Path.GetPathRoot(Path.GetFullPath(b)), StringComparison.OrdinalIgnoreCase)
        Catch
            Return False
        End Try
    End Function

    ' A name for a file or folder: no characters Windows refuses, no "." or ".."; a new folder may name
    ' folders inside folders ("a\b").
    Friend Shared Function ValidName(name As String, allowFolders As Boolean) As Boolean
        If String.IsNullOrWhiteSpace(name) Then Return False
        Dim bad = Path.GetInvalidFileNameChars()
        Dim parts = If(allowFolders, name.Split({"\"c, "/"c}), {name})
        For Each part In parts
            Dim p = part.Trim()
            If p.Length = 0 OrElse p = "." OrElse p = ".." OrElse part.IndexOfAny(bad) >= 0 Then Return False
        Next
        Return True
    End Function
End Class
