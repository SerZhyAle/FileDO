Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' The bar editing part of filedo_commander.exe --selftest (FILEDO-0431): a dropped program becomes a
' button that survives a restart, files dropped on a button reach it, Pin adds a command-list action,
' the editor refuses Ctrl+C with its reason and hides the run-mode row for a window action, a Queue
' button on 300 items is one job, and buttons move and go by keyboard. Scratch folder only; a recording
' sink stands in for the job host.
Friend Module SelfTestBarEdit

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(folder As String)
        Directory.CreateDirectory(folder)
        Dim store As New SettingsStore(Path.Combine(folder, "settings"), "SELFTEST-PC")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim w As New CommanderWindow(store)
        Dim sink As New RecordingSink() With {.Folder = folder}
        w.JobSink = sink
        w.Runs = New RunStore(Path.Combine(folder, "store"))
        Try
            CheckDrop(w, store, folder)
            CheckFilesOnButton(w, sink, folder)
            CheckPin(w, store)
            CheckEditor(w)
            CheckQueue300(w, sink, folder)
            CheckMoveRemove(w, store)
        Finally
            w.Close()
        End Try
    End Sub

    Private Function Reloaded(store As SettingsStore, fileName As String) As CommandBar
        Dim again As New BarLibrary(store.Folder)
        again.Load()
        Return again.Bars.FirstOrDefault(Function(b) b.FileName = fileName)
    End Function

    Private Sub CheckDrop(w As CommanderWindow, store As SettingsStore, folder As String)
        Dim tool = Path.Combine(folder, "My Tool.exe")
        File.WriteAllBytes(tool, {77, 90})
        Dim bar = w.CurrentTopBar()
        Dim added = w.AddDroppedToBar(bar, {tool, folder}, Nothing)
        Dim again = Reloaded(store, bar.FileName)
        Dim program = again?.Items.FirstOrDefault(Function(i) i.Run IsNot Nothing AndAlso i.Run.Target = tool)
        Dim folderButton = again?.Items.FirstOrDefault(Function(i) i.Run IsNot Nothing AndAlso i.Run.Kind = ButtonKind.Folder)
        Check("bars-edit:dropped-program-survives-restart", added = 2 AndAlso program IsNot Nothing AndAlso program.Run.Kind = ButtonKind.Program AndAlso
              program.DisplayName() = "My Tool" AndAlso program.Icon = tool AndAlso folderButton IsNot Nothing AndAlso
              w.TopBarItems.Children.OfType(Of Button)().Any(Function(b) DirectCast(b.Tag, BarItem).Run?.Target = tool),
              $"added={added} found={program IsNot Nothing}")
        Dim command = BarEdits.ButtonFromText("filedo hash --algo sha256")
        Check("bars-edit:dropped-command", command IsNot Nothing AndAlso command.Run.Kind = ButtonKind.FileDo AndAlso command.Run.Target = "hash" AndAlso
              command.Run.Parameters = "--algo sha256" AndAlso BarEdits.ButtonFromText("--bad") Is Nothing)
    End Sub

    Private Sub CheckFilesOnButton(w As CommanderWindow, sink As RecordingSink, folder As String)
        Dim files = {Path.Combine(folder, "a b.txt"), Path.Combine(folder, "c.txt")}
        Dim line = BarEdits.WithFiles("/open", files)
        Dim programOk = line = "/open """ & files(0) & """ " & files(1) AndAlso
                        CommanderWindow.AcceptsFiles(New ButtonRun() With {.Kind = ButtonKind.Program}) AndAlso
                        Not CommanderWindow.AcceptsFiles(New ButtonRun() With {.Kind = ButtonKind.Folder})
        Dim run As New ButtonRun() With {.Kind = ButtonKind.FileDo, .Target = "hash"}
        Dim job = w.BarJob(run, files, JobPlace.Start)
        Dim before = sink.Requests.Count
        Dim answer As JobAnswer = Nothing
        w.SubmitJob(job.Item1, job.Item2, answer, job.Item3)
        Dim got = sink.Requests.Skip(before).ToList()
        Dim listFile = If(got.Count = 1, got(0).Handed(got(0).Handed.IndexOf("--items-from") + 1), "")
        Check("bars-edit:files-on-button-reach-it", programOk AndAlso got.Count = 1 AndAlso got(0).Handed(0) = "hash" AndAlso
              File.Exists(listFile) AndAlso File.ReadAllLines(listFile).SequenceEqual(files), line)
    End Sub

    Private Sub CheckPin(w As CommanderWindow, store As SettingsStore)
        Dim bar = w.BarSet.BarAt(BarPlace.Category, 3)
        Dim pinned = w.PinAction("mark.invert", bar)
        Dim again = Reloaded(store, bar.FileName)
        Check("bars-edit:pin-adds-action", pinned AndAlso again IsNot Nothing AndAlso
              again.Items.Any(Function(i) i.Run IsNot Nothing AndAlso i.Run.Kind = ButtonKind.Action AndAlso i.Run.Target = "mark.invert"))
    End Sub

    Private Sub CheckEditor(w As CommanderWindow)
        Dim action = BarItem.Button(ButtonKind.Action, "view.centerBar")
        Dim editor = w.MakeButtonEditor(action)
        editor.KeyBox.Text = "Ctrl+C"
        Dim refused = Not editor.Validate()
        Dim reason = editor.KeyReason.Text
        editor.KeyBox.Text = "Ctrl+Shift+F11"
        Dim accepted = editor.Validate()
        Check("bars-edit:ctrl-c-refused-with-reason", refused AndAlso reason = CommanderText.T("bars.refuse.typing") AndAlso accepted AndAlso
              BarEdits.KeyRefusal("Shift+Insert") = "bars.refuse.typing" AndAlso BarEdits.KeyRefusal("F1") = "refuse.fixed" AndAlso
              BarEdits.KeyRefusal("") Is Nothing, reason)
        Dim fileDo = BarItem.Button(ButtonKind.FileDo, "hash")
        Dim fileDoEditor = w.MakeButtonEditor(fileDo)
        fileDoEditor.RunModeBox.SelectedIndex = CInt(ButtonRunMode.Queue)
        fileDoEditor.QueueBox.Text = "nas"
        fileDoEditor.KeyBox.Text = "alt+shift+h"
        fileDoEditor.Apply()
        editor.Close()
        fileDoEditor.Close()
        Check("bars-edit:run-mode-row-only-for-jobs", editor.RunModeRow.Visibility = Visibility.Collapsed AndAlso
              fileDoEditor.RunModeRow.Visibility = Visibility.Visible AndAlso fileDo.Run.RunMode = ButtonRunMode.Queue AndAlso
              fileDo.Run.Queue = "nas" AndAlso fileDo.Key.Length > 0 AndAlso fileDo.Chord IsNot Nothing AndAlso fileDo.Chord.TriggerKey = Key.H, fileDo.Key)
    End Sub

    Private Sub CheckQueue300(w As CommanderWindow, sink As RecordingSink, folder As String)
        Dim many = Enumerable.Range(0, 300).Select(Function(i) Path.Combine(folder, "src", "f" & i.ToString("D3", Globalization.CultureInfo.InvariantCulture))).ToList()
        Dim run As New ButtonRun() With {.Kind = ButtonKind.FileDo, .Target = "hash", .Parameters = "--algo sha256",
                                         .RunMode = ButtonRunMode.Queue, .Queue = "nas"}
        Dim job = w.BarJob(run, many)
        Dim before = sink.Requests.Count
        Dim answer As JobAnswer = Nothing
        Dim record = w.SubmitJob(job.Item1, job.Item2, answer, job.Item3)
        Dim got = sink.Requests.Skip(before).ToList()
        Dim listFile = If(got.Count = 1, got(0).Handed(got(0).Handed.IndexOf("--items-from") + 1), "")
        Dim lines = If(File.Exists(listFile), File.ReadAllLines(listFile), Array.Empty(Of String)())
        Check("bars-edit:queue-300-one-job", got.Count = 1 AndAlso got(0).Place = JobPlace.Queue AndAlso got(0).QueueName = "nas" AndAlso
              got(0).Handed.Take(3).SequenceEqual({"hash", "--algo", "sha256"}) AndAlso lines.SequenceEqual(many) AndAlso
              record IsNot Nothing AndAlso record.Items = 300, $"requests={got.Count} lines={lines.Length}")
    End Sub

    Private Sub CheckMoveRemove(w As CommanderWindow, store As SettingsStore)
        Dim bar = w.CurrentTopBar()
        Dim first = bar.Items.First(Function(i) i.Type = BarItemType.Button)
        Dim at = bar.Items.IndexOf(first)
        Dim moved = w.MoveBarItem(first, 1)
        Dim afterMove = Reloaded(store, bar.FileName)
        Dim movedOk = moved AndAlso bar.Items.IndexOf(first) = at + 1 AndAlso afterMove IsNot Nothing AndAlso
                      afterMove.Items(at + 1).DisplayName() = first.DisplayName()
        Dim count = bar.Items.Count
        Dim removed = w.RemoveBarItem(first)
        Dim afterRemove = Reloaded(store, bar.FileName)
        Check("bars-edit:move-and-remove", movedOk AndAlso removed AndAlso afterRemove IsNot Nothing AndAlso afterRemove.Items.Count = count - 1 AndAlso
              BarEdits.MoveItem(New List(Of BarItem)(), 0, 1) = False, $"moved={movedOk} removed={removed}")
    End Sub
End Module
