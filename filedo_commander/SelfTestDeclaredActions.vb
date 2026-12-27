Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports Microsoft.Win32

' FILEDO-1544: APP-COMMANDS 0.9 section 13 (fileAction) model, validator, AF.1 queueable derivation,
' accepts matching, HKCU\Software\SZA\Programs\* read-only discovery, --lang probe fallback, and cache v3.
Friend Module SelfTestDeclaredActions

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "declared-actions")
        Directory.CreateDirectory(root)
        CheckParseValidAndMalformed()
        CheckAf1QueueableMatrix()
        CheckAcceptsMatching(root)
        CheckHkcuDiscovery(root)
        CheckProbeLangAndFallback(root)
        CheckCacheV3RoundTrip(root)
        CheckPolicyConfirmMatrix()
        CheckPolicyRefreshTargets()
        CheckPolicyRule13AndFiveLangTexts()
        CheckInvokerModesAndOutput(root)
        CheckConfirmPromptHelper()
        CheckMenuPaletteAndExecution(root)
        CheckProgressEventsJobsAndAf1(root)
        CheckM3RetirementFallbackAndTwins(root)
    End Sub

    Private Sub CheckParseValidAndMalformed()
        Dim exact40 = New String("A"c, DeclaredFileAction.MaxTitleLength)
        Dim over41 = New String("B"c, DeclaredFileAction.MaxTitleLength + 1)

        Dim manifestJson =
            "{""schemaVersion"":1,""product"":""SynthTool"",""exe"":""synthtool.exe"",""cliVersion"":""2.3"",""commands"":[" &
            "{""name"":""convert"",""risk"":""writes-user-data"",""forward"":""never"",""coldStart"":""oneshot"",""wait"":""done""," &
            """timeoutMs"":45000,""audience"":""user"",""summary"":""Convert files"",""unknownCmdField"":123," &
            """args"":[{""name"":""json"",""kind"":""bool""},{""name"":""result"",""kind"":""path""}]," &
            """fileAction"":{""accepts"":{""categories"":[""image"",""FutureCat""],""extensions"":["".RAW"",""tif"",""raw""],""items"":""files"",""min"":1,""max"":10,""extraAcc"":true}," &
            """input"":{""option"":""in"",""listFile"":""list"",""perItem"":true,""extraIn"":99}," &
            """effect"":""creates-in"",""output"":{""option"":""out"",""kind"":""folder"",""extraOut"":""x""}," &
            """progress"":{""events"":true,""extraProg"":1},""meaning"":""action.convert"",""title"":""" & exact40 & """," &
            """placement"":{""where"":""selection"",""group"":""convert"",""order"":20,""key"":""Ctrl+Alt+C"",""extraPl"":false}," &
            """queueable"":false,""futureMember"":{""nested"":true}}}," &
            "{""name"":""minimal"",""coldStart"":""oneshot"",""fileAction"":{""accepts"":{""categories"":[""document""]}}}," &
            "{""name"":""bad-no-accepts"",""fileAction"":{""effect"":""reads"",""title"":""No accepts""}}," &
            "{""name"":""bad-empty-accepts"",""fileAction"":{""accepts"":{}}}," &
            "{""name"":""bad-empty-cats"",""fileAction"":{""accepts"":{""categories"":[]}}}," &
            "{""name"":""bad-title-41"",""fileAction"":{""accepts"":{""items"":""file""},""title"":""" & over41 & """}}," &
            "{""name"":""bad-effect"",""fileAction"":{""accepts"":{""items"":""file""},""effect"":""explodes""}}," &
            "{""name"":""bad-items"",""fileAction"":{""accepts"":{""items"":""disk""}}}," &
            "{""name"":""bad-minmax"",""fileAction"":{""accepts"":{""items"":""files"",""min"":5,""max"":2}}}," &
            "{""name"":""bad-type"",""fileAction"":""not-an-object""}," &
            "{""name"":""plain-verb"",""coldStart"":""oneshot""}" &
            "]}"

        Dim probe As New ProbeResult()
        ProgramFinder.ReadManifest(manifestJson, probe)

        Dim conv = probe.DeclaredActions.FirstOrDefault(Function(d) d.Verb = "convert")
        Dim mini = probe.DeclaredActions.FirstOrDefault(Function(d) d.Verb = "minimal")

        Dim fullOk = conv IsNot Nothing AndAlso
                     conv.Exe = "synthtool.exe" AndAlso
                     conv.Risk = "writes-user-data" AndAlso
                     conv.Forward = "never" AndAlso
                     conv.ColdStart = "oneshot" AndAlso
                     conv.Wait = "done" AndAlso
                     conv.TimeoutMs = 45000 AndAlso
                     conv.HasJsonArg AndAlso conv.HasResultArg AndAlso
                     conv.Accepts.Items = DeclaredAcceptsItems.Files AndAlso
                     conv.Accepts.HasCategoryFilter AndAlso
                     conv.Accepts.Categories.SequenceEqual({MediaCategory.Image}) AndAlso
                     conv.Accepts.Extensions.SequenceEqual({"raw", "tif"}) AndAlso
                     conv.Accepts.Min = 1 AndAlso conv.Accepts.Max = 10 AndAlso
                     conv.Input.OptionName = "in" AndAlso Not conv.Input.Positional AndAlso
                     conv.Input.ListFileOption = "list" AndAlso conv.Input.PerItem AndAlso
                     conv.Effect = DeclaredActionEffect.CreatesIn AndAlso
                     conv.OutputOption = "out" AndAlso conv.OutputKind = "folder" AndAlso
                     conv.ProgressEvents AndAlso
                     conv.Meaning = "action.convert" AndAlso
                     conv.Title = exact40 AndAlso
                     conv.Placement.Kind = DeclaredActionPlacementKind.Selection AndAlso
                     conv.Placement.Group = "convert" AndAlso
                     conv.Placement.Order = 20 AndAlso
                     conv.Placement.SuggestedKey = "Ctrl+Alt+C"

        Dim miniOk = mini IsNot Nothing AndAlso
                     mini.Accepts.Items = DeclaredAcceptsItems.Files AndAlso
                     mini.Accepts.Categories.SequenceEqual({MediaCategory.Document}) AndAlso
                     mini.Input.Positional AndAlso
                     mini.Effect = DeclaredActionEffect.Reads

        Dim othersKept = probe.Answered AndAlso
                         probe.ProductName = "SynthTool" AndAlso
                         probe.CommandSet = "2.3" AndAlso
                         probe.Verbs.Count = 11 AndAlso
                         probe.Verbs.Contains("plain-verb") AndAlso
                         probe.Verbs.Contains("bad-no-accepts") AndAlso
                         probe.DeclaredActions.Count = 2

        Check("declared:parse-valid-and-malformed", fullOk AndAlso miniOk AndAlso othersKept,
              $"full={fullOk} mini={miniOk} count={probe.DeclaredActions.Count} verbs={probe.Verbs.Count}")
    End Sub

    Private Sub CheckAf1QueueableMatrix()
        Dim makeCmd = Function(json As String) As DeclaredFileAction
                          Dim obj = TryCast(JsonNode.Parse(json), JsonObject)
                          Return DeclaredFileAction.ReadFileAction(obj, "tool.exe")
                      End Function

        Dim oneshotFalseFlag = makeCmd("{""name"":""batch"",""coldStart"":""oneshot"",""fileAction"":{""accepts"":{""items"":""files""},""queueable"":false}}")
        Dim startAct = makeCmd("{""name"":""open-batch"",""coldStart"":""start"",""fileAction"":{""accepts"":{""items"":""files""}}}")
        Dim interactiveTrueFlag = makeCmd("{""name"":""pick"",""coldStart"":""oneshot"",""interactive"":true,""fileAction"":{""accepts"":{""items"":""file""},""queueable"":true}}")
        Dim focusedTarget = makeCmd("{""name"":""paste"",""coldStart"":""oneshot"",""target"":""focused-window"",""fileAction"":{""accepts"":{""items"":""file""},""queueable"":true}}")
        Dim realInputExplicit = makeCmd("{""name"":""type-text"",""coldStart"":""oneshot"",""realInput"":true,""fileAction"":{""accepts"":{""items"":""file""},""queueable"":true}}")
        Dim realInputSection12 = makeCmd("{""name"":""input type"",""risk"":""writes-user-data"",""coldStart"":""refuse"",""args"":[{""name"":""window-pid""}],""fileAction"":{""accepts"":{""items"":""file""},""queueable"":true}}")
        Dim realInputByWindowArgs = makeCmd("{""name"":""send-keys"",""risk"":""writes-user-data"",""coldStart"":""refuse"",""args"":[{""name"":""window-title""}],""fileAction"":{""accepts"":{""items"":""file""},""queueable"":true}}")
        Dim refuseAct = makeCmd("{""name"":""live-job"",""coldStart"":""refuse"",""fileAction"":{""accepts"":{""items"":""files""},""queueable"":true}}")

        Dim ok = DeclaredFileAction.DeriveQueueable(Nothing, True) = False AndAlso
                 DeclaredFileAction.DeriveQueueable(oneshotFalseFlag, False) = True AndAlso
                 DeclaredFileAction.DeriveQueueable(startAct, False) = True AndAlso
                 DeclaredFileAction.DeriveQueueable(interactiveTrueFlag, True) = False AndAlso
                 DeclaredFileAction.DeriveQueueable(focusedTarget, True) = False AndAlso
                 DeclaredFileAction.DeriveQueueable(realInputExplicit, True) = False AndAlso
                 DeclaredFileAction.DeriveQueueable(realInputSection12, True) = False AndAlso
                 DeclaredFileAction.DeriveQueueable(realInputByWindowArgs, True) = False AndAlso
                 DeclaredFileAction.DeriveQueueable(refuseAct, False) = False AndAlso
                 DeclaredFileAction.DeriveQueueable(refuseAct, True) = True

        Check("declared:af1-queueable-matrix", ok,
              $"oneshot={DeclaredFileAction.DeriveQueueable(oneshotFalseFlag, False)} interactive={DeclaredFileAction.DeriveQueueable(interactiveTrueFlag, True)} " &
              $"focused={DeclaredFileAction.DeriveQueueable(focusedTarget, True)} sec12={DeclaredFileAction.DeriveQueueable(realInputSection12, True)} " &
              $"winArgs={DeclaredFileAction.DeriveQueueable(realInputByWindowArgs, True)} refuseOff={DeclaredFileAction.DeriveQueueable(refuseAct, False)} refuseOn={DeclaredFileAction.DeriveQueueable(refuseAct, True)}")
    End Sub

    Private Sub CheckAcceptsMatching(root As String)
        Dim folder = Path.Combine(root, "match")
        Directory.CreateDirectory(folder)
        Dim img = New PanelItem("photo.JPG", 10, DateTime.Now, False)
        Dim raw = New PanelItem("shot.raw", 10, DateTime.Now, False)
        Dim txt = New PanelItem("note.txt", 10, DateTime.Now, False)
        Dim junk = New PanelItem("temp.tmp", 10, DateTime.Now, False)
        Dim hiddenDot = New PanelItem(".gitignore", 10, DateTime.Now, False)
        Dim subA = New PanelItem("SubA", 0, DateTime.Now, True)
        Dim subB = New PanelItem("SubB", 0, DateTime.Now, True)

        Dim ctxOneImg = ActionContext.ForSelection(folder, {img}, img)
        Dim ctxOneRaw = ActionContext.ForSelection(folder, {raw}, raw)
        ' ForSelection takes the marked items, so they are marked before the call.
        Dim twoImgs = {img, New PanelItem("b.png", 10, DateTime.Now, False)}
        For Each it In twoImgs
            it.Marked = True
        Next
        Dim ctxTwoImgs = ActionContext.ForSelection(folder, twoImgs, Nothing)
        Dim ctxThreeImgs = ActionContext.ForSelection(folder, {img, raw, New PanelItem("c.webp", 10, DateTime.Now, False)}, Nothing)
        Dim ctxMixed = ActionContext.ForSelection(folder, {img, txt}, Nothing)
        Dim ctxJunk = ActionContext.ForSelection(folder, {junk}, junk)
        Dim ctxDot = ActionContext.ForSelection(folder, {hiddenDot}, hiddenDot)
        Dim ctxOneFolder = ActionContext.ForSelection(folder, {subA}, subA)
        Dim ctxTwoFolders = ActionContext.ForSelection(folder, {subA, subB}, Nothing)
        Dim ctxEmpty = ActionContext.ForSelection(folder, Array.Empty(Of PanelItem)(), Nothing)

        Dim imgOrRaw = DeclaredFileAction.ReadFileAction(TryCast(JsonNode.Parse(
            "{""name"":""a"",""fileAction"":{""accepts"":{""categories"":[""image""],""extensions"":["".RAW""],""items"":""files"",""min"":1,""max"":2}}}"), JsonObject))
        Dim singleFile = DeclaredFileAction.ReadFileAction(TryCast(JsonNode.Parse(
            "{""name"":""b"",""fileAction"":{""accepts"":{""categories"":[""image""],""items"":""file""}}}"), JsonObject))
        Dim anyFile = DeclaredFileAction.ReadFileAction(TryCast(JsonNode.Parse(
            "{""name"":""c"",""fileAction"":{""accepts"":{""items"":""files""}}}"), JsonObject))
        Dim folderAct = DeclaredFileAction.ReadFileAction(TryCast(JsonNode.Parse(
            "{""name"":""d"",""fileAction"":{""accepts"":{""items"":""folder""}}}"), JsonObject))
        Dim treeAct = DeclaredFileAction.ReadFileAction(TryCast(JsonNode.Parse(
            "{""name"":""e"",""fileAction"":{""accepts"":{""items"":""tree"",""min"":1,""max"":2}}}"), JsonObject))
        Dim panelAct = DeclaredFileAction.ReadFileAction(TryCast(JsonNode.Parse(
            "{""name"":""f"",""fileAction"":{""accepts"":{""items"":""panel""}}}"), JsonObject))
        Dim futureOnly = DeclaredFileAction.ReadFileAction(TryCast(JsonNode.Parse(
            "{""name"":""g"",""fileAction"":{""accepts"":{""categories"":[""hologram""]}}}"), JsonObject))

        ' Mark all items in ctxThreeImgs/ctxMixed/ctxTwoFolders so ForSelection returns all of them.
        ctxThreeImgs = ActionContext.ForSelection(folder, {img, raw, New PanelItem("c.webp", 10, DateTime.Now, False)}.Select(Function(x)
                                                                                                                               x.Marked = True
                                                                                                                               Return x
                                                                                                                           End Function), Nothing)
        ctxMixed = ActionContext.ForSelection(folder, {img, txt}.Select(Function(x)
                                                                              x.Marked = True
                                                                              Return x
                                                                          End Function), Nothing)
        ctxTwoFolders = ActionContext.ForSelection(folder, {subA, subB}.Select(Function(x)
                                                                                   x.Marked = True
                                                                                   Return x
                                                                               End Function), Nothing)
        img.Marked = False
        raw.Marked = False
        txt.Marked = False
        subA.Marked = False
        subB.Marked = False

        Dim ok = DeclaredFileAction.MatchesSelection(imgOrRaw, ctxOneImg) AndAlso
                 DeclaredFileAction.MatchesSelection(imgOrRaw, ctxOneRaw) AndAlso
                 DeclaredFileAction.MatchesSelection(imgOrRaw, ctxTwoImgs) AndAlso
                 Not DeclaredFileAction.MatchesSelection(imgOrRaw, ctxThreeImgs) AndAlso
                 Not DeclaredFileAction.MatchesSelection(imgOrRaw, ctxMixed) AndAlso
                 Not DeclaredFileAction.MatchesSelection(imgOrRaw, ctxJunk) AndAlso
                 Not DeclaredFileAction.MatchesSelection(imgOrRaw, ctxDot) AndAlso
                 Not DeclaredFileAction.MatchesSelection(imgOrRaw, ctxOneFolder) AndAlso
                 DeclaredFileAction.MatchesSelection(singleFile, ctxOneImg) AndAlso
                 Not DeclaredFileAction.MatchesSelection(singleFile, ctxTwoImgs) AndAlso
                 DeclaredFileAction.MatchesSelection(anyFile, ctxMixed) AndAlso
                 Not DeclaredFileAction.MatchesSelection(anyFile, ctxEmpty) AndAlso
                 DeclaredFileAction.MatchesSelection(folderAct, ctxOneFolder) AndAlso
                 Not DeclaredFileAction.MatchesSelection(folderAct, ctxOneImg) AndAlso
                 Not DeclaredFileAction.MatchesSelection(folderAct, ctxTwoFolders) AndAlso
                 DeclaredFileAction.MatchesSelection(treeAct, ctxOneFolder) AndAlso
                 DeclaredFileAction.MatchesSelection(treeAct, ctxTwoFolders) AndAlso
                 DeclaredFileAction.MatchesSelection(panelAct, ctxEmpty) AndAlso
                 Not DeclaredFileAction.MatchesSelection(panelAct, New ActionContext With {.Folder = ""}) AndAlso
                 Not DeclaredFileAction.MatchesSelection(futureOnly, ctxOneImg) AndAlso
                 Not DeclaredFileAction.MatchesSelection(futureOnly, ctxEmpty)

        Check("declared:accepts-matching", ok,
              $"futureOnlyImg={DeclaredFileAction.MatchesSelection(futureOnly, ctxOneImg)} junk={DeclaredFileAction.MatchesSelection(imgOrRaw, ctxJunk)}")
    End Sub

    Private Sub CheckHkcuDiscovery(root As String)
        Dim area = Path.Combine(root, "hkcu")
        Directory.CreateDirectory(area)
        Dim regRoot = "Software\FileDO\SelfTest\SzaPrograms_" & Guid.NewGuid().ToString("N")

        Dim goodDir = Path.Combine(area, "good")
        Dim carriedDir = Path.Combine(area, "carried")
        Dim relDir = Path.Combine(area, "rel")
        Dim knownDir = Path.Combine(area, "known")
        Directory.CreateDirectory(goodDir)
        Directory.CreateDirectory(carriedDir)
        Directory.CreateDirectory(relDir)
        Directory.CreateDirectory(knownDir)

        Dim goodCmd = Path.Combine(goodDir, "synth.cmd")
        WriteSynthManifestCmd(goodCmd, supportLang:=True)
        Dim carriedCmd = Path.Combine(carriedDir, "carried.cmd")
        File.WriteAllText(carriedCmd, "@echo off" & vbCrLf)
        File.WriteAllText(Path.Combine(carriedDir, "carried.carried"), "")
        Dim relExe = Path.Combine(relDir, "rel.cmd")
        File.WriteAllText(relExe, "@echo off" & vbCrLf)
        Dim knownCmd = Path.Combine(knownDir, "CyrFlip.exe")
        File.WriteAllBytes(knownCmd, Array.Empty(Of Byte)())
        Dim missingExe = Path.Combine(area, "gone", "missing.exe")

        Try
            Using baseKey = Registry.CurrentUser.CreateSubKey(regRoot)
                Using k = baseKey.CreateSubKey("SerZhyAle.SynthTool")
                    k.SetValue("Exe", goodCmd)
                    k.SetValue("Channel", "copy")
                    k.SetValue("Version", "1.2.3")
                    k.SetValue("ManifestVersion", "2.0")
                End Using
                Using k = baseKey.CreateSubKey("SerZhyAle.CarriedTool")
                    k.SetValue("Exe", carriedCmd)
                End Using
                Using k = baseKey.CreateSubKey("SerZhyAle.RelativeTool")
                    k.SetValue("Exe", "rel\rel.cmd")
                End Using
                Using k = baseKey.CreateSubKey("SerZhyAle.MissingTool")
                    k.SetValue("Exe", missingExe)
                End Using
                Using k = baseKey.CreateSubKey("SerZhyAle.CyrFlip")
                    k.SetValue("Exe", knownCmd)
                End Using
            End Using

            Dim sources As New RealRegistryOnlySources() With {.ProgramsRegistryPath = regRoot}
            Dim recs = sources.RegisteredProgramRecords().ToList()
            Dim finder As New ProgramFinder(sources) With {.Language = "uk", .ProbeMs = 5000}
            Dim all = finder.FindAll()
            Dim synth = all.FirstOrDefault(Function(f) f.Program.IsDiscovered AndAlso f.Program.ProductIds.Contains("SerZhyAle.SynthTool"))
            Dim carriedFound = all.Any(Function(f) f.Program.IsDiscovered AndAlso f.Program.ProductIds.Contains("SerZhyAle.CarriedTool"))
            Dim relFound = all.Any(Function(f) f.Program.IsDiscovered AndAlso f.Program.ProductIds.Contains("SerZhyAle.RelativeTool"))
            Dim missingFound = all.Any(Function(f) f.Program.IsDiscovered AndAlso f.Program.ProductIds.Contains("SerZhyAle.MissingTool"))
            Dim dupCyrFlip = all.Where(Function(f) f.Program.ProductIds.Contains("SerZhyAle.CyrFlip")).Count()
            Dim cyrFound = all.FirstOrDefault(Function(f) f.Program.Key = "cyrflip")

            Dim ok = recs.Count = 2 AndAlso
                     synth IsNot Nothing AndAlso synth.Installed AndAlso
                     synth.InUse.Source = CopySource.Record AndAlso
                     synth.InUse.Version = "1.2.3" AndAlso
                     synth.Program.Name = "Synth Tool" AndAlso
                     synth.Probe.Answered AndAlso
                     synth.Probe.Language = "uk" AndAlso
                     synth.Probe.DeclaredActions.Count = 1 AndAlso
                     synth.Probe.DeclaredActions(0).Title = "Обробити файли" AndAlso
                     Not carriedFound AndAlso Not relFound AndAlso Not missingFound AndAlso
                     dupCyrFlip = 1 AndAlso cyrFound IsNot Nothing AndAlso cyrFound.Installed

            Check("declared:hkcu-discovery", ok,
                  $"recs={recs.Count} synth={synth IsNot Nothing} title='{If(synth?.Probe.DeclaredActions.FirstOrDefault()?.Title, "")}' dupCyr={dupCyrFlip}")
        Finally
            Try
                Registry.CurrentUser.DeleteSubKeyTree(regRoot, False)
            Catch
            End Try
        End Try
    End Sub

    Private Sub CheckProbeLangAndFallback(root As String)
        Dim area = Path.Combine(root, "probe")
        Directory.CreateDirectory(area)
        Dim langCmd = Path.Combine(area, "with-lang.cmd")
        WriteSynthManifestCmd(langCmd, supportLang:=True)
        Dim legacyCmd = Path.Combine(area, "legacy-no-lang.cmd")
        WriteSynthManifestCmd(legacyCmd, supportLang:=False)

        Dim loc = ProgramFinder.Probe(langCmd, 5000, "uk")
        Dim fb = ProgramFinder.Probe(legacyCmd, 5000, "uk")

        Dim ok = loc.Answered AndAlso loc.Language = "uk" AndAlso
                 loc.DeclaredActions.Count = 1 AndAlso loc.DeclaredActions(0).Title = "Обробити файли" AndAlso
                 fb.Answered AndAlso fb.Language = "" AndAlso
                 fb.DeclaredActions.Count = 1 AndAlso fb.DeclaredActions(0).Title = "Process files"

        Check("declared:probe-lang-and-fallback", ok,
              $"loc=({loc.Answered},{loc.Language},'{If(loc.DeclaredActions.FirstOrDefault()?.Title, "")}') fb=({fb.Answered},{fb.Language},'{If(fb.DeclaredActions.FirstOrDefault()?.Title, "")}')")
    End Sub

    Private Sub CheckCacheV3RoundTrip(root As String)
        Dim area = Path.Combine(root, "cache-v3")
        Directory.CreateDirectory(area)
        Dim exe = Path.Combine(area, "FastMediaSorter_LITE.exe")
        File.WriteAllBytes(exe, Array.Empty(Of Byte)())
        Dim ticks = File.GetLastWriteTimeUtc(exe).Ticks.ToString(Globalization.CultureInfo.InvariantCulture)

        ' 1. Meta v2 entry is skipped so ProbeCached refreshes it once.
        Dim oldStore As New SettingsStore(Path.Combine(area, "old"), "SELFTEST-PC")
        oldStore.PcPart.SetNode(ProgramFinder.CacheNode, JsonNode.Parse(
            "{""" & exe.Replace("\", "\\") & "|" & ticks & """:{""meta"":2,""set"":""1.14"",""verbs"":[""open""]}}"))
        Dim v2Dropped = ProgramFinder.CacheMetaVersion = 3 AndAlso ProgramFinder.ReadCache(oldStore.PcPart).Count = 0

        ' 2. Meta v3 round-trips DeclaredActions (including Language & ProductName) and keys cache by language.
        Dim manifest =
            "{""schemaVersion"":1,""product"":""SynthTool"",""exe"":""synthtool.exe"",""cliVersion"":""3.1"",""commands"":[" &
            "{""name"":""pack"",""risk"":""writes-user-data"",""forward"":""never"",""coldStart"":""oneshot"",""timeoutMs"":30000," &
            """args"":[{""name"":""json""},{""name"":""result""}]," &
            """fileAction"":{""accepts"":{""categories"":[""image"",""document""],""extensions"":[""md""],""items"":""files"",""min"":1,""max"":50}," &
            """input"":{""option"":""in"",""listFile"":""list"",""perItem"":true},""effect"":""creates-in""," &
            """output"":{""option"":""out"",""kind"":""folder""},""progress"":{""events"":true}," &
            """meaning"":""action.pack"",""title"":""Запакувати"",""placement"":{""where"":""selection"",""group"":""arch"",""order"":5,""key"":""Ctrl+P""}}}]}"

        Dim store As New SettingsStore(Path.Combine(area, "new"), "SELFTEST-PC")
        Dim s As New NoRegistrySources(area)
        Dim calls = 0
        Dim prober = Function(p As String) As ProbeResult
                         calls += 1
                         Dim pr As New ProbeResult()
                         ProgramFinder.ReadManifest(manifest, pr)
                         pr.Language = "uk"
                         Return pr
                     End Function
        Dim fms = ProgramFinder.Known().First(Function(k) k.Key = "fms")
        Dim f1 As New ProgramFinder(s) With {.Language = "uk", .Prober = prober}
        f1.FindAll({fms})
        ProgramFinder.WriteCache(store.PcPart, f1.Cache)
        store.PcPart.Save()

        Dim reloadedStore As New SettingsStore(Path.Combine(area, "new"), "SELFTEST-PC")
        Dim loadedCache = ProgramFinder.ReadCache(reloadedStore.PcPart)
        Dim f2 As New ProgramFinder(s) With {.Language = "uk", .Cache = loadedCache, .Prober = prober}
        Dim hit = f2.FindAll({fms})(0)
        Dim callsAfterHit = calls
        Dim f3 As New ProgramFinder(s) With {.Language = "de", .Cache = loadedCache, .Prober = prober}
        f3.FindAll({fms})
        Dim callsAfterLangChange = calls

        Dim d = hit.Probe.DeclaredActions.FirstOrDefault()
        Dim roundTripOk = d IsNot Nothing AndAlso
                          hit.Probe.ProductName = "SynthTool" AndAlso
                          hit.Probe.Language = "uk" AndAlso
                          d.Verb = "pack" AndAlso d.Exe = "synthtool.exe" AndAlso
                          d.Risk = "writes-user-data" AndAlso d.Forward = "never" AndAlso d.ColdStart = "oneshot" AndAlso
                          d.TimeoutMs = 30000 AndAlso d.HasJsonArg AndAlso d.HasResultArg AndAlso
                          d.Accepts.Categories.SequenceEqual({MediaCategory.Image, MediaCategory.Document}) AndAlso
                          d.Accepts.Extensions.SequenceEqual({"md"}) AndAlso
                          d.Accepts.Min = 1 AndAlso d.Accepts.Max = 50 AndAlso
                          d.Input.OptionName = "in" AndAlso d.Input.ListFileOption = "list" AndAlso d.Input.PerItem AndAlso
                          d.Effect = DeclaredActionEffect.CreatesIn AndAlso
                          d.OutputOption = "out" AndAlso d.OutputKind = "folder" AndAlso
                          d.ProgressEvents AndAlso d.Meaning = "action.pack" AndAlso
                          d.Title = "Запакувати" AndAlso
                          d.Placement.Kind = DeclaredActionPlacementKind.Selection AndAlso
                          d.Placement.Group = "arch" AndAlso d.Placement.Order = 5 AndAlso d.Placement.SuggestedKey = "Ctrl+P"

        Check("declared:cache-v3-roundtrip",
              v2Dropped AndAlso roundTripOk AndAlso callsAfterHit = 1 AndAlso callsAfterLangChange = 2,
              $"v2Dropped={v2Dropped} rt={roundTripOk} callsHit={callsAfterHit} callsLang={callsAfterLangChange}")
    End Sub

    Private Sub CheckPolicyConfirmMatrix()
        Dim effects = {
            DeclaredActionEffect.Reads,
            DeclaredActionEffect.CreatesBeside,
            DeclaredActionEffect.CreatesIn,
            DeclaredActionEffect.ChangesInPlace,
            DeclaredActionEffect.Moves,
            DeclaredActionEffect.Deletes,
            DeclaredActionEffect.Sends
        }
        Dim risks = {"", "safe", "reads-user-data", "writes-user-data", "leaves-machine"}
        Dim expectedEffect = Function(e As DeclaredActionEffect) As DeclaredConfirmLevel
                                 Select Case e
                                     Case DeclaredActionEffect.Reads, DeclaredActionEffect.CreatesBeside, DeclaredActionEffect.CreatesIn
                                         Return DeclaredConfirmLevel.None
                                     Case DeclaredActionEffect.ChangesInPlace, DeclaredActionEffect.Moves
                                         Return DeclaredConfirmLevel.Standard
                                     Case Else
                                         Return DeclaredConfirmLevel.Strong
                                 End Select
                             End Function
        Dim expectedRisk = Function(r As String) As DeclaredConfirmLevel
                               Select Case r
                                   Case "", "safe", "reads-user-data"
                                       Return DeclaredConfirmLevel.None
                                   Case "writes-user-data"
                                       Return DeclaredConfirmLevel.Standard
                                   Case "leaves-machine"
                                       Return DeclaredConfirmLevel.Strong
                                   Case Else
                                       Return DeclaredConfirmLevel.Standard
                               End Select
                           End Function

        Dim mismatches As New List(Of String)()
        If DeclaredActionPolicy.ConfirmLevelOf(CType(Nothing, DeclaredFileAction)) <> DeclaredConfirmLevel.None Then
            mismatches.Add("null")
        End If
        For Each eff In effects
            For Each r In risks
                Dim want = CType(Math.Max(CInt(expectedEffect(eff)), CInt(expectedRisk(r))), DeclaredConfirmLevel)
                Dim got = DeclaredActionPolicy.ConfirmLevelOf(eff, r)
                Dim act As New DeclaredFileAction With {.Effect = eff, .Risk = r}
                Dim gotAct = DeclaredActionPolicy.ConfirmLevelOf(act)
                If got <> want OrElse gotAct <> want Then
                    mismatches.Add($"{eff}+{r}:want={want},got={got}/{gotAct}")
                End If
            Next
        Next
        If DeclaredActionPolicy.ConfirmLevelOf(DeclaredActionEffect.Reads, "future-risk") <> DeclaredConfirmLevel.Standard Then
            mismatches.Add("reads+future-risk")
        End If
        If DeclaredActionPolicy.ConfirmLevelOf(DeclaredActionEffect.Deletes, "future-risk") <> DeclaredConfirmLevel.Strong Then
            mismatches.Add("deletes+future-risk")
        End If

        Check("declared:policy-confirm-matrix", mismatches.Count = 0,
              If(mismatches.Count = 0, "35+3 cases ok", String.Join("; ", mismatches)))
    End Sub

    Private Sub CheckPolicyRefreshTargets()
        Dim ok = DeclaredActionPolicy.RefreshTargetOf(CType(Nothing, DeclaredFileAction)) = DeclaredRefreshTarget.None AndAlso
                 DeclaredActionPolicy.RefreshTargetOf(DeclaredActionEffect.Reads) = DeclaredRefreshTarget.None AndAlso
                 DeclaredActionPolicy.RefreshTargetOf(DeclaredActionEffect.Sends) = DeclaredRefreshTarget.None AndAlso
                 DeclaredActionPolicy.RefreshTargetOf(DeclaredActionEffect.CreatesBeside) = DeclaredRefreshTarget.SourcePanel AndAlso
                 DeclaredActionPolicy.RefreshTargetOf(DeclaredActionEffect.ChangesInPlace) = DeclaredRefreshTarget.SourcePanel AndAlso
                 DeclaredActionPolicy.RefreshTargetOf(DeclaredActionEffect.Deletes) = DeclaredRefreshTarget.SourcePanel AndAlso
                 DeclaredActionPolicy.RefreshTargetOf(DeclaredActionEffect.CreatesIn) = DeclaredRefreshTarget.OutputFolder AndAlso
                 DeclaredActionPolicy.RefreshTargetOf(DeclaredActionEffect.Moves) = DeclaredRefreshTarget.BothPanels AndAlso
                 DeclaredActionPolicy.RefreshTargetOf(New DeclaredFileAction With {.Effect = DeclaredActionEffect.Moves}) = DeclaredRefreshTarget.BothPanels
        Check("declared:policy-refresh-targets", ok, If(ok, "7+2 cases ok", "mismatch"))
    End Sub

    Private Sub CheckPolicyRule13AndFiveLangTexts()
        Dim missingDecl = DeclaredActionTexts.Missing()
        Dim missingAll = CommanderText.MissingTexts()
        Dim problems As New List(Of String)()
        If missingDecl.Count > 0 Then problems.Add("declMissing=" & String.Join(",", missingDecl))
        If missingAll.Count > 0 Then problems.Add("allMissing=" & String.Join(",", missingAll))

        Dim neverWrite As New DeclaredFileAction With {.Verb = "pack", .Forward = "never", .Risk = "writes-user-data", .Title = "Pack files"}
        Dim neverLeave As New DeclaredFileAction With {.Verb = "send", .Forward = "never", .Risk = "leaves-machine"}
        Dim alwaysSafe As New DeclaredFileAction With {.Verb = "info", .Forward = "always", .Risk = "safe"}
        Dim alwaysRead As New DeclaredFileAction With {.Verb = "scan", .Forward = "always", .Risk = "reads-user-data", .Title = "Scan files"}
        Dim alwaysWrite As New DeclaredFileAction With {.Verb = "edit", .Forward = "always", .Risk = "writes-user-data", .Title = "Edit files"}
        Dim alwaysLeave As New DeclaredFileAction With {.Verb = "upload", .Forward = "always", .Risk = "leaves-machine"}

        Dim synth As New FoundProgram With {
            .Program = New KnownProgram With {.Key = "synthtool", .Name = "Synth Tool", .IsDiscovered = True},
            .Probe = New ProbeResult With {.ProductName = "Synth Tool"}
        }
        Dim fms As New FoundProgram With {.Program = New KnownProgram With {.Key = "fms", .Name = "FastMediaSorter"}}
        Dim streams As New FoundProgram With {.Program = New KnownProgram With {.Key = "streams", .Name = "StreamsPlayer"}}

        Dim offReply As New ProgramCallReply With {.ExitCode = 12, .Reason = "switch-off", .Refusal = ProgramRefusalKind.SwitchOff}
        If DeclaredActionPolicy.IsRule13Gated(neverWrite) OrElse DeclaredActionPolicy.IsRule13Gated(neverLeave) Then
            problems.Add("forward-never-gated")
        End If
        Dim neverEval = DeclaredActionPolicy.EvaluateSwitchGate(synth, neverWrite, offReply, "en")
        If Not neverEval.Bypassed OrElse neverEval.Blocked Then problems.Add("forward-never-eval")

        If DeclaredActionPolicy.IsRule13Gated(alwaysSafe) Then problems.Add("safe-gated")
        If Not (DeclaredActionPolicy.IsRule13Gated(alwaysRead) AndAlso DeclaredActionPolicy.IsRule13Gated(alwaysWrite) AndAlso DeclaredActionPolicy.IsRule13Gated(alwaysLeave)) Then
            problems.Add("non-safe-not-gated")
        End If
        Dim blockEval = DeclaredActionPolicy.EvaluateSwitchGate(synth, alwaysWrite, offReply, "en")
        If Not blockEval.Blocked OrElse blockEval.Bypassed OrElse String.IsNullOrWhiteSpace(blockEval.Message) OrElse String.IsNullOrWhiteSpace(blockEval.SettingName) Then
            problems.Add("switchoff-eval")
        End If

        For Each lang In {"en", "ru", "uk", "de", "fr"}
            For Each prog In {fms, streams, synth}
                Dim sw = DeclaredActionPolicy.Rule13SettingName(prog, lang)
                Dim plain = DeclaredActionPolicy.FormatSwitchRefusal(prog, lang)
                Dim withAct = DeclaredActionPolicy.FormatSwitchRefusal(prog, lang, alwaysWrite)
                If String.IsNullOrWhiteSpace(sw) OrElse sw.StartsWith("decl.", StringComparison.Ordinal) OrElse sw.StartsWith("prog.", StringComparison.Ordinal) Then
                    problems.Add($"setting:{prog.Program.Key}:{lang}")
                End If
                For Each msg In {plain, withAct}
                    If String.IsNullOrWhiteSpace(msg) OrElse
                       Not msg.Contains(prog.Program.Name, StringComparison.Ordinal) OrElse
                       Not msg.Contains(sw, StringComparison.Ordinal) OrElse
                       msg.Contains("...", StringComparison.Ordinal) Then
                        problems.Add($"refusal:{prog.Program.Key}:{lang}")
                    End If
                Next
            Next
        Next

        Check("declared:policy-rule13-switch-refusals", problems.Count = 0,
              If(problems.Count = 0, "5 langs x 3 programs ok", String.Join("; ", problems)))
    End Sub

    Private Sub CheckInvokerModesAndOutput(root As String)
        Dim area = Path.Combine(root, "invoker")
        Dim tempDir = Path.Combine(area, "tmp")
        Directory.CreateDirectory(area)
        Directory.CreateDirectory(tempDir)
        Dim p1 = Path.Combine(area, "a.jpg")
        Dim p2 = Path.Combine(area, "фото-ї-ß.jpg")
        Dim existingSheet = Path.Combine(area, "sheet.png")
        Dim existingPerItem = Path.Combine(area, "a-out.jpg")
        File.WriteAllText(p1, "1")
        File.WriteAllText(p2, "2")
        File.WriteAllText(existingSheet, "keep-sheet")
        File.WriteAllText(existingPerItem, "keep-a-out")
        Dim outDir = Path.Combine(area, "out")
        Directory.CreateDirectory(outDir)

        Dim problems As New List(Of String)()

        ' 1. Positional args (multi-word verb).
        Dim posAct As New DeclaredFileAction With {.Verb = "picture info", .Input = New DeclaredActionInput With {.Positional = True}}
        Dim posPlan = DeclaredActionPolicy.BuildInvocationSteps(posAct, New DeclaredInvocationRequest With {.Inputs = {p1, p2}})
        If Not posPlan.Ok OrElse posPlan.Steps.Count <> 1 OrElse
           Not posPlan.Steps(0).SequenceEqual({"picture", "info", p1, p2}) Then
            problems.Add("positional")
        End If

        ' 2. Repeated option.
        Dim optAct As New DeclaredFileAction With {.Verb = "pack", .Input = New DeclaredActionInput With {.OptionName = "in"}}
        Dim optPlan = DeclaredActionPolicy.BuildInvocationSteps(optAct, New DeclaredInvocationRequest With {.Inputs = {p1, p2}})
        If Not optPlan.Ok OrElse optPlan.Steps.Count <> 1 OrElse
           Not optPlan.Steps(0).SequenceEqual({"pack", "--in", p1, "--in", p2}) Then
            problems.Add("repeated-opt")
        End If

        ' 3. UTF-8 listFile (listFile-only with 1 item, and option+listFile with 2 items).
        Dim listOnlyAct As New DeclaredFileAction With {.Verb = "batch", .Input = New DeclaredActionInput With {.ListFileOption = "list"}}
        Dim listOnlyPlan = DeclaredActionPolicy.BuildInvocationSteps(listOnlyAct, New DeclaredInvocationRequest With {.Inputs = {p2}, .TempDir = tempDir})
        Try
            If Not listOnlyPlan.Ok OrElse Not listOnlyPlan.UsedListFile OrElse listOnlyPlan.TempListFiles.Count <> 1 OrElse
               listOnlyPlan.Steps.Count <> 1 OrElse listOnlyPlan.Steps(0).Count <> 3 OrElse
               listOnlyPlan.Steps(0)(0) <> "batch" OrElse listOnlyPlan.Steps(0)(1) <> "--list" Then
                problems.Add("list-only")
            Else
                Dim rawBytes = File.ReadAllBytes(listOnlyPlan.TempListFiles(0))
                Dim hasBom = rawBytes.Length >= 3 AndAlso rawBytes(0) = &HEF AndAlso rawBytes(1) = &HBB AndAlso rawBytes(2) = &HBF
                Dim lines = File.ReadAllLines(listOnlyPlan.TempListFiles(0), New UTF8Encoding(False))
                If hasBom OrElse Not lines.SequenceEqual({p2}) Then problems.Add("list-only-utf8")
            End If
        Finally
            listOnlyPlan.CleanupTempFiles()
        End Try
        If listOnlyPlan.TempListFiles.Any(Function(f) File.Exists(f)) Then problems.Add("list-only-cleanup")

        Dim listBothAct As New DeclaredFileAction With {.Verb = "batch", .Input = New DeclaredActionInput With {.OptionName = "in", .ListFileOption = "list"}}
        Dim listBothPlan = DeclaredActionPolicy.BuildInvocationSteps(listBothAct, New DeclaredInvocationRequest With {.Inputs = {p1, p2}, .TempDir = tempDir, .ListFileThreshold = 2})
        Try
            If Not listBothPlan.Ok OrElse Not listBothPlan.UsedListFile OrElse listBothPlan.TempListFiles.Count <> 1 OrElse
               listBothPlan.Steps(0)(1) <> "--list" Then
                problems.Add("list-both")
            Else
                Dim rawBytes = File.ReadAllBytes(listBothPlan.TempListFiles(0))
                Dim hasBom = rawBytes.Length >= 3 AndAlso rawBytes(0) = &HEF AndAlso rawBytes(1) = &HBB AndAlso rawBytes(2) = &HBF
                Dim lines = File.ReadAllLines(listBothPlan.TempListFiles(0), New UTF8Encoding(False))
                If hasBom OrElse Not lines.SequenceEqual({p1, p2}) Then problems.Add("list-both-utf8")
            End If
        Finally
            listBothPlan.CleanupTempFiles()
        End Try
        If listBothPlan.TempListFiles.Any(Function(f) File.Exists(f)) Then problems.Add("list-both-cleanup")

        ' 4. perItem: true (positional and option).
        Dim perPosAct As New DeclaredFileAction With {.Verb = "check", .Input = New DeclaredActionInput With {.Positional = True, .PerItem = True}}
        Dim perPosPlan = DeclaredActionPolicy.BuildInvocationSteps(perPosAct, New DeclaredInvocationRequest With {.Inputs = {p1, p2}})
        If Not perPosPlan.Ok OrElse perPosPlan.Steps.Count <> 2 OrElse
           Not perPosPlan.Steps(0).SequenceEqual({"check", p1}) OrElse
           Not perPosPlan.Steps(1).SequenceEqual({"check", p2}) Then
            problems.Add("per-item-pos")
        End If

        Dim perOptAct As New DeclaredFileAction With {.Verb = "check", .Input = New DeclaredActionInput With {.OptionName = "file", .PerItem = True}}
        Dim perOptPlan = DeclaredActionPolicy.BuildInvocationSteps(perOptAct, New DeclaredInvocationRequest With {.Inputs = {p1, p2}})
        If Not perOptPlan.Ok OrElse perOptPlan.Steps.Count <> 2 OrElse
           Not perOptPlan.Steps(0).SequenceEqual({"check", "--file", p1}) OrElse
           Not perOptPlan.Steps(1).SequenceEqual({"check", "--file", p2}) Then
            problems.Add("per-item-opt")
        End If

        ' 5. Output folder.
        Dim folderOutAct As New DeclaredFileAction With {
            .Verb = "export",
            .Effect = DeclaredActionEffect.CreatesIn,
            .Input = New DeclaredActionInput With {.Positional = True},
            .OutputOption = "out",
            .OutputKind = "folder"
        }
        Dim folderOutPlan = DeclaredActionPolicy.BuildInvocationSteps(folderOutAct, New DeclaredInvocationRequest With {.Inputs = {p1}, .OutputPath = outDir})
        If Not folderOutPlan.Ok OrElse Not folderOutPlan.Steps(0).SequenceEqual({"export", p1, "--out", outDir}) Then
            problems.Add("out-folder")
        End If

        ' 6. Output file collision never overwrites and never adds --overwrite.
        Dim fileOutAct As New DeclaredFileAction With {
            .Verb = "sheet",
            .Effect = DeclaredActionEffect.CreatesBeside,
            .Input = New DeclaredActionInput With {.OptionName = "in"},
            .OutputOption = "out",
            .OutputKind = "file"
        }
        Dim fileOutPlan = DeclaredActionPolicy.BuildInvocationSteps(fileOutAct, New DeclaredInvocationRequest With {.Inputs = {p1, p2}, .OutputPath = existingSheet})
        If Not fileOutPlan.Ok OrElse fileOutPlan.ResolvedOutputs.Count <> 1 OrElse
           String.Equals(fileOutPlan.ResolvedOutputs(0), existingSheet, StringComparison.OrdinalIgnoreCase) OrElse
           File.Exists(fileOutPlan.ResolvedOutputs(0)) OrElse
           Not File.Exists(existingSheet) OrElse
           fileOutPlan.Steps(0).Any(Function(a) String.Equals(a, "--overwrite", StringComparison.OrdinalIgnoreCase)) Then
            problems.Add("out-file-collision")
        End If

        ' 7. perItem with output file avoids inputs and existing a-out.jpg.
        Dim perOutAct As New DeclaredFileAction With {
            .Verb = "convert",
            .Effect = DeclaredActionEffect.CreatesBeside,
            .Input = New DeclaredActionInput With {.OptionName = "in", .PerItem = True},
            .OutputOption = "out",
            .OutputKind = "file"
        }
        Dim perOutPlan = DeclaredActionPolicy.BuildInvocationSteps(perOutAct, New DeclaredInvocationRequest With {.Inputs = {p1, p2}, .DestinationFolder = area})
        If Not perOutPlan.Ok OrElse perOutPlan.ResolvedOutputs.Count <> 2 OrElse
           String.Equals(perOutPlan.ResolvedOutputs(0), existingPerItem, StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(perOutPlan.ResolvedOutputs(0), p1, StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(perOutPlan.ResolvedOutputs(1), p2, StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(perOutPlan.ResolvedOutputs(0), perOutPlan.ResolvedOutputs(1), StringComparison.OrdinalIgnoreCase) Then
            problems.Add("per-item-out-collision")
        End If

        ' 8. AF.3 secret-free CLI rule.
        For Each badExtra As String() In New String()() {New String() {"--password"}, New String() {"--password=abc"}, New String() {"--secret"}, New String() {"--token=xyz"}}
            Dim badPlan = DeclaredActionPolicy.BuildInvocationSteps(posAct, New DeclaredInvocationRequest With {.Inputs = {p1}, .ExtraArgs = badExtra, .TempDir = tempDir})
            If badPlan.Ok OrElse badPlan.ErrorKey <> "decl.err.secretArg" OrElse badPlan.Steps.Count <> 0 OrElse badPlan.TempListFiles.Count <> 0 Then
                problems.Add("secret-extra:" & badExtra(0))
            End If
        Next
        Dim badOptAct As New DeclaredFileAction With {.Verb = "unlock", .Input = New DeclaredActionInput With {.OptionName = "password"}}
        Dim badOptPlan = DeclaredActionPolicy.BuildInvocationSteps(badOptAct, New DeclaredInvocationRequest With {.Inputs = {p1}})
        If badOptPlan.Ok OrElse badOptPlan.ErrorKey <> "decl.err.secretArg" OrElse badOptPlan.Steps.Count <> 0 Then
            problems.Add("secret-opt")
        End If
        Dim allowedPlan = DeclaredActionPolicy.BuildInvocationSteps(posAct, New DeclaredInvocationRequest With {.Inputs = {p1}, .ExtraArgs = {"--secret-file", p2, "--fdsec-password-env", "MY_PASS"}})
        If Not allowedPlan.Ok Then problems.Add("secret-allowed")

        Check("declared:invoker-arg-modes-and-output", problems.Count = 0,
              If(problems.Count = 0, "all modes and AF.3 ok", String.Join("; ", problems)))
    End Sub

    Private Sub CheckConfirmPromptHelper()
        Dim role As Func(Of String, Brush) = Function(name) Brushes.Black
        Dim owner As New FoundProgram With {
            .Program = New KnownProgram With {.Key = "synthtool", .Name = "Synth Tool", .IsDiscovered = True},
            .Probe = New ProbeResult With {.ProductName = "Synth Tool"}
        }
        Dim noneAct As New DeclaredFileAction With {.Verb = "read", .Title = "Read info", .Effect = DeclaredActionEffect.Reads, .Risk = "safe"}
        Dim stdAct As New DeclaredFileAction With {.Verb = "rewrite", .Title = "Rewrite file", .Effect = DeclaredActionEffect.ChangesInPlace, .Risk = "writes-user-data"}
        Dim delAct As New DeclaredFileAction With {.Verb = "purge", .Title = "Purge file", .Effect = DeclaredActionEffect.Deletes, .Risk = "writes-user-data"}
        Dim sendAct As New DeclaredFileAction With {.Verb = "share", .Title = "Share file", .Effect = DeclaredActionEffect.Sends, .Risk = "leaves-machine"}

        Dim problems As New List(Of String)()
        If DeclaredActionConfirmPrompt.Build(Nothing, noneAct, owner, {"a.txt"}, "en", role) IsNot Nothing Then
            problems.Add("none-built-window")
        End If

        For Each act In {stdAct, delAct, sendAct}
            Dim win = DeclaredActionConfirmPrompt.Build(Nothing, act, owner, {"C:\dir\a.txt"}, "en", role)
            If win Is Nothing Then
                problems.Add("null-win:" & act.Verb)
                Continue For
            End If
            Dim stack = TryCast(win.Content, StackPanel)
            If stack Is Nothing OrElse stack.Children.Count < 2 Then
                problems.Add("bad-content:" & act.Verb)
                Continue For
            End If
            Dim tb = stack.Children.OfType(Of TextBlock)().FirstOrDefault()
            Dim btnRow = stack.Children.OfType(Of StackPanel)().LastOrDefault()
            Dim btns = If(btnRow IsNot Nothing, btnRow.Children.OfType(Of Button)().ToList(), New List(Of Button)())
            If tb Is Nothing OrElse String.IsNullOrWhiteSpace(tb.Text) OrElse tb.Text.StartsWith("decl.", StringComparison.Ordinal) Then
                problems.Add("bad-text:" & act.Verb)
            End If
            Dim cancelBtn = btns.FirstOrDefault(Function(b) b.IsCancel)
            Dim yesBtn = btns.FirstOrDefault(Function(b) Not b.IsCancel)
            If cancelBtn Is Nothing OrElse Not cancelBtn.IsDefault OrElse yesBtn Is Nothing OrElse yesBtn.IsDefault Then
                problems.Add("bad-default:" & act.Verb)
            End If
        Next

        For Each lang In {"en", "ru", "uk", "de", "fr"}
            For Each act In {stdAct, delAct, sendAct}
                Dim lvl = DeclaredActionPolicy.ConfirmLevelOf(act)
                Dim btn = DeclaredActionConfirmPrompt.ConfirmButtonText(act, lvl, lang)
                Dim msgOne = DeclaredActionConfirmPrompt.FormatConfirmMessage(act, owner, {"a.txt"}, lang, lvl)
                Dim msgMany = DeclaredActionConfirmPrompt.FormatConfirmMessage(act, owner, {"a.txt", "b.txt"}, lang, lvl)
                If String.IsNullOrWhiteSpace(btn) OrElse btn.StartsWith("decl.", StringComparison.Ordinal) OrElse
                   String.IsNullOrWhiteSpace(msgOne) OrElse msgOne.StartsWith("decl.", StringComparison.Ordinal) OrElse
                   String.IsNullOrWhiteSpace(msgMany) OrElse msgMany.StartsWith("decl.", StringComparison.Ordinal) Then
                    problems.Add($"lang:{act.Verb}:{lang}")
                End If
            Next
        Next

        ' FILEDO-1619: the delete questions make the action the default; Esc still cancels.
        Dim delWin = ConfirmPrompt.Build(Nothing, "Delete", "Delete a.txt?", "Delete", "en", role, confirmIsDefault:=True)
        Dim delButtons = DirectCast(delWin.Content, StackPanel).Children.OfType(Of StackPanel)().Last().Children.OfType(Of Button)().ToList()
        If Not delButtons.Any(Function(b) b.IsDefault AndAlso Not b.IsCancel) OrElse
           Not delButtons.Any(Function(b) b.IsCancel AndAlso Not b.IsDefault) Then
            problems.Add("bad-default:delete")
        End If

        Check("declared:confirm-prompt-helper", problems.Count = 0,
              If(problems.Count = 0, "default-cancel and 5 langs ok", String.Join("; ", problems)))
    End Sub

    Private Sub CheckMenuPaletteAndExecution(root As String)
        Dim area = Path.Combine(root, "menu-palette")
        Dim leftDir = Path.Combine(area, "left")
        Dim rightDir = Path.Combine(area, "right")
        Directory.CreateDirectory(leftDir)
        Directory.CreateDirectory(rightDir)
        Dim synthExe = Path.Combine(area, "synthtool.cmd")
        File.WriteAllText(synthExe, "@echo off" & vbCrLf, New UTF8Encoding(False))
        Dim imgPath = Path.Combine(leftDir, "photo.jpg")
        Dim img2Path = Path.Combine(leftDir, "photo2.png")
        Dim txtPath = Path.Combine(leftDir, "notes.txt")
        Dim subDir = Path.Combine(leftDir, "sub")
        File.WriteAllText(imgPath, "img")
        File.WriteAllText(img2Path, "img2")
        File.WriteAllText(txtPath, "txt")
        Directory.CreateDirectory(subDir)

        Dim prevLang As Object = Nothing
        Dim hadLang = SharedPrefs.ValuesForTest.TryGetValue(SharedPrefs.LanguageValueName, prevLang)
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim store As New SettingsStore(Path.Combine(area, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        w.ProgramsInline = True
        w.CloseAnswerForTest = Function() "keep"
        Try
            Dim convertAct As New DeclaredFileAction With {
                .Verb = "convert-images",
                .Risk = "safe",
                .Forward = "never",
                .HasJsonArg = True,
                .Accepts = New DeclaredActionAccepts With {.Categories = New List(Of MediaCategory) From {MediaCategory.Image}, .HasCategoryFilter = True, .Items = DeclaredAcceptsItems.Files, .Min = 1},
                .Effect = DeclaredActionEffect.CreatesIn,
                .OutputOption = "out",
                .OutputKind = "folder",
                .Meaning = "action.convert",
                .Title = "Convert images",
                .Placement = New DeclaredActionPlacement With {.Kind = DeclaredActionPlacementKind.Selection, .Group = "img", .Order = 20}
            }
            Dim inspectAct As New DeclaredFileAction With {
                .Verb = "inspect-image",
                .Risk = "safe",
                .Forward = "never",
                .Accepts = New DeclaredActionAccepts With {.Categories = New List(Of MediaCategory) From {MediaCategory.Image}, .HasCategoryFilter = True, .Items = DeclaredAcceptsItems.File},
                .Effect = DeclaredActionEffect.Reads,
                .Meaning = "action.compare",
                .Title = "",
                .Placement = New DeclaredActionPlacement With {.Kind = DeclaredActionPlacementKind.File, .Group = "img", .Order = 10}
            }
            Dim tidyAct As New DeclaredFileAction With {
                .Verb = "tidy-folder",
                .Risk = "writes-user-data",
                .Forward = "never",
                .Accepts = New DeclaredActionAccepts With {.Items = DeclaredAcceptsItems.Folder},
                .Effect = DeclaredActionEffect.ChangesInPlace,
                .Title = "Tidy folder",
                .Placement = New DeclaredActionPlacement With {.Kind = DeclaredActionPlacementKind.Folder, .Group = "dir", .Order = 5}
            }
            Dim purgeAct As New DeclaredFileAction With {
                .Verb = "purge-temp",
                .Risk = "writes-user-data",
                .Forward = "always",
                .Accepts = New DeclaredActionAccepts With {.Items = DeclaredAcceptsItems.Files},
                .Effect = DeclaredActionEffect.Deletes,
                .Title = "Purge temp",
                .Placement = New DeclaredActionPlacement With {.Kind = DeclaredActionPlacementKind.Selection, .Group = "danger", .Order = 30}
            }
            Dim relocateAct As New DeclaredFileAction With {
                .Verb = "relocate",
                .Risk = "writes-user-data",
                .Forward = "always",
                .Accepts = New DeclaredActionAccepts With {.Items = DeclaredAcceptsItems.Files},
                .Effect = DeclaredActionEffect.Moves,
                .Title = "Relocate files",
                .Placement = New DeclaredActionPlacement With {.Kind = DeclaredActionPlacementKind.Selection, .Group = "move", .Order = 40}
            }
            Dim panelScanAct As New DeclaredFileAction With {
                .Verb = "panel-scan",
                .Risk = "safe",
                .Forward = "never",
                .Accepts = New DeclaredActionAccepts With {.Items = DeclaredAcceptsItems.Panel},
                .Effect = DeclaredActionEffect.Reads,
                .Meaning = "action.scan",
                .Title = "",
                .Placement = New DeclaredActionPlacement With {.Kind = DeclaredActionPlacementKind.Panel, .Group = "panel", .Order = 1}
            }

            Dim synthProbe As New ProbeResult With {.Answered = True, .ProductName = "Synth Tool", .CommandSet = "1.0"}
            synthProbe.DeclaredActions.AddRange({convertAct, inspectAct, tidyAct, purgeAct, relocateAct, panelScanAct})
            Dim synthKnown As New KnownProgram With {
                .Key = "reg.serzhyale.synthtool",
                .Name = "Synth Tool",
                .ProductIds = {"SerZhyAle.SynthTool"},
                .ExeNames = {"synthtool.cmd"},
                .UninstallPrefixes = Array.Empty(Of String)(),
                .DisplayNamePrefixes = Array.Empty(Of String)(),
                .PackageNames = Array.Empty(Of String)(),
                .FolderKeys = Array.Empty(Of String)(),
                .Functions = New Dictionary(Of String, String)(StringComparer.Ordinal),
                .FunctionSpecs = New List(Of ProgramFunctionSpec)(),
                .IsDiscovered = True
            }
            Dim synthFound As New FoundProgram With {
                .Program = synthKnown,
                .InUse = New ProgramCopy With {.Path = synthExe, .Source = CopySource.Record, .Callable = True},
                .Probe = synthProbe
            }
            synthFound.Copies.Add(synthFound.InUse)
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {synthFound}, Nothing)

            Dim itemImg1 = New PanelItem("photo.jpg", 10, DateTime.Now, False) With {.Marked = True}
            Dim itemImg2 = New PanelItem("photo2.png", 10, DateTime.Now, False) With {.Marked = True}
            Dim itemTxt = New PanelItem("notes.txt", 10, DateTime.Now, False) With {.Marked = True}
            Dim itemSub = New PanelItem("sub", 0, DateTime.Now, True) With {.Marked = True}

            Dim ctxOneImg = ActionContext.ForSelection(leftDir, {itemImg1}, itemImg1)
            ctxOneImg.Host = w.LeftHost
            ctxOneImg.OtherHost = w.RightHost
            Dim ctxTwoImgs = ActionContext.ForSelection(leftDir, {itemImg1, itemImg2}, itemImg1)
            ctxTwoImgs.Host = w.LeftHost
            ctxTwoImgs.OtherHost = w.RightHost
            Dim ctxFolder = ActionContext.ForSelection(leftDir, {itemSub}, itemSub)
            ctxFolder.Host = w.LeftHost
            ctxFolder.OtherHost = w.RightHost
            Dim ctxTxt = ActionContext.ForSelection(leftDir, {itemTxt}, itemTxt)
            ctxTxt.Host = w.LeftHost
            ctxTxt.OtherHost = w.RightHost

            Dim captionOk = DeclaredActionPolicy.ResolveCaption(convertAct, "en") = "Convert images" AndAlso
                            DeclaredActionPolicy.ResolveCaption(inspectAct, "en") = "Compare" AndAlso
                            DeclaredActionPolicy.ResolveCaption(inspectAct, "ru") = "Сравнить" AndAlso
                            DeclaredActionPolicy.ResolveCaption(New DeclaredFileAction With {.Verb = "my-verb"}, "en") = "My verb" AndAlso
                            {"en", "ru", "uk", "de", "fr"}.All(Function(l) DeclaredActionTexts.MeaningCaption("action.convert", l).Length > 0)

            Dim oneImgMenu = w.ProgramMenuItems(ctxOneImg)
            Dim twoImgMenu = w.ProgramMenuItems(ctxTwoImgs)
            Dim folderMenu = w.ProgramMenuItems(ctxFolder)
            Dim txtMenu = w.ProgramMenuItems(ctxTxt)

            Dim idPrefix = "decl.reg.serzhyale.synthtool."
            Dim oneIds = oneImgMenu.Select(Function(m) m.ActionId).ToList()
            Dim idxInspect = oneIds.IndexOf(idPrefix & "inspect-image")
            Dim idxConvert = oneIds.IndexOf(idPrefix & "convert-images")
            Dim purgeEntry = oneImgMenu.FirstOrDefault(Function(m) m.ActionId = idPrefix & "purge-temp")
            Dim orderAndFilterOk = captionOk AndAlso
                                   idxInspect >= 0 AndAlso idxConvert > idxInspect AndAlso
                                   Not oneIds.Contains(idPrefix & "tidy-folder") AndAlso
                                   oneIds.Contains(idPrefix & "panel-scan") AndAlso
                                   purgeEntry IsNot Nothing AndAlso purgeEntry.SeparatorBefore AndAlso
                                   Not twoImgMenu.Any(Function(m) m.ActionId = idPrefix & "inspect-image") AndAlso
                                   twoImgMenu.Any(Function(m) m.ActionId = idPrefix & "convert-images") AndAlso
                                   folderMenu.Any(Function(m) m.ActionId = idPrefix & "tidy-folder") AndAlso
                                   folderMenu.Any(Function(m) m.ActionId = idPrefix & "panel-scan") AndAlso
                                   Not folderMenu.Any(Function(m) m.ActionId = idPrefix & "convert-images") AndAlso
                                   Not txtMenu.Any(Function(m) m.ActionId = idPrefix & "convert-images") AndAlso
                                   txtMenu.Any(Function(m) m.ActionId = idPrefix & "purge-temp") AndAlso
                                   txtMenu.Any(Function(m) m.ActionId = idPrefix & "panel-scan")

            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, leftDir,
                New FolderReader.Result(leftDir, New List(Of PanelItem) From {PanelItem.Parent(), itemImg1}, 0, TimeSpan.Zero)), Nothing)
            w.RightHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, rightDir,
                New FolderReader.Result(rightDir, New List(Of PanelItem) From {PanelItem.Parent()}, 0, TimeSpan.Zero)), Nothing)
            Dim selMenu = w.BuildSelectionContextMenu(w.LeftHost, New Point(0, 0))
            Dim progHeader = CommanderText.T("cmd_menu_programs", "en")
            Dim progBranch = selMenu.Items.OfType(Of MenuItem)().FirstOrDefault(Function(mi) Equals(mi.Header, progHeader))
            Dim branchItems = If(progBranch IsNot Nothing, progBranch.Items.OfType(Of MenuItem)().ToList(), New List(Of MenuItem)())
            Dim branchHasSep = progBranch IsNot Nothing AndAlso progBranch.Items.OfType(Of Separator)().Any()
            Dim bIdxInspect = branchItems.FindIndex(Function(mi) Equals(mi.Tag, idPrefix & "inspect-image"))
            Dim bIdxConvert = branchItems.FindIndex(Function(mi) Equals(mi.Tag, idPrefix & "convert-images"))
            Dim branchIconsOk = bIdxInspect >= 0 AndAlso bIdxConvert > bIdxInspect AndAlso
                                branchItems(bIdxInspect).Icon IsNot Nothing AndAlso
                                branchItems(bIdxConvert).Icon IsNot Nothing AndAlso
                                branchHasSep

            Check("declared:menu-placement-order-and-icons", orderAndFilterOk AndAlso branchIconsOk,
                  $"caption={captionOk} order={orderAndFilterOk} icons={branchIconsOk} branchCount={branchItems.Count}")

            Dim imgRows = w.CommandListRows(ctxOneImg)
            Dim txtRows = w.CommandListRows(ctxTxt)
            Dim noStaticDecl = Not w.Actions.All.Any(Function(a) a.Id.StartsWith("decl.", StringComparison.Ordinal))
            Dim cmdListOk = noStaticDecl AndAlso
                            imgRows.Any(Function(r) r.Item1.Id = idPrefix & "convert-images" AndAlso r.Item2 = "Convert images (Synth Tool)") AndAlso
                            imgRows.Any(Function(r) r.Item1.Id = idPrefix & "inspect-image" AndAlso r.Item2 = "Compare (Synth Tool)") AndAlso
                            Not imgRows.Any(Function(r) r.Item1.Id = idPrefix & "tidy-folder") AndAlso
                            Not txtRows.Any(Function(r) r.Item1.Id = idPrefix & "convert-images") AndAlso
                            txtRows.Any(Function(r) r.Item1.Id = idPrefix & "purge-temp")
            Check("declared:command-list-runtime-no-orphans", cmdListOk,
                  $"noStatic={noStaticDecl} imgRows={imgRows.Count} txtRows={txtRows.Count}")

            Dim calls As New List(Of List(Of String))()
            Dim confirmLevels As New List(Of DeclaredConfirmLevel)()
            Dim confirmResult = True
            Dim outputAnswer = rightDir
            Dim outputPromptSeen = False
            Dim outputPromptFolder = False
            Dim refreshes As New List(Of Tuple(Of DeclaredRefreshTarget, Integer))()
            Dim refreshedHosts As New List(Of PanelHost)()
            Dim refusals As New List(Of Tuple(Of String, String, Boolean))()

            w.ProgramCallRunner = Function(exe, args, pj, pr, wd)
                                      calls.Add(args.ToList())
                                      Return New ProgramCallReply With {.ExitCode = 0}
                                  End Function
            w.DeclaredConfirmForTest = Function(fp, da, items, lvl)
                                           confirmLevels.Add(lvl)
                                           Return confirmResult
                                       End Function
            w.DeclaredOutputPromptForTest = Function(fp, da, isFolder, defPath)
                                                outputPromptSeen = True
                                                outputPromptFolder = isFolder
                                                Return outputAnswer
                                            End Function
            w.OnDeclaredRefreshForTest = Sub(tgt, hosts)
                                             refreshes.Add(Tuple.Create(tgt, hosts.Count))
                                             refreshedHosts.Clear()
                                             refreshedHosts.AddRange(hosts)
                                         End Sub
            w.OnSwitchRefusalForTest = Sub(fp, line, canOpen) refusals.Add(Tuple.Create(fp.Program.Key, line, canOpen))

            ' 1. reads/safe: no confirm, no refresh.
            Dim inspectRow = imgRows.First(Function(r) r.Item1.Id = idPrefix & "inspect-image").Item1
            w.RunAction(inspectRow, ctxOneImg)
            Dim inspectOk = confirmLevels.Count = 0 AndAlso calls.Count = 1 AndAlso
                            calls(0).SequenceEqual({"inspect-image", imgPath}) AndAlso
                            refreshes.Count = 1 AndAlso refreshes(0).Item1 = DeclaredRefreshTarget.None AndAlso refreshes(0).Item2 = 0

            ' 2. creates-in with folder output: cancel skips call; confirmed passes --out and refreshes RightHost.
            calls.Clear() : refreshes.Clear() : outputPromptSeen = False : outputAnswer = ""
            Dim convertRow = imgRows.First(Function(r) r.Item1.Id = idPrefix & "convert-images").Item1
            w.RunAction(convertRow, ctxOneImg)
            Dim convertCancelOk = outputPromptSeen AndAlso outputPromptFolder AndAlso calls.Count = 0

            outputPromptSeen = False : outputAnswer = rightDir
            w.RunAction(convertRow, ctxOneImg)
            Dim convertRunOk = outputPromptSeen AndAlso outputPromptFolder AndAlso confirmLevels.Count = 0 AndAlso
                               calls.Count = 1 AndAlso calls(0).SequenceEqual({"convert-images", imgPath, "--out", rightDir}) AndAlso
                               refreshes.Count = 1 AndAlso refreshes(0).Item1 = DeclaredRefreshTarget.OutputFolder AndAlso
                               refreshedHosts.Any(Function(h) h Is w.RightHost)

            ' 3. deletes: strong confirm; cancel skips call; approve runs and refreshes SourcePanel.
            calls.Clear() : refreshes.Clear() : confirmLevels.Clear() : confirmResult = False
            Dim purgeRow = imgRows.First(Function(r) r.Item1.Id = idPrefix & "purge-temp").Item1
            w.RunAction(purgeRow, ctxOneImg)
            Dim purgeCancelOk = confirmLevels.SequenceEqual({DeclaredConfirmLevel.Strong}) AndAlso calls.Count = 0
            confirmResult = True
            w.RunAction(purgeRow, ctxOneImg)
            Dim purgeRunOk = confirmLevels.Count = 2 AndAlso calls.Count = 1 AndAlso
                             refreshes.Count = 1 AndAlso refreshes(0).Item1 = DeclaredRefreshTarget.SourcePanel AndAlso
                             refreshedHosts.Any(Function(h) h Is w.LeftHost)

            ' 4. moves + SwitchOff refusal: names program and rule 13 setting, no refresh; success refreshes BothPanels.
            calls.Clear() : refreshes.Clear() : confirmLevels.Clear() : refusals.Clear()
            w.ProgramCallRunner = Function(exe, args, pj, pr, wd)
                                      calls.Add(args.ToList())
                                      Return ProgramFunctions.ClassifyReply(12, "{""status"":""refused"",""exitCode"":12,""reason"":""switch-off"",""message"":""off""}", "")
                                  End Function
            Dim relocateRow = imgRows.First(Function(r) r.Item1.Id = idPrefix & "relocate").Item1
            w.RunAction(relocateRow, ctxOneImg)
            Dim expectedSetting = DeclaredActionPolicy.Rule13SettingName(synthFound, "en")
            Dim switchRefusalOk = refusals.Count = 1 AndAlso
                                  refusals(0).Item1 = synthKnown.Key AndAlso
                                  refusals(0).Item2.Contains("Synth Tool", StringComparison.Ordinal) AndAlso
                                  refusals(0).Item2.Contains(expectedSetting, StringComparison.Ordinal) AndAlso
                                  refreshes.Count = 0
            refusals.Clear() : calls.Clear()
            w.ProgramCallRunner = Function(exe, args, pj, pr, wd)
                                      calls.Add(args.ToList())
                                      Return New ProgramCallReply With {.ExitCode = 0}
                                  End Function
            w.RunAction(relocateRow, ctxOneImg)
            Dim relocateRunOk = refreshes.Count = 1 AndAlso refreshes(0).Item1 = DeclaredRefreshTarget.BothPanels AndAlso
                                refreshedHosts.Any(Function(h) h Is w.LeftHost) AndAlso
                                refreshedHosts.Any(Function(h) h Is w.RightHost)

            ' 5. changes-in-place: standard confirm and SourcePanel refresh.
            calls.Clear() : refreshes.Clear() : confirmLevels.Clear()
            Dim tidyEntry = folderMenu.First(Function(m) m.ActionId = idPrefix & "tidy-folder")
            tidyEntry.Run.Invoke()
            Dim tidyOk = confirmLevels.SequenceEqual({DeclaredConfirmLevel.Standard}) AndAlso calls.Count = 1 AndAlso
                         refreshes.Count = 1 AndAlso refreshes(0).Item1 = DeclaredRefreshTarget.SourcePanel

            Check("declared:execution-confirm-output-refusal-refresh",
                  inspectOk AndAlso convertCancelOk AndAlso convertRunOk AndAlso purgeCancelOk AndAlso purgeRunOk AndAlso switchRefusalOk AndAlso relocateRunOk AndAlso tidyOk,
                  $"inspect={inspectOk} convCancel={convertCancelOk} convRun={convertRunOk} purgeCancel={purgeCancelOk} purgeRun={purgeRunOk} switchOff={switchRefusalOk} move={relocateRunOk} tidy={tidyOk}")
        Finally
            w.Close()
            If hadLang Then
                SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = prevLang
            Else
                SharedPrefs.ValuesForTest.Remove(SharedPrefs.LanguageValueName)
            End If
        End Try
    End Sub

    ' FILEDO-1547: progress.events routing through StartProgramJob with PassEventsFlag=True, AF.1 non-queueable
    ' enforcement, live progress reading, SwitchOff refusal, derived panel refresh, and temp list cleanup.
    Private Sub CheckProgressEventsJobsAndAf1(root As String)
        Dim area = Path.Combine(root, "progress-jobs")
        Dim leftDir = Path.Combine(area, "left")
        Dim rightDir = Path.Combine(area, "right")
        Directory.CreateDirectory(leftDir)
        Directory.CreateDirectory(rightDir)
        Dim synthExe = Path.Combine(area, "synthtool.cmd")
        File.WriteAllText(synthExe, "@echo off" & vbCrLf, New UTF8Encoding(False))
        Dim img1 = Path.Combine(leftDir, "a.jpg")
        Dim img2 = Path.Combine(leftDir, "b.jpg")
        File.WriteAllText(img1, "a")
        File.WriteAllText(img2, "b")

        ' 1. ExternalRequestLine defaults passEvents=false and serializes passEvents=true when enabled.
        Dim defaultPayload As New ProgramJobPayload With {.ProgramKey = "fms", .Executable = synthExe, .Verb = "convert"}
        defaultPayload.Steps.Add(New List(Of String) From {"convert", img1})
        Dim defaultJson = PipeJobSink.ExternalRequestLine(New JobRequest With {.External = defaultPayload})
        Dim evPayload As New ProgramJobPayload With {.ProgramKey = "reg.serzhyale.synthtool", .Executable = synthExe, .Verb = "convert", .PassEventsFlag = True}
        evPayload.Steps.Add(New List(Of String) From {"convert", img1})
        Dim evJson = PipeJobSink.ExternalRequestLine(New JobRequest With {.External = evPayload})
        Dim wireOk = defaultJson.Contains("""passEvents"":false") AndAlso evJson.Contains("""passEvents"":true")
        Check("declared:wire-pass-events-default-and-true", wireOk, $"defaultFalse={defaultJson.Contains("""passEvents"":false")} trueSet={evJson.Contains("""passEvents"":true")}")

        Dim prevLang As Object = Nothing
        Dim hadLang = SharedPrefs.ValuesForTest.TryGetValue(SharedPrefs.LanguageValueName, prevLang)
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim store As New SettingsStore(Path.Combine(area, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Dim sink As New RecordingSink() With {.Folder = Path.Combine(area, "events")}
        Directory.CreateDirectory(sink.Folder)
        w.JobSink = sink
        w.Runs = New RunStore(Path.Combine(area, "runs"))
        w.ProgramsInline = True
        w.CloseAnswerForTest = Function() "keep"
        Try
            Dim streamConvertAct As New DeclaredFileAction With {
                .Verb = "stream-convert",
                .Risk = "writes-user-data",
                .Forward = "always",
                .ColdStart = "oneshot",
                .HasJsonArg = True,
                .HasResultArg = True,
                .ProgressEvents = True,
                .Accepts = New DeclaredActionAccepts With {.Categories = New List(Of MediaCategory) From {MediaCategory.Image}, .HasCategoryFilter = True, .Items = DeclaredAcceptsItems.Files, .Min = 1},
                .Input = New DeclaredActionInput With {.ListFileOption = "list"},
                .Effect = DeclaredActionEffect.CreatesIn,
                .OutputOption = "out",
                .OutputKind = "folder",
                .Title = "Stream convert",
                .Placement = New DeclaredActionPlacement With {.Kind = DeclaredActionPlacementKind.Selection, .Group = "jobs", .Order = 1}
            }
            Dim interactiveStreamAct As New DeclaredFileAction With {
                .Verb = "interactive-pick",
                .Risk = "writes-user-data",
                .ColdStart = "oneshot",
                .Interactive = True,
                .ProgressEvents = True,
                .Accepts = New DeclaredActionAccepts With {.Items = DeclaredAcceptsItems.Files, .Min = 1},
                .Effect = DeclaredActionEffect.Reads,
                .Title = "Interactive pick"
            }
            Dim focusedStreamAct As New DeclaredFileAction With {
                .Verb = "focused-send",
                .Risk = "writes-user-data",
                .ColdStart = "oneshot",
                .Target = "focused-window",
                .ProgressEvents = True,
                .Accepts = New DeclaredActionAccepts With {.Items = DeclaredAcceptsItems.Files, .Min = 1},
                .Effect = DeclaredActionEffect.Reads,
                .Title = "Focused send"
            }
            Dim refuseStreamAct As New DeclaredFileAction With {
                .Verb = "live-batch",
                .Risk = "writes-user-data",
                .ColdStart = "refuse",
                .ProgressEvents = True,
                .Accepts = New DeclaredActionAccepts With {.Items = DeclaredAcceptsItems.Files, .Min = 1},
                .Effect = DeclaredActionEffect.CreatesBeside,
                .Title = "Live batch"
            }

            Dim synthProbe As New ProbeResult With {.Answered = True, .ProductName = "Synth Tool", .CommandSet = "2.0"}
            synthProbe.DeclaredActions.AddRange({streamConvertAct, interactiveStreamAct, focusedStreamAct, refuseStreamAct})
            Dim synthKnown As New KnownProgram With {
                .Key = "reg.serzhyale.synthtool",
                .Name = "Synth Tool",
                .ProductIds = {"SerZhyAle.SynthTool"},
                .ExeNames = {"synthtool.cmd"},
                .UninstallPrefixes = Array.Empty(Of String)(),
                .DisplayNamePrefixes = Array.Empty(Of String)(),
                .PackageNames = Array.Empty(Of String)(),
                .FolderKeys = Array.Empty(Of String)(),
                .Functions = New Dictionary(Of String, String)(StringComparer.Ordinal),
                .FunctionSpecs = New List(Of ProgramFunctionSpec)(),
                .IsDiscovered = True
            }
            Dim synthFound As New FoundProgram With {
                .Program = synthKnown,
                .InUse = New ProgramCopy With {.Path = synthExe, .Source = CopySource.Record, .Callable = True, .Running = False},
                .Probe = synthProbe
            }
            synthFound.Copies.Add(synthFound.InUse)
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {synthFound}, Nothing)

            Dim item1 = New PanelItem("a.jpg", 10, DateTime.Now, False) With {.Marked = True}
            Dim item2 = New PanelItem("b.jpg", 10, DateTime.Now, False) With {.Marked = True}
            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, leftDir,
                New FolderReader.Result(leftDir, New List(Of PanelItem) From {PanelItem.Parent(), item1, item2}, 0, TimeSpan.Zero)), Nothing)
            w.RightHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, rightDir,
                New FolderReader.Result(rightDir, New List(Of PanelItem) From {PanelItem.Parent()}, 0, TimeSpan.Zero)), Nothing)

            Dim ctx = ActionContext.ForSelection(leftDir, {item1, item2}, item1)
            ctx.Host = w.LeftHost
            ctx.OtherHost = w.RightHost

            Dim isRunning = False
            w.ProgramRunningProbeForTest = Function(fp) isRunning

            ' 2. CommandListRows reflects AF.1 queueability dynamically without adding static Actions.All orphans.
            Dim prefix = "decl.reg.serzhyale.synthtool."
            Dim rowsStopped = w.CommandListRows(ctx).Select(Function(r) r.Item1).ToList()
            Dim streamMain = rowsStopped.FirstOrDefault(Function(a) a.Id = prefix & "stream-convert")
            Dim interMain = rowsStopped.FirstOrDefault(Function(a) a.Id = prefix & "interactive-pick")
            Dim focusMain = rowsStopped.FirstOrDefault(Function(a) a.Id = prefix & "focused-send")
            Dim refuseMain = rowsStopped.FirstOrDefault(Function(a) a.Id = prefix & "live-batch")

            isRunning = True
            Dim rowsRunning = w.CommandListRows(ctx).Select(Function(r) r.Item1).ToList()
            Dim refuseMainRunning = rowsRunning.FirstOrDefault(Function(a) a.Id = prefix & "live-batch")
            isRunning = False

            Dim noStaticDecl = Not w.Actions.All.Any(Function(a) a.Id.StartsWith("decl.", StringComparison.Ordinal))
            Dim paletteAf1Ok = noStaticDecl AndAlso
                               streamMain IsNot Nothing AndAlso streamMain.CanRunAsJob AndAlso
                               rowsStopped.Any(Function(a) a.Id = prefix & "stream-convert.background" AndAlso a.CanRunAsJob) AndAlso
                               rowsStopped.Any(Function(a) a.Id = prefix & "stream-convert.queue" AndAlso a.CanRunAsJob) AndAlso
                               interMain IsNot Nothing AndAlso Not interMain.CanRunAsJob AndAlso
                               Not rowsStopped.Any(Function(a) a.Id = prefix & "interactive-pick.background" OrElse a.Id = prefix & "interactive-pick.queue") AndAlso
                               focusMain IsNot Nothing AndAlso Not focusMain.CanRunAsJob AndAlso
                               Not rowsStopped.Any(Function(a) a.Id = prefix & "focused-send.background" OrElse a.Id = prefix & "focused-send.queue") AndAlso
                               refuseMain IsNot Nothing AndAlso Not refuseMain.CanRunAsJob AndAlso
                               Not rowsStopped.Any(Function(a) a.Id = prefix & "live-batch.background" OrElse a.Id = prefix & "live-batch.queue") AndAlso
                               refuseMainRunning IsNot Nothing AndAlso refuseMainRunning.CanRunAsJob AndAlso
                               rowsRunning.Any(Function(a) a.Id = prefix & "live-batch.background" AndAlso a.CanRunAsJob)
            Check("declared:af1-command-list-queueability", paletteAf1Ok, $"noStatic={noStaticDecl} runningBg={rowsRunning.Any(Function(a) a.Id = prefix & "live-batch.background")}")

            ' 3. Routing through StartProgramJob (Start/Background/Queue), live progress read, refresh, switch-off, stopped & cleanup.
            Dim refreshes As New List(Of Tuple(Of DeclaredRefreshTarget, List(Of PanelHost)))()
            Dim refusals As New List(Of Tuple(Of String, String, Boolean))()
            Dim directCalls = 0
            w.DeclaredConfirmForTest = Function(fp, da, items, lvl) True
            w.DeclaredOutputPromptForTest = Function(fp, da, isFolder, defPath) rightDir
            w.OnDeclaredRefreshForTest = Sub(tgt, hosts) refreshes.Add(Tuple.Create(tgt, hosts.ToList()))
            w.OnSwitchRefusalForTest = Sub(fp, line, canOpen) refusals.Add(Tuple.Create(fp.Program.Key, line, canOpen))
            w.ProgramCallRunner = Function(exe, args, pj, pr, wd)
                                      directCalls += 1
                                      Return New ProgramCallReply With {.ExitCode = 0}
                                  End Function

            ' Start -> job host with PassEventsFlag=True; listFile stays alive until completion.
            w.RunDeclaredFileAction(synthFound, streamConvertAct, ctx, JobChoice.Now_())
            Dim req1 = sink.Requests.LastOrDefault()
            Dim listIdx1 = If(req1?.External IsNot Nothing, req1.External.Steps(0).IndexOf("--list"), -1)
            Dim listFile1 = If(listIdx1 >= 0 AndAlso listIdx1 + 1 < req1.External.Steps(0).Count, req1.External.Steps(0)(listIdx1 + 1), "")
            Dim listAliveBeforeDone = listFile1.Length > 0 AndAlso File.Exists(listFile1)
            Dim evPath1 = Path.Combine(sink.Folder, "t" & sink.Requests.Count.ToString(CultureInfo.InvariantCulture) & ".jsonl")
            File.WriteAllText(evPath1,
                "{""schemaVersion"":1,""kind"":""progress"",""data"":{""doneItems"":1,""totalItems"":2,""secondsLeft"":4}}" & vbLf,
                New UTF8Encoding(False))
            Dim sj1 As New StripJob With {.EventsPath = evPath1}
            JobFeed.ReadEvents(sj1)
            Dim progressReadOk = sj1.Percent = 50 AndAlso sj1.SecondsLeft = 4
            File.AppendAllText(evPath1, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Done""}}" & vbLf, New UTF8Encoding(False))
            w.PollJobs()
            Dim doneOk = req1?.External IsNot Nothing AndAlso req1.External.PassEventsFlag AndAlso req1.Place = JobPlace.Start AndAlso
                         listAliveBeforeDone AndAlso Not File.Exists(listFile1) AndAlso progressReadOk AndAlso
                         refreshes.Count = 1 AndAlso refreshes(0).Item1 = DeclaredRefreshTarget.OutputFolder AndAlso
                         refreshes(0).Item2.Any(Function(h) h Is w.RightHost)

            ' Background -> switch-off refusal, no refresh, listFile cleaned.
            refreshes.Clear() : refusals.Clear()
            w.RunDeclaredFileAction(synthFound, streamConvertAct, ctx, New JobChoice With {.Place = JobPlace.Background})
            Dim req2 = sink.Requests.LastOrDefault()
            Dim listIdx2 = If(req2?.External IsNot Nothing, req2.External.Steps(0).IndexOf("--list"), -1)
            Dim listFile2 = If(listIdx2 >= 0 AndAlso listIdx2 + 1 < req2.External.Steps(0).Count, req2.External.Steps(0)(listIdx2 + 1), "")
            Dim evPath2 = Path.Combine(sink.Folder, "t" & sink.Requests.Count.ToString(CultureInfo.InvariantCulture) & ".jsonl")
            File.WriteAllText(evPath2,
                "{""schemaVersion"":1,""kind"":""finding"",""data"":{""severity"":""error"",""message"":""off"",""details"":{""reason"":""switch-off""}}}" & vbLf &
                "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Not proven"",""reason"":""switch-off""}}" & vbLf,
                New UTF8Encoding(False))
            w.PollJobs()
            Dim swOffOk = req2?.External IsNot Nothing AndAlso req2.External.PassEventsFlag AndAlso req2.Place = JobPlace.Background AndAlso
                          refusals.Count = 1 AndAlso refusals(0).Item1 = synthKnown.Key AndAlso
                          refreshes.Count = 0 AndAlso listFile2.Length > 0 AndAlso Not File.Exists(listFile2)

            ' Queue -> Stopped outcome refreshes derived panel and cleans listFile.
            refreshes.Clear() : refusals.Clear()
            w.RunDeclaredFileAction(synthFound, streamConvertAct, ctx, New JobChoice With {.Place = JobPlace.Queue, .QueueName = "Media"})
            Dim req3 = sink.Requests.LastOrDefault()
            Dim listIdx3 = If(req3?.External IsNot Nothing, req3.External.Steps(0).IndexOf("--list"), -1)
            Dim listFile3 = If(listIdx3 >= 0 AndAlso listIdx3 + 1 < req3.External.Steps(0).Count, req3.External.Steps(0)(listIdx3 + 1), "")
            Dim evPath3 = Path.Combine(sink.Folder, "t" & sink.Requests.Count.ToString(CultureInfo.InvariantCulture) & ".jsonl")
            File.WriteAllText(evPath3, "{""schemaVersion"":1,""kind"":""result"",""data"":{""verdict"":""Stopped"",""reason"":""stopped""}}" & vbLf, New UTF8Encoding(False))
            w.PollJobs()
            Dim queueStopOk = req3?.External IsNot Nothing AndAlso req3.External.PassEventsFlag AndAlso
                              req3.Place = JobPlace.Queue AndAlso req3.QueueName = "Media" AndAlso
                              refreshes.Count = 1 AndAlso refreshes(0).Item1 = DeclaredRefreshTarget.OutputFolder AndAlso
                              listFile3.Length > 0 AndAlso Not File.Exists(listFile3)

            Check("declared:progress-job-routing-and-lifecycle", doneOk AndAlso swOffOk AndAlso queueStopOk,
                  $"done={doneOk} swOff={swOffOk} queueStop={queueStopOk} prog={progressReadOk}")

            ' 4. AF.1 blocks Background/Queue for non-queueable actions even when progress.events=true;
            '    Start on non-queueable runs directly without queueing through JobSink.
            Dim beforeReqs = sink.Requests.Count
            directCalls = 0
            w.RunDeclaredFileAction(synthFound, interactiveStreamAct, ctx, New JobChoice With {.Place = JobPlace.Background})
            w.RunDeclaredFileAction(synthFound, interactiveStreamAct, ctx, New JobChoice With {.Place = JobPlace.Queue, .QueueName = "Q"})
            w.RunDeclaredFileAction(synthFound, focusedStreamAct, ctx, New JobChoice With {.Place = JobPlace.Background})
            w.RunDeclaredFileAction(synthFound, focusedStreamAct, ctx, New JobChoice With {.Place = JobPlace.Queue, .QueueName = "Q"})
            w.RunDeclaredFileAction(synthFound, refuseStreamAct, ctx, New JobChoice With {.Place = JobPlace.Background})
            w.RunDeclaredFileAction(synthFound, refuseStreamAct, ctx, New JobChoice With {.Place = JobPlace.Queue, .QueueName = "Q"})
            Dim blockedAll = sink.Requests.Count = beforeReqs AndAlso directCalls = 0
            w.RunDeclaredFileAction(synthFound, interactiveStreamAct, ctx, JobChoice.Now_())
            Dim directStartOk = sink.Requests.Count = beforeReqs AndAlso directCalls = 1
            Check("declared:af1-blocks-background-and-queue", blockedAll AndAlso directStartOk,
                  $"blocked={blockedAll} directStart={directStartOk} reqDelta={sink.Requests.Count - beforeReqs} calls={directCalls}")
        Finally
            w.Close()
            If hadLang Then
                SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = prevLang
            Else
                SharedPrefs.ValuesForTest.Remove(SharedPrefs.LanguageValueName)
            End If
        End Try
    End Sub

    ' FILEDO-1548: end-to-end acceptance tests for (1) synthetic HKCU program declaring fileAction
    ' in menus + Ctrl+Shift+P, (2) known program self-declaring M3 verbs with zero duplicates and
    ' malformed-entry/primary-verb resilience, (3) older version of the same known program working
    ' via M3 fallback, and (4) twin deduplication across M3 and self-declared actions.
    Private Sub CheckM3RetirementFallbackAndTwins(root As String)
        Dim area = Path.Combine(root, "m3-retire")
        Dim leftDir = Path.Combine(area, "left")
        Dim rightDir = Path.Combine(area, "right")
        Dim synthDir = Path.Combine(area, "synth")
        Dim fmsDir = Path.Combine(area, "fms")
        Dim cyrDir = Path.Combine(area, "cyr")
        Directory.CreateDirectory(leftDir)
        Directory.CreateDirectory(rightDir)
        Directory.CreateDirectory(synthDir)
        Directory.CreateDirectory(fmsDir)
        Directory.CreateDirectory(cyrDir)

        Dim img1 = Path.Combine(leftDir, "a.jpg")
        Dim img2 = Path.Combine(leftDir, "b.png")
        File.WriteAllText(img1, "a")
        File.WriteAllText(img2, "b")

        Dim synthCmd = Path.Combine(synthDir, "newtool.cmd")
        Dim synthEn = Path.Combine(synthDir, "newtool-en.json")
        Dim synthUk = Path.Combine(synthDir, "newtool-uk.json")
        Dim makeSynthJson = Function(title As String) As String
                                Return "{""schemaVersion"":1,""product"":""New Tool"",""cliVersion"":""1.0"",""commands"":[" &
                                       "{""name"":""convert"",""risk"":""writes-user-data"",""forward"":""never"",""coldStart"":""oneshot""," &
                                       """args"":[{""name"":""json""},{""name"":""result""}]," &
                                       """fileAction"":{""accepts"":{""categories"":[""image""],""items"":""files"",""min"":1}," &
                                       """effect"":""creates-in"",""output"":{""option"":""out"",""kind"":""folder""}," &
                                       """progress"":{""events"":true},""title"":""" & title & """," &
                                       """placement"":{""where"":""selection"",""group"":""convert"",""order"":10}}}]}"
                            End Function
        File.WriteAllText(synthEn, makeSynthJson("Convert photos"), New UTF8Encoding(False))
        File.WriteAllText(synthUk, makeSynthJson("Конвертувати фото"), New UTF8Encoding(False))
        File.WriteAllText(synthCmd,
            "@echo off" & vbCrLf &
            "if ""%1 %2 %3 %4""==""commands --lang uk --json"" (" & vbCrLf &
            "  type """ & synthUk & """" & vbCrLf &
            "  exit /b 0" & vbCrLf &
            ")" & vbCrLf &
            "if ""%1 %2""==""commands --json"" (" & vbCrLf &
            "  type """ & synthEn & """" & vbCrLf &
            "  exit /b 0" & vbCrLf &
            ")" & vbCrLf &
            "exit /b 10" & vbCrLf, New UTF8Encoding(False))

        Dim fmsExe = Path.Combine(fmsDir, "FastMediaSorter_LITE.exe")
        Dim cyrExe = Path.Combine(cyrDir, "CyrFlip.exe")
        File.WriteAllBytes(fmsExe, Array.Empty(Of Byte)())
        File.WriteAllBytes(cyrExe, Array.Empty(Of Byte)())

        Dim regRoot = "Software\FileDO\SelfTest\M3Retire_" & Guid.NewGuid().ToString("N")
        Dim prevLang As Object = Nothing
        Dim hadLang = SharedPrefs.ValuesForTest.TryGetValue(SharedPrefs.LanguageValueName, prevLang)
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Dim store As New SettingsStore(Path.Combine(area, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        w.ProgramsInline = True
        w.CloseAnswerForTest = Function() "keep"
        Try
            Using baseKey = Registry.CurrentUser.CreateSubKey(regRoot)
                Using k = baseKey.CreateSubKey("SerZhyAle.NewTool")
                    k.SetValue("Exe", synthCmd)
                    k.SetValue("Version", "1.0.0")
                End Using
            End Using

            Dim sources As New RealRegistryOnlySources() With {.ProgramsRegistryPath = regRoot}
            Dim finder As New ProgramFinder(sources) With {.Language = "uk", .ProbeMs = 5000}
            Dim discovered = finder.FindAll().FirstOrDefault(Function(f) f.Program.IsDiscovered AndAlso f.Program.ProductIds.Contains("SerZhyAle.NewTool"))

            Dim item1 = New PanelItem("a.jpg", 10, DateTime.Now, False) With {.Marked = True}
            Dim item2 = New PanelItem("b.png", 10, DateTime.Now, False) With {.Marked = True}
            w.LeftHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, leftDir,
                New FolderReader.Result(leftDir, New List(Of PanelItem) From {PanelItem.Parent(), item1, item2}, 0, TimeSpan.Zero)), Nothing)
            w.RightHost.View.Apply(New TimedReadResult(ReadOutcome.Shown, rightDir,
                New FolderReader.Result(rightDir, New List(Of PanelItem) From {PanelItem.Parent()}, 0, TimeSpan.Zero)), Nothing)
            Dim twoPhotos = ActionContext.ForSelection(leftDir, {item1, item2}, item1)
            twoPhotos.Host = w.LeftHost
            twoPhotos.OtherHost = w.RightHost

            ' 1. Synthetic new program discovered via HKCU appears in menu, BuildSelectionContextMenu and Ctrl+Shift+P.
            Dim synthList As New List(Of FoundProgram)()
            If discovered IsNot Nothing Then synthList.Add(discovered)
            w.ApplyFoundPrograms(synthList, Nothing)
            Dim synthMenu = w.ProgramMenuItems(twoPhotos)
            Dim synthCtxMenu = w.BuildSelectionContextMenu(w.LeftHost, New Point(0, 0))
            Dim progHeader = CommanderText.T("cmd_menu_programs", "en")
            Dim synthBranch = synthCtxMenu.Items.OfType(Of MenuItem)().FirstOrDefault(Function(mi) Equals(mi.Header, progHeader))
            Dim synthCmdRows = w.CommandListRows(twoPhotos)
            Dim synthActionId = "decl.reg.serzhyale.newtool.convert"
            Dim synthOk = discovered IsNot Nothing AndAlso discovered.Installed AndAlso
                          discovered.Probe.Language = "uk" AndAlso
                          synthMenu.Any(Function(m) m.ActionId = synthActionId AndAlso m.Text = "Конвертувати фото") AndAlso
                          synthBranch IsNot Nothing AndAlso
                          synthBranch.Items.OfType(Of MenuItem)().Any(Function(mi) Equals(mi.Tag, synthActionId)) AndAlso
                          synthCmdRows.Any(Function(r) r.Item1.Id = synthActionId) AndAlso
                          synthCmdRows.Any(Function(r) r.Item1.Id = synthActionId & ".background") AndAlso
                          synthCmdRows.Any(Function(r) r.Item1.Id = synthActionId & ".queue") AndAlso
                          Not w.Actions.All.Any(Function(a) a.Id.StartsWith("decl.", StringComparison.Ordinal))
            Check("declared:m3-synth-program-e2e", synthOk,
                  $"discovered={discovered IsNot Nothing} menu={synthMenu.Count} rows={synthCmdRows.Count}")

            ' 2. Known program (fms) self-declares M3 verbs -> zero duplicates, malformed stays M3, open does not retire slideshow.
            Dim fmsKnown = ProgramFinder.Known().First(Function(k) k.Key = "fms")
            Dim cyrKnown = ProgramFinder.Known().First(Function(k) k.Key = "cyrflip")

            Dim fmsDeclaredJson =
                "{""schemaVersion"":1,""exe"":""FastMediaSorter_LITE.exe"",""cliVersion"":""2.0"",""commands"":[" &
                "{""name"":""open"",""risk"":""safe"",""fileAction"":{""accepts"":{""categories"":[""image"",""video""],""items"":""file""},""effect"":""reads"",""title"":""Open in FMS""}}," &
                "{""name"":""slideshow start"",""risk"":""safe""}," &
                "{""name"":""picture resize"",""forward"":""never"",""risk"":""writes-user-data"",""fileAction"":{""accepts"":{""categories"":[""image""],""items"":""files"",""min"":1},""effect"":""creates-in"",""output"":{""option"":""out"",""kind"":""folder""},""title"":""Resize pictures""}}," &
                "{""name"":""picture sheet"",""forward"":""never"",""risk"":""writes-user-data"",""fileAction"":{""accepts"":{""categories"":[""image""],""items"":""files"",""min"":2},""effect"":""creates-beside"",""title"":""Contact sheet""}}," &
                "{""name"":""picture compare"",""forward"":""never"",""risk"":""reads-user-data"",""fileAction"":{""accepts"":{""categories"":[""image""],""items"":""files"",""min"":2,""max"":2},""effect"":""reads"",""title"":""Compare pictures""}}," &
                "{""name"":""picture info"",""forward"":""never"",""risk"":""reads-user-data"",""fileAction"":{""effect"":""reads"",""title"":""Bad no accepts""}}" &
                "]}"
            Dim fmsDeclaredProbe As New ProbeResult()
            ProgramFinder.ReadManifest(fmsDeclaredJson, fmsDeclaredProbe)
            Dim foundFmsDeclared As New FoundProgram With {
                .Program = fmsKnown,
                .InUse = New ProgramCopy With {.Path = fmsExe, .Source = CopySource.PathDir, .Callable = True},
                .Probe = fmsDeclaredProbe}
            foundFmsDeclared.Copies.Add(foundFmsDeclared.InUse)

            w.ApplyFoundPrograms(New List(Of FoundProgram) From {foundFmsDeclared}, Nothing)
            w.BuildMenus()

            Dim retireFlagsOk = foundFmsDeclared.IsRetiredByDeclaredAction("prog.fms.open") AndAlso
                                Not foundFmsDeclared.IsRetiredByDeclaredAction("prog.fms.slideshow") AndAlso
                                foundFmsDeclared.IsRetiredByDeclaredAction("prog.fms.resize") AndAlso
                                foundFmsDeclared.IsRetiredByDeclaredAction("prog.fms.sheet") AndAlso
                                foundFmsDeclared.IsRetiredByDeclaredAction("prog.fms.compare") AndAlso
                                Not foundFmsDeclared.IsRetiredByDeclaredAction("prog.fms.info")

            Dim menuDecl = w.ProgramMenuItems(twoPhotos).Select(Function(m) m.ActionId).ToList()
            Dim cmdDecl = w.CommandListRows(twoPhotos).Select(Function(r) r.Item1.Id).ToList()
            Dim noDupOk = menuDecl.Contains("decl.fms.picture-resize") AndAlso
                          menuDecl.Contains("decl.fms.picture-sheet") AndAlso
                          menuDecl.Contains("decl.fms.picture-compare") AndAlso
                          menuDecl.Contains("prog.fms.info") AndAlso
                          Not menuDecl.Contains("prog.fms.resize") AndAlso
                          Not menuDecl.Contains("prog.fms.sheet") AndAlso
                          Not menuDecl.Contains("prog.fms.compare") AndAlso
                          cmdDecl.Contains("decl.fms.picture-resize") AndAlso
                          cmdDecl.Contains("decl.fms.picture-sheet") AndAlso
                          cmdDecl.Contains("decl.fms.picture-compare") AndAlso
                          cmdDecl.Contains("prog.fms.info") AndAlso
                          Not cmdDecl.Contains("prog.fms.resize") AndAlso
                          Not cmdDecl.Contains("prog.fms.sheet") AndAlso
                          Not cmdDecl.Contains("prog.fms.compare")

            Dim menuLeavesDecl As New List(Of MenuItem)()
            For Each top In w.MenuTops()
                w.RefreshMenu(top)
                MenuGrouping.AuditLevels(top.Items, CStr(top.Tag), New List(Of String)(), menuLeavesDecl)
            Next
            Dim resizeLeafDecl = menuLeavesDecl.FirstOrDefault(Function(mi) TryCast(mi.Tag, CommanderAction)?.Id = "prog.fms.resize")
            Dim infoLeafDecl = menuLeavesDecl.FirstOrDefault(Function(mi) TryCast(mi.Tag, CommanderAction)?.Id = "prog.fms.info")
            ' AuditLevels lists shown leaves only, so a retired entry is not among them.
            Dim topMenuHiddenOk = resizeLeafDecl Is Nothing AndAlso
                                  infoLeafDecl IsNot Nothing AndAlso infoLeafDecl.Visibility = Visibility.Visible

            Dim dispatchedArgs As New List(Of List(Of String))()
            w.DeclaredOutputPromptForTest = Function(fp, da, isFolder, defPath) rightDir
            w.DeclaredConfirmForTest = Function(fp, da, items, lvl) True
            w.ProgramCallRunner = Function(exe, args, pj, pr, wd)
                                      dispatchedArgs.Add(args.ToList())
                                      Return New ProgramCallReply With {.ExitCode = 0}
                                  End Function
            Dim ranRetiredPin = w.RunAction(w.Actions.Find("prog.fms.resize"), twoPhotos)
            Dim pinForwardOk = ranRetiredPin AndAlso dispatchedArgs.Count = 1 AndAlso
                               dispatchedArgs(0).Count >= 2 AndAlso
                               dispatchedArgs(0)(0) = "picture" AndAlso dispatchedArgs(0)(1) = "resize"

            Check("declared:m3-known-retirement-no-dups", retireFlagsOk AndAlso noDupOk AndAlso topMenuHiddenOk AndAlso pinForwardOk,
                  $"flags={retireFlagsOk} noDup={noDupOk} topMenu={topMenuHiddenOk} pinFwd={pinForwardOk} menu={String.Join(",", menuDecl)}")

            ' 3. Older version of the same known program (no fileAction) falls back cleanly to M3 entries.
            Dim fmsOldJson =
                "{""schemaVersion"":1,""exe"":""FastMediaSorter_LITE.exe"",""cliVersion"":""1.14"",""commands"":[" &
                "{""name"":""open""},{""name"":""slideshow start""},{""name"":""picture resize""}," &
                "{""name"":""picture sheet""},{""name"":""picture compare""},{""name"":""picture info""}]}"
            Dim fmsOldProbe As New ProbeResult()
            ProgramFinder.ReadManifest(fmsOldJson, fmsOldProbe)
            Dim foundFmsOld As New FoundProgram With {
                .Program = fmsKnown,
                .InUse = New ProgramCopy With {.Path = fmsExe, .Source = CopySource.PathDir, .Callable = True},
                .Probe = fmsOldProbe}
            foundFmsOld.Copies.Add(foundFmsOld.InUse)

            w.ApplyFoundPrograms(New List(Of FoundProgram) From {foundFmsOld}, Nothing)
            Dim menuOld = w.ProgramMenuItems(twoPhotos).Select(Function(m) m.ActionId).ToList()
            Dim cmdOld = w.CommandListRows(twoPhotos).Select(Function(r) r.Item1.Id).ToList()
            Dim menuLeavesOld As New List(Of MenuItem)()
            For Each top In w.MenuTops()
                w.RefreshMenu(top)
                MenuGrouping.AuditLevels(top.Items, CStr(top.Tag), New List(Of String)(), menuLeavesOld)
            Next
            Dim resizeLeafOld = menuLeavesOld.FirstOrDefault(Function(mi) TryCast(mi.Tag, CommanderAction)?.Id = "prog.fms.resize")
            Dim fallbackOk = menuOld.Contains("prog.fms.resize") AndAlso
                             menuOld.Contains("prog.fms.sheet") AndAlso
                             menuOld.Contains("prog.fms.compare") AndAlso
                             menuOld.Contains("prog.fms.info") AndAlso
                             Not menuOld.Any(Function(id) id.StartsWith("decl.fms.", StringComparison.Ordinal)) AndAlso
                             cmdOld.Contains("prog.fms.resize") AndAlso
                             Not cmdOld.Any(Function(id) id.StartsWith("decl.fms.", StringComparison.Ordinal)) AndAlso
                             resizeLeafOld IsNot Nothing AndAlso resizeLeafOld.Visibility = Visibility.Visible
            Check("declared:m3-older-version-fallback", fallbackOk,
                  $"menu={String.Join(",", menuOld)} topVis={If(resizeLeafOld?.Visibility.ToString(), "none")}")

            ' 4. Twin deduplication across M3 and self-declared actions (picture.sheet, picture.compare).
            Dim cyrOldJson =
                "{""schemaVersion"":1,""exe"":""CyrFlip.exe"",""cliVersion"":""1.14"",""commands"":[" &
                "{""name"":""picture sheet""},{""name"":""picture compare""}]}"
            Dim cyrOldProbe As New ProbeResult()
            ProgramFinder.ReadManifest(cyrOldJson, cyrOldProbe)
            Dim foundCyrOld As New FoundProgram With {
                .Program = cyrKnown,
                .InUse = New ProgramCopy With {.Path = cyrExe, .Source = CopySource.PathDir, .Callable = True},
                .Probe = cyrOldProbe}
            foundCyrOld.Copies.Add(foundCyrOld.InUse)

            Dim cyrDeclaredJson =
                "{""schemaVersion"":1,""exe"":""CyrFlip.exe"",""cliVersion"":""2.0"",""commands"":[" &
                "{""name"":""picture sheet"",""forward"":""never"",""risk"":""writes-user-data"",""fileAction"":{""accepts"":{""categories"":[""image""],""items"":""files"",""min"":2,""max"":64},""effect"":""creates-beside"",""title"":""Sheet (CyrFlip)""}}," &
                "{""name"":""picture compare"",""forward"":""never"",""risk"":""reads-user-data"",""fileAction"":{""accepts"":{""categories"":[""image""],""items"":""files"",""min"":2,""max"":2},""effect"":""reads"",""title"":""Compare (CyrFlip)""}}" &
                "]}"
            Dim cyrDeclaredProbe As New ProbeResult()
            ProgramFinder.ReadManifest(cyrDeclaredJson, cyrDeclaredProbe)
            Dim foundCyrDeclared As New FoundProgram With {
                .Program = cyrKnown,
                .InUse = New ProgramCopy With {.Path = cyrExe, .Source = CopySource.PathDir, .Callable = True},
                .Probe = cyrDeclaredProbe}
            foundCyrDeclared.Copies.Add(foundCyrDeclared.InUse)

            ' (a) fms declared + cyrflip M3
            store.SharedPart.SetString(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, "")
            store.SharedPart.SetString(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinCompare, "")
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {foundFmsDeclared, foundCyrOld}, Nothing)
            Dim twinAMenuDef = w.ProgramMenuItems(twoPhotos).Select(Function(m) m.ActionId).ToList()
            Dim twinACmd = w.CommandListRows(twoPhotos).Select(Function(r) r.Item1.Id).ToList()
            store.SharedPart.SetString(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, "cyrflip")
            Dim twinAMenuCyr = w.ProgramMenuItems(twoPhotos).Select(Function(m) m.ActionId).ToList()
            Dim twinAOk = twinAMenuDef.Contains("decl.fms.picture-sheet") AndAlso Not twinAMenuDef.Contains("prog.cyrflip.sheet") AndAlso
                          twinAMenuDef.Contains("decl.fms.picture-compare") AndAlso Not twinAMenuDef.Contains("prog.cyrflip.compare") AndAlso
                          twinAMenuCyr.Contains("prog.cyrflip.sheet") AndAlso Not twinAMenuCyr.Contains("decl.fms.picture-sheet") AndAlso
                          twinACmd.Contains("decl.fms.picture-sheet") AndAlso twinACmd.Contains("prog.cyrflip.sheet") AndAlso
                          Not twinACmd.Contains("prog.fms.sheet")

            ' (b) fms M3 + cyrflip declared
            store.SharedPart.SetString(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, "")
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {foundFmsOld, foundCyrDeclared}, Nothing)
            Dim twinBMenuDef = w.ProgramMenuItems(twoPhotos).Select(Function(m) m.ActionId).ToList()
            store.SharedPart.SetString(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, "cyrflip")
            Dim twinBMenuCyr = w.ProgramMenuItems(twoPhotos).Select(Function(m) m.ActionId).ToList()
            Dim twinBOk = twinBMenuDef.Contains("prog.fms.sheet") AndAlso Not twinBMenuDef.Contains("decl.cyrflip.picture-sheet") AndAlso
                          twinBMenuCyr.Contains("decl.cyrflip.picture-sheet") AndAlso Not twinBMenuCyr.Contains("prog.fms.sheet")

            ' (c) both declared
            store.SharedPart.SetString(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, "")
            w.ApplyFoundPrograms(New List(Of FoundProgram) From {foundFmsDeclared, foundCyrDeclared}, Nothing)
            Dim twinCMenuDef = w.ProgramMenuItems(twoPhotos).Select(Function(m) m.ActionId).ToList()
            Dim twinCCmd = w.CommandListRows(twoPhotos).Select(Function(r) r.Item1.Id).ToList()
            store.SharedPart.SetString(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, "cyrflip")
            Dim twinCMenuCyr = w.ProgramMenuItems(twoPhotos).Select(Function(m) m.ActionId).ToList()
            Dim twinCOk = twinCMenuDef.Contains("decl.fms.picture-sheet") AndAlso Not twinCMenuDef.Contains("decl.cyrflip.picture-sheet") AndAlso
                          twinCMenuCyr.Contains("decl.cyrflip.picture-sheet") AndAlso Not twinCMenuCyr.Contains("decl.fms.picture-sheet") AndAlso
                          twinCCmd.Contains("decl.fms.picture-sheet") AndAlso twinCCmd.Contains("decl.cyrflip.picture-sheet") AndAlso
                          Not twinCCmd.Contains("prog.fms.sheet") AndAlso Not twinCCmd.Contains("prog.cyrflip.sheet")

            store.SharedPart.SetString(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, "")
            store.SharedPart.SetString(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinCompare, "")
            Check("declared:m3-twin-dedup-mixed-and-declared", twinAOk AndAlso twinBOk AndAlso twinCOk,
                  $"a={twinAOk} b={twinBOk} c={twinCOk}")
        Finally
            w.Close()
            If hadLang Then
                SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = prevLang
            Else
                SharedPrefs.ValuesForTest.Remove(SharedPrefs.LanguageValueName)
            End If
            Try
                Registry.CurrentUser.DeleteSubKeyTree(regRoot, False)
            Catch
            End Try
        End Try
    End Sub

    Private Sub WriteSynthManifestCmd(cmdPath As String, supportLang As Boolean)
        Dim dir = Path.GetDirectoryName(cmdPath)
        Dim stem = Path.GetFileNameWithoutExtension(cmdPath)
        Dim enFile = Path.Combine(dir, stem & "-en.json")
        Dim ukFile = Path.Combine(dir, stem & "-uk.json")
        Dim makeJson = Function(title As String) As String
                           Return "{""schemaVersion"":1,""product"":""Synth Tool"",""cliVersion"":""1.5"",""commands"":[" &
                                  "{""name"":""process"",""risk"":""writes-user-data"",""forward"":""never"",""coldStart"":""oneshot""," &
                                  """fileAction"":{""accepts"":{""categories"":[""image""],""items"":""files"",""min"":1}," &
                                  """effect"":""creates-beside"",""meaning"":""action.convert"",""title"":""" & title & """}}]}"
                       End Function
        File.WriteAllText(enFile, makeJson("Process files"), New UTF8Encoding(False))
        If supportLang Then
            File.WriteAllText(ukFile, makeJson("Обробити файли"), New UTF8Encoding(False))
            File.WriteAllText(cmdPath,
                "@echo off" & vbCrLf &
                "if ""%1 %2 %3 %4""==""commands --lang uk --json"" (" & vbCrLf &
                "  type """ & ukFile & """" & vbCrLf &
                "  exit /b 0" & vbCrLf &
                ")" & vbCrLf &
                "if ""%1 %2""==""commands --json"" (" & vbCrLf &
                "  type """ & enFile & """" & vbCrLf &
                "  exit /b 0" & vbCrLf &
                ")" & vbCrLf &
                "exit /b 10" & vbCrLf, New UTF8Encoding(False))
        Else
            File.WriteAllText(cmdPath,
                "@echo off" & vbCrLf &
                "if ""%1 %2""==""commands --json"" (" & vbCrLf &
                "  type """ & enFile & """" & vbCrLf &
                "  exit /b 0" & vbCrLf &
                ")" & vbCrLf &
                "exit /b 10" & vbCrLf, New UTF8Encoding(False))
        End If
    End Sub

    ' Exercises the real HKCU InstallRecordExe and RegisteredProgramRecords paths against a scratch
    ' subkey without probing any real programs installed on the host machine.
    Private NotInheritable Class RealRegistryOnlySources
        Inherits FinderSources
        Public Overrides Function RunningPaths(exeName As String) As IEnumerable(Of String)
            Return Array.Empty(Of String)()
        End Function
        Public Overrides Function PathDirs() As IEnumerable(Of String)
            Return Array.Empty(Of String)()
        End Function
        Public Overrides Function AppPath(exeName As String) As String
            Return Nothing
        End Function
        Public Overrides Function ApplicationsOpen(exeName As String) As String
            Return Nothing
        End Function
        Public Overrides Function StoreCopies(packageName As String, exeName As String) As IEnumerable(Of Tuple(Of String, String))
            Return Array.Empty(Of Tuple(Of String, String))()
        End Function
        Public Overrides Function UninstallEntries() As IEnumerable(Of String())
            Return Array.Empty(Of String())()
        End Function
        Public Overrides Function ExtraFolders(folderKey As String) As IEnumerable(Of String)
            Return Array.Empty(Of String)()
        End Function
    End Class

    Private NotInheritable Class NoRegistrySources
        Inherits FinderSources
        Private ReadOnly _dir As String
        Public Sub New(dir As String)
            _dir = dir
        End Sub
        Public Overrides Function RunningPaths(exeName As String) As IEnumerable(Of String)
            Return Array.Empty(Of String)()
        End Function
        Public Overrides Function PathDirs() As IEnumerable(Of String)
            Return {_dir}
        End Function
        Public Overrides Function AppPath(exeName As String) As String
            Return Nothing
        End Function
        Public Overrides Function InstallRecordExe(productId As String) As String
            Return Nothing
        End Function
        Public Overrides Function RegisteredProgramRecords() As IEnumerable(Of RegisteredProgramRecord)
            Return Array.Empty(Of RegisteredProgramRecord)()
        End Function
        Public Overrides Function ApplicationsOpen(exeName As String) As String
            Return Nothing
        End Function
        Public Overrides Function StoreCopies(packageName As String, exeName As String) As IEnumerable(Of Tuple(Of String, String))
            Return Array.Empty(Of Tuple(Of String, String))()
        End Function
        Public Overrides Function UninstallEntries() As IEnumerable(Of String())
            Return Array.Empty(Of String())()
        End Function
        Public Overrides Function ExtraFolders(folderKey As String) As IEnumerable(Of String)
            Return Array.Empty(Of String)()
        End Function
    End Class

End Module
