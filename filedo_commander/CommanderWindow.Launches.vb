Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives

' FILEDO-0979: the history of started programs - what is written into it, its menu and its starts.
Partial Public NotInheritable Class CommanderWindow

    Private _launches As LaunchHistory

    Friend ReadOnly Property Launches As LaunchHistory
        Get
            If _launches Is Nothing Then _launches = New LaunchHistory(LaunchHistory.FileFor(_store.Folder))
            Return _launches
        End Get
    End Property

    Private Sub AttachLaunchActions()
        Attach("cmdline.launches", Sub(c) ShowLaunchMenu())
    End Sub

    ' ---- writing ------------------------------------------------------------------------------------

    Private Sub RecordLaunch(entry As LaunchEntry)
        CountLaunch(entry.Kind)
        LogLaunch(entry.Kind, entry.Arguments, entry.Target, entry.Folder, If(entry.Paths IsNot Nothing AndAlso entry.Paths.Count > 0, DirectCast(entry.Paths, IEnumerable(Of String)), New String() {entry.Target}))
        If _store.SharedPart.GetFlag(LaunchHistory.OffSetting, False) Then Return
        Dim kept = CInt(Math.Max(1, Math.Min(2000, _store.SharedPart.GetNumber(LaunchHistory.KeptSetting, LaunchHistory.DefaultKept))))
        Launches.Add(entry, kept)
    End Sub

    ' The statistics count a start also when the list keeps none of it.
    Private Sub CountLaunch(kind As LaunchKind)
        Statistics.Add(UsageStatistics.Launch(kind.ToString()))
    End Sub

    Friend Sub RecordOpened(file As String, workingFolder As String)
        If Not IO.File.Exists(file) Then Return
        RecordLaunch(New LaunchEntry() With {.Kind = LaunchKind.Opened, .Name = Path.GetFileName(file), .Target = file,
                                             .Folder = If(workingFolder, "")})
    End Sub

    ' FileDO's own commands have their history in FileDO; a folder change starts nothing.
    Friend Sub RecordCommandLine(plan As LinePlan, line As String, folder As String, keepConsole As Boolean)
        If plan.Kind <> LineKind.Program AndAlso plan.Kind <> LineKind.OpenFile AndAlso
           plan.Kind <> LineKind.Console AndAlso plan.Kind <> LineKind.Url Then Return
        Dim typed = line.Trim()
        RecordLaunch(New LaunchEntry() With {.Kind = LaunchKind.CommandLine, .Name = typed, .Arguments = typed,
                                             .Target = If(plan.Target, ""), .Folder = If(folder, ""), .KeepConsole = keepConsole})
    End Sub

    Friend Sub RecordProgram(target As String, arguments As String, folder As String, admin As Boolean, name As String)
        RecordLaunch(New LaunchEntry() With {.Kind = LaunchKind.Program, .Name = name, .Target = target,
                                             .Arguments = If(arguments, ""), .Folder = If(folder, ""), .Admin = admin})
    End Sub

    Friend Sub RecordUserCommand(command As UserCommand, c As ActionContext)
        If BarSecrets.HasPassword(command.Parameters, command.Program) OrElse Not AllOnDisk(c) Then
            CountLaunch(LaunchKind.UserCommand)
            LogLaunch(LaunchKind.UserCommand, command.Parameters, command.Program, c.Folder, c.Paths)
            Return
        End If
        RecordLaunch(New LaunchEntry() With {.Kind = LaunchKind.UserCommand, .Name = command.DisplayName(LanguageCode),
                                             .Target = command.Id, .Folder = If(c.Folder, ""), .Paths = c.Paths.ToList()})
    End Sub

    Friend Sub RecordProgramFunction(actionId As String, c As ActionContext)
        Dim action = Actions.Find(actionId)
        If action Is Nothing OrElse c Is Nothing Then Return
        If Not AllOnDisk(c) Then
            CountLaunch(LaunchKind.ProgramFunction)
            LogLaunch(LaunchKind.ProgramFunction, "", "", c.Folder, c.Paths)
            Return
        End If
        RecordLaunch(New LaunchEntry() With {.Kind = LaunchKind.ProgramFunction, .Name = action.Name(LanguageCode),
                                             .Target = actionId, .Folder = If(c.Folder, ""), .Paths = c.Paths.ToList()})
    End Sub

    ' A selection inside an archive, a device or a secret container cannot be started again.
    Private Shared Function AllOnDisk(c As ActionContext) As Boolean
        Return c.Paths.All(Function(p) IO.File.Exists(p) OrElse Directory.Exists(p))
    End Function

    ' ---- reading ------------------------------------------------------------------------------------

    ' A network path is not asked: a server that does not answer would hold the menu.
    Private Shared Function Gone(file As String) As Boolean
        If String.IsNullOrEmpty(file) OrElse file.StartsWith("\\", StringComparison.Ordinal) OrElse file.Contains("://") Then Return False
        If Not Path.IsPathRooted(file) Then Return False
        Return Not IO.File.Exists(file) AndAlso Not Directory.Exists(file)
    End Function

    Friend Function LaunchMissing(entry As LaunchEntry) As Boolean
        Select Case entry.Kind
            Case LaunchKind.UserCommand
                Return entry.Paths.Any(AddressOf Gone)
            Case LaunchKind.ProgramFunction
                Return Actions.Find(entry.Target) Is Nothing OrElse entry.Paths.Any(AddressOf Gone)
            Case Else
                Return Gone(entry.Target)
        End Select
    End Function

    Friend Shared Function LaunchFolderText(entry As LaunchEntry) As String
        If entry.Folder.Length > 0 Then Return entry.Folder
        Return If(Path.IsPathRooted(entry.Target), If(Path.GetDirectoryName(entry.Target), ""), "")
    End Function

    ' ---- starting -----------------------------------------------------------------------------------

    Friend Sub StartLaunch(entry As LaunchEntry, asAdmin As Boolean)
        Dim host = ActiveHost
        If LaunchMissing(entry) Then
            ShowNote(host, TF("launches.gone", entry.Name), TT("launches.remove"), Sub()
                                                                                     Launches.Remove(entry)
                                                                                     host.InfoStrip.Visibility = Visibility.Collapsed
                                                                                 End Sub)
            Return
        End If
        Dim admin = asAdmin OrElse entry.Admin
        Select Case entry.Kind
            Case LaunchKind.Program
                StartProgram(New ButtonRun() With {.Kind = ButtonKind.Program, .Target = entry.Target,
                                                   .WorkingFolder = entry.Folder, .RunAsAdmin = admin}, entry.Name, entry.Arguments)
            Case LaunchKind.Opened
                If Not admin Then
                    OpenFiles(LaunchContext(entry, {entry.Target}))
                ElseIf ShellStart(New ProcessStartInfo(entry.Target) With {.UseShellExecute = True, .Verb = "runas", .WorkingDirectory = entry.Folder}) Then
                    RecordOpened(entry.Target, entry.Folder)
                End If
            Case LaunchKind.CommandLine
                StartLaunchLine(entry, admin)
            Case LaunchKind.UserCommand
                Dim command = LoadUserCommands(host).FirstOrDefault(Function(u) u.Id = entry.Target)
                If command Is Nothing Then command = BarSet?.FindCommand(entry.Target)
                If command Is Nothing Then
                    ShowNote(host, TF("launches.gone", entry.Name))
                Else
                    RunUserCommand(command, LaunchContext(entry, entry.Paths))
                End If
            Case LaunchKind.ProgramFunction
                RunAction(Actions.Find(entry.Target), LaunchContext(entry, entry.Paths))
        End Select
    End Sub

    Private Sub StartLaunchLine(entry As LaunchEntry, admin As Boolean)
        Dim folder = If(entry.Folder.Length > 0, entry.Folder, ActiveHost.View.Folder)
        Dim plan = CommandLineRun.Classify(entry.Arguments, folder)
        Try
            If admin Then
                Dim info = If(plan.Kind = LineKind.Program AndAlso Not entry.KeepConsole AndAlso ProgramPath(plan.Target) IsNot Nothing,
                              New ProcessStartInfo(plan.Target, plan.Arguments) With {.UseShellExecute = True, .WorkingDirectory = folder},
                              CommandLineRun.KeptConsole(entry.Arguments, folder))
                info.Verb = "runas"
                Process.Start(info)?.Dispose()
            Else
                CommandLineRun.Start(plan, entry.Arguments, folder, entry.KeepConsole)?.Dispose()
            End If
        Catch
            ShowNote(ActiveHost, TF("cmdline.failed", entry.Name))
            Return
        End Try
        RecordCommandLine(plan, entry.Arguments, folder, entry.KeepConsole)
    End Sub

    Private Function LaunchContext(entry As LaunchEntry, files As IList(Of String)) As ActionContext
        Dim items As New List(Of PanelItem)()
        For Each f In files
            items.Add(New PanelItem(Path.GetFileName(f.TrimEnd("\"c)), 0, DateTime.Now, Directory.Exists(f)) With {.Marked = True, .FullPath = f})
        Next
        Dim folder = If(entry.Folder.Length > 0, entry.Folder,
                        If(files.Count > 0, If(Path.GetDirectoryName(files(0)), ""), ActiveHost.View.Folder))
        Return New ActionContext With {.Folder = folder, .Items = items, .CursorItem = items.FirstOrDefault(),
                                       .Host = ActiveHost, .OtherHost = OtherHost}
    End Function

    Friend Sub ShowLaunchInPanel(entry As LaunchEntry)
        Dim file = If(entry.Kind = LaunchKind.UserCommand OrElse entry.Kind = LaunchKind.ProgramFunction,
                      entry.Paths.FirstOrDefault(), entry.Target)
        If Not String.IsNullOrEmpty(file) AndAlso Path.IsPathRooted(file) AndAlso Not Gone(file) Then
            ActiveHost.NavigateTo(If(Path.GetDirectoryName(file), file), Path.GetFileName(file))
        ElseIf Directory.Exists(entry.Folder) Then
            ActiveHost.NavigateTo(entry.Folder)
        End If
        ReturnToPanel()
    End Sub

    ' ---- a bar button -------------------------------------------------------------------------------

    Friend Function LaunchBarItem(entry As LaunchEntry) As BarItem
        Select Case entry.Kind
            Case LaunchKind.UserCommand
                Return BarItem.Button(ButtonKind.UserCommand, entry.Target)
            Case LaunchKind.ProgramFunction
                Return BarItem.Button(ButtonKind.Action, entry.Target)
        End Select
        Dim target = entry.Target
        Dim arguments = entry.Arguments
        If entry.Kind = LaunchKind.Opened Then arguments = ""
        If entry.Kind = LaunchKind.CommandLine Then
            Dim plan = CommandLineRun.Classify(entry.Arguments, entry.Folder)
            If plan.Kind = LineKind.Program AndAlso Not entry.KeepConsole AndAlso ProgramPath(plan.Target) IsNot Nothing Then
                target = plan.Target
                arguments = If(plan.Arguments, "")
            ElseIf plan.Kind = LineKind.Program Then
                target = "cmd.exe"
                arguments = "/s /k """ & entry.Arguments & """"
            Else
                target = plan.Target
                arguments = ""
            End If
        End If
        Dim item = BarItem.Button(ButtonKind.Program, target, caption:=entry.Name, parameters:=arguments)
        item.Run.WorkingFolder = entry.Folder
        item.Run.RunAsAdmin = entry.Admin
        Return item
    End Function

    Private Sub AskLaunchBar(entry As LaunchEntry)
        If BarSet Is Nothing Then Return
        Dim menu As New ContextMenu()
        menu.Items.Add(New MenuItem() With {.Header = TT("bars.pin"), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
        Dim barGlyph = MenuGlyphs.ForRole("bar.entry")
        Dim bars As New List(Of MenuItem)()
        For Each bar In BarSet.Bars.OrderBy(Function(b) b.Place).ThenBy(Function(b) b.Slot)
            Dim target = bar
            Dim mi As New MenuItem() With {.Header = target.DisplayName(LanguageCode).Replace("_", "__")}
            SetMenuIcon(mi, barGlyph)
            AddHandler mi.Click, Sub()
                                     Dim item = LaunchBarItem(entry)
                                     target.Items.Add(item)
                                     SaveEditedBar(target)
                                     ShowNote(ActiveHost, TF("bars.pinned", entry.Name, target.DisplayName(LanguageCode)))
                                 End Sub
            bars.Add(mi)
        Next
        MenuGrouping.AddPartitioned(menu.Items, bars, LanguageCode, TT("menu.group.bars"), MenuItemBudget(), MenuIconFactory(MenuGlyphs.ForGroup("menu.group.bars")))
        menu.PlacementTarget = ActiveHost.View.List
        menu.Placement = PlacementMode.Center
        menu.IsOpen = True
    End Sub

    ' ---- the menu and the window --------------------------------------------------------------------

    Friend Function BuildLaunchMenu() As ContextMenu
        Dim menu As New ContextMenu()
        AutomationProperties.SetName(menu, TT("act.cmdline.launches"))
        Dim entries = Launches.Entries()
        Dim pinned = entries.Where(Function(e) e.Pinned).ToList()
        Dim recent = entries.Where(Function(e) Not e.Pinned).Take(LaunchHistory.MenuShown).ToList()
        For Each entry In pinned
            menu.Items.Add(LaunchMenuItem(entry))
        Next
        If pinned.Count > 0 AndAlso recent.Count > 0 Then menu.Items.Add(New Separator())
        For Each entry In recent
            menu.Items.Add(LaunchMenuItem(entry))
        Next
        If entries.Count = 0 Then
            menu.Items.Add(New MenuItem() With {.Header = TT("launches.empty"), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
        End If
        ' The Quick launch scenarios as they were last read; read only, never changed.
        If LoadedScenarios.Count > 0 Then
            menu.Items.Add(New Separator())
            Dim scenarioGlyph = MenuGlyphs.ForRole("launch.scenario")
            Dim group As New MenuItem() With {.Header = TT("launches.scenarios")}
            SetMenuIcon(group, scenarioGlyph)
            For Each entryRead In LoadedScenarios
                Dim scenario = entryRead
                Dim mi As New MenuItem() With {.Header = scenario.DisplayName().Replace("_", "__")}
                SetMenuIcon(mi, scenarioGlyph)
                AddHandler mi.Click, Sub() RunSavedScenario(scenario)
                group.Items.Add(mi)
            Next
            menu.Items.Add(group)
        End If
        menu.Items.Add(New Separator())
        Dim all As New MenuItem() With {.Header = TT("launches.all")}
        SetMenuIcon(all, MenuGlyphs.ForRole("launch.all"))
        AddHandler all.Click, Sub() ShowLaunchWindow()
        menu.Items.Add(all)
        Return menu
    End Function

    Private Function LaunchMenuItem(entry As LaunchEntry) As MenuItem
        Dim missing = LaunchMissing(entry)
        Dim folder = LaunchFolderText(entry)
        Dim text As New TextBlock()
        text.Inlines.Add(New System.Windows.Documents.Run(If(entry.Pinned, "📌 ", "") & entry.Name))
        Dim grey = If(missing, TT("launches.notFound"), folder)
        If grey.Length > 0 Then text.Inlines.Add(New System.Windows.Documents.Run("   " & grey) With {.Foreground = Role("TextMuted")})
        If missing Then text.Foreground = Role("TextMuted")
        Dim mi As New MenuItem() With {.Header = text, .Tag = entry}
        AutomationProperties.SetName(mi, entry.Name & If(grey.Length > 0, ", " & grey, ""))
        Dim file = If(entry.Kind = LaunchKind.UserCommand OrElse entry.Kind = LaunchKind.ProgramFunction,
                      entry.Paths.FirstOrDefault(), entry.Target)
        If Not missing AndAlso Not String.IsNullOrEmpty(file) AndAlso Path.IsPathRooted(file) AndAlso Not Directory.Exists(file) Then
            Dim image = Icons.IconFor(Path.GetDirectoryName(file), New PanelItem(Path.GetFileName(file), 0, entry.Last, False))
            If image IsNot Nothing Then mi.Icon = New Image() With {.Source = image, .Width = 16, .Height = 16}
        End If
        If mi.Icon Is Nothing Then
            Dim fallback = MenuGlyphs.ForRole("launch.item")
            If entry.Kind = LaunchKind.ProgramFunction Then
                fallback = If(MenuGlyphs.ForAction(entry.Target), fallback)
            ElseIf entry.Kind = LaunchKind.CommandLine Then
                fallback = MenuGlyphs.ForRole("cmd.history")
            ElseIf entry.Kind = LaunchKind.UserCommand Then
                fallback = MenuGlyphs.ForRole("ucmd.own")
            End If
            SetMenuIcon(mi, fallback)
        End If
        AddHandler mi.Click, Sub() StartLaunch(entry, False)
        Return mi
    End Function

    Friend Sub ShowLaunchMenu()
        Dim menu = BuildLaunchMenu()
        Dim corner = CornerButtons().FirstOrDefault(Function(b) CornerSet.MarkId(TryCast(b.Tag, BarItem)) = CornerSet.LaunchesMark)
        menu.PlacementTarget = If(CType(corner, UIElement), ActiveHost.View.List)
        menu.Placement = If(corner Is Nothing, PlacementMode.Center, PlacementMode.Top)
        menu.IsOpen = True
    End Sub

    Friend Sub ShowLaunchWindow()
        Dim window As New LaunchHistoryWindow(Me, Launches, LanguageCode, AddressOf Role) With {.Owner = Me, .FontFamily = FontFamily}
        If window.ShowDialog() <> True OrElse window.Chosen Is Nothing Then Return
        Select Case window.ChosenUse
            Case LaunchUse.Start
                StartLaunch(window.Chosen, False)
            Case LaunchUse.StartAsAdmin
                StartLaunch(window.Chosen, True)
            Case LaunchUse.ShowInPanel
                ShowLaunchInPanel(window.Chosen)
            Case LaunchUse.BarButton
                AskLaunchBar(window.Chosen)
        End Select
    End Sub

End Class
