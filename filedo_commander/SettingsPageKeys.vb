Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Net
Imports System.Text
Imports System.Threading
Imports System.Windows.Interop
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' One row of the key map: an action, its area and the keys that run it now.
Public NotInheritable Class KeyPageRow
    Public Property ActionId As String
    Public Property Name As String
    Public Property Area As String
    Public Property Keys As String
    Public Property Changed As Boolean
    ' A key of the action comes from the owner's Total Commander.
    Public Property Mine As Boolean
End Class

' The Keys page of the Settings window (FILEDO-0468): the key map as a list (filter box, area facet),
' Change / Add a key / Clear / Reset per action, each applied at once. A new key is pressed into the
' kit's key-capture row, which says why a key is refused; a key another action owns names it and is
' swapped only on a yes. Above the list: the printable key map and the Total Commander keys.
Public NotInheritable Class SettingsPageKeys

    Public Const HelpAnchor As String = "key-map"
    ' The area facet's first choice (the kit selects the first one).
    Public Const AllAreas As String = "all"
    Public Shared ReadOnly Areas As String() = {"panels", "files", "viewer", "window"}

    ' Self-test seams: the swap question, and opening the printable page.
    Friend Shared Property ConfirmSwapOverride As Func(Of String, Boolean)
    Friend Shared Property OpenFileOverride As Action(Of String)

    ' The last Total Commander read of this run (empty: nothing read yet).
    Private Shared _tcRead As List(Of String)

    Private Shared Function T(key As String) As String
        Return CommanderText.T(key)
    End Function

    ' ---- the rows ---------------------------------------------------------------------------------

    Public Shared Function AreaOf(actionId As String) As String
        Select Case actionId
            Case "file.view", "file.edit", "file.viewByName", "file.viewAlt", "file.editAlt"
                Return "viewer"
            Case "find.everything"
                Return "files"
        End Select
        Select Case actionId.Substring(0, Math.Max(0, actionId.IndexOf("."c)))
            Case "prog", "user"
                Return "viewer"
            Case "file", "files", "folder", "clip", "run", "arc", "tool", "devices", "drive"
                Return "files"
            Case "panel", "nav", "tab", "view", "mark", "filter", "sort", "show", "path"
                Return "panels"
        End Select
        Return "window"
    End Function

    ' Every action that can run, grouped by area; held actions are never listed.
    Public Shared Function Rows(window As CommanderWindow) As List(Of KeyPageRow)
        Dim map = window.Bindings
        Return window.Actions.All.Where(Function(a) a.CanRun AndAlso Not a.Hidden).
            Select(Function(a) New KeyPageRow With {
                .ActionId = a.Id,
                .Name = a.Name(),
                .Area = AreaOf(a.Id),
                .Keys = String.Join(", ", map.KeysFor(a.Id).Select(Function(c) c.Text)),
                .Changed = Not map.IsDefaultFor(a.Id),
                .Mine = map.KeysFor(a.Id).Any(Function(c) map.SourceOf(c) = "mine")}).
            OrderBy(Function(r) Array.IndexOf(Areas, r.Area)).ToList()
    End Function

    ' The state column: the user's own change first, else the mark of a Total Commander key.
    Friend Shared Function StateText(row As KeyPageRow) As String
        If row.Changed Then Return T("keys.state.changed")
        Return If(row.Mine, T("keys.state.mine"), "")
    End Function

    ' The keys of an action the user can change or clear (Windows' keys stay).
    Friend Shared Function OwnKeys(window As CommanderWindow, actionId As String) As List(Of String)
        Return window.Bindings.KeysFor(actionId).Select(Function(c) c.Text).Where(Function(c) Not KeyMap.IsFixedKey(c)).ToList()
    End Function

    ' ---- one change -------------------------------------------------------------------------------

    ' The pressed combination in the stored notation, or Nothing for a key with no name.
    Friend Shared Function FormatChord(pressed As Sza.UiKit.Model.KeyChord) As String
        Dim data = pressed.ToKeyData()
        Dim mods = ModifierKeys.None
        If (data And &H10000) <> 0 Then mods = mods Or ModifierKeys.Shift
        If (data And &H20000) <> 0 Then mods = mods Or ModifierKeys.Control
        If (data And &H40000) <> 0 Then mods = mods Or ModifierKeys.Alt
        If pressed.Windows Then mods = mods Or ModifierKeys.Windows
        Return Global.FileDOCommander.KeyChord.FromKey(KeyInterop.KeyFromVirtualKey(data And &HFFFF), mods)?.Text
    End Function

    ' Why a key is refused, in one line; Nothing when it may be given to the action.
    Friend Shared Function Refusal(window As CommanderWindow, actionId As String, chordText As String) As String
        Dim chord As Global.FileDOCommander.KeyChord = Nothing
        If Not Global.FileDOCommander.KeyChord.TryParse(chordText, chord) Then Return T("refuse.inert")
        Dim current = window.Bindings.Resolve(chord)
        If current IsNot Nothing AndAlso current.Id = actionId Then Return Nothing
        Dim reason = If(window.Bindings.DefaultActionId(chord.Text) = actionId, ChordRules.Refusal(chord), ChordRules.UserRefusal(chord))
        If reason IsNot Nothing Then Return T(reason)
        Return If(window.Bindings.SourceOf(chord) = "held", T("refuse.held"), Nothing)
    End Function

    ' The line under the capture box: the refusal, or the action that owns the key now.
    Friend Shared Function Hint(window As CommanderWindow, actionId As String, chordText As String) As String
        Dim refused = Refusal(window, actionId, chordText)
        If refused IsNot Nothing Then Return refused
        Dim current = window.Bindings.Resolve(Global.FileDOCommander.KeyChord.Parse(chordText))
        If current Is Nothing OrElse current.Id = actionId Then Return Nothing
        Return String.Format(T("refuse.taken"), current.Name())
    End Function

    ' Changes (oldKey Nothing: adds) a key and applies it at once. A taken key asks first.
    Friend Shared Function ApplyChange(window As CommanderWindow, actionId As String, oldKey As String, newKey As String) As AssignResult
        Dim map = window.Bindings
        Dim result = map.Change(actionId, oldKey, newKey)
        If result.Outcome = AssignOutcome.Taken Then
            Dim ownerName = window.Actions.Find(result.Owner).Name()
            Dim name = window.Actions.Find(actionId).Name()
            Dim swaps = oldKey IsNot Nothing AndAlso Not KeyMap.IsFixedKey(oldKey)
            Dim question = If(swaps, String.Format(T("keys.swap.question"), newKey, ownerName, name, oldKey),
                                     String.Format(T("keys.move.question"), newKey, ownerName, name))
            If Not ConfirmSwap(question, If(swaps, T("keys.swap"), T("keys.move"))) Then Return result
            result = map.Change(actionId, oldKey, newKey, True)
        End If
        If result.Outcome = AssignOutcome.Done Then window.KeysChanged()
        Return result
    End Function

    Friend Shared Sub ClearKey(window As CommanderWindow, actionId As String, chordText As String)
        window.Bindings.Release(chordText, actionId)
        window.KeysChanged()
    End Sub

    Friend Shared Sub ResetKeys(window As CommanderWindow, actionId As String)
        window.Bindings.Reset(actionId)
        window.KeysChanged()
    End Sub

    Private Shared Function SettingsHandle() As IntPtr
        Dim owner = CommanderSettings.Current
        Return If(owner Is Nothing, IntPtr.Zero, New WindowInteropHelper(owner).Handle)
    End Function

    Private Shared Function ConfirmSwap(question As String, yes As String) As Boolean
        If ConfirmSwapOverride IsNot Nothing Then Return ConfirmSwapOverride.Invoke(question)
        Dim spec As New QuestionDialog("keys-swap", T("page.keys"), question) With {
            .Answers = {
                New DialogAnswer("swap", yes, AnswerRole.Affirmative) With {.IsDefault = True},
                New DialogAnswer("keep", T("adv.cancel"), AnswerRole.Cancel)}
        }
        Return KitDialogs.Show(SettingsHandle(), spec).IsAffirmative
    End Function

    ' The dialog with the kit's key-capture row; with several keys it first asks which one.
    Friend Shared Function CaptureDialog(window As CommanderWindow, actionId As String, oldKeys As List(Of String),
                                         draft As DraftValues) As EditorDialog
        Dim rows As New List(Of SettingBase)()
        If oldKeys.Count > 1 Then rows.Add(WhichRow(oldKeys))
        rows.Add(New ShortcutSetting("chord", T("keys.dlg.new")) With {
            .Description = T("keys.dlg.new.hint"),
            .HelpAnchor = HelpAnchor,
            .Format = AddressOf FormatChord,
            .Check = Function(text) Hint(window, actionId, text),
            .Validate = Function(text) If(String.IsNullOrEmpty(text), Nothing, Refusal(window, actionId, text)),
            .Read = Function() "",
            .Write = Sub(v)
                     End Sub,
            .DefaultValue = Function() ""
        })
        ' The kit's key box keeps Enter, Tab, Delete and Backspace for itself; this row gives them out (FILEDO-0480).
        rows.Add(New ChoiceSetting("plain", T("keys.dlg.plain")) With {
            .HelpAnchor = HelpAnchor,
            .Choices = Function() PlainChoices(),
            .Read = Function() NoPlainKey,
            .Write = Sub(v)
                     End Sub,
            .DefaultValue = Function() NoPlainKey,
            .Validate = Function(value) PlainRefusal(window, actionId, value)
        })
        Dim save As Func(Of DraftValues, CancellationToken, Task(Of DraftResult)) =
            Function(values, ct)
                Dim text = values.Get(Of String)("chord")
                Dim plain = PlainKeyOf(values.Get(Of String)("plain"))
                If plain IsNot Nothing AndAlso Not String.IsNullOrEmpty(text) Then
                    Return Task.FromResult(DraftResult.Refused("plain", T("keys.dlg.plain.both")))
                End If
                If plain IsNot Nothing Then text = plain
                If String.IsNullOrEmpty(text) Then Return Task.FromResult(DraftResult.Refused("chord", T("keys.dlg.pressFirst")))
                Dim refused = Refusal(window, actionId, text)
                If refused IsNot Nothing Then Return Task.FromResult(DraftResult.Refused(If(plain Is Nothing, "chord", "plain"), refused))
                Return Task.FromResult(DraftResult.Applied)
            End Function
        Return Editor("keys-change", String.Format(T("keys.dlg.title"), window.Actions.Find(actionId).Name()), rows, save,
                      T("keys.dlg.save"), draft)
    End Function

    ' The four editing keys the kit's key box keeps for itself (FILEDO-0480), and the row's "None".
    Private Const NoPlainKey As String = "none"
    Private Shared ReadOnly PlainKeys As String() = {"Enter", "Tab", "Delete", "Backspace"}

    Private Shared Function PlainChoices() As ChoiceItem()
        Dim items As New List(Of ChoiceItem) From {New ChoiceItem(NoPlainKey, T("keys.dlg.plain.none"))}
        items.AddRange(PlainKeys.Select(Function(k) New ChoiceItem(k, k)))
        Return items.ToArray()
    End Function

    ' The editing key the row holds, or Nothing for None.
    Friend Shared Function PlainKeyOf(value As String) As String
        Return If(PlainKeys.Contains(value), value, Nothing)
    End Function

    Private Shared Function PlainRefusal(window As CommanderWindow, actionId As String, value As String) As String
        Dim key = PlainKeyOf(value)
        Return If(key Is Nothing, Nothing, Refusal(window, actionId, key))
    End Function

    ' The key the dialog gives out: the editing key from its row, else the key pressed into the key box.
    Friend Shared Function ChosenKey(draft As DraftValues) As String
        Dim plain = PlainKeyOf(draft.Get(Of String)("plain"))
        Return If(plain, draft.Get(Of String)("chord"))
    End Function

    Private Shared Function WhichRow(keys As List(Of String)) As SettingBase
        Return New ChoiceSetting("which", T("keys.dlg.which")) With {
            .HelpAnchor = HelpAnchor,
            .Choices = Function() keys.Select(Function(k) New ChoiceItem(k, k)).ToArray(),
            .Read = Function() keys(0),
            .Write = Sub(v)
                     End Sub,
            .DefaultValue = Function() keys(0)
        }
    End Function

    Private Shared Function Editor(id As String, title As String, rows As List(Of SettingBase),
                                   save As Func(Of DraftValues, CancellationToken, Task(Of DraftResult)),
                                   saveCaption As String, draft As DraftValues) As EditorDialog
        Dim body As New SettingGroup("body", "") With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = rows.ToArray()
        }
        Return New EditorDialog(id, title, {body}, save) With {.SaveCaption = saveCaption, .Draft = draft}
    End Function

    ' ---- the list commands ------------------------------------------------------------------------

    Private Shared Async Function ChangeOrAdd(context As SettingsContext, ctx As CommandContext, add As Boolean) As Task
        If ctx.Session Is Nothing OrElse ctx.SelectedKeys.Count <> 1 Then Return
        Dim window = context.Window.Invoke()
        Dim actionId = ctx.SelectedKeys(0)
        Dim oldKeys = If(add, New List(Of String)(), OwnKeys(window, actionId))
        Dim draft As New DraftValues()
        Dim outcome = Await ctx.Session.ShowAsync(CaptureDialog(window, actionId, oldKeys, draft))
        If Not outcome.IsAffirmative Then Return
        Dim oldKey = If(oldKeys.Count = 0, Nothing, If(oldKeys.Count = 1, oldKeys(0), draft.Get(Of String)("which")))
        ApplyChange(window, actionId, oldKey, ChosenKey(draft))
        Await ctx.Session.RefreshAsync()
    End Function

    Private Shared Async Function Clear(context As SettingsContext, ctx As CommandContext) As Task
        If ctx.Session Is Nothing OrElse ctx.SelectedKeys.Count <> 1 Then Return
        Dim window = context.Window.Invoke()
        Dim actionId = ctx.SelectedKeys(0)
        Dim keys = OwnKeys(window, actionId)
        If keys.Count = 0 Then Return
        Dim chosen = keys(0)
        If keys.Count > 1 Then
            Dim draft As New DraftValues()
            Dim dialog = Editor("keys-clear", String.Format(T("keys.dlg.title"), window.Actions.Find(actionId).Name()),
                                New List(Of SettingBase) From {WhichRow(keys)},
                                Function(values, ct) Task.FromResult(DraftResult.Applied), T("keys.cmd.clear"), draft)
            Dim outcome = Await ctx.Session.ShowAsync(dialog)
            If Not outcome.IsAffirmative Then Return
            chosen = draft.Get(Of String)("which")
        End If
        ClearKey(window, actionId, chosen)
        Await ctx.Session.RefreshAsync()
    End Function

    Private Shared Async Function Reset(context As SettingsContext, ctx As CommandContext) As Task
        If ctx.Session Is Nothing OrElse ctx.SelectedKeys.Count <> 1 Then Return
        ResetKeys(context.Window.Invoke(), ctx.SelectedKeys(0))
        Await ctx.Session.RefreshAsync()
    End Function

    ' ---- the printable key map --------------------------------------------------------------------

    Public Shared Function KeyMapHtml(rows As IEnumerable(Of KeyPageRow)) As String
        Dim html As New StringBuilder()
        Dim title = WebUtility.HtmlEncode(T("keys.print.title"))
        html.Append("<!DOCTYPE html><html><head><meta charset=""utf-8""><title>").Append(title).Append("</title><style>")
        html.Append("body{font-family:Segoe UI,sans-serif;margin:24px}table{border-collapse:collapse;margin-bottom:16px;width:100%}")
        html.Append("td{border-bottom:1px solid #ccc;padding:2px 8px}td+td{width:45%;font-family:Consolas,monospace}")
        html.Append("h2{font-size:1.1em;break-after:avoid}tr{break-inside:avoid}")
        html.Append("</style></head><body><h1>").Append(title).Append("</h1>")
        For Each area In rows.Where(Function(r) r.Keys.Length > 0).GroupBy(Function(r) r.Area)
            html.Append("<h2>").Append(WebUtility.HtmlEncode(T("keys.area." & area.Key))).Append("</h2><table>")
            For Each r In area
                html.Append("<tr><td>").Append(WebUtility.HtmlEncode(r.Name)).Append("</td><td>").Append(WebUtility.HtmlEncode(r.Keys)).Append("</td></tr>")
            Next
            html.Append("</table>")
        Next
        Return html.Append("</body></html>").ToString()
    End Function

    ' Writes the page to the temp folder and opens it; the browser prints it.
    Friend Shared Function ShowKeyMap(window As CommanderWindow) As String
        Dim target = Path.Combine(CommanderTemp.Base, "FileDO Commander keys.html")
        File.WriteAllText(target, KeyMapHtml(Rows(window)), New UTF8Encoding(False))
        If OpenFileOverride IsNot Nothing Then
            OpenFileOverride.Invoke(target)
        Else
            Diagnostics.Process.Start(New Diagnostics.ProcessStartInfo(target) With {.UseShellExecute = True})
        End If
        Return target
    End Function

    ' ---- the Total Commander keys -----------------------------------------------------------------

    ' "Press a key": what the pressed chord does now in the Commander key map ("" = nothing).
    Friend Shared Function ActionOf(window As CommanderWindow, pressed As Sza.UiKit.Model.KeyChord) As String
        Dim text = FormatChord(pressed)
        If String.IsNullOrEmpty(text) Then Return ""
        Dim action = window.Bindings.Resolve(Global.FileDOCommander.KeyChord.Parse(text))
        If action Is Nothing OrElse action.IsHeld Then Return ""
        Return action.Name()
    End Function

    ' Why a Total Commander key is not taken now.
    Private Shared Function Why(row As TcKeyRow) As String
        Select Case row.Verdict
            Case TcKeyVerdict.Held
                Return T("keys.tc.why.later")
            Case TcKeyVerdict.OfferedOff
                Return T("keys.tc.why.winOff")
        End Select
        Select Case row.Reason
            Case "Commander has no such command"
                Return T("keys.tc.why.noCommand")
            Case "the key belongs to Windows or to every scheme"
                Return T("keys.tc.why.fixed")
            Case "Win+W is the Windows widgets key"
                Return T("keys.tc.why.winW")
        End Select
        Return T("keys.tc.why.build")
    End Function

    ' Reads only the keys (FILEDO-0406's reader), applies them at once, and returns what to show: how
    ' many work now, then every key that cannot be taken and why.
    Friend Shared Function ReadTcKeys(context As SettingsContext) As List(Of String)
        Dim window = context.Window.Invoke()
        Dim store = window.Store
        Dim main = SettingsPageAdvanced.TcMainFile(store)
        If main Is Nothing Then Return New List(Of String) From {T("adv.tc.notFound")}
        Dim problem As String = Nothing
        Dim settings = TcReader.Read(main, ActionRegistry.Create(), problem)
        If settings Is Nothing Then Return New List(Of String) From {problem}
        TcTakeover.ApplyKeys(store.SharedPart, settings)
        store.SharedPart.Save()
        window.KeysChanged(True)
        Dim lines As New List(Of String) From {String.Format(T("keys.tc.taken"), settings.Count(TcKeyVerdict.Taken))}
        For Each k In settings.Keys.Where(Function(r) r.Verdict <> TcKeyVerdict.Taken)
            lines.Add(If(k.Chord, k.TcKey) & " (" & k.TcCommand & ") - " & Why(k))
        Next
        Return lines
    End Function

    Friend Shared Sub RemoveTcKeys(context As SettingsContext)
        Dim sh = context.Window.Invoke().Store.SharedPart
        sh.SetNode(KeyMap.MineSetting, New System.Text.Json.Nodes.JsonObject())
        sh.SetNode(TcTakeover.MineOfferedSetting, New System.Text.Json.Nodes.JsonObject())
        sh.Save()
        context.Window.Invoke().KeysChanged(True)
        _tcRead = Nothing
    End Sub

    ' The Windows-key chords of Total Commander: offered, off until turned on here.
    Friend Shared Sub SetWinKeys(context As SettingsContext, enabled As Boolean)
        Dim window = context.Window.Invoke()
        window.Store.SharedPart.SetFlag(KeyMap.OfferedOnSetting, enabled)
        window.KeysChanged(True)
    End Sub

    ' ---- the page ---------------------------------------------------------------------------------

    Private Shared Function ListCommand(id As String, run As Func(Of CommandContext, Task)) As KitCommand
        Return New KitCommand(id, T("keys.cmd." & id), run) With {.NeedsSelection = True, .SingleSelection = True}
    End Function

    Public Shared Function Build(context As SettingsContext) As PageContent
        Dim load As Func(Of CancellationToken, Task(Of IReadOnlyList(Of KeyPageRow))) =
            Function(ct) Task.FromResult(Of IReadOnlyList(Of KeyPageRow))(Rows(context.Window.Invoke()))
        Dim change = ListCommand("change", Function(ctx) ChangeOrAdd(context, ctx, False))
        Dim add = ListCommand("add", Function(ctx) ChangeOrAdd(context, ctx, True))
        Dim clearCommand = ListCommand("clear", Function(ctx) Clear(context, ctx))
        clearCommand.CanRun = Function(ctx) ctx.SelectedKeys.Count = 1 AndAlso OwnKeys(context.Window.Invoke(), ctx.SelectedKeys(0)).Count > 0
        Dim resetCommand = ListCommand("reset", Function(ctx) Reset(context, ctx))
        resetCommand.CanRun = Function(ctx) ctx.SelectedKeys.Count = 1 AndAlso Not context.Window.Invoke().Bindings.IsDefaultFor(ctx.SelectedKeys(0))

        Dim list As New ListSpec(Of KeyPageRow)("keys", Function(r) r.ActionId, load) With {
            .Columns = {
                New ListColumn(Of KeyPageRow)("action", T("keys.col.action"), Function(r) r.Name) With {.Required = True, .Weight = 3, .MinWidth = 180},
                New ListColumn(Of KeyPageRow)("keys", T("keys.col.keys"), Function(r) r.Keys) With {.Required = True, .Weight = 2, .MinWidth = 120, .LtrValue = True},
                New ListColumn(Of KeyPageRow)("area", T("keys.col.area"), Function(r) T("keys.area." & r.Area)) With {.Weight = 1, .MinWidth = 80, .Priority = 2},
                New ListColumn(Of KeyPageRow)("state", T("keys.col.state"), AddressOf StateText) With {.MinWidth = 80, .Priority = 3}
            },
            .Facets = {
                New ListFacet(Of KeyPageRow)("area", T("keys.col.area"),
                                             Function() {AllAreas}.Concat(Areas).Select(Function(a) New ChoiceItem(a, T("keys.area." & a))).ToArray(),
                                             Function(r, value) value = AllAreas OrElse r.Area = value)
            },
            .FilterText = Function(r) r.Name & " " & r.Keys & " " & r.ActionId,
            .Filter = True,
            .Commands = {change, add, clearCommand, resetCommand},
            .DefaultCommand = "change"
        }

        Dim tools As New SettingGroup("keys-tools", T("grp.keys.map")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New KeyTesterSetting("keys-tester", T("row.keys.tester")) With {
                    .Description = T("row.keys.tester.hint"),
                    .Keywords = SettingsTexts.Words("kw.keys"),
                    .HelpAnchor = "keys-tester",
                    .Format = AddressOf FormatChord,
                    .Lookup = Function(chord) ActionOf(context.Window.Invoke(), chord)
                },
                New ActionSetting("keys-print", T("row.keys.print")) With {
                    .Description = T("row.keys.print.hint"),
                    .Keywords = SettingsTexts.Words("kw.keys"),
                    .HelpAnchor = "keys-print",
                    .Commands = {
                        New KitCommand("keys-print", T("row.keys.print.btn"),
                                       Function(ctx)
                                           ShowKeyMap(context.Window.Invoke())
                                           Return Task.CompletedTask
                                       End Function)
                    }
                }
            }
        }
        Dim tc As New SettingGroup("keys-tc", T("grp.keys.tc")) With {
            .InitiallyOpen = False,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("keys-win", T("row.keys.win")) With {
                    .Description = T("row.keys.win.hint"),
                    .Keywords = SettingsTexts.Words("kw.keys"),
                    .HelpAnchor = "keys-win",
                    .Key = KeyMap.OfferedOnSetting,
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetFlag(KeyMap.OfferedOnSetting, False),
                    .Write = Sub(v) SetWinKeys(context, v),
                    .DefaultValue = Function() False
                },
                New ActionSetting("keys-tc-read", T("row.keys.tcRead")) With {
                    .Description = T("row.keys.tcRead.hint"),
                    .Keywords = SettingsTexts.Words("kw.tc", "kw.keys"),
                    .HelpAnchor = "keys-tc-read",
                    .Commands = {
                        New KitCommand("keys-tc-read", T("row.keys.tcRead"),
                                       Function(ctx)
                                           _tcRead = ReadTcKeys(context)
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function),
                        New KitCommand("keys-tc-remove", T("row.keys.tcRemove"),
                                       Function(ctx)
                                           RemoveTcKeys(context)
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function) With {.CanRun = Function(ctx) context.Window.Invoke().Bindings.Mine.Count > 0}
                    }
                },
                New InfoSetting("keys-tc-list", T("row.keys.tcList")) With {
                    .HelpAnchor = "keys-tc-list",
                    .Value = Function() If(_tcRead Is Nothing, T("keys.tc.none"), String.Join(Environment.NewLine, _tcRead))
                }
            }
        }
        Return New ListPage With {.List = list, .Above = {tools, tc}}
    End Function

End Class
