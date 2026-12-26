Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Windows
Imports System.Windows.Controls

' The program finder's part of filedo_commander.exe --selftest (FILEDO-0405). Fake copies are empty
' files in the scratch folder; the sources are handed in, so nothing on this PC is read or started
' except two small .cmd copies that prove the time limit and the reading of an answer.
Friend Module SelfTestPrograms

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    ' Sources that answer from the scratch folder only.
    Private NotInheritable Class FakeSources
        Inherits FinderSources
        Public Property Running As New List(Of String)()
        Public Property Dirs As New List(Of String)()
        Public Property AppPathValue As String
        Public Property Store As New List(Of Tuple(Of String, String))()
        Public Property Entries As New List(Of String())()
        Public Property Extra As New List(Of String)()
        Public Property Records As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Public Property OpenCommandExe As String
        Public Overrides Function InstallRecordExe(productId As String) As String
            Dim v As String = Nothing
            Return If(Records.TryGetValue(productId, v), v, Nothing)
        End Function
        Public Overrides Function RegisteredProgramRecords() As IEnumerable(Of RegisteredProgramRecord)
            Return Array.Empty(Of RegisteredProgramRecord)()
        End Function
        Public Overrides Function ApplicationsOpen(exeName As String) As String
            Return OpenCommandExe
        End Function
        Public Overrides Function RunningPaths(exeName As String) As IEnumerable(Of String)
            Return Running
        End Function
        Public Overrides Function PathDirs() As IEnumerable(Of String)
            Return Dirs
        End Function
        Public Overrides Function AppPath(exeName As String) As String
            Return AppPathValue
        End Function
        Public Overrides Function StoreCopies(packageName As String, exeName As String) As IEnumerable(Of Tuple(Of String, String))
            Return Store
        End Function
        Public Overrides Function UninstallEntries() As IEnumerable(Of String())
            Return Entries
        End Function
        Public Overrides Function ExtraFolders(folderKey As String) As IEnumerable(Of String)
            Return Extra
        End Function
    End Class

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "programs")
        Directory.CreateDirectory(root)
        CheckOrder(root)
        CheckAbsentAndFunctions(root)
        CheckProbe(root)
        CheckRecordAndVersion(root)
        CheckWindow(root)
        CheckSettingsWindowAndPathCommands(root)
        CheckM3FrameFmsAndStreams(root)
        CheckAssistantFolderMenu(root)
        SelfTestProgramsExtra.Run(root)
        SelfTestDeclaredActions.Run(root)
    End Sub

    Private Function Fake(root As String, folder As String, exe As String) As String
        Dim dir = Path.Combine(root, folder)
        Directory.CreateDirectory(dir)
        Dim p = Path.Combine(dir, exe)
        File.WriteAllBytes(p, Array.Empty(Of Byte)())
        Return p
    End Function

    Private Function Cyr() As KnownProgram
        Return ProgramFinder.Known().First(Function(k) k.Key = "cyrflip")
    End Function

    Private Sub CheckOrder(root As String)
        Const exe = "CyrFlip.exe"
        Dim s As New FakeSources()
        s.Pinned("cyrflip") = Fake(root, "pinned", exe)
        s.Running.Add(Fake(root, "running", exe))
        Fake(root, "onpath", exe)
        s.Dirs.AddRange({Path.Combine(root, "nothing-here"), Path.Combine(root, "onpath")})
        s.AppPathValue = Fake(root, "apppaths", exe)
        s.Store.Add(Tuple.Create(Fake(root, "store", exe), CStr(Nothing)))
        Dim setup = Fake(root, "setup", exe)
        s.Entries.Add({"SerZhyAle.CyrFlip_Microsoft.Winget.Source_8wekyb3d8bbwe", "CyrFlip", Path.Combine(root, "setup"), ""})
        s.Entries.Add({"{OTHER}", "Something else", Path.Combine(root, "other"), ""})
        Fake(root, "scoop", exe)
        s.Extra.Add(Path.Combine(root, "scoop"))
        Dim finder As New ProgramFinder(s) With {.Prober = Function(p) New ProbeResult()}

        Dim all = finder.CopiesOf(Cyr(), s.Entries)
        Check("programs:order-first-four", all.Count = ProgramFinder.MaxCopies AndAlso
              all.Select(Function(c) c.Source).SequenceEqual({CopySource.Pinned, CopySource.Running, CopySource.PathDir, CopySource.AppPaths}),
              String.Join(",", all.Select(Function(c) c.Source.ToString())))
        Check("programs:running-flag", all(1).Running AndAlso Not all(0).Running)

        ' Without the pinned and the running copy: the PATH wins, the Store copy that cannot be called is listed, not used.
        s.Pinned.Clear()
        s.Running.Clear()
        Dim found = finder.FindAll({Cyr()})(0)
        Check("programs:order-path-first", found.InUse IsNot Nothing AndAlso found.InUse.Source = CopySource.PathDir,
              If(found.InUse?.Source.ToString(), "none"))
        Check("programs:several-copies", found.Copies.Count = 4 AndAlso
              found.Copies.Select(Function(c) c.Source).SequenceEqual({CopySource.PathDir, CopySource.AppPaths, CopySource.Store, CopySource.Uninstall}),
              String.Join(",", found.Copies.Select(Function(c) c.Source.ToString())))
        Check("programs:store-listed-not-called", found.Copies(2).Callable = False AndAlso found.InUse IsNot found.Copies(2))
        Check("programs:same-path-once", found.Copies.Select(Function(c) c.Path).Distinct(StringComparer.OrdinalIgnoreCase).Count() = found.Copies.Count)

        ' Only an uncallable Store copy: the program is listed but not installed for Commander.
        Dim storeOnly As New FakeSources()
        storeOnly.Store.Add(Tuple.Create(Path.Combine(root, "store", exe), CStr(Nothing)))
        Dim so = New ProgramFinder(storeOnly) With {.Prober = Function(p) New ProbeResult()}.FindAll({Cyr()})(0)
        Dim ipMgr = ProgramFinder.Known().First(Function(k) k.Key = "ipmanager")
        Dim sIp As New FakeSources()
        Fake(root, "ip-onpath", "internal_IP_manager.exe")
        sIp.Dirs.Add(Path.Combine(root, "ip-onpath"))
        Dim askedIp = 0
        Dim quiet = New ProgramFinder(sIp) With {.Prober = Function(p)
                                                               askedIp += 1
                                                               Return New ProbeResult()
                                                           End Function}.FindAll({ipMgr})(0)
        Check("programs:no-verb-not-asked", quiet.Installed AndAlso askedIp = 0 AndAlso quiet.Offers("prog.ipmanager.open"))
        Check("programs:store-only-not-in-use", so.Copies.Count = 1 AndAlso Not so.Installed AndAlso Not so.Offers("prog.cyrflip.open"))

        ' The rows of Settings > My programs.
        Dim rows = ProgramFinder.Rows({found})
        Check("programs:rows", rows.Count = 1 AndAlso rows(0).Installed AndAlso rows(0).Path = found.InUse.Path AndAlso
                               rows(0).OtherCopies.Count = 3 AndAlso Not rows(0).Running)
    End Sub

    Private Sub CheckAbsentAndFunctions(root As String)
        Dim none As New FakeSources()
        Dim absent = New ProgramFinder(none) With {.Prober = Function(p) New ProbeResult()}.FindAll()
        Check("programs:absent-all", absent.Count = 7 AndAlso absent.All(Function(f) Not f.Installed AndAlso f.Copies.Count = 0))
        Check("programs:absent-offers-nothing", absent.All(Function(f) CommanderWindow.HandOffIds.All(Function(id) Not f.Offers(id))))

        ' FMS_Win shows "Open in FMS_Win" only when its copy lists the verb "open".
        Dim s As New FakeSources()
        Fake(root, "fms", "FastMediaSorter_LITE.exe")
        s.Dirs.Add(Path.Combine(root, "fms"))
        Dim fms = ProgramFinder.Known().First(Function(k) k.Key = "fms")
        Dim old = New ProgramFinder(s) With {.Prober = Function(p) New ProbeResult()}.FindAll({fms})(0)
        Check("programs:no-verb-no-item", old.Installed AndAlso Not old.Offers("prog.fms.open"))
        Dim answer As New ProbeResult()
        ProgramFinder.ReadManifest("{""schemaVersion"":1,""cliVersion"":""1.4"",""commands"":[{""name"":""open""},{""name"":""file current""}]}", answer)
        Dim current = New ProgramFinder(s) With {.Prober = Function(p) answer}.FindAll({fms})(0)
        Check("programs:verb-listed-item-shows", current.Offers("prog.fms.open") AndAlso current.Offers("prog.fms.folder") AndAlso
                                                 current.Probe.CommandSet = "1.4")

        ' The kept answers survive a save and are not asked again.
        Dim store As New SettingsStore(Path.Combine(root, "settings"), "SELFTEST-PC")
        Dim asked = 0
        Dim finder As New ProgramFinder(s) With {.Prober = Function(p)
                                                               asked += 1
                                                               Return answer
                                                           End Function}
        finder.FindAll({fms})
        ProgramFinder.WriteCache(store.PcPart, finder.Cache)
        store.PcPart.Save()
        Dim again As New SettingsStore(Path.Combine(root, "settings"), "SELFTEST-PC")
        Dim second As New ProgramFinder(s) With {.Cache = ProgramFinder.ReadCache(again.PcPart), .Prober = Function(p)
                                                                                                          asked += 1
                                                                                                          Return answer
                                                                                                      End Function}
        Dim kept = second.FindAll({fms})(0)
        Check("programs:answer-kept", asked = 1 AndAlso kept.Offers("prog.fms.open"), "asked " & asked)
        ProgramFinder.Pin(again.PcPart, "fms", Path.Combine(root, "fms", "FastMediaSorter_LITE.exe"))
        Check("programs:pin-read", ProgramFinder.ReadPinned(again.PcPart).ContainsKey("fms"))
    End Sub

    ' SIBLING-INVOCATION rules 1 and 2 (FILEDO-0567): the per-user record and the installer's open command come right
    ' after the pinned path, a stale or relative record is skipped, and the highest answering cliVersion wins.
    Private Sub CheckRecordAndVersion(root As String)
        Const exe = "CyrFlip.exe"
        Dim cyrId = Cyr().ProductIds(0)
        Check("programs:product-ids", ProgramFinder.Known().All(Function(k) k.ProductIds.Length > 0 AndAlso k.ProductIds.All(Function(i) i.StartsWith("SerZhyAle.", StringComparison.Ordinal))) AndAlso
              ProgramFinder.Known().First(Function(k) k.Key = "sharemanager").ProductIds(0) = "SerZhyAle.FastMediaSorter.ShareManager" AndAlso
              ProgramFinder.Known().First(Function(k) k.Key = "fms").ProductIds(0) = "SerZhyAle.FastMediaSorter")

        Dim s As New FakeSources()
        s.Pinned("cyrflip") = Fake(root, "rec-pinned", exe)
        s.Records(cyrId) = Fake(root, "rec-record", exe)
        s.OpenCommandExe = Fake(root, "rec-apps", exe)
        s.Running.Add(Fake(root, "rec-running", exe))
        Fake(root, "rec-path", exe)
        s.Dirs.Add(Path.Combine(root, "rec-path"))
        Dim finder As New ProgramFinder(s) With {.Prober = Function(p) New ProbeResult()}
        Dim none As New List(Of String())()
        Dim copies = finder.CopiesOf(Cyr(), none)
        Check("programs:record-order", copies.Select(Function(c) c.Source).SequenceEqual({CopySource.Pinned, CopySource.Record, CopySource.Applications, CopySource.Running}),
              String.Join(",", copies.Select(Function(c) c.Source.ToString())))
        s.Pinned.Clear()
        s.Running.Clear()
        copies = finder.CopiesOf(Cyr(), none)
        Check("programs:record-before-open-command-and-path", copies.Select(Function(c) c.Source).SequenceEqual({CopySource.Record, CopySource.Applications, CopySource.PathDir}),
              String.Join(",", copies.Select(Function(c) c.Source.ToString())))
        Dim used = finder.FindAll({Cyr()})(0)
        Check("programs:record-in-use", used.InUse IsNot Nothing AndAlso used.InUse.Source = CopySource.Record AndAlso
                                        String.Equals(used.InUse.Path, s.Records(cyrId), StringComparison.OrdinalIgnoreCase))

        ' A record whose file is gone is stale: the program is found by the later steps.
        s.Records(cyrId) = Path.Combine(root, "rec-gone", exe)
        Dim stale = finder.FindAll({Cyr()})(0)
        Check("programs:stale-record-skipped", stale.InUse IsNot Nothing AndAlso stale.Copies.All(Function(c) c.Source <> CopySource.Record) AndAlso
                                               stale.InUse.Source = CopySource.Applications)
        ' A record is read only as an absolute path, even when a file of that relative name exists.
        Dim here = Directory.GetCurrentDirectory()
        Try
            Dim relative = Path.Combine("rec-relative", exe)
            Fake(root, "rec-relative", exe)
            Directory.SetCurrentDirectory(root)
            s.Records(cyrId) = relative
            Dim viaRelative = finder.CopiesOf(Cyr(), none)
            Check("programs:relative-record-ignored", viaRelative.All(Function(c) c.Source <> CopySource.Record))
        Finally
            Directory.SetCurrentDirectory(here)
        End Try
        s.Records.Clear()
        s.OpenCommandExe = Nothing
        Dim pathOnly = finder.FindAll({Cyr()})(0)
        Check("programs:no-record-later-steps", pathOnly.InUse IsNot Nothing AndAlso pathOnly.InUse.Source = CopySource.PathDir)

        ' The open command of the installer, as the registry spells it.
        Check("programs:open-command-quoted", ProgramFinder.ExeOfCommand("""C:\Program Files\FileDO Commander\filedo_commander.exe"" ""%1""") = "C:\Program Files\FileDO Commander\filedo_commander.exe")
        Check("programs:open-command-plain", ProgramFinder.ExeOfCommand("C:\x y\a.EXE %1") = "C:\x y\a.EXE")
        Check("programs:open-command-empty", ProgramFinder.ExeOfCommand("") Is Nothing AndAlso ProgramFinder.ExeOfCommand("rundll32 x,y") Is Nothing)

        ' Dotted command-set versions compare by number: 1.10 is above 1.4.
        Check("programs:command-set-compare", ProgramFinder.CompareCommandSet("1.10", "1.4") > 0 AndAlso ProgramFinder.CompareCommandSet("1.4", "1.4") = 0 AndAlso
                                              ProgramFinder.CompareCommandSet("", "1.0") < 0 AndAlso ProgramFinder.CompareCommandSet("1.4.1", "1.4") > 0 AndAlso
                                              ProgramFinder.CompareCommandSet("2", "1.9") > 0)

        ' Several copies of a program with a verb function: the highest answering cliVersion wins, a pin wins over it.
        Const fmsExe = "FastMediaSorter_LITE.exe"
        Dim fms = ProgramFinder.Known().First(Function(k) k.Key = "fms")
        Dim mute = Fake(root, "ver-mute", fmsExe)
        Dim low = Fake(root, "ver-low", fmsExe)
        Dim high = Fake(root, "ver-high", fmsExe)
        Fake(root, "ver-mute2", fmsExe)
        Dim says As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase) From {{low, "1.4"}, {high, "1.10"}}
        Dim asked As New List(Of String)()
        Dim prober = Function(p As String) As ProbeResult
                         asked.Add(p)
                         Dim r As New ProbeResult()
                         Dim ver As String = Nothing
                         If says.TryGetValue(p, ver) Then ProgramFinder.ReadManifest("{""cliVersion"":""" & ver & """,""commands"":[{""name"":""open""}]}", r)
                         Return r
                     End Function
        Dim v As New FakeSources()
        v.Dirs.AddRange({Path.Combine(root, "ver-mute"), Path.Combine(root, "ver-low"), Path.Combine(root, "ver-high")})
        Dim pf As New ProgramFinder(v) With {.Prober = prober}
        Dim ranked = pf.FindAll({fms})(0)
        Check("programs:highest-answering-version", ranked.InUse IsNot Nothing AndAlso String.Equals(ranked.InUse.Path, high, StringComparison.OrdinalIgnoreCase) AndAlso
                                                    ranked.Probe.CommandSet = "1.10" AndAlso ranked.Offers("prog.fms.open") AndAlso asked.Count = 3,
              If(ranked.InUse?.Path, "none") & " asked " & asked.Count)
        asked.Clear()
        Dim again = New ProgramFinder(v) With {.Cache = pf.Cache, .Prober = prober}.FindAll({fms})(0)
        Check("programs:ranking-answers-kept", String.Equals(again.InUse?.Path, high, StringComparison.OrdinalIgnoreCase) AndAlso asked.Count = 1 AndAlso
                                               String.Equals(asked(0), mute, StringComparison.OrdinalIgnoreCase), "asked " & asked.Count)
        asked.Clear()
        v.Pinned("fms") = low
        Dim pinned = New ProgramFinder(v) With {.Prober = prober}.FindAll({fms})(0)
        Check("programs:pin-beats-higher-version", pinned.InUse IsNot Nothing AndAlso pinned.InUse.Source = CopySource.Pinned AndAlso
                                                   String.Equals(pinned.InUse.Path, low, StringComparison.OrdinalIgnoreCase) AndAlso asked.Count = 1)
        asked.Clear()
        Dim silent As New FakeSources()
        silent.Dirs.AddRange({Path.Combine(root, "ver-mute"), Path.Combine(root, "ver-mute2")})
        Dim nobody = New ProgramFinder(silent) With {.Prober = prober}.FindAll({fms})(0)
        Check("programs:none-answers-first-used", nobody.InUse IsNot Nothing AndAlso String.Equals(nobody.InUse.Path, mute, StringComparison.OrdinalIgnoreCase) AndAlso
                                                  Not nobody.Probe.Answered AndAlso asked.Count = 2, "asked " & asked.Count)
        asked.Clear()
        Dim ipMgr2 = ProgramFinder.Known().First(Function(k) k.Key = "ipmanager")
        Fake(root, "ip-a", "internal_IP_manager.exe")
        Fake(root, "ip-b", "internal_IP_manager.exe")
        Dim twoIp As New FakeSources()
        twoIp.Dirs.AddRange({Path.Combine(root, "ip-a"), Path.Combine(root, "ip-b")})
        Dim launchOnly = New ProgramFinder(twoIp) With {.Prober = prober}.FindAll({ipMgr2})(0)
        Check("programs:no-ranking-without-verb", launchOnly.InUse IsNot Nothing AndAlso launchOnly.Copies.Count = 2 AndAlso asked.Count = 0)
    End Sub

    Private Sub CheckProbe(root As String)
        Dim silent = Path.Combine(root, "silent.cmd")
        File.WriteAllText(silent, "@ping -n 30 127.0.0.1 >nul" & vbCrLf)
        Dim watch = Stopwatch.StartNew()
        Dim r = ProgramFinder.Probe(silent, 700)
        watch.Stop()
        Check("programs:time-limit", r.TimedOut AndAlso Not r.Answered AndAlso watch.ElapsedMilliseconds < 5000,
              watch.ElapsedMilliseconds & " ms")
        Dim talking = Path.Combine(root, "talking.cmd")
        File.WriteAllText(talking, "@echo {""cliVersion"":""9.9"",""commands"":[{""name"":""open""}]}" & vbCrLf)
        Dim a = ProgramFinder.Probe(talking, 5000)
        Check("programs:probe-reads-answer", a.Answered AndAlso a.Verbs.Contains("open") AndAlso a.CommandSet = "9.9",
              String.Join(",", a.Verbs))
    End Sub

    Private Sub CheckWindow(root As String)
        Dim w As New CommanderWindow(New SettingsStore(Path.Combine(root, "window"), "SELFTEST-PC"))
        Try
            ' Before the search ends, and with nothing found, no hand-off can run or show.
            Check("programs:window-nothing-before", CommanderWindow.HandOffIds.All(Function(id) Not w.Actions.Find(id).CanRun))
            Dim s As New FakeSources()
            Fake(root, "win-cyr", "CyrFlip.exe")
            s.Dirs.Add(Path.Combine(root, "win-cyr"))
            Dim found = New ProgramFinder(s) With {.Prober = Function(p) New ProbeResult()}.FindAll()
            w.ApplyFoundPrograms(found, Nothing)
            Check("programs:window-found-shows", w.Actions.Find("prog.cyrflip.open").CanRun)
            Check("programs:window-absent-hidden", Not w.Actions.Find("prog.fms.open").CanRun AndAlso
                                                   Not w.Actions.Find("prog.ipmanager.open").CanRun AndAlso
                                                   Not w.Actions.Find("prog.doc2html.open").CanRun)
            Check("programs:names", CommanderWindow.HandOffIds.All(Function(id) Not String.IsNullOrEmpty(w.Actions.Find(id).Name("ru")) AndAlso
                                                                                 w.Actions.Find(id).Name("ru") <> "act." & id))
        Finally
            w.Close()
        End Try
    End Sub

    ' UI-11: "Search again" keeps the Settings window open, and Viewer/Editor accept bare PATH commands.
    Private Sub CheckSettingsWindowAndPathCommands(root As String)
        Dim savedHeadless = CommanderSettings.HeadlessForTest
        CommanderSettings.HeadlessForTest = True
        Dim store As New SettingsStore(Path.Combine(root, "ui11-settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Try
            w.ProgramsInline = True
            w.ProgramFinderFactory = Function(sources) New ProgramFinder(New FakeSources()) With {.Prober = Function(p) New ProbeResult()}
            CommanderSettings.UseStore(store)
            Dim host = CommanderSettings.KitHost(store)
            Dim ctx As New SettingsContext With {.Host = host, .Window = Function() w}
            Dim settingsWin = CommanderSettings.Open(w, "my-programs")
            Dim myProgramsPage = SettingsPagePrograms.BuildMyPrograms(ctx)
            Dim searchCmd = CommanderSettings.AllRows(myProgramsPage).
                OfType(Of Sza.UiKit.Model.ActionSetting)().
                Where(Function(r) r.Id = "programs-again").
                SelectMany(Function(r) If(r.Commands, Array.Empty(Of Sza.UiKit.Model.KitCommand)())).
                FirstOrDefault(Function(c) c.Id = "programs-search-again")
            Dim ranSearch = False
            If searchCmd IsNot Nothing AndAlso searchCmd.Run IsNot Nothing Then
                searchCmd.Run.Invoke(New Sza.UiKit.Model.CommandContext(Array.Empty(Of String)(), Array.Empty(Of Object)(), Nothing)).GetAwaiter().GetResult()
                ranSearch = True
            End If
            Dim keptOpen = ranSearch AndAlso settingsWin IsNot Nothing AndAlso
                           ReferenceEquals(CommanderSettings.Current, settingsWin) AndAlso
                           CommanderSettings.IsOpenVisible AndAlso Not settingsWin.IsVisible AndAlso
                           settingsWin.CurrentPageId = "my-programs"
            Check("settings:search-again-keeps-window", keptOpen,
                  "ran=" & ranSearch.ToString() & " same=" & ReferenceEquals(CommanderSettings.Current, settingsWin).ToString())

            Dim openWithPage = SettingsPagePrograms.BuildOpenWith(ctx)
            Dim openRows = CommanderSettings.AllRows(openWithPage).OfType(Of Sza.UiKit.Model.PathSetting)().ToList()
            Dim viewer = openRows.FirstOrDefault(Function(r) r.Id = "open-viewer")
            Dim editor = openRows.FirstOrDefault(Function(r) r.Id = "open-editor")
            Dim pathAccepted = False
            If viewer IsNot Nothing AndAlso editor IsNot Nothing Then
                viewer.Write.Invoke("notepad.exe")
                editor.Write.Invoke("code")
                pathAccepted = Not viewer.MustExist AndAlso Not editor.MustExist AndAlso
                               viewer.Read.Invoke() = "notepad.exe" AndAlso editor.Read.Invoke() = "code"
            End If
            Check("programs:path-command-accepted", pathAccepted,
                  If(viewer Is Nothing OrElse editor Is Nothing, "missing row",
                     $"viewer={viewer.Read.Invoke()}(mustExist={viewer.MustExist}) editor={editor.Read.Invoke()}(mustExist={editor.MustExist})"))
        Finally
            CommanderSettings.CloseForGood()
            CommanderSettings.HeadlessForTest = savedHeadless
            w.Close()
        End Try
    End Sub

    ' FILEDO-0434: selection-aware applicability across menu/command-list/pin/key, provider icons, twins,
    ' missing pinned copy, old cached manifests, old-copy update message, switch-off vs non-switch exit-12
    ' refusals, settings navigation only when advertised, Start/Background/Queue external jobs, safe
    ' no-overwrite outputs, elapsed time on the strip, and fake external program execution.
    Private Sub CheckM3FrameFmsAndStreams(root As String)
        Dim area = Path.Combine(root, "m3")
        Dim photosDir = Path.Combine(area, "photos")
        Dim outDir = Path.Combine(area, "out")
        Directory.CreateDirectory(Path.Combine(photosDir, "sub"))
        Directory.CreateDirectory(outDir)
        For Each fn In {"p1.jpg", "p2.png", "p3.webp", "notes.txt", "live.spres"}
            File.WriteAllText(Path.Combine(photosDir, fn), fn)
        Next

        ' 1. Missing pinned copy never silently falls back to a PATH copy; old meta-less cache refreshes once.
        Dim sPin As New FakeSources()
        Dim pathFms = Fake(area, "path-fms", "FastMediaSorter_LITE.exe")
        sPin.Dirs.Add(Path.Combine(area, "path-fms"))
        sPin.Pinned("fms") = Path.Combine(area, "gone-fms", "FastMediaSorter_LITE.exe")
        Dim fullFmsJson = "{""schemaVersion"":1,""exe"":""FastMediaSorter_LITE.exe"",""cliVersion"":""1.14"",""commands"":[" &
            "{""name"":""open"",""risk"":""safe"",""args"":[{""name"":""json""},{""name"":""result""}]}," &
            "{""name"":""slideshow start"",""risk"":""safe"",""args"":[{""name"":""json""},{""name"":""result""}]}," &
            "{""name"":""picture resize"",""forward"":""never"",""risk"":""writes-user-data"",""args"":[{""name"":""json""},{""name"":""result""}]}," &
            "{""name"":""picture sheet"",""forward"":""never"",""risk"":""writes-user-data"",""args"":[{""name"":""json""},{""name"":""result""}]}," &
            "{""name"":""picture compare"",""forward"":""never"",""risk"":""writes-user-data"",""args"":[{""name"":""json""},{""name"":""result""}]}," &
            "{""name"":""picture info"",""forward"":""never"",""risk"":""reads-user-data"",""args"":[{""name"":""json""},{""name"":""result""}]}," &
            "{""name"":""settings open"",""risk"":""safe"",""args"":[{""name"":""json""}]}," &
            "{""name"":""status"",""risk"":""safe"",""args"":[{""name"":""json""},{""name"":""result""}]}]}"
        Dim fullFmsProbe As New ProbeResult()
        ProgramFinder.ReadManifest(fullFmsJson, fullFmsProbe)
        Dim fmsKnown = ProgramFinder.Known().First(Function(k) k.Key = "fms")
        Dim missingPinned = New ProgramFinder(sPin) With {.Prober = Function(p) fullFmsProbe}.FindAll({fmsKnown})(0)
        Check("programs:missing-pinned-no-fallback", Not missingPinned.Installed AndAlso missingPinned.InUse Is Nothing AndAlso
              Not missingPinned.Offers("prog.fms.open") AndAlso Not missingPinned.Offers("prog.fms.resize"))

        Dim oldCacheStore As New SettingsStore(Path.Combine(area, "old-cache"), "SELFTEST-PC")
        oldCacheStore.PcPart.SetNode(ProgramFinder.CacheNode,
            System.Text.Json.Nodes.JsonNode.Parse("{""" & pathFms.Replace("\", "\\") & "|0"":{""set"":""1.4"",""verbs"":[""open""]}}"))
        Check("programs:old-cache-refreshed", ProgramFinder.ReadCache(oldCacheStore.PcPart).Count = 0)

        ' 2. StreamsPlayer manifest: companion console exe requirement and show --page settings-general discovery.
        Dim streamsJson18 = "{""schemaVersion"":1,""exe"":""StreamsPlayer.exe"",""cliVersion"":""1.8"",""commands"":[" &
            "{""name"":""show"",""risk"":""safe"",""args"":[{""name"":""page"",""kind"":""enum"",""values"":[""external-control"",""settings-general""]}]}," &
            "{""name"":""play"",""risk"":""safe"",""args"":[{""name"":""file""},{""name"":""json""},{""name"":""result""}]}," &
            "{""name"":""status"",""exe"":""StreamsPlayerCli.exe"",""risk"":""safe"",""args"":[{""name"":""json""},{""name"":""result""}]}," &
            "{""name"":""record start"",""exe"":""StreamsPlayerCli.exe"",""risk"":""writes-user-data"",""args"":[{""name"":""out""},{""name"":""result""}]}]}"
        Dim streamsJson17 = streamsJson18.Replace(",""settings-general""", "").Replace("""1.8""", """1.7""")
        Dim spProbe18 As New ProbeResult()
        ProgramFinder.ReadManifest(streamsJson18, spProbe18)
        Dim spProbe17 As New ProbeResult()
        ProgramFinder.ReadManifest(streamsJson17, spProbe17)
        Dim sStreams As New FakeSources()
        Dim streamsExeOnly = Fake(area, "streams-nocli", "StreamsPlayer.exe")
        sStreams.Dirs.Add(Path.Combine(area, "streams-nocli"))
        Dim streamsKnown = ProgramFinder.Known().First(Function(k) k.Key = "streams")
        Dim foundNoCli = New ProgramFinder(sStreams) With {.Prober = Function(p) spProbe18}.FindAll({streamsKnown})(0)
        Check("programs:streams-missing-cli-hides-record", foundNoCli.Installed AndAlso foundNoCli.Offers("prog.streams.play") AndAlso
              Not foundNoCli.Offers("prog.streams.record"))
        Dim streamsCli = Fake(area, "streams-nocli", "StreamsPlayerCli.exe")
        Dim foundWithCli = New ProgramFinder(sStreams) With {.Prober = Function(p) spProbe18}.FindAll({streamsKnown})(0)
        Dim foundOld17 = New ProgramFinder(sStreams) With {.Prober = Function(p) spProbe17}.FindAll({streamsKnown})(0)
        Check("programs:streams-cli-and-settings-page", foundWithCli.Offers("prog.streams.record") AndAlso
              String.Equals(foundWithCli.ExeForVerb("record start"), streamsCli, StringComparison.OrdinalIgnoreCase) AndAlso
              String.Equals(foundWithCli.ExeForVerb("play"), streamsExeOnly, StringComparison.OrdinalIgnoreCase) AndAlso
              CommanderWindow.OwnSettingsArguments(foundWithCli) IsNot Nothing AndAlso
              String.Join(" ", CommanderWindow.OwnSettingsArguments(foundWithCli)) = "show --page settings-general" AndAlso
              CommanderWindow.OwnSettingsArguments(foundOld17) Is Nothing)

        ' 3. Selection applicability, twins, pin/key guards, missing-copy removal and old-copy update message.
        Dim store As New SettingsStore(Path.Combine(area, "win-settings"), "SELFTEST-PC")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim w As New CommanderWindow(store)
        Dim sink As New RecordingSink() With {.Folder = area}
        w.JobSink = sink
        w.Runs = New RunStore(Path.Combine(area, "runs"))
        w.ProgramsInline = True
        w.CloseAnswerForTest = Function() "keep"
        Try
            ' Register a second twin provider action to prove twin deduplication in context menu vs both in command list.
            Dim altExe = Fake(area, "alt-cyr", "CyrFlip.exe")
            Dim altSheetSpec As New ProgramFunctionSpec With {
                .ProgramKey = "cyrflip", .ActionId = "prog.cyrflip.sheetTwinTest", .RequiredVerbs = {"picture sheet"},
                .Target = ActionTarget.File, .FileKinds = ProgramFinder.PictureKinds, .MinItems = 2,
                .MenuScope = ProgramMenuScope.Selection, .TwinKey = ProgramFinder.TwinSheet}
            Dim altCompareSpec As New ProgramFunctionSpec With {
                .ProgramKey = "cyrflip", .ActionId = "prog.cyrflip.compareTwinTest", .RequiredVerbs = {"picture compare"},
                .Target = ActionTarget.File, .FileKinds = ProgramFinder.PictureKinds, .MinItems = 2, .MaxItems = 2,
                .MenuScope = ProgramMenuScope.Selection, .TwinKey = ProgramFinder.TwinCompare}
            Dim altSheetAct As New CommanderAction(altSheetSpec.ActionId, 1, ActionTarget.File, ActionRuns.OwnerProgram) With {
                .Command = "cyrflip", .FileKinds = ProgramFinder.PictureKinds, .MinItems = 2,
                .MenuScope = ProgramMenuScope.Selection, .TwinKey = ProgramFinder.TwinSheet,
                .Title = Function(l) "Contact sheet (CyrFlip)"}
            Dim altCompareAct As New CommanderAction(altCompareSpec.ActionId, 1, ActionTarget.File, ActionRuns.OwnerProgram) With {
                .Command = "cyrflip", .FileKinds = ProgramFinder.PictureKinds, .MinItems = 2, .MaxItems = 2,
                .MenuScope = ProgramMenuScope.Selection, .TwinKey = ProgramFinder.TwinCompare,
                .Title = Function(l) "Compare pictures (CyrFlip)"}
            w.Actions.Add(altSheetAct)
            w.Actions.Add(altCompareAct)

            Dim altKnown As New KnownProgram With {
                .Key = "cyrflip", .Name = "CyrFlip", .ProductIds = {"SerZhyAle.CyrFlip"}, .ExeNames = {"CyrFlip.exe"},
                .UninstallPrefixes = {}, .DisplayNamePrefixes = {}, .PackageNames = {}, .FolderKeys = {},
                .FunctionSpecs = New List(Of ProgramFunctionSpec) From {altSheetSpec, altCompareSpec},
                .Functions = New Dictionary(Of String, String)(StringComparer.Ordinal) From {
                    {altSheetSpec.ActionId, "picture sheet"}, {altCompareSpec.ActionId, "picture compare"}}}
            Dim altProbe As New ProbeResult With {.Answered = True, .CommandSet = "1.18"}
            altProbe.Verbs.Add("picture sheet")
            altProbe.Verbs.Add("picture compare")
            Dim foundFms As New FoundProgram With {
                .Program = fmsKnown,
                .InUse = New ProgramCopy With {.Path = pathFms, .Source = CopySource.PathDir, .Callable = True},
                .Probe = fullFmsProbe}
            foundFms.Copies.Add(foundFms.InUse)
            Dim foundAlt As New FoundProgram With {
                .Program = altKnown,
                .InUse = New ProgramCopy With {.Path = altExe, .Source = CopySource.PathDir, .Callable = True},
                .Probe = altProbe}
            foundAlt.Copies.Add(foundAlt.InUse)
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {foundFms, foundAlt, foundWithCli}, Nothing)

            Dim item = Function(n As String, isDir As Boolean) New PanelItem(n, 10, DateTime.Now, isDir) With {.Marked = True}
            Dim threePhotos = ActionContext.ForSelection(photosDir, {item("p1.jpg", False), item("p2.png", False), item("p3.webp", False)}, Nothing)
            Dim twoPhotos = ActionContext.ForSelection(photosDir, {item("p1.jpg", False), item("p2.png", False)}, Nothing)
            Dim oneText = ActionContext.ForSelection(photosDir, {item("notes.txt", False)}, Nothing)
            Dim mixed = ActionContext.ForSelection(photosDir, {item("p1.jpg", False), item("notes.txt", False)}, Nothing)
            Dim oneSpres = ActionContext.ForSelection(photosDir, {item("live.spres", False)}, Nothing)
            Dim oneFolder = ActionContext.ForSelection(photosDir, {item("sub", True)}, Nothing)

            Dim menu3 = w.ProgramMenuItems(threePhotos)
            Dim menu2 = w.ProgramMenuItems(twoPhotos)
            Dim menuTxt = w.ProgramMenuItems(oneText)
            Dim menuMixed = w.ProgramMenuItems(mixed)
            Dim menuSpres = w.ProgramMenuItems(oneSpres)
            Dim menuFolder = w.ProgramMenuItems(oneFolder)

            Check("programs:three-photos-menu", menu3.Select(Function(m) m.ActionId).SequenceEqual({"prog.fms.resize", "prog.fms.sheet", "prog.fms.info"}) AndAlso
                  menu3.All(Function(m) m.IconPath = pathFms), String.Join(",", menu3.Select(Function(m) m.ActionId)))
            Check("programs:two-photos-compare-and-twin-once", menu2.Select(Function(m) m.ActionId).SequenceEqual({"prog.fms.resize", "prog.fms.sheet", "prog.fms.compare", "prog.fms.info"}),
                  String.Join(",", menu2.Select(Function(m) m.ActionId)))
            Check("programs:text-and-mixed-show-none", menuTxt.Count = 0 AndAlso menuMixed.Count = 0 AndAlso
                  Not w.CommandListRows(oneText).Any(Function(r) r.Item1.Id = "prog.fms.resize" OrElse r.Item1.Id = "prog.fms.sheet" OrElse r.Item1.Id = "prog.fms.compare" OrElse r.Item1.Id = "prog.fms.info" OrElse r.Item1.Id = "prog.streams.play"))
            Check("programs:spres-and-folder-menu", menuSpres.Select(Function(m) m.ActionId).SequenceEqual({"prog.streams.play"}) AndAlso
                  menuSpres(0).IconPath = streamsExeOnly AndAlso
                  menuFolder.Select(Function(m) m.ActionId).SequenceEqual({"prog.fms.folder", "prog.fms.slideshow", "prog.streams.record"}),
                  String.Join(",", menuFolder.Select(Function(m) m.ActionId)))

            ' Both twin providers remain in the command list; preference switches the context-menu winner.
            Dim cmd2Ids = w.CommandListRows(twoPhotos).Select(Function(r) r.Item1.Id).ToList()
            Dim bothInList = cmd2Ids.Contains("prog.fms.sheet") AndAlso cmd2Ids.Contains(altSheetSpec.ActionId) AndAlso
                             cmd2Ids.Contains("prog.fms.compare") AndAlso cmd2Ids.Contains(altCompareSpec.ActionId)
            store.SharedPart.SetString(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, "cyrflip")
            Dim menuPref = w.ProgramMenuItems(threePhotos)
            Check("programs:twin-preference-and-cmdlist", bothInList AndAlso
                  menuPref.Any(Function(m) m.ActionId = altSheetSpec.ActionId AndAlso m.IconPath = altExe) AndAlso
                  Not menuPref.Any(Function(m) m.ActionId = "prog.fms.sheet"),
                  String.Join(",", menuPref.Select(Function(m) m.ActionId)))
            store.SharedPart.SetString(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, "")

            ' Wrong selection cannot run via key, pin or RunAction.
            Dim userBar = w.BarSet.BarAt(BarPlace.Category, 3)
            w.PinAction("prog.fms.resize", userBar)
            w.PinAction("prog.fms.compare", userBar)
            Dim resizePin = userBar.Items.First(Function(i) i.Run?.Target = "prog.fms.resize")
            Dim comparePin = userBar.Items.First(Function(i) i.Run?.Target = "prog.fms.compare")
            w.Bindings.User("Ctrl+Alt+R") = "prog.fms.resize"
            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, photosDir,
                New FolderReader.Result(photosDir, New List(Of PanelItem) From {PanelItem.Parent(), item("notes.txt", False)}, 0, TimeSpan.Zero)), Nothing)
            w.SetActive(False)
            Dim beforeReqs = sink.Requests.Count
            Dim ranOnTxt = w.RunAction(w.Actions.Find("prog.fms.resize"), oneText) OrElse
                           w.RunAction(w.Actions.Find("prog.fms.compare"), threePhotos)
            w.HandleWindowKey(Key.R, ModifierKeys.Control Or ModifierKeys.Alt)
            w.RunBarButton(resizePin.Run, resizePin.DisplayName("en"))
            w.RunBarButtonOn(comparePin, {Path.Combine(photosDir, "p1.jpg"), Path.Combine(photosDir, "p2.png"), Path.Combine(photosDir, "p3.webp")})
            Check("programs:wrong-selection-blocked-everywhere", Not ranOnTxt AndAlso sink.Requests.Count = beforeReqs)

            ' Run-mode editor offered only for job actions (resize, sheet), never for window/immediate actions.
            Dim resizeEd = w.MakeButtonEditor(resizePin)
            Dim openEd = w.MakeButtonEditor(BarItem.Button(ButtonKind.Action, "prog.fms.open"))
            Dim compareEd = w.MakeButtonEditor(comparePin)
            Dim recordEd = w.MakeButtonEditor(BarItem.Button(ButtonKind.Action, "prog.streams.record"))
            Dim edOk = resizeEd.RunModeRow.Visibility = Visibility.Visible AndAlso
                       w.RunModeOfferedFor(BarItem.Button(ButtonKind.Action, "prog.fms.sheet").Run) AndAlso
                       openEd.RunModeRow.Visibility = Visibility.Collapsed AndAlso
                       compareEd.RunModeRow.Visibility = Visibility.Collapsed AndAlso
                       recordEd.RunModeRow.Visibility = Visibility.Collapsed
            resizeEd.Close()
            openEd.Close()
            compareEd.Close()
            recordEd.Close()
            Check("programs:run-mode-jobs-vs-immediate", edOk)

            ' Start, Background and Queue submit a single job with safe no-overwrite output paths (no --overwrite).
            File.WriteAllText(Path.Combine(outDir, "p1.jpg"), "existing")
            Dim modes = {Tuple.Create(JobPlace.Start, ""), Tuple.Create(JobPlace.Background, ""), Tuple.Create(JobPlace.Queue, "NAS")}
            For Each m In modes
                Dim mode = m
                w.ResizePromptForTest = Function(defFolder, enterPlace) New PictureResizeOptions With {
                    .DestinationFolder = outDir, .MaxSide = 1280, .Format = "jpg",
                    .Choice = New JobChoice With {.Place = mode.Item1, .QueueName = mode.Item2}}
                w.RunAction(w.Actions.Find("prog.fms.resize"), threePhotos)
            Next
            w.SheetPromptForTest = Function(defFile, enterPlace) New PictureSheetOptions With {
                .OutputFile = Path.Combine(outDir, "p1.jpg"),
                .Choice = New JobChoice With {.Place = JobPlace.Queue, .QueueName = "NAS"}}
            w.RunAction(w.Actions.Find("prog.fms.sheet"), threePhotos)
            Dim jobReqs = sink.Requests.Skip(beforeReqs).ToList()
            Dim firstResize = If(jobReqs.Count >= 4, jobReqs(0).External, Nothing)
            Dim sheetExt = If(jobReqs.Count >= 4, jobReqs(3).External, Nothing)
            Dim noOverwrite = firstResize IsNot Nothing AndAlso firstResize.Steps.Count = 3 AndAlso
                              firstResize.Steps.All(Function(st) Not st.Contains("--overwrite")) AndAlso
                              Not String.Equals(firstResize.Steps(0)(4), Path.Combine(outDir, "p1.jpg"), StringComparison.OrdinalIgnoreCase) AndAlso
                              firstResize.Steps(0)(4).EndsWith("p1-small.jpg", StringComparison.OrdinalIgnoreCase) AndAlso
                              sheetExt IsNot Nothing AndAlso sheetExt.Steps.Count = 1 AndAlso
                              Not sheetExt.Steps(0).Contains("--overwrite") AndAlso
                              Not String.Equals(sheetExt.Destination, Path.Combine(outDir, "p1.jpg"), StringComparison.OrdinalIgnoreCase)
            Check("programs:jobs-start-bg-queue-and-safe-output", jobReqs.Count = 4 AndAlso
                  jobReqs(0).Place = JobPlace.Start AndAlso jobReqs(1).Place = JobPlace.Background AndAlso
                  jobReqs(2).Place = JobPlace.Queue AndAlso jobReqs(2).QueueName = "NAS" AndAlso
                  jobReqs(3).Place = JobPlace.Queue AndAlso jobReqs(3).QueueName = "NAS" AndAlso noOverwrite,
                  $"count={jobReqs.Count} out0={If(firstResize?.Steps(0)(4), "-")} sheet={If(sheetExt?.Destination, "-")}")

            ' Old copy: exposes only advertised verbs; pinned button or bound key on fitting selection shows Update message.
            Dim oldProbe As New ProbeResult()
            ProgramFinder.ReadManifest("{""cliVersion"":""1.4"",""commands"":[{""name"":""open""}]}", oldProbe)
            Dim oldFms As New FoundProgram With {
                .Program = fmsKnown,
                .InUse = New ProgramCopy With {.Path = pathFms, .Source = CopySource.Pinned, .Callable = True},
                .Probe = oldProbe}
            oldFms.Copies.Add(oldFms.InUse)
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {oldFms}, Nothing)
            Dim oldMenu3 = w.ProgramMenuItems(threePhotos)
            Dim oldCmd3 = w.CommandListRows(threePhotos).Select(Function(r) r.Item1.Id).ToList()
            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, photosDir,
                New FolderReader.Result(photosDir, New List(Of PanelItem) From {
                    PanelItem.Parent(), item("p1.jpg", False), item("p2.png", False), item("p3.webp", False)}, 0, TimeSpan.Zero)), Nothing)
            w.ActiveHost.InfoText.Text = ""
            w.HandleWindowKey(Key.R, ModifierKeys.Control Or ModifierKeys.Alt)
            Dim keyUpdateNote = w.ActiveHost.InfoText.Text
            w.ActiveHost.InfoText.Text = ""
            w.RunBarButton(resizePin.Run, resizePin.DisplayName("en"))
            Dim pinUpdateNote = w.ActiveHost.InfoText.Text
            Check("programs:old-copy-exposes-only-advertised-and-updates", oldMenu3.Count = 0 AndAlso
                  Not oldCmd3.Contains("prog.fms.resize") AndAlso oldCmd3.Contains("prog.fms.folder") AndAlso
                  keyUpdateNote = "Update Fast Media Sorter & Sharing to use this." AndAlso
                  pinUpdateNote = "Update Fast Media Sorter & Sharing to use this.",
                  keyUpdateNote & " / " & pinUpdateNote)

            ' Pointing at a missing copy removes its functions from all entry points (menu, command list, bars, keys).
            w.ShowCategory(3)
            Dim visibleOnOld = w.TopBarItems.Children.OfType(Of Button)().Any(Function(b) DirectCast(b.Tag, BarItem) Is resizePin)
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {missingPinned}, Nothing)
            Dim visibleWhenMissing = w.TopBarItems.Children.OfType(Of Button)().Any(Function(b) DirectCast(b.Tag, BarItem) Is resizePin)
            w.ActiveHost.InfoText.Text = ""
            w.HandleWindowKey(Key.R, ModifierKeys.Control Or ModifierKeys.Alt)
            Check("programs:missing-copy-removes-everywhere", visibleOnOld AndAlso Not visibleWhenMissing AndAlso
                  w.ProgramMenuItems(threePhotos).Count = 0 AndAlso w.ProgramMenuItems(oneFolder).Count = 0 AndAlso
                  Not w.CommandListRows(threePhotos).Any(Function(r) r.Item1.Id.StartsWith("prog.fms.", StringComparison.Ordinal)) AndAlso
                  w.ActiveHost.InfoText.Text = "")

            ' 4. Refusals: off flag in status, exit-12 switch-off, non-switch exit-12, settings button opening own settings,
            ' plus fake external .cmd execution for compare, info, slideshow and broadcast playback.
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {foundFms, foundWithCli}, Nothing)
            Dim refCaptured As New List(Of Tuple(Of String, String, Boolean))()
            w.OnSwitchRefusalForTest = Sub(fp, line, canOpen) refCaptured.Add(Tuple.Create(fp.Program.Key, line, canOpen))

            ' Fake replies: status off flag on StreamsPlayer `record start` (and never passing --json to record start).
            Dim seenCalls As New List(Of String)()
            w.ProgramCallRunner = Function(exe, args, pj, pr, wd)
                                      seenCalls.Add(Path.GetFileName(exe) & ":" & String.Join(" ", args) & "|json=" & pj.ToString())
                                      If args(0) = "status" Then
                                          Return ProgramFunctions.ClassifyReply(0, "{""status"":""done"",""exitCode"":0,""data"":{""acceptsRestrictedCommands"":false}}", "")
                                      End If
                                      Return New ProgramCallReply With {.ExitCode = 0}
                                  End Function
            w.RunAction(w.Actions.Find("prog.streams.record"), oneFolder)
            Dim offFlagOk = refCaptured.Count = 1 AndAlso refCaptured(0).Item1 = "streams" AndAlso refCaptured(0).Item3 AndAlso
                            refCaptured(0).Item2.Contains("StreamsPlayer") AndAlso
                            refCaptured(0).Item2.Contains(ProgramFunctions.SwitchNameFor("streams", "StreamsPlayer", "en")) AndAlso
                            seenCalls.Count = 1 AndAlso seenCalls(0).StartsWith("StreamsPlayerCli.exe:status", StringComparison.OrdinalIgnoreCase)

            ' Fake reply: exit-12 switch-off on FMS_Win `picture compare`, plus dialog button opens FMS settings and never flips switch.
            refCaptured.Clear()
            w.ProgramCallRunner = Function(exe, args, pj, pr, wd)
                                      Return ProgramFunctions.ClassifyReply(12, "{""status"":""refused"",""exitCode"":12,""reason"":""switch-off"",""message"":""off""}", "")
                                  End Function
            w.RunAction(w.Actions.Find("prog.fms.compare"), twoPhotos)
            Dim launchedSettings As New List(Of String)()
            w.HandOffStart = Sub(psi) launchedSettings.Add(Path.GetFileName(psi.FileName) & " " & String.Join(" ", psi.ArgumentList))
            Dim dlg = ProgramSwitchPrompt.Build(Nothing, foundFms, True, Sub() w.OpenOwnSettings(foundFms), "en", AddressOf w.Role)
            Dim openBtn = DirectCast(dlg.Content, StackPanel).Children.OfType(Of StackPanel)().First().Children.OfType(Of Button)().First()
            openBtn.RaiseEvent(New RoutedEventArgs(Button.ClickEvent))
            Dim dlgSp = ProgramSwitchPrompt.Build(Nothing, foundWithCli, True, Sub() w.OpenOwnSettings(foundWithCli), "en", AddressOf w.Role)
            Dim openSpBtn = DirectCast(dlgSp.Content, StackPanel).Children.OfType(Of StackPanel)().First().Children.OfType(Of Button)().First()
            openSpBtn.RaiseEvent(New RoutedEventArgs(Button.ClickEvent))
            Dim dlgOldSp = ProgramSwitchPrompt.Build(Nothing, foundOld17, CommanderWindow.OwnSettingsArguments(foundOld17) IsNot Nothing,
                                                     Sub() w.OpenOwnSettings(foundOld17), "en", AddressOf w.Role)
            Dim oldSpButtons = DirectCast(dlgOldSp.Content, StackPanel).Children.OfType(Of StackPanel)().First().Children.OfType(Of Button)().Count()
            dlg.Close()
            dlgSp.Close()
            dlgOldSp.Close()
            Dim exit12SwitchOk = refCaptured.Count = 1 AndAlso refCaptured(0).Item1 = "fms" AndAlso refCaptured(0).Item3 AndAlso
                                 refCaptured(0).Item2.Contains("Fast Media Sorter & Sharing") AndAlso
                                 refCaptured(0).Item2.Contains(ProgramFunctions.SwitchNameFor("fms", "Fast Media Sorter & Sharing", "en")) AndAlso
                                 launchedSettings.SequenceEqual({"FastMediaSorter_LITE.exe settings open general", "StreamsPlayer.exe show --page settings-general"}) AndAlso
                                 oldSpButtons = 1

            ' Fake reply: non-switch exit 12 (`needs-person` on password-protected broadcast) does NOT blame the switch.
            refCaptured.Clear()
            w.ActiveHost.InfoText.Text = ""
            w.ProgramCallRunner = Function(exe, args, pj, pr, wd)
                                      Return ProgramFunctions.ClassifyReply(12, "{""status"":""refused"",""exitCode"":12,""reason"":""needs-person"",""message"":""Link password required.""}", "")
                                  End Function
            w.RunAction(w.Actions.Find("prog.streams.play"), oneSpres)
            Dim nonSwitchOk = refCaptured.Count = 0 AndAlso w.ActiveHost.InfoText.Text.Contains("Link password required.") AndAlso
                              Not w.ActiveHost.InfoText.Text.Contains("turn on")
            Check("programs:refusals-off-flag-exit12-and-nonswitch", offFlagOk AndAlso exit12SwitchOk AndAlso nonSwitchOk,
                  String.Join(" | ", launchedSettings) & " / " & w.ActiveHost.InfoText.Text)

            ' Real fake .cmd script execution for compare, info, slideshow and record start (no --json on record start).
            Dim fakeScript = Path.Combine(area, "fake-prog.cmd")
            Dim logFile = Path.Combine(area, "fake-calls.log")
            File.WriteAllText(fakeScript,
                "@echo off" & vbCrLf &
                "echo %*>>""" & logFile & """" & vbCrLf &
                "if ""%1 %2""==""picture compare"" (" & vbCrLf &
                "  echo {""status"":""done"",""exitCode"":0,""data"":{""same"":false,""verdict"":""differ"",""firstWidth"":800,""firstHeight"":600,""secondWidth"":800,""secondHeight"":600,""diffPercent"":12.5}}" & vbCrLf &
                "  exit /b 0" & vbCrLf &
                ")" & vbCrLf &
                "if ""%1 %2""==""picture info"" (" & vbCrLf &
                "  echo {""status"":""done"",""exitCode"":0,""data"":{""count"":1,""passed"":true,""items"":[{""name"":""p1.jpg"",""readable"":true,""width"":1920,""height"":1080,""format"":""jpeg"",""hasAlpha"":false,""orientation"":""normal"",""bytes"":2048}]}}" & vbCrLf &
                "  exit /b 0" & vbCrLf &
                ")" & vbCrLf &
                "echo {""status"":""done"",""exitCode"":0,""data"":{""acceptsRestrictedCommands"":true,""title"":""Jazz FM""}}" & vbCrLf &
                "exit /b 0" & vbCrLf)
            foundFms.InUse.Path = fakeScript
            foundWithCli.InUse.Path = fakeScript
            foundWithCli.Probe.VerbExes.Clear()
            Dim shownResults As New List(Of String)()
            w.OnProgramResultForTest = Sub(title, lines) shownResults.Add(title & ": " & String.Join("; ", lines))
            w.ProgramCallRunner = Function(exe, args, pj, pr, wd) ProgramFunctions.RunCommand(exe, args, pj, pr, wd)
            w.RunAction(w.Actions.Find("prog.fms.compare"), twoPhotos)
            w.RunAction(w.Actions.Find("prog.fms.info"), twoPhotos)
            w.RunAction(w.Actions.Find("prog.fms.slideshow"), oneFolder)
            w.RunAction(w.Actions.Find("prog.streams.play"), oneSpres)
            w.RunAction(w.Actions.Find("prog.streams.record"), oneFolder)
            Dim logged = If(File.Exists(logFile), File.ReadAllLines(logFile), Array.Empty(Of String)())
            Dim recordLine = logged.FirstOrDefault(Function(l) l.StartsWith("record start", StringComparison.OrdinalIgnoreCase))
            Check("programs:fake-external-immediate-calls",
                  shownResults.Count = 2 AndAlso (shownResults(0).Contains("12.5%") OrElse shownResults(0).Contains((12.5).ToString("0.0", CultureInfo.CurrentCulture) & "%")) AndAlso shownResults(1).Contains("1920x1080") AndAlso
                  logged.Any(Function(l) l.StartsWith("open ", StringComparison.OrdinalIgnoreCase)) AndAlso
                  logged.Any(Function(l) l.StartsWith("slideshow start", StringComparison.OrdinalIgnoreCase)) AndAlso
                  logged.Any(Function(l) l.StartsWith("play --file", StringComparison.OrdinalIgnoreCase)) AndAlso
                  recordLine IsNot Nothing AndAlso Not recordLine.Contains("--json"),
                  String.Join(" || ", shownResults) & " | rec=" & If(recordLine, "none"))

            ' 5. Elapsed time on the jobs strip until terminal result, plus end-of-job switch-off refusal via PollJobs.
            Dim extCards = Path.Combine(area, "ext-cards")
            Directory.CreateDirectory(extCards)
            Dim fakeNow = DateTime.Now
            w.Feed = New JobFeed(extCards) With {.Since = fakeNow.AddMinutes(-1), .Clock = Function() fakeNow}
            Dim extEvents = Path.Combine(area, "ext-run1.jsonl")
            Dim startedIso = New DateTimeOffset(fakeNow.AddSeconds(-42)).ToString("yyyy-MM-ddTHH:mm:sszzz", CultureInfo.InvariantCulture)
            Dim outJson = outDir.Replace("\", "\\")
            Dim inJson = Path.Combine(photosDir, "p1.jpg").Replace("\", "\\")
            Dim cardPath1 = Path.Combine(extCards, "ext1.json")
            File.WriteAllText(cardPath1,
                "{""schemaVersion"":1,""runId"":""ext1"",""verb"":""picture resize"",""state"":""running"",""startedAt"":""" & startedIso & """," &
                """pid"":0,""eventsPath"":""" & extEvents.Replace("\", "\\") & """,""stopPath"":""" & (extEvents & ".stop").Replace("\", "\\") & """," &
                """origin"":""owner"",""place"":""queue"",""queue"":""NAS"",""args"":[""FastMediaSorter_LITE.exe"",""picture"",""resize"",""" & inJson & """,""--out"",""" & outJson & "\\p1-small.jpg"",""" & outJson & """]}",
                New UTF8Encoding(False))
            w.RefreshStrip()
            Dim runningStrip = If(w.StripLines.Count = 1, w.StripLineText(w.StripLines(0)), "")
            Dim runningDest = If(w.StripLines.Count = 1, w.StripLines(0).Destination, "")
            Dim expectedSince = String.Format(CultureInfo.CurrentCulture, CommanderText.T("strip.since", "en"), "0:42")
            File.AppendAllText(extEvents, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Done""}}" & vbLf, New UTF8Encoding(False))
            File.WriteAllText(cardPath1,
                "{""schemaVersion"":1,""runId"":""ext1"",""verb"":""picture resize"",""state"":""done"",""startedAt"":""" & startedIso & """," &
                """finishedAt"":""" & New DateTimeOffset(fakeNow).ToString("yyyy-MM-ddTHH:mm:sszzz", CultureInfo.InvariantCulture) & """," &
                """verdict"":""Done"",""exitCode"":0,""pid"":0,""eventsPath"":""" & extEvents.Replace("\", "\\") & """,""stopPath"":""" & (extEvents & ".stop").Replace("\", "\\") & """," &
                """origin"":""owner"",""place"":""queue"",""queue"":""NAS"",""args"":[""FastMediaSorter_LITE.exe"",""picture"",""resize"",""" & inJson & """,""--out"",""" & outJson & "\\p1-small.jpg"",""" & outJson & """]}",
                New UTF8Encoding(False))
            File.SetLastWriteTimeUtc(cardPath1, DateTime.UtcNow.AddSeconds(5))
            w.RefreshStrip()
            Dim doneStrip = If(w.StripLines.Count = 1, w.StripLineText(w.StripLines(0)), "")
            Check("programs:strip-elapsed-until-result",
                  runningStrip.Contains(expectedSince) AndAlso String.Equals(runningDest, outDir, StringComparison.OrdinalIgnoreCase) AndAlso
                  w.StripLines.Count = 1 AndAlso w.StripLines(0).State = StripState.Done AndAlso
                  doneStrip.Contains("100%") AndAlso Not doneStrip.Contains("0:42"),
                  runningStrip & " => " & doneStrip)

            refCaptured.Clear()
            w.ResizePromptForTest = Function(defFolder, enterPlace) New PictureResizeOptions With {
                .DestinationFolder = outDir, .MaxSide = 1280, .Format = "jpg",
                .Choice = New JobChoice With {.Place = JobPlace.Start}}
            w.RunAction(w.Actions.Find("prog.fms.resize"), twoPhotos)
            Dim swReqAnsId = "t" & sink.Requests.Count.ToString(CultureInfo.InvariantCulture)
            Dim swEvents = Path.Combine(area, swReqAnsId & ".jsonl")
            File.WriteAllText(swEvents,
                "{""schemaVersion"":1,""kind"":""finding"",""data"":{""severity"":""error"",""message"":""off""}}" & vbLf &
                "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Not proven"",""reason"":""switch-off""}}" & vbLf,
                New UTF8Encoding(False))
            w.PollJobs()
            Check("programs:job-end-switch-off-opens-prompt",
                  refCaptured.Count = 1 AndAlso refCaptured(0).Item1 = "fms" AndAlso refCaptured(0).Item3,
                  $"captured={refCaptured.Count}")
        Finally
            w.Close()
        End Try
    End Sub

    Private NotInheritable Class FakeAssistantMenuSources
        Inherits AssistantSources
        Public Property Dirs As New List(Of String)()
        Public Property Store As New List(Of Tuple(Of String, String))()
        Public Overrides Function PathDirs() As IEnumerable(Of String)
            Return Dirs
        End Function
        Public Overrides Function WinGetLinkDirs() As IEnumerable(Of String)
            Return Enumerable.Empty(Of String)()
        End Function
        Public Overrides Function AppPath(exeName As String) As String
            Return Nothing
        End Function
        Public Overrides Function ApplicationsOpen(exeName As String) As String
            Return Nothing
        End Function
        Public Overrides Function InstallRecordExe(productId As String) As String
            Return Nothing
        End Function
        Public Overrides Function UninstallEntries() As IEnumerable(Of String())
            Return Enumerable.Empty(Of String())()
        End Function
        Public Overrides Function StoreCopies(packageName As String, exeName As String) As IEnumerable(Of Tuple(Of String, String))
            Return Store
        End Function
        Public Overrides Function StoreAumid(packagePrefix As String, appId As String) As String
            Return Nothing
        End Function
    End Class

    Private NotInheritable Class FakeAssistantStarter
        Implements IProcessStarter
        Public ReadOnly Started As New List(Of ProcessStartInfo)()
        Public Property FailWith As Exception
        Public Sub Start(info As ProcessStartInfo) Implements IProcessStarter.Start
            If FailWith IsNot Nothing Then Throw FailWith
            Started.Add(New ProcessStartInfo(info.FileName, info.Arguments) With {
                .WorkingDirectory = info.WorkingDirectory,
                .UseShellExecute = info.UseShellExecute,
                .CreateNoWindow = info.CreateNoWindow})
        End Sub
    End Class

    Private NotInheritable Class FakeAssistantClipboard
        Implements IClipboardWriter
        Public ReadOnly Writes As New List(Of String)()
        Public Property FailWith As Exception
        Public Sub WriteText(text As String) Implements IClipboardWriter.WriteText
            If FailWith IsNot Nothing Then Throw FailWith
            Writes.Add(text)
        End Sub
    End Class

    ' FILEDO-0733: Commander folder context menu and Shift+F10 assistant discovery, unavailable/stale
    ' filtering, explicit user choice, special-character folder handoff without reading contents.
    Private Sub CheckAssistantFolderMenu(root As String)
        Dim area = Path.Combine(root, "assistant-menu")
        Dim plainFolder = Path.Combine(area, "plain folder")
        Dim specialFolder = Path.Combine(area, "sp ace & (par) ^pct%_!'-_")
        Directory.CreateDirectory(plainFolder)
        Directory.CreateDirectory(specialFolder)
        Const sentinelFile = "secret_child_name_9f3a.txt"
        Const sentinelBody = "PRIVATE_CONTENT_DO_NOT_READ_7c21"
        File.WriteAllText(Path.Combine(specialFolder, sentinelFile), sentinelBody, New UTF8Encoding(False))

        Dim store As New SettingsStore(Path.Combine(area, "settings"), "SELFTEST-PC")
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim w As New CommanderWindow(store)
        Dim starter As New FakeAssistantStarter()
        Dim clipboard As New FakeAssistantClipboard()
        w.AssistantLauncherForTest = New AssistantLauncher(starter, clipboard)
        Try
            w.LeftHost.NavigateTo(plainFolder)
            SelfTest.PumpUntilListed(w.LeftHost, plainFolder)
            w.SetActive(False)
            Dim capturedMenu As ContextMenu = Nothing
            w.OnSelectionMenuForTest = Sub(m) capturedMenu = m

            Dim hasAssistantEntry = Function(menu As ContextMenu) As Boolean
                                        If menu Is Nothing Then Return False
                                        For Each mi In menu.Items.OfType(Of MenuItem)()
                                            Dim tag = TryCast(mi.Tag, String)
                                            If tag IsNot Nothing AndAlso (tag = "menu.assistant" OrElse tag.StartsWith("assistant.", StringComparison.Ordinal)) Then Return True
                                        Next
                                        Return False
                                    End Function

            ' 1. Zero installed assistants -> no assistant item in selection menu, Shift+F10, or explorer extras; nothing starts.
            w.ApplyFoundAssistants(New AssistantFinder(New FakeAssistantMenuSources()).FindAll())
            Dim ctxPlain = ActionContext.ForSelection(plainFolder, Array.Empty(Of PanelItem)(), Nothing)
            capturedMenu = Nothing
            w.RunAction(w.Actions.Find("panel.selectionMenu"))
            Dim selMenuAbsent = w.BuildSelectionContextMenu(w.LeftHost, New Point(0, 0))
            Dim expExtrasAbsent = w.BuildExplorerMenuExtras(Nothing, ctxPlain)
            Check("assistant:absent-menu-empty",
                  w.AssistantContextMenuItems(ctxPlain).Count = 0 AndAlso
                  Not hasAssistantEntry(selMenuAbsent) AndAlso
                  Not hasAssistantEntry(capturedMenu) AndAlso
                  expExtrasAbsent.All(Function(e) Not String.Equals(e.Text, CommanderText.T("cmd_menu_assistant", "en"), StringComparison.Ordinal) AndAlso
                                                  Not If(e.ActionId, "").StartsWith("assistant.", StringComparison.Ordinal)) AndAlso
                  starter.Started.Count = 0 AndAlso clipboard.Writes.Count = 0,
                  $"items={w.AssistantContextMenuItems(ctxPlain).Count} started={starter.Started.Count}")

            ' 2. Stale-pinned and uncallable Store-only assistants stay hidden; exe deleted after menu build is refused before launch.
            Dim staleSources As New FakeAssistantMenuSources()
            staleSources.Pinned("claude") = Path.Combine(area, "missing-bin", "claude.exe")
            Dim storeOnlyExe = Fake(area, "store-only", "claude-desktop.exe")
            staleSources.Store.Add(Tuple.Create(storeOnlyExe, CStr(Nothing)))
            Dim staleFound = New AssistantFinder(staleSources).FindAll()
            w.ApplyFoundAssistants(staleFound)
            Dim staleItems = w.AssistantContextMenuItems(ctxPlain)
            Dim vanishExe = Fake(area, "vanish-bin", "codex.exe")
            Dim vanishSources As New FakeAssistantMenuSources()
            vanishSources.Dirs.Add(Path.Combine(area, "vanish-bin"))
            w.ApplyFoundAssistants(New AssistantFinder(vanishSources).FindAll())
            Dim builtBeforeDelete = w.AssistantContextMenuItems(ctxPlain)
            File.Delete(vanishExe)
            If builtBeforeDelete.Count = 1 AndAlso builtBeforeDelete(0).Run IsNot Nothing Then builtBeforeDelete(0).Run.Invoke()
            Check("assistant:stale-and-unavailable-hidden",
                  staleItems.Count = 0 AndAlso builtBeforeDelete.Count = 1 AndAlso
                  starter.Started.Count = 0 AndAlso clipboard.Writes.Count = 0,
                  $"stale={staleItems.Count} built={builtBeforeDelete.Count} started={starter.Started.Count}")

            ' 3. Single installed assistant -> direct "Open in <Name>" item on Shift+F10, launches only on click.
            Dim singleSources As New FakeAssistantMenuSources()
            Dim claudeExe = Fake(area, "bin-claude", "claude.exe")
            singleSources.Dirs.Add(Path.Combine(area, "bin-claude"))
            w.ApplyFoundAssistants(New AssistantFinder(singleSources).FindAll())
            capturedMenu = Nothing
            w.RunAction(w.Actions.Find("panel.selectionMenu"))
            Dim singleItem = If(capturedMenu IsNot Nothing,
                                capturedMenu.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) String.Equals(TryCast(m.Tag, String), "assistant.claude", StringComparison.Ordinal)),
                                Nothing)
            Dim beforeSingleClick = starter.Started.Count
            If singleItem IsNot Nothing Then singleItem.RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
            Check("assistant:single-choice-launch",
                  singleItem IsNot Nothing AndAlso beforeSingleClick = 0 AndAlso
                  starter.Started.Count = 1 AndAlso
                  String.Equals(starter.Started(0).FileName, claudeExe, StringComparison.OrdinalIgnoreCase) AndAlso
                  String.Equals(starter.Started(0).WorkingDirectory, plainFolder, StringComparison.Ordinal) AndAlso
                  clipboard.Writes.Count = 0,
                  If(singleItem Is Nothing, "single menu item missing", $"started={starter.Started.Count}"))

            ' 4. Multiple installed assistants -> submenu choice on Shift+F10, nothing launches until explicit pick.
            starter.Started.Clear()
            clipboard.Writes.Clear()
            Dim multiSources As New FakeAssistantMenuSources()
            Dim claudeShim = Fake(area, "bin-multi", "claude.cmd")
            Dim codeExe = Fake(area, "bin-multi", "code.exe")
            Dim geminiDeskExe = Fake(area, "bin-multi", "Gemini.exe")
            multiSources.Dirs.Add(Path.Combine(area, "bin-multi"))
            w.ApplyFoundAssistants(New AssistantFinder(multiSources).FindAll())
            capturedMenu = Nothing
            w.RunAction(w.Actions.Find("panel.selectionMenu"))
            Dim multiBranch = If(capturedMenu IsNot Nothing,
                                 capturedMenu.Items.OfType(Of MenuItem)().FirstOrDefault(Function(m) String.Equals(TryCast(m.Tag, String), "menu.assistant", StringComparison.Ordinal)),
                                 Nothing)
            Dim beforeMultiClick = starter.Started.Count
            Dim multiChildren = If(multiBranch IsNot Nothing, multiBranch.Items.OfType(Of MenuItem)().ToList(), New List(Of MenuItem)())
            Dim pickCode = multiChildren.FirstOrDefault(Function(m) String.Equals(TryCast(m.Tag, String), "assistant.code", StringComparison.Ordinal))
            Dim pickGeminiDesk = multiChildren.FirstOrDefault(Function(m) String.Equals(TryCast(m.Tag, String), "assistant.gemini-desktop", StringComparison.Ordinal))
            If pickCode IsNot Nothing Then pickCode.RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
            Dim afterCodeStarted = starter.Started.Count
            Dim afterCodeClip = clipboard.Writes.Count
            If pickGeminiDesk IsNot Nothing Then pickGeminiDesk.RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent))
            Check("assistant:multiple-choice-explicit",
                  multiBranch IsNot Nothing AndAlso multiChildren.Count = 3 AndAlso
                  beforeMultiClick = 0 AndAlso afterCodeStarted = 1 AndAlso afterCodeClip = 0 AndAlso
                  starter.Started.Count = 2 AndAlso
                  String.Equals(starter.Started(0).FileName, codeExe, StringComparison.OrdinalIgnoreCase) AndAlso
                  String.Equals(starter.Started(1).FileName, geminiDeskExe, StringComparison.OrdinalIgnoreCase) AndAlso
                  clipboard.Writes.Count = 1 AndAlso String.Equals(clipboard.Writes(0), plainFolder, StringComparison.Ordinal),
                  $"children={multiChildren.Count} started={starter.Started.Count} clip={clipboard.Writes.Count}")

            ' 5. Folder path with spaces and shell-special characters, no content reading, archive virtual path excluded.
            starter.Started.Clear()
            clipboard.Writes.Clear()
            Dim specialRow = New PanelItem(Path.GetFileName(specialFolder), 0, DateTime.Now, True)
            Dim ctxSpecial = ActionContext.ForSelection(area, {specialRow}, specialRow)
            Dim specialItems = w.AssistantContextMenuItems(ctxSpecial)
            Dim runShim = specialItems.FirstOrDefault(Function(e) e.ProgramKey = "claude")
            Dim runCode = specialItems.FirstOrDefault(Function(e) e.ProgramKey = "code")
            Dim runDesk = specialItems.FirstOrDefault(Function(e) e.ProgramKey = "gemini-desktop")
            Dim beforeSpecialLaunch = starter.Started.Count + clipboard.Writes.Count
            If runShim IsNot Nothing AndAlso runShim.Run IsNot Nothing Then runShim.Run.Invoke()
            If runCode IsNot Nothing AndAlso runCode.Run IsNot Nothing Then runCode.Run.Invoke()
            If runDesk IsNot Nothing AndAlso runDesk.Run IsNot Nothing Then runDesk.Run.Invoke()
            Dim allPayload = String.Join(" | ", starter.Started.Select(Function(s) s.FileName & " " & s.Arguments & " " & s.WorkingDirectory).Concat(clipboard.Writes))
            Dim archiveCtx = ActionContext.ForSelection(Path.Combine(area, "sample.zip") & "::", Array.Empty(Of PanelItem)(), Nothing)
            Check("assistant:folder-path-special-chars",
                  beforeSpecialLaunch = 0 AndAlso starter.Started.Count = 3 AndAlso
                  starter.Started(0).FileName.EndsWith("cmd.exe", StringComparison.OrdinalIgnoreCase) AndAlso
                  starter.Started(0).Arguments.StartsWith("/d /s /c ", StringComparison.Ordinal) AndAlso
                  String.Equals(starter.Started(0).WorkingDirectory, specialFolder, StringComparison.Ordinal) AndAlso
                  Not starter.Started(0).UseShellExecute AndAlso
                  String.Equals(starter.Started(1).FileName, codeExe, StringComparison.OrdinalIgnoreCase) AndAlso
                  String.Equals(starter.Started(1).Arguments, ArgQuoting.EscapeArg(specialFolder), StringComparison.Ordinal) AndAlso
                  String.Equals(starter.Started(1).WorkingDirectory, specialFolder, StringComparison.Ordinal) AndAlso
                  String.Equals(starter.Started(2).FileName, geminiDeskExe, StringComparison.OrdinalIgnoreCase) AndAlso
                  starter.Started(2).Arguments = "" AndAlso
                  clipboard.Writes.Count = 1 AndAlso String.Equals(clipboard.Writes(0), specialFolder, StringComparison.Ordinal) AndAlso
                  Not allPayload.Contains(sentinelFile) AndAlso Not allPayload.Contains(sentinelBody) AndAlso
                  w.AssistantContextMenuItems(archiveCtx).Count = 0,
                  $"started={starter.Started.Count} clip={clipboard.Writes.Count}")

            ' 6. Explorer menu extras also surface submenu for multiple assistants and single direct item for one.
            Dim expMulti = w.BuildExplorerMenuExtras(Nothing, ctxSpecial)
            Dim expBranch = expMulti.FirstOrDefault(Function(e) String.Equals(e.Text, CommanderText.T("cmd_menu_assistant", "en"), StringComparison.Ordinal))
            w.ApplyFoundAssistants(New AssistantFinder(singleSources).FindAll())
            Dim expSingle = w.BuildExplorerMenuExtras(Nothing, ctxSpecial)
            Dim expOne = expSingle.FirstOrDefault(Function(e) e.ActionId = "assistant.claude")
            Check("assistant:explorer-extras-menu",
                  expBranch IsNot Nothing AndAlso expBranch.SubItems IsNot Nothing AndAlso expBranch.SubItems.Count = 3 AndAlso
                  expOne IsNot Nothing AndAlso expOne.Text.Contains("Claude Code"),
                  $"multi={If(expBranch?.SubItems?.Count, 0)} single={If(expOne?.Text, "none")}")

            ' 7. Post-launch clipboard failure shows normalized folder path for manual copy (never claims copied);
            '    launch failure leaves clipboard untouched and shows clear next step without exception class names.
            Dim deskFound = New AssistantFinder(multiSources).FindAll().First(Function(f) f.Assistant.Key = "gemini-desktop")
            starter.Started.Clear()
            clipboard.Writes.Clear()
            clipboard.FailWith = New InvalidOperationException("locked")
            Dim clipFailRes = w.LaunchAssistantForFolder(deskFound, specialFolder)
            Dim clipFailNote = If(w.ActiveHost.InfoText.Text, "")
            clipboard.FailWith = Nothing
            starter.FailWith = New InvalidOperationException("start-boom")
            Dim startFailRes = w.LaunchAssistantForFolder(deskFound, specialFolder)
            Dim startFailNote = If(w.ActiveHost.InfoText.Text, "")
            starter.FailWith = Nothing
            Check("assistant:clipboard-failed-and-launch-failed-notes",
                  clipFailRes.Outcome = LaunchOutcome.ClipboardFailed AndAlso
                  clipFailNote.Contains(specialFolder) AndAlso Not clipFailNote.Contains("copied to the clipboard") AndAlso
                  startFailRes.Outcome = LaunchOutcome.RefusedStartFailed AndAlso
                  clipboard.Writes.Count = 0 AndAlso
                  Not startFailNote.Contains("InvalidOperationException") AndAlso
                  startFailNote.Contains("Google Gemini desktop app"),
                  $"clipNote={clipFailNote} | startNote={startFailNote}")
        Finally
            w.Close()
        End Try
    End Sub
End Module
