Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Threading
Imports System.Windows.Threading

' Focused behavioral tests for Commander M7 P03 (FILEDO-1533):
' shared column-value providers feeding Search filters, Multi-rename [=provider.field] placeholders,
' and editable colour rules, plus soft failure on slow, cancelled, throwing, unavailable, or malformed inputs.
Friend Module SelfTestColumnIntegration

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private NotInheritable Class ProbeBatchProvider
        Implements IBatchColumnProvider

        Private ReadOnly _id As String
        Private ReadOnly _fields As ColumnFieldDef()
        Private ReadOnly _resolver As Func(Of PanelItem, String, CancellationToken, ColumnValue)

        Public Sub New(providerId As String,
                       fields As ColumnFieldDef(),
                       resolver As Func(Of PanelItem, String, CancellationToken, ColumnValue))
            _id = providerId
            _fields = fields
            _resolver = resolver
        End Sub

        Public ReadOnly Property ProviderId As String Implements IColumnProvider.ProviderId
            Get
                Return _id
            End Get
        End Property

        Public ReadOnly Property IsAsync As Boolean Implements IColumnProvider.IsAsync
            Get
                Return True
            End Get
        End Property

        Public Function Fields() As IReadOnlyList(Of ColumnFieldDef) Implements IColumnProvider.Fields
            Return _fields
        End Function

        Public Function ReadValue(folder As String, item As PanelItem, fieldName As String,
                                  culture As CultureInfo, options As LookOptions,
                                  ct As CancellationToken) As ColumnValue Implements IColumnProvider.ReadValue
            ct.ThrowIfCancellationRequested()
            Return _resolver(item, fieldName, ct)
        End Function

        Public Function ReadBatch(folder As String, items As IReadOnlyList(Of PanelItem),
                                  fieldNames As IReadOnlyList(Of String), culture As CultureInfo,
                                  options As LookOptions,
                                  ct As CancellationToken) As IReadOnlyDictionary(Of String, Dictionary(Of String, ColumnValue)) Implements IBatchColumnProvider.ReadBatch
            Dim map As New Dictionary(Of String, Dictionary(Of String, ColumnValue))(StringComparer.OrdinalIgnoreCase)
            For Each item In items
                ct.ThrowIfCancellationRequested()
                If item Is Nothing Then Continue For
                Dim row As New Dictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase)
                For Each f In fieldNames
                    row(f) = _resolver(item, f, ct)
                Next
                map(item.IdentityKey) = row
            Next
            Return map
        End Function
    End Class

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "col-integration")
        Directory.CreateDirectory(root)
        Dim spoken = SharedPrefs.LanguageOverride
        SharedPrefs.LanguageOverride = "en"
        Try
            Dim filesDir = Path.Combine(root, "files")
            Directory.CreateDirectory(filesDir)
            Dim fAlpha = Path.Combine(filesDir, "alpha.txt")
            Dim fBeta = Path.Combine(filesDir, "beta.txt")
            Dim fGamma = Path.Combine(filesDir, "gamma.txt")
            Dim fEmpty = Path.Combine(filesDir, "empty.txt")
            File.WriteAllText(fAlpha, "alpha")
            File.WriteAllText(fBeta, "beta")
            File.WriteAllText(fGamma, "gamma")
            File.WriteAllText(fEmpty, "empty")

            Dim reg = BuildProbeRegistry()
            CheckSearchIntegration(root, filesDir, reg)
            CheckMultiRenameIntegration(root, filesDir, fAlpha, fBeta, fGamma, fEmpty, reg)
            CheckColourRuleIntegration(root, filesDir, reg)
            CheckBuiltInFileDoProviderAcrossSurfaces(root)
            CheckSoftFailures(root, filesDir, fAlpha, fBeta)
            CheckTextsComplete()
        Finally
            SharedPrefs.LanguageOverride = spoken
        End Try
    End Sub

    Private Function BuildProbeRegistry() As ColumnProviderRegistry
        Dim reg = ColumnProviderRegistry.CreateDefault(Function() Nothing)
        Dim tagField As New ColumnFieldDef("probe", "tag", "", "Tag", ColumnValueKind.Text, ColumnAlign.Left, 100, True)
        Dim scoreField As New ColumnFieldDef("probe", "score", "", "Score", ColumnValueKind.Number, ColumnAlign.Right, 60, True)
        reg.Register(New ProbeBatchProvider("probe", {tagField, scoreField},
            Function(item, fieldName, ct)
                Dim n = item.Name.ToLowerInvariant()
                Select Case fieldName.ToLowerInvariant()
                    Case "tag"
                        If n = "alpha.txt" Then Return ColumnValue.FromText("Rock/Live")
                        If n = "beta.txt" Then Return ColumnValue.FromText("Jazz")
                        If n = "gamma.txt" Then Return ColumnValue.FromText("Rock/Live")
                        Return ColumnValue.EmptyValue()
                    Case "score"
                        If n = "alpha.txt" Then Return ColumnValue.FromNumber(90, "90")
                        If n = "beta.txt" Then Return ColumnValue.FromNumber(40, "40")
                        If n = "gamma.txt" Then Return ColumnValue.FromNumber(75, "75")
                        Return ColumnValue.EmptyValue()
                    Case Else
                        Return ColumnValue.UnsupportedValue()
                End Select
            End Function))

        Dim aliasField As New ColumnFieldDef("addon.demo", "label", "", "Label", ColumnValueKind.Text, ColumnAlign.Left, 100, True)
        reg.Register(New ProbeBatchProvider("addon.demo", {aliasField},
            Function(item, fieldName, ct)
                If item.Name.Equals("alpha.txt", StringComparison.OrdinalIgnoreCase) Then Return ColumnValue.FromText("VIP")
                Return ColumnValue.EmptyValue()
            End Function))
        Return reg
    End Function

    Private Sub CheckSearchIntegration(root As String, filesDir As String, reg As ColumnProviderRegistry)
        Dim runNames = Function(cond As ColumnValueCondition) As List(Of String)
                           Dim q As New SearchQuery() With {.Places = filesDir, .NameMask = "*.txt"}
                           q.ColumnConditions.Add(cond)
                           Dim found As New List(Of String)()
                           SearchEngine.Run(q, Nothing,
                               Sub(batch)
                                   For Each it In batch
                                       found.Add(it.Name)
                                   Next
                               End Sub,
                               Nothing, CancellationToken.None, reg)
                           found.Sort(StringComparer.OrdinalIgnoreCase)
                           Return found
                       End Function

        Dim containsOk = String.Join(",", runNames(New ColumnValueCondition("probe.tag", ColumnValueOperators.ContainsOp, "rock"))) = "alpha.txt,gamma.txt"
        Dim equalsOk = String.Join(",", runNames(New ColumnValueCondition("probe.tag", ColumnValueOperators.EqualsOp, "jazz"))) = "beta.txt"
        Dim gteOk = String.Join(",", runNames(New ColumnValueCondition("probe.score", ColumnValueOperators.GreaterOrEqualOp, "75"))) = "alpha.txt,gamma.txt"
        Dim ltOk = String.Join(",", runNames(New ColumnValueCondition("probe.score", ColumnValueOperators.LessThanOp, "50"))) = "beta.txt"
        Dim nonEmptyOk = String.Join(",", runNames(New ColumnValueCondition("probe.tag", ColumnValueOperators.NonEmptyOp, ""))) = "alpha.txt,beta.txt,gamma.txt"
        Dim emptyOk = String.Join(",", runNames(New ColumnValueCondition("probe.tag", ColumnValueOperators.EmptyOp, ""))) = "empty.txt"
        Dim aliasOk = String.Join(",", runNames(New ColumnValueCondition("demo.label", ColumnValueOperators.EqualsOp, "VIP"))) = "alpha.txt"

        ' SearchWindow round-trip, SavedSearchStore round-trip, and AsksOnlyName guard.
        Dim win As New SearchWindow(Nothing, "en", filesDir, Function() Nothing, False, reg)
        Dim savedPath = Path.Combine(root, "saved-col.json")
        Dim savedStore As New SavedSearchStore(savedPath)
        Dim qSave As New SearchQuery() With {.Places = filesDir, .NameMask = "*.txt"}
        qSave.ColumnConditions.Add(New ColumnValueCondition("probe.tag", ColumnValueOperators.ContainsOp, "Rock"))
        qSave.ColumnConditions.Add(New ColumnValueCondition("probe.score", ColumnValueOperators.GreaterThanOp, "50"))
        win.ApplyQuery(qSave)
        Dim rt = win.GetCurrentQuery()
        savedStore.Save("rock-high", rt)
        Dim loaded = savedStore.GetByName("rock-high")
        Dim roundTripOk = rt.ColumnConditions.Count = 2 AndAlso
                          rt.ColumnConditions(0).FieldId = "probe.tag" AndAlso
                          rt.ColumnConditions(0).Op = ColumnValueOperators.ContainsOp AndAlso
                          rt.ColumnConditions(0).Value = "Rock" AndAlso
                          rt.ColumnConditions(1).FieldId = "probe.score" AndAlso
                          loaded IsNot Nothing AndAlso loaded.Query.ColumnConditions.Count = 2 AndAlso
                          Not SearchWindow.AsksOnlyName(rt)
        win.Close()

        Check("colint:search-shared-provider",
              containsOk AndAlso equalsOk AndAlso gteOk AndAlso ltOk AndAlso nonEmptyOk AndAlso emptyOk AndAlso aliasOk AndAlso roundTripOk,
              $"contains={containsOk} eq={equalsOk} gte={gteOk} lt={ltOk} ne={nonEmptyOk} empty={emptyOk} alias={aliasOk} rt={roundTripOk}")
    End Sub

    Private Function MakeTestScheme(ParamArray extra As (Role As String, Color As Color)()) As PanelScheme
        Dim s As New PanelScheme() With {.Id = "colint-scheme", .Name = "Test", .Origin = "user", .IsDark = True}
        s.SetColor("surface", Colors.Black)
        s.SetColor("text", Colors.White)
        s.SetColor("folder", Colors.Yellow)
        s.SetColor("hidden", Colors.Gray)
        s.SetColor("cursor.bar", Colors.DarkBlue)
        s.SetColor("cursor.text", Colors.White)
        s.SetColor("mark.text", Colors.Cyan)
        s.SetColor("mark.cursor", Colors.White)
        For Each pair In extra
            s.SetColor(pair.Role, pair.Color)
        Next
        Return s
    End Function

    Private Sub CheckMultiRenameIntegration(root As String, filesDir As String,
                                            fAlpha As String, fBeta As String, fGamma As String, fEmpty As String,
                                            reg As ColumnProviderRegistry)
        Dim items = MultiRename.ReadItems({fAlpha, fBeta, fGamma})
        Dim optsUnique As New RenameOptions() With {.NameMask = "[=probe.tag] - [N]"}
        MultiRename.ResolveColumnValues(items, MultiRename.ExtractColumnFields(optsUnique), reg)
        Dim rowsUnique = MultiRename.Preview(items, optsUnique, Nothing, reg)
        Dim uniqueOk = rowsUnique(0).NewName = "Rock-Live - alpha.txt" AndAlso
                       rowsUnique(1).NewName = "Jazz - beta.txt" AndAlso
                       rowsUnique(2).NewName = "Rock-Live - gamma.txt" AndAlso
                       MultiRename.CanStart(rowsUnique)

        Dim optsClash As New RenameOptions() With {.NameMask = "[=probe.tag]"}
        MultiRename.ResolveColumnValues(items, MultiRename.ExtractColumnFields(optsClash), reg)
        Dim rowsClash = MultiRename.Preview(items, optsClash, Nothing, reg)
        Dim clashOk = rowsClash(0).Status = "clash" AndAlso rowsClash(2).Status = "clash" AndAlso Not MultiRename.CanStart(rowsClash)

        Dim aliasItems = MultiRename.ReadItems({fAlpha})
        Dim optsAlias As New RenameOptions() With {.NameMask = "[=demo.label]_[N]"}
        MultiRename.ResolveColumnValues(aliasItems, MultiRename.ExtractColumnFields(optsAlias), reg)
        Dim aliasRows = MultiRename.Preview(aliasItems, optsAlias, Nothing, reg)
        Dim aliasOk = aliasRows(0).NewName = "VIP_alpha.txt" AndAlso aliasRows(0).Status = "ok"

        ' Action seam through CommanderWindow.
        Dim store As New SettingsStore(Path.Combine(root, "mren-win"), "COLINT-PC")
        Dim w As New CommanderWindow(store)
        w.CloseAnswerForTest = Function() "keep"
        Dim seamOk = False
        Try
            w.ColumnRegistry.Register(reg.FindProvider("probe"))
            Dim submitted As RunPlan = Nothing
            w.MultiRenameOptionsForTest = New RenameOptions() With {.NameMask = "[=probe.tag]-[N]"}
            w.MultiRenamePromptForTest = Function(r) r.Count = 1 AndAlso r(0).NewName = "Rock-Live-alpha.txt"
            w.RenameBatchSubmitForTest = Sub(p) submitted = p
            w.RunAction(w.Actions.Find("files.multiRename"),
                        ActionContext.ForSelection(filesDir, {New PanelItem("alpha.txt", 5, DateTime.Now, False) With {.Marked = True}}, Nothing))
            seamOk = submitted IsNot Nothing AndAlso submitted.Steps.Count = 1 AndAlso
                     submitted.Steps(0)(2).EndsWith("Rock-Live-alpha.txt", StringComparison.Ordinal)
        Finally
            w.Close()
        End Try

        Check("colint:mren-shared-provider", uniqueOk AndAlso clashOk AndAlso aliasOk AndAlso seamOk,
              $"unique={uniqueOk} clash={clashOk} alias={aliasOk} seam={seamOk}")
    End Sub

    Private Sub CheckColourRuleIntegration(root As String, filesDir As String, reg As ColumnProviderRegistry)
        Dim cond As New ColumnValueColourCondition("probe.tag", ColumnValueOperators.ContainsOp, "Rock")
        Dim json = cond.ToJson()
        Dim round = TryCast(ColourConditions.FromJson(json), ColumnValueColourCondition)
        Dim jsonOk = round IsNot Nothing AndAlso round.FieldId = "probe.tag" AndAlso
                     round.Op = ColumnValueOperators.ContainsOp AndAlso round.Value = "Rock"

        Dim store As New SettingsStore(Path.Combine(root, "colour-win"), "COLINT-PC")
        Dim w As New CommanderWindow(store)
        Try
            w.ColumnRegistry.Register(reg.FindProvider("probe"))
            w.LeftHost.View.List.ColumnRegistry = w.ColumnRegistry
            w.LeftHost.View.ColumnFiller = New ColumnValueFiller(w.ColumnRegistry)

            Dim badField As String = Nothing
            Dim refNoVal = SettingsPageFileColours.SaveRule(w, Nothing, "BadVal", "", "", "", "", "", badField, "probe.tag", "contains", "")
            Dim refNoCol = SettingsPageFileColours.SaveRule(w, Nothing, "BadCol", "", "", "", "", "", badField, "", "contains", "Rock")
            Dim saveField As String = Nothing
            Dim saveOk = SettingsPageFileColours.SaveRule(w, Nothing, "Rock files", "", "", "", "", "", saveField, "probe.tag", "contains", "Rock") Is Nothing
            Dim entry = w.Rules.Model.Entries.FirstOrDefault(Function(e) e.Name = "Rock files")
            Dim descOk = entry IsNot Nothing AndAlso SettingsPageFileColours.Describe(entry).Contains("probe.tag")

            ' Persist and reread from disk.
            Dim reread = ColourRuleList.Read(New SettingsStore(store.Folder, "COLINT-PC").SharedPart)
            Dim persistedOk = reread IsNot Nothing AndAlso reread.Entries.Any(Function(e) e.Name = "Rock files" AndAlso e.Conditions.OfType(Of ColumnValueColourCondition)().Count() = 1)

            ' Populate a Full-view panel and verify async filler feeds InkRole without switching to CustomColumns.
            Dim scheme = MakeTestScheme((entry.Slot, Colors.LimeGreen))
            w.LeftHost.View.List.Rules = w.Rules
            w.LeftHost.View.List.Scheme = scheme
            w.LeftHost.View.List.ViewMode = PanelViewMode.Full
            Dim alphaItem As New PanelItem("alpha.txt", 5, DateTime.Now, False) With {.FullPath = Path.Combine(filesDir, "alpha.txt")}
            Dim betaItem As New PanelItem("beta.txt", 4, DateTime.Now, False) With {.FullPath = Path.Combine(filesDir, "beta.txt")}
            w.LeftHost.View.ShowAgain(New List(Of PanelItem) From {alphaItem, betaItem})

            Dim filled = w.LeftHost.View.ColumnFiller.WaitForIdleAsync(3000).GetAwaiter().GetResult()
            Dim alphaRole = w.LeftHost.View.List.InkRole(alphaItem, False)
            Dim betaRole = w.LeftHost.View.List.InkRole(betaItem, False)
            Dim fullViewOk = filled AndAlso alphaRole = entry.Slot AndAlso betaRole = "text"

            Check("colint:colour-shared-provider",
                  jsonOk AndAlso refNoVal IsNot Nothing AndAlso refNoCol IsNot Nothing AndAlso saveOk AndAlso descOk AndAlso persistedOk AndAlso fullViewOk,
                  $"json={jsonOk} refVal={refNoVal IsNot Nothing} refCol={refNoCol IsNot Nothing} save={saveOk} desc={descOk} persist={persistedOk} full={fullViewOk} ({alphaRole}/{betaRole})")
        Finally
            w.Close()
        End Try
    End Sub

    Private Sub CheckBuiltInFileDoProviderAcrossSurfaces(root As String)
        Dim dir = Path.Combine(root, "builtin-fact")
        Directory.CreateDirectory(dir)
        Dim fOne = Path.Combine(dir, "one.txt")
        Dim fTwo = Path.Combine(dir, "two.txt")
        File.WriteAllBytes(fOne, Encoding.ASCII.GetBytes("123456789"))
        File.WriteAllBytes(fTwo, Encoding.ASCII.GetBytes("hello"))

        Dim reg = ColumnProviderRegistry.CreateDefault(Function() Nothing)
        Dim q As New SearchQuery() With {.Places = dir, .NameMask = "*.txt"}
        q.ColumnConditions.Add(New ColumnValueCondition("filedo.crc32", ColumnValueOperators.EqualsOp, "CBF43926"))
        Dim searchHits As New List(Of String)()
        SearchEngine.Run(q, Nothing, Sub(batch) searchHits.AddRange(batch.Select(Function(x) x.Name)), Nothing, CancellationToken.None, reg)
        Dim searchOk = searchHits.Count = 1 AndAlso searchHits(0) = "one.txt"

        Dim mrenItems = MultiRename.ReadItems({fOne})
        Dim opts As New RenameOptions() With {.NameMask = "[N]_[=filedo.crc32]"}
        MultiRename.ResolveColumnValues(mrenItems, MultiRename.ExtractColumnFields(opts), reg)
        Dim rows = MultiRename.Preview(mrenItems, opts, Nothing, reg)
        Dim mrenOk = rows(0).NewName = "one_CBF43926.txt" AndAlso rows(0).Status = "ok"

        Dim itemOne As New PanelItem("one.txt", 9, DateTime.Now, False) With {.FullPath = fOne}
        Dim crcVal = ColumnValueResolver.ReadOneSafe(reg, "filedo.crc32", dir, itemOne, CultureInfo.InvariantCulture, New LookOptions(), CancellationToken.None)
        Dim rules As New FileColorRules()
        Dim ruleEntry As New ColourRuleEntry() With {.Id = "user.crcmatch", .Name = "CRC", .Slot = "user.crcmatch", .Origin = ColourRuleEntry.OriginUser}
        ruleEntry.Conditions.Add(New ColumnValueColourCondition("filedo.crc32", ColumnValueOperators.EqualsOp, "CBF43926"))
        rules.Model.Entries.Insert(0, ruleEntry)
        Dim scheme = MakeTestScheme(("user.crcmatch", Colors.Orange))
        Dim colorOk = rules.Classify(itemOne, DateTime.Now, scheme,
                                     Function(it, fid) If(String.Equals(fid, "filedo.crc32", StringComparison.OrdinalIgnoreCase), crcVal, Nothing),
                                     reg) = "user.crcmatch"

        Check("colint:builtin-filedo-provider", searchOk AndAlso mrenOk AndAlso colorOk,
              $"search={searchOk} mren={mrenOk} color={colorOk}")
    End Sub

    Private Sub CheckSoftFailures(root As String, filesDir As String, fAlpha As String, fBeta As String)
        Dim reg = ColumnProviderRegistry.CreateDefault(Function() Nothing)
        reg.Register(New ProbeBatchProvider("slow", {New ColumnFieldDef("slow", "val", "", "Slow", ColumnValueKind.Text, ColumnAlign.Left, 80, True)},
            Function(item, fieldName, ct)
                ct.WaitHandle.WaitOne(10000)
                ct.ThrowIfCancellationRequested()
                Return ColumnValue.FromText("late")
            End Function))
        reg.Register(New ProbeBatchProvider("boom", {New ColumnFieldDef("boom", "val", "", "Boom", ColumnValueKind.Text, ColumnAlign.Left, 80, True)},
            Function(item, fieldName, ct)
                Throw New InvalidOperationException("provider fault")
            End Function))

        ' Search: timeout fails softly, cancellation stops promptly, throwing/unregistered fail softly.
        Dim qTimeout As New SearchQuery() With {.Places = filesDir, .NameMask = "alpha.txt", .ColumnReadTimeoutMs = 80}
        qTimeout.ColumnConditions.Add(New ColumnValueCondition("slow.val", ColumnValueOperators.ContainsOp, "late"))
        Dim sTimeout = SearchEngine.Run(qTimeout, Nothing, Nothing, Nothing, CancellationToken.None, reg)
        Dim searchTimeoutOk = sTimeout.MatchedCount = 0 AndAlso String.IsNullOrEmpty(sTimeout.ErrorKey)

        Dim qCancel As New SearchQuery() With {.Places = filesDir, .NameMask = "alpha.txt", .ColumnReadTimeoutMs = 10000}
        qCancel.ColumnConditions.Add(New ColumnValueCondition("slow.val", ColumnValueOperators.ContainsOp, "late"))
        Dim cancelSw = Stopwatch.StartNew()
        Dim sCancel As SearchSummary
        Using cts As New CancellationTokenSource(80)
            sCancel = SearchEngine.Run(qCancel, Nothing, Nothing, Nothing, cts.Token, reg)
        End Using
        cancelSw.Stop()
        Dim searchCancelOk = sCancel.Stopped AndAlso cancelSw.ElapsedMilliseconds < 2500

        Dim qBoom As New SearchQuery() With {.Places = filesDir, .NameMask = "alpha.txt"}
        qBoom.ColumnConditions.Add(New ColumnValueCondition("boom.val", ColumnValueOperators.ContainsOp, "x"))
        Dim sBoom = SearchEngine.Run(qBoom, Nothing, Nothing, Nothing, CancellationToken.None, reg)
        Dim qMissing As New SearchQuery() With {.Places = filesDir, .NameMask = "alpha.txt"}
        qMissing.ColumnConditions.Add(New ColumnValueCondition("missing.field", ColumnValueOperators.NonEmptyOp, ""))
        Dim sMissing = SearchEngine.Run(qMissing, Nothing, Nothing, Nothing, CancellationToken.None, reg)
        Dim searchFaultOk = sBoom.MatchedCount = 0 AndAlso sMissing.MatchedCount = 0

        ' Multi-rename: slow timeout, throwing, unregistered, pending, malformed tokens.
        Dim items = MultiRename.ReadItems({fAlpha})
        Dim optsSlow As New RenameOptions() With {.NameMask = "[=slow.val]"}
        Dim pendingRows = MultiRename.Preview(items, optsSlow, Nothing, reg)
        Dim pendingOk = pendingRows(0).Status = "pending" AndAlso Not MultiRename.CanStart(pendingRows)
        MultiRename.ResolveColumnValues(items, MultiRename.ExtractColumnFields(optsSlow), reg, Nothing, Nothing, CancellationToken.None, 80)
        Dim slowRows = MultiRename.Preview(items, optsSlow, Nothing, reg)
        Dim slowMrenOk = slowRows(0).Status = "missing" AndAlso Not MultiRename.CanStart(slowRows)

        Dim boomItems = MultiRename.ReadItems({fBeta})
        Dim optsBoom As New RenameOptions() With {.NameMask = "[=boom.val]"}
        MultiRename.ResolveColumnValues(boomItems, MultiRename.ExtractColumnFields(optsBoom), reg)
        Dim boomRows = MultiRename.Preview(boomItems, optsBoom, Nothing, reg)
        Dim badRows1 = MultiRename.Preview(boomItems, New RenameOptions() With {.NameMask = "[=bad]"}, Nothing, reg)
        Dim badRows2 = MultiRename.Preview(boomItems, New RenameOptions() With {.NameMask = "[=]"}, Nothing, reg)
        Dim unregRows = MultiRename.Preview(boomItems, New RenameOptions() With {.NameMask = "[=no.such]"}, Nothing, reg)
        Dim mrenFaultOk = boomRows(0).Status = "missing" AndAlso badRows1(0).Status = "invalid" AndAlso
                          badRows2(0).Status = "invalid" AndAlso unregRows(0).Status = "missing" AndAlso
                          Not MultiRename.CanStart(boomRows) AndAlso Not MultiRename.CanStart(badRows1)

        ' Colour rules: slow/throwing async providers never block InkRole and return normal ink safely.
        Dim rules As New FileColorRules() With {.ColumnRegistry = reg}
        Dim slowRule As New ColourRuleEntry() With {.Id = "user.slow", .Name = "Slow", .Slot = "user.slow", .Origin = ColourRuleEntry.OriginUser}
        slowRule.Conditions.Add(New ColumnValueColourCondition("slow.val", ColumnValueOperators.ContainsOp, "late"))
        Dim boomRule As New ColourRuleEntry() With {.Id = "user.boom", .Name = "Boom", .Slot = "user.boom", .Origin = ColourRuleEntry.OriginUser}
        boomRule.Conditions.Add(New ColumnValueColourCondition("boom.val", ColumnValueOperators.NonEmptyOp, ""))
        rules.Model.Entries.Insert(0, boomRule)
        rules.Model.Entries.Insert(0, slowRule)
        Dim scheme = MakeTestScheme(("user.slow", Colors.Red), ("user.boom", Colors.Yellow))
        Dim sw = Stopwatch.StartNew()
        Dim colourResult = rules.Classify(New PanelItem("alpha.txt", 5, DateTime.Now, False), DateTime.Now, scheme, Nothing, reg)
        sw.Stop()
        Dim colourSafeOk = colourResult Is Nothing AndAlso sw.ElapsedMilliseconds < 200

        Check("colint:soft-failures",
              searchTimeoutOk AndAlso searchCancelOk AndAlso searchFaultOk AndAlso
              pendingOk AndAlso slowMrenOk AndAlso mrenFaultOk AndAlso colourSafeOk,
              $"sTo={searchTimeoutOk} sCan={searchCancelOk}({cancelSw.ElapsedMilliseconds}ms) sFault={searchFaultOk} pend={pendingOk} mSlow={slowMrenOk} mFault={mrenFaultOk} cSafe={colourSafeOk}({sw.ElapsedMilliseconds}ms)")
    End Sub

    Private Sub CheckTextsComplete()
        Dim missing = New List(Of String)()
        missing.AddRange(ColumnTexts.Missing())
        missing.AddRange(SearchTexts.Missing())
        missing.AddRange(MultiRenameTexts.Missing())
        missing.AddRange(CommanderText.MissingTexts())
        Check("colint:texts-five-languages", missing.Count = 0, String.Join("; ", missing.Take(8)))
    End Sub

End Module
