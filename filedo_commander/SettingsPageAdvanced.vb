Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Interop
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' The Advanced pages of the Settings window (FILEDO-0470): Startup and windows, Settings file, and
' Total Commander. Restart as administrator is offered only from a folder standard users cannot write
' and is hidden in the Store build; moving the settings folder waits for its own Apply and one
' question; the Total Commander page reads, previews, takes over and undoes (FILEDO-0406).
Public NotInheritable Class SettingsPageAdvanced

    Public Const PointedTcSetting As String = "tc.folder"
    Public Const OpenInTcSetting As String = "tc.openInTotalCommander"
    Public Const MoveSet As String = "settings-move"
    Friend Const AdvancedBarsUndoFile As String = "tc-bars-undo-advanced.json"

    Private Shared ReadOnly FullPreviewState As New System.Runtime.CompilerServices.ConditionalWeakTable(Of SettingsStore, System.Runtime.CompilerServices.StrongBox(Of Boolean))()
    Private Shared ReadOnly ImportSelectionState As New System.Runtime.CompilerServices.ConditionalWeakTable(Of SettingsStore, TcImportSelection)()

    ' The self-test answers the move question and file picker itself (Nothing: the real UI is used).
    Friend Shared Property ConfirmMoveOverride As Func(Of String, Boolean)
    Friend Shared Property PickIniOverride As Func(Of String)

    ' ---- Startup and windows ----

    Public Shared Function BuildStartup(context As SettingsContext) As SettingsPage
        Dim admin As New SettingGroup("startup-admin", CommanderText.T("grp.adv.admin")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ActionSetting("restart-admin", CommanderText.T("act.app.restartAdmin")) With {
                    .Description = CommanderText.T("row.adv.admin.hint"),
                    .Keywords = SettingsTexts.Words("kw.admin"),
                    .HelpAnchor = "restart-admin",
                    .VisibleWhen = Function() Not CommanderPlace.IsStoreBuild(),
                    .EnabledWhen = Function() CommanderPlace.AdminRefusalHere() Is Nothing,
                    .DisabledReason = Function() CommanderPlace.AdminRefusalHere(),
                    .Commands = {
                        New KitCommand("restart-admin", CommanderText.T("act.app.restartAdmin"),
                                       Function(ctx)
                                           context.Window.Invoke().RestartAsAdmin()
                                           Return Task.CompletedTask
                                       End Function) With {.Elevated = True}
                    }
                }
            }
        }
        Dim windows As New SettingGroup("startup-windows", CommanderText.T("grp.adv.windows")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("windows", CommanderText.T("row.adv.windows")) With {
                    .Description = CommanderText.T("row.adv.windows.hint"),
                    .Keywords = SettingsTexts.Words("kw.windows"),
                    .HelpAnchor = "windows",
                    .Key = CommanderPlace.WindowsSetting,
                    .Choices = Function() New ChoiceItem() {
                        New ChoiceItem("several", CommanderText.T("adv.windows.several")),
                        New ChoiceItem("one", CommanderText.T("adv.windows.one"))},
                    .Read = Function() If(CommanderPlace.OneWindow(context.Host.Store), "one", "several"),
                    .Write = Sub(v) WriteShared(context, CommanderPlace.WindowsSetting, If(v = "one", "one", "several")),
                    .DefaultValue = Function() "several"
                }
            }
        }
        Dim defenderState As New DefenderPageState()
        Return New SettingsPage With {
            .Groups = {admin, windows, DefenderGroup(context, defenderState)},
            .Subscribe = Function(redraw) New DefenderStatusWatch(context.Window.Invoke(), defenderState, redraw)
        }
    End Function

    ' FILEDO-1871 (APP-COMMANDS section 22): Microsoft Defender exclusions. Commander reads the current
    ' state and exact targets from `filedo antivirus status --json`, asks the person to confirm, then runs
    ' `filedo antivirus add --yes --json` or `filedo antivirus remove --json` elevated (or directly when
    ' already elevated). `Open Windows Security` stays available as the fallback.
    Friend Shared ReadOnly ExclusionsPage As String = "windowsdefender://threatsettings"
    Friend Shared Property ConfirmDefenderOverride As Func(Of Boolean, String, Boolean)
    Friend Shared Property LastDefenderNoticeForTest As String

    Private Shared Function DefenderGroup(context As SettingsContext, state As DefenderPageState) As SettingGroup
        Return New SettingGroup("startup-defender", CommanderText.T("grp.adv.defender")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("defender-state", CommanderText.T("row.adv.defenderState")) With {
                    .HelpAnchor = "defender-open",
                    .Keywords = SettingsTexts.Words("kw.defender"),
                    .Value = Function() state.DisplayText(),
                    .Tone = Function() state.DisplayTone()
                },
                New ActionSetting("defender-open", CommanderText.T("row.adv.defender")) With {
                    .Description = CommanderText.T("row.adv.defender.hint"),
                    .Keywords = SettingsTexts.Words("kw.defender"),
                    .HelpAnchor = "defender-open",
                    .Commands = {
                        New KitCommand("defender-add", CommanderText.T("adv.defender.add"),
                                       Async Function(ctx)
                                           Await RunDefenderActionAsync(context, ctx, state, True)
                                       End Function) With {
                            .Elevated = True,
                            .CanRun = Function(ctx) Not state.Busy AndAlso Not state.IsInactive
                        },
                        New KitCommand("defender-remove", CommanderText.T("adv.defender.remove"),
                                       Async Function(ctx)
                                           Await RunDefenderActionAsync(context, ctx, state, False)
                                       End Function) With {
                            .Elevated = True,
                            .CanRun = Function(ctx) Not state.Busy AndAlso Not state.IsInactive
                        },
                        New KitCommand("defender-open-run", CommanderText.T("adv.defender.open"),
                                       Function(ctx)
                                           OpenWindowsSecurity()
                                           Return Task.CompletedTask
                                       End Function) With {.Glyph = "nav.open-external"}
                    }
                },
                New InfoSetting("defender-store-note", CommanderText.T("row.adv.defenderStore")) With {
                    .HelpAnchor = "defender-open",
                    .Keywords = SettingsTexts.Words("kw.defender"),
                    .VisibleWhen = Function() CommanderPlace.IsStoreBuild(),
                    .Tone = Function() Tone.Info,
                    .Value = Function() CommanderText.T("adv.defender.storeNote")
                }
            }
        }
    End Function

    Private Shared Sub OpenWindowsSecurity()
        Try
            Process.Start(New ProcessStartInfo(ExclusionsPage) With {.UseShellExecute = True})?.Dispose()
        Catch
            ' A Windows without its Security app: nothing further to open.
        End Try
    End Sub

    Private Shared Async Function RunDefenderActionAsync(context As SettingsContext, ctx As CommandContext,
                                                         state As DefenderPageState, add As Boolean) As Task
        If Not state.TryBeginAction() Then Return
        Try
            Dim current = Await Task.Run(Function() CommanderAntivirus.QueryStatus())
            state.ApplyStatus(current)
            If current.DefenderInactive Then
                NotifyDefender(ctx, CommanderText.T("adv.defender.err.inactive"), Tone.Warning)
            ElseIf Not current.Available Then
                Dim key = If(current.ErrorKind = "noCli", "adv.defender.err.noCli", "adv.defender.err.failed")
                NotifyDefender(ctx, CommanderText.T(key), Tone.Warning)
            ElseIf Not current.HasTargets Then
                NotifyDefender(ctx, CommanderText.T("adv.defender.err.noTargets"), Tone.Warning)
            Else
                Dim question = CommanderAntivirus.BuildConfirmText(add, current, CommanderPlace.IsStoreBuild(), CommanderAntivirus.IsElevatedNow())
                If ConfirmDefender(add, question) Then
                    Dim res = Await Task.Run(Function() CommanderAntivirus.RunAction(add, current))
                    If res.Outcome = AntivirusActionOutcome.Done Then
                        state.ApplyStatus(New AntivirusStatus With {
                            .Available = True,
                            .State = res.State,
                            .Paths = res.Paths,
                            .Processes = res.Processes
                        })
                    ElseIf res.Outcome = AntivirusActionOutcome.DefenderInactive Then
                        state.ApplyStatus(New AntivirusStatus With {
                            .Available = True,
                            .DefenderInactive = True,
                            .State = CommanderAntivirus.StateUnknown,
                            .ErrorKind = "inactive",
                            .Paths = res.Paths,
                            .Processes = res.Processes
                        })
                    ElseIf res.Outcome <> AntivirusActionOutcome.Cancelled Then
                        Dim refreshed = Await Task.Run(Function() CommanderAntivirus.QueryStatus())
                        state.ApplyStatus(refreshed)
                    End If
                    Dim noticeTone As Tone = Tone.Neutral
                    Dim notice = CommanderAntivirus.ResultNotice(add, res, noticeTone)
                    NotifyDefender(ctx, notice, noticeTone)
                End If
            End If
        Finally
            state.EndAction()
        End Try
        If ctx?.Session IsNot Nothing Then Await ctx.Session.RefreshAsync()
    End Function

    Private Shared Sub NotifyDefender(ctx As CommandContext, message As String, tone As Tone)
        LastDefenderNoticeForTest = message
        ctx?.Session?.Notify(message, tone)
    End Sub

    Private Shared Function ConfirmDefender(add As Boolean, question As String) As Boolean
        If ConfirmDefenderOverride IsNot Nothing Then Return ConfirmDefenderOverride(add, question)
        Dim id = If(add, "defender-add", "defender-remove")
        Dim actionCaption = CommanderText.T(If(add, "adv.defender.add", "adv.defender.remove"))
        Dim spec As New QuestionDialog(id, CommanderText.T("row.adv.defender"), question) With {
            .Severity = If(add, Tone.Warning, Tone.Info),
            .Answers = {
                New DialogAnswer(id, actionCaption, AnswerRole.Affirmative),
                New DialogAnswer("cancel", CommanderText.T("adv.cancel"), AnswerRole.Cancel) With {.IsDefault = True}
            }
        }
        Dim owner = CommanderSettings.Current
        Dim hwnd = If(owner Is Nothing, IntPtr.Zero, New WindowInteropHelper(owner).Handle)
        Return KitDialogs.Show(hwnd, spec).IsAffirmative
    End Function

    Private NotInheritable Class DefenderPageState
        Private _busy As Integer
        Private _loading As Boolean
        Private _status As AntivirusStatus

        Public Sub New()
            If CommanderPlace.InstallFolderForCapture IsNot Nothing Then
                _status = CommanderAntivirus.QueryStatus()
                _loading = False
            Else
                _loading = True
            End If
        End Sub

        Public ReadOnly Property Busy As Boolean
            Get
                Return System.Threading.Volatile.Read(_busy) <> 0
            End Get
        End Property

        Public ReadOnly Property IsInactive As Boolean
            Get
                Dim s = _status
                Return s IsNot Nothing AndAlso s.DefenderInactive
            End Get
        End Property

        Public Function TryBeginAction() As Boolean
            Return System.Threading.Interlocked.CompareExchange(_busy, 1, 0) = 0
        End Function

        Public Sub EndAction()
            System.Threading.Interlocked.Exchange(_busy, 0)
        End Sub

        Public Sub ApplyStatus(status As AntivirusStatus)
            _status = status
            _loading = False
        End Sub

        Public Function DisplayText() As String
            Return CommanderAntivirus.StateText(_status, _loading)
        End Function

        Public Function DisplayTone() As Tone
            Return CommanderAntivirus.StateTone(_status, _loading)
        End Function
    End Class

    Private NotInheritable Class DefenderStatusWatch
        Implements IDisposable

        Private ReadOnly _cancel As New System.Threading.CancellationTokenSource()

        Public Sub New(window As CommanderWindow, state As DefenderPageState, redraw As Action)
            If CommanderPlace.InstallFolderForCapture IsNot Nothing Then Return
            Dim token = _cancel.Token
            Task.Run(Sub()
                         Dim status = CommanderAntivirus.QueryStatus()
                         If token.IsCancellationRequested Then Return
                         state.ApplyStatus(status)
                         If window IsNot Nothing Then
                             window.Dispatcher.BeginInvoke(Sub()
                                                               If Not token.IsCancellationRequested Then redraw?.Invoke()
                                                           End Sub)
                         End If
                     End Sub)
        End Sub

        Public Sub Dispose() Implements IDisposable.Dispose
            _cancel.Cancel()
            _cancel.Dispose()
        End Sub
    End Class

    ' ---- Settings file ----

    Public Shared Function BuildSettingsFile(context As SettingsContext) As SettingsPage
        Dim store = context.Host.Store
        Dim moveSetDef As New DraftSet(MoveSet, CommanderText.T("adv.place.apply"),
                                       Function(values) ApplyMove(context, values)) With {
            .PendingText = Function(values) String.Format(CommanderText.T("adv.place.pending"), TargetText(values.Get(Of String)("settings-folder")))
        }
        Dim place As New SettingGroup("settings-place", CommanderText.T("grp.adv.place")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("settings-now", CommanderText.T("row.adv.placeNow")) With {
                    .HelpAnchor = "settings-now",
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function() store.Folder
                },
                New PathSetting("settings-folder", CommanderText.T("row.adv.place")) With {
                    .Description = CommanderText.T("row.adv.place.hint"),
                    .Keywords = SettingsTexts.Words("kw.place"),
                    .HelpAnchor = "settings-folder",
                    .PathKind = PathKind.Folder,
                    .Apply = ApplyMode.Draft,
                    .DraftSet = MoveSet,
                    .Read = Function() If(CommanderPlace.ChosenFolder(), ""),
                    .Write = Sub(v)
                             End Sub,
                    .DefaultValue = Function() ""
                },
                New ActionSetting("settings-open", CommanderText.T("row.adv.openFolder")) With {
                    .HelpAnchor = "settings-open",
                    .Commands = {
                        New KitCommand("open-settings-folder", CommanderText.T("row.adv.openFolder"),
                                       Function(ctx)
                                           CommanderPlace.OpenFolder(store.Folder)
                                           Return Task.CompletedTask
                                       End Function) With {.Glyph = "nav.open-external", .HideCaption = True}
                    }
                }
            }
        }
        ' FILEDO-1089: the temporary files may lie on any local disk, a fast one for example.
        Dim temporary As New SettingGroup("settings-temp", CommanderText.T("grp.adv.temp")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New PathSetting("temp-folder", CommanderText.T("row.adv.temp")) With {
                    .Description = CommanderText.T("row.adv.temp.hint"),
                    .Keywords = SettingsTexts.Words("kw.temp"),
                    .HelpAnchor = "temp-folder",
                    .PathKind = PathKind.Folder,
                    .MustExist = False,
                    .Validate = Function(v)
                                    Dim problem = CommanderTemp.Refusal(v)
                                    Return If(problem Is Nothing, Nothing, CommanderText.T(problem))
                                End Function,
                    .Read = Function() store.PcPart.GetString(CommanderTemp.FolderSetting, ""),
                    .Write = Sub(v)
                                 Dim folder = If(v, "").Trim()
                                 store.PcPart.SetString(CommanderTemp.FolderSetting, folder)
                                 store.PcPart.Save()
                                 CommanderTemp.Choose(folder)
                             End Sub,
                    .DefaultValue = Function() ""
                }
            }
        }
        Return New SettingsPage With {.Groups = {place, temporary}, .DraftSets = {moveSetDef},
                                      .Commands = CommanderSettingsTransfer.Commands(context)}
    End Function

    Private Shared Function TargetText(target As String) As String
        Return If(String.IsNullOrWhiteSpace(target), CommanderText.T("adv.place.default"), target)
    End Function

    Private Shared Async Function ApplyMove(context As SettingsContext, values As DraftValues) As Task(Of DraftResult)
        Dim target = values.Get(Of String)("settings-folder")
        Dim question = String.Format(CommanderText.T("adv.place.confirm"), TargetText(target))
        If Not ConfirmMove(question) Then Return DraftResult.Refused("settings-folder", CommanderText.T("adv.place.kept"))
        Dim problem = CommanderPlace.MoveSettings(context.Host.Store, target, SettingsStore.DefaultFolder(AppContext.BaseDirectory))
        If problem IsNot Nothing Then Return DraftResult.Refused("settings-folder", problem)
        If ConfirmMoveOverride Is Nothing Then
            Await Task.Yield()
            CommanderPlace.RestartHere()
        End If
        Return DraftResult.Applied
    End Function

    Private Shared Function ConfirmMove(question As String) As Boolean
        If ConfirmMoveOverride IsNot Nothing Then Return ConfirmMoveOverride(question)
        Dim spec As New QuestionDialog("settings-move", CommanderText.T("page.settings-file"), question) With {
            .Answers = {
                New DialogAnswer("move", CommanderText.T("adv.place.apply"), AnswerRole.Affirmative) With {.IsDefault = True},
                New DialogAnswer("cancel", CommanderText.T("adv.cancel"), AnswerRole.Cancel)}
        }
        Dim owner = CommanderSettings.Current
        Dim hwnd = If(owner Is Nothing, IntPtr.Zero, New WindowInteropHelper(owner).Handle)
        Return KitDialogs.Show(hwnd, spec).IsAffirmative
    End Function

    ' ---- Total Commander ----

    Public Shared Function PointedTc(store As SettingsStore) As String
        Return store.PcPart.GetString(PointedTcSetting, "")
    End Function

    Public Shared Function FullPreviewShown(store As SettingsStore) As Boolean
        Dim box As System.Runtime.CompilerServices.StrongBox(Of Boolean) = Nothing
        Return store IsNot Nothing AndAlso FullPreviewState.TryGetValue(store, box) AndAlso box.Value
    End Function

    Public Shared Sub SetFullPreviewShown(store As SettingsStore, value As Boolean)
        If store Is Nothing Then Return
        Dim box As System.Runtime.CompilerServices.StrongBox(Of Boolean) = Nothing
        If FullPreviewState.TryGetValue(store, box) Then
            box.Value = value
        Else
            FullPreviewState.Add(store, New System.Runtime.CompilerServices.StrongBox(Of Boolean)(value))
        End If
    End Sub

    Public Shared Function ImportSelection(store As SettingsStore) As TcImportSelection
        If store Is Nothing Then Return TcImportSelection.All()
        Dim sel As TcImportSelection = Nothing
        If ImportSelectionState.TryGetValue(store, sel) Then Return sel
        sel = TcImportSelection.All()
        ImportSelectionState.Add(store, sel)
        Return sel
    End Function

    Public Shared Sub SetImportSelection(store As SettingsStore, selection As TcImportSelection)
        If store Is Nothing Then Return
        Dim target = If(selection, TcImportSelection.All())
        ImportSelectionState.Remove(store)
        ImportSelectionState.Add(store, target)
    End Sub

    Public Shared Function SessionChoices(store As SettingsStore) As ChoiceItem()
        Dim items As New List(Of ChoiceItem) From {New ChoiceItem("", CommanderText.T("adv.tc.sessionAuto"))}
        For Each session In TcFolder.FindAll(If(store Is Nothing, Nothing, PointedTc(store)))
            items.Add(New ChoiceItem(session.MainFile, session.DisplayLabel()))
        Next
        Return items.ToArray()
    End Function

    Private Shared Function CurrentSessionChoice(store As SettingsStore) As String
        Dim pointed = PointedTc(store)
        If String.IsNullOrWhiteSpace(pointed) Then Return ""
        Dim resolved = TcFolder.MainFileIn(pointed)
        If resolved Is Nothing Then Return ""
        Dim full As String
        Try
            full = IO.Path.GetFullPath(resolved)
        Catch
            Return ""
        End Try
        For Each session In TcFolder.FindAll(pointed)
            If String.Equals(session.MainFile, full, StringComparison.OrdinalIgnoreCase) Then Return session.MainFile
        Next
        Return ""
    End Function

    Private Shared Function PickIniFile() As String
        If PickIniOverride IsNot Nothing Then Return PickIniOverride.Invoke()
        Dim dialog As New Microsoft.Win32.OpenFileDialog() With {
            .Title = CommanderText.T("row.adv.tcBrowseIni"),
            .Filter = "wincmd.ini|wincmd.ini|*.ini|*.ini|*.*|*.*",
            .CheckFileExists = True
        }
        Return If(dialog.ShowDialog(CommanderSettings.Current) = True, dialog.FileName, Nothing)
    End Function

    Public Shared Function OpenInTotalCommanderEnabled(store As SettingsStore) As Boolean
        Return store IsNot Nothing AndAlso store.PcPart.GetFlag(OpenInTcSetting, False)
    End Function

    Public Shared Sub SetOpenInTotalCommanderEnabled(store As SettingsStore, enabled As Boolean)
        If store Is Nothing Then Return
        store.PcPart.SetFlag(OpenInTcSetting, enabled)
        store.PcPart.Save()
    End Sub

    Public Shared Function TotalCommanderExe(store As SettingsStore) As String
        Return TcFolder.FindExecutable(If(store Is Nothing, Nothing, PointedTc(store)))
    End Function

    Public Shared Function CanOpenInTotalCommander(store As SettingsStore) As Boolean
        Return OpenInTotalCommanderEnabled(store) AndAlso TotalCommanderExe(store) IsNot Nothing
    End Function

    ' The main settings file in use: the folder pointed at, else the one found by itself, else Nothing.
    Public Shared Function TcMainFile(store As SettingsStore) As String
        Dim pointed = PointedTc(store)
        If Not String.IsNullOrWhiteSpace(pointed) Then Return TcFolder.MainFileIn(pointed)
        Return TcFolder.Find()
    End Function

    ' What a take-over would do, as lines; the first line says what was read or why nothing was.
    ' When a snapshot from a previous read exists, fullPreview is False, all core categories are selected,
    ' and no bar set is requested, shows only what changed.
    Public Shared Function TcPreview(store As SettingsStore, ByRef settings As TcSettings,
                                     Optional fullPreview As Boolean = False,
                                     Optional columnRegistry As ColumnProviderRegistry = Nothing,
                                     Optional barSet As TcBarSet = Nothing) As List(Of String)
        settings = Nothing
        Dim main = TcMainFile(store)
        If main Is Nothing Then Return New List(Of String) From {CommanderText.T("adv.tc.notFound")}
        Dim problem As String = Nothing
        settings = TcReader.Read(main, ActionRegistry.Create(), problem, columnRegistry, ColumnViewStore.Load(store.SharedPart))
        If settings Is Nothing Then Return New List(Of String) From {problem}
        Dim sel = ImportSelection(store)
        If Not fullPreview AndAlso sel.AllCoreSelected AndAlso barSet Is Nothing Then
            Dim snap = TcTakeover.LoadSnapshot(store)
            If snap IsNot Nothing Then Return TcTakeover.DiffPreviewLines(settings, snap)
        End If
        Return TcTakeover.PreviewLines(settings, sel, Nothing, barSet)
    End Function

    ' Takes over into the store for a window slot. Nothing on success, else the reason.
    Public Shared Function TakeOver(store As SettingsStore, slot As Integer,
                                    Optional columnRegistry As ColumnProviderRegistry = Nothing,
                                    Optional selection As TcImportSelection = Nothing) As String
        Dim s As TcSettings = Nothing
        Dim lines = TcPreview(store, s, False, columnRegistry)
        If s Is Nothing Then Return lines(0)
        Return TcTakeover.Apply(store, s, slot, If(selection, ImportSelection(store)))
    End Function

    ' Preview of Total Commander's bars and user commands (FILEDO-0438).
    Public Shared Function TcBarsPreview(window As CommanderWindow, ByRef read As TcBarSet) As List(Of String)
        read = Nothing
        Dim main = TcMainFile(window.Store)
        If main Is Nothing Then Return New List(Of String) From {CommanderText.T("adv.tc.notFound")}
        Dim problem As String = Nothing
        read = TcBarReader.Read(main, problem, window.InstalledExeMap())
        If read Is Nothing Then Return New List(Of String) From {problem}
        Return read.PreviewLines()
    End Function

    ' Takes in Total Commander's bars and user commands with swaps; Nothing on success, else the reason.
    Public Shared Function TakeInTcBars(window As CommanderWindow) As String
        Dim read As TcBarSet = Nothing
        Dim lines = TcBarsPreview(window, read)
        If read Is Nothing Then
            window.Log.Add(New ActivityEvent() With {.Name = "failed", .Operation = "tc-bars-import", .ErrorText = lines(0)})
            Return lines(0)
        End If
        Dim problem = TcBarTakeIn.Apply(window.BarSet, read, undoFileName:=AdvancedBarsUndoFile)
        If problem Is Nothing Then
            window.LoadBars()
            window.Log.Add(New ActivityEvent() With {.Name = "action", .Operation = "tc-bars-import", .Folder = read.MainFile, .Items = read.Buttons, .Result = "ok"})
        Else
            window.Log.Add(New ActivityEvent() With {.Name = "failed", .Operation = "tc-bars-import", .Folder = read.MainFile, .Items = read.Buttons, .ErrorText = problem})
        End If
        Return problem
    End Function

    Public Shared Function UndoTcBars(window As CommanderWindow) As Boolean
        If window.BarSet Is Nothing OrElse Not TcBarTakeIn.Undo(window.BarSet, AdvancedBarsUndoFile) Then Return False
        window.LoadBars()
        Return True
    End Function

    Public Shared Function BuildTotalCommander(context As SettingsContext) As SettingsPage
        Dim store = context.Host.Store
        Dim source As New SettingGroup("tc-source", CommanderText.T("grp.adv.tcSource")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("tc-found", CommanderText.T("row.adv.tcFound")) With {
                    .HelpAnchor = "tc-found",
                    .IsData = True,
                    .LtrValue = True,
                    .Value = Function() If(TcMainFile(store), CommanderText.T("adv.tc.notFound"))
                },
                New ChoiceSetting("tc-session", CommanderText.T("row.adv.tcSession")) With {
                    .Description = CommanderText.T("row.adv.tcSession.hint"),
                    .Keywords = SettingsTexts.Words("kw.tc"),
                    .HelpAnchor = "tc-session",
                    .Choices = Function() New ChoiceItem() {New ChoiceItem("", CommanderText.T("adv.tc.sessionAuto"))}.Concat(SessionChoices(store).Skip(1)).ToArray(),
                    .Read = Function() CurrentSessionChoice(store),
                    .Write = Sub(v)
                                 store.PcPart.SetString(PointedTcSetting, If(String.IsNullOrWhiteSpace(v), Nothing, v.Trim()))
                                 store.PcPart.Save()
                             End Sub,
                    .DefaultValue = Function() ""
                },
                New PathSetting("tc-folder", CommanderText.T("row.adv.tcFolder")) With {
                    .Description = CommanderText.T("row.adv.tcFolder.hint"),
                    .Keywords = SettingsTexts.Words("kw.tc"),
                    .HelpAnchor = "tc-folder",
                    .PathKind = PathKind.Folder,
                    .Key = PointedTcSetting,
                    .Read = Function() PointedTc(store),
                    .Write = Sub(v)
                                 store.PcPart.SetString(PointedTcSetting, If(String.IsNullOrWhiteSpace(v), Nothing, v.Trim()))
                                 store.PcPart.Save()
                             End Sub,
                    .DefaultValue = Function() ""
                },
                New ActionSetting("tc-browse-ini", CommanderText.T("row.adv.tcBrowseIni")) With {
                    .Keywords = SettingsTexts.Words("kw.tc"),
                    .HelpAnchor = "tc-browse-ini",
                    .Commands = {
                        New KitCommand("tc-browse-ini", CommanderText.T("row.adv.tcBrowseIni"),
                                       Function(ctx)
                                           Dim picked = PickIniFile()
                                           If Not String.IsNullOrWhiteSpace(picked) Then
                                               store.PcPart.SetString(PointedTcSetting, picked.Trim())
                                               store.PcPart.Save()
                                           End If
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function) With {.Glyph = "action.open"}
                    }
                },
                New ActionSetting("tc-read-again", CommanderText.T("row.adv.tcRead")) With {
                    .HelpAnchor = "tc-read-again",
                    .Commands = {
                        New KitCommand("tc-read-again", CommanderText.T("row.adv.tcRead"),
                                       Function(ctx)
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function) With {.Glyph = "app.refresh", .HideCaption = True}
                    }
                }
            }
        }
        Dim preview As New SettingGroup("tc-takeover", CommanderText.T("grp.adv.tcTakeover")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("tc-cat-bars", CommanderText.T("row.adv.tcCatBars")) With {
                    .Keywords = SettingsTexts.Words("kw.tc", "kw.bars"),
                    .HelpAnchor = "tc-cat-bars",
                    .Read = Function() ImportSelection(store).BarsAndPrograms,
                    .Write = Sub(v) ImportSelection(store).BarsAndPrograms = v,
                    .DefaultValue = Function() True
                },
                New BoolSetting("tc-cat-tabs", CommanderText.T("row.adv.tcCatTabs")) With {
                    .Keywords = SettingsTexts.Words("kw.tc"),
                    .HelpAnchor = "tc-cat-tabs",
                    .Read = Function() ImportSelection(store).TabsAndWorkspaces,
                    .Write = Sub(v) ImportSelection(store).TabsAndWorkspaces = v,
                    .DefaultValue = Function() True
                },
                New BoolSetting("tc-cat-hotlist", CommanderText.T("row.adv.tcCatHotlist")) With {
                    .Keywords = SettingsTexts.Words("kw.tc"),
                    .HelpAnchor = "tc-cat-hotlist",
                    .Read = Function() ImportSelection(store).Hotlist,
                    .Write = Sub(v) ImportSelection(store).Hotlist = v,
                    .DefaultValue = Function() True
                },
                New BoolSetting("tc-cat-keys", CommanderText.T("row.adv.tcCatKeys")) With {
                    .Keywords = SettingsTexts.Words("kw.tc"),
                    .HelpAnchor = "tc-cat-keys",
                    .Read = Function() ImportSelection(store).Keys,
                    .Write = Sub(v) ImportSelection(store).Keys = v,
                    .DefaultValue = Function() True
                },
                New BoolSetting("tc-cat-colours", CommanderText.T("row.adv.tcCatColours")) With {
                    .Keywords = SettingsTexts.Words("kw.tc"),
                    .HelpAnchor = "tc-cat-colours",
                    .Read = Function() ImportSelection(store).ColoursAndLayout,
                    .Write = Sub(v) ImportSelection(store).ColoursAndLayout = v,
                    .DefaultValue = Function() True
                },
                New BoolSetting("tc-full-preview", CommanderText.T("row.adv.tcFullPreview")) With {
                    .Description = CommanderText.T("row.adv.tcFullPreview.hint"),
                    .Keywords = SettingsTexts.Words("kw.tc"),
                    .HelpAnchor = "tc-full-preview",
                    .VisibleWhen = Function() TcTakeover.HasSnapshot(store),
                    .Read = Function() FullPreviewShown(store),
                    .Write = Sub(v) SetFullPreviewShown(store, v),
                    .DefaultValue = Function() False
                },
                New InfoSetting("tc-preview", CommanderText.T("row.adv.tcPreview")) With {
                    .HelpAnchor = "tc-preview",
                    .Value = Function()
                                 Dim w = context.Window.Invoke()
                                 Dim barSet As TcBarSet = Nothing
                                 If ImportSelection(store).BarsAndPrograms AndAlso w IsNot Nothing Then
                                     TcBarsPreview(w, barSet)
                                 End If
                                 Dim s As TcSettings = Nothing
                                 Return String.Join(Environment.NewLine, TcPreview(store, s, FullPreviewShown(store), w?.ColumnRegistry, barSet))
                             End Function
                },
                New ActionSetting("tc-take-over", CommanderText.T("row.adv.tcTake")) With {
                    .Description = CommanderText.T("row.adv.tcTake.hint"),
                    .Keywords = SettingsTexts.Words("kw.tc"),
                    .HelpAnchor = "tc-take-over",
                    .Commands = {
                        New KitCommand("tc-take-over", CommanderText.T("row.adv.tcTake"),
                                       Function(ctx)
                                           Dim w = context.Window.Invoke()
                                           Dim sel = ImportSelection(store)
                                           w.SavePanels()
                                           Dim problem As String = Nothing
                                           If sel.AnyCoreSelected Then
                                               problem = TakeOver(store, If(w.Slot Is Nothing, 0, w.Slot.Number), w.ColumnRegistry, sel)
                                           End If
                                           If problem Is Nothing Then
                                               If sel.AnyCoreSelected Then
                                                   w.Log.Add(New ActivityEvent() With {.Name = "action", .Operation = "tc-takeover", .Folder = If(TcMainFile(store), ""), .Result = "ok"})
                                                   SetFullPreviewShown(store, False)
                                               End If
                                               Dim barProblem As String = Nothing
                                               If sel.BarsAndPrograms Then
                                                   barProblem = TakeInTcBars(w)
                                                   If barProblem IsNot Nothing Then ctx.Session?.Notify(barProblem, Tone.Warning)
                                               End If
                                               If sel.AnyCoreSelected OrElse barProblem Is Nothing Then w.ReloadFromStore()
                                           Else
                                               w.Log.Add(New ActivityEvent() With {.Name = "failed", .Operation = "tc-takeover", .Folder = If(TcMainFile(store), ""), .ErrorText = problem})
                                               ctx.Session?.Notify(problem, Tone.Warning)
                                           End If
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function) With {.CanRun = Function(ctx) TcMainFile(store) IsNot Nothing AndAlso ImportSelection(store).AnySelected}
                    }
                },
                New ActionSetting("tc-undo", CommanderText.T("row.adv.tcUndo")) With {
                    .Description = CommanderText.T("row.adv.tcUndo.hint"),
                    .HelpAnchor = "tc-undo",
                    .Commands = {
                        New KitCommand("tc-undo", CommanderText.T("row.adv.tcUndo"),
                                       Function(ctx)
                                           If TcTakeover.Undo(store) Then
                                               SetFullPreviewShown(store, False)
                                               context.Window.Invoke().ReloadFromStore()
                                           End If
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function) With {.CanRun = Function(ctx) TcTakeover.CanUndo(store)}
                    }
                }
            }
        }
        Dim sideBySide As New SettingGroup("tc-side-by-side", CommanderText.T("grp.adv.tcSideBySide")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("tc-open-in-tc", CommanderText.T("row.adv.tcOpenInTc")) With {
                    .Description = CommanderText.T("row.adv.tcOpenInTc.hint"),
                    .Keywords = SettingsTexts.Words("kw.tc"),
                    .HelpAnchor = "tc-open-in-tc",
                    .Key = OpenInTcSetting,
                    .EnabledWhen = Function() TotalCommanderExe(store) IsNot Nothing,
                    .DisabledReason = Function() If(TotalCommanderExe(store) Is Nothing, CommanderText.T("adv.tc.exeNotFound"), Nothing),
                    .Read = Function() OpenInTotalCommanderEnabled(store),
                    .Write = Sub(v) SetOpenInTotalCommanderEnabled(store, v),
                    .DefaultValue = Function() False
                }
            }
        }
        Dim barsGroup As New SettingGroup("tc-bars", CommanderText.T("grp.adv.tcBars")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("tc-bars-preview", CommanderText.T("row.adv.tcBarsPreview")) With {
                    .Keywords = SettingsTexts.Words("kw.tc", "kw.bars", "kw.ucmd"),
                    .HelpAnchor = "tc-bars-preview",
                    .Value = Function()
                                 Dim read As TcBarSet = Nothing
                                 Return String.Join(Environment.NewLine, TcBarsPreview(context.Window.Invoke(), read))
                             End Function
                },
                New ActionSetting("tc-bars-take", CommanderText.T("row.adv.tcBarsTake")) With {
                    .Description = CommanderText.T("row.adv.tcBarsTake.hint"),
                    .Keywords = SettingsTexts.Words("kw.tc", "kw.bars", "kw.ucmd"),
                    .HelpAnchor = "tc-bars-take",
                    .Commands = {
                        New KitCommand("tc-bars-take", CommanderText.T("row.adv.tcBarsTake"),
                                       Function(ctx)
                                           Dim problem = TakeInTcBars(context.Window.Invoke())
                                           If problem IsNot Nothing Then ctx.Session?.Notify(problem, Tone.Warning)
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function) With {.CanRun = Function(ctx) TcMainFile(store) IsNot Nothing}
                    }
                },
                New ActionSetting("tc-bars-undo", CommanderText.T("row.adv.tcBarsUndo")) With {
                    .Description = CommanderText.T("row.adv.tcBarsUndo.hint"),
                    .Keywords = SettingsTexts.Words("kw.tc", "kw.bars", "kw.ucmd"),
                    .HelpAnchor = "tc-bars-undo",
                    .Commands = {
                        New KitCommand("tc-bars-undo", CommanderText.T("row.adv.tcBarsUndo"),
                                       Function(ctx)
                                           UndoTcBars(context.Window.Invoke())
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function) With {.CanRun = Function(ctx)
                                                                         Dim barSet = context.Window.Invoke().BarSet
                                                                         Return barSet IsNot Nothing AndAlso TcBarTakeIn.CanUndo(barSet, AdvancedBarsUndoFile)
                                                                     End Function}
                    }
                }
            }
        }
        Return New SettingsPage With {.Groups = {source, preview, sideBySide, barsGroup}}
    End Function

    Private Shared Sub WriteShared(context As SettingsContext, name As String, value As String)
        Dim sh = context.Host.Store.SharedPart
        If sh.GetString(name) = value Then Return
        sh.SetString(name, value)
        sh.Save()
    End Sub

End Class
