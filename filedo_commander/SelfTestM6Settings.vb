Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Threading
Imports Sza.UiKit.Model

' Self-test for M6 Part 2 Settings pages (FILEDO-0724):
' - Find and sort > Rename presets
' - Find and sort > Compare and sync
' Verifies every row reads/writes the store, resets to default, wires into Multi-rename and SyncWindow,
' and is found by Settings search in all 5 languages (en, ru, uk, de, fr).
Friend Module SelfTestM6Settings

    Private ReadOnly NewPages As String() = {"rename-presets", "compare-sync"}

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check("m6-settings:" & name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "m6-settings")
        Directory.CreateDirectory(root)
        Dim store As New SettingsStore(Path.Combine(root, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store) With {.ProgramsInline = True}
        Dim host = CommanderSettings.KitHost(store)
        CommanderSettings.UseStore(store)
        Dim context As New SettingsContext With {.Host = host, .Window = Function() w}
        Try
            CheckPagesOpen(w)
            CheckRenamePresetsPage(w, context)
            CheckCompareSyncPage(w, store, context)
            CheckSearchInFiveLanguages(context)
        Finally
            CommanderSettings.CloseForGood()
            Flush()
            w.Close()
        End Try
    End Sub

    Private Sub CheckPagesOpen(w As CommanderWindow)
        Dim opened As New List(Of String)()
        For Each id In NewPages
            Dim window = CommanderSettings.Open(w, id)
            Flush()
            If window IsNot Nothing AndAlso window.CurrentPageId = id Then opened.Add(id)
        Next
        Dim groupsOk = CommanderSettings.GroupOf("rename-presets") = "find-sort" AndAlso
                       CommanderSettings.GroupOf("compare-sync") = "find-sort"
        Check("pages-open", opened.Count = NewPages.Length AndAlso groupsOk, String.Join(",", opened))
    End Sub

    Private Sub CheckRenamePresetsPage(w As CommanderWindow, context As SettingsContext)
        Dim page = SettingsPageRenamePresets.Build(context)
        Dim presetRows = CommanderSettings.AllRows(page).OfType(Of InfoSetting)().
            Where(Function(r) r.Id.StartsWith("rename-preset-", StringComparison.Ordinal)).ToList()
        Dim expectedIds = MultiRename.PresetIds.Select(Function(id) "rename-preset-" & id).ToList()
        Dim presetsOk = presetRows.Select(Function(r) r.Id).SequenceEqual(expectedIds) AndAlso
                        presetRows.All(Function(r) Not String.IsNullOrWhiteSpace(r.Value.Invoke()))

        Dim cyrRow = FindRow(Of BoolSetting)(page, "rename-cyrflip")
        Dim defaultOn = cyrRow.Read.Invoke() AndAlso w.MultiRenameShowsCyrFlip()
        cyrRow.Write.Invoke(False)
        Dim wroteOff = Not w.Store.SharedPart.GetFlag(SettingsPageRenamePresets.KeyCyrFlip, True) AndAlso
                       Not w.MultiRenameShowsCyrFlip()
        cyrRow.Write.Invoke(cyrRow.DefaultValue.Invoke())
        Dim resetOn = cyrRow.Read.Invoke() AndAlso w.MultiRenameShowsCyrFlip()

        Dim statusRow = FindRow(Of InfoSetting)(page, "rename-cyrflip-status")
        Dim statusText = If(statusRow IsNot Nothing, statusRow.Value.Invoke(), "")
        Dim statusOk = statusText = CommanderText.T("row.rename.cyrflip.found") OrElse
                       statusText = CommanderText.T("row.rename.cyrflip.missing")

        Check("rename-presets", presetsOk AndAlso defaultOn AndAlso wroteOff AndAlso resetOn AndAlso statusOk,
              $"presets={presetsOk} default={defaultOn} wrote={wroteOff} reset={resetOn} status={statusOk}")
    End Sub

    Private Sub CheckCompareSyncPage(w As CommanderWindow, store As SettingsStore, context As SettingsContext)
        Dim page = SettingsPageCompareSync.Build(context)
        Dim modeRow = FindRow(Of ChoiceSetting)(page, "sync-mode")
        Dim recurseRow = FindRow(Of BoolSetting)(page, "sync-recurse")
        Dim recycleRow = FindRow(Of InfoSetting)(page, "sync-recycle-bin")

        Dim defaultsOk = modeRow.Read.Invoke() = SettingsPageCompareSync.ModeContent AndAlso
                         Not SettingsPageCompareSync.IsQuickDefault(store) AndAlso
                         Not recurseRow.Read.Invoke() AndAlso
                         Not SettingsPageCompareSync.RecurseDefault(store)

        modeRow.Write.Invoke(SettingsPageCompareSync.ModeQuick)
        recurseRow.Write.Invoke(True)
        Dim wroteOk = SettingsPageCompareSync.IsQuickDefault(store) AndAlso
                      SettingsPageCompareSync.RecurseDefault(store)
        Dim win As New SyncWindow(Function(k) Brushes.Transparent, "en", "C:\l", "C:\r", Function() "",
                                  SettingsPageCompareSync.IsQuickDefault(store),
                                  SettingsPageCompareSync.RecurseDefault(store))
        Dim windowWired = win.QuickDefaultChecked AndAlso win.RecurseDefaultChecked

        modeRow.Write.Invoke(modeRow.DefaultValue.Invoke())
        recurseRow.Write.Invoke(recurseRow.DefaultValue.Invoke())
        Dim resetOk = modeRow.Read.Invoke() = SettingsPageCompareSync.ModeContent AndAlso
                      Not SettingsPageCompareSync.IsQuickDefault(store) AndAlso
                      Not recurseRow.Read.Invoke() AndAlso
                      Not SettingsPageCompareSync.RecurseDefault(store)
        Dim recycleOk = recycleRow IsNot Nothing AndAlso
                        recycleRow.Value.Invoke() = CommanderText.T("row.sync.recycleBin.always")

        Check("compare-sync", defaultsOk AndAlso wroteOk AndAlso windowWired AndAlso resetOk AndAlso recycleOk,
              $"defaults={defaultsOk} wrote={wroteOk} wired={windowWired} reset={resetOk} recycle={recycleOk}")
    End Sub

    Private Sub CheckSearchInFiveLanguages(context As SettingsContext)
        Dim previous = SharedPrefs.LanguageOverride
        Dim lost As New List(Of String)()
        Try
            For Each lang In SharedPrefs.Languages
                SharedPrefs.LanguageOverride = lang
                For Each pageId In NewPages
                    For Each row In CommanderSettings.AllRows(CommanderSettings.Entry(pageId).Build(context))
                        If Not CommanderSettings.FindRows(context, row.Caption).Contains(pageId & "/" & row.Id) Then
                            lost.Add(lang & ":" & pageId & "/" & row.Id)
                        End If
                    Next
                Next
                Dim kwRename = SettingsTexts.Words("kw.rename")
                If kwRename.Length = 0 OrElse Not CommanderSettings.FindRows(context, kwRename(0)).Any(Function(f) f.StartsWith("rename-presets/", StringComparison.Ordinal)) Then
                    lost.Add(lang & ":kw.rename")
                End If
                Dim kwSync = SettingsTexts.Words("kw.sync")
                If kwSync.Length = 0 OrElse Not CommanderSettings.FindRows(context, kwSync(0)).Any(Function(f) f.StartsWith("compare-sync/", StringComparison.Ordinal)) Then
                    lost.Add(lang & ":kw.sync")
                End If
            Next
        Finally
            SharedPrefs.LanguageOverride = previous
        End Try
        Check("search-5langs", lost.Count = 0, String.Join(",", lost.Take(10)))
    End Sub

    Private Function FindRow(Of T As SettingBase)(page As SettingsPage, id As String) As T
        For Each g In page.Groups
            For Each r In g.Rows
                If r.Id = id Then Return TryCast(r, T)
            Next
        Next
        Return Nothing
    End Function

    Private Sub Flush()
        Dim frame As New DispatcherFrame()
        Dispatcher.CurrentDispatcher.BeginInvoke(DispatcherPriority.Background,
            New Action(Sub() frame.Continue = False))
        Dispatcher.PushFrame(frame)
    End Sub

End Module
