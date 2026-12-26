Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes

' The user commands' part of filedo_commander.exe --selftest (FILEDO-0432): a fake program records the
' arguments it would receive (Windows' own splitter, CommandLineToArgvW) and the list files it would
' read; every placeholder on names with spaces, an apostrophe, an ampersand and non-Latin letters; the
' list files in UTF-8, UTF-16 and the old code page; once per file and once for all; the "?" preview;
' a 300-item list-file command queued as one job; a missing program; run as administrator; a .cmd
' target; a virtual item copied out; the file-kind filter. Run as the exe, it also starts itself as the
' fake program ("--record-args") so a real process receives the arguments. Scratch folder only.
Friend Module SelfTestUserCommands

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    ' Records instead of starting; reads the files named by the arguments as the program would.
    Private NotInheritable Class FakeProgram
        Implements IProgramLauncher
        Public ReadOnly Calls As New List(Of ProcessStartInfo)()
        Public ReadOnly Argv As New List(Of List(Of String))()
        Public ReadOnly Files As New Dictionary(Of String, Byte())(StringComparer.OrdinalIgnoreCase)

        Public Function Start(info As ProcessStartInfo) As Process Implements IProgramLauncher.Start
            Calls.Add(info)
            Dim args = NativeNames.SplitArguments(info.Arguments)
            Argv.Add(args)
            For Each a In args
                If File.Exists(a) Then Files(a) = File.ReadAllBytes(a)
            Next
            Return Nothing
        End Function
    End Class

    Private NotInheritable Class FakeSource
        Implements IVirtualSource
        Public Function Owns(folder As String) As Boolean Implements IVirtualSource.Owns
            Return folder.StartsWith("fake:", StringComparison.OrdinalIgnoreCase)
        End Function

        Public Function CopyOut(folder As String, name As String, target As String) As String Implements IVirtualSource.CopyOut
            Dim p = Path.Combine(target, name)
            File.WriteAllText(p, "virtual-0432 " & name, New UTF8Encoding(False))
            Return p
        End Function
    End Class

    Private _root As String
    Private _f As String
    Private _o As String
    Private _tool As String

    Private ReadOnly Names As String() = {"one two.txt", "it's & me.txt", "Отчёт №5.pdf", "日本 語.txt"}

    Friend Sub Run(scratch As String)
        _root = Path.Combine(scratch, "ucmd-test")
        _f = Path.Combine(_root, "R&D Отдел it's")
        _o = Path.Combine(_root, "other side")
        Dim bin = Path.Combine(_root, "bin")
        For Each d In {_f, _o, bin}
            Directory.CreateDirectory(d)
        Next
        For Each n In Names.Concat({"100% done.txt"})
            File.WriteAllText(Path.Combine(_f, n), n)
        Next
        File.WriteAllText(Path.Combine(_o, "m m.txt"), "m")
        _tool = Path.Combine(bin, "fake tool.exe")
        File.WriteAllBytes(_tool, {})
        Dim savedTemp = CommanderTemp.RootOverride
        CommanderTemp.RootOverride = Path.Combine(_root, "temp")
        Try
            CheckPlaceholders()
            CheckListFiles()
            CheckPerFileAndPreview()
            CheckQueue300(bin)
            CheckRunRules(bin)
            CheckVirtualAndKinds()
            CheckRealProcess()
        Finally
            CommanderTemp.RootOverride = savedTemp
        End Try
    End Sub

    Private Function Scope(Optional cursor As String = "one two.txt") As CommandScope
        Dim s As New CommandScope() With {.Folder = _f, .OtherFolder = _o, .Cursor = cursor, .OtherCursor = "m m.txt"}
        s.Selected.AddRange(Names)
        s.OtherSelected.Add("m m.txt")
        Return s
    End Function

    Private Function Runner(fake As FakeProgram) As UserCommandRunner
        Return New UserCommandRunner() With {.Launcher = fake, .TempRoot = CommanderTemp.Root, .Sources = New List(Of IVirtualSource)()}
    End Function

    Private Function RunWith(parameters As String, Optional scopeOf As CommandScope = Nothing, Optional perFile As Boolean = False) As FakeProgram
        Dim fake As New FakeProgram()
        Dim r = Runner(fake).Run(New UserCommand() With {.Id = "t", .Program = _tool, .Parameters = parameters, .PerFile = perFile}, If(scopeOf, Scope()))
        r.Finished.Wait(5000)
        Return fake
    End Function

    Private Function Same(a As IList(Of String), ParamArray b As String()) As Boolean
        Return a IsNot Nothing AndAlso a.SequenceEqual(b, StringComparer.Ordinal)
    End Function

    Private Function Show(a As IEnumerable(Of String)) As String
        Return "[" & String.Join("|", a) & "]"
    End Function

    Private Sub CheckPlaceholders()
        Dim fs = _f & "\"
        Dim cases As New List(Of Tuple(Of String, String(), CommandScope)) From {
            Tuple.Create("%P%N", {fs & "one two.txt"}, CType(Nothing, CommandScope)),
            Tuple.Create("""%P%N""", {fs & "one two.txt"}, CType(Nothing, CommandScope)),
            Tuple.Create("%P", {fs}, CType(Nothing, CommandScope)),
            Tuple.Create("""%P""", {fs}, CType(Nothing, CommandScope)),
            Tuple.Create("%T%M", {_o & "\m m.txt"}, CType(Nothing, CommandScope)),
            Tuple.Create("%O %E", {"one two", "txt"}, CType(Nothing, CommandScope)),
            Tuple.Create("%O.%E", {"one two.txt"}, CType(Nothing, CommandScope)),
            Tuple.Create("%P%S", Names.Select(Function(n) fs & n).ToArray(), CType(Nothing, CommandScope)),
            Tuple.Create("%S", Names, CType(Nothing, CommandScope)),
            Tuple.Create("%T%R", {_o & "\m m.txt"}, CType(Nothing, CommandScope)),
            Tuple.Create("-x %N --y=%E", {"-x", "one two.txt", "--y=txt"}, CType(Nothing, CommandScope)),
            Tuple.Create("%%N 100%%", {"%N", "100%"}, CType(Nothing, CommandScope)),
            Tuple.Create("/a:%N", {"/a:it's & me.txt"}, Scope("it's & me.txt")),
            Tuple.Create("%P%N", {fs & "Отчёт №5.pdf"}, Scope("Отчёт №5.pdf")),
            Tuple.Create("%O", {"日本 語"}, Scope("日本 語.txt"))
        }
        Dim wrong As New List(Of String)()
        For Each c In cases
            Dim fake = RunWith(c.Item1, c.Item3)
            If fake.Argv.Count <> 1 OrElse Not Same(fake.Argv(0), c.Item2) Then
                wrong.Add(c.Item1 & " -> " & If(fake.Argv.Count = 0, "no run", Show(fake.Argv(0))))
            End If
        Next
        Check("ucmd:placeholders-as-total-commander", wrong.Count = 0, String.Join("; ", wrong))
        Dim noShell = RunWith("%N")
        Check("ucmd:started-directly-not-through-a-shell", noShell.Calls.Count = 1 AndAlso Not noShell.Calls(0).UseShellExecute AndAlso
                                                          String.Equals(noShell.Calls(0).FileName, _tool, StringComparison.OrdinalIgnoreCase) AndAlso
                                                          String.Equals(noShell.Calls(0).WorkingDirectory, _f, StringComparison.OrdinalIgnoreCase))
        Dim shortName = NativeNames.ShortPath(Path.Combine(_f, "one two.txt"))
        Dim lower = RunWith("%n")
        Check("ucmd:lower-case-is-short-name", lower.Argv.Count = 1 AndAlso Same(lower.Argv(0), Path.GetFileName(shortName)), Show(lower.Argv.SelectMany(Function(a) a)))
    End Sub

    Private Function Lines(bytes As Byte(), enc As Encoding) As List(Of String)
        Dim text = enc.GetString(bytes)
        If text.Length > 0 AndAlso text(0) = ChrW(&HFEFF) Then text = text.Substring(1)
        Return text.Split({vbCrLf}, StringSplitOptions.RemoveEmptyEntries).ToList()
    End Function

    Private Sub CheckListFiles()
        Dim fullPaths = Names.Select(Function(n) Path.Combine(_f, n)).ToList()
        Dim utf8 = RunWith("%UL")
        Dim listPath = If(utf8.Argv.Count = 1 AndAlso utf8.Argv(0).Count = 1, utf8.Argv(0)(0), "")
        Dim bytes As Byte() = Nothing
        Dim read = utf8.Files.TryGetValue(listPath, bytes)
        Check("ucmd:list-utf8-full-paths", read AndAlso Not (bytes.Length >= 3 AndAlso bytes(0) = &HEF) AndAlso
                                           Lines(bytes, New UTF8Encoding(False)).SequenceEqual(fullPaths), listPath)
        Check("ucmd:list-in-commander-temp-and-removed", listPath.StartsWith(CommanderTemp.Root, StringComparison.OrdinalIgnoreCase) AndAlso
                                                        Not File.Exists(listPath))
        Dim nameRun = RunWith("%UF")
        Check("ucmd:list-utf8-names", nameRun.Files.Count = 1 AndAlso Lines(nameRun.Files.Values.First(), New UTF8Encoding(False)).SequenceEqual(Names))
        Dim wide = RunWith("%WF")
        Dim wb = If(wide.Files.Count = 1, wide.Files.Values.First(), New Byte() {})
        Check("ucmd:list-utf16-names", wb.Length > 2 AndAlso wb(0) = &HFF AndAlso wb(1) = &HFE AndAlso Lines(wb, Encoding.Unicode).SequenceEqual(Names))
        ' The old code page: a name it holds is written as it is; one it cannot hold, as its short name.
        Dim ansi = NativeNames.EncodingOf(ListCoding.Ansi)
        For Each spec In {"%L", "%F"}
            Dim fake = RunWith(spec)
            Dim got = If(fake.Files.Count = 1, Lines(fake.Files.Values.First(), ansi), New List(Of String)())
            Dim bad As New List(Of String)()
            For i = 0 To Names.Length - 1
                Dim full = Path.Combine(_f, Names(i))
                Dim want = If(spec = "%L", full, Names(i))
                Dim shortFull = NativeNames.ShortPath(full)
                Dim shortWant = If(spec = "%L", shortFull, Path.GetFileName(shortFull))
                Dim ok = i < got.Count AndAlso (If(NativeNames.Fits(ansi, want), got(i) = want,
                                                   got(i) = shortWant OrElse (Not NativeNames.Fits(ansi, shortWant) AndAlso got(i).Contains("?"c))))
                If Not ok Then bad.Add(Names(i) & "=" & If(i < got.Count, got(i), "missing"))
            Next
            Check("ucmd:list-old-code-page " & spec, got.Count = Names.Length AndAlso bad.Count = 0, "cp " & ansi.CodePage & " " & String.Join("; ", bad))
        Next
    End Sub

    Private Sub CheckPerFileAndPreview()
        Dim fs = _f & "\"
        Dim each_ = RunWith("%P%N", perFile:=True)
        Dim wantEach = Names.Select(Function(n) fs & n).ToList()
        Check("ucmd:once-per-file", each_.Argv.Count = Names.Length AndAlso each_.Argv.Select(Function(a) If(a.Count = 1, a(0), "?")).SequenceEqual(wantEach),
              each_.Argv.Count.ToString())
        Dim eachList = RunWith("%S", perFile:=True)
        Check("ucmd:once-per-file-selection-is-the-file", eachList.Argv.Count = Names.Length AndAlso
                                                         eachList.Argv.Select(Function(a) String.Join("|", a)).SequenceEqual(Names))
        Dim all = RunWith("%S")
        Check("ucmd:once-for-all", all.Argv.Count = 1 AndAlso Same(all.Argv(0), Names))

        Dim fake As New FakeProgram()
        Dim shown As String = Nothing
        Dim myRunner = Runner(fake)
        myRunner.Preview = Function(a)
                             shown = a
                             Return "changed.txt ""%N stays"""
                         End Function
        myRunner.Run(New UserCommand() With {.Id = "p", .Program = _tool, .Parameters = "?%N"}, Scope()).Finished.Wait(5000)
        Check("ucmd:preview-changes-what-runs", shown = """one two.txt""" AndAlso fake.Argv.Count = 1 AndAlso Same(fake.Argv(0), "changed.txt", "%N stays"),
              shown & " " & Show(fake.Argv.SelectMany(Function(a) a)))
        Dim none As New FakeProgram()
        Dim stopper = Runner(none)
        stopper.Preview = Function(a) Nothing
        Dim cancelled = stopper.Run(New UserCommand() With {.Id = "p", .Program = _tool, .Parameters = "?%UL"}, Scope())
        cancelled.Finished.Wait(5000)
        Check("ucmd:preview-cancel-runs-nothing", cancelled.Outcome = UserRunOutcome.Cancelled AndAlso none.Calls.Count = 0 AndAlso
                                                  (Not Directory.Exists(CommanderTemp.Root) OrElse
                                                   Not Directory.EnumerateFiles(CommanderTemp.Root, "*", SearchOption.AllDirectories).Any()))
    End Sub

    Private Sub CheckQueue300(bin As String)
        Dim folder = Path.Combine(_root, "three hundred")
        Directory.CreateDirectory(folder)
        Dim s As New CommandScope() With {.Folder = folder, .OtherFolder = _o}
        For i = 1 To 300
            Dim n = "файл " & i.ToString("000", Globalization.CultureInfo.InvariantCulture) & " & co.txt"
            File.WriteAllText(Path.Combine(folder, n), "")
            s.Selected.Add(n)
        Next
        s.Cursor = s.Selected(0)
        Dim fileDo = Path.Combine(bin, "filedo.exe")
        File.WriteAllBytes(fileDo, {})
        Dim sink As New RecordingSink() With {.Folder = _root}
        Dim settle As Action = Nothing
        Dim listLines As New List(Of String)()
        Dim fake As New FakeProgram()
        Dim myRunner = Runner(fake)
        myRunner.SubmitJob = Function(handed, choice, wd, settled)
                               Dim request As New JobRequest() With {.Place = choice.Place, .QueueName = choice.QueueName, .WorkingDir = wd}
                               request.Handed.AddRange(handed)
                               If handed.Count = 3 AndAlso File.Exists(handed(2)) Then listLines.AddRange(File.ReadAllLines(handed(2), Encoding.UTF8))
                               settle = settled
                               Return sink.Submit(request).Accepted
                           End Function
        Dim result = myRunner.Run(New UserCommand() With {.Id = "q", .Program = fileDo, .Parameters = "hash --items-from %UL",
                                                        .RunMode = ButtonRunMode.Queue, .Queue = "USB"}, s)
        Dim req = sink.Requests.FirstOrDefault()
        Dim listFile = If(req IsNot Nothing AndAlso req.Handed.Count = 3, req.Handed(2), "")
        Dim keptWhileQueued = File.Exists(listFile) AndAlso Not result.Finished.IsCompleted
        settle?.Invoke()
        result.Finished.Wait(5000)
        Check("ucmd:queued-300-items-one-job", sink.Requests.Count = 1 AndAlso fake.Calls.Count = 0 AndAlso req.Place = JobPlace.Queue AndAlso
                                               req.QueueName = "USB" AndAlso req.Handed(0) = "hash" AndAlso req.Handed(1) = "--items-from" AndAlso
                                               listLines.SequenceEqual(s.Selected.Select(Function(n) Path.Combine(folder, n))) AndAlso
                                               String.Equals(req.WorkingDir, folder, StringComparison.OrdinalIgnoreCase),
              "requests=" & sink.Requests.Count & " lines=" & listLines.Count)
        Check("ucmd:job-list-kept-until-the-job-ends", keptWhileQueued AndAlso Not File.Exists(listFile))
        ' Background: the same job on the line of its disk.
        Dim sink2 As New RecordingSink()
        Dim runner2 = Runner(New FakeProgram())
        runner2.SubmitJob = Function(handed, choice, wd, settled)
                                Dim request As New JobRequest() With {.Place = choice.Place}
                                request.Handed.AddRange(handed)
                                settled()
                                Return sink2.Submit(request).Accepted
                            End Function
        runner2.Run(New UserCommand() With {.Id = "b", .Program = fileDo, .Parameters = "hash %P%S", .RunMode = ButtonRunMode.Background}, Scope()).Finished.Wait(5000)
        Check("ucmd:background-job", sink2.Requests.Count = 1 AndAlso sink2.Requests(0).Place = JobPlace.Background AndAlso
                                     sink2.Requests(0).Handed.Count = 1 + Names.Length)
    End Sub

    Private Sub CheckRunRules(bin As String)
        Dim fake As New FakeProgram()
        Dim missing = Runner(fake).Run(New UserCommand() With {.Id = "m", .Program = "no-such-program-0432.exe", .Parameters = "%N"}, Scope())
        Dim text = String.Format(CommanderText.T(missing.MessageKey, "en"), missing.MessageValue)
        Check("ucmd:missing-program-named", missing.Outcome = UserRunOutcome.Missing AndAlso fake.Calls.Count = 0 AndAlso
                                            text.Contains("no-such-program-0432.exe") AndAlso
                                            SharedPrefs.Languages.All(Function(l) CommanderText.T("ucmd.missing", l) <> "ucmd.missing"), text)
        Dim admin As New FakeProgram()
        Runner(admin).Run(New UserCommand() With {.Id = "a", .Program = _tool, .Parameters = "%N", .RunAsAdmin = True}, Scope()).Finished.Wait(5000)
        Check("ucmd:run-as-administrator-asks-at-run", admin.Calls.Count = 1 AndAlso admin.Calls(0).Verb = "runas" AndAlso admin.Calls(0).UseShellExecute)
        Dim batch = Path.Combine(bin, "tool.cmd")
        File.WriteAllText(batch, "@echo off")
        Dim cmdFake As New FakeProgram()
        Runner(cmdFake).Run(New UserCommand() With {.Id = "c", .Program = batch, .Parameters = "%N x"}, Scope("it's & me.txt")).Finished.Wait(5000)
        Check("ucmd:cmd-target-quotes-its-specials", cmdFake.Calls.Count = 1 AndAlso cmdFake.Calls(0).Arguments = """it's & me.txt"" x",
              If(cmdFake.Calls.Count = 1, cmdFake.Calls(0).Arguments, ""))
        Dim pct As New FakeProgram()
        Dim refused = Runner(pct).Run(New UserCommand() With {.Id = "c", .Program = batch, .Parameters = "%N"}, Scope("100% done.txt"))
        Check("ucmd:cmd-target-refuses-percent", refused.Outcome = UserRunOutcome.Refused AndAlso refused.MessageKey = "ucmd.batchPercent" AndAlso pct.Calls.Count = 0)
        Dim big As New CommandScope() With {.Folder = _f, .Cursor = "x"}
        For i = 1 To 400
            big.Selected.Add(New String("n"c, 90) & i.ToString(Globalization.CultureInfo.InvariantCulture))
        Next
        Dim longFake As New FakeProgram()
        Dim tooLong = Runner(longFake).Run(New UserCommand() With {.Id = "l", .Program = _tool, .Parameters = "%P%S"}, big)
        Check("ucmd:too-long-refused", tooLong.Outcome = UserRunOutcome.Refused AndAlso tooLong.MessageKey = "ucmd.tooLong" AndAlso longFake.Calls.Count = 0)
    End Sub

    Private Sub CheckVirtualAndKinds()
        Dim fake As New FakeProgram()
        Dim myRunner = Runner(fake)
        myRunner.Sources = New List(Of IVirtualSource) From {New FakeSource()}
        Dim s As New CommandScope() With {.Folder = "fake:\phone\DCIM", .OtherFolder = _o, .Cursor = "photo 1 & Ю.jpg"}
        s.Selected.Add("photo 1 & Ю.jpg")
        Dim r = myRunner.Run(New UserCommand() With {.Id = "v", .Program = _tool, .Parameters = "%P%N"}, s)
        r.Finished.Wait(5000)
        Dim copy = If(fake.Argv.Count = 1 AndAlso fake.Argv(0).Count = 1, fake.Argv(0)(0), "")
        Dim content As Byte() = Nothing
        Check("ucmd:virtual-item-copied-out-then-removed", fake.Files.TryGetValue(copy, content) AndAlso
                                                          Encoding.UTF8.GetString(content) = "virtual-0432 photo 1 & Ю.jpg" AndAlso
                                                          copy.StartsWith(CommanderTemp.Root, StringComparison.OrdinalIgnoreCase) AndAlso Not File.Exists(copy), copy)
        Dim pdfOnly As New UserCommand() With {.Id = "k", .Program = _tool, .FileKinds = "pdf, *.djvu"}
        Dim one = Function(n As String, isFolder As Boolean)
                      Dim sc As New CommandScope() With {.Folder = _f}
                      sc.Selected.Add(n)
                      If isFolder Then sc.SelectedFolders.Add(n)
                      Return sc
                  End Function
        Check("ucmd:file-kind-filter", UserCommandRunner.Fits(pdfOnly, one("Отчёт №5.pdf", False)) AndAlso UserCommandRunner.Fits(pdfOnly, one("b.DJVU", False)) AndAlso
                                       Not UserCommandRunner.Fits(pdfOnly, one("one two.txt", False)) AndAlso Not UserCommandRunner.Fits(pdfOnly, one("x.pdf", True)) AndAlso
                                       UserCommandRunner.Fits(New UserCommand() With {.Program = _tool}, one("dir", True)))
        Dim helpers = HelperPrograms.Found(Function(exe, places) "C:\Fake\" & exe)
        Dim sumatra = helpers.FirstOrDefault(Function(h) h.Id = "helper.sumatra")
        Check("ucmd:helper-programs-hang-on-with-kinds", helpers.Count = HelperPrograms.Ids.Count() AndAlso sumatra IsNot Nothing AndAlso
                                                         UserCommandRunner.Fits(sumatra, one("a.pdf", False)) AndAlso Not UserCommandRunner.Fits(sumatra, one("a.txt", False)) AndAlso
                                                         helpers.All(Function(h) SharedPrefs.Languages.All(Function(l) h.DisplayName(l) <> h.Id)))
        ' The two new fields travel through the user-command file.
        Dim folder = Path.Combine(_root, "settings")
        Dim library As New BarLibrary(folder)
        library.UserCommands.Add(New UserCommand() With {.Id = "per", .Name = "По одному", .Program = _tool, .Parameters = "?%P%N", .PerFile = True, .FileKinds = "pdf djvu"})
        Dim saved = library.SaveUserCommands()
        Dim again As New BarLibrary(folder)
        again.Load()
        Dim back = again.FindCommand("per")
        Check("ucmd:per-file-and-kinds-round-trip", saved Is Nothing AndAlso back IsNot Nothing AndAlso back.PerFile AndAlso back.FileKinds = "pdf djvu" AndAlso
                                                    back.Parameters = "?%P%N")
        Check("ucmd:user-menu-not-held", Not ActionRegistry.Create().Find("menu.user").IsHeld)
    End Sub

    ' As the exe: Commander starts itself as the fake program, so a real process reads the arguments.
    Private Sub CheckRealProcess()
        Dim exe = Environment.ProcessPath
        If Not String.Equals(Path.GetFileName(If(exe, "")), "filedo_commander.exe", StringComparison.OrdinalIgnoreCase) Then Return
        Dim record = Path.Combine(_root, "recorded.json")
        Dim myRunner As New UserCommandRunner() With {.TempRoot = CommanderTemp.Root, .Sources = New List(Of IVirtualSource)()}
        Dim r = myRunner.Run(New UserCommand() With {.Id = "real", .Program = exe, .Parameters = "--record-args """ & record & """ %P%S %UL"}, Scope())
        Dim ended = r.Finished.Wait(10000)
        Dim args As New List(Of String)()
        Dim listText = ""
        Try
            Dim node = JsonNode.Parse(File.ReadAllText(record, Encoding.UTF8))
            args.AddRange(node("args").AsArray().Select(Function(n) CStr(n)))
            listText = If(CStr(node("list")), "")
        Catch
        End Try
        Dim want = Names.Select(Function(n) Path.Combine(_f, n)).ToList()
        Check("ucmd:real-process-receives-the-arguments", ended AndAlso args.Count = want.Count + 1 AndAlso args.Take(want.Count).SequenceEqual(want) AndAlso
                                                          listText = String.Join(vbCrLf, want) & vbCrLf AndAlso Not File.Exists(args.LastOrDefault()),
              Show(args))
    End Sub

    ' filedo_commander.exe --record-args <file> <args..>: the fake program of the self-test. It writes the
    ' arguments it received and the text of the last one when that is a file.
    Friend Function RecordArgs(args As String()) As Integer
        Dim list As New JsonArray()
        For Each a In args.Skip(2)
            list.Add(JsonValue.Create(a))
        Next
        Dim root As New JsonObject() From {{"args", list}}
        Dim last = args.Skip(2).LastOrDefault()
        If last IsNot Nothing AndAlso File.Exists(last) Then root("list") = File.ReadAllText(last, New UTF8Encoding(False))
        File.WriteAllText(args(1), root.ToJsonString(), New UTF8Encoding(False))
        Return 0
    End Function
End Module
