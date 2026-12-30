Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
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
        Check20kForwardParse()
    End Sub

    Private Function OldParseEntries(rows As JsonArray) As List(Of ArchiveEntry)
        Dim list As New List(Of ArchiveEntry)(rows.Count)
        For Each row In rows
            Dim name = row?("path")?.ToString()
            If String.IsNullOrEmpty(name) Then Continue For
            name = name.Replace("\"c, "/"c).TrimStart("/"c)
            Dim isDir = name.EndsWith("/", StringComparison.Ordinal)
            Try
                isDir = isDir OrElse row("dir").GetValue(Of Boolean)()
            Catch
            End Try
            name = name.TrimEnd("/"c)
            If name.Length = 0 Then Continue For
            Dim size As Long = 0
            Try
                size = CLng(row("uncompressedSize").GetValue(Of Double)())
            Catch
            End Try
            Dim modified = DateTime.MinValue
            Dim stamp = row?("modified")?.ToString()
            If Not String.IsNullOrEmpty(stamp) Then
                Dim parsed As DateTimeOffset
                If DateTimeOffset.TryParse(stamp, CultureInfo.InvariantCulture, DateTimeStyles.RoundtripKind, parsed) Then
                    modified = If(parsed.Year <= 1, DateTime.MinValue, parsed.LocalDateTime)
                End If
            End If
            list.Add(New ArchiveEntry() With {.Path = name, .IsFolder = isDir, .Size = size, .Modified = modified})
        Next
        Return list
    End Function

    Private Sub Check20kForwardParse()
        Const count = 20000
        Dim sb As New StringBuilder(count * 128)
        sb.AppendLine("non-json preamble line")
        sb.Append("{""data"":{""entries"":[")
        For i = 0 To count - 1
            If i > 0 Then sb.Append(","c)
            Dim kind = i Mod 5
            If kind = 0 Then
                sb.Append("{""path"":""/dir").Append(i).Append("\\sub/"" ,""dir"":false,""uncompressedSize"":0,""modified"":""0001-01-01T00:00:00Z""}")
            ElseIf kind = 1 Then
                sb.Append("{""path"":""folder").Append(i).Append(""",""dir"":true,""uncompressedSize"":0,""modified"":""2025-06-15T12:34:56Z""}")
            ElseIf kind = 2 Then
                sb.Append("{""path"":""папка/файл ü ").Append(i).Append(".txt"",""dir"":false,""uncompressedSize"":").Append(CLng(i) * 1024L).Append(",""modified"":""2024-11-02T08:09:10Z""}")
            Else
                sb.Append("{""path"":""a/b/c/file").Append(i).Append(".bin"",""dir"":false,""uncompressedSize"":").Append(i * 17).Append(",""modified"":""2026-01-20T23:59:59Z""}")
            End If
        Next
        sb.Append("]}}")
        Dim payloadText = sb.ToString()
        Dim payloadBytes = Encoding.UTF8.GetBytes(payloadText)

        ' Warm up JIT on a small sample.
        Dim warmBytes = Encoding.UTF8.GetBytes("{""data"":{""entries"":[{""path"":""w.txt"",""dir"":false,""uncompressedSize"":1,""modified"":""2025-01-01T00:00:00Z""}]}}")
        ArchivePlace.ParseAnswerJson(warmBytes)

        Dim sw = Stopwatch.StartNew()
        Dim fast = ArchivePlace.ParseAnswerJson(payloadBytes)
        sw.Stop()
        Dim fastMs = sw.Elapsed.TotalMilliseconds

        Dim oldNode = RunProcess.ParseAnswer(payloadText)
        Dim expected = OldParseEntries(DirectCast(oldNode("data")("entries"), JsonArray))

        Dim mismatches = 0
        Dim firstDiff = ""
        If fast Is Nothing OrElse fast.Count <> expected.Count Then
            mismatches = 1
            firstDiff = $"count fast={If(fast Is Nothing, -1, fast.Count)} exp={expected.Count}"
        Else
            For i = 0 To expected.Count - 1
                Dim a = fast(i)
                Dim b = expected(i)
                If Not String.Equals(a.Path, b.Path, StringComparison.Ordinal) OrElse
                   a.IsFolder <> b.IsFolder OrElse a.Size <> b.Size OrElse a.Modified <> b.Modified Then
                    mismatches += 1
                    If firstDiff.Length = 0 Then
                        firstDiff = $"i={i} fast=({a.Path},{a.IsFolder},{a.Size},{a.Modified:O}) exp=({b.Path},{b.IsFolder},{b.Size},{b.Modified:O})"
                    End If
                End If
            Next
        End If
        Check("arc:20k-forward-parse-speed-and-parity",
              fast IsNot Nothing AndAlso fast.Count = count AndAlso mismatches = 0 AndAlso fastMs <= 60.0,
              String.Format(CultureInfo.InvariantCulture, "count={0} parse={1:0.0}ms mismatches={2}{3}",
                            If(fast Is Nothing, -1, fast.Count), fastMs, mismatches,
                            If(firstDiff.Length = 0, "", " (" & firstDiff & ")")))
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

        ' FILEDO-1988: opening several marked files inside an archive starts one engine process via --entries-from.
        ArchivePlace.ExtractCallCountForTest = 0
        ArchivePlace.LastExtractArgsForTest = Nothing
        Dim multiSession As String = Nothing
        Dim multiProblem As String = Nothing
        Dim multiCopies = views.CopyOut(zip, {"one.txt", "two.txt"}, multiSession, multiProblem)
        Dim topCalls = ArchivePlace.ExtractCallCountForTest
        Dim topArgs = If(ArchivePlace.LastExtractArgsForTest, New String() {})
        Dim topClean = multiSession IsNot Nothing AndAlso
                       Directory.GetFiles(multiSession, ".filedo-entries-*").Length = 0 AndAlso
                       Directory.GetDirectories(multiSession, ".filedo-copy-*").Length = 0
        Dim topOk = multiCopies IsNot Nothing AndAlso multiCopies.Count = 2 AndAlso
                    File.ReadAllText(multiCopies(0)) = "one" AndAlso File.ReadAllText(multiCopies(1)) = "two two" AndAlso
                    topCalls = 1 AndAlso topArgs.Contains("--entries-from") AndAlso topClean

        ArchivePlace.ExtractCallCountForTest = 0
        ArchivePlace.LastExtractArgsForTest = Nothing
        Dim subSession As String = Nothing
        Dim subProblem As String = Nothing
        Dim subCopies = views.CopyOut(Path.Combine(zip, "sub"), {"deep.txt", "added.txt"}, subSession, subProblem)
        Dim subCalls = ArchivePlace.ExtractCallCountForTest
        Dim subArgs = If(ArchivePlace.LastExtractArgsForTest, New String() {})
        Dim subClean = subSession IsNot Nothing AndAlso
                       Directory.GetFiles(subSession, ".filedo-entries-*").Length = 0 AndAlso
                       Directory.GetDirectories(subSession, ".filedo-copy-*").Length = 0
        Dim subOk = subCopies IsNot Nothing AndAlso subCopies.Count = 2 AndAlso
                    File.ReadAllText(subCopies(0)) = "deep" AndAlso File.ReadAllText(subCopies(1)) = "added" AndAlso
                    subCalls = 1 AndAlso subArgs.Contains("--entries-from") AndAlso subClean
        views.RemoveAll()
        Check("arc:f3-multi-file-one-process", topOk AndAlso subOk,
              $"topOk={topOk} topCalls={topCalls} subOk={subOk} subCalls={subCalls}" &
              If(multiProblem Is Nothing, "", " topErr=" & multiProblem) &
              If(subProblem Is Nothing, "", " subErr=" & subProblem))
    End Sub
End Module
