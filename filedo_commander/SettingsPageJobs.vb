Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Nodes
Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' The stored choices of the pages Jobs and queues and History and undo and of the row "what Enter does in
' the F5 and F6 dialog" (FILEDO-0421). Queue names hold letters, digits, spaces, "-" and "_" only, so a
' list of them is "name|name" and the rules are "name=word|name=word".
Public Module JobSettings

    Public Const DiskLinesSetting As String = "jobs.diskLines"
    ' FILEDO-1642: the progress window opens by itself for a copy or move started with Start.
    Public Const ProgressWindowSetting As String = "jobs.progressWindow"
    Public Const EnterSetting As String = "jobs.enter"
    Public Const QueueRulesSetting As String = "jobs.queueRules"
    Public Const QueueHeldSetting As String = "jobs.queueHeld"
    Public Const UndoAllSetting As String = "jobs.undoListAll"
    ' When Commander closes with its jobs running or waiting (FILEDO-0422): "ask" (the default) or "stop".
    Public Const OnCloseSetting As String = "jobs.onClose"
    Public ReadOnly OnCloseWords As String() = {"ask", "stop"}

    ' On unless the person switched it off.
    Public Function ProgressWindowIn(store As SettingsStore) As Boolean
        Return store.SharedPart.GetFlag(ProgressWindowSetting, True)
    End Function

    Public Function OnCloseOf(word As String) As String
        Return If(String.Equals(word, "stop", StringComparison.OrdinalIgnoreCase), "stop", "ask")
    End Function

    ' FileDO's own bounds and default of the history length (cli-settings.json, "historyLimit").
    Public Const HistoryDefault As Integer = 1000
    Public Const HistoryMin As Integer = 10
    Public Const HistoryMax As Integer = 100000
    Private Const HistoryKey As String = "historyLimit"

    Public ReadOnly RuleWords As String() = {"keep", "replace", "newer", "rename"}

    Public Function EnterOf(word As String) As JobPlace
        Select Case If(word, "").ToLowerInvariant()
            Case "background" : Return JobPlace.Background
            Case "queue" : Return JobPlace.Queue
            Case Else : Return JobPlace.Start
        End Select
    End Function

    Public Function EnterWord(place As JobPlace) As String
        Select Case place
            Case JobPlace.Background : Return "background"
            Case JobPlace.Queue : Return "queue"
            Case Else : Return "start"
        End Select
    End Function

    Public Function HeldQueues(saved As String) As List(Of String)
        Return If(saved, "").Split({"|"c}, StringSplitOptions.RemoveEmptyEntries).ToList()
    End Function

    Public Function QueueRules(saved As String) As Dictionary(Of String, String)
        Dim map As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        For Each pair In HeldQueues(saved)
            Dim at = pair.IndexOf("="c)
            If at <= 0 Then Continue For
            Dim word = pair.Substring(at + 1)
            If RuleWords.Contains(word) Then map(pair.Substring(0, at)) = word
        Next
        Return map
    End Function

    ' FileDO's settings file in its state folder, the folder the run cards are in.
    Public Function HistoryFile() As String
        Return Path.Combine(Path.GetDirectoryName(JobFeed.DefaultCardsDir()), "cli-settings.json")
    End Function

    ' What the engine reads: the saved number within its bounds, else 1,000.
    Public Function ReadHistoryLimit() As Integer
        Try
            Dim root = TryCast(JsonNode.Parse(File.ReadAllText(HistoryFile(), Encoding.UTF8)), JsonObject)
            Dim node As JsonNode = Nothing
            If root Is Nothing OrElse Not root.TryGetPropertyValue(HistoryKey, node) OrElse node Is Nothing Then Return HistoryDefault
            Dim n = node.GetValue(Of Integer)()
            Return If(n <= 0, HistoryDefault, Math.Clamp(n, HistoryMin, HistoryMax))
        Catch
            Return HistoryDefault
        End Try
    End Function

    ' Keeps the file's other keys; a file that is not a JSON object is left as it is (False).
    Public Function WriteHistoryLimit(value As Integer) As Boolean
        Try
            Dim target = HistoryFile()
            Dim root As JsonObject = New JsonObject()
            If File.Exists(target) Then
                root = TryCast(JsonNode.Parse(File.ReadAllText(target, Encoding.UTF8)), JsonObject)
                If root Is Nothing Then Return False
            End If
            root(HistoryKey) = JsonValue.Create(Math.Clamp(value, HistoryMin, HistoryMax))
            SettingsStore.WriteAtomic(target, New UTF8Encoding(False).GetBytes(
                root.ToJsonString(New JsonSerializerOptions With {.WriteIndented = True}) & vbLf))
            Return True
        Catch ex As Exception
            CommanderAppData.LogSaveFailure("SettingsPageJobs", HistoryFile(), ex)
            Return False
        End Try
    End Function

