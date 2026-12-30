Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports Sza.UiKit.Model

' The self-test rows of FILEDO-0470 (run from SelfTest.Run): the three Advanced pages build, every row
' has a default and a help anchor, Restart as administrator is offered from a folder standard users
' cannot write and not from a user-writable one (with the reason), moving the settings folder waits for
' its Apply and keeps every value, and the take-over preview, Take over and Undo work against a
' synthetic Total Commander folder. The real pointer file is never touched (PointerFileOverride).
Friend Module SelfTestAdvanced

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private ReadOnly TcLines As String() = {
        "[Configuration]", "DarkMode=0",
        "[DirMenu]", "menu1=Work", "cmd1=cd C:\Alpha", "menu2=Beta", "cmd2=cd C:\Beta",
        "[Shortcuts]", "F2=cm_RenameSingleFile", "C+K=cm_NoSuchCommand",
        "[Colors]", "BackColor=16777215", "ForeColor=0",
        "[lefttabs]", "0_path=C:\Alpha\", "1_path=C:\Beta\", "activetab=1",
        "[righttabs]", "0_path=D:\Gamma\", "activetab=0"}

    Friend Sub Run(scratch As String)
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        SharedPrefs.ValuesForTest(SharedPrefs.ThemeValueName) = "light"
        Dim store As New SettingsStore(Path.Combine(scratch, "advanced", "settings"), "SELFTEST-PC")
        Dim host = New CommanderKitHost(store)
        Dim owner As New CommanderWindow(store)
        Dim context As New SettingsContext With {.Host = host, .Window = Function() owner}

        CheckPages(context)
        CheckAnsiDecode()
        CheckAdmin(scratch)
        CheckMove(scratch, context, store)
        CheckTakeover(scratch, store)
        CheckTemp(scratch, context, store)
        CheckDefender(context)
        owner.Close()
        host.Dispose()
    End Sub

    Private Sub CheckPages(context As SettingsContext)
        Dim bad As New List(Of String)()
        For Each id In {"startup-windows", "settings-file", "total-commander"}
            Dim entry = CommanderSettings.Entry(id)
            If entry Is Nothing Then
                bad.Add(id & " missing")
                Continue For
            End If
            Dim rows = CommanderSettings.AllRows(entry.Build(context)).ToList()
            If rows.Count = 0 Then bad.Add(id & " empty")
            For Each row In rows
                If String.IsNullOrWhiteSpace(row.HelpAnchor) Then bad.Add(id & "/" & row.Id & " help")
                Dim defaultProp = row.GetType().GetProperty("DefaultValue")
                If defaultProp IsNot Nothing AndAlso defaultProp.GetValue(row) Is Nothing Then bad.Add(id & "/" & row.Id & " default")
            Next
        Next
        Check("advanced:three-pages", bad.Count = 0, String.Join(", ", bad))
        Dim general = CommanderSettings.AllRows(CommanderSettings.Entry("general").Build(context)).OfType(Of LinkSetting)().FirstOrDefault()
        Check("advanced:general-link", general IsNot Nothing AndAlso general.TargetPage = "total-commander")
        Dim order = CommanderSettings.RailOrder(CommanderSettings.BuildNavTree(context))
        Check("advanced:rail-before-about", order.IndexOf("total-commander") = order.Count - 2 AndAlso
                                            order.IndexOf("startup-windows") < order.IndexOf("settings-file"), String.Join(",", order))
    End Sub

    ' An ANSI ini (no byte-order mark, not UTF-8) decodes with the system ANSI code page, not Latin-1;
    ' UTF-8 still wins when the bytes are valid UTF-8 (FILEDO-0937).
    Private Sub CheckAnsiDecode()
        Dim sample = ChrW(&H416) & ChrW(&H451) & ChrW(&H43B) & ChrW(&H442) & ChrW(&H44B) & ChrW(&H439)
        Dim enc = TcIni.AnsiEncoding()
        Dim ansiBytes = enc.GetBytes(sample)
        Dim ansiDecoded = TcIni.Decode(ansiBytes)
        Check("advanced:tc-ini-ansi-decode", ansiDecoded = enc.GetString(ansiBytes), "codepage " & enc.CodePage)
        Dim utf8Decoded = TcIni.Decode(Encoding.UTF8.GetBytes(sample))
        Check("advanced:tc-ini-utf8-decode", utf8Decoded = sample)
    End Sub

    ' FILEDO-1089: the chosen folder is used at once, a folder that is away gives way to Windows' own, secrets never move.
    Private Sub CheckTemp(scratch As String, context As SettingsContext, store As SettingsStore)
        Dim savedRoot = CommanderTemp.RootOverride
        Dim target = Path.Combine(scratch, "advanced", "fast-temp")
        Dim row = CommanderSettings.AllRows(CommanderSettings.Entry("settings-file").Build(context)).OfType(Of PathSetting)().First(Function(r) r.Id = "temp-folder")
        Try
            CommanderTemp.RootOverride = Nothing
            Dim accepted = row.Validate.Invoke(target) Is Nothing AndAlso Directory.Exists(target) AndAlso Not Directory.EnumerateFileSystemEntries(target).Any()
            row.Write.Invoke(target)
            Check("advanced:temp-chosen-folder", accepted AndAlso store.PcPart.GetString(CommanderTemp.FolderSetting) = target AndAlso
                  CommanderTemp.Root.StartsWith(target, StringComparison.OrdinalIgnoreCase) AndAlso New ArchiveViews().Root = CommanderTemp.Root, CommanderTemp.Root)
            Check("advanced:temp-secrets-stay", CommanderTemp.PrivateRoot.StartsWith(Path.GetTempPath(), StringComparison.OrdinalIgnoreCase))
            Directory.Delete(target, True)
            Check("advanced:temp-folder-away", CommanderTemp.Base = Path.GetTempPath(), CommanderTemp.Base)
            Check("advanced:temp-refused", row.Validate.Invoke("\\server\share\temp") = CommanderText.T("temp.notLocal") AndAlso
                  row.Validate.Invoke("relative") = CommanderText.T("temp.notLocal") AndAlso row.Validate.Invoke("") Is Nothing)
        Finally
            row.Write.Invoke("")
            CommanderTemp.RootOverride = savedRoot
        End Try
        Check("advanced:temp-back-to-windows", CommanderTemp.Base = Path.GetTempPath())
    End Sub

    ' FILEDO-1871 (APP-COMMANDS section 22): Microsoft Defender group shows current state, previews exact
    ' CLI targets before elevation, runs add (--yes) and remove without touching Defender when declined,
    ' reports verified results, explains scanning loss and Store updates, and keeps Windows Security fallback.
    Private Sub CheckDefender(context As SettingsContext)
        Dim savedStatusRunner = CommanderAntivirus.StatusRunnerForTest
        Dim savedActionRunner = CommanderAntivirus.ActionRunnerForTest
        Dim savedElevated = CommanderAntivirus.IsElevatedOverride
        Dim savedCli = CommanderAntivirus.FindCliOverride
        Dim savedConfirm = SettingsPageAdvanced.ConfirmDefenderOverride
        Dim savedPackaged = PackagingInfo.OverrideForTest
        Try
            CommanderAntivirus.FindCliOverride = Function() "C:\Program Files\FileDO\filedo.exe"
            CommanderAntivirus.IsElevatedOverride = Function() False
            PackagingInfo.OverrideForTest = False
            Dim statusJson = "{""schemaVersion"":1,""status"":""done"",""exitCode"":0,""data"":{""state"":""unknown"",""paths"":[""C:\\Program Files\\FileDO""],""processes"":[""C:\\Program Files\\FileDO\\filedo.exe"",""C:\\Program Files\\FileDO\\filedo_commander.exe""]}}"
            Dim activeStatus = New AntivirusExecOutput With {.ExitCode = 0, .StdoutText = statusJson}
            CommanderAntivirus.StatusRunnerForTest = Function(exe, args) activeStatus

            ' All four CLI states plus inactive parse cleanly.
            Dim parsedStates = {
                CommanderAntivirus.ParseStatusOutput(0, statusJson.Replace("""unknown""", """excluded""")).State,
                CommanderAntivirus.ParseStatusOutput(0, statusJson.Replace("""unknown""", """partial""")).State,
                CommanderAntivirus.ParseStatusOutput(0, statusJson.Replace("""unknown""", """not-excluded""")).State,
                CommanderAntivirus.ParseStatusOutput(0, statusJson).State
            }
            Dim inactive = CommanderAntivirus.ParseStatusOutput(11, "{""status"":""failed"",""exitCode"":11,""reason"":""target-missing"",""data"":{""state"":""unknown"",""paths"":[],""processes"":[]}}")

            Dim page = CommanderSettings.Entry("startup-windows").Build(context)
            Dim rows = CommanderSettings.AllRows(page).Where(Function(r) r.Id.StartsWith("defender-", StringComparison.Ordinal)).ToList()
            Dim stateRow = rows.OfType(Of InfoSetting)().FirstOrDefault(Function(r) r.Id = "defender-state")
            Dim actionRow = rows.OfType(Of ActionSetting)().FirstOrDefault(Function(r) r.Id = "defender-open")
            Dim storeRow = rows.OfType(Of InfoSetting)().FirstOrDefault(Function(r) r.Id = "defender-store-note")
            Dim addCmd = actionRow?.Commands?.FirstOrDefault(Function(c) c.Id = "defender-add")
            Dim removeCmd = actionRow?.Commands?.FirstOrDefault(Function(c) c.Id = "defender-remove")
            Dim openCmd = actionRow?.Commands?.FirstOrDefault(Function(c) c.Id = "defender-open-run")

            Dim hintClean = Not CommanderText.T("row.adv.defender.hint", "en").Contains("Only you can add an exclusion", StringComparison.OrdinalIgnoreCase) AndAlso
                            Not CommanderText.T("row.adv.defender.hint", "ru").Contains("можете только вы", StringComparison.OrdinalIgnoreCase)
            Dim storeHiddenDesktop = storeRow IsNot Nothing AndAlso Not storeRow.VisibleWhen.Invoke()
            PackagingInfo.OverrideForTest = True
            Dim storeShownPackaged = storeRow IsNot Nothing AndAlso storeRow.VisibleWhen.Invoke()
            Dim storeConfirm = CommanderAntivirus.BuildConfirmText(True, CommanderAntivirus.ParseStatusOutput(0, statusJson), True, False)
            Dim storeNoteInConfirm = storeConfirm.Contains(CommanderText.T("adv.defender.storeNote"), StringComparison.Ordinal)
            PackagingInfo.OverrideForTest = False

            ' Decline confirmation: CLI action must not run.
            Dim calls As New List(Of String)()
            CommanderAntivirus.ActionRunnerForTest = Function(exe, args, elev)
                                                         calls.Add(String.Join(" ", args) & "|elev=" & elev.ToString())
                                                         Return New AntivirusExecOutput With {.ExitCode = 0}
                                                     End Function
            Dim seenConfirm As String = ""
            SettingsPageAdvanced.ConfirmDefenderOverride = Function(isAdd, q)
                                                               seenConfirm = q
                                                               Return False
                                                           End Function
            RunPumped(addCmd.Run(Nothing))
            Dim declinedNoOp = calls.Count = 0 AndAlso
                               seenConfirm.Contains("C:\Program Files\FileDO", StringComparison.Ordinal) AndAlso
                               seenConfirm.Contains("filedo_commander.exe", StringComparison.Ordinal)

            ' Confirmed add, UAC declined (1223): state stays unknown, cancelled notice shown.
            SettingsPageAdvanced.ConfirmDefenderOverride = Function(isAdd, q) True
            CommanderAntivirus.ActionRunnerForTest = Function(exe, args, elev)
                                                         calls.Add(String.Join(" ", args) & "|elev=" & elev.ToString())
                                                         Return New AntivirusExecOutput With {.Cancelled = True}
                                                     End Function
            RunPumped(addCmd.Run(Nothing))
            Dim uacCancelledOk = calls.Count = 1 AndAlso calls(0) = "antivirus add --yes --json|elev=True" AndAlso
                                 stateRow.Value.Invoke() = CommanderText.T("adv.defender.state.unknown") AndAlso
                                 SettingsPageAdvanced.LastDefenderNoticeForTest = CommanderText.T("adv.defender.cancelled")

            ' Confirmed add, exit 0: verified excluded state.
            calls.Clear()
            CommanderAntivirus.ActionRunnerForTest = Function(exe, args, elev)
                                                         calls.Add(String.Join(" ", args) & "|elev=" & elev.ToString())
                                                         Return New AntivirusExecOutput With {.ExitCode = 0}
                                                     End Function
            RunPumped(addCmd.Run(Nothing))
            Dim addedOk = calls.Count = 1 AndAlso calls(0) = "antivirus add --yes --json|elev=True" AndAlso
                          stateRow.Value.Invoke() = CommanderText.T("adv.defender.state.excluded") AndAlso
                          SettingsPageAdvanced.LastDefenderNoticeForTest = CommanderText.T("adv.defender.doneAdd")

            ' Confirmed remove, exit 0: no --yes, stale note shown, verified not-excluded state.
            calls.Clear()
            Dim seenRemoveConfirm As String = ""
            SettingsPageAdvanced.ConfirmDefenderOverride = Function(isAdd, q)
                                                               seenRemoveConfirm = q
                                                               Return True
                                                           End Function
            RunPumped(removeCmd.Run(Nothing))
            Dim removedOk = calls.Count = 1 AndAlso calls(0) = "antivirus remove --json|elev=True" AndAlso
                            seenRemoveConfirm.Contains(CommanderText.T("adv.defender.confirmRemoveStale"), StringComparison.Ordinal) AndAlso
                            stateRow.Value.Invoke() = CommanderText.T("adv.defender.state.notExcluded") AndAlso
                            SettingsPageAdvanced.LastDefenderNoticeForTest = CommanderText.T("adv.defender.doneRemove")

            ' Read-back mismatch (exit 1): failure notice mentions Windows Security, open command stays present.
            calls.Clear()
            CommanderAntivirus.ActionRunnerForTest = Function(exe, args, elev) New AntivirusExecOutput With {.ExitCode = 1}
            RunPumped(addCmd.Run(Nothing))
            Dim failFallbackOk = SettingsPageAdvanced.LastDefenderNoticeForTest = CommanderText.T("adv.defender.err.notVerified") AndAlso
                                 openCmd IsNot Nothing

            ' Already elevated: runs directly (elev=False) and reads JSON state.
            calls.Clear()
            CommanderAntivirus.IsElevatedOverride = Function() True
            CommanderAntivirus.ActionRunnerForTest = Function(exe, args, elev)
                                                         calls.Add(String.Join(" ", args) & "|elev=" & elev.ToString())
                                                         Return New AntivirusExecOutput With {.ExitCode = 0, .StdoutText = statusJson.Replace("""unknown""", """excluded""")}
                                                     End Function
            RunPumped(addCmd.Run(Nothing))
            Dim directElevatedOk = calls.Count = 1 AndAlso calls(0) = "antivirus add --yes --json|elev=False" AndAlso
                                   stateRow.Value.Invoke() = CommanderText.T("adv.defender.state.excluded")

            Check("advanced:defender-paths",
                  parsedStates.SequenceEqual({"excluded", "partial", "not-excluded", "unknown"}) AndAlso inactive.DefenderInactive AndAlso
                  stateRow IsNot Nothing AndAlso actionRow IsNot Nothing AndAlso addCmd IsNot Nothing AndAlso removeCmd IsNot Nothing AndAlso openCmd IsNot Nothing AndAlso
                  rows.All(Function(r) r.HelpAnchor = "defender-open") AndAlso
                  hintClean AndAlso storeHiddenDesktop AndAlso storeShownPackaged AndAlso storeNoteInConfirm AndAlso
                  declinedNoOp AndAlso uacCancelledOk AndAlso addedOk AndAlso removedOk AndAlso failFallbackOk AndAlso directElevatedOk,
                  $"declined={declinedNoOp} uacCancel={uacCancelledOk} add={addedOk} remove={removedOk} fail={failFallbackOk} direct={directElevatedOk}")
        Finally
            CommanderAntivirus.StatusRunnerForTest = savedStatusRunner
            CommanderAntivirus.ActionRunnerForTest = savedActionRunner
            CommanderAntivirus.IsElevatedOverride = savedElevated
            CommanderAntivirus.FindCliOverride = savedCli
            SettingsPageAdvanced.ConfirmDefenderOverride = savedConfirm
            SettingsPageAdvanced.LastDefenderNoticeForTest = Nothing
            PackagingInfo.OverrideForTest = savedPackaged
        End Try
    End Sub

    ' The commands continue on the dispatcher (they Await on the UI thread), so a blocking wait on this thread would
    ' never end: pump it until the task is done, at most 20 s.
    Private Sub RunPumped(task As System.Threading.Tasks.Task)
        Dim waited = System.Diagnostics.Stopwatch.StartNew()
        While Not task.IsCompleted
            If waited.ElapsedMilliseconds > 20000 Then Throw New TimeoutException("the command did not finish in 20 s")
            Dim frame As New System.Windows.Threading.DispatcherFrame()
            System.Windows.Threading.Dispatcher.CurrentDispatcher.BeginInvoke(
                System.Windows.Threading.DispatcherPriority.Background, Sub() frame.Continue = False)
            System.Windows.Threading.Dispatcher.PushFrame(frame)
            If Not task.IsCompleted Then System.Threading.Thread.Sleep(5)
        End While
        task.GetAwaiter().GetResult()
    End Sub

    Private Sub CheckAdmin(scratch As String)
        Dim protectedDir = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles))
        Check("advanced:admin-offered-protected", CommanderPlace.AdminRefusal(protectedDir, False, False) Is Nothing)
        Dim reason = CommanderPlace.AdminRefusal(scratch, False, False)
        Check("advanced:admin-not-offered-user-folder", reason = CommanderText.T("adv.admin.userFolder"), reason)
        Check("advanced:admin-not-offered-elevated", CommanderPlace.AdminRefusal(protectedDir, True, False) = CommanderText.T("adv.admin.already"))
        Check("advanced:admin-hidden-store", CommanderPlace.AdminRefusal(protectedDir, False, True) = CommanderText.T("adv.admin.store"))
        ' FILEDO-0512: Commander asks the same packaged-mode probe as FileDO's window.
        Dim saved = PackagingInfo.OverrideForTest
        Try
            PackagingInfo.OverrideForTest = True
            Dim storeSeen = CommanderPlace.IsStoreBuild()
            PackagingInfo.OverrideForTest = False
            Dim desktopSeen = CommanderPlace.IsStoreBuild()
            PackagingInfo.OverrideForTest = Nothing
            Check("advanced:store-build-shared-probe", storeSeen AndAlso Not desktopSeen AndAlso
                                                      CommanderPlace.IsStoreBuild() = PackagingInfo.Probe(),
                  $"store={storeSeen} desktop={desktopSeen}")
        Finally
            PackagingInfo.OverrideForTest = saved
        End Try
    End Sub

    Private Sub CheckMove(scratch As String, context As SettingsContext, store As SettingsStore)
        store.SharedPart.SetString("selftest.value", "kept")
        store.SharedPart.SetNumber("selftest.number", 42)
        store.SharedPart.Save()
        store.PcPart.SetString("selftest.pc", "here")
        store.PcPart.Save()
        Dim target = Path.Combine(scratch, "advanced", "moved")

        Dim page = CommanderSettings.Entry("settings-file").Build(context)
        Dim folderRow = CommanderSettings.AllRows(page).OfType(Of PathSetting)().FirstOrDefault(Function(r) r.Id = "settings-folder")
        Dim moveSet = DirectCast(page, SettingsPage).DraftSets?.FirstOrDefault(Function(d) d.Id = SettingsPageAdvanced.MoveSet)
        Check("advanced:move-needs-apply", folderRow IsNot Nothing AndAlso folderRow.Apply = ApplyMode.Draft AndAlso
                                           folderRow.DraftSet = SettingsPageAdvanced.MoveSet AndAlso moveSet IsNot Nothing)
        Dim asked = 0
        SettingsPageAdvanced.ConfirmMoveOverride = Function(q)
                                                       asked += 1
                                                       Return True
                                                   End Function
        Try
            Dim values As New DraftValues()
            values.SetValue("settings-folder", target)
            Dim result = moveSet.Apply(values).GetAwaiter().GetResult()
            Dim moved As New SettingsStore(target, "SELFTEST-PC")
            Check("advanced:move-keeps-values", result Is DraftResult.Applied AndAlso asked = 1 AndAlso
                                                CommanderPlace.ChosenFolder() = Path.GetFullPath(target) AndAlso
                                                moved.SharedPart.GetString("selftest.value") = "kept" AndAlso
                                                moved.SharedPart.GetNumber("selftest.number", 0) = 42 AndAlso
                                                moved.PcPart.GetString("selftest.pc") = "here",
                  "asked " & asked & ", pointer " & CommanderPlace.ChosenFolder())
            Dim again = CommanderPlace.MoveSettings(store, target, Path.Combine(scratch, "advanced", "default"))
            Check("advanced:move-refuses-occupied", again = CommanderText.T("adv.place.occupied"), again)
            Dim back = CommanderPlace.MoveSettings(moved, "", Path.Combine(scratch, "advanced", "default"))
            Check("advanced:move-back-to-default", back Is Nothing AndAlso CommanderPlace.ChosenFolder() Is Nothing, back)
        Finally
            SettingsPageAdvanced.ConfirmMoveOverride = Nothing
        End Try
    End Sub

    Private Sub CheckTakeover(scratch As String, store As SettingsStore)
        Dim tc = Path.Combine(scratch, "advanced", "tc")
        Directory.CreateDirectory(tc)
        File.WriteAllText(Path.Combine(tc, "wincmd.ini"), String.Join(vbCrLf, TcLines), New UnicodeEncoding(False, True))
        store.PcPart.SetString(SettingsPageAdvanced.PointedTcSetting, tc)
        Dim s As TcSettings = Nothing
        Dim preview = SettingsPageAdvanced.TcPreview(store, s)
        Check("advanced:tc-preview", s IsNot Nothing AndAlso preview.Any(Function(l) l.StartsWith("Hotlist: 2", StringComparison.Ordinal)) AndAlso
                                     preview.Any(Function(l) l.StartsWith("Not taken: ", StringComparison.Ordinal)), String.Join(" | ", preview))
        Dim beforeScheme = store.SharedPart.GetString(SchemeLibrary.SchemeSetting)
        Dim problem = SettingsPageAdvanced.TakeOver(store, 0)
        Check("advanced:tc-take-over", problem Is Nothing AndAlso store.SharedPart.GetString(SchemeLibrary.SchemeSetting) = TcTakeover.SchemeId AndAlso
                                       TcTakeover.CanUndo(store), problem)
        Check("advanced:tc-undo", TcTakeover.Undo(store) AndAlso store.SharedPart.GetString(SchemeLibrary.SchemeSetting) = beforeScheme AndAlso
                                  Not TcTakeover.CanUndo(store))
        store.PcPart.SetString(SettingsPageAdvanced.PointedTcSetting, Path.Combine(scratch, "advanced", "no-tc"))
        Dim none = SettingsPageAdvanced.TcPreview(store, s)
        Check("advanced:tc-not-found", s Is Nothing AndAlso none.Count = 1 AndAlso none(0) = CommanderText.T("adv.tc.notFound"), String.Join(" | ", none))
    End Sub

End Module
