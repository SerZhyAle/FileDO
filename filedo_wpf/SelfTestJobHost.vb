Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Threading

' The job host of the tray program (FILEDO-0416). The fast rows drive the host with a launcher that starts nothing and
' made-up disks, in a scratch folder under %TEMP%: no file of the person is read or written. The real rows run
' filedo.exe on a scratch folder under %TEMP% (never a data volume) and are slower than the between-release cap, so
' they run with the window program's --selftest only.
Friend Module SelfTestJobHost

    Friend Sub RunChecks(check As Action(Of String, Boolean, String))
        Dim scratch = Path.Combine(Path.GetTempPath(), "FileDO-selftest-jobhost-" & Guid.NewGuid().ToString("N").Substring(0, 8))
        Directory.CreateDirectory(scratch)
        Dim saved = JobHost.Current
        Try
            RunFastChecks(check, scratch)
            If Environment.GetEnvironmentVariable("FILEDO_SELFTEST_JOBHOST_FAST") <> "1" Then RunRealChecks(check, scratch)
        Finally
            JobHost.Current = saved
            Try
                Directory.Delete(scratch, True)
            Catch
            End Try
        End Try
    End Sub

    Private Function FakeHost(scratch As String, started As List(Of String)) As JobHost
        Dim h As New JobHost With {
            .RunsDir = Path.Combine(scratch, "runs"),
            .CardsDir = Path.Combine(scratch, "cards"),
            .DiskOf = Function(p) If(p.StartsWith("E:", StringComparison.OrdinalIgnoreCase), "disk:7", "disk:1"),
            .Launcher = Function(j)
                            started.Add(j.RunId)
                            Return True
                        End Function
        }
        Directory.CreateDirectory(h.RunsDir)
        Return h
    End Function

    Friend Sub RunFastChecks(check As Action(Of String, Boolean, String), scratch As String)
        Dim started As New List(Of String)()
        Dim refusal As String = Nothing

        ' Two Background copies to one disk run one after the other; Start runs a third beside them; a rename on that
        ' disk runs at once.
        Dim h = FakeHost(scratch, started)
        Dim b1 = h.Submit({"copy", "C:\a", "E:\x"}, JobHost.PlaceLine, "", "owner", refusal)
        Dim b2 = h.Submit({"copy", "C:\b", "E:\y"}, JobHost.PlaceLine, "", "owner", refusal)
        Dim s3 = h.Submit({"copy", "C:\c", "E:\z"}, JobHost.PlaceNow, "", "owner", refusal)
        Dim r4 = h.Submit({"move", "E:\x\old.txt", "E:\x\new.txt"}, JobHost.PlaceLine, "", "owner", refusal)
        Dim beside = b1.State = JobHost.StateRunning AndAlso b2.State = JobHost.StateQueued AndAlso
                     s3.State = JobHost.StateRunning AndAlso r4.State = JobHost.StateRunning AndAlso r4.Kind = JobKind.NeverWaits
        ' The line job waits for every writing job on its disk, the Start one too; the rename holds nothing up.
        h.CompleteForTest(b1.RunId, "Passed", 0)
        Dim stillWaits = b2.State = JobHost.StateQueued
        h.CompleteForTest(s3.RunId, "Passed", 0)
        Dim after = b2.State = JobHost.StateRunning
        check("jobhost:line-per-disk", beside AndAlso stillWaits AndAlso after AndAlso b1.Disk = "disk:7",
              $"start={s3.Kind} rename={r4.State}/{r4.Kind} b2 waits for start={stillWaits} then b2={b2.State}")
        Dim reader = h.Submit({"hash", "E:\x"}, JobHost.PlaceLine, "", "owner", refusal)
        check("jobhost:reading-runs-beside", reader.State = JobHost.StateRunning AndAlso reader.Kind = JobKind.Reads, reader.State)

        ' A held queue starts nothing until it is started; then one job at a time.
        h = FakeHost(scratch, started)
        h.HoldQueue("NAS", True)
        Dim q1 = h.Submit({"copy", "C:\a", "\\nas\backup\a"}, JobHost.PlaceQueue, "NAS", "owner", refusal)
        Dim q2 = h.Submit({"copy", "C:\b", "\\nas\backup\b"}, JobHost.PlaceQueue, "NAS", "owner", refusal)
        Dim heldOk = q1.State = JobHost.StateQueued AndAlso q2.State = JobHost.StateQueued
        h.HoldQueue("NAS", False)
        Dim oneAtATime = q1.State = JobHost.StateRunning AndAlso q2.State = JobHost.StateQueued
        h.CompleteForTest(q1.RunId, "Passed", 0)
        check("jobhost:held-queue", heldOk AndAlso oneAtATime AndAlso q2.State = JobHost.StateRunning,
              $"held={heldOk} first={oneAtATime} second={q2.State}")
        Dim other = h.Submit({"copy", "C:\c", "F:\c"}, JobHost.PlaceQueue, "USB", "owner", refusal)
        check("jobhost:queues-side-by-side", other.State = JobHost.StateRunning, other.State)

        ' A `job run` request line lands in its named queue.
        h = FakeHost(scratch, started)
        h.HoldQueue("USB", True)
        JobHost.Current = h
        Dim line = "{""schemaVersion"":1,""command"":""job run"",""args"":[""--place"",""queue"",""--queue"",""USB"",""--origin"",""agent"",""--"",""copy"",""C:\\a"",""E:\\b""],""requestId"":""t1"",""origin"":""cli"",""wait"":""accepted""}"
        Dim req As CommandRequest = Nothing
        Dim readProblem = AppCommands.ReadRequest(line, AppCommands.Manifest(), req)
        Dim answer = If(req Is Nothing, Nothing, AppCommands.RunJob(req))
        Dim landed = answer IsNot Nothing AndAlso answer.Status = "accepted" AndAlso h.Jobs().Count = 1 AndAlso
                     h.Jobs()(0).QueueName = "USB" AndAlso h.Jobs()(0).State = JobHost.StateQueued AndAlso h.Jobs()(0).Origin = "agent" AndAlso
                     answer.Data IsNot Nothing AndAlso CStr(answer.Data("state")) = "queued"
        check("jobhost:job-run-request", readProblem Is Nothing AndAlso landed,
              If(readProblem IsNot Nothing, readProblem.Reason, If(answer Is Nothing, "no answer", answer.ToLine())))
        Dim badLine = line.Replace("""--"",", "")
        Dim badReq As CommandRequest = Nothing
        Dim badRead = AppCommands.ReadRequest(badLine, AppCommands.Manifest(), badReq)
        Dim badAnswer = If(badReq Is Nothing, badRead, AppCommands.RunJob(badReq))
        check("jobhost:job-run-refuses", badAnswer IsNot Nothing AndAlso badAnswer.ExitCode = 10, If(badAnswer Is Nothing, "none", badAnswer.Reason))
        Dim notJob As CommandRequest = Nothing
        AppCommands.ReadRequest(line.Replace("""copy"",""C:\\a"",""E:\\b""", """job"",""list"""), AppCommands.Manifest(), notJob)
        Dim notAnswer = If(notJob Is Nothing, Nothing, AppCommands.RunJob(notJob))
        check("jobhost:not-queueable", notAnswer IsNot Nothing AndAlso notAnswer.Reason = "not-queueable", If(notAnswer Is Nothing, "none", notAnswer.Reason))

        ' Rule 13 reads the class of the handed verb: with the switch off a reading job is let through, a writing one is
        ' refused, whatever --origin says.
        Dim savedSwitch = ShellSettings.AcceptsRestrictedCommands()
        ShellSettings.SetAcceptsRestrictedCommands(False)
        Try
            Dim jr = AppCommands.Manifest().Find("job run")
            Dim readGate = AppCommands.Gate(jr, False, New List(Of String) From {"--origin", "owner", "--", "hash", "E:\x"})
            Dim writeGate = AppCommands.Gate(jr, False, New List(Of String) From {"--origin", "owner", "--", "copy", "C:\a", "E:\b"})
            Dim mayWrite = AppCommands.Gate(jr, False, New List(Of String) From {"--", "compare", "C:\a", "E:\b", "--delete"})
            check("jobhost:job-run-gate", jr IsNot Nothing AndAlso readGate Is Nothing AndAlso writeGate IsNot Nothing AndAlso writeGate.Reason = "switch-off" AndAlso
                                          mayWrite IsNot Nothing AndAlso mayWrite.Reason = "switch-off",
                  $"read={If(readGate Is Nothing, "let through", readGate.Reason)} write={If(writeGate Is Nothing, "let through", writeGate.Reason)} compare={If(mayWrite Is Nothing, "let through", mayWrite.Reason)}")

            ' FILEDO-0417: FileDO's own Commander (beside this program or in the build's commander folder) passes with
            ' --origin owner only; another image, another folder or another origin meets the gate.
            Dim hostDir = Path.Combine(scratch, "dist", "bin")
            Dim owner As New Dictionary(Of String, String) From {{"origin", "owner"}}
            Dim script As New Dictionary(Of String, String) From {{"origin", "script"}}
            Dim besideOk = JobHost.OwnCommanderJob("job run", owner, Path.Combine(hostDir, "filedo_commander.exe"), hostDir)
            Dim buildOk = JobHost.OwnCommanderJob("job run", owner, Path.Combine(scratch, "dist", "commander", "FileDO_Commander.EXE"), hostDir)
            Dim otherOrigin = JobHost.OwnCommanderJob("job run", script, Path.Combine(hostDir, "filedo_commander.exe"), hostDir)
            Dim otherImage = JobHost.OwnCommanderJob("job run", owner, Path.Combine(hostDir, "pwsh.exe"), hostDir)
            Dim otherFolder = JobHost.OwnCommanderJob("job run", owner, Path.Combine(scratch, "elsewhere", "filedo_commander.exe"), hostDir)
            Dim otherVerb = JobHost.OwnCommanderJob("quit", owner, Path.Combine(hostDir, "filedo_commander.exe"), hostDir)
            check("jobhost:job-run-own-commander", besideOk AndAlso buildOk AndAlso Not otherOrigin AndAlso Not otherImage AndAlso Not otherFolder AndAlso
                                                   Not otherVerb AndAlso writeGate IsNot Nothing AndAlso writeGate.Reason = "switch-off",
                  $"beside={besideOk} build={buildOk} script={otherOrigin} image={otherImage} folder={otherFolder} verb={otherVerb}")

            ' FILEDO-0773: MSI/setup installs Commander in its own folder recorded in HKLM\Software\FileDO\CommanderPath
            ' (with trailing backslash). OwnCommander / OwnCommanderJob / TryReadCommanderProgramJob trust that folder
            ' for filedo_commander.exe only, while still refusing wrong exes, subfolders, relative paths, and script origin.
            Dim msiHostDir = Path.Combine(scratch, "Program Files", "FileDO")
            Dim msiCmdDir = Path.Combine(scratch, "Program Files", "FileDO Commander") & Path.DirectorySeparatorChar
            Dim msiCmdExe = Path.Combine(scratch, "Program Files", "FileDO Commander", "filedo_commander.exe")
            Dim customCmdDir = Path.Combine(scratch, "CustomTools", "Commander")
            Dim customCmdExe = Path.Combine(customCmdDir, "filedo_commander.exe")
            Dim msiOk = JobHost.OwnCommanderJob("job run", owner, msiCmdExe, msiHostDir, msiCmdDir) AndAlso
                        JobHost.OwnCommanderJob("job stop", owner, msiCmdExe, msiHostDir, msiCmdDir) AndAlso
                        JobHost.OwnCommanderJob("job start", owner, msiCmdExe, msiHostDir, msiCmdDir) AndAlso
                        JobHost.OwnCommanderJob("job continue", owner, msiCmdExe, msiHostDir, msiCmdDir) AndAlso
                        JobHost.OwnCommanderJob("job move", owner, msiCmdExe, msiHostDir, msiCmdDir) AndAlso
                        JobHost.OwnCommanderJob("job hold", owner, msiCmdExe, msiHostDir, msiCmdDir)
            Dim customOk = JobHost.OwnCommanderJob("job run", owner, customCmdExe, msiHostDir, customCmdDir)
            Dim msiScript = JobHost.OwnCommanderJob("job run", script, msiCmdExe, msiHostDir, msiCmdDir)
            Dim msiWrongExe = JobHost.OwnCommanderJob("job run", owner, Path.Combine(scratch, "Program Files", "FileDO Commander", "pwsh.exe"), msiHostDir, msiCmdDir)
            Dim msiSubfolder = JobHost.OwnCommanderJob("job run", owner, Path.Combine(scratch, "Program Files", "FileDO Commander", "sub", "filedo_commander.exe"), msiHostDir, msiCmdDir)
            Dim msiRelative = JobHost.OwnCommanderJob("job run", owner, Path.Combine(scratch, "elsewhere", "filedo_commander.exe"), msiHostDir, "..\elsewhere")
            Dim msiOtherDir = JobHost.OwnCommanderJob("job run", owner, Path.Combine(scratch, "elsewhere", "filedo_commander.exe"), msiHostDir, msiCmdDir)
            Dim extLine = "{""schemaVersion"":1,""command"":""commander.program-job"",""origin"":""owner"",""requestId"":""ext773"",""wait"":""accepted""," &
                """programJob"":{""programKey"":""fms"",""programName"":""FMS"",""executable"":""C:\\fms.exe"",""verb"":""picture resize""," &
                """destination"":""C:\\out"",""describe"":""Resize"",""place"":""now"",""steps"":[[""picture"",""resize"",""a""]]}}"
            Dim extReq As CommandRequest = Nothing, extRef As CommandResponse = Nothing
            Dim extMsiOk = AppCommands.TryReadCommanderProgramJob(extLine, msiCmdExe, msiHostDir, extReq, extRef, msiCmdDir) AndAlso
                           extRef Is Nothing AndAlso extReq IsNot Nothing AndAlso extReq.ByOwner
            Dim imgSelf = JobHost.ImageOf(Process.GetCurrentProcess().Id)
            Dim imgOk = Not String.IsNullOrWhiteSpace(imgSelf) AndAlso File.Exists(imgSelf)
            check("jobhost:own-commander-installed-path",
                  msiOk AndAlso customOk AndAlso Not msiScript AndAlso Not msiWrongExe AndAlso Not msiSubfolder AndAlso
                  Not msiRelative AndAlso Not msiOtherDir AndAlso extMsiOk AndAlso imgOk,
                  $"msi={msiOk} custom={customOk} script={msiScript} exe={msiWrongExe} sub={msiSubfolder} rel={msiRelative} other={msiOtherDir} ext={extMsiOk} img={imgOk}")

            ' FILEDO-0417: F6 hands its selection as --items-from; a list on the destination's volume is a move inside
            ' one volume (never waits), a list with an item on another volume writes on the line.
            Dim sameList = Path.Combine(scratch, "same.txt"), crossList = Path.Combine(scratch, "cross.txt")
            File.WriteAllLines(sameList, {"C:\x\a.txt", "C:\x\b"})
            File.WriteAllLines(crossList, {"C:\x\a.txt", "D:\z.txt"})
            Dim sameKind = JobHost.KindOf({"move", "--items-from", sameList, "to", "C:\y", "--yes"}, AddressOf JobHost.DiskKey)
            Dim crossKind = JobHost.KindOf({"move", "--items-from", crossList, "to", "C:\y", "--yes"}, AddressOf JobHost.DiskKey)
            check("jobhost:move-list-one-volume", sameKind = JobKind.NeverWaits AndAlso crossKind = JobKind.Writes, $"same={sameKind} cross={crossKind}")
        Finally
            ShellSettings.SetAcceptsRestrictedCommands(savedSwitch)
        End Try

        ' `job stop --id` of a waiting job: its stop file takes it out, Stopped, and its card says so.
        Dim waiting = h.Jobs()(0)
        Dim cardQueued = File.Exists(waiting.CardPath) AndAlso File.ReadAllText(waiting.CardPath).Contains("""queued""")
        File.WriteAllText(waiting.StopPath, "stop")
        h.Tick()
        Dim cardDone = File.Exists(waiting.CardPath) AndAlso File.ReadAllText(waiting.CardPath).Contains("""Stopped""")
        check("jobhost:stop-waiting-job", cardQueued AndAlso waiting.State = JobHost.StateDone AndAlso waiting.Verdict = "Stopped" AndAlso cardDone,
              $"card queued={cardQueued} state={waiting.State} verdict={waiting.Verdict} card done={cardDone}")

        ' An administrator job from a script waits for the owner; the owner's start releases it; the owner's own Start
        ' asks Windows at once.
        h = FakeHost(scratch, started)
        Dim admin = h.Submit({"vd", "mount", "X:\disk.fdd"}, JobHost.PlaceNow, "", "script", refusal)
        Dim waitsOwner = admin IsNot Nothing AndAlso admin.NeedsAdmin AndAlso admin.WaitsForOwner AndAlso admin.State = JobHost.StateQueued
        Dim scriptStart = h.StartNow(admin.RunId, byOwner:=False)
        Dim ownerStart = h.StartNow(admin.RunId, byOwner:=True)
        Dim own = h.Submit({"vd", "mount", "X:\disk2.fdd"}, JobHost.PlaceNow, "", "owner", refusal)
        check("jobhost:admin-waits-for-owner", waitsOwner AndAlso Not scriptStart AndAlso ownerStart AndAlso admin.State = JobHost.StateRunning AndAlso
                                               own.State = JobHost.StateRunning,
              $"waits={waitsOwner} script={scriptStart} owner={ownerStart} own={own.State}")

        ' Change of mind: start a waiting job now, fold a running one into the background and back, move one to a queue.
        h = FakeHost(scratch, started)
        Dim m1 = h.Submit({"copy", "C:\a", "E:\a"}, JobHost.PlaceLine, "", "owner", refusal)
        Dim m2 = h.Submit({"copy", "C:\b", "E:\b"}, JobHost.PlaceLine, "", "owner", refusal)
        Dim m3 = h.Submit({"copy", "C:\c", "E:\c"}, JobHost.PlaceLine, "", "owner", refusal)
        Dim moved = h.MoveToQueue(m3.RunId, "USB") AndAlso m3.Place = JobHost.PlaceQueue AndAlso m3.State = JobHost.StateRunning
        Dim nowOk = h.StartNow(m2.RunId, byOwner:=True) AndAlso m2.State = JobHost.StateRunning
        Dim fold = h.SendToBackground(m2.RunId) AndAlso m2.Place = JobHost.PlaceLine AndAlso h.BringBack(m2.RunId) AndAlso m2.Place = JobHost.PlaceNow
        check("jobhost:change-of-mind", moved AndAlso nowOk AndAlso fold AndAlso m1.State = JobHost.StateRunning,
              $"moved={moved} now={nowOk} fold={fold}")

        ' Stop now, continue later: the same command with --resume for a verb that continues.
        h.StopJob(m1.RunId)
        h.CompleteForTest(m1.RunId, "Stopped", 16)
        Dim again = h.ContinueJob(m1.RunId, byOwner:=True)
        check("jobhost:continue-resumes", again IsNot Nothing AndAlso again.Args.Contains("--resume") AndAlso again.RunId <> m1.RunId,
              If(again Is Nothing, "none", String.Join(" ", again.Args)))

        ' The command line: identity and channels, a bounded wait for locked files, the queue's fixed clash rule.
        h.SetClashRule("USB", "newer")
        Dim cl = h.CommandLine(m3)
        Dim clOk = cl.Contains("--run-id") AndAlso cl.Contains(m3.RunId) AndAlso cl.Contains("--origin") AndAlso
                   cl.IndexOf("--retry-locked") > 0 AndAlso cl(cl.IndexOf("--retry-locked") + 1) = JobHost.LockWait AndAlso
                   cl.IndexOf("--on-conflict") > 0 AndAlso cl(cl.IndexOf("--on-conflict") + 1) = "newer"
        check("jobhost:command-line", clOk, String.Join(" ", cl))
        Dim low = h.Submit({"copy", "C:\d", "G:\d", "--bg"}, JobHost.PlaceNow, "", "owner", refusal)
        check("jobhost:low-priority", low.LowPriority AndAlso h.CommandLine(low).Contains("--bg"), low.LowPriority.ToString())

        ' The end notice carries the result, for background and queued jobs only.
        h.CompleteForTest(m3.RunId, "Failed", 1, "editor.exe")
        h.CompleteForTest(m2.RunId, "Passed", 0)
        Dim problems = TrayIcon.NoticeFor(m3)
        Dim stopped = TrayIcon.NoticeFor(m1)
        Dim startJob = TrayIcon.NoticeFor(m2)
        check("jobhost:notice-result", problems IsNot Nothing AndAlso problems.Contains(Localization.T("jobhost_result_problems")) AndAlso
                                       problems.Contains("editor.exe") AndAlso stopped IsNot Nothing AndAlso
                                       stopped.Contains(Localization.T("jobhost_result_stopped")) AndAlso startJob Is Nothing AndAlso
                                       File.Exists(m3.ReportPath),
              $"{problems} | {stopped} | {If(startJob, "(no notice for Start)")}")

        ' Disks: a share, an archive, the system drive's physical disk.
        Dim share = JobHost.DiskKey("\\Srv\Share\folder\x")
        Dim arch = JobHost.DiskKey("C:\backup\set.zip")
        Dim sys = JobHost.DiskKey(Environment.SystemDirectory)
        check("jobhost:disk-keys", share = "share:\\srv\share" AndAlso arch.StartsWith("archive:", StringComparison.Ordinal) AndAlso
                                   (sys.StartsWith("disk:", StringComparison.Ordinal) OrElse sys.StartsWith("volume:", StringComparison.Ordinal)),
              $"{share} {arch} {sys}")

        ' FILEDO-0418: `job stop --id` over the pipe stops that one job; the others keep running; an unknown id is
        ' unknown-run; the card of a waiting job names its place and queue.
        Dim stopHost = FakeHost(Path.Combine(scratch, "stopone"), started)
        Dim st1 = stopHost.Submit({"copy", "C:\st1", "E:\a"}, JobHost.PlaceNow, "", "owner", refusal)
        Dim st2 = stopHost.Submit({"copy", "C:\st2", "D:\b"}, JobHost.PlaceNow, "", "owner", refusal)
        stopHost.HoldQueue("NAS", True)
        Dim st3 = stopHost.Submit({"copy", "C:\st3", "F:\c"}, JobHost.PlaceQueue, "NAS", "owner", refusal)
        Dim one = AppCommands.StopOneJob(stopHost, st1.RunId)
        Dim unknown = AppCommands.StopOneJob(stopHost, "no-such-run")
        Dim cardText = If(File.Exists(st3.CardPath), File.ReadAllText(st3.CardPath), "")
        check("jobhost:stop-one-by-id", one.ExitCode = 0 AndAlso CStr(one.Data("outcome")) = "stop-requested" AndAlso st1.StopAsked AndAlso
                                        Not st2.StopAsked AndAlso st2.State = JobHost.StateRunning AndAlso
                                        unknown.ExitCode = 11 AndAlso unknown.Reason = "unknown-run" AndAlso
                                        Text.RegularExpressions.Regex.IsMatch(cardText, """place""\s*:\s*""queue""") AndAlso Text.RegularExpressions.Regex.IsMatch(cardText, """queue""\s*:\s*""NAS""") AndAlso st3.State = JobHost.StateQueued,
              $"{one.Message} | {unknown.Reason} | st2 {st2.State} | card {cardText.Length} chars")

        CheckChangeOfMindVerbs(check, scratch, started)
        CheckSavedQueue(check, scratch)
        CheckLogonAndDisks(check, scratch)
        CheckExternalProgramJobs(check, scratch, started)
    End Sub

    ' FILEDO-0434: authenticated external sibling-program jobs share named queues and disk lines with FileDO jobs,
    ' never pass external verbs to filedo.exe, persist in the saved queue without auto-retrying cut-off writes,
    ' and execute structured steps with terminal result and refusal classification.
    Private Sub CheckExternalProgramJobs(check As Action(Of String, Boolean, String), scratch As String, started As List(Of String))
        Dim area = Path.Combine(scratch, "extjobs")
        Dim hostDir = Path.Combine(area, "dist", "bin")
        Directory.CreateDirectory(hostDir)
        Dim fakeFmsExe = Path.Combine(area, "FastMediaSorter_LITE.exe")
        File.WriteAllBytes(fakeFmsExe, Array.Empty(Of Byte)())
        Dim outDir = Path.Combine(area, "out")
        Directory.CreateDirectory(outDir)

        Dim h = FakeHost(area, started)
        h.HoldQueue("NAS", True)
        JobHost.Current = h

        ' 1. Pipe authentication: only FileDO's own Commander with origin "owner" may submit commander.program-job.
        Dim validLine = "{""schemaVersion"":1,""command"":""commander.program-job"",""origin"":""owner"",""requestId"":""ext1"",""wait"":""accepted""," &
            """programJob"":{""programKey"":""fms"",""programName"":""Fast Media Sorter & Sharing"",""executable"":""" &
            fakeFmsExe.Replace("\", "\\") & """,""verb"":""picture resize"",""destination"":""" & outDir.Replace("\", "\\") & """," &
            """describe"":""Resize -> out"",""passJson"":true,""passResult"":true,""place"":""queue"",""queue"":""NAS""," &
            """steps"":[[""picture"",""resize"",""C:\\in\\a.jpg"",""--out"",""" & Path.Combine(outDir, "a-small.jpg").Replace("\", "\\") & """,""--max-side"",""1600"",""--format"",""jpg""]]}}"
        Dim commanderExe = Path.Combine(hostDir, "filedo_commander.exe")
        Dim outsiderExe = Path.Combine(hostDir, "pwsh.exe")
        Dim req As CommandRequest = Nothing
        Dim refusalResp As CommandResponse = Nothing
        Dim readOwn = AppCommands.TryReadCommanderProgramJob(validLine, commanderExe, hostDir, req, refusalResp)
        Dim reqOut As CommandRequest = Nothing
        Dim refOut As CommandResponse = Nothing
        Dim readOut = AppCommands.TryReadCommanderProgramJob(validLine, outsiderExe, hostDir, reqOut, refOut)
        Dim reqScript As CommandRequest = Nothing
        Dim refScript As CommandResponse = Nothing
        Dim readScript = AppCommands.TryReadCommanderProgramJob(validLine.Replace("""origin"":""owner""", """origin"":""script"""), commanderExe, hostDir, reqScript, refScript)
        Dim notMatched As CommandRequest = Nothing
        Dim notMatchedRef As CommandResponse = Nothing
        Dim ignoresPublic = Not AppCommands.TryReadCommanderProgramJob("{""schemaVersion"":1,""command"":""job run"",""args"":[]}", commanderExe, hostDir, notMatched, notMatchedRef)
        check("jobhost:external-auth-own-commander",
              readOwn AndAlso refusalResp Is Nothing AndAlso req IsNot Nothing AndAlso req.ByOwner AndAlso req.ExternalJob IsNot Nothing AndAlso
              readOut AndAlso refOut IsNot Nothing AndAlso refOut.ExitCode = 10 AndAlso refOut.Reason = "unknown-verb" AndAlso
              readScript AndAlso refScript IsNot Nothing AndAlso refScript.ExitCode = 10 AndAlso refScript.Reason = "unknown-verb" AndAlso
              ignoresPublic,
              $"own={req IsNot Nothing} outsider={refOut?.Reason} script={refScript?.Reason}")

        ' 2. Validation and CommandLine guard: no shell interpreter, no missing exe, no verb mismatch, never passed to filedo.exe.
        Dim badShell As New ExternalProgramJob With {
            .ProgramKey = "fms", .Executable = Path.Combine(Environment.SystemDirectory, "cmd.exe"),
            .Verb = "picture resize", .Steps = New List(Of List(Of String)) From {New List(Of String) From {"picture", "resize", "a"}}}
        Dim badVerb As New ExternalProgramJob With {
            .ProgramKey = "fms", .Executable = fakeFmsExe,
            .Verb = "picture resize", .Steps = New List(Of List(Of String)) From {New List(Of String) From {"delete", "a"}}}
        Dim badMissing As New ExternalProgramJob With {
            .ProgramKey = "fms", .Executable = Path.Combine(area, "missing.exe"),
            .Verb = "picture resize", .Steps = New List(Of List(Of String)) From {New List(Of String) From {"picture", "resize", "a"}}}
        Dim vShell = h.ValidateExternal(badShell)
        Dim vVerb = h.ValidateExternal(badVerb)
        Dim vMissing = h.ValidateExternal(badMissing)
        check("jobhost:external-validation",
              vShell = "not-queueable" AndAlso
              vVerb = "bad-argument" AndAlso
              vMissing = "target-missing",
              $"shell={vShell} verb={vVerb} missing={vMissing}")

        ' 3. Shared named queue serialization: FileDO copy and external resize in queue NAS run strictly one by one.
        Dim refusal As String = Nothing
        Dim copyFirst = h.Submit({"copy", "C:\src\a", "E:\dst\a"}, JobHost.PlaceQueue, "NAS", "owner", refusal)
        Dim submitAns = AppCommands.RunExternalJob(req)
        Dim extQueued = If(submitAns?.Data IsNot Nothing, h.Find(CStr(submitAns.Data("runId"))), Nothing)
        Dim threwCommandLine = False
        If extQueued IsNot Nothing Then
            Try
                h.CommandLine(extQueued)
            Catch ex As InvalidOperationException
                threwCommandLine = True
            End Try
        End If
        Dim bothWaiting = copyFirst IsNot Nothing AndAlso extQueued IsNot Nothing AndAlso
                          copyFirst.State = JobHost.StateQueued AndAlso extQueued.State = JobHost.StateQueued
        h.HoldQueue("NAS", False)
        Dim copyRunsFirst = copyFirst.State = JobHost.StateRunning AndAlso extQueued.State = JobHost.StateQueued
        h.CompleteForTest(copyFirst.RunId, "Passed", 0)
        Dim extRunsSecond = extQueued.State = JobHost.StateRunning
        h.CompleteForTest(extQueued.RunId, "Done", 0)
        check("jobhost:external-shared-queue-order",
              bothWaiting AndAlso copyRunsFirst AndAlso extRunsSecond AndAlso threwCommandLine AndAlso extQueued.State = JobHost.StateDone,
              $"bothWait={bothWaiting} copyFirst={copyRunsFirst} extSecond={extRunsSecond} guard={threwCommandLine}")

        ' 4. Saved queue persistence: waiting external job reloads waiting for owner; cut-off running external job marks interrupted.
        Dim qFile = Path.Combine(area, "saved", JobHost.QueueFileName)
        Dim hSave = FakeHost(Path.Combine(area, "saved-host"), started)
        hSave.QueueFile = qFile
        hSave.HoldQueue("NAS", True)
        Dim extWait = hSave.SubmitExternal(req.ExternalJob, JobHost.PlaceQueue, "NAS", "owner", refusal)
        Dim extCut = hSave.SubmitExternal(req.ExternalJob, JobHost.PlaceNow, "", "owner", refusal)
        Dim beforeReload = started.Count
        Dim hReload = FakeHost(Path.Combine(area, "reload-host"), started)
        hReload.QueueFile = qFile
        hReload.ContinueAtStart = True
        Dim reloaded = hReload.LoadQueue()
        Dim backWait = hReload.Find(extWait.RunId)
        Dim backCut = hReload.Jobs().FirstOrDefault(Function(j) j.RunId <> extWait.RunId)
        check("jobhost:external-saved-queue-no-auto-retry",
              reloaded = 2 AndAlso started.Count = beforeReload AndAlso
              backWait IsNot Nothing AndAlso backWait.WaitsForOwner AndAlso Not backWait.Interrupted AndAlso
              backCut IsNot Nothing AndAlso backCut.WaitsForOwner AndAlso backCut.Interrupted,
              $"reloaded={reloaded} startedDelta={started.Count - beforeReload} cutInterrupted={backCut?.Interrupted}")

        ' 5. Real fake external .cmd execution: two sequential steps without --overwrite -> Done (0), and exit 12 switch-off -> Not proven (12).
        Dim realExtHost As New JobHost With {
            .RunsDir = Path.Combine(area, "real-runs"),
            .CardsDir = Path.Combine(area, "real-cards"),
            .AllowExternalScriptsForTest = True
        }
        Directory.CreateDirectory(realExtHost.RunsDir)
        Dim scriptLog = Path.Combine(area, "ext-steps.log")
        Dim fakeCmd = Path.Combine(area, "fake-fms.cmd")
        File.WriteAllText(fakeCmd,
            "@echo off" & vbCrLf &
            "echo %*>>""" & scriptLog & """" & vbCrLf &
            "if ""%3""==""refuse.jpg"" (" & vbCrLf &
            "  echo {""status"":""refused"",""exitCode"":12,""reason"":""switch-off"",""message"":""Commands off""}" & vbCrLf &
            "  exit /b 12" & vbCrLf &
            ")" & vbCrLf &
            "echo {""status"":""done"",""exitCode"":0}" & vbCrLf &
            "exit /b 0" & vbCrLf)
        Dim okPayload As New ExternalProgramJob With {
            .ProgramKey = "fms",
            .ProgramName = "Fast Media Sorter & Sharing",
            .Executable = fakeCmd,
            .Verb = "picture resize",
            .Destination = outDir,
            .Steps = New List(Of List(Of String)) From {
                New List(Of String) From {"picture", "resize", "p1.jpg", "--out", Path.Combine(outDir, "p1-small.jpg"), "--max-side", "1280", "--format", "jpg"},
                New List(Of String) From {"picture", "resize", "p2.jpg", "--out", Path.Combine(outDir, "p2-small.jpg"), "--max-side", "1280", "--format", "jpg"}
            }
        }
        Dim okJob = realExtHost.SubmitExternal(okPayload, JobHost.PlaceNow, "", "owner", refusal, area)
        Dim okFinished = okJob IsNot Nothing AndAlso WaitDone(realExtHost, okJob, 15)
        Dim stepLines = If(File.Exists(scriptLog), File.ReadAllLines(scriptLog), Array.Empty(Of String)())

        Dim refusePayload As New ExternalProgramJob With {
            .ProgramKey = "fms",
            .ProgramName = "Fast Media Sorter & Sharing",
            .Executable = fakeCmd,
            .Verb = "picture resize",
            .Destination = outDir,
            .Steps = New List(Of List(Of String)) From {
                New List(Of String) From {"picture", "resize", "refuse.jpg", "--out", Path.Combine(outDir, "refuse-small.jpg")}
            }
        }
        Dim refJob = realExtHost.SubmitExternal(refusePayload, JobHost.PlaceNow, "", "owner", refusal, area)
        Dim refFinished = refJob IsNot Nothing AndAlso WaitDone(realExtHost, refJob, 15)
        Dim refCard = If(refJob IsNot Nothing AndAlso File.Exists(refJob.CardPath), File.ReadAllText(refJob.CardPath), "")
        Dim refEvents = If(refJob IsNot Nothing AndAlso File.Exists(refJob.EventsPath), File.ReadAllText(refJob.EventsPath), "")
        check("jobhost:external-fake-process-and-refusal",
              okFinished AndAlso okJob.Verdict = "Done" AndAlso okJob.ExitCode = 0 AndAlso
              stepLines.Length = 2 AndAlso stepLines.All(Function(l) Not l.Contains("--overwrite") AndAlso l.Contains("--json") AndAlso l.Contains("--result")) AndAlso
              refFinished AndAlso refJob.Verdict = "Not proven" AndAlso refJob.ExitCode = 12 AndAlso refJob.Reason = "switch-off" AndAlso
              refCard.Contains("""switch-off""") AndAlso refEvents.Contains("""switch-off"""),
              $"ok={okJob?.Verdict}/{okJob?.ExitCode} steps={stepLines.Length} ref={refJob?.Verdict}/{refJob?.ExitCode}/{refJob?.Reason}")

        ' FILEDO-0435: terminal outcome (such as Share Manager `stored`) propagates into job.Reason and result event.
        Dim fakeShare = Path.Combine(area, "fake-share.cmd")
        File.WriteAllText(fakeShare,
            "@echo off" & vbCrLf &
            "echo {""status"":""done"",""exitCode"":0,""data"":{""outcome"":""stored"",""transferId"":""tr1"",""fileCount"":2}}" & vbCrLf &
            "exit /b 0" & vbCrLf)
        Dim sharePayload As New ExternalProgramJob With {
            .ProgramKey = "sharemanager",
            .ProgramName = "Share Manager",
            .Executable = fakeShare,
            .Verb = "file send",
            .Destination = "My Phone",
            .Steps = New List(Of List(Of String)) From {
                New List(Of String) From {"file", "send", "--device", "ph1", "--file", "a.txt", "--file", "b.txt"}
            }
        }
        Dim shareJob = realExtHost.SubmitExternal(sharePayload, JobHost.PlaceNow, "", "owner", refusal, area)
        Dim shareFinished = shareJob IsNot Nothing AndAlso WaitDone(realExtHost, shareJob, 15)
        Dim shareEvents = If(shareJob IsNot Nothing AndAlso File.Exists(shareJob.EventsPath), File.ReadAllText(shareJob.EventsPath), "")
        check("jobhost:external-stored-outcome",
              shareFinished AndAlso shareJob.Verdict = "Done" AndAlso shareJob.ExitCode = 0 AndAlso
              shareJob.Reason = "stored" AndAlso shareEvents.Contains("""stored"""),
              $"done={shareFinished} verdict={shareJob?.Verdict} reason={shareJob?.Reason}")

        CheckExternalEventsAndStop(check, area, hostDir, started)
    End Sub

    ' FILEDO-1547: additive PassEventsFlag (`passEvents`, default False), discovered `reg.*` program keys,
    ' CLI-EVENT-STREAM --events/--stop-file relay with live step/percent tracking, and bounded stop grace kill.
    Private Sub CheckExternalEventsAndStop(check As Action(Of String, Boolean, String), area As String, hostDir As String, started As List(Of String))
        Dim fakeExe = Path.Combine(area, "FastMediaSorter_LITE.exe")
        If Not File.Exists(fakeExe) Then File.WriteAllBytes(fakeExe, Array.Empty(Of Byte)())
        Dim outDir = Path.Combine(area, "out")
        Directory.CreateDirectory(outDir)
        Dim commanderExe = Path.Combine(hostDir, "filedo_commander.exe")

        ' 1. Backward-compatible passEvents deserialization and discovered reg.* key validation.
        Dim legacyLine = "{""schemaVersion"":1,""command"":""commander.program-job"",""origin"":""owner"",""requestId"":""ev-old"",""wait"":""accepted""," &
            """programJob"":{""programKey"":""fms"",""programName"":""FMS"",""executable"":""" & fakeExe.Replace("\", "\\") & """," &
            """verb"":""picture resize"",""destination"":""" & outDir.Replace("\", "\\") & """,""place"":""now""," &
            """steps"":[[""picture"",""resize"",""a.jpg""]]}}"
        Dim withEventsLine = legacyLine.Replace("""verb"":""picture resize"",", """verb"":""picture resize"",""passEvents"":true,")
        Dim legacyReq As CommandRequest = Nothing, legacyRef As CommandResponse = Nothing
        Dim evReq As CommandRequest = Nothing, evRef As CommandResponse = Nothing
        Dim readLegacy = AppCommands.TryReadCommanderProgramJob(legacyLine, commanderExe, hostDir, legacyReq, legacyRef)
        Dim readEv = AppCommands.TryReadCommanderProgramJob(withEventsLine, commanderExe, hostDir, evReq, evRef)

        Dim valHost = FakeHost(Path.Combine(area, "ev-val"), started)
        Dim okRegKey = valHost.ValidateExternal(New ExternalProgramJob With {
            .ProgramKey = "reg.serzhyale.synthtool", .Executable = fakeExe, .Verb = "convert",
            .Steps = New List(Of List(Of String)) From {New List(Of String) From {"convert", "a.png"}}}) Is Nothing
        Dim badKey = valHost.ValidateExternal(New ExternalProgramJob With {
            .ProgramKey = "evil.tool", .Executable = fakeExe, .Verb = "convert",
            .Steps = New List(Of List(Of String)) From {New List(Of String) From {"convert", "a.png"}}}) = "bad-argument"

        ' Saved-queue round-trip for passEvents (new true and legacy omitted -> false).
        Dim qDir = Path.Combine(area, "ev-saved")
        Dim qFile = Path.Combine(qDir, JobHost.QueueFileName)
        Dim saveHost = FakeHost(qDir, started)
        saveHost.QueueFile = qFile
        saveHost.HoldQueue("Q", True)
        Dim refusal As String = Nothing
        Dim savedEv = saveHost.SubmitExternal(evReq.ExternalJob, JobHost.PlaceQueue, "Q", "owner", refusal)
        Dim reloadHost = FakeHost(Path.Combine(area, "ev-reload"), started)
        reloadHost.QueueFile = qFile
        reloadHost.LoadQueue()
        Dim backEv = reloadHost.Find(savedEv.RunId)
        Dim legacySavedFile = Path.Combine(qDir, "legacy-queue.json")
        File.WriteAllText(legacySavedFile, File.ReadAllText(qFile, Encoding.UTF8).Replace(",""passEvents"":true", "").Replace("""passEvents"":true,", ""), Encoding.UTF8)
        Dim reloadLegacy = FakeHost(Path.Combine(area, "ev-reload-legacy"), started)
        reloadLegacy.QueueFile = legacySavedFile
        reloadLegacy.LoadQueue()
        Dim backLegacy = reloadLegacy.Find(savedEv.RunId)

        check("jobhost:external-pass-events-compat",
              readLegacy AndAlso legacyReq?.ExternalJob IsNot Nothing AndAlso Not legacyReq.ExternalJob.PassEventsFlag AndAlso
              readEv AndAlso evReq?.ExternalJob IsNot Nothing AndAlso evReq.ExternalJob.PassEventsFlag AndAlso
              okRegKey AndAlso badKey AndAlso
              backEv?.External IsNot Nothing AndAlso backEv.External.PassEventsFlag AndAlso
              backLegacy?.External IsNot Nothing AndAlso Not backLegacy.External.PassEventsFlag,
              $"legacyEv={legacyReq?.ExternalJob?.PassEventsFlag} newEv={evReq?.ExternalJob?.PassEventsFlag} regKey={okRegKey} badKey={badKey} rt={backEv?.External?.PassEventsFlag} rtOld={backLegacy?.External?.PassEventsFlag}")

        ' 2. Synthetic fixture emitting CLI-EVENT-STREAM step + progress + result (Done).
        Dim streamHost As New JobHost With {
            .RunsDir = Path.Combine(area, "stream-runs"),
            .CardsDir = Path.Combine(area, "stream-cards"),
            .AllowExternalScriptsForTest = True,
            .ExternalStopGraceMs = 400
        }
        Directory.CreateDirectory(streamHost.RunsDir)

        Dim evOkCmd = Path.Combine(area, "fake-events-ok.cmd")
        File.WriteAllText(evOkCmd,
            "@echo off" & vbCrLf &
            "set ""EV=""" & vbCrLf &
            "set ""SF=""" & vbCrLf &
            ":parse" & vbCrLf &
            "if ""%~1""=="""" goto run" & vbCrLf &
            "if /i ""%~1""==""--events"" goto setev" & vbCrLf &
            "if /i ""%~1""==""--stop-file"" goto setsf" & vbCrLf &
            "shift" & vbCrLf &
            "goto parse" & vbCrLf &
            ":setev" & vbCrLf &
            "set ""EV=%~2""" & vbCrLf &
            "shift" & vbCrLf &
            "shift" & vbCrLf &
            "goto parse" & vbCrLf &
            ":setsf" & vbCrLf &
            "set ""SF=%~2""" & vbCrLf &
            "shift" & vbCrLf &
            "shift" & vbCrLf &
            "goto parse" & vbCrLf &
            ":run" & vbCrLf &
            "if ""%EV%""=="""" exit /b 10" & vbCrLf &
            "if ""%SF%""=="""" exit /b 10" & vbCrLf &
            ">>""%EV%"" echo {""schemaVersion"":1,""kind"":""step"",""data"":{""name"":""convert"",""description"":""Converting""}}" & vbCrLf &
            ">>""%EV%"" echo {""schemaVersion"":1,""kind"":""progress"",""data"":{""doneItems"":1,""totalItems"":2,""secondsLeft"":3}}" & vbCrLf &
            ">>""%EV%"" echo {""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Done""}}" & vbCrLf &
            "echo {""status"":""done"",""exitCode"":0}" & vbCrLf &
            "exit /b 0" & vbCrLf, New UTF8Encoding(False))

        Dim okEvJob = streamHost.SubmitExternal(New ExternalProgramJob With {
            .ProgramKey = "reg.serzhyale.synthtool",
            .ProgramName = "Synth Tool",
            .Executable = evOkCmd,
            .Verb = "convert",
            .Destination = outDir,
            .PassEventsFlag = True,
            .Steps = New List(Of List(Of String)) From {New List(Of String) From {"convert", "a.png"}}
        }, JobHost.PlaceNow, "", "owner", refusal, area)
        Dim okEvDone = okEvJob IsNot Nothing AndAlso WaitDone(streamHost, okEvJob, 15)
        Dim okEvText = If(okEvJob IsNot Nothing AndAlso File.Exists(okEvJob.EventsPath), File.ReadAllText(okEvJob.EventsPath), "")
        Dim tempStepCleaned = okEvJob IsNot Nothing AndAlso Not File.Exists(Path.Combine(streamHost.RunsDir, okEvJob.RunId & "-step0.events.jsonl"))
        check("jobhost:external-events-relay-done",
              okEvDone AndAlso okEvJob.Verdict = "Done" AndAlso okEvJob.ExitCode = 0 AndAlso
              okEvJob.StepName = "convert" AndAlso okEvJob.Percent = 100 AndAlso
              okEvText.Contains("""kind"":""step""") AndAlso okEvText.Contains("""kind"":""progress""") AndAlso
              okEvText.Contains("""verdict"":""Done""") AndAlso tempStepCleaned,
              $"done={okEvDone} verdict={okEvJob?.Verdict} step={okEvJob?.StepName} pct={okEvJob?.Percent} clean={tempStepCleaned}")

        ' 3. Synthetic fixture observing --stop-file after emitting initial progress.
        Dim evStopCmd = Path.Combine(area, "fake-events-stop.cmd")
        File.WriteAllText(evStopCmd,
            "@echo off" & vbCrLf &
            "set ""EV=""" & vbCrLf &
            "set ""SF=""" & vbCrLf &
            ":parse" & vbCrLf &
            "if ""%~1""=="""" goto run" & vbCrLf &
            "if /i ""%~1""==""--events"" goto setev" & vbCrLf &
            "if /i ""%~1""==""--stop-file"" goto setsf" & vbCrLf &
            "shift" & vbCrLf &
            "goto parse" & vbCrLf &
            ":setev" & vbCrLf &
            "set ""EV=%~2""" & vbCrLf &
            "shift" & vbCrLf &
            "shift" & vbCrLf &
            "goto parse" & vbCrLf &
            ":setsf" & vbCrLf &
            "set ""SF=%~2""" & vbCrLf &
            "shift" & vbCrLf &
            "shift" & vbCrLf &
            "goto parse" & vbCrLf &
            ":run" & vbCrLf &
            ">>""%EV%"" echo {""schemaVersion"":1,""kind"":""step"",""data"":{""name"":""batch""}}" & vbCrLf &
            ">>""%EV%"" echo {""schemaVersion"":1,""kind"":""progress"",""data"":{""doneItems"":1,""totalItems"":10,""secondsLeft"":9}}" & vbCrLf &
            ":waitstop" & vbCrLf &
            "if exist ""%SF%"" goto stopped" & vbCrLf &
            "ping -n 2 127.0.0.1 >nul" & vbCrLf &
            "goto waitstop" & vbCrLf &
            ":stopped" & vbCrLf &
            ">>""%EV%"" echo {""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Stopped"",""reason"":""stopped""}}" & vbCrLf &
            "exit /b 16" & vbCrLf, New UTF8Encoding(False))

        Dim stopEvJob = streamHost.SubmitExternal(New ExternalProgramJob With {
            .ProgramKey = "reg.serzhyale.synthtool",
            .ProgramName = "Synth Tool",
            .Executable = evStopCmd,
            .Verb = "convert",
            .Destination = outDir,
            .PassEventsFlag = True,
            .Steps = New List(Of List(Of String)) From {New List(Of String) From {"convert", "a.png"}}
        }, JobHost.PlaceNow, "", "owner", refusal, area)
        Dim sawProgress = stopEvJob IsNot Nothing AndAlso WaitDone(streamHost, stopEvJob, 10, Function() stopEvJob.Percent >= 10)
        If stopEvJob IsNot Nothing Then streamHost.StopJob(stopEvJob.RunId)
        Dim stopEvDone = stopEvJob IsNot Nothing AndAlso WaitDone(streamHost, stopEvJob, 10)
        Dim stopEvText = If(stopEvJob IsNot Nothing AndAlso File.Exists(stopEvJob.EventsPath), File.ReadAllText(stopEvJob.EventsPath), "")
        check("jobhost:external-events-stop-file",
              sawProgress AndAlso stopEvDone AndAlso stopEvJob.Verdict = "Stopped" AndAlso stopEvJob.ExitCode = 16 AndAlso
              stopEvText.Contains("""doneItems"":1") AndAlso stopEvText.Contains("""verdict"":""Stopped"""),
              $"progress={sawProgress}/{stopEvJob?.Percent} done={stopEvDone} verdict={stopEvJob?.Verdict}/{stopEvJob?.ExitCode}")

        ' 4. Fixture ignoring --stop-file is terminated after bounded ExternalStopGraceMs.
        Dim evIgnoreCmd = Path.Combine(area, "fake-events-ignore-stop.cmd")
        File.WriteAllText(evIgnoreCmd,
            "@echo off" & vbCrLf &
            "ping -n 10 127.0.0.1 >nul" & vbCrLf &
            "exit /b 0" & vbCrLf, New UTF8Encoding(False))
        Dim swGrace = Stopwatch.StartNew()
        Dim graceJob = streamHost.SubmitExternal(New ExternalProgramJob With {
            .ProgramKey = "reg.serzhyale.synthtool",
            .ProgramName = "Synth Tool",
            .Executable = evIgnoreCmd,
            .Verb = "convert",
            .Destination = outDir,
            .PassEventsFlag = True,
            .Steps = New List(Of List(Of String)) From {New List(Of String) From {"convert", "a.png"}}
        }, JobHost.PlaceNow, "", "owner", refusal, area)
        If graceJob IsNot Nothing Then
            Thread.Sleep(150)
            streamHost.StopJob(graceJob.RunId)
        End If
        Dim graceDone = graceJob IsNot Nothing AndAlso WaitDone(streamHost, graceJob, 5)
        swGrace.Stop()
        check("jobhost:external-stop-grace-kill",
              graceDone AndAlso graceJob.Verdict = "Stopped" AndAlso graceJob.ExitCode = 16 AndAlso swGrace.ElapsedMilliseconds < 5000,
              $"done={graceDone} verdict={graceJob?.Verdict}/{graceJob?.ExitCode} ms={swGrace.ElapsedMilliseconds}")
    End Sub

    ' FILEDO-0423: a simulated start after logon with "Continue waiting jobs after I log in" off and on, a disk that
    ' drops during a job and comes back, and the tray's startup entry the setting writes. Fake launcher, made-up disks
    ' and roots, files in the scratch folder only; the startup entry lives in the test values, never in the registry.
    Friend Sub CheckLogonAndDisks(check As Action(Of String, Boolean, String), scratch As String)
        Dim started As New List(Of String)()
        Dim refusal As String = Nothing
        Dim ids = {"j20261217120000-0000000a", "j20261217120001-0000000b", "j20261217120002-0000000c", "j20261217120003-0000000d"}
        Dim entry = Function(id As String, state As String, place As String, args As String()) New Dictionary(Of String, Object) From {
            {"runId", id}, {"state", state}, {"args", args}, {"place", place}, {"queue", ""}, {"workingDir", ""}, {"origin", "owner"},
            {"eventsPath", Path.Combine(scratch, id & "-none.jsonl")}}
        Dim saved = Global.System.Text.Json.JsonSerializer.Serialize(New Dictionary(Of String, Object) From {
            {"schemaVersion", 1}, {"queues", New Object() {}}, {"jobs", New Object() {
                entry(ids(0), "waiting", JobHost.PlaceLine, {"copy", "C:\a", "E:\a"}),
                entry(ids(1), "running", JobHost.PlaceLine, {"copy", "C:\b", "G:\b"}),
                entry(ids(2), "running", JobHost.PlaceLine, {"delete", "F:\old", "--permanent"}),
                entry(ids(3), "waiting", JobHost.PlaceNow, {"vd", "mount", "X:\disk.fdd"})}}})
        Dim load = Function(folder As String, continueOn As Boolean) As JobHost
                       Dim file0 = Path.Combine(scratch, folder, JobHost.QueueFileName)
                       Directory.CreateDirectory(Path.GetDirectoryName(file0))
                       If Not File.Exists(file0) Then File.WriteAllText(file0, saved)
                       Dim hh = FakeHost(scratch, started)
                       hh.QueueFile = file0
                       hh.ContinueAtStart = continueOn
                       hh.LoadQueue()
                       Return hh
                   End Function

        ' Off: everything read back waits for the owner; the cut-off delete is marked interrupted.
        Dim before = started.Count
        Dim off = load("logon-off", False)
        Dim offDel = off.Jobs().FirstOrDefault(Function(j) j.Verb = "delete")
        Dim offOk = started.Count = before AndAlso off.Jobs().Count = 4 AndAlso
                    off.Jobs().All(Function(j) j.State = JobHost.StateQueued AndAlso j.WaitsForOwner) AndAlso offDel IsNot Nothing AndAlso offDel.Interrupted
        check("jobhost:logon-off-runs-nothing", offOk, $"jobs={off.Jobs().Count} started={started.Count - before} delete interrupted={offDel?.Interrupted}")

        ' On: the waiting copy starts under its own run id, the cut-off copy continues with --resume (one flag, nothing
        ' copied twice), the cut-off delete waits for the owner as interrupted, the administrator job waits for the owner.
        before = started.Count
        Dim onHost = load("logon-on", True)
        Dim w0 = onHost.Find(ids(0))
        Dim cont = onHost.Jobs().FirstOrDefault(Function(j) j.Verb = "copy" AndAlso j.RunId <> ids(0))
        Dim del = onHost.Jobs().FirstOrDefault(Function(j) j.Verb = "delete")
        Dim adm = onHost.Jobs().FirstOrDefault(Function(j) j.Verb = "vd")
        Dim cardText = If(del IsNot Nothing AndAlso File.Exists(del.CardPath), File.ReadAllText(del.CardPath), "")
        Dim onOk = w0 IsNot Nothing AndAlso w0.State = JobHost.StateRunning AndAlso cont IsNot Nothing AndAlso cont.State = JobHost.StateRunning AndAlso
                   cont.Args.Where(Function(a) a = "--resume").Count() = 1 AndAlso started.Count - before = 2 AndAlso
                   del IsNot Nothing AndAlso del.State = JobHost.StateQueued AndAlso del.WaitsForOwner AndAlso del.Interrupted AndAlso
                   cardText.Contains("""interrupted""") AndAlso JobHost.NoticeText(del).Contains(Localization.T("jobhost_result_interrupted")) AndAlso
                   adm IsNot Nothing AndAlso adm.State = JobHost.StateQueued AndAlso adm.WaitsForOwner
        ' The mark is kept on disk: the next start, the setting still on, does not run the delete either.
        before = started.Count
        Dim again = FakeHost(scratch, started)
        again.QueueFile = onHost.QueueFile
        again.ContinueAtStart = True
        again.LoadQueue()
        Dim del2 = again.Jobs().FirstOrDefault(Function(j) j.Verb = "delete")
        Dim keptOk = del2 IsNot Nothing AndAlso del2.Interrupted AndAlso del2.State = JobHost.StateQueued AndAlso del2.WaitsForOwner
        check("jobhost:logon-on-continues", onOk AndAlso keptOk,
              $"waiting={w0?.State} cont={If(cont Is Nothing, "-", cont.State & " " & String.Join(" ", cont.Args))} started={started.Count} " &
              $"delete={del?.State}/{del?.Interrupted} admin={adm?.State}/{adm?.WaitsForOwner} kept={keptOk}")

        ' A disk drops during a copy: it waits as a continuation under a new run id; when it is back the tray runs it.
        Dim gone As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim d = FakeHost(scratch, started)
        d.QueueFile = Path.Combine(scratch, "state-drop", JobHost.QueueFileName)
        d.RootExists = Function(r) Not gone.Contains(r)
        Dim copy = d.Submit({"copy", "C:\src", "Q:\dst"}, JobHost.PlaceLine, "", "owner", refusal)
        Dim firstId = copy.RunId
        gone.Add("Q:\")
        d.EndForTest(firstId, "Not proven", 2)
        Dim waits = copy.State = JobHost.StateQueued AndAlso copy.WaitsForDisk = "Q:\" AndAlso copy.RunId <> firstId AndAlso
                    copy.Args.Contains("--resume") AndAlso copy.Origin = "script" AndAlso Not copy.WaitsForOwner AndAlso
                    File.Exists(copy.CardPath) AndAlso File.ReadAllText(copy.CardPath).Contains(JobHost.ReasonDiskWait) AndAlso
                    File.ReadAllText(d.QueueFile).Contains("""waitDisk""")
        before = started.Count
        Dim stillGone = d.PollDisksNow() = 0 AndAlso copy.State = JobHost.StateQueued AndAlso started.Count = before
        gone.Clear()
        Dim found = d.PollDisksNow()
        Dim resumed = found = 1 AndAlso copy.State = JobHost.StateRunning AndAlso copy.WaitsForDisk = "" AndAlso started.Count = before + 1
        check("jobhost:disk-drop-waits-and-continues", waits AndAlso stillGone AndAlso resumed,
              $"waits={waits} ({copy.WaitsForDisk}) still gone={stillGone} back={found} state={copy.State}")

        ' A job that cannot continue is marked "interrupted - run again"; a failure with every disk there stays a failure.
        Dim wipe = d.Submit({"delete", "Q:\old", "--permanent"}, JobHost.PlaceNow, "", "owner", refusal)
        gone.Add("Q:\")
        d.EndForTest(wipe.RunId, "Failed", 1)
        Dim marked = wipe.State = JobHost.StateDone AndAlso wipe.Interrupted AndAlso wipe.Reason = JobHost.ReasonInterrupted AndAlso
                     wipe.ResultWord = "interrupted"
        Dim runAgain = d.ContinueJob(wipe.RunId, True)
        Dim plain = d.Submit({"copy", "C:\x", "D:\y"}, JobHost.PlaceNow, "", "owner", refusal)
        d.EndForTest(plain.RunId, "Failed", 1)
        Dim plainOk = plain.State = JobHost.StateDone AndAlso Not plain.Interrupted AndAlso plain.WaitsForDisk = "" AndAlso plain.Verdict = "Failed"
        check("jobhost:disk-drop-interrupted", marked AndAlso runAgain IsNot Nothing AndAlso plainOk,
              $"marked={marked} run again={runAgain IsNot Nothing} plain={plain.State}/{plain.Verdict}/{plain.Interrupted}")
        ' Commander's jobs name their sources in a list or a chain file (FILEDO-0382): the pulled disk is found there too.
        Dim dropList = Path.Combine(scratch, "drop-items.txt")
        File.WriteAllLines(dropList, {"Q:\photos\a.jpg", """Q:\photos\b.jpg"""})
        Dim dropChain = Path.Combine(scratch, "drop.chain.json")
        File.WriteAllText(dropChain, "{""steps"":[{""args"":[""copy"",""--items-from""," & System.Text.Json.JsonSerializer.Serialize(dropList) &
                                     ",""C:\\dst"",""--on-conflict"",""replace""]}]}")
        gone.Clear()
        Dim listed = d.Submit({"copy", "--items-from", dropList, "C:\dst"}, JobHost.PlaceNow, "", "owner", refusal)
        Dim chained = d.Submit({"chain", "--file", dropChain}, JobHost.PlaceNow, "", "owner", refusal)
        Dim allThere = d.GoneRoot(listed) = "" AndAlso d.GoneRoot(chained) = ""
        gone.Add("Q:\")
        d.EndForTest(listed.RunId, "Not proven", 2)
        d.EndForTest(chained.RunId, "Not proven", 2)
        Dim listedOk = listed.State = JobHost.StateQueued AndAlso listed.WaitsForDisk = "Q:\" AndAlso listed.Args.Contains("--resume")
        Dim chainedOk = chained.State = JobHost.StateDone AndAlso chained.Interrupted
        gone.Clear()
        d.PollDisksNow()
        check("jobhost:disk-drop-source-in-list", allThere AndAlso listedOk AndAlso chainedOk AndAlso listed.State = JobHost.StateRunning,
              $"there={allThere} list waits={listedOk} then {listed.State} chain interrupted={chainedOk}")

        ' The setting's startup entry (desktop build): written only when FileDO has none, taken away only when it is the
        ' jobs' own; the person's own entry is left alone; the Store build writes none.
        Dim savedValues = SharedPrefs.ValuesForTest
        SharedPrefs.ValuesForTest = New Dictionary(Of String, Object)(StringComparer.Ordinal)
        Try
            Const Tray = "C:\FileDO\filedo_win.exe"
            Dim onSet = SharedPrefs.SetContinueAfterLogon(True, Tray, False)
            Dim written = SharedPrefs.ReadRunEntry() = """" & Tray & """ --startup --tray" AndAlso SharedPrefs.ContinueAfterLogon() AndAlso
                          CStr(SharedPrefs.ReadValue(SharedPrefs.AutostartValueName)) = "tray"
            SharedPrefs.SetContinueAfterLogon(False, Tray, False)
            Dim removed = SharedPrefs.ReadRunEntry() Is Nothing AndAlso Not SharedPrefs.ContinueAfterLogon() AndAlso
                          CStr(SharedPrefs.ReadValue(SharedPrefs.AutostartValueName)) = "off"
            Dim own = """" & Tray & """ --startup"
            SharedPrefs.ValuesForTest(SharedPrefs.RunValueForTest) = own
            SharedPrefs.SetContinueAfterLogon(True, Tray, False)
            SharedPrefs.SetContinueAfterLogon(False, Tray, False)
            Dim ownKept = SharedPrefs.ReadRunEntry() = own
            SharedPrefs.ValuesForTest.Remove(SharedPrefs.RunValueForTest)
            Dim noProgram = Not SharedPrefs.SetContinueAfterLogon(True, "", False) AndAlso Not SharedPrefs.ContinueAfterLogon()
            Dim store = SharedPrefs.SetContinueAfterLogon(True, "", True) AndAlso SharedPrefs.ContinueAfterLogon() AndAlso SharedPrefs.ReadRunEntry() Is Nothing
            check("jobhost:logon-startup-entry", onSet AndAlso written AndAlso removed AndAlso ownKept AndAlso noProgram AndAlso store,
                  $"written={written} removed={removed} own kept={ownKept} no program refused={noProgram} store={store}")
        Finally
            SharedPrefs.ValuesForTest = savedValues
        End Try
    End Sub

    ' FILEDO-0422: the queue kept on disk, read back at the next start, the exit at a safe point, the tray's menu entry
    ' and the end sound. Fake launcher, files in the scratch folder only.
    Friend Sub CheckSavedQueue(check As Action(Of String, Boolean, String), scratch As String)
        Dim started As New List(Of String)()
        Dim refusal As String = Nothing
        Dim queueFile = Path.Combine(scratch, "state", JobHost.QueueFileName)
        Dim h = FakeHost(scratch, started)
        h.QueueFile = queueFile
        h.HoldQueue("NAS", True)
        h.SetClashRule("NAS", "newer")
        Dim waiting = h.Submit({"copy", "C:\a", "\\nas\backup\a"}, JobHost.PlaceQueue, "NAS", "owner", refusal)
        Dim running = h.Submit({"copy", "C:\b", "E:\b"}, JobHost.PlaceLine, "", "owner", refusal)
        Dim finished = h.Submit({"copy", "C:\c", "F:\c"}, JobHost.PlaceNow, "", "owner", refusal)
        h.CompleteForTest(finished.RunId, "Passed", 0)
        Dim text = If(File.Exists(queueFile), File.ReadAllText(queueFile), "")
        Dim savedOk = Global.System.Text.RegularExpressions.Regex.IsMatch(text, """schemaVersion""\s*:\s*1[,}]") AndAlso text.Contains(waiting.RunId) AndAlso text.Contains(running.RunId) AndAlso
                      Not text.Contains(finished.RunId) AndAlso Global.System.Text.RegularExpressions.Regex.IsMatch(text, """clashRule""\s*:\s*""newer""") AndAlso
                      Not File.Exists(queueFile & ".tmp")
        check("jobhost:queue-saved-every-change", savedOk, $"{text.Length} chars, waiting={text.Contains(waiting.RunId)} running={text.Contains(running.RunId)} done={text.Contains(finished.RunId)}")

        ' A new start of the tray program: the waiting job waits again under its own run id, the cut-off one comes back
        ' as a continuation, the queue keeps its hold and rule, and nothing starts by itself.
        Dim before = started.Count
        Dim h2 = FakeHost(scratch, started)
        h2.QueueFile = queueFile
        Dim back = h2.LoadQueue()
        Dim w2 = h2.Find(waiting.RunId)
        Dim cont = h2.Jobs().FirstOrDefault(Function(j) j.RunId <> waiting.RunId)
        Dim nas = h2.Queues().FirstOrDefault(Function(q) q.Name = "NAS")
        Dim reloadOk = back = 2 AndAlso w2 IsNot Nothing AndAlso w2.State = JobHost.StateQueued AndAlso w2.WaitsForOwner AndAlso w2.Restored AndAlso
                       w2.Origin = "script" AndAlso cont IsNot Nothing AndAlso cont.Args.Contains("--resume") AndAlso cont.WaitsForOwner AndAlso
                       cont.State = JobHost.StateQueued AndAlso started.Count = before AndAlso nas IsNot Nothing AndAlso nas.Held AndAlso nas.ClashRule = "newer"
        Dim ownerStart = cont IsNot Nothing AndAlso h2.StartNow(cont.RunId, byOwner:=True) AndAlso cont.State = JobHost.StateRunning
        check("jobhost:queue-reload", reloadOk AndAlso ownerStart,
              $"back={back} waiting={If(w2 Is Nothing, "-", w2.State & "/" & w2.WaitsForOwner.ToString())} cont={If(cont Is Nothing, "-", String.Join(" ", cont.Args))} started={started.Count - before} owner start={ownerStart}")

        ' A newer schema (another FileDO build sharing the state folder) is neither read nor overwritten.
        Dim newerFile = Path.Combine(scratch, "state-newer", JobHost.QueueFileName)
        Directory.CreateDirectory(Path.GetDirectoryName(newerFile))
        Const NewerText As String = "{""schemaVersion"": 99, ""jobs"": [{""runId"": ""j20261217000000-0000abcd"", ""state"": ""waiting"", ""args"": [""copy"", ""C:\\a"", ""E:\\a""]}]}"
        File.WriteAllText(newerFile, NewerText)
        Dim h3 = FakeHost(scratch, started)
        h3.QueueFile = newerFile
        Dim newerBack = h3.LoadQueue()
        h3.Submit({"copy", "C:\d", "E:\d"}, JobHost.PlaceLine, "", "owner", refusal)
        check("jobhost:queue-newer-schema", newerBack = 0 AndAlso h3.QueueFileIsNewer AndAlso File.ReadAllText(newerFile) = NewerText,
              $"back={newerBack} newer={h3.QueueFileIsNewer}")

        ' The exit: a running job is asked to stop through its stop file (never killed); its Stopped end is kept to
        ' continue; a run whose events say it ended by itself is not brought back.
        Dim h4 = FakeHost(scratch, started)
        h4.QueueFile = Path.Combine(scratch, "state-exit", JobHost.QueueFileName)
        Dim r4 = h4.Submit({"copy", "C:\e", "E:\e"}, JobHost.PlaceLine, "", "owner", refusal)
        Dim w4 = h4.Submit({"copy", "C:\f", "E:\f"}, JobHost.PlaceLine, "", "owner", refusal)
        Dim asked = h4.StopForExit()
        Dim stopFile = File.Exists(r4.StopPath)
        h4.CompleteForTest(r4.RunId, "Stopped", 16)
        Dim exitText = File.ReadAllText(h4.QueueFile)
        Dim keptStopped = exitText.Contains(r4.RunId) AndAlso exitText.Contains("""stopped""") AndAlso exitText.Contains(w4.RunId)
        Dim endedEvents = Path.Combine(scratch, "ended.jsonl")
        File.WriteAllText(endedEvents, "{""kind"":""result"",""data"":{""verdict"":""Passed""}}" & vbLf)
        Dim stoppedEvents = Path.Combine(scratch, "stopped.jsonl")
        File.WriteAllText(stoppedEvents, "{""kind"":""result"",""data"":{""verdict"":""Stopped""}}" & vbLf)
        Dim ends = h4.EndOf(endedEvents, "") & "/" & h4.EndOf(stoppedEvents, "") & "/" & h4.EndOf(Path.Combine(scratch, "none.jsonl"), "")
        check("jobhost:exit-safe-point", asked = 1 AndAlso stopFile AndAlso r4.ExitStopped AndAlso Not w4.ExitStopped AndAlso
                                         w4.State = JobHost.StateQueued AndAlso keptStopped AndAlso ends = "ended/stopped/cut",
              $"asked={asked} stopFile={stopFile} kept={keptStopped} ends={ends}")

        ' The tray's menu: "Stop at a safe point and exit" stands before Exit while the host holds a job.
        Dim withJobs = TrayIcon.MenuKeys(False, 0, 0, 2)
        Dim without = TrayIcon.MenuKeys(False, 0, 0, 0)
        Dim entry = ShellCommands.FindId("jobs.safe-exit")
        Dim label = Localization.T("tray_safe_exit")
        check("jobhost:tray-safe-exit", withJobs(withJobs.Length - 2) = "jobs.safe-exit" AndAlso withJobs(withJobs.Length - 1) = "app.exit" AndAlso Not without.Contains("jobs.safe-exit") AndAlso
                                        entry IsNot Nothing AndAlso entry.Command = ShellCommandId.SafeExit AndAlso label <> "" AndAlso label <> "tray_safe_exit",
              String.Join(",", withJobs) & " | " & label)

        ' FILEDO-1864: a console command is refused and names filedo.exe; every window start stays a window start.
        Dim refused = {New String() {"commands", "--json"}, New String() {"exchange", "devices"}, New String() {"version"},
                       New String() {"--help"}, New String() {"--json"}}
        Dim opened = {New String() {}, New String() {"--disks"}, New String() {"--startup", "--tray"},
                      New String() {"--page", "rail_job_command"}, New String() {"C:\missing\a.fdd"}, New String() {"a.fd-sec"}}
        check("cli:foreign-command-refused",
              refused.All(Function(a) If(Program.ForeignCommandRefusal({"filedo_win.exe"}.Concat(a).ToArray()), "").Contains("filedo.exe")) AndAlso
              opened.All(Function(a) Program.ForeignCommandRefusal({"filedo_win.exe"}.Concat(a).ToArray()) Is Nothing), "")

        ' FILEDO-0424: the installers' --safe-exit switch parses its wait and refuses anything else.
        Dim seDefault = SafeExitCli.Parse({"filedo_win.exe", "--safe-exit"})
        Dim seWait = SafeExitCli.Parse({"filedo_win.exe", "--safe-exit", "--wait", "5"})
        Dim seWaitEq = SafeExitCli.Parse({"filedo_win.exe", "--safe-exit", "--wait=0"})
        Dim seBad = SafeExitCli.Parse({"filedo_win.exe", "--safe-exit", "--wait", "x"})
        Dim seOther = SafeExitCli.Parse({"filedo_win.exe", "--safe-exit", "--now"})
        Dim seNone = SafeExitCli.Parse({"filedo_win.exe", "--selftest"})
        check("install:safe-exit-cli", seDefault IsNot Nothing AndAlso seDefault.Problem Is Nothing AndAlso seDefault.WaitSeconds = SafeExitCli.DefaultWaitSeconds AndAlso
                                       seWait IsNot Nothing AndAlso seWait.WaitSeconds = 5 AndAlso seWait.Problem Is Nothing AndAlso
                                       seWaitEq IsNot Nothing AndAlso seWaitEq.WaitSeconds = 0 AndAlso seWaitEq.Problem Is Nothing AndAlso
                                       seBad IsNot Nothing AndAlso seBad.Problem IsNot Nothing AndAlso seBad.Run() = 10 AndAlso
                                       seOther IsNot Nothing AndAlso seOther.Problem IsNot Nothing AndAlso seNone Is Nothing AndAlso
                                       AppHost.SafeExitMessage <> 0 AndAlso AppHost.SafeExitMessage <> AppHost.ShowShellMessage,
              $"default={seDefault?.WaitSeconds} wait={seWait?.WaitSeconds} eq={seWaitEq?.WaitSeconds}")

        ' The end sound: off by default; on, "done" or "problems" for background and queued jobs, never for Start.
        Dim savedValues = SharedPrefs.ValuesForTest
        If savedValues Is Nothing Then SharedPrefs.ValuesForTest = New Dictionary(Of String, Object)()
        Try
            Dim lineDone As New HostJob With {.Place = JobHost.PlaceLine, .Verdict = "Passed"}
            Dim queueFailed As New HostJob With {.Place = JobHost.PlaceQueue, .Verdict = "Failed"}
            Dim nowDone As New HostJob With {.Place = JobHost.PlaceNow, .Verdict = "Passed"}
            Dim hadValue = SharedPrefs.ValuesForTest.ContainsKey(SharedPrefs.FinishSoundValueName)
            Dim oldValue = If(hadValue, SharedPrefs.ValuesForTest(SharedPrefs.FinishSoundValueName), Nothing)
            SharedPrefs.ValuesForTest.Remove(SharedPrefs.FinishSoundValueName)
            Dim off = TrayIcon.SoundFor(lineDone) Is Nothing
            SharedPrefs.SetFinishSound(True)
            Dim sounds = TrayIcon.SoundFor(lineDone) & "/" & TrayIcon.SoundFor(queueFailed) & "/" & If(TrayIcon.SoundFor(nowDone), "none")
            If hadValue Then SharedPrefs.ValuesForTest(SharedPrefs.FinishSoundValueName) = oldValue Else SharedPrefs.ValuesForTest.Remove(SharedPrefs.FinishSoundValueName)
            check("jobhost:end-sound", off AndAlso sounds = "done/problems/none", $"off by default={off} on={sounds}")
        Finally
            SharedPrefs.ValuesForTest = savedValues
        End Try
    End Sub

    ' FILEDO-0486: the four change-of-mind verbs of the pipe and the queue list of `job list`.
    Private Sub CheckChangeOfMindVerbs(check As Action(Of String, Boolean, String), scratch As String, started As List(Of String))
        Dim refusal As String = Nothing
        Dim h = FakeHost(Path.Combine(scratch, "mind"), started)

        ' The request lines Commander writes are read against the shipped manifest; with the switch of rule 13 off the
        ' four verbs pass only from FileDO's own Commander.
        Dim hostDir = Path.Combine(scratch, "dist", "bin")
        Dim commander = Path.Combine(hostDir, "filedo_commander.exe")
        Dim savedSwitch = ShellSettings.AcceptsRestrictedCommands()
        ShellSettings.SetAcceptsRestrictedCommands(False)
        Try
            Dim read = ""
            Dim ok = True
            For Each pair In New String()() {
                    New String() {"job start", """--id"",""x"""},
                    New String() {"job continue", """--id"",""x"""},
                    New String() {"job move", """--id"",""x"",""--queue"",""NAS"""},
                    New String() {"job hold", """--queue"",""NAS"",""--off"""}}
                Dim line = "{""schemaVersion"":1,""command"":""" & pair(0) & """,""args"":[" & pair(1) & "],""requestId"":""t2"",""origin"":""owner""}"
                Dim req As CommandRequest = Nothing
                Dim problem = AppCommands.ReadRequest(line, AppCommands.Manifest(), req)
                Dim gate = If(req Is Nothing, problem, AppCommands.Gate(req.Spec, False, req.Args))
                Dim own = req IsNot Nothing AndAlso JobHost.OwnCommanderJob(req.Command, req.Options, commander, hostDir)
                Dim other = req IsNot Nothing AndAlso JobHost.OwnCommanderJob(req.Command, req.Options, Path.Combine(hostDir, "pwsh.exe"), hostDir)
                If req Is Nothing OrElse gate Is Nothing OrElse gate.Reason <> "switch-off" OrElse Not own OrElse other Then ok = False
                read &= $"{pair(0)}: {If(gate Is Nothing, "let through", gate.Reason)} own={own} other={other}; "
            Next
            check("jobhost:mind-requests-and-gate", ok, read)
        Finally
            ShellSettings.SetAcceptsRestrictedCommands(savedSwitch)
        End Try

        ' `job start`: a waiting job starts now; asked again it says so.
        Dim w1 = h.Submit({"copy", "C:\a", "E:\a"}, JobHost.PlaceLine, "", "owner", refusal, scratch)
        Dim w2 = h.Submit({"copy", "C:\b", "E:\b"}, JobHost.PlaceLine, "", "owner", refusal)
        Dim waited = w2.State = JobHost.StateQueued
        Dim startedNow = AppCommands.StartOneJob(h, w2.RunId, False)
        Dim twice = AppCommands.StartOneJob(h, w2.RunId, False)
        check("jobhost:mind-start", waited AndAlso startedNow.ExitCode = 0 AndAlso CStr(startedNow.Data("outcome")) = "started" AndAlso
                                    w2.State = JobHost.StateRunning AndAlso CStr(twice.Data("outcome")) = "already-running",
              $"{startedNow.Message} | {twice.Message}")

        ' `job continue`: only a stopped job; with --resume, in the same folder, never "owner" for another caller.
        Dim running = AppCommands.ContinueOneJob(h, w2.RunId, False)
        h.StopJob(w1.RunId)
        h.CompleteForTest(w1.RunId, "Stopped", 16)
        Dim cont = AppCommands.ContinueOneJob(h, w1.RunId, False)
        Dim again = If(cont.Data Is Nothing, Nothing, h.Find(CStr(cont.Data("runId"))))
        check("jobhost:mind-continue", running.ExitCode = 10 AndAlso running.Reason = "bad-argument" AndAlso cont.Status = "accepted" AndAlso
                                       again IsNot Nothing AndAlso again.RunId <> w1.RunId AndAlso again.Args.Contains("--resume") AndAlso
                                       again.Origin = "script" AndAlso again.WorkingDir = scratch AndAlso CStr(cont.Data("eventsPath")) = again.EventsPath,
              If(again Is Nothing, cont.Message, String.Join(" ", again.Args) & " origin=" & again.Origin))
        Dim dashed = h.Submit({"copy", "C:\d", "F:\d", "--", "x"}, JobHost.PlaceNow, "", "owner", refusal)
        h.StopJob(dashed.RunId)
        h.CompleteForTest(dashed.RunId, "Stopped", 16)
        Dim resumed = h.ContinueJob(dashed.RunId, byOwner:=True)
        check("jobhost:mind-resume-before-dash", resumed IsNot Nothing AndAlso resumed.Args.IndexOf("--resume") >= 0 AndAlso
                                                 resumed.Args.IndexOf("--resume") < resumed.Args.IndexOf("--"),
              If(resumed Is Nothing, "none", String.Join(" ", resumed.Args)))

        ' `job hold` and `job move`: a waiting job goes into a held queue, a queue with no job is listed, the release
        ' starts the job.
        Dim heldOn = AppCommands.HoldNamedQueue(h, "NAS", False)
        AppCommands.HoldNamedQueue(h, "Idle", False)
        h.SetClashRule("Idle", "newer")
        Dim w3 = h.Submit({"copy", "C:\c", "E:\c"}, JobHost.PlaceLine, "", "owner", refusal)
        Dim moved = AppCommands.MoveOneJob(h, w3.RunId, "nas")
        Dim card = If(File.Exists(w3.CardPath), File.ReadAllText(w3.CardPath), "")
        check("jobhost:mind-move", moved.ExitCode = 0 AndAlso CStr(moved.Data("queue")) = "NAS" AndAlso CStr(moved.Data("state")) = "queued" AndAlso
                                   w3.Place = JobHost.PlaceQueue AndAlso Text.RegularExpressions.Regex.IsMatch(card, """queue""\s*:\s*""NAS""") AndAlso
                                   AppCommands.MoveOneJob(h, w2.RunId, "NAS").Reason = "bad-argument",
              $"{moved.Message} | {w3.State} {w3.Place} {w3.QueueName}")
        Dim queues = AppCommands.QueuesData(h)
        Dim idle = queues.FirstOrDefault(Function(q) CStr(q("name")) = "Idle")
        check("jobhost:mind-queue-list", queues.Count = 2 AndAlso idle IsNot Nothing AndAlso CBool(idle("held")) AndAlso CStr(idle("clashRule")) = "newer",
              String.Join(", ", queues.Select(Function(q) $"{q("name")}:{q("held")}:{q("clashRule")}")))
        Dim released = AppCommands.HoldNamedQueue(h, "nas", True)
        check("jobhost:mind-hold-release", CBool(heldOn.Data("held")) AndAlso released.ExitCode = 0 AndAlso Not CBool(released.Data("held")) AndAlso
                                           CStr(released.Data("queue")) = "NAS" AndAlso w3.State = JobHost.StateRunning,
              $"{heldOn.Message} | {released.Message} | {w3.State}")

        ' Refusals: an unknown run, an empty id, a bad queue name.
        Dim answers = New CommandResponse() {
            AppCommands.StartOneJob(h, "no-such-run", True), AppCommands.ContinueOneJob(h, "no-such-run", True),
            AppCommands.MoveOneJob(h, "no-such-run", "NAS"), AppCommands.StartOneJob(h, "", True),
            AppCommands.MoveOneJob(h, w3.RunId, "bad/name"), AppCommands.HoldNamedQueue(h, "bad/name", False)}
        Dim got = String.Join(" ", answers.Select(Function(a) $"{a.ExitCode}:{a.Reason}"))
        check("jobhost:mind-refusals", got = "11:unknown-run 11:unknown-run 11:unknown-run 10:bad-argument 10:bad-argument 10:bad-argument", got)

        ' A job that waits for the owner: another caller cannot release it, the owner's start does.
        Dim admin = h.Submit({"vd", "mount", "X:\disk.fdd"}, JobHost.PlaceNow, "", "script", refusal)
        Dim denied = AppCommands.StartOneJob(h, admin.RunId, False)
        Dim stillWaits = admin.State = JobHost.StateQueued AndAlso admin.WaitsForOwner
        Dim allowed = AppCommands.StartOneJob(h, admin.RunId, True)
        check("jobhost:mind-owner-only", stillWaits AndAlso denied.ExitCode = 12 AndAlso denied.Reason = "needs-person" AndAlso
                                         allowed.ExitCode = 0 AndAlso admin.State = JobHost.StateRunning,
              $"{denied.Reason} waits={stillWaits} then {admin.State}")
    End Sub

    ' ---- Real runs of filedo.exe on a scratch folder -----------------------------------------------------------------

    Private Function RealHost(scratch As String) As JobHost
        Dim h As New JobHost With {.RunsDir = Path.Combine(scratch, "runs")}
        Directory.CreateDirectory(h.RunsDir)
        Return h
    End Function

    Private Function WaitDone(h As JobHost, job As HostJob, seconds As Integer, Optional until As Func(Of Boolean) = Nothing) As Boolean
        Dim deadline = DateTime.Now.AddSeconds(seconds)
        While DateTime.Now < deadline
            h.Tick()
            If job.State = JobHost.StateDone Then Return True
            If until IsNot Nothing AndAlso until() Then Return True
            Thread.Sleep(100)
        End While
        Return False
    End Function

    Private Sub PumpFor(ms As Integer)
        Dim frame As New System.Windows.Threading.DispatcherFrame()
        Dim t As New System.Windows.Threading.DispatcherTimer(TimeSpan.FromMilliseconds(Math.Max(10, ms)),
                                                              System.Windows.Threading.DispatcherPriority.Background,
                                                              Sub() frame.Continue = False,
                                                              System.Windows.Threading.Dispatcher.CurrentDispatcher)
        t.Start()
        System.Windows.Threading.Dispatcher.PushFrame(frame)
        t.Stop()
    End Sub

    ' `filedo job run` from a second process lands in a held queue of this host. The row listens on this session's command
    ' pipe only when no FileDO window program of the session holds it, so a test job never reaches the person's tray; then
    ' it says it did not run, and the fast row `jobhost:job-run-request` still proves the request line.
    Private Sub CheckJobRunFromSecondProcess(check As Action(Of String, Boolean, String), cli As String, folder As String)
        Const Row = "jobhost:real-job-run-second-process"
        Dim h = RealHost(Path.GetDirectoryName(folder))
        h.HoldQueue("SelfTest", True)
        JobHost.Current = h
        Dim listener As CommandListener = Nothing
        Try
            ' The self-test has no application host, so the real handler (AppCommands.Execute) answers "busy" to every verb.
            ' The row proves the `job run` path itself: it calls RunJob, the handler's own job-run branch, without the host gate.
            listener = New CommandListener(AppCommands.PipeName(), AppCommands.Manifest(),
                                           Function(request As CommandRequest) As CommandResponse
                                               If request.Spec.Name = "job run" Then Return AppCommands.RunJob(request)
                                               Return CommandResponse.Busy("self-test: only job run is served")
                                           End Function,
                                           System.Windows.Threading.Dispatcher.CurrentDispatcher)
        Catch ex As Exception
            check(Row, True, "not run here: a FileDO window program of this session holds the command pipe (" & ex.GetType().Name & ")")
            Return
        End Try
        Dim output = ""
        Dim code = -1
        Try
            Dim psi As New ProcessStartInfo(cli) With {.UseShellExecute = False, .CreateNoWindow = True, .RedirectStandardOutput = True}
            For Each a In {"job", "run", "--place", "queue", "--queue", "SelfTest", "--origin", "agent", "--json", "--", "hash", folder}
                psi.ArgumentList.Add(a)
            Next
            Using p = Process.Start(psi)
                Dim read = p.StandardOutput.ReadToEndAsync()
                Dim sw = Stopwatch.StartNew()
                While Not p.HasExited AndAlso sw.ElapsedMilliseconds < 20000
                    PumpFor(15)
                End While
                If Not p.HasExited Then
                    Try
                        p.Kill(True)
                    Catch
                    End Try
                End If
                p.WaitForExit(2000)
                code = p.ExitCode
                output = If(read.Wait(2000), read.Result, "").Trim()
            End Using
        Catch ex As Exception
            output = "threw " & ex.GetType().Name
        Finally
            listener.StopListening(500)
        End Try
        Dim jobs = h.Jobs()
        Dim landed = code = 0 AndAlso jobs.Count = 1 AndAlso jobs(0).QueueName = "SelfTest" AndAlso jobs(0).State = JobHost.StateQueued AndAlso
                     jobs(0).Origin = "agent" AndAlso output.Contains(jobs(0).RunId)
        check(Row, landed, $"exit={code} jobs={jobs.Count} {output}")
        h.StopAll()
    End Sub

    ' FILEDO-0422: a real copy is outside the kill-on-close group; the exit stops it at a safe point (no file of the
    ' copy half-written under its real name), the saved queue brings it back at the next start as a continuation that
    ' waits for the owner, and the owner's start finishes the copy. A copy that ended before the stop reached it is
    ' not brought back.
    Private Sub CheckSafeExitReal(check As Action(Of String, Boolean, String), scratch As String)
        Dim src = Path.Combine(scratch, "exit-src")
        Dim dst = Path.Combine(scratch, "exit-dst")
        Directory.CreateDirectory(src)
        Dim block(32 * 1024 - 1) As Byte 
        For i = 0 To 2999
            block(0) = CByte(i Mod 256)
            File.WriteAllBytes(Path.Combine(src, $"g{i:0000}.bin"), block)
        Next
        Dim names = Directory.GetFiles(src).Select(Function(f) Path.GetFileName(f)).ToList()
        Dim queueFile = Path.Combine(scratch, "state-real", JobHost.QueueFileName)
        Dim refusal As String = Nothing
        Dim h = RealHost(scratch)
        h.QueueFile = queueFile
        Dim job = h.Submit({"copy", src, dst}, JobHost.PlaceLine, "", "owner", refusal)
        WaitDone(h, job, 30, Function() Directory.Exists(dst) AndAlso Directory.GetFiles(dst).Length > 0)
        Dim outside = job.Proc IsNot Nothing AndAlso Not ChildJob.Holds(job.Proc)
        h.StopForExit()
        Dim ended = WaitDone(h, job, 60)
        Dim half = If(Directory.Exists(dst), names.Where(Function(n) File.Exists(Path.Combine(dst, n)) AndAlso New FileInfo(Path.Combine(dst, n)).Length <> block.Length).Count(), 0)
        Dim h2 = RealHost(scratch)
        h2.QueueFile = queueFile
        Dim back = h2.LoadQueue()
        Dim cont = h2.Jobs().FirstOrDefault()
        Dim waitsOwner = cont IsNot Nothing AndAlso cont.WaitsForOwner AndAlso cont.State = JobHost.StateQueued AndAlso cont.Args.Contains("--resume")
        Dim contDone = True
        If cont IsNot Nothing Then
            h2.StartNow(cont.RunId, byOwner:=True)
            contDone = WaitDone(h2, cont, 120) AndAlso (cont.Verdict = "Passed" OrElse cont.Verdict = "Done")
        End If
        Dim complete = names.All(Function(n) File.Exists(Path.Combine(dst, n)) AndAlso File.ReadAllBytes(Path.Combine(dst, n))(0) = File.ReadAllBytes(Path.Combine(src, n))(0))
        Dim stoppedPath = job.Verdict = "Stopped" AndAlso back = 1 AndAlso waitsOwner
        Dim endedPath = (job.Verdict = "Passed" OrElse job.Verdict = "Done") AndAlso back = 0
        check("jobhost:real-exit-safe-point", outside AndAlso ended AndAlso half = 0 AndAlso (stoppedPath OrElse endedPath) AndAlso contDone AndAlso complete,
              $"outside group={outside} first={job.Verdict} half-written={half} back={back} continuation={If(cont Is Nothing, "-", cont.Verdict)} complete={complete}")
    End Sub

    Private Sub RunRealChecks(check As Action(Of String, Boolean, String), scratch As String)
        Dim cli = CliRunner.LocateCLI()
        If Not File.Exists(cli) Then
            check("jobhost:real-runs", False, "filedo.exe not found beside the window program")
            Return
        End If
        Dim savedState = Environment.GetEnvironmentVariable("FILEDO_STATE_DIR")
        Environment.SetEnvironmentVariable("FILEDO_STATE_DIR", Path.Combine(scratch, "state"))
        Try
            ' Stop, then continue: the second run copies only what the first did not.
            Dim src = Path.Combine(scratch, "src")
            Dim dst = Path.Combine(scratch, "dst")
            Directory.CreateDirectory(src)
            Dim block(256 * 1024 - 1) As Byte
            For i = 0 To 79
                block(0) = CByte(i)
                File.WriteAllBytes(Path.Combine(src, $"f{i:000}.bin"), block)
            Next
            Dim h = RealHost(scratch)
            Dim refusal As String = Nothing
            Dim first = h.Submit({"copy", src, dst}, JobHost.PlaceLine, "", "owner", refusal)
            WaitDone(h, first, 30, Function() Directory.Exists(dst) AndAlso Directory.GetFiles(dst).Length > 0)
            h.StopJob(first.RunId)
            Dim firstDone = WaitDone(h, first, 60)
            Dim names = Directory.GetFiles(src).Select(Function(f) Path.GetFileName(f)).ToList()
            Dim present = If(Directory.Exists(dst), names.Where(Function(n) File.Exists(Path.Combine(dst, n)) AndAlso New FileInfo(Path.Combine(dst, n)).Length = block.Length).Count(), 0)
            Dim second = If(first.Verdict = "Stopped", h.ContinueJob(first.RunId, byOwner:=True), Nothing)
            Dim secondDone = second Is Nothing OrElse WaitDone(h, second, 120)
            Dim complete = names.All(Function(n) File.Exists(Path.Combine(dst, n)) AndAlso File.ReadAllBytes(Path.Combine(dst, n))(0) = File.ReadAllBytes(Path.Combine(src, n))(0))
            Dim copiedKey = If(second Is Nothing, Nothing, second.Numbers.Keys.FirstOrDefault(Function(k) k = "copied" OrElse k = "filesCopied" OrElse k = "files_copied"))
            Dim notTwice = second Is Nothing OrElse copiedKey Is Nothing OrElse second.Numbers(copiedKey) = (names.Count - present).ToString(CultureInfo.InvariantCulture)
            check("jobhost:real-stop-continue", firstDone AndAlso secondDone AndAlso complete AndAlso notTwice AndAlso
                                                (second Is Nothing OrElse second.Verdict = "Passed" OrElse second.Verdict = "Done"),
                  $"first={first.Verdict} present={present}/{names.Count} second={If(second Is Nothing, "-", second.Verdict & " " & If(copiedKey, "no-count") & "=" & If(copiedKey Is Nothing, "", second.Numbers(copiedKey)))} complete={complete}")

            ' A locked file names its holder after the bounded wait. A move: copy reads such a file through a shadow copy.
            Dim lockedFile = Path.Combine(scratch, "locked.bin")
            File.WriteAllBytes(lockedFile, block)
            Using holdOpen As New FileStream(lockedFile, FileMode.Open, FileAccess.ReadWrite, FileShare.None)
                Dim lj = h.Submit({"move", lockedFile, Path.Combine(scratch, "lockdst"), "--yes", "--retry-locked", "2s"}, JobHost.PlaceNow, "", "owner", refusal)
                Dim ended = WaitDone(h, lj, 60)
                check("jobhost:real-locked-holder", ended AndAlso lj.Verdict <> "Passed" AndAlso lj.Holder <> "",
                      $"verdict={lj.Verdict} holder={lj.Holder}")
            End Using

            CheckJobRunFromSecondProcess(check, cli, src)
            CheckSafeExitReal(check, scratch)
        Finally
            Environment.SetEnvironmentVariable("FILEDO_STATE_DIR", savedState)
        End Try
    End Sub

End Module
