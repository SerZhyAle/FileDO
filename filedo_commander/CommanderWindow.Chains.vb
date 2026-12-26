Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text

' Chain buttons on the window (FILEDO-0433): one click is one job of FileDO's chain with one undo. A
' step FileDO says it cannot undo is named, and asked about, before the job starts.
Partial Public NotInheritable Class CommanderWindow

    Private Const ChainCheckTimeout As Integer = 30000

    ' The question before a chain that cannot be fully undone; the self-test answers it itself.
    Friend Property ConfirmChain As Func(Of String, Boolean) =
        Function(text) ConfirmPrompt.Ask(Me, "FileDO Commander", text, TT("dlg.start"), LanguageCode, AddressOf Role)

    ' One chain run made ready: the plan the record keeps, the place and queue, the command handed to the
    ' host. Nothing, with the line to show, when it cannot start.
    Friend Function ChainJob(run As ButtonRun, name As String, paths As IList(Of String), folder As String, target As String,
                             ByRef problem As String) As Tuple(Of RunPlan, JobChoice, List(Of String))
        problem = Nothing
        Dim file = ChainFiles.Resolve(_store.Folder, run.Target)
        Dim text As String
        Try
            text = IO.File.ReadAllText(file)
        Catch ex As Exception
            problem = TF("run.failed", name, ex.Message)
            Return Nothing
        End Try
        Dim readsItems = ChainFiles.ReadsItems(text)
        If (readsItems OrElse ChainFiles.Uses(text, "name")) AndAlso (paths Is Nothing OrElse paths.Count = 0) Then
            problem = TF("chain.noSelection", name)
            Return Nothing
        End If
        If (ChainFiles.Uses(text, "folder") AndAlso Not Directory.Exists(folder)) OrElse
           (ChainFiles.Uses(text, "target") AndAlso Not Directory.Exists(target)) Then
            problem = TF("chain.noFolder", name)
            Return Nothing
        End If
        Dim id = _runStore.NewId()
        Dim filled = ChainFiles.Fill(text, folder, target, ChainFiles.NameOfSelection(paths))
        If filled IsNot Nothing Then
            file = _runStore.PathOf(id, ChainFiles.Ending)
            Directory.CreateDirectory(_runStore.Folder)
            IO.File.WriteAllText(file, filled, New UTF8Encoding(False))
        End If
        Dim handed As New List(Of String) From {"chain", "--file", file}
        Dim listFile As String = Nothing
        If readsItems Then
            listFile = _runStore.PathOf(id, ".bar-items.txt")
            JobPlanner.WriteList(listFile, paths)
            handed.AddRange({"--items-from", listFile})
        End If
        Dim plan As New RunPlan() With {.Kind = RunKind.Command, .Destination = name, .SavedChain = file, .ItemsFile = listFile}
        If readsItems Then plan.Sources.AddRange(paths)
        Dim place = If(run.RunMode = ButtonRunMode.Queue, JobPlace.Queue,
                       If(run.RunMode = ButtonRunMode.Background, JobPlace.Background, JobPlace.Start))
        Dim choice As New JobChoice() With {.Place = place, .QueueName = If(place = JobPlace.Queue, run.Queue, ""), .Way = SavedWay()}
        Return Tuple.Create(plan, choice, handed)
    End Function

    ' FileDO's dry run of the chain, asked only for what it cannot undo; Nothing = no answer.
    Friend Shared Function ChainGaps(exe As String, handed As IEnumerable(Of String), workingDir As String) As List(Of Tuple(Of Integer, String, String))
        Try
            Dim info As New ProcessStartInfo(exe) With {
                .UseShellExecute = False, .CreateNoWindow = True, .RedirectStandardOutput = True, .RedirectStandardInput = True,
                .StandardOutputEncoding = Encoding.UTF8,
                .WorkingDirectory = If(Directory.Exists(workingDir), workingDir, Path.GetDirectoryName(exe))}
            For Each a In handed.Concat({"--dry-run", "--json", "nohist"})
                info.ArgumentList.Add(a)
            Next
            Using p = Process.Start(info)
                p.StandardInput.Close()
                Dim output = p.StandardOutput.ReadToEndAsync()
                If Not p.WaitForExit(ChainCheckTimeout) Then
                    p.Kill()
                    Return Nothing
                End If
                Return ChainFiles.ParseGaps(output.Result)
            End Using
        Catch
            Return Nothing
        End Try
    End Function

    ' Whether the chain may start: at once when everything can be undone, else by the answer to the question.
    Friend Function ChainMayStart(name As String, gaps As List(Of Tuple(Of Integer, String, String))) As Boolean
        If gaps IsNot Nothing AndAlso gaps.Count = 0 Then Return True
        Dim lines = If(gaps Is Nothing, TT("chain.unchecked"),
                       String.Join(Environment.NewLine, gaps.Select(Function(g) TF("chain.gap", g.Item1, g.Item2, g.Item3))))
        Return ConfirmChain.Invoke(name & Environment.NewLine & Environment.NewLine & lines & Environment.NewLine & Environment.NewLine &
                                   TT("chain.runAnyway"))
    End Function

    Friend Async Sub RunChain(run As ButtonRun, name As String, paths As IList(Of String))
        Dim folder = If(ActiveHost.View.Folder, "")
        Dim problem As String = Nothing
        Try
            Dim job = ChainJob(run, name, paths, folder, If(OtherHost.View.Folder, ""), problem)
            If job Is Nothing Then
                ShowNote(ActiveHost, problem)
                Return
            End If
            Dim workingDir = If(run.WorkingFolder.Length > 0, Environment.ExpandEnvironmentVariables(run.WorkingFolder), folder)
            Dim exe = If(String.IsNullOrEmpty(FileDoCli), CommandLineRun.FindFileDoCli(), FileDoCli)
            Dim gaps = Await Task.Run(Function() ChainGaps(exe, job.Item3, workingDir))
            If Not ChainMayStart(name, gaps) Then Return
            If job.Item2.Place = JobPlace.Queue Then RememberChoice(job.Item2, False)
            StartJob(Function() job.Item1, job.Item2, handed:=job.Item3, workingDir:=workingDir)
        Catch ex As Exception
            ShowNote(ActiveHost, TF("run.failed", name, ex.Message))
        End Try
    End Sub

    ' ---- the editor -------------------------------------------------------------------------------

    Friend Function MakeChainEditor(definition As ChainDefinition, isNew As Boolean) As ChainEditor
        Dim bars = If(isNew AndAlso BarSet IsNot Nothing,
                      BarSet.Bars.OrderBy(Function(b) b.Place).ThenBy(Function(b) b.Slot).ToList(), New List(Of CommandBar)())
        Return New ChainEditor(definition, bars, CurrentTopBar(), LanguageCode, AddressOf Role) With {.FontFamily = FontFamily}
    End Function

    ' A new chain from the editor: its file in "chains" and its button at the end of the chosen bar.
    Friend Function AddChain(definition As ChainDefinition, bar As CommandBar, key As String) As BarItem
        If bar Is Nothing OrElse definition.Refusal() IsNot Nothing Then Return Nothing
        Dim fileName = ChainFiles.NewFileName(_store.Folder, definition.Name)
        ChainFiles.Save(ChainFiles.Resolve(_store.Folder, fileName), definition)
        Dim item = BarItem.Button(ButtonKind.Chain, fileName, caption:=If(definition.Name.Length > 0, definition.Name, fileName))
        Dim chord As KeyChord = Nothing
        If BarEdits.KeyRefusal(key) Is Nothing AndAlso KeyChord.TryParse(If(key, "").Trim(), chord) Then item.Key = chord.Text
        bar.Items.Add(item)
        SaveEditedBar(bar)
        Return item
    End Function

    Private Sub NewChain()
        If BarSet Is Nothing Then Return
        Dim start As New ChainDefinition()
        start.Steps.Add(New ChainStep("archive", ChainStep.Selection, "to {folder}\{name}.zip verify"))
        Dim editor = MakeChainEditor(start, True)
        editor.Owner = Me
        If editor.ShowDialog() <> True Then Return
        Try
            AddChain(editor.ReadDefinition(), editor.ChosenBar, editor.KeyBox.Text)
        Catch ex As Exception
            ShowNote(ActiveHost, TF("run.failed", TT("chain.title"), ex.Message))
        End Try
    End Sub

    ' "Edit steps" of a chain button.
    Private Sub EditChain(item As BarItem)
        Try
            Dim file = ChainFiles.Resolve(_store.Folder, item.Run.Target)
            Dim definition = ChainDefinition.Parse(IO.File.ReadAllText(file))
            If definition Is Nothing Then
                ShowNote(ActiveHost, TF("chain.notEditable", file))
                Return
            End If
            Dim editor = MakeChainEditor(definition, False)
            editor.Owner = Me
            If editor.ShowDialog() = True Then ChainFiles.Save(file, editor.ReadDefinition())
        Catch ex As Exception
            ShowNote(ActiveHost, TF("run.failed", item.DisplayName(LanguageCode), ex.Message))
        End Try
    End Sub
End Class
