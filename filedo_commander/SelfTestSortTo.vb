Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' filedo_commander.exe --selftest rows of FILEDO-0698 ("sortto:"): the Sort to bar, the sorting mode and
' its digits. The destinations come from a synthetic reader, jobs go to a recording sink, the window
' is never shown and no file is moved.
Friend Module SelfTestSortTo

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check("sortto:" & name, ok, detail)
    End Sub

    Private Sub Show(host As PanelHost, folder As String)
        Dim items = New List(Of PanelItem) From {PanelItem.Parent()}
        items.AddRange(Directory.GetFiles(folder).OrderBy(Function(f) f).Select(Function(f) New PanelItem(Path.GetFileName(f), 1, DateTime.Now, False)))
        host.View.Apply(New TimedReadResult(ReadOutcome.Shown, folder, New FolderReader.Result(folder, items, 0, TimeSpan.Zero)), Nothing)
    End Sub

    Private Function CursorName(w As CommanderWindow) As String
        Return If(w.LeftHost.View.List.CursorItem Is Nothing, "", w.LeftHost.View.List.CursorItem.Name)
    End Function

    Private Sub PutCursor(w As CommanderWindow, name As String)
        Dim list = w.LeftHost.View.List
        For i = 0 To list.Items.Count - 1
            If list.Items(i).Name = name Then list.MoveCursor(i)
        Next
    End Sub

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "sortto")
        Dim source = Path.Combine(root, "source")
        Dim target = Path.Combine(root, "target")
        Directory.CreateDirectory(source)
        Directory.CreateDirectory(target)
        For Each n In {"a.txt", "b.txt", "c.txt"}
            File.WriteAllText(Path.Combine(source, n), n)
        Next
        File.WriteAllText(Path.Combine(target, "c.txt"), "kept")
        Dim settings = New Dictionary(Of String, String) From {
            {"MoveOn1", target}, {"MoveOn2", source}, {"MoveOn3", Path.Combine(root, "gone")}}

        Dim store As New SettingsStore(Path.Combine(root, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store) With {.AltGrDown = Function() False, .ProgramsInline = True}
        Dim sink As New RecordingSink() With {.Folder = root}
        Try
            w.JobSink = sink
            w.CloseAnswerForTest = Function() "keep"
            w.Runs = New RunStore(Path.Combine(root, "store"))
            w.ReadSortSetting = Function(name) If(settings.ContainsKey(name), settings(name), "")
            w.RefreshSortBar()
            ' Under the panels, right above the key bar (FILEDO-1149): of the bottom rows only that one is docked before it.
            Dim rows = DirectCast(w.SortBarPanel.Parent, DockPanel).Children
            Check("bar-above-keys", DockPanel.GetDock(w.SortBarPanel) = Dock.Bottom AndAlso rows.IndexOf(w.SortBarPanel) = rows.IndexOf(w.BottomRow) + 1)
            Show(w.LeftHost, source)
            PutCursor(w, "a.txt")
            Dim slots = w.SortSlots
            Check("ten-slots-missing-marked", slots.Count = 10 AndAlso slots(0).Available AndAlso Not slots(2).Available AndAlso
                  slots(2).Folder.Length > 0 AndAlso Not slots(9).Available AndAlso slots(9).Digit = 0)

            Check("digit-outside-mode-types", Not w.HandleWindowKey(Key.D1, ModifierKeys.None) AndAlso sink.Requests.Count = 0)
            Dim entered = w.HandleWindowKey(Key.D, ModifierKeys.Control Or ModifierKeys.Shift) AndAlso w.SortMode
            Check("chord-enters", entered)
            Check("text-rests-in-mode", w.HandleTyped("x") AndAlso w.LeftHost.View.NameFilter.Length = 0)
            w.HandleWindowKey(Key.Escape, ModifierKeys.None)
            Check("esc-leaves", Not w.SortMode AndAlso Not w.HandleWindowKey(Key.D1, ModifierKeys.None))
            w.SortBarPanel.Children.OfType(Of Button)().First().RaiseEvent(New RoutedEventArgs(Primitives.ButtonBase.ClickEvent))
            Check("bar-click-enters-only", w.SortMode AndAlso sink.Requests.Count = 0)

            w.HandleWindowKey(Key.D2, ModifierKeys.None)
            w.HandleWindowKey(Key.D3, ModifierKeys.None)
            w.HandleWindowKey(Key.D4, ModifierKeys.None)
            Check("same-folder-missing-empty-no-job", sink.Requests.Count = 0, sink.Requests.Count.ToString())

            w.HandleWindowKey(Key.D1, ModifierKeys.None)
            Dim move = If(sink.Requests.Count = 1, String.Join(" ", sink.Requests(0).Handed), "")
            Check("digit-moves-keeping", move.StartsWith("move ", StringComparison.Ordinal) AndAlso
                  move.Contains("--on-conflict keep") AndAlso move.Contains(target), move)
            Check("move-advances-cursor", CursorName(w) = "b.txt", CursorName(w))

            w.LeftHost.View.List.SetMarks(Function(i) i.Name = "b.txt" OrElse i.Name = "c.txt", True)
            PutCursor(w, "b.txt")
            w.HandleWindowKey(Key.NumPad1, ModifierKeys.None)
            Check("selection-moves", sink.Requests.Count = 2 AndAlso w.LeftHost.View.List.MarkedCount = 0, sink.Requests.Count.ToString())

            PutCursor(w, "c.txt")
            w.HandleWindowKey(Key.D1, ModifierKeys.Shift)
            Dim copy = If(sink.Requests.Count = 3, String.Join(" ", sink.Requests(2).Handed), "")
            Check("shift-digit-copies-keeping", copy.Contains("copy ") AndAlso copy.Contains("--on-conflict keep") AndAlso
                  CursorName(w) = "c.txt", copy)
            Check("clash-named-and-kept", w.LeftHost.InfoText.Text.Contains("c.txt") AndAlso
                  File.ReadAllText(Path.Combine(target, "c.txt")) = "kept", w.LeftHost.InfoText.Text)
            CheckSettingsPage(w, store, sink, target)
        Finally
            w.Close()
        End Try
    End Sub

    ' The Find and sort > Sort to page (FILEDO-0722).
    Private Sub CheckSettingsPage(w As CommanderWindow, store As SettingsStore, sink As RecordingSink, target As String)
        Dim host = CommanderSettings.KitHost(store)
        CommanderSettings.UseStore(store)
        Dim context As New SettingsContext With {.Host = host, .Window = Function() w}
        Dim rows = CommanderSettings.AllRows(SettingsPageSortTo.Build(context)).ToList()
        Dim slots = rows.OfType(Of Sza.UiKit.Model.InfoSetting)().Select(Function(r) r.Value.Invoke()).ToList()
        Check("page-ten-destinations-marked", slots.Count = 10 AndAlso slots(0) = target AndAlso
              slots(2).Contains(CommanderText.T("sortto.missing")) AndAlso slots(9) = CommanderText.T("sortto.empty"),
              String.Join(" | ", slots))

        Dim nextRow = rows.OfType(Of Sza.UiKit.Model.BoolSetting)().Single()
        nextRow.Write.Invoke(False)
        Dim wrote = Not store.SharedPart.GetFlag(SettingsPageSortTo.KeyNextFile, True)
        Dim before = sink.Requests.Count
        PutCursor(w, "a.txt")
        w.HandleWindowKey(Key.D1, ModifierKeys.None)
        Check("page-next-file-off-applies-live", wrote AndAlso sink.Requests.Count = before + 1 AndAlso CursorName(w) = "a.txt", CursorName(w))
        nextRow.Write.Invoke(nextRow.DefaultValue.Invoke())
        Check("page-next-file-reset", nextRow.Read.Invoke() AndAlso store.SharedPart.GetFlag(SettingsPageSortTo.KeyNextFile, False))

        Dim previous = SharedPrefs.LanguageOverride
        Dim lost As New List(Of String)()
        Try
            For Each lang In SharedPrefs.Languages
                SharedPrefs.LanguageOverride = lang
                For Each row In CommanderSettings.AllRows(SettingsPageSortTo.Build(context))
                    If Not CommanderSettings.FindRows(context, row.Caption).Contains("sort-to/" & row.Id) Then lost.Add(lang & ":" & row.Id)
                Next
            Next
        Finally
            SharedPrefs.LanguageOverride = previous
        End Try
        Check("page-search-5langs", lost.Count = 0, String.Join(",", lost.Take(8)))
    End Sub
End Module
