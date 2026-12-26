Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Controls.Primitives
Imports System.Windows.Input

' Editing the bars on screen (FILEDO-0431). A program, script, folder or FileDO command dropped onto a
' bar becomes a button at once; files dropped onto a button run it on them; the command list pins any
' action to a chosen bar; a button is moved by dragging it or by Ctrl+arrows, and removed by dragging it
' off the bars or by Delete; a right-click opens the button editor. A button with run mode Background or
' Queue hands the whole selection to the job host as one job.
Partial Public NotInheritable Class CommanderWindow

    Private Const BarItemFormat As String = "FileDO.Commander.BarItem"
    Private _barDragStart As Point?
    Private _barDragDropped As Boolean
    Private _barDragCancelled As Boolean

    ' Called from BuildBarRow: both bars take drops.
    Private Sub WireBarDrops()
        For Each panel As Panel In {DirectCast(TopBarItems, Panel), CenterBar}
            Dim p = panel
            p.AllowDrop = True
            ' An empty bar still has room to drop on.
            If p.Background Is Nothing Then p.Background = Brushes.Transparent
            AddHandler p.DragOver, Sub(s, e) BarDragOver(e)
            AddHandler p.Drop, Sub(s, e) BarDropped(p, e)
            AddHandler p.MouseRightButtonUp, Sub(s, e)
                                                 If e.Handled OrElse ButtonUnder(e.OriginalSource) IsNot Nothing Then Return
                                                 e.Handled = True
                                                 ShowBarEmptyMenu(p)
                                             End Sub
        Next
        TopBarItems.MinWidth = 24
        ' FILEDO-0944: the bar names moved to the menu, so an empty bar must hold its own height.
        TopBarItems.MinHeight = 30
    End Sub

    ' Right-click on the empty space of a bar: add an application/folder shortcut, edit buttons, or import from TC.
    Friend Function BuildBarEmptyMenu(bar As CommandBar) As ContextMenu
        Dim menu As New ContextMenu()
        Dim addApp As New MenuItem() With {.Header = CommanderText.T("bars.menu.addApp", LanguageCode).Replace("_", "__")}
        AddHandler addApp.Click, Sub() AddApplicationToBar(bar)
        menu.Items.Add(addApp)
        Dim addFolder As New MenuItem() With {.Header = CommanderText.T("bars.menu.addFolder", LanguageCode).Replace("_", "__")}
        AddHandler addFolder.Click, Sub() AddFolderToBar(bar)
        menu.Items.Add(addFolder)
        menu.Items.Add(New Separator())
        Dim editBar As New MenuItem() With {.Header = CommanderText.T("bars.menu.editBar", LanguageCode).Replace("_", "__")}
        AddHandler editBar.Click, Sub() OpenSettings("bars")
        menu.Items.Add(editBar)
        If SettingsPageAdvanced.TcMainFile(_store) IsNot Nothing Then
            Dim importTc As New MenuItem() With {.Header = CommanderText.T("bars.menu.importTc", LanguageCode).Replace("_", "__")}
            AddHandler importTc.Click, Sub() OpenSettings("total-commander")
            menu.Items.Add(importTc)
        End If
        Return menu
    End Function

    Private Sub ShowBarEmptyMenu(panel As Panel)
        Dim bar = BarOfPanel(panel)
        If bar Is Nothing Then Return
        Dim menu = BuildBarEmptyMenu(bar)
        menu.PlacementTarget = panel
        menu.Placement = PlacementMode.MousePoint
        menu.IsOpen = True
    End Sub

    Private Sub AddApplicationToBar(bar As CommandBar)
        If bar Is Nothing Then Return
        Dim dialog As New Microsoft.Win32.OpenFileDialog() With {
            .Filter = CommanderText.T("bars.browse.filter", LanguageCode),
            .CheckFileExists = True
        }
        If dialog.ShowDialog(Me) <> True Then Return
        Dim item = BarEdits.ButtonFromPath(dialog.FileName)
        If item IsNot Nothing Then AddNewBarItemWithEditor(bar, item)
    End Sub

    Private Sub AddFolderToBar(bar As CommandBar)
        If bar Is Nothing Then Return
        Dim dialog As New Microsoft.Win32.OpenFolderDialog()
        If dialog.ShowDialog(Me) <> True Then Return
        Dim item = BarEdits.ButtonFromPath(dialog.FolderName)
        If item IsNot Nothing Then AddNewBarItemWithEditor(bar, item)
    End Sub

    Friend Function AddNewBarItemWithEditor(bar As CommandBar, item As BarItem) As Boolean
        If bar Is Nothing OrElse item Is Nothing Then Return False
        Dim editor = MakeButtonEditor(item)
        editor.Owner = Me
        If editor.ShowDialog() <> True OrElse editor.RemoveChosen Then Return False
        editor.Apply()
        bar.Items.Add(item)
        SaveEditedBar(bar)
        If editor.EditStepsChosen Then EditChain(item)
        Return True
    End Function

    ' Called from MakeBarButton for every button: the right-click editor and dragging.
    Private Sub WireBarButton(b As Button, item As BarItem)
        b.AllowDrop = True
        AddHandler b.MouseRightButtonUp, Sub(s, e)
                                             e.Handled = True
                                             EditBarButton(item)
                                         End Sub
        AddHandler b.PreviewMouseLeftButtonDown, Sub(s, e) _barDragStart = e.GetPosition(Me)
        AddHandler b.PreviewMouseLeftButtonUp, Sub(s, e) _barDragStart = Nothing
        AddHandler b.PreviewMouseMove, Sub(s, e)
                                           If _barDragStart Is Nothing OrElse e.LeftButton <> MouseButtonState.Pressed Then Return
                                           Dim moved = e.GetPosition(Me) - _barDragStart.Value
                                           If Math.Abs(moved.X) < SystemParameters.MinimumHorizontalDragDistance AndAlso
                                              Math.Abs(moved.Y) < SystemParameters.MinimumVerticalDragDistance Then Return
                                           _barDragStart = Nothing
                                           DragBarButton(b, item)
                                       End Sub
        AddHandler b.QueryContinueDrag, Sub(s, e)
                                            If e.EscapePressed Then _barDragCancelled = True
                                        End Sub
    End Sub

    Private Sub DragBarButton(b As Button, item As BarItem)
        _barDragDropped = False
        _barDragCancelled = False
        Dim data As New DataObject(BarItemFormat, item)
        Dim result = DragDrop.DoDragDrop(b, data, DragDropEffects.Move)
        ' Dropped off the bars (not cancelled with Esc): the button goes.
        If result = DragDropEffects.None AndAlso Not _barDragDropped AndAlso Not _barDragCancelled Then RemoveBarItem(item)
    End Sub

    Private Shared Sub BarDragOver(e As DragEventArgs)
        If e.Data.GetDataPresent(BarItemFormat) Then
            e.Effects = DragDropEffects.Move
        ElseIf e.Data.GetDataPresent(DataFormats.FileDrop) OrElse e.Data.GetDataPresent(DataFormats.UnicodeText) Then
            e.Effects = DragDropEffects.Copy Or DragDropEffects.Link
        Else
            e.Effects = DragDropEffects.None
        End If
        e.Handled = True
    End Sub

    ' The bar a panel on screen shows.
    Friend Function BarOfPanel(panel As Panel) As CommandBar
        If BarSet Is Nothing Then Return Nothing
        Return If(panel Is CenterBar, BarSet.BarAt(BarPlace.Center), CurrentTopBar())
    End Function

    ' The button under a drop point, if any.
    Private Shared Function ButtonUnder(source As Object) As Button
        Dim e = TryCast(source, DependencyObject)
        While e IsNot Nothing
            Dim b = TryCast(e, Button)
            If b IsNot Nothing AndAlso TypeOf b.Tag Is BarItem Then Return b
            e = If(TypeOf e Is Visual, VisualTreeHelper.GetParent(e), LogicalTreeHelper.GetParent(e))
        End While
        Return Nothing
    End Function

    Private Sub BarDropped(panel As Panel, e As DragEventArgs)
        e.Handled = True
        Dim bar = BarOfPanel(panel)
        If bar Is Nothing Then Return
        Dim onButton = ButtonUnder(e.OriginalSource)
        Dim onItem = If(onButton Is Nothing, Nothing, DirectCast(onButton.Tag, BarItem))
        If e.Data.GetDataPresent(BarItemFormat) Then
            _barDragDropped = True
            MoveBarItemTo(TryCast(e.Data.GetData(BarItemFormat), BarItem), bar, onItem)
            Return
        End If
        Dim files = TryCast(e.Data.GetData(DataFormats.FileDrop), String())
        If onItem IsNot Nothing AndAlso onItem.Type = BarItemType.Button AndAlso files IsNot Nothing AndAlso files.Length > 0 AndAlso
           AcceptsFiles(onItem.Run) Then
            RunBarButtonOn(onItem, files)
            Return
        End If
        Dim text = If(files Is Nothing, TryCast(e.Data.GetData(DataFormats.UnicodeText), String), Nothing)
        AddDroppedToBar(bar, files, text, onItem)
    End Sub

    ' Whether files dropped onto a button run it on them.
    Friend Shared Function AcceptsFiles(run As ButtonRun) As Boolean
        Return run IsNot Nothing AndAlso (run.Kind = ButtonKind.Program OrElse run.Kind = ButtonKind.FileDo OrElse run.Kind = ButtonKind.Chain OrElse
                                          run.Kind = ButtonKind.Action OrElse run.Kind = ButtonKind.ProgramFunction)
    End Function

    ' Dropped paths or a FileDO command text become buttons before the item dropped on (else at the end).
    ' Returns the number added.
    Friend Function AddDroppedToBar(bar As CommandBar, files As IEnumerable(Of String), text As String,
                                    Optional before As BarItem = Nothing) As Integer
        Dim made As New List(Of BarItem)()
        If files IsNot Nothing Then
            made.AddRange(files.Select(Function(f) BarEdits.ButtonFromPath(f)).Where(Function(i) i IsNot Nothing))
        ElseIf text IsNot Nothing Then
            Dim one = BarEdits.ButtonFromText(text)
            If one IsNot Nothing Then made.Add(one)
        End If
        If made.Count = 0 Then Return 0
        Dim at = If(before Is Nothing, -1, bar.Items.IndexOf(before))
        If at < 0 Then bar.Items.AddRange(made) Else bar.Items.InsertRange(at, made)
        SaveEditedBar(bar)
        Return made.Count
    End Function

    Friend Sub SaveEditedBar(bar As CommandBar)
        Dim problem = BarSet.SaveBar(bar)
        If problem IsNot Nothing Then ShowNote(ActiveHost, problem.Message(LanguageCode))
        RefreshBars()
    End Sub

    ' The bar and the list that hold an item (a sub-bar's own list when it sits inside one).
    Friend Function BarHolding(item As BarItem, ByRef list As List(Of BarItem)) As CommandBar
        list = Nothing
        If BarSet Is Nothing OrElse item Is Nothing Then Return Nothing
        For Each bar In BarSet.Bars
            Dim found = FindList(bar.Items, item)
            If found IsNot Nothing Then
                list = found
                Return bar
            End If
        Next
        Return Nothing
    End Function

    Private Shared Function FindList(items As List(Of BarItem), item As BarItem) As List(Of BarItem)
        If items.Contains(item) Then Return items
        For Each i In items.Where(Function(x) x.Type = BarItemType.SubBar)
            Dim found = FindList(i.Items, item)
            If found IsNot Nothing Then Return found
        Next
        Return Nothing
    End Function

    Friend Function RemoveBarItem(item As BarItem) As Boolean
        Dim list As List(Of BarItem) = Nothing
        Dim bar = BarHolding(item, list)
        If bar Is Nothing Then Return False
        list.Remove(item)
        SaveEditedBar(bar)
        Return True
    End Function

    ' Ctrl+arrows on a focused button: one place along its bar; the focus stays on it.
    Friend Function MoveBarItem(item As BarItem, delta As Integer) As Boolean
        Dim list As List(Of BarItem) = Nothing
        Dim bar = BarHolding(item, list)
        If bar Is Nothing OrElse Not BarEdits.MoveItem(list, list.IndexOf(item), delta) Then Return False
        SaveEditedBar(bar)
        Dim again = FindButtons(TopBarRow).Concat(FindButtons(CenterBar)).FirstOrDefault(Function(b) b.Tag Is item)
        again?.Focus()
        Return True
    End Function

    ' A dragged button lands before the button it is dropped on, on that bar.
    Friend Sub MoveBarItemTo(item As BarItem, target As CommandBar, before As BarItem)
        If item Is Nothing OrElse item Is before Then Return
        Dim list As List(Of BarItem) = Nothing
        Dim source = BarHolding(item, list)
        If source Is Nothing Then Return
        list.Remove(item)
        Dim at = If(before Is Nothing, -1, target.Items.IndexOf(before))
        If at < 0 Then target.Items.Add(item) Else target.Items.Insert(at, item)
        If source IsNot target Then BarSet.SaveBar(source)
        SaveEditedBar(target)
    End Sub

    ' ---- the editor -------------------------------------------------------------------------------

    Friend Function RunModeOfferedFor(run As ButtonRun) As Boolean
        Return BarEdits.RunModeOffered(run, Function(id) Actions.Find(id))
    End Function

    Friend Function MakeButtonEditor(item As BarItem) As ButtonEditor
        Return New ButtonEditor(item, item.Type = BarItemType.Button AndAlso RunModeOfferedFor(item.Run),
                                JobPlanner.QueueNames(UsedQueues()), LanguageCode, AddressOf Role) With {.FontFamily = FontFamily}
    End Function

    Friend Sub EditBarButton(item As BarItem)
        Dim editor = MakeButtonEditor(item)
        editor.Owner = Me
        If editor.ShowDialog() <> True Then Return
        If editor.RemoveChosen Then
            RemoveBarItem(item)
            Return
        End If
        editor.Apply()
        Dim list As List(Of BarItem) = Nothing
        Dim bar = BarHolding(item, list)
        If bar IsNot Nothing Then SaveEditedBar(bar)
        If editor.EditStepsChosen Then EditChain(item)
    End Sub

    ' ---- pin from the command list ------------------------------------------------------------------

    ' Adds an action to a bar as a button; the note line says where it went.
    Friend Function PinAction(actionId As String, bar As CommandBar) As Boolean
        If bar Is Nothing OrElse Actions.Find(actionId) Is Nothing Then Return False
        Dim item = BarItem.Button(ButtonKind.Action, actionId)
        bar.Items.Add(item)
        SaveEditedBar(bar)
        ShowNote(ActiveHost, String.Format(CommanderText.T("bars.pinned", LanguageCode), item.DisplayName(LanguageCode), bar.DisplayName(LanguageCode)))
        Return True
    End Function

    Friend Function BuildPinTargetMenu(action As CommanderAction) As ContextMenu
        Dim menu As New ContextMenu()
        menu.Items.Add(New MenuItem() With {.Header = CommanderText.T("bars.pin", LanguageCode), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
        If BarSet IsNot Nothing AndAlso action IsNot Nothing Then
            Dim barItems As New List(Of MenuItem)()
            For Each bar In BarSet.Bars.OrderBy(Function(b) b.Place).ThenBy(Function(b) b.Slot)
                Dim target = bar
                Dim mi As New MenuItem() With {.Header = target.DisplayName(LanguageCode).Replace("_", "__"), .Tag = target}
                AddHandler mi.Click, Sub() PinAction(action.Id, target)
                barItems.Add(mi)
            Next
            MenuGrouping.AddPartitioned(menu.Items, barItems, LanguageCode, CommanderText.T("menu.group.bars", LanguageCode))
        End If
        Return menu
    End Function

    ' The bars an action can be pinned to, as a small menu at the active panel.
    Private Sub AskPinTarget(action As CommanderAction)
        If BarSet Is Nothing OrElse action Is Nothing Then Return
        Dim menu = BuildPinTargetMenu(action)
        menu.PlacementTarget = ActiveHost.View.List
        menu.Placement = PlacementMode.Center
        menu.IsOpen = True
        If menu.Items.Count > 1 Then Dispatcher.BeginInvoke(Sub() TryCast(menu.Items(1), MenuItem)?.Focus(), Threading.DispatcherPriority.Input)
    End Sub

    ' ---- running ------------------------------------------------------------------------------------

    ' A program dropped onto takes the files after its parameters; a FileDO button gets them as its list.
    Friend Sub RunBarButtonOn(item As BarItem, files As IList(Of String))
        Dim run = item.Run
        Dim name = item.DisplayName(LanguageCode)
        Dim missing = MissingPart(run)
        If missing IsNot Nothing Then
            ShowNote(ActiveHost, String.Format(CommanderText.T("bars.missing", LanguageCode), name, missing))
            Return
        End If
        If run.Kind = ButtonKind.Program Then
            StartProgram(run, name, BarEdits.WithFiles(run.Parameters, files))
        ElseIf run.Kind = ButtonKind.Chain Then
            RunChain(run, name, files)
        ElseIf run.Kind = ButtonKind.Action OrElse run.Kind = ButtonKind.ProgramFunction Then
            Dim action = BarResolvedAction(run)
            If action IsNot Nothing AndAlso action.Runs = ActionRuns.OwnerProgram Then
                RunProgramBarButton(action, run, ContextFromPaths(files))
            ElseIf action IsNot Nothing AndAlso RunModeOfferedFor(run) Then
                SubmitBarJob(run, files, If(run.RunMode = ButtonRunMode.Start, CType(JobPlace.Start, JobPlace?), Nothing))
            ElseIf action IsNot Nothing Then
                RunAction(action, ContextFromPaths(files))
            End If
        Else
            SubmitBarJob(run, files, If(run.RunMode = ButtonRunMode.Start, CType(JobPlace.Start, JobPlace?), Nothing))
        End If
    End Sub

    Private Function BarResolvedAction(run As ButtonRun) As CommanderAction
        If run Is Nothing Then Return Nothing
        If run.Kind = ButtonKind.Action Then Return Actions.Find(run.Target)
        If run.Kind = ButtonKind.ProgramFunction Then Return Actions.Find(ProgramFunctionAction(run.Target))
        Return Nothing
    End Function

    Private Function ContextFromPaths(files As IList(Of String)) As ActionContext
        If files Is Nothing OrElse files.Count = 0 Then Return CurrentContext()
        Dim folder = If(Path.GetDirectoryName(files(0)), ActiveHost.View.Folder)
        Dim items As New List(Of PanelItem)()
        For Each f In files
            Dim isDir = Directory.Exists(f)
            items.Add(New PanelItem(Path.GetFileName(f.TrimEnd("\"c)), 0, DateTime.Now, isDir) With {.Marked = True})
        Next
        Return New ActionContext With {.Folder = folder, .Items = items, .CursorItem = items.FirstOrDefault(),
                                       .Host = ActiveHost, .OtherHost = OtherHost}
    End Function

    Private Sub RunProgramBarButton(action As CommanderAction, run As ButtonRun, c As ActionContext)
        If action Is Nothing OrElse c Is Nothing Then Return
        If Not c.Fits(action) Then Return
        If Not action.CanRun Then
            Dim oldOwner = ProgramInstalledForAction(action)
            If oldOwner IsNot Nothing AndAlso Not oldOwner.Offers(action.Id) Then
                ShowNote(If(c.Host, ActiveHost), ProgramFunctions.UpdateNeededLine(oldOwner.Program.Name, LanguageCode))
            End If
            Return
        End If
        Dim owner = ProgramInstalledForAction(action)
        If owner Is Nothing OrElse Not owner.Offers(action.Id) Then Return
        Dim place = If(run.RunMode = ButtonRunMode.Queue, JobPlace.Queue,
                       If(run.RunMode = ButtonRunMode.Background, JobPlace.Background, JobPlace.Start))
        Dim choice As New JobChoice With {.Place = place, .QueueName = If(place = JobPlace.Queue, run.Queue, "")}
        InvokeProgramAction(action.Id, owner, c, If(action.CanRunAsJob, choice, Nothing))
    End Sub

    Friend Sub StartProgram(run As ButtonRun, name As String, arguments As String)
        Dim host = ActiveHost
        Try
            Dim target = Environment.ExpandEnvironmentVariables(If(run.Target, "").Trim().Trim(""""c))
            Dim info As New ProcessStartInfo(ProgramPath(target)) With {
                .UseShellExecute = True, .Arguments = If(arguments, ""),
                .WorkingDirectory = If(run.WorkingFolder.Length > 0, Environment.ExpandEnvironmentVariables(run.WorkingFolder),
                                       If(host.View.Folder, ""))}
            ' The Windows prompt only when clicked: the verb asks at this start, never before.
            If run.RunAsAdmin Then info.Verb = "runas"
            Process.Start(info)?.Dispose()
            RecordProgram(info.FileName, info.Arguments, info.WorkingDirectory, run.RunAsAdmin, name)
        Catch
            ShowNote(host, String.Format(CommanderText.T("bars.failed", LanguageCode), name))
        End Try
    End Sub

    ' The FileDO command a button runs: its own target, or the command of the action it names.
    Private Function BarCommand(run As ButtonRun) As String
        If run.Kind = ButtonKind.Action Then Return If(Actions.Find(run.Target)?.Command, "")
        Return run.Target
    End Function

    ' The pieces of one bar job: the plan the record keeps, the place and queue, the command handed.
    Friend Function BarJob(run As ButtonRun, paths As IList(Of String), Optional place As JobPlace? = Nothing) As Tuple(Of RunPlan, JobChoice, List(Of String))
        Dim command = BarCommand(run)
        Dim listFile = _runStore.PathOf(_runStore.NewId(), ".bar-items.txt")
        Dim handed = BarEdits.QueueCommand(run, command, paths, listFile)
        Dim plan = TypedPlan(String.Join(" ", handed.Select(Function(a) ArgQuoting.EscapeArg(a))))
        If paths IsNot Nothing Then plan.Sources.AddRange(paths)
        Dim mode = If(place, If(run.RunMode = ButtonRunMode.Queue, JobPlace.Queue, If(run.RunMode = ButtonRunMode.Background, JobPlace.Background, JobPlace.Start)))
        Dim choice As New JobChoice() With {.Place = mode, .QueueName = If(mode = JobPlace.Queue, run.Queue, ""), .Way = SavedWay()}
        Return Tuple.Create(plan, choice, handed)
    End Function

    Private Sub SubmitBarJob(run As ButtonRun, paths As IList(Of String), Optional place As JobPlace? = Nothing)
        Dim job = BarJob(run, paths, place)
        Dim folder = ActiveHost.View.Folder
        If job.Item2.Place = JobPlace.Queue Then RememberChoice(job.Item2, False)
        StartJob(Function() job.Item1, job.Item2, handed:=job.Item3, workingDir:=If(run.WorkingFolder.Length > 0, run.WorkingFolder, If(folder, "")))
    End Sub

    ' Background and Queue buttons go to the job host with the selection; True when this took the run.
    Private Function RunAsBarJob(run As ButtonRun) As Boolean
        If run.RunMode = ButtonRunMode.Start OrElse Not RunModeOfferedFor(run) Then Return False
        Dim action = BarResolvedAction(run)
        If action IsNot Nothing AndAlso action.Runs = ActionRuns.OwnerProgram Then
            RunProgramBarButton(action, run, CurrentContext())
            Return True
        End If
        SubmitBarJob(run, CurrentContext().Paths)
        Return True
    End Function
End Class
