Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Windows.Threading
Imports Sza.UiKit.Model

' The Keys page (FILEDO-0468): it builds with its rows, a change applies at once and survives
' reopening the settings store, a refused key says why, a taken key names its owner and swaps only on
' a yes, Clear and Reset behave per key, the Total Commander keys are read with the reasons for the
' rest, the printable page is written, and the five languages carry every text. Called by
' SelfTestSettings.Run, which fakes the shared values.
Friend Module SelfTestKeysPage

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private Function Keys(window As CommanderWindow, actionId As String) As String
        Return String.Join(",", window.Bindings.KeysFor(actionId).Select(Function(c) c.Text))
    End Function

    Private Function Runs(window As CommanderWindow, chord As String) As String
        Return If(window.Bindings.Resolve(Global.FileDOCommander.KeyChord.Parse(chord))?.Id, "")
    End Function

    Friend Sub Run(scratch As String)
        Dim folder = Path.Combine(scratch, "settings-keys")
        Dim store As New SettingsStore(folder, "SELFTEST-PC")
        Dim owner As New CommanderWindow(store)
        Dim context As New SettingsContext With {.Host = CommanderSettings.KitHost(store), .Window = Function() owner}
        Dim typesBefore = ChordRules.TypesOnLayouts
        ChordRules.TypesOnLayouts = Function(c) False
        Try
            CheckPage(context, owner)
            CheckWindow(owner)
            CheckChange(owner, folder)
            CheckRefusal(owner)
            CheckSwap(owner)
            CheckClearAndReset(owner)
            CheckTotalCommander(context, owner, scratch)
            CheckPrint(owner)
        Finally
            ChordRules.TypesOnLayouts = typesBefore
            SettingsPageKeys.ConfirmSwapOverride = Nothing
            SettingsPageKeys.OpenFileOverride = Nothing
            owner.Close()
        End Try
    End Sub

    Private Sub CheckPage(context As SettingsContext, owner As CommanderWindow)
        Dim page = TryCast(CommanderSettings.Entry("keys").Build(context), ListPage)
        Dim list = TryCast(page?.List, ListSpec(Of KeyPageRow))
        Dim rows = list?.Load.Invoke(CancellationToken.None).Result
        Dim wanted = owner.Actions.All.Where(Function(a) a.CanRun).Count()
        Check("keys-page:builds", rows IsNot Nothing AndAlso rows.Count = wanted AndAlso list.Filter AndAlso list.Facets.Length = 1 AndAlso
                                  list.Commands.Select(Function(c) c.Id).SequenceEqual({"change", "add", "clear", "reset"}),
              If(rows Is Nothing, "no list", rows.Count & " rows, " & wanted & " wanted"))
        Dim areas = rows.Select(Function(r) r.Area).Distinct().ToList()
        Check("keys-page:areas", areas.SequenceEqual(SettingsPageKeys.Areas) AndAlso SettingsPageKeys.AreaOf("tab.new") = "panels" AndAlso
                                 SettingsPageKeys.AreaOf("files.copy") = "files" AndAlso SettingsPageKeys.AreaOf("file.view") = "viewer" AndAlso
                                 SettingsPageKeys.AreaOf("app.settings") = "window", String.Join(",", areas))
        ' FILEDO-0651 (NAV-06): AreaOf groups arc/tool/devices/drive/find.everything/user into valid areas.
        Dim prefixOk = SettingsPageKeys.AreaOf("arc.pack") = "files" AndAlso
                       SettingsPageKeys.AreaOf("tool.backup") = "files" AndAlso
                       SettingsPageKeys.AreaOf("devices.send") = "files" AndAlso
                       SettingsPageKeys.AreaOf("drive.test") = "files" AndAlso
                       SettingsPageKeys.AreaOf("find.everything") = "files" AndAlso
                       SettingsPageKeys.AreaOf("user.cmd1") = "viewer" AndAlso
                       owner.Actions.All.All(Function(a) SettingsPageKeys.Areas.Contains(SettingsPageKeys.AreaOf(a.Id)))
        Check("keys:area-of-every-prefix", prefixOk, String.Join(",", {
            SettingsPageKeys.AreaOf("arc.pack"), SettingsPageKeys.AreaOf("tool.backup"),
            SettingsPageKeys.AreaOf("devices.send"), SettingsPageKeys.AreaOf("drive.test"),
            SettingsPageKeys.AreaOf("find.everything"), SettingsPageKeys.AreaOf("user.cmd1")}))
        Check("keys-page:keys-shown", rows.First(Function(r) r.ActionId = "files.copy").Keys = "F5" AndAlso rows.All(Function(r) Not r.Changed),
              String.Join(",", rows.Where(Function(r) r.Changed).Select(Function(r) r.ActionId).Take(5)))
        ' FILEDO-0832: Keys action/tester labels do not repeat button or placeholder text.
        Dim aboveRows = CommanderSettings.AllRows(page).ToList()
        Dim printRow = aboveRows.OfType(Of ActionSetting)().FirstOrDefault(Function(r) r.Id = "keys-print")
        Dim testerRow = aboveRows.OfType(Of KeyTesterSetting)().FirstOrDefault(Function(r) r.Id = "keys-tester")
        Dim printDistinct = printRow IsNot Nothing AndAlso printRow.Commands.Length > 0 AndAlso
            Not String.Equals(printRow.Caption, printRow.Commands(0).Caption, StringComparison.OrdinalIgnoreCase)
        Dim testerPrompt = (New CommanderKitStrings()).TesterPrompt.TrimEnd("."c)
        Dim testerDistinct = testerRow IsNot Nothing AndAlso Not String.Equals(testerRow.Caption, testerPrompt, StringComparison.OrdinalIgnoreCase)
        Check("keys-page:labels-distinct", printDistinct AndAlso testerDistinct,
              $"print={printRow?.Caption}/{printRow?.Commands(0)?.Caption} tester={testerRow?.Caption}/{testerPrompt}")
    End Sub

    ' The page renders in the Settings window: its list fills with rows (the loader runs off the UI
    ' thread and the kit swallows its errors, so only the shown text proves it).
    Private Sub CheckWindow(owner As CommanderWindow)
        ' The application gives its UI thread this context; a self-test thread has none of its own, and
        ' without it the loaded rows would come back on the wrong thread.
        Dim contextBefore = SynchronizationContext.Current
        SynchronizationContext.SetSynchronizationContext(New DispatcherSynchronizationContext(Dispatcher.CurrentDispatcher))
        Dim window = CommanderSettings.Open(owner, "keys")
        Dim texts As New List(Of String)()
        Dim watch = Diagnostics.Stopwatch.StartNew()
        Do
            Dispatcher.CurrentDispatcher.Invoke(Sub()
                                                End Sub, DispatcherPriority.SystemIdle)
            CommanderSettings.RefreshHeadlessLayout()
            texts.Clear()
            Collect(window, texts)
            If texts.Contains(owner.Actions.Find("panel.swap").Name()) Then Exit Do
            Thread.Sleep(20)
        Loop While watch.ElapsedMilliseconds < 2000
        Check("keys-page:window-shows-rows", window.CurrentPageId = "keys" AndAlso texts.Contains(owner.Actions.Find("panel.swap").Name()) AndAlso
                                             texts.Contains(CommanderText.T("keys.area.all")) AndAlso
                                             texts.Contains(owner.Actions.Find("nav.parent").Name()) AndAlso Not texts.Contains("Could not load the list."),
              window.CurrentPageId & ": " & String.Join(" | ", texts.Take(40)))
        CommanderSettings.CloseForGood()
        SynchronizationContext.SetSynchronizationContext(contextBefore)
    End Sub

    Private Sub Collect(node As DependencyObject, texts As List(Of String))
        Dim block = TryCast(node, TextBlock)
        If block IsNot Nothing AndAlso block.Text.Length > 0 Then texts.Add(block.Text)
        Dim count = VisualTreeHelper.GetChildrenCount(node)
        If count = 0 Then
            Dim cc = TryCast(node, ContentControl)
            Dim inner = TryCast(cc?.Content, DependencyObject)
            If inner IsNot Nothing Then Collect(inner, texts)
        End If
        For i = 0 To count - 1
            Collect(VisualTreeHelper.GetChild(node, i), texts)
        Next
    End Sub

    Private Sub CheckChange(owner As CommanderWindow, folder As String)
        Dim added = SettingsPageKeys.ApplyChange(owner, "files.copy", Nothing, "Ctrl+Shift+F11")
        Check("keys-page:add-second", added.Outcome = AssignOutcome.Done AndAlso Runs(owner, "Ctrl+Shift+F11") = "files.copy" AndAlso
                                      Runs(owner, "F5") = "files.copy", Keys(owner, "files.copy"))
        Dim changed = SettingsPageKeys.ApplyChange(owner, "files.copy", "Ctrl+Shift+F11", "Ctrl+Shift+F12")
        Check("keys-page:change-applies", changed.Outcome = AssignOutcome.Done AndAlso Runs(owner, "Ctrl+Shift+F12") = "files.copy" AndAlso
                                          Runs(owner, "Ctrl+Shift+F11") = "", Keys(owner, "files.copy"))
        Dim reopened As New KeyMap(owner.Actions)
        reopened.Load(New SettingsStore(folder, "SELFTEST-PC").SharedPart)
        Dim survived = reopened.Resolve(Global.FileDOCommander.KeyChord.Parse("Ctrl+Shift+F12"))
        Check("keys-page:survives-reopen", survived IsNot Nothing AndAlso survived.Id = "files.copy", If(survived?.Id, "nothing"))
    End Sub

    Private Sub CheckRefusal(owner As CommanderWindow)
        Dim draft As New DraftValues()
        Dim dialog = SettingsPageKeys.CaptureDialog(owner, "files.copy", New List(Of String) From {"F5"}, draft)
        Dim row = dialog.Groups(0).Rows.OfType(Of ShortcutSetting)().Single()
        Dim fixedLine = row.Check.Invoke("Alt+F4")
        Dim result = SettingsPageKeys.ApplyChange(owner, "files.copy", "F5", "Alt+F4")
        Check("keys-page:refused-says-why", fixedLine = CommanderText.T("refuse.windows") AndAlso row.Validate.Invoke("Alt+F4") = fixedLine AndAlso
                                            result.Outcome = AssignOutcome.Refused AndAlso Runs(owner, "F5") = "files.copy", If(fixedLine, "no line"))
        ChordRules.TypesOnLayouts = Function(c) True
        Dim altGr = row.Check.Invoke("Ctrl+Alt+E")
        ChordRules.TypesOnLayouts = Function(c) False
        Check("keys-page:refused-typing-key", altGr = CommanderText.T("refuse.altgr"), If(altGr, "no line"))
        Dim saved = dialog.Save.Invoke(draft, CancellationToken.None).Result
        Check("keys-page:no-key-no-save", saved IsNot DraftResult.Applied)
        Dim pressed = SettingsPageKeys.FormatChord(New Sza.UiKit.Model.KeyChord With {.VirtualKey = &H74, .Control = True, .Shift = True})
        Check("keys-page:capture-notation", pressed = "Ctrl+Shift+F5", If(pressed, "nothing"))
        Dim plainRow = dialog.Groups(0).Rows.OfType(Of ChoiceSetting)().Single()
        Dim plainIds = plainRow.Choices.Invoke().Select(Function(c) c.Id).ToList()
        Check("keys-page:plain-editing-keys", plainIds.SequenceEqual({"none", "Enter", "Tab", "Delete", "Backspace"}) AndAlso
                                              plainRow.Validate.Invoke("none") Is Nothing AndAlso
                                              plainRow.Validate.Invoke("Enter") = CommanderText.T("refuse.typing"),
              String.Join(",", plainIds))
    End Sub

    Private Sub CheckSwap(owner As CommanderWindow)
        Dim draft As New DraftValues()
        Dim dialog = SettingsPageKeys.CaptureDialog(owner, "files.copy", New List(Of String) From {"F5"}, draft)
        Dim hint = dialog.Groups(0).Rows.OfType(Of ShortcutSetting)().Single().Check.Invoke("F6")
        Dim moveName = owner.Actions.Find("files.move").Name()
        Check("keys-page:taken-names-owner", hint IsNot Nothing AndAlso hint.Contains(moveName), If(hint, "no line"))

        Dim asked As New List(Of String)()
        SettingsPageKeys.ConfirmSwapOverride = Function(q)
                                                   asked.Add(q)
                                                   Return False
                                               End Function
        SettingsPageKeys.ApplyChange(owner, "files.copy", "F5", "F6")
        Check("keys-page:swap-declined", asked.Count = 1 AndAlso asked(0).Contains(moveName) AndAlso Runs(owner, "F6") = "files.move" AndAlso
                                         Runs(owner, "F5") = "files.copy", String.Join(";", asked))
        SettingsPageKeys.ConfirmSwapOverride = Function(q) True
        SettingsPageKeys.ApplyChange(owner, "files.copy", "F5", "F6")
        Check("keys-page:swap", Runs(owner, "F6") = "files.copy" AndAlso Runs(owner, "F5") = "files.move",
              "F5=" & Runs(owner, "F5") & " F6=" & Runs(owner, "F6"))
    End Sub

    Private Sub CheckClearAndReset(owner As CommanderWindow)
        SettingsPageKeys.ResetKeys(owner, "files.copy")
        Check("keys-page:reset-brings-scheme-key", Runs(owner, "F5") = "files.copy" AndAlso Runs(owner, "F6") = "files.move" AndAlso
                                                   owner.Bindings.IsDefaultFor("files.copy"), Keys(owner, "files.copy"))
        SettingsPageKeys.ClearKey(owner, "files.copy", "F5")
        Check("keys-page:clear", Keys(owner, "files.copy") = "" AndAlso Runs(owner, "F5") = "" AndAlso
                                 Not owner.Bindings.IsDefaultFor("files.copy"), Keys(owner, "files.copy"))
        SettingsPageKeys.ResetKeys(owner, "files.copy")
        Check("keys-page:reset-after-clear", Keys(owner, "files.copy") = "F5", Keys(owner, "files.copy"))
        Check("keys-page:windows-keys-stay", SettingsPageKeys.OwnKeys(owner, "app.quit").All(Function(k) k <> "Alt+F4"), Keys(owner, "app.quit"))
    End Sub

    Private Sub CheckTotalCommander(context As SettingsContext, owner As CommanderWindow, scratch As String)
        Dim tcFolder = Path.Combine(scratch, "settings-keys-tc")
        Directory.CreateDirectory(tcFolder)
        File.WriteAllText(Path.Combine(tcFolder, "wincmd.ini"),
                          "[Configuration]" & vbCrLf & "[Shortcuts]" & vbCrLf & "CS+F9=cm_Copy" & vbCrLf & "C+J=cm_NoSuchThing" & vbCrLf)
        owner.Store.PcPart.SetString(SettingsPageAdvanced.PointedTcSetting, tcFolder)
        Dim lines = SettingsPageKeys.ReadTcKeys(context)
        Check("keys-page:tc-keys-read", Runs(owner, "Ctrl+Shift+F9") = "files.copy" AndAlso lines.Count = 2 AndAlso
                                        lines(1).Contains("cm_NoSuchThing") AndAlso lines(1).Contains(CommanderText.T("keys.tc.why.noCommand")),
              String.Join(" | ", lines))
        Dim mineRow = SettingsPageKeys.Rows(owner).First(Function(r) r.ActionId = "files.copy")
        Check("keys-page:mine-marked", mineRow.Mine AndAlso Not mineRow.Changed AndAlso
                                       SettingsPageKeys.StateText(mineRow) = CommanderText.T("keys.state.mine"), SettingsPageKeys.StateText(mineRow))
        Dim offered As New System.Text.Json.Nodes.JsonObject()
        offered("Ctrl+Win+F9") = "files.copy"
        owner.Store.SharedPart.SetNode(KeyMap.OfferedSetting, offered)
        owner.KeysChanged(True)
        Dim offBefore = Runs(owner, "Ctrl+Win+F9")
        SettingsPageKeys.SetWinKeys(context, True)
        Dim onAfter = Runs(owner, "Ctrl+Win+F9")
        SettingsPageKeys.SetWinKeys(context, False)
        Check("keys-page:win-keys-off-until-turned-on", offBefore = "" AndAlso onAfter = "files.copy" AndAlso Runs(owner, "Ctrl+Win+F9") = "",
              offBefore & "|" & onAfter)
        SettingsPageKeys.RemoveTcKeys(context)
        Check("keys-page:tc-keys-removed", Runs(owner, "Ctrl+Shift+F9") = "" AndAlso owner.Bindings.Mine.Count = 0, Runs(owner, "Ctrl+Shift+F9"))
    End Sub

    Private Sub CheckPrint(owner As CommanderWindow)
        Dim opened As String = Nothing
        SettingsPageKeys.OpenFileOverride = Sub(path) opened = path
        Dim target = SettingsPageKeys.ShowKeyMap(owner)
        Dim html = File.ReadAllText(target)
        Check("keys-page:printable", opened = target AndAlso html.Contains(CommanderText.T("keys.print.title")) AndAlso html.Contains("<td>F5</td>"), target)
        File.Delete(target)
    End Sub

End Module
