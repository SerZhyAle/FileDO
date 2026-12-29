Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.RegularExpressions

' FILEDO-1320: the usage statistics model. Also run alone by tests/check-commander-statistics.ps1.
Public Module SelfTestUsageStatistics

    Public Sub Run()
        Dim folder = Path.Combine(Path.GetTempPath(), "filedo-statistics-" & Guid.NewGuid().ToString("N"))
        Directory.CreateDirectory(folder)
        Try
            Rows(folder)
            ViewRows()
        Finally
            Directory.Delete(folder, True)
        End Try
    End Sub

    Private Sub Rows(folder As String)
        Dim day = New DateTime(2026, 12, 20, 12, 0, 0)
        Dim clock As Func(Of DateTime) = Function() day
        Dim word As String = Nothing
        Dim file = Path.Combine(folder, "statistics.local")
        Dim store As New UsageStatistics(file, Function() word, "2612240000", clock)

        SelfTest.Check("statistics:default-full", UsageStatistics.ModeOf(Nothing) = StatisticsMode.Full AndAlso
                       UsageStatistics.ModeOf("loud") = StatisticsMode.Full AndAlso UsageStatistics.ModeOf("off") = StatisticsMode.Off AndAlso
                       UsageStatistics.ModeOf("basic") = StatisticsMode.Basic)
        SelfTest.Check("statistics:file-beside-temp-settings", UsageStatistics.FileFor(folder) = file)

        word = "off"
        AddAll(store)
        SelfTest.Check("statistics:off-writes-nothing", store.Flush() AndAlso Not IO.File.Exists(file))

        word = "basic"
        AddAll(store)
        store.Flush()
        Dim totals = store.Snapshot().Totals()
        SelfTest.Check("statistics:basic-main-figures", totals.Starts = 1 AndAlso totals.ActiveSeconds = 5 AndAlso totals.Items = 3 AndAlso
                       totals.Runs("copy.done") = 1 AndAlso totals.Runs("delete.failed") = 1)
        SelfTest.Check("statistics:basic-no-detail", totals.Actions.Count = 0 AndAlso totals.RunSeconds.Count = 0 AndAlso totals.Launches.Count = 0 AndAlso
                       Not IO.File.ReadAllText(file).Contains("files.copy"))

        word = Nothing
        day = day.AddDays(1)
        AddAll(store)
        day = day.AddDays(1)
        AddAll(store)
        SelfTest.Check("statistics:snapshot-holds-unwritten", store.Snapshot().Days.Count = 3)
        store.Flush()
        totals = store.Snapshot().Totals()
        SelfTest.Check("statistics:full-detail", totals.Actions("files.copy") = 2 AndAlso totals.Actions("user") = 2 AndAlso
                       totals.Actions("button") = 2 AndAlso totals.Actions("prog.scenario") = 2 AndAlso
                       totals.RunSeconds("copy") = 4 AndAlso totals.Launches("Program") = 2)
        CheckNoNames(file)

        store.TrimBefore(New DateTime(2026, 12, 21, 23, 59, 0))
        Dim data = store.Snapshot()
        SelfTest.Check("statistics:trim-keeps-the-day", data.Days.Count = 2 AndAlso data.Days.ContainsKey("2026-12-21") AndAlso
                       data.CountingSince = "2026-12-21")
        SelfTest.Check("statistics:trim-keeps-baseline", data.FirstStart = "2026-12-20" AndAlso data.FirstVersion = "2612240000")

        ' A second window that counted before the trim does not bring the trimmed day back.
        Dim late As New UsageStatistics(file, Function() Nothing, "2612240000", Function() New DateTime(2026, 12, 20))
        late.Add(UsageStatistics.Start())
        late.Flush()
        SelfTest.Check("statistics:trimmed-day-stays-out", store.Snapshot().Days.Count = 2)

        store.Reset()
        data = store.Snapshot()
        SelfTest.Check("statistics:reset", data.Days.Count = 0 AndAlso data.FirstStart = "2026-12-20" AndAlso data.CountingSince = "2026-12-22")

        Dim writers = Enumerable.Range(0, 2).Select(
            Function(n) Task.Run(Sub()
                                     Dim own As New UsageStatistics(file, Function() Nothing, "1", clock)
                                     For i = 1 To 25
                                         own.Add(UsageStatistics.Start())
                                         own.Flush()
                                     Next
                                     ' What a busy moment left in memory.
                                     For i = 1 To 20
                                         If own.Flush() Then Exit For
                                     Next
                                 End Sub)).ToArray()
        Task.WaitAll(writers)
        SelfTest.Check("statistics:two-writers", store.Snapshot().Totals().Starts = 50, store.Snapshot().Totals().Starts.ToString())

        IO.File.WriteAllText(file, "{ not json")
        SelfTest.Check("statistics:broken-reads-empty", store.Snapshot().Days.Count = 0)
        store.Add(UsageStatistics.Start())
        SelfTest.Check("statistics:broken-is-rewritten", store.Flush() AndAlso store.Snapshot().Totals().Starts = 1)

        IO.File.WriteAllText(file, "{""Version"":2}")
        store.Add(UsageStatistics.Start())
        SelfTest.Check("statistics:newer-file-left-alone", Not store.Flush() AndAlso IO.File.ReadAllText(file) = "{""Version"":2}")

        ' Read-only target: Read succeeds, AtomicFile.WriteAllBytes fails, failure is logged, pending counts are kept, no .tmp file leaks, and next Flush writes them.
        Dim beforeLocked As Byte()
        Dim logged As New List(Of String)()
        Dim savedSink = CommanderAppData.SaveFailureSink
        Try
            IO.File.WriteAllText(file, "{}")
            beforeLocked = IO.File.ReadAllBytes(file)
            CommanderAppData.SaveFailureSink = Sub(name, target, ex) logged.Add(name & ":" & ex.GetType().Name)
            store.Add(UsageStatistics.Start())
            IO.File.SetAttributes(file, FileAttributes.ReadOnly)
            Dim flushedWhileReadOnly = True
            Try
                flushedWhileReadOnly = store.Flush()
            Finally
                IO.File.SetAttributes(file, FileAttributes.Normal)
            End Try
            Dim afterReadOnly = IO.File.ReadAllBytes(file)
            Dim leaked = Directory.GetFiles(folder, "*.tmp")
            Dim recovered = store.Flush()
            SelfTest.Check("statistics:readonly-failure-logged-and-retried",
                           Not flushedWhileReadOnly AndAlso afterReadOnly.SequenceEqual(beforeLocked) AndAlso
                           logged.Any(Function(s) s.StartsWith("UsageStatistics:", StringComparison.Ordinal)) AndAlso
                           leaked.Length = 0 AndAlso recovered AndAlso store.Snapshot().Totals().Starts >= 1,
                           $"readonly={flushedWhileReadOnly} logged={logged.Count} leaked={leaked.Length} recovered={recovered}")
        Finally
            CommanderAppData.SaveFailureSink = savedSink
        End Try
    End Sub

    ' FILEDO-1322: what the window shows and saves.
    Private Sub ViewRows()
        SelfTest.Check("statistics-view:five-languages", StatisticsTexts.Missing().Count = 0, String.Join(" ", StatisticsTexts.Missing()))
        Dim data As New UsageData()
        Dim none = StatisticsView.Main(data, "en")
        SelfTest.Check("statistics-view:baseline-always", none.Count = 5 AndAlso StatisticsView.ByDay(data, "en").Count = 0)
        SelfTest.Check("statistics-view:empty-reasons",
                       StatisticsView.EmptyReason(data, StatisticsMode.Off, "en") = StatisticsTexts.T("stat.empty.off", "en") AndAlso
                       StatisticsView.EmptyReason(data, StatisticsMode.Full, "en") = StatisticsTexts.T("stat.empty.none", "en"))

        Dim day As New UsageDay() With {.Starts = 2, .Items = 3}
        day.Runs("copy.done") = 1
        day.Runs("move.failed") = 0
        day.Actions("files.copy") = 1
        day.Actions("files.move") = 4
        day.Actions("user") = 0
        data.Days("2026-12-20") = day
        data.Days("2026-12-21") = New UsageDay() With {.Starts = 1}
        Dim names As Func(Of String, String) = Function(id) If(id = "files.copy", "Copy files", Nothing)
        Dim main = StatisticsView.Main(data, "en").Select(Function(r) r.ToString()).ToList()
        SelfTest.Check("statistics-view:main-hides-zeros", main.Count = 7 AndAlso main.Contains("Starts: 3") AndAlso
                       main.Contains("Copy, completed: 1") AndAlso Not main.Any(Function(r) r.StartsWith("Move")), String.Join("|", main))
        Dim used = StatisticsView.ByAction(data, "en", names).Select(Function(r) r.ToString()).ToList()
        SelfTest.Check("statistics-view:most-used-first", used.SequenceEqual({"files.move: 4", "Copy files: 1"}), String.Join("|", used))
        SelfTest.Check("statistics-view:days-newest-first", StatisticsView.ByDay(data, "en").Select(Function(r) r.Label).SequenceEqual({"2026-12-21", "2026-12-20"}))
        SelfTest.Check("statistics-view:basic-reason",
                       StatisticsView.EmptyReason(data, StatisticsMode.Basic, "en") = StatisticsTexts.T("stat.empty.basic", "en"))
        SelfTest.Check("statistics-view:days-before", StatisticsView.DaysBefore(data, "2026-12-21") = 1)
        Dim text = StatisticsView.SavedText(data, "en", "2612240000", "Windows test", names)
        SelfTest.Check("statistics-view:saved-text", text.Contains("FileDO Commander 2612240000") AndAlso text.Contains("Windows test") AndAlso
                       text.Contains("Copy files: 1") AndAlso text.Contains("2026-12-21") AndAlso Not text.Contains("Your own commands"))
    End Sub

    ' One of each kind of count, with ids and words a user could have named.
    Private Sub AddAll(store As UsageStatistics)
        store.Add(UsageStatistics.Start())
        store.Add(UsageStatistics.Active(5))
        store.Add(UsageStatistics.Action("files.copy"))
        store.Add(UsageStatistics.Action("user.em_SecretProject"))
        store.Add(UsageStatistics.Action("button.key.Ctrl+Shift+S"))
        store.Add(UsageStatistics.Action("prog.scenario.cyrflip.SecretScene"))
        store.Add(UsageStatistics.Action("C:\Users\SecretName\secret.txt"))
        store.Add(UsageStatistics.Run("Copy", "done", 3, 2))
        store.Add(UsageStatistics.Run("DeleteNow", "failed", 9, 0))
        store.Add(UsageStatistics.Launch("Program"))
    End Sub

    ' Every string of the file is a field name, an id, a kind, a date or a version.
    Private Sub CheckNoNames(file As String)
        Dim text = IO.File.ReadAllText(file)
        Dim allowed As New Regex("^(Version|FirstStart|FirstVersion|CountingSince|TrimmedBefore|Days|Starts|ActiveSeconds|Items|Runs|Actions|" &
                                 "RunSeconds|Launches|IsEmpty|\d{4}-\d{2}-\d{2}|\d+|(copy|move|delete|other)(\.(done|failed|stopped))?|" &
                                 "files\.copy|user|button|prog\.scenario|other|Program)$")
        Dim strange = Regex.Matches(text, """((?:[^""\\]|\\.)*)""").Select(Function(m) m.Groups(1).Value).
            Where(Function(s) s.Length > 0 AndAlso Not allowed.IsMatch(s)).ToList()
        SelfTest.Check("statistics:no-names", strange.Count = 0 AndAlso Not text.Contains("Secret"), String.Join(" ", strange))
    End Sub
End Module
