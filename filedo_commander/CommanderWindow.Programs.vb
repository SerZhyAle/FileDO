Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Threading.Tasks

' The owner's programs in the window (FILEDO-0405, extended by FILEDO-0434): after the first frame the
' finder runs off the UI thread; when it ends, the actions of the programs it found get their handlers
' only for the verbs each copy advertises. Missing programs show nothing anywhere; an old copy shows
' only its advertised functions and gives an update message when a previously pinned or key-bound
' function is requested; a switch-off refusal names the switch and program and offers to open that
' program's own settings without ever changing the switch.
Partial Public Class CommanderWindow

    ' What the last search found; empty until it ends. Settings > My programs reads it (FILEDO-0407).
    Friend Property FoundPrograms As List(Of FoundProgram) = New List(Of FoundProgram)()
    ' Installed CLI and desktop assistants found for folder context menus (FILEDO-0733, FILEDO-0680).
    Friend Property FoundAssistants As List(Of FoundAssistant) = New List(Of FoundAssistant)()
    Private ReadOnly _assistantCache As New AssistantDiscoveryCache()
    Friend ReadOnly Property AssistantCache As AssistantDiscoveryCache
        Get
            Return _assistantCache
        End Get
    End Property

    Private _finderStarted As Boolean

    ' Program.Main sets it; the self-test and the measured scene search for nothing.
    Friend Property FindProgramsOnStart As Boolean

    ' Test seams for headless self-tests (FILEDO-0434, FILEDO-0435, FILEDO-0733).
    Friend Property ProgramsInline As Boolean
    Friend Property AssistantLauncherForTest As AssistantLauncher
    Friend Property AssistantSourcesFactory As Func(Of AssistantSources)
    Friend Property ProgramCallRunner As Func(Of String, IList(Of String), Boolean, Boolean, String, ProgramCallReply) =
        Function(exe, args, passJson, passResult, workingDir) ProgramFunctions.RunCommand(exe, args, passJson, passResult, workingDir)
    Friend Property ProgramCallWithEnvRunner As Func(Of String, IList(Of String), Boolean, Boolean, String, IDictionary(Of String, String), ProgramCallReply)
    Friend Property ResizePromptForTest As Func(Of String, JobPlace, PictureResizeOptions)
    Friend Property SheetPromptForTest As Func(Of String, JobPlace, PictureSheetOptions)
    Friend Property OnSwitchRefusalForTest As Action(Of FoundProgram, String, Boolean)
    Friend Property OnProgramResultForTest As Action(Of String, IList(Of String))
    Friend Property DeclaredConfirmForTest As Func(Of FoundProgram, DeclaredFileAction, IList(Of String), DeclaredConfirmLevel, Boolean)
    Friend Property DeclaredOutputPromptForTest As Func(Of FoundProgram, DeclaredFileAction, Boolean, String, String)
    Friend Property OnDeclaredRefreshForTest As Action(Of DeclaredRefreshTarget, IList(Of PanelHost))
    Friend Property ProgramRunningProbeForTest As Func(Of FoundProgram, Boolean)
    Friend Property DeclaredJobChoiceForTest As Func(Of FoundProgram, DeclaredFileAction, JobPlace, JobChoice)

    Friend Shared ReadOnly HandOffIds As String() = {
        "prog.fms.open", "prog.fms.folder", "prog.fms.slideshow", "prog.fms.resize",
        "prog.fms.sheet", "prog.fms.compare", "prog.fms.info",
        "prog.streams.play", "prog.streams.record",
        "prog.doc2html.open", "prog.doc2html.convert", "prog.doc2html.translate",
        "prog.doc2html.status", "prog.doc2html.viewer", "prog.doc2html.secret",
        "prog.cyrflip.open", "prog.cyrflip.fixLayout", "prog.cyrflip.flipCase",
        "prog.cyrflip.screenshot", "prog.cyrflip.record", "prog.cyrflip.sheet",
        "prog.cyrflip.compare", "prog.cyrflip.shrink", "prog.cyrflip.crop",
        "prog.cyrflip.findText", "prog.cyrflip.sendFile", "prog.cyrflip.keepAwake",
        "prog.cyrflip.history", "prog.cyrflip.notes", "prog.cyrflip.symbols", "prog.cyrflip.startup",
        "prog.sharemanager.open", "prog.sharemanager.send", "prog.sharemanager.shareFolder",
        "prog.sharemanager.nightlyBackup", "prog.sharemanager.broadcast",
        "prog.ipmanager.open",
        "prog.schedule.new", "prog.schedule.monitor"}

    Private Sub StartProgramFinder()
        If _finderStarted Then Return
        _finderStarted = True
        Dim sources As New FinderSources() With {.Pinned = ProgramFinder.ReadPinned(_store.PcPart)}
        Dim finder As New ProgramFinder(sources) With {.Cache = ProgramFinder.ReadCache(_store.PcPart), .Language = LanguageCode}
        Task.Run(Function() finder.FindAll()).ContinueWith(
            Sub(t)
                If t.IsFaulted OrElse t.Result Is Nothing Then Return
                Dispatcher.BeginInvoke(Sub() ApplyFoundPrograms(t.Result, finder.Cache))
            End Sub)
        Dim pinnedAssistants = AssistantFinder.ReadPinned(_store.PcPart)
        Dim sourcesFactory = AssistantSourcesFactory
        Task.Run(Function() _assistantCache.Resolve(
            AssistantFinder.KnownAssistants(),
            pinnedAssistants,
            Function(p)
                If sourcesFactory IsNot Nothing Then Return sourcesFactory.Invoke()
                Return New AssistantSources() With {.Pinned = p}
            End Function)).ContinueWith(
            Sub(t)
                If t.IsFaulted OrElse t.Result Is Nothing Then Return
                Dispatcher.BeginInvoke(Sub() ApplyFoundAssistants(t.Result))
            End Sub)
    End Sub

    Friend Sub ApplyFoundAssistants(found As List(Of FoundAssistant))
        FoundAssistants = If(found, New List(Of FoundAssistant)())
    End Sub

    Friend Function IsProgramShown(programKey As String) As Boolean
        If String.IsNullOrWhiteSpace(programKey) Then Return True
        Return _store.SharedPart.GetFlag(ProgramFinder.ShowSettingPrefix & programKey.Trim().ToLowerInvariant(), True)
    End Function

    Friend Sub SetProgramShown(programKey As String, shown As Boolean)
        If String.IsNullOrWhiteSpace(programKey) Then Return
        _store.SharedPart.SetFlag(ProgramFinder.ShowSettingPrefix & programKey.Trim().ToLowerInvariant(), shown)
        SaveShared()
        ApplyFoundPrograms(FoundPrograms, Nothing)
    End Sub

    ' Executable filename -> full path of every installed owner program, for Total Commander stale-copy swaps.
    Friend Function InstalledExeMap() As Dictionary(Of String, String)
        Dim map As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        For Each f In FoundPrograms
            If Not f.Installed OrElse String.IsNullOrWhiteSpace(f.InUse.Path) Then Continue For
            Dim exe = Path.GetFileName(f.InUse.Path)
            If Not String.IsNullOrEmpty(exe) AndAlso Not map.ContainsKey(exe) Then map(exe) = f.InUse.Path
        Next
        Return map
    End Function

    Friend Function FoundProgramByKey(programKey As String) As FoundProgram
        If String.IsNullOrWhiteSpace(programKey) Then Return Nothing
        Return FoundPrograms.FirstOrDefault(Function(f) String.Equals(f.Program.Key, programKey, StringComparison.OrdinalIgnoreCase))
    End Function

    Friend Sub ApplyFoundPrograms(found As List(Of FoundProgram), cache As Dictionary(Of String, ProbeResult))
        FoundPrograms = If(found, New List(Of FoundProgram)())
        Dim targetIds As New HashSet(Of String)(HandOffIds, StringComparer.Ordinal)
        For Each a In Actions.All
            If a.Runs = ActionRuns.OwnerProgram Then targetIds.Add(a.Id)
        Next
        For Each id In targetIds
            Dim actionId = id
            Dim action = Actions.Find(actionId)
            If action Is Nothing Then Continue For
            Dim owner = FoundPrograms.FirstOrDefault(Function(f) IsProgramShown(f.Program.Key) AndAlso f.Offers(actionId))
            If owner Is Nothing Then
                action.Hidden = False
                action.Handler = Nothing
            Else
                Dim declared = owner.RetiredByDeclaredAction(actionId)
                If declared IsNot Nothing Then
                    action.Hidden = True
                    action.Handler = Sub(c) RunDeclaredFileAction(owner, declared, c)
                Else
                    action.Hidden = False
                    action.Handler = Sub(c) InvokeProgramAction(actionId, owner, c, Nothing)
                End If
            End If
        Next
        Dim keepAwakeAct = Actions.Find("prog.cyrflip.keepAwake")
        If keepAwakeAct IsNot Nothing Then keepAwakeAct.IsChecked = Function() KeepAwakeWhileJobsOn()
        RefreshLoadedScenarios()
        ' FILEDO-0430: a bar button of a program found now shows.
        RefreshBars()
        ' FILEDO-0977: the availability lamp appears once CyrFlip is found.
        UpdateCornerMarks()
        LayoutCorners()
        If Not CommanderSettings.HeadlessForTest Then
            Dim shareInstalled = FoundPrograms.Any(Function(f) String.Equals(f.Program.Key, "sharemanager", StringComparison.OrdinalIgnoreCase) AndAlso f.Installed)
            ExchangeOffered.SetShareManagerInstalledSoon(shareInstalled)
        End If
        If cache IsNot Nothing Then
            Try
                ProgramFinder.WriteCache(_store.PcPart, cache)
                _store.PcPart.Save()
            Catch
                ' A settings folder that cannot be written only means the next start asks again.
            End Try
        End If
    End Sub

    ' True when the program that owns an OwnerProgram action is currently installed and shown in settings
    ' (even if its copy is older and lacks this specific verb).
    Friend Function ProgramInstalledForAction(action As CommanderAction) As FoundProgram
        If action Is Nothing OrElse action.Runs <> ActionRuns.OwnerProgram Then Return Nothing
        Dim key = action.Command
        If String.IsNullOrWhiteSpace(key) Then
            Dim parts = action.Id.Split("."c)
            If parts.Length >= 3 AndAlso parts(0) = "prog" Then key = parts(1)
        End If
        Dim owner = FoundProgramByKey(key)
        If owner Is Nothing OrElse Not owner.Installed OrElse Not IsProgramShown(owner.Program.Key) Then Return Nothing
        Return owner
    End Function

    ' Enter on a picture or a video: FMS_Win with its folder as the list, when FMS_Win is found.
    Private Function TryOpenInFms(c As ActionContext) As Boolean
        If Not MediaOpensInFms Then Return False
        If c.Items.Count <> 1 OrElse c.Items(0).IsFolder Then Return False
        If Not ProgramFinder.MediaKinds.Contains(c.Items(0).Ext.ToLowerInvariant()) Then Return False
        Dim action = Actions.Find("prog.fms.open")
        If action Is Nothing OrElse Not action.CanRun Then Return False
        action.Handler.Invoke(c)
        Return True
    End Function

    ' FILEDO-0445: without 7-Zip, Enter on an archive of FMS_Win's kinds hands it to FMS_Win (it browses
    ' them as folders); with neither it stays a plain file.
    Friend Function TryOpenArchiveInFms(c As ActionContext) As Boolean
        If c.Items.Count <> 1 OrElse c.Items(0).IsFolder Then Return False
        If Not Places.FmsKinds.Contains(c.Items(0).Ext.ToLowerInvariant()) OrElse Places.IsArchiveName(c.Items(0).Name) Then Return False
        Dim action = Actions.Find("prog.fms.open")
        If action Is Nothing OrElse Not action.CanRun Then Return False
        action.Handler.Invoke(c)
        Return True
    End Function

    ' Settings > Open with > By file kind (FILEDO-0384): the program chosen for a file's kind, or "".
    Friend Function KindProgram(name As String) As String
        Dim setting As String
        If Places.IsArchiveName(name) OrElse Places.FmsKinds.Contains(PanelItem.ExtensionOf(name).ToLowerInvariant()) Then
            setting = "openwith.archives"
        Else
            Select Case FileColorRules.CategoryOf(name).GetValueOrDefault(MediaCategory.Unknown)
                Case MediaCategory.Image : setting = "openwith.pictures"
                Case MediaCategory.Video : setting = "openwith.video"
                Case MediaCategory.Audio : setting = "openwith.audio"
                Case MediaCategory.Document, MediaCategory.Book : setting = "openwith.documents"
                Case Else : Return ""
            End Select
        End If
        Return _store.SharedPart.GetString(setting, "").Trim()
    End Function

    ' The one program every chosen file opens in, or Nothing when they differ or none is set.
    Private Function SharedKindProgram(c As ActionContext) As String
        Dim programs = c.Items.Where(Function(i) Not i.IsFolder).Select(Function(i) KindProgram(i.Name)).
            Distinct(StringComparer.OrdinalIgnoreCase).ToList()
        Return If(programs.Count = 1 AndAlso programs(0) <> "", programs(0), Nothing)
    End Function

    ' Enter on files at least one of which has a program of its own; the others open as Windows opens them.
    Private Function OpenInKindPrograms(c As ActionContext) As Boolean
        If c.Items.All(Function(i) i.IsFolder OrElse KindProgram(i.Name) = "") Then Return False
        For Each p In c.Paths
            Dim program = If(Directory.Exists(p), "", KindProgram(Path.GetFileName(p)))
            Dim info As ProcessStartInfo
            If program = "" Then
                info = New ProcessStartInfo(p) With {.UseShellExecute = True}
            Else
                info = New ProcessStartInfo(program) With {.UseShellExecute = True}
                info.ArgumentList.Add(p)
            End If
            info.WorkingDirectory = EffectiveWorkingDir(c, p)
            Try
                HandOffStart.Invoke(info)
            Catch
                ShowNote(ActiveHost, String.Format(CommanderText.T("cmdline.failed", LanguageCode), Path.GetFileName(info.FileName)))
            End Try
        Next
        Return True
    End Function

    ' How a found program is started for simple fire-and-forget hand-offs; the self-test records instead.
    Friend Property HandOffStart As Action(Of ProcessStartInfo) = Sub(info) Process.Start(info)?.Dispose()

    ' The arguments each immediate fire-and-forget hand-off passes; only folders and file names come from the panel.
    Friend Shared Function HandOffArguments(actionId As String, c As ActionContext) As List(Of String)
        Select Case actionId
            Case "prog.fms.open"
                Return New List(Of String) From {"open", c.Paths(0)}
            Case "prog.fms.folder"
                Return New List(Of String) From {"open", ResolveTargetFolder(c)}
            Case "prog.doc2html.open"
                Return New List(Of String) From {c.Paths(0)}
            Case "prog.schedule.new"
                ' FILEDO-0526: the folder, drive or file under the cursor pre-fills the source of a new
                ' scheduled operation (a file gives its folder); a place that is not a folder on disk
                ' (archive, remote panel) opens the dialog empty.
                Dim source = ResolveTargetFolder(c)
                Dim args As New List(Of String) From {"schedule", "open"}
                If Not String.IsNullOrEmpty(source) AndAlso Directory.Exists(source) Then
                    args.Add("--folder")
                    args.Add(source)
                End If
                Return args
            Case "prog.schedule.monitor"
                Return New List(Of String) From {"schedule", "open"}
        End Select
        Return New List(Of String)()
    End Function

    Private Shared Function ResolveTargetFolder(c As ActionContext) As String
        Return If(c.Items.Count = 1 AndAlso c.Items(0).IsFolder, c.Paths(0), c.Folder)
    End Function

    Friend Sub InvokeProgramAction(actionId As String, owner As FoundProgram, c As ActionContext, presetChoice As JobChoice)
        If owner Is Nothing OrElse Not owner.Installed Then Return
        Dim retired = owner.RetiredByDeclaredAction(actionId)
        If retired IsNot Nothing Then
            RunDeclaredFileAction(owner, retired, c, presetChoice)
            Return
        End If
        RecordProgramFunction(actionId, c)
        Select Case actionId
            Case "prog.fms.slideshow"
                RunFmsSlideshow(owner, c)
            Case "prog.fms.resize"
                RunFmsResize(owner, c, presetChoice)
            Case "prog.fms.sheet"
                RunFmsSheet(owner, c, presetChoice)
            Case "prog.fms.compare"
                RunFmsCompare(owner, c)
            Case "prog.fms.info"
                RunFmsInfo(owner, c)
            Case "prog.streams.play"
                RunStreamsPlay(owner, c)
            Case "prog.streams.record"
                RunStreamsRecord(owner, c)
            Case "prog.doc2html.convert"
                RunDoc2HtmlConvert(owner, c, presetChoice)
            Case "prog.doc2html.translate"
                RunDoc2HtmlTranslate(owner, c, presetChoice)
            Case "prog.doc2html.status"
                RunDoc2HtmlStatus(owner, c)
            Case "prog.doc2html.viewer"
                RunDoc2HtmlViewer(owner, c)
            Case "prog.doc2html.secret"
                RunDoc2HtmlSecret(owner, c)
            Case "prog.cyrflip.fixLayout"
                RunCyrFlipRename(owner, c, isFlipCase:=False)
            Case "prog.cyrflip.flipCase"
                RunCyrFlipRename(owner, c, isFlipCase:=True)
            Case "prog.cyrflip.screenshot"
                RunCyrFlipScreenshot(owner, c)
            Case "prog.cyrflip.record"
                RunCyrFlipRecord(owner, c)
            Case "prog.cyrflip.sheet"
                RunCyrFlipSheet(owner, c, presetChoice)
            Case "prog.cyrflip.compare"
                RunCyrFlipCompare(owner, c)
            Case "prog.cyrflip.shrink"
                RunCyrFlipShrink(owner, c, presetChoice)
            Case "prog.cyrflip.crop"
                RunCyrFlipCrop(owner, c)
            Case "prog.cyrflip.findText"
                RunCyrFlipFindText(owner, c)
            Case "prog.cyrflip.sendFile"
                RunCyrFlipSendFile(owner, c, presetChoice)
            Case "prog.cyrflip.keepAwake"
                ToggleCyrFlipKeepAwake(owner)
            Case "prog.cyrflip.history"
                CallCyrFlip(owner, "clipboard-history show", New List(Of String) From {"clipboard-history", "show"},
                            "clipboard", "corner.history.off")
            Case "prog.cyrflip.notes"
                CallCyrFlip(owner, "note show", New List(Of String) From {"note", "show"}, "quick-notes", "corner.notes.off")
            Case "prog.cyrflip.symbols"
                CallCyrFlip(owner, "symbols show", New List(Of String) From {"symbols", "show"}, "symbols", "corner.symbols.off")
            Case "prog.cyrflip.startup"
                CallCyrFlip(owner, "startup show", New List(Of String) From {"startup", "show"}, "general", "corner.startup.off")
            Case "prog.sharemanager.send"
                RunShareManagerSend(owner, c, presetChoice)
            Case "prog.sharemanager.shareFolder"
                RunShareManagerShareFolder(owner, c)
            Case "prog.sharemanager.nightlyBackup"
                RunShareManagerNightlyBackup(owner, c)
            Case "prog.sharemanager.broadcast"
                RunShareManagerBroadcast(owner, c)
            Case Else
                HandOff(actionId, owner, c)
        End Select
    End Sub

    Private Sub HandOff(actionId As String, owner As FoundProgram, c As ActionContext)
        Dim info As New ProcessStartInfo(owner.InUse.Path) With {
            .UseShellExecute = False, .WorkingDirectory = If(Path.GetDirectoryName(owner.InUse.Path), "")}
        For Each a In HandOffArguments(actionId, c)
            info.ArgumentList.Add(a)
        Next
        Try
            HandOffStart.Invoke(info)
        Catch
            ShowNote(ActiveHost, String.Format(CommanderText.T("cmdline.failed", LanguageCode), owner.Program.Name))
        End Try
    End Sub

    ' ---- FMS_Win and StreamsPlayer command handlers ------------------------------------------------

    Private Sub RunFmsSlideshow(owner As FoundProgram, c As ActionContext)
        Dim folder = ResolveTargetFolder(c)
        If String.IsNullOrEmpty(folder) OrElse Not Directory.Exists(folder) Then Return
        Dim openExe = owner.ExeForVerb("open")
        Dim slideExe = owner.ExeForVerb("slideshow start")
        If String.IsNullOrEmpty(openExe) OrElse String.IsNullOrEmpty(slideExe) Then Return
        Dim openJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("open")
        Dim slideJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("slideshow start")
        RunProgramWork(
            Function()
                Dim first = CallProgramVerb(owner, "open", openExe, ProgramFunctions.SlideshowOpenArgs(folder), openJson, False, folder)
                If Not first.Ok Then Return first
                Return CallProgramVerb(owner, "slideshow start", slideExe, ProgramFunctions.SlideshowStartArgs(), slideJson, False, folder)
            End Function,
            Sub(reply)
                If Not reply.Ok Then HandleProgramFailure(owner, reply)
            End Sub)
    End Sub

    Private Sub RunFmsResize(owner As FoundProgram, c As ActionContext, presetChoice As JobChoice)
        Dim inputs = c.Paths
        If inputs.Count = 0 Then Return
        Dim defaultDest = DefaultPictureDestinationFolder(c)
        Dim options As PictureResizeOptions
        If presetChoice IsNot Nothing AndAlso presetChoice.Place <> JobPlace.Start AndAlso ResizePromptForTest Is Nothing Then
            options = New PictureResizeOptions With {
                .DestinationFolder = defaultDest,
                .MaxSide = ProgramFunctions.DefaultMaxSide,
                .Format = "keep",
                .Choice = presetChoice
            }
        ElseIf ResizePromptForTest IsNot Nothing Then
            options = ResizePromptForTest.Invoke(defaultDest, If(presetChoice?.Place, JobPlace.Start))
            If options IsNot Nothing AndAlso presetChoice IsNot Nothing AndAlso presetChoice.Place <> JobPlace.Start Then
                options.Choice = presetChoice
            End If
        Else
            options = PictureResizePrompt.Ask(Me, defaultDest, JobPlanner.QueueNames(UsedQueues()), LanguageCode,
                                              AddressOf Role, If(presetChoice?.Place, JobPlace.Start))
        End If
        If options Is Nothing OrElse String.IsNullOrWhiteSpace(options.DestinationFolder) Then Return
        Dim dest = options.DestinationFolder.Trim()
        Try
            If Not Directory.Exists(dest) Then
                Dim parent = Path.GetDirectoryName(Path.TrimEndingDirectorySeparator(dest))
                If Not String.IsNullOrEmpty(parent) AndAlso Directory.Exists(parent) Then Directory.CreateDirectory(dest)
            End If
        Catch
            ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("cmdline.failed", LanguageCode), owner.Program.Name))
            Return
        End Try
        Dim payload = ProgramFunctions.BuildResizeJob(owner, inputs, dest, options.MaxSide, options.Format, LanguageCode)
        If payload Is Nothing Then Return
        StartProgramJob(owner, payload, inputs, options.Choice, c.Folder)
    End Sub

    Private Sub RunFmsSheet(owner As FoundProgram, c As ActionContext, presetChoice As JobChoice)
        Dim inputs = c.Paths
        If inputs.Count < 2 Then Return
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
        Dim outDir = Path.GetDirectoryName(options.OutputFile)
        If Not String.IsNullOrEmpty(outDir) AndAlso Not Directory.Exists(outDir) Then
            Try
                Dim parent = Path.GetDirectoryName(Path.TrimEndingDirectorySeparator(outDir))
                If Not String.IsNullOrEmpty(parent) AndAlso Directory.Exists(parent) Then Directory.CreateDirectory(outDir)
            Catch
            End Try
        End If
        Dim payload = ProgramFunctions.BuildSheetJob(owner, inputs, options.OutputFile, LanguageCode)
        If payload Is Nothing Then Return
        StartProgramJob(owner, payload, inputs, options.Choice, c.Folder)
    End Sub

    Private Function DefaultPictureDestinationFolder(c As ActionContext) As String
        Dim other = If(If(c.OtherHost, OtherHost)?.View.Folder, "")
        If Not String.IsNullOrEmpty(other) AndAlso Directory.Exists(other) AndAlso
           Not Places.IsInsideArchive(other) AndAlso Not SecretPlace.IsInside(other) AndAlso
           Not DevicePlace.IsDevicePath(other) AndAlso Not DevicePlace.IsListPath(other) AndAlso Not AddonPlace.IsAddonPath(other) Then
            Return other
        End If
        Return c.Folder
    End Function

    Private Sub RunFmsCompare(owner As FoundProgram, c As ActionContext)
        Dim paths = c.Paths
        If paths.Count <> 2 Then Return
        Dim exe = owner.ExeForVerb("picture compare")
        If String.IsNullOrEmpty(exe) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("picture compare")
        Dim passRes = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("picture compare")
        RunProgramWork(
            Function() CallProgramVerb(owner, "picture compare", exe, ProgramFunctions.CompareArgs(paths(0), paths(1)), passJson, passRes, c.Folder),
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                Dim line = ProgramFunctions.FormatCompareResult(reply.Data, LanguageCode)
                If line.Length = 0 AndAlso reply.Message.Length > 0 Then line = reply.Message
                If line.Length > 0 Then
                    ShowNote(ActiveHost, line)
                    ShowProgramResult(ActionTexts.ActionName("prog.fms.compare", LanguageCode), New List(Of String) From {line})
                End If
            End Sub)
    End Sub

    Private Sub RunFmsInfo(owner As FoundProgram, c As ActionContext)
        Dim paths = c.Paths
        If paths.Count = 0 Then Return
        Dim exe = owner.ExeForVerb("picture info")
        If String.IsNullOrEmpty(exe) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("picture info")
        Dim passRes = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("picture info")
        RunProgramWork(
            Function()
                Dim collected As New JsonArray()
                For Each p In paths
                    Dim one = CallProgramVerb(owner, "picture info", exe, ProgramFunctions.InfoArgs(p), passJson, passRes, c.Folder)
                    If Not one.Ok Then Return one
                    Dim items = TryCast(one.Data?("items"), JsonArray)
                    If items IsNot Nothing Then
                        For Each el In items
                            If el IsNot Nothing Then collected.Add(el.DeepClone())
                        Next
                    End If
                Next
                Dim combined As New JsonObject From {{"items", collected}}
                Return New ProgramCallReply With {.ExitCode = 0, .Data = combined}
            End Function,
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                Dim items = TryCast(reply.Data?("items"), JsonArray)
                Dim lines = ProgramFunctions.FormatInfoLines(If(items?.OfType(Of JsonObject)(), Enumerable.Empty(Of JsonObject)()), LanguageCode)
                If lines.Count = 1 Then ShowNote(ActiveHost, lines(0))
                If lines.Count > 0 Then ShowProgramResult(ActionTexts.ActionName("prog.fms.info", LanguageCode), lines)
            End Sub)
    End Sub

    Private Sub RunStreamsPlay(owner As FoundProgram, c As ActionContext)
        If c.Paths.Count <> 1 Then Return
        Dim file = c.Paths(0)
        Dim exe = owner.ExeForVerb("play")
        If String.IsNullOrEmpty(exe) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("play")
        Dim passRes = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("play")
        RunProgramWork(
            Function() CallProgramVerb(owner, "play", exe, ProgramFunctions.StreamsPlayArgs(file), passJson, passRes, c.Folder),
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                Dim title = ""
                Dim titleNode = TryCast(reply.Data?("title"), JsonValue)
                If titleNode Is Nothing OrElse Not titleNode.TryGetValue(title) OrElse String.IsNullOrWhiteSpace(title) Then
                    title = Path.GetFileNameWithoutExtension(file)
                End If
                ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.streams.playing", LanguageCode), title))
            End Sub)
    End Sub

    Private Sub RunStreamsRecord(owner As FoundProgram, c As ActionContext)
        Dim folder = ResolveTargetFolder(c)
        If String.IsNullOrEmpty(folder) OrElse Not Directory.Exists(folder) Then Return
        Dim exe = owner.ExeForVerb("record start")
        If String.IsNullOrEmpty(exe) Then Return
        ' Manifest-accurate flags: StreamsPlayer `record start` declares --result and does not declare --json.
        Dim passJson = owner.Probe.JsonVerbs.Contains("record start")
        Dim passRes = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("record start")
        RunProgramWork(
            Function()
                Dim preflight = CheckRestrictedSwitchStatus(owner, "record start", folder)
                If preflight IsNot Nothing Then Return preflight
                Return CallProgramVerb(owner, "record start", exe, ProgramFunctions.StreamsRecordArgs(folder), passJson, passRes, folder)
            End Function,
            Sub(reply)
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.streams.recording", LanguageCode), folder))
            End Sub)
    End Sub

    ' Preflights `status` on its manifest-specified entry when a restricted, forwarded verb is about to run;
    ' returns a SwitchOff reply immediately when the running instance reports `acceptsRestrictedCommands: false`,
    ' or Nothing when allowed / not running / status not offered.
    Private Function CheckRestrictedSwitchStatus(owner As FoundProgram, verb As String, workingDir As String) As ProgramCallReply
        If owner Is Nothing OrElse Not owner.Probe.Verbs.Contains("status") Then Return Nothing
        If owner.Probe.ForwardNeverVerbs.Contains(verb) Then Return Nothing
        Dim risk As String = Nothing
        If owner.Probe.VerbRisks.TryGetValue(verb, risk) AndAlso String.Equals(risk, "safe", StringComparison.OrdinalIgnoreCase) Then
            Return Nothing
        End If
        Dim statusExe = owner.ExeForVerb("status")
        If String.IsNullOrEmpty(statusExe) Then Return Nothing
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("status")
        Dim passRes = owner.Probe.ResultVerbs.Contains("status")
        Dim statusReply = ProgramCallRunner.Invoke(statusExe, New List(Of String) From {"status"}, passJson, passRes, workingDir)
        If statusReply IsNot Nothing AndAlso statusReply.Refusal = ProgramRefusalKind.SwitchOff Then Return statusReply
        Return Nothing
    End Function

    Private Function CallProgramVerb(owner As FoundProgram, verb As String, exe As String, args As IList(Of String),
                                     passJson As Boolean, passResult As Boolean, workingDir As String) As ProgramCallReply
        Dim reply = ProgramCallRunner.Invoke(exe, args, passJson, passResult, workingDir)
        If reply Is Nothing Then Return New ProgramCallReply With {.ExitCode = 2, .Refusal = ProgramRefusalKind.Failed}
        If reply.NeedsStatusCheck Then
            Dim statusCheck = CheckRestrictedSwitchStatus(owner, verb, workingDir)
            If statusCheck IsNot Nothing AndAlso statusCheck.Refusal = ProgramRefusalKind.SwitchOff Then
                Return statusCheck
            End If
            Dim risk As String = Nothing
            If Not owner.Probe.Verbs.Contains("status") AndAlso Not owner.Probe.ForwardNeverVerbs.Contains(verb) AndAlso
               (Not owner.Probe.VerbRisks.TryGetValue(verb, risk) OrElse Not String.Equals(risk, "safe", StringComparison.OrdinalIgnoreCase)) Then
                reply.Refusal = ProgramRefusalKind.SwitchOff
                reply.Reason = "switch-off"
            End If
        End If
        Return reply
    End Function

    Private Sub RunProgramWork(work As Func(Of ProgramCallReply), done As Action(Of ProgramCallReply))
        If ProgramsInline Then
            done(work())
            Return
        End If
        Task.Run(work).ContinueWith(
            Sub(t)
                Dispatcher.BeginInvoke(
                    Sub()
                        If t.IsFaulted OrElse t.Result Is Nothing Then
                            done(New ProgramCallReply With {.ExitCode = 2, .Reason = "error", .Refusal = ProgramRefusalKind.Failed})
                        Else
                            done(t.Result)
                        End If
                    End Sub)
            End Sub)
    End Sub

    Friend Sub HandleProgramFailure(owner As FoundProgram, reply As ProgramCallReply)
        If owner Is Nothing OrElse reply Is Nothing Then Return
        If reply.Refusal = ProgramRefusalKind.SwitchOff Then
            ShowProgramSwitchRefusal(owner)
            Return
        End If
        Dim detail = If(reply.Message.Length > 0, reply.Message, If(reply.Reason.Length > 0, reply.Reason, "exit " & reply.ExitCode.ToString(CultureInfo.InvariantCulture)))
        ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.refused", LanguageCode), owner.Program.Name, detail))
    End Sub

    Friend Sub ShowProgramSwitchRefusal(owner As FoundProgram, Optional declaredAction As DeclaredFileAction = Nothing)
        If owner Is Nothing Then Return
        Dim line = If(declaredAction IsNot Nothing,
                      DeclaredActionPolicy.FormatSwitchRefusal(owner, LanguageCode, declaredAction),
                      ProgramFunctions.SwitchRefusalLine(owner, LanguageCode))
        Dim canOpen = OwnSettingsArguments(owner) IsNot Nothing
        ShowNote(ActiveHost, line)
        If OnSwitchRefusalForTest IsNot Nothing Then
            OnSwitchRefusalForTest.Invoke(owner, line, canOpen)
            Return
        End If
        ProgramSwitchPrompt.Show(Me, owner, canOpen, Sub() OpenOwnSettings(owner), LanguageCode, AddressOf Role, line)
    End Sub

    Private Sub ShowProgramResult(title As String, lines As IList(Of String))
        If lines Is Nothing OrElse lines.Count = 0 Then Return
        If OnProgramResultForTest IsNot Nothing Then
            OnProgramResultForTest.Invoke(title, lines)
            Return
        End If
        ProgramResultWindow.Show(Me, title, lines, LanguageCode, AddressOf Role)
    End Sub

    ' Checks whether an ended external job failed specifically due to `switch-off` (exit 12, reason `switch-off`).
    Friend Function IsExternalSwitchOff(hostRunId As String, eventsPath As String) As Boolean
        Try
            If Not String.IsNullOrEmpty(hostRunId) Then
                Dim cardFile = Path.Combine(Feed.CardsDir, hostRunId & ".json")
                If File.Exists(cardFile) Then
                    Dim card = TryCast(JsonNode.Parse(File.ReadAllText(cardFile, Encoding.UTF8)), JsonObject)
                    Dim reason = If(CStr(card?("reason")), "")
                    If String.Equals(reason, "switch-off", StringComparison.OrdinalIgnoreCase) Then Return True
                End If
            End If
            If Not String.IsNullOrEmpty(eventsPath) AndAlso File.Exists(eventsPath) Then
                For Each ln In File.ReadLines(eventsPath)
                    If ln.Contains("switch-off", StringComparison.OrdinalIgnoreCase) Then Return True
                Next
            End If
        Catch
        End Try
        Return False
    End Function

    ' ---- selection context-menu entries and twin preference (FILEDO-0434) -------------------------

    ' Resolves the winning installed provider for a twin function in the right-click selection menu:
    ' the program chosen under `programs.twin.<twinKey>` when callable and fitting, else the first available
    ' entry in FoundPrograms table order.
    Friend Function PreferredTwinProvider(twinKey As String, c As ActionContext) As FoundProgram
        If String.IsNullOrWhiteSpace(twinKey) OrElse c Is Nothing Then Return Nothing
        Dim eligible As New List(Of FoundProgram)()
        For Each fp As FoundProgram In FoundPrograms
            If Not fp.Installed OrElse Not IsProgramShown(fp.Program.Key) Then Continue For
            Dim candidate = fp
            Dim hasBuiltInMatch = ProgramActionIdsOf(candidate).Any(
                Function(id)
                    If candidate.IsRetiredByDeclaredAction(id) Then Return False
                    Dim a = Actions.Find(id)
                    Return a IsNot Nothing AndAlso a.CanRun AndAlso String.Equals(a.TwinKey, twinKey, StringComparison.Ordinal) AndAlso
                           candidate.Offers(id) AndAlso c.FitsContextMenu(a)
                End Function)
            Dim hasDeclaredMatch = candidate.Probe?.DeclaredActions IsNot Nothing AndAlso
                candidate.Probe.DeclaredActions.Any(
                    Function(d) d IsNot Nothing AndAlso
                                Not String.IsNullOrWhiteSpace(d.Verb) AndAlso
                                Not String.IsNullOrEmpty(candidate.ExeForVerb(d.Verb)) AndAlso
                                String.Equals(candidate.TwinKeyForDeclaredAction(d), twinKey, StringComparison.Ordinal) AndAlso
                                DeclaredFileAction.MatchesSelection(d, c) AndAlso
                                DeclaredActionPolicy.MatchesPlacement(d, c))
            If hasBuiltInMatch OrElse hasDeclaredMatch Then eligible.Add(fp)
        Next
        If eligible.Count = 0 Then Return Nothing
        Dim preferred = _store.SharedPart.GetString(ProgramFinder.TwinSettingPrefix & twinKey, "")
        If Not String.IsNullOrWhiteSpace(preferred) Then
            Dim chosen = eligible.FirstOrDefault(Function(f) String.Equals(f.Program.Key, preferred.Trim(), StringComparison.OrdinalIgnoreCase))
            If chosen IsNot Nothing Then Return chosen
        End If
        Return eligible(0)
    End Function

    Private Shared Function ProgramActionIdsOf(found As FoundProgram) As IEnumerable(Of String)
        If found?.Program Is Nothing Then Return Enumerable.Empty(Of String)()
        If found.Program.FunctionSpecs IsNot Nothing AndAlso found.Program.FunctionSpecs.Count > 0 Then
            Return found.Program.FunctionSpecs.Select(Function(s) s.ActionId)
        End If
        If found.Program.Functions IsNot Nothing Then Return found.Program.Functions.Keys
        Return Enumerable.Empty(Of String)()
    End Function

    Private Shared Function IsVirtualProgramContext(c As ActionContext) As Boolean
        If c Is Nothing OrElse String.IsNullOrWhiteSpace(c.Folder) Then Return True
        Return Places.IsInsideArchive(c.Folder) OrElse SecretPlace.IsInside(c.Folder) OrElse
               DevicePlace.IsDevicePath(c.Folder) OrElse DevicePlace.IsListPath(c.Folder) OrElse AddonPlace.IsAddonPath(c.Folder)
    End Function

    ' Selection-fitting program functions for the right-click menu, grouped by installed program in table order,
    ' each carrying the installed provider executable's icon, with twins shown once from PreferredTwinProvider.
    ' Matching APP-COMMANDS 0.9 section 13 declared fileActions follow each program's built-in entries (FILEDO-1546).
    Friend Function ProgramMenuItems(c As ActionContext) As List(Of ShellMenuExtra)
        Dim list As New List(Of ShellMenuExtra)()
        If IsVirtualProgramContext(c) Then Return list
        Dim emittedTwins As New HashSet(Of String)(StringComparer.Ordinal)
        Dim emittedDeclaredIds As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each fp As FoundProgram In FoundPrograms
            If Not fp.Installed OrElse Not IsProgramShown(fp.Program.Key) Then Continue For
            Dim firstOfProgram = True
            Dim owner = fp
            For Each id In ProgramActionIdsOf(owner)
                If owner.IsRetiredByDeclaredAction(id) Then Continue For
                Dim action = Actions.Find(id)
                If action Is Nothing OrElse Not action.CanRun OrElse Not owner.Offers(action.Id) OrElse Not c.FitsContextMenu(action) Then
                    Continue For
                End If
                If action.TwinKey.Length > 0 Then
                    Dim winner = PreferredTwinProvider(action.TwinKey, c)
                    If winner IsNot owner OrElse Not emittedTwins.Add(action.TwinKey) Then Continue For
                End If
                Dim act = action
                Dim caption = act.Name(LanguageCode)
                If String.Equals(act.Id, "prog.doc2html.status", StringComparison.Ordinal) AndAlso
                   c.Paths.Count = 1 AndAlso ProgramFunctionsExtra.FindLocalDoc2HtmlResult(c.Paths(0)) IsNot Nothing Then
                    caption = CommanderText.T("prog.doc2html.already", LanguageCode)
                End If
                list.Add(New ShellMenuExtra With {
                    .Text = caption,
                    .IconPath = owner.InUse.Path,
                    .ActionId = act.Id,
                    .ProgramKey = owner.Program.Key,
                    .SeparatorBefore = firstOfProgram,
                    .Run = Sub() RunAction(act, c)
                })
                firstOfProgram = False
            Next
            Dim declaredList = owner.Probe?.DeclaredActions
            If declaredList IsNot Nothing AndAlso declaredList.Count > 0 Then
                Dim matching = declaredList.Where(
                    Function(d) d IsNot Nothing AndAlso
                                Not String.IsNullOrWhiteSpace(d.Verb) AndAlso
                                Not String.IsNullOrEmpty(owner.ExeForVerb(d.Verb)) AndAlso
                                DeclaredFileAction.MatchesSelection(d, c) AndAlso
                                DeclaredActionPolicy.MatchesPlacement(d, c)).
                    OrderBy(Function(d) If(String.IsNullOrEmpty(d.Placement?.Group), 1, 0)).
                    ThenBy(Function(d) If(d.Placement?.Group, ""), StringComparer.OrdinalIgnoreCase).
                    ThenBy(Function(d) If(d.Placement IsNot Nothing, d.Placement.Order, 0)).
                    ThenBy(Function(d) DeclaredActionPolicy.ResolveCaption(d, LanguageCode), StringComparer.CurrentCultureIgnoreCase).
                    ThenBy(Function(d) d.Verb, StringComparer.OrdinalIgnoreCase).
                    ToList()
                Dim lastGroup As String = Nothing
                For Each d In matching
                    Dim twinKey = owner.TwinKeyForDeclaredAction(d)
                    If twinKey.Length > 0 Then
                        Dim winner = PreferredTwinProvider(twinKey, c)
                        If winner IsNot owner OrElse Not emittedTwins.Add(twinKey) Then Continue For
                    End If
                    Dim actionId = DeclaredActionPolicy.ActionIdOf(owner.Program.Key, d.Verb)
                    If Not emittedDeclaredIds.Add(actionId) Then Continue For
                    Dim act = d
                    Dim prog = owner
                    Dim groupName = If(act.Placement?.Group, "")
                    Dim sepBefore = firstOfProgram OrElse (lastGroup IsNot Nothing AndAlso Not String.Equals(lastGroup, groupName, StringComparison.OrdinalIgnoreCase))
                    Dim exePath = prog.ExeForVerb(act.Verb)
                    Dim glyphId = If(Not String.IsNullOrWhiteSpace(act.Meaning) AndAlso BarGlyphs.Find(_store, act.Meaning) IsNot Nothing, act.Meaning, "")
                    list.Add(New ShellMenuExtra With {
                        .Text = DeclaredActionPolicy.ResolveCaption(act, LanguageCode),
                        .IconPath = exePath,
                        .GlyphId = glyphId,
                        .ActionId = actionId,
                        .ProgramKey = prog.Program.Key,
                        .GroupName = groupName,
                        .SortOrder = If(act.Placement IsNot Nothing, act.Placement.Order, 0),
                        .IsDeclared = True,
                        .SeparatorBefore = sepBefore,
                        .Run = Sub() RunDeclaredFileAction(prog, act, c)
                    })
                    firstOfProgram = False
                    lastGroup = groupName
                Next
            End If
        Next
        Dim captionCounts As New Dictionary(Of String, Integer)(StringComparer.OrdinalIgnoreCase)
        For Each entry In list
            Dim key = If(entry.Text, "").Trim()
            If key.Length = 0 Then Continue For
            If captionCounts.ContainsKey(key) Then captionCounts(key) += 1 Else captionCounts(key) = 1
        Next
        For Each entry In list
            If Not entry.IsDeclared Then Continue For
            Dim key = If(entry.Text, "").Trim()
            Dim count As Integer = 0
            If captionCounts.TryGetValue(key, count) AndAlso count > 1 Then
                Dim owner = FoundProgramByKey(entry.ProgramKey)
                Dim progName = DeclaredActionPolicy.EffectiveProgramName(owner, LanguageCode)
                If progName.Length > 0 AndAlso key.IndexOf(progName, StringComparison.CurrentCultureIgnoreCase) < 0 Then
                    entry.Text = key & " (" & progName & ")"
                End If
            End If
        Next
        Return list
    End Function

    ' Checks whether the installed copy of a declared-action program is currently running (AF.1).
    Friend Function IsDeclaredProgramRunning(owner As FoundProgram) As Boolean
        If owner Is Nothing OrElse Not owner.Installed Then Return False
        If ProgramRunningProbeForTest IsNot Nothing Then Return ProgramRunningProbeForTest.Invoke(owner)
        If owner.InUse IsNot Nothing AndAlso owner.InUse.Running Then Return True
        Dim exePath = If(owner.InUse?.Path, "")
        If String.IsNullOrWhiteSpace(exePath) Then Return False
        Try
            Dim full = Path.GetFullPath(exePath)
            Dim procName = Path.GetFileNameWithoutExtension(full)
            If String.IsNullOrWhiteSpace(procName) Then Return False
            For Each p In Process.GetProcessesByName(procName)
                Try
                    Dim fileName = p.MainModule?.FileName
                    If Not String.IsNullOrEmpty(fileName) AndAlso String.Equals(Path.GetFullPath(fileName), full, StringComparison.OrdinalIgnoreCase) Then
                        Return True
                    End If
                Catch
                Finally
                    p.Dispose()
                End Try
            Next
        Catch
        End Try
        Return False
    End Function

    Friend Function CanQueueDeclaredAction(owner As FoundProgram, declared As DeclaredFileAction) As Boolean
        If owner Is Nothing OrElse Not owner.Installed OrElse declared Is Nothing Then Return False
        Return DeclaredFileAction.DeriveQueueable(declared, IsDeclaredProgramRunning(owner))
    End Function

    ' Runtime CommanderAction entries for matching declared fileActions in Ctrl+Shift+P without adding
    ' static orphan ids to Actions.All (FILEDO-1546, FILEDO-1547).
    Friend Function DeclaredCommandListActions(c As ActionContext) As List(Of CommanderAction)
        Dim list As New List(Of CommanderAction)()
        If IsVirtualProgramContext(c) Then Return list
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each fp As FoundProgram In FoundPrograms
            If Not fp.Installed OrElse Not IsProgramShown(fp.Program.Key) Then Continue For
            Dim declaredList = fp.Probe?.DeclaredActions
            If declaredList Is Nothing OrElse declaredList.Count = 0 Then Continue For
            Dim prog = fp
            For Each d In declaredList
                If d Is Nothing OrElse String.IsNullOrWhiteSpace(d.Verb) Then Continue For
                If String.IsNullOrEmpty(prog.ExeForVerb(d.Verb)) Then Continue For
                If Not DeclaredFileAction.MatchesSelection(d, c) Then Continue For
                Dim actionId = DeclaredActionPolicy.ActionIdOf(prog.Program.Key, d.Verb)
                If Not seen.Add(actionId) Then Continue For
                Dim decl = d
                Dim isQueueable = CanQueueDeclaredAction(prog, decl)
                Dim supportsJob = isQueueable AndAlso decl.ProgressEvents
                Dim act As New CommanderAction(actionId, 1, ActionTarget.Panel, ActionRuns.OwnerProgram) With {
                    .Command = prog.Program.Key,
                    .CanRunAsJob = supportsJob,
                    .Title = Function(lang) DeclaredActionPolicy.CommandListCaption(prog, decl, lang),
                    .CustomFit = Function(ctx) DeclaredFileAction.MatchesSelection(decl, ctx),
                    .Handler = Sub(ctx) RunDeclaredFileAction(prog, decl, ctx)
                }
                list.Add(act)
                If supportsJob Then
                    Dim bgAct As New CommanderAction(actionId & ".background", 1, ActionTarget.Panel, ActionRuns.OwnerProgram) With {
                        .Command = prog.Program.Key,
                        .CanRunAsJob = True,
                        .Title = Function(lang) DeclaredActionPolicy.ResolveCaption(decl, lang) & " - " & CommanderText.T("job.background", lang) & " (" & DeclaredActionPolicy.EffectiveProgramName(prog, lang) & ")",
                        .CustomFit = Function(ctx) DeclaredFileAction.MatchesSelection(decl, ctx),
                        .Handler = Sub(ctx) RunDeclaredFileAction(prog, decl, ctx, New JobChoice With {.Place = JobPlace.Background})
                    }
                    Dim qAct As New CommanderAction(actionId & ".queue", 1, ActionTarget.Panel, ActionRuns.OwnerProgram) With {
                        .Command = prog.Program.Key,
                        .CanRunAsJob = True,
                        .Title = Function(lang) DeclaredActionPolicy.ResolveCaption(decl, lang) & " - " & CommanderText.T("job.queueButton", lang) & " (" & DeclaredActionPolicy.EffectiveProgramName(prog, lang) & ")",
                        .CustomFit = Function(ctx) DeclaredFileAction.MatchesSelection(decl, ctx),
                        .Handler = Sub(ctx) RunDeclaredFileAction(prog, decl, ctx, New JobChoice With {.Place = JobPlace.Queue})
                    }
                    list.Add(bgAct)
                    list.Add(qAct)
                End If
            Next
        Next
        Return list
    End Function

    ' Executes one declared APP-COMMANDS 0.9 section 13 fileAction directly or through Commander's job host
    ' when queueable with progress.events (FILEDO-1546, FILEDO-1547), enforcing AF.1, AF.4, rule 13, and refresh.
    Friend Sub RunDeclaredFileAction(owner As FoundProgram, declared As DeclaredFileAction, c As ActionContext,
                                     Optional presetChoice As JobChoice = Nothing)
        If owner Is Nothing OrElse Not owner.Installed OrElse declared Is Nothing OrElse c Is Nothing Then Return
        If Not DeclaredFileAction.MatchesSelection(declared, c) Then Return
        Dim host = If(c.Host, ActiveHost)
        Dim exe = owner.ExeForVerb(declared.Verb)
        If String.IsNullOrEmpty(exe) Then
            ShowNote(host, ProgramFunctions.UpdateNeededLine(owner.Program.Name, LanguageCode))
            Return
        End If
        Dim isQueueable = CanQueueDeclaredAction(owner, declared)
        ' AF.1: non-queueable declared actions may never be backgrounded or queued.
        If presetChoice IsNot Nothing AndAlso presetChoice.Place <> JobPlace.Start AndAlso Not isQueueable Then
            ShowNote(host, CommanderText.T("decl.err.notQueueable", LanguageCode))
            Return
        End If
        Dim useJobHost = isQueueable AndAlso (declared.ProgressEvents OrElse (presetChoice IsNot Nothing AndAlso presetChoice.Place <> JobPlace.Start))
        Dim choice As JobChoice = Nothing
        If useJobHost Then
            If presetChoice IsNot Nothing Then
                If presetChoice.Place = JobPlace.Queue AndAlso String.IsNullOrWhiteSpace(presetChoice.QueueName) Then
                    choice = AskQueue()
                    If choice Is Nothing Then Return
                Else
                    choice = presetChoice
                End If
            ElseIf DeclaredJobChoiceForTest IsNot Nothing Then
                choice = DeclaredJobChoiceForTest.Invoke(owner, declared, JobPlace.Start)
                If choice Is Nothing Then Return
                If choice.Place <> JobPlace.Start AndAlso Not isQueueable Then
                    ShowNote(host, CommanderText.T("decl.err.notQueueable", LanguageCode))
                    Return
                End If
            Else
                choice = JobChoice.Now_()
            End If
        End If
        Dim level = DeclaredActionPolicy.ConfirmLevelOf(declared)
        If level <> DeclaredConfirmLevel.None Then
            Dim itemPaths = If(c.Paths.Count > 0, c.Paths, New List(Of String) From {If(c.Folder, "")})
            Dim approved = If(DeclaredConfirmForTest IsNot Nothing,
                              DeclaredConfirmForTest.Invoke(owner, declared, itemPaths, level),
                              DeclaredActionConfirmPrompt.Ask(Me, declared, owner, itemPaths, LanguageCode, AddressOf Role))
            If Not approved Then Return
        End If
        Dim chosenOutput = ""
        Dim defaultFolder = DefaultPictureDestinationFolder(c)
        Dim isFolderOut = DeclaredActionPolicy.IsFolderOutput(declared)
        If Not String.IsNullOrWhiteSpace(declared.OutputOption) Then
            Dim defaultPath As String
            If isFolderOut Then
                defaultPath = defaultFolder
            Else
                Dim avoid As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
                For Each src In c.Paths
                    Try
                        avoid.Add(Path.GetFullPath(src))
                    Catch
                        avoid.Add(src)
                    End Try
                Next
                Dim firstStem = If(c.Paths.Count > 0, DeclaredActionPolicy.FirstNonEmpty(Path.GetFileNameWithoutExtension(c.Paths(0)), "output"), "output")
                Dim firstExt = If(c.Paths.Count > 0, Path.GetExtension(c.Paths(0)).TrimStart("."c), "")
                If firstExt.Length = 0 Then firstExt = "out"
                defaultPath = ProgramFunctions.FreeOutputFile(defaultFolder, firstStem, firstExt, avoid, "-out")
            End If
            If DeclaredOutputPromptForTest IsNot Nothing Then
                chosenOutput = If(DeclaredOutputPromptForTest.Invoke(owner, declared, isFolderOut, defaultPath), "").Trim()
            Else
                chosenOutput = PromptDeclaredOutput(declared, isFolderOut, defaultPath)
            End If
            If String.IsNullOrWhiteSpace(chosenOutput) Then Return
            If isFolderOut Then
                Try
                    If Not Directory.Exists(chosenOutput) Then
                        Dim parent = Path.GetDirectoryName(Path.TrimEndingDirectorySeparator(chosenOutput))
                        If Not String.IsNullOrEmpty(parent) AndAlso Directory.Exists(parent) Then Directory.CreateDirectory(chosenOutput)
                    End If
                Catch
                    ShowNote(host, String.Format(CultureInfo.CurrentCulture, CommanderText.T("cmdline.failed", LanguageCode), owner.Program.Name))
                    Return
                End Try
            End If
        End If
        Dim outputDir = If(isFolderOut AndAlso chosenOutput.Length > 0,
                           chosenOutput,
                           If(chosenOutput.Length > 0,
                              DeclaredActionPolicy.FirstNonEmpty(SafeParentDirectory(chosenOutput), defaultFolder),
                              defaultFolder))
        Dim req As New DeclaredInvocationRequest With {
            .Inputs = c.Paths,
            .WorkingDir = If(c.Folder, ""),
            .OutputPath = If(Not isFolderOut AndAlso chosenOutput.Length > 0, chosenOutput, ""),
            .DestinationFolder = outputDir
        }
        Dim plan = DeclaredActionPolicy.BuildInvocationSteps(declared, req)
        If Not plan.Ok Then
            plan.CleanupTempFiles()
            ShowNote(host, CommanderText.T(plan.ErrorKey, LanguageCode))
            Return
        End If
        Dim passJson = declared.HasJsonArg OrElse owner.Probe.JsonVerbs.Contains(declared.Verb)
        Dim passResult = declared.HasResultArg OrElse owner.Probe.ResultVerbs.Contains(declared.Verb)
        Dim workingDir = If(Not String.IsNullOrWhiteSpace(c.Folder), c.Folder, If(Path.GetDirectoryName(exe), ""))
        If useJobHost Then
            Dim dest = If(Not String.IsNullOrWhiteSpace(chosenOutput), chosenOutput, outputDir)
            Dim caption = DeclaredActionPolicy.ResolveCaption(declared, LanguageCode)
            Dim describe = If(Not String.IsNullOrWhiteSpace(dest), caption & " -> " & dest, caption)
            Dim payload As New ProgramJobPayload With {
                .ProgramKey = owner.Program.Key,
                .ProgramName = DeclaredActionPolicy.EffectiveProgramName(owner, LanguageCode),
                .Executable = exe,
                .Verb = declared.Verb,
                .Destination = dest,
                .Describe = describe,
                .PassJsonFlag = passJson,
                .PassResultFlag = passResult,
                .PassEventsFlag = declared.ProgressEvents
            }
            For Each stepArgs In plan.Steps
                payload.Steps.Add(New List(Of String)(stepArgs))
            Next
            Dim capturedPlan = plan
            Dim capturedDeclared = declared
            Dim capturedCtx = c
            Dim capturedChosenOut = chosenOutput
            StartProgramJob(owner, payload, c.Paths, choice, workingDir,
                            after:=Sub(rec)
                                       Try
                                           If rec IsNot Nothing AndAlso (rec.State = "done" OrElse rec.State = "stopped") Then
                                               RefreshPanelsForDeclaredAction(capturedDeclared, capturedCtx, capturedPlan.ResolvedOutputs, capturedChosenOut)
                                           End If
                                       Finally
                                           capturedPlan.CleanupTempFiles()
                                       End Try
                                   End Sub,
                            declaredAction:=declared,
                            onNotStarted:=Sub() capturedPlan.CleanupTempFiles())
            Return
        End If
        Dim isGated = DeclaredActionPolicy.IsRule13Gated(declared)
        RunProgramWork(
            Function()
                Try
                    If isGated Then
                        Dim preflight = CheckRestrictedSwitchStatus(owner, declared.Verb, workingDir)
                        If preflight IsNot Nothing Then Return preflight
                    End If
                    Dim lastReply As ProgramCallReply = New ProgramCallReply With {.ExitCode = 0}
                    For Each stepArgs In plan.Steps
                        lastReply = CallProgramVerb(owner, declared.Verb, exe, stepArgs, passJson, passResult, workingDir)
                        If Not lastReply.Ok Then Return lastReply
                    Next
                    Return lastReply
                Finally
                    plan.CleanupTempFiles()
                End Try
            End Function,
            Sub(reply)
                Dim swEval = DeclaredActionPolicy.EvaluateSwitchGate(owner, declared, reply, LanguageCode)
                If swEval.Blocked Then
                    ShowProgramSwitchRefusal(owner, declared)
                    Return
                End If
                If Not reply.Ok Then
                    HandleProgramFailure(owner, reply)
                    Return
                End If
                If Not String.IsNullOrWhiteSpace(reply.Message) Then ShowNote(host, reply.Message)
                RefreshPanelsForDeclaredAction(declared, c, plan.ResolvedOutputs, chosenOutput)
            End Sub)
    End Sub

    Private Function PromptDeclaredOutput(declared As DeclaredFileAction, isFolderOut As Boolean, defaultPath As String) As String
        Dim title = DeclaredActionPolicy.ResolveCaption(declared, LanguageCode)
        If isFolderOut Then
            Dim dlg As New Microsoft.Win32.OpenFolderDialog() With {
                .Title = title,
                .InitialDirectory = If(Directory.Exists(defaultPath), defaultPath, "")
            }
            Return If(dlg.ShowDialog(Me) = True AndAlso Not String.IsNullOrWhiteSpace(dlg.FolderName), dlg.FolderName.Trim(), "")
        End If
        Dim saveDlg As New Microsoft.Win32.SaveFileDialog() With {
            .Title = title,
            .FileName = Path.GetFileName(defaultPath),
            .InitialDirectory = DeclaredActionPolicy.FirstNonEmpty(SafeParentDirectory(defaultPath), ""),
            .OverwritePrompt = False
        }
        Return If(saveDlg.ShowDialog(Me) = True AndAlso Not String.IsNullOrWhiteSpace(saveDlg.FileName), saveDlg.FileName.Trim(), "")
    End Function

    Private Sub RefreshPanelsForDeclaredAction(declared As DeclaredFileAction, c As ActionContext,
                                               resolvedOutputs As IList(Of String), chosenOutput As String)
        Dim target = DeclaredActionPolicy.RefreshTargetOf(declared)
        Dim refreshed As New List(Of PanelHost)()
        Dim addHost = Sub(h As PanelHost)
                          If h IsNot Nothing AndAlso Not refreshed.Any(Function(existing) existing Is h) Then
                              refreshed.Add(h)
                          End If
                      End Sub
        Select Case target
            Case DeclaredRefreshTarget.None
            Case DeclaredRefreshTarget.SourcePanel
                addHost(If(c.Host, ActiveHost))
            Case DeclaredRefreshTarget.OutputFolder
                Dim outputFolders As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
                Dim addFolder = Sub(raw As String)
                                    Dim norm = NormalizeFolderKey(raw)
                                    If norm.Length > 0 Then outputFolders.Add(norm)
                                End Sub
                If DeclaredActionPolicy.IsFolderOutput(declared) AndAlso Not String.IsNullOrWhiteSpace(chosenOutput) Then
                    addFolder(chosenOutput)
                ElseIf Not String.IsNullOrWhiteSpace(chosenOutput) AndAlso Directory.Exists(chosenOutput) Then
                    addFolder(chosenOutput)
                End If
                If resolvedOutputs IsNot Nothing Then
                    For Each outPath In resolvedOutputs
                        If String.IsNullOrWhiteSpace(outPath) Then Continue For
                        If Directory.Exists(outPath) Then
                            addFolder(outPath)
                        Else
                            addFolder(SafeParentDirectory(outPath))
                        End If
                    Next
                End If
                If outputFolders.Count = 0 Then addFolder(DefaultPictureDestinationFolder(c))
                For Each candidate In {LeftHost, RightHost, c.Host, c.OtherHost}
                    If candidate Is Nothing OrElse candidate.View Is Nothing Then Continue For
                    Dim hostFolder = NormalizeFolderKey(candidate.View.Folder)
                    If hostFolder.Length > 0 AndAlso outputFolders.Contains(hostFolder) Then addHost(candidate)
                Next
            Case DeclaredRefreshTarget.BothPanels
                addHost(If(c.Host, ActiveHost))
                addHost(If(c.OtherHost, OtherHost))
                addHost(LeftHost)
                addHost(RightHost)
        End Select
        OnDeclaredRefreshForTest?.Invoke(target, refreshed)
        For Each h In refreshed
            h.RereadKeepingMarks()
        Next
    End Sub

    Private Shared Function SafeParentDirectory(filePath As String) As String
        If String.IsNullOrWhiteSpace(filePath) Then Return ""
        Try
            Return If(Path.GetDirectoryName(filePath), "")
        Catch
            Return ""
        End Try
    End Function

    Private Shared Function NormalizeFolderKey(raw As String) As String
        If String.IsNullOrWhiteSpace(raw) Then Return ""
        Try
            Return Path.GetFullPath(raw.Trim()).TrimEnd("\"c, "/"c)
        Catch
            Return raw.Trim().TrimEnd("\"c, "/"c)
        End Try
    End Function

    ' ---- folder AI assistant context-menu model and handoff (FILEDO-0733) --------------------------

    ' Resolves the normalized absolute local folder for an assistant handoff without enumerating or
    ' reading folder contents (Directory.Exists only via AssistantLauncher.ValidateFolder).
    Private Shared Function ResolveAssistantFolder(c As ActionContext) As String
        If c Is Nothing OrElse String.IsNullOrWhiteSpace(c.Folder) Then Return Nothing
        If Places.IsInsideArchive(c.Folder) OrElse SecretPlace.IsInside(c.Folder) OrElse
           DevicePlace.IsDevicePath(c.Folder) OrElse DevicePlace.IsListPath(c.Folder) OrElse AddonPlace.IsAddonPath(c.Folder) OrElse
           WorkingListStore.IsWorkingListPath(c.Folder) Then
            Return Nothing
        End If
        Dim raw = c.Folder
        If c.Items IsNot Nothing AndAlso c.Items.Count = 1 AndAlso c.Items(0).IsFolder AndAlso Not c.Items(0).IsParent AndAlso c.Paths.Count > 0 Then
            raw = c.Paths(0)
        End If
        Dim normalized As String = Nothing
        If AssistantLauncher.ValidateFolder(raw, normalized).HasValue Then Return Nothing
        Return normalized
    End Function

    ' Callable installed assistants for the folder context menu and Shift+F10 (FILEDO-0733).
    ' Strictly read-only: lists only callable, non-stale assistants, never launches a process or
    ' touches the clipboard until the person explicitly invokes an item.
    Friend Function AssistantContextMenuItems(c As ActionContext) As List(Of ShellMenuExtra)
        Dim list As New List(Of ShellMenuExtra)()
        Dim targetFolder = ResolveAssistantFolder(c)
        If String.IsNullOrEmpty(targetFolder) OrElse FoundAssistants Is Nothing OrElse FoundAssistants.Count = 0 Then
            Return list
        End If
        For Each fa As FoundAssistant In FoundAssistants
            If fa Is Nothing OrElse fa.Assistant Is Nothing Then Continue For
            If Not fa.Installed OrElse fa.StalePin OrElse fa.InUse Is Nothing OrElse Not fa.InUse.Callable Then Continue For
            Dim candidate = fa
            Dim folder = targetFolder
            Dim iconPath = If(String.IsNullOrWhiteSpace(candidate.InUse.Aumid), If(candidate.InUse.Path, ""), "")
            list.Add(New ShellMenuExtra With {
                .Text = candidate.Assistant.Name,
                .IconPath = iconPath,
                .ActionId = "assistant." & candidate.Assistant.Key,
                .ProgramKey = candidate.Assistant.Key,
                .Run = Sub() LaunchAssistantForFolder(candidate, folder)
            })
        Next
        Return list
    End Function

    ' Explicitly launches the chosen assistant for the normalized folder, re-validating the target
    ' immediately before launch through AssistantLauncher.
    Friend Function LaunchAssistantForFolder(found As FoundAssistant, folder As String) As LaunchResult
        Dim launcher = If(AssistantLauncherForTest, New AssistantLauncher(New ProductionProcessStarter(), New ProductionClipboardWriter()))
        Dim result = launcher.LaunchFound(found, folder)
        Dim name = If(found?.Assistant?.Name, "assistant")
        Select Case result.Outcome
            Case LaunchOutcome.Launched
            Case LaunchOutcome.ClipboardCopied
                ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("assistant.clipboardCopied", LanguageCode), name))
            Case LaunchOutcome.ClipboardFailed
                ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("assistant.clipboardFailed", LanguageCode), name, result.Detail))
            Case Else
                ShowNote(ActiveHost, String.Format(CultureInfo.CurrentCulture, CommanderText.T("assistant.launchFailed", LanguageCode), name))
        End Select
        Return result
    End Function

End Class