End Module

' What the window reads and writes of those choices.
Partial Public NotInheritable Class CommanderWindow

    Friend Function SavedEnter() As JobPlace
        Return JobSettings.EnterOf(_store.SharedPart.GetString(JobSettings.EnterSetting))
    End Function

    Friend Function DiskLinesOn() As Boolean
        Return _store.SharedPart.GetFlag(JobSettings.DiskLinesSetting, True)
    End Function

    Friend Function ProgressWindowOn() As Boolean
        Return JobSettings.ProgressWindowIn(_store)
    End Function

    Friend Function SavedOnClose() As String
        Return JobSettings.OnCloseOf(_store.SharedPart.GetString(JobSettings.OnCloseSetting))
    End Function

    ' The notice and the sound of a background or queued job's end are FileDO's own values (the tray's job host plays
    ' them, also after Commander has closed), shared by both programs through SharedPrefs.
    Friend Sub SetFinishNotice(value As Boolean)
        If Not SharedPrefs.SetFinishNotice(value) Then ShowNote(ActiveHost, TT("row.close.unwritten"))
    End Sub

    Friend Sub SetFinishSound(value As Boolean)
        If Not SharedPrefs.SetFinishSound(value) Then ShowNote(ActiveHost, TT("row.close.unwritten"))
    End Sub

    ' Continue waiting jobs after I log in (FILEDO-0423): FileDO's own value, read by the tray when it starts. The
    ' desktop build also gets the tray's startup entry (SharedPrefs); the Store build cannot write one, so Windows'
    ' own Startup page opens for the owner to switch FileDO on there.
    Friend Sub SetContinueAfterLogon(value As Boolean)
        Dim packaged = CommanderPlace.IsStoreBuild()
        If Not SharedPrefs.SetContinueAfterLogon(value, FindFileDo(), packaged) Then
            ShowNote(ActiveHost, TT("row.close.unwritten"))
            Return
        End If
        If value AndAlso packaged AndAlso SharedPrefs.ValuesForTest Is Nothing Then
            ShowNote(ActiveHost, TT("row.close.logon.store"))
            Try
                Dim settingsPage = Process.Start(New ProcessStartInfo("ms-settings:startupapps") With {.UseShellExecute = True})
                settingsPage?.Dispose()
            Catch
            End Try
        End If
    End Sub

    Friend Function UndoListShowsAll() As Boolean
        Return _store.SharedPart.GetFlag(JobSettings.UndoAllSetting, False)
    End Function

    ' A queue's own fixed clash rule as FileDO's word; "" when it has none.
    Friend Function QueueRule(name As String) As String
        Dim word As String = Nothing
        Return If(JobSettings.QueueRules(_store.SharedPart.GetString(JobSettings.QueueRulesSetting)).TryGetValue(If(name, ""), word), word, "")
    End Function

    Friend Sub SetQueueRule(name As String, word As String)
        Dim map = JobSettings.QueueRules(_store.SharedPart.GetString(JobSettings.QueueRulesSetting))
        If JobSettings.RuleWords.Contains(word) Then map(name) = word Else map.Remove(name)
        SetOperationText(JobSettings.QueueRulesSetting, String.Join("|", map.Select(Function(p) p.Key & "=" & p.Value)))
    End Sub

    Friend Function QueueStoredHeld(name As String) As Boolean
        Return JobSettings.HeldQueues(_store.SharedPart.GetString(JobSettings.QueueHeldSetting)).Contains(If(name, ""), StringComparer.OrdinalIgnoreCase)
    End Function

    Friend Sub StoreQueueHeld(name As String, held As Boolean)
        If held = QueueStoredHeld(name) Then Return
        Dim list = JobSettings.HeldQueues(_store.SharedPart.GetString(JobSettings.QueueHeldSetting))
        list.RemoveAll(Function(n) String.Equals(n, name, StringComparison.OrdinalIgnoreCase))
        If held Then list.Add(name)
        SetOperationText(JobSettings.QueueHeldSetting, String.Join("|", list))
    End Sub

    ' The queues the page has rows for: the ones used, the starters, and any that carry a rule or a hold.
    Friend Function SettingQueueNames() As List(Of String)
        Dim used = UsedQueues()
        used.AddRange(JobSettings.QueueRules(_store.SharedPart.GetString(JobSettings.QueueRulesSetting)).Keys)
        used.AddRange(JobSettings.HeldQueues(_store.SharedPart.GetString(JobSettings.QueueHeldSetting)))
        Return JobPlanner.QueueNames(used)
    End Function

    Friend Sub AddQueue(name As String)
        If Not JobPlanner.ValidQueueName(name) Then Return
        SetOperationText(JobPlanner.QueuesSetting, String.Join("|", JobPlanner.Remember(UsedQueues(), name)))
    End Sub

    Friend Sub SetHistoryLimit(value As Integer)
        If Not JobSettings.WriteHistoryLimit(value) Then ShowNote(ActiveHost, TT("row.history.unwritten"))
    End Sub

