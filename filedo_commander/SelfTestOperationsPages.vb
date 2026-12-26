Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Threading
Imports Sza.UiKit.Model

' The self-test rows of the Operations and Programs pages (FILEDO-0469, run from SelfTestSettings.Run):
' the four pages build inside the Settings window, every question starts at "ask", an absent program has
' no row, and each choice reaches the action it changes.
Friend Module SelfTestOperationsPages

    Private ReadOnly PageIds As String() = {"copy-move-delete", "questions", "my-programs", "open-with"}

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "operations-pages")
        Directory.CreateDirectory(root)
        Dim store As New SettingsStore(Path.Combine(root, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Dim context As New SettingsContext With {.Host = CommanderSettings.KitHost(store), .Window = Function() w}
        CheckMyPrograms(w, context, root)
        CheckPages(w)
        CheckQuestions(w, context)
        CheckChoices(w, context)
        CommanderSettings.CloseForGood()
        Flush()
        w.Close()
    End Sub

    Private Function RowIds(context As SettingsContext, pageId As String) As List(Of String)
        Return CommanderSettings.AllRows(CommanderSettings.Entry(pageId).Build(context)).Select(Function(r) r.Id).ToList()
    End Function

    Private Function Found(key As String, path As String, ParamArray verbs As String()) As FoundProgram
        Dim item As New FoundProgram With {.Program = ProgramFinder.Known().First(Function(p) p.Key = key)}
        If path IsNot Nothing Then
            item.InUse = New ProgramCopy With {.Path = path, .Version = "1.2"}
            item.Copies.Add(item.InUse)
        End If
        For Each v In verbs
            item.Probe.Verbs.Add(v)
        Next
        Return item
    End Function

    Private Sub CheckMyPrograms(w As CommanderWindow, context As SettingsContext, root As String)
        Dim exe = Path.Combine(root, "program.exe")
        w.ApplyFoundPrograms(New List(Of FoundProgram) From {
            Found("fms", exe, "open", "settings open"), Found("cyrflip", Nothing), Found("doc2html", exe)}, Nothing)
        Dim rows = RowIds(context, "my-programs")
        Dim expected As New List(Of String) From {"program-fms", "show-program-fms", "settings-of-fms", "program-doc2html", "show-program-doc2html",
                                                  "twin-picture-sheet", "twin-picture-compare", "programs-again"}
        ' The 7-Zip row is this PC's own (FILEDO-0445), not one of the programs applied above.
        If SevenZip.Found IsNot Nothing Then expected.Insert(expected.Count - 3, "program-7zip")
        Check("opspages:my-programs-rows", rows.SequenceEqual(expected), String.Join(",", rows))
        Check("opspages:no-way-no-settings-row", CommanderWindow.OwnSettingsArguments(Found("fms", exe, "open")) Is Nothing AndAlso
              CommanderWindow.OwnSettingsArguments(Found("cyrflip", Nothing)) Is Nothing)
    End Sub

    Private Sub CheckPages(w As CommanderWindow)
        Dim opened As New List(Of String)()
        For Each id In PageIds
            Dim window = CommanderSettings.Open(w, id)
            Flush()
            If window IsNot Nothing AndAlso window.CurrentPageId = id Then opened.Add(id)
        Next
        Check("opspages:open-in-window", opened.Count = PageIds.Length, String.Join(",", opened))
    End Sub

    Private Sub CheckQuestions(w As CommanderWindow, context As SettingsContext)
        Dim rows = CommanderSettings.AllRows(CommanderSettings.Entry("questions").Build(context)).OfType(Of BoolSetting)().ToList()
        Check("opspages:questions-start-at-ask", rows.Count = Questions.All.Length AndAlso rows.All(Function(r) r.Read.Invoke()),
              CStr(rows.Count))
        For Each r In rows
            r.Write.Invoke(False)
        Next
        Check("opspages:questions-turn-off", Questions.All.All(Function(k) Not Questions.Asks(w.Store.SharedPart, k)))
        For Each r In rows
            r.Write.Invoke(True)
        Next
        Check("opspages:questions-turn-on", Questions.All.All(Function(k) Questions.Asks(w.Store.SharedPart, k)))
    End Sub

    Private Sub CheckChoices(w As CommanderWindow, context As SettingsContext)
        Dim command As New List(Of String) From {"copy"}
        w.AddLowPriority(command, RunKind.Copy, JobPlace.Background)
        w.SetOperationFlag(CommanderWindow.LowPrioritySetting, True)
        w.AddLowPriority(command, RunKind.Copy, JobPlace.Start)
        w.AddLowPriority(command, RunKind.Delete, JobPlace.Background)
        Dim before = command.Count
        w.AddLowPriority(command, RunKind.Move, JobPlace.Queue)
        Check("opspages:low-priority", before = 1 AndAlso command.Last() = "--background", String.Join(" ", command))
        Dim dated As New List(Of String) From {"copy"}
        w.AddFolderDates(dated, RunKind.Copy)
        w.AddFolderDates(dated, RunKind.Delete)
        w.SetOperationFlag(CommanderWindow.FolderDatesSetting, False)
        w.AddFolderDates(dated, RunKind.Move)
        Check("opspages:folder-dates", dated.SequenceEqual({"copy", "--keep-folder-dates"}), String.Join(" ", dated))
        w.SetOperationFlag(CommanderWindow.FolderDatesSetting, True)
        Dim media = w.MediaOpensInFms
        w.SetOperationText(CommanderWindow.MediaOpenSetting, "windows")
        Check("opspages:media-choice", media AndAlso Not w.MediaOpensInFms)
        Dim copyRows = RowIds(context, "copy-move-delete")
        Check("opspages:copy-rows", copyRows.SequenceEqual({"recycle", "copy-way", "keep-folder-dates", "low-priority", "enter-does"}), String.Join(",", copyRows))
        Dim openRows = RowIds(context, "open-with")
        Check("opspages:open-with-rows",
              openRows.SequenceEqual({"open-media", "open-viewer", "open-editor",
                                      "openwith-pictures", "openwith-video", "openwith-audio",
                                      "openwith-documents", "openwith-archives",
                                      "open-viewer2", "open-editor2"}),
              String.Join(",", openRows))
    End Sub

    Private Sub Flush()
        Dispatcher.CurrentDispatcher.Invoke(Sub()
                                            End Sub, DispatcherPriority.ContextIdle)
    End Sub

End Module
