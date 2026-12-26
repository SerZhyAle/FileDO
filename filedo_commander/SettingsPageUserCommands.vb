Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Text
Imports System.Threading
Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' The User commands page of the Keys and bars group (FILEDO-0438): lists every user command with its
' program, Total Commander placeholders and run mode; adds, edits and removes commands through the kit's
' editor dialog (refusing passwords in parameters); and reads Total Commander's usercmd.ini with preview,
' take-in and undo.
Public NotInheritable Class SettingsPageUserCommands

    Public Const HelpAnchor As String = "ucmd-list"
    Friend Const UserCommandsUndoFile As String = "tc-bars-undo-user.json"

    Private Shared _tcRead As TcBarSet
    Private Shared _tcPreview As List(Of String)

    Friend Shared Sub ResetTcReadForTest()
        _tcRead = Nothing
        _tcPreview = Nothing
    End Sub

    Private Shared Function T(key As String) As String
        Return CommanderText.T(key)
    End Function

    Public Shared Function Rows(window As CommanderWindow) As List(Of UserCommand)
        If window?.BarSet Is Nothing Then Return New List(Of UserCommand)()
        Return window.BarSet.UserCommands.ToList()
    End Function

    Friend Shared Function ModeText(cmd As UserCommand, Optional lang As String = Nothing) As String
        Dim base As String
        Select Case cmd.RunMode
            Case ButtonRunMode.Background
                base = CommanderText.T("job.background", lang)
            Case ButtonRunMode.Queue
                base = CommanderText.T("job.queue", lang) & If(String.IsNullOrWhiteSpace(cmd.Queue), "", " (" & cmd.Queue & ")")
            Case Else
                base = CommanderText.T("dlg.start", lang)
        End Select
        Return If(cmd.RunAsAdmin, String.Format(CultureInfo.CurrentCulture, CommanderText.T("ucmd.mode.adminTag", lang), base), base)
    End Function

    Friend Shared Function MakeId(name As String, existing As IEnumerable(Of UserCommand)) As String
        Dim sb As New StringBuilder()
        For Each ch In If(name, "").Trim().ToLowerInvariant()
            If Char.IsLetterOrDigit(ch) Then
                sb.Append(ch)
            ElseIf (ch = " "c OrElse ch = "-"c OrElse ch = "_"c) AndAlso sb.Length > 0 AndAlso sb(sb.Length - 1) <> "_"c Then
                sb.Append("_"c)
            End If
        Next
        Dim stem = "cmd_" & If(sb.Length = 0, "user", sb.ToString().TrimEnd("_"c))
        Dim used As New HashSet(Of String)(existing.Select(Function(c) c.Id), StringComparer.OrdinalIgnoreCase)
        If Not used.Contains(stem) Then Return stem
        Dim n = 2
        While used.Contains(stem & "_" & n.ToString(CultureInfo.InvariantCulture))
            n += 1
        End While
        Return stem & "_" & n.ToString(CultureInfo.InvariantCulture)
    End Function

    Friend Shared Function ParseRunMode(value As String) As ButtonRunMode
        Select Case If(value, "").Trim().ToLowerInvariant()
            Case "background" : Return ButtonRunMode.Background
            Case "queue" : Return ButtonRunMode.Queue
            Case Else : Return ButtonRunMode.Start
        End Select
    End Function

    Friend Shared Function RunModeWord(mode As ButtonRunMode) As String
        Select Case mode
            Case ButtonRunMode.Background : Return "background"
            Case ButtonRunMode.Queue : Return "queue"
            Case Else : Return "start"
        End Select
    End Function

    ' Validates and writes one user command into the window's BarLibrary; returns Nothing on success, else the reason.
    Friend Shared Function SaveCommand(window As CommanderWindow, existingId As String, name As String, program As String,
                                       parameters As String, workingFolder As String, runMode As ButtonRunMode,
                                       queue As String, runAsAdmin As Boolean, perFile As Boolean, fileKinds As String) As String
        Dim cleanProg = If(program, "").Trim()
        If cleanProg.Length = 0 Then Return T("ucmd.err.program")
        Dim cleanParams = If(parameters, "").Trim()
        If BarSecrets.HasPassword(cleanParams, cleanProg) Then Return T("ucmd.err.secret")
        Dim barSet = window.BarSet
        If barSet Is Nothing Then Return T("bars.refused.read")
        Dim target = If(String.IsNullOrEmpty(existingId), Nothing, barSet.FindCommand(existingId))
        Dim isNew = target Is Nothing
        Dim edited As New UserCommand() With {
            .Id = If(isNew, MakeId(If(String.IsNullOrWhiteSpace(name), IO.Path.GetFileNameWithoutExtension(cleanProg), name), barSet.UserCommands), target.Id),
            .Name = If(name, "").Trim(),
            .Program = cleanProg,
            .Parameters = cleanParams,
            .WorkingFolder = If(workingFolder, "").Trim(),
            .RunMode = runMode,
            .Queue = If(runMode = ButtonRunMode.Queue, If(queue, "").Trim(), ""),
            .RunAsAdmin = runAsAdmin,
            .PerFile = perFile,
            .FileKinds = If(fileKinds, "").Trim()
        }
        Dim index = If(isNew, -1, barSet.UserCommands.IndexOf(target))
        If isNew Then barSet.UserCommands.Add(edited) Else barSet.UserCommands(index) = edited
        Dim problem = barSet.SaveUserCommands()
        If problem IsNot Nothing Then
            If isNew Then barSet.UserCommands.Remove(edited) Else barSet.UserCommands(index) = target
            Return problem.Message(window.LanguageCode)
        End If
        window.RefreshBars()
        Return Nothing
    End Function

    Friend Shared Function RemoveCommand(window As CommanderWindow, id As String) As Boolean
        Dim barSet = window.BarSet
        Dim target = barSet?.FindCommand(id)
        If target Is Nothing Then Return False
        Dim index = barSet.UserCommands.IndexOf(target)
        barSet.UserCommands.RemoveAt(index)
        If barSet.SaveUserCommands() IsNot Nothing Then
            barSet.UserCommands.Insert(index, target)
            Return False
        End If
        window.RefreshBars()
        Return True
    End Function

    ' ---- Total Commander user commands -----------------------------------------------------------

    Friend Shared Function ReadTcCommands(context As SettingsContext) As List(Of String)
        Dim w = context.Window.Invoke()
        Dim main = SettingsPageAdvanced.TcMainFile(w.Store)
        If main Is Nothing Then
            _tcRead = Nothing
            _tcPreview = New List(Of String) From {T("adv.tc.notFound")}
            Return _tcPreview
        End If
        Dim problem As String = Nothing
        Dim read = TcBarReader.Read(main, problem, w.InstalledExeMap())
        If read Is Nothing Then
            _tcRead = Nothing
            _tcPreview = New List(Of String) From {problem}
            Return _tcPreview
        End If
        _tcRead = read
        Dim lines As New List(Of String) From {String.Format(CultureInfo.CurrentCulture, T("tc.ucmd.count"), read.UserCommands.Count)}
        For Each c In read.UserCommands.Take(20)
            lines.Add(c.Id & " - " & c.DisplayName(w.LanguageCode))
        Next
        For Each d In read.Dropped
            lines.Add(String.Format(CultureInfo.CurrentCulture, T("tc.ucmd.notTaken"), d))
        Next
        For Each n In read.NotRead
            lines.Add(String.Format(CultureInfo.CurrentCulture, T("tc.ucmd.notRead"), n))
        Next
        _tcPreview = lines
        Return _tcPreview
    End Function

    Friend Shared Function TakeInTcCommands(context As SettingsContext) As String
        Dim w = context.Window.Invoke()
        If _tcRead Is Nothing Then
            ReadTcCommands(context)
            If _tcRead Is Nothing Then Return If(_tcPreview?.FirstOrDefault(), T("adv.tc.notFound"))
        End If
        Dim problem = TcBarTakeIn.Apply(w.BarSet, _tcRead, takeBars:=Array.Empty(Of String)(), takeCommands:=True, undoFileName:=UserCommandsUndoFile)
        If problem Is Nothing Then w.LoadBars()
        Return problem
    End Function

    Friend Shared Function UndoTcCommands(context As SettingsContext) As Boolean
        Dim w = context.Window.Invoke()
        If w.BarSet Is Nothing OrElse Not TcBarTakeIn.Undo(w.BarSet, UserCommandsUndoFile) Then Return False
        w.LoadBars()
        Return True
    End Function

    ' ---- the editor dialog -----------------------------------------------------------------------

    Friend Shared Function CommandDialog(window As CommanderWindow, existing As UserCommand, draft As DraftValues) As EditorDialog
        Dim initial = If(existing, New UserCommand())
        Dim rows As New List(Of SettingBase) From {
            New TextSetting("name", T("ucmd.field.name")) With {
                .HelpAnchor = "ucmd-name",
                .Read = Function() initial.Name,
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            },
            New PathSetting("program", T("ucmd.field.program")) With {
                .HelpAnchor = "ucmd-program",
                .PathKind = PathKind.File,
                .MustExist = False,
                .Read = Function() initial.Program,
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            },
            New TextSetting("params", T("ucmd.field.params")) With {
                .Description = T("ucmd.field.params.hint"),
                .HelpAnchor = "ucmd-params",
                .Read = Function() initial.Parameters,
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            },
            New PathSetting("folder", T("ucmd.field.folder")) With {
                .HelpAnchor = "ucmd-folder",
                .PathKind = PathKind.Folder,
                .MustExist = False,
                .Read = Function() initial.WorkingFolder,
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            },
            New ChoiceSetting("mode", T("ucmd.field.mode")) With {
                .HelpAnchor = "ucmd-mode",
                .Choices = Function() New ChoiceItem() {
                    New ChoiceItem("start", T("dlg.start")),
                    New ChoiceItem("background", T("job.background")),
                    New ChoiceItem("queue", T("job.queue"))},
                .Read = Function() RunModeWord(initial.RunMode),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() "start"
            },
            New TextSetting("queue", T("ucmd.field.queue")) With {
                .HelpAnchor = "ucmd-queue",
                .VisibleWhen = Function()
                                   Dim mode = If(draft IsNot Nothing AndAlso draft.IsChanged("mode"),
                                                 draft.Get(Of String)("mode"),
                                                 RunModeWord(initial.RunMode))
                                   Return String.Equals(mode, "queue", StringComparison.OrdinalIgnoreCase)
                               End Function,
                .Read = Function() initial.Queue,
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            },
            New BoolSetting("admin", T("ucmd.field.admin")) With {
                .HelpAnchor = "ucmd-admin",
                .Read = Function() initial.RunAsAdmin,
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() False
            },
            New BoolSetting("perFile", T("ucmd.field.perFile")) With {
                .HelpAnchor = "ucmd-perfile",
                .Read = Function() initial.PerFile,
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() False
            },
            New TextSetting("kinds", T("ucmd.field.kinds")) With {
                .Description = T("ucmd.field.kinds.hint"),
                .HelpAnchor = "ucmd-kinds",
                .Read = Function() initial.FileKinds,
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            }
        }
        Dim save As Func(Of DraftValues, CancellationToken, Task(Of DraftResult)) =
            Function(values, ct)
                Dim prog = If(values.Get(Of String)("program"), "").Trim()
                If prog.Length = 0 Then Return Task.FromResult(DraftResult.Refused("program", T("ucmd.err.program")))
                Dim parms = If(values.Get(Of String)("params"), "").Trim()
                If BarSecrets.HasPassword(parms, prog) Then Return Task.FromResult(DraftResult.Refused("params", T("ucmd.err.secret")))
                Dim err = SaveCommand(window, existing?.Id, values.Get(Of String)("name"), prog, parms,
                                      values.Get(Of String)("folder"), ParseRunMode(values.Get(Of String)("mode")),
                                      values.Get(Of String)("queue"), values.Get(Of Boolean)("admin"),
                                      values.Get(Of Boolean)("perFile"), values.Get(Of String)("kinds"))
                If err IsNot Nothing Then Return Task.FromResult(DraftResult.Refused("program", err))
                Return Task.FromResult(DraftResult.Applied)
            End Function
        Dim title = If(existing Is Nothing, T("ucmd.dlg.addTitle"),
                       String.Format(CultureInfo.CurrentCulture, T("ucmd.dlg.editTitle"), existing.DisplayName(window.LanguageCode)))
        Dim body As New SettingGroup("body", "") With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = rows.ToArray()
        }
        Return New EditorDialog("ucmd-edit", title, {body}, save) With {.SaveCaption = T("ucmd.dlg.save"), .Draft = draft}
    End Function

    ' ---- the page --------------------------------------------------------------------------------

    Public Shared Function Build(context As SettingsContext) As PageContent
        Dim load As Func(Of CancellationToken, Task(Of IReadOnlyList(Of UserCommand))) =
            Function(ct) Task.FromResult(Of IReadOnlyList(Of UserCommand))(Rows(context.Window.Invoke()))
        Dim addCmd As New KitCommand("add", T("ucmd.cmd.add"),
                                     Async Function(ctx)
                                         If ctx.Session Is Nothing Then Return
                                         Dim draft As New DraftValues()
                                         Dim outcome = Await ctx.Session.ShowAsync(CommandDialog(context.Window.Invoke(), Nothing, draft))
                                         If outcome.IsAffirmative Then Await ctx.Session.RefreshAsync()
                                     End Function)
        Dim editCmd As New KitCommand("edit", T("ucmd.cmd.edit"),
                                      Async Function(ctx)
                                          If ctx.Session Is Nothing OrElse ctx.SelectedKeys.Count <> 1 Then Return
                                          Dim w = context.Window.Invoke()
                                          Dim current = w.BarSet?.FindCommand(ctx.SelectedKeys(0))
                                          If current Is Nothing Then Return
                                          Dim draft As New DraftValues()
                                          Dim outcome = Await ctx.Session.ShowAsync(CommandDialog(w, current, draft))
                                          If outcome.IsAffirmative Then Await ctx.Session.RefreshAsync()
                                      End Function) With {.NeedsSelection = True, .SingleSelection = True}
        Dim removeCmd As New KitCommand("remove", T("ucmd.cmd.remove"),
                                        Async Function(ctx)
                                            If ctx.Session Is Nothing OrElse ctx.SelectedKeys.Count <> 1 Then Return
                                            If RemoveCommand(context.Window.Invoke(), ctx.SelectedKeys(0)) Then Await ctx.Session.RefreshAsync()
                                        End Function) With {.NeedsSelection = True, .SingleSelection = True}

        Dim list As New ListSpec(Of UserCommand)("user-commands", Function(c) c.Id, load) With {
            .Columns = {
                New ListColumn(Of UserCommand)("name", T("ucmd.col.name"), Function(c) c.DisplayName()) With {.Required = True, .Weight = 2, .MinWidth = 140},
                New ListColumn(Of UserCommand)("program", T("ucmd.col.program"), Function(c) c.Program) With {.Required = True, .Weight = 2, .MinWidth = 140, .LtrValue = True},
                New ListColumn(Of UserCommand)("params", T("ucmd.col.params"), Function(c) c.Parameters) With {.Weight = 2, .MinWidth = 100, .Priority = 2, .LtrValue = True},
                New ListColumn(Of UserCommand)("mode", T("ucmd.col.mode"), Function(c) ModeText(c)) With {.MinWidth = 80, .Priority = 3}
            },
            .FilterText = Function(c) c.Id & " " & c.DisplayName() & " " & c.Program & " " & c.Parameters & " " & c.WorkingFolder,
            .Filter = True,
            .Commands = {addCmd, editCmd, removeCmd},
            .DefaultCommand = "edit"
        }

        Dim tc As New SettingGroup("ucmd-tc", T("grp.ucmd.tc")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ActionSetting("ucmd-tc-read", T("row.ucmd.tcRead")) With {
                    .Description = T("row.ucmd.tcRead.hint"),
                    .Keywords = SettingsTexts.Words("kw.ucmd", "kw.tc"),
                    .HelpAnchor = "ucmd-tc-read",
                    .Commands = {
                        New KitCommand("ucmd-tc-read", T("row.ucmd.tcRead"),
                                       Function(ctx)
                                           ReadTcCommands(context)
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function),
                        New KitCommand("ucmd-tc-take", T("row.ucmd.tcTake"),
                                       Function(ctx)
                                           Dim problem = TakeInTcCommands(context)
                                           If problem IsNot Nothing Then ctx.Session?.Notify(problem, Tone.Warning)
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function) With {.CanRun = Function(ctx) _tcRead IsNot Nothing},
                        New KitCommand("ucmd-tc-undo", T("row.ucmd.tcUndo"),
                                       Function(ctx)
                                           UndoTcCommands(context)
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function) With {.CanRun = Function(ctx)
                                                                         Dim barSet = context.Window.Invoke().BarSet
                                                                         Return barSet IsNot Nothing AndAlso TcBarTakeIn.CanUndo(barSet, UserCommandsUndoFile)
                                                                     End Function}
                    }
                },
                New InfoSetting("ucmd-tc-preview", T("row.ucmd.tcPreview")) With {
                    .Keywords = SettingsTexts.Words("kw.ucmd", "kw.tc"),
                    .HelpAnchor = "ucmd-tc-preview",
                    .Value = Function() If(_tcPreview Is Nothing, T("bars.tc.none"), String.Join(Environment.NewLine, _tcPreview))
                }
            }
        }

        Return New ListPage With {.List = list, .Above = {tc}}
    End Function

End Class
