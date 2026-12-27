Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Threading.Tasks

' The choices of the Operations and Programs pages (FILEDO-0469): each is written at once and read by the
' action it changes. Also the two things those pages ask of the window: a new search for the owner's
' programs and a program's own settings window.
Partial Public Class CommanderWindow

    Friend Const RecycleSetting As String = "files.recycle"
    Friend Const LowPrioritySetting As String = "jobs.lowPriority"
    Friend Const FolderDatesSetting As String = "jobs.keepFolderDates"
    Friend Const MediaOpenSetting As String = "open.media"
    Friend Const ViewerSetting As String = "open.viewer"

    Friend Sub SetOperationText(name As String, value As String)
        _store.SharedPart.SetString(name, If(value, ""))
        SaveShared()
    End Sub

    Friend Sub SetOperationFlag(name As String, value As Boolean)
        _store.SharedPart.SetFlag(name, value)
        SaveShared()
    End Sub

    Friend ReadOnly Property MediaOpensInFms As Boolean
        Get
            Return Not String.Equals(_store.SharedPart.GetString(MediaOpenSetting), "windows", StringComparison.OrdinalIgnoreCase)
        End Get
    End Property

    ' A copy or move put in the background or a queue runs at low priority when the owner chose so.
    Friend Sub AddLowPriority(command As List(Of String), kind As RunKind, place As JobPlace)
        If place = JobPlace.Start OrElse (kind <> RunKind.Copy AndAlso kind <> RunKind.Move) Then Return
        If _store.SharedPart.GetFlag(LowPrioritySetting, False) Then command.Add("--background")
    End Sub

    ' Copies and moves keep the source folders' dates unless the owner turned that off (FILEDO-0481).
    Friend Sub AddFolderDates(command As List(Of String), kind As RunKind)
        If kind <> RunKind.Copy AndAlso kind <> RunKind.Move Then Return
        If _store.SharedPart.GetFlag(FolderDatesSetting, True) Then command.Add("--keep-folder-dates")
    End Sub

    ' Test seam: intercepts ViewerRouter launches (built-in or external) without spawning windows or processes.
    Friend Property ViewerLaunchOverride As Action(Of ViewerRoutePlan)
    ' Test seam: supplies the file name for Shift+F4 without showing TextPrompt.
    Friend Property NewTextPromptForTest As Func(Of String, String)

    Friend Function FmsWinExecutable() As String
        Dim owner = FoundPrograms.FirstOrDefault(Function(f) f.Installed AndAlso IsProgramShown(f.Program.Key) AndAlso
                                                             String.Equals(f.Program.Key, "fms", StringComparison.OrdinalIgnoreCase))
        If owner Is Nothing OrElse owner.InUse Is Nothing Then Return ""
        Return If(owner.ExeForVerb("open"), owner.InUse.Path)
    End Function

    Friend Function Doc2HtmlExecutable() As String
        Dim owner = FoundPrograms.FirstOrDefault(Function(f) f.Installed AndAlso IsProgramShown(f.Program.Key) AndAlso
                                                             String.Equals(f.Program.Key, "doc2html", StringComparison.OrdinalIgnoreCase))
        If owner Is Nothing OrElse owner.InUse Is Nothing Then Return ""
        Return If(owner.InUse.Path, "")
    End Function

    Private Function EffectiveWorkingDir(c As ActionContext, filePath As String) As String
        If c IsNot Nothing AndAlso (WorkingListStore.IsWorkingListPath(c.Folder) OrElse (c.Host IsNot Nothing AndAlso c.Host.View.IsBranchView)) Then
            Return If(WorkingList.ParentFolderOf(filePath), "")
        End If
        If c IsNot Nothing AndAlso Not String.IsNullOrEmpty(c.Folder) Then Return c.Folder
        Return If(Path.GetDirectoryName(If(filePath, "")), "")
    End Function

    ' F3: explicit open.viewer override if configured; otherwise per-kind routing (built-in viewer, FMS_Win, doc2html).
    Friend Sub ViewFiles(c As ActionContext)
        Dim viewer = _store.SharedPart.GetString(ViewerSetting)
        If OpenInArchive(c, viewer, CopyOpenMode.View) Then Return
        Dim plans = ViewerRouter.PlanViewSelection(c.Paths, _panelOptions, FmsWinExecutable(), Doc2HtmlExecutable(),
                                                   viewer, MediaOpensInFms,
                                                   Function(p) EffectiveWorkingDir(c, p))
        For Each plan In plans
            LaunchViewerPlan(plan, Nothing, Nothing)
        Next
    End Sub

    ' Shift+F3: cursor file only in TC scheme; selected files routed by name/extension in NC/DN scheme.
    Friend Sub ViewFilesByName(c As ActionContext)
        If OpenInArchive(c, Nothing, CopyOpenMode.ViewByName) Then Return
        Dim cursorPath = If(c.CursorItem IsNot Nothing AndAlso Not c.CursorItem.IsParent AndAlso Not c.CursorItem.IsFolder,
                            If(Not String.IsNullOrEmpty(c.CursorItem.FullPath), c.CursorItem.FullPath, Path.Combine(If(c.Folder, ""), c.CursorItem.Name)),
                            "")
        Dim plans = ViewerRouter.PlanViewByName(c.Paths, cursorPath, Bindings.Scheme, _panelOptions,
                                                FmsWinExecutable(), Doc2HtmlExecutable(), MediaOpensInFms,
                                                Function(p) EffectiveWorkingDir(c, p))
        For Each plan In plans
            LaunchViewerPlan(plan, Nothing, Nothing)
        Next
    End Sub

    ' Alt+F3: second configured viewer; shows a localized message when unset.
    Friend Sub ViewFilesAlt(c As ActionContext)
        If OpenInArchive(c, Nothing, CopyOpenMode.ViewAlt) Then Return
        For Each p In c.Paths
            Dim plan = ViewerRouter.PlanAltView(p, _panelOptions, EffectiveWorkingDir(c, p))
            LaunchViewerPlan(plan, Nothing, Nothing)
            If plan.Kind = ViewerRouteKind.Unset Then Return
        Next
    End Sub

    ' Shift+F4: creates a new text file using non-overwriting numeric-suffix naming and opens it in the primary editor.
    Friend Sub NewTextFile(c As ActionContext)
        Dim folder = If(c?.Folder, "")
        If String.IsNullOrWhiteSpace(folder) OrElse
           Places.IsInsideArchive(folder) OrElse
           SecretPlace.IsInside(folder) OrElse
           DevicePlace.IsDevicePath(folder) OrElse
           NetworkDevices.IsDevicesPath(folder) OrElse DevicePlace.IsListPath(folder) OrElse
           WorkingListStore.IsWorkingListPath(folder) Then
            ShowNote(If(c?.Host, ActiveHost), TT("vroute.newText.noFolder"))
            Return
        End If
        Dim defaultPath = ViewerRouter.NextFreeTextFilePath(folder)
        Dim defaultName = Path.GetFileName(defaultPath)
        Dim stemLen = Path.GetFileNameWithoutExtension(defaultName).Length
        Dim answer = If(NewTextPromptForTest IsNot Nothing,
                        NewTextPromptForTest.Invoke(defaultName),
                        TextPrompt.Ask(Me, TT("vroute.newText.title"), TT("vroute.newText.prompt"),
                                       defaultName, TT("vroute.newText.create"), LanguageCode, AddressOf Role, stemLen))
        If answer Is Nothing Then Return
        Dim problemKey As String = Nothing
        Dim created = ViewerRouter.CreateNewTextFile(folder, answer, problemKey)
        Dim host = If(c?.Host, ActiveHost)
        If created Is Nothing Then
            Dim msg = If(problemKey = "vroute.newText.createFailed",
                         TF(problemKey, answer.Trim()),
                         TT(If(String.IsNullOrEmpty(problemKey), "vroute.newText.badName", problemKey)))
            ShowNote(host, msg)
            Return
        End If
        host?.NavigateTo(folder, Path.GetFileName(created))
        Dim editPlan = ViewerRouter.PlanPrimaryEdit(created, _store.SharedPart.GetString(Questions.EditorSetting), folder)
        LaunchViewerPlan(editPlan, Nothing, Nothing)
    End Sub

    ' Alt+Shift+F4: second configured editor; shows a localized message when unset.
    Friend Sub EditFilesAlt(c As ActionContext)
        If OpenInArchive(c, Nothing, CopyOpenMode.EditAlt) Then Return
        For Each p In c.Paths
            Dim plan = ViewerRouter.PlanAltEdit(p, _panelOptions, EffectiveWorkingDir(c, p))
            LaunchViewerPlan(plan, Nothing, Nothing)
            If plan.Kind = ViewerRouteKind.Unset Then Return
        Next
    End Sub

    ' Plans one temporary copy extracted from an archive, container or device.
    Friend Function PlanTempCopy(copyPath As String, viewer As String, mode As CopyOpenMode) As ViewerRoutePlan
        Dim wd = If(Path.GetDirectoryName(If(copyPath, "")), "")
        Select Case mode
            Case CopyOpenMode.View
                Return ViewerRouter.PlanView(copyPath, _panelOptions, FmsWinExecutable(), Doc2HtmlExecutable(), viewer, MediaOpensInFms, wd)
            Case CopyOpenMode.ViewByName
                Return ViewerRouter.PlanView(copyPath, _panelOptions, FmsWinExecutable(), Doc2HtmlExecutable(), "", MediaOpensInFms, wd)
            Case CopyOpenMode.ViewAlt
                Return ViewerRouter.PlanAltView(copyPath, _panelOptions, wd)
            Case CopyOpenMode.Edit
                Return ViewerRouter.PlanPrimaryEdit(copyPath, _store.SharedPart.GetString(Questions.EditorSetting), wd)
            Case CopyOpenMode.EditAlt
                Return ViewerRouter.PlanAltEdit(copyPath, _panelOptions, wd)
            Case Else
                If Not String.IsNullOrWhiteSpace(viewer) Then
                    Return New ViewerRoutePlan With {
                        .Kind = ViewerRouteKind.CustomViewer,
                        .FileKind = ViewerRouter.Classify(copyPath),
                        .Executable = viewer.Trim(),
                        .Arguments = New List(Of String) From {copyPath},
                        .TargetPath = copyPath,
                        .WorkingDirectory = wd
                    }
                End If
                Return New ViewerRoutePlan With {
                    .Kind = ViewerRouteKind.WindowsDefault,
                    .FileKind = ViewerRouter.Classify(copyPath),
                    .TargetPath = copyPath,
                    .WorkingDirectory = wd
                }
        End Select
    End Function

    Friend Sub LaunchViewerPlan(plan As ViewerRoutePlan, onProcess As Action(Of Process), onDone As Action)
        If plan Is Nothing Then
            onDone?.Invoke()
            Return
        End If
        If plan.UsedFallback AndAlso Not String.IsNullOrEmpty(plan.NoteKey) Then
            Dim viaKey = If(plan.Kind = ViewerRouteKind.WindowsDefault, "vroute.fallback.windows", "vroute.fallback.viewer")
            ShowNote(ActiveHost, TF(plan.NoteKey, TT(viaKey)))
        End If
        If plan.Kind = ViewerRouteKind.Unset Then
            If Not String.IsNullOrEmpty(plan.NoteKey) Then ShowNote(ActiveHost, TT(plan.NoteKey))
            FocusPanel(ActiveHost)
            onDone?.Invoke()
            Return
        End If
        If ViewerLaunchOverride IsNot Nothing Then
            ViewerLaunchOverride.Invoke(plan)
            FocusPanel(ActiveHost)
            onDone?.Invoke()
            Return
        End If
        If plan.Kind = ViewerRouteKind.AddonViewer Then
            LaunchAddonViewer(plan, onDone)
            Return
        End If
        If plan.Kind = ViewerRouteKind.BuiltInViewer Then
            Try
                Dim win = TextViewerWindow.OpenFile(Me, plan.TargetPath, LanguageCode, AddressOf Role)
                AddHandler win.Closed, Sub()
                                           If IsVisible Then Activate()
                                           FocusPanel(ActiveHost)
                                           onDone?.Invoke()
                                       End Sub
            Catch
                ShowNote(ActiveHost, String.Format(CommanderText.T("cmdline.failed", LanguageCode), Path.GetFileName(plan.TargetPath)))
                FocusPanel(ActiveHost)
                onDone?.Invoke()
            End Try
            Return
        End If
        Dim info = ViewerRouter.BuildProcessStartInfo(plan)
        If info Is Nothing Then
            FocusPanel(ActiveHost)
            onDone?.Invoke()
            Return
        End If
        Try
            Dim proc = Process.Start(info)
            If onProcess IsNot Nothing Then
                onProcess.Invoke(proc)
            Else
                proc?.Dispose()
            End If
        Catch
            ShowNote(ActiveHost, String.Format(CommanderText.T("cmdline.failed", LanguageCode), Path.GetFileName(info.FileName)))
            FocusPanel(ActiveHost)
            onDone?.Invoke()
        End Try
    End Sub

    ' Test seam: supplies a synthetic ProgramFinder for SearchProgramsAgain without probing the real machine.
    Friend Property ProgramFinderFactory As Func(Of FinderSources, ProgramFinder)

    ' Searches for the owner's programs again (a new pinned copy, "Search again"), then calls done.
    Friend Sub SearchProgramsAgain(Optional done As Action = Nothing)
        Dim sources As New FinderSources() With {.Pinned = ProgramFinder.ReadPinned(_store.PcPart)}
        Dim finder = If(ProgramFinderFactory IsNot Nothing, ProgramFinderFactory.Invoke(sources),
                        New ProgramFinder(sources) With {.Cache = ProgramFinder.ReadCache(_store.PcPart)})
        If ProgramsInline Then
            ApplyFoundPrograms(finder.FindAll(), finder.Cache)
            done?.Invoke()
            Return
        End If
        Task.Run(Function() finder.FindAll()).ContinueWith(
            Sub(t)
                If t.IsFaulted OrElse t.Result Is Nothing Then Return
                Dispatcher.BeginInvoke(Sub()
                                           ApplyFoundPrograms(t.Result, finder.Cache)
                                           done?.Invoke()
                                       End Sub)
            End Sub)
    End Sub

    ' The owner's choice of copy; an empty path goes back to the finder's own choice.
    Friend Sub PinProgram(key As String, path As String)
        ProgramFinder.Pin(_store.PcPart, key, path)
        Try
            _store.PcPart.Save()
        Catch
            ' A settings folder that cannot be written keeps the choice for this start only.
        End Try
    End Sub

    ' How a program's own settings window is opened; Nothing when Commander knows no way (no row then).
    Friend Shared Function OwnSettingsArguments(found As FoundProgram) As String()
        If found Is Nothing OrElse Not found.Installed Then Return Nothing
        Select Case found.Program.Key
            Case "fms"
                Return If(found.Probe.Verbs.Contains("settings open"), New String() {"settings", "open", "general"}, Nothing)
            Case "streams"
                Return If(found.Probe.Verbs.Contains("show") AndAlso found.Probe.ShowPages.Contains("settings-general"),
                          New String() {"show", "--page", "settings-general"}, Nothing)
            Case "sharemanager", "cyrflip"
                Return New String() {"show"}
            Case "oneclickrunner"
                ' A plain start of OneClickRunner is its Settings window.
                Return New String() {}
        End Select
        Return Nothing
    End Function

    Friend Sub OpenOwnSettings(found As FoundProgram)
        Dim args = OwnSettingsArguments(found)
        If args Is Nothing Then Return
        Dim exe = If(found.ExeForVerb(If(found.Program.Key = "fms", "settings open", "show")), found.InUse.Path)
        Dim info As New ProcessStartInfo(exe) With {
            .UseShellExecute = False, .WorkingDirectory = If(Path.GetDirectoryName(exe), "")}
        For Each a In args
            info.ArgumentList.Add(a)
        Next
        Try
            HandOffStart.Invoke(info)
        Catch
            ShowNote(ActiveHost, String.Format(CommanderText.T("cmdline.failed", LanguageCode), found.Program.Name))
        End Try
    End Sub
End Class
