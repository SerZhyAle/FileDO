Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text.Json.Nodes
Imports System.Threading.Tasks
Imports System.Windows.Automation
Imports System.Windows.Threading

' Handlers for doc2html, CyrFlip, Share Manager, immediate screen/window recording, keep-awake while jobs run,
' and read-only OneClickRunner / CyrFlip scenarios on the My programs frame (FILEDO-0435).
Partial Public NotInheritable Class CommanderWindow

    Public Const KeepAwakeSetting As String = "programs.cyrflip.keepAwakeWhileJobs"
    Public Const ScenarioActionPrefix As String = "prog.scenario."

    ' Test seams for headless self-tests (FILEDO-0435).
    Friend Property Doc2HtmlConvertPromptForTest As Func(Of Integer, String, JobPlace, Doc2HtmlConvertOptions)
    Friend Property Doc2HtmlTranslatePromptForTest As Func(Of JobPlace, Doc2HtmlTranslateOptions)
    Friend Property LayoutRenamePromptForTest As Func(Of String, List(Of RenamePreviewRow), List(Of RenamePreviewRow))
    Friend Property CapturePromptForTest As Func(Of Boolean, IList(Of CyrFlipWindowInfo), String, CaptureOptions)
    Friend Property ShrinkPromptForTest As Func(Of String, JobPlace, PictureShrinkOptions)
    Friend Property CropPromptForTest As Func(Of String, PictureCropOptions)
    Friend Property FindTextPromptForTest As Func(Of String)
    Friend Property ShareDevicePromptForTest As Func(Of IList(Of ShareDeviceInfo), JobPlace, ShareSendOptions)
    Friend Property NightlyBackupPromptForTest As Func(Of String, NightlyBackupOptions)
    Friend Property RenameBatchSubmitForTest As Action(Of RunPlan)
    ' Item1 = OneClickRunner folder override, Item2 = CyrFlip folder override (Nothing = skip default AppData in tests when set).
    Friend Property ScenarioFoldersForTest As Tuple(Of String, String)

    ' Immediate screen/window recording status line (elapsed time + Stop).
    Private _recLine As DockPanel
    Private _recText As TextBlock
    Private _recStop As Button
    Private _recTimer As DispatcherTimer
    Private _recStarted As DateTime
    Private _recOwner As FoundProgram
    Private _recOutPath As String = ""

    ' Keep-awake coordination while Commander jobs run.
    Private _keepAwakeActive As Boolean
    Private _keepAwakeLastSentUtc As DateTime = DateTime.MinValue

    ' Read-only scenarios loaded from OneClickRunner and CyrFlip folders.
    Private ReadOnly _loadedScenarios As New List(Of SavedScenario)()
    Private ReadOnly _scenarioProblems As New List(Of ScenarioProblem)()

    Friend ReadOnly Property RecordingLine As DockPanel
        Get
            Return _recLine
        End Get
    End Property

    Friend ReadOnly Property RecordingLineText As String
        Get
            Return If(_recText?.Text, "")
        End Get
    End Property

    Friend ReadOnly Property RecordingActive As Boolean
        Get
            Return _recOwner IsNot Nothing
        End Get
    End Property

    Friend ReadOnly Property LoadedScenarios As IReadOnlyList(Of SavedScenario)
        Get
            Return _loadedScenarios
        End Get
    End Property

    Friend ReadOnly Property ScenarioProblems As IReadOnlyList(Of ScenarioProblem)
        Get
            Return _scenarioProblems
        End Get
    End Property

    ' ---- recording status bar ---------------------------------------------------------------------

    Private Function BuildRecordingLine() As UIElement
        _recText = New TextBlock() With {
            .VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(6, 2, 6, 2),
            .TextTrimming = TextTrimming.CharacterEllipsis, .Foreground = Role("TextPrimary")
        }
        AutomationProperties.SetLiveSetting(_recText, AutomationLiveSetting.Polite)
        _recStop = RunButton("run.stop")
        AutomationProperties.SetAutomationId(_recStop, "prog:record-stop")
        AddHandler _recStop.Click, Sub() StopCyrFlipRecording()
        _recLine = New DockPanel() With {.Background = Role("SurfaceRaised"), .Visibility = Visibility.Collapsed, .LastChildFill = True}
        DockPanel.SetDock(_recStop, Dock.Right)
        _recLine.Children.Add(_recStop)
        _recLine.Children.Add(_recText)
        DockPanel.SetDock(_recLine, Dock.Bottom)
        _recTimer = New DispatcherTimer(DispatcherPriority.Background, Dispatcher) With {.Interval = TimeSpan.FromSeconds(1)}
        AddHandler _recTimer.Tick, Sub() UpdateRecordingLine()
        Return _recLine
    End Function

    Private Sub StartRecordingBar(owner As FoundProgram, outPath As String)
        _recOwner = owner
        _recOutPath = If(outPath, "")
        _recStarted = DateTime.UtcNow
        UpdateRecordingLine()
        If _recLine IsNot Nothing Then _recLine.Visibility = Visibility.Visible
        _recTimer?.Start()
    End Sub

    Private Sub UpdateRecordingLine()
        If _recText Is Nothing Then Return
        Dim span = DateTime.UtcNow - _recStarted
        Dim clock = ClockText(span)
        Dim name = Path.GetFileName(_recOutPath)
        _recText.Text = String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.record.going", LanguageCode), name, clock)
    End Sub

    Friend Sub StopCyrFlipRecording()
        Dim owner = _recOwner
        Dim outPath = _recOutPath
        If owner Is Nothing Then Return
        _recOwner = Nothing
        _recOutPath = ""
        _recTimer?.Stop()
        If _recLine IsNot Nothing Then _recLine.Visibility = Visibility.Collapsed
        Dim exe = owner.ExeForVerb("record stop")
        If String.IsNullOrEmpty(exe) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("record stop")
        Dim passRes = owner.Probe.ResultVerbs.Contains("record stop")
        Dim outDir = If(String.IsNullOrEmpty(outPath), "", If(Path.GetDirectoryName(outPath), ""))
        RunProgramWork(
            Function() CallProgramVerb(owner, "record stop", exe, ProgramFunctionsExtra.CyrFlipRecordStopArgs(), passJson, passRes, outDir),
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                Dim saved = ""
                Dim savedNode = TryCast(reply.Data?("savedTo"), JsonValue)
                If savedNode IsNot Nothing Then savedNode.TryGetValue(saved)
                If String.IsNullOrWhiteSpace(saved) Then saved = outPath
                ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.record.saved", LanguageCode), Path.GetFileName(saved)))
                LeftHost.Reread()
                RightHost.Reread()
            End Sub)
    End Sub

    Private Sub CleanupProgramsOnClose()
        _recTimer?.Stop()
        If _keepAwakeActive Then
            Dim cyr = FoundProgramByKey("cyrflip")
            If cyr IsNot Nothing AndAlso cyr.Offers("prog.cyrflip.keepAwake") Then
                SendKeepAwake(cyr, False)
            End If
            _keepAwakeActive = False
        End If
    End Sub

    ' ---- doc2html handlers ------------------------------------------------------------------------

    Private Sub RunDoc2HtmlConvert(owner As FoundProgram, c As ActionContext, presetChoice As JobChoice)
        Dim inputs = c.Paths
        If inputs.Count = 0 Then Return
        Dim options As Doc2HtmlConvertOptions
        If presetChoice IsNot Nothing AndAlso presetChoice.Place <> JobPlace.Start AndAlso Doc2HtmlConvertPromptForTest Is Nothing Then
            options = New Doc2HtmlConvertOptions With {.OutputFolder = "", .Choice = presetChoice}
        ElseIf Doc2HtmlConvertPromptForTest IsNot Nothing Then
            options = Doc2HtmlConvertPromptForTest.Invoke(inputs.Count, "", If(presetChoice?.Place, JobPlace.Start))
            If options IsNot Nothing AndAlso presetChoice IsNot Nothing AndAlso presetChoice.Place <> JobPlace.Start Then
                options.Choice = presetChoice
            End If
        Else
            options = Doc2HtmlConvertPrompt.Ask(Me, inputs.Count, "", JobPlanner.QueueNames(UsedQueues()),
                                                LanguageCode, AddressOf Role, If(presetChoice?.Place, JobPlace.Start))
        End If
        If options Is Nothing Then Return
        Dim payload = ProgramFunctionsExtra.BuildDoc2HtmlConvertJob(owner, inputs, options.OutputFolder, LanguageCode)
        If payload Is Nothing Then Return
        StartProgramJob(owner, payload, inputs, options.Choice, c.Folder)
    End Sub

    Private Sub RunDoc2HtmlTranslate(owner As FoundProgram, c As ActionContext, presetChoice As JobChoice)
        Dim inputs = c.Paths
        If inputs.Count = 0 Then Return
        Dim options As Doc2HtmlTranslateOptions
        If Doc2HtmlTranslatePromptForTest IsNot Nothing Then
            options = Doc2HtmlTranslatePromptForTest.Invoke(If(presetChoice?.Place, JobPlace.Start))
            If options IsNot Nothing AndAlso presetChoice IsNot Nothing AndAlso presetChoice.Place <> JobPlace.Start Then
                options.Choice = presetChoice
            End If
        Else
            options = Doc2HtmlTranslatePrompt.Ask(Me, JobPlanner.QueueNames(UsedQueues()), LanguageCode,
                                                  AddressOf Role, If(presetChoice?.Place, JobPlace.Start))
        End If
        If options Is Nothing Then Return
        If options.UsePaidGoogle AndAlso Not ProgramFunctionsExtra.IsValidPositiveCost(options.MaxCostUsd) Then
            ShowNote(ActiveHost, CommanderText.T("prog.doc2html.needCost", LanguageCode))
            Return
        End If
        Dim payload = ProgramFunctionsExtra.BuildDoc2HtmlTranslateJob(owner, inputs, options, LanguageCode)
        If payload Is Nothing Then
            ShowNote(ActiveHost, CommanderText.T("prog.doc2html.needCost", LanguageCode))
            Return
        End If
        StartProgramJob(owner, payload, inputs, options.Choice, c.Folder)
    End Sub

    Private Sub RunDoc2HtmlStatus(owner As FoundProgram, c As ActionContext)
        If c.Paths.Count <> 1 Then Return
        Dim filePath = c.Paths(0)
        Dim exe = owner.ExeForVerb("output status")
        If String.IsNullOrEmpty(exe) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("output status")
        Dim passRes = owner.Probe.ResultVerbs.Contains("output status")
        RunProgramWork(
            Function() CallProgramVerb(owner, "output status", exe, ProgramFunctionsExtra.Doc2HtmlStatusArgs(filePath), passJson, passRes, c.Folder),
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                Dim existsFlag = False
                Dim existsNode = TryCast(reply.Data?("exists"), JsonValue)
                If existsNode IsNot Nothing Then existsNode.TryGetValue(existsFlag)
                Dim outDir = ""
                Dim outNode = TryCast(reply.Data?("outputDir"), JsonValue)
                If outNode IsNot Nothing Then outNode.TryGetValue(outDir)
                Dim entryFile = ""
                Dim entryNode = TryCast(reply.Data?("entryFile"), JsonValue)
                If entryNode IsNot Nothing Then entryNode.TryGetValue(entryFile)
                If existsFlag AndAlso Not String.IsNullOrWhiteSpace(outDir) AndAlso Directory.Exists(outDir) Then
                    Dim selectName = If(Not String.IsNullOrWhiteSpace(entryFile), Path.GetFileName(entryFile), "index.html")
                    ActiveHost.NavigateTo(outDir, selectName)
                    ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.doc2html.jumped", LanguageCode), outDir))
                Else
                    ShowNote(ActiveHost, CommanderText.T("prog.doc2html.notConverted", LanguageCode))
                End If
            End Sub)
    End Sub

    Private Sub RunDoc2HtmlViewer(owner As FoundProgram, c As ActionContext)
        If c.Paths.Count <> 1 Then Return
        Dim filePath = c.Paths(0)
        Dim exe = owner.ExeForVerb("convert")
        If String.IsNullOrEmpty(exe) Then Return
        Dim fms = FoundProgramByKey("fms")
        Dim viewerExe = If(fms IsNot Nothing AndAlso fms.Installed, fms.InUse.Path, "")
        Dim passJson = owner.Probe.JsonVerbs.Contains("convert")
        Dim passRes = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("convert")
        RunProgramWork(
            Function() CallProgramVerb(owner, "convert", exe, ProgramFunctionsExtra.Doc2HtmlViewerArgs(filePath, viewerExe), passJson, passRes, c.Folder),
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                ShowNote(ActiveHost, CommanderText.T("prog.doc2html.openedViewer", LanguageCode))
            End Sub)
    End Sub

    ' Opens a .fd-sec file as a web page: prompts for password and passes it only in a child-only env var,
    ' never in ArgumentList, CommandHistory or logs.
    Private Sub RunDoc2HtmlSecret(owner As FoundProgram, c As ActionContext)
        If c.Paths.Count <> 1 Then Return
        Dim filePath = c.Paths(0)
        Dim exe = owner.ExeForVerb("convert")
        If String.IsNullOrEmpty(exe) Then Return
        Dim password = If(SecretPassword IsNot Nothing, SecretPassword.Invoke(filePath),
                          SecretPrompt.Ask(Me, Path.GetFileName(filePath), LanguageCode, AddressOf Role))
        If String.IsNullOrEmpty(password) Then Return
        Dim envName = ProgramFunctionsExtra.NewSecretEnvName()
        Dim extraEnv As New Dictionary(Of String, String)(StringComparer.Ordinal) From {{envName, password}}
        Dim passJson = owner.Probe.JsonVerbs.Contains("convert")
        Dim passRes = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("convert")
        Dim args = ProgramFunctionsExtra.Doc2HtmlSecretArgs(filePath, envName)
        RunProgramWork(
            Function()
                If ProgramCallWithEnvRunner IsNot Nothing Then
                    Return ProgramCallWithEnvRunner.Invoke(exe, args, passJson, passRes, c.Folder, extraEnv)
                End If
                Return ProgramFunctions.RunCommand(exe, args, passJson, passRes, c.Folder, ProgramFunctions.DefaultCallTimeoutMs, extraEnv)
            End Function,
            Sub(reply)
                extraEnv.Clear()
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                ShowNote(ActiveHost, CommanderText.T("prog.doc2html.openedSecret", LanguageCode))
            End Sub)
    End Sub

    ' ---- CyrFlip handlers -------------------------------------------------------------------------

    Private Sub RunCyrFlipRename(owner As FoundProgram, c As ActionContext, isFlipCase As Boolean)
        If c.Items.Count = 0 Then Return
        Dim verb = If(isFlipCase, "text flip-case", "text convert")
        Dim exe = owner.ExeForVerb(verb)
        If String.IsNullOrEmpty(exe) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains(verb)
        Dim passRes = owner.Probe.ResultVerbs.Contains(verb)

        Dim convertAll = Function(fromLang As String, toLang As String, ByRef failure As ProgramCallReply) As List(Of RenamePreviewRow)
                             Dim failed As ProgramCallReply = Nothing
                             Dim rows = ProgramFunctionsExtra.BuildRenamePreview(
                                 c.Folder, c.Items,
                                 Function(text)
                                     If failed IsNot Nothing OrElse String.IsNullOrEmpty(text) Then Return text
                                     Dim args = If(isFlipCase, ProgramFunctionsExtra.CyrFlipFlipCaseArgs(text),
                                                   ProgramFunctionsExtra.CyrFlipTextConvertArgs(text, fromLang, toLang))
                                     Dim r = CallProgramVerb(owner, verb, exe, args, passJson, passRes, c.Folder)
                                     If Not r.Ok Then
                                         failed = r
                                         Return text
                                     End If
                                     Dim outText = ""
                                     Dim node = TryCast(r.Data?("text"), JsonValue)
                                     If node IsNot Nothing AndAlso node.TryGetValue(outText) AndAlso outText IsNot Nothing Then Return outText
                                     Return text
                                 End Function,
                                 keepExtension:=Not isFlipCase)
                             failure = failed
                             Return rows
                         End Function

        Dim initialFail As ProgramCallReply = Nothing
        Dim initialRows As List(Of RenamePreviewRow) = Nothing
        Dim finish = Sub()
                         If initialFail IsNot Nothing Then
                             HandleProgramFailure(owner, initialFail)
                             Return
                         End If
                         Dim title = ActionTexts.ActionName(If(isFlipCase, "prog.cyrflip.flipCase", "prog.cyrflip.fixLayout"), LanguageCode).TrimEnd("."c)
                         Dim chosen As List(Of RenamePreviewRow)
                         If LayoutRenamePromptForTest IsNot Nothing Then
                             chosen = LayoutRenamePromptForTest.Invoke(title, initialRows)
                         Else
                             Dim recompute As Func(Of String, String, List(Of RenamePreviewRow)) = Nothing
                             If Not isFlipCase Then
                                 recompute = Function(f, t)
                                                 Dim err As ProgramCallReply = Nothing
                                                 Return convertAll(f, t, err)
                                             End Function
                             End If
                             chosen = LayoutRenamePrompt.Ask(Me, title, initialRows, recompute, LanguageCode, AddressOf Role)
                         End If
                         If chosen Is Nothing Then Return
                         Dim pairs = ProgramFunctionsExtra.RenamePairsOf(chosen)
                         If pairs.Count = 0 Then
                             ShowNote(ActiveHost, CommanderText.T("prog.rename.nothing", LanguageCode))
                             Return
                         End If
                         Dim plan = RunPlanner.RenameBatch(pairs, c.Folder)
                         If RenameBatchSubmitForTest IsNot Nothing Then
                             RenameBatchSubmitForTest.Invoke(plan)
                         Else
                             StartRun(plan)
                         End If
                     End Sub

        If ProgramsInline Then
            initialRows = convertAll("en", "ru", initialFail)
            finish()
        Else
            Task.Run(Sub() initialRows = convertAll("en", "ru", initialFail)).ContinueWith(
                Sub(t) Dispatcher.BeginInvoke(Sub() finish()))
        End If
    End Sub

    Private Function QueryCyrFlipWindows(owner As FoundProgram, workingDir As String) As List(Of CyrFlipWindowInfo)
        If owner Is Nothing OrElse Not owner.Probe.Verbs.Contains("window list") Then Return New List(Of CyrFlipWindowInfo)()
        Dim exe = owner.ExeForVerb("window list")
        If String.IsNullOrEmpty(exe) Then Return New List(Of CyrFlipWindowInfo)()
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("window list")
        Dim passRes = owner.Probe.ResultVerbs.Contains("window list")
        Dim reply = CallProgramVerb(owner, "window list", exe, New List(Of String) From {"window", "list"}, passJson, passRes, workingDir)
        If reply Is Nothing OrElse Not reply.Ok Then Return New List(Of CyrFlipWindowInfo)()
        Return ProgramFunctionsExtra.ParseCyrFlipWindows(reply.Data)
    End Function

    Private Sub RunCyrFlipScreenshot(owner As FoundProgram, c As ActionContext)
        Dim folder = ResolveTargetFolder(c)
        If String.IsNullOrEmpty(folder) OrElse Not Directory.Exists(folder) Then Return
        Dim allowWindow = owner.Probe.Verbs.Contains("screenshot window") AndAlso Not String.IsNullOrEmpty(owner.ExeForVerb("screenshot window"))
        Dim stamp = DateTime.Now.ToString("yyMMdd_HHmmss", CultureInfo.InvariantCulture)
        Dim defaultOut = ProgramFunctions.FreeOutputFile(folder, "screenshot_" & stamp, "png", Nothing, "")

        Dim proceed = Sub(windows As List(Of CyrFlipWindowInfo))
                          Dim opts As CaptureOptions
                          If CapturePromptForTest IsNot Nothing Then
                              opts = CapturePromptForTest.Invoke(False, windows, defaultOut)
                          Else
                              opts = CaptureTargetPrompt.Ask(Me, ActionTexts.ActionName("prog.cyrflip.screenshot", LanguageCode).TrimEnd("."c),
                                                             False, windows, allowWindow, defaultOut, LanguageCode, AddressOf Role)
                          End If
                          If opts Is Nothing OrElse String.IsNullOrWhiteSpace(opts.OutputFile) Then Return
                          Dim outDir = Path.GetDirectoryName(opts.OutputFile)
                          If String.IsNullOrWhiteSpace(outDir) Then outDir = folder
                          Dim outStem = Path.GetFileNameWithoutExtension(opts.OutputFile)
                          If String.IsNullOrWhiteSpace(outStem) Then outStem = "screenshot"
                          Dim outExt = If(Path.GetExtension(opts.OutputFile), ".png").TrimStart("."c)
                          Dim safeOut = ProgramFunctions.FreeOutputFile(outDir, outStem, If(outExt.Length > 0, outExt, "png"), Nothing, "")
                          Dim verb = If(opts.UseWindow AndAlso allowWindow, "screenshot window", "screenshot full")
                          Dim exe = owner.ExeForVerb(verb)
                          If String.IsNullOrEmpty(exe) Then Return
                          Dim args = If(verb = "screenshot window",
                                        ProgramFunctionsExtra.CyrFlipScreenshotWindowArgs(opts.WindowPid, opts.WindowTitle, safeOut),
                                        ProgramFunctionsExtra.CyrFlipScreenshotFullArgs(safeOut))
                          Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains(verb)
                          Dim passRes = owner.Probe.ResultVerbs.Contains(verb)
                          RunProgramWork(
                              Function() CallProgramVerb(owner, verb, exe, args, passJson, passRes, folder),
                              Sub(reply)
                                  If Not reply.Ok Then
                                      HandleProgramFailure(owner, reply)
                                      Return
                                  End If
                                  ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.capture.saved", LanguageCode), Path.GetFileName(safeOut)))
                                  ActiveHost.Reread()
                              End Sub)
                      End Sub

        If ProgramsInline Then
            proceed(If(allowWindow, QueryCyrFlipWindows(owner, folder), New List(Of CyrFlipWindowInfo)()))
        Else
            Task.Run(Function() If(allowWindow, QueryCyrFlipWindows(owner, folder), New List(Of CyrFlipWindowInfo)())).ContinueWith(
                Sub(t) Dispatcher.BeginInvoke(Sub() proceed(If(t.IsFaulted OrElse t.Result Is Nothing, New List(Of CyrFlipWindowInfo)(), t.Result))))
        End If
    End Sub

    Private Sub RunCyrFlipRecord(owner As FoundProgram, c As ActionContext)
        If _recOwner IsNot Nothing Then
            StopCyrFlipRecording()
            Return
        End If
        Dim folder = ResolveTargetFolder(c)
        If String.IsNullOrEmpty(folder) OrElse Not Directory.Exists(folder) Then Return
        Dim exe = owner.ExeForVerb("record start")
        If String.IsNullOrEmpty(exe) Then Return
        Dim stamp = DateTime.Now.ToString("yyMMdd_HHmmss", CultureInfo.InvariantCulture)
        Dim defaultOut = ProgramFunctions.FreeOutputFile(folder, "recording_" & stamp, "mp4", Nothing, "")

        Dim proceed = Sub(windows As List(Of CyrFlipWindowInfo))
                          Dim opts As CaptureOptions
                          If CapturePromptForTest IsNot Nothing Then
                              opts = CapturePromptForTest.Invoke(True, windows, defaultOut)
                          Else
                              opts = CaptureTargetPrompt.Ask(Me, ActionTexts.ActionName("prog.cyrflip.record", LanguageCode).TrimEnd("."c),
                                                             True, windows, windows.Count > 0, defaultOut, LanguageCode, AddressOf Role)
                          End If
                          If opts Is Nothing OrElse String.IsNullOrWhiteSpace(opts.OutputFile) Then Return
                          Dim fmt = If(String.Equals(opts.Format, "gif", StringComparison.OrdinalIgnoreCase), "gif", "mp4")
                          Dim outDir = Path.GetDirectoryName(opts.OutputFile)
                          If String.IsNullOrWhiteSpace(outDir) Then outDir = folder
                          Dim outStem = Path.GetFileNameWithoutExtension(opts.OutputFile)
                          If String.IsNullOrWhiteSpace(outStem) Then outStem = "recording"
                          Dim safeOut = ProgramFunctions.FreeOutputFile(outDir, outStem, fmt, Nothing, "")
                          Dim args = ProgramFunctionsExtra.CyrFlipRecordStartArgs(
                              If(opts.UseWindow, opts.WindowPid, 0),
                              If(opts.UseWindow, opts.WindowTitle, ""),
                              ProgramFunctionsExtra.PrimaryScreenRegion(), fmt, safeOut)
                          Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("record start")
                          Dim passRes = owner.Probe.ResultVerbs.Contains("record start")
                          RunProgramWork(
                              Function()
                                  Dim preflight = CheckRestrictedSwitchStatus(owner, "record start", folder)
                                  If preflight IsNot Nothing Then Return preflight
                                  Return CallProgramVerb(owner, "record start", exe, args, passJson, passRes, folder)
                              End Function,
                              Sub(reply)
                                  If Not reply.Ok Then
                                      HandleProgramFailure(owner, reply)
                                      Return
                                  End If
                                  StartRecordingBar(owner, safeOut)
                              End Sub)
                      End Sub

        If ProgramsInline Then
            proceed(QueryCyrFlipWindows(owner, folder))
        Else
            Task.Run(Function() QueryCyrFlipWindows(owner, folder)).ContinueWith(
                Sub(t) Dispatcher.BeginInvoke(Sub() proceed(If(t.IsFaulted OrElse t.Result Is Nothing, New List(Of CyrFlipWindowInfo)(), t.Result))))
        End If
    End Sub

    Private Sub RunCyrFlipSheet(owner As FoundProgram, c As ActionContext, presetChoice As JobChoice)
        Dim inputs = c.Paths
        If inputs.Count < 2 OrElse inputs.Count > 64 Then Return
        Dim destFolder = DefaultPictureDestinationFolder(c)
        Dim avoid As New HashSet(Of String)(inputs, StringComparer.OrdinalIgnoreCase)
        Dim defaultFile = ProgramFunctions.FreeOutputFile(destFolder, "contact-sheet", "png", avoid, "")
        Dim options As PictureSheetOptions
        If presetChoice IsNot Nothing AndAlso presetChoice.Place <> JobPlace.Start AndAlso SheetPromptForTest Is Nothing Then
            options = New PictureSheetOptions With {.OutputFile = defaultFile, .Choice = presetChoice}
        ElseIf SheetPromptForTest IsNot Nothing Then
            options = SheetPromptForTest.Invoke(defaultFile, If(presetChoice?.Place, JobPlace.Start))
            If options IsNot Nothing AndAlso presetChoice IsNot Nothing AndAlso presetChoice.Place <> JobPlace.Start Then
                options.Choice = presetChoice
            End If
        Else
            options = PictureSheetPrompt.Ask(Me, defaultFile, JobPlanner.QueueNames(UsedQueues()), LanguageCode,
                                             AddressOf Role, If(presetChoice?.Place, JobPlace.Start))
        End If
        If options Is Nothing OrElse String.IsNullOrWhiteSpace(options.OutputFile) Then Return
        Dim payload = ProgramFunctionsExtra.BuildCyrFlipSheetJob(owner, inputs, options.OutputFile, LanguageCode)
        If payload Is Nothing Then Return
        StartProgramJob(owner, payload, inputs, options.Choice, c.Folder)
    End Sub

    Private Sub RunCyrFlipCompare(owner As FoundProgram, c As ActionContext)
        Dim paths = c.Paths
        If paths.Count <> 2 Then Return
        Dim exe = owner.ExeForVerb("picture compare")
        If String.IsNullOrEmpty(exe) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("picture compare")
        Dim passRes = owner.Probe.ResultVerbs.Contains("picture compare")
        RunProgramWork(
            Function() CallProgramVerb(owner, "picture compare", exe, ProgramFunctionsExtra.CyrFlipCompareArgs(paths(0), paths(1)), passJson, passRes, c.Folder),
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                Dim line = ProgramFunctions.FormatCompareResult(reply.Data, LanguageCode)
                If line.Length = 0 AndAlso reply.Message.Length > 0 Then line = reply.Message
                If line.Length > 0 Then
                    ShowNote(ActiveHost, line)
                    ShowProgramResult(ActionTexts.ActionName("prog.cyrflip.compare", LanguageCode), New List(Of String) From {line})
                End If
            End Sub)
    End Sub

    Private Sub RunCyrFlipShrink(owner As FoundProgram, c As ActionContext, presetChoice As JobChoice)
        Dim inputs = c.Paths
        If inputs.Count = 0 Then Return
        Dim defaultDest = DefaultPictureDestinationFolder(c)
        Dim options As PictureShrinkOptions
        If presetChoice IsNot Nothing AndAlso presetChoice.Place <> JobPlace.Start AndAlso ShrinkPromptForTest Is Nothing Then
            options = New PictureShrinkOptions With {.DestinationFolder = defaultDest, .WidthPx = ProgramFunctionsExtra.DefaultShrinkWidth, .Choice = presetChoice}
        ElseIf ShrinkPromptForTest IsNot Nothing Then
            options = ShrinkPromptForTest.Invoke(defaultDest, If(presetChoice?.Place, JobPlace.Start))
            If options IsNot Nothing AndAlso presetChoice IsNot Nothing AndAlso presetChoice.Place <> JobPlace.Start Then
                options.Choice = presetChoice
            End If
        Else
            options = PictureShrinkPrompt.Ask(Me, defaultDest, JobPlanner.QueueNames(UsedQueues()), LanguageCode,
                                              AddressOf Role, If(presetChoice?.Place, JobPlace.Start))
        End If
        If options Is Nothing OrElse String.IsNullOrWhiteSpace(options.DestinationFolder) Then Return
        Dim payload = ProgramFunctionsExtra.BuildCyrFlipShrinkJob(owner, inputs, options.DestinationFolder, options.WidthPx, LanguageCode)
        If payload Is Nothing Then Return
        StartProgramJob(owner, payload, inputs, options.Choice, c.Folder)
    End Sub

    Private Sub RunCyrFlipCrop(owner As FoundProgram, c As ActionContext)
        If c.Paths.Count <> 1 Then Return
        Dim src = c.Paths(0)
        Dim exe = owner.ExeForVerb("picture crop")
        If String.IsNullOrEmpty(exe) Then Return
        Dim destDir = DefaultPictureDestinationFolder(c)
        Dim fmt = ProgramFunctions.ResolveOutputFormat(src, "keep")
        Dim avoid As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase) From {src}
        Dim defaultOut = ProgramFunctions.FreeOutputFile(destDir, Path.GetFileNameWithoutExtension(src), fmt, avoid, "-crop")
        Dim opts = If(CropPromptForTest IsNot Nothing, CropPromptForTest.Invoke(defaultOut),
                      PictureCropPrompt.Ask(Me, defaultOut, LanguageCode, AddressOf Role))
        If opts Is Nothing OrElse String.IsNullOrWhiteSpace(opts.OutputFile) Then Return
        Dim outDir = Path.GetDirectoryName(opts.OutputFile)
        If String.IsNullOrWhiteSpace(outDir) Then outDir = destDir
        Dim outStem = Path.GetFileNameWithoutExtension(opts.OutputFile)
        If String.IsNullOrWhiteSpace(outStem) Then outStem = Path.GetFileNameWithoutExtension(src)
        Dim outExt = ProgramFunctions.ResolveOutputFormat(opts.OutputFile, If(String.IsNullOrWhiteSpace(Path.GetExtension(opts.OutputFile)), fmt, Path.GetExtension(opts.OutputFile)))
        Dim safeOut = ProgramFunctions.FreeOutputFile(outDir, outStem, outExt, avoid, "-crop")
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("picture crop")
        Dim passRes = owner.Probe.ResultVerbs.Contains("picture crop")
        RunProgramWork(
            Function() CallProgramVerb(owner, "picture crop", exe, ProgramFunctionsExtra.CyrFlipCropArgs(src, opts.X, opts.Y, opts.Width, opts.Height, safeOut), passJson, passRes, c.Folder),
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.capture.saved", LanguageCode), Path.GetFileName(safeOut)))
                LeftHost.Reread()
                RightHost.Reread()
            End Sub)
    End Sub

    Private Sub RunCyrFlipFindText(owner As FoundProgram, c As ActionContext)
        Dim paths = c.Paths
        If paths.Count = 0 Then Return
        Dim exe = owner.ExeForVerb("picture find-text")
        If String.IsNullOrEmpty(exe) Then Return
        Dim title = ActionTexts.ActionName("prog.cyrflip.findText", LanguageCode).TrimEnd("."c)
        Dim query = If(FindTextPromptForTest IsNot Nothing, FindTextPromptForTest.Invoke(),
                       SimpleTextPrompt.Ask(Me, title, CommanderText.T("prog.findText.label", LanguageCode), "", LanguageCode, AddressOf Role))
        If String.IsNullOrWhiteSpace(query) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("picture find-text")
        Dim passRes = owner.Probe.ResultVerbs.Contains("picture find-text")
        RunProgramWork(
            Function()
                Dim matches As New JsonArray()
                For Each p In paths
                    Dim one = CallProgramVerb(owner, "picture find-text", exe, ProgramFunctionsExtra.CyrFlipFindTextArgs(query, p), passJson, passRes, c.Folder)
                    If Not one.Ok Then Return one
                    Dim foundFlag = False
                    Dim fNode = TryCast(one.Data?("found"), JsonValue)
                    If fNode IsNot Nothing Then fNode.TryGetValue(foundFlag)
                    If foundFlag Then
                        Dim cnt As Integer = 1
                        Dim cNode = TryCast(one.Data?("count"), JsonValue)
                        If cNode IsNot Nothing Then cNode.TryGetValue(cnt)
                        matches.Add(New JsonObject From {{"path", p}, {"name", Path.GetFileName(p)}, {"count", cnt}})
                    End If
                Next
                Return New ProgramCallReply With {.ExitCode = 0, .Data = New JsonObject From {{"matches", matches}}}
            End Function,
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                Dim arr = TryCast(reply.Data?("matches"), JsonArray)
                Dim matchedNames As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
                Dim lines As New List(Of String)()
                If arr IsNot Nothing Then
                    For Each m In arr.OfType(Of JsonObject)()
                        Dim n = If(CStr(m("name")), "")
                        Dim cnt = 1
                        Dim cn = TryCast(m("count"), JsonValue)
                        If cn IsNot Nothing Then cn.TryGetValue(cnt)
                        If n.Length > 0 Then
                            matchedNames.Add(n)
                            lines.Add(n & " (" & cnt.ToString(CultureInfo.InvariantCulture) & ")")
                        End If
                    Next
                End If
                If lines.Count = 0 Then
                    ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.findText.none", LanguageCode), query))
                    Return
                End If
                If String.Equals(ActiveHost.View.Folder, c.Folder, StringComparison.OrdinalIgnoreCase) Then
                    ActiveHost.View.List.SetMarks(Function(i) Not i.IsFolder AndAlso matchedNames.Contains(i.Name), True)
                End If
                ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.findText.found", LanguageCode), lines.Count, query))
                ShowProgramResult(title, lines)
            End Sub)
    End Sub

    Private Sub RunCyrFlipSendFile(owner As FoundProgram, c As ActionContext, presetChoice As JobChoice)
        If c.Paths.Count <> 1 Then Return
        Dim payload = ProgramFunctionsExtra.BuildCyrFlipSendFileJob(owner, c.Paths(0), LanguageCode)
        If payload Is Nothing Then Return
        Dim choice = If(presetChoice, JobChoice.Now_())
        StartProgramJob(owner, payload, c.Paths, choice, c.Folder)
    End Sub

    Friend Function KeepAwakeWhileJobsOn() As Boolean
        Return _store.SharedPart.GetFlag(KeepAwakeSetting, False)
    End Function

    Private Sub ToggleCyrFlipKeepAwake(owner As FoundProgram)
        Dim nextOn = Not KeepAwakeWhileJobsOn()
        _store.SharedPart.SetFlag(KeepAwakeSetting, nextOn)
        SaveShared()
        If nextOn Then
            ShowNote(ActiveHost, CommanderText.T("prog.keepAwake.on", LanguageCode))
            SyncCyrFlipKeepAwake(_jobs.Count > 0)
        Else
            ShowNote(ActiveHost, CommanderText.T("prog.keepAwake.off", LanguageCode))
            If _keepAwakeActive Then
                _keepAwakeActive = False
                SendKeepAwake(owner, False)
            End If
        End If
    End Sub

    Friend Sub SyncCyrFlipKeepAwake(hasRunningJobs As Boolean)
        If Not KeepAwakeWhileJobsOn() Then Return
        Dim cyr = FoundProgramByKey("cyrflip")
        If cyr Is Nothing OrElse Not cyr.Offers("prog.cyrflip.keepAwake") Then Return
        If hasRunningJobs Then
            Dim nowUtc = DateTime.UtcNow
            If _keepAwakeActive AndAlso (nowUtc - _keepAwakeLastSentUtc) < TimeSpan.FromMinutes(10) Then Return
            _keepAwakeActive = True
            _keepAwakeLastSentUtc = nowUtc
            SendKeepAwake(cyr, True)
        ElseIf _keepAwakeActive Then
            _keepAwakeActive = False
            SendKeepAwake(cyr, False)
        End If
    End Sub

    Private Sub SendKeepAwake(owner As FoundProgram, enabled As Boolean)
        Dim exe = owner.ExeForVerb("keepawake set")
        If String.IsNullOrEmpty(exe) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("keepawake set")
        Dim passRes = owner.Probe.ResultVerbs.Contains("keepawake set")
        Dim args = ProgramFunctionsExtra.CyrFlipKeepAwakeArgs(enabled, ProgramFunctionsExtra.DefaultKeepAwakeMinutes)
        RunProgramWork(
            Function() CallProgramVerb(owner, "keepawake set", exe, args, passJson, passRes, ""),
            Sub(reply)
                If Not reply.Ok AndAlso reply.Refusal = ProgramRefusalKind.SwitchOff Then
                    HandleProgramFailure(owner, reply)
                End If
            End Sub)
    End Sub

    ' ---- Share Manager handlers -------------------------------------------------------------------

    Private Sub RunShareManagerSend(owner As FoundProgram, c As ActionContext, presetChoice As JobChoice)
        Dim files = c.Paths
        If files.Count = 0 OrElse files.Count > ProgramFunctionsExtra.MaxShareSendFiles Then Return
        Dim devExe = owner.ExeForVerb("exchange devices")
        If String.IsNullOrEmpty(devExe) Then Return
        Dim devJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("exchange devices")
        Dim devRes = owner.Probe.ResultVerbs.Contains("exchange devices")

        RunProgramWork(
            Function()
                Dim preflight = CheckRestrictedSwitchStatus(owner, "exchange devices", c.Folder)
                If preflight IsNot Nothing Then Return preflight
                Dim reply = CallProgramVerb(owner, "exchange devices", devExe, New List(Of String) From {"exchange", "devices"}, devJson, devRes, c.Folder)
                ' If Share Manager is not running (exit 11) and advertises `start`, launch silently and retry once.
                If reply.ExitCode = 11 AndAlso owner.Probe.Verbs.Contains("start") Then
                    Dim startExe = owner.ExeForVerb("start")
                    If Not String.IsNullOrEmpty(startExe) Then
                        ProgramCallRunner.Invoke(startExe, New List(Of String) From {"start", "--silent"}, False, False, c.Folder)
                        reply = CallProgramVerb(owner, "exchange devices", devExe, New List(Of String) From {"exchange", "devices"}, devJson, devRes, c.Folder)
                    End If
                End If
                Return reply
            End Function,
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                Dim devices = ProgramFunctionsExtra.ParseShareDevices(reply.Data)
                If devices.Count = 0 Then
                    ShowNote(ActiveHost, CommanderText.T("prog.share.noDevices", LanguageCode))
                    Return
                End If
                Dim opts As ShareSendOptions
                If ShareDevicePromptForTest IsNot Nothing Then
                    opts = ShareDevicePromptForTest.Invoke(devices, If(presetChoice?.Place, JobPlace.Start))
                    If opts IsNot Nothing AndAlso presetChoice IsNot Nothing AndAlso presetChoice.Place <> JobPlace.Start Then
                        opts.Choice = presetChoice
                    End If
                Else
                    opts = ShareDevicePrompt.Ask(Me, devices, JobPlanner.QueueNames(UsedQueues()), LanguageCode,
                                                 AddressOf Role, If(presetChoice?.Place, JobPlace.Start))
                End If
                If opts Is Nothing OrElse opts.Device Is Nothing Then Return
                Dim payload = ProgramFunctionsExtra.BuildShareSendJob(owner, opts.Device, files, LanguageCode)
                If payload Is Nothing Then Return
                StartProgramJob(owner, payload, files, opts.Choice, c.Folder)
            End Sub)
    End Sub

    Private Sub RunShareManagerShareFolder(owner As FoundProgram, c As ActionContext)
        Dim folder = ResolveTargetFolder(c)
        If String.IsNullOrEmpty(folder) OrElse Not Directory.Exists(folder) Then Return
        Dim exe = owner.ExeForVerb("share add")
        If String.IsNullOrEmpty(exe) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("share add")
        Dim passRes = owner.Probe.ResultVerbs.Contains("share add")
        RunProgramWork(
            Function()
                Dim preflight = CheckRestrictedSwitchStatus(owner, "share add", folder)
                If preflight IsNot Nothing Then Return preflight
                Return CallProgramVerb(owner, "share add", exe, ProgramFunctionsExtra.ShareAddArgs(folder), passJson, passRes, folder)
            End Function,
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.share.folderProposed", LanguageCode), Path.GetFileName(folder.TrimEnd("\"c))))
            End Sub)
    End Sub

    Private Sub RunShareManagerNightlyBackup(owner As FoundProgram, c As ActionContext)
        Dim folder = ResolveTargetFolder(c)
        If String.IsNullOrEmpty(folder) OrElse Not Directory.Exists(folder) Then Return
        Dim exe = owner.ExeForVerb("schedule add")
        If String.IsNullOrEmpty(exe) Then Return
        Dim defaultDest = DefaultPictureDestinationFolder(c)
        If String.Equals(defaultDest, folder, StringComparison.OrdinalIgnoreCase) Then defaultDest = ""
        Dim opts = If(NightlyBackupPromptForTest IsNot Nothing, NightlyBackupPromptForTest.Invoke(defaultDest),
                      NightlyBackupPrompt.Ask(Me, defaultDest, LanguageCode, AddressOf Role))
        If opts Is Nothing Then Return
        Dim args = ProgramFunctionsExtra.ShareNightlyBackupArgs(folder, opts.DestinationFolder, opts.DailyTime, opts.KeepCount)
        If args Is Nothing Then
            ShowNote(ActiveHost, CommanderText.T("prog.backup.bad", LanguageCode))
            Return
        End If
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("schedule add")
        Dim passRes = owner.Probe.ResultVerbs.Contains("schedule add")
        RunProgramWork(
            Function()
                Dim preflight = CheckRestrictedSwitchStatus(owner, "schedule add", folder)
                If preflight IsNot Nothing Then Return preflight
                Return CallProgramVerb(owner, "schedule add", exe, args, passJson, passRes, folder)
            End Function,
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.backup.added", LanguageCode), opts.DailyTime))
            End Sub)
    End Sub

    Private Sub RunShareManagerBroadcast(owner As FoundProgram, c As ActionContext)
        Dim target = If(c.Items.Count = 1, c.Paths(0), c.Folder)
        If String.IsNullOrEmpty(target) Then Return
        Dim exe = owner.ExeForVerb("broadcast open")
        If String.IsNullOrEmpty(exe) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("broadcast open")
        Dim passRes = owner.Probe.ResultVerbs.Contains("broadcast open")
        RunProgramWork(
            Function() CallProgramVerb(owner, "broadcast open", exe, ProgramFunctionsExtra.ShareBroadcastArgs(target), passJson, passRes, c.Folder),
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.share.broadcastOpened", LanguageCode), Path.GetFileName(target.TrimEnd("\"c))))
            End Sub)
    End Sub

    ' ---- OneClickRunner & CyrFlip read-only scenarios ---------------------------------------------

    ' Reads scenario folders read-only (SCENARIO-FILE rules 7-11), registers dynamic actions in the command list
    ' and exposes them via the Scenarios sub-bar on the My programs bar. Reading never executes anything.
    Friend Sub RefreshLoadedScenarios()
        _loadedScenarios.Clear()
        _scenarioProblems.Clear()
        Dim oneClick = FoundProgramByKey("oneclickrunner")
        Dim cyrFlip = FoundProgramByKey("cyrflip")
        Dim hasOneClick = oneClick IsNot Nothing AndAlso oneClick.Installed AndAlso IsProgramShown("oneclickrunner")
        Dim hasCyr = cyrFlip IsNot Nothing AndAlso cyrFlip.Installed AndAlso IsProgramShown("cyrflip") AndAlso
                     cyrFlip.Probe.Verbs.Contains("scenario run")

        Dim ocrFolder As String
        Dim cyrFolder As String
        If ScenarioFoldersForTest IsNot Nothing Then
            ocrFolder = ScenarioFoldersForTest.Item1
            cyrFolder = ScenarioFoldersForTest.Item2
        ElseIf FindProgramsOnStart Then
            ocrFolder = ScenarioReader.DefaultOneClickRunnerFolder()
            cyrFolder = ScenarioReader.DefaultCyrFlipFolder()
        Else
            ocrFolder = Nothing
            cyrFolder = Nothing
        End If

        Dim seenIds As New HashSet(Of Guid)()
        If (hasOneClick OrElse hasCyr) AndAlso Not String.IsNullOrWhiteSpace(ocrFolder) Then
            Dim ocrRes = ScenarioReader.ReadFolder(ocrFolder, "oneclickrunner")
            For Each sc In ocrRes.Scenarios
                If seenIds.Add(sc.Id) Then _loadedScenarios.Add(sc)
            Next
            _scenarioProblems.AddRange(ocrRes.Skipped)
        End If
        If hasCyr AndAlso Not String.IsNullOrWhiteSpace(cyrFolder) Then
            Dim cyrRes = ScenarioReader.ReadFolder(cyrFolder, "cyrflip")
            For Each sc In cyrRes.Scenarios
                If seenIds.Add(sc.Id) Then _loadedScenarios.Add(sc)
            Next
            _scenarioProblems.AddRange(cyrRes.Skipped)
        End If

        Dim dynamicActions As New List(Of CommanderAction)()
        For Each sc In _loadedScenarios
            Dim item = sc
            Dim plan = ProgramFunctionsExtra.PlanScenarioLaunch(item, oneClick, cyrFlip)
            If plan Is Nothing Then Continue For
            Dim act As New CommanderAction(ScenarioActionPrefix & item.Source & "." & item.Id.ToString("D"), 1, ActionTarget.Panel, ActionRuns.OwnerProgram) With {
                .Command = plan.Owner.Program.Key,
                .Title = Function(l) String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.scenario.title", l), item.DisplayName()),
                .Handler = Sub(ctx) RunSavedScenario(item)
            }
            dynamicActions.Add(act)
        Next
        Actions.Replace(ScenarioActionPrefix, dynamicActions)
        If _scenarioProblems.Count > 0 Then
            Dim names = String.Join(", ", _scenarioProblems.Select(Function(p) p.FileName))
            ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.scenario.skipped", LanguageCode), _scenarioProblems.Count, names))
        End If
    End Sub

    Friend Sub RunSavedScenario(scenario As SavedScenario)
        Dim plan = ProgramFunctionsExtra.PlanScenarioLaunch(scenario, FoundProgramByKey("oneclickrunner"), FoundProgramByKey("cyrflip"))
        If plan Is Nothing Then Return
        If plan.UseAnswerCall Then
            Dim passJson = plan.Owner.Probe.JsonVerbs.Count = 0 OrElse plan.Owner.Probe.JsonVerbs.Contains("scenario run")
            Dim passRes = plan.Owner.Probe.ResultVerbs.Contains("scenario run")
            RunProgramWork(
                Function()
                    Dim preflight = CheckRestrictedSwitchStatus(plan.Owner, "scenario run", "")
                    If preflight IsNot Nothing Then Return preflight
                    Return CallProgramVerb(plan.Owner, "scenario run", plan.Executable, plan.Args, passJson, passRes, "")
                End Function,
                Sub(reply)
                    If Not reply.Ok Then
                        HandleProgramFailure(plan.Owner, reply)
                        Return
                    End If
                    ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.scenario.started", LanguageCode), scenario.DisplayName()))
                End Sub)
        Else
            ' Legacy OneClickRunner start-by-id hand-off (`/run:<guid>`).
            Dim info As New ProcessStartInfo(plan.Executable) With {
                .UseShellExecute = False, .WorkingDirectory = If(Path.GetDirectoryName(plan.Executable), "")}
            For Each a In plan.Args
                info.ArgumentList.Add(a)
            Next
            Try
                HandOffStart.Invoke(info)
                ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.scenario.started", LanguageCode), scenario.DisplayName()))
            Catch
                ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("cmdline.failed", LanguageCode), plan.Owner.Program.Name))
            End Try
        End If
    End Sub

    ' Runtime sub-bar appended to the My programs bar when saved scenarios are loaded (never mutates saved bar files).
    Friend Function BuildScenariosSubBar() As BarItem
        If _loadedScenarios.Count = 0 Then Return Nothing
        Dim subBar As New BarItem() With {.Type = BarItemType.SubBar, .TextKey = "bars.scenarios"}
        For Each sc In _loadedScenarios
            Dim actId = ScenarioActionPrefix & sc.Source & "." & sc.Id.ToString("D")
            If Actions.Find(actId) Is Nothing Then Continue For
            subBar.Items.Add(BarItem.Button(ButtonKind.Action, actId, caption:=sc.DisplayName()))
        Next
        Return If(subBar.Items.Count > 0, subBar, Nothing)
    End Function

End Class
