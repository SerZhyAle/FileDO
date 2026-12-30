Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation

' Zip archives in the panels and the archive keys (FILEDO-0444): Enter and Ctrl+PgDn open a zip in the
' panel, F3 and Enter on a file inside it show a temporary copy, F5 copies out of it and into it as FileDO
' jobs, F6 and F8 inside it say plainly that a zip is only added to; Alt+F5 / Alt+P pack, Alt+Shift+F5
' packs and moves, Alt+U unpacks at once, Alt+F9 (Alt+F6 in Total Commander's scheme) asks first, and
' Alt+Shift+F9 tests. Pack and unpack go to the background by default (FILEDO-0417's routes).
Partial Public NotInheritable Class CommanderWindow

    Friend ReadOnly Property ArchiveViews As New ArchiveViews()

    ' What changes items where they are: refused inside an archive.
    Friend Shared ReadOnly ChangesInPlace As String() = {
        "files.move", "files.moveBackground", "files.moveQueue", "files.delete", "files.deleteNow", "files.deleteCursor",
        "file.rename", "files.copyHere", "folder.new", "files.attributes", "files.dates", "file.edit", "clip.cut",
        "clip.paste", "arc.pack", "arc.packMove", "arc.unpackHere", "arc.unpack", "arc.test", "tool.hash", "tool.hashCreate", "tool.hashVerify", "tool.hashCompare", "tool.split", "tool.combine", "tool.duplicates",
        "tool.secure", "tool.unsecure", "tool.reveal", "tool.wipe", "tool.holders", "tool.unblock", "tool.backup", "files.offload", "files.bak", "files.hiddenToggle"}

    Private Sub AttachArchiveActions()
        Attach("arc.pack", Sub(c) PackItems(c, False))
        Attach("arc.packMove", Sub(c) PackItems(c, True))
        Attach("arc.unpackHere", Sub(c) UnpackHere(c))
        Attach("arc.unpack", Sub(c) UnpackAsk(c))
        Attach("arc.test", Sub(c) TestArchives(c))
        For Each id In {"arc.unpackHere", "arc.unpack", "arc.test"}
            Actions.Find(id).FileKinds = {"zip"}
        Next
        AttachSevenZip()
        AttachSecretContainers()
        SyncLock VirtualItems.Sources
            If Not VirtualItems.Sources.Contains(ArchivePlace.Current) Then VirtualItems.Sources.Add(ArchivePlace.Current)
        End SyncLock
        ArchiveViews.KeepUntilExit = Not ArchivesDeleteCopies
        AddHandler Closed, Sub() ArchiveViews.RemoveAll()
    End Sub

    ' Inside an archive an action that changes items in place answers with one plain line.
    Friend Function RefusedInArchive(action As CommanderAction, c As ActionContext) As Boolean
        If action Is Nothing OrElse Not ChangesInPlace.Contains(action.Id) Then Return False
        Dim archive = Places.ArchiveOf(c.Folder)
        If archive Is Nothing Then Return False
        ShowNote(If(c.Host, ActiveHost), TT(NoChangeKey(archive)))
        Return True
    End Function

    Private Shared Function NoChangeKey(archive As String) As String
        Return If(Places.CanAddTo(archive), "arc.onlyAdded", "arc.readOnly")
    End Function

    ' Enter or Ctrl+PgDn on a zip outside an archive opens it in the panel; False for anything else.
    Friend Function OpenArchive(host As PanelHost, item As PanelItem) As Boolean
        If host Is Nothing OrElse item Is Nothing OrElse item.IsFolder Then Return False
        If SecretPlace.IsContainerName(item.Name) Then Return OpenSecretContainer(host, item)
        If Not Places.IsArchiveName(item.Name) Then Return False
        Dim folder = host.View.Folder
        If String.IsNullOrEmpty(folder) OrElse Places.IsInsideArchive(folder) Then Return False
        host.NavigateTo(Path.Combine(folder, item.Name))
        Return True
    End Function

    ' Picks entry names to extract from a virtual folder (archive, container or device).
    ' Shift+F3 in Total Commander scheme extracts only the cursor file.
    Private Function TempCopyNames(c As ActionContext, mode As CopyOpenMode) As List(Of String)
        If mode = CopyOpenMode.ViewByName AndAlso Bindings.Scheme = KeyScheme.TotalCommander Then
            If c.CursorItem IsNot Nothing AndAlso Not c.CursorItem.IsParent AndAlso Not c.CursorItem.IsFolder Then
                Return New List(Of String) From {c.CursorItem.Name}
            End If
            Dim first = c.Items.FirstOrDefault(Function(i) Not i.IsFolder)
            Return If(first Is Nothing, New List(Of String)(), New List(Of String) From {first.Name})
        End If
        Return c.Items.Where(Function(i) Not i.IsFolder).Select(Function(i) i.Name).ToList()
    End Function

    ' F3 / Enter / Shift+F3 / Alt+F3 / Alt+Shift+F4 on files inside an archive: a temporary copy each,
    ' opened via the routed viewer/editor (or the program Windows opens the kind with). False when not in an archive.
    Friend Function OpenInArchive(c As ActionContext, viewer As String, Optional mode As CopyOpenMode = CopyOpenMode.DefaultEnter) As Boolean
        If OpenOnDevice(c, viewer, mode) Then Return True
        If OpenInContainer(c, viewer, mode) Then Return True
        If c Is Nothing OrElse Not Places.IsInsideArchive(c.Folder) Then Return False
        If mode = CopyOpenMode.ViewAlt AndAlso String.IsNullOrWhiteSpace(_panelOptions.SecondViewerPath) Then
            ShowNote(If(c.Host, ActiveHost), TT("vroute.altViewerUnset"))
            Return True
        End If
        If mode = CopyOpenMode.EditAlt AndAlso String.IsNullOrWhiteSpace(_panelOptions.SecondEditorPath) Then
            ShowNote(If(c.Host, ActiveHost), TT("vroute.altEditorUnset"))
            Return True
        End If
        Dim names = TempCopyNames(c, mode)
        If names.Count = 0 Then Return True
        Dim folder = c.Folder
        Dim views = ArchiveViews
        Task.Run(Function()
                     Dim session As String = Nothing
                     Dim problem As String = Nothing
                     Dim copies = views.CopyOut(folder, names, session, problem)
                     Return Tuple.Create(copies, session, problem)
                 End Function).ContinueWith(
            Sub(t)
                Dispatcher.BeginInvoke(Sub()
                                           If t.IsFaulted OrElse t.Result.Item1 Is Nothing Then
                                               ShowNote(ActiveHost, TF("arc.copyFailed", If(t.IsFaulted, t.Exception.GetBaseException().Message, t.Result.Item3)))
                                               Return
                                           End If
                                           ShowViewCopies(views, t.Result.Item1, t.Result.Item2, viewer, mode)
                                       End Sub)
            End Sub)
        Return True
    End Function

    ' Shows temporary copies with the viewer/editor (or Windows default); closing the last viewer removes them.
    Friend Sub ShowViewCopies(views As ArchiveViews, copies As List(Of String), session As String, viewer As String,
                              Optional mode As CopyOpenMode = CopyOpenMode.DefaultEnter)
        If copies Is Nothing OrElse copies.Count = 0 Then
            If Not String.IsNullOrEmpty(session) Then views.Remove(session)
            Return
        End If
        Dim remaining = copies.Count
        Dim releaseOne As Action = Sub()
                                       If System.Threading.Interlocked.Decrement(remaining) <= 0 AndAlso Not String.IsNullOrEmpty(session) Then
                                           views.Release(session)
                                       End If
                                   End Sub
        For Each copyPath In copies
            Dim plan = PlanTempCopy(copyPath, viewer, mode)
            If mode = CopyOpenMode.DefaultEnter Then
                Dim info = ViewerRouter.BuildProcessStartInfo(plan)
                If info Is Nothing Then
                    releaseOne()
                    Continue For
                End If
                Try
                    views.Follow(session, Process.Start(info))
                Catch
                    ShowNote(ActiveHost, String.Format(CommanderText.T("cmdline.failed", LanguageCode), Path.GetFileName(info.FileName)))
                    releaseOne()
                End Try
            Else
                LaunchViewerPlan(plan, Sub(proc) views.Follow(session, proc), releaseOne)
                If plan.Kind = ViewerRouteKind.Unset Then Return
            End If
        Next
    End Sub

    ' F5 (and its Background and Queue keys) when an archive is on either side: out of a zip is one extract
    ' job, into an open zip one add job; F6 says a zip is only added to. False when no archive is involved.
    Friend Function CopyWithArchive(c As ActionContext, move As Boolean, place As JobPlace?) As Boolean
        If CopyWithDevice(c, move, place) Then Return True
        If CopyWithAddon(c, move, place) Then Return True
        If CopyWithContainer(c, move, place) Then Return True
        Dim fromArchive = Places.ArchiveOf(c.Folder)
        Dim other = If(OtherHost.View.Folder, "")
        If fromArchive Is Nothing AndAlso Not Places.IsInsideArchive(other) Then Return False
        Dim host = If(c.Host, ActiveHost)
        If move Then
            ShowNote(host, TT(NoChangeKey(If(fromArchive, Places.ArchiveOf(other)))))
            Return True
        End If
        Dim choice As JobChoice = Nothing
        Dim destination As String
        If place.HasValue Then
            destination = other
            choice = If(place.Value = JobPlace.Queue, AskQueue(), New JobChoice() With {.Place = place.Value})
        Else
            Dim answer = CopyMovePrompt.Ask(Me, TT("fkey.f5"), TF("dlg.copyTo", ItemsText(c.Paths)), other, False, SavedWay(),
                                            JobPlanner.QueueNames(UsedQueues()), LanguageCode, AddressOf Role, choice, SavedEnter())
            destination = DevicePlace.ResolveDestination(c.Folder, answer, other, LanguageCode)
        End If
        If destination Is Nothing OrElse choice Is Nothing Then Return True
        Dim toArchive = Places.ArchiveOf(destination)
        If fromArchive IsNot Nothing AndAlso toArchive IsNot Nothing Then
            ShowNote(host, TT("arc.betweenArchives"))
            Return True
        End If
        If fromArchive IsNot Nothing Then
            Dim inner = Places.InnerOf(c.Folder, fromArchive)
            Dim names = c.Items.Select(Function(i) i.Name).ToList()
            If Not Places.IsZipName(fromArchive) Then
                If choice.Place = JobPlace.Queue Then ShowNote(host, TT("arc.7z.noQueue"))
                ExtractSevenZip(fromArchive, inner, names, destination)
                Return True
            End If
            StartJob(Function() ArchivePlans.Extract(fromArchive, inner, names, destination), choice)
            Return True
        End If
        If Not Places.CanAddTo(toArchive) Then
            ShowNote(host, TT("arc.readOnly"))
            Return True
        End If
        Dim innerTo = Places.InnerOf(destination, toArchive)
        If Not Places.IsZipName(toArchive) Then
            Dim files = c.Items.Where(Function(i) Not i.IsFolder).Select(Function(i) Path.Combine(c.Folder, i.Name)).ToList()
            If files.Count < c.Items.Count Then ShowNote(host, TT("arc.filesOnly"))
            If files.Count = 0 Then Return True
            If choice.Place = JobPlace.Queue Then ShowNote(host, TT("arc.7z.noQueue"))
            AddSevenZip(toArchive, innerTo, files)
            Return True
        End If
        Dim items = c.Items.Select(Function(i) Path.Combine(c.Folder, i.Name)).ToList()
        StartJob(Function() ArchivePlans.Add(toArchive, innerTo, items), choice)
        Return True
    End Function

    ' Alt+F5, Ctrl+Alt+F5, Alt+P (Shift+F1 in Norton's scheme): the selection into a verified zip in the other
    ' panel's folder. "Delete the originals" (ticked from the start with move) sends them to the Recycle Bin after the
    ' verified pack.
    Private Sub PackItems(c As ActionContext, move As Boolean)
        Dim sources = c.Paths
        If sources.Count = 0 OrElse String.IsNullOrEmpty(c.Folder) Then Return
        Dim targetFolder = If(OtherHost.View.Folder, "")
        If targetFolder.Length = 0 OrElse Places.IsInsideArchive(targetFolder) OrElse DevicePlace.IsPlacePath(targetFolder) Then targetFolder = c.Folder
        ' FILEDO-0686: the pack dialog consumes the shared route matrix before a job can start.
        Dim sevenZip0 = SevenZip.Found IsNot Nothing
        ' FILEDO-0457: the format the window starts with and its default button are the owner's.
        Dim startSeven = sevenZip0 AndAlso ArchivePackFormat = ArchiveOptions.PackAuto
        Dim initial = ArchivePlans.FreeName(targetFolder, Path.GetFileNameWithoutExtension(ArchivePlans.PackName(sources, c.Folder)),
                                            If(startSeven, ".7z", ".zip"))
        Dim selected = ArchivePackDialog.Ask(Me, ItemsText(sources), initial, move,
                                             JobPlanner.QueueNames(UsedQueues()), LanguageCode, AddressOf Role, sevenZip0,
                                             startSeven, ArchivesInBackground)
        If selected Is Nothing Then Return
        Dim zipPath = ResolveFolder(c.Folder, selected.Destination)
        If zipPath Is Nothing Then Return
        If selected.Options.Format = "7z" Then
            If selected.Choice.Place = JobPlace.Queue Then
                ShowNote(If(c.Host, ActiveHost), TT("arc.pack.noQueue"))
                Return
            End If
            If Not zipPath.EndsWith(".7z", StringComparison.OrdinalIgnoreCase) Then zipPath &= ".7z"
            PackSevenZip(sources, zipPath, selected.DeleteSources, selected.Options)
            Return
        End If
        If Not zipPath.EndsWith(".zip", StringComparison.OrdinalIgnoreCase) Then zipPath &= ".zip"
        StartJob(Function() ArchivePlans.Pack(sources, zipPath, selected.DeleteSources), selected.Choice)
    End Sub

    ' Alt+U: each selected archive at once, beside it - into a folder named after it and in the background,
    ' unless the owner chose otherwise (FILEDO-0457). Files already there are kept.
    Private Sub UnpackHere(c As ActionContext)
        Dim archives = c.Paths
        If archives.Count = 0 OrElse String.IsNullOrEmpty(c.Folder) Then Return
        Dim folder = c.Folder
        Dim ownFolder = ArchivesUnpackFolder
        Dim others = archives.Where(Function(a) Not Places.IsZipName(a)).ToList()
        If others.Count > 0 Then UnpackSevenZip(others, folder, ownFolder, False)
        Dim zips = archives.Except(others).ToList()
        Dim place = If(ArchivesInBackground, JobPlace.Background, JobPlace.Start)
        If zips.Count > 0 Then StartJob(Function() ArchivePlans.Unpack(zips, folder, ownFolder, False), New JobChoice() With {.Place = place})
    End Sub

    ' Alt+F9 (Alt+F6 in Total Commander's scheme, Shift+F2 in Norton's): the target, a folder per archive or
    ' not, and what happens to a file already there.
    Private Sub UnpackAsk(c As ActionContext)
        Dim archives = c.Paths
        If archives.Count = 0 OrElse String.IsNullOrEmpty(c.Folder) Then Return
        Dim other = If(OtherHost.View.Folder, "")
        If other.Length = 0 OrElse Places.IsInsideArchive(other) OrElse DevicePlace.IsPlacePath(other) Then other = c.Folder
        Dim choice As JobChoice = Nothing
        Dim ownFolder = True
        Dim replace = False
        Dim typed = ArchivePrompt.Ask(Me, TT("act.arc.unpack"), TF("arc.dlg.unpack", ItemsText(archives)), other, True,
                                      JobPlanner.QueueNames(UsedQueues()), LanguageCode, AddressOf Role, choice, ownFolder, replace,
                                      ArchivesInBackground)
        Dim target = ResolveFolder(c.Folder, typed)
        If target Is Nothing OrElse choice Is Nothing Then Return
        If Places.IsInsideArchive(target) Then
            ShowNote(If(c.Host, ActiveHost), TT("arc.betweenArchives"))
            Return
        End If
        Dim others = archives.Where(Function(a) Not Places.IsZipName(a)).ToList()
        If others.Count > 0 Then
            If choice.Place = JobPlace.Queue Then ShowNote(If(c.Host, ActiveHost), TT("arc.7z.noQueue"))
            UnpackSevenZip(others, target, ownFolder, replace)
        End If
        Dim zips = archives.Except(others).ToList()
        If zips.Count > 0 Then StartJob(Function() ArchivePlans.Unpack(zips, target, ownFolder, replace), choice)
    End Sub

    ' Alt+Shift+F9: the selected archives are read back in full, in the background.
    Private Sub TestArchives(c As ActionContext)
        Dim archives = c.Paths
        If archives.Count = 0 Then Return
        Dim others = archives.Where(Function(a) Not Places.IsZipName(a)).ToList()
        If others.Count > 0 Then TestSevenZip(others)
        Dim zips = archives.Except(others).ToList()
        If zips.Count > 0 Then StartJob(Function() ArchivePlans.Test(zips), New JobChoice() With {.Place = JobPlace.Background})
    End Sub
