Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Threading

' 7-Zip's route and FMS_Win's fallback in filedo_commander.exe --selftest (FILEDO-0445). The fake 7-Zip
' is this program with "--fake-7z <folder>": it writes each call's arguments and list file into the
' folder, answers the recorded listing, makes the files an extraction or a pack would, and hangs when
' the folder holds "hang". Where real 7-Zip would ask for a password ("a -p", "t" without "-p")
' it reads one UTF-8 line from stdin into stdin.txt, and fails without it. No installed 7-Zip and no installed FMS_Win is used.
Friend Module SelfTestSevenZip

    Friend Const FakeSwitch As String = "--fake-7z"

    Private ReadOnly Utf8 As New UTF8Encoding(False)

    ' The program that plays 7-Zip and what goes before its switch; Nothing = this program (a harness that
    ' runs this module outside filedo_commander.exe names it).
    Friend Property FakeProgram As String
    Friend Property FakeLeading As String() = {}

    Friend Function Fake(args As String()) As Integer
        Dim folder = args(1)
        Dim real = args.Skip(2).ToList()
        Dim say = Sub(text As String)
                      Using output = Console.OpenStandardOutput()
                          Dim bytes = Utf8.GetBytes(text)
                          output.Write(bytes, 0, bytes.Length)
                      End Using
                  End Sub
        If real.Count = 0 Then
            say("7-Zip 99.00 (fake) : the self-test's" & vbLf)
            Return 0
        End If
        Dim listed = real.FirstOrDefault(Function(a) a.StartsWith("@", StringComparison.Ordinal))
        Dim names = If(listed Is Nothing, New String() {}, File.ReadAllLines(listed.Substring(1), Utf8))
        File.AppendAllText(Path.Combine(folder, "calls.txt"),
                           String.Join("|", real.Where(Function(a) a IsNot listed)) & "|names=" & String.Join(";", names) & vbLf, Utf8)
        If File.Exists(Path.Combine(folder, "hang")) Then
            Thread.Sleep(30000)
            Return 2
        End If
        If File.Exists(Path.Combine(folder, "warn")) Then Return 1
        If (real(0) = "a" AndAlso real.Contains("-p")) OrElse (real(0) = "t" AndAlso Not real.Contains("-p")) Then
            Using input As New StreamReader(Console.OpenStandardInput(), Utf8)
                Dim password = input.ReadLine()
                If String.IsNullOrEmpty(password) Then Return 2
                File.AppendAllText(Path.Combine(folder, "stdin.txt"), real(0) & "|" & password & vbLf, Utf8)
            End Using
        End If
        Select Case real(0)
            Case "l"
                say(File.ReadAllText(Path.Combine(folder, "listing.txt"), Utf8))
            Case "t"
                If File.Exists(Path.Combine(folder, "fail-test")) Then Return 2
            Case "x"
                Dim target = real.First(Function(a) a.StartsWith("-o", StringComparison.Ordinal)).Substring(2)
                For Each name In If(names.Length = 0, {"whole.txt"}, names)
                    Dim made = Path.Combine(target, name)
                    Directory.CreateDirectory(Path.GetDirectoryName(made))
                    File.WriteAllText(made, "x")
                Next
            Case "a"
                Dim target = real.Last(Function(a) Not a.StartsWith("-", StringComparison.Ordinal) AndAlso a IsNot listed)
                If File.Exists(Path.Combine(folder, "fail-pack")) Then
                    File.WriteAllText(target, "partial")
                    Return 2
                End If
                If File.Exists(Path.Combine(folder, "race-clash")) Then
                    File.WriteAllText(Path.Combine(folder, Path.GetFileName(target)), "other-writer")
                End If
                If real.Any(Function(a) a.StartsWith("-v", StringComparison.Ordinal)) Then
                    File.WriteAllText(target & ".001", "part1")
                    File.WriteAllText(target & ".002", "part2")
                Else
                    File.WriteAllText(target, "packed")
                End If
        End Select
        Return 0
    End Function

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        Dim folder = Path.Combine(root, "seven zip")
        Directory.CreateDirectory(folder)
        ArchivePlans.ListFolder = Path.Combine(folder, "lists")
        Dim listLimit = SevenZip.ListLimit
        Dim jobLimit = SevenZip.JobLimit
        Try
            Rows(folder)
        Finally
            SevenZip.ListLimit = listLimit
            SevenZip.JobLimit = jobLimit
            SevenZip.Use(Nothing)
        End Try
    End Sub

    Private Sub Rows(folder As String)
        Dim zipChoice = ArchivePackRoutes.Resolve(New ArchivePackOptions() With {.Format = "zip"}, False)
        Dim zipCompression = ArchivePackRoutes.Resolve(New ArchivePackOptions() With {.Format = "zip", .Compression = 9}, True)
        Dim zipPassword = ArchivePackRoutes.Resolve(New ArchivePackOptions() With {.Format = "zip", .Password = "private"}, True)
        Dim zipVolumes = ArchivePackRoutes.Resolve(New ArchivePackOptions() With {.Format = "zip", .VolumeBytes = 1048576}, True)
        Dim sevenMissing = ArchivePackRoutes.Resolve(New ArchivePackOptions() With {.Format = "7z"}, False)
        Dim sevenReady = ArchivePackRoutes.Resolve(New ArchivePackOptions() With {.Format = "7z", .Password = "private", .VolumeBytes = 1048576}, True)
        Dim zipDefaults = ArchivePackRoutes.Resolve(New ArchivePackOptions() With {.Format = "zip", .Compression = -1}, False)
        Dim volumeOnlyZip = ArchivePackRoutes.Resolve(New ArchivePackOptions() With {.Format = "zip", .VolumeBytes = 1048576}, True)
        Check("pack-route:zip-without-7zip", zipChoice.Accepted AndAlso zipChoice.Route = ArchivePackRoute.FileDoZip)
        Check("pack-route:reject-zip-compression", Not zipCompression.Accepted AndAlso zipCompression.Reason <> "")
        Check("pack-route:reject-zip-password", Not zipPassword.Accepted AndAlso zipPassword.Reason <> "")
        Check("pack-route:reject-zip-volumes", Not zipVolumes.Accepted AndAlso zipVolumes.Reason <> "")
        Check("pack-route:reject-missing-7zip", Not sevenMissing.Accepted AndAlso sevenMissing.Reason = "7zip-unavailable")
        Check("pack-route:7z-options", sevenReady.Accepted AndAlso sevenReady.Route = ArchivePackRoute.SevenZip)
        Check("pack-dialog:zip-default-is-accepted", zipDefaults.Accepted AndAlso zipDefaults.Route = ArchivePackRoute.FileDoZip)
        Check("pack-dialog:zip-volume-refused", Not volumeOnlyZip.Accepted)
        Check("pack-dialog:seven-zip-not-offered-without-tool", Not sevenMissing.Accepted AndAlso sevenMissing.Reason = "7zip-unavailable")
        Dim privateArgs = SevenZip.PackArgs(New ArchivePackOptions() With {.Format = "7z", .Compression = 7,
                                                                           .Password = "must-not-appear", .VolumeBytes = 1048576},
                                             "out.7z", "files.txt")
        Check("pack-route:password-not-in-arguments", privateArgs.Contains("-p") AndAlso
              Not privateArgs.Any(Function(a) a.Contains("must-not-appear", StringComparison.Ordinal)) AndAlso
              privateArgs.Contains("-v1048576b") AndAlso privateArgs.Contains("-mx=7"), String.Join("|", privateArgs))

        Dim extOk = ArchivePackDialog.SwitchExtension("C:\tmp\a.zip", "7z") = "C:\tmp\a.7z" AndAlso
                    ArchivePackDialog.SwitchExtension("C:\tmp\a.7z", "zip") = "C:\tmp\a.zip" AndAlso
                    ArchivePackDialog.SwitchExtension("C:\tmp\a.custom", "7z") = "C:\tmp\a.custom"
        Check("pack-dialog:extension-switch", extOk)

        Dim validatedOpts As ArchivePackOptions = Nothing
        Dim validatedKey = ""
        Dim bgChoice As New JobChoice() With {.Place = JobPlace.Background}
        Dim startChoice As New JobChoice() With {.Place = JobPlace.Start}
        Dim queueChoice As New JobChoice() With {.Place = JobPlace.Queue, .QueueName = "USB"}
        Dim validateOk = ArchivePackDialog.ValidateSubmission("C:\tmp\a.zip", "zip", -1, "", "", bgChoice, False, validatedOpts, validatedKey) AndAlso
                         ArchivePackDialog.ValidateSubmission("C:\tmp\a.zip", "zip", -1, "", "", startChoice, False, validatedOpts, validatedKey) AndAlso
                         ArchivePackDialog.ValidateSubmission("C:\tmp\a.zip", "zip", -1, "", "", queueChoice, False, validatedOpts, validatedKey) AndAlso
                         ArchivePackDialog.ValidateSubmission("C:\tmp\a.7z", "7z", 5, "10", "pw", bgChoice, True, validatedOpts, validatedKey) AndAlso
                         validatedOpts IsNot Nothing AndAlso validatedOpts.VolumeBytes = 10L * 1048576L AndAlso
                         ArchivePackDialog.ValidateSubmission("C:\tmp\a.7z", "7z", 5, "", "", startChoice, True, validatedOpts, validatedKey) AndAlso
                         Not ArchivePackDialog.ValidateSubmission("C:\tmp\a.7z", "7z", 5, "", "", queueChoice, True, validatedOpts, validatedKey) AndAlso validatedKey = "arc.pack.noQueue" AndAlso
                         Not ArchivePackDialog.ValidateSubmission("C:\tmp\a.7z", "7z", 5, "", "", bgChoice, False, validatedOpts, validatedKey) AndAlso validatedKey = "arc.pack.unavailable" AndAlso
                         Not ArchivePackDialog.ValidateSubmission("C:\tmp\a.zip", "zip", 5, "", "", bgChoice, True, validatedOpts, validatedKey) AndAlso validatedKey = "arc.pack.invalid" AndAlso
                         Not ArchivePackDialog.ValidateSubmission("C:\tmp\a.zip", "zip", -1, "", "pw", bgChoice, True, validatedOpts, validatedKey) AndAlso validatedKey = "arc.pack.invalid" AndAlso
                         Not ArchivePackDialog.ValidateSubmission("C:\tmp\a.zip", "zip", -1, "1", "", bgChoice, True, validatedOpts, validatedKey) AndAlso validatedKey = "arc.pack.invalid" AndAlso
                         Not ArchivePackDialog.ValidateSubmission("C:\tmp\a.7z", "7z", 5, "0", "", bgChoice, True, validatedOpts, validatedKey) AndAlso validatedKey = "arc.pack.invalid" AndAlso
                         Not ArchivePackDialog.ValidateSubmission("C:\tmp\a.7z", "7z", 5, "99999999999999999999", "", bgChoice, True, validatedOpts, validatedKey) AndAlso validatedKey = "arc.pack.invalid" AndAlso
                         Not ArchivePackDialog.ValidateSubmission("   ", "zip", -1, "", "", bgChoice, True, validatedOpts, validatedKey) AndAlso validatedKey = "arc.pack.emptyDestination"
        Check("pack-dialog:validate-options-and-refusals", validateOk, validatedKey)

        ' FILEDO-1080: the settings only 7-Zip has show with its format alone; the tick follows the command.
        Dim grey = Function(name As String) CType(Brushes.Gray, Brush)
        Dim packForm = ArchivePackDialog.Build(Nothing, "a.txt", "C:\tmp\a.zip", False, {"USB"}, "en", grey, True)
        Dim hiddenForZip = packForm.SevenZipOnly.Count = 6 AndAlso packForm.SevenZipOnly.All(Function(p) p.Visibility = Visibility.Collapsed)
        packForm.Format.SelectedIndex = 1
        Dim shownForSeven = packForm.SevenZipOnly.All(Function(p) p.Visibility = Visibility.Visible) AndAlso packForm.Destination.Text = "C:\tmp\a.7z"
        Dim moveForm = ArchivePackDialog.Build(Nothing, "a.txt", "C:\tmp\a.zip", True, {"USB"}, "en", grey, False)
        Check("pack-dialog:only-what-applies", hiddenForZip AndAlso shownForSeven AndAlso moveForm.Format.Parent Is Nothing AndAlso
              Not packForm.DeleteSources.IsChecked.GetValueOrDefault() AndAlso moveForm.DeleteSources.IsChecked.GetValueOrDefault(),
              hiddenForZip & " " & shownForSeven)
        packForm.Window.Close()
        moveForm.Window.Close()

        Dim self = If(FakeProgram, Environment.ProcessPath)
        SevenZip.Use(self, FakeLeading.Concat({"--record-args", Path.Combine(folder, "not-7zip.json")}).ToArray())
        Check("7z:other-program-not-taken", SevenZip.Found Is Nothing)
        SevenZip.Use(self, FakeLeading.Concat({FakeSwitch, folder}).ToArray())
        Check("7z:copy-confirmed", SevenZip.Found IsNot Nothing AndAlso SevenZip.Found.Version = "99.00" AndAlso SevenZip.Found.Path = self)

        Dim calls = Path.Combine(folder, "calls.txt")
        Dim lastCall = Function() If(File.Exists(calls), File.ReadAllLines(calls, Utf8).LastOrDefault(), "")
        File.WriteAllText(Path.Combine(folder, "listing.txt"), String.Join(vbCrLf, {
            "7-Zip 99.00 (fake)", "", "Listing archive: x", "", "--", "Path = x", "Type = 7z", "", "----------",
            "Path = папка с пробелом", "Size = 0", "Modified = 2026-01-02 03:04:05.1234567", "Attributes = D", "",
            "Path = папка с пробелом\файл ü.txt", "Folder = -", "Size = 12", "Modified = 2026-01-02 03:04:05", "",
            "Path = ..\outside.txt", "Size = 1", "",
            "Path = top file.txt", "Size = 3", ""}), Utf8)
        Dim archive = Path.Combine(folder, "Архив тест.7z")
        File.WriteAllText(archive, "read by the fake")
        Dim top = FolderReader.Read(archive, CancellationToken.None)
        Dim listCall = lastCall()
        Dim inner = FolderReader.Read(Path.Combine(archive, "папка с пробелом"), CancellationToken.None)
        Dim names = Function(r As FolderReader.Result) If(r Is Nothing, "", String.Join(",", r.Items.Select(Function(i) i.Name)))
        Check("7z:listing-becomes-entries", top IsNot Nothing AndAlso top.ErrorCode = 0 AndAlso top.Items.Count = 3 AndAlso
              top.Items.Any(Function(i) i.IsFolder AndAlso i.Name = "папка с пробелом") AndAlso
              inner IsNot Nothing AndAlso inner.Items.Any(Function(i) i.Name = "файл ü.txt" AndAlso i.Size = 12),
              names(top) & " | " & names(inner))
        Check("7z:list-arguments", listCall = "l|-slt|-sccUTF-8|-p|--|" & archive & "|names=", listCall)

        Dim target = Path.Combine(folder, "copy out")
        Directory.CreateDirectory(target)
        Dim copied = ArchivePlace.Current.CopyOut(Path.Combine(archive, "папка с пробелом"), "файл ü.txt", target)
        Dim extractCall = lastCall()
        Check("7z:temporary-copy", File.Exists(copied) AndAlso Path.GetDirectoryName(copied) = target AndAlso
              extractCall.StartsWith("x|-y|", StringComparison.Ordinal) AndAlso extractCall.Contains("|-spd|-p|-o") AndAlso
              extractCall.EndsWith("|" & archive & "|names=папка с пробелом\файл ü.txt", StringComparison.Ordinal) AndAlso
              Directory.GetDirectories(target).Length = 0, extractCall)

        Dim w As New CommanderWindow(New SettingsStore(Path.Combine(folder, "settings"), "SELFTEST-PC"))
        Try
            Dim sink As New RecordingSink() With {.Folder = folder}
            w.JobSink = sink
            w.Runs = New RunStore(Path.Combine(folder, "store"))
            w.Feed = New JobFeed(Path.Combine(folder, "cards"))
            w.SevenZipInline = True
            w.RefreshArchiveKinds()
            Dim handed = Function() If(sink.Requests.Count = 0, "", String.Join(" ", sink.Requests.Last().Handed))
            Dim lastJob = Function() w.StripLines.OrderByDescending(Function(j) j.FinishedAt.GetValueOrDefault()).FirstOrDefault()

            w.ExtractSevenZip(archive, "", New List(Of String) From {"top file.txt"}, target)
            Check("7z:f5-out-then-filedo-moves", lastCall().StartsWith("x|", StringComparison.Ordinal) AndAlso
                  lastCall().EndsWith("names=top file.txt", StringComparison.Ordinal) AndAlso handed().StartsWith("chain --file ", StringComparison.Ordinal),
                  lastCall() & " / " & handed())

            w.TestSevenZip(New List(Of String) From {archive})
            Check("7z:test-arguments", lastCall() = "t|-bso0|-bsp0|-sccUTF-8|-p|--|" & archive & "|names=", lastCall())

            Dim source = Path.Combine(folder, "big folder")
            Directory.CreateDirectory(source)
            Dim noStagingLeft = Function() Directory.GetDirectories(folder, ".filedo-pack-*").Length = 0
            Dim packed = Path.Combine(folder, "packed.7z")
            sink.Requests.Clear()
            w.PackSevenZip(New List(Of String) From {source}, packed, False)
            Check("7z:pack-highest-level", File.Exists(packed) AndAlso sink.Requests.Count = 0 AndAlso noStagingLeft() AndAlso
                  lastCall().StartsWith("a|-t7z|-mx=9|-y|-bso0|-bsp0|-sccUTF-8|-scsUTF-8|-spd|", StringComparison.Ordinal) AndAlso
                  lastCall().Contains("\packed.7z|names=" & source, StringComparison.Ordinal), lastCall())
            w.PackSevenZip(New List(Of String) From {source}, Path.Combine(folder, "moved.7z"), True)
            Check("7z:pack-move-tests-then-recycles", lastCall().StartsWith("t|", StringComparison.Ordinal) AndAlso sink.Requests.Count = 1 AndAlso noStagingLeft() AndAlso
                  handed().StartsWith("delete --items-from ", StringComparison.Ordinal) AndAlso Not handed().Contains("--permanent"), handed())
            ' FILEDO-0686: fail or cancel cannot leave an output that looks like a finished archive.
            File.AppendAllText(Path.Combine(folder, "calls.txt"), "", Utf8)
            File.WriteAllText(Path.Combine(folder, "warn"), "")
            Dim warningArchive = Path.Combine(folder, "warning.7z")
            w.PackSevenZip(New List(Of String) From {source}, warningArchive, False)
            Dim warningJob = lastJob()
            Check("pack-dialog:warning-removes-output", Not File.Exists(warningArchive) AndAlso noStagingLeft() AndAlso
                  warningJob IsNot Nothing AndAlso warningJob.Verdict = "Failed")
            File.Delete(Path.Combine(folder, "warn"))

            File.WriteAllText(Path.Combine(folder, "fail-pack"), "")
            Dim failPackArchive = Path.Combine(folder, "fail-pack.7z")
            w.PackSevenZip(New List(Of String) From {source}, failPackArchive, False)
            Dim failPackJob = lastJob()
            Check("pack-dialog:error-removes-output", Not File.Exists(failPackArchive) AndAlso noStagingLeft() AndAlso
                  failPackJob IsNot Nothing AndAlso failPackJob.Verdict = "Failed")
            File.Delete(Path.Combine(folder, "fail-pack"))

            sink.Requests.Clear()
            File.WriteAllText(Path.Combine(folder, "fail-test"), "")
            Dim failTestArchive = Path.Combine(folder, "fail-test.7z")
            w.PackSevenZip(New List(Of String) From {source}, failTestArchive, True)
            Dim failTestJob = lastJob()
            Check("pack-dialog:test-failure-removes-output", Not File.Exists(failTestArchive) AndAlso noStagingLeft() AndAlso
                  sink.Requests.Count = 0 AndAlso failTestJob IsNot Nothing AndAlso failTestJob.Verdict = "Failed")
            File.Delete(Path.Combine(folder, "fail-test"))

            sink.Requests.Clear()
            Dim splitArchive = Path.Combine(folder, "split.7z")
            w.PackSevenZip(New List(Of String) From {source}, splitArchive, True,
                           New ArchivePackOptions() With {.Format = "7z", .Compression = 5, .VolumeBytes = 1048576L})
            Check("pack-dialog:split-volumes-move", File.Exists(splitArchive & ".001") AndAlso File.Exists(splitArchive & ".002") AndAlso
                  noStagingLeft() AndAlso lastCall().StartsWith("t|", StringComparison.Ordinal) AndAlso
                  lastCall().Contains("split.7z.001", StringComparison.Ordinal) AndAlso sink.Requests.Count = 1 AndAlso
                  handed().StartsWith("delete --items-from ", StringComparison.Ordinal), lastCall())

            File.WriteAllText(Path.Combine(folder, "race-clash"), "")
            Dim raceArchive = Path.Combine(folder, "race.7z")
            w.PackSevenZip(New List(Of String) From {source}, raceArchive, False)
            Dim raceJob = lastJob()
            Check("pack-dialog:race-preserves-other-writer", File.Exists(raceArchive) AndAlso File.ReadAllText(raceArchive) = "other-writer" AndAlso
                  noStagingLeft() AndAlso raceJob IsNot Nothing AndAlso raceJob.Verdict = "Failed")
            File.Delete(Path.Combine(folder, "race-clash"))

            Dim secretPack = Path.Combine(folder, "secret.7z")
            w.PackSevenZip(New List(Of String) From {source}, secretPack, False,
                           New ArchivePackOptions() With {.Format = "7z", .Compression = 7, .Password = "must-not-appear"})
            Dim secretCall = lastCall()
            Dim secretJob = lastJob()
            Dim secretLeaked = secretCall.Contains("must-not-appear", StringComparison.Ordinal) OrElse
                               (secretJob IsNot Nothing AndAlso
                                (If(secretJob.Describe, "").Contains("must-not-appear", StringComparison.Ordinal) OrElse
                                 secretJob.Args.Any(Function(a) a.Contains("must-not-appear", StringComparison.Ordinal)) OrElse
                                 secretJob.Problems.Any(Function(p) p.Contains("must-not-appear", StringComparison.Ordinal)) OrElse
                                 w.StripLineText(secretJob).Contains("must-not-appear", StringComparison.Ordinal)))
            Check("pack-route:password-redacted-in-job", File.Exists(secretPack) AndAlso noStagingLeft() AndAlso
                  secretCall.Contains("|-p|", StringComparison.Ordinal) AndAlso Not secretLeaked, secretCall)

            ' FILEDO-0965: the password reaches both the pack and the test before a move, over stdin only.
            sink.Requests.Clear()
            Dim stdinLog = Path.Combine(folder, "stdin.txt")
            File.Delete(stdinLog)
            Dim movedSecret = Path.Combine(folder, "secret-moved.7z")
            Const secretWord As String = "пароль ü"
            w.PackSevenZip(New List(Of String) From {source}, movedSecret, True,
                           New ArchivePackOptions() With {.Format = "7z", .Compression = 5, .Password = secretWord})
            Dim heard = If(File.Exists(stdinLog), String.Join(";", File.ReadAllLines(stdinLog, Utf8)), "")
            Check("pack-route:password-over-stdin-for-pack-and-test", File.Exists(movedSecret) AndAlso noStagingLeft() AndAlso
                  heard = "a|" & secretWord & ";t|" & secretWord AndAlso sink.Requests.Count = 1 AndAlso
                  lastCall().StartsWith("t|", StringComparison.Ordinal) AndAlso Not lastCall().Contains("|-p|", StringComparison.Ordinal) AndAlso
                  Not File.ReadAllText(calls, Utf8).Contains(secretWord, StringComparison.Ordinal), heard & " / " & lastCall())

            Dim rar = Path.Combine(folder, "old.rar")
            File.WriteAllText(rar, "read by the fake")
            Check("7z:rar-read-only", Not Places.CanAddTo(rar) AndAlso Places.CanAddTo(archive) AndAlso Places.IsArchiveName("disc.iso"))

            File.WriteAllText(Path.Combine(folder, "hang"), "")
            SevenZip.ListLimit = TimeSpan.FromSeconds(1)
            SevenZip.JobLimit = TimeSpan.FromSeconds(1)
            Dim watch = Stopwatch.StartNew()
            Dim hung = FolderReader.Read(rar, CancellationToken.None)
            Dim hungPack = Path.Combine(folder, "hung.7z")
            w.PackSevenZip(New List(Of String) From {source}, hungPack, False)
            Check("7z:hang-stopped-at-limit", hung IsNot Nothing AndAlso hung.ErrorCode = ArchivePlace.Unreadable AndAlso
                  Not File.Exists(hungPack) AndAlso noStagingLeft() AndAlso lastJob() IsNot Nothing AndAlso watch.Elapsed < TimeSpan.FromSeconds(20),
                  watch.ElapsedMilliseconds & " ms")

            sink.Requests.Clear()
            SevenZip.JobLimit = TimeSpan.FromSeconds(10)
            Dim cancelledPack = Path.Combine(folder, "cancelled.7z")
            Dim cancelJob As StripJob = Nothing
            w.SevenZipInline = False
            Try
                w.PackSevenZip(New List(Of String) From {source}, cancelledPack, True)
                cancelJob = w.StripLines.FirstOrDefault(Function(j) j.CardState = "running")
                If cancelJob IsNot Nothing AndAlso cancelJob.Cancel IsNot Nothing Then cancelJob.Cancel.Cancel()
                Dim cancelWatch = Stopwatch.StartNew()
                While cancelJob IsNot Nothing AndAlso cancelJob.CardState <> "done" AndAlso cancelWatch.Elapsed < TimeSpan.FromSeconds(5)
                    Thread.Sleep(25)
                    Dim frame As New System.Windows.Threading.DispatcherFrame()
                    System.Windows.Threading.Dispatcher.CurrentDispatcher.BeginInvoke(
                        System.Windows.Threading.DispatcherPriority.Background,
                        New Action(Sub() frame.Continue = False))
                    System.Windows.Threading.Dispatcher.PushFrame(frame)
                End While
            Finally
                w.SevenZipInline = True
            End Try
            Check("pack-dialog:cancel-removes-output", Not File.Exists(cancelledPack) AndAlso noStagingLeft() AndAlso
                  sink.Requests.Count = 0 AndAlso cancelJob IsNot Nothing AndAlso
                  cancelJob.Verdict = "Stopped" AndAlso cancelJob.ExitCode.GetValueOrDefault() = 1,
                  If(cancelJob Is Nothing, "no job", cancelJob.Verdict & " exit=" & cancelJob.ExitCode.ToString()))

            File.Delete(Path.Combine(folder, "hang"))

            ' Without 7-Zip: FMS_Win when it is there, else a plain file.
            SevenZip.Use(Nothing)
            Dim beforeMissingCalls = If(File.Exists(calls), File.ReadAllLines(calls, Utf8).Length, 0)
            Dim missingSevenPack = Path.Combine(folder, "missing-7z.7z")
            w.PackSevenZip(New List(Of String) From {source}, missingSevenPack, False)
            Check("pack-route:refuse-job-without-7zip", Not File.Exists(missingSevenPack) AndAlso
                  If(File.Exists(calls), File.ReadAllLines(calls, Utf8).Length, 0) = beforeMissingCalls)
            Dim started As New List(Of ProcessStartInfo)()
            w.HandOffStart = Sub(info) started.Add(info)
            Dim item As New PanelItem("Архив тест.7z", 1, DateTime.Now, False)
            Dim selected = ActionContext.ForSelection(folder, {item}, item)
            Check("7z:neither-stays-plain-file", selected.Items.Count = 1 AndAlso Not Places.IsArchiveName(archive) AndAlso Not w.TryOpenArchiveInFms(selected))
            Dim fmsExe = Path.Combine(folder, "FastMediaSorter_LITE.exe")
            File.WriteAllBytes(fmsExe, Array.Empty(Of Byte)())
            Dim fms As New FoundProgram() With {.Program = ProgramFinder.Known().First(Function(p) p.Key = "fms"),
                                                .InUse = New ProgramCopy() With {.Path = fmsExe}}
            fms.Probe.Verbs.Add("open")
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {fms}, Nothing)
            ' Enter is only pressed when the hand-off is there: otherwise it would open the file on this PC.
            Dim action = w.Actions.Find("prog.fms.open")
            If action.CanRun Then w.OpenFiles(selected)
            Check("7z:enter-hands-to-fmswin", started.Count = 1 AndAlso started(0).ArgumentList.SequenceEqual({"open", archive}),
                  "can run " & action.CanRun & ", " & String.Join(" ; ", started.Select(Function(s) String.Join(" ", s.ArgumentList))))
        Finally
            w.Close()
        End Try
    End Sub
End Module
