Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Threading
Imports System.Windows.Threading

' Self-tests for FILEDO-0435: doc2html, CyrFlip, Share Manager and read-only OneClickRunner / CyrFlip scenarios
' on the My programs frame. Runs headlessly against fake program copies in the scratch folder.
Friend Module SelfTestProgramsExtra

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    ' Pumps the WPF dispatcher until an async panel navigation completes (mirrors SelfTestFdsec.WaitFor).
    Private Function WaitFor(done As Func(Of Boolean), Optional seconds As Integer = 5) As Boolean
        Dim watch = Stopwatch.StartNew()
        Do Until done()
            If watch.Elapsed.TotalSeconds > seconds Then Return False
            Dispatcher.CurrentDispatcher.Invoke(Sub()
                                                End Sub, DispatcherPriority.Background)
            Thread.Sleep(20)
        Loop
        Return True
    End Function

    Private Function Fake(root As String, folder As String, exe As String) As String
        Dim dir = Path.Combine(root, folder)
        Directory.CreateDirectory(dir)
        Dim p = Path.Combine(dir, exe)
        File.WriteAllBytes(p, Array.Empty(Of Byte)())
        Return p
    End Function

    Friend Sub Run(root As String)
        Dim area = Path.Combine(root, "m3-extra")
        Directory.CreateDirectory(area)
        CheckFileKindsAndTwins(area)
        CheckDoc2Html(area)
        CheckCyrFlip(area)
        CheckShareManager(area)
        CheckScenariosReadOnly(area)
    End Sub

    Private Function FullDoc2HtmlProbe() As ProbeResult
        Dim p As New ProbeResult()
        ProgramFinder.ReadManifest("{""schemaVersion"":1,""exe"":""doc-html-translate.exe"",""cliVersion"":""1.0"",""commands"":[" &
            "{""name"":""convert"",""forward"":""never"",""risk"":""leaves-machine"",""args"":[{""name"":""result""}]}," &
            "{""name"":""output status"",""forward"":""never"",""risk"":""reads-user-data"",""args"":[{""name"":""json""},{""name"":""result""}]}]}", p)
        Return p
    End Function

    Private Function FullCyrFlipProbe() As ProbeResult
        Dim p As New ProbeResult()
        ProgramFinder.ReadManifest("{""schemaVersion"":1,""exe"":""CyrFlip.exe"",""cliVersion"":""1.18"",""commands"":[" &
            "{""name"":""status"",""risk"":""safe"",""args"":[{""name"":""json""}]}," &
            "{""name"":""show"",""risk"":""safe"",""args"":[{""name"":""json""}]}," &
            "{""name"":""text convert"",""risk"":""safe"",""args"":[{""name"":""json""}]}," &
            "{""name"":""text flip-case"",""risk"":""safe"",""args"":[{""name"":""json""}]}," &
            "{""name"":""window list"",""forward"":""never"",""risk"":""reads-user-data"",""args"":[{""name"":""json""}]}," &
            "{""name"":""screenshot full"",""forward"":""never"",""risk"":""reads-user-data"",""args"":[{""name"":""json""}]}," &
            "{""name"":""screenshot window"",""forward"":""never"",""risk"":""reads-user-data"",""args"":[{""name"":""json""}]}," &
            "{""name"":""record start"",""risk"":""reads-user-data"",""args"":[{""name"":""json""}]}," &
            "{""name"":""record stop"",""risk"":""safe"",""args"":[{""name"":""json""}]}," &
            "{""name"":""picture sheet"",""forward"":""never"",""risk"":""reads-user-data"",""args"":[{""name"":""json""}]}," &
            "{""name"":""picture compare"",""forward"":""never"",""risk"":""reads-user-data"",""args"":[{""name"":""json""}]}," &
            "{""name"":""picture shrink"",""forward"":""never"",""risk"":""reads-user-data"",""args"":[{""name"":""json""}]}," &
            "{""name"":""picture crop"",""forward"":""never"",""risk"":""reads-user-data"",""args"":[{""name"":""json""}]}," &
            "{""name"":""picture find-text"",""forward"":""never"",""risk"":""reads-user-data"",""args"":[{""name"":""json""}]}," &
            "{""name"":""clipboard send"",""risk"":""leaves-machine"",""args"":[{""name"":""json""}]}," &
            "{""name"":""clipboard-history show"",""risk"":""safe"",""args"":[{""name"":""json""}]}," &
            "{""name"":""note show"",""risk"":""safe"",""args"":[{""name"":""json""}]}," &
            "{""name"":""symbols show"",""risk"":""safe"",""args"":[{""name"":""json""}]}," &
            "{""name"":""startup show"",""risk"":""safe"",""args"":[{""name"":""json""}]}," &
            "{""name"":""keepawake set"",""risk"":""safe"",""args"":[{""name"":""json""}]}," &
            "{""name"":""scenario run"",""risk"":""writes-user-data"",""args"":[{""name"":""json""}]}]}", p)
        Return p
    End Function

    Private Function FullShareProbe() As ProbeResult
        Dim p As New ProbeResult()
        ProgramFinder.ReadManifest("{""schemaVersion"":1,""exe"":""FastMediaSorterCompanion.exe"",""cliVersion"":""1.27"",""commands"":[" &
            "{""name"":""status"",""risk"":""safe"",""args"":[{""name"":""json""}]}," &
            "{""name"":""show"",""risk"":""safe""}," &
            "{""name"":""start"",""risk"":""safe""}," &
            "{""name"":""exchange devices"",""risk"":""reads-user-data"",""args"":[{""name"":""json""}]}," &
            "{""name"":""file send"",""risk"":""leaves-machine"",""args"":[{""name"":""json""},{""name"":""result""}]}," &
            "{""name"":""share add"",""risk"":""leaves-machine"",""args"":[{""name"":""json""}]}," &
            "{""name"":""schedule add"",""risk"":""writes-user-data"",""args"":[{""name"":""json""}]}," &
            "{""name"":""schedule open"",""risk"":""safe""}," &
            "{""name"":""broadcast open"",""risk"":""safe"",""args"":[{""name"":""json""}]}]}", p)
        Return p
    End Function

    Private Function FullFmsProbe() As ProbeResult
        Dim p As New ProbeResult()
        ProgramFinder.ReadManifest("{""schemaVersion"":1,""exe"":""FastMediaSorter_LITE.exe"",""cliVersion"":""1.14"",""commands"":[" &
            "{""name"":""open"",""risk"":""safe"",""args"":[{""name"":""json""}]}," &
            "{""name"":""picture sheet"",""forward"":""never"",""risk"":""writes-user-data"",""args"":[{""name"":""json""}]}," &
            "{""name"":""picture compare"",""forward"":""never"",""risk"":""writes-user-data"",""args"":[{""name"":""json""}]}]}", p)
        Return p
    End Function

    Private Function MakeFound(key As String, exePath As String, probe As ProbeResult) As FoundProgram
        Dim f As New FoundProgram With {
            .Program = ProgramFinder.Known().First(Function(k) k.Key = key),
            .InUse = New ProgramCopy With {.Path = exePath, .Source = CopySource.PathDir, .Callable = True},
            .Probe = If(probe, New ProbeResult())
        }
        f.Copies.Add(f.InUse)
        Return f
    End Function

    ' 1. Every function appears only for its matching file kinds and selection counts; CyrFlip twins deduplicate with FMS_Win.
    Private Sub CheckFileKindsAndTwins(area As String)
        Dim work = Path.Combine(area, "kinds")
        Directory.CreateDirectory(Path.Combine(work, "sub"))
        For Each fn In {"book.epub", "doc.pdf", "p1.jpg", "p2.png", "song.mp3", "vault.fd-sec", "notes.txt", "bin.dat"}
            File.WriteAllText(Path.Combine(work, fn), fn)
        Next
        ' Pre-create a finished doc2html result folder beside book.epub to prove the "converted already" menu mark.
        Dim convertedDir = Path.Combine(work, "book")
        Directory.CreateDirectory(convertedDir)
        File.WriteAllText(Path.Combine(convertedDir, ".doc-html-translate.json"),
                          "{""complete"":{""completed"":true,""entry"":""index.html""}}", New UTF8Encoding(False))

        Dim store As New SettingsStore(Path.Combine(area, "kinds-settings"), "SELFTEST-PC")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim w As New CommanderWindow(store)
        w.ProgramsInline = True
        w.CloseAnswerForTest = Function() "keep"
        Try
            Dim fFms = MakeFound("fms", Fake(area, "bin", "FastMediaSorter_LITE.exe"), FullFmsProbe())
            Dim fShare = MakeFound("sharemanager", Fake(area, "bin", "FastMediaSorterCompanion.exe"), FullShareProbe())
            Dim fCyr = MakeFound("cyrflip", Fake(area, "bin", "CyrFlip.exe"), FullCyrFlipProbe())
            Dim fDoc = MakeFound("doc2html", Fake(area, "bin", "doc-html-translate.exe"), FullDoc2HtmlProbe())
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {fFms, fShare, fCyr, fDoc}, Nothing)

            Dim mk = Function(n As String, isDir As Boolean) New PanelItem(n, 10, DateTime.Now, isDir) With {.Marked = True}
            Dim oneBook = ActionContext.ForSelection(work, {mk("book.epub", False)}, Nothing)
            Dim oneSecret = ActionContext.ForSelection(work, {mk("vault.fd-sec", False)}, Nothing)
            Dim twoPhotos = ActionContext.ForSelection(work, {mk("p1.jpg", False), mk("p2.png", False)}, Nothing)
            Dim oneSong = ActionContext.ForSelection(work, {mk("song.mp3", False)}, Nothing)
            Dim oneFolder = ActionContext.ForSelection(work, {mk("sub", True)}, Nothing)
            Dim oneBin = ActionContext.ForSelection(work, {mk("bin.dat", False)}, Nothing)

            Dim mBook = w.ProgramMenuItems(oneBook)
            Dim mSecret = w.ProgramMenuItems(oneSecret)
            Dim mPhotos = w.ProgramMenuItems(twoPhotos)
            Dim mSong = w.ProgramMenuItems(oneSong)
            Dim mFolder = w.ProgramMenuItems(oneFolder)
            Dim mBin = w.ProgramMenuItems(oneBin)

            Dim bookIds = mBook.Select(Function(x) x.ActionId).ToList()
            Dim bookStatusText = mBook.FirstOrDefault(Function(x) x.ActionId = "prog.doc2html.status")?.Text
            Dim secretIds = mSecret.Select(Function(x) x.ActionId).ToList()
            Dim photoIds = mPhotos.Select(Function(x) x.ActionId).ToList()
            Dim songIds = mSong.Select(Function(x) x.ActionId).ToList()
            Dim folderIds = mFolder.Select(Function(x) x.ActionId).ToList()
            Dim binIds = mBin.Select(Function(x) x.ActionId).ToList()

            Check("programs435:doc2html-book-and-already-mark",
                  bookIds.Contains("prog.doc2html.open") AndAlso bookIds.Contains("prog.doc2html.convert") AndAlso
                  bookIds.Contains("prog.doc2html.translate") AndAlso bookIds.Contains("prog.doc2html.status") AndAlso
                  bookIds.Contains("prog.doc2html.viewer") AndAlso Not bookIds.Contains("prog.doc2html.secret") AndAlso
                  Not bookIds.Contains("prog.sharemanager.broadcast") AndAlso
                  bookStatusText = CommanderText.T("prog.doc2html.already", "en"),
                  String.Join(",", bookIds) & " | status=" & If(bookStatusText, "-"))

            Check("programs435:fdsec-only-secret-action",
                  secretIds.Contains("prog.doc2html.secret") AndAlso Not secretIds.Contains("prog.doc2html.convert") AndAlso
                  Not secretIds.Contains("prog.doc2html.open") AndAlso Not binIds.Contains("prog.doc2html.secret"),
                  String.Join(",", secretIds))

            ' Two photos: twins (sheet, compare) appear once (from FMS_Win by default); CyrFlip keeps shrink/findText/layout/case.
            Check("programs435:photos-twins-once-and-cyrflip-actions",
                  photoIds.Contains("prog.fms.sheet") AndAlso Not photoIds.Contains("prog.cyrflip.sheet") AndAlso
                  photoIds.Contains("prog.fms.compare") AndAlso Not photoIds.Contains("prog.cyrflip.compare") AndAlso
                  photoIds.Contains("prog.cyrflip.shrink") AndAlso photoIds.Contains("prog.cyrflip.findText") AndAlso
                  Not photoIds.Contains("prog.cyrflip.crop") AndAlso Not photoIds.Contains("prog.cyrflip.sendFile") AndAlso
                  photoIds.Contains("prog.sharemanager.send"),
                  String.Join(",", photoIds))

            ' Switching twin preference to CyrFlip moves both twins in context menu while FMS_Win stays in command list.
            store.SharedPart.SetString(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, "cyrflip")
            store.SharedPart.SetString(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinCompare, "cyrflip")
            Dim mPhotosCyr = w.ProgramMenuItems(twoPhotos).Select(Function(x) x.ActionId).ToList()
            Dim cmdPhotos = w.CommandListRows(twoPhotos).Select(Function(r) r.Item1.Id).ToList()
            Check("programs435:cyrflip-twin-preference",
                  mPhotosCyr.Contains("prog.cyrflip.sheet") AndAlso Not mPhotosCyr.Contains("prog.fms.sheet") AndAlso
                  mPhotosCyr.Contains("prog.cyrflip.compare") AndAlso Not mPhotosCyr.Contains("prog.fms.compare") AndAlso
                  cmdPhotos.Contains("prog.fms.sheet") AndAlso cmdPhotos.Contains("prog.cyrflip.sheet"))

            ' Audio file gets broadcast; folder gets share/backup/broadcast/screenshot/record; binary file gets send/layout/case only.
            Check("programs435:media-folder-binary-scopes",
                  songIds.Contains("prog.sharemanager.broadcast") AndAlso songIds.Contains("prog.cyrflip.sendFile") AndAlso
                  folderIds.Contains("prog.sharemanager.shareFolder") AndAlso folderIds.Contains("prog.sharemanager.nightlyBackup") AndAlso
                  folderIds.Contains("prog.sharemanager.broadcast") AndAlso folderIds.Contains("prog.cyrflip.screenshot") AndAlso
                  folderIds.Contains("prog.cyrflip.record") AndAlso Not folderIds.Contains("prog.sharemanager.send") AndAlso
                  binIds.Contains("prog.sharemanager.send") AndAlso binIds.Contains("prog.cyrflip.sendFile") AndAlso
                  Not binIds.Contains("prog.sharemanager.broadcast") AndAlso Not binIds.Contains("prog.doc2html.convert"),
                  "song=" & String.Join(",", songIds) & " | folder=" & String.Join(",", folderIds))
        Finally
            w.Close()
        End Try
    End Sub

    ' 2. doc2html: sequential queue convert, paid translation cost-limit guard, status jump, viewer hand-off, .fd-sec child-only env password.
    Private Sub CheckDoc2Html(area As String)
        Dim work = Path.Combine(area, "doc2html")
        Dim resultFolder = Path.Combine(work, "a")
        Directory.CreateDirectory(resultFolder)
        File.WriteAllText(Path.Combine(work, "a.epub"), "a")
        File.WriteAllText(Path.Combine(work, "b.pdf"), "b")
        File.WriteAllText(Path.Combine(work, "secret.fd-sec"), "enc")
        File.WriteAllText(Path.Combine(resultFolder, "index.html"), "<html></html>")

        Dim store As New SettingsStore(Path.Combine(area, "doc-settings"), "SELFTEST-PC")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim w As New CommanderWindow(store)
        Dim sink As New RecordingSink() With {.Folder = area}
        w.JobSink = sink
        w.Runs = New RunStore(Path.Combine(area, "doc-runs"))
        w.ProgramsInline = True
        w.CloseAnswerForTest = Function() "keep"
        Try
            Dim fmsExe = Fake(area, "doc-bin", "FastMediaSorter_LITE.exe")
            Dim docExe = Fake(area, "doc-bin", "doc-html-translate.exe")
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {
                MakeFound("fms", fmsExe, FullFmsProbe()),
                MakeFound("doc2html", docExe, FullDoc2HtmlProbe())
            }, Nothing)
            w.LeftHost.NavigateTo(work)
            w.SetActive(False)

            Dim mk = Function(n As String) New PanelItem(n, 10, DateTime.Now, False) With {.Marked = True}
            Dim twoDocs = ActionContext.ForSelection(work, {mk("a.epub"), mk("b.pdf")}, Nothing)
            Dim oneDoc = ActionContext.ForSelection(work, {mk("a.epub")}, Nothing)
            Dim oneSecret = ActionContext.ForSelection(work, {mk("secret.fd-sec")}, Nothing)

            ' Background sequential convert: one job with 2 steps, no --json flag (not advertised on convert).
            w.Doc2HtmlConvertPromptForTest = Function(cnt, defFolder, enter) New Doc2HtmlConvertOptions With {
                .OutputFolder = "", .Choice = New JobChoice With {.Place = JobPlace.Queue, .QueueName = "Books"}}
            w.RunAction(w.Actions.Find("prog.doc2html.convert"), twoDocs)
            Dim convReq = sink.Requests.LastOrDefault()
            Check("programs435:doc2html-convert-queue",
                  convReq IsNot Nothing AndAlso convReq.Place = JobPlace.Queue AndAlso convReq.QueueName = "Books" AndAlso
                  convReq.External IsNot Nothing AndAlso convReq.External.Steps.Count = 2 AndAlso
                  Not convReq.External.PassJsonFlag AndAlso convReq.External.PassResultFlag AndAlso
                  convReq.External.Steps(0).Contains("--noopen") AndAlso convReq.External.Steps(1).Contains("--noopen"))

            ' Paid translation WITHOUT positive cost limit MUST refuse to start (zero job submitted).
            Dim beforePaid = sink.Requests.Count
            w.ActiveHost.InfoText.Text = ""
            w.Doc2HtmlTranslatePromptForTest = Function(enter) New Doc2HtmlTranslateOptions With {
                .UsePaidGoogle = True, .MaxCostUsd = 0, .SourceLang = "en", .TargetLang = "ru",
                .Choice = New JobChoice With {.Place = JobPlace.Start}}
            w.RunAction(w.Actions.Find("prog.doc2html.translate"), oneDoc)
            Dim refusedZero = sink.Requests.Count = beforePaid AndAlso
                              w.ActiveHost.InfoText.Text.Contains("cost limit", StringComparison.OrdinalIgnoreCase)

            ' Paid translation WITH positive cost limit submits --google --max-cost 2.5.
            w.Doc2HtmlTranslatePromptForTest = Function(enter) New Doc2HtmlTranslateOptions With {
                .UsePaidGoogle = True, .MaxCostUsd = 2.5, .SourceLang = "en", .TargetLang = "ru",
                .Choice = New JobChoice With {.Place = JobPlace.Background}}
            w.RunAction(w.Actions.Find("prog.doc2html.translate"), oneDoc)
            Dim paidReq = If(sink.Requests.Count > beforePaid, sink.Requests.Last(), Nothing)

            ' Local Ollama translation submits --ollama without --max-cost.
            w.Doc2HtmlTranslatePromptForTest = Function(enter) New Doc2HtmlTranslateOptions With {
                .UsePaidGoogle = False, .OllamaModel = "gemma3:12b", .SourceLang = "en", .TargetLang = "ru",
                .Choice = New JobChoice With {.Place = JobPlace.Start}}
            w.RunAction(w.Actions.Find("prog.doc2html.translate"), oneDoc)
            Dim localReq = sink.Requests.Last()
            Check("programs435:doc2html-translate-cost-guard-and-local",
                  refusedZero AndAlso
                  paidReq IsNot Nothing AndAlso paidReq.External.Steps(0).Contains("--google") AndAlso
                  paidReq.External.Steps(0).Contains("--max-cost") AndAlso paidReq.External.Steps(0).Contains("2.5") AndAlso
                  localReq.External.Steps(0).Contains("--ollama") AndAlso Not localReq.External.Steps(0).Contains("--google"),
                  w.ActiveHost.InfoText.Text)

            ' Status check jumps panel to outputDir; viewer call passes --open-with viewer --viewer-path <fms>.
            Dim seenViewerArgs As List(Of String) = Nothing
            w.ProgramCallRunner = Function(exe, args, pj, pr, wd)
                                      If args.Count >= 2 AndAlso args(0) = "output" AndAlso args(1) = "status" Then
                                          Dim esc = resultFolder.Replace("\", "\\")
                                          Return ProgramFunctions.ClassifyReply(0, "{""status"":""done"",""exitCode"":0,""data"":{""exists"":true,""complete"":true,""outputDir"":""" & esc & """,""entryFile"":""" & esc & "\\index.html""}}", "")
                                      End If
                                      If args.Count >= 1 AndAlso args(0) = "convert" Then seenViewerArgs = args.ToList()
                                      Return New ProgramCallReply With {.ExitCode = 0}
                                  End Function
            w.RunAction(w.Actions.Find("prog.doc2html.status"), oneDoc)
            Dim jumpedOk = WaitFor(Function() String.Equals(w.ActiveHost.View.Folder, resultFolder, StringComparison.OrdinalIgnoreCase))
            w.RunAction(w.Actions.Find("prog.doc2html.viewer"), oneDoc)
            Check("programs435:doc2html-status-jump-and-viewer",
                  jumpedOk AndAlso seenViewerArgs IsNot Nothing AndAlso
                  seenViewerArgs.Contains("--open-with") AndAlso seenViewerArgs.Contains("viewer") AndAlso
                  seenViewerArgs.Contains("--viewer-path") AndAlso seenViewerArgs.Contains(fmsExe) AndAlso
                  Not seenViewerArgs.Contains("--noopen"),
                  "folder=" & If(w.ActiveHost.View.Folder, "<null>") & " pending=" & If(w.ActiveHost.View.PendingFolder, "<null>") &
                  " viewer=" & If(seenViewerArgs Is Nothing, "<null>", String.Join(" ", seenViewerArgs)))

            ' .fd-sec secret page: password passed ONLY in child-only env var, NEVER in args, process env or command history.
            Const testSecret = "S3cr3t!Pass#435"
            Dim seenSecretArgs As List(Of String) = Nothing
            Dim seenEnvVal As String = Nothing
            Dim seenEnvKey As String = Nothing
            w.SecretPassword = Function(p) testSecret
            w.ProgramCallWithEnvRunner = Function(exe, args, pj, pr, wd, env)
                                             seenSecretArgs = args.ToList()
                                             If env IsNot Nothing AndAlso env.Count = 1 Then
                                                 Dim kv = env.First()
                                                 seenEnvKey = kv.Key
                                                 seenEnvVal = kv.Value
                                             End If
                                             Return New ProgramCallReply With {.ExitCode = 0}
                                         End Function
            w.RunAction(w.Actions.Find("prog.doc2html.secret"), oneSecret)
            Dim leakedInArgs = seenSecretArgs IsNot Nothing AndAlso seenSecretArgs.Any(Function(a) a.Contains(testSecret))
            Dim leakedInEnv = Not String.IsNullOrEmpty(seenEnvKey) AndAlso Environment.GetEnvironmentVariable(seenEnvKey) IsNot Nothing
            Dim leakedInHistory = w.Commands.Lines.Any(Function(h) h.Contains(testSecret))
            Check("programs435:doc2html-secret-env-only",
                  seenSecretArgs IsNot Nothing AndAlso seenSecretArgs.Contains("--fdsec-password-env") AndAlso
                  Not String.IsNullOrEmpty(seenEnvKey) AndAlso seenSecretArgs.Contains(seenEnvKey) AndAlso
                  seenEnvVal = testSecret AndAlso Not leakedInArgs AndAlso Not leakedInEnv AndAlso Not leakedInHistory)
        Finally
            w.Close()
        End Try
    End Sub

    ' 3. CyrFlip: layout/case preview + FileDO one-undo rename chain, screenshot, recording line + Stop, shrink/crop/find-text/sendFile/keepAwake.
    Private Sub CheckCyrFlip(area As String)
        Dim work = Path.Combine(area, "cyrflip")
        Dim outDir = Path.Combine(area, "cyrflip-out")
        Directory.CreateDirectory(work)
        Directory.CreateDirectory(outDir)
        File.WriteAllText(Path.Combine(work, "ghbdtn.txt"), "hello")
        File.WriteAllText(Path.Combine(work, "hELLO.JPG"), "img")
        File.WriteAllText(Path.Combine(work, "p1.png"), "p1")
        File.WriteAllText(Path.Combine(work, "p2.png"), "p2")

        Dim store As New SettingsStore(Path.Combine(area, "cyr-settings"), "SELFTEST-PC")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim w As New CommanderWindow(store)
        Dim sink As New RecordingSink() With {.Folder = area}
        w.JobSink = sink
        w.Runs = New RunStore(Path.Combine(area, "cyr-runs"))
        w.ProgramsInline = True
        w.CloseAnswerForTest = Function() "keep"
        Try
            Dim cyrExe = Fake(area, "cyr-bin", "CyrFlip.exe")
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {MakeFound("cyrflip", cyrExe, FullCyrFlipProbe())}, Nothing)
            w.LeftHost.NavigateTo(work)
            w.SetActive(False)

            Dim calls As New List(Of String)()
            w.ProgramCallRunner = Function(exe, args, pj, pr, wd)
                                      calls.Add(String.Join(" ", args))
                                      If args.Count >= 2 AndAlso args(0) = "text" AndAlso args(1) = "convert" Then
                                          Dim idx = args.IndexOf("--text")
                                          Dim src = If(idx >= 0 AndAlso idx + 1 < args.Count, args(idx + 1), "")
                                          Dim mapped = If(src = "ghbdtn", "привет", src)
                                          Return ProgramFunctions.ClassifyReply(0, "{""status"":""done"",""exitCode"":0,""data"":{""text"":""" & mapped & """,""changed"":true}}", "")
                                      End If
                                      If args.Count >= 2 AndAlso args(0) = "text" AndAlso args(1) = "flip-case" Then
                                          Dim idx = args.IndexOf("--text")
                                          Dim src = If(idx >= 0 AndAlso idx + 1 < args.Count, args(idx + 1), "")
                                          Dim flipped = New String(src.Select(Function(ch) If(Char.IsUpper(ch), Char.ToLowerInvariant(ch), Char.ToUpperInvariant(ch))).ToArray())
                                          Return ProgramFunctions.ClassifyReply(0, "{""status"":""done"",""exitCode"":0,""data"":{""text"":""" & flipped & """,""changed"":true}}", "")
                                      End If
                                      If args.Count >= 2 AndAlso args(0) = "picture" AndAlso args(1) = "find-text" Then
                                          Dim idx = args.IndexOf("--in")
                                          Dim hit = idx >= 0 AndAlso idx + 1 < args.Count AndAlso args(idx + 1).EndsWith("p1.png", StringComparison.OrdinalIgnoreCase)
                                          Return ProgramFunctions.ClassifyReply(0, "{""status"":""done"",""exitCode"":0,""data"":{""found"":" & If(hit, "true", "false") & ",""count"":" & If(hit, "2", "0") & "}}", "")
                                      End If
                                      If args.Count >= 2 AndAlso args(0) = "record" AndAlso args(1) = "stop" Then
                                          Return ProgramFunctions.ClassifyReply(0, "{""status"":""done"",""exitCode"":0,""data"":{""savedTo"":""" & Path.Combine(work, "rec.mp4").Replace("\", "\\") & """}}", "")
                                      End If
                                      Return ProgramFunctions.ClassifyReply(0, "{""status"":""done"",""exitCode"":0,""data"":{""same"":false,""differentPercent"":7.5,""widthA"":800,""heightA"":600,""widthB"":800,""heightB"":600}}", "")
                                  End Function

            ' Layout fix: previews ghbdtn.txt -> привет.txt (keeping .txt), submits ONE FileDO RenameBatch plan (one undo).
            Dim previewed As List(Of RenamePreviewRow) = Nothing
            Dim submittedPlan As RunPlan = Nothing
            w.LayoutRenamePromptForTest = Function(title, rows)
                                              previewed = rows
                                              Return rows
                                          End Function
            w.RenameBatchSubmitForTest = Sub(plan) submittedPlan = plan
            Dim mk = Function(n As String) New PanelItem(n, 10, DateTime.Now, False) With {.Marked = True}
            w.RunAction(w.Actions.Find("prog.cyrflip.fixLayout"), ActionContext.ForSelection(work, {mk("ghbdtn.txt")}, Nothing))
            Dim layoutOk = previewed IsNot Nothing AndAlso previewed.Count = 1 AndAlso previewed(0).NewName = "привет.txt" AndAlso
                           submittedPlan IsNot Nothing AndAlso submittedPlan.Kind = RunKind.Rename AndAlso submittedPlan.Steps.Count = 1 AndAlso
                           submittedPlan.Steps(0)(0) = "move" AndAlso submittedPlan.Steps(0)(2).EndsWith("привет.txt", StringComparison.Ordinal)

            ' CapsLock fix: hELLO.JPG -> Hello.jpg via one FileDO RenameBatch plan.
            submittedPlan = Nothing
            w.RunAction(w.Actions.Find("prog.cyrflip.flipCase"), ActionContext.ForSelection(work, {mk("hELLO.JPG")}, Nothing))
            Check("programs435:cyrflip-layout-and-capslock-rename-one-undo",
                  layoutOk AndAlso submittedPlan IsNot Nothing AndAlso submittedPlan.Steps.Count = 1 AndAlso
                  submittedPlan.Steps(0)(2).EndsWith("Hello.jpg", StringComparison.Ordinal))

            ' Recording: starts at once, shows elapsed-time line with Stop button, Stop calls `record stop` and hides line.
            w.CapturePromptForTest = Function(isRec, wins, defOut) New CaptureOptions With {.UseWindow = False, .Format = "mp4", .OutputFile = Path.Combine(work, "rec.mp4")}
            w.RunAction(w.Actions.Find("prog.cyrflip.record"), ActionContext.ForSelection(work, Array.Empty(Of PanelItem)(), Nothing))
            Dim recVisible = w.RecordingActive AndAlso w.RecordingLine.Visibility = Visibility.Visible AndAlso w.RecordingLineText.Contains("rec.mp4")
            w.StopCyrFlipRecording()
            Dim recStopped = Not w.RecordingActive AndAlso w.RecordingLine.Visibility = Visibility.Collapsed AndAlso
                             calls.Any(Function(c) c.StartsWith("record start", StringComparison.Ordinal)) AndAlso
                             calls.Any(Function(c) c.StartsWith("record stop", StringComparison.Ordinal))
            Check("programs435:cyrflip-record-line-and-stop", recVisible AndAlso recStopped, w.RecordingLineText)

            ' Screenshot, crop, compare (CyrFlip differentPercent), OCR find-text, shrink job, sheet job, sendFile job, keep-awake.
            w.RunAction(w.Actions.Find("prog.cyrflip.screenshot"), ActionContext.ForSelection(work, Array.Empty(Of PanelItem)(), Nothing))
            w.CropPromptForTest = Function(defOut) New PictureCropOptions With {.X = 10, .Y = 20, .Width = 200, .Height = 150, .OutputFile = Path.Combine(outDir, "p1-crop.png")}
            w.RunAction(w.Actions.Find("prog.cyrflip.crop"), ActionContext.ForSelection(work, {mk("p1.png")}, Nothing))
            Dim results As New List(Of String)()
            w.OnProgramResultForTest = Sub(title, lines) results.Add(String.Join("; ", lines))
            w.RunAction(w.Actions.Find("prog.cyrflip.compare"), ActionContext.ForSelection(work, {mk("p1.png"), mk("p2.png")}, Nothing))
            w.FindTextPromptForTest = Function() "invoice"
            w.RunAction(w.Actions.Find("prog.cyrflip.findText"), ActionContext.ForSelection(work, {mk("p1.png"), mk("p2.png")}, Nothing))
            w.ShrinkPromptForTest = Function(defDir, enter) New PictureShrinkOptions With {.DestinationFolder = outDir, .WidthPx = 1024, .Choice = New JobChoice With {.Place = JobPlace.Background}}
            w.RunAction(w.Actions.Find("prog.cyrflip.shrink"), ActionContext.ForSelection(work, {mk("p1.png"), mk("p2.png")}, Nothing))
            w.SheetPromptForTest = Function(defOut, enter) New PictureSheetOptions With {.OutputFile = Path.Combine(outDir, "sheet.png"), .Choice = New JobChoice With {.Place = JobPlace.Start}}
            w.RunAction(w.Actions.Find("prog.cyrflip.sheet"), ActionContext.ForSelection(work, {mk("p1.png"), mk("p2.png")}, Nothing))
            ' Keep-awake toggle turns on, refreshes while jobs are active, and clears when toggled off.
            w.RunAction(w.Actions.Find("prog.cyrflip.keepAwake"), ActionContext.ForSelection(work, Array.Empty(Of PanelItem)(), Nothing))
            w.RunAction(w.Actions.Find("prog.cyrflip.sendFile"), ActionContext.ForSelection(work, {mk("p1.png")}, Nothing))
            w.RunAction(w.Actions.Find("prog.cyrflip.keepAwake"), ActionContext.ForSelection(work, Array.Empty(Of PanelItem)(), Nothing))

            Dim sheetReq = sink.Requests.FirstOrDefault(Function(r) r.External IsNot Nothing AndAlso r.External.Verb = "picture sheet")
            Dim shrinkReq = sink.Requests.FirstOrDefault(Function(r) r.External IsNot Nothing AndAlso r.External.Verb = "picture shrink")
            Dim sendReq = sink.Requests.FirstOrDefault(Function(r) r.External IsNot Nothing AndAlso r.External.Verb = "clipboard send")
            Check("programs435:cyrflip-picture-ocr-send-keepawake",
                  calls.Any(Function(c) c.StartsWith("screenshot full", StringComparison.Ordinal)) AndAlso
                  calls.Any(Function(c) c.StartsWith("picture crop", StringComparison.Ordinal)) AndAlso
                  results.Any(Function(r) r.Contains("7.5%") OrElse r.Contains((7.5).ToString("0.0", System.Globalization.CultureInfo.CurrentCulture) & "%")) AndAlso
                  results.Any(Function(r) r.Contains("p1.png") AndAlso Not r.Contains("p2.png")) AndAlso
                  shrinkReq IsNot Nothing AndAlso shrinkReq.External.Steps.Count = 2 AndAlso
                  sheetReq IsNot Nothing AndAlso sheetReq.External.Steps(0).Any(Function(a) a.Contains(";")) AndAlso
                  sendReq IsNot Nothing AndAlso sendReq.External.Steps(0).Contains("--file") AndAlso
                  calls.Any(Function(c) c.StartsWith("keepawake set --system true", StringComparison.Ordinal)) AndAlso
                  calls.Any(Function(c) c.StartsWith("keepawake set --system false", StringComparison.Ordinal)))

            ' Corner clipboard history, quick notes and symbols call their safe CyrFlip show verbs.
            w.RunAction(w.Actions.Find("prog.cyrflip.history"), ActionContext.ForSelection(work, Array.Empty(Of PanelItem)(), Nothing))
            w.RunAction(w.Actions.Find("prog.cyrflip.notes"), ActionContext.ForSelection(work, Array.Empty(Of PanelItem)(), Nothing))
            w.RunAction(w.Actions.Find("prog.cyrflip.symbols"), ActionContext.ForSelection(work, Array.Empty(Of PanelItem)(), Nothing))
            w.RunAction(w.Actions.Find("prog.cyrflip.startup"), ActionContext.ForSelection(work, Array.Empty(Of PanelItem)(), Nothing))
            Check("programs1295:cyrflip-history-notes-symbols",
                  calls.Any(Function(c) c.StartsWith("clipboard-history show", StringComparison.Ordinal)) AndAlso
                  calls.Any(Function(c) c.StartsWith("note show", StringComparison.Ordinal)) AndAlso
                  calls.Any(Function(c) c.StartsWith("symbols show", StringComparison.Ordinal)) AndAlso
                  calls.Any(Function(c) c.StartsWith("startup show", StringComparison.Ordinal)))
        Finally
            w.Close()
        End Try
    End Sub

    ' 4. Share Manager: online devices first, send job without --wait ending as "Stored, the phone picks it up.", shareFolder, nightlyBackup, broadcast.
    Private Sub CheckShareManager(area As String)
        Dim work = Path.Combine(area, "share")
        Dim backupDest = Path.Combine(area, "share-backup")
        Directory.CreateDirectory(work)
        Directory.CreateDirectory(backupDest)
        File.WriteAllText(Path.Combine(work, "f1.txt"), "1")
        File.WriteAllText(Path.Combine(work, "f2.txt"), "2")

        Dim store As New SettingsStore(Path.Combine(area, "share-settings"), "SELFTEST-PC")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim w As New CommanderWindow(store)
        Dim sink As New RecordingSink() With {.Folder = area}
        w.JobSink = sink
        w.Runs = New RunStore(Path.Combine(area, "share-runs"))
        w.ProgramsInline = True
        w.CloseAnswerForTest = Function() "keep"
        Try
            Dim shareExe = Fake(area, "share-bin", "FastMediaSorterCompanion.exe")
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {MakeFound("sharemanager", shareExe, FullShareProbe())}, Nothing)
            w.LeftHost.NavigateTo(work)
            w.SetActive(False)

            Dim calls As New List(Of String)()
            w.ProgramCallRunner = Function(exe, args, pj, pr, wd)
                                      calls.Add(String.Join(" ", args))
                                      If args.Count >= 2 AndAlso args(0) = "exchange" AndAlso args(1) = "devices" Then
                                          Return ProgramFunctions.ClassifyReply(0,
                                              "{""status"":""done"",""exitCode"":0,""data"":{""devices"":[" &
                                              "{""deviceId"":""self"",""name"":""This PC"",""product"":""FMS_Win"",""online"":true,""thisDevice"":true}," &
                                              "{""deviceId"":""pc2"",""name"":""Alpha PC"",""product"":""FMS_Win"",""online"":false,""thisDevice"":false}," &
                                              "{""deviceId"":""ph1"",""name"":""My Phone"",""product"":""FMS_Android"",""online"":true,""thisDevice"":false}]}}", "")
                                      End If
                                      Return New ProgramCallReply With {.ExitCode = 0}
                                  End Function

            ' The Devices menu names Share Manager's devices, not this PC, the ones online first (FILEDO-1149).
            Dim manager = w.ShareManagerMenuItem(w.LeftHost)
            Dim named = If(manager Is Nothing, "", String.Join(",", manager.Items.OfType(Of MenuItem)().Select(Function(m) TryCast(m.Tag, ShareDeviceInfo)?.DeviceId)))
            Check("programs1149:devices-menu", named = "ph1,pc2" AndAlso CommanderWindow.IsComputerName("SZAMEDIA") AndAlso
                  Not CommanderWindow.IsComputerName("Galaxy S21+ 5G"), named)

            Dim offeredDevices As IList(Of ShareDeviceInfo) = Nothing
            w.ShareDevicePromptForTest = Function(devs, enter)
                                             offeredDevices = devs
                                             Return New ShareSendOptions With {.Device = devs(0), .Choice = New JobChoice With {.Place = JobPlace.Background}}
                                         End Function
            Dim mk = Function(n As String) New PanelItem(n, 10, DateTime.Now, False) With {.Marked = True}
            w.RunAction(w.Actions.Find("prog.sharemanager.send"), ActionContext.ForSelection(work, {mk("f1.txt"), mk("f2.txt")}, Nothing))
            Dim sendReq = sink.Requests.LastOrDefault()
            Dim eventsFile = Path.Combine(area, "t" & sink.Requests.Count.ToString(CultureInfo.InvariantCulture) & ".jsonl")
            File.WriteAllText(eventsFile, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Done"",""reason"":""stored""}}" & vbLf, New UTF8Encoding(False))
            w.PollJobs()
            Dim endLine = w.RunLineText

            w.RunAction(w.Actions.Find("prog.sharemanager.shareFolder"), ActionContext.ForSelection(work, Array.Empty(Of PanelItem)(), Nothing))
            w.NightlyBackupPromptForTest = Function(defDest) New NightlyBackupOptions With {.DestinationFolder = backupDest, .DailyTime = "03:30", .KeepCount = 14}
            w.RunAction(w.Actions.Find("prog.sharemanager.nightlyBackup"), ActionContext.ForSelection(work, Array.Empty(Of PanelItem)(), Nothing))
            w.RunAction(w.Actions.Find("prog.sharemanager.broadcast"), ActionContext.ForSelection(work, Array.Empty(Of PanelItem)(), Nothing))

            Check("programs435:share-send-online-first-and-stored",
                  offeredDevices IsNot Nothing AndAlso offeredDevices.Count = 2 AndAlso offeredDevices(0).DeviceId = "ph1" AndAlso offeredDevices(0).Online AndAlso
                  sendReq IsNot Nothing AndAlso sendReq.External IsNot Nothing AndAlso sendReq.External.Verb = "file send" AndAlso
                  Not sendReq.External.Steps(0).Contains("--wait") AndAlso
                  endLine.Contains("Stored, the phone picks it up.", StringComparison.Ordinal),
                  endLine)
            Check("programs435:share-folder-backup-broadcast",
                  calls.Any(Function(c) c.StartsWith("share add ", StringComparison.Ordinal)) AndAlso
                  calls.Any(Function(c) c.StartsWith("schedule add --action backup", StringComparison.Ordinal) AndAlso c.Contains("--daily 03:30")) AndAlso
                  calls.Any(Function(c) c.StartsWith("broadcast open --path ", StringComparison.Ordinal)))
        Finally
            w.Close()
        End Try
    End Sub

    ' 5. Scenarios: SCENARIO-FILE rules 7-11 (read-only hash check, corrupt files skipped/counted/named, SPECIAL_YTDLP, never runs on read,
    '    buttons on My programs bar, legacy OneClickRunner /run:<guid> vs CyrFlip scenario run --id).
    Private Sub CheckScenariosReadOnly(area As String)
        Dim ocrDir = Path.Combine(area, "ocr-scenarios")
        Dim cyrDir = Path.Combine(area, "cyr-scenarios")
        Directory.CreateDirectory(ocrDir)
        Directory.CreateDirectory(cyrDir)

        Const idValid = "11111111-2222-3333-4444-555555555555"
        Const idYt = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
        Const idCyr = "99999999-8888-7777-6666-555555555555"

        File.WriteAllText(Path.Combine(ocrDir, "ok.xml"),
            "<?xml version=""1.0"" encoding=""utf-8""?><AppItem><Id>" & idValid & "</Id><Name>My Tool</Name><Path>calc.exe</Path><Order>1</Order><FutureField>ignored</FutureField></AppItem>",
            New UTF8Encoding(False))
        File.WriteAllText(Path.Combine(ocrDir, "yt.xml"),
            "<?xml version=""1.0"" encoding=""utf-8""?><AppItem><Id>" & idYt & "</Id><Name>Download Video</Name><Path>SPECIAL_YTDLP</Path><Order>2</Order></AppItem>",
            New UTF8Encoding(False))
        File.WriteAllText(Path.Combine(ocrDir, "bad-type.xml"),
            "<?xml version=""1.0"" encoding=""utf-8""?><AppItem><Id>22222222-2222-3333-4444-555555555555</Id><Name>Bad</Name><Type>Script</Type></AppItem>",
            New UTF8Encoding(False))
        File.WriteAllText(Path.Combine(ocrDir, "bad-bool.xml"),
            "<?xml version=""1.0"" encoding=""utf-8""?><AppItem><Id>33333333-2222-3333-4444-555555555555</Id><Name>BadBool</Name><RunAsAdmin>True</RunAsAdmin></AppItem>",
            New UTF8Encoding(False))
        File.WriteAllText(Path.Combine(ocrDir, "truncated.xml"),
            "<AppItem><Name>Cut", New UTF8Encoding(False))
        File.WriteAllText(Path.Combine(cyrDir, "cyr.xml"),
            "<?xml version=""1.0""?><AppItem><Id>" & idCyr & "</Id><Name>Cyr Action</Name><Path>notepad.exe</Path><Order>0</Order></AppItem>",
            New UTF8Encoding(False))

        Dim beforeOcr = ScenarioReader.FolderHashes(ocrDir)
        Dim beforeCyr = ScenarioReader.FolderHashes(cyrDir)

        Dim store As New SettingsStore(Path.Combine(area, "scen-settings"), "SELFTEST-PC")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim w As New CommanderWindow(store)
        w.ProgramsInline = True
        w.CloseAnswerForTest = Function() "keep"
        w.ScenarioFoldersForTest = Tuple.Create(ocrDir, cyrDir)
        Try
            Dim launched As New List(Of String)()
            Dim called As New List(Of String)()
            w.HandOffStart = Sub(psi) launched.Add(Path.GetFileName(psi.FileName) & " " & String.Join(" ", psi.ArgumentList))
            w.ProgramCallRunner = Function(exe, args, pj, pr, wd)
                                      called.Add(Path.GetFileName(exe) & " " & String.Join(" ", args))
                                      Return New ProgramCallReply With {.ExitCode = 0}
                                  End Function

            ' Legacy OneClickRunner (no manifest) + CyrFlip with scenario run.
            Dim fOcr = MakeFound("oneclickrunner", Fake(area, "scen-bin", "OneClickRunner.exe"), New ProbeResult())
            Dim fCyr = MakeFound("cyrflip", Fake(area, "scen-bin", "CyrFlip.exe"), FullCyrFlipProbe())
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {fOcr, fCyr}, Nothing)

            Dim afterOcr = ScenarioReader.FolderHashes(ocrDir)
            Dim afterCyr = ScenarioReader.FolderHashes(cyrDir)
            Dim hashesSame = beforeOcr.Count = afterOcr.Count AndAlso
                             beforeOcr.All(Function(kv) afterOcr.ContainsKey(kv.Key) AndAlso afterOcr(kv.Key) = kv.Value) AndAlso
                             beforeCyr.Count = afterCyr.Count AndAlso
                             beforeCyr.All(Function(kv) afterCyr.ContainsKey(kv.Key) AndAlso afterCyr(kv.Key) = kv.Value)

            Dim ytLoaded = w.LoadedScenarios.FirstOrDefault(Function(s) s.Id = Guid.Parse(idYt))
            Dim skippedNames = w.ScenarioProblems.Select(Function(p) p.FileName).ToList()
            Dim subBar = w.BuildScenariosSubBar()

            ' Importing never ran anything!
            Dim nothingRanOnRead = launched.Count = 0 AndAlso called.Count = 0

            ' Now launch one legacy OneClickRunner scenario (/run:<guid>) and one CyrFlip scenario (scenario run --id <guid>).
            w.RunAction(w.Actions.Find(CommanderWindow.ScenarioActionPrefix & "oneclickrunner." & idValid))
            w.RunAction(w.Actions.Find(CommanderWindow.ScenarioActionPrefix & "cyrflip." & idCyr))

            Check("programs435:scenarios-readonly-hash-and-corrupt-skipped",
                  hashesSame AndAlso nothingRanOnRead AndAlso
                  w.LoadedScenarios.Count = 3 AndAlso ytLoaded IsNot Nothing AndAlso ytLoaded.Type = ScenarioType.YtDlp AndAlso
                  w.ScenarioProblems.Count = 3 AndAlso skippedNames.Contains("bad-type.xml") AndAlso
                  skippedNames.Contains("bad-bool.xml") AndAlso skippedNames.Contains("truncated.xml") AndAlso
                  subBar IsNot Nothing AndAlso subBar.Items.Count = 3,
                  $"loaded={w.LoadedScenarios.Count} skipped={String.Join(",", skippedNames)}")

            Check("programs435:scenarios-launch-legacy-and-cyrflip",
                  launched.SequenceEqual({"OneClickRunner.exe /run:" & idValid}) AndAlso
                  called.Any(Function(c) c = "CyrFlip.exe scenario run --id " & idCyr),
                  String.Join(" | ", launched) & " // " & String.Join(" | ", called))
        Finally
            w.Close()
        End Try
    End Sub

End Module
