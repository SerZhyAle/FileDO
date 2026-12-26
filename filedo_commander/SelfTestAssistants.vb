Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' The assistant catalog's part of filedo_commander.exe --selftest (FILEDO-0738). Fake
' sources answer from the scratch folder only; nothing on this PC is read or started.
Friend Module SelfTestAssistants

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private NotInheritable Class FakeAssistantSources
        Inherits AssistantSources
        Public Property Dirs As New List(Of String)()
        Public Property WinGetDirs As New List(Of String)()
        Public Property AppPathValue As String
        Public Property AppPathMap As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Public Property Store As New List(Of Tuple(Of String, String))()
        Public Property StoreWithVersion As New List(Of AssistantStoreCopy)()
        Public Property StoreAumidValue As String
        Public Property StoreAumidList As New List(Of AssistantStoreAumid)()
        Public Property Entries As New List(Of String())()
        Public Property Records As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Public Property RecordVersions As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Public Property PassiveVersions As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Public Property WriteTimes As New Dictionary(Of String, Long)(StringComparer.OrdinalIgnoreCase)
        Public Property OpenCommandExe As String
        Public Property OpenMap As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Public Property FakeRunningPath As String
        Public Property FakeExtraDir As String
        Public Property UsedRunning As Boolean
        Public Property UsedExtra As Boolean
        Public Overrides Function InstallRecordExe(productId As String) As String
            Dim v As String = Nothing
            Return If(Records.TryGetValue(productId, v), v, Nothing)
        End Function
        Public Overrides Function InstallRecordVersion(productId As String) As String
            Dim v As String = Nothing
            Return If(RecordVersions.TryGetValue(productId, v), v, Nothing)
        End Function
        Public Overrides Function ApplicationsOpen(exeName As String) As String
            Dim v As String = Nothing
            If OpenMap.TryGetValue(exeName, v) Then Return v
            Return OpenCommandExe
        End Function
        Public Overrides Function RunningPaths(exeName As String) As IEnumerable(Of String)
            UsedRunning = True
            If FakeRunningPath IsNot Nothing Then Return {FakeRunningPath}
            Return Enumerable.Empty(Of String)()
        End Function
        Public Overrides Function PathDirs() As IEnumerable(Of String)
            Return Dirs
        End Function
        Public Overrides Function WinGetLinkDirs() As IEnumerable(Of String)
            Return WinGetDirs
        End Function
        Public Overrides Function AppPath(exeName As String) As String
            Dim v As String = Nothing
            If AppPathMap.TryGetValue(exeName, v) Then Return v
            Return AppPathValue
        End Function
        Public Overrides Function StoreCopies(packageName As String, exeName As String) As IEnumerable(Of Tuple(Of String, String))
            Return Store
        End Function
        Public Overrides Function StoreCopiesWithVersion(packageName As String, exeName As String) As IEnumerable(Of AssistantStoreCopy)
            If StoreWithVersion.Count > 0 Then Return StoreWithVersion
            Return MyBase.StoreCopiesWithVersion(packageName, exeName)
        End Function
        Public Overrides Function StoreAumid(packagePrefix As String, appId As String) As String
            Return StoreAumidValue
        End Function
        Public Overrides Function StoreAumids(packagePrefix As String, appId As String) As IEnumerable(Of AssistantStoreAumid)
            If StoreAumidList.Count > 0 Then Return StoreAumidList
            Return MyBase.StoreAumids(packagePrefix, appId)
        End Function
        Public Overrides Function ReadPassiveFileVersion(filePath As String) As String
            Dim v As String = Nothing
            If PassiveVersions.TryGetValue(filePath, v) Then Return v
            Return ""
        End Function
        Public Overrides Function FileWriteTimeUtcTicks(filePath As String) As Long
            Dim ticks As Long
            If WriteTimes.TryGetValue(filePath, ticks) Then Return ticks
            Return MyBase.FileWriteTimeUtcTicks(filePath)
        End Function
        Public Overrides Function UninstallEntries() As IEnumerable(Of String())
            Return Entries
        End Function
        Public Overrides Function ExtraFolders(folderKey As String) As IEnumerable(Of String)
            UsedExtra = True
            If FakeExtraDir IsNot Nothing Then Return {FakeExtraDir}
            Return Enumerable.Empty(Of String)()
        End Function
    End Class

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "assistants")
        Directory.CreateDirectory(root)
        CheckPrecedence(root)
        CheckStaleAndRelativeRecord(root)
        CheckCarried(root)
        CheckStalePin(root)
        CheckPinRoundtrip(root)
        CheckSpecialChars(root)
        CheckNoRunningNoFolder(root)
        CheckAbsentEmpty()
        CheckGuiAumid(root)
        CheckPassiveVersionTieBreak(root)
        CheckPassiveCache(root)
    End Sub

    Private Function Fake(root As String, folder As String, exe As String) As String
        Dim dir = Path.Combine(root, folder)
        Directory.CreateDirectory(dir)
        Dim p = Path.Combine(dir, exe)
        File.WriteAllBytes(p, Array.Empty(Of Byte)())
        Return p
    End Function

    Private Function MarkCarried(exePath As String) As String
        Dim marker = Path.Combine(Path.GetDirectoryName(exePath), Path.GetFileNameWithoutExtension(exePath) & ".carried")
        File.WriteAllBytes(marker, Array.Empty(Of Byte)())
        Return marker
    End Function

    Private Function TestPrec() As KnownAssistant
        Return New KnownAssistant With {.Key = "prec", .Name = "Prec", .Kind = AssistantKind.Terminal,
            .ExeNames = {"assist.exe", "assist.cmd"}, .ProductIds = {"Test.Assist"},
            .UninstallPrefixes = {"TestAssist"}, .PackageNames = {"Test.Prec"}}
    End Function

    Private Sub CheckPrecedence(root As String)
        Dim area = Path.Combine(root, "prec")
        Directory.CreateDirectory(area)
        Dim s As New FakeAssistantSources()
        s.Records("Test.Assist") = Fake(area, "prec-record", "assist.exe")
        s.OpenCommandExe = Fake(area, "prec-apps", "assist.exe")
        Fake(area, "prec-path", "assist.cmd")
        s.Dirs.Add(Path.Combine(area, "prec-path"))
        s.AppPathValue = Fake(area, "prec-app", "assist.exe")
        Fake(area, "prec-setup", "assist.exe")
        s.Entries.Add({"TestAssist_1.0", "TestAssist", Path.Combine(area, "prec-setup"), ""})
        Dim storeExe = Fake(area, "prec-store", "assist.exe")
        Dim aliasPath = Fake(area, "prec-alias", "assist.exe")
        s.Store.Add(Tuple.Create(storeExe, aliasPath))
        Dim finder As New AssistantFinder(s)
        Dim copies = finder.CopiesOf(TestPrec(), s.Entries)
        Check("assistants:precedence-shim", copies.Count = AssistantFinder.MaxCopies AndAlso
              copies.Select(Function(c) c.Source).SequenceEqual({CopySource.Record, CopySource.Applications, CopySource.PathDir, CopySource.AppPaths}),
              String.Join(",", copies.Select(Function(c) c.Source.ToString())))
        Dim shim = copies.FirstOrDefault(Function(c) c.Source = CopySource.PathDir)
        Check("assistants:precedence-shim-is-shim", shim IsNot Nothing AndAlso shim.IsShim AndAlso shim.Path.EndsWith(".cmd", StringComparison.OrdinalIgnoreCase) AndAlso
              copies(0).IsShim = False, If(shim Is Nothing, "no path copy", shim.Path))
        Dim found = finder.FindAll({TestPrec()})(0)
        Check("assistants:precedence-record-in-use", found.InUse IsNot Nothing AndAlso found.InUse.Source = CopySource.Record AndAlso found.Installed AndAlso Not found.StalePin)
    End Sub

    Private Sub CheckStaleAndRelativeRecord(root As String)
        Dim area = Path.Combine(root, "stale")
        Directory.CreateDirectory(area)
        Dim s As New FakeAssistantSources()
        s.Records("Test.Assist") = Path.Combine(area, "gone", "assist.exe")
        s.OpenCommandExe = Fake(area, "stale-apps", "assist.exe")
        Fake(area, "stale-path", "assist.exe")
        s.Dirs.Add(Path.Combine(area, "stale-path"))
        Dim finder As New AssistantFinder(s)
        Dim stale = finder.FindAll({TestPrec()})(0)
        Check("assistants:stale-record-skipped", stale.InUse IsNot Nothing AndAlso stale.Copies.All(Function(c) c.Source <> CopySource.Record) AndAlso
              stale.InUse.Source = CopySource.Applications, If(stale.InUse Is Nothing, "none", stale.InUse.Source.ToString()))
        Dim here = Directory.GetCurrentDirectory()
        Try
            Fake(area, "rel-record", "assist.exe")
            Directory.SetCurrentDirectory(area)
            s.Records("Test.Assist") = Path.Combine("rel-record", "assist.exe")
            Dim viaRelative = finder.CopiesOf(TestPrec(), New List(Of String())())
            Check("assistants:relative-record-ignored", viaRelative.All(Function(c) c.Source <> CopySource.Record))
        Finally
            Directory.SetCurrentDirectory(here)
        End Try
    End Sub

    Private Sub CheckCarried(root As String)
        Dim area = Path.Combine(root, "carried")
        Directory.CreateDirectory(area)
        Dim carry As New KnownAssistant With {.Key = "carry", .Name = "Carry", .Kind = AssistantKind.Terminal,
            .ExeNames = {"carry.exe"}, .ProductIds = {"Test.Carry"},
            .UninstallPrefixes = {"TestCarry"}, .PackageNames = {"Test.CarryPkg"}}
        Dim s As New FakeAssistantSources()
        MarkCarried(Fake(area, "carry-path", "carry.exe"))
        s.Dirs.Add(Path.Combine(area, "carry-path"))
        MarkCarried(Fake(area, "carry-app", "carry.exe"))
        s.AppPathValue = Path.Combine(area, "carry-app", "carry.exe")
        MarkCarried(Fake(area, "carry-setup", "carry.exe"))
        s.Entries.Add({"TestCarry_1.0", "TestCarry", Path.Combine(area, "carry-setup"), ""})
        Dim storeExe = Fake(area, "carry-store", "carry.exe")
        Dim aliasPath = Fake(area, "carry-alias", "carry.exe")
        MarkCarried(storeExe)
        MarkCarried(aliasPath)
        s.Store.Add(Tuple.Create(storeExe, aliasPath))
        s.Records("Test.Carry") = Fake(area, "carry-record", "carry.exe")
        MarkCarried(s.Records("Test.Carry"))
        s.OpenCommandExe = Nothing
        Dim finder As New AssistantFinder(s)
        Dim found = finder.FindAll({carry})(0)
        Check("assistants:carried-skipped-everywhere", Not found.Installed AndAlso found.Copies.Count = 0,
              found.Copies.Count & " copies")
    End Sub

    Private Sub CheckStalePin(root As String)
        Dim area = Path.Combine(root, "stale-pin")
        Directory.CreateDirectory(area)
        Dim pin As New KnownAssistant With {.Key = "pin", .Name = "Pin", .Kind = AssistantKind.Terminal,
            .ExeNames = {"pin.exe"}}
        Fake(area, "pin-path", "pin.exe")
        Dim missing As New FakeAssistantSources()
        missing.Dirs.Add(Path.Combine(area, "pin-path"))
        missing.Pinned("pin") = Path.Combine(area, "pin-gone", "pin.exe")
        Dim gone = New AssistantFinder(missing).FindAll({pin})(0)
        Check("assistants:stale-pin-authoritative", Not gone.Installed AndAlso gone.InUse Is Nothing AndAlso gone.StalePin AndAlso
              gone.Copies.Any(Function(c) c.Source = CopySource.PathDir), "missing pin fell back")
        Dim carriedTarget = Fake(area, "pin-carried", "pin.exe")
        MarkCarried(carriedTarget)
        Dim carried As New FakeAssistantSources()
        carried.Dirs.Add(Path.Combine(area, "pin-path"))
        carried.Pinned("pin") = carriedTarget
        Dim carriedFound = New AssistantFinder(carried).FindAll({pin})(0)
        Check("assistants:stale-pin-carried", Not carriedFound.Installed AndAlso carriedFound.StalePin AndAlso carriedFound.InUse Is Nothing)
        Dim here = Directory.GetCurrentDirectory()
        Try
            Fake(area, "pin-rel", "pin.exe")
            Directory.SetCurrentDirectory(area)
            Dim rel As New FakeAssistantSources()
            rel.Dirs.Add(Path.Combine(area, "pin-path"))
            rel.Pinned("pin") = Path.Combine("pin-rel", "pin.exe")
            Dim relFound = New AssistantFinder(rel).FindAll({pin})(0)
            Check("assistants:stale-pin-relative", Not relFound.Installed AndAlso relFound.StalePin AndAlso relFound.InUse Is Nothing)
        Finally
            Directory.SetCurrentDirectory(here)
        End Try
    End Sub

    Private Sub CheckPinRoundtrip(root As String)
        Dim folder = Path.Combine(root, "pin-settings")
        Dim store As New SettingsStore(folder, "SELFTEST-PC")
        Dim target = Fake(root, "pin-target", "pin.exe")
        AssistantFinder.Pin(store.PcPart, "pin", target)
        store.PcPart.Save()
        Dim again As New SettingsStore(folder, "SELFTEST-PC")
        Dim readBack As Dictionary(Of String, String) = AssistantFinder.ReadPinned(again.PcPart)
        Dim got As String = Nothing
        Check("assistants:pin-roundtrip", readBack.TryGetValue("pin", got) AndAlso String.Equals(got, target, StringComparison.OrdinalIgnoreCase), If(got, "missing"))
        AssistantFinder.Pin(again.PcPart, "pin", Path.Combine("rel", "pin.exe"))
        Check("assistants:pin-never-relative", Not AssistantFinder.ReadPinned(again.PcPart).ContainsKey("pin"))
        AssistantFinder.Pin(again.PcPart, "pin", target)
        AssistantFinder.Pin(again.PcPart, "pin", Nothing)
        Check("assistants:pin-unpin", Not AssistantFinder.ReadPinned(again.PcPart).ContainsKey("pin"))
    End Sub

    Private Sub CheckSpecialChars(root As String)
        Dim area = Path.Combine(root, "special")
        Directory.CreateDirectory(area)
        Dim specialDirName = "sp ace & (par) ^pct%_!'-_"
        Dim specialExe = "my tool & (v1).exe"
        Dim special As New KnownAssistant With {.Key = "special", .Name = "Special", .Kind = AssistantKind.Terminal,
            .ExeNames = {specialExe}}
        Dim s As New FakeAssistantSources()
        Dim expected = Fake(area, specialDirName, specialExe)
        s.Dirs.Add(Path.Combine(area, specialDirName))
        Dim found = New AssistantFinder(s).FindAll({special})(0)
        Check("assistants:special-chars", found.Installed AndAlso found.InUse IsNot Nothing AndAlso
              String.Equals(found.InUse.Path, expected, StringComparison.OrdinalIgnoreCase), If(found.InUse Is Nothing, "none", found.InUse.Path))
    End Sub

    Private Sub CheckNoRunningNoFolder(root As String)
        Dim area = Path.Combine(root, "noprobe")
        Directory.CreateDirectory(area)
        Dim probe As New KnownAssistant With {.Key = "probe", .Name = "Probe", .Kind = AssistantKind.Terminal,
            .ExeNames = {"runprobe.exe"}}
        Dim s As New FakeAssistantSources()
        s.FakeRunningPath = Fake(area, "run-fake", "runprobe.exe")
        s.FakeExtraDir = Path.Combine(area, "extra-fake")
        Directory.CreateDirectory(s.FakeExtraDir)
        File.WriteAllBytes(Path.Combine(s.FakeExtraDir, "runprobe.exe"), Array.Empty(Of Byte)())
        Fake(area, "probe-path", "runprobe.exe")
        s.Dirs.Add(Path.Combine(area, "probe-path"))
        Dim found = New AssistantFinder(s).FindAll({probe})(0)
        Check("assistants:no-running-no-folder", Not s.UsedRunning AndAlso Not s.UsedExtra AndAlso
              found.Copies.All(Function(c) Not String.Equals(c.Path, s.FakeRunningPath, StringComparison.OrdinalIgnoreCase)) AndAlso
              found.InUse IsNot Nothing)
    End Sub

    Private Sub CheckAbsentEmpty()
        Dim s As New FakeAssistantSources()
        Dim all = New AssistantFinder(s).FindAll()
        Check("assistants:absent-empty", all.Count = 12 AndAlso all.All(Function(f) Not f.Installed AndAlso f.Copies.Count = 0),
              all.Count & " assistants")
        Check("assistants:kinds", all.Where(Function(f) f.Assistant.Kind = AssistantKind.Terminal).Count() = 5 AndAlso
              all.Where(Function(f) f.Assistant.Kind = AssistantKind.GuiPathArg).Count() = 4 AndAlso
              all.Where(Function(f) f.Assistant.Kind = AssistantKind.GuiClipboard).Count() = 3)
    End Sub

    Private Sub CheckGuiAumid(root As String)
        Dim area = Path.Combine(root, "aumid")
        Directory.CreateDirectory(area)
        Dim desktop = AssistantFinder.KnownAssistants().First(Function(k) k.Key = "claude-desktop")
        Dim s As New FakeAssistantSources()
        Dim storeExe = Fake(area, "gui-store", "claude-desktop.exe")
        s.Store.Add(Tuple.Create(storeExe, CStr(Nothing)))
        s.StoreAumidValue = "Claude_pzs8sxrjxfjjc_abc!Claude"
        Dim found = New AssistantFinder(s).FindAll({desktop})(0)
        Check("assistants:gui-aumid", found.Installed AndAlso found.InUse IsNot Nothing AndAlso found.InUse.Callable AndAlso
              found.InUse.Aumid = "Claude_pzs8sxrjxfjjc_abc!Claude" AndAlso
              found.Copies.Any(Function(c) Not c.Callable),
              If(found.InUse Is Nothing, "none", found.InUse.Path))
        Dim term As New KnownAssistant With {.Key = "termstore", .Name = "TermStore", .Kind = AssistantKind.Terminal,
            .ExeNames = {"term.exe"}, .PackageNames = {"Test.Term"}}
        Dim t As New FakeAssistantSources()
        Dim termExe = Fake(area, "term-store", "term.exe")
        t.Store.Add(Tuple.Create(termExe, CStr(Nothing)))
        t.StoreAumidValue = "Test.Term_abc!App"
        Dim termFound = New AssistantFinder(t).FindAll({term})(0)
        Check("assistants:gui-aumid-terminal-ignored", Not termFound.Installed AndAlso termFound.Copies.Count = 1 AndAlso
              Not termFound.Copies(0).Callable)
        Dim claudeFull = "Claude_0.9.3.0_x64__pzs8sxrjxfjjc"
        Dim copilotFull = "Microsoft.Copilot_1.25041.0.0_x64__8wekyb3d8bbwe"
        Check("assistants:store-family-match",
              String.Equals(AssistantSources.StorePackageFamilyName(claudeFull), "Claude_pzs8sxrjxfjjc", StringComparison.Ordinal) AndAlso
              AssistantSources.StorePackageMatches(claudeFull, "Claude_pzs8sxrjxfjjc") AndAlso
              Not AssistantSources.StorePackageMatches("Claude_0.9.3.0_x64__otherpub", "Claude_pzs8sxrjxfjjc") AndAlso
              String.Equals(AssistantSources.StorePackageFamilyName(copilotFull), "Microsoft.Copilot_8wekyb3d8bbwe", StringComparison.Ordinal) AndAlso
              AssistantSources.StorePackageMatches(copilotFull, "Microsoft.Copilot") AndAlso
              Not AssistantSources.StorePackageMatches("Microsoft.Copilot.Extra_1.0_x64__8wekyb3d8bbwe", "Microsoft.Copilot") AndAlso
              String.Equals(AssistantSources.StorePackageVersion(claudeFull), "0.9.3.0", StringComparison.Ordinal) AndAlso
              String.Equals(AssistantSources.StorePackageVersion(copilotFull), "1.25041.0.0", StringComparison.Ordinal))
    End Sub

    Private Sub CheckPassiveVersionTieBreak(root As String)
        Dim area = Path.Combine(root, "ver-tiebreak")
        Directory.CreateDirectory(area)
        Dim verAssist As New KnownAssistant With {.Key = "ver", .Name = "Ver", .Kind = AssistantKind.GuiClipboard,
            .ExeNames = {"ver.exe"}, .ProductIds = {"Test.Ver"},
            .UninstallPrefixes = {"TestVer"}, .PackageNames = {"Test.VerPkg"}, .StoreAppId = "App"}

        ' Higher Uninstall DisplayVersion beats earlier lower-version Record/Applications/PATH/AppPaths even beyond slot 4.
        Dim s As New FakeAssistantSources()
        Dim recExe = Fake(area, "rec", "ver.exe")
        Dim appsExe = Fake(area, "apps", "ver.exe")
        Dim pathExe = Fake(area, "path", "ver.exe")
        Dim appExe = Fake(area, "app", "ver.exe")
        Dim setupExe = Fake(area, "setup", "ver.exe")
        s.Records("Test.Ver") = recExe
        s.RecordVersions("Test.Ver") = "1.0.0"
        s.OpenCommandExe = appsExe
        s.PassiveVersions(appsExe) = "1.1.0"
        s.Dirs.Add(Path.Combine(area, "path"))
        s.PassiveVersions(pathExe) = "1.2.0"
        s.AppPathValue = appExe
        s.PassiveVersions(appExe) = "1.3.0"
        s.Entries.Add({"TestVer_2", "TestVer", Path.Combine(area, "setup"), "", "2.4.0"})
        Dim found = New AssistantFinder(s).FindAll({verAssist})(0)
        Check("assistants:passive-version-wins-beyond-max",
              found.Installed AndAlso found.InUse IsNot Nothing AndAlso
              found.InUse.Source = CopySource.Uninstall AndAlso
              String.Equals(found.InUse.Path, setupExe, StringComparison.OrdinalIgnoreCase) AndAlso
              String.Equals(found.InUse.Version, "2.4.0", StringComparison.Ordinal) AndAlso
              found.Copies.Count = AssistantFinder.MaxCopies AndAlso
              Not s.UsedRunning AndAlso Not s.UsedExtra,
              If(found.InUse Is Nothing, "none", found.InUse.Source.ToString() & "@" & found.InUse.Version))

        ' Equal passive versions break ties by earliest contract source order (Store alias before Store AUMID).
        Dim sTie As New FakeAssistantSources()
        Dim aliasExe = Fake(area, "store-alias", "ver.exe")
        Dim pkgExe = Fake(area, "store-pkg", "ver.exe")
        sTie.StoreWithVersion.Add(New AssistantStoreCopy With {.PkgPath = pkgExe, .AliasPath = aliasExe, .Version = "3.0.0"})
        sTie.StoreAumidList.Add(New AssistantStoreAumid With {.Aumid = "Test.VerPkg_pub!App", .Version = "3.0.0"})
        Dim tieFound = New AssistantFinder(sTie).FindAll({verAssist})(0)
        Check("assistants:equal-version-alias-before-aumid",
              tieFound.Installed AndAlso tieFound.InUse IsNot Nothing AndAlso
              String.IsNullOrEmpty(tieFound.InUse.Aumid) AndAlso
              String.Equals(tieFound.InUse.Path, aliasExe, StringComparison.OrdinalIgnoreCase),
              If(tieFound.InUse Is Nothing, "none", tieFound.InUse.Path))

        ' Pin overrides a higher passive version in Uninstall.
        s.Pinned("ver") = recExe
        Dim pinFound = New AssistantFinder(s).FindAll({verAssist})(0)
        Check("assistants:pin-overrides-higher-version",
              pinFound.Installed AndAlso pinFound.InUse IsNot Nothing AndAlso
              pinFound.InUse.Source = CopySource.Pinned AndAlso
              String.Equals(pinFound.InUse.Path, recExe, StringComparison.OrdinalIgnoreCase),
              If(pinFound.InUse Is Nothing, "none", pinFound.InUse.Source.ToString()))
    End Sub

    Private Sub CheckPassiveCache(root As String)
        Dim area = Path.Combine(root, "cache")
        Directory.CreateDirectory(area)
        Dim exe = Fake(area, "bin", "cachetool.exe")
        Dim target As New KnownAssistant With {.Key = "cachetool", .Name = "CacheTool", .Kind = AssistantKind.Terminal,
            .ExeNames = {"cachetool.exe"}}
        Dim currentTicks As Long = 1000L
        Dim loadCount As Integer = 0
        Dim cache As New AssistantDiscoveryCache() With {
            .FileExistsProbe = AddressOf File.Exists,
            .FileWriteTimeProbe = Function(p) currentTicks
        }
        Dim loadFn = Function(p As Dictionary(Of String, String)) As AssistantSources
                         loadCount += 1
                         Dim src As New FakeAssistantSources()
                         src.Dirs.Add(Path.Combine(area, "bin"))
                         src.PassiveVersions(exe) = "1.5.0"
                         src.WriteTimes(exe) = currentTicks
                         Return src
                     End Function
        Dim hit1 As Boolean = True
        Dim r1 = cache.Resolve({target}, New Dictionary(Of String, String)(), loadFn, hit1)
        Dim hit2 As Boolean = False
        Dim r2 = cache.Resolve({target}, New Dictionary(Of String, String)(), loadFn, hit2)
        Dim fileKey = If(r2(0).CacheKey()?.ToString(), "")
        currentTicks = 2000L
        Dim hit3 As Boolean = True
        Dim r3 = cache.Resolve({target}, New Dictionary(Of String, String)(), loadFn, hit3)
        Dim hit4 As Boolean = True
        Dim r4 = cache.Resolve({target}, New Dictionary(Of String, String) From {{"cachetool", exe}}, loadFn, hit4)
        Dim aumidCopy As New AssistantCopy With {.Path = "Pkg_pub!App", .Aumid = "Pkg_pub!App", .Version = "2.0.1"}
        Dim aumidKey = aumidCopy.CacheKey().ToString()
        Check("assistants:passive-cache-hit-and-invalidate",
              Not hit1 AndAlso hit2 AndAlso loadCount = 3 AndAlso Not hit3 AndAlso Not hit4 AndAlso
              r1(0).Installed AndAlso r3(0).Installed AndAlso r4(0).Installed AndAlso
              fileKey.StartsWith("file|", StringComparison.Ordinal) AndAlso fileKey.EndsWith("|1000|1.5.0", StringComparison.Ordinal) AndAlso
              String.Equals(aumidKey, "aumid|pkg_pub|app|2.0.1", StringComparison.Ordinal),
              $"loads={loadCount} hits={hit1}/{hit2}/{hit3}/{hit4} fileKey={fileKey} aumidKey={aumidKey}")
    End Sub
End Module

