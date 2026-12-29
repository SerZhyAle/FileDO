Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Threading
Imports System.Windows.Automation.Peers
Imports System.Windows.Controls

' Self-test rows for Commander M7 P01 (FILEDO-1524): column view model, provider registry,
' all 14 named owner views, per-view persistence, cancellable async background filler,
' PanelList custom column rendering/sort/resize/auto-fit/UIA, and M7 key bindings.
Friend Module SelfTestColumns

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private NotInheritable Class TestAsyncProvider
        Implements IColumnProvider

        Private ReadOnly _id As String
        Private ReadOnly _field As ColumnFieldDef
        Private ReadOnly _gate As ManualResetEventSlim
        Private ReadOnly _values As Dictionary(Of String, ColumnValue)
        Public Calls As Integer
        Public Cancelled As Integer

        Public Sub New(id As String, fieldName As String, kind As ColumnValueKind,
                       gate As ManualResetEventSlim, values As Dictionary(Of String, ColumnValue))
            _id = id
            _field = New ColumnFieldDef(id, fieldName, "", "Test Field", kind, ColumnAlign.Right, 95, True)
            _gate = gate
            _values = values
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
            Return {_field}
        End Function

        Public Function ReadValue(folder As String, item As PanelItem, fieldName As String,
                                  culture As CultureInfo, options As LookOptions,
                                  ct As CancellationToken) As ColumnValue Implements IColumnProvider.ReadValue
            Interlocked.Increment(Calls)
            Try
                If _gate IsNot Nothing Then _gate.Wait(ct)
                ct.ThrowIfCancellationRequested()
            Catch ex As OperationCanceledException
                Interlocked.Increment(Cancelled)
                Throw
            End Try
            Dim v As ColumnValue = Nothing
            If _values.TryGetValue(item.Name, v) Then Return v
            Return ColumnValue.EmptyValue()
        End Function
    End Class

    Friend Sub Run(scratch As String)
        CheckModelAndRegistry()
        CheckFourteenOwnerViews()
        CheckPersistenceRoundtrip(scratch)
        CheckAsyncFillerNonBlockingAndCancel()
        CheckPanelListRenderSortResize()
        CheckKeysAndWindowWiring(scratch)
    End Sub

    Private Sub CheckModelAndRegistry()
        Dim reg = ColumnProviderRegistry.CreateDefault()
        Dim stdIds = reg.AllFields().Select(Function(f) f.Id).ToList()
        Dim hasStd = stdIds.Contains("std.name") AndAlso stdIds.Contains("std.ext") AndAlso
                     stdIds.Contains("std.size") AndAlso stdIds.Contains("std.modified")
        Dim item As New PanelItem("photo.jpg", 2048, New DateTime(2026, 6, 15, 10, 30, 0), False)
        Dim opts As New LookOptions()
        Dim extVal = reg.ResolveSync("std.ext", "", item, CultureInfo.InvariantCulture, opts)
        Dim sizeVal = reg.ResolveSync("std.size", "", item, CultureInfo.InvariantCulture, opts)
        Dim cmpNum = ColumnValue.Compare(ColumnValue.FromNumber(2), ColumnValue.FromNumber(10), ColumnValueKind.Number) < 0
        Dim cmpSize = ColumnValue.Compare(ColumnValue.FromSize(512, "512"), ColumnValue.FromSize(4096, "4096"), ColumnValueKind.Size) < 0
        Dim cmpDate = ColumnValue.Compare(ColumnValue.FromDate(New DateTime(2025, 1, 1), "2025"),
                                          ColumnValue.FromDate(New DateTime(2026, 1, 1), "2026"), ColumnValueKind.DateTime) < 0
        Dim cmpEmpty = ColumnValue.Compare(ColumnValue.FromText("a"), ColumnValue.EmptyValue(), ColumnValueKind.Text) < 0
        Dim cmpLog = ColumnValue.Compare(ColumnValue.FromText("file2"), ColumnValue.FromText("file10"), ColumnValueKind.Text) < 0

        Dim prov As New TestAsyncProvider("custom", "score", ColumnValueKind.Number, Nothing, New Dictionary(Of String, ColumnValue)())
        reg.Register(prov)
        Dim registered = reg.FindField("custom.score") IsNot Nothing AndAlso reg.IsAsyncField("custom.score") AndAlso
                         reg.ResolveSync("custom.score", "", item, CultureInfo.InvariantCulture, opts).Outcome = ColumnValueOutcome.Pending
        reg.Unregister("custom")
        Dim unregistered = reg.FindField("custom.score") Is Nothing AndAlso
                           reg.ResolveSync("custom.score", "", item, CultureInfo.InvariantCulture, opts).Outcome = ColumnValueOutcome.Empty
        Check("columns:model-and-registry",
              hasStd AndAlso extVal.DisplayText = "jpg" AndAlso sizeVal.NumericValue.HasValue AndAlso sizeVal.NumericValue.Value = 2048 AndAlso
              cmpNum AndAlso cmpSize AndAlso cmpDate AndAlso cmpEmpty AndAlso cmpLog AndAlso
              registered AndAlso unregistered,
              $"hasStd={hasStd} ext={extVal.DisplayText} reg={registered} unreg={unregistered}")
    End Sub

    Private Sub CheckFourteenOwnerViews()
        Dim store As New ColumnViewStore()
        Dim all = store.Views
        Dim expectedIds = {
            "folder-sizes", "photo-date-size", "music-tags", "video-info", "photo-exif",
            "pdf-info", "text-encoding", "ebooks", "crc-version", "hard-links",
            "dates", "links", "shortcut-targets", "comments"
        }
        Dim expectedKeys = {
            "Ctrl+1", "Ctrl+2", "Ctrl+3", "Ctrl+4", "Ctrl+5", "Ctrl+6", "Ctrl+7", "Ctrl+8", "Ctrl+9", "Ctrl+0",
            "Ctrl+Shift+1", "Ctrl+Shift+2", "Ctrl+Shift+3", "Ctrl+Shift+4"
        }
        Dim idsOk = all.Count = 14 AndAlso all.Select(Function(v) v.Id).SequenceEqual(expectedIds)
        Dim slotsOk = Enumerable.Range(1, 14).All(Function(s) store.FindBySlot(s) IsNot Nothing AndAlso store.FindBySlot(s).Slot = s)
        Dim visibleOk = store.VisibleViews().Select(Function(v) v.Id).SequenceEqual({"folder-sizes", "photo-date-size"}) AndAlso
                        store.HiddenViews().Count = 12
        Dim keysOk = expectedKeys.All(Function(k) store.FindByShortcut(k) IsNot Nothing) AndAlso
                     expectedKeys.Select(Function(k) store.FindByShortcut(k).Id).Distinct().Count() = 14
        Dim namedAllLangs = all.All(Function(v) SharedPrefs.Languages.All(Function(lang)
                                                                              Dim n = v.DisplayName(lang)
                                                                              Return Not String.IsNullOrWhiteSpace(n) AndAlso Not n.StartsWith("colview.", StringComparison.Ordinal)
                                                                          End Function))
        Check("columns:fourteen-owner-views", idsOk AndAlso slotsOk AndAlso visibleOk AndAlso keysOk AndAlso namedAllLangs,
              $"count={all.Count} idsOk={idsOk} slotsOk={slotsOk} visibleOk={visibleOk} keysOk={keysOk} named={namedAllLangs}")
    End Sub

    Private Sub CheckPersistenceRoundtrip(scratch As String)
        Dim dir = Path.Combine(scratch, "columns-persist")
        Dim settings As New SettingsStore(dir, "SELFTEST-PC")
        Dim views As New ColumnViewStore()
        views.SetVisible("music-tags", True)
        views.UpdateViewPreferences("music-tags", New Dictionary(Of String, Double)(StringComparer.OrdinalIgnoreCase) From {
            {"fact.artist", 185.0},
            {"fact.year", 70.0}
        }, "fact.year", True)
        views.Save(settings.SharedPart)
        settings.SharedPart.Save()

        Dim panel As New PanelState() With {.ViewMode = PanelViewMode.CustomColumns, .ColumnViewId = "music-tags"}
        settings.PcPart.SetNode("test.panel", panel.ToJson())
        settings.PcPart.Save()

        Dim reloadedSettings As New SettingsStore(dir, "SELFTEST-PC")
        Dim reloadedViews = ColumnViewStore.Load(reloadedSettings.SharedPart)
        Dim music = reloadedViews.FindById("music-tags")
        Dim panelBack = PanelState.FromJson(reloadedSettings.PcPart.GetNode("test.panel"), 20)
        Check("columns:persistence-roundtrip",
              music IsNot Nothing AndAlso music.Visible AndAlso
              music.SortFieldId = "fact.year" AndAlso music.SortDescending AndAlso
              music.Widths.ContainsKey("fact.artist") AndAlso Math.Abs(music.Widths("fact.artist") - 185.0) < 0.1 AndAlso
              music.Widths.ContainsKey("fact.year") AndAlso Math.Abs(music.Widths("fact.year") - 70.0) < 0.1 AndAlso
              panelBack.ViewMode = PanelViewMode.CustomColumns AndAlso panelBack.ColumnViewId = "music-tags",
              $"vis={music?.Visible} sort={music?.SortFieldId} desc={music?.SortDescending} mode={panelBack.ViewMode} id={panelBack.ColumnViewId}")
    End Sub

    Private Sub CheckAsyncFillerNonBlockingAndCancel()
        Dim gate As New ManualResetEventSlim(False)
        Dim vals As New Dictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase) From {
            {"a.txt", ColumnValue.FromNumber(10, "10")},
            {"b.txt", ColumnValue.FromNumber(20, "20")}
        }
        Dim prov As New TestAsyncProvider("tst", "rank", ColumnValueKind.Number, gate, vals)
        Dim reg = ColumnProviderRegistry.CreateDefault()
        reg.Register(prov)

        Dim view As New ColumnViewDef() With {
            .Id = "test-async",
            .Columns = New List(Of ColumnSpec) From {
                New ColumnSpec(StandardColumnProvider.NameField, "col.name"),
                New ColumnSpec("tst.rank", "", ColumnAlign.Right, 80)
            }
        }
        Dim items As New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("a.txt", 1, New DateTime(2026, 1, 1), False),
            New PanelItem("b.txt", 2, New DateTime(2026, 1, 2), False)
        }
        Dim notified = 0
        Using filler As New ColumnValueFiller(reg)
            AddHandler filler.ValuesReady, Sub() Interlocked.Increment(notified)
            Dim sw = Diagnostics.Stopwatch.StartNew()
            filler.BeginFill("C:\fake", items, view, 0, 10, CultureInfo.InvariantCulture, New LookOptions())
            Dim elapsed = sw.ElapsedMilliseconds
            Dim tmp As ColumnValue = Nothing
            Dim immediateLookup = filler.TryGetValue(items(1), "tst.rank", tmp)
            ' Release and wait for completion.
            gate.Set()
            Dim finished = filler.WaitForIdleAsync(3000).GetAwaiter().GetResult()
            Dim afterA As ColumnValue = Nothing
            Dim gotA = filler.TryGetValue(items(1), "tst.rank", afterA)

            ' Now verify cancellation when a new BeginFill supersedes a blocked one.
            gate.Reset()
            Dim genBefore = filler.Generation
            filler.BeginFill("C:\fake", items, view, 0, 10, CultureInfo.InvariantCulture, New LookOptions())
            Threading.Thread.Sleep(30)
            filler.Cancel()
            Dim genAfter = filler.Generation
            Threading.Thread.Sleep(30)
            gate.Set()
            Dim stale As ColumnValue = Nothing
            Dim noStale = Not filler.TryGetValue(items(1), "tst.rank", stale)
            Check("columns:async-filler-nonblocking-and-cancel",
                  elapsed < 100 AndAlso Not immediateLookup AndAlso finished AndAlso gotA AndAlso
                  afterA.DisplayText = "10" AndAlso Volatile.Read(notified) >= 1 AndAlso
                  genAfter > genBefore AndAlso noStale,
                  $"elapsed={elapsed}ms fin={finished} gotA={gotA} notified={notified} noStale={noStale}")
        End Using
    End Sub

    Private Sub CheckPanelListRenderSortResize()
        Dim reg = ColumnProviderRegistry.CreateDefault()
        Dim vals As New Dictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase) From {
            {"alpha.txt", ColumnValue.FromNumber(30, "30")},
            {"beta.txt", ColumnValue.FromNumber(10, "10")},
            {"gamma.txt", ColumnValue.FromNumber(20, "20")}
        }
        Dim prov As New TestAsyncProvider("tst", "rank", ColumnValueKind.Number, Nothing, vals)
        reg.Register(prov)

        Dim list As New PanelList(Function(role) ThemePalette.FallbackBrush(role), "en")
        list.ColumnRegistry = reg
        list.CustomColumnValueLookup = Function(item, fid)
                                           Dim v As ColumnValue = Nothing
                                           Return If(String.Equals(fid, "tst.rank", StringComparison.OrdinalIgnoreCase) AndAlso vals.TryGetValue(item.Name, v), v, Nothing)
                                       End Function
        list.Measure(New Size(700, 400))
        list.Arrange(New Rect(0, 0, 700, 400))
        Dim items As New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("alpha.txt", 100, New DateTime(2026, 1, 1), False),
            New PanelItem("beta.txt", 200, New DateTime(2026, 1, 2), False),
            New PanelItem("gamma.txt", 300, New DateTime(2026, 1, 3), False)
        }
        list.SetItems(items)

        Dim view As New ColumnViewDef() With {
            .Id = "test-custom",
            .Columns = New List(Of ColumnSpec) From {
                New ColumnSpec(StandardColumnProvider.NameField, "col.name"),
                New ColumnSpec(StandardColumnProvider.ExtField, "col.ext"),
                New ColumnSpec("tst.rank", "", ColumnAlign.Right, 90)
            }
        }
        Dim changedEvents = 0
        AddHandler list.CustomViewChanged, Sub() changedEvents += 1
        list.SetCustomColumnView(view)
        list.SortByCustomField("tst.rank", False)
        Dim ascOrder = list.Items.Skip(1).Select(Function(i) i.Name).SequenceEqual({"beta.txt", "gamma.txt", "alpha.txt"})
        list.SortByCustomField("tst.rank")
        Dim descOrder = list.Items.Skip(1).Select(Function(i) i.Name).SequenceEqual({"alpha.txt", "gamma.txt", "beta.txt"})

        Dim rects = list.CustomColumnRects()
        Dim cellRank = list.CellText(1, 2)
        list.AutoFitColumn(2)
        Dim peer = TryCast(UIElementAutomationPeer.CreatePeerForElement(list), PanelListAutomationPeer)
        Dim colCount = If(peer Is Nothing, 0, peer.ColumnCount)

        Dim dv As New Media.DrawingVisual()
        Using dc = dv.RenderOpen()
            ' Trigger Arrange/Measure consistency; ensure no exception in custom column text/rect calculations.
            Dim border = list.BorderAt(rects(2).Left)
            Check("columns:panellist-render-sort-resize",
                  ascOrder AndAlso descOrder AndAlso cellRank = "30" AndAlso rects.Length = 3 AndAlso
                  colCount = 3 AndAlso changedEvents >= 3 AndAlso border >= 0,
                  $"asc={ascOrder} desc={descOrder} cell={cellRank} cols={colCount} events={changedEvents}")
        End Using

        ' A view with more columns than the four standard ones gives a screen reader every cell of a row.
        Dim cellsBefore = If(peer Is Nothing, 0, peer.RowPeer(1).GetChildren().Count)
        list.SetCustomColumnView(New ColumnViewDef() With {
            .Id = "test-wide",
            .Columns = New List(Of ColumnSpec) From {
                New ColumnSpec(StandardColumnProvider.NameField, "col.name"),
                New ColumnSpec(StandardColumnProvider.ExtField, "col.ext"),
                New ColumnSpec(StandardColumnProvider.SizeField, "col.size"),
                New ColumnSpec(StandardColumnProvider.ModifiedField, "col.date"),
                New ColumnSpec("tst.rank", "", ColumnAlign.Right, 90),
                New ColumnSpec("tst.rank", "", ColumnAlign.Right, 90)
            }
        })
        Dim wideRow = If(peer Is Nothing, Nothing, peer.RowPeer(1))
        wideRow?.InvalidatePeer()
        wideRow?.ResetChildrenCache()
        Dim wideCells = wideRow?.GetChildren()
        Check("columns:uia-cells-follow-the-view",
              cellsBefore = 3 AndAlso wideCells IsNot Nothing AndAlso wideCells.Count = 6 AndAlso
              wideRow.Cell(5).GetName() = list.CellText(1, 5) AndAlso list.CellText(1, 5) <> "",
              $"before={cellsBefore} wide={If(wideCells Is Nothing, 0, wideCells.Count)}")

        ' FILEDO-1894: at a large panel font in a narrow (640 DIP) panel, custom columns reuse MinNameWidth
        ' so Name keeps icon + padding + ~6 em (capped at 45% of width) while the other columns scale down.
        Dim narrowList As New PanelList(Function(role) ThemePalette.FallbackBrush(role), "en")
        narrowList.IconSource = Function(item) DirectCast(Nothing, Media.ImageSource)
        narrowList.Options = New LookOptions() With {.FontSize = 20}
        narrowList.Measure(New Size(640, 400))
        narrowList.Arrange(New Rect(0, 0, 640, 400))
        narrowList.SetCustomColumnView(New ColumnViewDef() With {
            .Id = "test-narrow",
            .Columns = New List(Of ColumnSpec) From {
                New ColumnSpec(StandardColumnProvider.NameField, "col.name"),
                New ColumnSpec(StandardColumnProvider.ExtField, "col.ext"),
                New ColumnSpec(StandardColumnProvider.SizeField, "col.size"),
                New ColumnSpec(StandardColumnProvider.ModifiedField, "col.date")
            }
        })
        Dim narrowCols = narrowList.CustomColumnRects()
        Dim narrowEm = LookOptions.FontDips(20)
        Dim narrowOh = narrowList.NameColumnOverhead()
        Dim narrowTotal = narrowCols(0).Width + narrowCols(1).Width + narrowCols(2).Width + narrowCols(3).Width
        Dim expectedMin = Math.Min(narrowOh + narrowEm * 6, Math.Round(narrowList.ActualWidth * 0.45))
        Check("columns:large-font-keeps-name-room",
              narrowCols(0).Width >= expectedMin - 0.5 AndAlso
              narrowCols(1).Width > 0 AndAlso narrowCols(2).Width > 0 AndAlso narrowCols(3).Width > 0 AndAlso
              narrowTotal <= narrowList.ActualWidth + 0.5,
              String.Format(CultureInfo.InvariantCulture,
                            "name={0:F0} oh={1:F0} em={2:F1} ext={3:F0} size={4:F0} date={5:F0}",
                            narrowCols(0).Width, narrowOh, narrowEm, narrowCols(1).Width, narrowCols(2).Width, narrowCols(3).Width))
    End Sub

    Private Sub CheckKeysAndWindowWiring(scratch As String)
        Dim dir = Path.Combine(scratch, "columns-win")
        Dim store As New SettingsStore(dir, "SELFTEST-PC")
        Dim w As New CommanderWindow(store) With {.AltGrDown = Function() False, .QuickSearchLayoutChar = Function(k) Nothing}
        Try
            Dim actCols = w.Actions.Find("view.columns")
            Dim actMenu = w.Actions.Find("view.columnMenu")
            Dim actComments = w.Actions.Find("view.comments")
            Dim liveOk = actCols IsNot Nothing AndAlso Not actCols.IsHeld AndAlso actCols.Milestone = 1 AndAlso actCols.CanRun AndAlso
                         actMenu IsNot Nothing AndAlso Not actMenu.IsHeld AndAlso actMenu.Milestone = 1 AndAlso actMenu.CanRun AndAlso
                         actComments IsNot Nothing AndAlso Not actComments.IsHeld AndAlso actComments.Milestone = 1 AndAlso actComments.CanRun

            Dim chords As KeyChord() = {
                KeyChord.Parse("Ctrl+1"), KeyChord.Parse("Ctrl+2"), KeyChord.Parse("Ctrl+3"), KeyChord.Parse("Ctrl+4"),
                KeyChord.Parse("Ctrl+5"), KeyChord.Parse("Ctrl+6"), KeyChord.Parse("Ctrl+7"), KeyChord.Parse("Ctrl+8"),
                KeyChord.Parse("Ctrl+9"), KeyChord.Parse("Ctrl+0"),
                KeyChord.Parse("Ctrl+Shift+1"), KeyChord.Parse("Ctrl+Shift+2"), KeyChord.Parse("Ctrl+Shift+3"), KeyChord.Parse("Ctrl+Shift+4")
            }
            Dim allSwitched = True
            For idx = 0 To chords.Length - 1
                Dim expected = w.ColumnViews.FindBySlot(idx + 1)
                w.HandleWindowKey(chords(idx).TriggerKey, chords(idx).Modifiers)
                If expected Is Nothing OrElse Not w.ActiveHost.IsColumnViewActive(expected.Id) Then
                    allSwitched = False
                End If
            Next

            ' Shift+F1 in TC opens column menu.
            Dim menuSeen As ContextMenu = Nothing
            w.OnColumnMenuForTest = Sub(m) menuSeen = m
            w.SetScheme(KeyScheme.TotalCommander)
            w.HandleWindowKey(Key.F1, ModifierKeys.Shift)
            Dim tcMenuOk = menuSeen IsNot Nothing AndAlso
                           menuSeen.Items.OfType(Of MenuItem)().Any(Function(mi) "folder-sizes".Equals(mi.Tag)) AndAlso
                           menuSeen.Items.OfType(Of MenuItem)().Any(Function(mi) "colmenu.more".Equals(mi.Tag))

            ' Alt+K in Norton/DOS opens column menu.
            menuSeen = Nothing
            w.SetScheme(KeyScheme.NortonDos)
            Dim altKId = w.Bindings.Resolve(KeyChord.Parse("Alt+K"))?.Id
            w.HandleWindowKey(Key.K, ModifierKeys.Alt)
            Dim ncMenuOk = altKId = "view.columnMenu" AndAlso menuSeen IsNot Nothing

            ' Ctrl+Shift+F2 toggles comments view; the loop above ended in it, so leave it first.
            w.SetScheme(KeyScheme.TotalCommander)
            w.ActiveHost.SetViewMode(PanelViewMode.Full)
            w.HandleWindowKey(Key.F2, ModifierKeys.Control Or ModifierKeys.Shift)
            Dim commentsOn = w.ActiveHost.IsColumnViewActive("comments")
            w.HandleWindowKey(Key.F2, ModifierKeys.Control Or ModifierKeys.Shift)
            Dim commentsOff = Not w.ActiveHost.IsColumnViewActive("comments") AndAlso w.ActiveHost.View.List.ViewMode = PanelViewMode.Full

            ' Per-view sort preference persists across view switch and settings reload.
            w.HandleWindowKey(Key.D1, ModifierKeys.Control)
            w.ActiveHost.View.List.SortByCustomField(StandardColumnProvider.SizeField, True)
            Dim reloaded = ColumnViewStore.Load(New SettingsStore(dir, "SELFTEST-PC").SharedPart)
            Dim slot1 = reloaded.FindById("folder-sizes")
            Dim persisted = slot1 IsNot Nothing AndAlso slot1.SortFieldId = StandardColumnProvider.SizeField AndAlso slot1.SortDescending

            Check("columns:keys-and-window-wiring",
                  liveOk AndAlso allSwitched AndAlso tcMenuOk AndAlso ncMenuOk AndAlso commentsOn AndAlso commentsOff AndAlso persisted,
                  $"live={liveOk} sw={allSwitched} tcM={tcMenuOk} ncM={ncMenuOk} cOn={commentsOn} cOff={commentsOff} p={persisted}")
        Finally
            w.OnColumnMenuForTest = Nothing
            w.Close()
        End Try
    End Sub

End Module
