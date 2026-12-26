Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports Sza.UiKit.Model

' Self-test for F3 routing by file kind, Shift+F3, Alt+F3, Shift+F4 and Alt+Shift+F4
' (FILEDO-0713, phase P06 of FILEDO-0384).
Friend Module SelfTestViewerRouting

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        Dim folder = Path.Combine(root, "viewer-routing")
        Directory.CreateDirectory(folder)

        CheckClassification()
        CheckPerKindF3Dispatch(folder)
        CheckShiftF3SchemeBehavior(folder)
        CheckAltViewAndEdit(folder)
        CheckShiftF4NoOverwrite(folder)
        CheckOptionsRoundTripAndTexts(folder)
        CheckWindowWiringAndTempCopies(folder)
        CheckPrimaryEditAndSettings(folder)
    End Sub

    Private Sub CheckClassification()
        Dim ok = ViewerRouter.Classify("notes.txt") = ViewerFileKind.TextOrBinary AndAlso
                 ViewerRouter.Classify("app.log") = ViewerFileKind.TextOrBinary AndAlso
                 ViewerRouter.Classify("readme.md") = ViewerFileKind.TextOrBinary AndAlso
                 ViewerRouter.Classify("index.html") = ViewerFileKind.TextOrBinary AndAlso
                 ViewerRouter.Classify("data.bin") = ViewerFileKind.TextOrBinary AndAlso
                 ViewerRouter.Classify("noext") = ViewerFileKind.TextOrBinary AndAlso
                 ViewerRouter.Classify("photo.JPG") = ViewerFileKind.Media AndAlso
                 ViewerRouter.Classify("clip.mp4") = ViewerFileKind.Media AndAlso
                 ViewerRouter.Classify("song.flac") = ViewerFileKind.Media AndAlso
                 ViewerRouter.Classify("book.epub") = ViewerFileKind.Document AndAlso
                 ViewerRouter.Classify("novel.fb2") = ViewerFileKind.Document AndAlso
                 ViewerRouter.Classify("report.pdf") = ViewerFileKind.Document AndAlso
                 ViewerRouter.Classify("sheet.docx") = ViewerFileKind.Document AndAlso
                 ViewerRouter.Classify("scan.djvu") = ViewerFileKind.Document
        Check("vroute:classify-kinds", ok)
    End Sub

    Private Sub CheckPerKindF3Dispatch(folder As String)
        Dim opts As New PanelOptions()
        Dim fmsExe = Path.Combine(folder, "FastMediaSorter_LITE.exe")
        Dim docExe = Path.Combine(folder, "doc-html-translate.exe")
        Dim customViewer = Path.Combine(folder, "custom-viewer.exe")

        Dim txtFile = Path.Combine(folder, "app.log")
        Dim binFile = Path.Combine(folder, "dump.bin")
        Dim imgFile = Path.Combine(folder, "photo.png")
        Dim vidFile = Path.Combine(folder, "clip.mkv")
        Dim audFile = Path.Combine(folder, "track.mp3")
        Dim epubFile = Path.Combine(folder, "book.epub")
        Dim pdfFile = Path.Combine(folder, "manual.pdf")

        ' Text, logs and binary -> built-in viewer.
        Dim pTxt = ViewerRouter.PlanView(txtFile, opts, fmsExe, docExe)
        Dim pBin = ViewerRouter.PlanView(binFile, opts, fmsExe, docExe)
        Check("vroute:f3-text-and-binary-builtin",
              pTxt.Kind = ViewerRouteKind.BuiltInViewer AndAlso Not pTxt.UsedFallback AndAlso
              pBin.Kind = ViewerRouteKind.BuiltInViewer AndAlso Not pBin.UsedFallback)

        ' Media with FMS_Win installed -> FMS_Win open <firstFile>.
        Dim pImg = ViewerRouter.PlanView(imgFile, opts, fmsExe, docExe)
        Dim pAud = ViewerRouter.PlanView(audFile, opts, fmsExe, docExe)
        Check("vroute:f3-media-with-fms",
              pImg.Kind = ViewerRouteKind.FmsWin AndAlso pImg.Executable = fmsExe AndAlso
              pImg.Arguments.Count = 2 AndAlso pImg.Arguments(0) = "open" AndAlso pImg.Arguments(1) = imgFile AndAlso
              pAud.Kind = ViewerRouteKind.FmsWin AndAlso Not pImg.UsedFallback)

        ' Multiple selected media files deduplicate to one FMS_Win launch at the first selected file.
        Dim multiMedia = ViewerRouter.PlanViewSelection({imgFile, vidFile, txtFile}, opts, fmsExe, docExe)
        Check("vroute:f3-media-selection-first-only",
              multiMedia.Count = 2 AndAlso
              multiMedia(0).Kind = ViewerRouteKind.FmsWin AndAlso multiMedia(0).TargetPath = imgFile AndAlso
              multiMedia(1).Kind = ViewerRouteKind.BuiltInViewer AndAlso multiMedia(1).TargetPath = txtFile)

        ' Media without FMS_Win -> built-in viewer fallback (default) or Windows default when configured.
        Dim pImgNoFms = ViewerRouter.PlanView(imgFile, opts, "", docExe)
        Dim winFallbackOpts As New PanelOptions With {.MediaViewFallback = "windows"}
        Dim pImgWinFallback = ViewerRouter.PlanView(imgFile, winFallbackOpts, "", docExe)
        Check("vroute:f3-media-without-fms-fallback",
              pImgNoFms.Kind = ViewerRouteKind.BuiltInViewer AndAlso pImgNoFms.UsedFallback AndAlso
              pImgNoFms.NoteKey = "vroute.fmsFallback" AndAlso
              pImgWinFallback.Kind = ViewerRouteKind.WindowsDefault AndAlso pImgWinFallback.UsedFallback)

        ' Document with doc2html installed -> doc reader.
        Dim pDoc = ViewerRouter.PlanView(epubFile, opts, fmsExe, docExe)
        Dim customReader = Path.Combine(folder, "SumatraPDF.exe")
        Dim readerOpts As New PanelOptions With {.DocReaderPath = customReader}
        Dim pDocOverride = ViewerRouter.PlanView(pdfFile, readerOpts, fmsExe, docExe)
        Check("vroute:f3-doc-with-reader",
              pDoc.Kind = ViewerRouteKind.DocReader AndAlso pDoc.Executable = docExe AndAlso Not pDoc.UsedFallback AndAlso
              pDocOverride.Kind = ViewerRouteKind.DocReader AndAlso pDocOverride.Executable = customReader)

        ' Document without doc2html or configured reader -> fallback.
        Dim pDocNoReader = ViewerRouter.PlanView(epubFile, opts, fmsExe, "")
        Dim pDocWinFallback = ViewerRouter.PlanView(pdfFile, winFallbackOpts, fmsExe, "")
        Check("vroute:f3-doc-without-reader-fallback",
              pDocNoReader.Kind = ViewerRouteKind.BuiltInViewer AndAlso pDocNoReader.UsedFallback AndAlso
              pDocNoReader.NoteKey = "vroute.docFallback" AndAlso
              pDocWinFallback.Kind = ViewerRouteKind.WindowsDefault AndAlso pDocWinFallback.UsedFallback)

        ' Explicit open.viewer overrides per-kind routing.
        Dim pOverride = ViewerRouter.PlanView(imgFile, opts, fmsExe, docExe, customViewer)
        Check("vroute:f3-primary-viewer-override",
              pOverride.Kind = ViewerRouteKind.CustomViewer AndAlso pOverride.Executable = customViewer AndAlso
              pOverride.TargetPath = imgFile)
    End Sub

    Private Sub CheckShiftF3SchemeBehavior(folder As String)
        Dim opts As New PanelOptions()
        Dim fmsExe = Path.Combine(folder, "FastMediaSorter_LITE.exe")
        Dim docExe = Path.Combine(folder, "doc-html-translate.exe")
        Dim f1 = Path.Combine(folder, "one.txt")
        Dim f2 = Path.Combine(folder, "two.jpg")
        Dim f3 = Path.Combine(folder, "three.epub")

        ' Total Commander scheme: cursor file only even when multiple files are selected.
        Dim tcPlans = ViewerRouter.PlanViewByName({f1, f2, f3}, f2, KeyScheme.TotalCommander, opts, fmsExe, docExe)
        Check("vroute:shift-f3-tc-cursor-only",
              tcPlans.Count = 1 AndAlso tcPlans(0).TargetPath = f2 AndAlso tcPlans(0).Kind = ViewerRouteKind.FmsWin)

        ' NC/DN scheme: routes selected files by name/extension.
        Dim ncPlans = ViewerRouter.PlanViewByName({f1, f2, f3}, f1, KeyScheme.NortonDos, opts, fmsExe, docExe)
        Check("vroute:shift-f3-nc-by-name",
              ncPlans.Count = 3 AndAlso
              ncPlans(0).Kind = ViewerRouteKind.BuiltInViewer AndAlso
              ncPlans(1).Kind = ViewerRouteKind.FmsWin AndAlso
              ncPlans(2).Kind = ViewerRouteKind.DocReader)
    End Sub

    Private Sub CheckAltViewAndEdit(folder As String)
        Dim filePath = Path.Combine(folder, "sample.txt")
        Dim emptyOpts As New PanelOptions()
        Dim configuredOpts As New PanelOptions With {
            .SecondViewerPath = Path.Combine(folder, "alt-viewer.exe"),
            .SecondEditorPath = Path.Combine(folder, "alt-editor.exe")
        }

        Dim vUnset = ViewerRouter.PlanAltView(filePath, emptyOpts)
        Dim vSet = ViewerRouter.PlanAltView(filePath, configuredOpts)
        Check("vroute:alt-f3-viewer",
              vUnset.Kind = ViewerRouteKind.Unset AndAlso vUnset.NoteKey = "vroute.altViewerUnset" AndAlso
              vSet.Kind = ViewerRouteKind.CustomViewer AndAlso vSet.Executable = configuredOpts.SecondViewerPath AndAlso
              vSet.TargetPath = filePath)

        Dim eUnset = ViewerRouter.PlanAltEdit(filePath, emptyOpts)
        Dim eSet = ViewerRouter.PlanAltEdit(filePath, configuredOpts)
        Dim ePrimaryDefault = ViewerRouter.PlanPrimaryEdit(filePath, "")
        Check("vroute:alt-shift-f4-editor",
              eUnset.Kind = ViewerRouteKind.Unset AndAlso eUnset.NoteKey = "vroute.altEditorUnset" AndAlso
              eSet.Kind = ViewerRouteKind.CustomViewer AndAlso eSet.Executable = configuredOpts.SecondEditorPath AndAlso
              ePrimaryDefault.Executable = "notepad.exe")
    End Sub

    Private Sub CheckShiftF4NoOverwrite(folder As String)
        Dim subDir = Path.Combine(folder, "new-files")
        Directory.CreateDirectory(subDir)
        Dim problemKey As String = Nothing

        Dim first = ViewerRouter.CreateNewTextFile(subDir, "note.txt", problemKey)
        If first IsNot Nothing Then File.WriteAllText(first, "KEEP_ORIGINAL")
        Dim second = ViewerRouter.CreateNewTextFile(subDir, "note.txt", problemKey)
        Dim third = ViewerRouter.CreateNewTextFile(subDir, "note.txt", problemKey)

        Dim ok = first IsNot Nothing AndAlso Path.GetFileName(first) = "note.txt" AndAlso
                 second IsNot Nothing AndAlso Path.GetFileName(second) = "note (2).txt" AndAlso
                 third IsNot Nothing AndAlso Path.GetFileName(third) = "note (3).txt" AndAlso
                 File.ReadAllText(first) = "KEEP_ORIGINAL" AndAlso
                 File.Exists(second) AndAlso File.Exists(third)
        Check("vroute:shift-f4-no-overwrite", ok,
              String.Format("1={0}, 2={1}, 3={2}", Path.GetFileName(If(first, "")), Path.GetFileName(If(second, "")), Path.GetFileName(If(third, ""))))

        Dim badKey As String = Nothing
        Dim bad1 = ViewerRouter.CreateNewTextFile(subDir, "a/b.txt", badKey)
        Dim bad2 = ViewerRouter.CreateNewTextFile(subDir, "..", badKey)
        Check("vroute:shift-f4-rejects-bad-name", bad1 Is Nothing AndAlso bad2 Is Nothing AndAlso badKey = "vroute.newText.badName")

        Dim nextDefault = Path.GetFileName(ViewerRouter.NextFreeTextFilePath(subDir))
        Check("vroute:shift-f4-default-name", nextDefault = "New file.txt", nextDefault)
    End Sub

    Private Sub CheckOptionsRoundTripAndTexts(folder As String)
        Dim store As New SettingsStore(Path.Combine(folder, "opts"), "SELFTEST-PC")
        store.SharedPart.SetString(PanelOptions.SecondViewerSetting, "C:\Tools\v2.exe")
        store.SharedPart.SetString(PanelOptions.SecondEditorSetting, "C:\Tools\e2.exe")
        store.SharedPart.SetString(PanelOptions.DocReaderSetting, "C:\Tools\doc.exe")
        store.SharedPart.SetString(PanelOptions.FmsWinPathSetting, "C:\Tools\fms.exe")
        store.SharedPart.SetString(PanelOptions.MediaViewFallbackSetting, "windows")
        store.SharedPart.Save()

        Dim reloaded As New SettingsStore(Path.Combine(folder, "opts"), "SELFTEST-PC")
        Dim opts = PanelOptions.Read(reloaded.SharedPart)
        Check("vroute:options-roundtrip",
              opts.SecondViewerPath = "C:\Tools\v2.exe" AndAlso
              opts.SecondEditorPath = "C:\Tools\e2.exe" AndAlso
              opts.DocReaderPath = "C:\Tools\doc.exe" AndAlso
              opts.FmsWinPath = "C:\Tools\fms.exe" AndAlso
              opts.MediaViewFallback = "windows")

        store.SharedPart.SetString(PanelOptions.MediaViewFallbackSetting, "invalid")
        Check("vroute:options-fallback-clamp", PanelOptions.Read(store.SharedPart).MediaViewFallback = "viewer")

        Dim langs = {"en", "ru", "uk", "de", "fr"}
        Dim keys = {
            "vroute.altViewerUnset", "vroute.altEditorUnset", "vroute.newText.title", "vroute.newText.prompt",
            "vroute.newText.create", "vroute.newText.badName", "vroute.newText.createFailed",
            "vroute.newText.noFolder", "vroute.fmsFallback", "vroute.docFallback",
            "vroute.fallback.viewer", "vroute.fallback.windows"
        }
        Dim missing As New List(Of String)()
        For Each l In langs
            For Each k In keys
                Dim text = CommanderText.T(k, l)
                If String.IsNullOrWhiteSpace(text) OrElse text = k Then missing.Add(l & ":" & k)
            Next
        Next
        Check("vroute:five-languages", missing.Count = 0, String.Join(", ", missing))
    End Sub

    Private Sub CheckWindowWiringAndTempCopies(folder As String)
        Dim store As New SettingsStore(Path.Combine(folder, "win"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Try
            Dim ids = {"file.view", "file.viewByName", "file.viewAlt", "file.newText", "file.edit", "file.editAlt"}
            Dim missing = ids.Where(Function(id) w.Actions.Find(id) Is Nothing OrElse w.Actions.Find(id).Handler Is Nothing).ToList()
            Check("vroute:handlers-attached", missing.Count = 0, String.Join(", ", missing))

            Dim work = Path.Combine(folder, "live")
            Directory.CreateDirectory(work)
            Dim sampleTxt = Path.Combine(work, "a.txt")
            File.WriteAllText(sampleTxt, "hello")

            Dim launched As New List(Of ViewerRoutePlan)()
            w.ViewerLaunchOverride = Sub(p) launched.Add(p)
            w.NewTextPromptForTest = Function(defName) "created.txt"

            Dim ctx = ActionContext.ForSelection(work, New List(Of PanelItem) From {New PanelItem("a.txt", 5, DateTime.Now, False)}, New PanelItem("a.txt", 5, DateTime.Now, False))
            ctx.Host = w.LeftHost
            ctx.OtherHost = w.RightHost

            ' Direct temp-copy planning verifies archive/container/device routing without leaking locks.
            Dim tempPlanView = w.PlanTempCopy(sampleTxt, "", CopyOpenMode.View)
            Dim tempPlanAlt = w.PlanTempCopy(sampleTxt, "", CopyOpenMode.ViewAlt)
            Dim tempPlanEditAlt = w.PlanTempCopy(sampleTxt, "", CopyOpenMode.EditAlt)
            Check("vroute:temp-copy-plan",
                  tempPlanView.Kind = ViewerRouteKind.BuiltInViewer AndAlso
                  tempPlanAlt.Kind = ViewerRouteKind.Unset AndAlso
                  tempPlanEditAlt.Kind = ViewerRouteKind.Unset)

            ' Shift+F4 creates file and dispatches editor.
            w.NewTextFile(ctx)
            Dim createdPath = Path.Combine(work, "created.txt")
            Check("vroute:shift-f4-window-flow",
                  File.Exists(createdPath) AndAlso launched.Count = 1 AndAlso launched(0).TargetPath = createdPath)

            ' ArchiveViews session cleanup runs when the routed viewer finishes.
            Dim tempSession = Path.Combine(folder, "temp-session")
            Directory.CreateDirectory(tempSession)
            Dim tempCopy = Path.Combine(tempSession, "inside.txt")
            File.WriteAllText(tempCopy, "arc")
            Dim views As New ArchiveViews() With {.Root = folder}
            w.ShowViewCopies(views, New List(Of String) From {tempCopy}, tempSession, "", CopyOpenMode.View)
            Check("vroute:archive-copy-cleanup", Not Directory.Exists(tempSession) AndAlso launched.Any(Function(p) p.TargetPath = tempCopy))
        Finally
            w.ViewerLaunchOverride = Nothing
            w.NewTextPromptForTest = Nothing
            w.Close()
        End Try
    End Sub

    ' FILEDO-0679: primary F4 editor (configured vs Notepad default), Open with persistence/clear,
    ' file.edit dispatch, and safe launch-failure handling without altering the source file.
    Private Sub CheckPrimaryEditAndSettings(folder As String)
        Dim work = Path.Combine(folder, "edit-flow")
        Directory.CreateDirectory(work)
        Dim spacedFile = Path.Combine(work, "my note.txt")
        File.WriteAllText(spacedFile, "ORIGINAL_CONTENT")

        Dim customExe = "C:\Tools\notepad++.exe"
        Dim defaultPlan = ViewerRouter.PlanPrimaryEdit(spacedFile, "   ", work)
        Dim customPlan = ViewerRouter.PlanPrimaryEdit(spacedFile, "  " & customExe & "  ", work)
        Dim startInfo = ViewerRouter.BuildProcessStartInfo(customPlan)
        Check("vroute:f4-primary-edit-plan",
              defaultPlan.Executable = "notepad.exe" AndAlso
              defaultPlan.TargetPath = spacedFile AndAlso
              defaultPlan.Arguments.Count = 1 AndAlso defaultPlan.Arguments(0) = spacedFile AndAlso
              customPlan.Executable = customExe AndAlso
              customPlan.TargetPath = spacedFile AndAlso
              startInfo IsNot Nothing AndAlso startInfo.FileName = customExe AndAlso
              startInfo.Arguments = """" & spacedFile & """" AndAlso startInfo.UseShellExecute)

        Dim settingsDir = Path.Combine(folder, "edit-settings")
        Dim store As New SettingsStore(settingsDir, "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        w.ProgramsInline = True
        Dim host = CommanderSettings.KitHost(store)
        Dim settingsCtx As New SettingsContext With {.Host = host, .Window = Function() w}
        Try
            Dim page = SettingsPagePrograms.BuildOpenWith(settingsCtx)
            Dim editorRow = page.Groups.SelectMany(Function(g) g.Rows).OfType(Of PathSetting)().
                FirstOrDefault(Function(r) r.Id = "open-editor")
            Check("vroute:open-editor-row-exists", editorRow IsNot Nothing)
            If editorRow Is Nothing Then Return

            editorRow.Write.Invoke(customExe)
            Dim persistedSet = (New SettingsStore(settingsDir, "SELFTEST-PC")).SharedPart.GetString(Questions.EditorSetting, "")

            Dim launched As New List(Of ViewerRoutePlan)()
            w.ViewerLaunchOverride = Sub(p) launched.Add(p)
            Dim item As New PanelItem("my note.txt", 16, DateTime.Now, False)
            Dim ctx = ActionContext.ForSelection(work, New List(Of PanelItem) From {item}, item)
            ctx.Host = w.LeftHost
            ctx.OtherHost = w.RightHost

            Dim ranCustom = w.RunAction(w.Actions.Find("file.edit"), ctx)

            editorRow.Write.Invoke(editorRow.DefaultValue.Invoke())
            Dim persistedCleared = (New SettingsStore(settingsDir, "SELFTEST-PC")).SharedPart.GetString(Questions.EditorSetting, "")
            Dim ranDefault = w.RunAction(w.Actions.Find("file.edit"), ctx)

            Check("vroute:open-editor-persist-and-dispatch",
                  persistedSet = customExe AndAlso persistedCleared = "" AndAlso editorRow.Read.Invoke() = "" AndAlso
                  ranCustom AndAlso ranDefault AndAlso launched.Count = 2 AndAlso
                  launched(0).Executable = customExe AndAlso launched(0).TargetPath = spacedFile AndAlso
                  launched(1).Executable = "notepad.exe" AndAlso launched(1).TargetPath = spacedFile)

            w.ViewerLaunchOverride = Nothing
            Dim threw = False
            Try
                Dim badPlan = ViewerRouter.PlanPrimaryEdit(spacedFile, Path.Combine(folder, "missing-editor-0679.exe"), work)
                w.LaunchViewerPlan(badPlan, Nothing, Nothing)
            Catch
                threw = True
            End Try
            Check("vroute:f4-launch-failure-safe",
                  Not threw AndAlso File.ReadAllText(spacedFile) = "ORIGINAL_CONTENT")
        Finally
            w.ViewerLaunchOverride = Nothing
            w.Close()
        End Try
    End Sub

End Module
