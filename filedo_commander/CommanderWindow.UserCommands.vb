Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives

' The user menu and running user commands in the window (FILEDO-0432). F2 in the Norton Commander / DOS
' Navigator scheme (and "User menu" in the command list) opens a menu of the owner's user commands that
' fit the selection, then the helper programs found on this PC. A command runs off the window's thread;
' its "?" preview and the queue question come back to the window. FileDO's own command line in Background
' or Queue becomes a job with the run line's clock (UserCommandRun.vb).
Partial Public NotInheritable Class CommanderWindow

    Private Sub AttachUserCommandActions()
        Attach("menu.user", Sub(c) ShowUserMenu(c))
    End Sub

    ' The user commands of the settings folder, the files refused by name on the panel's note line.
    Private Function LoadUserCommands(host As PanelHost) As List(Of UserCommand)
        Dim library As New BarLibrary(_store.Folder)
        Try
            library.Load()
        Catch
            Return New List(Of UserCommand)()
        End Try
        Dim problem = library.Problems.FirstOrDefault(Function(p) String.Equals(p.FileName, BarLibrary.UserCommandsFileName, StringComparison.OrdinalIgnoreCase))
        If problem IsNot Nothing Then ShowNote(host, problem.Message(LanguageCode))
        Return library.UserCommands.ToList()
    End Function

    Friend Function BuildUserMenu(c As ActionContext, own As IEnumerable(Of UserCommand), helpers As IEnumerable(Of UserCommand)) As ContextMenu
        Dim menu As New ContextMenu()
        AutomationProperties.SetName(menu, TT("ucmd.menuTitle"))
        Dim scope = CommandScope.FromContext(c)
        Dim makeItem = Function(entry As UserCommand, glyphId As String) As MenuItem
                           Dim cmd = entry
                           Dim mi As New MenuItem() With {.Header = cmd.DisplayName(LanguageCode).Replace("_", "__"), .Tag = cmd}
                           SetMenuIcon(mi, glyphId)
                           AddHandler mi.Click, Sub() RunUserCommand(cmd, c)
                           Return mi
                       End Function
        Dim ownGlyph = MenuGlyphs.ForRole("ucmd.own")
        Dim helperGlyph = MenuGlyphs.ForRole("ucmd.helper")
        Dim ownItems = own.Where(Function(x) UserCommandRunner.Fits(x, scope)).Select(Function(x) makeItem(x, ownGlyph)).ToList()
        Dim helperItems = helpers.Where(Function(x) UserCommandRunner.Fits(x, scope)).Select(Function(x) makeItem(x, helperGlyph)).ToList()
        If ownItems.Count + helperItems.Count = 0 Then
            menu.Items.Add(New MenuItem() With {.Header = TT("ucmd.none"), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
            Return menu
        End If
        Dim budget = MenuItemBudget()
        If ownItems.Count + helperItems.Count <= budget Then
            For Each mi In ownItems
                menu.Items.Add(mi)
            Next
            If helperItems.Count > 0 AndAlso ownItems.Count > 0 Then menu.Items.Add(New Separator())
            For Each mi In helperItems
                menu.Items.Add(mi)
            Next
            Return menu
        End If
        Dim ownIcon = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.userCommands"))
        Dim helperIcon = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.helperPrograms"))
        If ownItems.Count > 0 AndAlso helperItems.Count > 0 Then
            Dim ownTitle = CommanderText.T("menu.group.userCommands", LanguageCode)
            menu.Items.Add(MenuGrouping.MakeGroup(ownTitle, MenuGrouping.PartitionItems(ownItems, LanguageCode, ownTitle, budget, ownIcon).Cast(Of Control)(), iconFactory:=ownIcon))
            Dim helperTitle = CommanderText.T("menu.group.helperPrograms", LanguageCode)
            menu.Items.Add(MenuGrouping.MakeGroup(helperTitle, MenuGrouping.PartitionItems(helperItems, LanguageCode, helperTitle, budget, helperIcon).Cast(Of Control)(), iconFactory:=helperIcon))
        Else
            Dim all = ownItems.Concat(helperItems).ToList()
            Dim prefix = CommanderText.T(If(ownItems.Count > 0, "menu.group.userCommands", "menu.group.helperPrograms"), LanguageCode)
            MenuGrouping.AddPartitioned(menu.Items, all, LanguageCode, prefix, budget, If(ownItems.Count > 0, ownIcon, helperIcon))
        End If
        Return menu
    End Function

    Friend Function ResolvedHelperCommands(Optional finder As Func(Of String, String(), String) = Nothing) As List(Of UserCommand)
        Dim helpers = HelperPrograms.Found(finder)
        ApplyChosenHelper(helpers, "helper.bcompare", _store.PcPart.GetString(CompareHelperSetting), "%P%N %T%M")
        ApplyChosenHelper(helpers, "helper.everything", _store.PcPart.GetString(EverythingSetting), "-path %P")
        Return helpers
    End Function

    Private Shared Sub ApplyChosenHelper(helpers As List(Of UserCommand), id As String, chosen As String, parameters As String)
        If String.IsNullOrWhiteSpace(chosen) OrElse Not IO.File.Exists(chosen) Then Return
        Dim existing = helpers.FirstOrDefault(Function(h) String.Equals(h.Id, id, StringComparison.OrdinalIgnoreCase))
        If existing IsNot Nothing Then
            existing.Program = chosen
        Else
            helpers.Add(New UserCommand() With {.Id = id, .Name = "", .Program = chosen, .Parameters = parameters})
        End If
    End Sub

    Private Async Sub ShowUserMenu(c As ActionContext)
        Dim host = If(c.Host, ActiveHost)
        Dim own = LoadUserCommands(host)
        Dim helpers = Await Task.Run(Function()
                                         CommanderTemp.Sweep()
                                         Return ResolvedHelperCommands()
                                     End Function)
        Dim menu = BuildUserMenu(c, own, helpers)
        menu.PlacementTarget = host.View.List
        menu.Placement = PlacementMode.Center
        menu.IsOpen = True
        Dim focusOp = Dispatcher.BeginInvoke(Sub() If menu.Items.Count > 0 Then TryCast(menu.Items(0), MenuItem)?.Focus(), System.Windows.Threading.DispatcherPriority.Input)
    End Sub

    ' A runner that asks the window for the preview and the queue and hands FileDO's jobs to the host.
    Friend Function NewUserCommandRunner(title As String) As UserCommandRunner
        Return New UserCommandRunner() With {
            .Preview = Function(args) Dispatcher.Invoke(Function() TextPrompt.Ask(Me, TF("ucmd.previewTitle", title), TT("ucmd.previewLabel"), args,
                                                                                    TT("ucmd.previewRun"), LanguageCode, AddressOf Role, 0,
                                                                                    helpSurface:=CommanderHelpContent.CommandPreview)),
            .AskQueue = Function() Dispatcher.Invoke(Function() AskQueue()),
            .SubmitJob = Function(handed, choice, workingDir, settled)
                             Dispatcher.Invoke(Sub()
                                                   If choice.Place = JobPlace.Queue Then RememberChoice(choice, False)
                                                   Dim words = String.Join(" ", handed.Select(Function(a) ArgQuoting.EscapeArg(a)))
                                                   StartJob(Function() TypedPlan(words), choice, after:=Sub(r) settled(), handed:=handed, workingDir:=workingDir)
                                               End Sub)
                             Return True
                         End Function
        }
    End Function

    Friend Sub RunUserCommand(command As UserCommand, c As ActionContext)
        Dim host = If(c.Host, ActiveHost)
        Dim scope = CommandScope.FromContext(c)
        Dim name = command.DisplayName(LanguageCode)
        Dim runner = NewUserCommandRunner(name)
        Task.Run(Function() runner.Run(command, scope)).ContinueWith(
            Sub(t)
                Dispatcher.BeginInvoke(Sub()
                                           If t.IsFaulted Then
                                               ShowNote(host, TF("cmdline.failed", name))
                                               Return
                                           End If
                                           Dim r = t.Result
                                           If r.MessageKey.Length > 0 Then ShowNote(host, TF(r.MessageKey, r.MessageValue))
                                           If r.Outcome = UserRunOutcome.Started Then RecordUserCommand(command, c)
                                       End Sub)
            End Sub)
    End Sub
End Class
