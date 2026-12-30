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
        CheckCrossRefreshCacheAndSingleFileRecompute(scratch)
        CheckDriveMediaPolicyAndParallelFill()
        CheckSortThrottleDuringSlowFill()
        CheckRawCompareTenThousandRowsAndParity()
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

    Private NotInheritable Class CountingCacheProvider
        Implements IColumnProvider

        Private ReadOnly _field As ColumnFieldDef
        Public Calls As Integer
        Public LastNames As New Collections.Concurrent.ConcurrentQueue(Of String)()

        Public Sub New(id As String, fieldName As String)
            _field = New ColumnFieldDef(id, fieldName, "", "Cached", ColumnValueKind.Text, ColumnAlign.Left, 100, True)
        End Sub

        Public ReadOnly Property ProviderId As String Implements IColumnProvider.ProviderId
            Get
                Return _field.ProviderId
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
            ct.ThrowIfCancellationRequested()
            Interlocked.Increment(Calls)
            LastNames.Enqueue(item.Name)
            Return ColumnValue.FromText(item.Name & ":" & item.Size.ToString(CultureInfo.InvariantCulture) & ":" & item.Modified.Ticks.ToString(CultureInfo.InvariantCulture))
        End Function
    End Class

    Private NotInheritable Class ConcurrencyProbeProvider
        Implements IColumnProvider

        Private ReadOnly _field As ColumnFieldDef
        Private ReadOnly _overlapLatch As CountdownEvent
        Private ReadOnly _gate As ManualResetEventSlim
        Public InFlight As Integer
        Public MaxInFlight As Integer
        Public Started As Integer
        Public Cancelled As Integer

        Public Sub New(id As String, fieldName As String,
                       Optional overlapLatch As CountdownEvent = Nothing,
                       Optional gate As ManualResetEventSlim = Nothing)
            _field = New ColumnFieldDef(id, fieldName, "", "Probe", ColumnValueKind.Text, ColumnAlign.Left, 90, True)
            _overlapLatch = overlapLatch
            _gate = gate
        End Sub

        Public ReadOnly Property ProviderId As String Implements IColumnProvider.ProviderId
            Get
                Return _field.ProviderId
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
            Interlocked.Increment(Started)
            Dim cur = Interlocked.Increment(InFlight)
            While True
                Dim prev = Volatile.Read(MaxInFlight)
                If cur <= prev OrElse Interlocked.CompareExchange(MaxInFlight, cur, prev) = prev Then Exit While
            End While
            Try
                If _overlapLatch IsNot Nothing AndAlso Not _overlapLatch.IsSet Then
                    Try
                        _overlapLatch.Signal()
                    Catch ex As InvalidOperationException
                    End Try
                    _overlapLatch.Wait(400, ct)
                End If
                If _gate IsNot Nothing Then _gate.Wait(ct)
                ct.ThrowIfCancellationRequested()
                Return ColumnValue.FromText("v:" & item.Name)
            Catch ex As OperationCanceledException
                Interlocked.Increment(Cancelled)
                Throw
            Finally
                Interlocked.Decrement(InFlight)
            End Try
        End Function
    End Class

    Private Sub CheckCrossRefreshCacheAndSingleFileRecompute(scratch As String)
        Dim prov As New CountingCacheProvider("cch", "val")
        Dim reg = ColumnProviderRegistry.CreateDefault(Function() Nothing)
        reg.Register(prov)

        Dim view As New ColumnViewDef() With {
            .Id = "test-cache",
            .Columns = New List(Of ColumnSpec) From {
                New ColumnSpec(StandardColumnProvider.NameField, "col.name"),
                New ColumnSpec("cch.val", "", ColumnAlign.Left, 120)
            }
        }
        Dim baseTime As New DateTime(2026, 6, 1, 12, 0, 0)
        Dim items As New List(Of PanelItem)()
        For i = 0 To 19
            items.Add(New PanelItem($"f{i:D2}.txt", 100 + i, baseTime.AddSeconds(i), False))
        Next

        Dim opts As New LookOptions() With {.ShortYear = False}
        Using filler As New ColumnValueFiller(reg, Function(p) ColumnDriveMediaKind.LocalHdd)
            ' 1. Initial fill computes all 20 items.
            filler.BeginFill("C:\cache-test", items, view, 0, 20, CultureInfo.InvariantCulture, opts)
            Dim fin1 = filler.WaitForIdleAsync(3000).GetAwaiter().GetResult()
            Dim calls1 = Volatile.Read(prov.Calls)

            ' 2. Change size on 1 file: only that 1 file is recomputed; unchanged 19 are available immediately.
            Interlocked.Exchange(prov.Calls, 0)
            prov.LastNames = New Collections.Concurrent.ConcurrentQueue(Of String)()
            Dim itemsSizeChanged = New List(Of PanelItem)(items)
            itemsSizeChanged(5) = New PanelItem("f05.txt", 999, baseTime.AddSeconds(5), False)
            filler.BeginFill("C:\cache-test", itemsSizeChanged, view, 0, 20, CultureInfo.InvariantCulture, opts)
            Dim imm0 As ColumnValue = Nothing
            Dim immHit = filler.TryGetValue(itemsSizeChanged(0), "cch.val", imm0)
            Dim fin2 = filler.WaitForIdleAsync(3000).GetAwaiter().GetResult()
            Dim calls2 = Volatile.Read(prov.Calls)
            Dim list2 = prov.LastNames.ToArray()
            Dim updated5 As ColumnValue = Nothing
            Dim got5 = filler.TryGetValue(itemsSizeChanged(5), "cch.val", updated5)

            ' 3. Change mtime on 1 file: only that 1 file is recomputed.
            Interlocked.Exchange(prov.Calls, 0)
            prov.LastNames = New Collections.Concurrent.ConcurrentQueue(Of String)()
            Dim itemsMtimeChanged = New List(Of PanelItem)(itemsSizeChanged)
            itemsMtimeChanged(12) = New PanelItem("f12.txt", 112, baseTime.AddHours(2), False)
            filler.BeginFill("C:\cache-test", itemsMtimeChanged, view, 0, 20, CultureInfo.InvariantCulture, opts)
            Dim fin3 = filler.WaitForIdleAsync(3000).GetAwaiter().GetResult()
            Dim calls3 = Volatile.Read(prov.Calls)
            Dim list3 = prov.LastNames.ToArray()

            ' 4. Change formatting option (ShortYear): all 20 recomputed.
            Interlocked.Exchange(prov.Calls, 0)
            Dim optsShort As New LookOptions() With {.ShortYear = True}
            filler.BeginFill("C:\cache-test", itemsMtimeChanged, view, 0, 20, CultureInfo.InvariantCulture, optsShort)
            Dim fin4 = filler.WaitForIdleAsync(3000).GetAwaiter().GetResult()
            Dim calls4 = Volatile.Read(prov.Calls)

            ' 5. Real descript.ion invalidation for filedo.comment.
            Dim descDir = Path.Combine(scratch, "cache-desc")
            Directory.CreateDirectory(descDir)
            File.WriteAllText(Path.Combine(descDir, "a.txt"), "aaa")
            File.WriteAllText(Path.Combine(descDir, "b.txt"), "bbb")
            Dim descPath = Path.Combine(descDir, "descript.ion")
            File.WriteAllText(descPath, "a.txt First" & vbCrLf & "b.txt Beta")
            Dim descItems = New List(Of PanelItem) From {
                New PanelItem("a.txt", 3, baseTime, False),
                New PanelItem("b.txt", 3, baseTime, False)
            }
            Dim descView As New ColumnViewDef() With {
                .Id = "test-comment",
                .Columns = New List(Of ColumnSpec) From {
                    New ColumnSpec(StandardColumnProvider.NameField, "col.name"),
                    New ColumnSpec("filedo.comment", "", ColumnAlign.Left, 150)
                }
            }
            filler.BeginFill(descDir, descItems, descView, 0, 10, CultureInfo.InvariantCulture, opts)
            Dim descFin1 = filler.WaitForIdleAsync(3000).GetAwaiter().GetResult()
            Dim c1 As ColumnValue = Nothing
            filler.TryGetValue(descItems(0), "filedo.comment", c1)

            File.WriteAllText(descPath, "a.txt Updated note" & vbCrLf & "b.txt Beta")
            File.SetLastWriteTimeUtc(descPath, DateTime.UtcNow.AddSeconds(5))
            filler.BeginFill(descDir, descItems, descView, 0, 10, CultureInfo.InvariantCulture, opts)
            Dim descFin2 = filler.WaitForIdleAsync(3000).GetAwaiter().GetResult()
            Dim c2 As ColumnValue = Nothing
            filler.TryGetValue(descItems(0), "filedo.comment", c2)

            Dim ok = fin1 AndAlso calls1 = 20 AndAlso
                     fin2 AndAlso immHit AndAlso calls2 = 1 AndAlso list2.Length = 1 AndAlso list2(0) = "f05.txt" AndAlso
                     got5 AndAlso updated5.DisplayText.StartsWith("f05.txt:999:", StringComparison.Ordinal) AndAlso
                     fin3 AndAlso calls3 = 1 AndAlso list3.Length = 1 AndAlso list3(0) = "f12.txt" AndAlso
                     fin4 AndAlso calls4 = 20 AndAlso
                     descFin1 AndAlso c1 IsNot Nothing AndAlso c1.DisplayText = "First" AndAlso
                     descFin2 AndAlso c2 IsNot Nothing AndAlso c2.DisplayText = "Updated note"
            Check("columns:cross-refresh-cache-recompute", ok,
                  $"c1={calls1} c2={calls2}({String.Join(",", list2)}) immHit={immHit} c3={calls3}({String.Join(",", list3)}) c4={calls4} desc='{c1?.DisplayText}'->'{c2?.DisplayText}'")
        End Using
    End Sub

    Private Sub CheckDriveMediaPolicyAndParallelFill()
        Dim policyOk = ColumnDriveMediaDetector.WorkerCountFor(ColumnDriveMediaKind.LocalSsd) = 4 AndAlso
                       ColumnDriveMediaDetector.WorkerCountFor(ColumnDriveMediaKind.LocalHdd) = 1 AndAlso
                       ColumnDriveMediaDetector.WorkerCountFor(ColumnDriveMediaKind.Network) = 1 AndAlso
                       ColumnDriveMediaDetector.WorkerCountFor(ColumnDriveMediaKind.Removable) = 1 AndAlso
                       ColumnDriveMediaDetector.WorkerCountFor(ColumnDriveMediaKind.Virtual) = 1 AndAlso
                       ColumnDriveMediaDetector.WorkerCountFor(ColumnDriveMediaKind.Unknown) = 1

        Dim detectOk = ColumnDriveMediaDetector.Detect("\\server\share\dir") = ColumnDriveMediaKind.Network AndAlso
                       ColumnDriveMediaDetector.Detect("\\?\UNC\server\share\dir") = ColumnDriveMediaKind.Network AndAlso
                       ColumnDriveMediaDetector.Detect("working-list:x") = ColumnDriveMediaKind.Virtual AndAlso
                       ColumnDriveMediaDetector.Detect("archive:C:\a.zip") = ColumnDriveMediaKind.Virtual AndAlso
                       ColumnDriveMediaDetector.Detect("") = ColumnDriveMediaKind.Unknown AndAlso
                       [Enum].IsDefined(GetType(ColumnDriveMediaKind), ColumnDriveMediaDetector.Detect(Path.GetTempPath()))

        Dim view As New ColumnViewDef() With {
            .Id = "test-par",
            .Columns = New List(Of ColumnSpec) From {
                New ColumnSpec(StandardColumnProvider.NameField, "col.name"),
                New ColumnSpec("prb.val", "", ColumnAlign.Left, 100)
            }
        }
        Dim items As New List(Of PanelItem)()
        For i = 0 To 39
            items.Add(New PanelItem($"p{i:D2}.dat", 10 + i, New DateTime(2026, 2, 1), False))
        Next

        ' Sequential (HDD) run.
        Dim hddProv As New ConcurrencyProbeProvider("prb", "val")
        Dim hddReg = ColumnProviderRegistry.CreateDefault(Function() Nothing)
        hddReg.Register(hddProv)
        Dim hddVals As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Dim hddFin = False
        Using hddFiller As New ColumnValueFiller(hddReg, Function(p) ColumnDriveMediaKind.LocalHdd)
            hddFiller.BeginFill("C:\hdd-test", items, view, 0, 40, CultureInfo.InvariantCulture, New LookOptions())
            hddFin = hddFiller.WaitForIdleAsync(4000).GetAwaiter().GetResult()
            For Each it In items
                Dim v As ColumnValue = Nothing
                If hddFiller.TryGetValue(it, "prb.val", v) Then hddVals(it.Name) = v.DisplayText
            Next
        End Using

        ' Parallel (SSD) run with overlap latch proving concurrent execution.
        Dim latch As New CountdownEvent(2)
        Dim ssdProv As New ConcurrencyProbeProvider("prb", "val", overlapLatch:=latch)
        Dim ssdReg = ColumnProviderRegistry.CreateDefault(Function() Nothing)
        ssdReg.Register(ssdProv)
        Dim ssdVals As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Dim ssdFin = False
        Using ssdFiller As New ColumnValueFiller(ssdReg, Function(p) ColumnDriveMediaKind.LocalSsd)
            ssdFiller.BeginFill("C:\ssd-test", items, view, 0, 40, CultureInfo.InvariantCulture, New LookOptions())
            ssdFin = ssdFiller.WaitForIdleAsync(4000).GetAwaiter().GetResult()
            For Each it In items
                Dim v As ColumnValue = Nothing
                If ssdFiller.TryGetValue(it, "prb.val", v) Then ssdVals(it.Name) = v.DisplayText
            Next
        End Using

        Dim parityOk = hddVals.Count = items.Count AndAlso ssdVals.Count = items.Count AndAlso
                       items.All(Function(it) hddVals(it.Name) = "v:" & it.Name AndAlso hddVals(it.Name) = ssdVals(it.Name))

        ' Cancellation under 4 workers using fresh items not in cache.
        Dim gate As New ManualResetEventSlim(False)
        Dim cancelProv As New ConcurrencyProbeProvider("prb", "val", gate:=gate)
        Dim cancelReg = ColumnProviderRegistry.CreateDefault(Function() Nothing)
        cancelReg.Register(cancelProv)
        Dim cancelItems As New List(Of PanelItem)()
        For i = 0 To 15
            cancelItems.Add(New PanelItem($"cancel_{i:D2}.dat", 50 + i, New DateTime(2026, 3, 1), False))
        Next
        Dim cancelOk = False
        Using cancelFiller As New ColumnValueFiller(cancelReg, Function(p) ColumnDriveMediaKind.LocalSsd)
            cancelFiller.BeginFill("C:\cancel-ssd", cancelItems, view, 0, 16, CultureInfo.InvariantCulture, New LookOptions())
            Dim sw = Diagnostics.Stopwatch.StartNew()
            While Volatile.Read(cancelProv.Started) < 2 AndAlso sw.ElapsedMilliseconds < 2000
                Threading.Thread.Sleep(5)
            End While
            Dim startedBefore = Volatile.Read(cancelProv.Started)
            cancelFiller.Cancel()
            gate.Set()
            Dim idleAfter = cancelFiller.WaitForIdleAsync(3000).GetAwaiter().GetResult()
            Dim noneVisible = cancelItems.All(Function(it)
                                                  Dim tmp As ColumnValue = Nothing
                                                  Return Not cancelFiller.TryGetValue(it, "prb.val", tmp)
                                              End Function)
            cancelOk = startedBefore >= 2 AndAlso idleAfter AndAlso Not cancelFiller.IsBusy AndAlso
                       Volatile.Read(cancelProv.Cancelled) >= 1 AndAlso noneVisible
        End Using

        Check("columns:media-policy-and-parallel-fill",
              policyOk AndAlso detectOk AndAlso hddFin AndAlso hddProv.MaxInFlight = 1 AndAlso
              ssdFin AndAlso ssdProv.MaxInFlight >= 2 AndAlso ssdProv.MaxInFlight <= 4 AndAlso
              parityOk AndAlso cancelOk,
              $"policy={policyOk} detect={detectOk} hddMax={hddProv.MaxInFlight} ssdMax={ssdProv.MaxInFlight} parity={parityOk} cancel={cancelOk}")
    End Sub

    Private Sub PumpDispatcher()
        Dim frame As New System.Windows.Threading.DispatcherFrame()
        System.Windows.Threading.Dispatcher.CurrentDispatcher.BeginInvoke(
            System.Windows.Threading.DispatcherPriority.ContextIdle,
            Sub() frame.Continue = False)
        System.Windows.Threading.Dispatcher.PushFrame(frame)
    End Sub

    Private NotInheritable Class SlowPacedAsyncProvider
        Implements IColumnProvider

        Private ReadOnly _field As ColumnFieldDef
        Private ReadOnly _values As Dictionary(Of String, ColumnValue)
        Private ReadOnly _delayPerItemMs As Integer

        Public Sub New(id As String, fieldName As String, delayPerItemMs As Integer,
                       values As Dictionary(Of String, ColumnValue))
            _field = New ColumnFieldDef(id, fieldName, "", "Slow Rank", ColumnValueKind.Number, ColumnAlign.Right, 90, True)
            _delayPerItemMs = delayPerItemMs
            _values = values
        End Sub

        Public ReadOnly Property ProviderId As String Implements IColumnProvider.ProviderId
            Get
                Return _field.ProviderId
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
            If _delayPerItemMs > 0 Then
                ct.WaitHandle.WaitOne(_delayPerItemMs)
            End If
            ct.ThrowIfCancellationRequested()
            Dim v As ColumnValue = Nothing
            If _values.TryGetValue(item.Name, v) Then Return v
            Return ColumnValue.EmptyValue()
        End Function
    End Class

    Private Sub CheckSortThrottleDuringSlowFill()
        Const fileCount As Integer = 28
        Dim vals As New Dictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase)
        Dim items As New List(Of PanelItem)(fileCount + 1) From {PanelItem.Parent()}
        Dim baseDate As New DateTime(2026, 6, 1, 12, 0, 0)
        For i = 0 To fileCount - 1
            Dim name = $"f{i:D2}.txt"
            items.Add(New PanelItem(name, 100 + i, baseDate.AddMinutes(i), False))
            Dim rank = fileCount - 1 - i
            vals(name) = ColumnValue.FromNumber(rank, rank.ToString(CultureInfo.InvariantCulture))
        Next

        Dim prov As New SlowPacedAsyncProvider("slw", "rank", 45, vals)
        Dim reg = ColumnProviderRegistry.CreateDefault(Function() Nothing)
        reg.Register(prov)

        Dim colView As New ColumnViewDef() With {
            .Id = "test-throttle",
            .SortFieldId = "slw.rank",
            .SortDescending = False,
            .Columns = New List(Of ColumnSpec) From {
                New ColumnSpec(StandardColumnProvider.NameField, "col.name"),
                New ColumnSpec("slw.rank", "", ColumnAlign.Right, 90)
            }
        }

        Dim view As New PanelView(Function(role) ThemePalette.FallbackBrush(role), "en")
        view.Measure(New Size(700, 400))
        view.Arrange(New Rect(0, 0, 700, 400))
        view.Folder = "C:\slow-fill"
        view.List.ColumnRegistry = reg
        Dim fillDone = 0
        Using filler As New ColumnValueFiller(reg, Function(p) ColumnDriveMediaKind.LocalHdd)
            AddHandler filler.FillCompleted, Sub() Volatile.Write(fillDone, 1)
            view.ColumnFiller = filler
            view.List.SetItems(items)
            view.List.SetCustomColumnView(colView)
            view.ResetColumnSortStats()
            view.List.ResetCustomValuesStats()

            Dim sw = Diagnostics.Stopwatch.StartNew()
            view.TriggerColumnFill()
            While (Volatile.Read(fillDone) = 0 OrElse filler.IsBusy) AndAlso sw.ElapsedMilliseconds < 8000
                PumpDispatcher()
                Threading.Thread.Sleep(10)
            End While
            PumpDispatcher()
            sw.Stop()

            Dim elapsedMs = sw.ElapsedMilliseconds
            Dim notifyCount = view.ColumnNotifyCount
            Dim midSorts = view.ColumnMidFillSortCount
            Dim finalSorts = view.ColumnCompletionSortCount
            Dim listResorts = view.List.CustomValuesResortCount
            Dim expectedAsc = Enumerable.Range(0, fileCount).Reverse().Select(Function(i) $"f{i:D2}.txt").ToList()
            Dim actualAsc = view.List.Items.Skip(1).Select(Function(it) it.Name).ToList()
            Dim sortedAsc = actualAsc.SequenceEqual(expectedAsc)

            ' Sort-change reset flips order cleanly.
            view.List.SortByCustomField("slw.rank", True)
            Dim expectedDesc = Enumerable.Range(0, fileCount).Select(Function(i) $"f{i:D2}.txt").ToList()
            Dim sortedDesc = view.List.Items.Skip(1).Select(Function(it) it.Name).SequenceEqual(expectedDesc)

            Dim ok = elapsedMs >= 1100 AndAlso
                     notifyCount >= 10 AndAlso
                     midSorts >= 1 AndAlso CLng(midSorts) * 500L <= elapsedMs + 50L AndAlso
                     finalSorts = 1 AndAlso
                     listResorts = midSorts + finalSorts AndAlso
                     sortedAsc AndAlso sortedDesc
            Check("columns:sort-throttle-during-slow-fill", ok,
                  $"elapsed={elapsedMs}ms notify={notifyCount} mid={midSorts} final={finalSorts} listResorts={listResorts} asc={sortedAsc} desc={sortedDesc}")
        End Using
    End Sub

    Private Sub CheckRawCompareTenThousandRowsAndParity()
        Dim reg = ColumnProviderRegistry.CreateDefault(Function() Nothing)
        Dim aliasVals As New Dictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase) From {
            {"a.txt", ColumnValue.FromNumber(10, "10")},
            {"b.txt", ColumnValue.FromNumber(2, "2")}
        }
        reg.Register(New TestAsyncProvider("addon.ali", "score", ColumnValueKind.Number, Nothing, aliasVals))

        Dim makeList = Function(items As List(Of PanelItem), lookup As Func(Of PanelItem, String, ColumnValue)) As PanelList
                           Dim l As New PanelList(Function(role) ThemePalette.FallbackBrush(role), "en")
                           l.ColumnRegistry = reg
                           l.CustomColumnValueLookup = lookup
                           l.SetItems(New List(Of PanelItem)(items))
                           l.SetCustomColumnView(New ColumnViewDef() With {
                               .Id = "test-raw-cmp",
                               .Columns = New List(Of ColumnSpec) From {
                                   New ColumnSpec(StandardColumnProvider.NameField, "col.name"),
                                   New ColumnSpec(StandardColumnProvider.ExtField, "col.ext"),
                                   New ColumnSpec(StandardColumnProvider.SizeField, "col.size"),
                                   New ColumnSpec(StandardColumnProvider.ModifiedField, "col.date"),
                                   New ColumnSpec("addon.ali.score", "", ColumnAlign.Right, 80)
                               }
                           })
                           Return l
                       End Function

        Dim baseDate As New DateTime(2026, 5, 1, 8, 0, 0)
        ' Part A: Edge parity (folders, duplicate sizes/dates, DateTime.MinValue, empty/natural ext, aliased custom field).
        Dim stdEdgeItems As New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("DirB", 0, baseDate.AddDays(1), True),
            New PanelItem("DirA", 0, baseDate.AddDays(1), True),
            New PanelItem("zeta.x10", 500, baseDate.AddMinutes(5), False),
            New PanelItem("alpha.x2", 500, baseDate.AddMinutes(5), False),
            New PanelItem("beta.txt", 100, baseDate.AddMinutes(1), False),
            New PanelItem("gamma.doc", 9999, baseDate.AddMinutes(9), False)
        }
        Dim stdEdgeOk = True
        Dim edgeDetail = ""
        Dim stdPairs = New (FieldId As String, Col As PanelColumn)() {
            (StandardColumnProvider.NameField, PanelColumn.Name),
            (StandardColumnProvider.ExtField, PanelColumn.Ext),
            (StandardColumnProvider.SizeField, PanelColumn.Size),
            (StandardColumnProvider.ModifiedField, PanelColumn.Modified)
        }
        For Each pair In stdPairs
            For Each desc In {False, True}
                Dim lst = makeList(stdEdgeItems, Nothing)
                lst.SortByCustomField(pair.FieldId, desc)
                Dim expected = PanelSort.SortList(New List(Of PanelItem)(stdEdgeItems), New PanelSort(pair.Col, desc))
                If Not lst.Items.SequenceEqual(expected) Then
                    stdEdgeOk = False
                    edgeDetail = $"{pair.FieldId}:desc={desc}"
                    Exit For
                End If
            Next
            If Not stdEdgeOk Then Exit For
        Next

        ' DateTime.MinValue and empty Ext sort after valid/non-empty values (matching ColumnValue.Compare).
        Dim nullEdgeItems As New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("noext", 20, DateTime.MinValue, False),
            New PanelItem("valid.x10", 10, baseDate.AddMinutes(2), False),
            New PanelItem("earlier.x2", 30, baseDate.AddMinutes(1), False)
        }
        Dim nullEdgeList = makeList(nullEdgeItems, Nothing)
        nullEdgeList.SortByCustomField(StandardColumnProvider.ModifiedField, False)
        Dim minDateLast = nullEdgeList.Items.Skip(1).Select(Function(it) it.Name).SequenceEqual({"earlier.x2", "valid.x10", "noext"})
        nullEdgeList.SortByCustomField(StandardColumnProvider.ExtField, False)
        Dim emptyExtLast = nullEdgeList.Items.Skip(1).Select(Function(it) it.Name).SequenceEqual({"earlier.x2", "valid.x10", "noext"})

        ' Aliased custom field "ali.score" resolves to canonical "addon.ali.score" once with numeric compare.
        Dim aliasItems As New List(Of PanelItem) From {
            PanelItem.Parent(),
            New PanelItem("a.txt", 10, baseDate, False),
            New PanelItem("b.txt", 20, baseDate, False)
        }
        Dim aliasList = makeList(aliasItems, Function(item, fid)
                                                 Dim v As ColumnValue = Nothing
                                                 If String.Equals(fid, "addon.ali.score", StringComparison.OrdinalIgnoreCase) AndAlso aliasVals.TryGetValue(item.Name, v) Then Return v
                                                 Return Nothing
                                             End Function)
        aliasList.SortByCustomField("ali.score", False)
        Dim aliasOk = aliasList.Items.Skip(1).Select(Function(it) it.Name).SequenceEqual({"b.txt", "a.txt"})

        ' Part B: 10,000-row performance and exact parity with PanelSort.SortList.
        Dim exts = {"txt", "log", "bin", "jpg", "doc", "x2", "x10", "cs", "vb", "go"}
        Dim rows10k As New List(Of PanelItem)(10000) From {PanelItem.Parent()}
        For i = 1 To 40
            rows10k.Add(New PanelItem($"folder_{i:D3}", 0, baseDate.AddSeconds(i * 17), True))
        Next
        For i = rows10k.Count To 9999
            Dim sz = CLng(((i * 7919) Mod 1500)) * 1024L
            Dim dt = baseDate.AddSeconds((i * 31) Mod 10000)
            Dim ext = exts(i Mod exts.Length)
            rows10k.Add(New PanelItem($"item_{i:D5}.{ext}", sz, dt, False))
        Next

        ' Warm up JIT.
        Dim warmList = makeList(stdEdgeItems, Nothing)
        warmList.SortByCustomField(StandardColumnProvider.SizeField, False)
        warmList.SortByCustomField(StandardColumnProvider.ModifiedField, False)
        warmList.SortByCustomField(StandardColumnProvider.ExtField, False)

        Dim lookupCalls = 0
        Dim bigList = makeList(rows10k, Function(item, fid)
                                            Interlocked.Increment(lookupCalls)
                                            Return Nothing
                                        End Function)

        Dim swSize = Diagnostics.Stopwatch.StartNew()
        bigList.SortByCustomField(StandardColumnProvider.SizeField, False)
        swSize.Stop()
        Dim sizeMs = swSize.ElapsedMilliseconds
        Dim sizeParity = bigList.Items.SequenceEqual(PanelSort.SortList(New List(Of PanelItem)(rows10k), New PanelSort(PanelColumn.Size, False)))

        Dim swMod = Diagnostics.Stopwatch.StartNew()
        bigList.SortByCustomField(StandardColumnProvider.ModifiedField, False)
        swMod.Stop()
        Dim modMs = swMod.ElapsedMilliseconds
        Dim modParity = bigList.Items.SequenceEqual(PanelSort.SortList(New List(Of PanelItem)(rows10k), New PanelSort(PanelColumn.Modified, False)))

        bigList.SortByCustomField(StandardColumnProvider.ExtField, False)
        Dim extParity = bigList.Items.SequenceEqual(PanelSort.SortList(New List(Of PanelItem)(rows10k), New PanelSort(PanelColumn.Ext, False)))
        Dim zeroLookups = (Volatile.Read(lookupCalls) = 0)

        Dim ok = stdEdgeOk AndAlso minDateLast AndAlso emptyExtLast AndAlso aliasOk AndAlso
                 sizeParity AndAlso modParity AndAlso extParity AndAlso zeroLookups AndAlso
                 sizeMs < 45 AndAlso modMs < 45
        Check("columns:raw-compare-10k-and-parity", ok,
              $"edge={stdEdgeOk}({edgeDetail}) minDate={minDateLast} emptyExt={emptyExtLast} alias={aliasOk} sizeMs={sizeMs} modMs={modMs} parity={sizeParity}/{modParity}/{extParity} lookups={lookupCalls}")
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