End Class

' The pack and unpack question: where to, and for unpacking a folder per archive and the clash rule.
' Background is the default button (pack and unpack go to the background by default), or Start when the
' owner turned that off; Queue is beside them, F2 picks the queue.
Public NotInheritable Class ArchivePrompt
    Public Shared Function Ask(owner As Window, title As String, label As String, initial As String, unpack As Boolean,
                               queues As IList(Of String), lang As String, role As Func(Of String, Brush), ByRef choice As JobChoice,
                               ByRef ownFolder As Boolean, ByRef replace As Boolean, Optional inBackground As Boolean = True) As String
        choice = Nothing
        Dim readResult As Func(Of String) = Nothing
        Dim chosen As JobChoice = Nothing
        Dim ownOut = ownFolder
        Dim replaceOut = replace
        Dim w = Build(owner, title, label, initial, unpack, queues, lang, role, ownFolder, replace,
                      Sub(c, o, r, txt)
                          chosen = c
                          ownOut = o
                          replaceOut = r
                          readResult = Function() txt
                      End Sub, inBackground)
        If w.ShowDialog() <> True OrElse chosen Is Nothing OrElse readResult Is Nothing Then Return Nothing
        choice = chosen
        If unpack Then
            ownFolder = ownOut
            replace = replaceOut
        End If
        Return readResult()
    End Function

    Friend Shared Function Build(owner As Window, title As String, label As String, initial As String, unpack As Boolean,
                                 queues As IList(Of String), lang As String, role As Func(Of String, Brush),
                                 ownFolder As Boolean, replace As Boolean,
                                 onAccept As Action(Of JobChoice, Boolean, Boolean, String),
                                 Optional inBackground As Boolean = True) As Window
        title = DevicePlace.SanitizeText(title, lang)
        label = DevicePlace.SanitizeText(label, lang)
        Dim w = MakeWindow(title, role)
        w.Owner = owner
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(New TextBlock() With {.Text = label, .Margin = New Thickness(0, 0, 0, 6), .MaxWidth = 640, .TextWrapping = TextWrapping.Wrap})
        Dim input As New TextBox() With {.Text = DevicePlace.DisplayPath(If(initial, ""), lang), .MinWidth = 480, .Background = role("SurfaceSunken"),
                                         .Foreground = role("TextPrimary"), .BorderBrush = role("Accent")}
        AutomationProperties.SetName(input, label)
        stack.Children.Add(input)
        Dim own As CheckBox = Nothing
        Dim keep As RadioButton = Nothing
        Dim over As RadioButton = Nothing
        If unpack Then
            own = New CheckBox() With {.Content = CommanderText.T("arc.dlg.ownFolder", lang), .IsChecked = ownFolder,
                                       .Foreground = role("TextPrimary"), .Margin = New Thickness(0, 10, 0, 4)}
            stack.Children.Add(own)
            keep = New RadioButton() With {.Content = CommanderText.T("arc.dlg.keep", lang), .GroupName = "clash", .IsChecked = Not replace,
                                           .Foreground = role("TextPrimary"), .Margin = New Thickness(0, 4, 0, 2)}
            over = New RadioButton() With {.Content = CommanderText.T("arc.dlg.replace", lang), .GroupName = "clash", .IsChecked = replace,
                                           .Foreground = role("TextPrimary"), .Margin = New Thickness(0, 2, 0, 2)}
            stack.Children.Add(keep)
            stack.Children.Add(over)
        End If
        Dim background = MakeButton(CommanderText.T("job.background", lang), role)
        background.IsDefault = inBackground
        Dim start = MakeButton(CommanderText.T("dlg.start", lang), role)
        start.IsDefault = Not inBackground
        Dim queue = MakeButton(CommanderText.T("job.queue", lang), role)
        queue.ToolTip = CommanderText.T("job.queueKey", lang)
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True
        Dim accept As Action(Of JobChoice) = Sub(c)
                                                 onAccept?.Invoke(c, If(own IsNot Nothing, own.IsChecked.GetValueOrDefault(), ownFolder),
                                                                  If(over IsNot Nothing, over.IsChecked.GetValueOrDefault(), replace), input.Text)
                                                 w.DialogResult = True
                                             End Sub
        AddHandler background.Click, Sub() accept(New JobChoice() With {.Place = JobPlace.Background})
        AddHandler start.Click, Sub() accept(New JobChoice() With {.Place = JobPlace.Start})
        Dim toQueue = Sub()
                          Dim name = QueuePrompt.Ask(w, queues, lang, role)
                          If name Is Nothing Then Return
                          accept(New JobChoice() With {.Place = JobPlace.Queue, .QueueName = name})
                      End Sub
        AddHandler queue.Click, Sub() toQueue()
        AddHandler w.PreviewKeyDown, Sub(s, e)
                                         If e.Key = Key.F2 AndAlso Keyboard.Modifiers = ModifierKeys.None Then
                                             e.Handled = True
                                             toQueue()
                                         End If
                                     End Sub
        stack.Children.Add(ButtonRow(CommanderHelp.DialogHelp(w, CommanderHelpContent.UnpackDialog, lang, role), background, start, queue, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub()
                                 input.Focus()
                                 input.SelectAll()
                             End Sub
        Return w
    End Function
End Class
