Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading

' Zip archives in the panels in filedo_commander.exe --selftest (FILEDO-0444). Static rows prove the path
' form, the folder listing, the keys and the refusals; the rows with FileDO run the very commands a job
' hands over (JobPlanner.Command) against a scratch zip: a zip with a sub-folder opens, two entries come
' out as one job, an added file is listed after a reread, Alt+U makes the folder named after the archive,
' Alt+P makes a zip that "archive test" passes, and the temporary copies are gone after the viewer and
' after exit. Nothing outside the scratch folder is touched.
Friend Module SelfTestArchives

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        Dim folder = Path.Combine(root, "archives")
        Directory.CreateDirectory(folder)
        ArchivePlans.ListFolder = Path.Combine(folder, "lists")
        CheckStatic(folder)
        Dim exe = Places.FindCli()
        If exe Is Nothing Then
            Check("arc:filedo-found", False, "no filedo.exe: set FILEDO_CLI or put FileDO beside Commander")
            Return
        End If
        ArchivePlace.Current.FileDoCli = exe
        CheckWithFileDo(folder, exe)
    End Sub

    Private Sub CheckStatic(folder As String)
        Dim zip = Path.Combine(folder, "static.zip")
        File.WriteAllText(zip, "not read in this row")
        Check("arc:path-form", Places.ArchiveOf(Path.Combine(zip, "a", "b")) = zip AndAlso Places.ArchiveOf(zip) = zip AndAlso
              Places.ArchiveOf(folder) Is Nothing AndAlso Places.InnerOf(Path.Combine(zip, "a", "b"), zip) = "a/b" AndAlso
              Places.InnerOf(zip, zip) = "" AndAlso Places.EntryOf("a", "x.txt") = "a/x.txt")
        Dim entries = {New ArchiveEntry() With {.Path = "top.txt", .Size = 3},
                       New ArchiveEntry() With {.Path = "sub/inner.txt", .Size = 5},
                       New ArchiveEntry() With {.Path = "sub/deep/more.txt", .Size = 7},
                       New ArchiveEntry() With {.Path = "empty", .IsFolder = True}}
        Dim foundTop = False, foundSub = False, foundNone = True
        Dim top = ArchivePlace.Children(entries, "", foundTop)
        Dim inSub = ArchivePlace.Children(entries, "sub", foundSub)
        ArchivePlace.Children(entries, "nowhere", foundNone)
        Check("arc:folders-from-paths", foundTop AndAlso foundSub AndAlso Not foundNone AndAlso
              String.Join(",", top.Select(Function(i) i.Name & If(i.IsFolder, "/", ""))) = "sub/,empty/,top.txt" AndAlso
              String.Join(",", inSub.Select(Function(i) i.Name & If(i.IsFolder, "/", ""))) = "deep/,inner.txt" AndAlso
              inSub.Single(Function(i) i.Name = "inner.txt").Size = 5,
              String.Join(",", top.Select(Function(i) i.Name)) & " | " & String.Join(",", inSub.Select(Function(i) i.Name)))
        Check("arc:not-watched", Not FolderWatch.ShouldWatch(Path.Combine(zip, "a"), "always", "") AndAlso Places.IsInsideArchive(zip))
        Check("arc:texts-five-languages", ArchiveTexts.Missing().Count = 0, String.Join(", ", ArchiveTexts.Missing().Take(5)))

        Dim registry = ActionRegistry.Create()
        Dim tc As New KeyMap(registry, KeyScheme.TotalCommander)
        Dim nc As New KeyMap(registry, KeyScheme.NortonDos)
        Dim id = Function(map As KeyMap, key As String) map.Resolve(KeyChord.Parse(key))?.Id
        Dim keysOk = id(tc, "Alt+F5") = "arc.pack" AndAlso id(tc, "Ctrl+Alt+F5") = "arc.pack" AndAlso id(tc, "Alt+P") = "arc.pack" AndAlso
                     id(tc, "Shift+Alt+F5") = "arc.packMove" AndAlso id(tc, "Alt+U") = "arc.unpackHere" AndAlso id(tc, "Alt+F9") = "arc.unpack" AndAlso
                     id(tc, "Alt+F6") = "arc.unpack" AndAlso id(tc, "Shift+Alt+F9") = "arc.test" AndAlso
                     id(nc, "Shift+F1") = "arc.pack" AndAlso id(nc, "Shift+F2") = "arc.unpack" AndAlso
                     {"arc.pack", "arc.packMove", "arc.unpack", "arc.unpackHere", "arc.test"}.All(Function(a) Not registry.Find(a).IsHeld) AndAlso
                     registry.Find("arc.pack7z").IsHeld
        Check("arc:keys-shown", keysOk)

        Dim plan = ArchivePlans.Extract(zip, "sub", {"a.txt", "b.txt"}, Path.Combine(folder, "out"))
        Dim command = JobPlanner.Command(plan, Path.Combine(folder, "job1.items.txt"), CopyWay.Smart)
        Check("arc:extract-inner-one-chain", plan.Steps.Count = 3 AndAlso plan.StopOnError AndAlso command IsNot Nothing AndAlso
              command.Count = 3 AndAlso command(0) = "chain" AndAlso File.Exists(command(2)) AndAlso
              File.ReadAllText(command(2)).Contains("""continueOnError"":false"), If(command Is Nothing, "", String.Join(" ", command)))
        Dim store As New SettingsStore(Path.Combine(folder, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Try
            Dim sink As New RecordingSink() With {.Folder = folder}
            w.JobSink = sink
            w.Runs = New RunStore(Path.Combine(folder, "store"))
            Dim answer As JobAnswer = Nothing
            Dim record = w.SubmitJob(ArchivePlans.Extract(zip, "", {"a.txt", "b.txt"}, Path.Combine(folder, "out")),
                                     New JobChoice() With {.Place = JobPlace.Background}, answer)
            Dim handed = If(sink.Requests.Count = 1, sink.Requests(0).Handed, New List(Of String)())
            Check("arc:extract-two-entries-one-job", record IsNot Nothing AndAlso sink.Requests.Count = 1 AndAlso
                  handed.Take(3).SequenceEqual({"archive", "extract", zip}) AndAlso handed.Contains("--entries-from"), String.Join(" ", handed))
            Dim inside = ActionContext.ForSelection(Path.Combine(zip, "sub"), {New PanelItem("a.txt", 1, DateTime.Now, False)}, Nothing)
            Dim outside = ActionContext.ForSelection(folder, {New PanelItem("a.txt", 1, DateTime.Now, False)}, Nothing)
            Dim refused = {"files.move", "files.delete", "file.rename", "folder.new"}.All(Function(a) w.RefusedInArchive(registry.Find(a), inside))
            Check("arc:f6-f8-refused-inside", refused AndAlso Not w.RefusedInArchive(registry.Find("files.delete"), outside) AndAlso
                  Not w.RefusedInArchive(registry.Find("files.copy"), inside))
        Finally
            w.Close()
        End Try
        File.Delete(zip)
    End Sub

    ' Runs what a job would hand to FileDO; answers the exit code (-1 = no answer).
    Private Function RunJob(exe As String, plan As RunPlan, folder As String) As Integer
        Dim command = JobPlanner.Command(plan, Path.Combine(folder, Guid.NewGuid().ToString("N").Substring(0, 8) & ".items.txt"), CopyWay.Smart)
        Dim code = -1
        Places.RunFileDo(exe, command.Concat({"--json"}), CancellationToken.None, TimeSpan.FromMinutes(2), code)
        Return code
    End Function

    Private Sub CheckWithFileDo(folder As String, exe As String)
        Dim src = Path.Combine(folder, "src")
        Directory.CreateDirectory(Path.Combine(src, "sub"))
        File.WriteAllText(Path.Combine(src, "one.txt"), "one")
        File.WriteAllText(Path.Combine(src, "two.txt"), "two two")
        File.WriteAllText(Path.Combine(src, "sub", "deep.txt"), "deep")
        Dim zip = Path.Combine(folder, "made.zip")
        Dim packed = RunJob(exe, ArchivePlans.Pack({Path.Combine(src, "one.txt"), Path.Combine(src, "two.txt"), Path.Combine(src, "sub")}, zip, False), folder)
        Dim testCode = -1
        Places.RunFileDo(exe, {"archive", "test", zip, "--json", "nohist"}, CancellationToken.None, TimeSpan.FromMinutes(1), testCode)
        Check("arc:alt-p-zip-tests", packed = 0 AndAlso File.Exists(zip) AndAlso testCode = 0, "pack " & packed & ", test " & testCode)
        If Not File.Exists(zip) Then Return

        Dim top = FolderReader.Read(zip, CancellationToken.None)
        Dim inSub = FolderReader.Read(Path.Combine(zip, "sub"), CancellationToken.None)
        Dim names = Function(r As FolderReader.Result) If(r Is Nothing, "", String.Join(",", r.Items.Select(Function(i) i.Name)))
        Check("arc:zip-with-sub-folder-opens", top IsNot Nothing AndAlso top.ErrorCode = 0 AndAlso top.Items(0).IsParent AndAlso
              top.Items.Any(Function(i) i.Name = "sub" AndAlso i.IsFolder) AndAlso top.Items.Any(Function(i) i.Name = "two.txt" AndAlso i.Size = 7) AndAlso
              inSub IsNot Nothing AndAlso inSub.ErrorCode = 0 AndAlso inSub.Items.Any(Function(i) i.Name = "deep.txt"),
              names(top) & " | " & names(inSub))

        Dim out = Path.Combine(folder, "out")
        Directory.CreateDirectory(out)
        Dim two = RunJob(exe, ArchivePlans.Extract(zip, "", {"one.txt", "two.txt"}, out), folder)
        Dim deep = RunJob(exe, ArchivePlans.Extract(zip, "sub", {"deep.txt"}, out), folder)
        Check("arc:entries-extract-to-other-panel", two = 0 AndAlso deep = 0 AndAlso File.ReadAllText(Path.Combine(out, "two.txt")) = "two two" AndAlso
              File.Exists(Path.Combine(out, "one.txt")) AndAlso File.ReadAllText(Path.Combine(out, "deep.txt")) = "deep" AndAlso
              Directory.GetDirectories(out).Length = 0, "codes " & two & "/" & deep & ": " & String.Join(",", Directory.GetFileSystemEntries(out).Select(AddressOf Path.GetFileName)))

        Dim extra = Path.Combine(folder, "added.txt")
        File.WriteAllText(extra, "added")
        Dim added = RunJob(exe, ArchivePlans.Add(zip, "", {extra}), folder)
        Dim addedSub = RunJob(exe, ArchivePlans.Add(zip, "sub", {extra}), folder)
        Dim again = FolderReader.Read(zip, CancellationToken.None)
        Dim againSub = FolderReader.Read(Path.Combine(zip, "sub"), CancellationToken.None)
        Check("arc:added-file-listed-after-refresh", added = 0 AndAlso addedSub = 0 AndAlso again IsNot Nothing AndAlso again.Items.Any(Function(i) i.Name = "added.txt") AndAlso
              againSub IsNot Nothing AndAlso againSub.Items.Any(Function(i) i.Name = "added.txt"), "codes " & added & "/" & addedSub & ": " & names(again))

        Dim unpacked = RunJob(exe, ArchivePlans.Unpack({zip}, folder, True, False), folder)
        Dim named = Path.Combine(folder, "made")
        Check("arc:alt-u-folder-named-after-archive", unpacked = 0 AndAlso File.Exists(Path.Combine(named, "sub", "deep.txt")) AndAlso
              File.Exists(Path.Combine(named, "added.txt")), "code " & unpacked)

        Dim views As New ArchiveViews() With {.Root = Path.Combine(folder, "temp"), .HandOffLimit = TimeSpan.Zero}
        Dim session As String = Nothing
        Dim problem As String = Nothing
        Dim copies = views.CopyOut(Path.Combine(zip, "sub"), {"deep.txt"}, session, problem)
        Dim copied = copies IsNot Nothing AndAlso copies.Count = 1 AndAlso File.ReadAllText(copies(0)) = "deep" AndAlso
                     Path.GetFileName(copies(0)) = "deep.txt"
        Dim viewer = Process.Start(New ProcessStartInfo("cmd.exe", "/c exit") With {.UseShellExecute = False, .CreateNoWindow = True})
        views.Follow(session, viewer)
        Dim watch = Stopwatch.StartNew()
        While Directory.Exists(If(session, "")) AndAlso watch.ElapsedMilliseconds < 5000
            Thread.Sleep(50)
        End While
        Dim afterViewer = Not Directory.Exists(If(session, ""))
        Dim session2 As String = Nothing
        views.CopyOut(zip, {"one.txt"}, session2, problem)
        Dim kept = Directory.Exists(If(session2, ""))
        views.RemoveAll()
        Check("arc:temp-copies-gone", copied AndAlso afterViewer AndAlso kept AndAlso Not Directory.Exists(If(session2, "")) AndAlso views.Sessions.Count = 0,
              "copied " & copied & ", after viewer " & afterViewer & ", kept " & kept & If(problem Is Nothing, "", ", " & problem))

        Dim tested = RunJob(exe, ArchivePlans.Test({zip}), folder)
        Check("arc:alt-shift-f9-tests", tested = 0, "code " & tested)
    End Sub
End Module
