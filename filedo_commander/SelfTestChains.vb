Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' The chain buttons' part of filedo_commander.exe --selftest (FILEDO-0433): a two-step chain made in the
' editor is a button, runs as one job and Ctrl+Z restores both steps; a chain with a step that cannot be
' undone is asked about before it starts. The live rows run filedo.exe in the scratch folder only, with
' its state folder there too (SelfTest.Run sets it).
Friend Module SelfTestChains

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(folder As String)
        Directory.CreateDirectory(folder)
        CheckDefinition()
        Dim store As New SettingsStore(Path.Combine(folder, "settings"), "SELFTEST-PC")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim w As New CommanderWindow(store)
        Dim sink As New RecordingSink() With {.Folder = folder}
        w.JobSink = sink
        w.Runs = New RunStore(Path.Combine(folder, "store"))
        Try
            CheckSample(w, store)
            Dim made = CheckEditor(w, store)
            If made IsNot Nothing Then
                CheckJob(w, sink, made, folder)
                CheckLive(w, made, folder)
                CheckLiveSample(w, folder)
            End If
            CheckStripStep(w)
        Finally
            w.Close()
        End Try
    End Sub

    Private Sub CheckDefinition()
        Dim text = ChainFiles.Sample().ToJson()
        Dim again = ChainDefinition.Parse(text)
        Check("chains:definition-roundtrip", again IsNot Nothing AndAlso again.ToJson() = text AndAlso again.Steps.Count = 2 AndAlso
              again.Steps(0).Input = ChainStep.Selection AndAlso again.Steps(1).Input = 1 AndAlso
              again.ArgsOf(1)(1) = "{s1.artifact}", text)
        Check("chains:hand-written-left-alone", ChainDefinition.Parse("# a chain" & vbLf & "mkdir x") Is Nothing AndAlso
              ChainDefinition.Parse("{""continueOnError"":true,""steps"":[{""args"":[""mkdir"",""x""]}]}") Is Nothing)
        Dim secret As New ChainDefinition()
        secret.Steps.Add(New ChainStep("secure", ChainStep.Selection, "p:hunter2"))
        Check("chains:no-password-in-file", secret.Refusal() = "chain.refuse.secret")
        Dim filled = ChainFiles.Fill(text, "D:\", "D:\a {x.y}", "n")
        Check("chains:words-filled", filled IsNot Nothing AndAlso filled.Contains("D:\\n.zip") AndAlso filled.Contains("D:\\a {{x.y}}") AndAlso
              filled.Contains("{s1.artifact}") AndAlso filled.Contains("{items}"), filled)
        Dim gaps = ChainFiles.ParseGaps("{""data"":{""notUndoable"":[{""step"":2,""command"":""archive add"",""reason"":""r""}]}}")
        Check("chains:gaps-read", gaps IsNot Nothing AndAlso gaps.Count = 1 AndAlso gaps(0).Item1 = 2 AndAlso
              ChainFiles.ParseGaps("{}").Count = 0 AndAlso ChainFiles.ParseGaps("no answer") Is Nothing)
    End Sub

    Private Sub CheckSample(w As CommanderWindow, store As SettingsStore)
        Dim bar = w.BarSet.BarAt(BarPlace.Category, 1)
        Dim button = bar?.Items.FirstOrDefault(Function(i) i.Run IsNot Nothing AndAlso i.Run.Kind = ButtonKind.Chain)
        Dim file = If(button Is Nothing, "", ChainFiles.Resolve(store.Folder, button.Run.Target))
        Check("chains:starter-sample", button IsNot Nothing AndAlso IO.File.Exists(file) AndAlso
              ChainDefinition.Parse(IO.File.ReadAllText(file)) IsNot Nothing, file)
    End Sub

    ' A two-step chain made in the editor: a new folder, then the selection moved into it.
    Private Function CheckEditor(w As CommanderWindow, store As SettingsStore) As BarItem
        Dim start As New ChainDefinition()
        start.Steps.Add(New ChainStep("mkdir", ChainStep.NoInput, """{folder}\moved here"""))
        Dim editor = w.MakeChainEditor(start, True)
        editor.NameBox.Text = "Into a folder"
        editor.AddRow(New ChainStep("move", ChainStep.Selection, "to ""{folder}\moved here"" --yes"))
        editor.KeyBox.Text = "Ctrl+C"
        Dim refused = Not editor.Validate()
        editor.KeyBox.Text = "Ctrl+Shift+F8"
        Dim accepted = editor.Validate()
        Dim item = w.AddChain(editor.ReadDefinition(), editor.ChosenBar, editor.KeyBox.Text)
        editor.Close()
        Dim again As New BarLibrary(store.Folder)
        again.Load()
        Dim saved = again.Bars.SelectMany(Function(b) b.Items).FirstOrDefault(Function(i) i.Caption = "Into a folder")
        Check("chains:editor-makes-button", refused AndAlso accepted AndAlso item IsNot Nothing AndAlso saved IsNot Nothing AndAlso
              saved.Run.Kind = ButtonKind.Chain AndAlso saved.Key.Length > 0 AndAlso
              IO.File.Exists(ChainFiles.Resolve(store.Folder, saved.Run.Target)))
        Return item
    End Function

    Private Function Selection(root As String) As List(Of String)
        Directory.CreateDirectory(root)
        Dim paths = {"one.txt", "two words.txt"}.Select(Function(n) Path.Combine(root, n)).ToList()
        For Each p In paths
            IO.File.WriteAllText(p, "content of " & Path.GetFileName(p))
        Next
        Return paths
    End Function

    Private Sub CheckJob(w As CommanderWindow, sink As RecordingSink, item As BarItem, folder As String)
        Dim root = Path.Combine(folder, "job")
        Dim paths = Selection(root)
        Dim problem As String = Nothing
        Dim none = w.ChainJob(item.Run, "c", New List(Of String)(), root, root, problem)
        Check("chains:no-selection-said", none Is Nothing AndAlso problem = "c: select the items first.", problem)
        Dim job = w.ChainJob(item.Run, "c", paths, root, root, problem)
        Dim before = sink.Requests.Count
        Dim answer As JobAnswer = Nothing
        Dim record = If(job Is Nothing, Nothing, w.SubmitJob(job.Item1, job.Item2, answer, job.Item3))
        Dim got = sink.Requests.Skip(before).ToList()
        Check("chains:one-job", got.Count = 1 AndAlso record IsNot Nothing AndAlso record.Items = 2 AndAlso
              got(0).Handed.Take(2).SequenceEqual({"chain", "--file"}) AndAlso got(0).Handed.Contains("--items-from"), problem)
    End Sub

    Private Function Finish(run As RunProcess) As RunRecord
        Return run?.WaitAsync().GetAwaiter().GetResult()
    End Function

    Private Sub CheckLive(w As CommanderWindow, item As BarItem, folder As String)
        Dim exe = SelfTestRuns.FindCli()
        If exe Is Nothing Then
            Check("chains:filedo-found", False, "no filedo.exe: set FILEDO_CLI or put FileDO beside Commander")
            Return
        End If
        Dim root = Path.Combine(folder, "live")
        Dim paths = Selection(root)
        Dim problem As String = Nothing
        Dim job = w.ChainJob(item.Run, "c", paths, root, root, problem)
        If job Is Nothing Then
            Check("chains:live-run", False, problem)
            Return
        End If
        Dim gaps = CommanderWindow.ChainGaps(exe, job.Item3, root)
        Dim asked = 0
        w.ConfirmChain = Function(text)
                             asked += 1
                             Return False
                         End Function
        Check("chains:undoable-starts-unasked", gaps IsNot Nothing AndAlso gaps.Count = 0 AndAlso w.ChainMayStart("c", gaps) AndAlso asked = 0,
              If(gaps Is Nothing, "no answer", gaps.Count.ToString(Globalization.CultureInfo.InvariantCulture)))
        Dim done = Finish(RunProcess.Start(job.Item1, w.Runs, exe))
        Dim moved = Path.Combine(root, "moved here")
        Check("chains:live-run", done IsNot Nothing AndAlso done.State = "done" AndAlso done.FileDoRun > 0 AndAlso
              paths.All(Function(p) Not IO.File.Exists(p) AndAlso IO.File.Exists(Path.Combine(moved, Path.GetFileName(p)))),
              done?.Message)
        If done Is Nothing OrElse done.FileDoRun <= 0 Then Return
        Dim undone = Finish(RunProcess.Start(RunPlanner.Undo(done.FileDoRun), w.Runs, exe))
        Check("chains:undo-restores-both-steps", undone IsNot Nothing AndAlso undone.State = "done" AndAlso
              paths.All(Function(p) IO.File.Exists(p)) AndAlso Not Directory.Exists(moved), undone?.Message)

        ' A permanent delete cannot be undone: named and asked before anything runs.
        Dim permanent As New ChainDefinition()
        permanent.Steps.Add(New ChainStep("delete", ChainStep.Selection, "--yes --permanent"))
        Dim file = Path.Combine(root, "gone" & ChainFiles.Ending)
        ChainFiles.Save(file, permanent)
        Dim second = w.ChainJob(New ButtonRun() With {.Kind = ButtonKind.Chain, .Target = file}, "gone", paths, root, root, problem)
        Dim named = If(second Is Nothing, Nothing, CommanderWindow.ChainGaps(exe, second.Item3, root))
        Dim may = w.ChainMayStart("gone", named)
        Check("chains:not-undoable-said-first", named IsNot Nothing AndAlso named.Count = 1 AndAlso Not may AndAlso asked = 1 AndAlso
              paths.All(Function(p) IO.File.Exists(p)), If(named Is Nothing, "no answer", named.Count.ToString(Globalization.CultureInfo.InvariantCulture)))
    End Sub

    ' The starter chain as shipped: a verified zip beside the selection, then into the other panel's folder.
    Private Sub CheckLiveSample(w As CommanderWindow, folder As String)
        Dim exe = SelfTestRuns.FindCli()
        If exe Is Nothing Then Return
        Dim root = Path.Combine(folder, "sample")
        Dim paths = Selection(root)
        Dim far = Path.Combine(root, "far {v.1}")
        Directory.CreateDirectory(far)
        Dim problem As String = Nothing
        Dim job = w.ChainJob(New ButtonRun() With {.Kind = ButtonKind.Chain, .Target = ChainFiles.SampleFile}, "sample",
                             paths, root, far, problem)
        Dim done = If(job Is Nothing, Nothing, Finish(RunProcess.Start(job.Item1, w.Runs, exe)))
        Dim moved = Path.Combine(far, "one.zip")
        Check("chains:sample-packs-and-moves", done IsNot Nothing AndAlso done.State = "done" AndAlso done.FileDoRun > 0 AndAlso
              IO.File.Exists(moved) AndAlso Not IO.File.Exists(Path.Combine(root, "one.zip")), If(problem, done?.Message))
        If done Is Nothing OrElse done.FileDoRun <= 0 Then Return
        Dim undone = Finish(RunProcess.Start(RunPlanner.Undo(done.FileDoRun), w.Runs, exe))
        Check("chains:sample-undo", undone IsNot Nothing AndAlso undone.State = "done" AndAlso Not IO.File.Exists(moved) AndAlso
              Not IO.File.Exists(Path.Combine(root, "one.zip")) AndAlso paths.All(Function(p) IO.File.Exists(p)), undone?.Message)
    End Sub

    Private Sub CheckStripStep(w As CommanderWindow)
        Dim job As New StripJob()
        JobFeed.ReadEvent(job, "{""kind"":""progress"",""data"":{""message"":""Step 2 of 2: move - copying""}}")
        Check("chains:job-line-step", job.ChainStep = "Step 2 of 2: move", job.ChainStep)
    End Sub
End Module
