Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives
Imports System.Windows.Threading
Imports Sza.UiKit.Model

' The self-test rows of the Panels pages (FILEDO-0467, run from SelfTestSettings.Run): the five
' pages build inside the Settings window; a search for "quick search" opens its page at the row;
' each choice reaches both panels at once.
Friend Module SelfTestPanelsPages

    Private ReadOnly PageIds As String() = {"folders-tabs", "hotlist", "selection-mouse", "quick-search", "drives-network"}

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "panels-pages")
        Dim folder = Path.Combine(root, "folder-with-a-rather-long-name")
        Directory.CreateDirectory(folder)
        Dim store As New SettingsStore(Path.Combine(root, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        CheckPages(w)
        CheckSearch(w)
        CheckTabs(w, folder)
        CheckSelection(w)
        CheckQuickSearch(w)
        CheckDrives(w, folder)
        CheckExternalControl(w)
        CheckHotlist(w, folder)
        CommanderSettings.CloseForGood()
        Flush()
        w.Close()
    End Sub

    Private Sub CheckPages(w As CommanderWindow)
        Dim opened As New List(Of String)()
        For Each id In PageIds
            Dim window = CommanderSettings.Open(w, id)
            Flush()
            If window IsNot Nothing AndAlso window.CurrentPageId = id AndAlso CommanderSettings.GroupOf(id) = "panels" Then opened.Add(id)
        Next
        Check("panelpages:open-in-window", opened.Count = PageIds.Length, String.Join(",", opened))
    End Sub

    Private Sub CheckSearch(w As CommanderWindow)
        Dim context As New SettingsContext With {.Host = CommanderSettings.KitHost(w.Store), .Window = Function() w}
        Dim missed As New List(Of String)()
        For Each words In {"quick search", "quick filter"}
            Dim found = CommanderSettings.FindRows(context, words)
            If found.Count = 0 OrElse found(0) <> "quick-search/quick-search" Then missed.Add(words & ": " & String.Join(",", found))
        Next
        Check("panelpages:search-finds-quick-search", missed.Count = 0, String.Join("; ", missed))
        CommanderSettings.Open(w, "general")
        Flush()
        Dim window = CommanderSettings.Open(w, "quick-search", "quick-search")
        Flush()
        Dim focused = TryCast(FocusManager.GetFocusedElement(window), DependencyObject)
        Dim name = If(focused Is Nothing, "", AutomationProperties.GetName(focused))
        Check("panelpages:search-opens-the-row", window.CurrentPageId = "quick-search" AndAlso
              name.Contains(CommanderText.T("row.quick.action"), StringComparison.Ordinal),
              If(focused Is Nothing, "nothing focused", focused.GetType().Name & " """ & name & """"))
    End Sub

    Private Sub CheckTabs(w As CommanderWindow, folder As String)
        Dim host = w.LeftHost
        host.State.Tabs.Clear()
        host.State.Tabs.Add(New PanelTab(folder))
        host.State.Tabs.Add(New PanelTab("C:\Windows"))
        host.State.ActiveTab = 0
        w.SetPanelNumber(PanelOptions.TabWidthSetting, 16)
        w.SetPanelFlag(PanelOptions.TabDriveSetting, True)
        Dim first = DirectCast(host.TabStrip.Children(0), Button)
        Dim text = If(TryCast(first.Content, String), TryCast(first.Content, TextBlock)?.Text)
        Check("panelpages:tab-width-and-drive", text IsNot Nothing AndAlso text.Length = 16 AndAlso
              text.StartsWith(folder.Substring(0, 2) & " ", StringComparison.Ordinal), text)
        w.SetPanelFlag(PanelOptions.TabCloseSetting, True)
        Dim withClose = TryCast(DirectCast(host.TabStrip.Children(0), Button).Content, StackPanel)
        Check("panelpages:tab-close-button", withClose IsNot Nothing AndAlso TypeOf withClose.Children(1) Is Button)
        host.State.Tabs(0).Locked = True
        w.SetPanelText(PanelOptions.NewTabPlaceSetting, "end")
        Dim moved = host.State.Navigate("C:\Users")
        Check("panelpages:locked-new-tab-at-end", moved AndAlso host.State.Tabs.Count = 3 AndAlso host.State.ActiveTab = 2)
        host.State.ActiveTab = 0
        w.SetPanelFlag(PanelOptions.LockedNewTabSetting, False)
        Check("panelpages:locked-follows-when-off", Not host.State.Navigate("C:\Users") AndAlso host.State.Tabs(0).Folder = "C:\Users")

        Dim history = host.State.History
        For Each f In {"C:\a", "C:\b", "C:\a", "C:\a", "D:\x", "C:\c"}
            history.Add(f)
        Next
        w.SetPanelNumber(PanelOptions.HistoryShownSetting, 10)
        Dim menu = w.BuildHistoryMenu(host)
        Dim often = menu.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) CStr(m.Header) = CommanderText.T("history.frequent", w.LanguageCode))
        Check("panelpages:frequent-folders", history.Frequent().SequenceEqual({"C:\a"}) AndAlso often IsNot Nothing AndAlso often.Items.Count = 1,
              String.Join(",", history.Frequent()))
        w.SetPanelFlag(PanelOptions.FrequentSetting, False)
        Check("panelpages:frequent-off", w.BuildHistoryMenu(host).Items.OfType(Of MenuItem)().All(Function(m) m.Items.Count = 0))
        w.SetPanelNumber(CommanderWindow.HistoryKeptSetting, 2)
        Check("panelpages:history-kept", history.Items.Count = 2, CStr(history.Items.Count))
        Dim atRoot = host.DriveTarget("D:\") = "D:\"
        w.SetPanelText(PanelOptions.DriveChangeSetting, "last")
        history.Kept = 200
        history.Add("D:\x")
        Check("panelpages:drive-change", atRoot AndAlso host.DriveTarget("D:\") = "D:\x" AndAlso host.DriveTarget("Q:\") = "Q:\", host.DriveTarget("D:\"))
        Dim saved = PanelState.FromJson(host.State.ToJson(), 200)
        Check("panelpages:uses-kept", saved.History.UsesOf("D:\x") = history.UsesOf("D:\x"))
        Dim panels = w.CurrentPanels()
        Dim copy = WindowPanels.FromJson(panels.ToJson(), 200)
        CommanderWindow.ForgetTabs(copy)
        Check("panelpages:reopen-off", copy.Left.Tabs.Count = 0 AndAlso copy.Left.History.Items.Count > 0)
    End Sub

    Private Sub CheckSelection(w As CommanderWindow)
        Dim list = w.LeftView.List
        Dim rows = Function() New List(Of PanelItem) From {
            New PanelItem("dir", 0, DateTime.Now, True), New PanelItem("name.ext", 1, DateTime.Now, False),
            New PanelItem("other.ext", 1, DateTime.Now, False)}
        list.SetItems(rows())
        Dim asked As String = Nothing
        AddHandler list.FolderSizeRequested, Sub(s, item) asked = item.Name
        w.SetPanelFlag(PanelOptions.SpaceMovesSetting, False)
        list.MoveCursor(0)
        list.HandleKey(Key.Space, ModifierKeys.None)
        Check("panelpages:space-stays", list.CursorIndex = 0 AndAlso list.Items(0).Marked AndAlso asked = "dir", asked)
        w.SetPanelFlag(PanelOptions.SpaceMovesSetting, True)
        list.HandleKey(Key.Space, ModifierKeys.None)
        Check("panelpages:space-moves", list.CursorIndex = 1)
        w.SetPanelFlag(CommanderWindow.RightButtonSetting, False)
        Check("panelpages:right-button-both", Not list.RightButtonMarks AndAlso Not w.RightView.List.RightButtonMarks)
        Dim selContext As New SettingsContext With {.Host = CommanderSettings.KitHost(w.Store), .Window = Function() w}
        Dim previewRow = CommanderSettings.AllRows(SettingsPagePanels.BuildSelectionMouse(selContext)).FirstOrDefault(Function(r) r.Id = "image-preview")
        Dim defaultPreview = w.PanelChoices.ImagePreview
        w.SetPanelFlag(PanelOptions.ImagePreviewSetting, False)
        Dim disabledPreview = Not w.PanelChoices.ImagePreview
        w.SetPanelFlag(PanelOptions.ImagePreviewSetting, True)
        Check("panelpages:image-preview-setting", previewRow IsNot Nothing AndAlso defaultPreview AndAlso disabledPreview AndAlso w.PanelChoices.ImagePreview)

        list.SetItems(rows())
        Check("panelpages:icon-click-selects", list.LeftPress(1, True, 1) AndAlso list.Items(1).Marked)
        w.SetPanelFlag(PanelOptions.IconClickSetting, False)
        Check("panelpages:icon-click-off", Not list.LeftPress(2, True, 1) AndAlso Not list.Items(2).Marked)
        w.SetPanelText(PanelOptions.OpenClicksSetting, "single")
        ' A list of its own: the window's list would run the real "open" on the file.
        Dim lone As New PanelList(AddressOf w.Role, "en")
        lone.SetItems(rows())
        Dim opened = 0
        AddHandler lone.FileOpenRequested, Sub() opened += 1
        lone.LeftPress(1, False, 1)
        lone.LeftRelease(1, ModifierKeys.None)
        Dim withDouble = opened
        lone.SingleClickOpens = True
        lone.LeftPress(1, False, 1)
        lone.LeftRelease(1, ModifierKeys.None)
        Check("panelpages:one-click-opens", list.SingleClickOpens AndAlso withDouble = 0 AndAlso opened = 1, withDouble & " " & opened)

        w.SetSelectionMasks("*.jpg *.png" & vbCrLf & vbCrLf & "*.doc" & vbCrLf & "*.doc")
        Dim masks = PanelOptions.ReadMasks(w.Store.SharedPart)
        Dim prompt As New MaskPrompt("mask.mark", "*.*", "en", AddressOf w.Role, masks)
        prompt.Saved.SelectedIndex = 1
        Check("panelpages:saved-masks", masks.Count = 2 AndAlso prompt.Input.Text = "*.doc", String.Join("|", masks))
        prompt.Close()
    End Sub

    Private Sub CheckQuickSearch(w As CommanderWindow)
        Dim view = w.ActiveHost.View
        view.List.SetItems(New List(Of PanelItem) From {
            New PanelItem("alpha", 1, DateTime.Now, False), New PanelItem("beta", 1, DateTime.Now, False)})
        w.SetTyping(TypingMode.Jump)
        Dim startOnly = view.List.FindTyped("ta")
        w.SetPanelText(PanelOptions.QuickMatchSetting, "any")
        Check("panelpages:match-any-part", startOnly = -1 AndAlso view.List.FindTyped("ta") >= 0)
        w.SetPanelText(PanelOptions.QuickKeysSetting, "ctrlalt")
        w.AltGrDown = Function() False
        ' The host layout must not decide the letter: on a Cyrillic one the B key types another one.
        w.QuickSearchLayoutChar = Function(k) Nothing
        w.HandleTyped("b")
        Dim plain = view.JumpText.Length = 0 AndAlso w.CommandLine.Text = "b"
        w.CommandLine.Clear()
        w.HandleWindowKey(Key.K, ModifierKeys.Control Or ModifierKeys.Alt)
        w.HandleWindowKey(Key.B, ModifierKeys.Control Or ModifierKeys.Alt)
        Check("panelpages:search-with-modifier", plain AndAlso view.JumpText = "b" AndAlso view.List.CursorItem.Name = "beta",
              view.JumpText & " / " & w.CommandLine.Text)
        w.EndTyping()
        w.SetPanelText(PanelOptions.QuickKeysSetting, "letters")
        w.HandleTyped("a")
        Check("panelpages:letters-alone", view.JumpText = "a", view.JumpText)
        w.EndTyping()
    End Sub

    Private Sub CheckDrives(w As CommanderWindow, folder As String)
        Dim kinds As Func(Of String, DriveType) = Function(r) If(r.StartsWith("E", StringComparison.Ordinal), DriveType.Removable,
                                                               If(r.StartsWith("Z", StringComparison.Ordinal), DriveType.Network, DriveType.Fixed))
        Check("panelpages:watch-rules",
              FolderWatch.ShouldWatch("C:\x", "local", "", kinds) AndAlso
              Not FolderWatch.ShouldWatch("Z:\x", "local", "", kinds) AndAlso
              FolderWatch.ShouldWatch("Z:\x", "all", "", kinds) AndAlso
              FolderWatch.ShouldWatch("\\nas\share\x", "all", "", kinds) AndAlso
              Not FolderWatch.ShouldWatch("E:\x", "all", "", kinds) AndAlso
              Not FolderWatch.ShouldWatch("C:\x", "never", "", kinds) AndAlso
              Not FolderWatch.ShouldWatch("D:\a", "local", "D:", kinds) AndAlso
              Not FolderWatch.ShouldWatch("\\nas\share\x", "all", "D:; \\nas\share", kinds) AndAlso
              FolderWatch.ShouldWatch("C:\xy", "local", "C:\x", kinds))
        Dim defaultOpts = PanelOptions.Read(New SettingsStore.SettingsFile(Path.Combine(folder, "watch-default-empty.json"), "shared"))
        Check("panelpages:watch-default-all",
              defaultOpts.Watch = "all" AndAlso
              FolderWatch.ShouldWatch("\\nas\share\x", defaultOpts.Watch, "", kinds) AndAlso
              FolderWatch.ShouldWatch("Z:\x", defaultOpts.Watch, "", kinds),
              defaultOpts.Watch)
        Check("panels:watch-refresh-delay", FolderWatch.RefreshDelay(5000).TotalMilliseconds = 50 AndAlso
              FolderWatch.RefreshDelay(0).TotalMilliseconds = 700 AndAlso FolderWatch.RefreshDelay(300).TotalMilliseconds = 400)
        Using fw As New FolderWatch(w.Dispatcher)
            fw.DriveKindForTest = kinds
            fw.PollInterval = TimeSpan.FromMilliseconds(30)
            Dim pollTicks = 0
            AddHandler fw.PollTick, Sub() pollTicks += 1
            fw.Watch(folder)
            Dim localPolling = fw.IsPolling
            fw.Watch("Z:\remote")
            Dim netPolling = fw.IsPolling
            Dim deadline = DateTime.UtcNow.AddMilliseconds(400)
            While pollTicks = 0 AndAlso DateTime.UtcNow < deadline
                Threading.Thread.Sleep(15)
                Flush()
            End While
            fw.Watch(folder)
            Dim stoppedAfterLeave = Not fw.IsPolling
            Check("panelpages:network-poll",
                  FolderWatch.IsNetworkFolder("\\nas\share\x", kinds) AndAlso
                  FolderWatch.IsNetworkFolder("Z:\x", kinds) AndAlso
                  Not FolderWatch.IsNetworkFolder("C:\x", kinds) AndAlso
                  Not localPolling AndAlso netPolling AndAlso pollTicks > 0 AndAlso stoppedAfterLeave,
                  $"local={localPolling} net={netPolling} ticks={pollTicks} stopped={stoppedAfterLeave}")
        End Using
        Dim ts = New DateTime(2026, 12, 26, 12, 0, 0)
        Dim snapA = New List(Of PanelItem) From {New PanelItem("a.txt", 10, ts, False), New PanelItem("b.txt", 20, ts, False)}
        Dim snapReordered = New List(Of PanelItem) From {New PanelItem("b.txt", 20, ts, False), New PanelItem("a.txt", 10, ts, False)}
        Dim snapAdded = New List(Of PanelItem) From {New PanelItem("a.txt", 10, ts, False), New PanelItem("b.txt", 20, ts, False), New PanelItem("c.txt", 30, ts, False)}
        Dim snapCase = New List(Of PanelItem) From {New PanelItem("A.txt", 10, ts, False), New PanelItem("b.txt", 20, ts, False)}
        Dim snapSized = New List(Of PanelItem) From {New PanelItem("a.txt", 11, ts, False), New PanelItem("b.txt", 20, ts, False)}
        Check("panelpages:refresh-same-items",
              PanelView.SameItems(snapA, snapReordered) AndAlso
              Not PanelView.SameItems(snapA, snapAdded) AndAlso
              Not PanelView.SameItems(snapA, snapCase) AndAlso
              Not PanelView.SameItems(snapA, snapSized))
        w.SetPanelNumber(CommanderWindow.NetworkWaitSetting, 5)
        w.SetPanelNumber(PanelOptions.WaitingAfterSetting, 2)
        Check("panelpages:waiting-times", w.LeftView.WaitingAfter = TimeSpan.FromSeconds(2) AndAlso
              w.RightView.GiveUpAfter = TimeSpan.FromSeconds(5))
        w.SetPanelFlag(PanelOptions.NetworkDrivesSetting, False)
        Check("panelpages:drive-choices", Not w.PanelChoices.NetworkDrives AndAlso w.PanelChoices.HideEmptyDrives)

        Dim view = w.LeftView
        view.Folder = folder
        view.ShowAgain(New List(Of PanelItem) From {
            New PanelItem("a.txt", 1, DateTime.Now, False), New PanelItem("b.txt", 1, DateTime.Now, False)})
        view.List.ToggleMark(0)
        view.List.MoveCursor(1)
        view.ShowAgain(New List(Of PanelItem) From {
            New PanelItem("a.txt", 2, DateTime.Now, False), New PanelItem("b.txt", 2, DateTime.Now, False),
            New PanelItem("c.txt", 2, DateTime.Now, False)})
        Check("panelpages:refresh-keeps-marks", view.List.Items.Count = 3 AndAlso view.List.Items(0).Marked AndAlso
              view.List.CursorItem.Name = "b.txt")
    End Sub

    Private Sub CheckExternalControl(w As CommanderWindow)
        Dim context As New SettingsContext With {.Host = CommanderSettings.KitHost(w.Store), .Window = Function() w}
        Dim savedSettings = ExternalControlStore.SettingsPath()
        Dim savedLanguage = SharedPrefs.LanguageOverride
        Try
            SharedPrefs.LanguageOverride = "en"
            ExchangeCommands.SetTakesCommands(False)
            ExternalControlWindow.ActiveInstance?.Close()
            Flush()

            Dim page = SettingsPagePanels.BuildDrivesNetwork(context)
            Dim group = page.Groups.FirstOrDefault(Function(g) g.Id = SettingsPagePanels.ExternalControlGroupId)
            Dim switchRow = If(group IsNot Nothing AndAlso group.Rows.Length = 2, TryCast(group.Rows(0), CustomValueSetting(Of Boolean)), Nothing)
            Dim openRow = If(group IsNot Nothing AndAlso group.Rows.Length = 2, TryCast(group.Rows(1), ActionSetting), Nothing)
            Dim noExtraRows = page.Groups.Where(Function(g) g.Id <> SettingsPagePanels.ExternalControlGroupId).
                SelectMany(Function(g) g.Rows).
                All(Function(r) r.Id <> SettingsPagePanels.ExternalControlSwitchRowId AndAlso r.Id <> SettingsPagePanels.ExternalControlOpenRowId AndAlso
                                Not r.Id.Contains("remote", StringComparison.OrdinalIgnoreCase) AndAlso Not r.Id.Contains("external-control", StringComparison.OrdinalIgnoreCase))
            Check("panelpages:extctl-two-row-group",
                  group IsNot Nothing AndAlso
                  group.Caption = ExternalControlTexts.T("name", "en") AndAlso
                  group.Rows.Length = 2 AndAlso
                  switchRow IsNot Nothing AndAlso
                  switchRow.Id = SettingsPagePanels.ExternalControlSwitchRowId AndAlso
                  switchRow.Caption = ExternalControlTexts.T("switch", "en") AndAlso
                  switchRow.Description = ExternalControlTexts.T("switch-note", "en") AndAlso
                  switchRow.HelpAnchor = "external-control" AndAlso
                  String.IsNullOrEmpty(switchRow.Key) AndAlso
                  Not CommanderSettingsTransfer.IsShareable(switchRow) AndAlso
                  openRow IsNot Nothing AndAlso
                  openRow.Id = SettingsPagePanels.ExternalControlOpenRowId AndAlso
                  openRow.Caption = ExternalControlTexts.T("open", "en") AndAlso
                  openRow.HelpAnchor = "external-control" AndAlso
                  openRow.EnabledWhen IsNot Nothing AndAlso openRow.EnabledWhen.Invoke() AndAlso
                  Not CommanderSettingsTransfer.IsShareable(openRow) AndAlso
                  noExtraRows,
                  If(group Is Nothing, "no group", group.Rows.Length & " rows"))
            If switchRow Is Nothing OrElse openRow Is Nothing Then Return

            ' Reset default is OFF; turning OFF opens nothing.
            ExchangeCommands.SetTakesCommands(True)
            switchRow.Write.Invoke(switchRow.DefaultValue.Invoke())
            Flush()
            Check("panelpages:extctl-reset-default",
                  Not switchRow.DefaultValue.Invoke() AndAlso Not ExchangeCommands.TakesCommands() AndAlso ExternalControlWindow.ActiveInstance Is Nothing,
                  "default=" & switchRow.DefaultValue.Invoke().ToString() & " on=" & ExchangeCommands.TakesCommands().ToString())

            ' Turning switch ON from Settings opens ExternalControlWindow on view-this at T3.
            switchRow.Write.Invoke(True)
            Flush()
            Dim win = ExternalControlWindow.ActiveInstance
            Check("panelpages:extctl-open-on-switch-on",
                  ExchangeCommands.TakesCommands() AndAlso win IsNot Nothing AndAlso win.CurrentView = ExternalControlWindow.ViewThis,
                  If(win Is Nothing, "window not opened", win.CurrentView))

            ' Bidirectional live sync between Settings switch and T1 switch.
            Dim settingsBox = TryCast(switchRow.Create(Nothing), CheckBox)
            Dim t1Box = If(win Is Nothing, Nothing, FindByAutomationId(win.TargetView.Panel, "switch"))
            Dim t1Check = TryCast(t1Box, CheckBox)
            Dim bothOn = settingsBox IsNot Nothing AndAlso t1Check IsNot Nothing AndAlso
                AutomationProperties.GetAutomationId(settingsBox) = "switch" AndAlso
                CBool(settingsBox.IsChecked) AndAlso CBool(t1Check.IsChecked)
            If t1Check IsNot Nothing Then
                t1Check.IsChecked = False
                t1Check.RaiseEvent(New RoutedEventArgs(ButtonBase.ClickEvent))
                Flush()
            End If
            Dim bothOffFromT1 = settingsBox IsNot Nothing AndAlso Not ExchangeCommands.TakesCommands() AndAlso
                Not switchRow.Read.Invoke() AndAlso Not CBool(settingsBox.IsChecked)
            If settingsBox IsNot Nothing Then
                settingsBox.IsChecked = True
                settingsBox.RaiseEvent(New RoutedEventArgs(ButtonBase.ClickEvent))
                Flush()
            End If
            Dim bothOnFromSettings = t1Check IsNot Nothing AndAlso ExchangeCommands.TakesCommands() AndAlso
                switchRow.Read.Invoke() AndAlso CBool(t1Check.IsChecked)
            Check("panelpages:extctl-sync-with-t1", bothOn AndAlso bothOffFromT1 AndAlso bothOnFromSettings,
                  "bothOn=" & bothOn & " offFromT1=" & bothOffFromT1 & " onFromSettings=" & bothOnFromSettings)

            ' Search finds both rows; coupled help topic resolves to drives-network#e-external-control.
            Dim foundExt = CommanderSettings.FindRows(context, "External control")
            Dim foundRemote = CommanderSettings.FindRows(context, "Remote control")
            Dim swEntry = "drives-network/" & SettingsPagePanels.ExternalControlSwitchRowId
            Dim openEntry = "drives-network/" & SettingsPagePanels.ExternalControlOpenRowId
            Dim resolvedWin = Help.Resolve(CommanderHelpContent.ExternalControl)
            Dim resolvedRow = Help.Resolve(CommanderHelpContent.SettingsId("drives-network"), "external-control")
            Check("panelpages:extctl-search-and-help",
                  foundExt.Contains(swEntry) AndAlso foundExt.Contains(openEntry) AndAlso
                  foundRemote.Contains(swEntry) AndAlso foundRemote.Contains(openEntry) AndAlso
                  resolvedWin.HelpId = CommanderHelpContent.SettingsId("drives-network") AndAlso
                  resolvedWin.Anchor = "e-external-control" AndAlso
                  resolvedRow.HelpId = resolvedWin.HelpId AndAlso resolvedRow.Anchor = resolvedWin.Anchor,
                  resolvedWin.HelpId & "#" & resolvedWin.Anchor)
        Finally
            ExternalControlWindow.ActiveInstance?.Close()
            Flush()
            ExchangeCommands.SetTakesCommands(False)
            SharedPrefs.LanguageOverride = savedLanguage
            If File.Exists(savedSettings) Then File.Delete(savedSettings)
        End Try
    End Sub

    Private Function FindByAutomationId(node As DependencyObject, id As String) As FrameworkElement
        If node Is Nothing Then Return Nothing
        Dim fe = TryCast(node, FrameworkElement)
        If fe IsNot Nothing AndAlso String.Equals(AutomationProperties.GetAutomationId(fe), id, StringComparison.Ordinal) Then Return fe
        For Each child In LogicalTreeHelper.GetChildren(node)
            Dim dep = TryCast(child, DependencyObject)
            If dep Is Nothing Then Continue For
            Dim found = FindByAutomationId(dep, id)
            If found IsNot Nothing Then Return found
        Next
        Return Nothing
    End Function

    Private Sub CheckHotlist(w As CommanderWindow, folder As String)
        w.SetHotlist(New Hotlist())
        Dim window = CommanderSettings.Open(w, "hotlist")
        Flush()
        Dim pane = Find(Of HotlistPane)(window)
        w.AddToHotlist(folder)
        Flush()
        Check("panelpages:hotlist-page-follows", pane IsNot Nothing AndAlso pane.Lines.Items.Count = 1,
              If(pane Is Nothing, "no pane", CStr(pane.Lines.Items.Count)))
        If pane Is Nothing Then Return
        pane.Insert(New HotlistLine() With {.Kind = HotlistKind.Separator})
        pane.Insert(New HotlistLine() With {.Title = "tc", .Folder = "C:\tc", .KeyLetter = "t", .FromTc = True})
        Dim kept = Hotlist.Read(w.Store.SharedPart)
        Check("panelpages:hotlist-kept-at-once", kept.Lines.Count = 3 AndAlso kept.Lines.Any(Function(l) l.FromTc), CStr(kept.Lines.Count))
        Check("panelpages:hotlist-marks-tc", pane.Lines.Items.OfType(Of String)().Count(Function(s) s.Contains("(Total Commander)")) = 1)

        ' FILEDO-0832: HotlistPane buttons use FlatButtons.Template matching Settings buttons, and hotlist-add label/button do not repeat.
        Dim buttons As New List(Of Button)()
        CollectButtons(pane, buttons)
        Dim styledOk = buttons.Count >= 9 AndAlso buttons.All(Function(b) b.Template Is FlatButtons.Template AndAlso b.Background IsNot Nothing AndAlso b.BorderBrush IsNot Nothing)
        Dim ctx As New SettingsContext With {.Host = CommanderSettings.KitHost(w.Store), .Window = Function() w}
        Dim hotlistPage = DirectCast(SettingsPagePanels.BuildHotlist(ctx), SettingsPage)
        Dim addRow = CommanderSettings.AllRows(hotlistPage).OfType(Of ActionSetting)().FirstOrDefault(Function(r) r.Id = "hotlist-add")
        Dim addDistinct = addRow IsNot Nothing AndAlso addRow.Commands.Length > 0 AndAlso
            Not String.Equals(addRow.Caption, addRow.Commands(0).Caption, StringComparison.OrdinalIgnoreCase)
        Check("panelpages:hotlist-button-style", styledOk AndAlso addDistinct,
              $"buttons={buttons.Count} styled={styledOk} add={addRow?.Caption}/{addRow?.Commands(0)?.Caption}")
    End Sub

    Private Sub CollectButtons(node As DependencyObject, buttons As List(Of Button))
        If node Is Nothing Then Return
        Dim b = TryCast(node, Button)
        If b IsNot Nothing Then buttons.Add(b)
        For Each child In LogicalTreeHelper.GetChildren(node)
            Dim dep = TryCast(child, DependencyObject)
            If dep IsNot Nothing Then CollectButtons(dep, buttons)
        Next
    End Sub

    Private Function Find(Of T As DependencyObject)(node As DependencyObject) As T
        If node Is Nothing Then Return Nothing
        Dim found = TryCast(node, T)
        If found IsNot Nothing Then Return found
        Dim count = VisualTreeHelper.GetChildrenCount(node)
        If count = 0 Then
            Dim cc = TryCast(node, ContentControl)
            Dim inner = TryCast(cc?.Content, DependencyObject)
            If inner IsNot Nothing Then Return Find(Of T)(inner)
        End If
        For i = 0 To count - 1
            found = Find(Of T)(VisualTreeHelper.GetChild(node, i))
            If found IsNot Nothing Then Return found
        Next
        Return Nothing
    End Function

    Private Sub Flush()
        Dispatcher.CurrentDispatcher.Invoke(Sub()
                                            End Sub, DispatcherPriority.ContextIdle)
    End Sub

End Module