End Class

' The two pages; every row writes at once and has its default.
Public NotInheritable Class SettingsPageJobs

    Public Shared Function BuildJobsQueues(context As SettingsContext) As SettingsPage
        Dim groups As New List(Of SettingGroup) From {
            Group("jobs-lines", CommanderText.T("grp.jobs.lines"),
                New BoolSetting("disk-lines", CommanderText.T("row.jobs.diskLines")) With {
                    .Description = CommanderText.T("row.jobs.diskLines.hint"),
                    .HelpAnchor = "disk-lines",
                    .Keywords = SettingsTexts.Words("kw.jobs"),
                    .Key = JobSettings.DiskLinesSetting,
                    .Read = Function() context.Window.Invoke().DiskLinesOn(),
                    .Write = Sub(v) context.Window.Invoke().SetOperationFlag(JobSettings.DiskLinesSetting, v),
                    .DefaultValue = Function() True
                }),
            Group("jobs-progress", CommanderText.T("grp.jobs.progress"),
                New BoolSetting("progress-window", CommanderText.T("row.jobs.progressWindow")) With {
                    .Description = CommanderText.T("row.jobs.progressWindow.hint"),
                    .HelpAnchor = "progress-window",
                    .Keywords = SettingsTexts.Words("kw.jobs"),
                    .Key = JobSettings.ProgressWindowSetting,
                    .Read = Function() context.Window.Invoke().ProgressWindowOn(),
                    .Write = Sub(v) context.Window.Invoke().SetOperationFlag(JobSettings.ProgressWindowSetting, v),
                    .DefaultValue = Function() True
                }),
            Group("jobs-clashes", CommanderText.T("grp.jobs.clashes"),
                New ChoiceSetting("clash-way", CommanderText.T("row.jobs.clashWay")) With {
                    .Description = CommanderText.T("row.jobs.clashWay.hint"),
                    .HelpAnchor = "clash-way",
                    .Keywords = SettingsTexts.Words("kw.jobs"),
                    .Key = ClashPlanner.WaySetting,
                    .Choices = Function() {ClashWay.AtEnd, ClashWay.CheckFirst, ClashWay.FixedRule}.
                        Select(Function(w) New ChoiceItem(ClashPlanner.WayWord(w), CommanderText.T("jobs.clashWay." & ClashPlanner.WayWord(w)))).ToArray(),
                    .Read = Function() ClashPlanner.WayWord(context.Window.Invoke().SavedClashWay()),
                    .Write = Sub(v) context.Window.Invoke().SetOperationText(ClashPlanner.WaySetting, v),
                    .DefaultValue = Function() ClashPlanner.WayWord(ClashWay.AtEnd)
                },
                New ChoiceSetting("clash-rule", CommanderText.T("row.jobs.clashRule")) With {
                    .Description = CommanderText.T("row.jobs.clashRule.hint"),
                    .HelpAnchor = "clash-rule",
                    .Keywords = SettingsTexts.Words("kw.jobs"),
                    .Key = ClashPlanner.RuleSetting,
                    .Choices = Function() RuleChoices(),
                    .Read = Function() ClashPlanner.ConflictWord(context.Window.Invoke().SavedClashRule()),
                    .Write = Sub(v) context.Window.Invoke().SetOperationText(ClashPlanner.RuleSetting, v),
                    .DefaultValue = Function() ClashPlanner.ConflictWord(ClashDecision.Skip)
                })}
        For Each name In context.Window.Invoke().SettingQueueNames()
            groups.Add(QueueGroup(context, name))
        Next
        groups.Add(Group("jobs-add-queue", CommanderText.T("grp.jobs.queues"),
            New ActionSetting("queue-add", CommanderText.T("row.jobs.addQueue")) With {
                .Description = CommanderText.T("row.jobs.addQueue.hint"),
                .HelpAnchor = "queue-add",
                .Keywords = SettingsTexts.Words("kw.jobs"),
                .Commands = {
                    New KitCommand("jobs-add-queue", CommanderText.T("row.jobs.addQueue"),
                                   Function(ctx)
                                       Dim w = context.Window.Invoke()
                                       Dim owner As Window = CommanderSettings.Current
                                       Dim name = QueuePrompt.Ask(If(owner, w), New List(Of String)(), w.LanguageCode, AddressOf w.Role)
                                       If name Is Nothing Then Return Task.CompletedTask
                                       w.AddQueue(name)
                                       Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                   End Function)
                }
            }))
        Return New SettingsPage With {.Groups = groups.ToArray()}
    End Function

    Public Shared Function BuildHistoryUndo(context As SettingsContext) As SettingsPage
        Return New SettingsPage With {.Groups = {
            Group("history-length", CommanderText.T("grp.history.history"),
                New NumberSetting("history-lines", CommanderText.T("row.history.lines")) With {
                    .Description = CommanderText.T("row.history.lines.hint"),
                    .HelpAnchor = "history-lines",
                    .Keywords = SettingsTexts.Words("kw.history"),
                    .Key = "historyLimit",
                    .Minimum = JobSettings.HistoryMin,
                    .Maximum = JobSettings.HistoryMax,
                    .Increment = 100,
                    .Read = Function() JobSettings.ReadHistoryLimit(),
                    .Write = Sub(v) context.Window.Invoke().SetHistoryLimit(v),
                    .DefaultValue = Function() JobSettings.HistoryDefault
                }),
            Group("history-undo", CommanderText.T("grp.history.undo"),
                New BoolSetting("undo-all", CommanderText.T("row.history.undoAll")) With {
                    .Description = CommanderText.T("row.history.undoAll.hint"),
                    .HelpAnchor = "undo-all",
                    .Keywords = SettingsTexts.Words("kw.history"),
                    .Key = JobSettings.UndoAllSetting,
                    .Read = Function() context.Window.Invoke().UndoListShowsAll(),
                    .Write = Sub(v) context.Window.Invoke().SetOperationFlag(JobSettings.UndoAllSetting, v),
                    .DefaultValue = Function() False
                }),
            Group("history-statistics", CommanderText.T("grp.history.statistics"),
                New ActionSetting("statistics-open", CommanderText.T("act.tool.statistics")) With {
                    .HelpAnchor = "statistics-open",
                    .Keywords = SettingsTexts.Words("kw.history"),
                    .Commands = {
                        New KitCommand("statistics-open-run", CommanderText.T("act.tool.statistics"),
                                       Function(ctx)
                                           context.Window.Invoke().ShowStatistics(System.Windows.Application.Current?.Windows.OfType(Of System.Windows.Window)().FirstOrDefault(Function(x) x.IsActive))
                                           Return Task.CompletedTask
                                       End Function)
                    }
                })}}
    End Function

    ' When Commander closes (FILEDO-0422): what closing does with Commander's jobs that run or wait, and the notice and
    ' sound of a background or queued job's end.
    Public Shared Function BuildWhenCloses(context As SettingsContext) As SettingsPage
        Return New SettingsPage With {.Groups = {
            Group("close-jobs", CommanderText.T("grp.close.jobs"),
                New ChoiceSetting("on-close", CommanderText.T("row.close.jobs")) With {
                    .Description = CommanderText.T("row.close.jobs.hint"),
                    .HelpAnchor = "on-close",
                    .Keywords = SettingsTexts.Words("kw.close"),
                    .Key = JobSettings.OnCloseSetting,
                    .Choices = Function() JobSettings.OnCloseWords.Select(Function(w) New ChoiceItem(w, CommanderText.T("close." & w))).ToArray(),
                    .Read = Function() context.Window.Invoke().SavedOnClose(),
                    .Write = Sub(v) context.Window.Invoke().SetOperationText(JobSettings.OnCloseSetting, JobSettings.OnCloseOf(v)),
                    .DefaultValue = Function() "ask"
                },
                New BoolSetting("logon-jobs", CommanderText.T("row.close.logon")) With {
                    .Description = CommanderText.T("row.close.logon.hint") &
                                   If(CommanderPlace.IsStoreBuild(), " " & CommanderText.T("row.close.logon.store"), ""),
                    .HelpAnchor = "logon-jobs",
                    .Keywords = SettingsTexts.Words("kw.close"),
                    .Read = Function() SharedPrefs.ContinueAfterLogon(),
                    .Write = Sub(v) context.Window.Invoke().SetContinueAfterLogon(v),
                    .DefaultValue = Function() False
                }),
            Group("close-end", CommanderText.T("grp.close.end"),
                New BoolSetting("end-notice", CommanderText.T("row.close.notice")) With {
                    .Description = CommanderText.T("row.close.notice.hint"),
                    .HelpAnchor = "end-notice",
                    .Keywords = SettingsTexts.Words("kw.close"),
                    .Read = Function() SharedPrefs.FinishNotice(),
                    .Write = Sub(v) context.Window.Invoke().SetFinishNotice(v),
                    .DefaultValue = Function() True
                },
                New BoolSetting("end-sound", CommanderText.T("row.close.sound")) With {
                    .Description = CommanderText.T("row.close.sound.hint"),
                    .HelpAnchor = "end-sound",
                    .Keywords = SettingsTexts.Words("kw.close"),
                    .Read = Function() SharedPrefs.FinishSound(),
                    .Write = Sub(v) context.Window.Invoke().SetFinishSound(v),
                    .DefaultValue = Function() False
                })}}
    End Function

    ' The id part of a queue's rows: stable for the name, without spaces.
    Friend Shared Function QueueRowKey(name As String) As String
        Return name.ToLowerInvariant().Replace(" "c, "."c)
    End Function

    Private Shared Function QueueGroup(context As SettingsContext, name As String) As SettingGroup
        Dim key = QueueRowKey(name)
        Return Group("queue-" & key, name,
            New ChoiceSetting("queue-rule-" & key, Named("row.jobs.queueRule", name)) With {
                .HelpAnchor = "queue-rule",
                .Keywords = SettingsTexts.Words("kw.jobs"),
                .Choices = Function() {New ChoiceItem("", CommanderText.T("jobs.queueRule.none"))}.Concat(RuleChoices()).ToArray(),
                .Read = Function() context.Window.Invoke().QueueRule(name),
                .Write = Sub(v) context.Window.Invoke().SetQueueRule(name, v),
                .DefaultValue = Function() ""
            },
            New BoolSetting("queue-hold-" & key, Named("row.jobs.queueHold", name)) With {
                .Description = CommanderText.T("row.jobs.queueHold.hint"),
                .HelpAnchor = "queue-hold",
                .Keywords = SettingsTexts.Words("kw.jobs"),
                .Read = Function() context.Window.Invoke().QueueStoredHeld(name),
                .Write = Sub(v)
                             Dim w = context.Window.Invoke()
                             If v <> w.QueueStoredHeld(name) Then w.HoldQueue(name, v)
                         End Sub,
                .DefaultValue = Function() False
            })
    End Function

    Private Shared Function RuleChoices() As ChoiceItem()
        Return JobSettings.RuleWords.Select(Function(w) New ChoiceItem(w, CommanderText.T("clash." & w))).ToArray()
    End Function

    Private Shared Function Named(key As String, name As String) As String
        Return String.Format(CultureInfo.CurrentCulture, CommanderText.T(key), name)
    End Function

    Private Shared Function Group(id As String, caption As String, ParamArray rows As SettingBase()) As SettingGroup
        Return New SettingGroup(id, caption) With {.InitiallyOpen = True, .Flow = GroupFlow.OneColumn, .Rows = rows}
    End Function

End Class
